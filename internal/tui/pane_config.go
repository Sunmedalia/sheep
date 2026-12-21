package tui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"dodo/internal/agent/harness"
	"dodo/internal/agent/llm"
	"dodo/internal/agent/skills"
	"dodo/internal/config"
	"dodo/internal/core"
	"github.com/gdamore/tcell/v3"
	"github.com/rivo/uniseg"
)

type configPageKind uint8

const (
	configPageRoot configPageKind = iota
	configPageGeneral
	configPageActivityIcons
	configPageExtraPaths
	configPageTools
	configPageTrustedFolders
	configPageAddModel
	configPageModelDetail
	configPageMode
	configPageEffort
	configPageDisplay
	configPageThinking
	configPageEndpoints
	configPageNewProvider
	configPageProviderDetail
	configPageProviderHeaders
	configPageSafety
	configPageHooks
	configPageMCP
	configPageMCPEnv
	configPageMCPHeaders
	configPageSkills
	configPageTheme
	configPageThemeOverrides
	configPageThemeAutoDark
	configPageThemeAutoLight
	configPageSessions
)

type configPageFrame struct {
	advanced       bool
	selectedModels map[string]bool
	kind           configPageKind
	providerID     string
	modelID        string
	mcpID          string
	filter         string
	filterInput    TextInput
	filtering      bool
	selected       int
	scroll         int
}

type configInlineEdit struct {
	title       string
	placeholder string
	value       string
	input       TextInput
	cursor      int // grapheme offset inside value
	scrollX     int // horizontal display-column scroll offset
	secret      bool
	errMsg      string
	onSubmit    func(string) bool
}

type configItem struct {
	id             string
	category       string
	label          string
	detail         string
	badge          string
	badgeStyle     string // "" | "accent" | "success" | "warning" | "muted"
	sourceTag      string // "" | "[project]" | "[env]" | "[cli]"
	modified       bool
	keywords       string
	action         func()
	editAction     func() // optional 'e' shortcut (e.g. edit model metadata)
	deleteAction   func() // optional 'd' shortcut (e.g. delete model)
	activateAction func() // optional 'a' shortcut (e.g. add & activate model)
	onHighlight    func()
	reset          func() // single-key Reset to Default ('r')
}

type newProviderDraft struct {
	id                string
	kind              string
	baseURL           string
	apiKey            string
	apiKeyEnv         string
	allowInsecureHTTP bool
}

func defaultNewProviderDraft() newProviderDraft {
	return newProviderDraft{

		kind: "openai-chat",
	}
}

type configPaneView struct {
	table              viewSettings
	stack              []configPageFrame
	edit               *configInlineEdit
	newProvider        newProviderDraft
	modifiedOnly       bool
	globalSearch       bool
	remotePID          string
	remoteModels       []llm.RemoteModel
	remoteLoading      bool
	remoteSeq          uint64
	sessions           []harness.SessionSummary
	sessionsErr        string
	sessionsDone       bool
	sessionsLoading    bool
	sessionsSeq        uint64
	harnesses          []config.ExternalHarnessStatus
	harnessesDone      bool
	harnessesLoading   bool
	harnessesSeq       uint64
	hookProjectScope   bool
	skills             []skills.Skill
	skillsDone         bool
	skillsLoading      bool
	skillsSeq          uint64
	wsMCP              []config.DiscoveredMCPServer
	wsMCPRoot          string
	wsMCPDone          bool
	secPermPath        string
	secPermWarn        string
	secPermInsecure    bool
	secPermDone        bool
	trustCacheKey      string
	trustCached        bool
	trustDirect        bool
	trustParent        string
	themePreviewActive bool
	themePresets       []config.ThemePreset
	themeChoices       []config.ThemePreset
	modifiedCount      int
	modCountKey        string
	searchableCache    []configItem
	searchableKey      string
	listRect           core.Rect
	firstRow           int
}

func splitGraphemes(s string) []string {
	if s == "" {
		return nil
	}
	var out []string
	gr := uniseg.NewGraphemes(s)
	for gr.Next() {
		out = append(out, gr.Str())
	}
	return out
}

func newConfigPaneView() *configPaneView {
	return &configPaneView{
		stack: []configPageFrame{{kind: configPageRoot}},
	}
}

func (v *configPaneView) startEdit(ed *configInlineEdit) {
	if ed == nil {
		v.edit = nil
		return
	}
	ed.input.SetValue(ed.value)
	ed.cursor = len(splitGraphemes(ed.value))
	ed.errMsg = ""
	v.edit = ed
}

func (a *App) invalidateConfigMCPCache() {
	for _, cv := range a.configViews {
		if cv != nil {
			cv.wsMCPDone = false
			cv.wsMCP = nil
		}
	}
}

func (v *configPaneView) setEditError(msg string) {
	if v != nil && v.edit != nil {
		v.edit.errMsg = strings.TrimSpace(msg)
	}
}

func (v *configPaneView) current() *configPageFrame {
	if len(v.stack) == 0 {
		v.stack = []configPageFrame{{kind: configPageRoot}}
	}
	return &v.stack[len(v.stack)-1]
}

func (v *configPaneView) push(f configPageFrame) {
	v.edit = nil
	v.globalSearch = false
	v.stack = append(v.stack, f)
}

func (v *configPaneView) pop() bool {
	v.edit = nil
	if len(v.stack) <= 1 {
		return false
	}
	v.stack = v.stack[:len(v.stack)-1]
	return true
}

func (v *configPaneView) openNewProviderPage() {
	v.modifiedOnly = false
	v.newProvider = defaultNewProviderDraft()
	v.push(configPageFrame{kind: configPageNewProvider})
}

