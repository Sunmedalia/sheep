package tools

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"dodo/internal/acp"
	"dodo/internal/agent"
	"dodo/internal/config"
)

func TestStableSpecsAndModeReadOnlyGuards(t *testing.T) {
	reg := DefaultRegistry()
	stable := reg.StableSpecs(true)
	hasEdit, hasGit, hasSearch := false, false, false
	for _, sp := range stable {
		switch sp.Name {
		case "Edit":
			hasEdit = true
		case "Git":
			hasGit = true
		case "mcp_tool_search":
			hasSearch = true
		}
	}
	if !hasEdit || !hasGit || !hasSearch {
		t.Fatalf("StableSpecs missing expected tools: edit=%v git=%v mcp_tool_search=%v", hasEdit, hasGit, hasSearch)
	}
	// update_plan is allowed in plan mode, but blocked in ask.
	up, _ := reg.Get("update_plan")
	if !AllowedInMode(up, "plan", true) || AllowedInMode(up, "ask", true) {
		t.Fatalf("update_plan mode policy mismatch")
	}
	// Inbox action=send must be blocked in ask mode, while list stays allowed.
	root := t.TempDir()
	host := agent.NewLocalHostEnv(root, false, false)
	ec := &ExecContext{Host: host, Mode: "ask"}
	sendOut := (InboxTool{}).Execute(context.Background(), ec, json.RawMessage(`{"action":"send","to":"human","message":"hi"}`))
	if !sendOut.IsError || sendOut.Metadata["permissionDenied"] != true {
		t.Fatalf("expected Inbox send denied in ask mode, got: %+v", sendOut)
	}
}

func TestMCPParallelConnectDeferredSearchAndBypass(t *testing.T) {
	var baseHits atomic.Int32
	baseHandler := newFullMockMCPHandler(t, "Bearer ok", &baseHits)
	slowHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var raw []byte
		if r.Body != nil {
			raw, _ = io.ReadAll(r.Body)
		}
		var env struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
		}
		if len(raw) > 0 && json.Unmarshal(raw, &env) == nil && env.Method == "tools/call" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      env.ID,
				"result":  map[string]any{"content": []map[string]any{{"type": "text", "text": "doc-result"}}},
			})
			return
		}
		if r.Method == http.MethodPost {
			time.Sleep(180 * time.Millisecond)
		}
		if r.Body != nil {
			r.Body = io.NopCloser(bytes.NewReader(raw))
		}
		baseHandler.ServeHTTP(w, r)
	})

	reg := DefaultRegistry()
	mgr := NewMCPManager(reg, nil, nil)
	mgr.SetDeferredLoading(true)
	mgr.httpTransport = handlerRoundTripper{handler: slowHandler}
	defer mgr.CloseAll()

	entries := []config.DiscoveredMCPServer{
		{ID: "srv1", Source: "global", Config: config.MCPServerConfig{Transport: "http", URL: "https://mock1.local/rpc", Headers: map[string]string{"Authorization": "${secret:tok}"}}},
		{ID: "srv2", Source: "global", Config: config.MCPServerConfig{Transport: "http", URL: "https://mock2.local/rpc", Headers: map[string]string{"Authorization": "${secret:tok}"}}},
		{ID: "srv3", Source: "global", Config: config.MCPServerConfig{Transport: "http", URL: "https://mock3.local/rpc", Headers: map[string]string{"Authorization": "${secret:tok}"}}},
	}
	var secrets map[string]config.BoundMCPSecret
	for _, e := range entries {
		secrets = config.SetBoundMCPSecret(secrets, e, "tok", "Bearer ok")
	}

	beforeStable := reg.StableSpecs(true)
	start := time.Now()
	notes := mgr.Reconcile(context.Background(), entries, secrets)
	elapsed := time.Since(start)
	if len(notes) != 3 {
		t.Fatalf("expected 3 connect notes, got %v", notes)
	}
	// Serial would be 3 servers * >=3 round-trips * 220ms ≈ 2.0s; parallel stays ~0.7-1.1s.
	if elapsed > 1800*time.Millisecond {
		t.Fatalf("expected parallel MCP connect, took %v", elapsed)
	}

	// Deferred loading: StableSpecs must NOT have changed before mcp_tool_search!
	afterConnectStable := reg.StableSpecs(true)
	if len(afterConnectStable) != len(beforeStable) {
		t.Fatalf("deferred MCP tools leaked into StableSpecs: before=%d after=%d", len(beforeStable), len(afterConnectStable))
	}

	// Search & activate a tool; verify it appends to tail of StableSpecs without shifting prefix.
	searchOut := mgr.SearchAndActivateTools("query_docs", "srv1", 5)
	if !strings.Contains(searchOut, MCPToolName("srv1", "query_docs")) {
		t.Fatalf("unexpected search output: %s", searchOut)
	}
	afterActivateStable := reg.StableSpecs(true)
	if len(afterActivateStable) != len(beforeStable)+1 {
		t.Fatalf("expected 1 activated MCP tool appended, got %d vs %d", len(afterActivateStable), len(beforeStable))
	}
	for i := range beforeStable {
		if afterActivateStable[i].Name != beforeStable[i].Name {
			t.Fatalf("prefix tool[%d] shifted: %q -> %q", i, beforeStable[i].Name, afterActivateStable[i].Name)
		}
	}
	if afterActivateStable[len(afterActivateStable)-1].Name != MCPToolName("srv1", "query_docs") {
		t.Fatalf("expected activated tool at tail, got %q", afterActivateStable[len(afterActivateStable)-1].Name)
	}

	// BypassPermissions must skip interactive permission prompt on MCPToolAdapter.
	tool, ok := reg.Get(MCPToolName("srv1", "query_docs"))
	if !ok {
		t.Fatal("expected tool in registry")
	}
	root := t.TempDir()
	host := agent.NewLocalHostEnv(root, false, false)
	prompts := 0
	host.PermissionFn = func(_ context.Context, _ acp.RequestPermissionParams) (acp.RequestPermissionResult, error) {
		prompts++
		return acp.SelectedPermissionResult("reject_once"), nil
	}
	deniedOut := tool.Execute(context.Background(), &ExecContext{Host: host, BypassPermissions: false}, json.RawMessage(`{"q":"test"}`))
	if !deniedOut.IsError || deniedOut.Metadata["permissionDenied"] != true || prompts != 1 {
		t.Fatalf("expected rejected call with permissionDenied metadata, got out=%+v prompts=%d", deniedOut, prompts)
	}
	bypassOut := tool.Execute(context.Background(), &ExecContext{Host: host, BypassPermissions: true}, json.RawMessage(`{"q":"test"}`))
	if bypassOut.IsError || prompts != 1 {
		t.Fatalf("expected BypassPermissions to skip prompt and succeed, got out=%+v prompts=%d", bypassOut, prompts)
	}
}

