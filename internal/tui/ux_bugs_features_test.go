package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/inbox"
	"github.com/gdamore/tcell/v3"
)

func TestAgentTranscriptDragAutoScrollAndScrollbarDrag(t *testing.T) {
	app, _, _, _ := newTestApp(t, 120, 32)
	ws := app.mgr.ActiveWorkspace()
	p := ws.ActivePane()
	v := app.agentView(p.ID)

	// Populate enough transcript lines to overflow viewport substantially.
	var sb strings.Builder
	for i := 1; i <= 50; i++ {
		fmt.Fprintf(&sb, "Transcript line number %02d with selectable content\n", i)
	}
	p.Agent.AppendSystem(sb.String())
	app.Draw()

	if len(v.transcriptLines) <= v.transcriptRect.H {
		t.Fatalf("expected overflowing transcript, got %d lines in %d height", len(v.transcriptLines), v.transcriptRect.H)
	}

	// 1. Drag scrollbar thumb to top -> scrolls up to top of transcript.
	sbX := v.transcriptRect.X + v.transcriptRect.W
	sbTopY := v.transcriptRect.Y
	app.HandleEvent(tcell.NewEventMouse(sbX, sbTopY, tcell.Button1, tcell.ModNone))
	app.HandleEvent(tcell.NewEventMouse(sbX, sbTopY, tcell.ButtonNone, tcell.ModNone))
	app.Draw()
	if v.scrollLines == 0 {
		t.Fatalf("expected clicking/dragging scrollbar top to scroll up, got scrollLines=%d", v.scrollLines)
	}
	scrolledTop := v.scrollLines

	// 2. Drag selection starting near top of transcript and dragging past bottom edge -> auto-scrolls downward!
	startY := v.transcriptRect.Y + 1
	belowY := v.transcriptRect.Y + v.transcriptRect.H + 2
	app.HandleEvent(tcell.NewEventMouse(v.transcriptRect.X+2, startY, tcell.Button1, tcell.ModNone))
	app.HandleEvent(tcell.NewEventMouse(v.transcriptRect.X+20, belowY, tcell.Button1, tcell.ModNone))
	if !app.sel.dragging || !app.sel.logical {
		t.Fatalf("expected active logical transcript drag selection, got %+v", app.sel)
	}
	if v.scrollLines >= scrolledTop {
		t.Fatalf("expected dragging past bottom edge to scroll downward (decrease scrollLines from %d), got %d", scrolledTop, v.scrollLines)
	}
	if !app.hasEdgeAutoScroll() {
		t.Fatal("expected hasEdgeAutoScroll=true while pointer is held below transcript")
	}
	beforeTick := v.scrollLines
	if !app.tickDragAutoScroll() || v.scrollLines >= beforeTick {
		t.Fatalf("expected tickDragAutoScroll to continue scrolling down from %d, got %d", beforeTick, v.scrollLines)
	}

	// Release copies the multi-line selection including lines scrolled across.
	app.HandleEvent(tcell.NewEventMouse(v.transcriptRect.X+20, belowY, tcell.ButtonNone, tcell.ModNone))
	copied := app.clip.Internal()
	if !strings.Contains(copied, "Transcript line number") || strings.Count(copied, "\n") < 5 {
		t.Fatalf("expected multi-line transcript text copied across scroll, got %q", copied)
	}
}

