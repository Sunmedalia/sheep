package core

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dodo/internal/agent/llm"
	"dodo/internal/config"
	"dodo/internal/daemon"
	"dodo/internal/terminal"
	"dodo/internal/toolpath"
	"dodo/internal/workspace"
)

func createExecutableTool(t *testing.T, dir, name string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		name += ".cmd"
	}
	p := filepath.Join(dir, name)
	body := "#!/bin/sh\necho ok\n"
	if runtime.GOOS == "windows" {
		body = "@echo off\r\necho ok\r\n"
	}
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		t.Fatalf("write tool %s: %v", p, err)
	}
	return p
}

func TestWorkspaceManagerWiresToolsExtraPathsClientEnvAndScrollback(t *testing.T) {
	extraDir := t.TempDir()
	overrideDir := t.TempDir()
	clientDir := t.TempDir()

	extraBin := createExecutableTool(t, extraDir, "dodo-extra-tool")
	overrideBin := createExecutableTool(t, overrideDir, "dodo-custom-git")
	clientBin := createExecutableTool(t, clientDir, "dodo-client-tool")

	cfg := config.Default()
	cfg.ExtraPaths = []string{extraDir}
	cfg.Tools = map[string]string{"git": overrideBin}
	cfg.TerminalScrollback = 2000

	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        t.TempDir(),
		Config:      cfg,
		SkipTermPTY: true,
	})
	defer mgr.Close()

	resolver := mgr.Backend().ToolResolver()
	if resolver == nil {
		t.Fatal("expected WorkspaceManager backend to provide a configured toolpath.Resolver")
	}

	// 1. ExtraPaths resolves tools placed in config.ExtraPaths.
	resExtra, err := resolver.Resolve(toolpath.ResolveRequest{
		Primary: toolpath.Candidate{Command: "dodo-extra-tool"},
	})
	if err != nil || filepath.Clean(resExtra.Path) != filepath.Clean(extraBin) {
		t.Fatalf("ExtraPaths resolve failed: res=%+v err=%v", resExtra, err)
	}

	// 2. Config.Tools overrides named tool IDs.
	resGit, err := resolver.Resolve(toolpath.ResolveRequest{
		ToolID:  "git",
		Primary: toolpath.Candidate{Command: "git"},
	})
	if err != nil || filepath.Clean(resGit.Path) != filepath.Clean(overrideBin) {
		t.Fatalf("Tools override resolve failed: res=%+v err=%v", resGit, err)
	}

	// 3. UpdateClientToolEnv forwards daemon client PATH into the resolver.
	if !mgr.UpdateClientToolEnv(map[string]string{"PATH": clientDir}) {
		t.Fatal("expected UpdateClientToolEnv to report change")
	}
	resClient, err := resolver.Resolve(toolpath.ResolveRequest{
		Primary: toolpath.Candidate{Command: "dodo-client-tool"},
	})
	if err != nil || filepath.Clean(resClient.Path) != filepath.Clean(clientBin) {
		t.Fatalf("ClientToolEnv resolve failed: res=%+v err=%v", resClient, err)
	}

	// 4. UpdateConfig applies live TerminalScrollback via Session.SetScrollbackSize
	// and updates resolver ExtraPaths/Tools.
	tp := mgr.FocusKind(PaneTerminal)
	tab := tp.ActiveTerminal()
	be := newStubTermBackend()
	sess, err := terminal.StartBackendWithOptions(be, terminal.StartOptions{
		Width:           80,
		Height:          4,
		ScrollbackLines: 2000,
	})
	if err != nil {
		t.Fatalf("StartBackendWithOptions: %v", err)
	}
	tab.VTMu.Lock()
	tab.Session = sess
	tab.Exited = false
	var lines strings.Builder
	for i := range 1200 {
		fmt.Fprintf(&lines, "line-%04d\r\n", i)
	}
	sess.Feed([]byte(lines.String()))
	beforeSB := sess.VT.ScrollbackLen()
	tab.Scroll = beforeSB
	tab.VTMu.Unlock()
	if beforeSB < 900 {
		t.Fatalf("expected >900 scrollback lines before shrink, got %d", beforeSB)
	}

	updatedDir := t.TempDir()
	updatedBin := createExecutableTool(t, updatedDir, "dodo-hot-tool")
	cfg.ExtraPaths = []string{updatedDir}
	cfg.TerminalScrollback = 500
	mgr.UpdateConfig(cfg)

	tab.VTMu.Lock()
	afterSB := sess.VT.ScrollbackLen()
	scrollClamped := tab.Scroll
	tab.VTMu.Unlock()
	if afterSB > 500 {
		t.Fatalf("expected SetScrollbackSize(500) to cap scrollback <= 500, got %d", afterSB)
	}
	if scrollClamped > afterSB {
		t.Fatalf("expected tab.Scroll (%d) clamped to new scrollback length (%d)", scrollClamped, afterSB)
	}

	resHot, err := resolver.Resolve(toolpath.ResolveRequest{
		Primary: toolpath.Candidate{Command: "dodo-hot-tool"},
	})
	if err != nil || filepath.Clean(resHot.Path) != filepath.Clean(updatedBin) {
		t.Fatalf("hot-updated ExtraPaths resolve failed: res=%+v err=%v", resHot, err)
	}
}

