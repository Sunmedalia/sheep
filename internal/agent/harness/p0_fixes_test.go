package harness

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"

	"dodo/internal/agent"
	"dodo/internal/agent/llm"
	"dodo/internal/config"
)

func TestP0EffectiveBudgetsLargeReasoningModels(t *testing.T) {
	// Small-window invariants remain untouched.
	inSmall, outSmall := effectiveBudgets(llm.ModelInfo{ContextWindow: 8192, MaxOutputTokens: 6000})
	if inSmall != 4096 || outSmall != 4096 {
		t.Fatalf("small window invariant broken: (%d, %d)", inSmall, outSmall)
	}

	// Large reasoning models no longer reserve half their context window for output.
	cases := []struct {
		name         string
		mi           llm.ModelInfo
		wantMaxOut   int
		wantMinInput int
	}{
		{"deepseek-reasoner", llm.ModelInfo{ContextWindow: 128000, MaxOutputTokens: 64000}, 32000, 96000},
		{"o3", llm.ModelInfo{ContextWindow: 200000, MaxOutputTokens: 100000}, 32768, 167232},
		{"claude-opus-4-5", llm.ModelInfo{ContextWindow: 200000, MaxOutputTokens: 64000}, 32768, 167232},
		{"claude-opus-4-6", llm.ModelInfo{ContextWindow: 1000000, MaxOutputTokens: 128000}, 65536, 934464},
		{"claude-sonnet-4-6", llm.ModelInfo{ContextWindow: 1000000, MaxOutputTokens: 64000}, 64000, 936000},
		{"gpt-5.4", llm.ModelInfo{ContextWindow: 1050000, MaxOutputTokens: 128000}, 65536, 984464},
	}
	for _, tc := range cases {
		inB, outCap := effectiveBudgets(tc.mi)
		if outCap != tc.wantMaxOut || inB < tc.wantMinInput || inB+outCap != tc.mi.ContextWindow {
			t.Errorf("%s: effectiveBudgets = (%d, %d), want (>=%d, %d)", tc.name, inB, outCap, tc.wantMinInput, tc.wantMaxOut)
		}
	}
}

func TestP0DynamicMaxOutputClampPreventsContextOverflow(t *testing.T) {
	ws := t.TempDir()
	host := agent.NewLocalHostEnv(ws, false, true)
	cfg := config.DefaultNativeAgentConfig()
	cfg.ContextWindow = 65536
	cfg.MaxOutputTokens = 32000
	autoOff := false
	cfg.AutoCompact = &autoOff
	cfg.EnableRepoMap = &autoOff

	prov := &scriptedProvider{id: "mock", steps: []scriptedStep{{text: "ok"}}}
	sess := newTestSession(t, host, prov, cfg, nil)

	// Send a large prompt (~55k tokens) so input + default 16k maxOut > 65536.
	hugePrompt := strings.Repeat("word ", 40000) // ~200KB ASCII -> ~55.5k estimated tokens
	if _, err := sess.Prompt(context.Background(), hugePrompt, nil, nil); err != nil {
		t.Fatalf("Prompt: %v", err)
	}
	if len(prov.requests) != 1 {
		t.Fatalf("expected 1 request, got %d", len(prov.requests))
	}
	gotMaxOut := prov.requests[0].MaxOutputTokens
	_, effOut := effectiveBudgets(llm.ModelInfo{ContextWindow: 65536, MaxOutputTokens: 32000})
	if gotMaxOut >= effOut {
		t.Fatalf("expected MaxOutputTokens dynamically clamped below %d when input nears window, got %d", effOut, gotMaxOut)
	}
	if gotMaxOut < 1024 {
		t.Fatalf("clamped MaxOutputTokens dropped below 1024 floor: %d", gotMaxOut)
	}
}

func TestP0ImagePromptOrderAndLegacyPlaceholderRecovery(t *testing.T) {
	ws := t.TempDir()
	baseDir := t.TempDir()
	host := agent.NewLocalHostEnv(ws, false, true)
	cfg := config.DefaultNativeAgentConfig()
	noRepo := false
	cfg.EnableRepoMap = &noRepo
	prov := &scriptedProvider{id: "mock", steps: []scriptedStep{{text: "looks good"}}}

	sess, err := NewSession(Options{
		SessionDir:    baseDir,
		CheckpointDir: t.TempDir(),
		WorkspaceKey:  ws,
		SessionID:     "sess-img-order",
		Config:        cfg,
		ProviderID:    "mock",
		Provider:      prov,
		Model:         "claude-sonnet-4-5",
		Host:          host,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sess.Close)
	imgData := base64.StdEncoding.EncodeToString([]byte("fakepng"))
	_, err = sess.PromptWithImages(context.Background(), "Explain why this button is misaligned", nil, nil, []llm.ContentPart{
		{Type: "image", MimeType: "image/png", Data: imgData},
	})
	if err != nil {
		t.Fatalf("PromptWithImages: %v", err)
	}

	// Re-open from disk (sanitized JSONL) and verify title & preview recover the real prompt.
	sum, entries, err := LoadSessionPreview(baseDir, ws, "sess-img-order", 20)
	if err != nil {
		t.Fatalf("LoadSessionPreview: %v", err)
	}
	if !strings.Contains(sum.Title, "Explain why this button is misaligned") {
		t.Fatalf("session title lost user prompt: %q", sum.Title)
	}
	if len(entries) == 0 || !strings.Contains(entries[0].Text, "Explain why this button is misaligned") {
		t.Fatalf("session preview lost user prompt: %+v", entries)
	}

	// Legacy persisted JSONL where the sanitized image placeholder trails the user prompt
	// must ALSO recover the real prompt via ExtractUserPromptText.
	legacyParts := []llm.ContentPart{
		{Type: "text", Text: "Injected context"},
		{Type: "text", Text: "Legacy screenshot bug report"},
		{Type: "text", Text: "[Attached image (image/png) omitted from session log]"},
	}
	if got := ExtractUserPromptText(legacyParts); got != "Legacy screenshot bug report" {
		t.Fatalf("ExtractUserPromptText(legacy) = %q, want %q", got, "Legacy screenshot bug report")
	}
}
