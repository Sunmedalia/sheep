package tui

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"dodo/internal/core"
	gitservice "dodo/internal/git"
	"github.com/gdamore/tcell/v3"
)

const issuePageSize = 30

type issueDetail struct {
	seq     uint64
	loading bool
	issue   *gitservice.Issue
	err     error
}

type issueListCache struct {
	seq     uint64
	loading bool
	fetched bool
	limit   int
	search  string
	items   []gitservice.IssueSummary
	err     error
}

type issueRowsCacheKey struct {
	number    int
	detailSeq uint64
	width     int
	focused   bool
	palette   Palette
	ascii     bool
}

type issueState struct {
	details map[int]*issueDetail
	lists   map[gitservice.IssueState]*issueListCache
}

var issueStateTabs = []struct {
	state gitservice.IssueState
	label string
}{
	{gitservice.IssueStateOpen, "Open"},
	{gitservice.IssueStateClosed, "Closed"},
	{gitservice.IssueStateAll, "All"},
}

func (a *App) issueStateFor(root string) *issueState {
	if a.issueStates == nil {
		a.issueStates = map[string]*issueState{}
	}
	st := a.issueStates[root]
	if st == nil {
		st = &issueState{
			details: map[int]*issueDetail{},
			lists:   map[gitservice.IssueState]*issueListCache{},
		}
		a.issueStates[root] = st
	}
	return st
}

func (st *issueState) listFor(state gitservice.IssueState) *issueListCache {
	state = gitservice.NormalizeIssueState(state)
	if st.lists == nil {
		st.lists = map[gitservice.IssueState]*issueListCache{}
	}
	lc := st.lists[state]
	if lc == nil {
		lc = &issueListCache{limit: issuePageSize}
		st.lists[state] = lc
	}
	return lc
}

func (a *App) invalidateIssueDetails(root string) {
	if st := a.issueStates[root]; st != nil {
		st.details = map[int]*issueDetail{}
	}
}

func (a *App) invalidateAllIssueState(root string) {
	if st := a.issueStates[root]; st != nil {
		st.details = map[int]*issueDetail{}
		st.lists = map[gitservice.IssueState]*issueListCache{}
	}
}

func (a *App) hasLoadingIssues() bool {
	for _, st := range a.issueStates {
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
	}
	return false
}

// openIssuesView focuses the Git workbench pane and switches it to the Issues tab.
func (a *App) openIssuesView() {
	p := a.focusKind(core.PaneDiff)
	ws := a.currentWorkspace()
	if p == nil || ws == nil {
		return
	}
	a.SyncFocusWithActivePane()
	v := a.diffView(p.ID)
	a.setWorkbenchTab(ws, v, gitTabIssues)
}

func (a *App) ensureIssues(ws *core.Workspace, v *diffPaneView) {
	if ws == nil || v == nil {
		return
	}
	st := a.issueStateFor(ws.Root)
	curState := gitservice.NormalizeIssueState(v.issueState)
	v.issueState = curState
	lc := st.listFor(curState)
	if (!lc.fetched && !lc.loading) || (lc.search != v.issueSearchQuery && !lc.loading) {
		a.fetchIssueList(ws.Root, curState, lc.limit, v.issueSearchQuery)
	}
	if v.issueNumber == 0 && lc.fetched && len(lc.items) > 0 {
		v.issueNumber = lc.items[0].Number
	}
	if v.issueNumber > 0 {
		if d := st.details[v.issueNumber]; d == nil {
			a.fetchIssueDetail(ws.Root, v.issueNumber)
		}
	}
}

func (a *App) fetchIssueList(root string, state gitservice.IssueState, limit int, search string) {
	state = gitservice.NormalizeIssueState(state)
	st := a.issueStateFor(root)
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
		items, err := backend.GitListIssues(ctx, root, gitservice.IssueListOptions{
			State:  state,
			Limit:  limit,
			Search: search,
		})
		if bgCtx.Err() != nil {
			return
		}
		a.Post(func() {
			cur := a.issueStateFor(root).listFor(state)
			if cur.seq != seq {
				return
			}
			cur.loading, cur.fetched = false, true
			cur.items, cur.err = items, err
		})
	})
}

