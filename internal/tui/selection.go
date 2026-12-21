package tui

import (
	"strings"
	"time"
	"unicode"

	"dodo/internal/core"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/rivo/uniseg"
)

const doubleClickWindow = 400 * time.Millisecond

type textSelection struct {
	pending       bool
	active        bool
	dragging      bool
	clientID      uint64
	paneID        int
	paneKind      core.PaneKind
	clipRect      core.Rect
	anchorX       int
	anchorY       int
	focusX        int
	focusY        int
	deferredClick func()

	// Logical transcript selection (Agent pane) so dragging past top/bottom
	// edges scrolls smoothly and copies off-screen text accurately.
	logical    bool
	anchorLine int
	anchorCol  int
	focusLine  int
	focusCol   int
	dragLastX  int
	dragLastY  int

	lastClickAt time.Time
	lastClickX  int
	lastClickY  int
	clickCount  int
}

func (s *textSelection) ordered() (sx, sy, ex, ey int) {
	if s.anchorY < s.focusY || (s.anchorY == s.focusY && s.anchorX <= s.focusX) {
		return s.anchorX, s.anchorY, s.focusX, s.focusY
	}
	return s.focusX, s.focusY, s.anchorX, s.anchorY
}

func (s *textSelection) orderedLogical() (sLine, sCol, eLine, eCol int) {
	if s.anchorLine < s.focusLine || (s.anchorLine == s.focusLine && s.anchorCol <= s.focusCol) {
		return s.anchorLine, s.anchorCol, s.focusLine, s.focusCol
	}
	return s.focusLine, s.focusCol, s.anchorLine, s.anchorCol
}

func (a *App) clearSelection() {
	a.sel.pending = false
	a.sel.active = false
	a.sel.dragging = false
	a.sel.logical = false
	a.sel.deferredClick = nil
}

func (a *App) paneContentRect(p *core.Pane) core.Rect {
	if p == nil {
		return core.Rect{}
	}
	pr := a.paneRect(p)
	if pr.W <= 2 || pr.H <= 2 {
		return core.Rect{}
	}
	if r := a.paneContentRects[p.ID]; r.W > 0 && r.H > 0 {
		return r
	}
	if p.Kind == core.PaneTerminal && !a.viewOverride {
		if p.BodyRect.W > 0 && p.BodyRect.H > 0 {
			return p.BodyRect
		}
		if tv := a.termViews[p.ID]; tv != nil && tv.contentRect.W > 0 && tv.contentRect.H > 0 {
			return tv.contentRect
		}
	}
	return tiledBody(pr)
}

func clampToRect(x, y int, r core.Rect) (int, int) {
	if r.W <= 0 || r.H <= 0 {
		return x, y
	}
	if x < r.X {
		x = r.X
	} else if x >= r.X+r.W {
		x = r.X + r.W - 1
	}
	if y < r.Y {
		y = r.Y
	} else if y >= r.Y+r.H {
		y = r.Y + r.H - 1
	}
	return x, y
}

func isWordCell(s string) bool {
	if s == "" || s == " " {
		return false
	}
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-' || r == '.' || r == '/' {
			return true
		}
	}
	return false
}

func alignWideStart(scr renderSurface, minX, x, y int) int {
	if scr != nil && x > minX {
		if _, _, prevW := scr.Get(x-1, y); prevW == 2 {
			return x - 1
		}
	}
	return x
}

