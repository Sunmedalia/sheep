package tui

import (
	"path/filepath"
	"strings"
	"testing"

	"dodo/internal/core"
	"github.com/gdamore/tcell/v3"
	"github.com/gdamore/tcell/v3/vt"
)

func TestWorkbenchResponsiveRoundTrip(t *testing.T) {
	a, scr, mt, _ := newTestApp(t, 180, 50)
	a.togglePane(core.PaneTerminal)
	a.Draw()
	ws := a.mgr.ActiveWorkspace()
	origin, ratio := a.canvasRect, ws.Layout.Ratio
	pane := ws.ActivePane()
	if ws.Layout.Axis != core.SplitHorizontal {
		t.Fatal("wide companion must open to the right")
	}
	for _, size := range []vt.Coord{{X: 80, Y: 24}, {X: 110, Y: 32}, {X: 140, Y: 42}, {X: 220, Y: 60}, {X: 180, Y: 50}} {
		mt.SetSize(size)
		scr.Sync()
		a.Draw()
		if (a.sidebarRect.W == 0) != (size.X < 90) {
			t.Fatalf("sidebar at %v: %+v", size, a.sidebarRect)
		}
		if a.canvasRect.W+a.sidebarRect.W != int(size.X) || a.canvasRect.H != int(size.Y)-2 {
			t.Fatalf("bad canvas at %v: %+v", size, a.canvasRect)
		}
		if ws.ActivePane() != pane || ws.Layout.Ratio != ratio {
			t.Fatalf("lost focus or ratio at %v", size)
		}
		for _, r := range a.paneRects {
			if r.H > 0 && tiledBody(r).Y+tiledBody(r).H != r.Y+r.H {
				t.Fatalf("last row lost: %+v", r)
			}
		}
	}
	if a.canvasRect != origin {
		t.Fatal("original layout not restored")
	}
	a.openCommandPalette()
	for _, it := range a.modal.Items {
		if it.Label == "Toggle Zen Mode" {
			a.dismissAllModals()
			it.Action()
			a.Draw()
			if len(a.paneRects) != 1 || a.sidebarRect.W != 0 || a.topBarRect.H != 0 || ws.ZoomedPaneID != 0 {
				t.Fatal("zen changed saved layout or left chrome")
			}
			it.Action()
			a.Draw()
			if len(a.paneRects) != 2 || a.canvasRect != origin {
				t.Fatal("zen did not restore split")
			}
			return
		}
	}
	t.Fatal("missing zen action")
}

func TestCompactCompanionAndAgentNavigation(t *testing.T) {
	a, scr, _, _ := newTestApp(t, 110, 32)
	a.togglePane(core.PaneTerminal)
	ws := a.mgr.ActiveWorkspace()
	if ws.Layout.Axis != core.SplitVertical {
		t.Fatal("compact companion should open below")
	}
	term := ws.ActivePane()
	term.SetExternalAgent(&core.ExternalAgentStatus{Agent: "codex", State: "permission"})
	a.focusKind(core.PaneAgent)
	a.SyncFocusWithActivePane()
	a.Draw()
	chooseSidebar(t, a, scr, "Agents")
	a.Draw()
	if a.sidebarMode != sidebarAgents || a.modal != nil || len(a.sidebarEntries()) != 2 {
		t.Fatal(screenText(scr))
	}
	a.focus = FocusSidebar
	a.handleSidebarKey(nil, "backtab")
	a.Draw()
	if a.sidebarMode != sidebarSpaces || len(a.sidebarEntries()) != 1 {
		t.Fatal("Spaces should only show the collapsed workspace")
	}
	a.HandleEvent(tcell.NewEventKey(tcell.KeyTab, "", tcell.ModNone))
	a.Draw()
	a.sidebarIdx = 0
	for _, e := range a.sidebarEntries() {
		if e.paneID == term.ID {
			a.handleSidebarKey(nil, "enter")
			if ws.ActivePane() != term {
				t.Fatal("selected agent did not focus terminal")
			}
			return
		}
		a.handleSidebarKey(nil, "j")
	}
	t.Fatal("missing CLI agent")
}

func TestWelcomeSelectionSurvivesLateDiscovery(t *testing.T) {
	a, scr, _, _ := newTestApp(t, 110, 32)
	if !strings.Contains(screenText(scr), "Start a session") {
		t.Fatal("missing welcome")
	}
	key := func(k tcell.Key) { a.HandleEvent(tcell.NewEventKey(k, "", tcell.ModNone)); a.Draw() }
	key(tcell.KeyDown)
	key(tcell.KeyDown)
	a.launchTools = []launchTool{{id: "codex", label: "codex", path: "relative-path-must-not-run"}}
	key(tcell.KeyEnter)
	if a.mgr.ActiveWorkspace().ActivePane().Kind != core.PaneTerminal {
		t.Fatal("late discovery changed selected action")
	}
	if got := a.fitFilePath("internal/很长的目录/preview.go", 13); !strings.HasSuffix(got, "preview.go") || displayWidth(got) > 13 {
		t.Fatalf("path label %q", got)
	}
}

func TestAgentSwitcherPrioritySearchAndFocus(t *testing.T) {
	a, scr, _, _ := newTestApp(t, 110, 32)
	first := a.mgr.ActiveWorkspace()
	running := a.mgr.FocusKind(core.PaneTerminal)
	running.SetExternalAgent(&core.ExternalAgentStatus{Agent: "codex", State: "running", Tool: "Edit"})
	_, blocked := a.mgr.CreateSharedWorkspace("backend", core.PaneTerminal)
	blocked.SetExternalAgent(&core.ExternalAgentStatus{Agent: "claude", State: "permission"})
	a.switchWorkspaceByID(first.ID)
	a.Draw()
	a.openAgentSwitcher("")
	a.Draw()
	if a.modal == nil || len(a.modal.Visible) != 3 || a.modal.Visible[0].Badge != "Approval" || a.modal.Visible[1].Badge != "Working" {
		t.Fatalf("expected approval first, then working agent:\n%s", screenText(scr))
	}
	a.modal.Input = "backend"
	a.modal.refilter()
	if len(a.modal.Visible) != 1 {
		t.Fatalf("expected one workspace match: %+v", a.modal.Visible)
	}
	a.activateModalItem(0)
	if a.mgr.ActiveWorkspace().ActivePane() != blocked {
		t.Fatal("jump did not activate blocked agent")
	}
	a.openAgentSwitcher("running")
	if a.mgr.ActiveWorkspace().ActivePane() != running {
		t.Fatal("single working agent must open directly")
	}
}

