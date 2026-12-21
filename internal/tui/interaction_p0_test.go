package tui

import (
	"bytes"
	"encoding/base64"
	"strings"
	"sync"
	"testing"
	"time"

	"dodo/internal/clipboard"
	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/terminal"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/gdamore/tcell/v3"
	"github.com/gdamore/tcell/v3/vt"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (b *syncBuffer) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf.Reset()
}

func waitForBufContains(t *testing.T, b *syncBuffer, want string) string {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		got := b.String()
		if strings.Contains(got, want) {
			return got
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for PTY output containing %q; got %q", want, b.String())
	return ""
}

func attachPipeTerminal(t *testing.T, app *App, onClipboard func(string)) (*core.Pane, *core.TerminalTab, *syncBuffer) {
	t.Helper()
	p := app.mgr.TogglePane(core.PaneTerminal)
	app.SyncFocusWithActivePane()
	tab := p.ActiveTerminal()
	if tab == nil {
		t.Fatal("expected active terminal tab")
	}
	buf := &syncBuffer{}
	sess := terminal.NewPipeSession(buf, 80, 20, onClipboard)
	t.Cleanup(func() { sess.Close() })
	tab.VTMu.Lock()
	tab.Session = sess
	tab.Exited = false
	tab.VTMu.Unlock()
	app.Draw()
	return p, tab, buf
}

func sendPasteSequence(app *App, text string) {
	app.HandleEvent(tcell.NewEventPaste(true))
	for _, r := range text {
		switch r {
		case '\n':
			app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
		case '\t':
			app.HandleEvent(tcell.NewEventKey(tcell.KeyTab, "", tcell.ModNone))
		default:
			app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, string(r), tcell.ModNone))
		}
	}
	app.HandleEvent(tcell.NewEventPaste(false))
}

func TestBracketedPasteAgentComposerAndOverflow(t *testing.T) {
	app, _, _, _ := newTestApp(t, 120, 36)
	ws := app.mgr.ActiveWorkspace()
	p := ws.ActivePane()
	v := app.agentView(p.ID)
	origMode := p.Agent.Snapshot().Mode

	// Paste multiline code containing newlines, Tab, and 'a'/'r' — must NOT submit, switch mode, or trigger approvals.
	pasted := "func demo() {\n\ta := 1\n\tr := 2\n}"
	sendPasteSequence(app, pasted)

	if got := string(v.input); got != pasted {
		t.Fatalf("expected verbatim multiline paste in composer, got %q", got)
	}
	if len(p.Agent.Snapshot().Items) != 0 {
		t.Fatalf("expected multiline paste NOT to submit message, got %d items", len(p.Agent.Snapshot().Items))
	}
	if p.Agent.Snapshot().Mode != origMode {
		t.Fatalf("expected Tab inside paste NOT to change mode: %q -> %q", origMode, p.Agent.Snapshot().Mode)
	}

	// Windows/CRLF terminals emit KeyEnter (\r) + KeyCtrlJ (\n) per pasted newline;
	// normalizePasteNewlines must collapse CRLF into a single '\n' (no double blank lines).
	v.input = nil
	v.cursor = 0
	app.HandleEvent(tcell.NewEventPaste(true))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "line1", tcell.ModNone))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyCtrlJ, "", tcell.ModNone))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "line2", tcell.ModNone))
	app.HandleEvent(tcell.NewEventPaste(false))
	if got := string(v.input); got != "line1\nline2" {
		t.Fatalf("expected CRLF paste collapsed to single newline, got %q", got)
	}

	// Overflow inside paste warns user while delivering buffered text to composer.
	v.input = nil
	v.cursor = 0
	app.HandleEvent(tcell.NewEventPaste(true))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "hello", tcell.ModNone))
	app.HandleEvent(&terminal.EventInputOverflow{})
	app.HandleEvent(tcell.NewEventPaste(false))
	if string(v.input) != "hello" {
		t.Fatalf("expected partial paste text delivered to composer, got %q", string(v.input))
	}
	if !strings.Contains(app.toast, "truncated") {
		t.Fatalf("expected truncation toast on overflow, got %q", app.toast)
	}

	// Key release events (Kitty protocol) must be ignored.
	app.HandleEvent(tcell.NewEventKeyEx(tcell.KeyRune, "z", tcell.ModNone, false, 0, 1))
	if string(v.input) != "hello" {
		t.Fatalf("expected key release event to be ignored, got %q", string(v.input))
	}
}

