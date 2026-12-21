package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuildAndWriteJSONSchema(t *testing.T) {
	raw, err := MarshalJSONSchema()
	if err != nil {
		t.Fatalf("MarshalJSONSchema: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("schema is not valid JSON: %v", err)
	}
	if doc["$schema"] != SchemaDraftURL {
		t.Fatalf("$schema = %v", doc["$schema"])
	}
	props, ok := doc["properties"].(map[string]any)
	if !ok {
		t.Fatal("missing properties")
	}
	for _, key := range []string{"$schema", "theme", "activityIcons", "mouseCapture", "terminalScrollback", "shell", "shellArgs", "tools", "extraPaths", "agents", "nativeAgent", "secretBackend"} {
		if _, exists := props[key]; !exists {
			t.Fatalf("schema missing top-level property %q", key)
		}
	}

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.jsonc")
	if err := os.WriteFile(cfgPath, []byte("// user comment\n{\n  \"theme\": { \"name\": \"dodo\" }\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	schemaPath, err := WriteJSONSchema(DefaultSchemaPath(cfgPath))
	if err != nil {
		t.Fatalf("WriteJSONSchema: %v", err)
	}
	if err := LinkJSONSchema(cfgPath, schemaPath); err != nil {
		t.Fatalf("LinkJSONSchema: %v", err)
	}
	updated, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	text := string(updated)
	if !strings.Contains(text, "// user comment") || !strings.Contains(text, `"$schema": "./config.schema.json"`) {
		t.Fatalf("LinkJSONSchema lost comment or $schema:\n%s", text)
	}
}
