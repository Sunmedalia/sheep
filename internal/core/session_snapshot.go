package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"dodo/internal/agent/harness"
	"dodo/internal/daemon"
)

const (
	WorkbenchSnapshotVersion = 3

	defaultSessionDebounce = 5 * time.Second
	defaultSessionPeriodic = 60 * time.Second
)

// WorkbenchUIState carries optional TUI-level view state persisted alongside
// the core workspace/tab/pane layout snapshot.
type WorkbenchUIState struct {
	SidebarOpen  *bool
	SidebarWidth int
}

// WorkbenchRestoreResult summarizes what RestoreWorkbenchSnapshot reconstructed.
type WorkbenchRestoreResult struct {
	Workspaces   int
	Tabs         int
	Panes        int
	HiddenPanes  int
	ResumedAgent int
	SidebarOpen  *bool
	SidebarWidth int
	Warnings     []string
}

// DefaultSessionSnapshotPath returns the per-project session snapshot file path
// under the user's Dodo config directory (leaving the repository clean).
func DefaultSessionSnapshotPath(cfgDir, projectRoot string) string {
	base := strings.TrimSpace(cfgDir)
	if base == "" {
		if uc, err := os.UserConfigDir(); err == nil && uc != "" {
			base = filepath.Join(uc, "dodo")
		} else {
			base = ".dodo"
		}
	}
	canon := daemon.CanonicalPath(projectRoot)
	sum := sha256.Sum256([]byte(canon))
	key := hex.EncodeToString(sum[:8])
	return filepath.Join(base, "sessions", key+".json")
}

// SessionSnapshotPath returns the configured snapshot file path for this manager.
func (m *WorkspaceManager) SessionSnapshotPath() string {
	m.mu.RLock()
	p := m.sessionPath
	cfgFile := m.cfg.FilePath
	root := m.root
	m.mu.RUnlock()
	if p != "" {
		return p
	}
	cfgDir := ""
	if cfgFile != "" {
		cfgDir = filepath.Dir(cfgFile)
	}
	return DefaultSessionSnapshotPath(cfgDir, root)
}

// SetSessionSnapshotPath overrides where session snapshots are persisted.
func (m *WorkspaceManager) SetSessionSnapshotPath(path string) {
	m.mu.Lock()
	m.sessionPath = strings.TrimSpace(path)
	m.mu.Unlock()
}