func (a *App) beginPendingSelection(x, y int, p *core.Pane, clipRect core.Rect, deferredClick func()) {
	now := time.Now()
	if deferredClick == nil && now.Sub(a.sel.lastClickAt) <= doubleClickWindow && a.sel.lastClickX == x && a.sel.lastClickY == y && a.sel.paneID == p.ID {
		a.sel.clickCount++
		if a.sel.clickCount > 3 {
			a.sel.clickCount = 1
		}
	} else {
		a.sel.clickCount = 1
	}
	a.sel.lastClickAt = now
	a.sel.lastClickX = x
	a.sel.lastClickY = y

	a.sel.pending = true
	a.sel.active = false
	a.sel.dragging = false
	a.sel.logical = false
	a.sel.clientID = a.activeClientID
	a.sel.paneID = p.ID
	a.sel.paneKind = p.Kind
	a.sel.clipRect = clipRect
	a.sel.anchorX = x
	a.sel.anchorY = y
	a.sel.focusX = x
	a.sel.focusY = y
	a.sel.dragLastX = x
	a.sel.dragLastY = y
	a.sel.deferredClick = deferredClick

	if p.Kind == core.PaneAgent {
		if av := a.agentViews[p.ID]; av != nil && av.transcriptRect.Contains(x, y) && len(av.transcriptLines) > 0 {
			a.sel.clipRect = av.transcriptRect
			clipRect = av.transcriptRect
			line := max(0, min(len(av.transcriptLines)-1, av.lastStart+(y-clipRect.Y)))
			col := max(0, x-clipRect.X)
			a.sel.logical = true
			a.sel.anchorLine = line
			a.sel.anchorCol = col
			a.sel.focusLine = line
			a.sel.focusCol = col
		}
	}

	// Double-click selects word; triple-click selects full visual line inside clipRect.
	// Skip multi-click hijacking when this coordinate belongs to an interactive click
	// target (buttons, tabs, tree rows, collapsible headers, etc.) so rapid clicks work.
	if deferredClick == nil {
		if a.sel.clickCount == 2 && a.screen != nil {
			lx := alignWideStart(a.screen, clipRect.X, x, y)
			rx := lx
			cellStr, _, cellW := a.screen.Get(lx, y)
			if cellW > 1 && rx+cellW-1 < clipRect.X+clipRect.W {
				rx += cellW - 1
			}
			if isWordCell(cellStr) {
				for lx > clipRect.X {
					probe := alignWideStart(a.screen, clipRect.X, lx-1, y)
					prev, _, _ := a.screen.Get(probe, y)
					if !isWordCell(prev) {
						break
					}
					lx = probe
				}
				for rx+1 < clipRect.X+clipRect.W {
					next, _, nw := a.screen.Get(rx+1, y)
					if !isWordCell(next) {
						break
					}
					if nw <= 0 {
						nw = 1
					}
					rx += nw
					if rx >= clipRect.X+clipRect.W {
						rx = clipRect.X + clipRect.W - 1
						break
					}
				}
			}
			a.sel.anchorX, a.sel.anchorY = lx, y
			a.sel.focusX, a.sel.focusY = rx, y
			if a.sel.logical {
				a.sel.anchorCol = max(0, lx-clipRect.X)
				a.sel.focusCol = max(0, rx-clipRect.X)
			}
			a.sel.active = true
			a.sel.dragging = true
			a.sel.deferredClick = nil
		} else if a.sel.clickCount == 3 {
			a.sel.anchorX, a.sel.anchorY = clipRect.X, y
			a.sel.focusX, a.sel.focusY = clipRect.X+clipRect.W-1, y
			if a.sel.logical {
				a.sel.anchorCol = 0
				a.sel.focusCol = max(0, clipRect.W-1)
			}
			a.sel.active = true
			a.sel.dragging = true
			a.sel.deferredClick = nil
		}
	}
}

func (a *App) hasEdgeAutoScroll() bool {
	if !a.sel.dragging || !a.sel.logical {
		return false
	}
	r := a.sel.clipRect
	return a.sel.dragLastY < r.Y || a.sel.dragLastY >= r.Y+r.H
}

