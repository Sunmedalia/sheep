package eval

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dodo/internal/agent"
	"dodo/internal/agent/harness"
	"dodo/internal/agent/llm"
	"dodo/internal/agent/tools"
)

// TestLinuxEfficiencyEvalScenarios verifies deterministic token-efficiency and
// single-turn workflows introduced for Linux: ReadMany batching and direct Grep
// over truncated command spill files.
func TestLinuxEfficiencyEvalScenarios(t *testing.T) {
	reg := tools.DefaultRegistry()
	reg.Register(tools.ReadManyTool{})
	reg.Register(tools.FileInfoTool{})

	// Scenario 1: Single ReadMany turn replaces 3 separate Read round-trips.
	readManyProv := &replayProvider{
		id: "eval-linux-readmany",
		steps: []replayStep{
			{
				toolCalls: []llm.ContentPart{{
					Type:       "tool_use",
					ToolCallID: "rm-1",
					ToolName:   "ReadMany",
					Input:      json.RawMessage(`{"files":[{"file_path":"a.go"},{"file_path":"b.go"},{"file_path":"c.go"}]}`),
				}},
			},
			{
				text: "Inspected a.go, b.go, and c.go in one batch.",
			},
		},
	}

	res := runScenario(context.Background(), Scenario{
		Name:     "linux_readmany_single_turn",
		Registry: reg,
		Mode:     "ask",
		Prompt:   "Summarize a.go, b.go, and c.go.",
		InitialFiles: map[string]string{
			"a.go": "package p\nfunc A() int { return 1 }\n",
			"b.go": "package p\nfunc B() int { return 2 }\n",
			"c.go": "package p\nfunc C() int { return 3 }\n",
		},
		Provider: readManyProv,
		Verify: func(_ string, sess *harness.Session, events []harness.Event) error {
			if sess.RequestMetrics().ModelRequests != 2 {
				return fmt.Errorf("expected 2 model requests (1 ReadMany + final), got %d", sess.RequestMetrics().ModelRequests)
			}
			for _, ev := range events {
				if ev.Kind == harness.EventToolDone && ev.ToolName == "ReadMany" {
					if ev.IsError || !strings.Contains(ev.Text, "func A()") || !strings.Contains(ev.Text, "func C()") {
						return fmt.Errorf("unexpected ReadMany output: %s", ev.Text)
					}
					return nil
				}
			}
			return fmt.Errorf("missing ReadMany tool event")
		},
	})
	if !res.Passed {
		t.Fatalf("ReadMany eval failed: %s", res.Error)
	}

	// Scenario 2: Spill file Grep locates a buried failure line directly in one tool call.
	ws := t.TempDir()
	scratch := t.TempDir()
	spillPath := filepath.Join(scratch, "cmd-raw-eval.txt")
	var logBuf strings.Builder
	for i := 1; i <= 500; i++ {
		fmt.Fprintf(&logBuf, "INFO line %d ok\n", i)
	}
	logBuf.WriteString("FAIL: TestTargetBug (expected 42, got 0)\n")
	for i := 502; i <= 900; i++ {
		fmt.Fprintf(&logBuf, "INFO line %d ok\n", i)
	}
	if err := os.WriteFile(spillPath, []byte(logBuf.String()), 0o600); err != nil {
		t.Fatal(err)
	}

	host := agent.NewLocalHostEnv(ws, false, true)
	grepInput, _ := json.Marshal(map[string]any{
		"path":    spillPath,
		"pattern": "FAIL: TestTargetBug",
	})
	spillProv := &replayProvider{
		id: "eval-linux-spill-grep",
		steps: []replayStep{
			{
				toolCalls: []llm.ContentPart{{
					Type:       "tool_use",
					ToolCallID: "g-1",
					ToolName:   "Grep",
					Input:      grepInput,
				}},
			},
			{
				text: "Located TestTargetBug failure on line 501.",
			},
		},
	}
	var grepResult string
	sessWithEv, err := harness.NewSession(harness.Options{
		Host:          host,
		Provider:      spillProv,
		Model:         "eval-model",
		ScratchDir:    scratch,
		SessionDir:    t.TempDir(),
		CheckpointDir: t.TempDir(),
		OnEvent: func(ev harness.Event) {
			if ev.Kind == harness.EventToolDone && ev.ToolName == "Grep" {
				grepResult = ev.Text
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sessWithEv.Close()
	if _, err := sessWithEv.Prompt(context.Background(), "Find the failure in the spill file.", nil, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(grepResult, "cmd-raw-eval.txt:501:FAIL: TestTargetBug") {
		t.Fatalf("expected direct spill Grep hit on line 501, got: %q", grepResult)
	}
	if len(grepResult) > 256 {
		t.Fatalf("expected compact spill Grep result (<256 bytes), got %d bytes", len(grepResult))
	}
}