func TestBracketedPasteTerminalAndOverflowSafety(t *testing.T) {
	app, _, _, _ := newTestApp(t, 120, 36)
	_, tab, buf := attachPipeTerminal(t, app, nil)

	// Enable DEC ?2004 bracketed paste inside child PTY.
	tab.VTMu.Lock()
	tab.Session.Feed([]byte("\x1b[?2004h"))
	tab.VTMu.Unlock()

	sendPasteSequence(app, "echo one\necho two")
	got := waitForBufContains(t, buf, "\x1b[201~")
	want := "\x1b[200~echo one\recho two\x1b[201~"
	if got != want {
		t.Fatalf("expected bracketed paste payload %q, got %q", want, got)
	}

	// Overflow during terminal paste must cancel injection for safety.
	buf.Reset()
	app.HandleEvent(tcell.NewEventPaste(true))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "rm -rf /tmp/x", tcell.ModNone))
	app.HandleEvent(&terminal.EventInputOverflow{})
	app.HandleEvent(tcell.NewEventPaste(false))
	time.Sleep(30 * time.Millisecond)
	if buf.String() != "" {
		t.Fatalf("expected overflowed terminal paste to be cancelled, got %q", buf.String())
	}
	if !strings.Contains(app.toast, "cancelled") {
		t.Fatalf("expected safety cancellation toast, got %q", app.toast)
	}
}

