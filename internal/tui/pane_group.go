package tui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"dodo/internal/core"
	"dodo/internal/group"
	"github.com/gdamore/tcell/v3"
)

var groupSlashCmds = []slashCmd{
	{"/round", "Focus a discussion (/round [seq|code], /round all to return)"},
	{"/search", "Search messages in this group (/search [query])"},
	{"/retry", "Retry only a failed member after confirmation (/retry @alias [seq|code])"},
	{"/critique", "Blind peer cross-critique (/critique [@a @b] [round])"},
	{"/discuss", "Start a discussion in mention order (/discuss @a @b question)"},
	{"/council", "3-stage council review (/council @a @b --chair @c <prompt>)"},
	{"/summarize", "Ask one agent to summarize (/summarize @alias [seq|code])"},
	{"/decision", "Record a decision without waking members"},
	{"/decisions", "View pinned decisions and focus their round"},
	{"/task", "Start a new worktree task after confirmation (/task @alias instructions)"},
	{"/tasks", "Review worker progress, results and decisions"},
	{"/add", "Add a recognized agent or running pane to this group"},
	{"/remove", "Remove a member (/remove @alias)"},
	{"/members", "List group members and live status"},
	{"/new", "Create a new group (/new <name> [--preset <id>] [topic])"},
	{"/presets", "List group presets and create a group from one"},
	{"/archive", "Archive or unarchive this group (/archive [unarchive])"},
	{"/switch", "Switch to another group"},
	{"/topic", "Set group topic (/topic <text>)"},
	{"/continue", "Resume Loop Guard pause (/continue [hops])"},
	{"/stop", "Cancel active dispatches (/stop [@alias])"},
	{"/compact", "Compact spawned member sessions (/compact [@alias])"},
	{"/policy", "Configure routing & Loop Guard policy"},
	{"/export", "Export group conversation to Markdown (/export [path])"},
	{"/clear", "Clear group history and reset Loop Guard"},
	{"/help", "Show group chat shortcuts & commands"},
}

type groupACItem struct {
	label   string
	detail  string
	insert  string
	matches []int
	isFile  bool
}

type groupRailTab uint8

const (
	groupRailTabMembers groupRailTab = iota
	groupRailTabManage
)

type groupPaneView struct {
	timelineDispatches []group.Dispatch

	paneID      int
	groupID     string
	returnTabID int

	drafts map[string]groupDraft
	groupDraft
	inputRect           core.Rect
	logRect             core.Rect
	acMode              string
	acStart             int
	acItems             []groupACItem
	acIdx               int
	acRect              core.Rect
	lastTotal           int
	lastViewH           int
	railOpen            bool
	railManual          bool
	railWidth           int
	railTab             groupRailTab
	railFilter          []rune
	railFilterFocus     bool
	railSelected        int
	railReveal          bool
	railRows            []groupMemberRow
	railScroll          int
	railRect            core.Rect
	railDivider         core.Rect
	innerRect           core.Rect
	railTotalH          int
	railViewH           int
	round               *group.Round
	decisionCount       int
	renderW             int
	renderASCII         bool
	anchorCode          string
	anchorOffset        int
	anchorScroll        int
	forceAnchor         bool
	hasMoreHistory      bool
	lastEarliestSeq     int64
	lastFirstCode       string
	renderPalette       Palette
	rendered            map[string][]renderedLine
	cacheValid          bool
	cacheVersion        uint64
	cacheGroupID        string
	cacheRoundRef       string
	cacheFromSeq        int64
	cachedGroup         group.Group
	cachedMsgs          []group.Message
	cachedActive        []group.Dispatch
	cachedDispatches    []group.Dispatch
	cachedRound         *group.Round
	cachedDecisionCount int
	cachedHasMore       bool
}

type groupDraft struct {
	roundRef       string
	scrollLines    int
	historyFromSeq int64
	composerBuffer
}

func (v *groupPaneView) bind(id string) {
	if v.groupID == id {
		return
	}
	if v.drafts == nil {
		v.drafts = make(map[string]groupDraft)
	}
	if v.groupID != "" {
		v.clearTransientPopovers()
		v.drafts[v.groupID] = v.groupDraft
	}
	draft, ok := v.drafts[id]
	if !ok {
		draft.composerBuffer = newComposerBuffer()
	} else {
		draft.clearTransientPopovers()
	}
	*v = groupPaneView{
		paneID:      v.paneID,
		returnTabID: v.returnTabID,
		groupID:     id,
		railOpen:    v.railOpen,
		railManual:  v.railManual,
		railWidth:   v.railWidth,
		railTab:     v.railTab,
		groupDraft:  draft,
		drafts:      v.drafts,
	}
}

func newGroupPaneView() *groupPaneView {
	return &groupPaneView{railOpen: true, groupDraft: groupDraft{composerBuffer: newComposerBuffer()}}
}

func (a *App) groupView(paneID int) *groupPaneView {
	v, ok := a.groupViews[paneID]
	if !ok {
		v = newGroupPaneView()
		v.paneID = paneID
		a.groupViews[paneID] = v
	}
	return v
}

func (a *App) openGroupPane() {
	a.openGroupPaneWithID("")
}

func (a *App) openGroupPaneWithID(groupID string) {
	if a.mgr == nil {
		return
	}
	a.groupList = sidebarGroupList{}
	var g group.Group
	if strings.TrimSpace(groupID) != "" {
		if eng, err := a.mgr.GroupEngine(); err == nil {
			if found, gerr := eng.Store().GetGroup(groupID); gerr == nil {
				g = found
			}
		}
	}

	wsID, tabID := a.viewScope()
	p, targetTabID, prevTabID, _ := a.mgr.FocusOrOpenGroupIn(wsID, tabID, g.ID, !a.viewOverride)
	if a.viewOverride && targetTabID > 0 {
		a.viewTabID = targetTabID
	}
	if p != nil {
		v := a.groupView(p.ID)
		if prevTabID != 0 {
			v.returnTabID = prevTabID
		}
		if g.ID == "" {
			if id := a.mgr.GroupPaneID(p.ID); id != "" {
				if eng, err := a.mgr.GroupEngine(); err == nil {
					g, _ = eng.Store().GetGroup(id)
				}
			}
			if g.ID == "" {
				g, _ = a.mgr.EnsureDefaultGroup()
			}
		}
		if g.ID != "" {
			v.bind(g.ID)
			a.mgr.BindGroupPane(p.ID, g.ID, "#"+g.Name)
		}
	}
	a.SyncFocusWithActivePane()
}

