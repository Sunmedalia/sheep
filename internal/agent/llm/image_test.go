package llm

import (
	"encoding/base64"
	"testing"
)

func TestEncodeImageContentPartsAcrossProviders(t *testing.T) {
	b64 := base64.StdEncoding.EncodeToString([]byte("fake-png-bytes"))
	msgs := []Message{{
		Role: RoleUser,
		Parts: []ContentPart{
			{Type: "text", Text: "What is in this screenshot?"},
			{Type: "image", MimeType: "image/png", Data: b64},
		},
	}}

	// 1. Anthropic
	anth := encodeAnthropicMessages(msgs)
	if len(anth) != 1 {
		t.Fatalf("anthropic: expected 1 message, got %d", len(anth))
	}
	anthBlocks, ok := anth[0]["content"].([]map[string]any)
	if !ok || len(anthBlocks) != 2 || anthBlocks[1]["type"] != "image" {
		t.Fatalf("anthropic: expected text + image blocks, got %#v", anth[0]["content"])
	}
	src, _ := anthBlocks[1]["source"].(map[string]any)
	if src["type"] != "base64" || src["media_type"] != "image/png" || src["data"] != b64 {
		t.Fatalf("anthropic: unexpected image source %#v", src)
	}

	// 2. OpenAI Chat Completions
	oaiChat := encodeOpenAIChatMessages(nil, msgs)
	if len(oaiChat) != 1 {
		t.Fatalf("openai_chat: expected 1 message, got %d", len(oaiChat))
	}
	chatParts, ok := oaiChat[0]["content"].([]map[string]any)
	if !ok || len(chatParts) != 2 || chatParts[1]["type"] != "image_url" {
		t.Fatalf("openai_chat: expected multimodal content slice, got %#v", oaiChat[0]["content"])
	}
	imgURL, _ := chatParts[1]["image_url"].(map[string]any)
	if imgURL["url"] != "data:image/png;base64,"+b64 {
		t.Fatalf("openai_chat: unexpected url %#v", imgURL)
	}

	// 3. OpenAI Responses API
	oaiResp := encodeOpenAIResponsesInput(msgs)
	if len(oaiResp) != 1 {
		t.Fatalf("openai_responses: expected 1 item, got %d", len(oaiResp))
	}
	respParts, ok := oaiResp[0]["content"].([]map[string]any)
	if !ok || len(respParts) != 2 || respParts[1]["type"] != "input_image" {
		t.Fatalf("openai_responses: expected input_text + input_image, got %#v", oaiResp[0]["content"])
	}
	if respParts[1]["image_url"] != "data:image/png;base64,"+b64 {
		t.Fatalf("openai_responses: unexpected image_url %#v", respParts[1])
	}

	// 4. Gemini
	gem := encodeGeminiContents(msgs)
	if len(gem) != 1 {
		t.Fatalf("gemini: expected 1 content, got %d", len(gem))
	}
	gemParts, ok := gem[0]["parts"].([]map[string]any)
	if !ok || len(gemParts) != 2 {
		t.Fatalf("gemini: expected 2 parts, got %#v", gem[0]["parts"])
	}
	inline, _ := gemParts[1]["inlineData"].(map[string]any)
	if inline["mimeType"] != "image/png" || inline["data"] != b64 {
		t.Fatalf("gemini: unexpected inlineData %#v", inline)
	}
}

func TestImageTokenEstimationAndCachePolicy(t *testing.T) {
	// Simulate a large ~2 MiB base64 payload; token estimate must use fixed
	// EstimatedImageTokens rather than 6 or raw base64 byte count (~580k).
	bigB64 := base64.StdEncoding.EncodeToString(make([]byte, 2*1024*1024))
	imgPart := ContentPart{Type: "image", MimeType: "image/png", Data: bigB64}
	if got := EstimatePartTokens(imgPart); got != EstimatedImageTokens {
		t.Fatalf("EstimatePartTokens(image) = %d, want %d", got, EstimatedImageTokens)
	}
	if got := EstimatePartTokens(ContentPart{Type: "image"}); got != 0 {
		t.Fatalf("EstimatePartTokens(empty image) = %d, want 0", got)
	}

	req := StreamRequest{
		Messages: []Message{{
			Role: RoleUser,
			Parts: []ContentPart{
				{Type: "text", Text: "Inspect this"},
				imgPart,
				{Type: "image", MimeType: "image/png", Data: ""},
			},
		}},
	}
	est := EstimateMessagesTokens(req)
	if est < EstimatedImageTokens || est > EstimatedImageTokens+100 {
		t.Fatalf("EstimateMessagesTokens(image req) = %d, expected around %d", est, EstimatedImageTokens)
	}

	cached := ApplyCachePolicy("anthropic", req)
	parts := cached.Messages[0].Parts
	if parts[2].CachePoint {
		t.Fatal("expected empty image part NOT to receive CachePoint")
	}
	if !parts[1].CachePoint {
		t.Fatal("expected non-empty image part to receive Anthropic CachePoint")
	}
	anth := encodeAnthropicMessages(cached.Messages)
	anthBlocks := anth[0]["content"].([]map[string]any)
	if len(anthBlocks) != 2 {
		t.Fatalf("expected 2 encoded anthropic blocks (empty image skipped), got %d", len(anthBlocks))
	}
	if _, hasCC := anthBlocks[1]["cache_control"]; !hasCC {
		t.Fatalf("expected cache_control on encoded image block, got %#v", anthBlocks[1])
	}
}
