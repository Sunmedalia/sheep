package core

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"dodo/internal/daemon"
)

func (m *WorkspaceManager) resolveWorkspaceTabLocked(wsID, tabID int) (*Workspace, *WorkspaceTab) {
	var ws *Workspace
	if wsID > 0 {
		for _, cand := range m.workspaces {
			if cand.ID == wsID {
				ws = cand
				break
			}
		}
	}
	if ws == nil {
		ws = m.activeWorkspaceLocked()
	}
	if ws == nil {
		return nil, nil
	}
	var tab *WorkspaceTab
	if tabID > 0 {
		for _, t := range ws.tabs {
			if t.ID == tabID {
				tab = t
				break
			}
		}
	}
	if tab == nil {
		tab = ws.WorkspaceTab
	}
	if tab == nil && len(ws.tabs) > 0 {
		tab = ws.tabs[0]
	}
	return ws, tab
}

func activePaneInTab(ws *Workspace, tab *WorkspaceTab) *Pane {
	if ws == nil || tab == nil {
		return nil
	}
	if p := ws.Panes[tab.ActivePaneID]; p != nil {
		return p
	}
	for _, id := range tab.Layout.LeafIDs() {
		if p := ws.Panes[id]; p != nil {
			tab.ActivePaneID = id
			return p
		}
	}
	return nil
}

func findPaneByKindInTab(ws *Workspace, tab *WorkspaceTab, kind PaneKind) *Pane {
	if ws == nil || tab == nil {
		return nil
	}
	for _, id := range tab.Layout.LeafIDs() {
		if p := ws.Panes[id]; p != nil && p.Kind == kind {
			return p
		}
	}
	return nil
}

func (m *WorkspaceManager) openKindInTabLocked(ws *Workspace, tab *WorkspaceTab, kind PaneKind, compact ...bool) *Pane {
	tab.ZoomedPaneID = 0
	p := findPaneByKindInTab(ws, tab, kind)
	if p == nil {
		if idx := tab.hiddenIndexByKind(kind); idx >= 0 {
			p = ws.Panes[tab.Hidden[idx].PaneID]
			m.ensureVisibleLocked(p)
		}
	}
	if p == nil {
		target, axis, ratio := m.companionSlotLocked(tab)
		if len(compact) > 0 && compact[0] && tab.Layout.IsLeaf() {
			axis = SplitVertical
		}
		p = m.newPaneWithOptsLocked(ws, tab, kind, terminalSpawnOpts{interactive: m.uiAttached.Load()})
		tab.Layout.SplitLeafAt(target, axis, p.ID, ratio, false)
	} else if kind == PaneDiff {
		go func() {
			_ = ws.Review.RefreshFromGit(context.Background())
			m.emitChange()
		}()
	}
	tab.ActivePaneID = p.ID
	return p
}

// FocusPaneInTab focuses paneID inside its owning tab (restoring if hidden)
// WITHOUT changing global m.activeWSID or ws.WorkspaceTab.
func (m *WorkspaceManager) FocusPaneInTab(paneID int) bool {
	m.mu.Lock()
	for _, ws := range m.workspaces {
		if p := ws.Panes[paneID]; p != nil && p.tab != nil {
			m.ensureVisibleLocked(p)
			p.tab.ActivePaneID = p.ID
			if p.tab.ZoomedPaneID != p.ID {
				p.tab.ZoomedPaneID = 0
			}
			m.publishEvent(daemon.MuxEvent{Type: "pane.focused", WorkspaceID: ws.ID, TabID: p.tab.ID, PaneID: p.ID})
			m.mu.Unlock()
			m.emitChange()
			return true
		}
	}
	m.mu.Unlock()
	return false
}

// RestorePaneInTab brings a hidden pane back into its tab and focuses it
// without mutating global m.activeWSID or ws.WorkspaceTab.
func (m *WorkspaceManager) RestorePaneInTab(paneID int) bool {
	return m.FocusPaneInTab(paneID)
}

// FocusPaneByIDIn focuses paneID and returns its owning workspace, tab ID, and pane.
// When mutateGlobal is false (independent multi-client mode), global m.activeWSID and
// ws.WorkspaceTab are left untouched so other attached clients are not disturbed.
// Apply zoom under the same lock as focus so synced input never sees an
// intermediate unzoomed tab when returning from a notification.
func (m *WorkspaceManager) FocusPaneByIDIn(paneID int, mutateGlobal, zoom bool) (*Workspace, int, *Pane) {
	if paneID <= 0 {
		return nil, 0, nil
	}
	m.mu.Lock()
	for _, ws := range m.workspaces {
		if p := ws.Panes[paneID]; p != nil {
			tabID := 0
			if p.tab != nil {
				tabID = p.tab.ID
			}
			if mutateGlobal {
				m.focusPaneLocked(ws, p)
			} else if p.tab != nil {
				m.ensureVisibleLocked(p)
				p.tab.ActivePaneID = p.ID
				m.publishEvent(daemon.MuxEvent{Type: "pane.focused", WorkspaceID: ws.ID, TabID: p.tab.ID, PaneID: p.ID})
			}
			if p.tab != nil {
				p.tab.ZoomedPaneID = 0
				if zoom {
					p.tab.ZoomedPaneID = p.ID
				}
			}
			m.mu.Unlock()
			m.emitChange()
			return ws, tabID, p
		}
	}
	m.mu.Unlock()
	return nil, 0, nil
}

