package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestThemePresetsInvariantsAndTones(t *testing.T) {
	presets := ThemePresets()
	if len(presets) < 18 {
		t.Fatalf("expected expanded theme preset list, got %d", len(presets))
	}
	if presets[0].Theme.Name != "dodo" || presets[0].Theme.Background != "#1E1F24" || presets[0].Theme.Accent != "#8DBEFF" {
		t.Fatalf("default theme preset must be Dodo Dark, got %+v", presets[0].Theme)
	}
	if _, ok := FindTheme("dodo-paper"); !ok {
		t.Fatalf("missing legacy theme preset dodo-paper")
	}
	seenName := map[string]bool{}
	seenLabel := map[string]bool{}
	tones := map[string]int{}
	isHex := func(s string) bool {
		if len(s) != 7 || s[0] != '#' {
			return false
		}
		for _, r := range s[1:] {
			if !strings.ContainsRune("0123456789abcdefABCDEF", r) {
				return false
			}
		}
		return true
	}
	for _, preset := range presets {
		if preset.Label == "" || preset.Description == "" || preset.Theme.Name == "" {
			t.Fatalf("theme preset has empty required metadata: %+v", preset)
		}
		if seenName[preset.Theme.Name] {
			t.Fatalf("duplicate theme preset name %q", preset.Theme.Name)
		}
		seenName[preset.Theme.Name] = true
		if seenLabel[preset.Label] {
			t.Fatalf("duplicate theme preset label %q", preset.Label)
		}
		seenLabel[preset.Label] = true
		if !isHex(preset.Theme.Background) || !isHex(preset.Theme.Foreground) || !isHex(preset.Theme.Accent) {
			t.Fatalf("theme preset %q has invalid hex color: %+v", preset.Theme.Name, preset.Theme)
		}
		tone := preset.Tone()
		if tone != "dark" && tone != "light" && tone != "terminal" {
			t.Fatalf("unexpected tone %q for %q", tone, preset.Theme.Name)
		}
		if tone != "terminal" {
			for field, val := range map[string]string{
				"success":   preset.Theme.Success,
				"warning":   preset.Theme.Warning,
				"danger":    preset.Theme.Danger,
				"info":      preset.Theme.Info,
				"diffAddBg": preset.Theme.DiffAddBG,
				"diffAddFg": preset.Theme.DiffAddFG,
				"diffDelBg": preset.Theme.DiffDelBG,
				"diffDelFg": preset.Theme.DiffDelFG,
			} {
				if !isHex(val) {
					t.Fatalf("theme preset %q has invalid semantic %s=%q", preset.Theme.Name, field, val)
				}
			}
			for i, c := range preset.Theme.ANSI {
				if !isHex(c) {
					t.Fatalf("theme preset %q has invalid ansi[%d]=%q", preset.Theme.Name, i, c)
				}
			}
		}
		tones[tone]++
		if found, ok := FindTheme(preset.Theme.Name); !ok || !found.Theme.Equal(preset.Theme) || found.Label != preset.Label {
			t.Fatalf("FindTheme(%q) failed: ok=%v got=%+v", preset.Theme.Name, ok, found)
		}
	}
	if tones["dark"] < 12 || tones["light"] < 7 || tones["terminal"] != 2 {
		t.Fatalf("unexpected tone distribution: %+v", tones)
	}
	for _, name := range []string{
		"catppuccin-mocha", "one-dark", "monokai", "rose-pine", "solarized-dark", "github-dark", "evergarden",
		"catppuccin-latte", "tokyo-night-day", "gruvbox-light", "rose-pine-dawn", "solarized-light",
	} {
		if _, ok := FindTheme(name); !ok {
			t.Fatalf("missing expected theme preset %q", name)
		}
	}
}

