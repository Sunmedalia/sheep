package groupmcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"dodo/internal/group"
)

type fakeBackend struct {
	calls []group.Request
	fn    func(ctx context.Context, req group.Request) (group.Response, error)
}

func (f *fakeBackend) Call(ctx context.Context, req group.Request) (group.Response, error) {
	f.calls = append(f.calls, req)
	if f.fn != nil {
		return f.fn(ctx, req)
	}
	return group.Response{OK: true}, nil
}

func runSession(t *testing.T, srv *Server, lines ...string) ([]map[string]any, string) {
	t.Helper()
	var in bytes.Buffer
	for _, l := range lines {
		in.WriteString(l)
		in.WriteByte('\n')
	}
	var out, errBuf bytes.Buffer
	srv.stderr = &errBuf
	if err := srv.Serve(context.Background(), &in, &out); err != nil {
		t.Fatalf("Serve error: %v", err)
	}
	var resps []map[string]any
	for _, raw := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if raw == "" {
			continue
		}
		var obj map[string]any
		if err := json.Unmarshal([]byte(raw), &obj); err != nil {
			t.Fatalf("stdout contained invalid JSON line %q: %v", raw, err)
		}
		resps = append(resps, obj)
	}
	return resps, errBuf.String()
}

func TestAllowlistRejectsOperatorOps(t *testing.T) {
	allowed := []string{
		"group.reply",
		"group.history",
		"group.show",
		"group.decisions",
		"group.round",
		"group.search",
	}
	for _, op := range allowed {
		if !IsAllowedOp(op) {
			t.Errorf("expected %q to be allowed", op)
		}
	}
	forbidden := []string{
		"group.create",
		"group.delete",
		"group.policy",
		"group.topic",
		"group.send",
		"group.continue",
		"group.summarize",
		"group.decision",
		"group.stop",
		"group.clear",
		"group.export",
		"group.add_member",
		"group.remove_member",
		"group.archive",
	}
	for _, op := range forbidden {
		if IsAllowedOp(op) {
			t.Errorf("expected %q to be forbidden", op)
		}
	}
	b := DaemonBackend{SocketPath: "/tmp/unused.sock"}
	if _, err := b.Call(context.Background(), group.Request{Op: "group.delete", Group: "g1"}); err == nil {
		t.Fatal("expected DaemonBackend.Call to reject forbidden op")
	}
}

