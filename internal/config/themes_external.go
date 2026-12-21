package config

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const maxExternalThemeBytes = 512 * 1024

type externalThemeCacheEntry struct {
	fingerprint string
	presets     []ThemePreset
	warnings    []string
}

var (
	extThemeCacheMu sync.RWMutex
	extThemeCache   = map[string]externalThemeCacheEntry{}
)

// InvalidateExternalThemeCache clears cached external theme discovery results
// (invoked on explicit config reload).
func InvalidateExternalThemeCache() {
	extThemeCacheMu.Lock()
	clear(extThemeCache)
	extThemeCacheMu.Unlock()
	canonicalDirCache.Range(func(k, _ any) bool {
		canonicalDirCache.Delete(k)
		return true
	})
}

// ThemeDirs returns the ordered directories scanned for external user themes
// (highest precedence first). When configPath is empty or points to the default
// user config, both <configDir>/themes and ~/.config/dodo/themes (or
// $XDG_CONFIG_HOME/dodo/themes) are included so macOS users placing files in
// ~/.config/dodo/themes/ are discovered seamlessly while isolated --config paths
// and unit tests remain completely hermetic.
func ThemeDirs(configPath string) []string {
	var raw []string
	if strings.TrimSpace(configPath) != "" {
		raw = append(raw, filepath.Join(filepath.Dir(configPath), "themes"))
	} else {
		raw = append(raw, filepath.Join(filepath.Dir(Path()), "themes"))
	}

	isDefault := strings.TrimSpace(configPath) == "" || sameCanonicalPath(configPath, Path())
	if isDefault {
		if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
			raw = append(raw, filepath.Join(xdg, "dodo", "themes"))
		} else if home, err := os.UserHomeDir(); err == nil && home != "" {
			raw = append(raw, filepath.Join(home, ".config", "dodo", "themes"))
		}
	}

	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, d := range raw {
		clean := canonicalDir(d)
		if clean == "" || seen[clean] {
			continue
		}
		seen[clean] = true
		out = append(out, d)
	}
	return out
}

type canonicalDirEntry struct {
	path string
	at   time.Time
}

var canonicalDirCache sync.Map // abs dir -> canonicalDirEntry

func canonicalDir(d string) string {
	abs, err := filepath.Abs(d)
	if err != nil {
		return filepath.Clean(d)
	}
	now := time.Now()
	if cached, ok := canonicalDirCache.Load(abs); ok {
		ent := cached.(canonicalDirEntry)
		if now.Sub(ent.at) < 5*time.Second {
			return ent.path
		}
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		canonicalDirCache.Store(abs, canonicalDirEntry{path: real, at: now})
		return real
	}
	return abs
}

func computeThemeDirsFingerprint(dirs []string) (cacheKey string, fingerprint string) {
	var keyB, fpB strings.Builder
	for _, dir := range dirs {
		cdir := canonicalDir(dir)
		keyB.WriteString(cdir)
		keyB.WriteByte('\x00')
		fpB.WriteString(cdir)
		fpB.WriteByte(':')
		if st, err := os.Stat(dir); err == nil && st.IsDir() {
			fpB.WriteString(strconv.FormatInt(st.ModTime().UnixNano(), 16))
			fpB.WriteByte('|')
			if entries, err := os.ReadDir(dir); err == nil {
				sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
				for _, ent := range entries {
					if ent.IsDir() || strings.HasPrefix(ent.Name(), ".") {
						continue
					}
					fpB.WriteString(ent.Name())
					fpB.WriteByte('=')
					if info, err := os.Stat(filepath.Join(dir, ent.Name())); err == nil {
						fpB.WriteString(strconv.FormatInt(info.Size(), 16))
						fpB.WriteByte(':')
						fpB.WriteString(strconv.FormatInt(info.ModTime().UnixNano(), 16))
						fpB.WriteByte(':')
						fpB.WriteString(strconv.FormatUint(uint64(info.Mode()), 16))
					}
					fpB.WriteByte(';')
				}
			}
		} else {
			fpB.WriteString("missing")
		}
		fpB.WriteByte('\n')
	}
	return keyB.String(), fpB.String()
}

