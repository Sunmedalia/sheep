package tui

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"dodo/internal/core"
	"dodo/internal/group"
	"go.yaml.in/yaml/v3"
)

type groupCatalog struct {
	ids     []string
	levels  map[string][]string
	warning string
}

func (c *groupCatalog) add(id string) {
	id = strings.TrimSpace(id)
	if id == "" || len(id) > 256 || strings.HasPrefix(id, "-") || strings.IndexFunc(id, unicode.IsControl) >= 0 || slices.Contains(c.ids, id) {
		return
	}
	c.ids = append(c.ids, id)
}

var catalogANSIRe = regexp.MustCompile("\x1b(?:\\[[0-9;?]*[ -/]*[@-~]|\\][^\x07\x1b]*(?:\x07|\x1b\\\\))")

func (c *groupCatalog) restrict(id string, levels []string) {
	id = strings.TrimSpace(id)
	if id == "" {
		return
	}
	if c.levels == nil {
		c.levels = map[string][]string{}
	}
	c.levels[id] = levels
}

func (a *App) loadGroupModels(fm *FormModal, c group.AgentCandidate) {
	var model, effort *FormField
	for i := range fm.Fields {
		f := &fm.Fields[i]
		switch f.Key {
		case "model":
			model = f
		case "effort":
			effort = f
		}
	}
	if model == nil || model.Kind != FormFieldText {
		return
	}
	model.loading = true
	root := a.mgr.Root()
	if ws := a.currentView().WS; ws != nil {
		root = ws.Root
	}
	post := a.groupModalPost()
	a.spawnBG(func(ctx context.Context) {
		catalog := discoverGroupCatalog(ctx, c, root)
		// Reuse custom IDs from other members without copying any credentials.
		if eng, err := a.mgr.GroupEngine(); err == nil {
			if recent, err := eng.Store().MemberModels(c.AgentID); err == nil {
				for _, id := range recent {
					catalog.add(id)
				}
			}
		}
		post(func() {
			if a.formModal != fm && (a.modal == nil || a.modal.formOwner != fm) {
				return
			}
			model.loading = false
			if catalog.warning != "" {
				fm.Subtitle = catalog.warning
			}
			model.Options = append([]string{""}, catalog.ids...)
			var effortChanged bool
			if effort != nil {
				all := effort.Options
				fm.onChange = func(changed *FormField) {
					if changed != model {
						return
					}
					prev := effort.TextValue()
					effort.Options = all
					if allowed, ok := catalog.levels[strings.TrimSpace(model.TextValue())]; ok {
						effort.Options = []string{"Default"}
						for _, level := range allowed {
							if core.GroupEffortSupported(c.AgentID, level) && !slices.Contains(effort.Options, level) {
								effort.Options = append(effort.Options, level)
							}
						}
					}
					effort.SelectIdx = max(0, slices.Index(effort.Options, prev))
				}
				prevEffort := slices.Clone(effort.Options)
				fm.onChange(model)
				effortChanged = !slices.Equal(prevEffort, effort.Options)
			}
			if a.modal != nil && a.modal.formOwner == fm {
				switch a.modal.formFieldKey {
				case "model":
					a.fillFormOptions(a.modal, model)
				case "effort":
					if effort != nil && effortChanged {
						a.fillFormOptions(a.modal, effort)
					}
				}
			}
		})
	})
}