// ClearSessionSnapshot removes the saved workbench session snapshot file for
// this manager (ignoring non-existence), used when a daemon is explicitly stopped.
func (m *WorkspaceManager) ClearSessionSnapshot() error {
	if m == nil {
		return nil
	}
	path := m.SessionSnapshotPath()
	if strings.TrimSpace(path) == "" {
		return nil
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// SetUIStateProvider registers an optional TUI callback supplying sidebar state
// when snapshots are saved via RPC (e.g. `dodo mux save-session` / `restart`).
func (m *WorkspaceManager) SetUIStateProvider(fn func() *WorkbenchUIState) {
	m.mu.Lock()
	m.uiStateFn = fn
	m.mu.Unlock()
}

// DumpWorkbenchSnapshot captures the full multi-workspace state including
// tabs, BSP split ratios, hidden keep-alive panes (with sibling restoration
// targets), zoomed pane, sync-input state, terminal sub-tabs & live CWDs,
// open files, and Agent session IDs.
func (m *WorkspaceManager) DumpWorkbenchSnapshot(ui *WorkbenchUIState) daemon.WorkbenchSnapshot {
	m.flushAllPendingTerminals("")
	m.mu.RLock()
	defer m.mu.RUnlock()

	snap := daemon.WorkbenchSnapshot{
		Version:     WorkbenchSnapshotVersion,
		SavedAt:     time.Now().UTC(),
		ProjectRoot: m.root,
		NextWSID:    m.nextWSID,
		NextPaneID:  m.nextPaneID,
		Workspaces:  make([]daemon.MuxLayoutSpec, 0, len(m.workspaces)),
	}
	if ui != nil {
		snap.SidebarOpen = ui.SidebarOpen
		snap.SidebarWidth = ui.SidebarWidth
	}
	for i, ws := range m.workspaces {
		if ws.ID == m.activeWSID {
			snap.ActiveWorkspace = i
		}
		snap.Workspaces = append(snap.Workspaces, dumpWorkspaceSpecLocked(ws))
	}
	return snap
}

func dumpWorkspaceSpecLocked(ws *Workspace) daemon.MuxLayoutSpec {
	spec := daemon.MuxLayoutSpec{
		Version:     WorkbenchSnapshotVersion,
		WorkspaceID: ws.ID,
		UID:         ws.UID,
		NextTabID:   ws.nextTabID,
		Workspace:   ws.Title,
		Root:        ws.Root,
		IsWorktree:  ws.IsWorktree,
		BaseRef:     ws.BaseRef,
		Tabs:        make([]daemon.MuxTabLayoutSpec, 0, len(ws.tabs)),
	}
	if ws.IsWorktree {
		spec.Worktree = ws.Branch
	}
	for _, tab := range ws.tabs {
		paneToNode := map[int]int{}
		nextNodeID := 1
		ts := daemon.MuxTabLayoutSpec{
			TabID:     tab.ID,
			UID:       tab.UID,
			Title:     tab.Title,
			Active:    tab == ws.WorkspaceTab,
			SyncInput: tab.SyncInput,
			Layout:    dumpNodeWithIDsLocked(ws, tab, tab.Layout, paneToNode, &nextNodeID),
		}
		if tab.ZoomedPaneID > 0 {
			if nid, ok := paneToNode[tab.ZoomedPaneID]; ok {
				ts.ZoomedNode = nid
			}
		}
		for _, h := range tab.Hidden {
			if h == nil {
				continue
			}
			p := ws.Panes[h.PaneID]
			if p == nil {
				continue
			}
			leaf := dumpLeafPaneLocked(ws, tab, p, nextNodeID, false)
			nextNodeID++
			leaf.Hidden = true
			sibNodes := make([]int, 0, len(h.Siblings))
			for _, sid := range h.Siblings {
				if nid, ok := paneToNode[sid]; ok {
					sibNodes = append(sibNodes, nid)
				}
			}
			axis := "horizontal"
			if h.Axis == SplitVertical {
				axis = "vertical"
			}
			ts.HiddenPanes = append(ts.HiddenPanes, daemon.MuxHiddenPaneSpec{
				Pane:     leaf,
				Siblings: sibNodes,
				Axis:     axis,
				Ratio:    h.Ratio,
				First:    h.First,
			})
		}
		spec.Tabs = append(spec.Tabs, ts)
	}
	return spec
}

func dumpNodeWithIDsLocked(ws *Workspace, tab *WorkspaceTab, n *LayoutNode, paneToNode map[int]int, nextNodeID *int) *daemon.MuxLayoutNodeSpec {
	if n == nil {
		return nil
	}
	if n.IsLeaf() {
		nid := *nextNodeID
		*nextNodeID++
		paneToNode[n.PaneID] = nid
		p := ws.Panes[n.PaneID]
		if p == nil {
			return &daemon.MuxLayoutNodeSpec{NodeID: nid, Kind: string(PaneTerminal)}
		}
		leaf := dumpLeafPaneLocked(ws, tab, p, nid, tab.ActivePaneID == n.PaneID)
		return &leaf
	}
	axis := "horizontal"
	if n.Axis == SplitVertical {
		axis = "vertical"
	}
	return &daemon.MuxLayoutNodeSpec{
		Axis:  axis,
		Ratio: n.Ratio,
		Left:  dumpNodeWithIDsLocked(ws, tab, n.Left, paneToNode, nextNodeID),
		Right: dumpNodeWithIDsLocked(ws, tab, n.Right, paneToNode, nextNodeID),
	}
}

func dumpLeafPaneLocked(ws *Workspace, tab *WorkspaceTab, p *Pane, nodeID int, focused bool) daemon.MuxLayoutNodeSpec {
	leaf := daemon.MuxLayoutNodeSpec{
		NodeID:  nodeID,
		PaneID:  p.ID,
		UID:     p.UID,
		Kind:    string(p.Kind),
		Focused: focused,
	}
	switch p.Kind {
	case PaneTerminal:
		if len(p.Terms) > 0 {
			activeIdx := p.ActiveTab
			if activeIdx < 0 || activeIdx >= len(p.Terms) {
				activeIdx = 0
			}
			terms := make([]daemon.MuxTerminalTabSpec, 0, len(p.Terms))
			for i, t := range p.Terms {
				if t == nil {
					continue
				}
				cwd := t.Dir
				if t.Session != nil {
					if ecwd := t.Session.EffectiveCWD(); ecwd != "" {
						cwd = ecwd
					}
				}
				tTitle, tCustom := t.TitleSnapshot()
				ts := daemon.MuxTerminalTabSpec{
					CustomTitle: tCustom,
					Dir:         cwd,
					Active:      i == activeIdx,
				}
				if tCustom {
					ts.Title = tTitle
				}
				terms = append(terms, ts)
				if i == activeIdx {
					if tCustom && len(p.Terms) == 1 {
						leaf.Title = tTitle
					}
					if cwd != "" {
						leaf.TerminalCWD = cwd
						if cwd != ws.Root {
							leaf.Dir = cwd
						}
					}
				}
			}
			if len(terms) > 1 {
				leaf.Terms = terms
			}
		}
	case PaneAgent:
		if p.Agent != nil {
			snap := p.Agent.Snapshot()
			leaf.AgentID = snap.AgentID
			leaf.AgentSessionID = snap.SessionID
			leaf.ProviderID = snap.ProviderID
			leaf.Model = snap.Model
			leaf.Mode = snap.Mode
		}
	case PaneFiles:
		fc := p.Files
		if fc == nil {
			fc = ws.Files
		}
		if fc != nil {
			if rel := fc.Snapshot().RelPath; rel != "" {
				leaf.File = rel
			}
		}
	case PaneGroup:
		leaf.GroupID = p.GroupID
	}
	if leaf.Title == "" && strings.TrimSpace(p.CustomTitle) != "" {
		leaf.Title = strings.TrimSpace(p.CustomTitle)
	}
	return leaf
}

// SaveWorkbenchSnapshot atomically writes the full workbench snapshot to path
// (or the default per-project snapshot path when path is empty).
func (m *WorkspaceManager) SaveWorkbenchSnapshot(path string, ui *WorkbenchUIState) (string, daemon.WorkbenchSnapshot, error) {
	m.snapshotSaveMu.Lock()
	defer m.snapshotSaveMu.Unlock()
	if strings.TrimSpace(path) == "" {
		path = m.SessionSnapshotPath()
	}
	if ui == nil {
		m.mu.RLock()
		fn := m.uiStateFn
		m.mu.RUnlock()
		if fn != nil {
			ui = fn()
		}
	}
	snap := m.DumpWorkbenchSnapshot(ui)
	if err := WriteWorkbenchSnapshotAtomic(path, snap); err != nil {
		return path, snap, err
	}
	return path, snap, nil
}

// WriteWorkbenchSnapshotAtomic persists snap to path with 0600 permissions via
// temp-file + fsync + rename.
func WriteWorkbenchSnapshotAtomic(path string, snap daemon.WorkbenchSnapshot) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(dir, ".session-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// LoadWorkbenchSnapshot reads a persisted workbench snapshot from disk.
func LoadWorkbenchSnapshot(path string) (daemon.WorkbenchSnapshot, error) {
	var snap daemon.WorkbenchSnapshot
	data, err := os.ReadFile(path)
	if err != nil {
		return snap, err
	}
	if err := json.Unmarshal(data, &snap); err != nil {
		return snap, fmt.Errorf("decode session snapshot: %w", err)
	}
	if len(snap.Workspaces) == 0 {
		return snap, fmt.Errorf("session snapshot contains no workspaces")
	}
	return snap, nil
}

// RestoreOptions customizes how RestoreWorkbenchSnapshot reconstructs state.
type RestoreOptions struct {
	// AsyncAgents runs potentially slow session resumes and git branch probes in
	// a background goroutine so daemon startup never blocks SignalReady().
	AsyncAgents bool
	// AsyncViews restores file previews in the background and schedules visible shells first with up to four shell workers.
	AsyncViews bool
}

// RestoreWorkbenchSnapshot reconstructs workspaces, tabs, BSP splits, hidden
// panels (preserving in-place sibling restoration), terminal CWDs/sub-tabs,
// open files, and Agent sessions. Arbitrary shell Cmd fields are intentionally
// never auto-executed during session resurrection for safety.
func (m *WorkspaceManager) RestoreWorkbenchSnapshot(ctx context.Context, snap daemon.WorkbenchSnapshot) (*WorkbenchRestoreResult, error) {
	return m.RestoreWorkbenchSnapshotWithOptions(ctx, snap, RestoreOptions{})
}

// RestoreWorkbenchSnapshotWithOptions reconstructs the workbench snapshot using opts.
func (m *WorkspaceManager) RestoreWorkbenchSnapshotWithOptions(ctx context.Context, snap daemon.WorkbenchSnapshot, opts RestoreOptions) (*WorkbenchRestoreResult, error) {
	if len(snap.Workspaces) == 0 {
		return nil, fmt.Errorf("snapshot has no workspaces")
	}
	res := &WorkbenchRestoreResult{
		SidebarOpen:  snap.SidebarOpen,
		SidebarWidth: snap.SidebarWidth,
	}

	type agentRestoreTask struct {
		ag         *AgentController
		agentID    string
		sessionID  string
		providerID string
		model      string
		mode       string
		wsRoot     string
	}
	type fileOpenTask struct {
		fc   *FilesController
		path string
	}
	var agentTasks []agentRestoreTask
	var agentPanes []*Pane
	var fileTasks []fileOpenTask
	var starts []terminalStart
	var queue *[]terminalStart
	if opts.AsyncViews {
		queue = &starts
	}
	var toClose []*Pane

	m.mu.Lock()
	// Collect existing panes (including floating popup panes) to close after releasing lock.
	for _, oldWS := range m.workspaces {
		for _, p := range oldWS.Panes {
			toClose = append(toClose, p)
		}
		if oldWS.Floating != nil && oldWS.Floating.Pane != nil {
			toClose = append(toClose, oldWS.Floating.Pane)
			oldWS.Floating = nil
		}
	}
	m.workspaces = nil
	m.nextWSID = 1
	m.nextPaneID = 1
	m.lastPaneID = 0

	var createdWS []*Workspace
	for wsIdx, wsSpec := range snap.Workspaces {
		wsRoot := strings.TrimSpace(wsSpec.Root)
		if wsRoot == "" {
			wsRoot = m.root
		}
		wsRoot = filepath.Clean(wsRoot)
		isWT := wsSpec.IsWorktree || (wsSpec.Worktree != "" && wsRoot != m.root)
		if isWT {
			if st, err := os.Stat(wsRoot); err != nil || !st.IsDir() {
				res.Warnings = append(res.Warnings, fmt.Sprintf("skipped missing worktree %q (%s)", wsSpec.Workspace, wsRoot))
				continue
			}
		} else {
			if st, err := os.Stat(wsRoot); err != nil || !st.IsDir() {
				wsRoot = m.root
			}
		}

		title := strings.TrimSpace(wsSpec.Workspace)
		if title == "" {
			if wsIdx == 0 {
				title = "main"
			} else {
				title = fmt.Sprintf("workspace-%d", m.nextWSID)
			}
		}
		branch := wsSpec.Worktree
		ws := m.newEmptyWorkspaceLocked(title, wsRoot, isWT, branch, wsSpec.BaseRef)
		if wsSpec.WorkspaceID > 0 {
			usedWSID := false
			for _, existing := range m.workspaces {
				if existing.ID == wsSpec.WorkspaceID {
					usedWSID = true
					break
				}
			}
			if !usedWSID {
				ws.ID = wsSpec.WorkspaceID
				if ws.ID >= m.nextWSID {
					m.nextWSID = ws.ID + 1
				}
			}
		}
		if ValidEntityUID(wsSpec.UID, UIDPrefixWorkspace) {
			ws.UID = wsSpec.UID
		}

		tabs := wsSpec.Tabs
		if len(tabs) == 0 {
			tabs = []daemon.MuxTabLayoutSpec{{
				Active: true,
				Layout: &daemon.MuxLayoutNodeSpec{Kind: string(PaneAgent), Focused: true},
			}}
		}

		var activeTab *WorkspaceTab
		usedTabIDs := map[int]bool{}
		for _, ts := range tabs {
			if ts.Layout == nil {
				continue
			}
			tabID := ws.nextTabID
			if ts.TabID > 0 && !usedTabIDs[ts.TabID] {
				tabID = ts.TabID
			}
			usedTabIDs[tabID] = true
			if tabID >= ws.nextTabID {
				ws.nextTabID = tabID + 1
			}
			tabUID := ts.UID
			if !ValidEntityUID(tabUID, UIDPrefixTab) {
				tabUID = NewEntityUID(UIDPrefixTab)
			}
			tab := &WorkspaceTab{
				ID:        tabID,
				UID:       tabUID,
				Title:     strings.TrimSpace(ts.Title),
				SyncInput: ts.SyncInput,
			}

			nodeToPane := map[int]int{}
			focusedPaneID := 0

			spawnLeaf := func(leaf *daemon.MuxLayoutNodeSpec) *Pane {
				kind, ok := NormalizePaneKind(leaf.Kind)
				if !ok || kind == "" {
					kind = PaneTerminal
				}
				spawnDir := strings.TrimSpace(leaf.TerminalCWD)
				if kind == PaneTerminal && len(leaf.Terms) > 0 && strings.TrimSpace(leaf.Terms[0].Dir) != "" {
					spawnDir = strings.TrimSpace(leaf.Terms[0].Dir)
				}
				if spawnDir == "" {
					spawnDir = strings.TrimSpace(leaf.Dir)
				}
				if spawnDir != "" {
					if !filepath.IsAbs(spawnDir) {
						spawnDir = filepath.Join(ws.Root, spawnDir)
					}
					if st, err := os.Stat(spawnDir); err != nil || !st.IsDir() {
						spawnDir = ws.Root
					}
				}
				spawnTitle := leaf.Title
				if kind == PaneTerminal && len(leaf.Terms) > 0 {
					if leaf.Terms[0].CustomTitle {
						spawnTitle = leaf.Terms[0].Title
					} else {
						spawnTitle = ""
					}
				}
				// Never execute leaf.Cmd on resurrection for safety.
				p := m.newPaneWithOptsLocked(ws, tab, kind, terminalSpawnOpts{
					startQueue:   queue,
					Dir:          spawnDir,
					Title:        spawnTitle,
					PresetPaneID: leaf.PaneID,
					PresetUID:    leaf.UID,
				})
				if kind == PaneGroup && leaf.GroupID != "" {
					p.GroupID = leaf.GroupID
				}
				res.Panes++
				if leaf.NodeID > 0 {
					nodeToPane[leaf.NodeID] = p.ID
				}
				// Restore additional terminal sub-tabs if recorded.
				if kind == PaneTerminal && len(leaf.Terms) > 1 {
					activeTermIdx := 0
					for ti, tspec := range leaf.Terms {
						if tspec.Active {
							activeTermIdx = ti
						}
						if ti == 0 {
							if len(p.Terms) > 0 && tspec.CustomTitle && tspec.Title != "" {
								p.Terms[0].SetTitleState(tspec.Title, true)
							}
							continue
						}
						tdir := strings.TrimSpace(tspec.Dir)
						if tdir != "" {
							if !filepath.IsAbs(tdir) {
								tdir = filepath.Join(ws.Root, tdir)
							}
							if st, err := os.Stat(tdir); err != nil || !st.IsDir() {
								tdir = ws.Root
							}
						}
						tTitle := ""
						if tspec.CustomTitle {
							tTitle = tspec.Title
						}
						m.spawnTerminalTabWithOptsLocked(ws, p, terminalSpawnOpts{
							startQueue: queue,
							Dir:        tdir,
							Title:      tTitle,
						})
					}
					if activeTermIdx >= 0 && activeTermIdx < len(p.Terms) {
						p.ActiveTab = activeTermIdx
					}
				}
				if kind == PaneAgent && p.Agent != nil {
					agentPanes = append(agentPanes, p)
					agentTasks = append(agentTasks, agentRestoreTask{
						ag:         p.Agent,
						agentID:    strings.TrimSpace(leaf.AgentID),
						sessionID:  strings.TrimSpace(leaf.AgentSessionID),
						providerID: strings.TrimSpace(leaf.ProviderID),
						model:      strings.TrimSpace(leaf.Model),
						mode:       strings.TrimSpace(leaf.Mode),
						wsRoot:     ws.Root,
					})
				}
				if kind == PaneFiles && strings.TrimSpace(leaf.File) != "" {
					fc := p.Files
					if fc == nil {
						fc = ws.Files
					}
					if fc != nil {
						fileTasks = append(fileTasks, fileOpenTask{fc: fc, path: strings.TrimSpace(leaf.File)})
					}
				}
				p.CustomTitle = strings.TrimSpace(leaf.Title)
				return p
			}

			var buildNode func(spec *daemon.MuxLayoutNodeSpec) *LayoutNode
			buildNode = func(spec *daemon.MuxLayoutNodeSpec) *LayoutNode {
				if spec.Left != nil && spec.Right != nil {
					axis := SplitHorizontal
					if strings.EqualFold(spec.Axis, "vertical") {
						axis = SplitVertical
					}
					ratio := spec.Ratio
					if ratio <= 0 {
						ratio = 0.50
					}
					return &LayoutNode{
						Axis:  axis,
						Ratio: clampRatio(ratio),
						Left:  buildNode(spec.Left),
						Right: buildNode(spec.Right),
					}
				}
				p := spawnLeaf(spec)
				if spec.Focused && focusedPaneID == 0 {
					focusedPaneID = p.ID
				}
				return &LayoutNode{PaneID: p.ID}
			}

			tab.Layout = buildNode(ts.Layout)
			if focusedPaneID == 0 {
				if ids := tab.Layout.LeafIDs(); len(ids) > 0 {
					focusedPaneID = ids[0]
				}
			}
			tab.ActivePaneID = focusedPaneID
			if ts.ZoomedNode > 0 {
				if pid, ok := nodeToPane[ts.ZoomedNode]; ok {
					tab.ZoomedPaneID = pid
				}
			}

			// Reconstruct hidden keep-alive panes with remapped sibling PaneIDs.
			for _, hs := range ts.HiddenPanes {
				paneCopy := hs.Pane
				p := spawnLeaf(&paneCopy)
				sibIDs := make([]int, 0, len(hs.Siblings))
				for _, snid := range hs.Siblings {
					if pid, ok := nodeToPane[snid]; ok {
						sibIDs = append(sibIDs, pid)
					}
				}
				axis := SplitHorizontal
				if strings.EqualFold(hs.Axis, "vertical") {
					axis = SplitVertical
				}
				ratio := hs.Ratio
				if ratio <= 0 {
					ratio = 0.50
				}
				tab.Hidden = append(tab.Hidden, &HiddenPane{
					PaneID:   p.ID,
					Kind:     p.Kind,
					Siblings: sibIDs,
					Axis:     axis,
					Ratio:    clampRatio(ratio),
					First:    hs.First,
				})
				res.HiddenPanes++
			}

			ws.tabs = append(ws.tabs, tab)
			res.Tabs++
			if ts.Active || activeTab == nil {
				activeTab = tab
			}
		}

		if len(ws.tabs) == 0 {
			t := &WorkspaceTab{ID: 1, UID: NewEntityUID(UIDPrefixTab)}
			p := m.newPaneLocked(ws, t, PaneAgent)
			t.Layout = &LayoutNode{PaneID: p.ID}
			t.ActivePaneID = p.ID
			ws.tabs = []*WorkspaceTab{t}
			activeTab = t
		}
		if wsSpec.NextTabID > ws.nextTabID {
			ws.nextTabID = wsSpec.NextTabID
		}
		ws.WorkspaceTab = activeTab
		m.workspaces = append(m.workspaces, ws)
		createdWS = append(createdWS, ws)
		res.Workspaces++
	}
	if snap.NextWSID > m.nextWSID {
		m.nextWSID = snap.NextWSID
	}
	if snap.NextPaneID > m.nextPaneID {
		m.nextPaneID = snap.NextPaneID
	}

	// Safety net: ensure at least 1 main workspace exists even if every snapshot workspace vanished.
	if len(m.workspaces) == 0 {
		ws, _ := m.newWorkspaceLocked("main", m.root, false, "", "", PaneAgent)
		m.workspaces = append(m.workspaces, ws)
		createdWS = append(createdWS, ws)
		res.Workspaces = 1
		res.Tabs = 1
		res.Panes = 1
	}

	activeIdx := snap.ActiveWorkspace
	if activeIdx < 0 || activeIdx >= len(createdWS) {
		activeIdx = 0
	}
	m.activeWSID = createdWS[activeIdx].ID
	// Order after the full layout (including hidden and zoomed panes) is known.
	if len(starts) > 0 {
		jobs := make(chan func(context.Context), len(starts))
		for _, visible := range []bool{true, false} {
			for _, s := range starts {
				if m.isTabVisibleLocked(s.ws, s.pane, s.tab) == visible {
					jobs <- s.run
				}
			}
		}
		close(jobs)
		for range min(4, len(starts)) {
			m.spawnBG(func(ctx context.Context) {
				for job := range jobs {
					if ctx.Err() != nil {
						return
					}
					job(ctx)
				}
			})
		}
	}
	m.mu.Unlock()

	// Bind before asynchronous replay so Clear and the first new turn both
	// update the group member's saved session.
	if err := m.bindRestoredGroupSessions(agentPanes); err != nil {
		res.Warnings = append(res.Warnings, fmt.Sprintf("restore group memory: %v", err))
	}

	// Tear down old panes asynchronously.
	for _, old := range toClose {
		go closePaneResources(old)
	}

	// Reserve generations before returning so a late restore cannot supersede
	// a file the user opens immediately after attaching.
	for _, fo := range fileTasks {
		if opts.AsyncViews {
			gen := fo.fc.NextOpenGen()
			m.spawnBG(func(ctx context.Context) {
				_ = fo.fc.OpenFileWithGen(ctx, fo.path, gen)
				if ctx.Err() == nil {
					m.emitChange()
				}
			})
		} else {
			_ = fo.fc.OpenFile(ctx, fo.path)
		}
	}

	runSlowTasks := func(taskCtx context.Context, recordRes bool) {
		for _, ws := range createdWS {
			if m.drainClosed.Load() {
				return
			}
			if st, err := m.backend.GitReadStatus(taskCtx, ws.Root); err == nil && st.Branch != "" {
				m.SetWorkspaceBranch(ws.ID, st.Branch)
			}
		}
		for _, at := range agentTasks {
			if m.drainClosed.Load() {
				return
			}
			if at.agentID != "" && at.agentID != at.ag.Snapshot().AgentID {
				if err := at.ag.SwitchAgent(at.agentID); err != nil && recordRes {
					res.Warnings = append(res.Warnings, fmt.Sprintf("agent switch %q: %v", at.agentID, err))
				}
			}
			if at.mode != "" {
				_ = at.ag.SetMode(at.mode)
			}
			if at.providerID != "" && at.model != "" && at.ag.Snapshot().IsNative {
				_ = at.ag.SetNativeProviderModel(at.providerID, at.model)
			}
			if at.sessionID != "" {
				if at.ag.Snapshot().IsNative {
					exists, _ := harness.SessionExists("", at.wsRoot, at.sessionID)
					if !exists {
						continue
					}
				}
				if err := at.ag.ResumeSession(at.sessionID); err != nil {
					if recordRes {
						res.Warnings = append(res.Warnings, fmt.Sprintf("resume agent session %s: %v", at.sessionID, err))
					}
				} else if recordRes {
					res.ResumedAgent++
				}
			}
		}
		if !recordRes {
			m.emitChange()
		}
	}

	if opts.AsyncAgents {
		m.spawnBG(func(ctx context.Context) { runSlowTasks(ctx, false) })
	} else {
		runSlowTasks(ctx, true)
	}

	m.emitChange()
	return res, nil
}

// SessionAutoSaver periodically persists workbench snapshots using debouncing
// on state changes plus a periodic fallback timer, and supports synchronous
// pre-exit flushes.
type SessionAutoSaver struct {
	mgr       *WorkspaceManager
	uiFn      func() *WorkbenchUIState
	debounce  time.Duration
	periodic  time.Duration
	dirtyCh   chan struct{}
	stopCh    chan struct{}
	doneCh    chan struct{}
	startOnce sync.Once
	started   atomic.Bool
	paused    atomic.Bool
	stopOnce  sync.Once
	saveMu    sync.Mutex
}

func NewSessionAutoSaver(mgr *WorkspaceManager, uiFn func() *WorkbenchUIState) *SessionAutoSaver {
	return &SessionAutoSaver{
		mgr:      mgr,
		uiFn:     uiFn,
		debounce: defaultSessionDebounce,
		periodic: defaultSessionPeriodic,
		dirtyCh:  make(chan struct{}, 1),
		stopCh:   make(chan struct{}),
		doneCh:   make(chan struct{}),
	}
}

// SetPaused suspends or resumes automatic snapshot writes (used in
// sessionRestore="prompt" mode so an un-restored saved snapshot is never
// clobbered by a fresh empty workspace).
func (s *SessionAutoSaver) SetPaused(paused bool) {
	if s == nil {
		return
	}
	s.paused.Store(paused)
}

// IsPaused reports whether automatic snapshot writes are currently suspended.
func (s *SessionAutoSaver) IsPaused() bool {
	if s == nil {
		return false
	}
	return s.paused.Load()
}

func (s *SessionAutoSaver) Start() {
	if s == nil {
		return
	}
	s.startOnce.Do(func() {
		s.started.Store(true)
		go s.run()
	})
}

func (s *SessionAutoSaver) MarkDirty() {
	if s == nil || s.paused.Load() {
		return
	}
	select {
	case s.dirtyCh <- struct{}{}:
	default:
	}
}

func (s *SessionAutoSaver) SaveNow() error {
	if s == nil || s.mgr == nil || s.paused.Load() {
		return nil
	}
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	if s.paused.Load() {
		return nil
	}
	var ui *WorkbenchUIState
	if s.uiFn != nil {
		ui = s.uiFn()
	}
	_, _, err := s.mgr.SaveWorkbenchSnapshot("", ui)
	return err
}

func (s *SessionAutoSaver) StopWithoutFlush() {
	if s == nil {
		return
	}
	s.paused.Store(true)
	s.stopOnce.Do(func() {
		close(s.stopCh)
	})
	if s.started.Load() {
		<-s.doneCh
	}
}

func (s *SessionAutoSaver) StopAndFlush() error {
	if s == nil {
		return nil
	}
	s.stopOnce.Do(func() {
		close(s.stopCh)
	})
	if s.started.Load() {
		<-s.doneCh
	}
	if s.paused.Load() {
		return nil
	}
	return s.SaveNow()
}

func (s *SessionAutoSaver) run() {
	defer close(s.doneCh)
	debounceTimer := time.NewTimer(time.Hour)
	if !debounceTimer.Stop() {
		select {
		case <-debounceTimer.C:
		default:
		}
	}
	defer debounceTimer.Stop()
	periodicTicker := time.NewTicker(s.periodic)
	defer periodicTicker.Stop()

	for {
		select {
		case <-s.stopCh:
			return
		case <-s.dirtyCh:
			if !debounceTimer.Stop() {
				select {
				case <-debounceTimer.C:
				default:
				}
			}
			debounceTimer.Reset(s.debounce)
		case <-debounceTimer.C:
			_ = s.SaveNow()
		case <-periodicTicker.C:
			_ = s.SaveNow()
		}
	}
}
