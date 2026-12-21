package tui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"dodo/internal/agent/harness"
	"dodo/internal/agent/llm"
	"dodo/internal/config"
	"dodo/internal/core"
)

// pickerChoice is the single canonical option representation rendered as either
// a Settings pane row (configItem) or a Modal/Dropdown row (ModalItem).
type pickerChoice struct {
	id         string
	providerID string
	modelID    string
	label      string
	detail     string
	badge      string
	badgeStyle string
	active     bool
	action     func()
}

func (c pickerChoice) toConfigItem(category string) configItem {
	return configItem{
		id:         c.id,
		category:   category,
		label:      c.label,
		detail:     c.detail,
		badge:      c.badge,
		badgeStyle: c.badgeStyle,
		action:     c.action,
	}
}

func (c pickerChoice) toModalItem() ModalItem {
	return ModalItem{
		Label:  c.label,
		Detail: c.detail,
		Badge:  c.badge,
		Action: c.action,
	}
}

func boolBadgeStyle(v bool) string {
	if v {
		return "success"
	}
	return "muted"
}

// --- Mode choices (shared by configPageMode & openModeDropdown) ---

type modeChoiceSpec struct {
	id     string
	label  string
	detail string
}

var canonicalModes = []modeChoiceSpec{
	{"auto", "auto", "Auto edits and builds, review risky actions"},
	{"plan", "plan", "Read-only planning"},
	{"ask", "ask", "Strictly read-only Q&A"},
	{"bypass", "bypass", "No prompts, including external paths"},
}

func (a *App) buildModeChoices(ag *core.AgentController, persistDefault bool) ([]pickerChoice, int) {
	cur := a.cfg.NativeAgent.EffectiveMode()
	if ag != nil {
		if m := ag.Snapshot().Mode; m != "" {
			cur = m
		}
	}
	choices := make([]pickerChoice, 0, len(canonicalModes))
	selected := 0
	for i, m := range canonicalModes {
		modeID := m.id
		active := strings.EqualFold(cur, modeID)
		if active {
			selected = i
		}
		lbl := m.label
		badge := ""
		bStyle := ""
		if active {
			lbl = "* " + lbl
			badge = "Active"
			bStyle = "accent"
		} else if modeID == "bypass" {
			badge = "YOLO"
			bStyle = "warning"
		}
		choices = append(choices, pickerChoice{
			id:         "mode." + modeID,
			label:      lbl,
			detail:     m.detail,
			badge:      badge,
			badgeStyle: bStyle,
			active:     active,
			action: func() {
				if persistDefault {
					if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
						c.DefaultMode = modeID
						return nil
					}); err != nil {
						a.Toast("Save mode failed: " + err.Error())
						return
					}
					if ag != nil {
						a.changeMode(ag, modeID)
					} else {
						a.Toast("Default mode: " + modeID)
					}
					return
				}
				if ag != nil {
					a.changeMode(ag, modeID)
				}
			},
		})
	}
	return choices, selected
}

// --- Reasoning Effort choices (shared by configPageEffort & openEffortPicker) ---

type effortChoiceSpec struct {
	val    string
	label  string
	detail string
}

var canonicalEfforts = []effortChoiceSpec{
	{"", "default", "Model default"},
	{"off", "off", "Disable reasoning"},
	{"low", "low", "Light reasoning"},
	{"medium", "medium", "Balanced depth"},
	{"high", "high", "Deep reasoning"},
	{"max", "max", "Maximum budget"},
}

func (a *App) buildEffortChoices(ag *core.AgentController) ([]pickerChoice, int) {
	cur := strings.ToLower(strings.TrimSpace(a.cfg.NativeAgent.ReasoningEffort))
	if ag != nil {
		if eff := strings.ToLower(strings.TrimSpace(ag.Snapshot().ReasoningEffort)); eff != "" {
			cur = eff
		}
	}
	choices := make([]pickerChoice, 0, len(canonicalEfforts))
	selected := 0
	for i, e := range canonicalEfforts {
		val := e.val
		active := cur == val
		if active {
			selected = i
		}
		lbl := e.label
		badge, bStyle := "", ""
		if active {
			lbl = "* " + lbl
			badge, bStyle = "Active", "accent"
		}
		choices = append(choices, pickerChoice{
			id:         "effort." + e.label,
			label:      lbl,
			detail:     e.detail,
			badge:      badge,
			badgeStyle: bStyle,
			active:     active,
			action:     func() { a.applyEffortPreference(ag, val) },
		})
	}
	return choices, selected
}

// --- Thinking Display choices (shared by configPageThinking & openThinkingDisplayModal) ---

type thinkingChoiceSpec struct {
	val    string
	label  string
	detail string
}

