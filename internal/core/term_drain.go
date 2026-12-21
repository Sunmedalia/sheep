package core

import (
	"time"

	"dodo/internal/daemon"
)

const (
	// TermDrainBudgetBytes bounds how much PTY output is fed into a single
	// terminal VT per frame or background drain slice so heavy output bursts
	// cannot starve UI rendering or lock other consumers out of tab.VTMu.
	TermDrainBudgetBytes = 64 * 1024

	// maxTermFlushChunks caps on-demand synchronous drains (for mux capture /
	// wait / info) at 1 MiB per call.
	maxTermFlushChunks = 16

	bgDrainHeadlessInterval = 5 * time.Millisecond
	bgDrainAttachedInterval = 30 * time.Millisecond
)

// DrainOutputLocked consumes up to maxBytes of buffered PTY output and feeds it
// into tab.Session.VT. The caller MUST hold tab.VTMu.
func (t *TerminalTab) DrainOutputLocked(maxBytes int) (drained int, more bool) {
	if t == nil || t.Session == nil {
		return 0, false
	}
	if maxBytes <= 0 {
		maxBytes = TermDrainBudgetBytes
	}
	chunk, more := t.Session.DrainOutput(maxBytes)
	if len(chunk) > 0 {
		t.Session.Feed(chunk)
		drained = len(chunk)
	}
	return drained, more
}

// FlushOutputLocked drains pending PTY output up to maxChunks * chunkBytes into
// tab.Session.VT. The caller MUST hold tab.VTMu.
func (t *TerminalTab) FlushOutputLocked(chunkBytes, maxChunks int) (total int, more bool) {
	if t == nil || t.Session == nil || !t.Session.HasPendingOutput() {
		return 0, false
	}
	if chunkBytes <= 0 {
		chunkBytes = TermDrainBudgetBytes
	}
	if maxChunks <= 0 {
		maxChunks = maxTermFlushChunks
	}
	for i := 0; i < maxChunks; i++ {
		n, m := t.DrainOutputLocked(chunkBytes)
		total += n
		more = m
		if !m || n == 0 {
			break
		}
	}
	return total, more
}

// SetUIAttached tells the WorkspaceManager whether an interactive TUI event
// loop is actively rendering visible terminals. When true, visible terminals
// are drained inline during frame rendering (zero VTMu contention) while
// hidden/background terminals are consumed by the background drain loop without
// triggering foreground UI Notify(). When false (headless daemon or core-only
// tests), all terminals are consumed by the background drain loop.
func (m *WorkspaceManager) SetUIAttached(attached bool) {
	if m == nil {
		return
	}
	prev := m.uiAttached.Swap(attached)
	if prev && !attached {
		m.nudgeBackgroundDrain()
	}
}

// PublishPaneOutput emits a coalesced pane.output mux event for a terminal pane.
func (m *WorkspaceManager) PublishPaneOutput(wsID, wsTabID, paneID int) {
	if m == nil {
		return
	}
	m.publishEvent(daemon.MuxEvent{
		Type:        "pane.output",
		WorkspaceID: wsID,
		TabID:       wsTabID,
		PaneID:      paneID,
	})
}

func (m *WorkspaceManager) emitTermOutput() {
	if m.onTermOutput != nil {
		m.onTermOutput()
		return
	}
	m.emitChange()
}

// TabViewRef identifies a (workspace, workspace-tab) currently viewed by an
// attached client in grouped-session independent view mode.
type TabViewRef struct {
	WorkspaceID int
	TabID       int
}

// SetVisibleViews updates the set of (workspace, tab) pairs currently displayed
// across all attached TUI clients in independent-view mode. Passing nil/empty
// reverts visibility gating to the single active workspace & tab.
func (m *WorkspaceManager) SetVisibleViews(views []TabViewRef) {
	if m == nil {
		return
	}
	m.mu.Lock()
	if len(views) == 0 {
		m.visibleViews = nil
	} else {
		m.visibleViews = append(m.visibleViews[:0], views...)
	}
	m.mu.Unlock()
	m.nudgeBackgroundDrainIfStarted()
}

