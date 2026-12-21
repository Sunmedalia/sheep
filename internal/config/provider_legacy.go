package config

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

func ProviderIsLocal(p LLMProviderConfig) bool {
	raw := strings.TrimSpace(p.BaseURL)
	if raw == "" {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	switch strings.ToLower(u.Hostname()) {
	case "localhost", "127.0.0.1", "::1":
		return true
	}
	return false
}

// Only decode legacy files here. New connections always specify a protocol and URL.
func decodeLegacyEndpoint(id string, p LLMProviderConfig, raw json.RawMessage, legacyModels []ModelConfig) LLMProviderConfig {
	if strings.TrimSpace(p.Kind) != "" && strings.TrimSpace(p.BaseURL) != "" {
		return p
	}
	// A protocol alone must never direct a new connection to an official service.
	var old struct{ Preset string }
	if err := json.Unmarshal(raw, &old); err != nil {
		return p
	}
	legacy := old.Preset != "" || p.DefaultModel != "" || strings.TrimSpace(p.Kind) == ""
	for _, m := range legacyModels {
		if strings.TrimSpace(m.Provider) == id {
			legacy = true
			break
		}
	}
	if !legacy {
		return p
	}
	const anthropic = "https://api.anthropic.com"
	const openai = "https://api.openai.com/v1"
	const gemini = "https://generativelanguage.googleapis.com/v1beta"
	var endpoint, env string
	if strings.TrimSpace(p.Kind) == "" {
		switch strings.ToLower(strings.TrimSpace(id)) {
		case "anthropic":
			p.Kind, endpoint, env = "anthropic", anthropic, "ANTHROPIC_API_KEY"
		case "openai":
			p.Kind, endpoint, env = "openai-responses", openai, "OPENAI_API_KEY"
		case "gemini":
			p.Kind, endpoint, env = "gemini", gemini, "GEMINI_API_KEY"
		case "deepseek":
			p.Kind, endpoint, env = "openai-chat", "https://api.deepseek.com/v1", "DEEPSEEK_API_KEY"
		case "ollama":
			p.Kind, endpoint = "openai-chat", "http://127.0.0.1:11434/v1"
		}
		if p.APIKeyEnv == "" && !p.Disabled {
			p.APIKeyEnv = env
		}
	} else {
		switch strings.ToLower(strings.TrimSpace(p.Kind)) {
		case "anthropic":
			endpoint = anthropic
		case "openai-responses", "openai-chat":
			endpoint = openai
		case "gemini":
			endpoint = gemini
		}
	}
	if strings.TrimSpace(p.BaseURL) == "" {
		p.BaseURL = endpoint
	}
	return p
}

func validateLegacyModels(na *NativeAgentConfig) error {
	seenModels := make(map[string]bool, len(na.Models))
	for i := range na.Models {
		na.Models[i].ID = strings.TrimSpace(na.Models[i].ID)
		na.Models[i].Provider = strings.TrimSpace(na.Models[i].Provider)
		na.Models[i].Name = strings.TrimSpace(na.Models[i].Name)
		mc := na.Models[i]
		if err := validateModelConfig(fmt.Sprintf("nativeAgent.models[%d]", i), mc); err != nil {
			return err
		}
		if mc.Provider == "" {
			return fmt.Errorf("nativeAgent.models[%d] (%s): provider is required", i, mc.ID)
		}
		mk := modelKey(mc.Provider, mc.ID)
		if seenModels[mk] {
			return fmt.Errorf("nativeAgent.models: duplicate model %q for provider %q", mc.ID, mc.Provider)
		}
		seenModels[mk] = true
	}
	return nil
}

// Older files could select a model solely through the global default pair.
// Only infer membership on file input, never after an edit or a CLI override.
func (n *NativeAgentConfig) importLegacyDefault() {
	id, model := strings.TrimSpace(n.DefaultProvider), strings.TrimSpace(n.DefaultModel)
	p, ok := n.Providers[id]
	if !ok || model == "" {
		return
	}
	if p.DefaultModel == "" && (p.Models != nil || len(n.ModelsForProvider(id)) > 0) {
		return
	}
	if _, found := n.FindModel(id, model); found {
		return
	}
	p.Models = append(p.Models, ModelConfig{ID: model})
	n.Providers[id] = p
}
