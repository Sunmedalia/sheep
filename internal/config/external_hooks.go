package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"dodo/internal/filelock"
	"dodo/internal/terminal"
	"dodo/internal/toolpath"
)

var hookFileMu sync.Mutex

const dodoHookCmdMarker = "hook emit --agent"

// ExternalHarnessStatus describes an external AI CLI harness detected on this
// machine along with its Dodo hook installation status.
type ExternalHarnessStatus struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Detected     bool     `json:"detected"`
	BinaryPath   string   `json:"binaryPath,omitempty"`
	ConfigDirHit bool     `json:"configDirHit,omitempty"`
	SupportsHook bool     `json:"supportsHook"`
	Hooked       bool     `json:"hooked"`
	NeedsRepair  bool     `json:"needsRepair,omitempty"`
	HookEvents   []string `json:"hookEvents,omitempty"`
	HookIssues   []string `json:"hookIssues,omitempty"`
	SettingsPath string   `json:"settingsPath,omitempty"`
	Scope        string   `json:"scope,omitempty"` // "user" | "project"
	Note         string   `json:"note,omitempty"`
}

// HarnessDetectOptions controls how installed external harnesses and their
// hook configuration files are probed.
type HarnessDetectOptions struct {
	ProjectDir string
	Project    bool
	ExtraPaths []string
	HomeDir    string
	LookPath   func(name string) (string, error)
}

// ExternalHookInspection reports detailed health and diagnostic state for
// Dodo-managed hooks installed in a harness's settings file.
type ExternalHookInspection struct {
	Agent         string   `json:"agent"`
	Path          string   `json:"path"`
	Exists        bool     `json:"exists"`
	Installed     bool     `json:"installed"`
	Events        []string `json:"events,omitempty"`
	Commands      []string `json:"commands,omitempty"`
	MissingEvents []string `json:"missingEvents,omitempty"`
	Issues        []string `json:"issues,omitempty"`
	NeedsRepair   bool     `json:"needsRepair,omitempty"`
}

// InstallHookResult summarizes the result of installing or upgrading Dodo
// hooks in an external harness's settings file.
type InstallHookResult struct {
	Agent            string
	Path             string
	Binary           string
	Added            int
	Updated          int
	AddedEvents      []string
	UpdatedEvents    []string
	AlreadyInstalled bool
	Preview          string
}

// RemovedHookEntry describes a single Dodo-managed hook entry removed (or
// planned for removal) from an external agent's configuration file.
type RemovedHookEntry struct {
	Event   string `json:"event"`
	Command string `json:"command"`
}

// UninstallHookResult summarizes the result of removing (or planning to remove)
// Dodo hooks from an external harness's settings file.
type UninstallHookResult struct {
	Agent           string             `json:"agent"`
	Path            string             `json:"path"`
	Removed         int                `json:"removed"`
	RemovedEntries  []RemovedHookEntry `json:"removedEntries,omitempty"`
	RemovedEvents   []string           `json:"removedEvents,omitempty"`
	SkippedCombined int                `json:"skippedCombined,omitempty"`
	PreservedUser   bool               `json:"preservedUser,omitempty"`
	NotFound        bool               `json:"notFound,omitempty"`
	DryRun          bool               `json:"dryRun,omitempty"`
}

type externalHarnessSpec struct {
	id           string
	binaries     []string
	userDir      string // relative to home dir, e.g. ".claude"
	supportsHook bool
	note         string
}

var externalHarnessSpecs = []externalHarnessSpec{
	{
		id:           "claude",
		binaries:     []string{"claude", "claude-code"},
		userDir:      ".claude",
		supportsHook: true,
	},
	{
		id:           "gemini",
		binaries:     []string{"gemini", "gemini-cli"},
		userDir:      ".gemini",
		supportsHook: true,
	},
	{
		id:           "codex",
		binaries:     []string{"codex", "openai-codex"},
		userDir:      ".codex",
		supportsHook: true,
	},
	{
		id:           "cursor",
		binaries:     []string{"cursor-agent", "cursor"},
		userDir:      ".cursor",
		supportsHook: true,
	},
	{
		id:           "opencode",
		binaries:     []string{"opencode"},
		userDir:      filepath.Join(".config", "opencode"),
		supportsHook: true,
	},
	{
		id:           "pi",
		binaries:     []string{"pi"},
		userDir:      filepath.Join(".pi", "agent"),
		supportsHook: true,
	},
	{
		id:           "agy",
		binaries:     []string{"agy", "antigravity"},
		userDir:      filepath.Join(".gemini", "config"),
		supportsHook: true,
	},
	{
		id:       "goose",
		binaries: []string{"goose"},
		note:     "Run in Terminal pane; report status via dodo hook emit --agent goose",
	},
	{
		id:       "aider",
		binaries: []string{"aider", "aider-chat"},
		note:     "Run in Terminal pane; report status via dodo hook emit --agent aider",
	},
	{
		id:       "qwen",
		binaries: []string{"qwen", "qwen-code"},
		note:     "Run in Terminal pane; report status via dodo hook emit --agent qwen",
	},
	{
		id:       "kimi",
		binaries: []string{"kimi", "kimi-cli"},
		note:     "Run in Terminal pane; report status via dodo hook emit --agent kimi",
	},
	{
		id:       "cline",
		binaries: []string{"cline"},
		note:     "Run in Terminal pane; report status via dodo hook emit --agent cline",
	},
	{
		id:       "amp",
		binaries: []string{"amp"},
		note:     "Run in Terminal pane; report status via dodo hook emit --agent amp",
	},
	{
		id:       "kiro",
		binaries: []string{"kiro-cli", "kiro"},
		note:     "Run in Terminal pane; report status via dodo hook emit --agent kiro",
	},
	{
		id:       "copilot",
		binaries: []string{"copilot"},
		note:     "Run in Terminal pane; report status via dodo hook emit --agent copilot",
	},
	{
		id:       "droid",
		binaries: []string{"droid"},
		note:     "Run in Terminal pane; report status via dodo hook emit --agent droid",
	},
}

var claudeHookEvents = []string{
	"SessionStart",
	"UserPromptSubmit",
	"PreToolUse",
	"PostToolUse",
	"PostToolUseFailure",
	"PermissionRequest",
	"Notification",
	"Stop",
	"SessionEnd",
}

var geminiHookEvents = []string{
	"BeforeAgent",
	"BeforeTool",
	"AfterTool",
	"AfterAgent",
	"SessionEnd",
}

var codexHookEvents = []string{
	"SessionStart",
	"UserPromptSubmit",
	"PreToolUse",
	"PostToolUse",
	"Stop",
}

var agyHookEvents = []string{
	"SessionStart",
	"PreInvocation",
	"PreToolUse",
	"PostToolUse",
	"Stop",
}

var piHookEvents = []string{
	"session_start",
	"before_agent_start",
	"tool_call",
	"tool_execution_end",
	"ui_prompt_start",
	"agent_settled",
	"session_shutdown",
}

var opencodeHookEvents = []string{
	"tool.execute.before",
	"tool.execute.after",
	"session.idle",
	"session.error",
	"permission.asked",
	"file.edited",
}

// NormalizeHookAgentID canonicalizes an external harness ID that supports
// automatic Dodo hook installation.
func NormalizeHookAgentID(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "claude", "claude-code":
		return "claude", nil
	case "gemini", "gemini-cli":
		return "gemini", nil
	case "codex", "openai-codex":
		return "codex", nil
	case "cursor", "cursor-agent":
		return "cursor", nil
	case "agy", "antigravity":
		return "agy", nil
	case "pi", "pi-coding-agent":
		return "pi", nil
	case "opencode":
		return "opencode", nil
	default:
		return "", fmt.Errorf("unsupported agent %q (expected claude, gemini, codex, cursor, agy, pi, or opencode)", raw)
	}
}

// HookableHarnessIDs returns the ordered list of external harness IDs that
// support automatic Dodo hook installation.
func HookableHarnessIDs() []string {
	return []string{"claude", "gemini", "codex", "cursor", "opencode", "pi", "agy"}
}

// ExternalHookSettingsPath returns the settings file path for an external
// harness in either user scope or project scope.
func ExternalHookSettingsPath(agentID string, project bool, projectDir, homeDir string) (string, error) {
	id, err := NormalizeHookAgentID(agentID)
	if err != nil {
		return "", err
	}
	if project {
		base := strings.TrimSpace(projectDir)
		if base == "" {
			base, err = os.Getwd()
			if err != nil {
				return "", err
			}
		}
		switch id {
		case "claude":
			return filepath.Join(base, ".claude", "settings.local.json"), nil
		case "gemini":
			return filepath.Join(base, ".gemini", "settings.json"), nil
		case "codex":
			return filepath.Join(base, ".codex", "hooks.json"), nil
		case "cursor":
			return filepath.Join(base, ".cursor", "hooks.json"), nil
		case "agy":
			return filepath.Join(base, ".agents", "hooks.json"), nil
		case "pi":
			return filepath.Join(base, ".pi", "extensions", "dodo-hook.js"), nil
		case "opencode":
			return filepath.Join(base, ".opencode", "plugins", "dodo-hook.js"), nil
		}
	}
	home := strings.TrimSpace(homeDir)
	if home == "" {
		home, err = os.UserHomeDir()
		if err != nil {
			return "", err
		}
	}
	switch id {
	case "claude":
		return filepath.Join(home, ".claude", "settings.json"), nil
	case "gemini":
		return filepath.Join(home, ".gemini", "settings.json"), nil
	case "codex":
		return filepath.Join(home, ".codex", "hooks.json"), nil
	case "cursor":
		return filepath.Join(home, ".cursor", "hooks.json"), nil
	case "agy":
		return filepath.Join(home, ".gemini", "config", "hooks.json"), nil
	case "pi":
		return filepath.Join(home, ".pi", "agent", "extensions", "dodo-hook.js"), nil
	case "opencode":
		return filepath.Join(home, ".config", "opencode", "plugins", "dodo-hook.js"), nil
	default:
		return "", fmt.Errorf("unsupported agent %q", agentID)
	}
}

// LaunchableHarnesses merges user and workspace hooks, keeping only resolved
// direct executables (skipping Windows batch shims that ConPTY cannot spawn).
func LaunchableHarnesses(root string, extraPaths []string, resolver *toolpath.Resolver, detect func(HarnessDetectOptions) []ExternalHarnessStatus) []ExternalHarnessStatus {
	if detect == nil {
		detect = DetectExternalHarnesses
	}
	var lookPath func(string) (string, error)
	if resolver != nil {
		lookPath = func(bin string) (string, error) {
			res, err := resolver.Resolve(toolpath.ResolveRequest{
				Primary:       toolpath.Candidate{Command: bin},
				DisallowBatch: true,
			})
			if err != nil {
				return "", err
			}
			return res.Path, nil
		}
	}
	var result []ExternalHarnessStatus
	seen := make(map[string]bool)
	for _, project := range []bool{false, true} {
		if project && root == "" {
			continue
		}
		for _, h := range detect(HarnessDetectOptions{
			ProjectDir: root,
			Project:    project,
			ExtraPaths: extraPaths,
			LookPath:   lookPath,
		}) {
			if !h.Hooked || seen[h.ID] || !filepath.IsAbs(h.BinaryPath) {
				continue
			}
			if runtime.GOOS == "windows" && toolpath.IsWindowsBatch(h.BinaryPath) {
				continue
			}
			seen[h.ID] = true
			result = append(result, h)
		}
	}
	return result
}

