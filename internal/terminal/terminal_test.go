package terminal

import (
	"image/color"
	"io"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/vt"
)

func TestPTYInteractiveResizeAndInterrupt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX /bin/sh PTY test")
	}
	output := make(chan []byte, 256)
	exited := make(chan error, 1)
	s, e := Start("/bin/sh", t.TempDir(), 80, 12, func(p []byte) { output <- p }, func(e error) { exited <- e })
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	wait := func(needle string) {
		t.Helper()
		deadline := time.NewTimer(5 * time.Second)
		defer deadline.Stop()
		var raw strings.Builder
		for {
			select {
			case p := <-output:
				s.Feed(p)
				raw.Write(p)
				if strings.Contains(strings.Join(strings.Fields(raw.String()), " "), needle) {
					return
				}
			case e := <-exited:
				t.Fatal("early exit", e)
			case <-deadline.C:
				t.Fatalf("no %q in %q", needle, raw.String())
			}
		}
	}
	s.Paste("printf '\\033[31mHELLO_%s\\033[0m\\n' ANSI\n")
	wait("HELLO_ANSI")
	if !strings.Contains(s.VT.String(), "HELLO_ANSI") {
		t.Fatal("VT did not render output")
	}
	if e = s.Resize(91, 17); e != nil {
		t.Fatal(e)
	}
	s.Paste("stty size\n")
	wait("17 91")
	s.Paste("sleep 20\n")
	time.Sleep(100 * time.Millisecond)
	s.Key(uv.Key{Code: 'c', Mod: uv.ModCtrl})
	s.Paste("printf 'INTERRUPTED_%s\\n' OK\n")
	wait("INTERRUPTED_OK")
	s.Paste("exit\n")
	select {
	case <-exited:
	case <-time.After(3 * time.Second):
		t.Fatal("shell did not exit")
	}
}

func TestPTYMouseReportingFlag(t *testing.T) {
	s := NewPipeSession(io.Discard, 80, 12, nil)
	defer s.Close()
	s.Feed([]byte("\x1b[?1000h\x1b[?1006h"))
	if !s.MouseReporting {
		t.Fatal("mouse reporting not enabled")
	}
	s.Feed([]byte("\x1b[?1000l"))
	if s.MouseReporting {
		t.Fatal("mouse reporting not disabled")
	}
}

