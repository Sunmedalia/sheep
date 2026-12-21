package core

import (
	"context"
	"sync"
	"testing"
	"time"

	"dodo/internal/config"
	"dodo/internal/terminal"
	"dodo/internal/workspace"
)

type captureArgsTermBackend struct {
	*workspace.LocalBackend
	mu       sync.Mutex
	lastOpts terminal.StartOptions
	backends []*pipeTermBackend
}

func (c *captureArgsTermBackend) StartTerminalWithOptions(_ context.Context, opts terminal.StartOptions) (*terminal.Session, error) {
	tb := newPipeTermBackend([]byte("done\r\n"))
	c.mu.Lock()
	c.lastOpts = opts
	c.backends = append(c.backends, tb)
	c.mu.Unlock()
	return terminal.StartBackendWithOptions(tb, opts)
}

func TestFloatingPopupDirectCmdAndCloseOnExit(t *testing.T) {
	dir := t.TempDir()
	cb := &captureArgsTermBackend{LocalBackend: workspace.NewLocalBackend()}
	cfg := config.Default()
	cfg.Shell = "/bin/zsh"

	mgr := NewWorkspaceManager(ManagerOptions{
		Root:    dir,
		Config:  cfg,
		Backend: cb,
	})
	defer mgr.Close()

	closeTrue := true
	fp, err := mgr.OpenOrTogglePopup(PopupOptions{
		Cmd:         "lazygit",
		CloseOnExit: &closeTrue,
	})
	if err != nil || fp == nil {
		t.Fatalf("OpenOrTogglePopup failed: %v", err)
	}

	cb.mu.Lock()
	gotOpts := cb.lastOpts
	tb := cb.backends[len(cb.backends)-1]
	cb.mu.Unlock()

	if len(gotOpts.Args) != 2 || gotOpts.Args[0] != "-lc" || gotOpts.Args[1] != "lazygit" {
		t.Fatalf("expected direct shell command args [-lc lazygit], got %v", gotOpts.Args)
	}
	if !gotOpts.DisableShellIntegration {
		t.Fatal("expected DisableShellIntegration=true for direct popup command")
	}

	// Simulate command exiting with code 0 -> OnExited must auto-close ws.Floating.
	_ = tb.Close()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if mgr.ActiveFloatingPane() == nil {
			ws := mgr.ActiveWorkspace()
			mgr.mu.RLock()
			floating := ws.Floating
			mgr.mu.RUnlock()
			if floating == nil {
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("expected floating popup with CloseOnExit=true to auto-close when direct command exited with code 0")
}

func TestTerminalExitCascadesTabWorkspacePopupAndLastPane(t *testing.T) {
	waitFor := func(cond func() bool, msg string) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if cond() {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal(msg)
	}

	dir := t.TempDir()
	cb := &captureArgsTermBackend{LocalBackend: workspace.NewLocalBackend()}
	cfg := config.Default()
	cfg.Shell = "/bin/zsh"

	mgr := NewWorkspaceManager(ManagerOptions{
		Root:    dir,
		Config:  cfg,
		Backend: cb,
	})
	defer mgr.Close()

	lastBackend := func() *pipeTermBackend {
		cb.mu.Lock()
		defer cb.mu.Unlock()
		return cb.backends[len(cb.backends)-1]
	}

	// 1. Interactive floating popup (no Cmd) defaults to CloseOnExit=true -> closes on exit 0.
	fp, err := mgr.OpenOrTogglePopup(PopupOptions{Toggle: true})
	if err != nil || fp == nil || !fp.CloseOnExit {
		t.Fatalf("expected interactive popup with CloseOnExit=true, got fp=%+v err=%v", fp, err)
	}
	_ = lastBackend().Close()
	waitFor(func() bool {
		ws := mgr.ActiveWorkspace()
		mgr.mu.RLock()
		defer mgr.mu.RUnlock()
		return ws.Floating == nil
	}, "expected interactive floating popup to auto-close on exit(0)")

	// 2. Single-pane Terminal workspace tab closes cleanly when shell exits with code 0.
	ws := mgr.ActiveWorkspace()
	initialTabID := ws.WorkspaceTab.ID
	termPane := mgr.NewWorkspaceTabWithKind(PaneTerminal)
	if termPane == nil || termPane.tab == nil || ws.WorkspaceTab.ID != termPane.tab.ID {
		t.Fatalf("expected new single-pane terminal tab active")
	}
	_ = lastBackend().Close()
	waitFor(func() bool {
		_, tabs := mgr.WorkspaceTabs()
		return len(tabs) == 1 && tabs[0].ID == initialTabID
	}, "expected single-pane terminal tab to auto-close on exit(0)")

	// 3. Single-pane Terminal workspace closes cleanly when another workspace exists.
	ws2, _ := mgr.CreateSharedWorkspace("term-only", PaneTerminal)
	if ws2 == nil {
		t.Fatal("CreateSharedWorkspace failed")
	}
	_ = lastBackend().Close()
	waitFor(func() bool {
		return len(mgr.Workspaces()) == 1 && mgr.ActiveWorkspace().ID == ws.ID
	}, "expected single-pane terminal workspace to auto-close on exit(0)")

	// 4. Single visible terminal pane with a hidden pane promotes the hidden pane instead of closing the tab.
	termPane2 := mgr.NewWorkspaceTabWithKind(PaneTerminal)
	if termPane2 == nil || termPane2.tab == nil {
		t.Fatal("expected second terminal tab")
	}
	termTab2 := termPane2.tab
	termExitBackend := lastBackend()
	hiddenAgent, err := mgr.SplitActive(SplitHorizontal, PaneAgent)
	if err != nil || hiddenAgent == nil {
		t.Fatalf("SplitActive agent failed: %v", err)
	}
	if err := mgr.HidePane(hiddenAgent.ID); err != nil {
		t.Fatalf("HidePane failed: %v", err)
	}
	_ = termExitBackend.Close()
	waitFor(func() bool {
		mgr.mu.RLock()
		defer mgr.mu.RUnlock()
		return termTab2.ActivePaneID == hiddenAgent.ID && len(termTab2.Hidden) == 0 && len(termTab2.Layout.LeafIDs()) == 1
	}, "expected exiting sole visible terminal pane to promote hidden pane")
	if err := mgr.CloseWorkspaceTab(ws.ID, termTab2.ID); err != nil {
		t.Fatalf("CloseWorkspaceTab cleanup failed: %v", err)
	}

	// 4b. Background sole tiled terminal exiting while a floating popup is open
	// must NOT close the workspace or kill the active floating popup.
	wsPopup, wsPopupPane := mgr.CreateSharedWorkspace("popup-guard", PaneTerminal)
	if wsPopup == nil || wsPopupPane == nil {
		t.Fatal("CreateSharedWorkspace popup-guard failed")
	}
	bgTermBackend := lastBackend()
	if _, err := mgr.OpenOrTogglePopup(PopupOptions{WorkspaceID: wsPopup.ID, Title: "keep-alive"}); err != nil {
		t.Fatalf("OpenOrTogglePopup failed: %v", err)
	}
	_ = bgTermBackend.Close()
	waitFor(func() bool {
		exited, _, _ := wsPopupPane.ActiveTerminal().ExitStatus()
		return exited
	}, "expected background tiled terminal to mark exited")
	if len(mgr.Workspaces()) != 2 {
		t.Fatalf("expected workspace with open floating popup to stay alive, got %d workspaces", len(mgr.Workspaces()))
	}
	mgr.mu.RLock()
	hasPopup := wsPopup.Floating != nil
	mgr.mu.RUnlock()
	if !hasPopup {
		t.Fatal("expected open floating popup to survive background terminal exit")
	}
	mgr.ClosePopup(wsPopup.ID)
	if err := mgr.CloseActiveTerminalTab(wsPopupPane.ID); err != nil {
		t.Fatalf("expected closing exited sole terminal after popup closes to close workspace, got: %v", err)
	}
	if len(mgr.Workspaces()) != 1 {
		t.Fatalf("expected popup-guard workspace to close after popup dismissed, got %d workspaces", len(mgr.Workspaces()))
	}

	// 4c. Explicitly closing a single-pane terminal workspace via CloseWorkspace
	// must NOT fire SetLastPaneExitedHandler when its detached terminal exits with code 0.
	spuriousQuit := make(chan struct{}, 1)
	mgr.SetLastPaneExitedHandler(func() {
		select {
		case spuriousQuit <- struct{}{}:
		default:
		}
	})
	wsDetached, wsDetachedPane := mgr.CreateSharedWorkspace("close-ws", PaneTerminal)
	if wsDetached == nil || wsDetachedPane == nil {
		t.Fatal("CreateSharedWorkspace close-ws failed")
	}
	detachedTab := wsDetachedPane.ActiveTerminal()
	if err := mgr.CloseWorkspace(wsDetached.ID); err != nil {
		t.Fatalf("CloseWorkspace failed: %v", err)
	}
	waitFor(func() bool {
		exited, _, _ := detachedTab.ExitStatus()
		return exited
	}, "expected detached workspace terminal to finish exiting")
	select {
	case <-spuriousQuit:
		t.Fatal("closing a detached workspace must not invoke SetLastPaneExitedHandler while another workspace remains")
	case <-time.After(100 * time.Millisecond):
	}
	mgr.SetLastPaneExitedHandler(nil)

	// 4d. Restarting a terminal tab while its previous session exits with code 0
	// must NOT close the freshly restarted terminal pane/tab.
	termRestartPane := mgr.NewWorkspaceTabWithKind(PaneTerminal)
	if termRestartPane == nil || termRestartPane.tab == nil {
		t.Fatal("expected terminal tab for restart test")
	}
	termRestartTab := termRestartPane.tab
	oldTermTab := termRestartPane.ActiveTerminal()
	mgr.RestartActiveTerminalTab(termRestartPane.ID)
	newTermTab := termRestartPane.ActiveTerminal()
	if newTermTab == nil || newTermTab == oldTermTab {
		t.Fatal("expected RestartActiveTerminalTab to replace active terminal tab")
	}
	waitFor(func() bool {
		exited, _, _ := oldTermTab.ExitStatus()
		return exited
	}, "expected replaced terminal tab session to exit")
	time.Sleep(80 * time.Millisecond)
	mgr.mu.RLock()
	stillPresent := ws.Panes[termRestartPane.ID] == termRestartPane && termRestartPane.ActiveTerminal() == newTermTab
	mgr.mu.RUnlock()
	if !stillPresent {
		t.Fatal("stale OnExited from replaced terminal tab closed the restarted terminal pane")
	}
	if err := mgr.CloseWorkspaceTab(ws.ID, termRestartTab.ID); err != nil {
		t.Fatalf("CloseWorkspaceTab restart cleanup failed: %v", err)
	}

	// 5. Sole remaining terminal pane in sole workspace invokes SetLastPaneExitedHandler on exit 0.
	cb2 := &captureArgsTermBackend{LocalBackend: workspace.NewLocalBackend()}
	mgr2 := NewWorkspaceManager(ManagerOptions{
		Root:    dir,
		Config:  cfg,
		Backend: cb2,
	})
	defer mgr2.Close()

	// Replace the initial Agent pane with a Terminal-only single pane via split + close agent.
	onlyTerm, err := mgr2.SplitActive(SplitHorizontal, PaneTerminal)
	if err != nil || onlyTerm == nil {
		t.Fatalf("SplitActive terminal failed: %v", err)
	}
	cb2.mu.Lock()
	onlyBackend := cb2.backends[len(cb2.backends)-1]
	cb2.mu.Unlock()
	if err := mgr2.ClosePane(mgr2.ActiveWorkspace().FindPaneByKind(PaneAgent).ID); err != nil {
		t.Fatalf("ClosePane agent failed: %v", err)
	}
	exitedCh := make(chan struct{}, 1)
	mgr2.SetLastPaneExitedHandler(func() {
		select {
		case exitedCh <- struct{}{}:
		default:
		}
	})
	_ = onlyBackend.Close()
	select {
	case <-exitedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("expected last-pane exit handler to fire when sole terminal exits with code 0")
	}
}
