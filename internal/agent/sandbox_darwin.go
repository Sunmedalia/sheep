//go:build darwin

package agent

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// buildSandboxedShellCommand constructs either a regular shell command or, when
// sandbox is requested and macOS Seatbelt (/usr/bin/sandbox-exec) is available,
// a sandboxed command restricting writes to root, temp, /private/tmp, and any
// explicitly approved extraWriteRoots while preserving .git and credential
// protections. It also returns cache environment overrides and any degradation warning.
func buildSandboxedShellCommand(ctx context.Context, root, cwd, command string, sandbox bool, extraWriteRoots []string) (*exec.Cmd, []string, string) {
	shell := resolveUnixShell()
	return buildSandboxedExecCommand(ctx, root, cwd, []string{shell, "-c", command}, sandbox, extraWriteRoots)
}

func buildSandboxedExecCommand(ctx context.Context, root, cwd string, argv []string, sandbox bool, extraWriteRoots []string) (*exec.Cmd, []string, string) {
	if len(argv) == 0 {
		shell := resolveUnixShell()
		argv = []string{shell, "-c", ""}
	}
	if !sandbox {
		cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
		cmd.Dir = cwd
		return cmd, nil, ""
	}
	if _, err := os.Stat("/usr/bin/sandbox-exec"); err != nil {
		cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
		cmd.Dir = cwd
		return cmd, nil, "macOS /usr/bin/sandbox-exec is unavailable; command ran unsandboxed."
	}
	profile := buildDarwinSandboxProfile(root, extraWriteRoots)
	sbArgs := make([]string, 0, 2+len(argv))
	sbArgs = append(sbArgs, "-p", profile)
	sbArgs = append(sbArgs, argv...)
	cmd := exec.CommandContext(ctx, "/usr/bin/sandbox-exec", sbArgs...)
	cmd.Dir = cwd
	return cmd, sandboxCacheEnv(), ""
}

func buildDarwinSandboxProfile(root string, extraWriteRoots []string) string {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		absRoot = root
	}
	if real, err := filepath.EvalSymlinks(absRoot); err == nil {
		absRoot = real
	}
	tmpDir := os.TempDir()
	if real, err := filepath.EvalSymlinks(tmpDir); err == nil {
		tmpDir = real
	}
	homeDir, _ := os.UserHomeDir()
	if homeDir != "" {
		if real, err := filepath.EvalSymlinks(homeDir); err == nil {
			homeDir = real
		}
		homeDir = filepath.Clean(homeDir)
	}
	esc := func(p string) string {
		p = strings.ReplaceAll(p, `\`, `\\`)
		return strings.ReplaceAll(p, `"`, `\"`)
	}

	cfgDir, _ := os.UserConfigDir()
	if cfgDir != "" {
		if real, err := filepath.EvalSymlinks(cfgDir); err == nil {
			cfgDir = real
		}
		cfgDir = filepath.Clean(cfgDir)
	}
	isProtectedExtraPath := func(target string) bool {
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
			for _, rel := range []string{".ssh", ".aws", ".gnupg", ".kube", ".docker", ".config/gcloud", ".config/gh", ".netrc", ".npmrc", ".pypirc"} {
				if within(filepath.Join(homeDir, rel), target) {
					return true
				}
			}
		}
		if cfgDir != "" && within(filepath.Join(cfgDir, "Dodo"), target) {
			return true
		}
		return false
	}

	var allowExtras strings.Builder
	var denyExtraGit strings.Builder
	seenAllow := map[string]bool{
		filepath.Clean(absRoot): true,
		filepath.Clean(tmpDir):  true,
	}
	// macOS os.TempDir() points at /var/folders/...; many build tools and scripts
	// also write to /tmp (symlink -> /private/tmp). Allow /private/tmp explicitly.
	privateTmp := "/private/tmp"
	if real, err := filepath.EvalSymlinks(privateTmp); err == nil && real != "" {
		privateTmp = filepath.Clean(real)
	}
	if !seenAllow[privateTmp] {
		seenAllow[privateTmp] = true
		fmt.Fprintf(&allowExtras, "  (subpath \"%s\")\n", esc(privateTmp))
	}
	for _, raw := range extraWriteRoots {
		p := strings.TrimSpace(raw)
		if p == "" {
			continue
		}
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
		p = filepath.Clean(p)
		if real, err := filepath.EvalSymlinks(p); err == nil && real != "" {
			p = filepath.Clean(real)
		}
		if p == "/" || p == "." || (homeDir != "" && p == homeDir) || isProtectedExtraPath(p) {
			continue
		}
		info, statErr := os.Stat(p)
		if statErr == nil && info.IsDir() {
			if !seenAllow[p] {
				seenAllow[p] = true
				fmt.Fprintf(&allowExtras, "  (subpath \"%s\")\n", esc(p))
				fmt.Fprintf(&denyExtraGit, "(deny file-write* (subpath \"%s/.git\"))\n", esc(p))
			}
			continue
		}
		// Target is a file (existing or not yet created): allow its immediate
		// parent directory only when it is not "/", $HOME, or a protected dir;
		// otherwise restrict to the exact literal file path.
		parent := filepath.Dir(p)
		if realParent, err := filepath.EvalSymlinks(parent); err == nil && realParent != "" {
			parent = filepath.Clean(realParent)
		}
		if parent != "/" && parent != "." && (homeDir == "" || parent != homeDir) && !isProtectedExtraPath(parent) {
			if !seenAllow[parent] {
				seenAllow[parent] = true
				fmt.Fprintf(&allowExtras, "  (subpath \"%s\")\n", esc(parent))
				fmt.Fprintf(&denyExtraGit, "(deny file-write* (subpath \"%s/.git\"))\n", esc(parent))
			}
		} else if !seenAllow["lit:"+p] {
			seenAllow["lit:"+p] = true
			fmt.Fprintf(&allowExtras, "  (literal \"%s\")\n", esc(p))
		}
	}

	return fmt.Sprintf(`(version 1)
(allow default)
(deny file-write*)
(allow file-write*
  (subpath "%s")
  (subpath "%s")
%s  (literal "/dev/null")
  (literal "/dev/tty"))
(deny file-write* (subpath "%s/.git"))
%s(deny file-write* (regex #"(^|/)\.git(/|$)"))
%s`, esc(absRoot), esc(tmpDir), allowExtras.String(), esc(absRoot), denyExtraGit.String(), credentialReadDenies(esc))
}

// credentialReadDenies blocks sandboxed commands from reading common credential
// stores in the user's home directory (SSH keys, cloud CLIs, GPG, Dodo's own
// agent secrets), which a prompt-injected command could otherwise exfiltrate.
func credentialReadDenies(esc func(string) string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	if real, err := filepath.EvalSymlinks(home); err == nil {
		home = real
	}
	var b strings.Builder
	for _, rel := range []string{".ssh", ".aws", ".gnupg", ".kube", ".docker", ".config/gcloud", ".config/gh", ".netrc", ".npmrc", ".pypirc"} {
		fmt.Fprintf(&b, "(deny file-read* (subpath \"%s\"))\n", esc(filepath.Join(home, rel)))
	}
	if cfgDir, err := os.UserConfigDir(); err == nil {
		if real, err := filepath.EvalSymlinks(cfgDir); err == nil {
			cfgDir = real
		}
		fmt.Fprintf(&b, "(deny file-read* (subpath \"%s\"))\n", esc(filepath.Join(cfgDir, "Dodo")))
	}
	return b.String()
}
