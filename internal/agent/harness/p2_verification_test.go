package harness

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dodo/internal/agent"
	"dodo/internal/agent/llm"
	"dodo/internal/agent/tools"
	"dodo/internal/config"
)

func TestVerificationCompoundAndPipedCommands(t *testing.T) {
	t.Run("compound_and_piped_pass", func(t *testing.T) {
		for _, tc := range []struct {
			cmd     string
			cwd     string
			remote  bool
			wantDir string
		}{
			{cmd: "go build ./... && go test ./...", cwd: "/repo", wantDir: "/repo"},
			{cmd: "go test ./... 2>&1 | tail -n 50", cwd: "/repo", wantDir: "/repo"},
			{cmd: "set -o pipefail; go test ./... 2>&1 | tail -n 20", cwd: "/repo", wantDir: "/repo"},
			{cmd: "cd web && npm run build && npm test 2>&1 | head -n 40", cwd: "/repo", remote: true, wantDir: "/repo/web"},
		} {
			v := verification{remote: tc.remote}
			v.changed([]tools.FileDiff{{Path: "/repo/main.go"}})
			v.observe(tools.ToolOutput{
				Text:     "ok\tmodule/pkg\t0.1s\n",
				Metadata: map[string]any{"executedCommand": tc.cmd, "cwd": tc.cwd, "exitCode": 0},
			})
			if v.result != "passed" {
				t.Fatalf("%q: expected passed, got %q", tc.cmd, v.result)
			}
			if len(v.checks) != 1 || v.checks[0].Directory != tc.wantDir {
				t.Fatalf("%q: expected dir %q, got %+v", tc.cmd, tc.wantDir, v.checks)
			}
		}
	})

	t.Run("piped_failure_markers_caught_without_pipefail", func(t *testing.T) {
		v := verification{}
		v.changed([]tools.FileDiff{{Path: "/repo/main.go"}})
		v.observe(tools.ToolOutput{
			Text:     "--- FAIL: TestBroken (0.01s)\nFAIL\tmodule/pkg\t0.02s\n",
			Metadata: map[string]any{"executedCommand": "go test ./... 2>&1 | tail -n 20", "cwd": "/repo", "exitCode": 0},
		})
		if v.result != "failed" {
			t.Fatalf("expected piped FAIL output without pipefail to record failure, got %q", v.result)
		}
	})

	t.Run("failure_masking_and_arbitrary_chains_rejected", func(t *testing.T) {
		for _, cmd := range []string{
			"go test ./... || true",
			"go test ./...; true",
			"go test ./... && rm -rf tmp",
			"go test ./... | sh",
			"go test $(echo ./...) ",
		} {
			v := verification{}
			v.changed([]tools.FileDiff{{Path: "/repo/main.go"}})
			v.observe(tools.ToolOutput{
				Metadata: map[string]any{"executedCommand": cmd, "cwd": "/repo", "exitCode": 0},
			})
			if v.result != "" {
				t.Fatalf("%q should not be counted as passed, got %q", cmd, v.result)
			}
		}
	})
}

