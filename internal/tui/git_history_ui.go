package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"dodo/internal/core"
	gitservice "dodo/internal/git"
	"dodo/internal/review"
	"dodo/internal/syntax"
	"github.com/gdamore/tcell/v3"
)

const historyPageSize = 50

type commitDiffRowsKey struct {
	split   bool
	palette Palette
	ascii   bool
}

type commitCompareCache struct {
	seq     uint64
	loading bool
	comp    gitservice.Comparison
	file    *review.File
	err     error

	synReady      bool
	oldSynLines   [][]syntax.Span
	newSynLines   [][]syntax.Span
	rowsCached    bool
	rowsKey       commitDiffRowsKey
	cachedSplit   []splitDiffRow
	cachedUnified []unifiedRow
}

type gitHistoryState struct {
	commitsSeq     uint64
	commitsLoading bool
	commitsFetched bool
	commitsLimit   int
	commits        []gitservice.Revision
	commitsErr     error

	branchesSeq     uint64
	branchesLoading bool
	branchesFetched bool
	branches        []gitservice.Branch
	mergeInProgress bool
	branchesErr     error

	stashesSeq     uint64
	stashesLoading bool
	stashesFetched bool
	stashes        []gitservice.StashEntry
	stashesErr     error

	comparisons map[string]*commitCompareCache
}

func (a *App) historyStateFor(root string) *gitHistoryState {
	if a.historyStates == nil {
		a.historyStates = map[string]*gitHistoryState{}
	}
	st := a.historyStates[root]
	if st == nil {
		st = &gitHistoryState{
			commitsLimit: historyPageSize,
			comparisons:  map[string]*commitCompareCache{},
		}
		a.historyStates[root] = st
	}
	return st
}

func (a *App) invalidateHistoryState(root string) {
	if st := a.historyStates[root]; st != nil {
		st.commitsSeq++
		st.commitsLoading = false
		st.commitsFetched = false
		st.branchesSeq++
		st.branchesLoading = false
		st.branchesFetched = false
		st.stashesSeq++
		st.stashesLoading = false
		st.stashesFetched = false
		clear(st.comparisons)
	}
}

func (a *App) hasLoadingHistory() bool {
	for _, st := range a.historyStates {
		if st == nil {
			continue
		}
		if st.commitsLoading || st.branchesLoading || st.stashesLoading {
			return true
		}
		for _, c := range st.comparisons {
			if c != nil && c.loading {
				return true
			}
		}
	}
	return false
}

func (a *App) ensureGitHistory(ws *core.Workspace, v *diffPaneView) {
	if ws == nil {
		return
	}
	st := a.historyStateFor(ws.Root)
	switch v.histSub {
	case historySubCommits:
		if !st.commitsFetched && !st.commitsLoading {
			a.fetchGitCommits(ws.Root, st.commitsLimit)
		}
	case historySubBranches:
		if !st.branchesFetched && !st.branchesLoading {
			a.fetchGitBranchesForTab(ws.Root)
		}
	case historySubStashes:
		if !st.stashesFetched && !st.stashesLoading {
			a.fetchGitStashes(ws.Root)
		}
	}
}

func (a *App) fetchGitCommits(root string, limit int) {
	st := a.historyStateFor(root)
	st.commitsSeq = a.nextPRSeq()
	st.commitsLoading = true
	st.commitsLimit = limit
	seq := st.commitsSeq
	backend := a.mgr.Backend()
	a.spawnBG(func(bgCtx context.Context) {
		ctx, cancel := context.WithTimeout(bgCtx, 15*time.Second)
		defer cancel()
		revs, err := backend.GitLog(ctx, root, "", limit)
		if bgCtx.Err() != nil {
			return
		}
		a.Post(func() {
			cur := a.historyStateFor(root)
			if cur.commitsSeq != seq {
				return
			}
			cur.commitsLoading = false
			cur.commitsFetched = true
			cur.commits = revs
			cur.commitsErr = err
		})
	})
}

func (a *App) fetchGitBranchesForTab(root string) {
	st := a.historyStateFor(root)
	st.branchesSeq = a.nextPRSeq()
	st.branchesLoading = true
	seq := st.branchesSeq
	backend := a.mgr.Backend()
	a.spawnBG(func(bgCtx context.Context) {
		ctx, cancel := context.WithTimeout(bgCtx, 10*time.Second)
		defer cancel()
		branches, err := backend.GitBranches(ctx, root)
		merging := backend.GitMergeInProgress(ctx, root)
		if bgCtx.Err() != nil {
			return
		}
		a.Post(func() {
			cur := a.historyStateFor(root)
			if cur.branchesSeq != seq {
				return
			}
			cur.branchesLoading = false
			cur.branchesFetched = true
			cur.branches = branches
			cur.mergeInProgress = merging
			cur.branchesErr = err
		})
	})
}

func (a *App) fetchGitStashes(root string) {
	st := a.historyStateFor(root)
	st.stashesSeq = a.nextPRSeq()
	st.stashesLoading = true
	seq := st.stashesSeq
	backend := a.mgr.Backend()
	a.spawnBG(func(bgCtx context.Context) {
		ctx, cancel := context.WithTimeout(bgCtx, 10*time.Second)
		defer cancel()
		entries, err := backend.GitListStashes(ctx, root)
		if bgCtx.Err() != nil {
			return
		}
		a.Post(func() {
			cur := a.historyStateFor(root)
			if cur.stashesSeq != seq {
				return
			}
			cur.stashesLoading = false
			cur.stashesFetched = true
			cur.stashes = entries
			cur.stashesErr = err
		})
	})
}

func (a *App) ensureCommitComparison(root, hash string, cf gitservice.CommitFile) *commitCompareCache {
	st := a.historyStateFor(root)
	key := hash + "\x00" + cf.Path
	if c, ok := st.comparisons[key]; ok {
		return c
	}
	if len(st.comparisons) > 48 {
		st.comparisons = map[string]*commitCompareCache{}
	}
	c := &commitCompareCache{seq: a.nextPRSeq(), loading: true}
	st.comparisons[key] = c
	seq := c.seq
	backend := a.mgr.Backend()
	a.spawnBG(func(bgCtx context.Context) {
		ctx, cancel := context.WithTimeout(bgCtx, 15*time.Second)
		defer cancel()
		comp, err := backend.GitCompareRevision(ctx, root, hash, cf)
		var rf *review.File
		if err == nil && !comp.Binary {
			rf = review.NewFile(cf.Path, cf.Path, comp.Old, cf.Status != "A", comp.New, cf.Status != "D", review.SourceWorkspaceGit, "git")
		}
		if bgCtx.Err() != nil {
			return
		}
		a.Post(func() {
			cur := a.historyStateFor(root).comparisons[key]
			if cur == nil || cur.seq != seq {
				return
			}
			cur.loading = false
			cur.comp = comp
			cur.file = rf
			cur.err = err
		})
	})
	return c
}