func TestAgentComposerMouseWheelAndScrollbarScroll(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 120, 32)
	ws := app.mgr.ActiveWorkspace()
	p := ws.ActivePane()
	v := app.agentView(p.ID)

	app.Draw()
	if v.inputAreaRect.H != 3 {
		t.Fatalf("empty composer height %d", v.inputAreaRect.H)
	}
	inputBottom := v.inputAreaRect.Y + v.inputAreaRect.H
	for _, tc := range []struct {
		text   string
		height int
	}{
		{"one\ntwo", 4},
		{strings.Repeat("x", v.composerWidth+1), 4},
		{"one\ntwo\nthree", 5},
		{strings.Repeat("line\n", 9) + "ten", 12},
		{"one", 3},
	} {
		v.input = []rune(tc.text)
		v.cursor = len(v.input)
		app.Draw()
		if v.inputAreaRect.H != tc.height {
			t.Fatalf("composer height for %q = %d, want %d", tc.text, v.inputAreaRect.H, tc.height)
		}
	}
	var lines []string
	for i := 1; i <= 20; i++ {
		lines = append(lines, fmt.Sprintf("composer-line-%02d", i))
	}
	v.input = []rune(strings.Join(lines, "\n"))
	v.cursor = len(v.input)
	app.Draw()

	if v.inputAreaRect.H != 17 || v.inputAreaRect.Y+v.inputAreaRect.H != inputBottom {
		t.Fatalf("unexpected composer bounds: %+v, want height 17 and bottom %d", v.inputAreaRect, inputBottom)
	}
	rows := strings.Split(screenText(scr), "\n")
	y := v.inputAreaRect.Y + 1
	for i, line := range lines[len(lines)-15:] {
		if !strings.Contains(rows[y+i], line) {
			t.Fatalf("missing %q in %q", line, rows[y+i])
		}
	}
	if strings.Contains(rows[y-1]+rows[y+15], "composer-line-") {
		t.Fatal("composer text spilled into padding")
	}
	if v.inputScroll != len(lines)-15 {
		t.Fatalf("expected composer scrolled to bottom for 20 lines, got inputScroll=%d", v.inputScroll)
	}
	origTranscriptScroll := v.scrollLines
	origInputScroll := v.inputScroll

	// Wheel up inside composer input area scrolls composer, NOT transcript.
	cx := v.inputAreaRect.X + 4
	cy := v.inputAreaRect.Y + 1
	app.HandleEvent(tcell.NewEventMouse(cx, cy, tcell.WheelUp, tcell.ModNone))
	app.HandleEvent(tcell.NewEventMouse(cx, cy, tcell.WheelUp, tcell.ModNone))
	app.Draw()
	if v.inputScroll >= origInputScroll {
		t.Fatalf("expected wheel up over composer to scroll up from %d, got %d", origInputScroll, v.inputScroll)
	}
	if v.scrollLines != origTranscriptScroll {
		t.Fatalf("expected transcript scroll unchanged (%d), got %d", origTranscriptScroll, v.scrollLines)
	}

	// Drag composer scrollbar to top.
	sbX := v.inputAreaRect.X + v.inputAreaRect.W - 1
	app.HandleEvent(tcell.NewEventMouse(sbX, v.inputAreaRect.Y, tcell.Button1, tcell.ModNone))
	app.HandleEvent(tcell.NewEventMouse(sbX, v.inputAreaRect.Y, tcell.ButtonNone, tcell.ModNone))
	app.Draw()
	if v.inputScroll != 0 {
		t.Fatalf("expected dragging composer scrollbar to top to set inputScroll=0, got %d", v.inputScroll)
	}

	// Typing snaps composer viewport back to cursor at bottom.
	app.focus = FocusAgentInput
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "!", tcell.ModNone))
	app.Draw()
	if v.inputScroll == 0 {
		t.Fatalf("expected typing at end to snap composer back to cursor, got inputScroll=0")
	}
}

func TestCollapsedLongPastePopoverCloseRemoveAndSubmitExpand(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 120, 36)
	ws := app.mgr.ActiveWorkspace()
	p := ws.ActivePane()
	v := app.agentView(p.ID)
	app.focus = FocusAgentInput

	var lines []string
	for i := 1; i <= 14; i++ {
		lines = append(lines, fmt.Sprintf("pasted-payload-line-%02d", i))
	}
	longPaste := strings.Join(lines, "\n")
	sendPasteSequence(app, longPaste)
	app.Draw()

	wantToken := "[Pasted text #1 +13 lines]"
	if got := string(v.input); got != wantToken {
		t.Fatalf("expected collapsed paste token %q, got %q", wantToken, got)
	}
	// Right after pasting, cursor sits at end of token so popover is not obtrusively open yet.
	if v.pastePreviewRect.H != 0 {
		t.Fatalf("expected popover closed immediately after paste, got rect %+v", v.pastePreviewRect)
	}

	// Moving cursor onto the token opens upward preview popover above composer.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyLeft, "", tcell.ModNone))
	app.Draw()
	if v.pastePreviewRect.H == 0 || v.pastePreviewRect.Y >= v.composerRect.Y {
		t.Fatalf("expected upward paste preview popover above composer (compY=%d), got %+v", v.composerRect.Y, v.pastePreviewRect)
	}
	txt := screenText(scr)
	if !strings.Contains(txt, "pasted-payload-line-01") {
		t.Fatalf("expected popover to display pasted content, screen:\n%s", txt)
	}

	// Pressing Escape closes the preview popover without removing the pasted token.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEscape, "", tcell.ModNone))
	app.Draw()
	if v.pastePreviewRect.H != 0 {
		t.Fatalf("expected Escape to dismiss paste preview popover, got %+v", v.pastePreviewRect)
	}
	if string(v.input) != wantToken {
		t.Fatalf("expected Escape to keep collapsed token, got %q", string(v.input))
	}

	// Backspace on the token removes it atomically.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyBackspace2, "", tcell.ModNone))
	app.Draw()
	if len(v.input) != 0 || len(v.pastedChunks) != 0 {
		t.Fatalf("expected atomic deletion of collapsed token, got input=%q chunks=%d", string(v.input), len(v.pastedChunks))
	}

	// Paste again and verify expandPastedTokens returns the full original content.
	sendPasteSequence(app, longPaste)
	expanded := v.expandPastedTokens(string(v.input))
	if expanded != longPaste {
		t.Fatalf("expected expanded paste to match original (%d bytes), got (%d bytes)", len(longPaste), len(expanded))
	}
}

