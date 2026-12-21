package tui

import (
	"dodo/internal/core"
	"github.com/gdamore/tcell/v3"
)

const paneButtonWidth = 3

type iconButton struct {
	glyph   string
	style   tcell.Style
	pressed bool
}

// The padding is part of the target, including in ASCII mode.
func (a *App) drawIconButton(x, y int, b iconButton, action func(core.Rect)) {
	rect := core.Rect{X: x, Y: y, W: paneButtonWidth, H: 1}
	if b.pressed || a.splitDropdownOpenAt(rect) {
		b.style = a.styles.AccentPill
	}
	a.put(x, y, paneButtonWidth, " "+b.glyph+" ", b.style)
	a.registerClick(rect, func() { action(rect) })
}

func (a *App) closeButton(active bool, base tcell.Style) iconButton {
	glyph := "×"
	if a.ascii {
		glyph = "x"
	}
	st := base.Foreground(a.palette.Muted)
	if active {
		st = base.Foreground(a.palette.Danger).Bold(true)
	}
	return iconButton{glyph: glyph, style: st}
}

type buttonGroup struct {
	width                                     int
	active, split, zoom, restore, close, hide bool
	hideGroupID                               string
}

func (a *App) groupSessionHideTarget(id int) string {
	if id <= 0 {
		return ""
	}
	if a.mgr != nil {
		if gid := a.mgr.GroupSessionOwnerID(id); gid != "" {
			return gid
		}
	}
	if a.paneReturn.groupID != "" && a.paneReturn.to == id {
		return a.paneReturn.groupID
	}
	return ""
}

func (a *App) hideOrReturnGroupSession(id int, groupID string) {
	if a.paneReturn.to == id && a.paneReturn.groupID == groupID {
		a.returnFromNotification()
		return
	}
	a.hideGroupSession(id, groupID)
}

// Keep the close target fixed and the two split actions together. A split
// picker retains its anchor even if a live status grows while it is open.
func (a *App) layoutPaneToolbar(r core.Rect, id int, badge string, active, closable bool) buttonGroup {
	var bar buttonGroup
	if r.H < 3 || r.W < 8 {
		return bar
	}
	bar.active = active && id > 0
	if closable {
		bar.close = true
		bar.width = paneButtonWidth
	}
	available := r.W - bar.width
	if hideGID := a.groupSessionHideTarget(id); hideGID != "" && available >= 14 {
		bar.hide = true
		bar.hideGroupID = hideGID
		bar.width += 6
		available -= 6
	}
	if !bar.active {
		return bar
	}
	// Each button already includes one cell of padding on both sides.
	if available < 13 {
		return bar
	}
	bar.zoom = true
	bar.restore = a.zen || a.curView.ZoomedPaneID == id
	bar.width += paneButtonWidth
	if available >= 13+3*paneButtonWidth {
		status := 0
		if badge != "" {
			status = displayWidth(a.cleanASCII(badge)) + 3
		}
		bar.split = available-status >= 13+3*paneButtonWidth || a.splitDropdownAnchoredIn(r)
		if bar.split {
			bar.width += 2 * paneButtonWidth
		}
	}
	return bar
}

func (a *App) drawPaneToolbar(r core.Rect, id int, bar buttonGroup) {
	if bar.width == 0 {
		return
	}
	x := r.X + r.W - 1 - bar.width
	st := a.styles.Raised.Foreground(a.palette.FG)
	if bar.hide {
		hideGID := bar.hideGroupID
		a.put(x, r.Y, 6, " Hide ", a.styles.AccentPill)
		a.registerClick(core.Rect{X: x, Y: r.Y, W: 6, H: 1}, func() {
			a.hideOrReturnGroupSession(id, hideGID)
		})
		x += 6
	}
	if bar.split {
		a.drawSplitButtons(x, r.Y, id, st)
		x += 2 * paneButtonWidth
	}
	if bar.zoom {
		glyph := "□"
		if a.ascii {
			glyph = "Z"
		}
		if bar.restore {
			glyph = "❐"
			if a.ascii {
				glyph = "R"
			}
		}
		a.drawIconButton(x, r.Y, iconButton{glyph: glyph, style: st, pressed: bar.restore}, func(core.Rect) {
			if a.focusPane(id) {
				a.SyncFocusWithActivePane()
				a.toggleZoom()
			}
		})
		x += paneButtonWidth
	}
	if bar.close {
		a.drawIconButton(x, r.Y, a.closeButton(bar.active, a.styles.Surface), func(core.Rect) { a.closePane(id) })
	}
}

func (a *App) drawSplitButtons(x, y, id int, st tcell.Style) {
	glyphs := [2]string{"◫", "⊟"}
	if a.ascii {
		glyphs = [2]string{"|", "="}
	}
	for i, axis := range []core.SplitAxis{core.SplitHorizontal, core.SplitVertical} {
		a.drawIconButton(x+i*paneButtonWidth, y, iconButton{glyph: glyphs[i], style: st}, func(anchor core.Rect) {
			if a.focusPane(id) {
				a.SyncFocusWithActivePane()
				a.openSplitDropdown(axis, anchor)
			}
		})
	}
}
