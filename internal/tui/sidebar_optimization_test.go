package tui

import (
	"fmt"
	"strings"
	"testing"

	"dodo/internal/core"
	"dodo/internal/daemon"
	"dodo/internal/group"
	"github.com/gdamore/tcell/v3"
)

func clickAt(a *App, x, y int) {
	a.HandleEvent(tcell.NewEventMouse(x, y, tcell.Button1, tcell.ModNone))
	a.HandleEvent(tcell.NewEventMouse(x, y, tcell.ButtonNone, tcell.ModNone))
	a.Draw()
}

func rightClickAt(a *App, x, y int) {
	a.HandleEvent(tcell.NewEventMouse(x, y, tcell.ButtonSecondary, tcell.ModNone))
	a.HandleEvent(tcell.NewEventMouse(x, y, tcell.ButtonNone, tcell.ModNone))
	a.Draw()
}

func TestSidebarHeaderInlineTabsAndNarrowFallback(t *testing.T) {
	a, scr, _, _ := newTestApp(t, 140, 36)
	a.newWorkspaceTab()
	term := a.mgr.FocusKind(core.PaneTerminal)
	term.SetExternalAgent(&core.ExternalAgentStatus{Agent: "codex", State: "permission"})
	a.Draw()

	// Default width 24: inline Spaces / Agents / Groups tabs + expand-all quick button.
	header := screenRegionText(scr, a.sidebarRect.X, a.sidebarRect.Y, a.sidebarRect.W, 1)
	if !strings.Contains(header, "Spaces") || !strings.Contains(header, "Agents") || !strings.Contains(header, "Groups") {
		t.Fatalf("expected inline mode tabs in header, got %q", header)
	}
	if !strings.Contains(header, "⊞") {
		t.Fatalf("expected expand-all quick button ⊞ in header, got %q", header)
	}
	// Click header expand-all button -> expands workspace and switches glyph to ⊟.
	clickText(t, a, scr, a.sidebarRect.Y, "⊞")
	a.Draw()
	if !a.anySidebarNodeExpanded() {
		t.Fatal("expected header ⊞ to expand all sidebar nodes")
	}
	header = screenRegionText(scr, a.sidebarRect.X, a.sidebarRect.Y, a.sidebarRect.W, 1)
	if !strings.Contains(header, "⊟") {
		t.Fatalf("expected collapse-all glyph ⊟ after expanding, got %q", header)
	}
	clickText(t, a, scr, a.sidebarRect.Y, "⊟")
	a.Draw()
	if a.anySidebarNodeExpanded() {
		t.Fatal("expected header ⊟ to collapse all sidebar nodes")
	}

	// Switch to Agents tab directly via 1 click; quick button becomes search ⌕.
	clickText(t, a, scr, a.sidebarRect.Y, "Agents")
	a.Draw()
	if a.sidebarMode != sidebarAgents || a.focus != FocusSidebar {
		t.Fatalf("expected clicking Agents tab to enter sidebarAgents with FocusSidebar, mode=%v focus=%v", a.sidebarMode, a.focus)
	}
	header = screenRegionText(scr, a.sidebarRect.X, a.sidebarRect.Y, a.sidebarRect.W, 1)
	if !strings.Contains(header, "⌕") {
		t.Fatalf("expected search quick button ⌕ in Agents mode, got %q", header)
	}
	clickText(t, a, scr, a.sidebarRect.Y, "⌕")
	a.Draw()
	if a.modal == nil || a.modal.Title != "Agents" {
		t.Fatalf("expected ⌕ button to open Agents switcher, got %+v", a.modal)
	}
	a.dismissAllModals()

	// Switch to Groups tab; quick button becomes +.
	clickText(t, a, scr, a.sidebarRect.Y, "Groups")
	a.Draw()
	if a.sidebarMode != sidebarGroups {
		t.Fatalf("expected sidebarGroups, got %v", a.sidebarMode)
	}
	header = screenRegionText(scr, a.sidebarRect.X, a.sidebarRect.Y, a.sidebarRect.W, 1)
	if !strings.Contains(header, "+") {
		t.Fatalf("expected + quick button in Groups mode, got %q", header)
	}
	clickText(t, a, scr, a.sidebarRect.Y, "+")
	a.Draw()
	if a.formModal == nil {
		t.Fatal("expected + quick button in Groups mode to open create group form")
	}
	a.closeFormModal()

	// Narrow sidebar (width 16): falls back to dropdown mode selector while keeping leading ▸ clickable.
	a.setSidebarMode(sidebarSpaces)
	a.sidebarWidth = 16
	a.sidebarManual = true
	a.Draw()
	header = screenRegionText(scr, a.sidebarRect.X, a.sidebarRect.Y, a.sidebarRect.W, 1)
	if !strings.Contains(header, "Spaces") || !strings.Contains(header, a.caretDown()) {
		t.Fatalf("expected narrow header dropdown fallback, got %q", header)
	}
	clickAt(a, a.sidebarRect.X+2, a.sidebarRect.Y)
	if a.modal == nil || !a.modal.Dropdown || a.modal.Title != "Sidebar" {
		t.Fatalf("expected narrow header click to open Sidebar dropdown, got %+v", a.modal)
	}
	a.dismissAllModals()
	a.Draw()

	// Leading ▸ caret must still be visible and clickable at width 16.
	wsRow := a.sidebarRect.Y + 2
	line := screenRegionText(scr, a.sidebarRect.X, wsRow, a.sidebarRect.W, 1)
	pos := strings.Index(line, "▸")
	if pos < 0 {
		t.Fatalf("expected leading ▸ caret even at width 16, got %q", line)
	}
	clickAt(a, a.sidebarRect.X+displayWidth(line[:pos]), wsRow)
	if !a.anySidebarNodeExpanded() {
		t.Fatal("expected leading ▸ click at width 16 to expand workspace")
	}
}

