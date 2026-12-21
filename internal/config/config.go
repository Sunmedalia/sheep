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
	DesktopNotifications       string                     `json:"desktopNotifications,omitempty"`
	TrustedFolders             []string                   `json:"trustedFolders,omitempty"`
	Shell                      string                     `json:"shell"`
	ShellArgs                  []string                   `json:"shellArgs,omitempty"`
	ShellIntegration           *bool                      `json:"shellIntegration,omitempty"`
	TerminalScrollback         int                        `json:"terminalScrollback,omitempty"`
	TerminalNotificationsInbox *bool                      `json:"terminalNotificationsInbox,omitempty"`
	SessionRestore             string                     `json:"sessionRestore,omitempty"` // "prompt" (default) | "auto" | "off"
	ExtraPaths                 []string                   `json:"extraPaths,omitempty"`
	Tools                      map[string]string          `json:"tools,omitempty"`
	Theme                      Theme                      `json:"theme"`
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
		DesktopNotifications: "auto",
		Shell:                sh,
		ShellIntegration:     BoolPtr(true),
		TerminalScrollback:   10000,
		SessionRestore:       "prompt",
		Theme:                ThemePresets()[0].Theme,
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
