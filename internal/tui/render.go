package tui

import (
	"strings"
	"unicode"

	"dodo/internal/core"
	"dodo/internal/syntax"
	"github.com/gdamore/tcell/v3"
	"github.com/rivo/uniseg"
)

type styledRun struct {
	text  string
	style tcell.Style
}

type renderedLine struct {
	text         string
	style        tcell.Style
	spans        []syntax.Span
	runs         []styledRun
	fill         bool
	codeBlockNum int // 1-based fenced code block header marker within an assistant reply
}

func (l renderedLine) withText(s string) renderedLine {
	l.text = s
	return l
}

func newRunsLine(base tcell.Style, fill bool, runs ...styledRun) renderedLine {
	merged := mergeStyledRuns(runs)
	var sb strings.Builder
	for _, r := range merged {
		sb.WriteString(r.text)
	}
	return renderedLine{
		text:  sb.String(),
		style: base,
		runs:  merged,
		fill:  fill,
	}
}

func mergeStyledRuns(runs []styledRun) []styledRun {
	if len(runs) == 0 {
		return nil
	}
	out := make([]styledRun, 0, len(runs))
	for _, r := range runs {
		if r.text == "" {
			continue
		}
		if n := len(out); n > 0 && out[n-1].style == r.style {
			out[n-1].text += r.text
			continue
		}
		out = append(out, r)
	}
	return out
}

func runsDisplayWidth(runs []styledRun) int {
	w := 0
	for _, r := range runs {
		w += displayWidth(r.text)
	}
	return w
}

func (a *App) drawRenderedLine(x, y, maxW int, line renderedLine) {
	if maxW <= 0 {
		return
	}
	if len(line.runs) > 0 {
		pos := 0
		for _, run := range line.runs {
			if pos >= maxW {
				break
			}
			if run.text == "" {
				continue
			}
			pos += a.put(x+pos, y, maxW-pos, run.text, run.style)
		}
		return
	}
	if len(line.spans) > 0 {
		a.drawStyledHighlightedLine(x, y, maxW, line.text, line.spans, line.style)
		return
	}
	a.put(x, y, maxW, line.text, line.style)
}

// drawStyledRunsSlice renders the horizontal cell window [scrollX, scrollX+maxW)
// of runs at (x, y), placing a subtle overflow indicator on the right edge when
// content continues past the viewport.
func (a *App) drawStyledRunsSlice(x, y, maxW, scrollX int, runs []styledRun, overflowSt tcell.Style) {
	if a.screen == nil || maxW <= 0 || len(runs) == 0 {
		return
	}
	if scrollX < 0 {
		scrollX = 0
	}
	col := 0 // logical display column across runs
	drawn := 0
	overflowed := false
	for _, run := range runs {
		if run.text == "" {
			continue
		}
		g := uniseg.NewGraphemes(run.text)
		for g.Next() {
			str := g.Str()
			if str == "\t" {
				str = "  "
			}
			for _, r := range str {
				if r < 32 || r == 127 {
					str = " "
					break
				}
			}
			w := max(1, uniseg.StringWidth(str))
			nextCol := col + w
			if nextCol <= scrollX {
				col = nextCol
				continue
			}
			if col < scrollX {
				// Wide grapheme straddling the left edge: pad the remaining visible cell.
				pad := nextCol - scrollX
				for p := 0; p < pad && drawn < maxW; p++ {
					a.screen.Put(x+drawn, y, " ", run.style)
					drawn++
				}
				col = nextCol
				continue
			}
			if drawn+w > maxW {
				overflowed = true
				break
			}
			a.screen.Put(x+drawn, y, str, run.style)
			drawn += w
			col = nextCol
		}
		if overflowed {
			break
		}
	}
	if overflowed && maxW >= 2 {
		mark := "›"
		if a.ascii {
			mark = ">"
		}
		a.screen.Put(x+maxW-1, y, mark, overflowSt)
	}
}

type boxGlyphs struct {
	tl, tr, bl, br, h, v, focusV string
}

func (a *App) glyphs() boxGlyphs {
	if a.ascii {
		return boxGlyphs{"+", "+", "+", "+", "-", "|", "|"}
	}
	return boxGlyphs{"╭", "╮", "╰", "╯", "─", "│", "┃"}
}

func (a *App) fill(r core.Rect, st tcell.Style) {
	if a.screen == nil || r.W <= 0 || r.H <= 0 {
		return
	}
	// A popup or pill can cover just half of a wide glyph. Erase the
	// exposed half in its original style before replacing the covered cells.
	right := r.X + r.W
	for y := r.Y; y < r.Y+r.H; y++ {
		if r.X > 0 {
			if _, old, width := a.screen.Get(r.X-1, y); width == 2 {
				a.screen.Put(r.X-1, y, " ", old)
			}
		}
		if _, old, width := a.screen.Get(right-1, y); width == 2 {
			a.screen.Put(right, y, " ", old)
		}
	}
	a.screen.FillArea(r.X, r.Y, r.W, r.H, ' ', st)
}

var asciiCellStrings = func() [128]string {
	var tbl [128]string
	for i := 0; i < 128; i++ {
		if i < 32 || i == 127 {
			tbl[i] = " "
		} else {
			tbl[i] = string(byte(i))
		}
	}
	return tbl
}()

// fastSingleWidthGlyph returns true for single-cell ASCII and common box-drawing
// / UI chrome runes so hot cell-drawing paths avoid redundant uniseg grapheme
// iterator allocations.
func fastSingleWidthGlyph(s string) bool {
	if len(s) == 1 {
		return s[0] < 0x80
	}
	if len(s) == 0 || len(s) > 3 {
		return false
	}
	switch s {
	case "─", "│", "┃", "━", "╭", "╮", "╰", "╯", "├", "└", "┼", "┬", "┴", "┤",
		"·", "•", "×", "✕", "✓", "✗", "▸", "▾", "▴", "▶", "↻", "◆", "◇", "Δ",
		"⇄", "⇅", "□", "‹", "›", "▎", "…", "—", "–", "→", "←", "↔", "↑", "↓":
		return true
	}
	return false
}

func isPrintableASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

func (a *App) putRepeat(x, y, count int, glyph string, st tcell.Style) {
	if a.screen == nil || count <= 0 || glyph == "" {
		return
	}
	for i := 0; i < count; i++ {
		a.screen.Put(x+i, y, glyph, st)
	}
}

func (a *App) put(x, y, maxW int, s string, st tcell.Style) int {
	if a.screen == nil || maxW <= 0 || s == "" {
		return 0
	}
	if isPrintableASCII(s) {
		n := min(len(s), maxW)
		for i := 0; i < n; i++ {
			a.screen.Put(x+i, y, asciiCellStrings[s[i]], st)
		}
		return n
	}
	g := uniseg.NewGraphemes(s)
	pos := 0
	for g.Next() {
		str := g.Str()
		if str == "\t" {
			str = " "
		}
		for _, r := range str {
			if r < 32 || r == 127 {
				str = " "
				break
			}
		}
		w := max(1, g.Width())
		if pos+w > maxW {
			break
		}
		a.screen.Put(x+pos, y, str, st)
		pos += w
	}
	return pos
}

func (a *App) drawPill(x, y int, label string, st tcell.Style) int {
	w := displayWidth(label)
	if w <= 0 {
		return 0
	}
	a.fill(core.Rect{X: x, Y: y, W: w, H: 1}, st)
	a.put(x, y, w, label, st)
	return w
}

func (a *App) drawPaneFrame(r core.Rect, title, badge string, badgeSt tcell.Style, focused bool, controlsW int) core.Rect {
	return a.drawPaneFrameWithAttention(r, title, badge, badgeSt, focused, controlsW, AttentionNone)
}

func (a *App) drawPaneFrameWithAttention(r core.Rect, title, badge string, badgeSt tcell.Style, focused bool, controlsW int, attn PaneAttention) core.Rect {
	inner, _ := a.drawPaneFrameDetailed(r, title, badge, badgeSt, focused, controlsW, attn, false, false)
	return inner
}

type frameStyle struct {
	border, header, title tcell.Style
}

func (a *App) paneFrameStyle(active, tiled bool) frameStyle {
	f := frameStyle{border: a.styles.Border, header: a.styles.Surface, title: a.styles.Muted}
	if tiled {
		f.title = f.header.Foreground(a.palette.Muted)
	}
	if !active {
		return f
	}
	f.border = a.styles.BorderFocus
	if tiled {
		f.title = a.styles.PaneTitle
	} else {
		f.title = a.styles.Raised.Foreground(a.palette.Accent).Bold(true)
	}
	return f
}

func (a *App) resizeBorder() tcell.Style {
	st := a.styles.BorderFocus.Bold(true)
	if a.palette.NoColor {
		st = st.Reverse(true)
	}
	return st
}

func (a *App) drawLeftDivider(r core.Rect, st tcell.Style) {
	vertical := '│'
	if a.ascii {
		vertical = '|'
	}
	if a.screen != nil {
		a.screen.FillArea(r.X, r.Y, 1, r.H, vertical, st)
	}
}

func (a *App) paneAttentionBadge(badge string, badgeSt tcell.Style, focused bool, attn PaneAttention) (string, tcell.Style) {
	// Attention is persistent and never flashes.
	switch attn {
	case AttentionPermission:
		if badge == "" {
			badge = a.warnGlyph() + " approval"
		}
		badgeSt = a.styles.Warning.Bold(true)
	case AttentionError:
		if badge == "" {
			badge = a.crossGlyph() + " error"
		}
		if !focused {
			badgeSt = a.styles.Danger.Bold(true)
		}
	case AttentionDone:
		if !focused {
			if badge == "" {
				badge = a.checkGlyph() + " done"
			}
			badgeSt = a.styles.Success.Bold(true)
		}
	}
	return badge, badgeSt
}

