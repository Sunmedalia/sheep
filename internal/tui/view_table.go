package tui

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"dodo/internal/core"

	"codeberg.org/tslocum/cview"
	"github.com/gdamore/tcell/v3"
)

// Dodo owns focus, scrolling and hit testing. cview only lays out the visible rows.
type viewTable struct {
	table    *cview.Table
	cells    []viewCell
	cols     int
	last     []viewCell
	lastCols int
	glyphs   []tableGlyph
	buffer   tableBuffer
}

// Store positions separately from styles: moving selection or changing
// themes must not force cview to measure and draw every cell again.
type tableGlyph struct {
	x, y, cell int
	start, end int
	text       string
}

type viewCell struct {
	text          string
	style         tcell.Style
	align, expand int
	matches       []int
	highlight     tcell.Style
}

func sameLayout(a, b viewCell) bool {
	return a.text == b.text && a.align == b.align && a.expand == b.expand
}

func (v *viewTable) begin(cols int) {
	v.cols = cols
	v.cells = v.cells[:0]
}

func (v *viewTable) add(text string, st tcell.Style, align, expand int) {
	v.cells = append(v.cells, viewCell{text: text, style: st, align: align, expand: expand})
}

// Matches are rune indices into the label. Apply them when replaying the
// layout so wide glyphs are written once and never cross a column boundary.
func (a *App) highlightLabel(t *viewTable, m *Modal, row int) {
	idx := m.firstItem + row
	if idx >= len(m.visibleMatches) || len(m.visibleMatches[idx]) == 0 {
		return
	}
	c := &t.cells[len(t.cells)-1]
	c.matches = m.visibleMatches[idx]
	c.highlight = c.style.Foreground(a.palette.Accent).Bold(true)
	if a.palette.NoColor {
		c.highlight = c.highlight.Underline(true)
	}
}

// cview.Table.Draw only needs cell access. Keep its drawing local so that
// the daemon mirror and standalone screen consume the same cached frame.
type tableBuffer struct {
	tcell.Screen
	cells tcell.CellBuffer
}

func (b *tableBuffer) Size() (int, int) { return b.cells.Size() }
func (b *tableBuffer) Put(x, y int, str string, st tcell.Style) (string, int) {
	return b.cells.Put(x, y, str, st)
}
func (b *tableBuffer) Get(x, y int) (string, tcell.Style, int) { return b.cells.Get(x, y) }

func (v *viewTable) draw(screen renderSurface, r core.Rect) {
	if r.W <= 0 || r.H <= 0 || screen == nil {
		return
	}
	w, h := v.buffer.Size()
	// Filtering changes the row count on most keystrokes. Retain spare
	// rows until the viewport width changes, but draw only the active rows.
	if w != r.W || h < r.H || v.lastCols != v.cols || !slices.EqualFunc(v.cells, v.last, sameLayout) {
		if w != r.W || h < r.H {
			v.buffer.cells.Resize(r.W, r.H)
		}
		v.last = append(v.last[:0], v.cells...)
		v.lastCols = v.cols
		v.render(r.W, r.H)
	}
	// All cells in a row share the selection background. Fill it in one
	// operation, including gaps between columns and reverse-video padding.
	for y := 0; y < r.H; y++ {
		screen.FillArea(r.X, r.Y+y, r.W, 1, ' ', v.cells[y*v.cols].style)
	}
	for _, g := range v.glyphs {
		c := &v.cells[g.cell]
		st := c.style
		if len(c.matches) > 0 {
			pos, _ := slices.BinarySearch(c.matches, g.start)
			if pos < len(c.matches) && c.matches[pos] < g.end {
				st = c.highlight
			}
		}
		screen.Put(r.X+g.x, r.Y+g.y, g.text, st)
	}
}