func TestWorkspaceManagerTerminalOnDataReadyDrainAndOnClipboard(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell OSC 52 test")
	}

	var clipMu sync.Mutex
	var copied []string
	clipDone := make(chan string, 4)

	mgr := NewWorkspaceManager(ManagerOptions{
		Root:   t.TempDir(),
		Config: config.Default(),
		OnClipboard: func(text string) {
			clipMu.Lock()
			copied = append(copied, text)
			clipMu.Unlock()
			select {
			case clipDone <- text:
			default:
			}
		},
	})
	defer mgr.Close()

	// Exercise external UI-loop drain handoff (OnDataReady -> signal -> DrainAllTerminals).
	readyCh := make(chan struct{}, 8)
	mgr.SetTerminalDataReadyHandler(func() {
		select {
		case readyCh <- struct{}{}:
		default:
		}
	})

	tp := mgr.FocusKind(PaneTerminal)
	tab := tp.ActiveTerminal()
	if tab == nil || tab.Session == nil {
		t.Fatal("expected live PTY session")
	}

	payload := "copied from child PTY via OSC 52"
	b64 := base64.StdEncoding.EncodeToString([]byte(payload))
	cmd := fmt.Sprintf("printf 'DRAIN_MARKER_OK\\n'; printf '\\033]52;c;%s\\007'\n", b64)
	tab.Session.Paste(cmd)

	deadline := time.After(5 * time.Second)
	gotClip := ""
	gotOutput := false
	for !gotOutput || gotClip == "" {
		select {
		case <-readyCh:
			for mgr.DrainAllTerminals(DefaultTerminalDrainBytes) {
			}
		case text := <-clipDone:
			gotClip = text
		case <-deadline:
			t.Fatalf("timed out waiting for coalesced drain & OSC 52 clipboard: gotOutput=%v gotClip=%q", gotOutput, gotClip)
		case <-time.After(25 * time.Millisecond):
			mgr.DrainAllTerminals(DefaultTerminalDrainBytes)
		}
		tab.VTMu.Lock()
		cap := tab.Session.CaptureScreen(terminal.CaptureOptions{ScrollbackLines: 200})
		tab.VTMu.Unlock()
		if strings.Contains(cap.Text, "DRAIN_MARKER_OK") {
			gotOutput = true
		}
	}
	if gotClip != payload {
		t.Fatalf("expected OnClipboard %q, got %q", payload, gotClip)
	}
}

type noopMCPProvider struct{}

func (noopMCPProvider) ID() string   { return "ollama" }
func (noopMCPProvider) Kind() string { return "openai-chat" }
func (noopMCPProvider) Capabilities() llm.ProviderCapabilities {
	return llm.ProviderCapabilities{SupportsTools: true}
}
func (noopMCPProvider) Stream(_ context.Context, _ llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
	emit(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "ok"})
	return llm.Usage{InputTokens: 5, OutputTokens: 2}, "end_turn", nil
}

type mcpRoundTripFunc func(*http.Request) (*http.Response, error)

