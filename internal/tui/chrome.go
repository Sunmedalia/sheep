package tui

import (
	"fmt"

	"strings"

	"dodo/internal/core"
	"github.com/gdamore/tcell/v3"
)

func (a *App) toggleSidebar() {
	a.zen = false
	vs := a.currentView()
	if vs.ZoomedPaneID > 0 && vs.Layout != nil && vs.Layout.FindLeaf(vs.ZoomedPaneID) != nil {
		wsID, tabID := a.viewScope()
		a.mgr.ToggleZoomIn(wsID, tabID)
		a.sidebarOpen = true
		a.sidebarManual = true
		if a.sidebarWidth > 0 && a.sidebarWidth < sidebarMinWidth {
			a.sidebarWidth = sidebarDefaultWidth
		}
		return
	}
	a.sidebarOpen = a.sidebarRect.W == 0
	a.sidebarManual = true
	if a.sidebarOpen && a.sidebarWidth > 0 && a.sidebarWidth < sidebarMinWidth {
		a.sidebarWidth = sidebarDefaultWidth
	}
	if !a.sidebarOpen {
		if a.focus == FocusSidebar {
			a.SyncFocusWithActivePane()
		}
		if a.modal != nil && a.modal.Dropdown && a.modal.projectMode == switchProjects {
			a.dismissAllModals()
		}
	}
}

func (a *App) frameGlobalStats() core.GlobalStats {
	if a.inDrawFrame && a.frameStatsValid {
		return a.frameStats
	}
	stats := a.mgr.GlobalStats()
	if a.inDrawFrame {
		a.frameStats = stats
		a.frameStatsValid = true
	}
	return stats
}

func (a *App) frameWorkspaceStatuses() []core.WorkspaceStatus {
	if a.inDrawFrame && a.frameStatusesValid {
		return a.frameStatuses
	}
	statuses := a.mgr.WorkspaceStatuses()
	if a.inDrawFrame {
		a.frameStatuses = statuses
		a.frameStatusesValid = true
	}
	return statuses
}

type paneBarStatus struct {
	title          string
	text           string
	style          tcell.Style
	keepAgentBadge bool
}

// Count layout leaves, not rendered rectangles: a narrow viewport may
// temporarily show just the active pane of a multi-pane tab.
func (a *App) singlePaneTab() bool {
	return a.topBarRect.H > 0 && len(a.curView.LeafIDs) == 1 && !a.inPopupRender
}

// drawTopBar renders the single-row top tab bar: sidebar toggle on the left,
// workspace tabs and compact "+" button as the primary content, and global
// status pills anchored on the right.
func (a *App) drawTopBar() {
	r := a.topBarRect
	a.fill(r, a.styles.Chrome)
	stats := a.frameGlobalStats()

	x := r.X + 1
	muted := a.styles.Chrome.Foreground(a.palette.Muted)
	sidebarLabel := " ◧ "
	if a.ascii {
		sidebarLabel = " [|] "
	}
	sw := a.drawPill(x, r.Y, sidebarLabel, muted)
	a.registerClick(core.Rect{X: x, Y: r.Y, W: sw, H: 1}, a.toggleSidebar)
	x += sw + 1
	if a.sidebarRect.W > 0 {
		if a.projectClient() != nil && a.canvasRect.X > x+4 {
			a.drawTopBarProjectButton(x, r.Y, a.canvasRect.X-x-1)
		} else if a.canvasRect.X > x+4 {
			a.put(x, r.Y, 4, "dodo", a.styles.Chrome.Bold(true))
		}
		// The first tab's padding sits directly above the pane's left border.
		x = a.canvasRect.X
	}

	workspaceID, tabs := a.currentWorkspaceTabs()
	rx := r.X + r.W - 1
	if a.singlePaneTab() {
		rx -= 2 * paneButtonWidth
		id := a.curView.LeafIDs[0]
		a.drawSplitButtons(rx, r.Y, id, a.styles.Chrome.Foreground(a.palette.FG))
		if len(tabs) > 1 {
			// Reuse pane-header drag and double-click behavior without
			// taking over the tab label's reorder gesture.
			grip := "⠿"
			if a.ascii {
				grip = ":"
			}
			if rx-x >= 15 { // leave 12 cells for the compact tab strip
				grip = " " + grip + " "
			}
			w := displayWidth(grip)
			rx -= w
			a.drawPill(rx, r.Y, grip, a.styles.Chrome.Foreground(a.palette.FG))
			a.paneHeaders = append(a.paneHeaders, paneHeaderHit{
				rect: core.Rect{X: rx, Y: r.Y, W: w, H: 1},
				wsID: a.curView.WSID, tabID: a.curView.TabID,
				paneID: id, label: a.tabPaneStatus.title,
			})
		}
		if gid := a.groupSessionHideTarget(id); gid != "" && rx-x >= 19 {
			rx--
			const hideLbl = " Hide "
			rx -= len(hideLbl)
			a.drawPill(rx, r.Y, hideLbl, a.styles.AccentPill)
			targetID, targetGID := id, gid
			a.registerClick(core.Rect{X: rx, Y: r.Y, W: len(hideLbl), H: 1}, func() {
				a.hideOrReturnGroupSession(targetID, targetGID)
			})
		}
		rx--
	}
	statusMinX := x + min(24, max(12, (r.W-x)/2))

	// Status pills are anchored on the right and yield to the tab strip first.
	pill := func(label string, st tcell.Style, onClick func()) {
		w := displayWidth(label)
		if rx-w < statusMinX {
			return
		}
		rx -= w
		a.drawPill(rx, r.Y, label, st)
		if onClick != nil {
			a.registerClick(core.Rect{X: rx, Y: r.Y, W: w, H: 1}, onClick)
		}
		rx--
	}
	if stats.PendingPermissions > 0 {
		mark := "⚠"
		if a.ascii {
			mark = "!"
		}
		pill(fmt.Sprintf(" %s %d perm ", mark, stats.PendingPermissions), a.styles.WarningPill, a.jumpToPermission)
	}
	showPaneStatus := a.tabPaneStatus.text != "" && rx-statusMinX >= 5
	if showPaneStatus {
		status := a.tabPaneStatus
		st := status.style
		if !st.HasReverse() && st.GetBackground() == a.palette.BG {
			st = st.Background(a.styles.Chrome.GetBackground())
		}
		pill(" "+a.fit(status.text, min(36, rx-statusMinX-2))+" ", st, nil)
	}
	if doneLabel, donePaneID, isUnread := a.topBarDoneNotice(); doneLabel != "" {
		targetID := donePaneID
		unread := isUnread
		pill(doneLabel, a.styles.SuccessPill, func() {
			if unread {
				a.jumpToCompletedAgent(targetID)
			} else {
				a.dismissRecentDoneNotice()
			}
		})
	}
	if stats.UnreadInbox > 0 {
		mark := "✉"
		if a.ascii {
			mark = "M"
		}
		pill(fmt.Sprintf(" %s %d ", mark, stats.UnreadInbox), a.styles.Chrome, a.openInboxPane)
	}
	if n := a.attachedClientCount(); n > 1 {
		label := fmt.Sprintf(" ⧉ %d clients ", n)
		if a.ascii {
			label = fmt.Sprintf(" %d clients ", n)
		}
		pill(label, a.styles.Chrome.Foreground(a.palette.Info), nil)
	}

	if tabsW := rx - x + 1; tabsW > 0 {
		a.drawWorkspaceTabs(core.Rect{X: x, Y: r.Y, W: tabsW, H: 1}, workspaceID, tabs, showPaneStatus)
	}
}

func (a *App) toggleInboxFromMenu() {
	vs := a.currentView()
	switch a.paneState(core.PaneInbox) {
	case core.PaneVisible:
		if len(vs.LeafIDs) > 1 {
			a.togglePaneVisibility(core.PaneInbox)
			return
		}
		if p := a.currentPane(); p != nil {
			if iv := a.inboxViews[p.ID]; iv != nil && iv.returnTabID > 0 && iv.returnTabID != vs.TabID {
				a.switchWorkspaceTab(vs.WSID, iv.returnTabID)
			}
		}
		if a.currentView().TabID == vs.TabID {
			if _, tabs := a.currentWorkspaceTabs(); len(tabs) > 1 {
				a.cycleWorkspaceTab(-1)
			}
		}
	case core.PaneHidden:
		a.togglePaneVisibility(core.PaneInbox)
	default:
		a.openInboxPane()
	}
}

