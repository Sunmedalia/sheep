package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDefaultConfigStartsWithNoHardcodedProvidersOrModels(t *testing.T) {
	cfg := Default()
	if len(cfg.NativeAgent.Providers) != 0 {
		t.Fatalf("expected 0 default providers, got %+v", cfg.NativeAgent.Providers)
	}
	if len(cfg.NativeAgent.Models) != 0 {
		t.Fatalf("expected 0 default models, got %+v", cfg.NativeAgent.Models)
	}
	pid, _, model := ResolveActiveNativeProvider(cfg.NativeAgent, nil)
	if pid != "" || model != "" {
		t.Fatalf("expected empty active resolution on empty config, got (%q, %q)", pid, model)
	}

}

func TestMultipleProviderInstancesAndSeparatedModels(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "")
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	raw := `{
  "nativeAgent": {
    "defaultProvider": "anthropic-relay",
    "defaultModel": "claude-opus-4-6",
    "providers": {
      "anthropic": {
        "preset": "anthropic",
        "kind": "anthropic",
        "name": "Anthropic Official",
        "baseURL": "https://api.anthropic.com",
        "apiKeyEnv": "ANTHROPIC_API_KEY"
      },
      "anthropic-relay": {
        "preset": "anthropic",
        "kind": "anthropic",
        "name": "Anthropic Relay",
        "baseURL": "https://relay.example.com"
      },
      "ollama-local": {
        "preset": "ollama",
        "kind": "openai-chat",
        "name": "Ollama Local",
        "baseURL": "http://127.0.0.1:11434/v1"
      }
    },
    "models": [
      { "id": "claude-sonnet-4-6", "provider": "anthropic", "name": "Sonnet Official" },
      { "id": "claude-sonnet-4-6", "provider": "anthropic-relay", "name": "Sonnet Relay", "contextWindow": 180000 },
      { "id": "claude-opus-4-6", "provider": "anthropic-relay", "contextWindow": 200000, "maxOutputTokens": 64000 },
      { "id": "qwen3:32b", "provider": "ollama-local" }
    ]
  }
}`
	if err := os.WriteFile(cfgPath, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(cfg.NativeAgent.Providers) != 3 {
		t.Fatalf("providers len = %d, want 3", len(cfg.NativeAgent.Providers))
	}
	// Explicitly cleared apiKeyEnv on anthropic-relay must stay empty.
	if cfg.NativeAgent.Providers["anthropic-relay"].APIKeyEnv != "" {
		t.Fatalf("expected empty apiKeyEnv on anthropic-relay, got %q", cfg.NativeAgent.Providers["anthropic-relay"].APIKeyEnv)
	}
	if len(cfg.NativeAgent.EffectiveModels()) != 4 {
		t.Fatalf("EffectiveModels len = %d, want 4", len(cfg.NativeAgent.EffectiveModels()))
	}
	relayModels := cfg.NativeAgent.ModelsForProvider("anthropic-relay")
	if len(relayModels) != 2 {
		t.Fatalf("anthropic-relay models len = %d, want 2", len(relayModels))
	}
	pid, pcfg, model := ResolveActiveNativeProvider(cfg.NativeAgent, nil)
	if pid != "anthropic-relay" || model != "claude-opus-4-6" {
		t.Fatalf("ResolveActiveNativeProvider = (%q, %q)", pid, model)
	}
	if len(pcfg.Models) != 2 {
		t.Fatalf("expected hydrated EffectiveProviderConfig.Models for anthropic-relay, got %+v", pcfg.Models)
	}

	// Cascade delete removes provider, its 2 bound models, and selects a replacement.
	na := CloneNativeAgentConfig(cfg.NativeAgent)
	removed := na.RemoveProviderCascade("anthropic-relay")
	if removed != 2 {
		t.Fatalf("RemoveProviderCascade removed = %d, want 2", removed)
	}
	if _, exists := na.Providers["anthropic-relay"]; exists {
		t.Fatal("anthropic-relay should be deleted")
	}
	if na.DefaultProvider != "ollama-local" || na.DefaultModel != "qwen3:32b" {
		t.Fatalf("unexpected replacement: %s/%s", na.DefaultProvider, na.DefaultModel)
	}
	if len(na.EffectiveModels()) != 2 {
		t.Fatalf("expected 2 remaining models after cascade delete, got %+v", na.EffectiveModels())
	}
	// Next resolution falls back cleanly to local ollama-local (no key needed).
	nextPID, _, nextModel := ResolveActiveNativeProvider(na, nil)
	if nextPID != "ollama-local" || nextModel != "qwen3:32b" {
		t.Fatalf("expected fallback to local ollama-local / qwen3:32b, got (%q, %q)", nextPID, nextModel)
	}
}