func TestAgentSwitcherOmitsShellAndRestoresHidden(t *testing.T) {
	a, _, _, _ := newTestApp(t, 140, 36)
	term := a.mgr.FocusKind(core.PaneTerminal)
	a.openAgentSwitcher("")
	if len(a.modal.Items) != 1 {
		t.Fatal("shell listed as agent")
	}
	a.dismissAllModals()
	term.SetDetectedAgent(&core.DetectedTerminalAgent{Agent: "codex", AgentName: "codex", CommandActive: true})
	a.hideActivePane()
	a.Draw()
	a.openAgentSwitcher("")
	for _, item := range a.modal.Visible {
		if item.Label == "codex" {
			if item.Badge != "Open" || !strings.Contains(item.Detail, "hidden") {
				t.Fatalf("missing status or hidden hint: %+v", item)
			}
			item.Action()
			if a.mgr.ActiveWorkspace().ActivePane() != term {
				t.Fatal("hidden terminal not restored")
			}
			return
		}
	}
	t.Fatal("missing detected agent")
}

func TestPaneToolbarNarrowZoomAndRestore(t *testing.T) {
	a, scr, _, _ := newTestApp(t, 42, 24)
	if _, err := a.mgr.SplitActive(core.SplitHorizontal, core.PaneTerminal); err != nil {
		t.Fatal(err)
	}
	// A compact single-pane viewport with a long live status retains a direct zoom button.
	term := a.mgr.ActiveWorkspace().ActivePane()
	term.SetExternalAgent(&core.ExternalAgentStatus{Agent: "codex", State: "running", Tool: "Checking dependencies"})
	a.Draw()
	r := term.Rect
	click := func(x int) {
		a.HandleEvent(tcell.NewEventMouse(x, r.Y, tcell.Button1, tcell.ModNone))
		a.HandleEvent(tcell.NewEventMouse(x, r.Y, tcell.ButtonNone, tcell.ModNone))
		a.Draw()
	}
	mx := r.X + r.W - 2*paneButtonWidth
	if ch, _, _ := scr.Get(mx, r.Y); ch != "□" {
		t.Fatal(screenText(scr))
	}
	// The right padding next to Close belongs to Zoom.
	click(mx + 1)
	if a.modal != nil || a.mgr.ActiveWorkspace().ZoomedPaneID != term.ID {
		t.Fatal("direct zoom failed")
	}
	r = term.Rect
	if glyph, st, _ := scr.Get(r.X+r.W-2*paneButtonWidth, r.Y); glyph != "❐" || st != a.styles.AccentPill {
		t.Fatal(screenText(scr))
	}
	click(r.X + r.W - 2*paneButtonWidth)
	if a.mgr.ActiveWorkspace().ZoomedPaneID != 0 {
		t.Fatal("direct restore failed")
	}
	a.zen = true
	a.ascii = true
	a.Draw()
	r = term.Rect
	if glyph, _, _ := scr.Get(r.X+r.W-2*paneButtonWidth, r.Y); glyph != "R" {
		t.Fatal(screenText(scr))
	}
	click(r.X + r.W - 2*paneButtonWidth)
	if a.zen || a.mgr.ActiveWorkspace().ZoomedPaneID != 0 {
		t.Fatal("restore should exit Zen without engaging fullscreen")
	}
}

func TestPaneToolbarIconPaddingIsClickable(t *testing.T) {
	a, scr, _, _ := newTestApp(t, 140, 40)
	r := a.topBarRect
	for x := r.X + r.W - 30; x < r.X+r.W; x++ {
		if ch, _, _ := scr.Get(x, r.Y); ch == "◫" {
			x++ // Right padding of the icon.
			a.HandleEvent(tcell.NewEventMouse(x, r.Y, tcell.Button1, tcell.ModNone))
			a.HandleEvent(tcell.NewEventMouse(x, r.Y, tcell.ButtonNone, tcell.ModNone))
			a.Draw()
			if a.modal == nil || a.modal.Title != "Split Right" || a.modal.Anchor.W != paneButtonWidth {
				t.Fatal("padding is outside the split button")
			}
			return
		}
	}
	t.Fatal("missing split icon")
}

func TestStackedPaneDivider(t *testing.T) {
	a, scr, _, _ := newTestApp(t, 110, 32)
	a.togglePane(core.PaneTerminal)
	for _, ascii := range []bool{false, true} {
		a.ascii = ascii
		a.Draw()
		d := a.dividers[0]
		row := strings.Split(screenText(scr), "\n")[d.Rect.Y]
		line := strings.Repeat(a.glyphs().h, 5)
		i := strings.Index(row, line)
		if i < 0 {
			t.Fatalf("missing divider on %q", row)
		}
		x := displayWidth(row[:i]) + 2
		if _, st, _ := scr.Get(x, d.Rect.Y); st != a.styles.BorderFocus.Background(a.paneFrameStyle(true, true).header.GetBackground()) {
			t.Fatalf("expected focused stacked divider style, got %v", st)
		}
		a.HandleEvent(tcell.NewEventMouse(x, d.Rect.Y, tcell.Button1, tcell.ModNone))
		if a.dragDivider != d.Node {
			t.Fatal("line did not start resize")
		}
		a.Draw()
		if _, st, _ := scr.Get(x, d.Rect.Y); st != a.resizeBorder().Background(a.paneFrameStyle(true, true).header.GetBackground()) {
			t.Fatalf("expected dragged stacked divider style BorderFocus on Surface, got %v", st)
		}
		a.HandleEvent(tcell.NewEventMouse(x, d.Rect.Y, tcell.ButtonNone, tcell.ModNone))
	}
}

func TestAgentUsageAlwaysVisible(t *testing.T) {
	a, scr, _, _ := newTestApp(t, 120, 40)
	p := a.mgr.ActiveWorkspace().ActivePane()
	snap := core.AgentSnapshot{LastPrompt: 84000, ContextWindow: 200000, LastCacheRead: 78000, Model: "gemini-2.5-pro", Mode: "auto", IsNative: true}
	for _, width := range []int{100, 60, 54, 32} {
		scr.Clear()
		a.clicks = nil
		footer := agentFooterHeight(width, 20)
		a.drawAgentComposer(core.Rect{Y: 12, W: width, H: 2 + footer}, p.ID, p.Agent, snap, a.agentView(p.ID), true, 0, footer)
		text := screenText(scr)
		y := 13 + footer
		row := strings.Split(text, "\n")[y]
		if !strings.Contains(row, "CTX 42%") || !strings.Contains(row, "CACHE 93%") || !strings.Contains(text, "auto") {
			t.Fatalf("width %d: %s", width, text)
		}
		effort := a.agentView(p.ID).effortRect
		ctxX := displayWidth(strings.SplitN(row, "CTX", 2)[0])
		cacheX := displayWidth(strings.SplitN(row, "CACHE", 2)[0])
		if gap := ctxX - effort.X - effort.W; effort.W == 0 || effort.Y != y || gap < 1 || gap > 2 {
			t.Fatalf("width %d: expected CTX next to effort, got %q", width, row)
		}
		for _, hit := range a.clicks {
			if hit.rect.Contains(ctxX, y) || hit.rect.Contains(cacheX, y) {
				t.Fatal("usage has a click target")
			}
		}
	}
}

