package llm

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"dodo/internal/config"
)

func TestAnthropicTieredCacheTTLAndEmptyBlockSafety(t *testing.T) {
	var gotBody map[string]any
	prov, err := NewAnthropicProvider("anthropic", config.LLMProviderConfig{
		Kind:              "anthropic",
		BaseURL:           "https://mock-anthropic.local",
		AllowInsecureHTTP: true,
	}, "sk-test", "")
	if err != nil {
		t.Fatal(err)
	}
	prov.httpClient = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &gotBody)
			body := strings.Join([]string{
				`event: message_start`,
				`data: {"type":"message_start","message":{"usage":{"input_tokens":100,"cache_creation_input_tokens":400,"cache_read_input_tokens":5000}}}`,
				``,
				`event: content_block_start`,
				`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
				``,
				`event: content_block_delta`,
				`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}`,
				``,
				`event: content_block_stop`,
				`data: {"type":"content_block_stop","index":0}`,
				``,
				`event: message_delta`,
				`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":10}}`,
				``,
				`event: message_stop`,
				`data: {"type":"message_stop"}`,
				``,
				``,
			}, "\n")
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(body)),
			}, nil
		}),
	}

	usage, stop, err := prov.Stream(context.Background(), StreamRequest{
		Model:    "claude-sonnet-4-5",
		CacheTTL: "1h",
		Tools:    []ToolSpec{{Name: "Read", Description: "read"}},
		SystemSections: []SystemSection{
			{Text: "core", CachePoint: false},
			{Text: "workspace", CachePoint: true},
			{Text: "mode", CachePoint: false},
		},
		Messages: []Message{
			{Role: RoleUser, Parts: []ContentPart{{Type: "text", Text: "first"}}},
			{Role: RoleAssistant, Parts: []ContentPart{{Type: "tool_use", ToolCallID: "c1", ToolName: "Read"}}},
			// Empty tool_result must NOT receive cache_control; earlier non-empty text should instead.
			{Role: RoleTool, Parts: []ContentPart{{Type: "tool_result", ToolCallID: "c1", Text: "   "}}},
			{Role: RoleUser, Parts: []ContentPart{
				{Type: "text", Text: "second"},
				{Type: "text", Text: "   \n\t  "},
			}},
		},
	}, nil)
	if err != nil || stop != "end_turn" {
		t.Fatalf("Stream failed: stop=%q err=%v", stop, err)
	}

	// Tools and static system prefix must use 1h TTL.
	toolsArr := gotBody["tools"].([]any)
	toolCC := toolsArr[0].(map[string]any)["cache_control"].(map[string]any)
	if toolCC["ttl"] != "1h" {
		t.Fatalf("tool cache_control = %+v, want ttl=1h", toolCC)
	}
	sysArr := gotBody["system"].([]any)
	sysCC := sysArr[1].(map[string]any)["cache_control"].(map[string]any)
	if sysCC["ttl"] != "1h" {
		t.Fatalf("system[1] cache_control = %+v, want ttl=1h", sysCC)
	}

	// Rolling message breakpoints must use 5m TTL (no ttl field) and never attach to empty/whitespace parts.
	msgsArr := gotBody["messages"].([]any)
	msgCacheCount := 0
	for _, rawTurn := range msgsArr {
		turn := rawTurn.(map[string]any)
		for _, rawBlk := range turn["content"].([]any) {
			blk := rawBlk.(map[string]any)
			cc, hasCC := blk["cache_control"].(map[string]any)
			if !hasCC {
				continue
			}
			msgCacheCount++
			if _, hasTTL := cc["ttl"]; hasTTL {
				t.Fatalf("rolling message breakpoint should use 5m TTL (omit ttl), got %+v", cc)
			}
			if blk["type"] == "text" && strings.TrimSpace(blk["text"].(string)) == "" {
				t.Fatalf("cache_control attached to whitespace-only text block: %+v", blk)
			}
			if blk["type"] == "tool_result" && strings.TrimSpace(blk["content"].(string)) == "" {
				t.Fatalf("cache_control attached to empty tool_result block: %+v", blk)
			}
		}
	}
	if msgCacheCount != 2 {
		t.Fatalf("expected 2 rolling message cache breakpoints, got %d", msgCacheCount)
	}
	// Warm hit without cache_creation breakdown should attribute incremental write to 5m tier.
	if usage.CacheWrite5mTokens != 400 || usage.CacheWrite1hTokens != 0 {
		t.Fatalf("expected warm hit fallback write to 5m bucket, got %+v", usage)
	}
}

