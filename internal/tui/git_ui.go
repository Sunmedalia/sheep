package tui

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"dodo/internal/core"
	gitservice "dodo/internal/git"
	"dodo/internal/syntax"
	"github.com/gdamore/tcell/v3"
)

const ghTimeout = 20 * time.Second

// ---------------------------------------------------------------------------
// Local branch picker (opened by clicking the branch name)
// ---------------------------------------------------------------------------

// openBranchModal lists the local branches of the active task's repository.
// Selecting another branch asks before switching the task's checkout to it.
func (a *App) openBranchModal() {
	a.openBranchPicker(nil)
}

func (a *App) openBranchDropdown(anchor core.Rect) {
	a.openBranchPicker(&anchor)
}

func (a *App) openBranchPicker(anchor *core.Rect) {
	ws := a.currentWorkspace()
	if ws == nil {
		return
	}
	root, wsID := ws.Root, ws.ID
	backend := a.mgr.Backend()
	var anchorCopy *core.Rect
	if anchor != nil {
		c := *anchor
		anchorCopy = &c
	}
	a.branchPickerSeq++
	seq := a.branchPickerSeq
	a.spawnBG(func(bgCtx context.Context) {
		ctx, cancel := context.WithTimeout(bgCtx, 10*time.Second)
		defer cancel()
		branches, err := backend.GitBranches(ctx, root)
		if bgCtx.Err() != nil {
			return
		}
		a.Post(func() {
			if a.branchPickerSeq != seq || a.modal != nil || a.formModal != nil {
				return
			}
			curWS := a.mgr.ActiveWorkspace()
			if curWS == nil || curWS.ID != wsID {
				return
			}
			if err != nil {
				a.Toast("Branches: " + err.Error())
				return
			}
			a.showBranchPicker(wsID, root, branches, anchorCopy)
		})
	})
}

func (a *App) showBranchModal(wsID int, root string, branches []gitservice.Branch) {
	a.showBranchPicker(wsID, root, branches, nil)
}

func (a *App) showBranchPicker(wsID int, root string, branches []gitservice.Branch, anchor *core.Rect) {
	var items []ModalItem
	current := ""
	for _, b := range branches {
		if b.Remote {
			continue
		}
		b := b
		if b.Current {
			current = b.Name
		}
		detail := b.Hash
		if b.Subject != "" {
			detail += "  " + b.Subject
		}
		badge := ""
		switch {
		case b.Current:
			badge = "current"
		case b.Worktree != "":
			badge = "worktree"
		case b.Upstream != "":
			badge = b.Upstream
		}
		items = append(items, ModalItem{Label: b.Name, Detail: detail, Badge: badge, Action: func() {
			a.confirmSwitchBranch(wsID, root, b)
		}})
	}
	if len(items) == 0 {
		a.Toast("No local branches")
		return
	}
	if current != "" && a.checkoutBranch(root, "") != current {
		a.mgr.SetWorkspaceBranch(wsID, current)
	}
	// Keep the checked-out branch on top so the list opens on it.
	for i, it := range items {
		if it.Badge == "current" && i > 0 {
			copy(items[1:i+1], items[0:i])
			items[0] = it
			break
		}
	}
	// Append quick Git branch management actions at the bottom so existing index
	// assumptions for local branches stay intact while exposing creation & workbench.
	branchCount := len(items)
	ws := a.currentWorkspace()
	if ws != nil && ws.ID == wsID {
		items = append(items,
			ModalItem{
				Label:  "+ New Branch…",
				Detail: "Create a new branch from HEAD in " + root,
				Badge:  "create",
				Action: func() { a.openCreateBranchModal(ws, "") },
			},
			ModalItem{
				Label:  "Manage Branches & History…",
				Detail: "Open the Git Workbench History/Branches tab",
				Badge:  "workbench",
				Action: func() {
					a.openHistoryView()
					if p := a.currentPane(); p != nil && p.Kind == core.PaneDiff {
						v := a.diffView(p.ID)
						v.histSub = historySubBranches
						a.ensureGitHistory(ws, v)
					}
				},
			},
		)
	}
	title := fmt.Sprintf("Local Branches (%d)", branchCount)
	a.openModal(&Modal{
		Title:       title,
		Placeholder: "Filter branches…",
		Hint:        "On " + fallback(current, "detached HEAD") + " · Enter switches · Esc closes",
		Filterable:  true,
		Items:       items,
		Dropdown:    anchor != nil,
		Anchor:      anchor,
		mouseSelect: true,
	})
}

// branchSwitchMessage describes the outcome of a branch switch. A switch can
// fail in git, leave the resulting branch unconfirmed, and fail to rebuild the
// Diff review independently, so each combination is reported as it is.
func branchSwitchMessage(target, branch string, issues int, err error) string {
	const retry = " (g in Diff retries)"
	incomplete := errors.Is(err, core.ErrSwitchIncomplete)
	unconfirmed := errors.Is(err, core.ErrCheckoutUnconfirmed)
	rebuildFailed := errors.Is(err, core.ErrReviewRebuild)
	switch {
	case incomplete && unconfirmed && rebuildFailed:
		return "Switch to " + target + " reported an error and the current branch could not be confirmed; old Diff baselines were cleared, rebuild failed" + retry + ": " + err.Error()
	case incomplete && unconfirmed:
		return "Switch to " + target + " reported an error and the current branch could not be confirmed; Diff baselines were rebuilt from the current HEAD: " + err.Error()
	case incomplete && rebuildFailed:
		return "Checkout changed to " + branch + ", but git reported an error (hook?) and the Diff review rebuild failed" + retry + ": " + err.Error()
	case incomplete:
		return "Checkout changed to " + branch + ", but git reported an error (hook?); Diff baselines were rebuilt: " + err.Error()
	case rebuildFailed:
		return "Switched to " + branch + ", but the Diff review rebuild failed" + retry + ": " + err.Error()
	case err != nil:
		return "Switch failed: " + err.Error()
	}
	msg := "Switched to " + branch
	if issues > 0 {
		msg += fmt.Sprintf(" · %d changed file(s) not reviewable, see Diff", issues)
	}
	return msg
}

// checkoutBranch returns the branch recorded for a task on root, or def.
func (a *App) checkoutBranch(root, def string) string {
	for _, ws := range a.mgr.Workspaces() {
		if ws.Root == root {
			return fallback(a.mgr.WorkspaceBranch(ws), def)
		}
	}
	return def
}

// reviewIssueCount counts files left out of the Diff review of the active task on root.
func (a *App) reviewIssueCount(root string) int {
	if ws := a.currentWorkspace(); ws != nil && ws.Root == root {
		return len(ws.Review.Issues())
	}
	return 0
}

func (a *App) hasLoadingPR() bool {
	for _, st := range a.prStates {
		if st == nil {
			continue
		}
		for _, lc := range st.lists {
			if lc != nil && lc.loading {
				return true
			}
		}
		for _, d := range st.details {
			if d != nil && d.loading {
				return true
			}
		}
		for _, df := range st.diffs {
			if df != nil && df.loading {
				return true
			}
		}
	}
	return a.hasLoadingIssues() || a.hasLoadingHistory()
}

func fallback(s, def string) string {
	if strings.TrimSpace(s) == "" {
		return def
	}
	return s
}

func (a *App) confirmSwitchBranch(wsID int, root string, b gitservice.Branch) {
	if b.Current {
		a.Toast("Already on " + b.Name)
		return
	}
	if b.Worktree != "" {
		a.Toast(b.Name + " is checked out in " + b.Worktree)
		return
	}
	name := b.Name
	a.openConfirmModal("Switch Branch", "git switch "+name+" in "+root, "Switch to "+name, func() {
		// Freeze every task's review on this checkout before HEAD moves.
		finish, err := a.mgr.BeginBranchSwitch(root)
		if err != nil {
			a.Toast(err.Error())
			return
		}
		a.spawnBG(func(bgCtx context.Context) {
			ctx, cancel := context.WithTimeout(bgCtx, 30*time.Second)
			defer cancel()
			err := finish(ctx, name)
			if bgCtx.Err() != nil {
				return
			}
			a.Post(func() {
				a.invalidatePRDetails(root)
				a.invalidateHistoryState(root)
				a.Toast(branchSwitchMessage(name, a.checkoutBranch(root, name), a.reviewIssueCount(root), err))
			})
		})
	})
}

