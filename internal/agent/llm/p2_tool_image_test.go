package llm

import (
	"testing"
)

func TestToolResultImageEncodingAcrossProviders(t *testing.T) {
	msgs := []Message{
		{Role: RoleUser, Parts: []ContentPart{{Type: "text", Text: "check screenshot"}}},
		{Role: RoleAssistant, Parts: []ContentPart{{Type: "tool_use", ToolCallID: "call_img", ToolName: "Read"}}},
		{Role: RoleTool, Parts: []ContentPart{{
			Type:       "tool_result",
			ToolCallID: "call_img",
			ToolName:   "Read",
			Text:       "Image shot.png (image/png, 10x10, 120 bytes)",
			Images: []ContentPart{{
				Type:     "image",
				MimeType: "image/png",
				Data:     "AAAA",
			}},
		}}},
	}

	// Token estimation includes attached image tokens.
	if got := EstimatePartTokens(msgs[2].Parts[0]); got < EstimatedImageTokens {
		t.Fatalf("expected EstimatePartTokens >= %d, got %d", EstimatedImageTokens, got)
	}

	// 1. Anthropic encodes tool_result.content as block array [text, image].
	anth := encodeAnthropicMessages(msgs)
	lastAnth := anth[len(anth)-1]
	anthBlocks, ok := lastAnth["content"].([]map[string]any)
	if !ok || len(anthBlocks) == 0 {
		t.Fatalf("unexpected anthropic content: %#v", lastAnth["content"])
	}
	trBlocks, ok := anthBlocks[0]["content"].([]map[string]any)
	if !ok || len(trBlocks) != 2 || trBlocks[1]["type"] != "image" {
		t.Fatalf("expected anthropic tool_result content array [text, image], got %#v", anthBlocks[0]["content"])
	}

	// 2. OpenAI Chat keeps role=tool string content + appends companion user image_url message.
	oai := encodeOpenAIChatMessages(nil, msgs)
	if len(oai) < 4 {
		t.Fatalf("expected companion user message for OpenAI Chat, got %d messages", len(oai))
	}
	if oai[len(oai)-2]["role"] != "tool" || oai[len(oai)-1]["role"] != "user" {
		t.Fatalf("unexpected OpenAI Chat tail roles: %#v, %#v", oai[len(oai)-2]["role"], oai[len(oai)-1]["role"])
	}
	oaiContent, ok := oai[len(oai)-1]["content"].([]map[string]any)
	if !ok || len(oaiContent) != 2 || oaiContent[1]["type"] != "image_url" {
		t.Fatalf("expected image_url in companion user message, got %#v", oai[len(oai)-1]["content"])
	}

	// 3. OpenAI Responses emits function_call_output + companion user input_image message.
	resp := encodeOpenAIResponsesInput(msgs)
	if len(resp) < 2 || resp[len(resp)-2]["type"] != "function_call_output" || resp[len(resp)-1]["type"] != "message" {
		t.Fatalf("unexpected OpenAI Responses tail: %#v", resp)
	}
	respContent, ok := resp[len(resp)-1]["content"].([]map[string]any)
	if !ok || len(respContent) != 2 || respContent[1]["type"] != "input_image" {
		t.Fatalf("expected input_image in Responses companion message, got %#v", resp[len(resp)-1]["content"])
	}

	// 4. Gemini emits functionResponse + sibling inlineData part in the same user turn.
	gem := encodeGeminiContents(msgs)
	lastGem := gem[len(gem)-1]
	gemParts, ok := lastGem["parts"].([]map[string]any)
	if !ok || len(gemParts) != 2 || gemParts[0]["functionResponse"] == nil || gemParts[1]["inlineData"] == nil {
		t.Fatalf("expected Gemini [functionResponse, inlineData], got %#v", lastGem["parts"])
	}
}