func (v *configPaneView) openAddModelPage(providerID string) {
	v.modifiedOnly = false
	v.remoteSeq++
	v.remoteLoading = false
	v.remotePID = ""
	v.remoteModels = nil
	v.push(configPageFrame{kind: configPageAddModel, providerID: providerID})
}

func (a *App) configView(paneID int) *configPaneView {
	v, ok := a.configViews[paneID]
	if !ok {
		v = newConfigPaneView()
		a.configViews[paneID] = v
	}
	return v
}

func (a *App) hasLoadingConfig() bool {
	for _, cv := range a.configViews {
		if cv != nil && (cv.sessionsLoading || cv.harnessesLoading || cv.skillsLoading || cv.remoteLoading) {
			return true
		}
	}
	return false
}

func (a *App) initConfigPane(p *core.Pane) {
	if p == nil || p.Kind != core.PaneConfig {
		return
	}
	v := a.configView(p.ID)
	if !v.harnessesDone && !v.harnessesLoading {
		a.refreshConfigHarnessesAsync(v)
	}
}

func (a *App) openConfigPane() {
	p := a.focusKind(core.PaneConfig)
	a.initConfigPane(p)
	a.SyncFocusWithActivePane()
}

func (a *App) openHooksConfigPane() {
	p := a.focusKind(core.PaneConfig)
	if p != nil {
		v := a.configView(p.ID)
		v.edit = nil
		v.globalSearch = false
		a.refreshConfigHarnessesAsync(v)
		v.stack = []configPageFrame{
			{kind: configPageRoot},
			{kind: configPageHooks},
		}
	}
	a.SyncFocusWithActivePane()
}

func (a *App) openNewProviderConfigPane() {
	p := a.focusKind(core.PaneConfig)
	a.initConfigPane(p)
	if p != nil {
		v := a.configView(p.ID)
		v.edit = nil
		v.globalSearch = false
		v.modifiedOnly = false
		v.newProvider = defaultNewProviderDraft()
		v.stack = []configPageFrame{
			{kind: configPageRoot},
			{kind: configPageEndpoints},
			{kind: configPageNewProvider},
		}
	}
	a.SyncFocusWithActivePane()
}

func (a *App) openModelsConfigPane() {
	p := a.focusKind(core.PaneConfig)
	a.initConfigPane(p)
	if p != nil {
		v := a.configView(p.ID)
		v.edit = nil
		v.globalSearch = false
		v.modifiedOnly = false
		v.stack = []configPageFrame{
			{kind: configPageRoot},
			{kind: configPageEndpoints},
		}
	}
	a.SyncFocusWithActivePane()
}

func (a *App) openAddModelConfigPane(providerID string) {
	enabled := a.enabledProviderIDs()
	if len(enabled) == 0 {
		a.openNewProviderConfigPane()
		a.Toast("Add a provider first before adding models")
		return
	}
	target := strings.TrimSpace(providerID)
	found := false
	for _, id := range enabled {
		if id == target {
			found = true
			break
		}
	}
	if !found {
		if len(enabled) > 1 {
			a.openAddModelProviderPicker("")
			return
		}
		target = enabled[0]
	}
	p := a.focusKind(core.PaneConfig)
	a.initConfigPane(p)
	if p != nil {
		v := a.configView(p.ID)
		v.edit = nil
		v.globalSearch = false
		v.modifiedOnly = false
		v.stack = []configPageFrame{
			{kind: configPageRoot},
			{kind: configPageEndpoints},
			{kind: configPageProviderDetail, providerID: target},
		}
		v.openAddModelPage(target)
	}
	a.SyncFocusWithActivePane()
}

func (a *App) refreshConfigSessionsAsync(v *configPaneView, ag *core.AgentController) {
	if v == nil {
		return
	}
	v.sessions = nil
	v.sessionsErr = ""
	v.sessionsDone = false
	if ag == nil {
		v.sessionsDone = true
		v.sessionsLoading = false
		return
	}
	v.sessionsSeq++
	seq := v.sessionsSeq
	v.sessionsLoading = true
	a.spawnBG(func(bgCtx context.Context) {
		s, err := ag.ListSessions(30)
		if bgCtx.Err() != nil {
			return
		}
		a.Post(func() {
			if v.sessionsSeq != seq {
				return
			}
			v.sessionsLoading = false
			v.sessionsDone = true
			if err != nil {
				v.sessionsErr = err.Error()
			} else {
				v.sessions = s
			}
		})
	})
}

func (a *App) refreshConfigSkillsAsync(v *configPaneView) {
	if v == nil {
		return
	}
	wsRoot := a.activeWorkspaceRoot()
	cfgDir := ""
	if a.cfg.FilePath != "" {
		cfgDir = filepath.Dir(a.cfg.FilePath)
	}
	backend := a.mgr.Backend()
	skillsCfg := a.cfg.NativeAgent.Skills
	v.skillsSeq++
	seq := v.skillsSeq
	v.skillsLoading = true
	a.spawnBG(func(bgCtx context.Context) {
		ctx, cancel := context.WithTimeout(bgCtx, 10*time.Second)
		defer cancel()
		cat := skills.Discover(ctx, skills.DiscoverOptions{
			WorkspaceRoot: wsRoot,
			Backend:       backend,
			ConfigDir:     cfgDir,
			Config:        skillsCfg,
		})
		if bgCtx.Err() != nil {
			return
		}
		found := cat.All()
		a.Post(func() {
			if v.skillsSeq != seq {
				return
			}
			v.skills = found
			v.skillsDone = true
			v.skillsLoading = false
			v.modCountKey = ""
			v.searchableKey = ""
		})
	})
}