func (a *App) toggleGroupFromMenu() {
	vs := a.currentView()
	switch a.paneState(core.PaneGroup) {
	case core.PaneVisible:
		if len(vs.LeafIDs) > 1 {
			a.togglePaneVisibility(core.PaneGroup)
			return
		}
		if p := a.currentPane(); p != nil {
			if gv := a.groupViews[p.ID]; gv != nil && gv.returnTabID > 0 && gv.returnTabID != vs.TabID {
				a.switchWorkspaceTab(vs.WSID, gv.returnTabID)
			}
		}
		if a.currentView().TabID == vs.TabID {
			if _, tabs := a.currentWorkspaceTabs(); len(tabs) > 1 {
				a.cycleWorkspaceTab(-1)
			}
		}
	case core.PaneHidden:
		a.togglePaneVisibility(core.PaneGroup)
	default:
		a.openGroupPane()
	}
}

// openTopActionsDropdown opens the unified sectioned Menu dropdown containing
// pane toggles, creation actions, and workbench/project controls.
func (a *App) openTopActionsDropdown(anchor core.Rect, ws *core.Workspace, pendingReviews, unreadInbox int) {
	hiddenMark := "•"
	diffMark := "Δ"
	inboxMark := "✉"
	if a.ascii {
		hiddenMark = "*"
		diffMark = "D"
		inboxMark = "M"
	}
	paneItem := func(kind core.PaneKind, label, cmdID, fallbackShortcut string, onClick func()) ModalItem {
		lbl := label
		badge := a.shortcutBadge(cmdID, fallbackShortcut)
		tone := toneDefault
		active := false
		switch a.paneState(kind) {
		case core.PaneVisible:
			lbl = "* " + lbl
			badge = "open"
			active = true
		case core.PaneHidden:
			lbl += hiddenMark
			badge = "hidden"
			tone = toneMuted
		default:
			if kind == core.PaneDiff && pendingReviews > 0 {
				badge = fmt.Sprintf("%s%d", diffMark, pendingReviews)
				tone = toneInfo
			}
		}
		if kind == core.PaneInbox && unreadInbox > 0 {
			badge = fmt.Sprintf("%s %d", inboxMark, unreadInbox)
			tone = toneInfo
		}
		return ModalItem{
			Label:     lbl,
			Badge:     badge,
			BadgeTone: tone,
			Active:    active,
			Action:    onClick,
		}
	}
	toggleKind := func(kind core.PaneKind) func() {
		return func() { a.togglePaneVisibility(kind) }
	}
	items := []ModalItem{
		{Label: "Panes", Section: true},
		paneItem(core.PaneAgent, "Agent", "pane.agent", "Alt+A", toggleKind(core.PaneAgent)),
		paneItem(core.PaneFiles, "Files", "pane.files", "Alt+F", toggleKind(core.PaneFiles)),
		paneItem(core.PaneDiff, "Diff", "pane.diff", "Alt+D", toggleKind(core.PaneDiff)),
		paneItem(core.PaneTerminal, "Term", "pane.terminal", "Alt+T", toggleKind(core.PaneTerminal)),
		paneItem(core.PaneInbox, "Inbox", "pane.inbox", "Alt+I", a.toggleInboxFromMenu),
		paneItem(core.PaneGroup, "Groups", "pane.group", "Alt+G", a.toggleGroupFromMenu),
		paneItem(core.PaneConfig, "Settings", "app.settings", "/settings", toggleKind(core.PaneConfig)),
	}
	if hidden := a.hiddenPanes(); len(hidden) > 0 {
		items = append(items, ModalItem{
			Label:     "Restore Hidden",
			Badge:     fmt.Sprintf("%d hidden", len(hidden)),
			BadgeTone: toneMuted,
			Action:    a.openHiddenPanesModal,
		})
	}
	floatLabel := "Floating Term"
	floatBadge := a.shortcutBadge("pane.toggle_floating", "Alt+Space")
	floatActive := false
	if a.hasVisibleFloatingPopup() {
		floatLabel = "* Floating Term"
		floatBadge = "open"
		floatActive = true
	}
	items = append(items, ModalItem{
		Label:  floatLabel,
		Badge:  floatBadge,
		Active: floatActive,
		Action: a.toggleFloatingPopup,
	})

	items = append(items,
		ModalItem{Label: "Create", Section: true},
		ModalItem{
			Label:  "+ Space",
			Badge:  a.shortcutBadge("workspace.new", "Alt+N"),
			Action: a.openNewWorkspaceModal,
		},
	)
	if ws != nil {
		items = append(items, ModalItem{
			Label:  "+ Tab",
			Badge:  a.shortcutBadge("tab.new", "Alt+Shift+N"),
			Action: a.openNewTabPickerModal,
		})
	}
	if a.projectClient() != nil {
		items = append(items, ModalItem{
			Label:  "+ Project",
			Action: a.openProject,
		})
	}

	items = append(items, ModalItem{Label: "Workbench", Section: true})
	if a.projectClient() != nil {
		projBadge := a.shortcutBadge("project.switch", "")
		projTone := toneDefault
		if attnText, attnTone := a.otherProjectsAttention(); attnText != "" {
			projBadge = attnText
			projTone = attnTone
		}
		items = append(items, ModalItem{
			Label:     "Switch Project",
			Badge:     projBadge,
			BadgeTone: projTone,
			Action:    func() { a.projectPicker(switchProjects) },
		})
	}
	items = append(items,
		ModalItem{
			Label:  "Tasks",
			Action: a.openTasks,
		},
		ModalItem{
			Label:  "Layout Presets",
			Badge:  a.shortcutBadge("pane.layout_presets", "Ctrl+Space M"),
			Action: a.openLayoutPresetsModal,
		},
		ModalItem{
			Label:  "Switch Theme",
			Badge:  a.activeThemeBadge(),
			Action: a.openThemePickerModal,
		},
		ModalItem{
			Label:  "Commands",
			Badge:  a.shortcutBadge("app.commands", "Ctrl+K"),
			Action: a.openCommandPalette,
		},
	)
	if a.daemon != nil {
		items = append(items,
			ModalItem{
				Label:  "Detach",
				Badge:  a.shortcutBadge("app.quit", ""),
				Action: func() { a.detachReq = true },
			},
			ModalItem{
				Label:   "Shutdown Daemon",
				warning: true,
				Action:  a.RequestQuit,
			},
		)
	} else {
		items = append(items, ModalItem{
			Label:   "Quit dodo",
			warning: true,
			Badge:   a.shortcutBadge("app.quit", ""),
			Action:  a.RequestQuit,
		})
	}

	anchorCopy := anchor
	a.openModal(&Modal{
		Title:       "Menu",
		Hint:        "Enter / click runs action" + a.dotSep() + "Esc closes",
		Items:       items,
		Dropdown:    true,
		Anchor:      &anchorCopy,
		MaxRows:     24,
		mouseSelect: true,
	})
}

func (a *App) newWorkspaceTab() {
	a.newWorkspaceTabWithKind(core.PaneAgent)
}

func (a *App) newWorkspaceTabWithKind(kind core.PaneKind) {
	wsID, _ := a.viewScope()
	p, newTabID := a.mgr.NewWorkspaceTabIn(wsID, kind, !a.viewOverride)
	if a.viewOverride && newTabID > 0 {
		a.viewTabID = newTabID
	}
	a.initConfigPane(p)
	a.SyncFocusWithActivePane()
}

func (a *App) switchWorkspaceTab(workspaceID, tabID int) {
	if a.viewOverride {
		vs := a.mgr.ViewSnapshotFor(workspaceID, tabID)
		if vs.WS != nil {
			a.viewWSID = vs.WSID
			a.viewTabID = vs.TabID
			a.SyncFocusWithActivePane()
		}
		return
	}
	if a.mgr.SwitchWorkspaceTab(workspaceID, tabID) {
		a.SyncFocusWithActivePane()
	}
}

const tabLabelMax = 16

