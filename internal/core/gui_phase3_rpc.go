package core

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"dodo/internal/agent/llm"
	"dodo/internal/config"
	"dodo/internal/daemon"
)

func (m *WorkspaceManager) guiConfigPath() string {
	m.mu.RLock()
	p := strings.TrimSpace(m.cfg.FilePath)
	m.mu.RUnlock()
	if p != "" {
		return p
	}
	return config.Path()
}

func (m *WorkspaceManager) reloadGUIConfig(cfgPath string) error {
	m.mu.RLock()
	root := m.root
	m.mu.RUnlock()
	reloaded, err := config.LoadWithOptions(config.LoadOptions{
		GlobalPath:    cfgPath,
		WorkspaceRoot: root,
	})
	if err != nil {
		return err
	}
	m.ReloadConfig(reloaded)
	m.publishEvent(daemon.MuxEvent{Type: "settings.changed"})
	m.emitChange()
	return nil
}

func normalizeHookScope(raw string) string {
	if strings.EqualFold(strings.TrimSpace(raw), "project") {
		return "project"
	}
	return "user"
}

func nonNilStrings(in []string) []string {
	if len(in) == 0 {
		return make([]string, 0)
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}

func (m *WorkspaceManager) detectGUIHarnesses(scope string) []daemon.GUIHarnessStatusDTO {
	scope = normalizeHookScope(scope)
	m.mu.RLock()
	root := m.root
	if aws := m.activeWorkspaceLocked(); aws != nil && aws.Root != "" {
		root = aws.Root
	}
	extra := append([]string(nil), m.cfg.ExtraPaths...)
	m.mu.RUnlock()

	raw := config.DetectExternalHarnesses(config.HarnessDetectOptions{
		ProjectDir: root,
		Project:    scope == "project",
		ExtraPaths: extra,
	})
	out := make([]daemon.GUIHarnessStatusDTO, 0, len(raw))
	for _, h := range raw {
		out = append(out, daemon.GUIHarnessStatusDTO{
			ID:           h.ID,
			Name:         h.Name,
			Detected:     h.Detected,
			BinaryPath:   h.BinaryPath,
			ConfigDirHit: h.ConfigDirHit,
			SupportsHook: h.SupportsHook,
			Hooked:       h.Hooked,
			NeedsRepair:  h.NeedsRepair,
			HookEvents:   nonNilStrings(h.HookEvents),
			HookIssues:   nonNilStrings(h.HookIssues),
			SettingsPath: h.SettingsPath,
			Scope:        scope,
			Note:         h.Note,
		})
	}
	return out
}

// --- Settings Snapshot & Save ---

func (m *WorkspaceManager) guiSettingsSnapshot(scope string) daemon.GUISettingsSnapshotResponse {
	scope = normalizeHookScope(scope)
	m.mu.RLock()
	cfg := m.cfg
	root := m.root
	m.mu.RUnlock()

	cfgPath := strings.TrimSpace(cfg.FilePath)
	if cfgPath == "" {
		cfgPath = config.Path()
	}

	na := cfg.NativeAgent
	pIDs := config.SortedProviderIDs(na.Providers)
	providers := make([]daemon.GUIProviderDTO, 0, len(pIDs))
	for _, pid := range pIDs {
		pc := na.Providers[pid]
		key, keySrc := config.ResolveProviderAPIKey(pid, pc, cfg.AgentSecrets)
		rawModels := na.ModelsForProvider(pid)
		models := make([]daemon.GUIModelConfigDTO, 0, len(rawModels))
		for _, mc := range rawModels {
			models = append(models, daemon.GUIModelConfigDTO{
				ID:               mc.ID,
				Name:             mc.Name,
				ContextWindow:    mc.ContextWindow,
				MaxOutputTokens:  mc.MaxOutputTokens,
				Disabled:         mc.Disabled,
				SupportsThinking: mc.SupportsThinking,
				SupportsTools:    mc.SupportsTools,
			})
		}
		providers = append(providers, daemon.GUIProviderDTO{
			ID:                pid,
			Kind:              pc.Kind,
			Name:              pc.Name,
			BaseURL:           pc.BaseURL,
			APIKeyEnv:         pc.APIKeyEnv,
			HasAPIKey:         key != "",
			APIKeySource:      keySrc,
			IsLocal:           config.ProviderIsLocal(pc),
			AllowInsecureHTTP: pc.AllowInsecureHTTP,
			TimeoutSec:        pc.TimeoutSec,
			PromptCacheTTL:    pc.PromptCacheTTL,
			Disabled:          pc.Disabled,
			HeaderCount:       len(pc.Headers),
			Models:            models,
		})
	}

	scrollback := cfg.TerminalScrollback
	if scrollback <= 0 {
		scrollback = 10000
	}
	notif := strings.TrimSpace(cfg.DesktopNotifications)
	if notif == "" {
		notif = "auto"
	}

	return daemon.GUISettingsSnapshotResponse{
		ConfigPath:               cfgPath,
		ProjectRoot:              root,
		FolderTrusted:            config.IsLocalFolderTrusted(cfg.TrustedFolders, root),
		DefaultAgent:             cfg.DefaultAgent,
		Shell:                    cfg.Shell,
		TerminalScrollback:       scrollback,
		DesktopNotifications:     notif,
		DefaultProvider:          na.DefaultProvider,
		DefaultModel:             na.DefaultModel,
		DefaultMode:              na.EffectiveMode(),
		ReasoningEffort:          na.ReasoningEffort,
		ThinkingDisplay:          na.UI.EffectiveThinkingDisplay(),
		AutoVerify:               na.EffectiveAutoVerify(),
		AutoCompact:              na.EffectiveAutoCompact(),
		CompactionThreshold:      na.EffectiveCompactionThreshold(),
		EnableRepoMap:            na.EffectiveEnableRepoMap(),
		SandboxCommands:          na.SandboxCommands,
		SensitiveFilePolicy:      na.EffectiveSensitiveFilePolicy(),
		RequireCommandPermission: na.EffectiveRequireCommandPermission(),
		PermissionTimeoutSec:     na.EffectivePermissionTimeoutSec(),
		Web: daemon.GUINativeWebDTO{
			Enabled:           na.Web.IsEnabled(),
			SearchProvider:    na.Web.SearchProvider,
			RequirePermission: na.Web.RequirePermission,
			TimeoutSeconds:    na.Web.TimeoutSeconds,
			MaxResults:        na.Web.MaxResults,
		},
		Providers: providers,
		Harnesses: m.detectGUIHarnesses(scope),
	}
}

func (m *WorkspaceManager) guiSettingsSave(req daemon.GUISettingsSaveRequest) (daemon.GUISettingsSnapshotResponse, error) {
	cfgPath := m.guiConfigPath()
	if cfgPath == "" {
		return daemon.GUISettingsSnapshotResponse{}, invalidControl("config path is unavailable")
	}

	if req.DefaultAgent != nil {
		if err := config.SaveDefaultAgent(cfgPath, *req.DefaultAgent); err != nil {
			return daemon.GUISettingsSnapshotResponse{}, invalidControl(err.Error())
		}
	}
	if req.Shell != nil {
		if err := config.SaveShell(cfgPath, *req.Shell); err != nil {
			return daemon.GUISettingsSnapshotResponse{}, invalidControl(err.Error())
		}
	}
	if req.TerminalScrollback != nil {
		if err := config.SaveTerminalScrollback(cfgPath, *req.TerminalScrollback); err != nil {
			return daemon.GUISettingsSnapshotResponse{}, invalidControl(err.Error())
		}
	}
	if req.DesktopNotifications != nil {
		if err := config.SaveDesktopNotifications(cfgPath, *req.DesktopNotifications); err != nil {
			return daemon.GUISettingsSnapshotResponse{}, invalidControl(err.Error())
		}
	}
	if req.TrustCurrentFolder != nil {
		m.mu.RLock()
		root := m.root
		curFolders := append([]string(nil), m.cfg.TrustedFolders...)
		m.mu.RUnlock()
		cleanedRoot := filepath.Clean(root)
		var next []string
		found := false
		for _, f := range curFolders {
			if filepath.Clean(f) == cleanedRoot {
				found = true
				if *req.TrustCurrentFolder {
					next = append(next, f)
				}
				continue
			}
			next = append(next, f)
		}
		if *req.TrustCurrentFolder && !found {
			next = append(next, cleanedRoot)
		}
		if err := config.SaveTrustedFolders(cfgPath, next); err != nil {
			return daemon.GUISettingsSnapshotResponse{}, invalidControl(err.Error())
		}
	}

	hasNative := req.DefaultMode != nil || req.ReasoningEffort != nil || req.ThinkingDisplay != nil ||
		req.AutoVerify != nil || req.AutoCompact != nil || req.CompactionThreshold != nil ||
		req.EnableRepoMap != nil || req.SandboxCommands != nil || req.SensitiveFilePolicy != nil ||
		req.RequireCommandPermission != nil || req.PermissionTimeoutSec != nil ||
		req.WebEnabled != nil || req.WebSearchProvider != nil || req.WebRequirePermission != nil ||
		req.WebTimeoutSeconds != nil || req.WebMaxResults != nil

	if hasNative {
		if err := config.UpdateNativeAgentConfig(cfgPath, func(na *config.NativeAgentConfig) error {
			if req.DefaultMode != nil {
				mode, ok := config.NormalizeAgentMode(*req.DefaultMode)
				if !ok {
					return fmt.Errorf("invalid defaultMode %q", *req.DefaultMode)
				}
				na.DefaultMode = mode
			}
			if req.ReasoningEffort != nil {
				eff, ok := config.NormalizeReasoningEffort(*req.ReasoningEffort)
				if !ok {
					return fmt.Errorf("invalid reasoningEffort %q", *req.ReasoningEffort)
				}
				na.ReasoningEffort = eff
			}
			if req.ThinkingDisplay != nil {
				td := strings.ToLower(strings.TrimSpace(*req.ThinkingDisplay))
				if !config.ValidThinkingDisplay(td) {
					return fmt.Errorf("invalid thinkingDisplay %q", *req.ThinkingDisplay)
				}
				na.UI.ThinkingDisplay = td
			}
			if req.AutoVerify != nil {
				av, ok := config.NormalizeAutoVerify(*req.AutoVerify)
				if !ok {
					return fmt.Errorf("invalid autoVerify %q", *req.AutoVerify)
				}
				na.AutoVerify = av
			}
			if req.AutoCompact != nil {
				v := *req.AutoCompact
				na.AutoCompact = &v
			}
			if req.CompactionThreshold != nil {
				v := *req.CompactionThreshold
				if v < 0.4 || v > 0.95 {
					return fmt.Errorf("compactionThreshold must be between 0.4 and 0.95")
				}
				na.CompactionThreshold = v
			}
			if req.EnableRepoMap != nil {
				v := *req.EnableRepoMap
				na.EnableRepoMap = &v
			}
			if req.SandboxCommands != nil {
				na.SandboxCommands = *req.SandboxCommands
			}
			if req.SensitiveFilePolicy != nil {
				pol := strings.ToLower(strings.TrimSpace(*req.SensitiveFilePolicy))
				switch pol {
				case "confirm", "block", "allow":
					na.SensitiveFilePolicy = pol
				default:
					return fmt.Errorf("invalid sensitiveFilePolicy %q", *req.SensitiveFilePolicy)
				}
			}
			if req.RequireCommandPermission != nil {
				v := *req.RequireCommandPermission
				na.RequireCommandPermission = &v
			}
			if req.PermissionTimeoutSec != nil {
				v := *req.PermissionTimeoutSec
				if v < 30 || v > 3600 {
					return fmt.Errorf("permissionTimeoutSec must be between 30 and 3600")
				}
				na.PermissionTimeoutSec = v
			}
			if req.WebEnabled != nil {
				v := *req.WebEnabled
				na.Web.Enabled = &v
			}
			if req.WebSearchProvider != nil {
				na.Web.SearchProvider = strings.TrimSpace(*req.WebSearchProvider)
			}
			if req.WebRequirePermission != nil {
				na.Web.RequirePermission = *req.WebRequirePermission
			}
			if req.WebTimeoutSeconds != nil {
				v := *req.WebTimeoutSeconds
				if v < 0 || v > 120 {
					return fmt.Errorf("web.timeoutSeconds must be between 0 and 120")
				}
				na.Web.TimeoutSeconds = v
			}
			if req.WebMaxResults != nil {
				v := *req.WebMaxResults
				if v < 0 || v > 10 {
					return fmt.Errorf("web.maxResults must be between 0 and 10")
				}
				na.Web.MaxResults = v
			}
			return nil
		}); err != nil {
			return daemon.GUISettingsSnapshotResponse{}, invalidControl(err.Error())
		}
	}

	if err := m.reloadGUIConfig(cfgPath); err != nil {
		return daemon.GUISettingsSnapshotResponse{}, invalidControl("reload config failed: " + err.Error())
	}
	return m.guiSettingsSnapshot("user"), nil
}

// --- Provider & Model Actions ---

func validateGUIProviderID(raw string) (string, error) {
	pID := strings.TrimSpace(raw)
	if pID == "" {
		return "", fmt.Errorf("providerId is required")
	}
	if strings.ContainsAny(pID, " \t\r\n\x00/\\{}$") {
		return "", fmt.Errorf("providerId cannot contain spaces, slashes, or braces")
	}
	return pID, nil
}

func validateGUIBaseURL(raw string, allowInsecureHTTP bool) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("baseUrl is required")
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return "", fmt.Errorf("baseUrl must be a valid http(s):// URL without credentials or fragments")
	}
	if port := u.Port(); port != "" {
		n, perr := strconv.Atoi(port)
		if perr != nil || n < 1 || n > 65535 {
			return "", fmt.Errorf("invalid port %q in baseUrl", port)
		}
	}
	h := strings.ToLower(strings.TrimSpace(u.Hostname()))
	isLoopback := h == "localhost" || h == "127.0.0.1" || h == "::1"
	if u.Scheme == "http" && !isLoopback && !allowInsecureHTTP {
		return "", fmt.Errorf("enable Allow Insecure HTTP for plain http:// LAN endpoints")
	}
	return raw, nil
}