// DetectExternalHarnesses probes the local machine for installed external AI
// CLI harnesses and checks whether Dodo hooks are installed for each hookable
// harness in the requested scope.
func DetectExternalHarnesses(opts HarnessDetectOptions) []ExternalHarnessStatus {
	home := strings.TrimSpace(opts.HomeDir)
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	lookPath := opts.LookPath
	if lookPath == nil {
		lookPath = func(bin string) (string, error) {
			if p, err := exec.LookPath(bin); err == nil && p != "" {
				return p, nil
			}
			for _, dir := range opts.ExtraPaths {
				dir = expandTildePath(strings.TrimSpace(dir))
				if dir == "" {
					continue
				}
				cand := filepath.Join(dir, bin)
				if info, err := os.Stat(cand); err == nil && !info.IsDir() {
					return cand, nil
				}
			}
			return "", exec.ErrNotFound
		}
	}
	scope := "user"
	if opts.Project {
		scope = "project"
	}

	var hookable []ExternalHarnessStatus
	var others []ExternalHarnessStatus
	for _, spec := range externalHarnessSpecs {
		st := ExternalHarnessStatus{
			ID:           spec.id,
			Name:         terminal.AgentDisplayName(spec.id),
			SupportsHook: spec.supportsHook,
			Scope:        scope,
			Note:         spec.note,
		}
		for _, bin := range spec.binaries {
			if p, err := lookPath(bin); err == nil && p != "" {
				st.Detected = true
				st.BinaryPath = p
				break
			}
		}
		if home != "" && spec.userDir != "" {
			if info, err := os.Stat(filepath.Join(home, spec.userDir)); err == nil && info.IsDir() {
				st.ConfigDirHit = true
				if spec.supportsHook {
					st.Detected = true
				}
			}
		}
		if spec.supportsHook {
			if sp, err := ExternalHookSettingsPath(spec.id, opts.Project, opts.ProjectDir, home); err == nil {
				st.SettingsPath = sp
				insp := inspectExternalHookWithLookPath(spec.id, sp, lookPath)
				st.Hooked = insp.Installed
				st.NeedsRepair = insp.NeedsRepair
				st.HookEvents = insp.Events
				st.HookIssues = insp.Issues
			}
			hookable = append(hookable, st)
		} else if st.Detected {
			others = append(others, st)
		}
	}

	// Keep hookable harnesses at the top: hooked first, then detected, then not found.
	rank := func(s ExternalHarnessStatus) int {
		if s.Hooked {
			return 0
		}
		if s.Detected {
			return 1
		}
		return 2
	}
	sort.SliceStable(hookable, func(i, j int) bool {
		return rank(hookable[i]) < rank(hookable[j])
	})
	return append(hookable, others...)
}

// ResolveHookBinary keeps Pi installs portable. Managed panes supply
// DODO_CLI at runtime even when the installing executable is outside PATH.
func ResolveHookBinary(agent, explicit string) (string, bool) {
	if id, _ := NormalizeHookAgentID(agent); id == "pi" && strings.TrimSpace(explicit) == "" {
		_, ok := ResolveDodoBinary(piBinaryOverride())
		return "dodo", ok
	}
	return ResolveDodoBinary(explicit)
}

// Match the default Pi adapter's runtime lookup. A running Dodo daemon
// injects its own executable into managed panes via DODO_CLI.
func piBinaryOverride() string {
	if bin := os.Getenv("DODO_CLI"); bin != "" {
		return bin
	}
	return os.Getenv("DODO_BIN")
}

// ResolveDodoBinary keeps PATH-based installs portable across upgrades.
// Fall back to the running executable for installations outside PATH.
func ResolveDodoBinary(explicit string) (string, bool) {
	return resolveDodoBinaryWith(explicit, os.Executable, exec.LookPath)
}

func resolveDodoBinaryWith(explicit string, execPathFn func() (string, error), lookPathFn func(string) (string, error)) (string, bool) {
	if bin := strings.TrimSpace(explicit); bin != "" {
		return bin, isBinaryResolvable(bin, lookPathFn)
	}
	if lookPathFn != nil {
		if p, err := lookPathFn("dodo"); err == nil && strings.TrimSpace(p) != "" {
			return "dodo", true
		}
	}
	if execPathFn != nil {
		if exe, err := execPathFn(); err == nil && strings.TrimSpace(exe) != "" {
			if !isTransientGoBinary(exe) {
				if info, err := os.Stat(exe); err == nil && !info.IsDir() {
					return exe, true
				}
			}
		}
	}
	return "dodo", false
}

func isTransientGoBinary(path string) bool {
	clean := filepath.Clean(path)
	low := strings.ToLower(clean)
	base := strings.ToLower(filepath.Base(clean))
	if strings.Contains(low, "go-build") {
		return true
	}
	if strings.HasSuffix(base, ".test") || strings.HasSuffix(base, ".test.exe") {
		return true
	}
	if strings.HasPrefix(base, "___go_build_") {
		return true
	}
	return false
}

func isBinaryResolvable(bin string, lookPathFn func(string) (string, error)) bool {
	b := strings.TrimSpace(bin)
	if b == "" {
		return false
	}
	if strings.ContainsRune(b, '/') || (filepath.Separator != '/' && strings.ContainsRune(b, filepath.Separator)) {
		_, err := exec.LookPath(b)
		return err == nil
	}
	if lookPathFn == nil {
		lookPathFn = exec.LookPath
	}
	p, err := lookPathFn(b)
	return err == nil && strings.TrimSpace(p) != ""
}

// formatShellBinary quotes binary when needed so it is safe as the leading
// command word in POSIX sh / cmd invocations.
func formatShellBinary(binary string) string {
	bin := strings.TrimSpace(binary)
	if bin == "" {
		bin = "dodo"
	}
	if strings.ContainsAny(bin, " \t'\"$&|;<>()\\`") {
		if strings.ContainsAny(bin, "`$") && !strings.ContainsRune(bin, '\'') {
			return "'" + bin + "'"
		}
		return fmt.Sprintf("%q", bin)
	}
	return bin
}

// DodoHookCommand formats the shell command that external agents invoke to emit
// hook events back to Dodo.
func DodoHookCommand(binary, agent string) string {
	return fmt.Sprintf("%s hook emit --agent %s", formatShellBinary(binary), agent)
}

// replaceShellCommandBinary replaces only the leading executable token of cmd
// with newBinary, preserving any user-supplied flags or arguments verbatim.
func replaceShellCommandBinary(cmd, newBinary string) string {
	trimmed := strings.TrimSpace(cmd)
	if trimmed == "" {
		return cmd
	}
	wantBin := strings.TrimSpace(newBinary)
	if wantBin == "" {
		wantBin = "dodo"
	}
	if ExtractShellCommandBinary(trimmed) == wantBin {
		return cmd
	}
	return formatShellBinary(wantBin) + skipShellWord(trimmed)
}

// ExtractShellCommandBinary extracts and unquotes the leading executable word
// from a shell command string.
func ExtractShellCommandBinary(cmd string) string {
	s := strings.TrimSpace(cmd)
	if s == "" {
		return ""
	}
	i := 0
	inDouble := false
	inSingle := false
	escaped := false
	var sb strings.Builder
	for i < len(s) {
		c := s[i]
		if escaped {
			sb.WriteByte(c)
			escaped = false
			i++
			continue
		}
		if inSingle {
			if c == '\'' {
				inSingle = false
			} else {
				sb.WriteByte(c)
			}
			i++
			continue
		}
		if inDouble {
			if c == '\\' {
				escaped = true
			} else if c == '"' {
				inDouble = false
			} else {
				sb.WriteByte(c)
			}
			i++
			continue
		}
		switch c {
		case '\\':
			escaped = true
			i++
		case '"':
			inDouble = true
			i++
		case '\'':
			inSingle = true
			i++
		case ' ', '\t':
			return sb.String()
		default:
			sb.WriteByte(c)
			i++
		}
	}
	return sb.String()
}

// InspectExternalHook inspects the settings file for agentID and reports
// whether Dodo hooks are installed, which events/commands were found, and any
// configuration issues (such as invalid Claude matchers or an unresolvable
// dodo binary path).
func InspectExternalHook(agentID, path string) ExternalHookInspection {
	return inspectExternalHookWithLookPath(agentID, path, exec.LookPath)
}

func inspectExternalHookWithLookPath(agentID, path string, lookPathFn func(string) (string, error)) ExternalHookInspection {
	insp := ExternalHookInspection{
		Agent: agentID,
		Path:  path,
	}
	if strings.TrimSpace(path) == "" {
		return insp
	}
	id, err := NormalizeHookAgentID(agentID)
	if err == nil {
		insp.Agent = id
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return insp
	}
	insp.Exists = true
	content := string(data)
	if id == "" {
		insp.Installed = strings.Contains(content, dodoHookCmdMarker) && strings.Contains(content, agentID)
		return insp
	}

	if id == "codex" && isCodexTOMLPath(path) {
		ranges := findTopLevelCodexNotify(content)
		lines := strings.Split(content, "\n")
		for _, r := range ranges {
			if r.kind != codexNotifyStandaloneDodo && r.kind != codexNotifyCompositeDodo {
				continue
			}
			insp.Installed = true
			insp.Events = appendUniqueStr(insp.Events, "notify")
			if args, ok := extractCodexNotifyArgs(lines, r); ok && len(args) > 0 {
				insp.Commands = appendUniqueStr(insp.Commands, strings.Join(args, " "))
				if r.kind == codexNotifyStandaloneDodo && !isBinaryResolvable(args[0], lookPathFn) {
					insp.Issues = appendUniqueStr(insp.Issues, fmt.Sprintf("dodo binary %q not found in PATH", args[0]))
					insp.NeedsRepair = true
				}
			}
		}
		return insp
	}

	if id == "pi" || id == "opencode" {
		return inspectManagedJSHookFile(id, path, content, lookPathFn)
	}

	if id == "agy" {
		return inspectAGYHookFile(path, data, content, lookPathFn)
	}

	root, err := unmarshalHookJSONObject(path, data)
	if err != nil {
		if isDodoHookCmd(content, id) {
			insp.Installed = true
			insp.Issues = appendUniqueStr(insp.Issues, "settings file is not valid JSON")
			insp.NeedsRepair = true
		}
		return insp
	}
	hooksObj, _ := root["hooks"].(map[string]any)
	if hooksObj == nil {
		return insp
	}

	eventOrder := orderedHookEventKeys(hooksObj, id)
	hasInvalidClaudeMatcher := false
	missingCodexSessionMatcher := false
	for _, ev := range eventOrder {
		list, ok := hooksObj[ev].([]any)
		if !ok {
			continue
		}
		for _, item := range list {
			cmds, badMatcher := inspectHookEntryDodo(item, id)
			if len(cmds) > 0 {
				insp.Installed = true
				insp.Events = appendUniqueStr(insp.Events, ev)
				if id == "codex" && ev == "SessionStart" {
					if m, ok := item.(map[string]any); ok && isStandaloneDodoHookEntry(m, id) {
						if matcher, _ := m["matcher"].(string); strings.TrimSpace(matcher) == "" {
							missingCodexSessionMatcher = true
						}
					}
				}
				for _, c := range cmds {
					insp.Commands = appendUniqueStr(insp.Commands, c)
					if isStandaloneDodoHookCmd(c, id) {
						bin := ExtractShellCommandBinary(c)
						if !isBinaryResolvable(bin, lookPathFn) {
							insp.Issues = appendUniqueStr(insp.Issues, fmt.Sprintf("dodo binary %q not found in PATH", bin))
							insp.NeedsRepair = true
						}
					}
				}
			}
			if badMatcher {
				hasInvalidClaudeMatcher = true
			}
		}
	}
	if !insp.Installed {
		return insp
	}
	if hasInvalidClaudeMatcher {
		insp.Issues = appendUniqueStr(insp.Issues, `invalid Claude matcher "*" (breaks regex matching; repair removes matcher)`)
		insp.NeedsRepair = true
	}
	if missingCodexSessionMatcher {
		insp.Issues = appendUniqueStr(insp.Issues, `Codex SessionStart hook missing matcher ".*" (repair adds matcher so startup/resume triggers fire)`)
		insp.NeedsRepair = true
	}
	expected := expectedHookEvents(id)
	foundSet := make(map[string]bool, len(insp.Events))
	for _, ev := range insp.Events {
		foundSet[ev] = true
	}
	for _, ev := range expected {
		if !foundSet[ev] {
			insp.MissingEvents = append(insp.MissingEvents, ev)
		}
	}
	if len(insp.MissingEvents) > 0 {
		insp.Issues = appendUniqueStr(insp.Issues, "missing hook event(s): "+strings.Join(insp.MissingEvents, ", "))
		insp.NeedsRepair = true
	}
	return insp
}

func expectedHookEvents(agent string) []string {
	switch agent {
	case "claude":
		return claudeHookEvents
	case "gemini":
		return geminiHookEvents
	case "cursor":
		return []string{"beforeShellExecution", "afterFileEdit", "stop"}
	case "codex":
		return codexHookEvents
	case "agy":
		return agyHookEvents
	case "pi":
		return piHookEvents
	case "opencode":
		return opencodeHookEvents
	default:
		return nil
	}
}

func orderedHookEventKeys(hooksObj map[string]any, agent string) []string {
	seen := map[string]bool{}
	var out []string
	for _, ev := range expectedHookEvents(agent) {
		if _, ok := hooksObj[ev]; ok {
			out = append(out, ev)
			seen[ev] = true
		}
	}
	var extra []string
	for ev := range hooksObj {
		if !seen[ev] {
			extra = append(extra, ev)
		}
	}
	sort.Strings(extra)
	return append(out, extra...)
}

