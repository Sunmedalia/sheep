package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"dodo/internal/acp"
	"dodo/internal/config"
	"dodo/internal/daemon"
	"dodo/internal/terminal"
)

func TestMuxTargetResolutionV2AndPredicates(t *testing.T) {
	root := t.TempDir()
	subDir := filepath.Join(root, "submod")
	if err := os.MkdirAll(subDir, 0755); err != nil {
		t.Fatal(err)
	}
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        root,
		Config:      config.Default(),
		DaemonID:    "d-test",
		DaemonSock:  "/tmp/d-test.sock",
		SkipTermPTY: true,
	})
	defer mgr.Close()

	// Verify agent self-orchestration env was injected on initial Agent pane.
	ws1 := mgr.ActiveWorkspace()
	ag1 := ws1.ActivePane()
	if ag1 == nil || ag1.Agent == nil {
		t.Fatal("expected initial agent pane")
	}
	ag1.Agent.mu.RLock()
	envJoined := strings.Join(ag1.Agent.muxEnv, ";")
	ag1.Agent.mu.RUnlock()
	for _, want := range []string{"DODO_DAEMON_ID=d-test", "DODO_DAEMON_SOCK=/tmp/d-test.sock", "DODO_WORKSPACE_ID=1", "DODO_WORKSPACE_REF=w1", fmt.Sprintf("DODO_PANE_REF=%s", ag1.ScopeRef(ws1.ID)), fmt.Sprintf("DODO_PANE_UID=%s", ag1.UID)} {
		if !strings.Contains(envJoined, want) {
			t.Fatalf("expected %q in agent muxEnv %q", want, envJoined)
		}
	}

	// Split terminal with custom dir & title.
	spRes, err := mgr.muxSplit(daemon.MuxSplitRequest{
		Axis:  "vertical",
		Kind:  "terminal",
		Dir:   "submod",
		Title: "runner",
	})
	if err != nil {
		t.Fatalf("muxSplit failed: %v", err)
	}
	if spRes.Pane.Title != "runner" || filepath.Clean(spRes.Pane.CWD) != filepath.Clean(subDir) {
		t.Fatalf("expected custom title/dir on split pane, got %+v", spRes.Pane)
	}
	termID := spRes.Pane.PaneID
	termRef := spRes.Pane.Ref

	// Invalid dir should fail cleanly.
	if _, err := mgr.muxSplit(daemon.MuxSplitRequest{Kind: "terminal", Dir: "does-not-exist"}); err == nil {
		t.Fatal("expected error for nonexistent split dir")
	}

	// Hide terminal and verify `-t term` still resolves the hidden keep-alive pane!
	if _, err := mgr.muxHide(daemon.MuxTargetRequest{Target: termRef}); err != nil {
		t.Fatalf("muxHide failed: %v", err)
	}
	mgr.mu.RLock()
	_, resolvedHidden, err := mgr.resolveTargetLocked("term")
	mgr.mu.RUnlock()
	if err != nil || resolvedHidden == nil || resolvedHidden.ID != termID {
		t.Fatalf("expected -t term to find hidden terminal p%d, got %v err=%v", termID, resolvedHidden, err)
	}

	// Test "active", "state:hidden", "title:runner", "cwd:submod", "main:runner", and "w1:t1.runner".
	cases := []struct {
		spec   string
		wantID int
	}{
		{"active", ag1.ID},
		{"state:hidden", termID},
		{"title:runner", termID},
		{"cwd:submod", termID},
		{"main:runner", termID},
		{"w1:t1.runner", termID},
	}
	for _, tc := range cases {
		mgr.mu.RLock()
		_, p, err := mgr.resolveTargetLocked(tc.spec)
		mgr.mu.RUnlock()
		if err != nil || p == nil || p.ID != tc.wantID {
			t.Fatalf("resolveTargetLocked(%q) = %v, %v; want p%d", tc.spec, p, err, tc.wantID)
		}
	}

	// Restore and focus term -> "last" should resolve back to ag1.
	if _, err := mgr.muxShow(daemon.MuxTargetRequest{Target: termRef}); err != nil {
		t.Fatalf("muxShow failed: %v", err)
	}
	mgr.mu.RLock()
	_, lastP, err := mgr.resolveTargetLocked("last")
	mgr.mu.RUnlock()
	if err != nil || lastP == nil || lastP.ID != ag1.ID {
		t.Fatalf("expected 'last' to resolve to %%%d, got %v err=%v", ag1.ID, lastP, err)
	}
}