func TestCloseConfirmationOnlyWhenRunning(t *testing.T) {
	app, _, _, _ := newTestApp(t, 120, 36)
	termPane := app.mgr.NewWorkspaceTabWithKind(core.PaneTerminal)
	if termPane == nil {
		t.Fatal("expected terminal tab")
	}
	wsID, tabID := app.mgr.ActiveWorkspaceTabID()

	// Closing an idle terminal tab must NOT prompt.
	app.closeWorkspaceTab(wsID, tabID)
	if app.modal != nil {
		t.Fatalf("expected idle terminal tab to close without prompt, got modal %q", app.modal.Title)
	}

	// Open another terminal tab and mark it running -> closing MUST prompt.
	runningPane := app.mgr.NewWorkspaceTabWithKind(core.PaneTerminal)
	runningPane.SetExternalAgent(&core.ExternalAgentStatus{
		Agent:     "claude",
		State:     "running",
		UpdatedAt: time.Now(),
	})
	wsID, tabID = app.mgr.ActiveWorkspaceTabID()
	app.closeWorkspaceTab(wsID, tabID)
	if app.modal == nil || !app.modal.Confirm || app.modal.Title != "Close Tab?" {
		t.Fatalf("expected Close Tab? confirmation modal for running tab, got %+v", app.modal)
	}
}

func TestSidebarShowPanesAndDetectedAgentRenderingAndTabRename(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 140, 40)
	termPane := app.mgr.FocusKind(core.PaneTerminal)
	termPane.SetDetectedAgent(&core.DetectedTerminalAgent{
		Agent:         "grok",
		AgentName:     "Grok",
		Foreground:    "grok",
		Running:       true,
		CommandActive: true,
		UpdatedAt:     time.Now(),
	})
	app.Draw()

	// Even with SidebarShowPanes=false, detected agent appears in the left sidebar,
	// while running status requires an explicit hook (ExternalAgentStatus).
	out := screenText(scr)
	if !strings.Contains(out, "Grok") {
		t.Fatalf("expected detected agent Grok in sidebar, got:\n%s", out)
	}

	// Toggle sidebar panes on -> entries include individual panes under workspace.
	app.toggleSidebarShowPanes()
	app.Draw()
	if !app.cfg.SidebarShowPanes {
		t.Fatal("expected SidebarShowPanes=true after toggle")
	}
	entries := app.sidebarEntries()
	foundUnhooked := false
	for _, e := range entries {
		if e.isPane && e.paneID == termPane.ID && e.pane.AgentName == "Grok" && !e.pane.Running && e.pane.State == "" {
			foundUnhooked = true
			break
		}
	}
	if !foundUnhooked {
		t.Fatalf("expected unhooked Grok pane entry with Running=false State=\"\" in sidebarEntries, got %+v", entries)
	}

	// Reporting running via hook marks the pane entry Running=true cleanly.
	termPane.SetExternalAgent(&core.ExternalAgentStatus{
		Agent:     "grok",
		State:     "running",
		Tool:      "Bash",
		UpdatedAt: time.Now(),
	})
	app.Draw()
	entries = app.sidebarEntries()
	foundHooked := false
	for _, e := range entries {
		if e.isPane && e.paneID == termPane.ID && e.pane.AgentName == "Grok" && e.pane.Running && e.pane.State == "running" {
			foundHooked = true
			break
		}
	}
	if !foundHooked {
		t.Fatalf("expected hooked Grok pane entry with Running=true in sidebarEntries, got %+v", entries)
	}

	// Rename active tab via modal: pre-filled with select-all; typing replaces cleanly.
	app.openRenameTabModal()
	if app.modal == nil || app.modal.Title != "Rename Tab" {
		t.Fatalf("expected Rename Tab modal, got %+v", app.modal)
	}
	for _, r := range "Backend" {
		key(app, string(r))
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	_, tabs := app.mgr.WorkspaceTabs()
	if len(tabs) == 0 || tabs[0].Title != "Backend" {
		t.Fatalf("expected active tab renamed to Backend, got %+v", tabs)
	}
}

func TestWorkspaceCloseAlwaysConfirmsAndCanResetLastWorkspace(t *testing.T) {
	app, _, _, _ := newTestApp(t, 140, 40)
	ws := app.mgr.ActiveWorkspace()
	origID := ws.ID

	// Even with only 1 workspace, closeWorkspace MUST open a confirmation modal.
	app.closeWorkspace(ws.ID)
	if app.modal == nil || !app.modal.Confirm || !strings.Contains(app.modal.Title, "Close Workspace") {
		t.Fatalf("expected confirmation modal when closing sole workspace, got %+v", app.modal)
	}
	// Confirming resets to a fresh workspace cleanly.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if app.mgr.ActiveWorkspace().ID == origID {
		t.Fatalf("expected sole workspace to be replaced by fresh workspace after confirm")
	}
}

