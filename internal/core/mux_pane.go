package core

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"dodo/internal/daemon"
	"dodo/internal/terminal"
)

// --- Split ---

func (m *WorkspaceManager) muxSplit(req daemon.MuxSplitRequest) (daemon.MuxSplitResponse, error) {
	axis := SplitHorizontal
	if strings.EqualFold(strings.TrimSpace(req.Axis), "vertical") {
		axis = SplitVertical
	}
	kind := PaneTerminal
	if req.Kind != "" {
		k, ok := NormalizePaneKind(strings.ToLower(strings.TrimSpace(req.Kind)))
		if !ok {
			return daemon.MuxSplitResponse{}, invalidControl("unknown pane kind " + req.Kind)
		}
		kind = k
	}
	ratio := req.Ratio
	if ratio <= 0 {
		ratio = 0.50
	}

	req.Target = m.preResolveAgentPredicate(req.Target)
	opts := terminalSpawnOpts{
		Title: strings.TrimSpace(req.Title),
		Cmd:   strings.TrimSpace(req.Cmd),
	}
	if req.Agent != "" {
		m.mu.RLock()
		ws, _, err := m.resolveTargetLocked(req.Target)
		if err != nil {
			m.mu.RUnlock()
			return daemon.MuxSplitResponse{}, err
		}
		root := ws.Root
		extraPaths := append([]string(nil), m.cfg.ExtraPaths...)
		m.mu.RUnlock()
		if err := m.resolveHookedProgram(root, extraPaths, req.Agent, kind, &opts); err != nil {
			return daemon.MuxSplitResponse{}, err
		}
	}
	m.mu.Lock()
	ws, target, err := m.resolveTargetLocked(req.Target)
	if err != nil {
		m.mu.Unlock()
		return daemon.MuxSplitResponse{}, err
	}
	spawnDir := strings.TrimSpace(req.Dir)
	if spawnDir != "" {
		if !filepath.IsAbs(spawnDir) {
			spawnDir = filepath.Join(ws.Root, spawnDir)
		}
		spawnDir = filepath.Clean(spawnDir)
		st, statErr := os.Stat(spawnDir)
		if statErr != nil || !st.IsDir() {
			m.mu.Unlock()
			return daemon.MuxSplitResponse{}, invalidControl(fmt.Sprintf("invalid directory %q", req.Dir))
		}
	}
	opts.Dir = spawnDir
	tab := target.tab
	prevActive := tab.ActivePaneID
	p := m.splitPaneWithOptsLocked(ws, target, axis, kind, ratio, req.Before, opts)
	if req.Focus != nil && !*req.Focus {
		tab.ActivePaneID = prevActive
	}
	info, meta := m.paneInfoLocked(ws, p)
	m.mu.Unlock()

	if meta != nil {
		insp := terminal.InspectSnapshot(*meta)
		info.Foreground = insp.Foreground
		if insp.Agent != "" {
			info.DetectedAgent = &daemon.MuxAgentBadge{ID: insp.Agent, Name: insp.AgentName}
		}
	}
	m.emitChange()
	return daemon.MuxSplitResponse{Pane: info}, nil
}

// --- Focus / Zoom / Resize / Layout ---