// drawWorkspaceTabs renders the workspace tab strip and compact "+" button inside r.
func (a *App) drawWorkspaceTabs(r core.Rect, workspaceID int, tabs []core.WorkspaceTabStatus, showPaneStatus bool) {
	if r.W <= 0 || r.H <= 0 || len(tabs) == 0 {
		return
	}
	newLabel := " + "
	moreLabel := " Tabs "
	newW := displayWidth(newLabel)
	moreW := displayWidth(moreLabel)
	x := r.X
	end := r.X + r.W - newW
	if end <= x {
		a.tabStripEndX = x
		if r.W >= newW {
			w := a.drawPill(x, r.Y, newLabel, a.styles.Chrome.Foreground(a.palette.Accent).Bold(true))
			plusRect := core.Rect{X: x, Y: r.Y, W: w, H: 1}
			a.registerClick(plusRect, func() { a.openNewTabDropdown(plusRect) })
		}
		return
	}

	closable := len(tabs) > 1
	labelMax := make([]int, len(tabs))
	widths := make([]int, len(tabs))
	badges := make([]string, len(tabs))
	active := 0
	for i, tab := range tabs {
		labelMax[i] = tabLabelMax
		// Keep aggregate indicators for hidden panes, but don't repeat
		// the sole pane's live status beside its tab label.
		var bStr string
		if !tab.Active || !showPaneStatus || a.tabPaneStatus.keepAgentBadge || tab.Hidden > 0 {
			bStr, _ = a.tabBadge(tab, a.styles.Chrome)
		}
		badges[i] = bStr
		bw := 0
		if bStr != "" {
			bw = displayWidth(bStr) + 1
		}
		widths[i] = displayWidth(a.fit(tab.Label(), tabLabelMax)) + 2 + bw + 1 // pill + badge + gap
		if tab.Active {
			active = i
			if closable {
				widths[i] += 2 // close button
			}
		}
	}
	fits := func(lo, hi int) bool {
		sum := 0
		for i := lo; i <= hi; i++ {
			sum += widths[i]
		}
		limit := end - x
		if lo > 0 || hi < len(tabs)-1 {
			limit -= moreW + 1
		}
		return sum <= limit
	}
	// Grow a window around the active tab, preferring tabs to its right.
	lo, hi := active, active
	if !fits(lo, hi) {
		// Squeeze the active tab's label so it and its close button stay reachable.
		overflowW := 0
		if lo > 0 || hi < len(tabs)-1 {
			overflowW = moreW + 1
		}
		closeW := 0
		if closable {
			closeW = 2
		}
		badgeW := 0
		if badges[active] != "" {
			badgeW = displayWidth(badges[active]) + 1
		}
		// Protect the active tab and "+" even when the overflow menu can't fit.
		available := end - x - 2 - closeW - 1
		if overflowW > 0 && available-badgeW-overflowW < 2 {
			moreLabel = a.caretDown()
			moreW = displayWidth(moreLabel)
			overflowW = moreW + 1
		}
		if available-badgeW < 2 {
			badges[active] = ""
			badgeW = 0
		}
		if available-badgeW-overflowW < 2 {
			overflowW = 0
		}
		room := available - overflowW - badgeW
		labelMax[active] = max(2, room)
		widths[active] = displayWidth(a.fit(tabs[active].Label(), labelMax[active])) + 2 + closeW + badgeW + 1
	}
	for grew := true; grew; {
		grew = false
		if hi+1 < len(tabs) && fits(lo, hi+1) {
			hi++
			grew = true
		}
		if lo > 0 && hi >= lo && fits(lo-1, hi) {
			lo--
			grew = true
		}
	}

	for i := lo; i <= hi; i++ {
		x += a.drawWorkspaceTab(x, r.Y, workspaceID, tabs[i], labelMax[i], closable, badges[i]) + 1
	}
	if (lo > 0 || hi < len(tabs)-1) && x+moreW+1 <= end {
		w := a.drawPill(x, r.Y, moreLabel, a.styles.Raised)
		moreRect := core.Rect{X: x, Y: r.Y, W: w, H: 1}
		a.registerClick(moreRect, func() { a.openWorkspaceTabsDropdown(moreRect) })
		x += w + 1
	}
	a.tabStripEndX = x
	if x+newW <= r.X+r.W {
		w := a.drawPill(x, r.Y, newLabel, a.styles.Chrome.Foreground(a.palette.Accent).Bold(true))
		plusRect := core.Rect{X: x, Y: r.Y, W: w, H: 1}
		a.registerClick(plusRect, func() { a.openNewTabDropdown(plusRect) })
	}
}

func (a *App) drawWorkspaceTab(x, y, workspaceID int, tab core.WorkspaceTabStatus, labelMax int, closable bool, badge string) int {
	st := a.styles.Chrome.Foreground(a.palette.Muted)
	if tab.Active {
		st = a.styles.ActiveTab
	}
	if a.dragTab != nil && a.dragTab.dragging && a.dragVisibleForDraw(a.dragTab.clientID) && a.dragTab.wsID == workspaceID && a.dragTab.tabID == tab.ID {
		st = a.styles.AccentPill.Bold(true)
	}
	label := " " + a.fit(tab.Label(), labelMax) + " "
	w := a.drawPill(x, y, label, st)
	// The divider runs through the center of its cell. Paint only the
	// right half of the leading padding without shifting the text or hitbox.
	if tab.Active && a.sidebarRect.W > 0 && x == a.canvasRect.X {
		edge := a.styles.Chrome
		glyph := " "
		if !a.ascii {
			fill := st.GetBackground()
			if st.HasReverse() {
				fill = st.GetForeground()
			}
			edge = edge.Foreground(fill)
			glyph = "▐"
		}
		a.put(x, y, 1, glyph, edge)
	}
	if badge != "" {
		_, bSt := a.tabBadge(tab, st)
		w += a.drawPill(x+w, y, badge+" ", bSt)
	}
	tabRect := core.Rect{X: x, Y: y, W: w, H: 1}
	tabID := tab.ID
	tabActive := tab.Active
	a.tabHits = append(a.tabHits, tabDragHit{
		rect:   tabRect,
		wsID:   workspaceID,
		tabID:  tabID,
		index:  max(0, tab.Index-1),
		label:  tab.Label(),
		active: tabActive,
	})
	a.registerClick(tabRect, func() {
		a.switchWorkspaceTab(workspaceID, tabID)
	})
	if tabActive {
		a.registerDoubleClick(tabRect, func() {
			a.openRenameTabModalFor(workspaceID, tabID)
		})
	}
	a.registerRightClick(tabRect, func() {
		a.openTabContextMenu(tabRect, workspaceID, tabID)
	})
	if tab.Active && closable {
		glyph := "×"
		if a.ascii {
			glyph = "x"
		}
		closeX := x + w
		width := a.drawPill(closeX, y, glyph+" ", st)
		a.registerClick(core.Rect{X: closeX, Y: y, W: width, H: 1}, func() {
			a.closeWorkspaceTab(workspaceID, tab.ID)
		})
		w += width
	}
	return w
}

type sidebarSelection struct {
	idx     int
	ws      int
	tab     int
	pane    int
	groupID string
}

type sidebarEntry struct {
	isTab                         bool
	isLastTab                     bool
	isPane                        bool
	isLastPane                    bool
	parentHasTabs                 bool
	groupID, groupName, groupInfo string
	groupActive                   bool
	groupArchived                 bool
	wsSlot                        int // 1-based workspace display index
	wsID                          int
	tabID                         int
	paneID                        int
	ws                            core.WorkspaceStatus
	tab                           core.WorkspaceTabStatus
	pane                          core.PaneStatus
}

