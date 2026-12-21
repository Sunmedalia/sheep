package config

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const (
	ScriptModeOnce    = "once"
	ScriptModeService = "service"
	ScriptModePopup   = "popup"
)

// ProjectScript defines a reusable project shortcut command (e.g. dev, test, lint).
// In JSON/JSONC it supports both string shorthand ("test": "go test ./...") and
// full object form ("dev": {"cmd": "pnpm dev", "mode": "service", "cwd": "web"}).
type ProjectScript struct {
	Cmd         string            `json:"cmd"`
	CWD         string            `json:"cwd,omitempty"`
	Env         map[string]string `json:"env,omitempty"`
	Mode        string            `json:"mode,omitempty"` // "once" (default) | "service" | "popup"
	Title       string            `json:"title,omitempty"`
	Description string            `json:"description,omitempty"`
	AutoFocus   *bool             `json:"autoFocus,omitempty"`
}

// UnmarshalJSON accepts either a plain command string or a full script object.
func (s *ProjectScript) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if strings.HasPrefix(trimmed, "\"") {
		var cmd string
		if err := json.Unmarshal(data, &cmd); err != nil {
			return err
		}
		*s = ProjectScript{Cmd: cmd}
		return nil
	}
	type alias ProjectScript
	var aux alias
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	*s = ProjectScript(aux)
	return nil
}

// EffectiveMode returns the normalized script execution mode ("once", "service", or "popup").
func (s ProjectScript) EffectiveMode() string {
	switch strings.ToLower(strings.TrimSpace(s.Mode)) {
	case ScriptModeService:
		return ScriptModeService
	case ScriptModePopup:
		return ScriptModePopup
	default:
		return ScriptModeOnce
	}
}

// EffectiveTitle returns the pane title used when running this script in a pane.
func (s ProjectScript) EffectiveTitle(name string) string {
	if t := strings.TrimSpace(s.Title); t != "" {
		return t
	}
	return "script:" + strings.TrimSpace(name)
}

// Clone returns a deep copy of s.
func (s ProjectScript) Clone() ProjectScript {
	out := s
	if len(s.Env) > 0 {
		out.Env = cloneStrMap(s.Env)
	}
	if s.AutoFocus != nil {
		v := *s.AutoFocus
		out.AutoFocus = &v
	}
	return out
}

func cloneScriptsMap(in map[string]ProjectScript) map[string]ProjectScript {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]ProjectScript, len(in))
	for k, v := range in {
		out[k] = v.Clone()
	}
	return out
}

// ValidateProjectScripts validates all configured project scripts.
func ValidateProjectScripts(scripts map[string]ProjectScript) error {
	for name, sc := range scripts {
		if strings.TrimSpace(name) == "" {
			return fmt.Errorf("scripts: script name must not be empty")
		}
		if strings.TrimSpace(sc.Cmd) == "" {
			return fmt.Errorf("scripts.%s: cmd must not be empty", name)
		}
		switch strings.ToLower(strings.TrimSpace(sc.Mode)) {
		case "", ScriptModeOnce, ScriptModeService, ScriptModePopup:
		default:
			return fmt.Errorf("scripts.%s: invalid mode %q (expected once, service, or popup)", name, sc.Mode)
		}
		if cwd := strings.TrimSpace(sc.CWD); cwd != "" && !filepath.IsAbs(cwd) {
			norm := strings.ReplaceAll(cwd, "\\", "/")
			for _, seg := range strings.Split(norm, "/") {
				if seg == ".." {
					return fmt.Errorf("scripts.%s: cwd %q must not contain '..' path traversal", name, cwd)
				}
			}
		}
	}
	return nil
}

// DiscoveredScript represents a read-only script discovered from project files
// such as package.json or Makefile.
type DiscoveredScript struct {
	Name        string
	Script      ProjectScript
	Source      string // "package.json" | "Makefile"
	Description string
}

var (
	makeTargetLineRe          = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9_.-]*)\s*:([^=]|$)`)
	safeDiscoveredPkgScriptRe = regexp.MustCompile(`^[A-Za-z0-9@_./:-][A-Za-z0-9@_./:+-]*$`)
)

// DiscoverProjectScripts performs fast, read-only discovery of scripts from
// package.json and Makefile in workspaceRoot.
func DiscoverProjectScripts(workspaceRoot string) []DiscoveredScript {
	root := strings.TrimSpace(workspaceRoot)
	if root == "" {
		return nil
	}
	seen := map[string]bool{}
	var out []DiscoveredScript

	// 1. package.json scripts
	pkgPath := filepath.Join(root, "package.json")
	if data, err := os.ReadFile(pkgPath); err == nil {
		var pkg struct {
			Scripts map[string]string `json:"scripts"`
		}
		if json.Unmarshal(data, &pkg) == nil && len(pkg.Scripts) > 0 {
			runner := detectNodeScriptRunner(root)
			names := make([]string, 0, len(pkg.Scripts))
			for k := range pkg.Scripts {
				names = append(names, k)
			}
			sort.Strings(names)
			for _, name := range names {
				rawCmd := strings.TrimSpace(pkg.Scripts[name])
				if rawCmd == "" || !safeDiscoveredPkgScriptRe.MatchString(name) {
					continue
				}
				seen[name] = true
				mode := inferDiscoveredScriptMode(name)
				out = append(out, DiscoveredScript{
					Name: name,
					Script: ProjectScript{
						Cmd:         runner + " " + name,
						Mode:        mode,
						Description: rawCmd,
					},
					Source:      "package.json",
					Description: rawCmd,
				})
			}
		}
	}

	// 2. Makefile / GNUmakefile targets
	for _, mf := range []string{"Makefile", "GNUmakefile", "makefile"} {
		mfPath := filepath.Join(root, mf)
		f, err := os.Open(mfPath)
		if err != nil {
			continue
		}
		var targets []string
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			line := sc.Text()
			if line == "" || strings.HasPrefix(line, "\t") || strings.HasPrefix(line, " ") || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ".") {
				continue
			}
			m := makeTargetLineRe.FindStringSubmatch(line)
			if len(m) < 2 {
				continue
			}
			target := m[1]
			if seen[target] {
				continue
			}
			seen[target] = true
			targets = append(targets, target)
		}
		_ = f.Close()
		sort.Strings(targets)
		for _, target := range targets {
			out = append(out, DiscoveredScript{
				Name: target,
				Script: ProjectScript{
					Cmd:         "make " + target,
					Mode:        inferDiscoveredScriptMode(target),
					Description: "Makefile target",
				},
				Source:      mf,
				Description: "Makefile target",
			})
		}
		break
	}

	return out
}

func detectNodeScriptRunner(root string) string {
	for _, cand := range []struct {
		file   string
		runner string
	}{
		{"pnpm-lock.yaml", "pnpm run"},
		{"yarn.lock", "yarn"},
		{"bun.lock", "bun run"},
		{"bun.lockb", "bun run"},
	} {
		if _, err := os.Stat(filepath.Join(root, cand.file)); err == nil {
			return cand.runner
		}
	}
	return "npm run"
}

func inferDiscoveredScriptMode(name string) string {
	low := strings.ToLower(strings.TrimSpace(name))
	switch {
	case low == "dev", low == "serve", low == "start", low == "watch", low == "preview",
		strings.HasPrefix(low, "dev:"), strings.HasPrefix(low, "watch:"), strings.HasPrefix(low, "serve:"):
		return ScriptModeService
	default:
		return ScriptModeOnce
	}
}
