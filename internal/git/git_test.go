package git

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestGitLifecycle(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	for _, args := range [][]string{{"init", "-q"}, {"config", "user.name", "Dodo Test"}, {"config", "user.email", "test@example.invalid"}, {"config", "commit.gpgsign", "false"}} {
		if _, e := Run(ctx, dir, args...); e != nil {
			t.Fatal(e)
		}
	}
	name := "space 中文.txt"
	os.WriteFile(filepath.Join(dir, name), []byte("hello\n"), 0644)
	s, e := ReadStatus(ctx, dir)
	if e != nil || s.Branch == "" || len(s.Files) != 1 || s.Files[0].Path != name {
		t.Fatal(s, e)
	}
	diff, e := Diff(ctx, s.Root, s.Files[0], false)
	if e != nil || !strings.Contains(diff, "+hello") {
		t.Fatal(diff, e)
	}
	if e = Stage(ctx, dir, name); e != nil {
		t.Fatal(e)
	}
	if e = Unstage(ctx, dir, name); e != nil {
		t.Fatal("unborn unstage", e)
	}
	Stage(ctx, dir, name)
	if Commit(ctx, dir, "") == nil {
		t.Fatal("empty message")
	}
	if e = Commit(ctx, dir, "initial"); e != nil {
		t.Fatal(e)
	}
	s, e = ReadStatus(ctx, dir)
	if e != nil || len(s.Files) != 0 {
		t.Fatal(s, e)
	}
	os.WriteFile(filepath.Join(dir, name), []byte("changed\n"), 0644)
	Stage(ctx, dir, name)
	s, _ = ReadStatus(ctx, dir)
	diff, e = Diff(ctx, dir, s.Files[0], true)
	if e != nil || !strings.Contains(diff, "+changed") {
		t.Fatal(diff, e)
	}
	if e = Unstage(ctx, dir, name); e != nil {
		t.Fatal(e)
	}
	if Commit(ctx, dir, "no staged changes") == nil {
		t.Fatal("committed unstaged changes")
	}
	newName := "renamed\n中文.txt"
	if runtime.GOOS == "windows" {
		newName = "renamed 中文.txt"
	}
	if err := os.Rename(filepath.Join(dir, name), filepath.Join(dir, newName)); err != nil {
		t.Fatal(err)
	}
	Run(ctx, dir, "add", "-A")
	s, e = ReadStatus(ctx, dir)
	if e != nil {
		t.Fatal(e)
	}
	found := false
	for _, f := range s.Files {
		if f.Path == newName {
			found = true
		}
	}
	if !found {
		t.Fatal("NUL parsing lost special path", s.Files)
	}
}

// Changing any single field, or nil versus empty files, must make Equal
// disagree, exactly as reflect.DeepEqual does.
func TestEqualCoversEveryField(t *testing.T) {
	check := func(base any, equal func(a, b any) bool) {
		t.Helper()
		v := reflect.ValueOf(base)
		if !equal(base, base) {
			t.Fatal("value differs from itself")
		}
		for i := range v.NumField() {
			changed := reflect.New(v.Type()).Elem()
			changed.Set(v)
			f := changed.Field(i)
			switch f.Kind() {
			case reflect.String:
				f.SetString(f.String() + "x")
			case reflect.Int:
				f.SetInt(f.Int() + 1)
			case reflect.Bool:
				f.SetBool(!f.Bool())
			case reflect.Slice:
				f.Set(reflect.MakeSlice(f.Type(), 0, 0)) // nil versus empty
			default:
				t.Fatal("unhandled field kind", v.Type().Field(i).Name)
			}
			if equal(base, changed.Interface()) || reflect.DeepEqual(base, changed.Interface()) {
				t.Fatal("Equal ignores field", v.Type().Field(i).Name)
			}
		}
	}
	check(Status{}, func(a, b any) bool { return a.(Status).Equal(b.(Status)) })
	check(Revision{}, func(a, b any) bool { return a.(Revision).Equal(b.(Revision)) })
	files := []File{{Path: "a", Index: "M"}}
	if !(Status{Files: files}).Equal(Status{Files: []File{{Path: "a", Index: "M"}}}) || (Status{Files: files}).Equal(Status{Files: []File{{Path: "a", Index: "A"}}}) {
		t.Fatal("file list comparison")
	}
}