func TestMuxCaptureSinceHashAndDiffFullAndOpen(t *testing.T) {
	root := t.TempDir()
	goFile := filepath.Join(root, "demo.go")
	if err := os.WriteFile(goFile, []byte("package demo\nfunc Hi() {}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	mgr := NewWorkspaceManager(ManagerOptions{Root: root, Config: config.Default(), SkipTermPTY: true})
	defer mgr.Close()

	// Open file via muxOpen -> creates/focuses Files pane and loads file.
	openRes, err := mgr.muxOpen(context.Background(), daemon.MuxOpenRequest{Path: "demo.go", Line: 2})
	if err != nil {
		t.Fatalf("muxOpen: %v", err)
	}
	if openRes.Path != "demo.go" || openRes.PaneID == 0 {
		t.Fatalf("unexpected openRes: %+v", openRes)
	}

	openRef := mgr.PaneRefByID(openRes.PaneID)
	cap1, err := mgr.muxCapture(daemon.MuxCaptureRequest{Target: openRef})
	if err != nil || !cap1.Changed || !strings.Contains(cap1.Text, "func Hi()") {
		t.Fatalf("unexpected cap1: %+v err=%v", cap1, err)
	}
	// SinceHash unchanged must omit Text and Lines!
	cap2, err := mgr.muxCapture(daemon.MuxCaptureRequest{Target: openRef, SinceHash: cap1.Hash})
	if err != nil || cap2.Changed || cap2.Text != "" || len(cap2.Lines) != 0 {
		t.Fatalf("expected empty text/lines when hash unchanged, got changed=%v text=%q lines=%v", cap2.Changed, cap2.Text, cap2.Lines)
	}

	// Record an agent write so Diff pane has a hunk, then capture --full.
	ws := mgr.ActiveWorkspace()
	ws.Review.RecordAgentWrite(goFile, "package demo\nfunc Hi() {}\n", true, "package demo\nfunc Hi() { println(1) }\n", "dodo")
	if _, err := mgr.muxToggle(daemon.MuxToggleRequest{Kind: "diff"}); err != nil {
		t.Fatalf("toggle diff: %v", err)
	}
	diffCap, err := mgr.muxCapture(daemon.MuxCaptureRequest{Target: "diff", Full: true})
	if err != nil || !strings.Contains(diffCap.Text, "--- a/demo.go") || !strings.Contains(diffCap.Text, "+func Hi() { println(1) }") {
		t.Fatalf("expected full unified diff, got %q (err=%v)", diffCap.Text, err)
	}
}

func TestMuxTabsHideSwapRenameAndBusyKillGuard(t *testing.T) {
	root := t.TempDir()
	mgr := NewWorkspaceManager(ManagerOptions{Root: root, Config: config.Default(), SkipTermPTY: true})
	defer mgr.Close()

	// Tabs CRUD.
	nt, err := mgr.muxNewTab(daemon.MuxNewTabRequest{Kind: "terminal", Title: "logs"})
	if err != nil || nt.Tab.Title != "logs" || nt.Tab.Index != 2 {
		t.Fatalf("muxNewTab unexpected: %+v err=%v", nt, err)
	}
	tabs, err := mgr.muxListTabs(daemon.MuxListTabsRequest{})
	if err != nil || len(tabs.Tabs) != 2 {
		t.Fatalf("muxListTabs unexpected: %+v err=%v", tabs, err)
	}
	if _, err := mgr.muxRenameTab(daemon.MuxRenameRequest{Tab: "logs", Title: "server"}); err != nil {
		t.Fatalf("muxRenameTab: %v", err)
	}
	if _, err := mgr.muxSwitchTab(daemon.MuxSwitchTabRequest{Tab: "t1"}); err != nil {
		t.Fatalf("muxSwitchTab: %v", err)
	}
	if _, err := mgr.muxRenameWorkspace(daemon.MuxRenameRequest{Title: "backend"}); err != nil {
		t.Fatalf("muxRenameWorkspace: %v", err)
	}
	if got := mgr.ActiveWorkspace().DisplayTitle(); got != "backend" {
		t.Fatalf("expected workspace title 'backend', got %q", got)
	}

	// Split + swap panes + rename terminal pane.
	sp, err := mgr.muxSplit(daemon.MuxSplitRequest{Axis: "horizontal", Kind: "terminal", Title: "sh1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.muxRenamePane(daemon.MuxRenameRequest{Target: sp.Pane.Ref, Title: "build"}); err != nil {
		t.Fatalf("muxRenamePane: %v", err)
	}
	if _, err := mgr.muxSwapPane(daemon.MuxSwapPaneRequest{Source: "agent", Target: sp.Pane.Ref}); err != nil {
		t.Fatalf("muxSwapPane: %v", err)
	}

	// Busy Agent pane kill guard: mark agent turn active -> kill-pane without force MUST fail with CodeControlBusy.
	ws := mgr.ActiveWorkspace()
	agPane := ws.FindPaneByKindAny(PaneAgent)
	agRef := mgr.PaneRefByID(agPane.ID)
	agPane.Agent.mu.Lock()
	agPane.Agent.turnActive = true
	agPane.Agent.mu.Unlock()

	_, err = mgr.muxKillPane(daemon.MuxTargetRequest{Target: agRef})
	var ce *daemon.ControlError
	if !errors.As(err, &ce) || ce.Code != daemon.CodeControlBusy {
		t.Fatalf("expected CodeControlBusy when killing busy agent without force, got %v", err)
	}
	// With Force: true -> succeeds.
	if _, err := mgr.muxKillPane(daemon.MuxTargetRequest{Target: agRef, Force: true}); err != nil {
		t.Fatalf("expected kill-pane --force to succeed, got %v", err)
	}

	// Kill tab 2 cleanly.
	if _, err := mgr.muxKillTab(daemon.MuxKillTabRequest{Tab: "server"}); err != nil {
		t.Fatalf("muxKillTab: %v", err)
	}
}

func TestMuxAgentPermissionsWaitAndStructuredCapture(t *testing.T) {
	mgr := NewWorkspaceManager(ManagerOptions{Root: t.TempDir(), Config: config.Default(), SkipTermPTY: true})
	defer mgr.Close()

	ws := mgr.ActiveWorkspace()
	agPane := ws.ActivePane()

	// Trigger a blocking permission request in background goroutine.
	permDone := make(chan acp.RequestPermissionResult, 1)
	go func() {
		res, _ := agPane.Agent.requestPermission(context.Background(), acp.RequestPermissionParams{
			ToolCall: acp.ToolCallSummary{
				Title: "Run rm -rf /tmp/foo",
				Kind:  "bash",
			},
			Options: []acp.PermissionOption{
				{OptionID: "allow-once", Kind: acp.PermissionAllowOnce, Name: "Allow once"},
				{OptionID: "reject-once", Kind: acp.PermissionRejectOnce, Name: "Reject"},
			},
		})
		permDone <- res
	}()

	// Event-driven wait --permission should wake up immediately!
	wRes, err := mgr.muxWait(context.Background(), daemon.MuxWaitRequest{
		Target:     "agent",
		Permission: true,
		TimeoutMs:  3000,
		Capture:    true,
	})
	if err != nil || !wRes.Matched || wRes.Reason != "permission" {
		t.Fatalf("expected permission wait wakeup, got %+v err=%v", wRes, err)
	}
	if wRes.Capture == nil || wRes.Capture.Agent == nil || len(wRes.Capture.Agent.Permissions) != 1 {
		t.Fatalf("expected structured agent capture with 1 permission, got %+v", wRes.Capture)
	}

	// List permissions via muxPermissions.
	perms, err := mgr.muxPermissions(daemon.MuxPermissionsRequest{})
	if err != nil || len(perms.Permissions) != 1 || perms.Permissions[0].Title != "Run rm -rf /tmp/foo" {
		t.Fatalf("unexpected permissions response: %+v err=%v", perms, err)
	}

	// Approve via muxApprove.
	appRes, err := mgr.muxApprove(daemon.MuxApproveRequest{
		PermissionID: perms.Permissions[0].ID,
		Decision:     "allow",
	})
	if err != nil || !appRes.OK || appRes.Decision != "allow_once" {
		t.Fatalf("muxApprove failed: %+v err=%v", appRes, err)
	}

	select {
	case res := <-permDone:
		if res.Outcome.OptionID != "allow-once" {
			t.Fatalf("expected allow-once outcome, got %+v", res)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for permission goroutine to unblock")
	}

	// Test muxAgent mode switch.
	agRes, err := mgr.muxAgent(context.Background(), daemon.MuxAgentRequest{
		Target: "agent",
		Op:     "mode",
		Value:  "plan",
	})
	if err != nil || agRes.Mode != "plan" {
		t.Fatalf("muxAgent mode plan failed: %+v err=%v", agRes, err)
	}
}

func TestMuxDumpApplyLayoutAndBatch(t *testing.T) {
	mgr := NewWorkspaceManager(ManagerOptions{Root: t.TempDir(), Config: config.Default(), SkipTermPTY: true})
	defer mgr.Close()

	// Build a 2-pane layout and dump it.
	if _, err := mgr.muxSplit(daemon.MuxSplitRequest{Axis: "vertical", Kind: "terminal", Title: "tests"}); err != nil {
		t.Fatal(err)
	}
	spec, err := mgr.muxDumpLayout(daemon.MuxTargetRequest{})
	if err != nil || len(spec.Tabs) != 1 || spec.Tabs[0].Layout == nil || spec.Tabs[0].Layout.Axis != "vertical" {
		t.Fatalf("unexpected dumped layout: %+v err=%v", spec, err)
	}

	// Apply dumped layout into a new workspace.
	applyRes, err := mgr.muxApplyLayout(context.Background(), daemon.MuxApplyLayoutRequest{
		NewWorkspace: true,
		Spec:         spec,
	})
	if err != nil || !applyRes.OK || len(applyRes.Workspace.Panes) != 2 {
		t.Fatalf("muxApplyLayout failed: %+v err=%v", applyRes, err)
	}

	// Test muxBatch (valid item + failing item + stopOnError).
	bRes, err := mgr.muxBatch(context.Background(), daemon.MuxBatchRequest{
		StopOnError: true,
		Items: []daemon.MuxBatchItem{
			{Action: daemon.ActionMuxList},
			{Action: daemon.ActionMuxFocus, Payload: json.RawMessage(`{"target":"%99999"}`)},
			{Action: daemon.ActionMuxList},
		},
	})
	if err != nil {
		t.Fatalf("muxBatch error: %v", err)
	}
	if bRes.OK || len(bRes.Results) != 2 || !bRes.Results[0].OK || bRes.Results[1].OK {
		t.Fatalf("unexpected batch result: %+v", bRes)
	}
}

func TestMuxRealPTYSendWaitIdleAntiRaceAndExecInPane(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell PTY integration test")
	}
	root := t.TempDir()
	subDir := filepath.Join(root, "nested")
	if err := os.MkdirAll(subDir, 0755); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Shell = "/bin/sh"
	cfg.ShellArgs = nil
	mgr := NewWorkspaceManager(ManagerOptions{Root: root, Config: cfg})
	defer mgr.Close()

	sp, err := mgr.muxSplit(daemon.MuxSplitRequest{Kind: "terminal", Title: "sh-live"})
	if err != nil {
		t.Fatalf("split terminal: %v", err)
	}
	target := sp.Pane.Ref

	// Wait for initial shell prompt to settle.
	if _, err := mgr.muxWait(context.Background(), daemon.MuxWaitRequest{
		Target:    target,
		Idle:      true,
		TimeoutMs: 5000,
	}); err != nil {
		t.Fatalf("wait initial shell idle: %v", err)
	}

	// 1. Anti-race test: send "sleep 0.25; echo ANTI_RACE_DONE" Enter --wait-idle --capture
	// Must wait for sleep to finish and capture ANTI_RACE_DONE!
	sendRes, err := mgr.muxSend(context.Background(), daemon.MuxSendRequest{
		Target:    target,
		Args:      []string{"sleep 0.25; echo ANTI_RACE_DONE", "Enter"},
		WaitIdle:  true,
		Capture:   true,
		TimeoutMs: 8000,
	})
	if err != nil {
		t.Fatalf("muxSend wait-idle failed: %v", err)
	}
	if sendRes.Capture == nil || !strings.Contains(sendRes.Capture.Text, "ANTI_RACE_DONE") {
		t.Fatalf("expected ANTI_RACE_DONE in captured screen (race condition if missing), got:\n%v", sendRes.Capture)
	}

	// 2. Exec --in-pane preserves shell state (cd + export) and returns exact non-zero exit code without trailing blank line.
	ex1, err := mgr.muxExec(context.Background(), daemon.MuxExecRequest{
		Target:    target,
		InPane:    true,
		Command:   fmt.Sprintf("cd %q && export DODO_INPANE_FLAG=42 && echo OK1", subDir),
		TimeoutMs: 8000,
	})
	if err != nil || ex1.ExitCode != 0 || ex1.Output != "OK1" {
		t.Fatalf("in-pane exec 1 failed: %+v err=%v", ex1, err)
	}

	ex2, err := mgr.muxExec(context.Background(), daemon.MuxExecRequest{
		Target:    target,
		InPane:    true,
		Command:   `printf '%s:%s\n' "$(basename "$PWD")" "$DODO_INPANE_FLAG"; (exit 7)`,
		TimeoutMs: 8000,
	})
	if err != nil {
		t.Fatalf("in-pane exec 2 error: %v", err)
	}
	if ex2.ExitCode != 7 || ex2.Output != "nested:42" {
		t.Fatalf("expected nested:42 and exit 7, got exit=%d out=%q", ex2.ExitCode, ex2.Output)
	}

	// 2b. Exec --in-pane --create on a workspace with NO terminal pane auto-creates and runs cleanly.
	mgr2 := NewWorkspaceManager(ManagerOptions{Root: root, Config: cfg})
	defer mgr2.Close()
	exAuto, err := mgr2.muxExec(context.Background(), daemon.MuxExecRequest{
		InPane:    true,
		Create:    true,
		Command:   "echo AUTO_CREATED",
		TimeoutMs: 8000,
	})
	if err != nil || exAuto.ExitCode != 0 || exAuto.Output != "AUTO_CREATED" {
		t.Fatalf("in-pane --create failed: %+v err=%v", exAuto, err)
	}

	// 3. Stateless exec with invalid target MUST error (no silent fallback).
	if _, err := mgr.muxExec(context.Background(), daemon.MuxExecRequest{
		Target:  "w1:t1:p99999",
		Command: "echo nope",
	}); err == nil {
		t.Fatal("expected error for invalid target in stateless mux exec")
	}
}

func TestMuxSubscribeEventsAndFollow(t *testing.T) {
	mgr := NewWorkspaceManager(ManagerOptions{Root: t.TempDir(), Config: config.Default(), SkipTermPTY: true})
	defer mgr.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	evPayload, _ := json.Marshal(daemon.MuxSubscribeRequest{Kind: "events"})
	gotCh := make(chan daemon.MuxEvent, 16)
	readyCh := make(chan struct{})
	errCh := make(chan error, 1)

	go func() {
		errCh <- mgr.HandleSubscribeRPC(ctx, evPayload, func(raw json.RawMessage) error {
			if len(raw) == 0 {
				close(readyCh)
				return nil
			}
			var ev daemon.MuxEvent
			if json.Unmarshal(raw, &ev) == nil {
				gotCh <- ev
			}
			return nil
		})
	}()

	select {
	case <-readyCh:
	case <-time.After(2 * time.Second):
		t.Fatal("subscribe handshake did not complete promptly")
	}

	if _, err := mgr.muxSplit(daemon.MuxSplitRequest{Kind: "files"}); err != nil {
		t.Fatal(err)
	}

	foundCreated := false
	deadline := time.After(2 * time.Second)
	for !foundCreated {
		select {
		case ev := <-gotCh:
			if ev.Type == "pane.created" && ev.Detail == "files" {
				foundCreated = true
			}
		case <-deadline:
			t.Fatal("timed out waiting for pane.created event")
		}
	}
	cancel()
	if err := <-errCh; err != nil {
		t.Fatalf("HandleSubscribeRPC returned unexpected error: %v", err)
	}
}

func TestMuxReviewRegressions(t *testing.T) {
	root := t.TempDir()
	mgr := NewWorkspaceManager(ManagerOptions{Root: root, Config: config.Default(), SkipTermPTY: true})
	defer mgr.Close()

	// 1. Per-pane event bus isolation: noisy pane 999 cannot evict pane 1's events.
	ch1, unsub1 := mgr.events.Subscribe(1, 4)
	defer unsub1()
	mgr.events.Publish(daemon.MuxEvent{Type: "agent.permission", PaneID: 1, Detail: "important"})
	for i := 0; i < 200; i++ {
		mgr.events.Publish(daemon.MuxEvent{Type: "pane.output", PaneID: 999})
	}
	select {
	case ev := <-ch1:
		if ev.PaneID != 1 || ev.Type != "agent.permission" {
			t.Fatalf("unexpected event on pane 1 sub: %+v", ev)
		}
	default:
		t.Fatal("pane 1 event was evicted by noisy pane 999")
	}

	// 2. state:busy must NOT match an exited terminal pane (while state:exited MUST match).
	sp, err := mgr.muxSplit(daemon.MuxSplitRequest{Kind: "terminal", Title: "exited-term"})
	if err != nil {
		t.Fatal(err)
	}
	ws := mgr.ActiveWorkspace()
	termPane := ws.Panes[sp.Pane.PaneID]
	termPane.ActiveTerminal().Exited = true
	mgr.mu.RLock()
	_, busyP, busyErr := mgr.resolveTargetLocked("state:busy")
	_, exitP, exitErr := mgr.resolveTargetLocked("state:exited")
	mgr.mu.RUnlock()
	if busyErr == nil && busyP != nil && busyP.ID == termPane.ID {
		t.Fatal("state:busy must not match an exited terminal pane")
	}
	if exitErr != nil || exitP == nil || exitP.ID != termPane.ID {
		t.Fatalf("expected state:exited to match %%%d, got %v err=%v", termPane.ID, exitP, exitErr)
	}

	// 3. Cross-tab swap clears stale ZoomedPaneID and updates both tabs' ActivePaneID.
	tab1 := ws.WorkspaceTab
	agPane := ws.FindPaneByKindAny(PaneAgent)
	tab1.ActivePaneID = agPane.ID
	tab1.ZoomedPaneID = agPane.ID

	nt, err := mgr.muxNewTab(daemon.MuxNewTabRequest{Kind: "files", Title: "tab2"})
	if err != nil {
		t.Fatal(err)
	}
	tab2 := ws.WorkspaceTab
	if _, err := mgr.muxSwapPane(daemon.MuxSwapPaneRequest{
		Source: mgr.PaneRefByID(agPane.ID),
		Target: nt.Pane.Ref,
	}); err != nil {
		t.Fatalf("cross-tab swap failed: %v", err)
	}
	if tab1.ZoomedPaneID != 0 {
		t.Fatalf("expected tab1 ZoomedPaneID cleared after moving zoomed pane out, got %d", tab1.ZoomedPaneID)
	}
	if tab1.ActivePaneID != nt.Pane.PaneID || tab2.ActivePaneID != agPane.ID {
		t.Fatalf("expected tab ActivePaneIDs updated after cross-tab swap: tab1=%d tab2=%d", tab1.ActivePaneID, tab2.ActivePaneID)
	}

	// 4. muxApplyLayout rejects nonexistent leaf dir BEFORE destroying existing panes.
	beforeCount := len(ws.Panes)
	_, err = mgr.muxApplyLayout(context.Background(), daemon.MuxApplyLayoutRequest{
		Spec: daemon.MuxLayoutSpec{
			Version: 1,
			Tabs: []daemon.MuxTabLayoutSpec{
				{Layout: &daemon.MuxLayoutNodeSpec{Kind: "terminal", Dir: "no-such-subdir"}},
			},
		},
	})
	if err == nil {
		t.Fatal("expected error for nonexistent dir in apply-layout")
	}
	if len(ws.Panes) != beforeCount {
		t.Fatalf("existing panes were destroyed despite upfront validation error: before=%d after=%d", beforeCount, len(ws.Panes))
	}

	// 5. diffAppendedLines handles scrolling + partial last-line completion without re-dumping whole buffer.
	prev := []string{"L1", "L2", "L3", "building "}
	cur := []string{"L3", "building done", "L5"}
	if got := diffAppendedLines(prev, cur); got != "building done\nL5" {
		t.Fatalf("expected only completed/new tail lines, got %q", got)
	}

	// 6. muxApplyLayout respects busy guard on existing workspace unless Force=true,
	//    and does NOT try to recreate a worktree when NewWorkspace=false.
	agPane2 := ws.FindPaneByKindAny(PaneAgent)
	agPane2.Agent.mu.Lock()
	agPane2.Agent.turnActive = true
	agPane2.Agent.mu.Unlock()

	_, err = mgr.muxApplyLayout(context.Background(), daemon.MuxApplyLayoutRequest{
		Spec: daemon.MuxLayoutSpec{
			Version:  1,
			Worktree: "dodo/existing-branch",
			Tabs: []daemon.MuxTabLayoutSpec{
				{Layout: &daemon.MuxLayoutNodeSpec{Kind: "agent"}},
			},
		},
	})
	var ce *daemon.ControlError
	if !errors.As(err, &ce) || ce.Code != daemon.CodeControlBusy {
		t.Fatalf("expected CodeControlBusy when replacing busy workspace without Force, got %v", err)
	}
	resApply, err := mgr.muxApplyLayout(context.Background(), daemon.MuxApplyLayoutRequest{
		Force: true,
		Spec: daemon.MuxLayoutSpec{
			Version:  1,
			Worktree: "dodo/existing-branch",
			Tabs: []daemon.MuxTabLayoutSpec{
				{Layout: &daemon.MuxLayoutNodeSpec{Kind: "agent"}},
			},
		},
	})
	if err != nil || !resApply.OK {
		t.Fatalf("expected apply with Force=true on existing workspace (even with spec.Worktree set) to succeed, got %+v err=%v", resApply, err)
	}
}

func TestMuxRound2RealPTYExitHandling(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell PTY integration test")
	}
	root := t.TempDir()
	cfg := config.Default()
	cfg.Shell = "/bin/sh"
	cfg.ShellArgs = nil
	mgr := NewWorkspaceManager(ManagerOptions{Root: root, Config: cfg})
	defer mgr.Close()

	// 1. send "exit 0" Enter --wait-exit on an auto-closing terminal pane must return reason="exit" (not not_found).
	sp1, err := mgr.muxSplit(daemon.MuxSplitRequest{Kind: "terminal"})
	if err != nil {
		t.Fatal(err)
	}
	t1 := sp1.Pane.Ref
	_, _ = mgr.muxWait(context.Background(), daemon.MuxWaitRequest{Target: t1, Idle: true, TimeoutMs: 5000})

	sendExit, err := mgr.muxSend(context.Background(), daemon.MuxSendRequest{
		Target:    t1,
		Args:      []string{"exit 0", "Enter"},
		WaitExit:  true,
		Capture:   true,
		TimeoutMs: 5000,
	})
	if err != nil || sendExit.Wait == nil || !sendExit.Wait.Matched || sendExit.Wait.Reason != "exit" {
		t.Fatalf("expected --wait-exit on exit 0 pane to succeed with reason=exit, got %+v err=%v", sendExit, err)
	}

	// 2. exec --in-pane running `exit 3` returns exitCode=3 promptly instead of hanging until timeout.
	sp2, err := mgr.muxSplit(daemon.MuxSplitRequest{Kind: "terminal"})
	if err != nil {
		t.Fatal(err)
	}
	t2 := sp2.Pane.Ref
	_, _ = mgr.muxWait(context.Background(), daemon.MuxWaitRequest{Target: t2, Idle: true, TimeoutMs: 5000})

	exExit, err := mgr.muxExec(context.Background(), daemon.MuxExecRequest{
		Target:    t2,
		InPane:    true,
		Command:   "echo BYE; exit 3",
		TimeoutMs: 5000,
	})
	if err != nil || exExit.ExitCode != 3 {
		t.Fatalf("expected --in-pane shell exit 3 to return immediately with exitCode=3, got %+v err=%v", exExit, err)
	}
}

func TestMuxEventsReplayCursorLimitAndOutputIsolation(t *testing.T) {
	mgr := NewWorkspaceManager(ManagerOptions{Root: t.TempDir(), Config: config.Default(), SkipTermPTY: true})
	defer mgr.Close()

	termPane := mgr.FocusKind(PaneTerminal)
	termRef := mgr.PaneRefByID(termPane.ID)

	// Record cursor via muxList before work begins.
	cursor := mgr.muxList(daemon.MuxListRequest{}).EventSeq
	if cursor == 0 {
		t.Fatal("expected non-zero EventSeq in muxList")
	}

	// Publish a lifecycle event followed by 350 noisy pane.output events:
	// output bursts must NOT evict lifecycle events from replay history.
	mgr.publishEvent(daemon.MuxEvent{Type: "agent.turn_start", PaneID: termPane.ID, Detail: "pi"})
	for i := 0; i < 350; i++ {
		mgr.publishEvent(daemon.MuxEvent{Type: "pane.output", PaneID: termPane.ID})
	}
	mgr.publishEvent(daemon.MuxEvent{Type: "agent.turn_end", PaneID: termPane.ID, Detail: "pi"})

	// Replay with --since-seq cursor, filtered to agent.turn_end, --no-follow.
	reqRaw, _ := json.Marshal(daemon.MuxSubscribeRequest{
		Kind:     "events",
		Target:   termRef,
		Types:    []string{"agent.turn_end"},
		Replay:   true,
		SinceSeq: cursor,
		NoFollow: true,
	})
	var got []daemon.MuxEvent
	err := mgr.HandleSubscribeRPC(context.Background(), reqRaw, func(raw json.RawMessage) error {
		if len(raw) == 0 {
			return nil
		}
		var ev daemon.MuxEvent
		if json.Unmarshal(raw, &ev) == nil {
			got = append(got, ev)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("replay HandleSubscribeRPC failed: %v", err)
	}
	if len(got) != 1 || got[0].Type != "agent.turn_end" || got[0].Seq <= cursor {
		t.Fatalf("expected 1 replayed agent.turn_end with seq > %d, got %+v", cursor, got)
	}

	// Limit=1 stops cleanly after 1st matching event even without NoFollow.
	limitRaw, _ := json.Marshal(daemon.MuxSubscribeRequest{
		Kind:     "events",
		Target:   termRef,
		Types:    []string{"agent.turn_start", "agent.turn_end"},
		Replay:   true,
		SinceSeq: cursor,
		Limit:    1,
	})
	var limited []daemon.MuxEvent
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := mgr.HandleSubscribeRPC(ctx, limitRaw, func(raw json.RawMessage) error {
		if len(raw) == 0 {
			return nil
		}
		var ev daemon.MuxEvent
		if json.Unmarshal(raw, &ev) == nil {
			limited = append(limited, ev)
		}
		return nil
	}); err != nil {
		t.Fatalf("limit HandleSubscribeRPC failed: %v", err)
	}
	if len(limited) != 1 || limited[0].Type != "agent.turn_start" {
		t.Fatalf("expected Limit=1 to stop after agent.turn_start, got %+v", limited)
	}
}

func TestMuxWaitExternalStateReadyUnifiedStateAndKillPaneGuard(t *testing.T) {
	mgr := NewWorkspaceManager(ManagerOptions{Root: t.TempDir(), Config: config.Default(), SkipTermPTY: true})
	defer mgr.Close()

	termPane := mgr.FocusKind(PaneTerminal)
	termRef := mgr.PaneRefByID(termPane.ID)

	// 1. Invalid --external-state fails loudly.
	if _, err := mgr.muxWait(context.Background(), daemon.MuxWaitRequest{
		Target:        termRef,
		ExternalState: "bogus_state",
		TimeoutMs:     500,
	}); err == nil {
		t.Fatal("expected invalid ExternalState to error")
	}

	// 2. --external-agent-ready waits until SessionStart hook sets externalAgent="pi" idle.
	go func() {
		time.Sleep(40 * time.Millisecond)
		_, _ = mgr.muxHook(context.Background(), daemon.MuxHookRequest{
			Target: termRef,
			Agent:  "pi",
			Event:  "SessionStart",
		})
	}()
	readyResp, err := mgr.muxWait(context.Background(), daemon.MuxWaitRequest{
		Target:             termRef,
		ExternalAgentReady: true,
		TimeoutMs:          2000,
	})
	if err != nil || !readyResp.Matched || readyResp.Reason != "external_agent_ready" || readyResp.ExternalAgent != "pi" || readyResp.ExternalAgentState != "idle" {
		t.Fatalf("unexpected external-agent-ready wait response: %+v err=%v", readyResp, err)
	}

	// 3. --external-state turn-end returns immediately when already idle/completed.
	_, _ = mgr.muxHook(context.Background(), daemon.MuxHookRequest{Target: termRef, Agent: "pi", Event: "Stop"})
	immResp, err := mgr.muxWait(context.Background(), daemon.MuxWaitRequest{
		Target:        termRef,
		ExternalState: "turn-end",
		TimeoutMs:     1000,
	})
	if err != nil || !immResp.Matched || immResp.Reason != "external_state" || immResp.ExternalAgentState != "completed" {
		t.Fatalf("expected immediate match on completed external agent, got %+v err=%v", immResp, err)
	}

	// 4. Unified State in muxList and state: target selectors reflect externalAgentState.
	listResp := mgr.muxList(daemon.MuxListRequest{})
	found := false
	for _, p := range listResp.Workspaces[0].Panes {
		if p.PaneID == termPane.ID {
			found = true
			if p.State != "completed" {
				t.Fatalf("expected unified state=completed in muxList, got %+v", p)
			}
		}
	}
	if !found {
		t.Fatal("terminal pane not found in muxList")
	}
	mgr.mu.RLock()
	_, resolvedIdle, err := mgr.resolveTargetLocked("state:idle")
	mgr.mu.RUnlock()
	if err != nil || resolvedIdle == nil {
		t.Fatalf("expected state:idle to match completed external agent pane, err=%v", err)
	}

	// 5. Busy guard: running external agent blocks kill-pane without --force; idle/completed allows kill-pane!
	_, _ = mgr.muxHook(context.Background(), daemon.MuxHookRequest{Target: termRef, Agent: "pi", Event: "PreToolUse", Tool: "Bash"})
	if _, err := mgr.muxKillPane(daemon.MuxTargetRequest{Target: termRef}); err == nil {
		t.Fatal("expected kill-pane without force to refuse while external agent is running")
	}
	_, _ = mgr.muxHook(context.Background(), daemon.MuxHookRequest{Target: termRef, Agent: "pi", Event: "Stop"})
	if _, err := mgr.muxKillPane(daemon.MuxTargetRequest{Target: termRef}); err != nil {
		t.Fatalf("expected kill-pane without force to succeed when external agent is completed, got %v", err)
	}
}

func TestMuxPromptWaitSurvivesToolFailureAndIgnoresStaleCompleted(t *testing.T) {
	mgr := NewWorkspaceManager(ManagerOptions{Root: t.TempDir(), Config: config.Default(), SkipTermPTY: true})
	defer mgr.Close()

	termPane := mgr.FocusKind(PaneTerminal)
	termRef := mgr.PaneRefByID(termPane.ID)

	// Simulate end of round 1: pane is already in ExternalAgentState="completed".
	_, _ = mgr.muxHook(context.Background(), daemon.MuxHookRequest{Target: termRef, Agent: "claude", Event: "Stop", Message: "round 1"})
	preExtMs := termPane.ExternalAgentStatus().UpdatedAt.UnixMilli()

	// Round 2 wait starts BEFORE UserPromptSubmit arrives (>250ms delay, longer than old 120ms/180ms shell grace).
	// Mid-turn PostToolUseFailure must NOT abort the wait with state=error; only Stop completes it.
	go func() {
		time.Sleep(260 * time.Millisecond)
		_, _ = mgr.muxHook(context.Background(), daemon.MuxHookRequest{Target: termRef, Agent: "claude", Event: "UserPromptSubmit"})
		time.Sleep(60 * time.Millisecond)
		_, _ = mgr.muxHook(context.Background(), daemon.MuxHookRequest{Target: termRef, Agent: "claude", Event: "PostToolUseFailure", Tool: "Bash", Message: "missing --reader"})
		time.Sleep(80 * time.Millisecond)
		_, _ = mgr.muxHook(context.Background(), daemon.MuxHookRequest{Target: termRef, Agent: "claude", Event: "Stop", Message: "round 2 done"})
	}()

	start := time.Now()
	wres, err := mgr.muxWait(context.Background(), daemon.MuxWaitRequest{
		Target:               termRef,
		Idle:                 true,
		Blocked:              true,
		Error:                true,
		Exit:                 true,
		AfterSend:            true,
		PreExternalUpdatedMs: preExtMs,
		IntervalMs:           25,
		TimeoutMs:            3000,
	})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("muxWait failed: %v", err)
	}
	if !wres.Matched || wres.State != "completed" {
		t.Fatalf("expected wait to ignore stale completed and mid-turn PostToolUseFailure until Stop, got %+v", wres)
	}
	if elapsed < 350*time.Millisecond {
		t.Fatalf("wait returned prematurely in %v (stale completed or mid-turn tool failure leaked): %+v", elapsed, wres)
	}
}

func TestMuxWaitExternalAgentReadyFallsBackToDetectedIdleAgent(t *testing.T) {
	mgr := NewWorkspaceManager(ManagerOptions{Root: t.TempDir(), Config: config.Default(), SkipTermPTY: true})
	defer mgr.Close()

	termPane := mgr.FocusKind(PaneTerminal)

	// Codex running interactively at its prompt before first hook fires:
	// DetectedAgent is idle and muxList unified State is "idle".
	termPane.SetDetectedAgent(&DetectedTerminalAgent{
		Agent:         "codex",
		AgentName:     "Codex",
		Foreground:    "codex",
		CommandActive: true,
		Running:       false,
		UpdatedAt:     time.Now(),
	})

	listResp := mgr.muxList(daemon.MuxListRequest{})
	found := false
	for _, p := range listResp.Workspaces[0].Panes {
		if p.PaneID == termPane.ID {
			found = true
			if p.State != "idle" || p.DetectedAgent == nil || p.DetectedAgent.ID != "codex" {
				t.Fatalf("expected unified state=idle and detectedAgent=codex before first hook, got %+v", p)
			}
		}
	}
	if !found {
		t.Fatal("terminal pane missing from muxList")
	}

	// Simulate an interactive TUI with BracketedPaste enabled -> --external-agent-ready matches after quiet settle.
	sess, err := terminal.StartBackendWithOptions(newStubTermBackend(), terminal.StartOptions{Width: 80, Height: 24})
	if err != nil {
		t.Fatalf("StartBackendWithOptions: %v", err)
	}
	defer sess.Close()
	sess.Feed([]byte("\x1b[?2004h")) // enable bracketed paste mode like Claude/Codex TUI
	termPane.ActiveTerminal().Session = sess
	termRef := mgr.PaneRefByID(termPane.ID)
	readyResp, err := mgr.muxWait(context.Background(), daemon.MuxWaitRequest{
		Target:             termRef,
		ExternalAgentReady: true,
		IntervalMs:         50,
		TimeoutMs:          2000,
	})
	if err != nil || !readyResp.Matched || readyResp.Reason != "external_agent_ready" || readyResp.ExternalAgent != "codex" {
		t.Fatalf("expected --external-agent-ready fallback to match detected codex, got %+v err=%v", readyResp, err)
	}
	termPane.ActiveTerminal().Session = nil
}

func TestMuxWaitAfterSendReplaysFastFirstTurnEvents(t *testing.T) {
	mgr := NewWorkspaceManager(ManagerOptions{Root: t.TempDir(), Config: config.Default(), SkipTermPTY: true})
	defer mgr.Close()

	termPane := mgr.FocusKind(PaneTerminal)
	termRef := mgr.PaneRefByID(termPane.ID)

	// Before turn 1, ExternalAgent is nil (PreExternalUpdatedMs == 0).
	// Capture PreEventSeq before the turn starts; then both UserPromptSubmit and Stop
	// fire BEFORE muxWait even subscribes (simulating a fast turn during paste-to-Enter).
	preSeq := mgr.events.CurrentSeq()
	_, _ = mgr.muxHook(context.Background(), daemon.MuxHookRequest{Target: termRef, Agent: "claude", Event: "UserPromptSubmit"})
	_, _ = mgr.muxHook(context.Background(), daemon.MuxHookRequest{Target: termRef, Agent: "claude", Event: "Stop", Message: "fast first turn"})

	wres, err := mgr.muxWait(context.Background(), daemon.MuxWaitRequest{
		Target:         termRef,
		Idle:           true,
		Blocked:        true,
		Error:          true,
		Exit:           true,
		AfterSend:      true,
		PreEventSeq:    preSeq,
		HasPreEventSeq: true,
		IntervalMs:     25,
		TimeoutMs:      1000,
	})
	if err != nil || !wres.Matched || wres.State != "completed" {
		t.Fatalf("expected muxWait to match replayed fast first turn immediately, got %+v err=%v", wres, err)
	}
}

func TestKillPaneRefusesStaleCompletedWhenForegroundIsOtherCommand(t *testing.T) {
	mgr := NewWorkspaceManager(ManagerOptions{Root: t.TempDir(), Config: config.Default(), SkipTermPTY: true})
	defer mgr.Close()

	termPane := mgr.FocusKind(PaneTerminal)
	termRef := mgr.PaneRefByID(termPane.ID)
	sess, err := terminal.StartBackendWithOptions(newStubTermBackend(), terminal.StartOptions{Width: 80, Height: 24})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	termPane.ActiveTerminal().Session = sess

	// Agent finished with "completed", then exited and user started `make` (shellIdle=false, DetectedAgent=nil/make).
	_, _ = mgr.muxHook(context.Background(), daemon.MuxHookRequest{Target: termRef, Agent: "pi", Event: "Stop"})
	termPane.SetDetectedAgent(&DetectedTerminalAgent{
		Agent:         "",
		Foreground:    "make",
		CommandActive: true,
		UpdatedAt:     time.Now(),
	})
	if _, err := mgr.muxKillPane(daemon.MuxTargetRequest{Target: termRef}); err == nil {
		t.Fatal("expected kill-pane without --force to refuse when foreground is make despite stale completed externalAgent")
	}

	// Once foreground is confirmed to still be idle `pi`, kill-pane without --force succeeds.
	termPane.SetDetectedAgent(&DetectedTerminalAgent{
		Agent:         "pi",
		AgentName:     "Pi",
		Foreground:    "pi",
		CommandActive: true,
		Running:       false,
		UpdatedAt:     time.Now(),
	})
	if _, err := mgr.muxKillPane(daemon.MuxTargetRequest{Target: termRef}); err != nil {
		t.Fatalf("expected kill-pane without --force to succeed when foreground is confirmed idle pi, got %v", err)
	}
}

func TestSessionStartDoesNotSatisfyAfterSendTurnEnd(t *testing.T) {
	mgr := NewWorkspaceManager(ManagerOptions{Root: t.TempDir(), Config: config.Default(), SkipTermPTY: true})
	defer mgr.Close()

	termPane := mgr.FocusKind(PaneTerminal)
	termRef := mgr.PaneRefByID(termPane.ID)

	preSeq := mgr.events.CurrentSeq()
	_, _ = mgr.muxHook(context.Background(), daemon.MuxHookRequest{Target: termRef, Agent: "codex", Event: "SessionStart"})

	// Verify SessionStart published agent.ready and NOT agent.turn_end.
	replayed, _, unsub := mgr.events.SubscribeWithReplay(termPane.ID, 16, preSeq, true, false)
	unsub()
	sawReady := false
	for _, ev := range replayed {
		if ev.Type == "agent.turn_end" {
			t.Fatalf("SessionStart must not publish agent.turn_end: %+v", replayed)
		}
		if ev.Type == "agent.ready" {
			sawReady = true
		}
	}
	if !sawReady {
		t.Fatalf("expected SessionStart to publish agent.ready, got %+v", replayed)
	}

	// AfterSend wait must NOT return completed when only SessionStart fired (no UserPromptSubmit/Stop).
	wres, err := mgr.muxWait(context.Background(), daemon.MuxWaitRequest{
		Target:         termRef,
		Idle:           true,
		AfterSend:      true,
		PreEventSeq:    preSeq,
		HasPreEventSeq: true,
		IntervalMs:     25,
		TimeoutMs:      250,
	})
	if err == nil || wres.Matched {
		t.Fatalf("expected AfterSend wait to time out when only SessionStart fired, got %+v err=%v", wres, err)
	}
}

func TestExternalAgentReadyDoesNotMatchWhenTrustDialogBlocksScreen(t *testing.T) {
	mgr := NewWorkspaceManager(ManagerOptions{Root: t.TempDir(), Config: config.Default(), SkipTermPTY: true})
	defer mgr.Close()

	termPane := mgr.FocusKind(PaneTerminal)
	termRef := mgr.PaneRefByID(termPane.ID)
	sess, err := terminal.StartBackendWithOptions(newStubTermBackend(), terminal.StartOptions{Width: 80, Height: 24})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	sess.Feed([]byte("Do you trust the contents of this directory?\r\n› 1. Yes, continue\r\n  2. No, quit\r\nPress enter to continue\r\n"))
	termPane.ActiveTerminal().Session = sess

	// Even if hook already reported SessionStart (idle), the visible trust dialog must block ready.
	_, _ = mgr.muxHook(context.Background(), daemon.MuxHookRequest{Target: termRef, Agent: "codex", Event: "SessionStart"})

	wres, err := mgr.muxWait(context.Background(), daemon.MuxWaitRequest{
		Target:             termRef,
		ExternalAgentReady: true,
		IntervalMs:         25,
		TimeoutMs:          250,
	})
	if err == nil || wres.Matched {
		t.Fatalf("expected --external-agent-ready NOT to match while trust dialog is blocking, got %+v err=%v", wres, err)
	}

	// With Blocked: true alongside ExternalAgentReady, it reports blocked immediately.
	blockedRes, err := mgr.muxWait(context.Background(), daemon.MuxWaitRequest{
		Target:             termRef,
		ExternalAgentReady: true,
		Blocked:            true,
		IntervalMs:         25,
		TimeoutMs:          500,
	})
	if err != nil || !blockedRes.Matched || blockedRes.State != "blocked" {
		t.Fatalf("expected blocked state on trust dialog, got %+v err=%v", blockedRes, err)
	}
	termPane.ActiveTerminal().Session = nil
}

func TestMuxSendValidatesWaitFlagsBeforeSendingInput(t *testing.T) {
	mgr := NewWorkspaceManager(ManagerOptions{Root: t.TempDir(), Config: config.Default(), SkipTermPTY: true})
	defer mgr.Close()

	termPane := mgr.FocusKind(PaneTerminal)
	termRef := mgr.PaneRefByID(termPane.ID)
	backend := newStubTermBackend()
	sess, err := terminal.StartBackendWithOptions(backend, terminal.StartOptions{Width: 80, Height: 24})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	termPane.ActiveTerminal().Session = sess

	if _, err := mgr.muxSend(context.Background(), daemon.MuxSendRequest{
		Target:            termRef,
		Args:              []string{"dangerous-cmd"},
		Enter:             true,
		WaitExternalState: "not-a-valid-state",
	}); err == nil {
		t.Fatal("expected invalid WaitExternalState to fail")
	}
	select {
	case wrote := <-backend.wrote:
		t.Fatalf("muxSend must not write bytes before validating WaitExternalState, wrote %q", string(wrote))
	default:
	}

	if _, err := mgr.muxSend(context.Background(), daemon.MuxSendRequest{
		Target:    termRef,
		Args:      []string{"dangerous-cmd"},
		Enter:     true,
		WaitMatch: "[",
	}); err == nil {
		t.Fatal("expected invalid WaitMatch regex to fail")
	}
	select {
	case wrote := <-backend.wrote:
		t.Fatalf("muxSend must not write bytes before validating WaitMatch, wrote %q", string(wrote))
	default:
	}
	termPane.ActiveTerminal().Session = nil
}

func TestExternalAgentReadyIgnoresStaleCompletedWhenForegroundIsMakeOrIdleShell(t *testing.T) {
	mgr := NewWorkspaceManager(ManagerOptions{Root: t.TempDir(), Config: config.Default(), SkipTermPTY: true})
	defer mgr.Close()

	termPane := mgr.FocusKind(PaneTerminal)
	termRef := mgr.PaneRefByID(termPane.ID)
	sess, err := terminal.StartBackendWithOptions(newStubTermBackend(), terminal.StartOptions{Width: 80, Height: 24})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	termPane.ActiveTerminal().Session = sess

	// 1. Codex finishes turn (completed), then user exits Codex and runs `make`.
	_, _ = mgr.muxHook(context.Background(), daemon.MuxHookRequest{Target: termRef, Agent: "codex", Event: "Stop"})
	termPane.SetDetectedAgent(&DetectedTerminalAgent{
		Agent:         "",
		Foreground:    "make",
		CommandActive: true,
		UpdatedAt:     time.Now(),
	})
	wres, err := mgr.muxWait(context.Background(), daemon.MuxWaitRequest{
		Target:             termRef,
		ExternalAgentReady: true,
		IntervalMs:         25,
		TimeoutMs:          200,
	})
	if err == nil || wres.Matched {
		t.Fatalf("expected --external-agent-ready NOT to match stale completed codex while foreground is make, got %+v err=%v", wres, err)
	}

	// 2. If user exits Codex to an idle shell prompt (OSC 133 Prompt), --external-agent-ready also must NOT match.
	termPane.SetDetectedAgent(nil)
	sess.Feed([]byte("\x1b]133;A\x07$ "))
	wres2, err := mgr.muxWait(context.Background(), daemon.MuxWaitRequest{
		Target:             termRef,
		ExternalAgentReady: true,
		IntervalMs:         25,
		TimeoutMs:          200,
	})
	if err == nil || wres2.Matched {
		t.Fatalf("expected --external-agent-ready NOT to match stale completed codex on idle shell, got %+v err=%v", wres2, err)
	}

	// 3. Once Codex is confirmed running in the foreground (OSC 133 C + DetectedAgent=codex), --external-agent-ready matches immediately.
	sess.Feed([]byte("\x1b]133;C\x07"))
	termPane.SetDetectedAgent(&DetectedTerminalAgent{
		Agent:         "codex",
		AgentName:     "Codex",
		Foreground:    "codex",
		CommandActive: true,
		Running:       false,
		UpdatedAt:     time.Now(),
	})
	readyRes, err := mgr.muxWait(context.Background(), daemon.MuxWaitRequest{
		Target:             termRef,
		ExternalAgentReady: true,
		IntervalMs:         25,
		TimeoutMs:          500,
	})
	if err != nil || !readyRes.Matched || readyRes.ExternalAgent != "codex" {
		t.Fatalf("expected --external-agent-ready to match confirmed foreground codex, got %+v err=%v", readyRes, err)
	}
	termPane.ActiveTerminal().Session = nil
}

func TestMuxHookedAgentLaunch(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())
	t.Setenv("PATH", root)
	exe := filepath.Join(root, "pi")
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	if err := os.WriteFile(exe, []byte("stub"), 0755); err != nil {
		t.Fatal(err)
	}
	mgr := NewWorkspaceManager(ManagerOptions{Root: root, Config: config.Default(), SkipTermPTY: true})
	defer mgr.Close()
	if _, err := mgr.muxNewTab(daemon.MuxNewTabRequest{Agent: "pi"}); err == nil {
		t.Fatal("accepted unhooked CLI")
	}
	path, err := config.ExternalHookSettingsPath("pi", true, root, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := config.InstallExternalHook("pi", path, "dodo", false); err != nil {
		t.Fatal(err)
	}
	tab, err := mgr.muxNewTab(daemon.MuxNewTabRequest{Agent: "pi"})
	if err != nil || tab.Tab.Index != 2 || tab.Pane.Kind != "terminal" || tab.Pane.Title != "pi" {
		t.Fatalf("new tab %+v %v", tab, err)
	}
	split, err := mgr.muxSplit(daemon.MuxSplitRequest{Target: tab.Pane.Ref, Agent: "pi", Title: "pi-2", Axis: "vertical"})
	if err != nil || split.Pane.TabID != tab.Tab.ID || split.Pane.Title != "pi-2" {
		t.Fatalf("split %+v %v", split, err)
	}
	for _, req := range []daemon.MuxSplitRequest{{Agent: "pi", Cmd: "cat"}, {Agent: "pi", Kind: "files"}, {Agent: "pi; echo bad"}} {
		if _, err := mgr.muxSplit(req); err == nil {
			t.Fatalf("accepted %+v", req)
		}
	}
}
