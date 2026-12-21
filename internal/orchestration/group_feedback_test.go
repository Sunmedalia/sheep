package orchestration

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"
)

func TestGroupFeedbackBackwardCompatibleJSON(t *testing.T) {
	legacyRun := `{"runId":"run_old","title":"legacy","maxParallel":2,"status":"succeeded","tasks":[{"taskId":"task_old","title":"old","spec":"do work","agent":"dodo","worktree":"new","status":"succeeded"}]}`
	var r Run
	if err := json.Unmarshal([]byte(legacyRun), &r); err != nil {
		t.Fatalf("unmarshal legacy run: %v", err)
	}
	task := r.Tasks[0]
	if task.SourceGroupID != "" || task.SourceGroupRootCode != "" || task.SourceGroupRoundSeq != 0 || task.GroupFeedbackPosted || task.GroupFeedbackStatus != "" {
		t.Fatalf("unexpected metadata on legacy task: %+v", task)
	}
	b, err := json.Marshal(&task)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"sourceGroupId", "sourceGroupRootCode", "sourceGroupRoundSeq", "groupFeedbackPosted", "groupFeedbackStatus"} {
		if strings.Contains(string(b), field) {
			t.Fatalf("expected %s to be omitted when empty: %s", field, string(b))
		}
	}

	reqBytes, err := json.Marshal(Request{Op: "worker.start", Agent: "dodo", Spec: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"sourceGroupId", "sourceGroupRootCode", "sourceGroupRoundSeq"} {
		if strings.Contains(string(reqBytes), field) {
			t.Fatalf("expected request field %s to be omitted when empty: %s", field, string(reqBytes))
		}
	}
}

func TestGroupFeedbackPersistenceClaimAndRetry(t *testing.T) {
	s := testStore(t)

	// Non-group task should never appear in PendingGroupFeedback.
	plain := do(t, s, Request{Op: "worker.start", Agent: "dodo", Spec: "plain"})
	do(t, s, Request{Op: "worker.stop", ID: plain.WorkerID})
	if cands, err := s.PendingGroupFeedback(); err != nil || len(cands) != 0 {
		t.Fatalf("expected no feedback candidates for non-group task, got %v err=%v", cands, err)
	}

	// Group-linked task persists metadata.
	start := do(t, s, Request{
		Op:                  "worker.start",
		Agent:               "dodo",
		Spec:                "group task",
		SourceGroupID:       "grp_1",
		SourceGroupRootCode: "m_root",
		SourceGroupRoundSeq: 3,
	})
	task := do(t, s, Request{Op: "task.show", Run: start.RunID, ID: start.TaskID}).Tasks[0]
	if task.SourceGroupID != "grp_1" || task.SourceGroupRootCode != "m_root" || task.SourceGroupRoundSeq != 3 {
		t.Fatalf("group metadata not persisted: %+v", task)
	}
	if cands, err := s.PendingGroupFeedback(); err != nil || len(cands) != 0 {
		t.Fatalf("dispatching task should not be pending feedback: %v %v", cands, err)
	}

	// Bind pane and ask a gate (blocked state).
	f := fakeRuntime{make(chan Request, 1), make(chan string, 1)}
	e := New(s, f)
	e.launch(t.Context(), do(t, s, Request{Op: "run.show", ID: start.RunID}).Runs[0], task)
	report := <-f.started

	ask := report
	ask.Op = "task.ask"
	ask.Question = "Pick strategy"
	ask.Options = []string{"A", "B"}
	gate := do(t, s, ask).Gates[0]

	cands, err := s.PendingGroupFeedback()
	if err != nil || len(cands) != 1 || cands[0].Terminal || cands[0].Task.ID != start.TaskID {
		t.Fatalf("expected blocked candidate, got %+v err=%v", cands, err)
	}

	// Concurrent claims for blocked gate succeed exactly once.
	var wg sync.WaitGroup
	wins := make(chan bool, 8)
	for range 8 {
		wg.Go(func() {
			_, _, term, claimed, err := s.ClaimGroupFeedback(start.RunID, start.TaskID)
			if err != nil {
				t.Error(err)
				return
			}
			if claimed {
				if term {
					t.Error("blocked claim should not be terminal")
				}
				wins <- true
			}
		})
	}
	wg.Wait()
	close(wins)
	if len(wins) != 1 {
		t.Fatalf("expected exactly 1 blocked claim winner, got %d", len(wins))
	}

	// Release restores eligibility for the same blocked key.
	key := "1:blocked:" + gate.ID
	if err := s.ReleaseGroupFeedback(start.RunID, start.TaskID, key, false); err != nil {
		t.Fatal(err)
	}
	if _, _, _, claimed, err := s.ClaimGroupFeedback(start.RunID, start.TaskID); err != nil || !claimed {
		t.Fatalf("expected re-claim after release, claimed=%v err=%v", claimed, err)
	}

	// Resolve gate and ask a second gate -> new key, claimable again.
	do(t, s, Request{Op: "gate.resolve", ID: gate.ID, Choice: "1"})
	ask.Question = "Second question"
	gate2 := do(t, s, ask).Gates[0]
	if _, _, _, claimed, err := s.ClaimGroupFeedback(start.RunID, start.TaskID); err != nil || !claimed {
		t.Fatalf("expected second gate %s to be claimable, claimed=%v err=%v", gate2.ID, claimed, err)
	}

	// Resolve second gate and finish failed -> terminal feedback claimable and sets GroupFeedbackPosted.
	do(t, s, Request{Op: "gate.resolve", ID: gate2.ID, Choice: "1"})
	failReport := report
	failReport.Status = "failed"
	failReport.Summary = "boom"
	do(t, s, failReport)

	got, _, term, claimed, err := s.ClaimGroupFeedback(start.RunID, start.TaskID)
	if err != nil || !claimed || !term || !got.GroupFeedbackPosted {
		t.Fatalf("expected terminal claim: got=%+v term=%v claimed=%v err=%v", got, term, claimed, err)
	}
	if _, _, _, again, err := s.ClaimGroupFeedback(start.RunID, start.TaskID); err != nil || again {
		t.Fatalf("expected duplicate terminal claim to be rejected: again=%v err=%v", again, err)
	}

	// Retry clears feedback flags so the next attempt can report again.
	do(t, s, Request{Op: "task.retry", ID: start.TaskID})
	retried := do(t, s, Request{Op: "task.show", Run: start.RunID, ID: start.TaskID}).Tasks[0]
	if retried.GroupFeedbackPosted || retried.GroupFeedbackStatus != "" {
		t.Fatalf("expected retry to clear feedback state: %+v", retried)
	}
}