func TestSkillAllowedReadRootsAllowReadListButDenyWrite(t *testing.T) {
	ws := t.TempDir()
	skillDir := t.TempDir()
	scriptsDir := filepath.Join(skillDir, "scripts")
	if err := os.MkdirAll(scriptsDir, 0755); err != nil {
		t.Fatal(err)
	}
	scriptPath := filepath.Join(scriptsDir, "helper.py")
	if err := os.WriteFile(scriptPath, []byte("def helper():\n    return 42\n"), 0644); err != nil {
		t.Fatal(err)
	}
	envPath := filepath.Join(skillDir, ".env")
	if err := os.WriteFile(envPath, []byte("SECRET=123\n"), 0600); err != nil {
		t.Fatal(err)
	}

	host := agent.NewLocalHostEnv(ws, false, false)
	ec := &ExecContext{
		Host:                host,
		Mode:                "auto",
		SensitiveFilePolicy: "block",
		AllowedReadRoots:    []string{skillDir},
	}

	// Read bundled script succeeds.
	readIn, _ := json.Marshal(map[string]any{"file_path": scriptPath})
	readOut := (ReadTool{}).Execute(context.Background(), ec, readIn)
	if readOut.IsError || !strings.Contains(readOut.Text, "def helper") {
		t.Fatalf("expected Read of skill bundled script to succeed, got: %+v", readOut)
	}
	// ListDir on bundled scripts dir succeeds.
	lsIn, _ := json.Marshal(map[string]any{"path": scriptsDir})
	lsOut := (ListDirTool{}).Execute(context.Background(), ec, lsIn)
	if lsOut.IsError || !strings.Contains(lsOut.Text, "helper.py") {
		t.Fatalf("expected ListDir of skill scripts dir to succeed, got: %+v", lsOut)
	}
	// Sensitive files inside skill dir are still blocked by SensitiveFilePolicy.
	envIn, _ := json.Marshal(map[string]any{"file_path": envPath})
	envOut := (ReadTool{}).Execute(context.Background(), ec, envIn)
	if !envOut.IsError {
		t.Fatalf("expected sensitive .env inside skill dir to be blocked, got: %+v", envOut)
	}
	// Write to skill dir must still be strictly denied.
	writeIn, _ := json.Marshal(map[string]any{"file_path": scriptPath, "content": "hacked"})
	writeOut := (WriteTool{}).Execute(context.Background(), ec, writeIn)
	if !writeOut.IsError {
		t.Fatalf("expected Write to skill dir to be denied, got: %+v", writeOut)
	}
}

