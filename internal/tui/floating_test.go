package tui

import (
	"errors"
	"strings"
	"testing"

	"dodo/internal/core"
	"dodo/internal/terminal"
	"github.com/gdamore/tcell/v3"
)

func TestFloatingPopupCopyModeSurvivalMouseIsolationAndCloseButton(t *testing.T) {
	app, _, _, _ := newTestApp(t, 110, 32)
	ws := app.mgr.ActiveWorkspace()
	// Underlying BSP active pane is Agent (not terminal).
	origActiveID := ws.ActivePaneID
	if p, err := app.mgr.SplitActive(core.SplitHorizontal, core.PaneTerminal); err != nil || p == nil {
		t.Fatalf("failed to split terminal pane: %v", err)
	}
	app.mgr.FocusPane(origActiveID)
	app.SyncFocusWithActivePane()

	fp, err := app.mgr.OpenOrTogglePopup(core.PopupOptions{Title: "scratch"})
	if err != nil || fp == nil || fp.Pane == nil {
		t.Fatalf("OpenOrTogglePopup failed: %v", err)
	}
	sess, err := terminal.StartBackendWithOptions(&dummyTermBackend{closed: make(chan struct{})}, terminal.StartOptions{
		Dir:    ws.Root,
		Width:  80,
		Height: 20,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	tab := fp.Pane.ActiveTerminal()
	tab.VTMu.Lock()
	tab.Session = sess
	for i := 0; i < 40; i++ {
		sess.Feed([]byte("popup line content\r\n"))
	}
	tab.VTMu.Unlock()

	app.Draw()

	// 1. Copy Mode routes to the visible floating popup even though underlying BSP pane is Agent,
	//    and survives subsequent Draw() calls (not pruned by pruneClosedPaneViews).
	app.enterTerminalCopyMode(false, false, false)
	v := app.termView(fp.Pane.ID)
	if !v.isActive() {
		t.Fatal("expected enterTerminalCopyMode to activate Copy Mode on floating popup")
	}
	app.Draw()
	if !app.termView(fp.Pane.ID).isActive() {
		t.Fatal("floating popup termView was pruned across Draw()")
	}
	// Exit Copy Mode via handleKey('q').
	app.handleKey(tcell.NewEventKey(tcell.KeyRune, "q", tcell.ModNone))
	if app.termView(fp.Pane.ID).isActive() {
		t.Fatal("expected 'q' in popup Copy Mode to return to live mode")
	}
	app.Draw()

	// 2. Mouse wheel over popup scrolls popup terminal, not underlying panes.
	cx := fp.Pane.Rect.X + fp.Pane.Rect.W/2
	cy := fp.Pane.Rect.Y + fp.Pane.Rect.H/2
	app.handleMouse(tcell.NewEventMouse(cx, cy, tcell.WheelUp, tcell.ModNone))
	if tab.Scroll == 0 {
		t.Fatal("expected mouse wheel over floating popup to scroll popup terminal")
	}

	// 3. Clicking outside the popup does NOT change underlying BSP focus or dismiss popup unexpectedly.
	app.handleMouse(tcell.NewEventMouse(1, 2, tcell.Button1, tcell.ModNone))
	app.handleMouse(tcell.NewEventMouse(1, 2, tcell.ButtonNone, tcell.ModNone))
	if ws.ActivePaneID != origActiveID {
		t.Fatalf("click outside popup leaked to underlying BSP focus: got %d want %d", ws.ActivePaneID, origActiveID)
	}
	if app.mgr.ActiveFloatingPane() == nil {
		t.Fatal("expected popup to remain open on non-button click")
	}

	// 4. Clicking the [x] close button on the popup header closes the popup via ClosePopup.
	closeX := fp.Pane.Rect.X + fp.Pane.Rect.W - 2
	closeY := fp.Pane.Rect.Y
	app.handleMouse(tcell.NewEventMouse(closeX, closeY, tcell.Button1, tcell.ModNone))
	app.handleMouse(tcell.NewEventMouse(closeX, closeY, tcell.ButtonNone, tcell.ModNone))
	if ws.Floating != nil {
		t.Fatal("expected clicking popup [x] header button to close floating popup")
	}
}

func TestFloatingPopupConcurrentMutationsAndDrawRaceFree(t *testing.T) {
	app, _, _, _ := newTestApp(t, 100, 30)
	ws := app.mgr.ActiveWorkspace()

	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 40; i++ {
			_, _ = app.mgr.OpenOrTogglePopup(core.PopupOptions{WorkspaceID: ws.ID, Title: "race", Toggle: true})
			app.mgr.HidePopup(ws.ID)
			_, _ = app.mgr.OpenOrTogglePopup(core.PopupOptions{WorkspaceID: ws.ID, Title: "race"})
			app.mgr.ClosePopup(ws.ID)
		}
	}()
	for i := 0; i < 60; i++ {
		app.Draw()
	}
	<-done
}

func TestFloatingPopupSpawnErrorStaysVisibleWithErrorBadge(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 110, 32)
	fp, err := app.mgr.OpenOrTogglePopup(core.PopupOptions{Title: "broken"})
	if err != nil || fp == nil || fp.Pane == nil {
		t.Fatalf("OpenOrTogglePopup failed: %v", err)
	}
	tab := fp.Pane.ActiveTerminal()
	tab.SetExited(0, errors.New("shell not found"))

	app.Draw()
	if app.mgr.ActiveFloatingPane() == nil {
		t.Fatal("expected popup with spawn error (exitCode=0, exitErr!=nil) to stay open instead of silently closing")
	}
	txt := screenText(scr)
	if strings.Contains(txt, "exit(0)") {
		t.Fatalf("expected error badge instead of exit(0) on spawn error:\n%s", txt)
	}
	if !strings.Contains(txt, "Terminal error: shell not found") {
		t.Fatalf("expected spawn error message rendered in popup:\n%s", txt)
	}
}
