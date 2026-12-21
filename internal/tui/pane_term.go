package tui

import (
	"fmt"
	"image/color"
	"sort"
	"strings"
	"time"

	"dodo/internal/core"
	"dodo/internal/terminal"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	vt "github.com/charmbracelet/x/vt"
	"github.com/gdamore/tcell/v3"
)

type termCell struct {
	ch   string
	st   tcell.Style
	skip bool
}

func (a *App) drawTerminalPane(ws *core.Workspace, p *core.Pane, r core.Rect, focused bool) {
	if p == nil {
		return
	}
	tab := p.ActiveTerminal()
	det := p.DetectedAgentStatus()
	ext := p.ExternalAgentStatus()
	title := "› Terminal"
	if a.ascii {
		title = "$ Terminal"
	}
	if tab != nil {
		label, custom := tab.TitleSnapshot()
		if ct := a.mgr.PaneCustomTitle(p.ID); ct != "" {
			label = ct
			custom = true
		}
		if !custom {
			if ext != nil && ext.Agent != "" {
				label = terminal.AgentDisplayName(ext.Agent)
			} else if det != nil && det.AgentName != "" {
				label = det.AgentName
			}
		}
		title = "› " + label
		if a.ascii {
			title = "$ " + label
		}
		if len(p.Terms) > 1 {
			title += fmt.Sprintf(" (%d/%d)", p.ActiveTab+1, len(p.Terms))
		}
	}
	v := a.termView(p.ID)
	if focused && tab != nil {
		tab.UnreadAlert.Store(false)
	}
	badge := ""
	badgeSt := a.styles.Muted
	var tabExited bool
	var tabExitCode int
	var tabExitErr error
	if tab != nil {
		tabExited, tabExitCode, tabExitErr = tab.ExitStatus()
	}
	if v.isActive() {
		switch v.mode {
		case termModeHint:
			badge = "HINT"
			badgeSt = a.styles.WarningPill
		case termModeSearch:
			badge = "SEARCH"
			badgeSt = a.styles.AccentPill
		default:
			switch v.selMode {
			case termSelChar:
				badge = "VISUAL"
				badgeSt = a.styles.AccentPill
			case termSelLine:
				badge = "V-LINE"
				badgeSt = a.styles.AccentPill
			case termSelBlock:
				badge = "V-BLOCK"
				badgeSt = a.styles.AccentPill
			default:
				badge = "COPY"
				badgeSt = a.styles.WarningPill
			}
		}
	} else if tab != nil && tabExited {
		if tabExitErr != nil && tabExitCode == 0 {
			badge = fmt.Sprintf("error%sEsc close%sr restart", a.dotSep(), a.dotSep())
		} else {
			badge = fmt.Sprintf("exit(%d)%sEsc close%sr restart", tabExitCode, a.dotSep(), a.dotSep())
		}
		badgeSt = a.styles.Warning
	} else if tab != nil && tab.Scroll > 0 {
		badge = fmt.Sprintf("scroll +%d", tab.Scroll)
		badgeSt = a.styles.Info
	} else if tab != nil && tab.UnreadAlert.Load() {
		badge = "notify"
		badgeSt = a.styles.WarningPill
	}
	// A terminal mode replaces the pane's lifecycle label, so the tab's
	// aggregate badge still carries independent agent information.
	terminalStatus := badge != ""
	if !terminalStatus {
		if ext != nil {
			switch ext.State {
			case "permission":
				badge, badgeSt = a.statusChip("permission", "Approval")
			case "running":
				label := ext.Tool
				if label == "" {
					label = "Running"
				}
				badge, badgeSt = a.statusChip("running", label)
			case "error":
				badge, badgeSt = a.statusChip("error", "Error")
			case "completed":
				badge, badgeSt = a.statusChip("done", "Done")
			case "idle":
				badge, badgeSt = a.statusChip("idle", "Idle")
			}
		} else if det.CodexDone() {
			badge, badgeSt = a.statusChip("done", "Done")
		} else if det.CodexRunning() {
			badge, badgeSt = a.statusChip("running", "Running")
		}
	}

	var inner core.Rect
	if a.curView.Floating != nil && a.curView.Floating.Pane == p && ws != nil {
		inner = a.drawFloatingPaneFrame(r, title, badge, badgeSt, focused, ws.ID)
	} else {
		inner = a.drawWorkbenchPaneFrameWithAttention(r, title, badge, badgeSt, focused, true, p.ID, a.paneAttentionFor(p.ID))
		if a.singlePaneTab() {
			a.tabPaneStatus.keepAgentBadge = terminalStatus
		}
	}
	if inner.W < 2 || inner.H < 2 {
		if a.paneContentRects != nil {
			delete(a.paneContentRects, p.ID)
		}
		if !a.viewOverride {
			p.BodyRect = core.Rect{}
		}
		// Still drain bounded PTY output when collapsed too small to render,
		// so the 512 KiB backpressure buffer never stalls the child process.
		if tab != nil {
			tab.VTMu.Lock()
			var drained int
			var more bool
			if tab.Session != nil && tab.Session.HasPendingOutput() {
				drained, more = tab.DrainOutputLocked(core.TermDrainBudgetBytes)
			}
			tab.VTMu.Unlock()
			if more {
				a.moreTermOutput = true
			}
			if drained > 0 && ws != nil {
				a.mgr.PublishPaneOutput(ws.ID, a.curView.TabID, p.ID)
			}
		}
		return
	}

	y := inner.Y
	h := inner.H

	// Show compact tab bar when multiple terminal tabs exist (or click [+] to add one)
	if len(p.Terms) > 1 && h >= 4 {
		tabBarR := core.Rect{X: inner.X, Y: y, W: inner.W, H: 1}
		a.fill(tabBarR, a.styles.Surface)
		tx := inner.X + 1
		for i, t := range p.Terms {
			tTitle, _ := t.TitleSnapshot()
			lbl := fmt.Sprintf(" %d:%s ", i+1, tTitle)
			w := displayWidth(lbl)
			if tx+w >= inner.X+inner.W-4 {
				break
			}
			st := a.styles.Surface.Foreground(a.palette.Muted)
			if i == p.ActiveTab {
				st = a.styles.Raised.Foreground(a.palette.Accent).Bold(true)
			}
			a.drawPill(tx, y, lbl, st)
			paneID := p.ID
			idx := i
			a.registerClick(core.Rect{X: tx, Y: y, W: w, H: 1}, func() {
				a.mgr.SetActiveTerminalTab(paneID, idx)
				a.syncTerminalFocus()
			})
			tx += w + 1
		}
		a.drawPill(inner.X+inner.W-4, y, " + ", a.styles.Surface.Foreground(a.palette.Accent))
		a.registerClick(core.Rect{X: inner.X + inner.W - 4, Y: y, W: 3, H: 1}, func() {
			a.addTerminalTab()
			a.syncTerminalFocus()
		})
		y++
		h--
	}

	bodyRect := core.Rect{X: inner.X, Y: y, W: inner.W, H: h}
	p.BodyRect = bodyRect
	a.termView(p.ID).contentRect = bodyRect
	if a.paneContentRects != nil {
		a.paneContentRects[p.ID] = bodyRect
	}

	if tab == nil {
		a.put(inner.X+1, y+1, max(0, inner.W-2), fitLabel("Terminal not running", max(0, inner.W-2)), a.styles.Muted)
		return
	}

	// Reserve 1 bottom status/search row while Copy Mode / Search / Quick-Hint is active.
	showOverlayBar := v.isActive() && h >= 3
	if showOverlayBar {
		h--
	}
	v.lastViewW = inner.W
	v.lastViewH = h
	v.lastInnerRect = core.Rect{X: inner.X, Y: y, W: inner.W, H: h}

	// Drain bounded PTY output inline on the UI loop and snapshot VT cells under
	// a single VTMu acquisition, releasing VTMu before writing to the screen surface.
	var drained int
	defer func() {
		if drained > 0 && ws != nil {
			a.mgr.PublishPaneOutput(ws.ID, a.curView.TabID, p.ID)
		}
	}()
	tab.VTMu.Lock()
	if tab.Session == nil {
		started := tab.StartingAtLocked()
		tab.VTMu.Unlock()
		if !started.IsZero() {
			if time.Since(started) >= 150*time.Millisecond {
				a.put(inner.X+1, y+1, max(0, inner.W-2), "Starting terminal…", a.styles.Muted)
			}
			return
		}
		msg := "Terminal not running"
		if tabExitErr != nil {
			msg = "Terminal error: " + tabExitErr.Error()
		}
		a.put(inner.X+1, y+1, max(0, inner.W-2), a.fit(msg, max(0, inner.W-2)), a.styles.Muted)
		return
	}
	var more bool
	drained, more = tab.DrainOutputLocked(core.TermDrainBudgetBytes)
	if more {
		a.moreTermOutput = true
	}

	curSeq := tab.Session.CurrentFeedSeq()
	clampedScroll := tab.Scroll
	if v.session == tab.Session && v.feedSeq == curSeq && clampedScroll > v.sbLen {
		clampedScroll = v.sbLen
		tab.Scroll = clampedScroll
	}
	cacheHit := !v.isActive() &&
		v.session == tab.Session &&
		v.feedSeq == curSeq &&
		v.width == inner.W &&
		v.height == h &&
		v.scroll == clampedScroll &&
		v.palette == a.palette &&
		len(v.cells) == inner.W*h
	scrollZero := clampedScroll == 0
	sbLen := v.sbLen
	topAbs := sbLen - clampedScroll

	if cacheHit {
		tab.VTMu.Unlock()
	} else {
		if !v.isActive() && (tab.Session.VT.Width() != inner.W || tab.Session.VT.Height() != h) {
			_ = tab.Session.Resize(inner.W, h)
		}
		sbLen = tab.Session.VT.ScrollbackLen()
		if tab.Session.AltScreen {
			tab.Scroll = 0
			sbLen = 0
		} else if tab.Scroll > sbLen {
			tab.Scroll = sbLen
		}
		scrollZero = tab.Scroll == 0
		topAbs = sbLen - tab.Scroll
		need := inner.W * h
		if cap(v.cells) < need {
			v.cells = make([]termCell, need)
		} else {
			v.cells = v.cells[:need]
		}
		for row := 0; row < h; row++ {
			rowOff := row * inner.W
			absRow := topAbs + row
			matchLo, matchHi := 0, 0
			if v.isActive() && len(v.matches) > 0 {
				matchLo = sort.Search(len(v.matches), func(i int) bool {
					return v.matches[i].absRow >= absRow
				})
				matchHi = matchLo
				for matchHi < len(v.matches) && v.matches[matchHi].absRow == absRow {
					matchHi++
				}
			}
			for col := 0; col < inner.W; col++ {
				var cell *uv.Cell
				if absRow < sbLen {
					cell = tab.Session.VT.ScrollbackCellAt(col, absRow)
				} else {
					cell = tab.Session.VT.CellAt(col, absRow-sbLen)
				}
				if cell == nil || cell.Width == 0 {
					v.cells[rowOff+col] = termCell{skip: true}
					continue
				}
				ch := cell.Content
				if ch == "" {
					ch = " "
				}
				st := a.uvCellStyleForSession(cell.Style, tab.Session)
				if cell.Link.URL != "" {
					st = st.Url(cell.Link.URL)
					if lid := terminal.ParseOSC8ID(cell.Link.Params); lid != "" {
						st = st.UrlId(lid)
					}
				}
				if v.isActive() {
					if v.isCellSelected(absRow, col) {
						st = a.styles.Selection
					} else if matchLo < matchHi {
						for mi := matchLo; mi < matchHi; mi++ {
							m := v.matches[mi]
							if col >= m.startCol && col < m.endCol {
								if mi == v.matchIdx {
									st = a.styles.AccentPill
								} else {
									st = a.styles.Selection
								}
								break
							}
						}
					}
					if v.mode == termModeCopy && absRow == v.cursorAbsRow &&
						(col == v.cursorCol || (cell.Width == 2 && col+1 == v.cursorCol)) {
						st = a.styles.AccentPill
					}
				}
				v.cells[rowOff+col] = termCell{ch: ch, st: st}
			}
		}
		v.cursorHidden = tab.Session.CursorHidden()
		if !v.cursorHidden {
			pos := tab.Session.VT.CursorPosition()
			v.cursorX = pos.X
			v.cursorY = pos.Y
			vtStyle, blink, explicit := tab.Session.CursorStyleState()
			v.cursorExplicit = explicit
			if explicit {
				v.cursorStyle = vtCursorStyleToTcell(vtStyle, blink)
			} else {
				v.cursorStyle = inputCursorStyle
			}
			curColor := a.defaultCursorColor()
			refBG := a.palette.BG
			if !refBG.IsRGB() && a.palette.ReferenceBG.IsRGB() {
				refBG = a.palette.ReferenceBG
			}
			if refBG.IsRGB() && !a.palette.NoColor {
				if vc := a.uvColorToTcellForSession(tab.Session.VT.CursorColor(), tab.Session); vc.IsRGB() && colorLuminanceDiff(vc, refBG) >= 40 {
					curColor = vc
				}
			}
			v.cursorColor = curColor
		}
		v.session = tab.Session
		v.feedSeq = tab.Session.CurrentFeedSeq()
		v.width = inner.W
		v.height = h
		v.scroll = tab.Scroll
		v.palette = a.palette
		v.sbLen = sbLen
		tab.VTMu.Unlock()
	}

	// Replay cached cell grid outside tab.VTMu.
	for row := 0; row < h; row++ {
		rowOff := row * inner.W
		for col := 0; col < inner.W; col++ {
			c := v.cells[rowOff+col]
			if c.skip {
				continue
			}
			a.screen.Put(inner.X+col, y+row, c.ch, c.st)
		}
	}

	// Render Quick-Hint labels over visible URL / OSC 8 / file path targets.
	if v.mode == termModeHint {
		for _, hint := range v.hints {
			row := hint.absRow - topAbs
			if row < 0 || row >= h || hint.label == "" {
				continue
			}
			if v.hintInput != "" && !strings.HasPrefix(hint.label, v.hintInput) {
				continue
			}
			col := hint.startCol
			if col < 0 {
				col = 0
			}
			lbl := strings.ToUpper(hint.label)
			st := a.styles.WarningPill
			if hint.kind == termHintFile {
				st = a.styles.AccentPill
			}
			if col+len(lbl) <= inner.W {
				a.put(inner.X+col, y+row, len(lbl), lbl, st)
			}
		}
	}

	if showOverlayBar {
		barY := y + h
		a.fill(core.Rect{X: inner.X, Y: barY, W: inner.W, H: 1}, a.styles.Surface)
		var barText string
		barSt := a.styles.Surface.Foreground(a.palette.Accent)
		switch v.mode {
		case termModeSearch:
			prefix := "/"
			if v.searchBackward {
				prefix = "?"
			}
			matchStat := ""
			if len(v.matches) > 0 {
				matchStat = fmt.Sprintf("  (%d/%d)", v.matchIdx+1, len(v.matches))
			} else if v.searchQuery != "" {
				matchStat = "  (no match)"
			}
			barText = fmt.Sprintf(" %s%s_%s", prefix, v.searchQuery, matchStat)
		case termModeHint:
			barText = fmt.Sprintf(" HINT [%s]: type label to open · Shift+label send to Agent · Esc cancel", strings.ToUpper(v.hintInput))
		default:
			totalRows := max(1, sbLen+h)
			barText = fmt.Sprintf(" COPY %d/%d · hjkl/wb move · v/V/C-v select · y copy · / search · [/] prompt · o hints · q exit",
				v.cursorAbsRow+1, totalRows)
			barSt = a.styles.Surface.Foreground(a.palette.Muted)
		}
		a.put(inner.X, barY, inner.W, fitLabel(barText, inner.W), barSt)
	}

	if focused && !v.isActive() && scrollZero && a.modal == nil && !v.cursorHidden {
		if v.cursorX >= 0 && v.cursorX < inner.W && v.cursorY >= 0 && v.cursorY < h {
			x, cy := inner.X+v.cursorX, y+v.cursorY
			codex := det != nil && det.Agent == "codex"
			if det == nil || det.Agent == "" {
				// Process detection can lag behind the first prompt redraw.
				// Ignore completed/error hooks that linger after Codex exits.
				row := v.cells[v.cursorY*inner.W:][:inner.W]
				extCodex := ext != nil && strings.EqualFold(ext.Agent, "codex") &&
					ext.State != "completed" && ext.State != "error"
				codex = extCodex ||
					(v.cursorX >= 2 && row[0].ch == "›" && row[0].st.GetAttributes()&tcell.AttrBold != 0 && row[1].ch == " ")
			}
			if codex && !v.cursorExplicit {
				a.showComposerCursor(x, cy)
			} else {
				a.showInputCursor(x, cy, v.cursorStyle, v.cursorColor)
			}
		}
	}
}

