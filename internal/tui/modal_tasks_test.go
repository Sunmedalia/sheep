package tui

import (
	"strings"
	"testing"

	o "dodo/internal/orchestration"
)

func TestTaskDecisionModal(t *testing.T) {
	for _, width := range []int{60, 140} {
		a, screen, _, _ := newTestApp(t, width, 24)
		a.openCommandPalette()
		found := false
		for _, item := range a.modal.Items {
			if item.Label == "Tasks" {
				found = true
			}
		}
		if !found {
			t.Fatal("Tasks missing from palette")
		}
		a.taskActions(&o.Run{ID: "test"}, &o.Task{ID: "api", Title: "API decision", Status: "blocked", Gates: []*o.Gate{{Question: "Which version?", Options: []string{"v1", "v2"}}}})
		a.Draw()
		if !strings.Contains(screenText(screen), "API decision") || len(a.modal.Items) != 3 {
			t.Fatal(screenText(screen))
		}
	}
}