func (a *App) drawPaneFrameDetailed(r core.Rect, title, badge string, badgeSt tcell.Style, focused bool, controlsW int, attn PaneAttention, dragHighlight, tiled bool) (core.Rect, core.Rect) {
	if r.W < 4 || r.H < 3 {
		return r, core.Rect{}
	}
	g := a.glyphs()
	frame := a.paneFrameStyle(focused, tiled)
	multiPane := a.tiledPaneCount > 1
	highlightTiledBorder := focused && multiPane
	if tiled && !highlightTiledBorder {
		frame.border = a.styles.Border
	}
	bSt := frame.border

	badge, badgeSt = a.paneAttentionBadge(badge, badgeSt, focused, attn)

	stacked := tiled && r.Y > a.canvasRect.Y && !a.inPopupRender
	hasTop := false
	if tiled {
		if a.zen && a.frameGlobalStats().PendingPermissions > 0 && attn != AttentionPermission {
			badge = "! Approval pending"
			badgeSt = a.styles.Warning.Bold(true)
		}
		a.fill(core.Rect{X: r.X, Y: r.Y, W: r.W, H: 1}, frame.header)
		hasLeft := r.X > a.canvasRect.X || a.sidebarRect.W > 0
		hasTop = !a.zen && !a.inPopupRender && multiPane
		if hasLeft {
			leftSt := frame.border
			a.put(r.X, r.Y, 1, g.v, leftSt.Background(frame.header.GetBackground()))
			a.drawLeftDivider(core.Rect{X: r.X, Y: r.Y + 1, W: 1, H: r.H - 1}, leftSt)
		}
		if hasTop {
			// The lower header doubles as the resize handle. Draw behind its
			// labels so the upper pane keeps its last row of content.
			line := frame.border.Background(frame.header.GetBackground())
			a.putRepeat(r.X+1, r.Y, r.W-1-controlsW, g.h, line)
		}
		if highlightTiledBorder && !a.inPopupRender {
			a.activeTiledFrame = r
		}
	} else {
		// Floating panels retain an enclosing frame.
		a.put(r.X, r.Y, 1, g.tl, bSt)
		a.put(r.X+r.W-1, r.Y, 1, g.tr, bSt)
		a.put(r.X, r.Y+r.H-1, 1, g.bl, bSt)
		a.put(r.X+r.W-1, r.Y+r.H-1, 1, g.br, bSt)

		// Top & bottom edges (uniform color & weight)
		if r.W > 2 {
			a.putRepeat(r.X+1, r.Y, r.W-2, g.h, bSt)
			a.putRepeat(r.X+1, r.Y+r.H-1, r.W-2, g.h, bSt)
		}
		// Vertical edges (uniform color & weight)
		for y := r.Y + 1; y < r.Y+r.H-1; y++ {
			a.put(r.X, y, 1, g.v, bSt)
			a.put(r.X+r.W-1, y, 1, g.v, bSt)
		}

	}
	// Embedded header title & status badge
	var titleRect core.Rect
	titleX := r.X + 2
	if tiled && !hasTop {
		titleX = r.X + 1
	}
	headerEnd := r.X + r.W - 1 - controlsW
	cleanTitle := a.cleanASCII(title)
	cleanBadge := a.cleanASCII(badge)
	if avail := headerEnd - titleX - 2; avail > 0 && cleanTitle != "" {
		if tiled && cleanBadge != "" && !badgeSt.HasReverse() && badgeSt.GetBackground() == a.palette.BG {
			badgeSt = badgeSt.Background(frame.header.GetBackground())
		}
		if cleanBadge != "" {
			// Keep approval and error markers visible even when the full
			// badge would displace the pane title.
			if displayWidth(cleanBadge)+7 > avail && avail >= 8 {
				switch attn {
				case AttentionPermission:
					cleanBadge = a.warnGlyph()
				case AttentionError:
					cleanBadge = a.crossGlyph()
				}
			}
			badgeW := displayWidth(cleanBadge) + 2
			if badgeW+5 <= avail {
				a.put(headerEnd-badgeW, r.Y, badgeW, " "+cleanBadge+" ", badgeSt)
				avail -= badgeW + 1
			}
		}
		tSt := frame.title
		if dragHighlight {
			tSt = a.styles.AccentPill.Bold(true)
		}
		if stacked && avail >= 12 {
			avail -= 4 // Keep part of the resize handle visible beside long titles.
		}
		label := a.fit(cleanTitle, avail)
		if tiled && strings.HasPrefix(cleanTitle, "◇ ") && displayWidth(cleanTitle) > avail && avail > 3 {
			label = "◇ " + a.fitFilePath(strings.TrimPrefix(cleanTitle, "◇ "), avail-2)
		}
		rendered := " " + label + " "
		tw := a.put(titleX, r.Y, avail+2, rendered, tSt)
		if tw > 0 {
			titleRect = core.Rect{X: titleX, Y: r.Y, W: tw, H: 1}
		}
	}

	if tiled {
		return tiledBody(r), titleRect
	}
	return core.Rect{X: r.X + 1, Y: r.Y + 1, W: r.W - 2, H: r.H - 2}, titleRect
}

// drawResizeGuide paints the moving seam last, from this frame's layout.
// The hit area spans two columns, but only its right column is visible.
// A horizontal seam temporarily occupies the lower pane's header row.
func (a *App) drawResizeGuide() {
	if a.dragGroupRailPaneID != 0 {
		var r core.Rect
		for _, d := range a.groupRailDividers {
			if d.paneID == a.dragGroupRailPaneID {
				r = d.rect
				break
			}
		}
		if r.W <= 0 || r.H <= 0 {
			return
		}
		glyph := a.glyphs().v
		for y := r.Y; y < r.Y+r.H; y++ {
			_, st, _ := a.screen.Get(r.X, y)
			a.screen.Put(r.X, y, glyph, a.resizeBorder().Background(st.GetBackground()))
		}
		return
	}
	r := a.sidebarDivider
	vertical := true
	if !a.dragSidebar {
		r = core.Rect{}
		for _, d := range a.dividers {
			if d.Node == a.dragDivider {
				r = d.Rect
				vertical = d.Axis == core.SplitHorizontal
				break
			}
		}
	}
	if r.W <= 0 || r.H <= 0 {
		return
	}
	g := a.glyphs()
	x, y := r.X, r.Y
	dx, dy, length, glyph := 1, 0, r.W, g.h
	if vertical {
		x += r.W - 1
		dx, dy, length, glyph = 0, 1, r.H, g.v
	}
	// Determine branches from layout geometry, independent of focus styling.
	branches := make(map[int]string)
	addBranch := func(pos int, glyph string) {
		if g := branches[pos]; g != "" && g != glyph {
			glyph = "┼"
		}
		if a.ascii {
			glyph = "+"
		}
		branches[pos] = glyph
	}
	for _, d := range a.dividers {
		b := d.Rect
		if vertical && d.Axis == core.SplitVertical {
			if b.X == x {
				addBranch(b.Y, "├")
			} else if b.X+b.W == x {
				addBranch(b.Y, "┤")
			}
		} else if !vertical && d.Axis == core.SplitHorizontal {
			if b.Y == y {
				addBranch(b.X+b.W-1, "┬")
			} else if b.Y+b.H == y {
				addBranch(b.X+b.W-1, "┴")
			}
		}
	}
	for i := 0; i < length; i++ {
		line := glyph
		pos := x
		bg := a.styles.Surface.GetBackground()
		if vertical {
			pos = y
			_, st, _ := a.screen.Get(x, y)
			bg = st.GetBackground()
		}
		if branch := branches[pos]; branch != "" && i > 0 && i < length-1 {
			line = branch
		}
		a.screen.Put(x, y, line, a.resizeBorder().Background(bg))
		x, y = x+dx, y+dy
	}
	// A nested seam may meet the next pane's border outside its bounds.
	if !a.canvasRect.Contains(x, y) {
		return
	}
	ch, st, _ := a.screen.Get(x, y)
	if st != a.styles.Border.Background(st.GetBackground()) && st != a.styles.BorderFocus.Background(st.GetBackground()) {
		return
	}
	if (vertical && ch == g.h) || (!vertical && ch == g.v) {
		end := "┤"
		if vertical {
			end = "┴"
		}
		if a.ascii {
			end = "+"
		}
		a.screen.Put(x, y, end, a.resizeBorder().Background(st.GetBackground()))
	}
}

