package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dodo/internal/core"
	"dodo/internal/terminal"
	"github.com/gdamore/tcell/v3"
)

func TestTerminalCopyModeSearchQuickHintAndOSC8Link(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 110, 32)
	ws := app.mgr.ActiveWorkspace()
	// Create a real file in workspace root so Quick-Hint validates and jumps to it.
	srcPath := filepath.Join(ws.Root, "pkg", "worker.go")
	if err := os.MkdirAll(filepath.Dir(srcPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(srcPath, []byte("package pkg\n\nfunc run() {\n\t// line 4 target\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	p := app.mgr.FocusKind(core.PaneTerminal)
	if p == nil {
		t.Fatal("expected terminal pane")
	}
	tab := p.ActiveTerminal()
	sess, err := terminal.StartBackendWithOptions(&dummyTermBackend{closed: make(chan struct{})}, terminal.StartOptions{
		Dir:    ws.Root,
		Width:  80,
		Height: 20,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	tab.VTMu.Lock()
	tab.Session = sess
	sess.Feed([]byte(
		"alpha beta gamma\r\n" +
			"error at pkg/worker.go:4:2 failed\r\n" +
			"see \x1b]8;id=hl1;https://dodo.dev/docs\x1b\\DodoDocs\x1b]8;;\x1b\\ now\r\n",
	))
	tab.VTMu.Unlock()

	app.SyncFocusWithActivePane()
	app.Draw()

	// 1. Verify OSC 8 hyperlink style forwarded to rendered tcell screen cells.
	foundOSC8 := false
	w, h := scr.Size()
	for y := 0; y < h && !foundOSC8; y++ {
		for x := 0; x < w; x++ {
			_, st, _ := scr.Get(x, y)
			if id, u := st.GetUrl(); u == "https://dodo.dev/docs" && id == "hl1" {
				foundOSC8 = true
				break
			}
		}
	}
	if !foundOSC8 {
		t.Fatal("expected OSC 8 hyperlink URL and UrlId forwarded to tcell screen cell")
	}

	// 2. Enter Copy Mode, move to row 0, select line with 'V', copy with 'y'.
	app.enterTerminalCopyMode(false, false, false)
	v := app.termView(p.ID)
	if v.mode != termModeCopy {
		t.Fatalf("expected termModeCopy, got %v", v.mode)
	}
	// gg -> top row
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "g", tcell.ModNone))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "g", tcell.ModNone))
	if v.cursorAbsRow != 0 {
		t.Fatalf("expected gg to jump to row 0, got %d", v.cursorAbsRow)
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "V", tcell.ModNone))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "y", tcell.ModNone))
	if v.mode != termModeLive {
		t.Fatalf("expected y to copy and exit Copy Mode back to live")
	}
	if got, _ := app.clip.Read(); got != "alpha beta gamma" {
		t.Fatalf("expected copied line 'alpha beta gamma', got %q", got)
	}

	// 3. Regex search scrollback with / -> matches "worker\\.go" on row 1.
	app.enterTerminalCopyMode(true, false, false)
	for _, r := range "worker\\.go" {
		app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, string(r), tcell.ModNone))
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if v.mode != termModeCopy || len(v.matches) != 1 || v.cursorAbsRow != 1 {
		t.Fatalf("expected 1 regex match on row 1, got mode=%v matches=%+v row=%d", v.mode, v.matches, v.cursorAbsRow)
	}
	v.exitToLive(tab)

	// 4. Quick-Hint extracts BOTH the OSC 8 URL and verified pkg/worker.go:4, and jumps to line 4 in Files pane!
	app.enterTerminalCopyMode(false, false, true)
	if v.mode != termModeHint || len(v.hints) < 2 {
		t.Fatalf("expected >=2 Quick-Hints (URL + file:line), got mode=%v hints=%+v", v.mode, v.hints)
	}
	var fileLabel string
	for _, h := range v.hints {
		if h.kind == termHintFile && strings.HasSuffix(h.target, filepath.Join("pkg", "worker.go")) && h.line == 4 {
			fileLabel = h.label
			break
		}
	}
	if fileLabel == "" {
		t.Fatalf("expected file hint for pkg/worker.go:4, got %+v", v.hints)
	}
	for _, r := range fileLabel {
		app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, string(r), tcell.ModNone))
	}
	if app.focus != FocusFiles {
		t.Fatalf("expected Quick-Hint file jump to focus Files pane, got %v", app.focus)
	}
	fp := ws.ActivePane()
	fv := app.filesView(fp.ID)
	if fv.codeLine != 3 { // 0-based line 3 == line 4
		t.Fatalf("expected Files pane jumped to 0-based line 3 (line 4), got %d", fv.codeLine)
	}
}