// ---------------------------------------------------------------------------
// Pull Request workbench tab (Open / Merged / Closed / All + PR Diff)
// ---------------------------------------------------------------------------

const prPageSize = 30

// prDetail is one cached `gh pr view` result.
type prDetail struct {
	seq     uint64
	loading bool
	pr      *gitservice.PullRequest // nil with err == nil: the branch has no PR
	err     error
}

type prPatchRowsKey struct {
	fileIdx int
	palette Palette
	ascii   bool
}

// prDiffCache holds a parsed `gh pr diff` for one PR number along with cached
// syntax-highlighted rows per file so scrolling stays O(viewportH).
type prDiffCache struct {
	seq      uint64
	loading  bool
	raw      string
	files    []gitservice.ParsedPatchFile
	err      error
	rowCache map[prPatchRowsKey][]unifiedRow
}

// prListCache caches one `gh pr list --state <state>` bucket.
type prListCache struct {
	seq     uint64
	loading bool
	fetched bool
	limit   int
	search  string
	items   []gitservice.PRSummary
	err     error
}

type prRowsCacheKey struct {
	key       string
	detailSeq uint64
	branch    string
	width     int
	focused   bool
	palette   Palette
	ascii     bool
}

// prState caches gh pull request results per repository root; touched only on UI loop.
type prState struct {
	details map[string]*prDetail
	diffs   map[int]*prDiffCache
	lists   map[gitservice.PRState]*prListCache
}

// prKey identifies a pane's selection: an explicit PR number, or the PR of a branch.
func prKey(number int, branch string) string {
	if number > 0 {
		return fmt.Sprintf("#%d", number)
	}
	return "branch:" + branch
}

func (a *App) prStateFor(root string) *prState {
	if a.prStates == nil {
		a.prStates = map[string]*prState{}
	}
	st := a.prStates[root]
	if st == nil {
		st = &prState{
			details: map[string]*prDetail{},
			diffs:   map[int]*prDiffCache{},
			lists:   map[gitservice.PRState]*prListCache{},
		}
		a.prStates[root] = st
	}
	return st
}

func (st *prState) listFor(state gitservice.PRState) *prListCache {
	state = gitservice.NormalizePRState(state)
	if st.lists == nil {
		st.lists = map[gitservice.PRState]*prListCache{}
	}
	lc := st.lists[state]
	if lc == nil {
		lc = &prListCache{limit: prPageSize}
		st.lists[state] = lc
	}
	return lc
}

func (a *App) nextPRSeq() uint64 {
	a.prSeq++
	return a.prSeq
}

// invalidatePRDetails drops cached PR details & diffs for root (e.g. after branch switch or comment).
func (a *App) invalidatePRDetails(root string) {
	if st := a.prStates[root]; st != nil {
		st.details = map[string]*prDetail{}
		st.diffs = map[int]*prDiffCache{}
	}
}

// invalidateAllPRState drops cached PR details, diffs, and all state lists (e.g. after create/merge/close).
func (a *App) invalidateAllPRState(root string) {
	if st := a.prStates[root]; st != nil {
		st.details = map[string]*prDetail{}
		st.diffs = map[int]*prDiffCache{}
		st.lists = map[gitservice.PRState]*prListCache{}
	}
}

func (a *App) prSelection(ws *core.Workspace, v *diffPaneView) (string, *prDetail) {
	key := prKey(v.prNumber, a.mgr.WorkspaceBranch(ws))
	return key, a.prStateFor(ws.Root).details[key]
}

func (a *App) ensurePR(ws *core.Workspace, v *diffPaneView) {
	if ws == nil || v == nil {
		return
	}
	st := a.prStateFor(ws.Root)
	state := gitservice.NormalizePRState(v.prState)
	v.prState = state
	lc := st.listFor(state)
	if (!lc.fetched && !lc.loading) || (lc.search != v.prSearchQuery && !lc.loading) {
		a.fetchPRListState(ws.Root, state, lc.limit, v.prSearchQuery)
	}
	if v.prAutoSelectFirst && lc.fetched {
		v.prAutoSelectFirst = false
		if len(lc.items) > 0 {
			v.prNumber = lc.items[0].Number
			v.prScroll = 0
			v.prDiffFileIdx = 0
			v.prDiffScroll = 0
			v.prRowsCacheValid = false
		}
	}
	if key, d := a.prSelection(ws, v); d == nil {
		a.fetchPRDetail(ws.Root, key, v.prNumber)
	}
}

func (a *App) fetchPRDetail(root, key string, number int) {
	st := a.prStateFor(root)
	d := &prDetail{seq: a.nextPRSeq(), loading: true}
	st.details[key] = d
	seq := d.seq
	backend := a.mgr.Backend()
	a.spawnBG(func(bgCtx context.Context) {
		ctx, cancel := context.WithTimeout(bgCtx, ghTimeout)
		defer cancel()
		pr, err := backend.GitViewPullRequest(ctx, root, number)
		if bgCtx.Err() != nil {
			return
		}
		a.Post(func() {
			cur := a.prStateFor(root).details[key]
			if cur == nil || cur.seq != seq {
				return
			}
			cur.loading, cur.pr, cur.err = false, pr, err
		})
	})
}

func (a *App) fetchPRListState(root string, state gitservice.PRState, limit int, search string) {
	state = gitservice.NormalizePRState(state)
	st := a.prStateFor(root)
	lc := st.listFor(state)
	lc.seq = a.nextPRSeq()
	lc.loading = true
	lc.limit = limit
	lc.search = search
	seq := lc.seq
	backend := a.mgr.Backend()
	a.spawnBG(func(bgCtx context.Context) {
		ctx, cancel := context.WithTimeout(bgCtx, ghTimeout)
		defer cancel()
		list, err := backend.GitListPullRequestsWithOptions(ctx, root, gitservice.PRListOptions{
			State:  state,
			Limit:  limit,
			Search: search,
		})
		if bgCtx.Err() != nil {
			return
		}
		a.Post(func() {
			cur := a.prStateFor(root).listFor(state)
			if cur.seq != seq {
				return
			}
			cur.loading, cur.fetched = false, true
			cur.items, cur.err = list, err
		})
	})
}

func (a *App) ensurePRDiff(root string, number int) *prDiffCache {
	st := a.prStateFor(root)
	if df, ok := st.diffs[number]; ok {
		return df
	}
	df := &prDiffCache{seq: a.nextPRSeq(), loading: true}
	st.diffs[number] = df
	seq := df.seq
	backend := a.mgr.Backend()
	a.spawnBG(func(bgCtx context.Context) {
		ctx, cancel := context.WithTimeout(bgCtx, ghTimeout)
		defer cancel()
		raw, err := backend.GitPullRequestDiff(ctx, root, number)
		var parsed []gitservice.ParsedPatchFile
		if err == nil {
			parsed = gitservice.ParseUnifiedDiff(raw)
		}
		if bgCtx.Err() != nil {
			return
		}
		a.Post(func() {
			cur := a.prStateFor(root).diffs[number]
			if cur == nil || cur.seq != seq {
				return
			}
			cur.loading = false
			cur.raw = raw
			cur.files = parsed
			cur.err = err
		})
	})
	return df
}

func (a *App) refreshPR(ws *core.Workspace, v *diffPaneView) {
	state := gitservice.NormalizePRState(v.prState)
	key, d := a.prSelection(ws, v)
	if d != nil && d.pr != nil {
		delete(a.prStateFor(ws.Root).diffs, d.pr.Number)
	}
	a.fetchPRDetail(ws.Root, key, v.prNumber)
	lc := a.prStateFor(ws.Root).listFor(state)
	a.fetchPRListState(ws.Root, state, lc.limit, v.prSearchQuery)
}

func (a *App) selectPR(ws *core.Workspace, v *diffPaneView, number int) {
	v.prNumber = number
	v.prScroll = 0
	v.prDiffFileIdx = 0
	v.prDiffScroll = 0
	v.prRowsCacheValid = false
	a.ensurePR(ws, v)
}