func cloneThemePresets(src []ThemePreset) []ThemePreset {
	if len(src) == 0 {
		return nil
	}
	out := make([]ThemePreset, len(src))
	for i, pr := range src {
		pr.Theme = pr.Theme.Clone()
		out[i] = pr
	}
	return out
}

func isIgnoredNonThemeExt(ext string) bool {
	switch ext {
	case ".md", ".markdown", ".txt", ".yaml", ".yml", ".toml",
		".png", ".jpg", ".jpeg", ".gif", ".svg", ".ico",
		".bak", ".orig", ".tmp", ".swp", ".zip", ".tar", ".gz", ".sh":
		return true
	default:
		return false
	}
}

func readRegularThemeFile(path string, maxBytes int64) ([]byte, bool, error) {
	// Pre-stat before open so FIFOs / device nodes never block inside os.Open.
	preInfo, err := os.Stat(path)
	if err != nil {
		return nil, false, err
	}
	if !preInfo.Mode().IsRegular() {
		return nil, false, nil
	}
	if preInfo.Size() > maxBytes {
		return nil, false, fmt.Errorf("file exceeds %d byte limit", maxBytes)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, false, err
	}
	if !info.Mode().IsRegular() {
		return nil, false, nil
	}
	if info.Size() > maxBytes {
		return nil, false, fmt.Errorf("file exceeds %d byte limit", maxBytes)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, false, err
	}
	if int64(len(data)) > maxBytes {
		return nil, false, fmt.Errorf("file exceeds %d byte limit", maxBytes)
	}
	return data, true, nil
}

// LoadExternalThemes discovers user themes in ThemeDirs(configPath), caching
// parsed results by directory & entry metadata fingerprint.
// Supported formats:
//   - Native Dodo JSON (*.json)
//   - Base16 / Base24 JSON (*.json with base00..base0F keys)
//   - Ghostty theme files (*.ghostty, *.conf, extensionless/dotted Ghostty files, or Ghostty-schema *.json)
//
// Malformed files emit non-fatal warnings instead of aborting config load.
func LoadExternalThemes(configPath string) ([]ThemePreset, []string) {
	dirs := ThemeDirs(configPath)
	cacheKey, fp := computeThemeDirsFingerprint(dirs)

	extThemeCacheMu.RLock()
	if entry, ok := extThemeCache[cacheKey]; ok && entry.fingerprint == fp {
		presets := cloneThemePresets(entry.presets)
		warns := append([]string(nil), entry.warnings...)
		extThemeCacheMu.RUnlock()
		return presets, warns
	}
	extThemeCacheMu.RUnlock()

	seenNames := map[string]bool{}
	var presets []ThemePreset
	var warnings []string

	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for _, ent := range entries {
			if ent.IsDir() {
				continue
			}
			fname := ent.Name()
			if strings.HasPrefix(fname, ".") {
				continue
			}
			ext := strings.ToLower(filepath.Ext(fname))
			isJSON := ext == ".json"
			if !isJSON && isIgnoredNonThemeExt(ext) {
				continue
			}
			fullPath := filepath.Join(dir, fname)
			data, okRegular, err := readRegularThemeFile(fullPath, maxExternalThemeBytes)
			if err != nil {
				if isJSON || ext == ".ghostty" {
					warnings = append(warnings, fmt.Sprintf("theme %s: %v", fname, err))
				}
				continue
			}
			if !okRegular {
				continue
			}

			baseName := fname
			if isJSON || ext == ".ghostty" || ext == ".conf" {
				baseName = strings.TrimSuffix(fname, filepath.Ext(fname))
			}
			defaultName := sanitizeThemeSlug(baseName)
			if defaultName == "" && !isJSON {
				continue
			}
			var preset ThemePreset
			if isJSON {
				preset, err = ParseExternalThemeJSON(defaultName, data)
			} else {
				preset, err = ParseGhosttyTheme(defaultName, data)
			}
			if err != nil {
				// Only warn on explicit theme extensions (.json, .ghostty); ignore stray non-theme files.
				if isJSON || ext == ".ghostty" {
					warnings = append(warnings, fmt.Sprintf("theme %s: %v", fname, err))
				}
				continue
			}
			key := strings.ToLower(preset.Theme.Name)
			if key == "" || key == "auto" || key == "terminal-default" || seenNames[key] {
				continue
			}
			seenNames[key] = true
			preset.Custom = true
			preset.Source = fullPath
			presets = append(presets, preset)
		}
	}

	extThemeCacheMu.Lock()
	extThemeCache[cacheKey] = externalThemeCacheEntry{
		fingerprint: fp,
		presets:     cloneThemePresets(presets),
		warnings:    append([]string(nil), warnings...),
	}
	extThemeCacheMu.Unlock()
	return presets, warnings
}

