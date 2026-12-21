package tui

import (
	"dodo/internal/agent/llm"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dodo/internal/config"
	"dodo/internal/core"
	"github.com/gdamore/tcell/v3"
	"github.com/gdamore/tcell/v3/vt"
)

func newSettingsTestApp(t *testing.T, initialJSONC string) (*App, string, string) {
	t.Helper()
	dir := t.TempDir()
	wsDir := filepath.Join(dir, "workspace", "subproject")
	if err := os.MkdirAll(wsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "config.jsonc")
	if initialJSONC != "" {
		if err := os.WriteFile(cfgPath, []byte(initialJSONC), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := config.LoadWithOptions(config.LoadOptions{
		GlobalPath:    cfgPath,
		WorkspaceRoot: wsDir,
		SkipEnvLayer:  true,
	})
	if err != nil {
		t.Fatalf("LoadWithOptions: %v", err)
	}
	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        wsDir,
		Config:      cfg,
		SkipTermPTY: true,
	})
	t.Cleanup(func() { mgr.Close() })
	mt := vt.NewMockTerm(vt.MockOptSize{X: 120, Y: 36})
	scr, err := tcell.NewTerminfoScreenFromTty(mt)
	if err != nil {
		t.Fatal(err)
	}
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(scr.Fini)
	app := New(AppOptions{
		Manager: mgr,
		Config:  cfg,
		Screen:  scr,
		Version: "test",
	})
	return app, cfgPath, wsDir
}

func TestSettingsRegistryGlobalSearchModifiedFilterResetAndInlineValidation(t *testing.T) {
	initial := `{
  // Keep my comment!
  "terminalScrollback": 25000,
  "nativeAgent": {
    "maxStepsPerTurn": 42
  }
}
`
	app, cfgPath, _ := newSettingsTestApp(t, initial)
	app.openConfigPane()
	ws := app.mgr.ActiveWorkspace()
	cfgPane := ws.ActivePane()
	cv := app.configView(cfgPane.ID)

	// 1. Cross-category global search from root via '/'
	app.handleConfigKey(tcell.NewEventKey(tcell.KeyRune, "/", tcell.ModNone), "/")
	for _, ch := range "max steps" {
		app.handleConfigKey(tcell.NewEventKey(tcell.KeyRune, string(ch), tcell.ModNone), string(ch))
	}
	app.handleConfigKey(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone), "enter")
	vis := app.visibleConfigItems(cv, cfgPane.ID)
	if len(vis) == 0 || !strings.Contains(vis[0].label, "[Safety] Max Steps per Turn") {
		t.Fatalf("expected global search hit '[Safety] Max Steps per Turn', got %+v", vis)
	}

	// 2. Open inline editor on hit, test invalid value populates red inline validation errMsg!
	app.handleConfigKey(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone), "enter")
	if cv.edit == nil {
		t.Fatal("expected inline editor open")
	}
	// Replace value with invalid "999999"
	app.handleConfigKey(tcell.NewEventKey(tcell.KeyCtrlU, "", tcell.ModCtrl), "ctrl+u")
	for _, ch := range "999999" {
		app.handleConfigKey(tcell.NewEventKey(tcell.KeyRune, string(ch), tcell.ModNone), string(ch))
	}
	app.handleConfigKey(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone), "enter")
	if cv.edit == nil || cv.edit.errMsg == "" {
		t.Fatalf("expected inline validation error keeping editor open, got edit=%+v", cv.edit)
	}
	// Cursor editing: clear -> type "50" -> Home -> Left (clamped) -> Right -> insert "1" -> "510"? Let's type "30", Home, Right, Backspace, type "6" => "60".
	app.handleConfigKey(tcell.NewEventKey(tcell.KeyCtrlU, "", tcell.ModCtrl), "ctrl+u")
	for _, ch := range "30" {
		app.handleConfigKey(tcell.NewEventKey(tcell.KeyRune, string(ch), tcell.ModNone), string(ch))
	}
	app.handleConfigKey(tcell.NewEventKey(tcell.KeyHome, "", tcell.ModNone), "home")
	app.handleConfigKey(tcell.NewEventKey(tcell.KeyRight, "", tcell.ModNone), "right")
	app.handleConfigKey(tcell.NewEventKey(tcell.KeyBackspace2, "", tcell.ModNone), "backspace")
	app.handleConfigKey(tcell.NewEventKey(tcell.KeyRune, "6", tcell.ModNone), "6")
	app.handleConfigKey(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone), "enter")
	if cv.edit != nil {
		t.Fatalf("expected editor closed after valid submit, err=%q", cv.edit.errMsg)
	}
	if app.cfg.NativeAgent.MaxStepsPerTurn != 60 {
		t.Fatalf("MaxStepsPerTurn = %d, want 60", app.cfg.NativeAgent.MaxStepsPerTurn)
	}

	// 3. Single-key 'r' Reset to Default restores default AND preserves JSONC comment!
	app.handleConfigKey(tcell.NewEventKey(tcell.KeyRune, "r", tcell.ModNone), "r")
	if app.cfg.NativeAgent.MaxStepsPerTurn != 0 {
		t.Fatalf("expected MaxStepsPerTurn reset to 0, got %d", app.cfg.NativeAgent.MaxStepsPerTurn)
	}
	raw, _ := os.ReadFile(cfgPath)
	if !strings.Contains(string(raw), "// Keep my comment!") {
		t.Fatalf("reset lost JSONC comment:\n%s", string(raw))
	}

	// 4. Clear search & toggle 'm' Modified-only filter -> finds terminalScrollback (25000).
	app.handleConfigKey(tcell.NewEventKey(tcell.KeyEscape, "", tcell.ModNone), "escape")
	app.handleConfigKey(tcell.NewEventKey(tcell.KeyRune, "m", tcell.ModNone), "m")
	if !cv.modifiedOnly {
		t.Fatal("expected modifiedOnly=true")
	}
	modItems := app.visibleConfigItems(cv, cfgPane.ID)
	foundScrollback := false
	for _, it := range modItems {
		if strings.Contains(it.label, "Terminal Scrollback") {
			foundScrollback = true
		}
	}
	if !foundScrollback {
		t.Fatalf("expected Terminal Scrollback in Modified view, got %+v", modItems)
	}
}

