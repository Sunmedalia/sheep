package tui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const maxMRUFilesPerWorkspace = 64

type serializedFileWriter struct {
	mu        sync.Mutex
	writeMu   sync.Mutex
	path      string
	pending   []byte
	perm      os.FileMode
	scheduled bool
}

func (w *serializedFileWriter) Write(path string, data []byte, perm os.FileMode, async bool) {
	if path == "" || len(data) == 0 {
		return
	}
	if !async {
		w.mu.Lock()
		w.pending = nil
		w.mu.Unlock()
		w.writeMu.Lock()
		_ = writeFileAtomic(path, data, perm)
		w.writeMu.Unlock()
		return
	}
	w.mu.Lock()
	w.path = path
	w.pending = data
	w.perm = perm
	if w.scheduled {
		w.mu.Unlock()
		return
	}
	w.scheduled = true
	w.mu.Unlock()

	go func() {
		for {
			w.mu.Lock()
			p := w.path
			d := w.pending
			pm := w.perm
			w.pending = nil
			if len(d) == 0 {
				w.scheduled = false
				w.mu.Unlock()
				return
			}
			w.mu.Unlock()

			w.writeMu.Lock()
			_ = writeFileAtomic(p, d, pm)
			w.writeMu.Unlock()
		}
	}()
}

type mruStore struct {
	mu     sync.Mutex
	path   string
	files  map[string][]string // workspace root -> most-recent-first relative paths
	writer serializedFileWriter
}

func loadMRUStore(cfgPath string) *mruStore {
	s := &mruStore{
		files: map[string][]string{},
	}
	if strings.TrimSpace(cfgPath) == "" {
		return s
	}
	s.path = filepath.Join(filepath.Dir(cfgPath), "mru.json")
	data, err := os.ReadFile(s.path)
	if err != nil {
		return s
	}
	var loaded map[string][]string
	if json.Unmarshal(data, &loaded) == nil && loaded != nil {
		s.files = loaded
	}
	return s
}

func normalizeMRUPath(wsRoot, p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if wsRoot != "" && filepath.IsAbs(p) {
		if rel, err := filepath.Rel(wsRoot, p); err == nil && rel != "" && !strings.HasPrefix(rel, "..") {
			p = rel
		}
	}
	return filepath.ToSlash(filepath.Clean(p))
}

func (s *mruStore) Record(wsRoot, relPath string) {
	s.record(wsRoot, relPath, false)
}

func (s *mruStore) record(wsRoot, relPath string, async bool) {
	if s == nil {
		return
	}
	wsRoot = filepath.Clean(strings.TrimSpace(wsRoot))
	relPath = normalizeMRUPath(wsRoot, relPath)
	if wsRoot == "" || relPath == "" {
		return
	}
	s.mu.Lock()
	cur := s.files[wsRoot]
	next := make([]string, 0, min(len(cur)+1, maxMRUFilesPerWorkspace))
	next = append(next, relPath)
	for _, p := range cur {
		if p == relPath {
			continue
		}
		next = append(next, p)
		if len(next) >= maxMRUFilesPerWorkspace {
			break
		}
	}
	s.files[wsRoot] = next
	path := s.path
	var encoded []byte
	if path != "" {
		encoded, _ = json.MarshalIndent(s.files, "", "  ")
	}
	if async && path != "" && len(encoded) > 0 {
		// Enqueue under s.mu so rapid async updates preserve exact mutation order.
		s.writer.Write(path, encoded, 0o600, true)
	}
	s.mu.Unlock()

	if !async && path != "" && len(encoded) > 0 {
		s.writer.Write(path, encoded, 0o600, false)
	}
}

func (s *mruStore) Rank(wsRoot, relPath string) int {
	if s == nil {
		return -1
	}
	wsRoot = filepath.Clean(strings.TrimSpace(wsRoot))
	relPath = normalizeMRUPath(wsRoot, relPath)
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, p := range s.files[wsRoot] {
		if p == relPath {
			return i
		}
	}
	return -1
}

// Boost returns a positive ranking boost for recently opened files (0 if unseen).
func (s *mruStore) Boost(wsRoot, relPath string) int {
	rank := s.Rank(wsRoot, relPath)
	if rank < 0 {
		return 0
	}
	return (maxMRUFilesPerWorkspace - rank) * 2
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".dodo-tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

func (a *App) recordMRUFile(wsRoot, relPath string) {
	if a.mru == nil {
		a.mru = loadMRUStore(a.cfg.FilePath)
	}
	a.mru.record(wsRoot, relPath, a.loopRunning.Load())
}

func (a *App) fileMRUBoost(wsRoot, relPath string) int {
	if a.mru == nil {
		return 0
	}
	return a.mru.Boost(wsRoot, relPath)
}