func (a *App) sidebarEntries() []sidebarEntry {
	if a.sidebarMode == sidebarGroups {
		return a.groupSidebarEntries()
	}
	statuses := a.frameWorkspaceStatuses()
	var viewWSID, viewTabID, viewPaneID int
	if a.viewOverride {
		vs := a.currentView()
		viewWSID, viewTabID, viewPaneID = vs.WSID, vs.TabID, vs.ActivePaneID
	}
	entries := make([]sidebarEntry, 0, len(statuses)*2)
	for i, st := range statuses {
		if a.viewOverride {
			st.Active = st.WorkspaceID == viewWSID
			tabsCopy := make([]core.WorkspaceTabStatus, len(st.Tabs))
			copy(tabsCopy, st.Tabs)
			if st.Active {
				for ti := range tabsCopy {
					tabsCopy[ti].Active = tabsCopy[ti].ID == viewTabID
					if tabsCopy[ti].Active && len(tabsCopy[ti].Panes) > 0 {
						panesCopy := make([]core.PaneStatus, len(tabsCopy[ti].Panes))
						copy(panesCopy, tabsCopy[ti].Panes)
						for pi := range panesCopy {
							panesCopy[pi].Active = panesCopy[pi].ID == viewPaneID
						}
						tabsCopy[ti].Panes = panesCopy
					}
				}
			}
			st.Tabs = tabsCopy
		}
		if a.sidebarMode == sidebarAgents {
			for _, tab := range st.Tabs {
				for _, p := range tab.Panes {
					if isAgentPane(p) {
						entries = append(entries, sidebarEntry{isPane: true, wsSlot: i + 1, wsID: st.WorkspaceID, tabID: tab.ID, paneID: p.ID, ws: st, tab: tab, pane: p})
					}
				}
			}
			continue
		}
		entries = append(entries, sidebarEntry{wsSlot: i + 1, wsID: st.WorkspaceID, ws: st})
		if !a.sidebarExpanded[st.WorkspaceID] {
			continue
		}
		if len(st.Tabs) > 1 {
			for j, tab := range st.Tabs {
				isLastTab := j == len(st.Tabs)-1
				entries = append(entries, sidebarEntry{
					isTab:     true,
					isLastTab: isLastTab,
					wsSlot:    i + 1,
					wsID:      st.WorkspaceID,
					tabID:     tab.ID,
					ws:        st,
					tab:       tab,
				})
				if len(tab.Panes) > 1 && a.sidebarTabExpanded[sidebarTabKey{wsID: st.WorkspaceID, tabID: tab.ID}] {
					for k, pane := range tab.Panes {
						entries = append(entries, sidebarEntry{
							isPane:        true,
							isLastPane:    k == len(tab.Panes)-1,
							isLastTab:     isLastTab,
							parentHasTabs: true,
							wsSlot:        i + 1,
							wsID:          st.WorkspaceID,
							tabID:         tab.ID,
							paneID:        pane.ID,
							ws:            st,
							tab:           tab,
							pane:          pane,
						})
					}
				}
			}
		} else if len(st.Tabs) == 1 && len(st.Tabs[0].Panes) > 1 {
			onlyTab := st.Tabs[0]
			for k, pane := range onlyTab.Panes {
				entries = append(entries, sidebarEntry{
					isPane:     true,
					isLastPane: k == len(onlyTab.Panes)-1,
					wsSlot:     i + 1,
					wsID:       st.WorkspaceID,
					tabID:      onlyTab.ID,
					paneID:     pane.ID,
					ws:         st,
					tab:        onlyTab,
					pane:       pane,
				})
			}
		}
	}
	if a.sidebarMode == sidebarAgents {
		sortAgentSidebarEntries(entries, a.attention.unreadDone)
	}
	return entries
}

func (a *App) paneStatusBadge(state string, rowSt tcell.Style) (string, tcell.Style) {
	pick := func(uni, ascii string) string {
		if a.ascii {
			return ascii
		}
		return uni
	}
	switch state {
	case "open", "detected":
		return pick("◇", "-"), rowSt.Foreground(a.palette.Muted)
	case "active":
		return pick("◆", "+"), rowSt.Foreground(a.palette.Info)
	case "permission", "blocked":
		return pick("⚠", "!"), rowSt.Foreground(a.palette.Warning).Bold(true)
	case "running":
		return pick("●", "*"), rowSt.Foreground(a.palette.Info).Bold(true)
	case "error":
		return pick("✕", "x"), rowSt.Foreground(a.palette.Danger)
	case "done":
		return pick("✓", "ok"), rowSt.Foreground(a.palette.Success).Bold(true)
	case "idle":
		return pick("○", "."), rowSt.Foreground(a.palette.Muted)
	default:
		return "", rowSt
	}
}

// statusChip keeps native and hooked agent headers on the same icon and
// color scheme, without changing the text of mode or permission prompts.
func (a *App) statusChip(state, label string) (string, tcell.Style) {
	icon, st := a.paneStatusBadge(state, a.styles.Base)
	if state == "running" {
		icon = spinnerGlyph(a.animFrame, a.ascii)
	}
	if icon == "" {
		return label, st
	}
	return icon + " " + label, st.Bold(state != "idle")
}