func TestUniformBordersPaneTagsAndInboxStableIDSelection(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 120, 36)
	_, err := app.mgr.SplitActive(core.SplitHorizontal, core.PaneTerminal)
	if err != nil {
		t.Fatal(err)
	}
	app.Draw()
	txt := screenText(scr)
	if strings.Contains(txt, "[1a]") || strings.Contains(txt, "[1b]") {
		t.Fatalf("expected pane headers without positional [1a]/[1b] prefixes:\n%s", txt)
	}
	// Verify Jump to Pane modal filters by canonical pane ref (Badge).
	app.openJumpPaneModal()
	if app.modal == nil {
		t.Fatal("expected Jump to Pane modal to open")
	}
	app.modal.Input = "w1:t1:p2"
	app.modal.refilter()
	if len(app.modal.Visible) != 1 || app.modal.Visible[0].Badge != "w1:t1:p2" {
		t.Fatalf("expected Jump to Pane filter on w1:t1:p2 to match single pane, got %+v", app.modal.Visible)
	}
	app.dismissAllModals()
	// Verify no thick heavy vertical border character '┃' is used on pane borders.
	rects, _ := app.curView.Layout.Layout(app.canvasRect, 0)
	for _, r := range rects {
		ch, _, _ := scr.Get(r.X, r.Y+1)
		if ch == "┃" {
			t.Fatalf("expected uniform thin pane borders without thick ┃ at (%d,%d)", r.X, r.Y+1)
		}
	}

	// Inbox stable ID-based selection: selecting M001 stays on M001 when M003 arrives.
	m1 := app.mgr.PostInbox(inbox.Message{From: "claude", To: "human", Kind: "message", Title: "first msg", Body: "first msg"})
	_ = app.mgr.PostInbox(inbox.Message{From: "codex", To: "human", Kind: "message", Title: "second msg", Body: "second msg"})
	app.openInboxPane()
	app.Draw()
	p := app.mgr.ActiveWorkspace().ActivePane()
	v := app.inboxView(p.ID)
	// Newest-first: index 0 = M002, index 1 = M001. Move down to M001.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyDown, "", tcell.ModNone))
	app.Draw()
	if v.selectedID != m1.ID {
		t.Fatalf("expected selectedID=%d (M001), got %d", m1.ID, v.selectedID)
	}
	// Post a third message -> list prepends M003, selection MUST stay on M001!
	_ = app.mgr.PostInbox(inbox.Message{From: "dodo", To: "human", Kind: "message", Title: "third msg", Body: "third msg"})
	app.Draw()
	if v.selectedID != m1.ID || v.selected != 2 {
		t.Fatalf("expected selection anchored on M001 (idx 2), got id=%d idx=%d", v.selectedID, v.selected)
	}
	// Press 'd' to delete M001 directly by ID.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "d", tcell.ModNone))
	if _, exists := app.mgr.GetInbox(m1.ID); exists {
		t.Fatal("expected pressing 'd' in Inbox to delete selected message M001")
	}
}

func TestSidebarCollapseHidesAllPanesAndRemovesPanesPill(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 140, 40)
	// Add a second pane and a second tab to workspace 1, plus a second workspace.
	_, _ = app.mgr.SplitActive(core.SplitHorizontal, core.PaneTerminal)
	_ = app.mgr.NewWorkspaceTabWithKind(core.PaneTerminal)
	_, _ = app.mgr.CreateSharedWorkspace("workspace-2", core.PaneTerminal)
	ws1 := app.mgr.Workspaces()[0]
	app.Draw()

	// Header must NOT display the removed "▾Panes" / "Panes" toggle pill.
	txt := screenText(scr)
	if strings.Contains(txt, "▾Panes") || strings.Contains(txt, " Panes ") {
		t.Fatalf("expected Panes toggle pill removed from WORKSPACES header:\n%s", txt)
	}

	// Expand workspace 1 and its first tab -> tabs and panes appear.
	app.sidebarExpanded[ws1.ID] = true
	_, tabs := app.mgr.WorkspaceTabs()
	if len(tabs) > 0 {
		app.sidebarTabExpanded[sidebarTabKey{wsID: ws1.ID, tabID: tabs[0].ID}] = true
	}
	expandedEntries := app.sidebarEntries()
	hasChild := false
	for _, e := range expandedEntries {
		if e.wsID == ws1.ID && (e.isTab || e.isPane) {
			hasChild = true
			break
		}
	}
	if !hasChild {
		t.Fatalf("expected child tab/pane rows when workspace 1 is expanded, got %+v", expandedEntries)
	}

	// Collapse workspace 1 -> ZERO child tabs or panes may leak beneath workspace 1 (or workspace 2).
	app.sidebarExpanded[ws1.ID] = false
	collapsedEntries := app.sidebarEntries()
	for _, e := range collapsedEntries {
		if e.isTab || e.isPane {
			t.Fatalf("expected ZERO child rows when all workspaces are collapsed, got leaked entry %+v", e)
		}
	}
}