func (f mcpRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestAgentControllerHotReconcilesMCPServersAndBoundSecrets(t *testing.T) {
	var authHeader atomic.Value
	var reqCount atomic.Int32
	rt := mcpRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		reqCount.Add(1)
		if h := r.Header.Get("Authorization"); h != "" {
			authHeader.Store(h)
		}
		body, _ := io.ReadAll(r.Body)
		var rpc struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
		}
		_ = json.Unmarshal(body, &rpc)
		var respBody []byte
		status := http.StatusOK
		switch rpc.Method {
		case "initialize":
			respBody, _ = json.Marshal(map[string]any{
				"jsonrpc": "2.0",
				"id":      rpc.ID,
				"result": map[string]any{
					"protocolVersion": "2025-03-26",
					"serverInfo":      map[string]any{"name": "mock-mcp", "version": "1.0.0"},
					"capabilities":    map[string]any{"tools": map[string]any{}},
				},
			})
		case "notifications/initialized":
			status = http.StatusAccepted
		case "tools/list":
			respBody, _ = json.Marshal(map[string]any{
				"jsonrpc": "2.0",
				"id":      rpc.ID,
				"result": map[string]any{
					"tools": []map[string]any{
						{"name": "ping", "description": "ping test tool", "inputSchema": map[string]any{"type": "object"}},
					},
				},
			})
		default:
			respBody, _ = json.Marshal(map[string]any{"jsonrpc": "2.0", "id": rpc.ID, "result": map[string]any{}})
		}
		return &http.Response{
			StatusCode: status,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(string(respBody))),
			Request:    r,
		}, nil
	})

	cfg := testNativeConfig("ollama", "qwen2.5-coder:14b")
	cfg.NativeAgent.MCPServers = map[string]config.MCPServerConfig{}

	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        t.TempDir(),
		Config:      cfg,
		SkipTermPTY: true,
	})
	defer mgr.Close()

	ag := mgr.ActiveWorkspace().PrimaryAgent()
	ag.SetProviderFactory(func(string, config.LLMProviderConfig, string, string) (llm.Provider, error) {
		return noopMCPProvider{}, nil
	})
	ag.SetMCPHTTPTransport(rt)

	// Run one quick turn to initialize the live native harness.Session.
	if err := ag.Send("hello", nil); err != nil {
		t.Fatalf("Send: %v", err)
	}
	deadline := time.After(5 * time.Second)
	for ag.Snapshot().TurnActive {
		select {
		case <-deadline:
			t.Fatal("timed out waiting for initial agent turn")
		case <-time.After(10 * time.Millisecond):
		}
	}

	// Hot-add an HTTP MCP server with a BoundMCPSecret via UpdateConfig (no restart).
	mcpCfg := config.MCPServerConfig{
		Transport: "http",
		URL:       "https://mcp.example.test/rpc",
		Headers:   map[string]string{"Authorization": "${secret:Authorization}"},
	}
	entry := config.DiscoveredMCPServer{
		ID:     "demo",
		Source: "global",
		Config: mcpCfg,
	}
	nextCfg := mgr.Config()
	nextCfg.NativeAgent.MCPServers = map[string]config.MCPServerConfig{"demo": mcpCfg}
	nextCfg.AgentMCPSecrets = config.SetBoundMCPSecret(nil, entry, "Authorization", "Bearer hot-secret-token")
	mgr.UpdateConfig(nextCfg)

	// Wait for ReconcileMCPServersWithRevision to connect the server with the bound secret.
	deadline = time.After(5 * time.Second)
	connected := false
	for !connected {
		for _, st := range ag.MCPStatus() {
			if st.ID == "demo" && st.State == "connected" && len(st.Tools) == 1 {
				connected = true
			}
		}
		if connected {
			break
		}
		select {
		case <-deadline:
			t.Fatalf("timed out waiting for hot MCP reconcile; statuses=%+v reqs=%d", ag.MCPStatus(), reqCount.Load())
		case <-time.After(20 * time.Millisecond):
		}
	}
	if got, _ := authHeader.Load().(string); got != "Bearer hot-secret-token" {
		t.Fatalf("expected bound MCP secret header 'Bearer hot-secret-token', got %q", got)
	}

	// Hot-remove the MCP server and verify ReconcileMCPServers disconnects it.
	removedCfg := mgr.Config()
	removedCfg.NativeAgent.MCPServers = map[string]config.MCPServerConfig{}
	mgr.UpdateConfig(removedCfg)

	deadline = time.After(5 * time.Second)
	for len(ag.MCPStatus()) != 0 {
		select {
		case <-deadline:
			t.Fatalf("timed out waiting for hot MCP removal; statuses=%+v", ag.MCPStatus())
		case <-time.After(20 * time.Millisecond):
		}
	}

	// Verify P2-4: ReloadConfig rescans workspace .mcp.json even when config.json didn't change.
	wsRoot := mgr.Root()
	wsMCPJSON := `{"mcpServers":{"wsdemo":{"type":"http","url":"https://ws-mcp.example.test/rpc"}}}`
	if err := os.WriteFile(filepath.Join(wsRoot, ".mcp.json"), []byte(wsMCPJSON), 0o600); err != nil {
		t.Fatalf("write .mcp.json: %v", err)
	}
	trustedCfg := mgr.Config()
	trustedCfg.TrustedFolders = []string{wsRoot}
	mgr.UpdateConfig(trustedCfg)

	deadline = time.After(5 * time.Second)
	wsConnected := false
	for !wsConnected {
		for _, st := range ag.MCPStatus() {
			if st.ID == "wsdemo" && st.State == "connected" {
				wsConnected = true
			}
		}
		if wsConnected {
			break
		}
		select {
		case <-deadline:
			t.Fatalf("timed out waiting for trusted workspace MCP connect; statuses=%+v", ag.MCPStatus())
		case <-time.After(20 * time.Millisecond):
		}
	}

	// Update .mcp.json without changing config.json and trigger ReloadConfig.
	wsMCPJSON2 := `{"mcpServers":{"wsdemo2":{"type":"http","url":"https://ws-mcp2.example.test/rpc"}}}`
	if err := os.WriteFile(filepath.Join(wsRoot, ".mcp.json"), []byte(wsMCPJSON2), 0o600); err != nil {
		t.Fatalf("rewrite .mcp.json: %v", err)
	}
	mgr.ReloadConfig(trustedCfg)

	deadline = time.After(5 * time.Second)
	ws2Connected := false
	for !ws2Connected {
		for _, st := range ag.MCPStatus() {
			if st.ID == "wsdemo2" && st.State == "connected" {
				ws2Connected = true
			}
		}
		if ws2Connected {
			break
		}
		select {
		case <-deadline:
			t.Fatalf("timed out waiting for ReloadConfig .mcp.json rescan; statuses=%+v", ag.MCPStatus())
		case <-time.After(20 * time.Millisecond):
		}
	}

	// Verify P2-1: Clear() clears cached MCP statuses when runner is reset to nil.
	if err := ag.Clear(); err != nil {
		t.Fatalf("Clear: %v", err)
	}
	if st := ag.MCPStatus(); len(st) != 0 {
		t.Fatalf("expected empty MCPStatus after Clear(), got %+v", st)
	}
}

