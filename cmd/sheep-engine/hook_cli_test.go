package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"dodo/internal/daemon"
)

func TestHookEmitDirectEnvDeliveryAndFormats(t *testing.T) {
	var mu sync.Mutex
	var received []daemon.MuxHookRequest
	nextResp := daemon.MuxHookResponse{OK: true}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var body struct {
			Action  string                `json:"action"`
			Payload daemon.MuxHookRequest `json:"payload"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if body.Action != daemon.ActionMuxHook {
			http.Error(w, "unexpected action", http.StatusBadRequest)
			return
		}
		mu.Lock()
		received = append(received, body.Payload)
		resp := nextResp
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": resp})
	}))
	defer srv.Close()

	t.Setenv("DODO_HOOK_URL", srv.URL+"/api/v1/projects/local/rpc")
	t.Setenv("DODO_HOOK_TOKEN", "test-token")
	t.Setenv("DODO_PANE_UID", "pn_test123")
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	t.Setenv("ALL_PROXY", "socks5://127.0.0.1:1")

	// 1. Claude deny formatting (exit 0 + hookSpecificOutput).
	nextResp = daemon.MuxHookResponse{OK: true, Decision: "deny", Reason: "blocked"}
	var out, errBuf bytes.Buffer
	code, err := runHookCLIWithEnv([]string{"emit", "--agent", "claude", "--event", "PreToolUse", "--strict"}, hookCLIEnv{
		Stdin:  bytes.NewBufferString(`{"tool_name":"Bash","tool_input":{"command":"rm -rf /"}}`),
		Stdout: &out,
		Stderr: &errBuf,
	})
	if err != nil || code != 0 {
		t.Fatalf("claude deny failed: code=%d err=%v stderr=%s", code, err, errBuf.String())
	}
	if !strings.Contains(out.String(), `"permissionDecision":"deny"`) {
		t.Fatalf("unexpected claude deny output: %s", out.String())
	}

	// 2. Codex deny formatting (exit 2 + block).
	out.Reset()
	errBuf.Reset()
	code, err = runHookCLIWithEnv([]string{"emit", "--agent", "codex", "--event", "PreToolUse", "--strict"}, hookCLIEnv{
		Stdin:  bytes.NewBufferString(`{}`),
		Stdout: &out,
		Stderr: &errBuf,
	})
	if err != nil || code != 2 {
		t.Fatalf("codex deny expected exit 2, got code=%d err=%v", code, err)
	}
	if !strings.Contains(out.String(), `"decision":"block"`) {
		t.Fatalf("unexpected codex deny output: %s", out.String())
	}

	// 3. Gemini additionalContext formatting.
	mu.Lock()
	nextResp = daemon.MuxHookResponse{OK: true, AdditionalContext: "inbox message"}
	mu.Unlock()
	out.Reset()
	code, err = runHookCLIWithEnv([]string{"emit", "--agent", "gemini", "--event", "BeforeAgent", "--strict"}, hookCLIEnv{
		Stdin:  bytes.NewBufferString(`{}`),
		Stdout: &out,
		Stderr: &errBuf,
	})
	if err != nil || code != 0 {
		t.Fatalf("gemini context failed: code=%d err=%v", code, err)
	}
	if !strings.Contains(out.String(), `"hookEventName":"BeforeAgent"`) || !strings.Contains(out.String(), "inbox message") {
		t.Fatalf("unexpected gemini output: %s", out.String())
	}

	// 4. --stream JSONL delivers multiple events.
	mu.Lock()
	nextResp = daemon.MuxHookResponse{OK: true}
	received = nil
	mu.Unlock()
	out.Reset()
	code, err = runHookCLIWithEnv([]string{"emit", "--agent", "pi", "--stream", "--strict"}, hookCLIEnv{
		Stdin:  bytes.NewBufferString("{\"event\":\"Start\"}\n{\"event\":\"Stop\"}\n"),
		Stdout: &out,
		Stderr: &errBuf,
	})
	if err != nil || code != 0 {
		t.Fatalf("stream emit failed: code=%d err=%v", code, err)
	}
	mu.Lock()
	gotCount := len(received)
	mu.Unlock()
	if gotCount != 2 {
		t.Fatalf("expected 2 streamed events, got %d", gotCount)
	}
}

func TestHookEmitRuntimeDiscoveryFallback(t *testing.T) {
	projectRoot := t.TempDir()
	cfgDir := t.TempDir()
	cfgPath := filepath.Join(cfgDir, "config.json")

	var gotHook bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer disc-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/v1/projects":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true,
				"projects": []map[string]any{
					{"id": "proj_1", "root": projectRoot},
				},
			})
		case "/api/v1/projects/proj_1/rpc":
			gotHook = true
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": daemon.MuxHookResponse{OK: true}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	addr := strings.TrimPrefix(srv.URL, "http://")
	if _, err := writeRuntimeEndpoint(cfgPath, runtimeEndpoint{
		PID:   os.Getpid(),
		Addr:  addr,
		Token: "disc-token",
	}); err != nil {
		t.Fatal(err)
	}

	t.Setenv("DODO_HOOK_URL", "")
	t.Setenv("DODO_HOOK_TOKEN", "")
	t.Setenv("DODO_PANE_UID", "")
	t.Setenv("DODO_PANE_REF", "")
	t.Setenv("DODO_WORKSPACE_ID", "")
	t.Setenv("DODO_WORKSPACE_REF", "")

	var out bytes.Buffer
	code, err := runHookCLIWithEnv([]string{"emit", "--agent", "agy", "--event", "Stop", "--cwd", projectRoot, "--config", cfgPath, "--strict"}, hookCLIEnv{
		Stdin:  bytes.NewBufferString(`{}`),
		Stdout: &out,
	})
	if err != nil || code != 0 {
		t.Fatalf("fallback discovery failed: code=%d err=%v out=%s", code, err, out.String())
	}
	if !gotHook {
		t.Fatal("expected fallback discovery to deliver mux.hook to matched project")
	}
}

func TestRunRejectsUnknownSubcommands(t *testing.T) {
	for _, args := range [][]string{
		{"inbox", "watch", "--json"},
		{"unknown-cmd"},
	} {
		code, err := run(args)
		if err == nil || code != 2 {
			t.Fatalf("run(%v) = (code=%d, err=%v), want (2, non-nil error)", args, code, err)
		}
	}
}

func TestWriteRuntimeEndpointPrunesStalePID(t *testing.T) {
	cfgDir := t.TempDir()
	cfgPath := filepath.Join(cfgDir, "config.json")
	runtimeDir := runtimeDirForConfig(cfgPath)
	if err := os.MkdirAll(runtimeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	stalePath := filepath.Join(runtimeDir, "sheep-engine-99999999.json")
	staleData, _ := json.Marshal(runtimeEndpoint{
		PID:   99999999,
		Addr:  "127.0.0.1:12345",
		Token: "stale",
	})
	if err := os.WriteFile(stalePath, staleData, 0o600); err != nil {
		t.Fatal(err)
	}
	livePath, err := writeRuntimeEndpoint(cfgPath, runtimeEndpoint{
		PID:   os.Getpid(),
		Addr:  "127.0.0.1:54321",
		Token: "live",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stalePath); !os.IsNotExist(err) {
		t.Fatalf("expected stale runtime endpoint %s to be removed, stat err=%v", stalePath, err)
	}
	if _, err := os.Stat(livePath); err != nil {
		t.Fatalf("expected live runtime endpoint %s to remain, stat err=%v", livePath, err)
	}
}
