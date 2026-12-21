package tui

import (
	"context"
	"encoding/json"
	"image/color"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"dodo/internal/acp"
	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/inbox"
	"dodo/internal/terminal"
	uv "github.com/charmbracelet/ultraviolet"
	xvt "github.com/charmbracelet/x/vt"
	"github.com/gdamore/tcell/v3"
	"github.com/gdamore/tcell/v3/vt"
)

func newTestApp(t testing.TB, w, h int) (*App, tcell.Screen, vt.MockTerm, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n\nfunc main() {\n\tprintln(\"hi\")\n}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	mt := vt.NewMockTerm(vt.MockOptSize{X: vt.Col(w), Y: vt.Row(h)})
	scr, err := tcell.NewTerminfoScreenFromTty(mt)
	if err != nil {
		t.Fatal(err)
	}
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { scr.Fini() })

	cfg := config.Default()
	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        dir,
		Config:      cfg,
		SkipTermPTY: true,
	})
	t.Cleanup(func() { mgr.Close() })

	app := New(AppOptions{
		Manager: mgr,
		Config:  cfg,
		Screen:  scr,
		Version: "0.2.0-test",
	})
	t.Cleanup(func() { app.Close() })
	app.ascii = false // Glyph assertions are independent of the test runner terminal.
	app.Draw()
	return app, scr, mt, dir
}

func screenText(scr tcell.Screen) string {
	w, h := scr.Size()
	var b strings.Builder
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			str, _, _ := scr.Get(x, y)
			if str == "" {
				b.WriteByte(' ')
			} else {
				b.WriteString(str)
			}
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func TestInitialRenderWideAndNarrow(t *testing.T) {
	app, scr, mt, _ := newTestApp(t, 140, 40)
	txt := screenText(scr)
	if !strings.Contains(txt, "dodo") || !strings.Contains(txt, "Spaces") || !strings.Contains(txt, "Agents") || !strings.Contains(txt, "Groups") {
		t.Fatalf("expected brand and inline Spaces/Agents/Groups tabs on wide screen:\n%s", txt)
	}
	lines := strings.Split(strings.TrimSuffix(txt, "\n"), "\n")
	header := lines[0]
	footer := lines[len(lines)-1]
	if controls := strings.Join(strings.Fields(header), " "); !strings.HasPrefix(controls, "◧ dodo ▐1 dodo +") {
		t.Fatalf("expected top bar to focus on tabs and compact + button: %s", header)
	}
	if strings.Contains(header, "Menu") || strings.Contains(header, "◆ dodo") {
		t.Fatalf("expected Menu and brand moved out of top bar: %s", header)
	}
	if !strings.Contains(footer, "Menu ▴") || !strings.Contains(footer, "Agent") {
		t.Fatalf("expected Menu ▴ and Agent focus pill in bottom bar: %s", footer)
	}
	if strings.Contains(footer, "Tab 1/1") {
		t.Fatalf("expected bottom bar not to duplicate top-bar tab selector: %s", footer)
	}
	if strings.Contains(footer, "Menu ▾") || strings.Contains(footer, "⚙") || strings.Contains(footer, "◆ dodo") || strings.Contains(footer, "^K Commands") || strings.Contains(footer, "Enter Send") {
		t.Fatalf("expected minimal bottom bar without hints, brand, or ^K Commands: %s", footer)
	}
	if app.canvasRect.Y != 1 {
		t.Fatalf("expected single-row top tab bar with canvas starting at 1, got %d", app.canvasRect.Y)
	}
	// Narrow screen auto-hides sidebar without panicking
	mt.SetSize(vt.Coord{X: 72, Y: 20})
	scr.Sync()
	app.Draw()
	narrow := screenText(scr)
	if strings.Contains(narrow, "Spaces") {
		t.Fatalf("expected Spaces rail auto-hidden on narrow screen")
	}
}

func TestCompactTopActionsRemainClickable(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 28, 20)
	app.ascii = true
	app.Draw()
	lines := strings.Split(strings.TrimSuffix(screenText(scr), "\n"), "\n")
	top := lines[0]
	bottomRow := len(lines) - 1
	bottom := lines[bottomRow]
	if controls := strings.Join(strings.Fields(top), " "); !strings.HasPrefix(controls, "[|] ") || !strings.Contains(top, " + ") {
		t.Fatalf("expected compact sidebar toggle and + tab button in top bar: %s", top)
	}
	if controls := strings.Join(strings.Fields(bottom), " "); !strings.HasPrefix(controls, "= ") {
		t.Fatalf("expected compact unified menu button at the left edge of bottom bar: %s", bottom)
	}
	ws := app.mgr.ActiveWorkspace()
	for _, action := range []struct {
		label string
		kind  core.PaneKind
	}{
		{"Term", core.PaneTerminal},
		{"Diff", core.PaneDiff},
		{"Files", core.PaneFiles},
		{"Settings", core.PaneConfig},
	} {
		footer := strings.Split(strings.TrimSuffix(screenText(scr), "\n"), "\n")[bottomRow]
		pos := strings.Index(footer, " = ")
		if pos < 0 {
			t.Fatalf("missing compact menu button in bottom bar: %s", footer)
		}
		x := displayWidth(footer[:pos]) + 1
		app.HandleEvent(tcell.NewEventMouse(x, bottomRow, tcell.Button1, tcell.ModNone))
		app.HandleEvent(tcell.NewEventMouse(x, bottomRow, tcell.ButtonNone, tcell.ModNone))
		if app.modal == nil || !app.modal.Dropdown {
			t.Fatalf("expected clicking compact menu button to open anchored dropdown, got %+v", app.modal)
		}
		found := false
		for idx, it := range app.modal.Visible {
			if strings.Contains(it.Label, action.label) {
				found = true
				app.activateModalItem(idx)
				break
			}
		}
		if !found {
			t.Fatalf("missing %q item in unified menu: %+v", action.label, app.modal.Visible)
		}
		app.Draw()
		if ws.ActivePane().Kind != action.kind {
			t.Fatalf("expected selecting %q from menu to open its pane", action.kind)
		}
	}
}

func TestWorkspaceSidebarAndTabButtons(t *testing.T) {
	app, scr, mt, _ := newTestApp(t, 140, 40)
	clickLabel := func(y int, label string) {
		t.Helper()
		row := strings.Split(screenText(scr), "\n")[y]
		pos := strings.Index(row, label)
		if pos < 0 {
			t.Fatalf("missing button %q on row %d: %s", label, y, row)
		}
		x := displayWidth(row[:pos])
		app.HandleEvent(tcell.NewEventMouse(x, y, tcell.Button1, tcell.ModNone))
		app.HandleEvent(tcell.NewEventMouse(x, y, tcell.ButtonNone, tcell.ModNone))
		app.Draw()
	}

	top := strings.Split(screenText(scr), "\n")[0]
	if !strings.HasPrefix(strings.TrimSpace(top), "◧") {
		t.Fatalf("expected sidebar toggle above the left sidebar: %s", top)
	}
	clickLabel(0, "◧")
	if app.sidebarRect.W != 0 {
		t.Fatal("expected Workspaces button to hide the sidebar")
	}
	clickLabel(0, "◧")
	if app.sidebarRect.W == 0 {
		t.Fatal("expected Workspaces button to show the sidebar")
	}

	ws := app.mgr.ActiveWorkspace()
	files := app.mgr.FocusKind(core.PaneFiles)
	app.Draw()
	// Bottom-bar Menu dropdown opens above the bottom bar and includes Settings.
	clickLabel(39, "Menu")
	if app.modal == nil || !app.modal.Dropdown {
		t.Fatalf("expected clicking bottom Menu to open unified dropdown, got %+v", app.modal)
	}
	if app.modal.rect.Y+app.modal.rect.H > 39 {
		t.Fatalf("expected bottom Menu dropdown to open above bottom bar: rect=%+v", app.modal.rect)
	}
	hasSettingsInMenu := false
	hasInboxInMenu := false
	hasCommandsInMenu := false
	hasLegacyCmdInMenu := false
	for _, it := range app.modal.Visible {
		if strings.Contains(it.Label, "Settings") {
			hasSettingsInMenu = true
		}
		if strings.Contains(it.Label, "Inbox") {
			hasInboxInMenu = true
		}
		if it.Label == "Commands" {
			hasCommandsInMenu = true
		}
		if it.Label == "Cmd" {
			hasLegacyCmdInMenu = true
		}
	}
	if !hasSettingsInMenu || !hasInboxInMenu || !hasCommandsInMenu || hasLegacyCmdInMenu {
		t.Fatalf("expected Settings, Inbox, and Commands (not Cmd) in bottom Menu dropdown, got %+v", app.modal.Visible)
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone))
	app.Draw()

	// Clicking compact "+" in the top bar opens an anchored pane-type picker dropdown
	// (same choices as Split: Terminal / Files / Diff / Settings / Inbox / dodo) instead of defaulting to Agent.
	clickLabel(0, " + ")
	if app.modal == nil || !app.modal.Dropdown || app.modal.Title != "New Tab" {
		t.Fatalf("expected clicking + to open anchored New Tab dropdown, got %+v", app.modal)
	}
	if app.modal.rect.Y != 1 {
		t.Fatalf("expected New Tab dropdown directly below top bar, rect=%+v", app.modal.rect)
	}
	if len(ws.Layout.LeafIDs()) == 0 || ws.ActivePane() != files {
		t.Fatal("opening + picker must not create a tab before the user picks a pane type")
	}
	// Pick "dodo" from the + dropdown.
	agentIdx := -1
	for i, it := range app.modal.Visible {
		if it.Label == "dodo" {
			agentIdx = i
			break
		}
	}
	if agentIdx < 0 {
		t.Fatalf("expected dodo choice in New Tab picker, got %+v", app.modal.Visible)
	}
	clickLabel(app.modal.itemRect.Y+agentIdx, "dodo")
	if app.modal != nil || ws.ActivePane().Kind != core.PaneAgent || ws.FindPaneByKind(core.PaneFiles) != nil || files.Rect.W != 0 {
		t.Fatal("expected picking Agent in + dropdown to create a new tab with its own panes and mouse hitboxes")
	}
	if app.canvasRect.Y != 1 {
		t.Fatalf("expected tabs to stay in the single top bar row, canvas Y=%d", app.canvasRect.Y)
	}
	_, tabs := app.mgr.WorkspaceTabs()
	first, second := " "+fitLabel(tabs[0].Label(), tabLabelMax)+" ", " "+fitLabel(tabs[1].Label(), tabLabelMax)+" "
	tabRow := strings.Split(screenText(scr), "\n")[0]
	if !strings.Contains(tabRow, strings.TrimSpace(second)+" ×   + ") {
		t.Fatalf("expected compact + next to the new tab in top bar: %s", tabRow)
	}
	if strings.Contains(tabRow, "+ Tab") {
		t.Fatalf("expected + Tab replaced by + in top bar: %s", tabRow)
	}
	bottomRowTxt := strings.Split(strings.TrimSuffix(screenText(scr), "\n"), "\n")[39]
	if strings.Contains(bottomRowTxt, "Tab 2/2") {
		t.Fatalf("expected bottom bar not to duplicate top-bar tabs: %s", bottomRowTxt)
	}
	// Clicking the first tab directly in the Top Bar switches back to tab 1 and restores Files.
	clickLabel(0, strings.TrimSpace(first))
	if app.modal != nil || ws.ActivePane() != files {
		t.Fatal("expected clicking first tab in top bar to restore its focused Files pane")
	}

	// Verify + picker can also create a non-Agent tab (e.g. Terminal).
	clickLabel(0, " + ")
	clickLabel(app.modal.itemRect.Y, "Terminal")
	if ws.ActivePane().Kind != core.PaneTerminal {
		t.Fatalf("expected picking Terminal in + dropdown to open a Terminal tab, got %v", ws.ActivePane().Kind)
	}
	// Close the extra Terminal tab before testing narrow overflow.
	app.closeActiveTab()
	app.Draw()
	clickLabel(0, first)

	// Add a 3rd tab so narrow width (28 cols) overflows into the "Tabs" picker button.
	app.newWorkspaceTab()
	app.Draw()
	clickLabel(0, first)
	mt.SetSize(vt.Coord{X: 28, Y: 20})
	scr.Sync()
	app.Draw()
	clickLabel(0, "Tabs")
	clickLabel(app.modal.itemRect.Y+1, strings.TrimSpace(second))
	if ws.ActivePane().Kind != core.PaneAgent {
		t.Fatal("expected the tab picker to switch to the second tab")
	}
	clickLabel(0, "×")
	app.closeActiveTab()
	app.Draw()
	if ws.ActivePane() != files || app.canvasRect.Y != 1 {
		t.Fatal("expected closing extra tabs to return to the first")
	}
}