func vtCursorStyleToTcell(style vt.CursorStyle, blink bool) tcell.CursorStyle {
	switch style {
	case vt.CursorUnderline:
		if blink {
			return tcell.CursorStyleBlinkingUnderline
		}
		return tcell.CursorStyleSteadyUnderline
	case vt.CursorBar:
		if blink {
			return tcell.CursorStyleBlinkingBar
		}
		return tcell.CursorStyleSteadyBar
	default:
		if blink {
			return tcell.CursorStyleBlinkingBlock
		}
		return tcell.CursorStyleSteadyBlock
	}
}

func colorLuminanceDiff(a, b tcell.Color) int {
	if !a.IsRGB() || !b.IsRGB() {
		return 255
	}
	ar, ag, ab := a.RGB()
	br, bg, bb := b.RGB()
	la := (299*int(ar) + 587*int(ag) + 114*int(ab)) / 1000
	lb := (299*int(br) + 587*int(bg) + 114*int(bb)) / 1000
	if la > lb {
		return la - lb
	}
	return lb - la
}

func (a *App) uvCellStyle(us uv.Style) tcell.Style {
	return a.uvCellStyleForSession(us, nil)
}

func (a *App) uvCellStyleForSession(us uv.Style, sess *terminal.Session) tcell.Style {
	fg := a.palette.FG
	bg := a.palette.BG
	if !a.palette.NoColor {
		if us.Fg != nil {
			if c := a.uvColorToTcellForSession(us.Fg, sess); c.Valid() {
				fg = c
			}
		}
		if us.Bg != nil {
			if c := a.uvColorToTcellForSession(us.Bg, sess); c.Valid() {
				bg = c
			}
		}
	}

	faint := us.Attrs&uv.AttrFaint != 0
	reverse := us.Attrs&uv.AttrReverse != 0
	conceal := us.Attrs&uv.AttrConceal != 0
	resolvedRGB := fg.IsRGB() && bg.IsRGB() && !a.palette.NoColor
	reverseHandled := false

	if reverse && !a.palette.NoColor {
		refBG := bg
		if !refBG.IsRGB() && a.palette.ReferenceBG.IsRGB() {
			refBG = a.palette.ReferenceBG
		}
		if resolvedRGB {
			if colorLuminanceDiff(fg, bg) < 40 {
				// Guard against invisible reverse-video cursors when a child TUI
				// uses dark-mode white foreground on a light workbench background.
				fg, bg = a.palette.BG, a.palette.FG
			} else {
				fg, bg = bg, fg
			}
			reverseHandled = true
		} else if a.palette.TransparentBG && fg.IsRGB() && refBG.IsRGB() && colorLuminanceDiff(fg, refBG) < 40 {
			// Guard against low-contrast reverse cursor in transparent background mode
			// using ReferenceBG so the cursor stays legible over frosted glass.
			fg, bg = a.palette.ReferenceBG, a.palette.FG
			reverseHandled = true
		}
	}
	if conceal && resolvedRGB {
		fg = bg
	}

	st := tcell.StyleDefault.Foreground(fg).Background(bg)
	if us.Attrs&uv.AttrBold != 0 {
		st = st.Bold(true)
	}
	if us.Attrs&uv.AttrItalic != 0 {
		st = st.Italic(true)
	}
	if reverse && !reverseHandled {
		st = st.Reverse(true)
	}
	if faint {
		// Always pass native SGR 2 (Dim) through to the outer terminal without
		// mutating RGB colors, matching outer-terminal faint/opacity rendering
		// and avoiding double-dimming.
		st = st.Dim(true)
	}
	if us.Attrs&uv.AttrBlink != 0 || us.Attrs&uv.AttrRapidBlink != 0 {
		st = st.Blink(true)
	}
	if us.Attrs&uv.AttrStrikethrough != 0 {
		st = st.StrikeThrough(true)
	}
	if us.Underline != uv.UnderlineNone {
		st = st.Underline(true)
	}
	return st
}

