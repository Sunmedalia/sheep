package tui

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"dodo/internal/core"
	gitservice "dodo/internal/git"
	"dodo/internal/review"
	"dodo/internal/syntax"
	"github.com/gdamore/tcell/v3"
)

const diffAsyncTimeout = 15 * time.Second

// gitWorkbenchTab selects the active top-level view inside the Git/Diff workbench pane.
type gitWorkbenchTab uint8

const (
	gitTabChanges gitWorkbenchTab = iota
	gitTabHistory
	gitTabPRs
	gitTabIssues
)

// gitHistorySubTab selects the active sub-view inside the History tab.
type gitHistorySubTab uint8

const (
	historySubCommits gitHistorySubTab = iota
	historySubBranches
	historySubStashes
)

type diffSyntaxCacheKey struct {
	relPath string
	fileRev uint64
}

type diffRowsCacheKey struct {
	relPath    string
	fileRev    uint64
	hunkCount  int
	added      int
	removed    int
	width      int
	sideBySide bool

	wrap    bool
	palette Palette
	ascii   bool
}

type diffPaneView struct {
	tab gitWorkbenchTab

	// Changes tab state
	fileIdx        int
	fileScroll     int
	followFiles    bool
	hunkIdx        int
	followHunk     bool
	scroll         int
	horizScroll    int
	maxHorizScroll int
	wrap           bool
	sideBySide     bool
	manualSplit    bool
	focusFiles     bool // true = left file list focused, false = right diff content focused
	filterActive   bool
	filterInput    TextInput
	filterQuery    string

	// Per-frame hitboxes for independent mouse-wheel scrolling
	fileRect core.Rect
	diffRect core.Rect

	// Async operation state
	refreshSeq uint64
	refreshing bool
	mutating   bool

	// Per-file syntax highlight & rendered row caches
	synKey      diffSyntaxCacheKey
	oldSynLines [][]syntax.Span
	newSynLines [][]syntax.Span

	rowsKey      diffRowsCacheKey
	rowsValid    bool
	hunkStartRow []int
	unifiedRows  []unifiedRow
	splitRows    []splitDiffRow

	// History tab state
	histSub             gitHistorySubTab
	histFocus           int // 0=left list (commits/branches/stashes), 1=commit files, 2=commit diff
	histCommitIdx       int
	histCommitScr       int
	histCommitManualScr bool
	histFileIdx         int
	histFileScr         int
	histFileManualScr   bool
	histDiffScr         int
	histBranchIdx       int
	histBranchScr       int
	histBranchManualScr bool
	histStashIdx        int
	histStashScr        int
	histStashManualScr  bool
	histFilterOn        bool
	histFilterInput     TextInput
	histFilterQuery     string
	histListRect        core.Rect
	histFilesRect       core.Rect
	histDiffRect        core.Rect

	// Pull Requests tab state
	prState            gitservice.PRState // open | merged | closed | all
	prSearchOn         bool
	prSearchInput      TextInput
	prSearchQuery      string
	prFocusList        bool // true = left PR list focused, false = right PR detail focused
	prListIdx          int
	prListScroll       int
	prListManualScroll bool
	prScroll           int
	prNumber           int // 0 = PR of the workspace's current branch
	prAutoSelectFirst  bool
	prShowDiff         bool
	prDiffFileIdx      int
	prDiffScroll       int
	prListRect         core.Rect
	prDetailRect       core.Rect
	prRowsCacheKey     prRowsCacheKey
	prRowsCacheValid   bool
	prCachedRows       []richDetailRow

	// Issues tab state
	issueState            gitservice.IssueState // open | closed | all
	issueSearchOn         bool
	issueSearchInput      TextInput
	issueSearchQuery      string
	issueFocusList        bool
	issueListIdx          int
	issueListScroll       int
	issueListManualScroll bool
	issueNumber           int
	issueScroll           int
	issueListRect         core.Rect
	issueDetailRect       core.Rect
	issueRowsCacheKey     issueRowsCacheKey
	issueRowsCacheValid   bool
	issueCachedRows       []richDetailRow
}

// richDetailRow represents one rendered line inside PR / Issue detail views,
// supporting both styled plain text and pre-rendered Markdown lines.
type richDetailRow struct {
	line  renderedLine
	click func()
}

func (a *App) drawDiffPane(ws *core.Workspace, p *core.Pane, r core.Rect, focused bool) {
	if ws == nil || p == nil || ws.Review == nil {
		return
	}
	v := a.diffView(p.ID)
	files := ws.Review.Files()
	sum := ws.Review.Summary()

	diffMark := "Δ"
	if a.ascii {
		diffMark = "G"
	}
	title := diffMark + " Git"
	badge := "clean"
	badgeSt := a.styles.Muted
	switch v.tab {
	case gitTabChanges:
		if v.refreshing || ws.Review.Reloading() {
			badge = spinnerGlyph(a.animFrame, a.ascii) + " refreshing"
			badgeSt = a.styles.Accent.Bold(true)
		} else if sum.PendingFiles > 0 {
			title = fmt.Sprintf("%s Git · Changes (%d)", diffMark, sum.PendingFiles)
			badge = fmt.Sprintf("+%d -%d", sum.Added, sum.Removed)
			badgeSt = a.styles.Success
		}
	case gitTabHistory:
		title = diffMark + " Git · History"
		switch v.histSub {
		case historySubCommits:
			badge = "commits"
		case historySubBranches:
			badge = "branches"
		case historySubStashes:
			badge = "stashes"
		}
		badgeSt = a.styles.Info
	case gitTabPRs:
		title = diffMark + " Git · PRs"
		st := gitservice.NormalizePRState(v.prState)
		badge = strings.ToUpper(string(st))
		badgeSt = a.styles.Info
	case gitTabIssues:
		title = diffMark + " Git · Issues"
		st := gitservice.NormalizeIssueState(v.issueState)
		badge = strings.ToUpper(string(st))
		badgeSt = a.styles.Info
	}

	inner := a.drawWorkbenchPaneFrame(r, title, badge, badgeSt, focused, true, p.ID)
	if inner.W < 8 || inner.H < 4 {
		return
	}
	a.drawDiffTabs(ws, core.Rect{X: inner.X, Y: inner.Y, W: inner.W, H: 1}, v, len(files))
	inner = core.Rect{X: inner.X, Y: inner.Y + 1, W: inner.W, H: inner.H - 1}

	// Reset per-frame mouse hitboxes before dispatching to active tab.
	v.fileRect = core.Rect{}
	v.diffRect = core.Rect{}
	v.histListRect = core.Rect{}
	v.histFilesRect = core.Rect{}
	v.histDiffRect = core.Rect{}
	v.prListRect = core.Rect{}
	v.prDetailRect = core.Rect{}
	v.issueListRect = core.Rect{}
	v.issueDetailRect = core.Rect{}

	switch v.tab {
	case gitTabHistory:
		a.drawGitHistoryTab(ws, inner, v, focused)
		return
	case gitTabPRs:
		a.drawPRView(ws, inner, v, focused)
		return
	case gitTabIssues:
		a.drawIssuesView(ws, inner, v, focused)
		return
	}

	// Tab 1: Changes (Diff Review + Local Git Staging & Sync)
	a.drawChangesTab(ws, inner, files, v, focused)
}

