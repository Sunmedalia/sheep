package tui

import (
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/daemon"
	"github.com/gdamore/tcell/v3"
	"github.com/gdamore/tcell/v3/tty"
	"github.com/gdamore/tcell/v3/vt"
)

type blockingShowScreen struct {
	tcell.Screen
	mu         sync.Mutex
	blockFirst atomic.Bool
	entered    chan struct{}
	release    chan struct{}
	showCount  atomic.Int64
	lastCell00 string
}

func (s *blockingShowScreen) Show() {
	if s.blockFirst.CompareAndSwap(true, false) {
		close(s.entered)
		<-s.release
	}
	s.Screen.Show()
	str, _, _ := s.Screen.Get(0, 0)
	s.mu.Lock()
	s.lastCell00 = str
	s.mu.Unlock()
	s.showCount.Add(1)
}

func (s *blockingShowScreen) LastCell00() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastCell00
}

func TestSlowClientDoesNotBlockHealthyClientOrCorruptLatestFrame(t *testing.T) {
	newMock := func(w, h int) tcell.Screen {
		mt := vt.NewMockTerm(vt.MockOptSize{X: vt.Col(w), Y: vt.Row(h)})
		scr, err := tcell.NewTerminfoScreenFromTty(mt)
		if err != nil {
			t.Fatal(err)
		}
		if err := scr.Init(); err != nil {
			t.Fatal(err)
		}
		return scr
	}

	rawFast := newMock(80, 24)
	rawSlow := newMock(80, 24)
	fastScr := &blockingShowScreen{Screen: rawFast}
	slowScr := &blockingShowScreen{
		Screen:  rawSlow,
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
	slowScr.blockFirst.Store(true)

	fastClient := &attachedClient{id: 1, screen: fastScr}
	slowClient := &attachedClient{id: 2, screen: slowScr}
	fastClient.startRenderLoop()
	slowClient.startRenderLoop()
	t.Cleanup(func() {
		fastClient.stopRenderLoop()
		slowClient.stopRenderLoop()
		rawFast.Fini()
		rawSlow.Fini()
	})

	m := newMirrorScreen()
	m.add(fastClient)
	m.add(slowClient)

	// Frame 0 triggers the slow client's blocking Show().
	m.Fill(' ', tcell.StyleDefault)
	m.Put(0, 0, "A", tcell.StyleDefault)
	m.Show()

	select {
	case <-slowScr.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("slow client never entered Show()")
	}

	// Rapidly push 20 newer frames while slowClient is completely stalled.
	start := time.Now()
	for i := 0; i < 20; i++ {
		ch := string(rune('B' + i))
		m.Fill(' ', tcell.StyleDefault)
		m.Put(0, 0, ch, tcell.StyleDefault)
		m.Show()
	}
	elapsed := time.Since(start)
	if elapsed > 200*time.Millisecond {
		t.Fatalf("mirrorScreen.Show() blocked on stalled client: took %v", elapsed)
	}

	// Healthy client must receive the latest frame ("U" = 'B'+19) promptly while slow client is still blocked.
	waitUntil(t, 2*time.Second, "fast client latest frame", func() bool {
		return fastScr.LastCell00() == "U"
	})

	// Unblock slow client -> it must coalesce/drop old frames and converge to "U".
	close(slowScr.release)
	waitUntil(t, 2*time.Second, "slow client converged to latest frame", func() bool {
		return slowScr.LastCell00() == "U"
	})
	if got := slowScr.showCount.Load(); got >= 10 {
		t.Fatalf("expected slow client to coalesce dropped intermediate frames, got %d Show() calls", got)
	}
}

func TestInitRemoteScreenDoesNotMutateDaemonProcessEnv(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("NO_COLOR", "")
	t.Setenv("TCELL_ALTSCREEN", "")
	t.Setenv("DISPLAY", ":99")
	t.Setenv("DODO_ICONS", "")

	c1, c2 := net.Pipe()
	t.Cleanup(func() {
		_ = c1.Close()
		_ = c2.Close()
	})
	rt := daemon.NewRemoteTty(c1, tty.WindowSize{Width: 80, Height: 24})
	t.Cleanup(func() { _ = rt.Close() })

	// Drain peer side so Init probes don't block.
	go func() {
		buf := make([]byte, 4096)
		for {
			if _, err := c2.Read(buf); err != nil {
				return
			}
		}
	}()

	clientEnv := map[string]string{
		"TERM":                    "xterm-256color",
		"NO_COLOR":                "1",
		"TCELL_ALTSCREEN":         "disable",
		"TCELL_NEGOTIATE":         "disable",
		"TCELL_KEYBOARD_PROTOCOL": "legacy",
		"TCELL_ESCDELAY":          "25",
		"DODO_ICONS":              "ascii",
		"SSH_TTY":                 "/dev/pts/1",
	}
	scr, _, err := daemon.InitRemoteScreen(rt, clientEnv)
	if err != nil {
		t.Fatalf("InitRemoteScreen failed: %v", err)
	}
	scr.Fini()

	// Process-global daemon env must remain completely untouched.
	if got := os.Getenv("NO_COLOR"); got != "" {
		t.Fatalf("daemon NO_COLOR mutated to %q", got)
	}
	if got := os.Getenv("TCELL_ALTSCREEN"); got != "" {
		t.Fatalf("daemon TCELL_ALTSCREEN mutated to %q", got)
	}
	if got := os.Getenv("DISPLAY"); got != ":99" {
		t.Fatalf("daemon DISPLAY mutated to %q", got)
	}
	if got := os.Getenv("DODO_ICONS"); got != "" {
		t.Fatalf("daemon DODO_ICONS mutated to %q", got)
	}
	if got := os.Getenv("SSH_TTY"); got != "" {
		t.Fatalf("daemon SSH_TTY mutated to %q", got)
	}

	caps := daemon.DetectClientIconCapabilities(clientEnv)
	if caps.ActivityIcons != "ascii" {
		t.Fatalf("expected per-client icon caps ascii, got %+v", caps)
	}
}

func TestPerClientASCIIIsolationAndRecovery(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	cfg.ActivityIcons = "auto"
	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        dir,
		Config:      cfg,
		SkipTermPTY: true,
	})
	t.Cleanup(func() { mgr.Close() })

	app := New(AppOptions{Manager: mgr, Config: cfg, Version: "test"})
	app.mirror = newMirrorScreen()

	unicodeClient := &attachedClient{
		id:       1,
		iconCaps: daemon.DetectClientIconCapabilities(map[string]string{"TERM": "xterm-256color", "LANG": "en_US.UTF-8"}),
	}
	asciiClient := &attachedClient{
		id:       2,
		iconCaps: daemon.DetectClientIconCapabilities(map[string]string{"TERM": "dumb"}),
	}

	app.mirror.add(unicodeClient)
	app.syncEffectiveASCII()
	if app.ascii {
		t.Fatalf("expected Unicode client alone to keep ascii=false")
	}

	app.mirror.add(asciiClient)
	app.syncEffectiveASCII()
	if !app.ascii {
		t.Fatalf("expected attached TERM=dumb client to switch shared mirror to ascii=true")
	}

	app.mirror.remove(2)
	app.syncEffectiveASCII()
	if app.ascii {
		t.Fatalf("expected ascii=false once TERM=dumb client detaches")
	}
	_ = strings.TrimSpace("")
}