func (a *App) syncLogicalSelectionFocus(v *agentPaneView, cx, cy int) {
	if v == nil || len(v.transcriptLines) == 0 {
		return
	}
	maxScroll := max(0, len(v.transcriptLines)-v.lastViewportH)
	if v.scrollLines > maxScroll {
		v.scrollLines = maxScroll
	}
	if v.scrollLines < 0 {
		v.scrollLines = 0
	}
	start := max(0, len(v.transcriptLines)-v.lastViewportH-v.scrollLines)
	v.lastStart = start
	line := max(0, min(len(v.transcriptLines)-1, start+(cy-a.sel.clipRect.Y)))
	a.sel.focusLine = line
	a.sel.focusCol = max(0, cx-a.sel.clipRect.X)
}

func (a *App) tickDragAutoScroll() bool {
	if !a.hasEdgeAutoScroll() {
		return false
	}
	v := a.agentViews[a.sel.paneID]
	if v == nil || len(v.transcriptLines) <= v.lastViewportH {
		return false
	}
	if v.transcriptRect.W > 0 && v.transcriptRect.H > 0 {
		a.sel.clipRect = v.transcriptRect
	}
	r := a.sel.clipRect
	prevScroll := v.scrollLines
	prevLine := a.sel.focusLine
	maxScroll := max(0, len(v.transcriptLines)-v.lastViewportH)
	if a.sel.dragLastY < r.Y {
		step := max(1, min(3, r.Y-a.sel.dragLastY))
		v.scrollLines = min(maxScroll, v.scrollLines+step)
	} else if a.sel.dragLastY >= r.Y+r.H {
		step := max(1, min(3, a.sel.dragLastY-(r.Y+r.H-1)))
		v.scrollLines = max(0, v.scrollLines-step)
	}
	cx, cy := clampToRect(a.sel.dragLastX, a.sel.dragLastY, r)
	a.syncLogicalSelectionFocus(v, cx, cy)
	return v.scrollLines != prevScroll || a.sel.focusLine != prevLine
}

func (a *App) updateDragSelection(x, y int) {
	if !a.sel.pending && !a.sel.dragging {
		return
	}
	a.sel.dragLastX = x
	a.sel.dragLastY = y
	if a.sel.logical {
		if v := a.agentViews[a.sel.paneID]; v != nil && v.transcriptRect.W > 0 && v.transcriptRect.H > 0 {
			a.sel.clipRect = v.transcriptRect
		}
	}
	cx, cy := clampToRect(x, y, a.sel.clipRect)
	if !a.sel.dragging && cx == a.sel.anchorX && cy == a.sel.anchorY && y >= a.sel.clipRect.Y && y < a.sel.clipRect.Y+a.sel.clipRect.H {
		return
	}
	a.sel.dragging = true
	a.sel.active = true
	a.sel.deferredClick = nil
	a.sel.focusX = cx
	a.sel.focusY = cy
	if a.sel.logical {
		if v := a.agentViews[a.sel.paneID]; v != nil && len(v.transcriptLines) > 0 {
			maxScroll := max(0, len(v.transcriptLines)-v.lastViewportH)
			if y < a.sel.clipRect.Y {
				step := max(1, min(3, a.sel.clipRect.Y-y))
				v.scrollLines = min(maxScroll, v.scrollLines+step)
			} else if y >= a.sel.clipRect.Y+a.sel.clipRect.H {
				step := max(1, min(3, y-(a.sel.clipRect.Y+a.sel.clipRect.H-1)))
				v.scrollLines = max(0, v.scrollLines-step)
			}
			a.syncLogicalSelectionFocus(v, cx, cy)
		}
	}
}

func (a *App) finishDragSelection() {
	wasDragging := a.sel.dragging
	deferred := a.sel.deferredClick
	a.sel.pending = false
	a.sel.dragging = false
	a.sel.deferredClick = nil

	if !wasDragging {
		a.sel.active = false
		if deferred != nil {
			deferred()
		}
		return
	}

	text := a.extractSelectionText()
	if text != "" {
		a.copyToClipboard(text, "selection")
	} else {
		a.sel.active = false
	}
}