// openHistoryView focuses the Git workbench pane and switches it to the History tab.
func (a *App) openHistoryView() {
	p := a.focusKind(core.PaneDiff)
	ws := a.currentWorkspace()
	if p == nil || ws == nil {
		return
	}
	a.SyncFocusWithActivePane()
	v := a.diffView(p.ID)
	a.setWorkbenchTab(ws, v, gitTabHistory)
}

func (a *App) drawGitHistoryTab(ws *core.Workspace, r core.Rect, v *diffPaneView, focused bool) {
	a.fill(r, a.styles.Base)
	if r.W < 10 || r.H < 4 {
		return
	}
	a.ensureGitHistory(ws, v)
	st := a.historyStateFor(ws.Root)

	// Sub-tab bar: Commits | Branches | Stashes + Filter + Actions
	barR := core.Rect{X: r.X, Y: r.Y, W: r.W, H: 1}
	a.fill(barR, a.styles.Raised)
	x := r.X + 1
	subPill := func(label string, active bool, onClick func()) {
		ps := a.styles.Raised.Foreground(a.palette.Muted)
		if active {
			ps = a.styles.AccentPill
		}
		if x+displayWidth(label) > r.X+r.W-2 {
			return
		}
		w := a.drawPill(x, r.Y, label, ps)
		a.registerClick(core.Rect{X: x, Y: r.Y, W: w, H: 1}, onClick)
		x += w + 1
	}
	subPill(" Commits ", v.histSub == historySubCommits, func() {
		v.histSub = historySubCommits
		v.histFocus = 0
		a.ensureGitHistory(ws, v)
	})
	subPill(" Branches ", v.histSub == historySubBranches, func() {
		v.histSub = historySubBranches
		v.histFocus = 0
		a.ensureGitHistory(ws, v)
	})
	subPill(" Stashes ", v.histSub == historySubStashes, func() {
		v.histSub = historySubStashes
		v.histFocus = 0
		a.ensureGitHistory(ws, v)
	})

	// Right-aligned quick action for the active sub-tab
	rx := r.X + r.W - 1
	switch v.histSub {
	case historySubBranches:
		lbl := " +New Branch "
		if pw := displayWidth(lbl); rx-pw > x+4 {
			rx -= pw
			a.drawPill(rx, r.Y, lbl, a.styles.Surface.Foreground(a.palette.Success))
			a.registerClick(core.Rect{X: rx, Y: r.Y, W: pw, H: 1}, func() {
				a.openCreateBranchModal(ws, "")
			})
			rx--
		}
		if st.mergeInProgress {
			abLbl := " Abort Merge "
			if pw := displayWidth(abLbl); rx-pw > x+4 {
				rx -= pw
				a.drawPill(rx, r.Y, abLbl, a.styles.WarningPill)
				a.registerClick(core.Rect{X: rx, Y: r.Y, W: pw, H: 1}, func() {
					a.confirmAbortMerge(ws)
				})
				rx--
			}
		}
	case historySubStashes:
		lbl := " +Stash Push "
		if pw := displayWidth(lbl); rx-pw > x+4 {
			rx -= pw
			a.drawPill(rx, r.Y, lbl, a.styles.Surface.Foreground(a.palette.Success))
			a.registerClick(core.Rect{X: rx, Y: r.Y, W: pw, H: 1}, func() {
				a.openStashPushModal(ws)
			})
			rx--
		}
	}

	if v.histFilterOn && rx-x > 6 {
		pw := a.put(x, r.Y, rx-x, "/ ", a.styles.Raised.Foreground(a.palette.Accent).Bold(true))
		cx := v.histFilterInput.Render(a, x+pw, r.Y, max(1, rx-x-pw), a.styles.Raised, a.styles.Raised.Foreground(a.palette.Disabled), "filter…", false)
		if focused && a.screen != nil && a.modal == nil && a.formModal == nil {
			a.screen.ShowCursor(cx, r.Y)
		}
	} else if v.histFilterQuery != "" && rx-x > 6 {
		a.put(x, r.Y, rx-x, a.fit("Filter: "+v.histFilterQuery+" [Esc]", rx-x), a.styles.Raised.Foreground(a.palette.Accent))
	}

	body := core.Rect{X: r.X, Y: r.Y + 1, W: r.W, H: max(0, r.H-2)}
	hintR := core.Rect{X: r.X, Y: r.Y + r.H - 1, W: r.W, H: 1}
	a.fill(hintR, a.styles.Raised)

	var hint string
	switch v.histSub {
	case historySubCommits:
		a.drawHistoryCommits(ws, body, st, v, focused)
		hint = "j/k nav · Tab switch pane · v split · m load more · / filter · b branches · z stashes · g refresh"
	case historySubBranches:
		a.drawHistoryBranches(ws, body, st, v, focused)
		hint = "Enter switch · n new · r rename · d delete · m merge · / filter · h commits · z stashes · g refresh"
	case historySubStashes:
		a.drawHistoryStashes(ws, body, st, v, focused)
		hint = "n push · p pop · a apply · d drop · h commits · b branches · g refresh"
	}
	if v.histFilterOn {
		hint = "Filter: type query · Enter apply · Esc clear"
	}
	a.put(hintR.X+1, hintR.Y, max(0, hintR.W-2), a.fit(a.cleanASCII(hint), max(0, hintR.W-2)), a.styles.Raised.Foreground(a.palette.Muted))
}

func filterCommits(revs []gitservice.Revision, query string) []gitservice.Revision {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return revs
	}
	var out []gitservice.Revision
	for _, rv := range revs {
		if strings.Contains(strings.ToLower(rv.Hash), q) ||
			strings.Contains(strings.ToLower(rv.Subject), q) ||
			strings.Contains(strings.ToLower(rv.Author), q) ||
			strings.Contains(strings.ToLower(rv.Refs), q) {
			out = append(out, rv)
		}
	}
	return out
}