// JumpToPendingPermissionIn locates the first pane with a pending permission request,
// focuses it inside its tab, and returns (ws, tabID, pane, perm). When mutateGlobal is
// false, global m.activeWSID and ws.WorkspaceTab are left untouched.
func (m *WorkspaceManager) JumpToPendingPermissionIn(mutateGlobal bool) (*Workspace, int, *Pane, *PendingPermission) {
	m.mu.Lock()
	for _, ws := range m.workspaces {
		for _, tab := range ws.tabs {
			for _, id := range tab.allPaneIDs() {
				p := ws.Panes[id]
				if p == nil {
					continue
				}
				var perm *PendingPermission
				if p.Agent != nil {
					snap := p.Agent.summary()
					if len(snap.Permissions) > 0 {
						perm = snap.Permissions[0]
					}
				}
				if perm == nil {
					if ext := p.ExternalAgentStatus(); ext != nil && ext.State == "permission" {
						title := ext.Message
						if title == "" {
							title = ext.Agent + " waiting for approval"
						}
						perm = &PendingPermission{
							ID:        fmt.Sprintf("ext-perm-%d", p.ID),
							AgentName: ext.Agent,
							ToolName:  ext.Tool,
							Title:     title,
							CreatedAt: ext.UpdatedAt,
						}
					}
				}
				if perm == nil {
					continue
				}
				if mutateGlobal {
					m.focusPaneLocked(ws, p)
				} else {
					m.ensureVisibleLocked(p)
					tab.ActivePaneID = p.ID
				}
				tab.ZoomedPaneID = 0
				m.mu.Unlock()
				m.emitChange()
				return ws, tab.ID, p, perm
			}
		}
	}
	m.mu.Unlock()
	return nil, 0, nil, nil
}

// PaneStateFor reports whether kind is visible, hidden, or absent in (wsID, tabID).
func (m *WorkspaceManager) PaneStateFor(wsID, tabID int, kind PaneKind) PaneVisibility {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ws, tab := m.resolveWorkspaceTabLocked(wsID, tabID)
	if ws == nil || tab == nil {
		return PaneAbsent
	}
	if findPaneByKindInTab(ws, tab, kind) != nil {
		return PaneVisible
	}
	if tab.hiddenIndexByKind(kind) >= 0 {
		return PaneHidden
	}
	return PaneAbsent
}

// HiddenPanesFor returns the hidden panes of (wsID, tabID), most recent last.
func (m *WorkspaceManager) HiddenPanesFor(wsID, tabID int) []HiddenPane {
	m.mu.RLock()
	defer m.mu.RUnlock()
	_, tab := m.resolveWorkspaceTabLocked(wsID, tabID)
	if tab == nil {
		return nil
	}
	out := make([]HiddenPane, 0, len(tab.Hidden))
	for _, h := range tab.Hidden {
		out = append(out, *h)
	}
	return out
}

// TogglePaneIn toggles kind within (wsID, tabID) without mutating global active context.
func (m *WorkspaceManager) TogglePaneIn(wsID, tabID int, kind PaneKind, compact ...bool) *Pane {
	m.mu.Lock()
	ws, tab := m.resolveWorkspaceTabLocked(wsID, tabID)
	if ws == nil || tab == nil {
		m.mu.Unlock()
		return nil
	}
	if p := findPaneByKindInTab(ws, tab, kind); p != nil && tab.ActivePaneID == p.ID && len(tab.Layout.LeafIDs()) > 1 {
		_ = m.hidePaneLocked(p)
		active := activePaneInTab(ws, tab)
		m.mu.Unlock()
		m.emitChange()
		return active
	}
	p := m.openKindInTabLocked(ws, tab, kind, compact...)
	m.mu.Unlock()
	m.emitChange()
	return p
}

// TogglePaneVisibilityIn toggles kind visibility within (wsID, tabID).
func (m *WorkspaceManager) TogglePaneVisibilityIn(wsID, tabID int, kind PaneKind, compact ...bool) *Pane {
	m.mu.Lock()
	ws, tab := m.resolveWorkspaceTabLocked(wsID, tabID)
	if ws == nil || tab == nil {
		m.mu.Unlock()
		return nil
	}
	if p := findPaneByKindInTab(ws, tab, kind); p != nil && len(tab.Layout.LeafIDs()) > 1 {
		_ = m.hidePaneLocked(p)
		active := activePaneInTab(ws, tab)
		m.mu.Unlock()
		m.emitChange()
		return active
	}
	p := m.openKindInTabLocked(ws, tab, kind, compact...)
	m.mu.Unlock()
	m.emitChange()
	return p
}

