package tui

import (
	"strings"
	"sync"
	"testing"

	"dodo/internal/core"
	"dodo/internal/terminal"
	"github.com/gdamore/tcell/v3"
	"github.com/gdamore/tcell/v3/vt"
)

type recordWriteBackend struct {
	closed chan struct{}
	once   sync.Once
	mu     sync.Mutex
	writes []byte
}

func (b *recordWriteBackend) Read(_ []byte) (int, error) { <-b.closed; return 0, nil }
func (b *recordWriteBackend) Write(p []byte) (int, error) {
	b.mu.Lock()
	b.writes = append(b.writes, p...)
	b.mu.Unlock()
	return len(p), nil
}
func (b *recordWriteBackend) Close() error {
	b.once.Do(func() { close(b.closed) })
	return nil
}
func (b *recordWriteBackend) Resize(_, _ int) error { return nil }
func (b *recordWriteBackend) Wait() error           { <-b.closed; return nil }
func (b *recordWriteBackend) Inspect(_, _ string) (terminal.Inspection, bool) {
	return terminal.Inspection{}, false
}
func (b *recordWriteBackend) Written() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.writes)
}

func TestWindowSizePolicySmallestAndLatest(t *testing.T) {
	newMock := func(w, h int) tcell.Screen {
		mt := vt.NewMockTerm(vt.MockOptSize{X: vt.Col(w), Y: vt.Row(h)})
		scr, err := tcell.NewTerminfoScreenFromTty(mt)
		if err != nil {
			t.Fatal(err)
		}
		if err := scr.Init(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { scr.Fini() })
		return scr
	}

	scrLarge := newMock(140, 40)
	scrSmall := newMock(90, 26)

	m := newMirrorScreen()
	m.add(&attachedClient{id: 1, screen: scrLarge})
	m.add(&attachedClient{id: 2, screen: scrSmall})

	// Default smallest -> 90x26
	if w, h := m.Size(); w != 90 || h != 26 {
		t.Fatalf("smallest policy expected 90x26, got %dx%d", w, h)
	}

	// Switch to latest -> last active is client 2 (90x26)
	m.setPolicy("latest")
	if w, h := m.Size(); w != 90 || h != 26 {
		t.Fatalf("latest policy (client 2 active) expected 90x26, got %dx%d", w, h)
	}

	// Client 1 sends input -> viewport expands to 140x40
	m.setLastActive(1)
	if w, h := m.Size(); w != 140 || h != 40 {
		t.Fatalf("latest policy (client 1 active) expected 140x40, got %dx%d", w, h)
	}
}

func TestSyncPanesBroadcastAndFloatingPopupOverlay(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 120, 34)
	ws := app.mgr.ActiveWorkspace()

	p1 := app.mgr.FocusKind(core.PaneTerminal)
	p2, err := app.mgr.SplitActive(core.SplitHorizontal, core.PaneTerminal)
	if err != nil {
		t.Fatal(err)
	}

	b1 := &recordWriteBackend{closed: make(chan struct{})}
	b2 := &recordWriteBackend{closed: make(chan struct{})}
	s1, err := terminal.StartBackendWithOptions(b1, terminal.StartOptions{Width: 50, Height: 20})
	if err != nil {
		t.Fatal(err)
	}
	s2, err := terminal.StartBackendWithOptions(b2, terminal.StartOptions{Width: 50, Height: 20})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		s1.Close()
		s2.Close()
	})
	p1.ActiveTerminal().Session = s1
	p2.ActiveTerminal().Session = s2
	app.SyncFocusWithActivePane()

	// Enable synchronize-panes via Ctrl+Space S
	app.HandleEvent(tcell.NewEventKey(tcell.KeyNUL, "", tcell.ModCtrl))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "S", tcell.ModNone))
	if !ws.WorkspaceTab.SyncInput {
		t.Fatal("expected Ctrl+Space S to enable SyncInput")
	}
	app.Draw()
	if !strings.Contains(screenText(scr), "SYNC") {
		t.Fatal("expected SYNC warning pill on bottom bar when SyncInput is active")
	}

	// Typing 'x' must broadcast to both terminal sessions.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "x", tcell.ModNone))
	waitUntil(t, 2e9, "both synced terminals receive 'x'", func() bool {
		return strings.Contains(b1.Written(), "x") && strings.Contains(b2.Written(), "x")
	})

	// Alt+Space opens floating popup without changing underlying BSP leaves.
	leavesBefore := len(ws.Layout.LeafIDs())
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, " ", tcell.ModAlt))
	if ws.Floating == nil || !ws.Floating.Visible {
		t.Fatal("expected Alt+Space to open floating popup")
	}
	if len(ws.Layout.LeafIDs()) != leavesBefore {
		t.Fatalf("floating popup altered BSP leaves: before=%d after=%d", leavesBefore, len(ws.Layout.LeafIDs()))
	}
	app.Draw()
	if !strings.Contains(screenText(scr), "popup") {
		t.Fatal("expected floating popup overlay rendered on screen")
	}
	// Alt+Space again hides popup.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, " ", tcell.ModAlt))
	if ws.Floating.Visible {
		t.Fatal("expected second Alt+Space to hide floating popup")
	}
}
