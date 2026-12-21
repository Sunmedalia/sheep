package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"dodo/internal/config"
)

type OpenAIChatProvider struct {
	*baseHTTPClient
}

func NewOpenAIChatProvider(id string, cfg config.LLMProviderConfig, apiKey, proxyURL string) (*OpenAIChatProvider, error) {
	base, err := newBaseHTTPClient(id, cfg, apiKey, proxyURL)
	if err != nil {
		return nil, err
	}
	return &OpenAIChatProvider{baseHTTPClient: base}, nil
}

func (p *OpenAIChatProvider) ID() string   { return p.id }
func (p *OpenAIChatProvider) Kind() string { return "openai-chat" }

func (p *OpenAIChatProvider) Capabilities() ProviderCapabilities {
	return ProviderCapabilities{
		SupportsPromptCache: true,
		SupportsThinking:    true,
		SupportsTools:       true,
		SupportsAffinity:    supportsOpenAIPromptCache(p.baseURL),
	}
}

func isOfficialOpenAIEndpoint(baseURL string) bool {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "api.openai.com" || strings.HasSuffix(host, ".openai.com")
}

func supportsOpenAIPromptCache(baseURL string) bool {
	if isOfficialOpenAIEndpoint(baseURL) {
		return true
	}
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return strings.HasSuffix(host, ".openai.azure.com") || strings.HasSuffix(host, ".cognitiveservices.azure.com")
}

func isOpenAI24hCacheModel(model string) bool {
	m := strings.ToLower(strings.TrimSpace(model))
	if i := strings.LastIndex(m, "/"); i >= 0 {
		m = m[i+1:]
	}
	for _, prefix := range []string{"gpt-4.1", "gpt-5.1", "gpt-5.2", "gpt-5.3", "gpt-5.4"} {
		if strings.HasPrefix(m, prefix) {
			return true
		}
	}
	return false
}

func resolveOpenAICacheRetention(reqTTL, cfgTTL string) string {
	ttl := strings.ToLower(strings.TrimSpace(reqTTL))
	if ttl == "" {
		ttl = strings.ToLower(strings.TrimSpace(cfgTTL))
	}
	if ttl == "24h" || ttl == "1h" {
		return "24h"
	}
	return ""
}

func preserveReasoningHistory(lowerBase, lowerModel string) bool {
	shortModel := lowerModel
	if i := strings.LastIndex(shortModel, "/"); i >= 0 {
		shortModel = shortModel[i+1:]
	}
	switch {
	case strings.Contains(lowerBase, "deepseek") || strings.HasPrefix(shortModel, "deepseek"):
		return true
	case strings.Contains(lowerBase, "moonshot") || strings.HasPrefix(shortModel, "kimi"):
		return true
	case strings.Contains(lowerBase, "bigmodel") || strings.Contains(lowerBase, "zhipu") || strings.HasPrefix(shortModel, "glm-"):
		return true
	case strings.Contains(lowerBase, "dashscope") || strings.HasPrefix(shortModel, "qwen3") || strings.HasPrefix(shortModel, "qwq"):
		return true
	case strings.Contains(lowerBase, "minimax") || strings.HasPrefix(shortModel, "minimax"):
		return true
	default:
		return false
	}
}

