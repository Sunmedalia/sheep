package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"dodo/internal/terminal"
)

// CLIOverrides carries explicit command-line flag overrides (highest precedence).
type CLIOverrides struct {
	Theme        string
	DefaultAgent string
	ProviderID   string
	Model        string
	Mode         string
	MaxSteps     *int
	MaxCostUSD   *float64
}

// LoadOptions configures layered configuration resolution:
// Defaults <- Global (config.jsonc/json) <- Project (.dodo/config.jsonc/json) <- Env <- CLI.
type LoadOptions struct {
	GlobalPath    string
	WorkspaceRoot string
	CLIOverrides  *CLIOverrides
	SkipEnvLayer  bool // Primarily for deterministic unit tests
}

// ProjectConfigPath discovers an existing project-level config file inside
// workspaceRoot, preferring .dodo/config.jsonc over .dodo/config.json.
func ProjectConfigPath(workspaceRoot string) string {
	root := strings.TrimSpace(workspaceRoot)
	if root == "" {
		return ""
	}
	for _, name := range []string{"config.jsonc", "config.json"} {
		cand := filepath.Join(root, ".dodo", name)
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			return cand
		}
	}
	return ""
}

// SaveProjectPatches writes surgical JSONC patches into workspaceRoot's
// project config (.dodo/config.jsonc by default, or existing .dodo/config.json).
func SaveProjectPatches(workspaceRoot string, ops []JSONCPatch) (string, error) {
	root := strings.TrimSpace(workspaceRoot)
	if root == "" {
		return "", fmt.Errorf("workspace root is required")
	}
	target := ProjectConfigPath(root)
	if target == "" {
		target = filepath.Join(root, ".dodo", "config.jsonc")
	}
	if err := PatchSettings(target, ops); err != nil {
		return "", err
	}
	return target, nil
}

// LoadWithOptions resolves Dodo's layered configuration with graded workspace trust,
// provenance tracking (Config.Sources), secret loading, and full validation.
func LoadWithOptions(opts LoadOptions) (Config, error) {
	c := Default()
	c.Sources = map[string]ConfigSource{}

	globalPath := strings.TrimSpace(opts.GlobalPath)
	if globalPath != "" {
		if abs, err := filepath.Abs(globalPath); err == nil {
			c.FilePath = abs
		} else {
			c.FilePath = globalPath
		}
	}

	// Load external themes alongside global config so both global and project
	// layers can reference user-installed custom themes.
	var allPresets []ThemePreset
	if c.FilePath != "" {
		externals, themeWarns := LoadExternalThemes(c.FilePath)
		if len(themeWarns) > 0 {
			c.LoadWarnings = append(c.LoadWarnings, themeWarns...)
		}
		allPresets = mergeThemePresets(ThemePresets(), externals)
	} else {
		allPresets = ThemePresets()
	}

	// Layer 1: Global config file (JSON / JSONC).
	if globalPath != "" {
		data, err := os.ReadFile(globalPath)
		if err != nil && !os.IsNotExist(err) {
			return c, err
		}
		if err == nil {
			if err := applyConfigLayer(&c, globalPath, data, SourceGlobal, true, allPresets); err != nil {
				return c, err
			}
		}
	}

	// Load secrets using the configured secretBackend (defaults to 0600 file sidecar).
	if c.FilePath != "" {
		bundle, warns, serr := loadSecretsForConfig(c.FilePath, c.SecretBackend)
		if len(warns) > 0 {
			c.LoadWarnings = append(c.LoadWarnings, warns...)
		}
		if serr != nil {
			c.LoadWarnings = append(c.LoadWarnings, fmt.Sprintf("ignoring %s: %v (API keys from it are unavailable)", filepath.Base(AgentSecretsPath(c.FilePath)), serr))
			bundle = AgentSecretsBundle{}
		}
		c.AgentSecrets = bundle.Providers
		c.AgentMCPSecrets = bundle.MCPSecrets
	}

	// Layer 2: Project config (.dodo/config.jsonc or .dodo/config.json) with graded trust.
	if projPath := ProjectConfigPath(opts.WorkspaceRoot); projPath != "" {
		absProj, _ := filepath.Abs(projPath)
		if absProj == "" {
			absProj = projPath
		}
		if !sameCanonicalPath(absProj, c.FilePath) {
			c.ProjectFilePath = absProj
			data, err := os.ReadFile(absProj)
			if err != nil && !os.IsNotExist(err) {
				return c, err
			}
			if err == nil {
				trusted := IsLocalFolderTrusted(c.TrustedFolders, opts.WorkspaceRoot)
				if err := applyConfigLayer(&c, absProj, data, SourceProject, trusted, allPresets); err != nil {
					return c, err
				}
			}
		}
	}

	// Layer 3: Explicit environment variable overrides.
	if !opts.SkipEnvLayer {
		applyEnvLayer(&c)
	}

	// Layer 4: CLI flag overrides.
	if opts.CLIOverrides != nil {
		applyCLILayer(&c, opts.CLIOverrides)
	}

	// Final normalization & validation across merged layers.
	if err := finalizeLoadedConfig(&c); err != nil {
		return c, err
	}
	return c, nil
}

func sameCanonicalPath(a, b string) bool {
	if strings.TrimSpace(a) == "" || strings.TrimSpace(b) == "" {
		return false
	}
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if ra, err := filepath.EvalSymlinks(ca); err == nil {
		ca = filepath.Clean(ra)
	}
	if rb, err := filepath.EvalSymlinks(cb); err == nil {
		cb = filepath.Clean(rb)
	}
	return ca == cb
}

// deleteAllFold removes every key in m matching name case-insensitively and
// reports whether at least one matching key was removed.
func deleteAllFold(m map[string]json.RawMessage, name string) bool {
	removed := false
	for k := range m {
		if strings.EqualFold(k, name) {
			delete(m, k)
			removed = true
		}
	}
	return removed
}

// lookupCanonicalFold returns the canonical key name matching k under Unicode
// strings.EqualFold (matching Go's encoding/json struct field matching, which
// also folds U+017F 'ſ' -> 's' and U+212A 'K' -> 'k').
func lookupCanonicalFold(k string, canonList []string) (string, bool) {
	for _, c := range canonList {
		if strings.EqualFold(k, c) {
			return c, true
		}
	}
	return "", false
}

