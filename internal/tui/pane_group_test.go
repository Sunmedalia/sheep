package tui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/group"
	"github.com/gdamore/tcell/v3"
)

func newTestGroupApp(t *testing.T) (*App, *core.WorkspaceManager) {
	t.Helper()
	dir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(dir, "internal/core"), 0755)
	_ = os.WriteFile(filepath.Join(dir, "internal/core/mux_prompt.go"), []byte("package core\n"), 0644)
	_ = os.WriteFile(filepath.Join(dir, "README.md"), []byte("# test\n"), 0644)
	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        dir,
		Config:      config.Default(),
		InboxPath:   filepath.Join(dir, "inbox.jsonl"),
		SkipTermPTY: true,
	})
	t.Cleanup(mgr.Close)
	app := New(AppOptions{
		Manager: mgr,
		Config:  config.Default(),
	})
	return app, mgr
}

func TestGroupOpenKeybindingAndDraw(t *testing.T) {
	app, mgr := newTestGroupApp(t)
	ws := mgr.ActiveWorkspace()
	agentPane := ws.ActivePane()

	// Alt+G opens and focuses PaneGroup.
	app.handleKey(tcell.NewEventKey(tcell.KeyRune, "g", tcell.ModAlt))
	ap := ws.ActivePane()
	if ap == nil || ap.Kind != core.PaneGroup || app.focus != FocusGroupInput {
		t.Fatalf("expected Alt+G to open PaneGroup with FocusGroupInput, got pane=%+v focus=%v", ap, app.focus)
	}
	gv := app.groupView(ap.ID)
	if gv.groupID == "" {
		t.Fatal("expected default group to be auto-created and bound")
	}

	// Ensure Ctrl+Space g remains workbench.toggle_lock (not hijacked by group).
	if app.keyRouter == nil {
		app.rebuildKeybindings()
	}
	gNode := app.keyRouter.root.children["ctrl+space"]
	if gNode == nil || gNode.children["g"] == nil || gNode.children["g"].entry.action != "workbench.toggle_lock" {
		t.Fatal("expected ctrl+space>g to remain workbench.toggle_lock")
	}
	if gNode.children["shift+g"] == nil || gNode.children["shift+g"].entry.action != "workbench.open_group" {
		t.Fatal("expected ctrl+space>shift+g to bind workbench.open_group")
	}

	// Attach running agent pane as @dodo and test dual @ autocomplete.
	if _, err := mgr.AddGroupMember(context.Background(), group.AddMemberRequest{
		Group:  gv.groupID,
		Pane:   agentPane.UID,
		Alias:  "dodo",
		Source: group.SourceAttached,
	}); err != nil {
		t.Fatalf("AddGroupMember: %v", err)
	}

	_ = ws.Files.RefreshTree(context.Background())

	gv.input = []rune("@")
	gv.cursor = 1
	app.updateGroupAutocomplete(ws, ap, gv)
	if gv.acMode != "@" || len(gv.acItems) < 2 {
		t.Fatalf("expected @ autocomplete items, got mode=%q items=%+v", gv.acMode, gv.acItems)
	}
	if gv.acItems[0].label != "@all" || gv.acItems[1].label != "@dodo" {
		t.Fatalf("expected @all then @dodo first, got %+v", gv.acItems[:2])
	}

	// Query with '/' switches straight to file completion.
	gv.input = []rune("@mux/")
	gv.cursor = len(gv.input)
	app.updateGroupAutocomplete(ws, ap, gv)
	for _, it := range gv.acItems {
		if !it.isFile {
			t.Fatalf("expected file-only items for path query, got %+v", it)
		}
	}

	// Slash command autocomplete.
	gv.input = []rune("/pol")
	gv.cursor = len(gv.input)
	app.updateGroupAutocomplete(ws, ap, gv)
	if gv.acMode != "/" || len(gv.acItems) == 0 || !strings.HasPrefix(gv.acItems[0].insert, "/policy") {
		t.Fatalf("expected /policy autocomplete, got mode=%q items=%+v", gv.acMode, gv.acItems)
	}

	// Test /topic and /continue slash commands.
	app.handleGroupSlashCmd(ap, gv, "/topic", "Architecture review")
	eng, _ := mgr.GroupEngine()
	g, _ := eng.Store().GetGroup(gv.groupID)
	if g.Topic != "Architecture review" {
		t.Fatalf("expected updated topic, got %q", g.Topic)
	}

	// Clicking jump to member focuses the underlying pane.
	if !app.focusPaneByUID(agentPane.UID) {
		t.Fatal("expected focusPaneByUID to return true")
	}
	if ws.ActivePane() == nil || ws.ActivePane().ID != agentPane.ID {
		t.Fatalf("expected focus to move to agentPane %d, got %+v", agentPane.ID, ws.ActivePane())
	}
}

func TestGroupSimulationScreenRender(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 120, 34)
	mgr := app.mgr
	ws := mgr.ActiveWorkspace()
	agentPane := ws.ActivePane()
	app.openGroupPane()
	ap := ws.ActivePane()
	if ap == nil || ap.Kind != core.PaneGroup {
		t.Fatalf("expected PaneGroup active, got %+v", ap)
	}
	gv := app.groupView(ap.ID)
	if _, err := mgr.AddGroupMember(context.Background(), group.AddMemberRequest{
		Group:  gv.groupID,
		Pane:   agentPane.UID,
		Alias:  "dodo",
		Source: group.SourceAttached,
	}); err != nil {
		t.Fatalf("AddGroupMember: %v", err)
	}
	eng, _ := mgr.GroupEngine()
	if _, err := eng.PostMessage(group.PostInput{
		GroupRef:   gv.groupID,
		SenderType: group.SenderHuman,
		Body:       "Hello @dodo **please check** `main.go`",
	}); err != nil {
		t.Fatalf("PostMessage: %v", err)
	}
	// Trigger @ autocomplete popup during render.
	gv.input = []rune("@")
	gv.cursor = 1
	app.updateGroupAutocomplete(ws, ap, gv)

	app.Draw()
	txt := screenText(scr)
	for _, want := range []string{"#general", "@dodo", "+ Add", "Policy", "please check", "Complete (@)", "@all"} {
		if !strings.Contains(txt, want) {
			t.Fatalf("expected %q in rendered PaneGroup screen:\n%s", want, txt)
		}
	}
}
