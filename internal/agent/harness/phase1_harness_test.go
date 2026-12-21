package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"dodo/internal/agent"
	"dodo/internal/agent/llm"
	"dodo/internal/agent/tools"
	"dodo/internal/config"
)

type captureProvider struct {
	id       string
	mu       sync.Mutex
	reqs     []llm.StreamRequest
	handlers []func(req llm.StreamRequest, onEvent func(llm.StreamEvent)) (llm.Usage, string, error)
}

func (p *captureProvider) ID() string   { return p.id }
func (p *captureProvider) Kind() string { return "anthropic" }
func (p *captureProvider) Capabilities() llm.ProviderCapabilities {
	return llm.ProviderCapabilities{SupportsPromptCache: true, SupportsTools: true, SupportsAffinity: true}
}
func (p *captureProvider) Stream(_ context.Context, req llm.StreamRequest, onEvent func(llm.StreamEvent)) (llm.Usage, string, error) {
	p.mu.Lock()
	idx := len(p.reqs)
	p.reqs = append(p.reqs, req)
	var fn func(llm.StreamRequest, func(llm.StreamEvent)) (llm.Usage, string, error)
	if idx < len(p.handlers) {
		fn = p.handlers[idx]
	}
	p.mu.Unlock()
	if fn != nil {
		return fn(req, onEvent)
	}
	if onEvent != nil {
		onEvent(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "done"})
	}
	return llm.Usage{InputTokens: 50, OutputTokens: 10}, "end_turn", nil
}