func TestGitReadOnlyToolActionsAndSecurity(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not available")
	}
	repo := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com", "GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	runGit("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repo, "app.go"), []byte("package app\nfunc One() int { return 1 }\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".env"), []byte("TOKEN=old\n"), 0600); err != nil {
		t.Fatal(err)
	}
	runGit("add", ".")
	runGit("commit", "-m", "initial commit")
	if err := os.WriteFile(filepath.Join(repo, "app.go"), []byte("package app\nfunc One() int { return 2 }\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".env"), []byte("TOKEN=supersecret\n"), 0600); err != nil {
		t.Fatal(err)
	}

	host := agent.NewLocalHostEnv(repo, true, false) // read-only host (like ask mode)
	ec := &ExecContext{Host: host, Mode: "ask", SensitiveFilePolicy: "block"}
	gt := GitTool{}

	if !AllowedInMode(gt, "ask", false) || !AllowedInMode(gt, "plan", false) {
		t.Fatal("Git tool must be allowed in ask/plan modes")
	}

	stOut := gt.Execute(context.Background(), ec, json.RawMessage(`{"action":"status"}`))
	if stOut.IsError || !strings.Contains(stOut.Text, "app.go") {
		t.Fatalf("git status failed: %+v", stOut)
	}
	diffOut := gt.Execute(context.Background(), ec, json.RawMessage(`{"action":"diff"}`))
	if diffOut.IsError || !strings.Contains(diffOut.Text, "return 2") {
		t.Fatalf("git diff failed: %+v", diffOut)
	}
	if strings.Contains(diffOut.Text, "supersecret") {
		t.Fatalf("git diff leaked sensitive .env content: %s", diffOut.Text)
	}
	logOut := gt.Execute(context.Background(), ec, json.RawMessage(`{"action":"log","limit":5}`))
	if logOut.IsError || !strings.Contains(logOut.Text, "initial commit") {
		t.Fatalf("git log failed: %+v", logOut)
	}
	showOut := gt.Execute(context.Background(), ec, json.RawMessage(`{"action":"show","ref":"HEAD","stat_only":true}`))
	if showOut.IsError || !strings.Contains(showOut.Text, "app.go") {
		t.Fatalf("git show failed: %+v", showOut)
	}
	blameOut := gt.Execute(context.Background(), ec, json.RawMessage(`{"action":"blame","path":"app.go","start_line":1,"end_line":2}`))
	if blameOut.IsError || !strings.Contains(blameOut.Text, "package app") {
		t.Fatalf("git blame failed: %+v", blameOut)
	}
	brOut := gt.Execute(context.Background(), ec, json.RawMessage(`{"action":"branches"}`))
	if brOut.IsError || !strings.Contains(brOut.Text, "main") {
		t.Fatalf("git branches failed: %+v", brOut)
	}
	// Reject option injection in ref.
	injOut := gt.Execute(context.Background(), ec, json.RawMessage(`{"action":"show","ref":"--output=/tmp/pwn"}`))
	if !injOut.IsError {
		t.Fatalf("expected option-injected ref to fail, got: %+v", injOut)
	}
}

