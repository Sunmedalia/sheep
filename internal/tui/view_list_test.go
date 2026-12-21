package tui

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"dodo/internal/core"
	"github.com/gdamore/tcell/v3"
)

func BenchmarkListFrame(b *testing.B) {
	for _, mode := range []string{"palette", "move", "search", "menu", "tree"} {
		b.Run(mode, func(b *testing.B) {
			a, _, _, _ := newTestApp(b, 120, 36)
			ws := a.mgr.ActiveWorkspace()
			p := ws.ActivePane()
			v := a.filesView(p.ID)
			r := core.Rect{X: 2, Y: 2, W: 36, H: 30}
			switch mode {
			case "tree":
				v.treeCacheValid = true
				v.treeCacheFC = core.NewFilesController(ws.Root, nil)
				v.treeCacheRev = v.treeCacheFC.TreeRev()
				v.treeCacheRows = make([]core.TreeRow, 2000)
				for i := range v.treeCacheRows {
					v.treeCacheRows[i].Name = "example_file.go"
					v.treeCacheRows[i].Depth = i % 5
				}
			case "menu":
				a.openWorkspaceContextMenu(r, ws.ID)
			default:
				a.openCommandPalette()
			}
			i := 0
			b.ReportAllocs()
			for b.Loop() {
				if mode == "tree" {
					a.clicks = a.clicks[:0]
					a.drawFilesTree(r, p.ID, v.treeCacheFC, v, true)
					continue
				}
				if mode == "move" {
					a.modal.Selected = i % 10
				}
				if mode == "search" {
					a.modal.Input = []string{"git", "git p"}[i%2]
					a.modal.refilter()
				}
				i++
				a.drawModal(120, 36)
			}
		})
	}
}

func TestViewListWidthsAndSelection(t *testing.T) {
	for _, w := range []int{40, 60, 80, 120, 160} {
		t.Run(fmt.Sprint(w), func(t *testing.T) {
			a, s, _, _ := newTestApp(t, w, 30)
			a.ascii = true
			m := &Modal{Filterable: true, Title: "Commands", Items: []ModalItem{
				{Label: "Build [red]", Detail: "Compile project", Badge: "Ctrl+B"},
				{Label: "Close Pane", Detail: "End session", Badge: "Esc", warning: true},
			}}
			a.openModal(m)
			a.Draw()
			line := func(i int) string { return strings.Split(screenText(s), "\n")[m.itemRect.Y+i] }
			if !strings.Contains(line(0), "> Build [red]") || !strings.Contains(line(0), "Ctrl+B") || !strings.Contains(line(1), "Esc") {
				t.Fatal(line(0), line(1))
			}
			if strings.Index(line(0), "Ctrl+B")+6 != strings.Index(line(1), "Esc")+3 {
				t.Fatal("unaligned shortcuts", line(0), line(1))
			}
			if strings.Contains(line(0), "Compile project") != (w >= 60) {
				t.Fatal(line(0))
			}
			a.HandleEvent(tcell.NewEventKey(tcell.KeyDown, "", tcell.ModNone))
			a.Draw()
			if !strings.Contains(line(1), "> Close Pane") || strings.Contains(line(0), "> Build") {
				t.Fatal(line(0), line(1))
			}
			x, y := m.itemRect.X+2, m.itemRect.Y+1
			a.palette.Warning = tcell.ColorYellow
			a.Draw()
			if _, st, _ := s.Get(x, y); st.GetForeground() != tcell.ColorYellow {
				t.Fatal("warning style stale")
			}
			m.Items[1].Label = "New action"
			m.refilter()
			a.Draw()
			if !strings.Contains(line(1), "New action") {
				t.Fatal(line(1))
			}
		})
	}
}

func TestViewListAnchoredScrollAndClick(t *testing.T) {
	a, s, _, _ := newTestApp(t, 80, 24)
	anchor := core.Rect{X: 72, Y: 22, W: 5, H: 1}
	m := &Modal{Title: "Actions", Dropdown: true, Anchor: &anchor, mouseSelect: true, Filterable: true}
	activated := -1
	for i := range 20 {
		m.Items = append(m.Items, ModalItem{Label: fmt.Sprintf("Option %02d", i), Action: func() { activated = i }})
	}
	a.openModal(m)
	m.Selected = 19
	a.Draw()
	if m.rect.Y+m.rect.H > anchor.Y || m.rect.X+m.rect.W > 80 || m.firstItem == 0 {
		t.Fatalf("bad dropdown placement %+v", m.rect)
	}
	x, y := m.itemRect.X+2, m.itemRect.Y
	if !strings.Contains(strings.Split(screenText(s), "\n")[y], fmt.Sprintf("Option %02d", m.firstItem)) {
		t.Fatal(screenText(s))
	}
	a.HandleEvent(tcell.NewEventMouse(x, y, tcell.ButtonPrimary, tcell.ModNone))
	if activated != m.firstItem {
		t.Fatalf("activated %d, want %d", activated, m.firstItem)
	}
}

