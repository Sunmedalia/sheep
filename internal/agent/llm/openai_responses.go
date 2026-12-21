package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"dodo/internal/config"
)

type OpenAIResponsesProvider struct {
	*baseHTTPClient
}

func NewOpenAIResponsesProvider(id string, cfg config.LLMProviderConfig, apiKey, proxyURL string) (*OpenAIResponsesProvider, error) {
	base, err := newBaseHTTPClient(id, cfg, apiKey, proxyURL)
	if err != nil {
		return nil, err
	}
	return &OpenAIResponsesProvider{baseHTTPClient: base}, nil
}

func (p *OpenAIResponsesProvider) ID() string   { return p.id }
func (p *OpenAIResponsesProvider) Kind() string { return "openai-responses" }

func (p *OpenAIResponsesProvider) Capabilities() ProviderCapabilities {
	return ProviderCapabilities{
		SupportsPromptCache: true,
		SupportsThinking:    true,
		SupportsTools:       true,
		SupportsAffinity:    supportsOpenAIPromptCache(p.baseURL),
	}
}

func (p *OpenAIResponsesProvider) Stream(ctx context.Context, req StreamRequest, onEvent func(StreamEvent)) (Usage, string, error) {
	cfg := p.cfgSnapshot()
	req = ApplyCachePolicy("openai-responses", req)
	modelInfo := ResolveModelInfo(req.Model, cfg)

	maxOut := req.MaxOutputTokens
	if maxOut <= 0 {
		maxOut = modelInfo.MaxOutputTokens
	}
	if maxOut <= 0 {
		maxOut = 8192
	}

	var sysParts []string
	for _, s := range req.SystemSections {
		if strings.TrimSpace(s.Text) != "" {
			sysParts = append(sysParts, s.Text)
		}
	}

	payload := map[string]any{
		"model":             req.Model,
		"input":             encodeOpenAIResponsesInput(req.Messages),
		"stream":            true,
		"max_output_tokens": maxOut,
		"store":             false,
	}
	if len(sysParts) > 0 {
		payload["instructions"] = strings.Join(sysParts, "\n\n")
	}
	if len(req.Tools) > 0 {
		payload["tools"] = encodeOpenAIResponsesTools(req.Tools)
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
	effort := strings.ToLower(strings.TrimSpace(req.ReasoningEffort))
	reasoningModel := isOpenAIReasoningModel(req.Model)
	if modelInfo.SupportsThinking {
		switch effort {
		case "off", "none":
			if isOpenAIGPT51Plus(req.Model) {
				payload["reasoning"] = map[string]any{"effort": "none"}
			}
		case "":
			if reasoningModel {
				// Reasoning models think by default even without an explicit effort;
				// request encrypted_content so stateless (store:false) tool loops keep state.
				payload["include"] = []string{"reasoning.encrypted_content"}
			}
		default:
			if effort == "max" {
				effort = "high"
			}
			payload["reasoning"] = map[string]any{
				"effort":  effort,
				"summary": "auto",
			}
			payload["include"] = []string{"reasoning.encrypted_content"}
		}
	}
	if req.Temperature != nil && !reasoningModel {
		payload["temperature"] = *req.Temperature
	}

	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return Usage{}, "", err
	}

	endpoint := p.baseURL + "/responses"
	if strings.HasSuffix(p.baseURL, "/responses") {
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

	type fnItem struct {
		callID  string
		name    string
		args    strings.Builder
		emitted bool
	}
	byItemID := map[string]*fnItem{}
	byCallID := map[string]*fnItem{}
	var itemOrder []*fnItem
	var usage Usage
	stopReason := "end_turn"
	hasToolCalls := false
	sawTerminal := false

	// Some gateways put the call ID in item_id or send call_id alone.
	// Prefer a true item ID when the namespaces overlap.
	lookupCall := func(id, callID string) *fnItem {
		if it := byItemID[id]; it != nil {
			return it
		}
		if callID != "" {
			return byCallID[callID]
		}
		return byCallID[id]
	}

	// Compatible gateways may omit item.id on the final event. Keep both
	// identifiers bound to one emission state throughout the stream.
	trackCall := func(id, callID, name string) *fnItem {
		it := lookupCall(id, callID)
		if it == nil {
			key := callID
			if key == "" {
				key = id
			}
			it = &fnItem{callID: key, name: name}
			itemOrder = append(itemOrder, it)
			hasToolCalls = true
			if onEvent != nil {
				onEvent(StreamEvent{Kind: EventToolCallStart, ToolCallID: key, ToolName: name})
			}
		}
		if id != "" {
			byItemID[id] = it
		}
		if callID != "" {
			byCallID[callID] = it
		}
		return it
	}

	err = scanSSE(ctx, resp.Body, func(ev sseEvent) error {
		data := strings.TrimSpace(ev.Data)
		if data == "" || data == "[DONE]" {
			return nil
		}
		var header struct {
			Type string `json:"type"`
		}
		if json.Unmarshal([]byte(data), &header) != nil {
			return nil
		}
		switch header.Type {
		case "response.output_text.delta":
			touchStreamProgress(resp.Body)
			var d struct {
				Delta string `json:"delta"`
			}
			if json.Unmarshal([]byte(data), &d) == nil && d.Delta != "" && onEvent != nil {
				onEvent(StreamEvent{Kind: EventTextDelta, Text: d.Delta})
			}
		case "response.reasoning_summary_text.delta", "response.reasoning.delta", "response.reasoning_text.delta":
			touchStreamProgress(resp.Body)
			var d struct {
				Delta string `json:"delta"`
			}
			if json.Unmarshal([]byte(data), &d) == nil && d.Delta != "" && onEvent != nil {
				onEvent(StreamEvent{Kind: EventThinkingDelta, Text: d.Delta})
			}
		case "response.output_item.added":
			touchStreamProgress(resp.Body)
			var added struct {
				Item struct {
					ID     string `json:"id"`
					Type   string `json:"type"`
					CallID string `json:"call_id"`
					Name   string `json:"name"`
				} `json:"item"`
			}
			if json.Unmarshal([]byte(data), &added) == nil && added.Item.Type == "function_call" {
				trackCall(added.Item.ID, added.Item.CallID, added.Item.Name)
			}
		case "response.function_call_arguments.delta":
			touchStreamProgress(resp.Body)
			var d struct {
				CallID string `json:"call_id"`
				ItemID string `json:"item_id"`
				Delta  string `json:"delta"`
			}
			if json.Unmarshal([]byte(data), &d) == nil {
				if it := lookupCall(d.ItemID, d.CallID); it != nil && !it.emitted {
					it.args.WriteString(d.Delta)
					if onEvent != nil && d.Delta != "" {
						onEvent(StreamEvent{
							Kind:       EventToolCallDelta,
							ToolCallID: it.callID,
							ToolName:   it.name,
							ArgsDelta:  d.Delta,
						})
					}
				}
			}
		case "response.function_call_arguments.done":
			touchStreamProgress(resp.Body)
			var d struct {
				CallID    string `json:"call_id"`
				ItemID    string `json:"item_id"`
				Arguments string `json:"arguments"`
			}
			if json.Unmarshal([]byte(data), &d) == nil {
				if it := lookupCall(d.ItemID, d.CallID); it != nil && !it.emitted {
					it.emitted = true
					rawArgs := strings.TrimSpace(d.Arguments)
					if rawArgs == "" {
						rawArgs = it.args.String()
					}
					if onEvent != nil {
						onEvent(toolCallDoneEvent(it.callID, it.name, rawArgs, ""))
					}
				}
			}
		case "response.output_item.done":
			touchStreamProgress(resp.Body)
			var d struct {
				Item struct {
					ID               string `json:"id"`
					Type             string `json:"type"`
					CallID           string `json:"call_id"`
					Name             string `json:"name"`
					Arguments        string `json:"arguments"`
					EncryptedContent string `json:"encrypted_content"`
					Summary          []struct {
						Type string `json:"type"`
						Text string `json:"text"`
					} `json:"summary"`
				} `json:"item"`
			}
			if json.Unmarshal([]byte(data), &d) == nil {
				switch d.Item.Type {
				case "reasoning":
					var sumParts []string
					for _, s := range d.Item.Summary {
						if strings.TrimSpace(s.Text) != "" {
							sumParts = append(sumParts, s.Text)
						}
					}
					blk := ContentPart{
						Type:             "thinking",
						Text:             strings.Join(sumParts, "\n"),
						ItemID:           d.Item.ID,
						EncryptedContent: d.Item.EncryptedContent,
					}
					if onEvent != nil && (blk.Text != "" || blk.EncryptedContent != "") {
						onEvent(StreamEvent{Kind: EventThinkingBlockDone, Block: &blk})
					}
				case "function_call":
					it := trackCall(d.Item.ID, d.Item.CallID, d.Item.Name)
					if !it.emitted {
						it.emitted = true
						rawArgs := strings.TrimSpace(d.Item.Arguments)
						if rawArgs == "" {
							rawArgs = it.args.String()
						}
						if onEvent != nil {
							onEvent(toolCallDoneEvent(it.callID, it.name, rawArgs, ""))
						}
					}
				}
			}
		case "response.completed", "response.incomplete":
			touchStreamProgress(resp.Body)
			sawTerminal = true
			var comp struct {
				Response struct {
					Status            string `json:"status"`
					IncompleteDetails *struct {
						Reason string `json:"reason"`
					} `json:"incomplete_details"`
					Usage *struct {
						InputTokens        int `json:"input_tokens"`
						OutputTokens       int `json:"output_tokens"`
						InputTokensDetails *struct {
							CachedTokens int `json:"cached_tokens"`
						} `json:"input_tokens_details"`
						OutputTokensDetails *struct {
							ReasoningTokens int `json:"reasoning_tokens"`
						} `json:"output_tokens_details"`
					} `json:"usage"`
				} `json:"response"`
			}
			if json.Unmarshal([]byte(data), &comp) == nil {
				if comp.Response.Usage != nil {
					cached := 0
					if comp.Response.Usage.InputTokensDetails != nil {
						cached = comp.Response.Usage.InputTokensDetails.CachedTokens
					}
					usage.CacheReadTokens = cached
					usage.InputTokens = max(0, comp.Response.Usage.InputTokens-cached)
					usage.OutputTokens = comp.Response.Usage.OutputTokens
					if comp.Response.Usage.OutputTokensDetails != nil {
						usage.ReasoningTokens = comp.Response.Usage.OutputTokensDetails.ReasoningTokens
					}
				}
				if comp.Response.IncompleteDetails != nil && comp.Response.IncompleteDetails.Reason == "max_output_tokens" {
					stopReason = "max_tokens"
				}
			}
		case "response.failed", "error":
			var fe struct {
				Code     any    `json:"code"`
				Message  string `json:"message"`
				Response *struct {
					Error *struct {
						Code    any    `json:"code"`
						Message string `json:"message"`
					} `json:"error"`
				} `json:"response"`
				Error *struct {
					Code    any    `json:"code"`
					Message string `json:"message"`
				} `json:"error"`
			}
			if json.Unmarshal([]byte(data), &fe) == nil {
				if fe.Response != nil && fe.Response.Error != nil {
					code, status := extractOpenAIErrorCodeStatus(fe.Response.Error.Code, "")
					return classifyProviderError(p.id, status, code, fe.Response.Error.Message, 0, p.secrets()...)
				}
				if fe.Error != nil {
					code, status := extractOpenAIErrorCodeStatus(fe.Error.Code, "")
					return classifyProviderError(p.id, status, code, fe.Error.Message, 0, p.secrets()...)
				}
				if fe.Message != "" || fe.Code != nil {
					code, status := extractOpenAIErrorCodeStatus(fe.Code, "")
					msg := fe.Message
					if msg == "" {
						msg = code
					}
					return classifyProviderError(p.id, status, code, msg, 0, p.secrets()...)
				}
			}
		}
		return nil
	})
	usage.EstimatedCostNano = EstimateCostNano(usage, modelInfo)
	if err != nil {
		return usage, stopReason, err
	}
	if !sawTerminal {
		return usage, stopReason, newTruncatedError(p.id, "missing response.completed / response.incomplete")
	}
	// Flush function calls whose arguments never got a done event.
	for _, it := range itemOrder {
		if !it.emitted && onEvent != nil {
			it.emitted = true
			onEvent(toolCallDoneEvent(it.callID, it.name, it.args.String(), ""))
		}
	}
	if hasToolCalls && stopReason == "end_turn" {
		stopReason = "tool_use"
	}
	if onEvent != nil {
		uCopy := usage
		onEvent(StreamEvent{Kind: EventUsage, Usage: &uCopy})
		onEvent(StreamEvent{Kind: EventDone, StopReason: stopReason, Usage: &uCopy})
	}
	return usage, stopReason, nil
}

func encodeOpenAIResponsesInput(msgs []Message) []map[string]any {
	var items []map[string]any
	for _, m := range msgs {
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
							content = append(content, map[string]any{"type": "input_text", "text": p.Text})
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
							"type":      "input_image",
							"image_url": "data:" + mime + ";base64," + p.Data,
						})
					}
				}
				if len(content) > 0 {
					items = append(items, map[string]any{
						"type":    "message",
						"role":    "user",
						"content": content,
					})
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
				items = append(items, map[string]any{
					"type":    "message",
					"role":    "user",
					"content": sb.String(),
				})
			}
		case RoleAssistant:
			var sb strings.Builder
			flushText := func() {
				if sb.Len() > 0 {
					items = append(items, map[string]any{
						"type":    "message",
						"role":    "assistant",
						"content": sb.String(),
					})
					sb.Reset()
				}
			}
			for _, p := range m.Parts {
				switch p.Type {
				case "text":
					sb.WriteString(p.Text)
				case "thinking":
					if p.EncryptedContent == "" {
						continue
					}
					flushText()
					summary := []map[string]any{}
					if strings.TrimSpace(p.Text) != "" {
						summary = append(summary, map[string]any{"type": "summary_text", "text": p.Text})
					}
					rItem := map[string]any{
						"type":              "reasoning",
						"summary":           summary,
						"encrypted_content": p.EncryptedContent,
					}
					if p.ItemID != "" {
						rItem["id"] = p.ItemID
					}
					items = append(items, rItem)
				case "tool_use":
					flushText()
					args := strings.TrimSpace(string(p.Input))
					if args == "" {
						args = "{}"
					}
					items = append(items, map[string]any{
						"type":      "function_call",
						"call_id":   p.ToolCallID,
						"name":      p.ToolName,
						"arguments": args,
					})
				}
			}
			flushText()
		case RoleTool:
			var attached []ContentPart
			for _, p := range m.Parts {
				if p.Type != "tool_result" {
					continue
				}
				items = append(items, map[string]any{
					"type":    "function_call_output",
					"call_id": p.ToolCallID,
					"output":  p.Text,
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
					"type": "input_text",
					"text": "[Image attachment(s) returned by the preceding tool call]",
				})
				for _, img := range attached {
					mime := img.MimeType
					if mime == "" {
						mime = "image/png"
					}
					content = append(content, map[string]any{
						"type":      "input_image",
						"image_url": "data:" + mime + ";base64," + img.Data,
					})
				}
				items = append(items, map[string]any{
					"type":    "message",
					"role":    "user",
					"content": content,
				})
			}
		}
	}
	return items
}

func encodeOpenAIResponsesTools(tools []ToolSpec) []map[string]any {
	out := make([]map[string]any, 0, len(tools))
	for _, t := range tools {
		schema := t.InputSchema
		if len(bytes.TrimSpace(schema)) == 0 {
			schema = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		out = append(out, map[string]any{
			"type":        "function",
			"name":        t.Name,
			"description": t.Description,
			"parameters":  json.RawMessage(schema),
		})
	}
	return out
}
