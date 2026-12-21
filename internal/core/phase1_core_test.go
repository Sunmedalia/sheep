package core

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"dodo/internal/acp"
	"dodo/internal/agent/harness"
	"dodo/internal/agent/llm"
	"dodo/internal/config"
	"dodo/internal/workspace"
)

func TestMCPAllowAlwaysMatchesDifferentRawInputWhileBashRemainsExact(t *testing.T) {
	root := t.TempDir()
	cfg := config.Default()
	ctrl := NewAgentController(root, cfg, workspace.NewLocalBackend(), nil, nil)
	defer ctrl.Close()

	// 1. Grant "Allow always" for MCP tool docs/query_docs with arg {"q":"first"}.
	mcpReq1 := acp.RequestPermissionParams{
		ToolCall: acp.ToolCallSummary{
			ToolCallID: "mcp-mcp__docs__query_docs",
			Title:      "MCP docs/query_docs",
			Kind:       "read",
			RawInput:   json.RawMessage(`{"q":"first"}`),
		},
		Options: []acp.PermissionOption{
			{OptionID: "allow_once", Name: "Allow once", Kind: acp.PermissionAllowOnce},
			{OptionID: "allow_always", Name: "Allow always (this MCP tool)", Kind: acp.PermissionAllowAlways},
			{OptionID: "reject_once", Name: "Reject", Kind: acp.PermissionRejectOnce},
		},
	}
	done1 := make(chan acp.RequestPermissionResult, 1)
	go func() {
		res, _ := ctrl.requestPermission(context.Background(), mcpReq1)
		done1 <- res
	}()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		ctrl.mu.RLock()
		var permID string
		if len(ctrl.permissions) == 1 {
			permID = ctrl.permissions[0].ID
		}
		ctrl.mu.RUnlock()
		if permID != "" {
			ctrl.ResolvePermission(permID, "allow_always")
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	res1 := <-done1
	if res1.Outcome.OptionID != "allow_always" {
		t.Fatalf("first MCP approval failed: %+v", res1)
	}

	// 2. Call the SAME MCP tool with DIFFERENT arguments: must auto-approve!
	mcpReq2 := mcpReq1
	mcpReq2.ToolCall.RawInput = json.RawMessage(`{"q":"second-different-query"}`)
	res2, err := ctrl.requestPermission(context.Background(), mcpReq2)
	if err != nil || res2.Outcome.OptionID != "allow_always" {
		t.Fatalf("expected MCP Allow always to auto-approve different args, got res=%+v err=%v", res2, err)
	}

	// 3. Verify rule key for Bash still includes exact RawInput.
	k1 := permissionRuleKeyForCall("native-bash-1", "execute", "Run [MEDIUM]: go test", `{"command":"go test"}`)
	k2 := permissionRuleKeyForCall("native-bash-2", "execute", "Run [MEDIUM]: go test", `{"command":"rm -rf ."}`)
	if k1 == k2 {
		t.Fatalf("Bash rule keys must remain bound to exact RawInput: %q == %q", k1, k2)
	}
}

type noopCoreProvider struct{}

func (noopCoreProvider) ID() string   { return "anthropic" }
func (noopCoreProvider) Kind() string { return "anthropic" }
func (noopCoreProvider) Capabilities() llm.ProviderCapabilities {
	return llm.ProviderCapabilities{SupportsTools: true}
}
func (noopCoreProvider) Stream(_ context.Context, _ llm.StreamRequest, _ func(llm.StreamEvent)) (llm.Usage, string, error) {
	return llm.Usage{}, "end_turn", nil
}

func TestResumeSessionReplaysFullTranscriptAndRejectsMissingID(t *testing.T) {
	// Isolate user config dir so tests never write into the developer's real Dodo session store.
	cfgHome := t.TempDir()
	t.Setenv("HOME", cfgHome)
	t.Setenv("XDG_CONFIG_HOME", cfgHome)
	t.Setenv("APPDATA", cfgHome)

	root := t.TempDir()
	cfg := testNativeConfig("anthropic", "claude-sonnet-4-5")
	ctrl := NewAgentController(root, cfg, workspace.NewLocalBackend(), nil, nil)
	ctrl.SetProviderFactory(func(_ string, _ config.LLMProviderConfig, _, _ string) (llm.Provider, error) {
		return noopCoreProvider{}, nil
	})
	defer ctrl.Close()

	// Missing session ID must return an error without creating an empty session file.
	if err := ctrl.ResumeSession("does-not-exist-999"); err == nil {
		t.Fatal("expected error resuming non-existent session ID")
	}

	// Create a real persisted session with long (>400B) messages, leading harness scaffolding, thinking, and tool calls.
	store, err := harness.OpenSessionStore("", root, "full-replay-test")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = harness.DeleteSession("", root, "full-replay-test", "") }()

	longUser := "USER_START " + strings.Repeat("u", 500) + " USER_END"
	longThink := "THINK_START " + strings.Repeat("t", 400) + " THINK_END"
	longAssist := "ASSIST_START " + strings.Repeat("a", 600) + " ASSIST_END"
	uMsg := llm.Message{Role: llm.RoleUser, Parts: []llm.ContentPart{
		{Type: "text", Text: "[INTERNAL_SCAFFOLDING_DO_NOT_DISPLAY] @main.go context"},
		{Type: "text", Text: longUser},
	}}
	aMsg := llm.Message{Role: llm.RoleAssistant, Parts: []llm.ContentPart{
		{Type: "thinking", Text: longThink, Signature: "sig"},
		{Type: "tool_use", ToolCallID: "tc1", ToolName: "Read", Input: json.RawMessage(`{"file_path":"main.go"}`)},
		{Type: "text", Text: longAssist},
	}}
	tMsg := llm.Message{Role: llm.RoleTool, Parts: []llm.ContentPart{
		{Type: "tool_result", ToolCallID: "tc1", ToolName: "Read", Text: "1\tpackage main", IsError: false},
	}}
	_, _ = store.Append(harness.SessionNode{Kind: harness.NodeMessage, Message: &uMsg})
	_, _ = store.Append(harness.SessionNode{Kind: harness.NodeMessage, Message: &aMsg})
	_, _ = store.Append(harness.SessionNode{Kind: harness.NodeMessage, Message: &tMsg})

	if err := ctrl.ResumeSession("full-replay-test"); err != nil {
		t.Fatalf("ResumeSession failed: %v", err)
	}

	ctrl.mu.RLock()
	items := append([]TranscriptItem(nil), ctrl.items...)
	ctrl.mu.RUnlock()
	foundUser, foundThink, foundAssist, foundTool := false, false, false, false
	for _, it := range items {
		switch it.Kind {
		case ItemUser:
			if strings.Contains(it.Text, "INTERNAL_SCAFFOLDING_DO_NOT_DISPLAY") {
				t.Fatalf("ResumeSession leaked internal user scaffolding into ItemUser bubble: %q", it.Text)
			}
			if strings.Contains(it.Text, "USER_END") {
				foundUser = true
			}
		case ItemThinking:
			if strings.Contains(it.Text, "THINK_END") {
				foundThink = true
			}
		case ItemAssistant:
			if strings.Contains(it.Text, "ASSIST_END") {
				foundAssist = true
			}
		case ItemToolCall:
			if it.ToolName == "Read" && strings.Contains(it.Detail, "package main") {
				foundTool = true
			}
		}
	}
	if !foundUser || !foundThink || !foundAssist || !foundTool {
		t.Fatalf("lossy resume replay: user=%v think=%v assist=%v tool=%v", foundUser, foundThink, foundAssist, foundTool)
	}
}

