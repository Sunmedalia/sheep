package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/group"
	"github.com/gdamore/tcell/v3"
	"github.com/gdamore/tcell/v3/vt"
)

func TestGroupLayoutBounds(t *testing.T) {
	v := newGroupPaneView()
	v.input = []rune(strings.Repeat("长消息 ", 150))
	v.cursor = len(v.input)
	for _, w := range []int{10, 40, 80, 107, 108, 140} {
		for _, h := range []int{5, 6, 7, 12, 30} {
			for _, paused := range []bool{false, true} {
				inner := core.Rect{X: 7, Y: 11, W: w, H: h}
				l := layoutGroup(inner, v, group.Group{Topic: "Review", LoopGuard: group.LoopGuardState{Paused: paused}}, true)
				if (l.members.H > 1) != (w >= 108) || l.log.H < 1 || l.input.H < 1 || l.input.H > 17 || (l.pause.H > 0) != paused {
					t.Fatalf("bad layout at %dx%d: log=%v input=%v members=%v pause=%v", w, h, l.log, l.input, l.members, l.pause)
				}
				if h >= 30 && l.input.H != min(17, 2+len(l.lines)) {
					t.Fatalf("expected tall group composer to match Dodo height at %dx%d: got %d want %d (lines=%d)", w, h, l.input.H, min(17, 2+len(l.lines)), len(l.lines))
				}
				used := map[[2]int]bool{}
				for _, r := range []core.Rect{l.scope, l.topic, l.members, l.log, l.activity, l.pause, l.input, l.footer} {
					for y := r.Y; y < r.Y+r.H; y++ {
						for x := r.X; x < r.X+r.W; x++ {
							cell := [2]int{x, y}
							if !inner.Contains(x, y) || used[cell] {
								t.Fatalf("overlap or overflow at %v in %v: %v", cell, inner, r)
							}
							used[cell] = true
						}
					}
				}
			}
		}
	}
	// Manually collapsed and custom-resized right sidebar bounds.
	for _, cfg := range []struct {
		open   bool
		manual bool
		width  int
		w      int
		wantRW int
	}{
		{open: false, manual: true, width: 32, w: 140, wantRW: 0},
		{open: true, manual: true, width: 42, w: 140, wantRW: 42},
		{open: true, manual: true, width: 30, w: 80, wantRW: 30},
	} {
		gv := newGroupPaneView()
		gv.railOpen, gv.railManual, gv.railWidth = cfg.open, cfg.manual, cfg.width
		inner := core.Rect{X: 3, Y: 5, W: cfg.w, H: 20}
		l := layoutGroup(inner, gv, group.Group{Topic: "Review", LoopGuard: group.LoopGuardState{Paused: true}}, true)
		if l.members.W != cfg.wantRW {
			t.Fatalf("cfg=%+v got members=%+v want W=%d", cfg, l.members, cfg.wantRW)
		}
		if cfg.wantRW == 0 && l.activity.H == 0 {
			t.Fatalf("expected activity bar visible when rail manually collapsed: %+v", l)
		}
		used := map[[2]int]bool{}
		for _, r := range []core.Rect{l.scope, l.topic, l.members, l.log, l.activity, l.pause, l.input, l.footer} {
			for y := r.Y; y < r.Y+r.H; y++ {
				for x := r.X; x < r.X+r.W; x++ {
					cell := [2]int{x, y}
					if !inner.Contains(x, y) || used[cell] {
						t.Fatalf("cfg=%+v overlap or overflow at %v in %v: %v", cfg, cell, inner, r)
					}
					used[cell] = true
				}
			}
		}
	}
}

func clickGroupText(t *testing.T, a *App, scr tcell.Screen, text string) {
	t.Helper()
	for y, line := range strings.Split(screenText(scr), "\n") {
		if strings.Contains(line, text) {
			clickText(t, a, scr, y, text)
			return
		}
	}
	t.Fatalf("missing %q:\n%s", text, screenText(scr))
}

func TestGroupMemberOverflowAndApproval(t *testing.T) {
	a, scr, mt, _ := newTestApp(t, 150, 18)
	ws := a.mgr.ActiveWorkspace()
	agent := ws.ActivePane()
	a.openGroupPane()
	v := a.groupView(ws.ActivePane().ID)
	live, _ := a.mgr.GroupEngine()
	e := group.NewEngine(live.Store(), nil)
	for i := 0; i < 14; i++ {
		alias := fmt.Sprintf("reviewer%d", i)
		uid := "pn_" + alias
		if i == 13 {
			uid = agent.UID
		}
		if _, err := e.Store().AddMember(group.Member{GroupID: v.groupID, Alias: alias, AgentID: "dodo", PaneUID: uid}, false); err != nil {
			t.Fatal(err)
		}
	}
	res, err := e.PostMessage(group.PostInput{GroupRef: v.groupID, Body: "@reviewer13 check this"})
	if err != nil || len(res.Dispatches) != 1 {
		t.Fatal(res, err)
	}
	if _, _, err = e.MarkDispatchStatus(res.Dispatches[0].ID, group.DispatchPermission, ""); err != nil {
		t.Fatal(err)
	}
	a.Draw()
	for _, want := range []string{"Members 14", "Manage", "Needs approval", "more", "+ Add", "Policy", "Switch"} {
		if !strings.Contains(screenText(scr), want) {
			t.Fatalf("missing %q:\n%s", want, screenText(scr))
		}
	}
	queued, err := e.PostMessage(group.PostInput{GroupRef: v.groupID, Body: "@reviewer13 next round"})
	if err != nil || len(queued.Dispatches) != 1 || queued.Dispatches[0].Status != group.DispatchQueued {
		t.Fatal(queued, err)
	}
	v.roundRef = queued.Message.Code
	a.Draw()
	if !strings.Contains(screenText(scr), "Needs approval") {
		t.Fatal("focused queue hid a pending approval", screenText(scr))
	}
	clickGroupText(t, a, scr, "more")
	a.Draw()
	if a.modal != nil || v.railTab != groupRailTabManage {
		t.Fatalf("expected +more to switch to inline Manage tab, modal=%v tab=%v", a.modal, v.railTab)
	}
	if !strings.Contains(screenText(scr), "Filter") || !strings.Contains(screenText(scr), "@reviewer13") {
		t.Fatalf("expected Manage tab with filter and permission-first member:\n%s", screenText(scr))
	}
	a.dismissAllModals()
	mt.SetSize(vt.Coord{X: 40, Y: 15})
	scr.Sync()
	a.Draw()
	clickGroupText(t, a, scr, "Members")
	if a.modal == nil || len(a.modal.Items) != 15 {
		t.Fatal("narrow member picker lost members")
	}
	a.dismissAllModals()
	a.Draw()
	clickGroupText(t, a, scr, "Needs approval")
	if ws.ActivePane() != agent {
		t.Fatal("approval did not open member pane")
	}
}

