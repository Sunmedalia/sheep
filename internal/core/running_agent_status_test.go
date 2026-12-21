package core

import (
	"context"
	"io"
	"testing"
	"time"

	"dodo/internal/config"
	"dodo/internal/daemon"
	"dodo/internal/inbox"
	"dodo/internal/terminal"
)

func TestSessionStartHookIsIdleNotRunning(t *testing.T) {
	for _, ev := range []string{"SessionStart", "session_start"} {
		cls := ClassifyExternalHookEvent(ev, "", "", nil)
		if cls.State != "idle" {
			t.Fatalf("ClassifyExternalHookEvent(%q) state = %q, want idle", ev, cls.State)
		}
	}
}

func TestIdleTerminalPaneIsNotBusyAndDetectedAgentPopulatesSidebarStatus(t *testing.T) {
	dir := t.TempDir()
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        dir,
		Config:      config.Default(),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	termPane := mgr.NewWorkspaceTabWithKind(PaneTerminal)
	if termPane == nil {
		t.Fatal("expected terminal tab pane")
	}
	wsID, tabID := mgr.ActiveWorkspaceTabID()

	// Fresh idle terminal tab must NOT be reported as busy or running.
	if mgr.PaneBusy(termPane.ID) {
		t.Fatal("expected idle terminal pane not to be busy")
	}
	if mgr.TabActivity(wsID, tabID) {
		t.Fatal("expected idle terminal tab not to have activity")
	}
	statuses := mgr.WorkspaceStatuses()
	if statuses[0].RunningCount != 0 {
		t.Fatalf("expected RunningCount=0 on fresh idle terminal tab, got %d", statuses[0].RunningCount)
	}

	// Detected agent without hook: populates auto title / agent name,
	// but running/busy state is strictly hook-driven (never spins or marks busy without a hook).
	termPane.SetDetectedAgent(&DetectedTerminalAgent{
		Agent:         "omp",
		AgentName:     "OMP",
		Foreground:    "omp",
		Running:       true,
		CommandActive: true,
		UpdatedAt:     time.Now(),
	})
	statuses = mgr.WorkspaceStatuses()
	var foundTab *WorkspaceTabStatus
	for i := range statuses[0].Tabs {
		if statuses[0].Tabs[i].ID == tabID {
			foundTab = &statuses[0].Tabs[i]
			break
		}
	}
	if foundTab == nil {
		t.Fatal("expected terminal tab in WorkspaceStatuses")
	}
	if foundTab.Title != "OMP" {
		t.Fatalf("expected auto tab title OMP for detected agent, got %q", foundTab.Title)
	}
	if foundTab.RunningCount != 0 {
		t.Fatalf("expected unhooked detected agent RunningCount=0, got %d", foundTab.RunningCount)
	}
	if mgr.PaneBusy(termPane.ID) || mgr.GlobalStats().RunningAgents != 0 {
		t.Fatalf("expected unhooked detected agent not busy and RunningAgents=0, got busy=%v stats=%+v", mgr.PaneBusy(termPane.ID), mgr.GlobalStats())
	}
	if len(foundTab.Panes) != 1 || foundTab.Panes[0].AgentName != "OMP" || foundTab.Panes[0].State != "" || foundTab.Panes[0].Running {
		t.Fatalf("unexpected PaneStatus for unhooked OMP: %+v", foundTab.Panes)
	}

	// Plain terminal command (no agent, no hook) must never report running or busy.
	termPane.SetDetectedAgent(&DetectedTerminalAgent{
		Foreground:    "npm",
		Running:       true,
		CommandActive: true,
		UpdatedAt:     time.Now(),
	})
	if mgr.PaneBusy(termPane.ID) || mgr.WorkspaceStatuses()[0].RunningCount != 0 || mgr.GlobalStats().RunningAgents != 0 {
		t.Fatalf("expected plain terminal command ignored for pane running status")
	}

	// Now mark agent actively running via hook -> RunningCount=1, RunningAgents=1, PaneBusy=true.
	termPane.SetExternalAgent(&ExternalAgentStatus{
		Agent:     "claude",
		State:     "running",
		Tool:      "Bash",
		UpdatedAt: time.Now(),
	})
	if !mgr.PaneBusy(termPane.ID) || !mgr.TabActivity(wsID, tabID) {
		t.Fatal("expected running external agent to mark pane and tab busy")
	}
	statuses = mgr.WorkspaceStatuses()
	if statuses[0].RunningCount != 1 {
		t.Fatalf("expected RunningCount=1 for running agent, got %d", statuses[0].RunningCount)
	}
}