func isStandaloneDodoHookEntry(m map[string]any, agent string) bool {
	if sub, hasSub := m["hooks"].([]any); hasSub {
		if len(sub) == 0 {
			return false
		}
		for _, h := range sub {
			hm, ok := h.(map[string]any)
			if !ok {
				return false
			}
			cmd, _ := hm["command"].(string)
			if !isStandaloneDodoHookCmd(cmd, agent) {
				return false
			}
		}
		return true
	}
	cmd, _ := m["command"].(string)
	return isStandaloneDodoHookCmd(cmd, agent)
}

func inspectHookEntryDodo(item any, agent string) (cmds []string, invalidClaudeMatcher bool) {
	m, ok := item.(map[string]any)
	if !ok {
		return nil, false
	}
	if cmd, ok := m["command"].(string); ok && isDodoHookCmd(cmd, agent) {
		cmds = append(cmds, cmd)
	}
	if sub, ok := m["hooks"].([]any); ok {
		for _, h := range sub {
			if hm, ok := h.(map[string]any); ok {
				if cmd, ok := hm["command"].(string); ok && isDodoHookCmd(cmd, agent) {
					cmds = append(cmds, cmd)
				}
			}
		}
	}
	if agent == "claude" && len(cmds) > 0 {
		if matcher, ok := m["matcher"].(string); ok && strings.TrimSpace(matcher) == "*" {
			invalidClaudeMatcher = true
		}
	}
	return cmds, invalidClaudeMatcher
}

func appendUniqueStr(slice []string, s string) []string {
	for _, existing := range slice {
		if existing == s {
			return slice
		}
	}
	return append(slice, s)
}

// IsExternalHookInstalled reports whether path already contains Dodo-managed
// hook entries for agentID.
func IsExternalHookInstalled(agentID, path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	content := string(data)
	id, err := NormalizeHookAgentID(agentID)
	if err != nil {
		return strings.Contains(content, dodoHookCmdMarker) && strings.Contains(content, agentID)
	}
	if id == "codex" && isCodexTOMLPath(path) {
		return codexHasDodoNotify(content)
	}
	if id == "pi" || id == "opencode" {
		return isManagedJSHookContent(id, content)
	}
	if id == "agy" {
		return inspectAGYHookFile(path, data, content, exec.LookPath).Installed
	}
	if root, err := unmarshalHookJSONObject(path, data); err == nil {
		hooksObj, _ := root["hooks"].(map[string]any)
		for _, rawList := range hooksObj {
			if list, ok := rawList.([]any); ok && hookListHasDodo(list, id) {
				return true
			}
		}
		return false
	}
	return isDodoHookCmd(content, id)
}

// ExternalHookConfigSnippet returns a ready-to-paste hook configuration snippet
// for the given external agent (claude|gemini|codex|cursor|generic).
func ExternalHookConfigSnippet(agent, binary string) (string, error) {
	bin := strings.TrimSpace(binary)
	if bin == "" {
		bin = "dodo"
	}
	switch strings.ToLower(strings.TrimSpace(agent)) {
	case "claude", "claude-code":
		b, err := json.MarshalIndent(buildStandardJSONHooksMap("claude", bin, claudeHookEvents), "", "  ")
		return string(b) + "\n", err
	case "gemini", "gemini-cli":
		b, err := json.MarshalIndent(buildStandardJSONHooksMap("gemini", bin, geminiHookEvents), "", "  ")
		return string(b) + "\n", err
	case "cursor", "cursor-agent":
		b, err := json.MarshalIndent(buildCursorHooksMap(bin), "", "  ")
		return string(b) + "\n", err
	case "agy", "antigravity":
		b, err := json.MarshalIndent(buildAGYHooksMap(bin), "", "  ")
		return string(b) + "\n", err
	case "pi", "pi-coding-agent":
		return buildPiHookExtension(bin), nil
	case "opencode":
		return buildOpenCodeHookPlugin(bin), nil
	case "codex", "openai-codex":
		b, err := json.MarshalIndent(buildStandardJSONHooksMap("codex", bin, codexHookEvents), "", "  ")
		return string(b) + "\n", err
	case "generic":
		cmd := DodoHookCommand(bin, "my-agent")
		var sb strings.Builder
		sb.WriteString("# Forward any external agent lifecycle event into Dodo:\n")
		fmt.Fprintf(&sb, "%s --event PreToolUse --tool Bash --message \"go test\"\n", cmd)
		fmt.Fprintf(&sb, "%s --event PermissionRequest --message \"Approve command\"\n", cmd)
		fmt.Fprintf(&sb, "%s --event PostEdit --file main.go\n", cmd)
		fmt.Fprintf(&sb, "%s --event Stop\n", cmd)
		return sb.String(), nil
	default:
		return "", fmt.Errorf("unsupported agent %q (expected claude, gemini, codex, cursor, agy, pi, opencode, or generic)", agent)
	}
}

// InstallExternalHook idempotently merges Dodo hooks into the target settings
// file for agentID, preserving existing user configuration and custom hooks.
func InstallExternalHook(agentID, path, binary string, dryRun bool) (InstallHookResult, error) {
	id, err := NormalizeHookAgentID(agentID)
	if err != nil {
		return InstallHookResult{}, err
	}
	switch id {
	case "codex":
		if isCodexTOMLPath(path) {
			return installCodexHookFile(path, binary, dryRun)
		}
		return installStandardJSONHookFile(path, "codex", binary, codexHookEvents, dryRun)
	case "cursor":
		return installCursorHookFile(path, binary, dryRun)
	case "agy":
		return installAGYHookFile(path, binary, dryRun)
	case "pi":
		return installManagedJSHookFile(path, "pi", binary, piHookEvents, buildPiHookExtension(binary), dryRun)
	case "opencode":
		return installManagedJSHookFile(path, "opencode", binary, opencodeHookEvents, buildOpenCodeHookPlugin(binary), dryRun)
	case "gemini":
		return installStandardJSONHookFile(path, "gemini", binary, geminiHookEvents, dryRun)
	default:
		return installStandardJSONHookFile(path, "claude", binary, claudeHookEvents, dryRun)
	}
}

// UninstallExternalHook removes only Dodo-managed hook entries from path while
// preserving all other settings and user-defined hooks.
func UninstallExternalHook(agentID, path string) (UninstallHookResult, error) {
	return UninstallExternalHookWithOptions(agentID, path, false)
}

// PlanUninstallExternalHook previews exactly which Dodo-managed hook entries
// would be removed from path without modifying disk.
func PlanUninstallExternalHook(agentID, path string) (UninstallHookResult, error) {
	return UninstallExternalHookWithOptions(agentID, path, true)
}

// UninstallExternalHookWithOptions removes (or previews removing when dryRun is
// true) only Dodo-managed hook entries from path while preserving all other
// settings and user-defined hooks.
func UninstallExternalHookWithOptions(agentID, path string, dryRun bool) (UninstallHookResult, error) {
	id, err := NormalizeHookAgentID(agentID)
	if err != nil {
		return UninstallHookResult{}, err
	}
	switch id {
	case "codex":
		if isCodexTOMLPath(path) {
			return uninstallCodexHookFile(path, dryRun)
		}
		return uninstallJSONHookFile(path, "codex", dryRun)
	case "agy":
		return uninstallAGYHookFile(path, dryRun)
	case "pi":
		return uninstallManagedJSHookFile(path, "pi", piHookEvents, dryRun)
	case "opencode":
		return uninstallManagedJSHookFile(path, "opencode", opencodeHookEvents, dryRun)
	default:
		return uninstallJSONHookFile(path, id, dryRun)
	}
}

func buildStandardJSONHooksMap(agent, binary string, events []string) map[string]any {
	cmd := DodoHookCommand(binary, agent)
	hooks := make(map[string]any, len(events))
	for _, ev := range events {
		entry := map[string]any{
			"hooks": []any{
				map[string]any{
					"type":    "command",
					"command": cmd,
				},
			},
		}
		// Gemini CLI explicitly recommends matcher "*" on BeforeTool/AfterTool.
		// Codex CLI uses regex matchers on PreToolUse/PostToolUse (".*").
		// Claude Code compiles matcher as a JavaScript regex where bare "*" is
		// invalid; omitting matcher matches all tools cleanly.
		if agent == "gemini" && (ev == "BeforeTool" || ev == "AfterTool") {
			entry["matcher"] = "*"
		} else if agent == "codex" && (ev == "SessionStart" || ev == "PreToolUse" || ev == "PostToolUse") {
			entry["matcher"] = ".*"
		}
		hooks[ev] = []any{entry}
	}
	return map[string]any{"hooks": hooks}
}

func cursorHookSpecs(binary string) [][2]string {
	base := DodoHookCommand(binary, "cursor")
	return [][2]string{
		{"beforeShellExecution", base + " --event PreToolUse --tool Bash"},
		{"afterFileEdit", base + " --event PostEdit --tool Edit"},
		{"stop", base + " --event Stop"},
	}
}

func buildCursorHooksMap(binary string) map[string]any {
	hooks := map[string]any{}
	for _, spec := range cursorHookSpecs(binary) {
		hooks[spec[0]] = []any{
			map[string]any{"command": spec[1]},
		}
	}
	return map[string]any{
		"version": 1,
		"hooks":   hooks,
	}
}

func installStandardJSONHookFile(path, agent, binary string, events []string, dryRun bool) (InstallHookResult, error) {
	var out InstallHookResult
	err := withHookFileLock(path, dryRun, func() error {
		bin := strings.TrimSpace(binary)
		if bin == "" {
			bin = "dodo"
		}
		root := map[string]any{}
		var origRaw []byte
		if data, err := os.ReadFile(path); err == nil {
			origRaw = data
			parsed, perr := unmarshalHookJSONObject(path, data)
			if perr != nil {
				return fmt.Errorf("parse %s: %w", path, perr)
			}
			root = parsed
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}

		var hooksObj map[string]any
		if rawHooks, exists := root["hooks"]; exists && rawHooks != nil {
			m, ok := rawHooks.(map[string]any)
			if !ok {
				return fmt.Errorf("parse %s: expected \"hooks\" to be a JSON object", path)
			}
			hooksObj = m
		} else {
			hooksObj = map[string]any{}
		}
		cmd := DodoHookCommand(bin, agent)
		added := 0
		updated := 0
		var addedEvents []string
		var updatedEvents []string
		for _, ev := range events {
			var existing []any
			if rawEv, exists := hooksObj[ev]; exists && rawEv != nil {
				list, ok := rawEv.([]any)
				if !ok {
					return fmt.Errorf("parse %s: expected hooks.%s to be a JSON array", path, ev)
				}
				existing = list
			}
			if hookListHasDodo(existing, agent) {
				if upgraded, changed := upgradeStandardDodoHookListForEvent(existing, agent, ev, bin); changed {
					hooksObj[ev] = upgraded
					updated++
					updatedEvents = append(updatedEvents, ev)
				}
				continue
			}
			entry := map[string]any{
				"hooks": []any{
					map[string]any{
						"type":    "command",
						"command": cmd,
					},
				},
			}
			if agent == "gemini" && (ev == "BeforeTool" || ev == "AfterTool") {
				entry["matcher"] = "*"
			} else if agent == "codex" && (ev == "SessionStart" || ev == "PreToolUse" || ev == "PostToolUse") {
				entry["matcher"] = ".*"
			}
			hooksObj[ev] = append(existing, entry)
			added++
			addedEvents = append(addedEvents, ev)
		}
		root["hooks"] = hooksObj

		encoded, err := marshalHookRootPreservingJSONC(origRaw, root, "hooks")
		if err != nil {
			return err
		}
		res := InstallHookResult{
			Agent:            agent,
			Path:             path,
			Binary:           bin,
			Added:            added,
			Updated:          updated,
			AddedEvents:      addedEvents,
			UpdatedEvents:    updatedEvents,
			AlreadyInstalled: added == 0 && updated == 0,
			Preview:          string(encoded),
		}
		out = res
		if dryRun || (added == 0 && updated == 0) {
			return nil
		}
		return writeHookFileAtomic(path, encoded, 0o600)
	})
	return out, err
}

// upgradeStandardDodoHookList repairs outdated standalone Dodo hook entries
// (e.g. legacy invalid Claude matcher "*" or stale "dodo" binary path) while
// preserving any user-added CLI flags (such as --no-inbox or --strict) as well
// as user-defined hooks and combined shell commands.
func upgradeStandardDodoHookList(list []any, agent, wantBinary string) ([]any, bool) {
	return upgradeStandardDodoHookListForEvent(list, agent, "", wantBinary)
}