func (a *App) resolvePaneGroup(p *core.Pane, v *groupPaneView) (group.Group, []group.Member, []group.Dispatch, []group.Message, error) {
	eng, err := a.mgr.GroupEngine()
	if err != nil {
		return group.Group{}, nil, nil, nil, err
	}
	gid := a.mgr.GroupPaneID(p.ID)
	if gid == "" {
		gid = strings.TrimSpace(v.groupID)
	}
	var g group.Group
	if gid != "" {
		g, err = eng.Store().GetGroup(gid)
	}
	if gid == "" || err != nil {
		g, err = a.mgr.EnsureDefaultGroup()
		if err != nil {
			return group.Group{}, nil, nil, nil, err
		}
	}
	v.bind(g.ID)
	if a.mgr.GroupPaneID(p.ID) != g.ID {
		a.mgr.BindGroupPane(p.ID, g.ID, "#"+g.Name)
	}
	members, err := a.mgr.GroupMembers(g.ID)
	if err != nil {
		return g, nil, nil, nil, err
	}
	ver := eng.Store().Version()
	if v.cacheValid && v.cacheVersion == ver && v.cacheGroupID == g.ID && v.cacheRoundRef == v.roundRef && v.cacheFromSeq == v.historyFromSeq {
		v.round = v.cachedRound
		v.timelineDispatches = v.cachedDispatches
		v.decisionCount = v.cachedDecisionCount
		v.hasMoreHistory = v.cachedHasMore
		if len(v.cachedMsgs) > 0 {
			v.lastEarliestSeq = v.cachedMsgs[0].GroupSeq
			v.lastFirstCode = v.cachedMsgs[0].Code
		} else {
			v.lastEarliestSeq = 0
			v.lastFirstCode = ""
		}
		return v.cachedGroup, members, v.cachedActive, v.cachedMsgs, nil
	}
	active, err := eng.Store().ActiveDispatches(g.ID)
	if err != nil {
		return g, nil, nil, nil, err
	}
	v.round = nil
	v.timelineDispatches = nil
	v.decisionCount, _ = eng.Store().CountDecisions(g.ID)
	storeCache := func(cg group.Group, cactive []group.Dispatch, cmsgs []group.Message, chasMore bool) {
		v.cacheValid = true
		v.cacheVersion = ver
		v.cacheGroupID = g.ID
		v.cacheRoundRef = v.roundRef
		v.cacheFromSeq = v.historyFromSeq
		v.cachedGroup = cg
		v.cachedMsgs = cmsgs
		v.cachedActive = cactive
		v.cachedDispatches = v.timelineDispatches
		v.cachedRound = v.round
		v.cachedDecisionCount = v.decisionCount
		v.cachedHasMore = chasMore
	}
	if r, rerr := eng.Store().Round(g.ID, v.roundRef); rerr == nil {
		v.round = &r
		if v.roundRef != "" {
			v.timelineDispatches = r.Dispatches
			g.LoopGuard = r.LoopGuard
			g.Policy.DispatchMode = r.Mode
			active = nil
			for _, d := range r.Dispatches {
				if !group.IsTerminalDispatchStatus(d.Status) {
					active = append(active, d)
				}
			}
			storeCache(g, active, r.Messages, false)
			return g, members, active, r.Messages, nil
		}
	} else if v.roundRef != "" {
		v.roundRef = ""
		a.Toast("Discussion unavailable; showing all messages")
	}
	msgs, hasMore, err := loadGroupHistoryWindow(eng.Store(), g.ID, v.historyFromSeq)
	if err != nil {
		return g, nil, nil, nil, err
	}
	if v.historyFromSeq > 0 && (len(msgs) == 0 || v.historyFromSeq > msgs[len(msgs)-1].GroupSeq) {
		v.historyFromSeq = 0
	}
	v.hasMoreHistory = hasMore
	if len(msgs) > 0 {
		v.lastEarliestSeq = msgs[0].GroupSeq
		v.lastFirstCode = msgs[0].Code
		v.timelineDispatches, err = eng.Store().DispatchesForMessages(g.ID, msgs[0].GroupSeq, msgs[len(msgs)-1].GroupSeq)
		if err != nil {
			return g, nil, nil, nil, err
		}
	} else {
		v.lastEarliestSeq = 0
		v.lastFirstCode = ""
	}
	storeCache(g, active, msgs, hasMore)
	return g, members, active, msgs, nil
}

func (a *App) groupAliasColor(alias string) tcell.Color {
	switch strings.ToLower(alias) {
	case "human":
		return a.palette.FG
	case "system":
		return a.palette.Muted
	case "dodo":
		return a.palette.Accent
	case "claude":
		return a.palette.Warning
	case "codex":
		return a.palette.Success
	case "gemini", "agy":
		return a.palette.Info
	}
	palette := []tcell.Color{a.palette.Accent, a.palette.Info, a.palette.Success, a.palette.Warning}
	sum := 0
	for i := 0; i < len(alias); i++ {
		sum += int(alias[i])
	}
	return palette[sum%len(palette)]
}

func (a *App) groupMemberGlyph(status string) (string, tcell.Color) {
	switch status {
	case "working", "delivering":
		if a.ascii {
			return "*", a.palette.Info
		}
		return "◐", a.palette.Info
	case "queued":
		if a.ascii {
			return "~", a.palette.Muted
		}
		return "◔", a.palette.Muted
	case "permission":
		if a.ascii {
			return "!", a.palette.Warning
		}
		return "⚠", a.palette.Warning
	case "error", "offline":
		if a.ascii {
			return "x", a.palette.Danger
		}
		return "✕", a.palette.Danger
	default:
		if a.ascii {
			return "o", a.palette.Success
		}
		return "●", a.palette.Success
	}
}

