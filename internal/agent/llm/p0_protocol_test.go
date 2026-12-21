package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"

	"dodo/internal/config"
)

func TestP0CatalogVariantsAndContextWindows(t *testing.T) {
	cases := []struct {
		model     string
		wantCtx   int
		wantIn    float64
		wantOut   float64
		wantCache float64
		wantThink bool
	}{
		{"claude-opus-4-6", 1000000, 5.0, 25.0, 0.50, true},
		{"claude-sonnet-4-6", 1000000, 3.0, 15.0, 0.30, true},
		{"gpt-5.4", 1050000, 2.50, 15.0, 0.25, true},
		{"gpt-5.4-pro", 1050000, 30.0, 180.0, 3.0, true},
		{"gpt-5.4-mini", 400000, 0.75, 4.5, 0.075, true},
		{"gpt-5.4-nano", 400000, 0.20, 1.25, 0.02, true},
		{"o3-pro", 200000, 20.0, 80.0, 5.0, true},
		{"o1", 200000, 15.0, 60.0, 7.50, true},
		{"gemini-2.5-flash-lite", 1000000, 0.10, 0.40, 0.01, true},
		{"gemini-2.5-pro", 1000000, 1.25, 10.0, 0.125, true},
		{"gemini-2.5-flash", 1000000, 0.30, 2.50, 0.03, true},
		{"deepseek-v3.2", 128000, 0, 0, 0, true},
		{"deepseek-v3.1", 128000, 0, 0, 0, true},
	}
	for _, tc := range cases {
		mi := ResolveModelInfo(tc.model, config.LLMProviderConfig{})
		if mi.ContextWindow != tc.wantCtx || mi.InputPricePerMTok != tc.wantIn ||
			mi.OutputPricePerMTok != tc.wantOut || mi.CacheReadPricePerMTok != tc.wantCache ||
			mi.SupportsThinking != tc.wantThink {
			t.Errorf("%s: got %+v, want ctx=%d in=%v out=%v cache=%v think=%v",
				tc.model, mi, tc.wantCtx, tc.wantIn, tc.wantOut, tc.wantCache, tc.wantThink)
		}
	}

	// Custom InputPricePerMTok override must clear stale catalog 1h cache-write price.
	overridden := ResolveModelInfo("claude-sonnet-4-5", config.LLMProviderConfig{
		Models: []config.ModelConfig{{ID: "claude-sonnet-4-5", InputPricePerMTok: 10.0}},
	})
	if overridden.CacheWrite1hPricePerMTok != 0 {
		t.Fatalf("expected stale CacheWrite1hPricePerMTok cleared, got %v", overridden.CacheWrite1hPricePerMTok)
	}
	// EstimateCostNano derives 2.0x custom input price ($20/MTok -> 20,000 nano/tok).
	cost := EstimateCostNano(Usage{CacheWriteTokens: 100, CacheWrite1hTokens: 100}, overridden)
	if cost != 2_000_000 {
		t.Fatalf("1h cache write cost with overridden input price = %d, want 2000000", cost)
	}
}