func TestLifecycleAndProtocolErrors(t *testing.T) {
	fb := &fakeBackend{}
	srv := NewServer(fb, Caller{PaneUID: "pn_alice", DefaultGroup: "grp_a"}, Options{Version: "1.2.3"})

	resps, stderr := runSession(t, srv,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05"}}`,
		`{"jsonrpc":"2.0","id":"init-2","method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","id":3,"method":"initialize","params":{"protocolVersion":"1999-01-01"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","method":"notifications/unknown_event"}`,
		`{"jsonrpc":"2.0","id":4,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":6,"method":"does/not/exist"}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"group_delete","arguments":{"group":"grp_a"}}}`,
		`{not valid json`,
		`{"jsonrpc":"1.0","id":8,"method":"ping"}`,
	)

	// Notifications must produce no response: 11 input lines - 2 notifications = 9 responses.
	if len(resps) != 9 {
		t.Fatalf("expected 9 responses, got %d: %#v", len(resps), resps)
	}

	// initialize version negotiation
	if got := resps[0]["result"].(map[string]any)["protocolVersion"]; got != "2024-11-05" {
		t.Fatalf("expected 2024-11-05, got %v", got)
	}
	if got := resps[1]["result"].(map[string]any)["protocolVersion"]; got != "2025-03-26" {
		t.Fatalf("expected 2025-03-26, got %v", got)
	}
	if got := resps[1]["id"]; got != "init-2" {
		t.Fatalf("expected string id preserved, got %#v", got)
	}
	if got := resps[2]["result"].(map[string]any)["protocolVersion"]; got != DefaultProtocolVersion {
		t.Fatalf("expected fallback %s, got %v", DefaultProtocolVersion, got)
	}
	info := resps[0]["result"].(map[string]any)["serverInfo"].(map[string]any)
	if info["name"] != ServerName || info["version"] != "1.2.3" {
		t.Fatalf("unexpected serverInfo: %#v", info)
	}
	if _, ok := resps[0]["result"].(map[string]any)["capabilities"].(map[string]any)["tools"]; !ok {
		t.Fatalf("missing capabilities.tools: %#v", resps[0])
	}

	// ping
	if resps[3]["error"] != nil {
		t.Fatalf("ping returned error: %#v", resps[3])
	}

	// tools/list
	toolsList := resps[4]["result"].(map[string]any)["tools"].([]any)
	wantTools := map[string]bool{
		ToolGroupReply:     false,
		ToolGroupRead:      false,
		ToolGroupMembers:   false,
		ToolGroupDecisions: false,
		ToolGroupRound:     false,
		ToolGroupSearch:    false,
	}
	for _, raw := range toolsList {
		td := raw.(map[string]any)
		name := td["name"].(string)
		if _, ok := wantTools[name]; !ok {
			t.Fatalf("unexpected tool exposed: %s", name)
		}
		wantTools[name] = true
		schema := td["inputSchema"].(map[string]any)
		if schema["additionalProperties"] != false {
			t.Fatalf("tool %s missing additionalProperties:false", name)
		}
	}
	for name, seen := range wantTools {
		if !seen {
			t.Fatalf("missing tool %s", name)
		}
	}

	// unknown method -> -32601
	if code := int(resps[5]["error"].(map[string]any)["code"].(float64)); code != -32601 {
		t.Fatalf("expected -32601, got %d", code)
	}
	// unknown tool -> -32602
	if code := int(resps[6]["error"].(map[string]any)["code"].(float64)); code != -32602 {
		t.Fatalf("expected -32602, got %d", code)
	}
	// parse error -> -32700 with id null
	if code := int(resps[7]["error"].(map[string]any)["code"].(float64)); code != -32700 {
		t.Fatalf("expected -32700, got %d", code)
	}
	if resps[7]["id"] != nil {
		t.Fatalf("expected null id on parse error, got %#v", resps[7]["id"])
	}
	// invalid request -> -32600
	if code := int(resps[8]["error"].(map[string]any)["code"].(float64)); code != -32600 {
		t.Fatalf("expected -32600, got %d", code)
	}

	// Diagnostic logs go to stderr, never stdout (stdout already parsed as JSON above).
	if !strings.Contains(stderr, "parse error") || !strings.Contains(stderr, "ignoring notification") {
		t.Fatalf("expected diagnostic messages on stderr, got %q", stderr)
	}
	if len(fb.calls) != 0 {
		t.Fatalf("expected no backend calls during protocol tests, got %d", len(fb.calls))
	}
}