func TestSidebarFooterDockAdaptiveButtons(t *testing.T) {
	a, scr, _, _ := newTestApp(t, 140, 36)
	a.sidebarManual = true

	// Spaces wide (30): + Space, + Tab, Settings.
	a.sidebarWidth = 30
	a.Draw()
	fy := a.sidebarRect.Y + a.sidebarRect.H - 1
	foot := screenRegionText(scr, a.sidebarRect.X, fy, a.sidebarRect.W, 1)
	for _, want := range []string{"+ Space", "+ Tab", "Settings"} {
		if !strings.Contains(foot, want) {
			t.Fatalf("wide Spaces footer missing %q: %q", want, foot)
		}
	}
	clickText(t, a, scr, fy, "+ Tab")
	a.Draw()
	if a.modal == nil || !strings.HasPrefix(a.modal.Title, "New Tab") {
		t.Fatalf("expected + Tab footer click to open New Tab picker, got %+v", a.modal)
	}
	a.dismissAllModals()

	// Spaces narrow (16): only + Space.
	a.sidebarWidth = 16
	a.Draw()
	foot = screenRegionText(scr, a.sidebarRect.X, fy, a.sidebarRect.W, 1)
	if !strings.Contains(foot, "+ Space") || strings.Contains(foot, "Settings") {
		t.Fatalf("narrow Spaces footer mismatch: %q", foot)
	}

	// Agents wide (30): Find agent, + New, Inbox.
	a.sidebarWidth = 30
	a.setSidebarMode(sidebarAgents)
	a.Draw()
	foot = screenRegionText(scr, a.sidebarRect.X, fy, a.sidebarRect.W, 1)
	for _, want := range []string{"Find agent", "+ New", "Inbox"} {
		if !strings.Contains(foot, want) {
			t.Fatalf("wide Agents footer missing %q: %q", want, foot)
		}
	}

	// Groups wide (30): + Group, Switch, Policy (after ensuring default group).
	g, err := a.mgr.EnsureDefaultGroup()
	if err != nil {
		t.Fatal(err)
	}
	a.setSidebarMode(sidebarGroups)
	a.groupList = sidebarGroupList{}
	a.Draw()
	foot = screenRegionText(scr, a.sidebarRect.X, fy, a.sidebarRect.W, 1)
	for _, want := range []string{"+ Group", "Switch", "Policy"} {
		if !strings.Contains(foot, want) {
			t.Fatalf("wide Groups footer missing %q: %q", want, foot)
		}
	}
	clickText(t, a, scr, fy, "Policy")
	a.Draw()
	if a.formModal == nil || !strings.Contains(a.formModal.Title, g.Name) {
		t.Fatalf("expected Policy button to open group policy form for #%s, got %+v", g.Name, a.formModal)
	}
}

