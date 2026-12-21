package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const SchemaDraftURL = "https://json-schema.org/draft/2020-12/schema"

// BuildJSONSchema derives a Draft 2020-12 JSON Schema for Dodo's config.json /
// config.jsonc directly from SettingMetadata and built-in presets.
func BuildJSONSchema() map[string]any {
	metaByID := make(map[string]SettingMeta)
	for _, m := range SettingMetadata() {
		metaByID[m.ID] = m
	}
	propFromMeta := func(id string, extra map[string]any) map[string]any {
		p := map[string]any{}
		if m, ok := metaByID[id]; ok {
			p["type"] = m.Type
			p["description"] = m.Description
			if len(m.Enum) > 0 {
				enum := make([]any, 0, len(m.Enum))
				for _, e := range m.Enum {
					enum = append(enum, e)
				}
				p["enum"] = enum
			}
			if m.Min != nil {
				p["minimum"] = *m.Min
			}
			if m.Max != nil {
				p["maximum"] = *m.Max
			}
			if m.Default != nil {
				p["default"] = m.Default
			}
		}
		for k, v := range extra {
			p[k] = v
		}
		return p
	}

	hexPattern := "^#[0-9a-fA-F]{6}$"

	hookSchema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"event": map[string]any{
				"type":        "string",
				"enum":        []string{"PreToolUse", "PostToolUse", "PostEdit", "Stop"},
				"description": "Lifecycle event triggering this hook",
			},
			"matchTool":  map[string]any{"type": "string", "description": "Optional tool name or '*' wildcard"},
			"command":    map[string]any{"type": "string", "description": "Executable binary or script path"},
			"args":       map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			"timeoutSec": map[string]any{"type": "integer", "minimum": 0, "maximum": 120, "default": 15},
			"disabled":   map[string]any{"type": "boolean", "default": false},
		},
		"required": []string{"event", "command"},
	}

	modelSchema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"id":                     map[string]any{"type": "string", "description": "Upstream model identifier sent to the provider API"},
			"name":                   map[string]any{"type": "string", "description": "Optional friendly display name"},
			"contextWindow":          map[string]any{"type": "integer", "minimum": 0},
			"maxOutputTokens":        map[string]any{"type": "integer", "minimum": 0},
			"inputPricePerMTok":      map[string]any{"type": "number", "minimum": 0},
			"outputPricePerMTok":     map[string]any{"type": "number", "minimum": 0},
			"cacheReadPricePerMTok":  map[string]any{"type": "number", "minimum": 0},
			"cacheWritePricePerMTok": map[string]any{"type": "number", "minimum": 0},
			"supportsThinking":       map[string]any{"type": "boolean"},
			"supportsTools":          map[string]any{"type": "boolean"},
			"disabled":               map[string]any{"type": "boolean"},
		},
		"required": []string{"id"},
	}

	providerSchema := map[string]any{
		"required": []string{"kind", "baseURL"},
		"type":     "object",
		"properties": map[string]any{
			"kind":              map[string]any{"type": "string", "enum": []string{"anthropic", "openai-chat", "openai-responses", "gemini"}},
			"name":              map[string]any{"type": "string"},
			"baseURL":           map[string]any{"type": "string", "format": "uri"},
			"apiKeyEnv":         map[string]any{"type": "string", "description": "Environment variable holding the API key"},
			"contextWindow":     map[string]any{"type": "integer", "minimum": 0},
			"maxOutputTokens":   map[string]any{"type": "integer", "minimum": 0},
			"models":            map[string]any{"type": "array", "items": modelSchema, "description": "Models available through this provider"},
			"headers":           map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}, "description": "Extra HTTP headers; supports ${env:VAR} and ${secret:KEY}"},
			"useSSHNetwork":     map[string]any{"type": "boolean"},
			"allowInsecureHTTP": map[string]any{"type": "boolean"},
			"timeoutSec":        map[string]any{"type": "integer", "minimum": 0, "maximum": 600, "default": 180},
			"promptCacheTTL":    map[string]any{"type": "string", "enum": []string{"5m", "1h", "auto"}, "description": "Anthropic prompt cache TTL override (5m, 1h, or auto)"},
			"disabled":          map[string]any{"type": "boolean"},
		},
	}

	mcpServerSchema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"transport":  map[string]any{"type": "string", "enum": []string{"stdio", "http", "streamable-http"}, "default": "stdio"},
			"command":    map[string]any{"type": "string"},
			"args":       map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			"url":        map[string]any{"type": "string", "format": "uri"},
			"env":        map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}, "description": "Environment variables; supports ${env:VAR} and ${secret:KEY}"},
			"headers":    map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}, "description": "HTTP headers; supports ${env:VAR} and ${secret:KEY}"},
			"timeoutSec": map[string]any{"type": "integer", "minimum": 0, "maximum": 300, "default": 30},
			"disabled":   map[string]any{"type": "boolean"},
		},
	}

	externalAgentHookSchema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"hooks":        map[string]any{"type": "array", "items": hookSchema},
			"inheritHooks": map[string]any{"type": "boolean", "default": false},
			"disabled":     map[string]any{"type": "boolean", "default": false},
		},
	}

	return map[string]any{
		"$schema":     SchemaDraftURL,
		"$id":         "https://dodo.dev/schemas/config.schema.json",
		"title":       "Dodo Configuration",
		"description": "Configuration schema for Dodo global (config.jsonc) and project (.dodo/config.jsonc) files.",
		"type":        "object",
		"properties": map[string]any{
			"$schema":                    map[string]any{"type": "string", "description": "JSON Schema URI or local file path for editor validation and completion"},
			"activityIcons":              propFromMeta("activityIcons", nil),
			"mouseCapture":               propFromMeta("mouseCapture", nil),
			"sidebarShowPanes":           propFromMeta("sidebarShowPanes", nil),
			"desktopNotifications":       propFromMeta("desktopNotifications", nil),
			"trustedFolders":             map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Global-only list of trusted workspace directories (ignored in project config)"},
			"shell":                      propFromMeta("shell", nil),
			"shellArgs":                  propFromMeta("shellArgs", map[string]any{"items": map[string]any{"type": "string"}}),
			"shellIntegration":           map[string]any{"type": "boolean", "default": true, "description": "Enable zero-config shell integration (OSC 133/7)"},
			"terminalScrollback":         propFromMeta("terminalScrollback", nil),
			"terminalNotificationsInbox": map[string]any{"type": "boolean", "default": true, "description": "Record terminal OSC 9/99/777 notifications in the shared inbox"},
			"sessionRestore":             map[string]any{"type": "string", "enum": []string{"auto", "prompt", "off"}, "default": "prompt", "description": "Workbench session resurrection policy on daemon startup"},
			"windowSizePolicy":           map[string]any{"type": "string", "enum": []string{"smallest", "latest"}, "default": "smallest", "description": "Viewport sizing policy when multiple clients attach"},
			"multiClientMode":            map[string]any{"type": "string", "enum": []string{"mirror", "independent"}, "default": "mirror", "description": "Multi-client view synchronization mode"},
			"extraPaths":                 propFromMeta("extraPaths", map[string]any{"items": map[string]any{"type": "string"}}),
			"tools":                      propFromMeta("tools", map[string]any{"additionalProperties": map[string]any{"type": "string"}}),
			"secretBackend":              propFromMeta("secretBackend", nil),
			"keybindings":                map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}},
			"worktree": map[string]any{
				"type":        "object",
				"description": "Git worktree lifecycle automation (trusted project configs only)",
				"properties": map[string]any{
					"copyFiles":          map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Relative paths or globs copied from repository root into newly created worktrees (e.g. .env, .env.local)"},
					"setup":              map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Shell commands executed inside a newly created worktree"},
					"teardown":           map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Shell commands executed before removing a worktree"},
					"setupTimeoutSec":    map[string]any{"type": "integer", "minimum": 0, "default": DefaultWorktreeSetupTimeoutSec},
					"teardownTimeoutSec": map[string]any{"type": "integer", "minimum": 0, "default": DefaultWorktreeTeardownTimeoutSec},
				},
			},
			"scripts": map[string]any{
				"type":        "object",
				"description": "Named project shortcut commands (trusted project configs only)",
				"additionalProperties": map[string]any{
					"oneOf": []any{
						map[string]any{"type": "string"},
						map[string]any{
							"type":     "object",
							"required": []string{"cmd"},
							"properties": map[string]any{
								"cmd":         map[string]any{"type": "string"},
								"cwd":         map[string]any{"type": "string"},
								"env":         map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}},
								"mode":        map[string]any{"type": "string", "enum": []string{ScriptModeOnce, ScriptModeService, ScriptModePopup}, "default": ScriptModeOnce},
								"title":       map[string]any{"type": "string"},
								"description": map[string]any{"type": "string"},
								"autoFocus":   map[string]any{"type": "boolean"},
							},
						},
					},
				},
			},
			"theme": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"name": func() map[string]any {
						p := propFromMeta("theme.name", nil)
						if enumVals, ok := p["enum"]; ok {
							delete(p, "enum")
							p["anyOf"] = []any{
								map[string]any{"enum": enumVals},
								map[string]any{"type": "string"},
							}
						}
						return p
					}(),
					"mode":  map[string]any{"type": "string", "enum": []string{"", "auto", "dark", "light"}, "description": "Theme polarity mode"},
					"dark":  map[string]any{"type": "string", "description": "Dark theme preset used in auto/dark mode"},
					"light": map[string]any{"type": "string", "description": "Light theme preset used in auto/light mode"},
					"gui":   map[string]any{"type": "string", "description": "GUI client theme preset name (defaults to mist-navy)"},
					"background": propFromMeta("theme.background", map[string]any{
						"anyOf": []any{
							map[string]any{"type": "string", "pattern": hexPattern},
							map[string]any{"type": "string", "enum": []string{"transparent", "none"}},
						},
					}),
					"foreground": propFromMeta("theme.foreground", map[string]any{"pattern": hexPattern}),
					"accent":     propFromMeta("theme.accent", map[string]any{"pattern": hexPattern}),
					"syntax":     propFromMeta("theme.syntax", nil),
					"success":    map[string]any{"type": "string", "pattern": hexPattern},
					"warning":    map[string]any{"type": "string", "pattern": hexPattern},
					"danger":     map[string]any{"type": "string", "pattern": hexPattern},
					"info":       map[string]any{"type": "string", "pattern": hexPattern},
					"diffAddBg":  map[string]any{"type": "string", "pattern": hexPattern},
					"diffAddFg":  map[string]any{"type": "string", "pattern": hexPattern},
					"diffDelBg":  map[string]any{"type": "string", "pattern": hexPattern},
					"diffDelFg":  map[string]any{"type": "string", "pattern": hexPattern},
					"surface":    map[string]any{"type": "string", "pattern": hexPattern},
					"raised":     map[string]any{"type": "string", "pattern": hexPattern},
					"chromeBg":   map[string]any{"type": "string", "pattern": hexPattern},
					"muted":      map[string]any{"type": "string", "pattern": hexPattern},
					"disabled":   map[string]any{"type": "string", "pattern": hexPattern},
					"border":     map[string]any{"type": "string", "pattern": hexPattern},
					"selection":  map[string]any{"type": "string", "pattern": hexPattern},
					"ansi": map[string]any{
						"type":     "array",
						"maxItems": 16,
						"items":    map[string]any{"type": "string", "pattern": "^(#[0-9a-fA-F]{6})?$"},
					},
					"overrides": map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}},
				},
			},
			"agentReview": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"defaultViewMode":   propFromMeta("agentReview.defaultViewMode", nil),
					"autoSaveOnReject":  map[string]any{"type": "boolean", "default": true},
					"autoAttachContext": map[string]any{"type": "boolean", "default": true},
				},
			},
			"agents": map[string]any{
				"type":                 "object",
				"description":          "Per-external-CLI-agent hook policies keyed by agent ID (e.g. claude, codex, gemini)",
				"additionalProperties": externalAgentHookSchema,
			},
			"groupPresets": map[string]any{
				"type":        "object",
				"description": "Reusable Agent Group presets keyed by preset ID (trusted project configs merge/override global and built-in presets)",
				"additionalProperties": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"description": map[string]any{"type": "string"},
						"topic":       map[string]any{"type": "string"},
						"policy": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"dispatchMode":          map[string]any{"type": "string", "enum": []string{"parallel", "sequential", "independent"}},
								"maxAgentHops":          map[string]any{"type": "integer", "minimum": 0, "maximum": 10},
								"maxDispatchesPerRound": map[string]any{"type": "integer", "minimum": 1, "maximum": 128},
								"maxParallelAgents":     map[string]any{"type": "integer", "minimum": 1, "maximum": 16},
								"roundTimeoutSec":       map[string]any{"type": "integer", "minimum": 1, "maximum": 86400},
								"requireMention":        map[string]any{"type": "boolean"},
								"allowAgentMentions":    map[string]any{"type": "boolean"},
								"autoAgentMentions":     map[string]any{"type": "boolean"},
								"allowAgentBroadcast":   map[string]any{"type": "boolean"},
								"replyTimeoutSec":       map[string]any{"type": "integer", "minimum": 10, "maximum": 3600},
							},
						},
						"members": map[string]any{
							"type": "array",
							"items": map[string]any{
								"type":     "object",
								"required": []string{"agent"},
								"properties": map[string]any{
									"agent":         map[string]any{"type": "string"},
									"alias":         map[string]any{"type": "string"},
									"role":          map[string]any{"type": "string"},
									"provider":      map[string]any{"type": "string"},
									"model":         map[string]any{"type": "string"},
									"privilegeMode": map[string]any{"type": "string", "enum": []string{"full", "workspace-write", "read-only", "default"}},
									"effort":        map[string]any{"type": "string"},
									"worktree":      map[string]any{"type": "string", "enum": []string{"shared", "worktree", "new"}},
									"hidden":        map[string]any{"type": "boolean"},
								},
							},
						},
					},
				},
			},
			"nativeAgent": map[string]any{
				"type":        "object",
				"description": "Configuration for the built-in Dodo coding agent",
				"properties": map[string]any{
					"enabled":            propFromMeta("nativeAgent.enabled", nil),
					"defaultProvider":    propFromMeta("nativeAgent.defaultProvider", nil),
					"defaultModel":       propFromMeta("nativeAgent.defaultModel", nil),
					"subagentProvider":   map[string]any{"type": "string"},
					"subagentModel":      propFromMeta("nativeAgent.subagentModel", nil),
					"compactionProvider": map[string]any{"type": "string", "description": "Optional secondary provider ID used for background context compaction"},
					"compactionModel":    map[string]any{"type": "string", "description": "Optional cheaper/faster model ID used for context compaction"},
					"fallbackModels": map[string]any{
						"type":        "array",
						"description": "Ordered fallback provider/model pairs tried on rate limits, overload, or transport errors",
						"items": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"provider": map[string]any{"type": "string"},
								"model":    map[string]any{"type": "string"},
							},
							"required": []string{"provider"},
						},
					},
					"promptCacheTTL":           map[string]any{"type": "string", "enum": []string{"5m", "1h", "auto"}, "description": "Prompt cache TTL policy (5m, 1h, or auto)"},
					"mcpDeferredLoading":       map[string]any{"type": "string", "enum": []string{"auto", "always", "never"}, "default": "auto", "description": "Deferred MCP tool discovery mode"},
					"defaultMode":              propFromMeta("nativeAgent.defaultMode", nil),
					"reasoningEffort":          propFromMeta("nativeAgent.reasoningEffort", nil),
					"contextWindow":            propFromMeta("nativeAgent.contextWindow", nil),
					"maxOutputTokens":          propFromMeta("nativeAgent.maxOutputTokens", nil),
					"maxStepsPerTurn":          propFromMeta("nativeAgent.maxStepsPerTurn", nil),
					"maxCostUSDPerTurn":        propFromMeta("nativeAgent.maxCostUSDPerTurn", nil),
					"autoCompact":              propFromMeta("nativeAgent.autoCompact", nil),
					"compactionThreshold":      propFromMeta("nativeAgent.compactionThreshold", nil),
					"backgroundCompaction":     propFromMeta("nativeAgent.backgroundCompaction", nil),
					"autoVerify":               propFromMeta("nativeAgent.autoVerify", nil),
					"enableRepoMap":            propFromMeta("nativeAgent.enableRepoMap", nil),
					"sandboxCommands":          propFromMeta("nativeAgent.sandboxCommands", nil),
					"sensitiveFilePolicy":      propFromMeta("nativeAgent.sensitiveFilePolicy", nil),
					"requireCommandPermission": propFromMeta("nativeAgent.requireCommandPermission", nil),
					"permissionTimeoutSec":     propFromMeta("nativeAgent.permissionTimeoutSec", nil),
					"providers":                map[string]any{"type": "object", "additionalProperties": providerSchema, "description": "Configured LLM API providers (connection & auth), keyed by unique provider ID"},
					"hooks":                    map[string]any{"type": "array", "items": hookSchema},
					"mcpServers":               map[string]any{"type": "object", "additionalProperties": mcpServerSchema},
					"web": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"enabled":           propFromMeta("nativeAgent.web.enabled", nil),
							"searchProvider":    propFromMeta("nativeAgent.web.searchProvider", nil),
							"requirePermission": propFromMeta("nativeAgent.web.requirePermission", nil),
							"timeoutSeconds":    propFromMeta("nativeAgent.web.timeoutSeconds", nil),
							"maxResults":        propFromMeta("nativeAgent.web.maxResults", nil),
						},
					},
					"skills": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"disabled":          map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
							"extraDirs":         map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
							"disableCompatDirs": map[string]any{"type": "boolean", "default": false},
						},
					},
					"ui": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"thinkingDisplay": propFromMeta("nativeAgent.ui.thinkingDisplay", nil),
							"showToolArgs":    propFromMeta("nativeAgent.ui.showToolArgs", nil),
							"showTimestamps":  propFromMeta("nativeAgent.ui.showTimestamps", nil),
							"showTokenSpeed":  propFromMeta("nativeAgent.ui.showTokenSpeed", nil),
						},
					},
				},
			},
		},
		"additionalProperties": true,
	}
}