func (a *App) drawGroupPane(ws *core.Workspace, p *core.Pane, r core.Rect, focused bool) {
	if p == nil || a.mgr == nil {
		return
	}
	v := a.groupView(p.ID)
	g, members, active, msgs, err := a.resolvePaneGroup(p, v)
	roster := groupRoster(members, active)
	title := "◆ Group"
	if a.ascii {
		title = "* Group"
	}
	badge, badgeSt := "", a.styles.Muted
	if err == nil {
		title = fmt.Sprintf("%s #%s (%d)", "◆", g.Name, len(members))
		if a.ascii {
			title = fmt.Sprintf("* #%s (%d)", g.Name, len(members))
		}
		hasPerm := len(roster) > 0 && roster[0].Status == group.DispatchPermission
		hasWork := false
		for _, d := range active {
			if d.Status == group.DispatchPermission {
				hasPerm = true
			} else if d.Status == group.DispatchWorking || d.Status == group.DispatchDelivering || d.Status == group.DispatchQueued {
				hasWork = true
			}
		}
		switch {
		case hasPerm:
			badge, badgeSt = a.statusChip("permission", "perm")
		case hasWork:
			badge, badgeSt = a.statusChip("running", fmt.Sprintf("working(%d)", len(active)))
		case g.Archived:
			badge = "archived"
			badgeSt = a.styles.Muted
		case g.LoopGuard.Paused:
			badge = "paused"
			badgeSt = a.styles.WarningPill
		default:
			badge, badgeSt = a.statusChip("idle", "ready")
		}
	}

	inner := a.drawWorkbenchPaneFrameWithAttention(r, title, badge, badgeSt, focused, true, p.ID, a.paneAttentionFor(p.ID))
	v.logRect, v.inputRect, v.acRect = core.Rect{}, core.Rect{}, core.Rect{}
	v.railRect, v.railDivider, v.innerRect = core.Rect{}, core.Rect{}, inner
	v.railTotalH, v.railViewH = 0, 0
	v.railRows = nil
	if inner.W < 10 || inner.H < 5 {
		return
	}
	if err != nil {
		a.put(inner.X+1, inner.Y+1, inner.W-2, a.fit("Group error: "+err.Error(), inner.W-2), a.styles.Danger)
		return
	}

	layout := layoutGroup(inner, v, g, len(roster) > 0 && roster[0].needsAttention())
	v.logRect, v.inputRect = layout.log, layout.input
	if layout.members.H > 1 && layout.members.W > 0 {
		v.railRect = layout.members
		v.railDivider = core.Rect{X: layout.members.X, Y: layout.members.Y, W: 1, H: layout.members.H}
		if !a.inPopupRender {
			a.groupRailDividers = append(a.groupRailDividers, groupRailDividerHit{
				paneID: p.ID,
				rect:   v.railDivider,
				bounds: inner,
			})
		}
	} else {
		v.railFilterFocus = false
	}
	a.drawGroupMembers(layout, v, g, roster, focused)
	a.drawGroupScope(layout.scope, v, g, roster, layout.members, inner.W)
	if layout.topic.H > 0 {
		a.put(layout.topic.X+1, layout.topic.Y, layout.topic.W-2, a.fit(g.Topic, layout.topic.W-2), a.styles.Muted)
	}
	a.drawGroupTimeline(v, g, msgs, members)
	if layout.pause.H > 0 {
		a.drawGroupPause(layout.pause, g, v)
	}
	a.drawGroupComposer(layout, ws, p, v, g, members, focused && a.focus == FocusGroupInput && !v.railFilterFocus)
}

func (a *App) updateGroupAutocomplete(ws *core.Workspace, p *core.Pane, v *groupPaneView) {
	v.acMode = ""
	v.acItems = nil
	v.acIdx = 0
	v.acRect = core.Rect{}
	if v.cursor < 0 || v.cursor > len(v.input) {
		return
	}
	before := string(v.input[:v.cursor])
	if before == "" {
		return
	}
	// Slash command autocomplete at start of input (fuzzy scored with prefix bonus).
	if strings.HasPrefix(before, "/") && !strings.ContainsAny(before, " \t\n") {
		q := strings.ToLower(before)
		type scoredCmd struct {
			item  groupACItem
			score int
		}
		var scored []scoredCmd
		for _, c := range groupSlashCmds {
			lowName := strings.ToLower(c.name)
			res := fuzzyScore(q, c.name, false)
			if q != "/" && !res.matched {
				continue
			}
			sc := res.score
			if strings.HasPrefix(lowName, q) {
				sc += 40
			}
			scored = append(scored, scoredCmd{
				item: groupACItem{
					label:   fmt.Sprintf("%-11s", c.name),
					detail:  c.desc,
					insert:  c.name + " ",
					matches: res.indices,
				},
				score: sc,
			})
		}
		sort.SliceStable(scored, func(i, j int) bool {
			return scored[i].score > scored[j].score
		})
		for _, s := range scored {
			v.acItems = append(v.acItems, s.item)
		}
		if len(v.acItems) > 0 {
			v.acMode = "/"
			v.acStart = 0
		}
		return
	}
	// Dual @ autocomplete: group members first (@all + aliases), then workspace files.
	idx := strings.LastIndex(before, "@")
	if idx < 0 || (idx > 0 && !strings.ContainsAny(before[idx-1:idx], " \t\n")) {
		return
	}
	token := before[idx+1:]
	if strings.ContainsAny(token, " \t\n") {
		return
	}
	lowTok := strings.ToLower(token)
	fileOnly := strings.ContainsAny(token, `/\.`)
	shiftMatches := func(indices []int) []int {
		if len(indices) == 0 {
			return nil
		}
		out := make([]int, len(indices))
		for i, pos := range indices {
			out[i] = pos + 1
		}
		return out
	}

	if !fileOnly {
		if token == "" {
			v.acItems = append(v.acItems, groupACItem{
				label:  "@all",
				detail: "mention all group members",
				insert: "@all ",
			})
		} else if res := fuzzyScore(token, "all", false); res.matched {
			v.acItems = append(v.acItems, groupACItem{
				label:   "@all",
				detail:  "mention all group members",
				insert:  "@all ",
				matches: shiftMatches(res.indices),
			})
		}
		if eng, err := a.mgr.GroupEngine(); err == nil && v.groupID != "" {
			if members, merr := eng.Store().ListMembers(v.groupID); merr == nil {
				for _, m := range members {
					var matches []int
					if token != "" {
						if res := fuzzyScore(token, m.Alias, false); res.matched {
							matches = shiftMatches(res.indices)
						} else if !strings.Contains(strings.ToLower(m.AgentID), lowTok) {
							continue
						}
					}
					v.acItems = append(v.acItems, groupACItem{
						label:   "@" + m.Alias,
						detail:  m.AgentID + " (" + m.Source + ")",
						insert:  "@" + m.Alias + " ",
						matches: matches,
					})
				}
			}
		}
	}

	if ws != nil && ws.Files != nil {
		type scored struct {
			path    string
			score   int
			matches []int
		}
		var files []scored
		for _, f := range ws.Files.AllFiles() {
			if token == "" {
				files = append(files, scored{path: f, score: a.fileMRUBoost(ws.Root, f)})
				continue
			}
			if res := fuzzyScore(token, f, true); res.matched {
				files = append(files, scored{path: f, score: res.score + a.fileMRUBoost(ws.Root, f), matches: res.indices})
			}
		}
		sort.SliceStable(files, func(i, j int) bool { return files[i].score > files[j].score })
		limit := 12
		if len(files) < limit {
			limit = len(files)
		}
		for _, f := range files[:limit] {
			v.acItems = append(v.acItems, groupACItem{
				label:   "@" + f.path,
				detail:  "file",
				insert:  mentionPath(f.path) + " ",
				matches: shiftMatches(f.matches),
				isFile:  true,
			})
		}
	}

	if len(v.acItems) > 0 {
		v.acMode = "@"
		v.acStart = len([]rune(before[:idx]))
	}
}