// drawSidebar renders the left workspace, tab, and optional pane/agent tree.
func (a *App) drawSidebar() {
	r := a.sidebarRect
	a.fill(r, a.styles.Surface)
	a.sidebarListRect = core.Rect{}
	a.sidebarTotalRows = 0
	if r.W < 8 || r.H < 4 {
		return
	}

	focused := a.focus == FocusSidebar && a.modal == nil && a.formModal == nil && !a.hasVisibleFloatingPopup()
	entries := a.sidebarEntries()
	a.drawSidebarTabs(r)
	if prev := a.sidebarAnchor; focused && prev.idx == a.sidebarIdx && (prev.ws != 0 || prev.groupID != "") {
		for i, e := range entries {
			if a.sidebarMode == sidebarGroups {
				if e.groupID == prev.groupID {
					a.sidebarIdx = i
					break
				}
			} else if e.wsID == prev.ws && e.tabID == prev.tab && e.paneID == prev.pane {
				a.sidebarIdx = i
				break
			}
		}
	}
	if a.sidebarIdx >= len(entries) {
		a.sidebarIdx = max(0, len(entries)-1)
	}

	if a.sidebarIdx >= 0 && a.sidebarIdx < len(entries) {
		e := entries[a.sidebarIdx]
		a.sidebarAnchor = sidebarSelection{a.sidebarIdx, e.wsID, e.tabID, e.paneID, e.groupID}
	} else {
		a.sidebarAnchor = sidebarSelection{}
	}
	listY := r.Y + 2
	listMaxY := r.Y + r.H - 2
	availRows := max(1, listMaxY-listY)

	entryRows := func(e sidebarEntry) int {
		if a.sidebarMode != sidebarSpaces {
			return 2
		}
		if !e.isTab && !e.isPane {
			rows := 1
			if e.ws.Branch != "" && e.ws.Branch != e.ws.Title {
				rows++
			}
			return rows
		}
		return 1
	}

	rowStart := make([]int, len(entries))
	totalRows := 0
	for i, e := range entries {
		rowStart[i] = totalRows
		totalRows += entryRows(e)
	}
	hasSB := totalRows > availRows && r.W >= 12
	contentW := r.W
	if hasSB {
		contentW--
	}
	a.sidebarListRect = core.Rect{X: r.X, Y: listY, W: contentW, H: availRows}
	a.sidebarTotalRows = totalRows
	maxScroll := max(0, totalRows-availRows)
	a.sidebarScroll = max(0, min(maxScroll, a.sidebarScroll))
	if a.sidebarFollowCursor && a.sidebarIdx >= 0 && a.sidebarIdx < len(entries) {
		selTop := rowStart[a.sidebarIdx]
		selBot := selTop + entryRows(entries[a.sidebarIdx])
		if selTop < a.sidebarScroll {
			a.sidebarScroll = selTop
		} else if selBot > a.sidebarScroll+availRows {
			a.sidebarScroll = selBot - availRows
		}
		a.sidebarScroll = max(0, min(maxScroll, a.sidebarScroll))
	}

	// Subtle top & bottom divider lines with clickable overflow arrows.
	rule := "─"
	if a.ascii {
		rule = "-"
	}
	ruleSt := a.styles.Surface.Foreground(a.palette.Border)
	if r.Y+1 < r.Y+r.H {
		a.putRepeat(r.X, r.Y+1, r.W, rule, ruleSt)
		if a.sidebarScroll > 0 && r.W >= 4 {
			arrow := "↑"
			if a.ascii {
				arrow = "^"
			}
			ax := r.X + r.W - 2
			a.put(ax, r.Y+1, 1, arrow, a.styles.Surface.Foreground(a.palette.Accent))
			a.registerClick(core.Rect{X: ax - 1, Y: r.Y + 1, W: 3, H: 1}, func() {
				a.sidebarScroll = max(0, a.sidebarScroll-max(1, availRows-1))
				a.sidebarFollowCursor = false
				a.focusSidebar()
			})
		}
	}
	if listMaxY < r.Y+r.H-1 && listMaxY > r.Y+1 {
		a.putRepeat(r.X, listMaxY, r.W, rule, ruleSt)
		if a.sidebarScroll < maxScroll && r.W >= 4 {
			arrow := "↓"
			if a.ascii {
				arrow = "v"
			}
			ax := r.X + r.W - 2
			a.put(ax, listMaxY, 1, arrow, a.styles.Surface.Foreground(a.palette.Accent))
			a.registerClick(core.Rect{X: ax - 1, Y: listMaxY, W: 3, H: 1}, func() {
				a.sidebarScroll = min(maxScroll, a.sidebarScroll+max(1, availRows-1))
				a.sidebarFollowCursor = false
				a.focusSidebar()
			})
		}
	}

	if hasSB {
		a.drawInteractiveScrollbar(r.X+r.W-1, listY, availRows, totalRows, a.sidebarScroll, availRows, func(top int) {
			a.sidebarScroll = top
			a.sidebarFollowCursor = false
		})
	}

	if a.sidebarMode == sidebarGroups && len(entries) == 0 && listY < listMaxY {
		msg := "No groups yet"
		if a.groupList.err != nil {
			msg = a.groupList.err.Error()
		}
		a.put(r.X+2, listY, max(0, contentW-3), a.fit(msg, max(0, contentW-3)), a.styles.Muted)
	}
	if a.sidebarMode == sidebarAgents && len(entries) == 0 && listY < listMaxY {
		a.put(r.X+2, listY, max(0, contentW-3), a.fit("No agents", max(0, contentW-3)), a.styles.Surface.Foreground(a.palette.Muted))
	}

	for idx, e := range entries {
		eTop := rowStart[idx]
		eH := entryRows(e)
		if eTop+eH <= a.sidebarScroll {
			continue
		}
		if eTop >= a.sidebarScroll+availRows {
			break
		}
		y := listY + eTop - a.sidebarScroll
		if a.sidebarMode != sidebarSpaces {
			rr := core.Rect{X: r.X, Y: y, W: contentW, H: eH}
			if a.sidebarMode == sidebarGroups {
				a.drawGroupRow(rr, listY, listMaxY, e, idx, focused)
			} else {
				a.drawAgentRow(rr, listY, listMaxY, e, idx, focused)
			}
			continue
		}

		if !e.isTab && !e.isPane {
			st := e.ws
			wsID := e.wsID
			entryIdx := idx
			if y >= listY && y < listMaxY {
				rowR := core.Rect{X: r.X, Y: y, W: contentW, H: 1}
				rowSt := a.styles.Surface.Foreground(a.palette.Muted)
				hasCurrentChild := false
				if st.Active {
					for _, child := range entries[idx+1:] {
						if child.wsID != e.wsID {
							break
						}
						if child.tab.Active && (child.isTab || child.pane.Active) {
							hasCurrentChild = true
							break
						}
					}
				}
				if hasCurrentChild {
					rowSt = a.styles.Surface.Foreground(a.palette.FG).Bold(true)
				} else if st.Active {
					rowSt = a.styles.Raised.Foreground(a.palette.FG).Bold(true)
					a.fill(rowR, rowSt)
					if !a.sidebarExpanded[st.WorkspaceID] {
						mark := "┃"
						if a.ascii {
							mark = ">"
						}
						a.put(r.X, y, 1, mark, a.styles.Raised.Foreground(a.palette.Accent).Bold(true))
					}
				}
				if focused && idx == a.sidebarIdx {
					rowSt = a.styles.Selection
					a.fill(rowR, rowSt)
				}

				expandable := st.TabCount > 1 || (len(st.Tabs) == 1 && len(st.Tabs[0].Panes) > 1)
				caretW := 0
				if expandable {
					expMark := a.caretRight()
					if a.sidebarExpanded[st.WorkspaceID] {
						expMark = a.caretDown()
					}
					a.put(r.X+1, y, 1, expMark, rowSt.Foreground(a.palette.Muted))
					caretW = 2
				}

				badge, badgeSt := a.workspaceBadge(st, rowSt)
				countPill := ""
				countPillW := 0
				if expandable && !a.sidebarExpanded[st.WorkspaceID] {
					if st.TabCount > 1 {
						countPill = fmt.Sprintf("%dt", st.TabCount)
					} else if len(st.Tabs) == 1 && len(st.Tabs[0].Panes) > 1 {
						countPill = fmt.Sprintf("%dp", len(st.Tabs[0].Panes))
					}
					countPillW = displayWidth(countPill)
				}
				bw := displayWidth(badge)
				rightUsed := 0
				closeX := -1
				if contentW >= 14 && focused && idx == a.sidebarIdx {
					closeGlyph := "×"
					if a.ascii {
						closeGlyph = "x"
					}
					closeX = r.X + contentW - 2
					closeSt := rowSt.Foreground(a.palette.Muted)
					a.put(closeX, y, 1, closeGlyph, closeSt)
					rightUsed += 2
				}
				if bw > 0 && contentW > rightUsed+bw+6 {
					a.put(r.X+contentW-rightUsed-bw-1, y, bw, badge, badgeSt)
					rightUsed += bw + 1
				}
				countX := -1
				if countPillW > 0 && contentW > rightUsed+countPillW+7 {
					pad := 1
					if rightUsed == 0 {
						pad = 2
					}
					countX = r.X + contentW - pad - rightUsed - countPillW
					a.put(countX, y, countPillW, countPill, rowSt.Foreground(a.palette.Muted))
					rightUsed += countPillW + pad
				}

				labelX := r.X + 3
				label := fmt.Sprintf("%d %s", e.wsSlot, st.Title)
				avail := max(2, r.X+contentW-rightUsed-1-labelX)
				a.put(labelX, y, avail, a.fit(label, avail), rowSt)

				// Register full-row click first so leading glyph has no dead zone,
				// then small controls on top (clicks are matched in reverse order).
				a.registerClick(rowR, func() {
					a.sidebarIdx = entryIdx
					a.sidebarFollowCursor = true
					a.switchWorkspaceByID(wsID)
					a.focusSidebar()
				})
				if st.Active {
					dblX := r.X
					if caretW > 0 {
						dblX = r.X + 3
					}
					dblW := max(1, r.X+contentW-rightUsed-dblX)
					a.registerDoubleClick(core.Rect{X: dblX, Y: y, W: dblW, H: 1}, func() {
						a.sidebarIdx = entryIdx
						a.openRenameWorkspaceModal(wsID)
					})
				}
				if expandable {
					a.registerClick(core.Rect{X: r.X + 1, Y: y, W: 2, H: 1}, func() {
						if a.sidebarExpanded == nil {
							a.sidebarExpanded = map[int]bool{}
						}
						a.sidebarExpanded[wsID] = !a.sidebarExpanded[wsID]
						a.focusSidebar()
					})
				}
				if countX >= 0 {
					a.registerClick(core.Rect{X: countX, Y: y, W: countPillW, H: 1}, func() {
						if a.sidebarExpanded == nil {
							a.sidebarExpanded = map[int]bool{}
						}
						a.sidebarExpanded[wsID] = !a.sidebarExpanded[wsID]
						a.focusSidebar()
					})
				}
				if closeX >= 0 {
					a.registerClick(core.Rect{X: closeX, Y: y, W: 2, H: 1}, func() {
						a.closeWorkspace(wsID)
					})
				}
				a.registerRightClick(rowR, func() {
					a.openWorkspaceContextMenu(rowR, wsID)
				})
			}

			branchY := y + 1
			if st.Branch != "" && st.Branch != st.Title && branchY >= listY && branchY < listMaxY {
				sub := "⎇ " + strings.TrimPrefix(st.Branch, "dodo/")
				if a.ascii {
					sub = "git:" + strings.TrimPrefix(st.Branch, "dodo/")
				}
				a.put(r.X+4, branchY, max(0, contentW-5), a.fit(sub, max(0, contentW-5)), a.styles.Surface.Foreground(a.palette.Disabled))
				branchRowRect := core.Rect{X: r.X, Y: branchY, W: contentW, H: 1}
				wasActive := st.Active
				a.registerClick(branchRowRect, func() {
					a.sidebarIdx = entryIdx
					a.sidebarFollowCursor = true
					if wasActive {
						a.openBranchDropdown(branchRowRect)
						return
					}
					a.switchWorkspaceByID(wsID)
					a.focusSidebar()
				})
				a.registerRightClick(branchRowRect, func() {
					a.openWorkspaceContextMenu(branchRowRect, wsID)
				})
			}
			continue
		}

		if y < listY || y >= listMaxY {
			continue
		}
		rowR := core.Rect{X: r.X, Y: y, W: contentW, H: 1}

		if e.isPane {
			isCurrentPane := e.ws.Active && e.tab.Active && e.pane.Active && !e.pane.Hidden
			rowSt := a.styles.Surface.Foreground(a.palette.Muted)
			treeSt := a.styles.Surface.Foreground(a.palette.Disabled)
			if e.pane.Hidden {
				rowSt = a.styles.Surface.Foreground(a.palette.Disabled)
			} else if isCurrentPane {
				rowSt = a.styles.Raised.Foreground(a.palette.FG).Bold(true)
				treeSt = a.styles.Raised.Foreground(a.palette.Accent)
				a.fill(rowR, rowSt)
				mark := "┃"
				if a.ascii {
					mark = ">"
				}
				a.put(r.X, y, 1, mark, a.styles.Raised.Foreground(a.palette.Accent).Bold(true))
			} else if e.pane.AgentName != "" {
				rowSt = a.styles.Surface.Foreground(a.palette.FG)
			}
			if focused && idx == a.sidebarIdx {
				rowSt = a.styles.Selection.Bold(true)
				treeSt = a.styles.Selection.Foreground(a.palette.Accent)
				a.fill(rowR, rowSt)
			}

			var branchGlyph string
			if e.parentHasTabs {
				lead := "│ "
				if e.isLastTab {
					lead = "  "
				}
				conn := "├─ "
				if e.isLastPane {
					conn = "└─ "
				}
				if a.ascii {
					if e.isLastTab {
						lead = "  "
					} else {
						lead = "| "
					}
					conn = "|- "
					if e.isLastPane {
						conn = `\- `
					}
				}
				branchGlyph = lead + conn
			} else {
				branchGlyph = "├─ "
				if e.isLastPane {
					branchGlyph = "└─ "
				}
				if a.ascii {
					branchGlyph = "|- "
					if e.isLastPane {
						branchGlyph = `\- `
					}
				}
			}

			prefixX := r.X + 2
			pw := a.put(prefixX, y, max(0, contentW-3), branchGlyph, treeSt)

			rightW := 0
			pBadge, pBadgeSt := a.paneStatusBadge(e.pane.State, rowSt)
			if pBadge != "" && contentW > displayWidth(pBadge)+pw+5 {
				bw := displayWidth(pBadge)
				a.put(r.X+contentW-bw-1, y, bw, pBadge, pBadgeSt)
				rightW = bw + 1
			}
			wsID, tabID, paneID, hidden := e.wsID, e.tabID, e.paneID, e.pane.Hidden
			entryIdx := idx
			closeW := 0
			closeX := -1
			if focused && idx == a.sidebarIdx && contentW >= 16 && a.mgr.CanClosePane(paneID) {
				closeGlyph := "×"
				if a.ascii {
					closeGlyph = "x"
				}
				candX := r.X + contentW - 2 - rightW
				if candX > prefixX+pw+3 {
					closeX = candX
					a.put(closeX, y, 1, closeGlyph, rowSt.Foreground(a.palette.Muted))
					closeW = 2
				}
			}

			paneLabel := e.pane.Title
			if !e.pane.CustomTitle && e.pane.AgentName != "" {
				paneLabel = e.pane.AgentName
				if e.pane.Tool != "" && e.pane.State == "running" {
					paneLabel += a.dotSep() + e.pane.Tool
				}
			}
			if e.pane.Hidden {
				paneLabel += " (hidden)"
			}
			labelX := prefixX + pw
			avail := max(1, r.X+contentW-1-rightW-closeW-labelX)
			a.put(labelX, y, avail, a.fit(paneLabel, avail), rowSt)

			// Full-row click first; close button registered last so it wins.
			a.registerClick(rowR, func() {
				a.sidebarIdx = entryIdx
				a.sidebarFollowCursor = true
				a.switchWorkspaceTab(wsID, tabID)
				if hidden {
					a.restorePane(paneID)
				} else {
					a.focusPane(paneID)
				}
				a.SyncFocusWithActivePane()
			})
			if closeX >= 0 {
				a.registerClick(core.Rect{X: closeX, Y: y, W: 2, H: 1}, func() {
					a.closePane(paneID)
				})
			}
			a.registerRightClick(rowR, func() {
				a.openPaneContextMenu(rowR, wsID, tabID, paneID, hidden)
			})
			continue
		}

		// Child tab row under its workspace.
		isCurrentTab := e.ws.Active && e.tab.Active
		rowSt := a.styles.Surface.Foreground(a.palette.Muted)
		treeSt := a.styles.Surface.Foreground(a.palette.Disabled)
		if isCurrentTab {
			rowSt = a.styles.Raised.Foreground(a.palette.FG).Bold(true)
			treeSt = a.styles.Raised.Foreground(a.palette.Accent)
			a.fill(rowR, rowSt)
			if !(len(e.tab.Panes) > 1 && a.sidebarTabExpanded[sidebarTabKey{wsID: e.wsID, tabID: e.tabID}]) {
				mark := "┃"
				if a.ascii {
					mark = ">"
				}
				a.put(r.X, y, 1, mark, a.styles.Raised.Foreground(a.palette.Accent).Bold(true))
			}
		} else if e.tab.Active {
			rowSt = a.styles.Surface.Foreground(a.palette.FG)
		}
		if focused && idx == a.sidebarIdx {
			rowSt = a.styles.Selection.Bold(true)
			treeSt = a.styles.Selection.Foreground(a.palette.Accent)
			a.fill(rowR, rowSt)
		}

		branchGlyph := "├─ "
		if e.isLastTab {
			branchGlyph = "└─ "
		}
		if a.ascii {
			branchGlyph = "|- "
			if e.isLastTab {
				branchGlyph = `\- `
			}
		}
		prefixX := r.X + 2
		pw := a.put(prefixX, y, max(0, contentW-3), branchGlyph, treeSt)

		wsID, tabID := e.wsID, e.tabID
		entryIdx := idx
		k := sidebarTabKey{wsID: wsID, tabID: tabID}
		caretW := 0
		caretX := -1
		if len(e.tab.Panes) > 1 {
			expMark := a.caretRight()
			if a.sidebarTabExpanded[k] {
				expMark = a.caretDown()
			}
			cx := prefixX + pw
			if cx+1 < r.X+contentW {
				caretX = cx
				a.put(cx, y, 1, expMark, rowSt.Foreground(a.palette.Muted))
				caretW = 2
			}
		}

		rightW := 0
		tabBadge, tabBadgeSt := a.tabBadge(e.tab, rowSt)
		if tabBadge != "" && contentW > displayWidth(tabBadge)+pw+caretW+5 {
			bw := displayWidth(tabBadge)
			a.put(r.X+contentW-bw-1, y, bw, tabBadge, tabBadgeSt)
			rightW = bw + 1
		}
		closeW := 0
		closeX := -1
		if focused && idx == a.sidebarIdx && contentW >= 14 {
			closeGlyph := "×"
			if a.ascii {
				closeGlyph = "x"
			}
			candX := r.X + contentW - 2 - rightW
			if candX > prefixX+pw+caretW+3 {
				closeX = candX
				a.put(closeX, y, 1, closeGlyph, rowSt.Foreground(a.palette.Muted))
				closeW = 2
			}
		}

		panePillX := -1
		panePillW := 0
		if len(e.tab.Panes) > 1 && !a.sidebarTabExpanded[k] {
			panePill := fmt.Sprintf("%dp", len(e.tab.Panes))
			panePillW = displayWidth(panePill)
			if r.X+contentW-1-rightW-closeW-panePillW > prefixX+pw+caretW+4 {
				panePillX = r.X + contentW - 1 - rightW - closeW - panePillW
				a.put(panePillX, y, panePillW, panePill, rowSt.Foreground(a.palette.Muted))
				rightW += panePillW + 1
			}
		}

		labelX := prefixX + pw + caretW
		avail := max(1, r.X+contentW-1-rightW-closeW-labelX)
		a.put(labelX, y, avail, a.fit(e.tab.Label(), avail), rowSt)

		// Full-row click first so tree connector has no dead zone;
		// caret, pill, and close button registered after so they win.
		a.registerClick(rowR, func() {
			a.sidebarIdx = entryIdx
			a.sidebarFollowCursor = true
			a.switchWorkspaceTab(wsID, tabID)
			a.focusSidebar()
		})
		if isCurrentTab {
			dblX := r.X
			if caretW > 0 {
				dblX = labelX
			}
			dblW := max(1, r.X+contentW-closeW-rightW-dblX)
			a.registerDoubleClick(core.Rect{X: dblX, Y: y, W: dblW, H: 1}, func() {
				a.sidebarIdx = entryIdx
				a.openRenameTabModalFor(wsID, tabID)
			})
		}
		if caretX >= 0 {
			a.registerClick(core.Rect{X: caretX, Y: y, W: 2, H: 1}, func() {
				if a.sidebarTabExpanded == nil {
					a.sidebarTabExpanded = map[sidebarTabKey]bool{}
				}
				a.sidebarTabExpanded[k] = !a.sidebarTabExpanded[k]
				a.focusSidebar()
			})
		}
		if panePillX >= 0 {
			a.registerClick(core.Rect{X: panePillX, Y: y, W: panePillW, H: 1}, func() {
				if a.sidebarTabExpanded == nil {
					a.sidebarTabExpanded = map[sidebarTabKey]bool{}
				}
				a.sidebarTabExpanded[k] = !a.sidebarTabExpanded[k]
				a.focusSidebar()
			})
		}
		if closeX >= 0 {
			a.registerClick(core.Rect{X: closeX, Y: y, W: 2, H: 1}, func() {
				a.closeWorkspaceTab(wsID, tabID)
			})
		}
		a.registerRightClick(rowR, func() {
			a.openTabContextMenu(rowR, wsID, tabID)
		})
	}

	a.drawSidebarFooterDock(core.Rect{X: r.X, Y: r.Y + r.H - 1, W: r.W, H: 1}, entries)
}

