package terminal

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
)

var (
	shellIntDirMu   sync.Mutex
	shellIntDirPath string
)

func shellIntegrationDisabledInEnv(env []string) bool {
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && k == "DODO_SHELL_INTEGRATION" {
			switch strings.ToLower(strings.TrimSpace(v)) {
			case "0", "false", "no", "off":
				return true
			}
		}
	}
	return false
}

func envLookup(env []string, key string) (string, bool) {
	prefix := key + "="
	for i := len(env) - 1; i >= 0; i-- {
		if strings.HasPrefix(env[i], prefix) {
			return env[i][len(prefix):], true
		}
	}
	return "", false
}

func envSet(env []string, key, val string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if !strings.HasPrefix(kv, prefix) {
			out = append(out, kv)
		}
	}
	return append(out, prefix+val)
}

func shellKindFromPath(shell string) string {
	base := strings.ToLower(filepath.Base(strings.TrimSpace(shell)))
	base = strings.TrimPrefix(base, "-")
	base = strings.TrimSuffix(base, ".exe")
	switch base {
	case "zsh":
		return "zsh"
	case "bash":
		return "bash"
	case "fish":
		return "fish"
	case "pwsh", "powershell":
		return "pwsh"
	default:
		return ""
	}
}

func shellIntegrationFiles() map[string]string {
	zshSnippet, _ := ShellInitScript("zsh")
	bashSnippet, _ := ShellInitScript("bash")
	fishSnippet, _ := ShellInitScript("fish")
	pwshSnippet, _ := ShellInitScript("pwsh")

	return map[string]string{
		filepath.Join("zsh", "dodo-init.zsh"): zshSnippet,
		filepath.Join("zsh", ".zshenv"): `# Dodo zero-config zsh integration shim
__dodo_si_dir="${ZDOTDIR}"
if [[ -n "${DODO_ORIG_ZDOTDIR:-}" ]]; then
  ZDOTDIR="${DODO_ORIG_ZDOTDIR}"
else
  unset ZDOTDIR
fi
if [[ -f "${ZDOTDIR:-$HOME}/.zshenv" ]]; then
  builtin source "${ZDOTDIR:-$HOME}/.zshenv"
fi
if [[ -n "${ZDOTDIR:-}" && "${ZDOTDIR}" != "${__dodo_si_dir}" ]]; then
  DODO_ORIG_ZDOTDIR="${ZDOTDIR}"
fi
if [[ -o interactive && -z "${__DODO_SHELL_INTEGRATION:-}" ]]; then
  ZDOTDIR="${__dodo_si_dir}"
fi
`,
		filepath.Join("zsh", ".zprofile"): `# Dodo zsh .zprofile shim
__dodo_zp_dir="${DODO_ORIG_ZDOTDIR:-$HOME}"
if [[ -f "${__dodo_zp_dir}/.zprofile" ]]; then
  builtin source "${__dodo_zp_dir}/.zprofile"
fi
unset __dodo_zp_dir
`,
		filepath.Join("zsh", ".zshrc"): `# Dodo zsh .zshrc shim
__dodo_rc_si="${__dodo_si_dir:-$ZDOTDIR}"
if [[ -n "${DODO_ORIG_ZDOTDIR:-}" ]]; then
  ZDOTDIR="${DODO_ORIG_ZDOTDIR}"
else
  unset ZDOTDIR
fi
unset DODO_ORIG_ZDOTDIR __dodo_si_dir
if [[ -f "${ZDOTDIR:-$HOME}/.zshrc" ]]; then
  builtin source "${ZDOTDIR:-$HOME}/.zshrc"
fi
if [[ -f "${__dodo_rc_si}/dodo-init.zsh" ]]; then
  builtin source "${__dodo_rc_si}/dodo-init.zsh"
fi
unset __dodo_rc_si
`,
		filepath.Join("zsh", ".zlogin"): `# Dodo zsh .zlogin shim
__dodo_zl_dir="${DODO_ORIG_ZDOTDIR:-$HOME}"
if [[ -f "${__dodo_zl_dir}/.zlogin" ]]; then
  builtin source "${__dodo_zl_dir}/.zlogin"
fi
unset __dodo_zl_dir
`,
		filepath.Join("bash", "dodo-init.bash"): bashSnippet,
		filepath.Join("bash", "dodo.bashrc"): `# Dodo zero-config bash integration shim
if [[ -n "${DODO_BASH_LOGIN:-}" ]]; then
  unset DODO_BASH_LOGIN
  [[ -r /etc/profile ]] && source /etc/profile
  if [[ -r "$HOME/.bash_profile" ]]; then
    source "$HOME/.bash_profile"
  elif [[ -r "$HOME/.bash_login" ]]; then
    source "$HOME/.bash_login"
  elif [[ -r "$HOME/.profile" ]]; then
    source "$HOME/.profile"
  fi
  if [[ -z "$(trap -p EXIT)" ]]; then
    trap '[[ -r "$HOME/.bash_logout" ]] && source "$HOME/.bash_logout"; [[ -r /etc/bash.bash_logout ]] && source /etc/bash.bash_logout' EXIT
  fi
else
  [[ -r /etc/bash.bashrc ]] && source /etc/bash.bashrc
  [[ -r "$HOME/.bashrc" ]] && source "$HOME/.bashrc"
fi
if [[ -r "${DODO_SHELL_INTEGRATION_DIR}/bash/dodo-init.bash" ]]; then
  source "${DODO_SHELL_INTEGRATION_DIR}/bash/dodo-init.bash"
fi
`,
		filepath.Join("fish-xdg", "fish", "vendor_conf.d", "dodo-shell-integration.fish"): fishSnippet,
		filepath.Join("pwsh", "dodo-init.ps1"): `# Dodo zero-config PowerShell integration shim
if (Test-Path $PROFILE) { . $PROFILE }
` + pwshSnippet,
	}
}