func (a *App) resolveANSIIndex(idx int, sess *terminal.Session) tcell.Color {
	if idx < 0 || idx > 255 {
		return tcell.ColorDefault
	}
	// Honor explicit child OSC 4 customizations above theme palette & preview.
	if sess != nil && sess.VT != nil && sess.HasOSC4Override(idx) {
		if ic := sess.VT.IndexedColor(idx); ic != nil {
			return uvColorToTcell(ic)
		}
	}
	if a.palette.UseTerminalPalette {
		return tcell.PaletteColor(idx)
	}
	if idx < 16 && a.palette.ANSI[idx].Valid() {
		return a.palette.ANSI[idx]
	}
	return uvColorToTcell(ansi.IndexedColor(idx))
}

func (a *App) uvColorToTcellForSession(c color.Color, sess *terminal.Session) tcell.Color {
	if c == nil {
		return tcell.ColorDefault
	}
	switch v := c.(type) {
	case ansi.BasicColor:
		return a.resolveANSIIndex(int(v), sess)
	case ansi.IndexedColor:
		return a.resolveANSIIndex(int(v), sess)
	default:
		return uvColorToTcell(c)
	}
}

func uvColorToTcell(c color.Color) tcell.Color {
	if c == nil {
		return tcell.ColorDefault
	}
	r, g, b, al := c.RGBA()
	if al == 0 {
		return tcell.ColorDefault
	}
	return tcell.NewRGBColor(int32(r>>8), int32(g>>8), int32(b>>8))
}