func (a *App) drawChangesTab(ws *core.Workspace, r core.Rect, allFiles []*review.File, v *diffPaneView, focused bool) {
	if r.W < 8 || r.H < 4 {
		return
	}
	// Action toolbar row: Filter + Staging/Commit/Sync pills.
	a.drawChangesToolbar(ws, core.Rect{X: r.X, Y: r.Y, W: r.W, H: 1}, allFiles, v, focused)
	body := core.Rect{X: r.X, Y: r.Y + 1, W: r.W, H: max(0, r.H-2)}
	hintR := core.Rect{X: r.X, Y: r.Y + r.H - 1, W: r.W, H: 1}

	defer func() {
		hint := "j/k scroll · n/N hunk · v split · w wrap · a/r accept/reject · u undo · s/S stage · c commit · f/P sync · o open · / filter"
		if v.filterActive {
			hint = "Filter files: type query · Enter apply · Esc clear"
		}
		a.fill(hintR, a.styles.Raised)
		a.put(hintR.X+1, hintR.Y, max(0, hintR.W-2), a.fit(a.cleanASCII(hint), max(0, hintR.W-2)), a.styles.Raised.Foreground(a.palette.Muted))
	}()

	if body.H < 2 {
		return
	}
	if ws.Review.Reloading() {
		a.fill(body, a.styles.Base)
		a.put(body.X+2, body.Y+1, max(0, body.W-4), spinnerGlyph(a.animFrame, a.ascii)+" Branch switch in progress: reloading the review baseline"+a.ellipsis(), a.styles.Muted)
		a.put(body.X+2, body.Y+2, max(0, body.W-4), "Accept / Reject are disabled until it finishes.", a.styles.Muted)
		return
	}
	if issues := ws.Review.Issues(); len(issues) > 0 {
		body = a.drawReviewIssues(body, issues)
	}

	files := filterReviewFiles(allFiles, v.filterQuery)
	if len(files) == 0 {
		a.fill(body, a.styles.Base)
		if len(allFiles) > 0 && v.filterQuery != "" {
			a.put(body.X+2, body.Y+1, max(0, body.W-4), fmt.Sprintf("No changed files match %q.", v.filterQuery), a.styles.Muted)
			a.put(body.X+2, body.Y+2, max(0, body.W-4), "Press Esc or / to clear the filter.", a.styles.Muted)
			return
		}
		a.put(body.X+2, body.Y+1, max(0, body.W-4), "Working tree clean — no pending changes to review.", a.styles.Muted)
		a.put(body.X+2, body.Y+2, max(0, body.W-4), "Press g to refresh from git, 2 for History, 3 (or p) for PRs, 4 (or i) for Issues.", a.styles.Muted)
		return
	}
	if v.fileIdx >= len(files) {
		v.fileIdx = len(files) - 1
	}
	if v.fileIdx < 0 {
		v.fileIdx = 0
	}
	curFile := files[v.fileIdx]
	if v.hunkIdx >= len(curFile.Hunks) {
		v.hunkIdx = max(0, len(curFile.Hunks)-1)
	}

	narrow := body.W < 48
	if narrow {
		if v.focusFiles {
			a.drawDiffFileList(ws, body, files, v, focused)
			return
		}
		a.drawDiffContent(ws, body, curFile, len(files), v, focused, true)
		return
	}

	listW := min(30, max(20, body.W/3))
	listR := core.Rect{X: body.X, Y: body.Y, W: listW, H: body.H}
	a.drawDiffFileList(ws, listR, files, v, focused && v.focusFiles)
	g := a.glyphs()
	for y := body.Y; y < body.Y+body.H; y++ {
		a.put(body.X+listW, y, 1, g.v, a.styles.Border)
	}
	diffR := core.Rect{X: body.X + listW + 1, Y: body.Y, W: body.W - listW - 1, H: body.H}
	a.drawDiffContent(ws, diffR, curFile, len(files), v, focused && !v.focusFiles, false)
}

func (a *App) drawChangesToolbar(ws *core.Workspace, r core.Rect, allFiles []*review.File, v *diffPaneView, focused bool) {
	a.fill(r, a.styles.Raised)
	if r.W < 8 {
		return
	}
	st := ws.Review.GitStatus()
	stagedCount, unstagedCount := 0, 0
	for _, gf := range st.Files {
		if gf.Staged() {
			stagedCount++
		}
		if gf.Changed() {
			unstagedCount++
		}
	}

	x := r.X + 1
	rightEdge := r.X + r.W - 1

	// Right-aligned action pills so they stay accessible even when filter is active.
	type actionPill struct {
		label string
		style tcell.Style
		click func()
	}
	pushLbl := " Push "
	if st.Ahead > 0 {
		if a.ascii {
			pushLbl = fmt.Sprintf(" Push +%d ", st.Ahead)
		} else {
			pushLbl = fmt.Sprintf(" Push ↑%d ", st.Ahead)
		}
	}
	pullLbl := " Pull "
	if st.Behind > 0 {
		if a.ascii {
			pullLbl = fmt.Sprintf(" Pull -%d ", st.Behind)
		} else {
			pullLbl = fmt.Sprintf(" Pull ↓%d ", st.Behind)
		}
	}
	commitSt := a.styles.Surface.Foreground(a.palette.Muted)
	commitLbl := " Commit "
	if stagedCount > 0 {
		commitSt = a.styles.AccentPill
		commitLbl = fmt.Sprintf(" Commit(%d) ", stagedCount)
	}
	pills := []actionPill{
		{label: pushLbl, style: a.styles.Surface.Foreground(a.palette.Info), click: func() { a.runGitSyncOp(ws, "push") }},
		{label: pullLbl, style: a.styles.Surface.Foreground(a.palette.Info), click: func() { a.runGitSyncOp(ws, "pull") }},
		{label: " Fetch ", style: a.styles.Surface.Foreground(a.palette.Muted), click: func() { a.runGitSyncOp(ws, "fetch") }},
		{label: " Stash ", style: a.styles.Surface.Foreground(a.palette.Muted), click: func() { a.openStashPushModal(ws) }},
		{label: commitLbl, style: commitSt, click: func() { a.openCommitModal(ws) }},
	}
	if unstagedCount > 0 {
		pills = append(pills, actionPill{
			label: " +StageAll ",
			style: a.styles.Surface.Foreground(a.palette.Success),
			click: func() { a.stageOrUnstageAllAsync(ws, v, true) },
		})
	} else if stagedCount > 0 {
		pills = append(pills, actionPill{
			label: " -UnstageAll ",
			style: a.styles.Surface.Foreground(a.palette.Warning),
			click: func() { a.stageOrUnstageAllAsync(ws, v, false) },
		})
	}

	rx := rightEdge
	minLeft := 14
	for _, p := range pills {
		pw := displayWidth(p.label)
		if rx-pw < x+minLeft {
			break
		}
		rx -= pw
		a.drawPill(rx, r.Y, p.label, p.style)
		a.registerClick(core.Rect{X: rx, Y: r.Y, W: pw, H: 1}, p.click)
		rx--
	}

	leftAvail := max(0, rx-x)
	if leftAvail <= 2 {
		return
	}
	if v.filterActive {
		pfx := "/ "
		pw := a.put(x, r.Y, leftAvail, pfx, a.styles.Raised.Foreground(a.palette.Accent).Bold(true))
		cx := v.filterInput.Render(a, x+pw, r.Y, max(1, leftAvail-pw), a.styles.Raised, a.styles.Raised.Foreground(a.palette.Disabled), "filter changed files…", false)
		if focused && a.screen != nil && a.modal == nil && a.formModal == nil {
			a.screen.ShowCursor(cx, r.Y)
		}
		return
	}
	if v.filterQuery != "" {
		lbl := fmt.Sprintf("Filter: %s (%d/%d) [Esc]", v.filterQuery, len(filterReviewFiles(allFiles, v.filterQuery)), len(allFiles))
		a.put(x, r.Y, leftAvail, a.fit(lbl, leftAvail), a.styles.Raised.Foreground(a.palette.Accent).Bold(true))
		a.registerClick(core.Rect{X: x, Y: r.Y, W: leftAvail, H: 1}, func() {
			v.filterActive = true
			v.filterInput.SetValue(v.filterQuery)
		})
		return
	}
	summary := fmt.Sprintf("Staged %d · Unstaged %d", stagedCount, unstagedCount)
	if st.Upstream != "" && (st.Ahead > 0 || st.Behind > 0) {
		if a.ascii {
			summary += fmt.Sprintf(" · +%d/-%d", st.Ahead, st.Behind)
		} else {
			summary += fmt.Sprintf(" · ↑%d ↓%d", st.Ahead, st.Behind)
		}
	}
	a.put(x, r.Y, leftAvail, a.fit(a.cleanASCII(summary), leftAvail), a.styles.Raised.Foreground(a.palette.Muted))
}

func filterReviewFiles(files []*review.File, query string) []*review.File {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return files
	}
	out := make([]*review.File, 0, len(files))
	for _, f := range files {
		if strings.Contains(strings.ToLower(f.RelPath), q) {
			out = append(out, f)
		}
	}
	return out
}