func (a *App) drawHistoryCommits(ws *core.Workspace, r core.Rect, st *gitHistoryState, v *diffPaneView, focused bool) {
	if r.W < 8 || r.H < 3 {
		return
	}
	muted := a.styles.Base.Foreground(a.palette.Muted)
	if !st.commitsFetched && st.commitsLoading {
		a.put(r.X+2, r.Y+1, max(0, r.W-4), spinnerGlyph(a.animFrame, a.ascii)+" Loading commit history"+a.ellipsis(), muted)
		return
	}
	if st.commitsErr != nil {
		a.put(r.X+2, r.Y+1, max(0, r.W-4), a.fit(a.warnGlyph()+" "+st.commitsErr.Error(), max(0, r.W-4)), a.styles.Warning)
		return
	}
	commits := filterCommits(st.commits, v.histFilterQuery)
	if len(commits) == 0 {
		a.put(r.X+2, r.Y+1, max(0, r.W-4), "No commits found.", muted)
		return
	}
	if v.histCommitIdx >= len(commits) {
		v.histCommitIdx = len(commits) - 1
	}
	if v.histCommitIdx < 0 {
		v.histCommitIdx = 0
	}

	narrow := r.W < 64
	if narrow && v.histFocus > 0 {
		a.drawCommitDetail(ws, r, commits[v.histCommitIdx], v, focused, true)
		return
	}
	leftW := r.W
	if !narrow {
		leftW = min(44, max(28, r.W*2/5))
	}
	listR := core.Rect{X: r.X, Y: r.Y, W: leftW, H: r.H}
	v.histListRect = listR
	a.fill(listR, a.styles.Surface)

	hdrSt := a.styles.Surface.Foreground(a.palette.Muted).Bold(true)
	if focused && v.histFocus == 0 {
		hdrSt = a.styles.Surface.Foreground(a.palette.Accent).Bold(true)
	}
	a.put(listR.X+1, listR.Y, max(0, listR.W-2), a.fit(fmt.Sprintf("COMMITS (%d)", len(commits)), max(0, listR.W-2)), hdrSt)

	rowsH := max(0, listR.H-1)
	if !v.histCommitManualScr {
		if v.histCommitIdx < v.histCommitScr {
			v.histCommitScr = v.histCommitIdx
		}
		if rowsH > 0 && v.histCommitIdx >= v.histCommitScr+rowsH {
			v.histCommitScr = v.histCommitIdx - rowsH + 1
		}
	}
	maxScr := max(0, len(commits)-rowsH)
	if v.histCommitScr > maxScr {
		v.histCommitScr = maxScr
	}

	contentW := max(1, listR.W-1)
	for row := 0; row < min(rowsH, len(commits)-v.histCommitScr); row++ {
		idx := v.histCommitScr + row
		rv := commits[idx]
		y := listR.Y + 1 + row
		rowR := core.Rect{X: listR.X, Y: y, W: contentW, H: 1}
		rowSt := a.styles.Surface
		hashSt := a.styles.Surface.Foreground(a.palette.Warning)
		if idx == v.histCommitIdx {
			rowSt = a.styles.Selection.Bold(true)
			hashSt = a.styles.Selection.Foreground(a.palette.Accent).Bold(true)
			a.fill(rowR, rowSt)
		}
		shortHash := rv.Hash[:min(7, len(rv.Hash))]
		px := listR.X + 1
		px += a.put(px, y, 8, shortHash+" ", hashSt)
		if rv.Refs != "" && contentW > 24 {
			refTag := "(" + a.fit(rv.Refs, min(16, contentW/3)) + ") "
			px += a.put(px, y, max(0, listR.X+contentW-px), refTag, rowSt.Foreground(a.palette.Info))
		}
		rem := max(0, listR.X+contentW-px-1)
		if rem > 0 {
			a.put(px, y, rem, a.fit(rv.Subject, rem), rowSt)
		}
		ci := idx
		a.registerClick(rowR, func() {
			if v.histCommitIdx != ci {
				v.histCommitIdx = ci
				v.histFileIdx = 0
				v.histFileScr = 0
				v.histDiffScr = 0
			}
			v.histFocus = 1
		})
	}
	a.drawScrollbar(listR.X+listR.W-1, listR.Y+1, rowsH, len(commits), v.histCommitScr, rowsH)

	if !narrow {
		g := a.glyphs()
		for y := r.Y; y < r.Y+r.H; y++ {
			a.put(r.X+leftW, y, 1, g.v, a.styles.Border)
		}
		detailR := core.Rect{X: r.X + leftW + 1, Y: r.Y, W: r.W - leftW - 1, H: r.H}
		a.drawCommitDetail(ws, detailR, commits[v.histCommitIdx], v, focused, false)
	}
}