func TestTabShortcutsAndPrefixParity(t *testing.T) {
	app, _, _, _ := newTestApp(t, 140, 40)
	ws := app.mgr.ActiveWorkspace()
	first := ws.WorkspaceTab
	key := func(str string, mod tcell.ModMask) {
		app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, str, mod))
		app.Draw()
	}
	prefix := func(str string) {
		app.HandleEvent(tcell.NewEventKey(tcell.KeyNUL, "", tcell.ModCtrl))
		key(str, tcell.ModNone)
	}
	key("N", tcell.ModAlt) // Alt+Shift+N opens New Tab pane picker
	if app.modal == nil || !strings.HasPrefix(app.modal.Title, "New Tab") {
		t.Fatalf("expected Alt+Shift+N to open New Tab pane picker, got %+v", app.modal)
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone)) // pick Terminal
	app.Draw()
	second := ws.WorkspaceTab
	if second == first || ws.ActivePane().Kind != core.PaneTerminal {
		t.Fatalf("expected confirming Alt+Shift+N picker to open a new Terminal tab, active=%+v", ws.ActivePane())
	}
	key(",", tcell.ModAlt)
	if ws.WorkspaceTab != first {
		t.Fatal("expected Alt+, to go to the previous tab")
	}
	key(".", tcell.ModAlt)
	if ws.WorkspaceTab != second {
		t.Fatal("expected Alt+. to go to the next tab")
	}
	prefix(",")
	if ws.WorkspaceTab != first {
		t.Fatal("expected Ctrl+Space , to go to the previous tab")
	}
	prefix("+")
	if app.modal == nil || !strings.HasPrefix(app.modal.Title, "New Tab") {
		t.Fatalf("expected Ctrl+Space + to open New Tab pane picker, got %+v", app.modal)
	}
	// Select Settings (last option) from the New Tab picker.
	for i, it := range app.modal.Visible {
		if it.Label == "Settings" {
			app.modal.Selected = i
			break
		}
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	app.Draw()
	third := ws.WorkspaceTab
	if third == first || third == second || ws.ActivePane().Kind != core.PaneConfig {
		t.Fatalf("expected Ctrl+Space + -> Settings to open a Settings tab, active=%+v", ws.ActivePane())
	}
	key("W", tcell.ModAlt) // Alt+Shift+W, idle tab closes without asking
	if app.modal != nil || ws.WorkspaceTab == third {
		t.Fatal("expected Alt+Shift+W to close the idle tab")
	}
	prefix("&")
	if _, tabs := app.mgr.WorkspaceTabs(); len(tabs) != 1 {
		t.Fatalf("expected Ctrl+Space & to close a tab, got %d tabs", len(tabs))
	}
}

func TestCloseWorkspaceAsksForConfirmation(t *testing.T) {
	app, _, _, _ := newTestApp(t, 140, 40)
	app.mgr.CreateSharedWorkspace("scratch", core.PaneAgent)
	app.Draw()
	app.focus = FocusSidebar
	app.sidebarIdx = 1
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "x", tcell.ModNone))
	if app.modal == nil || !app.modal.Confirm {
		t.Fatal("expected closing a workspace to ask first")
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone))
	if len(app.mgr.Workspaces()) != 2 {
		t.Fatal("Esc must keep the workspace")
	}
	app.focus = FocusSidebar
	app.sidebarIdx = 1
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "x", tcell.ModNone))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "y", tcell.ModNone))
	if app.modal != nil || len(app.mgr.Workspaces()) != 1 {
		t.Fatal("y should confirm closing the workspace")
	}
}

func TestThreeTierInputRoutingAndPrefixParity(t *testing.T) {
	app, _, _, _ := newTestApp(t, 140, 40)
	if app.focus != FocusAgentInput {
		t.Fatalf("expected initial focus FocusAgentInput, got %v", app.focus)
	}

	// Tier 2: Alt+F opens Files companion
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "f", tcell.ModAlt))
	app.Draw()
	if app.focus != FocusFiles {
		t.Fatalf("expected FocusFiles after Alt+F, got %v", app.focus)
	}

	// Tier 2: Ctrl+Space prefix + 'd' switches to Diff even while focused in Files
	app.HandleEvent(tcell.NewEventKey(tcell.KeyNUL, "", tcell.ModCtrl))
	if app.prefix != "ctrl+space" {
		t.Fatalf("expected ctrl+space prefix armed, got %q", app.prefix)
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "d", tcell.ModNone))
	app.Draw()
	if app.focus != FocusDiff {
		t.Fatalf("expected FocusDiff after Ctrl+Space d, got %v", app.focus)
	}

	// Tier 1: Ctrl+K opens Command Palette and intercepts keys without changing underlying focus
	app.HandleEvent(tcell.NewEventKey(tcell.KeyCtrlK, "", tcell.ModCtrl))
	app.Draw()
	if app.modal == nil || app.modal.Title != "Command Palette" {
		t.Fatalf("expected Command Palette modal open")
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "t", tcell.ModNone))
	if app.modal.Input != "t" {
		t.Fatalf("expected modal to capture 't', got %q", app.modal.Input)
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone))
	if app.modal != nil {
		t.Fatalf("expected Esc to close modal")
	}
}

func TestFilesVisualSelectSendsReferenceToAgent(t *testing.T) {
	app, _, _, _ := newTestApp(t, 140, 40)
	ws := app.mgr.ActiveWorkspace()
	fp := app.mgr.FocusKind(core.PaneFiles)
	fc := paneFilesCtrl(ws, fp)
	if err := fc.OpenFile(context.Background(), "main.go"); err != nil {
		t.Fatal(err)
	}
	fv := app.filesView(fp.ID)
	fv.focusTree = false
	fv.codeLine = 0
	fv.selAnchor = -1
	app.focus = FocusFiles
	app.Draw()

	// Visual select lines 1..3 (0-based 0..2) and press Enter to send @main.go:L1-L3 to Agent
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "v", tcell.ModNone))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "j", tcell.ModNone))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "j", tcell.ModNone))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	app.Draw()

	if app.focus != FocusAgentInput {
		t.Fatalf("expected focus returned to FocusAgentInput, got %v", app.focus)
	}
	ap := ws.FindPaneByKind(core.PaneAgent)
	av := app.agentView(ap.ID)
	if !strings.Contains(string(av.input), "@main.go:L1-L3") {
		t.Fatalf("expected @main.go:L1-L3 in agent composer, got %q", string(av.input))
	}
}

func TestAgentSlashAutocompleteAndDiffReviewFlow(t *testing.T) {
	app, _, _, dir := newTestApp(t, 140, 40)
	ws := app.mgr.ActiveWorkspace()
	ap := ws.FindPaneByKind(core.PaneAgent)
	av := app.agentView(ap.ID)

	// Type "/mo" -> triggers slash completion popup -> Tab accepts "/mode "
	for _, ch := range "/mo" {
		app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, string(ch), tcell.ModNone))
	}
	if av.acMode != "/" || len(av.acItems) == 0 {
		t.Fatalf("expected slash autocomplete items for /mo")
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyTab, "", tcell.ModNone))
	if !strings.HasPrefix(string(av.input), "/mode") {
		t.Fatalf("expected /mode completion, got %q", string(av.input))
	}

	// Simulate an agent file edit and accept its hunk in Diff Review pane
	path := filepath.Join(dir, "main.go")
	ws.Review.RecordAgentWrite(path, "package main\n", true, "package main\n// edited\n", "dodo")
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "d", tcell.ModAlt))
	app.Draw()
	if ws.Review.Summary().PendingFiles != 1 {
		t.Fatalf("expected 1 pending diff file")
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "a", tcell.ModNone))
	deadline := time.Now().Add(3 * time.Second)
	for ws.Review.Summary().PendingFiles != 0 && time.Now().Before(deadline) {
		select {
		case fn := <-app.postCh:
			fn()
		case <-time.After(10 * time.Millisecond):
		}
	}
	app.Draw()
	if ws.Review.Summary().PendingFiles != 0 {
		t.Fatalf("expected 0 pending diff files after accepting hunk")
	}
}

func TestPaneHeaderSplitButtons(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 140, 40)
	ws := app.mgr.ActiveWorkspace()
	agent := ws.ActivePane()
	click := func(x, y int) {
		app.HandleEvent(tcell.NewEventMouse(x, y, tcell.Button1, tcell.ModNone))
		app.HandleEvent(tcell.NewEventMouse(x, y, tcell.ButtonNone, tcell.ModNone))
		app.Draw()
	}
	clickSplit := func(r core.Rect, glyph, title string) {
		t.Helper()
		for x := r.X; x < r.X+r.W; x++ {
			if cell, _, _ := scr.Get(x, r.Y); cell == glyph {
				click(x, r.Y)
				if app.modal == nil || !strings.HasPrefix(app.modal.Title, title) {
					t.Fatalf("expected %s picker", title)
				}
				return
			}
		}
		t.Fatalf("missing %s button in %+v", title, r)
	}

	clickSplit(app.topBarRect, "◫", "Split Right")
	click(app.modal.itemRect.X, app.modal.itemRect.Y+1)
	files := ws.ActivePane()
	if app.modal != nil || files.Kind != core.PaneFiles || ws.Layout.Axis != core.SplitHorizontal {
		t.Fatal("expected clicking Files in the picker to create a right split")
	}

	for x := agent.Rect.X; x < agent.Rect.X+agent.Rect.W; x++ {
		if cell, _, _ := scr.Get(x, agent.Rect.Y); cell == "⊟" {
			t.Fatal("split buttons should only appear on the focused pane")
		}
	}
	click(agent.Rect.X+4, agent.Rect.Y+3) // focus the Agent pane
	clickSplit(agent.Rect, "⊟", "Split Down")
	click(app.modal.itemRect.X, app.modal.itemRect.Y)
	left := ws.Layout.Left
	if app.modal != nil || left == nil || left.IsLeaf() || left.Axis != core.SplitVertical ||
		left.Left.PaneID != agent.ID || left.Right.PaneID != ws.ActivePaneID ||
		ws.Layout.Right.PaneID != files.ID || ws.ActivePane().Kind != core.PaneTerminal {
		t.Fatal("expected clicking the Agent header to split Agent down and focus the new Terminal")
	}
}

func TestTerminalCanBeClosedAllWays(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 140, 40)
	ws := app.mgr.ActiveWorkspace()

	// 0. Alt+T on a focused terminal hides it without destroying it; Alt+T brings it back.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "t", tcell.ModAlt))
	app.Draw()
	term := ws.FindPaneByKind(core.PaneTerminal)
	if term == nil || app.focus != FocusTerminal {
		t.Fatalf("expected terminal open and focused")
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "t", tcell.ModAlt))
	app.Draw()
	if ws.FindPaneByKind(core.PaneTerminal) != nil || ws.Panes[term.ID] != term || app.focus != FocusAgentInput {
		t.Fatalf("expected Alt+T to hide the terminal but keep it alive")
	}
	lines := strings.Split(strings.TrimSuffix(screenText(scr), "\n"), "\n")
	bottomRow := len(lines) - 1
	footer := lines[bottomRow]
	menuPos := strings.Index(footer, "Menu")
	if menuPos < 0 {
		t.Fatalf("expected Menu button in bottom bar: %s", footer)
	}
	mx := displayWidth(footer[:menuPos]) + 1
	app.HandleEvent(tcell.NewEventMouse(mx, bottomRow, tcell.Button1, tcell.ModNone))
	app.HandleEvent(tcell.NewEventMouse(mx, bottomRow, tcell.ButtonNone, tcell.ModNone))
	if app.modal == nil {
		t.Fatal("expected Menu dropdown to open")
	}
	hasHiddenTerm := false
	for _, it := range app.modal.Visible {
		if strings.Contains(it.Label, "Term•") && it.Badge == "hidden" {
			hasHiddenTerm = true
			break
		}
	}
	if !hasHiddenTerm {
		t.Fatalf("expected hidden Term• item in unified Menu dropdown, got %+v", app.modal.Visible)
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "t", tcell.ModAlt))
	app.Draw()
	if ws.FindPaneByKind(core.PaneTerminal) != term || app.focus != FocusTerminal {
		t.Fatalf("expected Alt+T to restore the same terminal")
	}

	// 1. Close via Alt+W destroys it
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "w", tcell.ModAlt))
	app.Draw()
	if ws.FindPaneByKind(core.PaneTerminal) != nil || ws.Panes[term.ID] != nil || app.focus != FocusAgentInput {
		t.Fatalf("expected Alt+W to close terminal and return focus to Agent")
	}

	// 2. Open Terminal, focus Agent, then click pane [×] button with mouse jitter (should fire only once)
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "t", tcell.ModAlt))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "a", tcell.ModAlt))
	app.Draw()
	tp := ws.FindPaneByKind(core.PaneTerminal)
	if tp == nil {
		t.Fatalf("expected terminal pane open")
	}
	closeX := tp.Rect.X + tp.Rect.W - 3
	closeY := tp.Rect.Y
	// Press + slight motion while button still held + release
	app.HandleEvent(tcell.NewEventMouse(closeX, closeY, tcell.Button1, tcell.ModNone))
	app.HandleEvent(tcell.NewEventMouse(closeX, closeY, tcell.Button1, tcell.ModNone))
	app.HandleEvent(tcell.NewEventMouse(closeX, closeY, tcell.ButtonNone, tcell.ModNone))
	app.Draw()
	if ws.FindPaneByKind(core.PaneTerminal) != nil {
		t.Fatalf("expected clicking pane [×] to close terminal")
	}

	// 3. Exited terminal closes cleanly on Enter/Esc
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "t", tcell.ModAlt))
	app.Draw()
	tp = ws.FindPaneByKind(core.PaneTerminal)
	tp.ActiveTerminal().Exited = true
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone))
	app.Draw()
	if ws.FindPaneByKind(core.PaneTerminal) != nil || app.focus != FocusAgentInput {
		t.Fatalf("expected Esc on exited terminal to close pane and focus Agent")
	}
}