func (a *App) togglePRView(ws *core.Workspace, v *diffPaneView) {
	if v.tab == gitTabPRs {
		a.setWorkbenchTab(ws, v, gitTabChanges)
	} else {
		a.setWorkbenchTab(ws, v, gitTabPRs)
	}
}

// openPRView focuses the Diff pane and switches it to the PRs tab.
func (a *App) openPRView() {
	p := a.focusKind(core.PaneDiff)
	ws := a.currentWorkspace()
	if p == nil || ws == nil {
		return
	}
	a.SyncFocusWithActivePane()
	v := a.diffView(p.ID)
	a.setWorkbenchTab(ws, v, gitTabPRs)
}

// drawDiffTabs draws the 4-Tab Git Workbench switcher on the first inner row.
func (a *App) drawDiffTabs(ws *core.Workspace, r core.Rect, v *diffPaneView, changes int) {
	a.fill(core.Rect{X: r.X, Y: r.Y, W: r.W, H: 1}, a.styles.Surface)
	x := r.X
	tab := func(label string, active bool, onClick func()) {
		st := a.styles.Surface.Foreground(a.palette.Muted)
		if active {
			st = a.styles.AccentPill
		}
		if x+displayWidth(label) > r.X+r.W {
			return
		}
		w := a.drawPill(x, r.Y, label, st)
		a.registerClick(core.Rect{X: x, Y: r.Y, W: w, H: 1}, onClick)
		x += w + 1
	}

	changesLbl := " Changes "
	if changes > 0 {
		changesLbl = fmt.Sprintf(" Changes %d ", changes)
	}
	tab(changesLbl, v.tab == gitTabChanges, func() {
		a.setWorkbenchTab(ws, v, gitTabChanges)
	})
	tab(" History ", v.tab == gitTabHistory, func() {
		a.setWorkbenchTab(ws, v, gitTabHistory)
	})
	prLbl := " PRs "
	if _, d := a.prSelection(ws, v); d != nil && d.pr != nil {
		prLbl = fmt.Sprintf(" PR #%d ", d.pr.Number)
	}
	tab(prLbl, v.tab == gitTabPRs, func() {
		a.setWorkbenchTab(ws, v, gitTabPRs)
	})
	issueLbl := " Issues "
	if v.issueNumber > 0 {
		issueLbl = fmt.Sprintf(" Issue #%d ", v.issueNumber)
	}
	tab(issueLbl, v.tab == gitTabIssues, func() {
		a.setWorkbenchTab(ws, v, gitTabIssues)
	})

	if rest := r.X + r.W - x; rest > 6 {
		hint := "1-4 tabs"
		if st := ws.Review.GitStatus(); st.Ahead > 0 || st.Behind > 0 {
			if a.ascii {
				hint = fmt.Sprintf("+%d/-%d · 1-4", st.Ahead, st.Behind)
			} else {
				hint = fmt.Sprintf("↑%d ↓%d · 1-4", st.Ahead, st.Behind)
			}
		}
		hw := min(rest-1, displayWidth(hint))
		a.put(r.X+r.W-hw-1, r.Y, hw, a.fit(a.cleanASCII(hint), hw), a.styles.Surface.Foreground(a.palette.Disabled))
	}
}

var prStateTabs = []struct {
	state gitservice.PRState
	label string
}{
	{gitservice.PRStateOpen, "Open"},
	{gitservice.PRStateMerged, "Merged"},
	{gitservice.PRStateClosed, "Closed"},
	{gitservice.PRStateAll, "All"},
}

func (a *App) drawPRView(ws *core.Workspace, r core.Rect, v *diffPaneView, focused bool) {
	a.fill(r, a.styles.Base)
	if r.W < 10 || r.H < 4 {
		return
	}
	a.ensurePR(ws, v)
	st := a.prStateFor(ws.Root)
	curState := gitservice.NormalizePRState(v.prState)
	lc := st.listFor(curState)

	// Row 0: State filter pills [Open | Merged | Closed | All] + search + [+ New PR]
	barR := core.Rect{X: r.X, Y: r.Y, W: r.W, H: 1}
	a.fill(barR, a.styles.Raised)
	x := r.X + 1
	for _, item := range prStateTabs {
		stItem := item.state
		active := stItem == curState
		ps := a.styles.Raised.Foreground(a.palette.Muted)
		if active {
			ps = a.styles.AccentPill
		}
		lbl := " " + item.label + " "
		if x+displayWidth(lbl) > r.X+r.W-12 {
			break
		}
		w := a.drawPill(x, r.Y, lbl, ps)
		a.registerClick(core.Rect{X: x, Y: r.Y, W: w, H: 1}, func() {
			a.switchPRStateFilter(ws, v, stItem)
		})
		x += w + 1
	}

	rx := r.X + r.W - 1
	newPRLbl := " +New PR "
	if nw := displayWidth(newPRLbl); rx-nw > x+4 {
		rx -= nw
		a.drawPill(rx, r.Y, newPRLbl, a.styles.Surface.Foreground(a.palette.Success))
		a.registerClick(core.Rect{X: rx, Y: r.Y, W: nw, H: 1}, func() {
			a.openCreatePRModal(ws)
		})
		rx--
	}

	if v.prSearchOn && rx-x > 6 {
		pw := a.put(x, r.Y, rx-x, "/ ", a.styles.Raised.Foreground(a.palette.Accent).Bold(true))
		cx := v.prSearchInput.Render(a, x+pw, r.Y, max(1, rx-x-pw), a.styles.Raised, a.styles.Raised.Foreground(a.palette.Disabled), "search PRs (Enter)…", false)
		if focused && a.screen != nil && a.modal == nil && a.formModal == nil {
			a.screen.ShowCursor(cx, r.Y)
		}
	} else if v.prSearchQuery != "" && rx-x > 6 {
		a.put(x, r.Y, rx-x, a.fit("Query: "+v.prSearchQuery+" [Esc]", rx-x), a.styles.Raised.Foreground(a.palette.Accent))
	}

	body := core.Rect{X: r.X, Y: r.Y + 1, W: r.W, H: max(0, r.H-2)}
	hintR := core.Rect{X: r.X, Y: r.Y + r.H - 1, W: r.W, H: 1}
	a.fill(hintR, a.styles.Raised)
	hint := "f state · Tab pane · d diff · C new · x checkout · M merge · R review · a comment · X close/reopen · A agent · w web · # num · g refresh"
	if v.prSearchOn {
		hint = "Search PRs: type query · Enter run gh search · Esc clear"
	}
	a.put(hintR.X+1, hintR.Y, max(0, hintR.W-2), a.fit(a.cleanASCII(hint), max(0, hintR.W-2)), a.styles.Raised.Foreground(a.palette.Muted))

	if body.H < 2 {
		return
	}

	narrow := body.W < 72
	if narrow {
		if body.H >= 14 {
			listH := min(9, max(4, body.H/3))
			listR := core.Rect{X: body.X, Y: body.Y, W: body.W, H: listH}
			a.drawPRListPanel(ws, listR, lc, v, focused && v.prFocusList)
			g := a.glyphs()
			a.put(body.X, body.Y+listH, body.W, strings.Repeat(g.h, body.W), a.styles.Border)
			detailR := core.Rect{X: body.X, Y: body.Y + listH + 1, W: body.W, H: max(0, body.H-listH-1)}
			a.drawPRDetailPanel(ws, detailR, v, focused && !v.prFocusList, false)
			return
		}
		if v.prFocusList {
			a.drawPRListPanel(ws, body, lc, v, focused)
			return
		}
		a.drawPRDetailPanel(ws, body, v, focused, true)
		return
	}

	listW := min(46, max(28, body.W*38/100))
	listR := core.Rect{X: body.X, Y: body.Y, W: listW, H: body.H}
	a.drawPRListPanel(ws, listR, lc, v, focused && v.prFocusList)
	g := a.glyphs()
	for y := body.Y; y < body.Y+body.H; y++ {
		a.put(body.X+listW, y, 1, g.v, a.styles.Border)
	}
	detailR := core.Rect{X: body.X + listW + 1, Y: body.Y, W: body.W - listW - 1, H: body.H}
	a.drawPRDetailPanel(ws, detailR, v, focused && !v.prFocusList, false)
}