func gitStatusBadge(gf gitservice.File, ok bool) (string, string) {
	if !ok {
		return "  ", ""
	}
	if gf.Conflicted() {
		return "U!", "danger"
	}
	if gf.Untracked() {
		return "? ", "muted"
	}
	idx := gf.Index
	wt := gf.Worktree
	if idx == "" || idx == " " {
		idx = " "
	}
	if wt == "" || wt == " " {
		wt = " "
	}
	code := idx + wt
	switch {
	case gf.Staged() && !gf.Changed():
		return code, "staged"
	case gf.Staged() && gf.Changed():
		return code, "both"
	case wt == "D":
		return code, "danger"
	default:
		return code, "unstaged"
	}
}

func (a *App) drawDiffFileList(ws *core.Workspace, r core.Rect, files []*review.File, v *diffPaneView, focused bool) {
	v.fileRect = r
	a.fill(r, a.styles.Surface)
	if r.W < 4 || r.H < 1 {
		return
	}
	hdrSt := a.styles.Surface.Foreground(a.palette.Muted).Bold(true)
	if focused {
		hdrSt = a.styles.Surface.Foreground(a.palette.Accent).Bold(true)
	}
	a.put(r.X+1, r.Y, max(0, r.W-2), a.fit(fmt.Sprintf("FILES (%d)", len(files)), max(0, r.W-2)), hdrSt)

	listH := max(0, r.H-1)
	if listH <= 0 {
		return
	}
	if v.followFiles {
		if v.fileIdx < v.fileScroll {
			v.fileScroll = v.fileIdx
		}
		if v.fileIdx >= v.fileScroll+listH {
			v.fileScroll = v.fileIdx - listH + 1
		}
		v.followFiles = false
	}
	maxFileScroll := max(0, len(files)-listH)
	if v.fileScroll > maxFileScroll {
		v.fileScroll = maxFileScroll
	}
	if v.fileScroll < 0 {
		v.fileScroll = 0
	}

	hasSB := len(files) > listH && r.W >= 8
	contentW := r.W
	if hasSB {
		contentW--
	}

	for row := 0; row < min(listH, len(files)-v.fileScroll); row++ {
		idx := v.fileScroll + row
		f := files[idx]
		y := r.Y + 1 + row
		rowR := core.Rect{X: r.X, Y: y, W: contentW, H: 1}
		st := a.styles.Surface.Foreground(a.palette.Muted)
		if idx == v.fileIdx {
			st = a.styles.Selection.Bold(true)
			a.fill(rowR, st)
		}

		gf, hasGF := ws.Review.GitFileStatus(f.RelPath)
		code, kind := gitStatusBadge(gf, hasGF)
		badgeSt := st
		switch kind {
		case "staged":
			badgeSt = st.Foreground(a.palette.Success).Bold(true)
		case "both":
			badgeSt = st.Foreground(a.palette.Info).Bold(true)
		case "unstaged":
			badgeSt = st.Foreground(a.palette.Warning)
		case "danger":
			badgeSt = st.Foreground(a.palette.Danger).Bold(true)
		}

		px := r.X + 1
		if hasGF && contentW >= 10 {
			px += a.put(px, y, 3, code+" ", badgeSt)
		}
		stat := fmt.Sprintf("+%d/-%d", f.Added, f.Removed)
		sw := displayWidth(stat)
		remW := r.X + contentW - px
		if remW >= sw+6 {
			avail := max(2, remW-sw-2)
			a.put(px, y, avail, a.fitFilePath(f.RelPath, avail), st)
			a.put(r.X+contentW-sw-1, y, sw, stat, st.Foreground(a.palette.Info))
		} else if remW > 1 {
			a.put(px, y, remW-1, a.fitFilePath(f.RelPath, remW-1), st)
		}

		capturedIdx := idx
		a.registerClick(rowR, func() {
			v.fileIdx = capturedIdx
			v.hunkIdx = 0
			v.scroll = 0
			v.horizScroll = 0
			v.focusFiles = false
		})
	}
	if hasSB {
		a.drawScrollbar(r.X+r.W-1, r.Y+1, listH, len(files), v.fileScroll, listH)
	}
}

func (a *App) drawDiffContent(ws *core.Workspace, r core.Rect, f *review.File, fileCount int, v *diffPaneView, focused bool, narrow bool) {
	v.diffRect = r
	if r.W < 6 || r.H < 3 {
		return
	}
	bodyR := core.Rect{X: r.X, Y: r.Y + 1, W: r.W, H: r.H - 1}
	effectiveSplit := v.splitAt(bodyR.W)

	// Header line with clickable [← Files] pill, file path, stage toggle, and effective view mode
	hdrR := core.Rect{X: r.X, Y: r.Y, W: r.W, H: 1}
	a.fill(hdrR, a.styles.Raised)
	x := r.X
	if narrow || fileCount > 1 {
		backLbl := fmt.Sprintf(" %s Files(%d) ", a.arrowLeft(), fileCount)
		bw := a.drawPill(x, r.Y, backLbl, a.styles.Surface.Foreground(a.palette.Accent).Bold(true))
		a.registerClick(core.Rect{X: x, Y: r.Y, W: bw, H: 1}, func() {
			v.focusFiles = true
		})
		x += bw + 1
	}

	// Right-side file quick action pills: [Stage/Unstage] [Split/Unified] [Open]
	rx := r.X + r.W
	if gf, ok := ws.Review.GitFileStatus(f.RelPath); ok {
		stLbl := " Stage "
		stStyle := a.styles.Surface.Foreground(a.palette.Success)
		if gf.Staged() && !gf.Changed() {
			stLbl = " Unstage "
			stStyle = a.styles.Surface.Foreground(a.palette.Warning)
		}
		pw := displayWidth(stLbl)
		if rx-pw > x+10 {
			rx -= pw
			a.drawPill(rx, r.Y, stLbl, stStyle)
			fileCopy := f
			a.registerClick(core.Rect{X: rx, Y: r.Y, W: pw, H: 1}, func() {
				a.toggleStageFileAsync(ws, v, fileCopy)
			})
			rx--
		}
	}
	modeLbl := "Unified"
	if effectiveSplit {
		modeLbl = "Split"
	}
	modePill := " " + modeLbl + " "
	if mw := displayWidth(modePill); rx-mw > x+8 {
		rx -= mw
		a.drawPill(rx, r.Y, modePill, a.styles.Surface.Foreground(a.palette.Info))
		a.registerClick(core.Rect{X: rx, Y: r.Y, W: mw, H: 1}, func() {
			v.sideBySide = !v.splitAt(v.diffRect.W)
			v.manualSplit = true
			v.rowsValid = false
		})
		rx--
	}

	extraMode := ""
	if v.wrap {
		extraMode = a.dotSep() + "Wrap"
	} else if v.horizScroll > 0 {
		extraMode = fmt.Sprintf("%s+%d", a.dotSep(), v.horizScroll)
	}
	hdr := fmt.Sprintf("%s (%d hunks%s%s)", f.RelPath, len(f.Hunks), extraMode, "")
	if avail := rx - x; avail > 2 {
		if displayWidth(hdr) > avail {
			hdr = a.fitFilePath(f.RelPath, avail)
		}
		a.put(x, r.Y, avail, hdr, a.styles.Raised.Bold(true))
	}

	if bodyR.H <= 0 {
		return
	}
	a.ensureDiffRowsCache(bodyR.W, f, v, effectiveSplit)

	if effectiveSplit {
		a.drawDiffSideBySide(ws, f, bodyR, v)
		return
	}
	a.drawDiffUnified(ws, f, bodyR, v)
}

type unifiedRow struct {
	isHdr    bool
	hunk     int
	hdrBase  string
	gutter   string
	gutterSt tcell.Style
	codeRuns []styledRun
	baseSt   tcell.Style
}

type splitDiffRow struct {
	isHdr         bool
	hunk          int
	hdrBase       string
	leftGutter    string
	leftGutterSt  tcell.Style
	leftRuns      []styledRun
	leftSt        tcell.Style
	rightGutter   string
	rightGutterSt tcell.Style
	rightRuns     []styledRun
	rightSt       tcell.Style
}

