package core

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"dodo/internal/config"
	"dodo/internal/daemon"
)

func TestScopedStableIDsAndStrictLegacyDeprecation(t *testing.T) {
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        t.TempDir(),
		Config:      config.Default(),
		DaemonID:    "d-ids",
		DaemonSock:  "/tmp/d-ids.sock",
		SkipTermPTY: true,
	})
	defer mgr.Close()

	ws := mgr.ActiveWorkspace()
	p1 := ws.ActivePane()
	p2, err := mgr.SplitActive(SplitHorizontal, PaneTerminal)
	if err != nil {
		t.Fatalf("SplitActive: %v", err)
	}
	p3 := mgr.NewWorkspaceTabWithKind(PaneFiles)

	// Verify canonical UIDs and scoped refs.
	if !ValidEntityUID(ws.UID, UIDPrefixWorkspace) {
		t.Fatalf("invalid workspace UID: %q", ws.UID)
	}
	if !ValidEntityUID(p1.UID, UIDPrefixPane) || !ValidEntityUID(p2.UID, UIDPrefixPane) || !ValidEntityUID(p3.UID, UIDPrefixPane) {
		t.Fatalf("invalid pane UIDs: %q %q %q", p1.UID, p2.UID, p3.UID)
	}
	if got := p1.ScopeRef(ws.ID); got != "w1:t1:p1" {
		t.Fatalf("p1 ScopeRef = %q, want w1:t1:p1", got)
	}
	if got := p2.ScopeRef(ws.ID); got != "w1:t1:p2" {
		t.Fatalf("p2 ScopeRef = %q, want w1:t1:p2", got)
	}
	if got := p3.ScopeRef(ws.ID); got != "w1:t2:p3" {
		t.Fatalf("p3 ScopeRef = %q, want w1:t2:p3", got)
	}

	// Verify canonical env vars injected into Agent pane.
	p1.Agent.mu.RLock()
	envJoined := strings.Join(p1.Agent.muxEnv, ";")
	p1.Agent.mu.RUnlock()
	for _, want := range []string{
		"DODO_WORKSPACE_REF=w1",
		"DODO_WORKSPACE_UID=" + ws.UID,
		"DODO_TAB_REF=w1:t1",
		"DODO_PANE_REF=w1:t1:p1",
		"DODO_PANE_UID=" + p1.UID,
	} {
		if !strings.Contains(envJoined, want) {
			t.Fatalf("expected %q in agent muxEnv %q", want, envJoined)
		}
	}

	// Verify canonical targets resolve cleanly.
	mgr.mu.RLock()
	for target, wantID := range map[string]int{
		"w1:t1:p1":      p1.ID,
		"w1:t1:p2":      p2.ID,
		"w1:t2:p3":      p3.ID,
		"w1:t2":         p3.ID,
		"w1:p2":         p2.ID,
		p1.UID:          p1.ID,
		p2.UID:          p2.ID,
		p3.tab.UID:      p3.ID,
		"uid:" + p2.UID: p2.ID,
		"ref:w1:t1:p2":  p2.ID,
		"w1:t1.term":    p2.ID,
	} {
		_, got, rerr := mgr.resolveTargetLocked(target)
		if rerr != nil || got == nil || got.ID != wantID {
			t.Fatalf("resolveTargetLocked(%q) = (%v, %v), want paneID=%d", target, got, rerr, wantID)
		}
	}
	mgr.mu.RUnlock()

	// Verify removed legacy syntaxes are always rejected cleanly.
	func() {
		mgr.mu.RLock()
		defer mgr.mu.RUnlock()
		for _, legacy := range []string{"%2", "@2", "1a", "1:1b", "tag:1a", "1"} {
			_, _, rerr := mgr.resolveTargetLocked(legacy)
			if rerr == nil {
				t.Fatalf("expected legacy target %q to be rejected", legacy)
			}
		}
		// Canonical targets and semantic selectors succeed.
		for target, wantID := range map[string]int{
			"w1:t1:p2": p2.ID,
			p2.UID:     p2.ID,
			"term":     p2.ID,
			"active":   p3.ID,
		} {
			_, got, rerr := mgr.resolveTargetLocked(target)
			if rerr != nil || got == nil || got.ID != wantID {
				t.Fatalf("resolveTargetLocked(%q) = (%v, %v), want paneID=%d", target, got, rerr, wantID)
			}
		}
	}()

	// Verify snapshot round-trip preserves UIDs, scoped IDs, and monotonic counters.
	if err := mgr.ClosePane(p1.ID); err != nil {
		t.Fatalf("ClosePane(p1): %v", err)
	}
	snap := mgr.DumpWorkbenchSnapshot(nil)

	mgr2 := NewWorkspaceManager(ManagerOptions{
		Root:        mgr.root,
		Config:      config.Default(),
		SkipTermPTY: true,
	})
	defer mgr2.Close()
	if _, err := mgr2.RestoreWorkbenchSnapshot(context.Background(), snap); err != nil {
		t.Fatalf("RestoreWorkbenchSnapshot: %v", err)
	}
	mgr2.mu.RLock()
	_, restoredP2, err2 := mgr2.resolveTargetLocked(p2.UID)
	_, restoredP3, err3 := mgr2.resolveTargetLocked("w1:t2:p3")
	mgr2.mu.RUnlock()
	if err2 != nil || restoredP2 == nil || restoredP2.ID != p2.ID || restoredP2.UID != p2.UID {
		t.Fatalf("restored p2 mismatch: got (%v, %v), want id=%d uid=%s", restoredP2, err2, p2.ID, p2.UID)
	}
	if err3 != nil || restoredP3 == nil || restoredP3.ID != p3.ID || restoredP3.UID != p3.UID {
		t.Fatalf("restored p3 mismatch: got (%v, %v), want id=%d uid=%s", restoredP3, err3, p3.ID, p3.UID)
	}
	// Next split must allocate ID > p3.ID (never reusing closed p1's ID).
	p4, err := mgr2.SplitActive(SplitHorizontal, PaneTerminal)
	if err != nil {
		t.Fatalf("SplitActive after restore: %v", err)
	}
	if p4.ID <= p3.ID {
		t.Fatalf("expected new pane ID > %d after restore, got %d", p3.ID, p4.ID)
	}
}