func (a *App) switchPRStateFilter(ws *core.Workspace, v *diffPaneView, state gitservice.PRState) {
	state = gitservice.NormalizePRState(state)
	if v.prState == state {
		return
	}
	v.prState = state
	v.prListIdx = 0
	v.prListScroll = 0
	v.prShowDiff = false
	v.prAutoSelectFirst = true
	a.ensurePR(ws, v)
}

func (a *App) prStateGlyph(state string, isDraft bool) (string, tcell.Style) {
	st := strings.ToUpper(state)
	switch {
	case isDraft && st == "OPEN":
		if a.ascii {
			return "D", a.styles.Muted
		}
		return "◌", a.styles.Muted
	case st == "MERGED":
		if a.ascii {
			return "M", a.styles.Info
		}
		return "⊕", a.styles.Info
	case st == "CLOSED":
		if a.ascii {
			return "X", a.styles.Danger
		}
		return "⊗", a.styles.Danger
	default:
		if a.ascii {
			return "O", a.styles.Success
		}
		return "●", a.styles.Success
	}
}

func (a *App) drawPRListPanel(ws *core.Workspace, r core.Rect, lc *prListCache, v *diffPaneView, focused bool) {
	v.prListRect = r
	a.fill(r, a.styles.Surface)
	if r.W < 6 || r.H < 2 {
		return
	}
	branch := a.mgr.WorkspaceBranch(ws)
	curState := strings.ToUpper(string(gitservice.NormalizePRState(v.prState)))
	hdrSt := a.styles.Surface.Foreground(a.palette.Muted).Bold(true)
	if focused {
		hdrSt = a.styles.Surface.Foreground(a.palette.Accent).Bold(true)
	}
	title := fmt.Sprintf("%s PULL REQUESTS (%d)", curState, len(lc.items))
	if lc.fetched && len(lc.items) >= lc.limit {
		title = fmt.Sprintf("%s PULL REQUESTS (newest %d)", curState, len(lc.items))
	}
	a.put(r.X+1, r.Y, max(0, r.W-2), a.fit(title, max(0, r.W-2)), hdrSt)

	muted := a.styles.Surface.Foreground(a.palette.Muted)
	if lc.err != nil && !lc.loading {
		a.put(r.X+1, r.Y+1, max(0, r.W-2), a.fit(a.warnGlyph()+" "+lc.err.Error(), max(0, r.W-2)), a.styles.Warning)
		return
	}
	if !lc.fetched {
		a.put(r.X+1, r.Y+1, max(0, r.W-2), spinnerGlyph(a.animFrame, a.ascii)+" Loading pull requests"+a.ellipsis(), muted)
		return
	}
	if len(lc.items) == 0 {
		a.put(r.X+1, r.Y+1, max(0, r.W-2), fmt.Sprintf("No %s pull requests.", strings.ToLower(curState)), muted)
		return
	}

	_, activeDetail := a.prSelection(ws, v)
	activeNum := v.prNumber
	if activeDetail != nil && activeDetail.pr != nil {
		activeNum = activeDetail.pr.Number
	}

	// Use compact 1-row entries when stacked vertically, rich 2-row cards when tall.
	listH := max(1, r.H-1)
	perItem := 2
	if listH <= 8 {
		perItem = 1
	}
	visibleItems := max(1, listH/perItem)
	if v.prListIdx >= len(lc.items) {
		v.prListIdx = len(lc.items) - 1
	}
	if v.prListIdx < 0 {
		v.prListIdx = 0
	}
	if !v.prListManualScroll {
		if v.prListIdx < v.prListScroll {
			v.prListScroll = v.prListIdx
		}
		if v.prListIdx >= v.prListScroll+visibleItems {
			v.prListScroll = v.prListIdx - visibleItems + 1
		}
	}
	maxScr := max(0, len(lc.items)-visibleItems)
	if v.prListScroll > maxScr {
		v.prListScroll = maxScr
	}

	contentW := max(1, r.W-1)
	y := r.Y + 1
	for i := v.prListScroll; i < len(lc.items) && y < r.Y+r.H; i++ {
		s := lc.items[i]
		selected := (i == v.prListIdx && focused) || s.Number == activeNum
		rowSt := a.styles.Surface
		metaSt := muted
		if selected {
			rowSt = a.styles.Selection.Bold(true)
			metaSt = a.styles.Selection.Foreground(a.palette.Muted)
			h := min(perItem, r.Y+r.H-y)
			a.fill(core.Rect{X: r.X, Y: y, W: contentW, H: h}, rowSt)
		}
		glyph, gSt := a.prStateGlyph(s.State, s.IsDraft)
		if selected {
			gSt = rowSt.Foreground(gSt.GetForeground()).Bold(true)
		}
		px := r.X + 1
		px += a.put(px, y, 2, glyph+" ", gSt)
		headLine := fmt.Sprintf("#%d %s", s.Number, s.Title)
		a.put(px, y, max(0, r.X+contentW-px), a.fit(headLine, max(0, r.X+contentW-px)), rowSt)

		if perItem > 1 && y+1 < r.Y+r.H {
			meta := "  " + s.HeadRef
			if s.BaseRef != "" {
				meta += a.arrowRight() + s.BaseRef
			}
			meta += a.dotSep() + "@" + s.Author
			if s.ReviewDecision == "APPROVED" {
				if a.ascii {
					meta += a.dotSep() + "+ok"
				} else {
					meta += a.dotSep() + "✓"
				}
			} else if s.ReviewDecision == "CHANGES_REQUESTED" {
				if a.ascii {
					meta += a.dotSep() + "!chg"
				} else {
					meta += a.dotSep() + "✗"
				}
			}
			if s.HeadRef == branch && branch != "" {
				meta += a.dotSep() + "branch"
			}
			a.put(r.X+1, y+1, max(0, contentW-1), a.fit(meta, max(0, contentW-1)), metaSt)
		}

		capturedIdx := i
		capturedNum := s.Number
		a.registerClick(core.Rect{X: r.X, Y: y, W: contentW, H: min(perItem, r.Y+r.H-y)}, func() {
			v.prListIdx = capturedIdx
			v.prFocusList = false
			a.selectPR(ws, v, capturedNum)
		})
		y += perItem
	}

	if y < r.Y+r.H {
		if lc.loading {
			a.put(r.X+1, y, contentW-1, spinnerGlyph(a.animFrame, a.ascii)+" loading"+a.ellipsis(), muted)
		} else if len(lc.items) >= lc.limit {
			moreLbl := fmt.Sprintf("  %s Load %d more (m)", a.ellipsis(), prPageSize)
			a.put(r.X+1, y, contentW-1, a.fit(moreLbl, contentW-1), a.styles.Surface.Foreground(a.palette.Accent))
			a.registerClick(core.Rect{X: r.X, Y: y, W: contentW, H: 1}, func() {
				a.fetchPRListState(ws.Root, gitservice.NormalizePRState(v.prState), lc.limit+prPageSize, v.prSearchQuery)
			})
		}
	}
	a.drawScrollbar(r.X+r.W-1, r.Y+1, listH, len(lc.items), v.prListScroll, visibleItems)
}