func TestSidebarAgentCrossWorkspace(t *testing.T) {
	a, scr, _, _ := newTestApp(t, 140, 40)
	first := a.mgr.ActiveWorkspace()
	other, p := a.mgr.CreateSharedWorkspace("backend", core.PaneTerminal)
	p.SetExternalAgent(&core.ExternalAgentStatus{Agent: "claude", State: "permission"})
	a.switchWorkspaceByID(first.ID)
	a.Draw()
	chooseSidebar(t, a, scr, "Agents")
	a.Draw()
	if a.mgr.ActiveWorkspace() != first || a.modal != nil {
		t.Fatal("switching views changed workspace")
	}
	// Permission agent sorts ahead of idle agent, so "backend" appears on the first agent card.
	clickText(t, a, scr, a.sidebarListRect.Y+1, "backend")
	a.Draw()
	if a.mgr.ActiveWorkspace() != other || other.ActivePane() != p || a.sidebarMode != sidebarAgents {
		t.Fatal(screenText(scr))
	}
	chooseSidebar(t, a, scr, "Spaces")
	a.Draw()
	if a.sidebarMode != sidebarSpaces || a.sidebarIdx != 1 {
		t.Fatal("missing current workspace after return")
	}
}

func TestNarrowViewportPaneNavigation(t *testing.T) {
	a, scr, mt, _ := newTestApp(t, 160, 40)
	first := a.currentPane()
	a.togglePane(core.PaneTerminal)
	second := a.currentPane()
	mt.SetSize(vt.Coord{X: 55, Y: 24})
	scr.Sync()
	a.Draw()
	if len(a.paneRects) != 1 || a.currentPane() != second {
		t.Fatal("expected isolated terminal")
	}
	a.executeKeyAction("pane.nav_left")
	a.Draw()
	if a.currentPane() != first || len(a.paneRects) != 1 {
		t.Fatal("cannot navigate back to the agent in a narrow split")
	}
	a.executeKeyAction("pane.nav_right")
	if a.currentPane() != second {
		t.Fatal("cannot return to the terminal")
	}
}

func TestWelcomeWithInputHistory(t *testing.T) {
	a, scr, _, _ := newTestApp(t, 110, 32)
	v := a.agentView(a.currentPane().ID)
	v.history = []string{"previous prompt"}
	a.Draw()
	if !strings.Contains(screenText(scr), "Start a session") {
		t.Fatal("history hid the launcher")
	}
	a.HandleEvent(tcell.NewEventKey(tcell.KeyUp, "", tcell.ModNone))
	if string(v.input) != "previous prompt" {
		t.Fatal("launcher intercepted history recall")
	}
}

func TestWelcomeSelectionScopedToClient(t *testing.T) {
	a, scr, _, _ := newTestApp(t, 120, 32)
	a.cfg.MultiClientMode = "independent"
	a.mirror = newMirrorScreen()
	first := &attachedClient{id: 1, screen: scr}
	second := &attachedClient{id: 2, screen: scr}
	a.mirror.add(first)
	a.mirror.add(second)
	a.withClientView(first, func() {
		a.Draw()
		a.HandleEvent(tcell.NewEventKey(tcell.KeyDown, "", tcell.ModNone))
		if a.launcher.choice == "" {
			t.Fatal("missing first selection")
		}
	})
	a.withClientView(second, func() {
		a.Draw()
		if a.launcher.choice != "" {
			t.Fatal("second client inherited selection")
		}
	})
	a.withClientView(first, func() {
		if a.launcher.choice == "" {
			t.Fatal("second client reset selection")
		}
	})
}

func TestReviewBadgeMatchesCurrentWorkspace(t *testing.T) {
	a, scr, _, dir := newTestApp(t, 140, 40)
	first := a.currentWorkspace()
	first.Review.RecordAgentWrite(filepath.Join(dir, "main.go"), "package main\n", true, "package main\n// edited\n", "dodo")
	a.mgr.CreateSharedWorkspace("empty", core.PaneAgent)
	a.toast = ""
	a.Draw()
	bottom := func() string { return strings.Split(screenText(scr), "\n")[a.bottomBarRect.Y] }
	if strings.Contains(bottom(), "Δ1") {
		t.Fatal("empty workspace shows another workspace's change")
	}
	a.switchWorkspaceByID(first.ID)
	a.toast = ""
	a.Draw()
	clickText(t, a, scr, a.bottomBarRect.Y, "Δ1")
	if a.currentPane().Kind != core.PaneDiff || a.currentWorkspace() != first {
		t.Fatal("change badge opened the wrong diff")
	}
}

func TestSidebarDetectedAgentActivity(t *testing.T) {
	a, scr, _, _ := newTestApp(t, 140, 40)
	term := a.mgr.FocusKind(core.PaneTerminal)
	a.setSidebarMode(sidebarAgents)
	for _, tc := range []struct {
		running      bool
		glyph, label string
	}{{false, "◇", "Open"}, {true, "◆", "Active"}} {
		term.SetDetectedAgent(&core.DetectedTerminalAgent{Agent: "pi", AgentName: "pi", CommandActive: true, Running: tc.running})
		a.Draw()
		found := false
		for _, line := range strings.Split(screenText(scr), "\n") {
			if strings.Contains(line, tc.glyph+"  pi") && strings.Contains(line, tc.label) {
				found = true
			}
		}
		if !found {
			t.Fatalf("missing Pi status %s:\n%s", tc.label, screenText(scr))
		}
	}
}

