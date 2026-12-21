//go:build darwin

package config

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"sync"
)

var darwinKeychainMu sync.Mutex

// darwinKeychainStore uses macOS /usr/bin/security without CGO.
// Writes feed commands over `security -i` stdin using -X hex payload so secrets
// NEVER appear in process command-line arguments (`ps`).
type darwinKeychainStore struct {
	configPath string
	service    string
	account    string
	execFn     func(stdin string, args ...string) (string, error)
}

func checkKeychainAvailable() (bool, string) {
	path, err := exec.LookPath("security")
	if err != nil {
		return false, "macOS security CLI not found"
	}
	return true, "macOS Keychain (" + path + ")"
}

func newKeychainSecretStore(configPath string) (SecretStore, error) {
	if _, err := exec.LookPath("security"); err != nil {
		return nil, fmt.Errorf("macOS security CLI not found: %w", err)
	}
	svc, acct := keychainNamespace(configPath)
	return &darwinKeychainStore{
		configPath: configPath,
		service:    svc,
		account:    acct,
	}, nil
}

func (k *darwinKeychainStore) runSecurity(stdin string, args ...string) (string, error) {
	if k.execFn != nil {
		return k.execFn(stdin, args...)
	}
	ctx, cancel := context.WithTimeout(context.Background(), keychainCommandTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/security", args...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return "", fmt.Errorf("macOS Keychain timed out after %s (keychain may be locked)", keychainCommandTimeout)
		}
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("%s", msg)
	}
	return strings.TrimSpace(stdout.String()), nil
}

func (k *darwinKeychainStore) BackendName() string { return "keychain" }

func (k *darwinKeychainStore) Load() (AgentSecretsBundle, []string, error) {
	darwinKeychainMu.Lock()
	defer darwinKeychainMu.Unlock()
	unlock, err := acquireKeychainFileLock(k.configPath)
	if err != nil {
		return AgentSecretsBundle{}, nil, err
	}
	defer unlock()
	b, err := k.loadLocked()
	return b, nil, err
}

func (k *darwinKeychainStore) SaveAll(bundle AgentSecretsBundle) error {
	cleanedProviders, err := cleanProviderSecrets(bundle.Providers)
	if err != nil {
		return err
	}
	cleanedMCP, err := cleanBoundMCPSecrets(bundle.MCPSecrets)
	if err != nil {
		return err
	}
	darwinKeychainMu.Lock()
	defer darwinKeychainMu.Unlock()
	unlock, err := acquireKeychainFileLock(k.configPath)
	if err != nil {
		return err
	}
	defer unlock()
	return k.saveAllLocked(AgentSecretsBundle{
		Providers:  cleanedProviders,
		MCPSecrets: cleanedMCP,
	})
}

func (k *darwinKeychainStore) SaveProviders(providers map[string]string) error {
	cleaned, err := cleanProviderSecrets(providers)
	if err != nil {
		return err
	}
	darwinKeychainMu.Lock()
	defer darwinKeychainMu.Unlock()
	unlock, err := acquireKeychainFileLock(k.configPath)
	if err != nil {
		return err
	}
	defer unlock()
	existing, err := k.loadLocked()
	if err != nil {
		return err
	}
	existing.Providers = cleaned
	return k.saveAllLocked(existing)
}

func (k *darwinKeychainStore) SaveMCPSecrets(mcpSecrets map[string]BoundMCPSecret) error {
	cleaned, err := cleanBoundMCPSecrets(mcpSecrets)
	if err != nil {
		return err
	}
	darwinKeychainMu.Lock()
	defer darwinKeychainMu.Unlock()
	unlock, err := acquireKeychainFileLock(k.configPath)
	if err != nil {
		return err
	}
	defer unlock()
	existing, err := k.loadLocked()
	if err != nil {
		return err
	}
	existing.MCPSecrets = cleaned
	return k.saveAllLocked(existing)
}

func (k *darwinKeychainStore) loadLocked() (AgentSecretsBundle, error) {
	out, err := k.runSecurity("", "find-generic-password", "-s", k.service, "-a", k.account, "-w")
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "could not be found") ||
			strings.Contains(strings.ToLower(err.Error()), "itemnotfound") {
			return AgentSecretsBundle{}, nil
		}
		return AgentSecretsBundle{}, fmt.Errorf("read macOS Keychain: %w", err)
	}
	if out == "" {
		return AgentSecretsBundle{}, nil
	}
	raw := []byte(out)
	if decoded, decErr := hex.DecodeString(out); decErr == nil && len(decoded) > 0 && decoded[0] == '{' {
		raw = decoded
	}
	return decodeAgentSecretsJSON(raw)
}

func (k *darwinKeychainStore) saveAllLocked(bundle AgentSecretsBundle) error {
	if len(bundle.Providers) == 0 && len(bundle.MCPSecrets) == 0 {
		_, err := k.runSecurity("", "delete-generic-password", "-s", k.service, "-a", k.account)
		if err != nil && !strings.Contains(strings.ToLower(err.Error()), "could not be found") {
			return fmt.Errorf("clear macOS Keychain: %w", err)
		}
		return nil
	}
	encoded, err := json.Marshal(bundle)
	if err != nil {
		return err
	}
	// Pass the hex-encoded payload via stdin to `security -i` so the secret never appears in argv.
	hexPayload := hex.EncodeToString(encoded)
	stdinCmd := fmt.Sprintf("add-generic-password -U -s %q -a %q -X %s\n", k.service, k.account, hexPayload)
	if _, err := k.runSecurity(stdinCmd, "-i"); err != nil {
		return fmt.Errorf("write macOS Keychain: %w", err)
	}
	return nil
}