func TestToolCallsAndHandoffAndAuth(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	fb := &fakeBackend{
		fn: func(_ context.Context, req group.Request) (group.Response, error) {
			if req.CallerPaneUID != "pn_alice" || req.CallerPaneRef != "w1:t1:p2" {
				return group.Response{}, errors.New("missing caller identity")
			}
			if req.Group == "grp_other" {
				return group.Response{}, group.ErrUnauthorized
			}
			switch req.Op {
			case "group.reply":
				return group.Response{
					OK:      true,
					Settled: true,
					Message: &group.Message{Code: "gmsg_reply1", Body: req.Body, GroupID: req.Group},
					Dispatch: &group.Dispatch{
						ID:     req.DispatchID,
						Status: group.DispatchReplied,
					},
				}, nil
			case "group.history":
				return group.Response{
					OK:       true,
					HasMore:  true,
					Messages: []group.Message{{Code: "gmsg_1", GroupSeq: 1, Body: "hello"}},
				}, nil
			case "group.show":
				return group.Response{
					OK: true,
					Members: []group.Member{{
						ID:             "mbr_1",
						GroupID:        "grp_alpha",
						PaneUID:        "pn_secret",
						WorkspaceUID:   "ws_secret",
						Alias:          "alice",
						AgentID:        "claude",
						Role:           "Reviewer",
						Status:         "working",
						EffectiveModel: "claude-opus-4",
						JoinedAt:       now,
					}},
				}, nil
			case "group.decisions":
				return group.Response{
					OK:       true,
					Messages: []group.Message{{Code: "gmsg_dec1", Intent: "decision", Body: "ship it"}},
				}, nil
			case "group.round":
				return group.Response{
					OK:    true,
					Round: &group.Round{Root: 1, Messages: []group.Message{{Code: "gmsg_1"}}},
				}, nil
			case "group.search":
				return group.Response{
					OK:       true,
					Messages: []group.Message{{Code: "gmsg_hit", Body: "matched " + req.Query}},
				}, nil
			default:
				return group.Response{}, errors.New("unexpected op " + req.Op)
			}
		},
	}

	srv := NewServer(fb, Caller{
		PaneUID:      "pn_alice",
		PaneRef:      "w1:t1:p2",
		DefaultGroup: "grp_alpha",
	}, Options{})

	resps, _ := runSession(t, srv,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"group_reply","arguments":{"dispatch":"gdsp_123","reply_to":"gmsg_0","body":"Looks good","handoff_to":["codex"," "]}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"group_read","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"group_read","arguments":{"since_seq":1,"before_seq":5}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"group_members","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"group_decisions","arguments":{"round":"gmsg_1"}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"group_round","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"group_search","arguments":{"query":"token"}}}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"group_read","arguments":{"group":"grp_other"}}}`,
		`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"group_reply","arguments":{"dispatch":"gdsp_1","body":"hi","callerPaneUid":"pn_spoof"}}}`,
	)

	getToolResult := func(idx int) (string, bool) {
		r := resps[idx]["result"].(map[string]any)
		isErr, _ := r["isError"].(bool)
		text := r["content"].([]any)[0].(map[string]any)["text"].(string)
		return text, isErr
	}

	// 1. group_reply with handoff_to
	txt, isErr := getToolResult(0)
	if isErr || !strings.Contains(txt, "gmsg_reply1") {
		t.Fatalf("group_reply failed: isErr=%v txt=%s", isErr, txt)
	}
	if got := fb.calls[0]; got.Op != "group.reply" || got.Group != "grp_alpha" || got.DispatchID != "gdsp_123" || len(got.HandoffTo) != 1 || got.HandoffTo[0] != "codex" {
		t.Fatalf("unexpected group.reply request: %+v", got)
	}

	// 2. group_read default limit 30
	txt, isErr = getToolResult(1)
	if isErr || !strings.Contains(txt, `"hasMore":true`) {
		t.Fatalf("group_read failed: isErr=%v txt=%s", isErr, txt)
	}
	if fb.calls[1].Limit != defaultReadLimit {
		t.Fatalf("expected default read limit %d, got %d", defaultReadLimit, fb.calls[1].Limit)
	}

	// 3. group_read rejects both since_seq and before_seq
	if txt, isErr = getToolResult(2); !isErr || !strings.Contains(txt, "mutually exclusive") {
		t.Fatalf("expected mutually exclusive error, got isErr=%v txt=%s", isErr, txt)
	}

	// 4. group_members projects fields and omits internal IDs/UIDs
	txt, isErr = getToolResult(3)
	if isErr {
		t.Fatalf("group_members failed: %s", txt)
	}
	if !strings.Contains(txt, `"effectiveModel":"claude-opus-4"`) || !strings.Contains(txt, `"role":"Reviewer"`) {
		t.Fatalf("missing expected member fields: %s", txt)
	}
	if strings.Contains(txt, "pn_secret") || strings.Contains(txt, "ws_secret") {
		t.Fatalf("internal pane/workspace UIDs leaked in group_members: %s", txt)
	}

	// 5. group_decisions
	txt, isErr = getToolResult(4)
	if isErr || !strings.Contains(txt, "ship it") || fb.calls[3].Limit != defaultDecisionsLimit || fb.calls[3].RoundRef != "gmsg_1" {
		t.Fatalf("group_decisions unexpected: isErr=%v txt=%s req=%+v", isErr, txt, fb.calls[3])
	}

	// 6. group_round
	txt, isErr = getToolResult(5)
	if isErr || !strings.Contains(txt, `"root":1`) {
		t.Fatalf("group_round unexpected: isErr=%v txt=%s", isErr, txt)
	}

	// 7. group_search
	txt, isErr = getToolResult(6)
	if isErr || !strings.Contains(txt, "matched token") || fb.calls[5].Limit != defaultSearchLimit {
		t.Fatalf("group_search unexpected: isErr=%v txt=%s req=%+v", isErr, txt, fb.calls[5])
	}

	// 8. cross-group unauthorized
	txt, isErr = getToolResult(7)
	if !isErr || !strings.Contains(txt, group.ErrUnauthorized.Error()) {
		t.Fatalf("expected unauthorized error, got isErr=%v txt=%s", isErr, txt)
	}

	// 9. unknown callerPaneUid field rejected strictly
	txt, isErr = getToolResult(8)
	if !isErr || !strings.Contains(txt, "unknown field") {
		t.Fatalf("expected strict unknown field rejection, got isErr=%v txt=%s", isErr, txt)
	}
}

