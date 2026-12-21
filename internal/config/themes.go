package config

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"os"
	"strconv"
	"strings"
)

type ThemePreset struct {
	Label, Description string
	Theme              Theme
	Custom             bool
	Source             string
}

// Tone returns "dark", "light", or "terminal" for a theme preset.
func (p ThemePreset) Tone() string {
	switch strings.ToLower(strings.TrimSpace(p.Theme.Name)) {
	case "auto", "terminal-default":
		return "terminal"
	}
	if strings.HasPrefix(p.Description, "Light") {
		return "light"
	}
	if strings.HasPrefix(p.Description, "Dark") {
		return "dark"
	}
	if isLightHex(p.Theme.Background) {
		return "light"
	}
	return "dark"
}

func isLightHex(hex string) bool {
	norm, ok := NormalizeHexColor(hex)
	if !ok {
		return false
	}
	v, err := strconv.ParseUint(norm[1:], 16, 32)
	if err != nil {
		return false
	}
	r := float64((v>>16)&0xff) / 255.0
	g := float64((v>>8)&0xff) / 255.0
	b := float64(v&0xff) / 255.0
	lin := func(c float64) float64 {
		if c <= 0.04045 {
			return c / 12.92
		}
		return math.Pow((c+0.055)/1.055, 2.4)
	}
	lum := 0.2126*lin(r) + 0.7152*lin(g) + 0.0722*lin(b)
	return lum > 0.179
}

// IsAuto reports whether this theme configuration adapts automatically to the
// outer terminal's dark/light color scheme.
func (t Theme) IsAuto() bool {
	mode := strings.ToLower(strings.TrimSpace(t.Mode))
	if mode == "auto" {
		return true
	}
	return mode == "" && strings.EqualFold(strings.TrimSpace(t.Name), "auto")
}

// IsTransparent reports whether the theme requests a transparent canvas
// background ("transparent" or "none") so the outer terminal background shows through.
func (t Theme) IsTransparent() bool {
	if bg, ok := t.Overrides["background"]; ok {
		return isTransparentKeyword(bg)
	}
	return isTransparentKeyword(t.Background)
}

func isTransparentKeyword(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "transparent", "none":
		return true
	default:
		return false
	}
}

// EffectiveDark returns the theme name used when adaptive mode resolves to dark.
func (t Theme) EffectiveDark() string {
	if d := strings.TrimSpace(t.Dark); d != "" {
		return d
	}
	return "dodo"
}

// EffectiveLight returns the theme name used when adaptive mode resolves to light.
func (t Theme) EffectiveLight() string {
	if l := strings.TrimSpace(t.Light); l != "" {
		return l
	}
	return "github-light"
}

// Clone returns a deep copy of Theme (including its Overrides map).
func (t Theme) Clone() Theme {
	cp := t
	if len(t.Overrides) > 0 {
		cp.Overrides = make(map[string]string, len(t.Overrides))
		maps.Copy(cp.Overrides, t.Overrides)
	}
	return cp
}

// Equal reports whether two Theme values are deeply equal.
func (t Theme) Equal(other Theme) bool {
	if len(t.Overrides) != len(other.Overrides) {
		return false
	}
	for k, v := range t.Overrides {
		if other.Overrides[k] != v {
			return false
		}
	}
	a, b := t, other
	a.Overrides, b.Overrides = nil, nil
	return a.Name == b.Name &&
		a.Mode == b.Mode &&
		a.Dark == b.Dark &&
		a.Light == b.Light &&
		a.GUI == b.GUI &&
		a.Background == b.Background &&
		a.Foreground == b.Foreground &&
		a.Accent == b.Accent &&
		a.Success == b.Success &&
		a.Warning == b.Warning &&
		a.Danger == b.Danger &&
		a.Info == b.Info &&
		a.DiffAddBG == b.DiffAddBG &&
		a.DiffAddFG == b.DiffAddFG &&
		a.DiffDelBG == b.DiffDelBG &&
		a.DiffDelFG == b.DiffDelFG &&
		a.Surface == b.Surface &&
		a.Raised == b.Raised &&
		a.ChromeBG == b.ChromeBG &&
		a.Muted == b.Muted &&
		a.Disabled == b.Disabled &&
		a.Border == b.Border &&
		a.Selection == b.Selection &&
		a.ANSI == b.ANSI
}

// NormalizeHexColor validates and normalizes #RGB, RGB, #RRGGBB, or RRGGBB into "#rrggbb".
func NormalizeHexColor(raw string) (string, bool) {
	s := strings.TrimPrefix(strings.TrimSpace(raw), "#")
	if len(s) == 3 {
		s = string([]byte{s[0], s[0], s[1], s[1], s[2], s[2]})
	}
	if len(s) != 6 {
		return "", false
	}
	for _, r := range s {
		if !strings.ContainsRune("0123456789abcdefABCDEF", r) {
			return "", false
		}
	}
	return "#" + strings.ToLower(s), true
}

