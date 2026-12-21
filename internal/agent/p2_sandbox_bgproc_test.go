package agent

import (
	"context"
	"testing"
	"time"
)

func TestBackgroundProcessStartConcurrentClose(t *testing.T) {
	root := t.TempDir()
	mgr := NewBackgroundProcessManager(NewLocalHostEnv(root, false, true), t.TempDir())
	defer mgr.CloseAll()
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		_, _ = mgr.Start(context.Background(), CommandRequest{Command: "sleep 30", CWD: root})
	}()
	deadline := time.Now().Add(2 * time.Second)
	for {
		mgr.mu.Lock()
		launched := mgr.seq > 0
		mgr.mu.Unlock()
		if launched {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("process did not start")
		}
		time.Sleep(time.Millisecond)
	}
	mgr.CloseAll()
	<-finished
	entry, err := mgr.get("bg-1")
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-entry.done:
		if entry.cmd.ProcessState == nil {
			t.Fatal("child was not waited on")
		}
	case <-time.After(time.Second):
		t.Fatal("waiter did not finish")
	}
}
