package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"dodo/internal/agent"
	gitservice "dodo/internal/git"
	"dodo/internal/review"
	"dodo/internal/workspace"
)

// ReviewController tracks multi-file agent and git working-tree edits for a workspace,
// supporting hunk-level and file-level accept/reject with atomic disk writes.
//
// Baselines belong to one checkout (HEAD commit and branch). Every successful
// git status read is compared with that checkout; when it moved, by the
// workbench or a terminal, the session is rebuilt from the new HEAD instead
// of being recomputed, and Accept/Reject verify the checkout before acting.
type ReviewController struct {
	encodings  sync.Map // absolute path to last agent-written encoding
	mu         sync.RWMutex
	root       string
	backend    workspace.Backend
	session    *review.Session
	selfWrites *review.SelfWriteTracker
	onChange   func()
	// onCheckout reports the branch seen by a successful status read so the
	// manager can keep every task on this checkout labelled correctly.
	onCheckout func(branch string)
	// rebaseHolds counts in-flight checkout changes. While it is positive,
	// Accept, Reject and incremental refreshes are refused; each holder
	// releases exactly once through EndRebase, so one switch finishing can
	// never unfreeze the review for another that is still running.
	rebaseHolds int
	rebaseGen   uint64
	stateGen    uint64 // monotonic counter bumped on every session mutation
	// issues lists changed files that are not offered for review because
	// their baseline or working copy could not be read safely.
	issues []ReviewIssue
	// snap is the checkout the session's baselines belong to. mustConfirm is
	// set when baselines were dropped because git could not be read; the next
	// successful read rebuilds the session and records a new snap.
	snap        checkout
	mustConfirm bool
	// lastStatus stores the most recent git status read so the Git workbench can
	// display staged/unstaged badges and ahead/behind counts without extra git spawns.
	lastStatus gitservice.Status
}

// checkout identifies the commit and branch a set of baselines was taken from.
type checkout struct {
	known                bool
	head, branch         string
	detached, hasCommits bool
}

func checkoutOf(st gitservice.Status) checkout {
	return checkout{known: true, head: st.Head, branch: st.Branch, detached: st.Detached, hasCommits: st.HasCommits}
}

// ReviewIssue is a changed file left out of the review, or (with an empty
// Path) a failure to read the git status. Pressing g in the Diff pane retries.
type ReviewIssue struct {
	Path, Reason string
}

var (
	// ErrReviewReloading is returned while the review baseline is being rebuilt.
	ErrReviewReloading = errors.New("review baseline is reloading after a branch switch")
	// ErrCheckoutChanged is returned by Accept/Reject when HEAD or the branch
	// moved since the baselines were taken; the review has been rebuilt.
	ErrCheckoutChanged = errors.New("the checkout changed since this review was built; it was rebuilt, review it again")
	// ErrCheckoutUnverified is returned when a git checkout's state cannot be read.
	ErrCheckoutUnverified = errors.New("cannot confirm the current checkout")
	// ErrFileChanged is returned by Reject when the file on disk no longer
	// matches the reviewed snapshot.
	ErrFileChanged = errors.New("the file changed on disk since the last refresh; press g to refresh")
)

func NewReviewController(root string, backend workspace.Backend, onChange func()) *ReviewController {
	return &ReviewController{
		root:       filepath.Clean(root),
		backend:    backend,
		session:    review.NewSession("ws", review.SourceNativeAgent, "dodo"),
		selfWrites: review.NewSelfWriteTracker(0),
		onChange:   onChange,
	}
}

// RecordAgentWrite records an agent-initiated file edit into the review session.
func (r *ReviewController) RecordAgentWrite(absPath, oldText string, oldExists bool, newText string, agentName string) {
	r.recordWrite(agent.WriteOutcome{AbsPath: absPath, OldText: oldText, OldExists: oldExists, NewText: newText}, agentName)
}

func encKey(absPath string) string {
	p := filepath.Clean(absPath)
	if real, err := filepath.EvalSymlinks(p); err == nil && real != "" {
		return filepath.Clean(real)
	}
	dir := filepath.Dir(p)
	if realDir, err := filepath.EvalSymlinks(dir); err == nil && realDir != "" {
		return filepath.Clean(filepath.Join(realDir, filepath.Base(p)))
	}
	return p
}