var themeOverrideKeys = map[string]string{
	"background":          "background",
	"bg":                  "background",
	"foreground":          "foreground",
	"fg":                  "foreground",
	"accent":              "accent",
	"surface":             "surface",
	"raised":              "raised",
	"chromebg":            "chromeBg",
	"muted":               "muted",
	"disabled":            "disabled",
	"border":              "border",
	"borderfocus":         "borderFocus",
	"selection":           "selection",
	"selectionbackground": "selection",
	"onaccent":            "onAccent",
	"onwarning":           "onWarning",
	"success":             "success",
	"warning":             "warning",
	"danger":              "danger",
	"error":               "danger",
	"info":                "info",
	"diffaddbg":           "diffAddBg",
	"diffaddfg":           "diffAddFg",
	"diffdelbg":           "diffDelBg",
	"diffdelfg":           "diffDelFg",
	"codebg":              "codeBg",
	"inlinecodebg":        "inlineCodeBg",
	"inlinecodefg":        "inlineCodeFg",
	"tableheaderbg":       "tableHeaderBg",
	"quotebar":            "quoteBar",
}

// CanonicalThemeOverrideKey maps case/separator-insensitive override keys
// (e.g. "diff-add-bg", "diffAddBg", "ansi11", "color11") to their canonical name.
func CanonicalThemeOverrideKey(raw string) (string, bool) {
	norm := strings.ToLower(strings.TrimSpace(raw))
	norm = strings.ReplaceAll(norm, "-", "")
	norm = strings.ReplaceAll(norm, "_", "")
	if canon, ok := themeOverrideKeys[norm]; ok {
		return canon, true
	}
	for _, pfx := range []string{"ansi", "color", "palette"} {
		if rest, ok := strings.CutPrefix(norm, pfx); ok {
			if idx, err := strconv.Atoi(rest); err == nil && idx >= 0 && idx < 16 {
				return fmt.Sprintf("ansi%d", idx), true
			}
		}
	}
	if idx, err := strconv.Atoi(norm); err == nil && idx >= 0 && idx < 16 {
		return fmt.Sprintf("ansi%d", idx), true
	}
	return "", false
}

func validateTheme(t *Theme, presets []ThemePreset) error {
	mode := strings.ToLower(strings.TrimSpace(t.Mode))
	switch mode {
	case "", "auto", "dark", "light":
		t.Mode = mode
	default:
		return fmt.Errorf("theme.mode must be auto, dark, or light")
	}
	if d := strings.TrimSpace(t.Dark); d != "" {
		if strings.EqualFold(d, "auto") {
			return fmt.Errorf("theme.dark cannot be %q", d)
		}
		if _, ok := findThemeInPresets(presets, d); !ok {
			return fmt.Errorf("unknown theme.dark %q", d)
		}
		t.Dark = d
	}
	if l := strings.TrimSpace(t.Light); l != "" {
		if strings.EqualFold(l, "auto") {
			return fmt.Errorf("theme.light cannot be %q", l)
		}
		if _, ok := findThemeInPresets(presets, l); !ok {
			return fmt.Errorf("unknown theme.light %q", l)
		}
		t.Light = l
	}
	if g := strings.TrimSpace(t.GUI); g != "" {
		if strings.EqualFold(g, "auto") {
			return fmt.Errorf("theme.gui cannot be %q", g)
		}
		if _, ok := findThemeInPresets(presets, g); !ok {
			return fmt.Errorf("unknown theme.gui %q", g)
		}
		t.GUI = g
	}
	if bg := strings.TrimSpace(t.Background); bg != "" {
		if isTransparentKeyword(bg) {
			t.Background = "transparent"
		} else if _, ok := NormalizeHexColor(bg); !ok {
			return fmt.Errorf("theme.background %q must be #RRGGBB or \"transparent\"", bg)
		}
	}
	checkHex := func(field, val string) error {
		if strings.TrimSpace(val) == "" {
			return nil
		}
		if _, ok := NormalizeHexColor(val); !ok {
			return fmt.Errorf("theme.%s %q must be #RRGGBB", field, val)
		}
		return nil
	}
	for _, pair := range [][2]string{
		{"foreground", t.Foreground},
		{"accent", t.Accent},
		{"success", t.Success},
		{"warning", t.Warning},
		{"danger", t.Danger},
		{"info", t.Info},
		{"diffAddBg", t.DiffAddBG},
		{"diffAddFg", t.DiffAddFG},
		{"diffDelBg", t.DiffDelBG},
		{"diffDelFg", t.DiffDelFG},
		{"surface", t.Surface},
		{"raised", t.Raised},
		{"chromeBg", t.ChromeBG},
		{"muted", t.Muted},
		{"disabled", t.Disabled},
		{"border", t.Border},
		{"selection", t.Selection},
	} {
		if err := checkHex(pair[0], pair[1]); err != nil {
			return err
		}
	}
	for i, c := range t.ANSI {
		if err := checkHex(fmt.Sprintf("ansi[%d]", i), c); err != nil {
			return err
		}
	}
	if len(t.Overrides) > 0 {
		cleaned := make(map[string]string, len(t.Overrides))
		for rawK, rawV := range t.Overrides {
			canon, ok := CanonicalThemeOverrideKey(rawK)
			if !ok {
				return fmt.Errorf("theme.overrides: unknown slot %q", rawK)
			}
			v := strings.TrimSpace(rawV)
			if v == "" {
				continue
			}
			if canon == "background" && isTransparentKeyword(v) {
				cleaned[canon] = "transparent"
				continue
			}
			norm, ok := NormalizeHexColor(v)
			if !ok {
				return fmt.Errorf("theme.overrides.%s %q must be #RRGGBB", rawK, rawV)
			}
			cleaned[canon] = norm
		}
		t.Overrides = cleaned
	}
	return nil
}