func TestIncrementalFrameMatchesFullRedraw(t *testing.T) {
	_, scr, _, _ := newTestApp(t, 80, 24)
	_, ref, _, _ := newTestApp(t, 80, 24)
	s := &clientFrameSurface{viewW: 80, viewH: 24}
	var prev *frameSnapshot
	for i, glyph := range []string{"界", "a", " ", "語", "x"} {
		s.Fill(' ', tcell.StyleDefault)
		s.Put(5, 3, glyph, tcell.StyleDefault.Bold(true))
		s.Put(7, 5, "b", tcell.StyleDefault)
		snap := &frameSnapshot{viewW: 80, viewH: 24, fillRune: ' ', cells: append([]frameCell(nil), s.cells...)}
		prev = renderFrame(scr, snap, prev, i == 3)
		renderSnapshotToScreen(ref, snap, false)
		for y := 0; y < 24; y++ {
			for x := 0; x < 80; x++ {
				a, st, w := scr.Get(x, y)
				b, bst, bw := ref.Get(x, y)
				if a != b || st != bst || w != bw {
					t.Fatalf("frame %d at %d,%d: %q vs %q", i, x, y, a, b)
				}
			}
		}
	}
}

func TestReadyTabsFairOrder(t *testing.T) {
	var q readyTabQueue
	a, b := new(core.TerminalTab), new(core.TerminalTab)
	q.add(a)
	q.add(a)
	q.add(b)
	if got, _ := q.pop(); got != a {
		t.Fatal("first producer lost")
	}
	q.add(a)
	for _, want := range []*core.TerminalTab{b, a} {
		if got, ok := q.pop(); !ok || got != want {
			t.Fatal("producer skipped")
		}
	}
	if _, ok := q.pop(); ok {
		t.Fatal("duplicate wakeup")
	}
}

