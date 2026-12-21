package tui

import (
	"context"
	"fmt"
	"time"

	"dodo/internal/core"
	o "dodo/internal/orchestration"
)

func newTasksModal() *Modal {
	return &Modal{
		taskTable: &viewTable{}, mouseSelect: true, Loading: true,
		Title: "Tasks", Filterable: true, Wide: true, Placeholder: "Filter tasks",
		Hint: "Enter actions · Esc back · refreshes every second",
	}
}

func (a *App) openTasks() {
	m := newTasksModal()
	a.openModal(m)
	live := make(chan bool, 1)
	a.spawnBG(func(ctx context.Context) {
		for {
			res, err := a.mgr.Orchestrate(ctx, o.Request{Op: "run.list"})
			a.Post(func() {
				if a.modal != m {
					live <- false
					return
				}
				a.updateTasks(m, res.Runs, err, time.Now())
				live <- true
			})
			select {
			case <-ctx.Done():
				return
			case ok := <-live:
				if !ok {
					return
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
		}
	})
}

type taskRow struct {
	runID, agent, reason, elapsed string
}

func (a *App) updateTasks(m *Modal, runs []*o.Run, err error, now time.Time) {
	var previous ModalItem
	if m.Selected >= 0 && m.Selected < len(m.Visible) {
		previous = m.Visible[m.Selected]
	}
	m.Loading = false
	m.Items = nil
	m.BodyLines = nil
	if err != nil {
		m.BodyLines = []string{err.Error()}
	} else {
		for _, r := range runs {
			m.Items = append(m.Items, ModalItem{task: &taskRow{runID: r.ID}, Label: r.Title + "  " + r.ID, Badge: r.Status, Detail: "Activity", Action: func() { a.taskActivity(r.ID) }})
			for _, t := range r.Tasks {
				row := &taskRow{runID: r.ID, agent: t.Agent, reason: t.Reason}
				if d := t.Current(); d != nil {
					end := now
					if d.Finished != nil {
						end = *d.Finished
					}
					row.elapsed = max(0, end.Sub(d.Started)).Round(time.Second).String()
				}
				m.Items = append(m.Items, ModalItem{task: row, Label: "    " + t.Title, Value: t.ID, Badge: t.Status, Detail: t.Agent + " " + t.Reason + "  " + row.elapsed, Action: func() { a.taskActions(r, t) }})
			}
		}
		if len(m.Items) == 0 {
			m.BodyLines = []string{"Start with dodo worker start --agent codex --task <prompt>"}
		}
	}
	m.refilter()
	if previous.task != nil {
		for i, item := range m.Visible {
			if item.task.runID == previous.task.runID && item.Value == previous.Value {
				m.Selected = i
				break
			}
		}
	}
}

func (a *App) taskActivity(run string) {
	a.spawnBG(func(ctx context.Context) {
		out, err := a.mgr.Orchestrate(ctx, o.Request{Op: "run.events", ID: run})
		a.Post(func() {
			if err != nil {
				a.Toast(err.Error())
				return
			}
			lines := []string{}
			for _, e := range out.Events {
				lines = append(lines, fmt.Sprintf("%s  %s  %s", e.Time.Local().Format("15:04:05"), e.Type, e.Detail))
			}
			a.openModal(&Modal{Title: "Run activity", Wide: true, BodyLines: lines, ScrollableBody: true, Items: []ModalItem{{Label: "Tasks", Action: a.openTasks}}})
		})
	})
}

func (a *App) taskAction(q o.Request) {
	a.spawnBG(func(ctx context.Context) {
		_, err := a.mgr.Orchestrate(ctx, q)
		a.Post(func() {
			if err != nil {
				a.Toast(err.Error())
				return
			}
			a.openTasks()
		})
	})
}

func (a *App) taskActions(r *o.Run, t *o.Task) {
	m := &Modal{Title: t.Title + " · " + t.Status, Wide: true, ScrollableBody: true, BodyLines: []string{t.ID, t.Spec, t.Reason}}
	add := func(label string, action func()) { m.Items = append(m.Items, ModalItem{Label: label, Action: action}) }
	if d := t.Current(); d != nil {
		m.BodyLines = append(m.BodyLines, d.Agent+" "+d.Worker, d.Root)
		if d.Result != nil {
			m.BodyLines = append(m.BodyLines, d.Result.Summary)
			m.BodyLines = append(m.BodyLines, d.Result.Evidence...)
			m.BodyLines = append(m.BodyLines, d.Result.Artifacts...)
		}
		jump := func(diff bool) {
			id := a.mgr.WorkerPaneID(d.Pane)
			if id == 0 {
				a.Toast("Worker pane unavailable")
				return
			}
			a.focusAgentPane(id)
			if diff {
				a.focusKind(core.PaneDiff)
				a.SyncFocusWithActivePane()
			}
		}
		if d.Pane != "" {
			add("Jump to worker", func() { jump(false) })
			add("Review diff", func() { jump(true) })
			add("Message worker", func() {
				a.openModal(&Modal{Title: "Message worker", OnSubmit: func(body string) { a.postHumanInboxMessage("worker:"+d.Worker, body) }})
			})
		}
		if !o.Terminal(d.Status) {
			add("Stop worker", func() {
				a.openConfirmModal("Stop worker?", t.Title, "Stop", func() { a.taskAction(o.Request{Op: "worker.stop", ID: d.Worker}) })
			})
		}
		if d.Status == "failed" || d.Status == "cancelled" || d.Status == "unknown" {
			for _, agent := range []string{"codex", "claude", "dodo", "gemini"} {
				add("Retry with "+agent, func() {
					a.openConfirmModal("Retry task?", "Verify previous worker has stopped before retrying.", "Retry", func() { a.taskAction(o.Request{Op: "task.retry", ID: t.ID, Run: r.ID, Agent: agent}) })
				})
			}
		}
	}
	for _, g := range t.Gates {
		if g.Resolution != "" {
			continue
		}
		m.BodyLines = append(m.BodyLines, g.Question)
		answer := func(choice string) { a.taskAction(o.Request{Op: "gate.resolve", ID: g.ID, Choice: choice}) }
		for i, option := range g.Options {
			add("Resolve · "+option, func() { answer(fmt.Sprint(i + 1)) })
		}
		if len(g.Options) == 0 {
			add("Answer question", func() { a.openModal(&Modal{Title: g.Question, OnSubmit: answer}) })
		}
	}
	add("Refresh tasks", a.openTasks)
	a.openModal(m)
}