func TestTerminalLockedModeCompleteKeysAndConfigurableKeybindings(t *testing.T) {
	app, _, _, _ := newTestApp(t, 120, 36)
	_, _, buf := attachPipeTerminal(t, app, nil)

	// 1. Even unlocked, F1 passes directly to PTY in FocusTerminal (does NOT steal for Command Palette).
	app.HandleEvent(tcell.NewEventKey(tcell.KeyF1, "", tcell.ModNone))
	waitForBufContains(t, buf, "\x1bOP")
	if app.modal != nil {
		t.Fatal("expected F1 inside FocusTerminal to pass to PTY instead of opening Command Palette")
	}

	// 2. F12 and Ctrl+\ and Ctrl+] reach PTY cleanly.
	buf.Reset()
	app.HandleEvent(tcell.NewEventKey(tcell.KeyF12, "", tcell.ModNone))
	waitForBufContains(t, buf, "\x1b[24~")

	buf.Reset()
	app.HandleEvent(tcell.NewEventKey(tcell.KeyFS, "", tcell.ModCtrl))
	waitForBufContains(t, buf, "\x1c")

	buf.Reset()
	app.HandleEvent(tcell.NewEventKey(tcell.KeyGS, "", tcell.ModCtrl))
	waitForBufContains(t, buf, "\x1d")

	// 3. Ctrl+Space Ctrl+Space forwards literal 0x00 to PTY.
	buf.Reset()
	app.HandleEvent(tcell.NewEventKey(tcell.KeyNUL, "", tcell.ModCtrl))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyNUL, "", tcell.ModCtrl))
	waitForBufContains(t, buf, "\x00")

	// 4. Ctrl+Space g locks terminal -> Ctrl+K, Ctrl+P, Ctrl+B, Alt+A all pass straight to PTY!
	app.HandleEvent(tcell.NewEventKey(tcell.KeyNUL, "", tcell.ModCtrl))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "g", tcell.ModNone))
	if !app.activeTermLocked() {
		t.Fatal("expected Terminal Locked mode after Ctrl+Space g")
	}

	buf.Reset()
	app.HandleEvent(tcell.NewEventKey(tcell.KeyCtrlK, "", tcell.ModCtrl))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyCtrlP, "", tcell.ModCtrl))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyCtrlB, "", tcell.ModCtrl))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "a", tcell.ModAlt))
	got := waitForBufContains(t, buf, "\x1ba")
	if !strings.Contains(got, "\x0b") || !strings.Contains(got, "\x10") || !strings.Contains(got, "\x02") {
		t.Fatalf("expected Ctrl+K/P/B/Alt+A forwarded to PTY while locked, got %q", got)
	}
	if app.modal != nil || app.focus != FocusTerminal {
		t.Fatalf("expected no modal and focus retained in Terminal while locked, modal=%v focus=%v", app.modal, app.focus)
	}

	// Unlock via Ctrl+Space g.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyNUL, "", tcell.ModCtrl))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "g", tcell.ModNone))
	if app.activeTermLocked() {
		t.Fatal("expected Terminal unlocked after second Ctrl+Space g")
	}

	// 5. Configurable Ghostty-style chords & unbind via Config.Keybindings.
	app.cfg.Keybindings = map[string]string{
		"ctrl+k":         "unbind",
		"ctrl+space>w>v": "pane.split_right",
		"f8":             "language.format", // unknown legacy action ignored safely
	}
	app.keyRouter = newKeyRouter(app.cfg.Keybindings)

	// Ctrl+K is unbound -> passes to PTY instead of opening Command Palette!
	buf.Reset()
	app.HandleEvent(tcell.NewEventKey(tcell.KeyCtrlK, "", tcell.ModCtrl))
	waitForBufContains(t, buf, "\x0b")
	if app.modal != nil {
		t.Fatal("expected unbound ctrl+k not to open Command Palette")
	}

	// Multi-step Ghostty chord ctrl+space>w>v opens split picker!
	app.HandleEvent(tcell.NewEventKey(tcell.KeyNUL, "", tcell.ModCtrl))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "w", tcell.ModNone))
	if app.prefix != "ctrl+space>w" {
		t.Fatalf("expected multi-step prefix ctrl+space>w, got %q", app.prefix)
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "v", tcell.ModNone))
	if app.modal == nil || !strings.Contains(app.modal.Title, "Split Right") {
		t.Fatalf("expected Split Right modal from custom chord ctrl+space>w>v, got %+v", app.modal)
	}
}

func TestTcellEventToUVKeyFunctionAndControlKeys(t *testing.T) {
	cases := []struct {
		ev   *tcell.EventKey
		want uv.Key
	}{
		{tcell.NewEventKey(tcell.KeyF1, "", tcell.ModNone), uv.Key{Code: uv.KeyF1}},
		{tcell.NewEventKey(tcell.KeyF5, "", tcell.ModShift), uv.Key{Code: uv.KeyF5, Mod: uv.ModShift}},
		{tcell.NewEventKey(tcell.KeyF12, "", tcell.ModCtrl), uv.Key{Code: uv.KeyF12, Mod: uv.ModCtrl}},
		{tcell.NewEventKey(tcell.KeyFS, "", tcell.ModCtrl), uv.Key{Code: '\\', Mod: uv.ModCtrl}},
		{tcell.NewEventKey(tcell.KeyGS, "", tcell.ModCtrl), uv.Key{Code: ']', Mod: uv.ModCtrl}},
		{tcell.NewEventKey(tcell.KeyRS, "", tcell.ModCtrl), uv.Key{Code: '^', Mod: uv.ModCtrl}},
		{tcell.NewEventKey(tcell.KeyUS, "", tcell.ModCtrl), uv.Key{Code: '_', Mod: uv.ModCtrl}},
		{tcell.NewEventKey(tcell.KeyNUL, "", tcell.ModCtrl), uv.Key{Code: ' ', Mod: uv.ModCtrl}},
	}
	for _, tc := range cases {
		got, ok := tcellEventToUVKey(tc.ev)
		if !ok || got.Code != tc.want.Code || got.Mod != tc.want.Mod {
			t.Fatalf("tcellEventToUVKey(%v) = (%+v, %v), want (%+v, true)", tc.ev.Key(), got, ok, tc.want)
		}
	}
}