func TestViewTreeWindowAndFilter(t *testing.T) {
	a, s, _, _ := newTestApp(t, 80, 24)
	a.ascii = true
	p := a.mgr.ActiveWorkspace().ActivePane()
	fc := core.NewFilesController(".", nil)
	v := a.filesView(p.ID)
	v.treeCacheFC = fc
	v.treeCacheValid = true
	v.treeCacheRows = make([]core.TreeRow, 2000)
	v.treeCacheRows[100].Name = "internal"
	v.treeCacheRows[100].Dir = true
	v.treeCacheRows[101].Name = "file.go"
	v.treeCacheRows[101].Depth = 500
	v.treeIdx = 0
	v.treeScroll = 100
	v.followTree = false
	r := core.Rect{X: 1, Y: 1, W: 24, H: 10}
	draw := func() string { a.drawFilesTree(r, p.ID, fc, v, true); return screenText(s) }
	text := draw()
	if !strings.Contains(text, "> internal") || !strings.Contains(text, "file.go") || v.treeScroll != 100 || len(v.tree.rows) != 9 || v.tree.table.table.GetRowCount() != 9 {
		t.Fatal(text)
	}
	v.treeCacheRows[100].Expanded = true
	if !strings.Contains(draw(), "v internal") {
		t.Fatal("stale directory marker")
	}
	v.treeCacheRows[100].Name = "a/b/c/d/e/f/g/h/i/j/k/target.go"
	v.treeCacheRows[100].Dir = false
	v.filter = "target"
	v.treeCacheFilter = v.filter
	if !strings.Contains(draw(), "/target.go") {
		t.Fatal(screenText(s))
	}
	v.followTree = true
	v.treeIdx = 0
	draw()
	if v.treeScroll != 0 {
		t.Fatal("keyboard selection did not resume scrolling")
	}
	if got := fitLabel("测试", 1); !utf8.ValidString(got) || displayWidth(got) != 1 {
		t.Fatalf("invalid truncation %q", got)
	}
}

func TestViewListFuzzyReuse(t *testing.T) {
	for _, query := range []string{"git p", "red", "测试", "abc", "s h"} {
		q := prepareFuzzyQuery(query)
		for _, target := range []string{"git push", "red [abc] 测试", strings.Repeat("x", 120) + "git push", "a/b/c", "sh", "gIt Pull", ""} {
			got := q.score(target, true)
			want := fuzzyScore(query, target, true)
			if got.matched != want.matched || got.score != want.score || !slices.Equal(got.indices, want.indices) {
				t.Fatalf("reused query %q target %q", query, target)
			}
			if got.matched && !q.possible(strings.Fields(target)...) {
				t.Fatalf("false negative %s %s", query, target)
			}
		}
	}
}

func TestViewListRefreshHighlightAndAction(t *testing.T) {
	a, s, _, _ := newTestApp(t, 100, 30)
	a.ascii = false
	a.palette.NoColor = false
	a.palette.Accent = tcell.ColorFuchsia
	called := false
	m := &Modal{Title: "Picker", Filterable: true, Items: []ModalItem{
		{Label: "检查 [red] alpha", Detail: "build", Badge: "Ctrl+X"},
		{Label: "other action"},
	}}
	a.openModal(m)
	a.Draw()
	m.Input = "alpha"
	m.refilter()
	a.Draw()
	x, y := m.itemRect.X+2+displayWidth("检查 [red] "), m.itemRect.Y
	if str, style, _ := s.Get(x, y); str != "a" || style.GetForeground() != tcell.ColorFuchsia {
		t.Fatalf("highlight %q %v", str, style)
	}
	m.Input = "red"
	m.Items[0].Action = func() { called = true }
	m.refilter()
	a.Draw()
	if _, style, _ := s.Get(x, y); style.GetForeground() == tcell.ColorFuchsia {
		t.Fatal("cached highlight survived query change")
	}
	m.Input = ""
	m.refilter()
	a.Draw()
	if !strings.Contains(screenText(s), "other action") {
		t.Fatal("missing row after expanding filter")
	}
	a.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if !called {
		t.Fatal("stale action after refresh")
	}
}