// ActiveViewContext returns the currently selected (workspaceID, tabID).
func (m *WorkspaceManager) ActiveViewContext() (wsID, tabID int) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ws := m.activeWorkspaceLocked()
	if ws == nil {
		return 0, 0
	}
	if ws.WorkspaceTab != nil {
		return ws.ID, ws.WorkspaceTab.ID
	}
	return ws.ID, 0
}

// ViewSnapshot holds a read-only resolved (workspace, tab) context captured
// under m.mu.RLock() so TUI rendering and independent multi-client views never
// mutate shared m.activeWSID/ws.WorkspaceTab or read ws.WorkspaceTab unlocked.
type ViewSnapshot struct {
	WS           *Workspace
	Tab          *WorkspaceTab
	WSID         int
	TabID        int
	Layout       *LayoutNode
	LeafIDs      []int
	ActivePaneID int
	ZoomedPaneID int
	SyncInput    bool
	ActivePane   *Pane
	Floating     *FloatingPane
}

// ViewSnapshotFor resolves (wsID, tabID) read-only under m.mu.RLock(), falling
// back to the manager's active workspace/tab when wsID <= 0 or no longer exists.
func (m *WorkspaceManager) ViewSnapshotFor(wsID, tabID int) ViewSnapshot {
	m.mu.RLock()
	defer m.mu.RUnlock()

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
		return ViewSnapshot{}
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
	var fpCopy *FloatingPane
	if ws.Floating != nil {
		cp := *ws.Floating
		fpCopy = &cp
	}
	snap := ViewSnapshot{
		WS:       ws,
		Tab:      tab,
		WSID:     ws.ID,
		Floating: fpCopy,
	}
	if tab != nil {
		snap.TabID = tab.ID
		snap.Layout = tab.Layout
		snap.LeafIDs = tab.Layout.LeafIDs()
		snap.ActivePaneID = tab.ActivePaneID
		snap.ZoomedPaneID = tab.ZoomedPaneID
		snap.SyncInput = tab.SyncInput
		if p := ws.Panes[tab.ActivePaneID]; p != nil {
			snap.ActivePane = p
		} else {
			for _, id := range snap.LeafIDs {
				if p := ws.Panes[id]; p != nil {
					snap.ActivePane = p
					snap.ActivePaneID = id
					break
				}
			}
		}
	}
	return snap
}

// WorkspaceTabsFor returns the tab status strip for wsID, marking activeTabID
// as Active read-only without mutating ws.WorkspaceTab.
func (m *WorkspaceManager) WorkspaceTabsFor(wsID, activeTabID int) (int, []WorkspaceTabStatus) {
	m.mu.RLock()
	defer m.mu.RUnlock()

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
		return 0, nil
	}
	effectiveTab := ws.WorkspaceTab
	if activeTabID > 0 {
		for _, t := range ws.tabs {
			if t.ID == activeTabID {
				effectiveTab = t
				break
			}
		}
	}
	tabs := make([]WorkspaceTabStatus, 0, len(ws.tabs))
	for i, tab := range ws.tabs {
		ts := tabStatusLocked(ws, tab, i)
		ts.Active = tab == effectiveTab
		tabs = append(tabs, ts)
	}
	return ws.ID, tabs
}

// WorkspaceIDAtSlot returns the workspace ID for a 1-based slot index (Alt+1..9)
// read-only without mutating m.activeWSID.
func (m *WorkspaceManager) WorkspaceIDAtSlot(slot int) int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	idx := slot - 1
	if idx < 0 || idx >= len(m.workspaces) {
		return 0
	}
	return m.workspaces[idx].ID
}

// LivePaneIDs returns the set of all currently alive pane IDs across every
// workspace (including hidden panes and floating popups) safely under m.mu.RLock().
func (m *WorkspaceManager) LivePaneIDs() map[int]struct{} {
	m.mu.RLock()
	defer m.mu.RUnlock()
	live := make(map[int]struct{})
	for _, ws := range m.workspaces {
		for id := range ws.Panes {
			live[id] = struct{}{}
		}
		if ws.Floating != nil && ws.Floating.Pane != nil {
			live[ws.Floating.Pane.ID] = struct{}{}
		}
	}
	return live
}