func (a *App) drawCommitDetail(ws *core.Workspace, r core.Rect, rv gitservice.Revision, v *diffPaneView, focused bool, narrow bool) {
	if r.W < 8 || r.H < 4 {
		return
	}
	a.fill(r, a.styles.Base)
	y := r.Y
	x := r.X + 1
	w := max(1, r.W-2)

	// Commit header
	hdrR := core.Rect{X: r.X, Y: y, W: r.W, H: 1}
	a.fill(hdrR, a.styles.Raised)
	hx := r.X + 1
	if narrow {
		back := " " + a.arrowLeft() + " Commits "
		bw := a.drawPill(hx, y, back, a.styles.Surface.Foreground(a.palette.Accent).Bold(true))
		a.registerClick(core.Rect{X: hx, Y: y, W: bw, H: 1}, func() { v.histFocus = 0 })
		hx += bw + 1
	}
	shortHash := rv.Hash[:min(9, len(rv.Hash))]
	a.put(hx, y, max(0, r.X+r.W-hx-1), a.fit(shortHash+"  "+rv.Subject, max(0, r.X+r.W-hx-1)), a.styles.Raised.Bold(true))
	y++

	meta := fmt.Sprintf("%s · %s", rv.Author, fallback(rv.Date, rv.Age))
	if rv.Refs != "" {
		meta += " · " + rv.Refs
	}
	a.put(x, y, w, a.fit(a.cleanASCII(meta), w), a.styles.Base.Foreground(a.palette.Muted))
	y++

	// Changed files list (capped at ~30% of height and never exceeding remaining rows)
	availH := max(1, r.Y+r.H-y)
	filesH := min(availH, min(max(2, len(rv.Files)+1), max(3, (r.H-2)/3)))
	filesR := core.Rect{X: r.X, Y: y, W: r.W, H: filesH}
	v.histFilesRect = filesR
	a.fill(filesR, a.styles.Surface)
	fHdrSt := a.styles.Surface.Foreground(a.palette.Muted).Bold(true)
	if focused && v.histFocus == 1 {
		fHdrSt = a.styles.Surface.Foreground(a.palette.Accent).Bold(true)
	}
	a.put(x, y, w, a.fit(fmt.Sprintf("CHANGED FILES (%d)", len(rv.Files)), w), fHdrSt)

	if len(rv.Files) == 0 {
		a.put(x, y+1, w, "(no file changes)", a.styles.Surface.Foreground(a.palette.Muted))
		return
	}
	if v.histFileIdx >= len(rv.Files) {
		v.histFileIdx = len(rv.Files) - 1
	}
	if v.histFileIdx < 0 {
		v.histFileIdx = 0
	}
	listBodyH := max(1, filesH-1)
	if !v.histFileManualScr {
		if v.histFileIdx < v.histFileScr {
			v.histFileScr = v.histFileIdx
		}
		if v.histFileIdx >= v.histFileScr+listBodyH {
			v.histFileScr = v.histFileIdx - listBodyH + 1
		}
	}
	maxFileScr := max(0, len(rv.Files)-listBodyH)
	if v.histFileScr > maxFileScr {
		v.histFileScr = maxFileScr
	}
	for row := 0; row < min(listBodyH, len(rv.Files)-v.histFileScr); row++ {
		idx := v.histFileScr + row
		cf := rv.Files[idx]
		fy := y + 1 + row
		rowR := core.Rect{X: r.X, Y: fy, W: max(1, r.W-1), H: 1}
		st := a.styles.Surface.Foreground(a.palette.Muted)
		if idx == v.histFileIdx {
			st = a.styles.Selection.Bold(true)
			a.fill(rowR, st)
		}
		statSt := st.Foreground(a.palette.Warning)
		switch cf.Status {
		case "A":
			statSt = st.Foreground(a.palette.Success).Bold(true)
		case "D":
			statSt = st.Foreground(a.palette.Danger).Bold(true)
		case "R":
			statSt = st.Foreground(a.palette.Info).Bold(true)
		}
		px := r.X + 1
		px += a.put(px, fy, 3, cf.Status+"  ", statSt)
		lbl := cf.Path
		if cf.OldPath != "" {
			lbl = cf.OldPath + " " + a.arrowRight() + " " + cf.Path
		}
		a.put(px, fy, max(0, r.X+r.W-1-px), a.fit(lbl, max(0, r.X+r.W-1-px)), st)
		fi := idx
		a.registerClick(rowR, func() {
			if v.histFileIdx != fi {
				v.histFileIdx = fi
				v.histDiffScr = 0
			}
			v.histFocus = 2
		})
	}
	a.drawScrollbar(r.X+r.W-1, y+1, listBodyH, len(rv.Files), v.histFileScr, listBodyH)

	// Diff area below files
	diffY := y + filesH
	diffR := core.Rect{X: r.X, Y: diffY, W: r.W, H: max(0, r.Y+r.H-diffY)}
	v.histDiffRect = diffR
	if diffR.H < 2 {
		return
	}
	g := a.glyphs()
	a.put(diffR.X, diffR.Y, diffR.W, strings.Repeat(g.h, diffR.W), a.styles.Border)
	contentR := core.Rect{X: diffR.X, Y: diffR.Y + 1, W: diffR.W, H: diffR.H - 1}
	if contentR.H <= 0 {
		return
	}

	cf := rv.Files[v.histFileIdx]
	cc := a.ensureCommitComparison(ws.Root, rv.Hash, cf)
	if cc.loading {
		a.put(contentR.X+2, contentR.Y, max(0, contentR.W-4), spinnerGlyph(a.animFrame, a.ascii)+" Loading diff for "+cf.Path+a.ellipsis(), a.styles.Base.Foreground(a.palette.Muted))
		return
	}
	if cc.err != nil {
		a.put(contentR.X+2, contentR.Y, max(0, contentR.W-4), a.fit(a.warnGlyph()+" "+cc.err.Error(), max(0, contentR.W-4)), a.styles.Warning)
		return
	}
	if cc.comp.Binary {
		a.put(contentR.X+2, contentR.Y, max(0, contentR.W-4), "Binary file diff cannot be rendered as text.", a.styles.Base.Foreground(a.palette.Muted))
		return
	}
	if cc.file == nil || len(cc.file.Hunks) == 0 {
		a.put(contentR.X+2, contentR.Y, max(0, contentR.W-4), "(no textual diff in this file)", a.styles.Base.Foreground(a.palette.Muted))
		return
	}
	a.drawReadOnlyReviewFileDiff(contentR, cc, &v.histDiffScr, v.sideBySide)
}

