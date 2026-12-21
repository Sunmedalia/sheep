package core

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"dodo/internal/config"
	"dodo/internal/daemon"
)

func TestWorkbenchSnapshotRoundTripHiddenPanesCWDsAndWorktree(t *testing.T) {
	root := t.TempDir()
	subDir := filepath.Join(root, "subpkg")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("# hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	wtDir := filepath.Join(root, ".worktrees", "feat-x")
	if err := os.MkdirAll(wtDir, 0o755); err != nil {
		t.Fatal(err)
	}

	cfg := config.Default()
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        root,
		Config:      cfg,
		SkipTermPTY: true,
	})
	defer mgr.Close()

	// Workspace 1: split Agent + Terminal (custom dir + title), open Files, hide Diff, zoom, create 2nd tab.
	ws1 := mgr.ActiveWorkspace()
	termPane, err := mgr.SplitActive(SplitHorizontal, PaneTerminal)
	if err != nil || termPane == nil || len(termPane.Terms) == 0 {
		t.Fatalf("expected split terminal pane: %v", err)
	}
	termPane.Terms[0].Dir = subDir
	termPane.Terms[0].Title = "build-watch"
	termPane.Terms[0].CustomTitle = true

	// Adjust BSP ratio and add a third pane then hide it to test sibling subtree restoration.
	ws1.Layout.Ratio = 0.35
	diffPane, err := mgr.SplitActive(SplitVertical, PaneDiff)
	if err != nil || diffPane == nil {
		t.Fatalf("expected diff pane: %v", err)
	}
	if err := mgr.HidePane(diffPane.ID); err != nil {
		t.Fatalf("HidePane failed: %v", err)
	}
	ws1.WorkspaceTab.SyncInput = true

	// Add a second workspace tab with Files pane open to README.md.
	if _, err := mgr.muxNewTab(daemon.MuxNewTabRequest{Title: "review", Kind: "files"}); err != nil {
		t.Fatalf("muxNewTab failed: %v", err)
	}
	if fp := ws1.ActivePane(); fp != nil && fp.Files != nil {
		_ = fp.Files.OpenFile(context.Background(), "README.md")
	}
	// Switch back to tab 1 so tab 1 is active.
	if _, err := mgr.muxSwitchTab(daemon.MuxSwitchTabRequest{Tab: "t1"}); err != nil {
		t.Fatalf("muxSwitchTab failed: %v", err)
	}

	// Workspace 2: attach existing worktree directory.
	if _, _, err := mgr.AttachExistingWorktreeWorkspace(context.Background(), "feat-x", wtDir, "dodo/feat-x", "main", PaneAgent); err != nil {
		t.Fatalf("AttachExistingWorktreeWorkspace failed: %v", err)
	}

	// Save full snapshot atomically with UI state.
	snapPath := filepath.Join(t.TempDir(), "session.json")
	sideOpen := false
	savedPath, snap, err := mgr.SaveWorkbenchSnapshot(snapPath, &WorkbenchUIState{
		SidebarOpen:  &sideOpen,
		SidebarWidth: 34,
	})
	if err != nil {
		t.Fatalf("SaveWorkbenchSnapshot failed: %v", err)
	}
	if savedPath != snapPath {
		t.Fatalf("unexpected saved path %q", savedPath)
	}
	if len(snap.Workspaces) != 2 {
		t.Fatalf("expected 2 workspaces in snapshot, got %d", len(snap.Workspaces))
	}

	// Reload snapshot into a brand-new WorkspaceManager (simulating daemon restart).
	loaded, err := LoadWorkbenchSnapshot(snapPath)
	if err != nil {
		t.Fatalf("LoadWorkbenchSnapshot failed: %v", err)
	}
	mgr2 := NewWorkspaceManager(ManagerOptions{
		Root:        root,
		Config:      cfg,
		SkipTermPTY: true,
	})
	defer mgr2.Close()

	res, err := mgr2.RestoreWorkbenchSnapshot(context.Background(), loaded)
	if err != nil {
		t.Fatalf("RestoreWorkbenchSnapshot failed: %v", err)
	}
	if res.Workspaces != 2 || res.HiddenPanes != 1 {
		t.Fatalf("unexpected restore summary: %+v", res)
	}
	if res.SidebarOpen == nil || *res.SidebarOpen != false || res.SidebarWidth != 34 {
		t.Fatalf("unexpected restored sidebar state: open=%v width=%d", res.SidebarOpen, res.SidebarWidth)
	}

	// Active workspace must be workspace #2 (feat-x worktree).
	activeWS := mgr2.ActiveWorkspace()
	if activeWS == nil || !activeWS.IsWorktree || activeWS.Root != filepath.Clean(wtDir) {
		t.Fatalf("expected active restored worktree workspace at %s, got %+v", wtDir, activeWS)
	}

	// Inspect restored workspace #1: 2 tabs, ratio 0.35, SyncInput true, terminal CWD+title, hidden diff pane restorable in-place.
	if !mgr2.SwitchWorkspaceByID(mgr2.Workspaces()[0].ID) {
		t.Fatalf("SwitchWorkspaceByID failed")
	}
	rws1 := mgr2.ActiveWorkspace()
	if len(rws1.tabs) != 2 {
		t.Fatalf("expected 2 restored tabs in ws1, got %d", len(rws1.tabs))
	}
	if rws1.Layout == nil || rws1.Layout.Ratio < 0.34 || rws1.Layout.Ratio > 0.36 {
		t.Fatalf("expected restored BSP ratio ~0.35, got %+v", rws1.Layout)
	}
	if !rws1.WorkspaceTab.SyncInput {
		t.Fatalf("expected restored SyncInput=true")
	}

	foundTerm := false
	for _, id := range rws1.Layout.LeafIDs() {
		p := rws1.Panes[id]
		if p != nil && p.Kind == PaneTerminal {
			tt := p.ActiveTerminal()
			if tt != nil && tt.Dir == subDir && tt.Title == "build-watch" && tt.CustomTitle {
				foundTerm = true
			}
		}
	}
	if !foundTerm {
		t.Fatalf("restored terminal pane missing expected CWD %q or custom title", subDir)
	}

	// Verify hidden pane survived restart AND restores back into the layout in-place.
	hidden := mgr2.HiddenPanes()
	if len(hidden) != 1 || hidden[0].Kind != PaneDiff {
		t.Fatalf("expected 1 hidden Diff pane after restore, got %+v", hidden)
	}
	if len(hidden[0].Siblings) == 0 {
		t.Fatalf("expected restored hidden pane to preserve remapped Siblings for in-place restore")
	}
	if ok := mgr2.RestorePane(hidden[0].PaneID); !ok {
		t.Fatal("RestorePane failed on resurrected hidden pane")
	}
	if len(rws1.Layout.LeafIDs()) != 3 {
		t.Fatalf("expected 3 visible panes after restoring hidden pane, got %d", len(rws1.Layout.LeafIDs()))
	}
}

