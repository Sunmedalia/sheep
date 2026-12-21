package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSaveSettingsPreservesUnknownKeys(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte("{\n  \"customKey\": 42,\n  \"theme\": {\"name\": \"dodo\"}\n}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := SaveTheme(path, "dodo-paper"); err != nil {
		t.Fatalf("SaveTheme failed: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"customKey": 42`) {
		t.Fatalf("SaveTheme dropped unknown key: %s", string(data))
	}
	c, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if c.Theme.Name != "dodo-paper" {
		t.Fatalf("expected dodo-paper, got %q", c.Theme.Name)
	}
}

func TestSaveBasicSettings(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")

	if err := SaveTerminalScrollback(path, 15000); err != nil {
		t.Fatal(err)
	}
	if err := SaveDefaultAgent(path, "codex"); err != nil {
		t.Fatal(err)
	}
	if err := SaveTrustedFolders(path, []string{"/tmp/demo"}); err != nil {
		t.Fatal(err)
	}

	c, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if c.TerminalScrollback != 15000 {
		t.Fatalf("scrollback = %d", c.TerminalScrollback)
	}
	if c.DefaultAgent != NativeAgentID {
		t.Fatalf("defaultAgent = %q, want %q", c.DefaultAgent, NativeAgentID)
	}
	if len(c.TrustedFolders) != 1 || c.TrustedFolders[0] != "/tmp/demo" {
		t.Fatalf("trustedFolders = %v", c.TrustedFolders)
	}
}

func TestSaveShellExtraPathsAgentsAndReview(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")

	if err := SaveShell(path, "/bin/zsh"); err != nil {
		t.Fatal(err)
	}
	if err := SaveExtraPaths(path, []string{" /opt/homebrew/bin ", "", "/opt/homebrew/bin", "~/.local/bin"}); err != nil {
		t.Fatal(err)
	}
	if err := SaveAgentReview(path, AgentReviewConfig{DefaultViewMode: "invalid"}); err == nil {
		t.Fatal("expected invalid defaultViewMode to fail")
	}
	if err := SaveAgentReview(path, AgentReviewConfig{
		AutoSaveOnReject:  BoolPtr(false),
		AutoAttachContext: BoolPtr(true),
		DefaultViewMode:   "split",
	}); err != nil {
		t.Fatal(err)
	}

	if err := SaveAgents(path, map[string]AgentConfig{
		"dodo": {Command: "bad"},
	}); err == nil {
		t.Fatal("expected reserved dodo key to be rejected")
	}
	agents := map[string]AgentConfig{
		"claude": {
			InheritHooks:         true,
			PermissionTimeoutSec: 300,
		},
	}
	if err := SaveAgents(path, agents); err != nil {
		t.Fatal(err)
	}

	c, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if c.Shell != "/bin/zsh" {
		t.Fatalf("shell = %q", c.Shell)
	}
	if len(c.ExtraPaths) != 2 || c.ExtraPaths[0] != "/opt/homebrew/bin" || c.ExtraPaths[1] != "~/.local/bin" {
		t.Fatalf("extraPaths = %v", c.ExtraPaths)
	}
	if c.AgentReview.EffectiveViewMode() != "split" || c.AgentReview.EffectiveAutoSaveOnReject() {
		t.Fatalf("agentReview = %+v", c.AgentReview)
	}
	if !c.Agents["claude"].InheritHooks || c.Agents["claude"].PermissionTimeoutSec != 300 {
		t.Fatalf("claude agent = %+v", c.Agents["claude"])
	}
}
