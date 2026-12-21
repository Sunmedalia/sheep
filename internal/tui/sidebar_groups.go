package tui

import (
	"fmt"
	"time"

	"dodo/internal/core"
	"dodo/internal/group"
)

type sidebarMode int

const (
	sidebarSpaces sidebarMode = iota
	sidebarAgents
	sidebarGroups
	sidebarModeCount
)

var sidebarNames = [sidebarModeCount]string{"Spaces", "Agents", "Groups"}

func (a *App) setSidebarMode(mode sidebarMode) {
	if a.sidebarMode == mode {
		return
	}
	a.sidebarMode = mode
	a.sidebarAnchor = sidebarSelection{}
	a.sidebarIdx = 0
	a.sidebarScroll = 0
	a.sidebarFollowCursor = true
	a.groupList = sidebarGroupList{}
	a.selectCurrentSidebarEntry()
}

func (a *App) sidebarAgentsAttention() (string, badgeTone) {
	pick := func(uni, ascii string) string {
		if a.ascii {
			return ascii
		}
		return uni
	}
	stats := a.frameGlobalStats()
	if stats.PendingPermissions > 0 {
		return pick("⚠", "!"), toneWarning
	}
	for _, st := range a.frameWorkspaceStatuses() {
		if st.HasError {
			return pick("✕", "x"), toneDanger
		}
	}
	if stats.RunningAgents > 0 {
		return pick("●", "*"), toneInfo
	}
	if len(a.attention.unreadDone) > 0 {
		return pick("✓", "+"), toneSuccess
	}
	return "", toneDefault
}

func (a *App) refreshLoadedGroupList() {
	if a.mgr == nil {
		return
	}
	if time.Since(a.groupList.updated) <= time.Second && a.groupList.includeArchived == a.showArchivedGroups {
		return
	}
	groups, loaded, err := a.mgr.ListLoadedGroups(a.showArchivedGroups)
	if !loaded {
		return
	}
	a.groupList.groups = groups
	a.groupList.err = err
	a.groupList.includeArchived = a.showArchivedGroups
	a.groupList.updated = time.Now()
}

func (a *App) sidebarGroupsAttention() (string, badgeTone) {
	a.refreshLoadedGroupList()
	pick := func(uni, ascii string) string {
		if a.ascii {
			return ascii
		}
		return uni
	}
	for _, g := range a.groupList.groups {
		if !g.Archived && g.LoopGuard.Paused {
			return pick("⚠", "!"), toneWarning
		}
	}
	return "", toneDefault
}

func (a *App) sidebarAgentCount() int {
	n := 0
	for _, st := range a.frameWorkspaceStatuses() {
		for _, tab := range st.Tabs {
			for _, p := range tab.Panes {
				if isAgentPane(p) {
					n++
				}
			}
		}
	}
	return n
}

func (a *App) openSidebarModeDropdown(anchor core.Rect) {
	a.refreshLoadedGroupList()
	anchorCopy := anchor
	wsCount := len(a.frameWorkspaceStatuses())
	agentCount := a.sidebarAgentCount()
	agentGlyph, agentTone := a.sidebarAgentsAttention()
	groupGlyph, groupTone := a.sidebarGroupsAttention()

	items := make([]ModalItem, 0, sidebarModeCount)
	for mode, label := range sidebarNames {
		m := sidebarMode(mode)
		badge := ""
		tone := toneDefault
		switch m {
		case sidebarSpaces:
			badge = fmt.Sprintf("%d", wsCount)
			tone = toneMuted
		case sidebarAgents:
			badge = fmt.Sprintf("%d", agentCount)
			if agentGlyph != "" {
				badge = fmt.Sprintf("%s %d", agentGlyph, agentCount)
				tone = agentTone
			} else {
				tone = toneMuted
			}
		case sidebarGroups:
			if n := len(a.groupList.groups); n > 0 {
				badge = fmt.Sprintf("%d", n)
			}
			if groupGlyph != "" {
				if badge != "" {
					badge = groupGlyph + " " + badge
				} else {
					badge = groupGlyph
				}
				tone = groupTone
			} else if badge != "" {
				tone = toneMuted
			}
		}
		items = append(items, ModalItem{
			Label:     label,
			Badge:     badge,
			BadgeTone: tone,
			Active:    m == a.sidebarMode,
			Action: func() {
				a.setSidebarMode(m)
				a.focusSidebar()
			},
		})
	}
	menu := &Modal{
		Title:       "Sidebar",
		Dropdown:    true,
		Anchor:      &anchorCopy,
		Items:       items,
		Selected:    int(a.sidebarMode),
		mouseSelect: true,
	}
	a.openModal(menu)
	menu.Selected = int(a.sidebarMode)
}

