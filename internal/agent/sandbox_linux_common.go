package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

type linuxBwrapProbeResult struct {
	path      string
	available bool
	reason    string
	transient bool
}

var (
	linuxBwrapMu      sync.Mutex
	linuxBwrapProbeMu sync.Mutex
	linuxBwrapProbed  bool
	linuxBwrapResult  linuxBwrapProbeResult

	// linuxBwrapProbeOverride allows deterministic unit tests without invoking bwrap.
	linuxBwrapProbeOverride func() linuxBwrapProbeResult
)

func resetLinuxBwrapProbeForTest() {
	linuxBwrapMu.Lock()
	linuxBwrapProbed = false
	linuxBwrapResult = linuxBwrapProbeResult{}
	linuxBwrapMu.Unlock()
}

func probeLinuxBwrap() linuxBwrapProbeResult {
	linuxBwrapMu.Lock()
	if linuxBwrapProbed {
		res := linuxBwrapResult
		linuxBwrapMu.Unlock()
		return res
	}
	linuxBwrapMu.Unlock()

	linuxBwrapProbeMu.Lock()
	defer linuxBwrapProbeMu.Unlock()

	linuxBwrapMu.Lock()
	if linuxBwrapProbed {
		res := linuxBwrapResult
		linuxBwrapMu.Unlock()
		return res
	}
	override := linuxBwrapProbeOverride
	linuxBwrapMu.Unlock()

	var res linuxBwrapProbeResult
	if override != nil {
		res = override()
	} else {
		res = runLinuxBwrapProbe()
	}

	if !res.transient {
		linuxBwrapMu.Lock()
		if !linuxBwrapProbed {
			linuxBwrapResult = res
			linuxBwrapProbed = true
		} else {
			res = linuxBwrapResult
		}
		linuxBwrapMu.Unlock()
	}
	return res
}

func runLinuxBwrapProbe() linuxBwrapProbeResult {
	bwrapPath, err := exec.LookPath("bwrap")
	if err != nil || bwrapPath == "" {
		return linuxBwrapProbeResult{
			available: false,
			reason:    "bubblewrap (bwrap) was not found in PATH on Linux",
		}
	}
	probeArgs := []string{"--die-with-parent", "--ro-bind", "/", "/", "--dev", "/dev", "--proc", "/proc", "--"}
	if truePath, terr := exec.LookPath("true"); terr == nil && truePath != "" {
		probeArgs = append(probeArgs, truePath)
	} else {
		probeArgs = append(probeArgs, ResolveUnixShell(), "-c", "true")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bwrapPath, probeArgs...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if rerr := cmd.Run(); rerr != nil {
		detail := firstNonEmptyLine(stderr.String())
		if detail == "" {
			detail = rerr.Error()
		}
		if len(detail) > 160 {
			detail = detail[:160] + "..."
		}
		return linuxBwrapProbeResult{
			path:      bwrapPath,
			available: false,
			transient: errors.Is(rerr, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded),
			reason:    fmt.Sprintf("bubblewrap (bwrap) cannot create user namespaces in this environment (%s)", detail),
		}
	}
	return linuxBwrapProbeResult{
		path:      bwrapPath,
		available: true,
	}
}

func firstNonEmptyLine(s string) string {
	for _, line := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		if t := strings.TrimSpace(line); t != "" {
			return t
		}
	}
	return ""
}

// LinuxSandboxStatus returns a concise single-line summary of Linux bubblewrap
// sandbox availability (used by SystemInfo). On non-Linux platforms it returns "".
func LinuxSandboxStatus() string {
	if runtime.GOOS != "linux" {
		return ""
	}
	res := probeLinuxBwrap()
	if res.available {
		return "bwrap active (" + res.path + ")"
	}
	return "bwrap unavailable (" + res.reason + ")"
}