func (a *App) ensureDiffSyntaxCache(f *review.File, v *diffPaneView) {
	key := diffSyntaxCacheKey{
		relPath: f.RelPath,
		fileRev: f.Rev,
	}
	if v.synKey == key {
		return
	}
	v.synKey = key
	v.oldSynLines = syntax.HighlightLines(f.RelPath, f.BaseText)
	v.newSynLines = syntax.HighlightLines(f.RelPath, f.CurrText)
}

func (a *App) buildDiffCodeRuns(text string, synSpans []syntax.Span, wordSpans []review.ByteSpan, baseSt tcell.Style, wordBG tcell.Color) []styledRun {
	if text == "" {
		return nil
	}
	if len(synSpans) == 0 && len(wordSpans) == 0 {
		return []styledRun{{text: expandTabs(text, 2), style: baseSt}}
	}
	n := len(text)
	pts := make([]int, 0, 2+len(synSpans)*2+len(wordSpans)*2)
	pts = append(pts, 0, n)
	for _, sp := range synSpans {
		if sp.Start >= 0 && sp.Start <= n {
			pts = append(pts, sp.Start)
		}
		if sp.End >= 0 && sp.End <= n {
			pts = append(pts, sp.End)
		}
	}
	for _, ws := range wordSpans {
		if ws.Start >= 0 && ws.Start <= n {
			pts = append(pts, ws.Start)
		}
		if ws.End >= 0 && ws.End <= n {
			pts = append(pts, ws.End)
		}
	}
	sort.Ints(pts)

	bg := baseSt.GetBackground()
	runs := make([]styledRun, 0, len(pts))
	si, wi := 0, 0
	for i := 0; i+1 < len(pts); i++ {
		s, e := pts[i], pts[i+1]
		if e <= s {
			continue
		}
		for si < len(synSpans) && synSpans[si].End <= s {
			si++
		}
		for wi < len(wordSpans) && wordSpans[wi].End <= s {
			wi++
		}
		st := baseSt
		curBG := bg
		inWord := wi < len(wordSpans) && wordSpans[wi].Start <= s && wordSpans[wi].End >= e
		if inWord && wordBG.Valid() {
			curBG = wordBG
			st = st.Background(wordBG).Bold(true)
		}
		if si < len(synSpans) && synSpans[si].Start <= s && synSpans[si].End >= e && synSpans[si].Token != syntax.TokenPlain {
			st = a.palette.syntaxStyle(synSpans[si].Token, curBG)
			if inWord {
				st = st.Bold(true)
			}
		}
		seg := expandTabs(text[s:e], 2)
		if len(runs) > 0 && runs[len(runs)-1].style == st {
			runs[len(runs)-1].text += seg
		} else {
			runs = append(runs, styledRun{text: seg, style: st})
		}
	}
	return runs
}

func diffMaxLineNum(f *review.File) int {
	m := 1
	for _, h := range f.Hunks {
		for _, dr := range h.Rows {
			if dr.OldNum > m {
				m = dr.OldNum
			}
			if dr.NewNum > m {
				m = dr.NewNum
			}
		}
	}
	return m
}

func (a *App) ensureDiffRowsCache(bodyW int, f *review.File, v *diffPaneView, split bool) {
	key := diffRowsCacheKey{
		relPath:    f.RelPath,
		fileRev:    f.Rev,
		hunkCount:  len(f.Hunks),
		added:      f.Added,
		removed:    f.Removed,
		width:      bodyW,
		sideBySide: split,
		wrap:       v.wrap,
		palette:    a.palette,
		ascii:      a.ascii,
	}
	if v.rowsValid && v.rowsKey == key {
		return
	}
	a.ensureDiffSyntaxCache(f, v)
	numW := max(4, len(strconv.Itoa(diffMaxLineNum(f))))
	blankNum := strings.Repeat(" ", numW)
	hunkStarts := make([]int, len(f.Hunks))

	synAt := func(lines [][]syntax.Span, oneBased int) []syntax.Span {
		if oneBased <= 0 || oneBased-1 >= len(lines) {
			return nil
		}
		return lines[oneBased-1]
	}

	if split {
		halfW := max(1, (bodyW-2)/2)
		rightW := max(1, bodyW-1-halfW-1)
		leftCodeW := max(1, halfW-(numW+1))
		rightCodeW := max(1, rightW-(numW+1))
		rows := make([]splitDiffRow, 0, len(f.Hunks)*8)
		for hi, h := range f.Hunks {
			hunkStarts[hi] = len(rows)
			rows = append(rows, splitDiffRow{
				isHdr:   true,
				hunk:    hi,
				hdrBase: fmt.Sprintf("@@ Hunk %d/%d  -%d +%d @@", hi+1, len(f.Hunks), h.BaseStartLine+1, h.CurrStartLine+1),
			})
			for _, dr := range h.Rows {
				lGutter, rGutter := "", ""
				lSt, rSt := a.styles.Base, a.styles.Base
				lGutterSt := a.styles.Base.Foreground(a.palette.Disabled)
				rGutterSt := a.styles.Base.Foreground(a.palette.Disabled)
				var lRuns, rRuns []styledRun
				if dr.OldNum > 0 {
					lGutter = fmt.Sprintf("%*d ", numW, dr.OldNum)
					if dr.Removed {
						lSt = a.styles.DiffDel
						lGutterSt = a.styles.DiffDel
						lRuns = a.buildDiffCodeRuns(dr.OldLine, synAt(v.oldSynLines, dr.OldNum), dr.OldSpans, a.styles.DiffDel, a.palette.DiffDelWordBG)
					} else {
						lRuns = a.buildDiffCodeRuns(dr.OldLine, synAt(v.oldSynLines, dr.OldNum), nil, a.styles.Base, tcell.ColorDefault)
					}
				}
				if dr.NewNum > 0 {
					rGutter = fmt.Sprintf("%*d ", numW, dr.NewNum)
					if dr.Added {
						rSt = a.styles.DiffAdd
						rGutterSt = a.styles.DiffAdd
						rRuns = a.buildDiffCodeRuns(dr.NewLine, synAt(v.newSynLines, dr.NewNum), dr.NewSpans, a.styles.DiffAdd, a.palette.DiffAddWordBG)
					} else {
						rRuns = a.buildDiffCodeRuns(dr.NewLine, synAt(v.newSynLines, dr.NewNum), nil, a.styles.Base, tcell.ColorDefault)
					}
				}
				if !v.wrap {
					rows = append(rows, splitDiffRow{
						hunk:          hi,
						leftGutter:    lGutter,
						leftGutterSt:  lGutterSt,
						leftRuns:      lRuns,
						leftSt:        lSt,
						rightGutter:   rGutter,
						rightGutterSt: rGutterSt,
						rightRuns:     rRuns,
						rightSt:       rSt,
					})
					continue
				}
				lWrapped := [][]styledRun{{}}
				if len(lRuns) > 0 {
					lWrapped = wrapStyledRunsPreserveSpace(lRuns, leftCodeW, leftCodeW)
				}
				rWrapped := [][]styledRun{{}}
				if len(rRuns) > 0 {
					rWrapped = wrapStyledRunsPreserveSpace(rRuns, rightCodeW, rightCodeW)
				}
				lineN := max(len(lWrapped), len(rWrapped))
				for li := 0; li < lineN; li++ {
					lg, rg := "", ""
					var lr, rr []styledRun
					if li == 0 {
						lg, rg = lGutter, rGutter
					} else {
						if lGutter != "" {
							lg = blankNum + " "
						}
						if rGutter != "" {
							rg = blankNum + " "
						}
					}
					if li < len(lWrapped) {
						lr = lWrapped[li]
					}
					if li < len(rWrapped) {
						rr = rWrapped[li]
					}
					rows = append(rows, splitDiffRow{
						hunk:          hi,
						leftGutter:    lg,
						leftGutterSt:  lGutterSt,
						leftRuns:      lr,
						leftSt:        lSt,
						rightGutter:   rg,
						rightGutterSt: rGutterSt,
						rightRuns:     rr,
						rightSt:       rSt,
					})
				}
			}
		}
		v.splitRows = rows
		v.unifiedRows = nil
	} else {
		gutterW := numW*2 + 4 // "%*d %*d + "
		codeW := max(1, bodyW-1-gutterW)
		contGutter := blankNum + " " + blankNum + "   "
		rows := make([]unifiedRow, 0, len(f.Hunks)*8)
		appendCodeRow := func(hi int, gutter string, gutterSt, baseSt tcell.Style, runs []styledRun) {
			if !v.wrap || len(runs) == 0 {
				rows = append(rows, unifiedRow{
					hunk:     hi,
					gutter:   gutter,
					gutterSt: gutterSt,
					codeRuns: runs,
					baseSt:   baseSt,
				})
				return
			}
			wrapped := wrapStyledRunsPreserveSpace(runs, codeW, codeW)
			for li, wr := range wrapped {
				gStr := contGutter
				if li == 0 {
					gStr = gutter
				}
				rows = append(rows, unifiedRow{
					hunk:     hi,
					gutter:   gStr,
					gutterSt: gutterSt,
					codeRuns: wr,
					baseSt:   baseSt,
				})
			}
		}
		for hi, h := range f.Hunks {
			hunkStarts[hi] = len(rows)
			rows = append(rows, unifiedRow{
				isHdr:   true,
				hunk:    hi,
				hdrBase: fmt.Sprintf("@@ Hunk %d/%d  -%d +%d @@", hi+1, len(f.Hunks), h.BaseStartLine+1, h.CurrStartLine+1),
			})
			for _, dr := range h.Rows {
				switch {
				case dr.Removed && dr.Added:
					delGutter := fmt.Sprintf("%*d %s - ", numW, dr.OldNum, blankNum)
					delRuns := a.buildDiffCodeRuns(dr.OldLine, synAt(v.oldSynLines, dr.OldNum), dr.OldSpans, a.styles.DiffDel, a.palette.DiffDelWordBG)
					appendCodeRow(hi, delGutter, a.styles.DiffDel, a.styles.DiffDel, delRuns)

					addGutter := fmt.Sprintf("%s %*d + ", blankNum, numW, dr.NewNum)
					addRuns := a.buildDiffCodeRuns(dr.NewLine, synAt(v.newSynLines, dr.NewNum), dr.NewSpans, a.styles.DiffAdd, a.palette.DiffAddWordBG)
					appendCodeRow(hi, addGutter, a.styles.DiffAdd, a.styles.DiffAdd, addRuns)
				case dr.Removed:
					delGutter := fmt.Sprintf("%*d %s - ", numW, dr.OldNum, blankNum)
					delRuns := a.buildDiffCodeRuns(dr.OldLine, synAt(v.oldSynLines, dr.OldNum), dr.OldSpans, a.styles.DiffDel, a.palette.DiffDelWordBG)
					appendCodeRow(hi, delGutter, a.styles.DiffDel, a.styles.DiffDel, delRuns)
				case dr.Added:
					addGutter := fmt.Sprintf("%s %*d + ", blankNum, numW, dr.NewNum)
					addRuns := a.buildDiffCodeRuns(dr.NewLine, synAt(v.newSynLines, dr.NewNum), dr.NewSpans, a.styles.DiffAdd, a.palette.DiffAddWordBG)
					appendCodeRow(hi, addGutter, a.styles.DiffAdd, a.styles.DiffAdd, addRuns)
				default:
					ctxGutter := fmt.Sprintf("%*d %*d   ", numW, dr.OldNum, numW, dr.NewNum)
					ctxRuns := a.buildDiffCodeRuns(dr.NewLine, synAt(v.newSynLines, dr.NewNum), nil, a.styles.Base, tcell.ColorDefault)
					appendCodeRow(hi, ctxGutter, a.styles.Base.Foreground(a.palette.Disabled), a.styles.Base, ctxRuns)
				}
			}
		}
		v.unifiedRows = rows
		v.splitRows = nil
	}

	v.hunkStartRow = hunkStarts
	maxHoriz := 0
	if !v.wrap {
		if split {
			halfW := max(1, (bodyW-2)/2)
			rightW := max(1, bodyW-1-halfW-1)
			leftCodeW := max(1, halfW-(numW+1))
			rightCodeW := max(1, rightW-(numW+1))
			for _, sr := range v.splitRows {
				if sr.isHdr {
					continue
				}
				if over := styledRunsDisplayWidth(sr.leftRuns) - leftCodeW; over > maxHoriz {
					maxHoriz = over
				}
				if over := styledRunsDisplayWidth(sr.rightRuns) - rightCodeW; over > maxHoriz {
					maxHoriz = over
				}
			}
		} else {
			codeW := max(1, bodyW-1-(numW*2+4))
			for _, ur := range v.unifiedRows {
				if ur.isHdr {
					continue
				}
				if over := styledRunsDisplayWidth(ur.codeRuns) - codeW; over > maxHoriz {
					maxHoriz = over
				}
			}
		}
	}
	v.maxHorizScroll = maxHoriz
	if v.horizScroll > v.maxHorizScroll {
		v.horizScroll = v.maxHorizScroll
	}
	v.rowsKey = key
	v.rowsValid = true
}