func mergeThemePresets(builtins, externals []ThemePreset) []ThemePreset {
	if len(externals) == 0 {
		return builtins
	}
	extByName := make(map[string]ThemePreset, len(externals))
	for _, ex := range externals {
		extByName[strings.ToLower(ex.Theme.Name)] = ex
	}

	var mainList, adaptiveList []ThemePreset
	usedExt := map[string]bool{}
	for _, bp := range builtins {
		key := strings.ToLower(bp.Theme.Name)
		if ex, ok := extByName[key]; ok {
			usedExt[key] = true
			mainList = append(mainList, ex)
			continue
		}
		if bp.Tone() == "terminal" {
			adaptiveList = append(adaptiveList, bp)
		} else {
			mainList = append(mainList, bp)
		}
	}
	for _, ex := range externals {
		if !usedExt[strings.ToLower(ex.Theme.Name)] {
			mainList = append(mainList, ex)
		}
	}
	return append(mainList, adaptiveList...)
}

func findThemeInPresets(presets []ThemePreset, name string) (ThemePreset, bool) {
	target := strings.TrimSpace(name)
	if target == "" {
		return ThemePreset{}, false
	}
	for _, preset := range presets {
		if strings.EqualFold(preset.Theme.Name, target) {
			return preset, true
		}
	}
	return ThemePreset{}, false
}

// AllThemePresets returns all built-in presets merged with discovered external
// user themes. External themes sharing a built-in name override that built-in;
// new external themes are inserted before the adaptive terminal presets.
func AllThemePresets(configPath string) []ThemePreset {
	externals, _ := LoadExternalThemes(configPath)
	return mergeThemePresets(ThemePresets(), externals)
}

// FindThemeInConfig resolves a theme name across both built-in presets and
// external themes discovered from configPath's themes directories.
func FindThemeInConfig(configPath, name string) (ThemePreset, bool) {
	return findThemeInPresets(AllThemePresets(configPath), name)
}

func sanitizeThemeSlug(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	var b strings.Builder
	lastDash := false
	for _, r := range s {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
			lastDash = false
		case r == '-' || r == '_' || r == ' ' || r == '.':
			if !lastDash && b.Len() > 0 {
				b.WriteByte('-')
				lastDash = true
			}
		}
	}
	return strings.TrimRight(b.String(), "-")
}

func sanitizeThemeText(s string, maxRunes int) string {
	var b strings.Builder
	prevSpace := false
	count := 0
	for _, r := range s {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			if !prevSpace && b.Len() > 0 {
				b.WriteByte(' ')
				prevSpace = true
				count++
			}
			continue
		}
		if unicode.IsSpace(r) {
			if !prevSpace && b.Len() > 0 {
				b.WriteByte(' ')
				prevSpace = true
				count++
			}
			continue
		}
		if maxRunes > 0 && count >= maxRunes {
			break
		}
		b.WriteRune(r)
		prevSpace = false
		count++
	}
	return strings.TrimSpace(b.String())
}