func (a *App) handleTerminalKey(e *tcell.EventKey, name string) {
	vs := a.currentView()
	ws := vs.WS
	if ws == nil {
		return
	}
	p := vs.ActivePane
	if p == nil || p.Kind != core.PaneTerminal {
		return
	}
	tab := p.ActiveTerminal()
	if tab == nil {
		return
	}

	// When the shell has exited, let the user close the pane or restart with a single key.
	tab.VTMu.Lock()
	exitedOrClosed := tab.Exited || (tab.Session == nil && tab.StartingAtLocked().IsZero())
	tab.VTMu.Unlock()
	if exitedOrClosed {
		switch name {
		case "enter", "escape", "q", "ctrl+d":
			if err := a.mgr.CloseActiveTerminalTab(p.ID); err != nil {
				a.Toast(err.Error())
			} else {
				a.SyncFocusWithActivePane()
			}
		case "r":
			a.mgr.RestartActiveTerminalTab(p.ID)
			a.Toast("Restarted terminal")
		}
		return
	}

	// Route to Copy Mode / Search / Quick-Hint when active.
	if v := a.termView(p.ID); v.isActive() {
		a.handleTerminalCopyModeKey(ws, p, tab, v, e, name)
		return
	}

	// Scrollback navigation in terminal (disabled while AltScreen is active).
	tab.VTMu.Lock()
	if tab.Exited || (tab.Session == nil && tab.StartingAtLocked().IsZero()) {
		tab.VTMu.Unlock()
		return
	}
	if tab.Session != nil && !tab.Session.AltScreen {
		switch name {
		case "shift+pageup":
			sbLen := tab.Session.VT.ScrollbackLen()
			tab.Scroll = min(sbLen, tab.Scroll+10)
			tab.VTMu.Unlock()
			return
		case "shift+pagedown":
			tab.Scroll = max(0, tab.Scroll-10)
			tab.VTMu.Unlock()
			return
		}
	}

	// Any interactive key snaps back to live bottom and forwards directly to PTY
	// (or broadcasts across all visible terminal panes in the tab when SyncInput
	// is on and the tab is not zoomed onto a single pane).
	tab.Scroll = 0
	uk, ok := tcellEventToUVKey(e)
	if !ok {
		tab.VTMu.Unlock()
		return
	}
	if !vs.SyncInput || vs.ZoomedPaneID != 0 {
		sent := tab.SendInputLocked(uk, "")
		tab.VTMu.Unlock()
		if !sent {
			a.Toast("Terminal input buffer full — pending input cancelled")
		}
		return
	}
	tab.VTMu.Unlock()
	for _, id := range vs.LeafIDs {
		tp := ws.Panes[id]
		if tp == nil || tp.Kind != core.PaneTerminal {
			continue
		}
		if tt := tp.ActiveTerminal(); tt != nil {
			tt.VTMu.Lock()
			if !tt.Exited && (tt.Session != nil || !tt.StartingAtLocked().IsZero()) {
				tt.Scroll = 0
				if !tt.SendInputLocked(uk, "") {
					a.Toast("Terminal input buffer full — pending input cancelled")
				}
			}
			tt.VTMu.Unlock()
		}
	}
}

