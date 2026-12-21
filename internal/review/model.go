package review

import (
	"crypto/sha256"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"time"
)

var fileRevSeq atomic.Uint64

// Source identifies how a reviewed change entered the review session.
type Source string

const (
	SourceNativeAgent   Source = "native-agent"
	SourceTerminalAgent Source = "terminal-agent"
	SourceWorkspaceGit  Source = "workspace-git"
)

// ByteEdit describes an atomic byte-range replacement on the current document text.
type ByteEdit struct {
	Start int
	End   int
	Text  string
}

// Immutable snapshots can be shared by UI clones and the accept undo stack.
type diskBaseline struct {
	text, encoding string
	raw            []byte
}

type baseSnapshot struct {
	disk             *diskBaseline
	formatOnly       bool
	text             string
	exists           bool
	unavailable      bool
	unavailableMsg   string
	externalConflict bool
}

// File represents one modified, added, or deleted file in a multi-file review session.
type File struct {
	AbsPath            string
	RelPath            string
	BaseText           string
	BaseExists         bool
	BaseUnavailable    bool
	BaseUnavailableMsg string
	CurrText           string
	CurrExists         bool
	Binary             bool
	TooLarge           bool
	ExternalConflict   bool
	Collapsed          bool
	ContextLines       int
	Source             Source
	AgentName          string
	LaneID             int
	LaneTitle          string
	UpdatedAt          time.Time
	Rev                uint64

	Hunks   []Hunk
	Added   int
	Removed int

	undoBase   []baseSnapshot
	disk       *diskBaseline
	formatOnly bool
}

// NewFile constructs a reviewed file entry and computes its initial hunks.
func NewFile(absPath, relPath, baseText string, baseExists bool, currText string, currExists bool, src Source, agentName string) *File {
	f := &File{
		AbsPath:      absPath,
		RelPath:      relPath,
		BaseText:     baseText,
		BaseExists:   baseExists,
		CurrText:     currText,
		CurrExists:   currExists,
		ContextLines: DefaultContextLines,
		Source:       src,
		AgentName:    agentName,
		UpdatedAt:    time.Now(),
		Rev:          fileRevSeq.Add(1),
	}
	f.Recompute(currText, currExists)
	return f
}

// Clone returns a race-safe snapshot copy of f suitable for lock-free reading
// by UI renderers while the controller mutates live session files under its lock.
func (f *File) Clone() *File {
	if f == nil {
		return nil
	}
	cp := *f
	if len(f.Hunks) > 0 {
		cp.Hunks = append([]Hunk(nil), f.Hunks...)
	}
	if len(f.undoBase) > 0 {
		cp.undoBase = append([]baseSnapshot(nil), f.undoBase...)
	}
	return &cp
}

// Recompute updates the current text snapshot and re-diffs hunks against BaseText.
func (f *File) Recompute(currText string, currExists bool) {
	if f == nil {
		return
	}
	f.CurrText = currText
	f.CurrExists = currExists
	f.UpdatedAt = time.Now()
	f.Rev = fileRevSeq.Add(1)
	if f.Binary || f.BaseUnavailable {
		f.Hunks = nil
		f.Added = 0
		f.Removed = 0
		return
	}
	ctxLines := f.ContextLines
	if ctxLines <= 0 {
		ctxLines = DefaultContextLines
	}
	res := ComputeDiff(f.BaseText, f.CurrText, ctxLines)
	f.Hunks = res.Hunks
	f.Added = res.Added
	f.Removed = res.Removed
	f.TooLarge = res.TooLarge
}

// ApplyDiff updates the current text snapshot using a precomputed DiffResult
// (allowing controllers to run Myers/word diff outside their mutex).
func (f *File) ApplyDiff(currText string, currExists bool, res DiffResult) {
	if f == nil {
		return
	}
	f.CurrText = currText
	f.CurrExists = currExists
	f.UpdatedAt = time.Now()
	f.Rev = fileRevSeq.Add(1)
	if f.Binary || f.BaseUnavailable {
		f.Hunks = nil
		f.Added = 0
		f.Removed = 0
		return
	}
	f.Hunks = res.Hunks
	f.Added = res.Added
	f.Removed = res.Removed
	f.TooLarge = res.TooLarge
}

// RecordDiskWrite preserves the first native write's bytes while its text
// baseline is still current. A pre-existing Git diff can have a different base.
func (f *File) RecordDiskWrite(oldText string, raw []byte, encoding string, after [32]byte) {
	if f.disk == nil && f.BaseExists && f.BaseText == oldText && encoding != "" {
		f.disk = &diskBaseline{text: oldText, raw: raw, encoding: encoding}
	}
	f.formatOnly = f.disk != nil && f.BaseText == f.disk.text && f.CurrText == f.BaseText && sha256.Sum256(f.disk.raw) != after
}