func (a *App) drawSidebarTabs(r core.Rect) {
	r.H = 1
	barSt := a.styles.Surface
	a.fill(r, barSt)

	// Right-aligned context quick action button.
	quickW := 2
	if r.W >= 26 {
		quickW = 3
	}
	qx := r.X + r.W - quickW
	quickGlyph := "+"
	quickSt := barSt.Foreground(a.palette.Accent).Bold(true)
	var quickFn func()
	switch a.sidebarMode {
	case sidebarSpaces:
		if a.anySidebarNodeExpanded() {
			quickGlyph = "⊟"
			if a.ascii {
				quickGlyph = "-"
			}
		} else {
			quickGlyph = "⊞"
			if a.ascii {
				quickGlyph = "+"
			}
		}
		quickSt = barSt.Foreground(a.palette.Muted)
		quickFn = func() {
			a.toggleSidebarExpandAll()
			a.focusSidebar()
		}
	case sidebarAgents:
		quickGlyph = "⌕"
		if a.ascii {
			quickGlyph = "/"
		}
		quickSt = barSt.Foreground(a.palette.Muted)
		quickFn = func() { a.openAgentSwitcher("") }
	case sidebarGroups:
		quickGlyph = "+"
		quickFn = func() { a.openGroupCreateModal(0) }
	}
	if quickW > 0 && qx > r.X {
		gw := displayWidth(quickGlyph)
		a.put(qx+(quickW-gw)/2, r.Y, gw, quickGlyph, quickSt)
		a.registerClick(core.Rect{X: qx, Y: r.Y, W: quickW, H: 1}, quickFn)
	}

	availW := max(0, qx-r.X)
	if availW <= 0 {
		return
	}

	agentGlyph, agentTone := a.sidebarAgentsAttention()
	groupGlyph, groupTone := a.sidebarGroupsAttention()

	// Narrow fallback: dropdown mode selector when inline tabs cannot fit.
	if availW < 20 {
		st := a.styles.Raised.Foreground(a.palette.Accent).Bold(true)
		dropR := core.Rect{X: r.X, Y: r.Y, W: availW, H: 1}
		a.fill(dropR, st)
		label := sidebarNames[a.sidebarMode]
		extra := ""
		extraTone := toneDefault
		switch a.sidebarMode {
		case sidebarAgents:
			extra, extraTone = agentGlyph, agentTone
		case sidebarGroups:
			extra, extraTone = groupGlyph, groupTone
		}
		caret := " " + a.caretDown()
		cx := r.X + 1
		end := r.X + availW
		caretW := displayWidth(caret)
		extraW := 0
		if extra != "" && end-cx-caretW >= displayWidth(extra)+3 {
			extraW = displayWidth(extra)
		} else {
			extra = ""
		}
		maxLblW := max(1, end-cx-caretW-extraW)
		cx += a.put(cx, r.Y, maxLblW, a.fit(label, maxLblW), st)
		if extra != "" {
			cx += a.put(cx, r.Y, extraW, extra, a.badgeToneStyle(st, extraTone))
		}
		if cx+caretW <= end {
			a.put(cx, r.Y, caretW, caret, st)
		}
		a.registerClick(dropR, func() { a.openSidebarModeDropdown(dropR) })
		a.registerRightClick(dropR, func() { a.openSidebarModeDropdown(dropR) })
		return
	}

	// Inline one-click mode tabs.
	labels := [sidebarModeCount]string{"Spaces", "Agents", "Groups"}
	pad := 0
	gap := 1
	if availW >= 27 {
		pad = 1
	} else if availW < 21 {
		labels = [sidebarModeCount]string{"Space", "Agent", "Group"}
	}
	tabGlyph := [sidebarModeCount]string{"", agentGlyph, groupGlyph}
	tabTone := [sidebarModeCount]badgeTone{toneDefault, agentTone, groupTone}

	// Check if inline attention glyphs fit without clipping any tab label.
	showGlyph := [sidebarModeCount]bool{}
	calcTotal := func() int {
		sum := 0
		for i := range sidebarModeCount {
			if i > 0 {
				sum += gap
			}
			w := displayWidth(labels[i]) + 2*pad
			if showGlyph[i] && tabGlyph[i] != "" {
				w += displayWidth(tabGlyph[i])
			}
			sum += w
		}
		return sum
	}
	if tabGlyph[sidebarAgents] != "" {
		showGlyph[sidebarAgents] = true
		if calcTotal() > availW {
			showGlyph[sidebarAgents] = false
		}
	}
	if tabGlyph[sidebarGroups] != "" {
		showGlyph[sidebarGroups] = true
		if calcTotal() > availW {
			showGlyph[sidebarGroups] = false
		}
	}

	x := r.X
	end := r.X + availW
	for mode := range sidebarModeCount {
		if mode > 0 {
			x += gap
		}
		m := sidebarMode(mode)
		lbl := labels[mode]
		glyph := ""
		if showGlyph[mode] {
			glyph = tabGlyph[mode]
		}
		tw := displayWidth(lbl) + 2*pad + displayWidth(glyph)
		if x >= end {
			break
		}
		if x+tw > end {
			tw = end - x
		}
		active := m == a.sidebarMode
		st := barSt.Foreground(a.palette.Muted)
		if active {
			st = a.styles.ActiveTab
		} else if tabGlyph[mode] != "" && !showGlyph[mode] {
			st = a.badgeToneStyle(barSt, tabTone[mode])
		}
		tabR := core.Rect{X: x, Y: r.Y, W: tw, H: 1}
		a.fill(tabR, st)
		cx := x + pad
		cx += a.put(cx, r.Y, max(0, x+tw-cx), lbl, st)
		if glyph != "" && cx < x+tw {
			gst := a.badgeToneStyle(st, tabTone[mode])
			if active {
				gst = gst.Bold(true)
			}
			a.put(cx, r.Y, max(0, x+tw-cx), glyph, gst)
		}
		a.registerClick(tabR, func() {
			a.setSidebarMode(m)
			a.focusSidebar()
		})
		a.registerRightClick(tabR, func() { a.openSidebarModeDropdown(tabR) })
		x += tw
	}
}