func (a *App) fetchIssueDetail(root string, number int) {
	if number <= 0 {
		return
	}
	st := a.issueStateFor(root)
	d := &issueDetail{seq: a.nextPRSeq(), loading: true}
	st.details[number] = d
	seq := d.seq
	backend := a.mgr.Backend()
	a.spawnBG(func(bgCtx context.Context) {
		ctx, cancel := context.WithTimeout(bgCtx, ghTimeout)
		defer cancel()
		iss, err := backend.GitViewIssue(ctx, root, number)
		if bgCtx.Err() != nil {
			return
		}
		a.Post(func() {
			cur := a.issueStateFor(root).details[number]
			if cur == nil || cur.seq != seq {
				return
			}
			cur.loading, cur.issue, cur.err = false, iss, err
		})
	})
}

func (a *App) selectIssue(ws *core.Workspace, v *diffPaneView, number int) {
	v.issueNumber = number
	v.issueScroll = 0
	v.issueRowsCacheValid = false
	a.ensureIssues(ws, v)
}

func (a *App) switchIssueStateFilter(ws *core.Workspace, v *diffPaneView, state gitservice.IssueState) {
	state = gitservice.NormalizeIssueState(state)
	if v.issueState == state {
		return
	}
	v.issueState = state
	v.issueListIdx = 0
	v.issueListScroll = 0
	v.issueNumber = 0
	a.ensureIssues(ws, v)
}

func (a *App) drawIssuesView(ws *core.Workspace, r core.Rect, v *diffPaneView, focused bool) {
	a.fill(r, a.styles.Base)
	if r.W < 10 || r.H < 4 {
		return
	}
	a.ensureIssues(ws, v)
	st := a.issueStateFor(ws.Root)
	curState := gitservice.NormalizeIssueState(v.issueState)
	lc := st.listFor(curState)

	// Row 0: State filter pills [Open | Closed | All] + search + [+ New Issue]
	barR := core.Rect{X: r.X, Y: r.Y, W: r.W, H: 1}
	a.fill(barR, a.styles.Raised)
	x := r.X + 1
	for _, item := range issueStateTabs {
		stItem := item.state
		ps := a.styles.Raised.Foreground(a.palette.Muted)
		if stItem == curState {
			ps = a.styles.AccentPill
		}
		lbl := " " + item.label + " "
		if x+displayWidth(lbl) > r.X+r.W-14 {
			break
		}
		w := a.drawPill(x, r.Y, lbl, ps)
		a.registerClick(core.Rect{X: x, Y: r.Y, W: w, H: 1}, func() {
			a.switchIssueStateFilter(ws, v, stItem)
		})
		x += w + 1
	}

	rx := r.X + r.W - 1
	newLbl := " +New Issue "
	if nw := displayWidth(newLbl); rx-nw > x+4 {
		rx -= nw
		a.drawPill(rx, r.Y, newLbl, a.styles.Surface.Foreground(a.palette.Success))
		a.registerClick(core.Rect{X: rx, Y: r.Y, W: nw, H: 1}, func() {
			a.openCreateIssueModal(ws)
		})
		rx--
	}

	if v.issueSearchOn && rx-x > 6 {
		pw := a.put(x, r.Y, rx-x, "/ ", a.styles.Raised.Foreground(a.palette.Accent).Bold(true))
		cx := v.issueSearchInput.Render(a, x+pw, r.Y, max(1, rx-x-pw), a.styles.Raised, a.styles.Raised.Foreground(a.palette.Disabled), "search issues (Enter)…", false)
		if focused && a.screen != nil && a.modal == nil && a.formModal == nil {
			a.screen.ShowCursor(cx, r.Y)
		}
	} else if v.issueSearchQuery != "" && rx-x > 6 {
		a.put(x, r.Y, rx-x, a.fit("Query: "+v.issueSearchQuery+" [Esc]", rx-x), a.styles.Raised.Foreground(a.palette.Accent))
	}

	body := core.Rect{X: r.X, Y: r.Y + 1, W: r.W, H: max(0, r.H-2)}
	hintR := core.Rect{X: r.X, Y: r.Y + r.H - 1, W: r.W, H: 1}
	a.fill(hintR, a.styles.Raised)
	hint := "f state · Tab pane · C new · a comment · X close/reopen · A send to agent · w web · y copy url · # num · / search · g refresh"
	if v.issueSearchOn {
		hint = "Search issues: type query · Enter run gh search · Esc clear"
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
			a.drawIssueListPanel(ws, listR, lc, v, focused && v.issueFocusList)
			g := a.glyphs()
			a.put(body.X, body.Y+listH, body.W, strings.Repeat(g.h, body.W), a.styles.Border)
			detailR := core.Rect{X: body.X, Y: body.Y + listH + 1, W: body.W, H: max(0, body.H-listH-1)}
			a.drawIssueDetailPanel(ws, detailR, st, v, focused && !v.issueFocusList, false)
			return
		}
		if v.issueFocusList {
			a.drawIssueListPanel(ws, body, lc, v, focused)
			return
		}
		a.drawIssueDetailPanel(ws, body, st, v, focused, true)
		return
	}

	listW := min(46, max(28, body.W*38/100))
	listR := core.Rect{X: body.X, Y: body.Y, W: listW, H: body.H}
	a.drawIssueListPanel(ws, listR, lc, v, focused && v.issueFocusList)
	g := a.glyphs()
	for y := body.Y; y < body.Y+body.H; y++ {
		a.put(body.X+listW, y, 1, g.v, a.styles.Border)
	}
	detailR := core.Rect{X: body.X + listW + 1, Y: body.Y, W: body.W - listW - 1, H: body.H}
	a.drawIssueDetailPanel(ws, detailR, st, v, focused && !v.issueFocusList, false)
}