func (a *App) anyWindowFocused() bool {
	if a.mirror != nil {
		if len(a.mirror.clients) == 0 {
			return false
		}
		for _, c := range a.mirror.clients {
			if c.focused {
				return true
			}
		}
		return false
	}
	return a.windowFocused
}

// syncTerminalFocus delivers DEC ?1004 Focus/Blur notifications whenever focus
// moves into or out of a live terminal session (pane switch, modal open/close,
// terminal tab switch, or outer terminal window focus change).
func (a *App) syncTerminalFocus() {
	var desiredTab *core.TerminalTab
	var desiredSess *terminal.Session
	if a.anyWindowFocused() && a.focus == FocusTerminal && a.modal == nil && a.mgr != nil {
		if ws := a.mgr.ActiveWorkspace(); ws != nil {
			if p := ws.ActivePane(); p != nil && p.Kind == core.PaneTerminal {
				if tab := p.ActiveTerminal(); tab != nil {
					tab.VTMu.Lock()
					if !tab.Exited && tab.Session != nil {
						desiredTab = tab
						desiredSess = tab.Session
					}
					tab.VTMu.Unlock()
				}
			}
		}
	}
	if desiredSess == a.focusedTermSess {
		return
	}
	if a.focusedTermSess != nil {
		if a.focusedTermTab != nil {
			a.focusedTermTab.VTMu.Lock()
			if a.focusedTermTab.Session == a.focusedTermSess {
				a.focusedTermSess.Blur()
			}
			a.focusedTermTab.VTMu.Unlock()
		} else {
			a.focusedTermSess.Blur()
		}
	}
	a.focusedTermTab = desiredTab
	a.focusedTermSess = desiredSess
	if desiredSess != nil && desiredTab != nil {
		desiredTab.VTMu.Lock()
		desiredSess.Focus()
		desiredTab.VTMu.Unlock()
	}
}