func (a *App) drawSidebarFooterDock(r core.Rect, entries []sidebarEntry) {
	a.fill(r, a.styles.Raised)
	if r.W < 6 || r.H <= 0 {
		return
	}
	type dockAction struct {
		label string
		style tcell.Style
		fn    func()
	}
	accentSt := a.styles.Raised.Foreground(a.palette.Accent).Bold(true)
	mutedSt := a.styles.Raised.Foreground(a.palette.Muted)

	var actions []dockAction
	switch a.sidebarMode {
	case sidebarAgents:
		findLbl := "Find"
		if r.W >= 24 {
			findLbl = "Find agent"
		}
		actions = append(actions, dockAction{findLbl, accentSt, func() { a.openAgentSwitcher("") }})
		if r.W >= 20 {
			actions = append(actions, dockAction{"+ New", mutedSt, a.openNewTabPickerModal})
		}
		if r.W >= 25 {
			unread := a.frameGlobalStats().UnreadInbox
			lbl := "Inbox"
			st := mutedSt
			if unread > 0 {
				mark := "✉"
				if a.ascii {
					mark = "M"
				}
				lbl = fmt.Sprintf("%s%d", mark, unread)
				st = a.styles.Raised.Foreground(a.palette.Info).Bold(true)
			}
			actions = append(actions, dockAction{lbl, st, a.openInboxPane})
		}
	case sidebarGroups:
		actions = append(actions, dockAction{"+ Group", accentSt, func() { a.openGroupCreateModal(0) }})
		if r.W >= 20 {
			actions = append(actions, dockAction{"Switch", mutedSt, func() { a.openGroupSwitcherModal(0) }})
		}
		if r.W >= 27 {
			gid := a.mgr.GroupPaneID(a.currentView().ActivePaneID)
			if gid == "" && a.sidebarIdx >= 0 && a.sidebarIdx < len(entries) {
				gid = entries[a.sidebarIdx].groupID
			}
			if gid != "" {
				actions = append(actions, dockAction{"Policy", mutedSt, func() { a.openGroupPolicyModal(gid) }})
			}
		}
	default:
		actions = append(actions, dockAction{"+ Space", accentSt, a.openNewWorkspaceModal})
		if r.W >= 18 {
			actions = append(actions, dockAction{"+ Tab", mutedSt, a.openNewTabPickerModal})
		}
		if r.W >= 28 {
			actions = append(actions, dockAction{"Settings", mutedSt, a.openConfigPane})
		} else if r.W >= 22 {
			lbl := "⚙"
			if a.ascii {
				lbl = "Cfg"
			}
			actions = append(actions, dockAction{lbl, mutedSt, a.openConfigPane})
		}
	}

	gap := 2
	totalW := func(g int) int {
		sum := 0
		for i, act := range actions {
			if i > 0 {
				sum += g
			}
			sum += displayWidth(act.label)
		}
		return sum
	}
	if totalW(gap) > r.W-2 {
		gap = 1
	}
	if totalW(gap) > r.W && len(actions) > 1 {
		actions = actions[:1]
	}
	tw := totalW(gap)
	x := r.X + max(0, (r.W-tw)/2)
	end := r.X + r.W
	for i, act := range actions {
		if i > 0 {
			x += gap
		}
		w := displayWidth(act.label)
		if x+w > end {
			break
		}
		a.put(x, r.Y, w, act.label, act.style)
		a.registerClick(core.Rect{X: x, Y: r.Y, W: w, H: 1}, act.fn)
		x += w
	}
}