func TestTabDragReorderAndPaneTitleDragSwap(t *testing.T) {
	app, _, _, _ := newTestApp(t, 140, 40)
	// 1. Add a second tab and drag tab 1 past tab 2 to reorder.
	_ = app.mgr.NewWorkspaceTabWithKind(core.PaneTerminal)
	wsID, origTabs := app.mgr.WorkspaceTabs()
	if len(origTabs) != 2 {
		t.Fatalf("expected 2 tabs, got %d", len(origTabs))
	}
	firstID, secondID := origTabs[0].ID, origTabs[1].ID
	app.Draw()
	if len(app.tabHits) < 2 {
		t.Fatalf("expected at least 2 tab hitboxes, got %d", len(app.tabHits))
	}
	t0 := app.tabHits[0].rect
	t1 := app.tabHits[1].rect
	// Press on tab 0, drag onto tab 1, release.
	app.HandleEvent(tcell.NewEventMouse(t0.X+1, t0.Y, tcell.Button1, tcell.ModNone))
	app.HandleEvent(tcell.NewEventMouse(t1.X+1, t1.Y, tcell.Button1, tcell.ModNone))
	app.HandleEvent(tcell.NewEventMouse(t1.X+1, t1.Y, tcell.ButtonNone, tcell.ModNone))
	_, afterTabs := app.mgr.WorkspaceTabs()
	if len(afterTabs) != 2 || afterTabs[0].ID != secondID || afterTabs[1].ID != firstID {
		t.Fatalf("expected tab %d dragged after %d in ws %d, got %+v", firstID, secondID, wsID, afterTabs)
	}

	// 2. Split active tab into two panes and drag first pane's title name onto second pane to swap!
	_, err := app.mgr.SplitActive(core.SplitHorizontal, core.PaneAgent)
	if err != nil {
		t.Fatal(err)
	}
	app.Draw()
	beforeOrder := app.curView.LeafIDs
	if len(beforeOrder) != 2 || len(app.paneHeaders) < 2 {
		t.Fatalf("expected 2 visible panes and 2 header hitboxes, leaves=%v headers=%d", beforeOrder, len(app.paneHeaders))
	}
	h0 := app.paneHeaders[0]
	dstPane := app.curView.WS.Panes[beforeOrder[1]]
	dstRect := app.paneRect(dstPane)
	app.HandleEvent(tcell.NewEventMouse(h0.rect.X+1, h0.rect.Y, tcell.Button1, tcell.ModNone))
	app.HandleEvent(tcell.NewEventMouse(dstRect.X+dstRect.W/2, dstRect.Y+dstRect.H/2, tcell.Button1, tcell.ModNone))
	app.HandleEvent(tcell.NewEventMouse(dstRect.X+dstRect.W/2, dstRect.Y+dstRect.H/2, tcell.ButtonNone, tcell.ModNone))
	app.Draw()
	afterOrder := app.curView.LeafIDs
	if len(afterOrder) != 2 || afterOrder[0] != beforeOrder[1] || afterOrder[1] != beforeOrder[0] {
		t.Fatalf("expected panes swapped from %v to [%d %d], got %v", beforeOrder, beforeOrder[1], beforeOrder[0], afterOrder)
	}
}

func TestDoubleEscOpensRewindModalAndSlashResumeListed(t *testing.T) {
	app, _, _, _ := newTestApp(t, 120, 36)
	// Verify /resume is explicitly registered in builtinSlashCmds.
	foundResume := false
	for _, sc := range builtinSlashCmds {
		if sc.name == "/resume" {
			foundResume = true
			break
		}
	}
	if !foundResume {
		t.Fatal("expected /resume in builtinSlashCmds")
	}

	app.focus = FocusAgentInput

	// Press Esc twice quickly -> should trigger openRewindModal (toast when 0 turns, modal when >=1 turn).
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEscape, "", tcell.ModNone))
	if app.focus != FocusAgentLog {
		t.Fatalf("expected first Esc to switch to FocusAgentLog, got %v", app.focus)
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEscape, "", tcell.ModNone))
	if !strings.Contains(app.toast, "No conversation turns") && (app.modal == nil || !strings.Contains(app.modal.Title, "Rewind")) {
		t.Fatalf("expected second Esc to invoke Rewind picker, modal=%+v toast=%q", app.modal, app.toast)
	}
}

