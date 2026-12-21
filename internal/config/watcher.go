package config

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"dodo/internal/filelock"
	"github.com/fsnotify/fsnotify"
)

const defaultConfigWatchDebounce = 120 * time.Millisecond

// WatchEvent is emitted by ConfigWatcher whenever a watched config or secrets
// file changes on disk. When Err != nil, the user's file is never overwritten
// and callers should retain the last valid Config while displaying Err.
type WatchEvent struct {
	Config      Config
	Err         error
	ChangedPath string
}

// ConfigWatcher monitors global config, its symlink target, the secrets sidecar,
// and the active workspace's .dodo/config.jsonc via fsnotify parent-dir watches.
type ConfigWatcher struct {
	fsw      *fsnotify.Watcher
	debounce time.Duration

	mu          sync.Mutex
	opts        LoadOptions
	watchedDirs map[string]struct{}
	lastFP      string
	lastHadErr  bool
	writeGen    uint64 // monotonic counter bumped on MarkSelfWrite / SetWorkspaceRoot to drop stale in-flight reloads
	closed      bool

	events chan WatchEvent
	done   chan struct{}
	wg     sync.WaitGroup
}

// NewConfigWatcher starts watching the global config, secrets sidecar, and
// optional workspace project config for live hot-reload.
func NewConfigWatcher(opts LoadOptions) (*ConfigWatcher, error) {
	return NewConfigWatcherWithDebounce(opts, defaultConfigWatchDebounce)
}

// NewConfigWatcherWithDebounce allows tests to specify a custom debounce window.
func NewConfigWatcherWithDebounce(opts LoadOptions, debounce time.Duration) (*ConfigWatcher, error) {
	if debounce <= 0 {
		debounce = defaultConfigWatchDebounce
	}
	fsw, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	w := &ConfigWatcher{
		fsw:         fsw,
		debounce:    debounce,
		opts:        opts,
		watchedDirs: map[string]struct{}{},
		events:      make(chan WatchEvent, 8),
		done:        make(chan struct{}),
	}
	w.syncWatchesLocked()
	w.lastFP = w.computeFingerprintLocked()
	w.wg.Add(1)
	go w.run()
	return w, nil
}

// Events returns the channel of debounced config reload events.
func (w *ConfigWatcher) Events() <-chan WatchEvent {
	if w == nil {
		return nil
	}
	return w.events
}

// SetWorkspaceRoot updates the watched project config directory when the active
// workspace changes.
func (w *ConfigWatcher) SetWorkspaceRoot(root string) {
	if w == nil {
		return
	}
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	clean := filepath.Clean(strings.TrimSpace(root))
	if strings.TrimSpace(root) == "" {
		clean = ""
	}
	if w.opts.WorkspaceRoot == clean {
		w.mu.Unlock()
		return
	}
	w.opts.WorkspaceRoot = clean
	w.writeGen++
	w.syncWatchesLocked()
	w.lastFP = w.computeFingerprintLocked()
	w.mu.Unlock()
}

// MarkSelfWrite refreshes the recorded file content fingerprint right after an
// in-process UI write so the watcher suppresses a redundant self-reload and
// discards any concurrent in-flight flush reading older state.
func (w *ConfigWatcher) MarkSelfWrite() {
	if w == nil {
		return
	}
	w.mu.Lock()
	if !w.closed {
		w.writeGen++
		w.syncWatchesLocked()
		w.lastFP = w.computeFingerprintLocked()
		w.lastHadErr = false
	}
	w.mu.Unlock()
}

// Close stops the watcher goroutine and releases fsnotify handles.
func (w *ConfigWatcher) Close() error {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return nil
	}
	w.closed = true
	close(w.done)
	err := w.fsw.Close()
	w.mu.Unlock()
	w.wg.Wait()
	return err
}

func (w *ConfigWatcher) targetFilesLocked() []string {
	var files []string
	add := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
		p = filepath.Clean(p)
		files = append(files, p)
		if resolved := filelock.ResolveTarget(p); resolved != "" && resolved != p {
			files = append(files, resolved)
		}
	}
	if w.opts.GlobalPath != "" {
		add(w.opts.GlobalPath)
		add(AgentSecretsPath(w.opts.GlobalPath))
		add(w.opts.GlobalPath + ".agent-secrets.dpapi")
		if alt := ResolveReadableAgentSecretsPath(w.opts.GlobalPath); alt != "" {
			add(alt)
		}
	}
	if w.opts.WorkspaceRoot != "" {
		add(filepath.Join(w.opts.WorkspaceRoot, ".dodo", "config.jsonc"))
		add(filepath.Join(w.opts.WorkspaceRoot, ".dodo", "config.json"))
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(files))
	for _, f := range files {
		if !seen[f] {
			seen[f] = true
			out = append(out, f)
		}
	}
	sort.Strings(out)
	return out
}