func TestAGYHooksDoNotContaminateIdleSiblingPane(t *testing.T) {
	dir := t.TempDir()
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        dir,
		Config:      config.Default(),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	paneA := mgr.NewWorkspaceTabWithKind(PaneTerminal)
	if paneA == nil {
		t.Fatal("expected paneA")
	}
	paneB, err := mgr.SplitActive(SplitHorizontal, PaneTerminal)
	if err != nil || paneB == nil {
		t.Fatalf("expected paneB, err=%v", err)
	}

	// Attach pipe sessions so progress/autonomous cleanup is also exercised.
	sessA := terminal.NewPipeSession(io.Discard, 80, 24, nil)
	defer sessA.Close()
	sessB := terminal.NewPipeSession(io.Discard, 80, 24, nil)
	defer sessB.Close()
	if tabA := paneA.ActiveTerminal(); tabA != nil {
		tabA.Session = sessA
	}
	if tabB := paneB.ActiveTerminal(); tabB != nil {
		tabB.Session = sessB
	}

	// Both panes have idle AGY in foreground.
	idleAGY := func() *DetectedTerminalAgent {
		return &DetectedTerminalAgent{
			Agent:         "agy",
			AgentName:     "Antigravity",
			Foreground:    "agy",
			Running:       false,
			CommandActive: true,
			UpdatedAt:     time.Now(),
		}
	}
	paneA.SetDetectedAgent(idleAGY())
	paneB.SetDetectedAgent(idleAGY())

	// Case 1: Missing DODO_PANE_REF (Target == ""), Pane B starts conv-B.
	mgr.FocusPane(paneB.ID)
	sessB.NoteSubmit()
	if _, err := mgr.muxHook(context.Background(), daemon.MuxHookRequest{
		Agent:     "agy",
		Event:     "PreInvocation",
		SessionID: "conv-B",
		CWD:       dir,
	}); err != nil {
		t.Fatalf("PreInvocation conv-B: %v", err)
	}
	if extB := paneB.ExternalAgentStatus(); extB == nil || extB.State != "running" || extB.SessionID != "conv-B" {
		t.Fatalf("expected paneB running conv-B, got %+v", extB)
	}
	if extA := paneA.ExternalAgentStatus(); extA != nil {
		t.Fatalf("expected paneA untouched, got %+v", extA)
	}

	// User clicks/focuses idle Pane A while Pane B is still running.
	mgr.FocusPane(paneA.ID)
	sessB.Feed([]byte("\x1b]9;4;3\x07")) // indeterminate OSC 9;4 on Pane B
	if _, err := mgr.muxHook(context.Background(), daemon.MuxHookRequest{
		Agent:     "agy",
		Event:     "PreToolUse",
		Tool:      "read_file",
		SessionID: "conv-B",
		CWD:       dir,
	}); err != nil {
		t.Fatalf("PreToolUse conv-B: %v", err)
	}
	if extA := paneA.ExternalAgentStatus(); extA != nil {
		t.Fatalf("focusing paneA must NOT attract conv-B hooks onto paneA: %+v", extA)
	}
	if extB := paneB.ExternalAgentStatus(); extB == nil || extB.State != "running" || extB.Tool != "read_file" {
		t.Fatalf("expected paneB to receive conv-B PreToolUse, got %+v", extB)
	}

	// Stop for conv-B must settle Pane B and clear stale OSC 9;4 progress.
	if _, err := mgr.muxHook(context.Background(), daemon.MuxHookRequest{
		Agent:     "agy",
		Event:     "Stop",
		SessionID: "conv-B",
		CWD:       dir,
	}); err != nil {
		t.Fatalf("Stop conv-B: %v", err)
	}
	if extB := paneB.ExternalAgentStatus(); extB == nil || extB.State != "completed" {
		t.Fatalf("expected paneB completed after Stop, got %+v", extB)
	}
	if prog := sessB.ProgressState().State; prog != terminal.ProgressHidden {
		t.Fatalf("expected Stop hook to clear OSC 9;4 progress, got %v", prog)
	}
	if extA := paneA.ExternalAgentStatus(); extA != nil {
		t.Fatalf("expected paneA still untouched after conv-B Stop, got %+v", extA)
	}

	// Case 2: Shared backend daemon inherited stale DODO_PANE_REF for paneA
	// (TargetFromEnv=true) while Pane A holds conv-A (idle) and Pane B runs conv-B2.
	paneARef := mgr.PaneRefByID(paneA.ID)
	paneA.SetExternalAgent(&ExternalAgentStatus{
		Agent:     "agy",
		State:     "idle",
		SessionID: "conv-A",
		UpdatedAt: time.Now(),
	})
	paneB.SetExternalAgent(nil)
	mgr.FocusPane(paneB.ID)
	sessB.NoteSubmit()
	if _, err := mgr.muxHook(context.Background(), daemon.MuxHookRequest{
		Target:        paneARef,
		TargetFromEnv: true,
		Agent:         "agy",
		Event:         "PreInvocation",
		SessionID:     "conv-B2",
		CWD:           dir,
	}); err != nil {
		t.Fatalf("shared-daemon PreInvocation conv-B2: %v", err)
	}
	if extA := paneA.ExternalAgentStatus(); extA == nil || extA.State != "idle" || extA.SessionID != "conv-A" {
		t.Fatalf("expected idle paneA (conv-A) not to be contaminated by conv-B2, got %+v", extA)
	}
	if extB := paneB.ExternalAgentStatus(); extB == nil || extB.State != "running" || extB.SessionID != "conv-B2" {
		t.Fatalf("expected paneB to receive conv-B2, got %+v", extB)
	}

	// Case 3: Pane A is actively running conv-A and focused while shared daemon
	// delivers conv-B3 with stale DODO_PANE_REF for paneA -> must route to Pane B
	// without clobbering conv-A on Pane A.
	paneA.SetExternalAgent(&ExternalAgentStatus{
		Agent:     "agy",
		State:     "running",
		SessionID: "conv-A",
		UpdatedAt: time.Now(),
	})
	paneB.SetExternalAgent(nil)
	sessB.NoteSubmit()
	mgr.FocusPane(paneA.ID)
	if _, err := mgr.muxHook(context.Background(), daemon.MuxHookRequest{
		Target:        paneARef,
		TargetFromEnv: true,
		Agent:         "agy",
		Event:         "PreInvocation",
		SessionID:     "conv-B3",
		CWD:           dir,
	}); err != nil {
		t.Fatalf("shared-daemon PreInvocation conv-B3: %v", err)
	}
	if extA := paneA.ExternalAgentStatus(); extA == nil || extA.State != "running" || extA.SessionID != "conv-A" {
		t.Fatalf("expected running paneA (conv-A) not clobbered by conv-B3, got %+v", extA)
	}
	if extB := paneB.ExternalAgentStatus(); extB == nil || extB.State != "running" || extB.SessionID != "conv-B3" {
		t.Fatalf("expected paneB to receive conv-B3, got %+v", extB)
	}
}