func TestFocusedTiledPaneRoundedCorners(t *testing.T) {
	a, scr, _, _ := newTestApp(t, 140, 40)
	// Hide sidebar so the left pane sits flush against the left screen edge.
	a.sidebarOpen = false
	a.sidebarManual = true

	leftPane := a.currentPane()
	topRight, err := a.mgr.SplitActive(core.SplitHorizontal, core.PaneTerminal)
	if err != nil {
		t.Fatal(err)
	}
	bottomRight, err := a.mgr.SplitActive(core.SplitVertical, core.PaneTerminal)
	if err != nil {
		t.Fatal(err)
	}

	cell := func(x, y int) (string, tcell.Style) {
		ch, st, _ := scr.Get(x, y)
		if ch == "" {
			ch = " "
		}
		return ch, st
	}
	checkCorners := func(name string, r core.Rect, wantTL, wantTR, wantBL, wantBR string) {
		t.Helper()
		tl, _ := cell(r.X, r.Y)
		tr, _ := cell(r.X+r.W-1, r.Y)
		bl, _ := cell(r.X, r.Y+r.H-1)
		br, _ := cell(r.X+r.W-1, r.Y+r.H-1)
		if tl != wantTL || tr != wantTR || bl != wantBL || br != wantBR {
			t.Fatalf("%s corners = (%q, %q, %q, %q), want (%q, %q, %q, %q)",
				name, tl, tr, bl, br, wantTL, wantTR, wantBL, wantBR)
		}
	}

	// Bottom-right focused: top horizontal divider gets ╭ and ╮ in BorderFocus;
	// bottom-left has no horizontal divider so it stays a straight │ in BorderFocus.
	a.focusPane(bottomRight.ID)
	a.SyncFocusWithActivePane()
	a.Draw()
	checkCorners("bottomRight focused", bottomRight.Rect, "╭", "╮", "│", " ")
	checkCorners("topRight unfocused", topRight.Rect, "│", " ", "│", " ")
	if _, st := cell(bottomRight.Rect.X, bottomRight.Rect.Y); st != a.styles.BorderFocus.Background(a.paneFrameStyle(true, true).header.GetBackground()) {
		t.Fatalf("expected top-left corner style BorderFocus on Surface, got %v", st)
	}
	if _, st := cell(bottomRight.Rect.X, bottomRight.Rect.Y+bottomRight.Rect.H-1); st != a.styles.BorderFocus {
		t.Fatalf("expected bottom-left vertical border style BorderFocus, got %v", st)
	}

	// ASCII fallback renders '+' at the horizontal divider corners and '|' on straight vertical edge.
	a.ascii = true
	a.Draw()
	checkCorners("bottomRight focused ASCII", bottomRight.Rect, "+", "+", "|", " ")
	a.ascii = false

	// Top-right focused: both top header line and bottom horizontal divider (y=r.Y+r.H)
	// get rounded corners (╭ / ╮ on top, ╰ / ╯ on bottom divider).
	a.focusPane(topRight.ID)
	a.SyncFocusWithActivePane()
	a.Draw()
	checkCorners("topRight focused own rect", topRight.Rect, "╭", "╮", "│", " ")
	if bl, st := cell(topRight.Rect.X, bottomRight.Rect.Y); bl != "╰" || st != a.styles.BorderFocus.Background(a.palette.Surface) {
		t.Fatalf("expected connected bottom-left ╰ on divider row, got (%q, %v)", bl, st)
	}
	if br, st := cell(topRight.Rect.X+topRight.Rect.W-1, bottomRight.Rect.Y); br != "╯" || st != a.styles.BorderFocus.Background(a.palette.Surface) {
		t.Fatalf("expected connected bottom-right ╯ on divider row, got (%q, %v)", br, st)
	}

	// Left pane focused (no sidebar): top header line gets ╭ at TL and ╮ on the shared
	// right vertical line (midX); bottom has no horizontal divider so midX stays straight │.
	a.focusPane(leftPane.ID)
	a.SyncFocusWithActivePane()
	a.Draw()
	checkCorners("leftPane focused own rect", leftPane.Rect, "╭", " ", " ", " ")
	midX := leftPane.Rect.X + leftPane.Rect.W
	if tr, st := cell(midX, leftPane.Rect.Y); tr != "╮" || st != a.styles.BorderFocus.Background(a.palette.Surface) {
		t.Fatalf("expected connected top-right ╮ on middle vertical line, got (%q, %v)", tr, st)
	}
	if br, st := cell(midX, leftPane.Rect.Y+leftPane.Rect.H-1); br != "│" || st != a.styles.BorderFocus {
		t.Fatalf("expected straight highlighted bottom │ on middle vertical line, got (%q, %v)", br, st)
	}

	// Zen mode (single borderless pane): leave the outer edges clear.
	a.zen = true
	a.Draw()
	checkCorners("zen single pane", leftPane.Rect, " ", " ", " ", " ")
}

func TestSinglePaneNoTopLineOrSidebarHighlight(t *testing.T) {
	a, scr, _, _ := newTestApp(t, 140, 40)
	a.Draw()

	borderX := a.canvasRect.X
	topY := a.canvasRect.Y
	midY := a.canvasRect.Y + 3
	botY := a.canvasRect.Y + a.canvasRect.H - 1
	checkSinglePane := func(label string) {
		t.Helper()
		if ch, st, _ := scr.Get(borderX, topY); ch != "│" || st != a.styles.Border {
			t.Fatalf("%s: expected unhighlighted top border │, got (%q, %v)", label, ch, st)
		}
		if ch, st, _ := scr.Get(borderX, midY); ch != "│" || st != a.styles.Border {
			t.Fatalf("%s: expected unhighlighted mid border │, got (%q, %v)", label, ch, st)
		}
		if ch, st, _ := scr.Get(borderX, botY); ch != "│" || st != a.styles.Border {
			t.Fatalf("%s: expected unhighlighted bottom border │, got (%q, %v)", label, ch, st)
		}
		if ch, _, _ := scr.Get(borderX+1, topY); ch == "─" {
			t.Fatalf("%s: expected no top line ─ on single pane header, got %q", label, ch)
		}
		if ch, _, _ := scr.Get(borderX+30, topY); ch == "─" {
			t.Fatalf("%s: expected no top line ─ across single pane header, got %q", label, ch)
		}
	}

	// 1 pane: no top line and no highlight on the sidebar border.
	checkSinglePane("single pane")

	// Clicking the sidebar while only 1 pane exists also keeps the border unhighlighted.
	a.HandleEvent(tcell.NewEventMouse(3, topY+2, tcell.Button1, tcell.ModNone))
	a.HandleEvent(tcell.NewEventMouse(3, topY+2, tcell.ButtonNone, tcell.ModNone))
	a.Draw()
	if a.focus != FocusSidebar {
		t.Fatal("expected sidebar click to focus sidebar")
	}
	checkSinglePane("single pane sidebar focused")

	// 2 panes: top line appears and focused pane border is highlighted with top corners.
	right, err := a.mgr.SplitActive(core.SplitHorizontal, core.PaneTerminal)
	if err != nil {
		t.Fatal(err)
	}
	a.SyncFocusWithActivePane()
	a.Draw()
	if ch, st, _ := scr.Get(right.Rect.X, right.Rect.Y); ch != "╭" || st != a.styles.BorderFocus.Background(a.styles.Surface.GetBackground()) {
		t.Fatalf("two panes: expected highlighted ╭ on focused pane, got (%q, %v)", ch, st)
	}
	if ch, st, _ := scr.Get(right.Rect.X+1, right.Rect.Y); ch != "─" || st != a.styles.BorderFocus.Background(a.styles.Surface.GetBackground()) {
		t.Fatalf("two panes: expected highlighted top line ─ on focused pane, got (%q, %v)", ch, st)
	}

	// Closing back to 1 pane suppresses both the top line and sidebar border highlight again.
	a.mgr.ClosePane(right.ID)
	a.Draw()
	checkSinglePane("back to single pane")
}