func updateProviderSecret(cfgPath, providerID, apiKey string, clear bool) error {
	secrets, err := config.LoadAgentSecrets(cfgPath)
	if err != nil && !os.IsNotExist(err) {
		secrets = map[string]string{}
	}
	if secrets == nil {
		secrets = map[string]string{}
	}
	if clear {
		delete(secrets, providerID)
	} else {
		trimmed := strings.TrimSpace(apiKey)
		if trimmed == "" {
			return nil
		}
		secrets[providerID] = trimmed
	}
	return config.SaveAgentSecrets(cfgPath, secrets)
}

func (m *WorkspaceManager) guiProviderAction(ctx context.Context, req daemon.GUIProviderActionRequest) (daemon.GUIProviderActionResponse, error) {
	cfgPath := m.guiConfigPath()
	op := strings.ToLower(strings.TrimSpace(req.Op))
	resp := daemon.GUIProviderActionResponse{
		OK:           true,
		RemoteModels: make([]daemon.GUIRemoteModelDTO, 0),
	}

	switch op {
	case "fetch_models":
		pID, err := validateGUIProviderID(req.ProviderID)
		if err != nil {
			return resp, invalidControl(err.Error())
		}
		m.mu.RLock()
		cfg := m.cfg
		m.mu.RUnlock()
		pc, ok := cfg.NativeAgent.EffectiveProviderConfig(pID)
		if !ok {
			return resp, notFoundControl("provider not found: " + pID)
		}
		apiKey, _ := config.ResolveProviderAPIKey(pID, pc, cfg.AgentSecrets)
		fetchCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		remote, err := llm.FetchModels(fetchCtx, pID, pc, apiKey, "")
		if err != nil {
			return resp, invalidControl(err.Error())
		}
		models := make([]daemon.GUIRemoteModelDTO, 0, len(remote))
		for _, rm := range remote {
			models = append(models, daemon.GUIRemoteModelDTO{
				ID:              rm.ID,
				DisplayName:     rm.DisplayName,
				ContextWindow:   rm.ContextWindow,
				MaxOutputTokens: rm.MaxOutputTokens,
			})
		}
		resp.RemoteModels = models
		resp.Message = fmt.Sprintf("Fetched %d model(s) from %s", len(models), pID)
		return resp, nil

	case "upsert_provider":
		pID, err := validateGUIProviderID(req.ProviderID)
		if err != nil {
			return resp, invalidControl(err.Error())
		}
		baseURL, err := validateGUIBaseURL(req.BaseURL, req.AllowInsecureHTTP)
		if err != nil {
			return resp, invalidControl(err.Error())
		}
		kind := strings.ToLower(strings.TrimSpace(req.Kind))
		if !config.ValidProviderKind(kind) {
			kind = "openai-chat"
		}
		if err := config.UpdateNativeAgentConfig(cfgPath, func(na *config.NativeAgentConfig) error {
			if na.Providers == nil {
				na.Providers = map[string]config.LLMProviderConfig{}
			}
			pc := na.Providers[pID]
			pc.Kind = kind
			pc.Name = strings.TrimSpace(req.Name)
			pc.BaseURL = baseURL
			pc.APIKeyEnv = strings.TrimSpace(req.APIKeyEnv)
			pc.AllowInsecureHTTP = req.AllowInsecureHTTP
			pc.Disabled = req.Disabled
			if req.TimeoutSec > 0 {
				pc.TimeoutSec = req.TimeoutSec
			}
			if strings.TrimSpace(req.PromptCacheTTL) != "" {
				pc.PromptCacheTTL = strings.TrimSpace(req.PromptCacheTTL)
			}
			na.Providers[pID] = pc
			return nil
		}); err != nil {
			return resp, invalidControl(err.Error())
		}
		if req.ClearAPIKey || strings.TrimSpace(req.APIKey) != "" {
			if err := updateProviderSecret(cfgPath, pID, req.APIKey, req.ClearAPIKey); err != nil {
				return resp, invalidControl("save api key failed: " + err.Error())
			}
		}
		resp.Message = "Saved provider " + pID

	case "delete_provider":
		pID, err := validateGUIProviderID(req.ProviderID)
		if err != nil {
			return resp, invalidControl(err.Error())
		}
		if err := config.UpdateNativeAgentConfig(cfgPath, func(na *config.NativeAgentConfig) error {
			delete(na.Providers, pID)
			if na.DefaultProvider == pID {
				na.DefaultProvider = ""
				na.DefaultModel = ""
			}
			return nil
		}); err != nil {
			return resp, invalidControl(err.Error())
		}
		_ = updateProviderSecret(cfgPath, pID, "", true)
		resp.Message = "Deleted provider " + pID

	case "set_api_key":
		pID, err := validateGUIProviderID(req.ProviderID)
		if err != nil {
			return resp, invalidControl(err.Error())
		}
		if !req.ClearAPIKey && strings.TrimSpace(req.APIKey) == "" {
			return resp, invalidControl("apiKey is required (or set clearApiKey: true)")
		}
		if err := updateProviderSecret(cfgPath, pID, req.APIKey, req.ClearAPIKey); err != nil {
			return resp, invalidControl("save api key failed: " + err.Error())
		}
		if req.ClearAPIKey {
			resp.Message = "Cleared API key for " + pID
		} else {
			resp.Message = "Updated API key for " + pID
		}

	case "set_default_model":
		pID, err := validateGUIProviderID(req.ProviderID)
		if err != nil {
			return resp, invalidControl(err.Error())
		}
		mID := strings.TrimSpace(req.ModelID)
		if mID == "" {
			return resp, invalidControl("modelId is required")
		}
		if err := config.UpdateNativeAgentConfig(cfgPath, func(na *config.NativeAgentConfig) error {
			if _, ok := na.Providers[pID]; !ok {
				return fmt.Errorf("provider %q not found", pID)
			}
			na.DefaultProvider = pID
			na.DefaultModel = mID
			return nil
		}); err != nil {
			return resp, invalidControl(err.Error())
		}
		resp.Message = fmt.Sprintf("Default model set to %s / %s", pID, mID)

	case "upsert_model":
		pID, err := validateGUIProviderID(req.ProviderID)
		if err != nil {
			return resp, invalidControl(err.Error())
		}
		mID := strings.TrimSpace(req.ModelID)
		if mID == "" {
			return resp, invalidControl("modelId is required")
		}
		if err := config.UpdateNativeAgentConfig(cfgPath, func(na *config.NativeAgentConfig) error {
			pc, ok := na.Providers[pID]
			if !ok {
				return fmt.Errorf("provider %q not found", pID)
			}
			entry := config.ModelConfig{
				ID:              mID,
				Name:            strings.TrimSpace(req.ModelName),
				ContextWindow:   req.ContextWindow,
				MaxOutputTokens: req.MaxOutputTokens,
				Disabled:        req.ModelDisabled,
			}
			replaced := false
			for i := range pc.Models {
				if strings.EqualFold(pc.Models[i].ID, mID) {
					pc.Models[i] = entry
					replaced = true
					break
				}
			}
			if !replaced {
				pc.Models = append(pc.Models, entry)
			}
			na.Providers[pID] = pc
			return nil
		}); err != nil {
			return resp, invalidControl(err.Error())
		}
		resp.Message = fmt.Sprintf("Saved model %s on %s", mID, pID)

	case "delete_model":
		pID, err := validateGUIProviderID(req.ProviderID)
		if err != nil {
			return resp, invalidControl(err.Error())
		}
		mID := strings.TrimSpace(req.ModelID)
		if mID == "" {
			return resp, invalidControl("modelId is required")
		}
		if err := config.UpdateNativeAgentConfig(cfgPath, func(na *config.NativeAgentConfig) error {
			pc, ok := na.Providers[pID]
			if !ok {
				return fmt.Errorf("provider %q not found", pID)
			}
			next := make([]config.ModelConfig, 0, len(pc.Models))
			for _, mc := range pc.Models {
				if !strings.EqualFold(mc.ID, mID) {
					next = append(next, mc)
				}
			}
			pc.Models = next
			na.Providers[pID] = pc
			if na.DefaultProvider == pID && strings.EqualFold(na.DefaultModel, mID) {
				na.DefaultModel = ""
			}
			return nil
		}); err != nil {
			return resp, invalidControl(err.Error())
		}
		resp.Message = fmt.Sprintf("Removed model %s from %s", mID, pID)

	default:
		return resp, invalidControl("unknown provider action: " + req.Op)
	}

	if err := m.reloadGUIConfig(cfgPath); err != nil {
		return resp, invalidControl("reload config failed: " + err.Error())
	}
	snap := m.guiSettingsSnapshot("user")
	resp.Settings = &snap
	return resp, nil
}

