package main

import (
	"bytes"
	"io"
	"net"
	"testing"
	"time"
)

type closeWriteNetConn struct {
	net.Conn
	closeWriteCh chan struct{}
}

func (c *closeWriteNetConn) CloseWrite() error {
	select {
	case <-c.closeWriteCh:
	default:
		close(c.closeWriteCh)
	}
	return nil
}

func TestBridgeStdioToConnReturnsWhenDaemonClosesWhileStdinBlocks(t *testing.T) {
	clientConn, serverConn := net.Pipe()
	defer clientConn.Close()
	defer serverConn.Close()

	// Stdin stays open and blocked in Read().
	stdinR, stdinW := io.Pipe()
	defer stdinW.Close()
	defer stdinR.Close()

	var stdout bytes.Buffer
	done := make(chan error, 1)
	go func() {
		done <- bridgeStdioToConn(stdinR, &stdout, clientConn)
	}()

	// Daemon writes payload and closes its connection.
	if _, err := serverConn.Write([]byte("welcome-frame")); err != nil {
		t.Fatalf("server write: %v", err)
	}
	_ = serverConn.Close()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("bridgeStdioToConn returned error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("bridgeStdioToConn deadlocked waiting on open stdin after daemon closed conn")
	}
	if stdout.String() != "welcome-frame" {
		t.Fatalf("unexpected stdout: %q", stdout.String())
	}
}

func TestBridgeStdioToConnDrainsResponseAfterStdinHalfClose(t *testing.T) {
	rawClient, serverConn := net.Pipe()
	defer rawClient.Close()
	defer serverConn.Close()

	cwConn := &closeWriteNetConn{
		Conn:         rawClient,
		closeWriteCh: make(chan struct{}),
	}

	var stdout bytes.Buffer
	done := make(chan error, 1)
	go func() {
		// Stdin sends request then immediately hits EOF (half-close).
		done <- bridgeStdioToConn(bytes.NewBufferString("hello-frame"), &stdout, cwConn)
	}()

	buf := make([]byte, 32)
	n, err := serverConn.Read(buf)
	if err != nil {
		t.Fatalf("server read: %v", err)
	}
	if string(buf[:n]) != "hello-frame" {
		t.Fatalf("unexpected request: %q", string(buf[:n]))
	}
	// Wait until bridge propagates CloseWrite after stdin EOF, then send a delayed response.
	select {
	case <-cwConn.closeWriteCh:
	case <-time.After(2 * time.Second):
		t.Fatal("expected CloseWrite to be invoked on stdin EOF")
	}
	time.Sleep(40 * time.Millisecond)
	if _, err := serverConn.Write([]byte("delayed-response")); err != nil {
		t.Fatalf("server write delayed response: %v", err)
	}
	_ = serverConn.Close()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("bridgeStdioToConn returned error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("bridgeStdioToConn hung after server closed")
	}
	if stdout.String() != "delayed-response" {
		t.Fatalf("response truncated after stdin half-close: got %q", stdout.String())
	}
}