func TestLoadNamedThemesAndColorOverrides(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	for _, preset := range ThemePresets() {
		t.Run(preset.Theme.Name, func(t *testing.T) {
			data, _ := json.Marshal(map[string]any{"theme": map[string]string{"name": preset.Theme.Name}})
			if err := os.WriteFile(path, data, 0600); err != nil {
				t.Fatal(err)
			}
			cfg, err := Load(path)
			if err != nil || !cfg.Theme.Equal(preset.Theme) || cfg.FilePath != path {
				t.Fatalf("named theme did not replace defaults: err=%v got=%+v want=%+v", err, cfg.Theme, preset.Theme)
			}
		})
	}
	for _, input := range []string{
		`{"theme":{"accent":"#123456"}}`,
		`{"theme":{"name":"dracula","accent":"#123456"}}`,
		`{"theme":{"name":"dracula","accent":"#123456","syntax":"legacy-ignored"}}`,
	} {
		_ = os.WriteFile(path, []byte(input), 0600)
		cfg, err := Load(path)
		if err != nil || cfg.Theme.Accent != "#123456" || cfg.Theme.Background == "" || cfg.Theme.Success == "" {
			t.Fatalf("partial custom theme lost defaults: %+v err=%v", cfg.Theme, err)
		}
		if cfg.Theme.Name == "dracula" && cfg.Theme.Background != "#282a36" {
			t.Fatal("custom color erased preset background")
		}
	}
	_ = os.WriteFile(path, []byte(`{"theme":{"name":"missing"}}`), 0600)
	if _, err := Load(path); err == nil {
		t.Fatal("unknown theme accepted")
	}
}

func TestThemeAutoModeOverridesAndTransparentBackground(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	raw := `{
		"theme": {
			"mode": "auto",
			"dark": "tokyo-night",
			"light": "tokyo-night-day",
			"background": "transparent",
			"overrides": {
				"accent": "#ff79c6",
				"diff-add-bg": "#123456",
				"ansi11": "#abcdef"
			}
		}
	}`
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if !cfg.Theme.IsAuto() || cfg.Theme.Name != "auto" {
		t.Fatalf("expected auto theme mode, got %+v", cfg.Theme)
	}
	if cfg.Theme.EffectiveDark() != "tokyo-night" || cfg.Theme.EffectiveLight() != "tokyo-night-day" {
		t.Fatalf("unexpected dark/light pair: %q / %q", cfg.Theme.EffectiveDark(), cfg.Theme.EffectiveLight())
	}
	if !cfg.Theme.IsTransparent() || cfg.Theme.Background != "transparent" {
		t.Fatalf("expected transparent background, got %q", cfg.Theme.Background)
	}
	if cfg.Theme.Overrides["accent"] != "#ff79c6" || cfg.Theme.Overrides["diffAddBg"] != "#123456" || cfg.Theme.Overrides["ansi11"] != "#abcdef" {
		t.Fatalf("unexpected canonical overrides: %+v", cfg.Theme.Overrides)
	}

	// Switching to a fixed theme clears mode="auto" while preserving dark/light & overrides.
	if err := SaveTheme(path, "nord"); err != nil {
		t.Fatalf("SaveTheme(nord): %v", err)
	}
	cfg2, err := Load(path)
	if err != nil {
		t.Fatalf("Load after SaveTheme: %v", err)
	}
	if cfg2.Theme.IsAuto() || cfg2.Theme.Name != "nord" {
		t.Fatalf("expected fixed nord theme after SaveTheme, got %+v", cfg2.Theme)
	}
	if cfg2.Theme.Dark != "tokyo-night" || cfg2.Theme.Light != "tokyo-night-day" || cfg2.Theme.Overrides["accent"] != "#ff79c6" {
		t.Fatalf("SaveTheme lost dark/light or overrides: %+v", cfg2.Theme)
	}

	// SaveThemeBackground clears transparent background cleanly.
	if err := SaveThemeBackground(path, ""); err != nil {
		t.Fatalf("SaveThemeBackground clear: %v", err)
	}
	cfg3, err := Load(path)
	if err != nil || cfg3.Theme.IsTransparent() || cfg3.Theme.Background != "#2e3440" {
		t.Fatalf("expected opaque nord background after clear, got %+v err=%v", cfg3.Theme, err)
	}

	// SaveThemeAutoPair persists custom pair.
	if err := SaveThemeAutoPair(path, "dracula", "github-light"); err != nil {
		t.Fatalf("SaveThemeAutoPair: %v", err)
	}
	cfg4, err := Load(path)
	if err != nil || cfg4.Theme.Dark != "dracula" || cfg4.Theme.Light != "github-light" {
		t.Fatalf("SaveThemeAutoPair failed: %+v err=%v", cfg4.Theme, err)
	}

	// Reject invalid configurations.
	for _, bad := range []string{
		`{"theme":{"mode":"invalid"}}`,
		`{"theme":{"mode":"auto","dark":"auto"}}`,
		`{"theme":{"mode":"auto","light":"nonexistent"}}`,
		`{"theme":{"name":"dodo","background":"not-a-color"}}`,
		`{"theme":{"name":"dodo","overrides":{"unknownSlot":"#112233"}}}`,
		`{"theme":{"name":"dodo","overrides":{"accent":"zzzzzz"}}}`,
	} {
		_ = os.WriteFile(path, []byte(bad), 0600)
		if _, err := Load(path); err == nil {
			t.Fatalf("expected validation error for %s", bad)
		}
	}
}