func (a *App) extractSelectionText() string {
	if !a.sel.active || a.sel.clipRect.W <= 0 || a.sel.clipRect.H <= 0 {
		return ""
	}
	if a.sel.logical {
		if text, ok := a.extractLogicalTranscriptSelection(); ok {
			return text
		}
	}
	sx, sy, ex, ey := a.sel.ordered()
	if a.sel.paneKind == core.PaneTerminal {
		if text, ok := a.extractTerminalSelectionText(sx, sy, ex, ey); ok {
			return text
		}
	}
	return a.extractScreenSelectionText(sx, sy, ex, ey)
}

func sliceByDisplayCols(s string, startCol, endCol int) string {
	if endCol < startCol || s == "" {
		return ""
	}
	var sb strings.Builder
	g := uniseg.NewGraphemes(s)
	col := 0
	for g.Next() {
		gr := g.Str()
		w := g.Width()
		if w <= 0 {
			w = 1
		}
		if col+w-1 >= startCol && col <= endCol {
			sb.WriteString(gr)
		}
		col += w
		if col > endCol {
			break
		}
	}
	return sb.String()
}

func (a *App) extractLogicalTranscriptSelection() (string, bool) {
	v := a.agentViews[a.sel.paneID]
	if v == nil || len(v.transcriptLines) == 0 {
		return "", false
	}
	sLine, sCol, eLine, eCol := a.sel.orderedLogical()
	if sLine < 0 {
		sLine = 0
	}
	if eLine >= len(v.transcriptLines) {
		eLine = len(v.transcriptLines) - 1
	}
	if eLine < sLine {
		return "", false
	}
	out := make([]string, 0, eLine-sLine+1)
	for ln := sLine; ln <= eLine; ln++ {
		raw := v.transcriptLines[ln]
		c0 := 0
		c1 := max(0, a.sel.clipRect.W-1)
		if ln == sLine {
			c0 = max(0, sCol)
		}
		if ln == eLine {
			c1 = max(0, eCol)
		}
		out = append(out, strings.TrimRight(sliceByDisplayCols(raw, c0, c1), " "))
	}
	return strings.Join(out, "\n"), true
}

func (a *App) extractTerminalSelectionText(sx, sy, ex, ey int) (string, bool) {
	ws := a.mgr.ActiveWorkspace()
	if ws == nil {
		return "", false
	}
	p := ws.Panes[a.sel.paneID]
	if p == nil || p.Kind != core.PaneTerminal {
		return "", false
	}
	tab := p.ActiveTerminal()
	if tab == nil {
		return "", false
	}
	r := a.sel.clipRect

	tab.VTMu.Lock()
	defer tab.VTMu.Unlock()
	if tab.Session == nil || tab.Session.VT == nil {
		return "", false
	}
	sbLen := tab.Session.VT.ScrollbackLen()
	scroll := tab.Scroll
	if tab.Session.AltScreen {
		scroll = 0
		sbLen = 0
	} else if scroll > sbLen {
		scroll = sbLen
	}

	var out strings.Builder
	for y := sy; y <= ey; y++ {
		if y < r.Y || y >= r.Y+r.H {
			continue
		}
		startCol := 0
		endCol := r.W - 1
		if y == sy {
			startCol = max(0, sx-r.X)
		}
		if y == ey {
			endCol = min(r.W-1, ex-r.X)
		}
		rowIdx := y - r.Y

		cellAt := func(col int) *uv.Cell {
			if scroll > 0 {
				sbRow := sbLen - scroll + rowIdx
				if sbRow < sbLen {
					return tab.Session.VT.ScrollbackCellAt(col, sbRow)
				}
				return tab.Session.VT.CellAt(col, sbRow-sbLen)
			}
			return tab.Session.VT.CellAt(col, rowIdx)
		}

		if startCol > 0 {
			if c := cellAt(startCol); c != nil && c.Width == 0 {
				if prev := cellAt(startCol - 1); prev != nil && prev.Width == 2 {
					startCol--
				}
			}
		}

		var line strings.Builder
		lastNonBlankEnd := 0
		for col := startCol; col <= endCol; col++ {
			cell := cellAt(col)
			if cell == nil {
				line.WriteByte(' ')
				continue
			}
			if cell.Width == 0 {
				continue
			}
			ch := cell.Content
			if ch == "" {
				ch = " "
			}
			line.WriteString(ch)
			if strings.TrimSpace(ch) != "" {
				lastNonBlankEnd = col + max(1, cell.Width)
			}
		}

		// Soft-wrap heuristic: if this row continues to the right edge and is
		// followed by another selected row starting at col 0, join without '\n'.
		softWrapped := y < ey && endCol == r.W-1 && lastNonBlankEnd >= r.W
		rowStr := line.String()
		if !softWrapped {
			rowStr = strings.TrimRight(rowStr, " ")
		}
		out.WriteString(rowStr)
		if y < ey && !softWrapped {
			out.WriteByte('\n')
		}
	}
	return out.String(), true
}