// drawFocusOutline runs after all tiles have drawn. A right or bottom
// divider belongs to the adjacent pane, so tint only the shared segment.
func (a *App) drawFocusOutline(r core.Rect) {
	if a.screen == nil || r.W < 4 || r.H < 3 || a.inPopupRender {
		return
	}
	g := a.glyphs()
	isSidebar := r == a.sidebarRect && a.sidebarRect.W > 0
	hasTop := (!isSidebar && !a.zen) || r.Y > a.canvasRect.Y
	hasRight := r.X+r.W < a.canvasRect.X+a.canvasRect.W
	hasBottom := r.Y+r.H < a.canvasRect.Y+a.canvasRect.H

	lx := r.X
	rx := r.X + r.W - 1
	if hasRight {
		rx = r.X + r.W
	}
	ty := r.Y
	by := r.Y + r.H - 1
	if hasBottom {
		by = r.Y + r.H
	}

	// Only recolor existing dividers. Preserve header backgrounds, including
	// the adjacent pane's, and leave content untouched.
	edge := func(x, y int, glyph string) {
		ch, st, _ := a.screen.Get(x, y)
		if ch != glyph || st != a.styles.Border.Background(st.GetBackground()) {
			return
		}
		a.screen.Put(x, y, ch, a.styles.BorderFocus.Background(st.GetBackground()))
	}
	// Left and top edges were already painted with this pane's frame.
	if hasRight {
		for y := ty; y <= by; y++ {
			edge(rx, y, g.v)
		}
	}
	if hasBottom {
		for x := lx + 1; x < rx; x++ {
			edge(x, by, g.h)
		}
	}

	isBorderCell := func(ch string) bool {
		switch ch {
		case "", " ", g.h, g.v, g.tl, g.tr, g.bl, g.br:
			return true
		}
		return false
	}
	hitsHeaderOrControl := func(x, y int) bool {
		for _, h := range a.paneHeaders {
			if h.rect.Contains(x, y) {
				return true
			}
		}
		for _, c := range a.clicks {
			if c.rect.Contains(x, y) {
				return true
			}
		}
		return false
	}

	putCorner := func(x, y int, glyph string) {
		ch, existingSt, _ := a.screen.Get(x, y)
		if !isBorderCell(ch) || hitsHeaderOrControl(x, y) {
			return
		}
		st := a.styles.BorderFocus
		a.put(x, y, 1, glyph, st.Background(existingSt.GetBackground()))
	}

	if hasTop {
		putCorner(lx, ty, g.tl)
		putCorner(rx, ty, g.tr)
	}
	if hasBottom {
		putCorner(lx, by, g.bl)
		putCorner(rx, by, g.br)
	}
}

// drawWorkbenchPaneFrame adds the split and close controls to a pane header.
func (a *App) drawWorkbenchPaneFrame(r core.Rect, title, badge string, badgeSt tcell.Style, focused, closable bool, paneID int) core.Rect {
	return a.drawWorkbenchPaneFrameWithAttention(r, title, badge, badgeSt, focused, closable, paneID, AttentionNone)
}

// splitDropdownOpenAt reports whether the anchored split picker is currently
// open for the button at btn, so the button can render in its pressed state.
func (a *App) splitDropdownOpenAt(btn core.Rect) bool {
	return a.modal != nil && a.modal.Dropdown && a.modal.Anchor != nil && *a.modal.Anchor == btn
}

// splitDropdownAnchoredIn reports whether an anchored split picker is open on
// the header row of the pane frame r.
func (a *App) splitDropdownAnchoredIn(r core.Rect) bool {
	if a.modal == nil || !a.modal.Dropdown || a.modal.Anchor == nil || !strings.HasPrefix(a.modal.Title, splitPickerTitlePrefix) {
		return false
	}
	an := *a.modal.Anchor
	return an.Y == r.Y && an.X >= r.X && an.X < r.X+r.W
}