func TestPaneRenameViaDoubleClickModalAndSidebarDisplay(t *testing.T) {
	app, _, _, _ := newTestApp(t, 140, 40)
	if _, err := app.mgr.SplitActive(core.SplitHorizontal, core.PaneTerminal); err != nil {
		t.Fatal(err)
	}
	app.Draw()
	if len(app.paneHeaders) < 2 {
		t.Fatalf("expected at least 2 pane header hitboxes, got %d", len(app.paneHeaders))
	}
	hdr := app.paneHeaders[0]
	// Double-click pane header title opens Rename Pane modal.
	app.HandleEvent(tcell.NewEventMouse(hdr.rect.X+1, hdr.rect.Y, tcell.Button1, tcell.ModNone))
	app.HandleEvent(tcell.NewEventMouse(hdr.rect.X+1, hdr.rect.Y, tcell.ButtonNone, tcell.ModNone))
	app.HandleEvent(tcell.NewEventMouse(hdr.rect.X+1, hdr.rect.Y, tcell.Button1, tcell.ModNone))
	app.HandleEvent(tcell.NewEventMouse(hdr.rect.X+1, hdr.rect.Y, tcell.ButtonNone, tcell.ModNone))
	if app.modal == nil || app.modal.Title != "Rename Pane" {
		t.Fatalf("expected double-click on pane header to open Rename Pane modal, got %+v", app.modal)
	}
	app.modal.Input = "Backend Reviewer"
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if got := app.mgr.PaneCustomTitle(hdr.paneID); got != "Backend Reviewer" {
		t.Fatalf("expected custom pane title 'Backend Reviewer', got %q", got)
	}

	// Verify sidebar displays the custom pane title.
	app.sidebarExpanded[app.curView.WS.ID] = true
	app.Draw()
	found := false
	for _, e := range app.sidebarEntries() {
		if e.isPane && e.paneID == hdr.paneID && e.pane.Title == "Backend Reviewer" && e.pane.CustomTitle {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected sidebar entry for pane %d to reflect custom title 'Backend Reviewer'", hdr.paneID)
	}
}

func TestPRReviewPass1TUIHardening(t *testing.T) {
	app, _, _, _ := newTestApp(t, 140, 40)

	// 1. sidebarTabExpanded is scoped by (wsID, tabID) so Tab 1 in ws1 does not toggle Tab 1 in ws2.
	ws1 := app.curView.WS
	_, _ = app.mgr.SplitActive(core.SplitHorizontal, core.PaneTerminal)
	_ = app.mgr.NewWorkspaceTabWithKind(core.PaneTerminal)
	ws2, _ := app.mgr.CreateSharedWorkspace("second", core.PaneAgent)
	_, _ = app.mgr.SplitActive(core.SplitHorizontal, core.PaneTerminal)
	_ = app.mgr.NewWorkspaceTabWithKind(core.PaneTerminal)
	app.sidebarExpanded[ws1.ID] = true
	app.sidebarExpanded[ws2.ID] = true
	app.sidebarTabExpanded[sidebarTabKey{wsID: ws1.ID, tabID: 1}] = true
	ws2PaneRows := 0
	for _, e := range app.sidebarEntries() {
		if e.isPane && e.wsID == ws2.ID {
			ws2PaneRows++
		}
	}
	if ws2PaneRows != 0 {
		t.Fatalf("expected ws2 tab 1 NOT expanded when only ws1 tab 1 is expanded, got %d ws2 pane rows", ws2PaneRows)
	}

	// 2. RequestQuit sets clearSnapshotOnExit, while RequestQuitPreservingSnapshot preserves snapshot.
	app2, _, _, _ := newTestApp(t, 120, 36)
	app2.RequestQuit()
	if !app2.clearSnapshotOnExit.Load() || app2.preserveSnapshotOnExit.Load() {
		t.Fatalf("expected RequestQuit to set clearSnapshotOnExit=true, preserve=false")
	}
	app3, _, _, _ := newTestApp(t, 120, 36)
	app3.RequestQuitPreservingSnapshot()
	if app3.clearSnapshotOnExit.Load() || !app3.preserveSnapshotOnExit.Load() {
		t.Fatalf("expected RequestQuitPreservingSnapshot to set preserve=true, clear=false")
	}

	// 3. openRenameTabModal() pre-fills active tab title in standalone/mirror mode (never blank).
	app.mgr.RenameWorkspaceTabIn(ws1.ID, 1, "MyWorkTab")
	app.mgr.SwitchWorkspaceTab(ws1.ID, 1)
	app.Draw()
	app.openRenameTabModal()
	if app.modal == nil || app.modal.Input != "MyWorkTab" {
		t.Fatalf("expected openRenameTabModal to pre-fill 'MyWorkTab', got %+v", app.modal)
	}
}

func TestCollapsedPasteEditorEditUndoUnwrapAndGroup(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 120, 36)
	ws := app.mgr.ActiveWorkspace()
	p := ws.ActivePane()
	v := app.agentView(p.ID)
	app.focus = FocusAgentInput

	var lines []string
	for i := 1; i <= 10; i++ {
		lines = append(lines, fmt.Sprintf("alpha-line-%02d", i))
	}
	orig := strings.Join(lines, "\n")
	sendPasteSequence(app, orig)
	app.Draw()

	// Move cursor onto token to open preview popover.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyLeft, "", tcell.ModNone))
	app.Draw()
	if !strings.Contains(screenText(scr), "Edit") || !strings.Contains(screenText(scr), "Inline") {
		t.Fatalf("expected Edit and Inline buttons in paste preview, screen:\n%s", screenText(scr))
	}

	// Open editor via Alt+E.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "e", tcell.ModAlt))
	app.Draw()
	if app.formModal == nil || !strings.Contains(app.formModal.Title, "Edit Pasted text #1") {
		t.Fatalf("expected paste editor modal open via Alt+E, got %+v", app.formModal)
	}
	// Replace same line count (10 lines -> 10 lines) so token label stays identical.
	f := &app.formModal.Fields[0]
	sameLineCountEdited := strings.Replace(orig, "alpha-line-10", "omega-line-10", 1)
	f.mlRunes = []rune(sameLineCountEdited)
	f.mlCursor = len(f.mlRunes)
	// Test undo/redo inside multiline editor.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "!", tcell.ModNone))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyCtrlZ, "", tcell.ModNone))
	if f.TextValue() != sameLineCountEdited {
		t.Fatalf("expected Ctrl+Z in multiline editor to revert edit, got %q", f.TextValue())
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyCtrlY, "", tcell.ModNone))
	if f.TextValue() != sameLineCountEdited+"!" {
		t.Fatalf("expected Ctrl+Y in multiline editor to redo edit, got %q", f.TextValue())
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyCtrlZ, "", tcell.ModNone))
	// Save via Ctrl+S.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "s", tcell.ModCtrl))
	if app.formModal != nil {
		t.Fatalf("expected paste editor closed after Ctrl+S, err=%q", app.formModal.errMsg)
	}
	if got := v.expandPastedTokens(string(v.input)); got != sameLineCountEdited {
		t.Fatalf("expected edited chunk content after save, got %q", got)
	}
	// Composer Ctrl+Z must undo even though token string & cursor did not change.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyCtrlZ, "", tcell.ModNone))
	if got := v.expandPastedTokens(string(v.input)); got != orig {
		t.Fatalf("expected composer Ctrl+Z to restore original same-line-count chunk, got %q", got)
	}

	// Edit changing line count updates placeholder token label.
	v.updatePastedChunk(1, orig+"\nextra-line-11\nextra-line-12")
	if got := string(v.input); got != "[Pasted text #1 +11 lines]" {
		t.Fatalf("expected updated token label with +11 lines, got %q", got)
	}

	// Unwrap expands chunk inline into composer and is undoable.
	if !v.unwrapPastedChunk(1) {
		t.Fatal("expected unwrapPastedChunk to succeed")
	}
	if len(v.pastedChunks) != 0 || !strings.Contains(string(v.input), "extra-line-12") {
		t.Fatalf("expected unwrapped full text in input, chunks=%d input=%q", len(v.pastedChunks), string(v.input))
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyCtrlZ, "", tcell.ModNone))
	if len(v.pastedChunks) != 1 || string(v.input) != "[Pasted text #1 +11 lines]" {
		t.Fatalf("expected Ctrl+Z to revert unwrap, chunks=%d input=%q", len(v.pastedChunks), string(v.input))
	}

	// Empty save removes chunk cleanly.
	v.updatePastedChunk(1, "")
	if len(v.pastedChunks) != 0 || len(v.input) != 0 {
		t.Fatalf("expected empty update to remove chunk, chunks=%d input=%q", len(v.pastedChunks), string(v.input))
	}

	// Verify multiline bracketed paste + Tab indentation in single-field editor.
	sendPasteSequence(app, orig)
	app.HandleEvent(tcell.NewEventKey(tcell.KeyLeft, "", tcell.ModNone))
	app.Draw()
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "e", tcell.ModAlt))
	if app.formModal == nil {
		t.Fatal("expected paste editor modal open on second Alt+E")
	}
	sendPasteSequence(app, "\nappended")
	app.HandleEvent(tcell.NewEventKey(tcell.KeyTab, "", tcell.ModNone))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "s", tcell.ModCtrl))
	if got := v.expandPastedTokens(string(v.input)); !strings.HasSuffix(got, "\nappended  ") {
		t.Fatalf("expected pasted newline + Tab indent saved, got tail %q", got[max(0, len(got)-24):])
	}

	// Verify mouse wheel scrolls inside multiline editor without closing.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "e", tcell.ModAlt))
	app.Draw()
	ml := &app.formModal.Fields[0]
	ml.mlRunes = []rune(strings.Repeat("wrap-line-content-0123456789\n", 40))
	ml.mlCursor = len(ml.mlRunes)
	app.Draw()
	prevScroll := ml.mlScroll
	app.HandleEvent(tcell.NewEventMouse(ml.rect.X+2, ml.rect.Y+1, tcell.WheelUp, tcell.ModNone))
	if ml.mlScroll >= prevScroll && prevScroll > 0 {
		t.Fatalf("expected WheelUp to scroll multiline editor upward (prev=%d got=%d)", prevScroll, ml.mlScroll)
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEscape, "", tcell.ModNone))

	// Verify PaneGroup composer also supports Alt+E paste chunk editing.
	app.openGroupPane()
	app.Draw()
	gp := app.mgr.ActiveWorkspace().ActivePane()
	if gp == nil || gp.Kind != core.PaneGroup {
		t.Fatal("expected group pane")
	}
	gv := app.groupView(gp.ID)
	app.focus = FocusGroupInput
	sendPasteSequence(app, orig)
	app.HandleEvent(tcell.NewEventKey(tcell.KeyLeft, "", tcell.ModNone))
	app.Draw()
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "e", tcell.ModAlt))
	if app.formModal == nil || !strings.Contains(app.formModal.Title, "Edit Pasted text #1") {
		t.Fatalf("expected group paste editor open via Alt+E, got %+v", app.formModal)
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "G", tcell.ModNone))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "s", tcell.ModCtrl))
	if got := gv.expandPastedTokens(string(gv.input)); !strings.HasSuffix(got, "\nG") {
		t.Fatalf("expected group paste edit saved, got tail %q", got[max(0, len(got)-16):])
	}
}

