package agent

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

// nonInteractiveEnvDefaults keep agent-run shell commands from hanging on
// interactive credential prompts, pagers, or dpkg dialogs, and disable
// terminal progress-bar/color bloat that wastes model tokens. Caller ExtraEnv
// still overrides these defaults when explicitly configured.
var nonInteractiveEnvDefaults = []string{
	"GIT_TERMINAL_PROMPT=0",
	"GCM_INTERACTIVE=never",
	"PAGER=cat",
	"BAT_PAGER=cat",
	"GIT_PAGER=cat",
	"MANPAGER=cat",
	"CI=true",
	"DEBIAN_FRONTEND=noninteractive",
	"NO_COLOR=1",
	"PIP_PROGRESS_BAR=off",
	"NPM_CONFIG_PROGRESS=false",
	"CARGO_TERM_COLOR=never",
	"CARGO_TERM_PROGRESS_WHEN=never",
	"DOCKER_CLI_HINTS=false",
	"PYTHONUTF8=1",
	"PYTHONIOENCODING=utf-8",
}

var (
	unixShellOnce   sync.Once
	unixShellCached string

	sandboxCacheMu   sync.Mutex
	sandboxCacheBase string
	sandboxCacheVars []string
)

// ResolveUnixShell prefers bash so common model-written constructs such as
// `set -o pipefail`, `[[ ... ]]`, and arrays work cleanly, falling back to /bin/sh.
func ResolveUnixShell() string {
	unixShellOnce.Do(func() {
		if info, err := os.Stat("/bin/bash"); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			unixShellCached = "/bin/bash"
			return
		}
		if p, err := exec.LookPath("bash"); err == nil && p != "" {
			unixShellCached = p
			return
		}
		unixShellCached = "/bin/sh"
	})
	return unixShellCached
}

func resolveUnixShell() string {
	return ResolveUnixShell()
}

// sandboxCacheEnv returns environment overrides redirecting write-heavy build
// caches into a writable sandbox temp directory while leaving read-only module
// stores (like GOMODCACHE) accessible in place.
func sandboxCacheEnv() []string {
	if runtime.GOOS == "windows" {
		return nil
	}
	tmp := os.TempDir()
	if real, err := filepath.EvalSymlinks(tmp); err == nil && real != "" {
		tmp = real
	}
	base := filepath.Join(tmp, "dodo-sandbox-cache")

	sandboxCacheMu.Lock()
	defer sandboxCacheMu.Unlock()
	if sandboxCacheBase == base && len(sandboxCacheVars) > 0 {
		return append([]string(nil), sandboxCacheVars...)
	}
	_ = os.MkdirAll(base, 0o700)
	goBuild := filepath.Join(base, "go-build")
	goTmp := filepath.Join(base, "go-tmp")
	npmCache := filepath.Join(base, "npm")
	pipCache := filepath.Join(base, "pip")
	uvCache := filepath.Join(base, "uv")
	xdgCache := filepath.Join(base, "xdg")
	for _, dir := range []string{goBuild, goTmp, npmCache, pipCache, uvCache, xdgCache} {
		_ = os.MkdirAll(dir, 0o700)
	}
	sandboxCacheBase = base
	sandboxCacheVars = []string{
		"GOCACHE=" + goBuild,
		"GOTMPDIR=" + goTmp,
		"npm_config_cache=" + npmCache,
		"PIP_CACHE_DIR=" + pipCache,
		"UV_CACHE_DIR=" + uvCache,
		"XDG_CACHE_HOME=" + xdgCache,
	}
	return append([]string(nil), sandboxCacheVars...)
}

func isProtectedSandboxExtraPath(target, homeDir, cfgDir string) bool {
	slash := filepath.ToSlash(target)
	for _, seg := range strings.Split(slash, "/") {
		if strings.EqualFold(seg, ".git") {
			return true
		}
	}
	within := func(base, cand string) bool {
		return cand == base || strings.HasPrefix(cand, base+string(filepath.Separator))
	}
	if homeDir != "" {
		for _, rel := range sandboxCredentialDirs {
			if within(filepath.Join(homeDir, rel), target) {
				return true
			}
		}
	}
	if cfgDir != "" {
		if within(filepath.Join(cfgDir, "Dodo"), target) || within(filepath.Join(cfgDir, "dodo"), target) {
			return true
		}
	}
	return false
}

var sandboxCredentialDirs = []string{
	".ssh",
	".aws",
	".gnupg",
	".kube",
	".docker",
	".config/gcloud",
	".config/gh",
	".netrc",
	".npmrc",
	".pypirc",
}
