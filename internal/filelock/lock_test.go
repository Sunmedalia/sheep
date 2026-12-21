package filelock

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
)

func TestAcquireMultiProcessCounter(t *testing.T) {
	if os.Getenv("DODO_FILELOCK_HELPER") == "1" {
		target := os.Getenv("DODO_FILELOCK_TARGET")
		iters, _ := strconv.Atoi(os.Getenv("DODO_FILELOCK_ITERS"))
		for i := 0; i < iters; i++ {
			unlock, err := Acquire(target)
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(2)
			}
			raw, _ := os.ReadFile(target)
			n, _ := strconv.Atoi(strings.TrimSpace(string(raw)))
			if err := os.WriteFile(target, []byte(strconv.Itoa(n+1)), 0o600); err != nil {
				unlock()
				fmt.Fprintln(os.Stderr, err)
				os.Exit(3)
			}
			unlock()
		}
		os.Exit(0)
	}

	dir := t.TempDir()
	target := filepath.Join(dir, "counter.txt")
	if err := os.WriteFile(target, []byte("0"), 0o600); err != nil {
		t.Fatal(err)
	}

	const procs = 4
	const iters = 25
	var wg sync.WaitGroup
	errCh := make(chan error, procs)
	for p := 0; p < procs; p++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cmd := exec.Command(os.Args[0], "-test.run=^TestAcquireMultiProcessCounter$")
			cmd.Env = append(os.Environ(),
				"DODO_FILELOCK_HELPER=1",
				"DODO_FILELOCK_TARGET="+target,
				"DODO_FILELOCK_ITERS="+strconv.Itoa(iters),
			)
			if out, err := cmd.CombinedOutput(); err != nil {
				errCh <- fmt.Errorf("%v: %s", err, string(out))
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	got, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	if want := procs * iters; got != want {
		t.Fatalf("counter = %d, want %d (lost updates under cross-process lock)", got, want)
	}
}

func TestResolveTargetFollowsSymlinkAndEmptyFails(t *testing.T) {
	if _, err := Acquire(""); err == nil {
		t.Fatal("expected error for empty path")
	}
	dir := t.TempDir()
	realFile := filepath.Join(dir, "real.json")
	if err := os.WriteFile(realFile, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.json")
	if err := os.Symlink(realFile, link); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	got := ResolveTarget(link)
	want, _ := filepath.EvalSymlinks(realFile)
	if got != want {
		t.Fatalf("ResolveTarget(%q) = %q, want %q", link, got, want)
	}
}

func TestResolveTargetPreservesDanglingSymlink(t *testing.T) {
	dir := t.TempDir()
	dotfilesDir := filepath.Join(dir, "dotfiles")
	if err := os.MkdirAll(dotfilesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	missingTarget := filepath.Join(dotfilesDir, "config.jsonc")
	link := filepath.Join(dir, "config.jsonc")
	if err := os.Symlink(missingTarget, link); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	got := ResolveTarget(link)
	realDotfiles, _ := filepath.EvalSymlinks(dotfilesDir)
	want := filepath.Join(realDotfiles, "config.jsonc")
	if got != want {
		t.Fatalf("ResolveTarget(dangling %q) = %q, want %q", link, got, want)
	}
}
