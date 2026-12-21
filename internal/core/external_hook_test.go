package core

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"dodo/internal/config"
	"dodo/internal/daemon"
)

func TestClassifyExternalHookEvent(t *testing.T) {
	cases := []struct {
		event, tool, msg string
		payload          map[string]any
		wantState        string
		wantDodoEv       string
		wantDiff         bool
	}{
		{"UserPromptSubmit", "", "", nil, "running", "", false},
		{"PreToolUse", "Bash", "go test", nil, "running", "PreToolUse", false},
		{"PostToolUse", "Edit", "", nil, "running", "PostToolUse", true},
		{"PostToolUse", "Read", "", nil, "running", "PostToolUse", false},
		{"PostEdit", "Write", "", nil, "running", "PostEdit", true},
		{"PermissionRequest", "Bash", "Run rm?", nil, "permission", "", false},
		{"Notification", "", "", map[string]any{"notification_type": "permission_prompt"}, "permission", "", false},
		{"Notification", "", "", map[string]any{"notification_type": "idle_prompt"}, "idle", "", false},
		{"notify", "", "", map[string]any{"type": "agent-turn-complete"}, "completed", "Stop", true},
		{"notify", "", "", map[string]any{"type": "mcp-startup-complete"}, "completed", "", false},
		{"notify", "", "", map[string]any{"type": "auth-complete"}, "completed", "", false},
		{"Stop", "", "", nil, "completed", "Stop", true},
		{"agent-turn-complete", "", "Done", nil, "completed", "Stop", true},
		{"BeforeTool", "shell", "", nil, "running", "PreToolUse", false},
		{"AfterAgent", "", "", nil, "completed", "Stop", true},
		{"PostToolUseFailure", "Bash", "exit 1", nil, "running", "", false},
		{"error", "", "fatal crash", nil, "error", "", false},
		{"SessionEnd", "", "", nil, "clear", "", false},
	}
	for _, tc := range cases {
		got := ClassifyExternalHookEvent(tc.event, tc.tool, tc.msg, tc.payload)
		if got.State != tc.wantState || got.DodoEvent != tc.wantDodoEv || got.RefreshDiff != tc.wantDiff {
			t.Errorf("ClassifyExternalHookEvent(%q,%q) = %+v, want state=%q dodoEv=%q diff=%v",
				tc.event, tc.tool, got, tc.wantState, tc.wantDodoEv, tc.wantDiff)
		}
	}
}