func (a *App) drawPRDetailPanel(ws *core.Workspace, r core.Rect, v *diffPaneView, focused bool, narrow bool) {
	v.prDetailRect = r
	a.fill(r, a.styles.Base)
	if r.W < 8 || r.H < 3 {
		return
	}
	branch := a.mgr.WorkspaceBranch(ws)
	key, d := a.prSelection(ws, v)

	// Sub-header action bar for PR detail
	hdrR := core.Rect{X: r.X, Y: r.Y, W: r.W, H: 1}
	a.fill(hdrR, a.styles.Raised)
	x := r.X + 1
	if narrow {
		back := " " + a.arrowLeft() + " PRs "
		bw := a.drawPill(x, r.Y, back, a.styles.Surface.Foreground(a.palette.Accent).Bold(true))
		a.registerClick(core.Rect{X: x, Y: r.Y, W: bw, H: 1}, func() { v.prFocusList = true })
		x += bw + 1
	}

	var activePR *gitservice.PullRequest
	if d != nil {
		activePR = d.pr
	}
	if activePR != nil {
		pill := func(lbl string, st tcell.Style, click func()) {
			pw := displayWidth(lbl)
			if x+pw > r.X+r.W-1 {
				return
			}
			a.drawPill(x, r.Y, lbl, st)
			a.registerClick(core.Rect{X: x, Y: r.Y, W: pw, H: 1}, click)
			x += pw + 1
		}
		ovSt := a.styles.Surface.Foreground(a.palette.Muted)
		dfSt := a.styles.Surface.Foreground(a.palette.Muted)
		if !v.prShowDiff {
			ovSt = a.styles.AccentPill
		} else {
			dfSt = a.styles.AccentPill
		}
		pill(" Overview ", ovSt, func() { v.prShowDiff = false })
		pill(fmt.Sprintf(" Files(%d) ", activePR.ChangedFiles), dfSt, func() {
			v.prShowDiff = true
			a.ensurePRDiff(ws.Root, activePR.Number)
		})
		pill(" Checkout ", a.styles.Surface.Foreground(a.palette.Info), func() {
			a.checkoutPRAsync(ws, activePR.Number)
		})
		if strings.EqualFold(activePR.State, "OPEN") {
			pill(" Merge ", a.styles.Surface.Foreground(a.palette.Success).Bold(true), func() {
				a.openMergePRModal(ws, activePR)
			})
			pill(" Review ", a.styles.Surface.Foreground(a.palette.Accent), func() {
				a.openReviewPRModal(ws, activePR)
			})
		}
		pill(" Comment ", a.styles.Surface.Foreground(a.palette.Muted), func() {
			a.openCommentPRModal(ws, activePR)
		})
		pill(" "+a.arrowRight()+"Agent ", a.styles.Surface.Foreground(a.palette.Info).Bold(true), func() {
			a.sendPRToAgent(activePR)
		})
	} else {
		lbl := "Current branch: " + fallback(branch, "(detached)")
		if v.prNumber > 0 {
			lbl = fmt.Sprintf("Pull Request #%d", v.prNumber)
		}
		a.put(x, r.Y, max(0, r.X+r.W-x-1), a.fit(lbl, max(0, r.X+r.W-x-1)), a.styles.Raised.Foreground(a.palette.Muted))
	}

	bodyR := core.Rect{X: r.X, Y: r.Y + 1, W: r.W, H: max(0, r.H-1)}
	if bodyR.H <= 0 {
		return
	}

	// PR Files / Diff sub-view
	if v.prShowDiff && activePR != nil {
		a.drawPRDiffSubView(ws, bodyR, activePR, v)
		return
	}

	w := max(4, bodyR.W-3)
	loading := d == nil || d.loading
	cacheKey := prRowsCacheKey{
		key:     key,
		branch:  branch,
		width:   w,
		focused: focused,
		palette: a.palette,
		ascii:   a.ascii,
	}
	if d != nil {
		cacheKey.detailSeq = d.seq
	}

	var rows []richDetailRow
	if !loading && v.prRowsCacheValid && v.prRowsCacheKey == cacheKey {
		rows = v.prCachedRows
	} else {
		rows = a.buildPRDetailRows(ws, v, d, branch, w, focused)
		if !loading {
			v.prRowsCacheKey = cacheKey
			v.prCachedRows = rows
			v.prRowsCacheValid = true
		} else {
			v.prRowsCacheValid = false
		}
	}

	total := len(rows)
	if v.prScroll > max(0, total-bodyR.H) {
		v.prScroll = max(0, total-bodyR.H)
	}
	if v.prScroll < 0 {
		v.prScroll = 0
	}
	for i := 0; i < min(bodyR.H, total-v.prScroll); i++ {
		row := rows[v.prScroll+i]
		y := bodyR.Y + i
		a.drawRenderedLine(bodyR.X+1, y, w, row.line)
		if row.click != nil {
			a.registerClick(core.Rect{X: bodyR.X, Y: y, W: max(0, bodyR.W-1), H: 1}, row.click)
		}
	}
	a.drawScrollbar(bodyR.X+bodyR.W-1, bodyR.Y, bodyR.H, total, v.prScroll, bodyR.H)
}

func (a *App) buildPRDetailRows(ws *core.Workspace, v *diffPaneView, d *prDetail, branch string, w int, focused bool) []richDetailRow {
	var rows []richDetailRow
	addText := func(text string, style tcell.Style, click func()) {
		rows = append(rows, richDetailRow{line: renderedLine{text: text, style: style}, click: click})
	}
	addWrapped := func(text string, style tcell.Style) {
		for _, ln := range wrapText(text, w) {
			addText(ln, style, nil)
		}
	}
	addMarkdown := func(md string) {
		for _, rl := range a.renderMarkdown(md, max(4, w-2), mdRenderOpts{ShowCodeLineNums: false}) {
			rows = append(rows, richDetailRow{line: rl})
		}
	}

	base := a.styles.Base
	muted := base.Foreground(a.palette.Muted)
	header := base.Foreground(a.palette.Muted).Bold(true)
	if focused {
		header = base.Foreground(a.palette.Accent).Bold(true)
	}

	if v.prNumber != 0 {
		addText(a.arrowLeft()+" Back to current branch PR (c)", base.Foreground(a.palette.Accent), func() {
			a.selectPR(ws, v, 0)
		})
	}

	switch {
	case d == nil || d.loading:
		what := "this branch's pull request"
		if v.prNumber > 0 {
			what = fmt.Sprintf("pull request #%d", v.prNumber)
		}
		addText(spinnerGlyph(a.animFrame, a.ascii)+" Loading "+what+" via gh"+a.ellipsis(), muted, nil)
		return rows
	case d.err != nil:
		addWrapped(a.warnGlyph()+" "+d.err.Error(), a.styles.Warning)
		addText("Requires the GitHub CLI: install gh and run `gh auth login`.", muted, nil)
		return rows
	case d.pr == nil:
		addText("No pull request for branch "+fallback(branch, "(detached)")+".", muted, nil)
		addText("Select a PR from the list, or press C to create one.", muted, nil)
		return rows
	}

	pr := d.pr
	addWrapped(fmt.Sprintf("#%d  %s", pr.Number, pr.Title), base.Foreground(a.palette.Accent).Bold(true))

	state := strings.ToUpper(pr.State)
	stateSt := a.styles.Success
	switch {
	case pr.IsDraft && state == "OPEN":
		state, stateSt = "DRAFT", muted
	case state == "MERGED":
		stateSt = base.Foreground(a.palette.Info)
	case state == "CLOSED":
		stateSt = a.styles.Danger
	}
	meta := state + "  @" + pr.Author
	if pr.MergedAt != "" {
		if t, err := time.Parse(time.RFC3339, pr.MergedAt); err == nil {
			meta += a.dotSep() + "merged " + t.Local().Format("2006-01-02 15:04")
		}
	} else if t, err := time.Parse(time.RFC3339, pr.UpdatedAt); err == nil {
		meta += a.dotSep() + "updated " + t.Local().Format("2006-01-02 15:04")
	}
	addText(meta, stateSt.Bold(true), nil)
	addText(pr.HeadRef+" "+a.arrowRight()+" "+pr.BaseRef, base, nil)
	addText(fmt.Sprintf("+%d -%d%s%d files%s%d comments", pr.Additions, pr.Deletions, a.dotSep(), pr.ChangedFiles, a.dotSep(), pr.Comments), base.Foreground(a.palette.Info), nil)
	if len(pr.Labels) > 0 {
		addWrapped("Labels: "+strings.Join(pr.Labels, ", "), muted)
	}
	if len(pr.Assignees) > 0 {
		addWrapped("Assignees: @"+strings.Join(pr.Assignees, ", @"), muted)
	}

	reviewTxt := humanEnum(pr.ReviewDecision, "no decision")
	reviewSt := muted
	switch pr.ReviewDecision {
	case "APPROVED":
		reviewSt = a.styles.Success
	case "CHANGES_REQUESTED":
		reviewSt = a.styles.Danger
	case "REVIEW_REQUIRED":
		reviewSt = a.styles.Warning
	}
	addText("Review: "+reviewTxt+"   Merge: "+humanEnum(pr.Mergeable, "unknown"), reviewSt, nil)

	// Checks
	if len(pr.Checks) > 0 {
		pass, fail, pend := 0, 0, 0
		for _, c := range pr.Checks {
			switch c.State() {
			case "pass":
				pass++
			case "fail":
				fail++
			case "pending":
				pend++
			}
		}
		addText("", base, nil)
		if a.ascii {
			addText(fmt.Sprintf("CHECKS  +%d  x%d  *%d", pass, fail, pend), header, nil)
		} else {
			addText(fmt.Sprintf("CHECKS  ✓%d  ✗%d  ●%d", pass, fail, pend), header, nil)
		}
		for _, c := range pr.Checks {
			glyph, st := "●", a.styles.Warning
			switch c.State() {
			case "pass":
				glyph, st = "✓", a.styles.Success
			case "fail":
				glyph, st = "✗", a.styles.Danger
			case "skip":
				glyph, st = "–", muted
			}
			if a.ascii {
				glyph = map[string]string{"✓": "+", "✗": "x", "●": "*", "–": "-"}[glyph]
			}
			addText("  "+glyph+" "+c.Name, st, nil)
		}
	}

	// Reviewers
	if len(pr.Reviews) > 0 {
		latest := map[string]string{}
		var order []string
		for _, rv := range pr.Reviews {
			if _, ok := latest[rv.Author]; !ok {
				order = append(order, rv.Author)
			}
			if rv.State != "COMMENTED" || latest[rv.Author] == "" {
				latest[rv.Author] = rv.State
			}
		}
		addText("", base, nil)
		addText(fmt.Sprintf("REVIEWERS (%d)", len(order)), header, nil)
		for _, who := range order {
			st := muted
			switch latest[who] {
			case "APPROVED":
				st = a.styles.Success
			case "CHANGES_REQUESTED":
				st = a.styles.Danger
			}
			addText("  @"+who+"  "+humanEnum(latest[who], ""), st, nil)
		}
	}

	// Description (Markdown)
	addText("", base, nil)
	addText("DESCRIPTION", header, nil)
	if strings.TrimSpace(pr.Body) == "" {
		addText("  (no description)", muted, nil)
	} else {
		addMarkdown(strings.TrimSpace(pr.Body))
	}

	// Comments thread (Markdown)
	if len(pr.CommentList) > 0 {
		addText("", base, nil)
		addText(fmt.Sprintf("COMMENTS (%d)", len(pr.CommentList)), header, nil)
		for _, cm := range pr.CommentList {
			ts := ""
			if t, err := time.Parse(time.RFC3339, cm.CreatedAt); err == nil {
				ts = a.dotSep() + t.Local().Format("2006-01-02 15:04")
			}
			addText("@"+fallback(cm.Author, "user")+ts, base.Foreground(a.palette.Info).Bold(true), nil)
			if strings.TrimSpace(cm.Body) != "" {
				addMarkdown(strings.TrimSpace(cm.Body))
			}
			addText("", base, nil)
		}
	}

	if pr.URL != "" {
		addText("", base, nil)
		addText(pr.URL, base.Foreground(a.palette.Info).Underline(true), nil)
	}
	return rows
}

