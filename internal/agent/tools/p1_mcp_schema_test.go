package tools

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dodo/internal/config"
)

func TestMCPToolSearchBrowseModeResourcesAndSchemaNoise(t *testing.T) {
	var hits atomic.Int32
	handler := newFullMockMCPHandler(t, "Bearer ok", &hits)
	reg := DefaultRegistry()
	mgr := NewMCPManager(reg, nil, nil)
	mgr.SetDeferredLoadingMode("always")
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

	// 1. Empty query browses tools AND exposes Resource URIs without activating into StableSpecs.
	browse := mgr.SearchTools("", "", 8, nil)
	if !strings.Contains(browse, MCPToolName("docs", "query_docs")) {
		t.Fatalf("browse output missing tool listing:\n%s", browse)
	}
	if !strings.Contains(browse, "docs://arch") {
		t.Fatalf("browse output missing MCP resource URI:\n%s", browse)
	}
	if len(reg.StableSpecs(true)) != beforeLen {
		t.Fatalf("browse-mode mcp_tool_search must NOT activate tools: before=%d after=%d", beforeLen, len(reg.StableSpecs(true)))
	}

	// 2. JSON Schema keywords ("string", "object", "properties", "required") must NOT match unrelated tools.
	for _, noise := range []string{"string", "object", "properties", "required"} {
		out := mgr.SearchTools(noise, "", 8, nil)
		if strings.Contains(out, "Activated") {
			t.Fatalf("JSON schema keyword %q falsely matched & activated tools:\n%s", noise, out)
		}
	}
	if len(reg.StableSpecs(true)) != beforeLen {
		t.Fatalf("noise search mutated StableSpecs")
	}

	// 3. Searching "resource" activates mcp_read_resource AND displays resource URIs.
	resOut := mgr.SearchTools("resource", "", 8, nil)
	if !strings.Contains(resOut, "mcp_read_resource") || !strings.Contains(resOut, "docs://arch") {
		t.Fatalf("expected resource search to activate mcp_read_resource and list URIs:\n%s", resOut)
	}
}

func TestMCPStdioDisconnectDetectionAndServerPing(t *testing.T) {
	// Pipe pair: serverWrites -> client.stdout; client.stdin -> serverReads.
	cOutR, sOutW := io.Pipe()
	sInR, cInW := io.Pipe()

	client := &MCPClient{
		id:          "stdio-srv",
		transport:   "stdio",
		stdin:       cInW,
		stdout:      bufio.NewReaderSize(cOutR, 64*1024),
		pending:     make(map[int64]chan json.RawMessage),
		redactedSet: map[string]struct{}{},
	}
	go client.readLoop()

	// Verify server-initiated "ping" JSON-RPC request receives a valid response.
	gotReply := make(chan string, 1)
	go func() {
		br := bufio.NewReader(sInR)
		line, _ := br.ReadString('\n')
		gotReply <- line
	}()
	_, _ = sOutW.Write([]byte(`{"jsonrpc":"2.0","id":77,"method":"ping"}` + "\n"))
	select {
	case line := <-gotReply:
		if !strings.Contains(line, `"id":77`) || !strings.Contains(line, `"result":{}`) {
			t.Fatalf("unexpected ping reply: %q", line)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for client ping reply")
	}

	// Wire client into MCPManager and close server stdout to simulate crash.
	reg := DefaultRegistry()
	var mu sync.Mutex
	disconnectedCh := make(chan MCPServerStatus, 1)
	mgr := NewMCPManager(reg, nil, func(snaps []MCPServerStatus) {
		mu.Lock()
		defer mu.Unlock()
		for _, st := range snaps {
			if st.ID == "stdio-srv" && st.State == MCPStateError {
				select {
				case disconnectedCh <- st:
				default:
				}
			}
		}
	})
	defer mgr.CloseAll()

	desc := MCPToolDescriptor{ServerID: "stdio-srv", Name: "echo", Description: "echo"}
	mgr.mu.Lock()
	mgr.servers["stdio-srv"] = &managedMCPServer{
		attemptGen: 1,
		client:     client,
		status:     MCPServerStatus{ID: "stdio-srv", State: MCPStateConnected, Tools: []MCPToolDescriptor{desc}},
	}
	reg.Register(MCPToolAdapter{Client: client, Desc: desc})
	mgr.mu.Unlock()
	client.SetOnDisconnect(func(err error) {
		mgr.handleClientDisconnect("stdio-srv", 1, client, err)
	})

	_ = sOutW.Close()
	select {
	case st := <-disconnectedCh:
		if !strings.Contains(st.LastError, "disconnected") {
			t.Fatalf("expected disconnect LastError, got %+v", st)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("MCPManager did not detect stdio server crash")
	}
	if _, ok := reg.Get(MCPToolName("stdio-srv", "echo")); ok {
		t.Fatal("dead stdio server tool remained registered after crash")
	}
}

func TestMCPDeferredLoadingAutoThresholdAndLockPrefix(t *testing.T) {
	var hits atomic.Int32
	handler := newFullMockMCPHandler(t, "Bearer ok", &hits)

	reg := DefaultRegistry()
	mgr := NewMCPManager(reg, nil, nil)
	mgr.SetDeferredLoadingMode("auto")
	mgr.httpTransport = handlerRoundTripper{handler: handler}
	defer mgr.CloseAll()

	// 1 tool (<= 6) before LockToolPrefix() loads eagerly in "auto" mode.
	e1 := config.DiscoveredMCPServer{
		ID:     "small",
		Source: "global",
		Config: config.MCPServerConfig{Transport: "http", URL: "https://mock-small.local/rpc", Headers: map[string]string{"Authorization": "${secret:tok}"}},
	}
	s1 := config.SetBoundMCPSecret(nil, e1, "tok", "Bearer ok")
	mgr.Reconcile(context.Background(), []config.DiscoveredMCPServer{e1}, s1)
	if reg.IsDeferred(MCPToolName("small", "query_docs")) {
		t.Fatal("expected small MCP server (<=6 tools) before LockToolPrefix to load eagerly in auto mode")
	}

	// After LockToolPrefix(), late-arriving servers must stay deferred to preserve KV cache.
	mgr.LockToolPrefix()
	e2 := config.DiscoveredMCPServer{
		ID:     "late",
		Source: "global",
		Config: config.MCPServerConfig{Transport: "http", URL: "https://mock-late.local/rpc", Headers: map[string]string{"Authorization": "${secret:tok}"}},
	}
	s2 := config.SetBoundMCPSecret(s1, e2, "tok", "Bearer ok")
	mgr.Reconcile(context.Background(), []config.DiscoveredMCPServer{e1, e2}, s2)
	if !reg.IsDeferred(MCPToolName("late", "query_docs")) {
		t.Fatal("expected late-arriving MCP server after LockToolPrefix to stay deferred in auto mode")
	}
}

func TestMCPCallToolStructuredContentAndInvalidArgs(t *testing.T) {
	rt := handlerRoundTripper{handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var env struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&env)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      env.ID,
			"result": map[string]any{
				"content": []map[string]any{
					{"type": "resource", "resource": map[string]any{"uri": "mem://item/1", "text": "embedded text"}},
				},
				"structuredContent": map[string]any{"count": 42},
			},
		})
	})}
	c := &MCPClient{
		id:          "http-srv",
		transport:   "http",
		cfg:         config.MCPServerConfig{Transport: "http", URL: "https://mock.local/rpc"},
		httpClient:  &http.Client{Transport: rt},
		redactedSet: map[string]struct{}{},
	}

	// Invalid JSON arguments must fail cleanly instead of sending {}.
	if _, isErr, err := c.CallTool(context.Background(), "t", json.RawMessage(`{bad`)); err == nil || !isErr {
		t.Fatalf("expected invalid JSON args to fail, got isErr=%v err=%v", isErr, err)
	}

	text, isErr, err := c.CallTool(context.Background(), "t", json.RawMessage(`{"a":1}`))
	if err != nil || isErr {
		t.Fatalf("CallTool failed: isErr=%v err=%v", isErr, err)
	}
	if !strings.Contains(text, "embedded text") || !strings.Contains(text, `"count":42`) {
		t.Fatalf("expected embedded resource text and structuredContent, got:\n%s", text)
	}
}