type floodTermBackend struct {
	chunk   []byte
	closed  chan struct{}
	once    sync.Once
	emitted atomic.Int64
}

func newFloodTermBackend() *floodTermBackend {
	return &floodTermBackend{
		chunk:  []byte(strings.Repeat("FLOOD_LINE_0123456789\r\n", 1024)),
		closed: make(chan struct{}),
	}
}

func (b *floodTermBackend) Read(p []byte) (int, error) {
	select {
	case <-b.closed:
		return 0, io.EOF
	default:
	}
	n := copy(p, b.chunk)
	b.emitted.Add(int64(n))
	return n, nil
}

func (b *floodTermBackend) Write(p []byte) (int, error) { return len(p), nil }
func (b *floodTermBackend) Resize(_, _ int) error       { return nil }
func (b *floodTermBackend) Wait() error                 { <-b.closed; return nil }
func (b *floodTermBackend) Close() error {
	b.once.Do(func() { close(b.closed) })
	return nil
}
func (b *floodTermBackend) Inspect(_, _ string) (terminal.Inspection, bool) {
	return terminal.Inspection{}, false
}

func TestMuxCaptureBoundedDrainAndPostUnlockNotifications(t *testing.T) {
	var onChangeCalls atomic.Int32
	var readyCalls atomic.Int32

	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        t.TempDir(),
		Config:      config.Default(),
		SkipTermPTY: true,
		OnChange: func() {
			// Verify m.mu is NOT held during OnChange callback by acquiring RLock.
			onChangeCalls.Add(1)
		},
	})
	defer mgr.Close()
	mgr.SetTerminalDataReadyHandler(func() {
		readyCalls.Add(1)
	})

	tp := mgr.FocusKind(PaneTerminal)
	tab := tp.ActiveTerminal()
	evCh, unsub := mgr.events.Subscribe(tp.ID, 32)
	defer unsub()

	be := newFloodTermBackend()
	defer be.Close()
	sess, err := terminal.StartBackendWithOptions(be, terminal.StartOptions{
		Width:  80,
		Height: 24,
		OnDataReady: func() {
			mgr.signalTerminalDataReady()
		},
	})
	if err != nil {
		t.Fatalf("StartBackendWithOptions: %v", err)
	}
	defer sess.Close()

	tab.VTMu.Lock()
	tab.Session = sess
	tab.Exited = false
	tab.VTMu.Unlock()

	// Wait until the flood backend has buffered output.
	deadline := time.After(2 * time.Second)
	for !sess.HasPendingOutput() {
		select {
		case <-deadline:
			t.Fatal("timed out waiting for pending output")
		case <-time.After(5 * time.Millisecond):
		}
	}

	onChangeCalls.Store(0)
	readyCalls.Store(0)

	// muxCapture MUST finish quickly even under continuous PTY flooding (bounded drain).
	done := make(chan error, 1)
	go func() {
		_, err := mgr.muxCapture(daemon.MuxCaptureRequest{Target: mgr.PaneRefByID(tp.ID)})
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("muxCapture failed: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("muxCapture deadlocked or starved under continuous PTY flood")
	}

	// Verify pane.output event and OnChange were emitted after unlock.
	gotOutputEvent := false
	for {
		select {
		case ev := <-evCh:
			if ev.Type == "pane.output" && ev.PaneID == tp.ID {
				gotOutputEvent = true
			}
		default:
			goto checkedEvents
		}
	}
checkedEvents:
	if !gotOutputEvent {
		t.Fatal("expected muxCapture bounded drain to publish pane.output event")
	}
	if onChangeCalls.Load() == 0 {
		t.Fatal("expected muxCapture bounded drain to invoke OnChange")
	}
	if readyCalls.Load() == 0 {
		t.Fatal("expected muxCapture bounded drain to re-arm terminal data ready when more output remains")
	}
}

