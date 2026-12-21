package core

import (
	"database/sql"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"dodo/internal/config"
	"dodo/internal/group"
	o "dodo/internal/orchestration"
)

func waitGroupMessages(t *testing.T, e *group.Engine, groupID, rootCode string, wantCount int) group.Round {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for {
		r, err := e.Store().Round(groupID, rootCode)
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Messages) >= wantCount {
			return r
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %d round messages, got %d: %+v", wantCount, len(r.Messages), r.Messages)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func mustShowRun(t *testing.T, s *o.Store, runID string) *o.Run {
	t.Helper()
	out, err := s.Do(t.Context(), o.Request{Op: "run.show", ID: runID})
	if err != nil || len(out.Runs) != 1 {
		t.Fatalf("run.show %s failed: %+v err=%v", runID, out, err)
	}
	return out.Runs[0]
}

func saveRawRun(t *testing.T, dbPath string, r *o.Run) {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE runs SET body=? WHERE id=?", b, r.ID); err != nil {
		t.Fatal(err)
	}
}

func TestGroupTaskFeedbackRestartRecoveryAndIdempotency(t *testing.T) {
	root := initTestGitRepo(t)
	inboxDir := filepath.Join(t.TempDir(), "inbox")
	inboxPath := filepath.Join(inboxDir, "test.jsonl")

	// Prepare a worktree with a changed file for git diff --stat.
	wtDir := filepath.Join(t.TempDir(), "wt-recover")
	baseBytes, err := exec.Command("git", "-C", root, "rev-parse", "--verify", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	base := strings.TrimSpace(string(baseBytes))
	if err := exec.Command("git", "-C", root, "worktree", "add", "-b", "feat/worker-recover", wtDir, base).Run(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = exec.Command("git", "-C", root, "worktree", "remove", "--force", wtDir).Run() }()
	if err := os.WriteFile(filepath.Join(wtDir, "added.go"), []byte("package main\nfunc ok() {}\n"), 0644); err != nil {
		t.Fatal(err)
	}

	// Phase 1: create group, member, round.
	m1 := NewWorkspaceManager(ManagerOptions{Root: root, Config: config.Default(), InboxPath: inboxPath, SkipTermPTY: true})
	ge1, err := m1.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}
	g, err := m1.EnsureDefaultGroup()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ge1.Store().AddMember(group.Member{GroupID: g.ID, Alias: "alice", AgentID: "dodo", PaneUID: "pn_alice"}, false); err != nil {
		t.Fatal(err)
	}
	startMsg, err := ge1.PostMessage(group.PostInput{GroupRef: g.ID, Body: "review architecture"})
	if err != nil {
		t.Fatal(err)
	}
	orchPath := m1.orchestrationPath()
	m1.Close()

	// Seed orchestration DB directly with:
	// 1. a succeeded group-linked task (simulating crash before feedback posted),
	//    mentioning @alice in summary to prove SenderSystem never wakes agents;
	// 2. a blocked group-linked task with an open decision gate;
	// 3. a cancelled group-linked task.
	s, err := o.Open(orchPath)
	if err != nil {
		t.Fatal(err)
	}
	succeeded, err := s.Do(t.Context(), o.Request{
		Op:                  "worker.start",
		Agent:               "codex",
		Spec:                "add ok func",
		Worktree:            "new",
		SourceGroupID:       g.ID,
		SourceGroupRootCode: startMsg.Message.Code,
		SourceGroupRoundSeq: startMsg.Message.RoundSeq,
	})
	if err != nil {
		t.Fatal(err)
	}
	blocked, err := s.Do(t.Context(), o.Request{
		Op:                  "worker.start",
		Agent:               "claude",
		Spec:                "check edge case",
		Worktree:            "new",
		SourceGroupID:       g.ID,
		SourceGroupRootCode: startMsg.Message.Code,
		SourceGroupRoundSeq: startMsg.Message.RoundSeq,
	})
	if err != nil {
		t.Fatal(err)
	}
	cancelled, err := s.Do(t.Context(), o.Request{
		Op:                  "worker.start",
		Agent:               "dodo",
		Spec:                "obsolete work",
		Worktree:            "new",
		SourceGroupID:       g.ID,
		SourceGroupRootCode: startMsg.Message.Code,
		SourceGroupRoundSeq: startMsg.Message.RoundSeq,
	})
	if err != nil {
		t.Fatal(err)
	}

	run1 := mustShowRun(t, s, succeeded.RunID)
	d1 := run1.Tasks[0].Current()
	d1.Pane, d1.Root, d1.Branch, d1.Base, d1.Status = "pn_w1", wtDir, "feat/worker-recover", base, "running"
	saveRawRun(t, orchPath, run1)
	if _, err := s.Do(t.Context(), o.Request{
		Op:       "worker.done",
		Caller:   "pn_w1",
		Dispatch: d1.ID,
		Status:   "succeeded",
		Summary:  "added ok(); please @alice double-check",
	}); err != nil {
		t.Fatal(err)
	}

	run2 := mustShowRun(t, s, blocked.RunID)
	run2.Status = "blocked"
	run2.Tasks[0].Status = "blocked"
	run2.Tasks[0].Reason = "gate_test_1"
	run2.Tasks[0].Gates = []*o.Gate{{ID: "gate_test_1", Question: "Allow write?", Options: []string{"yes", "no"}}}
	run2.Tasks[0].Attempts = nil
	saveRawRun(t, orchPath, run2)

	if _, err := s.Do(t.Context(), o.Request{Op: "worker.stop", ID: cancelled.WorkerID}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	// Phase 2: restart WorkspaceManager and call ResumeOrchestration().
	m2 := NewWorkspaceManager(ManagerOptions{Root: root, Config: config.Default(), InboxPath: inboxPath, SkipTermPTY: true})
	defer m2.Close()
	ge2, err := m2.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}
	m2.ResumeOrchestration()

	r := waitGroupMessages(t, ge2, g.ID, startMsg.Message.Code, 4)
	if len(r.Dispatches) != 0 {
		t.Fatalf("system feedback must not wake any agent, got %d dispatches: %+v", len(r.Dispatches), r.Dispatches)
	}

	var gotSucc, gotBlock, gotCancel *group.Message
	for i := range r.Messages {
		msg := &r.Messages[i]
		if msg.SenderType != group.SenderSystem || msg.Intent != "task" {
			continue
		}
		if strings.Contains(msg.Body, succeeded.TaskID) {
			gotSucc = msg
		}
		if strings.Contains(msg.Body, blocked.TaskID) {
			gotBlock = msg
		}
		if strings.Contains(msg.Body, cancelled.TaskID) {
			gotCancel = msg
		}
	}
	if gotSucc == nil {
		t.Fatalf("missing succeeded feedback message in %+v", r.Messages)
	}
	for _, want := range []string{"Worker succeeded", succeeded.RunID, succeeded.TaskID, "feat/worker-recover", wtDir, "added ok()", "added.go", "/tasks", "@member"} {
		if !strings.Contains(gotSucc.Body, want) {
			t.Fatalf("succeeded feedback missing %q:\n%s", want, gotSucc.Body)
		}
	}
	if gotBlock == nil {
		t.Fatalf("missing blocked feedback message in %+v", r.Messages)
	}
	for _, want := range []string{"Worker blocked", blocked.RunID, blocked.TaskID, "gate_test_1", "Allow write?", "yes | no", "/tasks"} {
		if !strings.Contains(gotBlock.Body, want) {
			t.Fatalf("blocked feedback missing %q:\n%s", want, gotBlock.Body)
		}
	}
	if gotCancel == nil {
		t.Fatalf("missing cancelled feedback message in %+v", r.Messages)
	}
	for _, want := range []string{"Worker cancelled", cancelled.RunID, cancelled.TaskID, "/tasks"} {
		if !strings.Contains(gotCancel.Body, want) {
			t.Fatalf("cancelled feedback missing %q:\n%s", want, gotCancel.Body)
		}
	}

	// Concurrent flush/post calls must be strictly idempotent (still 4 messages total).
	e2, err := m2.engine()
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() {
			m2.flushGroupFeedback(t.Context(), e2)
			m2.postGroupTaskFeedback(t.Context(), e2, succeeded.RunID, &o.Task{ID: succeeded.TaskID})
			m2.postGroupTaskFeedback(t.Context(), e2, blocked.RunID, &o.Task{ID: blocked.TaskID})
			m2.postGroupTaskFeedback(t.Context(), e2, cancelled.RunID, &o.Task{ID: cancelled.TaskID})
		})
	}
	wg.Wait()
	rAfter, err := ge2.Store().Round(g.ID, startMsg.Message.Code)
	if err != nil {
		t.Fatal(err)
	}
	if len(rAfter.Messages) != 4 {
		t.Fatalf("expected idempotent feedback (4 messages), got %d: %+v", len(rAfter.Messages), rAfter.Messages)
	}
	m2.Close()

	// Phase 3: another daemon restart must not re-post any message.
	m3 := NewWorkspaceManager(ManagerOptions{Root: root, Config: config.Default(), InboxPath: inboxPath, SkipTermPTY: true})
	defer m3.Close()
	m3.ResumeOrchestration()
	time.Sleep(250 * time.Millisecond)
	ge3, err := m3.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}
	rRestart, err := ge3.Store().Round(g.ID, startMsg.Message.Code)
	if err != nil {
		t.Fatal(err)
	}
	if len(rRestart.Messages) != 4 {
		t.Fatalf("expected no duplicate feedback after restart, got %d: %+v", len(rRestart.Messages), rRestart.Messages)
	}
}

