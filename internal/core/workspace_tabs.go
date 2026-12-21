package core

import (
	"fmt"
	"strings"

	"dodo/internal/daemon"
	"dodo/internal/terminal"
)

// PaneStatus summarizes one pane inside a workspace tab for sidebar and tab UI.
type PaneStatus struct {
	ID          int
	Ref         string // canonical scoped pane ref, e.g. "w1:t1:p2"
	Kind        PaneKind
	Title       string // display label (custom title, agent name, or pane kind/title)
	CustomTitle bool   // true when the user set an explicit custom title on this pane
	AgentID     string // canonical agent id if an agent is open/detected
	AgentName   string // human display name of agent if open/detected
	State       string // "", "running", "idle", "permission", "error", "done"
	Activity    string // display-only PTY hint when no hook state is available
	Tool        string // optional active tool name from external hook
	Active      bool
	Hidden      bool
	Running     bool
}

// PaneRefByID returns the canonical scoped pane ref (e.g. "w1:t1:p2") for paneID.
func (m *WorkspaceManager) PaneRefByID(paneID int) string {
	if m == nil || paneID <= 0 {
		return ""
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, ws := range m.workspaces {
		if p := ws.Panes[paneID]; p != nil && p.tab != nil {
			return PaneRef(ws.ID, p.tab.ID, paneID)
		}
	}
	return ""
}

// PaneRefByUID returns the canonical scoped pane ref for a persistent pane UID.
func (m *WorkspaceManager) PaneRefByUID(uid string) string {
	if m == nil || strings.TrimSpace(uid) == "" {
		return ""
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	ws, p, err := m.resolveTargetLocked(uid)
	if err != nil || p == nil || ws == nil {
		return ""
	}
	return p.ScopeRef(ws.ID)
}

type WorkspaceTabStatus struct {
	ID           int
	Index        int    // 1-based position in the workspace
	Title        string // user title, or auto "<primary pane>"
	RawTitle     string // explicit user-assigned title (empty when auto)
	CustomTitle  bool   // true when the user set an explicit tab title
	Active       bool
	Hidden       int // number of hidden (kept-alive) panes
	RunningCount int
	PermCount    int
	HasError     bool
	PaneIDs      []int
	Panes        []PaneStatus
}

// Label is the short display label, e.g. "1 Claude".
func (s WorkspaceTabStatus) Label() string {
	// A single visible pane has no separate header. Keep its custom name
	// visible without changing the tab title used for mux lookups.
	title := s.Title
	if !s.CustomTitle && len(s.Panes)-s.Hidden == 1 {
		for _, p := range s.Panes {
			if !p.Hidden && p.CustomTitle {
				title = p.Title
				break
			}
		}
	}
	return fmt.Sprintf("%d %s", s.Index, title)
}

func displayAgentLabel(agentID, agentName string) string {
	if s := strings.TrimSpace(agentName); s != "" {
		return s
	}
	switch strings.ToLower(strings.TrimSpace(agentID)) {
	case "cursor", "cursor-agent":
		return "Cursor"
	default:
		return terminal.AgentDisplayName(agentID)
	}
}

func paneStatusLocked(p *Pane, active, hidden bool) (ps PaneStatus, runningCount, permCount int, hasError bool) {
	if p == nil {
		return PaneStatus{}, 0, 0, false
	}
	ps = PaneStatus{
		ID:     p.ID,
		Kind:   p.Kind,
		Active: active,
		Hidden: hidden,
	}
	switch p.Kind {
	case PaneAgent:
		ps.Title = "Agent"
		if p.Agent != nil {
			as := p.Agent.summary()
			if name := strings.TrimSpace(p.Agent.Snapshot().AgentName); name != "" {
				ps.AgentName = name
				ps.Title = name
			}
			permCount = len(as.Permissions)
			switch {
			case permCount > 0:
				ps.State = "permission"
			case as.TurnActive:
				ps.State = "running"
				ps.Running = true
				runningCount = 1
			case as.State == "error":
				ps.State = "error"
				hasError = true
			case as.State == "completed":
				ps.State = "done"
			default:
				ps.State = "idle"
			}
		}
	case PaneTerminal:
		ps.Title = "Term"
		if tab := p.ActiveTerminal(); tab != nil {
			tab.VTMu.Lock()
			if t := strings.TrimSpace(tab.Title); t != "" && tab.CustomTitle {
				ps.Title = t
			}
			tab.VTMu.Unlock()
		}
		ext := p.ExternalAgentStatus()
		det := p.DetectedAgentStatus()
		if ext != nil && ext.Agent != "" {
			ps.AgentID = ext.Agent
			ps.AgentName = displayAgentLabel(ext.Agent, "")
		} else if det != nil && det.Agent != "" {
			ps.AgentID = det.Agent
			ps.AgentName = displayAgentLabel(det.Agent, det.AgentName)
		}
		if ps.AgentName != "" && (ps.Title == "Term" || ps.Title == "") {
			ps.Title = ps.AgentName
		}
		if ext == nil && det != nil && det.Agent != "" && det.CommandActive {
			switch {
			case det.IsScreenBlocked():
				ps.Activity = "blocked"
			case det.CodexDone():
				ps.State = "done"
			case det.CodexRunning():
				ps.State, ps.Running, runningCount = "running", true, 1
			case det.Running:
				ps.Activity = "active"
			default:
				ps.Activity = "open"
			}
		}
		// Explicit lifecycle states take priority over detected activity.
		if ext != nil {
			ps.Tool = ext.Tool
			switch ext.State {
			case "permission":
				ps.State = "permission"
				permCount = 1
			case "running":
				ps.State = "running"
				ps.Running = true
				runningCount = 1
			case "error":
				ps.State = "error"
				hasError = true
			case "completed":
				ps.State = "done"
			case "idle":
				ps.State = "idle"
			}
		}
	case PaneDiff:
		ps.Title = "Diff"
	case PaneFiles:
		ps.Title = "Files"
	case PaneConfig:
		ps.Title = "Settings"
	case PaneInbox:
		ps.Title = "Inbox"
	case PaneGroup:
		ps.Title = "Group"
	default:
		ps.Title = string(p.Kind)
	}
	if ct := strings.TrimSpace(p.CustomTitle); ct != "" {
		ps.Title = ct
		ps.CustomTitle = true
	} else if p.Kind == PaneTerminal {
		if t := p.ActiveTerminal(); t != nil {
			if title, custom := t.TitleSnapshot(); custom && strings.TrimSpace(title) != "" {
				ps.Title = strings.TrimSpace(title)
				ps.CustomTitle = true
			}
		}
	}
	return ps, runningCount, permCount, hasError
}

func tabStatusLocked(ws *Workspace, tab *WorkspaceTab, index int) WorkspaceTabStatus {
	visibleIDs := tab.Layout.LeafIDs()
	paneIDs := tab.allPaneIDs()
	rawTitle := strings.TrimSpace(tab.Title)
	ts := WorkspaceTabStatus{
		ID:          tab.ID,
		Index:       index + 1,
		Title:       tabTitleLocked(ws, tab),
		RawTitle:    rawTitle,
		CustomTitle: rawTitle != "",
		Active:      tab == ws.WorkspaceTab,
		Hidden:      len(tab.Hidden),
		PaneIDs:     paneIDs,
		Panes:       make([]PaneStatus, 0, len(paneIDs)),
	}
	seen := make(map[int]bool, len(visibleIDs))
	for _, pid := range visibleIDs {
		seen[pid] = true
		p := ws.Panes[pid]
		if p == nil {
			continue
		}
		ps, rc, pc, errFlag := paneStatusLocked(p, pid == tab.ActivePaneID, false)
		ps.Ref = PaneRef(ws.ID, tab.ID, pid)
		ts.Panes = append(ts.Panes, ps)
		ts.RunningCount += rc
		ts.PermCount += pc
		if errFlag {
			ts.HasError = true
		}
	}
	for _, hp := range tab.Hidden {
		if hp == nil || seen[hp.PaneID] {
			continue
		}
		p := ws.Panes[hp.PaneID]
		if p == nil {
			continue
		}
		ps, rc, pc, errFlag := paneStatusLocked(p, false, true)
		ps.Ref = PaneRef(ws.ID, tab.ID, hp.PaneID)
		ts.Panes = append(ts.Panes, ps)
		ts.RunningCount += rc
		ts.PermCount += pc
		if errFlag {
			ts.HasError = true
		}
	}
	return ts
}

func (m *WorkspaceManager) WorkspaceTabs() (workspaceID int, tabs []WorkspaceTabStatus) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ws := m.activeWorkspaceLocked()
	if ws == nil {
		return 0, nil
	}
	tabs = make([]WorkspaceTabStatus, 0, len(ws.tabs))
	for i, tab := range ws.tabs {
		tabs = append(tabs, tabStatusLocked(ws, tab, i))
	}
	return ws.ID, tabs
}

// tabBaseTitleLocked derives the default (un-numbered) title from the tab's first pane.
func tabBaseTitleLocked(ws *Workspace, tab *WorkspaceTab) string {
	ids := tab.Layout.LeafIDs()
	if len(ids) == 0 {
		return "Tab"
	}
	p := ws.Panes[ids[0]]
	if p == nil {
		return "Tab"
	}
	switch p.Kind {
	case PaneAgent:
		if p.Agent != nil {
			if name := strings.TrimSpace(p.Agent.Snapshot().AgentName); name != "" {
				return name
			}
		}
		return "Agent"
	case PaneTerminal:
		if ext := p.ExternalAgentStatus(); ext != nil && ext.Agent != "" {
			return displayAgentLabel(ext.Agent, "")
		}
		if det := p.DetectedAgentStatus(); det != nil && det.Agent != "" {
			return displayAgentLabel(det.Agent, det.AgentName)
		}
		return "Term"
	case PaneDiff:
		return "Diff"
	case PaneFiles:
		return "Files"
	case PaneConfig:
		return "Settings"
	case PaneInbox:
		return "Inbox"
	case PaneGroup:
		return "Group"
	}
	return "Tab"
}

// tabTitleLocked returns the user title or a name derived from the tab's first pane.
// When multiple auto-titled tabs in the same workspace share the same base name
// (e.g. multiple "Term" tabs), each gets its 1-based tab index suffix ("Term 2", "Term 3")
// so list-tabs and title lookups stay unambiguous.
func tabTitleLocked(ws *Workspace, tab *WorkspaceTab) string {
	if t := strings.TrimSpace(tab.Title); t != "" {
		return t
	}
	base := tabBaseTitleLocked(ws, tab)
	if ws == nil || len(ws.tabs) <= 1 {
		return base
	}
	sameCount := 0
	tabIdx := 0
	for i, other := range ws.tabs {
		if other == tab {
			tabIdx = i + 1
		}
		if strings.TrimSpace(other.Title) == "" && strings.EqualFold(tabBaseTitleLocked(ws, other), base) {
			sameCount++
		}
	}
	if sameCount > 1 && tabIdx > 0 {
		return fmt.Sprintf("%s %d", base, tabIdx)
	}
	return base
}

// RenameWorkspaceTab sets the active tab's title; an empty title restores the auto name.
func (m *WorkspaceManager) RenameWorkspaceTab(title string) {
	m.mu.Lock()
	ws := m.activeWorkspaceLocked()
	if ws != nil {
		ws.WorkspaceTab.Title = strings.TrimSpace(title)
	}
	m.mu.Unlock()
	if ws != nil {
		m.emitChange()
	}
}

// CycleWorkspaceTab moves to the next (delta>0) or previous tab, wrapping around.
func (m *WorkspaceManager) CycleWorkspaceTab(delta int) bool {
	m.mu.Lock()
	ws := m.activeWorkspaceLocked()
	if ws == nil || len(ws.tabs) < 2 {
		m.mu.Unlock()
		return false
	}
	cur := 0
	for i, tab := range ws.tabs {
		if tab == ws.WorkspaceTab {
			cur = i
			break
		}
	}
	n := len(ws.tabs)
	ws.WorkspaceTab = ws.tabs[((cur+delta)%n+n)%n]
	m.mu.Unlock()
	m.emitChange()
	return true
}

// ActiveWorkspaceTabID returns the active workspace and tab IDs.
func (m *WorkspaceManager) ActiveWorkspaceTabID() (workspaceID, tabID int) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ws := m.activeWorkspaceLocked()
	if ws == nil {
		return 0, 0
	}
	return ws.ID, ws.WorkspaceTab.ID
}