var canonicalThinkingDisplays = []thinkingChoiceSpec{
	{config.ThinkingDisplayStreamCollapse, "stream_collapse", "Stream live, collapse on done"},
	{config.ThinkingDisplayExpanded, "expanded", "Always expanded"},
	{config.ThinkingDisplayCollapsed, "collapsed", "Always collapsed (Ctrl+O)"},
	{config.ThinkingDisplayHidden, "hidden", "Hidden"},
}

func (a *App) buildThinkingDisplayChoices(ag *core.AgentController) ([]pickerChoice, int) {
	cur := a.cfg.NativeAgent.UI.EffectiveThinkingDisplay()
	choices := make([]pickerChoice, 0, len(canonicalThinkingDisplays))
	selected := 0
	for i, opt := range canonicalThinkingDisplays {
		val := opt.val
		active := cur == val
		if active {
			selected = i
		}
		lbl := opt.label
		badge, bStyle := "", ""
		if active {
			lbl = "* " + lbl
			badge, bStyle = "Active", "accent"
		}
		choices = append(choices, pickerChoice{
			id:         "thinking." + val,
			label:      lbl,
			detail:     opt.detail,
			badge:      badge,
			badgeStyle: bStyle,
			active:     active,
			action:     func() { a.applyThinkingDisplayPreference(ag, val) },
		})
	}
	return choices, selected
}

var featuredThemes = []string{"dodo", "dodo-mint", "dodo-iris", "dodo-frost", "tokyo-night", "catppuccin-mocha", "github-light"}

// Include a legacy preset only while it is selected in this picker.
func selectableThemes(presets []config.ThemePreset, active string) []config.ThemePreset {
	out := make([]config.ThemePreset, 0, len(featuredThemes)+2)
	add := func(name string) {
		for _, p := range presets {
			if p.Theme.Name == name {
				out = append(out, p)
				return
			}
		}
	}
	for _, name := range featuredThemes {
		add(name)
	}
	for _, p := range presets {
		if (p.Custom || strings.EqualFold(p.Theme.Name, active)) && !slices.Contains(featuredThemes, p.Theme.Name) && !isTerminalAdaptiveTheme(p.Theme.Name) {
			out = append(out, p)
		}
	}
	add("auto")
	add("terminal-default")
	return out
}

func (a *App) themeChoice(p config.ThemePreset, active string) pickerChoice {
	name := p.Theme.Name
	c := pickerChoice{id: "theme." + name, label: p.Label, detail: p.Description, badge: p.Tone(), badgeStyle: "muted", action: func() { a.SetTheme(name, true) }}
	if !p.Custom {
		switch name {
		case "dodo":
			c.label, c.detail = "Dodo Dark", "Slate and sky blue"
		case "dodo-mint":
			c.detail = "Pine and mint"
		case "dodo-iris":
			c.detail = "Charcoal and lilac"
		case "dodo-frost":
			c.detail = "Deep navy and ice"
		case "tokyo-night":
			c.detail = "Blue and violet"
		case "catppuccin-mocha":
			c.detail = "Soft pastels"
		case "github-light":
			c.detail = "White and blue"
		case "auto":
			c.badge = "mode"
			c.label, c.detail = "Auto", fmt.Sprintf("Dark: %s / Light: %s", a.cfg.Theme.EffectiveDark(), a.cfg.Theme.EffectiveLight())
		case "terminal-default":
			c.badge = "mode"
			c.label, c.detail = "Terminal Default", "Use terminal colors"
		}
	}
	if p.Custom {
		c.badge, c.badgeStyle = "custom · "+c.badge, "accent"
	}
	if strings.EqualFold(name, active) {
		c.active = true
		c.label = "* " + c.label
		c.badge, c.badgeStyle = "active", "success"
	}
	return c
}

func (a *App) buildThemeChoices() ([]pickerChoice, int) {
	active := a.activeThemeName()
	presets := selectableThemes(config.AllThemePresets(a.cfg.FilePath), active)
	choices := make([]pickerChoice, 0, len(presets))
	selected := 0
	for i, p := range presets {
		c := a.themeChoice(p, active)
		if c.active {
			selected = i
		}
		choices = append(choices, c)
	}
	return choices, selected
}

// --- Configured Model choices (shared by settings search & model picker) ---