// ParseExternalThemeJSON parses a Dodo native JSON, Base16/Base24 JSON, or
// Ghostty-style JSON theme payload.
func ParseExternalThemeJSON(defaultName string, data []byte) (ThemePreset, error) {
	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(data, &rawMap); err != nil {
		return ThemePreset{}, err
	}
	if len(rawMap) == 0 {
		return ThemePreset{}, fmt.Errorf("empty theme JSON")
	}

	// Auto-detect Base16 / Base24 JSON (flat base00..base0F or nested under "palette").
	if isBase16Map(rawMap) {
		return ParseBase16Theme(defaultName, data)
	}
	if palRaw, ok := rawMap["palette"]; ok {
		var nested map[string]json.RawMessage
		if json.Unmarshal(palRaw, &nested) == nil && isBase16Map(nested) {
			return ParseBase16Theme(defaultName, data)
		}
	}

	// Native Dodo JSON (with Ghostty-JSON aliases like "selection-background", "cursor-color", "palette").
	var doc struct {
		Name        string          `json:"name"`
		Label       string          `json:"label"`
		Description string          `json:"description"`
		Background  string          `json:"background"`
		Foreground  string          `json:"foreground"`
		Accent      string          `json:"accent"`
		CursorColor string          `json:"cursor-color"`
		CursorAlt   string          `json:"cursorColor"`
		SelBG       string          `json:"selection-background"`
		SelBGAlt    string          `json:"selectionBackground"`
		Selection   string          `json:"selection"`
		Success     string          `json:"success"`
		Warning     string          `json:"warning"`
		Danger      string          `json:"danger"`
		Info        string          `json:"info"`
		DiffAddBG   string          `json:"diffAddBg"`
		DiffAddFG   string          `json:"diffAddFg"`
		DiffDelBG   string          `json:"diffDelBg"`
		DiffDelFG   string          `json:"diffDelFg"`
		Surface     string          `json:"surface"`
		Raised      string          `json:"raised"`
		ChromeBG    string          `json:"chromeBg"`
		Muted       string          `json:"muted"`
		Disabled    string          `json:"disabled"`
		Border      string          `json:"border"`
		ANSI        []string        `json:"ansi"`
		Palette     json.RawMessage `json:"palette"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return ThemePreset{}, err
	}

	bg := strings.TrimSpace(doc.Background)
	if isTransparentKeyword(bg) {
		bg = "transparent"
	} else {
		norm, ok := NormalizeHexColor(bg)
		if !ok {
			return ThemePreset{}, fmt.Errorf("missing or invalid background color")
		}
		bg = norm
	}
	fg, ok := NormalizeHexColor(doc.Foreground)
	if !ok {
		return ThemePreset{}, fmt.Errorf("missing or invalid foreground color")
	}

	var ansi16 [16]string
	for i := 0; i < len(doc.ANSI) && i < 16; i++ {
		if norm, ok := NormalizeHexColor(doc.ANSI[i]); ok {
			ansi16[i] = norm
		}
	}
	if len(doc.Palette) > 0 {
		var arr []string
		if json.Unmarshal(doc.Palette, &arr) == nil {
			for i := 0; i < len(arr) && i < 16; i++ {
				if ansi16[i] == "" {
					if norm, ok := NormalizeHexColor(arr[i]); ok {
						ansi16[i] = norm
					}
				}
			}
		} else {
			var obj map[string]string
			if json.Unmarshal(doc.Palette, &obj) == nil {
				for k, v := range obj {
					if idx, err := strconv.Atoi(strings.TrimSpace(k)); err == nil && idx >= 0 && idx < 16 && ansi16[idx] == "" {
						if norm, ok := NormalizeHexColor(v); ok {
							ansi16[idx] = norm
						}
					}
				}
			}
		}
	}

	accent := firstValidHex(doc.Accent, ansi16[4], ansi16[5], doc.CursorColor, doc.CursorAlt, fg)
	sel := firstValidHex(doc.Selection, doc.SelBG, doc.SelBGAlt)

	name := sanitizeThemeSlug(doc.Name)
	if name == "" {
		name = defaultName
	}
	label := sanitizeThemeText(doc.Label, 64)
	if label == "" {
		label = titleFromSlug(name)
	}
	desc := sanitizeThemeText(doc.Description, 120)
	if desc == "" {
		if bg != "transparent" && isLightHex(bg) {
			desc = "Light · custom theme"
		} else {
			desc = "Dark · custom theme"
		}
	}

	t := Theme{
		Name:       name,
		Background: bg,
		Foreground: fg,
		Accent:     accent,
		Success:    firstValidHex(doc.Success, ansi16[2]),
		Warning:    firstValidHex(doc.Warning, ansi16[3]),
		Danger:     firstValidHex(doc.Danger, ansi16[1]),
		Info:       firstValidHex(doc.Info, ansi16[6], ansi16[4]),
		DiffAddBG:  firstValidHex(doc.DiffAddBG),
		DiffAddFG:  firstValidHex(doc.DiffAddFG),
		DiffDelBG:  firstValidHex(doc.DiffDelBG),
		DiffDelFG:  firstValidHex(doc.DiffDelFG),
		Surface:    firstValidHex(doc.Surface),
		Raised:     firstValidHex(doc.Raised),
		ChromeBG:   firstValidHex(doc.ChromeBG),
		Muted:      firstValidHex(doc.Muted),
		Disabled:   firstValidHex(doc.Disabled),
		Border:     firstValidHex(doc.Border),
		Selection:  sel,
		ANSI:       ansi16,
	}
	return ThemePreset{Label: label, Description: desc, Theme: t, Custom: true}, nil
}

func isBase16Map(m map[string]json.RawMessage) bool {
	has := func(key string) bool {
		for k := range m {
			if strings.EqualFold(k, key) {
				return true
			}
		}
		return false
	}
	return has("base00") && has("base05") && has("base08") && has("base0D")
}

// ParseBase16Theme imports a standard Base16 (or Base24) JSON theme (either flat
// keys base00..base0F or nested under "palette").
func ParseBase16Theme(defaultName string, data []byte) (ThemePreset, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return ThemePreset{}, err
	}
	colors := map[string]string{}
	extractStrings := func(src map[string]json.RawMessage) {
		for k, v := range src {
			var s string
			if json.Unmarshal(v, &s) == nil {
				colors[strings.ToLower(k)] = strings.TrimSpace(s)
			}
		}
	}
	extractStrings(raw)
	if palRaw, ok := raw["palette"]; ok {
		var nested map[string]json.RawMessage
		if json.Unmarshal(palRaw, &nested) == nil {
			extractStrings(nested)
		}
	}

	b := func(slot string) string {
		if norm, ok := NormalizeHexColor(colors[strings.ToLower(slot)]); ok {
			return norm
		}
		return ""
	}
	bg := b("base00")
	fg := b("base05")
	if bg == "" || fg == "" {
		return ThemePreset{}, fmt.Errorf("base16 theme missing base00 or base05")
	}
	b01 := b("base01")
	b02 := b("base02")
	b03 := b("base03")
	b04 := b("base04")
	b07 := firstValidHex(b("base07"), b("base06"), fg)
	b08 := b("base08") // red
	b09 := b("base09") // orange
	b0A := b("base0a") // yellow
	b0B := b("base0b") // green
	b0C := b("base0c") // cyan
	b0D := b("base0d") // blue
	b0E := b("base0e") // magenta

	// Optional Base24 bright slots (base12..base17)
	brRed := firstValidHex(b("base12"), b08)
	brYellow := firstValidHex(b("base13"), b0A)
	brGreen := firstValidHex(b("base14"), b0B)
	brCyan := firstValidHex(b("base15"), b0C)
	brBlue := firstValidHex(b("base16"), b0D)
	brMagenta := firstValidHex(b("base17"), b0E)

	ansi16 := [16]string{
		bg, b08, b0B, b0A, b0D, b0E, b0C, fg,
		b03, brRed, brGreen, brYellow, brBlue, brMagenta, brCyan, b07,
	}

	name := sanitizeThemeSlug(colors["slug"])
	if name == "" {
		name = defaultName
	}
	label := sanitizeThemeText(colors["scheme"], 64)
	if label == "" {
		label = sanitizeThemeText(colors["name"], 64)
	}
	if label == "" {
		label = titleFromSlug(name)
	}
	toneLabel := "Dark"
	if isLightHex(bg) {
		toneLabel = "Light"
	}
	desc := toneLabel + " · Base16"
	if author := sanitizeThemeText(colors["author"], 64); author != "" {
		desc += " · " + author
	}

	t := Theme{
		Name:       name,
		Background: bg,
		Foreground: fg,
		Accent:     firstValidHex(b0D, b0E, b09, fg),
		Success:    b0B,
		Warning:    firstValidHex(b0A, b09),
		Danger:     b08,
		Info:       firstValidHex(b0C, b0D),
		Surface:    b01,
		Raised:     b02,
		Selection:  b02,
		Muted:      b04,
		Disabled:   b03,
		Border:     b03,
		ANSI:       ansi16,
	}
	return ThemePreset{Label: label, Description: desc, Theme: t, Custom: true}, nil
}

func unquoteGhosttyValue(v string) string {
	v = strings.TrimSpace(v)
	if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
		return strings.TrimSpace(v[1 : len(v)-1])
	}
	return v
}

// ParseGhosttyTheme parses a Ghostty key=value theme file (as shipped in
// Ghostty's themes directory: `palette = 0=#...`, `background = #...`,
// `foreground = #...`, `selection-background = #...`, `cursor-color = #...`).
func ParseGhosttyTheme(defaultName string, data []byte) (ThemePreset, error) {
	var bg, fg, selBG, cursorColor string
	var ansi16 [16]string
	foundAny := false

	for _, rawLine := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(k))
		switch key {
		case "background":
			val := unquoteGhosttyValue(stripGhosttyValueComment(v))
			if isTransparentKeyword(val) {
				bg = "transparent"
				foundAny = true
			} else if norm, ok := NormalizeHexColor(val); ok {
				bg = norm
				foundAny = true
			}
		case "foreground":
			val := unquoteGhosttyValue(stripGhosttyValueComment(v))
			if norm, ok := NormalizeHexColor(val); ok {
				fg = norm
				foundAny = true
			}
		case "selection-background":
			val := unquoteGhosttyValue(stripGhosttyValueComment(v))
			if norm, ok := NormalizeHexColor(val); ok {
				selBG = norm
			}
		case "cursor-color":
			val := unquoteGhosttyValue(stripGhosttyValueComment(v))
			if norm, ok := NormalizeHexColor(val); ok {
				cursorColor = norm
			}
		case "palette":
			idxStr, colorStr, ok := strings.Cut(unquoteGhosttyValue(v), "=")
			if !ok {
				continue
			}
			idx, err := strconv.Atoi(strings.TrimSpace(idxStr))
			if err != nil || idx < 0 || idx >= 16 {
				continue
			}
			if norm, ok := NormalizeHexColor(unquoteGhosttyValue(stripGhosttyValueComment(colorStr))); ok {
				ansi16[idx] = norm
				foundAny = true
			}
		}
	}

	if !foundAny || bg == "" || fg == "" {
		return ThemePreset{}, fmt.Errorf("not a valid Ghostty theme (requires background and foreground)")
	}

	accent := firstValidHex(ansi16[4], ansi16[5], cursorColor, fg)
	toneLabel := "Dark"
	if bg != "transparent" && isLightHex(bg) {
		toneLabel = "Light"
	}
	t := Theme{
		Name:       defaultName,
		Background: bg,
		Foreground: fg,
		Accent:     accent,
		Success:    ansi16[2],
		Warning:    ansi16[3],
		Danger:     ansi16[1],
		Info:       firstValidHex(ansi16[6], ansi16[4]),
		Selection:  selBG,
		ANSI:       ansi16,
	}
	return ThemePreset{
		Label:       titleFromSlug(defaultName),
		Description: toneLabel + " · Ghostty theme",
		Theme:       t,
		Custom:      true,
	}, nil
}

