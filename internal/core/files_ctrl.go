package core

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"

	"dodo/internal/syntax"
	"dodo/internal/workspace"
)

const maxPreviewFileBytes = 1 << 20 // 1 MiB read-only preview cap

// TreeRow pairs a workspace.TreeEntry with its pre-resolved expansion state so
// the UI render loop can cache filtered/visible rows without per-row locking.
type TreeRow struct {
	workspace.TreeEntry
	Expanded bool
}

// FilesController manages a workspace's read-only file tree and syntax-highlighted preview.
type FilesController struct {
	mu            sync.RWMutex
	root          string
	backend       workspace.Backend
	expanded      map[string]bool
	entries       []workspace.TreeEntry
	treeTruncated bool
	allFiles      []string
	treeRev       atomic.Uint64
	treeGen       atomic.Uint64
	indexGen      atomic.Uint64
	openGen       atomic.Uint64

	currentText string
	currentPath string
	currentRel  string
	lines       []string
	lineSpans   [][]syntax.Span
	truncated   bool
	binary      bool
	loadErr     string
}

func NewFilesController(root string, backend workspace.Backend) *FilesController {
	return &FilesController{
		root:     filepath.Clean(root),
		backend:  backend,
		expanded: map[string]bool{},
	}
}

// TreeRev returns a monotonic revision bumped whenever tree entries, expanded
// flags, or the full file index change.
func (f *FilesController) TreeRev() uint64 {
	if f == nil {
		return 0
	}
	return f.treeRev.Load()
}

// RefreshVisibleTree reloads only the currently expanded tree entries without
// triggering a full-repository ListFiles scan (fast for interactive ToggleDir).
func (f *FilesController) RefreshVisibleTree(ctx context.Context) error {
	if f == nil || f.backend == nil {
		return nil
	}
	return f.RefreshVisibleTreeWithGen(ctx, f.treeGen.Add(1))
}

// RefreshVisibleTreeWithGen reloads visible tree entries for a caller-allocated
// generation token so cancelled older workers can never steal a newer generation
// or overwrite fresher tree state.
func (f *FilesController) RefreshVisibleTreeWithGen(ctx context.Context, gen uint64) error {
	if f == nil || f.backend == nil {
		return nil
	}
	if ctx.Err() != nil || f.treeGen.Load() != gen {
		return nil
	}
	f.mu.RLock()
	exp := make(map[string]bool, len(f.expanded))
	for k, v := range f.expanded {
		exp[k] = v
	}
	f.mu.RUnlock()

	entries, truncated, err := f.backend.ReadTree(ctx, f.root, exp, 2000)
	if err != nil {
		return err
	}

	f.mu.Lock()
	if f.treeGen.Load() != gen || ctx.Err() != nil {
		f.mu.Unlock()
		return nil
	}
	f.entries = entries
	f.treeTruncated = truncated
	f.treeRev.Add(1)
	f.mu.Unlock()
	return nil
}

// RefreshFileIndex refreshes the flat repository file index used by filtering
// and Quick Open (Ctrl+P).
func (f *FilesController) RefreshFileIndex(ctx context.Context) error {
	if f == nil || f.backend == nil {
		return nil
	}
	gen := f.indexGen.Add(1)
	allFiles, err := f.backend.ListFiles(ctx, f.root)
	if err != nil {
		return err
	}
	f.mu.Lock()
	if f.indexGen.Load() != gen || ctx.Err() != nil {
		f.mu.Unlock()
		return nil
	}
	f.allFiles = allFiles
	f.treeRev.Add(1)
	f.mu.Unlock()
	return nil
}

func (f *FilesController) RefreshTree(ctx context.Context) error {
	if f != nil {
		if inv, ok := f.backend.(workspace.SearchCacheInvalidator); ok {
			inv.InvalidateSearchCachePrefix(f.root)
		}
	}
	if err := f.RefreshVisibleTree(ctx); err != nil {
		return err
	}
	_ = f.RefreshFileIndex(ctx)
	return nil
}

// TreeRows returns visible tree rows (with pre-resolved Expanded state) plus
// whether the unfiltered tree hit the entry cap.
func (f *FilesController) TreeRows(filter string) ([]TreeRow, bool) {
	rows, trunc, _ := f.TreeRowsWithRev(filter)
	return rows, trunc
}

// TreeRowsWithRev returns visible tree rows, the truncation flag, and the exact
// TreeRev observed under f.mu.RLock() so UI caches can never tag an older
// snapshot with a newer revision.
func (f *FilesController) TreeRowsWithRev(filter string) ([]TreeRow, bool, uint64) {
	if f == nil {
		return nil, false, 0
	}
	f.mu.RLock()
	defer f.mu.RUnlock()
	rev := f.treeRev.Load()
	q := strings.ToLower(strings.TrimSpace(filter))
	if q == "" {
		out := make([]TreeRow, len(f.entries))
		for i, ent := range f.entries {
			out[i] = TreeRow{
				TreeEntry: ent,
				Expanded:  ent.Dir && f.expanded[ent.Path],
			}
		}
		return out, f.treeTruncated, rev
	}
	// When filtering, search across all workspace files so nested files are immediately found.
	var out []TreeRow
	for _, rel := range f.allFiles {
		if strings.Contains(strings.ToLower(rel), q) {
			out = append(out, TreeRow{
				TreeEntry: workspace.TreeEntry{
					Path:  filepath.Join(f.root, filepath.FromSlash(rel)),
					Name:  rel,
					Depth: 0,
					Dir:   false,
				},
			})
			if len(out) >= 200 {
				break
			}
		}
	}
	return out, false, rev
}

