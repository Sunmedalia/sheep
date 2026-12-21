package tui

import (
	"strings"
	"testing"

	"dodo/internal/config"
	"dodo/internal/core"
	"github.com/gdamore/tcell/v3"
)

func TestPaneToolbarResponsiveTargets(t *testing.T) {
	a, s, _, _ := newTestApp(t, 170, 28)
	id := a.currentPane().ID
	for _, ascii := range []bool{false, true} {
		a.ascii = ascii
		for _, w := range []int{8, 14, 15, 16, 17, 24, 25, 26, 40, 60, 80, 120, 160} {
			r := core.Rect{X: 2, Y: 3, W: w, H: 15}
			a.clicks = nil
			s.Clear()
			bar := a.layoutPaneToolbar(r, id, "", true, true)
			a.drawPaneToolbar(r, id, bar)
			want := 1
			if w >= 16 {
				want++
			}
			if w >= 25 {
				want += 2
			}
			if len(a.clicks) != want {
				t.Fatalf("width %d: %d targets, want %d", w, len(a.clicks), want)
			}
			line := screenRegionText(s, r.X, r.Y, w, 1)
			if strings.ContainsAny(line, "…+") {
				t.Fatalf("unexpected layout menu: %q", line)
			}
			for i, c := range a.clicks {
				if c.rect.W != 3 || c.rect.X < r.X || c.rect.X+3 > r.X+w-1 {
					t.Fatal(c.rect)
				}
				if i > 0 && c.rect.X != a.clicks[i-1].rect.X+paneButtonWidth {
					t.Fatalf("width %d: uneven button spacing: %q", w, line)
				}
			}
			last := a.clicks[want-1].rect
			if last.X != r.X+w-4 {
				t.Fatalf("close target misplaced: %q", line)
			}
			if got := a.layoutPaneToolbar(r, id, "", false, true); got.width != 3 || got.zoom || got.split {
				t.Fatal(got)
			}
		}
	}
}

func TestPaneToolbarSplitAnchorSurvivesBadgeGrowth(t *testing.T) {
	a, s, _, _ := newTestApp(t, 120, 32)
	p, err := a.mgr.SplitActive(core.SplitHorizontal, core.PaneTerminal)
	if err != nil {
		t.Fatal(err)
	}
	a.SyncFocusWithActivePane()
	a.Draw()
	r := p.Rect
	x := r.X + r.W - 4*paneButtonWidth
	a.HandleEvent(tcell.NewEventMouse(x, r.Y, tcell.Button1, tcell.ModNone))
	a.HandleEvent(tcell.NewEventMouse(x, r.Y, tcell.ButtonNone, tcell.ModNone))
	if a.modal == nil || a.modal.Anchor == nil || !a.modal.Anchor.Contains(x, r.Y) {
		t.Fatal("split did not open")
	}
	bar := a.layoutPaneToolbar(r, p.ID, strings.Repeat("busy", 50), true, true)
	a.drawPaneToolbar(r, p.ID, bar)
	if ch, st, _ := s.Get(x, r.Y); ch != "◫" || st != a.styles.AccentPill {
		t.Fatalf("lost pressed split: %s", ch)
	}
}

func TestFocusOutlineSegmentsAndModal(t *testing.T) {
	a, s, _, _ := newTestApp(t, 140, 40)
	a.sidebarOpen = false
	a.sidebarManual = true
	top, err := a.mgr.SplitActive(core.SplitHorizontal, core.PaneTerminal)
	if err != nil {
		t.Fatal(err)
	}
	bottom, err := a.mgr.SplitActive(core.SplitVertical, core.PaneTerminal)
	if err != nil {
		t.Fatal(err)
	}
	check := func(p *core.Pane, want tcell.Style) {
		t.Helper()
		if _, st, _ := s.Get(p.Rect.X, p.Rect.Y+2); st != want {
			t.Fatalf("wrong divider for %d: got %v want %v", p.ID, st, want)
		}
	}
	a.Draw()
	check(top, a.styles.Border)
	check(bottom, a.styles.BorderFocus)
	before := bottom.BodyRect
	a.focusPane(top.ID)
	a.SyncFocusWithActivePane()
	a.Draw()
	check(top, a.styles.BorderFocus)
	check(bottom, a.styles.Border)
	if before != bottom.BodyRect {
		t.Fatal("focus changed terminal content area")
	}
	a.openConfirmModal("Confirm", "Test", "Continue", func() {})
	a.Draw()
	check(top, a.styles.Border)
	if _, st, _ := s.Get(a.modal.rect.X, a.modal.rect.Y); st != a.styles.BorderFocus {
		t.Fatal("dialog does not own focus")
	}
	a.dismissAllModals()
	a.Draw()
	check(top, a.styles.BorderFocus)
}