func (a *App) acceptGroupAutocomplete(v *groupPaneView) {
	if v.acIdx < 0 || v.acIdx >= len(v.acItems) || v.acStart < 0 || v.acStart > v.cursor || v.cursor > len(v.input) {
		v.acMode = ""
		v.acItems = nil
		v.acRect = core.Rect{}
		return
	}
	chosen := v.acItems[v.acIdx]
	if chosen.isFile && a.mgr != nil {
		if ws := a.mgr.ActiveWorkspace(); ws != nil {
			a.recordMRUFile(ws.Root, strings.TrimPrefix(chosen.label, "@"))
		}
	}
	v.recordUndo(editKindOther)
	rep := []rune(chosen.insert)
	out := make([]rune, 0, len(v.input)+len(rep))
	out = append(out, v.input[:v.acStart]...)
	out = append(out, rep...)
	out = append(out, v.input[v.cursor:]...)
	v.input = out
	v.cursor = v.acStart + len(rep)
	v.histIdx = -1
	v.desiredCol = -1
	v.inputScrollManual = false
	v.acMode = ""
	v.acItems = nil
	v.acRect = core.Rect{}
}

func (a *App) handleGroupKey(e *tcell.EventKey, name string) {
	vs := a.currentView()
	if vs.WS == nil || vs.ActivePane == nil || vs.ActivePane.Kind != core.PaneGroup {
		return
	}
	p := vs.ActivePane
	v := a.groupView(p.ID)

	if a.focus == FocusGroupLog {
		maxScroll := max(0, v.lastTotal-v.lastViewH)
		switch name {
		case "tab", "i":
			a.focus = FocusGroupInput
		case "enter":
			if v.roundRef == "" && v.hasMoreHistory && v.scrollLines >= maxScroll && v.lastTotal > 0 {
				a.loadEarlierGroupMessages(v)
				return
			}
			a.focus = FocusGroupInput
		case "up", "k":
			if v.roundRef == "" && v.hasMoreHistory && v.scrollLines >= maxScroll && maxScroll > 0 {
				a.loadEarlierGroupMessages(v)
				return
			}
			v.scrollLines++
		case "down", "j":
			v.scrollLines = max(0, v.scrollLines-1)
		case "pageup":
			if v.roundRef == "" && v.hasMoreHistory && v.scrollLines >= maxScroll && maxScroll > 0 {
				a.loadEarlierGroupMessages(v)
				return
			}
			v.scrollLines += max(1, v.lastViewH-2)
		case "pagedown":
			v.scrollLines = max(0, v.scrollLines-max(1, v.lastViewH-2))
		case "g":
			v.scrollLines = maxScroll
		case "shift+g":
			v.scrollLines = 0
		case "/":
			a.openGroupSearchModal(v, "")
		case "m":
			a.openGroupManage(v)
		case "a":
			a.openGroupAddMemberModal(v.groupID)
		case "p":
			a.openGroupPolicyModal(v.groupID)
		case "s":
			a.openGroupSwitcherModal(p.ID)
		case "]":
			toggleGroupRail(v)
		case "escape":
			if v.returnTabID != 0 {
				a.switchWorkspaceTab(vs.WSID, v.returnTabID)
			}
		}
		return
	}

	// Inline Manage-tab search input takes precedence when focused.
	if v.railTab == groupRailTabManage && v.railFilterFocus && v.railRect.H > 1 {
		switch name {
		case "escape":
			if len(v.railFilter) > 0 {
				v.railFilter = nil
				v.railScroll = 0
				v.railSelected = 0
			} else {
				v.railFilterFocus = false
			}
			return
		case "tab":
			v.railFilterFocus = false
			return
		case "ctrl+n":
			a.openGroupAddMemberModal(v.groupID)
			return
		case "backspace":
			if len(v.railFilter) > 0 {
				v.railFilter = v.railFilter[:len(v.railFilter)-1]
				v.railScroll = 0
				v.railSelected = 0
			}
			return
		case "up":
			v.railReveal = true
			if v.railSelected > 0 {
				v.railSelected--
			}
			return
		case "down":
			v.railReveal = true
			v.railSelected++
			return
		case "enter":
			// Use the order displayed in the last frame, including focused-round
			// priorities. Live status updates can reorder the roster between frames.
			filtered := a.filterGroupMembers(v.railRows, string(v.railFilter))
			if len(filtered) == 0 {
				a.openGroupAddMemberModal(v.groupID)
				return
			}
			idx := max(0, min(len(filtered)-1, v.railSelected))
			a.openGroupMemberMenu(core.Rect{}, v.groupID, filtered[idx].Member)
			return
		}
		if e != nil && e.Key() == tcell.KeyRune && e.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) == 0 {
			rs := []rune(e.Str())
			if len(rs) > 0 {
				v.railFilter = append(v.railFilter, rs...)
				v.railScroll = 0
				v.railSelected = 0
			}
		}
		return
	}

	// Inline reverse history search mode (Ctrl+R)
	if v.histSearchActive {
		switch name {
		case "escape":
			a.cancelHistorySearchFor(&v.composerBuffer)
			return
		case "enter", "tab":
			a.acceptHistorySearchFor(&v.composerBuffer, func() {
				a.updateGroupAutocomplete(vs.WS, p, v)
			})
			return
		case "ctrl+r", "down", "ctrl+n":
			if v.histSearchIdx+1 < len(v.histSearchHits) {
				v.histSearchIdx++
			} else if name == "ctrl+r" && len(v.histSearchHits) > 0 {
				v.histSearchIdx = 0
			}
			return
		case "up", "ctrl+p":
			if v.histSearchIdx > 0 {
				v.histSearchIdx--
			}
			return
		default:
			if handled, changed := v.histSearchInput.HandleKey(e, name); handled && changed {
				v.histSearchIdx = 0
				a.refreshHistorySearchFor(vs.WS, &v.composerBuffer)
			}
			return
		}
	}

	// Autocomplete navigation takes precedence when open.
	if v.acMode != "" && len(v.acItems) > 0 {
		switch name {
		case "up":
			v.acIdx--
			if v.acIdx < 0 {
				v.acIdx = len(v.acItems) - 1
			}
			return
		case "down":
			v.acIdx = (v.acIdx + 1) % len(v.acItems)
			return
		case "tab", "enter":
			if name == "enter" && v.acMode == "/" && v.acIdx >= 0 && v.acIdx < len(v.acItems) && v.cursor == len(v.input) && strings.EqualFold(strings.TrimSpace(v.acItems[v.acIdx].insert), string(v.input)) {
				switch strings.ToLower(string(v.input)) {
				case "/add", "/members", "/switch", "/policy", "/new", "/decisions", "/presets", "/archive", "/search":
					a.submitGroupInput(vs.WS, p, v)
					return
				}
			}
			a.acceptGroupAutocomplete(v)
			return
		case "escape":
			v.acMode = ""
			v.acItems = nil
			v.acRect = core.Rect{}
			return
		}
	}

	// Dismiss collapsed paste preview popover on Escape without deleting the pasted content.
	if name == "escape" && ((v.pastePreviewID != 0 && v.pastedChunkByID(v.pastePreviewID) != nil) ||
		(v.pastePreviewHoverID != 0 && v.pastePreviewHoverID != v.pastePreviewDismissedID && v.pastedChunkByID(v.pastePreviewHoverID) != nil)) {
		v.dismissPastePreview()
		return
	}

	switch name {
	case "tab":
		a.focus = FocusGroupLog
		return
	case "escape":
		if len(v.input) > 0 {
			v.recordUndo(editKindOther)
			v.clearDraft()
			return
		}
		a.focus = FocusGroupLog
		return
	case "ctrl+r":
		v.inputScrollManual = false
		v.acMode = ""
		v.acItems = nil
		v.acRect = core.Rect{}
		a.startHistorySearchFor(vs.WS, &v.composerBuffer)
		return
	case "ctrl+z", "ctrl+_":
		v.inputScrollManual = false
		if v.undo() {
			a.updateGroupAutocomplete(vs.WS, p, v)
		}
		return
	case "ctrl+y", "ctrl+shift+z":
		v.inputScrollManual = false
		if v.redo() {
			a.updateGroupAutocomplete(vs.WS, p, v)
		}
		return
	case "ctrl+v":
		v.inputScrollManual = false
		a.pasteClipboardToGroupComposer(vs.WS, p, v)
		return
	case "alt+e":
		if ch := a.activePasteEditorChunk(&v.composerBuffer); ch != nil {
			a.openPasteChunkEditor(&v.composerBuffer, ch.ID, FocusGroupInput, -1, func() {
				a.updateGroupAutocomplete(vs.WS, p, v)
			})
		}
		return
	case "ctrl+c":
		if len(v.input) > 0 || len(v.pastedChunks) > 0 {
			v.recordUndo(editKindOther)
			v.clearDraft()
			v.acMode = ""
			v.acItems = nil
			v.acRect = core.Rect{}
			return
		}
		a.groupStop(v.groupID, v.roundRef, "")
		return
	case "shift+enter", "alt+enter", "ctrl+j":
		v.recordUndo(editKindOther)
		v.insertText("\n")
		v.histIdx = -1
		v.desiredCol = -1
		a.updateGroupAutocomplete(vs.WS, p, v)
		return
	case "enter":
		a.submitGroupInput(vs.WS, p, v)
		return
	case "left":
		v.inputScrollManual = false
		if v.cursor > 0 {
			v.cursor = prevGraphemeBoundary(v.input, v.cursor)
			v.desiredCol = -1
		}
		a.updateGroupAutocomplete(vs.WS, p, v)
		return
	case "right":
		v.inputScrollManual = false
		if v.cursor < len(v.input) {
			v.cursor = nextGraphemeBoundary(v.input, v.cursor)
			v.desiredCol = -1
		}
		a.updateGroupAutocomplete(vs.WS, p, v)
		return
	case "ctrl+left", "alt+b":
		if v.cursor > 0 {
			v.cursor = prevWordBoundary(v.input, v.cursor)
			v.desiredCol = -1
			a.updateGroupAutocomplete(vs.WS, p, v)
		}
		return
	case "ctrl+right", "alt+f":
		if v.cursor < len(v.input) {
			v.cursor = nextWordBoundary(v.input, v.cursor)
			v.desiredCol = -1
			a.updateGroupAutocomplete(vs.WS, p, v)
		}
		return
	case "home", "ctrl+a":
		v.inputScrollManual = false
		lineStart := composerLineStart(v.input, v.cursor)
		if v.cursor == lineStart {
			v.cursor = 0
		} else {
			v.cursor = lineStart
		}
		v.desiredCol = -1
		a.updateGroupAutocomplete(vs.WS, p, v)
		return
	case "end", "ctrl+e":
		v.inputScrollManual = false
		lineEnd := composerLineEnd(v.input, v.cursor)
		if v.cursor == lineEnd {
			v.cursor = len(v.input)
		} else {
			v.cursor = lineEnd
		}
		v.desiredCol = -1
		a.updateGroupAutocomplete(vs.WS, p, v)
		return
	case "ctrl+u":
		if v.cursor > 0 {
			v.recordUndo(editKindOther)
			lineStart := composerLineStart(v.input, v.cursor)
			if v.cursor == lineStart {
				v.input = append([]rune(nil), v.input[v.cursor:]...)
				v.cursor = 0
			} else {
				v.input = append(v.input[:lineStart], v.input[v.cursor:]...)
				v.cursor = lineStart
			}
			v.pruneOrphanedPastedChunks()
			v.histIdx = -1
			v.desiredCol = -1
			a.updateGroupAutocomplete(vs.WS, p, v)
		}
		return
	case "ctrl+w", "alt+backspace":
		if v.cursor > 0 {
			target := prevWordBoundary(v.input, v.cursor)
			if target < v.cursor {
				v.recordUndo(editKindOther)
				v.input = append(v.input[:target], v.input[v.cursor:]...)
				v.cursor = target
				v.pruneOrphanedPastedChunks()
				v.histIdx = -1
				v.desiredCol = -1
				a.updateGroupAutocomplete(vs.WS, p, v)
			}
		}
		return
	case "backspace":
		v.inputScrollManual = false
		if v.deletePastedTokenBackward() {
			v.histIdx = -1
			v.desiredCol = -1
			a.updateGroupAutocomplete(vs.WS, p, v)
			return
		}
		if v.cursor > 0 {
			v.recordUndo(editKindDeleteChar)
			prev := prevGraphemeBoundary(v.input, v.cursor)
			v.input = append(v.input[:prev], v.input[v.cursor:]...)
			v.cursor = prev
			v.histIdx = -1
			v.desiredCol = -1
		}
		a.updateGroupAutocomplete(vs.WS, p, v)
		return
	case "delete", "ctrl+d":
		v.inputScrollManual = false
		if v.deletePastedTokenForward() {
			v.histIdx = -1
			v.desiredCol = -1
			a.updateGroupAutocomplete(vs.WS, p, v)
			return
		}
		if v.cursor < len(v.input) {
			v.recordUndo(editKindDeleteChar)
			next := nextGraphemeBoundary(v.input, v.cursor)
			v.input = append(v.input[:v.cursor], v.input[next:]...)
			v.histIdx = -1
			v.desiredCol = -1
		}
		a.updateGroupAutocomplete(vs.WS, p, v)
		return
	case "up":
		v.inputScrollManual = false
		if v.moveCursorLine(-1) {
			a.updateGroupAutocomplete(vs.WS, p, v)
			return
		}
		if len(v.history) > 0 {
			if v.histIdx < 0 {
				v.histDraft = string(v.input)
				v.histDraftPastedChunks = clonePastedChunks(v.pastedChunks)
				v.histDraftSaved = true
				v.histIdx = len(v.history) - 1
			} else if v.histIdx > 0 {
				v.histIdx--
			}
			v.input = []rune(v.history[v.histIdx])
			v.pastedChunks = nil
			v.pruneOrphanedPastedChunks()
			v.cursor = len(v.input)
			v.desiredCol = -1
			a.updateGroupAutocomplete(vs.WS, p, v)
		}
		return
	case "down":
		v.inputScrollManual = false
		if v.moveCursorLine(1) {
			a.updateGroupAutocomplete(vs.WS, p, v)
			return
		}
		if v.histIdx >= 0 {
			if v.histIdx+1 < len(v.history) {
				v.histIdx++
				v.input = []rune(v.history[v.histIdx])
				v.pastedChunks = nil
				v.pruneOrphanedPastedChunks()
			} else {
				v.histIdx = -1
				if v.histDraftSaved {
					v.input = []rune(v.histDraft)
					v.pastedChunks = clonePastedChunks(v.histDraftPastedChunks)
					v.histDraftPastedChunks = nil
					v.histDraftSaved = false
				} else {
					v.input = nil
					v.pastedChunks = nil
				}
				v.pruneOrphanedPastedChunks()
			}
			v.cursor = len(v.input)
			v.desiredCol = -1
			a.updateGroupAutocomplete(vs.WS, p, v)
		}
		return
	case "pageup":
		v.scrollLines += max(1, v.lastViewH-2)
		return
	case "pagedown":
		v.scrollLines = max(0, v.scrollLines-max(1, v.lastViewH-2))
		return
	}

	if e != nil && e.Key() == tcell.KeyRune && e.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) == 0 {
		if s := e.Str(); s != "" {
			kind := editKindInsertChar
			if s == " " {
				kind = editKindOther
			}
			v.recordUndo(kind)
			v.insertText(s)
			v.histIdx = -1
			v.desiredCol = -1
			a.updateGroupAutocomplete(vs.WS, p, v)
		}
	}
}

