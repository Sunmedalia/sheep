package core

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	gitservice "dodo/internal/git"
	"dodo/internal/workspace"
)

type spyWorkspaceBackend struct {
	workspace.Backend
	listFilesCalls atomic.Int32
	readTreeCalls  atomic.Int32
	gitStatusGate  chan struct{}
	gitStatusEnter chan struct{}
	gitStatusVal   gitservice.Status

	readTreeGate   chan struct{}
	readTreeEnter  chan struct{}
	readTreeExited atomic.Bool
	closeSawActive atomic.Bool
	closed         atomic.Bool

	previewSlowPath  string
	previewSlowGate  chan struct{}
	previewSlowEnter chan struct{}
}

func (s *spyWorkspaceBackend) Close() error {
	if s.readTreeGate != nil && !s.readTreeExited.Load() {
		s.closeSawActive.Store(true)
	}
	s.closed.Store(true)
	return s.Backend.Close()
}

func (s *spyWorkspaceBackend) ListFiles(ctx context.Context, root string) ([]string, error) {
	s.listFilesCalls.Add(1)
	return s.Backend.ListFiles(ctx, root)
}

func (s *spyWorkspaceBackend) ReadTree(ctx context.Context, root string, expanded map[string]bool, limit int) ([]workspace.TreeEntry, bool, error) {
	s.readTreeCalls.Add(1)
	if s.readTreeEnter != nil {
		select {
		case s.readTreeEnter <- struct{}{}:
		default:
		}
	}
	if s.readTreeGate != nil {
		select {
		case <-s.readTreeGate:
		case <-ctx.Done():
			s.readTreeExited.Store(true)
			return nil, false, ctx.Err()
		}
		s.readTreeExited.Store(true)
	}
	return s.Backend.ReadTree(ctx, root, expanded, limit)
}

func (s *spyWorkspaceBackend) ReadPreview(ctx context.Context, path string, maxBytes int64) (workspace.PreviewData, error) {
	if s.previewSlowPath != "" && filepath.Clean(path) == filepath.Clean(s.previewSlowPath) {
		if s.previewSlowEnter != nil {
			select {
			case s.previewSlowEnter <- struct{}{}:
			default:
			}
		}
		if s.previewSlowGate != nil {
			<-s.previewSlowGate
		}
	}
	return s.Backend.ReadPreview(ctx, path, maxBytes)
}

func (s *spyWorkspaceBackend) GitReadStatus(ctx context.Context, dir string) (gitservice.Status, error) {
	if s.gitStatusEnter != nil {
		select {
		case s.gitStatusEnter <- struct{}{}:
		default:
		}
	}
	if s.gitStatusGate != nil {
		<-s.gitStatusGate
	}
	return s.gitStatusVal, nil
}

func (s *spyWorkspaceBackend) GitReadReviewBase(ctx context.Context, root, relPath string, fromHEAD bool) (string, bool, error) {
	return "package main\nfunc old() {}\n", true, nil
}

func TestFilesControllerToggleDirDecoupledFromListFilesAndMemoizedRows(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "pkg")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "a.go"), []byte("package pkg\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	local := workspace.NewLocalBackend()
	defer local.Close()
	spy := &spyWorkspaceBackend{Backend: local}

	// Constructor must not block scanning the filesystem.
	fc := NewFilesController(dir, spy)
	if spy.listFilesCalls.Load() != 0 || spy.readTreeCalls.Load() != 0 {
		t.Fatalf("NewFilesController should be non-blocking, got listFiles=%d readTree=%d", spy.listFilesCalls.Load(), spy.readTreeCalls.Load())
	}

	fc.RefreshTree(context.Background())
	if spy.listFilesCalls.Load() != 1 || spy.readTreeCalls.Load() != 1 {
		t.Fatalf("expected 1 full refresh, got listFiles=%d readTree=%d", spy.listFilesCalls.Load(), spy.readTreeCalls.Load())
	}
	rev1 := fc.TreeRev()

	// Expanding a directory must NOT invoke ListFiles (expensive full repo scan).
	fc.ToggleDir(context.Background(), sub)
	if spy.listFilesCalls.Load() != 1 {
		t.Fatalf("ToggleDir must not re-run ListFiles; calls=%d", spy.listFilesCalls.Load())
	}
	if spy.readTreeCalls.Load() != 2 {
		t.Fatalf("expected ReadTree called once more on ToggleDir, got %d", spy.readTreeCalls.Load())
	}
	rev2 := fc.TreeRev()
	if rev2 <= rev1 {
		t.Fatalf("expected TreeRev to increase after ToggleDir: rev1=%d rev2=%d", rev1, rev2)
	}

	rows, truncated := fc.TreeRows("")
	if truncated {
		t.Fatalf("expected small tree not truncated")
	}
	foundSub, foundChild := false, false
	for _, row := range rows {
		if row.Path == sub && row.Dir && row.Expanded {
			foundSub = true
		}
		if row.Path == filepath.Join(sub, "a.go") && !row.Dir {
			foundChild = true
		}
	}
	if !foundSub || !foundChild {
		t.Fatalf("expected expanded pkg dir and child a.go in TreeRows, got %+v", rows)
	}
}