func (a *App) extractScreenSelectionText(sx, sy, ex, ey int) string {
	if a.screen == nil {
		return ""
	}
	r := a.sel.clipRect
	lines := make([]string, 0, ey-sy+1)
	for y := sy; y <= ey; y++ {
		if y < r.Y || y >= r.Y+r.H {
			continue
		}
		colStart := r.X
		colEnd := r.X + r.W - 1
		if y == sy {
			colStart = max(r.X, sx)
		}
		if y == ey {
			colEnd = min(r.X+r.W-1, ex)
		}
		colStart = alignWideStart(a.screen, r.X, colStart, y)
		var sb strings.Builder
		for x := colStart; x <= colEnd; {
			str, _, w := a.screen.Get(x, y)
			if w <= 0 {
				w = 1
			}
			if str == "" {
				str = " "
			}
			sb.WriteString(str)
			x += w
		}
		lines = append(lines, strings.TrimRight(sb.String(), " "))
	}
	return strings.Join(lines, "\n")
}

func (a *App) drawSelectionOverlay() {
	if !a.sel.active || a.screen == nil {
		return
	}
	r := a.sel.clipRect
	if r.W <= 0 || r.H <= 0 {
		return
	}
	var sx, sy, ex, ey int
	if a.sel.logical {
		v := a.agentViews[a.sel.paneID]
		if v == nil || len(v.transcriptLines) == 0 {
			return
		}
		if v.transcriptRect.W > 0 && v.transcriptRect.H > 0 {
			r = v.transcriptRect
			a.sel.clipRect = r
		}
		sLine, sCol, eLine, eCol := a.sel.orderedLogical()
		visStart := v.lastStart
		visEnd := v.lastStart + r.H - 1
		if eLine < visStart || sLine > visEnd {
			return
		}
		if sLine < visStart {
			sy = r.Y
			sx = r.X
		} else {
			sy = r.Y + (sLine - visStart)
			sx = r.X + sCol
		}
		if eLine > visEnd {
			ey = r.Y + r.H - 1
			ex = r.X + r.W - 1
		} else {
			ey = r.Y + (eLine - visStart)
			ex = r.X + eCol
		}
	} else {
		sx, sy, ex, ey = a.sel.ordered()
	}
	for y := sy; y <= ey; y++ {
		if y < r.Y || y >= r.Y+r.H {
			continue
		}
		colStart := r.X
		colEnd := r.X + r.W - 1
		if y == sy {
			colStart = max(r.X, sx)
		}
		if y == ey {
			colEnd = min(r.X+r.W-1, ex)
		}
		colStart = alignWideStart(a.screen, r.X, colStart, y)
		for x := colStart; x <= colEnd; {
			str, st, w := a.screen.Get(x, y)
			if w <= 0 {
				w = 1
			}
			if str == "" {
				str = " "
			}
			selSt := st.Background(a.palette.Selection).Foreground(a.palette.FG)
			if a.styles.Selection.HasReverse() {
				selSt = st.Reverse(true)
			}
			a.screen.Put(x, y, str, selSt)
			x += w
		}
	}
}