func (a *App) issueStateGlyph(state string) (string, tcell.Style) {
	if strings.EqualFold(state, "CLOSED") {
		if a.ascii {
			return "C", a.styles.Info
		}
		return "✓", a.styles.Info
	}
	if a.ascii {
		return "O", a.styles.Success
	}
	return "●", a.styles.Success
}

func (a *App) drawIssueListPanel(ws *core.Workspace, r core.Rect, lc *issueListCache, v *diffPaneView, focused bool) {
	v.issueListRect = r
	a.fill(r, a.styles.Surface)
	if r.W < 6 || r.H < 2 {
		return
	}
	curState := strings.ToUpper(string(gitservice.NormalizeIssueState(v.issueState)))
	hdrSt := a.styles.Surface.Foreground(a.palette.Muted).Bold(true)
	if focused {
		hdrSt = a.styles.Surface.Foreground(a.palette.Accent).Bold(true)
	}
	title := fmt.Sprintf("%s ISSUES (%d)", curState, len(lc.items))
	if lc.fetched && len(lc.items) >= lc.limit {
		title = fmt.Sprintf("%s ISSUES (newest %d)", curState, len(lc.items))
	}
	a.put(r.X+1, r.Y, max(0, r.W-2), a.fit(title, max(0, r.W-2)), hdrSt)

	muted := a.styles.Surface.Foreground(a.palette.Muted)
	if lc.err != nil && !lc.loading {
		a.put(r.X+1, r.Y+1, max(0, r.W-2), a.fit(a.warnGlyph()+" "+lc.err.Error(), max(0, r.W-2)), a.styles.Warning)
		return
	}
	if !lc.fetched {
		a.put(r.X+1, r.Y+1, max(0, r.W-2), spinnerGlyph(a.animFrame, a.ascii)+" Loading issues"+a.ellipsis(), muted)
		return
	}
	if len(lc.items) == 0 {
		a.put(r.X+1, r.Y+1, max(0, r.W-2), fmt.Sprintf("No %s issues.", strings.ToLower(curState)), muted)
		return
	}

	listH := max(1, r.H-1)
	perItem := 2
	if listH <= 8 {
		perItem = 1
	}
	visibleItems := max(1, listH/perItem)
	if v.issueListIdx >= len(lc.items) {
		v.issueListIdx = len(lc.items) - 1
	}
	if v.issueListIdx < 0 {
		v.issueListIdx = 0
	}
	if !v.issueListManualScroll {
		if v.issueListIdx < v.issueListScroll {
			v.issueListScroll = v.issueListIdx
		}
		if v.issueListIdx >= v.issueListScroll+visibleItems {
			v.issueListScroll = v.issueListIdx - visibleItems + 1
		}
	}
	maxScr := max(0, len(lc.items)-visibleItems)
	if v.issueListScroll > maxScr {
		v.issueListScroll = maxScr
	}

	contentW := max(1, r.W-1)
	y := r.Y + 1
	for i := v.issueListScroll; i < len(lc.items) && y < r.Y+r.H; i++ {
		s := lc.items[i]
		selected := (i == v.issueListIdx && focused) || s.Number == v.issueNumber
		rowSt := a.styles.Surface
		metaSt := muted
		if selected {
			rowSt = a.styles.Selection.Bold(true)
			metaSt = a.styles.Selection.Foreground(a.palette.Muted)
			h := min(perItem, r.Y+r.H-y)
			a.fill(core.Rect{X: r.X, Y: y, W: contentW, H: h}, rowSt)
		}
		glyph, gSt := a.issueStateGlyph(s.State)
		if selected {
			gSt = rowSt.Foreground(gSt.GetForeground()).Bold(true)
		}
		px := r.X + 1
		px += a.put(px, y, 2, glyph+" ", gSt)
		a.put(px, y, max(0, r.X+contentW-px), a.fit(fmt.Sprintf("#%d %s", s.Number, s.Title), max(0, r.X+contentW-px)), rowSt)

		if perItem > 1 && y+1 < r.Y+r.H {
			var parts []string
			parts = append(parts, "@"+fallback(s.Author, "user"))
			if len(s.Labels) > 0 {
				var lnames []string
				for _, l := range s.Labels {
					lnames = append(lnames, "["+l.Name+"]")
					if len(lnames) >= 2 {
						break
					}
				}
				parts = append(parts, strings.Join(lnames, " "))
			}
			if s.Comments > 0 {
				parts = append(parts, fmt.Sprintf("%d cmt", s.Comments))
			}
			meta := "  " + strings.Join(parts, a.dotSep())
			a.put(r.X+1, y+1, max(0, contentW-1), a.fit(meta, max(0, contentW-1)), metaSt)
		}

		capturedIdx := i
		capturedNum := s.Number
		a.registerClick(core.Rect{X: r.X, Y: y, W: contentW, H: min(perItem, r.Y+r.H-y)}, func() {
			v.issueListIdx = capturedIdx
			v.issueFocusList = false
			a.selectIssue(ws, v, capturedNum)
		})
		y += perItem
	}

	if y < r.Y+r.H {
		if lc.loading {
			a.put(r.X+1, y, contentW-1, spinnerGlyph(a.animFrame, a.ascii)+" loading"+a.ellipsis(), muted)
		} else if len(lc.items) >= lc.limit {
			moreLbl := fmt.Sprintf("  %s Load %d more (m)", a.ellipsis(), issuePageSize)
			a.put(r.X+1, y, contentW-1, a.fit(moreLbl, contentW-1), a.styles.Surface.Foreground(a.palette.Accent))
			a.registerClick(core.Rect{X: r.X, Y: y, W: contentW, H: 1}, func() {
				a.fetchIssueList(ws.Root, gitservice.NormalizeIssueState(v.issueState), lc.limit+issuePageSize, v.issueSearchQuery)
			})
		}
	}
	a.drawScrollbar(r.X+r.W-1, r.Y+1, listH, len(lc.items), v.issueListScroll, visibleItems)
}