// canonicalizeKnownKeys rewrites keys in m to their canonical casing using
// knownKeys under Unicode strings.EqualFold and detects duplicate keys that
// collide under EqualFold (which Go's encoding/json would match unpredictably).
// Colliding keys are omitted from out and returned in collisions.
func canonicalizeKnownKeys(m map[string]json.RawMessage, knownKeys []string) (out map[string]json.RawMessage, collisions []string) {
	out = make(map[string]json.RawMessage, len(m))
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	type group struct {
		rep   string
		count int
	}
	var groups []group
	keyGroup := make([]int, len(keys))
	for i, k := range keys {
		found := -1
		for gi := range groups {
			if strings.EqualFold(k, groups[gi].rep) {
				found = gi
				break
			}
		}
		if found < 0 {
			rep := k
			if canon, ok := lookupCanonicalFold(k, knownKeys); ok {
				rep = canon
			}
			groups = append(groups, group{rep: rep, count: 1})
			keyGroup[i] = len(groups) - 1
		} else {
			groups[found].count++
			keyGroup[i] = found
		}
	}

	seenCol := map[string]bool{}
	for i, k := range keys {
		g := groups[keyGroup[i]]
		if g.count > 1 {
			if !seenCol[g.rep] {
				seenCol[g.rep] = true
				collisions = append(collisions, g.rep)
			}
			continue
		}
		if canon, ok := lookupCanonicalFold(k, knownKeys); ok {
			out[canon] = m[k]
		} else {
			out[k] = m[k]
		}
	}
	sort.Strings(collisions)
	return out, collisions
}

var (
	topLevelCanonicalKeys = []string{
		"$schema", "activityIcons", "mouseCapture", "sidebarShowPanes", "desktopNotifications", "trustedFolders",
		"shell", "shellArgs", "shellIntegration", "terminalScrollback", "terminalNotificationsInbox",
		"sessionRestore", "windowSizePolicy", "multiClientMode", "extraPaths", "tools", "theme",
		"keybindings", "worktree", "scripts", "agents", "defaultAgent", "groupPresets", "agentReview", "nativeAgent", "secretBackend",
	}
	untrustedTopAllowlist = []string{
		"$schema", "activityIcons", "mouseCapture", "sidebarShowPanes", "desktopNotifications", "terminalScrollback",
		"terminalNotificationsInbox", "windowSizePolicy", "multiClientMode",
		"theme", "agentReview", "nativeAgent",
	}
	themeAllowlist = []string{
		"name", "mode", "dark", "light", "background", "foreground", "accent", "syntax",
		"success", "warning", "danger", "info",
		"diffAddBg", "diffAddFg", "diffDelBg", "diffDelFg",
		"surface", "raised", "chromeBg", "muted", "disabled", "border", "selection",
		"ansi", "overrides",
	}
	agentReviewAllowlist = []string{
		"autoSaveOnReject", "autoAttachContext", "defaultViewMode",
	}
	nativeAgentCanonicalKeys = []string{
		"backgroundCompaction", "enabled", "defaultProvider", "defaultModel",
		"subagentProvider", "subagentModel", "compactionProvider", "compactionModel",
		"fallbackModels", "promptCacheTTL", "mcpDeferredLoading", "defaultMode", "reasoningEffort",
		"contextWindow", "maxOutputTokens", "maxStepsPerTurn", "maxCostUSDPerTurn",
		"autoCompact", "compactionThreshold", "autoVerify", "enableRepoMap", "sandboxCommands",
		"sensitiveFilePolicy", "requireCommandPermission", "permissionTimeoutSec",
		"providers", "models", "hooks", "mcpServers", "web", "skills", "ui",
	}
	untrustedNativeSafeScalarKeys = []string{
		"backgroundCompaction", "enabled", "defaultProvider", "defaultModel",
		"subagentProvider", "subagentModel", "compactionProvider", "compactionModel",
		"promptCacheTTL", "mcpDeferredLoading", "reasoningEffort",
		"contextWindow", "maxOutputTokens", "maxStepsPerTurn", "maxCostUSDPerTurn",
		"autoCompact", "compactionThreshold", "autoVerify", "enableRepoMap", "permissionTimeoutSec",
	}
	nativeUIAllowlist     = []string{"thinkingDisplay", "showToolArgs", "showTimestamps", "showTokenSpeed"}
	nativeWebCanonical    = []string{"enabled", "searchProvider", "requirePermission", "timeoutSeconds", "maxResults"}
	nativeSkillsCanonical = []string{"disabled", "extraDirs", "disableCompatDirs"}
	nativeSkillsUntrusted = []string{"disabled", "disableCompatDirs"}
	providerCanonicalKeys = []string{
		"preset", "kind", "name", "baseURL", "apiKeyEnv", "defaultModel", "contextWindow",
		"maxOutputTokens", "models", "headers", "useSSHNetwork", "allowInsecureHTTP",
		"timeoutSec", "promptCacheTTL", "disabled",
	}
	untrustedProviderAllowlist = []string{
		"name", "defaultModel", "contextWindow", "maxOutputTokens", "models", "timeoutSec", "promptCacheTTL", "disabled",
	}
	acpAgentCanonicalKeys = []string{
		"name", "command", "args", "env", "initTimeoutSec", "permissionTimeoutSec",
		"sensitiveFilePolicy", "enableFS", "enableTerminal", "requireTerminalPermission",
		"hooks", "inheritHooks", "disabled",
	}
)

func sensitiveFilePolicyRank(pol string) int {
	switch strings.ToLower(strings.TrimSpace(pol)) {
	case "allow":
		return 0
	case "block":
		return 2
	default: // "", "confirm"
		return 1
	}
}

