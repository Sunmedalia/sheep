package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"dodo/internal/acp"
	"dodo/internal/agent"
)

func TestP0GrepIgnoreCaseDedupAndTruncationNotice(t *testing.T) {
	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "sample.txt"), []byte("hello foobar world\nalpha alpha alpha\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	host := agent.NewLocalHostEnv(ws, false, true)
	ec := &ExecContext{Host: host, Mode: "auto"}

	// 1. ignore_case=true with UPPERCASE pattern must match lowercase text (dir & single-file).
	for _, pathArg := range []string{"", "sample.txt"} {
		raw, _ := json.Marshal(map[string]any{
			"pattern":     "FOOBAR",
			"path":        pathArg,
			"ignore_case": true,
			"output_mode": "content",
		})
		out := (GrepTool{}).Execute(context.Background(), ec, raw)
		if out.IsError || !strings.Contains(out.Text, "hello foobar world") {
			t.Fatalf("ignore_case=true (path=%q) failed to match lowercase text: %+v", pathArg, out)
		}
	}

	// 2. Multiple submatches on the same line must be deduplicated in content mode.
	rawDedup, _ := json.Marshal(map[string]any{
		"pattern":     "alpha",
		"output_mode": "content",
	})
	dedupOut := (GrepTool{}).Execute(context.Background(), ec, rawDedup)
	if dedupOut.IsError {
		t.Fatalf("dedup Grep failed: %+v", dedupOut)
	}
	if cnt := strings.Count(dedupOut.Text, "sample.txt:2:"); cnt != 1 {
		t.Fatalf("expected line with 3 submatches printed once, got %d:\n%s", cnt, dedupOut.Text)
	}

	// 3. Global search.Limit (2000) truncation must surface an explicit warning in
	// content mode, while files_with_matches uses per-file fast-path without being
	// starved by a single high-hit file.
	truncWS := t.TempDir()
	if err := os.WriteFile(filepath.Join(truncWS, "many.txt"), []byte(strings.Repeat("NEEDLE_TRUNC\n", 2100)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(truncWS, "zzz_other.txt"), []byte("NEEDLE_TRUNC\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	truncEC := &ExecContext{Host: agent.NewLocalHostEnv(truncWS, false, true), Mode: "auto"}
	rawFiles, _ := json.Marshal(map[string]any{
		"pattern":     "NEEDLE_TRUNC",
		"output_mode": "files_with_matches",
	})
	filesOut := (GrepTool{}).Execute(context.Background(), truncEC, rawFiles)
	if filesOut.IsError || !strings.Contains(filesOut.Text, "many.txt") || !strings.Contains(filesOut.Text, "zzz_other.txt") {
		t.Fatalf("expected files_with_matches to return both files without single-file truncation, got:\n%s", filesOut.Text)
	}
	rawTrunc, _ := json.Marshal(map[string]any{
		"pattern":     "NEEDLE_TRUNC",
		"output_mode": "content",
		"head_limit":  5000,
	})
	truncOut := (GrepTool{}).Execute(context.Background(), truncEC, rawTrunc)
	if truncOut.IsError || !strings.Contains(truncOut.Text, "truncated") {
		t.Fatalf("expected explicit truncation notice when hitting search.Limit in content mode, got:\n%s", truncOut.Text)
	}
}

func TestP0BashSensitiveFilePolicyAndSignalCrashOutput(t *testing.T) {
	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, ".env"), []byte("API_SECRET=super_secret_val\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "main.go"), []byte("// mentions .env\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	host := agent.NewLocalHostEnv(ws, false, false)
	prompts := 0
	var lastReq acp.RequestPermissionParams
	host.PermissionFn = func(_ context.Context, req acp.RequestPermissionParams) (acp.RequestPermissionResult, error) {
		prompts++
		lastReq = req
		return acp.SelectedPermissionResult("reject_once"), nil
	}

	// 1. SensitiveFilePolicy="block" blocks `cat .env` without prompting or executing.
	blockEC := &ExecContext{Host: host, Mode: "auto", SensitiveFilePolicy: "block"}
	blkOut := (BashTool{}).Execute(context.Background(), blockEC, json.RawMessage(`{"command":"cat .env"}`))
	if !blkOut.IsError || prompts != 0 || strings.Contains(blkOut.Text, "super_secret_val") {
		t.Fatalf("expected cat .env hard-blocked under block policy: out=%+v prompts=%d", blkOut, prompts)
	}

	// 2. SensitiveFilePolicy="confirm" prompts (without allow_always) instead of silent RiskLow.
	confEC := &ExecContext{Host: host, Mode: "auto", SensitiveFilePolicy: "confirm"}
	confOut := (BashTool{}).Execute(context.Background(), confEC, json.RawMessage(`{"command":"cat .env"}`))
	if !confOut.IsError || prompts != 1 {
		t.Fatalf("expected cat .env to prompt under confirm policy: out=%+v prompts=%d", confOut, prompts)
	}
	for _, opt := range lastReq.Options {
		if opt.Kind == acp.PermissionAllowAlways {
			t.Fatalf("sensitive file Bash prompt must not offer allow_always: %+v", lastReq.Options)
		}
	}

	// 3. Searching for '.env' as a grep pattern in main.go must NOT trigger sensitive file block.
	if runtime.GOOS != "windows" {
		grepOut := (BashTool{}).Execute(context.Background(), blockEC, json.RawMessage(`{"command":"grep '.env' main.go"}`))
		if grepOut.IsError || !strings.Contains(grepOut.Text, "mentions .env") {
			t.Fatalf("expected grep pattern '.env' in main.go allowed: %+v", grepOut)
		}

		// 4. Signal crash preserves output and reports signal instead of "Command failed to start".
		autoHost := agent.NewLocalHostEnv(ws, false, true)
		sigEC := &ExecContext{Host: autoHost, Mode: "auto"}
		sigOut := (BashTool{}).Execute(context.Background(), sigEC, json.RawMessage(`{"command":"echo CRASH_STACK_TRACE; kill -ABRT $$"}`))
		if !sigOut.IsError {
			t.Fatalf("expected signal crash IsError=true: %+v", sigOut)
		}
		if strings.Contains(sigOut.Text, "Command failed to start") {
			t.Fatalf("signal crash must not claim Command failed to start:\n%s", sigOut.Text)
		}
		if !strings.Contains(sigOut.Text, "CRASH_STACK_TRACE") || !strings.Contains(sigOut.Text, "terminated by signal") {
			t.Fatalf("signal crash must preserve output and signal name:\n%s", sigOut.Text)
		}
	}
}