func TestPTYMouseForwardingAltScrollAndUniversalDragSelection(t *testing.T) {
	app, _, _, _ := newTestApp(t, 120, 36)
	p, tab, buf := attachPipeTerminal(t, app, nil)
	r := app.paneContentRect(p)

	// 1. Enable SGR mouse (?1000 + ?1002 + ?1006) in child PTY.
	tab.VTMu.Lock()
	tab.Session.Feed([]byte("hello world from terminal\r\nsecond line"))
	tab.Session.Feed([]byte("\x1b[?1000h\x1b[?1002h\x1b[?1006h"))
	tab.VTMu.Unlock()
	app.Draw()

	// Left click + release inside terminal forwards SGR mouse sequences (1-based coords).
	app.HandleEvent(tcell.NewEventMouse(r.X+2, r.Y+1, tcell.ButtonPrimary, tcell.ModNone))
	app.HandleEvent(tcell.NewEventMouse(r.X+2, r.Y+1, tcell.ButtonNone, tcell.ModNone))
	got := waitForBufContains(t, buf, "\x1b[<0;3;2m")
	if !strings.Contains(got, "\x1b[<0;3;2M") {
		t.Fatalf("expected SGR left press+release, got %q", got)
	}

	// Wheel forwards to PTY when MouseReporting is on.
	buf.Reset()
	app.HandleEvent(tcell.NewEventMouse(r.X+2, r.Y+1, tcell.WheelUp, tcell.ModNone))
	waitForBufContains(t, buf, "\x1b[<64;3;2M")

	// Shift+Drag bypasses PTY mouse reporting and performs local text drag-selection + copy!
	buf.Reset()
	app.HandleEvent(tcell.NewEventMouse(r.X, r.Y, tcell.ButtonPrimary, tcell.ModShift))
	app.HandleEvent(tcell.NewEventMouse(r.X+10, r.Y, tcell.ButtonPrimary, tcell.ModShift))
	app.HandleEvent(tcell.NewEventMouse(r.X+10, r.Y, tcell.ButtonNone, tcell.ModShift))
	if got := app.clip.Internal(); got != "hello world" {
		t.Fatalf("expected Shift+Drag to select and copy %q, got %q", "hello world", got)
	}
	if buf.String() != "" {
		t.Fatalf("expected Shift+Drag NOT to forward mouse to PTY, got %q", buf.String())
	}

	// 2. AltScreen + AltScroll (?1007) translates wheel into Up/Down arrow keys and keeps tab.Scroll == 0.
	tab.VTMu.Lock()
	tab.Session.Feed([]byte("\x1b[?1000l\x1b[?1002l\x1b[?1049h"))
	tab.VTMu.Unlock()
	buf.Reset()
	app.HandleEvent(tcell.NewEventMouse(r.X+2, r.Y+1, tcell.WheelDown, tcell.ModNone))
	waitForBufContains(t, buf, "\x1b[B")
	if tab.Scroll != 0 {
		t.Fatalf("expected tab.Scroll to stay 0 in AltScreen, got %d", tab.Scroll)
	}

	// 3. Universal drag-selection in Agent pane extracts rendered text cleanly.
	app.mgr.FocusKind(core.PaneAgent)
	app.SyncFocusWithActivePane()
	ws := app.mgr.ActiveWorkspace()
	ap := ws.ActivePane()
	ap.Agent.AppendSystem("Draggable agent output line")
	app.Draw()
	ar := app.paneContentRect(ap)
	// Find the row containing "Draggable"
	w, h := app.screen.Size()
	dragY, dragX := -1, -1
	for y := ar.Y; y < min(h, ar.Y+ar.H); y++ {
		var row strings.Builder
		for x := ar.X; x < min(w, ar.X+ar.W); x++ {
			s, _, _ := app.screen.Get(x, y)
			row.WriteString(s)
		}
		if idx := strings.Index(row.String(), "Draggable"); idx >= 0 {
			dragY = y
			dragX = ar.X + displayWidth(row.String()[:idx])
			break
		}
	}
	if dragY < 0 {
		t.Fatal("could not locate rendered agent system line")
	}
	app.HandleEvent(tcell.NewEventMouse(dragX, dragY, tcell.ButtonPrimary, tcell.ModNone))
	app.HandleEvent(tcell.NewEventMouse(dragX+8, dragY, tcell.ButtonPrimary, tcell.ModNone))
	app.HandleEvent(tcell.NewEventMouse(dragX+8, dragY, tcell.ButtonNone, tcell.ModNone))
	if got := app.clip.Internal(); got != "Draggable" {
		t.Fatalf("expected agent pane drag-selection to copy %q, got %q", "Draggable", got)
	}
}