func TestAllPanesCoexistAndNarrowFilesBackNavigation(t *testing.T) {
	app, scr, mt, dir := newTestApp(t, 140, 40)
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sub", "nested.go"), []byte("package sub\n"), 0644); err != nil {
		t.Fatal(err)
	}
	ws := app.mgr.ActiveWorkspace()

	// Open Term, Diff, and Files -> all 4 panes (Agent + Term + Diff + Files) coexist as real panes!
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "t", tcell.ModAlt))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "d", tcell.ModAlt))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "f", tcell.ModAlt))
	app.Draw()
	if got := len(ws.Layout.LeafIDs()); got != 4 {
		t.Fatalf("expected 4 independent panes (Agent+Term+Diff+Files), got %d", got)
	}

	// Shrink terminal so the Files pane is narrow (< 44 cols) and verify open + back navigation!
	mt.SetSize(vt.Coord{X: 68, Y: 22})
	scr.Sync()
	fp := ws.FindPaneByKind(core.PaneFiles)
	fv := app.filesView(fp.ID)
	fc := paneFilesCtrl(ws, fp)
	_ = fc.RefreshTree(context.Background())
	fv.focusTree = true
	app.Draw()

	// Open main.go inside narrow Files pane -> shows code view with clickable [← Files] bar
	if err := fc.OpenFile(context.Background(), "main.go"); err != nil {
		t.Fatal(err)
	}
	fv.focusTree = false
	app.focus = FocusFiles
	app.Draw()
	txt := screenText(scr)
	if !strings.Contains(txt, "Files") {
		t.Fatalf("expected [← Files] back button visible in narrow Files pane:\n%s", txt)
	}

	// Press Esc from code viewer -> steps back to file tree (NOT straight out to Agent!)
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone))
	app.Draw()
	if !fv.focusTree || app.focus != FocusFiles {
		t.Fatalf("expected Esc in code viewer to return to file tree; focusTree=%v focus=%v", fv.focusTree, app.focus)
	}

	// Switch back to code viewer and verify Backspace also returns to file tree
	fv.focusTree = false
	app.HandleEvent(tcell.NewEventKey(tcell.KeyBackspace, "", tcell.ModNone))
	app.Draw()
	if !fv.focusTree {
		t.Fatalf("expected Backspace in code viewer to return to file tree")
	}

	// Below the width of the file viewer itself, the active pane fills
	// the canvas and exposes its back button instead of a separate tree.
	mt.SetSize(vt.Coord{X: 42, Y: 22})
	scr.Sync()
	// Click [← Files] pill in narrow code viewer -> returns to file tree
	fv.focusTree = false
	app.Draw()
	backBtnX := fp.Rect.X + 3
	backBtnY := fp.Rect.Y + 1
	app.HandleEvent(tcell.NewEventMouse(backBtnX, backBtnY, tcell.Button1, tcell.ModNone))
	app.HandleEvent(tcell.NewEventMouse(backBtnX, backBtnY, tcell.ButtonNone, tcell.ModNone))
	app.Draw()
	if !fv.focusTree {
		t.Fatalf("expected clicking [← Files] button to return to file tree")
	}
}

func TestFilesMouseWheelScrollsCode(t *testing.T) {
	app, _, _, dir := newTestApp(t, 140, 30)
	var sb strings.Builder
	for i := 1; i <= 120; i++ {
		sb.WriteString("line content\n")
	}
	if err := os.WriteFile(filepath.Join(dir, "long.go"), []byte(sb.String()), 0644); err != nil {
		t.Fatal(err)
	}
	ws := app.mgr.ActiveWorkspace()
	fp := app.mgr.FocusKind(core.PaneFiles)
	fc := paneFilesCtrl(ws, fp)
	if err := fc.OpenFile(context.Background(), "long.go"); err != nil {
		t.Fatal(err)
	}
	fv := app.filesView(fp.ID)
	fv.focusTree = false
	fv.codeLine = 0
	fv.codeScroll = 0
	app.Draw()

	// Wheel down inside code area must persist codeScroll across Draw() (not snap back to codeLine=0!)
	cx := fv.codeRect.X + 4
	cy := fv.codeRect.Y + 4
	app.HandleEvent(tcell.NewEventMouse(cx, cy, tcell.WheelDown, tcell.ModNone))
	app.Draw()
	if fv.codeScroll <= 0 {
		t.Fatalf("expected mouse wheel down to scroll file code view, got codeScroll=%d", fv.codeScroll)
	}
	firstScroll := fv.codeScroll
	app.HandleEvent(tcell.NewEventMouse(cx, cy, tcell.WheelDown, tcell.ModNone))
	app.Draw()
	if fv.codeScroll <= firstScroll {
		t.Fatalf("expected second wheel down to scroll further, got %d (was %d)", fv.codeScroll, firstScroll)
	}

	agentRect := ws.FindPaneByKind(core.PaneAgent).Rect
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "z", tcell.ModAlt))
	app.Draw()
	cx = fv.codeRect.X + 4
	cy = fv.codeRect.Y + 4
	if !agentRect.Contains(cx, cy) {
		t.Fatal("expected the zoomed file preview to cover the former Agent area")
	}
	if ws.FindPaneByKind(core.PaneAgent).Rect.Contains(cx, cy) {
		t.Fatal("hidden Agent pane still occupies the zoomed file preview")
	}
	scrollBeforeZoomedWheel := fv.codeScroll
	app.HandleEvent(tcell.NewEventMouse(cx, cy, tcell.WheelUp, tcell.ModNone))
	app.Draw()
	if fv.codeScroll >= scrollBeforeZoomedWheel {
		t.Fatalf("expected wheel up to scroll the zoomed file preview, got %d (was %d)", fv.codeScroll, scrollBeforeZoomedWheel)
	}
}

func TestWorkbenchResponsiveTranscript(t *testing.T) {
	for _, size := range [][2]int{{140, 40}, {120, 32}, {80, 24}, {60, 20}} {
		app, scr, _, _ := newTestApp(t, size[0], size[1])
		ws := app.mgr.ActiveWorkspace()
		p := ws.ActivePane()
		v := app.agentView(p.ID)
		v.insertText("请读 @\"my file.go\":L1-L3 和 @main.go")
		if got := mentions(string(v.input)); len(got) != 2 || got[0] != "my file.go:L1-L3" {
			t.Fatal(got)
		}
		v.removeMention("my file.go:L1-L3")
		if got := mentions(string(v.input)); len(got) != 1 || got[0] != "main.go" {
			t.Fatal(got)
		}
		for _, ascii := range []bool{true, false} {
			app.ascii = ascii
			if ascii {
				preset, _ := config.FindTheme("dodo-paper")
				app.palette, app.styles = buildTheme(preset.Theme)
			}
			app.Draw()
			if !strings.Contains(screenText(scr), "@main.go") {
				t.Fatal("reference missing")
			}
			r := core.Rect{X: 0, Y: 0, W: size[0], H: size[1]}
			snap := core.AgentSnapshot{Items: []core.TranscriptItem{
				{ID: "1", Kind: core.ItemUser, Text: "这是一个测试"},
				{ID: "2", Kind: core.ItemToolCall, ToolName: "Read", ToolStatus: "done", Title: "Read x"},
				{ID: "3", Kind: core.ItemToolCall, ToolName: "Grep", ToolStatus: "done", Title: "Find y"},
				{ID: "4", Kind: core.ItemAssistant, Text: "## Result\n- hello\n`code`\n| X | Y |\n|---|---|\n| 1 | 2 |\n```go\nfunc demo() {}\n```"},
			}}
			v.expanded = nil
			app.drawAgentTranscript(r, snap, v, p.Agent)
			if len(v.blocks) != 1 || v.blocks[0] != "group:2" || !strings.Contains(screenText(scr), "Explored") {
				t.Fatal("grouping failed")
			}
			v.selectBlock("[")
			v.toggle(p.Agent, v.selected)
			app.drawAgentTranscript(r, snap, v, p.Agent)
			if len(v.blocks) != 3 || !strings.Contains(screenText(scr), "Read x") {
				t.Fatal("expansion failed")
			}
		}
	}
}

func TestLongTranscriptAnchor(t *testing.T) {
	app, _, _, _ := newTestApp(t, 80, 24)
	ag := app.mgr.ActiveWorkspace().PrimaryAgent()
	for i := 0; i < 1000; i++ {
		ag.AppendSystem("history")
	}
	app.Draw()
	v := app.agentView(app.mgr.ActiveWorkspace().ActivePane().ID)
	v.scrollBy(50)
	app.Draw()
	ag.AppendSystem("another message")
	app.Draw()
	if v.scrollLines != 51 || len(v.cache) != 1001 {
		t.Fatalf("scroll=%d cache=%d", v.scrollLines, len(v.cache))
	}
	if err := ag.Clear(); err != nil {
		t.Fatal(err)
	}
	app.Draw()
	if len(v.cache) != 0 {
		t.Fatal("stale cache")
	}
}

func TestUppercaseLocalKeysReachTheirHandlers(t *testing.T) {
	app, _, _, dir := newTestApp(t, 140, 40)
	ws := app.mgr.ActiveWorkspace()
	for _, name := range []string{"a.go", "b.go"} {
		path := filepath.Join(dir, name)
		ws.Review.RecordAgentWrite(path, "package main\n", true, "package main\n// edited\n", "dodo")
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "d", tcell.ModAlt))
	app.Draw()
	dv := app.diffView(ws.ActivePane().ID)
	dv.focusFiles = false
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "n", tcell.ModNone))
	if dv.fileIdx != 1 {
		t.Fatalf("expected n to move to the next file's hunk, got file %d", dv.fileIdx)
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "N", tcell.ModNone))
	if dv.fileIdx != 0 {
		t.Fatalf("expected N to move back to the previous hunk, got file %d", dv.fileIdx)
	}

	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "a", tcell.ModAlt))
	app.focus = FocusAgentLog
	av := app.agentView(ws.ActivePane().ID)
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "g", tcell.ModNone))
	if av.scrollLines == 0 {
		t.Fatal("expected g to scroll to the top")
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "G", tcell.ModNone))
	if av.scrollLines != 0 {
		t.Fatalf("expected G to jump back to the bottom, got %d", av.scrollLines)
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "g", tcell.ModNone))
	av.selected = "block-1"
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "G", tcell.ModShift))
	if av.scrollLines != 0 || av.selected != "" {
		t.Fatalf("expected Shift+G to jump back to the bottom and clear selection, got scroll=%d selected=%q", av.scrollLines, av.selected)
	}
}

func TestCloseLastWorkspaceAndPaneSkipConfirm(t *testing.T) {
	app, _, _, _ := newTestApp(t, 140, 40)
	ws := app.mgr.ActiveWorkspace()
	// Closing a workspace must ALWAYS prompt for confirmation, even when it is the last one.
	app.closeWorkspace(ws.ID)
	if app.modal == nil || !app.modal.Confirm || !strings.Contains(app.modal.Title, "Close Workspace") {
		t.Fatalf("expected closing workspace to open confirmation modal, got %+v", app.modal)
	}
	app.modal = nil
	app.toast = ""
	app.closePane(ws.ActivePaneID)
	if app.modal != nil {
		t.Fatal("expected closing the only pane to skip confirmation modal")
	}
}