func (a *App) tabBadge(tab core.WorkspaceTabStatus, rowSt tcell.Style) (string, tcell.Style) {
	pick := func(uni, ascii string) string {
		if a.ascii {
			return ascii
		}
		return uni
	}
	switch {
	case tab.PermCount > 0:
		return fmt.Sprintf("%s%d", pick("⚠", "!"), tab.PermCount), rowSt.Foreground(a.palette.Warning).Bold(true)
	case tab.HasError:
		return pick("✕", "x"), rowSt.Foreground(a.palette.Danger)
	case tab.RunningCount > 0:
		return fmt.Sprintf("%s%d", pick("●", "*"), tab.RunningCount), rowSt.Foreground(a.palette.Info).Bold(true)
	case a.tabHasUnreadDone(tab):
		return pick("✓", "ok"), rowSt.Foreground(a.palette.Success).Bold(true)
	default:
		return "", rowSt
	}
}

// workspaceBadge picks the single most important live status glyph for a workspace row.
func (a *App) workspaceBadge(st core.WorkspaceStatus, rowSt tcell.Style) (string, tcell.Style) {
	pick := func(uni, ascii string) string {
		if a.ascii {
			return ascii
		}
		return uni
	}
	switch {
	case st.PermCount > 0:
		return fmt.Sprintf("%s%d", pick("⚠", "!"), st.PermCount), rowSt.Foreground(a.palette.Warning).Bold(true)
	case st.HasError:
		return pick("✕", "x"), rowSt.Foreground(a.palette.Danger)
	case st.RunningCount > 0:
		return fmt.Sprintf("%s%d", pick("●", "*"), st.RunningCount), rowSt.Foreground(a.palette.Info).Bold(true)
	case a.workspaceHasUnreadDone(st):
		return pick("✓", "ok"), rowSt.Foreground(a.palette.Success).Bold(true)
	case st.ReviewFiles > 0:
		return fmt.Sprintf("%s%d", pick("Δ", "D"), st.ReviewFiles), rowSt.Foreground(a.palette.Info)
	default:
		return "", rowSt
	}
}