func TestHotReloadAndModelSwitchRebuildCompactionAndFallbacks(t *testing.T) {
	cfgHome := t.TempDir()
	t.Setenv("HOME", cfgHome)
	t.Setenv("XDG_CONFIG_HOME", cfgHome)
	t.Setenv("APPDATA", cfgHome)

	root := t.TempDir()
	cfg := testNativeConfig("anthropic", "claude-sonnet-4-5")

	var createdMu sync.Mutex
	created := map[string]int{}
	ctrl := NewAgentController(root, cfg, workspace.NewLocalBackend(), nil, nil)
	ctrl.SetProviderFactory(func(id string, _ config.LLMProviderConfig, _, _ string) (llm.Provider, error) {
		createdMu.Lock()
		created[id]++
		createdMu.Unlock()
		return noopCoreProvider{}, nil
	})
	defer ctrl.Close()

	// Create a persisted session and resume it so ctrl holds a live nativeRunner.
	store, err := harness.OpenSessionStore("", root, "hot-reload-test")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = harness.DeleteSession("", root, "hot-reload-test", "") }()
	uMsg := llm.Message{Role: llm.RoleUser, Parts: []llm.ContentPart{{Type: "text", Text: "hello"}}}
	_, _ = store.Append(harness.SessionNode{Kind: harness.NodeMessage, Message: &uMsg})
	if err := ctrl.ResumeSession("hot-reload-test"); err != nil {
		t.Fatalf("ResumeSession failed: %v", err)
	}

	// Hot-reload config adding a separate CompactionProvider (openai) and FallbackModels (gemini).
	cfg2 := cfg
	cfg2.NativeAgent.CompactionProvider = "openai"
	cfg2.NativeAgent.CompactionModel = "gpt-5-mini"
	cfg2.NativeAgent.FallbackModels = []config.FallbackTarget{{Provider: "gemini", Model: "gemini-3-flash"}}
	ctrl.UpdateConfig(cfg2)
	createdMu.Lock()
	openaiCnt, geminiCnt := created["openai"], created["gemini"]
	createdMu.Unlock()
	if openaiCnt == 0 || geminiCnt == 0 {
		t.Fatalf("UpdateConfig did not rebuild compaction/fallback providers: openai=%d gemini=%d", openaiCnt, geminiCnt)
	}

	// SetNativeProviderModel must also refresh compaction/fallback wiring for the new active provider.
	beforeGemini := geminiCnt
	if err := ctrl.SetNativeProviderModel("openai", "gpt-5.2"); err != nil {
		t.Fatalf("SetNativeProviderModel failed: %v", err)
	}
	createdMu.Lock()
	afterGemini := created["gemini"]
	createdMu.Unlock()
	if afterGemini <= beforeGemini {
		t.Fatalf("SetNativeProviderModel did not refresh fallback providers: before=%d after=%d", beforeGemini, afterGemini)
	}
}