func styledRunsDisplayWidth(runs []styledRun) int {
	w := 0
	for _, r := range runs {
		w += displayWidth(r.text)
	}
	return w
}

func (a *App) syncDiffHunkScroll(v *diffPaneView, total, viewH int) {
	maxScroll := max(0, total-viewH)
	if v.followHunk {
		if v.hunkIdx >= 0 && v.hunkIdx < len(v.hunkStartRow) {
			target := v.hunkStartRow[v.hunkIdx]
			if target > 0 && viewH > 3 {
				target--
			}
			v.scroll = max(0, min(maxScroll, target))
		}
		v.followHunk = false
	}
	if v.scroll > maxScroll {
		v.scroll = maxScroll
	}
	if v.scroll < 0 {
		v.scroll = 0
	}
}

func (a *App) drawHunkHeaderRow(ws *core.Workspace, f *review.File, v *diffPaneView, x, y, rowW, hunkIdx int, hdrBase string) {
	marker := "  "
	hSt := a.styles.Surface.Foreground(a.palette.Info)
	if hunkIdx == v.hunkIdx {
		marker = a.caretRight() + " "
		hSt = a.styles.Selection.Foreground(a.palette.Accent).Bold(true)
	}
	a.fill(core.Rect{X: x, Y: y, W: rowW, H: 1}, hSt)
	lbl := marker + hdrBase
	rx := x + rowW
	// Draw clickable [Stage] [Reject] [Accept] pills on the right edge when space allows.
	if ws != nil && f != nil && rowW >= displayWidth(lbl)+24 {
		capturedHunk := hunkIdx
		drawBtn := func(text string, st tcell.Style, onClick func()) {
			bw := displayWidth(text)
			if rx-bw <= x+displayWidth(lbl)+2 {
				return
			}
			rx -= bw
			a.put(rx, y, bw, text, st)
			a.registerClick(core.Rect{X: rx, Y: y, W: bw, H: 1}, onClick)
			rx--
		}
		drawBtn("[S:Stage]", hSt.Foreground(a.palette.Info).Bold(true), func() {
			v.hunkIdx = capturedHunk
			a.stageHunkAsync(ws, v, f, capturedHunk)
		})
		drawBtn("[r:Reject]", hSt.Foreground(a.palette.Danger).Bold(true), func() {
			v.hunkIdx = capturedHunk
			a.runReviewMutationAsync(ws, v, f, capturedHunk, "r")
		})
		drawBtn("[a:Accept]", hSt.Foreground(a.palette.Success).Bold(true), func() {
			v.hunkIdx = capturedHunk
			a.runReviewMutationAsync(ws, v, f, capturedHunk, "a")
		})
	}
	a.put(x, y, max(0, rx-x), a.fit(lbl, max(0, rx-x)), hSt)
	capturedHunk := hunkIdx
	a.registerClick(core.Rect{X: x, Y: y, W: max(0, rx-x), H: 1}, func() {
		v.hunkIdx = capturedHunk
	})
}