// OriginalBytes returns an immutable snapshot only for a complete revert.
// A partially accepted baseline must never be overwritten with an older one.
func (f *File) OriginalBytes(target string) ([]byte, string, bool) {
	if f.disk == nil || target != f.BaseText || target != f.disk.text || !f.BaseExists {
		return nil, "", false
	}
	return f.disk.raw, f.disk.encoding, true
}

func (f *File) ClearFormatChange() { f.formatOnly = false }

// SyncWorkingHash clears or restores formatOnly when disk bytes match or diverge from the baseline snapshot.
func (f *File) SyncWorkingHash(hash [32]byte) {
	if f == nil || f.disk == nil {
		return
	}
	f.formatOnly = f.BaseText == f.disk.text && f.CurrText == f.BaseText && sha256.Sum256(f.disk.raw) != hash
}

// Pending reports whether this file still has unreviewed changes.
func (f *File) Pending() bool {
	if f == nil {
		return false
	}
	if f.formatOnly || f.ExternalConflict || f.BaseUnavailable {
		return true
	}
	if f.Binary {
		return f.BaseText != f.CurrText || f.BaseExists != f.CurrExists
	}
	if len(f.Hunks) > 0 {
		return true
	}
	// Empty newly created or empty deleted file still represents a pending change.
	return f.BaseExists != f.CurrExists
}

// AcceptHunk advances BaseText for hunkIdx to match CurrText and recomputes hunks.
// Previous base states are pushed to an internal undo stack so accidental accepts can be undone.
func (f *File) AcceptHunk(hunkIdx int) bool {
	if f == nil || hunkIdx < 0 || hunkIdx >= len(f.Hunks) {
		return false
	}
	h := f.Hunks[hunkIdx]
	if h.BaseByteStart < 0 || h.BaseByteEnd > len(f.BaseText) || h.CurrByteStart < 0 || h.CurrByteEnd > len(f.CurrText) {
		return false
	}
	f.pushBaseUndo()
	f.disk = nil
	f.formatOnly = false
	f.BaseText = f.BaseText[:h.BaseByteStart] + f.CurrText[h.CurrByteStart:h.CurrByteEnd] + f.BaseText[h.BaseByteEnd:]
	if len(f.Hunks) == 1 {
		f.BaseExists = f.CurrExists
	}
	f.Recompute(f.CurrText, f.CurrExists)
	return true
}

// AcceptAll advances BaseText and BaseExists to match the entire current file.
func (f *File) AcceptAll() bool {
	if f == nil || !f.Pending() {
		return false
	}
	f.pushBaseUndo()
	f.disk = nil
	f.formatOnly = false
	f.BaseText = f.CurrText
	f.BaseExists = f.CurrExists
	f.BaseUnavailable = false
	f.BaseUnavailableMsg = ""
	f.ExternalConflict = false
	f.Recompute(f.CurrText, f.CurrExists)
	return true
}

// UndoAccept restores the most recent AcceptHunk / AcceptAll baseline snapshot.
// CanUndoAccept reports whether a previous AcceptHunk/AcceptAll baseline exists.
func (f *File) CanUndoAccept() bool {
	return f != nil && len(f.undoBase) > 0
}

func (f *File) UndoAccept() bool {
	if f == nil || len(f.undoBase) == 0 {
		return false
	}
	last := f.undoBase[len(f.undoBase)-1]
	f.undoBase = f.undoBase[:len(f.undoBase)-1]
	f.disk = last.disk
	f.formatOnly = last.formatOnly
	f.BaseText = last.text
	f.BaseExists = last.exists
	f.BaseUnavailable = last.unavailable
	f.BaseUnavailableMsg = last.unavailableMsg
	f.ExternalConflict = last.externalConflict
	f.Recompute(f.CurrText, f.CurrExists)
	return true
}

func (f *File) pushBaseUndo() {
	const maxUndo = 32
	if len(f.undoBase) >= maxUndo {
		copy(f.undoBase, f.undoBase[1:])
		f.undoBase = f.undoBase[:maxUndo-1]
	}
	f.undoBase = append(f.undoBase, baseSnapshot{
		disk:             f.disk,
		formatOnly:       f.formatOnly,
		text:             f.BaseText,
		exists:           f.BaseExists,
		unavailable:      f.BaseUnavailable,
		unavailableMsg:   f.BaseUnavailableMsg,
		externalConflict: f.ExternalConflict,
	})
}

// RejectHunkEdit computes the exact atomic ByteEdit on CurrText that reverts hunkIdx back to BaseText.
func (f *File) RejectHunkEdit(hunkIdx int) (ByteEdit, bool) {
	if f == nil || hunkIdx < 0 || hunkIdx >= len(f.Hunks) {
		return ByteEdit{}, false
	}
	h := f.Hunks[hunkIdx]
	if h.BaseByteStart < 0 || h.BaseByteEnd > len(f.BaseText) || h.CurrByteStart < 0 || h.CurrByteEnd > len(f.CurrText) {
		return ByteEdit{}, false
	}
	return ByteEdit{
		Start: h.CurrByteStart,
		End:   h.CurrByteEnd,
		Text:  f.BaseText[h.BaseByteStart:h.BaseByteEnd],
	}, true
}