// FocusKindIn ensures a pane of kind is visible and focused in (wsID, tabID).
func (m *WorkspaceManager) FocusKindIn(wsID, tabID int, kind PaneKind, compact ...bool) *Pane {
	m.mu.Lock()
	ws, tab := m.resolveWorkspaceTabLocked(wsID, tabID)
	if ws == nil || tab == nil {
		m.mu.Unlock()
		return nil
	}
	p := m.openKindInTabLocked(ws, tab, kind, compact...)
	m.mu.Unlock()
	m.emitChange()
	return p
}

// HideActivePaneIn hides the focused pane of (wsID, tabID).
func (m *WorkspaceManager) HideActivePaneIn(wsID, tabID int) error {
	m.mu.Lock()
	ws, tab := m.resolveWorkspaceTabLocked(wsID, tabID)
	if ws == nil || tab == nil {
		m.mu.Unlock()
		return fmt.Errorf("no active workspace")
	}
	p := ws.Panes[tab.ActivePaneID]
	if p == nil {
		m.mu.Unlock()
		return fmt.Errorf("pane p%d not found", tab.ActivePaneID)
	}
	err := m.hidePaneLocked(p)
	m.mu.Unlock()
	if err == nil {
		m.emitChange()
	}
	return err
}

// ToggleZoomIn maximizes or restores the active pane in (wsID, tabID).
func (m *WorkspaceManager) ToggleZoomIn(wsID, tabID int) bool {
	m.mu.Lock()
	ws, tab := m.resolveWorkspaceTabLocked(wsID, tabID)
	if ws == nil || tab == nil {
		m.mu.Unlock()
		return false
	}
	if tab.ZoomedPaneID == tab.ActivePaneID {
		tab.ZoomedPaneID = 0
	} else {
		tab.ZoomedPaneID = tab.ActivePaneID
	}
	zoomed := tab.ZoomedPaneID != 0
	m.mu.Unlock()
	m.emitChange()
	return zoomed
}

// NavigateIn moves pane focus spatially within (wsID, tabID).
func (m *WorkspaceManager) NavigateIn(wsID, tabID int, dir NavDir, canvas Rect) bool {
	m.mu.Lock()
	ws, tab := m.resolveWorkspaceTabLocked(wsID, tabID)
	if ws == nil || tab == nil || tab.ZoomedPaneID != 0 {
		m.mu.Unlock()
		return false
	}
	// A narrow viewport or Zen may render only one leaf. Navigate the full
	// split tree using this client's geometry, not the last rendered pane rects.
	rects, _ := tab.Layout.Layout(canvas, 0)
	nextID, ok := NavigateRects(rects, tab.ActivePaneID, dir)
	if ok {
		if ws.ID == m.activeWSID && tab == ws.WorkspaceTab && tab.ActivePaneID != 0 && tab.ActivePaneID != nextID {
			m.lastPaneID = tab.ActivePaneID
		}
		tab.ActivePaneID = nextID
		m.publishEvent(daemon.MuxEvent{Type: "pane.focused", WorkspaceID: ws.ID, TabID: tab.ID, PaneID: nextID})
	}
	m.mu.Unlock()
	if ok {
		m.emitChange()
	}
	return ok
}

// ResizeActiveIn adjusts the focused pane's split ratio in (wsID, tabID).
func (m *WorkspaceManager) ResizeActiveIn(wsID, tabID int, dir NavDir, delta float64) bool {
	m.mu.Lock()
	ws, tab := m.resolveWorkspaceTabLocked(wsID, tabID)
	if ws == nil || tab == nil {
		m.mu.Unlock()
		return false
	}
	ok := ResizePane(tab.Layout, tab.ActivePaneID, dir, delta)
	m.mu.Unlock()
	if ok {
		m.emitChange()
	}
	return ok
}

// SplitActiveIn splits the active pane of (wsID, tabID) along axis with kind.
func (m *WorkspaceManager) SplitActiveIn(wsID, tabID int, axis SplitAxis, kind PaneKind) (*Pane, error) {
	return m.splitActiveIn(wsID, tabID, axis, kind, terminalSpawnOpts{})
}

// SplitProgramIn starts a resolved executable directly in a new terminal split.
func (m *WorkspaceManager) SplitProgramIn(wsID, tabID int, axis SplitAxis, path, title string) (*Pane, error) {
	if !filepath.IsAbs(path) {
		return nil, fmt.Errorf("expected absolute program path")
	}
	return m.splitActiveIn(wsID, tabID, axis, PaneTerminal, terminalSpawnOpts{program: path, Title: title})
}