func TestPasteEditorUnwrapPreservesEditsAndPreviewRowCursorMapping(t *testing.T) {
	app, _, _, _ := newTestApp(t, 64, 30)
	ws := app.mgr.ActiveWorkspace()
	p := ws.ActivePane()
	v := app.agentView(p.ID)
	app.focus = FocusAgentInput

	// Build long word-wrapped content with tabs that triggers a scrollbar in the preview popover.
	var sb strings.Builder
	for i := 1; i <= 14; i++ {
		fmt.Fprintf(&sb, "line-%02d\talpha beta gamma delta epsilon zeta eta theta iota kappa\n", i)
	}
	orig := strings.TrimSuffix(sb.String(), "\n")
	sendPasteSequence(app, orig)
	app.HandleEvent(tcell.NewEventKey(tcell.KeyLeft, "", tcell.ModNone))
	app.Draw()

	if v.pastePreviewRect.W <= 0 || v.pastePreviewRect.H <= 0 {
		t.Fatal("expected paste preview popover visible")
	}
	bodyW := max(8, v.pastePreviewRect.W-4)
	maxBodyH := min(12, max(1, v.pastePreviewRect.H-3))
	vlines, textW := wrapPastePreviewVisualLines(orig, bodyW, maxBodyH)
	if len(vlines) <= maxBodyH || textW != max(4, bodyW-1) {
		t.Fatalf("expected scrollbar to narrow textW from %d to %d (lines=%d maxBodyH=%d)", bodyW, textW, len(vlines), maxBodyH)
	}

	// Click preview row 2 (0-based) and verify editor cursor lands on exact vlines[2].startRune.
	clickX := v.pastePreviewRect.X + 3
	clickY := v.pastePreviewRect.Y + 2 + 2
	app.HandleEvent(tcell.NewEventMouse(clickX, clickY, tcell.Button1, tcell.ModNone))
	if app.formModal == nil {
		t.Fatal("expected clicking paste preview body row to open paste editor")
	}
	ml := &app.formModal.Fields[0]
	if ml.mlCursor != vlines[2].startRune {
		t.Fatalf("expected cursor at wrapped row startRune=%d, got %d", vlines[2].startRune, ml.mlCursor)
	}

	// Edit content in the modal, then invoke [ Unwrap ] button (index 0).
	edited := "UNWRAPPED-EDITED-CONTENT\nsecond-line"
	ml.mlRunes = []rune(edited)
	ml.mlCursor = len(ml.mlRunes)
	if len(app.formModal.ExtraButtons) == 0 || !strings.Contains(app.formModal.ExtraButtons[0].Label, "Unwrap") {
		t.Fatalf("expected Unwrap extra button, got %+v", app.formModal.ExtraButtons)
	}
	app.formModal.ExtraButtons[0].Action(app.formModal)
	if app.formModal != nil {
		t.Fatal("expected paste editor closed after Unwrap")
	}
	if len(v.pastedChunks) != 0 || string(v.input) != edited {
		t.Fatalf("expected edited text unwrapped inline, chunks=%d input=%q", len(v.pastedChunks), string(v.input))
	}
	// Single Ctrl+Z must restore original collapsed chunk & original content.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyCtrlZ, "", tcell.ModNone))
	if len(v.pastedChunks) != 1 || v.expandPastedTokens(string(v.input)) != orig {
		t.Fatalf("expected Ctrl+Z after Unwrap to restore original chunk, chunks=%d content=%q", len(v.pastedChunks), v.expandPastedTokens(string(v.input)))
	}
}

