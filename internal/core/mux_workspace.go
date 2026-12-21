package core

import (
	"context"
	"strings"

	"dodo/internal/config"
	"dodo/internal/daemon"
	"dodo/internal/terminal"
	"dodo/internal/toolpath"
)

// Resolve only registered agent IDs on the daemon host without holding m.mu.
// Never treat the ID as shell input.
func (m *WorkspaceManager) resolveHookedProgram(root string, extraPaths []string, agent string, kind PaneKind, opts *terminalSpawnOpts) error {
	if agent == "" {
		return nil
	}
	if kind != PaneTerminal || opts.Cmd != "" {
		return invalidControl("--agent requires a terminal and cannot be combined with a command")
	}
	id, err := config.NormalizeHookAgentID(agent)
	if err != nil {
		return invalidControl(err.Error())
	}
	var resolver *toolpath.Resolver
	if m.backend != nil {
		resolver = m.backend.ToolResolver()
	}
	for _, h := range config.LaunchableHarnesses(root, extraPaths, resolver, nil) {
		if h.ID != id {
			continue
		}
		opts.program = h.BinaryPath
		if opts.Title == "" {
			opts.Title = h.Name
		}
		return nil
	}
	return invalidControl("cannot launch " + id + ": check the CLI installation and dodo hook status")
}

// --- New Workspace ---

func (m *WorkspaceManager) muxNewWorkspace(ctx context.Context, req daemon.MuxNewWorkspaceRequest) (daemon.MuxNewWorkspaceResponse, error) {
	kind := PaneAgent
	if req.Kind != "" {
		k, ok := NormalizePaneKind(strings.ToLower(strings.TrimSpace(req.Kind)))
		if !ok {
			return daemon.MuxNewWorkspaceResponse{}, invalidControl("unknown pane kind " + req.Kind)
		}
		kind = k
	}
	if req.AgentID != "" {
		m.mu.RLock()
		allowed := config.SelectsNativeAgent(m.cfg.Agents, req.AgentID)
		m.mu.RUnlock()
		if !allowed {
			return daemon.MuxNewWorkspaceResponse{}, invalidControl("external ACP agents are disabled; built-in dodo agent is active")
		}
	}
	var ws *Workspace
	var err error
	if strings.TrimSpace(req.Worktree) != "" {
		ws, _, err = m.CreateWorktreeWorkspaceWithOptions(ctx, WorktreeCreateOptions{
			Name:        req.Worktree,
			InitialKind: kind,
			Activate:    true,
			NoSetup:     req.NoSetup,
			WaitSetup:   req.WaitSetup,
		})
		if err != nil {
			return daemon.MuxNewWorkspaceResponse{}, invalidControl(err.Error())
		}
		if title := strings.TrimSpace(req.Title); title != "" {
			m.RenameWorkspace(ws.ID, title)
		}
	} else {
		ws, _ = m.CreateSharedWorkspace(req.Title, kind)
	}
	if req.AgentID != "" {
		if ag := ws.PrimaryAgent(); ag != nil {
			if err := ag.SwitchAgent(req.AgentID); err != nil {
				return daemon.MuxNewWorkspaceResponse{}, invalidControl(err.Error())
			}
		}
	}
	m.mu.RLock()
	wi, tasks := m.wsInfoWithInspectLocked(ws)
	m.mu.RUnlock()
	applyInspectTasks([]*daemon.MuxWorkspaceInfo{&wi}, tasks)
	return daemon.MuxNewWorkspaceResponse{Workspace: wi}, nil
}