func (a *App) drawIssueDetailPanel(ws *core.Workspace, r core.Rect, st *issueState, v *diffPaneView, focused bool, narrow bool) {
	v.issueDetailRect = r
	a.fill(r, a.styles.Base)
	if r.W < 8 || r.H < 3 {
		return
	}
	var d *issueDetail
	if v.issueNumber > 0 {
		d = st.details[v.issueNumber]
	}

	hdrR := core.Rect{X: r.X, Y: r.Y, W: r.W, H: 1}
	a.fill(hdrR, a.styles.Raised)
	x := r.X + 1
	if narrow {
		back := " " + a.arrowLeft() + " Issues "
		bw := a.drawPill(x, r.Y, back, a.styles.Surface.Foreground(a.palette.Accent).Bold(true))
		a.registerClick(core.Rect{X: x, Y: r.Y, W: bw, H: 1}, func() { v.issueFocusList = true })
		x += bw + 1
	}

	if d != nil && d.issue != nil {
		iss := d.issue
		pill := func(lbl string, pst tcell.Style, click func()) {
			pw := displayWidth(lbl)
			if x+pw > r.X+r.W-1 {
				return
			}
			a.drawPill(x, r.Y, lbl, pst)
			a.registerClick(core.Rect{X: x, Y: r.Y, W: pw, H: 1}, click)
			x += pw + 1
		}
		pill(" Comment ", a.styles.Surface.Foreground(a.palette.Accent), func() {
			a.openCommentIssueModal(ws, iss)
		})
		toggleLbl := " Close "
		toggleSt := a.styles.Surface.Foreground(a.palette.Danger)
		if strings.EqualFold(iss.State, "CLOSED") {
			toggleLbl = " Reopen "
			toggleSt = a.styles.Surface.Foreground(a.palette.Success)
		}
		pill(toggleLbl, toggleSt, func() {
			a.confirmToggleIssueState(ws, iss)
		})
		pill(" Web ", a.styles.Surface.Foreground(a.palette.Muted), func() {
			a.openIssueInBrowserAsync(ws.Root, iss.Number)
		})
		pill(" "+a.arrowRight()+"Agent ", a.styles.Surface.Foreground(a.palette.Info).Bold(true), func() {
			a.sendIssueToAgent(iss)
		})
	} else {
		a.put(x, r.Y, max(0, r.X+r.W-x-1), a.fit("Issue Detail", max(0, r.X+r.W-x-1)), a.styles.Raised.Foreground(a.palette.Muted))
	}

	bodyR := core.Rect{X: r.X, Y: r.Y + 1, W: r.W, H: max(0, r.H-1)}
	if bodyR.H <= 0 {
		return
	}
	w := max(4, bodyR.W-3)
	loading := d != nil && d.loading
	cacheKey := issueRowsCacheKey{
		number:  v.issueNumber,
		width:   w,
		focused: focused,
		palette: a.palette,
		ascii:   a.ascii,
	}
	if d != nil {
		cacheKey.detailSeq = d.seq
	}

	var rows []richDetailRow
	if !loading && v.issueRowsCacheValid && v.issueRowsCacheKey == cacheKey {
		rows = v.issueCachedRows
	} else {
		rows = a.buildIssueDetailRows(v.issueNumber, d, w, focused)
		if !loading {
			v.issueRowsCacheKey = cacheKey
			v.issueCachedRows = rows
			v.issueRowsCacheValid = true
		} else {
			v.issueRowsCacheValid = false
		}
	}

	total := len(rows)
	if v.issueScroll > max(0, total-bodyR.H) {
		v.issueScroll = max(0, total-bodyR.H)
	}
	if v.issueScroll < 0 {
		v.issueScroll = 0
	}
	for i := 0; i < min(bodyR.H, total-v.issueScroll); i++ {
		row := rows[v.issueScroll+i]
		y := bodyR.Y + i
		a.drawRenderedLine(bodyR.X+1, y, w, row.line)
	}
	a.drawScrollbar(bodyR.X+bodyR.W-1, bodyR.Y, bodyR.H, total, v.issueScroll, bodyR.H)
}