// isTabVisibleLocked reports whether tab is currently rendered on screen across
// all 4 visibility layers: active workspace (or any client's viewed workspace
// tab in independent-view mode), active workspace tab, non-hidden BSP leaf not
// occluded by zoom, and active terminal sub-tab.
func (m *WorkspaceManager) isTabVisibleLocked(ws *Workspace, p *Pane, tab *TerminalTab) bool {
	if ws == nil || p == nil || tab == nil {
		return false
	}
	if len(m.visibleViews) > 0 {
		matchedWS := false
		matchedTab := false
		for _, v := range m.visibleViews {
			if v.WorkspaceID == ws.ID {
				matchedWS = true
				if p.tab != nil && (v.TabID == 0 || v.TabID == p.tab.ID) {
					matchedTab = true
					break
				}
			}
		}
		if !matchedWS {
			return false
		}
		if ws.Floating != nil && ws.Floating.Pane == p {
			return ws.Floating.Visible && p.ActiveTerminal() == tab
		}
		if !matchedTab || p.tab == nil {
			return false
		}
	} else {
		if ws.ID != m.activeWSID {
			return false
		}
		if ws.Floating != nil && ws.Floating.Pane == p {
			return ws.Floating.Visible && p.ActiveTerminal() == tab
		}
		if p.tab == nil || p.tab != ws.WorkspaceTab {
			return false
		}
	}
	if p.tab.hiddenIndex(p.ID) >= 0 {
		return false
	}
	if p.tab.Layout == nil || p.tab.Layout.FindLeaf(p.ID) == nil {
		return false
	}
	if p.tab.ZoomedPaneID > 0 && p.tab.ZoomedPaneID != p.ID {
		return false
	}
	return p.ActiveTerminal() == tab
}

func (m *WorkspaceManager) onTerminalDataReady(wsID, paneID int, tab *TerminalTab) {
	// Ensure the background drain worker is running as soon as any session
	// emits output, so if a visible terminal switches to hidden/background
	// before the next UI frame drains it, emitChange()'s nudge always wakes
	// the worker instead of letting the 512 KiB buffer stall.
	m.startBackgroundDrain()

	m.mu.RLock()
	visible := false
	if m.uiAttached.Load() {
		for _, ws := range m.workspaces {
			if ws.ID == wsID {
				p := ws.Panes[paneID]
				if p == nil && ws.Floating != nil && ws.Floating.Pane != nil && ws.Floating.Pane.ID == paneID {
					p = ws.Floating.Pane
				}
				visible = m.isTabVisibleLocked(ws, p, tab)
				break
			}
		}
	}
	m.mu.RUnlock()

	if visible {
		m.emitTermOutput()
		return
	}
	m.nudgeBackgroundDrain()
}

func (m *WorkspaceManager) onTerminalDataReadyLocked(ws *Workspace, p *Pane, tab *TerminalTab) {
	m.startBackgroundDrain()
	if m.uiAttached.Load() && m.isTabVisibleLocked(ws, p, tab) {
		m.emitTermOutput()
		return
	}
	m.nudgeBackgroundDrain()
}

func (m *WorkspaceManager) enqueueTermEvent(fn func()) {
	if m == nil || fn == nil || m.termEventClosed.Load() {
		return
	}
	m.termEventOnce.Do(func() {
		m.termEventStarted.Store(true)
		go m.runTermEventWorker()
	})
	select {
	case m.termEventCh <- fn:
	default:
		// Bounded queue: drop newest under extreme notification flood so VT.Write never blocks.
	}
}

func (m *WorkspaceManager) runTermEventWorker() {
	defer close(m.termEventDone)
	for {
		select {
		case <-m.termEventStop:
			for {
				select {
				case fn := <-m.termEventCh:
					if fn != nil {
						fn()
					}
				default:
					return
				}
			}
		case fn := <-m.termEventCh:
			if fn != nil {
				fn()
			}
		}
	}
}