func TestLargeMessageFrameAndOversizedRejection(t *testing.T) {
	largeBody := strings.Repeat("A", 1200*1024) // > 1 MiB
	fb := &fakeBackend{
		fn: func(_ context.Context, req group.Request) (group.Response, error) {
			return group.Response{
				OK:      true,
				Settled: true,
				Message: &group.Message{Code: "gmsg_big", Body: req.Body},
			}, nil
		},
	}
	srv := NewServer(fb, Caller{PaneUID: "pn_1", DefaultGroup: "grp_1"}, Options{})
	reqBytes, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "group_reply",
			"arguments": map[string]any{
				"dispatch": "gdsp_big",
				"body":     largeBody,
			},
		},
	})
	resps, _ := runSession(t, srv, string(reqBytes))
	if len(resps) != 1 || resps[0]["error"] != nil {
		t.Fatalf("expected large frame success, got len=%d resp=%v", len(resps), resps)
	}
	if len(fb.calls) != 1 || len(fb.calls[0].Body) != len(largeBody) {
		t.Fatalf("large body truncated: got %d want %d", len(fb.calls[0].Body), len(largeBody))
	}

	// Oversized line relative to custom MaxLineBytes emits -32600 and writes log to stderr.
	smallSrv := NewServer(fb, Caller{}, Options{MaxLineBytes: 128})
	resps, stderr := runSession(t, smallSrv, `{"jsonrpc":"2.0","id":1,"method":"ping","params":"`+strings.Repeat("x", 256)+`"}`)
	if len(resps) != 1 {
		t.Fatalf("expected 1 error response, got %d", len(resps))
	}
	if code := int(resps[0]["error"].(map[string]any)["code"].(float64)); code != -32600 {
		t.Fatalf("expected -32600, got %d", code)
	}
	if !strings.Contains(stderr, "exceeded max size") {
		t.Fatalf("expected max size log on stderr, got %q", stderr)
	}
}

func TestServeStopsOnContextCancel(t *testing.T) {
	pr, pw := io.Pipe()
	defer pw.Close()
	defer pr.Close()

	srv := NewServer(&fakeBackend{}, Caller{}, Options{})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- srv.Serve(ctx, pr, io.Discard)
	}()

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("expected nil error on ctx cancel, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Serve did not exit after context cancellation")
	}
}

