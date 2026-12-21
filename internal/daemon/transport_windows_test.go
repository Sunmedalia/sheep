//go:build windows

package daemon

import (
	"context"
	"io"
	"net"
	"sync"
	"testing"
	"time"
)

func TestWindowsNamedPipeConcurrentRWDeadlinesAndClose(t *testing.T) {
	id, err := GenerateID()
	if err != nil {
		t.Fatal(err)
	}
	endpoint := DaemonEndpoint(t.TempDir(), t.Name(), id)
	ln, err := ListenDaemon(endpoint)
	if err != nil {
		t.Fatalf("ListenDaemon failed: %v", err)
	}
	defer ln.Close()

	srvConnCh := make(chan net.Conn, 1)
	go func() {
		c, aerr := ln.Accept()
		if aerr == nil {
			srvConnCh <- c
		}
	}()

	cli, err := DialDaemonContext(context.Background(), endpoint, 2*time.Second)
	if err != nil {
		t.Fatalf("DialDaemonContext failed: %v", err)
	}
	defer cli.Close()

	srv := <-srvConnCh
	defer srv.Close()

	// 1. Read deadline expiry must unblock cleanly with a timeout error.
	_ = cli.SetReadDeadline(time.Now().Add(40 * time.Millisecond))
	buf := make([]byte, 32)
	_, rerr := cli.Read(buf)
	if rerr == nil {
		t.Fatal("expected read deadline timeout")
	}
	if ne, ok := rerr.(net.Error); !ok || !ne.Timeout() {
		t.Fatalf("expected timeout net.Error, got %T %v", rerr, rerr)
	}
	_ = cli.SetReadDeadline(time.Time{})

	// 2. Concurrent bidirectional ping-pong over the same pipe connection.
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 64; i++ {
			if _, err := srv.Write([]byte("ping")); err != nil {
				t.Errorf("srv write %d: %v", i, err)
				return
			}
			got := make([]byte, 4)
			if _, err := io.ReadFull(srv, got); err != nil {
				t.Errorf("srv read %d: %v", i, err)
				return
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 64; i++ {
			got := make([]byte, 4)
			if _, err := io.ReadFull(cli, got); err != nil {
				t.Errorf("cli read %d: %v", i, err)
				return
			}
			if _, err := cli.Write([]byte("pong")); err != nil {
				t.Errorf("cli write %d: %v", i, err)
				return
			}
		}
	}()
	wg.Wait()

	// 3. Closing connection while a Read is blocked must unblock cleanly without handle reuse race.
	readDone := make(chan error, 1)
	go func() {
		b := make([]byte, 16)
		_, e := cli.Read(b)
		readDone <- e
	}()
	time.Sleep(25 * time.Millisecond)
	_ = cli.Close()
	select {
	case err := <-readDone:
		if err == nil {
			t.Fatal("expected error when closing conn during blocked Read")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("blocked Read did not unblock after Close()")
	}
}
