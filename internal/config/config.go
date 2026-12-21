package config

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"dodo/internal/terminal"
	"dodo/internal/toolpath"
)

func ValidActivityIconMode(mode string) bool {
	switch mode {
	case "auto", "nerd", "unicode", "ascii":
		return true
	}
	return false
}

func ValidDesktopNotificationMode(mode string) bool {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "", "auto", "always", "off":
		return true
	}
	return false
}

func (c Config) EffectiveDesktopNotifications() string {
	switch strings.ToLower(strings.TrimSpace(c.DesktopNotifications)) {
	case "always":
		return "always"
	case "off":
		return "off"
	default:
		return "auto"
	}
}

func ResolveActivityIcons(mode string, caps terminal.IconCapabilities) string {
	if caps.ExplicitOverride && (caps.ActivityIcons == "nerd" || caps.ActivityIcons == "unicode" || caps.ActivityIcons == "ascii") {
		return caps.ActivityIcons
	}
	switch mode {
	case "nerd", "unicode", "ascii":
		return mode
	}
	if caps.ActivityIcons == "nerd" || caps.ActivityIcons == "unicode" || caps.ActivityIcons == "ascii" {
		return caps.ActivityIcons
	}
	return "unicode"
}

type Theme struct {
	Name       string            `json:"name,omitempty"`
	Mode       string            `json:"mode,omitempty"`       // "", "auto", "dark", "light"
	Dark       string            `json:"dark,omitempty"`       // theme name when auto/dark resolves to dark (default "dodo")
	Light      string            `json:"light,omitempty"`      // theme name when auto/light resolves to light (default "github-light")
	GUI        string            `json:"gui,omitempty"`        // GUI client theme preset name (defaults to "mist-navy")
	Background string            `json:"background,omitempty"` // "#RRGGBB" or "transparent"
	Foreground string            `json:"foreground,omitempty"` // "#RRGGBB"
	Accent     string            `json:"accent,omitempty"`     // "#RRGGBB"
	Syntax     string            `json:"syntax,omitempty"`
	Success    string            `json:"success,omitempty"`
	Warning    string            `json:"warning,omitempty"`
	Danger     string            `json:"danger,omitempty"`
	Info       string            `json:"info,omitempty"`
	DiffAddBG  string            `json:"diffAddBg,omitempty"`
	DiffAddFG  string            `json:"diffAddFg,omitempty"`
	DiffDelBG  string            `json:"diffDelBg,omitempty"`
	DiffDelFG  string            `json:"diffDelFg,omitempty"`
	Surface    string            `json:"surface,omitempty"`
	Raised     string            `json:"raised,omitempty"`
	ChromeBG   string            `json:"chromeBg,omitempty"`
	Muted      string            `json:"muted,omitempty"`
	Disabled   string            `json:"disabled,omitempty"`
	Border     string            `json:"border,omitempty"`
	Selection  string            `json:"selection,omitempty"`
	ANSI       [16]string        `json:"ansi,omitempty"`
	Overrides  map[string]string `json:"overrides,omitempty"`
}

// ConfigSource tracks which configuration layer supplied an effective value.
type ConfigSource string

const (
	SourceDefault ConfigSource = "default"
	SourceGlobal  ConfigSource = "global"
	SourceProject ConfigSource = "project"
	SourceEnv     ConfigSource = "env"
	SourceCLI     ConfigSource = "cli"
)