func (a *App) refreshConfigSkills(v *configPaneView) {
	if v == nil {
		return
	}
	v.skillsSeq++
	wsRoot := a.activeWorkspaceRoot()
	cfgDir := ""
	if a.cfg.FilePath != "" {
		cfgDir = filepath.Dir(a.cfg.FilePath)
	}
	cat := skills.Discover(context.Background(), skills.DiscoverOptions{
		WorkspaceRoot: wsRoot,
		Backend:       a.mgr.Backend(),
		ConfigDir:     cfgDir,
		Config:        a.cfg.NativeAgent.Skills,
	})
	v.skills = cat.All()
	v.skillsDone = true
	v.skillsLoading = false
	v.modCountKey = ""
	v.searchableKey = ""
}

func (a *App) refreshConfigHarnessesAsync(v *configPaneView) {
	if v == nil {
		return
	}
	if a.harnessDetectFn != nil {
		a.refreshConfigHarnesses(v)
		return
	}
	projectDir := a.activeWorkspaceRoot()
	opts := config.HarnessDetectOptions{
		ProjectDir: projectDir,
		Project:    v.hookProjectScope,
		ExtraPaths: append([]string(nil), a.cfg.ExtraPaths...),
	}
	v.harnessesSeq++
	seq := v.harnessesSeq
	v.harnessesLoading = true
	a.spawnBG(func(bgCtx context.Context) {
		detected := config.DetectExternalHarnesses(opts)
		if bgCtx.Err() != nil {
			return
		}
		a.Post(func() {
			if v.harnessesSeq != seq {
				return
			}
			v.harnesses = detected
			v.harnessesDone = true
			v.harnessesLoading = false
			v.modCountKey = ""
			v.searchableKey = ""
		})
	})
}

func (a *App) refreshConfigHarnesses(v *configPaneView) {
	if v == nil {
		return
	}
	v.harnessesSeq++
	projectDir := a.activeWorkspaceRoot()
	detect := a.harnessDetectFn
	if detect == nil {
		detect = config.DetectExternalHarnesses
	}
	v.harnesses = detect(config.HarnessDetectOptions{
		ProjectDir: projectDir,
		Project:    v.hookProjectScope,
		ExtraPaths: a.cfg.ExtraPaths,
	})
	v.harnessesDone = true
	v.harnessesLoading = false
	v.modCountKey = ""
	v.searchableKey = ""
}

func shortenHomePath(p string) string {
	if p == "" {
		return ""
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return p
	}
	if p == home {
		return "~"
	}
	prefix := home + string(os.PathSeparator)
	if strings.HasPrefix(p, prefix) {
		return "~" + string(os.PathSeparator) + strings.TrimPrefix(p, prefix)
	}
	return p
}

func (kind configPageKind) title() string {
	return configPageFrame{kind: kind}.title()
}

func (f configPageFrame) title() string {
	switch f.kind {
	case configPageRoot:
		return "Settings"
	case configPageGeneral:
		return "General"
	case configPageActivityIcons:
		return "Icons"
	case configPageExtraPaths:
		return "PATH"
	case configPageTools:
		return "Tools"
	case configPageTrustedFolders:
		return "Trusted Folders"
	case configPageAddModel:
		if f.providerID != "" {
			return "Add Model (" + f.providerID + ")"
		}
		return "Add Model"
	case configPageModelDetail:
		return fallback(f.modelID, "Model")
	case configPageMode:
		return "Mode"
	case configPageEffort:
		return "Effort"
	case configPageDisplay:
		return "Display"
	case configPageThinking:
		return "Thinking"
	case configPageEndpoints:
		return "Providers"
	case configPageNewProvider:
		return "New Provider"
	case configPageProviderDetail:
		return fallback(f.providerID, "Provider")
	case configPageProviderHeaders:
		return fallback(f.providerID, "Provider") + " Headers"
	case configPageSafety:
		return "Safety"
	case configPageHooks:
		return "Hooks"
	case configPageMCP:
		return "MCP"
	case configPageMCPEnv:
		return fallback(f.mcpID, "MCP") + " Env"
	case configPageMCPHeaders:
		return fallback(f.mcpID, "MCP") + " Headers"
	case configPageSkills:
		return "Skills"
	case configPageTheme:
		return "Theme"
	case configPageThemeOverrides:
		return "Colors"
	case configPageThemeAutoDark:
		return "Auto Dark"
	case configPageThemeAutoLight:
		return "Auto Light"
	case configPageSessions:
		return "Sessions"
	default:
		return "Settings"
	}
}

func (a *App) configBreadcrumb(v *configPaneView) string {
	sep := " › "
	if a.ascii {
		sep = " > "
	}
	if v.globalSearch {
		return "Settings" + sep + "Global Search"
	}
	parts := make([]string, 0, len(v.stack))
	for _, f := range v.stack {
		parts = append(parts, f.title())
	}
	return strings.Join(parts, sep)
}

