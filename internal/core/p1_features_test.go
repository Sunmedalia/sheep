package core

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"dodo/internal/config"
	"dodo/internal/daemon"
	"dodo/internal/terminal"
)

func TestScreenBlockedIntegratesWithStatsJumpCaptureAndPrecedence(t *testing.T) {
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        t.TempDir(),
		Config:      config.Default(),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	termPane, err := mgr.SplitActive(SplitHorizontal, PaneTerminal)
	if err != nil {
		t.Fatalf("SplitActive: %v", err)
	}
	ws := mgr.ActiveWorkspace()
	// Focus agent pane so JumpToPendingPermission has to switch focus to termPane.
	mgr.FocusPaneByID(ws.ActivePaneID)

	// Simulate screen-classified approval box (no hooks configured!).
	termPane.SetDetectedAgent(&DetectedTerminalAgent{
		Agent:         "claude",
		AgentName:     "Claude Code",
		Foreground:    "claude",
		Running:       false,
		CommandActive: true,
		ScreenState: &terminal.ScreenAgentState{
			State:      "blocked",
			Kind:       "permission",
			Source:     "screen",
			Confidence: 0.94,
			PromptLine: "Do you want to proceed?",
			Agent:      "claude",
		},
		UpdatedAt: time.Now(),
	})

	// Hookless screen-classified state must NOT inflate TUI GlobalStats.PendingPermissions,
	// while still working for muxCapture and state:blocked CLI queries.
	stats := mgr.GlobalStats()
	if stats.PendingPermissions != 0 {
		t.Fatalf("expected GlobalStats.PendingPermissions=0 without explicit hook, got %+v", stats)
	}

	// Capture must expose Blocked + BlockSource="screen".
	capRes, err := mgr.muxCapture(daemon.MuxCaptureRequest{Target: termPane.ScopeRef(ws.ID)})
	if err != nil {
		t.Fatalf("muxCapture: %v", err)
	}
	if !capRes.Blocked || capRes.BlockSource != "screen" || capRes.BlockSummary != "Do you want to proceed?" {
		t.Fatalf("unexpected screen-blocked capture: %+v", capRes)
	}

	// state:blocked predicate resolves the screen-blocked pane.
	mgr.mu.RLock()
	_, resolved, rerr := mgr.resolveTargetLocked("state:blocked")
	mgr.mu.RUnlock()
	if rerr != nil || resolved == nil || resolved.ID != termPane.ID {
		t.Fatalf("state:blocked resolved (%v, %v), want pane %d", resolved, rerr, termPane.ID)
	}

	// Hook permission activates GlobalStats.PendingPermissions, Alt+P jump, and takes strict precedence over screen classifier.
	termPane.SetExternalAgent(&ExternalAgentStatus{
		Agent:     "claude",
		State:     "permission",
		Tool:      "Bash",
		Message:   "Run rm -rf dist",
		UpdatedAt: time.Now(),
	})
	stats = mgr.GlobalStats()
	if stats.PendingPermissions != 1 {
		t.Fatalf("expected GlobalStats.PendingPermissions=1 for hook permission, got %+v", stats)
	}
	_, jp, perm := mgr.JumpToPendingPermission()
	if jp == nil || jp.ID != termPane.ID || perm == nil {
		t.Fatalf("JumpToPendingPermission = (%v, %v), want pane %d", jp, perm, termPane.ID)
	}
	capHook, err := mgr.muxCapture(daemon.MuxCaptureRequest{Target: termPane.ScopeRef(ws.ID)})
	if err != nil {
		t.Fatalf("muxCapture (hook): %v", err)
	}
	if !capHook.Blocked || capHook.BlockSource != "hook" || capHook.BlockSummary != "Run rm -rf dist" {
		t.Fatalf("expected hook to take precedence over screen, got %+v", capHook)
	}
}

