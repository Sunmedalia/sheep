package guiserver

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/daemon"
	"golang.org/x/net/websocket"
)

func startTestGUIServer(t *testing.T, skipPTY bool) (*Server, *core.WorkspaceManager) {
	t.Helper()
	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        t.TempDir(),
		Config:      config.Default(),
		SkipTermPTY: skipPTY,
	})
	t.Cleanup(func() { mgr.Close() })

	srv, err := New(Options{
		ListenAddr:       "127.0.0.1:0",
		Version:          "test",
		Hub:              NewDirectHub(mgr.Root(), mgr),
		DefaultProjectID: "local",
	})
	if err != nil {
		t.Fatalf("guiserver.New: %v", err)
	}
	if err := srv.Start(); err != nil {
		t.Fatalf("srv.Start: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	})
	return srv, mgr
}

func TestSecurityAndAuthFlow(t *testing.T) {
	srv, _ := startTestGUIServer(t, true)
	baseURL := "http://" + srv.Addr()

	// Unauthenticated API request must fail with 401.
	resp, err := http.Get(baseURL + "/api/v1/projects")
	if err != nil {
		t.Fatalf("GET projects: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", resp.StatusCode)
	}

	// DNS rebinding Host header must be rejected with 403.
	req, _ := http.NewRequest(http.MethodGet, baseURL+"/api/v1/health", nil)
	req.Host = "evil.example.com"
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("DNS rebinding request: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for forbidden host, got %d", resp.StatusCode)
	}

	// Authenticated POST with bad Origin must be rejected (CSRF guard).
	badReq, _ := http.NewRequest(http.MethodPost, baseURL+"/api/v1/projects/local/rpc", bytes.NewBufferString(`{"action":"gui.snapshot"}`))
	badReq.Header.Set("Authorization", "Bearer "+srv.AuthToken())
	badReq.Header.Set("Origin", "https://evil.example.com")
	badReq.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(badReq)
	if err != nil {
		t.Fatalf("CSRF request: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for bad origin, got %d", resp.StatusCode)
	}

	// Authenticated RPC succeeds with Bearer token.
	rpcReq, _ := http.NewRequest(http.MethodPost, baseURL+"/api/v1/projects/local/rpc", bytes.NewBufferString(`{"action":"gui.snapshot"}`))
	rpcReq.Header.Set("Authorization", "Bearer "+srv.AuthToken())
	rpcReq.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(rpcReq)
	if err != nil {
		t.Fatalf("RPC request: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", resp.StatusCode, string(body))
	}
	var out struct {
		OK     bool                       `json:"ok"`
		Result daemon.GUISnapshotResponse `json:"result"`
	}
	if err := json.Unmarshal(body, &out); err != nil || !out.OK || len(out.Result.Workspaces) == 0 {
		t.Fatalf("unexpected RPC response: err=%v body=%s", err, string(body))
	}
}

func TestWildcardBindAllowsRemoteHostHeader(t *testing.T) {
	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        t.TempDir(),
		Config:      config.Default(),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	srv, err := New(Options{
		ListenAddr:       "0.0.0.0:0",
		Version:          "test",
		Hub:              NewDirectHub(mgr.Root(), mgr),
		DefaultProjectID: "local",
	})
	if err != nil {
		t.Fatalf("guiserver.New: %v", err)
	}
	if !srv.isAllowedHost("devbox.internal:4040") {
		t.Fatal("expected wildcard bind server to allow non-loopback Host header")
	}
	if srv.isAllowedHost("") {
		t.Fatal("expected empty Host header to be rejected")
	}
}

func TestBinaryPTYWebSocketEcho(t *testing.T) {
	srv, mgr := startTestGUIServer(t, false)
	// Split a live terminal pane.
	raw, err := mgr.HandleControlRPC(context.Background(), daemon.ActionMuxSplit, json.RawMessage(`{"axis":"horizontal","kind":"terminal"}`))
	if err != nil {
		t.Fatalf("mux.split: %v", err)
	}
	var splitResp daemon.MuxSplitResponse
	if err := json.Unmarshal(raw, &splitResp); err != nil {
		t.Fatalf("unmarshal split: %v", err)
	}

	wsURL := "ws://" + srv.Addr() + "/api/v1/pty/ws?projectId=local&target=" + splitResp.Pane.UID
	cfg, err := websocket.NewConfig(wsURL, "http://"+srv.Addr())
	if err != nil {
		t.Fatalf("ws config: %v", err)
	}
	cfg.Header.Set("Authorization", "Bearer "+srv.AuthToken())
	conn, err := websocket.DialConfig(cfg)
	if err != nil {
		t.Fatalf("ws dial: %v", err)
	}
	defer conn.Close()

	// Send echo command after a brief shell startup delay.
	go func() {
		time.Sleep(250 * time.Millisecond)
		frame := append([]byte{wsFrameData}, []byte("echo DODO_WS_OK\r")...)
		_ = websocket.Message.Send(conn, frame)
	}()

	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	var acc strings.Builder
	for {
		var frame []byte
		if err := websocket.Message.Receive(conn, &frame); err != nil {
			t.Fatalf("ws recv failed before echo: %v (got %q)", err, acc.String())
		}
		if len(frame) > 1 && frame[0] == wsFrameData {
			acc.Write(frame[1:])
			if strings.Contains(acc.String(), "DODO_WS_OK") {
				return
			}
		}
	}
}