func TestStaleAgentHookAfterPaneReuse(t *testing.T) {
	now := time.Now()
	ext := &ExternalAgentStatus{Agent: "agy", State: "completed", UpdatedAt: now.Add(-time.Second)}
	for _, insp := range []terminal.Inspection{
		{Agent: "pi", Foreground: "pi"},
		{Agent: "pi", Foreground: "node"},
	} {
		if !staleAgentHook(ext, insp, now) {
			t.Fatalf("previous Antigravity completion would mask Pi (%+v)", insp)
		}
	}
	insp := terminal.Inspection{Agent: "pi", Foreground: "pi"}
	for _, hook := range []ExternalAgentStatus{
		{Agent: "pi-coding-agent", State: "completed"},
		{Agent: "agy", State: "permission"},
		{Agent: "agy", State: "idle", UpdatedAt: now.Add(time.Second)},
	} {
		if staleAgentHook(&hook, insp, now) {
			t.Errorf("incorrectly discarded %+v", hook)
		}
	}
}

func TestExternalToolHooksDoNotFalseReportInDodo(t *testing.T) {
	dir := t.TempDir()
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        dir,
		Config:      config.Default(),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	termPane := mgr.NewWorkspaceTabWithKind(PaneTerminal)
	if termPane == nil {
		t.Fatal("expected terminal pane")
	}
	sess := terminal.NewPipeSession(io.Discard, 80, 24, nil)
	defer sess.Close()
	if tab := termPane.ActiveTerminal(); tab != nil {
		tab.Session = sess
	}
	paneRef := mgr.PaneRefByID(termPane.ID)

	// 1. RequireAgentMatch=true (untargeted shared-daemon hook from an external tool):
	//    must NOT attach to an idle shell pane.
	sess.Feed([]byte("\x1b]133;A\x07$ "))
	if _, err := mgr.muxHook(context.Background(), daemon.MuxHookRequest{
		Agent:             "agy",
		Event:             "PreInvocation",
		SessionID:         "ext-conv-1",
		CWD:               dir,
		RequireAgentMatch: true,
	}); err == nil {
		t.Fatal("expected RequireAgentMatch hook to be rejected when pane is an idle shell")
	}
	if ext := termPane.ExternalAgentStatus(); ext != nil {
		t.Fatalf("expected idle shell pane untouched, got %+v", ext)
	}

	// 2. RequireAgentMatch=true must NOT attach to a pane running a different agent (claude).
	sess.Feed([]byte("\x1b]133;C\x07"))
	termPane.SetDetectedAgent(&DetectedTerminalAgent{
		Agent:         "claude",
		AgentName:     "Claude Code",
		Foreground:    "claude",
		Running:       false,
		CommandActive: true,
		UpdatedAt:     time.Now(),
	})
	if _, err := mgr.muxHook(context.Background(), daemon.MuxHookRequest{
		Agent:             "agy",
		Event:             "PreToolUse",
		Tool:              "run_command",
		SessionID:         "ext-conv-2",
		CWD:               dir,
		RequireAgentMatch: true,
	}); err == nil {
		t.Fatal("expected RequireAgentMatch agy hook to be rejected when pane runs claude")
	}
	if ext := termPane.ExternalAgentStatus(); ext != nil {
		t.Fatalf("expected claude pane not misidentified as agy, got %+v", ext)
	}

	// 3. Stale TargetFromEnv=true (shared agy daemon inherited DODO_PANE_REF from termPane):
	//    must NOT contaminate termPane when termPane is now running a different agent (claude).
	if _, err := mgr.muxHook(context.Background(), daemon.MuxHookRequest{
		Target:        paneRef,
		TargetFromEnv: true,
		Agent:         "agy",
		Event:         "PreInvocation",
		SessionID:     "ext-conv-3",
		CWD:           dir,
	}); err == nil {
		t.Fatal("expected stale TargetFromEnv agy hook rejected when pane runs claude")
	}
	if ext := termPane.ExternalAgentStatus(); ext != nil {
		t.Fatalf("expected claude pane untouched by stale env agy hook, got %+v", ext)
	}

	// 4. Stale TargetFromEnv=true must NOT contaminate termPane when termPane is an idle shell.
	termPane.SetDetectedAgent(nil)
	sess.Feed([]byte("\x1b]133;D;0\x07\x1b]133;A\x07$ "))
	if _, err := mgr.muxHook(context.Background(), daemon.MuxHookRequest{
		Target:        paneRef,
		TargetFromEnv: true,
		Agent:         "agy",
		Event:         "PreToolUse",
		Tool:          "read_file",
		SessionID:     "ext-conv-4",
		CWD:           dir,
	}); err == nil {
		t.Fatal("expected stale TargetFromEnv agy hook rejected when pane is an idle shell")
	}
	if ext := termPane.ExternalAgentStatus(); ext != nil {
		t.Fatalf("expected idle shell pane untouched by stale env agy hook, got %+v", ext)
	}

	// 5. Stale TargetFromEnv=true must NOT clobber an active agy conversation with a foreign SessionID.
	sess.Feed([]byte("\x1b]133;C\x07"))
	termPane.SetDetectedAgent(&DetectedTerminalAgent{
		Agent:         "agy",
		AgentName:     "Antigravity",
		Foreground:    "agy",
		Running:       true,
		CommandActive: true,
		UpdatedAt:     time.Now(),
	})
	termPane.SetExternalAgent(&ExternalAgentStatus{
		Agent:     "agy",
		State:     "running",
		SessionID: "dodo-conv-1",
		UpdatedAt: time.Now(),
	})
	if _, err := mgr.muxHook(context.Background(), daemon.MuxHookRequest{
		Target:        paneRef,
		TargetFromEnv: true,
		Agent:         "agy",
		Event:         "PreInvocation",
		SessionID:     "external-ide-conv",
		CWD:           dir,
	}); err == nil {
		t.Fatal("expected foreign SessionID rejected while pane actively runs dodo-conv-1")
	}
	if ext := termPane.ExternalAgentStatus(); ext == nil || ext.SessionID != "dodo-conv-1" || ext.State != "running" {
		t.Fatalf("expected dodo-conv-1 preserved, got %+v", ext)
	}

	// 6. Idle Dodo agy pane with no recent terminal activity must NOT be hijacked by
	//    an untargeted external agy hook (e.g. Antigravity IDE in the same workspace).
	termPane.SetExternalAgent(nil)
	if _, err := mgr.muxHook(context.Background(), daemon.MuxHookRequest{
		Agent:             "agy",
		Event:             "PreInvocation",
		SessionID:         "external-ide-conv-2",
		CWD:               dir,
		RequireAgentMatch: true,
	}); err == nil {
		t.Fatal("expected RequireAgentMatch agy hook rejected when Dodo agy pane has no recent activity")
	}
	if ext := termPane.ExternalAgentStatus(); ext != nil {
		t.Fatalf("expected untouched Dodo agy pane not hijacked, got %+v", ext)
	}

	// 7. Once user submits in Dodo's agy pane, RequireAgentMatch=true binds the session
	//    and subsequent hooks for that SessionID route cleanly.
	sess.NoteSubmit()
	if _, err := mgr.muxHook(context.Background(), daemon.MuxHookRequest{
		Agent:             "agy",
		Event:             "PreInvocation",
		SessionID:         "dodo-conv-2",
		CWD:               dir,
		RequireAgentMatch: true,
	}); err != nil {
		t.Fatalf("expected RequireAgentMatch agy hook to match active Dodo agy pane: %v", err)
	}
	if ext := termPane.ExternalAgentStatus(); ext == nil || ext.Agent != "agy" || ext.State != "running" || ext.SessionID != "dodo-conv-2" {
		t.Fatalf("expected live agy pane updated, got %+v", ext)
	}
}

