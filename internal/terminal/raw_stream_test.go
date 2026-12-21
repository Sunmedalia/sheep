package terminal

import (
	"bytes"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRawStreamRingWrapAndContinuity(t *testing.T) {
	sess := NewPipeSession(io.Discard, 80, 24, nil)
	defer sess.Close()

	// Write more than defaultRawRingBytes to force circular wrap-around.
	part1 := bytes.Repeat([]byte("A"), defaultRawRingBytes-10)
	part2 := []byte("0123456789HELLO_TAIL")
	sess.Feed(part1)
	sess.Feed(part2)

	snap, ch, unsub := sess.SubscribeRawOutput()
	defer unsub()

	if len(snap) != defaultRawRingBytes {
		t.Fatalf("expected snapshot length %d, got %d", defaultRawRingBytes, len(snap))
	}
	if !bytes.HasSuffix(snap, part2) {
		t.Fatalf("expected snapshot to end with %q, got %q", part2, snap[len(snap)-len(part2):])
	}
	// Earlier bytes must still be 'A' after wrap.
	if !bytes.HasPrefix(snap, []byte("AAAA")) {
		t.Fatalf("expected wrapped prefix 'AAAA', got %q", snap[:4])
	}

	live := []byte("LIVE_CHUNK")
	sess.Feed(live)
	select {
	case got := <-ch:
		if !bytes.Equal(got, live) {
			t.Fatalf("expected live chunk %q, got %q", live, got)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for live chunk")
	}
}

func TestRawStreamSlowConsumerDoesNotBlockFeed(t *testing.T) {
	sess := NewPipeSession(io.Discard, 80, 24, nil)
	defer sess.Close()

	_, ch, unsub := sess.SubscribeRawOutput()
	defer unsub()

	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 200; i++ {
			sess.Feed([]byte("burst-line\r\n"))
		}
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Feed blocked on slow raw stream subscriber")
	}

	// Drain remaining buffered chunks cleanly.
	drained := 0
	for {
		select {
		case <-ch:
			drained++
		default:
			if drained == 0 {
				t.Fatal("expected at least one buffered chunk")
			}
			return
		}
	}
}

func TestRawStreamCloseAndWriteRawInput(t *testing.T) {
	var mu sync.Mutex
	var written bytes.Buffer
	pr, pw := io.Pipe()
	go func() {
		buf := make([]byte, 256)
		for {
			n, err := pr.Read(buf)
			if n > 0 {
				mu.Lock()
				written.Write(buf[:n])
				mu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()

	sess := NewPipeSession(pw, 80, 24, nil)
	_, ch, unsub := sess.SubscribeRawOutput()
	defer unsub()

	if err := sess.WriteRawInput([]byte("echo hi\r")); err != nil {
		t.Fatalf("WriteRawInput failed: %v", err)
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		got := written.String()
		mu.Unlock()
		if strings.Contains(got, "echo hi\r") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	got := written.String()
	mu.Unlock()
	if !strings.Contains(got, "echo hi\r") {
		t.Fatalf("expected written input to contain echo hi\\r, got %q", got)
	}

	// Close session and confirm subscriber channel closes promptly.
	<-sess.CloseAsync()
	_ = pw.Close()
	select {
	case _, ok := <-ch:
		if ok {
			// Drain any residual data then check closed.
			for range ch {
			}
		}
	case <-time.After(time.Second):
		t.Fatal("expected raw subscriber channel to close on session close")
	}

	// Calling unsub twice must be safe.
	unsub()
	unsub()
}