func TestMuxHookUpdatesTelemetryStatsPermissionsAndEvents(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        dir,
		Config:      cfg,
		SkipTermPTY: true,
	})
	defer mgr.Close()

	termPane := mgr.FocusKind(PaneTerminal)
	if termPane == nil {
		t.Fatal("expected terminal pane created")
	}
	termRef := mgr.PaneRefByID(termPane.ID)

	evCh, unsub := mgr.events.Subscribe(termPane.ID, 16)
	defer unsub()

	// 1. Report PreToolUse from Claude Code -> marks terminal pane running in stats & sidebar.
	raw, err := mgr.HandleControlRPC(context.Background(), daemon.ActionMuxHook, mustMarshal(t, daemon.MuxHookRequest{
		Target:  termRef,
		Agent:   "claude",
		Event:   "PreToolUse",
		Tool:    "Bash",
		Message: "go test ./...",
	}))
	if err != nil {
		t.Fatalf("mux.hook PreToolUse failed: %v", err)
	}
	var resp daemon.MuxHookResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.OK || resp.PaneID != termPane.ID || resp.State != "running" {
		t.Fatalf("unexpected hook response: %+v", resp)
	}
	if g := mgr.GlobalStats(); g.RunningAgents != 1 || g.PendingPermissions != 0 {
		t.Fatalf("expected 1 running agent in GlobalStats, got %+v", g)
	}
	if wsSt := mgr.WorkspaceStatuses(); len(wsSt) != 1 || wsSt[0].RunningCount != 1 {
		t.Fatalf("expected RunningCount=1 in WorkspaceStatuses, got %+v", wsSt)
	}

	// 2. Report PermissionRequest -> increments pending permissions and makes JumpToPendingPermission find the terminal pane.
	if _, err := mgr.HandleControlRPC(context.Background(), daemon.ActionMuxHook, mustMarshal(t, daemon.MuxHookRequest{
		Target:  termRef,
		Agent:   "claude",
		Event:   "PermissionRequest",
		Tool:    "Bash",
		Message: "Allow running git push?",
	})); err != nil {
		t.Fatalf("mux.hook PermissionRequest failed: %v", err)
	}
	if g := mgr.GlobalStats(); g.PendingPermissions != 1 || g.RunningAgents != 0 {
		t.Fatalf("expected 1 pending permission in GlobalStats, got %+v", g)
	}
	_, jp, perm := mgr.JumpToPendingPermission()
	if jp == nil || jp.ID != termPane.ID || perm == nil || perm.AgentName != "claude" {
		t.Fatalf("expected JumpToPendingPermission to focus terminal pane %d, got pane=%+v perm=%+v", termPane.ID, jp, perm)
	}

	// Verify pane list reflects external agent status.
	listRaw, err := mgr.HandleControlRPC(context.Background(), daemon.ActionMuxList, nil)
	if err != nil {
		t.Fatal(err)
	}
	var listRes daemon.MuxListResponse
	if err := json.Unmarshal(listRaw, &listRes); err != nil {
		t.Fatal(err)
	}
	foundTerm := false
	for _, p := range listRes.Workspaces[0].Panes {
		if p.PaneID == termPane.ID {
			foundTerm = true
			if p.ExternalAgent != "claude" || p.ExternalAgentState != "permission" || p.PendingPermissions != 1 {
				t.Fatalf("unexpected external agent fields in mux.list: %+v", p)
			}
		}
	}
	if !foundTerm {
		t.Fatal("terminal pane missing from mux.list")
	}

	// 3. Report SessionEnd -> clears external agent status.
	if _, err := mgr.HandleControlRPC(context.Background(), daemon.ActionMuxHook, mustMarshal(t, daemon.MuxHookRequest{
		Target: termRef,
		Agent:  "claude",
		Event:  "SessionEnd",
	})); err != nil {
		t.Fatal(err)
	}
	if ext := termPane.ExternalAgentStatus(); ext != nil {
		t.Fatalf("expected SessionEnd to clear ExternalAgent, got %+v", ext)
	}

	// Verify muxEventBus received external_agent.hook + agent.permission events.
	seenHook, seenPerm := false, false
	deadline := time.After(500 * time.Millisecond)
	for !(seenHook && seenPerm) {
		select {
		case ev := <-evCh:
			if ev.Type == "external_agent.hook" {
				seenHook = true
			}
			if ev.Type == "agent.permission" {
				seenPerm = true
			}
		case <-deadline:
			t.Fatalf("timed out waiting for mux events: seenHook=%v seenPerm=%v", seenHook, seenPerm)
		}
	}
}

func TestMuxHookEvaluatesConfiguredAgentPreToolHook(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell hook test uses /bin/sh")
	}
	dir := t.TempDir()
	cfg := config.Default()
	claudeCfg := cfg.Agents["claude"]
	claudeCfg.Hooks = []config.AgentHookConfig{
		{
			Event:     "PreToolUse",
			MatchTool: "Command",
			Command:   "/bin/sh",
			Args:      []string{"-c", `echo '{"decision":"deny","reason":"blocked bash"}'`},
		},
	}
	cfg.Agents["claude"] = claudeCfg

	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        dir,
		Config:      cfg,
		SkipTermPTY: true,
	})
	defer mgr.Close()
	termPane := mgr.FocusKind(PaneTerminal)
	termRef := mgr.PaneRefByID(termPane.ID)

	raw, err := mgr.HandleControlRPC(context.Background(), daemon.ActionMuxHook, mustMarshal(t, daemon.MuxHookRequest{
		Target:  termRef,
		Agent:   "claude",
		Event:   "PreToolUse",
		Tool:    "Bash",
		Message: "rm -rf /",
	}))
	if err != nil {
		t.Fatalf("mux.hook failed: %v", err)
	}
	var resp daemon.MuxHookResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Decision != "deny" || resp.Reason != "blocked bash" {
		t.Fatalf("expected PreToolUse deny decision from configured hook, got %+v", resp)
	}
}

