package tui

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"dodo/internal/core"
	o "dodo/internal/orchestration"
	"github.com/gdamore/tcell/v3"
)

func TestTasksTableRefresh(t *testing.T) {
	a, s, _, _ := newTestApp(t, 120, 36)
	m := newTasksModal()
	a.openModal(m)
	now := time.Now()
	r := &o.Run{ID: "run-1", Title: "Build", Status: "running", Tasks: []*o.Task{
		{ID: "api", Title: "API [red]", Agent: "codex", Status: "running", Reason: "retry", Attempts: []*o.Dispatch{{Started: now.Add(-7 * time.Second)}}},
	}}
	a.updateTasks(m, []*o.Run{r}, nil, now)
	a.Draw()
	a.HandleEvent(tcell.NewEventKey(tcell.KeyDown, "", tcell.ModNone))
	other := &o.Run{ID: "run-2", Title: "Other", Tasks: []*o.Task{{ID: "api", Title: "Other job"}}}
	a.updateTasks(m, []*o.Run{other, r}, nil, now.Add(time.Second))
	a.Draw()
	if m.Selected != 3 {
		t.Fatalf("selection %d", m.Selected)
	}
	for _, want := range []string{"run-1", "API [red]", "retry", "codex", "running", "8s"} {
		if !strings.Contains(screenText(s), want) {
			t.Fatalf("missing %s\n%s", want, screenText(s))
		}
	}
	m.Input = "API red"
	m.refilter()
	a.Draw()
	if len(m.Visible) != 1 {
		t.Fatal(m.Visible)
	}
	x, y := m.itemRect.X+4, m.itemRect.Y
	if _, st, _ := s.Get(x, y); st.GetForeground() != a.palette.Accent {
		t.Fatal("missing search highlight")
	}
	a.HandleEvent(tcell.NewEventMouse(x, y, tcell.ButtonPrimary, tcell.ModNone))
	if a.modal == nil || !strings.Contains(a.modal.Title, "API [red]") {
		t.Fatal("wrong action on filtered row")
	}
	a.updateTasks(m, nil, errors.New("offline"), now)
	if len(m.Visible) != 0 || m.BodyLines[0] != "offline" {
		t.Fatal("stale tasks after error")
	}
	a.updateTasks(m, nil, nil, now)
	if len(m.Visible) != 0 || !strings.Contains(m.BodyLines[0], "dodo worker") {
		t.Fatal("empty state")
	}
}

func TestTasksTableWidths(t *testing.T) {
	for _, size := range [][2]int{{40, 18}, {60, 24}, {80, 24}, {120, 36}, {160, 48}} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			a, s, _, _ := newTestApp(t, size[0], size[1])
			m := newTasksModal()
			a.openModal(m)
			run := &o.Run{ID: "group", Title: "Build"}
			for i := range 20 {
				run.Tasks = append(run.Tasks, &o.Task{ID: fmt.Sprint(i), Title: "检查🧪 " + strings.Repeat("x", 100), Agent: "codex", Status: "blocked"})
			}
			a.updateTasks(m, []*o.Run{run}, nil, time.Now())
			m.Selected = 20
			a.Draw()
			lines := strings.Split(screenText(s), "\n")
			header := lines[m.itemRect.Y-1]
			if strings.Contains(header, "Time") != (size[0] >= 80) || strings.Contains(header, "Agent") != (size[0] >= 60) || !strings.Contains(header, "Status") {
				t.Fatal(header)
			}
			if m.firstItem+m.itemRect.H != 21 || !strings.Contains(lines[m.itemRect.Y], "blocked") || !strings.Contains(lines[m.itemRect.Y], "检 查 🧪") {
				t.Fatal(screenText(s))
			}
		})
	}
}

func TestSettingsTableStyles(t *testing.T) {
	a, s, _, _ := newTestApp(t, 120, 36)
	v := &configPaneView{listRect: core.Rect{X: 2, Y: 3, W: 96, H: 2}}
	rows := []configItem{{id: "page.theme", label: "Theme", detail: "Color scheme", sourceTag: "[project]", badge: "Dark"}, {label: "Mode", modified: true, badge: "[red]"}}
	a.ascii = true
	a.drawSettingsTable(v, rows, 0)
	lines := strings.Split(screenText(s), "\n")
	if !strings.Contains(lines[3], "> Theme") || !strings.Contains(lines[3], "Color scheme") || !strings.Contains(lines[3], "[project] Dark") || !strings.Contains(lines[4], "* Mode") || !strings.Contains(lines[4], "[red]") {
		t.Fatal(lines[3:5])
	}
	applyNoColorFallback(&a.palette, &a.styles)
	v.listRect.W = 38
	s.Fill(' ', tcell.StyleDefault)
	a.drawSettingsTable(v, rows, 1)
	lines = strings.Split(screenText(s), "\n")
	if !strings.Contains(lines[4], "> Mode") || !strings.Contains(lines[3], "Dark") || strings.Contains(lines[3], "Color") {
		t.Fatal(lines[3:5])
	}
}
