package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorktreeConfigValidation(t *testing.T) {
	valid := WorktreeConfig{
		CopyFiles:          []string{".env", ".env.local", "config/*.local.yaml"},
		Setup:              []string{"pnpm install"},
		Teardown:           []string{"echo bye"},
		SetupTimeoutSec:    120,
		TeardownTimeoutSec: 30,
	}
	if err := ValidateWorktreeConfig(valid); err != nil {
		t.Fatalf("expected valid worktree config, got %v", err)
	}

	cases := []struct {
		name string
		cfg  WorktreeConfig
	}{
		{"empty copyFiles entry", WorktreeConfig{CopyFiles: []string{"  "}}},
		{"absolute copyFiles", WorktreeConfig{CopyFiles: []string{"/etc/passwd"}}},
		{"traversal copyFiles", WorktreeConfig{CopyFiles: []string{"../secret"}}},
		{"nested traversal", WorktreeConfig{CopyFiles: []string{"a/../../secret"}}},
		{"dotgit copyFiles", WorktreeConfig{CopyFiles: []string{".git/config"}}},
		{"empty setup cmd", WorktreeConfig{Setup: []string{"   "}}},
		{"empty teardown cmd", WorktreeConfig{Teardown: []string{""}}},
		{"negative setup timeout", WorktreeConfig{SetupTimeoutSec: -1}},
		{"negative teardown timeout", WorktreeConfig{TeardownTimeoutSec: -5}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := ValidateWorktreeConfig(tc.cfg); err == nil {
				t.Fatalf("expected validation error for %s", tc.name)
			}
		})
	}
}

func TestProjectScriptsUnmarshalAndValidation(t *testing.T) {
	raw := `{
		"test": "go test ./...",
		"dev": {
			"cmd": "pnpm dev",
			"cwd": "web",
			"mode": "service",
			"env": {"PORT": "5173"},
			"title": "web-dev"
		},
		"lint": {
			"cmd": "golangci-lint run",
			"mode": "popup"
		}
	}`
	var scripts map[string]ProjectScript
	if err := json.Unmarshal([]byte(raw), &scripts); err != nil {
		t.Fatalf("unmarshal scripts: %v", err)
	}
	if err := ValidateProjectScripts(scripts); err != nil {
		t.Fatalf("validate scripts: %v", err)
	}
	if scripts["test"].Cmd != "go test ./..." || scripts["test"].EffectiveMode() != ScriptModeOnce {
		t.Fatalf("unexpected shorthand script: %+v", scripts["test"])
	}
	if scripts["dev"].EffectiveMode() != ScriptModeService || scripts["dev"].EffectiveTitle("dev") != "web-dev" || scripts["dev"].Env["PORT"] != "5173" {
		t.Fatalf("unexpected object script: %+v", scripts["dev"])
	}
	if scripts["lint"].EffectiveMode() != ScriptModePopup || scripts["lint"].EffectiveTitle("lint") != "script:lint" {
		t.Fatalf("unexpected popup script: %+v", scripts["lint"])
	}

	if err := ValidateProjectScripts(map[string]ProjectScript{"bad": {Cmd: "echo 1", Mode: "daemon"}}); err == nil {
		t.Fatal("expected invalid mode error")
	}
	if err := ValidateProjectScripts(map[string]ProjectScript{"bad": {Cmd: "echo 1", CWD: "../outside"}}); err == nil {
		t.Fatal("expected cwd traversal error")
	}
	if err := ValidateProjectScripts(map[string]ProjectScript{"bad": {Cmd: "  "}}); err == nil {
		t.Fatal("expected empty cmd error")
	}
}

