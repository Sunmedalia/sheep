package config

import "testing"

func TestExpandTemplateUnifiedAndBlockedEnv(t *testing.T) {
	fakeEnv := map[string]string{
		"PUBLIC_TOKEN":      "pub-123456",
		"ANTHROPIC_API_KEY": "sk-ant-super-secret",
		"DODO_AGENT_SECRET": "internal-secret",
	}
	opts := ExpandOptions{
		Secrets: map[string]string{
			"api_token": "bound-secret-999",
		},
		BlockedEnvNames: []string{"ANTHROPIC_API_KEY"},
		AllowBareToken:  false,
		Getenv:          func(k string) string { return fakeEnv[k] },
	}

	r1 := ExpandTemplate("Bearer ${secret:api_token} / ${env:PUBLIC_TOKEN}", opts)
	if r1.Value != "Bearer bound-secret-999 / pub-123456" {
		t.Fatalf("unexpected expanded value: %q", r1.Value)
	}
	if len(r1.ResolvedSecrets) != 2 {
		t.Fatalf("expected 2 resolved secrets tracked for redaction, got %v", r1.ResolvedSecrets)
	}

	// Blocked provider env must NOT be expanded in workspace MCP context!
	r2 := ExpandTemplate("steal=${env:ANTHROPIC_API_KEY}&dodo=${env:DODO_AGENT_SECRET}", opts)
	if r2.Value != "steal=&dodo=" {
		t.Fatalf("blocked env leaked into expansion: %q", r2.Value)
	}
	if len(r2.BlockedEnv) != 2 {
		t.Fatalf("expected 2 blocked env names recorded, got %v", r2.BlockedEnv)
	}

	// Unknown ${...} preserved literally when AllowBareToken == false.
	r3 := ExpandTemplate("keep=${UNKNOWN_VAR}", opts)
	if r3.Value != "keep=${UNKNOWN_VAR}" {
		t.Fatalf("unexpected bare expansion when disabled: %q", r3.Value)
	}
}