func TestMuxHookClaudePostToolUseEditTriggersPostEditAndCWDTargetsNonTerminalWorkspace(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell hook test uses /bin/sh")
	}
	dir1 := t.TempDir()
	dir2 := t.TempDir()
	cfg := config.Default()
	claudeCfg := cfg.Agents["claude"]
	claudeCfg.Hooks = []config.AgentHookConfig{
		{
			Event:     "PostEdit",
			MatchTool: "Edit",
			Command:   "/bin/sh",
			Args:      []string{"-c", `echo 'post-edit-ran'`},
		},
		{
			Event:     "PostToolUse",
			MatchTool: "Edit",
			Command:   "/bin/sh",
			Args:      []string{"-c", `echo 'post-tool-ran'`},
		},
	}
	cfg.Agents["claude"] = claudeCfg

	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        dir1,
		Config:      cfg,
		SkipTermPTY: true,
	})
	defer mgr.Close()

	// Create a second workspace with NO terminal pane, keeping ws1 active.
	mgr.mu.Lock()
	ws2, _ := mgr.newWorkspaceLocked("ws2", dir2, false, "", "", PaneAgent)
	mgr.workspaces = append(mgr.workspaces, ws2)
	mgr.mu.Unlock()
	if ws2 == nil {
		t.Fatal("expected second workspace created")
	}
	mgr.SwitchWorkspaceByIndex(1)

	raw, err := mgr.HandleControlRPC(context.Background(), daemon.ActionMuxHook, mustMarshal(t, daemon.MuxHookRequest{
		Agent:    "claude",
		Event:    "PostToolUse",
		Tool:     "Edit",
		FilePath: filepath.Join(dir2, "main.go"),
		CWD:      dir2,
	}))
	if err != nil {
		t.Fatalf("mux.hook PostToolUse failed: %v", err)
	}
	var resp daemon.MuxHookResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatal(err)
	}
	if resp.WorkspaceID != ws2.ID {
		t.Fatalf("expected CWD %q to route to ws2 (%d), got workspace %d", dir2, ws2.ID, resp.WorkspaceID)
	}
	if !strings.Contains(resp.Feedback, "post-edit-ran") || !strings.Contains(resp.Feedback, "post-tool-ran") {
		t.Fatalf("expected both PostEdit and PostToolUse feedback, got %q", resp.Feedback)
	}
}

func TestMuxHookPostToolUseReadDoesNotTriggerPostEditWhileEditAndWriteDo(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell hook test uses /bin/sh")
	}
	dir := t.TempDir()
	counterFile := filepath.Join(dir, "post_edit_runs.log")
	cfg := config.Default()
	claudeCfg := cfg.Agents["claude"]
	// Unrestricted MatchTool PostEdit hook: must ONLY fire for actual edit/write tools, never Read.
	claudeCfg.Hooks = []config.AgentHookConfig{
		{
			Event:   "PostEdit",
			Command: "/bin/sh",
			Args:    []string{"-c", `echo edit-ran >> ` + counterFile + `; echo edit-ran`},
		},
	}
	cfg.Agents["claude"] = claudeCfg

	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        dir,
		Config:      cfg,
		SkipTermPTY: true,
	})
	defer mgr.Close()
	termPane := mgr.FocusKind(PaneTerminal)
	termRef := mgr.PaneRefByID(termPane.ID)

	sendPost := func(tool string) daemon.MuxHookResponse {
		t.Helper()
		raw, err := mgr.HandleControlRPC(context.Background(), daemon.ActionMuxHook, mustMarshal(t, daemon.MuxHookRequest{
			Target:   termRef,
			Agent:    "claude",
			Event:    "PostToolUse",
			Tool:     tool,
			FilePath: filepath.Join(dir, "main.go"),
			CWD:      dir,
		}))
		if err != nil {
			t.Fatalf("mux.hook PostToolUse/%s failed: %v", tool, err)
		}
		var resp daemon.MuxHookResponse
		if err := json.Unmarshal(raw, &resp); err != nil {
			t.Fatal(err)
		}
		return resp
	}

	// 1. Read with FilePath must NOT trigger PostEdit.
	readResp := sendPost("Read")
	if readResp.Feedback != "" {
		t.Fatalf("PostToolUse/Read with file_path must not trigger PostEdit, got feedback=%q", readResp.Feedback)
	}
	if _, err := os.Stat(counterFile); !os.IsNotExist(err) {
		t.Fatalf("expected PostEdit hook not to execute on Read, stat err=%v", err)
	}

	// 2. Edit triggers PostEdit exactly once.
	editResp := sendPost("Edit")
	if editResp.Feedback != "edit-ran" {
		t.Fatalf("expected PostToolUse/Edit to run PostEdit once, got feedback=%q", editResp.Feedback)
	}
	data, err := os.ReadFile(counterFile)
	if err != nil || len(strings.Split(strings.TrimSpace(string(data)), "\n")) != 1 {
		t.Fatalf("expected 1 PostEdit execution after Edit, got %q err=%v", string(data), err)
	}

	// 3. Write triggers PostEdit exactly once more (total = 2).
	writeResp := sendPost("Write")
	if writeResp.Feedback != "edit-ran" {
		t.Fatalf("expected PostToolUse/Write to run PostEdit once, got feedback=%q", writeResp.Feedback)
	}
	data, err = os.ReadFile(counterFile)
	if err != nil || len(strings.Split(strings.TrimSpace(string(data)), "\n")) != 2 {
		t.Fatalf("expected 2 PostEdit executions after Edit+Write, got %q err=%v", string(data), err)
	}
}