func TestMuxWaitBlockedAndStalledSemantics(t *testing.T) {
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        t.TempDir(),
		Config:      config.Default(),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	termPane, err := mgr.SplitActive(SplitHorizontal, PaneTerminal)
	if err != nil {
		t.Fatalf("SplitActive: %v", err)
	}
	ws := mgr.ActiveWorkspace()
	ref := termPane.ScopeRef(ws.ID)

	// 1. Blocked state via screen classifier returns immediately with State="blocked".
	termPane.SetDetectedAgent(&DetectedTerminalAgent{
		Agent:         "codex",
		AgentName:     "Codex",
		CommandActive: true,
		ScreenState: &terminal.ScreenAgentState{
			State:      "blocked",
			Kind:       "permission",
			Source:     "screen",
			Confidence: 0.92,
			PromptLine: "Approve command?",
		},
		UpdatedAt: time.Now(),
	})
	wBlocked, err := mgr.muxWait(context.Background(), daemon.MuxWaitRequest{
		Target:    ref,
		Blocked:   true,
		StallMs:   150,
		TimeoutMs: 2000,
	})
	if err != nil {
		t.Fatalf("muxWait(blocked): %v", err)
	}
	if wBlocked.State != "blocked" || wBlocked.Reason != "blocked" || wBlocked.BlockInfo == nil || wBlocked.BlockInfo.Source != "screen" {
		t.Fatalf("unexpected blocked wait response: %+v", wBlocked)
	}

	// 2. Stalled state: clear block, mark external agent as running with no output progress.
	termPane.SetDetectedAgent(nil)
	termPane.SetExternalAgent(&ExternalAgentStatus{
		Agent:     "codex",
		State:     "running",
		UpdatedAt: time.Now(),
	})
	wStalled, err := mgr.muxWait(context.Background(), daemon.MuxWaitRequest{
		Target:     ref,
		Idle:       true,
		Blocked:    true,
		StallMs:    120,
		IntervalMs: 30,
		TimeoutMs:  2000,
	})
	if err != nil {
		t.Fatalf("muxWait(stalled): %v", err)
	}
	if wStalled.State != "stalled" || wStalled.Reason != "stalled" || wStalled.StallInfo == nil || wStalled.StallInfo.SilentMs < 100 {
		t.Fatalf("unexpected stalled wait response: %+v", wStalled)
	}

	// 3. Error state via external hook returns State="error".
	termPane.SetExternalAgent(&ExternalAgentStatus{
		Agent:     "codex",
		State:     "error",
		Message:   "rate limited",
		UpdatedAt: time.Now(),
	})
	wErr, err := mgr.muxWait(context.Background(), daemon.MuxWaitRequest{
		Target:    ref,
		Error:     true,
		TimeoutMs: 1000,
	})
	if err != nil {
		t.Fatalf("muxWait(error): %v", err)
	}
	if wErr.State != "error" || wErr.Reason != "error" {
		t.Fatalf("unexpected error wait response: %+v", wErr)
	}
}

func TestMuxPromptValidation(t *testing.T) {
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        t.TempDir(),
		Config:      config.Default(),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	if _, err := mgr.muxPrompt(context.Background(), daemon.MuxPromptRequest{Prompt: "   "}); err == nil {
		t.Fatal("expected error for empty prompt")
	}
	filesPane, err := mgr.SplitActive(SplitHorizontal, PaneFiles)
	if err != nil {
		t.Fatalf("SplitActive(files): %v", err)
	}
	if _, err := mgr.muxPrompt(context.Background(), daemon.MuxPromptRequest{
		Target: filesPane.ScopeRef(mgr.ActiveWorkspace().ID),
		Prompt: "hello",
	}); err == nil {
		t.Fatal("expected error prompting a Files pane")
	}
}