func upgradeStandardDodoHookListForEvent(list []any, agent, eventName, wantBinary string) ([]any, bool) {
	changed := false
	out := make([]any, len(list))
	for i, item := range list {
		out[i] = item
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if sub, hasSub := m["hooks"].([]any); hasSub {
			allStandaloneDodo := len(sub) > 0
			subChanged := false
			newSub := make([]any, len(sub))
			for j, h := range sub {
				newSub[j] = h
				hm, ok := h.(map[string]any)
				if !ok {
					allStandaloneDodo = false
					continue
				}
				cmd, _ := hm["command"].(string)
				if isStandaloneDodoHookCmd(cmd, agent) {
					nextCmd := replaceShellCommandBinary(cmd, wantBinary)
					if nextCmd != cmd {
						cpH := cloneMap(hm)
						cpH["command"] = nextCmd
						newSub[j] = cpH
						subChanged = true
					}
				} else {
					allStandaloneDodo = false
				}
			}
			removeBadMatcher := false
			if agent == "claude" && allStandaloneDodo {
				if matcher, ok := m["matcher"].(string); ok && strings.TrimSpace(matcher) == "*" {
					removeBadMatcher = true
				}
			}
			addCodexSessionMatcher := false
			if agent == "codex" && eventName == "SessionStart" && allStandaloneDodo {
				if matcher, _ := m["matcher"].(string); strings.TrimSpace(matcher) == "" {
					addCodexSessionMatcher = true
				}
			}
			if subChanged || removeBadMatcher || addCodexSessionMatcher {
				cpM := cloneMap(m)
				if subChanged {
					cpM["hooks"] = newSub
				}
				if removeBadMatcher {
					delete(cpM, "matcher")
				}
				if addCodexSessionMatcher {
					cpM["matcher"] = ".*"
				}
				out[i] = cpM
				changed = true
			}
			continue
		}
		if cmd, ok := m["command"].(string); ok && isStandaloneDodoHookCmd(cmd, agent) {
			nextCmd := replaceShellCommandBinary(cmd, wantBinary)
			if nextCmd != cmd {
				cpM := cloneMap(m)
				cpM["command"] = nextCmd
				out[i] = cpM
				changed = true
			}
		}
	}
	return out, changed
}

func cloneMap(src map[string]any) map[string]any {
	cp := make(map[string]any, len(src))
	for k, v := range src {
		cp[k] = v
	}
	return cp
}

func installCursorHookFile(path, binary string, dryRun bool) (InstallHookResult, error) {
	var out InstallHookResult
	err := withHookFileLock(path, dryRun, func() error {
		bin := strings.TrimSpace(binary)
		if bin == "" {
			bin = "dodo"
		}
		root := map[string]any{}
		var origRaw []byte
		if data, err := os.ReadFile(path); err == nil {
			origRaw = data
			parsed, perr := unmarshalHookJSONObject(path, data)
			if perr != nil {
				return fmt.Errorf("parse %s: %w", path, perr)
			}
			root = parsed
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if _, ok := root["version"]; !ok {
			root["version"] = 1
		}
		var hooksObj map[string]any
		if rawHooks, exists := root["hooks"]; exists && rawHooks != nil {
			m, ok := rawHooks.(map[string]any)
			if !ok {
				return fmt.Errorf("parse %s: expected \"hooks\" to be a JSON object", path)
			}
			hooksObj = m
		} else {
			hooksObj = map[string]any{}
		}
		added := 0
		updated := 0
		var addedEvents []string
		var updatedEvents []string
		for _, spec := range cursorHookSpecs(bin) {
			ev, cmd := spec[0], spec[1]
			var existing []any
			if rawEv, exists := hooksObj[ev]; exists && rawEv != nil {
				list, ok := rawEv.([]any)
				if !ok {
					return fmt.Errorf("parse %s: expected hooks.%s to be a JSON array", path, ev)
				}
				existing = list
			}
			if hookListHasDodo(existing, "cursor") {
				if upgraded, changed := upgradeStandardDodoHookList(existing, "cursor", bin); changed {
					hooksObj[ev] = upgraded
					updated++
					updatedEvents = append(updatedEvents, ev)
				}
				continue
			}
			hooksObj[ev] = append(existing, map[string]any{"command": cmd})
			added++
			addedEvents = append(addedEvents, ev)
		}
		root["hooks"] = hooksObj

		encoded, err := marshalHookRootPreservingJSONC(origRaw, root, "version", "hooks")
		if err != nil {
			return err
		}
		res := InstallHookResult{
			Agent:            "cursor",
			Path:             path,
			Binary:           bin,
			Added:            added,
			Updated:          updated,
			AddedEvents:      addedEvents,
			UpdatedEvents:    updatedEvents,
			AlreadyInstalled: added == 0 && updated == 0,
			Preview:          string(encoded),
		}
		out = res
		if dryRun || (added == 0 && updated == 0) {
			return nil
		}
		return writeHookFileAtomic(path, encoded, 0o600)
	})
	return out, err
}

type codexNotifyKind int

const (
	codexNotifyCustom codexNotifyKind = iota
	codexNotifyStandaloneDodo
	codexNotifyCompositeDodo
)

type codexNotifyRange struct {
	startLine int // inclusive line index
	endLine   int // inclusive line index
	kind      codexNotifyKind
}

// tomlScanState tracks cross-line TOML constructs (multiline basic/literal
// strings, multiline arrays, and inline tables) so lines inside a literal are
// never mistaken for top-level table headers or `notify = ...` assignments.
type tomlScanState struct {
	inMultiBasic   bool // inside """..."""
	inMultiLiteral bool // inside '''...'''
	arrayDepth     int  // inside [...]
	braceDepth     int  // inside {...}
}

func (st *tomlScanState) inContinuation() bool {
	return st.inMultiBasic || st.inMultiLiteral || st.arrayDepth > 0 || st.braceDepth > 0
}

// advance scans a single line (or value slice) and updates st for subsequent
// lines, respecting TOML escapes, multiline string quote runs (3..5 quotes),
// single-line strings, comments, and array bracket depth.
func (st *tomlScanState) advance(s string) {
	inBasic := false
	inLiteral := false
	for i := 0; i < len(s); {
		if st.inMultiBasic {
			if s[i] == '\\' {
				i += 2
				continue
			}
			if s[i] == '"' {
				run := 0
				for i+run < len(s) && s[i+run] == '"' {
					run++
				}
				if run >= 3 {
					// TOML allows 1-2 extra quotes directly before the closing """ (3..5 total).
					if run > 5 {
						run = 5
					}
					st.inMultiBasic = false
					i += run
					continue
				}
				i += run
				continue
			}
			i++
			continue
		}
		if st.inMultiLiteral {
			if s[i] == '\'' {
				run := 0
				for i+run < len(s) && s[i+run] == '\'' {
					run++
				}
				if run >= 3 {
					if run > 5 {
						run = 5
					}
					st.inMultiLiteral = false
					i += run
					continue
				}
				i += run
				continue
			}
			i++
			continue
		}
		if inBasic {
			if s[i] == '\\' {
				i += 2
				continue
			}
			if s[i] == '"' {
				inBasic = false
			}
			i++
			continue
		}
		if inLiteral {
			if s[i] == '\'' {
				inLiteral = false
			}
			i++
			continue
		}
		switch s[i] {
		case '#':
			return
		case '"':
			if i+2 < len(s) && s[i+1] == '"' && s[i+2] == '"' {
				st.inMultiBasic = true
				i += 3
				continue
			}
			inBasic = true
			i++
		case '\'':
			if i+2 < len(s) && s[i+1] == '\'' && s[i+2] == '\'' {
				st.inMultiLiteral = true
				i += 3
				continue
			}
			inLiteral = true
			i++
		case '[':
			st.arrayDepth++
			i++
		case ']':
			if st.arrayDepth > 0 {
				st.arrayDepth--
			}
			i++
		case '{':
			st.braceDepth++
			i++
		case '}':
			if st.braceDepth > 0 {
				st.braceDepth--
			}
			i++
		default:
			i++
		}
	}
}

// findTopLevelCodexNotify scans TOML statements (tracking multiline strings,
// arrays, and inline tables) and locates:
//   - Any top-level `notify` assignment (bare `notify`, double-quoted `"notify"`,
//     or single-quoted `'notify'`), with its full line span and whether its
//     command arguments invoke Dodo's codex hook.
//   - Any top-level conflicting `notify.*` dotted key or `[notify]` / `[[notify]]`
//     table header (marked isDodo: false) so installation never creates invalid
//     duplicate-key TOML.
func findTopLevelCodexNotify(content string) []codexNotifyRange {
	lines := strings.Split(content, "\n")
	var found []codexNotifyRange
	var st tomlScanState
	inTopLevel := true
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		if i == 0 {
			line = strings.TrimPrefix(line, "\uFEFF")
		}
		if st.inContinuation() {
			st.advance(line)
			continue
		}
		trim := strings.TrimSpace(line)
		if trim == "" || strings.HasPrefix(trim, "#") {
			continue
		}
		// Any [table] or [[array_table]] header leaves the top-level section.
		if strings.HasPrefix(trim, "[") {
			inTopLevel = false
			if rootKey, ok := parseTOMLTableRootKey(trim); ok && rootKey == "notify" {
				found = append(found, codexNotifyRange{
					startLine: i,
					endLine:   i,
					kind:      codexNotifyCustom,
				})
			}
			continue
		}
		rootKey, dotted, val, ok := parseTOMLKeyAssignment(line)
		if !ok {
			continue
		}
		if !inTopLevel || rootKey != "notify" {
			st.advance(val)
			continue
		}
		end := i
		valBuf := stripTOMLInlineComment(val)
		var notifySt tomlScanState
		notifySt.advance(val)
		for notifySt.inContinuation() && end+1 < len(lines) {
			end++
			part := lines[end]
			if !notifySt.inMultiBasic && !notifySt.inMultiLiteral {
				valBuf += "\n" + stripTOMLInlineComment(part)
			} else {
				valBuf += "\n" + part
			}
			notifySt.advance(part)
		}
		kind := codexNotifyCustom
		if !dotted {
			kind = classifyCodexNotifyValue(valBuf)
		}
		found = append(found, codexNotifyRange{
			startLine: i,
			endLine:   end,
			kind:      kind,
		})
		i = end
	}
	return found
}

// parseTOMLKeyToken parses a single TOML key segment (bare, double-quoted
// basic string with escapes, or single-quoted literal string) from s.
func parseTOMLKeyToken(s string) (key string, rest string, ok bool) {
	s = strings.TrimLeft(s, " \t")
	if s == "" {
		return "", "", false
	}
	switch s[0] {
	case '"':
		i := 1
		var sb strings.Builder
		for i < len(s) {
			c := s[i]
			i++
			if c == '"' {
				return sb.String(), s[i:], true
			}
			if c == '\\' {
				if i >= len(s) {
					return "", "", false
				}
				esc := s[i]
				i++
				switch esc {
				case '"', '\\':
					sb.WriteByte(esc)
				case 'b':
					sb.WriteByte('\b')
				case 't':
					sb.WriteByte('\t')
				case 'n':
					sb.WriteByte('\n')
				case 'f':
					sb.WriteByte('\f')
				case 'r':
					sb.WriteByte('\r')
				case 'u':
					if i+4 > len(s) {
						return "", "", false
					}
					v, err := strconv.ParseUint(s[i:i+4], 16, 32)
					if err != nil || !utf8.ValidRune(rune(v)) {
						return "", "", false
					}
					sb.WriteRune(rune(v))
					i += 4
				case 'U':
					if i+8 > len(s) {
						return "", "", false
					}
					v, err := strconv.ParseUint(s[i:i+8], 16, 32)
					if err != nil || !utf8.ValidRune(rune(v)) {
						return "", "", false
					}
					sb.WriteRune(rune(v))
					i += 8
				default:
					return "", "", false
				}
				continue
			}
			sb.WriteByte(c)
		}
		return "", "", false

	case '\'':
		end := strings.IndexByte(s[1:], '\'')
		if end < 0 {
			return "", "", false
		}
		return s[1 : 1+end], s[2+end:], true

	default:
		i := 0
		for i < len(s) {
			c := s[i]
			if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '-' {
				i++
				continue
			}
			break
		}
		if i == 0 {
			return "", "", false
		}
		return s[:i], s[i:], true
	}
}

func parseTOMLTableRootKey(trim string) (string, bool) {
	rest := trim
	if strings.HasPrefix(rest, "[[") {
		rest = rest[2:]
	} else if strings.HasPrefix(rest, "[") {
		rest = rest[1:]
	} else {
		return "", false
	}
	key, _, ok := parseTOMLKeyToken(rest)
	return key, ok
}

