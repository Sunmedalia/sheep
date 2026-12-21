package main

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/daemon"
	"dodo/internal/group"
	"dodo/internal/groupmcp"
)

func TestMCPGroupEndToEndAndAuth(t *testing.T) {
	t.Setenv("DODO_PANE_UID", "")
	t.Setenv("DODO_PANE_REF", "")
	t.Setenv("DODO_GROUP_ID", "")

	root := t.TempDir()
	const daemonID = "mcp"
	cfgPath := filepath.Join(root, "config.json")
	sockPath := daemon.DaemonEndpoint(root, cfgPath, daemonID)
	metaPath := filepath.Join(root, "daemon.json")

	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        root,
		Config:      config.Default(),
		InboxPath:   filepath.Join(root, "inbox.jsonl"),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	srv, err := daemon.NewServer(daemonID, sockPath, metaPath, cfgPath, "0.2.0-test", root)
	if err != nil {
		t.Fatalf("daemon.NewServer: %v", err)
	}
	defer srv.Close()
	srv.SetControlHandler(mgr.HandleControlRPC)
	srv.Start(0)

	eng, err := mgr.GroupEngine()
	if err != nil {
		t.Fatalf("GroupEngine: %v", err)
	}
	store := eng.Store()

	// Create two groups: alpha (caller belongs) and beta (caller must NOT access).
	alpha, err := store.CreateGroup("alpha", "MCP E2E test", 1, group.DefaultPolicy())
	if err != nil {
		t.Fatalf("create alpha: %v", err)
	}
	beta, err := store.CreateGroup("beta", "Private group", 1, group.DefaultPolicy())
	if err != nil {
		t.Fatalf("create beta: %v", err)
	}

	// Grab a real running native pane UID for alice.
	cands, err := mgr.ListGroupCandidates(alpha.ID)
	if err != nil {
		t.Fatalf("ListGroupCandidates: %v", err)
	}
	alicePaneUID := ""
	for _, c := range cands {
		if c.Kind == "running_pane" && c.PaneUID != "" {
			alicePaneUID = c.PaneUID
			break
		}
	}
	if alicePaneUID == "" {
		t.Fatalf("expected running pane candidate, got %+v", cands)
	}

	// Register alice (bound to real pane) and bob (synthetic peer pane for handoff).
	if _, err := store.AddMember(group.Member{
		GroupID:      alpha.ID,
		Alias:        "alice",
		AgentID:      "claude",
		DisplayName:  "Alice",
		Role:         "Reviewer",
		Source:       group.SourceAttached,
		PaneUID:      alicePaneUID,
		WorktreeMode: group.WorktreeShared,
	}, false); err != nil {
		t.Fatalf("add alice: %v", err)
	}
	if _, err := store.AddMember(group.Member{
		GroupID:      alpha.ID,
		Alias:        "bob",
		AgentID:      "codex",
		DisplayName:  "Bob",
		Role:         "Verifier",
		Source:       group.SourceSpawned,
		PaneUID:      "pn_bob_peer",
		WorktreeMode: group.WorktreeShared,
	}, false); err != nil {
		t.Fatalf("add bob: %v", err)
	}

	// Seed a discussion round + dispatch to alice + pinned human decision in alpha, and a secret message in beta.
	postEng := group.NewEngine(store, nil)
	prompt, err := postEng.PostMessage(group.PostInput{
		GroupRef:    alpha.ID,
		SenderType:  group.SenderHuman,
		SenderAlias: "human",
		Body:        "@alice review token verification logic",
	})
	if err != nil || len(prompt.Dispatches) != 1 {
		t.Fatalf("seed alpha prompt failed: res=%+v err=%v", prompt, err)
	}
	dispID := prompt.Dispatches[0].ID
	if _, err := postEng.PostMessage(group.PostInput{
		GroupRef:    alpha.ID,
		SenderType:  group.SenderHuman,
		SenderAlias: "human",
		ReplyToRef:  prompt.Message.Code,
		Intent:      "decision",
		Body:        "Enforce HS256/RS256 allowlist",
	}); err != nil {
		t.Fatalf("seed decision failed: %v", err)
	}
	if _, err := postEng.PostMessage(group.PostInput{
		GroupRef:    beta.ID,
		SenderType:  group.SenderHuman,
		SenderAlias: "human",
		Body:        "TOP_SECRET_BETA_MESSAGE",
	}); err != nil {
		t.Fatalf("seed beta message failed: %v", err)
	}

	// Configure caller environment as alice inside group alpha.
	t.Setenv("DODO_PANE_UID", alicePaneUID)
	t.Setenv("DODO_GROUP_ID", alpha.ID)

	requests := []map[string]any{
		{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{"protocolVersion": "2025-03-26"}},
		{"jsonrpc": "2.0", "method": "notifications/initialized"},
		{"jsonrpc": "2.0", "id": 2, "method": "ping"},
		{"jsonrpc": "2.0", "id": 3, "method": "tools/list"},
		{"jsonrpc": "2.0", "id": 4, "method": "tools/call", "params": map[string]any{"name": "group_members", "arguments": map[string]any{}}},
		{"jsonrpc": "2.0", "id": 5, "method": "tools/call", "params": map[string]any{"name": "group_read", "arguments": map[string]any{"limit": 10}}},
		{"jsonrpc": "2.0", "id": 6, "method": "tools/call", "params": map[string]any{"name": "group_decisions", "arguments": map[string]any{}}},
		{"jsonrpc": "2.0", "id": 7, "method": "tools/call", "params": map[string]any{"name": "group_round", "arguments": map[string]any{}}},
		{"jsonrpc": "2.0", "id": 8, "method": "tools/call", "params": map[string]any{"name": "group_search", "arguments": map[string]any{"query": "allowlist"}}},
		{"jsonrpc": "2.0", "id": 9, "method": "tools/call", "params": map[string]any{
			"name": "group_reply",
			"arguments": map[string]any{
				"dispatch":   dispID,
				"reply_to":   prompt.Message.Code,
				"body":       "Verified token check; handing off to @bob.",
				"handoff_to": []string{"bob"},
			},
		}},
		// Cross-group unauthorized access checks on beta:
		{"jsonrpc": "2.0", "id": 10, "method": "tools/call", "params": map[string]any{"name": "group_read", "arguments": map[string]any{"group": beta.ID}}},
		{"jsonrpc": "2.0", "id": 11, "method": "tools/call", "params": map[string]any{"name": "group_members", "arguments": map[string]any{"group": beta.ID}}},
		{"jsonrpc": "2.0", "id": 12, "method": "tools/call", "params": map[string]any{"name": "group_decisions", "arguments": map[string]any{"group": beta.ID}}},
		{"jsonrpc": "2.0", "id": 13, "method": "tools/call", "params": map[string]any{"name": "group_round", "arguments": map[string]any{"group": beta.ID}}},
		{"jsonrpc": "2.0", "id": 14, "method": "tools/call", "params": map[string]any{"name": "group_search", "arguments": map[string]any{"group": beta.ID, "query": "SECRET"}}},
		{"jsonrpc": "2.0", "id": 15, "method": "tools/call", "params": map[string]any{
			"name": "group_reply",
			"arguments": map[string]any{
				"group":    beta.ID,
				"dispatch": dispID,
				"body":     "wrong group",
			},
		}},
	}

	var stdin bytes.Buffer
	for _, r := range requests {
		b, _ := json.Marshal(r)
		stdin.Write(b)
		stdin.WriteByte('\n')
	}
	var stdout, stderr bytes.Buffer
	code, err := runMCPCLIWithContext(context.Background(), muxGlobalOpts{SocketPath: sockPath}, []string{"group"}, muxCLIEnv{
		Stdin:  &stdin,
		Stdout: &stdout,
		Stderr: &stderr,
	})
	if err != nil || code != 0 {
		t.Fatalf("dodo mcp group failed: code=%d err=%v stderr=%s", code, err, stderr.String())
	}

	var resps []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(stdout.String()), "\n") {
		var obj map[string]any
		if err := json.Unmarshal([]byte(line), &obj); err != nil {
			t.Fatalf("invalid stdout JSON line %q: %v", line, err)
		}
		resps = append(resps, obj)
	}
	// 16 requests - 1 notification = 15 responses
	if len(resps) != 15 {
		t.Fatalf("expected 15 responses, got %d:\n%s", len(resps), stdout.String())
	}

	toolText := func(id int) (string, bool) {
		for _, r := range resps {
			if int(r["id"].(float64)) == id {
				res := r["result"].(map[string]any)
				isErr, _ := res["isError"].(bool)
				text := res["content"].([]any)[0].(map[string]any)["text"].(string)
				return text, isErr
			}
		}
		t.Fatalf("missing response id=%d", id)
		return "", false
	}

	if txt, isErr := toolText(4); isErr || !strings.Contains(txt, `"alias":"alice"`) || !strings.Contains(txt, `"alias":"bob"`) || !strings.Contains(txt, `"role":"Reviewer"`) {
		t.Fatalf("group_members failed: isErr=%v txt=%s", isErr, txt)
	}
	if txt, isErr := toolText(5); isErr || !strings.Contains(txt, "review token verification logic") {
		t.Fatalf("group_read failed: isErr=%v txt=%s", isErr, txt)
	}
	if txt, isErr := toolText(6); isErr || !strings.Contains(txt, "HS256/RS256") {
		t.Fatalf("group_decisions failed: isErr=%v txt=%s", isErr, txt)
	}
	if txt, isErr := toolText(7); isErr || !strings.Contains(txt, prompt.Message.Code) {
		t.Fatalf("group_round failed: isErr=%v txt=%s", isErr, txt)
	}
	if txt, isErr := toolText(8); isErr || !strings.Contains(txt, "allowlist") {
		t.Fatalf("group_search failed: isErr=%v txt=%s", isErr, txt)
	}
	if txt, isErr := toolText(9); isErr || !strings.Contains(txt, `"settled":true`) {
		t.Fatalf("group_reply failed: isErr=%v txt=%s", isErr, txt)
	}

	// Verify handoff_to=["bob"] actually created a dispatch for bob in alpha.
	round, err := store.Round(alpha.ID, prompt.Message.Code)
	if err != nil {
		t.Fatalf("Round: %v", err)
	}
	foundBob := false
	for _, d := range round.Dispatches {
		if d.MemberAlias == "bob" {
			foundBob = true
		}
	}
	if !foundBob {
		t.Fatalf("expected handoff dispatch for bob in round, got %+v", round.Dispatches)
	}

	// Verify every cross-group attempt (ids 10..15) was rejected with unauthorized.
	for id := 10; id <= 15; id++ {
		txt, isErr := toolText(id)
		if !isErr || !strings.Contains(txt, group.ErrUnauthorized.Error()) {
			t.Fatalf("expected unauthorized for id=%d, got isErr=%v txt=%s", id, isErr, txt)
		}
		if strings.Contains(txt, "TOP_SECRET_BETA_MESSAGE") {
			t.Fatalf("beta message leaked on id=%d", id)
		}
	}

	// Verify internal paneUid / memberId fields are never leaked by group_read / group_round / group_reply.
	for _, id := range []int{5, 7, 9} {
		txt, _ := toolText(id)
		if strings.Contains(txt, `"senderPaneUid"`) || strings.Contains(txt, `"paneUid"`) || strings.Contains(txt, `"memberId"`) {
			t.Fatalf("internal identity field leaked in id=%d response: %s", id, txt)
		}
	}

	// Launching dodo mcp group with empty DODO_PANE_UID / DODO_PANE_REF must fail closed.
	t.Setenv("DODO_PANE_UID", "")
	t.Setenv("DODO_PANE_REF", "")
	var fcIn, fcOut, fcErr bytes.Buffer
	for i, tool := range []string{"group_read", "group_members", "group_decisions", "group_round"} {
		b, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      i + 1,
			"method":  "tools/call",
			"params":  map[string]any{"name": tool, "arguments": map[string]any{"group": alpha.ID}},
		})
		fcIn.Write(b)
		fcIn.WriteByte('\n')
	}
	if code, err := runMCPCLIWithContext(context.Background(), muxGlobalOpts{SocketPath: sockPath}, []string{"group"}, muxCLIEnv{
		Stdin:  &fcIn,
		Stdout: &fcOut,
		Stderr: &fcErr,
	}); err != nil || code != 0 {
		t.Fatalf("fail-closed mcp run failed: code=%d err=%v stderr=%s", code, err, fcErr.String())
	}
	for _, line := range strings.Split(strings.TrimSpace(fcOut.String()), "\n") {
		if !strings.Contains(line, `"isError":true`) || !strings.Contains(line, group.ErrUnauthorized.Error()) {
			t.Fatalf("expected fail-closed unauthorized response with empty caller env, got: %s", line)
		}
	}
}

func TestMCPPrintConfigCLI(t *testing.T) {
	for _, client := range groupmcp.SupportedClients {
		var out, errBuf bytes.Buffer
		code, err := runMCPCLIWithGlobals(muxGlobalOpts{}, []string{"print-config", "--client", client}, muxCLIEnv{
			Stdout: &out,
			Stderr: &errBuf,
		})
		if err != nil || code != 0 {
			t.Fatalf("print-config --client %s failed: code=%d err=%v", client, code, err)
		}
		if !strings.Contains(out.String(), "dodo-group") || !strings.Contains(out.String(), "mcp") {
			t.Fatalf("print-config --client %s unexpected output:\n%s", client, out.String())
		}
	}
}