func TestUntargetedHookNeverMarksNativeAgentPaneActive(t *testing.T) {
	dir := t.TempDir()
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        dir,
		Config:      config.Default(),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	// Default workspace has ONLY a native PaneAgent (no PaneTerminal).
	ws := mgr.ActiveWorkspace()
	if ws == nil || ws.ActivePane() == nil || ws.ActivePane().Kind != PaneAgent {
		t.Fatalf("expected default active pane to be PaneAgent")
	}
	agentPane := ws.ActivePane()

	// Even an untargeted hook without RequireAgentMatch (e.g. older dodo binary on PATH)
	// must NEVER set ExternalAgentStatus on PaneAgent or inflate GlobalStats().RunningAgents.
	if _, err := mgr.muxHook(context.Background(), daemon.MuxHookRequest{
		Agent:     "agy",
		Event:     "PreInvocation",
		SessionID: "external-tool-conv",
		CWD:       dir,
	}); err != nil {
		t.Fatalf("unexpected error on CWD workspace hook: %v", err)
	}
	if ext := agentPane.ExternalAgentStatus(); ext != nil {
		t.Fatalf("expected native PaneAgent never to receive ExternalAgentStatus, got %+v", ext)
	}
	if g := mgr.GlobalStats(); g.RunningAgents != 0 {
		t.Fatalf("expected GlobalStats().RunningAgents == 0 (no false '1 active'), got %+v", g)
	}
}