func TestSidebarDragResizeClampedAndHide(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 140, 40)
	app.Draw()
	if app.sidebarRect.W != sidebarDefaultWidth || app.canvasRect.X != sidebarDefaultWidth || app.sidebarDivider.X != app.canvasRect.X {
		t.Fatalf("expected initial sidebar width %d flush against canvas at x=%d with drag handle on pane left border, got side=%+v canvas=%+v div=%+v",
			sidebarDefaultWidth, sidebarDefaultWidth, app.sidebarRect, app.canvasRect, app.sidebarDivider)
	}
	checkTabAlignment := func() {
		t.Helper()
		x := app.canvasRect.X
		if len(app.tabHits) == 0 || app.tabHits[0].rect.X != x {
			t.Fatalf("expected first tab to start at pane border x=%d, got %+v", x, app.tabHits)
		}
		if ch, _, _ := scr.Get(x, app.topBarRect.Y); ch != "▐" {
			t.Fatalf("expected half-cell tab edge above pane border at x=%d, got %q", x, ch)
		}
	}
	checkTabAlignment()
	if len(app.paneHeaders) != 0 {
		t.Fatalf("unexpected header hitboxes on single-pane tab: %+v", app.paneHeaders)
	}
	// Single pane: left border sits at canvasRect.X in plain Border style without highlight or top line.
	if ch, st, _ := scr.Get(app.canvasRect.X, app.canvasRect.Y); ch != "│" || st != app.styles.Border {
		t.Fatalf("expected unhighlighted single-pane border │ at x=%d, got (%q, %v)", app.canvasRect.X, ch, st)
	}
	if ch, st, _ := scr.Get(app.canvasRect.X, app.canvasRect.Y+app.canvasRect.H-1); ch != "│" || st != app.styles.Border {
		t.Fatalf("expected unhighlighted single-pane bottom border │ at x=%d, got (%q, %v)", app.canvasRect.X, ch, st)
	}
	if ch, _, _ := scr.Get(app.canvasRect.X+1, app.canvasRect.Y); ch == "─" {
		t.Fatalf("expected no top line on single pane, got %q", ch)
	}
	if ch, _, _ := scr.Get(app.canvasRect.X-1, app.canvasRect.Y+2); ch != " " && ch != "" {
		t.Fatalf("expected no separate workspace divider line left of pane border, got %q", ch)
	}
	checkSidebarLayout := func() {
		t.Helper()
		checkTabAlignment()
		r := app.sidebarRect
		row := screenRegionText(scr, r.X, r.Y+r.H-1, r.W, 1)
		if !strings.Contains(row, "+ Space") {
			t.Fatalf("expected footer dock button + Space at sidebar width %d, got %q", r.W, row)
		}
		if r.W >= 18 && !strings.Contains(row, "+ Tab") {
			t.Fatalf("expected footer dock button + Tab at sidebar width %d, got %q", r.W, row)
		}
		if r.W >= 28 && !strings.Contains(row, "Settings") {
			t.Fatalf("expected Settings button in wide footer dock at width %d, got %q", r.W, row)
		}
	}
	checkSidebarLayout()

	// Start dragging the pane's left border -> resizes sidebar directly without drawing a second vertical line.
	divX, divY := app.canvasRect.X, app.canvasRect.Y+2
	app.HandleEvent(tcell.NewEventMouse(divX, divY, tcell.Button1, tcell.ModNone))
	if !app.dragSidebar {
		t.Fatal("expected mouse press on leftmost pane border to start sidebar drag")
	}
	app.Draw()
	if ch, _, _ := scr.Get(app.canvasRect.X, app.canvasRect.Y); ch != "│" {
		t.Fatalf("expected straight sidebar guide while dragging, got %q", ch)
	}
	if ch, _, _ := scr.Get(app.canvasRect.X, divY); ch != "│" {
		t.Fatalf("expected pane left border │ at drag column, got %q", ch)
	}
	if ch, _, _ := scr.Get(app.canvasRect.X-1, divY); ch != " " && ch != "" {
		t.Fatalf("expected no duplicate workspace line beside pane border during drag, got %q", ch)
	}

	// Drag right to 34 -> resizes to 34 and moves pane left border directly to x=34.
	app.HandleEvent(tcell.NewEventMouse(34, divY, tcell.Button1, tcell.ModNone))
	app.Draw()
	if app.sidebarRect.W != 34 || app.canvasRect.X != 34 {
		t.Fatalf("expected sidebar resized to 34 with pane border at x=34, got side=%+v canvas=%+v", app.sidebarRect, app.canvasRect)
	}
	if ch, _, _ := scr.Get(34, divY); ch != "│" {
		t.Fatalf("expected pane left border │ moved to x=34, got %q", ch)
	}
	if ch, _, _ := scr.Get(33, divY); ch != " " && ch != "" {
		t.Fatalf("expected no extra workspace line at x=33 during drag, got %q", ch)
	}
	checkSidebarLayout()

	// Drag far right (x=120) -> clamped at sidebarMaxForScreen(140) == sidebarMaxWidth (44).
	app.HandleEvent(tcell.NewEventMouse(120, divY, tcell.Button1, tcell.ModNone))
	app.Draw()
	wantMax := sidebarMaxForScreen(140)
	if app.sidebarRect.W != wantMax || app.canvasRect.X != wantMax {
		t.Fatalf("expected sidebar clamped to max %d, got side=%d canvasX=%d", wantMax, app.sidebarRect.W, app.canvasRect.X)
	}
	checkSidebarLayout()

	// Drag left to x=6 (above hide threshold 4, below min 14) -> clamped at sidebarMinWidth (14).
	app.HandleEvent(tcell.NewEventMouse(6, divY, tcell.Button1, tcell.ModNone))
	app.Draw()
	if app.sidebarRect.W != sidebarMinWidth || app.canvasRect.X != sidebarMinWidth {
		t.Fatalf("expected sidebar clamped to min %d, got side=%d canvasX=%d", sidebarMinWidth, app.sidebarRect.W, app.canvasRect.X)
	}
	checkSidebarLayout()

	// Drag left past hide threshold (x=3) -> collapses sidebar and leaves FocusSidebar.
	app.focus = FocusSidebar
	app.HandleEvent(tcell.NewEventMouse(3, divY, tcell.Button1, tcell.ModNone))
	app.Draw()
	if app.sidebarOpen || app.sidebarRect.W != 0 || app.canvasRect.X != 0 {
		t.Fatalf("expected dragging past hide threshold to hide sidebar, open=%v side=%+v canvas=%+v", app.sidebarOpen, app.sidebarRect, app.canvasRect)
	}
	if app.focus == FocusSidebar {
		t.Fatal("expected focus to leave sidebar when hidden by drag")
	}

	// Release mouse button -> drag ends; toggling back open restores sidebar cleanly.
	app.HandleEvent(tcell.NewEventMouse(3, divY, tcell.ButtonNone, tcell.ModNone))
	if app.dragSidebar {
		t.Fatal("expected mouse release to end sidebar drag")
	}
	app.toggleSidebar()
	app.Draw()
	if !app.sidebarOpen || app.sidebarRect.W < sidebarMinWidth || app.sidebarRect.W > wantMax {
		t.Fatalf("expected re-opened sidebar width in [%d, %d], got open=%v w=%d",
			sidebarMinWidth, wantMax, app.sidebarOpen, app.sidebarRect.W)
	}
	checkSidebarLayout()
	r := app.sidebarRect
	app.HandleEvent(tcell.NewEventMouse(r.X+r.W/2, r.Y+r.H-1, tcell.Button1, tcell.ModNone))
	if app.modal == nil || app.modal.Title != "New Workspace" {
		t.Fatal("clicking the centered + Space button should open New Workspace")
	}
}

func TestTabEdgeUsesVisibleTabFill(t *testing.T) {
	for _, mode := range []string{"color", "mono", "ascii"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("NO_COLOR", "")
			if mode == "mono" {
				t.Setenv("NO_COLOR", "1")
			}
			app, scr, _, _ := newTestApp(t, 140, 40)
			app.ascii = mode == "ascii"
			app.Draw()
			x, y := app.sidebarDivider.X, app.topBarRect.Y
			ch, edge, _ := scr.Get(x, y)
			label, tab, _ := scr.Get(x+1, y)
			if label != "1" || tab != app.styles.ActiveTab {
				t.Fatalf("tab text moved: %q, %v", label, tab)
			}
			if mode == "ascii" {
				if ch != " " || edge != app.styles.Chrome {
					t.Fatalf("ASCII edge overhang: %q, %v", ch, edge)
				}
				return
			}
			fill := tab.GetBackground()
			if tab.HasReverse() {
				fill = tab.GetForeground()
			}
			if ch != "▐" || edge.GetForeground() != fill || edge.GetBackground() != app.styles.Chrome.GetBackground() || edge.HasReverse() {
				t.Fatalf("wrong tab edge: %q, %v, tab %v", ch, edge, tab)
			}
		})
	}
}

func TestFirstTabEdgeAboveSplitPaneDivider(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 140, 40)
	if _, err := app.mgr.SplitActive(core.SplitHorizontal, core.PaneTerminal); err != nil {
		t.Fatal(err)
	}
	app.newWorkspaceTab()
	app.Draw()
	x, y := app.sidebarDivider.X, app.topBarRect.Y
	app.HandleEvent(tcell.NewEventMouse(x, y, tcell.Button1, tcell.ModNone))
	app.HandleEvent(tcell.NewEventMouse(x, y, tcell.ButtonNone, tcell.ModNone))
	app.Draw()
	if app.dragSidebar || len(app.tabHits) != 2 || !app.tabHits[0].active {
		t.Fatalf("clicking the first tab's left padding should switch to the split tab, got %+v", app.tabHits)
	}
	if ch, _, _ := scr.Get(x, y); ch != "▐" {
		t.Fatalf("expected half-cell edge above the split pane, got %q", ch)
	}
	if ch, _, _ := scr.Get(x, app.canvasRect.Y); ch != "│" {
		t.Fatalf("expected the sidebar divider to start at the pane header, got %q", ch)
	}
}

func TestSidebarShowsAndControlsWorkspaceTabs(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 140, 40)
	ws1 := app.mgr.ActiveWorkspace()
	app.mgr.RenameWorkspaceTab("Alpha")
	app.newWorkspaceTab()
	app.mgr.RenameWorkspaceTab("Beta")
	app.Draw()

	// By default, multi-tab workspaces stay compact in the sidebar (▸2t) to avoid
	// duplicating the Top Bar tab strip, and expand on demand when clicking ▸2t.
	lines := strings.Split(screenText(scr), "\n")
	sidebarSlice := func(y int) string {
		if y < 0 || y >= len(lines) {
			return ""
		}
		var b strings.Builder
		for x := app.sidebarRect.X; x < app.sidebarRect.X+app.sidebarRect.W; x++ {
			cell, _, _ := scr.Get(x, y)
			if cell == "" {
				b.WriteByte(' ')
			} else {
				b.WriteString(cell)
			}
		}
		return b.String()
	}
	readSidebar := func() string {
		var sb strings.Builder
		for y := app.sidebarRect.Y; y < app.sidebarRect.Y+app.sidebarRect.H; y++ {
			sb.WriteString(sidebarSlice(y))
			sb.WriteByte('\n')
		}
		return sb.String()
	}
	compactSB := readSidebar()
	if !strings.Contains(compactSB, "▸") || !strings.Contains(compactSB, "2t") {
		t.Fatalf("expected leading ▸ caret and 2t tab count badge in collapsed sidebar:\n%s", compactSB)
	}
	if strings.Contains(compactSB, "├─ 1 Alpha") {
		t.Fatalf("expected child tabs hidden until workspace is expanded:\n%s", compactSB)
	}
	// Click the leading ▸ caret to expand child tabs on demand.
	toggleRow, toggleX := -1, -1
	for y := app.sidebarRect.Y; y < app.sidebarRect.Y+app.sidebarRect.H; y++ {
		part := sidebarSlice(y)
		if strings.Contains(part, "1 main") {
			if pos := strings.Index(part, "▸"); pos >= 0 {
				toggleRow = y
				toggleX = displayWidth(part[:pos])
				break
			}
		}
	}
	if toggleRow < 0 || toggleX < 0 {
		t.Fatalf("expected clickable leading ▸ caret in sidebar:\n%s", compactSB)
	}
	app.HandleEvent(tcell.NewEventMouse(toggleX, toggleRow, tcell.Button1, tcell.ModNone))
	app.HandleEvent(tcell.NewEventMouse(toggleX, toggleRow, tcell.ButtonNone, tcell.ModNone))
	app.Draw()
	expandedSB := readSidebar()
	if !strings.Contains(expandedSB, "├─ 1 Alpha") || !strings.Contains(expandedSB, "└─ 2 Beta") {
		t.Fatalf("expected both tabs listed as tree items after expanding sidebar workspace:\n%s", expandedSB)
	}

	// Create a second workspace so we can verify cross-workspace direct tab click.
	ws2, _ := app.mgr.CreateSharedWorkspace("Second", core.PaneAgent)
	app.Draw()
	if app.mgr.ActiveWorkspace().ID != ws2.ID {
		t.Fatal("expected ws2 active")
	}

	// Find rows inside the sidebar containing "1 Alpha" and "2 Beta".
	alphaRow, betaRow := -1, -1
	for y := app.sidebarRect.Y; y < app.sidebarRect.Y+app.sidebarRect.H; y++ {
		part := sidebarSlice(y)
		if strings.Contains(part, "1 Alpha") {
			alphaRow = y
		}
		if strings.Contains(part, "2 Beta") {
			betaRow = y
			if strings.Contains(part, "×") {
				t.Fatalf("expected unselected Beta row not to show permanent ×: %q", part)
			}
		}
	}
	if alphaRow < 0 || betaRow < 0 {
		t.Fatalf("expected Alpha and Beta tab rows visible in sidebar")
	}
	app.HandleEvent(tcell.NewEventMouse(6, alphaRow, tcell.Button1, tcell.ModNone))
	app.HandleEvent(tcell.NewEventMouse(6, alphaRow, tcell.ButtonNone, tcell.ModNone))
	app.Draw()
	if app.mgr.ActiveWorkspace().ID != ws1.ID {
		t.Fatalf("expected clicking Alpha tab to activate ws1, got ws %d", app.mgr.ActiveWorkspace().ID)
	}
	_, tabs := app.mgr.WorkspaceTabs()
	if len(tabs) != 2 || !tabs[0].Active || tabs[0].Title != "Alpha" {
		t.Fatalf("expected Alpha tab active after sidebar click, got %+v", tabs)
	}

	// Focus Beta row in sidebar so its contextual × button appears, then click it to close Beta.
	app.focus = FocusSidebar
	app.sidebarIdx = 2 // ws1=0, Alpha=1, Beta=2
	app.Draw()
	betaRow = -1
	closeX := -1
	for y := app.sidebarRect.Y; y < app.sidebarRect.Y+app.sidebarRect.H; y++ {
		part := sidebarSlice(y)
		if strings.Contains(part, "2 Beta") {
			betaRow = y
			if pos := strings.LastIndex(part, "×"); pos >= 0 {
				closeX = displayWidth(part[:pos])
			}
			break
		}
	}
	if betaRow < 0 || closeX < 0 {
		t.Fatalf("expected clickable × on focused Beta sidebar tab row, row=%d x=%d\n%s", betaRow, closeX, readSidebar())
	}
	app.HandleEvent(tcell.NewEventMouse(closeX, betaRow, tcell.Button1, tcell.ModNone))
	app.HandleEvent(tcell.NewEventMouse(closeX, betaRow, tcell.ButtonNone, tcell.ModNone))
	app.Draw()
	_, tabs = app.mgr.WorkspaceTabs()
	if len(tabs) != 1 || tabs[0].Title != "Alpha" {
		t.Fatalf("expected Beta tab closed via sidebar ×, remaining tabs=%+v", tabs)
	}

	// Keyboard navigation in FocusSidebar: press 't' to open New Tab picker, confirm to add a tab, move with j/k and switch via Enter.
	app.focus = FocusSidebar
	app.sidebarIdx = 0 // ws1
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "t", tcell.ModNone))
	app.Draw()
	if app.modal == nil || !strings.HasPrefix(app.modal.Title, "New Tab") {
		t.Fatalf("expected 't' in sidebar to open New Tab pane picker, got %+v", app.modal)
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	app.Draw()
	_, tabs = app.mgr.WorkspaceTabs()
	if len(tabs) != 2 || !tabs[1].Active {
		t.Fatalf("expected confirming 't' picker in sidebar to create and activate 2nd tab, got %+v", tabs)
	}
	app.focus = FocusSidebar
	app.sidebarIdx = 1 // child tab 1 (Alpha)
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	app.Draw()
	_, tabs = app.mgr.WorkspaceTabs()
	if !tabs[0].Active {
		t.Fatalf("expected Enter on sidebar tab entry 1 to activate Alpha, got %+v", tabs)
	}
}