// The cached work tree root must follow repositories created, nested or
// removed after the first status read.
func TestReadStatusFollowsRepositoryChanges(t *testing.T) {
	ctx := context.Background()
	outer := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(outer); err == nil {
		outer = resolved
	}
	inner := filepath.Join(outer, "ws", "deep")
	if err := os.MkdirAll(inner, 0755); err != nil {
		t.Fatal(err)
	}
	same := func(a, b string) bool { return filepath.Clean(filepath.FromSlash(a)) == filepath.Clean(b) }
	if _, err := ReadStatus(ctx, inner); err == nil {
		t.Skip("temporary directory is inside a Git repository")
	}
	if _, err := Run(ctx, outer, "init", "-q"); err != nil {
		t.Fatal(err)
	}
	for range 2 { // the second read is served from the cache
		if s, err := ReadStatus(ctx, inner); err != nil || !same(s.Root, outer) {
			t.Fatal("outer repository", s.Root, err)
		}
	}
	ws := filepath.Join(outer, "ws")
	if _, err := Run(ctx, ws, "init", "-q"); err != nil {
		t.Fatal(err)
	}
	if s, err := ReadStatus(ctx, inner); err != nil || !same(s.Root, ws) {
		t.Fatal("nested repository not noticed", s.Root, err)
	}
	if err := os.RemoveAll(filepath.Join(ws, ".git")); err != nil {
		t.Fatal(err)
	}
	if s, err := ReadStatus(ctx, inner); err != nil || !same(s.Root, outer) {
		t.Fatal("removed repository still used", s.Root, err)
	}
	if err := os.RemoveAll(filepath.Join(outer, ".git")); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadStatus(ctx, inner); err == nil {
		t.Fatal("status succeeded outside any repository")
	}
}

