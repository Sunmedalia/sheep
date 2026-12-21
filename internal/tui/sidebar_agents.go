package tui

import (
	"fmt"
	"slices"

	"dodo/internal/core"
)

func agentSidebarPriority(p core.PaneStatus, unreadDone bool) int {
	_, prio := agentStateLabel(agentDisplayState(p))
	if unreadDone && prio < 2 {
		prio = 2
	}
	return prio
}

func sortAgentSidebarEntries(entries []sidebarEntry, unreadDone map[int]bool) {
	slices.SortStableFunc(entries, func(a, b sidebarEntry) int {
		pa := agentSidebarPriority(a.pane, unreadDone[a.paneID])
		pb := agentSidebarPriority(b.pane, unreadDone[b.paneID])
		if pa != pb {
			return pb - pa
		}
		return 0
	})
}

func (a *App) drawAgentRow(r core.Rect, clipTop, clipBottom int, e sidebarEntry, idx int, focused bool) {
	top := max(r.Y, clipTop)
	bot := min(r.Y+r.H, clipBottom)
	if top >= bot {
		return
	}
	current := e.ws.Active && e.tab.Active && e.pane.Active
	st := a.styles.Surface.Foreground(a.palette.FG)
	if current {
		st = a.styles.Raised.Foreground(a.palette.FG).Bold(true)
	}
	if focused && idx == a.sidebarIdx {
		st = a.styles.Selection.Bold(true)
	}
	visR := core.Rect{X: r.X, Y: top, W: r.W, H: bot - top}
	a.fill(visR, st)
	displayState := agentDisplayState(e.pane)
	glyph, badge := a.paneStatusBadge(displayState, st)
	x, w := r.X+4, max(0, r.W-5)
	label := agentPaneLabel(e.pane)
	status, _ := agentStateLabel(displayState)
	if e.pane.State == "running" && e.pane.Tool != "" {
		status = e.pane.Tool
	}
	closeW := 0
	row0Visible := r.Y >= clipTop && r.Y < clipBottom
	row1Visible := r.H > 1 && r.Y+1 >= clipTop && r.Y+1 < clipBottom
	if row0Visible {
		if current {
			mark := a.glyphs().focusV
			if a.ascii {
				mark = ">"
			}
			a.put(r.X, r.Y, 1, mark, st.Foreground(a.palette.Accent))
		}
		a.put(r.X+1, r.Y, 2, glyph, badge)
		if focused && idx == a.sidebarIdx && r.W >= 16 && a.mgr.CanClosePane(e.paneID) {
			closeGlyph := "×"
			if a.ascii {
				closeGlyph = "x"
			}
			closeX := r.X + r.W - 2
			a.put(closeX, r.Y, 1, closeGlyph, st.Foreground(a.palette.Muted))
			a.registerClick(core.Rect{X: closeX, Y: r.Y, W: 2, H: 1}, func() {
				a.closePane(e.paneID)
			})
			closeW = 2
			w = max(0, w-closeW)
		}
	}
	detailW := max(0, r.W-5)
	sw := displayWidth(status)
	if sw+1+displayWidth(label) <= w {
		if row0Visible {
			a.put(x+w-sw, r.Y, sw, status, badge.Bold(false))
		}
		w -= sw + 1
	} else if row1Visible && sw+6 <= detailW && (e.pane.State == "permission" || e.pane.State == "error") {
		a.put(x+detailW-sw, r.Y+1, sw, status, badge.Bold(false))
		detailW -= sw + 1
	}
	if row0Visible {
		a.put(x, r.Y, w, a.fit(label, w), st)
	}
	if row1Visible {
		detail := e.ws.Title
		if len(e.ws.Tabs) > 1 {
			detail = fmt.Sprintf("%d · %s", e.tab.Index, detail)
		}
		if e.pane.Hidden {
			detail = "hidden · " + detail
		}
		a.put(x, r.Y+1, detailW, a.fit(a.cleanASCII(detail), detailW), st.Bold(false).Foreground(a.palette.Muted))
	}
	clickR := visR
	if closeW > 0 {
		// Register full visible row for click first, then row-0 close glyph takes precedence.
		a.registerClick(core.Rect{X: r.X, Y: r.Y, W: max(1, r.W-closeW), H: 1}, func() {
			a.sidebarIdx = idx
			a.sidebarFollowCursor = true
			a.focusAgentPane(e.paneID)
		})
		if row1Visible {
			a.registerClick(core.Rect{X: r.X, Y: r.Y + 1, W: r.W, H: 1}, func() {
				a.sidebarIdx = idx
				a.sidebarFollowCursor = true
				a.focusAgentPane(e.paneID)
			})
		}
	} else {
		a.registerClick(clickR, func() {
			a.sidebarIdx = idx
			a.sidebarFollowCursor = true
			a.focusAgentPane(e.paneID)
		})
	}
	a.registerRightClick(visR, func() { a.openPaneContextMenu(visR, e.wsID, e.tabID, e.paneID, e.pane.Hidden) })
}
