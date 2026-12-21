package tui

import "testing"

func BenchmarkTableFrame(b *testing.B) {
	for _, page := range []string{"settings", "tasks"} {
		b.Run(page, func(b *testing.B) {
			a, _, _, _ := newTestApp(b, 140, 42)
			if page == "settings" {
				a.openConfigPane()
			} else {
				m := &Modal{taskTable: &viewTable{}, Title: "Tasks", Wide: true, Filterable: true, Hint: "Enter actions"}
				for range 40 {
					m.Items = append(m.Items, ModalItem{task: &taskRow{agent: "codex", elapsed: "1m0s"}, Value: "api", Label: "    Build API", Detail: "codex  1m0s", Badge: "running"})
				}
				a.openModal(m)
			}
			a.Draw()
			b.ReportAllocs()
			for b.Loop() {
				a.Draw()
			}
		})
	}
}