func TestPaneFrameThemeVariants(t *testing.T) {
	a, s, _, _ := newTestApp(t, 120, 36)
	r := core.Rect{X: 1, Y: 2, W: 60, H: 18}
	for _, name := range []string{"dracula", "dodo-paper"} {
		preset, ok := config.FindTheme(name)
		if !ok {
			t.Fatal(name)
		}
		for _, mode := range []string{"normal", "transparent", "mono"} {
			theme := preset.Theme.Clone()
			if mode == "transparent" {
				theme.Background = "transparent"
			}
			a.palette, a.styles = buildThemeWithOptions(theme, themeBuildOptions{NoColor: mode == "mono"})
			body, _ := a.drawPaneFrameDetailed(r, "Terminal", "", a.styles.Muted, true, 0, AttentionNone, false, true)
			if body != tiledBody(r) {
				t.Fatal("frame consumed terminal space")
			}
			_, title, _ := s.Get(r.X+3, r.Y)
			if !title.HasBold() {
				t.Fatal("missing active title")
			}
			if mode == "normal" && title.GetBackground() == a.palette.Surface {
				t.Fatalf("%s: missing tint", name)
			}
			if mode != "normal" && title.GetBackground() != a.styles.Surface.GetBackground() {
				t.Fatal("unexpected background")
			}
			if mode == "mono" && !a.resizeBorder().HasReverse() {
				t.Fatal("drag indistinguishable")
			}
		}
	}
}

func TestSinglePaneTabSplitButtonsStayAnchored(t *testing.T) {
	for _, w := range []int{28, 40, 80, 120} {
		a, s, _, _ := newTestApp(t, w, 24)
		p := a.mgr.NewWorkspaceTabWithKind(core.PaneTerminal)
		a.SyncFocusWithActivePane()
		for _, ascii := range []bool{false, true} {
			a.ascii = ascii
			buttons := " ◫  ⊟ "
			if ascii {
				buttons = " |  = "
			}
			x := w - 1 - 2*paneButtonWidth
			for _, tool := range []string{"Edit", strings.Repeat("测试", 50)} {
				p.SetExternalAgent(&core.ExternalAgentStatus{Agent: "codex", State: "running", Tool: tool})
				a.Draw()
				if got := screenRegionText(s, x, 0, 2*paneButtonWidth, 1); strings.TrimSuffix(got, "\n") != buttons {
					t.Fatalf("width %d: expected %q at %d, got %q", w, buttons, x, got)
				}
				if ch, _, _ := s.Get(a.tabStripEndX+1, 0); ch != "+" {
					t.Fatalf("width %d: lost new tab button: %q", w, screenRegionText(s, 0, 0, w, 1))
				}
			}
			a.HandleEvent(tcell.NewEventMouse(x+4, 0, tcell.Button1, tcell.ModNone))
			a.HandleEvent(tcell.NewEventMouse(x+4, 0, tcell.ButtonNone, tcell.ModNone))
			a.Draw()
			if a.modal == nil || a.modal.Title != "Split Down" || a.modal.Anchor == nil || !a.modal.Anchor.Contains(x+4, 0) {
				t.Fatalf("width %d: missing anchored split dropdown", w)
			}
			if _, st, _ := s.Get(x+4, 0); st != a.styles.AccentPill {
				t.Fatalf("width %d: pressed split button lost highlight", w)
			}
			a.dismissAllModals()
		}
	}
}

func TestSinglePaneTerminalModeKeepsAgentBadge(t *testing.T) {
	a, s, _, _ := newTestApp(t, 120, 32)
	p := a.mgr.NewWorkspaceTabWithKind(core.PaneTerminal)
	a.SyncFocusWithActivePane()
	for _, tc := range []struct {
		state        string
		mode         termViewMode
		scroll       int
		label, badge string
	}{
		{"running", termModeCopy, 0, "COPY", "●1"},
		{"error", termModeLive, 5, "scroll +5", "✕"},
		{"running", termModeLive, 0, "Running", ""},
	} {
		p.SetExternalAgent(&core.ExternalAgentStatus{Agent: "claude", State: tc.state})
		a.termView(p.ID).mode = tc.mode
		p.ActiveTerminal().Scroll = tc.scroll
		a.Draw()
		top := screenRegionText(s, 0, 0, 120, 1)
		if !strings.Contains(top, tc.label) || !strings.Contains(top, tc.badge) || (tc.badge == "" && strings.Contains(top, "●1")) {
			t.Errorf("want %q and agent badge %q: %q", tc.label, tc.badge, top)
		}
	}
}

