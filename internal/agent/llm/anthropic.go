package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"dodo/internal/config"
)

const (
	anthropicAPIVersion        = "2023-06-01"
	anthropicExtendedCacheBeta = "extended-cache-ttl-2025-04-11"
)

type AnthropicProvider struct {
	*baseHTTPClient
}

func NewAnthropicProvider(id string, cfg config.LLMProviderConfig, apiKey, proxyURL string) (*AnthropicProvider, error) {
	base, err := newBaseHTTPClient(id, cfg, apiKey, proxyURL)
	if err != nil {
		return nil, err
	}
	return &AnthropicProvider{baseHTTPClient: base}, nil
}

func (p *AnthropicProvider) ID() string   { return p.id }
func (p *AnthropicProvider) Kind() string { return "anthropic" }

func (p *AnthropicProvider) Capabilities() ProviderCapabilities {
	return ProviderCapabilities{
		SupportsPromptCache: true,
		SupportsThinking:    true,
		SupportsTools:       true,
		SupportsAffinity:    false,
	}
}

func (p *AnthropicProvider) Stream(ctx context.Context, req StreamRequest, onEvent func(StreamEvent)) (Usage, string, error) {
	if p.apiKey == "" && !p.hasCustomHeader("x-api-key", "authorization") {
		return Usage{}, "", &APIError{Provider: p.id, StatusCode: 401, Message: "missing Anthropic API key", Kind: ErrAuth}
	}
	cfg := p.cfgSnapshot()
	req = ApplyCachePolicy("anthropic", req)
	modelInfo := ResolveModelInfo(req.Model, cfg)

	maxOut := req.MaxOutputTokens
	if maxOut <= 0 {
		maxOut = modelInfo.MaxOutputTokens
	}
	if maxOut <= 0 {
		maxOut = 8192
	}

	payload := map[string]any{
		"model":      req.Model,
		"max_tokens": maxOut,
		"stream":     true,
	}

	// Tiered TTL: keep static prefix (tools + system) at extended 1h TTL when
	// enabled, while rolling message-tail breakpoints use 5m TTL (1.25x vs 2.0x
	// write cost). Anthropic supports non-increasing TTLs along tools->system->messages.
	cacheTTL := resolveAnthropicCacheTTL(req.CacheTTL, cfg.PromptCacheTTL)
	msgTTL := "5m"
	if sys := encodeAnthropicSystemWithTTL(req.SystemSections, cacheTTL); len(sys) > 0 {
		payload["system"] = sys
	}
	payload["messages"] = encodeAnthropicMessagesWithTTL(req.Messages, msgTTL)
	if len(req.Tools) > 0 {
		payload["tools"] = encodeAnthropicToolsWithTTL(req.Tools, cacheTTL)
	}
	effort := strings.ToLower(strings.TrimSpace(req.ReasoningEffort))
	thinkingEnabled := false
	if effort != "" && effort != "off" && effort != "none" && modelInfo.SupportsThinking && anthropicHistorySupportsThinking(req.Messages) {
		if isAnthropicAdaptiveModel(req.Model) {
			effOut := effort
			if effOut == "max" && !isAnthropicMaxEffortModel(req.Model) {
				effOut = "high"
			}
			payload["thinking"] = map[string]any{"type": "adaptive"}
			payload["output_config"] = map[string]any{"effort": effOut}
			thinkingEnabled = true
		} else if budget := anthropicThinkingBudget(effort, maxOut, modelInfo.SupportsThinking); budget > 0 {
			payload["thinking"] = map[string]any{
				"type":          "enabled",
				"budget_tokens": budget,
			}
			thinkingEnabled = true
		}
	}
	if !thinkingEnabled && req.Temperature != nil {
		payload["temperature"] = *req.Temperature
	}

	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return Usage{}, "", err
	}

	endpoint := p.baseURL + "/v1/messages"
	if strings.HasSuffix(p.baseURL, "/v1") {
		endpoint = p.baseURL + "/messages"
	}

	resp, err := p.doWithRetry(ctx, func() (*http.Request, error) {
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
		if err != nil {
			return nil, err
		}
		httpReq.Header.Set("Content-Type", "application/json")
		httpReq.Header.Set("Accept", "text/event-stream")
		if p.apiKey != "" {
			httpReq.Header.Set("x-api-key", p.apiKey)
		}
		httpReq.Header.Set("anthropic-version", anthropicAPIVersion)
		if cacheTTL == "1h" {
			mergeHeaderCSV(httpReq.Header, "anthropic-beta", anthropicExtendedCacheBeta)
		}
		return httpReq, nil
	}, func(status int, raw []byte, hdr http.Header) *APIError {
		var env struct {
			Error struct {
				Type    string `json:"type"`
				Message string `json:"message"`
			} `json:"error"`
		}
		msg := string(raw)
		code := ""
		if json.Unmarshal(raw, &env) == nil && env.Error.Message != "" {
			code = env.Error.Type
			msg = env.Error.Message
		}
		return classifyProviderError(p.id, status, code, msg, parseRetryAfter(hdr), p.secrets()...)
	})
	if err != nil {
		return Usage{}, "", err
	}
	defer resp.Body.Close()

	type activeBlock struct {
		kind         string
		id           string
		name         string
		args         strings.Builder
		initialInput string
		thinking     strings.Builder
		signature    string
		data         string
	}
	blocks := map[int]*activeBlock{}
	var usage Usage
	stopReason := "end_turn"
	sawMessageStop := false

	// finishBlock emits the terminal event for a completed content block.
	finishBlock := func(ab *activeBlock) {
		if onEvent == nil {
			return
		}
		switch ab.kind {
		case "tool_use":
			rawArgs := ab.args.String()
			if strings.TrimSpace(rawArgs) == "" && ab.initialInput != "" {
				rawArgs = ab.initialInput
			}
			onEvent(toolCallDoneEvent(ab.id, ab.name, rawArgs, ""))
		case "thinking":
			if ab.thinking.Len() > 0 || ab.signature != "" {
				onEvent(StreamEvent{Kind: EventThinkingBlockDone, Block: &ContentPart{Type: "thinking", Text: ab.thinking.String(), Signature: ab.signature}})
			}
		case "redacted_thinking":
			if ab.data != "" {
				onEvent(StreamEvent{Kind: EventThinkingBlockDone, Block: &ContentPart{Type: "redacted_thinking", Data: ab.data}})
			}
		}
	}

	err = scanSSE(ctx, resp.Body, func(ev sseEvent) error {
		if ev.Data == "" || ev.Data == "[DONE]" {
			return nil
		}
		var base struct {
			Type  string `json:"type"`
			Index int    `json:"index"`
			Error *struct {
				Type    string `json:"type"`
				Message string `json:"message"`
			} `json:"error,omitempty"`
		}
		if err := json.Unmarshal([]byte(ev.Data), &base); err != nil {
			return nil
		}
		switch base.Type {
		case "ping":
			// Keepalive ping carries no model progress; do not reset semantic idle timeout.
			return nil
		case "error":
			touchStreamProgress(resp.Body)
			if base.Error != nil {
				return classifyProviderError(p.id, 0, base.Error.Type, base.Error.Message, 0, p.secrets()...)
			}
		case "message_start":
			touchStreamProgress(resp.Body)
			var ms struct {
				Message struct {
					Usage struct {
						InputTokens              int `json:"input_tokens"`
						OutputTokens             int `json:"output_tokens"`
						CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
						CacheReadInputTokens     int `json:"cache_read_input_tokens"`
						CacheCreation            *struct {
							Ephemeral5mInputTokens int `json:"ephemeral_5m_input_tokens"`
							Ephemeral1hInputTokens int `json:"ephemeral_1h_input_tokens"`
						} `json:"cache_creation,omitempty"`
					} `json:"usage"`
				} `json:"message"`
			}
			if json.Unmarshal([]byte(ev.Data), &ms) == nil {
				u := ms.Message.Usage
				usage.InputTokens += u.InputTokens
				usage.OutputTokens += u.OutputTokens
				usage.CacheReadTokens += u.CacheReadInputTokens
				cw := u.CacheCreationInputTokens
				if u.CacheCreation != nil && (u.CacheCreation.Ephemeral5mInputTokens > 0 || u.CacheCreation.Ephemeral1hInputTokens > 0) {
					usage.CacheWrite5mTokens += u.CacheCreation.Ephemeral5mInputTokens
					usage.CacheWrite1hTokens += u.CacheCreation.Ephemeral1hInputTokens
					if cw <= 0 {
						cw = u.CacheCreation.Ephemeral5mInputTokens + u.CacheCreation.Ephemeral1hInputTokens
					}
				} else if cw > 0 && cacheTTL == "1h" && u.CacheReadInputTokens == 0 {
					usage.CacheWrite1hTokens += cw
				} else if cw > 0 {
					usage.CacheWrite5mTokens += cw
				}
				usage.CacheWriteTokens += cw
			}
		case "content_block_start":
			touchStreamProgress(resp.Body)
			var cbs struct {
				Index        int `json:"index"`
				ContentBlock struct {
					Type      string          `json:"type"`
					ID        string          `json:"id"`
					Name      string          `json:"name"`
					Text      string          `json:"text"`
					Input     json.RawMessage `json:"input"`
					Data      string          `json:"data"`
					Thinking  string          `json:"thinking"`
					Signature string          `json:"signature"`
				} `json:"content_block"`
			}
			if json.Unmarshal([]byte(ev.Data), &cbs) == nil {
				ab := &activeBlock{
					kind:      cbs.ContentBlock.Type,
					id:        cbs.ContentBlock.ID,
					name:      cbs.ContentBlock.Name,
					data:      cbs.ContentBlock.Data,
					signature: cbs.ContentBlock.Signature,
				}
				if ab.kind == "tool_use" {
					if rawIn := strings.TrimSpace(string(cbs.ContentBlock.Input)); rawIn != "" && rawIn != "{}" && rawIn != "null" {
						ab.initialInput = rawIn
					}
				}
				ab.thinking.WriteString(cbs.ContentBlock.Thinking)
				blocks[cbs.Index] = ab
				if ab.kind == "text" && cbs.ContentBlock.Text != "" && onEvent != nil {
					onEvent(StreamEvent{Kind: EventTextDelta, Text: cbs.ContentBlock.Text})
				}
				if ab.kind == "thinking" && onEvent != nil {
					onEvent(StreamEvent{Kind: EventThinkingStart})
					if cbs.ContentBlock.Thinking != "" {
						onEvent(StreamEvent{Kind: EventThinkingDelta, Text: cbs.ContentBlock.Thinking})
					}
				}
				if ab.kind == "tool_use" && onEvent != nil {
					onEvent(StreamEvent{
						Kind:       EventToolCallStart,
						ToolCallID: ab.id,
						ToolName:   ab.name,
					})
				}
			}
		case "content_block_delta":
			touchStreamProgress(resp.Body)
			var cbd struct {
				Index int `json:"index"`
				Delta struct {
					Type        string `json:"type"`
					Text        string `json:"text"`
					Thinking    string `json:"thinking"`
					Signature   string `json:"signature"`
					PartialJSON string `json:"partial_json"`
				} `json:"delta"`
			}
			if json.Unmarshal([]byte(ev.Data), &cbd) == nil {
				ab := blocks[cbd.Index]
				switch cbd.Delta.Type {
				case "text_delta":
					if onEvent != nil && cbd.Delta.Text != "" {
						onEvent(StreamEvent{Kind: EventTextDelta, Text: cbd.Delta.Text})
					}
				case "thinking_delta":
					if ab != nil {
						ab.thinking.WriteString(cbd.Delta.Thinking)
					}
					if onEvent != nil && cbd.Delta.Thinking != "" {
						onEvent(StreamEvent{Kind: EventThinkingDelta, Text: cbd.Delta.Thinking})
					}
				case "signature_delta":
					if ab != nil {
						ab.signature += cbd.Delta.Signature
					}
					// Legacy: harness versions that predate EventThinkingBlockDone
					// accumulate this. Prefer the per-block event.
					if onEvent != nil && cbd.Delta.Signature != "" {
						onEvent(StreamEvent{Kind: EventThinkingDelta, Signature: cbd.Delta.Signature})
					}
				case "input_json_delta":
					if ab != nil {
						ab.args.WriteString(cbd.Delta.PartialJSON)
						if onEvent != nil && cbd.Delta.PartialJSON != "" {
							onEvent(StreamEvent{
								Kind:       EventToolCallDelta,
								ToolCallID: ab.id,
								ToolName:   ab.name,
								ArgsDelta:  cbd.Delta.PartialJSON,
							})
						}
					}
				}
			}
		case "content_block_stop":
			touchStreamProgress(resp.Body)
			if ab := blocks[base.Index]; ab != nil {
				finishBlock(ab)
				delete(blocks, base.Index)
			}
		case "message_stop":
			touchStreamProgress(resp.Body)
			sawMessageStop = true
			// Flush blocks the server never closed (in index order) rather
			// than silently dropping a tool_use.
			idxs := make([]int, 0, len(blocks))
			for i := range blocks {
				idxs = append(idxs, i)
			}
			sort.Ints(idxs)
			for _, i := range idxs {
				finishBlock(blocks[i])
				delete(blocks, i)
			}
		case "message_delta":
			touchStreamProgress(resp.Body)
			var md struct {
				Delta struct {
					StopReason string `json:"stop_reason"`
				} `json:"delta"`
				Usage struct {
					InputTokens              int `json:"input_tokens"`
					OutputTokens             int `json:"output_tokens"`
					CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
					CacheReadInputTokens     int `json:"cache_read_input_tokens"`
				} `json:"usage"`
			}
			if json.Unmarshal([]byte(ev.Data), &md) == nil {
				if md.Delta.StopReason != "" {
					stopReason = normalizeAnthropicStopReason(md.Delta.StopReason)
				}
				if md.Usage.InputTokens > usage.InputTokens {
					usage.InputTokens = md.Usage.InputTokens
				}
				if md.Usage.OutputTokens > usage.OutputTokens {
					usage.OutputTokens = md.Usage.OutputTokens
				}
				if md.Usage.CacheReadInputTokens > usage.CacheReadTokens {
					usage.CacheReadTokens = md.Usage.CacheReadInputTokens
				}
				if md.Usage.CacheCreationInputTokens > usage.CacheWriteTokens {
					delta := md.Usage.CacheCreationInputTokens - usage.CacheWriteTokens
					usage.CacheWriteTokens = md.Usage.CacheCreationInputTokens
					if cacheTTL == "1h" {
						usage.CacheWrite1hTokens += delta
					} else {
						usage.CacheWrite5mTokens += delta
					}
				}
			}
		}
		return nil
	})
	usage.EstimatedCostNano = EstimateCostNano(usage, modelInfo)
	if err != nil {
		return usage, stopReason, err
	}
	if !sawMessageStop {
		detail := "missing message_stop"
		if len(blocks) > 0 {
			detail += fmt.Sprintf(" (%d content block(s) left open)", len(blocks))
		}
		return usage, stopReason, newTruncatedError(p.id, detail)
	}
	if onEvent != nil {
		uCopy := usage
		onEvent(StreamEvent{Kind: EventUsage, Usage: &uCopy})
		onEvent(StreamEvent{Kind: EventDone, StopReason: stopReason, Usage: &uCopy})
	}
	return usage, stopReason, nil
}

