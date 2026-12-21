//go:build darwin || linux || freebsd || openbsd || netbsd

package search

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/fsnotify/fsnotify"
	"golang.org/x/sys/unix"
)

var (
	unixWatcherSeq atomic.Uint64
	// kqueueWatchFDsUsed tracks total O_EVTONLY file descriptors reserved by
	// all active kqueue watchers across the entire process so multi-workspace
	// watching can never exhaust RLIMIT_NOFILE.
	kqueueWatchFDsUsed atomic.Int64

	// Test overrides for deterministic fail-closed coverage.
	unixWatchMaxDirsForTest      atomic.Int32
	unixWatchMaxKqueueFDsForTest atomic.Int32
)

func isKqueuePlatform() bool {
	switch runtime.GOOS {
	case "darwin", "freebsd", "openbsd", "netbsd":
		return true
	default:
		return false
	}
}

func parseInotifyMaxUserWatches(data string) int {
	s := strings.TrimSpace(data)
	if s == "" {
		return 0
	}
	n := 0
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0
		}
		d := int(s[i] - '0')
		if n > (1<<28-d)/10 {
			return 1 << 28
		}
		n = n*10 + d
	}
	return n
}

func unixWatchMaxDirs() int {
	if ov := int(unixWatchMaxDirsForTest.Load()); ov > 0 {
		return ov
	}
	if isKqueuePlatform() {
		return 512
	}
	if runtime.GOOS == "linux" {
		if raw, err := os.ReadFile("/proc/sys/fs/inotify/max_user_watches"); err == nil {
			if sysMax := parseInotifyMaxUserWatches(string(raw)); sysMax > 0 {
				return min(4096, min(sysMax, max(256, sysMax/4)))
			}
		}
	}
	return 4096
}

// unixWatchMaxKqueueFDs returns the process-wide ceiling on O_EVTONLY file
// descriptors that kqueue watchers may consume. fsnotify's kqueue backend opens
// one FD per watched directory PLUS one FD per entry inside each watched
// directory, so we cap strictly at <= 1/6 of soft RLIMIT_NOFILE (max 1024).
func unixWatchMaxKqueueFDs() int64 {
	if ov := int64(unixWatchMaxKqueueFDsForTest.Load()); ov > 0 {
		return ov
	}
	limit := int64(1024)
	var rl unix.Rlimit
	if err := unix.Getrlimit(unix.RLIMIT_NOFILE, &rl); err == nil && rl.Cur > 0 {
		share := int64(rl.Cur / 6)
		if share < limit {
			limit = max(int64(64), share)
		}
	}
	return limit
}

func reserveKqueueFDs(n int64) bool {
	if n <= 0 {
		return true
	}
	capFDs := unixWatchMaxKqueueFDs()
	for {
		cur := kqueueWatchFDsUsed.Load()
		if cur+n > capFDs {
			return false
		}
		if kqueueWatchFDsUsed.CompareAndSwap(cur, cur+n) {
			return true
		}
	}
}

func releaseKqueueFDs(n int64) {
	if n <= 0 {
		return
	}
	for {
		cur := kqueueWatchFDsUsed.Load()
		next := cur - n
		if next < 0 {
			next = 0
		}
		if kqueueWatchFDsUsed.CompareAndSwap(cur, next) {
			return
		}
	}
}

type plannedWatchDir struct {
	path   string
	rules  []ignoreRule
	fdCost int64
}

