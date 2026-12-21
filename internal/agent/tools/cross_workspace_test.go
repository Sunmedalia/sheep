package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dodo/internal/acp"
	"dodo/internal/agent"
)

func reviewFixtureDir(t *testing.T) string {
	t.Helper()
	// Approval fixtures must live outside the system temporary directory.
	cache, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(cache, 0700); err != nil {
		t.Fatal(err)
	}
	base, err := os.MkdirTemp(cache, "dodo-review-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	return base
}

func TestBypassModeCrossWorkspaceBashSkipsApproval(t *testing.T) {
	base := reviewFixtureDir(t)
	ws := filepath.Join(base, "ws")
	other := filepath.Join(base, "other")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	otherFile := filepath.Join(other, "hello.txt")
	if err := os.WriteFile(otherFile, []byte("from-other-workspace\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	host := agent.NewLocalHostEnv(ws, false, false)
	var seenReqs []acp.RequestPermissionParams
	decision := "reject_once"
	host.PermissionFn = func(_ context.Context, req acp.RequestPermissionParams) (acp.RequestPermissionResult, error) {
		seenReqs = append(seenReqs, req)
		return acp.SelectedPermissionResult(decision), nil
	}

	bypassEC := &ExecContext{
		Host:              host,
		Mode:              "bypass",
		BypassPermissions: true,
	}

	// 1. Inside-workspace command in bypass mode skips approval prompts.
	inOut := (BashTool{}).Execute(context.Background(), bypassEC, json.RawMessage(`{"command":"echo inside-ok && pwd"}`))
	if inOut.IsError || len(seenReqs) != 0 || !strings.Contains(inOut.Text, "inside-ok") {
		t.Fatalf("inside-workspace command in bypass mode should not prompt: out=%+v reqs=%d", inOut, len(seenReqs))
	}

	cmdOutside, _ := json.Marshal(map[string]any{"command": "cat " + otherFile})
	cwdPayload, _ := json.Marshal(map[string]any{"command": "cat hello.txt", "cwd": other})
	for _, payload := range [][]byte{cmdOutside, cwdPayload} {
		out := (BashTool{}).Execute(context.Background(), bypassEC, payload)
		if out.IsError || len(seenReqs) != 0 || !strings.Contains(out.Text, "from-other-workspace") {
			t.Fatalf("bypass must execute without review: %+v requests=%d", out, len(seenReqs))
		}
	}
	// Even with strict policies the background path must skip review.
	bypassEC.RequireCommandPermission = true
	bypassEC.SensitiveFilePolicy = "block"
	bypassEC.BgProcs = agent.NewBackgroundProcessManager(host, t.TempDir())
	defer bypassEC.BgProcs.CloseAll()
	bg, _ := json.Marshal(map[string]any{"command": "echo ok > .env", "cwd": other, "background": true})
	bgOut := (BashTool{}).Execute(context.Background(), bypassEC, bg)
	if bgOut.IsError || len(seenReqs) != 0 {
		t.Fatalf("unexpected background review: %+v requests=%d", bgOut, len(seenReqs))
	}
	if info := waitForBackgroundExit(t, bypassEC.BgProcs, bgOut); info.ExitCode != 0 {
		t.Fatalf("background write failed: %+v", info)
	}
	if data, err := os.ReadFile(filepath.Join(other, ".env")); err != nil || strings.TrimSpace(string(data)) != "ok" {
		t.Fatalf("background write: %q %v", data, err)
	}
	autoEC := &ExecContext{Host: host, Mode: "auto"}
	rejOut := (BashTool{}).Execute(context.Background(), autoEC, cmdOutside)
	if !rejOut.IsError || len(seenReqs) != 1 {
		t.Fatalf("auto must review external commands: %+v", rejOut)
	}
	// Verify cross-workspace prompt NEVER offers allow_always and marks cross_workspace=true.
	req := seenReqs[0]
	if !strings.HasPrefix(req.ToolCall.ToolCallID, "native-xws-") {
		t.Fatalf("expected native-xws- ToolCallID, got %q", req.ToolCall.ToolCallID)
	}
	for _, opt := range req.Options {
		if opt.Kind == acp.PermissionAllowAlways {
			t.Fatalf("cross-workspace command must never offer allow_always: %+v", req.Options)
		}
	}
	if !strings.Contains(string(req.ToolCall.RawInput), `"cross_workspace":true`) {
		t.Fatalf("expected cross_workspace=true in RawInput: %s", string(req.ToolCall.RawInput))
	}

	decision = "allow_once"
	okOut := (BashTool{}).Execute(context.Background(), autoEC, cmdOutside)
	if okOut.IsError || len(seenReqs) != 2 || !strings.Contains(okOut.Text, "from-other-workspace") {
		t.Fatalf("expected approved cross-workspace command to succeed: out=%+v reqs=%d", okOut, len(seenReqs))
	}

	autoCWDOut := (BashTool{}).Execute(context.Background(), autoEC, cwdPayload)
	if !autoCWDOut.IsError || len(seenReqs) != 2 {
		t.Fatalf("auto mode must deny outside cwd without prompting: out=%+v reqs=%d", autoCWDOut, len(seenReqs))
	}

	// 6. Headless AutoApprove without PermissionFn must NEVER silently auto-approve cross-workspace commands.
	headlessHost := agent.NewLocalHostEnv(ws, false, true)
	headlessEC := &ExecContext{Host: headlessHost, Mode: "auto"}
	hlOut := (BashTool{}).Execute(context.Background(), headlessEC, cmdOutside)
	if !hlOut.IsError || !strings.Contains(hlOut.Title, "rejected") {
		t.Fatalf("headless AutoApprove without PermissionFn must reject cross-workspace commands: %+v", hlOut)
	}

	// Neither external arguments nor an external cwd may widen the sandbox.
	var captured []agent.CommandRequest
	capHost := &captureCmdHost{LocalHostEnv: host, captured: &captured}
	sbEC := &ExecContext{Host: capHost, Mode: "bypass", BypassPermissions: true, SandboxCommands: true}
	autoSbEC := &ExecContext{Host: capHost, Mode: "auto", SandboxCommands: true}
	for _, tc := range []struct {
		ec         *ExecContext
		payload    json.RawMessage
		outsideCWD bool
	}{
		{sbEC, json.RawMessage(`{"command":"pwd"}`), false},
		{sbEC, cwdPayload, true},
		{sbEC, cmdOutside, false},
		{autoSbEC, cmdOutside, false},
	} {
		before := len(captured)
		out := (BashTool{}).Execute(context.Background(), tc.ec, tc.payload)
		if out.IsError || len(captured) != before+1 {
			t.Fatalf("sandboxed %s %s failed: %+v", tc.ec.Mode, tc.payload, out)
		}
		req := captured[before]
		if !req.Sandbox || req.AllowOutsideWorkspace != tc.outsideCWD || len(req.SandboxExtraWriteRoots) != 0 {
			t.Fatalf("unexpected sandbox permissions for %s %s: %+v", tc.ec.Mode, tc.payload, req)
		}
	}

	// 8. Relative symlink inside a workspace subdir with explicit cwd MUST trigger approval in auto mode.
	subDir := filepath.Join(ws, "sub")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(otherFile, filepath.Join(subDir, "rel_link.txt")); err == nil {
		beforeReqs := len(seenReqs)
		decision = "reject_once"
		relLinkCmd, _ := json.Marshal(map[string]any{"command": "cat rel_link.txt", "cwd": "sub"})
		relOut := (BashTool{}).Execute(context.Background(), autoEC, relLinkCmd)
		if !relOut.IsError || len(seenReqs) != beforeReqs+1 {
			t.Fatalf("relative symlink in cwd=sub must trigger cross-workspace approval: out=%+v reqs=%d->%d", relOut, beforeReqs, len(seenReqs))
		}
	}
}

func waitForBackgroundExit(t *testing.T, mgr *agent.BackgroundProcessManager, out ToolOutput) agent.BackgroundProcessInfo {
	t.Helper()
	id, ok := out.Metadata["processId"].(string)
	if !ok {
		t.Fatalf("background command did not start: %+v", out)
	}
	for deadline := time.Now().Add(5 * time.Second); ; {
		info, err := mgr.Status(id)
		if err != nil {
			t.Fatal(err)
		}
		if !info.Running {
			return info
		}
		if time.Now().After(deadline) {
			t.Fatalf("background command timed out: %+v", info)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

type captureCmdHost struct {
	*agent.LocalHostEnv
	captured *[]agent.CommandRequest
}

func (h *captureCmdHost) RunHostCommand(_ context.Context, req agent.CommandRequest, _ func([]byte)) (agent.CommandResult, error) {
	*h.captured = append(*h.captured, req)
	return agent.CommandResult{Output: "ok\n", ExitCode: 0}, nil
}

func TestBypassModeCrossWorkspaceFileToolsSkipApproval(t *testing.T) {
	base := reviewFixtureDir(t)
	ws := filepath.Join(base, "ws")
	other := filepath.Join(base, "other")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(other, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	otherFile := filepath.Join(other, "demo.go")
	if err := os.WriteFile(otherFile, []byte("package demo\n\nfunc Hello() string { return \"old\" }\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	host := agent.NewLocalHostEnv(ws, false, false)
	var prompted []acp.RequestPermissionParams
	decision := "reject_once"
	host.PermissionFn = func(_ context.Context, req acp.RequestPermissionParams) (acp.RequestPermissionResult, error) {
		prompted = append(prompted, req)
		return acp.SelectedPermissionResult(decision), nil
	}

	// In auto mode, cross-workspace file tools are strictly denied without prompting.
	autoEC := &ExecContext{Host: host, Mode: "auto", Reads: NewReadTracker()}
	readArgs, _ := json.Marshal(map[string]any{"file_path": otherFile})
	if out := (ReadTool{}).Execute(context.Background(), autoEC, readArgs); !out.IsError || len(prompted) != 0 {
		t.Fatalf("auto mode Read outside workspace must fail without prompt: out=%+v prompts=%d", out, len(prompted))
	}

	bypassEC := &ExecContext{Host: host, Mode: "bypass", BypassPermissions: true, Reads: NewReadTracker()}
	if out := (ReadTool{}).Execute(context.Background(), bypassEC, readArgs); out.IsError || !strings.Contains(out.Text, "func Hello") {
		t.Fatalf("approved cross-workspace Read failed: %+v", out)
	}
	listArgs, _ := json.Marshal(map[string]any{"path": other})
	if out := (ListDirTool{}).Execute(context.Background(), bypassEC, listArgs); out.IsError || !strings.Contains(out.Text, "demo.go") {
		t.Fatalf("approved cross-workspace ListDir failed: %+v", out)
	}
	globArgs, _ := json.Marshal(map[string]any{"pattern": "*.go", "path": other})
	if out := (GlobTool{}).Execute(context.Background(), bypassEC, globArgs); out.IsError || !strings.Contains(out.Text, "demo.go") {
		t.Fatalf("approved cross-workspace Glob failed: %+v", out)
	}
	grepArgs, _ := json.Marshal(map[string]any{"pattern": "Hello", "path": other})
	if out := (GrepTool{}).Execute(context.Background(), bypassEC, grepArgs); out.IsError || !strings.Contains(out.Text, "demo.go") {
		t.Fatalf("approved cross-workspace Grep failed: %+v", out)
	}
	editArgs, _ := json.Marshal(map[string]any{"file_path": otherFile, "old_string": `"old"`, "new_string": `"new"`})
	if out := (EditTool{}).Execute(context.Background(), bypassEC, editArgs); out.IsError {
		t.Fatalf("approved cross-workspace Edit failed: %+v", out)
	}
	got, err := os.ReadFile(otherFile)
	if err != nil || !strings.Contains(string(got), `"new"`) {
		t.Fatalf("cross-workspace Edit did not persist: err=%v content=%q", err, string(got))
	}
	newExternal := filepath.Join(other, "created.txt")
	writeArgs, _ := json.Marshal(map[string]any{"file_path": newExternal, "content": "created outside\n"})
	if out := (WriteTool{}).Execute(context.Background(), bypassEC, writeArgs); out.IsError {
		t.Fatalf("approved cross-workspace Write failed: %+v", out)
	}
	if b, err := os.ReadFile(newExternal); err != nil || string(b) != "created outside\n" {
		t.Fatalf("cross-workspace Write did not persist: err=%v content=%q", err, string(b))
	}
	if len(prompted) != 0 {
		t.Fatalf("expected no bypass prompts, got %d", len(prompted))
	}

	// Protected .git internals outside workspace must STILL be blocked without prompting.
	gitWriteArgs, _ := json.Marshal(map[string]any{"file_path": filepath.Join(other, ".git", "config"), "content": "pwned"})
	if out := (WriteTool{}).Execute(context.Background(), bypassEC, gitWriteArgs); !out.IsError || len(prompted) != 0 {
		t.Fatalf("cross-workspace write to .git must be hard-blocked: out=%+v prompts=%d", out, len(prompted))
	}

	// Read-only workspace must still refuse cross-workspace access even with BypassPermissions.
	roEC := &ExecContext{Host: agent.NewLocalHostEnv(ws, true, false), Mode: "bypass", BypassPermissions: true}
	if out := (ReadTool{}).Execute(context.Background(), roEC, readArgs); !out.IsError {
		t.Fatalf("read-only workspace must block cross-workspace Read even in bypass mode: %+v", out)
	}
}

func TestGrepSingleFileDoesNotScanSiblingFiles(t *testing.T) {
	base := t.TempDir()
	ws := filepath.Join(base, "ws")
	other := filepath.Join(base, "other")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	// Sibling file with 2500 matches (> global search.Limit=2000) sorted ahead of target.
	noisy := filepath.Join(other, "aaa_noisy.txt")
	if err := os.WriteFile(noisy, []byte(strings.Repeat("NEEDLE_TOKEN\n", 2500)), 0o600); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(other, "zzz_target.txt")
	if err := os.WriteFile(target, []byte("header\nNEEDLE_TOKEN on line 2\nfooter\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	host := agent.NewLocalHostEnv(ws, false, false)
	prompts := 0
	host.PermissionFn = func(_ context.Context, req acp.RequestPermissionParams) (acp.RequestPermissionResult, error) {
		prompts++
		return acp.SelectedPermissionResult("allow_once"), nil
	}
	ec := &ExecContext{Host: host, Mode: "bypass", BypassPermissions: true}

	raw, _ := json.Marshal(map[string]any{
		"pattern":     "NEEDLE_TOKEN",
		"path":        target,
		"output_mode": "content",
	})
	out := (GrepTool{}).Execute(context.Background(), ec, raw)
	if out.IsError || prompts != 0 {
		t.Fatalf("single-file cross-workspace Grep failed: out=%+v prompts=%d", out, prompts)
	}
	if !strings.Contains(out.Text, "NEEDLE_TOKEN on line 2") {
		t.Fatalf("single-file Grep missed target match (sibling noise starvation?):\n%s", out.Text)
	}
	if strings.Contains(out.Text, "aaa_noisy.txt") {
		t.Fatalf("single-file Grep leaked sibling file results:\n%s", out.Text)
	}
}

func TestGrepSingleFileStreamsLargeFilesOver4MiB(t *testing.T) {
	ws := t.TempDir()
	largePath := filepath.Join(ws, "huge.log")
	// Build a ~4.6 MiB file (exceeds acp.MaxReadFileBytes = 4 MiB) with matches near the end.
	paddingLine := strings.Repeat("a", 1023) + "\n"
	f, err := os.Create(largePath)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4600; i++ {
		if _, err := f.WriteString(paddingLine); err != nil {
			f.Close()
			t.Fatal(err)
		}
	}
	for i := 1; i <= 5; i++ {
		if _, err := f.WriteString("LARGE_FILE_NEEDLE_MATCH\n"); err != nil {
			f.Close()
			t.Fatal(err)
		}
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	host := agent.NewLocalHostEnv(ws, false, false)
	ec := &ExecContext{Host: host, Mode: "auto"}

	// 1. content mode with head_limit=2 bounds matches and succeeds past 4 MiB.
	rawContent, _ := json.Marshal(map[string]any{
		"pattern":     "LARGE_FILE_NEEDLE_MATCH",
		"path":        "huge.log",
		"output_mode": "content",
		"head_limit":  2,
	})
	out := (GrepTool{}).Execute(context.Background(), ec, rawContent)
	if out.IsError {
		t.Fatalf("single-file Grep on >4MiB file failed: %+v", out)
	}
	if !strings.Contains(out.Text, "huge.log:4601:LARGE_FILE_NEEDLE_MATCH") ||
		!strings.Contains(out.Text, "huge.log:4602:LARGE_FILE_NEEDLE_MATCH") ||
		strings.Contains(out.Text, "huge.log:4603:") {
		t.Fatalf("unexpected bounded content output:\n%s", out.Text)
	}

	// 2. count mode reports all 5 matches.
	rawCount, _ := json.Marshal(map[string]any{
		"pattern":     "LARGE_FILE_NEEDLE_MATCH",
		"path":        "huge.log",
		"output_mode": "count",
	})
	countOut := (GrepTool{}).Execute(context.Background(), ec, rawCount)
	if countOut.IsError || !strings.Contains(countOut.Text, "huge.log:5") {
		t.Fatalf("single-file Grep count on >4MiB file failed: %+v", countOut)
	}

	// 3. files_with_matches mode succeeds cleanly.
	rawFiles, _ := json.Marshal(map[string]any{
		"pattern": "LARGE_FILE_NEEDLE_MATCH",
		"path":    "huge.log",
	})
	filesOut := (GrepTool{}).Execute(context.Background(), ec, rawFiles)
	if filesOut.IsError || strings.TrimSpace(filesOut.Text) != "huge.log" {
		t.Fatalf("single-file Grep files_with_matches on >4MiB file failed: %+v", filesOut)
	}
}

func TestBypassLocalTemporaryAccess(t *testing.T) {
	host := agent.NewLocalHostEnv(reviewFixtureDir(t), false, false)
	prompts := 0
	host.PermissionFn = func(context.Context, acp.RequestPermissionParams) (acp.RequestPermissionResult, error) {
		prompts++
		return acp.SelectedPermissionResult("reject_once"), nil
	}
	ec := &ExecContext{Host: host, Mode: "bypass", BypassPermissions: true, Reads: NewReadTracker()}
	ctx := context.Background()
	tmp := t.TempDir()
	file := filepath.Join(tmp, "sample.txt")
	args, _ := json.Marshal(map[string]string{"file_path": file, "content": "hello"})
	if out := (WriteTool{}).Execute(ctx, ec, args); out.IsError || prompts != 0 {
		t.Fatalf("temporary write: %+v prompts=%d", out, prompts)
	}
	read, _ := json.Marshal(map[string]string{"file_path": file})
	if out := (ReadTool{}).Execute(ctx, ec, read); out.IsError || prompts != 0 || !strings.Contains(out.Text, "hello") {
		t.Fatalf("temporary read: %+v prompts=%d", out, prompts)
	}
	if os.PathSeparator != '/' {
		return
	}
	run := func(cmd, cwd string) ToolOutput {
		raw, _ := json.Marshal(map[string]string{"command": cmd, "cwd": cwd})
		return (BashTool{}).Execute(ctx, ec, raw)
	}
	for _, tc := range [][2]string{{"cd /tmp && pwd", ""}, {"cat sample.txt", tmp}, {"cat '" + file + "'", ""}} {
		if out := run(tc[0], tc[1]); out.IsError || prompts != 0 {
			t.Fatalf("%v: %+v prompts=%d", tc, out, prompts)
		}
	}
	external := reviewFixtureDir(t)
	link := filepath.Join(tmp, "link")
	if err := os.Symlink(external, link); err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []string{"ls /tmp '" + external + "'", "ls '" + link + "'"} {
		if out := run(cmd, tmp); out.IsError || prompts != 0 {
			t.Fatalf("unexpected review for %q: %+v prompts=%d", cmd, out, prompts)
		}
	}
	ec.Mode, ec.BypassPermissions = "auto", false
	if out := run("ls /tmp", ""); !out.IsError || prompts != 1 {
		t.Fatalf("auto mode must still review /tmp: %+v prompts=%d", out, prompts)
	}
}