func FindTheme(name string) (ThemePreset, bool) {
	for _, preset := range ThemePresets() {
		if strings.EqualFold(preset.Theme.Name, name) {
			return preset, true
		}
	}
	return ThemePreset{}, false
}

// SaveTheme selects a built-in or external theme preset, updating theme.mode
// for "auto" and clearing stale hex color overrides (background unless
// "transparent", foreground, accent, syntax) while retaining unrelated
// settings, comments, auto dark/light pairs, theme.overrides, and unknown keys.
func SaveTheme(path, name string) error {
	if _, ok := FindThemeInConfig(path, name); !ok {
		return fmt.Errorf("unknown theme %q", name)
	}
	keepTransparentBG := false
	if data, err := os.ReadFile(path); err == nil {
		var raw struct {
			Theme struct {
				Background string `json:"background"`
			} `json:"theme"`
		}
		if UnmarshalJSONC(path, data, &raw) == nil && isTransparentKeyword(raw.Theme.Background) {
			keepTransparentBG = true
		}
	}
	ops := []JSONCPatch{
		{Path: []string{"theme", "name"}, Value: name},
		{Path: []string{"theme", "foreground"}, Delete: true},
		{Path: []string{"theme", "accent"}, Delete: true},
		{Path: []string{"theme", "syntax"}, Delete: true},
	}
	if !keepTransparentBG {
		ops = append(ops, JSONCPatch{Path: []string{"theme", "background"}, Delete: true})
	}
	if strings.EqualFold(name, "auto") {
		ops = append(ops, JSONCPatch{Path: []string{"theme", "mode"}, Value: "auto"})
	} else {
		ops = append(ops, JSONCPatch{Path: []string{"theme", "mode"}, Delete: true})
	}
	return patchSettingsMode(path, false, ops)
}

// SaveGUITheme persists the GUI client's selected theme under theme.gui
// without mutating the TUI's theme.name or color overrides.
func SaveGUITheme(path, name string) error {
	if _, ok := FindThemeInConfig(path, name); !ok {
		return fmt.Errorf("unknown theme %q", name)
	}
	return patchSettingsMode(path, false, []JSONCPatch{
		{Path: []string{"theme", "gui"}, Value: name},
	})
}