func TestCopyWorktreeFilesSecurityAndBehavior(t *testing.T) {
	repo := t.TempDir()
	wt := t.TempDir()
	outside := t.TempDir()

	// Create source files in repo.
	if err := os.WriteFile(filepath.Join(repo, ".env"), []byte("SECRET=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repo, "config"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "config", "local.yaml"), []byte("port: 3000\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Pre-existing file in worktree must not be overwritten.
	if err := os.WriteFile(filepath.Join(wt, "existing.env"), []byte("KEEP\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "existing.env"), []byte("OVERWRITE\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	res, err := CopyWorktreeFiles(repo, wt, []string{".env", "config/*.yaml", "existing.env", ".env.missing"})
	if err != nil {
		t.Fatalf("CopyWorktreeFiles: %v", err)
	}
	if len(res.Copied) != 2 {
		t.Fatalf("expected 2 copied files, got %+v", res)
	}
	if len(res.SkippedExisting) != 1 || res.SkippedExisting[0] != "existing.env" {
		t.Fatalf("expected existing.env skipped, got %+v", res.SkippedExisting)
	}
	if len(res.SkippedMissing) != 1 || res.SkippedMissing[0] != ".env.missing" {
		t.Fatalf("expected .env.missing skipped, got %+v", res.SkippedMissing)
	}
	gotEnv, err := os.ReadFile(filepath.Join(wt, ".env"))
	if err != nil || string(gotEnv) != "SECRET=1\n" {
		t.Fatalf("copied .env mismatch: %q err=%v", string(gotEnv), err)
	}
	gotExisting, _ := os.ReadFile(filepath.Join(wt, "existing.env"))
	if string(gotExisting) != "KEEP\n" {
		t.Fatalf("existing.env was overwritten: %q", string(gotExisting))
	}

	// Reject path traversal.
	if _, err := CopyWorktreeFiles(repo, wt, []string{"../escape"}); err == nil {
		t.Fatal("expected error for .. traversal")
	}

	// Reject symlink pointing outside repository root (Unix).
	if runtime.GOOS != "windows" {
		outsideSecret := filepath.Join(outside, "secret.txt")
		if err := os.WriteFile(outsideSecret, []byte("nope"), 0o600); err != nil {
			t.Fatal(err)
		}
		escapeLink := filepath.Join(repo, "escape-link")
		if err := os.Symlink(outsideSecret, escapeLink); err != nil {
			t.Fatal(err)
		}
		if _, err := CopyWorktreeFiles(repo, wt, []string{"escape-link"}); err == nil {
			t.Fatal("expected error for symlink escaping repo root")
		}
	}
}

func initTestGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=dodo-test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=dodo-test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	runGit("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "README.md")
	runGit("commit", "-m", "init")
	return dir
}

func TestWorktreeSetupAndTeardownLifecycle(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell marker commands assume POSIX sh")
	}
	repo := initTestGitRepo(t)
	if err := os.WriteFile(filepath.Join(repo, ".env"), []byte("API_KEY=demo\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	teardownMarker := filepath.Join(t.TempDir(), "teardown.txt")

	cfg := config.Default()
	cfg.Shell = "/bin/sh"
	cfg.Worktree = config.WorktreeConfig{
		CopyFiles: []string{".env"},
		Setup: []string{
			`printf "%s|%s|%s" "$DODO_WORKTREE_PHASE" "$DODO_WORKSPACE_REF" "$DODO_WORKTREE_BRANCH" > .setup-ran`,
		},
		Teardown: []string{
			`printf "%s|%s" "$DODO_WORKTREE_PHASE" "$DODO_WORKTREE_ROOT" > ` + teardownMarker,
		},
	}

	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        repo,
		Config:      cfg,
		SkipTermPTY: true,
	})
	defer mgr.Close()

	ws, _, err := mgr.CreateWorktreeWorkspaceWithOptions(context.Background(), WorktreeCreateOptions{
		Name:        "feat-hooks",
		InitialKind: PaneTerminal,
		Activate:    true,
		WaitSetup:   true,
	})
	if err != nil {
		t.Fatalf("CreateWorktreeWorkspaceWithOptions: %v", err)
	}
	st := ws.SetupStatus()
	if st == nil || st.State != "ok" {
		t.Fatalf("expected setup status ok, got %+v", st)
	}
	if len(st.CopiedFiles) != 1 || st.CopiedFiles[0] != ".env" {
		t.Fatalf("expected copiedFiles=[.env], got %+v", st.CopiedFiles)
	}
	envData, err := os.ReadFile(filepath.Join(ws.Root, ".env"))
	if err != nil || string(envData) != "API_KEY=demo\n" {
		t.Fatalf("expected .env copied into worktree, got %q err=%v", string(envData), err)
	}
	setupData, err := os.ReadFile(filepath.Join(ws.Root, ".setup-ran"))
	if err != nil {
		t.Fatalf("expected .setup-ran file: %v", err)
	}
	if !strings.HasPrefix(string(setupData), "setup|w2|dodo/feat-hooks") {
		t.Fatalf("unexpected setup env payload: %q", string(setupData))
	}

	// Clean up untracked files so safe RemoveWorktree succeeds after teardown runs.
	_ = os.Remove(filepath.Join(ws.Root, ".env"))
	_ = os.Remove(filepath.Join(ws.Root, ".setup-ran"))

	wtRoot := ws.Root
	if err := mgr.CloseWorkspace(ws.ID); err != nil {
		t.Fatalf("CloseWorkspace: %v", err)
	}
	if err := mgr.RemoveWorktreeWithOptions(context.Background(), wtRoot, nil, WorktreeRemoveOptions{}); err != nil {
		t.Fatalf("RemoveWorktreeWithOptions: %v", err)
	}
	tdData, err := os.ReadFile(teardownMarker)
	if err != nil || !strings.HasPrefix(string(tdData), "teardown|") {
		t.Fatalf("expected teardown marker written, got %q err=%v", string(tdData), err)
	}
}

func TestProjectScriptsListAndRun(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell echo commands assume POSIX sh")
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "Makefile"), []byte("build:\n\techo make-build\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	subDir := filepath.Join(root, "sub")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}

	cfg := config.Default()
	cfg.Shell = "/bin/sh"
	cfg.Scripts = map[string]config.ProjectScript{
		"hello": {
			Cmd:  `printf "hi-%s" "$GREETING"`,
			CWD:  "sub",
			Env:  map[string]string{"GREETING": "dodo"},
			Mode: config.ScriptModeOnce,
		},
		"dev": {
			Cmd:   "echo dev-server",
			Mode:  config.ScriptModeService,
			Title: "dev-srv",
		},
		"pop": {
			Cmd:  "echo popup-run",
			Mode: config.ScriptModePopup,
		},
	}

	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        root,
		Config:      cfg,
		SkipTermPTY: true,
	})
	defer mgr.Close()

	// 1. List scripts merges explicit config + discovered Makefile.
	listed, err := mgr.ListProjectScripts("w1", true)
	if err != nil {
		t.Fatalf("ListProjectScripts: %v", err)
	}
	if listed.WorkspaceRef != "w1" || len(listed.Scripts) != 4 {
		t.Fatalf("expected 4 scripts (3 config + 1 Makefile), got %+v", listed)
	}

	// 2. Discovered script in untrusted workspace is blocked without AllowUntrustedRun.
	if _, err := mgr.RunProjectScript(context.Background(), daemon.MuxRunScriptRequest{
		Workspace: "w1",
		Name:      "build",
		Wait:      true,
	}); err == nil {
		t.Fatal("expected error running discovered script in untrusted workspace")
	}

	// 3. Stateless --wait execution of configured once script with env + cwd.
	res, err := mgr.RunProjectScript(context.Background(), daemon.MuxRunScriptRequest{
		Workspace: "w1",
		Name:      "hello",
		Wait:      true,
	})
	if err != nil {
		t.Fatalf("RunProjectScript(hello): %v", err)
	}
	if !res.OK || res.ExitCode == nil || *res.ExitCode != 0 || strings.TrimSpace(res.Output) != "hi-dodo" {
		t.Fatalf("unexpected hello script result: %+v", res)
	}

	// 4. Service script creates a titled pane, and second run reuses it.
	svc1, err := mgr.RunProjectScript(context.Background(), daemon.MuxRunScriptRequest{
		Workspace: "w1",
		Name:      "dev",
	})
	if err != nil {
		t.Fatalf("RunProjectScript(dev) #1: %v", err)
	}
	if svc1.PaneRef == "" || svc1.Reused {
		t.Fatalf("expected new pane on first service run, got %+v", svc1)
	}
	svc2, err := mgr.RunProjectScript(context.Background(), daemon.MuxRunScriptRequest{
		Workspace: "w1",
		Name:      "dev",
	})
	if err != nil {
		t.Fatalf("RunProjectScript(dev) #2: %v", err)
	}
	if !svc2.Reused || svc2.PaneID != svc1.PaneID {
		t.Fatalf("expected second service run to reuse pane %d, got %+v", svc1.PaneID, svc2)
	}

	// 5. Popup script launches in floating popup pane.
	popRes, err := mgr.RunProjectScript(context.Background(), daemon.MuxRunScriptRequest{
		Workspace: "w1",
		Name:      "pop",
	})
	if err != nil {
		t.Fatalf("RunProjectScript(pop): %v", err)
	}
	if !popRes.Popup || mgr.ActiveFloatingPane() == nil {
		t.Fatalf("expected active floating popup for pop script, got %+v", popRes)
	}
}

func TestCopyWorktreeFilesBreaksSymlinkCycles(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires elevated privileges on Windows")
	}
	repo := t.TempDir()
	wt := t.TempDir()
	sub := filepath.Join(repo, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "local.env"), []byte("KEY=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Intra-repo symlink cycle: sub/loop -> sub
	if err := os.Symlink(sub, filepath.Join(sub, "loop")); err != nil {
		t.Fatal(err)
	}

	res, err := CopyWorktreeFiles(repo, wt, []string{"sub"})
	if err != nil {
		t.Fatalf("CopyWorktreeFiles should handle symlink cycles cleanly, got: %v", err)
	}
	if len(res.Copied) != 1 || res.Copied[0] != "sub/local.env" {
		t.Fatalf("expected only sub/local.env copied once, got %+v", res.Copied)
	}
}

func TestBareNumericWorkspaceFlagRejected(t *testing.T) {
	root := t.TempDir()
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        root,
		Config:      config.Default(),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	if _, err := mgr.ListProjectScripts("1", false); err == nil {
		t.Fatal("expected bare numeric workspace \"1\" to be rejected for ListProjectScripts")
	}
	noPorts := false
	if _, err := mgr.WorkspacePSOverview(context.Background(), daemon.MuxPSRequest{
		Workspace:    "1",
		IncludePorts: &noPorts,
		NoCache:      true,
	}); err == nil {
		t.Fatal("expected bare numeric workspace \"1\" to be rejected for WorkspacePSOverview")
	}
	if _, err := mgr.ListProjectScripts("w1", false); err != nil {
		t.Fatalf("canonical w1 should succeed, got %v", err)
	}
}