func TestP0ErrorClassificationAndToolArgs(t *testing.T) {
	// 429 insufficient_quota must NOT retry on same account, but CAN fail over.
	quotaErr := classifyProviderError("openai", 429, "insufficient_quota", "You exceeded your current quota", 0)
	if quotaErr.Retryable() {
		t.Fatalf("insufficient_quota must not be Retryable: %+v", quotaErr)
	}
	if errors.Is(quotaErr, ErrRateLimit) {
		t.Fatalf("insufficient_quota must not be ErrRateLimit: %+v", quotaErr)
	}
	if !ShouldFallback(quotaErr) {
		t.Fatalf("insufficient_quota 429 should still allow failover to backup provider")
	}

	// 413 and Anthropic max_tokens overflow classify as ErrContextOverflow.
	for _, tc := range []struct {
		status int
		code   string
		msg    string
	}{
		{413, "request_too_large", "Request exceeds the maximum size"},
		{400, "invalid_request_error", "input length and max_tokens exceed context limit: 180000 + 32000 > 200000"},
		{400, "invalid_argument", "Request payload size exceeds the limit"},
	} {
		err := classifyProviderError("anthropic", tc.status, tc.code, tc.msg, 0)
		if !errors.Is(err, ErrContextOverflow) {
			t.Errorf("(%d, %q, %q) -> got Kind=%v, want ErrContextOverflow", tc.status, tc.code, tc.msg, err.Kind)
		}
	}

	// Gemini RESOURCE_EXHAUSTED mid-stream (status=0) classifies as ErrRateLimit.
	gemRL := classifyProviderError("gemini", 0, "RESOURCE_EXHAUSTED", "quota per minute reached", 0)
	if !errors.Is(gemRL, ErrRateLimit) || !gemRL.Retryable() {
		t.Fatalf("RESOURCE_EXHAUSTED should be retryable ErrRateLimit: %+v", gemRL)
	}

	// JSON null tool args normalize cleanly to {}.
	args, invalid, _ := finalizeToolArgs("null")
	if invalid || string(args) != "{}" {
		t.Fatalf("finalizeToolArgs(null) = (%s, %v), want ({}, false)", args, invalid)
	}

	// UTF-8 safe truncation for multi-byte error messages and invalid tool args.
	longUTF8 := strings.Repeat("你", 300) // 900 bytes
	apiErr := classifyProviderError("test", 400, "bad", longUTF8, 0)
	if !utf8.ValidString(apiErr.Message) {
		t.Fatalf("truncated error message split UTF-8 rune: %q", apiErr.Message)
	}
	badArgs, invalid, _ := finalizeToolArgs(`"` + strings.Repeat("中", 6000))
	if !invalid || !utf8.Valid(badArgs) {
		t.Fatalf("truncated invalid tool args not valid UTF-8")
	}
}

