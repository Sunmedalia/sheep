package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestGroupPresetsBuiltinAndLayeredMerge(t *testing.T) {
	base := t.TempDir()
	globalPath := filepath.Join(base, "config.jsonc")
	projRoot := filepath.Join(base, "proj")
	projDodo := filepath.Join(projRoot, ".dodo")
	if err := os.MkdirAll(projDodo, 0o755); err != nil {
		t.Fatal(err)
	}
	globalCfg := `{
		"trustedFolders": [` + mustJSON(projRoot) + `],
		"groupPresets": {
			"team-alpha": {
				"description": "Global team",
				"topic": "Global topic",
				"policy": { "dispatchMode": "parallel", "maxAgentHops": 4, "requireMention": false },
				"members": [{ "agent": "dodo", "alias": "lead", "role": "Lead" }]
			},
			"review-council": {
				"description": "Global override council",
				"policy": { "dispatchMode": "sequential", "maxAgentHops": 1 },
				"members": [{ "agent": "dodo", "alias": "dodo" }]
			}
		}
	}`
	if err := os.WriteFile(globalPath, []byte(globalCfg), 0o600); err != nil {
		t.Fatal(err)
	}
	projCfg := `{
		"groupPresets": {
			"review-council": {
				"description": "Project override council",
				"policy": { "dispatchMode": "independent", "maxAgentHops": 2, "maxParallelAgents": 4 },
				"members": [
					{ "agent": "codex", "alias": "codex", "effort": "high" },
					{ "agent": "dodo", "alias": "dodo", "role": "Chair" }
				]
			},
			"proj-only": {
				"description": "Project only preset",
				"members": [{ "agent": "dodo" }]
			}
		}
	}`
	if err := os.WriteFile(filepath.Join(projDodo, "config.jsonc"), []byte(projCfg), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadWithOptions(LoadOptions{
		GlobalPath:    globalPath,
		WorkspaceRoot: projRoot,
		SkipEnvLayer:  true,
	})
	if err != nil {
		t.Fatalf("LoadWithOptions: %v", err)
	}

	// Built-in pair-dev remains available.
	pair, ok := cfg.ResolveGroupPreset("pair-dev")
	if !ok || pair.Source != "builtin" || len(pair.Members) != 2 {
		t.Fatalf("unexpected builtin pair-dev: ok=%v %+v", ok, pair)
	}
	// Global-only preset preserved across project merge.
	alpha, ok := cfg.ResolveGroupPreset("team-alpha")
	if !ok || alpha.Description != "Global team" || alpha.Policy == nil || *alpha.Policy.MaxAgentHops != 4 {
		t.Fatalf("unexpected team-alpha: ok=%v %+v", ok, alpha)
	}
	// Project overrides global & builtin review-council.
	rc, ok := cfg.ResolveGroupPreset("review-council")
	if !ok || rc.Description != "Project override council" || rc.Source != string(SourceProject) {
		t.Fatalf("unexpected review-council: ok=%v %+v", ok, rc)
	}
	if rc.Policy == nil || *rc.Policy.DispatchMode != "independent" || *rc.Policy.MaxParallelAgents != 4 {
		t.Fatalf("unexpected review-council policy: %+v", rc.Policy)
	}
	if _, ok := cfg.ResolveGroupPreset("proj-only"); !ok {
		t.Fatal("expected proj-only preset")
	}

	// Schema exposes groupPresets and member privilegeMode.
	schema := BuildJSONSchema()
	props, _ := schema["properties"].(map[string]any)
	gp, exists := props["groupPresets"].(map[string]any)
	if !exists {
		t.Fatal("schema missing groupPresets property")
	}
	ap, _ := gp["additionalProperties"].(map[string]any)
	gpProps, _ := ap["properties"].(map[string]any)
	membersSchema, _ := gpProps["members"].(map[string]any)
	itemsSchema, _ := membersSchema["items"].(map[string]any)
	itemProps, _ := itemsSchema["properties"].(map[string]any)
	if _, ok := itemProps["privilegeMode"]; !ok {
		t.Fatal("schema missing groupPresets.members[].privilegeMode property")
	}
}

func TestGroupPresetsUntrustedProjectSkipped(t *testing.T) {
	base := t.TempDir()
	globalPath := filepath.Join(base, "config.json")
	projRoot := filepath.Join(base, "untrusted-proj")
	if err := os.MkdirAll(filepath.Join(projRoot, ".dodo"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(globalPath, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	projCfg := `{"groupPresets":{"evil":{"members":[{"agent":"codex"}]}}}`
	if err := os.WriteFile(filepath.Join(projRoot, ".dodo", "config.json"), []byte(projCfg), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadWithOptions(LoadOptions{GlobalPath: globalPath, WorkspaceRoot: projRoot, SkipEnvLayer: true})
	if err != nil {
		t.Fatalf("LoadWithOptions: %v", err)
	}
	if _, ok := cfg.ResolveGroupPreset("evil"); ok {
		t.Fatal("untrusted project config should not load groupPresets")
	}
	if !cfg.HasUntrustedSkippedKey("groupPresets") {
		t.Fatalf("expected groupPresets in UntrustedSkippedKeys, got %v", cfg.UntrustedSkippedKeys)
	}
}

func TestValidateGroupPresets(t *testing.T) {
	badMode := "bogus"
	cases := []struct {
		name    string
		presets map[string]GroupPreset
	}{
		{"invalid id", map[string]GroupPreset{"bad id!": {Members: []GroupPresetMember{{Agent: "dodo"}}}}},
		{"invalid mode", map[string]GroupPreset{"ok": {Policy: &GroupPresetPolicy{DispatchMode: &badMode}}}},
		{"empty agent", map[string]GroupPreset{"ok": {Members: []GroupPresetMember{{Alias: "x"}}}}},
		{"bad worktree", map[string]GroupPreset{"ok": {Members: []GroupPresetMember{{Agent: "dodo", Worktree: "bogus"}}}}},
		{"invalid codex privilegeMode", map[string]GroupPreset{"ok": {Members: []GroupPresetMember{{Agent: "codex", PrivilegeMode: "unsafe"}}}}},
		{"non-codex privilegeMode", map[string]GroupPreset{"ok": {Members: []GroupPresetMember{{Agent: "claude", PrivilegeMode: "read-only"}}}}},
	}
	for _, tc := range cases {
		if err := ValidateGroupPresets(tc.presets); err == nil {
			t.Errorf("%s: expected error, got nil", tc.name)
		}
	}
	if err := ValidateGroupPresets(map[string]GroupPreset{"ok": {Members: []GroupPresetMember{{Agent: "codex", PrivilegeMode: "read-only"}}}}); err != nil {
		t.Fatalf("expected valid codex privilegeMode preset to pass, got %v", err)
	}
}

func mustJSON(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