// drawReadOnlyReviewFileDiff renders a syntax-highlighted unified or split diff
// for a historical commit file without Accept/Reject controls, caching syntax
// spans and built rows per (split, palette, ascii) so redraws stay O(viewportH).
func (a *App) drawReadOnlyReviewFileDiff(r core.Rect, cc *commitCompareCache, scroll *int, wantSplit bool) {
	f := cc.file
	split := wantSplit && r.W >= 44
	key := commitDiffRowsKey{split: split, palette: a.palette, ascii: a.ascii}

	if !cc.rowsCached || cc.rowsKey != key {
		if !cc.synReady {
			cc.oldSynLines = syntax.HighlightLines(f.RelPath, f.BaseText)
			cc.newSynLines = syntax.HighlightLines(f.RelPath, f.CurrText)
			cc.synReady = true
		}
		synAt := func(lines [][]syntax.Span, n int) []syntax.Span {
			if n <= 0 || n-1 >= len(lines) {
				return nil
			}
			return lines[n-1]
		}
		numW := max(4, len(fmt.Sprintf("%d", diffMaxLineNum(f))))
		blank := strings.Repeat(" ", numW)
		if split {
			rows := make([]splitDiffRow, 0, len(f.Hunks)*8)
			for hi, h := range f.Hunks {
				rows = append(rows, splitDiffRow{
					isHdr:   true,
					hunk:    hi,
					hdrBase: fmt.Sprintf("@@ -%d,%d +%d,%d @@", h.BaseStartLine+1, h.BaseLineCount, h.CurrStartLine+1, h.CurrLineCount),
				})
				for _, dr := range h.Rows {
					sr := splitDiffRow{
						hunk:          hi,
						leftSt:        a.styles.Base,
						rightSt:       a.styles.Base,
						leftGutterSt:  a.styles.Base.Foreground(a.palette.Disabled),
						rightGutterSt: a.styles.Base.Foreground(a.palette.Disabled),
					}
					if dr.OldNum > 0 {
						sr.leftGutter = fmt.Sprintf("%*d ", numW, dr.OldNum)
						if dr.Removed {
							sr.leftSt = a.styles.DiffDel
							sr.leftGutterSt = a.styles.DiffDel
							sr.leftRuns = a.buildDiffCodeRuns(dr.OldLine, synAt(cc.oldSynLines, dr.OldNum), dr.OldSpans, a.styles.DiffDel, a.palette.DiffDelWordBG)
						} else {
							sr.leftRuns = a.buildDiffCodeRuns(dr.OldLine, synAt(cc.oldSynLines, dr.OldNum), nil, a.styles.Base, tcell.ColorDefault)
						}
					}
					if dr.NewNum > 0 {
						sr.rightGutter = fmt.Sprintf("%*d ", numW, dr.NewNum)
						if dr.Added {
							sr.rightSt = a.styles.DiffAdd
							sr.rightGutterSt = a.styles.DiffAdd
							sr.rightRuns = a.buildDiffCodeRuns(dr.NewLine, synAt(cc.newSynLines, dr.NewNum), dr.NewSpans, a.styles.DiffAdd, a.palette.DiffAddWordBG)
						} else {
							sr.rightRuns = a.buildDiffCodeRuns(dr.NewLine, synAt(cc.newSynLines, dr.NewNum), nil, a.styles.Base, tcell.ColorDefault)
						}
					}
					rows = append(rows, sr)
				}
			}
			cc.cachedSplit = rows
			cc.cachedUnified = nil
		} else {
			rows := make([]unifiedRow, 0, len(f.Hunks)*8)
			for hi, h := range f.Hunks {
				rows = append(rows, unifiedRow{
					isHdr:   true,
					hunk:    hi,
					hdrBase: fmt.Sprintf("@@ -%d,%d +%d,%d @@", h.BaseStartLine+1, h.BaseLineCount, h.CurrStartLine+1, h.CurrLineCount),
				})
				for _, dr := range h.Rows {
					if dr.Removed {
						rows = append(rows, unifiedRow{
							gutter:   fmt.Sprintf("%*d %s - ", numW, dr.OldNum, blank),
							gutterSt: a.styles.DiffDel,
							baseSt:   a.styles.DiffDel,
							codeRuns: a.buildDiffCodeRuns(dr.OldLine, synAt(cc.oldSynLines, dr.OldNum), dr.OldSpans, a.styles.DiffDel, a.palette.DiffDelWordBG),
						})
					}
					if dr.Added {
						rows = append(rows, unifiedRow{
							gutter:   fmt.Sprintf("%s %*d + ", blank, numW, dr.NewNum),
							gutterSt: a.styles.DiffAdd,
							baseSt:   a.styles.DiffAdd,
							codeRuns: a.buildDiffCodeRuns(dr.NewLine, synAt(cc.newSynLines, dr.NewNum), dr.NewSpans, a.styles.DiffAdd, a.palette.DiffAddWordBG),
						})
					}
					if !dr.Removed && !dr.Added {
						rows = append(rows, unifiedRow{
							gutter:   fmt.Sprintf("%*d %*d   ", numW, dr.OldNum, numW, dr.NewNum),
							gutterSt: a.styles.Base.Foreground(a.palette.Disabled),
							baseSt:   a.styles.Base,
							codeRuns: a.buildDiffCodeRuns(dr.NewLine, synAt(cc.newSynLines, dr.NewNum), nil, a.styles.Base, tcell.ColorDefault),
						})
					}
				}
			}
			cc.cachedUnified = rows
			cc.cachedSplit = nil
		}
		cc.rowsKey = key
		cc.rowsCached = true
	}

	if split {
		rows := cc.cachedSplit
		maxScr := max(0, len(rows)-r.H)
		if *scroll > maxScr {
			*scroll = maxScr
		}
		if *scroll < 0 {
			*scroll = 0
		}
		halfW := max(1, (r.W-2)/2)
		rightW := max(0, r.W-1-halfW-1)
		g := a.glyphs()
		for row := 0; row < min(r.H, len(rows)-*scroll); row++ {
			sr := rows[*scroll+row]
			y := r.Y + row
			if sr.isHdr {
				st := a.styles.Surface.Foreground(a.palette.Info)
				a.fill(core.Rect{X: r.X, Y: y, W: r.W - 1, H: 1}, st)
				a.put(r.X+1, y, max(0, r.W-2), a.fit(sr.hdrBase, max(0, r.W-2)), st)
				continue
			}
			a.fill(core.Rect{X: r.X, Y: y, W: halfW, H: 1}, sr.leftSt)
			if sr.leftGutter != "" {
				lgw := a.put(r.X, y, halfW, sr.leftGutter, sr.leftGutterSt)
				if cw := max(0, halfW-lgw); cw > 0 && len(sr.leftRuns) > 0 {
					a.drawStyledRunsSlice(r.X+lgw, y, cw, 0, sr.leftRuns, sr.leftSt.Foreground(a.palette.Muted))
				}
			}
			a.put(r.X+halfW, y, 1, g.v, a.styles.Border)
			a.fill(core.Rect{X: r.X + halfW + 1, Y: y, W: rightW, H: 1}, sr.rightSt)
			if sr.rightGutter != "" && rightW > 0 {
				rgw := a.put(r.X+halfW+1, y, rightW, sr.rightGutter, sr.rightGutterSt)
				if cw := max(0, rightW-rgw); cw > 0 && len(sr.rightRuns) > 0 {
					a.drawStyledRunsSlice(r.X+halfW+1+rgw, y, cw, 0, sr.rightRuns, sr.rightSt.Foreground(a.palette.Muted))
				}
			}
		}
		a.drawScrollbar(r.X+r.W-1, r.Y, r.H, len(rows), *scroll, r.H)
		return
	}

	rows := cc.cachedUnified
	maxScr := max(0, len(rows)-r.H)
	if *scroll > maxScr {
		*scroll = maxScr
	}
	if *scroll < 0 {
		*scroll = 0
	}
	rowW := max(0, r.W-1)
	for row := 0; row < min(r.H, len(rows)-*scroll); row++ {
		ur := rows[*scroll+row]
		y := r.Y + row
		if ur.isHdr {
			st := a.styles.Surface.Foreground(a.palette.Info)
			a.fill(core.Rect{X: r.X, Y: y, W: rowW, H: 1}, st)
			a.put(r.X+1, y, max(0, rowW-1), a.fit(ur.hdrBase, max(0, rowW-1)), st)
			continue
		}
		a.fill(core.Rect{X: r.X, Y: y, W: rowW, H: 1}, ur.baseSt)
		gw := a.put(r.X, y, rowW, ur.gutter, ur.gutterSt)
		if cw := max(0, rowW-gw); cw > 0 && len(ur.codeRuns) > 0 {
			a.drawStyledRunsSlice(r.X+gw, y, cw, 0, ur.codeRuns, ur.baseSt.Foreground(a.palette.Muted))
		}
	}
	a.drawScrollbar(r.X+r.W-1, r.Y, r.H, len(rows), *scroll, r.H)
}