func (r *ReviewController) recordWrite(out agent.WriteOutcome, agentName string) {
	absPath := out.AbsPath
	if r == nil || absPath == "" {
		return
	}
	r.bindCheckout(context.Background())
	rel := r.relPath(absPath)
	r.mu.Lock()
	f := r.session.UpsertFile(absPath, rel, out.OldText, out.OldExists, out.NewText, true, review.SourceNativeAgent, agentName)
	if out.Encoding != "" {
		r.encodings.Store(encKey(absPath), out.Encoding)
		f.RecordDiskWrite(out.OldText, out.OldRaw, out.OldEncoding, out.NewHash)
	}
	r.stateGen++
	r.mu.Unlock()
	if r.onChange != nil {
		r.onChange()
	}
}

// bindCheckout records the current checkout for a session that has none yet,
// so baselines recorded before the first git refresh are bound too.
func (r *ReviewController) bindCheckout(ctx context.Context) {
	if r.backend == nil {
		return
	}
	r.mu.RLock()
	bound := r.snap.known || r.mustConfirm
	r.mu.RUnlock()
	if bound {
		return
	}
	st, err := r.backend.GitReadStatus(ctx, r.root)
	if err != nil {
		return // not a git checkout (or unreadable): nothing to bind to
	}
	r.mu.Lock()
	if !r.snap.known && !r.mustConfirm {
		r.snap = checkoutOf(st)
	}
	r.mu.Unlock()
}

// RefreshFromGit reconciles the review session with git working-tree modifications
// so edits made by external CLI agents or shell commands are also reviewable.
// If the checkout moved since the baselines were taken, the session is rebuilt.
//
// All disk reads, git subprocesses, and Myers/word-diff computations execute
// outside r.mu so UI Draw() and branch switches never stall behind git I/O.
func (r *ReviewController) RefreshFromGit(ctx context.Context) error {
	if r == nil || r.backend == nil {
		return nil
	}
	for attempt := 0; attempt < 2; attempt++ {
		r.mu.RLock()
		if r.rebaseHolds > 0 {
			r.mu.RUnlock()
			return ErrReviewReloading
		}
		rebGen := r.rebaseGen
		r.mu.RUnlock()

		status, err := r.backend.GitReadStatus(ctx, r.root)
		if err != nil {
			r.mu.Lock()
			if r.rebaseHolds == 0 && r.rebaseGen == rebGen {
				r.issues = []ReviewIssue{{Reason: "git status: " + err.Error()}}
			}
			r.mu.Unlock()
			return err
		}

		r.mu.RLock()
		if r.rebaseHolds > 0 || r.rebaseGen != rebGen {
			r.mu.RUnlock()
			return ErrReviewReloading
		}
		stGen := r.stateGen
		cur := checkoutOf(status)
		rebuild := r.mustConfirm || (r.snap.known && r.snap != cur)
		var tracked map[string]trackedFileSnap
		if !rebuild && r.session != nil {
			tracked = make(map[string]trackedFileSnap, len(r.session.Files))
			for _, f := range r.session.Files {
				if f == nil {
					continue
				}
				tracked[f.AbsPath] = trackedFileSnap{
					rel:             f.RelPath,
					baseText:        f.BaseText,
					baseExists:      f.BaseExists,
					binary:          f.Binary,
					baseUnavailable: f.BaseUnavailable,
					ctxLines:        f.ContextLines,
				}
			}
		}
		r.mu.RUnlock()

		plan := r.prepareGitRefresh(ctx, status, rebuild, tracked)

		r.mu.Lock()
		if r.rebaseHolds > 0 || r.rebaseGen != rebGen {
			r.mu.Unlock()
			return ErrReviewReloading
		}
		if r.stateGen != stGen {
			// A concurrent RecordAgentWrite / Accept / Reject mutated the session
			// while we ran git I/O outside r.mu. Never overwrite it with stale
			// working-copy snapshots; retry once against the newer state.
			r.mu.Unlock()
			if ctx.Err() != nil {
				return ctx.Err()
			}
			continue
		}
		r.commitGitRefreshLocked(plan, rebuild, cur, status)
		r.stateGen++
		r.mu.Unlock()
		r.reportCheckout(status)
		if r.onChange != nil {
			r.onChange()
		}
		return nil
	}
	return nil
}