// buildLinuxBwrapArgsForArgv constructs bubblewrap CLI arguments that restrict
// writes to root, temp, and approved extraWriteRoots while protecting .git and
// both directory- and file-based credential stores in $HOME / $XDG_CONFIG_HOME.
func buildLinuxBwrapArgsForArgv(root, cwd string, argv []string, extraWriteRoots []string) []string {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		absRoot = root
	}
	if real, err := filepath.EvalSymlinks(absRoot); err == nil && real != "" {
		absRoot = real
	}
	absRoot = filepath.Clean(absRoot)

	tmpDir := os.TempDir()
	if real, err := filepath.EvalSymlinks(tmpDir); err == nil && real != "" {
		tmpDir = real
	}
	tmpDir = filepath.Clean(tmpDir)

	homeDir, _ := os.UserHomeDir()
	if homeDir != "" {
		if real, err := filepath.EvalSymlinks(homeDir); err == nil && real != "" {
			homeDir = real
		}
		homeDir = filepath.Clean(homeDir)
	}
	cfgDir, _ := os.UserConfigDir()
	if cfgDir != "" {
		if real, err := filepath.EvalSymlinks(cfgDir); err == nil && real != "" {
			cfgDir = real
		}
		cfgDir = filepath.Clean(cfgDir)
	}

	args := []string{
		"--die-with-parent",
		"--ro-bind", "/", "/",
		"--dev", "/dev",
		"--proc", "/proc",
		"--bind", absRoot, absRoot,
		"--bind", tmpDir, tmpDir,
	}
	seen := map[string]bool{
		absRoot: true,
		tmpDir:  true,
	}
	if !seen["/tmp"] {
		if st, err := os.Stat("/tmp"); err == nil && st.IsDir() {
			seen["/tmp"] = true
			args = append(args, "--bind", "/tmp", "/tmp")
		}
	}

	// Keep .git read-only inside workspace if present.
	gitDir := filepath.Join(absRoot, ".git")
	if _, err := os.Stat(gitDir); err == nil {
		args = append(args, "--ro-bind", gitDir, gitDir)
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
		if p == "/" || p == "." || (homeDir != "" && p == homeDir) || isProtectedSandboxExtraPath(p, homeDir, cfgDir) {
			continue
		}
		target := p
		if info, err := os.Stat(p); err != nil || !info.IsDir() {
			parent := filepath.Dir(p)
			realParent, rerr := filepath.EvalSymlinks(parent)
			if rerr != nil || realParent == "" {
				continue
			}
			parent = filepath.Clean(realParent)
			if parent == "/" || parent == "." || (homeDir != "" && parent == homeDir) || isProtectedSandboxExtraPath(parent, homeDir, cfgDir) {
				continue
			}
			target = parent
		}
		if seen[target] {
			continue
		}
		if _, err := os.Stat(target); err == nil {
			seen[target] = true
			args = append(args, "--bind", target, target)
			extGit := filepath.Join(target, ".git")
			if _, gerr := os.Stat(extGit); gerr == nil {
				args = append(args, "--ro-bind", extGit, extGit)
			}
		}
	}

	// Mask common user credential directories with empty tmpfs mounts and
	// credential files (.netrc, .npmrc, .pypirc) with /dev/null read-only binds.
	if homeDir != "" {
		for _, rel := range sandboxCredentialDirs {
			cand := filepath.Join(homeDir, rel)
			if info, err := os.Stat(cand); err == nil {
				if info.IsDir() {
					args = append(args, "--tmpfs", cand)
				} else if info.Mode().IsRegular() {
					args = append(args, "--ro-bind", "/dev/null", cand)
				}
			}
		}
	}
	if cfgDir != "" {
		maskedCfg := map[string]bool{}
		for _, sub := range []string{"Dodo", "dodo"} {
			dodoCfg := filepath.Join(cfgDir, sub)
			if info, err := os.Stat(dodoCfg); err == nil && info.IsDir() {
				canon := filepath.Clean(dodoCfg)
				if real, rerr := filepath.EvalSymlinks(dodoCfg); rerr == nil && real != "" {
					canon = filepath.Clean(real)
				}
				if !maskedCfg[canon] {
					maskedCfg[canon] = true
					args = append(args, "--tmpfs", canon)
				}
			}
		}
	}

	if cwd != "" {
		args = append(args, "--chdir", cwd)
	}
	args = append(args, "--")
	args = append(args, argv...)
	return args
}