func TestVerticalAndSidebarDividerDragHighlight(t *testing.T) {
	a, scr, _, _ := newTestApp(t, 140, 40)
	topRight, err := a.mgr.SplitActive(core.SplitHorizontal, core.PaneTerminal)
	if err != nil {
		t.Fatal(err)
	}
	bottomRight, err := a.mgr.SplitActive(core.SplitVertical, core.PaneTerminal)
	if err != nil {
		t.Fatal(err)
	}
	a.Draw()

	// Find the vertical split divider (SplitHorizontal).
	var vDiv *core.Divider
	for i := range a.dividers {
		if a.dividers[i].Axis == core.SplitHorizontal {
			vDiv = &a.dividers[i]
			break
		}
	}
	if vDiv == nil {
		t.Fatal("missing SplitHorizontal divider")
	}
	borderX := topRight.Rect.X
	topMidY := topRight.Rect.Y + 2
	botMidY := bottomRight.Rect.Y + 2

	// Before drag: vertical border uses normal Border style.
	if _, st, _ := scr.Get(borderX, topMidY); st != a.styles.Border {
		t.Fatalf("expected idle vertical border style %v, got %v", a.styles.Border, st)
	}

	// Press on vertical divider: both stacked right panes highlight their shared vertical border.
	a.HandleEvent(tcell.NewEventMouse(borderX, topMidY, tcell.Button1, tcell.ModNone))
	if a.dragDivider != vDiv.Node {
		t.Fatal("vertical border press did not start divider drag")
	}
	a.Draw()
	if _, st, _ := scr.Get(borderX, topRight.Rect.Y); st != a.resizeBorder().Background(a.palette.Surface) {
		t.Fatalf("expected top-right header border highlighted during vertical drag, got %v", st)
	}
	if _, st, _ := scr.Get(borderX, topMidY); st != a.resizeBorder() {
		t.Fatalf("expected top-right vertical border highlighted during drag, got %v", st)
	}
	if _, st, _ := scr.Get(borderX, botMidY); st != a.resizeBorder() {
		t.Fatalf("expected bottom-right vertical border highlighted during drag, got %v", st)
	}

	// Release restores normal Border style.
	a.HandleEvent(tcell.NewEventMouse(borderX, topMidY, tcell.ButtonNone, tcell.ModNone))
	a.Draw()
	if _, st, _ := scr.Get(borderX, topMidY); st != a.styles.Border {
		t.Fatalf("expected vertical border style restored after release, got %v", st)
	}

	// Sidebar vertical border also highlights while dragged and restores on release.
	sideX := a.canvasRect.X
	sideY := a.canvasRect.Y + 2
	a.HandleEvent(tcell.NewEventMouse(sideX, sideY, tcell.Button1, tcell.ModNone))
	if !a.dragSidebar {
		t.Fatal("sidebar border press did not start sidebar drag")
	}
	a.Draw()
	assertNoResizeCorners(t, scr, a.canvasRect)
	if _, st, _ := scr.Get(sideX, sideY); st != a.resizeBorder() {
		t.Fatalf("expected sidebar vertical border highlighted during drag, got %v", st)
	}
	sideX += 5
	a.HandleEvent(tcell.NewEventMouse(sideX, sideY, tcell.Button1, tcell.ModNone))
	a.Draw()
	assertNoResizeCorners(t, scr, a.canvasRect)
	a.HandleEvent(tcell.NewEventMouse(sideX, sideY, tcell.ButtonNone, tcell.ModNone))
	a.Draw()
	if ch, _, _ := scr.Get(bottomRight.Rect.X, bottomRight.Rect.Y); ch != "╭" {
		t.Fatalf("expected focus corner after sidebar release, got %q", ch)
	}
	if _, st, _ := scr.Get(sideX, sideY); st != a.styles.Border {
		t.Fatalf("expected sidebar vertical border restored after release, got %v", st)
	}
}

func TestFocusedPaneCornersTJunctionAndDragSwap(t *testing.T) {
	// 1. Top split (T1 | T2) above a full-width bottom pane B:
	//    - Long title on B crossing the T-junction column must not be overwritten.
	//    - Short title on B allows connected ╯, and dragging T1|T2 highlights that corner.
	a, scr, _, _ := newTestApp(t, 120, 36)
	a.sidebarOpen = false
	a.sidebarManual = true

	topLeft := a.currentPane()
	bottomWide, err := a.mgr.SplitActive(core.SplitVertical, core.PaneTerminal)
	if err != nil {
		t.Fatal(err)
	}
	a.focusPane(topLeft.ID)
	a.SyncFocusWithActivePane()
	topRight, err := a.mgr.SplitActive(core.SplitHorizontal, core.PaneTerminal)
	if err != nil {
		t.Fatal(err)
	}
	// Make topLeft narrow (ratio 0.2) so bottomWide's long custom title crosses midX.
	ws := a.currentWorkspace()
	if parent := ws.Layout.ParentOf(topLeft.ID); parent != nil {
		parent.Ratio = 0.2
	}
	longTitle := "bottom-pane-title-long-enough-to-cross-t-junction"
	a.mgr.RenamePane(bottomWide.ID, longTitle)
	a.focusPane(topLeft.ID)
	a.SyncFocusWithActivePane()
	a.Draw()

	midX := topLeft.Rect.X + topLeft.Rect.W
	if ch, _, _ := scr.Get(midX, bottomWide.Rect.Y); ch == "╯" {
		t.Fatalf("bottom T-junction corner overwrote bottom pane title at (%d,%d)", midX, bottomWide.Rect.Y)
	}

	// With a short title on B, the T-junction cell is border space -> ╯ connects and
	// highlights in BorderFocus when dragging the vertical T1|T2 divider.
	a.mgr.RenamePane(bottomWide.ID, "bot")
	a.Draw()
	if ch, _, _ := scr.Get(midX, bottomWide.Rect.Y); ch != "╯" {
		t.Fatalf("expected connected ╯ on unobstructed T-junction at (%d,%d), got %q", midX, bottomWide.Rect.Y, ch)
	}
	a.HandleEvent(tcell.NewEventMouse(midX, topRight.Rect.Y+2, tcell.Button1, tcell.ModNone))
	a.Draw()
	if _, st, _ := scr.Get(midX, bottomWide.Rect.Y); st != a.resizeBorder().Background(a.palette.Surface) {
		t.Fatalf("expected bottom T-junction corner highlighted during vertical drag, got %v", st)
	}
	a.HandleEvent(tcell.NewEventMouse(midX, topRight.Rect.Y+2, tcell.ButtonNone, tcell.ModNone))

	// 2. Left split (TL / BL) next to full-height right pane R:
	//    Dragging TL/BL horizontal divider connects to the right divider with ┤.
	a2, scr2, _, _ := newTestApp(t, 120, 36)
	a2.sidebarOpen = false
	a2.sidebarManual = true
	leftTop := a2.currentPane()
	if _, err := a2.mgr.SplitActive(core.SplitHorizontal, core.PaneTerminal); err != nil {
		t.Fatal(err)
	}
	a2.focusPane(leftTop.ID)
	a2.SyncFocusWithActivePane()
	leftBot, err := a2.mgr.SplitActive(core.SplitVertical, core.PaneTerminal)
	if err != nil {
		t.Fatal(err)
	}
	a2.focusPane(leftBot.ID)
	a2.SyncFocusWithActivePane()
	a2.Draw()
	hDivX := leftBot.Rect.X + leftBot.Rect.W - 20
	a2.HandleEvent(tcell.NewEventMouse(hDivX, leftBot.Rect.Y, tcell.Button1, tcell.ModNone))
	a2.Draw()
	rightT := leftBot.Rect.X + leftBot.Rect.W
	if ch, st, _ := scr2.Get(rightT, leftBot.Rect.Y); ch != "┤" || st != a2.resizeBorder() {
		t.Fatalf("expected right T-junction ┤ highlighted in BorderFocus during horizontal drag, got (%q, %v)", ch, st)
	}
	a2.HandleEvent(tcell.NewEventMouse(hDivX, leftBot.Rect.Y, tcell.ButtonNone, tcell.ModNone))

	// 3. Pane drag-swap always places rounded corners on dragTarget regardless of leaf order.
	a2.focusPane(leftBot.ID)
	a2.SyncFocusWithActivePane()
	a2.dragPane = &paneDragState{
		wsID:         a2.curView.WSID,
		tabID:        a2.curView.TabID,
		paneID:       leftBot.ID, // drawn AFTER leftTop in LeafIDs
		dragging:     true,
		targetPaneID: leftTop.ID, // drawn BEFORE leftBot in LeafIDs
	}
	a2.Draw()
	if ch, _, _ := scr2.Get(leftTop.Rect.X+leftTop.Rect.W, leftBot.Rect.Y); ch != "╯" {
		t.Fatalf("expected dragTarget (leftTop) to own bottom-right rounded corner ╯ on horizontal divider, got %q", ch)
	}
	if ch, _, _ := scr2.Get(leftBot.Rect.X+leftBot.Rect.W, leftBot.Rect.Y+leftBot.Rect.H-1); ch != "│" {
		t.Fatalf("expected dragSource (leftBot) not to steal corners from dragTarget, got %q", ch)
	}
}