// Read only the model fields. Never put raw CLI output or config in the UI.
func discoverGroupCatalog(ctx context.Context, c group.AgentCandidate, root string) groupCatalog {
	var cat groupCatalog
	home, _ := os.UserHomeDir()
	homePath := func(elems ...string) string {
		if home == "" {
			return ""
		}
		return filepath.Join(append([]string{home}, elems...)...)
	}
	read := func(path string, dest any) {
		if path == "" {
			return
		}
		data, err := os.ReadFile(path)
		if err == nil {
			_ = json.Unmarshal(data, dest)
		}
	}
	var args []string
	switch c.AgentID {
	case "codex":
		dir := os.Getenv("CODEX_HOME")
		if dir == "" {
			dir = homePath(".codex")
		}
		var cache struct {
			Models []struct {
				Slug, Visibility string
				Levels           []struct {
					Effort string `json:"effort"`
				} `json:"supported_reasoning_levels"`
			}
		}
		if dir != "" {
			read(filepath.Join(dir, "models_cache.json"), &cache)
		}
		for _, m := range cache.Models {
			if m.Visibility == "hide" {
				continue
			}
			cat.add(m.Slug)
			var efforts []string
			for _, l := range m.Levels {
				if l.Effort != "" {
					efforts = append(efforts, l.Effort)
				}
			}
			if len(efforts) > 0 {
				cat.restrict(m.Slug, efforts)
			}
		}
	case "claude":
		var s struct {
			Model           string
			AvailableModels []string
			ModelSettings   map[string]json.RawMessage
		}
		read(homePath(".claude", "settings.json"), &s)
		if len(s.AvailableModels) > 0 {
			for _, id := range s.AvailableModels {
				cat.add(id)
			}
		} else {
			cat.add(s.Model)
			var configured []string
			for id := range s.ModelSettings {
				configured = append(configured, id)
			}
			slices.Sort(configured)
			for _, id := range configured {
				cat.add(id)
			}
			for _, alias := range []string{"sonnet", "opus", "haiku"} {
				cat.add(alias)
			}
		}
	case "droid":
		var s struct {
			SessionDefaultSettings struct{ Model string }
			CustomModels           []struct{ ID string }
		}
		read(homePath(".factory", "settings.json"), &s)
		cat.add(s.SessionDefaultSettings.Model)
		for _, m := range s.CustomModels {
			cat.add(m.ID)
		}
	case "copilot":
		var s struct{ Model string }
		read(homePath(".copilot", "config.json"), &s)
		cat.add(s.Model)
		cat.add("auto")
	case "gemini", "qwen":
		var s struct {
			Model          struct{ Name string }
			ModelProviders map[string][]struct{ ID string }
		}
		read(homePath("."+c.AgentID, "settings.json"), &s)
		cat.add(s.Model.Name)
		providerKeys := make([]string, 0, len(s.ModelProviders))
		for k := range s.ModelProviders {
			providerKeys = append(providerKeys, k)
		}
		slices.Sort(providerKeys)
		for _, k := range providerKeys {
			for _, m := range s.ModelProviders[k] {
				cat.add(m.ID)
			}
		}
		if c.AgentID == "qwen" {
			args = []string{"--help"}
		} else {
			cat.add("auto")
		}
	case "agy", "opencode", "kilo", "grok":
		args = []string{"models"}
	case "pi", "cursor":
		args = []string{"--list-models"}
	case "omp":
		args = []string{"models", "--json", "--no-extensions"}
	case "goose", "aider":
		path := homePath(".config", "goose", "config.yaml")
		if c.AgentID == "aider" {
			path = homePath(".aider.conf.yml")
		}
		if path != "" {
			if data, err := os.ReadFile(path); err == nil {
				var settings struct {
					Goose string `yaml:"GOOSE_MODEL"`
					Aider string `yaml:"model"`
				}
				if yaml.Unmarshal(data, &settings) == nil {
					if c.AgentID == "goose" {
						cat.add(settings.Goose)
					} else {
						cat.add(settings.Aider)
					}
				}
			}
		}
		cat.add(os.Getenv(strings.ToUpper(c.AgentID) + "_MODEL"))
	case "cline", "amp":
		args = []string{"--help"}
	}
	if len(args) == 0 {
		return cat
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, c.BinaryPath, args...)
	cmd.Dir = root
	cmd.Env = catalogCmdEnv(os.Environ())
	cmd.WaitDelay = time.Second
	raw, err := cmd.Output()
	if err != nil {
		switch c.AgentID {
		case "cline", "amp":
			cat.warning = c.DisplayName + " --help failed. Check the CLI installation before launching."
		case "cursor":
			cat.warning = "Could not list Cursor models. Check login or enter a model ID."
		default:
			cat.warning = "Model list unavailable. Enter a model ID or use the CLI default."
		}
		return cat
	}
	cat.parse(c.AgentID, string(raw))
	return cat
}

func catalogCmdEnv(base []string) []string {
	out := make([]string, 0, len(base)+2)
	for _, kv := range base {
		k, _, _ := strings.Cut(kv, "=")
		switch strings.ToUpper(k) {
		case "NO_COLOR", "FORCE_COLOR", "CLICOLOR", "CLICOLOR_FORCE":
			continue
		}
		out = append(out, kv)
	}
	return append(out, "NO_COLOR=1", "CLICOLOR=0")
}

func (cat *groupCatalog) parse(agent, raw string) {
	raw = strings.ReplaceAll(catalogANSIRe.ReplaceAllString(raw, ""), "\r\n", "\n")
	if agent == "omp" {
		var result struct {
			Models []struct {
				Selector string
				Thinking []string
			}
		}
		if json.Unmarshal([]byte(raw), &result) == nil {
			for _, m := range result.Models {
				cat.add(m.Selector)
				if m.Thinking != nil {
					cat.restrict(m.Selector, m.Thinking)
				}
			}
		}
		return
	}
	header := false
	for _, line := range strings.Split(raw, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		id := fields[0]
		switch agent {
		case "pi":
			if len(fields) >= 2 && id == "provider" && fields[1] == "model" {
				header = true
				continue
			}
			if !header || len(fields) < 3 {
				continue
			}
			id += "/" + fields[1]
			if len(fields) > 4 && fields[4] == "no" {
				cat.restrict(id, []string{"off"})
			}
		case "agy":
			if !strings.Contains(line, "\t") {
				continue
			}
		case "opencode", "kilo":
			if len(fields) != 1 || !strings.Contains(id, "/") {
				continue
			}
		case "grok":
			if strings.TrimSpace(line) == "Available models:" {
				header = true
				continue
			}
			if !header || len(fields) < 2 || (id != "*" && id != "-") {
				continue
			}
			id = fields[1]
		case "cursor":
			if len(fields) < 3 || fields[1] != "-" {
				continue
			}
		case "qwen":
			if !strings.Contains(line, "--model ") {
				continue
			}
			_, val, ok := strings.Cut(line, `[default: "`)
			if !ok {
				continue
			}
			id, _, _ = strings.Cut(val, `"`)
		default:
			continue
		}
		cat.add(id)
	}
}
