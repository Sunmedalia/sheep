package config

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"time"

	"dodo/internal/filelock"
)

const keychainCommandTimeout = 8 * time.Second

func acquireKeychainFileLock(configPath string) (func(), error) {
	p := strings.TrimSpace(configPath)
	if p == "" {
		return func() {}, nil
	}
	return filelock.Acquire(AgentSecretsPath(p) + ".keychain")
}

func normalizeSecretBundleForCompare(b AgentSecretsBundle) AgentSecretsBundle {
	out := AgentSecretsBundle{}
	if len(b.Providers) > 0 {
		if cp, err := cleanProviderSecrets(b.Providers); err == nil && len(cp) > 0 {
			out.Providers = cp
		}
	}
	if len(b.MCPSecrets) > 0 {
		if cm, err := cleanBoundMCPSecrets(b.MCPSecrets); err == nil && len(cm) > 0 {
			out.MCPSecrets = cm
		}
	}
	return out
}

func secretBundlesEqual(a, b AgentSecretsBundle) bool {
	return reflect.DeepEqual(normalizeSecretBundleForCompare(a), normalizeSecretBundleForCompare(b))
}

// SecretStore abstracts persistence of provider API keys and target-bound MCP secrets.
type SecretStore interface {
	BackendName() string
	Load() (bundle AgentSecretsBundle, warnings []string, err error)
	SaveProviders(providers map[string]string) error
	SaveMCPSecrets(mcpSecrets map[string]BoundMCPSecret) error
	SaveAll(bundle AgentSecretsBundle) error
}

// OpenSecretStore returns the configured SecretStore for configPath.
// Supported backends: "" / "file" (0600 sidecar, default) and "keychain" (OS native).
// If "keychain" is requested on an unavailable platform, returns FileSecretStore plus a warning.
func OpenSecretStore(configPath, backend string) (SecretStore, []string) {
	norm := strings.ToLower(strings.TrimSpace(backend))
	if norm == "keychain" {
		ks, err := newKeychainSecretStore(configPath)
		if err == nil {
			return ks, nil
		}
		return &FileSecretStore{ConfigPath: configPath}, []string{
			fmt.Sprintf("keychain secret backend unavailable (%v); falling back to 0600 file sidecar", err),
		}
	}
	return &FileSecretStore{ConfigPath: configPath}, nil
}

// KeychainAvailable reports whether the platform-native CLI keychain backend is usable.
func KeychainAvailable() (bool, string) {
	return checkKeychainAvailable()
}

// MigrateSecretStore copies all secrets from src to dst, verifies readback
// equality, and clears src only after verification succeeds. Refuses migrating
// between identical backend names so a degraded fallback cannot self-wipe.
func MigrateSecretStore(src, dst SecretStore) (int, int, error) {
	if src == nil || dst == nil {
		return 0, 0, fmt.Errorf("source and destination secret stores are required")
	}
	if strings.EqualFold(strings.TrimSpace(src.BackendName()), strings.TrimSpace(dst.BackendName())) {
		return 0, 0, fmt.Errorf("cannot migrate secrets between identical %q backends (refusing self-clear)", src.BackendName())
	}
	bundle, _, err := src.Load()
	if err != nil {
		return 0, 0, fmt.Errorf("load from %s: %w", src.BackendName(), err)
	}
	if err := dst.SaveAll(bundle); err != nil {
		return 0, 0, fmt.Errorf("save to %s: %w", dst.BackendName(), err)
	}
	verify, _, err := dst.Load()
	if err != nil {
		return 0, 0, fmt.Errorf("verify readback from %s: %w", dst.BackendName(), err)
	}
	if !secretBundlesEqual(bundle, verify) {
		return 0, 0, fmt.Errorf("migration verification mismatch between %s and %s (wrote %d providers, %d mcp; read %d providers, %d mcp)",
			src.BackendName(), dst.BackendName(), len(bundle.Providers), len(bundle.MCPSecrets), len(verify.Providers), len(verify.MCPSecrets))
	}
	if err := src.SaveAll(AgentSecretsBundle{}); err != nil {
		return len(bundle.Providers), len(bundle.MCPSecrets), fmt.Errorf("migrated to %s, but failed clearing %s: %w", dst.BackendName(), src.BackendName(), err)
	}
	return len(bundle.Providers), len(bundle.MCPSecrets), nil
}

func loadSecretsForConfig(configPath, backend string) (AgentSecretsBundle, []string, error) {
	store, openWarns := OpenSecretStore(configPath, backend)
	bundle, loadWarns, err := store.Load()
	warns := append(openWarns, loadWarns...)
	return bundle, warns, err
}

// FileSecretStore stores secrets in the owner-only 0600 sidecar file.
type FileSecretStore struct {
	ConfigPath string
}