func TestSlowRepoStatusPreservesPerFileUntrackedEntriesAndAvoidsFlapping(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	if _, err := Run(ctx, dir, "init", "-q"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "new"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"one.txt", "two.txt"} {
		if err := os.WriteFile(filepath.Join(dir, "new", name), []byte("content\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}

	initial, err := ReadStatus(ctx, dir)
	if err != nil || len(initial.Files) != 2 {
		t.Fatalf("initial=%+v err=%v", initial.Files, err)
	}

	// Marking the repo slow must NOT collapse untracked directories into "new/"
	// or break per-file Compare/Diff.
	markRepoSpeed(initial.Root, slowStatusThreshold)
	if !IsSlowRepo(initial.Root) {
		t.Fatal("expected IsSlowRepo true after slow status")
	}
	slow, err := ReadStatus(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(slow.Files) != 2 {
		t.Fatalf("per-file status rows collapsed on slow repo: %+v", slow.Files)
	}
	for _, f := range slow.Files {
		if strings.HasSuffix(f.Path, "/") {
			t.Fatalf("unexpected directory entry in ReadStatus: %q", f.Path)
		}
		if _, err := Compare(ctx, slow.Root, f, false); err != nil {
			t.Fatalf("visible status entry %q cannot be diffed: %v", f.Path, err)
		}
	}

	// Non-full fast timings must never clear slow status, and full recovery
	// requires consecutive fast runs to prevent flapping.
	markRepoSpeed(initial.Root, slowStatusThreshold)
	recordRepoSpeed(initial.Root, time.Millisecond, false)
	recordRepoSpeed(initial.Root, time.Millisecond, false)
	if !IsSlowRepo(initial.Root) {
		t.Fatal("non-full fast timings cleared slow repo state")
	}
	recordRepoSpeed(initial.Root, time.Millisecond, true)
	if !IsSlowRepo(initial.Root) {
		t.Fatal("single fast full run cleared slow repo state too eagerly")
	}
	recordRepoSpeed(initial.Root, time.Millisecond, true)
	if IsSlowRepo(initial.Root) {
		t.Fatal("expected consecutive fast full runs to recover slow repo state")
	}
}

func TestCommitAmendDiscardFileAndLogLimit(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"config", "user.name", "Dodo"}, {"config", "user.email", "dodo@example.invalid"}, {"config", "commit.gpgsign", "false"}} {
		if _, err := Run(ctx, dir, args...); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("v1\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := Stage(ctx, dir, "a.txt"); err != nil {
		t.Fatal(err)
	}
	if err := CommitWithOptions(ctx, dir, "first", false); err != nil {
		t.Fatal(err)
	}
	if err := CommitWithOptions(ctx, dir, "first amended", true); err != nil {
		t.Fatal(err)
	}
	revs, err := LogLimit(ctx, dir, "", 10)
	if err != nil || len(revs) != 1 || revs[0].Subject != "first amended" || revs[0].Date == "" || !strings.Contains(revs[0].Refs, "main") {
		t.Fatalf("unexpected revs: %+v err=%v", revs, err)
	}

	// Discard tracked modification
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("dirty\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := DiscardFile(ctx, dir, File{Path: "a.txt", Index: " ", Worktree: "M"}); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(filepath.Join(dir, "a.txt"))
	if string(got) != "v1\n" {
		t.Fatalf("tracked file not restored: %q", string(got))
	}

	// Discard untracked file
	if err := os.WriteFile(filepath.Join(dir, "temp.txt"), []byte("tmp\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := DiscardFile(ctx, dir, File{Path: "temp.txt", Index: "?", Worktree: "?"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "temp.txt")); !os.IsNotExist(err) {
		t.Fatalf("untracked file not removed: %v", err)
	}

	// Reject path escape
	if err := DiscardFile(ctx, dir, File{Path: "../escape.txt", Index: "?", Worktree: "?"}); err == nil {
		t.Fatal("expected path escape error")
	}

	// Reject symlinked directory escape (Unix)
	if runtime.GOOS != "windows" {
		outside := t.TempDir()
		secret := filepath.Join(outside, "secret.txt")
		if err := os.WriteFile(secret, []byte("keep"), 0644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(dir, "extlink")); err == nil {
			if err := DiscardFile(ctx, dir, File{Path: "extlink/secret.txt", Index: "?", Worktree: "?"}); err == nil {
				t.Fatal("expected symlink directory escape error")
			}
			if _, err := os.Stat(secret); err != nil {
				t.Fatalf("external file was deleted through symlink: %v", err)
			}
		}
	}

	// Remote resolution: none -> error, custom -> custom, origin+custom -> origin
	if _, err := defaultPushRemote(ctx, dir); err == nil {
		t.Fatal("expected error when no remotes exist")
	}
	if _, err := Run(ctx, dir, "remote", "add", "upstream", "https://example.invalid/u.git"); err != nil {
		t.Fatal(err)
	}
	if r, err := defaultPushRemote(ctx, dir); err != nil || r != "upstream" {
		t.Fatalf("expected upstream fallback, got %q err=%v", r, err)
	}
	if _, err := Run(ctx, dir, "remote", "add", "origin", "https://example.invalid/o.git"); err != nil {
		t.Fatal(err)
	}
	if r, err := defaultPushRemote(ctx, dir); err != nil || r != "origin" {
		t.Fatalf("expected origin preference, got %q err=%v", r, err)
	}
}

func TestReadHeadBranchRepoSubdirWorktreeAndDetached(t *testing.T) {
	ctx := context.Background()
	nonGit := t.TempDir()
	if b, ok := ReadHeadBranch(nonGit); ok || b != "" {
		t.Fatalf("expected non-git dir to return (\"\", false), got (%q, %v)", b, ok)
	}

	dir := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"config", "user.name", "Dodo"},
		{"config", "user.email", "dodo@example.invalid"},
		{"config", "commit.gpgsign", "false"},
	} {
		if _, err := Run(ctx, dir, args...); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hi\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := Stage(ctx, dir, "README.md"); err != nil {
		t.Fatal(err)
	}
	if err := Commit(ctx, dir, "init"); err != nil {
		t.Fatal(err)
	}

	// Normal repo root
	if b, ok := ReadHeadBranch(dir); !ok || b != "main" {
		t.Fatalf("root branch = (%q, %v), want (main, true)", b, ok)
	}

	// Subdirectory inside repo
	sub := filepath.Join(dir, "nested", "dir")
	if err := os.MkdirAll(sub, 0755); err != nil {
		t.Fatal(err)
	}
	if b, ok := ReadHeadBranch(sub); !ok || b != "main" {
		t.Fatalf("subdir branch = (%q, %v), want (main, true)", b, ok)
	}

	// Switch branch directly via git
	if _, err := Run(ctx, dir, "checkout", "-q", "-b", "feat/slash-branch"); err != nil {
		t.Fatal(err)
	}
	if b, ok := ReadHeadBranch(dir); !ok || b != "feat/slash-branch" {
		t.Fatalf("switched branch = (%q, %v), want (feat/slash-branch, true)", b, ok)
	}

	// Linked worktree (.git is a gitdir file)
	wtDir := filepath.Join(t.TempDir(), "wt1")
	if _, err := Run(ctx, dir, "worktree", "add", "-q", "-b", "wt/branch", wtDir); err != nil {
		t.Fatal(err)
	}
	if b, ok := ReadHeadBranch(wtDir); !ok || b != "wt/branch" {
		t.Fatalf("worktree branch = (%q, %v), want (wt/branch, true)", b, ok)
	}

	// Detached HEAD returns 7-char short SHA + full OID via ReadHeadRef
	if _, err := Run(ctx, dir, "checkout", "-q", "--detach", "HEAD"); err != nil {
		t.Fatal(err)
	}
	b, fullOID, ok := ReadHeadRef(dir)
	if !ok || len(b) != 7 || !isHexString(b) || len(fullOID) < 40 || !strings.HasPrefix(fullOID, b) {
		t.Fatalf("detached HEAD = (%q, %q, %v), want 7-char hex prefix of full OID", b, fullOID, ok)
	}

	// Reject flag-like stash refs and empty StashDrop ref
	if err := StashPop(ctx, dir, "--index"); err == nil {
		t.Fatal("expected StashPop to reject flag-like ref")
	}
	if err := StashDrop(ctx, dir, ""); err == nil {
		t.Fatal("expected StashDrop to reject empty ref")
	}
	if err := StashDrop(ctx, dir, "-q"); err == nil {
		t.Fatal("expected StashDrop to reject flag-like ref")
	}
}