func TestVerificationSkipsDocsOnlyEdits(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("# Old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module demo\n\ngo 1.24\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var verEvents []Event
	p := &funcProvider{fn: func(i int, _ llm.StreamRequest) (string, []llm.ContentPart) {
		switch i {
		case 0:
			return "", []llm.ContentPart{toolCall("r1", "Read", `{"file_path":"README.md"}`)}
		case 1:
			return "", []llm.ContentPart{toolCall("e1", "Edit", `{"file_path":"README.md","old_string":"# Old","new_string":"# New"}`)}
		case 2:
			return "updated readme", nil
		default:
			t.Fatalf("unexpected extra verification reminder LLM turn %d for docs-only edit", i)
			return "", nil
		}
	}}
	cfg := config.DefaultNativeAgentConfig()
	cfg.AutoVerify = "always"
	s, err := NewSession(Options{
		Interactive:   true,
		Provider:      p,
		ProviderID:    "mock",
		Model:         "demo",
		SessionDir:    t.TempDir(),
		CheckpointDir: t.TempDir(),
		Host:          agent.NewLocalHostEnv(root, false, true),
		Config:        cfg,
		OnEvent: func(e Event) {
			if e.Kind == EventVerification {
				verEvents = append(verEvents, e)
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	if _, err := s.Prompt(context.Background(), "update docs", nil, nil); err != nil {
		t.Fatal(err)
	}
	if len(p.reqs()) != 3 {
		t.Fatalf("expected exactly 3 LLM turns without verification nudge, got %d", len(p.reqs()))
	}
	if len(verEvents) != 0 {
		t.Fatalf("expected no unverified warning event for docs-only edit, got %+v", verEvents)
	}
}

func TestMicroCompactPrunesToolResultImages(t *testing.T) {
	msgs := []llm.Message{
		{Role: llm.RoleUser, Parts: []llm.ContentPart{{Type: "text", Text: "inspect"}}},
		{Role: llm.RoleTool, Parts: []llm.ContentPart{{
			Type:       "tool_result",
			ToolCallID: "c1",
			ToolName:   "Read",
			Text:       "Image shot.png (image/png, 10x10, 120 bytes)",
			Images:     []llm.ContentPart{{Type: "image", MimeType: "image/png", Data: "AAAA"}},
		}}},
	}
	pruned, count := MicroCompactUpTo(msgs, 2)
	if count != 1 {
		t.Fatalf("expected 1 compacted part, got %d", count)
	}
	got := pruned[1].Parts[0]
	if len(got.Images) != 0 || !strings.Contains(got.Text, "pruned 1 attached image") {
		t.Fatalf("expected image pruned with notice, got images=%d text=%q", len(got.Images), got.Text)
	}
	if len(msgs[1].Parts[0].Images) != 1 {
		t.Fatal("MicroCompactUpTo mutated original message slice")
	}
}

func TestToolImagesOmittedFromSessionAndCompactionTail(t *testing.T) {
	store, err := OpenSessionStore(t.TempDir(), "ws", "test")
	if err != nil {
		t.Fatal(err)
	}
	const payload = "QUJDREVGRw=="
	msg := llm.Message{Role: llm.RoleTool, Parts: []llm.ContentPart{{Type: "tool_result", ToolCallID: "c1", Text: "Image sample.png", Images: []llm.ContentPart{{Type: "image", Data: payload}}}}}
	for _, node := range []SessionNode{{Kind: NodeMessage, Message: &msg}, {Kind: NodeCompaction, PreservedTail: []llm.Message{msg}}} {
		if _, err := store.Append(node); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(store.Path())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), payload) || strings.Count(string(data), "Image sample.png") != 2 {
		t.Errorf("unexpected session contents: %s", data)
	}
	if len(msg.Parts[0].Images) != 1 || msg.Parts[0].Images[0].Data != payload {
		t.Error("live tool image was modified")
	}
}

func TestAutoVerifyPoliciesAndModernChecks(t *testing.T) {
	t.Run("default_on_failure_skips_clean_edit_and_unverified_event", func(t *testing.T) {
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package demo\nvar X = 1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module demo\n\ngo 1.24\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		var verEvents []Event
		p := &funcProvider{fn: func(i int, _ llm.StreamRequest) (string, []llm.ContentPart) {
			switch i {
			case 0:
				return "", []llm.ContentPart{toolCall("r1", "Read", `{"file_path":"main.go"}`)}
			case 1:
				return "", []llm.ContentPart{toolCall("e1", "Edit", `{"file_path":"main.go","old_string":"var X = 1","new_string":"var X = 2"}`)}
			case 2:
				return "done", nil
			default:
				t.Fatalf("unexpected extra verification LLM turn %d under default on_failure", i)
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
			OnEvent: func(e Event) {
				if e.Kind == EventVerification {
					verEvents = append(verEvents, e)
				}
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		if _, err := s.Prompt(context.Background(), "bump X", nil, nil); err != nil {
			t.Fatal(err)
		}
		if len(p.reqs()) != 3 || len(verEvents) != 0 {
			t.Fatalf("expected 3 turns and 0 verification events, got turns=%d events=%+v", len(p.reqs()), verEvents)
		}
	})

	t.Run("off_and_on_failure_behavior_with_failed_check", func(t *testing.T) {
		var v verification
		v.changed([]tools.FileDiff{{Path: "main.go"}})
		v.observe(tools.ToolOutput{IsError: true, Text: "FAIL", Metadata: map[string]any{"executedCommand": "go test ./...", "cwd": "/repo", "exitCode": 1}})
		s := newTestSession(t, agent.NewLocalHostEnv(t.TempDir(), false, true), &funcProvider{}, config.DefaultNativeAgentConfig(), nil)
		defer s.Close()
		if got := v.reminder(context.Background(), s, "off"); got != "" {
			t.Fatalf("expected off policy to suppress failure reminder, got %q", got)
		}
		if got := v.reminder(context.Background(), s, "on_failure"); !strings.Contains(got, "Dodo verification") {
			t.Fatalf("expected on_failure to remind once on failed check, got %q", got)
		}
		if got := v.reminder(context.Background(), s, "on_failure"); got != "" {
			t.Fatalf("expected on_failure to stop after 1 repair reminder, got %q", got)
		}
	})

	t.Run("always_skips_when_no_project_marker", func(t *testing.T) {
		root := t.TempDir()
		s := newTestSession(t, agent.NewLocalHostEnv(root, false, true), &funcProvider{}, config.DefaultNativeAgentConfig(), nil)
		defer s.Close()
		var v verification
		v.changed([]tools.FileDiff{{Path: filepath.Join(root, "script.sh")}})
		if got := v.reminder(context.Background(), s, "always"); got != "" {
			t.Fatalf("expected always policy to skip workspace without project marker, got %q", got)
		}
	})

	t.Run("modern_check_runners_and_verify_subagent_recognized", func(t *testing.T) {
		for _, cmd := range []string{
			"uv run pytest -q",
			"poetry run ruff check .",
			"just test",
			"node --test",
			"deno test",
			"mix test",
			"phpunit",
			"make fmt-check",
		} {
			if !parseExecutedCheck(cmd, "/repo", false).matched {
				t.Fatalf("expected checkCommand to recognize %q", cmd)
			}
		}
		var v verification
		v.changed([]tools.FileDiff{{Path: "main.go"}})
		// Completed status with NO check evidence must not mark passed or clear failures.
		v.observe(tools.ToolOutput{IsError: true, Text: "FAIL", Metadata: map[string]any{"executedCommand": "go test ./...", "cwd": "/repo", "exitCode": 1}})
		noChecks, _ := json.Marshal(SubagentResult{Status: "completed", StopReason: "end_turn", Report: "looked at files"})
		v.observeVerifySubagent(tools.ToolOutput{Text: string(noChecks)})
		if v.result != "failed" || len(v.failures) != 1 {
			t.Fatalf("expected verify subagent without checks to keep failure state, got result=%q failures=%+v", v.result, v.failures)
		}
		// Completed status reporting a failed check must record the failure.
		failedRes, _ := json.Marshal(SubagentResult{
			Status:       "completed",
			StopReason:   "end_turn",
			Report:       "tests failed",
			Checks:       []CheckEvidence{{Command: "go test ./...", ExitCode: 1}},
			VerifyResult: "failed",
			VerifyCmd:    "go test ./...",
			VerifyFail:   "FAIL TestFoo",
		})
		v.observeVerifySubagent(tools.ToolOutput{Text: string(failedRes)})
		if v.result != "failed" || v.command != "go test ./..." {
			t.Fatalf("expected failed verify subagent to stay failed, got result=%q cmd=%q", v.result, v.command)
		}
		// Only completed status with passing check evidence clears matching failure and marks passed.
		passedRes, _ := json.Marshal(SubagentResult{
			Status:       "completed",
			StopReason:   "end_turn",
			Report:       "all passed",
			Checks:       []CheckEvidence{{Command: "go test ./...", ExitCode: 0}},
			VerifyResult: "passed",
			VerifyCmd:    "go test ./...",
		})
		v.observeVerifySubagent(tools.ToolOutput{Text: string(passedRes)})
		if v.result != "passed" || v.command != "go test ./..." || len(v.failures) != 0 {
			t.Fatalf("expected passing verify subagent with check evidence to pass, got result=%q cmd=%q failures=%+v", v.result, v.command, v.failures)
		}
	})

	t.Run("verify_subagent_end_to_end_propagates_failure_and_pass", func(t *testing.T) {
		runCase := func(testBody, wantStatus string) Event {
			t.Helper()
			root := t.TempDir()
			if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module demo\n\ngo 1.24\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package demo\nvar X = 1\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, "main_test.go"), []byte(testBody), 0o600); err != nil {
				t.Fatal(err)
			}
			parentStep := 0
			subStep := 0
			var finalEv Event
			p := &funcProvider{fn: func(_ int, req llm.StreamRequest) (string, []llm.ContentPart) {
				if len(req.SystemSections) > 0 && strings.Contains(req.SystemSections[0].Text, "VERIFICATION subagent") {
					subStep++
					if subStep == 1 {
						return "", []llm.ContentPart{toolCall("b1", "Bash", `{"command":"go test ."}`)}
					}
					return "finished verification", nil
				}
				parentStep++
				switch parentStep {
				case 1:
					return "", []llm.ContentPart{toolCall("r1", "Read", `{"file_path":"main.go"}`)}
				case 2:
					return "", []llm.ContentPart{toolCall("e1", "Edit", `{"file_path":"main.go","old_string":"var X = 1","new_string":"var X = 2"}`)}
				case 3:
					return "", []llm.ContentPart{toolCall("s1", "spawn_subagent", `{"role":"verify","prompt":"run go test ."}`)}
				default:
					return "done", nil
				}
			}}
			cfg := config.DefaultNativeAgentConfig()
			cfg.AutoVerify = "always"
			s, err := NewSession(Options{
				Interactive:   true,
				Provider:      p,
				ProviderID:    "mock",
				Model:         "demo",
				SessionDir:    t.TempDir(),
				CheckpointDir: t.TempDir(),
				Host:          agent.NewLocalHostEnv(root, false, true),
				Config:        cfg,
				OnEvent: func(e Event) {
					if e.Kind == EventVerification && e.Status != "running" {
						finalEv = e
					}
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if err := s.SetMode("bypass"); err != nil {
				t.Fatal(err)
			}
			if _, err := s.Prompt(context.Background(), "edit and verify", nil, nil); err != nil {
				t.Fatal(err)
			}
			if finalEv.Status != wantStatus {
				t.Fatalf("expected final EventVerification status=%q, got %+v", wantStatus, finalEv)
			}
			return finalEv
		}
		failEv := runCase("package demo\nimport \"testing\"\nfunc TestBoom(t *testing.T) { t.Fatal(\"boom\") }\n", "failed")
		if len(failEv.Checks) == 0 || failEv.Checks[0].ExitCode == 0 {
			t.Fatalf("expected non-zero check evidence for failing verify subagent, got %+v", failEv.Checks)
		}
		passEv := runCase("package demo\nimport \"testing\"\nfunc TestOK(t *testing.T) {}\n", "passed")
		if len(passEv.Checks) == 0 || passEv.Checks[0].ExitCode != 0 {
			t.Fatalf("expected zero exit code check evidence for passing verify subagent, got %+v", passEv.Checks)
		}
	})

	t.Run("mid_turn_verify_off_suppresses_current_step_reminder", func(t *testing.T) {
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module demo\n\ngo 1.24\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package demo\nvar X = 1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg := config.DefaultNativeAgentConfig()
		cfg.AutoVerify = "always"
		var sess *Session
		var verEvents []Event
		p := &funcProvider{fn: func(i int, _ llm.StreamRequest) (string, []llm.ContentPart) {
			switch i {
			case 0:
				return "", []llm.ContentPart{toolCall("r1", "Read", `{"file_path":"main.go"}`)}
			case 1:
				return "", []llm.ContentPart{toolCall("e1", "Edit", `{"file_path":"main.go","old_string":"var X = 1","new_string":"var X = 2"}`)}
			case 2:
				// Simulate user running /verify off while the final response is streaming.
				if !sess.SetAutoVerify("off") {
					t.Fatal("expected SetAutoVerify(off) to succeed")
				}
				return "done", nil
			default:
				t.Fatalf("unexpected verification turn %d after mid-turn /verify off", i)
				return "", nil
			}
		}}
		var err error
		sess, err = NewSession(Options{
			Interactive:   true,
			Provider:      p,
			ProviderID:    "mock",
			Model:         "demo",
			SessionDir:    t.TempDir(),
			CheckpointDir: t.TempDir(),
			Host:          agent.NewLocalHostEnv(root, false, true),
			Config:        cfg,
			OnEvent: func(e Event) {
				if e.Kind == EventVerification {
					verEvents = append(verEvents, e)
				}
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer sess.Close()
		if _, err := sess.Prompt(context.Background(), "bump X", nil, nil); err != nil {
			t.Fatal(err)
		}
		if len(p.reqs()) != 3 || len(verEvents) != 0 {
			t.Fatalf("expected 3 turns and 0 verification events after mid-turn /verify off, got turns=%d events=%+v", len(p.reqs()), verEvents)
		}
	})

	t.Run("monorepo_nested_project_check_marker", func(t *testing.T) {
		root := t.TempDir()
		backendDir := filepath.Join(root, "backend")
		if err := os.MkdirAll(filepath.Join(backendDir, "pkg"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(backendDir, "go.mod"), []byte("module backend\n\ngo 1.24\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		s := newTestSession(t, agent.NewLocalHostEnv(root, false, true), &funcProvider{}, config.DefaultNativeAgentConfig(), nil)
		defer s.Close()

		var vNested verification
		vNested.changed([]tools.FileDiff{{Path: filepath.Join(backendDir, "pkg", "handler.go")}})
		if got := vNested.reminder(context.Background(), s, "always"); !strings.Contains(got, "go test ./...") {
			t.Fatalf("expected nested backend/go.mod to trigger reminder with go test ./..., got %q", got)
		}

		var vOther verification
		vOther.changed([]tools.FileDiff{{Path: filepath.Join(root, "scripts", "helper.sh")}})
		if got := vOther.reminder(context.Background(), s, "always"); got != "" {
			t.Fatalf("expected unrelated subdir without marker to skip reminder, got %q", got)
		}
	})

	t.Run("verify_slash_command_updates_live_policy", func(t *testing.T) {
		var notices []string
		s := newTestSession(t, agent.NewLocalHostEnv(t.TempDir(), false, true), &funcProvider{}, config.DefaultNativeAgentConfig(), func(e Event) {
			if e.Kind == EventSystemNotice {
				notices = append(notices, e.Text)
			}
		})
		defer s.Close()
		if _, err := s.Prompt(context.Background(), "/verify off", nil, nil); err != nil {
			t.Fatal(err)
		}
		if got := s.runtimeConfigSnapshot().EffectiveAutoVerify(); got != "off" {
			t.Fatalf("expected /verify off to update policy, got %q", got)
		}
		if _, err := s.Prompt(context.Background(), "/verify invalid", nil, nil); err != nil {
			t.Fatal(err)
		}
		if got := s.runtimeConfigSnapshot().EffectiveAutoVerify(); got != "off" {
			t.Fatalf("expected invalid /verify to preserve policy, got %q", got)
		}
		if len(notices) < 2 || !strings.Contains(notices[1], "Invalid verify policy") {
			t.Fatalf("expected error notice for invalid /verify, got %+v", notices)
		}
	})

	t.Run("system_prompt_reflects_auto_verify_in_dynamic_section", func(t *testing.T) {
		host := agent.NewLocalHostEnv(t.TempDir(), false, true)
		sOff := BuildSystemSectionsWithVerify("auto", "off", host, ProjectMemory{}, "")
		sOn := BuildSystemSectionsWithVerify("auto", "always", host, ProjectMemory{}, "")
		if sOff[0].Text != sOn[0].Text || sOff[1].Text != sOn[1].Text {
			t.Fatal("autoVerify change must not mutate cached static system prefix sections 0..1")
		}
		if !strings.Contains(sOff[2].Text, "Only run build or test commands when the user asks") {
			t.Fatalf("expected off directive in section 2, got %q", sOff[2].Text)
		}
		if !strings.Contains(sOn[2].Text, "verify with builds/tests") {
			t.Fatalf("expected always directive in section 2, got %q", sOn[2].Text)
		}
	})
}

func TestWarmupAndRelatedFilesStopWords(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "AGENTS.md"), []byte("# Rules\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\nfunc StartServer() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := newTestSession(t, agent.NewLocalHostEnv(root, false, true), &funcProvider{}, config.DefaultNativeAgentConfig(), nil)
	defer s.Close()

	// Cancelled Warmup must not poison session caches.
	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	s.Warmup(cancelledCtx)
	if s.projectMemLoaded || s.skillsCatalog != nil || s.cachedRepoMap() != "" {
		t.Fatalf("expected cancelled Warmup not to populate caches (pmLoaded=%v skillsNil=%v rmLen=%d)", s.projectMemLoaded, s.skillsCatalog == nil, len(s.cachedRepoMap()))
	}
	// Ensure direct ensure* calls with a cancelled context also refuse to cache.
	_ = s.ensureProjectMemory(cancelledCtx)
	_ = s.ensureRepoMapWithFiles(cancelledCtx, []string{filepath.Join(root, "main.go")})
	if s.projectMemLoaded || s.skillsCatalog != nil || s.cachedRepoMap() != "" {
		t.Fatalf("expected cancelled ensure* calls not to poison caches (pmLoaded=%v skillsNil=%v rmLen=%d)", s.projectMemLoaded, s.skillsCatalog == nil, len(s.cachedRepoMap()))
	}
	// Subsequent live Warmup populates normally.
	s.Warmup(context.Background())
	if !s.projectMemLoaded || s.cachedRepoMap() == "" {
		t.Fatalf("expected Warmup to populate project memory and repo map (pmLoaded=%v rmLen=%d)", s.projectMemLoaded, len(s.cachedRepoMap()))
	}

	if terms := extractRelatedTerms("优化 dodo optimize 逻辑"); len(terms) != 0 {
		t.Fatalf("expected meta words filtered out, got %+v", terms)
	}
	terms := extractRelatedTerms("修复 StartServer 的 config session modal 逻辑")
	for _, want := range []string{"startserver", "config", "session", "modal"} {
		if terms[want] == 0 {
			t.Fatalf("expected domain term %q preserved, got %+v", want, terms)
		}
	}
	sym := parseSymbolFile("service.go", []byte("package app\nfunc Handle() { _ = config; _ = session; _ = modal }\n"), [32]byte{})
	for _, ref := range []string{"config", "session", "modal"} {
		if !sym.refs[ref] {
			t.Fatalf("expected symbol ref %q preserved in parseSymbolFile, got %+v", ref, sym.refs)
		}
	}
}