func TestOSC52DirectTmuxPassthroughAndOnClipboardWiring(t *testing.T) {
	// 1. Direct OSC 52 via tcell.Screen.SetClipboard (MockTerm backend records it).
	t.Setenv("TMUX", "")
	t.Setenv("STY", "")
	app, _, mt, _ := newTestApp(t, 120, 36)
	app.localMux = clipboard.MultiplexerNone
	app.localTerm = "xterm-256color"

	if !app.writeOSC52("hello-osc52", false) {
		t.Fatal("expected writeOSC52 to succeed for xterm-256color")
	}
	if got := string(mt.Backend().GetClipboard()); got != "hello-osc52" {
		t.Fatalf("expected MockTerm clipboard %q, got %q", "hello-osc52", got)
	}

	// 2. tmux DCS passthrough writes wrapped sequence to ColorTty in daemon mirror mode.
	var muxOut syncBuffer
	mt2 := vt.NewMockTerm(vt.MockOptSize{X: 80, Y: 24})
	scr2, err := tcell.NewTerminfoScreenFromTty(mt2)
	if err != nil {
		t.Fatal(err)
	}
	if err := scr2.Init(); err != nil {
		t.Fatal(err)
	}
	defer scr2.Fini()

	app.mirror = newMirrorScreen()
	app.mirror.add(&attachedClient{
		id:          1,
		screen:      scr2,
		colorTTY:    terminal.NewColorTty(&writerMockTty{Tty: mt2, w: &muxOut}),
		multiplexer: clipboard.MultiplexerTmux,
		term:        "tmux-256color",
		focused:     true,
	})
	app.activeClientID = 1

	// Child PTY emits OSC 52 -> OnClipboard callback -> HandleTerminalClipboard -> tmux dual-emit!
	_, tab, _ := attachPipeTerminal(t, app, func(text string) {
		app.HandleTerminalClipboard(text)
	})
	encoded := base64.StdEncoding.EncodeToString([]byte("from-child-pty"))
	tab.VTMu.Lock()
	tab.Session.Feed([]byte("\x1b]52;c;" + encoded + "\x07"))
	tab.VTMu.Unlock()

	wantDCS := clipboard.EncodeOSC52Passthrough("from-child-pty", clipboard.MultiplexerTmux)
	if got := string(mt2.Backend().GetClipboard()); got != "from-child-pty" {
		t.Fatalf("expected confirmed tmux SetClipboard %q, got %q", "from-child-pty", got)
	}
	if !strings.Contains(muxOut.String(), wantDCS) {
		t.Fatalf("expected tmux DCS passthrough %q, got %q", wantDCS, muxOut.String())
	}
	if got := app.clip.Internal(); got != "from-child-pty" {
		t.Fatalf("expected internal clipboard updated by OnClipboard, got %q", got)
	}

	// 2b. Non-multiplexer terminal that did NOT advertise DA1 feature 52 (!HasClipboard())
	// must fall back to writing raw OSC 52 directly to the TTY when TERM supports OSC 52.
	var fallbackOut syncBuffer
	app.mirror = newMirrorScreen()
	app.mirror.add(&attachedClient{
		id:          2,
		screen:      &noClipboardScreen{Screen: scr2},
		colorTTY:    terminal.NewColorTty(&writerMockTty{Tty: mt2, w: &fallbackOut}),
		multiplexer: clipboard.MultiplexerNone,
		term:        "xterm-256color",
		isSSH:       true,
		focused:     true,
	})
	app.activeClientID = 2
	if !app.activeClientIsSSH() {
		t.Fatal("expected activeClientIsSSH() to honor attachedClient.isSSH")
	}
	if !app.writeOSC52("fallback-direct", false) {
		t.Fatal("expected writeOSC52 direct TTY fallback to succeed when !HasClipboard()")
	}
	wantFallback := clipboard.EncodeOSC52("fallback-direct")
	if !strings.Contains(fallbackOut.String(), wantFallback) {
		t.Fatalf("expected direct OSC 52 sequence %q on TTY, got %q", wantFallback, fallbackOut.String())
	}

	// 2c. Non-broadcast writeOSC52 for a detached client ID must NOT leak/broadcast to other clients.
	fallbackOut.Reset()
	app.activeClientID = 999
	if app.writeOSC52("should-not-broadcast", false) {
		t.Fatal("expected writeOSC52 for detached activeClientID to return false")
	}
	if fallbackOut.String() != "" {
		t.Fatalf("expected no OSC 52 broadcast to unrelated client, got %q", fallbackOut.String())
	}
	app.activeClientID = 0

	// 3. Honest failure feedback when neither OS clipboard nor OSC 52 is available.
	t.Setenv("SSH_CONNECTION", "1.2.3.4 1234 5.6.7.8 22")
	app.mirror = nil
	app.localMux = clipboard.MultiplexerNone
	app.localTerm = "dumb" // OSC 52 unsupported
	app.copyToClipboard("secret", "snippet")
	if !strings.Contains(strings.ToLower(app.toast), "failed") {
		t.Fatalf("expected honest failure toast when both OS clipboard and OSC 52 fail, got %q", app.toast)
	}
}

