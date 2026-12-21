package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dodo/internal/config"
)

func TestConfigCLISchemaValidateEffectiveAndMCPSecret(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.jsonc")
	wsRoot := filepath.Join(dir, "ws")
	if err := os.MkdirAll(wsRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	initial := `{
  // Global config
  "theme": { "name": "nord" },
  "nativeAgent": {
    "mcpServers": {
      "docs": { "transport": "http", "url": "https://docs.example.com/mcp" }
    }
  }
}`
	if err := os.WriteFile(cfgPath, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}

	run := func(stdin string, args ...string) (int, string, error) {
		var out, errBuf bytes.Buffer
		code, err := runConfigCLIWithEnv(args, configCLIEnv{
			Stdin:  strings.NewReader(stdin),
			Stdout: &out,
			Stderr: &errBuf,
			CWD:    wsRoot,
		})
		return code, out.String(), err
	}

	// schema --write --link
	code, out, err := run("", "schema", "--config", cfgPath, "--write", "--link")
	if err != nil || code != 0 || !strings.Contains(out, "config.schema.json") {
		t.Fatalf("schema write failed: code=%d err=%v out=%s", code, err, out)
	}

	// validate --json
	code, out, err = run("", "validate", "--config", cfgPath, "--workspace", wsRoot, "--json")
	if err != nil || code != 0 {
		t.Fatalf("validate failed: code=%d err=%v out=%s", code, err, out)
	}
	var valRes struct {
		Valid bool `json:"valid"`
	}
	if err := json.Unmarshal([]byte(out), &valRes); err != nil || !valRes.Valid {
		t.Fatalf("unexpected validate json: %s", out)
	}

	// mcp-secret set (via stdin) -> list -> rebind -> delete
	code, out, err = run("Bearer super-secret-tok\n", "mcp-secret", "set", "docs", "Authorization", "--config", cfgPath)
	if err != nil || code != 0 {
		t.Fatalf("mcp-secret set failed: code=%d err=%v out=%s", code, err, out)
	}
	code, out, err = run("", "mcp-secret", "list", "--config", cfgPath, "--json")
	if err != nil || code != 0 || !strings.Contains(out, `"docs"`) || !strings.Contains(out, `"Authorization"`) {
		t.Fatalf("mcp-secret list failed: code=%d err=%v out=%s", code, err, out)
	}

	// Update server URL so target hash changes, verify rebind works!
	if err := config.UpdateNativeAgentConfig(cfgPath, func(na *config.NativeAgentConfig) error {
		s := na.MCPServers["docs"]
		s.URL = "https://docs-v2.example.com/mcp"
		na.MCPServers["docs"] = s
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	code, out, err = run("", "mcp-secret", "rebind", "docs", "--config", cfgPath)
	if err != nil || code != 0 || !strings.Contains(out, "Rebound 1 secret") {
		t.Fatalf("mcp-secret rebind failed: code=%d err=%v out=%s", code, err, out)
	}
	loaded, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	entry := config.DiscoveredMCPServer{ID: "docs", Source: "global", Config: loaded.NativeAgent.MCPServers["docs"]}
	sec, rebind := config.ResolveBoundMCPSecrets(entry, loaded.AgentMCPSecrets)
	if rebind || sec["Authorization"] != "Bearer super-secret-tok" {
		t.Fatalf("rebound secret mismatch: sec=%v rebind=%v", sec, rebind)
	}
}