// buildConfigItems dispatches to the declarative registry, shared pickers,
// collection pages, or hooks page for the active navigation frame.
func (a *App) buildConfigItems(v *configPaneView, paneID int) []configItem {
	cur := v.current()
	ag := a.activeAgent()

	switch cur.kind {
	case configPageRoot:
		return a.buildRootConfigItems(v, ag)
	case configPageGeneral:
		return a.buildGeneralConfigItems(v)
	case configPageActivityIcons:
		return a.buildActivityIconsConfigItems()
	case configPageExtraPaths:
		return a.buildExtraPathsConfigItems(v)
	case configPageTools:
		return a.buildToolsConfigItems(v)
	case configPageTrustedFolders:
		return a.buildTrustedFoldersConfigItems(v)
	case configPageDisplay:
		return a.buildDisplayConfigItems(v)
	case configPageMode:
		choices, _ := a.buildModeChoices(ag, true)
		return choicesToConfigItems(choices, "Mode")
	case configPageEffort:
		choices, _ := a.buildEffortChoices(ag)
		return choicesToConfigItems(choices, "Effort")
	case configPageThinking:
		choices, _ := a.buildThinkingDisplayChoices(ag)
		return choicesToConfigItems(choices, "Display")
	case configPageAddModel:
		return a.buildAddModelConfigItems(v, paneID, cur.providerID, ag)
	case configPageModelDetail:
		return a.buildModelDetailConfigItems(v, cur.providerID, cur.modelID, ag)
	case configPageEndpoints:
		return a.buildEndpointsConfigItems(v)
	case configPageNewProvider:
		return a.buildNewProviderConfigItems(v)
	case configPageProviderDetail:
		return a.buildProviderDetailConfigItems(v, cur.providerID)
	case configPageProviderHeaders:
		return a.buildProviderHeadersConfigItems(v, cur.providerID)
	case configPageSafety:
		return a.buildSafetyConfigItems(v)
	case configPageHooks:
		return a.buildHooksConfigItems(v)
	case configPageMCP:
		return a.buildMCPConfigItems(v)
	case configPageMCPEnv:
		return a.buildMCPEnvConfigItems(v, cur.mcpID)
	case configPageMCPHeaders:
		return a.buildMCPHeadersConfigItems(v, cur.mcpID)
	case configPageSkills:
		return a.buildSkillsConfigItems(v)
	case configPageTheme:
		return a.buildThemeConfigItems(v)
	case configPageThemeOverrides:
		return a.buildThemeOverridesConfigItems(v)
	case configPageThemeAutoDark:
		return a.buildThemeAutoPairConfigItems(v, false)
	case configPageThemeAutoLight:
		return a.buildThemeAutoPairConfigItems(v, true)
	case configPageSessions:
		if v.sessionsLoading && !v.sessionsDone {
			return []configItem{{label: spinnerGlyph(a.animFrame, a.ascii) + " Loading saved sessions" + a.ellipsis(), detail: "Reading workspace session history"}}
		}
		if v.sessionsErr != "" {
			return []configItem{{label: "Failed to list sessions", detail: v.sessionsErr, badge: "Error", badgeStyle: "warning"}}
		}
		if len(v.sessions) == 0 {
			return []configItem{{label: "No saved sessions in this workspace", detail: "Start a chat to save history", badge: "Empty", badgeStyle: "muted"}}
		}
		return choicesToConfigItems(a.buildSessionChoices(ag, v.sessions), "Sessions")
	}
	return nil
}

func choicesToConfigItems(choices []pickerChoice, category string) []configItem {
	items := make([]configItem, 0, len(choices))
	for _, c := range choices {
		items = append(items, c.toConfigItem(category))
	}
	return items
}

func (a *App) fetchConfigPaneModels(paneID int, targetProvider string) {
	v := a.configView(paneID)
	v.remoteSeq++
	seq := v.remoteSeq
	v.remotePID = targetProvider
	v.remoteLoading = true
	a.fetchProviderModelsAsync(targetProvider, func(pid string, remote []llm.RemoteModel, err error) {
		if v.remoteSeq != seq {
			return
		}
		v.remoteLoading = false
		if err != nil || len(remote) == 0 {
			return
		}
		v.remotePID = pid
		v.remoteModels = remote
	})
}

func filterConfigItems(items []configItem, q string, modifiedOnly bool, prefixCategory bool) []configItem {
	q = strings.ToLower(strings.TrimSpace(q))
	tokens := strings.Fields(q)
	out := make([]configItem, 0, len(items))
	for _, it := range items {
		if modifiedOnly && !it.modified && it.sourceTag == "" {
			continue
		}
		if len(tokens) > 0 && it.id != "addModel.save" {
			hay := strings.ToLower(it.category + " " + it.id + " " + it.label + " " + it.detail + " " + it.badge + " " + it.keywords)
			matched := true
			for _, tok := range tokens {
				if !strings.Contains(hay, tok) {
					matched = false
					break
				}
			}
			if !matched {
				continue
			}
		}
		if prefixCategory && it.category != "" && !strings.HasPrefix(it.label, "[") {
			it.label = "[" + it.category + "] " + it.label
		}
		out = append(out, it)
	}
	return out
}

func (a *App) visibleConfigItems(v *configPaneView, paneID int) []configItem {
	cur := v.current()
	useGlobal := v.globalSearch || (cur.kind == configPageRoot && strings.TrimSpace(cur.filter) != "") || (cur.kind == configPageRoot && v.modifiedOnly)
	if useGlobal {
		all := a.cachedSearchableSettings(v, paneID)
		return filterConfigItems(all, cur.filter, v.modifiedOnly, true)
	}
	all := a.buildConfigItems(v, paneID)
	return filterConfigItems(all, cur.filter, v.modifiedOnly, false)
}