func (m *WorkspaceManager) stopTermEventWorker() {
	if m == nil {
		return
	}
	m.termEventClosed.Store(true)
	m.termEventStopOnce.Do(func() {
		close(m.termEventStop)
	})
	if m.termEventStarted.Load() {
		<-m.termEventDone
	}
}

// flushAllPendingTerminals drains pending PTY output across all terminal tabs
// (optionally filtered to a single workspace target) WITHOUT holding m.mu.
func (m *WorkspaceManager) flushAllPendingTerminals(wsTarget string) {
	m.mu.RLock()
	var tabs []*TerminalTab
	var filterWS *Workspace
	if wsTarget != "" {
		filterWS = m.findWorkspaceByTargetLocked(wsTarget)
	}
	for _, ws := range m.workspaces {
		if filterWS != nil && ws != filterWS {
			continue
		}
		for _, p := range ws.Panes {
			if p == nil || p.Kind != PaneTerminal {
				continue
			}
			for _, t := range p.Terms {
				if t != nil && t.Session != nil && t.Session.HasPendingOutput() {
					tabs = append(tabs, t)
				}
			}
		}
		if ws.Floating != nil && ws.Floating.Pane != nil {
			for _, t := range ws.Floating.Pane.Terms {
				if t != nil && t.Session != nil && t.Session.HasPendingOutput() {
					tabs = append(tabs, t)
				}
			}
		}
	}
	m.mu.RUnlock()
	for _, t := range tabs {
		t.VTMu.Lock()
		t.FlushOutputLocked(TermDrainBudgetBytes, maxRPCPreReadDrainBatches)
		t.VTMu.Unlock()
	}
}

// flushTargetTerminal drains pending PTY output for the resolved terminal
// target WITHOUT holding m.mu, capped at maxRPCPreReadDrainBatches so continuous
// PTY floods cannot starve muxCapture or UI rendering.
func (m *WorkspaceManager) flushTargetTerminal(target string) {
	m.mu.RLock()
	ws, p, err := m.resolveTargetLocked(target)
	var tab *TerminalTab
	wsID, wsTabID, paneID := 0, 0, 0
	if err == nil && p != nil && p.Kind == PaneTerminal {
		if t := p.ActiveTerminal(); t != nil && t.Session != nil && t.Session.HasPendingOutput() {
			tab = t
			if ws != nil {
				wsID = ws.ID
			}
			if p.tab != nil {
				wsTabID = p.tab.ID
			}
			paneID = p.ID
		}
	}
	m.mu.RUnlock()
	if tab == nil {
		return
	}
	tab.VTMu.Lock()
	drained, more := tab.FlushOutputLocked(TermDrainBudgetBytes, maxRPCPreReadDrainBatches)
	tab.VTMu.Unlock()
	if drained > 0 {
		m.PublishPaneOutput(wsID, wsTabID, paneID)
		m.emitChange()
	}
	if more {
		m.signalTerminalDataReady()
	}
}

func (m *WorkspaceManager) startBackgroundDrain() {
	m.drainOnce.Do(func() {
		m.drainStarted.Store(true)
		go m.runBackgroundTermDrain()
	})
}

func (m *WorkspaceManager) nudgeBackgroundDrain() {
	if m == nil || m.drainClosed.Load() {
		return
	}
	m.startBackgroundDrain()
	select {
	case m.drainCh <- struct{}{}:
	default:
	}
}

func (m *WorkspaceManager) nudgeBackgroundDrainIfStarted() {
	if m == nil || !m.drainStarted.Load() || m.drainClosed.Load() {
		return
	}
	select {
	case m.drainCh <- struct{}{}:
	default:
	}
}

func (m *WorkspaceManager) stopBackgroundDrain() {
	if m == nil {
		return
	}
	m.drainClosed.Store(true)
	m.drainStopOnce.Do(func() {
		close(m.drainStop)
	})
	if m.drainStarted.Load() {
		<-m.drainDone
	}
}