func TestExternalAgentHookBadgeAndJumpToPermission(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 140, 40)
	tp := app.mgr.FocusKind(core.PaneTerminal)
	if tp == nil {
		t.Fatal("expected terminal pane")
	}

	// Running external agent renders spinner badge on terminal header and top bar active pill.
	tp.SetExternalAgent(&core.ExternalAgentStatus{
		Agent: "claude",
		State: "running",
		Tool:  "Bash",
	})
	app.Draw()
	txt := screenText(scr)
	if !strings.Contains(txt, "Claude") || !strings.Contains(txt, "Bash") || !strings.Contains(txt, "1 active") {
		t.Fatalf("expected external agent running badge on terminal & top bar:\n%s", txt)
	}

	// Permission request renders warning badge and Alt+P jumps focus to the Terminal pane.
	tp.SetExternalAgent(&core.ExternalAgentStatus{
		Agent:   "claude",
		State:   "permission",
		Tool:    "Bash",
		Message: "Approve command",
	})
	app.mgr.FocusKind(core.PaneAgent)
	app.SyncFocusWithActivePane()
	app.Draw()
	txt = screenText(scr)
	if !strings.Contains(txt, "⚠ Approval") || !strings.Contains(txt, "⚠ 1 perm") {
		t.Fatalf("expected external agent permission badge on terminal & top bar:\n%s", txt)
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "p", tcell.ModAlt))
	if app.focus != FocusTerminal {
		t.Fatalf("expected Alt+P to jump focus to FocusTerminal for external agent permission, got %v", app.focus)
	}
}

func TestInboxToastTopBadgeModalAndJumpToPane(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 140, 40)
	tp := app.mgr.FocusKind(core.PaneTerminal)
	if tp == nil {
		t.Fatal("expected terminal pane")
	}
	// Focus back on Agent pane so we can verify jumping back to Terminal pane from Inbox.
	app.mgr.FocusKind(core.PaneAgent)
	app.SyncFocusWithActivePane()
	app.Draw()

	// 1. Deliver an external hook message into the shared inbox -> triggers toast + top-bar ✉ 1 badge.
	ws := app.mgr.ActiveWorkspace()
	app.mgr.PostInbox(inbox.Message{
		WorkspaceID: ws.ID,
		PaneID:      tp.ID,
		From:        "claude",
		To:          "*",
		Kind:        "done",
		Event:       "Stop",
		Title:       "Done: Auth tests passed",
		Body:        "All 42 authentication tests passed.\nReady for review in auth_test.go.",
	})
	app.Draw()
	txt := screenText(scr)
	if !strings.Contains(app.toast, "[claude]") || !strings.Contains(app.toast, "Auth tests passed") {
		t.Fatalf("expected automatic hook toast in bottom bar, got %q", app.toast)
	}
	topRow := strings.Split(txt, "\n")[0]
	if !strings.Contains(topRow, "✉ 1") {
		t.Fatalf("expected unread inbox badge ✉ 1 in top bar: %s", topRow)
	}

	for x := 0; x < 140; x++ {
		if ch, st, _ := scr.Get(x, 0); ch == "✉" && st != app.styles.Chrome {
			t.Fatalf("expected inbox to use standard top bar colors, got %v", st)
		}
	}

	// 2. Open Menu -> click Inbox button -> opens Inbox as a dedicated workspace tab.
	footer := strings.Split(txt, "\n")[39]
	menuPos := strings.Index(footer, "Menu")
	if menuPos < 0 {
		t.Fatalf("expected Menu button in bottom bar: %s", footer)
	}
	app.HandleEvent(tcell.NewEventMouse(menuPos+2, 39, tcell.Button1, tcell.ModNone))
	app.HandleEvent(tcell.NewEventMouse(menuPos+2, 39, tcell.ButtonNone, tcell.ModNone))
	app.Draw()
	if app.modal == nil {
		t.Fatal("expected Menu dropdown to open")
	}
	inboxIdx := -1
	for i, it := range app.modal.Visible {
		if strings.Contains(it.Label, "Inbox") && strings.Contains(it.Badge, "1") {
			inboxIdx = i
			break
		}
	}
	if inboxIdx < 0 {
		t.Fatalf("expected Inbox item with unread badge in Menu dropdown, got %+v", app.modal.Visible)
	}
	app.activateModalItem(inboxIdx)
	app.Draw()

	if app.focus != FocusInbox || ws.ActivePane() == nil || ws.ActivePane().Kind != core.PaneInbox {
		t.Fatalf("expected Menu Inbox to open and focus PaneInbox tab, got focus=%v active=%+v", app.focus, ws.ActivePane())
	}
	_, tabs := app.mgr.WorkspaceTabs()
	if len(tabs) != 2 || !tabs[1].Active || tabs[1].Title != "Inbox" {
		t.Fatalf("expected Inbox opened as tab 2, got %+v", tabs)
	}
	inboxPane := ws.ActivePane()
	iv := app.inboxView(inboxPane.ID)
	if iv.detailID != 0 {
		t.Fatalf("expected Inbox to start in list view, got detailID=%d", iv.detailID)
	}

	// 3. Press Enter on the message -> marks read and opens full Detail View.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	app.Draw()
	if iv.detailID == 0 {
		t.Fatal("expected Enter on inbox row to open message detail view")
	}
	if app.mgr.UnreadInboxCount("human", 0) != 0 {
		t.Fatalf("expected unread count 0 after opening message detail, got %d", app.mgr.UnreadInboxCount("human", 0))
	}
	detailScreen := screenText(scr)
	if !strings.Contains(detailScreen, "All 42 authentication tests passed.") || !strings.Contains(detailScreen, "Back") {
		t.Fatalf("expected full message body and Back button in detail view:\n%s", detailScreen)
	}

	// 4. Press Esc in Detail View -> returns to Inbox list; press Esc again -> closes Inbox tab back to Tab 1.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone))
	app.Draw()
	if iv.detailID != 0 || app.focus != FocusInbox {
		t.Fatalf("expected first Esc to exit detail view back to Inbox list, got detailID=%d focus=%v", iv.detailID, app.focus)
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone))
	app.Draw()
	_, tabs = app.mgr.WorkspaceTabs()
	if len(tabs) != 1 || !tabs[0].Active || app.focus == FocusInbox {
		t.Fatalf("expected second Esc to close Inbox tab and return to Tab 1, got tabs=%+v focus=%v", tabs, app.focus)
	}

	// 5. Press Alt+I -> reopens Inbox tab; Enter opens detail; press g -> jumps focus to source Terminal pane.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "i", tcell.ModAlt))
	app.Draw()
	if app.focus != FocusInbox {
		t.Fatalf("expected Alt+I to open FocusInbox, got %v", app.focus)
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	app.Draw()
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "g", tcell.ModNone))
	app.Draw()
	if app.focus != FocusTerminal || ws.ActivePaneID != tp.ID {
		t.Fatalf("expected pressing g in inbox detail to focus source terminal pane %d, got focus=%v active=%d", tp.ID, app.focus, ws.ActivePaneID)
	}

	// 6. Inline compose (`n`) in Inbox tab posts a direct message from human to codex.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "i", tcell.ModAlt))
	app.Draw()
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone)) // exit detail if still open
	app.Draw()
	if app.focus != FocusInbox {
		app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "i", tcell.ModAlt))
		app.Draw()
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "n", tcell.ModNone))
	for _, r := range "@codex please review" {
		app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, string(r), tcell.ModNone))
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	direct := app.mgr.ListInbox(inbox.Filter{DirectTo: "codex"})
	if len(direct) != 1 || direct[0].From != "human" || direct[0].Body != "please review" {
		t.Fatalf("expected direct message to codex via inline inbox compose, got %+v", direct)
	}

	// 7. Slash command `/inbox @gemini check diff` also posts a direct message.
	app.mgr.FocusKind(core.PaneAgent)
	app.SyncFocusWithActivePane()
	ap := ws.ActivePane()
	av := app.agentView(ap.ID)
	av.input = []rune("/inbox @gemini check diff")
	av.cursor = len(av.input)
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	directGemini := app.mgr.ListInbox(inbox.Filter{DirectTo: "gemini"})
	if len(directGemini) != 1 || directGemini[0].From != "human" || directGemini[0].Body != "check diff" {
		t.Fatalf("expected direct message to gemini via /inbox slash command, got %+v", directGemini)
	}
}

