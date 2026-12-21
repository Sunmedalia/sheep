package harness

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"dodo/internal/agent"
	"dodo/internal/agent/llm"
	"dodo/internal/agent/tools"
)

type fakeTargetOSHost struct {
	*agent.LocalHostEnv
	osName string
}

func (h *fakeTargetOSHost) TargetOS() string { return h.osName }

type dummyExecTool struct{}

func (dummyExecTool) Name() string            { return "Exec" }
func (dummyExecTool) Description() string     { return "Exec" }
func (dummyExecTool) Kind() string            { return "execute" }
func (dummyExecTool) ReadOnly() bool          { return false }
func (dummyExecTool) Schema() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (dummyExecTool) Execute(context.Context, *tools.ExecContext, json.RawMessage) tools.ToolOutput {
	return tools.ToolOutput{}
}

func TestLinuxSystemPromptGuidanceAndPrunedResults(t *testing.T) {
	root := t.TempDir()
	host := &fakeTargetOSHost{LocalHostEnv: agent.NewLocalHostEnv(root, false, true), osName: "linux"}
	sections := BuildSystemSections("auto", host, ProjectMemory{}, "")
	if len(sections) < 2 || !strings.Contains(sections[1].Text, "Linux: prefer ReadMany") || !strings.Contains(sections[1].Text, "Grep(path=<spill>)") {
		t.Fatalf("expected Linux guidance in section 1, got: %+v", sections)
	}

	// MicroCompact pruning retains file lists for ReadMany and action+path for Git.
	priorReadMany := []llm.Message{{
		Role: llm.RoleAssistant,
		Parts: []llm.ContentPart{{
			Type:       "tool_use",
			ToolCallID: "call-1",
			ToolName:   "ReadMany",
			Input:      json.RawMessage(`{"files":[{"file_path":"a.go"},{"file_path":"b.go"}]}`),
		}},
	}}
	prunedRM := prunedResult(llm.ContentPart{
		Type:       "tool_result",
		ToolCallID: "call-1",
		ToolName:   "ReadMany",
		Text:       strings.Repeat("line\n", 1000),
	}, priorReadMany)
	if !strings.Contains(prunedRM, "files=a.go,b.go") {
		t.Fatalf("expected ReadMany file hints preserved in prunedResult, got:\n%s", prunedRM)
	}

	priorGit := []llm.Message{{
		Role: llm.RoleAssistant,
		Parts: []llm.ContentPart{{
			Type:       "tool_use",
			ToolCallID: "call-2",
			ToolName:   "Git",
			Input:      json.RawMessage(`{"action":"diff","path":"internal/agent/runner_other.go"}`),
		}},
	}}
	prunedGit := prunedResult(llm.ContentPart{
		Type:       "tool_result",
		ToolCallID: "call-2",
		ToolName:   "Git",
		Text:       "diff --git a/x b/x\n" + strings.Repeat("+line\n", 1000) + "FINAL_MARKER",
	}, priorGit)
	if !strings.Contains(prunedGit, "diff internal/agent/runner_other.go") || !strings.Contains(prunedGit, "FINAL_MARKER") {
		t.Fatalf("expected Git action/path and tail preserved in prunedResult, got:\n%s", prunedGit)
	}
}

func TestIsParallelSafeExecCalls(t *testing.T) {
	reg := tools.DefaultRegistry()
	reg.Register(dummyExecTool{})
	root := t.TempDir()

	lowCall := llm.ContentPart{
		Type:       "tool_use",
		ToolCallID: "e1",
		ToolName:   "Exec",
		Input:      json.RawMessage(`{"program":"git","args":["status"]}`),
	}
	if !isParallelSafeToolCall(reg, lowCall, "", root, false, false) {
		t.Fatal("expected read-only Exec(git status) to be parallel-safe")
	}

	medCall := llm.ContentPart{
		Type:       "tool_use",
		ToolCallID: "e2",
		ToolName:   "Exec",
		Input:      json.RawMessage(`{"program":"go","args":["test","./..."]}`),
	}
	if isParallelSafeToolCall(reg, medCall, "", root, false, false) {
		t.Fatal("expected mutating/medium-risk Exec(go test) to run serially")
	}

	sensCall := llm.ContentPart{
		Type:       "tool_use",
		ToolCallID: "e3",
		ToolName:   "Exec",
		Input:      json.RawMessage(`{"program":"cat","args":[".env"]}`),
	}
	if isParallelSafeToolCall(reg, sensCall, "", root, false, false) {
		t.Fatal("expected sensitive-file Exec(cat .env) to run serially")
	}
}