// MarshalJSONSchema returns the formatted JSON Schema bytes.
func MarshalJSONSchema() ([]byte, error) {
	data, err := MarshalJSONClean(BuildJSONSchema())
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// DefaultSchemaPath returns the companion JSON Schema path next to configPath.
func DefaultSchemaPath(configPath string) string {
	dir := filepath.Dir(strings.TrimSpace(configPath))
	if dir == "" || dir == "." {
		dir = filepath.Dir(ResolveGlobalConfigPath(""))
	}
	return filepath.Join(dir, "config.schema.json")
}

// WriteJSONSchema writes the generated JSON Schema atomically to destPath.
func WriteJSONSchema(destPath string) (string, error) {
	dest := strings.TrimSpace(destPath)
	if dest == "" {
		dest = DefaultSchemaPath("")
	}
	dest = expandTildePath(dest)
	if abs, err := filepath.Abs(dest); err == nil {
		dest = abs
	}
	data, err := MarshalJSONSchema()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return "", err
	}
	if err := writeFileAtomicLocked(dest, data, 0o644); err != nil {
		return "", err
	}
	return dest, nil
}

// LinkJSONSchema writes "$schema" into configPath pointing to schemaPath (relative if sibling).
func LinkJSONSchema(configPath, schemaPath string) error {
	if strings.TrimSpace(configPath) == "" {
		return fmt.Errorf("config path is required")
	}
	ref := schemaPath
	if rel, err := filepath.Rel(filepath.Dir(configPath), schemaPath); err == nil && !strings.HasPrefix(rel, "..") {
		ref = "./" + filepath.ToSlash(rel)
	}
	return PatchSettings(configPath, []JSONCPatch{
		{Path: []string{"$schema"}, Value: ref},
	})
}