// stripGhosttyValueComment trims trailing inline `# ...` comments from a single
// Ghostty value (such as `#282a36 # background comment`), preserving a leading
// `#RRGGBB` hex token and quoted values.
func stripGhosttyValueComment(v string) string {
	v = strings.TrimSpace(v)
	inQuote := byte(0)
	for i := 0; i < len(v); i++ {
		c := v[i]
		if inQuote != 0 {
			if c == inQuote {
				inQuote = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			inQuote = c
			continue
		}
		if c == '#' && i > 0 && (v[i-1] == ' ' || v[i-1] == '\t') {
			return strings.TrimSpace(v[:i])
		}
	}
	return v
}

func firstValidHex(candidates ...string) string {
	for _, c := range candidates {
		if norm, ok := NormalizeHexColor(c); ok {
			return norm
		}
	}
	return ""
}

func titleFromSlug(slug string) string {
	parts := strings.FieldsFunc(slug, func(r rune) bool { return r == '-' || r == '_' || r == ' ' || r == '.' })
	for i, p := range parts {
		if r, size := utf8.DecodeRuneInString(p); r != utf8.RuneError && size > 0 {
			parts[i] = string(unicode.ToUpper(r)) + p[size:]
		}
	}
	if len(parts) == 0 {
		return slug
	}
	return strings.Join(parts, " ")
}