func TestFormatClientConfig(t *testing.T) {
	tmp := t.TempDir()
	bin := filepath.Join(tmp, "my dodo", "bin", "dodo")
	dir := filepath.Join(tmp, "project")

	for _, client := range SupportedClients {
		out, err := FormatClientConfig(PrintConfigOptions{
			Client:     client,
			BinaryPath: bin,
			Dir:        dir,
		})
		if err != nil {
			t.Fatalf("FormatClientConfig(%s) error: %v", client, err)
		}
		if !strings.Contains(out, "mcp") || !strings.Contains(out, "group") {
			t.Fatalf("FormatClientConfig(%s) missing mcp group args:\n%s", client, out)
		}
		switch client {
		case "generic", "gemini", "cursor":
			var parsed map[string]any
			if err := json.Unmarshal([]byte(out), &parsed); err != nil {
				t.Fatalf("%s invalid JSON: %v\n%s", client, err, out)
			}
			entry := parsed["mcpServers"].(map[string]any)[ServerName].(map[string]any)
			if entry["command"] != bin {
				t.Fatalf("%s command=%v want %q", client, entry["command"], bin)
			}
			argsJSON, _ := json.Marshal(entry["args"])
			wantArgs, _ := json.Marshal([]string{"mcp", "group", "--dir", dir})
			if string(argsJSON) != string(wantArgs) {
				t.Fatalf("%s args=%s want %s", client, argsJSON, wantArgs)
			}
		case "opencode":
			var parsed map[string]any
			if err := json.Unmarshal([]byte(out), &parsed); err != nil {
				t.Fatalf("opencode invalid JSON: %v\n%s", err, out)
			}
			entry := parsed["mcp"].(map[string]any)[ServerName].(map[string]any)
			if entry["type"] != "local" || entry["enabled"] != true {
				t.Fatalf("unexpected opencode entry: %#v", entry)
			}
			cmdJSON, _ := json.Marshal(entry["command"])
			wantCmd, _ := json.Marshal([]string{bin, "mcp", "group", "--dir", dir})
			if string(cmdJSON) != string(wantCmd) {
				t.Fatalf("opencode command=%s want %s", cmdJSON, wantCmd)
			}
		case "claude":
			wantPrefix := "claude mcp add dodo-group -- "
			if !strings.HasPrefix(out, wantPrefix) {
				t.Fatalf("unexpected claude command: %s", out)
			}
			if runtime.GOOS == "windows" {
				if !strings.Contains(out, windowsQuote(bin)) || !strings.Contains(out, windowsQuote(dir)) {
					t.Fatalf("expected Windows-quoted claude command: %s", out)
				}
			} else if !strings.Contains(out, "'"+bin+"'") || !strings.Contains(out, dir) {
				t.Fatalf("unexpected POSIX claude command: %s", out)
			}
			jsonOut, err := FormatClientConfig(PrintConfigOptions{Client: "claude", BinaryPath: bin, JSON: true})
			if err != nil || !strings.Contains(jsonOut, `"mcpServers"`) {
				t.Fatalf("claude --json failed: err=%v out=%s", err, jsonOut)
			}
		case "codex":
			if !strings.Contains(out, "[mcp_servers.dodo-group]") {
				t.Fatalf("unexpected codex TOML: %s", out)
			}
			if !strings.Contains(out, "command = "+tomlQuote(bin)) || !strings.Contains(out, tomlQuote(dir)) {
				t.Fatalf("codex TOML missing quoted paths:\n%s", out)
			}
			if !strings.Contains(out, `env_vars = ["DODO_DAEMON_SOCK", "DODO_DAEMON_ID", "DODO_PANE_UID", "DODO_PANE_REF", "DODO_GROUP_ID"]`) {
				t.Fatalf("codex TOML missing env_vars:\n%s", out)
			}
			jsonOut, err := FormatClientConfig(PrintConfigOptions{Client: "codex", BinaryPath: bin, JSON: true})
			if err != nil || !strings.Contains(jsonOut, `"mcpServers"`) {
				t.Fatalf("codex --json failed: err=%v out=%s", err, jsonOut)
			}
		}
	}

	// Bare binary name must remain "dodo" instead of being joined with cwd.
	bareOut, err := FormatClientConfig(PrintConfigOptions{Client: "generic", BinaryPath: "dodo"})
	if err != nil {
		t.Fatalf("FormatClientConfig bare binary error: %v", err)
	}
	var bareParsed map[string]any
	if err := json.Unmarshal([]byte(bareOut), &bareParsed); err != nil {
		t.Fatalf("bare generic invalid JSON: %v", err)
	}
	if cmd := bareParsed["mcpServers"].(map[string]any)[ServerName].(map[string]any)["command"]; cmd != "dodo" {
		t.Fatalf("expected bare binary 'dodo', got %v", cmd)
	}

	if _, err := FormatClientConfig(PrintConfigOptions{Client: "unknown"}); err == nil {
		t.Fatal("expected error for unsupported client")
	}
}