func TestFocusedSidebarRoundedCorners(t *testing.T) {
	a, scr, _, _ := newTestApp(t, 140, 40)
	if a.sidebarRect.W == 0 {
		t.Fatal("expected sidebar open at width 140")
	}

	// Split vertically so two stacked panes share the sidebar divider line.
	bottomPane, err := a.mgr.SplitActive(core.SplitVertical, core.PaneTerminal)
	if err != nil {
		t.Fatal(err)
	}
	a.Draw()

	borderX := a.canvasRect.X
	topY := a.sidebarRect.Y
	botY := a.sidebarRect.Y + a.sidebarRect.H - 1
	cell := func(x, y int) (string, tcell.Style) {
		ch, st, _ := scr.Get(x, y)
		if ch == "" {
			ch = " "
		}
		return ch, st
	}

	// While bottomPane is focused, only its top horizontal divider gets a rounded corner ╭;
	// bottom-left has no horizontal divider so it stays straight │.
	if ch, _ := cell(borderX, bottomPane.Rect.Y); ch != "╭" {
		t.Fatalf("expected pane-facing top-left ╭ while pane focused, got %q", ch)
	}
	if ch, st := cell(borderX, botY); ch != "│" || st != a.styles.BorderFocus {
		t.Fatalf("expected straight highlighted bottom-left │ while pane focused, got (%q, %v)", ch, st)
	}

	// A workspace click must keep focus in the sidebar after switching.
	a.HandleEvent(tcell.NewEventMouse(3, topY+2, tcell.Button1, tcell.ModNone))
	a.HandleEvent(tcell.NewEventMouse(3, topY+2, tcell.ButtonNone, tcell.ModNone))
	a.Draw()
	if a.focus != FocusSidebar {
		t.Fatal("workspace click did not focus sidebar")
	}
	if tr, st := cell(borderX, topY); tr != "│" || st != a.styles.BorderFocus.Background(a.palette.Surface) {
		t.Fatalf("expected highlighted sidebar top │ on Surface, got (%q, %v)", tr, st)
	}
	if br, st := cell(borderX, botY); br != "│" || st != a.styles.BorderFocus {
		t.Fatalf("expected highlighted sidebar bottom │ in BorderFocus, got (%q, %v)", br, st)
	}
	if mid, _ := cell(borderX, bottomPane.Rect.Y); mid != "│" {
		t.Fatalf("expected stacked divider junction to remain │ when sidebar focused, got %q", mid)
	}
	if tl, _ := cell(a.sidebarRect.X, topY); tl == "╭" || tl == "╮" {
		t.Fatalf("expected no corner on screen-edge sidebar left column, got %q", tl)
	}
	if bl, _ := cell(a.sidebarRect.X, botY); bl == "╰" || bl == "╯" {
		t.Fatalf("expected no corner on screen-edge sidebar bottom-left, got %q", bl)
	}

	// ASCII fallback uses '|' on the straight sidebar vertical border.
	a.ascii = true
	a.Draw()
	if tr, _ := cell(borderX, topY); tr != "|" {
		t.Fatalf("expected ASCII '|' at sidebar top-right, got %q", tr)
	}
	if br, _ := cell(borderX, botY); br != "|" {
		t.Fatalf("expected ASCII '|' at sidebar bottom-right, got %q", br)
	}
	a.ascii = false

	// Dragging replaces both rounded ends with a straight resize guide.
	a.HandleEvent(tcell.NewEventMouse(borderX, topY+2, tcell.Button1, tcell.ModNone))
	if !a.dragSidebar {
		t.Fatal("expected sidebar drag to start")
	}
	a.Draw()
	if tr, st := cell(borderX, topY); tr != "│" || st != a.resizeBorder().Background(a.palette.Surface) {
		t.Fatalf("expected dragged sidebar top │ in BorderFocus on Surface, got (%q, %v)", tr, st)
	}
	if br, st := cell(borderX, botY); br != "│" || st != a.resizeBorder() {
		t.Fatalf("expected dragged sidebar bottom │ in BorderFocus, got (%q, %v)", br, st)
	}
	a.HandleEvent(tcell.NewEventMouse(borderX, topY+2, tcell.ButtonNone, tcell.ModNone))

	// Opening a modal or formModal suppresses sidebar focus corners.
	a.modal = &Modal{Title: "Test"}
	a.Draw()
	if ch, _ := cell(borderX, topY); ch != "│" {
		t.Fatalf("expected │ at top divider while modal is open, got %q", ch)
	}
	if ch, _ := cell(borderX, botY); ch != "│" {
		t.Fatalf("expected │ at bottom divider while modal is open, got %q", ch)
	}
	a.modal = nil

	a.formModal = &FormModal{Title: "Test Form"}
	a.Draw()
	if ch, _ := cell(borderX, topY); ch != "│" {
		t.Fatalf("expected │ at top divider while formModal is open, got %q", ch)
	}
	if ch, _ := cell(borderX, botY); ch != "│" {
		t.Fatalf("expected │ at bottom divider while formModal is open, got %q", ch)
	}
	a.formModal = nil
}