// TabActivity reports whether closing tabID would stop a running agent turn or pending permission.
func (m *WorkspaceManager) TabActivity(workspaceID, tabID int) (busy bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, ws := range m.workspaces {
		if ws.ID != workspaceID {
			continue
		}
		for _, tab := range ws.tabs {
			if tab.ID == tabID {
				for _, id := range tab.allPaneIDs() {
					if paneBusy(ws.Panes[id]) {
						return true
					}
				}
			}
		}
	}
	return false
}

// WorkspaceActivity reports whether closing the workspace would stop a running agent turn or pending permission.
func (m *WorkspaceManager) WorkspaceActivity(workspaceID int) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, ws := range m.workspaces {
		if ws.ID == workspaceID {
			for _, p := range ws.Panes {
				if paneBusy(p) {
					return true
				}
			}
		}
	}
	return false
}

// CanHidePane reports whether paneID is currently visible and can be hidden
// without leaving its tab with zero visible panes.
func (m *WorkspaceManager) CanHidePane(paneID int) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, ws := range m.workspaces {
		if p := ws.Panes[paneID]; p != nil && p.tab != nil {
			return p.tab.hiddenIndex(paneID) < 0 && len(p.tab.Layout.LeafIDs()) > 1
		}
	}
	return false
}

// CanClosePane reports whether paneID can currently be closed without closing
// the sole remaining pane in the workspace.
func (m *WorkspaceManager) CanClosePane(paneID int) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, ws := range m.workspaces {
		if p := ws.Panes[paneID]; p != nil && p.tab != nil {
			if p.tab.hiddenIndex(paneID) >= 0 || len(p.tab.Layout.LeafIDs()) > 1 || len(ws.tabs) > 1 {
				return true
			}
			for _, h := range p.tab.Hidden {
				if h != nil && ws.Panes[h.PaneID] != nil {
					return true
				}
			}
			return false
		}
	}
	return false
}