// Config holds the streamlined dodo workbench configuration.
// Unknown JSON keys from earlier IDE/Remote versions are silently ignored on Load.
type Config struct {
	FilePath                   string                     `json:"-"`
	ProjectFilePath            string                     `json:"-"`
	Schema                     string                     `json:"$schema,omitempty"`
	ActivityIcons              string                     `json:"activityIcons"`
	MouseCapture               bool                       `json:"mouseCapture"`
	SidebarShowPanes           bool                       `json:"sidebarShowPanes,omitempty"`
	DesktopNotifications       string                     `json:"desktopNotifications,omitempty"`
	TrustedFolders             []string                   `json:"trustedFolders,omitempty"`
	Shell                      string                     `json:"shell"`
	ShellArgs                  []string                   `json:"shellArgs,omitempty"`
	ShellIntegration           *bool                      `json:"shellIntegration,omitempty"`
	TerminalScrollback         int                        `json:"terminalScrollback,omitempty"`
	TerminalNotificationsInbox *bool                      `json:"terminalNotificationsInbox,omitempty"`
	SessionRestore             string                     `json:"sessionRestore,omitempty"`   // "prompt" (default) | "auto" | "off"
	WindowSizePolicy           string                     `json:"windowSizePolicy,omitempty"` // "smallest" (default) | "latest"
	MultiClientMode            string                     `json:"multiClientMode,omitempty"`  // "mirror" (default) | "independent"
	ExtraPaths                 []string                   `json:"extraPaths,omitempty"`
	Tools                      map[string]string          `json:"tools,omitempty"`
	Theme                      Theme                      `json:"theme"`
	Keybindings                map[string]string          `json:"keybindings,omitempty"`
	Worktree                   WorktreeConfig             `json:"worktree,omitempty"`
	Scripts                    map[string]ProjectScript   `json:"scripts,omitempty"`
	Agents                     map[string]AgentConfig     `json:"agents,omitempty"`
	DefaultAgent               string                     `json:"defaultAgent,omitempty"`
	GroupPresets               map[string]GroupPreset     `json:"groupPresets,omitempty"`
	AgentReview                AgentReviewConfig          `json:"agentReview,omitempty"`
	NativeAgent                NativeAgentConfig          `json:"nativeAgent,omitempty"`
	SecretBackend              string                     `json:"secretBackend,omitempty"`
	AgentSecrets               map[string]string          `json:"-"`
	AgentMCPSecrets            map[string]BoundMCPSecret  `json:"-"`
	ProjectMCPServers          map[string]MCPServerConfig `json:"-"` // trusted .dodo/config.json(c) mcpServers (workspace-scoped, never global)
	Sources                    map[string]ConfigSource    `json:"-"`
	LoadWarnings               []string                   `json:"-"`
	UntrustedSkippedKeys       []string                   `json:"-"`
}

// HasUntrustedSkippedKey reports whether an untrusted project config skipped a
// top-level key (e.g. "worktree" or "scripts").
func (c Config) HasUntrustedSkippedKey(key string) bool {
	for _, k := range c.UntrustedSkippedKeys {
		if strings.EqualFold(k, key) {
			return true
		}
	}
	return false
}

func Default() Config {
	sh := terminal.DefaultShell()
	return Config{
		ActivityIcons:        "auto",
		MouseCapture:         true,
		DesktopNotifications: "auto",
		Shell:                sh,
		ShellIntegration:     BoolPtr(true),
		TerminalScrollback:   10000,
		SessionRestore:       "prompt",
		WindowSizePolicy:     "smallest",
		MultiClientMode:      "mirror",
		Theme:                ThemePresets()[0].Theme,
		Keybindings:          map[string]string{},
		Agents:               DefaultAgents(),
		NativeAgent:          DefaultNativeAgentConfig(),
	}
}

func Path() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		dir = "."
	}
	return filepath.Join(dir, "dodo", "config.json")
}

// ResolveGlobalConfigPath resolves the active global configuration file with
// precedence: explicit CLI flag > DODO_CONFIG env > existing config.jsonc >
// default UserConfigDir/dodo/config.json.
func ResolveGlobalConfigPath(explicitFlag string) string {
	if p := strings.TrimSpace(explicitFlag); p != "" {
		return expandTildePath(p)
	}
	if envPath := strings.TrimSpace(os.Getenv("DODO_CONFIG")); envPath != "" {
		return expandTildePath(envPath)
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		dir = "."
	}
	jsoncPath := filepath.Join(dir, "dodo", "config.jsonc")
	if info, err := os.Stat(jsoncPath); err == nil && !info.IsDir() {
		return jsoncPath
	}
	return filepath.Join(dir, "dodo", "config.json")
}