func (a *App) buildIssueDetailRows(number int, d *issueDetail, w int, focused bool) []richDetailRow {
	var rows []richDetailRow
	addText := func(text string, style tcell.Style) {
		rows = append(rows, richDetailRow{line: renderedLine{text: text, style: style}})
	}
	addWrapped := func(text string, style tcell.Style) {
		for _, ln := range wrapText(text, w) {
			addText(ln, style)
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

	switch {
	case number <= 0:
		addText("Select an issue from the list, or press C to create a new issue.", muted)
		return rows
	case d == nil || d.loading:
		addText(spinnerGlyph(a.animFrame, a.ascii)+fmt.Sprintf(" Loading issue #%d via gh", number)+a.ellipsis(), muted)
		return rows
	case d.err != nil:
		addWrapped(a.warnGlyph()+" "+d.err.Error(), a.styles.Warning)
		addText("Requires the GitHub CLI: install gh and run `gh auth login`.", muted)
		return rows
	case d.issue == nil:
		addText(fmt.Sprintf("Issue #%d not found.", number), muted)
		return rows
	}

	iss := d.issue
	addWrapped(fmt.Sprintf("#%d  %s", iss.Number, iss.Title), base.Foreground(a.palette.Accent).Bold(true))

	state := strings.ToUpper(iss.State)
	stateSt := a.styles.Success
	if state == "CLOSED" {
		stateSt = base.Foreground(a.palette.Info)
		if iss.StateReason != "" {
			state += " (" + humanEnum(iss.StateReason, "") + ")"
		}
	}
	meta := state + "  @" + fallback(iss.Author, "user")
	if t, err := time.Parse(time.RFC3339, iss.UpdatedAt); err == nil {
		meta += a.dotSep() + "updated " + t.Local().Format("2006-01-02 15:04")
	}
	addText(meta, stateSt.Bold(true))

	if len(iss.Labels) > 0 {
		var names []string
		for _, l := range iss.Labels {
			names = append(names, "["+l.Name+"]")
		}
		addWrapped("Labels: "+strings.Join(names, " "), base.Foreground(a.palette.Info))
	}
	if len(iss.Assignees) > 0 {
		addWrapped("Assignees: @"+strings.Join(iss.Assignees, ", @"), muted)
	}
	if iss.Milestone != "" {
		addText("Milestone: "+iss.Milestone, muted)
	}

	addText("", base)
	addText("DESCRIPTION", header)
	if strings.TrimSpace(iss.Body) == "" {
		addText("  (no description)", muted)
	} else {
		addMarkdown(strings.TrimSpace(iss.Body))
	}

	if len(iss.Comments) > 0 {
		addText("", base)
		addText(fmt.Sprintf("COMMENTS (%d)", len(iss.Comments)), header)
		for _, cm := range iss.Comments {
			ts := ""
			if t, err := time.Parse(time.RFC3339, cm.CreatedAt); err == nil {
				ts = a.dotSep() + t.Local().Format("2006-01-02 15:04")
			}
			addText("@"+fallback(cm.Author, "user")+ts, base.Foreground(a.palette.Info).Bold(true))
			if strings.TrimSpace(cm.Body) != "" {
				addMarkdown(strings.TrimSpace(cm.Body))
			}
			addText("", base)
		}
	}

	if iss.URL != "" {
		addText("", base)
		addText(iss.URL, base.Foreground(a.palette.Info).Underline(true))
	}
	return rows
}

func (a *App) confirmToggleIssueState(ws *core.Workspace, iss *gitservice.Issue) {
	if ws == nil || iss == nil {
		return
	}
	closing := strings.EqualFold(iss.State, "OPEN")
	title := fmt.Sprintf("Reopen Issue #%d?", iss.Number)
	btn := fmt.Sprintf("Reopen #%d", iss.Number)
	if closing {
		title = fmt.Sprintf("Close Issue #%d?", iss.Number)
		btn = fmt.Sprintf("Close #%d", iss.Number)
	}
	root := ws.Root
	num := iss.Number
	backend := a.mgr.Backend()
	a.openConfirmModal(title, iss.Title, btn, func() {
		a.spawnBG(func(bgCtx context.Context) {
			ctx, cancel := context.WithTimeout(bgCtx, ghTimeout)
			defer cancel()
			var err error
			if closing {
				err = backend.GitCloseIssue(ctx, root, num)
			} else {
				err = backend.GitReopenIssue(ctx, root, num)
			}
			if bgCtx.Err() != nil {
				return
			}
			a.Post(func() {
				if err != nil {
					a.ToastError("Issue update failed: " + err.Error())
					return
				}
				a.invalidateAllIssueState(root)
				if closing {
					a.ToastSuccess(fmt.Sprintf("Closed issue #%d", num))
				} else {
					a.ToastSuccess(fmt.Sprintf("Reopened issue #%d", num))
				}
			})
		})
	})
}

func (a *App) openIssueInBrowserAsync(root string, number int) {
	if number <= 0 {
		a.Toast("No issue selected")
		return
	}
	backend := a.mgr.Backend()
	a.spawnBG(func(bgCtx context.Context) {
		ctx, cancel := context.WithTimeout(bgCtx, ghTimeout)
		defer cancel()
		err := backend.GitOpenIssue(ctx, root, number)
		if bgCtx.Err() != nil {
			return
		}
		a.Post(func() {
			if err != nil {
				a.ToastError("Open issue failed: " + err.Error())
			}
		})
	})
}

func (a *App) sendIssueToAgent(iss *gitservice.Issue) {
	if iss == nil {
		return
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "Please investigate and resolve GitHub Issue #%d: %s\n", iss.Number, iss.Title)
	if len(iss.Labels) > 0 {
		var names []string
		for _, l := range iss.Labels {
			names = append(names, l.Name)
		}
		fmt.Fprintf(&sb, "Labels: %s\n", strings.Join(names, ", "))
	}
	if iss.URL != "" {
		fmt.Fprintf(&sb, "URL: %s\n", iss.URL)
	}
	if body := strings.TrimSpace(iss.Body); body != "" {
		body = truncateRunes(body, 2500, "\n...(truncated)")
		fmt.Fprintf(&sb, "\nIssue Description:\n%s\n", body)
	}
	if n := len(iss.Comments); n > 0 {
		start := max(0, n-3)
		sb.WriteString("\nRecent Comments:\n")
		for _, cm := range iss.Comments[start:] {
			txt := truncateRunes(strings.TrimSpace(cm.Body), 500, "...")
			fmt.Fprintf(&sb, "- @%s: %s\n", fallback(cm.Author, "user"), txt)
		}
	}
	a.prefillAgentComposer(sb.String(), fmt.Sprintf("Loaded Issue #%d into Agent composer", iss.Number))
}

func (a *App) openIssueByNumberModal(ws *core.Workspace, v *diffPaneView) {
	a.openModal(&Modal{
		Title:       "Open Issue",
		Placeholder: "Issue number (e.g. 42)…",
		Hint:        "Enter shows the issue in the Git Workbench · Esc cancels",
		OnSubmit: func(input string) {
			n, err := strconv.Atoi(strings.TrimPrefix(strings.TrimSpace(input), "#"))
			if err != nil || n <= 0 {
				a.Toast("Enter an issue number")
				return
			}
			v.issueFocusList = false
			a.selectIssue(ws, v, n)
		},
	})
}

func (a *App) handleIssuesKey(ws *core.Workspace, v *diffPaneView, e *tcell.EventKey, name string) {
	st := a.issueStateFor(ws.Root)
	curState := gitservice.NormalizeIssueState(v.issueState)
	lc := st.listFor(curState)

	if v.issueSearchOn {
		switch name {
		case "escape":
			v.issueSearchOn = false
			v.issueSearchQuery = ""
			v.issueSearchInput.Clear()
			a.fetchIssueList(ws.Root, curState, lc.limit, "")
		case "enter":
			v.issueSearchOn = false
			v.issueSearchQuery = strings.TrimSpace(v.issueSearchInput.Value())
			v.issueListIdx = 0
			v.issueListScroll = 0
			a.fetchIssueList(ws.Root, curState, lc.limit, v.issueSearchQuery)
		default:
			_, _ = v.issueSearchInput.HandleKey(e, name)
		}
		return
	}

	var activeIssue *gitservice.Issue
	if v.issueNumber > 0 {
		if d := st.details[v.issueNumber]; d != nil {
			activeIssue = d.issue
		}
	}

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
		case "4":
			return
		case "[":
			a.setWorkbenchTab(ws, v, gitTabPRs)
			return
		case "]":
			a.setWorkbenchTab(ws, v, gitTabChanges)
			return
		case "#":
			a.openIssueByNumberModal(ws, v)
			return
		case "/":
			v.issueSearchOn = true
			v.issueSearchInput.SetValue(v.issueSearchQuery)
			return
		case "f":
			nextIdx := 0
			for i, item := range issueStateTabs {
				if item.state == curState {
					nextIdx = (i + 1) % len(issueStateTabs)
					break
				}
			}
			a.switchIssueStateFilter(ws, v, issueStateTabs[nextIdx].state)
			return
		case "C":
			a.openCreateIssueModal(ws)
			return
		case "a":
			if activeIssue != nil {
				a.openCommentIssueModal(ws, activeIssue)
			}
			return
		case "X":
			if activeIssue != nil {
				a.confirmToggleIssueState(ws, activeIssue)
			}
			return
		case "A":
			if activeIssue != nil {
				a.sendIssueToAgent(activeIssue)
			}
			return
		case "y":
			if activeIssue != nil && activeIssue.URL != "" {
				a.copyToClipboard(activeIssue.URL, "Issue URL")
			}
			return
		}
	}

	switch name {
	case "escape":
		if v.issueSearchQuery != "" {
			v.issueSearchQuery = ""
			v.issueSearchInput.Clear()
			a.fetchIssueList(ws.Root, curState, lc.limit, "")
			return
		}
		a.setWorkbenchTab(ws, v, gitTabChanges)
	case "i":
		a.setWorkbenchTab(ws, v, gitTabChanges)
	case "tab":
		v.issueFocusList = !v.issueFocusList
	case "h", "left":
		v.issueFocusList = true
	case "l", "right":
		v.issueFocusList = false
	case "enter":
		if v.issueFocusList && v.issueListIdx >= 0 && v.issueListIdx < len(lc.items) {
			a.selectIssue(ws, v, lc.items[v.issueListIdx].Number)
			v.issueFocusList = false
		}
	case "g":
		if e.Str() == "G" {
			v.issueScroll += 10000
		} else {
			a.fetchIssueList(ws.Root, curState, lc.limit, v.issueSearchQuery)
			if v.issueNumber > 0 {
				a.fetchIssueDetail(ws.Root, v.issueNumber)
			}
			a.Toast("Refreshing issues…")
		}
	case "shift+g", "end":
		v.issueScroll += 10000
	case "home":
		v.issueScroll = 0
	case "j", "down":
		if v.issueFocusList {
			v.issueListManualScroll = false
			if v.issueListIdx+1 < len(lc.items) {
				v.issueListIdx++
				a.selectIssue(ws, v, lc.items[v.issueListIdx].Number)
			}
		} else {
			v.issueScroll++
		}
	case "k", "up":
		if v.issueFocusList {
			v.issueListManualScroll = false
			if v.issueListIdx > 0 {
				v.issueListIdx--
				a.selectIssue(ws, v, lc.items[v.issueListIdx].Number)
			}
		} else {
			v.issueScroll = max(0, v.issueScroll-1)
		}
	case "pagedown", "ctrl+d":
		if !v.issueFocusList {
			v.issueScroll += 12
		} else if len(lc.items) > 0 {
			v.issueListManualScroll = false
			v.issueListIdx = min(len(lc.items)-1, v.issueListIdx+8)
			a.selectIssue(ws, v, lc.items[v.issueListIdx].Number)
		}
	case "pageup", "ctrl+u":
		if !v.issueFocusList {
			v.issueScroll = max(0, v.issueScroll-12)
		} else if len(lc.items) > 0 {
			v.issueListManualScroll = false
			v.issueListIdx = max(0, v.issueListIdx-8)
			a.selectIssue(ws, v, lc.items[v.issueListIdx].Number)
		}
	case "m":
		if !lc.loading && len(lc.items) >= lc.limit {
			a.fetchIssueList(ws.Root, curState, lc.limit+issuePageSize, v.issueSearchQuery)
		}
	case "w":
		a.openIssueInBrowserAsync(ws.Root, v.issueNumber)
	case "n", "shift+n":
		if len(lc.items) == 0 {
			return
		}
		step := 1
		if name == "shift+n" || e.Str() == "N" {
			step = -1
		}
		idx := -1
		for i, s := range lc.items {
			if s.Number == v.issueNumber {
				idx = i
			}
		}
		next := (idx + step + len(lc.items)) % len(lc.items)
		if idx < 0 && step < 0 {
			next = len(lc.items) - 1
		}
		v.issueListIdx = next
		a.selectIssue(ws, v, lc.items[next].Number)
	}
}