type pendingDrainTarget struct {
	wsID    int
	wsTabID int
	paneID  int
	tab     *TerminalTab
}

func (m *WorkspaceManager) runBackgroundTermDrain() {
	defer close(m.drainDone)

	paceTimer := time.NewTimer(time.Hour)
	if !paceTimer.Stop() {
		select {
		case <-paceTimer.C:
		default:
		}
	}
	defer paceTimer.Stop()
	paceArmed := false

	armPace := func() {
		interval := bgDrainHeadlessInterval
		if m.uiAttached.Load() {
			interval = bgDrainAttachedInterval
		}
		if paceArmed {
			if !paceTimer.Stop() {
				select {
				case <-paceTimer.C:
				default:
				}
			}
		}
		paceTimer.Reset(interval)
		paceArmed = true
	}

	drainOnce := func() {
		targets := m.collectBackgroundDrainTargets()
		anyMore := false
		for _, item := range targets {
			select {
			case <-m.drainStop:
				return
			default:
			}
			drained, more := m.DrainTerminalTab(item.wsID, item.wsTabID, item.paneID, item.tab, TermDrainBudgetBytes)
			if more {
				anyMore = true
			}
			_ = drained
		}
		if anyMore {
			armPace()
		}
	}

	for {
		select {
		case <-m.drainStop:
			return
		case <-m.drainCh:
			drainOnce()
		case <-paceTimer.C:
			paceArmed = false
			drainOnce()
		}
	}
}

func (m *WorkspaceManager) collectBackgroundDrainTargets() []pendingDrainTarget {
	m.mu.RLock()
	defer m.mu.RUnlock()

	uiAttached := m.uiAttached.Load()
	var targets []pendingDrainTarget
	for _, ws := range m.workspaces {
		for _, p := range ws.Panes {
			if p == nil || p.Kind != PaneTerminal {
				continue
			}
			wsTabID := 0
			if p.tab != nil {
				wsTabID = p.tab.ID
			}
			for _, tab := range p.Terms {
				if tab == nil || tab.Session == nil {
					continue
				}
				if uiAttached && m.isTabVisibleLocked(ws, p, tab) {
					continue
				}
				if tab.Session.HasPendingOutput() {
					targets = append(targets, pendingDrainTarget{
						wsID:    ws.ID,
						wsTabID: wsTabID,
						paneID:  p.ID,
						tab:     tab,
					})
				}
			}
		}
		if ws.Floating != nil && ws.Floating.Pane != nil {
			fp := ws.Floating.Pane
			for _, tab := range fp.Terms {
				if tab == nil || tab.Session == nil {
					continue
				}
				if uiAttached && m.isTabVisibleLocked(ws, fp, tab) {
					continue
				}
				if tab.Session.HasPendingOutput() {
					targets = append(targets, pendingDrainTarget{
						wsID:   ws.ID,
						paneID: fp.ID,
						tab:    tab,
					})
				}
			}
		}
	}
	return targets
}

// DrainTerminalTab consumes up to maxBytes of buffered output for tab, feeds it
// into VT under tab.VTMu, and publishes a coalesced pane.output event if bytes
// were drained. It never triggers foreground UI Notify().
func (m *WorkspaceManager) DrainTerminalTab(wsID, wsTabID, paneID int, tab *TerminalTab, maxBytes int) (drained int, more bool) {
	if tab == nil {
		return 0, false
	}
	tab.VTMu.Lock()
	drained, more = tab.DrainOutputLocked(maxBytes)
	tab.VTMu.Unlock()
	if drained > 0 {
		m.PublishPaneOutput(wsID, wsTabID, paneID)
	}
	return drained, more
}

// DrainReadyTab publishes output without triggering a session snapshot or
// daemon state update for every write.
func (m *WorkspaceManager) DrainReadyTab(tab *TerminalTab) (bool, bool) {
	n, more := m.DrainTerminalTab(tab.wsID, tab.wsTabID, tab.paneID, tab, TermDrainBudgetBytes)
	return n > 0, more
}