func (a *App) drawPRDiffSubView(ws *core.Workspace, r core.Rect, pr *gitservice.PullRequest, v *diffPaneView) {
	df := a.ensurePRDiff(ws.Root, pr.Number)
	muted := a.styles.Base.Foreground(a.palette.Muted)
	if df.loading {
		a.put(r.X+2, r.Y+1, max(0, r.W-4), spinnerGlyph(a.animFrame, a.ascii)+fmt.Sprintf(" Loading diff for PR #%d", pr.Number)+a.ellipsis(), muted)
		return
	}
	if df.err != nil {
		a.put(r.X+2, r.Y+1, max(0, r.W-4), a.fit(a.warnGlyph()+" "+df.err.Error(), max(0, r.W-4)), a.styles.Warning)
		return
	}
	if len(df.files) == 0 {
		a.put(r.X+2, r.Y+1, max(0, r.W-4), "No diff available for this pull request.", muted)
		return
	}
	if v.prDiffFileIdx >= len(df.files) {
		v.prDiffFileIdx = len(df.files) - 1
	}
	if v.prDiffFileIdx < 0 {
		v.prDiffFileIdx = 0
	}

	// Top strip lists PR changed files (compact 3-6 rows), bottom renders syntax-highlighted patch.
	if r.H < 2 {
		return
	}
	filesH := min(r.H, min(max(2, len(df.files)+1), max(3, r.H/3)))
	filesR := core.Rect{X: r.X, Y: r.Y, W: r.W, H: filesH}
	a.fill(filesR, a.styles.Surface)
	a.put(r.X+1, r.Y, max(0, r.W-2), a.fit(fmt.Sprintf("PR #%d CHANGED FILES (%d)  [n/N switch file]", pr.Number, len(df.files)), max(0, r.W-2)), a.styles.Surface.Foreground(a.palette.Accent).Bold(true))

	bodyFilesH := max(1, filesH-1)
	fileStart := max(0, min(v.prDiffFileIdx, len(df.files)-bodyFilesH))
	for row := 0; row < min(bodyFilesH, len(df.files)-fileStart); row++ {
		idx := fileStart + row
		pf := df.files[idx]
		fy := r.Y + 1 + row
		rowR := core.Rect{X: r.X, Y: fy, W: max(1, r.W-1), H: 1}
		st := a.styles.Surface.Foreground(a.palette.Muted)
		if idx == v.prDiffFileIdx {
			st = a.styles.Selection.Bold(true)
			a.fill(rowR, st)
		}
		stat := fmt.Sprintf("+%d/-%d", pf.Additions, pf.Deletions)
		line := fmt.Sprintf(" %s  %s", pf.Status, pf.DisplayPath())
		sw := displayWidth(stat)
		if r.W > sw+10 {
			a.put(r.X+1, fy, max(0, r.W-sw-3), a.fit(line, max(0, r.W-sw-3)), st)
			a.put(r.X+r.W-sw-2, fy, sw, stat, st.Foreground(a.palette.Info))
		} else {
			a.put(r.X+1, fy, max(0, r.W-2), a.fit(line, max(0, r.W-2)), st)
		}
		fi := idx
		a.registerClick(rowR, func() {
			v.prDiffFileIdx = fi
			v.prDiffScroll = 0
		})
	}

	diffY := r.Y + filesH
	diffR := core.Rect{X: r.X, Y: diffY, W: r.W, H: max(0, r.Y+r.H-diffY)}
	if diffR.H < 2 {
		return
	}
	g := a.glyphs()
	a.put(diffR.X, diffR.Y, diffR.W, strings.Repeat(g.h, diffR.W), a.styles.Border)
	contentR := core.Rect{X: diffR.X, Y: diffR.Y + 1, W: diffR.W, H: diffR.H - 1}
	a.drawParsedPatchFile(contentR, df, v.prDiffFileIdx, &v.prDiffScroll)
}

