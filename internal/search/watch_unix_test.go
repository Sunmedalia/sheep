//go:build darwin || linux || freebsd || openbsd || netbsd

package search

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func countOpenFDs(t *testing.T) int {
	t.Helper()
	if f, err := os.Open("/dev/fd"); err == nil {
		names, rerr := f.Readdirnames(-1)
		_ = f.Close()
		if rerr == nil && len(names) > 0 {
			return len(names)
		}
	}
	// Fallback when /dev/fd is restricted: probe open descriptors directly via fcntl(F_GETFD).
	n := 0
	for fd := 0; fd < 4096; fd++ {
		if _, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0); err == nil {
			n++
		}
	}
	return n
}

func TestUnixDirWatcherCachesAndInvalidatesTreeAndContent(t *testing.T) {
	root := t.TempDir()
	f1 := filepath.Join(root, "alpha.go")
	if err := os.WriteFile(f1, []byte("package demo\nfunc Alpha() {}\n"), 0644); err != nil {
		t.Fatal(err)
	}

	cache := NewWorkspaceCacheWithCapacity(true, 4*1024*1024)
	defer cache.Close()

	if !cache.HasActiveWatcher(root) {
		t.Fatal("expected active Unix fsnotify dirWatcher on temp repo")
	}

	var builds atomic.Int32
	buildFn := func(_ context.Context, dir string) ([]string, error) {
		builds.Add(1)
		entries, err := os.ReadDir(dir)
		if err != nil {
			return nil, err
		}
		var out []string
		for _, e := range entries {
			if !e.IsDir() {
				out = append(out, filepath.Join(dir, e.Name()))
			}
		}
		return out, nil
	}

	files1, err := cache.GetOrBuildTree(context.Background(), root, false, buildFn)
	if err != nil || len(files1) != 1 || builds.Load() != 1 {
		t.Fatalf("first tree build mismatch: files=%v err=%v builds=%d", files1, err, builds.Load())
	}
	files2, err := cache.GetOrBuildTree(context.Background(), root, false, buildFn)
	if err != nil || len(files2) != 1 || builds.Load() != 1 {
		t.Fatalf("expected warm tree cache hit: files=%v err=%v builds=%d", files2, err, builds.Load())
	}

	// Create a new file on disk without calling cache.InvalidatePath explicitly;
	// fsnotify watcher must invalidate tree automatically.
	f2 := filepath.Join(root, "beta.go")
	if err := os.WriteFile(f2, []byte("package demo\nfunc Beta() {}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		got, err := cache.GetOrBuildTree(context.Background(), root, false, buildFn)
		if err == nil && len(got) == 2 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	files3, err := cache.GetOrBuildTree(context.Background(), root, false, buildFn)
	if err != nil || len(files3) != 2 {
		t.Fatalf("expected watcher invalidation to expose beta.go, got files=%v err=%v", files3, err)
	}
}

func TestUnixDirWatcherDegradesSafelyAboveMaxDirs(t *testing.T) {
	unixWatchMaxDirsForTest.Store(2)
	defer unixWatchMaxDirsForTest.Store(0)

	root := t.TempDir()
	for _, sub := range []string{"d1", "d2", "d3"} {
		if err := os.MkdirAll(filepath.Join(root, sub), 0755); err != nil {
			t.Fatal(err)
		}
	}

	cache := NewWorkspaceCacheWithCapacity(true, 4*1024*1024)
	defer cache.Close()

	// Exceeding maxDirs must refuse partial watching rather than serving stale hits.
	if cache.HasActiveWatcher(root) {
		t.Fatal("expected watcher to fail closed when directory count exceeds maxDirs")
	}
}

func TestUnixDirWatcherKqueueFDBudgetAndRelease(t *testing.T) {
	if !isKqueuePlatform() {
		t.Skip("kqueue FD budget applies only to darwin/BSD platforms")
	}
	baseline := kqueueWatchFDsUsed.Load()
	unixWatchMaxKqueueFDsForTest.Store(int32(baseline + 5))
	defer unixWatchMaxKqueueFDsForTest.Store(0)

	bigRoot := t.TempDir()
	for i := 0; i < 6; i++ {
		if err := os.WriteFile(filepath.Join(bigRoot, fmt.Sprintf("f%d.go", i)), []byte("package p\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	smallRoot := t.TempDir()
	for i := 0; i < 2; i++ {
		if err := os.WriteFile(filepath.Join(smallRoot, fmt.Sprintf("s%d.go", i)), []byte("package p\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}

	cache := NewWorkspaceCacheWithCapacity(true, 4*1024*1024)
	// bigRoot requires 1 dir + 6 files = 7 FDs > 5 budget: must fail closed and leak 0 FDs.
	if cache.HasActiveWatcher(bigRoot) {
		cache.Close()
		t.Fatal("expected kqueue watcher to fail closed when FD budget would be exceeded")
	}
	if got := kqueueWatchFDsUsed.Load(); got != baseline {
		cache.Close()
		t.Fatalf("kqueue FD leak after fail-closed pre-check: got %d, want %d", got, baseline)
	}

	// smallRoot requires 1 dir + 2 files = 3 FDs <= 5 budget: must succeed and account FDs.
	if !cache.HasActiveWatcher(smallRoot) {
		cache.Close()
		t.Fatal("expected kqueue watcher to activate within FD budget")
	}
	if got := kqueueWatchFDsUsed.Load(); got < baseline+3 {
		cache.Close()
		t.Fatalf("expected kqueue FD counter >= %d, got %d", baseline+3, got)
	}
	cache.Close()
	if got := kqueueWatchFDsUsed.Load(); got != baseline {
		t.Fatalf("kqueue FD leak after cache.Close(): got %d, want %d", got, baseline)
	}

	// Verify real OS-level kernel O_EVTONLY FDs are closed across repeated watch/close cycles
	// (guards against the upstream fsnotify@v1.9.0 kqueue.Close() FD-leak bug).
	unixWatchMaxKqueueFDsForTest.Store(0)
	osBaseline := countOpenFDs(t)
	cycleRoot := t.TempDir()
	subDir := filepath.Join(cycleRoot, "nested")
	if err := os.MkdirAll(subDir, 0755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 12; i++ {
		dir := cycleRoot
		if i%2 == 0 {
			dir = subDir
		}
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("file_%d.go", i)), []byte("package p\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	// 4 cycles * >=14 O_EVTONLY FDs/cycle = 56+ FDs; any leak will exceed osBaseline+3.
	for cycle := 0; cycle < 4; cycle++ {
		c := NewWorkspaceCacheWithCapacity(true, 4*1024*1024)
		if !c.HasActiveWatcher(cycleRoot) {
			c.Close()
			t.Fatalf("cycle %d: expected active kqueue watcher", cycle)
		}
		if cycle == 0 {
			activeFDs := countOpenFDs(t)
			if activeFDs < osBaseline+10 {
				c.Close()
				t.Fatalf("expected active kqueue watcher to open >=10 OS FDs (baseline=%d active=%d)", osBaseline, activeFDs)
			}
		}
		c.Close()
	}
	deadline := time.Now().Add(1 * time.Second)
	afterCount := 0
	for time.Now().Before(deadline) {
		afterCount = countOpenFDs(t)
		if afterCount <= osBaseline+2 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if afterCount > osBaseline+2 {
		t.Fatalf("real OS kqueue FD leak after 4 open/close cycles: before=%d after=%d", osBaseline, afterCount)
	}
}

func TestUnixDirWatcherLoadsNestedGitignoreOnCreate(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "root.go"), []byte("package p\n"), 0644); err != nil {
		t.Fatal(err)
	}
	cache := NewWorkspaceCacheWithCapacity(true, 4*1024*1024)
	defer cache.Close()
	if !cache.HasActiveWatcher(root) {
		t.Fatal("expected active watcher")
	}

	// Dynamically create a subdirectory with its own nested .gitignore and an ignored build dir.
	sub := filepath.Join(root, "pkg")
	if err := os.MkdirAll(sub, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, ".gitignore"), []byte("ignored_out/\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(sub, "ignored_out"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "ignored_out", "gen.go"), []byte("package gen\n"), 0644); err != nil {
		t.Fatal(err)
	}
	keepFile := filepath.Join(sub, "keep.go")
	if err := os.WriteFile(keepFile, []byte("package pkg\n// v1\n"), 0644); err != nil {
		t.Fatal(err)
	}

	// Give fsnotify time to attach sub/ and load its nested .gitignore.
	time.Sleep(150 * time.Millisecond)

	// Verify keep.go edits invalidate cached reads properly while ignored_out stays unwatched.
	r1, err := cache.ReadForSearch(keepFile)
	if err != nil || r1.Kind != SearchReadBytes || string(r1.Data) != "package pkg\n// v1\n" {
		t.Fatalf("initial ReadForSearch mismatch: res=%+v err=%v", r1, err)
	}
	if err := os.WriteFile(keepFile, []byte("package pkg\n// v2\n"), 0644); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	var r2 SearchReadResult
	for time.Now().Before(deadline) {
		r2, _ = cache.ReadForSearch(keepFile)
		if r2.Kind == SearchReadBytes && string(r2.Data) == "package pkg\n// v2\n" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if r2.Kind != SearchReadBytes || string(r2.Data) != "package pkg\n// v2\n" {
		t.Fatalf("expected watcher invalidation on sub/keep.go, got %+v", r2)
	}
}

func TestWorkspaceCacheInvalGenBlocksStaleColdMissInsert(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "race.go")
	if err := os.WriteFile(file, []byte("v0"), 0644); err != nil {
		t.Fatal(err)
	}
	cache := NewWorkspaceCacheWithCapacity(true, 4*1024*1024)
	defer cache.Close()
	if !cache.HasActiveWatcher(root) {
		t.Fatal("expected active watcher")
	}

	// Concurrent writes + explicit InvalidatePath racing with ReadForSearch must never
	// poison the zero-stat fast path with stale content once writes settle.
	var wg sync.WaitGroup
	stop := make(chan struct{})
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
					_, _ = cache.ReadForSearch(file)
				}
			}
		}()
	}
	for i := 1; i <= 40; i++ {
		if err := os.WriteFile(file, []byte(fmt.Sprintf("v%d", i)), 0644); err != nil {
			t.Fatal(err)
		}
		cache.InvalidatePath(file, false)
	}
	close(stop)
	wg.Wait()

	// Final write + InvalidatePath: cached fast path must strictly serve "final".
	if err := os.WriteFile(file, []byte("final"), 0644); err != nil {
		t.Fatal(err)
	}
	cache.InvalidatePath(file, false)
	got, err := cache.ReadForSearch(file)
	if err != nil || got.Kind != SearchReadBytes || string(got.Data) != "final" {
		t.Fatalf("expected final content after concurrent invalidation, got res=%+v err=%v", got, err)
	}
}

func TestParseInotifyMaxUserWatches(t *testing.T) {
	cases := []struct {
		in   string
		want int
	}{
		{"8192\n", 8192},
		{"  65536 \n", 65536},
		{"", 0},
		{"abc\n", 0},
		{"-1\n", 0},
		{"999999999999999999\n", 1 << 28},
	}
	for _, tc := range cases {
		if got := parseInotifyMaxUserWatches(tc.in); got != tc.want {
			t.Errorf("parseInotifyMaxUserWatches(%q) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

func TestWorkspaceCacheSubdirReusesAncestorWatcher(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	subs := make([]string, 0, maxWatchedRoots+2)
	files := make([]string, 0, maxWatchedRoots+2)
	for i := 0; i < maxWatchedRoots+2; i++ {
		sub := filepath.Join(root, fmt.Sprintf("pkg%d", i))
		if err := os.MkdirAll(sub, 0o755); err != nil {
			t.Fatal(err)
		}
		f := filepath.Join(sub, "a.go")
		if err := os.WriteFile(f, []byte("package p\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		subs = append(subs, sub)
		files = append(files, f)
	}
	cache := NewWorkspaceCacheWithCapacity(true, 4*1024*1024)
	defer cache.Close()
	if !cache.HasActiveWatcher(root) {
		t.Skip("OS watcher unavailable")
	}
	for i, sub := range subs {
		f := files[i]
		got, err := cache.GetOrBuildTree(context.Background(), sub, true, func(context.Context, string) ([]string, error) {
			return []string{f}, nil
		})
		if err != nil || len(got) != 1 || got[0] != f {
			t.Fatalf("subdir %d tree = (%v, %v)", i, got, err)
		}
	}
	cache.watchMu.RLock()
	watcherCount := len(cache.watchers)
	cache.watchMu.RUnlock()
	if watcherCount != 1 {
		t.Fatalf("expected subdirs to reuse root watcher without eviction, got %d watchers", watcherCount)
	}
}

func TestWorkspaceCacheSubdirSkipsGitignoredAncestorWatcher(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte("build/\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	buildDir := filepath.Join(root, "build")
	if err := os.MkdirAll(buildDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cache := NewWorkspaceCacheWithCapacity(true, 4*1024*1024)
	defer cache.Close()
	if !cache.HasActiveWatcher(root) {
		t.Skip("OS watcher unavailable")
	}
	f := filepath.Join(buildDir, "gen.go")
	if err := os.WriteFile(f, []byte("package gen\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := cache.GetOrBuildTree(context.Background(), buildDir, true, func(context.Context, string) ([]string, error) {
		return []string{f}, nil
	})
	if err != nil || len(got) != 1 || got[0] != f {
		t.Fatalf("gitignored subdir tree = (%v, %v)", got, err)
	}
	cache.watchMu.RLock()
	var rootWatcher, buildWatcher dirWatcher
	for _, wr := range cache.watchers {
		switch wr.root {
		case root:
			rootWatcher = wr.watcher
		case buildDir:
			buildWatcher = wr.watcher
		}
	}
	watcherCount := len(cache.watchers)
	cache.watchMu.RUnlock()
	if rootWatcher == nil || buildWatcher == nil || rootWatcher == buildWatcher || watcherCount != 2 {
		t.Fatalf("expected dedicated watcher for gitignored subdir, got count=%d sameWatcher=%v", watcherCount, rootWatcher != nil && rootWatcher == buildWatcher)
	}
}