// planWatchTree pre-scans startDir before opening any OS watch handles,
// honoring nested .gitignore/.ignore/.rgignore rules and computing exact
// directory count and kqueue FD cost (1 + len(entries) per directory).
func planWatchTree(startDir string, inherited []ignoreRule, maxDirs int, maxFDs int64, countFDs bool) ([]plannedWatchDir, int64, bool) {
	type item struct {
		path  string
		rules []ignoreRule
	}
	stack := []item{{path: startDir, rules: inherited}}
	seen := make(map[string]struct{}, 32)
	var (
		planned  []plannedWatchDir
		totalFDs int64
	)
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if _, dup := seen[cur.path]; dup {
			continue
		}
		if len(planned) >= maxDirs {
			return nil, 0, false
		}
		entries, err := os.ReadDir(cur.path)
		if err != nil {
			continue
		}
		// fsnotify's kqueue backend opens one FD for the directory itself plus
		// one FD for every entry in the directory (files and subdirs alike).
		var fdCost int64
		if countFDs {
			fdCost = int64(1 + len(entries))
			if totalFDs+fdCost > maxFDs {
				return nil, 0, false
			}
			totalFDs += fdCost
		}
		seen[cur.path] = struct{}{}
		dirRules := readIgnores(cur.path, cur.rules)
		planned = append(planned, plannedWatchDir{
			path:   cur.path,
			rules:  dirRules,
			fdCost: fdCost,
		})
		for _, ent := range entries {
			if !ent.IsDir() {
				continue
			}
			name := ent.Name()
			if name == ".git" {
				continue
			}
			if ent.Type()&fs.ModeSymlink != 0 {
				continue
			}
			child := filepath.Join(cur.path, name)
			if isIgnored(child, name, true, dirRules) {
				continue
			}
			stack = append(stack, item{path: child, rules: dirRules})
		}
	}
	return planned, totalFDs, true
}

type unixDirWatcher struct {
	id           uint64
	root         string
	cache        *WorkspaceCache
	fsw          *fsnotify.Watcher
	maxDirs      int
	kqueue       bool
	active       atomic.Bool
	treeEpoch    atomic.Uint64
	contentEpoch atomic.Uint64

	mu          sync.Mutex
	watchedDirs map[string]struct{}
	dirRules    map[string][]ignoreRule
	dirFDs      map[string]int64
	reservedFDs int64
	rootRules   []ignoreRule
	fdsReleased bool
	fswClosed   bool

	stopOnce sync.Once
	done     chan struct{}
}

func startPlatformDirWatcher(canonRoot string, cache *WorkspaceCache) dirWatcher {
	if canonRoot == "" || cache == nil {
		return nil
	}
	kqueue := isKqueuePlatform()
	maxDirs := unixWatchMaxDirs()
	maxFDs := unixWatchMaxKqueueFDs()

	// Pre-scan without holding any OS handles so oversized repos fail fast
	// without ever risking EMFILE.
	planned, totalFDs, ok := planWatchTree(canonRoot, nil, maxDirs, maxFDs, kqueue)
	if !ok || len(planned) == 0 {
		return nil
	}
	if kqueue && !reserveKqueueFDs(totalFDs) {
		return nil
	}

	fsw, err := fsnotify.NewWatcher()
	if err != nil {
		if kqueue {
			releaseKqueueFDs(totalFDs)
		}
		return nil
	}

	w := &unixDirWatcher{
		id:          unixWatcherSeq.Add(1),
		root:        canonRoot,
		cache:       cache,
		fsw:         fsw,
		maxDirs:     maxDirs,
		kqueue:      kqueue,
		watchedDirs: make(map[string]struct{}, len(planned)),
		dirRules:    make(map[string][]ignoreRule, len(planned)),
		dirFDs:      make(map[string]int64, len(planned)),
		reservedFDs: totalFDs,
		rootRules:   planned[0].rules,
		done:        make(chan struct{}),
	}
	w.treeEpoch.Store(1)
	w.contentEpoch.Store(1)

	for _, pd := range planned {
		if err := fsw.Add(pd.path); err != nil {
			w.closeFsw(pd.path)
			w.releaseAllFDs()
			return nil
		}
		w.watchedDirs[pd.path] = struct{}{}
		w.dirRules[pd.path] = pd.rules
		if kqueue {
			w.dirFDs[pd.path] = pd.fdCost
		}
	}

	w.active.Store(true)
	go w.loop()
	return w
}

