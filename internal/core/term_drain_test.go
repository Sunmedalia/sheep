package core

import (
	"bytes"
	"context"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dodo/internal/config"
	"dodo/internal/daemon"
	"dodo/internal/inbox"
	"dodo/internal/terminal"
	"dodo/internal/workspace"
)

type pipeTermBackend struct {
	pr      *io.PipeReader
	pw      *io.PipeWriter
	closeCh chan struct{}
	once    sync.Once
}

func newPipeTermBackend(initialPayload []byte) *pipeTermBackend {
	pr, pw := io.Pipe()
	b := &pipeTermBackend{
		pr:      pr,
		pw:      pw,
		closeCh: make(chan struct{}),
	}
	if len(initialPayload) > 0 {
		go func() {
			_, _ = pw.Write(initialPayload)
		}()
	}
	return b
}

func (b *pipeTermBackend) Read(p []byte) (int, error)  { return b.pr.Read(p) }
func (b *pipeTermBackend) Write(p []byte) (int, error) { return len(p), nil }
func (b *pipeTermBackend) Resize(w, h int) error       { return nil }
func (b *pipeTermBackend) Wait() error {
	<-b.closeCh
	return nil
}
func (b *pipeTermBackend) Close() error {
	b.once.Do(func() {
		close(b.closeCh)
		_ = b.pw.Close()
		_ = b.pr.Close()
	})
	return nil
}
func (b *pipeTermBackend) Inspect(shell, title string) (terminal.Inspection, bool) {
	return terminal.Inspection{}, false
}

type mockTermWSBackend struct {
	*workspace.LocalBackend
	mu       sync.Mutex
	backends []*pipeTermBackend
	initial  []byte
}

func (m *mockTermWSBackend) StartTerminalWithOptions(_ context.Context, opts terminal.StartOptions) (*terminal.Session, error) {
	tb := newPipeTermBackend(m.initial)
	m.mu.Lock()
	m.backends = append(m.backends, tb)
	m.mu.Unlock()
	return terminal.StartBackendWithOptions(tb, opts)
}

func (m *mockTermWSBackend) lastBackend() *pipeTermBackend {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.backends) == 0 {
		return nil
	}
	return m.backends[len(m.backends)-1]
}