func TestDesktopExtraOriginCORSAndQueryTokenWS(t *testing.T) {
	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        t.TempDir(),
		Config:      config.Default(),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	srv, err := New(Options{
		ListenAddr:          "127.0.0.1:0",
		Version:             "test",
		Hub:                 NewDirectHub(mgr.Root(), mgr),
		DefaultProjectID:    "local",
		ExtraAllowedOrigins: []string{"wails://localhost", "wails://wails.localhost", "http://wails.localhost"},
		AllowQueryTokenWS:   true,
	})
	if err != nil {
		t.Fatalf("guiserver.New: %v", err)
	}
	if err := srv.Start(); err != nil {
		t.Fatalf("srv.Start: %v", err)
	}
	defer func() { _ = srv.Shutdown(context.Background()) }()

	// 1. OPTIONS preflight from allowlisted desktop origins succeeds with single-Origin CORS.
	for _, allowedOrigin := range []string{"wails://localhost", "wails://wails.localhost"} {
		req, _ := http.NewRequest(http.MethodOptions, "http://"+srv.Addr()+"/api/v1/health", nil)
		req.Header.Set("Origin", allowedOrigin)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("OPTIONS failed for %s: %v", allowedOrigin, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNoContent {
			t.Fatalf("expected 204 for allowlisted OPTIONS %s, got %d", allowedOrigin, resp.StatusCode)
		}
		if got := resp.Header.Get("Access-Control-Allow-Origin"); got != allowedOrigin {
			t.Fatalf("expected single-origin ACAO header %q, got %q", allowedOrigin, got)
		}
	}

	// 2. Non-allowlisted origin is still forbidden (403).
	badReq, _ := http.NewRequest(http.MethodOptions, "http://"+srv.Addr()+"/api/v1/health", nil)
	badReq.Header.Set("Origin", "https://evil.example")
	badResp, err := http.DefaultClient.Do(badReq)
	if err != nil {
		t.Fatalf("bad OPTIONS failed: %v", err)
	}
	badResp.Body.Close()
	if badResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for non-allowlisted origin, got %d", badResp.StatusCode)
	}

	// 3. Query-token WS upgrade succeeds from allowlisted desktop origins.
	wsURL := "ws://" + srv.Addr() + "/api/v1/events/ws?projectId=local&token=" + srv.AuthToken()
	for _, wsOrigin := range []string{"wails://localhost", "wails://wails.localhost"} {
		cfg, err := websocket.NewConfig(wsURL, wsOrigin)
		if err != nil {
			t.Fatalf("ws config (%s): %v", wsOrigin, err)
		}
		conn, err := websocket.DialConfig(cfg)
		if err != nil {
			t.Fatalf("ws dial with query token failed (%s): %v", wsOrigin, err)
		}
		conn.Close()
	}
}

func TestLoopbackHookBridgeRPC(t *testing.T) {
	srv, mgr := startTestGUIServer(t, true)
	hub := srv.hub
	hub.SetHookBridge("http://"+srv.Addr(), srv.AuthToken(), "/usr/local/bin/sheep-engine")
	wantURL := "http://" + srv.Addr() + "/api/v1/projects/local/rpc"
	if got := mgr.HookBridgeURL(); got != wantURL {
		t.Fatalf("HookBridgeURL() = %q, want %q", got, wantURL)
	}

	// Unauthenticated hook POST must be rejected.
	unauthReq, _ := http.NewRequest(http.MethodPost, wantURL, bytes.NewBufferString(`{"action":"mux.hook","payload":{"agent":"claude","event":"Stop"}}`))
	unauthReq.Header.Set("Content-Type", "application/json")
	unauthResp, err := http.DefaultClient.Do(unauthReq)
	if err != nil {
		t.Fatalf("unauth hook POST: %v", err)
	}
	unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated hook POST, got %d", unauthResp.StatusCode)
	}

	// Authenticated hook POST dispatches cleanly to mux.hook.
	body := `{"action":"mux.hook","payload":{"agent":"claude","event":"Stop","message":"done","cwd":` + mustJSONString(mgr.Root()) + `}}`
	req, _ := http.NewRequest(http.MethodPost, wantURL, bytes.NewBufferString(body))
	req.Header.Set("Authorization", "Bearer "+srv.AuthToken())
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("authenticated hook POST: %v", err)
	}
	respBody, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for authenticated hook POST, got %d body=%s", resp.StatusCode, string(respBody))
	}
	var out struct {
		OK     bool                   `json:"ok"`
		Result daemon.MuxHookResponse `json:"result"`
	}
	if err := json.Unmarshal(respBody, &out); err != nil || !out.OK {
		t.Fatalf("unexpected hook RPC response: err=%v body=%s", err, string(respBody))
	}
}

func mustJSONString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