// --- External CLI Hook Actions ---

func (m *WorkspaceManager) guiHookAction(req daemon.GUIHookActionRequest) (daemon.GUIHookActionResponse, error) {
	scope := normalizeHookScope(req.Scope)
	op := strings.ToLower(strings.TrimSpace(req.Op))
	if op == "" {
		op = "list"
	}

	resp := daemon.GUIHookActionResponse{
		OK:    true,
		Scope: scope,
	}

	m.mu.RLock()
	root := m.root
	if aws := m.activeWorkspaceLocked(); aws != nil && aws.Root != "" {
		root = aws.Root
	}
	m.mu.RUnlock()

	resolveSettingsPath := func(agentID string) (string, error) {
		norm, err := config.NormalizeHookAgentID(agentID)
		if err != nil {
			return "", err
		}
		return config.ExternalHookSettingsPath(norm, scope == "project", root, "")
	}

	switch op {
	case "list":
		resp.Harnesses = m.detectGUIHarnesses(scope)
		return resp, nil

	case "install", "repair":
		settingsPath, err := resolveSettingsPath(req.AgentID)
		if err != nil {
			return resp, invalidControl(err.Error())
		}
		norm, _ := config.NormalizeHookAgentID(req.AgentID)
		hookBin, resolved := config.ResolveHookBinary(norm, "")
		if _, err := config.InstallExternalHook(norm, settingsPath, hookBin, false); err != nil {
			return resp, invalidControl(err.Error())
		}
		if !resolved {
			resp.Message = fmt.Sprintf("Installed %s hook (%s), note: %q not found in PATH", norm, scope, hookBin)
		} else {
			resp.Message = fmt.Sprintf("Installed %s hook (%s)", norm, scope)
		}

	case "uninstall":
		settingsPath, err := resolveSettingsPath(req.AgentID)
		if err != nil {
			return resp, invalidControl(err.Error())
		}
		norm, _ := config.NormalizeHookAgentID(req.AgentID)
		res, err := config.UninstallExternalHook(norm, settingsPath)
		if err != nil {
			return resp, invalidControl(err.Error())
		}
		resp.Message = fmt.Sprintf("Removed %d hook entry(ies) for %s", res.Removed, norm)

	case "install_all", "repair_all":
		current := m.detectGUIHarnesses(scope)
		count, failed := 0, 0
		for _, h := range current {
			if !h.SupportsHook || h.SettingsPath == "" {
				continue
			}
			if op == "install_all" && (!h.Detected || h.Hooked) {
				continue
			}
			if op == "repair_all" && (!h.Hooked || !h.NeedsRepair) {
				continue
			}
			hookBin, _ := config.ResolveHookBinary(h.ID, "")
			if _, err := config.InstallExternalHook(h.ID, h.SettingsPath, hookBin, false); err != nil {
				failed++
			} else {
				count++
			}
		}
		if failed > 0 {
			resp.Message = fmt.Sprintf("Updated %d hook(s), %d failed", count, failed)
		} else {
			resp.Message = fmt.Sprintf("Updated %d hook(s) (%s)", count, scope)
		}

	case "test":
		settingsPath, err := resolveSettingsPath(req.AgentID)
		if err != nil {
			return resp, invalidControl(err.Error())
		}
		norm, _ := config.NormalizeHookAgentID(req.AgentID)
		insp := config.InspectExternalHook(norm, settingsPath)
		hookBin, binFound := config.ResolveHookBinary(norm, "")
		bridgeReady := m.HookBridgeURL() != ""
		ok := insp.Installed && !insp.NeedsRepair && binFound && bridgeReady
		summary := "Hook is healthy and ready (HTTP bridge active)"
		switch {
		case !insp.Installed:
			summary = "Hook is not installed yet"
		case insp.NeedsRepair:
			summary = "Hook is installed but needs repair"
		case !binFound:
			summary = fmt.Sprintf("Hook installed, but binary %q was not found in PATH", hookBin)
		case !bridgeReady:
			summary = "Hook installed, but Sheep HTTP hook bridge is not active"
		}
		resp.TestResult = &daemon.GUIHookTestResult{
			AgentID:       norm,
			OK:            ok,
			Installed:     insp.Installed,
			NeedsRepair:   insp.NeedsRepair,
			Binary:        hookBin,
			BinaryFound:   binFound,
			SettingsPath:  settingsPath,
			Events:        nonNilStrings(insp.Events),
			MissingEvents: nonNilStrings(insp.MissingEvents),
			Issues:        nonNilStrings(insp.Issues),
			Summary:       summary,
		}
		resp.Message = summary

	default:
		return resp, invalidControl("unknown hook action: " + req.Op)
	}

	resp.Harnesses = m.detectGUIHarnesses(scope)
	return resp, nil
}
