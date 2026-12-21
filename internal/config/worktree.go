package config

import (
	"fmt"
	"path/filepath"
	"strings"
)

const (
	DefaultWorktreeSetupTimeoutSec    = 300
	DefaultWorktreeTeardownTimeoutSec = 60
)

// WorktreeConfig defines lifecycle automation for Git worktree workspaces
// created or removed by dodo. In project configs (.dodo/config.jsonc), this
// section is strictly gated by TrustedFolders.
type WorktreeConfig struct {
	CopyFiles          []string `json:"copyFiles,omitempty"`
	Setup              []string `json:"setup,omitempty"`
	Teardown           []string `json:"teardown,omitempty"`
	SetupTimeoutSec    int      `json:"setupTimeoutSec,omitempty"`
	TeardownTimeoutSec int      `json:"teardownTimeoutSec,omitempty"`
}

// HasLifecycle reports whether any copyFiles, setup, or teardown step is configured.
func (w WorktreeConfig) HasLifecycle() bool {
	return len(w.CopyFiles) > 0 || len(w.Setup) > 0 || len(w.Teardown) > 0
}

// EffectiveSetupTimeoutSec returns the configured setup timeout or the default (300s).
func (w WorktreeConfig) EffectiveSetupTimeoutSec() int {
	if w.SetupTimeoutSec > 0 {
		return w.SetupTimeoutSec
	}
	return DefaultWorktreeSetupTimeoutSec
}

// EffectiveTeardownTimeoutSec returns the configured teardown timeout or the default (60s).
func (w WorktreeConfig) EffectiveTeardownTimeoutSec() int {
	if w.TeardownTimeoutSec > 0 {
		return w.TeardownTimeoutSec
	}
	return DefaultWorktreeTeardownTimeoutSec
}

// Clone returns a deep copy of w.
func (w WorktreeConfig) Clone() WorktreeConfig {
	out := w
	if len(w.CopyFiles) > 0 {
		out.CopyFiles = append([]string(nil), w.CopyFiles...)
	}
	if len(w.Setup) > 0 {
		out.Setup = append([]string(nil), w.Setup...)
	}
	if len(w.Teardown) > 0 {
		out.Teardown = append([]string(nil), w.Teardown...)
	}
	return out
}

// ValidateWorktreeConfig validates copyFiles patterns, commands, and timeouts.
func ValidateWorktreeConfig(w WorktreeConfig) error {
	if w.SetupTimeoutSec < 0 {
		return fmt.Errorf("worktree.setupTimeoutSec must be >= 0")
	}
	if w.TeardownTimeoutSec < 0 {
		return fmt.Errorf("worktree.teardownTimeoutSec must be >= 0")
	}
	for i, raw := range w.CopyFiles {
		pat := strings.TrimSpace(raw)
		if pat == "" {
			return fmt.Errorf("worktree.copyFiles[%d]: pattern must not be empty", i)
		}
		if filepath.IsAbs(pat) || strings.HasPrefix(pat, "/") || strings.HasPrefix(pat, "\\") {
			return fmt.Errorf("worktree.copyFiles[%d]: %q must be a relative path within repository root", i, raw)
		}
		norm := strings.ReplaceAll(pat, "\\", "/")
		for _, seg := range strings.Split(norm, "/") {
			if seg == ".." {
				return fmt.Errorf("worktree.copyFiles[%d]: %q must not contain '..' path traversal", i, raw)
			}
		}
		cleaned := filepath.ToSlash(filepath.Clean(norm))
		if cleaned == "." || cleaned == "" || cleaned == ".git" || strings.HasPrefix(cleaned, ".git/") {
			return fmt.Errorf("worktree.copyFiles[%d]: %q is not an allowed copy target", i, raw)
		}
	}
	for i, cmd := range w.Setup {
		if strings.TrimSpace(cmd) == "" {
			return fmt.Errorf("worktree.setup[%d]: command must not be empty", i)
		}
	}
	for i, cmd := range w.Teardown {
		if strings.TrimSpace(cmd) == "" {
			return fmt.Errorf("worktree.teardown[%d]: command must not be empty", i)
		}
	}
	return nil
}