func filterBranches(branches []gitservice.Branch, query string) []gitservice.Branch {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return branches
	}
	var out []gitservice.Branch
	for _, b := range branches {
		if strings.Contains(strings.ToLower(b.Name), q) || strings.Contains(strings.ToLower(b.Subject), q) {
			out = append(out, b)
		}
	}
	return out
}

func (a *App) drawHistoryBranches(ws *core.Workspace, r core.Rect, st *gitHistoryState, v *diffPaneView, focused bool) {
	v.histListRect = r
	muted := a.styles.Base.Foreground(a.palette.Muted)
	if !st.branchesFetched && st.branchesLoading {
		a.put(r.X+2, r.Y+1, max(0, r.W-4), spinnerGlyph(a.animFrame, a.ascii)+" Loading branches"+a.ellipsis(), muted)
		return
	}
	if st.branchesErr != nil {
		a.put(r.X+2, r.Y+1, max(0, r.W-4), a.fit(a.warnGlyph()+" "+st.branchesErr.Error(), max(0, r.W-4)), a.styles.Warning)
		return
	}
	branches := filterBranches(st.branches, v.histFilterQuery)
	if len(branches) == 0 {
		a.put(r.X+2, r.Y+1, max(0, r.W-4), "No branches found.", muted)
		return
	}
	if v.histBranchIdx >= len(branches) {
		v.histBranchIdx = len(branches) - 1
	}
	if v.histBranchIdx < 0 {
		v.histBranchIdx = 0
	}
	rowsH := max(1, r.H)
	if !v.histBranchManualScr {
		if v.histBranchIdx < v.histBranchScr {
			v.histBranchScr = v.histBranchIdx
		}
		if v.histBranchIdx >= v.histBranchScr+rowsH {
			v.histBranchScr = v.histBranchIdx - rowsH + 1
		}
	}
	maxBranchScr := max(0, len(branches)-rowsH)
	if v.histBranchScr > maxBranchScr {
		v.histBranchScr = maxBranchScr
	}
	rowW := max(1, r.W-1)
	for row := 0; row < min(rowsH, len(branches)-v.histBranchScr); row++ {
		idx := v.histBranchScr + row
		b := branches[idx]
		y := r.Y + row
		rowR := core.Rect{X: r.X, Y: y, W: rowW, H: 1}
		rowSt := a.styles.Base
		if idx == v.histBranchIdx {
			rowSt = a.styles.Selection.Bold(true)
			a.fill(rowR, rowSt)
		}
		prefix := "  "
		if b.Current {
			prefix = "* "
			rowSt = rowSt.Foreground(a.palette.Success).Bold(true)
		} else if b.Remote {
			prefix = "R "
		}
		badge := ""
		switch {
		case b.Current:
			badge = "current"
		case b.Worktree != "":
			badge = "worktree"
		case b.Remote:
			badge = "remote"
		case b.Upstream != "":
			badge = b.Upstream
		}
		line := fmt.Sprintf("%s%-24s  %s  %s", prefix, b.Name, b.Hash, b.Subject)
		if badge != "" && rowW > 30 {
			badgeFit := a.fit(badge, max(4, rowW/3))
			bw := displayWidth(badgeFit) + 2
			if bw+10 < rowW {
				a.put(r.X+1, y, max(0, rowW-bw-2), a.fit(line, max(0, rowW-bw-2)), rowSt)
				a.put(r.X+rowW-bw, y, bw, "["+badgeFit+"]", rowSt.Foreground(a.palette.Info))
			} else {
				a.put(r.X+1, y, max(0, rowW-2), a.fit(line, max(0, rowW-2)), rowSt)
			}
		} else {
			a.put(r.X+1, y, max(0, rowW-2), a.fit(line, max(0, rowW-2)), rowSt)
		}
		bi := idx
		branchCopy := b
		a.registerClick(rowR, func() {
			if v.histBranchIdx == bi && !branchCopy.Remote && !branchCopy.Current {
				a.confirmSwitchBranch(ws.ID, ws.Root, branchCopy)
			}
			v.histBranchIdx = bi
		})
	}
	a.drawScrollbar(r.X+r.W-1, r.Y, rowsH, len(branches), v.histBranchScr, rowsH)
}