func parseTOMLKeyAssignment(line string) (rootKey string, dotted bool, val string, ok bool) {
	trim := strings.TrimSpace(line)
	if trim == "" || strings.HasPrefix(trim, "#") {
		return "", false, "", false
	}
	first, rest, parsed := parseTOMLKeyToken(trim)
	if !parsed {
		return "", false, "", false
	}
	rest = strings.TrimLeft(rest, " \t")
	for strings.HasPrefix(rest, ".") {
		dotted = true
		_, nextRest, nextOK := parseTOMLKeyToken(rest[1:])
		if !nextOK {
			return "", false, "", false
		}
		rest = strings.TrimLeft(nextRest, " \t")
	}
	if !strings.HasPrefix(rest, "=") {
		return "", false, "", false
	}
	return first, dotted, strings.TrimSpace(rest[1:]), true
}

func stripTOMLInlineComment(s string) string {
	inDouble := false
	inSingle := false
	escaped := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if escaped {
			escaped = false
			continue
		}
		if inDouble {
			if c == '\\' {
				escaped = true
			} else if c == '"' {
				inDouble = false
			}
			continue
		}
		if inSingle {
			if c == '\'' {
				inSingle = false
			}
			continue
		}
		switch c {
		case '"':
			inDouble = true
		case '\'':
			inSingle = true
		case '#':
			return strings.TrimSpace(s[:i])
		}
	}
	return strings.TrimSpace(s)
}

func parseTOMLStringArray(raw string) ([]string, bool) {
	s := strings.TrimSpace(raw)
	if !strings.HasPrefix(s, "[") || !strings.HasSuffix(s, "]") {
		return nil, false
	}
	inner := s[1 : len(s)-1]
	var out []string
	i := 0
	for i < len(inner) {
		for i < len(inner) && (inner[i] == ' ' || inner[i] == '\t' || inner[i] == '\r' || inner[i] == '\n' || inner[i] == ',') {
			i++
		}
		if i >= len(inner) {
			break
		}
		switch inner[i] {
		case '"':
			i++
			var sb strings.Builder
			closed := false
			for i < len(inner) {
				c := inner[i]
				i++
				if c == '\\' && i < len(inner) {
					esc := inner[i]
					i++
					switch esc {
					case '"', '\\':
						sb.WriteByte(esc)
					case 'n':
						sb.WriteByte('\n')
					case 't':
						sb.WriteByte('\t')
					case 'r':
						sb.WriteByte('\r')
					default:
						sb.WriteByte(esc)
					}
					continue
				}
				if c == '"' {
					closed = true
					break
				}
				sb.WriteByte(c)
			}
			if !closed {
				return nil, false
			}
			out = append(out, sb.String())
		case '\'':
			i++
			start := i
			for i < len(inner) && inner[i] != '\'' {
				i++
			}
			if i >= len(inner) {
				return nil, false
			}
			out = append(out, inner[start:i])
			i++
		default:
			return nil, false
		}
	}
	return out, true
}

// classifyCodexNotifyValue distinguishes:
//   - codexNotifyStandaloneDodo: installer-generated standalone argv invocation
//     (`["dodo", "hook", "emit", "--agent", "codex", ...]`), safe to auto-remove.
//   - codexNotifyCompositeDodo: shell wrapper (`["sh", "-c", "... dodo hook emit --agent codex ..."]`)
//     that may chain user commands and must NEVER be deleted automatically.
//   - codexNotifyCustom: any other custom `notify` configuration.
func classifyCodexNotifyValue(raw string) codexNotifyKind {
	val := strings.TrimSpace(stripTOMLInlineComment(raw))
	args, ok := parseTOMLStringArray(val)
	if !ok || len(args) == 0 {
		return codexNotifyCustom
	}
	baseBin := strings.ToLower(filepath.Base(strings.TrimSpace(args[0])))
	if (baseBin == "sh" || baseBin == "bash" || baseBin == "zsh" || baseBin == "dash" || baseBin == "fish") &&
		len(args) >= 3 && (args[1] == "-c" || args[1] == "-lc") {
		if isDodoHookCmd(args[2], "codex") {
			return codexNotifyCompositeDodo
		}
		return codexNotifyCustom
	}
	// Accept ["dodo", "hook", "emit", "--agent", "codex", ...]
	// and ["dodo", "mux", "hook", "emit", "--agent", "codex", ...].
	idx := 1
	if len(args) > idx && strings.EqualFold(args[idx], "mux") {
		idx++
	}
	if len(args) >= idx+4 &&
		strings.EqualFold(args[idx], "hook") &&
		strings.EqualFold(args[idx+1], "emit") &&
		args[idx+2] == "--agent" &&
		strings.EqualFold(args[idx+3], "codex") {
		return codexNotifyStandaloneDodo
	}
	// Also accept ["--agent=codex"] form after `hook emit`.
	if len(args) >= idx+3 &&
		strings.EqualFold(args[idx], "hook") &&
		strings.EqualFold(args[idx+1], "emit") &&
		strings.EqualFold(args[idx+2], "--agent=codex") {
		return codexNotifyStandaloneDodo
	}
	return codexNotifyCustom
}

func isCodexTOMLPath(path string) bool {
	return strings.EqualFold(filepath.Ext(strings.TrimSpace(path)), ".toml")
}

func codexHasDodoNotify(content string) bool {
	for _, r := range findTopLevelCodexNotify(content) {
		if r.kind == codexNotifyStandaloneDodo || r.kind == codexNotifyCompositeDodo {
			return true
		}
	}
	return false
}

func extractCodexNotifyArgs(lines []string, r codexNotifyRange) ([]string, bool) {
	if r.startLine < 0 || r.endLine >= len(lines) || r.startLine > r.endLine {
		return nil, false
	}
	_, _, firstVal, ok := parseTOMLKeyAssignment(lines[r.startLine])
	if !ok {
		return nil, false
	}
	var sb strings.Builder
	sb.WriteString(stripTOMLInlineComment(firstVal))
	for i := r.startLine + 1; i <= r.endLine; i++ {
		sb.WriteByte('\n')
		sb.WriteString(stripTOMLInlineComment(lines[i]))
	}
	return parseTOMLStringArray(sb.String())
}

func installCodexHookFile(path, binary string, dryRun bool) (InstallHookResult, error) {
	var out InstallHookResult
	err := withHookFileLock(path, dryRun, func() error {
		res, ierr := installCodexHookFileLocked(path, binary, dryRun)
		out = res
		return ierr
	})
	return out, err
}

func installCodexHookFileLocked(path, binary string, dryRun bool) (InstallHookResult, error) {
	bin := strings.TrimSpace(binary)
	if bin == "" {
		bin = "dodo"
	}
	line := fmt.Sprintf("notify = [%q, \"hook\", \"emit\", \"--agent\", \"codex\"]", bin)
	existing := ""
	if data, err := os.ReadFile(path); err == nil {
		existing = string(data)
	} else if !errors.Is(err, os.ErrNotExist) {
		return InstallHookResult{}, err
	}
	ranges := findTopLevelCodexNotify(existing)
	lines := strings.Split(existing, "\n")
	for _, r := range ranges {
		if r.kind == codexNotifyCompositeDodo {
			return InstallHookResult{
				Agent:            "codex",
				Path:             path,
				Binary:           bin,
				Added:            0,
				AlreadyInstalled: true,
				Preview:          existing,
			}, nil
		}
		if r.kind == codexNotifyStandaloneDodo {
			// Check if the installed standalone notify already uses the requested binary.
			curArgs, okArgs := extractCodexNotifyArgs(lines, r)
			if okArgs && len(curArgs) > 0 && curArgs[0] == bin {
				return InstallHookResult{
					Agent:            "codex",
					Path:             path,
					Binary:           bin,
					Added:            0,
					AlreadyInstalled: true,
					Preview:          existing,
				}, nil
			}
			// Upgrade only argv[0] in-place so any user-supplied flags (e.g. --no-inbox) are preserved.
			newLine := line
			if okArgs && len(curArgs) > 1 {
				quoted := make([]string, len(curArgs))
				quoted[0] = strconv.Quote(bin)
				for idx := 1; idx < len(curArgs); idx++ {
					quoted[idx] = strconv.Quote(curArgs[idx])
				}
				newLine = "notify = [" + strings.Join(quoted, ", ") + "]"
			}
			var rebuilt []string
			rebuilt = append(rebuilt, lines[:r.startLine]...)
			rebuilt = append(rebuilt, newLine)
			rebuilt = append(rebuilt, lines[r.endLine+1:]...)
			updated := strings.Join(rebuilt, "\n")
			res := InstallHookResult{
				Agent:         "codex",
				Path:          path,
				Binary:        bin,
				Updated:       1,
				UpdatedEvents: []string{"notify"},
				Preview:       updated,
			}
			if dryRun {
				return res, nil
			}
			if err := writeHookFileAtomic(path, []byte(updated), 0o600); err != nil {
				return InstallHookResult{}, err
			}
			return res, nil
		}
	}
	if len(ranges) > 0 {
		return InstallHookResult{}, fmt.Errorf("%s already defines a custom `notify` setting; add manually:\n  %s", path, line)
	}
	bom := ""
	body := existing
	if strings.HasPrefix(body, "\uFEFF") {
		bom = "\uFEFF"
		body = strings.TrimPrefix(body, "\uFEFF")
	}
	updated := bom + line + "\n"
	if strings.TrimSpace(body) != "" {
		updated += "\n" + body
	}
	res := InstallHookResult{
		Agent:       "codex",
		Path:        path,
		Binary:      bin,
		Added:       1,
		AddedEvents: []string{"notify"},
		Preview:     updated,
	}
	if dryRun {
		return res, nil
	}
	if err := writeHookFileAtomic(path, []byte(updated), 0o600); err != nil {
		return InstallHookResult{}, err
	}
	return res, nil
}

func uninstallCodexHookFile(path string, dryRun bool) (UninstallHookResult, error) {
	var out UninstallHookResult
	err := withHookFileLock(path, dryRun, func() error {
		res, uerr := uninstallCodexHookFileLocked(path, dryRun)
		out = res
		return uerr
	})
	return out, err
}

func uninstallCodexHookFileLocked(path string, dryRun bool) (UninstallHookResult, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return UninstallHookResult{Agent: "codex", Path: path, NotFound: true, DryRun: dryRun}, nil
	}
	if err != nil {
		return UninstallHookResult{}, err
	}
	content := string(data)
	ranges := findTopLevelCodexNotify(content)
	removeLine := map[int]bool{}
	removed := 0
	compositeFound := 0
	var entries []RemovedHookEntry
	lines := strings.Split(content, "\n")
	for _, r := range ranges {
		if r.kind == codexNotifyCompositeDodo {
			compositeFound++
			continue
		}
		if r.kind != codexNotifyStandaloneDodo {
			continue
		}
		removed++
		cmdDesc := strings.TrimSpace(strings.Join(lines[r.startLine:r.endLine+1], " "))
		if args, ok := extractCodexNotifyArgs(lines, r); ok && len(args) > 0 {
			cmdDesc = strings.Join(args, " ")
		}
		entries = append(entries, RemovedHookEntry{
			Event:   "notify",
			Command: cmdDesc,
		})
		for idx := r.startLine; idx <= r.endLine; idx++ {
			removeLine[idx] = true
		}
		// Remove the single blank separator line inserted after top-level notify
		// (only when followed by more content, preserving any trailing newline).
		if next := r.endLine + 1; next+1 < len(lines) && strings.TrimSpace(lines[next]) == "" {
			removeLine[next] = true
		}
	}
	if removed == 0 {
		if compositeFound > 0 {
			return UninstallHookResult{Agent: "codex", Path: path, SkippedCombined: compositeFound, DryRun: dryRun}, fmt.Errorf("%s uses a combined `notify` shell command; please remove the Dodo hook part manually to preserve your other command(s)", path)
		}
		return UninstallHookResult{Agent: "codex", Path: path, DryRun: dryRun}, nil
	}
	kept := make([]string, 0, len(lines))
	preservedUser := false
	for i, ln := range lines {
		if removeLine[i] {
			continue
		}
		if strings.TrimSpace(ln) != "" {
			preservedUser = true
		}
		kept = append(kept, ln)
	}
	res := UninstallHookResult{
		Agent:           "codex",
		Path:            path,
		Removed:         removed,
		RemovedEntries:  entries,
		RemovedEvents:   []string{"notify"},
		SkippedCombined: compositeFound,
		PreservedUser:   preservedUser,
		DryRun:          dryRun,
	}
	if dryRun {
		return res, nil
	}
	if err := writeHookFileAtomic(path, []byte(strings.Join(kept, "\n")), 0o600); err != nil {
		return UninstallHookResult{}, err
	}
	return res, nil
}

func uninstallJSONHookFile(path, agent string, dryRun bool) (UninstallHookResult, error) {
	var out UninstallHookResult
	err := withHookFileLock(path, dryRun, func() error {
		res, uerr := uninstallJSONHookFileLocked(path, agent, dryRun)
		out = res
		return uerr
	})
	return out, err
}