// ProjectMCPSource returns the workspace-scoped MCP source label for
// ProjectMCPServers (e.g. "workspace:.dodo/config.jsonc").
func (c Config) ProjectMCPSource() string {
	base := filepath.Base(strings.TrimSpace(c.ProjectFilePath))
	if base == "" || base == "." || base == string(filepath.Separator) {
		return "workspace:.dodo/config.jsonc"
	}
	return "workspace:.dodo/" + base
}

// ProjectDiscoveredMCPServers returns workspace-scoped DiscoveredMCPServer
// entries declared in a trusted project .dodo/config.json(c) file, tagged with
// a non-global Source and canonical BindingScope so they stay subject to
// workspace secret-env scrubbing and target-bound credential isolation.
func (c Config) ProjectDiscoveredMCPServers(bindingScope string) []DiscoveredMCPServer {
	if len(c.ProjectMCPServers) == 0 {
		return nil
	}
	source := c.ProjectMCPSource()
	scope := strings.TrimSpace(bindingScope)
	ids := make([]string, 0, len(c.ProjectMCPServers))
	for id := range c.ProjectMCPServers {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]DiscoveredMCPServer, 0, len(ids))
	for _, id := range ids {
		srv := CloneMCPServerConfig(c.ProjectMCPServers[id])
		entry := DiscoveredMCPServer{
			ID:           id,
			Source:       source,
			BindingScope: scope,
			Config:       srv,
		}
		if err := ValidateMCPServerConfig(id, srv); err != nil {
			entry.Error = err.Error()
		}
		out = append(out, entry)
	}
	return out
}

func Load(path string) (Config, error) {
	return LoadWithOptions(LoadOptions{GlobalPath: path})
}

// ShellIntegrationEnabled reports whether zero-config shell integration is enabled.
func (c Config) ShellIntegrationEnabled() bool {
	if c.ShellIntegration == nil {
		return true
	}
	return *c.ShellIntegration
}

// TerminalNotificationsToInbox reports whether OSC 9/99/777 notifications are also
// recorded in the human-targeted shared inbox.
func (c Config) TerminalNotificationsToInbox() bool {
	if c.TerminalNotificationsInbox == nil {
		return true
	}
	return *c.TerminalNotificationsInbox
}

func (c Config) ToolResolverConfig(disableSystemProbe bool) toolpath.ResolverConfig {
	return toolpath.ResolverConfig{
		ExtraPaths:         append([]string(nil), c.ExtraPaths...),
		ToolOverrides:      c.Tools,
		ShellProbeMode:     toolpath.ShellProbeLogin,
		DisableSystemProbe: disableSystemProbe,
	}
}

// ValidateTools validates tool override values (bare command, absolute path, or ~/path).
func ValidateTools(tools map[string]string) error {
	return validateToolsMap("tools", tools)
}

