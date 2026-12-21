package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadDefaultWhenMissing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	c, err := Load(path)
	if err != nil {
		t.Fatalf("Load missing file failed: %v", err)
	}
	if c.Theme.Name != "dodo" {
		t.Fatalf("expected default theme dodo, got %q", c.Theme.Name)
	}
	if c.TerminalScrollback != 10000 {
		t.Fatalf("expected default scrollback 10000, got %d", c.TerminalScrollback)
	}
	if len(c.Agents) != 0 {
		t.Fatalf("expected no built-in ACP agents populated by default, got %+v", c.Agents)
	}
}

func TestLoadIgnoresLegacyIDEKeys(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	raw := `{
  "theme": { "name": "dodo-paper" },
  "tabSize": 2,
  "insertSpaces": false,
  "wordWrap": "on",
  "servers": { "go": { "command": "gopls" } },
  "ssh": { "binary": "ssh" },
  "formatters": { "ruff": { "command": "ruff" } },
  "ade": { "autoSwitchReview": "badge" },
  "terminalScrollback": 20000,
  "defaultAgent": "claude"
}`
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatalf("Load with legacy keys should succeed, got: %v", err)
	}
	if c.Theme.Name != "dodo-paper" {
		t.Fatalf("expected theme dodo-paper, got %q", c.Theme.Name)
	}
	if c.TerminalScrollback != 20000 {
		t.Fatalf("expected scrollback 20000, got %d", c.TerminalScrollback)
	}
	if c.DefaultAgent != NativeAgentID {
		t.Fatalf("expected legacy defaultAgent normalized to %q, got %q", NativeAgentID, c.DefaultAgent)
	}
}

func TestLoadRejectsInvalidScrollback(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(`{"terminalScrollback": 10}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("expected error for invalid terminalScrollback")
	}
}