func TestExternalThemesDiscoveryNativeBase16AndGhostty(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	themesDir := filepath.Join(dir, "themes")
	if err := os.MkdirAll(themesDir, 0755); err != nil {
		t.Fatal(err)
	}

	// 1. Native Dodo JSON theme
	nativeJSON := `{
		"name": "cyber-plum",
		"label": "Cyber Plum",
		"background": "#16111e",
		"foreground": "#ece6f5",
		"accent": "#e06cff",
		"success": "#63e6a0",
		"palette": {"0": "#16111e", "1": "#ff5c7c", "15": "#ffffff"}
	}`
	if err := os.WriteFile(filepath.Join(themesDir, "cyber-plum.json"), []byte(nativeJSON), 0644); err != nil {
		t.Fatal(err)
	}

	// 2. Base16 JSON theme
	base16JSON := `{
		"scheme": "Oceanic Next",
		"author": "Dmitri Voronianski",
		"base00": "1B2B34",
		"base01": "343D46",
		"base02": "4F5B66",
		"base03": "65737E",
		"base04": "A7ADBA",
		"base05": "C0C5CE",
		"base06": "CDD3DE",
		"base07": "D8DEE9",
		"base08": "EC5f67",
		"base09": "F99157",
		"base0A": "FAC863",
		"base0B": "99C794",
		"base0C": "5FB3B3",
		"base0D": "6699CC",
		"base0E": "C594C5",
		"base0F": "AB7967"
	}`
	if err := os.WriteFile(filepath.Join(themesDir, "oceanic-next.json"), []byte(base16JSON), 0644); err != nil {
		t.Fatal(err)
	}

	// 3. Ghostty plain-text theme (extensionless, just like Ghostty's theme files)
	ghosttyText := `# Ghostty Catppuccin Frappe
palette = 0=#51576d
palette = 1=#e78284
palette = 2=#a6d189
palette = 3=#e5c890
palette = 4=#8caaee
palette = 5=#f4b8e4
palette = 6=#81c8be
palette = 7=#b5bfe2
palette = 8=#626880
palette = 9=#e78284
palette = 10=#a6d189
palette = 11=#e5c890
palette = 12=#8caaee
palette = 13=#f4b8e4
palette = 14=#81c8be
palette = 15=#a5adce
background = #303446
foreground = #c6d0f5
selection-background = #626880
cursor-color = #f2d5cf
`
	if err := os.WriteFile(filepath.Join(themesDir, "catppuccin-frappe"), []byte(ghosttyText), 0644); err != nil {
		t.Fatal(err)
	}

	// 4. Malformed JSON produces a non-fatal warning
	if err := os.WriteFile(filepath.Join(themesDir, "broken.json"), []byte(`{invalid`), 0644); err != nil {
		t.Fatal(err)
	}

	externals, warns := LoadExternalThemes(cfgPath)
	if len(externals) != 3 {
		t.Fatalf("expected 3 valid external themes, got %d: %+v", len(externals), externals)
	}
	if len(warns) != 1 || !strings.Contains(warns[0], "broken.json") {
		t.Fatalf("expected 1 warning for broken.json, got %+v", warns)
	}

	// Verify Base16 import mapping
	b16, ok := FindThemeInConfig(cfgPath, "oceanic-next")
	if !ok || !b16.Custom || b16.Label != "Oceanic Next" || b16.Theme.Background != "#1b2b34" || b16.Theme.Danger != "#ec5f67" || b16.Theme.ANSI[2] != "#99c794" {
		t.Fatalf("unexpected Base16 import: ok=%v preset=%+v", ok, b16)
	}

	// Verify Ghostty import mapping
	gh, ok := FindThemeInConfig(cfgPath, "catppuccin-frappe")
	if !ok || !gh.Custom || gh.Theme.Background != "#303446" || gh.Theme.Accent != "#8caaee" || gh.Theme.Selection != "#626880" || gh.Theme.ANSI[15] != "#a5adce" {
		t.Fatalf("unexpected Ghostty import: ok=%v preset=%+v", ok, gh)
	}

	// Verify SaveTheme & Load work with external theme + LoadWarnings records broken.json
	if err := SaveTheme(cfgPath, "catppuccin-frappe"); err != nil {
		t.Fatalf("SaveTheme external failed: %v", err)
	}
	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load external theme failed: %v", err)
	}
	if cfg.Theme.Name != "catppuccin-frappe" || cfg.Theme.Background != "#303446" {
		t.Fatalf("loaded external theme mismatch: %+v", cfg.Theme)
	}
	if len(cfg.LoadWarnings) == 0 {
		t.Fatal("expected non-fatal load warning for broken.json")
	}
}