func TestHookedTerminalHeaderUsesAgentLabel(t *testing.T) {
	a, s, _, _ := newTestApp(t, 160, 32)
	p, err := a.mgr.SplitActive(core.SplitHorizontal, core.PaneTerminal)
	if err != nil {
		t.Fatal(err)
	}
	p.SetExternalAgent(&core.ExternalAgentStatus{Agent: "antigravity", State: "idle"})
	a.Draw()
	if header := screenRegionText(s, p.Rect.X, p.Rect.Y, p.Rect.W, 1); !strings.Contains(header, "agy") {
		t.Fatalf("unexpected agent label: %q", header)
	}
}

func TestCompactTabMenuWithSplitButtons(t *testing.T) {
	a, s, _, _ := newTestApp(t, 28, 24)
	a.mgr.NewWorkspaceTabWithKind(core.PaneTerminal)
	a.SyncFocusWithActivePane()
	for _, ascii := range []bool{false, true} {
		a.ascii = ascii
		a.Draw()
		x := a.tabStripEndX - 2
		ch, _, _ := s.Get(x, 0)
		if ch != a.caretDown() {
			t.Fatalf("missing compact tab picker: %q", screenRegionText(s, 0, 0, 28, 1))
		}
		a.HandleEvent(tcell.NewEventMouse(x, 0, tcell.Button1, tcell.ModNone))
		a.HandleEvent(tcell.NewEventMouse(x, 0, tcell.ButtonNone, tcell.ModNone))
		if a.modal == nil || len(a.modal.Items) != 2 {
			t.Fatal("compact picker should list both tabs")
		}
		a.dismissAllModals()
	}
}

func TestSinglePaneCustomTitleInTabStrip(t *testing.T) {
	a, s, _, _ := newTestApp(t, 80, 24)
	a.sidebarOpen = false
	p := a.mgr.NewWorkspaceTabWithKind(core.PaneTerminal)
	a.SyncFocusWithActivePane()
	check := func(want string) {
		t.Helper()
		a.Draw()
		top := screenRegionText(s, 0, 0, 80, 1)
		if !strings.Contains(top, "2 "+want+" ") {
			t.Fatalf("expected tab label %q in %q", want, top)
		}
	}
	a.mgr.RenamePane(p.ID, "prod-db")
	check("prod-db")
	a.mgr.RenameWorkspaceTab("deploy")
	check("deploy")
	a.mgr.RenameWorkspaceTab("")
	check("prod-db")
	other, err := a.mgr.SplitActive(core.SplitHorizontal, core.PaneFiles)
	if err != nil {
		t.Fatal(err)
	}
	check("Term")
	if err := a.mgr.HidePane(other.ID); err != nil {
		t.Fatal(err)
	}
	check("prod-db")
	a.mgr.RenamePane(p.ID, "")
	check("Term")
}

func TestGroupSpawnedPanePersistentHideButton(t *testing.T) {
	a, s, _, _ := newTestApp(t, 120, 30)
	g, err := a.mgr.EnsureDefaultGroup()
	if err != nil {
		t.Fatal(err)
	}
	p := a.mgr.NewWorkspaceTabWithKind(core.PaneTerminal)
	a.SyncFocusWithActivePane()
	// Standalone tab has no Hide button.
	a.Draw()
	if top := screenRegionText(s, 0, 0, 120, 1); strings.Contains(top, " Hide ") {
		t.Fatalf("unexpected Hide button on standalone tab: %q", top)
	}
	// Mark pane as owned by the group (even with empty paneReturn).
	p.OwnerGroupID = g.ID
	a.Draw()
	if top := screenRegionText(s, 0, 0, 120, 1); !strings.Contains(top, " Hide ") {
		t.Fatalf("expected permanent Hide button on single-pane group member tab: %q", top)
	}
	// Multi-pane split: even unfocused group-spawned pane keeps Hide button in its toolbar.
	other, err := a.mgr.SplitActive(core.SplitHorizontal, core.PaneTerminal)
	if err != nil {
		t.Fatal(err)
	}
	a.SyncFocusWithActivePane()
	bar := a.layoutPaneToolbar(p.Rect, p.ID, "", false, true)
	if !bar.hide || bar.hideGroupID != g.ID {
		t.Fatalf("expected unfocused group pane to keep Hide button, got %+v", bar)
	}
	otherBar := a.layoutPaneToolbar(other.Rect, other.ID, "", true, true)
	if otherBar.hide {
		t.Fatalf("unexpected Hide button on non-group pane: %+v", otherBar)
	}
}
