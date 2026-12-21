package harness

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"dodo/internal/agent"
	"dodo/internal/agent/llm"
	"dodo/internal/agent/skills"
	"dodo/internal/config"
)

func TestSameModelCompactionReusesCachedPrefixAndPinsRepoMap(t *testing.T) {
	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "main.go"), []byte("package main\nfunc AlphaMain() {}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	host := agent.NewLocalHostEnv(ws, false, true)

	prov := &captureProvider{
		id: "mock",
		handlers: []func(llm.StreamRequest, func(llm.StreamEvent)) (llm.Usage, string, error){
			// Turn 1 normal reply
			func(_ llm.StreamRequest, onEvent func(llm.StreamEvent)) (llm.Usage, string, error) {
				onEvent(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "initial answer"})
				return llm.Usage{InputTokens: 200, OutputTokens: 20}, "end_turn", nil
			},
			// /compact same-model call (must reuse static prefix + tools + session affinity!)
			func(_ llm.StreamRequest, onEvent func(llm.StreamEvent)) (llm.Usage, string, error) {
				onEvent(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "## 1. User Goal\nKeep AlphaMain."})
				return llm.Usage{InputTokens: 50, CacheReadTokens: 200, OutputTokens: 30}, "end_turn", nil
			},
			// Turn 2 after compaction (SystemSections[1] repoMap must stay byte-identical!)
			func(_ llm.StreamRequest, onEvent func(llm.StreamEvent)) (llm.Usage, string, error) {
				onEvent(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "after compact"})
				return llm.Usage{InputTokens: 100, CacheReadTokens: 180, OutputTokens: 10}, "end_turn", nil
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

	if _, err := sess.Prompt(context.Background(), "inspect AlphaMain", nil, nil); err != nil {
		t.Fatal(err)
	}
	// Create a new file on disk after Turn 1: compaction MUST keep repoMapCache pinned
	// so SystemSection[1] stays byte-identical and retains static prefix cache.
	if err := os.WriteFile(filepath.Join(ws, "aaa_new.go"), []byte("package main\nfunc BrandNew() {}\n"), 0644); err != nil {
		t.Fatal(err)
	}

	sum, err := sess.Compact(context.Background())
	if err != nil || !strings.Contains(sum, "AlphaMain") {
		t.Fatalf("Compact = (%q, %v)", sum, err)
	}
	if _, err := sess.Prompt(context.Background(), "follow up", nil, nil); err != nil {
		t.Fatal(err)
	}

	if len(prov.reqs) != 3 {
		t.Fatalf("expected 3 provider requests, got %d", len(prov.reqs))
	}
	turn1Req, compactReq, turn2Req := prov.reqs[0], prov.reqs[1], prov.reqs[2]
	if !reflect.DeepEqual(turn1Req.SystemSections, compactReq.SystemSections) {
		t.Fatalf("same-model compaction did not reuse SystemSections prefix")
	}
	if !reflect.DeepEqual(turn1Req.Tools, compactReq.Tools) {
		t.Fatalf("same-model compaction did not reuse Tools prefix")
	}
	if compactReq.SessionAffinity != turn1Req.SessionAffinity || compactReq.SessionAffinity == "" {
		t.Fatalf("same-model compaction lost SessionAffinity: %q vs %q", compactReq.SessionAffinity, turn1Req.SessionAffinity)
	}
	if len(compactReq.Messages) < 2 {
		t.Fatalf("expected prefix messages + compaction prompt, got %d messages", len(compactReq.Messages))
	}
	if !reflect.DeepEqual(turn1Req.SystemSections, turn2Req.SystemSections) {
		t.Fatalf("static SystemSections mutated after compaction (cache bust!)")
	}
}