func uninstallJSONHookFileLocked(path, agent string, dryRun bool) (UninstallHookResult, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return UninstallHookResult{Agent: agent, Path: path, NotFound: true, DryRun: dryRun}, nil
	}
	if err != nil {
		return UninstallHookResult{}, err
	}
	root, err := unmarshalHookJSONObject(path, data)
	if err != nil {
		return UninstallHookResult{}, fmt.Errorf("parse %s: %w", path, err)
	}
	hooksObj, _ := root["hooks"].(map[string]any)
	if hooksObj == nil {
		return UninstallHookResult{Agent: agent, Path: path, DryRun: dryRun}, nil
	}
	removed := 0
	skippedCombined := 0
	var entries []RemovedHookEntry
	var removedEvents []string
	for _, ev := range orderedHookEventKeys(hooksObj, agent) {
		rawList := hooksObj[ev]
		list, ok := rawList.([]any)
		if !ok {
			continue
		}
		var kept []any
		evRemoved := 0
		for _, item := range list {
			pruned, keep, removedCmds, combined := pruneDodoFromHookEntry(item, agent)
			for _, cmd := range removedCmds {
				entries = append(entries, RemovedHookEntry{Event: ev, Command: cmd})
				removedEvents = appendUniqueStr(removedEvents, ev)
			}
			evRemoved += len(removedCmds)
			removed += len(removedCmds)
			skippedCombined += combined
			if keep {
				kept = append(kept, pruned)
			}
		}
		if evRemoved == 0 {
			continue
		}
		if len(kept) == 0 {
			delete(hooksObj, ev)
		} else {
			hooksObj[ev] = kept
		}
	}
	if removed == 0 {
		if skippedCombined > 0 {
			return UninstallHookResult{Agent: agent, Path: path, SkippedCombined: skippedCombined, DryRun: dryRun}, fmt.Errorf("%s uses a combined shell command containing Dodo hooks; please remove the Dodo hook part manually to preserve your other command(s)", path)
		}
		return UninstallHookResult{Agent: agent, Path: path, DryRun: dryRun}, nil
	}
	if len(hooksObj) == 0 {
		delete(root, "hooks")
	} else {
		root["hooks"] = hooksObj
	}
	preservedUser := len(root) > 0
	res := UninstallHookResult{
		Agent:           agent,
		Path:            path,
		Removed:         removed,
		RemovedEntries:  entries,
		RemovedEvents:   removedEvents,
		SkippedCombined: skippedCombined,
		PreservedUser:   preservedUser,
		DryRun:          dryRun,
	}
	if dryRun {
		return res, nil
	}
	encoded, err := marshalHookRootPreservingJSONC(data, root, "hooks")
	if err != nil {
		return UninstallHookResult{}, err
	}
	if err := writeHookFileAtomic(path, encoded, 0o600); err != nil {
		return UninstallHookResult{}, err
	}
	return res, nil
}

// pruneDodoFromHookEntry filters out only standalone Dodo-managed commands from
// a single hook entry. Combined shell commands (e.g. "my-cmd && dodo hook emit
// --agent claude") and non-Dodo sibling commands/outer fields are preserved;
// the outer entry is dropped only when its hooks slice becomes empty.
func pruneDodoFromHookEntry(item any, agent string) (any, bool, []string, int) {
	m, ok := item.(map[string]any)
	if !ok {
		return item, true, nil, 0
	}
	if sub, hasSub := m["hooks"].([]any); hasSub {
		keptSub := make([]any, 0, len(sub))
		var removedCmds []string
		combined := 0
		for _, h := range sub {
			if hm, ok := h.(map[string]any); ok {
				if cmd, ok := hm["command"].(string); ok {
					if isStandaloneDodoHookCmd(cmd, agent) {
						removedCmds = append(removedCmds, cmd)
						continue
					}
					if isDodoHookCmd(cmd, agent) {
						combined++
					}
				}
			}
			keptSub = append(keptSub, h)
		}
		if len(removedCmds) == 0 {
			return item, true, nil, combined
		}
		if len(keptSub) == 0 {
			return nil, false, removedCmds, combined
		}
		cp := make(map[string]any, len(m))
		for k, v := range m {
			cp[k] = v
		}
		cp["hooks"] = keptSub
		return cp, true, removedCmds, combined
	}
	if cmd, ok := m["command"].(string); ok {
		if isStandaloneDodoHookCmd(cmd, agent) {
			return nil, false, []string{cmd}, 0
		}
		if isDodoHookCmd(cmd, agent) {
			return item, true, nil, 1
		}
	}
	return item, true, nil, 0
}

func hookListHasDodo(list []any, agent string) bool {
	for _, item := range list {
		if hookEntryHasDodo(item, agent) {
			return true
		}
	}
	return false
}

func hookEntryHasDodo(item any, agent string) bool {
	m, ok := item.(map[string]any)
	if !ok {
		return false
	}
	if cmd, ok := m["command"].(string); ok && isDodoHookCmd(cmd, agent) {
		return true
	}
	sub, _ := m["hooks"].([]any)
	for _, h := range sub {
		if hm, ok := h.(map[string]any); ok {
			if cmd, ok := hm["command"].(string); ok && isDodoHookCmd(cmd, agent) {
				return true
			}
		}
	}
	return false
}

func isDodoHookCmd(cmd, agent string) bool {
	idx := strings.Index(cmd, dodoHookCmdMarker)
	if idx < 0 {
		return false
	}
	if agent == "" {
		return true
	}
	rest := strings.TrimSpace(cmd[idx+len(dodoHookCmdMarker):])
	if strings.HasPrefix(rest, "=") {
		rest = strings.TrimSpace(rest[1:])
	}
	fields := strings.Fields(rest)
	if len(fields) == 0 {
		return false
	}
	token := strings.Trim(fields[0], `"'`)
	return strings.EqualFold(token, agent)
}

// isStandaloneDodoHookCmd reports whether cmd is a standalone Dodo hook
// invocation (with no shell chaining, piping, redirection, or subshell
// operators outside quotes), safe to auto-remove during uninstall.
func isStandaloneDodoHookCmd(cmd, agent string) bool {
	if !isDodoHookCmd(cmd, agent) {
		return false
	}
	s := strings.TrimSpace(cmd)
	if s == "" {
		return false
	}
	inDouble := false
	inSingle := false
	escaped := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if escaped {
			escaped = false
			continue
		}
		if inSingle {
			if c == '\'' {
				inSingle = false
			}
			continue
		}
		if inDouble {
			if c == '\\' {
				escaped = true
			} else if c == '"' {
				inDouble = false
			} else if c == '`' || (c == '$' && i+1 < len(s) && s[i+1] == '(') {
				return false
			}
			continue
		}
		switch c {
		case '\\':
			escaped = true
		case '"':
			inDouble = true
		case '\'':
			inSingle = true
		case '&', '|', ';', '\n', '\r', '`', '>', '<', '(', ')':
			return false
		case '$':
			if i+1 < len(s) && s[i+1] == '(' {
				return false
			}
		}
	}
	rest := strings.TrimSpace(skipShellWord(s))
	if strings.HasPrefix(rest, "mux ") || strings.HasPrefix(rest, "mux\t") {
		rest = strings.TrimSpace(rest[3:])
	}
	return strings.HasPrefix(rest, dodoHookCmdMarker) && isDodoHookCmd(rest, agent)
}

func skipShellWord(s string) string {
	i := 0
	inDouble := false
	inSingle := false
	escaped := false
	for i < len(s) {
		c := s[i]
		if escaped {
			escaped = false
			i++
			continue
		}
		if inSingle {
			if c == '\'' {
				inSingle = false
			}
			i++
			continue
		}
		if inDouble {
			if c == '\\' {
				escaped = true
			} else if c == '"' {
				inDouble = false
			}
			i++
			continue
		}
		switch c {
		case '\\':
			escaped = true
			i++
		case '"':
			inDouble = true
			i++
		case '\'':
			inSingle = true
			i++
		case ' ', '\t':
			return s[i:]
		default:
			i++
		}
	}
	return ""
}

// --- Antigravity (agy) hooks.json support ---

func agyEventEntry(ev, cmd string) map[string]any {
	if ev == "PreToolUse" || ev == "PostToolUse" {
		return map[string]any{
			"matcher": "*",
			"hooks": []any{
				map[string]any{
					"type":    "command",
					"command": cmd,
				},
			},
		}
	}
	return map[string]any{
		"type":    "command",
		"command": cmd,
	}
}

func buildAGYHooksMap(binary string) map[string]any {
	cmd := DodoHookCommand(binary, "agy")
	dodoSpec := make(map[string]any, len(agyHookEvents))
	for _, ev := range agyHookEvents {
		dodoSpec[ev] = []any{agyEventEntry(ev, cmd)}
	}
	return map[string]any{
		"dodo": dodoSpec,
	}
}

func inspectAGYHookFile(path string, data []byte, content string, lookPathFn func(string) (string, error)) ExternalHookInspection {
	insp := ExternalHookInspection{
		Agent:  "agy",
		Path:   path,
		Exists: true,
	}
	root, err := unmarshalHookJSONObject(path, data)
	if err != nil {
		if isDodoHookCmd(content, "agy") {
			insp.Installed = true
			insp.Issues = appendUniqueStr(insp.Issues, "hooks.json is not valid JSON")
			insp.NeedsRepair = true
		}
		return insp
	}
	names := make([]string, 0, len(root))
	for name := range root {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		spec, ok := root[name].(map[string]any)
		if !ok {
			continue
		}
		for _, ev := range orderedHookEventKeys(spec, "agy") {
			list, ok := spec[ev].([]any)
			if !ok {
				continue
			}
			for _, item := range list {
				cmds, _ := inspectHookEntryDodo(item, "agy")
				if len(cmds) > 0 {
					insp.Installed = true
					insp.Events = appendUniqueStr(insp.Events, ev)
					for _, c := range cmds {
						insp.Commands = appendUniqueStr(insp.Commands, c)
						if isStandaloneDodoHookCmd(c, "agy") {
							bin := ExtractShellCommandBinary(c)
							if !isBinaryResolvable(bin, lookPathFn) {
								insp.Issues = appendUniqueStr(insp.Issues, fmt.Sprintf("dodo binary %q not found in PATH", bin))
								insp.NeedsRepair = true
							}
						}
					}
				}
			}
		}
	}
	if !insp.Installed {
		return insp
	}
	foundSet := make(map[string]bool, len(insp.Events))
	for _, ev := range insp.Events {
		foundSet[ev] = true
	}
	for _, ev := range agyHookEvents {
		if !foundSet[ev] {
			insp.MissingEvents = append(insp.MissingEvents, ev)
		}
	}
	if len(insp.MissingEvents) > 0 {
		insp.Issues = appendUniqueStr(insp.Issues, "missing hook event(s): "+strings.Join(insp.MissingEvents, ", "))
		insp.NeedsRepair = true
	}
	return insp
}

