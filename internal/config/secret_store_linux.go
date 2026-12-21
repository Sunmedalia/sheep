//go:build linux

package config

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
)

var linuxKeychainMu sync.Mutex

// linuxKeychainStore uses libsecret's `secret-tool` CLI without CGO.
// Payloads are passed exclusively via stdin so secrets never appear in argv.
type linuxKeychainStore struct {
	configPath string
	service    string
	account    string
}

func checkKeychainAvailable() (bool, string) {
	path, err := exec.LookPath("secret-tool")
	if err != nil {
		return false, "secret-tool not installed (libsecret)"
	}
	if strings.TrimSpace(os.Getenv("DBUS_SESSION_BUS_ADDRESS")) == "" {
		return false, "D-Bus session bus unavailable (DBUS_SESSION_BUS_ADDRESS unset)"
	}
	return true, "Linux Secret Service (" + path + ")"
}

func newKeychainSecretStore(configPath string) (SecretStore, error) {
	if _, err := exec.LookPath("secret-tool"); err != nil {
		return nil, fmt.Errorf("secret-tool not found: %w", err)
	}
	if strings.TrimSpace(os.Getenv("DBUS_SESSION_BUS_ADDRESS")) == "" {
		return nil, fmt.Errorf("DBUS_SESSION_BUS_ADDRESS is unset")
	}
	svc, acct := keychainNamespace(configPath)
	return &linuxKeychainStore{
		configPath: configPath,
		service:    svc,
		account:    acct,
	}, nil
}

func (k *linuxKeychainStore) BackendName() string { return "keychain" }

func (k *linuxKeychainStore) runSecretTool(stdin []byte, args ...string) (stdoutStr, stderrStr string, exitCode int, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), keychainCommandTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "secret-tool", args...)
	if len(stdin) > 0 {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err = cmd.Run()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			exitCode = -1
		}
		if ctx.Err() == context.DeadlineExceeded {
			return stdout.String(), stderr.String(), exitCode, fmt.Errorf("timed out after %s (keyring may be locked)", keychainCommandTimeout)
		}
	}
	return stdout.String(), strings.TrimSpace(stderr.String()), exitCode, err
}

func (k *linuxKeychainStore) Load() (AgentSecretsBundle, []string, error) {
	linuxKeychainMu.Lock()
	defer linuxKeychainMu.Unlock()
	unlock, err := acquireKeychainFileLock(k.configPath)
	if err != nil {
		return AgentSecretsBundle{}, nil, err
	}
	defer unlock()
	b, err := k.loadLocked()
	return b, nil, err
}

func (k *linuxKeychainStore) loadLocked() (AgentSecretsBundle, error) {
	stdout, stderr, exitCode, err := k.runSecretTool(nil, "lookup", "service", k.service, "account", k.account)
	if err != nil {
		// secret-tool lookup exits 1 with empty stdout and empty stderr when the
		// item simply does not exist. Any stderr output (e.g. D-Bus unreachable,
		// keyring locked) or other exit code MUST propagate as an error so a
		// subsequent RMW write never wipes the other half of stored secrets.
		if exitCode == 1 && stdout == "" && stderr == "" {
			return AgentSecretsBundle{}, nil
		}
		if stderr != "" {
			return AgentSecretsBundle{}, fmt.Errorf("secret-tool lookup: %s (%w)", stderr, err)
		}
		return AgentSecretsBundle{}, fmt.Errorf("secret-tool lookup: %w", err)
	}
	return decodeAgentSecretsJSON([]byte(stdout))
}

func (k *linuxKeychainStore) saveAllLocked(bundle AgentSecretsBundle) error {
	if len(bundle.Providers) == 0 && len(bundle.MCPSecrets) == 0 {
		_, stderr, exitCode, err := k.runSecretTool(nil, "clear", "service", k.service, "account", k.account)
		if err != nil && !(exitCode == 1 && stderr == "") {
			if stderr != "" {
				return fmt.Errorf("secret-tool clear: %s (%w)", stderr, err)
			}
			return fmt.Errorf("secret-tool clear: %w", err)
		}
		return nil
	}
	encoded, err := json.Marshal(bundle)
	if err != nil {
		return err
	}
	_, stderr, _, err := k.runSecretTool(encoded, "store", "--label=Dodo Agent Secrets", "service", k.service, "account", k.account)
	if err != nil {
		if stderr != "" {
			return fmt.Errorf("secret-tool store: %s (%w)", stderr, err)
		}
		return fmt.Errorf("secret-tool store: %w", err)
	}
	return nil
}

func (k *linuxKeychainStore) SaveAll(bundle AgentSecretsBundle) error {
	cleanedProviders, err := cleanProviderSecrets(bundle.Providers)
	if err != nil {
		return err
	}
	cleanedMCP, err := cleanBoundMCPSecrets(bundle.MCPSecrets)
	if err != nil {
		return err
	}
	linuxKeychainMu.Lock()
	defer linuxKeychainMu.Unlock()
	unlock, err := acquireKeychainFileLock(k.configPath)
	if err != nil {
		return err
	}
	defer unlock()
	return k.saveAllLocked(AgentSecretsBundle{Providers: cleanedProviders, MCPSecrets: cleanedMCP})
}

func (k *linuxKeychainStore) SaveProviders(providers map[string]string) error {
	cleaned, err := cleanProviderSecrets(providers)
	if err != nil {
		return err
	}
	linuxKeychainMu.Lock()
	defer linuxKeychainMu.Unlock()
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

func (k *linuxKeychainStore) SaveMCPSecrets(mcpSecrets map[string]BoundMCPSecret) error {
	cleaned, err := cleanBoundMCPSecrets(mcpSecrets)
	if err != nil {
		return err
	}
	linuxKeychainMu.Lock()
	defer linuxKeychainMu.Unlock()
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