func TestOverflowRetryActuallyOmitsRepoMap(t *testing.T) {
	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "alpha.go"), []byte("package demo\nfunc AlphaExported() {}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	host := agent.NewLocalHostEnv(ws, false, true)
	cfg := config.DefaultNativeAgentConfig()
	autoOff := false
	cfg.AutoCompact = &autoOff

	prov := &captureProvider{
		id: "mock",
		handlers: []func(llm.StreamRequest, func(llm.StreamEvent)) (llm.Usage, string, error){
			// First turn builds history (2 messages)
			func(_ llm.StreamRequest, onEvent func(llm.StreamEvent)) (llm.Usage, string, error) {
				onEvent(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "turn1"})
				return llm.Usage{InputTokens: 100, OutputTokens: 10}, "end_turn", nil
			},
			// Second turn hits ErrContextOverflow
			func(_ llm.StreamRequest, _ func(llm.StreamEvent)) (llm.Usage, string, error) {
				return llm.Usage{}, "", &llm.APIError{Provider: "mock", StatusCode: 400, Message: "context length exceeded", Kind: llm.ErrContextOverflow}
			},
			// Emergency compaction summary call
			func(_ llm.StreamRequest, onEvent func(llm.StreamEvent)) (llm.Usage, string, error) {
				onEvent(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "## 1. User Goal\nRecovered"})
				return llm.Usage{InputTokens: 30, OutputTokens: 10}, "end_turn", nil
			},
			// Overflow retry must omit RepoMap from SystemSections!
			func(_ llm.StreamRequest, onEvent func(llm.StreamEvent)) (llm.Usage, string, error) {
				onEvent(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "recovered answer"})
				return llm.Usage{InputTokens: 40, OutputTokens: 10}, "end_turn", nil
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
		Config:        cfg,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	if _, err := sess.Prompt(context.Background(), "turn 1", nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := sess.Prompt(context.Background(), "turn 2", nil, nil); err != nil {
		t.Fatal(err)
	}
	if len(prov.reqs) != 4 {
		t.Fatalf("expected 4 requests, got %d", len(prov.reqs))
	}
	if !strings.Contains(prov.reqs[0].SystemSections[1].Text, "Repository Symbol Map") {
		t.Fatalf("expected initial request to include RepoMap")
	}
	if strings.Contains(prov.reqs[3].SystemSections[1].Text, "Repository Symbol Map") {
		t.Fatalf("expected overflow retry to omit RepoMap, but found it in SystemSections[1]:\n%s", prov.reqs[3].SystemSections[1].Text)
	}
}

func TestCompactionSummaryPreservesFilePathPastLargeContent(t *testing.T) {
	// Alphabetical JSON keys place "content" and "edits" BEFORE "file_path".
	writeArgs, _ := json.Marshal(map[string]any{
		"content":   strings.Repeat("x", 600),
		"file_path": "internal/deep/target_write.go",
	})
	multiArgs, _ := json.Marshal(map[string]any{
		"edits":     []map[string]string{{"old_string": strings.Repeat("a", 300), "new_string": strings.Repeat("b", 300)}},
		"file_path": "internal/deep/target_multi.go",
	})
	msgs := []llm.Message{
		{Role: llm.RoleUser, Parts: []llm.ContentPart{{Type: "text", Text: "update files"}}},
		{Role: llm.RoleAssistant, Parts: []llm.ContentPart{
			{Type: "tool_use", ToolCallID: "w1", ToolName: "Write", Input: writeArgs},
			{Type: "tool_use", ToolCallID: "m1", ToolName: "MultiEdit", Input: multiArgs},
		}},
	}

	ext := BuildExtractiveFallbackSummary(msgs, "")
	if !strings.Contains(ext, "internal/deep/target_write.go") || !strings.Contains(ext, "internal/deep/target_multi.go") {
		t.Fatalf("extractive fallback lost file_path past large payload:\n%s", ext)
	}
	tr := BuildCompactionTranscript(msgs, 8192)
	if !strings.Contains(tr, "internal/deep/target_write.go") || !strings.Contains(tr, "internal/deep/target_multi.go") {
		t.Fatalf("compaction transcript lost file_path past large payload:\n%s", tr)
	}
}

func TestRepoMapGitRecencyAndDirectoryDiversity(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	repo := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=t@e.com", "GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=t@e.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}
	runGit("init", "-b", "main")
	if err := os.MkdirAll(filepath.Join(repo, "aaa"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repo, "zzz"), 0755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 12; i++ {
		p := filepath.Join(repo, "aaa", fmt.Sprintf("file_%02d.go", i))
		if err := os.WriteFile(p, []byte(fmt.Sprintf("package aaa\nfunc Filler%02d() {}\nfunc Helper%02d() {}\n", i, i)), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(repo, "zzz", "hot.go"), []byte("package zzz\nfunc HotFeature() {}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runGit("add", ".")
	runGit("commit", "-m", "init")
	// Modify zzz/hot.go so it is git-dirty.
	if err := os.WriteFile(filepath.Join(repo, "zzz", "hot.go"), []byte("package zzz\nfunc HotFeature() {}\nfunc HotDirtyHelper() {}\n"), 0644); err != nil {
		t.Fatal(err)
	}

	host := agent.NewLocalHostEnv(repo, false, true)
	rm, err := BuildRepoMap(context.Background(), host, nil, 120)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rm, "zzz/hot.go") || !strings.Contains(rm, "HotDirtyHelper") {
		t.Fatalf("expected git-dirty zzz/hot.go ranked inside tight RepoMap budget, got:\n%s", rm)
	}
}

func TestRelatedFilesStopWordsShortPromptSkipAndCursorCoverage(t *testing.T) {
	ws := t.TempDir()
	// 300 files (>256 single-turn window) with a unique symbol near the end alphabetically.
	for i := 0; i < 300; i++ {
		name := fmt.Sprintf("mod_%03d.go", i)
		body := fmt.Sprintf("package demo\nfunc New() {}\nfunc Run() {}\nfunc Symbol%03d() int { return %d }\n", i, i)
		if i == 295 {
			body += "func QuantumFluxCapacitor() {}\n"
		}
		if err := os.WriteFile(filepath.Join(ws, name), []byte(body), 0644); err != nil {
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

	// Conversational / stopword-only prompts must short-circuit with zero hits.
	for _, trivial := range []string{"继续", "好的", "please check the new test file", "run and fix"} {
		if got := sess.relatedFiles(context.Background(), trivial, nil); got != "" {
			t.Fatalf("expected stopword/conversational prompt %q to skip relatedFiles, got:\n%s", trivial, got)
		}
	}

	// Across 2 turns, rotating scanCursor must reach mod_295.go past alphabetical index 256!
	_ = sess.relatedFiles(context.Background(), "investigate QuantumFluxCapacitor", nil)
	got2 := sess.relatedFiles(context.Background(), "investigate QuantumFluxCapacitor", nil)
	if !strings.Contains(got2, "mod_295.go") {
		t.Fatalf("expected rotating scanCursor to discover mod_295.go past index 256, got:\n%s", got2)
	}
}

func TestOptionalBuiltinToolsDeferredUntilNeeded(t *testing.T) {
	ws := t.TempDir()
	host := agent.NewLocalHostEnv(ws, false, true)
	t.Setenv("DODO_INBOX_FILE", "")

	prov := &captureProvider{id: "mock"}
	cfg := config.DefaultNativeAgentConfig()
	for _, sk := range skills.Discover(t.Context(), skills.DiscoverOptions{HomeDir: t.TempDir()}).All() {
		if sk.Scope == skills.ScopeBuiltin {
			cfg.Skills.Disabled = append(cfg.Skills.Disabled, sk.ID)
		}
	}
	sess, err := NewSession(Options{
		Host:          host,
		SessionDir:    t.TempDir(),
		CheckpointDir: t.TempDir(),
		HomeDir:       t.TempDir(),
		ConfigDir:     t.TempDir(),
		ProviderID:    "mock",
		Provider:      prov,
		Model:         "claude-sonnet-4-5",
		Config:        cfg,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	if _, err := sess.Prompt(context.Background(), "hello", nil, nil); err != nil {
		t.Fatal(err)
	}
	if len(prov.reqs) != 1 {
		t.Fatalf("expected 1 request, got %d", len(prov.reqs))
	}
	for _, sp := range prov.reqs[0].Tools {
		if sp.Name == "load_skill" || sp.Name == "mcp_tool_search" || sp.Name == "Inbox" {
			t.Fatalf("optional unused tool %q should be deferred from req.Tools", sp.Name)
		}
	}

	// Adding a workspace skill and reloading must activate load_skill at tail of StableSpecs.
	skDir := filepath.Join(ws, ".dodo", "skills", "demo-skill")
	if err := os.MkdirAll(skDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skDir, "SKILL.md"), []byte("---\nname: demo-skill\ndescription: demo\n---\nbody\n"), 0644); err != nil {
		t.Fatal(err)
	}
	_ = sess.ReloadSkills(context.Background(), sess.cfg.Skills)
	foundSkill := false
	for _, sp := range sess.registry.StableSpecs(true) {
		if sp.Name == "load_skill" {
			foundSkill = true
			break
		}
	}
	if !foundSkill {
		t.Fatal("expected load_skill to activate after discovering a skill")
	}
}

func TestCheckpointCrashRecoveryAndBlobGC(t *testing.T) {
	ctx := context.Background()
	ws := t.TempDir()
	cpDir := t.TempDir()
	host := agent.NewLocalHostEnv(ws, false, true)
	target := filepath.Join(ws, "app.go")
	orig := "package app\nconst V = 1\n"
	modified := "package app\nconst V = 2\n"
	if err := os.WriteFile(target, []byte(orig), 0644); err != nil {
		t.Fatal(err)
	}

	cs, err := NewCheckpointStore(cpDir, ws, "crash-sess")
	if err != nil {
		t.Fatal(err)
	}
	cs.BeginTurn("turn-1", "mid-turn edit", "")
	if err := os.WriteFile(target, []byte(modified), 0644); err != nil {
		t.Fatal(err)
	}
	if err := cs.RecordWritten(target, agent.DiskText{Text: orig, Hash: sha256.Sum256([]byte(orig)), Exists: true}, sha256.Sum256([]byte(modified))); err != nil {
		t.Fatal(err)
	}
	// Simulate SIGKILL: DO NOT call cs.CommitTurn(). Reopen from disk.
	reopened, err := NewCheckpointStore(cpDir, ws, "crash-sess")
	if err != nil {
		t.Fatal(err)
	}
	cps := reopened.List()
	if len(cps) != 1 {
		t.Fatalf("expected crash-interrupted checkpoint recovered on reload, got %d", len(cps))
	}
	if _, restored, err := reopened.Rewind(ctx, host, cps[0].ID, "test", nil); err != nil || len(restored) != 1 {
		t.Fatalf("Rewind after crash recovery failed: restored=%v err=%v", restored, err)
	}
	data, _ := os.ReadFile(target)
	if string(data) != orig {
		t.Fatalf("file not restored to original after crash recovery: got %q", string(data))
	}

	// Now the rewound checkpoint's blob is unreferenced; add an orphan blob and verify GCBlobs cleans them.
	orphanPath := filepath.Join(reopened.blobsDir, strings.Repeat("a", 64))
	if err := os.WriteFile(orphanPath, []byte("orphan"), 0600); err != nil {
		t.Fatal(err)
	}
	removed, err := reopened.GCBlobs(0)
	if err != nil || removed < 2 {
		t.Fatalf("GCBlobs(0) = (%d, %v), want >= 2 removed", removed, err)
	}
	if _, err := os.Stat(orphanPath); !os.IsNotExist(err) {
		t.Fatalf("expected orphan blob removed")
	}
}

func TestSessionCorruptLineWarningAndUTF8Truncation(t *testing.T) {
	sessDir := t.TempDir()
	ws := t.TempDir()
	st, err := OpenSessionStore(sessDir, ws, "corrupt-test")
	if err != nil {
		t.Fatal(err)
	}
	u := llm.Message{Role: llm.RoleUser, Parts: []llm.ContentPart{{Type: "text", Text: "hello"}}}
	if _, err := st.Append(SessionNode{Kind: NodeMessage, Message: &u}); err != nil {
		t.Fatal(err)
	}
	// Inject one corrupted JSONL line.
	f, err := os.OpenFile(st.Path(), os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("{corrupt-json-line\n")
	_ = f.Close()

	var notices []Event
	sess, err := NewSession(Options{
		Host:          agent.NewLocalHostEnv(ws, false, true),
		SessionID:     "corrupt-test",
		SessionDir:    sessDir,
		CheckpointDir: t.TempDir(),
		ProviderID:    "mock",
		Provider:      &captureProvider{id: "mock"},
		Model:         "claude-sonnet-4-5",
		Config:        config.DefaultNativeAgentConfig(),
		OnEvent: func(ev Event) {
			if ev.Kind == EventSystemNotice {
				notices = append(notices, ev)
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	if sess.Store().CorruptLineCount() != 1 {
		t.Fatalf("CorruptLineCount = %d, want 1", sess.Store().CorruptLineCount())
	}
	if len(notices) == 0 || !notices[0].IsError || !strings.Contains(notices[0].Text, "corrupted line") {
		t.Fatalf("expected error system notice for corrupt JSONL line, got %+v", notices)
	}

	// UTF-8 safety across CJK truncation helpers.
	cjk := strings.Repeat("中文测试字符截断安全性检查", 20)
	if lbl := summarizeLabel(cjk); !utf8.ValidString(lbl) {
		t.Fatalf("summarizeLabel produced invalid UTF-8: %q", lbl)
	}
	if sum := extractSkillSummary(cjk); !utf8.ValidString(sum) {
		t.Fatalf("extractSkillSummary produced invalid UTF-8: %q", sum)
	}
	if err := RenameSession(sessDir, ws, "corrupt-test", cjk); err != nil {
		t.Fatal(err)
	}
	reloaded, err := OpenSessionStore(sessDir, ws, "corrupt-test")
	if err != nil {
		t.Fatal(err)
	}
	last := reloaded.Nodes()[len(reloaded.Nodes())-1]
	if !utf8.ValidString(last.Label) {
		t.Fatalf("RenameSession stored invalid UTF-8 label: %q", last.Label)
	}
	bigCJK := strings.Repeat("错误信息输出测试内容\n", 1000)
	if diag := failureDiagnostic(bigCJK); !utf8.ValidString(diag) {
		t.Fatalf("failureDiagnostic produced invalid UTF-8")
	}
}

func TestCheckpointGCProtectsReusedBlobBeforeWrite(t *testing.T) {
	base := t.TempDir()
	collector, err := NewCheckpointStore(base, "ws", "collector")
	if err != nil {
		t.Fatal(err)
	}
	writer, err := NewCheckpointStore(base, "ws", "writer")
	if err != nil {
		t.Fatal(err)
	}
	prev := agent.DiskText{Exists: true, Text: "old", Hash: sha256.Sum256([]byte("old"))}
	hash, err := collector.writeBlob([]byte(prev.Text))
	if err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(filepath.Join(collector.blobsDir, hash), past, past); err != nil {
		t.Fatal(err)
	}
	writer.BeginTurn("t", "label", "")
	if err := writer.RecordBeforeWrite("file", prev); err != nil {
		t.Fatal(err)
	}
	if removed, err := collector.GCBlobs(time.Hour); err != nil || removed != 0 {
		t.Fatalf("removed=%d err=%v", removed, err)
	}
	if err := writer.RecordWritten("file", prev, sha256.Sum256([]byte("new"))); err != nil {
		t.Fatal(err)
	}
	cp, err := writer.CommitTurn()
	if err != nil {
		t.Fatal(err)
	}
	data, err := writer.readBlob(cp.Files["file"].BlobHash)
	if err != nil || string(data) != prev.Text {
		t.Fatalf("baseline=%q err=%v", data, err)
	}
}

func TestNativeWebHotReload(t *testing.T) {
	prov := &captureProvider{id: "mock"}
	cfg := config.DefaultNativeAgentConfig()
	sess, err := NewSession(Options{
		Host: agent.NewLocalHostEnv(t.TempDir(), false, true), SessionDir: t.TempDir(), CheckpointDir: t.TempDir(),
		HomeDir: t.TempDir(), ConfigDir: t.TempDir(), ProviderID: "mock", Provider: prov, Model: "claude-sonnet-4-5", Config: cfg,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	for _, enabled := range []bool{true, false, true} {
		cfg.Web.Enabled = &enabled
		sess.UpdateRuntimeConfig(cfg, config.LLMProviderConfig{})
		if _, err := sess.Prompt(t.Context(), "hello", nil, nil); err != nil {
			t.Fatal(err)
		}
		req := prov.reqs[len(prov.reqs)-1]
		seen := map[string]bool{}
		for _, spec := range req.Tools {
			seen[spec.Name] = true
		}
		if seen["web_search"] != enabled || seen["web_fetch"] != enabled || sess.webConfig().IsEnabled() != enabled {
			t.Fatalf("enabled=%v tools=%v", enabled, seen)
		}
	}
}
