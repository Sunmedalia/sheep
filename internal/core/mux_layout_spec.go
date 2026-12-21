package core

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"dodo/internal/daemon"
)

func (m *WorkspaceManager) muxDumpLayout(req daemon.MuxTargetRequest) (daemon.MuxLayoutSpec, error) {
	m.flushAllPendingTerminals(req.Target)
	m.mu.RLock()
	defer m.mu.RUnlock()
	ws := m.findWorkspaceByTargetLocked(req.Target)
	if ws == nil {
		return daemon.MuxLayoutSpec{}, notFoundControl("workspace not found")
	}
	spec := dumpWorkspaceSpecLocked(ws)
	if spec.Workspace == "" {
		spec.Workspace = ws.DisplayTitle()
	}
	return spec, nil
}

func (m *WorkspaceManager) muxSaveSession(req daemon.MuxSessionSnapshotRequest) (daemon.MuxSessionSnapshotResponse, error) {
	path, snap, err := m.SaveWorkbenchSnapshot(req.Path, nil)
	if err != nil {
		return daemon.MuxSessionSnapshotResponse{}, invalidControl("save session failed: " + err.Error())
	}
	tabs, panes, hidden := 0, 0, 0
	for _, ws := range snap.Workspaces {
		tabs += len(ws.Tabs)
		for _, t := range ws.Tabs {
			panes += countLayoutLeaves(t.Layout)
			hidden += len(t.HiddenPanes)
		}
	}
	return daemon.MuxSessionSnapshotResponse{
		OK:          true,
		Path:        path,
		Workspaces:  len(snap.Workspaces),
		Tabs:        tabs,
		Panes:       panes,
		HiddenPanes: hidden,
	}, nil
}

func (m *WorkspaceManager) muxRestoreSession(ctx context.Context, req daemon.MuxSessionSnapshotRequest) (daemon.MuxSessionSnapshotResponse, error) {
	path := strings.TrimSpace(req.Path)
	if path == "" {
		path = m.SessionSnapshotPath()
	}
	snap, err := LoadWorkbenchSnapshot(path)
	if err != nil {
		if os.IsNotExist(err) {
			return daemon.MuxSessionSnapshotResponse{}, notFoundControl("no saved session snapshot found at " + path)
		}
		return daemon.MuxSessionSnapshotResponse{}, invalidControl(err.Error())
	}
	if !req.Force {
		m.mu.RLock()
		for _, ws := range m.workspaces {
			for _, p := range ws.Panes {
				if busy, reason := paneBusyForMuxLocked(p); busy {
					m.mu.RUnlock()
					return daemon.MuxSessionSnapshotResponse{}, busyControl("cannot restore session while " + reason + " (pass force=true to override)")
				}
			}
		}
		m.mu.RUnlock()
	}
	res, err := m.RestoreWorkbenchSnapshot(ctx, snap)
	if err != nil {
		return daemon.MuxSessionSnapshotResponse{}, invalidControl("restore session failed: " + err.Error())
	}
	return daemon.MuxSessionSnapshotResponse{
		OK:          true,
		Path:        path,
		Workspaces:  res.Workspaces,
		Tabs:        res.Tabs,
		Panes:       res.Panes,
		HiddenPanes: res.HiddenPanes,
		Resumed:     res.ResumedAgent,
		Warnings:    res.Warnings,
	}, nil
}

func countLayoutLeaves(n *daemon.MuxLayoutNodeSpec) int {
	if n == nil {
		return 0
	}
	if n.Left != nil && n.Right != nil {
		return countLayoutLeaves(n.Left) + countLayoutLeaves(n.Right)
	}
	return 1
}

func validateLayoutNodeSpec(n *daemon.MuxLayoutNodeSpec, baseRoot string) error {
	if n == nil {
		return fmt.Errorf("layout node cannot be nil")
	}
	if n.Left != nil || n.Right != nil {
		if n.Left == nil || n.Right == nil {
			return fmt.Errorf("split layout node must specify both left and right")
		}
		if err := validateLayoutNodeSpec(n.Left, baseRoot); err != nil {
			return err
		}
		return validateLayoutNodeSpec(n.Right, baseRoot)
	}
	if n.Kind != "" {
		if _, ok := NormalizePaneKind(strings.ToLower(strings.TrimSpace(n.Kind))); !ok {
			return fmt.Errorf("unknown pane kind %q", n.Kind)
		}
	}
	if d := strings.TrimSpace(n.Dir); d != "" && baseRoot != "" {
		resolved := d
		if !filepath.IsAbs(resolved) {
			resolved = filepath.Join(baseRoot, resolved)
		}
		st, err := os.Stat(filepath.Clean(resolved))
		if err != nil || !st.IsDir() {
			return fmt.Errorf("invalid pane directory %q", n.Dir)
		}
	}
	return nil
}