func (a *App) drawHistoryStashes(ws *core.Workspace, r core.Rect, st *gitHistoryState, v *diffPaneView, focused bool) {
	v.histListRect = r
	muted := a.styles.Base.Foreground(a.palette.Muted)
	if !st.stashesFetched && st.stashesLoading {
		a.put(r.X+2, r.Y+1, max(0, r.W-4), spinnerGlyph(a.animFrame, a.ascii)+" Loading stashes"+a.ellipsis(), muted)
		return
	}
	if st.stashesErr != nil {
		a.put(r.X+2, r.Y+1, max(0, r.W-4), a.fit(a.warnGlyph()+" "+st.stashesErr.Error(), max(0, r.W-4)), a.styles.Warning)
		return
	}
	if len(st.stashes) == 0 {
		a.put(r.X+2, r.Y+1, max(0, r.W-4), "No stashes saved. Press n to stash tracked working-tree changes.", muted)
		return
	}
	if v.histStashIdx >= len(st.stashes) {
		v.histStashIdx = len(st.stashes) - 1
	}
	if v.histStashIdx < 0 {
		v.histStashIdx = 0
	}
	rowsH := max(1, r.H)
	if !v.histStashManualScr {
		if v.histStashIdx < v.histStashScr {
			v.histStashScr = v.histStashIdx
		}
		if v.histStashIdx >= v.histStashScr+rowsH {
			v.histStashScr = v.histStashIdx - rowsH + 1
		}
	}
	maxStashScr := max(0, len(st.stashes)-rowsH)
	if v.histStashScr > maxStashScr {
		v.histStashScr = maxStashScr
	}
	rowW := max(1, r.W-1)
	for row := 0; row < min(rowsH, len(st.stashes)-v.histStashScr); row++ {
		idx := v.histStashScr + row
		se := st.stashes[idx]
		y := r.Y + row
		rowR := core.Rect{X: r.X, Y: y, W: rowW, H: 1}
		rowSt := a.styles.Base
		if idx == v.histStashIdx {
			rowSt = a.styles.Selection.Bold(true)
			a.fill(rowR, rowSt)
		}
		line := fmt.Sprintf("  %-12s  %s", se.Ref, se.Message)
		a.put(r.X+1, y, max(0, rowW-2), a.fit(line, max(0, rowW-2)), rowSt)
		si := idx
		a.registerClick(rowR, func() { v.histStashIdx = si })
	}
	a.drawScrollbar(r.X+r.W-1, r.Y, rowsH, len(st.stashes), v.histStashScr, rowsH)
}

func (a *App) confirmAbortMerge(ws *core.Workspace) {
	if ws == nil {
		return
	}
	root := ws.Root
	backend := a.mgr.Backend()
	a.openConfirmModal("Abort Merge?", "Run `git merge --abort` in "+root, "Abort merge", func() {
		a.runCheckoutOpAsync(ws, "", "Aborting merge", func(ctx context.Context) error {
			return backend.GitAbortMerge(ctx, root)
		}, func(err error) {
			if err != nil {
				a.ToastError("Abort merge failed: " + err.Error())
			} else {
				a.ToastSuccess("Aborted merge")
			}
		})
	})
}

