package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

func TestConcurrentSaveAgentSecretsAndMCPSecretsNoWipe(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	entry := DiscoveredMCPServer{
		ID:     "docs",
		Source: "global",
		Config: MCPServerConfig{Transport: "http", URL: "https://mcp.example.com"},
	}
	mcpMap := SetBoundMCPSecret(nil, entry, "Authorization", "Bearer tok-1")
	if err := SaveAllAgentSecrets(cfgPath, AgentSecretsBundle{
		Providers:  map[string]string{"openai": "sk-init"},
		MCPSecrets: mcpMap,
	}); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			if err := SaveAgentSecrets(cfgPath, map[string]string{"openai": "sk-updated", "anthropic": "sk-ant"}); err != nil {
				t.Errorf("SaveAgentSecrets: %v", err)
			}
		}()
		go func() {
			defer wg.Done()
			next := SetBoundMCPSecret(nil, entry, "Authorization", "Bearer tok-updated")
			if err := SaveAgentMCPSecrets(cfgPath, next); err != nil {
				t.Errorf("SaveAgentMCPSecrets: %v", err)
			}
		}()
	}
	wg.Wait()

	bundle, err := LoadAllAgentSecrets(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if bundle.Providers["openai"] != "sk-updated" || bundle.Providers["anthropic"] != "sk-ant" {
		t.Fatalf("provider secrets lost during concurrent save: %+v", bundle.Providers)
	}
	resolved, rebind := ResolveBoundMCPSecrets(entry, bundle.MCPSecrets)
	if rebind || resolved["Authorization"] != "Bearer tok-updated" {
		t.Fatalf("MCP secrets lost during concurrent save: resolved=%v rebind=%v", resolved, rebind)
	}
}

