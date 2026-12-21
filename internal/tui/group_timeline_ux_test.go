package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"dodo/internal/core"
	"dodo/internal/group"
)

func TestGroupTimelinePaginationAndAnchorStability(t *testing.T) {
	a, scr, _, _ := newTestApp(t, 120, 26)
	a.openGroupPane()
	p := a.mgr.ActiveWorkspace().ActivePane()
	v := a.groupView(p.ID)
	e, err := a.mgr.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}

	// Seed 140 messages (> 120 default window).
	for i := 1; i <= 140; i++ {
		if _, err := e.PostMessage(group.PostInput{
			GroupRef:    v.groupID,
			SenderType:  group.SenderHuman,
			SenderAlias: "human",
			Body:        fmt.Sprintf("history-item-%03d", i),
		}); err != nil {
			t.Fatal(err)
		}
	}

	// Scroll to top of default 120-message window.
	a.Draw()
	if !v.hasMoreHistory || v.lastEarliestSeq != 21 {
		t.Fatalf("expected hasMoreHistory=true earliest=21, got hasMore=%v earliest=%d", v.hasMoreHistory, v.lastEarliestSeq)
	}
	v.scrollLines = v.lastTotal - v.lastViewH
	a.Draw()
	txt := screenText(scr)
	if !strings.Contains(txt, "Load earlier messages...") {
		t.Fatalf("expected load earlier banner at top of timeline:\n%s", txt)
	}
	if strings.Contains(txt, "history-item-001") {
		t.Fatalf("expected earliest messages not yet loaded:\n%s", txt)
	}

	// Click the load earlier row and verify anchor stability (item 21 remains visible).
	clickGroupText(t, a, scr, "Load earlier messages...")
	a.Draw()
	if v.hasMoreHistory || v.lastEarliestSeq != 1 || v.historyFromSeq != 1 {
		t.Fatalf("expected full history loaded, got hasMore=%v earliest=%d from=%d", v.hasMoreHistory, v.lastEarliestSeq, v.historyFromSeq)
	}
	afterTxt := screenText(scr)
	if !strings.Contains(afterTxt, "history-item-021") {
		t.Fatalf("expected anchor message history-item-021 to stay visible after loading earlier messages:\n%s", afterTxt)
	}

	// Switching groups preserves historyFromSeq per group.
	g2, err := e.Store().CreateGroup("other", "", 1, group.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	origID := v.groupID
	v.bind(g2.ID)
	if v.historyFromSeq != 0 {
		t.Fatalf("expected fresh pagination state in second group, got %d", v.historyFromSeq)
	}
	v.bind(origID)
	if v.historyFromSeq != 1 {
		t.Fatalf("expected restored historyFromSeq=1, got %d", v.historyFromSeq)
	}
}

