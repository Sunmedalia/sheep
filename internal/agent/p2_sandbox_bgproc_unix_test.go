//go:build unix

package agent

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestRunHostCommandNonInteractiveAndSetsid(t *testing.T) {
	root := t.TempDir()
	h := NewLocalHostEnv(root, false, true)
	res, err := h.RunHostCommand(context.Background(), CommandRequest{
		Command: `printf "gtp=%s pager=%s ci=%s\n" "$GIT_TERMINAL_PROMPT" "$PAGER" "$CI"`,
		CWD:     root,
		Timeout: 10 * time.Second,
	}, nil)
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("RunHostCommand failed: err=%v code=%d out=%q", err, res.ExitCode, res.Output)
	}
	if !strings.Contains(res.Output, "gtp=0 pager=cat ci=true") {
		t.Fatalf("missing non-interactive defaults: %q", res.Output)
	}

	// ExtraEnv overrides default values when explicitly provided.
	h.ExtraEnv = []string{"CI=false"}
	res2, err := h.RunHostCommand(context.Background(), CommandRequest{
		Command: `printf "ci=%s\n" "$CI"`,
		CWD:     root,
		Timeout: 10 * time.Second,
	}, nil)
	if err != nil || !strings.Contains(res2.Output, "ci=false") {
		t.Fatalf("expected ExtraEnv override CI=false, got err=%v out=%q", err, res2.Output)
	}
}

func TestBackgroundProcessManagerCloseAllReapsChildren(t *testing.T) {
	root := t.TempDir()
	scratch := t.TempDir()
	pidFile := filepath.Join(root, "child.pid")
	h := NewLocalHostEnv(root, false, true)
	mgr := NewBackgroundProcessManager(h, scratch)

	info, err := mgr.Start(context.Background(), CommandRequest{
		Command: `sleep 60 & echo $! > "` + pidFile + `"; wait`,
		CWD:     root,
	})
	if err != nil || !info.Running {
		t.Fatalf("expected running background process, got info=%+v err=%v", info, err)
	}

	// Wait briefly for child.pid to be written.
	var childPID int
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if raw, rerr := os.ReadFile(pidFile); rerr == nil {
			if n, perr := strconv.Atoi(strings.TrimSpace(string(raw))); perr == nil && n > 0 {
				childPID = n
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if childPID <= 0 {
		mgr.CloseAll()
		t.Fatal("background shell never wrote child.pid")
	}

	mgr.CloseAll()

	// Verify the grandchild sleep process was reaped along with the process group.
	reapDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(reapDeadline) {
		if err := syscall.Kill(childPID, 0); err != nil {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("grandchild pid %d survived CloseAll()", childPID)
}