func TestP0AnthropicProtocolFixes(t *testing.T) {
	// 1. claude-sonnet-4-6 clamps effort="max" -> "high"; claude-opus-4-6 keeps "max".
	// 2. Header-only auth does not send empty x-api-key.
	// 3. Empty tool_result does not receive cache_control.
	var gotBody map[string]any
	var hasAPIKeyHeader bool
	p, err := NewAnthropicProvider("anthropic", config.LLMProviderConfig{
		Kind:    "anthropic",
		BaseURL: "https://api.anthropic.com",
		Headers: map[string]string{"Authorization": "Bearer custom-proxy-token"},
	}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	installMockHandler(p.baseHTTPClient, func(w http.ResponseWriter, r *http.Request) {
		_, hasAPIKeyHeader = r.Header["X-Api-Key"]
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, ""+
			"event: message_start\n"+
			"data: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":1000}}}\n\n"+
			"event: content_block_start\n"+
			"data: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"tool_use\",\"id\":\"tu1\",\"name\":\"Read\",\"input\":{\"file_path\":\"a.go\"}}}\n\n"+
			"event: content_block_stop\n"+
			"data: {\"type\":\"content_block_stop\",\"index\":0}\n\n"+
			"event: message_delta\n"+
			"data: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"tool_use\"},\"usage\":{\"output_tokens\":20}}\n\n"+
			"event: message_stop\n"+
			"data: {\"type\":\"message_stop\"}\n\n")
	})

	var toolArgs string
	_, _, err = p.Stream(context.Background(), StreamRequest{
		Model:           "claude-sonnet-4-6",
		ReasoningEffort: "max",
		Messages: []Message{
			{Role: RoleUser, Parts: []ContentPart{{Type: "text", Text: "read"}}},
			{Role: RoleAssistant, Parts: []ContentPart{
				{Type: "thinking", Text: "plan", Signature: "sig1"},
				{Type: "tool_use", ToolCallID: "c1", ToolName: "Read"},
			}},
			{Role: RoleTool, Parts: []ContentPart{{Type: "tool_result", ToolCallID: "c1", Text: "   "}}},
		},
	}, func(ev StreamEvent) {
		if ev.Kind == EventToolCallDone {
			toolArgs = string(ev.Args)
		}
	})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	if hasAPIKeyHeader {
		t.Fatal("header-only auth must not send empty x-api-key header")
	}
	oc, _ := gotBody["output_config"].(map[string]any)
	if oc["effort"] != "high" {
		t.Fatalf("sonnet-4-6 max effort should clamp to high, got %+v", oc)
	}
	if toolArgs != `{"file_path":"a.go"}` {
		t.Fatalf("expected pre-populated content_block_start.input preserved, got %q", toolArgs)
	}
	// Verify whitespace-only tool_result has NO cache_control.
	msgs, _ := gotBody["messages"].([]any)
	lastMsg := msgs[len(msgs)-1].(map[string]any)
	lastBlocks := lastMsg["content"].([]any)
	if _, hasCC := lastBlocks[0].(map[string]any)["cache_control"]; hasCC {
		t.Fatalf("whitespace-only tool_result must not carry cache_control: %+v", lastBlocks[0])
	}

	// 4. Cross-provider failover history (assistant tool_use without signed thinking) omits thinking.
	gotBody = nil
	_, _, err = p.Stream(context.Background(), StreamRequest{
		Model:           "claude-opus-4-6",
		ReasoningEffort: "max",
		Messages: []Message{
			{Role: RoleUser, Parts: []ContentPart{{Type: "text", Text: "fix"}}},
			{Role: RoleAssistant, Parts: []ContentPart{
				{Type: "tool_use", ToolCallID: "c1", ToolName: "Read", Input: json.RawMessage(`{}`)},
			}},
			{Role: RoleTool, Parts: []ContentPart{{Type: "tool_result", ToolCallID: "c1", Text: "ok"}}},
		},
	}, nil)
	if err != nil {
		t.Fatalf("failover Stream: %v", err)
	}
	if _, hasThinking := gotBody["thinking"]; hasThinking {
		t.Fatalf("expected thinking disabled when continuing unsigned tool loop: %+v", gotBody)
	}

	// 5. Partial/truncated stream still computes EstimatedCostNano.
	installMockHandler(p.baseHTTPClient, sseHandler(
		"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":1000}}}\n\n"+
			"event: message_delta\ndata: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":200}}\n\n", nil))
	u, _, err := p.Stream(context.Background(), StreamRequest{
		Model:    "claude-sonnet-4-6",
		Messages: userMsg("hi"),
	}, nil)
	if !errors.Is(err, ErrStreamTruncated) || u.EstimatedCostNano <= 0 {
		t.Fatalf("expected truncated stream to preserve non-zero cost, got err=%v usage=%+v", err, u)
	}
}