func (a *App) submitGroupInput(ws *core.Workspace, p *core.Pane, v *groupPaneView) {
	rawInput := string(v.input)
	savedChunks := clonePastedChunks(v.pastedChunks)
	savedUndo := v.undoStack
	savedRedo := v.redoStack
	savedNextPaste := v.nextPasteID
	raw := strings.TrimSpace(v.expandPastedTokens(rawInput))
	if raw == "" {
		return
	}
	recordHistory := func() {
		if len(v.history) == 0 || v.history[len(v.history)-1] != raw {
			v.history = append(v.history, raw)
		}
		if a.compHistory != nil {
			wsRoot := ""
			if ws != nil {
				wsRoot = ws.Root
			}
			a.compHistory.append(wsRoot, raw, a.loopRunning.Load())
		}
	}
	v.resetAfterSubmit()
	v.acMode = ""
	v.acItems = nil
	v.acRect = core.Rect{}
	v.scrollLines = 0

	body, replyTo := raw, v.roundRef
	discuss := false
	if strings.HasPrefix(raw, "/") {
		first := strings.Fields(raw)[0]
		cmd := strings.ToLower(first)
		arg := strings.TrimSpace(raw[len(first):])
		if cmd != "/discuss" {
			recordHistory()
			a.handleGroupSlashCmd(p, v, cmd, arg)
			return
		}
		body, replyTo, discuss = arg, "", true
	}

	restoreDraft := func() {
		v.input = []rune(rawInput)
		v.cursor = len(v.input)
		v.pastedChunks = savedChunks
		v.undoStack = savedUndo
		v.redoStack = savedRedo
		v.nextPasteID = savedNextPaste
	}
	eng, err := a.mgr.GroupEngine()
	if err != nil {
		restoreDraft()
		a.Toast("Group error: " + err.Error())
		return
	}
	res, err := eng.PostMessage(group.PostInput{
		GroupRef:   v.groupID,
		SenderType: group.SenderHuman,
		Body:       body,
		Discuss:    discuss,
		ReplyToRef: replyTo,
	})
	if err != nil {
		restoreDraft()
		a.Toast("Send failed: " + err.Error())
		return
	}
	recordHistory()
	if discuss {
		v.roundRef = res.Message.Code
	} else if replyTo != "" {
		// The message menu selects a parent for one reply only.
		if v.round != nil && v.round.Root == res.Message.RoundSeq && len(v.round.Messages) > 0 {
			v.roundRef = v.round.Messages[0].Code
		} else if r, rerr := eng.Store().Round(v.groupID, res.Message.Code); rerr == nil && len(r.Messages) > 0 {
			v.roundRef = r.Messages[0].Code
		}
	}
	v.forceAnchor = false
	if len(res.UnknownMentions) > 0 {
		a.Toast("Unknown @mention: @" + strings.Join(res.UnknownMentions, ", @"))
	} else if len(res.Dispatches) > 0 {
		a.Toast(fmt.Sprintf("Dispatched to %d member(s)", len(res.Dispatches)))
	}
}