func TestTerminalFaintBlendAndCursorStyle(t *testing.T) {
	// The explicit RGB and contrast assertions require color rendering.
	t.Setenv("NO_COLOR", "")
	app, _, _, _ := newTestApp(t, 120, 36)
	app.SetTheme("github-light", false)

	// 1. Faint/dim text on RGB themes preserves native SGR 2 Dim without mutating RGB fg.
	normalSt := app.uvCellStyle(uv.Style{})
	faintSt := app.uvCellStyle(uv.Style{Attrs: uv.AttrFaint})
	if !faintSt.HasDim() {
		t.Fatalf("expected native Dim preserved on RGB theme github-light")
	}
	if faintSt.GetForeground() != normalSt.GetForeground() {
		t.Fatalf("expected AttrFaint not to pre-blend RGB foreground (avoiding double-dim): normal=%v faint=%v", normalSt.GetForeground(), faintSt.GetForeground())
	}
	// Explicit RGB fg+bg + AttrFaint also preserves native Dim without stripping SGR 2.
	explicitFaint := app.uvCellStyle(uv.Style{
		Fg:    color.RGBA{R: 200, G: 200, B: 200, A: 255},
		Bg:    color.RGBA{R: 24, G: 24, B: 24, A: 255},
		Attrs: uv.AttrFaint,
	})
	if !explicitFaint.HasDim() {
		t.Fatalf("expected native Dim preserved for explicit RGB fg+bg cell")
	}
	if explicitFaint.GetForeground() != tcell.NewRGBColor(200, 200, 200) {
		t.Fatalf("expected explicit RGB fg unchanged under native Dim, got %v", explicitFaint.GetForeground())
	}

	// 2. Low-contrast reverse cell (e.g. near-white fg on white bg) falls back to high-contrast theme inversion.
	revSt := app.uvCellStyle(uv.Style{
		Fg:    color.RGBA{R: 250, G: 250, B: 250, A: 255},
		Attrs: uv.AttrReverse,
	})
	if diff := colorLuminanceDiff(revSt.GetForeground(), revSt.GetBackground()); diff < 120 {
		t.Fatalf("expected high contrast on guarded reverse cell, got luminance diff %d", diff)
	}

	// 3. RGB theme cursor color uses palette FG; terminal-default uses ColorReset and native Dim/Reverse.
	if got := app.defaultCursorColor(); got != app.palette.FG {
		t.Fatalf("expected defaultCursorColor=%v for RGB theme, got %v", app.palette.FG, got)
	}
	app.SetTheme("terminal-default", false)
	if got := app.defaultCursorColor(); got != tcell.ColorReset {
		t.Fatalf("expected ColorReset for terminal-default theme, got %v", got)
	}
	if defFaint := app.uvCellStyle(uv.Style{Attrs: uv.AttrFaint}); !defFaint.HasDim() {
		t.Fatal("expected native Dim preserved on terminal-default theme")
	}
	if defExplicitFaint := app.uvCellStyle(uv.Style{
		Fg:    color.RGBA{R: 200, G: 200, B: 200, A: 255},
		Bg:    color.RGBA{R: 24, G: 24, B: 24, A: 255},
		Attrs: uv.AttrFaint,
	}); !defExplicitFaint.HasDim() {
		t.Fatal("expected native Dim preserved on terminal-default theme with explicit RGB fg+bg")
	}

	// 4. VT cursor style translation.
	if got := vtCursorStyleToTcell(xvt.CursorBar, false); got != tcell.CursorStyleSteadyBar {
		t.Fatalf("expected SteadyBar, got %v", got)
	}
	if got := vtCursorStyleToTcell(xvt.CursorUnderline, true); got != tcell.CursorStyleBlinkingUnderline {
		t.Fatalf("expected BlinkingUnderline, got %v", got)
	}
	if got := vtCursorStyleToTcell(xvt.CursorBlock, false); got != tcell.CursorStyleSteadyBlock {
		t.Fatalf("expected SteadyBlock, got %v", got)
	}

	// 5. Full CJK faint/dim ghost-text run preserves Dim across every wide glyph on both RGB and terminal-default themes.
	sess := terminal.NewPipeSession(io.Discard, 80, 10, nil)
	defer sess.Close()
	sess.Feed([]byte("> \x1b[2m推送到远程并删除分支按钮\x1b[22m"))
	for _, themeName := range []string{"dodo", "github-light", "terminal-default"} {
		app.SetTheme(themeName, false)
		for i, want := range []string{"推", "送", "到", "远", "程", "并", "删", "除", "分", "支", "按", "钮"} {
			col := 2 + i*2
			cell := sess.VT.CellAt(col, 0)
			if cell == nil || cell.Content != want || cell.Width != 2 {
				t.Fatalf("theme=%s cell[%d] = %+v, want %q width 2", themeName, col, cell, want)
			}
			if cell.Style.Attrs&uv.AttrFaint == 0 {
				t.Fatalf("theme=%s cell[%d] (%q) lost AttrFaint in VT buffer", themeName, col, want)
			}
			if st := app.uvCellStyleForSession(cell.Style, sess); !st.HasDim() {
				t.Fatalf("theme=%s cell[%d] (%q) lost Dim style", themeName, col, want)
			}
		}
	}
}

func TestAgentComposerUniformInputBackground(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	app, scr, mt, _ := newTestApp(t, 120, 36)
	app.SetTheme("github-light", false)
	app.Draw()

	// Locate the placeholder input row in the dodo harness pane.
	lines := strings.Split(strings.TrimSuffix(screenText(scr), "\n"), "\n")
	inputY := -1
	for y, ln := range lines {
		if strings.Contains(ln, "Ask dodo anything") {
			inputY = y
			break
		}
	}
	if inputY < 0 {
		t.Fatalf("expected composer placeholder row on screen:\n%s", screenText(scr))
	}
	ws := app.mgr.ActiveWorkspace()
	ap := ws.ActivePane()
	if ap == nil {
		t.Fatal("expected active agent pane")
	}
	// Only the active caret may interrupt the uniform composer tint.
	cursor := mt.Pos()
	for y := inputY - 1; y <= inputY+1; y++ {
		for x := ap.Rect.X + 1; x < ap.Rect.X+ap.Rect.W-1; x++ {
			_, st, _ := scr.Get(x, y)
			if x == int(cursor.X) && y == int(cursor.Y) {
				if contrastRatio(st.GetBackground(), app.palette.Raised) < 3 {
					t.Fatal("composer cursor blends into the input background")
				}
				continue
			}
			if bg := st.GetBackground(); bg != app.palette.Raised {
				t.Fatalf("composer cell (%d,%d) has bg=%v, want %v", x, y, bg, app.palette.Raised)
			}
		}
	}
	app.styles.Raised = app.styles.Raised.Background(app.styles.Base.GetBackground())
	app.Draw()
	if !strings.Contains(strings.Split(screenText(scr), "\n")[inputY-1], strings.Repeat(app.glyphs().h, 4)) {
		t.Fatal("transparent composer missing divider")
	}
}

type dummyTermBackend struct {
	closed chan struct{}
	once   sync.Once
}

func (b *dummyTermBackend) Read(_ []byte) (int, error)  { <-b.closed; return 0, io.EOF }
func (b *dummyTermBackend) Write(p []byte) (int, error) { return len(p), nil }
func (b *dummyTermBackend) Close() error {
	b.once.Do(func() { close(b.closed) })
	return nil
}
func (b *dummyTermBackend) Resize(_, _ int) error { return nil }
func (b *dummyTermBackend) Wait() error           { <-b.closed; return nil }
func (b *dummyTermBackend) Inspect(_, _ string) (terminal.Inspection, bool) {
	return terminal.Inspection{}, false
}

func TestInboxEscConfirmsWhenHiddenShellRunning(t *testing.T) {
	app, _, _, _ := newTestApp(t, 140, 40)
	_, tab1ID := app.mgr.ActiveWorkspaceTabID()

	// Open Inbox as tab 2.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "i", tcell.ModAlt))
	app.Draw()
	ws := app.mgr.ActiveWorkspace()
	_, tab2ID := app.mgr.ActiveWorkspaceTabID()
	if tab2ID == tab1ID || app.focus != FocusInbox {
		t.Fatalf("expected Inbox tab 2 active, got tab=%d focus=%v", tab2ID, app.focus)
	}

	// Split a live terminal on the Inbox tab, then hide it so Inbox is the only visible pane.
	tp, err := app.mgr.SplitActive(core.SplitHorizontal, core.PaneTerminal)
	if err != nil || tp == nil || tp.ActiveTerminal() == nil {
		t.Fatalf("expected split terminal pane, got %+v err=%v", tp, err)
	}
	sess, err := terminal.StartBackendWithOptions(&dummyTermBackend{closed: make(chan struct{})}, terminal.StartOptions{Width: 80, Height: 24})
	if err != nil {
		t.Fatalf("StartBackendWithOptions failed: %v", err)
	}
	tp.ActiveTerminal().VTMu.Lock()
	tp.ActiveTerminal().Session = sess
	tp.ActiveTerminal().Exited = false
	sess.Feed([]byte("\x1b]133;C\x07"))
	tp.ActiveTerminal().VTMu.Unlock()
	// Mark a hooked agent as actively running in the hidden terminal pane -> Esc in Inbox must prompt.
	tp.SetExternalAgent(&core.ExternalAgentStatus{
		Agent:     "claude",
		State:     "running",
		Tool:      "Bash",
		UpdatedAt: time.Now(),
	})
	if err := app.mgr.HidePane(tp.ID); err != nil {
		t.Fatalf("HidePane failed: %v", err)
	}
	app.SyncFocusWithActivePane()
	app.Draw()

	// Pressing Esc in Inbox must prompt before killing the hidden running agent.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone))
	app.Draw()
	if app.modal == nil || !app.modal.Confirm || app.modal.Title != "Close Tab?" {
		t.Fatalf("expected Close Tab confirm modal when hidden agent is running, got %+v", app.modal)
	}
	_, tabs := app.mgr.WorkspaceTabs()
	if len(tabs) != 2 || ws.Panes[tp.ID] == nil {
		t.Fatalf("expected tab 2 and hidden terminal preserved before confirm, tabs=%+v", tabs)
	}

	// Cancel -> tab 2 and hidden terminal stay alive.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "n", tcell.ModNone))
	app.Draw()
	_, tabs = app.mgr.WorkspaceTabs()
	if len(tabs) != 2 || ws.Panes[tp.ID] == nil {
		t.Fatalf("expected canceling confirm to keep tab 2 and hidden terminal alive")
	}

	// Press Esc again and confirm -> closes tab 2 and returns to tab 1.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "y", tcell.ModNone))
	app.Draw()
	_, curTabID := app.mgr.ActiveWorkspaceTabID()
	_, tabs = app.mgr.WorkspaceTabs()
	if len(tabs) != 1 || curTabID != tab1ID {
		t.Fatalf("expected confirmed Esc close to remove Inbox tab and return to tab %d, got tab=%d tabs=%+v", tab1ID, curTabID, tabs)
	}
}

func TestInboxEmptyDirectedReplyDoesNotBroadcast(t *testing.T) {
	app, _, _, _ := newTestApp(t, 140, 40)
	ws := app.mgr.ActiveWorkspace()
	app.mgr.PostInbox(inbox.Message{
		WorkspaceID: ws.ID,
		From:        "codex",
		To:          "*",
		Kind:        "done",
		Title:       "Finished review",
	})

	// Open Inbox and press r to reply to @codex.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "i", tcell.ModAlt))
	app.Draw()
	p := ws.ActivePane()
	iv := app.inboxView(p.ID)

	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "r", tcell.ModNone))
	if !iv.composing || iv.composeTo != "codex" || iv.composeInput != "" {
		t.Fatalf("expected reply compose targeted to codex with empty input, got %+v", iv)
	}

	// Pressing Enter with empty reply body must keep editing and NOT broadcast anything.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if !iv.composing || iv.composeTo != "codex" {
		t.Fatalf("expected empty directed reply to stay in compose mode, got %+v", iv)
	}
	if got := app.mgr.ListInbox(inbox.Filter{}); len(got) != 1 {
		t.Fatalf("expected zero messages sent on empty directed reply, got %+v", got)
	}

	// Typing a real reply and pressing Enter delivers directly to @codex (not broadcast).
	for _, r := range "looks good" {
		app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, string(r), tcell.ModNone))
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if iv.composing || iv.composeTo != "" {
		t.Fatalf("expected compose closed after valid reply, got %+v", iv)
	}
	direct := app.mgr.ListInbox(inbox.Filter{DirectTo: "codex"})
	if len(direct) != 1 || direct[0].IsBroadcast() || direct[0].Body != "looks good" {
		t.Fatalf("expected direct reply to codex, got %+v", direct)
	}
	if direct[0].PaneID != 0 {
		t.Fatalf("expected message sent from Inbox pane not to link back to Inbox paneID, got %d", direct[0].PaneID)
	}

	// Direct `@codex` without a body through freeform postHumanInboxText must also be rejected.
	if app.postHumanInboxText("@codex   ") {
		t.Fatal("expected bare @codex without body to be rejected")
	}
	if got := app.mgr.ListInbox(inbox.Filter{}); len(got) != 2 {
		t.Fatalf("expected bare @codex not to broadcast, got %+v", got)
	}

	// `/inbox @codex` missing body in Agent composer must keep user's input for editing.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone)) // close Inbox tab
	app.Draw()
	ap := ws.ActivePane()
	av := app.agentView(ap.ID)
	av.input = []rune("/inbox @codex")
	av.cursor = len(av.input)
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if string(av.input) != "/inbox @codex" {
		t.Fatalf("expected invalid /inbox @codex slash command to keep composer input, got %q", string(av.input))
	}
	if got := app.mgr.ListInbox(inbox.Filter{}); len(got) != 2 {
		t.Fatalf("expected invalid /inbox @codex not to post any message, got %+v", got)
	}
}