func (a *App) buildModelChoices(ag *core.AgentController) (choices []pickerChoice, selected int, activePID string) {
	na := a.cfg.NativeAgent
	if len(na.Providers) == 0 {
		return nil, 0, ""
	}
	var activeModel string
	if ag != nil {
		snap := ag.Snapshot()
		activePID = snap.ProviderID
		activeModel = snap.Model
	}
	if activePID == "" || activeModel == "" {
		activePID, _, activeModel = config.ResolveActiveNativeProvider(na, a.cfg.AgentSecrets)
	}
	for _, mc := range na.EffectiveModels() {
		if mc.Disabled {
			continue
		}
		pc, ok := na.EffectiveProviderConfig(mc.Provider)
		if !ok || pc.Disabled {
			continue
		}
		pID, mID := mc.Provider, mc.ID
		_, keySrc := config.ResolveProviderAPIKey(pID, pc, a.cfg.AgentSecrets)
		keyBadge, keyStyle := "no key", "muted"
		if keySrc != "" {
			keyBadge, keyStyle = keySrc, "success"
		} else if config.ProviderIsLocal(pc) {
			keyBadge, keyStyle = "local", "accent"
		}

		isCurrent := pID == activePID && strings.EqualFold(mID, activeModel)
		if isCurrent {
			selected = len(choices)
		}
		display := mc.EffectiveName()
		lbl := fmt.Sprintf("%s · %s", display, pID)
		if strings.EqualFold(display, mID) {
			lbl = fmt.Sprintf("%s / %s", pID, mID)
		}
		rowBadge, rowStyle := keyBadge, keyStyle
		if isCurrent {
			lbl = "* " + lbl
			rowBadge, rowStyle = "Active", "accent"
		}
		info := llm.ResolveModelInfo(mID, pc)
		detail := pc.EffectiveName(pID)
		if !strings.EqualFold(display, mID) {
			detail = mID + " · " + detail
		}
		if info.ContextWindow > 0 {
			detail = fmt.Sprintf("%s · %s", formatCompactTokens(info.ContextWindow), detail)
		}
		choices = append(choices, pickerChoice{
			id:         fmt.Sprintf("model.%s.%s", pID, mID),
			providerID: pID,
			modelID:    mID,
			label:      lbl,
			detail:     detail,
			badge:      rowBadge,
			badgeStyle: rowStyle,
			active:     isCurrent,
			action: func() {
				a.selectConfiguredModel(ag, pID, mID)
			},
		})
	}
	return choices, selected, activePID
}

func (a *App) selectConfiguredModel(ag *core.AgentController, pid, id string) {
	p, ok := a.cfg.NativeAgent.Providers[pid]
	if !ok || p.Disabled {
		a.Toast("Enable provider " + pid + " first")
		return
	}
	if m, ok := a.cfg.NativeAgent.FindModel(pid, id); !ok || m.Disabled {
		a.Toast("Enable model " + id + " first")
		return
	}
	if err := a.persistNativeConfig(func(n *config.NativeAgentConfig) error {
		n.DefaultProvider, n.DefaultModel = pid, id
		return nil
	}); err != nil {
		a.Toast("Save failed: " + err.Error())
		return
	}
	if ag != nil {
		if err := ag.SetNativeProviderModel(pid, id); err != nil {
			a.Toast(err.Error())
			return
		}
	}
	a.Toast(fmt.Sprintf("Active model: %s / %s", pid, id))
}

// Save one or more models from the same connection in a single config update.
func (a *App) commitConfiguredModels(ag *core.AgentController, models ...config.ModelConfig) error {
	if len(models) == 0 {
		return nil
	}
	mc := models[0]
	mc.Provider = strings.TrimSpace(mc.Provider)
	mc.ID = strings.TrimSpace(mc.ID)
	mc.Name = strings.TrimSpace(mc.Name)
	if mc.Provider == "" {
		return fmt.Errorf("provider is required")
	}
	if mc.ID == "" {
		return fmt.Errorf("model ID cannot be empty")
	}
	effectivePC, hasEffective := a.cfg.NativeAgent.Providers[mc.Provider]
	var shouldActivate bool
	if err := a.persistNativeConfig(func(na *config.NativeAgentConfig) error {
		if _, ok := na.Providers[mc.Provider]; !ok {
			if !hasEffective {
				return fmt.Errorf("provider %q not found", mc.Provider)
			}
			if na.Providers == nil {
				na.Providers = map[string]config.LLMProviderConfig{}
			}
			na.Providers[mc.Provider] = cloneProviderConfig(effectivePC)
		}
		shouldActivate = len(na.EffectiveModels()) == 0
		for _, model := range models {
			if strings.TrimSpace(model.Provider) != mc.Provider || strings.TrimSpace(model.ID) == "" {
				return fmt.Errorf("invalid model for %s", mc.Provider)
			}
			if old, ok := na.FindModel(mc.Provider, model.ID); ok {
				model = old
				model.Disabled = false
			}
			na.UpsertModel(model)
		}
		if shouldActivate {
			na.DefaultProvider = mc.Provider
			na.DefaultModel = mc.ID
		}
		return nil
	}); err != nil {
		return err
	}
	if shouldActivate && ag != nil {
		if err := ag.SetNativeProviderModel(mc.Provider, mc.ID); err != nil {
			return err
		}
	}
	return nil
}