func (m *WorkspaceManager) splitActiveIn(wsID, tabID int, axis SplitAxis, kind PaneKind, opts terminalSpawnOpts) (*Pane, error) {
	m.mu.Lock()
	ws, tab := m.resolveWorkspaceTabLocked(wsID, tabID)
	if ws == nil || tab == nil {
		m.mu.Unlock()
		return nil, fmt.Errorf("no active workspace")
	}
	target := activePaneInTab(ws, tab)
	if target == nil {
		m.mu.Unlock()
		return nil, fmt.Errorf("no active pane")
	}
	opts.interactive = m.uiAttached.Load()
	p := m.splitPaneWithOptsLocked(ws, target, axis, kind, 0.50, false, opts)
	m.mu.Unlock()
	m.emitChange()
	return p, nil
}

// AddTerminalTabIn adds a new shell sub-tab to the active/first terminal in (wsID, tabID).
func (m *WorkspaceManager) AddTerminalTabIn(wsID, tabID int) *TerminalTab {
	m.mu.Lock()
	ws, tab := m.resolveWorkspaceTabLocked(wsID, tabID)
	if ws == nil || tab == nil {
		m.mu.Unlock()
		return nil
	}
	p := activePaneInTab(ws, tab)
	if p == nil || p.Kind != PaneTerminal {
		p = findPaneByKindInTab(ws, tab, PaneTerminal)
	}
	if p == nil {
		if idx := tab.hiddenIndexByKind(PaneTerminal); idx >= 0 {
			p = ws.Panes[tab.Hidden[idx].PaneID]
			m.ensureVisibleLocked(p)
		}
	}
	if p == nil {
		p = m.openKindInTabLocked(ws, tab, PaneTerminal)
		m.mu.Unlock()
		m.emitChange()
		if p == nil {
			return nil
		}
		return p.ActiveTerminal()
	}
	tt := m.spawnTerminalTabWithOptsLocked(ws, p, terminalSpawnOpts{interactive: m.uiAttached.Load()})
	tab.ActivePaneID = p.ID
	m.mu.Unlock()
	m.emitChange()
	return tt
}

// ApplyLayoutPresetIn rearranges visible panes in (wsID, tabID).
func (m *WorkspaceManager) ApplyLayoutPresetIn(wsID, tabID int, preset LayoutPreset) error {
	m.mu.Lock()
	ws, tab := m.resolveWorkspaceTabLocked(wsID, tabID)
	if ws == nil || tab == nil {
		m.mu.Unlock()
		return fmt.Errorf("no active workspace")
	}
	ids := tab.Layout.LeafIDs()
	if len(ids) == 0 {
		m.mu.Unlock()
		return fmt.Errorf("no visible panes")
	}
	next, err := BuildPresetLayout(ids, preset)
	if err != nil {
		m.mu.Unlock()
		return err
	}
	tab.Layout = next
	if preset == PresetSingle {
		tab.ZoomedPaneID = tab.ActivePaneID
	} else {
		tab.ZoomedPaneID = 0
	}
	m.mu.Unlock()
	m.emitChange()
	return nil
}

// BalanceLayoutIn equalizes split ratios across (wsID, tabID)'s BSP tree.
func (m *WorkspaceManager) BalanceLayoutIn(wsID, tabID int) bool {
	m.mu.Lock()
	ws, tab := m.resolveWorkspaceTabLocked(wsID, tabID)
	if ws == nil || tab == nil || tab.Layout == nil {
		m.mu.Unlock()
		return false
	}
	tab.Layout.BalanceRatios()
	tab.ZoomedPaneID = 0
	m.mu.Unlock()
	m.emitChange()
	return true
}

// SwapActivePaneCycleIn swaps the active pane of (wsID, tabID) with its neighbor.
func (m *WorkspaceManager) SwapActivePaneCycleIn(wsID, tabID int, delta int) bool {
	m.mu.RLock()
	ws, tab := m.resolveWorkspaceTabLocked(wsID, tabID)
	if ws == nil || tab == nil {
		m.mu.RUnlock()
		return false
	}
	ids := tab.Layout.LeafIDs()
	if len(ids) < 2 {
		m.mu.RUnlock()
		return false
	}
	idx := 0
	for i, id := range ids {
		if id == tab.ActivePaneID {
			idx = i
			break
		}
	}
	otherIdx := ((idx+delta)%len(ids) + len(ids)) % len(ids)
	aID, bID := ids[idx], ids[otherIdx]
	m.mu.RUnlock()
	return m.SwapPanes(aID, bID) == nil
}

// ToggleSyncInputIn toggles synchronized terminal input broadcasting on (wsID, tabID).
func (m *WorkspaceManager) ToggleSyncInputIn(wsID, tabID int) bool {
	m.mu.Lock()
	ws, tab := m.resolveWorkspaceTabLocked(wsID, tabID)
	if ws == nil || tab == nil {
		m.mu.Unlock()
		return false
	}
	tab.SyncInput = !tab.SyncInput
	on := tab.SyncInput
	m.mu.Unlock()
	m.emitChange()
	return on
}

// RenameWorkspaceTabIn sets (wsID, tabID)'s custom title.
func (m *WorkspaceManager) RenameWorkspaceTabIn(wsID, tabID int, title string) {
	m.mu.Lock()
	ws, tab := m.resolveWorkspaceTabLocked(wsID, tabID)
	if ws != nil && tab != nil {
		tab.Title = strings.TrimSpace(title)
	}
	m.mu.Unlock()
	if ws != nil && tab != nil {
		m.emitChange()
	}
}