type trackedFileSnap struct {
	rel             string
	baseText        string
	baseExists      bool
	binary          bool
	baseUnavailable bool
	ctxLines        int
}

type preparedFileUpdate struct {
	absPath      string
	relPath      string
	snapBaseText string
	working      workingCopy
	diffRes      review.DiffResult
	hasDiff      bool
	prebuilt     *review.File
}

type gitRefreshPlan struct {
	updates []preparedFileUpdate
	issues  []ReviewIssue
}

func (r *ReviewController) prepareGitRefresh(ctx context.Context, status gitservice.Status, rebuild bool, tracked map[string]trackedFileSnap) gitRefreshPlan {
	var plan gitRefreshPlan
	seen := make(map[string]bool, len(status.Files))
	for _, gf := range status.Files {
		absPath := filepath.Join(r.root, filepath.FromSlash(gf.Path))
		seen[absPath] = true
		if !rebuild {
			if tf, ok := tracked[absPath]; ok {
				w := r.readWorkingWithHint(absPath, !rebuild)
				if w.err != nil {
					plan.issues = append(plan.issues, ReviewIssue{Path: tf.rel, Reason: w.err.Error()})
					plan.updates = append(plan.updates, preparedFileUpdate{absPath: absPath, relPath: tf.rel, working: w})
					continue
				}
				upd := preparedFileUpdate{
					absPath:      absPath,
					relPath:      tf.rel,
					snapBaseText: tf.baseText,
					working:      w,
				}
				if !tf.binary && !tf.baseUnavailable {
					ctxLines := tf.ctxLines
					if ctxLines <= 0 {
						ctxLines = review.DefaultContextLines
					}
					upd.diffRes = review.ComputeDiff(tf.baseText, w.text, ctxLines)
					upd.hasDiff = true
				}
				plan.updates = append(plan.updates, upd)
				continue
			}
		}
		w := r.readWorkingWithHint(absPath, !rebuild)
		if w.err != nil {
			plan.issues = append(plan.issues, ReviewIssue{Path: gf.Path, Reason: w.err.Error()})
			continue
		}
		baseText, baseExists, err := r.backend.GitReadReviewBase(ctx, r.root, gf.Path, status.HasCommits)
		if err != nil {
			plan.issues = append(plan.issues, ReviewIssue{Path: gf.Path, Reason: err.Error()})
			continue
		}
		f := review.NewFile(absPath, gf.Path, baseText, baseExists, w.text, w.exists, review.SourceWorkspaceGit, "git")
		plan.updates = append(plan.updates, preparedFileUpdate{
			absPath:  absPath,
			relPath:  gf.Path,
			working:  w,
			prebuilt: f,
		})
	}
	if !rebuild {
		for absPath, tf := range tracked {
			if seen[absPath] {
				continue
			}
			w := r.readWorkingWithHint(absPath, !rebuild)
			if w.err != nil {
				plan.issues = append(plan.issues, ReviewIssue{Path: tf.rel, Reason: w.err.Error()})
				plan.updates = append(plan.updates, preparedFileUpdate{absPath: absPath, relPath: tf.rel, working: w})
				continue
			}
			upd := preparedFileUpdate{
				absPath:      absPath,
				relPath:      tf.rel,
				snapBaseText: tf.baseText,
				working:      w,
			}
			if !tf.binary && !tf.baseUnavailable {
				ctxLines := tf.ctxLines
				if ctxLines <= 0 {
					ctxLines = review.DefaultContextLines
				}
				upd.diffRes = review.ComputeDiff(tf.baseText, w.text, ctxLines)
				upd.hasDiff = true
			}
			plan.updates = append(plan.updates, upd)
		}
	}
	return plan
}