// fetchProviderModelsAsync queries a provider's live /models endpoint asynchronously.
func (a *App) fetchProviderModelsAsync(targetProvider string, onDone func(pid string, models []llm.RemoteModel, err error)) {
	pc, ok := a.cfg.NativeAgent.EffectiveProviderConfig(targetProvider)
	if !ok || pc.Disabled {
		a.Toast("No enabled provider " + targetProvider + " to query models")
		if onDone != nil {
			onDone(targetProvider, nil, fmt.Errorf("provider unavailable"))
		}
		return
	}
	pc = config.ExpandProviderConfigHeaders(pc, a.cfg.AgentSecrets)
	key, _ := config.ResolveProviderAPIKey(targetProvider, pc, a.cfg.AgentSecrets)
	a.Toast("Fetching models from " + targetProvider + a.ellipsis())
	a.spawnBG(func(bgCtx context.Context) {
		ctx, cancel := context.WithTimeout(bgCtx, 10*time.Second)
		defer cancel()
		remote, err := llm.FetchModels(ctx, targetProvider, pc, key, "")
		if bgCtx.Err() != nil {
			return
		}
		a.Post(func() {
			if err != nil {
				a.Toast("Fetch models failed: " + err.Error())
				if onDone != nil {
					onDone(targetProvider, nil, err)
				}
				return
			}
			if len(remote) == 0 {
				a.Toast("Provider returned no models")
				if onDone != nil {
					onDone(targetProvider, nil, nil)
				}
				return
			}
			a.Toast(fmt.Sprintf("Loaded %d model(s) from %s", len(remote), targetProvider))
			if onDone != nil {
				onDone(targetProvider, remote, nil)
			}
		})
	})
}

// --- API Key choices (shared by settings search & API key modal) ---

type apiKeyChoiceInfo struct {
	providerID string
	name       string
	badge      string
	badgeStyle string
	detail     string
}

func (a *App) collectAPIKeyChoices() []apiKeyChoiceInfo {
	providers := a.cfg.NativeAgent.Providers
	var out []apiKeyChoiceInfo
	for _, pid := range config.SortedProviderIDs(providers) {
		pc := providers[pid]
		if pc.Disabled {
			continue
		}
		_, keySrc := config.ResolveProviderAPIKey(pid, pc, a.cfg.AgentSecrets)
		stored := strings.TrimSpace(a.cfg.AgentSecrets[pid]) != ""
		badge, bStyle := "missing", "muted"
		detail := pc.EffectiveName(pid)
		if keySrc != "" {
			badge, bStyle = keySrc, "success"
			if strings.HasPrefix(keySrc, "env:") && stored {
				detail += " · env active"
			} else if keySrc == "secrets" && a.cfg.SecretBackend == "keychain" {
				badge = "keychain"
			}
		} else if config.ProviderIsLocal(pc) {
			badge, bStyle = "local", "accent"
		}
		if pc.APIKeyEnv != "" && !strings.HasPrefix(keySrc, "env:") {
			detail += " · env: " + pc.APIKeyEnv
		}
		out = append(out, apiKeyChoiceInfo{
			providerID: pid,
			name:       pc.EffectiveName(pid),
			badge:      badge,
			badgeStyle: bStyle,
			detail:     detail,
		})
	}
	return out
}

// --- Saved Sessions choices (shared by configPageSessions & openSessionsModal) ---

func (a *App) buildSessionChoices(ag *core.AgentController, sessions []harness.SessionSummary) []pickerChoice {
	choices := make([]pickerChoice, 0, len(sessions))
	for _, s := range sessions {
		sid := s.SessionID
		title := strings.TrimSpace(s.Title)
		if title == "" {
			title = strings.TrimSpace(s.PreviewSnippet)
		}
		if title == "" {
			title = sid
		}
		detail := fmt.Sprintf("%s · %d msg(s) · %s", s.UpdatedAt.Local().Format("01-02 15:04"), s.MessageCount, fallback(s.Model, "dodo"))
		choices = append(choices, pickerChoice{
			id:         "session." + sid,
			label:      fitLabel(title, 48),
			detail:     detail,
			badge:      fallback(s.Mode, sid[:min(8, len(sid))]),
			badgeStyle: "muted",
			action: func() {
				if ag == nil {
					a.Toast("No active Dodo Agent pane")
					return
				}
				a.resumeSessionAsync(ag, sid)
			},
		})
	}
	return choices
}

func formatAgeShort(d time.Duration) string {
	if d < time.Minute {
		return "just now"
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	}
	if d < 24*time.Hour {
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	}
	return fmt.Sprintf("%dd ago", int(d.Hours()/24))
}