func (a *App) drawWorkbenchPaneFrameWithAttention(r core.Rect, title, badge string, badgeSt tcell.Style, focused, closable bool, paneID int, attn PaneAttention) core.Rect {
	if paneID > 0 && a.mgr != nil {
		if custom := a.mgr.PaneCustomTitle(paneID); custom != "" {
			title = custom
		}
	}
	if a.singlePaneTab() && r == a.canvasRect {
		badge, badgeSt = a.paneAttentionBadge(badge, badgeSt, focused, attn)
		a.tabPaneStatus = paneBarStatus{title: a.cleanASCII(title), text: a.cleanASCII(badge), style: badgeSt}
		if a.sidebarRect.W > 0 {
			a.drawLeftDivider(r, a.styles.Border)
		}
		body := core.Rect{X: r.X + 1, Y: r.Y, W: r.W - 2, H: r.H}
		if a.paneContentRects != nil {
			a.paneContentRects[paneID] = body
		}
		return body
	}
	splitMenuHere := a.splitDropdownAnchoredIn(r)
	dragSource := a.dragPane != nil && a.dragPane.dragging && a.dragVisibleForDraw(a.dragPane.clientID) && a.dragPane.paneID == paneID
	dropBadge, dragTarget := a.paneHeaderDropBadge(paneID)
	if a.hasVisibleFloatingPopup() {
		focused = false
	}
	if a.dragPane != nil && a.dragPane.dragging && a.dragVisibleForDraw(a.dragPane.clientID) && a.dragPane.targetPaneID != 0 {
		focused = false
	}
	if a.dragTab != nil && a.dragTab.dragging && a.dragVisibleForDraw(a.dragTab.clientID) && a.dragTab.drop.kind.isLeafSplit() {
		focused = false
	}
	frameFocused := focused || dragTarget
	rawTitle := title
	if dragSource {
		if a.ascii {
			title = "<> " + title
		} else {
			title = "⇅ " + title
		}
	} else if dragTarget {
		if dropBadge != "" {
			badge = dropBadge
		}
		badgeSt = a.styles.AccentPill
	}
	toolbar := a.layoutPaneToolbar(r, paneID, badge, focused || splitMenuHere, closable)
	inner, titleRect := a.drawPaneFrameDetailed(r, title, badge, badgeSt, frameFocused, toolbar.width, attn, dragSource, true)
	if paneID > 0 && titleRect.W > 0 {
		a.paneHeaders = append(a.paneHeaders, paneHeaderHit{
			rect:   titleRect,
			wsID:   a.curView.WSID,
			tabID:  a.curView.TabID,
			paneID: paneID,
			label:  a.cleanASCII(rawTitle),
		})
	}
	a.drawPaneToolbar(r, paneID, toolbar)
	return inner
}

// drawFloatingPaneFrame draws a floating popup header with only a popup close
// control (× -> ClosePopup) and no BSP split buttons.
func (a *App) drawFloatingPaneFrame(r core.Rect, title, badge string, badgeSt tcell.Style, focused bool, wsID int) core.Rect {
	controlsW := 0
	if r.W >= 8 && r.H >= 3 {
		controlsW = paneButtonWidth
	}
	inner := a.drawPaneFrame(r, title, badge, badgeSt, focused, controlsW)
	if controlsW > 0 {
		x := r.X + r.W - 1 - controlsW
		a.drawIconButton(x, r.Y, a.closeButton(focused, a.styles.Raised), func(core.Rect) { a.mgr.ClosePopup(wsID) })
	}
	return inner
}

func scrollbarGeometry(h, total, offset, visible int) (thumbY, thumbH int) {
	if h <= 0 || total <= visible {
		return 0, h
	}
	thumbH = max(1, (h*visible)/total)
	maxOff := max(1, total-visible)
	off := max(0, min(maxOff, offset))
	// On a two-row track, flooring leaves the thumb at the top for
	// every offset except the very last one. Round to the nearer end.
	thumbY = (off*(h-thumbH) + maxOff/2) / maxOff
	return thumbY, thumbH
}

func (a *App) drawScrollbar(x, y, h, total, offset, visible int) {
	if h <= 0 || total <= visible {
		return
	}
	thumbY, thumbH := scrollbarGeometry(h, total, offset, visible)
	for row := 0; row < h; row++ {
		ch := "│"
		st := a.styles.Border
		if row >= thumbY && row < thumbY+thumbH {
			ch = "┃"
			st = a.styles.Accent
		}
		if a.ascii {
			ch = "|"
			if row >= thumbY && row < thumbY+thumbH {
				ch = "#"
			}
		}
		a.put(x, y+row, 1, ch, st)
	}
}

func (a *App) drawInteractiveScrollbar(x, y, h, total, offset, visible int, onScroll func(topOffset int)) {
	if h <= 0 || total <= visible {
		return
	}
	a.drawScrollbar(x, y, h, total, offset, visible)
	a.registerScrollbar(scrollbarTarget{
		rect:     core.Rect{X: x, Y: y, W: 1, H: h},
		total:    total,
		visible:  visible,
		offset:   offset,
		onScroll: onScroll,
	})
}

func displayWidth(s string) int {
	if isPrintableASCII(s) {
		return len(s)
	}
	return uniseg.StringWidth(s)
}

func fitLabel(s string, maxW int) string {
	return fitLabelASCII(s, maxW, false)
}

func fitLabelASCII(s string, maxW int, ascii bool) string {
	if maxW <= 0 {
		return ""
	}
	if isPrintableASCII(s) {
		if len(s) <= maxW {
			return s
		}
		if ascii {
			if maxW >= 3 {
				if maxW == 3 {
					return "..."
				}
				return s[:maxW-3] + "..."
			}
			if maxW == 1 {
				return "."
			}
			return s[:maxW-1] + "."
		}
		if maxW == 1 {
			return "…"
		}
		return s[:maxW-1] + "…"
	}
	if displayWidth(s) <= maxW {
		return s
	}
	ell := "…"
	ellW := 1
	if ascii {
		if maxW >= 3 {
			ell = "..."
			ellW = 3
		} else {
			ell = "."
			ellW = 1
		}
	}
	if maxW <= ellW {
		return ell
	}
	var b strings.Builder
	w := 0
	g := uniseg.NewGraphemes(s)
	for g.Next() {
		gw := max(1, g.Width())
		if w+gw+ellW > maxW {
			break
		}
		b.WriteString(g.Str())
		w += gw
	}
	b.WriteString(ell)
	return b.String()
}

func (a *App) fit(s string, maxW int) string {
	return fitLabelASCII(s, maxW, a.ascii)
}

func (a *App) dotSep() string {
	if a.ascii {
		return " | "
	}
	return " · "
}

func (a *App) wideDotSep() string {
	if a.ascii {
		return "  |  "
	}
	return "  ·  "
}

func (a *App) ellipsis() string {
	if a.ascii {
		return "..."
	}
	return "…"
}

func (a *App) arrowRight() string {
	if a.ascii {
		return "->"
	}
	return "→"
}

func (a *App) arrowLeft() string {
	if a.ascii {
		return "<-"
	}
	return "←"
}