func (r *ReviewController) commitGitRefreshLocked(plan gitRefreshPlan, rebuild bool, cur checkout, status gitservice.Status) {
	if rebuild {
		r.encodings.Clear()
		r.session = review.NewSession("ws", review.SourceNativeAgent, "dodo")
	}
	r.issues = append([]ReviewIssue(nil), plan.issues...)
	for _, upd := range plan.updates {
		if upd.prebuilt != nil {
			if !rebuild {
				if existing := r.session.FileByPath(upd.absPath); existing != nil {
					existing.Recompute(upd.working.text, upd.working.exists)
					if upd.working.exists {
						existing.SyncWorkingHash(upd.working.hash)
					} else {
						existing.ClearFormatChange()
					}
					continue
				}
			}
			r.session.AddPrebuiltFile(upd.prebuilt)
			continue
		}
		if upd.working.err != nil {
			r.session.RemoveFile(upd.absPath)
			continue
		}
		if f := r.session.FileByPath(upd.absPath); f != nil {
			if upd.hasDiff && f.BaseText == upd.snapBaseText && !f.Binary && !f.BaseUnavailable {
				f.ApplyDiff(upd.working.text, upd.working.exists, upd.diffRes)
			} else {
				f.Recompute(upd.working.text, upd.working.exists)
			}
			if upd.working.exists {
				f.SyncWorkingHash(upd.working.hash)
			} else {
				f.ClearFormatChange()
			}
		}
	}
	r.session.PruneClean()
	r.snap, r.mustConfirm = cur, false
	r.lastStatus = status
}