func (a *App) handleGroupSlashCmd(p *core.Pane, v *groupPaneView, cmd, arg string) {
	eng, err := a.mgr.GroupEngine()
	if err != nil {
		a.Toast("Group error: " + err.Error())
		return
	}
	switch cmd {
	case "/round":
		if arg == "all" {
			v.roundRef = ""
			v.scrollLines = 0
			return
		}
		r, err := eng.Store().Round(v.groupID, arg)
		if err != nil {
			a.Toast(err.Error())
			return
		}
		v.roundRef = r.Messages[0].Code
		v.scrollLines = 0
		a.Toast(r.Status() + " · /round all to return")
	case "/search":
		a.openGroupSearchModal(v, arg)
	case "/retry", "/summarize":
		fields := strings.Fields(arg)
		if len(fields) < 1 || len(fields) > 2 {
			a.Toast("Usage: " + cmd + " @alias [seq|code]")
			return
		}
		ref := v.roundRef
		if len(fields) == 2 {
			ref = fields[1]
		}
		if cmd == "/retry" {
			a.confirmGroupRetry(eng, v.groupID, ref, fields[0])
			return
		}
		if _, err := eng.Summarize(v.groupID, ref, fields[0]); err != nil {
			a.Toast(err.Error())
			return
		}
		a.Toast("Requested summary from @" + group.NormalizeAlias(fields[0]))
	case "/critique":
		targets, ref, anonymous, err := parseCritiqueSlashArgs(arg, v.roundRef)
		if err != nil {
			a.Toast(err.Error())
			return
		}
		res, err := eng.Critique(v.groupID, ref, targets, anonymous)
		if err != nil {
			a.Toast(err.Error())
			return
		}
		mode := "anonymous"
		if !anonymous {
			mode = "attributed"
		}
		a.Toast(fmt.Sprintf("Requested %s critique (%d member(s))", mode, len(res.Dispatches)))
	case "/council":
		req, err := parseCouncilSlashArgs(v.groupID, arg)
		if err != nil {
			a.Toast(err.Error())
			return
		}
		res, err := a.mgr.StartCouncil(context.Background(), req)
		if err != nil {
			a.Toast(err.Error())
			return
		}
		a.Toast(fmt.Sprintf("Started council #%d (%d reviewer(s), chair @%s)", res.Message.RoundSeq, len(req.Reviewers), req.Chair))
	case "/decision":
		if arg == "" {
			a.Toast("Usage: /decision <agreed outcome>")
			return
		}
		r, err := eng.Store().Round(v.groupID, v.roundRef)
		if err != nil {
			a.Toast(err.Error())
			return
		}
		if _, err := eng.PostMessage(group.PostInput{GroupRef: v.groupID, ReplyToRef: r.Messages[0].Code, Body: arg, SenderType: group.SenderHuman, Intent: "decision"}); err != nil {
			a.Toast(err.Error())
		}
	case "/decisions":
		a.openGroupDecisionsModal(v)
	case "/task":
		a.confirmGroupTask(eng, v.groupID, v.roundRef, arg)
	case "/tasks":
		a.openTasks()
	case "/add":
		a.openGroupAddMemberModal(v.groupID)
	case "/remove", "/kick":
		if arg == "" {
			a.Toast("Usage: /remove @alias")
			return
		}
		a.confirmRemoveGroupMember(v.groupID, arg)
	case "/members":
		a.openGroupManage(v)
	case "/new":
		fields := strings.Fields(arg)
		if len(fields) == 0 {
			a.openGroupCreateModal(p.ID)
			return
		}
		name := fields[0]
		presetID := ""
		var topicParts []string
		for i := 1; i < len(fields); i++ {
			f := fields[i]
			if f == "--preset" && i+1 < len(fields) {
				i++
				presetID = fields[i]
				continue
			}
			if strings.HasPrefix(f, "--preset=") {
				presetID = strings.TrimPrefix(f, "--preset=")
				continue
			}
			topicParts = append(topicParts, f)
		}
		topic := strings.Join(topicParts, " ")
		if presetID != "" {
			post := a.groupModalPost()
			a.Toast("Creating group from preset " + presetID + "…")
			a.spawnBG(func(ctx context.Context) {
				res, err := a.mgr.CreateGroupFromPreset(ctx, name, topic, presetID, 0, nil, nil)
				post(func() {
					if err != nil {
						a.Toast("Create failed: " + err.Error())
						return
					}
					a.groupList = sidebarGroupList{}
					a.openGroupPaneWithID(res.Group.ID)
					if len(res.Skipped) > 0 {
						a.Toast(fmt.Sprintf("Created #%s (%d added, %d skipped)", res.Group.Name, len(res.Added), len(res.Skipped)))
					} else {
						a.Toast(fmt.Sprintf("Created #%s (%d member(s))", res.Group.Name, len(res.Added)))
					}
				})
			})
			return
		}
		g, err := eng.Store().CreateGroup(name, topic, 0, group.DefaultPolicy())
		if err != nil {
			a.Toast(err.Error())
			return
		}
		a.groupList = sidebarGroupList{}
		a.openGroupPaneWithID(g.ID)
		a.Toast("Created #" + g.Name)
	case "/presets":
		a.openGroupPresetsModal(p.ID)
	case "/archive":
		sub := strings.ToLower(strings.TrimSpace(arg))
		g, gerr := eng.Store().GetGroup(v.groupID)
		if gerr != nil {
			a.Toast(gerr.Error())
			return
		}
		if sub == "list" || sub == "show" {
			if !a.showArchivedGroups {
				a.toggleShowArchivedGroups()
			}
			a.openGroupSwitcherModal(p.ID)
			return
		}
		if sub == "unarchive" || g.Archived {
			a.unarchiveGroup(g.ID)
			return
		}
		a.confirmArchiveGroup(g.ID, g.Name)
	case "/unarchive":
		a.unarchiveGroup(v.groupID)
	case "/switch":
		a.openGroupSwitcherModal(p.ID)
	case "/topic":
		if arg == "" {
			a.Toast("Usage: /topic <text>")
			return
		}
		if _, err := eng.Store().UpdateGroupTopic(v.groupID, arg); err != nil {
			a.Toast(err.Error())
			return
		}
		a.Toast("Topic updated")
	case "/continue", "/resume":
		hops := group.DefaultMaxHops
		if n, err := strconv.Atoi(strings.TrimSpace(arg)); err == nil && n > 0 {
			hops = n
		}
		a.groupContinue(v.groupID, v.roundRef, hops)
	case "/stop", "/cancel":
		a.groupStop(v.groupID, v.roundRef, arg)
	case "/compact":
		id := v.groupID
		alias := strings.TrimSpace(arg)
		post := a.groupModalPost()
		a.Toast("Compacting group member session(s)…")
		a.spawnBG(func(ctx context.Context) {
			n, err := a.mgr.CompactGroupMembers(ctx, id, alias)
			post(func() {
				if err != nil {
					a.Toast("Compact failed: " + err.Error())
					return
				}
				if n == 0 {
					a.Toast("No eligible spawned member sessions ready to compact")
					return
				}
				a.Toast(fmt.Sprintf("Compacted %d member session(s)", n))
			})
		})
	case "/policy":
		a.openGroupPolicyModal(v.groupID)
	case "/export":
		md, err := eng.Store().ExportMarkdown(v.groupID)
		if err != nil {
			a.Toast(err.Error())
			return
		}
		out := strings.TrimSpace(arg)
		if out == "" {
			out = "group-export.md"
		}
		if !filepath.IsAbs(out) {
			if ws := a.currentWorkspace(); ws != nil && ws.Root != "" {
				out = filepath.Join(ws.Root, out)
			}
		}
		save := func() {
			if err := os.WriteFile(out, []byte(md), 0600); err != nil {
				a.Toast(err.Error())
				return
			}
			a.Toast("Exported to " + out)
		}
		if _, err := os.Lstat(out); err == nil {
			a.openConfirmModal("Replace existing export?", out, "Replace", save)
		} else {
			save()
		}
	case "/clear":
		id := v.groupID
		a.openConfirmModal("Clear this group?", "Cancel dispatches, delete messages, and reset spawned member sessions.", "Clear history", func() {
			post := a.groupModalPost()
			a.spawnBG(func(ctx context.Context) {
				resetCount, err := a.mgr.ClearGroup(ctx, id)
				post(func() {
					if err != nil {
						a.Toast(err.Error())
						return
					}
					v.roundRef = ""
					v.historyFromSeq = 0
					v.hasMoreHistory = false
					v.lastEarliestSeq = 0
					v.lastFirstCode = ""
					v.anchorCode = ""
					v.forceAnchor = false
					v.scrollLines = 0
					v.rendered = nil
					v.cacheValid = false
					if resetCount > 0 {
						a.Toast(fmt.Sprintf("Cleared group history · reset %d member(s)", resetCount))
					} else {
						a.Toast("Cleared group history")
					}
				})
			})
		})
	case "/help":
		a.Toast("/round · /discuss · /search · /retry · /critique · /council · /summarize · /decision · /decisions · /task · /tasks · /presets · /archive · /add · /switch · /stop · /compact · /policy · /export · /clear")
	default:
		a.Toast("Unknown group command: " + cmd)
	}
}