func TestQuickHintRootFileWindowsBackslashWideCursorAndZoomedSyncInput(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 110, 32)
	ws := app.mgr.ActiveWorkspace()
	// Create root-level file AND nested file.
	rootFile := filepath.Join(ws.Root, "main.go")
	if err := os.WriteFile(rootFile, []byte("package main\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	nestedFile := filepath.Join(ws.Root, "pkg", "worker.go")
	if err := os.MkdirAll(filepath.Dir(nestedFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(nestedFile, []byte("package pkg\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	p1 := app.mgr.FocusKind(core.PaneTerminal)
	tab1 := p1.ActiveTerminal()
	sess1, err := terminal.StartBackendWithOptions(&dummyTermBackend{closed: make(chan struct{})}, terminal.StartOptions{
		Dir:    ws.Root,
		Width:  80,
		Height: 20,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess1.Close() })
	tab1.VTMu.Lock()
	tab1.Session = sess1
	sess1.Feed([]byte("中error main.go:2 and pkg\\worker.go:1\r\n"))
	tab1.VTMu.Unlock()

	app.SyncFocusWithActivePane()
	app.Draw()

	// 1. Quick-Hint matches both root-level main.go:2 and Windows backslash pkg\worker.go:1.
	app.enterTerminalCopyMode(false, false, true)
	v := app.termView(p1.ID)
	sawRoot, sawWinSep := false, false
	for _, h := range v.hints {
		if h.kind == termHintFile && filepath.Base(h.target) == "main.go" && h.line == 2 {
			sawRoot = true
		}
		if h.kind == termHintFile && strings.HasSuffix(h.target, filepath.Join("pkg", "worker.go")) && h.line == 1 {
			sawWinSep = true
		}
	}
	if !sawRoot || !sawWinSep {
		t.Fatalf("expected both root main.go:2 and pkg\\worker.go:1 hints, got %+v", v.hints)
	}
	v.exitToLive(tab1)

	// 2. Copy Mode cursor on column 1 (second cell of wide CJK '中' at col 0) still highlights col 0.
	app.enterTerminalCopyMode(false, false, false)
	v.cursorAbsRow = 0
	v.cursorCol = 1
	app.Draw()
	_, st, _ := scr.Get(v.lastInnerRect.X, v.lastInnerRect.Y)
	if st != app.styles.AccentPill {
		t.Fatalf("expected wide-char cell at col 0 highlighted with AccentPill when cursorCol=1, got %+v", st)
	}
	v.exitToLive(tab1)

	// 3. Zoomed SyncInput must NOT broadcast to occluded sibling terminal pane.
	p2, err := app.mgr.SplitActive(core.SplitHorizontal, core.PaneTerminal)
	if err != nil || p2 == nil {
		t.Fatalf("SplitActive failed: %v", err)
	}
	wroteP2 := make(chan string, 1)
	p2Backend := &syncRecordingTermBackend{closed: make(chan struct{}), onWrite: func(b []byte) {
		select {
		case wroteP2 <- string(b):
		default:
		}
	}}
	sess2, err := terminal.StartBackendWithOptions(p2Backend, terminal.StartOptions{Dir: ws.Root, Width: 40, Height: 20})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess2.Close() })
	p2.ActiveTerminal().VTMu.Lock()
	p2.ActiveTerminal().Session = sess2
	p2.ActiveTerminal().VTMu.Unlock()

	app.mgr.FocusPane(p1.ID)
	app.mgr.ToggleSyncInput()
	app.mgr.ToggleZoom()
	app.SyncFocusWithActivePane()
	_, target := app.mgr.CreateSharedWorkspaceIn("other", core.PaneTerminal, false)
	target.SetExternalAgent(&core.ExternalAgentStatus{Agent: "claude", State: "permission"})
	app.jumpToPermission()
	app.Draw()
	clickText(t, app, scr, app.bottomBarRect.Y, "Back")
	if vs := app.currentView(); vs.ActivePaneID != p1.ID || vs.ZoomedPaneID != p1.ID || !vs.SyncInput {
		t.Fatalf("Back lost zoom or sync state: active=%d zoom=%d sync=%v", vs.ActivePaneID, vs.ZoomedPaneID, vs.SyncInput)
	}

	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "x", tcell.ModNone))
	select {
	case <-time.After(100 * time.Millisecond):
	case wroteP2 := <-wroteP2:
		t.Fatalf("zoomed SyncInput leaked keystrokes to occluded pane p2: %q", string(wroteP2))
	}
}

type syncRecordingTermBackend struct {
	closed  chan struct{}
	onWrite func([]byte)
}

func (r *syncRecordingTermBackend) Read([]byte) (int, error) { <-r.closed; return 0, os.ErrClosed }
func (r *syncRecordingTermBackend) Write(p []byte) (int, error) {
	if r.onWrite != nil {
		r.onWrite(p)
	}
	return len(p), nil
}
func (r *syncRecordingTermBackend) Resize(int, int) error { return nil }
func (r *syncRecordingTermBackend) Wait() error           { <-r.closed; return nil }
func (r *syncRecordingTermBackend) Close() error {
	select {
	case <-r.closed:
	default:
		close(r.closed)
	}
	return nil
}
func (r *syncRecordingTermBackend) Inspect(string, string) (terminal.Inspection, bool) {
	return terminal.Inspection{}, false
}
