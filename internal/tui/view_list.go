package tui

import (
	"slices"
	"strings"

	"dodo/internal/core"

	"codeberg.org/tslocum/cview"
	"github.com/gdamore/tcell/v3"
)

// Cache visible text only. Actions, matches and styles always come from the
// current modal, even if an asynchronous refresh keeps the same labels.
type listText struct {
	label, detail, badge string
	section              bool
}
type viewList struct {
	table          viewTable
	source, fitted []listText
	width          int
	ascii, details bool
}

func (v *viewList) layout(a *App, items []ModalItem, width int) {
	same := v.width == width && v.ascii == a.ascii && len(v.source) == len(items)
	if same {
		for i, it := range items {
			if v.source[i] != (listText{it.Label, it.Detail, it.Badge, it.Section}) {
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
	v.fitted = v.fitted[:0]
	label, badge := 0, 0
	hasDetail := false
	for _, it := range items {
		v.source = append(v.source, listText{it.Label, it.Detail, it.Badge, it.Section})
		if it.Section {
			v.fitted = append(v.fitted, listText{label: a.cleanASCII(it.Label), section: true})
			continue
		}
		row := listText{label: a.cleanASCII(it.Label), detail: a.cleanASCII(it.Detail), badge: a.cleanASCII(it.Badge)}
		v.fitted = append(v.fitted, row)
		label = max(label, displayWidth(row.label))
		badge = max(badge, displayWidth(row.badge))
		hasDetail = hasDetail || row.detail != ""
	}
	// The right-aligned column includes one padding cell and a separator.
	badge = min(badge, width/2, max(0, width-6))
	available := max(1, width-2-badge)
	v.details = hasDetail && available >= 32 && available-label >= 10
	detail := 0
	if v.details {
		detail = available - label - 1
	} else {
		label = available
	}
	for i, row := range v.fitted {
		if row.section {
			continue
		}
		v.fitted[i] = listText{label: a.fit(row.label, label), detail: a.fit(row.detail, detail), badge: a.fit(row.badge, badge)}
	}
}

func (a *App) badgeToneStyle(base tcell.Style, tone badgeTone) tcell.Style {
	switch tone {
	case toneMuted:
		return base.Foreground(a.palette.Muted)
	case toneInfo:
		return base.Foreground(a.palette.Info).Bold(true)
	case toneSuccess:
		return base.Foreground(a.palette.Success).Bold(true)
	case toneWarning:
		return base.Foreground(a.palette.Warning).Bold(true)
	case toneDanger:
		return base.Foreground(a.palette.Danger).Bold(true)
	case toneAccent:
		return base.Foreground(a.palette.Accent)
	default:
		return base.Foreground(a.palette.Accent)
	}
}

func (a *App) drawModalList(m *Modal) {
	r := m.itemRect
	if r.H <= 0 || r.W <= 0 || a.screen == nil {
		return
	}
	items := m.Visible[m.firstItem : m.firstItem+r.H]
	for _, it := range items {
		if len(it.buttons) > 0 {
			a.drawModalActionRows(m, items)
			return
		}
	}
	v := &m.list
	// Keep the marker outside the text columns to avoid moving search matches.
	if r.W >= 5 {
		r.X += 2
		r.W -= 2
	}
	v.layout(a, items, r.W)
	t := &v.table
	cols := 2
	if v.details {
		cols++
	}
	t.begin(cols)
	for i, row := range v.fitted {
		it := items[i]
		expand := 1
		if v.details {
			expand = 0
		}
		if it.Section {
			t.add("", a.styles.Raised, cview.AlignLeft, expand)
			if v.details {
				t.add("", a.styles.Raised, cview.AlignLeft, 1)
			}
			t.add("", a.styles.Raised, cview.AlignRight, 0)
			continue
		}
		selected := m.firstItem+i == m.Selected
		st := a.styles.Raised
		if selected {
			st = a.styles.Selection.Bold(true)
		} else if it.Active {
			st = st.Foreground(a.palette.Accent).Bold(true)
		}
		if r.X > m.itemRect.X {
			mark := " "
			if selected {
				mark = a.caretRight()
			}
			a.put(m.itemRect.X, r.Y+i, 2, mark+" ", st)
		}
		name := st
		if it.warning || (m.Confirm && m.firstItem+i == 0) {
			name = st.Foreground(a.palette.Warning).Bold(true)
		}
		t.add(row.label, name, cview.AlignLeft, expand)
		a.highlightLabel(t, m, i)
		if v.details {
			muted := st.Foreground(a.palette.Muted)
			if a.palette.NoColor {
				muted = st.Dim(true)
			}
			if selected {
				muted = st
			}
			t.add(row.detail, muted, cview.AlignLeft, 1)
		}
		badge := st.Foreground(a.palette.Accent)
		switch {
		case it.AgentState != "":
			_, badge = a.paneStatusBadge(it.AgentState, st)
		case it.BadgeTone != toneDefault:
			badge = a.badgeToneStyle(st, it.BadgeTone)
		case strings.EqualFold(it.Badge, "danger") || strings.EqualFold(it.Badge, "bypass"):
			badge = st.Foreground(a.palette.Warning).Bold(true)
		case it.Active || strings.EqualFold(it.Badge, "active"):
			badge = st.Foreground(a.palette.Success).Bold(true)
		}
		if a.palette.NoColor {
			badge = st.Bold(true)
		}
		t.add(row.badge, badge, cview.AlignRight, 0)
	}
	t.draw(a.screen, r)
	rule := "─"
	if a.ascii {
		rule = "-"
	}
	secSt := a.styles.Raised.Foreground(a.palette.Disabled)
	for i, it := range items {
		if !it.Section {
			continue
		}
		rowY := r.Y + i
		a.fill(core.Rect{X: m.itemRect.X, Y: rowY, W: m.itemRect.W, H: 1}, a.styles.Raised)
		if m.itemRect.W < 4 {
			continue
		}
		prefix := rule + " " + a.fit(a.cleanASCII(it.Label), max(1, m.itemRect.W-4)) + " "
		pw := a.put(m.itemRect.X, rowY, m.itemRect.W, prefix, secSt)
		if rem := m.itemRect.W - pw; rem > 0 {
			a.putRepeat(m.itemRect.X+pw, rowY, rem, rule, secSt)
		}
	}
}

type viewTree struct {
	table           viewTable
	rows            []core.TreeRow
	width           int
	ascii, filtered bool
}

func (a *App) drawTreeRows(v *viewTree, r core.Rect, rows []core.TreeRow, selected int, filtered bool) {
	if r.W <= 0 || len(rows) == 0 {
		return
	}
	t := &v.table
	if r.W != v.width || a.ascii != v.ascii || v.filtered != filtered || !slices.Equal(rows, v.rows) {
		v.width, v.ascii, v.filtered = r.W, a.ascii, filtered
		v.rows = append(v.rows[:0], rows...)
		t.begin(1)
		for _, ent := range rows {
			icon := "·"
			if a.ascii {
				icon = "-"
			}
			if ent.Dir {
				icon = a.caretRight()
				if ent.Expanded {
					icon = a.caretDown()
				}
			}
			// Bound indentation before allocating it, preserving room for the basename.
			indent := min(max(ent.Depth, 0), max(0, (r.W-14)/2))
			prefix := " " + strings.Repeat("  ", indent) + icon + " "
			if r.W < 7 {
				prefix = ""
			}
			width := max(1, r.W-displayWidth(prefix)-1)
			name := ent.Name
			if filtered {
				name = a.fitFilePath(name, width)
			} else {
				name = a.fit(name, width)
			}
			t.add(prefix+name, tcell.StyleDefault, cview.AlignLeft, 1)
		}
	}
	for i, ent := range rows {
		st := a.styles.Surface.Foreground(a.palette.FG)
		if ent.Dir {
			st = st.Foreground(a.palette.Info).Bold(true)
		}
		if i == selected {
			st = a.styles.Selection.Bold(true)
		}
		t.cells[i].style = st
	}
	t.draw(a.screen, r)
}

type modalButton struct {
	label  string
	action func()
	danger bool
	rect   core.Rect
}

// Narrow screens retain the full action menu on Enter or a row click.
func (a *App) drawModalActionRows(m *Modal, items []ModalItem) {
	r := m.itemRect
	for i, it := range items {
		y := r.Y + i
		st := a.styles.Raised
		if m.firstItem+i == m.Selected {
			st = a.styles.Selection.Bold(true)
		}
		a.fill(core.Rect{X: r.X, Y: y, W: r.W, H: 1}, st)
		end := r.X + r.W
		width := 0
		for k := range it.buttons {
			it.buttons[k].rect = core.Rect{}
			width += displayWidth(it.buttons[k].label) + 3
		}
		if width+26 <= r.W {
			for k := len(it.buttons) - 1; k >= 0; k-- {
				b := &it.buttons[k]
				label := " " + b.label + " "
				w := displayWidth(label)
				end -= w
				bs := a.styles.Base.Foreground(a.palette.Accent)
				if b.danger {
					bs = bs.Foreground(a.palette.Danger)
				}
				a.put(end, y, w, label, bs)
				b.rect = core.Rect{X: end, Y: y, W: w, H: 1}
				end--
			}
		}
		x := r.X + 1
		if bw := displayWidth(it.Badge); bw > 0 && end-x >= bw+10 {
			end -= bw + 1
			a.put(end, y, bw, it.Badge, st.Foreground(a.palette.Info))
		}
		w := min(20, end-x-1)
		a.put(x, y, w, a.fit(it.Label, w), st.Bold(true))
		x += w + 1
		if end-x >= 4 {
			a.put(x, y, end-x-1, a.fit(a.cleanASCII(it.Detail), end-x-1), st.Foreground(a.palette.Muted))
		}
	}
}