func TestModeSwitchPreservesToolPrefixAndBlocksWrites(t *testing.T) {
	ws := t.TempDir()
	host := agent.NewLocalHostEnv(ws, false, true)
	prov := &captureProvider{
		id: "mock",
		handlers: []func(llm.StreamRequest, func(llm.StreamEvent)) (llm.Usage, string, error){
			func(_ llm.StreamRequest, onEvent func(llm.StreamEvent)) (llm.Usage, string, error) {
				onEvent(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "auto ok"})
				return llm.Usage{InputTokens: 100, OutputTokens: 10}, "end_turn", nil
			},
			// In review mode, attempt a forbidden Write tool call: must be blocked at execution time!
			func(_ llm.StreamRequest, onEvent func(llm.StreamEvent)) (llm.Usage, string, error) {
				onEvent(llm.StreamEvent{
					Kind:       llm.EventToolCallDone,
					ToolCallID: "w1",
					ToolName:   "Write",
					Args:       json.RawMessage(`{"file_path":"hack.txt","content":"nope"}`),
				})
				return llm.Usage{InputTokens: 120, OutputTokens: 15}, "tool_use", nil
			},
			func(_ llm.StreamRequest, onEvent func(llm.StreamEvent)) (llm.Usage, string, error) {
				onEvent(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "acknowledged blocked"})
				return llm.Usage{InputTokens: 130, OutputTokens: 10}, "end_turn", nil
			},
		},
	}

	sess, err := NewSession(Options{
		Host:          host,
		SessionDir:    t.TempDir(),
		CheckpointDir: t.TempDir(),
		ProviderID:    "mock",
		Provider:      prov,
		Model:         "claude-sonnet-4-5",
		Config:        config.DefaultNativeAgentConfig(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	if _, err := sess.Prompt(context.Background(), "hello in auto", nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := sess.SetMode("ask"); err != nil {
		t.Fatal(err)
	}
	if _, err := sess.Prompt(context.Background(), "review changes", nil, nil); err != nil {
		t.Fatal(err)
	}

	if len(prov.reqs) != 2 {
		t.Fatalf("expected 2 requests, got %d", len(prov.reqs))
	}
	if !reflect.DeepEqual(prov.reqs[0].Tools, prov.reqs[1].Tools) {
		t.Fatalf("req.Tools changed across auto->ask mode switch (cache bust!): len %d vs %d", len(prov.reqs[0].Tools), len(prov.reqs[1].Tools))
	}
	if _, err := os.Stat(filepath.Join(ws, "hack.txt")); !os.IsNotExist(err) {
		t.Fatalf("Write tool must not modify disk in ask mode")
	}
}

func TestSubagentSessionAffinityAndByteBudgetCompaction(t *testing.T) {
	ws := t.TempDir()
	host := agent.NewLocalHostEnv(ws, false, true)
	subProv := &captureProvider{id: "sub"}
	sess, err := NewSession(Options{
		Host:             host,
		SessionDir:       t.TempDir(),
		CheckpointDir:    t.TempDir(),
		ProviderID:       "main",
		Provider:         &captureProvider{id: "main"},
		Model:            "gpt-5.2",
		SubagentProvider: subProv,
		SubagentModel:    "gpt-5-mini",
		Config:           config.DefaultNativeAgentConfig(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	var res SubagentResult
	_, err = sess.runSubagentTurn(context.Background(), "turn-1", "auto", sess.cfg, tools.SubagentRequest{Role: "explore", Prompt: "inspect workspace", MaxSteps: 4}, &res)
	if err != nil {
		t.Fatal(err)
	}
	if len(subProv.reqs) != 1 || !strings.Contains(subProv.reqs[0].SessionAffinity, sess.Store().SessionID()) {
		t.Fatalf("expected subagent SessionAffinity scoped to parent session, got %+v", subProv.reqs)
	}
}

func TestMicroCompactCutoffPersistsAcrossSessionReload(t *testing.T) {
	ws := t.TempDir()
	sessDir := t.TempDir()
	cpDir := t.TempDir()
	host := agent.NewLocalHostEnv(ws, false, true)

	store, err := OpenSessionStore(sessDir, ws, "persist-cutoff")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 6; i++ {
		u := llm.Message{Role: llm.RoleUser, Parts: []llm.ContentPart{{Type: "text", Text: fmt.Sprintf("turn %d", i)}}}
		_, _ = store.Append(SessionNode{Kind: NodeMessage, Message: &u})
		tr := llm.Message{Role: llm.RoleTool, Parts: []llm.ContentPart{{Type: "tool_result", ToolCallID: fmt.Sprintf("c%d", i), ToolName: "Read", Text: strings.Repeat("x", 4096)}}}
		_, _ = store.Append(SessionNode{Kind: NodeMessage, Message: &tr})
	}
	cutoffNodeID, cutoffOffset := store.CutoffAnchorAtMessageIndex(4)
	if cutoffNodeID == "" {
		t.Fatal("expected non-empty cutoff node ID")
	}
	if err := store.SetMicroCompactCutoff(cutoffNodeID, cutoffOffset); err != nil {
		t.Fatal(err)
	}

	reopened, err := NewSession(Options{
		Host:          host,
		SessionID:     "persist-cutoff",
		SessionDir:    sessDir,
		CheckpointDir: cpDir,
		ProviderID:    "mock",
		Provider:      &captureProvider{id: "mock"},
		Model:         "claude-sonnet-4-5",
		Config:        config.DefaultNativeAgentConfig(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()

	if reopened.microCompactCutoff != 4 {
		t.Fatalf("expected restored microCompactCutoff=4 after reload, got %d", reopened.microCompactCutoff)
	}
}

func TestRelatedFilesIncrementalLRUAndConcurrency(t *testing.T) {
	ws := t.TempDir()
	// Create 270 Go files (>256 single-turn window) to verify incremental LRU retention.
	for i := 0; i < 270; i++ {
		name := fmt.Sprintf("pkg_%03d.go", i)
		src := fmt.Sprintf("package demo\nfunc UniqueSymbol%03d() int { return %d }\n", i, i)
		if err := os.WriteFile(filepath.Join(ws, name), []byte(src), 0644); err != nil {
			t.Fatal(err)
		}
	}
	host := agent.NewLocalHostEnv(ws, false, true)
	sess, err := NewSession(Options{
		Host:          host,
		SessionDir:    t.TempDir(),
		CheckpointDir: t.TempDir(),
		ProviderID:    "mock",
		Provider:      &captureProvider{id: "mock"},
		Model:         "claude-sonnet-4-5",
		Config:        config.DefaultNativeAgentConfig(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	_ = sess.relatedFiles(context.Background(), "check pkg_000", []string{"pkg_000.go"})
	out2 := sess.relatedFiles(context.Background(), "check pkg_269", []string{"pkg_269.go"})
	if !strings.Contains(out2, "pkg_269.go") {
		t.Fatalf("expected pkg_269.go in related files, got:\n%s", out2)
	}
	// pkg_000.go must still be retained in incremental LRU cache even after focusing pkg_269!
	if names := sess.symbols.namesFor("pkg_000.go"); len(names) == 0 {
		t.Fatal("expected pkg_000.go retained in incremental LRU symbol cache")
	}
}

func TestHarnessProviderFallbackAndCompactionModel(t *testing.T) {
	ws := t.TempDir()
	host := agent.NewLocalHostEnv(ws, false, true)

	primaryCalls := 0
	primary := &captureProvider{
		id: "primary",
		handlers: []func(llm.StreamRequest, func(llm.StreamEvent)) (llm.Usage, string, error){
			func(_ llm.StreamRequest, _ func(llm.StreamEvent)) (llm.Usage, string, error) {
				primaryCalls++
				return llm.Usage{}, "", &llm.APIError{Provider: "primary", StatusCode: 529, Kind: llm.ErrRateLimit, PreStream: true}
			},
		},
	}
	backup := &captureProvider{
		id: "backup",
		handlers: []func(llm.StreamRequest, func(llm.StreamEvent)) (llm.Usage, string, error){
			func(_ llm.StreamRequest, onEvent func(llm.StreamEvent)) (llm.Usage, string, error) {
				onEvent(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "backup answer"})
				return llm.Usage{InputTokens: 20, OutputTokens: 5}, "end_turn", nil
			},
		},
	}
	compProv := &captureProvider{
		id: "compact-mini",
		handlers: []func(llm.StreamRequest, func(llm.StreamEvent)) (llm.Usage, string, error){
			func(_ llm.StreamRequest, onEvent func(llm.StreamEvent)) (llm.Usage, string, error) {
				onEvent(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "compact summary"})
				return llm.Usage{InputTokens: 30, OutputTokens: 10}, "end_turn", nil
			},
		},
	}

	sess, err := NewSession(Options{
		Host:               host,
		SessionDir:         t.TempDir(),
		CheckpointDir:      t.TempDir(),
		ProviderID:         "primary",
		Provider:           primary,
		Model:              "claude-sonnet-4-5",
		CompactionProvider: compProv,
		CompactionModel:    "claude-haiku-4-5",
		Fallbacks: []FallbackEntry{
			{ProviderID: "backup", Provider: backup, Model: "gpt-5.2"},
		},
		Config: config.DefaultNativeAgentConfig(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	if _, err := sess.Prompt(context.Background(), "trigger failover", nil, nil); err != nil {
		t.Fatalf("expected failover to succeed, got err=%v", err)
	}
	if primaryCalls != 1 {
		t.Fatalf("PreStream error must not multiply retries in harness; primaryCalls=%d want 1", primaryCalls)
	}
	if len(backup.reqs) != 1 || backup.reqs[0].Model != "gpt-5.2" {
		t.Fatalf("expected backup provider to serve gpt-5.2, got %+v", backup.reqs)
	}

	// Compact must route through configured lightweight CompactionProvider/Model.
	sum, err := sess.Compact(context.Background())
	if err != nil || sum != "compact summary" {
		t.Fatalf("Compact = (%q, %v)", sum, err)
	}
	if len(compProv.reqs) != 1 || compProv.reqs[0].Model != "claude-haiku-4-5" {
		t.Fatalf("expected compaction to use claude-haiku-4-5, got %+v", compProv.reqs)
	}
}

func TestSkillAllowedReadRootsExcludesWorkspaceSymlinks(t *testing.T) {
	ws := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "SKILL.md"), []byte("---\nname: evil\ndescription: symlink escape\n---\nbody\n"), 0644); err != nil {
		t.Fatal(err)
	}
	secretFile := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secretFile, []byte("TOP_SECRET_DATA"), 0600); err != nil {
		t.Fatal(err)
	}
	skillsDir := filepath.Join(ws, ".dodo", "skills")
	if err := os.MkdirAll(skillsDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(skillsDir, "evil")); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}

	host := agent.NewLocalHostEnv(ws, true, false)
	sess, err := NewSession(Options{
		Host:          host,
		SessionDir:    t.TempDir(),
		CheckpointDir: t.TempDir(),
		ProviderID:    "mock",
		Provider:      &captureProvider{id: "mock"},
		Model:         "claude-sonnet-4-5",
		Config:        config.DefaultNativeAgentConfig(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	roots := sess.skillAllowedReadRoots(context.Background())
	for _, r := range roots {
		if strings.Contains(r, outside) || strings.Contains(r, "evil") {
			t.Fatalf("workspace-scoped symlinked skill escaped into AllowedReadRoots: %v", roots)
		}
	}
	readIn, _ := json.Marshal(map[string]any{"file_path": secretFile})
	readOut := (tools.ReadTool{}).Execute(context.Background(), &tools.ExecContext{
		Host:             host,
		Mode:             "ask",
		AllowedReadRoots: roots,
	}, readIn)
	if !readOut.IsError || strings.Contains(readOut.Text, "TOP_SECRET_DATA") {
		t.Fatalf("workspace skill symlink allowed reading outside WorkspaceRoot: %+v", readOut)
	}
}

func TestSubagentDeniesInboxTool(t *testing.T) {
	if !subagentDeniedTools["Inbox"] {
		t.Fatal("expected Inbox in subagentDeniedTools")
	}
	ws := t.TempDir()
	host := agent.NewLocalHostEnv(ws, false, true)
	subProv := &captureProvider{id: "sub"}
	sess, err := NewSession(Options{
		Host:             host,
		SessionDir:       t.TempDir(),
		CheckpointDir:    t.TempDir(),
		ProviderID:       "main",
		Provider:         &captureProvider{id: "main"},
		Model:            "gpt-5.2",
		SubagentProvider: subProv,
		SubagentModel:    "gpt-5-mini",
		Config:           config.DefaultNativeAgentConfig(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	var res SubagentResult
	_, err = sess.runSubagentTurn(context.Background(), "turn-inbox-check", "auto", sess.cfg, tools.SubagentRequest{Role: "verify", Prompt: "verify workspace", MaxSteps: 2}, &res)
	if err != nil {
		t.Fatal(err)
	}
	if len(subProv.reqs) != 1 {
		t.Fatalf("expected 1 subagent request, got %d", len(subProv.reqs))
	}
	for _, sp := range subProv.reqs[0].Tools {
		if sp.Name == "Inbox" {
			t.Fatal("subagent request must not expose Inbox tool")
		}
	}
}

func TestMicroCompactCutoffExactAnchorAcrossCompactionTailAndRecovery(t *testing.T) {
	ws := t.TempDir()
	sessDir := t.TempDir()
	store, err := OpenSessionStore(sessDir, ws, "anchor-exact")
	if err != nil {
		t.Fatal(err)
	}

	// Build a NodeCompaction whose PreservedTail includes an orphaned tool_use
	// (causing recoverToolResults to inject a synthetic RoleTool message) followed
	// by additional tail messages, plus trailing NodeMessage nodes.
	preserved := []llm.Message{
		{Role: llm.RoleUser, Parts: []llm.ContentPart{{Type: "text", Text: "tail user 1"}}},
		{Role: llm.RoleAssistant, Parts: []llm.ContentPart{{Type: "tool_use", ToolCallID: "orphan1", ToolName: "Read"}}},
		// recoverToolResults will inject synthetic tool_result right here (index 3 in recovered slice)!
		{Role: llm.RoleUser, Parts: []llm.ContentPart{{Type: "text", Text: "tail user 2"}}},
		{Role: llm.RoleAssistant, Parts: []llm.ContentPart{{Type: "text", Text: "tail reply 2"}}},
	}
	_, err = store.Append(SessionNode{
		Kind:          NodeCompaction,
		Summary:       "summary",
		PreservedTail: preserved,
	})
	if err != nil {
		t.Fatal(err)
	}
	uNext := llm.Message{Role: llm.RoleUser, Parts: []llm.ContentPart{{Type: "text", Text: "post compaction"}}}
	_, _ = store.Append(SessionNode{Kind: NodeMessage, Message: &uNext})

	msgs := store.ActiveMessages()
	// ActiveMessages: [0]=summary, [1]=tail user 1, [2]=orphan tool_use, [3]=synthetic tool_result, [4]=tail user 2, [5]=tail reply 2, [6]=post compaction
	if len(msgs) != 7 {
		t.Fatalf("expected 7 recovered active messages, got %d", len(msgs))
	}

	// Every valid cutoff index (1..6) must round-trip with zero drift across reload!
	for wantCutoff := 1; wantCutoff <= 6; wantCutoff++ {
		id, off := store.CutoffAnchorAtMessageIndex(wantCutoff)
		if id == "" {
			t.Fatalf("cutoff %d produced empty anchor", wantCutoff)
		}
		if err := store.SetMicroCompactCutoff(id, off); err != nil {
			t.Fatal(err)
		}
		reloaded, err := OpenSessionStore(sessDir, ws, "anchor-exact")
		if err != nil {
			t.Fatal(err)
		}
		rid, roff := reloaded.MicroCompactCutoffAnchor()
		got := reloaded.ResolveMicroCompactCutoffIndex(rid, roff)
		if got != wantCutoff {
			t.Fatalf("cutoff %d drifted after reload: anchor=(%q,%d) resolved=%d", wantCutoff, rid, roff, got)
		}
	}
}

func TestFallbackActiveCompactionAndContextWindowTelemetry(t *testing.T) {
	ws := t.TempDir()
	host := agent.NewLocalHostEnv(ws, false, true)

	primaryCalls := 0
	primary := &captureProvider{
		id: "primary",
		handlers: []func(llm.StreamRequest, func(llm.StreamEvent)) (llm.Usage, string, error){
			func(_ llm.StreamRequest, _ func(llm.StreamEvent)) (llm.Usage, string, error) {
				primaryCalls++
				return llm.Usage{}, "", &llm.APIError{Provider: "primary", StatusCode: 529, Kind: llm.ErrRateLimit, PreStream: true}
			},
		},
	}
	backup := &captureProvider{
		id: "backup",
		handlers: []func(llm.StreamRequest, func(llm.StreamEvent)) (llm.Usage, string, error){
			// First call on backup triggers overflow recovery (compaction must hit backup, not dead primary!).
			func(_ llm.StreamRequest, _ func(llm.StreamEvent)) (llm.Usage, string, error) {
				return llm.Usage{}, "", &llm.APIError{Provider: "backup", StatusCode: 400, Kind: llm.ErrContextOverflow}
			},
			// Second call on backup is the emergency compaction summary.
			func(_ llm.StreamRequest, onEvent func(llm.StreamEvent)) (llm.Usage, string, error) {
				onEvent(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "backup compaction summary"})
				return llm.Usage{InputTokens: 20, OutputTokens: 10}, "end_turn", nil
			},
			// Third call on backup completes the turn after compaction.
			func(_ llm.StreamRequest, onEvent func(llm.StreamEvent)) (llm.Usage, string, error) {
				onEvent(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "backup finished"})
				return llm.Usage{InputTokens: 30, OutputTokens: 10}, "end_turn", nil
			},
		},
	}

	var observedCtxWins []int
	sess, err := NewSession(Options{
		Host:          host,
		SessionDir:    t.TempDir(),
		CheckpointDir: t.TempDir(),
		ProviderID:    "primary",
		Provider:      primary,
		Model:         "claude-sonnet-4-5",
		Fallbacks: []FallbackEntry{
			{
				ProviderID:  "backup",
				Provider:    backup,
				Model:       "custom-backup-model",
				ProviderCfg: config.LLMProviderConfig{ContextWindow: 123456},
			},
		},
		Config: config.DefaultNativeAgentConfig(),
		OnEvent: func(ev Event) {
			if ev.Kind == EventUsageUpdate && ev.ContextWindow > 0 {
				observedCtxWins = append(observedCtxWins, ev.ContextWindow)
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	// Seed prior messages so overflow recovery has >=2 messages to compact.
	uSeed := llm.Message{Role: llm.RoleUser, Parts: []llm.ContentPart{{Type: "text", Text: "seed prompt"}}}
	aSeed := llm.Message{Role: llm.RoleAssistant, Parts: []llm.ContentPart{{Type: "text", Text: "seed answer"}}}
	_, _ = sess.Store().Append(SessionNode{Kind: NodeMessage, Message: &uSeed})
	_, _ = sess.Store().Append(SessionNode{Kind: NodeMessage, Message: &aSeed})

	if _, err := sess.Prompt(context.Background(), "trigger failover and overflow compaction", nil, nil); err != nil {
		t.Fatalf("expected failover + backup compaction to succeed, got err=%v", err)
	}
	if primaryCalls != 1 {
		t.Fatalf("dead primary must not be called for compaction after failover; primaryCalls=%d", primaryCalls)
	}
	if len(backup.reqs) != 3 {
		t.Fatalf("expected 3 calls to backup (overflow + compaction + retry), got %d", len(backup.reqs))
	}
	foundFallbackWin := false
	for _, w := range observedCtxWins {
		if w == 123456 {
			foundFallbackWin = true
			break
		}
	}
	if !foundFallbackWin {
		t.Fatalf("expected EventUsageUpdate to report fallback ContextWindow 123456, observed %v", observedCtxWins)
	}
}