// NewWorkspaceTabIn opens a new tab of kind in wsID. When activateGlobal is
// false (independent multi-client mode), ws.WorkspaceTab is left unchanged so
// other clients viewing wsID are not disrupted.
func (m *WorkspaceManager) NewWorkspaceTabIn(wsID int, kind PaneKind, activateGlobal bool) (*Pane, int) {
	return m.newTabIn(wsID, kind, activateGlobal, terminalSpawnOpts{})
}

// NewProgramTabIn starts a resolved executable directly, without injecting
// keystrokes into a shell or interpreting the path as shell source.
func (m *WorkspaceManager) NewProgramTabIn(wsID int, path, title string, activateGlobal bool) (*Pane, int) {
	if !filepath.IsAbs(path) {
		return nil, 0
	}
	return m.newTabIn(wsID, PaneTerminal, activateGlobal, terminalSpawnOpts{program: path, Title: title})
}

func (m *WorkspaceManager) newTabIn(wsID int, kind PaneKind, activateGlobal bool, opts terminalSpawnOpts) (*Pane, int) {
	if kind == "" {
		kind = PaneAgent
	}
	m.mu.Lock()
	ws, _ := m.resolveWorkspaceTabLocked(wsID, 0)
	if ws == nil {
		m.mu.Unlock()
		return nil, 0
	}
	tab := &WorkspaceTab{ID: ws.nextTabID}
	ws.nextTabID++
	opts.interactive = m.uiAttached.Load()
	p := m.newPaneWithOptsLocked(ws, tab, kind, opts)
	tab.Layout = &LayoutNode{PaneID: p.ID}
	tab.ActivePaneID = p.ID
	ws.tabs = append(ws.tabs, tab)
	if activateGlobal {
		ws.WorkspaceTab = tab
	}
	newTabID := tab.ID
	m.mu.Unlock()
	m.emitChange()
	return p, newTabID
}

// BreakPaneIn moves paneID into a new tab of its workspace; when activateGlobal
// is false, global m.activeWSID and ws.WorkspaceTab are left untouched.
func (m *WorkspaceManager) BreakPaneIn(paneID int, tabTitle string, activateGlobal bool) (*WorkspaceTab, error) {
	m.mu.Lock()
	ws, p, err := m.findPaneByIDLocked(paneID)
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	srcTab := p.tab
	if srcTab == nil {
		m.mu.Unlock()
		return nil, fmt.Errorf("pane p%d is not attached to a tab", paneID)
	}
	if hi := srcTab.hiddenIndex(p.ID); hi >= 0 {
		srcTab.Hidden = append(srcTab.Hidden[:hi], srcTab.Hidden[hi+1:]...)
	} else {
		leaves := srcTab.Layout.LeafIDs()
		if len(leaves) <= 1 {
			m.mu.Unlock()
			return nil, fmt.Errorf("cannot break the sole visible pane of a tab")
		}
		nextLayout, removed := RemoveLeaf(srcTab.Layout, p.ID)
		if !removed || nextLayout == nil {
			m.mu.Unlock()
			return nil, fmt.Errorf("pane p%d not found in layout", paneID)
		}
		srcTab.Layout = nextLayout
		if srcTab.ActivePaneID == p.ID {
			if rem := srcTab.Layout.LeafIDs(); len(rem) > 0 {
				srcTab.ActivePaneID = rem[0]
			}
		}
		if srcTab.ZoomedPaneID == p.ID {
			srcTab.ZoomedPaneID = 0
		}
	}

	newTab := &WorkspaceTab{
		ID:           ws.nextTabID,
		UID:          NewEntityUID(UIDPrefixTab),
		Title:        strings.TrimSpace(tabTitle),
		Layout:       &LayoutNode{PaneID: p.ID},
		ActivePaneID: p.ID,
	}
	ws.nextTabID++
	p.tab = newTab
	ws.tabs = append(ws.tabs, newTab)
	if activateGlobal {
		ws.WorkspaceTab = newTab
		m.activeWSID = ws.ID
	}
	wsID, newTabID := ws.ID, newTab.ID
	m.mu.Unlock()

	m.publishEvent(daemon.MuxEvent{Type: "tab.created", WorkspaceID: wsID, TabID: newTabID, PaneID: paneID})
	m.emitChange()
	return newTab, nil
}