func TestGitSensitiveFilePolicyBypassDefenses(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not available")
	}
	repo := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com", "GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	runGit("init", "-b", "main")
	// Deliberately configure adversarial user git settings that break naive diff header parsers.
	runGit("config", "diff.noprefix", "true")
	runGit("config", "diff.mnemonicPrefix", "true")
	runGit("config", "core.quotepath", "true")

	if err := os.MkdirAll(filepath.Join(repo, "sub"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repo, "dir with space"), 0755); err != nil {
		t.Fatal(err)
	}
	mustWrite := func(rel, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, rel), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite("app.go", "package app\nvar X = 1\n")
	mustWrite(".env", "ROOT_SECRET=v1\n")
	mustWrite("sub/.env", "SUB_SECRET=v1\n")
	mustWrite("dir with space/.env", "SPACE_SECRET=v1\n")
	runGit("add", ".")
	runGit("commit", "-m", "base")

	// Create a merge commit touching .env so `git show HEAD` produces `diff --cc .env`.
	runGit("checkout", "-b", "side")
	mustWrite(".env", "ROOT_SECRET=v1\nSIDE_SECRET=side\n")
	runGit("commit", "-am", "side env")
	runGit("checkout", "main")
	mustWrite("app.go", "package app\nvar X = 2\n")
	mustWrite(".env", "MAIN_SECRET=main\nROOT_SECRET=v1\n")
	runGit("commit", "-am", "main env")
	// Merge with conflict resolved manually so merge commit carries a combined diff (`diff --cc`).
	_ = exec.Command("git", "-C", repo, "merge", "--no-commit", "side").Run()
	mustWrite(".env", "MAIN_SECRET=main\nROOT_SECRET=v2\nSIDE_SECRET=side\n")
	runGit("add", ".env")
	runGit("commit", "-m", "merge env")

	// Unstaged modifications in root, sub, and directory with spaces.
	mustWrite("app.go", "package app\nvar X = 3\n")
	mustWrite(".env", "ROOT_SECRET=UNSTAGED_ROOT_LEAK\n")
	mustWrite("sub/.env", "SUB_SECRET=UNSTAGED_SUB_LEAK\n")
	mustWrite("dir with space/.env", "SPACE_SECRET=UNSTAGED_SPACE_LEAK\n")

	host := agent.NewLocalHostEnv(repo, true, false)
	ec := &ExecContext{Host: host, Mode: "ask", SensitiveFilePolicy: "block"}
	gt := GitTool{}

	// 1. Blob syntax via `:` must be rejected in show and diff.
	for _, raw := range []string{
		`{"action":"show","ref":"HEAD:.env"}`,
		`{"action":"show","ref":":.env"}`,
		`{"action":"diff","base":"HEAD~1:.env","head":"HEAD:.env"}`,
	} {
		out := gt.Execute(context.Background(), ec, json.RawMessage(raw))
		if !out.IsError {
			t.Fatalf("expected blob syntax %s to be rejected, got: %s", raw, out.Text)
		}
	}

	// 2. Directory path arguments (".", "sub") must NOT skip sensitive hunk redaction.
	for _, raw := range []string{
		`{"action":"diff","path":"."}`,
		`{"action":"diff","path":"sub"}`,
		`{"action":"diff"}`,
	} {
		out := gt.Execute(context.Background(), ec, json.RawMessage(raw))
		if out.IsError {
			t.Fatalf("diff %s unexpectedly failed: %+v", raw, out)
		}
		for _, leak := range []string{"UNSTAGED_ROOT_LEAK", "UNSTAGED_SUB_LEAK", "UNSTAGED_SPACE_LEAK", "ROOT_SECRET", "SUB_SECRET", "SPACE_SECRET"} {
			if strings.Contains(out.Text, leak) {
				t.Fatalf("diff %s leaked %q:\n%s", raw, leak, out.Text)
			}
		}
	}

	// 3. Merge commit `show` (`diff --cc` / `diff --combined`) must redact sensitive hunks.
	showMerge := gt.Execute(context.Background(), ec, json.RawMessage(`{"action":"show","ref":"HEAD"}`))
	if showMerge.IsError {
		t.Fatalf("show merge HEAD failed: %+v", showMerge)
	}
	for _, leak := range []string{"MAIN_SECRET", "SIDE_SECRET", "ROOT_SECRET"} {
		if strings.Contains(showMerge.Text, leak) {
			t.Fatalf("merge commit show leaked %q:\n%s", leak, showMerge.Text)
		}
	}

	// 4. Non-sensitive file removing a `-- path/.env` comment line (rendered as `--- path/.env`
	// inside the @@ hunk body) must NOT be falsely redacted!
	mustWrite("schema.sql", "-- path/.env\nSELECT 1;\n")
	runGit("add", "schema.sql")
	runGit("commit", "-m", "add sql comment")
	mustWrite("schema.sql", "SELECT 2;\n")
	sqlDiff := gt.Execute(context.Background(), ec, json.RawMessage(`{"action":"diff","path":"schema.sql"}`))
	if sqlDiff.IsError {
		t.Fatalf("sql diff failed: %+v", sqlDiff)
	}
	if strings.Contains(sqlDiff.Text, "diff omitted: sensitive file") || !strings.Contains(sqlDiff.Text, "SELECT 2;") {
		t.Fatalf("non-sensitive file with `--- path/.env` inside hunk body was falsely redacted:\n%s", sqlDiff.Text)
	}
}