// RejectAllEdit computes the single whole-file ByteEdit reverting CurrText back to BaseText.
func (f *File) RejectAllEdit() ByteEdit {
	return ByteEdit{
		Start: 0,
		End:   len(f.CurrText),
		Text:  f.BaseText,
	}
}

// ApplyByteEdit applies a ByteEdit to text (utility for tests and pure-data pipelines).
func ApplyByteEdit(src string, e ByteEdit) string {
	return src[:e.Start] + e.Text + src[e.End:]
}

// SessionSummary aggregates progress metrics across all files in a ReviewSession.
type SessionSummary struct {
	TotalFiles   int
	PendingFiles int
	PendingHunks int
	Added        int
	Removed      int
}

// Session holds an aggregated multi-file set of agent-modified files for review.
type Session struct {
	ID        string
	Source    Source
	AgentName string
	TurnID    string
	CreatedAt time.Time
	Files     []*File
	byPath    map[string]*File
}

func NewSession(id string, src Source, agentName string) *Session {
	return &Session{
		ID:        id,
		Source:    src,
		AgentName: agentName,
		CreatedAt: time.Now(),
		byPath:    make(map[string]*File),
	}
}

// FileByPath looks up a reviewed file by its cleaned path.
func (s *Session) FileByPath(absPath string) *File {
	if s == nil {
		return nil
	}
	return s.byPath[cleanKey(absPath)]
}

// UpsertFile adds a new file with its captured baseline or updates the current
// text of an existing reviewed file while preserving the original BaseText.
func (s *Session) UpsertFile(absPath, relPath, baseText string, baseExists bool, currText string, currExists bool, src Source, agentName string) *File {
	if s == nil {
		return nil
	}
	if s.byPath == nil {
		s.byPath = make(map[string]*File)
	}
	key := cleanKey(absPath)
	if existing := s.byPath[key]; existing != nil {
		if relPath != "" {
			existing.RelPath = relPath
		}
		if agentName != "" {
			existing.AgentName = agentName
		}
		existing.Recompute(currText, currExists)
		return existing
	}
	f := NewFile(absPath, relPath, baseText, baseExists, currText, currExists, src, agentName)
	s.byPath[key] = f
	s.Files = append(s.Files, f)
	s.sortFiles()
	return f
}

// AddPrebuiltFile inserts a precomputed *File into the session (replacing any
// entry with the same cleaned path).
func (s *Session) AddPrebuiltFile(f *File) {
	if s == nil || f == nil {
		return
	}
	if s.byPath == nil {
		s.byPath = make(map[string]*File)
	}
	key := cleanKey(f.AbsPath)
	if old := s.byPath[key]; old != nil {
		for i, cur := range s.Files {
			if cur == old {
				s.Files[i] = f
				s.byPath[key] = f
				s.sortFiles()
				return
			}
		}
	}
	s.byPath[key] = f
	s.Files = append(s.Files, f)
	s.sortFiles()
}

// RemoveFile removes a file from the review session (for instance after deleting a rejected new file).
func (s *Session) RemoveFile(absPath string) {
	if s == nil {
		return
	}
	key := cleanKey(absPath)
	target := s.byPath[key]
	if target == nil {
		return
	}
	delete(s.byPath, key)
	for i, f := range s.Files {
		if f == target {
			s.Files = append(s.Files[:i], s.Files[i+1:]...)
			break
		}
	}
}

// PruneClean drops files that no longer have any pending changes or conflicts.
func (s *Session) PruneClean() {
	if s == nil {
		return
	}
	kept := s.Files[:0]
	for _, f := range s.Files {
		if f.Pending() || f.ExternalConflict {
			kept = append(kept, f)
		} else {
			delete(s.byPath, cleanKey(f.AbsPath))
		}
	}
	s.Files = kept
}

// Summary computes live aggregate statistics across all files in the session.
func (s *Session) Summary() SessionSummary {
	if s == nil {
		return SessionSummary{}
	}
	var sum SessionSummary
	sum.TotalFiles = len(s.Files)
	for _, f := range s.Files {
		if f.Pending() || f.ExternalConflict {
			sum.PendingFiles++
		}
		sum.PendingHunks += len(f.Hunks)
		sum.Added += f.Added
		sum.Removed += f.Removed
	}
	return sum
}

func (s *Session) sortFiles() {
	sort.SliceStable(s.Files, func(i, j int) bool {
		return strings.ToLower(s.Files[i].RelPath) < strings.ToLower(s.Files[j].RelPath)
	})
}

func cleanKey(p string) string {
	if strings.HasPrefix(p, "/") {
		return filepath.ToSlash(filepath.Clean(p))
	}
	return filepath.Clean(p)
}