// drawBottomBar renders Menu and active focus on the left, transient prefix/toast
// notifications in the middle when active, and branch + tab pickers on the right.
func (a *App) drawBottomBar() {
	r := a.bottomBarRect
	a.fill(r, a.styles.Chrome)
	if r.W < 16 {
		return
	}

	vs := a.currentView()
	ws := vs.WS
	stats := a.frameGlobalStats()
	// Both Diff controls open the current client's workspace.
	pendingReviews := 0
	for _, status := range a.frameWorkspaceStatuses() {
		if status.WorkspaceID == vs.WSID {
			pendingReviews = status.ReviewFiles
			break
		}
	}
	muted := a.styles.Chrome.Foreground(a.palette.Muted)

	// Left block: unified Menu button and active focus pill.
	menuLabel := " Menu ▴ "
	if a.ascii {
		menuLabel = " Menu ^ "
	}
	if r.W < 42 {
		menuLabel = " ☰ "
		if a.ascii {
			menuLabel = " = "
		}
	}
	x := r.X
	mw := a.drawPill(x, r.Y, menuLabel, muted)
	menuRect := core.Rect{X: x, Y: r.Y, W: mw, H: 1}
	a.registerClick(menuRect, func() {
		a.openTopActionsDropdown(menuRect, ws, pendingReviews, stats.UnreadInbox)
	})
	x += mw

	if a.paneReturn.from > 0 || a.paneReturn.groupID != "" {
		label := fmt.Sprintf(" Back to p%d ", a.paneReturn.from)
		if r.W < 42 {
			label = " Back "
		}
		if a.paneReturn.groupID != "" {
			label = " Hide & return to group "
			if r.W < 60 {
				label = " Hide "
			}
		}
		bw := a.drawPill(x, r.Y, label, a.styles.Chrome.Foreground(a.palette.Info).Bold(true))
		a.registerClick(core.Rect{X: x, Y: r.Y, W: bw, H: 1}, a.returnFromNotification)
		x += bw + 1
	}
	if (a.paneReturn.from == 0 && a.paneReturn.groupID == "") || r.W >= 42 {
		fw := a.drawPill(x, r.Y, " "+a.focusLabel()+" ", a.styles.Chrome.Foreground(a.palette.Accent).Bold(true))
		x += fw + 1
	}
	if vs.SyncInput {
		sw := a.drawPill(x, r.Y, " SYNC ", a.styles.WarningPill)
		x += sw + 1
	}

	if a.activeTermLocked() {
		lockLabel := " LOCKED · Ctrl+Space g "
		if a.ascii {
			lockLabel = " LOCKED (Ctrl+Space g) "
		}
		lw := a.drawPill(x, r.Y, lockLabel, a.styles.WarningPill)
		a.registerClick(core.Rect{X: x, Y: r.Y, W: lw, H: 1}, a.unlockAllTerminalLocks)
		x += lw + 1
	}

	// Right block: branch switcher (tabs live cleanly in the Top Bar without triple-duplication).
	rx := r.X + r.W
	minMiddle := 1
	activePfx := a.activePrefix()
	if activePfx != "" || a.toast != "" {
		minMiddle = 20
	}
	if ws != nil {
		if branch := a.mgr.WorkspaceBranch(ws); branch != "" {
			brMark := "⎇ "
			caret := " ▴"
			if a.ascii {
				brMark = "git:"
				caret = " ^"
			}
			syncSuffix := ""
			if ws.Review != nil {
				if gst := ws.Review.GitStatus(); gst.Ahead > 0 || gst.Behind > 0 {
					if a.ascii {
						if gst.Ahead > 0 {
							syncSuffix += fmt.Sprintf(" +%d", gst.Ahead)
						}
						if gst.Behind > 0 {
							syncSuffix += fmt.Sprintf(" -%d", gst.Behind)
						}
					} else {
						if gst.Ahead > 0 {
							syncSuffix += fmt.Sprintf(" ↑%d", gst.Ahead)
						}
						if gst.Behind > 0 {
							syncSuffix += fmt.Sprintf(" ↓%d", gst.Behind)
						}
					}
				}
			}
			maxBrW := min(34, rx-x-minMiddle-2)
			brFixedW := displayWidth(brMark) + displayWidth(syncSuffix) + displayWidth(caret)
			if maxBrW >= brFixedW+2 {
				brLabel := " " + brMark + a.fit(branch, maxBrW-brFixedW) + syncSuffix + caret + " "
				bw := displayWidth(brLabel)
				if rx-bw >= x+minMiddle {
					rx -= bw
					a.drawPill(rx, r.Y, brLabel, a.styles.Chrome.Foreground(a.palette.Info).Bold(true))
					branchRect := core.Rect{X: rx, Y: r.Y, W: bw, H: 1}
					a.registerClick(branchRect, func() { a.openBranchDropdown(branchRect) })
				}
			}
		}
	}

	avail := max(0, rx-x-1)
	if activePfx != "" {
		var msg string
		if a.activeTermLocked() {
			msg = fmt.Sprintf("Locked Prefix (%s): g Unlock · Ctrl+Space Send ^@ · Esc Cancel", activePfx)
		} else if activePfx == "ctrl+space" {
			msg = "Prefix: g Lock · Ctrl+Space Send ^@ · m Projects · a Agent · t Term · d Diff · f Files · z Zoom · , . Tab · + New Tab · & Close Tab · c New Workspace · x Close · hjkl Nav · 1-9 Workspace"
		} else {
			msg = fmt.Sprintf("Prefix (%s): Esc Cancel", activePfx)
		}
		a.put(x, r.Y, avail, a.fit(a.cleanASCII(msg), avail), a.styles.Chrome.Foreground(a.palette.Warning).Bold(true))
		return
	}
	if a.toast != "" && avail > 0 {
		toastSt := a.styles.Chrome.Foreground(a.palette.Info).Bold(true)
		icon := ""
		switch a.toastLevel {
		case ToastError:
			toastSt = a.styles.Chrome.Foreground(a.palette.Danger).Bold(true)
			icon = a.crossGlyph() + " "
		case ToastWarn:
			toastSt = a.styles.Chrome.Foreground(a.palette.Warning).Bold(true)
			icon = a.warnGlyph() + " "
		case ToastSuccess:
			toastSt = a.styles.Chrome.Foreground(a.palette.Success).Bold(true)
			icon = a.checkGlyph() + " "
		}
		txt := a.cleanASCII(a.toast)
		if icon != "" && !strings.HasPrefix(txt, icon) && !strings.HasPrefix(txt, "!") && !strings.HasPrefix(txt, "x ") && !strings.HasPrefix(txt, "ok ") && !strings.HasPrefix(txt, "⚠") && !strings.HasPrefix(txt, "✕") && !strings.HasPrefix(txt, "✓") {
			txt = icon + txt
		}
		drawn := a.fit(txt, avail)
		dw := a.put(x, r.Y, avail, drawn, toastSt)
		if dw > 0 {
			a.registerClick(core.Rect{X: x, Y: r.Y, W: dw, H: 1}, a.openToastHistoryModal)
		}
		return
	}
	if a.configWatchErr != "" && avail > 0 {
		msg := a.warnGlyph() + " Config error: " + a.cleanASCII(a.configWatchErr)
		w := a.put(x, r.Y, avail, a.fit(msg, avail), a.styles.Chrome.Foreground(a.palette.Danger).Bold(true))
		if w > 0 {
			a.registerClick(core.Rect{X: x, Y: r.Y, W: w, H: 1}, func() { a.openConfigPane() })
		}
	}

	if a.configWatchErr != "" {
		return
	}
	summary := func(label string, st tcell.Style, fn func()) {
		width := displayWidth(label)
		if width > avail {
			return
		}
		a.put(x, r.Y, width, label, st)
		if fn != nil {
			a.registerClick(core.Rect{X: x, Y: r.Y, W: width, H: 1}, fn)
		}
		x += width + 2
		avail -= width + 2
	}
	if pendingReviews > 0 {
		mark := "Δ"
		if a.ascii {
			mark = "D"
		}
		label := fmt.Sprintf("%s%d change", mark, pendingReviews)
		if pendingReviews > 1 {
			label += "s"
		}
		summary(label, a.styles.Chrome.Foreground(a.palette.Info), func() { a.focusKind(core.PaneDiff); a.SyncFocusWithActivePane() })
	}
	if stats.PendingPermissions > 0 {
		summary(fmt.Sprintf("%d blocked", stats.PendingPermissions), a.styles.Chrome.Foreground(a.palette.Warning), a.jumpToPermission)
	}
	if n := len(a.attention.unreadDone); n > 0 {
		summary(fmt.Sprintf("%d done", n), a.styles.Chrome.Foreground(a.palette.Success), func() { a.openAgentSwitcher("done") })
	}
	if stats.RunningAgents > 0 {
		summary(fmt.Sprintf("%d active", stats.RunningAgents), a.styles.Chrome.Foreground(a.palette.Info), func() { a.openAgentSwitcher("running") })
	}
}