func TestReviewControllerRefreshFromGitDoesNotBlockReads(t *testing.T) {
	dir := t.TempDir()
	mainPath := filepath.Join(dir, "main.go")
	if err := os.WriteFile(mainPath, []byte("package main\nfunc updated() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	local := workspace.NewLocalBackend()
	defer local.Close()
	spy := &spyWorkspaceBackend{
		Backend:        local,
		gitStatusGate:  make(chan struct{}),
		gitStatusEnter: make(chan struct{}, 1),
		gitStatusVal: gitservice.Status{
			Root:       dir,
			Branch:     "main",
			Head:       "abc123",
			HasCommits: true,
			Files: []gitservice.File{
				{Path: "main.go", Worktree: "M"},
			},
		},
	}

	rc := NewReviewController(dir, spy, nil)
	done := make(chan struct{})
	go func() {
		rc.RefreshFromGit(context.Background())
		close(done)
	}()

	select {
	case <-spy.gitStatusEnter:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for RefreshFromGit to enter GitReadStatus")
	}

	// While RefreshFromGit is blocked in slow git I/O, UI reads must NOT block on r.mu.
	readDone := make(chan struct{})
	go func() {
		_ = rc.Summary()
		_ = rc.Files()
		close(readDone)
	}()
	select {
	case <-readDone:
	case <-time.After(200 * time.Millisecond):
		close(spy.gitStatusGate)
		t.Fatal("Summary/Files blocked on ReviewController mutex during RefreshFromGit")
	}

	close(spy.gitStatusGate)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for RefreshFromGit completion")
	}

	if got := rc.Summary().PendingFiles; got != 1 {
		t.Fatalf("expected 1 pending diff file after RefreshFromGit, got %d", got)
	}
}

func TestWorkspaceManagerCloseCancelsAndWaitsForBackgroundRefresh(t *testing.T) {
	dir := t.TempDir()
	local := workspace.NewLocalBackend()
	spy := &spyWorkspaceBackend{
		Backend:       local,
		readTreeGate:  make(chan struct{}),
		readTreeEnter: make(chan struct{}, 1),
	}
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        dir,
		Backend:     spy,
		SkipTermPTY: true,
	})
	select {
	case <-spy.readTreeEnter:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for background RefreshTree to start")
	}

	mgr.Close()
	if !spy.readTreeExited.Load() {
		t.Fatal("expected Close() to cancel and wait for background RefreshTree before returning")
	}
	if spy.closeSawActive.Load() {
		t.Fatal("backend.Close() was invoked while background RefreshTree was still active")
	}
	if !spy.closed.Load() {
		t.Fatal("expected backend.Close() to be called")
	}
}

