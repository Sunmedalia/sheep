package tui

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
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

type testRemoteClientTty struct {
	mu       sync.Mutex
	ws       tty.WindowSize
	resizeCh chan<- bool
	inCh     chan []byte
	pending  []byte
	drainCh  chan struct{}
	drainOne sync.Once
	outBuf   bytes.Buffer
	stopped  bool
	closed   bool
}

func newTestRemoteClientTty(w, h int) *testRemoteClientTty {
	return &testRemoteClientTty{
		ws:      tty.WindowSize{Width: w, Height: h},
		inCh:    make(chan []byte, 64),
		drainCh: make(chan struct{}),
	}
}

func (f *testRemoteClientTty) Start() error { return nil }
func (f *testRemoteClientTty) Stop() error {
	f.mu.Lock()
	f.stopped = true
	f.mu.Unlock()
	return nil
}
func (f *testRemoteClientTty) Drain() error {
	f.drainOne.Do(func() { close(f.drainCh) })
	return nil
}
func (f *testRemoteClientTty) Close() error {
	_ = f.Drain()
	f.mu.Lock()
	f.closed = true
	f.mu.Unlock()
	return nil
}
func (f *testRemoteClientTty) NotifyResize(ch chan<- bool) {
	f.mu.Lock()
	f.resizeCh = ch
	f.mu.Unlock()
}
func (f *testRemoteClientTty) WindowSize() (tty.WindowSize, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ws, nil
}
func (f *testRemoteClientTty) SetSize(w, h int) {
	f.mu.Lock()
	f.ws.Width = w
	f.ws.Height = h
	ch := f.resizeCh
	f.mu.Unlock()
	if ch != nil {
		select {
		case ch <- true:
		default:
		}
	}
}
func (f *testRemoteClientTty) Read(p []byte) (int, error) {
	if len(f.pending) > 0 {
		n := copy(p, f.pending)
		f.pending = f.pending[n:]
		return n, nil
	}
	select {
	case <-f.drainCh:
		return 0, io.EOF
	case chunk := <-f.inCh:
		n := copy(p, chunk)
		if n < len(chunk) {
			f.pending = append(f.pending[:0], chunk[n:]...)
		}
		return n, nil
	}
}
func (f *testRemoteClientTty) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.outBuf.Write(p)
}
func (f *testRemoteClientTty) Output() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.outBuf.String()
}