func validateToolsMap(prefix string, tools map[string]string) error {
	for id, raw := range tools {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		if s == "~" || strings.HasPrefix(s, "~/") || (filepath.Separator == '\\' && strings.HasPrefix(s, `~\`)) {
			continue
		}
		if !strings.ContainsRune(s, '/') && (filepath.Separator == '/' || !strings.ContainsRune(s, filepath.Separator)) {
			continue
		}
		if filepath.IsAbs(s) {
			continue
		}
		return fmt.Errorf("%s.%s: must be a bare command name, absolute path, or ~/path", prefix, id)
	}
	return nil
}

func BoolPtr(v bool) *bool { return &v }

// DoctorOptions supplies workspace and resolver context to DoctorWithOptions.
type DoctorOptions struct {
	WorkspaceRoot string
	Trusted       bool
	Resolver      *toolpath.Resolver
}

func Doctor(c Config) string {
	return DoctorWithOptions(c, DoctorOptions{})
}

func DoctorWithOptions(c Config, opts DoctorOptions) string {
	r := opts.Resolver
	if r == nil {
		r = toolpath.NewResolver(c.ToolResolverConfig(false))
	}
	out := "dodo environment check\n\nCore tools:\n"
	for _, tool := range []struct {
		id   string
		name string
	}{
		{"git", "git"},
		{"rg", "rg"},
		{"", c.Shell},
	} {
		cmdName := strings.TrimSpace(tool.name)
		if cmdName == "" {
			continue
		}
		res, e := r.Resolve(toolpath.ResolveRequest{
			ToolID:  tool.id,
			Primary: toolpath.Candidate{Command: cmdName},
		})
		if e != nil {
			out += fmt.Sprintf("  %-22s MISSING\n", cmdName)
		} else {
			out += fmt.Sprintf("  %-22s %s %s\n", cmdName, res.Path, res.Tag())
		}
	}

	out += "\ndodo (built-in agent):\n"
	if !c.NativeAgent.IsEnabled() {
		out += "  Status:                disabled (nativeAgent.enabled = false)\n"
	}
	provID, provCfg, model := ResolveActiveNativeProvider(c.NativeAgent, c.AgentSecrets)
	if provID != "" {
		_, keySrc := ResolveProviderAPIKey(provID, provCfg, c.AgentSecrets)
		if keySrc == "" {
			keySrc = "no key needed / unconfigured"
		}
		effort := c.NativeAgent.ReasoningEffort
		if effort == "" {
			effort = "default"
		}
		out += fmt.Sprintf("  Active provider:       %s (%s) [%s]\n", provID, model, keySrc)
		out += fmt.Sprintf("  Mode / Effort / UI:    %s · effort=%s · thinking=%s\n",
			c.NativeAgent.EffectiveMode(), effort, c.NativeAgent.UI.EffectiveThinkingDisplay())
		if c.NativeAgent.SubagentProvider != "" || c.NativeAgent.SubagentModel != "" {
			out += fmt.Sprintf("  Subagent override:     %s / %s\n", c.NativeAgent.SubagentProvider, c.NativeAgent.SubagentModel)
		}
		out += fmt.Sprintf("  MCP / Hooks / Skills:  %d MCP server(s), %d hook(s), %d disabled skill(s)\n",
			len(c.NativeAgent.MCPServers), len(c.NativeAgent.Hooks), len(c.NativeAgent.Skills.Disabled))
	} else {
		out += "  Active provider:       not configured (open Settings → Providers to add a provider and model)\n"
	}
	providers := c.NativeAgent.Providers
	out += "\nConfigured LLM Providers:\n"
	if len(providers) == 0 {
		out += "  (none — open Settings → Providers to add a connection)\n"
	} else {
		for _, id := range SortedProviderIDs(providers) {
			p := providers[id]
			if p.Disabled {
				out += fmt.Sprintf("  %-22s disabled\n", id)
				continue
			}
			_, src := ResolveProviderAPIKey(id, p, c.AgentSecrets)
			if src == "" {
				if ProviderIsLocal(p) {
					src = "local"
				} else {
					src = "no key"
				}
			}
			marker := " "
			if id == provID {
				marker = "*"
			}
			boundCount := len(c.NativeAgent.ModelsForProvider(id))
			out += fmt.Sprintf(" %s%-21s %-16s models=%-4d [%s]\n", marker, id, p.Kind, boundCount, src)
		}
	}
	models := c.NativeAgent.EffectiveModels()
	out += "\nConfigured Models:\n"
	if len(models) == 0 {
		out += "  (none — open Settings → Providers to add a model)\n"
	} else {
		for _, m := range models {
			marker := " "
			if m.Provider == provID && m.ID == model {
				marker = "*"
			}
			status := ""
			if m.Disabled {
				status = " [disabled]"
			}
			out += fmt.Sprintf(" %s%-21s %s%s\n", marker, m.Provider, m.ID, status)
		}
	}
	if len(c.LoadWarnings) > 0 {
		out += "\nConfig Warnings:\n"
		for _, w := range c.LoadWarnings {
			out += "  ! " + w + "\n"
		}
	}

	caps := terminal.DetectCurrentIconCapabilities()
	effIcons := ResolveActivityIcons(c.ActivityIcons, caps)
	out += fmt.Sprintf("\nTerminal:                %s (icons: %s)\n", caps.Terminal, effIcons)
	return out
}