func TestSharedDaemonHookSessionBinding(t *testing.T) {
	for _, mode := range []string{"inherited", "sibling", "cwd", "legacy"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			m := NewWorkspaceManager(ManagerOptions{Root: dir, Config: config.Default(), SkipTermPTY: true})
			defer m.Close()
			p := m.NewWorkspaceTabWithKind(PaneTerminal)
			s := terminal.NewPipeSession(io.Discard, 80, 24, nil)
			defer s.Close()
			p.ActiveTerminal().Session = s
			s.Feed([]byte("\x1b]133;C\x07"))
			p.SetDetectedAgent(&DetectedTerminalAgent{Agent: "agy", CommandActive: true, UpdatedAt: time.Now()})
			yes := true
			req := daemon.MuxHookRequest{Agent: "agy", Event: "PreInvocation", SessionID: "ide", CWD: dir, AcceptContext: &yes}
			switch mode {
			case "inherited":
				req.Target, req.TargetFromEnv = m.PaneRefByID(p.ID), true
			case "sibling":
				other, err := m.SplitActive(SplitHorizontal, PaneTerminal)
				if err != nil {
					t.Fatal(err)
				}
				other.SetDetectedAgent(&DetectedTerminalAgent{Agent: "claude", CommandActive: true})
				req.Target, req.TargetFromEnv = m.PaneRefByID(other.ID), true
			case "cwd":
				req.RequireAgentMatch = true
			}
			m.PostInbox(inbox.Message{WorkspaceID: m.ActiveWorkspace().ID, From: "claude", To: "agy", Title: "private task"})
			r, err := m.muxHook(context.Background(), req)
			if (err == nil && mode != "legacy") || p.ExternalAgentStatus() != nil || r.AdditionalContext != "" {
				t.Fatalf("idle pane accepted external hook: %+v, status=%+v", r, p.ExternalAgentStatus())
			}
			s.NoteSubmit()
			if mode == "inherited" {
				detected := p.DetectedAgentStatus()
				p.SetDetectedAgent(nil)
				if _, err = m.muxHook(context.Background(), req); err == nil {
					t.Fatal("unrelated terminal activity accepted as AGY")
				}
				p.SetDetectedAgent(detected)
			}
			p.SetExternalAgent(&ExternalAgentStatus{Agent: "agy", SessionID: "old", State: "completed", UpdatedAt: time.Now()})
			req.SessionID = "new"
			r, err = m.muxHook(context.Background(), req)
			if err != nil || r.PaneID != p.ID || r.AdditionalContext == "" {
				t.Fatalf("new session failed to receive pending context: %+v, %v", r, err)
			}
			if ext := p.ExternalAgentStatus(); ext == nil || ext.SessionID != "new" || ext.State != "running" {
				t.Fatalf("new session not bound: %+v", ext)
			}
			req.SessionID = "foreign"
			if _, err = m.muxHook(context.Background(), req); (err == nil && mode != "legacy") || p.ExternalAgentStatus().SessionID != "new" {
				t.Fatal("foreign session displaced running session")
			}
		})
	}
}