// closeFsw tears down the underlying fsnotify.Watcher safely.
// On kqueue platforms (macOS/BSD), fsnotify@v1.9.0's kqueue.Close() sets
// isClosed=true BEFORE iterating watches to call Remove(), causing remove() to
// return early without ever calling unix.Close(info.wd) and permanently leaking
// every O_EVTONLY descriptor. Explicitly removing all watched paths while fsw
// is still open ensures every kernel FD is closed before Close() runs.
func (w *unixDirWatcher) closeFsw(extraFailedPath string) {
	w.mu.Lock()
	if w.fswClosed {
		w.mu.Unlock()
		return
	}
	w.fswClosed = true
	if w.kqueue {
		dirs := make([]string, 0, len(w.watchedDirs))
		for d := range w.watchedDirs {
			dirs = append(dirs, d)
		}
		clear(w.watchedDirs)
		clear(w.dirRules)
		clear(w.dirFDs)
		// Remove deepest directories first so child watches are closed cleanly before parents.
		sort.Slice(dirs, func(i, j int) bool { return len(dirs[i]) > len(dirs[j]) })
		if extraFailedPath != "" {
			_ = w.fsw.Remove(extraFailedPath)
		}
		for _, d := range dirs {
			_ = w.fsw.Remove(d)
		}
		for _, p := range w.fsw.WatchList() {
			_ = w.fsw.Remove(p)
		}
	}
	_ = w.fsw.Close()
	w.mu.Unlock()
}

func (w *unixDirWatcher) releaseAllFDs() {
	w.mu.Lock()
	if w.fdsReleased {
		w.mu.Unlock()
		return
	}
	w.fdsReleased = true
	n := w.reservedFDs
	w.reservedFDs = 0
	w.mu.Unlock()
	if w.kqueue && n > 0 {
		releaseKqueueFDs(n)
	}
}

func (w *unixDirWatcher) ID() uint64           { return w.id }
func (w *unixDirWatcher) Active() bool         { return w.active.Load() }
func (w *unixDirWatcher) TreeEpoch() uint64    { return w.treeEpoch.Load() }
func (w *unixDirWatcher) ContentEpoch() uint64 { return w.contentEpoch.Load() }
func (w *unixDirWatcher) BumpTreeEpoch()       { w.treeEpoch.Add(1) }
func (w *unixDirWatcher) BumpContentEpoch()    { w.contentEpoch.Add(1) }

func (w *unixDirWatcher) CoversDir(canonDir string) bool {
	if !w.Active() {
		return false
	}
	w.mu.Lock()
	_, ok := w.watchedDirs[canonDir]
	w.mu.Unlock()
	return ok
}

func (w *unixDirWatcher) Stop() {
	w.stopOnce.Do(func() {
		w.active.Store(false)
		w.closeFsw("")
		<-w.done
		w.releaseAllFDs()
	})
}

func (w *unixDirWatcher) degradeAndInvalidate() {
	w.active.Store(false)
	w.BumpTreeEpoch()
	w.BumpContentEpoch()
	w.cache.InvalidatePrefix(w.root)
	w.closeFsw("")
	w.releaseAllFDs()
}

func (w *unixDirWatcher) loop() {
	defer func() {
		w.active.Store(false)
		w.releaseAllFDs()
		close(w.done)
	}()
	for {
		select {
		case ev, ok := <-w.fsw.Events:
			if !ok {
				return
			}
			w.handleEvent(ev)
		case err, ok := <-w.fsw.Errors:
			if !ok {
				return
			}
			if err != nil {
				// Queue overflow or watcher error: conservatively invalidate root.
				w.BumpTreeEpoch()
				w.BumpContentEpoch()
				w.cache.InvalidatePrefix(w.root)
			}
		}
	}
}