func TestTopLevelModelsValidationAndProjectLayerMerge(t *testing.T) {
	dir := t.TempDir()

	// Duplicate (provider, model) is rejected.
	dupPath := filepath.Join(dir, "dup.json")
	_ = os.WriteFile(dupPath, []byte(`{
  "nativeAgent": {
    "providers": { "openai": { "kind": "openai-responses", "baseURL": "https://api.openai.com/v1" } },
    "models": [
      { "id": "gpt-5.4", "provider": "openai" },
      { "id": "GPT-5.4", "provider": "openai" }
    ]
  }
}`), 0o600)
	if _, err := Load(dupPath); err == nil || !strings.Contains(err.Error(), "duplicate model") {
		t.Fatalf("expected duplicate model error, got %v", err)
	}

	// Project layer merges models onto global models without wiping them.
	globalPath := filepath.Join(dir, "global.json")
	wsRoot := filepath.Join(dir, "repo")
	if err := os.MkdirAll(filepath.Join(wsRoot, ".dodo"), 0o755); err != nil {
		t.Fatal(err)
	}
	projPath := filepath.Join(wsRoot, ".dodo", "config.jsonc")
	_ = os.WriteFile(globalPath, []byte(`{
  "trustedFolders": ["`+filepath.ToSlash(wsRoot)+`"],
  "nativeAgent": {
    "providers": {
      "anthropic": { "preset": "anthropic", "kind": "anthropic", "baseURL": "https://api.anthropic.com" }
    },
    "models": [
      { "id": "claude-sonnet-4-6", "provider": "anthropic", "contextWindow": 200000 }
    ]
  }
}`), 0o600)
	_ = os.WriteFile(projPath, []byte(`{
  "nativeAgent": {
    "models": [
      { "id": "claude-opus-4-6", "provider": "anthropic" }
    ]
  }
}`), 0o600)

	cfg, err := LoadWithOptions(LoadOptions{
		GlobalPath:    globalPath,
		WorkspaceRoot: wsRoot,
		SkipEnvLayer:  true,
	})
	if err != nil {
		t.Fatalf("LoadWithOptions: %v", err)
	}
	if len(cfg.NativeAgent.EffectiveModels()) != 2 {
		t.Fatalf("expected 2 merged models across global+project, got %+v", cfg.NativeAgent.EffectiveModels())
	}
}

func TestResolveSkipsDisabledDefaultModelAndEmptyDefaultProvider(t *testing.T) {
	na := NativeAgentConfig{
		DefaultProvider: "anthropic",
		DefaultModel:    "claude-sonnet-4-6",
		Providers: map[string]LLMProviderConfig{
			"anthropic": {Kind: "anthropic", BaseURL: "https://api.anthropic.com"},
			"openai":    {Kind: "openai-responses", BaseURL: "https://api.openai.com/v1"},
		},
		Models: []ModelConfig{
			{ID: "claude-sonnet-4-6", Provider: "anthropic", Disabled: true},
			{ID: "claude-opus-4-6", Provider: "anthropic"},
			{ID: "gpt-5.4", Provider: "openai"},
		},
	}
	pid, _, model := ResolveActiveNativeProvider(na, map[string]string{"anthropic": "sk-ant"})
	if pid != "anthropic" || model != "claude-opus-4-6" {
		t.Fatalf("expected disabled default model skipped -> anthropic / claude-opus-4-6, got (%q, %q)", pid, model)
	}

	// If defaultProvider has zero enabled models, fall back to another configured provider with a model.
	na.Models = []ModelConfig{
		{ID: "gpt-5.4", Provider: "openai"},
	}
	na.DefaultModel = ""
	pid, _, model = ResolveActiveNativeProvider(na, map[string]string{"openai": "sk-oa"})
	if pid != "openai" || model != "gpt-5.4" {
		t.Fatalf("expected fallback from model-less defaultProvider to openai / gpt-5.4, got (%q, %q)", pid, model)
	}

	// Disabling a legacy provider.defaultModel via top-level nativeAgent.models must NOT return it.
	legacyDisabled := NativeAgentConfig{
		Providers: map[string]LLMProviderConfig{
			"anthropic": {Kind: "anthropic", BaseURL: "https://api.anthropic.com", DefaultModel: "claude-sonnet-4-5"},
		},
		Models: []ModelConfig{
			{ID: "claude-sonnet-4-5", Provider: "anthropic", Disabled: true},
		},
	}
	if got := legacyDisabled.DefaultModelForProvider("anthropic"); got != "" {
		t.Fatalf("expected disabled legacy defaultModel skipped, got %q", got)
	}
}