func (a *App) drawConfigPane(ws *core.Workspace, p *core.Pane, r core.Rect, focused bool) {
	v := a.configView(p.ID)
	cur := v.current()

	title := "⚙ Settings"
	if a.ascii {
		title = "* Settings"
	}
	canClose := a.mgr.CanClosePane(p.ID)
	badge := "Esc close"
	if v.edit != nil || cur.filtering || cur.filter != "" || v.globalSearch || v.modifiedOnly || len(v.stack) > 1 {
		badge = "Esc back"
	} else if !canClose {
		badge = ""
	}
	inner := a.drawWorkbenchPaneFrame(r, title, badge, a.styles.Muted, focused, true, p.ID)
	if inner.W < 8 || inner.H < 4 {
		return
	}

	// 1. Breadcrumb + Back button + [Modified: N] toggle pill
	hdrR := core.Rect{X: inner.X, Y: inner.Y, W: inner.W, H: 1}
	a.fill(hdrR, a.styles.Surface)
	hx := inner.X + 1
	if len(v.stack) > 1 || v.globalSearch {
		backLbl := " ← Back "
		if a.ascii {
			backLbl = " <- Back "
		}
		bw := a.drawPill(hx, inner.Y, backLbl, a.styles.Raised.Foreground(a.palette.Accent).Bold(true))
		a.registerClick(core.Rect{X: hx, Y: inner.Y, W: bw, H: 1}, func() {
			a.focusPane(p.ID)
			a.SyncFocusWithActivePane()
			if v.globalSearch {
				v.globalSearch = false
				cur.filter = ""
				cur.filtering = false
				return
			}
			a.popConfigPage(v)
		})
		hx += bw + 1
	}

	// Reuse cached Modified:N count and searchable items so routine navigation,
	// theme live preview, and spinner ticks never rebuild all 14 categories or
	// run disk stats on every frame.
	useGlobal := v.globalSearch || (cur.kind == configPageRoot && strings.TrimSpace(cur.filter) != "") || (cur.kind == configPageRoot && v.modifiedOnly)
	var allSearchable []configItem
	var modCount int
	if useGlobal {
		allSearchable = a.cachedSearchableSettings(v, p.ID)
		modCount = a.cachedModifiedCount(v, p.ID)
	} else {
		modCount = a.cachedModifiedCount(v, p.ID)
	}
	modLbl := fmt.Sprintf(" Modified:%d ", modCount)
	modW := displayWidth(modLbl)
	modSt := a.styles.Surface.Foreground(a.palette.Muted)
	if v.modifiedOnly {
		modSt = a.styles.AccentPill
	}
	rightEdge := inner.X + inner.W - 1
	if rightEdge-modW > hx+6 {
		mx := rightEdge - modW
		a.drawPill(mx, inner.Y, modLbl, modSt)
		a.registerClick(core.Rect{X: mx, Y: inner.Y, W: modW, H: 1}, func() {
			a.focusPane(p.ID)
			a.SyncFocusWithActivePane()
			v.modifiedOnly = !v.modifiedOnly
			cur.selected = 0
			cur.scroll = 0
		})
		rightEdge = mx - 1
	}
	crumb := a.configBreadcrumb(v)
	availHdr := max(0, rightEdge-hx)
	a.put(hx, inner.Y, availHdr, fitLabel(crumb, availHdr), a.styles.Surface.Bold(true))

	y := inner.Y + 1
	bottomLimit := inner.Y + inner.H - 1

	// Non-destructive config watch/validation error banner
	if a.configWatchErr != "" && y < bottomLimit-2 {
		errR := core.Rect{X: inner.X, Y: y, W: inner.W, H: 1}
		errSt := a.styles.Raised.Foreground(a.palette.Danger).Bold(true)
		a.fill(errR, errSt)
		a.put(errR.X+1, errR.Y, max(0, errR.W-2), fitLabel("! Config error (active last-good): "+a.configWatchErr, max(0, errR.W-2)), errSt)
		y++
	}

	// Reserve inline editor card at bottom when active (5 rows if validation error shown, else 4)
	editH := 0
	if v.edit != nil && bottomLimit-y >= 5 {
		editH = 4
		if v.edit.errMsg != "" && bottomLimit-y >= 6 {
			editH = 5
		}
	}

	var visible []configItem
	var rawPageCount int
	if useGlobal {
		visible = filterConfigItems(allSearchable, cur.filter, v.modifiedOnly, true)
		rawPageCount = len(visible)
	} else {
		pageItems := a.buildConfigItems(v, p.ID)
		rawPageCount = len(pageItems)
		visible = filterConfigItems(pageItems, cur.filter, v.modifiedOnly, false)
	}
	availRowsNoSearch := max(1, bottomLimit-editH-y)
	autoSearch := isThemeConfigPage(cur.kind) || ((cur.kind == configPageProviderDetail || cur.kind == configPageAddModel) && rawPageCount > availRowsNoSearch)

	// Search / filter bar (supports global cross-category search from Root or Ctrl+F anywhere)
	if (cur.filtering || cur.filter != "" || v.globalSearch || autoSearch) && y < bottomLimit-editH-1 {
		fR := core.Rect{X: inner.X, Y: y, W: inner.W, H: 1}
		barSt := a.styles.Surface
		if cur.filtering {
			barSt = a.styles.Raised
		}
		a.fill(fR, barSt)
		prefix := "⌕ "
		if a.ascii {
			prefix = "/ "
		}
		pw := a.put(fR.X+1, fR.Y, max(0, fR.W-2), prefix, barSt.Foreground(a.palette.Accent))
		textX := fR.X + 1 + pw
		textAvail := max(0, fR.X+fR.W-1-textX)
		ph := "Filter settings… (/ to search)"
		if isThemeConfigPage(cur.kind) {
			ph = "Search all themes… (/ to search)"
		}
		if v.globalSearch || cur.kind == configPageRoot {
			ph = "Search all settings across categories… (/ or Ctrl+F)"
		} else if cur.kind == configPageProviderDetail || cur.kind == configPageAddModel {
			ph = "Search models… (/ to search)"
		}
		if cur.filtering {
			if cur.kind == configPageProviderDetail || cur.kind == configPageAddModel {
				ph = "Search models…"
			} else if v.globalSearch || cur.kind == configPageRoot {
				ph = "Global search…"
			} else {
				ph = "Filter…"
			}
		}
		cur.filterInput.SyncFrom(cur.filter)
		cx := cur.filterInput.Render(
			a,
			textX, fR.Y, textAvail,
			barSt.Foreground(a.palette.FG),
			barSt.Foreground(a.palette.Muted),
			ph,
			false,
		)
		a.registerClick(fR, func() {
			a.focusPane(p.ID)
			a.SyncFocusWithActivePane()
			v.edit = nil
			cur.filtering = true
		})
		if focused && cur.filtering && v.edit == nil && a.screen != nil && a.modal == nil {
			a.screen.ShowCursor(cx, fR.Y)
		}
		y++
	}

	listBottom := bottomLimit - editH
	listH := max(1, listBottom-y)

	if cur.selected >= len(visible) {
		cur.selected = max(0, len(visible)-1)
	}
	if cur.selected < 0 {
		cur.selected = 0
	}
	if cur.selected < cur.scroll {
		cur.scroll = cur.selected
	}
	if cur.selected >= cur.scroll+listH {
		cur.scroll = cur.selected - listH + 1
	}
	maxScroll := max(0, len(visible)-listH)
	if cur.scroll > maxScroll {
		cur.scroll = maxScroll
	}

	hasSB := len(visible) > listH && inner.W > 12
	contentW := inner.W
	if hasSB {
		contentW--
	}
	v.listRect = core.Rect{X: inner.X, Y: y, W: contentW, H: listH}
	v.firstRow = cur.scroll

	if len(visible) == 0 {
		emptyMsg := "No matching settings"
		if v.modifiedOnly {
			emptyMsg = "No modified settings (press m to show all)"
		}
		a.put(inner.X+2, y, max(0, contentW-3), emptyMsg, a.styles.Muted)
	} else {
		rows := visible[cur.scroll:min(len(visible), cur.scroll+listH)]
		a.drawSettingsTable(v, rows, cur.selected-cur.scroll)
		for row, it := range rows {
			idx := cur.scroll + row
			rowY := y + row
			clickIdx := idx
			clickAction := it.action
			a.registerClick(core.Rect{X: inner.X, Y: rowY, W: contentW, H: 1}, func() {
				a.focusPane(p.ID)
				a.SyncFocusWithActivePane()
				cur.selected = clickIdx
				if clickAction != nil {
					clickAction()
				}
			})
		}
	}

	if hasSB {
		a.drawScrollbar(inner.X+inner.W-1, y, listH, len(visible), cur.scroll, listH)
	}

	// 3. Upgraded inline editor card (cursor movement + horizontal scroll + validation error bar)
	if editH > 0 && v.edit != nil {
		eR := core.Rect{X: inner.X, Y: listBottom, W: inner.W, H: editH}
		a.fill(eR, a.styles.Surface)
		a.put(eR.X+1, eR.Y, max(0, eR.W-2), fitLabel("✎ "+v.edit.title, max(0, eR.W-2)), a.styles.Surface.Foreground(a.palette.Accent).Bold(true))

		inR := core.Rect{X: eR.X + 1, Y: eR.Y + 1, W: max(4, eR.W-2), H: 1}
		a.fill(inR, a.styles.Raised)
		fieldW := max(1, inR.W-2)

		v.edit.input.SyncFrom(v.edit.value)
		cx := v.edit.input.Render(
			a,
			inR.X+1, inR.Y, fieldW,
			a.styles.Raised.Foreground(a.palette.FG),
			a.styles.Raised.Foreground(a.palette.Muted),
			v.edit.placeholder,
			v.edit.secret,
		)
		if focused && a.screen != nil && a.modal == nil {
			a.screen.ShowCursor(cx, inR.Y)
		}

		nextY := eR.Y + 2
		if v.edit.errMsg != "" && editH >= 5 {
			a.put(eR.X+1, nextY, max(0, eR.W-2), fitLabel("! "+v.edit.errMsg, max(0, eR.W-2)), a.styles.Surface.Foreground(a.palette.Danger).Bold(true))
			nextY++
		}
		a.put(eR.X+1, nextY, max(0, eR.W-2), fitLabel("Enter save · ←/→/Home/End move · Ctrl+U clear · Esc cancel", max(0, eR.W-2)), a.styles.Surface.Foreground(a.palette.Muted))
	}

	// 4. Footer hint bar
	hintY := inner.Y + inner.H - 1
	a.fill(core.Rect{X: inner.X, Y: hintY, W: inner.W, H: 1}, a.styles.Surface)
	hint := "↑/↓ nav · Enter edit · r reset · m modified · / search · Ctrl+F global · Esc back"
	if v.edit != nil {
		hint = "Editing value · Enter save · Esc cancel"
	} else if cur.filtering {
		hint = "Type to filter · Enter done · Esc clear"
	} else if len(v.stack) == 1 && !v.globalSearch {
		hint = "↑/↓ nav · Enter open · / global search · m modified · Esc close"
	} else if cur.kind == configPageAddModel {
		hint = "↑/↓ nav · Enter select · Save Selected to add · f fetch /models · / filter · Esc done"

	}
	a.put(inner.X+1, hintY, max(0, inner.W-2), fitLabel(hint, max(0, inner.W-2)), a.styles.Surface.Foreground(a.palette.Muted))
}