func (a *App) drawParsedPatchFile(r core.Rect, df *prDiffCache, fileIdx int, scroll *int) {
	if r.H <= 0 || r.W < 6 || df == nil || fileIdx < 0 || fileIdx >= len(df.files) {
		return
	}
	pf := df.files[fileIdx]
	if pf.Binary {
		a.put(r.X+2, r.Y, max(0, r.W-4), "Binary file diff.", a.styles.Base.Foreground(a.palette.Muted))
		return
	}
	cacheKey := prPatchRowsKey{fileIdx: fileIdx, palette: a.palette, ascii: a.ascii}
	rows, ok := df.rowCache[cacheKey]
	if !ok {
		maxNum := 1
		totalLines := 0
		for _, h := range pf.Hunks {
			totalLines += len(h.Lines)
			for _, ln := range h.Lines {
				if ln.OldNum > maxNum {
					maxNum = ln.OldNum
				}
				if ln.NewNum > maxNum {
					maxNum = ln.NewNum
				}
			}
		}
		numW := max(4, len(strconv.Itoa(maxNum)))
		blank := strings.Repeat(" ", numW)
		path := pf.DisplayPath()

		// Batch-highlight all hunk lines of this file in a single lexer pass.
		var sb strings.Builder
		for _, h := range pf.Hunks {
			for _, ln := range h.Lines {
				sb.WriteString(ln.Text)
				sb.WriteByte('\n')
			}
		}
		synLines := syntax.HighlightLines(path, sb.String())

		rows = make([]unifiedRow, 0, totalLines+len(pf.Hunks))
		lineIdx := 0
		for hi, h := range pf.Hunks {
			rows = append(rows, unifiedRow{isHdr: true, hunk: hi, hdrBase: h.Header})
			for _, ln := range h.Lines {
				var syn []syntax.Span
				if lineIdx < len(synLines) {
					syn = synLines[lineIdx]
				}
				lineIdx++
				switch ln.Kind {
				case gitservice.PatchLineDel:
					rows = append(rows, unifiedRow{
						gutter:   fmt.Sprintf("%*d %s - ", numW, ln.OldNum, blank),
						gutterSt: a.styles.DiffDel,
						baseSt:   a.styles.DiffDel,
						codeRuns: a.buildDiffCodeRuns(ln.Text, syn, nil, a.styles.DiffDel, tcell.ColorDefault),
					})
				case gitservice.PatchLineAdd:
					rows = append(rows, unifiedRow{
						gutter:   fmt.Sprintf("%s %*d + ", blank, numW, ln.NewNum),
						gutterSt: a.styles.DiffAdd,
						baseSt:   a.styles.DiffAdd,
						codeRuns: a.buildDiffCodeRuns(ln.Text, syn, nil, a.styles.DiffAdd, tcell.ColorDefault),
					})
				default:
					rows = append(rows, unifiedRow{
						gutter:   fmt.Sprintf("%*d %*d   ", numW, ln.OldNum, numW, ln.NewNum),
						gutterSt: a.styles.Base.Foreground(a.palette.Disabled),
						baseSt:   a.styles.Base,
						codeRuns: a.buildDiffCodeRuns(ln.Text, syn, nil, a.styles.Base, tcell.ColorDefault),
					})
				}
			}
		}
		if df.rowCache == nil {
			df.rowCache = map[prPatchRowsKey][]unifiedRow{}
		}
		if len(df.rowCache) >= 32 {
			df.rowCache = map[prPatchRowsKey][]unifiedRow{}
		}
		df.rowCache[cacheKey] = rows
	}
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

func (a *App) checkoutPRAsync(ws *core.Workspace, number int) {
	if ws == nil || number <= 0 {
		return
	}
	root := ws.Root
	backend := a.mgr.Backend()
	a.openConfirmModal(fmt.Sprintf("Checkout PR #%d?", number), fmt.Sprintf("Run `gh pr checkout %d` in %s", number, root), fmt.Sprintf("Checkout PR #%d", number), func() {
		a.runCheckoutOpAsync(ws, "", fmt.Sprintf("Checking out PR #%d", number), func(ctx context.Context) error {
			return backend.GitCheckoutPullRequest(ctx, root, number)
		}, func(err error) {
			if err != nil {
				a.ToastError("Checkout PR failed: " + err.Error())
			} else {
				a.ToastSuccess(fmt.Sprintf("Checked out PR #%d", number))
			}
		})
	})
}

func (a *App) confirmTogglePRState(ws *core.Workspace, pr *gitservice.PullRequest) {
	if ws == nil || pr == nil {
		return
	}
	st := strings.ToUpper(pr.State)
	if st == "MERGED" {
		a.Toast("Merged PRs cannot be closed or reopened")
		return
	}
	closing := st == "OPEN"
	title := fmt.Sprintf("Reopen PR #%d?", pr.Number)
	btn := fmt.Sprintf("Reopen #%d", pr.Number)
	if closing {
		title = fmt.Sprintf("Close PR #%d?", pr.Number)
		btn = fmt.Sprintf("Close #%d", pr.Number)
	}
	root := ws.Root
	num := pr.Number
	backend := a.mgr.Backend()
	a.openConfirmModal(title, pr.Title, btn, func() {
		a.spawnBG(func(bgCtx context.Context) {
			ctx, cancel := context.WithTimeout(bgCtx, ghTimeout)
			defer cancel()
			var err error
			if closing {
				err = backend.GitClosePullRequest(ctx, root, num)
			} else {
				err = backend.GitReopenPullRequest(ctx, root, num)
			}
			if bgCtx.Err() != nil {
				return
			}
			a.Post(func() {
				if err != nil {
					a.ToastError("PR update failed: " + err.Error())
					return
				}
				a.invalidateAllPRState(root)
				if closing {
					a.ToastSuccess(fmt.Sprintf("Closed PR #%d", num))
				} else {
					a.ToastSuccess(fmt.Sprintf("Reopened PR #%d", num))
				}
			})
		})
	})
}

func (a *App) sendPRToAgent(pr *gitservice.PullRequest) {
	if pr == nil {
		return
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "Please review pull request #%d: %s\n", pr.Number, pr.Title)
	fmt.Fprintf(&sb, "Branch: %s -> %s | State: %s | Changes: +%d -%d (%d files)\n", pr.HeadRef, pr.BaseRef, pr.State, pr.Additions, pr.Deletions, pr.ChangedFiles)
	if pr.URL != "" {
		fmt.Fprintf(&sb, "URL: %s\n", pr.URL)
	}
	if body := strings.TrimSpace(pr.Body); body != "" {
		body = truncateRunes(body, 2000, "\n...(truncated)")
		fmt.Fprintf(&sb, "\nDescription:\n%s\n", body)
	}
	a.prefillAgentComposer(sb.String(), fmt.Sprintf("Loaded PR #%d into Agent composer", pr.Number))
}

func truncateRunes(s string, maxRunes int, suffix string) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + suffix
}

// openPRByNumberModal asks for a PR number, reaching PRs beyond the loaded list.
func (a *App) openPRByNumberModal(ws *core.Workspace, v *diffPaneView) {
	a.openModal(&Modal{
		Title:       "Open Pull Request",
		Placeholder: "PR number (e.g. 123)…",
		Hint:        "Enter shows the PR in the Git Workbench · Esc cancels",
		OnSubmit: func(input string) {
			n, err := strconv.Atoi(strings.TrimPrefix(strings.TrimSpace(input), "#"))
			if err != nil || n <= 0 {
				a.Toast("Enter a pull request number")
				return
			}
			v.prFocusList = false
			a.selectPR(ws, v, n)
		},
	})
}

// humanEnum turns GitHub enum values like CHANGES_REQUESTED into "changes requested".
func humanEnum(s, def string) string {
	if s == "" {
		return def
	}
	return strings.ToLower(strings.ReplaceAll(s, "_", " "))
}

