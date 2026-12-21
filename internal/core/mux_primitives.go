package core

import (
	"fmt"
	"strings"

	"dodo/internal/daemon"
)

// ApplyLayoutPreset rearranges all visible panes in the active workspace tab
// according to preset (main-left, even-h, even-v, grid, single).
func (m *WorkspaceManager) ApplyLayoutPreset(preset LayoutPreset) error {
	m.mu.Lock()
	ws := m.activeWorkspaceLocked()
	if ws == nil || ws.WorkspaceTab == nil {
		m.mu.Unlock()
		return fmt.Errorf("no active workspace")
	}
	ids := ws.Layout.LeafIDs()
	if len(ids) == 0 {
		m.mu.Unlock()
		return fmt.Errorf("no visible panes")
	}
	next, err := BuildPresetLayout(ids, preset)
	if err != nil {
		m.mu.Unlock()
		return err
	}
	ws.Layout = next
	if preset == PresetSingle {
		ws.ZoomedPaneID = ws.ActivePaneID
	} else {
		ws.ZoomedPaneID = 0
	}
	m.mu.Unlock()
	m.emitChange()
	return nil
}

// BalanceActiveLayout equalizes split ratios across the active tab's existing
// BSP tree without changing pane positions or topology.
func (m *WorkspaceManager) BalanceActiveLayout() bool {
	m.mu.Lock()
	ws := m.activeWorkspaceLocked()
	if ws == nil || ws.WorkspaceTab == nil || ws.Layout == nil {
		m.mu.Unlock()
		return false
	}
	ws.Layout.BalanceRatios()
	ws.ZoomedPaneID = 0
	m.mu.Unlock()
	m.emitChange()
	return true
}

// SwapPanes swaps the layout slots of paneAID and paneBID within the same
// workspace (including across different tabs of that workspace).
func (m *WorkspaceManager) SwapPanes(paneAID, paneBID int) error {
	if paneAID == paneBID || paneAID <= 0 || paneBID <= 0 {
		return nil
	}
	m.mu.Lock()
	wsA, pA, err := m.findPaneByIDLocked(paneAID)
	if err != nil {
		m.mu.Unlock()
		return err
	}
	wsB, pB, err := m.findPaneByIDLocked(paneBID)
	if err != nil {
		m.mu.Unlock()
		return err
	}
	if wsA.ID != wsB.ID {
		m.mu.Unlock()
		return fmt.Errorf("cannot swap panes across different workspaces")
	}
	m.ensureVisibleLocked(pA)
	m.ensureVisibleLocked(pB)
	if pA.tab == nil || pB.tab == nil {
		m.mu.Unlock()
		return fmt.Errorf("pane is not attached to a tab")
	}
	leafA := pA.tab.Layout.FindLeaf(pA.ID)
	leafB := pB.tab.Layout.FindLeaf(pB.ID)
	if leafA == nil || leafB == nil {
		m.mu.Unlock()
		return fmt.Errorf("pane not found in layout")
	}
	leafA.PaneID, leafB.PaneID = leafB.PaneID, leafA.PaneID
	tabA, tabB := pA.tab, pB.tab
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
	m.mu.Unlock()
	m.emitChange()
	return nil
}

// SwapActivePaneCycle swaps the active pane with the next (+1) or previous (-1)
// visible leaf in the active tab's layout order.
func (m *WorkspaceManager) SwapActivePaneCycle(delta int) bool {
	m.mu.RLock()
	ws := m.activeWorkspaceLocked()
	if ws == nil || ws.WorkspaceTab == nil {
		m.mu.RUnlock()
		return false
	}
	ids := ws.Layout.LeafIDs()
	if len(ids) < 2 {
		m.mu.RUnlock()
		return false
	}
	idx := 0
	for i, id := range ids {
		if id == ws.ActivePaneID {
			idx = i
			break
		}
	}
	otherIdx := ((idx+delta)%len(ids) + len(ids)) % len(ids)
	aID, bID := ids[idx], ids[otherIdx]
	m.mu.RUnlock()
	return m.SwapPanes(aID, bID) == nil
}