func resolveAnthropicCacheTTL(reqTTL, cfgTTL string) string {
	ttl := strings.ToLower(strings.TrimSpace(reqTTL))
	if ttl == "" {
		ttl = strings.ToLower(strings.TrimSpace(cfgTTL))
	}
	if ttl == "1h" || ttl == "24h" {
		return "1h"
	}
	return "5m"
}

func anthropicCacheControl(ttl string) map[string]string {
	if ttl == "1h" {
		return map[string]string{"type": "ephemeral", "ttl": "1h"}
	}
	return map[string]string{"type": "ephemeral"}
}

func mergeHeaderCSV(h http.Header, key, token string) {
	cur := strings.TrimSpace(h.Get(key))
	if cur == "" {
		h.Set(key, token)
		return
	}
	for _, part := range strings.Split(cur, ",") {
		if strings.EqualFold(strings.TrimSpace(part), token) {
			return
		}
	}
	h.Set(key, cur+","+token)
}

func encodeAnthropicSystem(sections []SystemSection) []map[string]any {
	return encodeAnthropicSystemWithTTL(sections, "5m")
}

func encodeAnthropicSystemWithTTL(sections []SystemSection, cacheTTL string) []map[string]any {
	var out []map[string]any
	for _, s := range sections {
		if strings.TrimSpace(s.Text) == "" {
			continue
		}
		blk := map[string]any{
			"type": "text",
			"text": s.Text,
		}
		if s.CachePoint {
			blk["cache_control"] = anthropicCacheControl(cacheTTL)
		}
		out = append(out, blk)
	}
	return out
}