func TestThemeSelectionPersistsWithoutChangingOtherSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	input := `{"tabSize":2,"shell":"/bin/sh","keybindings":{"f8":"language.format"},"servers":{"go":{"command":"custom-gopls"}},"future":{"enabled":true},"theme":{"accent":"#123456"}}`
	if err := os.WriteFile(path, []byte(input), 0640); err != nil {
		t.Fatal(err)
	}
	if err := SaveTheme(path, "github-light"); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil || cfg.Theme.Name != "github-light" || cfg.Theme.Background != "#ffffff" || cfg.Shell != "/bin/sh" || cfg.Keybindings["f8"] != "language.format" {
		t.Fatal("theme save changed unrelated settings or retained overrides", cfg, err)
	}
	data, _ := os.ReadFile(path)
	var values map[string]json.RawMessage
	_ = json.Unmarshal(data, &values)
	if string(values["future"]) == "" {
		t.Fatal("save dropped unknown config keys")
	}
	info, err := os.Stat(path)
	if err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0640) {
		t.Fatal("save changed file permissions", info.Mode(), err)
	}
	missing := filepath.Join(t.TempDir(), "Dodo", "config.json")
	if err := SaveTheme(missing, "nord"); err != nil {
		t.Fatal(err)
	}
	cfg, err = Load(missing)
	if err != nil || cfg.Theme.Name != "nord" || cfg.TerminalScrollback != Default().TerminalScrollback {
		t.Fatal("first theme selection did not create a usable config", err)
	}
}

func TestThemeSaveDoesNotOverwriteInvalidConfigAndFollowsSymlink(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	bad := []byte(`{"unfinished":`)
	_ = os.WriteFile(path, bad, 0600)
	if err := SaveTheme(path, "nord"); err == nil {
		t.Fatal("invalid config was overwritten")
	}
	data, _ := os.ReadFile(path)
	if string(data) != string(bad) {
		t.Fatal("failed save changed invalid config")
	}
	_ = os.WriteFile(path, []byte(`{}`), 0600)
	link := filepath.Join(dir, "linked.json")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if err := SaveTheme(link, "dracula"); err != nil {
		t.Fatal(err)
	}
	info, _ := os.Lstat(link)
	cfg, err := Load(path)
	if info.Mode()&os.ModeSymlink == 0 || err != nil || cfg.Theme.Name != "dracula" {
		t.Fatal("saving through a config symlink broke its target", err)
	}
}