func (m *WorkspaceManager) muxKillWorkspace(ctx context.Context, req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
	m.mu.Lock()
	ws := m.findWorkspaceByTargetLocked(req.Target)
	if ws == nil {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, notFoundControl("workspace not found")
	}
	if !req.Force {
		for _, p := range ws.Panes {
			if busy, reason := paneBusyForMuxLocked(p); busy {
				m.mu.Unlock()
				return daemon.MuxOKResponse{}, busyControl(reason)
			}
		}
	}
	wsID := ws.ID
	isWT := ws.IsWorktree
	wtRoot := ws.Root
	m.mu.Unlock()

	if err := m.CloseWorkspace(wsID); err != nil {
		return daemon.MuxOKResponse{}, invalidControl(err.Error())
	}
	msg := ""
	if req.RemoveWorktree && isWT {
		if err := m.RemoveWorktreeWithOptions(ctx, wtRoot, nil, WorktreeRemoveOptions{
			NoTeardown: req.NoTeardown,
			Force:      req.Force,
		}); err != nil {
			msg = err.Error()
		} else {
			msg = "worktree removed: " + wtRoot
		}
	}
	return daemon.MuxOKResponse{OK: true, WorkspaceRef: WorkspaceRef(wsID), WorkspaceID: wsID, Message: msg}, nil
}

// --- Tabs (3-Tier Model Parity) ---

func (m *WorkspaceManager) muxNewTab(req daemon.MuxNewTabRequest) (daemon.MuxNewTabResponse, error) {
	kind := PaneAgent
	if req.Agent != "" {
		kind = PaneTerminal
	}
	if req.Kind != "" {
		k, ok := NormalizePaneKind(strings.ToLower(strings.TrimSpace(req.Kind)))
		if !ok {
			return daemon.MuxNewTabResponse{}, invalidControl("unknown pane kind " + req.Kind)
		}
		kind = k
	}
	var opts terminalSpawnOpts
	if req.Agent != "" {
		m.mu.RLock()
		ws := m.findWorkspaceByTargetLocked(req.Workspace)
		if ws == nil {
			m.mu.RUnlock()
			return daemon.MuxNewTabResponse{}, notFoundControl("workspace not found")
		}
		root := ws.Root
		extraPaths := append([]string(nil), m.cfg.ExtraPaths...)
		m.mu.RUnlock()
		if err := m.resolveHookedProgram(root, extraPaths, req.Agent, kind, &opts); err != nil {
			return daemon.MuxNewTabResponse{}, err
		}
	}
	m.mu.Lock()
	ws := m.findWorkspaceByTargetLocked(req.Workspace)
	if ws == nil {
		m.mu.Unlock()
		return daemon.MuxNewTabResponse{}, notFoundControl("workspace not found")
	}
	prevTab := ws.WorkspaceTab
	p := m.newWorkspaceTabWithOptsLocked(ws, kind, opts)
	tab := p.tab
	if title := strings.TrimSpace(req.Title); title != "" {
		tab.Title = title
	}
	if req.Focus != nil && !*req.Focus && prevTab != nil {
		ws.WorkspaceTab = prevTab
	}
	paneInfo, meta := m.paneInfoLocked(ws, p)
	tabIdx := len(ws.tabs)
	tabInfo := daemon.MuxTabInfo{
		Ref:           TabRef(ws.ID, tab.ID),
		UID:           tab.UID,
		WorkspaceRef:  WorkspaceRef(ws.ID),
		ActivePaneRef: PaneRef(ws.ID, tab.ID, tab.ActivePaneID),
		ID:            tab.ID,
		WorkspaceID:   ws.ID,
		Index:         tabIdx,
		Title:         tabTitleLocked(ws, tab),
		Active:        tab == ws.WorkspaceTab,
		ActivePaneID:  tab.ActivePaneID,
		ZoomedPaneID:  tab.ZoomedPaneID,
		PaneCount:     len(tab.allPaneIDs()),
		HiddenCount:   len(tab.Hidden),
	}
	m.mu.Unlock()

	if meta != nil {
		insp := terminal.InspectSnapshot(*meta)
		paneInfo.Foreground = insp.Foreground
		if insp.Agent != "" {
			paneInfo.DetectedAgent = &daemon.MuxAgentBadge{ID: insp.Agent, Name: insp.AgentName}
		}
	}
	m.emitChange()
	return daemon.MuxNewTabResponse{Tab: tabInfo, Pane: paneInfo}, nil
}