// GitStatus returns a snapshot of the most recently read git status for this workspace.
func (r *ReviewController) GitStatus() gitservice.Status {
	if r == nil {
		return gitservice.Status{}
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	st := r.lastStatus
	if len(st.Files) > 0 {
		st.Files = append([]gitservice.File(nil), st.Files...)
	}
	return st
}

// GitFileStatus returns the git status entry for relPath from the last status read.
func (r *ReviewController) GitFileStatus(relPath string) (gitservice.File, bool) {
	if r == nil || relPath == "" {
		return gitservice.File{}, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, gf := range r.lastStatus.Files {
		if gf.Path == relPath {
			return gf, true
		}
	}
	return gitservice.File{}, false
}

func (r *ReviewController) reportCheckout(status gitservice.Status) {
	if r.onCheckout != nil && status.Branch != "" {
		r.onCheckout(status.Branch)
	}
}

// workingCopy is one read of a working-tree file. err is set when the file
// exists but is binary, too large or unreadable.
type workingCopy struct {
	hash   [32]byte
	format workspace.TextFormat
	text   string
	exists bool
	err    error
}

func (r *ReviewController) readWorking(absPath string) workingCopy {
	return r.readWorkingWithHint(absPath, true)
}

func (r *ReviewController) readWorkingWithHint(absPath string, useHint bool) workingCopy {
	_, data, exists, st, err := r.backend.FileStore().OpenData(absPath)
	if err != nil {
		if os.IsNotExist(err) {
			return workingCopy{}
		}
		return workingCopy{err: fmt.Errorf("read: %w", err)}
	}
	if !exists {
		return workingCopy{}
	}
	var name string
	if useHint {
		hint, _ := r.encodings.Load(encKey(absPath))
		name, _ = hint.(string)
	}
	if len(data) > gitservice.MaxGutterBytes {
		return workingCopy{exists: true, err: gitservice.ErrBaseNotText}
	}
	txt, format, decodeErr := workspace.DecodeFile(data, name)
	if decodeErr != nil && name != "" && name != "auto" {
		txt, format, decodeErr = workspace.DecodeFile(data, "auto")
	}
	if decodeErr != nil {
		return workingCopy{exists: true, err: gitservice.ErrBaseNotText}
	}

	return workingCopy{text: txt, exists: true, hash: st.Hash, format: format}
}

// Issues returns the changed files that are currently left out of the review.
func (r *ReviewController) Issues() []ReviewIssue {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return append([]ReviewIssue(nil), r.issues...)
}

// BeginRebase freezes the review session before the checkout changes HEAD.
// It waits for an in-flight refresh, which holds the lock, to finish first.
// Every call must be paired with exactly one EndRebase.
func (r *ReviewController) BeginRebase() {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.rebaseHolds++
	r.rebaseGen++
	r.stateGen++
	r.mu.Unlock()
	if r.onChange != nil {
		r.onChange()
	}
}

// EndRebase releases one BeginRebase hold. With rebuild it first discards
// every tracked baseline and reloads the uncommitted working-tree changes
// against the current HEAD; use it after HEAD moved, because old baselines
// would otherwise be written back by Reject. The session stays frozen while
// the rebuild runs and while other holds remain.
func (r *ReviewController) EndRebase(ctx context.Context, rebuild bool) error {
	if r == nil {
		return nil
	}
	var err error
	if rebuild {
		err = r.rebuildFromGit(ctx)
	}
	r.mu.Lock()
	if r.rebaseHolds > 0 {
		r.rebaseHolds--
	}
	r.mu.Unlock()
	if r.onChange != nil {
		r.onChange()
	}
	return err
}

func (r *ReviewController) rebuildFromGit(ctx context.Context) error {
	if r.backend == nil {
		return nil
	}
	r.mu.RLock()
	gen := r.rebaseGen
	r.mu.RUnlock()
	status, err := r.backend.GitReadStatus(ctx, r.root)
	if err != nil {
		r.mu.Lock()
		if r.rebaseGen != gen {
			r.mu.Unlock()
			return ErrReviewReloading
		}
		// The old baselines are wrong for the new HEAD whatever happens next:
		// clear them, and rebuild on the next successful status read.
		r.encodings.Clear()
		r.session = review.NewSession("ws", review.SourceNativeAgent, "dodo")
		r.issues = []ReviewIssue{{Reason: "git status: " + err.Error()}}
		r.snap, r.mustConfirm = checkout{}, true
		r.stateGen++
		r.mu.Unlock()
		return err
	}
	r.encodings.Clear()
	plan := r.prepareGitRefresh(ctx, status, true, nil)
	r.mu.Lock()
	if r.rebaseGen != gen {
		r.mu.Unlock()
		return ErrReviewReloading
	}
	r.commitGitRefreshLocked(plan, true, checkoutOf(status), status)
	r.stateGen++
	r.mu.Unlock()
	r.reportCheckout(status)
	return nil
}

// Reloading reports whether the baseline is being rebuilt after a checkout change.
func (r *ReviewController) Reloading() bool {
	if r == nil {
		return false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.rebaseHolds > 0
}

// verifyCheckout confirms that HEAD and the branch still match the checkout
// the baselines were taken from. If they moved, the session is rebuilt and
// ErrCheckoutChanged is returned so the caller does not act on stale hunks.
func (r *ReviewController) verifyCheckout(ctx context.Context) error {
	if r.backend == nil {
		return nil
	}
	r.mu.RLock()
	snap, mustConfirm, holds := r.snap, r.mustConfirm, r.rebaseHolds
	r.mu.RUnlock()
	if holds > 0 {
		return ErrReviewReloading
	}
	status, err := r.backend.GitReadStatus(ctx, r.root)
	if err != nil {
		if snap.known || mustConfirm {
			return fmt.Errorf("%w: %v", ErrCheckoutUnverified, err)
		}
		return nil // not a git checkout: agent baselines need no binding
	}
	cur := checkoutOf(status)
	if !snap.known && !mustConfirm {
		r.mu.Lock()
		if !r.snap.known && !r.mustConfirm {
			r.snap = cur
		}
		r.mu.Unlock()
		return nil
	}
	if mustConfirm || snap != cur {
		if err := r.RefreshFromGit(ctx); err != nil {
			return err
		}
		return ErrCheckoutChanged
	}
	return nil
}

func (r *ReviewController) relPath(absPath string) string {
	if rel, err := filepath.Rel(r.root, absPath); err == nil && !strings.HasPrefix(rel, "..") {
		return filepath.ToSlash(rel)
	}
	return filepath.ToSlash(absPath)
}

// Summary returns aggregate pending file/hunk/line counts.
func (r *ReviewController) Summary() review.SessionSummary {
	if r == nil {
		return review.SessionSummary{}
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.session.Summary()
}

// Files returns a race-safe snapshot slice of tracked review files.
func (r *ReviewController) Files() []*review.File {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*review.File, len(r.session.Files))
	for i, f := range r.session.Files {
		out[i] = f.Clone()
	}
	return out
}

// AcceptHunk accepts one hunk in fileIdx, moving the baseline forward.
// It reports false with an error when the checkout moved or cannot be confirmed.
func (r *ReviewController) AcceptHunk(fileIdx, hunkIdx int) (bool, error) {
	return r.acceptByIdx(fileIdx, func(f *review.File) bool { return f.AcceptHunk(hunkIdx) })
}

// AcceptFile accepts all pending hunks in fileIdx.
func (r *ReviewController) AcceptFile(fileIdx int) (bool, error) {
	return r.acceptByIdx(fileIdx, func(f *review.File) bool { return f.AcceptAll() })
}

// AcceptHunkByPath accepts one hunk in the file identified by absPath and
// expectedRev (if non-zero), eliminating index-shift TOCTOU races on async UI actions.
func (r *ReviewController) AcceptHunkByPath(absPath string, expectedRev uint64, hunkIdx int) (bool, error) {
	return r.acceptByPath(absPath, expectedRev, func(f *review.File) bool { return f.AcceptHunk(hunkIdx) })
}

// AcceptFileByPath accepts all pending hunks in the file identified by absPath
// and expectedRev (if non-zero).
func (r *ReviewController) AcceptFileByPath(absPath string, expectedRev uint64) (bool, error) {
	return r.acceptByPath(absPath, expectedRev, func(f *review.File) bool { return f.AcceptAll() })
}

// UndoAcceptByPath restores the previous baseline snapshot for absPath (if any
// AcceptHunk/AcceptFile undo state exists on the reviewed file).
func (r *ReviewController) UndoAcceptByPath(absPath string, expectedRev uint64) (bool, error) {
	return r.acceptByPath(absPath, expectedRev, func(f *review.File) bool { return f.UndoAccept() })
}

func (r *ReviewController) acceptByIdx(fileIdx int, apply func(*review.File) bool) (bool, error) {
	if r == nil {
		return false, nil
	}
	if err := r.verifyCheckout(context.Background()); err != nil {
		return false, err
	}
	r.mu.Lock()
	if r.rebaseHolds > 0 {
		r.mu.Unlock()
		return false, ErrReviewReloading
	}
	if fileIdx < 0 || fileIdx >= len(r.session.Files) {
		r.mu.Unlock()
		return false, nil
	}
	ok := apply(r.session.Files[fileIdx])
	if ok {
		r.session.PruneClean()
		r.stateGen++
	}
	r.mu.Unlock()
	if ok && r.onChange != nil {
		r.onChange()
	}
	return ok, nil
}

func (r *ReviewController) acceptByPath(absPath string, expectedRev uint64, apply func(*review.File) bool) (bool, error) {
	if r == nil || absPath == "" {
		return false, nil
	}
	if err := r.verifyCheckout(context.Background()); err != nil {
		return false, err
	}
	r.mu.Lock()
	if r.rebaseHolds > 0 {
		r.mu.Unlock()
		return false, ErrReviewReloading
	}
	f := r.session.FileByPath(absPath)
	if f == nil || (expectedRev != 0 && f.Rev != expectedRev) {
		r.mu.Unlock()
		return false, ErrFileChanged
	}
	ok := apply(f)
	if ok {
		r.session.PruneClean()
		r.stateGen++
	}
	r.mu.Unlock()
	if ok && r.onChange != nil {
		r.onChange()
	}
	return ok, nil
}

// RejectHunk reverts a single hunk back to its baseline on disk.
func (r *ReviewController) RejectHunk(fileIdx, hunkIdx int) error {
	return r.reject(fileIdx, "", 0, func(f *review.File) (string, bool, bool) {
		edit, ok := f.RejectHunkEdit(hunkIdx)
		if !ok {
			return "", false, false
		}
		return review.ApplyByteEdit(f.CurrText, edit), true, true
	})
}

// RejectFile reverts the entire file back to its baseline (or deletes it if newly created).
func (r *ReviewController) RejectFile(fileIdx int) error {
	return r.reject(fileIdx, "", 0, func(f *review.File) (string, bool, bool) {
		return f.BaseText, f.BaseExists, true
	})
}

// RejectHunkByPath reverts a single hunk in the file identified by absPath and
// expectedRev (if non-zero) so shifted indices can never overwrite the wrong file.
func (r *ReviewController) RejectHunkByPath(absPath string, expectedRev uint64, hunkIdx int) error {
	return r.reject(-1, absPath, expectedRev, func(f *review.File) (string, bool, bool) {
		edit, ok := f.RejectHunkEdit(hunkIdx)
		if !ok {
			return "", false, false
		}
		return review.ApplyByteEdit(f.CurrText, edit), true, true
	})
}

// RejectFileByPath reverts the entire file identified by absPath and expectedRev.
func (r *ReviewController) RejectFileByPath(absPath string, expectedRev uint64) error {
	return r.reject(-1, absPath, expectedRev, func(f *review.File) (string, bool, bool) {
		return f.BaseText, f.BaseExists, true
	})
}

// reject writes the text chosen by plan back to disk after verifying that the
// checkout and the file on disk still match what was reviewed.
func (r *ReviewController) reject(fileIdx int, targetPath string, expectedRev uint64, plan func(*review.File) (text string, exists, ok bool)) error {
	if r == nil {
		return nil
	}
	if err := r.verifyCheckout(context.Background()); err != nil {
		return err
	}
	r.mu.Lock()
	if r.rebaseHolds > 0 {
		r.mu.Unlock()
		return ErrReviewReloading
	}
	var f *review.File
	if targetPath != "" {
		f = r.session.FileByPath(targetPath)
		if f == nil || (expectedRev != 0 && f.Rev != expectedRev) {
			r.mu.Unlock()
			return ErrFileChanged
		}
	} else {
		if fileIdx < 0 || fileIdx >= len(r.session.Files) {
			r.mu.Unlock()
			return nil
		}
		f = r.session.Files[fileIdx]
	}
	absPath, snapText, snapExists := f.AbsPath, f.CurrText, f.CurrExists
	newText, newExists, ok := plan(f)
	raw, encoding, restore := f.OriginalBytes(newText)
	if ok {
		// Invalidate any in-flight RefreshFromGit snapshot started before this Reject.
		r.stateGen++
	}
	r.mu.Unlock()
	if !ok {
		return nil
	}

	// Never write over content the review has not seen (e.g. the file became
	// binary or was edited after the last refresh).
	w := r.readWorking(absPath)
	if w.err != nil || w.exists != snapExists || (w.exists && w.text != snapText) {
		return ErrFileChanged
	}
	if newExists && !restore {
		var err error
		raw, err = w.format.Encode(w.text, newText)
		if err != nil {
			return err
		}
	}
	if err := r.writeReviewData(absPath, raw, newExists, w); err != nil {
		return err
	}
	r.mu.Lock()
	if !newExists {
		r.encodings.Delete(encKey(absPath))
	} else if restore {
		r.encodings.Store(encKey(absPath), encoding)
	}
	if tf := r.session.FileByPath(absPath); tf != nil {
		if restore {
			tf.ClearFormatChange()
		}
		tf.Recompute(newText, newExists)
		r.session.PruneClean()
	}
	r.stateGen++
	r.mu.Unlock()
	if r.onChange != nil {
		r.onChange()
	}
	return nil
}

func (r *ReviewController) writeReviewData(absPath string, encoded []byte, shouldExist bool, expected workingCopy) error {
	if !shouldExist {
		err := os.Remove(absPath)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if inv, ok := r.backend.(workspace.SearchCacheInvalidator); ok {
			inv.InvalidateSearchCache([]string{absPath}, true)
		}
		return nil
	}
	r.selfWrites.Record(absPath, encoded)
	_, err := r.backend.FileStore().SaveData(absPath, encoded, expected.hash, expected.exists, false)
	if errors.Is(err, workspace.ErrConflict) {
		return ErrFileChanged
	}
	if err != nil {
		return err
	}
	if inv, ok := r.backend.(workspace.SearchCacheInvalidator); ok {
		inv.InvalidateSearchCache([]string{absPath}, !expected.exists)
	}
	return nil
}