func (p *OpenAIChatProvider) Stream(ctx context.Context, req StreamRequest, onEvent func(StreamEvent)) (Usage, string, error) {
	cfg := p.cfgSnapshot()
	req = ApplyCachePolicy("openai-chat", req)
	modelInfo := ResolveModelInfo(req.Model, cfg)

	maxOut := req.MaxOutputTokens
	if maxOut <= 0 {
		maxOut = modelInfo.MaxOutputTokens
	}
	if maxOut <= 0 {
		maxOut = 8192
	}

	lowerModel := strings.ToLower(strings.TrimSpace(req.Model))
	shortModel := lowerModel
	if i := strings.LastIndex(shortModel, "/"); i >= 0 {
		shortModel = shortModel[i+1:]
	}
	lowerBase := strings.ToLower(strings.TrimSpace(p.baseURL))
	isDeepSeek := strings.Contains(lowerBase, "deepseek") || (strings.HasPrefix(shortModel, "deepseek") && !strings.Contains(lowerBase, "openrouter"))
	keepReasoning := preserveReasoningHistory(lowerBase, lowerModel)

	payload := map[string]any{
		"model":          req.Model,
		"messages":       encodeOpenAIChatMessagesForProvider(req.SystemSections, req.Messages, keepReasoning),
		"stream":         true,
		"stream_options": map[string]any{"include_usage": true},
	}
	reasoningModel := isOpenAIReasoningModel(req.Model)
	if reasoningModel {
		// o-series / gpt-5 reject max_tokens and non-default temperature.
		payload["max_completion_tokens"] = maxOut
	} else {
		payload["max_tokens"] = maxOut
		if req.Temperature != nil {
			payload["temperature"] = *req.Temperature
		}
	}
	if len(req.Tools) > 0 {
		payload["tools"] = encodeOpenAIChatTools(req.Tools)
	}
	if supportsOpenAIPromptCache(p.baseURL) {
		if req.SessionAffinity != "" {
			payload["prompt_cache_key"] = req.SessionAffinity
		}
		if isOpenAI24hCacheModel(req.Model) {
			if ret := resolveOpenAICacheRetention(req.CacheTTL, cfg.PromptCacheTTL); ret != "" {
				payload["prompt_cache_retention"] = ret
			}
		}
	}
	if effort := strings.ToLower(strings.TrimSpace(req.ReasoningEffort)); effort != "" && effort != "off" && modelInfo.SupportsThinking {
		switch {
		case isDeepSeek:
			payload["thinking"] = map[string]any{"type": "enabled"}
		case strings.Contains(lowerBase, ":11434") || strings.EqualFold(p.id, "ollama"):
			payload["think"] = true
		default:
			if effort == "max" {
				effort = "high"
			}
			payload["reasoning_effort"] = effort
		}
	}

	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return Usage{}, "", err
	}

	endpoint := p.baseURL + "/chat/completions"
	if strings.HasSuffix(p.baseURL, "/chat/completions") {
		endpoint = p.baseURL
	}

	resp, err := p.doWithRetry(ctx, func() (*http.Request, error) {
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
		if err != nil {
			return nil, err
		}
		httpReq.Header.Set("Content-Type", "application/json")
		httpReq.Header.Set("Accept", "text/event-stream")
		if p.apiKey != "" {
			httpReq.Header.Set("Authorization", "Bearer "+p.apiKey)
		}
		return httpReq, nil
	}, func(status int, raw []byte, hdr http.Header) *APIError {
		return parseOpenAIError(p.id, status, raw, hdr, p.secrets()...)
	})
	if err != nil {
		return Usage{}, "", err
	}
	defer resp.Body.Close()

	type pendingTool struct {
		index   int
		id      string
		name    string
		started bool
		args    strings.Builder
	}
	toolMap := map[int]*pendingTool{}
	callPrefix := newSyntheticCallPrefix("call")
	var usage Usage
	stopReason := "end_turn"
	sawTerminal := false // [DONE] or a finish_reason
	var thinkSplit thinkTagSplitter
	var thinkBuf strings.Builder
	sawStructuredReasoning := false
	useThinkTags := modelInfo.SupportsThinking

	flushThinking := func() {
		if thinkBuf.Len() == 0 {
			return
		}
		txt := thinkBuf.String()
		thinkBuf.Reset()
		if onEvent != nil {
			blk := ContentPart{Type: "thinking", Text: txt}
			onEvent(StreamEvent{Kind: EventThinkingBlockDone, Block: &blk})
		}
	}

	emitThinking := func(delta string) {
		if delta == "" {
			return
		}
		if thinkBuf.Len() == 0 && onEvent != nil {
			onEvent(StreamEvent{Kind: EventThinkingStart})
		}
		thinkBuf.WriteString(delta)
		if onEvent != nil {
			onEvent(StreamEvent{Kind: EventThinkingDelta, Text: delta})
		}
	}

	emitText := func(delta string) {
		if delta == "" {
			return
		}
		if !useThinkTags || sawStructuredReasoning {
			flushThinking()
			if onEvent != nil {
				onEvent(StreamEvent{Kind: EventTextDelta, Text: delta})
			}
			return
		}
		for _, seg := range thinkSplit.PushSegments(delta) {
			if seg.isThink {
				if seg.text != "" {
					emitThinking(seg.text)
				}
				if seg.closedThink {
					flushThinking()
				}
				continue
			}
			if seg.text != "" {
				flushThinking()
				if onEvent != nil {
					onEvent(StreamEvent{Kind: EventTextDelta, Text: seg.text})
				}
			}
		}
	}

	err = scanSSE(ctx, resp.Body, func(ev sseEvent) error {
		data := strings.TrimSpace(ev.Data)
		if data == "[DONE]" {
			touchStreamProgress(resp.Body)
			sawTerminal = true
			return nil
		}
		if data == "" {
			return nil
		}
		var chunk struct {
			Choices []struct {
				Delta struct {
					Content          string `json:"content"`
					ReasoningContent string `json:"reasoning_content"`
					Reasoning        string `json:"reasoning"`
					ToolCalls        []struct {
						Index    int    `json:"index"`
						ID       string `json:"id"`
						Function struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
				FinishReason string `json:"finish_reason"`
			} `json:"choices"`
			Usage *struct {
				PromptTokens        int `json:"prompt_tokens"`
				CompletionTokens    int `json:"completion_tokens"`
				PromptTokensDetails *struct {
					CachedTokens int `json:"cached_tokens"`
				} `json:"prompt_tokens_details"`
				CompletionTokensDetails *struct {
					ReasoningTokens int `json:"reasoning_tokens"`
				} `json:"completion_tokens_details"`
			} `json:"usage"`
			Error *struct {
				Code    any    `json:"code"`
				Type    string `json:"type"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			return nil
		}
		if chunk.Error != nil && (chunk.Error.Message != "" || chunk.Error.Code != nil || chunk.Error.Type != "") {
			code, status := extractOpenAIErrorCodeStatus(chunk.Error.Code, chunk.Error.Type)
			msg := chunk.Error.Message
			if msg == "" {
				msg = code
			}
			return classifyProviderError(p.id, status, code, msg, 0, p.secrets()...)
		}
		if chunk.Usage != nil {
			touchStreamProgress(resp.Body)
			cached := 0
			if chunk.Usage.PromptTokensDetails != nil {
				cached = chunk.Usage.PromptTokensDetails.CachedTokens
			}
			usage.CacheReadTokens = cached
			usage.InputTokens = max(0, chunk.Usage.PromptTokens-cached)
			usage.OutputTokens = chunk.Usage.CompletionTokens
			if chunk.Usage.CompletionTokensDetails != nil {
				usage.ReasoningTokens = chunk.Usage.CompletionTokensDetails.ReasoningTokens
			}
		}
		for _, ch := range chunk.Choices {
			if ch.Delta.ReasoningContent != "" || ch.Delta.Reasoning != "" {
				sawStructuredReasoning = true
			}
			if rc := ch.Delta.ReasoningContent; rc != "" {
				touchStreamProgress(resp.Body)
				emitThinking(rc)
			} else if r := ch.Delta.Reasoning; r != "" {
				touchStreamProgress(resp.Body)
				emitThinking(r)
			}
			if ch.Delta.Content != "" {
				touchStreamProgress(resp.Body)
				emitText(ch.Delta.Content)
			}
			for _, tc := range ch.Delta.ToolCalls {
				touchStreamProgress(resp.Body)
				flushThinking()
				pt := toolMap[tc.Index]
				if pt == nil {
					pt = &pendingTool{index: tc.Index}
					toolMap[tc.Index] = pt
				}
				if tc.ID != "" && !pt.started {
					pt.id = tc.ID
				}
				if tc.Function.Name != "" {
					pt.name = tc.Function.Name
				}
				if !pt.started && pt.name != "" {
					if pt.id == "" {
						pt.id = fmt.Sprintf("%s_%d", callPrefix, tc.Index)
					}
					pt.started = true
					if onEvent != nil {
						onEvent(StreamEvent{
							Kind:       EventToolCallStart,
							ToolCallID: pt.id,
							ToolName:   pt.name,
						})
					}
				}
				if tc.Function.Arguments != "" {
					pt.args.WriteString(tc.Function.Arguments)
					if pt.started && onEvent != nil {
						onEvent(StreamEvent{
							Kind:       EventToolCallDelta,
							ToolCallID: pt.id,
							ToolName:   pt.name,
							ArgsDelta:  tc.Function.Arguments,
						})
					}
				}
			}
			if ch.FinishReason != "" {
				touchStreamProgress(resp.Body)
				sawTerminal = true
				stopReason = normalizeOpenAIStopReason(ch.FinishReason)
			}
		}
		return nil
	})
	usage.EstimatedCostNano = EstimateCostNano(usage, modelInfo)
	if err != nil {
		return usage, stopReason, err
	}
	if !sawTerminal {
		return usage, stopReason, newTruncatedError(p.id, "missing finish_reason / [DONE]")
	}

	if think, text := thinkSplit.Flush(); think != "" || text != "" {
		if think != "" {
			emitThinking(think)
		}
		if text != "" {
			flushThinking()
			if onEvent != nil {
				onEvent(StreamEvent{Kind: EventTextDelta, Text: text})
			}
		}
	}
	flushThinking()

	if len(toolMap) > 0 && onEvent != nil {
		indices := make([]int, 0, len(toolMap))
		for idx := range toolMap {
			indices = append(indices, idx)
		}
		sort.Ints(indices)
		for _, idx := range indices {
			pt := toolMap[idx]
			if pt.name == "" {
				continue
			}
			if !pt.started {
				if pt.id == "" {
					pt.id = fmt.Sprintf("%s_%d", callPrefix, pt.index)
				}
				onEvent(StreamEvent{Kind: EventToolCallStart, ToolCallID: pt.id, ToolName: pt.name})
			}
			onEvent(toolCallDoneEvent(pt.id, pt.name, pt.args.String(), ""))
		}
		if stopReason == "end_turn" {
			stopReason = "tool_use"
		}
	}

	if onEvent != nil {
		uCopy := usage
		onEvent(StreamEvent{Kind: EventUsage, Usage: &uCopy})
		onEvent(StreamEvent{Kind: EventDone, StopReason: stopReason, Usage: &uCopy})
	}
	return usage, stopReason, nil
}

func encodeOpenAIChatMessages(sections []SystemSection, msgs []Message) []map[string]any {
	return encodeOpenAIChatMessagesForProvider(sections, msgs, false)
}

func encodeOpenAIChatMessagesForProvider(sections []SystemSection, msgs []Message, includeAllReasoning bool) []map[string]any {
	var out []map[string]any
	var sysParts []string
	for _, s := range sections {
		if strings.TrimSpace(s.Text) != "" {
			sysParts = append(sysParts, s.Text)
		}
	}
	if len(sysParts) > 0 {
		out = append(out, map[string]any{
			"role":    "system",
			"content": strings.Join(sysParts, "\n\n"),
		})
	}
	// Find the last user message so reasoning_content is replayed for assistant
	// tool_calls within the active turn (required by DeepSeek/Kimi/GLM multi-step loops).
	lastUserIdx := -1
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == RoleUser {
			lastUserIdx = i
			break
		}
	}
	for idx, m := range msgs {
		switch m.Role {
		case RoleUser:
			hasImages := false
			for _, p := range m.Parts {
				if p.Type == "image" && p.Data != "" {
					hasImages = true
					break
				}
			}
			if hasImages {
				var content []map[string]any
				for _, p := range m.Parts {
					switch p.Type {
					case "text":
						if p.Text != "" {
							content = append(content, map[string]any{"type": "text", "text": p.Text})
						}
					case "image":
						if p.Data == "" {
							continue
						}
						mime := p.MimeType
						if mime == "" {
							mime = "image/png"
						}
						content = append(content, map[string]any{
							"type": "image_url",
							"image_url": map[string]any{
								"url": "data:" + mime + ";base64," + p.Data,
							},
						})
					}
				}
				if len(content) > 0 {
					out = append(out, map[string]any{"role": "user", "content": content})
				}
				continue
			}
			var sb strings.Builder
			for _, p := range m.Parts {
				if p.Type == "text" && p.Text != "" {
					if sb.Len() > 0 {
						sb.WriteString("\n")
					}
					sb.WriteString(p.Text)
				}
			}
			if sb.Len() > 0 {
				out = append(out, map[string]any{"role": "user", "content": sb.String()})
			}
		case RoleAssistant:
			var textBuf strings.Builder
			var thinkBuf strings.Builder
			var toolCalls []map[string]any
			for _, p := range m.Parts {
				switch p.Type {
				case "text":
					textBuf.WriteString(p.Text)
				case "thinking":
					if p.Text != "" {
						if thinkBuf.Len() > 0 {
							thinkBuf.WriteString("\n")
						}
						thinkBuf.WriteString(p.Text)
					}
				case "tool_use":
					args := strings.TrimSpace(string(p.Input))
					if args == "" {
						args = "{}"
					}
					toolCalls = append(toolCalls, map[string]any{
						"id":   p.ToolCallID,
						"type": "function",
						"function": map[string]any{
							"name":      p.ToolName,
							"arguments": args,
						},
					})
				}
			}
			if textBuf.Len() == 0 && len(toolCalls) == 0 {
				continue
			}
			entry := map[string]any{"role": "assistant"}
			if textBuf.Len() > 0 {
				entry["content"] = textBuf.String()
			} else {
				entry["content"] = nil
			}
			if len(toolCalls) > 0 {
				entry["tool_calls"] = toolCalls
			}
			// DeepSeek thinking mode with tools requires reasoning_content on historical
			// assistant messages (including prior turns and text-only turns); other
			// OpenAI-compatible reasoning models only need it on active-turn tool_calls.
			if thinkBuf.Len() > 0 && (includeAllReasoning || (len(toolCalls) > 0 && idx > lastUserIdx)) {
				entry["reasoning_content"] = thinkBuf.String()
			}
			out = append(out, entry)
		case RoleTool:
			var attached []ContentPart
			for _, p := range m.Parts {
				if p.Type != "tool_result" {
					continue
				}
				out = append(out, map[string]any{
					"role":         "tool",
					"tool_call_id": p.ToolCallID,
					"content":      p.Text,
				})
				for _, img := range p.Images {
					if img.Data != "" {
						attached = append(attached, img)
					}
				}
			}
			if len(attached) > 0 {
				content := make([]map[string]any, 0, 1+len(attached))
				content = append(content, map[string]any{
					"type": "text",
					"text": "[Image attachment(s) returned by the preceding tool call]",
				})
				for _, img := range attached {
					mime := img.MimeType
					if mime == "" {
						mime = "image/png"
					}
					content = append(content, map[string]any{
						"type": "image_url",
						"image_url": map[string]any{
							"url": "data:" + mime + ";base64," + img.Data,
						},
					})
				}
				out = append(out, map[string]any{
					"role":    "user",
					"content": content,
				})
			}
		}
	}
	return out
}

func encodeOpenAIChatTools(tools []ToolSpec) []map[string]any {
	out := make([]map[string]any, 0, len(tools))
	for _, t := range tools {
		schema := t.InputSchema
		if len(bytes.TrimSpace(schema)) == 0 {
			schema = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		out = append(out, map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        t.Name,
				"description": t.Description,
				"parameters":  json.RawMessage(schema),
			},
		})
	}
	return out
}

func extractOpenAIErrorCodeStatus(rawCode any, errType string) (code string, status int) {
	switch v := rawCode.(type) {
	case string:
		code = strings.TrimSpace(v)
		if n, err := strconv.Atoi(code); err == nil && n >= 400 && n <= 599 {
			status = n
		}
	case float64:
		n := int(v)
		if n > 0 {
			code = strconv.Itoa(n)
			if n >= 400 && n <= 599 {
				status = n
			}
		}
	case int:
		if v > 0 {
			code = strconv.Itoa(v)
			if v >= 400 && v <= 599 {
				status = v
			}
		}
	}
	if code == "" {
		code = strings.TrimSpace(errType)
	}
	return code, status
}

func parseOpenAIError(provider string, status int, raw []byte, hdr http.Header, secrets ...string) *APIError {
	var env struct {
		Error struct {
			Message string `json:"message"`
			Type    string `json:"type"`
			Code    any    `json:"code"`
		} `json:"error"`
	}
	msg := string(raw)
	code := ""
	if json.Unmarshal(raw, &env) == nil && env.Error.Message != "" {
		msg = env.Error.Message
		var parsedStatus int
		code, parsedStatus = extractOpenAIErrorCodeStatus(env.Error.Code, env.Error.Type)
		if status == 0 && parsedStatus > 0 {
			status = parsedStatus
		}
	}
	return classifyProviderError(provider, status, code, msg, parseRetryAfter(hdr), secrets...)
}

// isOpenAIReasoningModel reports o-series and gpt-5 family models, which take
// max_completion_tokens instead of max_tokens.
func isOpenAIReasoningModel(model string) bool {
	m := strings.ToLower(strings.TrimSpace(model))
	if i := strings.LastIndex(m, "/"); i >= 0 {
		m = m[i+1:]
	}
	if strings.HasPrefix(m, "gpt-5") {
		return true
	}
	if len(m) >= 2 && m[0] == 'o' && m[1] >= '1' && m[1] <= '9' {
		return true
	}
	return false
}

// isOpenAIGPT51Plus reports GPT-5.1+ models that accept reasoning.effort = "none".
func isOpenAIGPT51Plus(model string) bool {
	m := strings.ToLower(strings.TrimSpace(model))
	if i := strings.LastIndex(m, "/"); i >= 0 {
		m = m[i+1:]
	}
	return strings.HasPrefix(m, "gpt-5.")
}

func normalizeOpenAIStopReason(r string) string {
	switch r {
	case "tool_calls", "function_call":
		return "tool_use"
	case "length":
		return "max_tokens"
	default:
		return "end_turn"
	}
}

// thinkTagSplitter separates inline <think>...</think> reasoning emitted by
// open-weight reasoning models (e.g. DeepSeek-R1, Qwen3) across streaming chunks.
type thinkTagSplitter struct {
	inThink bool
	inFence bool
	pending string
}

type thinkSegment struct {
	isThink     bool
	text        string
	closedThink bool
}

func (s *thinkTagSplitter) Push(chunk string) (think, text string) {
	think, text, _ = s.PushWithClose(chunk)
	return think, text
}

func (s *thinkTagSplitter) PushWithClose(chunk string) (think, text string, closedThink bool) {
	var tBuf, oBuf strings.Builder
	for _, seg := range s.PushSegments(chunk) {
		if seg.isThink {
			tBuf.WriteString(seg.text)
			if seg.closedThink {
				closedThink = true
			}
		} else {
			oBuf.WriteString(seg.text)
		}
	}
	return tBuf.String(), oBuf.String(), closedThink
}

func (s *thinkTagSplitter) PushSegments(chunk string) []thinkSegment {
	buf := s.pending + chunk
	s.pending = ""
	var out []thinkSegment
	appendSeg := func(isThink bool, txt string, closed bool) {
		if txt == "" && !closed {
			return
		}
		if n := len(out); n > 0 && out[n-1].isThink == isThink && !out[n-1].closedThink {
			out[n-1].text += txt
			out[n-1].closedThink = closed
			return
		}
		out = append(out, thinkSegment{isThink: isThink, text: txt, closedThink: closed})
	}
	for len(buf) > 0 {
		if !s.inThink {
			if s.inFence {
				if idx := strings.Index(buf, "```"); idx >= 0 {
					appendSeg(false, buf[:idx+3], false)
					buf = buf[idx+3:]
					s.inFence = false
					continue
				}
				if cut := partialSuffixPrefix(buf, "```"); cut > 0 {
					appendSeg(false, buf[:len(buf)-cut], false)
					s.pending = buf[len(buf)-cut:]
					break
				}
				appendSeg(false, buf, false)
				break
			}
			fenceIdx := strings.Index(buf, "```")
			thinkIdx := strings.Index(buf, "<think>")
			if fenceIdx >= 0 && (thinkIdx < 0 || fenceIdx < thinkIdx) {
				appendSeg(false, buf[:fenceIdx+3], false)
				buf = buf[fenceIdx+3:]
				s.inFence = true
				continue
			}
			if thinkIdx >= 0 {
				appendSeg(false, buf[:thinkIdx], false)
				buf = buf[thinkIdx+len("<think>"):]
				s.inThink = true
				continue
			}
			cut := max(partialSuffixPrefix(buf, "<think>"), partialSuffixPrefix(buf, "```"))
			if cut > 0 {
				appendSeg(false, buf[:len(buf)-cut], false)
				s.pending = buf[len(buf)-cut:]
				break
			}
			appendSeg(false, buf, false)
			break
		}
		idx := strings.Index(buf, "</think>")
		if idx >= 0 {
			appendSeg(true, buf[:idx], true)
			buf = buf[idx+len("</think>"):]
			s.inThink = false
			continue
		}
		if cut := partialSuffixPrefix(buf, "</think>"); cut > 0 {
			appendSeg(true, buf[:len(buf)-cut], false)
			s.pending = buf[len(buf)-cut:]
			break
		}
		appendSeg(true, buf, false)
		break
	}
	return out
}

func (s *thinkTagSplitter) Flush() (think, text string) {
	if s.pending == "" {
		return "", ""
	}
	p := s.pending
	s.pending = ""
	if s.inThink {
		return p, ""
	}
	return "", p
}

func partialSuffixPrefix(s, tag string) int {
	maxN := min(len(s), len(tag)-1)
	for n := maxN; n >= 1; n-- {
		if strings.HasSuffix(s, tag[:n]) {
			return n
		}
	}
	return 0
}