// sliceDisplayColumns slices grapheme clusters starting at or just after
// startCol (never splitting a wide CJK or emoji grapheme in half) and returns
// both the visible text and the actual starting display column so cursor
// positioning stays exact.
func sliceDisplayColumns(clusters []string, startCol, maxCols int) (string, int) {
	if maxCols <= 0 || len(clusters) == 0 {
		return "", 0
	}
	var out strings.Builder
	col := 0
	actualStart := -1
	written := 0
	for _, cl := range clusters {
		w := displayWidth(cl)
		if col < startCol {
			col += w
			continue
		}
		if actualStart < 0 {
			actualStart = col
		}
		if written+w > maxCols {
			break
		}
		out.WriteString(cl)
		written += w
		col += w
	}
	if actualStart < 0 {
		actualStart = col
	}
	return out.String(), actualStart
}

func isGraphemeSpace(g string) bool {
	for _, r := range g {
		if !unicode.IsSpace(r) {
			return false
		}
	}
	return g != ""
}

func (a *App) handleConfigKey(ev *tcell.EventKey, name string) {
	vs := a.currentView()
	ws := vs.WS
	if ws == nil {
		return
	}
	p := vs.ActivePane
	if p == nil || p.Kind != core.PaneConfig {
		return
	}
	v := a.configView(p.ID)
	cur := v.current()

	// 1. Inline editor active — full grapheme-safe cursor navigation & mid-string editing via TextInput
	if v.edit != nil {
		switch name {
		case "escape":
			v.edit = nil
		case "enter":
			ed := v.edit
			ed.errMsg = ""
			if ed.onSubmit == nil || ed.onSubmit(ed.value) {
				v.edit = nil
			}
		default:
			v.edit.input.SyncFrom(v.edit.value)
			if handled, changed := v.edit.input.HandleKey(ev, name); handled {
				if changed {
					v.edit.value = v.edit.input.Value()
					v.edit.errMsg = ""
				}
				v.edit.cursor = v.edit.input.Cursor()
			}
		}
		return
	}

	// 2. Search / filter input active
	if cur.filtering {
		switch name {
		case "escape":
			cur.filter = ""
			cur.filterInput.Clear()
			cur.filtering = false
			v.globalSearch = false
			cur.selected = 0
			cur.scroll = 0
			a.syncConfigHighlight(v, p.ID)
			return
		case "enter":
			cur.filtering = false
			a.syncConfigHighlight(v, p.ID)
			return
		case "up", "ctrl+p":
			if cur.selected > 0 {
				cur.selected--
				a.syncConfigHighlight(v, p.ID)
			}
			return
		case "down", "ctrl+n":
			visible := a.visibleConfigItems(v, p.ID)
			if cur.selected+1 < len(visible) {
				cur.selected++
				a.syncConfigHighlight(v, p.ID)
			}
			return
		case "backspace":
			cur.filterInput.SyncFrom(cur.filter)
			if cur.filterInput.Empty() {
				cur.filtering = false
			} else if cur.filterInput.Backspace() {
				cur.filter = cur.filterInput.Value()
				cur.selected = 0
				cur.scroll = 0
				a.syncConfigHighlight(v, p.ID)
			}
			return
		default:
			cur.filterInput.SyncFrom(cur.filter)
			if handled, changed := cur.filterInput.HandleKey(ev, name); handled && changed {
				cur.filter = cur.filterInput.Value()
				cur.selected = 0
				cur.scroll = 0
				a.syncConfigHighlight(v, p.ID)
			}
			return
		}
	}

	// 3. Normal Settings list navigation
	visible := a.visibleConfigItems(v, p.ID)
	if cur.selected >= len(visible) {
		cur.selected = max(0, len(visible)-1)
	}
	if cur.selected < 0 {
		cur.selected = 0
	}

	switch name {
	case "ctrl+f":
		v.globalSearch = true
		cur.filtering = true
		cur.selected = 0
		cur.scroll = 0
	case "escape":
		if cur.filter != "" || v.globalSearch {
			cur.filter = ""
			cur.filterInput.Clear()
			v.globalSearch = false
			cur.selected = 0
			cur.scroll = 0
			a.syncConfigHighlight(v, p.ID)
			return
		}
		if v.modifiedOnly {
			v.modifiedOnly = false
			cur.selected = 0
			cur.scroll = 0
			a.syncConfigHighlight(v, p.ID)
			return
		}
		if a.popConfigPage(v) {
			return
		}
		if a.mgr.CanClosePane(p.ID) {
			a.closePane(p.ID)
		}
	case "backspace", "left", "h":
		if v.globalSearch {
			v.globalSearch = false
			cur.filter = ""
			cur.filterInput.Clear()
			a.syncConfigHighlight(v, p.ID)
			return
		}
		a.popConfigPage(v)
	case "up", "k":
		if cur.selected > 0 {
			cur.selected--
			a.syncConfigHighlightWithVisible(v, visible)
		}
	case "down", "j", "ctrl+n":
		if cur.selected+1 < len(visible) {
			cur.selected++
			a.syncConfigHighlightWithVisible(v, visible)
		}
	case "pageup", "pgup":
		cur.selected = max(0, cur.selected-8)
		a.syncConfigHighlightWithVisible(v, visible)
	case "pagedown", "pgdn":
		if len(visible) > 0 {
			cur.selected = min(len(visible)-1, cur.selected+8)
			a.syncConfigHighlightWithVisible(v, visible)
		}
	case "home":
		cur.selected = 0
		cur.scroll = 0
		a.syncConfigHighlightWithVisible(v, visible)
	case "g":
		if ev.Str() == "G" {
			if len(visible) > 0 {
				cur.selected = len(visible) - 1
			}
		} else {
			cur.selected = 0
			cur.scroll = 0
		}
		a.syncConfigHighlightWithVisible(v, visible)
	case "shift+g", "end":
		if len(visible) > 0 {
			cur.selected = len(visible) - 1
			a.syncConfigHighlightWithVisible(v, visible)
		}
	case "enter", "right", "l", " ":
		if len(visible) > 0 && visible[cur.selected].action != nil {
			visible[cur.selected].action()
		}
	case "e":
		if len(visible) > 0 && visible[cur.selected].editAction != nil {
			visible[cur.selected].editAction()
		}
	case "d":
		if len(visible) > 0 && visible[cur.selected].deleteAction != nil {
			visible[cur.selected].deleteAction()
		}
	case "a":
		if len(visible) > 0 && visible[cur.selected].activateAction != nil {
			visible[cur.selected].activateAction()
		}
	case "f":
		if cur.kind == configPageAddModel && cur.providerID != "" {
			a.fetchConfigPaneModels(p.ID, cur.providerID)
		}
	case "/":
		cur.filtering = true
	case "m":
		v.modifiedOnly = !v.modifiedOnly
		cur.selected = 0
		cur.scroll = 0
		a.syncConfigHighlight(v, p.ID)
	case "r":
		if len(visible) > 0 {
			if visible[cur.selected].reset != nil {
				visible[cur.selected].reset()
			} else {
				a.Toast("This entry cannot be reset individually")
			}
		}
	}
}