func TestFilesControllerOutOfOrderOpenFileDoesNotOverwriteNewer(t *testing.T) {
	dir := t.TempDir()
	slowPath := filepath.Join(dir, "slow.go")
	fastPath := filepath.Join(dir, "fast.go")
	if err := os.WriteFile(slowPath, []byte("package slow\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fastPath, []byte("package fast\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	local := workspace.NewLocalBackend()
	defer local.Close()
	spy := &spyWorkspaceBackend{
		Backend:          local,
		previewSlowPath:  slowPath,
		previewSlowGate:  make(chan struct{}),
		previewSlowEnter: make(chan struct{}, 1),
	}
	fc := NewFilesController(dir, spy)

	slowDone := make(chan struct{})
	go func() {
		_ = fc.OpenFile(context.Background(), slowPath)
		close(slowDone)
	}()
	select {
	case <-spy.previewSlowEnter:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for slow OpenFile to enter ReadPreview")
	}

	// Open a second file while slow.go is still blocked in ReadPreview.
	if err := fc.OpenFile(context.Background(), fastPath); err != nil {
		t.Fatalf("fast OpenFile failed: %v", err)
	}
	if snap := fc.Snapshot(); snap.RelPath != "fast.go" {
		t.Fatalf("expected fast.go loaded, got %q", snap.RelPath)
	}

	// Unblock slow.go — it must NOT overwrite fast.go!
	close(spy.previewSlowGate)
	select {
	case <-slowDone:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for slow OpenFile to exit")
	}
	if snap := fc.Snapshot(); snap.RelPath != "fast.go" {
		t.Fatalf("stale slow OpenFile overwrote newer selection: got %q, want fast.go", snap.RelPath)
	}

	// Verify TreeRowsWithRev returns matching revision atomically.
	rows, _, rev := fc.TreeRowsWithRev("")
	_ = rows
	if rev != fc.TreeRev() {
		t.Fatalf("TreeRowsWithRev rev=%d != TreeRev()=%d", rev, fc.TreeRev())
	}
}

func TestReviewControllerStateGenAndPathRevGuard(t *testing.T) {
	dir := t.TempDir()
	pathA := filepath.Join(dir, "a.go")
	pathB := filepath.Join(dir, "b.go")
	if err := os.WriteFile(pathA, []byte("package main\nfunc aNew() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pathB, []byte("package main\nfunc bNew() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	local := workspace.NewLocalBackend()
	defer local.Close()
	rc := NewReviewController(dir, local, nil)
	rc.RecordAgentWrite(pathA, "package main\nfunc aOld() {}\n", true, "package main\nfunc aNew() {}\n", "dodo")
	rc.RecordAgentWrite(pathB, "package main\nfunc bOld() {}\n", true, "package main\nfunc bNew() {}\n", "dodo")

	files := rc.Files()
	if len(files) != 2 {
		t.Fatalf("expected 2 review files, got %d", len(files))
	}
	revB := files[1].Rev

	// Stale revision must be rejected with ErrFileChanged and leave disk untouched.
	if err := rc.RejectFileByPath(pathB, revB+999); err != ErrFileChanged {
		t.Fatalf("expected ErrFileChanged on stale rev, got %v", err)
	}
	rawB, _ := os.ReadFile(pathB)
	if string(rawB) != "package main\nfunc bNew() {}\n" {
		t.Fatalf("stale RejectFileByPath unexpectedly modified b.go: %q", string(rawB))
	}

	// Matching (absPath, rev) succeeds even after a.go is removed/shifted.
	ok, err := rc.AcceptFileByPath(pathA, files[0].Rev)
	if err != nil || !ok {
		t.Fatalf("AcceptFileByPath(a.go) failed: ok=%v err=%v", ok, err)
	}
	if err := rc.RejectFileByPath(pathB, revB); err != nil {
		t.Fatalf("RejectFileByPath(b.go) failed: %v", err)
	}
	rawB, _ = os.ReadFile(pathB)
	if string(rawB) != "package main\nfunc bOld() {}\n" {
		t.Fatalf("expected b.go restored to baseline, got %q", string(rawB))
	}
}

func TestFilesControllerCancelledOlderWorkerCannotStealGen(t *testing.T) {
	dir := t.TempDir()
	file1 := filepath.Join(dir, "one.go")
	file2 := filepath.Join(dir, "two.go")
	sub := filepath.Join(dir, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file1, []byte("package one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file2, []byte("package two\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	local := workspace.NewLocalBackend()
	defer local.Close()
	fc := NewFilesController(dir, local)

	// Simulate rapid double-click: caller allocates gen1 then cancels ctx1 and allocates gen2.
	ctx1, cancel1 := context.WithCancel(context.Background())
	gen1 := fc.NextOpenGen()
	cancel1()
	gen2 := fc.NextOpenGen()

	// Even if G2 runs first and cancelled G1 enters late, G1 cannot steal gen2 or drop file2.
	if err := fc.OpenFileWithGen(context.Background(), file2, gen2); err != nil {
		t.Fatalf("OpenFileWithGen(file2) failed: %v", err)
	}
	if err := fc.OpenFileWithGen(ctx1, file1, gen1); err != nil {
		t.Fatalf("cancelled OpenFileWithGen(file1) failed: %v", err)
	}
	if got := fc.Snapshot().RelPath; got != "two.go" {
		t.Fatalf("expected two.go preserved, got %q", got)
	}

	// ToggleDirState flips expanded synchronously and allocates monotonic treeGen.
	tGen1 := fc.ToggleDirState(sub)
	if !fc.IsExpanded(sub) {
		t.Fatal("expected ToggleDirState to mark sub expanded synchronously")
	}
	tGen2 := fc.ToggleDirState(sub)
	if fc.IsExpanded(sub) {
		t.Fatal("expected second ToggleDirState to collapse sub synchronously")
	}
	if tGen2 <= tGen1 {
		t.Fatalf("expected strictly increasing treeGen: %d -> %d", tGen1, tGen2)
	}
	if err := fc.RefreshVisibleTreeWithGen(context.Background(), tGen2); err != nil {
		t.Fatalf("RefreshVisibleTreeWithGen(tGen2) failed: %v", err)
	}
	if err := fc.RefreshVisibleTreeWithGen(ctx1, tGen1); err != nil {
		t.Fatalf("cancelled RefreshVisibleTreeWithGen(tGen1) failed: %v", err)
	}
}

func TestWorkspaceManagerCloseTracksPaneDiffAndPaneFilesGoroutines(t *testing.T) {
	dir := t.TempDir()
	local := workspace.NewLocalBackend()
	spy := &spyWorkspaceBackend{
		Backend:       local,
		readTreeGate:  make(chan struct{}),
		readTreeEnter: make(chan struct{}, 4),
	}
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        dir,
		Backend:     spy,
		SkipTermPTY: true,
	})
	// Open PaneFiles and PaneDiff, both of which spawn background refreshes via m.spawnBG.
	_ = mgr.FocusKind(PaneFiles)
	_ = mgr.FocusKind(PaneDiff)
	// Wait until at least 2 ReadTree calls (workspace + PaneFiles) have entered.
	for seen := 0; seen < 2; seen++ {
		select {
		case <-spy.readTreeEnter:
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for ReadTree #%d", seen+1)
		}
	}

	mgr.Close()
	if spy.closeSawActive.Load() {
		t.Fatal("backend.Close() ran while a PaneFiles/Workspace background goroutine was still active")
	}
	if !spy.closed.Load() {
		t.Fatal("expected backend.Close() called")
	}
}

func TestReviewControllerRefreshFromGitRejectsStaleStatusAcrossRebase(t *testing.T) {
	dir := t.TempDir()
	local := workspace.NewLocalBackend()
	defer local.Close()
	spy := &spyWorkspaceBackend{
		Backend:        local,
		gitStatusGate:  make(chan struct{}),
		gitStatusEnter: make(chan struct{}, 1),
		gitStatusVal: gitservice.Status{
			Root:       dir,
			Branch:     "old-branch",
			Head:       "111",
			HasCommits: true,
		},
	}
	rc := NewReviewController(dir, spy, nil)

	errCh := make(chan error, 1)
	go func() {
		errCh <- rc.RefreshFromGit(context.Background())
	}()
	select {
	case <-spy.gitStatusEnter:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for RefreshFromGit to enter GitReadStatus")
	}

	// Concurrent branch switch bumps rebaseGen while GitReadStatus is still blocked.
	rc.BeginRebase()
	_ = rc.EndRebase(context.Background(), false)

	close(spy.gitStatusGate)
	select {
	case err := <-errCh:
		if err != ErrReviewReloading {
			t.Fatalf("expected ErrReviewReloading when rebaseGen moved during GitReadStatus, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for RefreshFromGit to return")
	}
}

func TestPreviewReuseChecksContent(t *testing.T) {
	root := t.TempDir()
	backend := workspace.NewLocalBackend()
	defer backend.Close()
	f := NewFilesController(root, backend)
	path := filepath.Join(root, "test.go")
	read := func(text string) FilePreviewSnapshot {
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		if err := f.OpenFile(t.Context(), path); err != nil {
			t.Fatal(err)
		}
		return f.Snapshot()
	}
	a := read("package a")
	b := read("package a")
	if &a.Lines[0] != &b.Lines[0] {
		t.Fatal("unchanged content rebuilt")
	}
	c := read("package b")
	if c.Lines[0] != "package b" {
		t.Fatal("stale preview")
	}
}