func (a *App) groupContinue(groupID, roundRef string, hops int) {
	eng, err := a.mgr.GroupEngine()
	if err != nil {
		return
	}
	res, err := eng.ContinueRound(groupID, roundRef, hops)
	if err != nil {
		a.Toast(err.Error())
		return
	}
	a.Toast(fmt.Sprintf("Resumed (%d dispatch(es))", len(res.Dispatches)))
}

func (a *App) groupStop(groupID, roundRef, alias string) {
	cancelled, err := a.mgr.StopRoundDispatches(groupID, roundRef, alias)
	if err != nil {
		a.Toast(err.Error())
		return
	}
	a.Toast(fmt.Sprintf("Stopped %d dispatch(es)", len(cancelled)))
}

func (a *App) openGroupManage(v *groupPaneView) {
	if v == nil {
		return
	}
	paneW := v.innerRect.W
	if paneW <= 0 {
		paneW = a.canvasRect.W
	}
	if groupRailCanOpen(paneW) {
		v.railOpen = true
		v.railManual = true
		v.railTab = groupRailTabManage
		v.railSelected = 0
		v.railScroll = 0
		v.railFilterFocus = true
		a.focus = FocusGroupInput
		a.syncTerminalFocus()
		return
	}
	a.openGroupMembers(v.groupID)
}

