package core

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"dodo/internal/agent/llm"
	"dodo/internal/config"
	"dodo/internal/workspace"
)

type coreRoundTripFunc func(*http.Request) (*http.Response, error)

func (f coreRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestWorkspaceManagerToolResolverWiringAndLiveMCPReconcile(t *testing.T) {
	dir := t.TempDir()
	fakeBinDir := filepath.Join(dir, "custom-bin")
	if err := os.MkdirAll(fakeBinDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fakeTool := filepath.Join(fakeBinDir, "dodo-custom-tool")
	if err := os.WriteFile(fakeTool, []byte("#!/bin/sh\necho ok\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	cfg := config.Default()
	cfg.ExtraPaths = []string{fakeBinDir}
	cfg.Tools = map[string]string{"demo": fakeTool}

	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        dir,
		Config:      cfg,
		SkipTermPTY: true,
	})
	defer mgr.Close()

	// Verify LocalBackend receives ExtraPaths + Tools on startup.
	lb, ok := mgr.Backend().(*workspace.LocalBackend)
	if !ok {
		t.Fatalf("expected *workspace.LocalBackend")
	}
	if got, err := lb.LookPath(context.Background(), "dodo-custom-tool"); err != nil || got != fakeTool {
		t.Fatalf("LocalBackend LookPath failed to use ExtraPaths: got=%q err=%v", got, err)
	}

	// UpdateConfig refreshes ToolResolver dynamically.
	cfg2 := cfg
	cfg2.ExtraPaths = nil
	mgr.UpdateConfig(cfg2)
	if got := lb.ToolResolver().Config().ExtraPaths; len(got) != 0 {
		t.Fatalf("expected ExtraPaths updated to empty, got %v", got)
	}

	// Verify live AgentController.UpdateConfig reconciles MCP servers!
	var mcpCalls atomic.Int32
	rt := coreRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		mcpCalls.Add(1)
		var req struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		var respObj map[string]any
		switch req.Method {
		case "initialize":
			respObj = map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"protocolVersion": "2025-06-18",
					"serverInfo":      map[string]any{"name": "live-mcp", "version": "1.0"},
					"capabilities":    map[string]any{"tools": map[string]any{}},
				},
			}
		case "tools/list":
			respObj = map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]any{"tools": []any{}},
			}
		default:
			respObj = map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{}}
		}
		raw, _ := json.Marshal(respObj)
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(bytes.NewReader(raw)),
		}, nil
	})

	cfg3 := testNativeConfig("openai", "gpt-5.4")
	cfg3.AgentSecrets = map[string]string{"openai": "sk-test-hot-mcp"}
	ws := mgr.ActiveWorkspace()
	var ag *AgentController
	for _, p := range ws.Panes {
		if p.Agent != nil {
			ag = p.Agent
			break
		}
	}
	if ag == nil {
		t.Fatal("expected primary AgentController")
	}
	ag.SetProviderFactory(func(id string, pcfg config.LLMProviderConfig, apiKey, proxyURL string) (llm.Provider, error) {
		return fakeLiveProvider{}, nil
	})
	mgr.UpdateConfig(cfg3)
	initRes, err := ag.initNativeRunner()
	if err != nil {
		t.Fatalf("initNativeRunner: %v", err)
	}
	initRes.runner.sess.SetMCPHTTPTransport(rt)
	if !ag.installNativeRunner(context.Background(), initRes, nil) {
		t.Fatal("installNativeRunner failed")
	}

	// Now hot-add an HTTP MCP server via UpdateConfig and verify ReconcileMCPServers connects it live!
	cfg4 := cfg3
	cfg4.NativeAgent = config.CloneNativeAgentConfig(cfg3.NativeAgent)
	cfg4.NativeAgent.MCPServers = map[string]config.MCPServerConfig{
		"live": {Transport: "http", URL: "https://mcp.example.test/rpc"},
	}
	mgr.UpdateConfig(cfg4)

	deadline := time.Now().Add(3 * time.Second)
	connected := false
	for time.Now().Before(deadline) {
		for _, m := range initRes.runner.sess.MCPStatus() {
			if m.ID == "live" && m.State == "connected" {
				connected = true
				break
			}
		}
		if connected {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !connected {
		t.Fatalf("expected UpdateConfig to hot-reconcile live MCP server, statuses=%+v calls=%d", initRes.runner.sess.MCPStatus(), mcpCalls.Load())
	}
}

type fakeLiveProvider struct{}

func (fakeLiveProvider) ID() string   { return "openai" }
func (fakeLiveProvider) Kind() string { return "openai-responses" }
func (fakeLiveProvider) Capabilities() llm.ProviderCapabilities {
	return llm.ProviderCapabilities{SupportsTools: true}
}
func (fakeLiveProvider) Stream(_ context.Context, _ llm.StreamRequest, onEvent func(llm.StreamEvent)) (llm.Usage, string, error) {
	onEvent(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "ok"})
	return llm.Usage{}, "end_turn", nil
}