func (m *WorkspaceManager) muxListTabs(req daemon.MuxListTabsRequest) (daemon.MuxListTabsResponse, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ws := m.findWorkspaceByTargetLocked(req.Workspace)
	if ws == nil {
		return daemon.MuxListTabsResponse{}, notFoundControl("workspace not found")
	}
	return daemon.MuxListTabsResponse{
		WorkspaceID: ws.ID,
		Tabs:        m.wsTabsInfoLocked(ws),
	}, nil
}

func (m *WorkspaceManager) muxSwitchTab(req daemon.MuxSwitchTabRequest) (daemon.MuxOKResponse, error) {
	m.mu.Lock()
	ws, tab, err := m.resolveWorkspaceAndTabLocked(req.Workspace, req.Tab)
	if err != nil {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, err
	}
	m.activeWSID = ws.ID
	ws.WorkspaceTab = tab
	wsID, tabID, paneID := ws.ID, tab.ID, tab.ActivePaneID
	paneUID := ""
	if ap := ws.Panes[paneID]; ap != nil {
		paneUID = ap.UID
	}
	m.mu.Unlock()
	m.emitChange()
	return daemon.MuxOKResponse{
		OK:           true,
		WorkspaceRef: WorkspaceRef(wsID),
		TabRef:       TabRef(wsID, tabID),
		PaneRef:      PaneRef(wsID, tabID, paneID),
		PaneUID:      paneUID,
		WorkspaceID:  wsID,
		TabID:        tabID,
		PaneID:       paneID,
	}, nil
}

func (m *WorkspaceManager) muxRenameTab(req daemon.MuxRenameRequest) (daemon.MuxOKResponse, error) {
	m.mu.Lock()
	ws, tab, err := m.resolveWorkspaceAndTabLocked(req.Workspace, req.Tab)
	if err != nil {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, err
	}
	tab.Title = strings.TrimSpace(req.Title)
	wsID, tabID := ws.ID, tab.ID
	m.mu.Unlock()
	m.emitChange()
	return daemon.MuxOKResponse{
		OK:           true,
		WorkspaceRef: WorkspaceRef(wsID),
		TabRef:       TabRef(wsID, tabID),
		WorkspaceID:  wsID,
		TabID:        tabID,
	}, nil
}

func (m *WorkspaceManager) muxKillTab(req daemon.MuxKillTabRequest) (daemon.MuxOKResponse, error) {
	m.mu.Lock()
	ws, tab, err := m.resolveWorkspaceAndTabLocked(req.Workspace, req.Tab)
	if err != nil {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, err
	}
	if !req.Force {
		for _, id := range tab.allPaneIDs() {
			if busy, reason := paneBusyForMuxLocked(ws.Panes[id]); busy {
				m.mu.Unlock()
				return daemon.MuxOKResponse{}, busyControl(reason)
			}
		}
	}
	wsID, tabID := ws.ID, tab.ID
	m.mu.Unlock()
	if err := m.CloseWorkspaceTab(wsID, tabID); err != nil {
		return daemon.MuxOKResponse{}, invalidControl(err.Error())
	}
	return daemon.MuxOKResponse{
		OK:           true,
		WorkspaceRef: WorkspaceRef(wsID),
		TabRef:       TabRef(wsID, tabID),
		WorkspaceID:  wsID,
		TabID:        tabID,
	}, nil
}

// --- Rename Workspace / Rename Pane / Respawn Pane / Swap Pane ---

func (m *WorkspaceManager) muxRenameWorkspace(req daemon.MuxRenameRequest) (daemon.MuxOKResponse, error) {
	target := req.Workspace
	if target == "" {
		target = req.Target
	}
	m.mu.Lock()
	ws := m.findWorkspaceByTargetLocked(target)
	if ws == nil {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, notFoundControl("workspace not found")
	}
	ws.Title = strings.TrimSpace(req.Title)
	wsID := ws.ID
	m.mu.Unlock()
	m.emitChange()
	return daemon.MuxOKResponse{OK: true, WorkspaceID: wsID}, nil
}