func nearestExistingDir(dir string) string {
	cur := filepath.Clean(strings.TrimSpace(dir))
	for cur != "" && cur != "." {
		if info, err := os.Stat(cur); err == nil && info.IsDir() {
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return ""
}

func (w *ConfigWatcher) syncWatchesLocked() {
	desired := map[string]struct{}{}
	addDir := func(dir string) {
		if existing := nearestExistingDir(dir); existing != "" {
			desired[existing] = struct{}{}
		}
	}
	for _, f := range w.targetFilesLocked() {
		addDir(filepath.Dir(f))
	}
	if w.opts.WorkspaceRoot != "" {
		addDir(w.opts.WorkspaceRoot)
		addDir(filepath.Join(w.opts.WorkspaceRoot, ".dodo"))
	}
	for existing := range w.watchedDirs {
		if _, keep := desired[existing]; !keep {
			_ = w.fsw.Remove(existing)
			delete(w.watchedDirs, existing)
		}
	}
	for dir := range desired {
		if _, ok := w.watchedDirs[dir]; ok {
			continue
		}
		if err := w.fsw.Add(dir); err == nil {
			w.watchedDirs[dir] = struct{}{}
		}
	}
}

func (w *ConfigWatcher) isRelevantEventLocked(evPath string) bool {
	if evPath == "" {
		return false
	}
	clean := filepath.Clean(evPath)
	base := filepath.Base(clean)
	if strings.HasPrefix(base, ".dodo-config-") ||
		strings.HasPrefix(base, ".dodo-hook-") ||
		strings.HasSuffix(base, ".lock") ||
		strings.Contains(base, ".corrupt-") {
		return false
	}
	// Watch .dodo directory creation so newly created project configs are picked up.
	if w.opts.WorkspaceRoot != "" {
		dodoDir := filepath.Clean(filepath.Join(w.opts.WorkspaceRoot, ".dodo"))
		if pathsEqual(clean, dodoDir) {
			w.syncWatchesLocked()
			return true
		}
	}
	// Watch global config parent dir creation if it didn't exist initially.
	if w.opts.GlobalPath != "" {
		cfgDir := filepath.Clean(filepath.Dir(w.opts.GlobalPath))
		if pathsEqual(clean, cfgDir) {
			w.syncWatchesLocked()
			return true
		}
	}
	for _, target := range w.targetFilesLocked() {
		if pathsEqual(clean, target) {
			return true
		}
	}
	return false
}

func pathsEqual(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

func (w *ConfigWatcher) computeFingerprintLocked() string {
	h := sha256.New()
	for _, f := range w.targetFilesLocked() {
		_, _ = h.Write([]byte(f))
		_, _ = h.Write([]byte{0})
		data, err := os.ReadFile(f)
		if err != nil {
			_, _ = h.Write([]byte("MISSING"))
		} else {
			_, _ = h.Write(data)
		}
		_, _ = h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (w *ConfigWatcher) run() {
	defer w.wg.Done()
	defer close(w.events)

	var timer *time.Timer
	var timerC <-chan time.Time
	lastChanged := ""

	arm := func(changed string) {
		if changed != "" {
			lastChanged = changed
		}
		if timer == nil {
			timer = time.NewTimer(w.debounce)
			timerC = timer.C
		} else {
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(w.debounce)
			timerC = timer.C
		}
	}
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()

	flush := func() {
		timerC = nil
		changed := lastChanged
		lastChanged = ""

		w.mu.Lock()
		if w.closed {
			w.mu.Unlock()
			return
		}
		w.syncWatchesLocked()
		fp := w.computeFingerprintLocked()
		if fp == w.lastFP && !w.lastHadErr {
			w.mu.Unlock()
			return
		}
		opts := w.opts
		genBefore := w.writeGen
		w.mu.Unlock()

		fresh, err := LoadWithOptions(opts)

		w.mu.Lock()
		if w.closed || w.writeGen != genBefore {
			w.mu.Unlock()
			return
		}
		w.lastFP = fp
		w.lastHadErr = err != nil
		w.mu.Unlock()

		ev := WatchEvent{
			Config:      fresh,
			Err:         err,
			ChangedPath: changed,
		}
		select {
		case w.events <- ev:
		case <-w.done:
		default:
			// Drop stale queued event and enqueue latest.
			select {
			case <-w.events:
			default:
			}
			select {
			case w.events <- ev:
			case <-w.done:
			}
		}
	}

	for {
		select {
		case <-w.done:
			return
		case ev, ok := <-w.fsw.Events:
			if !ok {
				return
			}
			if ev.Op&(fsnotify.Create|fsnotify.Write|fsnotify.Remove|fsnotify.Rename) == 0 {
				continue
			}
			w.mu.Lock()
			relevant := w.isRelevantEventLocked(ev.Name)
			w.mu.Unlock()
			if relevant {
				arm(ev.Name)
			}
		case _, ok := <-w.fsw.Errors:
			if !ok {
				return
			}
			arm("")
		case <-timerC:
			flush()
		}
	}
}