func TestStartupFirstByteNotLostAndBoundedBackpressureDrain(t *testing.T) {
	dir := t.TempDir()
	firstPacket := []byte("HELLO_FIRST_PACKET_12345\r\n")
	wsBackend := &mockTermWSBackend{
		LocalBackend: workspace.NewLocalBackend(),
		initial:      firstPacket,
	}

	var onTermCalls atomic.Int64
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:    dir,
		Config:  config.Default(),
		Backend: wsBackend,
		OnTermOutput: func() {
			onTermCalls.Add(1)
		},
	})
	defer mgr.Close()

	// Background drain consumes terminal output in bounded slices.
	p := mgr.FocusKind(PaneTerminal)
	if p == nil {
		t.Fatal("expected terminal pane")
	}
	tab := p.ActiveTerminal()
	if tab == nil || tab.Session == nil {
		t.Fatal("expected live terminal session")
	}

	// In GUI-only mode the background drain worker consumes output continuously
	// in bounded TermDrainBudgetBytes slices, so the first packet may already be
	// drained into VT before this check runs. Poll until it appears, draining
	// any still-pending bytes inline with the same bounded budget.
	deadline := time.Now().Add(2 * time.Second)
	firstSeen := false
	var lastText string
	for time.Now().Before(deadline) {
		tab.VTMu.Lock()
		if tab.Session.HasPendingOutput() {
			n, _ := tab.DrainOutputLocked(TermDrainBudgetBytes)
			if n > TermDrainBudgetBytes {
				tab.VTMu.Unlock()
				t.Fatalf("drain exceeded budget: got %d > %d", n, TermDrainBudgetBytes)
			}
		}
		cap1 := tab.Session.CaptureScreen(terminal.CaptureOptions{})
		tab.VTMu.Unlock()
		lastText = cap1.Text
		if strings.Contains(cap1.Text, "HELLO_FIRST_PACKET_12345") {
			firstSeen = true
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !firstSeen {
		t.Fatalf("first packet lost: text=%q", lastText)
	}

	// Saturate beyond the 512 KiB backpressure limit (~650 KiB) in a background writer
	// and verify 64 KiB bounded drains unblock the writer cleanly and preserve tail marker.
	tb := wsBackend.lastBackend()
	line := bytes.Repeat([]byte("A"), 96)
	line = append(line, '\r', '\n')
	payload := bytes.Repeat(line, 6800) // ~666 KiB > 512 KiB high-water mark
	payload = append(payload, []byte("END_MARKER_700KB\r\n")...)

	writeDone := make(chan error, 1)
	go func() {
		_, err := tb.pw.Write(payload)
		writeDone <- err
	}()

	writeTimer := time.NewTimer(10 * time.Second)
	defer writeTimer.Stop()
	writerFinished := false
	totalDrained := 0
	for !writerFinished {
		tab.VTMu.Lock()
		got, _ := tab.DrainOutputLocked(TermDrainBudgetBytes)
		tab.VTMu.Unlock()
		if got > TermDrainBudgetBytes {
			t.Fatalf("drain exceeded budget: got %d > %d", got, TermDrainBudgetBytes)
		}
		totalDrained += got

		select {
		case err := <-writeDone:
			if err != nil {
				t.Fatalf("writer failed: %v", err)
			}
			writerFinished = true
		case <-writeTimer.C:
			t.Fatalf("backpressured writer did not unblock after inline draining %d/%d bytes", totalDrained, len(payload))
		default:
			if got == 0 {
				time.Sleep(5 * time.Millisecond)
			}
		}
	}

	tailSeen := false
	tailDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(tailDeadline) {
		tab.VTMu.Lock()
		if tab.Session.HasPendingOutput() {
			got, _ := tab.DrainOutputLocked(TermDrainBudgetBytes)
			if got > TermDrainBudgetBytes {
				tab.VTMu.Unlock()
				t.Fatalf("drain exceeded budget: got %d > %d", got, TermDrainBudgetBytes)
			}
		}
		cap2 := tab.Session.CaptureScreen(terminal.CaptureOptions{ScrollbackLines: 100})
		tab.VTMu.Unlock()
		lastText = cap2.Text
		if strings.Contains(cap2.Text, "END_MARKER_700KB") {
			tailSeen = true
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !tailSeen {
		t.Fatalf("expected tail marker after bounded drain, got %q", lastText)
	}
}

func TestBackgroundHiddenTabConsumesVTWithoutTriggeringForegroundNotify(t *testing.T) {
	dir := t.TempDir()
	wsBackend := &mockTermWSBackend{
		LocalBackend: workspace.NewLocalBackend(),
	}

	var onChangeCalls atomic.Int64
	var onTermCalls atomic.Int64
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:    dir,
		Config:  config.Default(),
		Backend: wsBackend,
		OnChange: func() {
			onChangeCalls.Add(1)
		},
		OnTermOutput: func() {
			onTermCalls.Add(1)
		},
	})
	defer mgr.Close()

	p := mgr.FocusKind(PaneTerminal)
	if p == nil {
		t.Fatal("expected terminal pane")
	}
	tab := p.ActiveTerminal()
	tb := wsBackend.lastBackend()

	// Hide the terminal pane so it stays alive in background.
	if err := mgr.HidePane(p.ID); err != nil {
		t.Fatalf("HidePane failed: %v", err)
	}

	// Wait for initial async workspace setup (e.g. Files tree warmup) so any
	// subsequent OnChange can only come from the hidden terminal output below.
	mgr.bgWG.Wait()

	// Reset counters after structural HidePane change.
	onChangeCalls.Store(0)
	onTermCalls.Store(0)

	// Emit output into the hidden terminal.
	if _, err := tb.pw.Write([]byte("HIDDEN_BG_OUTPUT_OK\r\n")); err != nil {
		t.Fatalf("write failed: %v", err)
	}

	// Background drain loop must consume into VT so FeedSeq advances & capture sees it.
	deadline := time.Now().Add(2 * time.Second)
	seen := false
	for time.Now().Before(deadline) {
		tab.VTMu.Lock()
		cap := tab.Session.CaptureScreen(terminal.CaptureOptions{})
		tab.VTMu.Unlock()
		if strings.Contains(cap.Text, "HIDDEN_BG_OUTPUT_OK") {
			seen = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !seen {
		t.Fatal("background drain loop did not consume hidden terminal output into VT")
	}

	if got := onTermCalls.Load(); got != 0 {
		t.Fatalf("hidden terminal must not trigger foreground OnTermOutput, got %d", got)
	}
	if got := onChangeCalls.Load(); got != 0 {
		t.Fatalf("hidden terminal must not trigger foreground OnChange, got %d", got)
	}
}

func TestOSCNotificationDuringConcurrentSnapshotAndWritersDoesNotDeadlock(t *testing.T) {
	dir := t.TempDir()
	wsBackend := &mockTermWSBackend{
		LocalBackend: workspace.NewLocalBackend(),
	}
	cfg := config.Default()
	tBool := true
	cfg.TerminalNotificationsInbox = &tBool

	mgr := NewWorkspaceManager(ManagerOptions{
		Root:    dir,
		Config:  cfg,
		Backend: wsBackend,
	})
	defer mgr.Close()

	p := mgr.FocusKind(PaneTerminal)
	if p == nil {
		t.Fatal("expected terminal pane")
	}
	tb := wsBackend.lastBackend()

	done := make(chan struct{})
	var wg sync.WaitGroup

	// Writer hammering m.mu.Lock() to provoke RWMutex writer-priority deadlock
	// if VT.Write callbacks ever recursively acquire m.mu.RLock().
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 80; i++ {
			mgr.SetWorkspaceBranch(1, "main")
			time.Sleep(time.Millisecond)
		}
	}()

	// Concurrent snapshot/list/capture callers while OSC 9/99/777 bursts arrive.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 40; i++ {
			_ = mgr.DumpWorkbenchSnapshot(nil)
			_ = mgr.muxList(daemon.MuxListRequest{})
			_, _ = mgr.muxCapture(daemon.MuxCaptureRequest{Target: "term"})
		}
	}()

	// Emit OSC 9, 99, 777 notifications into the PTY stream.
	wg.Add(1)
	go func() {
		defer wg.Done()
		burst := []byte("\x1b]9;Build complete\x07\x1b]777;notify;Tests;All passed\x07\x1b]99;i=1:p=title;Deploy\x1b\\\x1b]99;i=1:p=body;Live\x1b\\")
		for i := 0; i < 20; i++ {
			if _, err := tb.pw.Write(burst); err != nil {
				return
			}
			time.Sleep(2 * time.Millisecond)
		}
	}()

	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("deadlock detected during concurrent OSC notifications, snapshots, and writers")
	}

	// Verify notifications actually arrived asynchronously in Inbox.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mgr.DrainAllTerminals(DefaultTerminalDrainBytes)
		msgs := mgr.ListInbox(inbox.Filter{Limit: 10})
		if len(msgs) > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("expected OSC notifications to be posted asynchronously to Inbox")
}