func TestCodexCompletionFallback(t *testing.T) {
	now := time.Now()
	running := &DetectedTerminalAgent{Agent: "codex", Running: true, CommandActive: true, UpdatedAt: now}
	quiet := DetectedTerminalAgent{Agent: "codex", CommandActive: true, UpdatedAt: now.Add(3 * time.Second)}
	for _, tt := range []struct {
		name      string
		prev      *DetectedTerminalAgent
		interrupt time.Time
		activity  time.Time
		blocked   bool
	}{
		{"just opened", nil, time.Time{}, time.Time{}, false},
		{"interrupted", running, now.Add(time.Second), now, false},
		{"interrupted before prev update", &DetectedTerminalAgent{Agent: "codex", Running: true, CommandActive: true, UpdatedAt: now.Add(2 * time.Second)}, now.Add(time.Second), now, false},
		{"approval", running, time.Time{}, now, true},
	} {
		next := quiet
		if tt.blocked {
			next.ScreenState = &terminal.ScreenAgentState{State: "blocked"}
		}
		next.trackCodexCompletion(tt.prev, tt.interrupt, tt.activity)
		if !next.CompletedAt.IsZero() {
			t.Errorf("%s inferred done", tt.name)
		}
	}
	done := quiet
	done.trackCodexCompletion(running, time.Time{}, now)
	again := quiet
	again.UpdatedAt = now.Add(time.Minute)
	again.trackCodexCompletion(&done, time.Time{}, now)
	if !again.CodexDone() || !again.CompletedAt.Equal(quiet.UpdatedAt) {
		t.Fatalf("completion not retained: %+v", again)
	}
	p := &Pane{Kind: PaneTerminal}
	p.SetDetectedAgent(&again)
	ps, n, _, _ := paneStatusLocked(p, true, false)
	if ps.State != "done" || n != 0 {
		t.Fatalf("status %+v", ps)
	}
	if state := computeUnifiedPaneState(daemon.MuxPaneInfo{Kind: "terminal", DetectedAgent: detectedAgentBadge("codex", "Codex", &again)}); state != "completed" {
		t.Fatal(state)
	}
	next := *running
	next.trackCodexCompletion(&again, time.Time{}, now)
	if !next.CompletedAt.IsZero() {
		t.Fatal("stale completion")
	}
}