func TestOpenAIPromptCacheAzureAndRetentionAndReasoningHistory(t *testing.T) {
	// 1. Azure OpenAI + gpt-5.4 + 24h retention sends prompt_cache_key + prompt_cache_retention.
	var gotChat map[string]any
	azureChat, err := NewOpenAIChatProvider("azure", config.LLMProviderConfig{
		Kind:    "openai-chat",
		BaseURL: "https://my-resource.openai.azure.com/openai/deployments/gpt54",
	}, "sk-test", "")
	if err != nil {
		t.Fatal(err)
	}
	if !azureChat.Capabilities().SupportsAffinity {
		t.Fatal("expected Azure OpenAI endpoint to support prompt_cache_key affinity")
	}
	azureChat.httpClient = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &gotChat)
			sse := "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(sse))}, nil
		}),
	}
	_, _, err = azureChat.Stream(context.Background(), StreamRequest{
		Model:           "gpt-5.4",
		SessionAffinity: "sess-az",
		CacheTTL:        "24h",
		Messages:        []Message{{Role: RoleUser, Parts: []ContentPart{{Type: "text", Text: "hi"}}}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if gotChat["prompt_cache_key"] != "sess-az" || gotChat["prompt_cache_retention"] != "24h" {
		t.Fatalf("unexpected Azure payload cache fields: key=%v retention=%v", gotChat["prompt_cache_key"], gotChat["prompt_cache_retention"])
	}

	// Older gpt-4o must NOT receive prompt_cache_retention: "24h".
	gotChat = nil
	_, _, err = azureChat.Stream(context.Background(), StreamRequest{
		Model:           "gpt-4o",
		SessionAffinity: "sess-az",
		CacheTTL:        "24h",
		Messages:        []Message{{Role: RoleUser, Parts: []ContentPart{{Type: "text", Text: "hi"}}}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if gotChat["prompt_cache_retention"] != nil {
		t.Fatalf("gpt-4o should not send prompt_cache_retention, got %v", gotChat["prompt_cache_retention"])
	}

	// 2. OpenAI Responses API also sends prompt_cache_retention: "24h" on gpt-5.4.
	var gotResp map[string]any
	respProv, err := NewOpenAIResponsesProvider("openai", config.LLMProviderConfig{
		Kind:    "openai-responses",
		BaseURL: "https://api.openai.com/v1",
	}, "sk-test", "")
	if err != nil {
		t.Fatal(err)
	}
	respProv.httpClient = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &gotResp)
			sse := "data: {\"type\":\"response.output_text.delta\",\"delta\":\"ok\"}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n"
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(sse))}, nil
		}),
	}
	_, _, err = respProv.Stream(context.Background(), StreamRequest{
		Model:           "gpt-5.4",
		SessionAffinity: "sess-resp",
		CacheTTL:        "1h",
		Messages:        []Message{{Role: RoleUser, Parts: []ContentPart{{Type: "text", Text: "hi"}}}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if gotResp["prompt_cache_key"] != "sess-resp" || gotResp["prompt_cache_retention"] != "24h" {
		t.Fatalf("unexpected Responses cache fields: key=%v retention=%v", gotResp["prompt_cache_key"], gotResp["prompt_cache_retention"])
	}

	// 3. Kimi/OpenRouter DeepSeek: preserve reasoning_content across steering/turns; OpenRouter does NOT send DeepSeek thinking object.
	var gotOR map[string]any
	orProv, err := NewOpenAIChatProvider("openrouter", config.LLMProviderConfig{
		Kind:    "openai-chat",
		BaseURL: "https://openrouter.ai/api/v1",
	}, "sk-or", "")
	if err != nil {
		t.Fatal(err)
	}
	orProv.httpClient = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &gotOR)
			sse := "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(sse))}, nil
		}),
	}
	history := []Message{
		{Role: RoleUser, Parts: []ContentPart{{Type: "text", Text: "turn 1"}}},
		{Role: RoleAssistant, Parts: []ContentPart{
			{Type: "thinking", Text: "first reasoning"},
			{Type: "tool_use", ToolCallID: "c1", ToolName: "Read", Input: json.RawMessage(`{}`)},
		}},
		{Role: RoleTool, Parts: []ContentPart{{Type: "tool_result", ToolCallID: "c1", Text: "data"}}},
		{Role: RoleUser, Parts: []ContentPart{{Type: "text", Text: "steering turn 2"}}},
	}
	_, _, err = orProv.Stream(context.Background(), StreamRequest{
		Model:           "deepseek/deepseek-r1",
		ReasoningEffort: "high",
		Messages:        history,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, hasDeepSeekThinking := gotOR["thinking"]; hasDeepSeekThinking {
		t.Fatalf("OpenRouter must not receive DeepSeek proprietary thinking object: %+v", gotOR["thinking"])
	}
	if gotOR["reasoning_effort"] != "high" {
		t.Fatalf("OpenRouter should use reasoning_effort, got %v", gotOR["reasoning_effort"])
	}
	rawMsgs := gotOR["messages"].([]any)
	asst1 := rawMsgs[1].(map[string]any)
	if asst1["reasoning_content"] != "first reasoning" {
		t.Fatalf("expected historical reasoning_content preserved on deepseek/deepseek-r1 across steering, got %+v", asst1)
	}
	if !preserveReasoningHistory("https://api.moonshot.cn/v1", "kimi-k2.5") ||
		!preserveReasoningHistory("https://open.bigmodel.cn/api/paas/v4", "glm-5") ||
		!preserveReasoningHistory("https://dashscope.aliyuncs.com/compatible-mode/v1", "qwen3-coder") {
		t.Fatal("expected preserveReasoningHistory=true for Kimi/GLM/Qwen3")
	}
}

func TestTransportSemanticIdleTimeoutPingStallAndEOFRace(t *testing.T) {
	// 1. Keepalive comments/pings must NOT extend semantic SSE idle timeout.
	pr, pw := io.Pipe()
	go func() {
		defer pw.Close()
		for range 8 {
			_, err := pw.Write([]byte(": keep-alive\n\nevent: ping\ndata: {\"type\":\"ping\"}\n\n"))
			if err != nil {
				return
			}
			time.Sleep(15 * time.Millisecond)
		}
	}()
	body := newIdleTimeoutBody(pr, "anthropic", 50*time.Millisecond)
	defer body.Close()
	err := scanSSE(context.Background(), body, func(ev sseEvent) error {
		// Deliberately do NOT call touchStreamProgress on ping events.
		return nil
	})
	if !errors.Is(err, ErrStreamTruncated) {
		t.Fatalf("expected ping-only stream to abort with ErrStreamTruncated, got %v", err)
	}

	// 2. Clean (n > 0, io.EOF) delivered simultaneously with timer expiry must NOT be overwritten.
	eofBody := newIdleTimeoutBody(io.NopCloser(strings.NewReader("final-bytes")), "x", time.Hour).(*idleTimeoutBody)
	defer eofBody.Close()
	eofBody.fired.Store(true)
	buf := make([]byte, 32)
	n, rerr := eofBody.Read(buf)
	if string(buf[:n]) != "final-bytes" || (rerr != nil && !errors.Is(rerr, io.EOF)) {
		t.Fatalf("valid trailing bytes corrupted by fired timer: n=%d data=%q err=%v", n, string(buf[:n]), rerr)
	}

	// 3. effectiveStreamIdleTimeout scales with cfg.TimeoutSec and honors UpdateConfig.
	prov, err := NewAnthropicProvider("anthropic", config.LLMProviderConfig{
		Kind:       "anthropic",
		BaseURL:    "https://api.anthropic.com",
		TimeoutSec: 300,
	}, "sk-test", "")
	if err != nil {
		t.Fatal(err)
	}
	if got := prov.effectiveStreamIdleTimeout(); got != 300*time.Second {
		t.Fatalf("effectiveStreamIdleTimeout = %v, want 300s", got)
	}
	prov.UpdateConfig(config.LLMProviderConfig{TimeoutSec: 420})
	if got := prov.effectiveStreamIdleTimeout(); got != 420*time.Second {
		t.Fatalf("effectiveStreamIdleTimeout after UpdateConfig = %v, want 420s", got)
	}
}

func TestDoWithRetrySkipsPermanentErrorsAndParsesRateLimitHeaders(t *testing.T) {
	// Permanent TLS / ResponseHeaderTimeout / DNS NotFound errors must NOT retry 3x.
	cases := []struct {
		name string
		err  error
	}{
		{"tls", x509.UnknownAuthorityError{}},
		{"dns-notfound", &net.DNSError{Name: "bad.invalid", IsNotFound: true}},
		{"header-timeout", errors.New("net/http: timeout awaiting response headers")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var attempts atomic.Int32
			prov, err := NewOpenAIChatProvider("o", config.LLMProviderConfig{
				Kind:    "openai-chat",
				BaseURL: "https://api.openai.com/v1",
			}, "sk-test", "")
			if err != nil {
				t.Fatal(err)
			}
			prov.httpClient = &http.Client{
				Transport: roundTripFunc(func(_ *http.Request) (*http.Response, error) {
					attempts.Add(1)
					return nil, tc.err
				}),
			}
			_, err = prov.doWithRetry(context.Background(), func() (*http.Request, error) {
				return http.NewRequest(http.MethodPost, "https://api.openai.com/v1/chat/completions", nil)
			}, func(status int, raw []byte, hdr http.Header) *APIError {
				return parseOpenAIError("o", status, raw, hdr)
			})
			if err == nil {
				t.Fatal("expected error")
			}
			if attempts.Load() != 1 {
				t.Fatalf("%s retried %d times, want 1 attempt", tc.name, attempts.Load())
			}
		})
	}

	// parseRetryAfter takes the max across request and token reset headers and supports RFC3339.
	h := http.Header{}
	h.Set("x-ratelimit-reset-requests", "10ms")
	h.Set("x-ratelimit-reset-tokens", "15s")
	if d := parseRetryAfter(h); d != 15*time.Second {
		t.Fatalf("parseRetryAfter(req=10ms, tok=15s) = %v, want 15s", d)
	}
	future := time.Now().UTC().Add(12 * time.Second).Format(time.RFC3339)
	h2 := http.Header{}
	h2.Set("anthropic-ratelimit-tokens-reset", future)
	if d := parseRetryAfter(h2); d < 9*time.Second || d > 14*time.Second {
		t.Fatalf("parseRetryAfter(RFC3339 +12s) = %v, want ~12s", d)
	}

	// Oversized SSE line & cumulative multi-line data return non-retryable ErrStreamLineTooLarge.
	huge := "data: " + strings.Repeat("a", maxSSELineBytes+32) + "\n\n"
	err := scanSSE(context.Background(), strings.NewReader(huge), func(sseEvent) error { return nil })
	if !errors.Is(err, ErrStreamLineTooLarge) || errors.Is(err, ErrStreamTruncated) {
		t.Fatalf("expected non-retryable ErrStreamLineTooLarge, got %v", err)
	}
	var multi strings.Builder
	chunk := "data: " + strings.Repeat("b", 512*1024) + "\n"
	for range 9 {
		multi.WriteString(chunk)
	}
	multi.WriteString("\n")
	err = scanSSE(context.Background(), strings.NewReader(multi.String()), func(sseEvent) error { return nil })
	if !errors.Is(err, ErrStreamLineTooLarge) {
		t.Fatalf("expected multi-line data overflow to return ErrStreamLineTooLarge, got %v", err)
	}
}