func (a *App) jumpToLiveGroupMember(m group.Member) {
	if m.PaneUID == "" {
		a.Toast("@" + m.Alias + " has no bound pane")
		return
	}
	if a.focusPaneByUID(m.PaneUID) && m.GroupID != "" {
		a.paneReturn.groupID = m.GroupID
		a.paneReturn.to = a.mgr.WorkerPaneID(m.PaneUID)
	}
}

func (a *App) jumpToGroupMember(m group.Member) {
	if m.Status == "offline" || m.PaneUID == "" || m.PaneRef == "" || a.mgr.WorkerPaneID(m.PaneUID) == 0 {
		a.reopenGroupMember(m, true)
		return
	}
	a.jumpToLiveGroupMember(m)
}

func (a *App) reopenGroupMember(m group.Member, focusPane bool) {
	if a.mgr == nil || m.GroupID == "" || (m.ID == "" && m.Alias == "") {
		return
	}
	ref := m.ID
	if ref == "" {
		ref = m.Alias
	}
	var forceHidden *bool
	if !focusPane {
		h := true
		forceHidden = &h
	}
	post := a.groupModalPost()
	a.Toast("Reopening @" + m.Alias + "…")
	a.spawnBG(func(ctx context.Context) {
		reopened, err := a.mgr.ReopenGroupMember(ctx, m.GroupID, ref, forceHidden)
		post(func() {
			if err != nil {
				a.Toast("Reopen failed: " + err.Error())
				return
			}
			a.groupList = sidebarGroupList{}
			if reopened.SessionResumed {
				a.Toast("Resumed @" + reopened.Alias + " · previous session restored")
			} else {
				a.Toast("Reopened @" + reopened.Alias + " · group context on next request")
			}
			if focusPane {
				a.jumpToLiveGroupMember(reopened)
			}
		})
	})
}

func (a *App) hideGroupSession(id int, groupID string) {
	if err := a.mgr.HideGroupSession(id, groupID); err != nil {
		a.Toast(err.Error())
		return
	}
	jump := a.paneReturn
	a.paneReturn = notificationReturn{}
	if jump.to != id || a.mgr.GroupPaneID(jump.from) != groupID || !a.focusPaneByID(jump.from, jump.zoomed) {
		a.openGroupPaneWithID(groupID)
	}
	a.Toast("Session hidden · still running")
}

func (a *App) focusPaneByUID(uid string) bool {
	if a.mgr == nil || strings.TrimSpace(uid) == "" {
		return false
	}
	from := a.currentView()
	id := a.mgr.WorkerPaneID(uid)
	if id == 0 {
		a.Toast("Member pane is offline or closed")
		return false
	}
	if a.focusPaneByID(id, false) {
		a.rememberNotificationJump(from, id)
		if from.ActivePaneID != id {
			a.paneReturn.groupID = a.mgr.GroupPaneID(from.ActivePaneID)
		}
		return true
	}
	return false
}

func parseCritiqueSlashArgs(arg, defaultRound string) (targets []string, roundRef string, anonymous bool, err error) {
	anonymous = true
	roundRef = defaultRound
	roundSet := false
	for _, f := range strings.Fields(arg) {
		switch {
		case f == "--no-anonymous" || f == "--attributed":
			anonymous = false
		case strings.HasPrefix(f, "@"):
			for _, part := range strings.Split(f, ",") {
				if a := strings.TrimSpace(part); a != "" {
					targets = append(targets, a)
				}
			}
		case !roundSet && !strings.HasPrefix(f, "-"):
			roundRef = f
			roundSet = true
		default:
			return nil, "", false, fmt.Errorf("Usage: /critique [@a @b] [round] [--no-anonymous]")
		}
	}
	return targets, roundRef, anonymous, nil
}

func parseCouncilSlashArgs(groupID, arg string) (core.CouncilRequest, error) {
	req := core.CouncilRequest{
		GroupRef:  groupID,
		Anonymous: true,
	}
	fields := strings.Fields(arg)
	var promptParts []string
	inPrompt := false
	for i := 0; i < len(fields); i++ {
		f := fields[i]
		if !inPrompt {
			switch {
			case f == "--chair" && i+1 < len(fields):
				i++
				req.Chair = group.NormalizeAlias(fields[i])
				continue
			case strings.HasPrefix(f, "--chair="):
				req.Chair = group.NormalizeAlias(strings.TrimPrefix(f, "--chair="))
				continue
			case f == "--no-anonymous" || f == "--attributed":
				req.Anonymous = false
				continue
			case strings.HasPrefix(f, "@"):
				for _, part := range strings.Split(f, ",") {
					if a := group.NormalizeAlias(part); a != "" {
						req.Reviewers = append(req.Reviewers, a)
					}
				}
				continue
			}
		}
		inPrompt = true
		promptParts = append(promptParts, f)
	}
	req.Prompt = strings.TrimSpace(strings.Join(promptParts, " "))
	if len(req.Reviewers) < group.MinCritiqueResponses || req.Chair == "" || req.Prompt == "" {
		return core.CouncilRequest{}, fmt.Errorf("Usage: /council @a @b --chair @c <prompt>")
	}
	return req, nil
}