func tcellEventToUVKey(e *tcell.EventKey) (uv.Key, bool) {
	var mod uv.KeyMod
	if e.Modifiers()&tcell.ModShift != 0 {
		mod |= uv.ModShift
	}
	if e.Modifiers()&tcell.ModAlt != 0 {
		mod |= uv.ModAlt
	}
	if e.Modifiers()&tcell.ModCtrl != 0 {
		mod |= uv.ModCtrl
	}

	k := e.Key()
	switch {
	case k >= tcell.KeyCtrlA && k <= tcell.KeyCtrlZ:
		return uv.Key{Code: rune('a' + (k - tcell.KeyCtrlA)), Mod: mod | uv.ModCtrl}, true
	case k == tcell.KeyNUL:
		return uv.Key{Code: ' ', Mod: mod | uv.ModCtrl}, true
	case k == tcell.KeyFS:
		return uv.Key{Code: '\\', Mod: mod | uv.ModCtrl}, true
	case k == tcell.KeyGS:
		return uv.Key{Code: ']', Mod: mod | uv.ModCtrl}, true
	case k == tcell.KeyRS:
		return uv.Key{Code: '^', Mod: mod | uv.ModCtrl}, true
	case k == tcell.KeyUS:
		return uv.Key{Code: '_', Mod: mod | uv.ModCtrl}, true
	case k == tcell.KeyEnter:
		return uv.Key{Code: uv.KeyEnter, Mod: mod}, true
	case k == tcell.KeyTab:
		return uv.Key{Code: uv.KeyTab, Mod: mod}, true
	case k == tcell.KeyBacktab:
		return uv.Key{Code: uv.KeyTab, Mod: mod | uv.ModShift}, true
	case k == tcell.KeyBackspace, k == tcell.KeyBackspace2:
		return uv.Key{Code: uv.KeyBackspace, Mod: mod}, true
	case k == tcell.KeyDelete:
		return uv.Key{Code: uv.KeyDelete, Mod: mod}, true
	case k == tcell.KeyEsc:
		return uv.Key{Code: uv.KeyEscape, Mod: mod}, true
	case k == tcell.KeyUp:
		return uv.Key{Code: uv.KeyUp, Mod: mod}, true
	case k == tcell.KeyDown:
		return uv.Key{Code: uv.KeyDown, Mod: mod}, true
	case k == tcell.KeyLeft:
		return uv.Key{Code: uv.KeyLeft, Mod: mod}, true
	case k == tcell.KeyRight:
		return uv.Key{Code: uv.KeyRight, Mod: mod}, true
	case k == tcell.KeyHome:
		return uv.Key{Code: uv.KeyHome, Mod: mod}, true
	case k == tcell.KeyEnd:
		return uv.Key{Code: uv.KeyEnd, Mod: mod}, true
	case k == tcell.KeyPgUp:
		return uv.Key{Code: uv.KeyPgUp, Mod: mod}, true
	case k == tcell.KeyPgDn:
		return uv.Key{Code: uv.KeyPgDown, Mod: mod}, true
	case k == tcell.KeyInsert:
		return uv.Key{Code: uv.KeyInsert, Mod: mod}, true
	case k == tcell.KeyF1:
		return uv.Key{Code: uv.KeyF1, Mod: mod}, true
	case k == tcell.KeyF2:
		return uv.Key{Code: uv.KeyF2, Mod: mod}, true
	case k == tcell.KeyF3:
		return uv.Key{Code: uv.KeyF3, Mod: mod}, true
	case k == tcell.KeyF4:
		return uv.Key{Code: uv.KeyF4, Mod: mod}, true
	case k == tcell.KeyF5:
		return uv.Key{Code: uv.KeyF5, Mod: mod}, true
	case k == tcell.KeyF6:
		return uv.Key{Code: uv.KeyF6, Mod: mod}, true
	case k == tcell.KeyF7:
		return uv.Key{Code: uv.KeyF7, Mod: mod}, true
	case k == tcell.KeyF8:
		return uv.Key{Code: uv.KeyF8, Mod: mod}, true
	case k == tcell.KeyF9:
		return uv.Key{Code: uv.KeyF9, Mod: mod}, true
	case k == tcell.KeyF10:
		return uv.Key{Code: uv.KeyF10, Mod: mod}, true
	case k == tcell.KeyF11:
		return uv.Key{Code: uv.KeyF11, Mod: mod}, true
	case k == tcell.KeyF12:
		return uv.Key{Code: uv.KeyF12, Mod: mod}, true
	case k == tcell.KeyRune:
		s := e.Str()
		if s == "" {
			return uv.Key{}, false
		}
		runes := []rune(s)
		return uv.Key{Code: runes[0], Text: s, Mod: mod}, true
	}
	return uv.Key{}, false
}