func (a *App) drawDiffUnified(ws *core.Workspace, f *review.File, r core.Rect, v *diffPaneView) {
	rows := v.unifiedRows
	total := len(rows)
	a.syncDiffHunkScroll(v, total, r.H)
	if v.horizScroll > v.maxHorizScroll {
		v.horizScroll = v.maxHorizScroll
	}
	if v.horizScroll < 0 {
		v.horizScroll = 0
	}
	rowW := max(0, r.W-1)
	for row := 0; row < min(r.H, total-v.scroll); row++ {
		ur := rows[v.scroll+row]
		y := r.Y + row
		if ur.isHdr {
			a.drawHunkHeaderRow(ws, f, v, r.X, y, rowW, ur.hunk, ur.hdrBase)
			continue
		}
		a.fill(core.Rect{X: r.X, Y: y, W: rowW, H: 1}, ur.baseSt)
		gw := a.put(r.X, y, rowW, ur.gutter, ur.gutterSt)
		codeW := max(0, rowW-gw)
		if codeW > 0 && len(ur.codeRuns) > 0 {
			scrollX := v.horizScroll
			if v.wrap {
				scrollX = 0
			}
			a.drawStyledRunsSlice(r.X+gw, y, codeW, scrollX, ur.codeRuns, ur.baseSt.Foreground(a.palette.Muted))
		}
	}
	a.drawScrollbar(r.X+r.W-1, r.Y, r.H, total, v.scroll, r.H)
}

func (a *App) drawDiffSideBySide(ws *core.Workspace, f *review.File, r core.Rect, v *diffPaneView) {
	rows := v.splitRows
	halfW := max(1, (r.W-2)/2)
	rightW := max(0, r.W-1-halfW-1)
	total := len(rows)
	a.syncDiffHunkScroll(v, total, r.H)
	if v.horizScroll > v.maxHorizScroll {
		v.horizScroll = v.maxHorizScroll
	}
	if v.horizScroll < 0 {
		v.horizScroll = 0
	}
	g := a.glyphs()
	scrollX := v.horizScroll
	if v.wrap {
		scrollX = 0
	}
	for row := 0; row < min(r.H, total-v.scroll); row++ {
		sr := rows[v.scroll+row]
		y := r.Y + row
		if sr.isHdr {
			a.drawHunkHeaderRow(ws, f, v, r.X, y, r.W-1, sr.hunk, sr.hdrBase)
			continue
		}
		a.fill(core.Rect{X: r.X, Y: y, W: halfW, H: 1}, sr.leftSt)
		if sr.leftGutter != "" {
			lgw := a.put(r.X, y, halfW, sr.leftGutter, sr.leftGutterSt)
			if cw := max(0, halfW-lgw); cw > 0 && len(sr.leftRuns) > 0 {
				a.drawStyledRunsSlice(r.X+lgw, y, cw, scrollX, sr.leftRuns, sr.leftSt.Foreground(a.palette.Muted))
			}
		}
		a.put(r.X+halfW, y, 1, g.v, a.styles.Border)
		a.fill(core.Rect{X: r.X + halfW + 1, Y: y, W: rightW, H: 1}, sr.rightSt)
		if sr.rightGutter != "" && rightW > 0 {
			rgw := a.put(r.X+halfW+1, y, rightW, sr.rightGutter, sr.rightGutterSt)
			if cw := max(0, rightW-rgw); cw > 0 && len(sr.rightRuns) > 0 {
				a.drawStyledRunsSlice(r.X+halfW+1+rgw, y, cw, scrollX, sr.rightRuns, sr.rightSt.Foreground(a.palette.Muted))
			}
		}
	}
	a.drawScrollbar(r.X+r.W-1, r.Y, r.H, total, v.scroll, r.H)
}

func (a *App) refreshDiffAsync(ws *core.Workspace, v *diffPaneView) {
	if ws == nil || ws.Review == nil || v == nil || v.mutating {
		return
	}
	v.refreshSeq++
	seq := v.refreshSeq
	v.refreshing = true
	rev := ws.Review
	a.spawnBG(func(bgCtx context.Context) {
		ctx, cancel := context.WithTimeout(bgCtx, diffAsyncTimeout)
		defer cancel()
		err := rev.RefreshFromGit(ctx)
		if bgCtx.Err() != nil {
			return
		}
		a.Post(func() {
			if v.refreshSeq != seq {
				return
			}
			v.refreshing = false
			v.rowsValid = false
			if err != nil {
				a.Toast("Refresh failed: " + err.Error())
			} else {
				a.Toast("Refreshed diff from git")
			}
		})
	})
}

func (a *App) toggleStageFileAsync(ws *core.Workspace, v *diffPaneView, f *review.File) {
	if ws == nil || f == nil || v.mutating {
		return
	}
	if ws.Review.Reloading() {
		a.Toast("Review baseline is reloading after a branch switch")
		return
	}
	gf, ok := ws.Review.GitFileStatus(f.RelPath)
	if !ok {
		gf = gitservice.File{Path: f.RelPath, Index: " ", Worktree: "M"}
	}
	unstage := gf.Staged() && !gf.Changed()
	root := ws.Root
	backend := a.mgr.Backend()
	rev := ws.Review
	v.mutating = true
	a.spawnBG(func(bgCtx context.Context) {
		ctx, cancel := context.WithTimeout(bgCtx, diffAsyncTimeout)
		defer cancel()
		var err error
		if unstage {
			err = backend.GitUnstageFile(ctx, root, gf)
		} else {
			err = backend.GitStageFile(ctx, root, gf)
		}
		if err == nil {
			_ = rev.RefreshFromGit(ctx)
		}
		if bgCtx.Err() != nil {
			return
		}
		a.Post(func() {
			v.mutating = false
			v.rowsValid = false
			if err != nil {
				a.ToastError("Stage toggle failed: " + err.Error())
				return
			}
			if unstage {
				a.Toast("Unstaged " + f.RelPath)
			} else {
				a.Toast("Staged " + f.RelPath)
			}
		})
	})
}

func (a *App) stageOrUnstageAllAsync(ws *core.Workspace, v *diffPaneView, stage bool) {
	if ws == nil || v.mutating {
		return
	}
	if ws.Review.Reloading() {
		a.Toast("Review baseline is reloading after a branch switch")
		return
	}
	root := ws.Root
	backend := a.mgr.Backend()
	rev := ws.Review
	v.mutating = true
	a.spawnBG(func(bgCtx context.Context) {
		ctx, cancel := context.WithTimeout(bgCtx, diffAsyncTimeout)
		defer cancel()
		var err error
		if stage {
			err = backend.GitStageAll(ctx, root)
		} else {
			err = backend.GitUnstageAll(ctx, root)
		}
		if err == nil {
			_ = rev.RefreshFromGit(ctx)
		}
		if bgCtx.Err() != nil {
			return
		}
		a.Post(func() {
			v.mutating = false
			v.rowsValid = false
			if err != nil {
				a.ToastError("Git stage failed: " + err.Error())
				return
			}
			if stage {
				a.ToastSuccess("Staged all changes")
			} else {
				a.Toast("Unstaged all changes")
			}
		})
	})
}

func (a *App) stageHunkAsync(ws *core.Workspace, v *diffPaneView, f *review.File, hunkIdx int) {
	if ws == nil || f == nil || v.mutating {
		return
	}
	if ws.Review.Reloading() {
		a.Toast("Review baseline is reloading after a branch switch")
		return
	}
	gf, ok := ws.Review.GitFileStatus(f.RelPath)
	if !ok || gf.Untracked() || !f.BaseExists || !f.CurrExists {
		// Untracked, newly created, or deleted files stage cleanly at file level.
		a.toggleStageFileAsync(ws, v, f)
		return
	}
	if hunkIdx < 0 || hunkIdx >= len(f.Hunks) {
		return
	}
	targetLine := f.Hunks[hunkIdx].CurrStartLine + 1
	root := ws.Root
	relPath := f.RelPath
	backend := a.mgr.Backend()
	rev := ws.Review
	v.mutating = true
	a.spawnBG(func(bgCtx context.Context) {
		ctx, cancel := context.WithTimeout(bgCtx, diffAsyncTimeout)
		defer cancel()
		var err error
		unstaged := false
		// Try matching an unstaged worktree hunk first; if none, try unstaging a staged hunk.
		hunks, hErr := backend.GitFileHunks(ctx, root, relPath, false)
		if hErr != nil {
			err = hErr
		} else if matched, found := matchGitHunkForLine(hunks, targetLine); found {
			err = backend.GitStageHunk(ctx, root, matched)
		} else {
			shunks, sErr := backend.GitFileHunks(ctx, root, relPath, true)
			if sErr != nil {
				err = sErr
			} else if matched, found := matchGitHunkForLine(shunks, targetLine); found {
				unstaged = true
				err = backend.GitUnstageHunk(ctx, root, matched)
			} else {
				err = fmt.Errorf("no matching git hunk at line %d (use s to stage whole file)", targetLine)
			}
		}
		if err == nil {
			_ = rev.RefreshFromGit(ctx)
		}
		if bgCtx.Err() != nil {
			return
		}
		a.Post(func() {
			v.mutating = false
			v.rowsValid = false
			if err != nil {
				a.ToastError("Hunk stage failed: " + err.Error())
				return
			}
			if unstaged {
				a.Toast("Unstaged hunk")
			} else {
				a.Toast("Staged hunk")
			}
		})
	})
}