func TestSecretsEmptyPathRejectedAndPermissionAudit(t *testing.T) {
	if err := SaveAllAgentSecrets("", AgentSecretsBundle{}); err == nil {
		t.Fatal("expected empty configPath rejected")
	}
	if err := SaveAgentSecrets("", map[string]string{"openai": "sk-1"}); err == nil {
		t.Fatal("expected empty configPath rejected")
	}
	if err := SaveAgentMCPSecrets("", nil); err == nil {
		t.Fatal("expected empty configPath rejected")
	}

	if runtime.GOOS == "windows" {
		return
	}
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	if err := SaveAgentSecrets(cfgPath, map[string]string{"openai": "sk-perm-test"}); err != nil {
		t.Fatal(err)
	}
	secPath := AgentSecretsPath(cfgPath)
	if err := os.Chmod(secPath, 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	foundWarn := false
	for _, w := range cfg.LoadWarnings {
		if strings.Contains(w, "insecure permissions 0644") {
			foundWarn = true
		}
	}
	if !foundWarn {
		t.Fatalf("expected 0600 permission warning on 0644 secrets file, got warnings=%v", cfg.LoadWarnings)
	}
	if err := FixAgentSecretsPermissions(cfgPath); err != nil {
		t.Fatal(err)
	}
	if warn, bad := CheckAgentSecretsPermissions(cfgPath); bad {
		t.Fatalf("expected warning cleared after FixAgentSecretsPermissions, got: %s", warn)
	}
}

type memMockKeychainStore struct {
	bundle AgentSecretsBundle
}

func (m *memMockKeychainStore) BackendName() string { return "mock-keychain" }
func (m *memMockKeychainStore) Load() (AgentSecretsBundle, []string, error) {
	return AgentSecretsBundle{
		Providers:  cloneStrMap(m.bundle.Providers),
		MCPSecrets: CloneAgentMCPSecrets(m.bundle.MCPSecrets),
	}, nil, nil
}
func (m *memMockKeychainStore) SaveProviders(p map[string]string) error {
	m.bundle.Providers = cloneStrMap(p)
	return nil
}
func (m *memMockKeychainStore) SaveMCPSecrets(s map[string]BoundMCPSecret) error {
	m.bundle.MCPSecrets = CloneAgentMCPSecrets(s)
	return nil
}
func (m *memMockKeychainStore) SaveAll(b AgentSecretsBundle) error {
	m.bundle = AgentSecretsBundle{
		Providers:  cloneStrMap(b.Providers),
		MCPSecrets: CloneAgentMCPSecrets(b.MCPSecrets),
	}
	return nil
}

func TestMigrateSecretStoreRoundTrip(t *testing.T) {
	dir := t.TempDir()
	srcPath := filepath.Join(dir, "src.json")
	src := &FileSecretStore{ConfigPath: srcPath}
	dst := &memMockKeychainStore{}

	entry := DiscoveredMCPServer{
		ID:     "srv",
		Source: "global",
		Config: MCPServerConfig{Transport: "http", URL: "https://example.com/mcp"},
	}
	if err := src.SaveAll(AgentSecretsBundle{
		Providers:  map[string]string{"openai": "sk-mig"},
		MCPSecrets: SetBoundMCPSecret(nil, entry, "token", "abc12345"),
	}); err != nil {
		t.Fatal(err)
	}

	// Refuses self-migration between identical backends so degraded fallback cannot wipe secrets!
	if _, _, err := MigrateSecretStore(src, &FileSecretStore{ConfigPath: srcPath}); err == nil {
		t.Fatal("expected MigrateSecretStore to refuse identical file->file backend migration")
	}
	stillIntact, _, err := src.Load()
	if err != nil || stillIntact.Providers["openai"] != "sk-mig" || len(stillIntact.MCPSecrets) != 1 {
		t.Fatalf("refused self-migration must preserve source secrets: %+v err=%v", stillIntact, err)
	}

	np, nm, err := MigrateSecretStore(src, dst)
	if err != nil || np != 1 || nm != 1 {
		t.Fatalf("MigrateSecretStore = (%d, %d, %v)", np, nm, err)
	}
	gotDst, _, err := dst.Load()
	if err != nil || gotDst.Providers["openai"] != "sk-mig" || len(gotDst.MCPSecrets) != 1 {
		t.Fatalf("dst load mismatch: %+v err=%v", gotDst, err)
	}
	gotSrc, _, err := src.Load()
	if err != nil || len(gotSrc.Providers) != 0 || len(gotSrc.MCPSecrets) != 0 {
		t.Fatalf("src should be cleared after verified migration: %+v err=%v", gotSrc, err)
	}
}

func TestSaveAgentSecretsMigratesLegacyJSONSidecarToJSONCWithoutWipingMCP(t *testing.T) {
	dir := t.TempDir()
	legacyCfg := filepath.Join(dir, "config.json")
	jsoncCfg := filepath.Join(dir, "config.jsonc")

	entry := DiscoveredMCPServer{
		ID:     "docs",
		Source: "global",
		Config: MCPServerConfig{Transport: "http", URL: "https://docs.example.test/mcp"},
	}
	if err := SaveAllAgentSecrets(legacyCfg, AgentSecretsBundle{
		Providers:  map[string]string{"openai": "sk-old"},
		MCPSecrets: SetBoundMCPSecret(nil, entry, "TOKEN", "mcp-secret-keep"),
	}); err != nil {
		t.Fatal(err)
	}

	// First provider save targeting config.jsonc must seed mcpSecrets from config.json.agent-secrets.json.
	if err := SaveAgentSecrets(jsoncCfg, map[string]string{"openai": "sk-new", "anthropic": "sk-ant"}); err != nil {
		t.Fatalf("SaveAgentSecrets on jsonc: %v", err)
	}
	got, err := LoadAllAgentSecrets(jsoncCfg)
	if err != nil {
		t.Fatalf("LoadAllAgentSecrets: %v", err)
	}
	if got.Providers["openai"] != "sk-new" || got.Providers["anthropic"] != "sk-ant" {
		t.Fatalf("unexpected providers after migration: %+v", got.Providers)
	}
	mcpSec, rebind := ResolveBoundMCPSecrets(entry, got.MCPSecrets)
	if rebind || mcpSec["TOKEN"] != "mcp-secret-keep" {
		t.Fatalf("legacy mcpSecrets lost on first jsonc provider save: got=%+v rebind=%v", mcpSec, rebind)
	}
}

type corruptReadbackStore struct {
	bundle AgentSecretsBundle
}

func (c *corruptReadbackStore) BackendName() string { return "corrupt-mock" }
func (c *corruptReadbackStore) Load() (AgentSecretsBundle, []string, error) {
	// Return same map length but corrupted value!
	return AgentSecretsBundle{Providers: map[string]string{"openai": "sk-CORRUPTED"}}, nil, nil
}
func (c *corruptReadbackStore) SaveProviders(map[string]string) error          { return nil }
func (c *corruptReadbackStore) SaveMCPSecrets(map[string]BoundMCPSecret) error { return nil }
func (c *corruptReadbackStore) SaveAll(b AgentSecretsBundle) error             { c.bundle = b; return nil }

func TestMigrateSecretStoreRejectsValueMismatchSameLength(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	src := &FileSecretStore{ConfigPath: cfgPath}
	if err := src.SaveAll(AgentSecretsBundle{Providers: map[string]string{"openai": "sk-real-value"}}); err != nil {
		t.Fatal(err)
	}
	dst := &corruptReadbackStore{}
	if _, _, err := MigrateSecretStore(src, dst); err == nil {
		t.Fatal("expected MigrateSecretStore to fail when readback value differs despite identical map length")
	}
	// Source MUST NOT be cleared when verification fails!
	stillThere, _, err := src.Load()
	if err != nil || stillThere.Providers["openai"] != "sk-real-value" {
		t.Fatalf("source was unexpectedly modified after failed migration: %+v err=%v", stillThere, err)
	}
}