func (f *FilesController) Entries(filter string) []workspace.TreeEntry {
	rows, _ := f.TreeRows(filter)
	if len(rows) == 0 {
		return nil
	}
	out := make([]workspace.TreeEntry, len(rows))
	for i, r := range rows {
		out[i] = r.TreeEntry
	}
	return out
}

func (f *FilesController) AllFiles() []string {
	if f == nil {
		return nil
	}
	f.mu.RLock()
	defer f.mu.RUnlock()
	out := make([]string, len(f.allFiles))
	copy(out, f.allFiles)
	return out
}

// ToggleDirState synchronously flips path's expanded flag under f.mu, bumps
// TreeRev, and allocates a monotonic treeGen token for an asynchronous
// RefreshVisibleTreeWithGen call.
func (f *FilesController) ToggleDirState(path string) uint64 {
	if f == nil {
		return 0
	}
	f.mu.Lock()
	if f.expanded[path] {
		delete(f.expanded, path)
	} else {
		f.expanded[path] = true
	}
	f.treeRev.Add(1)
	gen := f.treeGen.Add(1)
	f.mu.Unlock()
	return gen
}

func (f *FilesController) ToggleDir(ctx context.Context, path string) {
	if f == nil {
		return
	}
	gen := f.ToggleDirState(path)
	_ = f.RefreshVisibleTreeWithGen(ctx, gen)
}

func (f *FilesController) IsExpanded(path string) bool {
	if f == nil {
		return false
	}
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.expanded[path]
}

// NextOpenGen allocates a monotonic OpenFile generation token synchronously on
// the calling thread before spawning an asynchronous read.
func (f *FilesController) NextOpenGen() uint64 {
	if f == nil {
		return 0
	}
	return f.openGen.Add(1)
}

// OpenFile loads a file into the read-only viewer and computes syntax highlight spans.
// Concurrent superseded calls are dropped before committing so slower large-file
// reads can never overwrite a newer file selection.
func (f *FilesController) OpenFile(ctx context.Context, path string) error {
	if f == nil || f.backend == nil {
		return nil
	}
	return f.OpenFileWithGen(ctx, path, f.NextOpenGen())
}

// OpenFileWithGen loads path using a caller-allocated openGen token so a
// cancelled earlier worker scheduled late can never steal a higher generation
// and silently suppress a newer user selection.
func (f *FilesController) OpenFileWithGen(ctx context.Context, path string, gen uint64) error {
	if f == nil || f.backend == nil {
		return nil
	}
	if ctx.Err() != nil || f.openGen.Load() != gen {
		return nil
	}
	abs := path
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(f.root, filepath.FromSlash(path))
	}
	abs = filepath.Clean(abs)
	rel := filepath.ToSlash(abs)
	if r, err := filepath.Rel(f.root, abs); err == nil && !strings.HasPrefix(r, "..") {
		rel = filepath.ToSlash(r)
	}

	preview, err := f.backend.ReadPreview(ctx, abs, maxPreviewFileBytes)
	if err != nil {
		f.mu.Lock()
		if f.openGen.Load() != gen || ctx.Err() != nil {
			f.mu.Unlock()
			return nil
		}
		f.currentPath = abs
		f.currentRel = rel
		f.currentText = ""
		f.lines = nil
		f.lineSpans = nil
		f.truncated = false
		f.binary = false
		f.loadErr = err.Error()
		f.mu.Unlock()
		return err
	}

	if bytes.IndexByte(preview.Data, 0) >= 0 || !utf8.Valid(preview.Data) {
		f.mu.Lock()
		if f.openGen.Load() != gen || ctx.Err() != nil {
			f.mu.Unlock()
			return nil
		}
		f.currentPath = abs
		f.currentRel = rel
		f.currentText = ""
		f.lines = nil
		f.lineSpans = nil
		f.truncated = preview.Truncated
		f.binary = true
		f.loadErr = ""
		f.mu.Unlock()
		return nil
	}

	if ctx.Err() != nil || f.openGen.Load() != gen {
		return nil
	}
	decoded, _, _ := workspace.DecodeText(preview.Data)
	// Always re-read the backend, but reuse the highlighted immutable snapshot
	// when the content and truncation flag are identical.
	f.mu.RLock()
	unchanged := f.currentPath == abs && f.lines != nil && f.currentText == decoded && f.truncated == preview.Truncated
	f.mu.RUnlock()
	if unchanged || ctx.Err() != nil || f.openGen.Load() != gen {
		return nil
	}
	lines := strings.Split(decoded, "\n")
	lineSpans := syntax.HighlightLines(abs, decoded)

	f.mu.Lock()
	if f.openGen.Load() != gen || ctx.Err() != nil {
		f.mu.Unlock()
		return nil
	}
	f.currentPath = abs
	f.currentRel = rel
	f.currentText = decoded
	f.lines = lines
	f.lineSpans = lineSpans
	f.truncated = preview.Truncated
	f.binary = false
	f.loadErr = ""
	f.mu.Unlock()
	return nil
}

// FilePreviewSnapshot is an immutable snapshot of the currently viewed file.
type FilePreviewSnapshot struct {
	AbsPath   string
	RelPath   string
	Lines     []string
	LineSpans [][]syntax.Span
	Truncated bool
	Binary    bool
	LoadErr   string
}

func (f *FilesController) Snapshot() FilePreviewSnapshot {
	if f == nil {
		return FilePreviewSnapshot{}
	}
	f.mu.RLock()
	defer f.mu.RUnlock()
	return FilePreviewSnapshot{
		AbsPath:   f.currentPath,
		RelPath:   f.currentRel,
		Lines:     f.lines,
		LineSpans: f.lineSpans,
		Truncated: f.truncated,
		Binary:    f.binary,
		LoadErr:   f.loadErr,
	}
}
