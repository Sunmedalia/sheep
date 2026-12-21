package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"

	"dodo/internal/filelock"
)

var settingsSaveMu sync.Mutex

// Merge only the requested fields, preserving unknown keys, comments (JSONC),
// permissions and config symlinks. Cross-process file locking + atomic
// replacement protects concurrent daemons and the first settings save.
func saveSettings(path string, changes map[string]any) error {
	return saveSettingsMode(path, changes, false)
}

func saveSettingsMode(path string, changes map[string]any, private bool) error {
	keys := make([]string, 0, len(changes))
	for k := range changes {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	ops := make([]JSONCPatch, 0, len(keys))
	for _, k := range keys {
		ops = append(ops, JSONCPatch{Path: []string{k}, Value: changes[k]})
	}
	return patchSettingsMode(path, private, ops)
}

// PatchSettings applies surgical JSON/JSONC patches atomically under cross-process lock.
func PatchSettings(path string, ops []JSONCPatch) error {
	return patchSettingsMode(path, false, ops)
}

// DeleteSettingPath removes a single nested or top-level key path (e.g. for Reset to Default).
func DeleteSettingPath(path string, keyPath []string) error {
	if len(keyPath) == 0 {
		return fmt.Errorf("empty setting key path")
	}
	return patchSettingsMode(path, false, []JSONCPatch{{Path: keyPath, Delete: true}})
}

func patchSettingsMode(path string, private bool, ops []JSONCPatch) error {
	if strings.TrimSpace(path) == "" {
		return fmt.Errorf("config path is required")
	}
	settingsSaveMu.Lock()
	defer settingsSaveMu.Unlock()

	target := filelock.ResolveTarget(path)
	unlock, err := filelock.Acquire(target)
	if err != nil {
		return fmt.Errorf("lock config: %w", err)
	}
	defer unlock()

	mode := os.FileMode(0o600)
	raw, err := os.ReadFile(target)
	if err == nil {
		if info, statErr := os.Stat(target); statErr == nil {
			mode = info.Mode().Perm()
		}
		var check map[string]json.RawMessage
		if uerr := UnmarshalJSONC(target, raw, &check); uerr != nil {
			if private {
				backup := fmt.Sprintf("%s.corrupt-%d", target, time.Now().Unix())
				_ = os.WriteFile(backup, raw, 0o600)
				raw = []byte("{}\n")
			} else {
				return fmt.Errorf("read config: %w", uerr)
			}
		} else if check == nil {
			raw = []byte("{}\n")
		}
	} else if os.IsNotExist(err) {
		raw = []byte("{}\n")
	} else {
		return err
	}
	if private {
		mode = 0o600
	}

	patched, err := PatchJSONC(raw, ops)
	if err != nil {
		return err
	}
	return writeFileAtomicLocked(target, patched, mode)
}

// patchSecretsSectionWithLegacySeed atomically updates one section of the 0600
// secrets sidecar under process + cross-process locks. When migrating from
// config.json to config.jsonc and the new sidecar does not yet exist, it seeds
// from legacyPath (returning an error if unreadable) so the untouched section
// ("providers" or "mcpSecrets") is never silently lost.
func patchSecretsSectionWithLegacySeed(path, legacyPath string, ops []JSONCPatch) error {
	if strings.TrimSpace(path) == "" {
		return fmt.Errorf("config path is required")
	}
	settingsSaveMu.Lock()
	defer settingsSaveMu.Unlock()

	target := filelock.ResolveTarget(path)
	unlock, err := filelock.Acquire(target)
	if err != nil {
		return fmt.Errorf("lock secrets: %w", err)
	}
	defer unlock()

	raw, err := os.ReadFile(target)
	if os.IsNotExist(err) {
		legacyTarget := filelock.ResolveTarget(legacyPath)
		if legacyTarget != "" && legacyTarget != target {
			if legacyUnlock, lerr := filelock.Acquire(legacyTarget); lerr == nil {
				legacyRaw, rerr := os.ReadFile(legacyTarget)
				legacyUnlock()
				if rerr == nil {
					var check map[string]json.RawMessage
					if uerr := UnmarshalJSONC(legacyTarget, legacyRaw, &check); uerr != nil {
						return fmt.Errorf("read legacy secrets %s before migration: %w", filepath.Base(legacyTarget), uerr)
					}
					if check != nil {
						raw = legacyRaw
					} else {
						raw = []byte("{}\n")
					}
				} else if os.IsNotExist(rerr) {
					raw = []byte("{}\n")
				} else {
					return fmt.Errorf("read legacy secrets %s: %w", filepath.Base(legacyTarget), rerr)
				}
			} else {
				return fmt.Errorf("lock legacy secrets: %w", lerr)
			}
		} else {
			raw = []byte("{}\n")
		}
	} else if err == nil {
		var check map[string]json.RawMessage
		if uerr := UnmarshalJSONC(target, raw, &check); uerr != nil {
			backup := fmt.Sprintf("%s.corrupt-%d", target, time.Now().Unix())
			_ = os.WriteFile(backup, raw, 0o600)
			raw = []byte("{}\n")
		} else if check == nil {
			raw = []byte("{}\n")
		}
	} else {
		return err
	}

	patched, err := PatchJSONC(raw, ops)
	if err != nil {
		return err
	}
	return writeFileAtomicLocked(target, patched, 0o600)
}

func updateSettingsMode(path string, private bool, mutate func(settings map[string]json.RawMessage) error) error {
	if strings.TrimSpace(path) == "" {
		return fmt.Errorf("config path is required")
	}
	settingsSaveMu.Lock()
	defer settingsSaveMu.Unlock()

	target := filelock.ResolveTarget(path)
	unlock, err := filelock.Acquire(target)
	if err != nil {
		return fmt.Errorf("lock config: %w", err)
	}
	defer unlock()

	settings := map[string]json.RawMessage{}
	mode := os.FileMode(0o600)
	raw, err := os.ReadFile(target)
	hadFile := false
	if err == nil {
		hadFile = true
		if err = UnmarshalJSONC(target, raw, &settings); err != nil {
			if private {
				// Back up a corrupted secrets sidecar so /apikey can self-heal instead of staying bricked.
				backup := fmt.Sprintf("%s.corrupt-%d", target, time.Now().Unix())
				_ = os.WriteFile(backup, raw, 0o600)
				settings = map[string]json.RawMessage{}
				hadFile = false
			} else {
				return fmt.Errorf("read config: %w", err)
			}
		}
		if info, statErr := os.Stat(target); statErr == nil {
			mode = info.Mode().Perm()
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if private {
		mode = 0o600
	}
	if settings == nil {
		settings = map[string]json.RawMessage{}
		hadFile = false
	}

	before := make(map[string]json.RawMessage, len(settings))
	for k, v := range settings {
		before[k] = append(json.RawMessage(nil), v...)
	}

	if err := mutate(settings); err != nil {
		return err
	}

	var out []byte
	if hadFile && (HasJSONCFeatures(raw) || strings.HasSuffix(strings.ToLower(target), ".jsonc")) {
		ops := diffJSONObjectPatches(nil, before, settings, 4)
		out, err = PatchJSONC(raw, ops)
		if err != nil {
			return err
		}
	} else {
		data, err := MarshalJSONClean(settings)
		if err != nil {
			return err
		}
		out = append(data, '\n')
	}
	return writeFileAtomicLocked(target, out, mode)
}

// diffJSONObjectPatches computes minimal leaf-level JSONCPatch operations
// between two JSON object maps so nested JSONC comments (e.g. inside
// "nativeAgent", "providers", "agents", "theme") are preserved across edits.
func diffJSONObjectPatches(prefix []string, before, after map[string]json.RawMessage, maxDepth int) []JSONCPatch {
	var ops []JSONCPatch
	delKeys := make([]string, 0)
	for k := range before {
		if _, ok := after[k]; !ok {
			delKeys = append(delKeys, k)
		}
	}
	sort.Strings(delKeys)
	for _, k := range delKeys {
		p := append(append([]string(nil), prefix...), k)
		ops = append(ops, JSONCPatch{Path: p, Delete: true})
	}

	afterKeys := make([]string, 0, len(after))
	for k := range after {
		afterKeys = append(afterKeys, k)
	}
	sort.Strings(afterKeys)
	for _, k := range afterKeys {
		p := append(append([]string(nil), prefix...), k)
		nextRaw := bytes.TrimSpace(after[k])
		prevRaw, existed := before[k]
		if !existed {
			ops = append(ops, JSONCPatch{Path: p, Raw: nextRaw})
			continue
		}
		prevTrim := bytes.TrimSpace(prevRaw)
		if bytes.Equal(prevTrim, nextRaw) {
			continue
		}
		if maxDepth > 0 && bytes.HasPrefix(prevTrim, []byte("{")) && bytes.HasPrefix(nextRaw, []byte("{")) {
			var prevObj, nextObj map[string]json.RawMessage
			if json.Unmarshal(prevTrim, &prevObj) == nil && json.Unmarshal(nextRaw, &nextObj) == nil && prevObj != nil && nextObj != nil {
				ops = append(ops, diffJSONObjectPatches(p, prevObj, nextObj, maxDepth-1)...)
				continue
			}
		}
		ops = append(ops, JSONCPatch{Path: p, Raw: nextRaw})
	}
	return ops
}

func writeFileAtomicLocked(target string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(target), ".dodo-config-*")
	if err != nil {
		return err
	}
	tmpName := f.Name()
	renamed := false
	defer func() {
		if !renamed {
			_ = os.Remove(tmpName)
		}
	}()
	if err = f.Chmod(mode); err != nil {
		_ = f.Close()
		return err
	}
	if _, err = f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err = f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Rename(tmpName, target); err != nil {
		return err
	}
	renamed = true
	return nil
}

func SaveActivityIcons(path, mode string) error {
	if !ValidActivityIconMode(mode) {
		return fmt.Errorf("activityIcons must be auto, nerd, unicode, or ascii")
	}
	return saveSettings(path, map[string]any{"activityIcons": mode})
}

func SaveTerminalScrollback(path string, lines int) error {
	if lines < 500 || lines > 100000 {
		return fmt.Errorf("terminalScrollback must be between 500 and 100000")
	}
	return saveSettings(path, map[string]any{"terminalScrollback": lines})
}

func SaveMouseCapture(path string, enabled bool) error {
	return saveSettings(path, map[string]any{"mouseCapture": enabled})
}

func SaveSidebarShowPanes(path string, enabled bool) error {
	return saveSettings(path, map[string]any{"sidebarShowPanes": enabled})
}

func SaveDesktopNotifications(path, mode string) error {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode == "" {
		mode = "auto"
	}
	if !ValidDesktopNotificationMode(mode) {
		return fmt.Errorf("desktopNotifications must be auto, always, or off")
	}
	return saveSettings(path, map[string]any{"desktopNotifications": mode})
}

func SaveTrustedFolders(path string, folders []string) error {
	if folders == nil {
		folders = []string{}
	}
	return saveSettings(path, map[string]any{"trustedFolders": folders})
}

func SaveDefaultAgent(path, agentID string) error {
	return saveSettings(path, map[string]any{"defaultAgent": strings.TrimSpace(agentID)})
}

func SaveShell(path, shell string) error {
	return saveSettings(path, map[string]any{"shell": strings.TrimSpace(shell)})
}

func SaveShellArgs(path string, args []string) error {
	cleaned := make([]string, 0, len(args))
	for _, a := range args {
		if a != "" {
			cleaned = append(cleaned, a)
		}
	}
	if len(cleaned) == 0 {
		return DeleteSettingPath(path, []string{"shellArgs"})
	}
	return saveSettings(path, map[string]any{"shellArgs": cleaned})
}

func SaveExtraPaths(path string, extraPaths []string) error {
	cleaned := make([]string, 0, len(extraPaths))
	seen := make(map[string]bool, len(extraPaths))
	for _, raw := range extraPaths {
		p := strings.TrimSpace(raw)
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		cleaned = append(cleaned, p)
	}
	return saveSettings(path, map[string]any{"extraPaths": cleaned})
}

func SaveTools(path string, tools map[string]string) error {
	cleaned := make(map[string]string, len(tools))
	for rawID, rawCmd := range tools {
		id := strings.TrimSpace(rawID)
		cmd := strings.TrimSpace(rawCmd)
		if id == "" || cmd == "" {
			continue
		}
		cleaned[id] = cmd
	}
	if err := validateToolsMap("tools", cleaned); err != nil {
		return err
	}
	return saveSettings(path, map[string]any{"tools": cleaned})
}

func SaveSecretBackend(path, backend string) error {
	norm := strings.ToLower(strings.TrimSpace(backend))
	switch norm {
	case "", "file", "keychain":
	default:
		return fmt.Errorf("secretBackend must be file or keychain")
	}
	if norm == "" || norm == "file" {
		return DeleteSettingPath(path, []string{"secretBackend"})
	}
	return saveSettings(path, map[string]any{"secretBackend": norm})
}
func ValidateAgents(agents map[string]AgentConfig) error {
	for id, ag := range agents {
		if strings.TrimSpace(id) == "" {
			return fmt.Errorf("agents: empty agent key")
		}
		if IsReservedAgentKey(id) {
			return fmt.Errorf("agents.%s: %q is reserved for the built-in agent", id, NativeAgentID)
		}
		if ag.InitTimeoutSec < 0 || ag.InitTimeoutSec > 120 {
			return fmt.Errorf("agents.%s: initTimeoutSec must be between 0 and 120", id)
		}
		if ag.PermissionTimeoutSec < 0 || ag.PermissionTimeoutSec > 3600 {
			return fmt.Errorf("agents.%s: permissionTimeoutSec must be between 0 and 3600", id)
		}
		switch strings.ToLower(strings.TrimSpace(ag.SensitiveFilePolicy)) {
		case "", "confirm", "block", "allow":
		default:
			return fmt.Errorf("agents.%s: sensitiveFilePolicy must be confirm, block, or allow", id)
		}
		for k, v := range ag.Env {
			if strings.TrimSpace(k) == "" || strings.ContainsAny(k, "=\r\n\x00") || strings.ContainsRune(v, 0) {
				return fmt.Errorf("agents.%s: invalid env variable %q", id, k)
			}
		}
		if err := validateAgentHooks(fmt.Sprintf("agents.%s.hooks", id), ag.Hooks); err != nil {
			return err
		}
	}
	return nil
}

func SaveAgents(path string, agents map[string]AgentConfig) error {
	if agents == nil {
		agents = map[string]AgentConfig{}
	}
	if err := ValidateAgents(agents); err != nil {
		return err
	}
	return saveSettings(path, map[string]any{"agents": agents})
}

func SaveAgentReview(path string, review AgentReviewConfig) error {
	if mode := review.DefaultViewMode; mode != "" && mode != "unified" && mode != "split" {
		return fmt.Errorf("agentReview.defaultViewMode must be unified or split")
	}
	return saveSettings(path, map[string]any{"agentReview": review})
}

// UpdateAgentsConfig reads only the global on-disk "agents" map (never merged
// project overrides), seeds missing built-in agents for mutation, validates the
// result, and persists only customized or previously stored entries so built-in
// defaults and project-layer overrides never leak into global config.
func UpdateAgentsConfig(configPath string, mutate func(agents map[string]AgentConfig) error) error {
	return updateSettingsMode(configPath, false, func(settings map[string]json.RawMessage) error {
		diskAgents := map[string]AgentConfig{}
		hadDiskKey := map[string]bool{}
		for existing, raw := range settings {
			if strings.EqualFold(existing, "agents") {
				var rawMap map[string]json.RawMessage
				if err := json.Unmarshal(raw, &rawMap); err != nil {
					return fmt.Errorf("parse agents config: %w", err)
				}
				defaults := DefaultAgents()
				for id, itemRaw := range rawMap {
					ag := defaults[id]
					if err := json.Unmarshal(itemRaw, &ag); err != nil {
						return fmt.Errorf("parse agents.%s: %w", id, err)
					}
					diskAgents[id] = ag
					hadDiskKey[id] = true
				}
				if existing != "agents" {
					delete(settings, existing)
				}
			}
		}
		defaults := DefaultAgents()
		working := cloneAgentsMap(defaults)
		if working == nil {
			working = map[string]AgentConfig{}
		}
		for id, ag := range diskAgents {
			working[id] = ag
		}
		if err := mutate(working); err != nil {
			return err
		}
		if err := ValidateAgents(working); err != nil {
			return err
		}
		toPersist := map[string]AgentConfig{}
		for id, ag := range working {
			def, isDefault := defaults[id]
			if !isDefault || hadDiskKey[id] || !reflect.DeepEqual(ag, def) {
				toPersist[id] = ag
			}
		}
		if len(toPersist) == 0 {
			delete(settings, "agents")
			return nil
		}
		enc, err := json.Marshal(toPersist)
		if err != nil {
			return err
		}
		settings["agents"] = enc
		return nil
	})
}

// UpdateToolsConfig reads only the global on-disk "tools" map, applies mutate,
// validates, and writes back without leaking project-layer tool overrides.
func UpdateToolsConfig(configPath string, mutate func(tools map[string]string) error) error {
	return updateSettingsMode(configPath, false, func(settings map[string]json.RawMessage) error {
		toolsMap := map[string]string{}
		for existing, raw := range settings {
			if strings.EqualFold(existing, "tools") {
				if err := json.Unmarshal(raw, &toolsMap); err != nil {
					return fmt.Errorf("parse tools config: %w", err)
				}
				if existing != "tools" {
					delete(settings, existing)
				}
			}
		}
		if toolsMap == nil {
			toolsMap = map[string]string{}
		}
		if err := mutate(toolsMap); err != nil {
			return err
		}
		cleaned := make(map[string]string, len(toolsMap))
		for rawID, rawCmd := range toolsMap {
			id := strings.TrimSpace(rawID)
			cmd := strings.TrimSpace(rawCmd)
			if id == "" || cmd == "" {
				continue
			}
			cleaned[id] = cmd
		}
		if err := validateToolsMap("tools", cleaned); err != nil {
			return err
		}
		if len(cleaned) == 0 {
			delete(settings, "tools")
			return nil
		}
		enc, err := json.Marshal(cleaned)
		if err != nil {
			return err
		}
		settings["tools"] = enc
		return nil
	})
}

// UpdateExtraPathsConfig reads only the global on-disk "extraPaths" list,
// applies mutate, deduplicates, and writes back without leaking project paths.
func UpdateExtraPathsConfig(configPath string, mutate func(paths []string) ([]string, error)) error {
	return updateSettingsMode(configPath, false, func(settings map[string]json.RawMessage) error {
		var cur []string
		for existing, raw := range settings {
			if strings.EqualFold(existing, "extraPaths") {
				if err := json.Unmarshal(raw, &cur); err != nil {
					return fmt.Errorf("parse extraPaths config: %w", err)
				}
				if existing != "extraPaths" {
					delete(settings, existing)
				}
			}
		}
		next, err := mutate(cur)
		if err != nil {
			return err
		}
		cleaned := make([]string, 0, len(next))
		seen := make(map[string]bool, len(next))
		for _, raw := range next {
			p := strings.TrimSpace(raw)
			if p == "" || seen[p] {
				continue
			}
			seen[p] = true
			cleaned = append(cleaned, p)
		}
		if len(cleaned) == 0 {
			delete(settings, "extraPaths")
			return nil
		}
		enc, err := json.Marshal(cleaned)
		if err != nil {
			return err
		}
		settings["extraPaths"] = enc
		return nil
	})
}

// UpdateAgentReviewConfig reads only the global on-disk "agentReview" object,
// applies mutate, validates, and writes back without leaking project overrides.
func UpdateAgentReviewConfig(configPath string, mutate func(r *AgentReviewConfig) error) error {
	return updateSettingsMode(configPath, false, func(settings map[string]json.RawMessage) error {
		var rev AgentReviewConfig
		for existing, raw := range settings {
			if strings.EqualFold(existing, "agentReview") {
				if err := json.Unmarshal(raw, &rev); err != nil {
					return fmt.Errorf("parse agentReview config: %w", err)
				}
				if existing != "agentReview" {
					delete(settings, existing)
				}
			}
		}
		if err := mutate(&rev); err != nil {
			return err
		}
		if mode := rev.DefaultViewMode; mode != "" && mode != "unified" && mode != "split" {
			return fmt.Errorf("agentReview.defaultViewMode must be unified or split")
		}
		enc, err := json.Marshal(rev)
		if err != nil {
			return err
		}
		settings["agentReview"] = enc
		return nil
	})
}

func SaveKeybindings(path string, bindings map[string]string) error {
	if bindings == nil {
		bindings = map[string]string{}
	}
	cleaned := make(map[string]string, len(bindings))
	for k, v := range bindings {
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		cleaned[k] = strings.TrimSpace(v)
	}
	return saveSettings(path, map[string]any{"keybindings": cleaned})
}

// UpdateKeybindingsConfig reads only the global on-disk "keybindings" map,
// applies mutate, cleans, and persists without leaking project overrides.
func UpdateKeybindingsConfig(configPath string, mutate func(bindings map[string]string) error) error {
	return updateSettingsMode(configPath, false, func(settings map[string]json.RawMessage) error {
		cur := map[string]string{}
		for existing, raw := range settings {
			if strings.EqualFold(existing, "keybindings") {
				if err := json.Unmarshal(raw, &cur); err != nil {
					return fmt.Errorf("parse keybindings config: %w", err)
				}
				if existing != "keybindings" {
					delete(settings, existing)
				}
			}
		}
		if cur == nil {
			cur = map[string]string{}
		}
		if err := mutate(cur); err != nil {
			return err
		}
		cleaned := make(map[string]string, len(cur))
		for k, v := range cur {
			k = strings.TrimSpace(k)
			if k == "" {
				continue
			}
			cleaned[k] = strings.TrimSpace(v)
		}
		if len(cleaned) == 0 {
			delete(settings, "keybindings")
			return nil
		}
		enc, err := json.Marshal(cleaned)
		if err != nil {
			return err
		}
		settings["keybindings"] = enc
		return nil
	})
}