func (v *viewTable) render(w, h int) {
	if v.table == nil {
		v.table = cview.NewTable()
		v.table.SetScrollBarVisibility(cview.ScrollBarNever)
		v.table.SetBackgroundTransparent(true)
	}
	t := v.table
	reuse := t.GetColumnCount() == v.cols && t.GetRowCount() == h
	if !reuse {
		t.Clear()
	}
	t.SetRect(0, 0, w, h)
	v.buffer.cells.FillArea(0, 0, w, h, ' ', tcell.StyleDefault)
	for i, c := range v.cells {
		text := c.text
		if strings.IndexFunc(text, unicode.IsControl) >= 0 {
			text = sanitizeSingleLinePaste(text)
		}
		if c.align == cview.AlignRight && text != "" {
			text = " " + text
		}
		if strings.Contains(text, "[") {
			text = cview.Escape(text)
		}
		row, col := i/v.cols, i%v.cols
		var cell *cview.TableCell
		if reuse {
			cell = t.GetCell(row, col)
			cell.SetText(text)
		} else {
			cell = cview.NewTableCell(text)
			t.SetCell(row, col, cell)
		}
		cell.SetStyle(tcell.StyleDefault)
		cell.SetAlign(c.align)
		cell.SetExpansion(c.expand)
	}
	t.Draw(&v.buffer)
	v.glyphs = v.glyphs[:0]
	for i := range v.cells {
		x, y, width := t.GetCell(i/v.cols, i%v.cols).GetLastPosition()
		offset := 0
		for end := min(w, x+width); x < end; {
			text, _, step := v.buffer.Get(x, y)
			next := offset + utf8.RuneCountInString(text)
			if text != " " {
				v.glyphs = append(v.glyphs, tableGlyph{x, y, i, offset, next, text})
			}
			offset = next
			x += max(1, step)
		}
	}
}

type settingText struct{ id, label, detail, badge, source string }

type viewSettings struct {
	viewTable
	source []settingText
	width  int
	ascii  bool
}

func (v *viewSettings) layout(a *App, rows []configItem, width int) {
	if v.width == width && v.ascii == a.ascii && len(rows) == len(v.source) {
		same := true
		for i, it := range rows {
			if v.source[i] != (settingText{it.id, it.label, it.detail, it.badge, it.sourceTag}) {
				same = false
				break
			}
		}
		if same {
			return
		}
	}
	v.width, v.ascii = width, a.ascii
	v.source = v.source[:0]
	// Cap the value column at half the row and reserve a two-cell gap before it.
	values := 0
	for _, it := range rows {
		values = max(values, displayWidth(it.sourceTag)+1+displayWidth(it.badge))
	}
	values = min(values, width/2, max(0, width-7))
	label := max(1, width-values-6)
	detail := 0
	if label >= 36 {
		detail = label / 2
		label -= detail + 1
	}
	t := &v.viewTable
	cols := 3
	if detail > 0 {
		cols++
	}
	t.begin(cols)
	for _, it := range rows {
		v.source = append(v.source, settingText{it.id, it.label, it.detail, it.badge, it.sourceTag})
		st := tcell.StyleDefault
		t.add("  ", st, cview.AlignLeft, 0)
		name := a.cleanASCII(it.label)
		if detail > 0 {
			t.add(a.fit(name, label), st, cview.AlignLeft, 1)
			t.add(a.fit(a.cleanASCII(it.detail), detail), st, cview.AlignLeft, 1)
		} else {
			// Keep the root navigation compact when there is no detail column.
			rootItem := strings.HasPrefix(it.id, "page.") || it.id == "action.reload"
			if !rootItem && it.detail != "" && label-displayWidth(name) >= 7 {
				name += a.dotSep() + a.cleanASCII(it.detail)
			}
			t.add(a.fit(name, label), st, cview.AlignLeft, 1)
		}
		val := it.badge
		if it.sourceTag != "" && displayWidth(it.sourceTag+" "+val) <= values {
			val = strings.TrimSpace(it.sourceTag + " " + val)
		}
		t.add(a.fit(a.cleanASCII(val), values), st, cview.AlignRight, 0)
	}
}