func TestGroupRoundPreviewAndRetry(t *testing.T) {
	a, scr, _, _ := newTestApp(t, 150, 30)
	a.openGroupPane()
	v := a.groupView(a.mgr.ActiveWorkspace().ActivePane().ID)
	live, _ := a.mgr.GroupEngine()
	e := group.NewEngine(live.Store(), nil)
	for _, alias := range []string{"codex", "claude"} {
		if _, err := e.Store().AddMember(group.Member{GroupID: v.groupID, Alias: alias, AgentID: alias, PaneUID: "pn_" + alias}, false); err != nil {
			t.Fatal(err)
		}
	}
	res, err := e.PostMessage(group.PostInput{GroupRef: v.groupID, Body: "@codex @claude review"})
	if err != nil || len(res.Dispatches) != 2 {
		t.Fatal(res, err)
	}
	if _, _, _, err = e.SettleReply(group.SettleInput{DispatchID: res.Dispatches[0].ID, Body: "**Checked**\n\n~~~go\nfunc main() {}\n~~~"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err = e.MarkDispatchStatus(res.Dispatches[1].ID, group.DispatchTimeout, "no reply"); err != nil {
		t.Fatal(err)
	}
	v.input = []rune("@codex @missing check again")
	v.cursor = len(v.input)
	a.Draw()
	for _, want := range []string{"Latest #1", "1/2 replied", "Budget 2/12", "Send to @codex", "Unknown @missing", "Checked", "func main", "@claude timeout"} {
		if !strings.Contains(screenText(scr), want) {
			t.Fatalf("missing %q:\n%s", want, screenText(scr))
		}
	}
	clickGroupText(t, a, scr, "Latest #1")
	a.Draw()
	if v.roundRef != res.Message.Code || !strings.Contains(screenText(scr), "Round #1") {
		t.Fatal("draft obscured round focus")
	}
	clickGroupText(t, a, scr, "Round #1")
	a.Draw()
	if v.roundRef != "" || string(v.input) != "@codex @missing check again" {
		t.Fatal("round toggle lost draft")
	}
	if _, err := e.PostMessage(group.PostInput{GroupRef: v.groupID, Body: "@claude new round"}); err != nil {
		t.Fatal(err)
	}
	a.Draw()
	if text := screenText(scr); !strings.Contains(text, "@claude timeout") || strings.Count(text, "[Retry]") != 1 {
		t.Fatal("new round hid a previous timeout or retry", text)
	}
	// A later failure can arrive between drawing the button and the click.
	next, err := e.PostMessage(group.PostInput{GroupRef: v.groupID, ReplyToRef: res.Message.Code, Body: "@claude different request"})
	if err != nil || len(next.Dispatches) != 1 {
		t.Fatal(next, err)
	}
	if _, _, err = e.MarkDispatchStatus(next.Dispatches[0].ID, group.DispatchTimeout, "no reply"); err != nil {
		t.Fatal(err)
	}
	clickGroupText(t, a, scr, "[Retry]")
	if a.modal == nil || !a.modal.Confirm || !strings.Contains(a.modal.Title, "@claude") {
		t.Fatal("missing scoped retry confirmation")
	}
	if !strings.Contains(strings.Join(a.modal.BodyLines, " "), res.Message.Body) {
		t.Fatal("retry confirmation changed target")
	}
	a.dismissAllModals()
	a.Draw()
	if text := screenText(scr); strings.Count(text, "@claude timeout") != 2 || strings.Count(text, "[Retry]") != 1 {
		t.Fatal("only the latest attempt in the same round should be retryable", text)
	}
}

func TestGroupScrollAndCompletions(t *testing.T) {
	a, scr, mt, _ := newTestApp(t, 80, 22)
	a.openGroupPane()
	ws := a.mgr.ActiveWorkspace()
	p := ws.ActivePane()
	v := a.groupView(p.ID)
	e, _ := a.mgr.GroupEngine()
	post := func(body string) {
		if _, err := e.PostMessage(group.PostInput{GroupRef: v.groupID, Body: body, SenderType: group.SenderAgent, SenderAlias: "codex"}); err != nil {
			t.Fatal(err)
		}
	}
	post(strings.Repeat("中文 **response**\n\n", 25))
	a.ascii = true
	preset, _ := config.FindTheme("dodo")
	a.palette, a.styles = buildThemeWithOptions(preset.Theme, themeBuildOptions{NoColor: true})
	a.Draw()
	v.scrollLines = 6
	a.Draw()
	offset := v.anchorOffset
	post("new reply")
	a.Draw()
	if v.anchorOffset != offset || v.scrollLines <= 6 || !strings.Contains(screenText(scr), "| 中") {
		t.Fatalf("scroll anchor moved or ASCII bar missing:\n%s", screenText(scr))
	}
	v.input = []rune(strings.Repeat("换行", 45) + " @")
	v.cursor = len(v.input)
	a.updateGroupAutocomplete(ws, p, v)
	for _, sz := range []vt.Coord{{X: 140, Y: 24}, {X: 40, Y: 10}, {X: 80, Y: 20}} {
		mt.SetSize(sz)
		scr.Sync()
		a.Draw()
		r := v.acRect
		if r.H < 1 || !v.logRect.Contains(r.X, r.Y) || !v.logRect.Contains(r.X+r.W-1, r.Y+r.H-1) || r.Y+r.H > v.inputRect.Y {
			t.Fatalf("popup %v outside log %v", r, v.logRect)
		}
	}
	clickGroupText(t, a, scr, "@all")
	if v.acMode != "" || !strings.HasSuffix(string(v.input), "@all ") {
		t.Fatal("completion click missed")
	}
}

func TestGroupPausedRoundsAndRoster(t *testing.T) {
	a, scr, _, _ := newTestApp(t, 80, 15)
	v := newGroupPaneView()
	g := group.Group{LoopGuard: group.LoopGuardState{Paused: true, Pending: []group.PendingTrigger{{RoundSeq: 3}, {RoundSeq: 7}}}}
	r := core.Rect{X: 2, Y: 5, W: 38, H: 1}
	a.ascii = true
	a.drawGroupPause(r, g, v)
	clickGroupText(t, a, scr, "Select round")
	if a.modal == nil || len(a.modal.Items) != 2 {
		t.Fatal("expected paused round selector")
	}
	a.modal.Items[1].Action()
	if v.roundRef != "7" {
		t.Fatal("wrong pause selected")
	}
	rows := groupRoster([]group.Member{{ID: "a", Tool: "Reading"}, {ID: "b"}}, []group.Dispatch{
		{MemberID: "a", Status: group.DispatchWorking, StartedAt: time.Now()},
		{MemberID: "a", Status: group.DispatchQueued},
		{MemberID: "b", Status: group.DispatchPermission},
	})
	if rows[0].ID != "b" || rows[1].statusText() != "Reading" || rows[1].started.IsZero() {
		t.Fatalf("bad roster: %v", rows)
	}
}

func TestGroupResumeDoesNotFollowAChangedPause(t *testing.T) {
	a, scr, _, _ := newTestApp(t, 80, 18)
	preset, _ := config.FindTheme("github-light")
	a.palette, a.styles = buildTheme(preset.Theme)
	a.openGroupPane()
	id := a.groupView(a.mgr.ActiveWorkspace().ActivePane().ID).groupID
	live, err := a.mgr.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}
	e := group.NewEngine(live.Store(), nil)
	policy := group.DefaultPolicy()
	policy.MaxAgentHops = 0
	if _, err = e.Store().UpdateGroupPolicy(id, policy); err != nil {
		t.Fatal(err)
	}
	for _, alias := range []string{"alice", "bob"} {
		if _, err := e.Store().AddMember(group.Member{GroupID: id, Alias: alias, AgentID: "dodo", PaneUID: "pn_" + alias}, false); err != nil {
			t.Fatal(err)
		}
	}
	pause := func() string {
		t.Helper()
		res, err := e.PostMessage(group.PostInput{GroupRef: id, Body: "@alice review"})
		if err != nil || len(res.Dispatches) != 1 {
			t.Fatal(res, err)
		}
		if _, _, ok, err := e.SettleReply(group.SettleInput{DispatchID: res.Dispatches[0].ID, Body: "Check the tests", HandoffTo: []string{"bob"}}); err != nil || !ok {
			t.Fatal(err)
		}
		return res.Message.Code
	}
	first := pause()
	a.Draw()
	// Another client resolves the visible pause, then starts a new one
	// before this client has received a new frame.
	if _, err = e.Stop(id, first, "", false); err != nil {
		t.Fatal(err)
	}
	second := pause()
	clickGroupText(t, a, scr, "Continue")
	round, err := e.Store().Round(id, second)
	if err != nil || !round.LoopGuard.Paused || len(round.Dispatches) != 1 {
		t.Fatalf("stale Continue resumed a different round: paused=%t, dispatches=%d, err=%v", round.LoopGuard.Paused, len(round.Dispatches), err)
	}
	a.Draw()
	clickGroupText(t, a, scr, "Continue")
	round, err = e.Store().Round(id, second)
	if err != nil || round.LoopGuard.Paused || len(round.Dispatches) != 2 {
		t.Fatalf("fresh Continue failed to resume the visible round: paused=%t, dispatches=%d, err=%v", round.LoopGuard.Paused, len(round.Dispatches), err)
	}
}

func TestGroupIndependentTabsAndMemberRemoval(t *testing.T) {
	a, scr, _, _ := newTestApp(t, 140, 32)
	a.openGroupPane()
	ws := a.mgr.ActiveWorkspace()
	first := ws.ActivePane()
	v := a.groupView(first.ID)
	v.input = []rune("draft")
	a.handleGroupSlashCmd(first, v, "/new", "review")
	second := ws.ActivePane()
	if first.ID == second.ID || first.GroupID == second.GroupID {
		t.Fatal("new group replaced original")
	}
	a.openGroupPaneWithID(first.GroupID)
	if ws.ActivePane() != first || string(a.groupView(first.ID).input) != "draft" {
		t.Fatal("did not reuse original group")
	}
	e, _ := a.mgr.GroupEngine()
	if _, err := e.Store().AddMember(group.Member{Alias: "pi", AgentID: "pi", GroupID: first.GroupID, Source: group.SourceSpawned, PaneUID: "pn_missing"}, false); err != nil {
		t.Fatal(err)
	}
	for _, label := range []string{"Manage", "Remove", "Remove member"} {
		a.Draw()
		clickGroupText(t, a, scr, label)
	}
	members, err := e.Store().ListMembers(first.GroupID)
	if err != nil || len(members) > 0 {
		t.Fatal("could not remove offline member", members, err)
	}
}

func TestGroupAddFields(t *testing.T) {
	a, _ := newTestGroupApp(t)
	for _, agent := range []string{"dodo", "pi", "agy", "codex", "claude", "grok"} {
		a.openGroupAddMemberForm("id", group.AgentCandidate{AgentID: agent, Kind: "installed_cli"})
		fields := a.formModal.Fields
		if fields[2].Key != "model" || fields[3].Key != "effort" || len(fields[3].Options) < 3 {
			t.Fatal(agent)
		}
	}
	a.openGroupAddMemberForm("id", group.AgentCandidate{AgentID: "pi", Kind: "running_pane"})
	if len(a.formModal.Fields) != 2 {
		t.Fatal("attached pane should keep its settings")
	}
}

func TestGroupModelCatalog(t *testing.T) {
	var empty groupCatalog
	empty.parse("pi", "No models available. Please log in.")
	if ids := empty.ids; len(ids) > 0 {
		t.Fatal(ids)
	}
	for _, tc := range []struct{ agent, output, want string }{
		{"pi", "provider model context\nacme test 64k", "acme/test"},
		{"agy", "model-id\tModel Name", "model-id"},
		{"opencode", "acme/example", "acme/example"},
	} {
		var catalog groupCatalog
		catalog.parse(tc.agent, tc.output)
		ids := catalog.ids
		if len(ids) != 1 || ids[0] != tc.want {
			t.Fatal(ids)
		}
		a, _ := newTestGroupApp(t)
		a.openGroupAddMemberForm("id", group.AgentCandidate{AgentID: tc.agent, Kind: "installed_cli"})
		fm := a.formModal
		fm.FocusIdx = 2
		field := &fm.Fields[2]
		field.Options = append([]string{""}, ids...)
		a.handleFormModalKey(nil, "down")
		if field.TextValue() != tc.want {
			t.Fatal(field.TextValue())
		}
	}
}

func TestGroupSidebarAndBackground(t *testing.T) {
	a, scr, _, _ := newTestApp(t, 150, 32)
	a.openGroupPane()
	ws := a.mgr.ActiveWorkspace()
	first := ws.ActivePane()
	v := a.groupView(first.ID)
	a.handleGroupSlashCmd(first, v, "/new", "review")
	second := ws.ActivePane()
	a.Draw()
	chooseSidebar(t, a, scr, "Groups")
	a.Draw()
	if a.sidebarMode != sidebarGroups || len(a.sidebarEntries()) != 2 {
		t.Fatal(screenText(scr))
	}
	clickGroupText(t, a, scr, "#general")
	if ws.ActivePane() != first {
		t.Fatal("group was not reused")
	}
	a.Draw()
	clickGroupText(t, a, scr, "#review")
	if ws.ActivePane() != second {
		t.Fatal("second group missing")
	}
	a.Draw()
	clickGroupText(t, a, scr, "+ Group")
	if a.formModal == nil {
		t.Fatal("missing create form")
	}
	a.closeFormModal()
	for _, hidden := range []bool{true, false} {
		mem, err := a.mgr.AddGroupMember(t.Context(), group.AddMemberRequest{AgentID: "dodo", Group: second.GroupID, Alias: fmt.Sprintf("test%v", hidden), ManagedHidden: &hidden})
		if err != nil {
			t.Fatal(err)
		}
		a.openGroupPaneWithID(second.GroupID)
		id := a.mgr.WorkerPaneID(mem.PaneUID)
		origin := ws.Panes[id]
		for i := 0; i < 2; i++ {
			a.Draw()
			a.openGroupMembers(second.GroupID)
			a.Draw()
			if !strings.Contains(screenText(scr), "Manage members") {
				t.Fatal(screenText(scr))
			}
			idx := 0
			for j, it := range a.modal.Visible {
				if it.Label == "@"+mem.Alias {
					idx = j
				}
			}
			clickText(t, a, scr, a.modal.itemRect.Y+idx, "Open")
			a.Draw()
			if ws.ActivePane() != origin || a.paneReturn.groupID != second.GroupID {
				t.Fatal("open", screenText(scr))
			}
			clickGroupText(t, a, scr, " Hide ")
			a.Draw()
			if ws.ActivePane() != second || ws.Panes[id] != origin {
				t.Fatal("lost pane", screenText(scr))
			}
			members, err := a.mgr.GroupMembers(second.GroupID)
			found := false
			for _, m := range members {
				if m.ID == mem.ID && m.Hidden {
					found = true
				}
			}
			if err != nil || !found {
				t.Fatal("not hidden", members, err)
			}
		}
	}
}

func TestGroupFormMousePicker(t *testing.T) {
	a, scr, _, _ := newTestApp(t, 120, 24)
	a.openGroupAddMemberForm("id", group.AgentCandidate{AgentID: "pi", DisplayName: "Pi", SuggestedAlias: "review", Kind: "installed_cli"})
	fm := a.formModal
	fm.Fields[2].Options = []string{"", "provider/fast", "provider/smart"}
	for _, tc := range []struct {
		label, option string
		idx           int
	}{{"Model", "provider/smart", 2}, {"Reasoning effort", "high", 3}, {"Workspace", "New Git worktree", 4}} {
		a.Draw()
		clickText(t, a, scr, fm.Fields[tc.idx].rect.Y, tc.label)
		a.Draw()
		if a.modal == nil || a.formModal != nil {
			t.Fatal(screenText(scr))
		}
		clickGroupText(t, a, scr, tc.option)
		if a.formModal != fm || fm.Fields[tc.idx].TextValue() != tc.option || fm.Fields[0].TextValue() != "review" {
			t.Fatal(tc, screenText(scr))
		}
	}
	a.Draw()
	clickText(t, a, scr, fm.Fields[2].rect.Y, "Model")
	a.handleModalKey(nil, "escape")
	if a.formModal != fm || fm.Fields[2].TextValue() != "provider/smart" {
		t.Fatal("lost model on cancel")
	}
}

func TestGroupCatalogArrivesDuringPicker(t *testing.T) {
	a, scr, _, dir := newTestApp(t, 100, 22)
	t.Setenv("CODEX_HOME", dir)
	if err := os.WriteFile(filepath.Join(dir, "models_cache.json"), []byte(`{"models":[{"slug":"model-a","supported_reasoning_levels":[{"effort":"low"},{"effort":"high"},{"effort":"max"}]},{"slug":"model-b","visibility":"hide"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	a.openGroupAddMemberForm("id", group.AgentCandidate{AgentID: "codex", Kind: "installed_cli", BinaryPath: filepath.Join(dir, "codex")})
	fm := a.formModal
	fm.FocusIdx = 2
	a.handleFormModalKey(nil, "enter")
	drainPosts(t, a)
	a.Draw()
	if a.modal == nil || len(a.modal.Visible) != 3 {
		t.Fatal(screenText(scr))
	}
	clickGroupText(t, a, scr, "model-a")
	if strings.Join(fm.Fields[3].Options, ",") != "Default,low,high,max" {
		t.Fatal(fm.Fields[3].Options)
	}
}

func TestGroupMemberEditFromManagement(t *testing.T) {
	a, scr, _, _ := newTestApp(t, 125, 26)
	a.openGroupPane()
	ws := a.mgr.ActiveWorkspace()
	p := ws.ActivePane()
	v := a.groupView(p.ID)
	e, _ := a.mgr.GroupEngine()
	m, err := e.Store().AddMember(group.Member{AgentID: "pi", Alias: "tester", GroupID: v.groupID, PaneUID: "pn_offline"}, false)
	if err != nil {
		t.Fatal(err)
	}
	a.Draw()
	v.input = []rune("/members")
	v.cursor = len(v.input)
	a.updateGroupAutocomplete(ws, p, v)
	a.handleGroupKey(nil, "enter")
	a.Draw()
	if a.modal != nil || v.railTab != groupRailTabManage || !v.railFilterFocus {
		t.Fatalf("expected inline Manage tab focused after /members: modal=%v tab=%v filterFocus=%v", a.modal, v.railTab, v.railFilterFocus)
	}
	clickGroupText(t, a, scr, "Edit")
	if a.formModal == nil {
		t.Fatal("missing form")
	}
	a.formModal.Fields[0].input.SetValue("reviewer")
	a.formModal.Fields[1].input.SetValue("QA")
	a.submitFormModal()
	members, err := e.Store().ListMembers(v.groupID)
	if err != nil || len(members) != 1 || members[0].ID != m.ID || members[0].Alias != "reviewer" || members[0].Role != "QA" {
		t.Fatal(members, err)
	}
}

func TestGroupModelCatalogFormats(t *testing.T) {
	for _, tc := range []struct{ agent, text, want string }{
		{"grok", "Default model: no\nAvailable models:\n  * grok-test (default)\n  - grok-test", "grok-test"},
		{"omp", `{"models":[{"selector":"provider/test","thinking":["low","high"]}]}`, "provider/test"},
		{"pi", "provider model context max-out thinking images\nprovider test 256k 16k no yes", "provider/test"},
		{"cursor", "Available models\nexample - Example (default)", "example"},
		{"qwen", `-m, --model   Model  [string] [default: "test"]`, "test"},
	} {
		var cat groupCatalog
		cat.parse(tc.agent, tc.text)
		if len(cat.ids) != 1 || cat.ids[0] != tc.want {
			t.Fatal(tc.agent, cat)
		}
		if tc.agent == "pi" && strings.Join(cat.levels[tc.want], ",") != "off" {
			t.Fatal(cat)
		}
		if tc.agent == "omp" && strings.Join(cat.levels[tc.want], ",") != "low,high" {
			t.Fatal(cat)
		}
	}
}

func TestGroupCatalogDoesNotClobberOtherPicker(t *testing.T) {
	a, _, _, dir := newTestApp(t, 100, 22)
	t.Setenv("CODEX_HOME", dir)
	if err := os.WriteFile(filepath.Join(dir, "models_cache.json"), []byte(`{"models":[{"slug":"model-a","supported_reasoning_levels":[{"effort":"low"}]}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	a.openGroupAddMemberForm("id", group.AgentCandidate{AgentID: "codex", Kind: "installed_cli", BinaryPath: filepath.Join(dir, "codex")})
	fm := a.formModal
	fm.FocusIdx = 4
	a.handleFormModalKey(nil, "enter")
	if a.modal == nil || a.modal.Title != "Workspace" {
		t.Fatalf("expected Workspace picker, got %+v", a.modal)
	}
	a.modal.Selected = 1
	drainPosts(t, a)
	if a.modal == nil || a.modal.Title != "Workspace" || a.modal.Selected != 1 {
		t.Fatalf("catalog load clobbered picker: %+v", a.modal)
	}
}

func TestGroupCustomModelIDFuzzyMatchNotDiscarded(t *testing.T) {
	a, _ := newTestGroupApp(t)
	a.openGroupAddMemberForm("id", group.AgentCandidate{AgentID: "pi", DisplayName: "Pi", Kind: "installed_cli"})
	fm := a.formModal
	fm.FocusIdx = 2
	a.handleFormModalKey(nil, "enter")
	if a.modal == nil {
		t.Fatal("expected Model picker")
	}
	a.modal.Input = "test"
	a.modal.refilter()
	if len(a.modal.Visible) == 0 || a.modal.Visible[0].Label != "Enter custom model ID…" {
		t.Fatalf("expected fuzzy match on custom item, got %+v", a.modal.Visible)
	}
	a.handleModalKey(nil, "enter")
	if a.formModal != fm || fm.Fields[2].TextValue() != "test" {
		t.Fatalf("custom model ID discarded: form=%v val=%q", a.formModal == fm, fm.Fields[2].TextValue())
	}
}

func TestGroupModelCatalogANSIAndEdgeCases(t *testing.T) {
	for _, tc := range []struct{ agent, raw, want string }{
		{"pi", "\x1b[1mprovider model context\x1b[0m\r\n\x1b[32macme\x1b[0m test 128k\r\n", "acme/test"},
		{"grok", "\x1b[36mAvailable models:\x1b[0m\r\n  * \x1b[32mgrok-test\x1b[0m (default)\r\n", "grok-test"},
		{"agy", "\x1b[33mmodel-id\x1b[0m\tModel Name\r\n", "model-id"},
		{"opencode", "\x1b[32macme/example\x1b[0m\r\n", "acme/example"},
	} {
		var cat groupCatalog
		cat.parse(tc.agent, tc.raw)
		if !slices.Equal(cat.ids, []string{tc.want}) {
			t.Fatalf("%s ANSI parse got %v want [%s]", tc.agent, cat.ids, tc.want)
		}
	}

	var ompCat groupCatalog
	ompCat.parse("omp", `{"models":[{"selector":"p/omitted"},{"selector":"p/empty","thinking":[]}]}`)
	if _, restricted := ompCat.levels["p/omitted"]; restricted {
		t.Fatalf("omitted thinking should not restrict levels: %+v", ompCat.levels)
	}
	if levels, restricted := ompCat.levels["p/empty"]; !restricted || len(levels) != 0 {
		t.Fatalf("explicit empty thinking should restrict to empty slice: restricted=%t levels=%v", restricted, levels)
	}

	if runtime.GOOS != "windows" {
		dir := t.TempDir()
		t.Setenv("CODEX_HOME", dir)
		t.Setenv("HOME", "")
		if err := os.WriteFile(filepath.Join(dir, "models_cache.json"), []byte(`{"models":[{"slug":"codex-env-only"}]}`), 0600); err != nil {
			t.Fatal(err)
		}
		cat := discoverGroupCatalog(t.Context(), group.AgentCandidate{AgentID: "codex"}, dir)
		if !slices.Equal(cat.ids, []string{"codex-env-only"}) {
			t.Fatalf("expected CODEX_HOME read with empty HOME, got %v", cat.ids)
		}
	}

	// Deterministic provider ordering for gemini/qwen.
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	gemDir := filepath.Join(home, ".gemini")
	if err := os.MkdirAll(gemDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gemDir, "settings.json"), []byte(`{"modelProviders":{"z":[{"id":"z-model"}],"a":[{"id":"a-model"}],"m":[{"id":"m-model"}]}}`), 0600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 10; i++ {
		cat := discoverGroupCatalog(t.Context(), group.AgentCandidate{AgentID: "gemini"}, home)
		want := []string{"a-model", "m-model", "z-model", "auto"}
		if !slices.Equal(cat.ids, want) {
			t.Fatalf("non-deterministic gemini provider order: got %v want %v", cat.ids, want)
		}
	}
}

func TestGroupRightSidebarCollapseDragScrollAndMeta(t *testing.T) {
	a, scr, _, _ := newTestApp(t, 160, 18)
	a.sidebarOpen = false
	a.sidebarManual = true
	a.openGroupPane()
	ws := a.mgr.ActiveWorkspace()
	p := ws.ActivePane()
	v := a.groupView(p.ID)
	live, _ := a.mgr.GroupEngine()
	e := group.NewEngine(live.Store(), nil)

	baseTime := time.Now().Add(-time.Minute)
	specs := []group.Member{
		{GroupID: v.groupID, Alias: "lead", AgentID: "codex", PaneUID: "pn_lead", ModelOverride: "gpt-5-codex", ReasoningEffort: "xhigh", Role: "architect", JoinedAt: baseTime},
		{GroupID: v.groupID, Alias: "rev", AgentID: "claude", PaneUID: "pn_rev", ModelOverride: "claude-opus-4", ReasoningEffort: "high", Role: "security", JoinedAt: baseTime.Add(time.Second)},
		{GroupID: v.groupID, Alias: "qa", AgentID: "dodo", PaneUID: "pn_qa", ModelOverride: "fast-model", ReasoningEffort: "medium", JoinedAt: baseTime.Add(2 * time.Second)},
		{GroupID: v.groupID, Alias: "helper1", AgentID: "pi", PaneUID: "pn_h1", ModelOverride: "acme/m1", ReasoningEffort: "low", JoinedAt: baseTime.Add(3 * time.Second)},
		{GroupID: v.groupID, Alias: "helper2", AgentID: "gemini", PaneUID: "pn_h2", ModelOverride: "gemini-pro", JoinedAt: baseTime.Add(4 * time.Second)},
	}
	for _, m := range specs {
		if _, err := e.Store().AddMember(m, false); err != nil {
			t.Fatal(err)
		}
	}
	// Mark lead as needing approval so activity persists when collapsed.
	res, err := e.PostMessage(group.PostInput{GroupRef: v.groupID, Body: "@lead check"})
	if err != nil || len(res.Dispatches) != 1 {
		t.Fatal(res, err)
	}
	if _, _, err = e.MarkDispatchStatus(res.Dispatches[0].ID, group.DispatchPermission, ""); err != nil {
		t.Fatal(err)
	}

	a.Draw()
	txt := screenText(scr)
	for _, want := range []string{"@lead", "codex", "gpt-5-codex", "xhigh", "archit", "Needs approval", "@rev", "claude", "claude-opus-4", "high", "security", "@qa", "fast-model", "medium"} {
		if !strings.Contains(txt, want) {
			t.Fatalf("missing %q in redesigned group sidebar:\n%s", want, txt)
		}
	}

	// Verify v.bind preserves rail preferences across group switches.
	v.railWidth = 36
	origID := v.groupID
	v.bind("other-group")
	if v.railWidth != 36 || !v.railOpen {
		t.Fatalf("bind reset rail preferences: open=%v width=%d", v.railOpen, v.railWidth)
	}
	v.bind(origID)
	v.railWidth = 0
	a.Draw()

	// Scroll wheel inside right sidebar scrolls overflowing member cards.
	if v.railTotalH <= v.railViewH {
		t.Fatalf("expected overflowing rail cards: total=%d view=%d", v.railTotalH, v.railViewH)
	}
	rx, ry := v.railRect.X+2, v.railRect.Y+2
	for i := 0; i < 6; i++ {
		a.HandleEvent(tcell.NewEventMouse(rx, ry, tcell.WheelDown, tcell.ModNone))
	}
	if v.railScroll <= 0 {
		t.Fatalf("expected wheel down inside rail to advance railScroll, got %d", v.railScroll)
	}
	a.Draw()
	scrolledTxt := screenText(scr)
	for _, want := range []string{"@helper1", "pi", "acme/m1", "low", "@helper2", "gemini-pro"} {
		if !strings.Contains(scrolledTxt, want) {
			t.Fatalf("expected scrolled rail to reveal %q:\n%s", want, scrolledTxt)
		}
	}
	for i := 0; i < 6; i++ {
		a.HandleEvent(tcell.NewEventMouse(rx, ry, tcell.WheelUp, tcell.ModNone))
	}
	if v.railScroll != 0 {
		t.Fatalf("expected wheel up inside rail to return to 0, got %d", v.railScroll)
	}

	// Drag divider left to widen and right to narrow, clamping at min/max.
	divX, divY := v.railDivider.X, v.railDivider.Y+3
	bounds := v.innerRect
	a.HandleEvent(tcell.NewEventMouse(divX, divY, tcell.Button1, tcell.ModNone))
	a.HandleEvent(tcell.NewEventMouse(bounds.X+bounds.W-40, divY, tcell.Button1, tcell.ModNone))
	a.HandleEvent(tcell.NewEventMouse(bounds.X+bounds.W-40, divY, tcell.ButtonNone, tcell.ModNone))
	a.Draw()
	if v.railRect.W != 40 {
		t.Fatalf("expected dragged rail width 40, got %d", v.railRect.W)
	}
	if !strings.Contains(screenText(scr), "architect") {
		t.Fatalf("expected full role 'architect' visible at width 40:\n%s", screenText(scr))
	}
	// Drag past max clamp.
	divX = v.railDivider.X
	a.HandleEvent(tcell.NewEventMouse(divX, divY, tcell.Button1, tcell.ModNone))
	a.HandleEvent(tcell.NewEventMouse(bounds.X+5, divY, tcell.Button1, tcell.ModNone))
	a.HandleEvent(tcell.NewEventMouse(bounds.X+5, divY, tcell.ButtonNone, tcell.ModNone))
	a.Draw()
	wantMax := groupRailMaxForPane(bounds.W)
	if v.railRect.W != wantMax {
		t.Fatalf("expected rail clamped to max %d, got %d", wantMax, v.railRect.W)
	}
	// Drag past min clamp.
	divX = v.railDivider.X
	a.HandleEvent(tcell.NewEventMouse(divX, divY, tcell.Button1, tcell.ModNone))
	a.HandleEvent(tcell.NewEventMouse(bounds.X+bounds.W-15, divY, tcell.Button1, tcell.ModNone))
	a.HandleEvent(tcell.NewEventMouse(bounds.X+bounds.W-15, divY, tcell.ButtonNone, tcell.ModNone))
	a.Draw()
	if v.railRect.W != groupRailMinWidth {
		t.Fatalf("expected rail clamped to min %d, got %d", groupRailMinWidth, v.railRect.W)
	}
	// Drag past hide threshold collapses sidebar.
	divX = v.railDivider.X
	a.HandleEvent(tcell.NewEventMouse(divX, divY, tcell.Button1, tcell.ModNone))
	a.HandleEvent(tcell.NewEventMouse(bounds.X+bounds.W-4, divY, tcell.Button1, tcell.ModNone))
	a.HandleEvent(tcell.NewEventMouse(bounds.X+bounds.W-4, divY, tcell.ButtonNone, tcell.ModNone))
	a.Draw()
	if v.railOpen || v.railRect.W != 0 {
		t.Fatalf("expected drag past hide threshold to collapse rail: open=%v rect=%+v", v.railOpen, v.railRect)
	}
	// Dragging back from collapsed via scope toggle pill re-opens rail.
	collapsedTxt := screenText(scr)
	if !strings.Contains(collapsedTxt, "Needs approval") {
		t.Fatalf("expected approval alert retained above composer when rail collapsed:\n%s", collapsedTxt)
	}
	clickGroupText(t, a, scr, "Members 5")
	a.Draw()
	if !v.railOpen || v.railRect.W < groupRailMinWidth {
		t.Fatalf("expected scope toggle click to re-open rail: open=%v rect=%+v", v.railOpen, v.railRect)
	}

	// Clicking collapse glyph in rail header hides the rail again.
	a.HandleEvent(tcell.NewEventMouse(v.railRect.X+v.railRect.W-2, v.railRect.Y, tcell.Button1, tcell.ModNone))
	a.HandleEvent(tcell.NewEventMouse(v.railRect.X+v.railRect.W-2, v.railRect.Y, tcell.ButtonNone, tcell.ModNone))
	a.Draw()
	if v.railOpen || v.railRect.W != 0 {
		t.Fatalf("expected header collapse click to hide rail: open=%v rect=%+v", v.railOpen, v.railRect)
	}
}

func TestGroupSidebarManageTabAndReopenOfflineMember(t *testing.T) {
	a, scr, _, _ := newTestApp(t, 150, 22)
	a.sidebarOpen = false
	a.sidebarManual = true
	a.openGroupPane()
	ws := a.mgr.ActiveWorkspace()
	grpPane := ws.ActivePane()
	v := a.groupView(grpPane.ID)
	e, _ := a.mgr.GroupEngine()

	// Smart slash-separated model truncation keeps the model name visible.
	if got := fitMemberModel("magpie/workbuddy-ai/deepseek-v4.1-flash-sg", 26, false); got != "…/deepseek-v4.1-flash-sg" {
		t.Fatalf("unexpected smart model fit: %q", got)
	}
	if got := fitMemberModel("magpie/workbuddy-ai/deepseek-v4.1-flash-sg", 24, true); got != "deepseek-v4.1-flash-sg" {
		t.Fatalf("unexpected ascii tail model fit: %q", got)
	}

	if _, err := e.Store().AddMember(group.Member{
		GroupID:       v.groupID,
		Alias:         "pi",
		AgentID:       "pi",
		Source:        group.SourceSpawned,
		PaneUID:       "pn_offline_pi",
		ModelOverride: "magpie/workbuddy-ai/deepseek-v4.1-flash-sg",
	}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Store().AddMember(group.Member{
		GroupID:         v.groupID,
		Alias:           "helper",
		AgentID:         config.NativeAgentID,
		Source:          group.SourceSpawned,
		PaneUID:         "pn_offline_dodo",
		ReasoningEffort: "high",
	}, false); err != nil {
		t.Fatal(err)
	}

	a.Draw()
	// Both "Members 2" and "Manage" must sit on the exact same header row.
	headerLine := strings.Split(screenText(scr), "\n")[v.railRect.Y]
	if !strings.Contains(headerLine, "Members 2") || !strings.Contains(headerLine, "Manage") {
		t.Fatalf("expected Members 2 and Manage on one header row, got %q", headerLine)
	}
	// Long slash-separated model shows its model tail instead of only provider prefix.
	if !strings.Contains(screenText(scr), "deepseek-v4.1-flash-sg") {
		t.Fatalf("expected model name visible in card:\n%s", screenText(scr))
	}

	// Switch to inline Manage tab without opening a modal.
	clickGroupText(t, a, scr, "Manage")
	a.Draw()
	if a.modal != nil || v.railTab != groupRailTabManage {
		t.Fatalf("expected inline Manage tab, modal=%v tab=%v", a.modal, v.railTab)
	}
	manageTxt := screenText(scr)
	for _, want := range []string{"Filter", "@pi", "@helper", "Offline", "Reopen", "Edit", "Remove"} {
		if !strings.Contains(manageTxt, want) {
			t.Fatalf("missing %q in inline Manage tab:\n%s", want, manageTxt)
		}
	}

	// Focus filter box and filter by reasoning effort.
	clickGroupText(t, a, scr, "Filter")
	for _, r := range "high" {
		a.handleGroupKey(tcell.NewEventKey(tcell.KeyRune, string(r), tcell.ModNone), string(r))
	}
	a.Draw()
	filteredTxt := screenText(scr)
	if !strings.Contains(filteredTxt, "@helper") || strings.Contains(filteredTxt, "deepseek-v4.1-flash-sg") {
		t.Fatalf("expected filter 'high' to keep only @helper:\n%s", filteredTxt)
	}
	// Escape clears filter first, second Escape unfocuses.
	a.handleGroupKey(nil, "escape")
	if len(v.railFilter) != 0 || !v.railFilterFocus {
		t.Fatalf("expected first Esc to clear filter while keeping focus: filter=%q focus=%v", string(v.railFilter), v.railFilterFocus)
	}
	a.handleGroupKey(nil, "escape")
	if v.railFilterFocus {
		t.Fatal("expected second Esc to unfocus filter")
	}

	// Click Reopen on offline @helper -> spawns live pane and focuses it with return link.
	a.Draw()
	// Filter to @helper so the single Reopen button belongs to @helper.
	v.railFilter = []rune("helper")
	a.Draw()
	clickGroupText(t, a, scr, "Reopen")
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		drainPosts(t, a)
		if ws.ActivePane() != grpPane {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if ws.ActivePane() == grpPane || ws.ActivePane().Kind != core.PaneAgent {
		t.Fatalf("expected Reopen to launch and focus @helper pane, got active=%v", ws.ActivePane())
	}
	if a.paneReturn.groupID != v.groupID {
		t.Fatalf("expected paneReturn linked to group %s, got %+v", v.groupID, a.paneReturn)
	}
}

func TestGroupManageKeyboardScroll(t *testing.T) {
	a, scr, _, _ := newTestApp(t, 150, 18)
	a.openGroupPane()
	v := a.groupView(a.mgr.ActiveWorkspace().ActivePane().ID)
	eng, err := a.mgr.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 14; i++ {
		_, err := eng.Store().AddMember(group.Member{GroupID: v.groupID, Alias: fmt.Sprintf("reviewer%d", i), AgentID: "dodo", PaneUID: fmt.Sprintf("pn_%d", i)}, false)
		if err != nil {
			t.Fatal(err)
		}
	}
	a.Draw()
	a.openGroupManage(v)
	a.Draw()
	for i := 0; i < 13; i++ {
		a.handleGroupKey(nil, "down")
		a.Draw()
	}
	if v.railSelected != 13 || !strings.Contains(screenText(scr), "@reviewer13") {
		t.Fatalf("selected=%d scroll=%d, last visible=%v", v.railSelected, v.railScroll, strings.Contains(screenText(scr), "@reviewer13"))
	}
	for i := 0; i < 13; i++ {
		a.handleGroupKey(nil, "up")
		a.Draw()
	}
	if v.railScroll != 0 || v.railSelected != 0 {
		t.Fatalf("failed to return to top: scroll=%d selected=%d", v.railScroll, v.railSelected)
	}
}

func TestGroupNarrowResizeRestoresComposer(t *testing.T) {
	a, scr, mt, _ := newTestApp(t, 150, 22)
	a.openGroupPane()
	ws := a.mgr.ActiveWorkspace()
	p := ws.ActivePane()
	v := a.groupView(p.ID)
	a.Draw()
	a.openGroupManage(v)
	a.Draw()
	mt.SetSize(vt.Coord{X: 40, Y: 22})
	scr.Sync()
	a.Draw()
	a.handlePaste("/", false)
	a.Draw()
	if v.railFilterFocus || v.acRect.H == 0 {
		t.Fatalf("rail=%v filter=%v draft=%s completions=%d rect=%v", v.railRect, v.railFilterFocus, string(v.input), len(v.acItems), v.acRect)
	}
}

func TestGroupManageEnterUsesDisplayedOrder(t *testing.T) {
	a, _, _, _ := newTestApp(t, 150, 30)
	a.openGroupPane()
	p := a.mgr.ActiveWorkspace().ActivePane()
	v := a.groupView(p.ID)
	live, _ := a.mgr.GroupEngine()
	e := group.NewEngine(live.Store(), nil)
	for _, alias := range []string{"alice", "bob"} {
		_, err := e.Store().AddMember(group.Member{GroupID: v.groupID, Alias: alias, AgentID: "dodo", PaneUID: "pn_" + alias}, false)
		if err != nil {
			t.Fatal(err)
		}
	}
	first, err := e.PostMessage(group.PostInput{GroupRef: v.groupID, Body: "@alice first"})
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = e.MarkDispatchStatus(first.Dispatches[0].ID, group.DispatchWorking, "")
	if err != nil {
		t.Fatal(err)
	}
	next, err := e.PostMessage(group.PostInput{GroupRef: v.groupID, Body: "@alice @bob second"})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range next.Dispatches {
		if d.MemberAlias == "bob" {
			_, _, err = e.MarkDispatchStatus(d.ID, group.DispatchWorking, "")
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	v.roundRef = next.Message.Code
	a.Draw()
	a.openGroupManage(v)
	a.Draw()
	if len(v.railRows) != 2 || v.railRows[0].Alias != "bob" {
		t.Fatalf("expected bob first in focused round: %+v", v.railRows)
	}
	shown := v.railRows[v.railSelected].Alias
	a.handleGroupKey(nil, "enter")
	if a.modal == nil {
		t.Fatal("no menu")
	}
	if !strings.Contains(a.modal.Title, shown) {
		t.Fatalf("shown=%s menu=%s", shown, a.modal.Title)
	}
}

func TestGroupIndependentRailState(t *testing.T) {
	a, _, _, _ := newTestApp(t, 150, 30)
	a.openGroupPane()
	id := a.mgr.ActiveWorkspace().ActivePane().ID
	a.cfg.MultiClientMode = "independent"
	a.mirror = newMirrorScreen()
	first := &attachedClient{id: 1, width: 150, height: 30}
	second := &attachedClient{id: 2, width: 150, height: 30}
	a.mirror.clients = []*attachedClient{first, second}
	a.withClientView(first, func() { v := a.groupView(id); v.railWidth = 39; v.railFilter = []rune("alice") })
	a.withClientView(second, func() {
		v := a.groupView(id)
		if v.railWidth == 39 || len(v.railFilter) > 0 {
			t.Fatal("rail settings leaked across clients")
		}
	})
}

func TestGroupCodexPrivilegePicker(t *testing.T) {
	a, _ := newTestGroupApp(t)
	check := func(want string) {
		t.Helper()
		for _, field := range a.formModal.Fields {
			if field.Key == "privilegeMode" {
				if want == "" || field.TextValue() != want || !field.picker || !slices.Equal(field.Options, []string{"full", "workspace-write", "read-only", "default"}) {
					t.Fatalf("expected %q, got %+v", want, field)
				}
				return
			}
		}
		if want != "" {
			t.Fatalf("missing privilege picker, want %s", want)
		}
	}
	a.openGroupAddMemberForm("id", group.AgentCandidate{AgentID: "codex", Kind: "installed_cli"})
	check("full")
	a.editGroupMember(group.Member{AgentID: "codex", Source: group.SourceSpawned, PrivilegeMode: "workspace-write"})
	check("workspace-write")
	a.editGroupMember(group.Member{AgentID: "codex", Source: group.SourceSpawned})
	check("default")
	a.editGroupMember(group.Member{AgentID: "codex", Source: group.SourceSpawned, PrivilegeMode: "legacy-unknown"})
	check("default")
	a.editGroupMember(group.Member{AgentID: "codex", Source: group.SourceAttached})
	check("")
	a.openGroupAddMemberForm("id", group.AgentCandidate{AgentID: "codex", Kind: "running_pane"})
	check("")
}

func TestGroupReplyToSpecificMessageAndTranscript(t *testing.T) {
	a, m := newTestGroupApp(t)
	g, err := m.EnsureDefaultGroup()
	if err != nil {
		t.Fatal(err)
	}
	e, err := m.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}
	root, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: "root question"})
	if err != nil {
		t.Fatal(err)
	}
	answer, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: "**First answer**", SenderType: group.SenderAgent, SenderAlias: "alice", ReplyToRef: root.Message.Code})
	if err != nil {
		t.Fatal(err)
	}
	v := newGroupPaneView()
	v.bind(g.ID)
	a.openGroupMessageMenu(v, core.Rect{}, answer.Message)
	a.modal.Items[1].Action()
	if v.roundRef != answer.Message.Code || string(v.input) != "@alice " {
		t.Fatal(v.roundRef, string(v.input))
	}
	v.input = append(v.input, []rune("why?")...)
	v.round = nil
	a.submitGroupInput(nil, nil, v)
	if v.roundRef != root.Message.Code {
		t.Fatalf("expected roundRef reset to root %s when v.round was nil, got %s", root.Message.Code, v.roundRef)
	}
	r, err := e.Store().Round(g.ID, root.Message.Code)
	if err != nil || len(r.Messages) != 3 || r.Messages[2].ReplyToCode != answer.Message.Code {
		t.Fatal(r, err)
	}
	v.logRect = core.Rect{W: 80}
	a.drawGroupTimeline(v, g, r.Messages, nil)
	human := v.rendered[root.Message.Code]
	reply := v.rendered[answer.Message.Code]
	if len(human) == 0 || !human[0].fill || len(reply) == 0 || len(reply[0].runs) == 0 {
		t.Fatal(human, reply)
	}
}

func TestGroupDiscussPreview(t *testing.T) {
	a, _ := newTestGroupApp(t)
	a.focus = FocusGroupInput
	members := []group.Member{
		{Alias: "alice", AgentID: "codex"},
		{Alias: "bob", AgentID: "claude"},
	}
	g := group.Group{Policy: group.DefaultPolicy()}
	v := newGroupPaneView()

	v.input = []rune("/discuss\n@alice @bob compare")
	if got, _ := a.groupPreview(v, g, members, 80); !strings.HasPrefix(got, "Discuss  @alice ") || !strings.Contains(got, "@bob") {
		t.Fatalf("unexpected newline discuss preview: %q", got)
	}

	v.input = []rune("/discuss @alice @bob @typo compare")
	if got, _ := a.groupPreview(v, g, members, 80); got != "Unknown @typo" {
		t.Fatalf("unexpected unknown mention preview: %q", got)
	}

	ind := g
	ind.Policy.DispatchMode = group.DispatchModeIndependent
	v.input = []rune("/discuss @alice @bob compare")
	if got, _ := a.groupPreview(v, ind, members, 80); got != "Discussions require a parallel or sequential group" {
		t.Fatalf("unexpected independent group discuss preview: %q", got)
	}
}

func TestGroupComposerMatchesDodoFeatures(t *testing.T) {
	a, _, _, _ := newTestApp(t, 120, 34)
	a.openGroupPane()
	ws := a.currentView().WS
	p := a.currentPane()
	v := a.groupView(p.ID)
	a.focus = FocusGroupInput
	a.Draw()
	if v.inputAreaRect.H != 3 {
		t.Fatalf("expected empty group composer height 3 (1+2 padding), got %d", v.inputAreaRect.H)
	}

	// Undo/Redo & word delete.
	a.handleGroupKey(tcell.NewEventKey(tcell.KeyRune, "h", tcell.ModNone), "h")
	a.handleGroupKey(tcell.NewEventKey(tcell.KeyRune, "e", tcell.ModNone), "e")
	a.handleGroupKey(tcell.NewEventKey(tcell.KeyRune, " ", tcell.ModNone), " ")
	a.handleGroupKey(tcell.NewEventKey(tcell.KeyRune, "w", tcell.ModNone), "w")
	a.handleGroupKey(tcell.NewEventKey(tcell.KeyCtrlW, "", tcell.ModCtrl), "ctrl+w")
	if string(v.input) != "he " {
		t.Fatalf("expected ctrl+w to delete word, got %q", string(v.input))
	}
	a.handleGroupKey(tcell.NewEventKey(tcell.KeyCtrlZ, "", tcell.ModCtrl), "ctrl+z")
	if string(v.input) != "he w" {
		t.Fatalf("expected ctrl+z to undo word delete, got %q", string(v.input))
	}
	a.handleGroupKey(tcell.NewEventKey(tcell.KeyCtrlY, "", tcell.ModCtrl), "ctrl+y")
	if string(v.input) != "he " {
		t.Fatalf("expected ctrl+y to redo word delete, got %q", string(v.input))
	}

	// Collapsed long paste expands on submit and persists to history search.
	v.clearDraft()
	longPaste := "line1\nline2\nline3\nline4\nline5\nline6\nfinal-line"
	a.handlePaste(longPaste, false)
	if len(v.pastedChunks) != 1 || !strings.Contains(string(v.input), "[Pasted text #1 +6 lines]") {
		t.Fatalf("expected collapsed paste token, got input=%q chunks=%+v", string(v.input), v.pastedChunks)
	}
	a.submitGroupInput(ws, p, v)
	eng, _ := a.mgr.GroupEngine()
	msgs, _ := eng.Store().ListMessages(v.groupID, 0, 10)
	if len(msgs) != 1 || msgs[0].Body != longPaste {
		t.Fatalf("expected submitted message to expand paste token, got %+v", msgs)
	}

	// Visual-line Up/Down inside multi-line input before cycling history.
	v.input = []rune("first\nsecond")
	v.cursor = len(v.input)
	a.handleGroupKey(tcell.NewEventKey(tcell.KeyUp, "", tcell.ModNone), "up")
	if v.cursor != 5 || v.histIdx != -1 {
		t.Fatalf("expected Up to move within multiline draft, got cursor=%d histIdx=%d", v.cursor, v.histIdx)
	}
	a.handleGroupKey(tcell.NewEventKey(tcell.KeyDown, "", tcell.ModNone), "down")
	if v.cursor != len(v.input) {
		t.Fatalf("expected Down to return to second line, got cursor=%d", v.cursor)
	}

	// Ctrl+R reverse history search finds submitted message.
	v.clearDraft()
	a.handleGroupKey(tcell.NewEventKey(tcell.KeyCtrlR, "", tcell.ModCtrl), "ctrl+r")
	if !v.histSearchActive || len(v.histSearchHits) == 0 {
		t.Fatalf("expected ctrl+r history search active with hits, got active=%v hits=%d", v.histSearchActive, len(v.histSearchHits))
	}
	a.handleGroupKey(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone), "enter")
	if v.histSearchActive || string(v.input) != longPaste {
		t.Fatalf("expected history search accept to restore %q, got active=%v input=%q", longPaste, v.histSearchActive, string(v.input))
	}

	// activePaneClaimsInlineCtrlP protects Ctrl+P while group history search is open.
	a.handleGroupKey(tcell.NewEventKey(tcell.KeyCtrlR, "", tcell.ModCtrl), "ctrl+r")
	if !a.activePaneClaimsInlineCtrlP() {
		t.Fatal("expected activePaneClaimsInlineCtrlP() true while group Ctrl+R search is active")
	}
	a.handleGroupKey(tcell.NewEventKey(tcell.KeyEscape, "", tcell.ModNone), "escape")

	// Failed submit (/discuss @onlyone) restores draft and does not pollute history;
	// successful submit clears undoStack and deduplicates consecutive history entries.
	v.clearDraft()
	v.undoStack = nil
	histBefore := len(v.history)
	v.input = []rune("/discuss @onlyone")
	v.cursor = len(v.input)
	v.recordUndo(editKindOther)
	a.submitGroupInput(ws, p, v)
	if string(v.input) != "/discuss @onlyone" || len(v.history) != histBefore {
		t.Fatalf("expected failed /discuss to restore draft without recording history: input=%q hist=%d want=%d", string(v.input), len(v.history), histBefore)
	}
	v.input = []rune("same msg")
	v.cursor = len(v.input)
	v.recordUndo(editKindOther)
	a.submitGroupInput(ws, p, v)
	if len(v.undoStack) != 0 {
		t.Fatalf("expected undoStack cleared after successful submit, got %d", len(v.undoStack))
	}
	histAfter1 := len(v.history)
	v.input = []rune("same msg")
	v.cursor = len(v.input)
	a.submitGroupInput(ws, p, v)
	if len(v.history) != histAfter1 {
		t.Fatalf("expected duplicate consecutive history entry skipped: got %d want %d", len(v.history), histAfter1)
	}

	// Autocomplete populates fuzzy match indices and accept is undoable via Ctrl+Z.
	v.input = []rune("/dis")
	v.cursor = len(v.input)
	a.updateGroupAutocomplete(ws, p, v)
	if v.acMode != "/" || len(v.acItems) == 0 || len(v.acItems[0].matches) == 0 {
		t.Fatalf("expected slash autocomplete matches populated, got mode=%q items=%+v", v.acMode, v.acItems)
	}
	a.acceptGroupAutocomplete(v)
	if !strings.HasPrefix(string(v.input), "/discuss ") {
		t.Fatalf("expected accepted autocomplete '/discuss ', got %q", string(v.input))
	}
	if !v.undo() || string(v.input) != "/dis" {
		t.Fatalf("expected Ctrl+Z after acceptGroupAutocomplete to restore '/dis', got %q", string(v.input))
	}

	// Switching groups via bind clears transient popovers (Ctrl+R search / paste preview).
	origGID := v.groupID
	v.histSearchActive = true
	v.pastePreviewID = 1
	v.bind("grp_other")
	if v.histSearchActive || v.pastePreviewID != 0 {
		t.Fatal("expected bind to clear transient popovers on target group")
	}
	v.bind(origGID)
	if v.histSearchActive || v.pastePreviewID != 0 {
		t.Fatal("expected bind back to clear saved transient popovers")
	}
}