func (m *WorkspaceManager) muxApplyLayout(ctx context.Context, req daemon.MuxApplyLayoutRequest) (daemon.MuxApplyLayoutResponse, error) {
	spec := req.Spec
	if len(spec.Tabs) == 0 {
		return daemon.MuxApplyLayoutResponse{}, invalidControl("layout spec requires at least one tab")
	}
	validateRoot := m.root
	if !req.NewWorkspace {
		m.mu.RLock()
		existingWS := m.findWorkspaceByTargetLocked(req.Workspace)
		if existingWS != nil {
			validateRoot = existingWS.Root
		}
		m.mu.RUnlock()
		if existingWS == nil {
			return daemon.MuxApplyLayoutResponse{}, notFoundControl("workspace not found")
		}
	}
	for i, ts := range spec.Tabs {
		checkRoot := validateRoot
		if req.NewWorkspace && strings.TrimSpace(spec.Worktree) != "" {
			checkRoot = "" // worktree directory does not exist yet
		}
		if err := validateLayoutNodeSpec(ts.Layout, checkRoot); err != nil {
			return daemon.MuxApplyLayoutResponse{}, invalidControl(fmt.Sprintf("tab %d: %v", i+1, err))
		}
	}

	var ws *Workspace
	var err error
	if req.NewWorkspace {
		if strings.TrimSpace(spec.Worktree) != "" {
			ws, _, err = m.CreateWorktreeWorkspace(ctx, spec.Worktree, "", PaneAgent)
			if err != nil {
				return daemon.MuxApplyLayoutResponse{}, invalidControl(err.Error())
			}
			if title := strings.TrimSpace(spec.Workspace); title != "" {
				m.RenameWorkspace(ws.ID, title)
			}
		} else {
			ws, _ = m.CreateSharedWorkspace(spec.Workspace, PaneAgent)
		}
	}

	type postOpenFile struct {
		fc   *FilesController
		path string
	}
	type postSwitchAgent struct {
		ag      *AgentController
		agentID string
	}
	var toClose []*Pane
	var filesToOpen []postOpenFile
	var agentsToSwitch []postSwitchAgent

	m.mu.Lock()
	if !req.NewWorkspace {
		ws = m.findWorkspaceByTargetLocked(req.Workspace)
		if ws == nil {
			m.mu.Unlock()
			return daemon.MuxApplyLayoutResponse{}, notFoundControl("workspace not found")
		}
		if !req.Force {
			for _, oldPane := range ws.Panes {
				if busy, reason := paneBusyForMuxLocked(oldPane); busy {
					m.mu.Unlock()
					return daemon.MuxApplyLayoutResponse{}, busyControl(reason)
				}
			}
		}
	} else {
		// Verify the freshly created workspace is still registered under lock.
		stillPresent := false
		for _, cur := range m.workspaces {
			if cur == ws {
				stillPresent = true
				break
			}
		}
		if !stillPresent {
			m.mu.Unlock()
			return daemon.MuxApplyLayoutResponse{}, notFoundControl("workspace was closed during layout apply")
		}
	}
	// Snapshot existing panes to tear down cleanly outside the lock.
	for _, oldPane := range ws.Panes {
		toClose = append(toClose, oldPane)
	}
	ws.Panes = map[int]*Pane{}
	ws.tabs = nil
	ws.WorkspaceTab = nil
	ws.nextTabID = 1

	var buildNode func(tab *WorkspaceTab, ns *daemon.MuxLayoutNodeSpec) *LayoutNode
	buildNode = func(tab *WorkspaceTab, ns *daemon.MuxLayoutNodeSpec) *LayoutNode {
		if ns.Left != nil && ns.Right != nil {
			axis := SplitHorizontal
			if strings.EqualFold(strings.TrimSpace(ns.Axis), "vertical") {
				axis = SplitVertical
			}
			ratio := ns.Ratio
			if ratio <= 0 {
				ratio = 0.50
			}
			return &LayoutNode{
				Axis:  axis,
				Ratio: clampRatio(ratio),
				Left:  buildNode(tab, ns.Left),
				Right: buildNode(tab, ns.Right),
			}
		}
		kind := PaneTerminal
		if ns.Kind != "" {
			if k, ok := NormalizePaneKind(strings.ToLower(strings.TrimSpace(ns.Kind))); ok {
				kind = k
			}
		}
		p := m.newPaneWithOptsLocked(ws, tab, kind, terminalSpawnOpts{
			Dir:   ns.Dir,
			Title: ns.Title,
			Cmd:   ns.Cmd,
		})
		if ns.Focused || tab.ActivePaneID == 0 {
			tab.ActivePaneID = p.ID
		}
		if kind == PaneAgent && strings.TrimSpace(ns.AgentID) != "" && p.Agent != nil {
			agentsToSwitch = append(agentsToSwitch, postSwitchAgent{ag: p.Agent, agentID: strings.TrimSpace(ns.AgentID)})
		}
		if kind == PaneFiles && strings.TrimSpace(ns.File) != "" {
			fc := p.Files
			if fc == nil {
				fc = ws.Files
			}
			filesToOpen = append(filesToOpen, postOpenFile{fc: fc, path: strings.TrimSpace(ns.File)})
		}
		return &LayoutNode{PaneID: p.ID}
	}

	var activeTab *WorkspaceTab
	for _, ts := range spec.Tabs {
		tab := &WorkspaceTab{
			ID:    ws.nextTabID,
			Title: strings.TrimSpace(ts.Title),
		}
		ws.nextTabID++
		tab.Layout = buildNode(tab, ts.Layout)
		if tab.ActivePaneID == 0 {
			if leaves := tab.Layout.LeafIDs(); len(leaves) > 0 {
				tab.ActivePaneID = leaves[0]
			}
		}
		ws.tabs = append(ws.tabs, tab)
		if ts.Active || activeTab == nil {
			activeTab = tab
		}
	}
	ws.WorkspaceTab = activeTab
	m.activeWSID = ws.ID
	wi, tasks := m.wsInfoWithInspectLocked(ws)
	m.mu.Unlock()

	for _, old := range toClose {
		go closePaneResources(old)
	}
	for _, sw := range agentsToSwitch {
		_ = sw.ag.SwitchAgent(sw.agentID)
	}
	for _, fo := range filesToOpen {
		_ = fo.fc.OpenFile(ctx, fo.path)
	}
	applyInspectTasks([]*daemon.MuxWorkspaceInfo{&wi}, tasks)
	m.emitChange()
	return daemon.MuxApplyLayoutResponse{OK: true, Workspace: wi}, nil
}