func assertNoResizeCorners(t *testing.T, scr tcell.Screen, r core.Rect) {
	t.Helper()
	for y := r.Y; y < r.Y+r.H; y++ {
		for x := r.X; x < r.X+r.W; x++ {
			ch, _, _ := scr.Get(x, y)
			switch ch {
			case "╭", "╮", "╰", "╯":
				t.Fatalf("unexpected corner %q during resize at (%d,%d)", ch, x, y)
			}
		}
	}
}

func TestMovingDividerKeepsJunctionConnected(t *testing.T) {
	for _, vertical := range []bool{true, false} {
		name := "horizontal"
		first, second := core.SplitVertical, core.SplitHorizontal
		if vertical {
			name = "vertical"
			first, second = second, first
		}
		t.Run(name, func(t *testing.T) {
			a, scr, _, _ := newTestApp(t, 160, 44)
			a.sidebarOpen = false
			a.sidebarManual = true
			if _, err := a.mgr.SplitActive(first, core.PaneTerminal); err != nil {
				t.Fatal(err)
			}
			p, err := a.mgr.SplitActive(second, core.PaneTerminal)
			if err != nil {
				t.Fatal(err)
			}
			a.Draw()
			x, y := p.Rect.X, p.Rect.Y
			dx, dy := 1, 0
			want := "─┬─"
			if vertical {
				dx, dy = 0, 1
				want = "│├│"
			}
			mouse := func(b tcell.ButtonMask) {
				a.HandleEvent(tcell.NewEventMouse(x-16*dx, y+3*dy, b, tcell.ModNone))
				a.Draw()
			}
			mouse(tcell.Button1)
			assertNoResizeCorners(t, scr, a.canvasRect)
			x += 6 * dy
			y += 3 * dx
			mouse(tcell.Button1)
			assertNoResizeCorners(t, scr, a.canvasRect)
			if p.Rect.X != x || p.Rect.Y != y {
				t.Fatalf("divider did not follow pointer %d,%d: %+v", x, y, p.Rect)
			}
			var got string
			for i := -1; i <= 1; i++ {
				ch, _, _ := scr.Get(x+i*dx, y+i*dy)
				got += ch
			}
			if got != want {
				t.Fatalf("drag: got %q, want %q", got, want)
			}
			mouse(tcell.ButtonNone)
			if ch, _, _ := scr.Get(x, y); ch != "╭" {
				t.Fatalf("release: got %q", ch)
			}
		})
	}
}

func TestSidebarPointerFocusAndCollapsedEdge(t *testing.T) {
	a, scr, _, _ := newTestApp(t, 140, 40)
	left := a.currentPane()
	right, err := a.mgr.SplitActive(core.SplitHorizontal, core.PaneTerminal)
	if err != nil {
		t.Fatal(err)
	}
	a.Draw()
	click := func(x, y int) {
		for _, button := range []tcell.ButtonMask{tcell.Button1, tcell.ButtonNone} {
			a.HandleEvent(tcell.NewEventMouse(x, y, button, tcell.ModNone))
		}
		a.Draw()
	}
	x, y := a.canvasRect.X, a.canvasRect.Y
	check := func(x, y int, want string) {
		t.Helper()
		ch, _, _ := scr.Get(x, y)
		if ch == "" {
			ch = " "
		}
		if ch != want {
			t.Fatalf("cell %d,%d got %q want %q", x, y, ch, want)
		}
	}
	for _, row := range []int{y + 15, y + 1} {
		click(4, row)
		if a.focus != FocusSidebar {
			t.Fatalf("expected sidebar focus after clicking row %d", row)
		}
		check(x, y, "│")
		check(x, y+a.canvasRect.H-1, "│")
		click(x+4, y+3)
		if a.focus == FocusSidebar {
			t.Fatalf("expected pane focus after clicking canvas")
		}
		check(x, y, "╭")
		check(x, y+a.canvasRect.H-1, "│")
	}
	click(4, y+15)
	a.toggleSidebar()
	a.Draw()
	click(right.Rect.X+4, y+3)
	click(left.Rect.X+4, y+3)
	check(left.Rect.X, y, "╭")
	check(right.Rect.X, y, "╮")
}

func TestVerticalDividerFrames(t *testing.T) {
	a, scr, mt, _ := newTestApp(t, 140, 40)
	left := a.currentPane()
	right, err := a.mgr.SplitActive(core.SplitHorizontal, core.PaneTerminal)
	if err != nil {
		t.Fatal(err)
	}
	a.Draw()
	for _, p := range []*core.Pane{right, left} {
		a.focusPane(p.ID)
		a.SyncFocusWithActivePane()
		a.Draw()
		start := right.Rect.X
		for _, x := range []int{start, start + 1, start + 2, start + 13, start - 17, start - 5, start + 2, start} {
			a.HandleEvent(tcell.NewEventMouse(x, 10, tcell.Button1, tcell.ModNone))
			a.Draw()
			assertNoResizeCorners(t, scr, a.canvasRect)
			for y := a.canvasRect.Y; y < a.canvasRect.Y+a.canvasRect.H; y++ {
				const want = "│"
				ch, _, _ := scr.Get(x, y)
				rendered := mt.GetCell(vt.Coord{X: vt.Col(x), Y: vt.Row(y)}).C
				if ch != want || rendered != want {
					t.Fatalf("at %d,%d got screen %q terminal %q expected %q", x, y, ch, rendered, want)
				}
			}
		}
		a.HandleEvent(tcell.NewEventMouse(start, 10, tcell.ButtonNone, tcell.ModNone))
		a.Draw()
		wantTop := "╭"
		if p == left {
			wantTop = "╮"
		}
		r := a.canvasRect
		first, firstSt, _ := scr.Get(start, r.Y)
		last, lastSt, _ := scr.Get(start, r.Y+r.H-1)
		if first != wantTop || last != "│" || firstSt.GetForeground() != a.palette.BorderFocus || lastSt.GetForeground() != a.palette.BorderFocus {
			t.Fatalf("after release got (%q, %v) (%q, %v), want %q and straight highlighted │", first, firstSt, last, lastSt, wantTop)
		}
	}
}