func ensureSafeDirStep(dir string) error {
	if err := os.Mkdir(dir, 0o700); err != nil && !os.IsExist(err) {
		return err
	}
	return verifyOwnedDir(dir)
}

func ensureSafeSubdirs(baseDir string, relParts ...string) (string, error) {
	if err := ensureSafeDirStep(baseDir); err != nil {
		return "", err
	}
	cur := baseDir
	for _, part := range relParts {
		if part == "" || part == "." {
			continue
		}
		cur = filepath.Join(cur, part)
		if err := ensureSafeDirStep(cur); err != nil {
			return "", err
		}
	}
	return cur, nil
}

func writeFileAtomicSecure(full string, content []byte) error {
	dir := filepath.Dir(full)
	tmp, err := os.CreateTemp(dir, ".dodo-si-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(content); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, full); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func ensureShellIntegrationDirAt(appBase string) (string, error) {
	files := shellIntegrationFiles()
	keys := make([]string, 0, len(files))
	for k := range files {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	h := sha256.New()
	h.Write([]byte("dodo-si-v2\n"))
	for _, k := range keys {
		h.Write([]byte(k))
		h.Write([]byte{0})
		h.Write([]byte(files[k]))
		h.Write([]byte{0})
	}
	tag := hex.EncodeToString(h.Sum(nil))[:12]

	// Ensure parent of appBase exists (e.g. ~/.cache), then enforce strict
	// non-symlink/UID/0700 checks starting at appBase down through every leaf dir.
	if parent := filepath.Dir(appBase); parent != "" && parent != appBase {
		if err := os.MkdirAll(parent, 0o700); err != nil {
			return "", err
		}
	}
	root, err := ensureSafeSubdirs(appBase, "shell-integration", tag)
	if err != nil {
		return "", err
	}

	for _, rel := range keys {
		content := files[rel]
		subDir := filepath.Dir(rel)
		if subDir != "." {
			parts := strings.Split(subDir, string(filepath.Separator))
			if _, err := ensureSafeSubdirs(root, parts...); err != nil {
				return "", err
			}
		}
		full := filepath.Join(root, rel)
		ok, err := verifyOwnedRegularFile(full)
		if err != nil {
			return "", fmt.Errorf("unsafe existing shell integration file: %w", err)
		}
		if ok {
			continue
		}
		if err := writeFileAtomicSecure(full, []byte(content)); err != nil {
			return "", err
		}
	}
	return root, nil
}

func ensureShellIntegrationDir() (string, error) {
	shellIntDirMu.Lock()
	defer shellIntDirMu.Unlock()

	if shellIntDirPath != "" {
		if err := verifyOwnedDir(shellIntDirPath); err == nil {
			return shellIntDirPath, nil
		}
		shellIntDirPath = ""
	}

	var appBase string
	if cacheBase, err := os.UserCacheDir(); err == nil && cacheBase != "" {
		appBase = filepath.Join(cacheBase, "dodo")
	} else {
		appBase = shellIntegrationFallbackBase()
	}

	root, err := ensureShellIntegrationDirAt(appBase)
	if err != nil {
		return "", err
	}
	shellIntDirPath = root
	return root, nil
}

// prepareShellIntegration injects zero-config OSC 133 + OSC 7 shell integration
// for interactive zsh, bash, fish, and pwsh sessions without modifying any user
// dotfiles. Non-interactive invocations (-c, --norc, script args, etc.) or
// explicit opt-outs (DODO_SHELL_INTEGRATION=0 / DisableShellIntegration) are
// left untouched.
func prepareShellIntegration(shell string, args []string, env []string, enabled bool) ([]string, []string) {
	if !enabled || shellIntegrationDisabledInEnv(env) {
		return args, env
	}
	kind := shellKindFromPath(shell)
	if kind == "" {
		return args, env
	}
	siRoot, err := ensureShellIntegrationDir()
	if err != nil {
		return args, env
	}

	switch kind {
	case "zsh":
		for _, a := range args {
			if a == "-c" || a == "-f" || a == "--no-rcs" || a == "-o" || a == "--" || !strings.HasPrefix(a, "-") {
				return args, env
			}
		}
		outEnv := env
		if orig, ok := envLookup(env, "ZDOTDIR"); ok && orig != "" && orig != filepath.Join(siRoot, "zsh") {
			outEnv = envSet(outEnv, "DODO_ORIG_ZDOTDIR", orig)
		}
		outEnv = envSet(outEnv, "ZDOTDIR", filepath.Join(siRoot, "zsh"))
		return args, outEnv

	case "bash":
		isLogin := false
		filtered := make([]string, 0, len(args)+2)
		for i := 0; i < len(args); i++ {
			a := args[i]
			switch a {
			case "-c", "-s", "--", "--norc", "--rcfile", "--noprofile", "--init-file":
				return args, env
			case "-l", "--login":
				isLogin = true
			case "-o", "+o", "-O", "+O":
				filtered = append(filtered, a)
				if i+1 < len(args) {
					i++
					filtered = append(filtered, args[i])
				}
			default:
				if strings.HasPrefix(a, "--rcfile=") || strings.HasPrefix(a, "--init-file=") {
					return args, env
				}
				if !strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "+") {
					// Positional script argument (e.g. `bash script.sh`): skip interactive injection.
					return args, env
				}
				filtered = append(filtered, a)
			}
		}
		outEnv := envSet(env, "DODO_SHELL_INTEGRATION_DIR", siRoot)
		if isLogin {
			outEnv = envSet(outEnv, "DODO_BASH_LOGIN", "1")
		}
		outArgs := append([]string{"--rcfile", filepath.Join(siRoot, "bash", "dodo.bashrc")}, filtered...)
		return outArgs, outEnv

	case "fish":
		for _, a := range args {
			if a == "-c" || a == "--command" || a == "--no-config" || a == "-N" || a == "--" || !strings.HasPrefix(a, "-") {
				return args, env
			}
		}
		fishXDG := filepath.Join(siRoot, "fish-xdg")
		existing, _ := envLookup(env, "XDG_DATA_DIRS")
		if existing == "" {
			if runtime.GOOS == "windows" {
				existing = ""
			} else {
				existing = "/usr/local/share:/usr/share"
			}
		}
		var joined string
		if existing == "" {
			joined = fishXDG
		} else {
			joined = fishXDG + string(os.PathListSeparator) + existing
		}
		return args, envSet(env, "XDG_DATA_DIRS", joined)

	case "pwsh":
		for _, a := range args {
			low := strings.ToLower(a)
			if low == "-c" || low == "-command" || low == "-file" || low == "-f" || low == "-noprofile" || !strings.HasPrefix(a, "-") {
				return args, env
			}
		}
		outArgs := append([]string{}, args...)
		// Pass -NoProfile so dodo-init.ps1 sources $PROFILE exactly once.
		outArgs = append(outArgs, "-NoLogo", "-NoProfile", "-NoExit", "-File", filepath.Join(siRoot, "pwsh", "dodo-init.ps1"))
		return outArgs, env
	}
	return args, env
}