func TestWorkspacePSOverviewAggregation(t *testing.T) {
	repo := initTestGitRepo(t)
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        repo,
		Config:      config.Default(),
		DaemonID:    "d-ps",
		SkipTermPTY: true,
	})
	defer mgr.Close()

	wtWS, wtPane, err := mgr.CreateWorktreeWorkspaceWithOptions(context.Background(), WorktreeCreateOptions{
		Name:        "feat-ps",
		InitialKind: PaneTerminal,
		Activate:    true,
		NoSetup:     true,
	})
	if err != nil {
		t.Fatalf("CreateWorktreeWorkspaceWithOptions: %v", err)
	}
	// Make worktree dirty and mark its terminal pane as screen-blocked.
	if err := os.WriteFile(filepath.Join(wtWS.Root, "dirty.txt"), []byte("change\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	wtPane.SetDetectedAgent(&DetectedTerminalAgent{
		Agent:         "claude",
		AgentName:     "Claude Code",
		CommandActive: true,
		ScreenState: &terminal.ScreenAgentState{
			State:      "blocked",
			Kind:       "permission",
			Source:     "screen",
			Confidence: 0.95,
			PromptLine: "Allow Bash?",
		},
		UpdatedAt: time.Now(),
	})

	noPorts := false
	ps, err := mgr.WorkspacePSOverview(context.Background(), daemon.MuxPSRequest{
		IncludePorts: &noPorts,
		NoCache:      true,
	})
	if err != nil {
		t.Fatalf("WorkspacePSOverview: %v", err)
	}
	if ps.DaemonID != "d-ps" || len(ps.Workspaces) != 2 {
		t.Fatalf("unexpected PS overview: %+v", ps)
	}
	var gotWT *daemon.MuxWorkspacePSInfo
	for i := range ps.Workspaces {
		if ps.Workspaces[i].ID == wtWS.ID {
			gotWT = &ps.Workspaces[i]
			break
		}
	}
	if gotWT == nil {
		t.Fatal("expected worktree workspace in PS output")
	}
	if !gotWT.Worktree || !gotWT.Dirty || gotWT.DirtyFiles < 1 {
		t.Fatalf("expected dirty worktree status, got %+v", gotWT)
	}
	if gotWT.AgentState != "blocked" || gotWT.BlockSource != "screen" || gotWT.BlockSummary != "Allow Bash?" || gotWT.BlockedPaneRef == "" {
		t.Fatalf("expected blocked worktree agent summary, got %+v", gotWT)
	}

	// Second call within 2s hits cache cleanly.
	psCached, err := mgr.WorkspacePSOverview(context.Background(), daemon.MuxPSRequest{
		IncludePorts: &noPorts,
	})
	if err != nil || len(psCached.Workspaces) != 2 {
		t.Fatalf("cached WorkspacePSOverview failed: %+v err=%v", psCached, err)
	}
}

func TestMuxWaitCompletesForHooklessDetectedAgentTransition(t *testing.T) {
	root := t.TempDir()
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        root,
		Config:      config.Default(),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	termPane, err := mgr.SplitActive(SplitHorizontal, PaneTerminal)
	if err != nil {
		t.Fatalf("SplitActive: %v", err)
	}
	paneRef := termPane.ScopeRef(mgr.ActiveWorkspace().ID)

	// Start as a hookless external CLI agent actively running (no ExternalAgentStatus).
	termPane.SetDetectedAgent(&DetectedTerminalAgent{
		Agent:         "claude",
		AgentName:     "Claude Code",
		CommandActive: true,
		Running:       true,
		UpdatedAt:     time.Now(),
	})

	go func() {
		time.Sleep(120 * time.Millisecond)
		termPane.SetDetectedAgent(&DetectedTerminalAgent{
			Agent:         "claude",
			AgentName:     "Claude Code",
			CommandActive: true,
			Running:       false,
			UpdatedAt:     time.Now(),
		})
	}()

	res, err := mgr.muxWait(context.Background(), daemon.MuxWaitRequest{
		Target:     paneRef,
		Idle:       true,
		Blocked:    true,
		AfterSend:  true,
		IntervalMs: 30,
		TimeoutMs:  2000,
	})
	if err != nil {
		t.Fatalf("muxWait failed: %v", err)
	}
	if !res.Matched || res.State != "completed" {
		t.Fatalf("expected hookless detected agent running->idle to complete, got %+v", res)
	}
}