func TestSettingsPersistErrorsNotSwallowedReloadSyncsDiffAndParentTrust(t *testing.T) {
	app, cfgPath, wsDir := newSettingsTestApp(t, `{"agentReview":{"defaultViewMode":"unified"}}`)
	parentDir := filepath.Dir(wsDir)

	// 1. Parent-directory trust must show "ON (parent)" in Settings -> General!
	if err := app.persistTrustedFolders([]string{parentDir}); err != nil {
		t.Fatal(err)
	}
	app.openConfigPane()
	cv := app.configView(app.mgr.ActiveWorkspace().ActivePane().ID)
	genItems := app.buildGeneralConfigItems(cv)
	foundParentTrust := false
	for _, it := range genItems {
		if it.label == "Trust Current Workspace" {
			if it.badge != "ON (parent)" {
				t.Fatalf("expected parent trust badge 'ON (parent)', got %q (detail=%q)", it.badge, it.detail)
			}
			foundParentTrust = true
		}
	}
	if !foundParentTrust {
		t.Fatal("missing Trust Current Workspace item")
	}

	// 2. reloadConfig updates open diffViews[*].sideBySide live!
	dv := app.diffView(99)
	if dv.sideBySide {
		t.Fatal("expected initial sideBySide=false")
	}
	if err := os.WriteFile(cfgPath, []byte(`{"agentReview":{"defaultViewMode":"split"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	app.reloadConfig(false)
	if !dv.sideBySide {
		t.Fatal("expected reloadConfig to update open diffView sideBySide=true")
	}

	// 3. Corrupt config on disk -> toggling Safety Auto-Compact must NOT swallow persist error!
	if err := os.WriteFile(cfgPath, []byte(`{corrupt`), 0o600); err != nil {
		t.Fatal(err)
	}
	prevAutoCompact := app.cfg.NativeAgent.EffectiveAutoCompact()
	safetyItems := app.buildSafetyConfigItems(cv)
	safetyItems[0].action() // Auto-Compact Context
	if !strings.Contains(app.toast, "Save failed") {
		t.Fatalf("expected Save failed toast on corrupt config, got %q", app.toast)
	}
	if app.cfg.NativeAgent.EffectiveAutoCompact() != prevAutoCompact {
		t.Fatal("in-memory AutoCompact mutated despite disk save failure")
	}

	// 4. Command Palette includes declarative registry actions!
	app.openCommandPalette()
	foundPaletteSetting := false
	for _, it := range app.modal.Items {
		if strings.Contains(it.Label, "Setting: Toggle Mouse Capture") {
			foundPaletteSetting = true
			break
		}
	}
	if !foundPaletteSetting {
		t.Fatal("expected Command Palette to include registry-generated setting actions")
	}
}

func TestSettingsReviewFixesDefaultsThemeSingleOverrideAndNoGlobalLeak(t *testing.T) {
	app, cfgPath, wsDir := newSettingsTestApp(t, `{}`)
	app.openConfigPane()
	cv := app.configView(app.mgr.ActiveWorkspace().ActivePane().ID)

	// 1. Clean default config must report Modified:0 (requireCommandPermission default is false).
	if mod := app.countModifiedSettings(cv); mod != 0 {
		t.Fatalf("expected clean default config to have 0 modified settings, got %d", mod)
	}

	// 2. Single-color theme override writes ONLY that single color key and resetting it clears ONLY that key.
	if err := app.persistThemeColorOverride("accent", "#abcdef"); err != nil {
		t.Fatalf("persistThemeColorOverride accent: %v", err)
	}
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"accent"`) || strings.Contains(string(raw), `"background"`) || strings.Contains(string(raw), `"foreground"`) {
		t.Fatalf("single color override unexpectedly wrote sibling preset colors:\n%s", string(raw))
	}
	if err := app.persistThemeColorOverride("background", "#112233"); err != nil {
		t.Fatal(err)
	}
	if err := app.persistThemeColorOverride("accent", ""); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(cfgPath)
	if strings.Contains(string(raw), `"accent"`) || !strings.Contains(string(raw), `"#112233"`) {
		t.Fatalf("resetting single color override should only remove accent and keep background:\n%s", string(raw))
	}

	// 3. Resetting Subagent Model Override clears BOTH subagentProvider and subagentModel.
	if err := app.persistNativeConfig(func(c *config.NativeAgentConfig) error {
		c.SubagentProvider = "openai"
		c.SubagentModel = "gpt-5.4-mini"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, it := range app.buildSafetyConfigItems(cv) {
		if it.id == "nativeAgent.subagentModel" && it.reset != nil {
			it.reset()
		}
	}
	if app.cfg.NativeAgent.SubagentProvider != "" || app.cfg.NativeAgent.SubagentModel != "" {
		t.Fatalf("expected both subagentProvider and subagentModel cleared, got %q / %q", app.cfg.NativeAgent.SubagentProvider, app.cfg.NativeAgent.SubagentModel)
	}

	// 4. Project config trusted-folder toggle reloads project settings immediately and global edits
	//    do NOT leak project tools or untouched built-in default agents into global config.
	if err := os.MkdirAll(filepath.Join(wsDir, ".dodo"), 0o755); err != nil {
		t.Fatal(err)
	}
	projCfg := `{"tools": {"rg": "proj-rg"}, "nativeAgent": {"maxStepsPerTurn": 77}}`
	if err := os.WriteFile(filepath.Join(wsDir, ".dodo", "config.jsonc"), []byte(projCfg), 0o600); err != nil {
		t.Fatal(err)
	}
	app.reloadConfig(false)
	if app.cfg.Tools["rg"] != "" {
		t.Fatalf("untrusted project tool should not be active yet: %+v", app.cfg.Tools)
	}
	// Trust workspace -> persistTrustedFolders must reload immediately!
	if err := app.persistTrustedFolders([]string{wsDir}); err != nil {
		t.Fatal(err)
	}
	if app.cfg.Tools["rg"] != "proj-rg" {
		t.Fatalf("expected persistTrustedFolders to reload newly trusted project tools, got %+v", app.cfg.Tools)
	}
	// Add a global tool -> must NOT write project's "rg": "proj-rg" into global config!
	if err := app.mutateTools(func(m map[string]string) error {
		m["git"] = "global-git"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	globalRaw, _ := os.ReadFile(cfgPath)
	if strings.Contains(string(globalRaw), "proj-rg") {
		t.Fatalf("project tool override leaked into global config:\n%s", string(globalRaw))
	}

	// 5. Grapheme-safe CJK sliceDisplayColumns never splits double-width runes or drifts startCol.
	vis, actualStart := sliceDisplayColumns(splitGraphemes("中文ABC"), 1, 4)
	if actualStart != 2 || vis != "文AB" {
		t.Fatalf("sliceDisplayColumns CJK mid-char = (%q, %d), want (\"文AB\", 2)", vis, actualStart)
	}
}

func TestSettingsCustomProviderGuidedCreationAndModelPicker(t *testing.T) {
	app, cfgPath, _ := newSettingsTestApp(t, `{}`)
	app.openConfigPane()
	ws := app.mgr.ActiveWorkspace()
	cfgPane := ws.ActivePane()
	cv := app.configView(cfgPane.ID)

	findItem := func(items []configItem, id string) *configItem {
		for i := range items {
			if items[i].id == id {
				return &items[i]
			}
		}
		return nil
	}

	// 0. Fresh config starts with 0 providers and 0 models (no hardcoded anthropic/openai/gemini/deepseek/ollama).
	if len(app.cfg.NativeAgent.Providers) != 0 || len(app.cfg.NativeAgent.Models) != 0 {
		t.Fatalf("expected fresh config to have 0 providers and 0 models, got providers=%+v models=%+v", app.cfg.NativeAgent.Providers, app.cfg.NativeAgent.Models)
	}

	// 1. Global search from Settings root for "provider" surfaces + Add Provider… without unconfigured preset clutter.
	app.handleConfigKey(tcell.NewEventKey(tcell.KeyRune, "/", tcell.ModNone), "/")
	for _, ch := range "add provider" {
		app.handleConfigKey(tcell.NewEventKey(tcell.KeyRune, string(ch), tcell.ModNone), string(ch))
	}
	app.handleConfigKey(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone), "enter")
	searchVis := app.visibleConfigItems(cv, cfgPane.ID)
	addHit := findItem(searchVis, "provider.add")
	if addHit == nil {
		t.Fatalf("expected global search for 'add provider' to find provider.add, got %+v", searchVis)
	}
	if findItem(searchVis, "provider.ollama") != nil {
		t.Fatalf("did not expect unconfigured ollama provider in search results: %+v", searchVis)
	}
	app.handleConfigKey(tcell.NewEventKey(tcell.KeyEscape, "", tcell.ModNone), "escape")

	addHit.action()
	if cv.current().kind != configPageNewProvider || cv.newProvider.id != "" || cv.newProvider.baseURL != "" || cv.newProvider.kind != "openai-chat" {
		t.Fatalf("unexpected provider draft %+v", cv.newProvider)
	}
	typeIntoEdit := func(s string) {
		app.handleConfigKey(tcell.NewEventKey(tcell.KeyCtrlU, "", tcell.ModCtrl), "ctrl+u")
		for _, ch := range s {
			app.handleConfigKey(tcell.NewEventKey(tcell.KeyRune, string(ch), tcell.ModNone), string(ch))
		}
		app.handleConfigKey(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone), "enter")
	}

	findItem(app.buildConfigItems(cv, cfgPane.ID), "newProvider.id").action()
	typeIntoEdit("anthropic")
	findItem(app.buildConfigItems(cv, cfgPane.ID), "newProvider.baseURL").action()
	typeIntoEdit("https://api.anthropic.com")
	cv.newProvider.kind = "anthropic"
	// Fill API Key (Secret) and click Save Provider & Add Models…
	newItems := app.buildConfigItems(cv, cfgPane.ID)
	findItem(newItems, "newProvider.apiKey").action()
	if cv.edit == nil || !cv.edit.secret {
		t.Fatalf("expected masked secret inline edit for API key")
	}
	typeIntoEdit("sk-ant-test-12345")
	newItems = app.buildConfigItems(cv, cfgPane.ID)
	findItem(newItems, "newProvider.createAndModels").action()

	// Transitions straight to Add Model page for "anthropic" with provider & secret saved!
	if cv.current().kind != configPageAddModel || cv.current().providerID != "anthropic" {
		t.Fatalf("expected navigation to AddModel(anthropic), got %+v (toast=%q)", cv.current(), app.toast)
	}
	pc, ok := app.cfg.NativeAgent.Providers["anthropic"]
	if !ok || pc.Kind != "anthropic" || pc.BaseURL != "https://api.anthropic.com" {
		t.Fatalf("unexpected saved anthropic provider: exists=%v pc=%+v", ok, pc)
	}
	if app.cfg.AgentSecrets["anthropic"] != "sk-ant-test-12345" {
		t.Fatalf("expected API key saved to AgentSecrets, got %q", app.cfg.AgentSecrets["anthropic"])
	}

	cv.remotePID = "anthropic"
	cv.remoteModels = []llm.RemoteModel{{ID: "claude-sonnet-4-6"}, {ID: "claude-opus-4-6"}}
	for _, id := range []string{"addModel.item.claude-sonnet-4-6", "addModel.item.claude-opus-4-6", "addModel.save"} {
		findItem(app.buildConfigItems(cv, cfgPane.ID), id).action()
	}
	if cv.current().kind != configPageProviderDetail {
		t.Fatal("expected provider detail after batch save")
	}
	findItem(app.buildConfigItems(cv, cfgPane.ID), "provider.anthropic.model.add").action()
	addModItems := app.buildConfigItems(cv, cfgPane.ID)
	findItem(addModItems, "addModel.custom").action()
	typeIntoEdit("claude-custom-x")

	if len(app.cfg.NativeAgent.Providers["anthropic"].Models) != 3 {
		t.Fatalf("expected 3 models on provider, got %+v", app.cfg.NativeAgent.Providers["anthropic"].Models)
	}
	if app.cfg.NativeAgent.DefaultProvider != "anthropic" || app.cfg.NativeAgent.DefaultModel != "claude-sonnet-4-6" {
		t.Fatalf("expected first added model auto-activated, got %q / %q", app.cfg.NativeAgent.DefaultProvider, app.cfg.NativeAgent.DefaultModel)
	}
	rawCfg, err := os.ReadFile(cfgPath)
	if err != nil || !strings.Contains(string(rawCfg), `"providers"`) || !strings.Contains(string(rawCfg), `"models"`) || !strings.Contains(string(rawCfg), `"claude-opus-4-6"`) {
		t.Fatalf("expected provider and nested models persisted on disk, err=%v raw:\n%s", err, string(rawCfg))
	}

	cv.openNewProviderPage()
	// Duplicate ID ("anthropic") is rejected inline.
	newItems = app.buildConfigItems(cv, cfgPane.ID)
	findItem(newItems, "newProvider.id").action()
	typeIntoEdit("anthropic")
	if cv.edit == nil || cv.edit.errMsg == "" {
		t.Fatalf("expected duplicate provider ID 'anthropic' rejected inline")
	}
	typeIntoEdit("anthropic-relay")
	newItems = app.buildConfigItems(cv, cfgPane.ID)
	findItem(newItems, "newProvider.baseURL").action()
	typeIntoEdit("https://relay.example.com")
	newItems = app.buildConfigItems(cv, cfgPane.ID)
	findItem(newItems, "newProvider.createAndModels").action()
	cv.pop()
	if cv.current().kind != configPageProviderDetail || cv.current().providerID != "anthropic-relay" {
		t.Fatalf("expected ProviderDetail(anthropic-relay), got %+v", cv.current())
	}
	// Provider Detail keeps item 0 as Base URL and exposes API Key (Secret).
	detailItems := app.buildConfigItems(cv, cfgPane.ID)
	if len(detailItems) == 0 || detailItems[0].id != "provider.anthropic-relay.baseURL" {
		t.Fatalf("expected item 0 to stay Base URL, got %+v", detailItems)
	}
	// Bind the same model ID ("claude-sonnet-4-6") to the second provider instance too!
	if err := app.commitConfiguredModels(nil, config.ModelConfig{ID: "claude-sonnet-4-6", Provider: "anthropic-relay"}); err != nil {
		t.Fatalf("commitConfiguredModel on second provider failed: %v", err)
	}
	if len(app.cfg.NativeAgent.EffectiveModels()) != 4 {
		t.Fatalf("expected 4 total configured models across 2 providers, got %+v", app.cfg.NativeAgent.EffectiveModels())
	}

	// 6. Model details update limits without changing the provider.
	cv.push(configPageFrame{kind: configPageModelDetail, providerID: "anthropic-relay", modelID: "claude-sonnet-4-6"})
	mdItems := app.buildConfigItems(cv, cfgPane.ID)
	findItem(mdItems, "modelDetail.limits").action()
	typeIntoEdit("180000 32000")
	gotModel, found := app.cfg.NativeAgent.FindModel("anthropic-relay", "claude-sonnet-4-6")
	if !found || gotModel.ContextWindow != 180000 || gotModel.MaxOutputTokens != 32000 {
		t.Fatalf("expected updated model limits on anthropic-relay/claude-sonnet-4-6, got found=%v m=%+v", found, gotModel)
	}
	// Activate the custom model.
	cv.push(configPageFrame{kind: configPageModelDetail, providerID: "anthropic", modelID: "claude-custom-x"})
	findItem(app.buildConfigItems(cv, cfgPane.ID), "modelDetail.setActive").action()
	if app.cfg.NativeAgent.DefaultProvider != "anthropic" || app.cfg.NativeAgent.DefaultModel != "claude-custom-x" {
		t.Fatalf("expected anthropic/claude-custom-x activated, got %q/%q", app.cfg.NativeAgent.DefaultProvider, app.cfg.NativeAgent.DefaultModel)
	}
	if findItem(mdItems, "modelDetail.provider") != nil {
		t.Fatal("unexpected move action")
	}
	// Restore anthropic / claude-sonnet-4-6 as active before cascade-delete check below.
	if err := app.persistNativeConfig(func(na *config.NativeAgentConfig) error {
		na.DefaultProvider = "anthropic"
		na.DefaultModel = "claude-sonnet-4-6"
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// 7. Opening New Provider while modifiedOnly=true clears modifiedOnly; LAN plain http:// requires Allow Insecure HTTP toggle ON.
	cv.modifiedOnly = true
	app.openNewProviderConfigPane()
	if cv.modifiedOnly {
		t.Fatalf("expected openNewProviderConfigPane to clear modifiedOnly")
	}
	if cv.current().kind != configPageNewProvider {
		t.Fatal("expected new provider")
	}
	lanItems := app.visibleConfigItems(cv, cfgPane.ID)
	if len(lanItems) < 5 {
		t.Fatalf("expected full New Provider form visible, got %d items", len(lanItems))
	}
	findItem(lanItems, "newProvider.id").action()
	typeIntoEdit("lan-vllm")
	findItem(lanItems, "newProvider.baseURL").action()
	typeIntoEdit("http://192.168.1.10:8000/v1")
	lanItems = app.buildConfigItems(cv, cfgPane.ID)
	createBtn := findItem(lanItems, "newProvider.createAndModels")
	if createBtn.badge != "Enable HTTP" {
		t.Fatalf("expected warning badge 'Enable HTTP' before allowing insecure HTTP, got %q", createBtn.badge)
	}
	createBtn.action()
	if _, exists := app.cfg.NativeAgent.Providers["lan-vllm"]; exists {
		t.Fatalf("expected http:// LAN provider rejected while allowInsecureHTTP is false")
	}
	findItem(lanItems, "provider.advanced").action()
	findItem(app.buildConfigItems(cv, cfgPane.ID), "newProvider.allowInsecureHTTP").action()
	lanItems = app.buildConfigItems(cv, cfgPane.ID)
	findItem(lanItems, "newProvider.createAndModels").action()
	if p, exists := app.cfg.NativeAgent.Providers["lan-vllm"]; !exists || !p.AllowInsecureHTTP {
		t.Fatalf("expected lan-vllm created with AllowInsecureHTTP=true, got exists=%v p=%+v", exists, p)
	}

	// 8. Deleting the active provider ("anthropic") cascades removal of its bound models, secret, and selects a replacement.
	cv.push(configPageFrame{kind: configPageProviderDetail, providerID: "anthropic"})
	antDetail := app.buildConfigItems(cv, cfgPane.ID)
	findItem(antDetail, "provider.anthropic.delete").action()
	if app.modal == nil {
		t.Fatal("expected confirm delete modal")
	}
	app.activateModalItem(0)
	if _, exists := app.cfg.NativeAgent.Providers["anthropic"]; exists {
		t.Fatalf("expected anthropic deleted from providers")
	}
	if len(app.cfg.NativeAgent.ModelsForProvider("anthropic")) != 0 {
		t.Fatalf("expected all models bound to anthropic cascade-removed")
	}
	if app.cfg.NativeAgent.DefaultProvider != "anthropic-relay" || app.cfg.NativeAgent.DefaultModel != "claude-sonnet-4-6" {
		t.Fatalf("expected fallback model selected after deleting active provider, got %q / %q", app.cfg.NativeAgent.DefaultProvider, app.cfg.NativeAgent.DefaultModel)
	}

	// 9. Editing a single field on a project-layer custom provider (not yet in global config.jsonc)
	//    preserves its kind and baseURL instead of failing validation with missing kind.
	app2, _, wsDir2 := newSettingsTestApp(t, `{}`)
	if err := os.MkdirAll(filepath.Join(wsDir2, ".dodo"), 0o755); err != nil {
		t.Fatal(err)
	}
	projCustom := `{"nativeAgent":{"providers":{"proj-gw":{"kind":"openai-chat","baseURL":"https://gw.example.com/v1","defaultModel":"gw-1"}}}}`
	if err := os.WriteFile(filepath.Join(wsDir2, ".dodo", "config.jsonc"), []byte(projCustom), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := app2.persistTrustedFolders([]string{wsDir2}); err != nil {
		t.Fatal(err)
	}
	app2.openConfigPane()
	p2 := app2.mgr.ActiveWorkspace().ActivePane()
	cv2 := app2.configView(p2.ID)
	cv2.push(configPageFrame{kind: configPageProviderDetail, providerID: "proj-gw"})
	cv2.current().advanced = true
	projDetail := app2.buildConfigItems(cv2, p2.ID)
	findItem(projDetail, "provider.proj-gw.name").action()
	app2.handleConfigKey(tcell.NewEventKey(tcell.KeyCtrlU, "", tcell.ModCtrl), "ctrl+u")
	for _, ch := range "Project Gateway" {
		app2.handleConfigKey(tcell.NewEventKey(tcell.KeyRune, string(ch), tcell.ModNone), string(ch))
	}
	app2.handleConfigKey(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone), "enter")
	if cv2.edit != nil {
		t.Fatalf("expected editing project-defined custom provider to succeed, err=%q", cv2.edit.errMsg)
	}
	if got := app2.cfg.NativeAgent.Providers["proj-gw"]; got.Kind != "openai-chat" || got.BaseURL != "https://gw.example.com/v1" || got.Name != "Project Gateway" {
		t.Fatalf("expected project custom provider kind/baseURL preserved, got %+v", got)
	}
}

func TestSettingsConciseDetailsAndBadgeSpacing(t *testing.T) {
	app, _, _ := newSettingsTestApp(t, `{}`)
	app.openConfigPane()
	ws := app.mgr.ActiveWorkspace()
	cfgPane := ws.ActivePane()
	cv := app.configView(cfgPane.ID)

	checkConcise := func(pageName string, skipIDs map[string]bool) {
		t.Helper()
		for _, it := range app.buildConfigItems(cv, cfgPane.ID) {
			if skipIDs[it.id] {
				continue
			}
			if w := displayWidth(it.detail); w > 32 {
				t.Fatalf("%s item %q detail too verbose (%d cols): %q", pageName, it.id, w, it.detail)
			}
		}
	}

	// Root settings descriptions should stay short and scannable (no verbose prose paragraphs).
	checkConcise("root", map[string]bool{"action.reload": true})

	// Key sub-pages (General, Display, Safety, Theme controls) should also stay concise.
	for _, page := range []struct {
		name string
		kind configPageKind
	}{
		{"general", configPageGeneral},
		{"display", configPageDisplay},
		{"safety", configPageSafety},
		{"theme", configPageTheme},
	} {
		cv.push(configPageFrame{kind: page.kind})
		for _, it := range app.buildConfigItems(cv, cfgPane.ID) {
			if strings.HasPrefix(it.id, "theme.preset.") || it.id == "trust.current" || it.id == "configFile" {
				continue // dynamic paths / preset descriptions live outside static labels
			}
			if w := displayWidth(it.detail); w > 32 {
				t.Fatalf("%s item %q detail too verbose (%d cols): %q", page.name, it.id, w, it.detail)
			}
		}
		cv.pop()
	}

	cv.openNewProviderPage()
	checkConcise("newProvider", nil)

	// Render into a narrow pane where a long label+detail truncates and verify 2-cell gap before badge.
	scr, ok := app.screen.(tcell.Screen)
	if !ok {
		t.Fatalf("expected app.screen to implement tcell.Screen")
	}
	app.Draw()
	scr.Clear()
	narrow := core.Rect{X: 0, Y: 0, W: 44, H: 18}
	app.drawConfigPane(ws, cfgPane, narrow, true)
	txt := screenText(scr)
	// Verify truncated item rows leave >= 2 blank spaces before right-side badges.
	checkedTruncatedRow := false
	for _, line := range strings.Split(txt, "\n") {
		if strings.Contains(line, "↑/↓ nav") {
			continue // bottom help footer has no right-side badge
		}
		if !strings.Contains(line, " · ") && !strings.Contains(line, " | ") {
			continue
		}
		idx := strings.Index(line, "…")
		if idx < 0 {
			continue
		}
		checkedTruncatedRow = true
		rest := line[idx+len("…"):]
		if !strings.HasPrefix(rest, "  ") {
			t.Fatalf("expected >=2 spaces after ellipsis before badge, got line: %q", line)
		}
	}
	if !checkedTruncatedRow {
		t.Fatalf("expected at least one truncated item row in narrow settings pane:\n%s", txt)
	}
}

func TestSettingsShortTitles(t *testing.T) {
	a, _, _ := newSettingsTestApp(t, "{}")
	items := a.buildRootConfigItems(newConfigPaneView(), a.activeAgent())
	want := strings.Fields("General Model Mode Effort Display Providers Safety Hooks MCP Skills Theme Sessions Reload")
	if len(items) != len(want) {
		t.Fatalf("got %d settings entries, want %d", len(items), len(want))
	}
	for i, it := range items {
		if it.label != want[i] {
			t.Errorf("%s: got %q, want %q", it.id, it.label, want[i])
		}
	}
}

func TestProviderDeletionPersistsCredentialedFallback(t *testing.T) {
	app, path, _ := newSettingsTestApp(t, `{"secretBackend":"file","nativeAgent":{
 "defaultProvider":"a","defaultModel":"one","providers":{
 "a":{"kind":"openai-chat","baseURL":"https://a.example.com","models":[{"id":"one"}]},
 "b":{"kind":"openai-chat","baseURL":"https://b.example.com","models":[{"id":"two"}]},
 "c":{"kind":"openai-chat","baseURL":"https://c.example.com","models":[{"id":"three"}]}
 }}}`)
	if err := app.persistAgentSecrets(func(s map[string]string) error { s["c"] = "test-secret"; return nil }); err != nil {
		t.Fatal(err)
	}
	cv := newConfigPaneView()
	cv.push(configPageFrame{kind: configPageProviderDetail, providerID: "a"})
	for _, it := range app.buildProviderDetailConfigItems(cv, "a") {
		if it.id == "provider.a.delete" {
			it.action()
			break
		}
	}
	if app.modal == nil {
		t.Fatal("missing confirmation")
	}
	app.activateModalItem(0)
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.NativeAgent.DefaultProvider != "c" || cfg.NativeAgent.DefaultModel != "three" {
		t.Fatalf("saved fallback %s/%s", cfg.NativeAgent.DefaultProvider, cfg.NativeAgent.DefaultModel)
	}
}

func TestSettingsNativeWebToggle(t *testing.T) {
	app, _, _ := newSettingsTestApp(t, `{"nativeAgent":{"web":{"searchProvider":"duckduckgo"}}}`)
	app.openConfigPane()
	cv := app.configView(app.mgr.ActiveWorkspace().ActivePane().ID)
	for _, it := range app.buildSafetyConfigItems(cv) {
		if it.id != "nativeAgent.web.enabled" {
			continue
		}
		it.action()
		if app.cfg.NativeAgent.Web.IsEnabled() {
			t.Fatal("web tools still enabled after toggle")
		}
		it.reset()
		if !app.cfg.NativeAgent.Web.IsEnabled() || app.cfg.NativeAgent.Web.SearchProvider != "duckduckgo" {
			t.Fatalf("web reset lost provider: %+v", app.cfg.NativeAgent.Web)
		}
		return
	}
	t.Fatal("missing native web setting")
}