// BreakPane moves paneID out of its current tab into a brand-new WorkspaceTab
// in the same workspace, keeping its live PTY/Agent/Files resources intact.
func (m *WorkspaceManager) BreakPane(paneID int, tabTitle string) (*WorkspaceTab, error) {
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
	// If hidden, pull it out of srcTab.Hidden; otherwise remove from srcTab.Layout.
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
	ws.WorkspaceTab = newTab
	m.activeWSID = ws.ID
	wsID, newTabID := ws.ID, newTab.ID
	m.mu.Unlock()

	m.publishEvent(daemon.MuxEvent{Type: "tab.created", WorkspaceID: wsID, TabID: newTabID, PaneID: paneID})
	m.emitChange()
	return newTab, nil
}

// JoinPane moves srcPaneID from its current tab into dstPaneID's tab as a new
// BSP split sibling, cleaning up the source tab if it becomes empty.
func (m *WorkspaceManager) JoinPane(srcPaneID, dstPaneID int, axis SplitAxis, ratio float64, before bool) error {
	if srcPaneID == dstPaneID {
		return fmt.Errorf("cannot join a pane with itself")
	}
	m.mu.Lock()
	wsSrc, pSrc, err := m.findPaneByIDLocked(srcPaneID)
	if err != nil {
		m.mu.Unlock()
		return err
	}
	wsDst, pDst, err := m.findPaneByIDLocked(dstPaneID)
	if err != nil {
		m.mu.Unlock()
		return err
	}
	if wsSrc.ID != wsDst.ID {
		m.mu.Unlock()
		return fmt.Errorf("cannot join panes across different workspaces")
	}
	srcTab := pSrc.tab
	dstTab := pDst.tab
	if srcTab == nil || dstTab == nil {
		m.mu.Unlock()
		return fmt.Errorf("pane is not attached to a tab")
	}
	if srcTab == dstTab && len(srcTab.Layout.LeafIDs()) <= 1 {
		m.mu.Unlock()
		return fmt.Errorf("source and destination are in the same single-pane tab")
	}
	// Ensure destination pane is visible in dstTab.
	m.ensureVisibleLocked(pDst)

	// Detach srcPane from srcTab.
	emptySrcTab := false
	if hi := srcTab.hiddenIndex(pSrc.ID); hi >= 0 {
		srcTab.Hidden = append(srcTab.Hidden[:hi], srcTab.Hidden[hi+1:]...)
	} else {
		leaves := srcTab.Layout.LeafIDs()
		if len(leaves) <= 1 {
			if len(srcTab.Hidden) > 0 {
				// Promote first hidden pane in srcTab so hidden panes aren't orphaned.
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
				return fmt.Errorf("source pane p%d not found in layout", srcPaneID)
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
		return fmt.Errorf("target pane p%d not found in layout", dstPaneID)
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
	}
	wsDst.WorkspaceTab = dstTab
	m.activeWSID = wsDst.ID
	m.mu.Unlock()

	m.emitChange()
	return nil
}

// ToggleSyncInput toggles synchronized terminal input broadcasting on the
// active workspace tab and returns the new state.
func (m *WorkspaceManager) ToggleSyncInput() bool {
	m.mu.Lock()
	ws := m.activeWorkspaceLocked()
	if ws == nil || ws.WorkspaceTab == nil {
		m.mu.Unlock()
		return false
	}
	ws.WorkspaceTab.SyncInput = !ws.WorkspaceTab.SyncInput
	on := ws.WorkspaceTab.SyncInput
	m.mu.Unlock()
	m.emitChange()
	return on
}

// SetSyncInput sets synchronized terminal input broadcasting for the active
// workspace tab (or matching tab).
func (m *WorkspaceManager) SetSyncInput(ws *Workspace, tab *WorkspaceTab, on bool) {
	if ws == nil || tab == nil {
		return
	}
	m.mu.Lock()
	tab.SyncInput = on
	m.mu.Unlock()
	m.emitChange()
}