func TestVisibleToHiddenTransitionWithPendingOutputDoesNotStall(t *testing.T) {
	dir := t.TempDir()
	wsBackend := &mockTermWSBackend{
		LocalBackend: workspace.NewLocalBackend(),
	}
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:    dir,
		Config:  config.Default(),
		Backend: wsBackend,
	})
	defer mgr.Close()

	p := mgr.FocusKind(PaneTerminal)
	if p == nil {
		t.Fatal("expected terminal pane")
	}
	tab := p.ActiveTerminal()
	tb := wsBackend.lastBackend()

	// In GUI-only mode the background drainer continuously consumes PTY output
	// for every tab (no TUI visibility gate). Verify output written before
	// hiding is drained promptly into the VT screen.
	if _, err := tb.pw.Write([]byte("VISIBLE_BEFORE_HIDE\r\n")); err != nil {
		t.Fatalf("write failed: %v", err)
	}
	beforeSeen := false
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		tab.VTMu.Lock()
		cap := tab.Session.CaptureScreen(terminal.CaptureOptions{ScrollbackLines: 20})
		tab.VTMu.Unlock()
		if strings.Contains(cap.Text, "VISIBLE_BEFORE_HIDE") {
			beforeSeen = true
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !beforeSeen {
		t.Fatal("expected background drain to deliver VISIBLE_BEFORE_HIDE before hiding pane")
	}

	// Hide pane WITHOUT draining it first; then blast >600 KiB (>512 KiB buffer).
	if err := mgr.HidePane(p.ID); err != nil {
		t.Fatalf("HidePane failed: %v", err)
	}
	line := append(bytes.Repeat([]byte("Z"), 96), '\r', '\n')
	payload := bytes.Repeat(line, 6400)
	payload = append(payload, []byte("AFTER_HIDE_MARKER\r\n")...)

	writeDone := make(chan error, 1)
	go func() {
		_, err := tb.pw.Write(payload)
		writeDone <- err
	}()

	select {
	case err := <-writeDone:
		if err != nil {
			t.Fatalf("writer error: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("hidden terminal stalled at 512 KiB backpressure after visible->hidden transition")
	}

	seen := false
	endDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(endDeadline) {
		tab.VTMu.Lock()
		cap := tab.Session.CaptureScreen(terminal.CaptureOptions{ScrollbackLines: 50})
		tab.VTMu.Unlock()
		if strings.Contains(cap.Text, "AFTER_HIDE_MARKER") {
			seen = true
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !seen {
		t.Fatal("background drain did not deliver AFTER_HIDE_MARKER")
	}
}