func TestPaneHeaderControlsLayoutAndPressedState(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 120, 32)
	ws := app.mgr.ActiveWorkspace()
	// Split once so the focused pane has both split and close controls.
	if _, err := app.mgr.SplitActive(core.SplitHorizontal, core.PaneTerminal); err != nil {
		t.Fatalf("SplitActive: %v", err)
	}
	app.Draw()
	active := ws.ActivePane()
	if active == nil {
		t.Fatal("expected active pane")
	}

	readTopBorder := func() string {
		var sb strings.Builder
		for x := active.Rect.X; x < active.Rect.X+active.Rect.W; x++ {
			cell, _, _ := scr.Get(x, active.Rect.Y)
			sb.WriteString(cell)
		}
		return sb.String()
	}

	uniBorder := readTopBorder()
	if !strings.Contains(uniBorder, " ◫  ⊟  □  × ") {
		t.Fatalf("expected grouped %q controls in pane border, got %q", " ◫  ⊟  □  × ", uniBorder)
	}

	t.Logf("unicode header: %q", uniBorder)

	// Opening a split dropdown renders its button in the pressed (pill) state.
	pressedChecked := false
	for x := active.Rect.X; x < active.Rect.X+active.Rect.W; x++ {
		if cell, _, _ := scr.Get(x, active.Rect.Y); cell == "◫" {
			app.HandleEvent(tcell.NewEventMouse(x, active.Rect.Y, tcell.Button1, tcell.ModNone))
			app.HandleEvent(tcell.NewEventMouse(x, active.Rect.Y, tcell.ButtonNone, tcell.ModNone))
			app.Draw()
			if app.modal == nil || !app.modal.Dropdown {
				t.Fatal("expected split dropdown to open")
			}
			_, st, _ := scr.Get(x, active.Rect.Y)
			_, pad, _ := scr.Get(x-1, active.Rect.Y)
			if st != app.styles.AccentPill || pad != app.styles.AccentPill {
				t.Fatalf("expected open split button to render as AccentPill chip")
			}
			app.HandleEvent(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone))
			app.Draw()
			if _, st, _ := scr.Get(x, active.Rect.Y); st == app.styles.AccentPill {
				t.Fatal("expected split button to leave pressed state after dropdown closes")
			}
			pressedChecked = true
			break
		}
	}
	if !pressedChecked {
		t.Fatalf("missing ◫ split button in pane header %q", uniBorder)
	}

	// ASCII mode must use "=" for split-down and "Z" for fullscreen so they do not blend into "---".
	app.ascii = true
	app.Draw()
	asciiBorder := readTopBorder()
	if !strings.Contains(asciiBorder, " |  =  Z  x ") {
		t.Fatalf("expected ASCII %q controls in pane border, got %q", " |  =  Z  x ", asciiBorder)
	}
	t.Logf("ascii header:   %q", asciiBorder)
}

func TestSinglePaneTabControlsAndFullscreenRestore(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 120, 32)
	app.Draw()
	ws := app.mgr.ActiveWorkspace()
	only := ws.ActivePane()
	if only == nil {
		t.Fatal("expected initial active pane")
	}
	readBorder := func(p *core.Pane) string {
		var sb strings.Builder
		for x := p.Rect.X; x < p.Rect.X+p.Rect.W; x++ {
			cell, _, _ := scr.Get(x, p.Rect.Y)
			sb.WriteString(cell)
		}
		return sb.String()
	}
	clickGlyph := func(p *core.Pane, glyph string) {
		t.Helper()
		for x := p.Rect.X; x < p.Rect.X+p.Rect.W; x++ {
			if cell, _, _ := scr.Get(x, p.Rect.Y); cell == glyph {
				app.HandleEvent(tcell.NewEventMouse(x, p.Rect.Y, tcell.Button1, tcell.ModNone))
				app.HandleEvent(tcell.NewEventMouse(x, p.Rect.Y, tcell.ButtonNone, tcell.ModNone))
				app.Draw()
				return
			}
		}
		t.Fatalf("glyph %q not found in pane header %q", glyph, readBorder(p))
	}

	if b := readBorder(only); strings.ContainsAny(b, "◫⊟□×") || strings.Contains(b, "dodo") {
		t.Fatalf("unexpected pane header: %q", b)
	}
	if top := screenRegionText(scr, 0, 0, 120, 1); !strings.Contains(top, "Idle") || !strings.Contains(top, " ◫  ⊟ ") || strings.ContainsAny(top, "□×") {
		t.Fatalf("expected status and only split buttons in tab bar: %q", top)
	}
	if body := app.paneContentRect(only); body.Y != only.Rect.Y || body.H != only.Rect.H {
		t.Fatalf("single pane lost a content row: %+v", body)
	}
	// Zoom remains available by keyboard. Fullscreen still needs a restore button.
	app.toggleZoom()
	app.Draw()
	if app.topBarRect != (core.Rect{}) || app.bottomBarRect != (core.Rect{}) || app.sidebarRect != (core.Rect{}) {
		t.Fatalf("expected top/bottom bars and sidebar hidden in fullscreen, got top=%+v bot=%+v side=%+v",
			app.topBarRect, app.bottomBarRect, app.sidebarRect)
	}
	if want := (core.Rect{X: 0, Y: 0, W: 120, H: 32}); only.Rect != want {
		t.Fatalf("expected fullscreen pane rect %+v, got %+v", want, only.Rect)
	}
	// The ❐ button itself lights up in AccentPill while fullscreen.
	zoomPillLit := false
	for x := only.Rect.X; x < only.Rect.X+only.Rect.W; x++ {
		if cell, st, _ := scr.Get(x, only.Rect.Y); cell == "❐" && st == app.styles.AccentPill {
			zoomPillLit = true
			break
		}
	}
	if !zoomPillLit {
		t.Fatalf("expected active AccentPill highlight on ❐ while fullscreen")
	}

	// 3. Clicking ❐ restores top bar, bottom bar, sidebar, and normal canvas.
	clickGlyph(only, "❐")
	if app.topBarRect.H != 1 || app.bottomBarRect.H != 1 || app.sidebarRect.W == 0 {
		t.Fatalf("expected chrome restored after exiting fullscreen, got top=%+v bot=%+v side=%+v",
			app.topBarRect, app.bottomBarRect, app.sidebarRect)
	}

	// 3b. Pressing Ctrl+B (toggleSidebar) while in fullscreen exits fullscreen and opens sidebar.
	app.toggleZoom()
	app.Draw()
	app.toggleSidebar()
	app.Draw()
	if app.topBarRect.H != 1 || app.sidebarRect.W == 0 {
		t.Fatalf("expected toggleSidebar from fullscreen to exit fullscreen and show sidebar, got top=%+v side=%+v",
			app.topBarRect, app.sidebarRect)
	}

	// 4. Open a second tab with a single busy Terminal pane -> clicking × asks to confirm
	//    WITHOUT offering an invalid "Hide (keep running)" option, and confirming closes tab 2.
	termTabPane := app.mgr.NewWorkspaceTabWithKind(core.PaneTerminal)
	termTabPane.SetExternalAgent(&core.ExternalAgentStatus{
		Agent:     "claude",
		State:     "running",
		UpdatedAt: time.Now(),
	})
	app.SyncFocusWithActivePane()
	app.Draw()
	if b := readBorder(termTabPane); strings.Contains(b, " × ") || termTabPane.BodyRect.Y != termTabPane.Rect.Y {
		t.Fatalf("unexpected header on sole terminal: %q", b)
	}
	activeTab := app.tabHits[1].rect
	x := activeTab.X + activeTab.W
	if ch, _, _ := scr.Get(x, activeTab.Y); ch != "×" {
		t.Fatal("missing tab close button")
	}
	app.HandleEvent(tcell.NewEventMouse(x, activeTab.Y, tcell.Button1, tcell.ModNone))
	app.HandleEvent(tcell.NewEventMouse(x, activeTab.Y, tcell.ButtonNone, tcell.ModNone))
	app.Draw()
	if app.modal == nil || app.modal.Title != "Close Tab?" {
		t.Fatalf("expected confirmation for busy tab, got %+v", app.modal)
	}
	for _, it := range app.modal.Items {
		if strings.Contains(it.Label, "Hide") {
			t.Fatalf("sole visible pane confirm modal must not offer invalid Hide option: %+v", app.modal.Items)
		}
	}
	// Confirm close (first item: Close tab) -> closes pane & tab 2 cleanly.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	app.Draw()
	if _, tabs := app.mgr.WorkspaceTabs(); len(tabs) != 1 {
		t.Fatalf("expected confirming × on sole pane in tab 2 to close tab 2, remaining tabs=%d", len(tabs))
	}
}

func TestTopBarAgentDoneNoticeAndHookOnlyTerminalStatus(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 140, 40)
	termPane, err := app.mgr.SplitActive(core.SplitHorizontal, core.PaneTerminal)
	if err != nil {
		t.Fatalf("SplitActive: %v", err)
	}
	// Focus Agent pane so termPane is unfocused in the background.
	agPane := app.mgr.FocusKind(core.PaneAgent)
	app.SyncFocusWithActivePane()
	app.Draw()

	// 1. Plain terminal command (no hook) must NOT show running badge or top-bar active pill.
	termPane.SetDetectedAgent(&core.DetectedTerminalAgent{
		Foreground:    "sleep",
		Running:       true,
		CommandActive: true,
		UpdatedAt:     time.Now(),
	})
	app.Draw()
	topRow := screenRegionText(scr, 0, 0, 140, 1)
	if strings.Contains(topRow, "active") {
		t.Fatalf("expected plain terminal command not to show active pill in top bar: %q", topRow)
	}
	termHeader := screenRegionText(scr, termPane.Rect.X, termPane.Rect.Y, termPane.Rect.W, 1)
	if strings.Contains(termHeader, "sleep") || strings.Contains(termHeader, "running") || strings.Contains(termHeader, "idle") {
		t.Fatalf("expected plain terminal header free of running/idle badges, got %q", termHeader)
	}

	// 2. Hook running -> top-right shows "1 active"; hook completed -> top-right shows "✓ claude done".
	t1 := time.Now()
	termPane.SetExternalAgent(&core.ExternalAgentStatus{
		Agent:     "claude",
		State:     "running",
		Tool:      "Edit",
		UpdatedAt: t1,
	})
	app.Draw()
	topRow = screenRegionText(scr, 0, app.bottomBarRect.Y, 140, 1)
	if !strings.Contains(topRow, "1 active") {
		t.Fatalf("expected footer '1 active' pill for hooked running agent, got %q", topRow)
	}

	termPane.SetExternalAgent(&core.ExternalAgentStatus{
		Agent:     "claude",
		State:     "completed",
		Message:   "All tests green",
		UpdatedAt: t1.Add(time.Second),
	})
	app.Draw()
	topRow = screenRegionText(scr, 0, 0, 140, 1)
	if !strings.Contains(topRow, "✓ claude done") {
		t.Fatalf("expected top-right completion pill '✓ claude done', got %q", topRow)
	}

	// Clicking the top-right completion pill jumps straight to termPane and clears the unread badge.
	// The active workspace tab can show a checkmark in the same style under NO_COLOR.
	const doneText = "✓ claude done"
	pillX := -1
	for x := 0; x < 140; x++ {
		if ch, st, _ := scr.Get(x, 0); ch == "✓" && st == app.styles.SuccessPill &&
			strings.HasPrefix(screenRegionText(scr, x, 0, displayWidth(doneText), 1), doneText) {
			pillX = x
			break
		}
	}
	if pillX < 0 {
		t.Fatalf("expected ✓ pill in SuccessPill style on top bar: %q", topRow)
	}
	app.HandleEvent(tcell.NewEventMouse(pillX, 0, tcell.Button1, tcell.ModNone))
	app.HandleEvent(tcell.NewEventMouse(pillX, 0, tcell.ButtonNone, tcell.ModNone))
	app.Draw()
	if app.mgr.ActiveWorkspace().ActivePane() != termPane {
		t.Fatalf("expected clicking top-right done pill to focus completed pane %d", termPane.ID)
	}
	topRow = screenRegionText(scr, 0, 0, 140, 1)
	if strings.Contains(topRow, "claude done") {
		t.Fatalf("expected top-right done pill cleared after jumping to pane: %q", topRow)
	}

	// 3. Repeat completion on focused pane (e.g. Codex notify hook) shows transient top-right pill.
	termPane.SetExternalAgent(&core.ExternalAgentStatus{
		Agent:     "codex",
		State:     "completed",
		Message:   "Turn 2 done",
		UpdatedAt: t1.Add(2 * time.Second),
	})
	app.Draw()
	topRow = screenRegionText(scr, 0, 0, 140, 1)
	if !strings.Contains(topRow, "✓ codex done") {
		t.Fatalf("expected transient top-right pill '✓ codex done' on focused pane completion, got %q", topRow)
	}
	_ = agPane
}