// handlePRKey handles keys while the Git Workbench shows the PRs tab.
func (a *App) handlePRKey(ws *core.Workspace, v *diffPaneView, e *tcell.EventKey, name string) {
	st := a.prStateFor(ws.Root)
	curState := gitservice.NormalizePRState(v.prState)
	lc := st.listFor(curState)

	if v.prSearchOn {
		switch name {
		case "escape":
			v.prSearchOn = false
			v.prSearchQuery = ""
			v.prSearchInput.Clear()
			a.fetchPRListState(ws.Root, curState, lc.limit, "")
		case "enter":
			v.prSearchOn = false
			v.prSearchQuery = strings.TrimSpace(v.prSearchInput.Value())
			v.prListIdx = 0
			v.prListScroll = 0
			a.fetchPRListState(ws.Root, curState, lc.limit, v.prSearchQuery)
		default:
			_, _ = v.prSearchInput.HandleKey(e, name)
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
			return
		case "4", "i":
			a.setWorkbenchTab(ws, v, gitTabIssues)
			return
		case "[":
			a.setWorkbenchTab(ws, v, gitTabHistory)
			return
		case "]":
			a.setWorkbenchTab(ws, v, gitTabIssues)
			return
		case "#":
			a.openPRByNumberModal(ws, v)
			return
		case "/":
			v.prSearchOn = true
			v.prSearchInput.SetValue(v.prSearchQuery)
			return
		case "f":
			nextIdx := 0
			for i, item := range prStateTabs {
				if item.state == curState {
					nextIdx = (i + 1) % len(prStateTabs)
					break
				}
			}
			a.switchPRStateFilter(ws, v, prStateTabs[nextIdx].state)
			return
		case "C":
			a.openCreatePRModal(ws)
			return
		case "d":
			if _, d := a.prSelection(ws, v); d != nil && d.pr != nil {
				v.prShowDiff = !v.prShowDiff
				v.prFocusList = false
				if v.prShowDiff {
					a.ensurePRDiff(ws.Root, d.pr.Number)
				}
			}
			return
		case "x":
			if _, d := a.prSelection(ws, v); d != nil && d.pr != nil {
				a.checkoutPRAsync(ws, d.pr.Number)
			}
			return
		case "M":
			if _, d := a.prSelection(ws, v); d != nil && d.pr != nil {
				a.openMergePRModal(ws, d.pr)
			}
			return
		case "R":
			if _, d := a.prSelection(ws, v); d != nil && d.pr != nil {
				a.openReviewPRModal(ws, d.pr)
			}
			return
		case "a":
			if _, d := a.prSelection(ws, v); d != nil && d.pr != nil {
				a.openCommentPRModal(ws, d.pr)
			}
			return
		case "X":
			if _, d := a.prSelection(ws, v); d != nil && d.pr != nil {
				a.confirmTogglePRState(ws, d.pr)
			}
			return
		case "A":
			if _, d := a.prSelection(ws, v); d != nil && d.pr != nil {
				a.sendPRToAgent(d.pr)
			}
			return
		case "y":
			if _, d := a.prSelection(ws, v); d != nil && d.pr != nil && d.pr.URL != "" {
				a.copyToClipboard(d.pr.URL, "PR URL")
			}
			return
		}
	}

	switch name {
	case "escape":
		if v.prSearchQuery != "" {
			v.prSearchQuery = ""
			v.prSearchInput.Clear()
			a.fetchPRListState(ws.Root, curState, lc.limit, "")
			return
		}
		if v.prShowDiff {
			v.prShowDiff = false
			return
		}
		a.setWorkbenchTab(ws, v, gitTabChanges)
	case "p":
		a.setWorkbenchTab(ws, v, gitTabChanges)
	case "tab":
		v.prFocusList = !v.prFocusList
	case "h", "left":
		v.prFocusList = true
	case "l", "right":
		v.prFocusList = false
	case "enter":
		if v.prFocusList && v.prListIdx >= 0 && v.prListIdx < len(lc.items) {
			a.selectPR(ws, v, lc.items[v.prListIdx].Number)
			v.prFocusList = false
		}
	case "g":
		if e.Str() == "G" {
			if v.prShowDiff {
				v.prDiffScroll += 10000
			} else {
				v.prScroll += 10000
			}
		} else {
			a.refreshPR(ws, v)
			a.Toast("Refreshing pull requests…")
		}
	case "shift+g", "end":
		if v.prShowDiff {
			v.prDiffScroll += 10000
		} else {
			v.prScroll += 10000
		}
	case "home":
		if v.prShowDiff {
			v.prDiffScroll = 0
		} else {
			v.prScroll = 0
		}
	case "j", "down":
		if v.prFocusList {
			v.prListManualScroll = false
			if v.prListIdx+1 < len(lc.items) {
				v.prListIdx++
				a.selectPR(ws, v, lc.items[v.prListIdx].Number)
			}
		} else if v.prShowDiff {
			v.prDiffScroll++
		} else {
			v.prScroll++
		}
	case "k", "up":
		if v.prFocusList {
			v.prListManualScroll = false
			if v.prListIdx > 0 {
				v.prListIdx--
				a.selectPR(ws, v, lc.items[v.prListIdx].Number)
			}
		} else if v.prShowDiff {
			v.prDiffScroll = max(0, v.prDiffScroll-1)
		} else {
			v.prScroll = max(0, v.prScroll-1)
		}
	case "pagedown", "ctrl+d":
		if v.prShowDiff {
			v.prDiffScroll += 12
		} else if !v.prFocusList {
			v.prScroll += 12
		} else if len(lc.items) > 0 {
			v.prListManualScroll = false
			v.prListIdx = min(len(lc.items)-1, v.prListIdx+8)
			a.selectPR(ws, v, lc.items[v.prListIdx].Number)
		}
	case "pageup", "ctrl+u":
		if v.prShowDiff {
			v.prDiffScroll = max(0, v.prDiffScroll-12)
		} else if !v.prFocusList {
			v.prScroll = max(0, v.prScroll-12)
		} else if len(lc.items) > 0 {
			v.prListIdx = max(0, v.prListIdx-8)
			a.selectPR(ws, v, lc.items[v.prListIdx].Number)
		}
	case "c":
		if v.prNumber != 0 {
			a.selectPR(ws, v, 0)
		}
	case "m":
		if !lc.loading && len(lc.items) >= lc.limit {
			a.fetchPRListState(ws.Root, curState, lc.limit+prPageSize, v.prSearchQuery)
		}
	case "w":
		number := v.prNumber
		if _, d := a.prSelection(ws, v); d != nil && d.pr != nil {
			number = d.pr.Number
		} else if number == 0 {
			a.Toast("No pull request loaded for this branch")
			return
		}
		root := ws.Root
		backend := a.mgr.Backend()
		a.spawnBG(func(bgCtx context.Context) {
			ctx, cancel := context.WithTimeout(bgCtx, ghTimeout)
			defer cancel()
			err := backend.GitOpenPullRequest(ctx, root, number)
			if bgCtx.Err() != nil {
				return
			}
			a.Post(func() {
				if err != nil {
					a.Toast("Open PR failed: " + err.Error())
				}
			})
		})
	case "n", "shift+n":
		step := 1
		if name == "shift+n" || e.Str() == "N" {
			step = -1
		}
		if v.prShowDiff {
			if _, d := a.prSelection(ws, v); d != nil && d.pr != nil {
				if df := st.diffs[d.pr.Number]; df != nil && len(df.files) > 0 {
					v.prDiffFileIdx = (v.prDiffFileIdx + step + len(df.files)) % len(df.files)
					v.prDiffScroll = 0
					return
				}
			}
		}
		if len(lc.items) == 0 {
			return
		}
		idx := -1
		if _, d := a.prSelection(ws, v); d != nil && d.pr != nil {
			for i, s := range lc.items {
				if s.Number == d.pr.Number {
					idx = i
				}
			}
		}
		next := (idx + step + len(lc.items)) % len(lc.items)
		if idx < 0 && step < 0 {
			next = len(lc.items) - 1
		}
		v.prListIdx = next
		a.selectPR(ws, v, lc.items[next].Number)
	}
}

// drawReviewIssues lists changed files left out of the review (their baseline
// could not be read safely) above the diff and returns the remaining area.
func (a *App) drawReviewIssues(r core.Rect, issues []core.ReviewIssue) core.Rect {
	rows := min(len(issues), 3) + 1
	if r.H-rows < 3 {
		rows = 1
	}
	st := a.styles.Surface.Foreground(a.palette.Warning)
	a.fill(core.Rect{X: r.X, Y: r.Y, W: r.W, H: rows}, a.styles.Surface)
	head := fmt.Sprintf("%s %d changed file(s) not reviewable%sg retries", a.warnGlyph(), len(issues), a.dotSep())
	a.put(r.X+1, r.Y, max(0, r.W-2), a.fit(head, max(0, r.W-2)), st.Bold(true))
	for i := 1; i < rows; i++ {
		is := issues[i-1]
		line := "  " + fallback(is.Path, "(repository)") + ": " + is.Reason
		if i == rows-1 && len(issues) > rows-1 {
			line = fmt.Sprintf("  %s and %d more", a.ellipsis(), len(issues)-(rows-2))
		}
		a.put(r.X+1, r.Y+i, max(0, r.W-2), a.fit(line, max(0, r.W-2)), st)
	}
	return core.Rect{X: r.X, Y: r.Y + rows, W: r.W, H: r.H - rows}
}
