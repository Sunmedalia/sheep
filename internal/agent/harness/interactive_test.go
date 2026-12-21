package harness

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dodo/internal/acp"
	"dodo/internal/agent"
	"dodo/internal/agent/llm"
	"dodo/internal/agent/tools"
	"dodo/internal/config"
)

func TestWorkbenchAttachmentsAndVerification(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{"a.txt": "omit\nselected\nignored\n", ".env": "sensitive", "go.mod": "module demo\n\ngo 1.24\n"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	cfg := config.DefaultNativeAgentConfig()
	cfg.SensitiveFilePolicy = "block"
	cfg.AutoVerify = "always"
	var events []Event
	p := &funcProvider{fn: func(i int, req llm.StreamRequest) (string, []llm.ContentPart) {
		if i == 0 {
			parts := req.Messages[len(req.Messages)-1].Parts
			if len(parts) != 2 || !strings.Contains(parts[0].Text, "selected") || strings.Contains(parts[0].Text, "ignored") {
				t.Fatalf("reference parts %+v", parts)
			}
			return "", []llm.ContentPart{toolCall("one", "Edit", `{"file_path":"a.txt","old_string":"selected","new_string":"updated"}`)}
		}
		if i == 2 && !strings.Contains(req.Messages[len(req.Messages)-1].Parts[0].Text, "Dodo verification") {
			t.Fatal("missing reminder")
		}
		return "done", nil
	}}
	s, err := NewSession(Options{Interactive: true, Provider: p, ProviderID: "mock", Model: "demo", SessionDir: t.TempDir(), CheckpointDir: t.TempDir(), Host: agent.NewLocalHostEnv(root, false, true), Config: cfg, OnEvent: func(e Event) { events = append(events, e) }})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, denied := range []string{".env", "../outside"} {
		reason, err := s.Prompt(t.Context(), "edit", nil, []string{"a.txt:L2-L2", denied})
		if err != nil || reason != acp.StopReasonRefusal || len(p.reqs()) != 0 {
			t.Fatalf("attachment %s should stop before model request: %s %v", denied, reason, err)
		}
	}
	if _, err = s.Prompt(context.Background(), "edit", nil, []string{"a.txt:L2-L2", "a.txt:L8-L1"}); err != nil {
		t.Fatal(err)
	}
	var statuses []string
	for _, e := range events {
		if e.Kind == EventVerification {
			statuses = append(statuses, e.Status)
		}
	}
	if len(p.reqs()) != 3 || strings.Join(statuses, ",") != "running,unverified" {
		t.Fatalf("requests=%d status=%v events=%+v", len(p.reqs()), statuses, events)
	}
}

func TestOnlyExecutedChecksCount(t *testing.T) {
	var v verification
	for _, cs := range []struct {
		cmd    string
		failed bool
		want   string
	}{
		{"echo ok", false, ""}, {"go test ./... || true", false, ""}, {"go test ./...", true, "failed"}, {"go build ./...", false, "failed"}, {"go test ./...", false, "passed"},
	} {
		v.observe(tools.ToolOutput{Metadata: map[string]any{"executedCommand": cs.cmd}, IsError: cs.failed})
		if v.result != cs.want {
			t.Errorf("%s: %q", cs.cmd, v.result)
		}
	}
}

func TestQueuedReferencesResolvedAtDelivery(t *testing.T) {
	var session *Session
	var order []string
	p := &funcProvider{fn: func(i int, req llm.StreamRequest) (string, []llm.ContentPart) {
		switch i {
		case 0:
			if !session.FollowUpInput(QueuedInput{Text: "later", Labels: []string{"note.txt:L2"}}) || !session.SteerInput(QueuedInput{Text: "now", Labels: []string{"note.txt:L1"}}) {
				t.Fatal("queue rejected")
			}
		case 1, 2:
			parts := req.Messages[len(req.Messages)-1].Parts
			if len(parts) != 2 || !strings.Contains(parts[0].Text, []string{"", "first", "second"}[i]) {
				t.Fatalf("request %d: %+v", i, parts)
			}
		default:
			t.Fatal("unexpected extra call")
		}
		return "answer", nil
	}}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "note.txt"), []byte("first\nsecond\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var err error
	session, err = NewSession(Options{Interactive: true, Provider: p, ProviderID: "mock", Model: "demo", SessionDir: t.TempDir(), CheckpointDir: t.TempDir(), Host: agent.NewLocalHostEnv(root, false, true), Config: config.DefaultNativeAgentConfig(), OnEvent: func(e Event) {
		if e.Kind == EventUserMessageInjected {
			order = append(order, e.Text)
		}
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	if _, err := session.Prompt(context.Background(), "ask", nil, nil); err != nil {
		t.Fatal(err)
	}
	if strings.Join(order, ",") != "now,later" || len(p.reqs()) != 3 {
		t.Fatal(order)
	}
}

func TestPlanSyncReminderOnStaleToolBatch(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("hello\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var events []Event
	p := &funcProvider{fn: func(i int, req llm.StreamRequest) (string, []llm.ContentPart) {
		switch i {
		case 0:
			return "", []llm.ContentPart{
				toolCall("p1", "update_plan", `{"entries":[{"content":"Inspect files","status":"in_progress"},{"content":"Edit code","status":"pending"},{"content":"Verify","status":"pending"}]}`),
			}
		case 1:
			// Immediately after update_plan, no duplicate [Dodo plan] reminder should be appended.
			lastTool := req.Messages[len(req.Messages)-1]
			if strings.Contains(lastTool.Parts[len(lastTool.Parts)-1].Text, "[Dodo plan]") {
				t.Fatalf("unexpected reminder right after update_plan: %q", lastTool.Parts[len(lastTool.Parts)-1].Text)
			}
			// Stale round 1 (read-only).
			return "", []llm.ContentPart{
				toolCall("r1a", "Read", `{"file_path":"a.txt"}`),
			}
		case 2:
			lastTool := req.Messages[len(req.Messages)-1]
			if strings.Contains(lastTool.Parts[len(lastTool.Parts)-1].Text, "[Dodo plan]") {
				t.Fatalf("stale read-only round 1 should be throttled: %q", lastTool.Parts[len(lastTool.Parts)-1].Text)
			}
			// Stale round 2 (read-only).
			return "", []llm.ContentPart{
				toolCall("r1b", "Read", `{"file_path":"a.txt"}`),
			}
		case 3:
			lastTool := req.Messages[len(req.Messages)-1]
			if strings.Contains(lastTool.Parts[len(lastTool.Parts)-1].Text, "[Dodo plan]") {
				t.Fatalf("stale read-only round 2 should be throttled: %q", lastTool.Parts[len(lastTool.Parts)-1].Text)
			}
			// Stale round 3 (read-only) -> triggers reminder.
			return "", []llm.ContentPart{
				toolCall("r1c", "Read", `{"file_path":"a.txt"}`),
			}
		case 4:
			// After 3 stale read-only batches with an incomplete plan, tool_result must remind the model.
			lastTool := req.Messages[len(req.Messages)-1]
			got := lastTool.Parts[len(lastTool.Parts)-1].Text
			if !strings.Contains(got, "[Dodo plan] Active progress: 0/3 completed") ||
				!strings.Contains(got, `"Inspect files"`) || !strings.Contains(got, `"Edit code"`) {
				t.Fatalf("expected [Dodo plan] reminder in tool_result, got: %q", got)
			}
			// Model responds by batching update_plan (step 1 completed, step 2 in_progress) with Read.
			return "", []llm.ContentPart{
				toolCall("p2", "update_plan", `{"entries":[{"content":"Inspect files","status":"completed"},{"content":"Edit code","status":"in_progress"},{"content":"Verify","status":"pending"}]}`),
				toolCall("r2", "Read", `{"file_path":"a.txt"}`),
			}
		case 5:
			// Batch included update_plan, so no reminder should be appended to r2.
			lastTool := req.Messages[len(req.Messages)-1]
			if strings.Contains(lastTool.Parts[len(lastTool.Parts)-1].Text, "[Dodo plan]") {
				t.Fatalf("unexpected reminder when batch updated plan: %q", lastTool.Parts[len(lastTool.Parts)-1].Text)
			}
			// Complete all steps.
			return "", []llm.ContentPart{
				toolCall("p3", "update_plan", `{"entries":[{"content":"Inspect files","status":"completed"},{"content":"Edit code","status":"completed"},{"content":"Verify","status":"completed"}]}`),
			}
		case 6:
			// Once all steps are completed, further tool calls must NOT get a reminder.
			return "", []llm.ContentPart{
				toolCall("r3", "Read", `{"file_path":"a.txt"}`),
			}
		case 7:
			lastTool := req.Messages[len(req.Messages)-1]
			if strings.Contains(lastTool.Parts[len(lastTool.Parts)-1].Text, "[Dodo plan]") {
				t.Fatalf("unexpected reminder after all plan steps completed: %q", lastTool.Parts[len(lastTool.Parts)-1].Text)
			}
			return "all done", nil
		default:
			t.Fatalf("unexpected llm call %d", i)
			return "", nil
		}
	}}
	s, err := NewSession(Options{
		Interactive:   true,
		Provider:      p,
		ProviderID:    "mock",
		Model:         "demo",
		SessionDir:    t.TempDir(),
		CheckpointDir: t.TempDir(),
		Host:          agent.NewLocalHostEnv(root, false, true),
		Config:        config.DefaultNativeAgentConfig(),
		OnEvent:       func(e Event) { events = append(events, e) },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	if _, err := s.Prompt(context.Background(), "work", nil, nil); err != nil {
		t.Fatal(err)
	}

	var planUpdates int
	for _, ev := range events {
		if ev.Kind == EventPlanUpdate {
			planUpdates++
		}
		// Reminder must only go to the model's tool_result, never pollute EventToolDone in the UI.
		if ev.Kind == EventToolDone && strings.Contains(ev.Text, "[Dodo plan]") {
			t.Fatalf("plan reminder leaked into EventToolDone UI text: %q", ev.Text)
		}
	}
	if planUpdates != 3 {
		t.Fatalf("expected 3 incremental EventPlanUpdate events, got %d", planUpdates)
	}
}

func TestPlanSyncReminderThrottlingErrorsAndPruning(t *testing.T) {
	// 1. Pruned results must strip trailing [Dodo plan] so JSON & command tails stay intact.
	subJSON := `{"status":"completed","stopReason":"end_turn","report":"found root cause in handler.go"}`
	subPruned := prunedResult(llm.ContentPart{
		Type:     "tool_result",
		ToolName: "spawn_subagent",
		Text:     subJSON + "\n\n" + planReminderPrefix + " Active progress: 0/2 completed.",
	}, nil)
	if !strings.Contains(subPruned, "completed end_turn\nfound root cause in handler.go") {
		t.Fatalf("expected spawn_subagent JSON parsed cleanly despite plan reminder, got: %q", subPruned)
	}
	bashPruned := prunedResult(llm.ContentPart{
		Type:     "tool_result",
		ToolName: "Bash",
		Text:     strings.Repeat("build line\n", 40) + "REAL_TEST_TAIL_MARKER\n\n" + planReminderPrefix + " Active progress: 0/2 completed.",
	}, nil)
	if !strings.Contains(bashPruned, "REAL_TEST_TAIL_MARKER") || strings.Contains(bashPruned, planReminderPrefix) {
		t.Fatalf("expected Bash pruned tail to preserve real command tail, got: %q", bashPruned)
	}
	midFile := "header\n\n" + planReminderPrefix + " literal text inside file\nTRAILING_FILE_CONTENT"
	if got := stripPlanSyncReminder(midFile); got != midFile {
		t.Fatalf("stripPlanSyncReminder must not strip mid-file occurrences, got: %q", got)
	}

	// 2. Failed-only batches do not nudge, read-only stale rounds wait until round 3,
	// and an edit triggers a reminder starting at round 2.
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("hello\n"), 0600); err != nil {
		t.Fatal(err)
	}
	p := &funcProvider{fn: func(i int, req llm.StreamRequest) (string, []llm.ContentPart) {
		switch i {
		case 0:
			return "", []llm.ContentPart{
				toolCall("p1", "update_plan", `{"entries":[{"content":"Read","status":"in_progress"},{"content":"Edit","status":"pending"}]}`),
			}
		case 1:
			// Failed-only tool batch: must NOT trigger reminder.
			return "", []llm.ContentPart{
				toolCall("bad", "Read", `{"file_path":"missing.txt"}`),
			}
		case 2:
			last := req.Messages[len(req.Messages)-1].Parts[0].Text
			if strings.Contains(last, planReminderPrefix) {
				t.Fatalf("failed-only batch should not receive plan reminder: %q", last)
			}
			// Stale round 1 (success, read-only): throttled.
			return "", []llm.ContentPart{
				toolCall("r1", "Read", `{"file_path":"a.txt"}`),
			}
		case 3:
			last := req.Messages[len(req.Messages)-1].Parts[0].Text
			if strings.Contains(last, planReminderPrefix) {
				t.Fatalf("stale round 1 should be throttled: %q", last)
			}
			// Stale round 2 (edit): SHOULD remind and reset counter.
			return "", []llm.ContentPart{
				toolCall("e1", "Edit", `{"file_path":"a.txt","old_string":"hello","new_string":"world"}`),
			}
		case 4:
			last := req.Messages[len(req.Messages)-1].Parts[0].Text
			if !strings.Contains(last, planReminderPrefix) {
				t.Fatalf("stale round 2 with edit should receive plan reminder: %q", last)
			}
			// Counter reset: next read-only round should stay quiet.
			return "", []llm.ContentPart{
				toolCall("r2", "Read", `{"file_path":"a.txt"}`),
			}
		case 5:
			last := req.Messages[len(req.Messages)-1].Parts[0].Text
			if strings.Contains(last, planReminderPrefix) {
				t.Fatalf("round 1 after reset should be throttled: %q", last)
			}
			return "done", nil
		default:
			t.Fatalf("unexpected llm call %d", i)
			return "", nil
		}
	}}
	s, err := NewSession(Options{
		Interactive:   true,
		Provider:      p,
		ProviderID:    "mock",
		Model:         "demo",
		SessionDir:    t.TempDir(),
		CheckpointDir: t.TempDir(),
		Host:          agent.NewLocalHostEnv(root, false, true),
		Config:        config.DefaultNativeAgentConfig(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Prompt(context.Background(), "work", nil, nil); err != nil {
		t.Fatal(err)
	}
}
