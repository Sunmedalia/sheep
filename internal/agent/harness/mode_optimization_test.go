package harness

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dodo/internal/acp"
	"dodo/internal/agent"
	"dodo/internal/agent/llm"
	"dodo/internal/config"
)

func TestReviewModeRemovedAndBypassCrossWorkspaceNoPrompts(t *testing.T) {
	// Approval fixtures must live outside the system temporary directory.
	cache, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(cache, 0700); err != nil {
		t.Fatal(err)
	}
	base, err := os.MkdirTemp(cache, "dodo-review-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	ws := filepath.Join(base, "ws")
	other := filepath.Join(base, "other")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	otherFile := filepath.Join(other, "ext.txt")
	if err := os.WriteFile(otherFile, []byte("external-content\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// AvailableModes and AvailableCommands must exclude "review".
	modes := AvailableModes("auto")
	if len(modes.AvailableModes) != 4 {
		t.Fatalf("expected 4 modes (auto, plan, ask, bypass), got %+v", modes.AvailableModes)
	}
	for _, m := range modes.AvailableModes {
		if m.ID == "review" {
			t.Fatalf("review mode must not appear in AvailableModes: %+v", modes.AvailableModes)
		}
	}
	for _, cmd := range AvailableCommands() {
		if cmd.Name == "review" {
			t.Fatalf("/review slash command must not appear in AvailableCommands")
		}
	}

	host := agent.NewLocalHostEnv(ws, false, false)
	var permTitles []string
	host.PermissionFn = func(_ context.Context, req acp.RequestPermissionParams) (acp.RequestPermissionResult, error) {
		permTitles = append(permTitles, req.ToolCall.Title)
		return acp.SelectedPermissionResult("allow_once"), nil
	}

	readInput, _ := json.Marshal(map[string]any{"file_path": otherFile})
	writeInput, _ := json.Marshal(map[string]any{"file_path": filepath.Join(other, "written.txt"), "content": "ok\n"})
	bashInput, _ := json.Marshal(map[string]any{"command": "cat " + otherFile})

	prov := &scriptedProvider{
		id: "mock",
		steps: []scriptedStep{
			{
				toolCalls: []llm.ContentPart{
					{Type: "tool_use", ToolCallID: "c1", ToolName: "Read", Input: readInput},
					{Type: "tool_use", ToolCallID: "c2", ToolName: "Write", Input: writeInput},
					{Type: "tool_use", ToolCallID: "c3", ToolName: "Bash", Input: bashInput},
				},
				stopReason: "tool_use",
			},
			{
				text:       "all cross-workspace operations approved and completed",
				stopReason: "end_turn",
			},
		},
	}

	cfg := config.DefaultNativeAgentConfig()
	cfg.DefaultMode = "bypass"
	sess := newTestSession(t, host, prov, cfg, nil)

	// Legacy "review" mode normalizes to strictly read-only "ask" (never writable).
	if err := sess.SetMode("review"); err != nil {
		t.Fatalf("SetMode(\"review\") legacy migration failed: %v", err)
	}
	if sess.Mode() != "ask" {
		t.Fatalf("expected legacy review mode to normalize to ask, got %q", sess.Mode())
	}
	if err := sess.SetMode("bypass"); err != nil {
		t.Fatal(err)
	}

	// Resuming a historical session JSONL whose last turn used "review" must
	// restore to read-only "ask" (never escalating to writable "auto").
	histDir := t.TempDir()
	store, err := OpenSessionStore(histDir, ws, "legacy-review-sess")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Append(SessionNode{
		Kind:    NodeMessage,
		Mode:    "review",
		Message: &llm.Message{Role: llm.RoleUser, Parts: []llm.ContentPart{{Type: "text", Text: "old review turn"}}},
	}); err != nil {
		t.Fatal(err)
	}
	resumed, err := NewSession(Options{
		Host:          host,
		SessionDir:    histDir,
		CheckpointDir: t.TempDir(),
		SessionID:     "legacy-review-sess",
		ProviderID:    "mock",
		Provider:      prov,
		Model:         "claude-sonnet-4-5",
		Config:        config.DefaultNativeAgentConfig(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer resumed.Close()
	if resumed.Mode() != "ask" {
		t.Fatalf("resumed legacy review session escalated to %q, want read-only \"ask\"", resumed.Mode())
	}

	// System prompt in bypass mode must describe automatic cross-workspace operations.
	secs := BuildSystemSections("bypass", host, ProjectMemory{}, "")
	if len(secs) < 3 || !strings.Contains(secs[2].Text, "without approval") {
		t.Fatalf("expected bypass mode directive to describe bypass permissions, got: %+v", secs)
	}

	stop, err := sess.Prompt(context.Background(), "inspect and update external workspace", nil, nil)
	if err != nil || stop != "end_turn" {
		t.Fatalf("Prompt = (%q, %v)", stop, err)
	}
	if len(permTitles) != 0 {
		t.Fatalf("expected no approval prompts (Read, Write, Bash), got %d: %v", len(permTitles), permTitles)
	}
	if b, err := os.ReadFile(filepath.Join(other, "written.txt")); err != nil || string(b) != "ok\n" {
		t.Fatalf("cross-workspace write failed: err=%v content=%q", err, string(b))
	}
	// Workspace checkpoints must NOT include cross-workspace writes so /rewind stays workspace-safe.
	if cps := sess.Checkpoints(); len(cps) != 0 {
		t.Fatalf("expected 0 workspace checkpoints for cross-workspace-only writes, got %+v", cps)
	}
}

func TestModeChangeDuringStreamBlocksPendingWrite(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "blocked.txt")
	args, _ := json.Marshal(map[string]string{"file_path": path, "content": "blocked"})
	var sess *Session
	prov := &eventProvider{steps: []func(func(llm.StreamEvent)) (string, error){
		func(on func(llm.StreamEvent)) (string, error) {
			on(llm.StreamEvent{Kind: llm.EventToolCallStart, ToolCallID: "w", ToolName: "Write"})
			if err := sess.SetMode("plan"); err != nil {
				return "", err
			}
			on(llm.StreamEvent{Kind: llm.EventToolCallDone, ToolCallID: "w", ToolName: "Write", Args: args})
			return "tool_use", nil
		},
		textStep("Write blocked."),
	}}
	cfg := config.DefaultNativeAgentConfig()
	cfg.DefaultMode = "auto"
	sess = newTestSession(t, agent.NewLocalHostEnv(root, false, false), prov, cfg, nil)
	if _, err := sess.Prompt(context.Background(), "write a file", nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("write was not blocked: %v", err)
	}
	if len(prov.requests) != 1 {
		t.Fatal("unexpected retry after mode denial")
	}
	data, _ := json.Marshal(sess.store.ActiveMessages())
	if !strings.Contains(string(data), "disabled in plan mode") {
		t.Fatalf("missing plan denial: %s", data)
	}
}

type modeSwitchHost struct {
	agent.HostEnv
	session *Session
}

func (h *modeSwitchHost) WriteWorkspaceText(ctx context.Context, path, content, name string, cond agent.WriteCondition) (agent.WriteOutcome, error) {
	if err := h.session.SetMode("ask"); err != nil {
		return agent.WriteOutcome{}, err
	}
	return h.HostEnv.WriteWorkspaceText(ctx, path, content, name, cond)
}

func TestModeChangeBetweenSerialWrites(t *testing.T) {
	root := t.TempDir()
	write := func(id string) llm.ContentPart {
		args, err := json.Marshal(map[string]string{"file_path": filepath.Join(root, id), "content": id})
		if err != nil {
			t.Fatal(err)
		}
		return llm.ContentPart{Type: "tool_use", ToolCallID: id, ToolName: "Write", Input: args}
	}
	prov := &scriptedProvider{id: "mock", steps: []scriptedStep{
		{toolCalls: []llm.ContentPart{write("first"), write("second")}, stopReason: "tool_use"},
		{text: "Done.", stopReason: "end_turn"},
	}}
	cfg := config.DefaultNativeAgentConfig()
	cfg.DefaultMode = "bypass"
	host := &modeSwitchHost{HostEnv: agent.NewLocalHostEnv(root, false, false)}
	sess := newTestSession(t, host, prov, cfg, nil)
	host.session = sess
	if _, err := sess.Prompt(context.Background(), "write two files", nil, nil); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(root, "first")); err != nil || string(data) != "first" {
		t.Fatalf("in-flight write did not finish: %q, %v", data, err)
	}
	history := sess.store.ActiveMessages()
	last := history[len(history)-1]
	if last.Role != llm.RoleAssistant || len(last.Parts) == 0 || !strings.Contains(last.Parts[0].Text, "first") {
		t.Fatalf("denial should report prior edits: %+v", last)
	}
	if _, err := os.Stat(filepath.Join(root, "second")); !os.IsNotExist(err) {
		t.Fatalf("second write should be blocked in ask mode: %v", err)
	}
}