type writerMockTty struct {
	tcell.Tty
	w *syncBuffer
}

func (m *writerMockTty) Write(p []byte) (int, error) {
	return m.w.Write(p)
}

type noClipboardScreen struct {
	tcell.Screen
}

func (s *noClipboardScreen) HasClipboard() bool { return false }

func TestKeybindingShortKeyOverrideUnbindAndMultiClientLockPill(t *testing.T) {
	app, _, _, _ := newTestApp(t, 120, 36)
	_, _, buf := attachPipeTerminal(t, app, nil)

	// 1. Short-key override replacing default chord prefix ("ctrl+space": "workbench.toggle_lock")
	// must lock AND unlock immediately without deadlocking on leftover child chords.
	app.keyRouter = newKeyRouter(map[string]string{
		"ctrl+space": "workbench.toggle_lock",
	})
	app.HandleEvent(tcell.NewEventKey(tcell.KeyNUL, "", tcell.ModCtrl))
	if !app.activeTermLocked() {
		t.Fatal("expected single ctrl+space override to enter Locked mode immediately")
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyNUL, "", tcell.ModCtrl))
	if app.activeTermLocked() {
		t.Fatal("expected second ctrl+space override to exit Locked mode cleanly")
	}

	// 2. Unbinding a prefix root ("ctrl+space": "unbind") removes the entire prefix subtree.
	app.keyRouter = newKeyRouter(map[string]string{
		"ctrl+space": "unbind",
	})
	buf.Reset()
	app.HandleEvent(tcell.NewEventKey(tcell.KeyNUL, "", tcell.ModCtrl))
	if app.activePrefix() != "" {
		t.Fatalf("expected unbound ctrl+space NOT to arm prefix, got %q", app.activePrefix())
	}
	waitForBufContains(t, buf, "\x00")

	// 3. Multi-client LOCKED pill click: Client 1 is locked, Client 2 clicks LOCKED pill
	// -> Client 1 unlocks AND Client 2 does NOT get locked!
	app.keyRouter = newKeyRouter(nil)
	app.mirror = newMirrorScreen()
	c1 := &attachedClient{id: 1, screen: app.rawScreen, focused: true, termLocked: true}
	c2 := &attachedClient{id: 2, screen: app.rawScreen, focused: true, termLocked: false}
	app.mirror.add(c1)
	app.mirror.add(c2)
	app.activeClientID = 2
	app.unlockAllTerminalLocks()
	if c1.termLocked || c2.termLocked {
		t.Fatalf("expected unlockAllTerminalLocks to clear all client locks, got c1=%v c2=%v", c1.termLocked, c2.termLocked)
	}
}