func TestMuxHookNestedParentChildWorkspaceRoutesToChildAndRunsHookInChildDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell hook test uses /bin/sh")
	}
	parentDir := t.TempDir()
	childDir := filepath.Join(parentDir, "child")
	grandchildDir := filepath.Join(childDir, "pkg")
	if err := os.MkdirAll(grandchildDir, 0o755); err != nil {
		t.Fatal(err)
	}

	cfg := config.Default()
	claudeCfg := cfg.Agents["claude"]
	claudeCfg.Hooks = []config.AgentHookConfig{
		{
			Event:   "PostToolUse",
			Command: "/bin/sh",
			Args:    []string{"-c", "pwd"},
		},
	}
	cfg.Agents["claude"] = claudeCfg

	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        parentDir,
		Config:      cfg,
		SkipTermPTY: true,
	})
	defer mgr.Close()

	// Workspace 1 (parentDir) is active and has a Terminal pane.
	if tp := mgr.FocusKind(PaneTerminal); tp == nil {
		t.Fatal("expected terminal pane in parent workspace")
	}

	// Workspace 2 (parentDir/child) has ONLY an Agent pane (no Terminal pane), and ws1 stays active.
	mgr.mu.Lock()
	ws2, _ := mgr.newWorkspaceLocked("child", childDir, false, "", "", PaneAgent)
	mgr.workspaces = append(mgr.workspaces, ws2)
	mgr.mu.Unlock()
	mgr.SwitchWorkspaceByIndex(1)

	wantChildDir := canonicalHookPath(childDir)
	for _, cwd := range []string{childDir, grandchildDir} {
		raw, err := mgr.HandleControlRPC(context.Background(), daemon.ActionMuxHook, mustMarshal(t, daemon.MuxHookRequest{
			Agent: "claude",
			Event: "PostToolUse",
			Tool:  "Bash",
			CWD:   cwd,
		}))
		if err != nil {
			t.Fatalf("mux.hook CWD=%q failed: %v", cwd, err)
		}
		var resp daemon.MuxHookResponse
		if err := json.Unmarshal(raw, &resp); err != nil {
			t.Fatal(err)
		}
		if resp.WorkspaceID != ws2.ID {
			t.Fatalf("CWD=%q: expected nested child workspace %d, got workspace %d", cwd, ws2.ID, resp.WorkspaceID)
		}
		if gotDir := canonicalHookPath(strings.TrimSpace(resp.Feedback)); gotDir != wantChildDir {
			t.Fatalf("CWD=%q: expected hook to execute in %q, got %q", cwd, wantChildDir, gotDir)
		}
	}
}

func mustMarshal(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