func isThemeConfigPage(k configPageKind) bool {
	return k == configPageTheme || k == configPageThemeAutoDark || k == configPageThemeAutoLight
}

// Keep the full catalog for legacy Auto targets, even when filtering the picker.
func (a *App) configThemePresets(v *configPaneView, active string) (all, visible []config.ThemePreset) {
	if v.themePresets == nil {
		v.themePresets = config.AllThemePresets(a.cfg.FilePath)
		v.themeChoices = selectableThemes(v.themePresets, active)
	}
	return v.themePresets, v.themeChoices
}

func (a *App) enterThemeConfigPage(v *configPaneView, kind configPageKind, selectedName string) {
	v.themePreviewActive = true
	v.themePresets = nil
	v.push(configPageFrame{kind: kind})
	_, visible := a.configThemePresets(v, selectedName)
	idx := 0
	for _, pr := range visible {
		if kind != configPageTheme && strings.EqualFold(pr.Theme.Name, "auto") {
			continue
		}
		if strings.EqualFold(pr.Theme.Name, selectedName) {
			v.current().selected = idx
			break
		}
		idx++
	}
}

func (a *App) popConfigPage(v *configPaneView) bool {
	if v == nil {
		return false
	}
	wasTheme := isThemeConfigPage(v.current().kind)
	if !v.pop() {
		return false
	}
	if wasTheme {
		v.themePresets = nil
	}
	if wasTheme && v.themePreviewActive {
		a.restoreThemePreview()
		if !isThemeConfigPage(v.current().kind) {
			v.themePreviewActive = false
		}
	}
	return true
}