func TestApplyVerifyPreferenceReportsProjectOverrideAndUpdatesSession(t *testing.T) {
	app, _, _, dir := newTestApp(t, 120, 32)
	globalPath := filepath.Join(t.TempDir(), "global.jsonc")
	if err := os.WriteFile(globalPath, []byte(`{"nativeAgent":{"autoVerify":"on_failure"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	projCfgDir := filepath.Join(dir, ".dodo")
	if err := os.MkdirAll(projCfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projCfgDir, "config.jsonc"), []byte(`{"nativeAgent":{"autoVerify":"always"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := config.LoadWithOptions(config.LoadOptions{
		GlobalPath:    globalPath,
		WorkspaceRoot: dir,
	})
	if err != nil {
		t.Fatal(err)
	}
	app.cfg = loaded
	app.mgr.UpdateConfig(loaded)

	ag := app.activeAgent()
	if ag == nil {
		t.Fatal("expected active agent controller")
	}
	if !app.applyVerifyPreference(ag, "off") {
		t.Fatal("expected applyVerifyPreference(off) to succeed")
	}
	if got := ag.AutoVerify(); got != "off" {
		t.Fatalf("expected active agent AutoVerify=off, got %q", got)
	}
	if !strings.Contains(app.toast, "project/env config keeps always") {
		t.Fatalf("expected toast to report project override, got %q", app.toast)
	}
}