// JoinPaneIn moves srcPaneID into dstPaneID's tab and returns dstTabID. When
// activateGlobal is false, global m.activeWSID and wsDst.WorkspaceTab are left
// unchanged (unless srcTab became empty and was removed while active globally).
func (m *WorkspaceManager) JoinPaneIn(srcPaneID, dstPaneID int, axis SplitAxis, ratio float64, before bool, activateGlobal bool) (int, error) {
	if srcPaneID == dstPaneID {
		return 0, fmt.Errorf("cannot join a pane with itself")
	}
	m.mu.Lock()
	wsSrc, pSrc, err := m.findPaneByIDLocked(srcPaneID)
	if err != nil {
		m.mu.Unlock()
		return 0, err
	}
	wsDst, pDst, err := m.findPaneByIDLocked(dstPaneID)
	if err != nil {
		m.mu.Unlock()
		return 0, err
	}
	if wsSrc.ID != wsDst.ID {
		m.mu.Unlock()
		return 0, fmt.Errorf("cannot join panes across different workspaces")
	}
	srcTab := pSrc.tab
	dstTab := pDst.tab
	if srcTab == nil || dstTab == nil {
		m.mu.Unlock()
		return 0, fmt.Errorf("pane is not attached to a tab")
	}
	if srcTab == dstTab && len(srcTab.Layout.LeafIDs()) <= 1 {
		m.mu.Unlock()
		return 0, fmt.Errorf("source and destination are in the same single-pane tab")
	}
	m.ensureVisibleLocked(pDst)

	emptySrcTab := false
	if hi := srcTab.hiddenIndex(pSrc.ID); hi >= 0 {
		srcTab.Hidden = append(srcTab.Hidden[:hi], srcTab.Hidden[hi+1:]...)
	} else {
		leaves := srcTab.Layout.LeafIDs()
		if len(leaves) <= 1 {
			if len(srcTab.Hidden) > 0 {
				promoted := srcTab.Hidden[0]
				srcTab.Hidden = srcTab.Hidden[1:]
				srcTab.Layout = &LayoutNode{PaneID: promoted.PaneID}
				srcTab.ActivePaneID = promoted.PaneID
				srcTab.ZoomedPaneID = 0
			} else {
				emptySrcTab = true
			}
		} else {
			nextLayout, removed := RemoveLeaf(srcTab.Layout, pSrc.ID)
			if !removed || nextLayout == nil {
				m.mu.Unlock()
				return 0, fmt.Errorf("source pane p%d not found in layout", srcPaneID)
			}
			srcTab.Layout = nextLayout
			if srcTab.ActivePaneID == pSrc.ID {
				if rem := srcTab.Layout.LeafIDs(); len(rem) > 0 {
					srcTab.ActivePaneID = rem[0]
				}
			}
			if srcTab.ZoomedPaneID == pSrc.ID {
				srcTab.ZoomedPaneID = 0
			}
		}
	}

	if ratio <= 0 {
		ratio = 0.50
	}
	if !dstTab.Layout.SplitLeafAt(pDst.ID, axis, pSrc.ID, clampRatio(ratio), before) {
		m.mu.Unlock()
		return 0, fmt.Errorf("target pane p%d not found in layout", dstPaneID)
	}
	pSrc.tab = dstTab
	dstTab.ActivePaneID = pSrc.ID
	dstTab.ZoomedPaneID = 0

	if emptySrcTab && srcTab != dstTab {
		for i, t := range wsSrc.tabs {
			if t == srcTab {
				wsSrc.tabs = append(wsSrc.tabs[:i], wsSrc.tabs[i+1:]...)
				break
			}
		}
		if wsSrc.WorkspaceTab == srcTab {
			wsSrc.WorkspaceTab = dstTab
		}
	}
	if activateGlobal {
		wsDst.WorkspaceTab = dstTab
		m.activeWSID = wsDst.ID
	}
	dstTabID := dstTab.ID
	m.mu.Unlock()

	m.emitChange()
	return dstTabID, nil
}

