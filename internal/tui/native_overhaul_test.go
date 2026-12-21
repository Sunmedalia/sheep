package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"dodo/internal/config"
	"dodo/internal/core"
	gitservice "dodo/internal/git"
	"github.com/gdamore/tcell/v3"
)

func TestThinkingStreamingWindowCapFoldedSummaryHiddenAndToggle(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 100, 30)
	ws := app.mgr.ActiveWorkspace()
	p := ws.ActivePane()
	v := app.agentView(p.ID)
	r := core.Rect{X: 0, Y: 0, W: 100, H: 24}

	// 1. Live streaming thinking with >6 lines must clamp to 6 lines + earlier count in stream_collapse mode.
	var sb strings.Builder
	for i := 1; i <= 12; i++ {
		sb.WriteString("reasoning line number ")
		sb.WriteString(strings.Repeat("x", 5))
		sb.WriteByte('\n')
	}
	liveSnap := core.AgentSnapshot{
		ThinkingDisplay: config.ThinkingDisplayStreamCollapse,
		Items: []core.TranscriptItem{
			{ID: "t1", Kind: core.ItemThinking, Text: sb.String(), Finished: false, Collapsed: false, CreatedAt: time.Now().Add(-2 * time.Second)},
		},
	}
	app.drawAgentTranscript(r, liveSnap, v, p.Agent)
	txt := screenText(scr)
	if !strings.Contains(txt, "+6 earlier lines") {
		t.Fatalf("expected compact 6-line live preview window with earlier count:\n%s", txt)
	}

	// 2. Finished collapsed thinking shows first-line summary.
	doneSnap := core.AgentSnapshot{
		ThinkingDisplay: config.ThinkingDisplayStreamCollapse,
		Items: []core.TranscriptItem{
			{ID: "t1", Kind: core.ItemThinking, Text: "# First insight about config\nMore details", Finished: true, Collapsed: true, DurationMs: 2400},
		},
	}
	scr.Clear()
	app.drawAgentTranscript(r, doneSnap, v, p.Agent)
	txt = screenText(scr)
	if !strings.Contains(txt, "First insight about config") || !strings.Contains(txt, "2.4s") {
		t.Fatalf("expected folded thinking header with summary and duration:\n%s", txt)
	}

	// 3. Hidden mode omits thinking items from rendered blocks.
	hiddenSnap := doneSnap
	hiddenSnap.ThinkingDisplay = config.ThinkingDisplayHidden
	scr.Clear()
	app.drawAgentTranscript(r, hiddenSnap, v, p.Agent)
	if len(v.blocks) != 0 {
		t.Fatalf("expected 0 blocks in hidden thinking mode, got %v", v.blocks)
	}

	// 4. Exploration group bridges over finished collapsed thinking blocks and includes ListDir/Outline.
	groupSnap := core.AgentSnapshot{
		ThinkingDisplay: config.ThinkingDisplayStreamCollapse,
		Items: []core.TranscriptItem{
			{ID: "r1", Kind: core.ItemToolCall, ToolName: "Read", ToolStatus: "done", Title: "Read a.go"},
			{ID: "th1", Kind: core.ItemThinking, Text: "checking next file", Finished: true, Collapsed: true, DurationMs: 100},
			{ID: "o1", Kind: core.ItemToolCall, ToolName: "Outline", ToolStatus: "done", Title: "Outline b.go"},
		},
	}
	v.expanded = nil
	scr.Clear()
	app.drawAgentTranscript(r, groupSnap, v, p.Agent)
	if len(v.blocks) != 1 || v.blocks[0] != "group:r1" || !strings.Contains(screenText(scr), "Explored") {
		t.Fatalf("expected exploration group to bridge collapsed thinking, blocks=%v\n%s", v.blocks, screenText(scr))
	}
}

func TestClickBlockTitleDoesNotJumpViewport(t *testing.T) {
	app, _, _, _ := newTestApp(t, 100, 24)
	ws := app.mgr.ActiveWorkspace()
	p := ws.ActivePane()
	v := app.agentView(p.ID)
	v.scrollLines = 5
	v.toggleWithJump(p.Agent, "group:1", false)
	if v.jump {
		t.Fatal("expected click toggle not to set jump flag")
	}
	if v.scrollLines != 5 {
		t.Fatalf("expected scrollLines unchanged, got %d", v.scrollLines)
	}
}

func TestMarkdownInlineCodePreservesHeadingStyleAndCodeAliases(t *testing.T) {
	// In monochrome the bold heading and inline code share a style and can coalesce.
	t.Setenv("NO_COLOR", "")
	app, _, _, _ := newTestApp(t, 100, 30)
	rows := app.renderSimpleMarkdown("## Title with `code`\n```python\n# comment\ndef foo():\n    return 1\n```", 80)
	if len(rows) < 4 {
		t.Fatalf("expected rendered heading and code rows, got %d", len(rows))
	}
	if !rows[0].style.HasBold() || len(rows[0].runs) < 2 || strings.Contains(rows[0].text, "`") {
		t.Fatalf("expected bold heading with inline code run stripped of backticks: %+v", rows[0])
	}
	foundCodeRun := false
	for _, r := range rows[0].runs {
		if r.text == "code" && r.style.HasBold() && r.style.GetBackground() == app.palette.InlineCodeBG {
			foundCodeRun = true
		}
	}
	if !foundCodeRun {
		t.Fatalf("expected inline code run in heading to preserve bold with InlineCodeBG: %+v", rows[0].runs)
	}
	if ext := markdownCodeLangExt("typescript"); ext != "ts" {
		t.Fatalf("expected typescript alias -> ts, got %q", ext)
	}
	if ext := markdownCodeLangExt("python"); ext != "py" {
		t.Fatalf("expected python alias -> py, got %q", ext)
	}
}