type sidebarGroupList struct {
	groups          []group.Group
	err             error
	updated         time.Time
	includeArchived bool
}

func (a *App) groupSidebarEntries() []sidebarEntry {
	// Groups can also be changed by a different client or the CLI.
	if time.Since(a.groupList.updated) > time.Second || a.groupList.includeArchived != a.showArchivedGroups {
		a.groupList.groups, a.groupList.err = a.mgr.ListGroupsWithOptions(a.showArchivedGroups)
		a.groupList.includeArchived = a.showArchivedGroups
		a.groupList.updated = time.Now()
	}
	current := a.mgr.GroupPaneID(a.currentView().ActivePaneID)
	entries := make([]sidebarEntry, 0, len(a.groupList.groups))
	for _, g := range a.groupList.groups {
		info := fmt.Sprintf("%d members", g.MemberCount)
		if g.MemberCount == 1 {
			info = "1 member"
		}
		if g.Archived {
			info += " · archived"
		} else if g.LoopGuard.Paused {
			info += " · paused"
		} else if g.Topic != "" {
			info += " · " + g.Topic
		}
		entries = append(entries, sidebarEntry{
			groupID:       g.ID,
			groupName:     "#" + g.Name,
			groupInfo:     info,
			groupActive:   current == g.ID,
			groupArchived: g.Archived,
		})
	}
	return entries
}

func (a *App) drawGroupRow(r core.Rect, clipTop, clipBottom int, e sidebarEntry, idx int, focused bool) {
	top := max(r.Y, clipTop)
	bot := min(r.Y+r.H, clipBottom)
	if top >= bot {
		return
	}
	st := a.styles.Surface.Foreground(a.palette.FG)
	if e.groupArchived {
		st = a.styles.Surface.Foreground(a.palette.Muted)
	}
	if e.groupActive {
		st = a.styles.Raised.Foreground(a.palette.Accent).Bold(true)
	}
	if focused && idx == a.sidebarIdx {
		st = a.styles.Selection.Bold(true)
	}
	visR := core.Rect{X: r.X, Y: top, W: r.W, H: bot - top}
	a.fill(visR, st)
	if r.Y >= clipTop && r.Y < clipBottom {
		if e.groupActive {
			a.put(r.X, r.Y, 1, a.caretRight(), st)
		}
		a.put(r.X+2, r.Y, max(0, r.W-3), a.fit(e.groupName, max(0, r.W-3)), st)
	}
	if r.H > 1 && r.Y+1 >= clipTop && r.Y+1 < clipBottom {
		a.put(r.X+2, r.Y+1, max(0, r.W-3), a.fit(a.cleanASCII(e.groupInfo), max(0, r.W-3)), st.Bold(false).Foreground(a.palette.Muted))
	}
	a.registerClick(visR, func() {
		a.sidebarIdx = idx
		a.sidebarFollowCursor = true
		a.openGroupPaneWithID(e.groupID)
	})
	a.registerRightClick(visR, func() { a.openGroupSidebarMenuAt(&visR, e.groupID, e.groupName, e.groupArchived) })
}