func TestServerJSONRPCInvalidRequestAndIDValidation(t *testing.T) {
	srv := NewServer(nil, Caller{}, Options{})
	cases := []string{
		`{}`,
		`{"foo":"bar"}`,
		`[]`,
		`123`,
		`null`,
		`{"jsonrpc":"2.0","id":null,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":true,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":{},"method":"ping"}`,
	}
	var in bytes.Buffer
	for _, c := range cases {
		in.WriteString(c + "\n")
	}
	var out bytes.Buffer
	if err := srv.Serve(context.Background(), &in, &out); err != nil {
		t.Fatalf("Serve error: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != len(cases) {
		t.Fatalf("expected %d error responses, got %d:\n%s", len(cases), len(lines), out.String())
	}
	for i, line := range lines {
		var resp rpcResponse
		if err := json.Unmarshal([]byte(line), &resp); err != nil {
			t.Fatalf("case %d invalid JSON %q: %v", i, line, err)
		}
		if resp.Error == nil || resp.Error.Code != errCodeInvalidRequest {
			t.Fatalf("case %d (%s) expected -32600, got %s", i, cases[i], line)
		}
	}

	// Preserve valid id on field type mismatch and ignore uppercase "ID" clobber.
	var mismatchIn, mismatchOut bytes.Buffer
	mismatchIn.WriteString(`{"jsonrpc":"2.0","id":7,"method":123}` + "\n")
	mismatchIn.WriteString(`{"jsonrpc":"2.0","id":9,"ID":{},"method":"ping"}` + "\n")
	if err := srv.Serve(context.Background(), &mismatchIn, &mismatchOut); err != nil {
		t.Fatalf("Serve mismatch error: %v", err)
	}
	mLines := strings.Split(strings.TrimSpace(mismatchOut.String()), "\n")
	if len(mLines) != 2 || !strings.Contains(mLines[0], `"id":7`) || !strings.Contains(mLines[1], `"id":9`) {
		t.Fatalf("unexpected id handling output:\n%s", mismatchOut.String())
	}
}

func TestProjectRoundRedactsLoopGuardTargetsAndWindowsQuote(t *testing.T) {
	r := &group.Round{
		Mode: "parallel",
		Root: 1,
		LoopGuard: group.LoopGuardState{
			Paused: true,
			Pending: []group.PendingTrigger{
				{
					RoundSeq:       1,
					TriggerMsgCode: "m1",
					SenderAlias:    "alice",
					TargetAliases:  []string{"bob"},
					Targets:        []group.PendingTarget{{MemberID: "mbr_secret", PaneUID: "pn_secret"}},
				},
			},
		},
	}
	b, err := json.Marshal(projectRound(r))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "mbr_secret") || strings.Contains(string(b), "pn_secret") || strings.Contains(string(b), `"memberId"`) || strings.Contains(string(b), `"paneUid"`) {
		t.Fatalf("projectRound leaked LoopGuard internal IDs: %s", string(b))
	}
	if got := windowsQuote(`C:\My Projects\`); got != `"C:\My Projects\\"` {
		t.Fatalf("windowsQuote trailing backslash got %s", got)
	}
	if got := windowsQuote(`C:\R&D\dodo.exe`); got != `"C:\R&D\dodo.exe"` {
		t.Fatalf("windowsQuote metachar got %s", got)
	}
}