func TestP0OpenAIResponsesProtocolFixes(t *testing.T) {
	var gotBody map[string]any
	p, err := NewOpenAIResponsesProvider("openai", config.LLMProviderConfig{Kind: "openai-responses", BaseURL: "https://api.openai.com/v1"}, "sk-test", "")
	if err != nil {
		t.Fatal(err)
	}

	// 1. Default effort="" on gpt-5 still requests encrypted_content for store:false loops.
	installMockHandler(p.baseHTTPClient, sseHandler(
		"data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"usage\":{\"input_tokens\":100,\"output_tokens\":10}}}\n\n", &gotBody))
	if _, _, err := p.Stream(context.Background(), StreamRequest{Model: "gpt-5.4", Messages: userMsg("hi")}, nil); err != nil {
		t.Fatal(err)
	}
	inc, _ := gotBody["include"].([]any)
	if len(inc) == 0 || inc[0] != "reasoning.encrypted_content" {
		t.Fatalf("default effort on gpt-5.4 must include reasoning.encrypted_content, got %+v", gotBody["include"])
	}

	// 2. effort="off" on gpt-5.4 sends reasoning.effort="none".
	gotBody = nil
	if _, _, err := p.Stream(context.Background(), StreamRequest{Model: "gpt-5.4", ReasoningEffort: "off", Messages: userMsg("hi")}, nil); err != nil {
		t.Fatal(err)
	}
	rsn, _ := gotBody["reasoning"].(map[string]any)
	if rsn["effort"] != "none" {
		t.Fatalf("gpt-5.4 effort=off should send reasoning.effort=none, got %+v", rsn)
	}

	// 3. Top-level SSE error event is classified instead of swallowed as ErrStreamTruncated.
	installMockHandler(p.baseHTTPClient, sseHandler(
		"data: {\"type\":\"error\",\"code\":\"rate_limit_exceeded\",\"message\":\"too many requests\"}\n\n", nil))
	_, _, err = p.Stream(context.Background(), StreamRequest{Model: "gpt-5.4", Messages: userMsg("hi")}, nil)
	if !errors.Is(err, ErrRateLimit) {
		t.Fatalf("expected top-level SSE error to classify as ErrRateLimit, got %v", err)
	}

	// 4. Partial stream with usage computes non-zero cost even on mid-stream error.
	installMockHandler(p.baseHTTPClient, sseHandler(
		"data: {\"type\":\"response.incomplete\",\"response\":{\"status\":\"incomplete\",\"usage\":{\"input_tokens\":500,\"output_tokens\":100}}}\n\n"+
			"data: {\"type\":\"error\",\"code\":\"server_error\",\"message\":\"upstream fail\"}\n\n", nil))
	u, _, err := p.Stream(context.Background(), StreamRequest{Model: "gpt-5.4", Messages: userMsg("hi")}, nil)
	if err == nil || u.EstimatedCostNano <= 0 {
		t.Fatalf("expected non-zero cost on errored stream with usage, got err=%v usage=%+v", err, u)
	}
}