func (a *App) handleGitHistoryKey(ws *core.Workspace, v *diffPaneView, e *tcell.EventKey, name string) {
	st := a.historyStateFor(ws.Root)
	if v.histFilterOn {
		switch name {
		case "escape":
			v.histFilterOn = false
			v.histFilterQuery = ""
			v.histFilterInput.Clear()
		case "enter":
			v.histFilterOn = false
			v.histFilterQuery = strings.TrimSpace(v.histFilterInput.Value())
		default:
			if handled, changed := v.histFilterInput.HandleKey(e, name); handled && changed {
				v.histFilterQuery = strings.TrimSpace(v.histFilterInput.Value())
			}
		}
		return
	}

	if e.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) == 0 {
		switch e.Str() {
		case "1":
			a.setWorkbenchTab(ws, v, gitTabChanges)
			return
		case "2":
			a.setWorkbenchTab(ws, v, gitTabHistory)
			return
		case "3":
			a.setWorkbenchTab(ws, v, gitTabPRs)
			return
		case "4", "i":
			a.setWorkbenchTab(ws, v, gitTabIssues)
			return
		case "[":
			a.setWorkbenchTab(ws, v, gitTabChanges)
			return
		case "]":
			a.setWorkbenchTab(ws, v, gitTabPRs)
			return
		case "/":
			v.histFilterOn = true
			v.histFilterInput.SetValue(v.histFilterQuery)
			return
		case "h":
			if v.histSub == historySubCommits && v.histFocus > 0 {
				v.histFocus--
				return
			}
			v.histSub = historySubCommits
			v.histFocus = 0
			a.ensureGitHistory(ws, v)
			return
		case "b":
			v.histSub = historySubBranches
			v.histFocus = 0
			a.ensureGitHistory(ws, v)
			return
		case "z":
			v.histSub = historySubStashes
			v.histFocus = 0
			a.ensureGitHistory(ws, v)
			return
		}
	}

	if name == "escape" {
		if v.histFilterQuery != "" {
			v.histFilterQuery = ""
			v.histFilterInput.Clear()
			return
		}
		if v.histSub == historySubCommits && v.histFocus > 0 {
			v.histFocus--
			return
		}
		a.setWorkbenchTab(ws, v, gitTabChanges)
		return
	}
	if name == "g" && e.Str() == "g" {
		switch v.histSub {
		case historySubCommits:
			a.fetchGitCommits(ws.Root, st.commitsLimit)
		case historySubBranches:
			a.fetchGitBranchesForTab(ws.Root)
		case historySubStashes:
			a.fetchGitStashes(ws.Root)
		}
		a.Toast("Refreshing git history…")
		return
	}

	switch v.histSub {
	case historySubCommits:
		commits := filterCommits(st.commits, v.histFilterQuery)
		switch name {
		case "tab":
			v.histFocus = (v.histFocus + 1) % 3
		case "v":
			v.sideBySide = !v.sideBySide
		case "m":
			if !st.commitsLoading {
				a.fetchGitCommits(ws.Root, st.commitsLimit+historyPageSize)
			}
		case "j", "down":
			switch v.histFocus {
			case 0:
				v.histCommitManualScr = false
				if v.histCommitIdx+1 < len(commits) {
					v.histCommitIdx++
					v.histFileIdx = 0
					v.histFileScr = 0
					v.histFileManualScr = false
					v.histDiffScr = 0
				}
			case 1:
				v.histFileManualScr = false
				if v.histCommitIdx < len(commits) && v.histFileIdx+1 < len(commits[v.histCommitIdx].Files) {
					v.histFileIdx++
					v.histDiffScr = 0
				}
			default:
				v.histDiffScr++
			}
		case "k", "up":
			switch v.histFocus {
			case 0:
				v.histCommitManualScr = false
				if v.histCommitIdx > 0 {
					v.histCommitIdx--
					v.histFileIdx = 0
					v.histFileScr = 0
					v.histFileManualScr = false
					v.histDiffScr = 0
				}
			case 1:
				v.histFileManualScr = false
				if v.histFileIdx > 0 {
					v.histFileIdx--
					v.histDiffScr = 0
				}
			default:
				v.histDiffScr = max(0, v.histDiffScr-1)
			}
		case "pagedown", "ctrl+d":
			if v.histFocus == 2 {
				v.histDiffScr += 12
			} else if v.histFocus == 0 && len(commits) > 0 {
				v.histCommitManualScr = false
				v.histCommitIdx = min(len(commits)-1, v.histCommitIdx+10)
				v.histFileIdx = 0
				v.histDiffScr = 0
			}
		case "pageup", "ctrl+u":
			if v.histFocus == 2 {
				v.histDiffScr = max(0, v.histDiffScr-12)
			} else if v.histFocus == 0 {
				v.histCommitManualScr = false
				v.histCommitIdx = max(0, v.histCommitIdx-10)
				v.histFileIdx = 0
				v.histDiffScr = 0
			}
		case "enter", "l", "right":
			if v.histFocus < 2 {
				v.histFocus++
			}
		case "left":
			if v.histFocus > 0 {
				v.histFocus--
			}
		}

	case historySubBranches:
		branches := filterBranches(st.branches, v.histFilterQuery)
		switch name {
		case "j", "down":
			v.histBranchManualScr = false
			if v.histBranchIdx+1 < len(branches) {
				v.histBranchIdx++
			}
		case "k", "up":
			v.histBranchManualScr = false
			if v.histBranchIdx > 0 {
				v.histBranchIdx--
			}
		case "n":
			fromRef := ""
			if v.histBranchIdx >= 0 && v.histBranchIdx < len(branches) {
				fromRef = branches[v.histBranchIdx].Ref
			}
			a.openCreateBranchModal(ws, fromRef)
		case "enter":
			if v.histBranchIdx >= 0 && v.histBranchIdx < len(branches) {
				b := branches[v.histBranchIdx]
				if b.Remote {
					a.openCreateBranchModal(ws, b.Ref)
				} else {
					a.confirmSwitchBranch(ws.ID, ws.Root, b)
				}
			}
		case "r":
			if v.histBranchIdx >= 0 && v.histBranchIdx < len(branches) && !branches[v.histBranchIdx].Remote {
				a.openRenameBranchModal(ws, branches[v.histBranchIdx].Name)
			}
		case "d":
			if v.histBranchIdx >= 0 && v.histBranchIdx < len(branches) {
				b := branches[v.histBranchIdx]
				if b.Remote || b.Current {
					a.Toast("Cannot delete current or remote branch here")
					return
				}
				root := ws.Root
				backend := a.mgr.Backend()
				a.openConfirmModal("Delete Branch?", "Run `git branch -d "+b.Name+"` in "+root, "Delete "+b.Name, func() {
					a.spawnBG(func(bgCtx context.Context) {
						ctx, cancel := context.WithTimeout(bgCtx, 15*time.Second)
						defer cancel()
						err := backend.GitDeleteBranch(ctx, root, b.Name)
						if bgCtx.Err() != nil {
							return
						}
						a.Post(func() {
							a.invalidateHistoryState(root)
							if err != nil {
								a.ToastError("Delete branch failed: " + err.Error())
							} else {
								a.ToastSuccess("Deleted branch " + b.Name)
							}
						})
					})
				})
			}
		case "m":
			if v.histBranchIdx >= 0 && v.histBranchIdx < len(branches) {
				b := branches[v.histBranchIdx]
				if b.Current {
					a.Toast("Already on " + b.Name)
					return
				}
				root := ws.Root
				backend := a.mgr.Backend()
				a.openConfirmModal("Merge Branch?", "Merge "+b.Name+" into "+fallback(a.mgr.WorkspaceBranch(ws), "HEAD"), "Merge "+b.Name, func() {
					a.runCheckoutOpAsync(ws, "", "Merging "+b.Name, func(ctx context.Context) error {
						return backend.GitMergeBranch(ctx, root, b.Ref)
					}, func(err error) {
						if err != nil {
							a.ToastError("Merge failed: " + err.Error())
						} else {
							a.ToastSuccess("Merged " + b.Name)
						}
					})
				})
			}
		}

	case historySubStashes:
		switch name {
		case "j", "down":
			v.histStashManualScr = false
			if v.histStashIdx+1 < len(st.stashes) {
				v.histStashIdx++
			}
		case "k", "up":
			v.histStashManualScr = false
			if v.histStashIdx > 0 {
				v.histStashIdx--
			}
		case "n":
			a.openStashPushModal(ws)
		case "p":
			if v.histStashIdx >= 0 && v.histStashIdx < len(st.stashes) {
				se := st.stashes[v.histStashIdx]
				root := ws.Root
				backend := a.mgr.Backend()
				a.openConfirmModal("Pop Stash?", "Apply and drop "+se.Ref+" ("+se.Message+")", "Pop "+se.Ref, func() {
					a.runCheckoutOpAsync(ws, "", "Popping "+se.Ref, func(ctx context.Context) error {
						return backend.GitStashPop(ctx, root, se.Ref)
					}, func(err error) {
						if err != nil {
							a.ToastError("Stash pop failed: " + err.Error())
						} else {
							a.ToastSuccess("Popped " + se.Ref)
						}
					})
				})
			}
		case "a":
			if v.histStashIdx >= 0 && v.histStashIdx < len(st.stashes) {
				ref := st.stashes[v.histStashIdx].Ref
				root := ws.Root
				backend := a.mgr.Backend()
				a.runCheckoutOpAsync(ws, "", "Applying "+ref, func(ctx context.Context) error {
					return backend.GitStashApply(ctx, root, ref)
				}, func(err error) {
					if err != nil {
						a.ToastError("Stash apply failed: " + err.Error())
					} else {
						a.ToastSuccess("Applied " + ref)
					}
				})
			}
		case "d":
			if v.histStashIdx >= 0 && v.histStashIdx < len(st.stashes) {
				se := st.stashes[v.histStashIdx]
				root := ws.Root
				backend := a.mgr.Backend()
				a.openConfirmModal("Drop Stash?", "Permanently drop "+se.Ref+" ("+se.Message+")", "Drop "+se.Ref, func() {
					a.spawnBG(func(bgCtx context.Context) {
						ctx, cancel := context.WithTimeout(bgCtx, 15*time.Second)
						defer cancel()
						err := backend.GitStashDrop(ctx, root, se.Ref)
						if bgCtx.Err() != nil {
							return
						}
						a.Post(func() {
							a.invalidateHistoryState(root)
							if err != nil {
								a.ToastError("Stash drop failed: " + err.Error())
							} else {
								a.Toast("Dropped " + se.Ref)
							}
						})
					})
				})
			}
		}
	}
}