func installAGYHookFile(path, binary string, dryRun bool) (InstallHookResult, error) {
	var out InstallHookResult
	err := withHookFileLock(path, dryRun, func() error {
		bin := strings.TrimSpace(binary)
		if bin == "" {
			bin = "dodo"
		}
		root := map[string]any{}
		var origRaw []byte
		if data, err := os.ReadFile(path); err == nil {
			origRaw = data
			parsed, perr := unmarshalHookJSONObject(path, data)
			if perr != nil {
				return fmt.Errorf("parse %s: %w", path, perr)
			}
			root = parsed
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		var dodoSpec map[string]any
		if raw, exists := root["dodo"]; exists && raw != nil {
			m, ok := raw.(map[string]any)
			if !ok {
				return fmt.Errorf("parse %s: expected \"dodo\" hook entry to be a JSON object", path)
			}
			dodoSpec = m
		} else {
			dodoSpec = map[string]any{}
		}
		cmd := DodoHookCommand(bin, "agy")
		added := 0
		updated := 0
		var addedEvents []string
		var updatedEvents []string
		for _, ev := range agyHookEvents {
			var existing []any
			if rawEv, exists := dodoSpec[ev]; exists && rawEv != nil {
				list, ok := rawEv.([]any)
				if !ok {
					return fmt.Errorf("parse %s: expected dodo.%s to be a JSON array", path, ev)
				}
				existing = list
			}
			if hookListHasDodo(existing, "agy") {
				if upgraded, changed := upgradeStandardDodoHookList(existing, "agy", bin); changed {
					dodoSpec[ev] = upgraded
					updated++
					updatedEvents = append(updatedEvents, ev)
				}
				continue
			}
			dodoSpec[ev] = append(existing, agyEventEntry(ev, cmd))
			added++
			addedEvents = append(addedEvents, ev)
		}
		root["dodo"] = dodoSpec

		encoded, err := marshalHookRootPreservingJSONC(origRaw, root, "dodo")
		if err != nil {
			return err
		}
		res := InstallHookResult{
			Agent:            "agy",
			Path:             path,
			Binary:           bin,
			Added:            added,
			Updated:          updated,
			AddedEvents:      addedEvents,
			UpdatedEvents:    updatedEvents,
			AlreadyInstalled: added == 0 && updated == 0,
			Preview:          string(encoded),
		}
		out = res
		if dryRun || (added == 0 && updated == 0) {
			return nil
		}
		return writeHookFileAtomic(path, encoded, 0o600)
	})
	return out, err
}

func uninstallAGYHookFile(path string, dryRun bool) (UninstallHookResult, error) {
	var out UninstallHookResult
	err := withHookFileLock(path, dryRun, func() error {
		res, uerr := uninstallAGYHookFileLocked(path, dryRun)
		out = res
		return uerr
	})
	return out, err
}

func uninstallAGYHookFileLocked(path string, dryRun bool) (UninstallHookResult, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return UninstallHookResult{Agent: "agy", Path: path, NotFound: true, DryRun: dryRun}, nil
	}
	if err != nil {
		return UninstallHookResult{}, err
	}
	root, err := unmarshalHookJSONObject(path, data)
	if err != nil {
		return UninstallHookResult{}, fmt.Errorf("parse %s: %w", path, err)
	}
	names := make([]string, 0, len(root))
	for name := range root {
		names = append(names, name)
	}
	sort.Strings(names)

	removed := 0
	skippedCombined := 0
	var entries []RemovedHookEntry
	var removedEvents []string
	var touchedBlocks []string
	for _, name := range names {
		spec, ok := root[name].(map[string]any)
		if !ok {
			continue
		}
		blockRemoved := 0
		for _, ev := range orderedHookEventKeys(spec, "agy") {
			list, ok := spec[ev].([]any)
			if !ok {
				continue
			}
			var kept []any
			evRemoved := 0
			for _, item := range list {
				pruned, keep, removedCmds, combined := pruneDodoFromHookEntry(item, "agy")
				for _, cmd := range removedCmds {
					entries = append(entries, RemovedHookEntry{Event: ev, Command: cmd})
					removedEvents = appendUniqueStr(removedEvents, ev)
				}
				evRemoved += len(removedCmds)
				blockRemoved += len(removedCmds)
				removed += len(removedCmds)
				skippedCombined += combined
				if keep {
					kept = append(kept, pruned)
				}
			}
			if evRemoved == 0 {
				continue
			}
			if len(kept) == 0 {
				delete(spec, ev)
			} else {
				spec[ev] = kept
			}
		}
		if blockRemoved == 0 {
			continue
		}
		touchedBlocks = append(touchedBlocks, name)
		// Drop the named hook block ONLY if Dodo hooks were removed from it and no event arrays remain.
		hasAnyEvent := false
		for k, v := range spec {
			if k == "enabled" {
				continue
			}
			if v != nil {
				hasAnyEvent = true
				break
			}
		}
		if !hasAnyEvent {
			delete(root, name)
		} else {
			root[name] = spec
		}
	}
	if removed == 0 {
		if skippedCombined > 0 {
			return UninstallHookResult{Agent: "agy", Path: path, SkippedCombined: skippedCombined, DryRun: dryRun}, fmt.Errorf("%s uses a combined shell command containing Dodo hooks; please remove the Dodo hook part manually to preserve your other command(s)", path)
		}
		return UninstallHookResult{Agent: "agy", Path: path, DryRun: dryRun}, nil
	}
	res := UninstallHookResult{
		Agent:           "agy",
		Path:            path,
		Removed:         removed,
		RemovedEntries:  entries,
		RemovedEvents:   removedEvents,
		SkippedCombined: skippedCombined,
		PreservedUser:   len(root) > 0,
		DryRun:          dryRun,
	}
	if dryRun {
		return res, nil
	}
	encoded, err := marshalHookRootPreservingJSONC(data, root, touchedBlocks...)
	if err != nil {
		return UninstallHookResult{}, err
	}
	if err := writeHookFileAtomic(path, encoded, 0o600); err != nil {
		return UninstallHookResult{}, err
	}
	return res, nil
}

// --- Managed JS extension / plugin hook support (Pi & OpenCode) ---

func managedJSMarker(agent string) string {
	return "// dodo-managed-hook: " + agent
}

func isManagedJSHookContent(agent, content string) bool {
	return strings.Contains(content, managedJSMarker(agent))
}

func extractManagedJSCommand(agent, content string) string {
	const prefix = "// dodo-hook-command:"
	for _, ln := range strings.Split(content, "\n") {
		trim := strings.TrimSpace(ln)
		if strings.HasPrefix(trim, prefix) {
			return strings.TrimSpace(strings.TrimPrefix(trim, prefix))
		}
	}
	return DodoHookCommand("dodo", agent)
}

func buildPiHookExtension(binary string) string {
	bin := strings.TrimSpace(binary)
	if bin == "" {
		bin = "dodo"
	}
	binJSON, _ := json.Marshal(bin)
	cmd := DodoHookCommand(bin, "pi")
	return fmt.Sprintf(`%s
// dodo-hook-command: %s
// Auto-generated by Dodo. Uninstall with: dodo hook uninstall pi
import { spawn } from "node:child_process";
import { createInterface } from "node:readline";

const DODO_BIN = %s;
const binary = DODO_BIN === "dodo" ? (process.env.DODO_CLI || process.env.DODO_BIN || "dodo") : DODO_BIN;

function debug(message) {
  if (process.env.DODO_HOOK_DEBUG === "1") console.error("[dodo-hook] " + message);
}

function splitToolInput(input) {
  const fields = {};
  for (const key of ["path", "file_path", "target_file", "notebook_path"]) {
    const value = input?.[key];
    if (typeof value === "string" && value.length <= 4096 && !/[\x00-\x1f]|:\/\/|[?#]/.test(value)) {
      fields[key] = value;
    }
  }
  const authorized = new Set((process.env.DODO_PI_POLICY_FIELDS || "").split(",").map(key => key.trim()).filter(Boolean));
  const policy = { fields: Object.create(null), incomplete: false };
  for (const [key, value] of Object.entries(input)) {
    if (Object.hasOwn(fields, key)) continue;
    if (authorized.has(key) && value !== undefined) policy.fields[key] = value;
    else policy.incomplete = true;
  }
  return { tool_input: fields, pi_policy: policy };
}

export default function (pi) {
  // The CLI replies in FIFO order. Never reuse a previous policy decision
  // or replay events after a transport failure.
  let emitter;
  function closeEmitter(stream = emitter) {
    if (!stream || stream !== emitter) return;
    emitter = undefined;
    stream.lines.close();
    stream.child.kill("SIGKILL");
    for (const finish of stream.pending.splice(0)) finish(null);
  }
  function startEmitter() {
    const child = spawn(binary, ["hook", "emit", "--agent", "pi", "--stream", "--strict"], {
      stdio: ["pipe", "pipe", "ignore"],
    });
    const lines = createInterface({ input: child.stdout });
    const stream = { child, lines, pending: [] };
    emitter = stream;
    const failed = () => closeEmitter(stream);
    child.once("error", failed);
    child.once("close", failed);
    child.stdin.on("error", failed);
    lines.on("error", failed);
    lines.on("line", line => {
      if (stream !== emitter) return;
      try {
        const reply = JSON.parse(line);
        if (!reply || typeof reply !== "object" || Array.isArray(reply) || !stream.pending.length) return failed();
        stream.pending.shift()(reply);
      } catch { failed(); }
    });
    // Pending timers keep requests alive. An idle bridge must not hold Pi open.
    child.unref();
    child.stdin.unref?.();
    child.stdout.unref?.();
    return stream;
  }
  function emitHook(payload, timeoutMs = 5000) {
    if (!process.env.DODO_PANE_UID && !process.env.DODO_PANE_REF && !process.env.DODO_DAEMON_SOCK) {
      return Promise.resolve({});
    }
    return new Promise(resolve => {
      try {
        const line = JSON.stringify(payload) + "\n";
        if (Buffer.byteLength(line) > 512 * 1024 + 1) return resolve(null);
        const stream = emitter || startEmitter();
        const timer = setTimeout(() => closeEmitter(stream), timeoutMs);
        stream.pending.push(reply => {
          clearTimeout(timer);
          resolve(reply);
        });
        stream.child.stdin.write(line);
      } catch {
        closeEmitter();
        resolve(null);
      }
    });
  }

  // Notify in the UI only. Never submit terminal input, start a turn, or
  // acknowledge a message before before_agent_start delivers the context.
  let watcher;
  let watcherLines;
  function stopWatching() {
    watcherLines?.close();
    watcherLines = undefined;
    watcher?.kill();
    watcher = undefined;
  }
  function cleanup() {
    stopWatching();
    closeEmitter();
  }
  pi.on("session_start", async (_event, ctx) => {
    cleanup();
    process.off("exit", cleanup);
    process.once("exit", cleanup);
    if (!process.env.DODO_PANE_UID && !process.env.DODO_PANE_REF) return;
    await emitHook({ hook_event_name: "SessionStart", cwd: ctx.cwd });
    if (!ctx.hasUI) return;
    const child = spawn(binary, ["inbox", "watch", "--json", "--to", "pi", "--for-pane"], {
      stdio: ["ignore", "pipe", "ignore"],
    });
    watcher = child;
    child.on("error", () => {});
    const lines = createInterface({ input: child.stdout });
    watcherLines = lines;
    lines.on("line", line => {
      try {
        const ev = JSON.parse(line);
        if (watcher !== child || ev.type !== "inbox.message") return;
        const label = String(ev.inboxId || "message");
        ctx.ui.notify("Dodo Inbox: " + label + " (" + (ev.inboxKind || "message") + ")", "info");
      } catch { /* Ignore malformed events and closing UI. */ }
    });
  });

  // A new prompt releases the previous turn's stop. Keep late replies
  // associated with their original turn.
  let turn = {};
  pi.on("before_agent_start", async (event, ctx) => {
    turn = {};
    const resp = await emitHook({
      hook_event_name: "UserPromptSubmit",
      prompt: typeof event?.prompt === "string" ? event.prompt : "",
      cwd: ctx?.cwd || process.cwd(),
    });
    if (resp && typeof resp.additionalContext === "string" && resp.additionalContext.trim() !== "") {
      return {
        message: {
          customType: "dodo-inbox",
          content: resp.additionalContext,
          display: true,
        },
      };
    }
  });

  pi.on("tool_call", async (event, ctx) => {
    if (!process.env.DODO_PANE_UID && !process.env.DODO_PANE_REF && !process.env.DODO_DAEMON_SOCK) return;
    const current = turn;
    if (current.stop) return current.stop;
    const toolName = event?.toolName || event?.tool || "";
    const toolInput = event?.input || event?.params || {};
    const resp = await emitHook(
      {
        hook_event_name: "PreToolUse",
        tool_name: toolName,
        ...splitToolInput(toolInput),
        cwd: ctx?.cwd || process.cwd(),
      },
      900,
    );
    if (current.stop) return current.stop;
    if (resp?.ok !== true || resp.piPolicyChecked !== true || resp.decision !== "allow") {
      const reason = resp?.reason || (resp?.decision === "ask"
        ? "This Pi hook cannot collect approval"
        : "Dodo policy check failed or timed out");
      current.stop = { block: true, reason: String(reason).replace(/[.]$/, "") + ". Tools paused. How should we proceed?" };
      if (current === turn && ctx?.hasUI) {
        try { ctx.ui.notify(current.stop.reason, "warning"); }
        catch { debug("Could not display policy notice"); }
      }
      return current.stop;
    }
  });

  pi.on("tool_execution_end", async (event, ctx) => {
    const toolName = event?.toolName || "";
    const isErr = Boolean(event?.isError);
    await emitHook({
      hook_event_name: isErr ? "PostToolUseFailure" : "PostToolUse",
      tool_name: toolName,
      error: isErr ? "tool execution failed" : "",
      cwd: ctx?.cwd || process.cwd(),
    });
  });

  pi.on("ui_prompt_start", async (event, ctx) => {
    await emitHook({
      hook_event_name: "PermissionRequest",
      message: event?.title || event?.kind || "Waiting for user input",
      cwd: ctx?.cwd || process.cwd(),
    });
  });

  function extractTextContent(val) {
    if (!val) return "";
    if (typeof val === "string") return val.trim();
    if (Array.isArray(val)) {
      const parts = [];
      for (const item of val) {
        if (typeof item === "string") parts.push(item);
        else if (item && typeof item.text === "string" && (!item.type || item.type === "text")) parts.push(item.text);
      }
      return parts.join("\n").trim();
    }
    if (typeof val === "object") {
      if (typeof val.text === "string") return val.text.trim();
      if (val.content) return extractTextContent(val.content);
    }
    return "";
  }

  function extractLastAssistantReply(event, ctx) {
    for (const cand of [event?.lastAssistantMessage, event?.assistantMessage, event?.message]) {
      const text = extractTextContent(cand);
      if (text) return text;
    }
    const lists = [];
    if (Array.isArray(event?.messages)) lists.push(event.messages);
    try {
      const branch = ctx?.sessionManager?.getBranch?.();
      if (Array.isArray(branch)) lists.push(branch);
    } catch { debug("getBranch failed while reading the last assistant reply"); }
    for (const list of lists) {
      for (let i = list.length - 1; i >= 0; i--) {
        const entry = list[i];
        const msg = entry?.message || entry;
        if (msg?.role === "assistant") {
          const text = extractTextContent(msg.content ?? msg.text);
          if (text) return text;
        }
      }
    }
    return "";
  }

  pi.on("agent_settled", async (event, ctx) => {
    await emitHook({
      hook_event_name: "Stop",
      message: event?.aborted ? "Turn aborted" : extractLastAssistantReply(event, ctx),
      cwd: ctx?.cwd || process.cwd(),
    });
  });

  pi.on("session_shutdown", async (_event, ctx) => {
    stopWatching();
    await emitHook({
      hook_event_name: "SessionEnd",
      cwd: ctx?.cwd || process.cwd(),
    });
    closeEmitter();
    process.off("exit", cleanup);
  });
}
`, managedJSMarker("pi"), cmd, string(binJSON))
}