func TestSessionAutoSaverStopAndFlush(t *testing.T) {
	root := t.TempDir()
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        root,
		Config:      config.Default(),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	snapPath := filepath.Join(t.TempDir(), "autosave.json")
	mgr.SetSessionSnapshotPath(snapPath)

	saver := NewSessionAutoSaver(mgr, nil)
	saver.Start()
	saver.MarkDirty()
	if err := saver.StopAndFlush(); err != nil {
		t.Fatalf("StopAndFlush failed: %v", err)
	}
	snap, err := LoadWorkbenchSnapshot(snapPath)
	if err != nil {
		t.Fatalf("LoadWorkbenchSnapshot after StopAndFlush failed: %v", err)
	}
	if len(snap.Workspaces) != 1 {
		t.Fatalf("expected 1 workspace in flushed snapshot, got %d", len(snap.Workspaces))
	}
}

func TestSessionAutoSaverPausedAndUnstartedStop(t *testing.T) {
	root := t.TempDir()
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        root,
		Config:      config.Default(),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	snapPath := filepath.Join(t.TempDir(), "prompt.json")
	mgr.SetSessionSnapshotPath(snapPath)
	sentinel := []byte(`{"version":2,"workspaces":[{"workspace":"original"}]}`)
	if err := os.WriteFile(snapPath, sentinel, 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. StopAndFlush without Start must NOT deadlock, and paused saver must NOT clobber disk.
	saver := NewSessionAutoSaver(mgr, nil)
	saver.SetPaused(true)
	saver.MarkDirty()
	if err := saver.SaveNow(); err != nil {
		t.Fatalf("paused SaveNow failed: %v", err)
	}
	if err := saver.StopAndFlush(); err != nil {
		t.Fatalf("paused unstarted StopAndFlush failed: %v", err)
	}
	got, err := os.ReadFile(snapPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(sentinel) {
		t.Fatalf("paused SessionAutoSaver overwrote saved snapshot: got %s", string(got))
	}

	// 2. UIStateProvider preserves sidebar state when RPC saves with nil ui.
	sideOpen := false
	mgr.SetUIStateProvider(func() *WorkbenchUIState {
		return &WorkbenchUIState{SidebarOpen: &sideOpen, SidebarWidth: 34}
	})
	_, saved, err := mgr.SaveWorkbenchSnapshot(snapPath, nil)
	if err != nil {
		t.Fatalf("SaveWorkbenchSnapshot with provider failed: %v", err)
	}
	if saved.SidebarOpen == nil || *saved.SidebarOpen != false || saved.SidebarWidth != 34 {
		t.Fatalf("expected UIStateProvider sidebar state preserved, got open=%v width=%d", saved.SidebarOpen, saved.SidebarWidth)
	}
}

func TestSessionRestorePreservesSubTab0CWDAndClosesFloatingPopup(t *testing.T) {
	root := t.TempDir()
	dir0 := filepath.Join(root, "tab0dir")
	dir1 := filepath.Join(root, "tab1dir")
	if err := os.MkdirAll(dir0, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir1, 0o755); err != nil {
		t.Fatal(err)
	}

	mgr1 := NewWorkspaceManager(ManagerOptions{
		Root:        root,
		Config:      config.Default(),
		SkipTermPTY: true,
	})
	defer mgr1.Close()

	termPane := mgr1.FocusKind(PaneTerminal)
	if termPane == nil {
		t.Fatal("expected terminal pane")
	}
	mgr1.mu.Lock()
	termPane.Terms[0].Dir = dir0
	termPane.Terms[0].Title = "first-tab"
	termPane.Terms[0].CustomTitle = true
	ws1 := mgr1.activeWorkspaceLocked()
	t1 := mgr1.spawnTerminalTabWithOptsLocked(ws1, termPane, terminalSpawnOpts{Dir: dir1, Title: "second-tab"})
	_ = t1
	// Active sub-tab is now index 1 (dir1), while sub-tab 0 is dir0.
	mgr1.mu.Unlock()

	snap := mgr1.DumpWorkbenchSnapshot(nil)

	mgr2 := NewWorkspaceManager(ManagerOptions{
		Root:        root,
		Config:      config.Default(),
		SkipTermPTY: true,
	})
	defer mgr2.Close()

	// Open a floating popup in mgr2 before restoring, to verify it is cleaned up on restore.
	if _, err := mgr2.OpenOrTogglePopup(PopupOptions{Title: "temp-popup"}); err != nil {
		t.Fatalf("OpenOrTogglePopup failed: %v", err)
	}
	if _, err := mgr2.RestoreWorkbenchSnapshot(context.Background(), snap); err != nil {
		t.Fatalf("RestoreWorkbenchSnapshot failed: %v", err)
	}

	rws := mgr2.ActiveWorkspace()
	if rws.Floating != nil {
		t.Fatalf("expected old floating popup cleared on restore, got %+v", rws.Floating)
	}
	var restoredTerm *Pane
	for _, p := range rws.Panes {
		if p != nil && p.Kind == PaneTerminal {
			restoredTerm = p
			break
		}
	}
	if restoredTerm == nil || len(restoredTerm.Terms) != 2 {
		t.Fatalf("expected restored terminal pane with 2 sub-tabs, got %+v", restoredTerm)
	}
	if restoredTerm.Terms[0].Dir != dir0 || restoredTerm.Terms[0].Title != "first-tab" {
		t.Fatalf("sub-tab 0 CWD/title clobbered: got dir=%q title=%q, want dir=%q title=first-tab",
			restoredTerm.Terms[0].Dir, restoredTerm.Terms[0].Title, dir0)
	}
	if restoredTerm.Terms[1].Dir != dir1 || restoredTerm.Terms[1].Title != "second-tab" || restoredTerm.ActiveTab != 1 {
		t.Fatalf("sub-tab 1 mismatch: got dir=%q title=%q activeTab=%d",
			restoredTerm.Terms[1].Dir, restoredTerm.Terms[1].Title, restoredTerm.ActiveTab)
	}
}
