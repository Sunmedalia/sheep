package llm

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"dodo/internal/config"
)

func TestProviderHeadersExpandEnvAndSecretAndAllowHeaderOnlyAuth(t *testing.T) {
	t.Setenv("TEST_GATEWAY_TOKEN", "gw-env-secret-123456")

	var gotAuth, gotCustom string
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		gotAuth = r.Header.Get("x-api-key")
		gotCustom = r.Header.Get("X-Tenant-Token")
		body := "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":1}}}\n\n" +
			"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"OK\"}}\n\n" +
			"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	})

	cfg := config.LLMProviderConfig{
		Kind:              "anthropic",
		BaseURL:           "https://proxy.example.test",
		AllowInsecureHTTP: false,
		Headers: map[string]string{
			"x-api-key":      "${secret:anthropic_proxy}",
			"X-Tenant-Token": "Bearer ${env:TEST_GATEWAY_TOKEN}",
		},
	}

	// Empty apiKey succeeds when x-api-key is provided via expanded custom Headers!
	prov, err := NewProviderWithSecrets("anthropic", cfg, "", "", map[string]string{
		"anthropic_proxy": "sk-proxy-bound-987654",
	})
	if err != nil {
		t.Fatalf("NewProviderWithSecrets: %v", err)
	}
	prov.(*AnthropicProvider).httpClient.Transport = rt

	var reply strings.Builder
	_, _, err = prov.Stream(context.Background(), StreamRequest{
		Model: "claude-sonnet-4-6",
		Messages: []Message{
			{Role: RoleUser, Parts: []ContentPart{{Type: "text", Text: "hi"}}},
		},
		MaxOutputTokens: 16,
	}, func(ev StreamEvent) {
		if ev.Kind == EventTextDelta {
			reply.WriteString(ev.Text)
		}
	})
	if err != nil {
		t.Fatalf("Stream with header-only auth failed: %v", err)
	}
	if gotAuth != "sk-proxy-bound-987654" {
		t.Fatalf("x-api-key header = %q, want expanded secret", gotAuth)
	}
	if gotCustom != "Bearer gw-env-secret-123456" {
		t.Fatalf("X-Tenant-Token header = %q, want expanded env", gotCustom)
	}
	if reply.String() != "OK" {
		t.Fatalf("reply = %q, want OK", reply.String())
	}
}

func TestProviderHeadersNotDoubleExpanded(t *testing.T) {
	t.Setenv("SHOULD_NOT_EXPAND", "LEAKED_ENV_VALUE")
	var gotHeader string
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		gotHeader = r.Header.Get("X-Secret-Literal")
		body := "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":1}}}\n\n" +
			"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"OK\"}}\n\n" +
			"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	})

	cfg := config.LLMProviderConfig{
		Kind:    "anthropic",
		BaseURL: "https://proxy.example.test",
		Headers: map[string]string{
			"X-Secret-Literal": "${secret:literal_template}",
		},
	}
	prov, err := NewProviderWithSecrets("anthropic", cfg, "sk-api", "", map[string]string{
		"literal_template": "prefix-${env:SHOULD_NOT_EXPAND}-suffix",
	})
	if err != nil {
		t.Fatalf("NewProviderWithSecrets: %v", err)
	}
	prov.(*AnthropicProvider).httpClient.Transport = rt
	_, _, err = prov.Stream(context.Background(), StreamRequest{
		Model:           "claude-sonnet-4-6",
		Messages:        []Message{{Role: RoleUser, Parts: []ContentPart{{Type: "text", Text: "hi"}}}},
		MaxOutputTokens: 16,
	}, func(StreamEvent) {})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	if gotHeader != "prefix-${env:SHOULD_NOT_EXPAND}-suffix" {
		t.Fatalf("header was double-expanded: got %q", gotHeader)
	}
}