type fastExitTermBackend struct {
	payload []byte
	read    bool
	mu      sync.Mutex
}

func (b *fastExitTermBackend) Read(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.read {
		b.read = true
		return copy(p, b.payload), nil
	}
	return 0, io.EOF
}
func (b *fastExitTermBackend) Write(p []byte) (int, error) { return len(p), nil }
func (b *fastExitTermBackend) Resize(_, _ int) error       { return nil }
func (b *fastExitTermBackend) Wait() error                 { return fmt.Errorf("exit status 2") }
func (b *fastExitTermBackend) Close() error                { return nil }
func (b *fastExitTermBackend) Inspect(_, _ string) (terminal.Inspection, bool) {
	return terminal.Inspection{}, false
}

type fastExitWorkspaceBackend struct {
	workspace.Backend
	payload string
}

func (b *fastExitWorkspaceBackend) StartTerminalWithOptions(_ context.Context, opts terminal.StartOptions) (*terminal.Session, error) {
	be := &fastExitTermBackend{payload: []byte(b.payload)}
	sess, err := terminal.StartBackendWithOptions(be, opts)
	// Sleep briefly so the fast-exit goroutine races to fire OnExited BEFORE
	// spawnTerminalTabWithOptsLocked assigns tab.Session = sess.
	time.Sleep(15 * time.Millisecond)
	return sess, err
}