func (m *WorkspaceManager) muxFocus(req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
	req.Target = m.preResolveAgentPredicate(req.Target)
	m.mu.Lock()
	ws, p, err := m.resolveTargetLocked(req.Target)
	if err != nil {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, err
	}
	if p != nil {
		m.focusPaneLocked(ws, p)
	}
	paneID := ws.ActivePaneID
	wsID := ws.ID
	tabID := 0
	if ws.WorkspaceTab != nil {
		tabID = ws.WorkspaceTab.ID
	}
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

func (m *WorkspaceManager) muxZoom(req daemon.MuxZoomRequest) (daemon.MuxZoomResponse, error) {
	req.Target = m.preResolveAgentPredicate(req.Target)
	m.mu.Lock()
	ws, p, err := m.resolveTargetLocked(req.Target)
	if err != nil {
		m.mu.Unlock()
		return daemon.MuxZoomResponse{}, err
	}
	m.ensureVisibleLocked(p)
	tab := p.tab
	switch strings.ToLower(strings.TrimSpace(req.Mode)) {
	case "on":
		tab.ZoomedPaneID = p.ID
	case "off":
		tab.ZoomedPaneID = 0
	default:
		if tab.ZoomedPaneID == p.ID {
			tab.ZoomedPaneID = 0
		} else {
			tab.ZoomedPaneID = p.ID
		}
	}
	if tab.ZoomedPaneID > 0 {
		tab.ActivePaneID = tab.ZoomedPaneID
	}
	resp := daemon.MuxZoomResponse{
		WorkspaceID:  ws.ID,
		PaneID:       p.ID,
		Zoomed:       tab.ZoomedPaneID != 0,
		ZoomedPaneID: tab.ZoomedPaneID,
	}
	m.mu.Unlock()
	m.emitChange()
	return resp, nil
}

func (m *WorkspaceManager) muxResize(req daemon.MuxResizeRequest) (daemon.MuxOKResponse, error) {
	var dir NavDir
	switch strings.ToLower(strings.TrimSpace(req.Dir)) {
	case "left", "l":
		dir = DirLeft
	case "right", "r":
		dir = DirRight
	case "up", "u":
		dir = DirUp
	case "down", "d":
		dir = DirDown
	default:
		return daemon.MuxOKResponse{}, invalidControl("invalid resize direction " + req.Dir)
	}
	step := req.Step
	if step <= 0 {
		step = 0.05
	}
	req.Target = m.preResolveAgentPredicate(req.Target)
	m.mu.Lock()
	ws, p, err := m.resolveTargetLocked(req.Target)
	if err != nil {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, err
	}
	ok := ResizePane(p.tab.Layout, p.ID, dir, step)
	wsID, tabID, paneID, paneUID := ws.ID, p.tab.ID, p.ID, p.UID
	m.mu.Unlock()
	if ok {
		m.emitChange()
	}
	return daemon.MuxOKResponse{
		OK:           ok,
		WorkspaceRef: WorkspaceRef(wsID),
		TabRef:       TabRef(wsID, tabID),
		PaneRef:      PaneRef(wsID, tabID, paneID),
		PaneUID:      paneUID,
		WorkspaceID:  wsID,
		TabID:        tabID,
		PaneID:       paneID,
	}, nil
}

func (m *WorkspaceManager) muxLayout(req daemon.MuxLayoutRequest) (daemon.MuxOKResponse, error) {
	preset := LayoutPreset(strings.ToLower(strings.TrimSpace(req.Preset)))
	switch preset {
	case "columns":
		preset = PresetEvenH
	case "rows":
		preset = PresetEvenV
	}
	m.mu.Lock()
	ws, tab, err := m.resolveWorkspaceAndTabLocked(req.Workspace, req.Tab)
	if err != nil {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, err
	}
	node, err := BuildPresetLayout(tab.Layout.LeafIDs(), preset)
	if err != nil {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, invalidControl(err.Error())
	}
	tab.Layout = node
	tab.ZoomedPaneID = 0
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

// --- Kill Pane / Kill Workspace (with Busy Safety Guard) ---

func (m *WorkspaceManager) muxKillPane(req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
	req.Target = m.preResolveAgentPredicate(req.Target)
	m.mu.Lock()
	ws, p, err := m.resolveTargetLocked(req.Target)
	if err != nil {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, err
	}
	if !req.Force {
		if busy, reason := paneBusyForMuxLocked(p); busy {
			m.mu.Unlock()
			return daemon.MuxOKResponse{}, busyControl(reason)
		}
	}
	wsID, paneID := ws.ID, p.ID
	err = m.closePaneLocked(ws, paneID)
	m.mu.Unlock()
	if err != nil {
		return daemon.MuxOKResponse{}, invalidControl(err.Error())
	}
	m.emitChange()
	return daemon.MuxOKResponse{OK: true, WorkspaceID: wsID, PaneID: paneID}, nil
}

// --- Hide / Show / Toggle (Dodo Keep-Alive Companion Feature) ---

func (m *WorkspaceManager) muxHide(req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
	req.Target = m.preResolveAgentPredicate(req.Target)
	m.mu.Lock()
	ws, p, err := m.resolveTargetLocked(req.Target)
	if err != nil {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, err
	}
	if err := m.hidePaneLocked(p); err != nil {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, invalidControl(err.Error())
	}
	wsID, paneID := ws.ID, p.ID
	m.mu.Unlock()
	m.emitChange()
	return daemon.MuxOKResponse{OK: true, WorkspaceID: wsID, PaneID: paneID}, nil
}

func (m *WorkspaceManager) muxShow(req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
	req.Target = m.preResolveAgentPredicate(req.Target)
	m.mu.Lock()
	ws, p, err := m.resolveTargetLocked(req.Target)
	if err != nil {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, err
	}
	m.focusPaneLocked(ws, p)
	wsID, paneID := ws.ID, p.ID
	m.mu.Unlock()
	m.emitChange()
	return daemon.MuxOKResponse{OK: true, WorkspaceID: wsID, PaneID: paneID}, nil
}

func (m *WorkspaceManager) muxToggle(req daemon.MuxToggleRequest) (daemon.MuxOKResponse, error) {
	kind, ok := NormalizePaneKind(strings.ToLower(strings.TrimSpace(req.Kind)))
	if !ok {
		return daemon.MuxOKResponse{}, invalidControl("unknown pane kind " + req.Kind)
	}
	m.mu.Lock()
	ws := m.findWorkspaceByTargetLocked(req.Workspace)
	if ws == nil {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, notFoundControl("workspace not found")
	}
	var msg string
	var paneID, tabID int
	var paneUID string
	if p := ws.FindPaneByKind(kind); p != nil && len(ws.Layout.LeafIDs()) > 1 {
		paneID = p.ID
		paneUID = p.UID
		if p.tab != nil {
			tabID = p.tab.ID
		}
		if err := m.hidePaneLocked(p); err != nil {
			m.mu.Unlock()
			return daemon.MuxOKResponse{}, invalidControl(err.Error())
		}
		msg = "hidden"
	} else {
		p := m.openKindLocked(ws, kind)
		paneID = p.ID
		paneUID = p.UID
		if p.tab != nil {
			tabID = p.tab.ID
		}
		msg = "shown"
	}
	wsID := ws.ID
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
		Message:      msg,
	}, nil
}

func (m *WorkspaceManager) muxRenamePane(req daemon.MuxRenameRequest) (daemon.MuxOKResponse, error) {
	req.Target = m.preResolveAgentPredicate(req.Target)
	m.mu.Lock()
	ws, p, err := m.resolveTargetLocked(req.Target)
	if err != nil {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, err
	}
	title := strings.TrimSpace(req.Title)
	m.applyPaneRenameLocked(p, title)
	wsID, paneID := ws.ID, p.ID
	m.mu.Unlock()
	m.emitChange()
	return daemon.MuxOKResponse{OK: true, WorkspaceID: wsID, PaneID: paneID}, nil
}

func (m *WorkspaceManager) muxRespawnPane(req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
	req.Target = m.preResolveAgentPredicate(req.Target)
	m.mu.Lock()
	ws, p, err := m.resolveTargetLocked(req.Target)
	if err != nil {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, err
	}
	if p.Kind != PaneTerminal {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, invalidControl("respawn-pane only supports terminal panes")
	}
	if !req.Force {
		if busy, reason := paneBusyForMuxLocked(p); busy {
			m.mu.Unlock()
			return daemon.MuxOKResponse{}, busyControl(reason)
		}
	}
	var dir, title string
	var oldSess *terminal.Session
	if old := p.ActiveTerminal(); old != nil {
		dir = old.Dir
		if tTitle, tCustom := old.TitleSnapshot(); tCustom {
			title = tTitle
		}
		for i, tab := range p.Terms {
			if tab == old {
				p.Terms = append(p.Terms[:i], p.Terms[i+1:]...)
				oldSess = old.Session
				break
			}
		}
	}
	m.spawnTerminalTabWithOptsLocked(ws, p, terminalSpawnOpts{Dir: dir, Title: title})
	wsID, paneID := ws.ID, p.ID
	m.mu.Unlock()
	if oldSess != nil {
		go oldSess.Close()
	}
	m.emitChange()
	return daemon.MuxOKResponse{OK: true, WorkspaceID: wsID, PaneID: paneID}, nil
}

func (m *WorkspaceManager) muxSwapPane(req daemon.MuxSwapPaneRequest) (daemon.MuxOKResponse, error) {
	if strings.TrimSpace(req.Target) == "" {
		return daemon.MuxOKResponse{}, invalidControl("swap-pane requires a target pane")
	}
	req.Source = m.preResolveAgentPredicate(req.Source)
	req.Target = m.preResolveAgentPredicate(req.Target)
	m.mu.Lock()
	wsA, pA, err := m.resolveTargetLocked(req.Source)
	if err != nil {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, err
	}
	wsB, pB, err := m.resolveTargetLocked(req.Target)
	if err != nil {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, err
	}
	if wsA != wsB {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, invalidControl("cannot swap panes across different workspaces")
	}
	if pA.ID == pB.ID {
		m.mu.Unlock()
		return daemon.MuxOKResponse{OK: true, WorkspaceID: wsA.ID, PaneID: pA.ID}, nil
	}
	m.ensureVisibleLocked(pA)
	m.ensureVisibleLocked(pB)
	leafA := pA.tab.Layout.FindLeaf(pA.ID)
	leafB := pB.tab.Layout.FindLeaf(pB.ID)
	if leafA == nil || leafB == nil {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, invalidControl("cannot locate panes in layout")
	}
	tabA, tabB := pA.tab, pB.tab
	leafA.PaneID, leafB.PaneID = pB.ID, pA.ID
	pA.tab, pB.tab = tabB, tabA
	if tabA != tabB {
		if tabA.ActivePaneID == pA.ID {
			tabA.ActivePaneID = pB.ID
		}
		if tabB.ActivePaneID == pB.ID {
			tabB.ActivePaneID = pA.ID
		}
		if tabA.ZoomedPaneID == pA.ID {
			tabA.ZoomedPaneID = 0
		}
		if tabB.ZoomedPaneID == pB.ID {
			tabB.ZoomedPaneID = 0
		}
	}
	wsID, paneID := wsA.ID, pA.ID
	m.mu.Unlock()
	m.emitChange()
	return daemon.MuxOKResponse{OK: true, WorkspaceID: wsID, PaneID: paneID}, nil
}

// --- Open File in Files Pane ---

func (m *WorkspaceManager) muxOpen(ctx context.Context, req daemon.MuxOpenRequest) (daemon.MuxOpenResponse, error) {
	if strings.TrimSpace(req.Path) == "" {
		return daemon.MuxOpenResponse{}, invalidControl("file path is required")
	}
	m.mu.Lock()
	var ws *Workspace
	var p *Pane
	if strings.TrimSpace(req.Target) != "" {
		var err error
		ws, p, err = m.resolveTargetLocked(req.Target)
		if err != nil {
			m.mu.Unlock()
			return daemon.MuxOpenResponse{}, err
		}
	} else {
		ws = m.activeWorkspaceLocked()
		if ws == nil {
			m.mu.Unlock()
			return daemon.MuxOpenResponse{}, notFoundControl("no active workspace")
		}
	}
	if p == nil || p.Kind != PaneFiles {
		p = m.openKindLocked(ws, PaneFiles)
	} else {
		m.focusPaneLocked(ws, p)
	}
	fc := p.Files
	if fc == nil {
		fc = ws.Files
	}
	wsID, paneID := ws.ID, p.ID
	m.mu.Unlock()

	if err := fc.OpenFile(ctx, req.Path); err != nil {
		return daemon.MuxOpenResponse{}, invalidControl(err.Error())
	}
	m.emitChange()
	return daemon.MuxOpenResponse{
		OK:          true,
		WorkspaceID: wsID,
		PaneID:      paneID,
		Path:        fc.Snapshot().RelPath,
		Line:        req.Line,
	}, nil
}

// --- Balance / Break / Join / Sync Input / Floating Popup ---

func (m *WorkspaceManager) muxBalanceLayout(req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
	m.mu.Lock()
	ws := m.findWorkspaceByTargetLocked(req.Target)
	if ws == nil || ws.WorkspaceTab == nil || ws.Layout == nil {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, notFoundControl("workspace not found")
	}
	ws.Layout.BalanceRatios()
	ws.ZoomedPaneID = 0
	wsID, tabID, paneID := ws.ID, ws.WorkspaceTab.ID, ws.ActivePaneID
	m.mu.Unlock()
	m.emitChange()
	return daemon.MuxOKResponse{
		OK:           true,
		WorkspaceRef: WorkspaceRef(wsID),
		TabRef:       TabRef(wsID, tabID),
		PaneRef:      PaneRef(wsID, tabID, paneID),
		WorkspaceID:  wsID,
		TabID:        tabID,
		PaneID:       paneID,
	}, nil
}

func (m *WorkspaceManager) muxBreakPane(req daemon.MuxBreakPaneRequest) (daemon.MuxBreakPaneResponse, error) {
	req.Target = m.preResolveAgentPredicate(req.Target)
	m.mu.RLock()
	ws, p, err := m.resolveTargetLocked(req.Target)
	if err != nil {
		m.mu.RUnlock()
		return daemon.MuxBreakPaneResponse{}, err
	}
	wsID, paneID := ws.ID, p.ID
	m.mu.RUnlock()

	newTab, err := m.BreakPane(paneID, req.Title)
	if err != nil {
		return daemon.MuxBreakPaneResponse{}, invalidControl(err.Error())
	}

	m.mu.RLock()
	var tabInfo daemon.MuxTabInfo
	var paneInfo daemon.MuxPaneInfo
	for _, w := range m.workspaces {
		if w.ID == wsID {
			for i, t := range w.tabs {
				if t.ID == newTab.ID {
					tabInfo = daemon.MuxTabInfo{
						Ref:           TabRef(w.ID, t.ID),
						UID:           t.UID,
						WorkspaceRef:  WorkspaceRef(w.ID),
						ActivePaneRef: PaneRef(w.ID, t.ID, t.ActivePaneID),
						ID:            t.ID,
						WorkspaceID:   w.ID,
						Index:         i + 1,
						Title:         tabTitleLocked(w, t),
						Active:        t == w.WorkspaceTab,
						ActivePaneID:  t.ActivePaneID,
						ZoomedPaneID:  t.ZoomedPaneID,
						PaneCount:     len(t.allPaneIDs()),
						HiddenCount:   len(t.Hidden),
					}
					break
				}
			}
			if pp := w.Panes[paneID]; pp != nil {
				paneInfo, _ = m.paneInfoLocked(w, pp)
			}
			break
		}
	}
	m.mu.RUnlock()
	return daemon.MuxBreakPaneResponse{
		OK:          true,
		WorkspaceID: wsID,
		Tab:         tabInfo,
		Pane:        paneInfo,
	}, nil
}

func (m *WorkspaceManager) muxJoinPane(req daemon.MuxJoinPaneRequest) (daemon.MuxOKResponse, error) {
	if strings.TrimSpace(req.Source) == "" {
		return daemon.MuxOKResponse{}, invalidControl("source pane target is required")
	}
	req.Source = m.preResolveAgentPredicate(req.Source)
	req.Target = m.preResolveAgentPredicate(req.Target)
	m.mu.RLock()
	wsSrc, pSrc, err := m.resolveTargetLocked(req.Source)
	if err != nil {
		m.mu.RUnlock()
		return daemon.MuxOKResponse{}, err
	}
	_, pDst, err := m.resolveTargetLocked(req.Target)
	if err != nil {
		m.mu.RUnlock()
		return daemon.MuxOKResponse{}, err
	}
	wsID, srcID, dstID, srcUID := wsSrc.ID, pSrc.ID, pDst.ID, pSrc.UID
	m.mu.RUnlock()

	axis := SplitHorizontal
	switch strings.ToLower(strings.TrimSpace(req.Axis)) {
	case "vertical", "v", "down", "up", "rows":
		axis = SplitVertical
	}
	if err := m.JoinPane(srcID, dstID, axis, req.Ratio, req.Before); err != nil {
		return daemon.MuxOKResponse{}, invalidControl(err.Error())
	}
	paneRef := m.PaneRefByID(srcID)
	tabID := 0
	m.mu.RLock()
	if _, sp, err := m.findPaneByIDLocked(srcID); err == nil && sp != nil && sp.tab != nil {
		tabID = sp.tab.ID
	}
	m.mu.RUnlock()
	return daemon.MuxOKResponse{
		OK:           true,
		WorkspaceRef: WorkspaceRef(wsID),
		TabRef:       TabRef(wsID, tabID),
		PaneRef:      paneRef,
		PaneUID:      srcUID,
		WorkspaceID:  wsID,
		TabID:        tabID,
		PaneID:       srcID,
	}, nil
}

func (m *WorkspaceManager) muxSyncInput(req daemon.MuxSyncInputRequest) (daemon.MuxSyncInputResponse, error) {
	m.mu.Lock()
	ws := m.findWorkspaceByTargetLocked(req.Target)
	if ws == nil || ws.WorkspaceTab == nil {
		m.mu.Unlock()
		return daemon.MuxSyncInputResponse{}, notFoundControl("workspace not found")
	}
	switch strings.ToLower(strings.TrimSpace(req.Mode)) {
	case "on", "true", "1", "enable":
		ws.WorkspaceTab.SyncInput = true
	case "off", "false", "0", "disable":
		ws.WorkspaceTab.SyncInput = false
	default:
		ws.WorkspaceTab.SyncInput = !ws.WorkspaceTab.SyncInput
	}
	resp := daemon.MuxSyncInputResponse{
		OK:          true,
		WorkspaceID: ws.ID,
		TabID:       ws.WorkspaceTab.ID,
		SyncInput:   ws.WorkspaceTab.SyncInput,
	}
	m.mu.Unlock()
	m.emitChange()
	return resp, nil
}

func (m *WorkspaceManager) muxPopup(req daemon.MuxPopupRequest) (daemon.MuxPopupResponse, error) {
	m.mu.RLock()
	ws := m.findWorkspaceByTargetLocked(req.Target)
	wsID := 0
	if ws != nil {
		wsID = ws.ID
	}
	m.mu.RUnlock()
	if wsID == 0 {
		return daemon.MuxPopupResponse{}, notFoundControl("workspace not found")
	}
	if req.Close {
		m.ClosePopup(wsID)
		return daemon.MuxPopupResponse{OK: true, WorkspaceID: wsID, Visible: false}, nil
	}
	fp, err := m.OpenOrTogglePopup(PopupOptions{
		WorkspaceID: wsID,
		Cmd:         req.Cmd,
		Dir:         req.Dir,
		Title:       req.Title,
		WidthPct:    req.WidthPct,
		HeightPct:   req.HeightPct,
		CloseOnExit: req.CloseOnExit,
		Toggle:      req.Toggle,
	})
	if err != nil {
		return daemon.MuxPopupResponse{}, invalidControl(err.Error())
	}
	resp := daemon.MuxPopupResponse{
		OK:          true,
		WorkspaceID: wsID,
		Visible:     fp != nil && fp.Visible,
	}
	if fp != nil && fp.Pane != nil {
		resp.Pane = &daemon.MuxPaneInfo{
			PaneID:      fp.Pane.ID,
			UID:         fp.Pane.UID,
			WorkspaceID: wsID,
			Kind:        string(PaneTerminal),
			Title:       fp.Title,
		}
	}
	return resp, nil
}
