package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStripJSONCCommentsTrailingCommasAndBOM(t *testing.T) {
	input := "\xEF\xBB\xBF{\n" +
		"  // line comment with \"quotes\" and // nested\n" +
		"  \"url\": \"https://example.com/*keep*/\",\n" +
		"  /* block\n" +
		"     comment */\n" +
		"  \"items\": [\n" +
		"    1,\n" +
		"    2,\n" +
		"  ],\n" +
		"}\n"
	stripped := StripJSONC([]byte(input))
	if !json.Valid(stripped) {
		t.Fatalf("StripJSONC produced invalid JSON:\n%s", string(stripped))
	}
	var got struct {
		URL   string `json:"url"`
		Items []int  `json:"items"`
	}
	if err := UnmarshalJSONC("config.jsonc", []byte(input), &got); err != nil {
		t.Fatalf("UnmarshalJSONC failed: %v", err)
	}
	if got.URL != "https://example.com/*keep*/" || len(got.Items) != 2 {
		t.Fatalf("unexpected decoded payload: %+v", got)
	}
	if !HasJSONCFeatures([]byte(input)) {
		t.Fatal("expected HasJSONCFeatures=true")
	}
	if HasJSONCFeatures([]byte(`{"url": "https://example.com/*ok*/"}`)) {
		t.Fatal("expected HasJSONCFeatures=false for plain JSON with // inside string")
	}
}

func TestFormatJSONErrorPreservesLineAndCol(t *testing.T) {
	input := "{\n  // comment line 2\n  \"a\": 1,\n  \"b\": nope\n}\n"
	var out map[string]any
	err := UnmarshalJSONC("/tmp/my/config.jsonc", []byte(input), &out)
	if err == nil {
		t.Fatal("expected syntax error")
	}
	if !strings.Contains(err.Error(), "config.jsonc:4:") {
		t.Fatalf("expected line 4 in error, got: %v", err)
	}
}

func TestPatchJSONCPreservesCommentsAcrossReplaceInsertDelete(t *testing.T) {
	orig := `{
  // Top comment
  "theme": {
    "name": "dodo", // inline theme note
    "background": "#000000", /* dark bg override */
    "customMeta": true
  },
  /* multi-line
     shell comment */
  "shell": "/bin/zsh" // preferred shell
}
`
	patched, err := PatchJSONC([]byte(orig), []JSONCPatch{
		{Path: []string{"theme", "name"}, Value: "github-light"},
		{Path: []string{"theme", "background"}, Delete: true},
		{Path: []string{"terminalScrollback"}, Value: 25000},
	})
	if err != nil {
		t.Fatalf("PatchJSONC failed: %v", err)
	}
	text := string(patched)
	for _, want := range []string{
		"// Top comment",
		"// inline theme note",
		"/* multi-line",
		"// preferred shell",
		`"name": "github-light"`,
		`"customMeta": true`,
		`"terminalScrollback": 25000`,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("expected %q preserved in patched output:\n%s", want, text)
		}
	}
	if strings.Contains(text, `"background"`) {
		t.Fatalf("expected background deleted:\n%s", text)
	}
	var parsed map[string]any
	if err := UnmarshalJSONC("config.jsonc", patched, &parsed); err != nil {
		t.Fatalf("patched JSONC failed parse: %v\n%s", err, text)
	}
}

func TestPatchJSONCDeleteLastMemberRemovesLeadingComma(t *testing.T) {
	orig := "{\n  \"a\": 1,\n  \"b\": 2\n}\n"
	patched, err := PatchJSONC([]byte(orig), []JSONCPatch{
		{Path: []string{"b"}, Delete: true},
	})
	if err != nil {
		t.Fatalf("PatchJSONC delete failed: %v", err)
	}
	if !json.Valid(patched) {
		t.Fatalf("expected strict valid JSON after deleting last member, got:\n%s", string(patched))
	}
	if strings.Contains(string(patched), `"b"`) {
		t.Fatalf("b was not deleted: %s", string(patched))
	}
}

func TestPatchJSONCHandlesEmptyAndNestedCreation(t *testing.T) {
	patched, err := PatchJSONC([]byte(""), []JSONCPatch{
		{Path: []string{"nativeAgent", "maxStepsPerTurn"}, Value: 40},
	})
	if err != nil {
		t.Fatalf("PatchJSONC on empty failed: %v", err)
	}
	var got struct {
		NativeAgent struct {
			MaxStepsPerTurn int `json:"maxStepsPerTurn"`
		} `json:"nativeAgent"`
	}
	if err := UnmarshalJSONC("config.jsonc", patched, &got); err != nil {
		t.Fatal(err)
	}
	if got.NativeAgent.MaxStepsPerTurn != 40 {
		t.Fatalf("maxStepsPerTurn = %d, want 40", got.NativeAgent.MaxStepsPerTurn)
	}
}

func TestPatchJSONCSingleLineObjectWithTrailingComma(t *testing.T) {
	patched, err := PatchJSONC([]byte(`{"a": 1,}`), []JSONCPatch{
		{Path: []string{"b"}, Value: 2},
	})
	if err != nil {
		t.Fatalf("PatchJSONC failed: %v", err)
	}
	var m map[string]int
	if err := UnmarshalJSONC("single.jsonc", patched, &m); err != nil {
		t.Fatalf("patched single-line JSONC invalid: %v\noutput: %s", err, string(patched))
	}
	if m["a"] != 1 || m["b"] != 2 {
		t.Fatalf("unexpected decoded map: %+v (raw=%s)", m, string(patched))
	}
}

func TestUpdateNativeAgentConfigPreservesNestedJSONCComments(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.jsonc")
	orig := `{
  // Top-level comment
  "nativeAgent": {
    // Keep this inner comment!
    "defaultModel": "claude-sonnet-4-6",
    "maxStepsPerTurn": 25 // trailing comment
  }
}
`
	if err := os.WriteFile(cfgPath, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := UpdateNativeAgentConfig(cfgPath, func(na *NativeAgentConfig) error {
		na.MaxStepsPerTurn = 60
		return nil
	}); err != nil {
		t.Fatalf("UpdateNativeAgentConfig: %v", err)
	}
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if !strings.Contains(text, "// Keep this inner comment!") {
		t.Fatalf("nested comment inside nativeAgent was lost:\n%s", text)
	}
	if !strings.Contains(text, "// Top-level comment") {
		t.Fatalf("top-level comment was lost:\n%s", text)
	}
	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load after UpdateNativeAgentConfig: %v", err)
	}
	if cfg.NativeAgent.MaxStepsPerTurn != 60 || cfg.NativeAgent.DefaultModel != "claude-sonnet-4-6" {
		t.Fatalf("unexpected reloaded values: steps=%d model=%q", cfg.NativeAgent.MaxStepsPerTurn, cfg.NativeAgent.DefaultModel)
	}
}