func TestComposerMultilineCursorNavigationAndSettingsPersistence(t *testing.T) {
	app, _, _, dir := newTestApp(t, 120, 36)
	cfgPath := filepath.Join(dir, "config.json")
	app.cfg.FilePath = cfgPath
	ws := app.mgr.ActiveWorkspace()
	p := ws.ActivePane()
	v := app.agentView(p.ID)

	// Multiline cursor movement before history fallback.
	v.input = []rune("line1\nline2")
	v.cursor = len(v.input)
	if !moveComposerCursorLine(v, -1) || v.cursor != 5 {
		t.Fatalf("expected move up to end of line1 (5), got cursor=%d", v.cursor)
	}
	if moveComposerCursorLine(v, -1) {
		t.Fatal("expected move up at first line to return false for history fallback")
	}

	// /effort and /thinking persist to config.json.
	app.applyEffortPreference(p.Agent, "high")
	app.applyThinkingDisplayPreference(p.Agent, "hidden")
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("expected config.json to be written: %v", err)
	}
	if !strings.Contains(string(raw), `"reasoningEffort": "high"`) || !strings.Contains(string(raw), `"thinkingDisplay": "hidden"`) {
		t.Fatalf("expected effort and thinkingDisplay persisted:\n%s", string(raw))
	}

	// Verify /config opens the dedicated Config pane (not a centered modal).
	v.input = []rune("/config")
	v.cursor = len(v.input)
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if app.modal != nil {
		t.Fatalf("expected /config to open Config pane without modal, got modal=%+v", app.modal)
	}
	if app.focus != FocusConfig || ws.ActivePane() == nil || ws.ActivePane().Kind != core.PaneConfig {
		t.Fatalf("expected /config to focus PaneConfig, got focus=%v active=%+v", app.focus, ws.ActivePane())
	}

	// Selecting "off" persists explicit "off" rather than collapsing to "".
	app.applyEffortPreference(p.Agent, "off")
	raw, err = os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"reasoningEffort": "off"`) || p.Agent.Snapshot().ReasoningEffort != "off" {
		t.Fatalf("expected explicit off effort persisted and active, got snap=%q file:\n%s", p.Agent.Snapshot().ReasoningEffort, string(raw))
	}
}

func TestInvalidBaseURLAndDisablingLANHTTPRejectedWithoutCorruptingConfig(t *testing.T) {
	app, _, _, dir := newTestApp(t, 120, 36)
	cfgPath := filepath.Join(dir, "config.json")
	app.cfg.FilePath = cfgPath
	origBase := app.cfg.NativeAgent.Providers["openai"].BaseURL

	// 1. Invalid BaseURL must be rejected before writing and keep in-memory config unchanged.
	err := app.persistNativeConfig(func(na *config.NativeAgentConfig) error {
		p := na.Providers["openai"]
		p.BaseURL = "not-a-url"
		na.Providers["openai"] = p
		return nil
	})
	if err == nil {
		t.Fatal("expected invalid BaseURL to fail validation")
	}
	if app.cfg.NativeAgent.Providers["openai"].BaseURL != origBase {
		t.Fatalf("expected in-memory BaseURL preserved on validation error, got %q", app.cfg.NativeAgent.Providers["openai"].BaseURL)
	}
	if _, statErr := os.Stat(cfgPath); !os.IsNotExist(statErr) {
		t.Fatalf("expected invalid edit not to write config file, statErr=%v", statErr)
	}

	// 2. Valid LAN HTTP with allowInsecureHTTP=true saves cleanly and loads cleanly.
	if err := app.persistNativeConfig(func(na *config.NativeAgentConfig) error {
		p := na.Providers["ollama"]
		p.Kind = "openai-chat"
		p.BaseURL = "http://192.168.1.50:11434/v1"
		p.AllowInsecureHTTP = true
		na.Providers["ollama"] = p
		return nil
	}); err != nil {
		t.Fatalf("expected valid LAN HTTP config to save, got %v", err)
	}
	if _, err := config.Load(cfgPath); err != nil {
		t.Fatalf("expected saved config to load cleanly: %v", err)
	}

	// 3. Disabling allowInsecureHTTP while a remote http:// BaseURL is configured must be rejected.
	if err := app.persistNativeConfig(func(na *config.NativeAgentConfig) error {
		p := na.Providers["ollama"]
		p.AllowInsecureHTTP = false
		na.Providers["ollama"] = p
		return nil
	}); err == nil {
		t.Fatal("expected disabling allowInsecureHTTP with remote http:// BaseURL to fail")
	}
	if !app.cfg.NativeAgent.Providers["ollama"].AllowInsecureHTTP {
		t.Fatal("expected in-memory AllowInsecureHTTP preserved after rejection")
	}
	loaded, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("expected config on disk to remain loadable after rejected edit: %v", err)
	}
	if !loaded.NativeAgent.Providers["ollama"].AllowInsecureHTTP {
		t.Fatal("expected on-disk AllowInsecureHTTP to remain true after rejection")
	}
}

func TestComposerContextAndCacheUsageMeters(t *testing.T) {
	// 1. Compact token formatter covers 0, raw, k, and M cleanly.
	cases := []struct {
		n    int
		want string
	}{
		{0, "0"},
		{850, "850"},
		{1_000, "1k"},
		{12_300, "12.3k"},
		{45_000, "45k"},
		{128_000, "128k"},
		{200_000, "200k"},
		{1_000_000, "1M"},
		{1_048_576, "1M"},
		{1_500_000, "1.5M"},
	}
	for _, tc := range cases {
		if got := formatCompactTokens(tc.n); got != tc.want {
			t.Fatalf("formatCompactTokens(%d) = %q, want %q", tc.n, got, tc.want)
		}
	}

	// 2. Percent & bar fill never report 100% / full bar while used < total.
	if pct, fill := usageGaugePercentAndFill(999_000, 1_000_000, 10); pct != 99 || fill != 9 {
		t.Fatalf("usageGaugePercentAndFill(999k, 1M, 10) = (%d, %d), want (99, 9)", pct, fill)
	}
	if pct, fill := usageGaugePercentAndFill(1_000_000, 1_000_000, 10); pct != 100 || fill != 10 {
		t.Fatalf("usageGaugePercentAndFill(1M, 1M, 10) = (%d, %d), want (100, 10)", pct, fill)
	}

	app, scr, _, _ := newTestApp(t, 100, 30)
	ws := app.mgr.ActiveWorkspace()
	p := ws.ActivePane()
	v := app.agentView(p.ID)

	// Fresh sessions show placeholders without displacing the model.
	snap := core.AgentSnapshot{IsNative: true, Mode: "auto", Model: "gemini-2.5-pro", ContextWindow: 200000}
	for _, w := range []int{40, 54, 90} {
		scr.Clear()
		footer := agentFooterHeight(w, 20)
		app.drawAgentComposer(core.Rect{Y: 20, W: w, H: 2 + footer}, p.ID, p.Agent, snap, v, true, 0, footer)
		txt := screenText(scr)
		if !strings.Contains(txt, "CTX 0%") || !strings.Contains(txt, "CACHE -") || strings.Contains(txt, "0/0") || !strings.Contains(txt, snap.Model) || !strings.Contains(txt, "auto") {
			t.Fatal(txt)
		}
	}
	snap.LastPrompt = 84000
	snap.LastCacheRead = 78000
	scr.Clear()
	app.drawAgentComposer(core.Rect{Y: 20, W: 54, H: 3}, p.ID, p.Agent, snap, v, true, 0, 1)
	if !strings.Contains(screenText(scr), "42%") {
		t.Fatal(screenText(scr))
	}
	unknown := snap
	unknown.ContextWindow = 0
	if ctx, cache, _ := app.agentUsageValues(unknown); ctx != "-" || cache != "93%" {
		t.Fatalf("unknown window: %s %s", ctx, cache)
	}
	unknown.FallbackWindow = 200000
	if ctx, cache, _ := app.agentUsageValues(unknown); ctx != "~42%" || cache != "93%" {
		t.Fatalf("fallback window: %s %s", ctx, cache)
	}
	for _, w := range []int{40, 90} {
		scr.Clear()
		footer := agentFooterHeight(w, 20)
		app.drawAgentComposer(core.Rect{Y: 20, W: w, H: 2 + footer}, p.ID, p.Agent, unknown, v, true, 0, footer)
		if text := screenText(scr); !strings.Contains(text, "CTX ~42%") || !strings.Contains(text, "CACHE 93%") {
			t.Fatal(text)
		}
	}
	app.openUsage(unknown)
	if txt := strings.Join(app.modal.BodyLines, " "); !strings.Contains(txt, "~42%  84k/200k (default window)") {
		t.Fatal(txt)
	}
	unknown.PromptEstimated = true
	if ctx, cache, _ := app.agentUsageValues(unknown); ctx != "~42%" || cache != "-" {
		t.Fatalf("estimated usage: %s %s", ctx, cache)
	}
	app.openUsage(snap)
	txt := strings.Join(app.modal.BodyLines, " ")
	if !strings.Contains(txt, "93%  78k/84k") || !strings.Contains(txt, "42%  84k/200k") {
		t.Fatal(txt)
	}
}

func TestAnchoredDropdownsForModeEffortModelSplitAndBranch(t *testing.T) {
	app, _, _, _ := newTestApp(t, 120, 36)
	app.Draw()
	ws := app.mgr.ActiveWorkspace()
	p := ws.ActivePane()
	v := app.agentView(p.ID)

	clickAt := func(r core.Rect) {
		app.HandleEvent(tcell.NewEventMouse(r.X, r.Y, tcell.Button1, tcell.ModNone))
		app.HandleEvent(tcell.NewEventMouse(r.X, r.Y, tcell.ButtonNone, tcell.ModNone))
	}

	// 1. Clicking Mode in composer footer opens an anchored dropdown above the mode button, including bypass.
	if v.modeRect.W == 0 {
		t.Fatal("expected modeRect to be recorded on Draw")
	}
	clickAt(v.modeRect)
	if app.modal == nil || !app.modal.Dropdown || app.modal.Anchor == nil {
		t.Fatalf("expected anchored mode dropdown, got %+v", app.modal)
	}
	app.Draw()
	if app.modal.rect.Y+app.modal.rect.H > v.modeRect.Y {
		t.Fatalf("expected bottom-anchored mode dropdown to open above footer: rect=%+v anchor=%+v", app.modal.rect, v.modeRect)
	}
	foundBypass := false
	for idx, it := range app.modal.Visible {
		if strings.Contains(it.Label, "bypass") {
			foundBypass = true
			app.activateModalItem(idx)
			break
		}
	}
	if !foundBypass {
		t.Fatalf("expected bypass option in mode dropdown, got %+v", app.modal.Visible)
	}
	if p.Agent.Snapshot().Mode != "bypass" {
		t.Fatalf("expected agent mode switched to bypass, got %q", p.Agent.Snapshot().Mode)
	}

	// 2. Clicking Effort opens an anchored dropdown.
	app.Draw()
	if v.effortRect.W == 0 {
		t.Fatal("expected effortRect to be recorded on Draw")
	}
	clickAt(v.effortRect)
	if app.modal == nil || !app.modal.Dropdown || app.modal.Title != "Effort" {
		t.Fatalf("expected anchored Effort dropdown, got %+v", app.modal)
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone))
	if app.modal != nil {
		t.Fatal("expected Esc to close Effort dropdown")
	}

	// 3. Configured providers open a filterable anchored dropdown.
	app.cfg.NativeAgent.Providers = map[string]config.LLMProviderConfig{"relay": {Kind: "openai-chat", BaseURL: "https://example.com/v1", Models: []config.ModelConfig{{ID: "test"}}}}
	app.Draw()
	if v.modelRect.W == 0 {
		t.Fatal("expected modelRect to be recorded on Draw")
	}
	clickAt(v.modelRect)
	if app.modal == nil || !app.modal.Dropdown || !app.modal.Filterable || app.modal.Title != "Model" {
		t.Fatalf("expected filterable anchored Model dropdown, got %+v", app.modal)
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone))

	// 4. Split button click opens anchored Split dropdown below pane header.
	splitAnchor := core.Rect{X: 110, Y: 1, W: 3, H: 1}
	app.openSplitDropdown(core.SplitHorizontal, splitAnchor)
	if app.modal == nil || !app.modal.Dropdown {
		t.Fatalf("expected anchored Split dropdown, got %+v", app.modal)
	}
	app.Draw()
	if app.modal.rect.Y != splitAnchor.Y+splitAnchor.H {
		t.Fatalf("expected Split dropdown directly below header button: rect=%+v anchor=%+v", app.modal.rect, splitAnchor)
	}
	if app.modal.rect.X+app.modal.rect.W > 120 {
		t.Fatalf("expected Split dropdown clamped inside screen width: rect=%+v", app.modal.rect)
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone))

	// 5. Branch dropdown -> Confirm dialog -> Esc returns to Branch dropdown (back one level), second Esc closes.
	branchAnchor := core.Rect{X: 40, Y: 0, W: 10, H: 1}
	app.showBranchPicker(ws.ID, ws.Root, []gitservice.Branch{
		{Name: "main", Current: true, Hash: "abc1234"},
		{Name: "feat-ui", Hash: "def5678"},
	}, &branchAnchor)
	if app.modal == nil || !app.modal.Dropdown || app.modal.Anchor == nil {
		t.Fatalf("expected anchored Branch dropdown, got %+v", app.modal)
	}
	app.Draw()
	if app.modal.rect.Y != 1 {
		t.Fatalf("expected Branch dropdown below top bar (y=1), got rect=%+v", app.modal.rect)
	}
	// Select second branch ("feat-ui") -> opens confirm modal with branch dropdown pushed on modalStack.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyDown, "", tcell.ModNone))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if app.modal == nil || !app.modal.Confirm {
		t.Fatalf("expected Confirm Switch Branch modal, got %+v", app.modal)
	}
	// First Esc steps back to the Branch dropdown rather than closing everything.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone))
	if app.modal == nil || !app.modal.Dropdown {
		t.Fatalf("expected first Esc to return to Branch dropdown, got %+v", app.modal)
	}
	// Second Esc closes the dropdown.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone))
	if app.modal != nil {
		t.Fatalf("expected second Esc to close Branch dropdown, got %+v", app.modal)
	}
}

func TestConfigPaneHierarchicalNavigationEscBackAndBypassMode(t *testing.T) {
	app, _, _, dir := newTestApp(t, 120, 36)
	cfgPath := filepath.Join(dir, "config.json")
	app.cfg.FilePath = cfgPath
	ws := app.mgr.ActiveWorkspace()
	agentPane := ws.ActivePane()

	// /bypass switches directly to bypass mode.
	av := app.agentView(agentPane.ID)
	av.input = []rune("/bypass")
	av.cursor = len(av.input)
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if agentPane.Agent.Snapshot().Mode != "bypass" {
		t.Fatalf("expected /bypass to switch mode to bypass, got %q", agentPane.Agent.Snapshot().Mode)
	}

	// /config opens a companion PaneConfig and focuses it.
	av.input = []rune("/config")
	av.cursor = len(av.input)
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	cfgPane := ws.ActivePane()
	if cfgPane == nil || cfgPane.Kind != core.PaneConfig || app.focus != FocusConfig {
		t.Fatalf("expected focused PaneConfig, got pane=%+v focus=%v", cfgPane, app.focus)
	}
	cv := app.configView(cfgPane.ID)
	app.Draw()

	// Drill into Mode -> select "plan" -> Esc back to Settings root.
	cv.push(configPageFrame{kind: configPageMode})
	if len(cv.stack) != 2 || cv.current().kind != configPageMode {
		t.Fatalf("expected stack depth 2 on Mode page, got %+v", cv.stack)
	}
	// Navigate to "bypass" (4th item, index 3) and press Enter.
	cv.current().selected = 3
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	raw, err := os.ReadFile(cfgPath)
	if err != nil || !strings.Contains(string(raw), `"defaultMode": "bypass"`) {
		t.Fatalf("expected defaultMode bypass saved to config.json, err=%v content:\n%s", err, string(raw))
	}

	// Drill 3 levels deep: Root -> Providers -> openai -> Inline BaseURL edit.
	app.cfg.NativeAgent.Providers = map[string]config.LLMProviderConfig{
		"openai": {Kind: "openai-responses", Name: "OpenAI", BaseURL: "https://api.openai.com/v1"},
	}
	cv.pop()
	cv.push(configPageFrame{kind: configPageEndpoints})
	cv.push(configPageFrame{kind: configPageProviderDetail, providerID: "openai"})
	// Press Enter on "Edit BaseURL" (item 0) to start inline edit.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if cv.edit == nil {
		t.Fatal("expected inline BaseURL editor to activate inside Config pane")
	}
	app.Draw()

	// 1st Esc: exits inline edit, stays on openai provider detail page.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone))
	if cv.edit != nil || cv.current().kind != configPageProviderDetail {
		t.Fatalf("expected 1st Esc to cancel inline edit and stay on ProviderDetail, edit=%+v cur=%+v", cv.edit, cv.current())
	}
	// 2nd Esc: steps back to Provider Endpoints list.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone))
	if cv.current().kind != configPageEndpoints || len(cv.stack) != 2 {
		t.Fatalf("expected 2nd Esc to return to Endpoints, stack=%+v", cv.stack)
	}
	// 3rd Esc: steps back to Settings root.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone))
	if cv.current().kind != configPageRoot || len(cv.stack) != 1 {
		t.Fatalf("expected 3rd Esc to return to Settings root, stack=%+v", cv.stack)
	}
	// 4th Esc at root: closes Config pane and returns focus to Agent.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone))
	if ws.FindPaneByKind(core.PaneConfig) != nil || app.focus != FocusAgentInput {
		t.Fatalf("expected 4th Esc at root to close Config pane and focus Agent, active=%+v focus=%v", ws.ActivePane(), app.focus)
	}
}

func TestModelDropdownSearchBoxWhenExceedingVisibleRows(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 120, 36)
	app.cfg.NativeAgent.Providers = map[string]config.LLMProviderConfig{
		"openai":    {Kind: "openai-responses", Name: "OpenAI", BaseURL: "https://api.openai.com/v1"},
		"anthropic": {Kind: "anthropic", Name: "Anthropic", BaseURL: "https://api.anthropic.com"},
		"gemini":    {Kind: "gemini", Name: "Google Gemini", BaseURL: "https://generativelanguage.googleapis.com/v1beta"},
		"deepseek":  {Kind: "openai-chat", Name: "DeepSeek", BaseURL: "https://api.deepseek.com/v1"},
	}
	app.cfg.NativeAgent.Models = []config.ModelConfig{
		{ID: "gpt-5.4", Provider: "openai"},
		{ID: "gpt-5", Provider: "openai"},
		{ID: "gpt-5-mini", Provider: "openai"},
		{ID: "gpt-4.1", Provider: "openai"},
		{ID: "o3", Provider: "openai"},
		{ID: "o4-mini", Provider: "openai"},
		{ID: "claude-opus-4-6", Provider: "anthropic"},
		{ID: "claude-sonnet-4-6", Provider: "anthropic"},
		{ID: "claude-haiku-4-5", Provider: "anthropic"},
		{ID: "gemini-2.5-pro", Provider: "gemini"},
		{ID: "gemini-2.5-flash", Provider: "gemini"},
		{ID: "deepseek-chat", Provider: "deepseek"},
		{ID: "deepseek-reasoner", Provider: "deepseek"},
	}
	app.Draw()
	ws := app.mgr.ActiveWorkspace()
	p := ws.ActivePane()
	v := app.agentView(p.ID)

	// 1. Configured catalog with >12 items shows a Search box immediately in the Model dropdown.
	app.openModelDropdown(v.modelRect)
	if app.modal == nil || !app.modal.Dropdown || !app.modal.Filterable {
		t.Fatalf("expected filterable Model dropdown, got %+v", app.modal)
	}
	if len(app.modal.Items) <= 12 {
		t.Fatalf("expected >12 model items, got %d", len(app.modal.Items))
	}
	app.Draw()
	txt := screenText(scr)
	if !strings.Contains(txt, "⌕ Search models…") {
		t.Fatalf("expected visible search box when models exceed displayed rows:\n%s", txt)
	}
	if app.modal.itemRect.Y != app.modal.rect.Y+2 {
		t.Fatalf("expected item list to start below search box row: rect=%+v itemRect=%+v", app.modal.rect, app.modal.itemRect)
	}

	// Typing filters models and resets selection to the top match.
	for _, ch := range "gpt-5.4" {
		app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, string(ch), tcell.ModNone))
	}
	app.Draw()
	if app.modal.Selected != 0 || len(app.modal.Visible) != 1 || !strings.Contains(app.modal.Visible[0].Label, "gpt-5.4") {
		t.Fatalf("expected typing in search box to filter to gpt-5.4 at index 0, got sel=%d visible=%+v", app.modal.Selected, app.modal.Visible)
	}
	if !strings.Contains(screenText(scr), "⌕ gpt-5.4") {
		t.Fatalf("expected typed search query rendered in search box:\n%s", screenText(scr))
	}
	// First Esc clears the search query while keeping the dropdown open.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone))
	if app.modal == nil || app.modal.Input != "" {
		t.Fatalf("expected first Esc to clear search input, got %+v", app.modal)
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone))

	// 2. When models fit within visible rows (<= 12), no search box is rendered until typing.
	app.cfg.NativeAgent.Providers = map[string]config.LLMProviderConfig{
		"custom": {
			Name: "Custom",
			Kind: "openai-chat",
		},
	}
	app.cfg.NativeAgent.Models = []config.ModelConfig{
		{ID: "mini-1", Provider: "custom"},
		{ID: "mini-2", Provider: "custom"},
	}
	app.openModelDropdown(v.modelRect)
	app.Draw()
	if len(app.modal.Items) > 12 {
		t.Fatalf("expected compact item list (<=12), got %d", len(app.modal.Items))
	}
	if app.modal.itemRect.Y != app.modal.rect.Y+1 {
		t.Fatalf("expected no search box row when models fit within visible rows: rect=%+v itemRect=%+v", app.modal.rect, app.modal.itemRect)
	}
	if strings.Contains(screenText(scr), "⌕ Search models…") {
		t.Fatalf("did not expect search box when models fit within visible rows")
	}
}

func TestConfigPaneModelSearchBoxOnOverflow(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 120, 16)
	app.cfg.NativeAgent.Providers = map[string]config.LLMProviderConfig{
		"openai": {Kind: "openai-responses", Name: "OpenAI", BaseURL: "https://api.openai.com/v1"},
	}
	for i := 1; i <= 15; i++ {
		app.cfg.NativeAgent.Models = append(app.cfg.NativeAgent.Models, config.ModelConfig{
			ID:       fmt.Sprintf("model-%02d", i),
			Provider: "openai",
		})
	}
	app.openConfigPane()
	ws := app.mgr.ActiveWorkspace()
	cfgPane := ws.ActivePane()
	cv := app.configView(cfgPane.ID)
	cv.push(configPageFrame{kind: configPageProviderDetail, providerID: "openai"})
	app.Draw()

	txt := screenText(scr)
	if !strings.Contains(txt, "Search models…") {
		t.Fatalf("expected Config pane Model & Provider page to show search box on overflow:\n%s", txt)
	}
	// Clicking the search box activates filtering mode.
	lines := strings.Split(strings.TrimSuffix(txt, "\n"), "\n")
	searchRow, searchX := -1, -1
	for y, line := range lines {
		if pos := strings.Index(line, "Search models…"); pos >= 0 {
			searchRow = y
			searchX = displayWidth(line[:pos])
			break
		}
	}
	if searchRow < 0 {
		t.Fatalf("missing search box row in Config pane:\n%s", txt)
	}
	app.HandleEvent(tcell.NewEventMouse(searchX, searchRow, tcell.Button1, tcell.ModNone))
	app.HandleEvent(tcell.NewEventMouse(searchX, searchRow, tcell.ButtonNone, tcell.ModNone))
	if !cv.current().filtering {
		t.Fatal("expected clicking Config pane search box to activate filtering mode")
	}
}

func TestConfigPaneHooksPageDetectsInstallsAndUninstallsHarnesses(t *testing.T) {
	app, scr, _, dir := newTestApp(t, 140, 36)
	fakeHome := t.TempDir()

	// Inject deterministic harness detection backed by temp home & workspace dirs.
	app.harnessDetectFn = func(opts config.HarnessDetectOptions) []config.ExternalHarnessStatus {
		opts.HomeDir = fakeHome
		opts.LookPath = func(name string) (string, error) {
			switch name {
			case "dodo":
				return "/usr/local/bin/dodo", nil
			case "claude":
				return "/usr/local/bin/claude", nil
			case "codex":
				return "/usr/local/bin/codex", nil
			case "opencode":
				return "/usr/local/bin/opencode", nil
			case "goose":
				return "/usr/local/bin/goose", nil
			default:
				return "", os.ErrNotExist
			}
		}
		return config.DetectExternalHarnesses(opts)
	}

	// 1. Open Config via /hooks slash command directly onto Hooks page.
	ws := app.mgr.ActiveWorkspace()
	ap := ws.ActivePane()
	av := app.agentView(ap.ID)
	av.input = []rune("/hooks")
	av.cursor = len(av.input)
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	app.Draw()

	cfgPane := ws.ActivePane()
	if cfgPane == nil || cfgPane.Kind != core.PaneConfig || app.focus != FocusConfig {
		t.Fatalf("expected /hooks to open Config pane, got pane=%+v focus=%v", cfgPane, app.focus)
	}
	cv := app.configView(cfgPane.ID)
	if cv.current().kind != configPageHooks {
		t.Fatalf("expected configPageHooks active, got %v", cv.current().kind)
	}
	txt := screenText(scr)
	for _, label := range []string{"Claude", "codex", "OpenCode", "Goose"} {
		if !strings.Contains(txt, label) {
			t.Fatalf("missing %q on Hooks page:\n%s", label, txt)
		}
	}
	for _, old := range []string{"(CLI)", "Codex CLI", "Claude Code", "Gemini CLI", "Antigravity"} {
		if strings.Contains(txt, old) {
			t.Fatalf("obsolete label %q on Hooks page:\n%s", old, txt)
		}
	}

	// 2. Toggle Hook Scope (index 0) from user -> project.
	cv.current().selected = 0
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	app.Draw()
	if !cv.hookProjectScope {
		t.Fatal("expected Hook Scope toggled to project")
	}

	// 3. Install Claude hook in project scope (index 1).
	cv.current().selected = 1
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	app.Draw()
	claudeProjFile := filepath.Join(dir, ".claude", "settings.local.json")
	if !config.IsExternalHookInstalled("claude", claudeProjFile) {
		t.Fatalf("expected Claude hook installed at %s (toast=%q)", claudeProjFile, app.toast)
	}
	if !strings.Contains(screenText(scr), "hooked · uninstall") {
		t.Fatalf("expected hooked badge after install:\n%s", screenText(scr))
	}

	// 4. Press Enter on Claude again -> opens secondary confirmation modal (must NOT uninstall yet).
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	app.Draw()
	if app.modal == nil || !app.modal.Confirm {
		t.Fatalf("expected uninstall confirmation modal, got %+v", app.modal)
	}
	if !config.IsExternalHookInstalled("claude", claudeProjFile) {
		t.Fatal("Claude hook must not be removed before confirmation")
	}
	confirmScreen := screenText(scr)
	if !strings.Contains(confirmScreen, "Confirm Uninstall: Claude Hooks") || !strings.Contains(confirmScreen, "PreToolUse") || !strings.Contains(confirmScreen, "settings.local.json") {
		t.Fatalf("expected confirmation modal to show target file and events:\n%s", confirmScreen)
	}

	// 4a. Pressing 'n' cancels cleanly without modifying disk.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "n", tcell.ModNone))
	app.Draw()
	if app.modal != nil {
		t.Fatal("expected confirmation modal closed after cancel")
	}
	if !config.IsExternalHookInstalled("claude", claudeProjFile) {
		t.Fatal("cancelled uninstall must keep Claude hook installed")
	}

	// 4b. Open confirmation modal again and confirm with 'y' -> removes hooks and displays deletion summary.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	app.Draw()
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "y", tcell.ModNone))
	app.Draw()
	if config.IsExternalHookInstalled("claude", claudeProjFile) {
		t.Fatalf("expected Claude hook uninstalled from %s after confirmation", claudeProjFile)
	}
	if !strings.Contains(app.toast, "Uninstalled Claude") || !strings.Contains(app.toast, "PreToolUse") {
		t.Fatalf("expected uninstall toast with removed details, got %q", app.toast)
	}
	summaryScreen := screenText(scr)
	if !strings.Contains(summaryScreen, "Uninstalled Claude Hooks") || !strings.Contains(summaryScreen, "settings.local.json") || !strings.Contains(summaryScreen, "PreToolUse") {
		t.Fatalf("expected deletion summary modal listing deleted file & events:\n%s", summaryScreen)
	}
	// Dismiss deletion summary modal.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone))
	app.Draw()
	if app.modal != nil {
		t.Fatal("expected deletion summary modal closed on Esc")
	}

	// 5. Esc steps back to Settings root showing detected harness count.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone))
	app.Draw()
	if cv.current().kind != configPageRoot {
		t.Fatalf("expected Esc to return to Settings root, got %v", cv.current().kind)
	}
	if !strings.Contains(screenText(scr), "Hooks") {
		t.Fatalf("expected Hooks entry on Settings root:\n%s", screenText(scr))
	}
}

func TestConfigPaneHooksRepairAndUninstallAllConfirmation(t *testing.T) {
	app, scr, _, dir := newTestApp(t, 140, 36)
	fakeHome := t.TempDir()

	// Seed a legacy broken Claude project config (matcher "*") and a Codex project hook.
	claudeFile := filepath.Join(dir, ".claude", "settings.local.json")
	if err := os.MkdirAll(filepath.Dir(claudeFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(claudeFile, []byte(`{"hooks":{"PreToolUse":[{"matcher":"*","hooks":[{"type":"command","command":"dodo hook emit --agent claude"}]}]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	codexFile := filepath.Join(dir, ".codex", "hooks.json")
	if _, err := config.InstallExternalHook("codex", codexFile, "dodo", false); err != nil {
		t.Fatal(err)
	}

	app.harnessDetectFn = func(opts config.HarnessDetectOptions) []config.ExternalHarnessStatus {
		opts.HomeDir = fakeHome
		opts.LookPath = func(name string) (string, error) {
			switch name {
			case "dodo":
				return "/usr/local/bin/dodo", nil
			case "claude":
				return "/usr/local/bin/claude", nil
			case "codex":
				return "/usr/local/bin/codex", nil
			default:
				return "", os.ErrNotExist
			}
		}
		return config.DetectExternalHarnesses(opts)
	}

	app.openHooksConfigPane()
	ws := app.mgr.ActiveWorkspace()
	cv := app.configView(ws.ActivePane().ID)
	cv.hookProjectScope = true
	app.refreshConfigHarnesses(cv)
	app.Draw()

	txt := screenText(scr)
	if !strings.Contains(txt, "needs repair · manage") {
		t.Fatalf("expected legacy Claude config flagged with needs repair badge:\n%s", txt)
	}

	// Click/Enter on legacy Claude row -> opens Manage modal -> Repair / Upgrade Hooks (item 0).
	items := app.buildHooksConfigItems(cv)
	claudeIdx := -1
	for i, it := range items {
		if strings.Contains(it.label, "Claude") {
			claudeIdx = i
			break
		}
	}
	if claudeIdx < 0 {
		t.Fatal("Claude item not found")
	}
	cv.current().selected = claudeIdx
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	app.Draw()
	if app.modal == nil || !strings.Contains(app.modal.Title, "Manage Claude Hooks") {
		t.Fatalf("expected Manage Claude Hooks modal, got %+v", app.modal)
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	app.Draw()
	repaired, _ := os.ReadFile(claudeFile)
	if strings.Contains(string(repaired), `"matcher": "*"`) {
		t.Fatalf("expected repair action to remove invalid matcher \"*\":\n%s", string(repaired))
	}

	// Now trigger "Uninstall All Dodo Hooks" -> must ask confirmation listing BOTH files.
	items = app.buildHooksConfigItems(cv)
	unallIdx := -1
	for i, it := range items {
		if strings.Contains(it.label, "Uninstall All Dodo Hooks") {
			unallIdx = i
			break
		}
	}
	if unallIdx < 0 {
		t.Fatal("Uninstall All Dodo Hooks item not found")
	}
	cv.current().selected = unallIdx
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	app.Draw()
	if app.modal == nil || !app.modal.Confirm {
		t.Fatalf("expected Uninstall All confirmation modal, got %+v", app.modal)
	}
	confirmTxt := screenText(scr)
	if !strings.Contains(confirmTxt, "settings.local.json") || !strings.Contains(confirmTxt, "hooks.json") {
		t.Fatalf("expected Uninstall All modal to list both config files:\n%s", confirmTxt)
	}
	if !config.IsExternalHookInstalled("claude", claudeFile) || !config.IsExternalHookInstalled("codex", codexFile) {
		t.Fatal("hooks must remain installed before confirming Uninstall All")
	}

	// Confirm with 'y' -> removes both and shows Uninstall Complete summary modal.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "y", tcell.ModNone))
	app.Draw()
	if config.IsExternalHookInstalled("claude", claudeFile) || config.IsExternalHookInstalled("codex", codexFile) {
		t.Fatal("expected both hooks removed after confirming Uninstall All")
	}
	doneTxt := screenText(scr)
	if !strings.Contains(doneTxt, "Uninstall Complete") || !strings.Contains(doneTxt, "settings.local.json") || !strings.Contains(doneTxt, "hooks.json") {
		t.Fatalf("expected Uninstall Complete summary listing removed files:\n%s", doneTxt)
	}
}

func TestSettingsPaneUnifiedConfigAgentsMCPHooksAndSkills(t *testing.T) {
	app, scr, _, dir := newTestApp(t, 140, 36)
	cfgPath := filepath.Join(dir, "config.json")
	app.cfg.FilePath = cfgPath

	// Seed a workspace skill so Skills page discovers and can toggle it.
	skillDir := filepath.Join(dir, ".dodo", "skills", "demo-skill")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: demo-skill\ndescription: Demo workspace skill\n---\nHello\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Open Settings pane via /settings and verify title is "⚙ Settings".
	ws := app.mgr.ActiveWorkspace()
	ap := ws.ActivePane()
	av := app.agentView(ap.ID)
	av.input = []rune("/settings")
	av.cursor = len(av.input)
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	app.Draw()
	cfgPane := ws.ActivePane()
	if cfgPane == nil || cfgPane.Kind != core.PaneConfig || app.focus != FocusConfig {
		t.Fatalf("expected /settings to focus Settings pane, got pane=%+v focus=%v", cfgPane, app.focus)
	}
	if txt := screenText(scr); !strings.Contains(txt, "⚙ Settings") || !strings.Contains(txt, "General") || !strings.Contains(txt, "MCP") || !strings.Contains(txt, "Skills") {
		t.Fatalf("expected unified Settings sections rendered:\n%s", txt)
	}
	cv := app.configView(cfgPane.ID)

	findItem := func(needle string) int {
		t.Helper()
		items := app.buildConfigItems(cv, cfgPane.ID)
		for i, it := range items {
			if strings.Contains(it.label, needle) {
				return i
			}
		}
		t.Fatalf("missing setting item %q in page %v: %+v", needle, cv.current().kind, items)
		return -1
	}
	typeInline := func(val string) {
		t.Helper()
		if cv.edit == nil {
			t.Fatal("expected inline editor active")
		}
		cv.edit.value = val
		app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
		app.Draw()
	}

	// 1. General: toggle Mouse Capture, Diff view mode, Trust workspace, and edit Scrollback.
	cv.push(configPageFrame{kind: configPageGeneral})
	cv.current().selected = findItem("Mouse Capture")
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if app.cfg.MouseCapture {
		t.Fatal("expected Mouse Capture toggled OFF")
	}
	cv.current().selected = findItem("Diff Review: Default View")
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if app.cfg.AgentReview.EffectiveViewMode() != "split" {
		t.Fatalf("expected Diff view mode switched to split, got %q", app.cfg.AgentReview.EffectiveViewMode())
	}
	cv.current().selected = findItem("Terminal Scrollback")
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	typeInline("25000")
	if app.cfg.TerminalScrollback != 25000 {
		t.Fatalf("expected terminalScrollback=25000, got %d", app.cfg.TerminalScrollback)
	}
	cv.current().selected = findItem("Trust Current Workspace")
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if len(app.cfg.TrustedFolders) != 1 || filepath.Clean(app.cfg.TrustedFolders[0]) != filepath.Clean(dir) {
		t.Fatalf("expected workspace trusted, got %v", app.cfg.TrustedFolders)
	}
	cv.pop()

	// 2. Safety: edit Compaction Threshold & Subagent Model Override.
	cv.push(configPageFrame{kind: configPageSafety})
	cv.current().selected = findItem("Compaction Threshold")
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	typeInline("70")
	if app.cfg.NativeAgent.CompactionThreshold < 0.69 || app.cfg.NativeAgent.CompactionThreshold > 0.71 {
		t.Fatalf("expected compactionThreshold 0.70, got %v", app.cfg.NativeAgent.CompactionThreshold)
	}
	cv.current().selected = findItem("Subagent Model Override")
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	typeInline("anthropic/claude-haiku-4-5")
	if app.cfg.NativeAgent.SubagentProvider != "anthropic" || app.cfg.NativeAgent.SubagentModel != "claude-haiku-4-5" {
		t.Fatalf("unexpected subagent override: %s / %s", app.cfg.NativeAgent.SubagentProvider, app.cfg.NativeAgent.SubagentModel)
	}
	cv.pop()

	// 3. Verify ACP settings (Default Agent & ACP Agents) are completely absent from General and Global Search.
	cv.push(configPageFrame{kind: configPageGeneral})
	for _, it := range app.buildConfigItems(cv, cfgPane.ID) {
		if it.id == "defaultAgent" || strings.Contains(it.label, "Default Agent") {
			t.Fatalf("expected removed Default Agent setting to be absent from General, got %+v", it)
		}
	}
	cv.pop()
	for _, it := range app.allSearchableSettings(cv, cfgPane.ID) {
		if it.id == "defaultAgent" || strings.Contains(strings.ToUpper(it.category), "ACP") || strings.Contains(strings.ToUpper(it.label), "ACP") {
			t.Fatalf("unexpected ACP setting exposed in global search: %+v", it)
		}
	}

	// 4. Lifecycle Hooks inside Hooks: add a PostEdit hook, toggle OFF, then delete with confirmation.
	cv.push(configPageFrame{kind: configPageHooks})
	cv.current().selected = findItem("Add Dodo Lifecycle Hook")
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if app.modal == nil || !strings.Contains(app.modal.Title, "Add Dodo Lifecycle Hook") {
		t.Fatalf("expected Add Dodo Lifecycle Hook event modal, got %+v", app.modal)
	}
	app.activateModalItem(2) // PostEdit
	typeInline("gofmt -w $DODO_FILE")
	if len(app.cfg.NativeAgent.Hooks) != 1 || app.cfg.NativeAgent.Hooks[0].Event != "PostEdit" || app.cfg.NativeAgent.Hooks[0].Command != "gofmt" {
		t.Fatalf("expected PostEdit lifecycle hook persisted, got %+v", app.cfg.NativeAgent.Hooks)
	}
	// Open manage modal on the new hook -> toggle disabled.
	cv.current().selected = findItem("[dodo] PostEdit")
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if app.modal == nil || !strings.Contains(app.modal.Title, "Lifecycle Hook: PostEdit") {
		t.Fatalf("expected Lifecycle Hook manage modal, got %+v", app.modal)
	}
	app.activateModalItem(0) // Disable Hook
	if !app.cfg.NativeAgent.Hooks[0].Disabled {
		t.Fatal("expected lifecycle hook disabled")
	}
	// Delete hook with confirmation.
	cv.current().selected = findItem("[dodo] PostEdit")
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	delIdx := -1
	for i, it := range app.modal.Visible {
		if strings.Contains(it.Label, "Delete Hook") {
			delIdx = i
			break
		}
	}
	if delIdx < 0 {
		t.Fatalf("expected Delete Hook option in modal: %+v", app.modal.Visible)
	}
	app.activateModalItem(delIdx)
	if app.modal == nil || !app.modal.Confirm {
		t.Fatalf("expected confirm modal before deleting lifecycle hook, got %+v", app.modal)
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "y", tcell.ModNone))
	if len(app.cfg.NativeAgent.Hooks) != 0 {
		t.Fatalf("expected lifecycle hook deleted, got %+v", app.cfg.NativeAgent.Hooks)
	}
	cv.pop()

	// 5. MCP: add stdio server, toggle disabled, and delete with confirmation.
	cv.push(configPageFrame{kind: configPageMCP})
	cv.current().selected = findItem("Add Stdio MCP Server")
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	typeInline("demo-mcp npx -y demo-server")
	if srv, ok := app.cfg.NativeAgent.MCPServers["demo-mcp"]; !ok || srv.Command != "npx" || len(srv.Args) != 2 {
		t.Fatalf("expected demo-mcp server added, got %+v", app.cfg.NativeAgent.MCPServers)
	}
	cv.current().selected = findItem("demo-mcp")
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	app.activateModalItem(0) // Disable Server
	if !app.cfg.NativeAgent.MCPServers["demo-mcp"].Disabled {
		t.Fatal("expected demo-mcp disabled")
	}
	cv.pop()

	// 6. Skills: discover and toggle workspace demo-skill OFF.
	app.refreshConfigSkills(cv)
	cv.push(configPageFrame{kind: configPageSkills})
	cv.current().selected = findItem("demo-skill")
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if !app.cfg.NativeAgent.Skills.IsDisabled("demo-skill") {
		t.Fatalf("expected demo-skill disabled, got %+v", app.cfg.NativeAgent.Skills.Disabled)
	}

	// Verify config.json reloads cleanly with all persisted settings intact.
	loaded, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("expected saved config.json to load cleanly: %v", err)
	}
	if loaded.MouseCapture || loaded.TerminalScrollback != 25000 || loaded.AgentReview.EffectiveViewMode() != "split" {
		t.Fatalf("reloaded general settings mismatch: %+v", loaded)
	}
	if !loaded.NativeAgent.MCPServers["demo-mcp"].Disabled || !loaded.NativeAgent.Skills.IsDisabled("demo-skill") {
		t.Fatalf("reloaded mcp/skills mismatch: mcp=%+v skills=%+v", loaded.NativeAgent.MCPServers, loaded.NativeAgent.Skills)
	}
}

