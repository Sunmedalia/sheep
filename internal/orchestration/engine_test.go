package orchestration

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func testStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "project.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func do(t *testing.T, s *Store, q Request) Response {
	t.Helper()
	out, err := s.Do(t.Context(), q)
	if err != nil {
		t.Fatalf("%s: %v", q.Op, err)
	}
	return out
}

func TestConcurrentStartAndRecover(t *testing.T) {
	s := testStore(t)
	q := Request{Op: "worker.start", Agent: "codex", Spec: "work", RequestID: "same"}
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			if _, err := s.Do(t.Context(), q); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	out := do(t, s, q)
	if len(do(t, s, Request{Op: "worker.list"}).Workers) != 1 {
		t.Fatal("duplicate worker")
	}
	q.Spec = "different"
	if _, err := s.Do(t.Context(), q); err == nil {
		t.Fatal("expected conflict")
	}
	s.Close()
	s2, err := Open(s.path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if err = s2.Recover(); err != nil {
		t.Fatal(err)
	}
	task := do(t, s2, Request{Op: "task.show", ID: out.TaskID}).Tasks[0]
	if task.Status != "unknown" {
		t.Fatal(task)
	}
	retry := do(t, s2, Request{Op: "task.retry", ID: out.TaskID, Agent: "claude"})
	if retry.DispatchID == out.DispatchID || len(retry.Tasks[0].Attempts) != 2 {
		t.Fatal(retry)
	}
	if _, err = s2.Do(t.Context(), Request{Op: "worker.done", Dispatch: out.DispatchID, Status: "succeeded"}); err == nil {
		t.Fatal("stale report accepted")
	}
	events := do(t, s2, Request{Op: "run.events", ID: out.RunID, Since: 1}).Events
	if len(events) != 2 || events[0].Seq != 2 {
		t.Fatal(events)
	}
}

func TestWorkflowValidation(t *testing.T) {
	for _, input := range []string{"a: {prompt: test, depends_on: [b]}", "a: {prompt: test, depends_on: [a]}", "a: {prompt: test, bad: true}"} {
		if _, err := ParseWorkflow([]byte("name: example\ntasks:\n  " + input)); err == nil {
			t.Fatal(input)
		}
	}
}

type fakeRuntime struct {
	started chan Request
	wake    chan string
}

func (f fakeRuntime) Launch(_ context.Context, r *Run, t *Task, bind func(Location) error) (Location, error) {
	d := t.Current()
	l := Location{Pane: "pane-" + d.ID}
	if err := bind(l); err != nil {
		return l, err
	}
	f.started <- Request{Caller: l.Pane, Dispatch: d.ID, Op: "worker.done", Status: "succeeded", Summary: t.ID}
	return l, nil
}

func (f fakeRuntime) Inspect(Location) (bool, bool, string) { return true, false, "" }
func (f fakeRuntime) Stop(Location)                         {}

func (f fakeRuntime) Wake(_ context.Context, pane, msg string) bool {
	f.wake <- pane + " " + msg
	return true
}

func receive[T any](t *testing.T, c chan T) T {
	t.Helper()
	select {
	case v := <-c:
		return v
	case <-time.After(5 * time.Second):
		t.Fatal("timeout")
		var z T
		return z
	}
}

func TestSupervisedWorkers(t *testing.T) {
	s := testStore(t)
	f := fakeRuntime{make(chan Request, 8), make(chan string, 8)}
	e := New(s, f)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); e.Serve(ctx) }()
	defer func() { cancel(); <-done }()
	w, err := ParseWorkflow([]byte(`name: example
max_parallel: 2
tasks:
  a: {agent: codex, prompt: backend}
  b: {agent: claude, prompt: frontend}
  c: {agent: dodo, prompt: verify, depends_on: [a,b]}
`))
	if err != nil {
		t.Fatal(err)
	}
	execute := func(q Request) Response {
		t.Helper()
		out, err := e.Execute(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	run := execute(Request{Op: "workflow.run", Workflow: w, Caller: "coordinator"})
	a, b := receive(t, f.started), receive(t, f.started)
	if a.Summary == "c" || b.Summary == "c" {
		t.Fatal("premature launch")
	}
	if got, err := s.Resolve(ctx, "task:"+a.Summary); err != nil || got != a.Caller {
		t.Fatal(got, err)
	}
	ask := a
	ask.Op = "task.ask"
	ask.Question = "schema"
	ask.Options = []string{"new", "old"}
	gate := execute(ask).Gates[0]
	if _, err = e.Execute(ctx, a); err == nil {
		t.Fatal("blocked task succeeded")
	}
	execute(Request{Op: "gate.resolve", ID: gate.ID, Choice: "2"})
	execute(a)
	if got := execute(Request{Op: "task.show", ID: "c"}).Tasks[0].Status; got != "pending" {
		t.Fatal(got)
	}
	execute(b)
	c := receive(t, f.started)
	if c.Summary != "c" {
		t.Fatal(c)
	}
	execute(c)
	if got := execute(Request{Op: "run.show", ID: run.RunID}).Runs[0].Status; got != "succeeded" {
		t.Fatal(got)
	}
	for {
		if msg := receive(t, f.wake); strings.Contains(msg, "c succeeded") {
			break
		}
	}
}

func TestFailureBlocksAndRetry(t *testing.T) {
	s := testStore(t)
	r := do(t, s, Request{Op: "run.create", Limit: 1})
	a := do(t, s, Request{Op: "task.create", ID: "a", Run: r.RunID, Spec: "a"})
	do(t, s, Request{Op: "task.create", ID: "b", Run: r.RunID, Spec: "b", Depends: []string{"a"}})
	do(t, s, Request{Op: "worker.stop", ID: a.WorkerID})
	if got := do(t, s, Request{Op: "task.show", ID: "b"}).Tasks[0].Status; got != "blocked" {
		t.Fatal(got)
	}
	do(t, s, Request{Op: "task.retry", ID: "a"})
	if got := do(t, s, Request{Op: "task.show", ID: "b"}).Tasks[0].Status; got != "pending" {
		t.Fatal(got)
	}
}

func TestScheduleSnapshot(t *testing.T) {
	s := testStore(t)
	e := New(s, nil)
	w, err := ParseWorkflow([]byte("name: sample\ntasks:\n  check: {prompt: test}"))
	if err != nil {
		t.Fatal(err)
	}
	out, err := s.Schedules(t.Context(), Request{Op: "workflow.schedule", Every: time.Hour, Workflow: w})
	if err != nil {
		t.Fatal(err)
	}
	rec := out.Schedules[0]
	for range 2 {
		if err = e.TickSchedules(t.Context(), rec.Next); err != nil {
			t.Fatal(err)
		}
	}
	if got := len(do(t, s, Request{Op: "run.list"}).Runs); got != 1 {
		t.Fatal(got)
	}
	if _, err = s.Schedules(t.Context(), Request{Op: "workflow.unschedule", ID: rec.ID}); err != nil {
		t.Fatal(err)
	}
}

func TestRecoverUnresolvedGate(t *testing.T) {
	s := testStore(t)
	start := do(t, s, Request{Op: "worker.start", Spec: "test"})
	f := fakeRuntime{make(chan Request, 1), make(chan string, 1)}
	e := New(s, f)
	e.launch(t.Context(), do(t, s, Request{Op: "run.show", ID: start.RunID}).Runs[0], start.Tasks[0])
	report := <-f.started
	ask := report
	ask.Op = "task.ask"
	ask.Question = "Use new API?"
	gate := do(t, s, ask).Gates[0]
	if err := s.Recover(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Do(t.Context(), report); err == nil {
		t.Error("completed without decision")
	}
	if _, err := s.Do(t.Context(), Request{Op: "task.retry", ID: start.TaskID}); err == nil {
		t.Error("retried without decision")
	}
	resolved := do(t, s, Request{Op: "gate.resolve", ID: gate.ID, Choice: "yes"})
	if resolved.Tasks[0].Status != "unknown" {
		t.Fatal("answer incorrectly confirmed worker liveness")
	}
	do(t, s, report)
}

func TestScheduleSkipOverlappingRuns(t *testing.T) {
	s := testStore(t)
	e := New(s, nil)
	w := &Workflow{Name: "sample", Tasks: map[string]Step{"a": {Prompt: "test"}}}
	out, err := s.Schedules(t.Context(), Request{Op: "workflow.schedule", Every: time.Hour, Workflow: w})
	if err != nil {
		t.Fatal(err)
	}
	tick := func(n int) {
		if err := e.TickSchedules(t.Context(), out.Schedules[0].Next.Add(time.Duration(n)*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	tick(0)
	tick(1)
	workers := do(t, s, Request{Op: "worker.list"}).Workers
	if len(workers) != 1 {
		t.Fatal("overlap", len(workers))
	}
	do(t, s, Request{Op: "worker.stop", ID: workers[0].Worker})
	tick(2)
	if len(do(t, s, Request{Op: "worker.list"}).Workers) != 2 {
		t.Fatal("next tick skipped")
	}
}

func TestReceiptWriteFailureDoesNotRelaunch(t *testing.T) {
	s := testStore(t)
	start := do(t, s, Request{Op: "worker.start", Spec: "once", Retries: 2})
	_, err := s.db.Exec(`CREATE TRIGGER reject_receipt BEFORE INSERT ON events
 WHEN NEW.kind='worker.started' BEGIN SELECT RAISE(FAIL,'missing receipt'); END`)
	if err != nil {
		t.Fatal(err)
	}
	f := fakeRuntime{make(chan Request, 8), make(chan string, 8)}
	e := New(s, f)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); e.Serve(ctx) }()
	defer func() { cancel(); <-done }()
	report := receive(t, f.started)
	until := time.Now().Add(3 * time.Second)
	for {
		task := do(t, s, Request{Op: "task.show", ID: start.TaskID}).Tasks[0]
		if task.Status == "unknown" {
			if task.Current().Pane != report.Caller || len(task.Attempts) != 1 || len(f.started) != 0 {
				t.Fatal("repeated dispatch", task)
			}
			break
		}
		if time.Now().After(until) {
			t.Fatal("unconfirmed dispatch was not reconciled", task.Status)
		}
		time.Sleep(10 * time.Millisecond)
	}
	do(t, s, report)
}

func TestNoticeRequiresRecipientAck(t *testing.T) {
	s := testStore(t)
	f := fakeRuntime{make(chan Request, 1), make(chan string, 8)}
	e := New(s, f)
	if err := e.NotifyMessage("r", "target", "m", "question"); err != nil {
		t.Fatal(err)
	}
	e.deliver(t.Context())
	msg := receive(t, f.wake)
	var token string
	if err := s.db.QueryRow("SELECT batch FROM notices WHERE state='inflight'").Scan(&token); err != nil || token == "" || !strings.Contains(msg, token) {
		t.Fatal(err, token, msg)
	}
	ack := Request{Op: "run.ack", Caller: "wrong", ID: token}
	if _, err := e.Do(t.Context(), ack); err == nil {
		t.Fatal("accepted wrong pane")
	}
	e.deliver(t.Context())
	if len(f.wake) > 0 {
		t.Fatal("duplicate during lease")
	}
	if _, err := s.db.Exec("UPDATE notices SET due=0"); err != nil {
		t.Fatal(err)
	}
	e.deliver(t.Context())
	if got := receive(t, f.wake); got != msg {
		t.Fatal(got)
	}
	ack.Caller = "target"
	do(t, s, ack)
	do(t, s, ack)
	if _, err := s.db.Exec("UPDATE notices SET due=0"); err != nil {
		t.Fatal(err)
	}
	e.deliver(t.Context())
	if len(f.wake) > 0 {
		t.Fatal("redelivered confirmed input")
	}
}

func TestV1LookupMigration(t *testing.T) {
	s := testStore(t)
	start := do(t, s, Request{Op: "worker.start", Spec: "original"})
	f := fakeRuntime{make(chan Request, 1), make(chan string, 1)}
	New(s, f).launch(t.Context(), do(t, s, Request{Op: "run.show", ID: start.RunID}).Runs[0], start.Tasks[0])
	report := <-f.started
	if _, err := s.db.Exec(`DROP TABLE run_refs; DROP INDEX notices_batch; ALTER TABLE notices DROP COLUMN batch; PRAGMA user_version=1;`); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	migrated, err := Open(s.path)
	if err != nil {
		t.Fatal(err)
	}
	defer migrated.Close()
	if target, err := migrated.Resolve(t.Context(), "worker:"+start.WorkerID); err != nil || target != report.Caller {
		t.Fatal(target, err)
	}
	if _, err := migrated.Do(t.Context(), Request{Op: "worker.start", Caller: report.Caller, Spec: "nested"}); err == nil {
		t.Fatal("unrestricted nested launch")
	}
	do(t, migrated, report)
	if do(t, migrated, Request{Op: "task.show", ID: start.TaskID}).Tasks[0].Status != "succeeded" {
		t.Fatal("lost task")
	}
}