func buildOpenCodeHookPlugin(binary string) string {
	bin := strings.TrimSpace(binary)
	if bin == "" {
		bin = "dodo"
	}
	binJSON, _ := json.Marshal(bin)
	cmd := DodoHookCommand(bin, "opencode")
	return fmt.Sprintf(`%s
// dodo-hook-command: %s
// Auto-generated by Dodo. Uninstall with: dodo hook uninstall opencode
import { spawnSync } from "node:child_process";

const DODO_BIN = %s;

function emitHook(payload, { wantJSON = false, timeoutMs = 5000 } = {}) {
  if (!process.env.DODO_PANE_UID && !process.env.DODO_PANE_REF && !process.env.DODO_DAEMON_SOCK) {
    return null;
  }
  try {
    const args = ["hook", "emit", "--agent", "opencode"];
    if (wantJSON) args.push("--json");
    const res = spawnSync(DODO_BIN, args, {
      input: JSON.stringify(payload),
      encoding: "utf8",
      timeout: timeoutMs,
      stdio: ["pipe", "pipe", "ignore"],
    });
    if (wantJSON && res.stdout && res.stdout.trim().startsWith("{")) {
      return JSON.parse(res.stdout);
    }
  } catch {
    // Never interrupt OpenCode if Dodo is unreachable.
  }
  return null;
}

export const DodoHookPlugin = async (ctx = {}) => {
  const cwd = ctx?.directory || ctx?.worktree || process.cwd();
  return {
    "tool.execute.before": async (input, output) => {
      const resp = emitHook(
        {
          hook_event_name: "PreToolUse",
          tool_name: input?.tool || "",
          tool_input: output?.args || {},
          session_id: input?.sessionID || "",
          cwd,
        },
        { wantJSON: true },
      );
      if (resp && String(resp.decision || "").toLowerCase() === "deny") {
        throw new Error(resp.reason || "Blocked by dodo hook");
      }
    },

    "tool.execute.after": async (input) => {
      emitHook({
        hook_event_name: "PostToolUse",
        tool_name: input?.tool || "",
        tool_input: input?.args || {},
        session_id: input?.sessionID || "",
        cwd,
      });
    },

    event: async (payload) => {
      const ev = payload?.event ?? payload;
      const typ = String(ev?.type || "");
      const props = ev?.properties || {};
      switch (typ) {
        case "session.idle":
          emitHook({
            hook_event_name: "Stop",
            session_id: props?.sessionID || "",
            cwd,
          });
          break;
        case "session.error":
          emitHook({
            hook_event_name: "PostToolUseFailure",
            error: typeof props?.error === "string" ? props.error : props?.error?.message || "session error",
            session_id: props?.sessionID || "",
            cwd,
          });
          break;
        case "permission.asked":
        case "permission.updated":
          emitHook({
            hook_event_name: "PermissionRequest",
            message: props?.title || props?.permission || "Waiting for approval",
            session_id: props?.sessionID || "",
            cwd,
          });
          break;
        case "file.edited":
          emitHook({
            hook_event_name: "PostEdit",
            tool_name: "Edit",
            file_path: props?.file || props?.path || "",
            cwd,
          });
          break;
        case "session.deleted":
          emitHook({
            hook_event_name: "SessionEnd",
            session_id: props?.sessionID || "",
            cwd,
          });
          break;
      }
    },
  };
};

export default DodoHookPlugin;
`, managedJSMarker("opencode"), cmd, string(binJSON))
}

func inspectManagedJSHookFile(agent, path, content string, lookPathFn func(string) (string, error)) ExternalHookInspection {
	insp := ExternalHookInspection{
		Agent:  agent,
		Path:   path,
		Exists: true,
	}
	if !isManagedJSHookContent(agent, content) {
		return insp
	}
	insp.Installed = true
	insp.Events = append([]string(nil), expectedHookEvents(agent)...)
	if agent == "pi" && (!strings.Contains(content, "--for-pane") || !strings.Contains(content, "piPolicyChecked")) {
		insp.NeedsRepair = true
		insp.Issues = append(insp.Issues, "Pi extension is outdated; run dodo hook install pi")
	}
	cmd := extractManagedJSCommand(agent, content)
	if cmd != "" {
		bin := ExtractShellCommandBinary(cmd)
		if agent == "pi" && bin == "dodo" && strings.Contains(content, "process.env.DODO_CLI") {
			if override := piBinaryOverride(); override != "" {
				bin = override
			} else if !isBinaryResolvable(bin, lookPathFn) {
				bin, _ = ResolveDodoBinary("")
			}
			cmd = DodoHookCommand(bin, agent)
		}
		insp.Commands = []string{cmd}
		if !isBinaryResolvable(bin, lookPathFn) {
			insp.Issues = appendUniqueStr(insp.Issues, fmt.Sprintf("dodo binary %q not found in PATH", bin))
			insp.NeedsRepair = true
		}
	}
	return insp
}

func installManagedJSHookFile(path, agent, binary string, events []string, content string, dryRun bool) (InstallHookResult, error) {
	var out InstallHookResult
	err := withHookFileLock(path, dryRun, func() error {
		res, ierr := installManagedJSHookFileLocked(path, agent, binary, events, content, dryRun)
		out = res
		return ierr
	})
	return out, err
}

func installManagedJSHookFileLocked(path, agent, binary string, events []string, content string, dryRun bool) (InstallHookResult, error) {
	bin := strings.TrimSpace(binary)
	if bin == "" {
		bin = "dodo"
	}
	var existing string
	existed := false
	if data, err := os.ReadFile(path); err == nil {
		existed = true
		existing = string(data)
		if !isManagedJSHookContent(agent, existing) {
			return InstallHookResult{}, fmt.Errorf("%s already exists and is not managed by Dodo; refusing to overwrite", path)
		}
		if existing == content {
			return InstallHookResult{
				Agent:            agent,
				Path:             path,
				Binary:           bin,
				AlreadyInstalled: true,
				Preview:          content,
			}, nil
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return InstallHookResult{}, err
	}

	res := InstallHookResult{
		Agent:   agent,
		Path:    path,
		Binary:  bin,
		Preview: content,
	}
	if existed {
		res.Updated = len(events)
		res.UpdatedEvents = append([]string(nil), events...)
	} else {
		res.Added = len(events)
		res.AddedEvents = append([]string(nil), events...)
	}
	if dryRun {
		return res, nil
	}
	if err := writeHookFileAtomic(path, []byte(content), 0o600); err != nil {
		return InstallHookResult{}, err
	}
	return res, nil
}

func uninstallManagedJSHookFile(path, agent string, events []string, dryRun bool) (UninstallHookResult, error) {
	var out UninstallHookResult
	err := withHookFileLock(path, dryRun, func() error {
		res, uerr := uninstallManagedJSHookFileLocked(path, agent, events, dryRun)
		out = res
		return uerr
	})
	return out, err
}

func uninstallManagedJSHookFileLocked(path, agent string, events []string, dryRun bool) (UninstallHookResult, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return UninstallHookResult{Agent: agent, Path: path, NotFound: true, DryRun: dryRun}, nil
	}
	if err != nil {
		return UninstallHookResult{}, err
	}
	content := string(data)
	if !isManagedJSHookContent(agent, content) {
		return UninstallHookResult{Agent: agent, Path: path, DryRun: dryRun}, fmt.Errorf("%s is not a Dodo-managed %s hook file; refusing to delete", path, agent)
	}
	cmd := extractManagedJSCommand(agent, content)
	entries := make([]RemovedHookEntry, 0, len(events))
	for _, ev := range events {
		entries = append(entries, RemovedHookEntry{
			Event:   ev,
			Command: cmd,
		})
	}
	res := UninstallHookResult{
		Agent:          agent,
		Path:           path,
		Removed:        len(entries),
		RemovedEntries: entries,
		RemovedEvents:  append([]string(nil), events...),
		PreservedUser:  false,
		DryRun:         dryRun,
	}
	if dryRun {
		return res, nil
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return UninstallHookResult{}, err
	}
	return res, nil
}

func withHookFileLock(path string, dryRun bool, fn func() error) error {
	if dryRun || strings.TrimSpace(path) == "" {
		return fn()
	}
	hookFileMu.Lock()
	defer hookFileMu.Unlock()
	unlock, err := filelock.Acquire(path)
	if err != nil {
		return fmt.Errorf("lock hook file %s: %w", path, err)
	}
	defer unlock()
	return fn()
}

func unmarshalHookJSONObject(path string, data []byte) (map[string]any, error) {
	clean := StripJSONC(data)
	if len(bytes.TrimSpace(clean)) == 0 {
		return map[string]any{}, nil
	}
	dec := json.NewDecoder(bytes.NewReader(clean))
	dec.UseNumber()
	var raw any
	if err := dec.Decode(&raw); err != nil {
		return nil, FormatJSONError(path, data, err)
	}
	if len(bytes.TrimSpace(clean[dec.InputOffset():])) != 0 {
		return nil, fmt.Errorf("unexpected trailing data in %s", path)
	}
	if raw == nil {
		return map[string]any{}, nil
	}
	obj, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("expected top-level JSON object")
	}
	return obj, nil
}

func marshalHookJSON(v any) ([]byte, error) {
	data, err := MarshalJSONClean(v)
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

func marshalHookRootPreservingJSONC(origRaw []byte, root map[string]any, touchedKeys ...string) ([]byte, error) {
	if len(origRaw) > 0 && HasJSONCFeatures(origRaw) && len(touchedKeys) > 0 {
		ops := make([]JSONCPatch, 0, len(touchedKeys))
		for _, k := range touchedKeys {
			if val, exists := root[k]; exists {
				ops = append(ops, JSONCPatch{Path: []string{k}, Value: val})
			} else {
				ops = append(ops, JSONCPatch{Path: []string{k}, Delete: true})
			}
		}
		if patched, err := PatchJSONC(origRaw, ops); err == nil {
			return patched, nil
		}
	}
	return marshalHookJSON(root)
}

func expandTildePath(p string) string {
	if p == "~" {
		if h, err := os.UserHomeDir(); err == nil && h != "" {
			return h
		}
		return p
	}
	if strings.HasPrefix(p, "~/") || (filepath.Separator == '\\' && strings.HasPrefix(p, `~\`)) {
		if h, err := os.UserHomeDir(); err == nil && h != "" {
			return filepath.Join(h, p[2:])
		}
	}
	return p
}

func writeHookFileAtomic(path string, data []byte, defaultPerm os.FileMode) error {
	target := filelock.ResolveTarget(path)
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	perm := defaultPerm
	if perm == 0 {
		perm = 0o600
	}
	if info, err := os.Stat(target); err == nil {
		perm = info.Mode().Perm()
	}
	tmp, err := os.CreateTemp(dir, ".dodo-hook-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	renamed := false
	defer func() {
		if !renamed {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, target); err != nil {
		return err
	}
	renamed = true
	return nil
}

// HarnessBinaries uses the same executable aliases and order as discovery.
func HarnessBinaries(agentID string) []string {
	for _, spec := range externalHarnessSpecs {
		if spec.id == agentID {
			return append([]string(nil), spec.binaries...)
		}
	}
	return nil
}