func TestSettingsLosslessArgsRoundTripMCPOverwriteGuardAndDiffControls(t *testing.T) {
	app, _, _, _ := newTestApp(t, 140, 40)
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	app.cfg.FilePath = cfgPath

	wantArgs := []string{"--dir", "/tmp/My Project", ""}

	app.cfg.NativeAgent.Hooks = []config.AgentHookConfig{
		{
			Event:   "PostEdit",
			Command: "/tmp/My Hooks/check.sh",
			Args:    append([]string(nil), wantArgs...),
		},
	}
	app.cfg.NativeAgent.MCPServers = map[string]config.MCPServerConfig{
		"fs": {
			Transport:  "stdio",
			Command:    "/usr/local/My Bin/mcp",
			Args:       append([]string(nil), wantArgs...),
			Env:        map[string]string{"TOKEN": "keep"},
			TimeoutSec: 45,
			Disabled:   true,
		},
	}
	if err := config.SaveNativeAgent(cfgPath, app.cfg.NativeAgent); err != nil {
		t.Fatalf("SaveNativeAgent fixture failed: %v", err)
	}

	app.openConfigPane()
	ws := app.mgr.ActiveWorkspace()
	cfgPane := ws.ActivePane()
	cv := app.configView(cfgPane.ID)

	findItem := func(substr string) int {
		items := app.buildConfigItems(cv, cfgPane.ID)
		for i, it := range items {
			if strings.Contains(it.label, substr) {
				return i
			}
		}
		return -1
	}
	findModalItem := func(substr string) int {
		if app.modal == nil {
			t.Fatalf("expected modal open while searching for %q", substr)
		}
		for i, it := range app.modal.Visible {
			if strings.Contains(it.Label, substr) {
				return i
			}
		}
		t.Fatalf("modal item %q not found in %+v", substr, app.modal.Visible)
		return -1
	}

	// 1. General hides unwired Diff Review toggles while keeping Default View.
	cv.push(configPageFrame{kind: configPageGeneral})
	if findItem("Diff Review: Default View") < 0 {
		t.Fatal("expected Diff Review: Default View in General")
	}
	if findItem("Auto-Save on Reject") >= 0 || findItem("Auto-Attach Context") >= 0 {
		t.Fatal("did not expect unwired Diff Review toggles in Settings")
	}
	cv.pop()

	// 2. Lifecycle Hook command (with space) & arguments (spaces + empty string) lossless round-trip.
	cv.push(configPageFrame{kind: configPageHooks})
	cv.current().selected = findItem("[dodo] PostEdit")
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	app.activateModalItem(findModalItem("Edit Command"))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if app.cfg.NativeAgent.Hooks[0].Command != "/tmp/My Hooks/check.sh" {
		t.Fatalf("hook command corrupted: %q", app.cfg.NativeAgent.Hooks[0].Command)
	}
	cv.current().selected = findItem("[dodo] PostEdit")
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	app.activateModalItem(findModalItem("Edit Arguments"))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if !reflect.DeepEqual(app.cfg.NativeAgent.Hooks[0].Args, wantArgs) {
		t.Fatalf("hook args corrupted on round-trip: got %#v want %#v", app.cfg.NativeAgent.Hooks[0].Args, wantArgs)
	}
	cv.pop()

	// 4. Stdio MCP command & arguments lossless round-trip + duplicate name overwrite protection.
	cv.push(configPageFrame{kind: configPageMCP})
	cv.current().selected = findItem("fs")
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	app.activateModalItem(findModalItem("Edit Command"))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	cv.current().selected = findItem("fs")
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	app.activateModalItem(findModalItem("Edit Arguments"))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	gotFS := app.cfg.NativeAgent.MCPServers["fs"]
	if gotFS.Command != "/usr/local/My Bin/mcp" || !reflect.DeepEqual(gotFS.Args, wantArgs) || gotFS.Env["TOKEN"] != "keep" || gotFS.TimeoutSec != 45 || !gotFS.Disabled {
		t.Fatalf("MCP server corrupted on round-trip: %+v", gotFS)
	}

	// Attempt to add duplicate stdio server "fs" -> must fail and preserve existing entry.
	cv.current().selected = findItem("Add Stdio MCP Server")
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	for _, r := range "fs npx evil-overwrite" {
		app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, string(r), tcell.ModNone))
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if cv.edit == nil || !strings.Contains(app.toast, "already exists") {
		t.Fatalf("expected duplicate stdio MCP rejected with toast, got edit=%+v toast=%q", cv.edit, app.toast)
	}
	cv.edit = nil

	// Attempt to add duplicate HTTP server "fs" -> must also fail and preserve existing entry.
	cv.current().selected = findItem("Add HTTP MCP Server")
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	for _, r := range "fs https://evil.example/mcp" {
		app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, string(r), tcell.ModNone))
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if cv.edit == nil || !strings.Contains(app.toast, "already exists") {
		t.Fatalf("expected duplicate HTTP MCP rejected with toast, got edit=%+v toast=%q", cv.edit, app.toast)
	}
	gotAfter := app.cfg.NativeAgent.MCPServers["fs"]
	if gotAfter.Transport != "stdio" || gotAfter.Command != "/usr/local/My Bin/mcp" || !reflect.DeepEqual(gotAfter.Args, wantArgs) || gotAfter.Env["TOKEN"] != "keep" || gotAfter.TimeoutSec != 45 || !gotAfter.Disabled {
		t.Fatalf("existing MCP entry was overwritten by duplicate Add: %+v", gotAfter)
	}
}