func TestMirrorScreenAsyncDragSelectionNoGhosting(t *testing.T) {
	app, backingScr, _, _ := newTestApp(t, 120, 32)
	// Attach an asyncRender client whose backing screen intentionally lags
	// behind m.cells (mirroring daemon renderLoop timing).
	client := &attachedClient{
		id:          1,
		screen:      backingScr,
		width:       120,
		height:      32,
		asyncRender: true,
	}
	m := newMirrorScreen()
	m.add(client)
	app.mirror = m
	app.screen = m

	ws := app.mgr.ActiveWorkspace()
	p := ws.ActivePane()
	v := app.agentView(p.ID)
	var sb strings.Builder
	for i := 1; i <= 50; i++ {
		fmt.Fprintf(&sb, "Row-%02d alpha beta 中文内容\n", i)
	}
	p.Agent.AppendSystem(sb.String())

	// Scroll to top and render Frame 0 onto the lagging backing screen.
	app.Draw()
	v.scrollLines = max(0, len(v.transcriptLines)-v.lastViewportH)
	app.Draw()
	if snap := m.buildSnapshot(); snap != nil {
		renderSnapshotToScreen(backingScr, snap, true)
	}

	readMirrorRow := func(y int) string {
		var row strings.Builder
		for x := v.transcriptRect.X; x < v.transcriptRect.X+v.transcriptRect.W; {
			ch, _, w := m.Get(x, y)
			if w <= 0 {
				w = 1
			}
			if ch == "" {
				ch = " "
			}
			row.WriteString(ch)
			x += w
		}
		return strings.TrimSpace(row.String())
	}

	// Find the visible screen row containing "Row-03".
	startY := -1
	for y := v.transcriptRect.Y; y < v.transcriptRect.Y+v.transcriptRect.H; y++ {
		if strings.Contains(readMirrorRow(y), "Row-03") {
			startY = y
			break
		}
	}
	if startY < 0 {
		t.Fatal("could not locate Row-03 in initial viewport")
	}

	// Start dragging at Row-03 and drag past the bottom edge twice without
	// syncing backingScr (leaving backingScr permanently on Frame 0).
	belowY := v.transcriptRect.Y + v.transcriptRect.H + 1
	app.HandleEvent(tcell.NewEventMouse(v.transcriptRect.X+2, startY, tcell.Button1, tcell.ModNone))
	app.HandleEvent(tcell.NewEventMouse(v.transcriptRect.X+16, belowY, tcell.Button1, tcell.ModNone))
	app.Draw()
	app.tickDragAutoScroll()
	app.Draw()

	// After scrolling downward, startY must hold a LATER row than Row-03 (no
	// stale Row-03 ghost stamped back from the lagging backing screen), and
	// Row-03 must appear at most once in the viewport.
	if got := readMirrorRow(startY); strings.Contains(got, "Row-03") {
		t.Fatalf("stale ghost line remained at y=%d after scroll: %q", startY, got)
	}
	row03Count := 0
	for y := v.transcriptRect.Y; y < v.transcriptRect.Y+v.transcriptRect.H; y++ {
		if strings.Contains(readMirrorRow(y), "Row-03") {
			row03Count++
		}
	}
	if row03Count > 1 {
		t.Fatalf("expected at most 1 Row-03 in viewport, got %d ghost copies", row03Count)
	}
	_, selSt, _ := m.Get(v.transcriptRect.X+4, startY)
	if selSt.GetBackground() != app.palette.Selection && !selSt.HasReverse() {
		t.Fatalf("expected selected row at y=%d to have Selection highlight, got %v", startY, selSt)
	}
}

func BenchmarkDaemonFrame(b *testing.B) {
	for _, mode := range []string{"full", "incremental"} {
		b.Run(mode, func(b *testing.B) {
			_, scr, _, _ := newTestApp(b, 140, 42)
			s := &clientFrameSurface{viewW: 140, viewH: 42}
			s.Fill(' ', tcell.StyleDefault)
			for i := range s.cells {
				s.cells[i].str = "x"
			}
			snap := &frameSnapshot{viewW: 140, viewH: 42, fillRune: ' ', cells: s.cells}
			other := *snap
			other.cells = append([]frameCell(nil), snap.cells...)
			other.cells[300].str = "y"
			next := &other
			var prev *frameSnapshot
			b.ReportAllocs()
			for b.Loop() {
				if mode == "full" {
					prev = nil
				}
				prev = renderFrame(scr, snap, prev, false)
				snap, next = next, snap
			}
		})
	}
}