func encodeAnthropicTools(tools []ToolSpec) []map[string]any {
	return encodeAnthropicToolsWithTTL(tools, "5m")
}

func encodeAnthropicToolsWithTTL(tools []ToolSpec, cacheTTL string) []map[string]any {
	out := make([]map[string]any, 0, len(tools))
	for i, t := range tools {
		schema := t.InputSchema
		if len(bytes.TrimSpace(schema)) == 0 {
			schema = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		entry := map[string]any{
			"name":         t.Name,
			"description":  t.Description,
			"input_schema": json.RawMessage(schema),
		}
		if i == len(tools)-1 {
			entry["cache_control"] = anthropicCacheControl(cacheTTL)
		}
		out = append(out, entry)
	}
	return out
}

func encodeAnthropicMessages(msgs []Message) []map[string]any {
	return encodeAnthropicMessagesWithTTL(msgs, "5m")
}

func encodeAnthropicMessagesWithTTL(msgs []Message, cacheTTL string) []map[string]any {
	var out []map[string]any
	appendRole := func(role string, blocks []map[string]any) {
		if len(blocks) == 0 {
			return
		}
		// Anthropic requires strictly alternating user/assistant turns; merge adjacent same-role blocks.
		// Never keep duplicate cache_control markers inside a single merged physical turn.
		if n := len(out); n > 0 && out[n-1]["role"] == role {
			prev := out[n-1]["content"].([]map[string]any)
			incomingHasCache := false
			for _, b := range blocks {
				if _, ok := b["cache_control"]; ok {
					incomingHasCache = true
					break
				}
			}
			if incomingHasCache {
				for _, b := range prev {
					delete(b, "cache_control")
				}
			}
			out[n-1]["content"] = append(prev, blocks...)
			return
		}
		out = append(out, map[string]any{
			"role":    role,
			"content": blocks,
		})
	}
	for _, m := range msgs {
		var role string
		switch m.Role {
		case RoleAssistant:
			role = "assistant"
		case RoleUser, RoleTool:
			role = "user"
		default:
			continue
		}
		var blocks []map[string]any
		for _, p := range m.Parts {
			var blk map[string]any
			switch p.Type {
			case "text":
				if p.Text == "" {
					continue
				}
				blk = map[string]any{"type": "text", "text": p.Text}
			case "image":
				if p.Data == "" {
					continue
				}
				mime := p.MimeType
				if mime == "" {
					mime = "image/png"
				}
				blk = map[string]any{
					"type": "image",
					"source": map[string]any{
						"type":       "base64",
						"media_type": mime,
						"data":       p.Data,
					},
				}
			case "thinking":
				if p.Signature == "" {
					continue
				}
				blk = map[string]any{
					"type":      "thinking",
					"thinking":  p.Text,
					"signature": p.Signature,
				}
			case "redacted_thinking":
				if p.Data == "" {
					continue
				}
				blk = map[string]any{"type": "redacted_thinking", "data": p.Data}
			case "tool_use":
				in := p.Input
				if len(bytes.TrimSpace(in)) == 0 {
					in = json.RawMessage(`{}`)
				}
				blk = map[string]any{
					"type":  "tool_use",
					"id":    p.ToolCallID,
					"name":  p.ToolName,
					"input": json.RawMessage(in),
				}
			case "tool_result":
				var content any = p.Text
				if len(p.Images) > 0 {
					cblocks := make([]map[string]any, 0, 1+len(p.Images))
					if p.Text != "" {
						cblocks = append(cblocks, map[string]any{"type": "text", "text": p.Text})
					}
					for _, img := range p.Images {
						if img.Data == "" {
							continue
						}
						mime := img.MimeType
						if mime == "" {
							mime = "image/png"
						}
						cblocks = append(cblocks, map[string]any{
							"type": "image",
							"source": map[string]any{
								"type":       "base64",
								"media_type": mime,
								"data":       img.Data,
							},
						})
					}
					if len(cblocks) > 0 {
						content = cblocks
					}
				}
				blk = map[string]any{
					"type":        "tool_result",
					"tool_use_id": p.ToolCallID,
					"content":     content,
				}
				if p.IsError {
					blk["is_error"] = true
				}
			}
			if blk != nil {
				if p.CachePoint && isAnthropicCacheablePart(p) {
					blk["cache_control"] = anthropicCacheControl(cacheTTL)
				}
				blocks = append(blocks, blk)
			}
		}
		appendRole(role, blocks)
	}
	return out
}

func isAnthropicAdaptiveModel(model string) bool {
	lower := strings.ToLower(strings.TrimSpace(model))
	if i := strings.LastIndex(lower, "/"); i >= 0 {
		lower = lower[i+1:]
	}
	return strings.HasPrefix(lower, "claude-opus-4-6") || strings.HasPrefix(lower, "claude-sonnet-4-6")
}

func isAnthropicMaxEffortModel(model string) bool {
	lower := strings.ToLower(strings.TrimSpace(model))
	if i := strings.LastIndex(lower, "/"); i >= 0 {
		lower = lower[i+1:]
	}
	return strings.HasPrefix(lower, "claude-opus-4-6")
}

// anthropicHistorySupportsThinking returns false when continuing an active tool-use
// loop whose assistant turn(s) lack a valid Anthropic thinking / redacted_thinking
// leading block (e.g. after cross-provider failover from OpenAI/Gemini or after
// enabling thinking mid-loop). Anthropic rejects such requests with HTTP 400.
func anthropicHistorySupportsThinking(msgs []Message) bool {
	sawToolTail := false
	for i := len(msgs) - 1; i >= 0; i-- {
		m := msgs[i]
		switch m.Role {
		case RoleTool:
			sawToolTail = true
		case RoleUser:
			// A pure user message with no tool results after it starts a brand-new
			// turn; Anthropic permits enabling thinking on new turns regardless of
			// prior turns' thinking blocks.
			if !sawToolTail {
				return true
			}
		case RoleAssistant:
			if !sawToolTail {
				return true
			}
			hasToolUse := false
			firstBlockIsThinking := false
			sawFirstBlock := false
			for _, p := range m.Parts {
				switch p.Type {
				case "thinking":
					if p.Signature == "" {
						continue
					}
					if !sawFirstBlock {
						sawFirstBlock = true
						firstBlockIsThinking = true
					}
				case "redacted_thinking":
					if p.Data == "" {
						continue
					}
					if !sawFirstBlock {
						sawFirstBlock = true
						firstBlockIsThinking = true
					}
				case "text":
					if p.Text == "" {
						continue
					}
					if !sawFirstBlock {
						sawFirstBlock = true
					}
				case "image":
					if p.Data == "" {
						continue
					}
					if !sawFirstBlock {
						sawFirstBlock = true
					}
				case "tool_use":
					hasToolUse = true
					if !sawFirstBlock {
						sawFirstBlock = true
					}
				}
			}
			if hasToolUse && !firstBlockIsThinking {
				return false
			}
			// Continue scanning backwards only while still inside the current tool loop.
			sawToolTail = false
			if i > 0 && msgs[i-1].Role == RoleTool {
				sawToolTail = true
			} else {
				return true
			}
		}
	}
	return true
}

func anthropicThinkingBudget(effort string, maxOut int, supported bool) int {
	if !supported || effort == "" {
		return 0
	}
	var want int
	switch strings.ToLower(effort) {
	case "low":
		want = 2048
	case "medium":
		want = 4096
	case "high":
		want = 8192
	case "max":
		want = 16384
	default:
		return 0
	}
	if maxOut <= 1024 {
		return 0
	}
	if want >= maxOut {
		want = maxOut - 1024
	}
	if want < 1024 {
		return 0
	}
	return want
}

func normalizeAnthropicStopReason(r string) string {
	switch r {
	case "tool_use":
		return "tool_use"
	case "max_tokens":
		return "max_tokens"
	case "end_turn", "stop_sequence":
		return "end_turn"
	default:
		return fmt.Sprintf("%s", r)
	}
}