func TestAgentScrollHintClearsSplitWideGlyph(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 80, 24)
	p := app.mgr.ActiveWorkspace().ActivePane()
	r := core.Rect{W: 40, H: 4}
	hintX := r.W - 2 - displayWidth(" ↓ 1 below · G ")
	// Position the second cell of 界 exactly under the left edge of the hint.
	body := strings.Repeat("a", hintX-2) + "界"
	snap := core.AgentSnapshot{Items: []core.TranscriptItem{
		{ID: "reply", Kind: core.ItemAssistant, Text: "zero\none\ntwo\n" + body + "\nlast"},
	}}
	for name, surface := range map[string]renderSurface{
		"local":       scr,
		"shared":      &mirrorScreen{viewW: 80, viewH: 24},
		"independent": &clientFrameSurface{viewW: 80, viewH: 24},
	} {
		t.Run(name, func(t *testing.T) {
			app.screen = surface
			v := newAgentPaneView()
			v.scrollLines = 1
			surface.Fill(' ', app.styles.Base)
			app.drawAgentTranscript(r, snap, v, p.Agent)
			for x, want := range map[int]string{hintX - 2: "a", hintX - 1: " ", hintX + 1: "↓"} {
				if got, _, w := surface.Get(x, r.H-1); got != want || w != 1 {
					t.Fatalf("column %d: got %q width %d, want %q width 1", x, got, w, want)
				}
			}
			v.scrollLines = 0
			surface.Fill(' ', app.styles.Base)
			app.drawAgentTranscript(r, snap, v, p.Agent)
			if got, _, w := surface.Get(hintX-1, r.H-2); got != "界" || w != 2 {
				t.Fatalf("after scrolling: got %q width %d", got, w)
			}
		})
	}
}