func TestP0OpenAIChatProtocolFixes(t *testing.T) {
	p, err := NewOpenAIChatProvider("openai", config.LLMProviderConfig{Kind: "openai-chat", BaseURL: "https://openrouter.ai/api/v1"}, "sk-test", "")
	if err != nil {
		t.Fatal(err)
	}

	// 1. Numeric mid-stream SSE error code (e.g. OpenRouter 502) is preserved and retryable.
	installMockHandler(p.baseHTTPClient, sseHandler(
		"data: {\"error\":{\"code\":502,\"message\":\"Provider returned error\"}}\n\n", nil))
	_, _, err = p.Stream(context.Background(), StreamRequest{Model: "gpt-4o", Messages: userMsg("hi")}, nil)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != 502 || !apiErr.Retryable() {
		t.Fatalf("expected retryable 502 APIError, got %#v", err)
	}

	// 2. Non-reasoning model (gpt-4o) must NOT strip literal <think> tags from content.
	installMockHandler(p.baseHTTPClient, sseHandler(
		"data: {\"choices\":[{\"delta\":{\"content\":\"Use <think>tag</think> literally\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n", nil))
	var gotText, gotThink string
	if _, _, err := p.Stream(context.Background(), StreamRequest{Model: "gpt-4o", Messages: userMsg("hi")}, func(ev StreamEvent) {
		if ev.Kind == EventTextDelta {
			gotText += ev.Text
		} else if ev.Kind == EventThinkingDelta {
			gotThink += ev.Text
		}
	}); err != nil {
		t.Fatal(err)
	}
	if gotThink != "" || gotText != "Use <think>tag</think> literally" {
		t.Fatalf("gpt-4o should not split <think> tags: think=%q text=%q", gotThink, gotText)
	}

	// 3. Reasoning model preserves exact interleaved text -> think -> text ordering.
	installMockHandler(p.baseHTTPClient, sseHandler(
		"data: {\"choices\":[{\"delta\":{\"content\":\"A <think>B</think> C\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n", nil))
	var order []string
	if _, _, err := p.Stream(context.Background(), StreamRequest{Model: "deepseek-reasoner", Messages: userMsg("hi")}, func(ev StreamEvent) {
		switch ev.Kind {
		case EventTextDelta:
			order = append(order, "T:"+ev.Text)
		case EventThinkingDelta:
			order = append(order, "R:"+ev.Text)
		}
	}); err != nil {
		t.Fatal(err)
	}
	if strings.Join(order, "|") != "T:A |R:B|T: C" {
		t.Fatalf("interleaved think/text order corrupted: %v", order)
	}

	// 4. Synthetic tool call IDs never collide when multiple tool calls share the same name.
	installMockHandler(p.baseHTTPClient, sseHandler(
		"data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":{\"name\":\"Read\",\"arguments\":\"{}\"}},{\"index\":1,\"function\":{\"name\":\"Read\",\"arguments\":\"{}\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n", nil))
	var callIDs []string
	if _, _, err := p.Stream(context.Background(), StreamRequest{Model: "gpt-4o", Messages: userMsg("hi")}, func(ev StreamEvent) {
		if ev.Kind == EventToolCallDone {
			callIDs = append(callIDs, ev.ToolCallID)
		}
	}); err != nil {
		t.Fatal(err)
	}
	if len(callIDs) != 2 || callIDs[0] == callIDs[1] || callIDs[0] == "call_Read" {
		t.Fatalf("expected distinct synthetic tool call IDs, got %v", callIDs)
	}

	// 5. Partial stream with usage computes non-zero EstimatedCostNano.
	installMockHandler(p.baseHTTPClient, sseHandler(
		"data: {\"choices\":[],\"usage\":{\"prompt_tokens\":1000,\"completion_tokens\":200}}\n\n", nil))
	u, _, err := p.Stream(context.Background(), StreamRequest{Model: "gpt-4o", Messages: userMsg("hi")}, nil)
	if !errors.Is(err, ErrStreamTruncated) || u.EstimatedCostNano <= 0 {
		t.Fatalf("expected truncated stream cost > 0, got err=%v usage=%+v", err, u)
	}
}

func TestP0GeminiProtocolFixes(t *testing.T) {
	var gotBody map[string]any
	var hasKeyHeader bool
	p, err := NewGeminiProvider("gemini", config.LLMProviderConfig{
		Kind:    "gemini",
		BaseURL: "https://generativelanguage.googleapis.com/v1beta",
		Headers: map[string]string{"Authorization": "Bearer custom-token"},
	}, "", "")
	if err != nil {
		t.Fatal(err)
	}

	// 1. promptFeedback.blockReason with no candidates returns clean refusal (not ErrStreamTruncated).
	// 2. Header-only auth does not send empty x-goog-api-key.
	// 3. thinkingBudget clamped strictly below small maxOutputTokens.
	installMockHandler(p.baseHTTPClient, func(w http.ResponseWriter, r *http.Request) {
		_, hasKeyHeader = r.Header["X-Goog-Api-Key"]
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"promptFeedback\":{\"blockReason\":\"SAFETY\"},\"usageMetadata\":{\"promptTokenCount\":200,\"candidatesTokenCount\":0}}\n\n")
	})
	_, stop, err := p.Stream(context.Background(), StreamRequest{
		Model:           "gemini-2.5-pro",
		ReasoningEffort: "max",
		MaxOutputTokens: 2048,
		Messages:        userMsg("hi"),
	}, nil)
	if err != nil || stop != "refusal" {
		t.Fatalf("promptFeedback SAFETY expected (refusal, nil), got (%q, %v)", stop, err)
	}
	if hasKeyHeader {
		t.Fatal("header-only Gemini auth must not send empty x-goog-api-key")
	}
	genCfg := gotBody["generationConfig"].(map[string]any)
	tc := genCfg["thinkingConfig"].(map[string]any)
	if budget := int(tc["thinkingBudget"].(float64)); budget <= 0 || budget >= 2048 {
		t.Fatalf("expected thinkingBudget clamped strictly below 2048, got %d", budget)
	}

	// 4. Gemini 3 cross-provider failover attaches skip_thought_signature_validator and recovers ToolName.
	contents := encodeGeminiContentsForModel([]Message{
		{Role: RoleUser, Parts: []ContentPart{{Type: "text", Text: "go"}}},
		{Role: RoleAssistant, Parts: []ContentPart{
			{Type: "tool_use", ToolCallID: "c1", ToolName: "Read", Input: json.RawMessage(`{"p":"a.go"}`)},
			{Type: "tool_use", ToolCallID: "c2", ToolName: "Read", Input: json.RawMessage(`{"p":"b.go"}`)},
		}},
		{Role: RoleTool, Parts: []ContentPart{
			{Type: "tool_result", ToolCallID: "c1", Text: "ok"},
		}},
	}, "gemini-3-pro")
	modelParts := contents[1]["parts"].([]map[string]any)
	if modelParts[0]["thoughtSignature"] != "skip_thought_signature_validator" {
		t.Fatalf("expected skip_thought_signature_validator on first unsigned call, got %+v", modelParts[0])
	}
	if _, hasSecond := modelParts[1]["thoughtSignature"]; hasSecond {
		t.Fatalf("only first functionCall in turn should get bypass signature: %+v", modelParts[1])
	}
	respParts := contents[2]["parts"].([]map[string]any)
	fr := respParts[0]["functionResponse"].(map[string]any)
	if fr["name"] != "Read" {
		t.Fatalf("expected functionResponse.name recovered from callID, got %+v", fr)
	}
}