func (a *App) warnGlyph() string {
	if a.ascii {
		return "!"
	}
	return "⚠"
}

func (a *App) checkGlyph() string {
	if a.ascii {
		return "ok"
	}
	return "✓"
}

func (a *App) crossGlyph() string {
	if a.ascii {
		return "x"
	}
	return "✕"
}

func (a *App) caretRight() string {
	if a.ascii {
		return ">"
	}
	return "▸"
}

func (a *App) caretDown() string {
	if a.ascii {
		return "v"
	}
	return "▾"
}

func (a *App) secretMask() string {
	if a.ascii {
		return "*"
	}
	return "•"
}

func (a *App) emDash() string {
	if a.ascii {
		return "--"
	}
	return "—"
}

var asciiUIReplacer = strings.NewReplacer(
	"·", "|",
	"—", "--",
	"–", "-",
	"…", "...",
	"→", "->",
	"←", "<-",
	"↔", "<->",
	"↑", "^",
	"↓", "v",
	"×", "x",
	"✕", "x",
	"✓", "ok",
	"✗", "x",
	"⚠", "!",
	"●", "*",
	"•", "*",
	"▸", ">",
	"▾", "v",
	"▴", "^",
	"▶", ">",
	"↻", "~",
	"✎", "*",
	"↵", "\\n",
	"◆", "*",
	"◇", "#",
	"Δ", "D",
	"✉", "M",
	"◧", "[|]",
	"☰", "=",
	"⧉", "",
	"⎇", "git:",
	"▤", "t",
	"◫", "|",
	"⊟", "-",
	"□", "Z",
	"⇄", "<->",
	"⌕", "/",
	"‹", "<",
	"›", ">",
	"┃", "|",
	"━", "-",
	"▎", ">",
	"│", "|",
	"─", "-",
	"╭", "+",
	"╮", "+",
	"╰", "+",
	"╯", "+",
	"├", "|",
	"└", "\\",
)

// cleanASCII converts UI chrome Unicode glyphs to readable 7-bit ASCII when
// a.ascii is enabled, while leaving arbitrary text untouched in Unicode mode.
func (a *App) cleanASCII(s string) string {
	if !a.ascii || s == "" {
		return s
	}
	return asciiUIReplacer.Replace(s)
}

// wrapText wraps text into visual lines of at most width cells, preserving explicit newlines.
func wrapText(text string, width int) []string {
	if width <= 1 {
		return []string{text}
	}
	rawLines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	var out []string
	for _, raw := range rawLines {
		if raw == "" {
			out = append(out, "")
			continue
		}
		var cur strings.Builder
		curW := 0
		g := uniseg.NewGraphemes(raw)
		for g.Next() {
			str := g.Str()
			if str == "\t" {
				str = "  "
			}
			gw := max(1, uniseg.StringWidth(str))
			if curW+gw > width && curW > 0 {
				out = append(out, cur.String())
				cur.Reset()
				curW = 0
			}
			cur.WriteString(str)
			curW += gw
		}
		out = append(out, cur.String())
	}
	return out
}

func expandTabs(s string, tabWidth int) string {
	if !strings.ContainsRune(s, '\t') {
		return s
	}
	if tabWidth <= 0 {
		tabWidth = 2
	}
	return strings.ReplaceAll(s, "\t", strings.Repeat(" ", tabWidth))
}

func isSpaceGrapheme(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !unicode.IsSpace(r) {
			return false
		}
	}
	return true
}

func isBreakAfterGrapheme(s string) bool {
	if len(s) != 1 {
		return false
	}
	switch s[0] {
	case '-', '/', '\\', ',', ';', ':', '.', '?', '!':
		return true
	}
	return false
}

// wrapWordText wraps text into visual lines of at most width cells, preferring
// word boundaries for Latin text while allowing natural CJK wide-char breaks.
func wrapWordText(text string, width int) []string {
	if width <= 1 {
		return wrapText(text, width)
	}
	rawLines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(rawLines))
	for _, raw := range rawLines {
		if raw == "" {
			out = append(out, "")
			continue
		}
		wrapped := wrapStyledRuns([]styledRun{{text: expandTabs(raw, 2)}}, width, width)
		for _, lineRuns := range wrapped {
			var sb strings.Builder
			for _, r := range lineRuns {
				sb.WriteString(r.text)
			}
			out = append(out, sb.String())
		}
	}
	if len(out) == 0 {
		return []string{""}
	}
	return out
}

type styledCluster struct {
	text  string
	width int
	style tcell.Style
	space bool
}

type styledToken struct {
	clusters []styledCluster
	width    int
	space    bool
	newline  bool
}

func tokenizeStyledRuns(runs []styledRun) []styledToken {
	var tokens []styledToken
	var cur []styledCluster
	curW := 0
	flushWord := func() {
		if len(cur) > 0 {
			tokens = append(tokens, styledToken{clusters: cur, width: curW})
			cur = nil
			curW = 0
		}
	}
	for _, run := range runs {
		if run.text == "" {
			continue
		}
		norm := expandTabs(strings.ReplaceAll(run.text, "\r\n", "\n"), 2)
		g := uniseg.NewGraphemes(norm)
		for g.Next() {
			s := g.Str()
			if s == "\n" {
				flushWord()
				tokens = append(tokens, styledToken{newline: true})
				continue
			}
			gw := max(1, g.Width())
			if isSpaceGrapheme(s) {
				flushWord()
				tokens = append(tokens, styledToken{
					clusters: []styledCluster{{text: s, width: gw, style: run.style, space: true}},
					width:    gw,
					space:    true,
				})
				continue
			}
			cl := styledCluster{text: s, width: gw, style: run.style}
			// Wide CJK graphemes can break naturally without requiring spaces.
			if gw >= 2 {
				flushWord()
				tokens = append(tokens, styledToken{clusters: []styledCluster{cl}, width: gw})
				continue
			}
			cur = append(cur, cl)
			curW += gw
			if isBreakAfterGrapheme(s) {
				flushWord()
			}
		}
	}
	flushWord()
	return tokens
}