// MovePaneToRootSplitIn moves srcPaneID (from the same tab or another tab in
// the same workspace) to wrap the root layout of (dstWSID, dstTabID) along axis.
func (m *WorkspaceManager) MovePaneToRootSplitIn(srcPaneID, dstWSID, dstTabID int, axis SplitAxis, ratio float64, before bool, activateGlobal bool) (int, error) {
	m.mu.Lock()
	wsSrc, pSrc, err := m.findPaneByIDLocked(srcPaneID)
	if err != nil {
		m.mu.Unlock()
		return 0, err
	}
	wsDst, dstTab := m.resolveWorkspaceTabLocked(dstWSID, dstTabID)
	if wsDst == nil || dstTab == nil || dstTab.Layout == nil {
		m.mu.Unlock()
		return 0, fmt.Errorf("destination tab not found")
	}
	if dstTabID > 0 && dstTab.ID != dstTabID {
		m.mu.Unlock()
		return 0, fmt.Errorf("destination tab t%d not found", dstTabID)
	}
	if wsSrc.ID != wsDst.ID {
		m.mu.Unlock()
		return 0, fmt.Errorf("cannot move pane across different workspaces")
	}
	srcTab := pSrc.tab
	if srcTab == nil {
		m.mu.Unlock()
		return 0, fmt.Errorf("pane is not attached to a tab")
	}
	if srcTab == dstTab && srcTab.hiddenIndex(pSrc.ID) < 0 && len(srcTab.Layout.LeafIDs()) < 2 {
		m.mu.Unlock()
		return 0, fmt.Errorf("cannot root-split the sole visible pane of a tab")
	}

	emptySrcTab := false
	if hi := srcTab.hiddenIndex(pSrc.ID); hi >= 0 {
		srcTab.Hidden = append(srcTab.Hidden[:hi], srcTab.Hidden[hi+1:]...)
	} else {
		leaves := srcTab.Layout.LeafIDs()
		if len(leaves) <= 1 {
			if len(srcTab.Hidden) > 0 {
				promoted := srcTab.Hidden[0]
				srcTab.Hidden = srcTab.Hidden[1:]
				srcTab.Layout = &LayoutNode{PaneID: promoted.PaneID}
				srcTab.ActivePaneID = promoted.PaneID
				srcTab.ZoomedPaneID = 0
			} else {
				emptySrcTab = true
			}
		} else {
			nextLayout, removed := RemoveLeaf(srcTab.Layout, pSrc.ID)
			if !removed || nextLayout == nil {
				m.mu.Unlock()
				return 0, fmt.Errorf("source pane p%d not found in layout", srcPaneID)
			}
			srcTab.Layout = nextLayout
			if srcTab.ActivePaneID == pSrc.ID {
				if rem := srcTab.Layout.LeafIDs(); len(rem) > 0 {
					srcTab.ActivePaneID = rem[0]
				}
			}
			if srcTab.ZoomedPaneID == pSrc.ID {
				srcTab.ZoomedPaneID = 0
			}
		}
	}

	if ratio <= 0 {
		ratio = 0.50
	}
	dstTab.Layout = WrapRootWithNode(dstTab.Layout, axis, &LayoutNode{PaneID: pSrc.ID}, ratio, before)
	pSrc.tab = dstTab
	dstTab.ActivePaneID = pSrc.ID
	dstTab.ZoomedPaneID = 0

	if emptySrcTab && srcTab != dstTab {
		for i, t := range wsSrc.tabs {
			if t == srcTab {
				wsSrc.tabs = append(wsSrc.tabs[:i], wsSrc.tabs[i+1:]...)
				break
			}
		}
		if wsSrc.WorkspaceTab == srcTab {
			wsSrc.WorkspaceTab = dstTab
		}
	}
	if activateGlobal {
		wsDst.WorkspaceTab = dstTab
		m.activeWSID = wsDst.ID
	}
	resTabID := dstTab.ID
	m.mu.Unlock()

	m.emitChange()
	return resTabID, nil
}

// MergeTabIntoPaneIn merges all panes and layout structure of srcTabID into
// dstTabID within wsID, splitting dstPaneID (or wrapping dstTab's root when
// dstPaneID == 0), then removes srcTabID from the workspace.
func (m *WorkspaceManager) MergeTabIntoPaneIn(wsID, srcTabID, dstTabID, dstPaneID int, axis SplitAxis, ratio float64, before bool, activateGlobal bool) (int, error) {
	if srcTabID <= 0 || dstTabID <= 0 {
		return 0, fmt.Errorf("source and destination tabs are required")
	}
	if srcTabID == dstTabID {
		return 0, fmt.Errorf("cannot merge a tab into itself")
	}
	m.mu.Lock()
	var ws *Workspace
	for _, cand := range m.workspaces {
		if cand.ID == wsID {
			ws = cand
			break
		}
	}
	if ws == nil {
		m.mu.Unlock()
		return 0, fmt.Errorf("workspace %d not found", wsID)
	}
	var srcTab, dstTab *WorkspaceTab
	for _, t := range ws.tabs {
		if t.ID == srcTabID {
			srcTab = t
		}
		if t.ID == dstTabID {
			dstTab = t
		}
	}
	if srcTab == nil || dstTab == nil {
		m.mu.Unlock()
		return 0, fmt.Errorf("source or destination tab not found")
	}
	if srcTab.Layout == nil || dstTab.Layout == nil {
		m.mu.Unlock()
		return 0, fmt.Errorf("cannot merge empty tab layout")
	}
	srcLeaves := srcTab.Layout.LeafIDs()
	if len(srcLeaves) == 0 {
		m.mu.Unlock()
		return 0, fmt.Errorf("source tab has no visible panes")
	}

	if dstPaneID > 0 {
		pDst := ws.Panes[dstPaneID]
		if pDst == nil || pDst.tab != dstTab {
			m.mu.Unlock()
			return 0, fmt.Errorf("target pane p%d not found in destination tab", dstPaneID)
		}
		m.ensureVisibleLocked(pDst)
		if dstTab.Layout.FindLeaf(dstPaneID) == nil {
			m.mu.Unlock()
			return 0, fmt.Errorf("target pane p%d not found in layout", dstPaneID)
		}
	}

	if ratio <= 0 {
		ratio = 0.50
	}
	if dstPaneID > 0 {
		if !dstTab.Layout.SplitLeafWithNode(dstPaneID, axis, srcTab.Layout, clampRatio(ratio), before) {
			m.mu.Unlock()
			return 0, fmt.Errorf("target pane p%d not found in layout", dstPaneID)
		}
	} else {
		dstTab.Layout = WrapRootWithNode(dstTab.Layout, axis, srcTab.Layout, clampRatio(ratio), before)
	}

	for _, id := range srcLeaves {
		if p := ws.Panes[id]; p != nil {
			p.tab = dstTab
		}
	}
	for _, h := range srcTab.Hidden {
		if p := ws.Panes[h.PaneID]; p != nil {
			p.tab = dstTab
		}
		if dstTab.hiddenIndex(h.PaneID) < 0 {
			dstTab.Hidden = append(dstTab.Hidden, h)
		}
	}

	focusID := srcLeaves[0]
	if srcTab.ActivePaneID > 0 && dstTab.Layout.FindLeaf(srcTab.ActivePaneID) != nil {
		focusID = srcTab.ActivePaneID
	}
	dstTab.ActivePaneID = focusID
	dstTab.ZoomedPaneID = 0

	for i, t := range ws.tabs {
		if t == srcTab {
			ws.tabs = append(ws.tabs[:i], ws.tabs[i+1:]...)
			break
		}
	}
	if ws.WorkspaceTab == srcTab || activateGlobal {
		ws.WorkspaceTab = dstTab
	}
	if activateGlobal {
		m.activeWSID = ws.ID
	}
	resTabID := dstTab.ID
	m.mu.Unlock()

	m.emitChange()
	return resTabID, nil
}