func TestGroupTaskStartPersistsGroupLinkage(t *testing.T) {
	// Empty non-Git directory forces an immediate launch failure so we verify
	// both persisted linkage metadata and Created -> Worker failed ordering.
	m := newTestGroupManager(t, t.TempDir())
	e, err := m.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}
	g, err := m.EnsureDefaultGroup()
	if err != nil {
		t.Fatal(err)
	}
	start, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: "design discussion"})
	if err != nil {
		t.Fatal(err)
	}
	out, err := m.StartGroupTask(t.Context(), g.ID, start.Message.Code, o.Request{
		Op:        "worker.start",
		Agent:     "dodo",
		Spec:      "test linkage",
		Worktree:  "new",
		RequestID: group.NewMessageCode(),
	})
	if err != nil {
		t.Fatal(err)
	}
	r := waitGroupMessages(t, e, g.ID, start.Message.Code, 3)
	if !strings.HasPrefix(r.Messages[1].Body, "Created") {
		t.Fatalf("expected Created as second message, got %q", r.Messages[1].Body)
	}
	if !strings.HasPrefix(r.Messages[2].Body, "Worker failed") || !strings.Contains(r.Messages[2].Body, "Summary:") || !strings.Contains(r.Messages[2].Body, "cannot resolve git HEAD") || !strings.Contains(r.Messages[2].Body, "/tasks") {
		t.Fatalf("expected structured Worker failed feedback as third message, got %q", r.Messages[2].Body)
	}
	if len(r.Dispatches) != 0 {
		t.Fatalf("expected no dispatches, got %+v", r.Dispatches)
	}
	shown, err := m.Orchestrate(t.Context(), o.Request{Op: "task.show", Run: out.RunID, ID: out.TaskID})
	if err != nil || len(shown.Tasks) != 1 {
		t.Fatalf("task.show failed: %+v err=%v", shown, err)
	}
	task := shown.Tasks[0]
	if task.SourceGroupID != g.ID || task.SourceGroupRootCode != start.Message.Code || task.SourceGroupRoundSeq != start.Message.RoundSeq {
		t.Fatalf("group metadata missing on started task: %+v", task)
	}
	if !task.GroupFeedbackPosted {
		t.Fatalf("expected GroupFeedbackPosted=true after terminal feedback: %+v", task)
	}
}