// CanCloseWorkspaceTab reports whether closing tabID in workspaceID is allowed.
func (m *WorkspaceManager) CanCloseWorkspaceTab(workspaceID, tabID int) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ws, idx := m.findWorkspaceTabLocked(workspaceID, tabID)
	return idx >= 0 && len(ws.tabs) > 1
}

// PaneBusy reports whether closing paneID would stop a running agent turn or pending agent permission.
func (m *WorkspaceManager) PaneBusy(paneID int) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, ws := range m.workspaces {
		if p := ws.Panes[paneID]; p != nil {
			return paneBusy(p)
		}
	}
	return false
}

func paneBusy(p *Pane) bool {
	if p == nil {
		return false
	}
	if p.Agent != nil {
		snap := p.Agent.summary()
		if snap.TurnActive || len(snap.Permissions) > 0 {
			return true
		}
	}
	if ext := p.ExternalAgentStatus(); ext != nil {
		if ext.State == "running" || ext.State == "permission" {
			return true
		}
	}
	return false
}

func (m *WorkspaceManager) NewWorkspaceTab() {
	m.NewWorkspaceTabWithKind(PaneAgent)
}

func (m *WorkspaceManager) NewWorkspaceTabWithKind(kind PaneKind) *Pane {
	if kind == "" {
		kind = PaneAgent
	}
	m.mu.Lock()
	ws := m.activeWorkspaceLocked()
	var p *Pane
	if ws != nil {
		p = m.newWorkspaceTabLocked(ws, kind)
	}
	m.mu.Unlock()
	if ws != nil {
		m.emitChange()
	}
	return p
}