// wrapStyledRuns wraps pre-parsed styled runs onto visual lines of at most
// firstW cells (line 0) and contW cells (continuation lines), preserving styles
// across line boundaries and avoiding mid-word breaks whenever possible.
func wrapStyledRuns(runs []styledRun, firstW, contW int) [][]styledRun {
	if firstW < 1 {
		firstW = 1
	}
	if contW < 1 {
		contW = 1
	}
	tokens := tokenizeStyledRuns(runs)
	if len(tokens) == 0 {
		return [][]styledRun{{}}
	}

	var lines [][]styledRun
	var curRuns []styledRun
	curW := 0
	lineLimit := firstW
	wrappedLine := false

	appendCluster := func(cl styledCluster) {
		if n := len(curRuns); n > 0 && curRuns[n-1].style == cl.style {
			curRuns[n-1].text += cl.text
		} else {
			curRuns = append(curRuns, styledRun{text: cl.text, style: cl.style})
		}
		curW += cl.width
	}
	flushLine := func(isWrap bool) {
		lines = append(lines, curRuns)
		curRuns = nil
		curW = 0
		lineLimit = contW
		wrappedLine = isWrap
	}

	for _, tok := range tokens {
		if tok.newline {
			flushLine(false)
			continue
		}
		if tok.space {
			// Skip leading spaces immediately after an automatic line wrap.
			if curW == 0 && wrappedLine {
				continue
			}
			if curW+tok.width > lineLimit {
				if curW > 0 {
					flushLine(true)
				}
				continue
			}
			for _, cl := range tok.clusters {
				appendCluster(cl)
			}
			continue
		}
		if curW > 0 && curW+tok.width > lineLimit {
			flushLine(true)
		}
		if tok.width <= lineLimit {
			for _, cl := range tok.clusters {
				appendCluster(cl)
			}
			continue
		}
		// Single word exceeds line width: split across grapheme clusters.
		for _, cl := range tok.clusters {
			if curW > 0 && curW+cl.width > lineLimit {
				flushLine(true)
			}
			appendCluster(cl)
		}
	}
	lines = append(lines, curRuns)
	return lines
}

// wrapStyledRunsPreserveSpace wraps styled runs onto visual lines of at most
// firstW / contW cells without dropping or collapsing any whitespace, making
// it lossless for source code blocks and aligned literal text.
func wrapStyledRunsPreserveSpace(runs []styledRun, firstW, contW int) [][]styledRun {
	if firstW < 1 {
		firstW = 1
	}
	if contW < 1 {
		contW = 1
	}
	var lines [][]styledRun
	var cur []styledRun
	curW := 0
	limit := firstW

	appendText := func(s string, gw int, st tcell.Style) {
		if n := len(cur); n > 0 && cur[n-1].style == st {
			cur[n-1].text += s
		} else {
			cur = append(cur, styledRun{text: s, style: st})
		}
		curW += gw
	}
	flushLine := func() {
		lines = append(lines, cur)
		cur = nil
		curW = 0
		limit = contW
	}

	for _, run := range runs {
		if run.text == "" {
			continue
		}
		norm := expandTabs(strings.ReplaceAll(run.text, "\r\n", "\n"), 2)
		g := uniseg.NewGraphemes(norm)
		for g.Next() {
			s := g.Str()
			if s == "\n" {
				flushLine()
				continue
			}
			gw := max(1, g.Width())
			if curW > 0 && curW+gw > limit {
				flushLine()
			}
			appendText(s, gw, run.style)
		}
	}
	lines = append(lines, cur)
	return lines
}

// truncateStyledRuns fits runs into maxW cells, appending an ellipsis if clipped.
func truncateStyledRuns(runs []styledRun, maxW int, ellipsis string, ellipsisSt tcell.Style) []styledRun {
	if maxW <= 0 {
		return nil
	}
	if runsDisplayWidth(runs) <= maxW {
		return mergeStyledRuns(runs)
	}
	ew := displayWidth(ellipsis)
	if maxW <= ew {
		return []styledRun{{text: fitLabel(ellipsis, maxW), style: ellipsisSt}}
	}
	limit := maxW - ew
	var out []styledRun
	pos := 0
	for _, r := range runs {
		g := uniseg.NewGraphemes(r.text)
		var sb strings.Builder
		for g.Next() {
			gw := max(1, g.Width())
			if pos+gw > limit {
				if sb.Len() > 0 {
					out = append(out, styledRun{text: sb.String(), style: r.style})
				}
				out = append(out, styledRun{text: ellipsis, style: ellipsisSt})
				return mergeStyledRuns(out)
			}
			sb.WriteString(g.Str())
			pos += gw
		}
		if sb.Len() > 0 {
			out = append(out, styledRun{text: sb.String(), style: r.style})
		}
	}
	return mergeStyledRuns(out)
}

type composerClusterPos struct {
	startRune int
	endRune   int
	colStart  int
	width     int
}

type composerVisualLine struct {
	text      string
	startRune int
	endRune   int // rune offset of end of this visual line (before any trailing '\n')
	clusters  []composerClusterPos
}

// wrapComposerLines wraps composer input on word boundaries while computing
// the exact visual (curRow, curCol) for the rune cursor in a single pass.
func wrapComposerLines(input []rune, cursor int, width int) (lines []string, curRow, curCol int) {
	vlines, curRow, curCol := wrapComposerVisualLines(input, cursor, width)
	lines = make([]string, len(vlines))
	for i, vl := range vlines {
		lines[i] = vl.text
	}
	return lines, curRow, curCol
}