func TestResponsesDeduplicatesCallWithMissingFinalItemID(t *testing.T) {
	p, err := NewOpenAIResponsesProvider("openai", config.LLMProviderConfig{Kind: "openai-responses", BaseURL: "https://api.openai.com/v1"}, "sk-test", "")
	if err != nil {
		t.Fatal(err)
	}
	installMockHandler(p.baseHTTPClient, sseHandler(`data: {"type":"response.output_item.added","item":{"type":"function_call","id":"fc1","call_id":"c1","name":"Write"}}

data: {"type":"response.function_call_arguments.done","item_id":"fc1","arguments":"{}"}

data: {"type":"response.output_item.done","item":{"type":"function_call","call_id":"c1","name":"Write","arguments":"{}"}}

data: {"type":"response.completed","response":{"status":"completed"}}

`, nil))
	n := 0
	_, _, err = p.Stream(context.Background(), StreamRequest{Model: "gpt-5.4", Messages: userMsg("hi")}, func(e StreamEvent) {
		if e.Kind == EventToolCallDone {
			n++
			if e.ToolCallID != "c1" {
				t.Errorf("unexpected call ID %s", e.ToolCallID)
			}
		}
	})
	if err != nil || n != 1 {
		t.Fatalf("done=%d err=%v", n, err)
	}
}

func TestResponsesArgumentsAddressedByCallID(t *testing.T) {
	p, err := NewOpenAIResponsesProvider("openai", config.LLMProviderConfig{Kind: "openai-responses", BaseURL: "https://api.openai.com/v1"}, "sk-test", "")
	if err != nil {
		t.Fatal(err)
	}
	installMockHandler(p.baseHTTPClient, sseHandler(`data: {"type":"response.output_item.added","item":{"type":"function_call","id":"fc1","call_id":"c1","name":"Read"}}

data: {"type":"response.output_item.added","item":{"type":"function_call","id":"fc2","call_id":"c2","name":"Read"}}

data: {"type":"response.function_call_arguments.delta","item_id":"c1","delta":"{\"path\":\"a\"}"}

data: {"type":"response.function_call_arguments.done","call_id":"c2","arguments":"{\"path\":\"b\"}"}

data: {"type":"response.output_item.done","item":{"type":"function_call","call_id":"c1","name":"Read"}}

data: {"type":"response.completed","response":{"status":"completed"}}

`, nil))
	got := map[string]string{}
	_, _, err = p.Stream(context.Background(), StreamRequest{Model: "gpt-5.4", Messages: userMsg("hi")}, func(e StreamEvent) {
		if e.Kind == EventToolCallDone {
			got[e.ToolCallID] = string(e.Args)
		}
	})
	if err != nil || got["c1"] != `{"path":"a"}` || got["c2"] != `{"path":"b"}` {
		t.Fatalf("calls=%v err=%v", got, err)
	}
}