func TestRequestPermissionPreservesFullDetailForLongCommands(t *testing.T) {
	root := t.TempDir()
	ctrl := NewAgentController(root, config.Default(), workspace.NewLocalBackend(), nil, nil)
	defer ctrl.Close()

	longCmd := "rm -rf /tmp/build-cache && " + strings.Repeat("echo step-with-long-argument-segment && ", 15) + "echo FINAL_UNTRUNCATED_MARKER"
	rawIn, err := json.Marshal(map[string]any{
		"command": longCmd,
		"cwd":     root,
		"risk":    "high",
		"reason":  "destructive delete",
	})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan acp.RequestPermissionResult, 1)
	go func() {
		res, _ := ctrl.RequestPermission(context.Background(), acp.RequestPermissionParams{
			ToolCall: acp.ToolCallSummary{
				ToolCallID: "native-cmd-long",
				Title:      "Run [HIGH]: " + longCmd,
				Kind:       "execute",
				RawInput:   rawIn,
			},
			Options: []acp.PermissionOption{
				{OptionID: "allow_once", Name: "Allow once", Kind: acp.PermissionAllowOnce},
				{OptionID: "reject_once", Name: "Reject", Kind: acp.PermissionRejectOnce},
			},
		})
		done <- res
	}()

	var got *PendingPermission
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		snap := ctrl.Snapshot()
		if len(snap.Permissions) == 1 {
			got = snap.Permissions[0]
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got == nil {
		t.Fatal("timed out waiting for pending permission")
	}
	if !strings.HasSuffix(got.Detail, "…") {
		t.Fatalf("expected inline Detail summary to be truncated with ellipsis, got %q", got.Detail)
	}
	if got.FullDetail != string(rawIn) {
		t.Fatalf("expected FullDetail to preserve full RawInput (%d bytes), got %d bytes", len(rawIn), len(got.FullDetail))
	}
	if got.Risk != "high" {
		t.Fatalf("expected extracted Risk='high', got %q", got.Risk)
	}
	if !ctrl.ResolvePermission(got.ID, "reject") {
		t.Fatal("expected ResolvePermission reject to succeed")
	}
	res := <-done
	if res.Outcome.OptionID != "reject_once" {
		t.Fatalf("unexpected outcome: %+v", res)
	}
}