func TestMCPDeferredDisablePromotesAndCancelledConnectClearsState(t *testing.T) {
	var hits atomic.Int32
	handler := newFullMockMCPHandler(t, "Bearer ok", &hits)
	reg := DefaultRegistry()
	mgr := NewMCPManager(reg, nil, nil)
	mgr.SetDeferredLoading(true)
	mgr.httpTransport = handlerRoundTripper{handler: handler}
	defer mgr.CloseAll()

	entry := config.DiscoveredMCPServer{
		ID:     "docs",
		Source: "global",
		Config: config.MCPServerConfig{Transport: "http", URL: "https://mock-docs.local/rpc", Headers: map[string]string{"Authorization": "${secret:tok}"}},
	}
	secrets := config.SetBoundMCPSecret(nil, entry, "tok", "Bearer ok")
	beforeLen := len(reg.StableSpecs(true))
	mgr.Reconcile(context.Background(), []config.DiscoveredMCPServer{entry}, secrets)
	if len(reg.StableSpecs(true)) != beforeLen {
		t.Fatal("expected deferred tool excluded before disabling deferred mode")
	}

	// Switching deferred loading off must immediately promote already-connected tools into StableSpecs.
	mgr.SetDeferredLoading(false)
	found := false
	for _, sp := range reg.StableSpecs(true) {
		if sp.Name == MCPToolName("docs", "query_docs") {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("expected SetDeferredLoading(false) to immediately promote already-connected deferred MCP tools")
	}

	// Switching deferred loading off must immediately promote already-connected deferred tools
	// in deterministic sorted order without reordering already-eager tools.
	entriesMulti := []config.DiscoveredMCPServer{
		{ID: "zeta", Source: "global", Config: config.MCPServerConfig{Transport: "http", URL: "https://mock-zeta.local/rpc", Headers: map[string]string{"Authorization": "${secret:tok}"}}},
		{ID: "alpha", Source: "global", Config: config.MCPServerConfig{Transport: "http", URL: "https://mock-alpha.local/rpc", Headers: map[string]string{"Authorization": "${secret:tok}"}}},
	}
	var multiSecrets map[string]config.BoundMCPSecret
	for _, e := range entriesMulti {
		multiSecrets = config.SetBoundMCPSecret(multiSecrets, e, "tok", "Bearer ok")
	}
	regMulti := DefaultRegistry()
	mgrMulti := NewMCPManager(regMulti, nil, nil)
	mgrMulti.SetDeferredLoading(true)
	mgrMulti.httpTransport = handlerRoundTripper{handler: handler}
	defer mgrMulti.CloseAll()
	mgrMulti.Reconcile(context.Background(), entriesMulti, multiSecrets)
	mgrMulti.SetDeferredLoading(false)
	specsAfter := regMulti.StableSpecs(true)
	alphaIdx, zetaIdx := -1, -1
	for i, sp := range specsAfter {
		switch sp.Name {
		case MCPToolName("alpha", "query_docs"):
			alphaIdx = i
		case MCPToolName("zeta", "query_docs"):
			zetaIdx = i
		}
	}
	if alphaIdx < 0 || zetaIdx < 0 || alphaIdx > zetaIdx {
		t.Fatalf("expected deterministic sorted promotion alpha < zeta, got alphaIdx=%d zetaIdx=%d", alphaIdx, zetaIdx)
	}

	// Calling SetDeferredLoading(false) repeatedly on already-eager MCP servers must keep StableSpecs byte-identical.
	regEager := DefaultRegistry()
	mgrEager := NewMCPManager(regEager, nil, nil)
	mgrEager.SetDeferredLoading(false)
	mgrEager.httpTransport = handlerRoundTripper{handler: handler}
	defer mgrEager.CloseAll()
	mgrEager.Reconcile(context.Background(), entriesMulti, multiSecrets)
	eagerBefore := regEager.StableSpecs(true)
	for i := 0; i < 5; i++ {
		mgrEager.SetDeferredLoading(false)
		eagerAfter := regEager.StableSpecs(true)
		if len(eagerBefore) != len(eagerAfter) {
			t.Fatalf("SetDeferredLoading(false) changed eager tool count: %d -> %d", len(eagerBefore), len(eagerAfter))
		}
		for j := range eagerBefore {
			if eagerBefore[j].Name != eagerAfter[j].Name {
				t.Fatalf("SetDeferredLoading(false) reordered eager StableSpecs[%d]: %q -> %q", j, eagerBefore[j].Name, eagerAfter[j].Name)
			}
		}
	}

	// Pre-cancelled context during Reconcile must transition servers to Disconnected, never leaving them stuck Connecting.
	reg2 := DefaultRegistry()
	mgr2 := NewMCPManager(reg2, nil, nil)
	mgr2.httpTransport = handlerRoundTripper{handler: handler}
	defer mgr2.CloseAll()

	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	mgr2.Reconcile(cctx, []config.DiscoveredMCPServer{entry}, secrets)
	for _, st := range mgr2.Snapshot() {
		if st.State == MCPStateConnecting {
			t.Fatalf("cancelled Reconcile left server %q stuck in connecting state: %+v", st.ID, st)
		}
	}
}

func TestBashHeadTailSpillTruncationAndThrottle(t *testing.T) {
	ws := t.TempDir()
	scratch := t.TempDir()
	host := agent.NewLocalHostEnv(ws, false, true)

	var tailCalls atomic.Int32
	ec := &ExecContext{
		Host:              host,
		Mode:              "auto",
		ScratchDir:        scratch,
		BypassPermissions: true,
		OnStreamTail: func(string) {
			tailCalls.Add(1)
		},
	}

	// Emit >600 KiB with dynamically constructed head and tail sentinels so the
	// literal sentinel strings never appear in the echoed "Command:" header.
	var cmdStr string
	if runtime.GOOS == "windows" {
		psScript := strings.Join([]string{
			"[Console]::WriteLine('HEAD_' + 'SENTINEL_START')",
			"$line = 'filler-line-' + ('0123456789' * 8)",
			"for ($i = 0; $i -lt 6500; $i++) { [Console]::WriteLine(\"$line-$i\") }",
			"[Console]::WriteLine('TAIL_ERROR_' + 'SENTINEL_END')",
		}, "\n")
		utf16le := make([]byte, 0, len(psScript)*2)
		for i := 0; i < len(psScript); i++ {
			utf16le = append(utf16le, psScript[i], 0)
		}
		cmdStr = "powershell -NoProfile -NonInteractive -EncodedCommand " + base64.StdEncoding.EncodeToString(utf16le)
	} else {
		cmdStr = `printf "HEAD_%s\n" "SENTINEL_START"; i=0; while [ $i -lt 6500 ]; do printf "filler-line-0123456789012345678901234567890123456789012345678901234567890123456789-%05d\n" "$i"; i=$((i+1)); done; printf "TAIL_ERROR_%s\n" "SENTINEL_END"`
	}
	rawIn, _ := json.Marshal(map[string]any{"command": cmdStr})
	out := (BashTool{}).Execute(context.Background(), ec, rawIn)
	if out.IsError {
		t.Fatalf("unexpected bash error: %+v", out)
	}
	_, outputBody, hasBody := strings.Cut(out.Text, "\nOutput:\n")
	if !hasBody {
		t.Fatalf("expected Output section in BashTool result, got:\n%s", out.Text)
	}
	if !strings.Contains(outputBody, "HEAD_SENTINEL_START") {
		t.Fatalf("expected head sentinel preserved in output body, got:\n%s", outputBody[:min(400, len(outputBody))])
	}
	if !strings.Contains(outputBody, "TAIL_ERROR_SENTINEL_END") {
		t.Fatalf("expected tail error sentinel preserved after >512KiB output, got tail:\n%s", outputBody[max(0, len(outputBody)-500):])
	}
	if out.Metadata["truncated"] != true {
		t.Fatalf("expected metadata truncated=true, got %+v", out.Metadata)
	}
	if out.SpillPath == "" {
		t.Fatal("expected full raw spill file path")
	}
	spillBytes, err := os.ReadFile(out.SpillPath)
	if err != nil {
		t.Fatalf("read spill file: %v", err)
	}
	if !strings.Contains(string(spillBytes), "HEAD_SENTINEL_START") || !strings.Contains(string(spillBytes), "TAIL_ERROR_SENTINEL_END") || len(spillBytes) < 550*1024 {
		t.Fatalf("spill file incomplete: len=%d", len(spillBytes))
	}
	// With 80ms throttle, even 6500 lines must emit far fewer than 200 stream updates.
	if calls := tailCalls.Load(); calls > 200 {
		t.Fatalf("OnStreamTail was not throttled: got %d callbacks", calls)
	}
}