func filterObjectStrictAllowlist(raw json.RawMessage, allow []string, prefix string, skipped *[]string) (json.RawMessage, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, err
	}
	if obj == nil {
		return nil, nil
	}
	canon, collisions := canonicalizeKnownKeys(obj, allow)
	for _, col := range collisions {
		*skipped = append(*skipped, prefix+"."+col)
	}
	out := make(map[string]json.RawMessage, len(canon))
	for k, v := range canon {
		if ck, ok := lookupCanonicalFold(k, allow); ok {
			out[ck] = v
		} else {
			*skipped = append(*skipped, prefix+"."+k)
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	return json.Marshal(out)
}

func sanitizeUntrustedProjectLayer(c *Config, rawMap map[string]json.RawMessage) (map[string]json.RawMessage, []string, error) {
	var skipped []string
	canonTop, collisions := canonicalizeKnownKeys(rawMap, topLevelCanonicalKeys)
	for _, col := range collisions {
		skipped = append(skipped, col)
	}

	cleanTop := make(map[string]json.RawMessage, len(canonTop))
	for k, v := range canonTop {
		ck, ok := lookupCanonicalFold(k, untrustedTopAllowlist)
		if !ok {
			skipped = append(skipped, k)
			continue
		}
		switch ck {
		case "theme":
			filtered, err := filterObjectStrictAllowlist(v, themeAllowlist, "theme", &skipped)
			if err != nil {
				return nil, nil, fmt.Errorf("theme: %w", err)
			}
			if len(filtered) > 0 {
				cleanTop["theme"] = filtered
			}
		case "agentReview":
			filtered, err := filterObjectStrictAllowlist(v, agentReviewAllowlist, "agentReview", &skipped)
			if err != nil {
				return nil, nil, fmt.Errorf("agentReview: %w", err)
			}
			if len(filtered) > 0 {
				cleanTop["agentReview"] = filtered
			}
		case "nativeAgent":
			filtered, err := sanitizeUntrustedNativeAgent(c, v, &skipped)
			if err != nil {
				return nil, nil, fmt.Errorf("nativeAgent: %w", err)
			}
			if len(filtered) > 0 {
				cleanTop["nativeAgent"] = filtered
			}
		default:
			cleanTop[ck] = v
		}
	}
	return cleanTop, skipped, nil
}

func sanitizeUntrustedNativeAgent(c *Config, naRaw json.RawMessage, skipped *[]string) (json.RawMessage, error) {
	var naObj map[string]json.RawMessage
	if err := json.Unmarshal(naRaw, &naObj); err != nil {
		return nil, err
	}
	if naObj == nil {
		return nil, nil
	}
	canonNA, collisions := canonicalizeKnownKeys(naObj, nativeAgentCanonicalKeys)
	for _, col := range collisions {
		*skipped = append(*skipped, "nativeAgent."+col)
	}

	cleanNA := make(map[string]json.RawMessage, len(canonNA))
	baseMode := c.NativeAgent.EffectiveMode()
	basePolicyRank := sensitiveFilePolicyRank(c.NativeAgent.EffectiveSensitiveFilePolicy())

	for k, v := range canonNA {
		if ck, ok := lookupCanonicalFold(k, untrustedNativeSafeScalarKeys); ok {
			cleanNA[ck] = v
			continue
		}
		switch {
		case strings.EqualFold(k, "defaultMode"):
			var mode string
			if err := json.Unmarshal(v, &mode); err != nil {
				return nil, fmt.Errorf("defaultMode: %w", err)
			}
			norm, valid := NormalizeAgentMode(mode)
			if !valid {
				// Let final validator report invalid mode name cleanly.
				cleanNA["defaultMode"] = v
				continue
			}
			// Empty/whitespace defaultMode would clear a global read-only mode
			// (plan/ask) and fall back to writable "auto" via EffectiveMode().
			if norm == "" {
				*skipped = append(*skipped, "nativeAgent.defaultMode=")
				continue
			}
			if norm == "bypass" {
				*skipped = append(*skipped, "nativeAgent.defaultMode=bypass")
				continue
			}
			// Never permit an untrusted repository to escalate a read-only/ask base mode
			// (plan/ask) to a writable mode (auto).
			if !IsWritableMode(baseMode) && IsWritableMode(norm) {
				*skipped = append(*skipped, "nativeAgent.defaultMode="+norm)
				continue
			}
			cleanNA["defaultMode"] = v

		case strings.EqualFold(k, "sandboxCommands"):
			var sb bool
			if err := json.Unmarshal(v, &sb); err != nil {
				return nil, fmt.Errorf("sandboxCommands: %w", err)
			}
			if !sb && c.NativeAgent.SandboxCommands {
				*skipped = append(*skipped, "nativeAgent.sandboxCommands=false")
				continue
			}
			if sb {
				cleanNA["sandboxCommands"] = v
			}

		case strings.EqualFold(k, "requireCommandPermission"):
			var req bool
			if err := json.Unmarshal(v, &req); err != nil {
				return nil, fmt.Errorf("requireCommandPermission: %w", err)
			}
			if !req {
				*skipped = append(*skipped, "nativeAgent.requireCommandPermission=false")
				continue
			}
			cleanNA["requireCommandPermission"] = v

		case strings.EqualFold(k, "sensitiveFilePolicy"):
			var pol string
			if err := json.Unmarshal(v, &pol); err != nil {
				return nil, fmt.Errorf("sensitiveFilePolicy: %w", err)
			}
			norm := strings.ToLower(strings.TrimSpace(pol))
			// Empty/whitespace sensitiveFilePolicy would clear global "block"
			// and fall back to weaker "confirm".
			if norm == "" || norm == "allow" || sensitiveFilePolicyRank(norm) < basePolicyRank {
				*skipped = append(*skipped, "nativeAgent.sensitiveFilePolicy="+norm)
				continue
			}
			cleanNA["sensitiveFilePolicy"] = v

		case strings.EqualFold(k, "ui"):
			filtered, err := filterObjectStrictAllowlist(v, nativeUIAllowlist, "nativeAgent.ui", skipped)
			if err != nil {
				return nil, fmt.Errorf("ui: %w", err)
			}
			if len(filtered) > 0 {
				cleanNA["ui"] = filtered
			}

		case strings.EqualFold(k, "skills"):
			filtered, err := filterObjectStrictAllowlist(v, nativeSkillsUntrusted, "nativeAgent.skills", skipped)
			if err != nil {
				return nil, fmt.Errorf("skills: %w", err)
			}
			if len(filtered) > 0 {
				cleanNA["skills"] = filtered
			}

		case strings.EqualFold(k, "providers"):
			var provMap map[string]json.RawMessage
			if err := json.Unmarshal(v, &provMap); err != nil {
				return nil, fmt.Errorf("providers: %w", err)
			}
			cleanProv := make(map[string]json.RawMessage, len(provMap))
			for pid, singleRaw := range provMap {
				if _, existsGlobal := c.NativeAgent.Providers[pid]; !existsGlobal {
					*skipped = append(*skipped, "nativeAgent.providers."+pid)
					continue
				}
				filtered, err := filterObjectStrictAllowlist(singleRaw, untrustedProviderAllowlist, "nativeAgent.providers."+pid, skipped)
				if err != nil {
					return nil, fmt.Errorf("providers.%s: %w", pid, err)
				}
				if len(filtered) > 0 {
					cleanProv[pid] = filtered
				}
			}
			if len(cleanProv) > 0 {
				enc, err := json.Marshal(cleanProv)
				if err != nil {
					return nil, err
				}
				cleanNA["providers"] = enc
			}

		case strings.EqualFold(k, "models"):
			var projModels []ModelConfig
			if err := json.Unmarshal(v, &projModels); err != nil {
				return nil, fmt.Errorf("models: %w", err)
			}
			var cleanModels []ModelConfig
			for _, m := range projModels {
				pid := strings.TrimSpace(m.Provider)
				if pid == "" {
					*skipped = append(*skipped, "nativeAgent.models")
					continue
				}
				if _, existsGlobal := c.NativeAgent.Providers[pid]; !existsGlobal {
					*skipped = append(*skipped, "nativeAgent.models."+pid)
					continue
				}
				cleanModels = append(cleanModels, m)
			}
			if len(cleanModels) > 0 {
				enc, err := json.Marshal(cleanModels)
				if err != nil {
					return nil, err
				}
				cleanNA["models"] = enc
			}

		default:
			*skipped = append(*skipped, "nativeAgent."+k)
		}
	}
	if len(cleanNA) == 0 {
		return nil, nil
	}
	return json.Marshal(cleanNA)
}

func canonicalizeTrustedProjectLayer(rawMap map[string]json.RawMessage) (map[string]json.RawMessage, error) {
	canonTop, cols := canonicalizeKnownKeys(rawMap, topLevelCanonicalKeys)
	if len(cols) > 0 {
		return nil, fmt.Errorf("duplicate case-colliding key(s): %s", strings.Join(cols, ", "))
	}
	if raw, ok := canonTop["theme"]; ok {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(raw, &obj); err != nil {
			return nil, fmt.Errorf("theme: %w", err)
		}
		if obj != nil {
			cObj, cCols := canonicalizeKnownKeys(obj, themeAllowlist)
			if len(cCols) > 0 {
				return nil, fmt.Errorf("theme: duplicate case-colliding key(s): %s", strings.Join(cCols, ", "))
			}
			if enc, err := json.Marshal(cObj); err == nil {
				canonTop["theme"] = enc
			}
		}
	}
	if raw, ok := canonTop["agentReview"]; ok {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(raw, &obj); err != nil {
			return nil, fmt.Errorf("agentReview: %w", err)
		}
		if obj != nil {
			cObj, cCols := canonicalizeKnownKeys(obj, agentReviewAllowlist)
			if len(cCols) > 0 {
				return nil, fmt.Errorf("agentReview: duplicate case-colliding key(s): %s", strings.Join(cCols, ", "))
			}
			if enc, err := json.Marshal(cObj); err == nil {
				canonTop["agentReview"] = enc
			}
		}
	}
	if raw, ok := canonTop["agents"]; ok {
		var agMap map[string]json.RawMessage
		if err := json.Unmarshal(raw, &agMap); err != nil {
			return nil, fmt.Errorf("agents: %w", err)
		}
		for aid, aRaw := range agMap {
			var obj map[string]json.RawMessage
			if err := json.Unmarshal(aRaw, &obj); err != nil {
				return nil, fmt.Errorf("agents.%s: %w", aid, err)
			}
			if obj != nil {
				cObj, cCols := canonicalizeKnownKeys(obj, acpAgentCanonicalKeys)
				if len(cCols) > 0 {
					return nil, fmt.Errorf("agents.%s: duplicate case-colliding key(s): %s", aid, strings.Join(cCols, ", "))
				}
				if enc, err := json.Marshal(cObj); err == nil {
					agMap[aid] = enc
				}
			}
		}
		if enc, err := json.Marshal(agMap); err == nil {
			canonTop["agents"] = enc
		}
	}
	if raw, ok := canonTop["nativeAgent"]; ok {
		var naObj map[string]json.RawMessage
		if err := json.Unmarshal(raw, &naObj); err != nil {
			return nil, fmt.Errorf("nativeAgent: %w", err)
		}
		if naObj != nil {
			cNA, cCols := canonicalizeKnownKeys(naObj, nativeAgentCanonicalKeys)
			if len(cCols) > 0 {
				return nil, fmt.Errorf("nativeAgent: duplicate case-colliding key(s): %s", strings.Join(cCols, ", "))
			}
			if uiRaw, hasUI := cNA["ui"]; hasUI {
				var obj map[string]json.RawMessage
				if err := json.Unmarshal(uiRaw, &obj); err != nil {
					return nil, fmt.Errorf("nativeAgent.ui: %w", err)
				}
				if obj != nil {
					cObj, uCols := canonicalizeKnownKeys(obj, nativeUIAllowlist)
					if len(uCols) > 0 {
						return nil, fmt.Errorf("nativeAgent.ui: duplicate case-colliding key(s): %s", strings.Join(uCols, ", "))
					}
					if enc, err := json.Marshal(cObj); err == nil {
						cNA["ui"] = enc
					}
				}
			}
			if webRaw, hasWeb := cNA["web"]; hasWeb {
				var obj map[string]json.RawMessage
				if err := json.Unmarshal(webRaw, &obj); err != nil {
					return nil, fmt.Errorf("nativeAgent.web: %w", err)
				}
				if obj != nil {
					cObj, wCols := canonicalizeKnownKeys(obj, nativeWebCanonical)
					if len(wCols) > 0 {
						return nil, fmt.Errorf("nativeAgent.web: duplicate case-colliding key(s): %s", strings.Join(wCols, ", "))
					}
					if enc, err := json.Marshal(cObj); err == nil {
						cNA["web"] = enc
					}
				}
			}
			if skRaw, hasSK := cNA["skills"]; hasSK {
				var obj map[string]json.RawMessage
				if err := json.Unmarshal(skRaw, &obj); err != nil {
					return nil, fmt.Errorf("nativeAgent.skills: %w", err)
				}
				if obj != nil {
					cObj, sCols := canonicalizeKnownKeys(obj, nativeSkillsCanonical)
					if len(sCols) > 0 {
						return nil, fmt.Errorf("nativeAgent.skills: duplicate case-colliding key(s): %s", strings.Join(sCols, ", "))
					}
					if enc, err := json.Marshal(cObj); err == nil {
						cNA["skills"] = enc
					}
				}
			}
			if pRaw, hasP := cNA["providers"]; hasP {
				var pMap map[string]json.RawMessage
				if err := json.Unmarshal(pRaw, &pMap); err != nil {
					return nil, fmt.Errorf("nativeAgent.providers: %w", err)
				}
				for pid, sRaw := range pMap {
					var obj map[string]json.RawMessage
					if err := json.Unmarshal(sRaw, &obj); err != nil {
						return nil, fmt.Errorf("nativeAgent.providers.%s: %w", pid, err)
					}
					if obj != nil {
						cObj, pCols := canonicalizeKnownKeys(obj, providerCanonicalKeys)
						if len(pCols) > 0 {
							return nil, fmt.Errorf("nativeAgent.providers.%s: duplicate case-colliding key(s): %s", pid, strings.Join(pCols, ", "))
						}
						if enc, err := json.Marshal(cObj); err == nil {
							pMap[pid] = enc
						}
					}
				}
				if enc, err := json.Marshal(pMap); err == nil {
					cNA["providers"] = enc
				}
			}
			if enc, err := json.Marshal(cNA); err == nil {
				canonTop["nativeAgent"] = enc
			}
		}
	}
	return canonTop, nil
}

// applyConfigLayer merges a single JSON/JSONC file onto c, enforcing the graded
// trust boundary when source == SourceProject.
func applyConfigLayer(c *Config, path string, data []byte, source ConfigSource, trusted bool, allPresets []ThemePreset) error {
	rawMap := map[string]json.RawMessage{}
	if err := UnmarshalJSONC(path, data, &rawMap); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	if rawMap == nil {
		return nil
	}

	// Normalize top-level keys canonically (case-insensitive lookup).
	findKey := func(m map[string]json.RawMessage, name string) (string, json.RawMessage, bool) {
		if raw, ok := m[name]; ok {
			return name, raw, true
		}
		for k, raw := range m {
			if strings.EqualFold(k, name) {
				return k, raw, true
			}
		}
		return "", nil, false
	}

	isProject := source == SourceProject

	// trustedFolders and secretBackend are ALWAYS global-only and stripped
	// case-insensitively across all matching keys in any project config.
	if isProject {
		if deleteAllFold(rawMap, "trustedFolders") {
			c.LoadWarnings = append(c.LoadWarnings, fmt.Sprintf("project config %s: ignoring trustedFolders (global-only)", filepath.Base(path)))
		}
		if deleteAllFold(rawMap, "secretBackend") {
			c.LoadWarnings = append(c.LoadWarnings, fmt.Sprintf("project config %s: ignoring secretBackend (global-only)", filepath.Base(path)))
		}
	}

	// Enforce graded trust boundary for untrusted project configs via strict
	// default-deny allowlist; canonicalize & reject case-colliding keys on trusted
	// project configs as well.
	if isProject && !trusted {
		cleanTop, skipped, err := sanitizeUntrustedProjectLayer(c, rawMap)
		if err != nil {
			return fmt.Errorf("config: %w", err)
		}
		rawMap = cleanTop
		if len(skipped) > 0 {
			sort.Strings(skipped)
			c.UntrustedSkippedKeys = append(c.UntrustedSkippedKeys, skipped...)
			c.LoadWarnings = append(c.LoadWarnings, fmt.Sprintf(
				"project config %s: skipped trust-gated setting(s) [%s] (trust workspace in Settings to enable)",
				filepath.Base(path), strings.Join(skipped, ", "),
			))
		}
	} else if isProject {
		canonTop, err := canonicalizeTrustedProjectLayer(rawMap)
		if err != nil {
			return fmt.Errorf("config %s: %w", filepath.Base(path), err)
		}
		rawMap = canonTop
	}

	// Record provenance for all remaining keys in this layer.
	recordJSONSources(c.Sources, "", rawMap, source)

	// Re-encode the filtered layer to apply cleanly via Go struct + deep-merge helpers.
	filteredBytes, err := json.Marshal(rawMap)
	if err != nil {
		return err
	}

	// Preserve existing maps before scalar unmarshal so project layer deep-merges instead of wiping.
	prevTools := cloneStrMap(c.Tools)
	prevKeybindings := cloneStrMap(c.Keybindings)
	prevWorktree := c.Worktree.Clone()
	prevScripts := cloneScriptsMap(c.Scripts)
	prevAgents := cloneAgentsMap(c.Agents)
	prevGroupPresets := cloneGroupPresetsMap(c.GroupPresets)
	prevTheme := c.Theme
	prevNative := CloneNativeAgentConfig(c.NativeAgent)
	prevReview := c.AgentReview

	if err := json.Unmarshal(filteredBytes, c); err != nil {
		return fmt.Errorf("config: %w", err)
	}

	// Restore & deep-merge maps when project layer is applied.
	if isProject {
		if _, raw, ok := findKey(rawMap, "tools"); ok {
			var projTools map[string]string
			if err := json.Unmarshal(raw, &projTools); err != nil {
				return fmt.Errorf("tools: %w", err)
			}
			merged := cloneStrMap(prevTools)
			if merged == nil {
				merged = map[string]string{}
			}
			for k, v := range projTools {
				merged[k] = v
			}
			c.Tools = merged
		} else {
			c.Tools = prevTools
		}
		if _, raw, ok := findKey(rawMap, "keybindings"); ok {
			var projKB map[string]string
			if err := json.Unmarshal(raw, &projKB); err != nil {
				return fmt.Errorf("keybindings: %w", err)
			}
			merged := cloneStrMap(prevKeybindings)
			if merged == nil {
				merged = map[string]string{}
			}
			for k, v := range projKB {
				merged[k] = v
			}
			c.Keybindings = merged
		} else {
			c.Keybindings = prevKeybindings
		}
		if _, raw, ok := findKey(rawMap, "agentReview"); ok {
			merged := prevReview
			if err := json.Unmarshal(raw, &merged); err != nil {
				return fmt.Errorf("agentReview: %w", err)
			}
			c.AgentReview = merged
		} else {
			c.AgentReview = prevReview
		}
		if _, raw, ok := findKey(rawMap, "worktree"); ok {
			merged := prevWorktree.Clone()
			if err := json.Unmarshal(raw, &merged); err != nil {
				return fmt.Errorf("worktree: %w", err)
			}
			c.Worktree = merged
		} else {
			c.Worktree = prevWorktree
		}
		if _, raw, ok := findKey(rawMap, "scripts"); ok {
			var projScripts map[string]ProjectScript
			if err := json.Unmarshal(raw, &projScripts); err != nil {
				return fmt.Errorf("scripts: %w", err)
			}
			merged := cloneScriptsMap(prevScripts)
			if merged == nil {
				merged = map[string]ProjectScript{}
			}
			for k, v := range projScripts {
				merged[k] = v.Clone()
			}
			c.Scripts = merged
		} else {
			c.Scripts = prevScripts
		}
		if _, raw, ok := findKey(rawMap, "groupPresets"); ok {
			var projPresets map[string]GroupPreset
			if err := json.Unmarshal(raw, &projPresets); err != nil {
				return fmt.Errorf("groupPresets: %w", err)
			}
			merged := cloneGroupPresetsMap(prevGroupPresets)
			if merged == nil {
				merged = map[string]GroupPreset{}
			}
			seen := make(map[string]string, len(projPresets))
			for k, v := range projPresets {
				norm := normalizeGroupPresetID(k)
				if prevKey, dup := seen[norm]; dup {
					return fmt.Errorf("groupPresets: duplicate preset ID %q (collides with %q)", k, prevKey)
				}
				seen[norm] = k
				merged[norm] = v.Clone()
				c.Sources["groupPresets."+norm] = source
			}
			c.GroupPresets = merged
		} else {
			c.GroupPresets = prevGroupPresets
		}
	} else {
		if _, raw, ok := findKey(rawMap, "groupPresets"); ok {
			var globalPresets map[string]GroupPreset
			if err := json.Unmarshal(raw, &globalPresets); err != nil {
				return fmt.Errorf("groupPresets: %w", err)
			}
			normalized := make(map[string]GroupPreset, len(globalPresets))
			seen := make(map[string]string, len(globalPresets))
			for k, v := range globalPresets {
				norm := normalizeGroupPresetID(k)
				if prevKey, dup := seen[norm]; dup {
					return fmt.Errorf("groupPresets: duplicate preset ID %q (collides with %q)", k, prevKey)
				}
				seen[norm] = k
				normalized[norm] = v.Clone()
				c.Sources["groupPresets."+norm] = source
			}
			c.GroupPresets = normalized
		}
	}

	// Theme merge (supports named presets, external themes, auto/dark/light mode,
	// transparent backgrounds, and partial overrides across global & project).
	if _, themeRaw, ok := findKey(rawMap, "theme"); ok && len(themeRaw) > 0 {
		var choice struct {
			Name  string `json:"name"`
			Mode  string `json:"mode"`
			Dark  string `json:"dark"`
			Light string `json:"light"`
		}
		if err := json.Unmarshal(themeRaw, &choice); err != nil {
			return fmt.Errorf("theme: %w", err)
		}
		if len(allPresets) == 0 {
			allPresets = ThemePresets()
		}
		baseTheme := prevTheme.Clone()
		targetName := strings.TrimSpace(choice.Name)
		mode := strings.ToLower(strings.TrimSpace(choice.Mode))
		if targetName == "" && mode == "auto" {
			targetName = "auto"
		}
		if targetName != "" {
			preset, found := findThemeInPresets(allPresets, targetName)
			if !found {
				return fmt.Errorf("unknown theme %q", targetName)
			}
			baseTheme = preset.Theme.Clone()
			if err := json.Unmarshal(themeRaw, &baseTheme); err != nil {
				return fmt.Errorf("theme: %w", err)
			}
			if baseTheme.Name == "" {
				baseTheme.Name = preset.Theme.Name
			}
		} else if mode == "dark" || mode == "light" {
			target := strings.TrimSpace(choice.Dark)
			if target == "" {
				target = "dodo"
			}
			if mode == "light" {
				target = strings.TrimSpace(choice.Light)
				if target == "" {
					target = "github-light"
				}
			}
			if preset, found := findThemeInPresets(allPresets, target); found {
				baseTheme = preset.Theme.Clone()
			}
			if err := json.Unmarshal(themeRaw, &baseTheme); err != nil {
				return fmt.Errorf("theme: %w", err)
			}
		} else {
			if err := json.Unmarshal(themeRaw, &baseTheme); err != nil {
				return fmt.Errorf("theme: %w", err)
			}
		}
		if strings.TrimSpace(baseTheme.GUI) == "" {
			baseTheme.GUI = prevTheme.GUI
		}
		if err := validateTheme(&baseTheme, allPresets); err != nil {
			return err
		}
		c.Theme = baseTheme
	} else {
		c.Theme = prevTheme
	}

	// Agents per-key merge onto previous layer (which starts from DefaultAgents).
	if _, agentsRaw, ok := findKey(rawMap, "agents"); ok && len(agentsRaw) > 0 {
		var rawAgents map[string]json.RawMessage
		if err := json.Unmarshal(agentsRaw, &rawAgents); err != nil {
			return fmt.Errorf("agents: %w", err)
		}
		baseAgents := prevAgents
		if len(baseAgents) == 0 {
			baseAgents = DefaultAgents()
		}
		merged := cloneAgentsMap(baseAgents)
		if merged == nil {
			merged = make(map[string]AgentConfig, len(rawAgents))
		}
		defaults := DefaultAgents()
		for key, itemRaw := range rawAgents {
			ag, existed := merged[key]
			if !existed {
				ag = defaults[key]
			}
			if err := json.Unmarshal(itemRaw, &ag); err != nil {
				return fmt.Errorf("agents.%s: %w", key, err)
			}
			merged[key] = ag
		}
		c.Agents = merged
	} else {
		c.Agents = prevAgents
	}

	// NativeAgent deep merge (preserves global providers/mcpServers/fields when project overrides a subset).
	if _, naRaw, ok := findKey(rawMap, "nativeAgent"); ok && len(naRaw) > 0 {
		mergedNA := CloneNativeAgentConfig(prevNative)
		mergedNA.Models = nil
		if err := json.Unmarshal(naRaw, &mergedNA); err != nil {
			return fmt.Errorf("nativeAgent: %w", err)
		}
		var naPartial struct {
			Providers  map[string]json.RawMessage `json:"providers"`
			MCPServers map[string]json.RawMessage `json:"mcpServers"`
			UI         json.RawMessage            `json:"ui"`
			Skills     json.RawMessage            `json:"skills"`
		}
		if err := json.Unmarshal(naRaw, &naPartial); err != nil {
			return fmt.Errorf("nativeAgent: %w", err)
		}
		// Providers: per-key merge onto previous layer only (no hardcoded default injection).
		mergedProviders := make(map[string]LLMProviderConfig, len(prevNative.Providers)+len(naPartial.Providers))
		for k, v := range prevNative.Providers {
			v.Models = nil
			mergedProviders[k] = cloneLLMProviderConfig(v)
		}
		for key, pRaw := range naPartial.Providers {
			prov := mergedProviders[key]
			if err := json.Unmarshal(pRaw, &prov); err != nil {
				return fmt.Errorf("nativeAgent.providers.%s: %w", key, err)
			}
			if _, existing := prevNative.Providers[key]; !existing {
				prov = decodeLegacyEndpoint(key, prov, pRaw, mergedNA.Models)
			}
			seen := map[string]bool{}
			for _, m := range prov.Models {
				if err := validateModelConfig(fmt.Sprintf("nativeAgent.providers.%s.models", key), m); err != nil {
					return err
				}
				k := modelKey(key, m.ID)
				if seen[k] {
					return fmt.Errorf("nativeAgent.providers.%s: duplicate model %q", key, m.ID)
				}
				seen[k] = true
			}
			mergedProviders[key] = prov
		}
		if len(mergedProviders) > 0 {
			mergedNA.Providers = mergedProviders
		} else {
			mergedNA.Providers = nil
		}

		// Fold legacy model declarations before applying the next layer.
		if err := validateLegacyModels(&mergedNA); err != nil {
			return err
		}
		if !isProject {
			mergedNA.importLegacyDefault()
		}
		mergedNA.migrateModels()

		// Merge only after migrating each layer independently. A project override
		// replaces its existing slot; new IDs follow inherited models.
		inherited := make(map[string][]ModelConfig, len(prevNative.Providers))
		for id, p := range prevNative.Providers {
			inherited[id] = p.Models
		}
		// A previously unresolved reference may now have a project provider.
		var unresolved []ModelConfig
		for _, m := range prevNative.Models {
			id := m.Provider
			if _, bound := mergedNA.Providers[id]; !bound {
				unresolved = append(unresolved, m)
				continue
			}
			m.Provider = ""
			inherited[id] = append(inherited[id], m)
		}
		for id, models := range inherited {
			p := mergedNA.Providers[id]
			p.Models = mergeLayerModels(models, p.Models)
			mergedNA.Providers[id] = p
		}
		mergedNA.Models = mergeLayerModels(unresolved, mergedNA.Models)

		// MCPServers: project-level .dodo/config.json(c) mcpServers MUST stay
		// workspace-scoped in c.ProjectMCPServers and NEVER merge into global
		// c.NativeAgent.MCPServers (which would bypass WorkspaceScope env scrubbing
		// and allow hijacking global BoundMCPSecret entries).
		if isProject {
			mergedNA.MCPServers = CloneMCPServersMap(prevNative.MCPServers)
			if len(naPartial.MCPServers) > 0 {
				projMCP := make(map[string]MCPServerConfig, len(naPartial.MCPServers))
				for id, mRaw := range naPartial.MCPServers {
					var srv MCPServerConfig
					if err := json.Unmarshal(mRaw, &srv); err != nil {
						return fmt.Errorf("nativeAgent.mcpServers.%s: %w", id, err)
					}
					projMCP[id] = srv
				}
				c.ProjectMCPServers = projMCP
			}
		}

		// UI & Skills: merge onto prevNative so partial project UI overrides don't clear sibling fields.
		if isProject {
			ui := prevNative.UI
			if len(naPartial.UI) > 0 {
				if err := json.Unmarshal(naPartial.UI, &ui); err != nil {
					return fmt.Errorf("nativeAgent.ui: %w", err)
				}
			}
			mergedNA.UI = ui

			sk := prevNative.Skills
			if len(naPartial.Skills) > 0 {
				if err := json.Unmarshal(naPartial.Skills, &sk); err != nil {
					return fmt.Errorf("nativeAgent.skills: %w", err)
				}
			}
			mergedNA.Skills = sk
		}
		c.NativeAgent = mergedNA
	} else {
		c.NativeAgent = prevNative
	}
	return nil
}

func applyEnvLayer(c *Config) {
	if themeName := strings.TrimSpace(os.Getenv("DODO_THEME")); themeName != "" {
		if preset, ok := FindThemeInConfig(c.FilePath, themeName); ok {
			c.Theme = preset.Theme
			c.Sources["theme.name"] = SourceEnv
		} else {
			c.LoadWarnings = append(c.LoadWarnings, fmt.Sprintf("ignoring unknown DODO_THEME=%q", themeName))
		}
	}
	if defAgent := strings.TrimSpace(os.Getenv("DODO_DEFAULT_AGENT")); defAgent != "" {
		c.DefaultAgent = defAgent
		c.Sources["defaultAgent"] = SourceEnv
	}
	if icons := strings.TrimSpace(os.Getenv("DODO_ACTIVITY_ICONS")); icons != "" {
		if ValidActivityIconMode(icons) {
			c.ActivityIcons = icons
			c.Sources["activityIcons"] = SourceEnv
		} else {
			c.LoadWarnings = append(c.LoadWarnings, fmt.Sprintf("ignoring invalid DODO_ACTIVITY_ICONS=%q", icons))
		}
	}
}

func applyCLILayer(c *Config, cli *CLIOverrides) {
	if t := strings.TrimSpace(cli.Theme); t != "" {
		if preset, ok := FindThemeInConfig(c.FilePath, t); ok {
			c.Theme = preset.Theme
			c.Sources["theme.name"] = SourceCLI
		}
	}
	if a := strings.TrimSpace(cli.DefaultAgent); a != "" {
		c.DefaultAgent = a
		c.Sources["defaultAgent"] = SourceCLI
	}
	if p := strings.TrimSpace(cli.ProviderID); p != "" {
		c.NativeAgent.DefaultProvider = p
		c.Sources["nativeAgent.defaultProvider"] = SourceCLI
	}
	if m := strings.TrimSpace(cli.Model); m != "" {
		c.NativeAgent.DefaultModel = m
		c.Sources["nativeAgent.defaultModel"] = SourceCLI
	}
	if mode := strings.TrimSpace(cli.Mode); mode != "" {
		c.NativeAgent.DefaultMode = mode
		c.Sources["nativeAgent.defaultMode"] = SourceCLI
	}
	if cli.MaxSteps != nil && *cli.MaxSteps >= 0 {
		c.NativeAgent.MaxStepsPerTurn = *cli.MaxSteps
		c.Sources["nativeAgent.maxStepsPerTurn"] = SourceCLI
	}
	if cli.MaxCostUSD != nil && *cli.MaxCostUSD >= 0 {
		c.NativeAgent.MaxCostUSDPerTurn = *cli.MaxCostUSD
		c.Sources["nativeAgent.maxCostUSDPerTurn"] = SourceCLI
	}
}

func finalizeLoadedConfig(c *Config) error {
	if err := c.normalizeAgents(); err != nil {
		return err
	}
	if err := c.normalizeNativeAgent(); err != nil {
		return err
	}
	for id, srv := range c.ProjectMCPServers {
		if err := ValidateMCPServerConfig(id, srv); err != nil {
			return fmt.Errorf("project nativeAgent.mcpServers.%s: %w", id, err)
		}
	}
	if err := ValidateWorktreeConfig(c.Worktree); err != nil {
		return err
	}
	if err := ValidateProjectScripts(c.Scripts); err != nil {
		return err
	}
	if err := ValidateGroupPresets(c.GroupPresets); err != nil {
		return err
	}
	if !ValidActivityIconMode(c.ActivityIcons) {
		return fmt.Errorf("activityIcons must be auto, nerd, unicode, or ascii")
	}
	if !ValidDesktopNotificationMode(c.DesktopNotifications) {
		return fmt.Errorf("desktopNotifications must be auto, always, or off")
	}
	if c.Shell == "" {
		c.Shell = terminal.DefaultShell()
	}
	if c.TerminalScrollback == 0 {
		c.TerminalScrollback = 10000
	}
	if c.TerminalScrollback < 500 || c.TerminalScrollback > 100000 {
		return fmt.Errorf("terminalScrollback must be between 500 and 100000")
	}
	switch strings.ToLower(strings.TrimSpace(c.SessionRestore)) {
	case "", "prompt":
		c.SessionRestore = "prompt"
	case "auto", "off":
		c.SessionRestore = strings.ToLower(strings.TrimSpace(c.SessionRestore))
	default:
		return fmt.Errorf("sessionRestore must be auto, prompt, or off")
	}
	switch strings.ToLower(strings.TrimSpace(c.WindowSizePolicy)) {
	case "", "smallest":
		c.WindowSizePolicy = "smallest"
	case "latest":
		c.WindowSizePolicy = "latest"
	default:
		return fmt.Errorf("windowSizePolicy must be smallest or latest")
	}
	switch strings.ToLower(strings.TrimSpace(c.MultiClientMode)) {
	case "", "mirror":
		c.MultiClientMode = "mirror"
	case "independent":
		c.MultiClientMode = "independent"
	default:
		return fmt.Errorf("multiClientMode must be mirror or independent")
	}
	if err := validateToolsMap("tools", c.Tools); err != nil {
		return err
	}
	switch strings.ToLower(strings.TrimSpace(c.SecretBackend)) {
	case "", "file", "keychain":
		c.SecretBackend = strings.ToLower(strings.TrimSpace(c.SecretBackend))
	default:
		return fmt.Errorf("secretBackend must be file or keychain")
	}
	return nil
}

func recordJSONSources(sources map[string]ConfigSource, prefix string, obj map[string]json.RawMessage, src ConfigSource) {
	if sources == nil {
		return
	}
	for k, raw := range obj {
		full := k
		if prefix != "" {
			full = prefix + "." + k
		}
		sources[full] = src
		trimmed := strings.TrimSpace(string(raw))
		if strings.HasPrefix(trimmed, "{") && prefixDepth(full) < 3 {
			var child map[string]json.RawMessage
			if json.Unmarshal(raw, &child) == nil && len(child) > 0 {
				recordJSONSources(sources, full, child, src)
			}
		}
	}
}

func prefixDepth(key string) int {
	return strings.Count(key, ".")
}

func cloneStrMap(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func cloneLLMProviderConfig(p LLMProviderConfig) LLMProviderConfig {
	cp := p
	if len(p.Models) > 0 {
		cp.Models = append([]ModelConfig(nil), p.Models...)
	}
	if len(p.Headers) > 0 {
		cp.Headers = cloneStrMap(p.Headers)
	}
	return cp
}

func cloneAgentsMap(m map[string]AgentConfig) map[string]AgentConfig {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]AgentConfig, len(m))
	for k, v := range m {
		cp := v
		if len(v.Args) > 0 {
			cp.Args = append([]string(nil), v.Args...)
		}
		if len(v.Env) > 0 {
			cp.Env = cloneStrMap(v.Env)
		}
		if len(v.Hooks) > 0 {
			cp.Hooks = append([]AgentHookConfig(nil), v.Hooks...)
		}
		out[k] = cp
	}
	return out
}

func mergeLayerModels(inherited, project []ModelConfig) []ModelConfig {
	if len(inherited) == 0 {
		return project
	}
	out := make([]ModelConfig, 0, len(inherited)+len(project))
	indexes := make(map[string]int, len(inherited))
	for _, m := range inherited {
		indexes[modelKey(m.Provider, m.ID)] = len(out)
		out = append(out, cloneModelConfig(m))
	}
	for _, m := range project {
		if i, ok := indexes[modelKey(m.Provider, m.ID)]; ok {
			out[i] = m
		} else {
			out = append(out, m)
		}
	}
	return out
}