func TestHorizontalDividerFrames(t *testing.T) {
	a, _, mt, _ := newTestApp(t, 140, 40)
	bottom, err := a.mgr.SplitActive(core.SplitVertical, core.PaneTerminal)
	if err != nil {
		t.Fatal(err)
	}
	a.mgr.RenamePane(bottom.ID, "中文面板")
	a.Draw()
	r := bottom.Rect
	x := r.X + r.W/2
	header := func(y int) string {
		var b strings.Builder
		for col := r.X; col < r.X+r.W; {
			cell := mt.GetCell(vt.Coord{X: vt.Col(col), Y: vt.Row(y)})
			// Unpainted default cells and explicitly cleared cells both occupy a space.
			// Wide characters already advance past their continuation cells below.
			if cell.C == "" {
				b.WriteByte(' ')
			} else {
				b.WriteString(cell.C)
			}
			col += max(1, cell.W)
		}
		return b.String()
	}
	before := header(r.Y)
	if !strings.Contains(before, "中文面板") || !strings.Contains(before, "×") {
		t.Fatalf("missing title or controls: %q", before)
	}
	for _, y := range []int{r.Y, r.Y + 1, r.Y + 4, r.Y - 3} {
		a.HandleEvent(tcell.NewEventMouse(x, y, tcell.Button1, tcell.ModNone))
		a.Draw()
		for col := r.X; col < r.X+r.W; col++ {
			rendered := mt.GetCell(vt.Coord{X: vt.Col(col), Y: vt.Row(y)}).C
			if rendered != "─" {
				t.Fatalf("horizontal guide broken at %d,%d: %q", col, y, rendered)
			}
		}
	}
	a.HandleEvent(tcell.NewEventMouse(x, r.Y-3, tcell.ButtonNone, tcell.ModNone))
	a.Draw()
	if after := header(r.Y - 3); after != before {
		t.Fatalf("header after release %q, want %q", after, before)
	}
}

func TestAgentUsageNarrowSplit(t *testing.T) {
	a, scr, _, _ := newTestApp(t, 120, 40)
	p := a.mgr.ActiveWorkspace().ActivePane()
	v := a.agentView(p.ID)
	snap := core.AgentSnapshot{LastPrompt: 200000, ContextWindow: 200000, LastCacheRead: 200000, Model: "very-long-custom-model-id", Mode: "bypass", ReasoningEffort: "medium", IsNative: true}
	for _, footer := range []int{1, 2} {
		scr.Clear()
		a.drawAgentComposer(core.Rect{Y: 12, W: 31, H: 2 + footer}, p.ID, p.Agent, snap, v, true, 0, footer)
		row := strings.Split(screenText(scr), "\n")[13+footer]
		if strings.Count(row, "100%") != 2 || footer == 2 && v.effortRect.W == 0 {
			t.Fatalf("footer=%d: missing metrics or effort in %q", footer, row)
		}
	}
}

func TestCompletionReturnButton(t *testing.T) {
	for _, tc := range []struct {
		width int
		theme string
	}{{140, "github-dark"}, {40, "github-light"}} {
		t.Run(tc.theme, func(t *testing.T) {
			a, scr, _, _ := newTestApp(t, tc.width, 32)
			a.SetTheme(tc.theme, false)
			origin := a.currentPane()
			_, target := a.mgr.CreateSharedWorkspaceIn("other", core.PaneAgent, false)
			a.attention.ensureInit()
			a.attention.unreadDone[target.ID] = true
			a.openAgentSwitcher("done")
			if a.currentPane() != target {
				t.Fatal("did not focus completion")
			}
			a.jumpToCompletedAgent(target.ID)
			a.Toast("Another notification")
			a.Draw()
			clickText(t, a, scr, a.bottomBarRect.Y, "Back")
			if a.currentPane() != origin || a.paneReturn.from != 0 {
				t.Fatal("did not return to original pane")
			}
		})
	}
}

func TestReturnAfterSourceClosed(t *testing.T) {
	a, _, _, _ := newTestApp(t, 100, 32)
	_, target := a.mgr.CreateSharedWorkspaceIn("target", core.PaneAgent, false)
	source, _ := a.mgr.CreateSharedWorkspace("source", core.PaneTerminal)
	a.jumpToCompletedAgent(target.ID)
	if err := a.mgr.CloseWorkspace(source.ID); err != nil {
		t.Fatal(err)
	}
	a.returnFromNotification()
	if a.currentPane() != target || a.toast != "Previous pane closed" || a.paneReturn.from != 0 {
		t.Fatal("stale return target not handled")
	}
}

func TestZenPermissionReturnShortcut(t *testing.T) {
	a, _, _, _ := newTestApp(t, 100, 32)
	origin := a.currentPane()
	_, target := a.mgr.CreateSharedWorkspaceIn("other", core.PaneTerminal, false)
	target.SetExternalAgent(&core.ExternalAgentStatus{Agent: "claude", State: "permission", Message: "Approve command"})
	a.zen = true
	a.Draw()
	chord := func(key tcell.Key, text string) {
		a.HandleEvent(tcell.NewEventKey(tcell.KeyNUL, "", tcell.ModCtrl))
		a.HandleEvent(tcell.NewEventKey(key, text, tcell.ModNone))
		a.Draw()
	}
	chord(tcell.KeyRune, "p")
	if a.currentPane() != target || a.bottomBarRect.H != 0 {
		t.Fatal("expected permission target with no bottom bar")
	}
	chord(tcell.KeyBackspace2, "")
	if !a.zen || a.currentPane() != origin || a.paneReturn.from != 0 {
		t.Fatal("shortcut did not return in Zen mode")
	}
	chord(tcell.KeyRune, "p")
	a.focusAgentPane(origin.ID)
	a.Draw()
	if a.paneReturn.from != 0 {
		t.Fatal("manual focus change in Zen mode left a stale return")
	}
}

func chooseSidebar(t *testing.T, a *App, scr tcell.Screen, label string) {
	t.Helper()
	row := screenRegionText(scr, a.sidebarRect.X, a.sidebarRect.Y, a.sidebarRect.W, 1)
	singular := strings.TrimSuffix(label, "s")
	if strings.Contains(row, label) {
		clickText(t, a, scr, a.sidebarRect.Y, label)
		return
	}
	if singular != label && strings.Contains(row, singular) {
		clickText(t, a, scr, a.sidebarRect.Y, singular)
		return
	}
	clickText(t, a, scr, a.sidebarRect.Y, sidebarNames[a.sidebarMode])
	a.Draw()
	if a.modal == nil || !a.modal.Dropdown {
		t.Fatal("expected sidebar menu")
	}
	for i, it := range a.modal.Visible {
		if it.Label == label {
			clickText(t, a, scr, a.modal.itemRect.Y+i, label)
			return
		}
	}
	t.Fatal("missing sidebar option", label)
}
