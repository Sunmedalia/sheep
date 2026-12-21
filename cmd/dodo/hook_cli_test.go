package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/daemon"
)

func TestHookCLIConfigAndInstallUninstallRoundTrip(t *testing.T) {
	tmp := t.TempDir()

	// 1. Config snippet output
	for _, ag := range []string{"claude", "gemini", "codex", "cursor", "agy", "pi", "opencode", "generic"} {
		var out bytes.Buffer
		code, err := runHookCLIWithEnv([]string{"config", ag}, muxCLIEnv{Stdout: &out, Stderr: &out})
		if err != nil || code != 0 {
			t.Fatalf("hook config %s failed: code=%d err=%v", ag, code, err)
		}
		if !strings.Contains(out.String(), "hook") {
			t.Fatalf("hook config %s output unexpected:\n%s", ag, out.String())
		}
	}

	// 2. Claude settings.json install (preserving existing user settings and hooks), idempotent, then uninstall with confirmation.
	claudePath := filepath.Join(tmp, "claude-settings.json")
	seed := `{"theme":"dark","hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"my-custom-check"}]}]}}`
	if err := os.WriteFile(claudePath, []byte(seed), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	code, err := runHookCLIWithEnv([]string{"install", "claude", "--binary", "dodo", "--config-file", claudePath}, muxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 {
		t.Fatalf("install claude failed: code=%d err=%v", code, err)
	}
	data, err := os.ReadFile(claudePath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "my-custom-check") || !strings.Contains(string(data), "dodo hook emit --agent claude") || !strings.Contains(string(data), `"theme": "dark"`) {
		t.Fatalf("expected merged claude settings preserving user config:\n%s", string(data))
	}
	if strings.Contains(string(data), `"matcher": "*"`) {
		t.Fatalf("claude settings must not contain invalid matcher \"*\":\n%s", string(data))
	}

	// Re-installing is idempotent (0 newly added).
	out.Reset()
	code, err = runHookCLIWithEnv([]string{"install", "claude", "--binary", "dodo", "--config-file", claudePath}, muxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 || !strings.Contains(out.String(), "already installed") {
		t.Fatalf("expected idempotent re-install, code=%d err=%v out=%q", code, err, out.String())
	}

	// Dry-run uninstall lists file and events without modifying disk.
	out.Reset()
	code, err = runHookCLIWithEnv([]string{"uninstall", "claude", "--dry-run", "--config-file", claudePath}, muxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 || !strings.Contains(out.String(), "PreToolUse") || !strings.Contains(out.String(), claudePath) {
		t.Fatalf("dry-run uninstall failed: code=%d err=%v out=%q", code, err, out.String())
	}
	if !config.IsExternalHookInstalled("claude", claudePath) {
		t.Fatal("dry-run uninstall must not modify disk")
	}

	// Uninstall with "n" cancels safely without touching disk.
	out.Reset()
	code, err = runHookCLIWithEnv([]string{"uninstall", "claude", "--config-file", claudePath}, muxCLIEnv{Stdout: &out, Stderr: &out, Stdin: strings.NewReader("n\n")})
	if err != nil || code != 0 || !strings.Contains(out.String(), "cancelled") {
		t.Fatalf("cancelled uninstall failed: code=%d err=%v out=%q", code, err, out.String())
	}
	if !config.IsExternalHookInstalled("claude", claudePath) {
		t.Fatal("cancelled uninstall must not modify disk")
	}

	// Uninstall with "y" removes only dodo hooks, reports deleted events, and keeps custom hooks & settings.
	out.Reset()
	code, err = runHookCLIWithEnv([]string{"uninstall", "claude", "--config-file", claudePath}, muxCLIEnv{Stdout: &out, Stderr: &out, Stdin: strings.NewReader("y\n")})
	if err != nil || code != 0 {
		t.Fatalf("uninstall claude failed: code=%d err=%v", code, err)
	}
	if !strings.Contains(out.String(), "Deleted events:") || !strings.Contains(out.String(), "PreToolUse") {
		t.Fatalf("expected deleted events listed in uninstall output:\n%s", out.String())
	}
	data, err = os.ReadFile(claudePath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "dodo hook emit") || !strings.Contains(string(data), "my-custom-check") || !strings.Contains(string(data), `"theme": "dark"`) {
		t.Fatalf("expected uninstall to remove only dodo hooks:\n%s", string(data))
	}

	// 3. Codex TOML install & uninstall (--yes).
	codexPath := filepath.Join(tmp, "codex.toml")
	if err := os.WriteFile(codexPath, []byte("model = \"gpt-5\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if code, err := runHookCLIWithEnv([]string{"install", "codex", "--binary", "dodo", "--config-file", codexPath}, muxCLIEnv{Stdout: &out, Stderr: &out}); err != nil || code != 0 {
		t.Fatalf("install codex failed: code=%d err=%v", code, err)
	}
	rawCodex, _ := os.ReadFile(codexPath)
	if !strings.Contains(string(rawCodex), `notify = ["dodo", "hook", "emit", "--agent", "codex"]`) || !strings.Contains(string(rawCodex), `model = "gpt-5"`) {
		t.Fatalf("unexpected codex config:\n%s", string(rawCodex))
	}
	if code, err := runHookCLIWithEnv([]string{"uninstall", "codex", "--yes", "--config-file", codexPath}, muxCLIEnv{Stdout: &out, Stderr: &out}); err != nil || code != 0 {
		t.Fatalf("uninstall codex failed: code=%d err=%v", code, err)
	}
	rawCodex, _ = os.ReadFile(codexPath)
	if strings.Contains(string(rawCodex), "hook") || !strings.Contains(string(rawCodex), `model = "gpt-5"`) {
		t.Fatalf("expected codex notify removed while keeping model:\n%s", string(rawCodex))
	}
}

func TestHookCLIEmitSilentNoOpWithoutDaemon(t *testing.T) {
	var out bytes.Buffer
	code, err := runHookCLIWithEnv(
		[]string{"emit", "--agent", "claude", "--event", "Stop", "--socket", filepath.Join(t.TempDir(), "missing.sock")},
		muxCLIEnv{Stdout: &out, Stderr: &out, Stdin: strings.NewReader(`{"hook_event_name":"Stop"}`)},
	)
	if err != nil || code != 0 {
		t.Fatalf("expected silent no-op without daemon, got code=%d err=%v", code, err)
	}
}

func TestHookCLIEmitEndToEndWithDaemonAndDenyDecision(t *testing.T) {
	if !daemon.Supported() || runtime.GOOS == "windows" {
		t.Skip("unix daemon socket required")
	}
	root := t.TempDir()
	cfg := config.Default()
	claudeCfg := cfg.Agents["claude"]
	claudeCfg.Hooks = []config.AgentHookConfig{
		{
			Event:     "PreToolUse",
			MatchTool: "Command",
			Command:   "/bin/sh",
			Args:      []string{"-c", `echo '{"decision":"deny","reason":"no dangerous bash"}'`},
		},
		{
			Event:     "PostEdit",
			MatchTool: "Edit",
			Command:   "/bin/sh",
			Args:      []string{"-c", `echo 'gofmt ok'`},
		},
	}
	cfg.Agents["claude"] = claudeCfg

	sockDir, err := os.MkdirTemp("/tmp", "dodo-hook-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	sockPath := filepath.Join(sockDir, "dodo.sock")
	metaPath := filepath.Join(sockDir, "dodo.json")
	srv, err := daemon.NewServer("test-hook-daemon", sockPath, metaPath, filepath.Join(root, "config.json"), "0.2.0-test", root)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        root,
		Config:      cfg,
		DaemonID:    "test-hook-daemon",
		DaemonSock:  sockPath,
		SkipTermPTY: true,
	})
	defer mgr.Close()
	termPane := mgr.FocusKind(core.PaneTerminal)
	termRef := mgr.PaneRefByID(termPane.ID)
	srv.SetControlHandler(mgr.HandleControlRPC)
	srv.Start(0)

	// 1. Claude Code stdin JSON -> triggers configured PreToolUse deny hook -> exit 0 + Claude permissionDecision JSON.
	stdinJSON := `{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"rm -rf /"},"cwd":` + mustJSONStr(root) + `}`
	var out bytes.Buffer
	code, err := runHookCLIWithEnv(
		[]string{"emit", "--strict", "--agent", "claude", "--socket", sockPath, "-t", termRef},
		muxCLIEnv{Stdout: &out, Stderr: &out, Stdin: strings.NewReader(stdinJSON)},
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if code != 0 {
		t.Fatalf("expected exit code 0 with structured hookSpecificOutput JSON on Claude PreToolUse deny, got %d (out=%s)", code, out.String())
	}
	if !strings.Contains(out.String(), `"permissionDecision":"deny"`) || !strings.Contains(out.String(), "no dangerous bash") {
		t.Fatalf("expected Claude native deny JSON on stdout, got:\n%s", out.String())
	}

	// 1b. Claude Code PostToolUse Edit triggers configured PostEdit hook and returns additionalContext feedback.
	out.Reset()
	editJSON := `{"hook_event_name":"PostToolUse","tool_name":"Edit","tool_input":{"file_path":"main.go"},"cwd":` + mustJSONStr(root) + `}`
	code, err = runHookCLIWithEnv(
		[]string{"emit", "--strict", "--agent", "claude", "--socket", sockPath, "-t", termRef},
		muxCLIEnv{Stdout: &out, Stderr: &out, Stdin: strings.NewReader(editJSON)},
	)
	if err != nil || code != 0 {
		t.Fatalf("PostToolUse Edit failed: code=%d err=%v out=%s", code, err, out.String())
	}
	if !strings.Contains(out.String(), `"hookEventName":"PostToolUse"`) || !strings.Contains(out.String(), "gofmt ok") {
		t.Fatalf("expected PostToolUse additionalContext feedback, got:\n%s", out.String())
	}

	// 1c. Claude Code Stop with snake_case last_assistant_message updates terminal pane completed with message.
	out.Reset()
	stopJSON := `{"hook_event_name":"Stop","last_assistant_message":"Refactored hooks cleanly","cwd":` + mustJSONStr(root) + `}`
	code, err = runHookCLIWithEnv(
		[]string{"emit", "--strict", "--agent", "claude", "--socket", sockPath, "-t", termRef},
		muxCLIEnv{Stdout: &out, Stderr: &out, Stdin: strings.NewReader(stopJSON)},
	)
	if err != nil || code != 0 {
		t.Fatalf("Claude Stop failed: code=%d err=%v out=%s", code, err, out.String())
	}
	if ext := termPane.ExternalAgentStatus(); ext == nil || ext.Agent != "claude" || ext.State != "completed" || ext.Message != "Refactored hooks cleanly" {
		t.Fatalf("expected terminal pane updated with claude completed message, got %+v", ext)
	}

	// 2. Codex positional JSON payload -> marks terminal pane completed.
	out.Reset()
	codexPayload := `{"type":"agent-turn-complete","last-assistant-message":"All tests pass","cwd":` + mustJSONStr(root) + `}`
	code, err = runHookCLIWithEnv(
		[]string{"emit", "--agent", "codex", "--socket", sockPath, "-t", termRef, "--json", codexPayload},
		muxCLIEnv{Stdout: &out, Stderr: &out},
	)
	if err != nil || code != 0 {
		t.Fatalf("codex hook emit failed: code=%d err=%v out=%s", code, err, out.String())
	}
	if ext := termPane.ExternalAgentStatus(); ext == nil || ext.Agent != "codex" || ext.State != "completed" {
		t.Fatalf("expected terminal pane updated with codex completed state, got %+v", ext)
	}
}

func TestHookCLITestCommandDiagnosesBrokenAndHealthyConfigs(t *testing.T) {
	if !daemon.Supported() || runtime.GOOS == "windows" {
		t.Skip("unix daemon socket required")
	}
	tmp := t.TempDir()

	// 1. Legacy broken Claude config with matcher "*" & missing binary fails hook test with actionable diagnostics.
	badCfg := filepath.Join(tmp, "bad-claude.json")
	if err := os.WriteFile(badCfg, []byte(`{"hooks":{"PreToolUse":[{"matcher":"*","hooks":[{"type":"command","command":"/nonexistent/dodo hook emit --agent claude"}]}]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	code, err := runHookCLIWithEnv([]string{"test", "claude", "--config-file", badCfg, "--socket", filepath.Join(tmp, "missing.sock")}, muxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if code == 0 {
		t.Fatalf("expected broken hook config to fail test, got code=0 out=%s", out.String())
	}
	if !strings.Contains(out.String(), `matcher "*"`) || !strings.Contains(out.String(), "not found") {
		t.Fatalf("expected matcher and binary diagnostics in test output:\n%s", out.String())
	}

	// 2. Non-interactive uninstall without stdin or --yes refuses safely.
	out.Reset()
	code, err = runHookCLIWithEnv([]string{"uninstall", "claude", "--config-file", badCfg}, muxCLIEnv{Stdout: &out, Stderr: &out, Stdin: nil})
	if err == nil || code == 0 || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("expected non-interactive uninstall without --yes to fail safely, code=%d err=%v", code, err)
	}
	if !config.IsExternalHookInstalled("claude", badCfg) {
		t.Fatal("refused non-interactive uninstall must not modify disk")
	}
}

func TestHookCLIAGYProtocolAndPiOpenCodeEmit(t *testing.T) {
	if !daemon.Supported() || runtime.GOOS == "windows" {
		t.Skip("unix daemon socket required")
	}
	root := t.TempDir()
	cfg := config.Default()
	cfg.Agents["agy"] = config.AgentConfig{
		Command: "agy",
		Hooks: []config.AgentHookConfig{
			{
				Event:     "PreToolUse",
				MatchTool: "Command",
				Command:   "/bin/sh",
				Args:      []string{"-c", `echo '{"decision":"deny","reason":"agy blocked rm"}'`},
			},
		},
	}
	codexCfg := cfg.Agents["codex"]
	codexCfg.Hooks = []config.AgentHookConfig{
		{
			Event:     "PreToolUse",
			MatchTool: "Command",
			Command:   "/bin/sh",
			Args:      []string{"-c", `echo '{"decision":"deny","reason":"codex blocked rm"}'`},
		},
	}
	cfg.Agents["codex"] = codexCfg
	cfg.Agents["pi"] = config.AgentConfig{Command: "pi", Hooks: []config.AgentHookConfig{{
		Event: "PreToolUse", MatchTool: "Command", Command: "/bin/sh",
		Args: []string{"-c", `if grep -q '"command":"safe sample"'; then printf '{"decision":"allow"}'; else printf '{"decision":"deny","reason":"command rejected"}'; fi`},
	}}}

	sockDir, err := os.MkdirTemp("/tmp", "dodo-hook-multi-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	sockPath := filepath.Join(sockDir, "dodo.sock")
	metaPath := filepath.Join(sockDir, "dodo.json")
	srv, err := daemon.NewServer("test-multi-daemon", sockPath, metaPath, filepath.Join(root, "config.json"), "0.2.0-test", root)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        root,
		Config:      cfg,
		DaemonID:    "test-multi-daemon",
		DaemonSock:  sockPath,
		SkipTermPTY: true,
	})
	defer mgr.Close()
	termPane := mgr.FocusKind(core.PaneTerminal)
	termRef := mgr.PaneRefByID(termPane.ID)
	srv.SetControlHandler(mgr.HandleControlRPC)
	srv.Start(0)

	// 1. AGY camelCase PreToolUse -> exit 0 + protojson {"decision":"deny","reason":...}
	agyPre := `{"hookEventName":"PreToolUse","conversationId":"conv-1","toolCall":{"id":"t1","name":"run_command","args":{"CommandLine":"rm -rf /"}},"cwd":` + mustJSONStr(root) + `}`
	var out bytes.Buffer
	code, err := runHookCLIWithEnv(
		[]string{"emit", "--strict", "--agent", "agy", "--socket", sockPath, "-t", termRef},
		muxCLIEnv{Stdout: &out, Stderr: &out, Stdin: strings.NewReader(agyPre)},
	)
	if err != nil || code != 0 {
		t.Fatalf("AGY PreToolUse deny failed: code=%d err=%v out=%s", code, err, out.String())
	}
	if !strings.Contains(out.String(), `"decision":"deny"`) || !strings.Contains(out.String(), "agy blocked rm") {
		t.Fatalf("expected AGY protojson deny on stdout, got:\n%s", out.String())
	}

	// 2. AGY Stop with no-op decision returns valid empty JSON object "{}" on stdout.
	out.Reset()
	agyStop := `{"hookEventName":"Stop","terminationReason":"NO_TOOL_CALL","cwd":` + mustJSONStr(root) + `}`
	code, err = runHookCLIWithEnv(
		[]string{"emit", "--strict", "--agent", "agy", "--socket", sockPath, "-t", termRef},
		muxCLIEnv{Stdout: &out, Stderr: &out, Stdin: strings.NewReader(agyStop)},
	)
	if err != nil || code != 0 || strings.TrimSpace(out.String()) != "{}" {
		t.Fatalf("expected AGY Stop to output {}, got code=%d err=%v out=%q", code, err, out.String())
	}

	// 2b. Codex hooks.json PreToolUse deny returns exit 2 + stderr reason + {"decision":"block"}.
	out.Reset()
	var errOut bytes.Buffer
	codexPre := `{"hook_event_name":"PreToolUse","session_id":"cx-1","tool_name":"Bash","tool_input":{"command":"rm -rf /"},"cwd":` + mustJSONStr(root) + `}`
	code, err = runHookCLIWithEnv(
		[]string{"emit", "--strict", "--agent", "codex", "--socket", sockPath, "-t", termRef},
		muxCLIEnv{Stdout: &out, Stderr: &errOut, Stdin: strings.NewReader(codexPre)},
	)
	if err != nil || code != 2 {
		t.Fatalf("expected Codex PreToolUse deny exit 2, got code=%d err=%v stdout=%q stderr=%q", code, err, out.String(), errOut.String())
	}
	if !strings.Contains(errOut.String(), "codex blocked rm") || !strings.Contains(out.String(), `"decision":"block"`) {
		t.Fatalf("expected Codex deny reason on stderr and block JSON on stdout, stdout=%q stderr=%q", out.String(), errOut.String())
	}

	// A denial must reach Pi and leave the next frame independent.
	out.Reset()
	frames := codexPre + "\n" + `{"hook_event_name":"PreToolUse","tool_name":"Read"}` + "\n" + codexPre + "\n"
	code, err = runHookCLIWithEnv([]string{"emit", "--agent", "pi", "--stream", "--strict", "--socket", sockPath, "-t", termRef}, muxCLIEnv{Stdout: &out, Stdin: strings.NewReader(frames)})
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if err != nil || code != 0 || len(lines) != 3 {
		t.Fatalf("hook stream: %d %v %q", code, err, out.String())
	}
	for i, line := range lines {
		var resp daemon.MuxHookResponse
		if json.Unmarshal([]byte(line), &resp) != nil || (resp.Decision == "deny") != (i != 1) {
			t.Fatalf("frame %d: %s", i, line)
		}
	}

	// Only the policy hook sees authorized command text. Missing input
	// blocks matching policies but has no effect on unrelated tools.
	for _, tc := range []struct {
		tool, fields, decision, reason string
		incomplete                     bool
	}{
		{"Bash", `{}`, "deny", "privacy settings", true},
		{"Bash", `{}`, "deny", "privacy settings", false},
		{"Bash", `{"command":"safe sample"}`, "allow", "", false},
		{"Bash", `{"command":"other sample"}`, "deny", "command rejected", false},
		{"Read", `{}`, "allow", "", true},
	} {
		payload, _ := json.Marshal(map[string]any{"hook_event_name": "PreToolUse", "tool_name": tc.tool, "tool_input": map[string]any{}, "pi_policy": map[string]any{"fields": json.RawMessage(tc.fields), "incomplete": tc.incomplete}})
		req := daemon.MuxHookRequest{Agent: "pi"}
		mergeHookPayload(&req, payload)
		if req.Message != "" || req.Payload["pi_policy"] != nil || req.PiPolicy == nil {
			t.Fatal("policy data not isolated")
		}
		out.Reset()
		code, err = runHookCLIWithEnv([]string{"emit", "--agent", "pi", "--stream", "--strict", "--socket", sockPath, "-t", termRef}, muxCLIEnv{Stdout: &out, Stdin: bytes.NewReader(payload)})
		var resp daemon.MuxHookResponse
		if err != nil || code != 0 || json.Unmarshal(out.Bytes(), &resp) != nil || resp.Decision != tc.decision || !strings.Contains(resp.Reason, tc.reason) || (tc.decision == "allow" && (!resp.OK || !resp.PiPolicyChecked)) {
			t.Fatalf("Pi policy %+v: %q, %v", tc, out.String(), err)
		}
	}

	// 3. Pi & OpenCode emit events update terminal pane status cleanly.
	for _, agent := range []string{"pi", "opencode"} {
		out.Reset()
		payload := `{"hook_event_name":"Stop","message":"done from ` + agent + `","cwd":` + mustJSONStr(root) + `}`
		code, err = runHookCLIWithEnv(
			[]string{"emit", "--strict", "--agent", agent, "--socket", sockPath, "-t", termRef, "--json"},
			muxCLIEnv{Stdout: &out, Stderr: &out, Stdin: strings.NewReader(payload)},
		)
		if err != nil || code != 0 {
			t.Fatalf("%s hook emit failed: code=%d err=%v out=%s", agent, code, err, out.String())
		}
		if ext := termPane.ExternalAgentStatus(); ext == nil || ext.Agent != agent || ext.State != "completed" {
			t.Fatalf("expected terminal pane updated for %s, got %+v", agent, ext)
		}
	}

	// 4. `dodo mux events --timeout` exits with unified timeout code 124 (matching `mux wait`).
	srv.SetSubscribeHandler(mgr.HandleSubscribeRPC)
	out.Reset()
	code, err = muxCmdEvents(muxGlobalOpts{SocketPath: sockPath, JSON: true}, []string{"--types", "agent.permission", "--timeout", "80ms"}, muxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != muxExitTimeout {
		t.Fatalf("expected mux events --timeout to exit %d, got code=%d err=%v out=%q", muxExitTimeout, code, err, out.String())
	}
}

func TestHookInstallProjectPiPrintsApproveHint(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), ".pi", "extensions", "dodo-hook.js")
	var out, errBuf bytes.Buffer
	code, err := runHookCLIWithEnv([]string{"install", "pi", "--config-file", cfgPath, "--binary", "/usr/local/bin/dodo"}, muxCLIEnv{Stdout: &out, Stderr: &errBuf})
	if err != nil || code != 0 {
		t.Fatalf("hook install pi failed: code=%d err=%v out=%q err=%q", code, err, out.String(), errBuf.String())
	}
	if !strings.Contains(out.String(), "pi --approve") {
		t.Fatalf("expected project-local pi install to print `pi --approve` hint, got:\n%s", out.String())
	}
}

func TestMergeHookPayloadStopIgnoresUserPromptFields(t *testing.T) {
	// AGY Stop payload often includes lastUserInput / prompt without an assistant reply:
	// Stop must NOT broadcast the user's prompt as the done message body.
	var req daemon.MuxHookRequest
	mergeHookPayload(&req, []byte(`{"hook_event_name":"Stop","lastUserInput":"user original prompt","prompt":"user original prompt"}`))
	if req.Message != "" {
		t.Fatalf("expected Stop payload not to copy lastUserInput/prompt into Message, got %q", req.Message)
	}
	// When assistant reply IS present, Stop extracts it.
	var req2 daemon.MuxHookRequest
	mergeHookPayload(&req2, []byte(`{"hook_event_name":"Stop","lastUserInput":"user prompt","assistantMessage":"final assistant answer"}`))
	if req2.Message != "final assistant answer" {
		t.Fatalf("expected Stop payload to extract assistantMessage, got %q", req2.Message)
	}
	// Non-Stop turn-start hook still extracts prompt/lastUserInput normally.
	var req3 daemon.MuxHookRequest
	mergeHookPayload(&req3, []byte(`{"hook_event_name":"UserPromptSubmit","prompt":"run tests"}`))
	if req3.Message != "run tests" {
		t.Fatalf("expected UserPromptSubmit to extract prompt, got %q", req3.Message)
	}
}

func TestHookCLIEmitIgnoresExternalToolWithoutDodoEnv(t *testing.T) {
	for _, k := range []string{"DODO_PANE_REF", "DODO_PANE_UID", "DODO_DAEMON_SOCK", "DODO_DAEMON_ID", "DODO_WORKSPACE_ID", "DODO_WORKSPACE_REF"} {
		t.Setenv(k, "")
	}
	// Non-shared-daemon agents (claude, codex, gemini, pi, opencode) invoked outside
	// Dodo without any DODO_* env vars or explicit targeting flags must be a silent no-op.
	for _, agent := range []string{"claude", "codex", "gemini", "pi", "opencode"} {
		var out bytes.Buffer
		code, err := runHookCLIWithEnv(
			[]string{"emit", "--agent", agent},
			muxCLIEnv{Stdout: &out, Stderr: &out, Stdin: strings.NewReader(`{"hook_event_name":"PreToolUse","tool_name":"Bash"}`)},
		)
		if err != nil || code != 0 {
			t.Fatalf("agent %s outside Dodo: expected silent no-op (code=0, err=nil), got code=%d err=%v", agent, code, err)
		}
		if strings.TrimSpace(out.String()) != "" {
			t.Fatalf("agent %s outside Dodo: expected empty stdout, got %q", agent, out.String())
		}
	}

	// With --strict, invoking outside Dodo without targeting flags returns an explicit error.
	var strictOut bytes.Buffer
	code, err := runHookCLIWithEnv(
		[]string{"emit", "--strict", "--agent", "claude"},
		muxCLIEnv{Stdout: &strictOut, Stderr: &strictOut, Stdin: strings.NewReader(`{"hook_event_name":"PreToolUse"}`)},
	)
	if err == nil || code == 0 {
		t.Fatalf("expected --strict outside Dodo to fail, got code=%d err=%v", code, err)
	}
}

func mustJSONStr(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}