// FocusOrOpenTabWithKindIn focuses an existing pane of kind in wsID (starting
// at tabID) or opens a new tab, returning (pane, targetTabID, prevTabID, openedNew).
func (m *WorkspaceManager) FocusOrOpenTabWithKindIn(wsID, tabID int, kind PaneKind, activateGlobal bool) (pane *Pane, targetTabID int, prevTabID int, openedNewTab bool) {
	return m.focusOrOpenTab(wsID, tabID, kind, "", activateGlobal)
}

// FocusOrOpenGroupIn reuses only a tab bound to the requested group.
// An empty group ID (Alt+G) still prefers the current group.
func (m *WorkspaceManager) FocusOrOpenGroupIn(wsID, tabID int, groupID string, activateGlobal bool) (*Pane, int, int, bool) {
	return m.focusOrOpenTab(wsID, tabID, PaneGroup, groupID, activateGlobal)
}

func (m *WorkspaceManager) focusOrOpenTab(wsID, tabID int, kind PaneKind, groupID string, activateGlobal bool) (*Pane, int, int, bool) {
	if kind == "" {
		kind = PaneAgent
	}
	m.mu.Lock()
	ws, curTab := m.resolveWorkspaceTabLocked(wsID, tabID)
	if ws == nil {
		m.mu.Unlock()
		return nil, 0, 0, false
	}
	curTabID := 0
	if curTab != nil {
		curTabID = curTab.ID
	}

	findInTab := func(tab *WorkspaceTab) *Pane {
		if tab == nil {
			return nil
		}
		for _, id := range tab.Layout.LeafIDs() {
			if p := ws.Panes[id]; p != nil && p.Kind == kind && (groupID == "" || p.GroupID == groupID) {
				return p
			}
		}
		for _, h := range tab.Hidden {
			if h == nil {
				continue
			}
			if p := ws.Panes[h.PaneID]; p != nil && p.Kind == kind && (groupID == "" || p.GroupID == groupID) {
				m.ensureVisibleLocked(p)
				return p
			}
		}
		return nil
	}

	if p := findInTab(curTab); p != nil {
		if curTab.ZoomedPaneID != 0 && curTab.ZoomedPaneID != p.ID {
			curTab.ZoomedPaneID = 0
		}
		curTab.ActivePaneID = p.ID
		m.mu.Unlock()
		m.emitChange()
		return p, curTabID, 0, false
	}

	for _, tab := range ws.tabs {
		if tab == curTab {
			continue
		}
		if p := findInTab(tab); p != nil {
			if activateGlobal {
				ws.WorkspaceTab = tab
			}
			if tab.ZoomedPaneID != 0 && tab.ZoomedPaneID != p.ID {
				tab.ZoomedPaneID = 0
			}
			tab.ActivePaneID = p.ID
			tid := tab.ID
			m.mu.Unlock()
			m.emitChange()
			return p, tid, curTabID, false
		}
	}

	newTab := &WorkspaceTab{ID: ws.nextTabID}
	ws.nextTabID++
	p := m.newPaneWithOptsLocked(ws, newTab, kind, terminalSpawnOpts{interactive: m.uiAttached.Load()})
	p.GroupID = groupID
	newTab.Layout = &LayoutNode{PaneID: p.ID}
	newTab.ActivePaneID = p.ID
	ws.tabs = append(ws.tabs, newTab)
	if activateGlobal {
		ws.WorkspaceTab = newTab
	}
	tid := newTab.ID
	m.mu.Unlock()
	m.emitChange()
	return p, tid, curTabID, true
}