func wrapComposerVisualLines(input []rune, cursor int, width int) (vlines []composerVisualLine, curRow, curCol int) {
	if cursor < 0 {
		cursor = 0
	}
	if cursor > len(input) {
		cursor = len(input)
	}
	if width < 1 {
		width = 1
	}

	type runeCluster struct {
		text      string
		width     int
		startRune int
		endRune   int
		space     bool
		newline   bool
	}
	var clusters []runeCluster
	raw := string(input)
	g := uniseg.NewGraphemes(raw)
	runeIdx := 0
	for g.Next() {
		gs := g.Str()
		rc := len([]rune(gs))
		if gs == "\n" || gs == "\r\n" {
			clusters = append(clusters, runeCluster{startRune: runeIdx, endRune: runeIdx + rc, newline: true})
			runeIdx += rc
			continue
		}
		disp := gs
		if disp == "\t" {
			disp = "  "
		}
		gw := max(1, displayWidth(disp))
		clusters = append(clusters, runeCluster{
			text:      disp,
			width:     gw,
			startRune: runeIdx,
			endRune:   runeIdx + rc,
			space:     isSpaceGrapheme(gs),
		})
		runeIdx += rc
	}

	// Group non-space Latin clusters into word tokens so words wrap cleanly
	// without losing any rune offsets (including trailing spaces).
	type compToken struct {
		clusters []runeCluster
		width    int
		space    bool
		newline  bool
	}
	var tokens []compToken
	var word []runeCluster
	wordW := 0
	flushWord := func() {
		if len(word) > 0 {
			tokens = append(tokens, compToken{clusters: word, width: wordW})
			word = nil
			wordW = 0
		}
	}
	for _, cl := range clusters {
		if cl.newline {
			flushWord()
			tokens = append(tokens, compToken{clusters: []runeCluster{cl}, newline: true})
			continue
		}
		if cl.space {
			flushWord()
			tokens = append(tokens, compToken{clusters: []runeCluster{cl}, width: cl.width, space: true})
			continue
		}
		if cl.width >= 2 {
			flushWord()
			tokens = append(tokens, compToken{clusters: []runeCluster{cl}, width: cl.width})
			continue
		}
		word = append(word, cl)
		wordW += cl.width
	}
	flushWord()

	var curLine strings.Builder
	var curClusters []composerClusterPos
	curStartRune := 0
	curEndRune := 0
	curW := 0
	row := 0
	foundCursor := false
	matchCluster := func(cl runeCluster) {
		if !foundCursor && cursor >= cl.startRune && cursor < cl.endRune {
			curRow = row
			curCol = curW
			foundCursor = true
		}
	}
	commitLine := func(nextStartRune int) {
		vlines = append(vlines, composerVisualLine{
			text:      curLine.String(),
			startRune: curStartRune,
			endRune:   curEndRune,
			clusters:  curClusters,
		})
		curLine.Reset()
		curClusters = nil
		curStartRune = nextStartRune
		curEndRune = nextStartRune
		curW = 0
		row++
	}

	for _, tok := range tokens {
		if tok.newline {
			cl := tok.clusters[0]
			matchCluster(cl)
			curEndRune = cl.startRune
			commitLine(cl.endRune)
			continue
		}
		if !tok.space && curW > 0 && curW+tok.width > width {
			commitLine(tok.clusters[0].startRune)
		}
		for _, cl := range tok.clusters {
			if curW > 0 && curW+cl.width > width {
				commitLine(cl.startRune)
			}
			matchCluster(cl)
			curClusters = append(curClusters, composerClusterPos{
				startRune: cl.startRune,
				endRune:   cl.endRune,
				colStart:  curW,
				width:     cl.width,
			})
			curLine.WriteString(cl.text)
			curEndRune = cl.endRune
			curW += cl.width
		}
	}
	vlines = append(vlines, composerVisualLine{
		text:      curLine.String(),
		startRune: curStartRune,
		endRune:   curEndRune,
		clusters:  curClusters,
	})
	if !foundCursor {
		curRow = row
		curCol = curW
	}
	return vlines, curRow, min(width, curCol)
}

// prevGraphemeBoundary returns the rune index of the grapheme cluster start
// immediately preceding cursor in runes.
func prevGraphemeBoundary(runes []rune, cursor int) int {
	if cursor <= 0 {
		return 0
	}
	if cursor > len(runes) {
		cursor = len(runes)
	}
	g := uniseg.NewGraphemes(string(runes))
	pos := 0
	prev := 0
	for g.Next() {
		next := pos + len([]rune(g.Str()))
		if next >= cursor {
			return pos
		}
		prev = next
		pos = next
	}
	return prev
}

// nextGraphemeBoundary returns the rune index of the grapheme cluster end
// immediately following cursor in runes.
func nextGraphemeBoundary(runes []rune, cursor int) int {
	if cursor < 0 {
		cursor = 0
	}
	if cursor >= len(runes) {
		return len(runes)
	}
	g := uniseg.NewGraphemes(string(runes))
	pos := 0
	for g.Next() {
		next := pos + len([]rune(g.Str()))
		if next > cursor {
			return next
		}
		pos = next
	}
	return len(runes)
}

// snapGraphemeBoundary snaps cursor to the start of the grapheme cluster
// containing it (or len(runes) if at/past the end).
func snapGraphemeBoundary(runes []rune, cursor int) int {
	if cursor <= 0 {
		return 0
	}
	if cursor >= len(runes) {
		return len(runes)
	}
	g := uniseg.NewGraphemes(string(runes))
	pos := 0
	for g.Next() {
		next := pos + len([]rune(g.Str()))
		if cursor < next {
			return pos
		}
		pos = next
	}
	return len(runes)
}

func spinnerGlyph(frame int, ascii bool) string {
	if ascii {
		frames := []string{"-", "\\", "|", "/"}
		return frames[frame%len(frames)]
	}
	frames := []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
	return frames[frame%len(frames)]
}

func tiledBody(r core.Rect) core.Rect {
	return core.Rect{X: r.X + 1, Y: r.Y + 1, W: max(0, r.W-2), H: max(0, r.H-1)}
}