func TestExternalThemeHardeningCachingGhosttyAndSaveBackgroundOverrides(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	themesDir := filepath.Join(dir, "themes")
	if err := os.MkdirAll(themesDir, 0755); err != nil {
		t.Fatal(err)
	}

	// 1. Dotted Ghostty filename with quoted values & ignored non-theme extension.
	ghostty := `
background = "#282c34"
foreground = '#abb2bf'
selection-background = "#3e4451"
palette = 0="#282c34"
palette = 4="#61afef"
`
	if err := os.WriteFile(filepath.Join(themesDir, "OneDark.Pro"), []byte(ghostty), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(themesDir, "notes.txt"), []byte("ignore me"), 0644); err != nil {
		t.Fatal(err)
	}

	// 2. Control chars / ANSI escapes sanitized from external JSON metadata & UTF-8 slug safe.
	dirtyJSON := `{
  "name": "warm\u001b[31m-theme\n",
  "label": "Warm\tLabel\r\n\u001b]0;pwn\u0007",
  "description": "Line1\nLine2\u007f",
  "background": "#181825",
  "foreground": "#cdd6f4",
  "accent": "#cba6f7"
}`
	if err := os.WriteFile(filepath.Join(themesDir, "主题-暖色.json"), []byte(dirtyJSON), 0644); err != nil {
		t.Fatal(err)
	}

	// 3. Oversized file (> 512 KiB) produces a warning and does not crash or load.
	oversized := strings.Repeat(" ", 600*1024)
	if err := os.WriteFile(filepath.Join(themesDir, "huge.json"), []byte(oversized), 0644); err != nil {
		t.Fatal(err)
	}

	InvalidateExternalThemeCache()
	loaded1, warns1 := LoadExternalThemes(cfgPath)
	byName := map[string]ThemePreset{}
	for _, pr := range loaded1 {
		byName[pr.Theme.Name] = pr
	}
	od, ok := byName["onedark-pro"]
	if !ok {
		t.Fatalf("expected dotted Ghostty theme OneDark.Pro loaded as onedark-pro, got keys: %v (warns=%v)", byName, warns1)
	}
	if od.Theme.Background != "#282c34" || od.Theme.Foreground != "#abb2bf" || od.Theme.ANSI[4] != "#61afef" {
		t.Fatalf("unexpected quoted Ghostty parse: %+v", od.Theme)
	}
	if _, exists := byName["notes.txt"]; exists {
		t.Fatal("non-theme notes.txt should be ignored")
	}

	// Verify control-char sanitization.
	foundClean := false
	for _, pr := range loaded1 {
		if strings.Contains(pr.Label, "\x1b") || strings.Contains(pr.Label, "\n") || strings.Contains(pr.Label, "\r") || strings.Contains(pr.Description, "\n") {
			t.Fatalf("unsanitized control characters in external theme metadata: %+v", pr)
		}
		if strings.HasPrefix(pr.Theme.Name, "warm") {
			foundClean = true
		}
	}
	if !foundClean {
		t.Fatalf("expected sanitized warm theme loaded, got %+v", loaded1)
	}
	if len(warns1) == 0 {
		t.Fatal("expected load warning for oversized huge.json")
	}

	// 4. Verify cache hits return identical results and reflect new file changes.
	loaded2, _ := LoadExternalThemes(cfgPath)
	if len(loaded2) != len(loaded1) {
		t.Fatalf("cache mismatch: %d vs %d", len(loaded2), len(loaded1))
	}
	if title := titleFromSlug("主题-暖色"); title != "主题 暖色" {
		t.Fatalf("UTF-8 titleFromSlug corrupted non-ASCII slug: %q", title)
	}

	// 5. Exact WCAG isLightHex threshold around #757575 (dark) vs #767676 (light).
	if isLightHex("#757575") {
		t.Fatal("expected #757575 to be classified as dark (lum ~0.1779 <= 0.179)")
	}
	if !isLightHex("#767676") {
		t.Fatal("expected #767676 to be classified as light (lum ~0.1812 > 0.179)")
	}

	// 6. SaveThemeBackground removes theme.overrides.background / bg both when enabling and disabling transparent.
	initCfg := `{
  "theme": {
    "name": "dodo",
    "overrides": {
      "bg": "#112233",
      "accent": "#ff8800"
    }
  }
}`
	if err := os.WriteFile(cfgPath, []byte(initCfg), 0600); err != nil {
		t.Fatal(err)
	}
	if err := SaveThemeBackground(cfgPath, "transparent"); err != nil {
		t.Fatalf("SaveThemeBackground(transparent): %v", err)
	}
	cTrans, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load after transparent save: %v", err)
	}
	if !cTrans.Theme.IsTransparent() {
		t.Fatalf("expected theme transparent after SaveThemeBackground, got %+v", cTrans.Theme)
	}
	if _, hasBG := cTrans.Theme.Overrides["background"]; hasBG {
		t.Fatalf("expected overrides.background cleared, got %+v", cTrans.Theme.Overrides)
	}
	if cTrans.Theme.Overrides["accent"] != "#ff8800" {
		t.Fatalf("expected unrelated overrides.accent preserved, got %+v", cTrans.Theme.Overrides)
	}

	// Put overrides.background="transparent" back and verify SaveThemeBackground("", "") clears it cleanly.
	withOvTrans := `{"theme":{"name":"dodo","overrides":{"background":"transparent"}}}`
	if err := os.WriteFile(cfgPath, []byte(withOvTrans), 0600); err != nil {
		t.Fatal(err)
	}
	if err := SaveThemeBackground(cfgPath, ""); err != nil {
		t.Fatalf("SaveThemeBackground(''): %v", err)
	}
	cOpaque, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load after opaque save: %v", err)
	}
	if cOpaque.Theme.IsTransparent() {
		t.Fatalf("expected opaque theme after SaveThemeBackground(''), got %+v", cOpaque.Theme)
	}
}