// ValidHexColor reports whether s is a valid #RRGGBB hex color string.
func ValidHexColor(s string) bool {
	s = strings.TrimSpace(s)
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

// SaveThemeOverrides persists explicit per-color theme overrides on top of the
// current theme selection. Empty fields are deleted so the preset value applies.
func SaveThemeOverrides(path string, overrides Theme) error {
	var ops []JSONCPatch
	setOrDelColor := func(field, val string) error {
		v := strings.TrimSpace(val)
		if v == "" {
			ops = append(ops, JSONCPatch{Path: []string{"theme", field}, Delete: true})
			return nil
		}
		if !ValidHexColor(v) {
			return fmt.Errorf("theme.%s must be a #RRGGBB hex color", field)
		}
		ops = append(ops, JSONCPatch{Path: []string{"theme", field}, Value: v})
		return nil
	}
	if err := setOrDelColor("background", overrides.Background); err != nil {
		return err
	}
	if err := setOrDelColor("foreground", overrides.Foreground); err != nil {
		return err
	}
	if err := setOrDelColor("accent", overrides.Accent); err != nil {
		return err
	}
	if syn := strings.TrimSpace(overrides.Syntax); syn == "" {
		ops = append(ops, JSONCPatch{Path: []string{"theme", "syntax"}, Delete: true})
	} else {
		ops = append(ops, JSONCPatch{Path: []string{"theme", "syntax"}, Value: syn})
	}
	return patchSettingsMode(path, false, ops)
}

// SaveThemeColorOverride updates or clears a single theme color/syntax override
// ("background", "foreground", "accent", or "syntax") without touching the
// remaining theme keys or clobbering unrelated overrides.
func SaveThemeColorOverride(path, field, val string) error {
	f := strings.ToLower(strings.TrimSpace(field))
	switch f {
	case "background", "foreground", "accent", "syntax":
	default:
		return fmt.Errorf("unknown theme override field %q", field)
	}
	v := strings.TrimSpace(val)
	if v == "" {
		return patchSettingsMode(path, false, []JSONCPatch{{Path: []string{"theme", f}, Delete: true}})
	}
	if f != "syntax" && !ValidHexColor(v) {
		return fmt.Errorf("theme.%s must be a #RRGGBB hex color", f)
	}
	return patchSettingsMode(path, false, []JSONCPatch{{Path: []string{"theme", f}, Value: v}})
}

// ResetThemeOverrides clears custom theme color overrides while keeping the active theme name.
func ResetThemeOverrides(path string) error {
	return patchSettingsMode(path, false, []JSONCPatch{
		{Path: []string{"theme", "background"}, Delete: true},
		{Path: []string{"theme", "foreground"}, Delete: true},
		{Path: []string{"theme", "accent"}, Delete: true},
		{Path: []string{"theme", "syntax"}, Delete: true},
		{Path: []string{"theme", "overrides"}, Delete: true},
	})
}

// SaveThemeBackground updates only theme.background ("transparent" or empty to clear).
func SaveThemeBackground(path, background string) error {
	bg := strings.TrimSpace(background)
	if bg != "" && !isTransparentKeyword(bg) {
		if _, ok := NormalizeHexColor(bg); !ok {
			return fmt.Errorf("invalid theme background %q", background)
		}
	}
	return updateSettingsMode(path, false, func(settings map[string]json.RawMessage) error {
		themeObj := extractThemeObject(settings)
		for existing := range themeObj {
			if strings.EqualFold(existing, "background") {
				delete(themeObj, existing)
			}
		}
		for existing, raw := range themeObj {
			if !strings.EqualFold(existing, "overrides") {
				continue
			}
			var overrides map[string]json.RawMessage
			if err := json.Unmarshal(raw, &overrides); err == nil {
				for k := range overrides {
					if canon, ok := CanonicalThemeOverrideKey(k); ok && canon == "background" {
						delete(overrides, k)
					}
				}
				if len(overrides) == 0 {
					delete(themeObj, existing)
				} else if ovRaw, err := json.Marshal(overrides); err == nil {
					themeObj[existing] = ovRaw
				}
			}
		}
		if bg != "" {
			if isTransparentKeyword(bg) {
				bg = "transparent"
			}
			raw, err := json.Marshal(bg)
			if err != nil {
				return err
			}
			themeObj["background"] = raw
		}
		encoded, err := json.Marshal(themeObj)
		if err != nil {
			return err
		}
		settings["theme"] = encoded
		return nil
	})
}

// SaveThemeAutoPair updates theme.dark and/or theme.light for auto mode without
// clobbering unrelated theme fields or settings.
func SaveThemeAutoPair(path, dark, light string) error {
	if d := strings.TrimSpace(dark); d != "" {
		if strings.EqualFold(d, "auto") {
			return fmt.Errorf("theme.dark cannot be %q", d)
		}
		if _, ok := FindThemeInConfig(path, d); !ok {
			return fmt.Errorf("unknown theme.dark %q", d)
		}
	}
	if l := strings.TrimSpace(light); l != "" {
		if strings.EqualFold(l, "auto") {
			return fmt.Errorf("theme.light cannot be %q", l)
		}
		if _, ok := FindThemeInConfig(path, l); !ok {
			return fmt.Errorf("unknown theme.light %q", l)
		}
	}
	return updateSettingsMode(path, false, func(settings map[string]json.RawMessage) error {
		themeObj := extractThemeObject(settings)
		if d := strings.TrimSpace(dark); d != "" {
			raw, _ := json.Marshal(d)
			themeObj["dark"] = raw
		}
		if l := strings.TrimSpace(light); l != "" {
			raw, _ := json.Marshal(l)
			themeObj["light"] = raw
		}
		encoded, err := json.Marshal(themeObj)
		if err != nil {
			return err
		}
		settings["theme"] = encoded
		return nil
	})
}

func extractThemeObject(settings map[string]json.RawMessage) map[string]json.RawMessage {
	themeObj := map[string]json.RawMessage{}
	for existing, raw := range settings {
		if strings.EqualFold(existing, "theme") {
			_ = json.Unmarshal(raw, &themeObj)
			if existing != "theme" {
				delete(settings, existing)
			}
		}
	}
	return themeObj
}