func TestTruncateDiffStatAndPermissionBlockedBody(t *testing.T) {
	raw := strings.Join([]string{
		" a.go | 2 +-",
		" b.go | 4 ++--",
		" c.go | 6 +++---",
		" d.go | 8 ++++----",
		" e.go | 10 +++++-----",
		" f.go | 12 ++++++------",
		" 6 files changed, 21 insertions(+), 21 deletions(-)",
	}, "\n")
	stat := truncateDiffStat(raw, 5, 500)
	if !strings.Contains(stat, "...") || !strings.Contains(stat, "6 files changed") {
		t.Fatalf("expected truncated stat with summary line, got:\n%s", stat)
	}

	m := &WorkspaceManager{}
	body := m.buildGroupTaskFeedbackBody("run_1", &o.Task{
		ID:     "task_1",
		Agent:  "codex",
		Status: "blocked",
		Reason: "permission",
	}, "")
	for _, want := range []string{"Worker blocked", "run_1", "task_1", "permission approval", "/tasks"} {
		if !strings.Contains(body, want) {
			t.Fatalf("permission blocked body missing %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "<worker_output") {
		t.Fatalf("stored feedback body should not contain raw XML wrapper:\n%s", body)
	}
	openTag, _ := historyMessageTags(group.Message{GroupSeq: 5, Code: "m5", SenderType: group.SenderSystem, SenderAlias: "system", Intent: "task"})
	if !strings.Contains(openTag, `untrusted="true"`) {
		t.Fatalf("expected untrusted=\"true\" on system task feedback tag, got %q", openTag)
	}
}