func TestWorktreeAndScriptsTrustGating(t *testing.T) {
	globalDir := t.TempDir()
	globalPath := filepath.Join(globalDir, "config.json")
	if err := os.WriteFile(globalPath, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}

	wsDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(wsDir, ".dodo"), 0o755); err != nil {
		t.Fatal(err)
	}
	projCfg := `{
		// project worktree & scripts require TrustedFolders
		"worktree": {
			"copyFiles": [".env"],
			"setup": ["echo setup-ok"],
			"teardown": ["echo teardown-ok"]
		},
		"scripts": {
			"test": "go test ./...",
			"dev": {"cmd": "npm run dev", "mode": "service"}
		}
	}`
	if err := os.WriteFile(filepath.Join(wsDir, ".dodo", "config.jsonc"), []byte(projCfg), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. Untrusted workspace: both worktree and scripts must be skipped.
	untrustedCfg, err := LoadWithOptions(LoadOptions{
		GlobalPath:    globalPath,
		WorkspaceRoot: wsDir,
		SkipEnvLayer:  true,
	})
	if err != nil {
		t.Fatalf("LoadWithOptions (untrusted): %v", err)
	}
	if untrustedCfg.Worktree.HasLifecycle() {
		t.Fatalf("expected untrusted worktree config to be stripped, got %+v", untrustedCfg.Worktree)
	}
	if len(untrustedCfg.Scripts) != 0 {
		t.Fatalf("expected untrusted scripts to be stripped, got %+v", untrustedCfg.Scripts)
	}
	if !untrustedCfg.HasUntrustedSkippedKey("worktree") || !untrustedCfg.HasUntrustedSkippedKey("scripts") {
		t.Fatalf("expected untrusted skipped keys to include worktree & scripts, got %v", untrustedCfg.UntrustedSkippedKeys)
	}

	// 2. Trusted workspace: both worktree and scripts load cleanly.
	trustedGlobal, _ := json.Marshal(map[string]any{
		"trustedFolders": []string{wsDir},
		"scripts": map[string]any{
			"global-only": "echo hi",
		},
	})
	if err := os.WriteFile(globalPath, trustedGlobal, 0o600); err != nil {
		t.Fatal(err)
	}
	trustedCfg, err := LoadWithOptions(LoadOptions{
		GlobalPath:    globalPath,
		WorkspaceRoot: wsDir,
		SkipEnvLayer:  true,
	})
	if err != nil {
		t.Fatalf("LoadWithOptions (trusted): %v", err)
	}
	if len(trustedCfg.Worktree.CopyFiles) != 1 || trustedCfg.Worktree.CopyFiles[0] != ".env" {
		t.Fatalf("expected worktree.copyFiles=[.env], got %+v", trustedCfg.Worktree)
	}
	if len(trustedCfg.Worktree.Setup) != 1 || len(trustedCfg.Worktree.Teardown) != 1 {
		t.Fatalf("expected worktree setup/teardown loaded, got %+v", trustedCfg.Worktree)
	}
	if len(trustedCfg.Scripts) != 3 {
		t.Fatalf("expected merged global + project scripts (3), got %+v", trustedCfg.Scripts)
	}
	if trustedCfg.Scripts["dev"].EffectiveMode() != ScriptModeService {
		t.Fatalf("expected dev script mode=service, got %+v", trustedCfg.Scripts["dev"])
	}
}

func TestDiscoverProjectScripts(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "pnpm-lock.yaml"), []byte("lockfileVersion: '9.0'\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	pkgJSON := `{"name": "demo", "scripts": {"dev": "vite", "test": "vitest run"}}`
	if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(pkgJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	makefile := `.PHONY: build test lint
build:
	go build ./...
test:
	go test ./...
lint:
	golangci-lint run
`
	if err := os.WriteFile(filepath.Join(dir, "Makefile"), []byte(makefile), 0o644); err != nil {
		t.Fatal(err)
	}

	got := DiscoverProjectScripts(dir)
	byName := map[string]DiscoveredScript{}
	for _, d := range got {
		byName[d.Name] = d
	}
	if d, ok := byName["dev"]; !ok || d.Source != "package.json" || d.Script.Cmd != "pnpm run dev" || d.Script.EffectiveMode() != ScriptModeService {
		t.Fatalf("unexpected discovered dev script: %+v", d)
	}
	if d, ok := byName["test"]; !ok || d.Source != "package.json" || d.Script.Cmd != "pnpm run test" || d.Script.EffectiveMode() != ScriptModeOnce {
		t.Fatalf("unexpected discovered test script: %+v", d)
	}
	if d, ok := byName["build"]; !ok || !strings.HasPrefix(d.Source, "Makefile") || d.Script.Cmd != "make build" {
		t.Fatalf("unexpected discovered Makefile build target: %+v", d)
	}
	if _, hasPhony := byName[".PHONY"]; hasPhony {
		t.Fatal(".PHONY should not be discovered as a runnable target")
	}
}

func TestDiscoverProjectScriptsRejectsUnsafePackageJSONNames(t *testing.T) {
	dir := t.TempDir()
	pkgJSON := `{
		"name": "demo",
		"scripts": {
			"dev:web": "vite",
			"bad; curl evil.com": "echo pwn",
			"bad$(id)": "echo pwn",
			"bad name with spaces": "echo pwn",
			"bad|cat": "echo pwn"
		}
	}`
	if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(pkgJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	got := DiscoverProjectScripts(dir)
	if len(got) != 1 || got[0].Name != "dev:web" {
		t.Fatalf("expected only safe script dev:web, got %+v", got)
	}
}