func waitUntil(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

func screenRegionText(scr tcell.Screen, x0, y0, w, h int) string {
	var b strings.Builder
	for y := y0; y < y0+h; y++ {
		for x := x0; x < x0+w; x++ {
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

func TestRunDaemonMultiClientSocketAttachDetachAndShutdown(t *testing.T) {
	if !daemon.Supported() {
		t.Skip("daemon unsupported on this platform")
	}
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("TCELL_NEGOTIATE", "disable")
	t.Setenv("TCELL_KEYBOARD_PROTOCOL", "legacy")

	var sockDir string
	if runtime.GOOS == "windows" {
		sockDir = t.TempDir()
	} else {
		var err error
		sockDir, err = os.MkdirTemp("/tmp", "dodo-mc-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	}

	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n"), 0644); err != nil {
		t.Fatal(err)
	}

	cfgPath := filepath.Join(root, "config.json")
	sockPath := daemon.DaemonEndpoint(sockDir, cfgPath, "mc000001")
	metaPath := filepath.Join(sockDir, "mc000001.json")

	cfg := config.Default()
	var appPtr atomic.Pointer[App]
	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        root,
		Config:      cfg,
		SkipTermPTY: true,
		OnChange: func() {
			if a := appPtr.Load(); a != nil {
				a.Notify()
			}
		},
	})
	defer mgr.Close()

	srv, err := daemon.NewServer("mc000001", sockPath, metaPath, cfgPath, "0.2.0-test", root)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	app := New(AppOptions{
		Manager:  mgr,
		Config:   cfg,
		Daemon:   srv,
		Headless: true,
		Version:  "0.2.0-test",
	})
	appPtr.Store(app)
	srv.Start(0)

	runDone := make(chan error, 1)
	go func() {
		runDone <- app.RunDaemon(context.Background())
	}()

	type attachRes struct {
		notice daemon.DetachPayload
		err    error
	}
	startClient := func(w, h int) (*testRemoteClientTty, chan attachRes) {
		ctty := newTestRemoteClientTty(w, h)
		ch := make(chan attachRes, 1)
		go func() {
			notice, err := daemon.Attach(sockPath, root, "", ctty)
			ch <- attachRes{notice: notice, err: err}
		}()
		return ctty, ch
	}

	// 1. Attach Terminal A (140x40).
	ttyA, doneA := startClient(140, 40)
	waitUntil(t, 3*time.Second, "client A attached", func() bool {
		resp, err := daemon.Ping(sockPath, 300*time.Millisecond)
		return err == nil && resp.Attached && resp.AttachedClients == 1
	})

	// 2. Attach Terminal B (96x28) — Terminal A MUST NOT close!
	ttyB, doneB := startClient(96, 28)
	waitUntil(t, 3*time.Second, "client B attached alongside A", func() bool {
		resp, err := daemon.Ping(sockPath, 300*time.Millisecond)
		return err == nil && resp.Attached && resp.AttachedClients == 2
	})
	select {
	case res := <-doneA:
		t.Fatalf("client A was unexpectedly detached when client B attached: %+v", res)
	default:
	}

	// Shared viewport must match smallest terminal (96x28).
	getSize := func() (int, int) {
		ch := make(chan [2]int, 1)
		app.Post(func() {
			if app.screen == nil {
				ch <- [2]int{0, 0}
				return
			}
			w, h := app.screen.Size()
			ch <- [2]int{w, h}
		})
		sz := <-ch
		return sz[0], sz[1]
	}
	waitUntil(t, 2*time.Second, "shared viewport 96x28", func() bool {
		w, h := getSize()
		return w == 96 && h == 28
	})

	// Idle shutdown must refuse while 2 clients are attached.
	if err := daemon.RequestIdleShutdown(sockPath, time.Second); err == nil || !strings.Contains(err.Error(), "2 client terminals") {
		t.Fatalf("expected plural attached-client refusal on idle shutdown, got %v", err)
	}

	// 3. Resize Client B to 112x32 — shared viewport updates without disconnecting either client.
	ttyB.SetSize(112, 32)
	waitUntil(t, 2*time.Second, "shared viewport resized to 112x32", func() bool {
		w, h := getSize()
		return w == 112 && h == 32
	})

	// 4. Input typed on Client B updates the shared workbench and broadcasts output to both A and B.
	prevOutA := len(ttyA.Output())
	prevOutB := len(ttyB.Output())
	ttyB.inCh <- []byte("sync-hi")
	waitUntil(t, 2*time.Second, "shared input rendered on both A and B", func() bool {
		ch := make(chan bool, 1)
		app.Post(func() {
			if app.mirror == nil || len(app.mirror.clients) != 2 {
				ch <- false
				return
			}
			w, h := app.mirror.Size()
			regA := screenRegionText(app.mirror.clients[0].screen, 0, 0, w, h)
			regB := screenRegionText(app.mirror.clients[1].screen, 0, 0, w, h)
			ch <- regA == regB && strings.Contains(regA, "sync-hi")
		})
		return <-ch && len(ttyA.Output()) > prevOutA && len(ttyB.Output()) > prevOutB
	})

	// 4b. Prefix chord isolation: A arms Ctrl+Space, B types 'q' (must enter composer and keep both attached),
	//     then A presses 'q' (must detach ONLY A via Ctrl+Space q).
	ttyA.inCh <- []byte{0x00} // Ctrl+Space (NUL)
	waitUntil(t, 2*time.Second, "client A prefix armed", func() bool {
		ch := make(chan bool, 1)
		app.Post(func() {
			if app.mirror == nil || len(app.mirror.clients) != 2 {
				ch <- false
				return
			}
			w, h := app.mirror.Size()
			bottom := screenRegionText(app.mirror.clients[0].screen, 0, h-1, w, 1)
			ch <- app.activePrefix() == "ctrl+space" && strings.Contains(bottom, "Prefix:")
		})
		return <-ch
	})

	ttyB.inCh <- []byte("q")
	waitUntil(t, 2*time.Second, "client B 'q' enters input without triggering A's prefix detach", func() bool {
		ch := make(chan bool, 1)
		app.Post(func() {
			if app.mirror == nil || len(app.mirror.clients) != 2 {
				ch <- false
				return
			}
			w, h := app.mirror.Size()
			regA := screenRegionText(app.mirror.clients[0].screen, 0, 0, w, h)
			regB := screenRegionText(app.mirror.clients[1].screen, 0, 0, w, h)
			ch <- regA == regB && strings.Contains(regA, "sync-hiq") && app.activePrefix() == "ctrl+space"
		})
		return <-ch
	})
	select {
	case res := <-doneB:
		t.Fatalf("client B must not detach when typing 'q' while A has prefix armed: %+v", res)
	default:
	}
	if resp, err := daemon.Ping(sockPath, 300*time.Millisecond); err != nil || resp.AttachedClients != 2 {
		t.Fatalf("expected 2 attached clients after B typed 'q', got resp=%+v err=%v", resp, err)
	}

	ttyA.inCh <- []byte("q")
	select {
	case res := <-doneA:
		if res.err != nil {
			t.Fatalf("client A prefix-q detach error: %v", res.err)
		}
		if res.notice.Reason != daemon.DetachBackground {
			t.Fatalf("expected DetachBackground on client A after Ctrl+Space q, got %+v", res.notice)
		}
		if !strings.Contains(res.notice.Message, "1 other terminal(s) still attached") {
			t.Fatalf("unexpected client A detach notice: %q", res.notice.Message)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for client A to detach on Ctrl+Space q")
	}
	select {
	case res := <-doneB:
		t.Fatalf("client B should remain attached after A completes Ctrl+Space q: %+v", res)
	default:
	}
	waitUntil(t, 2*time.Second, "only client B remains and prefix is cleared", func() bool {
		resp, err := daemon.Ping(sockPath, 300*time.Millisecond)
		if err != nil || !resp.Attached || resp.AttachedClients != 1 {
			return false
		}
		ch := make(chan bool, 1)
		app.Post(func() { ch <- app.activePrefix() == "" })
		return <-ch
	})

	// 5. Reattach Terminal A (140x40), then Ctrl+Q on Client B detaches ONLY Client B
	//    with clear background/multi-client notice while Client A stays connected and expands back to 140x40.
	ttyA, doneA = startClient(140, 40)
	waitUntil(t, 3*time.Second, "client A reattached alongside B", func() bool {
		resp, err := daemon.Ping(sockPath, 300*time.Millisecond)
		if err != nil || resp.AttachedClients != 2 {
			return false
		}
		w, h := getSize()
		return w == 112 && h == 32
	})
	ttyB.inCh <- []byte{0x11} // Ctrl+Q
	select {
	case res := <-doneB:
		if res.err != nil {
			t.Fatalf("client B detach error: %v", res.err)
		}
		if res.notice.Reason != daemon.DetachBackground {
			t.Fatalf("expected DetachBackground on client B, got %+v", res.notice)
		}
		if !strings.Contains(res.notice.Message, "1 other terminal(s) still attached") || !strings.Contains(res.notice.Message, "dodo --kill-daemon") {
			t.Fatalf("unexpected client B detach notice: %q", res.notice.Message)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for client B to detach on Ctrl+Q")
	}
	select {
	case res := <-doneA:
		t.Fatalf("client A should stay attached when client B presses Ctrl+Q, got %+v", res)
	default:
	}
	waitUntil(t, 2*time.Second, "client A expands back to 140x40", func() bool {
		resp, err := daemon.Ping(sockPath, 300*time.Millisecond)
		if err != nil || !resp.Attached || resp.AttachedClients != 1 {
			return false
		}
		w, h := getSize()
		return w == 140 && h == 40
	})

	// 6. Ctrl+Q on Client A detaches Client A with background daemon notice; daemon stays alive.
	ttyA.inCh <- []byte{0x11}
	select {
	case res := <-doneA:
		if res.err != nil {
			t.Fatalf("client A detach error: %v", res.err)
		}
		if res.notice.Reason != daemon.DetachBackground {
			t.Fatalf("expected DetachBackground on client A, got %+v", res.notice)
		}
		if !strings.Contains(res.notice.Message, "still running in background") || !strings.Contains(res.notice.Message, "dodo --list-daemons") {
			t.Fatalf("unexpected client A detach notice: %q", res.notice.Message)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for client A to detach on Ctrl+Q")
	}
	waitUntil(t, 2*time.Second, "daemon reports detached with 0 clients", func() bool {
		resp, err := daemon.Ping(sockPath, 300*time.Millisecond)
		return err == nil && !resp.Attached && resp.AttachedClients == 0
	})

	// 7. Reattach two terminals and shut down daemon — BOTH exit cleanly with DetachShutdown notice.
	_, doneC := startClient(120, 34)
	_, doneD := startClient(100, 30)
	waitUntil(t, 3*time.Second, "clients C and D attached", func() bool {
		resp, err := daemon.Ping(sockPath, 300*time.Millisecond)
		return err == nil && resp.AttachedClients == 2
	})
	if err := daemon.RequestShutdown(sockPath, false, 3*time.Second); err != nil {
		t.Fatalf("RequestShutdown failed: %v", err)
	}
	for name, ch := range map[string]chan attachRes{"C": doneC, "D": doneD} {
		select {
		case res := <-ch:
			if res.err != nil {
				t.Fatalf("client %s shutdown error: %v", name, res.err)
			}
			if res.notice.Reason != daemon.DetachShutdown || !strings.Contains(res.notice.Message, "stopped") {
				t.Fatalf("unexpected shutdown notice for client %s: %+v", name, res.notice)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for client %s to exit on shutdown", name)
		}
	}
	select {
	case err := <-runDone:
		if err != nil {
			t.Fatalf("RunDaemon returned error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for RunDaemon to exit")
	}
}

func TestMirrorScreenSmallestViewportAndMouseIsolation(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0644); err != nil {
		t.Fatal(err)
	}
	newMockScr := func(w, h int) (tcell.Screen, vt.MockTerm) {
		mt := vt.NewMockTerm(vt.MockOptSize{X: vt.Col(w), Y: vt.Row(h)})
		scr, err := tcell.NewTerminfoScreenFromTty(mt)
		if err != nil {
			t.Fatal(err)
		}
		if err := scr.Init(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { scr.Fini() })
		return scr, mt
	}

	scrA, _ := newMockScr(140, 40)
	scrB, mtB := newMockScr(96, 28)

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
		Version: "0.2.0-test",
	})
	app.ascii = false
	app.mirror = newMirrorScreen()
	app.mirror.add(&attachedClient{id: 1, screen: scrA})
	app.mirror.add(&attachedClient{id: 2, screen: scrB})
	app.screen = app.mirror
	app.setAttachedClientCount(2)
	app.Draw()

	// 1. Both screens render pixel-identical content within the shared 96x28 region.
	w, h := app.screen.Size()
	if w != 96 || h != 28 {
		t.Fatalf("expected shared viewport 96x28, got %dx%d", w, h)
	}
	regionA := screenRegionText(scrA, 0, 0, 96, 28)
	regionB := screenRegionText(scrB, 0, 0, 96, 28)
	if regionA != regionB {
		t.Fatalf("expected identical synced frame inside 96x28:\n--- A ---\n%s\n--- B ---\n%s", regionA, regionB)
	}

	// 2. Top bar displays 2 clients pill, and larger screen A renders clean border + margin caption.
	if !strings.Contains(strings.Split(regionA, "\n")[0], "2 clients") {
		t.Fatalf("expected top bar to show '2 clients', got: %s", strings.Split(regionA, "\n")[0])
	}
	if ch, _, _ := scrA.Get(96, 5); ch != "│" {
		t.Fatalf("expected vertical margin border '│' at (96,5), got %q", ch)
	}
	if ch, _, _ := scrA.Get(96, 28); ch != "╯" {
		t.Fatalf("expected corner margin border '╯' at (96,28), got %q", ch)
	}
	marginRow := screenRegionText(scrA, 0, 28, 96, 1)
	if !strings.Contains(marginRow, "2 clients · 96x28 (smallest)") {
		t.Fatalf("expected margin caption on row 28, got: %q", marginRow)
	}

	// 3. Clicking in A's margin (outside 96x28) must be a no-op.
	app.activeClientID = 1
	app.HandleEvent(tcell.NewEventMouse(110, 35, tcell.Button1, tcell.ModNone))
	app.HandleEvent(tcell.NewEventMouse(110, 35, tcell.ButtonNone, tcell.ModNone))
	if app.modal != nil || app.dragSidebar || app.dragDivider != nil {
		t.Fatalf("margin click unexpectedly mutated state: modal=%v dragSidebar=%v dragDivider=%v", app.modal, app.dragSidebar, app.dragDivider)
	}

	// 4. Drag ownership isolation: Client 1 starts dragging sidebar divider, Client 2 mouse release cannot cancel it.
	divX := app.sidebarDivider.X
	divY := app.sidebarDivider.Y + 1
	app.activeClientID = 1
	app.HandleEvent(tcell.NewEventMouse(divX, divY, tcell.Button1, tcell.ModNone))
	if !app.dragSidebar || app.dragClientID != 1 {
		t.Fatalf("expected client 1 to own sidebar drag, got drag=%v owner=%d", app.dragSidebar, app.dragClientID)
	}
	app.activeClientID = 2
	app.HandleEvent(tcell.NewEventMouse(5, divY, tcell.ButtonNone, tcell.ModNone))
	if !app.dragSidebar || app.dragClientID != 1 {
		t.Fatalf("client 2 must not cancel client 1's active drag")
	}
	app.activeClientID = 1
	app.HandleEvent(tcell.NewEventMouse(divX+4, divY, tcell.Button1, tcell.ModNone))
	app.HandleEvent(tcell.NewEventMouse(divX+4, divY, tcell.ButtonNone, tcell.ModNone))
	if app.dragSidebar || app.dragClientID != 0 {
		t.Fatalf("expected client 1 mouse release to end drag")
	}

	// 5. Resize Client B larger and recompute -> shared viewport grows cleanly.
	mtB.SetSize(vt.Coord{X: 110, Y: 32})
	scrB.Sync()
	app.mirror.recomputeSize()
	app.Draw()
	if w, h := app.screen.Size(); w != 110 || h != 32 {
		t.Fatalf("expected resized shared viewport 110x32, got %dx%d", w, h)
	}

	// 6. Wide CJK grapheme at viewW-1 must not bleed onto larger screen's border at x=viewW.
	app.mirror.Put(109, 5, "中", tcell.StyleDefault)
	if ch, _, _ := scrA.Get(110, 5); ch != "│" {
		t.Fatalf("expected wide grapheme at viewW-1 not to overwrite border at x=110, got %q", ch)
	}

	// 7. Remove Client B -> Client A expands to full 140x40 with no margin border and no 2 clients pill.
	app.mirror.remove(2)
	app.setAttachedClientCount(1)
	app.Draw()
	if w, h := app.screen.Size(); w != 140 || h != 40 {
		t.Fatalf("expected single remaining client viewport 140x40, got %dx%d", w, h)
	}
	topA := screenRegionText(scrA, 0, 0, 140, 1)
	if strings.Contains(topA, "clients") {
		t.Fatalf("did not expect multi-client pill with 1 client, got: %s", topA)
	}
	fullA := screenText(scrA)
	if strings.Contains(fullA, "(smallest)") {
		t.Fatalf("did not expect smallest-window margin caption after second client detached")
	}
}

func TestRunDaemonUnexpectedDisconnectKeepsOtherClientsAlive(t *testing.T) {
	if !daemon.Supported() {
		t.Skip("daemon unsupported on this platform")
	}
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("TCELL_NEGOTIATE", "disable")
	t.Setenv("TCELL_KEYBOARD_PROTOCOL", "legacy")

	var sockDir string
	if runtime.GOOS == "windows" {
		sockDir = t.TempDir()
	} else {
		var err error
		sockDir, err = os.MkdirTemp("/tmp", "dodo-dc-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	}

	root := t.TempDir()
	cfgPath := filepath.Join(root, "config.json")
	sockPath := daemon.DaemonEndpoint(sockDir, cfgPath, "dc000001")
	metaPath := filepath.Join(sockDir, "dc000001.json")

	cfg := config.Default()
	var appPtr atomic.Pointer[App]
	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        root,
		Config:      cfg,
		SkipTermPTY: true,
		OnChange: func() {
			if a := appPtr.Load(); a != nil {
				a.Notify()
			}
		},
	})
	defer mgr.Close()

	srv, err := daemon.NewServer("dc000001", sockPath, metaPath, cfgPath, "0.2.0-test", root)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	app := New(AppOptions{
		Manager:  mgr,
		Config:   cfg,
		Daemon:   srv,
		Headless: true,
		Version:  "0.2.0-test",
	})
	appPtr.Store(app)
	srv.Start(0)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runDone := make(chan error, 1)
	go func() {
		runDone <- app.RunDaemon(ctx)
	}()

	ttyA := newTestRemoteClientTty(130, 36)
	doneA := make(chan error, 1)
	go func() {
		_, err := daemon.Attach(sockPath, root, "", ttyA)
		doneA <- err
	}()
	ttyB := newTestRemoteClientTty(90, 26)
	doneB := make(chan error, 1)
	go func() {
		_, err := daemon.Attach(sockPath, root, "", ttyB)
		doneB <- err
	}()

	waitUntil(t, 3*time.Second, "both clients attached", func() bool {
		resp, err := daemon.Ping(sockPath, 300*time.Millisecond)
		return err == nil && resp.AttachedClients == 2
	})

	// Arm Ctrl+Space on Client B right before abrupt disconnect to ensure no stale prefix lingers.
	ttyB.inCh <- []byte{0x00}
	waitUntil(t, 2*time.Second, "client B prefix armed before disconnect", func() bool {
		ch := make(chan bool, 1)
		app.Post(func() { ch <- app.activePrefix() == "ctrl+space" })
		return <-ch
	})

	// Simulate abrupt terminal window close on Client B (local TTY returns EOF).
	_ = ttyB.Close()
	select {
	case <-doneB:
	case <-time.After(3 * time.Second):
		t.Fatal("client B did not exit after local TTY closed")
	}

	// Client A must remain attached, clear any lingering prefix, and reclaim full 130x36 viewport.
	waitUntil(t, 3*time.Second, "client A remains attached, prefix cleared, and expands to 130x36", func() bool {
		resp, err := daemon.Ping(sockPath, 300*time.Millisecond)
		if err != nil || !resp.Attached || resp.AttachedClients != 1 {
			return false
		}
		ch := make(chan bool, 1)
		app.Post(func() {
			if app.screen == nil {
				ch <- false
				return
			}
			w, h := app.screen.Size()
			ch <- w == 130 && h == 36 && app.activePrefix() == ""
		})
		return <-ch
	})

	// Typing 'q' on Client A must insert into composer rather than detaching.
	ttyA.inCh <- []byte("q")
	waitUntil(t, 2*time.Second, "client A 'q' enters composer after B disconnected with prefix armed", func() bool {
		ch := make(chan bool, 1)
		app.Post(func() {
			ws := app.mgr.ActiveWorkspace()
			if app.mirror == nil || len(app.mirror.clients) != 1 || ws == nil {
				ch <- false
				return
			}
			ch <- string(app.agentView(ws.ActivePaneID).input) == "q"
		})
		return <-ch
	})
	select {
	case err := <-doneA:
		t.Fatalf("client A should remain connected after client B abruptly disconnected, got err=%v", err)
	default:
	}

	cancel()
	select {
	case <-doneA:
	case <-time.After(3 * time.Second):
		t.Fatal("client A did not exit after context cancel")
	}
	select {
	case <-runDone:
	case <-time.After(3 * time.Second):
		t.Fatal("RunDaemon did not exit after context cancel")
	}
}