func (a *App) drawSettingsTable(v *configPaneView, rows []configItem, selected int) {
	r := v.listRect
	r.H = len(rows)
	v.table.layout(a, rows, r.W)
	t := &v.table.viewTable
	for i, it := range rows {
		st := a.styles.Base
		color := a.palette.Accent
		if i == selected {
			st = a.styles.Selection.Bold(true)
		} else if it.modified {
			color = a.palette.Info
		}
		cells := t.cells[i*t.cols : (i+1)*t.cols]
		cells[0].style = st.Foreground(color)
		cells[1].style = st
		if t.cols == 4 {
			cells[2].style = st.Foreground(a.palette.Muted)
		}
		badge := st.Foreground(a.palette.Muted)
		switch it.badgeStyle {
		case "accent":
			badge = st.Foreground(a.palette.Accent).Bold(true)
		case "success":
			badge = st.Foreground(a.palette.Success).Bold(true)
		case "warning":
			badge = st.Foreground(a.palette.Warning).Bold(true)
		}
		cells[t.cols-1].style = badge
	}
	t.draw(a.screen, r)
	if r.W < 2 || a.screen == nil {
		return
	}
	for i, it := range rows {
		mark := "•"
		if a.ascii {
			mark = "*"
		}
		if i == selected {
			mark = a.caretRight()
		} else if !it.modified {
			continue
		}
		a.screen.Put(r.X+1, r.Y+i, mark, t.cells[i*t.cols].style)
	}
}

func (a *App) taskStatusStyle(st tcell.Style, status string) tcell.Style {
	if a.palette.NoColor {
		return st.Bold(true)
	}
	switch status {
	case "succeeded", "done":
		return st.Foreground(a.palette.Success)
	case "pending", "blocked", "waiting":
		return st.Foreground(a.palette.Warning)
	case "failed", "cancelled":
		return st.Foreground(a.palette.Danger)
	default:
		return st.Foreground(a.palette.Accent)
	}
}

func (a *App) drawTaskTable(m *Modal) {
	r := m.itemRect
	if r.W <= 0 || r.H <= 0 {
		return
	}
	// Use the spacer below the filter as a header, outside the clickable rows.
	r.Y--
	r.H++
	t := m.taskTable
	agent, timeCol := r.W >= 48, r.W >= 68
	statusW := min(11, r.W/3)
	titleW := max(1, r.W-statusW-1)
	cols := 2
	if agent {
		cols++
		titleW -= 15
	}
	if timeCol {
		cols++
		titleW -= 13
	}
	t.begin(cols)
	header := a.styles.Raised.Foreground(a.palette.Muted).Bold(true)
	t.add("Task", header, cview.AlignLeft, 1)
	if agent {
		t.add("Agent", header, cview.AlignLeft, 0)
	}
	t.add("Status", header, cview.AlignLeft, 0)
	if timeCol {
		t.add("Time", header, cview.AlignRight, 0)
	}
	items := m.Visible[m.firstItem : m.firstItem+m.itemRect.H]
	for row, it := range items {
		st := a.styles.Raised
		if m.firstItem+row == m.Selected {
			st = a.styles.Selection.Bold(true)
		}
		if it.Value == "" {
			st = st.Bold(true)
		}
		label := it.Label
		if it.task.reason != "" {
			label += a.dotSep() + it.task.reason
		}
		t.add(a.fit(a.cleanASCII(label), titleW), st, cview.AlignLeft, 1)
		a.highlightLabel(t, m, row)
		if agent {
			t.add(a.fit(a.cleanASCII(it.task.agent), 14), st.Foreground(a.palette.Muted), cview.AlignLeft, 0)
		}
		t.add(a.fit(it.Badge, statusW), a.taskStatusStyle(st, it.Badge), cview.AlignLeft, 0)
		if timeCol {
			t.add(a.fit(it.task.elapsed, 11), st, cview.AlignRight, 0)
		}
	}
	t.draw(a.screen, r)
}
