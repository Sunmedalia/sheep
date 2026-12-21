package harness

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"dodo/internal/agent"
	"dodo/internal/agent/llm"
	"dodo/internal/agent/tools"
	"dodo/internal/config"
)

type waitingWebTool struct {
	fakeTool
	started chan context.Context
}

func (w waitingWebTool) Execute(ctx context.Context, _ *tools.ExecContext, _ json.RawMessage) tools.ToolOutput {
	w.started <- ctx
	<-ctx.Done()
	return tools.ToolOutput{}
}

func TestWebPolicyRevokesParallelCalls(t *testing.T) {
	cfg := config.DefaultNativeAgentConfig()
	s := newTestSession(t, agent.NewLocalHostEnv(t.TempDir(), false, true), &captureProvider{id: "mock"}, cfg, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	started := make(chan context.Context, 2)
	done := make(chan tools.ToolOutput, 2)
	ec := &tools.ExecContext{BypassPermissions: true}
	for _, name := range []string{"web_search", "web_fetch"} {
		go func() {
			tool := waitingWebTool{fakeTool{name: name, ro: true}, started}
			done <- s.runToolGated(ctx, tool, llm.ContentPart{ToolName: name}, ec, nil)
		}()
	}
	var runs []context.Context
	for range 2 {
		select {
		case run := <-started:
			runs = append(runs, run)
		case <-ctx.Done():
			t.Fatal("web calls did not start")
		}
	}
	for _, enabled := range []bool{false, true} {
		cfg.Web.Enabled = &enabled
		s.UpdateRuntimeConfig(cfg, config.LLMProviderConfig{})
	}
	for _, run := range runs {
		if run.Err() != context.Canceled || ctx.Err() != nil {
			t.Fatalf("run=%v parent=%v", run.Err(), ctx.Err())
		}
		select {
		case out := <-done:
			if !out.IsError {
				t.Fatal("revoked call reported success")
			}
		case <-ctx.Done():
			t.Fatal("revoked call did not return")
		}
	}
}

func TestWebParallelPermissionGatingAndSetModeRevocation(t *testing.T) {
	reg := tools.DefaultRegistry()
	root := t.TempDir()
	for _, name := range []string{"web_search", "web_fetch"} {
		call := llm.ContentPart{ToolName: name, Input: json.RawMessage(`{}`)}
		if !isParallelSafeToolCall(reg, call, "", root, false, false) {
			t.Fatalf("%s without permission requirement should be parallel-safe", name)
		}
		if isParallelSafeToolCall(reg, call, "", root, false, true) {
			t.Fatalf("%s with permission requirement must be serial in non-bypass mode", name)
		}
		if !isParallelSafeToolCall(reg, call, "", root, true, true) {
			t.Fatalf("%s in bypass mode should be parallel-safe", name)
		}
	}

	cfg := config.DefaultNativeAgentConfig()
	cfg.Web.RequirePermission = true
	s := newTestSession(t, agent.NewLocalHostEnv(root, false, true), &captureProvider{id: "mock"}, cfg, nil)
	if err := s.SetMode("bypass"); err != nil {
		t.Fatal(err)
	}
	started := make(chan context.Context, 1)
	done := make(chan tools.ToolOutput, 1)
	go func() {
		tool := waitingWebTool{fakeTool{name: "web_search", ro: true}, started}
		done <- s.runToolGated(t.Context(), tool, llm.ContentPart{ToolName: "web_search"}, &tools.ExecContext{BypassPermissions: true}, nil)
	}()
	run := <-started
	if err := s.SetMode("auto"); err != nil {
		t.Fatal(err)
	}
	if run.Err() != context.Canceled {
		t.Fatalf("expected leaving bypass mode to cancel in-flight web call, got %v", run.Err())
	}
	if out := <-done; !out.IsError {
		t.Fatalf("expected canceled web call error output, got %+v", out)
	}
}

func TestSubagentReappliesWebPolicyPerStep(t *testing.T) {
	cfg := config.DefaultNativeAgentConfig()
	prov := &funcProvider{}
	s := newTestSession(t, agent.NewLocalHostEnv(t.TempDir(), false, true), prov, cfg, nil)

	prov.fn = func(step int, req llm.StreamRequest) (string, []llm.ContentPart) {
		hasWeb := false
		for _, spec := range req.Tools {
			if spec.Name == "web_search" || spec.Name == "web_fetch" {
				hasWeb = true
			}
		}
		if step == 0 {
			if !hasWeb {
				t.Fatal("step 0 should include web tools")
			}
			disabled := false
			nextCfg := s.runtimeConfigSnapshot()
			nextCfg.Web.Enabled = &disabled
			s.UpdateRuntimeConfig(nextCfg, config.LLMProviderConfig{})
			return "", []llm.ContentPart{
				{Type: "tool_use", ToolCallID: "tc-1", ToolName: "Read", Input: json.RawMessage(`{"file_path":"missing.txt"}`)},
			}
		}
		if hasWeb {
			t.Fatal("step 1 should have removed web tools after disable")
		}
		foundDisabledMsg := false
		for _, sec := range req.SystemSections {
			if strings.Contains(sec.Text, "Native web access is disabled") {
				foundDisabledMsg = true
			}
		}
		if !foundDisabledMsg {
			t.Fatal("step 1 should inject disabled web notice into subagent system sections")
		}
		return "done", nil
	}

	var res SubagentResult
	_, err := s.runSubagentTurn(t.Context(), "turn-sub-web", "auto", s.runtimeConfigSnapshot(), tools.SubagentRequest{
		Role:     "explore",
		Prompt:   "check web policy",
		MaxSteps: 3,
	}, &res)
	if err != nil {
		t.Fatal(err)
	}
}

type inspectWebBypassTool struct{ fakeTool }

func (inspectWebBypassTool) Execute(_ context.Context, ec *tools.ExecContext, _ json.RawMessage) tools.ToolOutput {
	return tools.ToolOutput{Text: func() string {
		if ec.BypassPermissions {
			return "bypass=true"
		}
		return "bypass=false"
	}()}
}

func TestExecuteWebToolDowngradesStaleBypassContext(t *testing.T) {
	cfg := config.DefaultNativeAgentConfig()
	s := newTestSession(t, agent.NewLocalHostEnv(t.TempDir(), false, true), &captureProvider{id: "mock"}, cfg, nil)
	if err := s.SetMode("bypass"); err != nil {
		t.Fatal(err)
	}
	staleEC := &tools.ExecContext{BypassPermissions: true}
	if err := s.SetMode("auto"); err != nil {
		t.Fatal(err)
	}
	out := s.executeWebTool(t.Context(), inspectWebBypassTool{fakeTool{name: "web_search", ro: true}}, staleEC, nil)
	if out.IsError || out.Text != "bypass=false" {
		t.Fatalf("expected executeWebTool to downgrade BypassPermissions, got %+v", out)
	}
	if !staleEC.BypassPermissions {
		t.Fatal("executeWebTool should not mutate caller ExecContext")
	}
}