func (w *unixDirWatcher) handleEvent(ev fsnotify.Event) {
	p := filepath.Clean(ev.Name)
	if p == "" {
		return
	}
	rel, err := filepath.Rel(w.root, p)
	if err == nil {
		relSlash := filepath.ToSlash(rel)
		if relSlash == ".git" || strings.HasPrefix(relSlash, ".git/") {
			return
		}
	}
	base := strings.ToLower(filepath.Base(p))
	isIgnoreFile := base == ".gitignore" || base == ".ignore" || base == ".rgignore"
	if isIgnoreFile {
		// Ignore rules changed: invalidate root and deactivate so the next
		// ensureWatcher rebuilds the directory watch set with fresh rules.
		w.degradeAndInvalidate()
		return
	}

	if ev.Op&(fsnotify.Create|fsnotify.Remove|fsnotify.Rename) != 0 {
		if ev.Op&fsnotify.Create != 0 {
			if st, serr := os.Lstat(p); serr == nil {
				if st.IsDir() {
					if !w.addSubtreeOnCreate(p) {
						w.degradeAndInvalidate()
						return
					}
				} else if w.kqueue {
					// On kqueue, fsnotify opens one additional O_EVTONLY FD for
					// each newly created file inside a watched directory.
					if !reserveKqueueFDs(1) {
						w.degradeAndInvalidate()
						return
					}
					w.mu.Lock()
					if w.fdsReleased || w.fswClosed {
						w.mu.Unlock()
						releaseKqueueFDs(1)
						return
					}
					w.reservedFDs++
					w.dirFDs[filepath.Dir(p)]++
					w.mu.Unlock()
				}
			}
		}
		if ev.Op&(fsnotify.Remove|fsnotify.Rename) != 0 {
			var released int64
			w.mu.Lock()
			if w.fswClosed {
				w.mu.Unlock()
				return
			}
			prefix := p + string(filepath.Separator)
			removedDir := false
			for d := range w.watchedDirs {
				if d == p || strings.HasPrefix(d, prefix) {
					_ = w.fsw.Remove(d)
					delete(w.watchedDirs, d)
					delete(w.dirRules, d)
					if w.kqueue {
						fd := w.dirFDs[d]
						delete(w.dirFDs, d)
						released += fd
						w.reservedFDs -= fd
					}
					removedDir = true
				}
			}
			if !removedDir && w.kqueue {
				parent := filepath.Dir(p)
				if w.dirFDs[parent] > 1 && w.reservedFDs > 0 {
					w.dirFDs[parent]--
					w.reservedFDs--
					released = 1
				}
			}
			w.mu.Unlock()
			if w.kqueue && released > 0 {
				releaseKqueueFDs(released)
			}
		}
		w.cache.InvalidatePrefix(p)
		return
	}

	if ev.Op&(fsnotify.Write|fsnotify.Chmod) != 0 {
		w.cache.InvalidatePath(p, false)
	}
}

func (w *unixDirWatcher) addSubtreeOnCreate(dirPath string) bool {
	w.mu.Lock()
	if w.fdsReleased || w.fswClosed {
		w.mu.Unlock()
		return false
	}
	parentRules, ok := w.dirRules[filepath.Dir(dirPath)]
	if !ok {
		parentRules = w.rootRules
	}
	remainingDirs := w.maxDirs - len(w.watchedDirs)
	w.mu.Unlock()

	if isIgnored(dirPath, filepath.Base(dirPath), true, parentRules) {
		return true
	}
	if remainingDirs <= 0 {
		return false
	}

	// Pre-scan new subtree (loading any nested .gitignore files inside dirPath).
	planned, addFDs, fits := planWatchTree(dirPath, parentRules, remainingDirs, unixWatchMaxKqueueFDs(), w.kqueue)
	if !fits {
		return false
	}
	if len(planned) == 0 {
		return true
	}
	if w.kqueue && !reserveKqueueFDs(addFDs) {
		return false
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	if w.fdsReleased || w.fswClosed || len(w.watchedDirs)+len(planned) > w.maxDirs {
		if w.kqueue {
			releaseKqueueFDs(addFDs)
		}
		return false
	}
	var addedFDs int64
	for _, pd := range planned {
		if _, exists := w.watchedDirs[pd.path]; exists {
			continue
		}
		if err := w.fsw.Add(pd.path); err != nil {
			if w.kqueue {
				// Clean up any partial O_EVTONLY FDs opened inside pd.path before Add failed.
				_ = w.fsw.Remove(pd.path)
				releaseKqueueFDs(addFDs - addedFDs)
			}
			return false
		}
		w.watchedDirs[pd.path] = struct{}{}
		w.dirRules[pd.path] = pd.rules
		if w.kqueue {
			w.dirFDs[pd.path] = pd.fdCost
			w.reservedFDs += pd.fdCost
			addedFDs += pd.fdCost
		}
	}
	if w.kqueue && addFDs > addedFDs {
		releaseKqueueFDs(addFDs - addedFDs)
	}
	return true
}