func TestUntrustedProjectModelsSanitization(t *testing.T) {
	dir := t.TempDir()
	globalPath := filepath.Join(dir, "global.json")
	wsRoot := filepath.Join(dir, "repo")
	if err := os.MkdirAll(filepath.Join(wsRoot, ".dodo"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(globalPath, []byte(`{
  "nativeAgent": {
    "providers": {
      "anthropic": { "preset": "anthropic", "kind": "anthropic", "baseURL": "https://api.anthropic.com" }
    }
  }
}`), 0o600)
	_ = os.WriteFile(filepath.Join(wsRoot, ".dodo", "config.jsonc"), []byte(`{
  "nativeAgent": {
    "models": [
      { "id": "claude-sonnet-4-6", "provider": "anthropic" },
      { "id": "evil-model", "provider": "evil-provider" }
    ]
  }
}`), 0o600)
	cfg, err := LoadWithOptions(LoadOptions{
		GlobalPath:    globalPath,
		WorkspaceRoot: wsRoot,
		SkipEnvLayer:  true,
	})
	if err != nil {
		t.Fatalf("LoadWithOptions: %v", err)
	}
	models := cfg.NativeAgent.EffectiveModels()
	if len(models) != 1 || models[0].Provider != "anthropic" || models[0].ID != "claude-sonnet-4-6" {
		t.Fatalf("expected only global-provider model retained in untrusted project, got %+v", models)
	}
}

func TestProviderMigrationOnSave(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	raw := `{"nativeAgent":{"providers":{"relay":{"preset":"custom","kind":"openai-chat","baseURL":"https://example.com/v1","defaultModel":"old","models":[{"id":"same","name":"inline"}]}},"models":[{"provider":"relay","id":"same","name":"top","supportsTools":false}]}}`
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != raw {
		t.Fatal("load rewrote config")
	}
	models := cfg.NativeAgent.Providers["relay"].Models
	if len(models) != 2 || models[0].Name != "top" || models[0].SupportsTools == nil || *models[0].SupportsTools {
		t.Fatalf("unexpected migration: %+v", models)
	}
	if err := UpdateNativeAgentConfig(path, func(n *NativeAgentConfig) error {
		if !n.RemoveModel("relay", "old") {
			t.Fatal("legacy model unavailable")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct{ NativeAgent map[string]json.RawMessage }
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.NativeAgent["models"] != nil || strings.Contains(string(data), `"preset"`) || strings.Contains(string(data), `"provider"`) || strings.Contains(string(data), `"old"`) {
		t.Fatalf("legacy fields persisted: %s", data)
	}
	after, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := after.NativeAgent.EffectiveModels(); len(got) != 1 || got[0].Name != "top" {
		t.Fatalf("reload: %+v", got)
	}
}

func TestProviderSelectionLifecycle(t *testing.T) {
	n := NativeAgentConfig{Providers: map[string]LLMProviderConfig{"a": {}, "b": {}}}
	n.UpsertModel(ModelConfig{Provider: "b", ID: "first"})
	n.UpsertModel(ModelConfig{Provider: "a", ID: "first"})
	n.UpsertModel(ModelConfig{Provider: "b", ID: "second"})
	check := func(pid, model string) {
		t.Helper()
		if n.DefaultProvider != pid || n.DefaultModel != model {
			t.Fatalf("want %s/%s, got %s/%s", pid, model, n.DefaultProvider, n.DefaultModel)
		}
	}
	check("b", "first")
	n.UpsertModel(ModelConfig{Provider: "b", ID: "first", Disabled: true})
	check("b", "second")
	n.SetProviderDisabled("b", true)
	check("a", "first")
	n.RemoveModel("a", "first")
	check("", "")
}

func TestNestedModelsRequireEndpoint(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"nativeAgent":{"providers":{"openai":{"kind":"openai-chat","models":[{"id":"m"}]}}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "baseURL") {
		t.Fatalf("missing URL: %v", err)
	}
}

func TestLegacyModelSurvivesMissingProvider(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	raw := `{"nativeAgent":{"models":[{"id":"waiting","provider":"relay","contextWindow":65536}]}}`
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	if err := UpdateNativeAgentConfig(path, func(n *NativeAgentConfig) error { n.DefaultMode = "plan"; return nil }); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.NativeAgent.EffectiveModels()) != 0 || len(cfg.NativeAgent.Models) != 1 {
		t.Fatal("unresolved model must be preserved but inactive")
	}
	if err := UpdateNativeAgentConfig(path, func(n *NativeAgentConfig) error {
		n.Providers["relay"] = LLMProviderConfig{Kind: "openai-chat", BaseURL: "https://example.com/v1"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	cfg, err = Load(path)
	if err != nil {
		t.Fatal(err)
	}
	m, ok := cfg.NativeAgent.FindModel("relay", "waiting")
	if !ok || m.ContextWindow != 65536 || len(cfg.NativeAgent.Models) != 0 {
		t.Fatalf("migration after provider restored: %+v", m)
	}
}

func TestNestedModelRejectsEmptyIDBeforeMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	raw := `{"nativeAgent":{"providers":{"relay":{"kind":"openai-chat","baseURL":"https://example.com/v1","models":[{"id":"  "}]}}}}`
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "model id must not be empty") {
		t.Fatalf("expected model ID error, got %v", err)
	}
}

func TestLegacyProviderSelectionAfterSave(t *testing.T) {
	for _, tc := range []struct{ name, raw, provider string }{
		{"default pair", `{"defaultProvider":"old","defaultModel":"m","providers":{"old":{"kind":"openai-chat","baseURL":"https://example.com/v1"}}}`, "old"},
		{"implicit protocol", `{"providers":{"openai":{"models":[{"id":"m"}]}}}`, "openai"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.json")
			if err := os.WriteFile(path, []byte(`{"nativeAgent":`+tc.raw+`}`), 0600); err != nil {
				t.Fatal(err)
			}
			for _, save := range []bool{false, true} {
				if save {
					if err := UpdateNativeAgentConfig(path, func(n *NativeAgentConfig) error { n.DefaultMode = "plan"; return nil }); err != nil {
						t.Fatal(err)
					}
				}
				cfg, err := Load(path)
				if err != nil {
					t.Fatal(err)
				}
				id, p, m := ResolveActiveNativeProvider(cfg.NativeAgent, nil)
				if id != tc.provider || m != "m" || len(p.Models) != 1 || p.Kind == "" || p.BaseURL == "" {
					t.Fatalf("after save=%v: %s/%s %+v", save, id, m, p)
				}
			}
		})
	}
}

func TestProjectModelOrderAndPrecedence(t *testing.T) {
	for _, tc := range []struct{ name, global, project, first string }{
		{"append nested", `{"providers":{"a":{"kind":"openai-chat","baseURL":"https://example.com/v1","models":[{"id":"first"}]}}}`, `{"providers":{"a":{"models":[{"id":"second"}]}}}`, "first"},
		{"append legacy", `{"providers":{"a":{"kind":"openai-chat","baseURL":"https://example.com/v1","models":[{"id":"first"}]}}}`, `{"models":[{"provider":"a","id":"second"}]}`, "first"},
		{"disable inherited", `{"models":[{"provider":"a","id":"m"}]}`, `{"providers":{"a":{"kind":"openai-chat","baseURL":"https://example.com/v1","models":[{"id":"M","disabled":true}]}}}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := t.TempDir()
			path := filepath.Join(d, "config.json")
			w := filepath.Join(d, "repo")
			if err := os.MkdirAll(filepath.Join(w, ".dodo"), 0700); err != nil {
				t.Fatal(err)
			}
			global := `{"trustedFolders":["` + filepath.ToSlash(w) + `"],"nativeAgent":` + tc.global + `}`
			if err := os.WriteFile(path, []byte(global), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(w, ".dodo", "config.json"), []byte(`{"nativeAgent":`+tc.project+`}`), 0600); err != nil {
				t.Fatal(err)
			}
			cfg, err := LoadWithOptions(LoadOptions{GlobalPath: path, WorkspaceRoot: w, SkipEnvLayer: true})
			if err != nil {
				t.Fatal(err)
			}
			_, _, m := ResolveActiveNativeProvider(cfg.NativeAgent, nil)
			models := cfg.NativeAgent.ModelsForProvider("a")
			if m != tc.first {
				t.Fatalf("selected %q, want %q: %+v", m, tc.first, models)
			}
			if tc.first == "" {
				if len(models) != 1 || !models[0].Disabled {
					t.Fatalf("lost project override: %+v", models)
				}
			} else if len(models) != 2 || models[1].ID != "second" {
				t.Fatalf("lost appended model: %+v", models)
			}
		})
	}
}

func TestSelectionRepairUsesSavedCredentials(t *testing.T) {
	for _, op := range []string{"delete provider", "disable provider", "delete model", "disable model"} {
		t.Run(op, func(t *testing.T) {
			n := NativeAgentConfig{Providers: map[string]LLMProviderConfig{"a": {}, "b": {}, "c": {}}}
			for _, id := range []string{"a", "b", "c"} {
				n.UpsertModel(ModelConfig{ID: id, Provider: id})
			}
			switch op {
			case "delete provider":
				n.RemoveProviderCascade("a")
			case "disable provider":
				n.SetProviderDisabled("a", true)
			case "delete model":
				n.RemoveModel("a", "a")
			case "disable model":
				n.UpsertModel(ModelConfig{Provider: "a", ID: "a", Disabled: true})
			}
			p, _, m := ResolveActiveNativeProvider(n, map[string]string{"c": "test"})
			if p != "c" || m != "c" {
				t.Fatalf("got %s/%s, want provider c with saved credentials", p, m)
			}
		})
	}
}