func (f *FileSecretStore) BackendName() string { return "file" }

func (f *FileSecretStore) Load() (AgentSecretsBundle, []string, error) {
	return loadAllAgentSecretsWithWarnings(f.ConfigPath)
}

func (f *FileSecretStore) SaveProviders(providers map[string]string) error {
	return SaveAgentSecrets(f.ConfigPath, providers)
}

func (f *FileSecretStore) SaveMCPSecrets(mcpSecrets map[string]BoundMCPSecret) error {
	return SaveAgentMCPSecrets(f.ConfigPath, mcpSecrets)
}

func (f *FileSecretStore) SaveAll(bundle AgentSecretsBundle) error {
	return SaveAllAgentSecrets(f.ConfigPath, bundle)
}

// ResolveReadableAgentSecretsPath returns the existing secrets file path for
// configPath, falling back from config.jsonc.agent-secrets.json to sibling
// config.json.agent-secrets.json when migrating from .json to .jsonc.
func ResolveReadableAgentSecretsPath(configPath string) string {
	primary := AgentSecretsPath(configPath)
	if _, err := os.Stat(primary); err == nil {
		return primary
	}
	if strings.HasSuffix(strings.ToLower(configPath), ".jsonc") {
		legacy := AgentSecretsPath(strings.TrimSuffix(configPath, filepath.Ext(configPath)) + ".json")
		if _, err := os.Stat(legacy); err == nil {
			return legacy
		}
	}
	return primary
}

// CheckAgentSecretsPermissions checks whether the secrets file on Unix is
// readable or writable by group/other (mode & 0077 != 0) and returns a warning.
func CheckAgentSecretsPermissions(configPath string) (string, bool) {
	if runtime.GOOS == "windows" || strings.TrimSpace(configPath) == "" {
		return "", false
	}
	secPath := ResolveReadableAgentSecretsPath(configPath)
	target := filelock.ResolveTarget(secPath)
	info, err := os.Stat(target)
	if err != nil {
		return "", false
	}
	perm := info.Mode().Perm()
	if perm&0o077 != 0 {
		return fmt.Sprintf("%s has insecure permissions %04o (expected 0600); run `chmod 600 %s` or fix in Settings → Providers",
			filepath.Base(target), perm, target), true
	}
	return "", false
}

// FixAgentSecretsPermissions tightens the secrets file mode to 0600.
func FixAgentSecretsPermissions(configPath string) error {
	if runtime.GOOS == "windows" || strings.TrimSpace(configPath) == "" {
		return nil
	}
	secPath := ResolveReadableAgentSecretsPath(configPath)
	target := filelock.ResolveTarget(secPath)
	if _, err := os.Stat(target); os.IsNotExist(err) {
		return nil
	}
	return os.Chmod(target, 0o600)
}

func keychainNamespace(configPath string) (service, account string) {
	canon := filelock.ResolveTarget(strings.TrimSpace(configPath))
	if canon == "" {
		canon = "default"
	}
	sum := sha256.Sum256([]byte(canon))
	return "dodo.agent-secrets." + hex.EncodeToString(sum[:6]), "bundle"
}

func decodeAgentSecretsJSON(data []byte) (AgentSecretsBundle, error) {
	if len(strings.TrimSpace(string(data))) == 0 {
		return AgentSecretsBundle{}, nil
	}
	var raw struct {
		Providers  map[string]string          `json:"providers,omitempty"`
		MCPSecrets map[string]json.RawMessage `json:"mcpSecrets,omitempty"`
	}
	if err := json.Unmarshal(StripJSONC(data), &raw); err != nil {
		return AgentSecretsBundle{}, fmt.Errorf("invalid agent secrets file")
	}
	bundle := AgentSecretsBundle{
		Providers: raw.Providers,
	}
	if len(raw.MCPSecrets) > 0 {
		bundle.MCPSecrets = make(map[string]BoundMCPSecret, len(raw.MCPSecrets))
		for k, item := range raw.MCPSecrets {
			var rec BoundMCPSecret
			if err := json.Unmarshal(item, &rec); err != nil {
				continue
			}
			rec.ServerID = strings.TrimSpace(rec.ServerID)
			rec.Source = strings.TrimSpace(rec.Source)
			rec.Scope = strings.TrimSpace(rec.Scope)
			rec.Target = strings.TrimSpace(rec.Target)
			if rec.ServerID == "" || rec.Source == "" || rec.Target == "" || len(rec.Secrets) == 0 {
				continue
			}
			bundle.MCPSecrets[k] = rec
		}
		if len(bundle.MCPSecrets) == 0 {
			bundle.MCPSecrets = nil
		}
	}
	return bundle, nil
}