func TestSidebarWheelScrollScrollbarAndGroupAnchor(t *testing.T) {
	a, scr, _, _ := newTestApp(t, 120, 18)
	for i := 0; i < 16; i++ {
		a.mgr.CreateSharedWorkspace(fmt.Sprintf("ws-%02d", i+2), core.PaneAgent)
	}
	a.switchWorkspaceByID(1)
	a.SyncFocusWithActivePane()
	prevFocus := a.focus
	a.Draw()

	if a.sidebarTotalRows <= a.sidebarListRect.H {
		t.Fatalf("expected overflow: totalRows=%d listH=%d", a.sidebarTotalRows, a.sidebarListRect.H)
	}
	// Down overflow arrow should be rendered on the bottom divider row.
	botDiv := screenRegionText(scr, a.sidebarRect.X, a.sidebarRect.Y+a.sidebarRect.H-2, a.sidebarRect.W, 1)
	if !strings.Contains(botDiv, "↓") {
		t.Fatalf("expected ↓ overflow indicator on bottom divider, got %q", botDiv)
	}

	// Hover wheel down scrolls sidebar WITHOUT stealing focus from canvas pane.
	wx, wy := a.sidebarListRect.X+4, a.sidebarListRect.Y+2
	a.HandleEvent(tcell.NewEventMouse(wx, wy, tcell.WheelDown, tcell.ModNone))
	a.Draw()
	if a.sidebarScroll == 0 || a.sidebarFollowCursor {
		t.Fatalf("expected wheel down to scroll sidebar manually, scroll=%d follow=%v", a.sidebarScroll, a.sidebarFollowCursor)
	}
	if a.focus != prevFocus {
		t.Fatalf("expected hover wheel scroll not to steal focus, got %v want %v", a.focus, prevFocus)
	}
	topDiv := screenRegionText(scr, a.sidebarRect.X, a.sidebarRect.Y+1, a.sidebarRect.W, 1)
	if !strings.Contains(topDiv, "↑") {
		t.Fatalf("expected ↑ overflow indicator after scrolling down, got %q", topDiv)
	}

	// Scrollbar should be registered on the rightmost sidebar column.
	sbX := a.sidebarRect.X + a.sidebarRect.W - 1
	foundSB := false
	for _, sb := range a.scrollbars {
		if sb.rect.X == sbX && sb.rect.H == a.sidebarListRect.H {
			foundSB = true
			sb.onScroll(a.sidebarTotalRows - a.sidebarListRect.H)
		}
	}
	if !foundSB {
		t.Fatalf("expected interactive scrollbar on col %d", sbX)
	}
	a.Draw()
	if a.sidebarScroll != a.sidebarTotalRows-a.sidebarListRect.H {
		t.Fatalf("expected scrollbar callback to scroll to bottom, got %d", a.sidebarScroll)
	}

	// Keyboard g / Shift+G / Home / End / PageUp through real HandleEvent (normalizeKey path).
	a.focus = FocusSidebar
	a.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "g", tcell.ModNone))
	a.Draw()
	if a.sidebarIdx != 0 || a.sidebarScroll != 0 || !a.sidebarFollowCursor {
		t.Fatalf("expected g to jump to top, idx=%d scroll=%d follow=%v", a.sidebarIdx, a.sidebarScroll, a.sidebarFollowCursor)
	}
	a.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "G", tcell.ModNone))
	a.Draw()
	if a.sidebarIdx != len(a.sidebarEntries())-1 {
		t.Fatalf("expected Shift+G via HandleEvent to jump to last entry, idx=%d want %d", a.sidebarIdx, len(a.sidebarEntries())-1)
	}
	a.HandleEvent(tcell.NewEventKey(tcell.KeyHome, "", tcell.ModNone))
	a.Draw()
	if a.sidebarIdx != 0 {
		t.Fatalf("expected Home to jump to top, idx=%d", a.sidebarIdx)
	}
	a.HandleEvent(tcell.NewEventKey(tcell.KeyEnd, "", tcell.ModNone))
	a.Draw()
	if a.sidebarIdx != len(a.sidebarEntries())-1 {
		t.Fatalf("expected End to jump to last entry, idx=%d", a.sidebarIdx)
	}
	a.HandleEvent(tcell.NewEventKey(tcell.KeyPgUp, "", tcell.ModNone))
	if a.sidebarIdx >= len(a.sidebarEntries())-1 {
		t.Fatalf("expected pageup to move cursor up, idx=%d", a.sidebarIdx)
	}

	// Scroll to the very bottom with cursor still on ws1, then Alt+1 jump must re-enable follow and scroll ws1 back to top.
	a.focus = FocusAgentInput
	a.Draw()
	a.sidebarScroll = a.sidebarTotalRows - a.sidebarListRect.H
	a.sidebarFollowCursor = false
	a.Draw()
	if a.sidebarScroll == 0 {
		t.Fatal("expected sidebar scrolled away from top before Alt+1")
	}
	if !a.executeKeyAction("workbench.workspace_1") {
		t.Fatal("expected workbench.workspace_1 to succeed")
	}
	a.Draw()
	if !a.sidebarFollowCursor || a.sidebarIdx != 0 {
		t.Fatalf("expected Alt+1 to re-enable follow and select ws1 (idx 0), follow=%v idx=%d", a.sidebarFollowCursor, a.sidebarIdx)
	}
	if a.sidebarScroll != 0 {
		t.Fatalf("expected Alt+1 to scroll ws1 back into view, scroll=%d", a.sidebarScroll)
	}

	// Groups anchor tracks by groupID even when a new group is prepended.
	eng, err := a.mgr.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}
	gA, err := eng.Store().CreateGroup("alpha", "", 0, group.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	gB, err := eng.Store().CreateGroup("beta", "", 0, group.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	a.setSidebarMode(sidebarGroups)
	a.groupList = sidebarGroupList{}
	a.focus = FocusSidebar
	a.Draw()
	// Select #beta explicitly.
	for i, e := range a.sidebarEntries() {
		if e.groupID == gB.ID {
			a.sidebarIdx = i
			break
		}
	}
	a.Draw()
	if a.sidebarAnchor.groupID != gB.ID {
		t.Fatalf("expected sidebarAnchor.groupID=%q, got %+v", gB.ID, a.sidebarAnchor)
	}
	// Prepend a new group alphabetically before #beta and refresh list.
	_, _ = eng.Store().CreateGroup("aaa-first", "", 0, group.DefaultPolicy())
	a.groupList = sidebarGroupList{}
	a.Draw()
	entries := a.sidebarEntries()
	if entries[a.sidebarIdx].groupID != gB.ID {
		t.Fatalf("expected group anchor to stay on %q (#beta) after refresh, got %q (%s); alpha=%q", gB.ID, entries[a.sidebarIdx].groupID, entries[a.sidebarIdx].groupName, gA.ID)
	}
}

func TestSidebarSmartClickFocusRouting(t *testing.T) {
	a, scr, _, _ := newTestApp(t, 140, 36)
	ws1 := a.mgr.ActiveWorkspace()
	term := a.mgr.FocusKind(core.PaneTerminal)
	term.SetExternalAgent(&core.ExternalAgentStatus{Agent: "codex", State: "running", Tool: "Bash"})
	a.expandAllSidebarNodes()
	a.Draw()

	findRow := func(sub string) int {
		for y := a.sidebarListRect.Y; y < a.sidebarListRect.Y+a.sidebarListRect.H; y++ {
			if strings.Contains(screenRegionText(scr, a.sidebarRect.X, y, a.sidebarRect.W, 1), sub) {
				return y
			}
		}
		t.Fatalf("row containing %q not found", sub)
		return -1
	}

	// Clicking workspace stays in FocusSidebar.
	clickAt(a, a.sidebarRect.X+6, findRow("1 main"))
	if a.focus != FocusSidebar {
		t.Fatalf("expected workspace click to keep FocusSidebar, got %v", a.focus)
	}

	// Clicking child pane transfers focus straight into that pane.
	clickAt(a, a.sidebarRect.X+8, findRow("codex"))
	if a.focus != FocusTerminal || ws1.ActivePane() != term {
		t.Fatalf("expected child pane click to focus Terminal directly, focus=%v pane=%v", a.focus, ws1.ActivePane())
	}

	// Clicking Agent row in Agents mode focuses that pane directly.
	a.setSidebarMode(sidebarAgents)
	a.focus = FocusSidebar
	a.Draw()
	clickAt(a, a.sidebarRect.X+6, findRow("codex"))
	if a.focus != FocusTerminal {
		t.Fatalf("expected Agent row click to focus Terminal directly, focus=%v", a.focus)
	}

	// Clicking Group row focuses Group input directly.
	g, err := a.mgr.EnsureDefaultGroup()
	if err != nil {
		t.Fatal(err)
	}
	a.setSidebarMode(sidebarGroups)
	a.focus = FocusSidebar
	a.Draw()
	clickAt(a, a.sidebarRect.X+6, findRow("#"+g.Name))
	if a.focus != FocusGroupInput {
		t.Fatalf("expected Group row click to focus Group input directly, focus=%v", a.focus)
	}

	// Clicking branch row of an inactive workspace switches workspace without opening branch popup.
	a.setSidebarMode(sidebarSpaces)
	ws2, _ := a.mgr.CreateSharedWorkspace("feature-ws", core.PaneAgent)
	ws2.Branch = "feature/demo"
	a.switchWorkspaceByID(ws1.ID)
	a.Draw()
	brRow := findRow("feature/demo")
	clickAt(a, a.sidebarRect.X+6, brRow)
	if a.mgr.ActiveWorkspace().ID != ws2.ID || a.focus != FocusSidebar {
		t.Fatalf("expected inactive branch row click to switch to ws2 and stay in FocusSidebar, ws=%d focus=%v", a.mgr.ActiveWorkspace().ID, a.focus)
	}
	if a.modal != nil {
		t.Fatalf("expected no branch popup when switching from inactive workspace, got %+v", a.modal)
	}
}

func TestSidebarAgentsPrioritySortAndGroupsContextMenu(t *testing.T) {
	a, scr, _, _ := newTestApp(t, 140, 36)
	idle := a.mgr.ActiveWorkspace().ActivePane()
	working, err := a.mgr.SplitActive(core.SplitHorizontal, core.PaneTerminal)
	if err != nil {
		t.Fatal(err)
	}
	working.SetExternalAgent(&core.ExternalAgentStatus{Agent: "codex", State: "running"})
	_, perm := a.mgr.CreateSharedWorkspace("perm-ws", core.PaneTerminal)
	perm.SetExternalAgent(&core.ExternalAgentStatus{Agent: "claude", State: "permission"})
	_, errPane := a.mgr.CreateSharedWorkspace("err-ws", core.PaneTerminal)
	errPane.SetExternalAgent(&core.ExternalAgentStatus{Agent: "gemini", State: "error"})

	a.setSidebarMode(sidebarAgents)
	entries := a.sidebarEntries()
	if len(entries) < 4 {
		t.Fatalf("expected at least 4 agents, got %d", len(entries))
	}
	wantOrder := []int{perm.ID, errPane.ID, working.ID, idle.ID}
	for i, wantID := range wantOrder {
		if entries[i].paneID != wantID {
			t.Fatalf("agent order[%d] = pane %d (%s), want pane %d", i, entries[i].paneID, entries[i].pane.State, wantID)
		}
	}

	// Groups right-click menu exposes full lifecycle actions including Edit topic & Delete group.
	eng, err := a.mgr.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}
	grp, err := eng.Store().CreateGroup("ops", "initial", 0, group.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	a.setSidebarMode(sidebarGroups)
	a.groupList = sidebarGroupList{}
	a.Draw()
	rightClickAt(a, a.sidebarRect.X+6, a.sidebarListRect.Y)
	if a.modal == nil || !a.modal.Dropdown {
		t.Fatalf("expected anchored group context menu on right-click, got %+v", a.modal)
	}
	labels := map[string]int{}
	for i, it := range a.modal.Items {
		labels[it.Label] = i
	}
	for _, want := range []string{"Open group", "Manage members…", "Edit topic…", "Group policy…", "Archive group…", "Delete group…"} {
		if _, ok := labels[want]; !ok {
			t.Fatalf("group context menu missing %q: %+v", want, a.modal.Items)
		}
	}
	// Edit topic flow.
	a.activateModalItem(labels["Edit topic…"])
	if a.modal == nil || !strings.Contains(a.modal.Title, "Edit Topic") {
		t.Fatalf("expected Edit Topic modal, got %+v", a.modal)
	}
	a.modal.OnSubmit("updated topic")
	updated, err := eng.Store().GetGroup(grp.ID)
	if err != nil || updated.Topic != "updated topic" {
		t.Fatalf("expected updated topic, got %+v err=%v", updated, err)
	}

	// Delete group flow via context menu + confirm.
	a.dismissAllModals()
	a.groupList = sidebarGroupList{}
	a.Draw()
	rightClickAt(a, a.sidebarRect.X+6, a.sidebarListRect.Y)
	for i, it := range a.modal.Items {
		if it.Label == "Delete group…" {
			a.activateModalItem(i)
			break
		}
	}
	if a.modal == nil || !a.modal.Confirm {
		t.Fatalf("expected delete confirmation modal, got %+v", a.modal)
	}
	a.activateModalItem(0)
	if _, err := eng.Store().GetGroup(grp.ID); err == nil {
		t.Fatalf("expected group %q deleted", grp.ID)
	}
	_ = scr
}

func TestUnifiedMenuSectionsDynamicShortcutsAndToggles(t *testing.T) {
	a, scr, _, root := newTestApp(t, 120, 35)
	a.daemon = &daemon.Server{}
	a.mirror = newMirrorScreen()
	a.mirror.clients = []*attachedClient{{id: 1, projectSwitch: true}}
	a.activeClientID = 1
	a.projects.rows = []daemon.Project{
		{Root: root, Socket: "cur", Status: daemon.WelcomeResponse{ProtocolVersion: daemon.ProtocolVersion, ProjectSwitch: true}},
		{Root: root + "-other", Socket: "other", Status: daemon.WelcomeResponse{ProtocolVersion: daemon.ProtocolVersion, ProjectSwitch: true, PendingPermissions: 2}},
	}
	// Custom keybinding should propagate dynamically into Menu badge (chord -> cmdID).
	a.bindings = map[string]string{"alt+e": "pane.files"}
	// Hide a companion pane so Restore Hidden appears dynamically.
	a.mgr.FocusKind(core.PaneTerminal)
	a.hideActivePane()
	// Collapse sidebar and verify Switch Project still exposes cross-project !2 badge.
	a.sidebarOpen = false
	a.sidebarManual = true
	a.Draw()

	anchor := core.Rect{X: 0, Y: 34, W: 8, H: 1}
	a.openTopActionsDropdown(anchor, a.mgr.ActiveWorkspace(), 3, 2)
	a.Draw()
	m := a.modal
	if m == nil || !m.Dropdown {
		t.Fatal("expected Menu dropdown")
	}
	// Initial selection must skip the leading section header "Panes".
	if m.Visible[m.Selected].Section {
		t.Fatalf("expected initial selection to skip section header, got %+v", m.Visible[m.Selected])
	}
	// Keyboard down/j must skip section headers cleanly.
	for step := 0; step < len(m.Visible); step++ {
		if m.Visible[m.Selected].Section {
			t.Fatalf("keyboard landed on section header at %d: %+v", m.Selected, m.Visible[m.Selected])
		}
		a.HandleEvent(tcell.NewEventKey(tcell.KeyDown, "", tcell.ModNone))
	}
	// Clicking a section header must not dismiss the menu.
	secY := m.itemRect.Y
	clickAt(a, m.itemRect.X+2, secY)
	if a.modal != m {
		t.Fatal("expected clicking section header to be ignored")
	}

	// Verify required items and dynamic badges.
	byLabel := map[string]ModalItem{}
	sections := 0
	for _, it := range m.Items {
		if it.Section {
			sections++
		}
		byLabel[it.Label] = it
	}
	if sections != 3 {
		t.Fatalf("expected 3 sections (Panes/Create/Workbench), got %d", sections)
	}
	if got := byLabel["Switch Project"]; got.Badge != "!2" || got.BadgeTone != toneWarning {
		t.Fatalf("expected Switch Project badge !2 warning, got %+v", got)
	}
	if _, ok := byLabel["Restore Hidden"]; !ok {
		t.Fatalf("expected Restore Hidden item when a pane is hidden, got %+v", m.Items)
	}
	if got := byLabel["Files"]; got.Badge != "Alt+E" {
		t.Fatalf("expected Files badge to reflect custom binding Alt+E, got %+v", got)
	}
	for _, want := range []string{"Agent", "Diff", "Inbox", "Groups", "Settings", "Floating Term", "+ Space", "+ Tab", "+ Project", "Tasks", "Layout Presets", "Switch Theme", "Commands", "Detach", "Shutdown Daemon"} {
		found := false
		for lbl := range byLabel {
			if strings.Contains(lbl, want) {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("Menu missing expected item %q", want)
		}
	}

	// Verify bottom border is not truncated.
	bottom := screenRegionText(scr, m.rect.X, m.rect.Y+m.rect.H-1, m.rect.W, 1)
	if strings.Contains(bottom, "…") {
		t.Fatalf("expected Menu bottom border without truncation, got %q", bottom)
	}

	// Verify toggleInboxFromMenu opens Inbox tab and clicking again returns cleanly.
	a.dismissAllModals()
	a.toggleInboxFromMenu()
	if a.currentPane().Kind != core.PaneInbox {
		t.Fatalf("expected toggleInboxFromMenu to open Inbox tab, got %v", a.currentPane().Kind)
	}
	a.toggleInboxFromMenu()
	if a.currentPane().Kind == core.PaneInbox {
		t.Fatalf("expected second toggleInboxFromMenu to return from Inbox tab")
	}

	// Verify toggleInboxFromMenu / toggleGroupFromMenu still leave tab when returnTabID == 0.
	// Open a fresh workspace so there is only the new Inbox/Group tab plus the origin Agent tab.
	a.mgr.CreateSharedWorkspace("toggle-ws", core.PaneAgent)
	a.newWorkspaceTabWithKind(core.PaneInbox)
	if a.currentPane().Kind != core.PaneInbox {
		t.Fatal("expected PaneInbox tab")
	}
	inboxTabID := a.currentView().TabID
	a.toggleInboxFromMenu()
	if a.currentView().TabID == inboxTabID || a.currentPane().Kind == core.PaneInbox {
		t.Fatal("expected toggleInboxFromMenu to leave Inbox tab even with returnTabID == 0")
	}
	a.mgr.CreateSharedWorkspace("toggle-grp-ws", core.PaneAgent)
	a.newWorkspaceTabWithKind(core.PaneGroup)
	if a.currentPane().Kind != core.PaneGroup {
		t.Fatal("expected PaneGroup tab")
	}
	groupTabID := a.currentView().TabID
	a.toggleGroupFromMenu()
	if a.currentView().TabID == groupTabID || a.currentPane().Kind == core.PaneGroup {
		t.Fatal("expected toggleGroupFromMenu to leave Group tab even with returnTabID == 0")
	}

	// Verify drawDropdown with listH == 1 keeps Selected visible instead of showing only its Section header.
	tiny := &Modal{
		Title:    "Menu",
		Dropdown: true,
		Anchor:   &core.Rect{X: 0, Y: 4, W: 8, H: 1},
		Items: []ModalItem{
			{Label: "First", Section: true},
			{Label: "Alpha"},
			{Label: "Second", Section: true},
			{Label: "Beta"},
		},
		Selected:    3,
		mouseSelect: true,
	}
	a.openModal(tiny)
	a.drawDropdown(80, 6, tiny)
	if tiny.Visible[tiny.firstItem].Section {
		t.Fatalf("expected listH==1 dropdown not to scroll to section header, firstItem=%d item=%+v", tiny.firstItem, tiny.Visible[tiny.firstItem])
	}
}

func TestSidebarReviewRegressionFixes(t *testing.T) {
	a, scr, _, _ := newTestApp(t, 140, 36)

	// 1. Paused group surfaces warning badge on Groups tab even while in Spaces mode.
	eng, err := a.mgr.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}
	pol := group.DefaultPolicy()
	pol.MaxAgentHops = 0
	pol.AllowAgentMentions = true
	pol.AutoAgentMentions = true
	g, err := eng.Store().CreateGroup("alert-g", "", 0, pol)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Store().AddMember(group.Member{GroupID: g.ID, Alias: "alpha", AgentID: "dodo"}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Store().AddMember(group.Member{GroupID: g.ID, Alias: "beta", AgentID: "dodo"}, false); err != nil {
		t.Fatal(err)
	}
	seed, err := eng.PostMessage(group.PostInput{
		GroupRef:   g.ID,
		SenderType: group.SenderHuman,
		Body:       "@alpha start",
	})
	if err != nil || len(seed.Dispatches) == 0 {
		t.Fatalf("expected seed dispatch for alpha, seed=%+v err=%v", seed, err)
	}
	if _, _, _, err := eng.SettleReply(group.SettleInput{
		DispatchID: seed.Dispatches[0].ID,
		Body:       "@beta handoff",
		HandoffTo:  []string{"beta"},
	}); err != nil {
		t.Fatalf("SettleReply failed: %v", err)
	}
	updated, err := eng.Store().GetGroup(g.ID)
	if err != nil || !updated.LoopGuard.Paused {
		t.Fatalf("expected agent handoff with MaxAgentHops=0 to pause loop guard, group=%+v err=%v", updated, err)
	}
	a.groupList = sidebarGroupList{}
	a.sidebarMode = sidebarSpaces
	a.Draw()
	header := screenRegionText(scr, a.sidebarRect.X, a.sidebarRect.Y, a.sidebarRect.W, 1)
	if !strings.Contains(header, "Groups⚠") {
		t.Fatalf("expected paused group warning badge on Groups tab while in Spaces mode, got %q", header)
	}

	// 2. Empty Groups list clears stale sidebarAnchor.
	a.sidebarMode = sidebarGroups
	a.sidebarAnchor = sidebarSelection{idx: 2, groupID: "stale"}
	if _, err := a.mgr.ArchiveGroup(g.ID); err != nil {
		t.Fatal(err)
	}
	a.groupList = sidebarGroupList{}
	a.Draw()
	if a.sidebarAnchor.groupID != "" || a.sidebarAnchor.ws != 0 {
		t.Fatalf("expected empty sidebar list to clear sidebarAnchor, got %+v", a.sidebarAnchor)
	}

	// 3. Clicking the left connector of a multi-pane Child Tab selects it (no dead zone),
	// while clicking the leading caret still toggles pane expansion.
	a.setSidebarMode(sidebarSpaces)
	ws := a.mgr.ActiveWorkspace()
	a.mgr.RenameWorkspaceTab("TabOne")
	if _, err := a.mgr.SplitActive(core.SplitHorizontal, core.PaneTerminal); err != nil {
		t.Fatal(err)
	}
	a.newWorkspaceTab()
	a.mgr.RenameWorkspaceTab("TabTwo")
	a.sidebarExpanded[ws.ID] = true
	a.Draw()

	tabOneRow := -1
	for y := a.sidebarListRect.Y; y < a.sidebarListRect.Y+a.sidebarListRect.H; y++ {
		if strings.Contains(screenRegionText(scr, a.sidebarRect.X, y, a.sidebarRect.W, 1), "TabOne") {
			tabOneRow = y
			break
		}
	}
	if tabOneRow < 0 {
		t.Fatal("TabOne row not found")
	}
	// Click left tree connector at r.X+2 (where "├─ " sits).
	clickAt(a, a.sidebarRect.X+2, tabOneRow)
	_, tabs := a.mgr.WorkspaceTabs()
	if !tabs[0].Active {
		t.Fatalf("expected clicking tree connector of TabOne to select TabOne, tabs=%+v", tabs)
	}
	// Click leading ▸ caret to expand TabOne's panes.
	line := screenRegionText(scr, a.sidebarRect.X, tabOneRow, a.sidebarRect.W, 1)
	pos := strings.Index(line, "▸")
	if pos < 0 {
		t.Fatalf("expected leading ▸ caret on multi-pane TabOne row, got %q", line)
	}
	clickAt(a, a.sidebarRect.X+displayWidth(line[:pos]), tabOneRow)
	if !a.sidebarTabExpanded[sidebarTabKey{wsID: ws.ID, tabID: tabs[0].ID}] {
		t.Fatal("expected clicking leading ▸ on TabOne to expand its child panes")
	}
}

func TestSidebarScrollMultiClientIsolationAndDynamicFocusLabel(t *testing.T) {
	a, scr, _, _ := newTestApp(t, 120, 30)
	a.cfg.MultiClientMode = "independent"
	a.mirror = newMirrorScreen()
	cA := &attachedClient{id: 1, screen: scr, width: 120, height: 30}
	cB := &attachedClient{id: 2, screen: scr, width: 120, height: 30}
	a.mirror.clients = []*attachedClient{cA, cB}

	a.withClientView(cA, func() {
		a.sidebarMode = sidebarAgents
		a.sidebarScroll = 5
		a.sidebarFollowCursor = false
		a.focus = FocusSidebar
		if got := a.focusLabel(); got != "Agents" {
			t.Fatalf("client A focusLabel = %q, want Agents", got)
		}
	})
	a.withClientView(cB, func() {
		a.sidebarMode = sidebarGroups
		a.sidebarScroll = 1
		a.sidebarFollowCursor = true
		a.focus = FocusSidebar
		if got := a.focusLabel(); got != "Groups" {
			t.Fatalf("client B focusLabel = %q, want Groups", got)
		}
	})
	if cA.view.sidebarScroll != 5 || cA.view.sidebarFollowCursor {
		t.Fatalf("client A scroll state corrupted: %+v", cA.view)
	}
	if cB.view.sidebarScroll != 1 || !cB.view.sidebarFollowCursor {
		t.Fatalf("client B scroll state corrupted: %+v", cB.view)
	}

	// Bottom bar renders dynamic focus label matching active sidebar mode.
	a.setSidebarMode(sidebarSpaces)
	a.focus = FocusSidebar
	a.Draw()
	footer := screenRegionText(scr, 0, a.bottomBarRect.Y, a.bottomBarRect.W, 1)
	if !strings.Contains(footer, "Spaces") {
		t.Fatalf("expected bottom bar focus pill 'Spaces', got %q", footer)
	}
	a.setSidebarMode(sidebarAgents)
	a.Draw()
	footer = screenRegionText(scr, 0, a.bottomBarRect.Y, a.bottomBarRect.W, 1)
	if !strings.Contains(footer, "Agents") {
		t.Fatalf("expected bottom bar focus pill 'Agents', got %q", footer)
	}
}