func matchGitHunkForLine(hunks []gitservice.Hunk, oneBasedLine int) (gitservice.Hunk, bool) {
	if len(hunks) == 0 {
		return gitservice.Hunk{}, false
	}
	bestIdx := -1
	bestDist := 1 << 30
	for i, h := range hunks {
		lo := h.NewStart
		hi := h.NewStart + max(1, h.NewCount) - 1
		if oneBasedLine >= lo && oneBasedLine <= hi {
			return h, true
		}
		d := lo - oneBasedLine
		if d < 0 {
			d = oneBasedLine - hi
		}
		if d < bestDist {
			bestDist = d
			bestIdx = i
		}
	}
	if bestIdx >= 0 && bestDist <= 6 {
		return hunks[bestIdx], true
	}
	return gitservice.Hunk{}, false
}

func (a *App) confirmDiscardFile(ws *core.Workspace, v *diffPaneView, f *review.File) {
	if ws == nil || f == nil || v.mutating {
		return
	}
	if ws.Review.Reloading() {
		a.Toast("Review baseline is reloading after a branch switch")
		return
	}
	gf, ok := ws.Review.GitFileStatus(f.RelPath)
	if ok && gf.Staged() && !gf.Changed() {
		a.Toast("File has only staged changes; press s to unstage first")
		return
	}
	if !ok {
		gf = gitservice.File{Path: f.RelPath, Index: " ", Worktree: "M"}
	}
	detail := "Restore " + f.RelPath + " from index/HEAD (unstaged changes will be lost)"
	if gf.Untracked() {
		detail = "Permanently delete untracked file " + f.RelPath
	}
	a.openConfirmModal("Discard File Changes?", detail, "Discard "+f.RelPath, func() {
		if v.mutating || ws.Review.Reloading() {
			a.Toast("Another Git operation is already running")
			return
		}
		root := ws.Root
		backend := a.mgr.Backend()
		rev := ws.Review
		v.mutating = true
		a.spawnBG(func(bgCtx context.Context) {
			ctx, cancel := context.WithTimeout(bgCtx, diffAsyncTimeout)
			defer cancel()
			err := backend.GitDiscardFile(ctx, root, gf)
			if err == nil {
				_ = rev.RefreshFromGit(ctx)
			}
			if bgCtx.Err() != nil {
				return
			}
			a.Post(func() {
				v.mutating = false
				v.rowsValid = false
				if err != nil {
					a.ToastError("Discard failed: " + err.Error())
				} else {
					a.Toast("Discarded " + f.RelPath)
				}
			})
		})
	})
}

func (a *App) runReviewMutationAsync(ws *core.Workspace, v *diffPaneView, target *review.File, hunkIdx int, action string) {
	if ws == nil || target == nil || v == nil {
		return
	}
	if ws.Review.Reloading() {
		a.Toast("Review baseline is reloading after a branch switch")
		return
	}
	if v.mutating || v.refreshing {
		return
	}
	absPath := target.AbsPath
	fileRev := target.Rev
	startFile, startFilter := v.fileIdx, v.filterQuery
	rev := ws.Review
	v.mutating = true
	a.spawnBG(func(bgCtx context.Context) {
		var (
			ok  bool
			err error
		)
		switch action {
		case "a":
			ok, err = rev.AcceptHunkByPath(absPath, fileRev, hunkIdx)
		case "A":
			ok, err = rev.AcceptFileByPath(absPath, fileRev)
		case "u":
			ok, err = rev.UndoAcceptByPath(absPath, fileRev)
		case "r":
			err = rev.RejectHunkByPath(absPath, fileRev, hunkIdx)
			ok = err == nil
		case "R":
			err = rev.RejectFileByPath(absPath, fileRev)
			ok = err == nil
		}
		if bgCtx.Err() != nil {
			return
		}
		a.Post(func() {
			v.mutating = false
			v.rowsValid = false
			if err != nil {
				switch action {
				case "a", "A":
					a.Toast("Accept failed: " + err.Error())
				case "u":
					a.Toast("Undo accept failed: " + err.Error())
				default:
					a.Toast("Reject failed: " + err.Error())
				}
				return
			}
			if ok && (action == "a" || action == "r") && v.fileIdx == startFile && v.filterQuery == startFilter && v.hunkIdx == hunkIdx {
				// A resolved hunk disappears. Its successor takes the same index.
				files := filterReviewFiles(rev.Files(), startFilter)
				if startFile < len(files) && startFile >= 0 && files[startFile].AbsPath == absPath && hunkIdx >= len(files[startFile].Hunks) {
					if startFile+1 < len(files) {
						v.fileIdx++
					}
					v.hunkIdx = 0
				} else if startFile >= len(files) || startFile < 0 || files[startFile].AbsPath != absPath {
					v.hunkIdx = 0
				}
				v.followHunk = true
				v.horizScroll = 0
			}
			switch action {
			case "a":
				if ok {
					a.Toast("Accepted hunk (u to undo)")
				}
			case "A":
				if ok {
					a.Toast("Accepted file")
					v.hunkIdx = 0
					v.scroll = 0
					v.horizScroll = 0
				}
			case "u":
				if ok {
					a.Toast("Undid last accept")
				} else {
					a.Toast("Nothing to undo for this file")
				}
			case "r":
				a.Toast("Rejected hunk (restored on disk)")
			case "R":
				a.Toast("Rejected file (restored on disk)")
				v.hunkIdx = 0
				v.scroll = 0
				v.horizScroll = 0
			}
		})
	})
}

func (a *App) hasRefreshingDiff() bool {
	for _, dv := range a.diffViews {
		if dv != nil && (dv.refreshing || dv.mutating) {
			return true
		}
	}
	return false
}

func (a *App) setWorkbenchTab(ws *core.Workspace, v *diffPaneView, tab gitWorkbenchTab) {
	if v == nil {
		return
	}
	v.tab = tab
	switch tab {
	case gitTabHistory:
		a.ensureGitHistory(ws, v)
	case gitTabPRs:
		a.ensurePR(ws, v)
	case gitTabIssues:
		a.ensureIssues(ws, v)
	}
}