func (a *App) cancelConfigPaneThemePreview(paneID int) {
	if v, ok := a.configViews[paneID]; ok && v != nil && v.themePreviewActive {
		v.themePreviewActive = false
		v.themePresets = nil
		a.restoreThemePreview()
	}
}

func (a *App) configCacheKey(v *configPaneView) string {
	wsRoot := a.activeWorkspaceRoot()
	var agKey string
	if ag := a.activeAgent(); ag != nil {
		snap := ag.Snapshot()
		var mcpSig strings.Builder
		for _, st := range ag.MCPStatus() {
			mcpSig.WriteString(st.ID)
			mcpSig.WriteByte(':')
			mcpSig.WriteString(string(st.State))
			mcpSig.WriteByte(',')
		}
		agKey = snap.ProviderID + "/" + snap.Model + "/" + snap.Mode + "/" + snap.ReasoningEffort + "/" + snap.ThinkingDisplay + "/" + mcpSig.String()
	}
	return fmt.Sprintf("%d|%s|%s|%t|%d|%t|%d|%t|%t|%t|%t|%s|%d|%t|%s|%s",
		a.cfgRevision,
		a.cfg.Theme.Name,
		wsRoot,
		a.ascii,
		v.harnessesSeq,
		v.harnessesDone,
		v.skillsSeq,
		v.skillsDone,
		v.wsMCPDone,
		v.secPermDone,
		v.hookProjectScope,
		v.remotePID,
		len(v.remoteModels),
		v.remoteLoading,
		agKey,
		a.cfg.Theme.Background,
	)
}

func (a *App) cachedSearchableSettings(v *configPaneView, paneID int) []configItem {
	if v == nil {
		return a.allSearchableSettings(v, paneID)
	}
	key := a.configCacheKey(v)
	if v.searchableKey == key && v.searchableCache != nil {
		return v.searchableCache
	}
	items := a.allSearchableSettings(v, paneID)
	// Recompute key after building because allSearchableSettings lazily
	// populates cached flags (wsMCPDone, secPermDone) on first draw.
	key = a.configCacheKey(v)
	v.searchableCache = items
	v.searchableKey = key
	v.modifiedCount = len(filterConfigItems(items, "", true, true))
	v.modCountKey = key
	return items
}

func (a *App) cachedModifiedCount(v *configPaneView, paneID int) int {
	if v == nil {
		return len(filterConfigItems(a.allSearchableSettings(v, paneID), "", true, true))
	}
	key := a.configCacheKey(v)
	if v.modCountKey == key {
		return v.modifiedCount
	}
	_ = a.cachedSearchableSettings(v, paneID)
	return v.modifiedCount
}

func (a *App) syncConfigHighlight(v *configPaneView, paneID int) {
	if v == nil {
		return
	}
	cur := v.current()
	if !isThemeConfigPage(cur.kind) {
		return
	}
	a.syncConfigHighlightWithVisible(v, a.visibleConfigItems(v, paneID))
}

func (a *App) syncConfigHighlightWithVisible(v *configPaneView, visible []configItem) {
	if v == nil {
		return
	}
	cur := v.current()
	if !isThemeConfigPage(cur.kind) {
		return
	}
	if len(visible) == 0 {
		if v.themePreviewActive {
			v.themePreviewActive = false
			a.restoreThemePreview()
		}
		return
	}
	if cur.selected < 0 {
		cur.selected = 0
	}
	if cur.selected >= len(visible) {
		cur.selected = len(visible) - 1
	}
	if visible[cur.selected].onHighlight != nil {
		visible[cur.selected].onHighlight()
	}
}