func TestSessionDefaultColorsAnswerOSC11Query(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX /bin/sh PTY test")
	}
	out := make(chan []byte, 128)
	s, err := StartWithOptions(StartOptions{
		Shell:     "/bin/sh",
		Dir:       t.TempDir(),
		Width:     80,
		Height:    12,
		DefaultFG: color.RGBA{R: 0x24, G: 0x29, B: 0x2e, A: 0xff},
		DefaultBG: color.RGBA{R: 0xf8, G: 0xf8, B: 0xf8, A: 0xff},
		OnOutput:  func(p []byte) { out <- p },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	wait := func(needle string) {
		t.Helper()
		var raw strings.Builder
		deadline := time.After(4 * time.Second)
		for {
			select {
			case p := <-out:
				s.Feed(p)
				raw.Write(p)
				if strings.Contains(strings.Join(strings.Fields(raw.String()), " "), needle) {
					return
				}
			case <-deadline:
				t.Fatalf("missing %q in %q", needle, raw.String())
			}
		}
	}
	s.Paste("stty raw -echo; printf 'READY_OSC11\\n'; printf '\\033]11;?\\007'; dd bs=1 count=24 2>/dev/null | od -An -tx1; stty sane\n")
	wait("READY_OSC11")
	// 0xf8 scaled to 16-bit hex is f8f8; verify reply contains f8f8/f8f8/f8f8 (hex 66 38 66 38).
	wait("66 38 66 38")
}

type stubPTYBackend struct {
	r       *io.PipeReader
	w       *io.PipeWriter
	inR     *io.PipeReader
	inW     *io.PipeWriter
	mu      sync.Mutex
	resized [][2]int
	closed  bool
}

func newStubPTYBackend() *stubPTYBackend {
	r, w := io.Pipe()
	inR, inW := io.Pipe()
	return &stubPTYBackend{r: r, w: w, inR: inR, inW: inW}
}

func (b *stubPTYBackend) Read(p []byte) (int, error)  { return b.r.Read(p) }
func (b *stubPTYBackend) Write(p []byte) (int, error) { return b.inW.Write(p) }
func (b *stubPTYBackend) Wait() error                 { return nil }
func (b *stubPTYBackend) Resize(w, h int) error {
	b.mu.Lock()
	b.resized = append(b.resized, [2]int{w, h})
	b.mu.Unlock()
	return nil
}
func (b *stubPTYBackend) Inspect(shell, _ string) (Inspection, bool) {
	return Inspection{Shell: shell, Foreground: "remote-cmd"}, true
}
func (b *stubPTYBackend) Close() error {
	b.mu.Lock()
	b.closed = true
	b.mu.Unlock()
	_ = b.w.Close()
	_ = b.r.Close()
	_ = b.inW.Close()
	_ = b.inR.Close()
	return nil
}

func TestStartBackendWithOptionsCoalescedLifecycle(t *testing.T) {
	be := newStubPTYBackend()
	ready := make(chan struct{}, 4)
	exited := make(chan ExitInfo, 1)

	s, err := StartBackendWithOptions(be, StartOptions{
		Dir:         "/srv/app",
		Width:       80,
		Height:      24,
		OnDataReady: func() { ready <- struct{}{} },
		OnExited:    func(info ExitInfo) { exited <- info },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	// Ensure Wait() returning nil does not prematurely exit before stream EOF.
	select {
	case info := <-exited:
		t.Fatalf("backend exited prematurely before EOF: %+v", info)
	case <-time.After(50 * time.Millisecond):
	}

	if _, err := be.w.Write([]byte("REMOTE_HELLO\r\n")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ready:
	case <-time.After(2 * time.Second):
		t.Fatal("OnDataReady did not fire for backend output")
	}
	chunk, _ := s.DrainOutput(4096)
	s.Feed(chunk)
	if !strings.Contains(s.VT.String(), "REMOTE_HELLO") {
		t.Fatalf("expected REMOTE_HELLO in VT, got %q", s.VT.String())
	}
	if err := s.Resize(100, 30); err != nil {
		t.Fatal(err)
	}
	be.mu.Lock()
	resized := append([][2]int(nil), be.resized...)
	be.mu.Unlock()
	if len(resized) != 1 || resized[0] != [2]int{100, 30} {
		t.Fatalf("unexpected backend resize calls: %v", resized)
	}
	if insp := s.Inspect("/bin/bash"); insp.Foreground != "remote-cmd" {
		t.Fatalf("expected remote Inspect foreground, got %+v", insp)
	}

	done := s.CloseAsync()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("CloseAsync did not complete for backend")
	}
	select {
	case <-exited:
	case <-time.After(2 * time.Second):
		t.Fatal("OnExited did not fire after backend close")
	}
}

type titleInspectStubBackend struct {
	*stubPTYBackend
	insp      Inspection
	lastTitle string
}

func (b *titleInspectStubBackend) Inspect(_ string, title string) (Inspection, bool) {
	b.mu.Lock()
	b.lastTitle = title
	b.mu.Unlock()
	return b.insp, true
}

func TestRemoteInspectOSCTitleFallback(t *testing.T) {
	// Case 1: Remote older server omits Agent when foreground is a runtime wrapper ("node")
	// and ForegroundPGID != ShellPID — client fallback should detect agent from OSC title.
	be := &titleInspectStubBackend{
		stubPTYBackend: newStubPTYBackend(),
		insp: Inspection{
			ShellPID:       100,
			ForegroundPGID: 200,
			Foreground:     "node",
		},
	}
	s, err := StartBackendWithOptions(be, StartOptions{Width: 80, Height: 24})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.Feed([]byte("\x1b]2;Claude Code\x07"))
	got := s.Inspect("/bin/bash")
	if got.Agent != "claude" || got.AgentName != "Claude" {
		t.Fatalf("expected OSC title fallback to detect claude, got %+v", got)
	}
	be.mu.Lock()
	sentTitle := be.lastTitle
	be.mu.Unlock()
	if !strings.Contains(sentTitle, "Claude") {
		t.Fatalf("expected OSC title passed to backend Inspect, got %q", sentTitle)
	}

	// Case 2: Idle at shell (ForegroundPGID == ShellPID) must NOT falsely trigger on stale OSC title.
	be.insp = Inspection{
		ShellPID:       100,
		ForegroundPGID: 100,
		Foreground:     "bash",
	}
	gotIdle := s.Inspect("/bin/bash")
	if gotIdle.Agent != "" {
		t.Fatalf("idle shell with stale OSC title must not detect agent, got %+v", gotIdle)
	}
}

type blockingWriteBackend struct {
	*stubPTYBackend
	writeEntered chan struct{}
	writeRelease chan struct{}
	enterOnce    sync.Once
}

func (b *blockingWriteBackend) Write(p []byte) (int, error) {
	b.enterOnce.Do(func() { close(b.writeEntered) })
	<-b.writeRelease
	return 0, io.ErrClosedPipe
}

func TestCloseAsyncDoesNotBlockOnStalledBackendWrite(t *testing.T) {
	be := &blockingWriteBackend{
		stubPTYBackend: newStubPTYBackend(),
		writeEntered:   make(chan struct{}),
		writeRelease:   make(chan struct{}),
	}
	s, err := StartBackendWithOptions(be, StartOptions{Width: 80, Height: 24})
	if err != nil {
		t.Fatal(err)
	}

	f := false
	if err := s.SendInput("hello", InputOptions{BracketedPaste: &f}); err != nil {
		t.Fatalf("SendInput: %v", err)
	}
	select {
	case <-be.writeEntered:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for sendLoop to enter Write")
	}

	start := time.Now()
	reapDone := s.CloseAsync()
	if elapsed := time.Since(start); elapsed > 100*time.Millisecond {
		close(be.writeRelease)
		t.Fatalf("CloseAsync blocked caller for %v while Write was stalled", elapsed)
	}

	// Releasing the stalled Write allows background reapProcess + VT.Close to finish.
	close(be.writeRelease)
	select {
	case <-reapDone:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for background reapDone after Write unblocked")
	}
}

func TestSessionThemePaletteOSC4AndChildDEC2031(t *testing.T) {
	be := newStubPTYBackend()
	var pal [16]color.Color
	for i := 0; i < 16; i++ {
		pal[i] = color.RGBA{R: uint8(i * 10), G: uint8(i*10 + 1), B: uint8(i*10 + 2), A: 0xff}
	}
	pal[11] = color.RGBA{R: 0x9a, G: 0x5b, B: 0x00, A: 0xff}
	pal[15] = color.RGBA{R: 0x3a, G: 0x33, B: 0x2e, A: 0xff}
	isLight := true
	s, err := StartBackendWithOptions(be, StartOptions{
		Width:     80,
		Height:    24,
		DefaultFG: color.RGBA{R: 0x24, G: 0x1f, B: 0x1c, A: 0xff},
		DefaultBG: color.RGBA{R: 0xf7, G: 0xf3, B: 0xec, A: 0xff},
		Palette:   &pal,
		IsLight:   &isLight,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	// Verify VT.IndexedColor reflects synced palette.
	r, g, b, _ := s.VT.IndexedColor(11).RGBA()
	if r>>8 != 0x9a || g>>8 != 0x5b || b>>8 != 0x00 {
		t.Fatalf("unexpected VT.IndexedColor(11): %#x %#x %#x", r>>8, g>>8, b>>8)
	}

	readReply := func(wantSubstr string) {
		t.Helper()
		done := make(chan string, 1)
		go func() {
			var acc strings.Builder
			buf := make([]byte, 256)
			for {
				n, err := be.inR.Read(buf)
				if n > 0 {
					acc.Write(buf[:n])
					if strings.Contains(acc.String(), wantSubstr) {
						done <- acc.String()
						return
					}
				}
				if err != nil {
					done <- acc.String()
					return
				}
			}
		}()
		select {
		case got := <-done:
			if !strings.Contains(got, wantSubstr) {
				t.Fatalf("reply %q missing %q", got, wantSubstr)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for reply containing %q", wantSubstr)
		}
	}

	// OSC 4 query returns synced ANSI 11 RGB.
	s.Feed([]byte("\x1b]4;11;?\x07"))
	readReply("\x1b]4;11;rgb:9a9a/5b5b/0000\x07")

	// OSC 4 override + SetThemeColors preservation + FeedSeq bump + OSC 104 reset.
	seq0 := s.CurrentFeedSeq()
	s.Feed([]byte("\x1b]4;11;rgb:1111/2222/3333\x07"))
	if !s.osc4Override[11] {
		t.Fatal("expected osc4Override[11] true after OSC 4")
	}
	if s.CurrentFeedSeq() <= seq0 {
		t.Fatalf("expected OSC 4 to bump FeedSeq: before=%d after=%d", seq0, s.CurrentFeedSeq())
	}
	r, g, b, _ = s.VT.IndexedColor(11).RGBA()
	if r>>8 != 0x11 || g>>8 != 0x22 || b>>8 != 0x33 {
		t.Fatalf("OSC 4 did not update slot 11: %#x %#x %#x", r>>8, g>>8, b>>8)
	}

	// Updating theme palette must preserve OSC 4 slot 11, update non-overridden slot 15, and bump FeedSeq.
	seq1 := s.CurrentFeedSeq()
	pal2 := pal
	pal2[11] = color.RGBA{R: 0xaa, G: 0xbb, B: 0xcc, A: 0xff}
	pal2[15] = color.RGBA{R: 0x44, G: 0x55, B: 0x66, A: 0xff}
	s.SetThemeColors(color.RGBA{R: 0x24, G: 0x1f, B: 0x1c, A: 0xff}, color.RGBA{R: 0xf7, G: 0xf3, B: 0xec, A: 0xff}, &pal2, true)
	if s.CurrentFeedSeq() <= seq1 {
		t.Fatalf("expected SetThemeColors to bump FeedSeq: before=%d after=%d", seq1, s.CurrentFeedSeq())
	}
	r, g, b, _ = s.VT.IndexedColor(11).RGBA()
	if r>>8 != 0x11 || g>>8 != 0x22 || b>>8 != 0x33 {
		t.Fatalf("SetThemeColors clobbered child OSC 4 slot 11: %#x %#x %#x", r>>8, g>>8, b>>8)
	}
	r, g, b, _ = s.VT.IndexedColor(15).RGBA()
	if r>>8 != 0x44 || g>>8 != 0x55 || b>>8 != 0x66 {
		t.Fatalf("SetThemeColors did not update non-overridden slot 15: %#x %#x %#x", r>>8, g>>8, b>>8)
	}

	// OSC 104;11 clears override and restores latest synced theme palette slot (pal2[11]).
	s.Feed([]byte("\x1b]104;11\x07"))
	if s.osc4Override[11] {
		t.Fatal("expected osc4Override[11] false after OSC 104")
	}
	r, g, b, _ = s.VT.IndexedColor(11).RGBA()
	if r>>8 != 0xaa || g>>8 != 0xbb || b>>8 != 0xcc {
		t.Fatalf("OSC 104 did not restore latest theme slot 11: %#x %#x %#x", r>>8, g>>8, b>>8)
	}

	// Child DEC Mode 2031 query (?996n), DECRQM (?2031$p), and live dark push on theme switch.
	s.Feed([]byte("\x1b[?996n"))
	readReply("\x1b[?997;2n")
	s.Feed([]byte("\x1b[?2031h"))
	if !s.ColorSchemeReporting {
		t.Fatal("expected ColorSchemeReporting enabled after CSI ?2031h")
	}
	s.Feed([]byte("\x1b[?2031$p"))
	readReply("\x1b[?2031;1$y")

	// Switch to dark theme -> child receives live CSI ?997;1n push.
	s.SetThemeColors(color.RGBA{R: 0xed, G: 0xe8, B: 0xe1, A: 0xff}, color.RGBA{R: 0x12, G: 0x11, B: 0x10, A: 0xff}, nil, false)
	readReply("\x1b[?997;1n")
}

func TestCursorVisibilitySurvivesDECRC(t *testing.T) {
	s := NewPipeSession(io.Discard, 80, 24, nil)
	defer s.Close()

	if s.CursorHidden() {
		t.Fatal("expected cursor visible initially")
	}

	// Save cursor while visible, then hide cursor via DECTCEM (?25l), then restore via ESC 8.
	// charmbracelet/x/vt's Screen.RestoreCursor clobbers cur.Hidden back to false; Session must not.
	s.Feed([]byte("\x1b7\x1b[?25l\x1b[5 q\x1b8"))
	if !s.CursorHidden() {
		t.Fatal("expected CursorHidden() to remain true after ESC 7 -> ?25l -> ESC 8")
	}
	if capOut := s.CaptureScreen(CaptureOptions{}); capOut.CursorVisible {
		t.Fatal("expected CaptureScreen.CursorVisible=false while ?25l is active")
	}

	// Enter alt screen (?1049h) while hidden and issue ESC 8 (whose saved cursor on alt screen is zero-valued).
	s.Feed([]byte("\x1b[?1049h\x1b8"))
	if !s.CursorHidden() {
		t.Fatal("expected CursorHidden() to remain true after ?1049h -> ESC 8")
	}

	// ?25h shows cursor again; RIS resets visibility.
	s.Feed([]byte("\x1b[?25h"))
	if s.CursorHidden() {
		t.Fatal("expected CursorHidden() false after ?25h")
	}
	s.Feed([]byte("\x1b[?25l\x1b[6 q\x1bc"))
	if s.CursorHidden() {
		t.Fatal("expected RIS to reset CursorHidden() to false")
	}
}

func newTestVTOnlySession(w, h int) *Session {
	em := vt.NewEmulator(w, h)
	s := &Session{
		VT: em,
	}
	s.registerHandlers()
	return s
}

func TestCaptureScreenPlainWideANSIScrollbackAndHash(t *testing.T) {
	s := newTestVTOnlySession(40, 4)
	s.Feed([]byte("line-1\r\nline-2\r\nline-3\r\nline-4\r\n\x1b[32m你好👩‍💻 ok\x1b[0m\r\nprompt> "))

	plain := s.CaptureScreen(CaptureOptions{})
	if plain.Width != 40 || plain.Height != 4 {
		t.Fatalf("unexpected dims: %dx%d", plain.Width, plain.Height)
	}
	if !strings.Contains(plain.Text, "你好") || !strings.Contains(plain.Text, "prompt>") {
		t.Fatalf("plain capture missing expected lines: %q", plain.Text)
	}
	if strings.Contains(plain.Text, "\x1b[") {
		t.Fatalf("plain capture unexpectedly contained ANSI escapes: %q", plain.Text)
	}
	if plain.CursorX != 8 || plain.CursorY != 3 || !plain.CursorVisible {
		t.Fatalf("unexpected cursor state: (%d,%d) visible=%v", plain.CursorX, plain.CursorY, plain.CursorVisible)
	}
	if len(plain.Hash) != 16 {
		t.Fatalf("expected 16-char hash, got %q", plain.Hash)
	}

	withSB := s.CaptureScreen(CaptureOptions{ScrollbackLines: 10})
	if !strings.Contains(withSB.Text, "line-1") || !strings.Contains(withSB.Text, "prompt>") {
		t.Fatalf("scrollback capture missing history: %q", withSB.Text)
	}

	tail := s.CaptureScreen(CaptureOptions{ScrollbackLines: 10, LastLines: 2})
	if len(tail.Lines) != 2 || !strings.Contains(tail.Lines[1], "prompt>") {
		t.Fatalf("unexpected LastLines=2 result: %#v", tail.Lines)
	}

	colored := s.CaptureScreen(CaptureOptions{ANSI: true})
	if !strings.Contains(colored.Text, "\x1b[") {
		t.Fatalf("ANSI capture missing SGR codes: %q", colored.Text)
	}

	again := s.CaptureScreen(CaptureOptions{})
	if again.Hash != plain.Hash {
		t.Fatalf("hash not deterministic: %q != %q", again.Hash, plain.Hash)
	}
	s.Feed([]byte("ls"))
	changed := s.CaptureScreen(CaptureOptions{})
	if changed.Hash == plain.Hash {
		t.Fatalf("hash did not change after terminal output")
	}
}

func TestUnicodeOSCTitlePreservesPrompt(t *testing.T) {
	const title = "✳ Claude Code"
	for _, end := range []string{"\a", "\x1b\\", "\x9c"} {
		s := newTestVTOnlySession(60, 4)
		s.Feed([]byte("❯ \x1b[2mTry how can I log an error?\x1b[0m\r\x1b[2C"))
		opts := CaptureOptions{ANSI: true}
		before := s.CaptureScreen(opts)
		for _, b := range []byte("\x1b]0;" + title) {
			s.Feed([]byte{b})
			if s.vtParserState.inGround() {
				t.Fatalf("reflow could inject cursor movement inside title after byte %#x", b)
			}
		}
		s.Feed([]byte(end))
		after := s.CaptureScreen(opts)
		if !s.vtParserState.inGround() || after.Title != title {
			t.Fatalf("terminator %q: title=%q, tracker=%+v", end, after.Title, s.vtParserState)
		}
		if after.Text != before.Text || after.CursorX != before.CursorX || after.CursorY != before.CursorY || !after.CursorVisible {
			t.Fatalf("terminator %q changed prompt or cursor: %+v", end, after)
		}
	}
}