func (a *App) handleDiffKey(e *tcell.EventKey, name string) {
	vs := a.currentView()
	ws := vs.WS
	if ws == nil || ws.Review == nil {
		return
	}
	p := vs.ActivePane
	if p == nil {
		return
	}
	v := a.diffView(p.ID)

	// Route non-Changes tabs first.
	switch v.tab {
	case gitTabHistory:
		a.handleGitHistoryKey(ws, v, e, name)
		return
	case gitTabPRs:
		a.handlePRKey(ws, v, e, name)
		return
	case gitTabIssues:
		a.handleIssuesKey(ws, v, e, name)
		return
	}

	// Active filter input inside Changes tab.
	if v.filterActive {
		switch name {
		case "escape":
			v.filterActive = false
			v.filterQuery = ""
			v.filterInput.Clear()
			v.fileIdx = 0
			v.fileScroll = 0
		case "enter":
			v.filterActive = false
			v.filterQuery = strings.TrimSpace(v.filterInput.Value())
			v.fileIdx = 0
			v.fileScroll = 0
		default:
			if handled, changed := v.filterInput.HandleKey(e, name); handled && changed {
				v.filterQuery = strings.TrimSpace(v.filterInput.Value())
				v.fileIdx = 0
				v.fileScroll = 0
			}
		}
		return
	}

	// Global tab switchers & bare-rune actions inside Changes tab (never match Ctrl/Alt chords).
	if e.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) == 0 {
		switch e.Str() {
		case "1":
			a.setWorkbenchTab(ws, v, gitTabChanges)
			return
		case "2":
			a.setWorkbenchTab(ws, v, gitTabHistory)
			return
		case "3", "p":
			a.setWorkbenchTab(ws, v, gitTabPRs)
			return
		case "4", "i":
			a.setWorkbenchTab(ws, v, gitTabIssues)
			return
		case "[":
			a.setWorkbenchTab(ws, v, gitWorkbenchTab((int(v.tab)+3)%4))
			return
		case "]":
			a.setWorkbenchTab(ws, v, gitWorkbenchTab((int(v.tab)+1)%4))
			return
		case "/":
			v.filterActive = true
			v.filterInput.SetValue(v.filterQuery)
			return
		case "c":
			a.openCommitModal(ws)
			return
		case "f":
			a.runGitSyncOp(ws, "fetch")
			return
		case "P":
			a.runGitSyncOp(ws, "push")
			return
		case "F":
			a.runGitSyncOp(ws, "pull")
			return
		case "z":
			a.openStashPushModal(ws)
			return
		}
	}

	if name == "g" && e.Str() == "g" {
		a.refreshDiffAsync(ws, v)
		return
	}
	files := filterReviewFiles(ws.Review.Files(), v.filterQuery)
	if name == "escape" {
		if v.filterQuery != "" {
			v.filterQuery = ""
			v.filterInput.Clear()
			v.fileIdx = 0
			return
		}
		if !v.focusFiles && len(files) > 0 {
			v.focusFiles = true
			return
		}
		a.focusKind(core.PaneAgent)
		a.focus = FocusAgentInput
		return
	}
	if len(files) == 0 {
		return
	}
	// Always clamp indices before acting so background refreshes cannot trigger out-of-bounds panics.
	if v.fileIdx >= len(files) {
		v.fileIdx = len(files) - 1
	}
	if v.fileIdx < 0 {
		v.fileIdx = 0
	}
	if v.hunkIdx >= len(files[v.fileIdx].Hunks) {
		v.hunkIdx = max(0, len(files[v.fileIdx].Hunks)-1)
	}

	switch name {
	case "tab":
		v.focusFiles = !v.focusFiles
	case "backspace":
		if !v.focusFiles {
			v.focusFiles = true
		}
	case "h", "left":
		if !v.focusFiles {
			if !v.wrap && v.horizScroll > 0 {
				v.horizScroll = max(0, v.horizScroll-4)
			} else {
				v.focusFiles = true
			}
		}
	case "l", "right":
		if v.focusFiles {
			v.focusFiles = false
		} else if !v.wrap {
			v.horizScroll = min(v.maxHorizScroll, v.horizScroll+4)
		}
	case "shift+left":
		if !v.focusFiles && !v.wrap {
			v.horizScroll = max(0, v.horizScroll-12)
		}
	case "shift+right":
		if !v.focusFiles && !v.wrap {
			v.horizScroll = min(v.maxHorizScroll, v.horizScroll+12)
		}
	case "0":
		if !v.focusFiles {
			v.horizScroll = 0
		}
	case "w":
		v.wrap = !v.wrap
		v.horizScroll = 0
		v.rowsValid = false
		if v.wrap {
			a.Toast("Diff: Soft wrap on")
		} else {
			a.Toast("Diff: Soft wrap off")
		}
	case "v":
		v.sideBySide = !v.splitAt(v.diffRect.W)
		v.manualSplit = true
		v.rowsValid = false
	case "j", "down":
		if v.focusFiles {
			if v.fileIdx+1 < len(files) {
				v.fileIdx++
				v.followFiles = true
				v.hunkIdx = 0
				v.scroll = 0
				v.horizScroll = 0
			}
		} else {
			v.scroll++
		}
	case "k", "up":
		if v.focusFiles {
			if v.fileIdx > 0 {
				v.fileIdx--
				v.followFiles = true
				v.hunkIdx = 0
				v.scroll = 0
				v.horizScroll = 0
			}
		} else if v.scroll > 0 {
			v.scroll--
		}
	case "pagedown", "ctrl+d":
		if v.focusFiles {
			v.fileIdx = min(len(files)-1, v.fileIdx+10)
			v.followFiles = true
			v.hunkIdx = 0
			v.scroll = 0
			v.horizScroll = 0
		} else {
			v.scroll += 12
		}
	case "pageup", "ctrl+u":
		if v.focusFiles {
			v.fileIdx = max(0, v.fileIdx-10)
			v.followFiles = true
			v.hunkIdx = 0
			v.scroll = 0
			v.horizScroll = 0
		} else {
			v.scroll = max(0, v.scroll-12)
		}
	case "enter":
		if v.focusFiles {
			v.focusFiles = false
		}
	case "n":
		if e.Str() == "N" { // normalizeKey lowercases runes; N steps back
			a.prevDiffHunk(v, files)
			return
		}
		if v.fileIdx < len(files) && v.hunkIdx+1 < len(files[v.fileIdx].Hunks) {
			v.hunkIdx++
			v.followHunk = true
		} else if v.fileIdx+1 < len(files) {
			v.fileIdx++
			v.followFiles = true
			v.hunkIdx = 0
			v.scroll = 0
			v.horizScroll = 0
			v.followHunk = true
		}
	case "shift+n":
		a.prevDiffHunk(v, files)
	case "o":
		if v.fileIdx >= 0 && v.fileIdx < len(files) {
			targetFile := files[v.fileIdx]
			rel := targetFile.RelPath
			targetLine := 0
			if v.hunkIdx >= 0 && v.hunkIdx < len(targetFile.Hunks) {
				targetLine = max(0, targetFile.Hunks[v.hunkIdx].CurrStartLine)
			}
			fp := a.focusKind(core.PaneFiles)
			if fp != nil {
				fc := paneFilesCtrl(ws, fp)
				fv := a.filesView(fp.ID)
				a.focus = FocusFiles
				a.recordMRUFile(ws.Root, rel)
				a.openFileAsync(fc, fp.ID, rel, func() {
					fv.focusTree = false
					fv.codeLine = targetLine
					fv.codeScroll = max(0, targetLine-3)
					fv.followCode = true
					fv.horizScroll = 0
					fv.selAnchor = -1
				})
			}
		}
	default:
		if e.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) != 0 {
			return
		}
		switch e.Str() {
		case "H":
			if !v.focusFiles && !v.wrap {
				v.horizScroll = max(0, v.horizScroll-12)
			}
			return
		case "L":
			if !v.focusFiles && !v.wrap {
				v.horizScroll = min(v.maxHorizScroll, v.horizScroll+12)
			}
			return
		case "s":
			a.toggleStageFileAsync(ws, v, files[v.fileIdx])
			return
		case "S":
			a.stageHunkAsync(ws, v, files[v.fileIdx], v.hunkIdx)
			return
		case "x":
			a.confirmDiscardFile(ws, v, files[v.fileIdx])
			return
		case "a", "A", "r", "R", "u":
			a.runReviewMutationAsync(ws, v, files[v.fileIdx], v.hunkIdx, e.Str())
			return
		}
	}
}

func (a *App) prevDiffHunk(v *diffPaneView, files []*review.File) {
	if len(files) == 0 {
		return
	}
	if v.fileIdx >= len(files) {
		v.fileIdx = len(files) - 1
	}
	if v.fileIdx < 0 {
		v.fileIdx = 0
	}
	if v.hunkIdx > 0 {
		v.hunkIdx--
		v.followHunk = true
	} else if v.fileIdx > 0 {
		v.fileIdx--
		v.followFiles = true
		v.hunkIdx = max(0, len(files[v.fileIdx].Hunks)-1)
		v.scroll = 0
		v.horizScroll = 0
		v.followHunk = true
	}
}

func (v *diffPaneView) splitAt(width int) bool {
	return v.sideBySide && (width >= 76 || v.manualSplit && width >= 40)
}