func TestGroupSearchSlashCommandAndBrowseShortcut(t *testing.T) {
	a, _, _, _ := newTestApp(t, 120, 26)
	a.openGroupPane()
	ws := a.mgr.ActiveWorkspace()
	p := ws.ActivePane()
	v := a.groupView(p.ID)
	e, err := a.mgr.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}

	r1, err := e.PostMessage(group.PostInput{GroupRef: v.groupID, SenderType: group.SenderHuman, Body: "alpha needle 100%"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.PostMessage(group.PostInput{GroupRef: v.groupID, SenderType: group.SenderHuman, Body: "beta haystack 1000"}); err != nil {
		t.Fatal(err)
	}

	// Autocomplete /search and press Enter.
	v.input = []rune("/search")
	v.cursor = len(v.input)
	a.updateGroupAutocomplete(ws, p, v)
	if v.acMode != "/" || len(v.acItems) != 1 || strings.TrimSpace(v.acItems[0].label) != "/search" {
		t.Fatalf("expected /search autocomplete item, got mode=%q items=%+v", v.acMode, v.acItems)
	}
	a.handleGroupKey(nil, "enter")
	if a.modal == nil || !strings.Contains(a.modal.Title, "Search") {
		t.Fatalf("expected search modal, got %+v", a.modal)
	}

	// Live query filters with escaped '%' (must not match '1000').
	a.modal.Input = "100%"
	a.modal.OnInputChange("100%")
	a.modal.refilter()
	if len(a.modal.Visible) != 1 || !strings.Contains(a.modal.Visible[0].Label, "alpha needle") {
		t.Fatalf("expected single match for literal 100%%, got %+v", a.modal.Visible)
	}
	a.modal.Visible[0].Action()
	if v.roundRef != r1.Message.Code {
		t.Fatalf("expected roundRef %s, got %s", r1.Message.Code, v.roundRef)
	}

	// '/' shortcut in FocusGroupLog opens the search modal.
	a.dismissAllModals()
	a.focus = FocusGroupLog
	a.handleGroupKey(nil, "/")
	if a.modal == nil || !strings.Contains(a.modal.Title, "Search") {
		t.Fatalf("expected search modal from '/' shortcut, got %+v", a.modal)
	}
}

func TestGroupMessageHeaderMenuActions(t *testing.T) {
	a, scr, _, _ := newTestApp(t, 120, 26)
	a.openGroupPane()
	p := a.mgr.ActiveWorkspace().ActivePane()
	v := a.groupView(p.ID)
	e, err := a.mgr.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}

	r1, err := e.PostMessage(group.PostInput{GroupRef: v.groupID, SenderType: group.SenderHuman, Body: "first **markdown** body"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.PostMessage(group.PostInput{GroupRef: v.groupID, SenderType: group.SenderHuman, Body: "second round"}); err != nil {
		t.Fatal(err)
	}

	a.Draw()
	// Right-click on the "#1" metadata in the message header opens menu.
	clickGroupText(t, a, scr, "#1")
	if a.modal == nil || !a.modal.Dropdown {
		t.Fatalf("expected dropdown message menu, got %+v", a.modal)
	}
	if len(a.modal.Items) != 3 {
		t.Fatalf("expected 3 message actions, got %+v", a.modal.Items)
	}

	// 1. Copy message copies raw Markdown and shows toast.
	a.modal.Items[2].Action()
	if got := a.clip.Internal(); got != r1.Message.Body {
		t.Fatalf("expected copied raw markdown %q, got %q", r1.Message.Body, got)
	}
	if !strings.Contains(a.toast, "message #1") {
		t.Fatalf("expected copy toast mentioning message #1, got %q", a.toast)
	}

	// 2. Focus round #1 focuses without forcing input.
	a.focus = FocusGroupLog
	a.modal.Items[0].Action()
	if v.roundRef != r1.Message.Code || a.focus != FocusGroupLog {
		t.Fatalf("expected Focus round #1 to set roundRef=%s and keep FocusGroupLog, got roundRef=%s focus=%v", r1.Message.Code, v.roundRef, a.focus)
	}

	// 3. Reply to #1 focuses round and switches focus to FocusGroupInput.
	v.roundRef = ""
	a.focus = FocusGroupLog
	a.modal.Items[1].Action()
	if v.roundRef != r1.Message.Code || a.focus != FocusGroupInput {
		t.Fatalf("expected Reply to #1 to set roundRef=%s and FocusGroupInput, got roundRef=%s focus=%v", r1.Message.Code, v.roundRef, a.focus)
	}
}

func TestGroupLiveActivityAndRoundElapsedDisplay(t *testing.T) {
	a, scr, _, _ := newTestApp(t, 120, 26)
	a.openGroupPane()
	p := a.mgr.ActiveWorkspace().ActivePane()
	v := a.groupView(p.ID)
	e, err := a.mgr.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}

	// Round with a finished dispatch and a decision.
	start := time.Now().Add(-15 * time.Second)
	r1, err := e.PostMessage(group.PostInput{GroupRef: v.groupID, SenderType: group.SenderHuman, Body: "review diff"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.PostMessage(group.PostInput{GroupRef: v.groupID, ReplyToRef: r1.Message.Code, SenderType: group.SenderHuman, Intent: "decision", Body: "ship it"}); err != nil {
		t.Fatal(err)
	}
	round := &group.Round{
		Root: r1.Message.GroupSeq,
		Messages: []group.Message{
			{GroupSeq: 1, Code: r1.Message.Code, CreatedAt: start},
		},
		Dispatches: []group.Dispatch{
			{Status: group.DispatchReplied, FinishedAt: start.Add(12 * time.Second)},
		},
		Budget:  12,
		Replied: 1,
	}
	if d := roundElapsedDuration(round, time.Now()); d != 12*time.Second {
		t.Fatalf("expected roundElapsedDuration=12s, got %v", d)
	}

	// Narrow activity strip shows live tool and elapsed time.
	v.round = round
	v.decisionCount = 1
	rows := []groupMemberRow{
		{
			Member:  group.Member{ID: "m1", Alias: "dodo", AgentID: "dodo", Status: group.DispatchWorking, Tool: "read_file", InputTokens: 1200, OutputTokens: 300},
			started: time.Now().Add(-5 * time.Second),
		},
	}
	a.drawGroupScope(core.Rect{X: 0, Y: 0, W: 100, H: 1}, v, group.Group{Name: "general", Policy: group.DefaultPolicy()}, rows, core.Rect{}, 100)
	a.drawGroupActivity(core.Rect{X: 0, Y: 1, W: 80, H: 1}, v.groupID, rows)
	a.drawGroupMemberCard(0, 2, 30, 28, 3, 2, 5, v.groupID, rows[0])
	scr.Show()
	txt := screenText(scr)
	if !strings.Contains(txt, "12s") || !strings.Contains(txt, "Decisions 1") {
		t.Fatalf("expected scope bar to show round duration 12s and Decisions 1:\n%s", txt)
	}
	if !strings.Contains(txt, "@dodo read_file") || !strings.Contains(txt, "s") {
		t.Fatalf("expected activity bar to show live tool and elapsed:\n%s", txt)
	}
	if !strings.Contains(txt, "1.5k tok") {
		t.Fatalf("expected member card to show compact token summary:\n%s", txt)
	}
}

func TestGroupTimelineClearRecoveryCacheRetentionTopAnchorAndArchiveShow(t *testing.T) {
	a, scr, _, _ := newTestApp(t, 120, 26)
	a.openGroupPane()
	p := a.mgr.ActiveWorkspace().ActivePane()
	v := a.groupView(p.ID)
	e, err := a.mgr.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}

	// Seed 260 messages (> 240 old cache wipe ceiling).
	for i := 1; i <= 260; i++ {
		if _, err := e.PostMessage(group.PostInput{
			GroupRef:    v.groupID,
			SenderType:  group.SenderHuman,
			SenderAlias: "human",
			Body:        fmt.Sprintf("msg-%03d", i),
		}); err != nil {
			t.Fatal(err)
		}
	}

	// Pin top "Load earlier messages..." banner and ensure a new reply keeps it pinned.
	a.Draw()
	v.scrollLines = max(0, v.lastTotal-v.lastViewH)
	a.Draw()
	if !strings.Contains(screenText(scr), "Load earlier messages...") {
		t.Fatalf("expected top banner before new message:\n%s", screenText(scr))
	}
	if _, err := e.PostMessage(group.PostInput{
		GroupRef:    v.groupID,
		SenderType:  group.SenderHuman,
		SenderAlias: "human",
		Body:        "new-reply-261",
	}); err != nil {
		t.Fatal(err)
	}
	a.Draw()
	if !strings.Contains(screenText(scr), "Load earlier messages...") {
		t.Fatalf("expected top banner to stay pinned after new message:\n%s", screenText(scr))
	}

	// Load all 261 messages (> 240) and confirm render cache is NOT wiped on consecutive draws.
	v.historyFromSeq = 1
	a.Draw()
	firstCacheLen := len(v.rendered)
	if firstCacheLen < 250 {
		t.Fatalf("expected render cache >= 250 entries, got %d", firstCacheLen)
	}
	a.Draw()
	if len(v.rendered) != firstCacheLen {
		t.Fatalf("expected render cache retained across draws, got %d -> %d", firstCacheLen, len(v.rendered))
	}

	// External clear resets group_seq to 1; new message #1 must be shown instead of hidden.
	if err := e.Store().ClearMessages(v.groupID); err != nil {
		t.Fatal(err)
	}
	v.historyFromSeq = 120
	if _, err := e.PostMessage(group.PostInput{
		GroupRef:    v.groupID,
		SenderType:  group.SenderHuman,
		SenderAlias: "human",
		Body:        "AFTER_EXTERNAL_CLEAR_MSG",
	}); err != nil {
		t.Fatal(err)
	}
	v.scrollLines = 0
	a.Draw()
	if v.historyFromSeq != 0 {
		t.Fatalf("expected stale historyFromSeq reset to 0 after clear, got %d", v.historyFromSeq)
	}
	if !strings.Contains(screenText(scr), "AFTER_EXTERNAL_CLEAR_MSG") {
		t.Fatalf("expected message after external clear to be visible:\n%s", screenText(scr))
	}

	// /archive show must keep archived groups visible when already enabled.
	a.showArchivedGroups = true
	a.handleGroupSlashCmd(p, v, "/archive", "show")
	if !a.showArchivedGroups {
		t.Fatal("expected /archive show to keep showArchivedGroups=true")
	}
	a.closeModalOrBack()

	// Timeline cache tracks Store.Version() and refreshes on mutation.
	v1 := v.cacheVersion
	if !v.cacheValid || v1 != e.Store().Version() {
		t.Fatalf("expected valid cache at version %d, got valid=%v ver=%d", e.Store().Version(), v.cacheValid, v1)
	}
	if _, err := e.PostMessage(group.PostInput{GroupRef: v.groupID, SenderType: group.SenderHuman, SenderAlias: "human", Body: "CACHE_REFRESH_MSG"}); err != nil {
		t.Fatal(err)
	}
	if e.Store().Version() == v1 {
		t.Fatal("expected Store.Version() to increment after PostMessage")
	}
	a.Draw()
	if v.cacheVersion != e.Store().Version() || !strings.Contains(screenText(scr), "CACHE_REFRESH_MSG") {
		t.Fatalf("expected cache refresh and new message visible:\n%s", screenText(scr))
	}
}