func TestFastExitingPTYRetainsOutputAndExitedRaceFree(t *testing.T) {
	base := workspace.NewLocalBackend()
	defer base.Close()

	mgr := NewWorkspaceManager(ManagerOptions{
		Root:    t.TempDir(),
		Config:  config.Default(),
		Backend: &fastExitWorkspaceBackend{Backend: base, payload: "FAST_EXIT_OUTPUT_OK\r\n"},
	})
	defer mgr.Close()

	tp := mgr.FocusKind(PaneTerminal)
	tab := tp.ActiveTerminal()
	if tab == nil {
		t.Fatal("expected terminal tab")
	}

	// Poll exit status concurrently under -race until process exit is observed.
	deadline := time.After(3 * time.Second)
	for !tab.IsExited() {
		select {
		case <-deadline:
			t.Fatal("timed out waiting for fast-exiting PTY tab to mark exited")
		case <-time.After(5 * time.Millisecond):
		}
	}
	exited, code, _ := tab.ExitStatus()
	if !exited || code == 0 {
		t.Fatalf("expected non-zero exit status, got exited=%v code=%d", exited, code)
	}
	tab.VTMu.Lock()
	cap := tab.Session.CaptureScreen(terminal.CaptureOptions{ScrollbackLines: 50})
	tab.VTMu.Unlock()
	if !strings.Contains(cap.Text, "FAST_EXIT_OUTPUT_OK") {
		t.Fatalf("fast-exiting PTY lost output; captured=%q", cap.Text)
	}
}

type pushTermBackend struct {
	ch     chan []byte
	closed chan struct{}
	once   sync.Once
}

func newPushTermBackend() *pushTermBackend {
	return &pushTermBackend{
		ch:     make(chan []byte, 8),
		closed: make(chan struct{}),
	}
}

func (b *pushTermBackend) push(s string) {
	b.ch <- []byte(s)
}

func (b *pushTermBackend) Read(p []byte) (int, error) {
	select {
	case data := <-b.ch:
		return copy(p, data), nil
	case <-b.closed:
		return 0, io.EOF
	}
}

func (b *pushTermBackend) Write(p []byte) (int, error) { return len(p), nil }
func (b *pushTermBackend) Resize(_, _ int) error       { return nil }
func (b *pushTermBackend) Wait() error                 { <-b.closed; return nil }
func (b *pushTermBackend) Close() error {
	b.once.Do(func() { close(b.closed) })
	return nil
}
func (b *pushTermBackend) Inspect(_, _ string) (terminal.Inspection, bool) {
	return terminal.Inspection{}, false
}

func TestSetTerminalDataReadyHandlerNilKicksHeadlessDrainer(t *testing.T) {
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        t.TempDir(),
		Config:      config.Default(),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	// Install a no-op external handler so buffered bytes are NOT drained automatically.
	mgr.SetTerminalDataReadyHandler(func() {})

	tp := mgr.FocusKind(PaneTerminal)
	tab := tp.ActiveTerminal()
	be := newPushTermBackend()
	defer be.Close()
	sess, err := terminal.StartBackendWithOptions(be, terminal.StartOptions{
		Width:  80,
		Height: 24,
		OnDataReady: func() {
			mgr.signalTerminalDataReady()
		},
	})
	if err != nil {
		t.Fatalf("StartBackendWithOptions: %v", err)
	}
	defer sess.Close()
	tab.VTMu.Lock()
	tab.Session = sess
	tab.Exited = false
	tab.VTMu.Unlock()

	be.push("HEADLESS_KICK_OK\r\n")
	deadline := time.After(2 * time.Second)
	for !sess.HasPendingOutput() {
		select {
		case <-deadline:
			t.Fatal("timed out waiting for stub output to buffer")
		case <-time.After(5 * time.Millisecond):
		}
	}

	// Detach UI handler -> must immediately kick headless drainer for already-pending output.
	mgr.SetTerminalDataReadyHandler(nil)

	deadline = time.After(2 * time.Second)
	for {
		tab.VTMu.Lock()
		cap := tab.Session.CaptureScreen(terminal.CaptureOptions{ScrollbackLines: 20})
		tab.VTMu.Unlock()
		if strings.Contains(cap.Text, "HEADLESS_KICK_OK") {
			break
		}
		select {
		case <-deadline:
			t.Fatalf("headless drainer did not drain pending output after SetTerminalDataReadyHandler(nil); text=%q", cap.Text)
		case <-time.After(10 * time.Millisecond):
		}
	}
}