func TestDaemonLastClientDetachBlursTerminal(t *testing.T) {
	app, _, _, _ := newTestApp(t, 120, 36)
	_, tab, buf := attachPipeTerminal(t, app, nil)
	tab.VTMu.Lock()
	tab.Session.Feed([]byte("\x1b[?1004h"))
	tab.VTMu.Unlock()

	app.mirror = newMirrorScreen()
	app.mirror.add(&attachedClient{id: 1, screen: app.rawScreen, focused: true})
	app.mirror.add(&attachedClient{id: 2, screen: app.rawScreen, focused: true})
	app.syncTerminalFocus()
	buf.Reset()

	// Detaching first client while second remains focused must keep terminal focused.
	app.mirror.remove(1)
	app.syncTerminalFocus()
	time.Sleep(20 * time.Millisecond)
	if strings.Contains(buf.String(), "\x1b[O") {
		t.Fatalf("expected terminal to stay focused while client 2 remains attached, got %q", buf.String())
	}

	// Detaching last client must blur the terminal (\x1b[O).
	app.mirror.remove(2)
	app.syncTerminalFocus()
	waitForBufContains(t, buf, "\x1b[O")
}

func TestFocusReportingWindowAndPaneTransitions(t *testing.T) {
	app, _, _, _ := newTestApp(t, 120, 36)
	_, tab, buf := attachPipeTerminal(t, app, nil)

	// Enable DEC ?1004 Focus Reporting in child PTY.
	tab.VTMu.Lock()
	tab.Session.Feed([]byte("\x1b[?1004h"))
	tab.VTMu.Unlock()
	buf.Reset()

	// Window loses focus -> Blur (\x1b[O); regains focus -> Focus (\x1b[I).
	app.HandleEvent(tcell.NewEventFocus(false))
	waitForBufContains(t, buf, "\x1b[O")

	buf.Reset()
	app.HandleEvent(tcell.NewEventFocus(true))
	waitForBufContains(t, buf, "\x1b[I")

	// Opening Command Palette blurs focused terminal; closing restores focus.
	buf.Reset()
	app.HandleEvent(tcell.NewEventKey(tcell.KeyCtrlK, "", tcell.ModCtrl))
	app.Draw()
	waitForBufContains(t, buf, "\x1b[O")

	buf.Reset()
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone))
	app.Draw()
	waitForBufContains(t, buf, "\x1b[I")
}

func TestConfigSaveKeybindingsRoundTrip(t *testing.T) {
	dir := t.TempDir()
	cfgPath := dir + "/config.json"
	want := map[string]string{
		"ctrl+space>v": "pane.split_right",
		"ctrl+k":       "unbind",
	}
	if err := config.SaveKeybindings(cfgPath, want); err != nil {
		t.Fatalf("SaveKeybindings failed: %v", err)
	}
	loaded, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	for k, v := range want {
		if loaded.Keybindings[k] != v {
			t.Fatalf("keybindings[%q] = %q, want %q", k, loaded.Keybindings[k], v)
		}
	}
}