func TestInboxSchemaSlimmedAndOutputShaped(t *testing.T) {
	schema := InboxTool{}.Schema()
	if !json.Valid(schema) {
		t.Fatal("slimmed Inbox schema is invalid JSON")
	}
	if len(schema) > 1600 {
		t.Fatalf("Inbox schema too large: %d bytes (expected <= 1600)", len(schema))
	}
	big := strings.Repeat("message line content\n", 2000)
	out := (InboxTool{}).Execute(context.Background(), &ExecContext{
		ScratchDir: t.TempDir(),
		InboxHandler: func(context.Context, InboxRequest) (string, error) {
			return big, nil
		},
	}, json.RawMessage(`{"action":"list"}`))
	if out.IsError || len(out.Text) >= len(big) || out.SpillPath == "" {
		t.Fatalf("expected oversized Inbox output to be shaped and spilled, len=%d spill=%q", len(out.Text), out.SpillPath)
	}
	// Verify Registry.Unregister cleans up activated/activeOrder and SpecsForMode skips deferred tools.
	reg := NewRegistry(ReadTool{})
	reg.RegisterDeferred(MCPToolSearchTool{})
	for _, sp := range reg.SpecsForMode("auto", true) {
		if sp.Name == "mcp_tool_search" {
			t.Fatal("SpecsForMode leaked deferred tool")
		}
	}
	reg.ActivateDeferred("mcp_tool_search")
	reg.Unregister("mcp_tool_search")
	if len(reg.activeOrder) != 0 || reg.activated["mcp_tool_search"] {
		t.Fatalf("Unregister leaked activated/activeOrder state: %+v %+v", reg.activated, reg.activeOrder)
	}
	_ = bytes.TrimSpace(schema)
}

func TestMCPAutoReconcilePreservesEagerResourceTool(t *testing.T) {
	var hits atomic.Int32
	reg := DefaultRegistry()
	mgr := NewMCPManager(reg, nil, nil)
	mgr.SetDeferredLoadingMode("auto")
	mgr.httpTransport = handlerRoundTripper{handler: newFullMockMCPHandler(t, "Bearer ok", &hits)}
	defer mgr.CloseAll()
	entry := config.DiscoveredMCPServer{ID: "docs", Source: "global", Config: config.MCPServerConfig{Transport: "http", URL: "https://mock-docs.local/rpc", Headers: map[string]string{"Authorization": "${secret:tok}"}}}
	secrets := config.SetBoundMCPSecret(nil, entry, "tok", "Bearer ok")
	reconcile := func() { mgr.Reconcile(context.Background(), []config.DiscoveredMCPServer{entry}, secrets) }
	reconcile()
	if _, ok := reg.Get("mcp_read_resource"); !ok || reg.IsDeferred("mcp_read_resource") {
		t.Fatal("expected eager resource tool")
	}
	before := reg.StableSpecs(true)
	mgr.LockToolPrefix()
	reconcile()
	if reg.IsDeferred("mcp_read_resource") || len(reg.StableSpecs(true)) != len(before) {
		t.Fatal("unchanged reconcile hid an existing resource tool")
	}
}
