package core

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"dodo/internal/config"
	"dodo/internal/daemon"
)

func initTempGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	run("init", "-b", "main")
	run("config", "user.name", "Test")
	run("config", "user.email", "test@example.com")
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n\nfunc main() {\n\tprintln(\"hello\")\n}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	run("add", "main.go")
	run("commit", "-m", "initial commit")
	// Modify file for diff review test.
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n\n// 中文注释\nfunc main() {\n\tprintln(\"world\")\n}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestGUIPhase2DiffFilesGitAndGroup(t *testing.T) {
	dir := initTempGitRepo(t)
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        dir,
		Config:      config.Default(),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	// 1. Diff snapshot
	diffSnap := callTestRPC[daemon.GUIDiffSnapshotResponse](t, mgr, daemon.ActionGUIDiffSnapshot, daemon.GUIDiffSnapshotRequest{Refresh: true})
	if diffSnap.Branch != "main" {
		t.Fatalf("expected branch main, got %q", diffSnap.Branch)
	}
	if len(diffSnap.Files) != 1 || len(diffSnap.Files[0].Hunks) == 0 {
		t.Fatalf("expected 1 modified file with hunks, got %d files", len(diffSnap.Files))
	}
	f := diffSnap.Files[0]

	// Ensure empty slices marshal as [] not null.
	diffRaw, err := mgr.HandleControlRPC(context.Background(), daemon.ActionGUIDiffSnapshot, nil)
	if err != nil {
		t.Fatal(err)
	}
	var diffMap map[string]json.RawMessage
	if err := json.Unmarshal(diffRaw, &diffMap); err != nil {
		t.Fatal(err)
	}
	if string(diffMap["issues"]) != "[]" {
		t.Fatalf("expected issues:[], got %q", string(diffMap["issues"]))
	}

	// Accept hunk + Undo accept
	afterAccept := callTestRPC[daemon.GUIDiffSnapshotResponse](t, mgr, daemon.ActionGUIDiffAction, daemon.GUIDiffActionRequest{
		Op:          "accept_hunk",
		AbsPath:     f.AbsPath,
		ExpectedRev: f.Rev,
		HunkIdx:     0,
	})
	if afterAccept.Summary.PendingFiles != 0 {
		t.Fatalf("expected 0 pending files after accept, got %d", afterAccept.Summary.PendingFiles)
	}

	// 2. Git branches & log
	brResp := callTestRPC[daemon.GUIGitResponse](t, mgr, daemon.ActionGUIGit, daemon.GUIGitRequest{Op: "branches"})
	if len(brResp.Branches) == 0 || brResp.Branch != "main" {
		t.Fatalf("unexpected branches response: %+v", brResp)
	}
	logResp := callTestRPC[daemon.GUIGitResponse](t, mgr, daemon.ActionGUIGit, daemon.GUIGitRequest{Op: "log", Limit: 5})
	if len(logResp.Commits) != 1 || logResp.Commits[0].Subject != "initial commit" {
		t.Fatalf("unexpected log response: %+v", logResp)
	}

	// 3. Files tree, read (syntax spans), and search
	tree := callTestRPC[daemon.GUIFilesTreeResponse](t, mgr, daemon.ActionGUIFilesTree, daemon.GUIFilesTreeRequest{Refresh: true})
	if len(tree.Rows) == 0 {
		t.Fatal("expected non-empty file tree")
	}
	readResp := callTestRPC[daemon.GUIFilesReadResponse](t, mgr, daemon.ActionGUIFilesRead, daemon.GUIFilesReadRequest{Path: "main.go"})
	if len(readResp.Lines) < 5 {
		t.Fatalf("expected >=5 lines, got %d", len(readResp.Lines))
	}
	if len(readResp.LineSpans) != len(readResp.Lines) {
		t.Fatalf("expected lineSpans len %d == lines len %d", len(readResp.LineSpans), len(readResp.Lines))
	}
	if !strings.Contains(readResp.Lines[2], "中文注释") {
		t.Fatalf("expected UTF-8 comment line, got %q", readResp.Lines[2])
	}
	searchResp := callTestRPC[daemon.GUIFilesSearchResponse](t, mgr, daemon.ActionGUIFilesSearch, daemon.GUIFilesSearchRequest{Query: "main"})
	if len(searchResp.Files) != 1 || searchResp.Files[0] != "main.go" {
		t.Fatalf("unexpected search response: %+v", searchResp)
	}

	// 4. Group set pane
	gpResp := callTestRPC[daemon.MuxOKResponse](t, mgr, daemon.ActionGUIGroupSetPane, daemon.GUIGroupSetPaneRequest{GroupID: "grp_demo", Open: true})
	if !gpResp.OK || gpResp.PaneUID == "" {
		t.Fatalf("unexpected group.set_pane response: %+v", gpResp)
	}
	snap := callTestRPC[daemon.GUISnapshotResponse](t, mgr, daemon.ActionGUISnapshot, nil)
	foundGroup := false
	for _, tab := range snap.Workspaces[0].Tabs {
		for _, p := range tab.Panes {
			if p.UID == gpResp.PaneUID && p.Kind == "group" && p.GroupID == "grp_demo" {
				foundGroup = true
			}
		}
	}
	if !foundGroup {
		t.Fatal("expected opened group pane with groupId=grp_demo in gui.snapshot")
	}
}

func TestGUIPhase2GitWorkbenchOps(t *testing.T) {
	dir := initTempGitRepo(t)
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        dir,
		Config:      config.Default(),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	// 1. Diff snapshot exposes gitFiles alongside review files
	diffSnap := callTestRPC[daemon.GUIDiffSnapshotResponse](t, mgr, daemon.ActionGUIDiffSnapshot, daemon.GUIDiffSnapshotRequest{Refresh: true})
	if len(diffSnap.GitFiles) != 1 || diffSnap.GitFiles[0].Path != "main.go" || !diffSnap.GitFiles[0].Unstaged {
		t.Fatalf("expected 1 unstaged gitFile main.go, got %+v", diffSnap.GitFiles)
	}
	if !diffSnap.Files[0].GitUnstaged || diffSnap.Files[0].GitStaged {
		t.Fatalf("expected review file gitUnstaged=true gitStaged=false, got %+v", diffSnap.Files[0])
	}

	// 2. Accept file in review, verify gitFiles still shows main.go and file_diff works
	callTestRPC[daemon.GUIDiffSnapshotResponse](t, mgr, daemon.ActionGUIDiffAction, daemon.GUIDiffActionRequest{
		Op:          "accept_file",
		AbsPath:     diffSnap.Files[0].AbsPath,
		ExpectedRev: diffSnap.Files[0].Rev,
	})
	afterAcc := callTestRPC[daemon.GUIDiffSnapshotResponse](t, mgr, daemon.ActionGUIDiffSnapshot, daemon.GUIDiffSnapshotRequest{Refresh: false})
	if len(afterAcc.Files) != 0 || len(afterAcc.GitFiles) != 1 {
		t.Fatalf("expected 0 review files and 1 gitFile after accept, got files=%d gitFiles=%d", len(afterAcc.Files), len(afterAcc.GitFiles))
	}
	fileDiff := callTestRPC[daemon.GUIGitResponse](t, mgr, daemon.ActionGUIGit, daemon.GUIGitRequest{
		Op:   "file_diff",
		Path: "main.go",
	})
	if fileDiff.CommitDiff == nil || len(fileDiff.CommitDiff.Hunks) == 0 {
		t.Fatalf("expected file_diff hunks for main.go, got %+v", fileDiff.CommitDiff)
	}

	// 3. Path traversal rejection
	if _, err := mgr.HandleControlRPC(context.Background(), daemon.ActionGUIGit, mustMarshalJSON(t, daemon.GUIGitRequest{
		Op:   "file_diff",
		Path: "../secret",
	})); err == nil {
		t.Fatal("expected path traversal error for ../secret")
	}

	// 4. Stage / unstage / stage_all / commit
	st := callTestRPC[daemon.GUIGitResponse](t, mgr, daemon.ActionGUIGit, daemon.GUIGitRequest{
		Op:   "stage_file",
		Path: "main.go",
	})
	if len(st.GitFiles) != 1 || !st.GitFiles[0].Staged {
		t.Fatalf("expected staged main.go, got %+v", st.GitFiles)
	}
	un := callTestRPC[daemon.GUIGitResponse](t, mgr, daemon.ActionGUIGit, daemon.GUIGitRequest{
		Op:   "unstage_file",
		Path: "main.go",
	})
	if len(un.GitFiles) != 1 || un.GitFiles[0].Staged {
		t.Fatalf("expected unstaged main.go, got %+v", un.GitFiles)
	}
	allStaged := callTestRPC[daemon.GUIGitResponse](t, mgr, daemon.ActionGUIGit, daemon.GUIGitRequest{Op: "stage_all"})
	if len(allStaged.GitFiles) != 1 || !allStaged.GitFiles[0].Staged {
		t.Fatalf("expected stage_all to stage main.go, got %+v", allStaged.GitFiles)
	}
	// Staged file_diff compares HEAD vs INDEX
	stagedDiff := callTestRPC[daemon.GUIGitResponse](t, mgr, daemon.ActionGUIGit, daemon.GUIGitRequest{
		Op:     "file_diff",
		Path:   "main.go",
		Staged: true,
	})
	if stagedDiff.CommitDiff == nil || stagedDiff.CommitDiff.OldLabel != "HEAD" || stagedDiff.CommitDiff.NewLabel != "INDEX" || len(stagedDiff.CommitDiff.Hunks) == 0 {
		t.Fatalf("expected staged file_diff HEAD->INDEX with hunks, got %+v", stagedDiff.CommitDiff)
	}
	// Reject invalid commit hashes in commit_diff
	for _, badHash := range []string{"HEAD..main", "-p"} {
		if _, err := mgr.HandleControlRPC(context.Background(), daemon.ActionGUIGit, mustMarshalJSON(t, daemon.GUIGitRequest{
			Op:   "commit_diff",
			Hash: badHash,
			Path: "main.go",
		})); err == nil {
			t.Fatalf("expected invalid commit hash error for %q", badHash)
		}
	}
	// Reject symlink escape in file_diff
	outsideFile := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("secret"), 0644); err == nil {
		linkPath := filepath.Join(dir, "escape_link.txt")
		if err := os.Symlink(outsideFile, linkPath); err == nil {
			if _, err := mgr.HandleControlRPC(context.Background(), daemon.ActionGUIGit, mustMarshalJSON(t, daemon.GUIGitRequest{
				Op:   "file_diff",
				Path: "escape_link.txt",
			})); err == nil {
				t.Fatal("expected symlink rejection in file_diff")
			}
			_ = os.Remove(linkPath)
		}
	}
	committed := callTestRPC[daemon.GUIGitResponse](t, mgr, daemon.ActionGUIGit, daemon.GUIGitRequest{
		Op:      "commit",
		Message: "update greeting",
	})
	if len(committed.GitFiles) != 0 {
		t.Fatalf("expected clean working tree after commit, got %+v", committed.GitFiles)
	}

	// Clean gitFiles marshals as [] not null
	cleanRaw, err := mgr.HandleControlRPC(context.Background(), daemon.ActionGUIDiffSnapshot, nil)
	if err != nil {
		t.Fatal(err)
	}
	var cleanMap map[string]json.RawMessage
	if err := json.Unmarshal(cleanRaw, &cleanMap); err != nil {
		t.Fatal(err)
	}
	if string(cleanMap["gitFiles"]) != "[]" {
		t.Fatalf("expected gitFiles:[], got %q", string(cleanMap["gitFiles"]))
	}

	// 5. Log includes changed files & commit_diff returns hunks with word spans
	logResp := callTestRPC[daemon.GUIGitResponse](t, mgr, daemon.ActionGUIGit, daemon.GUIGitRequest{Op: "log", Limit: 5})
	if len(logResp.Commits) < 2 || len(logResp.Commits[0].Files) != 1 || logResp.Commits[0].Files[0].Path != "main.go" {
		t.Fatalf("expected commit log with Files, got %+v", logResp.Commits)
	}
	cd := callTestRPC[daemon.GUIGitResponse](t, mgr, daemon.ActionGUIGit, daemon.GUIGitRequest{
		Op:     "commit_diff",
		Hash:   logResp.Commits[0].Hash,
		Path:   "main.go",
		Status: "M",
	})
	if cd.CommitDiff == nil || len(cd.CommitDiff.Hunks) == 0 || cd.CommitDiff.Added == 0 {
		t.Fatalf("expected commit_diff hunks with additions, got %+v", cd.CommitDiff)
	}

	// 6. Create, switch back, and delete branch
	brCreate := callTestRPC[daemon.GUIGitResponse](t, mgr, daemon.ActionGUIGit, daemon.GUIGitRequest{
		Op:       "create_branch",
		Branch:   "feat/ui-test",
		SwitchTo: true,
	})
	if brCreate.Branch != "feat/ui-test" {
		t.Fatalf("expected branch feat/ui-test, got %q", brCreate.Branch)
	}
	callTestRPC[daemon.GUIGitResponse](t, mgr, daemon.ActionGUIGit, daemon.GUIGitRequest{
		Op:     "switch_branch",
		Branch: "main",
	})
	callTestRPC[daemon.GUIGitResponse](t, mgr, daemon.ActionGUIGit, daemon.GUIGitRequest{
		Op:     "delete_branch",
		Branch: "feat/ui-test",
	})
	branches := callTestRPC[daemon.GUIGitResponse](t, mgr, daemon.ActionGUIGit, daemon.GUIGitRequest{Op: "branches"})
	for _, b := range branches.Branches {
		if b.Name == "feat/ui-test" {
			t.Fatal("expected feat/ui-test to be deleted")
		}
	}
}

func mustMarshalJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
