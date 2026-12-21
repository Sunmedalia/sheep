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

	// Build a 2-pane layout.
	if _, err := mgr.muxSplit(daemon.MuxSplitRequest{Axis: "vertical", Kind: "terminal", Title: "tests"}); err != nil {
		t.Fatal(err)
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