// FocusOrOpenTabWithKind focuses an existing pane of kind in the active workspace
// (searching the active tab first, then other tabs, restoring hidden panes if needed)
// or opens a new workspace tab for kind. prevTabID is non-zero when switching from
// a different tab so callers can offer an Esc-to-return flow.
func (m *WorkspaceManager) FocusOrOpenTabWithKind(kind PaneKind) (pane *Pane, prevTabID int, openedNewTab bool) {
	if kind == "" {
		kind = PaneAgent
	}
	m.mu.Lock()
	ws := m.activeWorkspaceLocked()
	if ws == nil {
		m.mu.Unlock()
		return nil, 0, false
	}
	curTab := ws.WorkspaceTab
	curTabID := 0
	if curTab != nil {
		curTabID = curTab.ID
	}

	findInTab := func(tab *WorkspaceTab) *Pane {
		if tab == nil {
			return nil
		}
		for _, id := range tab.Layout.LeafIDs() {
			if p := ws.Panes[id]; p != nil && p.Kind == kind {
				return p
			}
		}
		if idx := tab.hiddenIndexByKind(kind); idx >= 0 {
			if p := ws.Panes[tab.Hidden[idx].PaneID]; p != nil {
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
		return p, 0, false
	}

	for _, tab := range ws.tabs {
		if tab == curTab {
			continue
		}
		if p := findInTab(tab); p != nil {
			ws.WorkspaceTab = tab
			if tab.ZoomedPaneID != 0 && tab.ZoomedPaneID != p.ID {
				tab.ZoomedPaneID = 0
			}
			tab.ActivePaneID = p.ID
			m.mu.Unlock()
			m.emitChange()
			return p, curTabID, false
		}
	}

	p := m.newWorkspaceTabLocked(ws, kind)
	m.mu.Unlock()
	m.emitChange()
	return p, curTabID, true
}

func (m *WorkspaceManager) SwitchWorkspaceTab(workspaceID, tabID int) bool {
	m.mu.Lock()
	ws, idx := m.findWorkspaceTabLocked(workspaceID, tabID)
	if idx < 0 {
		m.mu.Unlock()
		return false
	}
	m.activeWSID = ws.ID
	ws.WorkspaceTab = ws.tabs[idx]
	m.mu.Unlock()
	m.emitChange()
	return true
}

// MoveWorkspaceTab reorders tabID within workspaceID to 0-based newIndex.
func (m *WorkspaceManager) MoveWorkspaceTab(workspaceID, tabID, newIndex int) bool {
	m.mu.Lock()
	ws, oldIdx := m.findWorkspaceTabLocked(workspaceID, tabID)
	if oldIdx < 0 || len(ws.tabs) < 2 {
		m.mu.Unlock()
		return false
	}
	if newIndex < 0 {
		newIndex = 0
	}
	if newIndex >= len(ws.tabs) {
		newIndex = len(ws.tabs) - 1
	}
	if newIndex == oldIdx {
		m.mu.Unlock()
		return false
	}
	tab := ws.tabs[oldIdx]
	ws.tabs = append(ws.tabs[:oldIdx], ws.tabs[oldIdx+1:]...)
	ws.tabs = append(ws.tabs[:newIndex], append([]*WorkspaceTab{tab}, ws.tabs[newIndex:]...)...)
	m.mu.Unlock()
	m.emitChange()
	return true
}

func (m *WorkspaceManager) CloseWorkspaceTab(workspaceID, tabID int) error {
	m.mu.Lock()
	ws, idx := m.findWorkspaceTabLocked(workspaceID, tabID)
	if idx < 0 {
		m.mu.Unlock()
		return fmt.Errorf("tab %d not found in workspace %d", tabID, workspaceID)
	}
	if len(ws.tabs) == 1 {
		m.mu.Unlock()
		return fmt.Errorf("cannot close the last tab in a workspace")
	}
	tab := ws.tabs[idx]
	ids := tab.allPaneIDs()
	panes := make([]*Pane, 0, len(ids))
	for _, id := range ids {
		panes = append(panes, ws.Panes[id])
		delete(ws.Panes, id)
	}
	ws.tabs = append(ws.tabs[:idx], ws.tabs[idx+1:]...)
	if tab == ws.WorkspaceTab {
		ws.WorkspaceTab = ws.tabs[min(idx, len(ws.tabs)-1)]
	}
	m.mu.Unlock()
	for _, p := range panes {
		if p != nil {
			m.publishEvent(daemon.MuxEvent{
				Type:        "pane.closed",
				PaneUID:     p.UID,
				WorkspaceID: workspaceID,
				TabID:       tabID,
				PaneID:      p.ID,
			})
		}
		go closePaneResources(p)
	}
	m.emitChange()
	return nil
}

func (m *WorkspaceManager) findWorkspaceTabLocked(workspaceID, tabID int) (*Workspace, int) {
	for _, ws := range m.workspaces {
		if ws.ID != workspaceID {
			continue
		}
		for idx, tab := range ws.tabs {
			if tab.ID == tabID {
				return ws, idx
			}
		}
	}
	return nil, -1
}

// RenameWorkspace sets a workspace's title; an empty title restores the auto
// name (branch, then root directory name).
func (m *WorkspaceManager) RenameWorkspace(wsID int, title string) bool {
	m.mu.Lock()
	var found bool
	for _, ws := range m.workspaces {
		if ws.ID == wsID {
			ws.Title = strings.TrimSpace(title)
			found = true
			break
		}
	}
	m.mu.Unlock()
	if found {
		m.emitChange()
	}
	return found
}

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
	opts.interactive = true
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
