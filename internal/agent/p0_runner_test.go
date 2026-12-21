package agent

import (
	"context"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestP0RunnerTimeoutWithBackgroundChildNotMaskedAsZero(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("posix shell semantics")
	}
	h := NewLocalHostEnv(t.TempDir(), false, true)
	res, err := h.RunHostCommand(context.Background(), CommandRequest{
		Command: "sleep 30 & sleep 30",
		Timeout: 300 * time.Millisecond,
	}, nil)
	if err != nil {
		t.Fatalf("unexpected start error: %v", err)
	}
	if !res.TimedOut || res.ExitCode != -1 {
		t.Fatalf("timed-out command with background child must report TimedOut=true and ExitCode=-1, got %+v", res)
	}
}

func TestP0RunnerSignalKillPreservesOutputAndReportsSignal(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("posix signal semantics")
	}
	h := NewLocalHostEnv(t.TempDir(), false, true)

	// 1. Direct signal death (SIGABRT) must NOT return a start error and MUST preserve stdout/stderr.
	res, err := h.RunHostCommand(context.Background(), CommandRequest{
		Command: "echo CRASH_TRACE_123; kill -ABRT $$",
		Timeout: 5 * time.Second,
	}, nil)
	if err != nil {
		t.Fatalf("signal-killed command must not return start error: %v", err)
	}
	if res.ExitCode != -1 || res.Signal == "" || !strings.Contains(res.Output, "CRASH_TRACE_123") {
		t.Fatalf("expected ExitCode=-1, Signal!='', preserved output; got %+v", res)
	}

	// 2. Signal death with lingering background child holding stdout open must NOT mask as ExitCode=0.
	res2, err := h.RunHostCommand(context.Background(), CommandRequest{
		Command: "sleep 30 & echo DYING_TRACE_456; kill -9 $$",
		Timeout: 5 * time.Second,
	}, nil)
	if err != nil {
		t.Fatalf("unexpected start error: %v", err)
	}
	if res2.ExitCode == 0 || res2.Signal == "" || !strings.Contains(res2.Output, "DYING_TRACE_456") {
		t.Fatalf("signal death with lingering child must not mask exit code as 0: %+v", res2)
	}
}
