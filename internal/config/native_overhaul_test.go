package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUpdateNativeAgentConfigAndSaveThemeClearsStaleColorOverrides(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	initial := `{
  "customKey": 42,
  "theme": {
    "name": "dodo",
    "background": "#101010",
    "accent": "#ff8800",
    "customThemeMeta": true
  }
}`
	if err := os.WriteFile(path, []byte(initial), 0600); err != nil {
		t.Fatal(err)
	}
	if err := SaveTheme(path, "dodo-paper"); err != nil {
		t.Fatalf("SaveTheme: %v", err)
	}
	if err := UpdateNativeAgentConfig(path, func(na *NativeAgentConfig) error {
		na.ReasoningEffort = "high"
		na.UI.ThinkingDisplay = ThinkingDisplayHidden
		return nil
	}); err != nil {
		t.Fatalf("UpdateNativeAgentConfig: %v", err)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if !strings.Contains(text, `"customKey": 42`) || !strings.Contains(text, `"customThemeMeta": true`) {
		t.Fatalf("expected unknown keys preserved:\n%s", text)
	}
	if strings.Contains(text, `"background"`) || strings.Contains(text, `"accent"`) {
		t.Fatalf("expected SaveTheme to clear stale dark color overrides when switching to light preset:\n%s", text)
	}
	if !strings.Contains(text, `"name": "dodo-paper"`) {
		t.Fatalf("expected theme name dodo-paper:\n%s", text)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Theme.Background != "#F7F3EC" {
		t.Fatalf("expected dodo-paper light background #F7F3EC, got %q", cfg.Theme.Background)
	}
	if cfg.NativeAgent.ReasoningEffort != "high" || cfg.NativeAgent.UI.EffectiveThinkingDisplay() != ThinkingDisplayHidden {
		t.Fatalf("unexpected reloaded nativeAgent: %+v", cfg.NativeAgent)
	}
	if err := SaveThemeOverrides(path, Theme{Accent: "#123456"}); err != nil {
		t.Fatalf("SaveThemeOverrides: %v", err)
	}
	cfg2, err := Load(path)
	if err != nil || cfg2.Theme.Accent != "#123456" || cfg2.Theme.Background != "#F7F3EC" {
		t.Fatalf("unexpected theme after SaveThemeOverrides: %+v err=%v", cfg2.Theme, err)
	}
}

func TestResolveDefaultModelWithoutDefaultProvider(t *testing.T) {
	na := NativeAgentConfig{
		DefaultModel: "custom-model-x",
		Providers: map[string]LLMProviderConfig{
			"anthropic": {Kind: "anthropic", BaseURL: "https://api.anthropic.com"},
			"openai":    {Kind: "openai-responses", BaseURL: "https://api.openai.com/v1"},
		},
	}
	if pid, _, _ := ResolveActiveNativeProvider(na, nil); pid != "" {
		t.Fatal("unconfigured model selected")
	}
	na.UpsertModel(ModelConfig{Provider: "openai", ID: "custom-model-x"})
	na.DefaultProvider = ""
	pid, _, model := ResolveActiveNativeProvider(na, map[string]string{"openai": "sk-test"})
	if pid != "openai" || model != "custom-model-x" {
		t.Fatalf("expected openai / custom-model-x, got %s / %s", pid, model)
	}
}

func TestAllowInsecureHTTPForLANEndpoint(t *testing.T) {
	dir := t.TempDir()
	blockedPath := filepath.Join(dir, "blocked.json")
	_ = os.WriteFile(blockedPath, []byte(`{
  "nativeAgent": {
    "providers": {
      "lan": {
        "kind": "openai-chat",
        "baseURL": "http://192.168.1.50:11434/v1",
        "defaultModel": "qwen3:32b"
      }
    }
  }
}`), 0600)
	if _, err := Load(blockedPath); err == nil {
		t.Fatal("expected plain HTTP LAN endpoint without allowInsecureHTTP to be rejected")
	}

	allowedPath := filepath.Join(dir, "allowed.json")
	_ = os.WriteFile(allowedPath, []byte(`{
  "nativeAgent": {
    "providers": {
      "lan": {
        "kind": "openai-chat",
        "baseURL": "http://192.168.1.50:11434/v1",
        "allowInsecureHTTP": true,
        "defaultModel": "qwen3:32b"
      }
    }
  }
}`), 0600)
	cfg, err := Load(allowedPath)
	if err != nil {
		t.Fatalf("expected allowInsecureHTTP LAN endpoint to load, got %v", err)
	}
	if !cfg.NativeAgent.Providers["lan"].AllowInsecureHTTP {
		t.Fatal("expected AllowInsecureHTTP preserved")
	}
}

func TestDoctorShowsProvidersAndWarnings(t *testing.T) {
	cfg := Default()
	cfg.LoadWarnings = []string{"sample warning"}
	out := DoctorWithOptions(cfg, DoctorOptions{})
	if !strings.Contains(out, "Configured LLM Providers:") || !strings.Contains(out, "sample warning") {
		t.Fatalf("expected doctor output to include providers and warnings:\n%s", out)
	}
}