func TestPermissionDetailsButtonShowsFullScrollableCommandAndResolves(t *testing.T) {
	app, scr, _, root := newTestApp(t, 100, 26)
	agPane := app.mgr.ActiveWorkspace().ActivePane()
	if agPane == nil || agPane.Agent == nil {
		t.Fatal("expected active agent pane")
	}

	var cmdLines []string
	cmdLines = append(cmdLines, "rm -rf /tmp/staging-dir && \\")
	for i := 1; i <= 24; i++ {
		cmdLines = append(cmdLines, "  echo \"long-command-step-"+strings.Repeat("x", 36)+"\" && \\")
	}
	cmdLines = append(cmdLines, "  echo FINAL_COMMAND_TAIL_TOKEN_987654")
	longCmd := strings.Join(cmdLines, "\n")

	rawIn, err := json.Marshal(map[string]any{
		"command": longCmd,
		"cwd":     root,
		"risk":    "high",
		"reason":  "destructive removal outside workspace",
	})
	if err != nil {
		t.Fatal(err)
	}

	done := make(chan acp.RequestPermissionResult, 1)
	go func() {
		res, _ := agPane.Agent.RequestPermission(context.Background(), acp.RequestPermissionParams{
			ToolCall: acp.ToolCallSummary{
				ToolCallID: "native-cmd-test",
				Title:      "Run [HIGH]: " + longCmd,
				Kind:       "execute",
				RawInput:   rawIn,
			},
			Options: []acp.PermissionOption{
				{OptionID: "allow_once", Name: "Allow once", Kind: acp.PermissionAllowOnce},
				{OptionID: "reject_once", Name: "Reject", Kind: acp.PermissionRejectOnce},
			},
		})
		done <- res
	}()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if len(agPane.Agent.Snapshot().Permissions) == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(agPane.Agent.Snapshot().Permissions) != 1 {
		t.Fatal("timed out waiting for pending permission")
	}

	app.Draw()
	fullScreen := screenRegionText(scr, 0, 0, 100, 26)
	if !strings.Contains(fullScreen, "[d] Details") {
		t.Fatalf("expected clickable '[d] Details' button on inline permission card, screen:\n%s", fullScreen)
	}
	if strings.Contains(fullScreen, "FINAL_COMMAND_TAIL_TOKEN_987654") {
		t.Fatalf("expected inline card to abbreviate very long command before opening Details")
	}

	// Find and click the '[d] Details' button on the permission header row.
	clickX, clickY := -1, -1
	for y := 0; y < 26 && clickX < 0; y++ {
		row := screenRegionText(scr, 0, y, 100, 1)
		if idx := strings.Index(row, "[d] Details"); idx >= 0 {
			clickX = idx + 1
			clickY = y
		}
	}
	if clickX < 0 {
		t.Fatal("could not locate '[d] Details' click coordinates")
	}
	app.HandleEvent(tcell.NewEventMouse(clickX, clickY, tcell.Button1, tcell.ModNone))
	app.HandleEvent(tcell.NewEventMouse(clickX, clickY, tcell.ButtonNone, tcell.ModNone))
	app.Draw()

	if app.modal == nil || app.modal.Title != "Command Approval Details" || !app.modal.ScrollableBody {
		t.Fatalf("expected scrollable Command Approval Details modal after clicking Details, got %+v", app.modal)
	}
	modalTextTop := screenRegionText(scr, app.modal.rect.X, app.modal.rect.Y, app.modal.rect.W, app.modal.rect.H)
	if !strings.Contains(modalTextTop, "Risk: HIGH") || !strings.Contains(modalTextTop, "rm -rf /tmp/staging-dir") {
		t.Fatalf("expected Risk and start of command in details modal, got:\n%s", modalTextTop)
	}

	// Scroll to the bottom of the command using End key and verify the tail is completely visible.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnd, "", tcell.ModNone))
	app.Draw()
	modalTextBot := screenRegionText(scr, app.modal.rect.X, app.modal.rect.Y, app.modal.rect.W, app.modal.rect.H)
	if !strings.Contains(modalTextBot, "FINAL_COMMAND_TAIL_TOKEN_987654") {
		t.Fatalf("expected full untruncated command tail visible after scrolling to End, got:\n%s", modalTextBot)
	}

	// Press 'c' inside modal to copy the full command while keeping modal open.
	app.clipWriteFn = func(string) bool { return true }
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "c", tcell.ModNone))
	if app.modal == nil {
		t.Fatal("expected copying full command to keep details modal open")
	}
	if gotClip := app.clip.Internal(); gotClip != longCmd {
		t.Fatalf("expected copied clipboard text to match full command (%d bytes), got %d bytes", len(longCmd), len(gotClip))
	}

	// Press Esc to close details without deciding, then press 'd' shortcut to reopen, then 'a' to allow once.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEscape, "", tcell.ModNone))
	app.Draw()
	if app.modal != nil {
		t.Fatal("expected Esc to close details modal")
	}
	if len(agPane.Agent.Snapshot().Permissions) != 1 {
		t.Fatal("expected closing details modal not to resolve pending permission")
	}

	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "d", tcell.ModNone))
	app.Draw()
	if app.modal == nil || app.modal.Title != "Command Approval Details" {
		t.Fatalf("expected 'd' shortcut to reopen Command Approval Details modal, got %+v", app.modal)
	}

	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "a", tcell.ModNone))
	app.Draw()
	if app.modal != nil {
		t.Fatal("expected approving from details modal to dismiss modal")
	}
	select {
	case res := <-done:
		if res.Outcome.OptionID != "allow_once" {
			t.Fatalf("expected allow_once outcome, got %+v", res)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for permission resolution")
	}
}

func BenchmarkWorkbenchFrame(b *testing.B) {
	for _, mode := range []string{"idle", "picker", "terminal"} {
		b.Run(mode, func(b *testing.B) {
			a, _, _, _ := newTestApp(b, 140, 42)
			b.ReportAllocs()
			for b.Loop() {
				switch mode {
				case "picker":
					if a.modal == nil {
						a.openNewTabPickerModal()
					} else {
						a.modal = nil
					}
				case "terminal":
					a.togglePaneVisibility(core.PaneTerminal)
				}
				a.Draw()
			}
		})
	}
}

type initialResizeScreen struct {
	tcell.Screen
	events chan tcell.Event
	syncs  int
}

func (s *initialResizeScreen) EventQ() chan tcell.Event { return s.events }
func (s *initialResizeScreen) Sync()                    { s.syncs++; s.Screen.Sync() }

func TestInitialResizeDoesNotRepaintOrSwallowInput(t *testing.T) {
	a, scr, _, _ := newTestApp(t, 100, 32)
	s := &initialResizeScreen{Screen: scr, events: make(chan tcell.Event, 2)}
	defer close(s.events)
	a.screen, a.rawScreen = s, s
	s.events <- tcell.NewEventResize(100, 32)
	s.events <- tcell.NewEventKey(tcell.KeyRune, "t", tcell.ModAlt)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(5 * time.Millisecond):
				if p := a.mgr.ViewSnapshotFor(0, 0).ActivePane; p != nil && p.Kind == core.PaneTerminal {
					cancel()
					return
				}
			}
		}
	}()
	if err := a.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if s.syncs != 0 || ctx.Err() == context.DeadlineExceeded {
		t.Fatalf("unexpected redraw or missed key: syncs=%d, ctx=%v", s.syncs, ctx.Err())
	}
}

func TestInputCursorOverPlaceholderAndSelection(t *testing.T) {
	app, scr, mt, _ := newTestApp(t, 120, 36)
	check := func(first string, want vt.CursorStyle) {
		t.Helper()
		app.Draw()
		if got := mt.Backend().GetCursor(); got != want {
			t.Fatalf("cursor on %q = %v, want %v", first, got, want)
		}
		pos := mt.Pos()
		x, y := int(pos.X), int(pos.Y)
		ch, st, _ := scr.Get(x, y)
		_, next, _ := scr.Get(x+1, y)
		if ch != first || (st != next) != (want == vt.SteadyBar) {
			t.Fatalf("expected %q at cursor with expected cursor styling, got %q (%v vs %v)", first, ch, st, next)
		}
		app.sel = textSelection{active: true, clipRect: core.Rect{W: 120, H: 36},
			anchorX: x + 2, anchorY: y, focusX: x, focusY: y}
		app.Draw()
		if mt.Backend().GetCursor().IsVisible() {
			t.Fatal("cursor obscures selected text")
		}
		_, selected, _ := scr.Get(x, y)
		_, adjacent, _ := scr.Get(x+1, y)
		if selected == next || selected != adjacent {
			t.Fatal("selection did not highlight the first two letters uniformly")
		}
		app.clearSelection()
		app.Draw()
		if got := mt.Backend().GetCursor(); got != want {
			t.Fatalf("cursor after selection = %v, want %v", got, want)
		}
	}
	app.SetTheme("terminal-default", false)
	check("A", vt.SteadyBar)
	app.SetTheme("github-light", false)
	tp := app.mgr.FocusKind(core.PaneTerminal)
	app.SyncFocusWithActivePane()
	sess, err := terminal.StartBackendWithOptions(newNopTermBackend(), terminal.StartOptions{Width: 80, Height: 24})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	tp.Terms = []*core.TerminalTab{{Session: sess}}
	tp.ActiveTab = 0
	sess.Feed([]byte("\x1b[2mTry this\x1b[0m\r\x1b[?25h"))
	sess.Feed([]byte("\x1b]0;✳ Claude Code\x07"))
	check("T", vt.SteadyBlock)
	sess.Feed([]byte("\x1b[4 q"))
	check("T", vt.SteadyUnderline)
	sess.Feed([]byte("\x1b[?25l"))
	app.Draw()
	if mt.Backend().GetCursor().IsVisible() {
		t.Fatal("child requested a hidden cursor")
	}
}

func TestCodexPromptCursor(t *testing.T) {
	app, scr, mt, _ := newTestApp(t, 120, 36)
	p := app.mgr.FocusKind(core.PaneTerminal)
	app.SyncFocusWithActivePane()
	sess, err := terminal.StartBackendWithOptions(newNopTermBackend(), terminal.StartOptions{Width: 80, Height: 24})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	p.Terms = []*core.TerminalTab{{Session: sess}}
	p.ActiveTab = 0
	p.SetDetectedAgent(&core.DetectedTerminalAgent{Agent: "codex"})
	app.Draw()
	sess.Feed([]byte("\x1b[?2026h\x1b[?25l\x1b[1m›\x1b[22m \x1b[2mAsk Codex\x1b[0m\x1b[1;3H\x1b[?25h\x1b[?2026l"))
	app.Draw()
	pos := mt.Pos()
	x, y := int(pos.X), int(pos.Y)
	check := func(col int, want string, marked bool) {
		t.Helper()
		ch, st, _ := scr.Get(col, y)
		_, base, _ := scr.Get(x+6, y)
		block := st.HasReverse() != base.HasReverse() || st.GetBackground() != base.GetBackground()
		if ch != want || block != marked {
			t.Fatalf("column %d: got %q block=%v, want %q block=%v", col, ch, block, want, marked)
		}
	}
	check(x, "A", true)
	p.SetDetectedAgent(nil)
	app.Draw()
	check(x, "A", true)
	p.SetDetectedAgent(&core.DetectedTerminalAgent{Agent: "claude"})
	app.Draw()
	check(x, "A", false)
	p.SetDetectedAgent(&core.DetectedTerminalAgent{Agent: "codex"})
	sess.Feed([]byte("abc\x1b[K\x1b[1;6H\x1b[?25h"))
	app.Draw()
	check(x, "a", false)
	check(x+3, " ", true)
	sess.Feed([]byte("\x1b[D"))
	app.Draw()
	check(x+2, "c", true)
	check(x+3, " ", false)
	sess.Feed([]byte("\x1b[2 q"))
	app.Draw()
	check(x+2, "c", false)
	sess.Feed([]byte("\x1b[0 q\x1b[?25l"))
	app.Draw()
	check(x+2, "c", false)
	// Lingering completed/error hooks after Codex exits must not keep the composer cursor on a plain shell prompt.
	p.SetDetectedAgent(nil)
	p.SetExternalAgent(&core.ExternalAgentStatus{Agent: "codex", State: "completed"})
	sess.Feed([]byte("\x1b[1;1H\x1b[K$ ls\x1b[1;5H\x1b[?25h"))
	app.Draw()
	check(x+2, " ", false)
	p.SetExternalAgent(&core.ExternalAgentStatus{Agent: "codex", State: "idle"})
	app.Draw()
	check(x+2, " ", true)
}

func TestAgentCursorAcrossThemes(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	app, scr, mt, _ := newTestApp(t, 120, 36)
	v := app.agentView(app.mgr.ActiveWorkspace().ActivePane().ID)
	for _, theme := range []string{"github-light", "tokyo-night", "github-light"} {
		app.SetTheme(theme, false)
		for _, tc := range []struct {
			input  string
			cursor int
			want   string
		}{{"", 0, "A"}, {"a中", 1, "中"}, {"a中", 2, " "}} {
			v.input, v.cursor = []rune(tc.input), tc.cursor
			app.Draw()
			pos := mt.Pos()
			ch, st, _ := scr.Get(int(pos.X), int(pos.Y))
			bg := app.styles.Raised.GetBackground()
			if ch != tc.want || !bg.IsRGB() || !st.GetBackground().IsRGB() ||
				contrastRatio(st.GetBackground(), bg) < 3 ||
				contrastRatio(st.GetForeground(), st.GetBackground()) < 4.5 {
				t.Fatalf("%s input=%q cursor=%d got %q style=%v on %v", theme, tc.input, tc.cursor, ch, st, bg)
			}
		}
	}
	app.cfg.Theme.Background = "transparent"
	app.SetTheme("tokyo-night", false)
	app.Draw()
	pos := mt.Pos()
	_, st, _ := scr.Get(int(pos.X), int(pos.Y))
	if !app.palette.TransparentBG || !st.GetBackground().IsRGB() || contrastRatio(st.GetBackground(), app.palette.ReferenceBG) < 3 {
		t.Fatalf("transparent cursor style=%v on %v", st, app.palette.ReferenceBG)
	}
}
