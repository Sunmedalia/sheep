package core

import (
	"strings"

	"dodo/internal/config"
	"dodo/internal/daemon"
)

const guiDefaultThemeName = "mist-navy"

var guiContrastThemeOrder = []string{
	"mist-navy",
	"sand-forest",
	"slate-terracotta",
	"pearl-plum",
	"cloud-indigo",
	"midnight-amber",
	"obsidian-pine",
	"nordic-rust",
}

// Strictly 3 classic monochrome themes in the curated GUI catalog.
var guiMonoThemeOrder = []string{
	"dodo",
	"tokyo-night",
	"dodo-paper",
}

type guiChromeOverlay struct {
	tagline         string
	canvasBG        string
	surface         string
	raised          string
	border          string
	selection       string
	accentSecondary string
	sidebarBG       string
	sidebarSurface  string
	sidebarFG       string
	sidebarMuted    string
	sidebarBorder   string
	sidebarActiveBG string
	sidebarAccent   string
	sidebarIsLight  bool
	railBG          string
	railFG          string
	railActiveBG    string
	topBarBG        string
	topBarFG        string
	topBarMuted     string
	topBarBorder    string
	topBarActiveBG  string
	swatches        [4]string
}

var guiContrastOverlays = map[string]guiChromeOverlay{
	"mist-navy": {
		tagline:         "Cool mist canvas framed in deep architectural navy",
		canvasBG:        "#E8ECF3",
		surface:         "#FFFFFF",
		raised:          "#F3F5F9",
		border:          "#D4DCE8",
		selection:       "#DCE8FA",
		accentSecondary: "#D97706",
		sidebarBG:       "#16243D",
		sidebarSurface:  "#1E3050",
		sidebarFG:       "#E9F0FA",
		sidebarMuted:    "#9DB1CF",
		sidebarBorder:   "#273B5E",
		sidebarActiveBG: "#243A61",
		sidebarAccent:   "#6BA3FF",
		sidebarIsLight:  false,
		railBG:          "#101B2E",
		railFG:          "#A8BBD8",
		railActiveBG:    "#1F3254",
		topBarBG:        "#142138",
		topBarFG:        "#EDF3FC",
		topBarMuted:     "#9BB0CF",
		topBarBorder:    "#233657",
		topBarActiveBG:  "#213558",
		swatches:        [4]string{"#16243D", "#E8ECF3", "#2563EB", "#D97706"},
	},
	"sand-forest": {
		tagline:         "Warm linen pages anchored by deep botanical pine",
		canvasBG:        "#ECE7DC",
		surface:         "#FCFBF7",
		raised:          "#F3EFE6",
		border:          "#D9D2C4",
		selection:       "#F3E2D8",
		accentSecondary: "#277A5D",
		sidebarBG:       "#192B26",
		sidebarSurface:  "#223933",
		sidebarFG:       "#EBF5F0",
		sidebarMuted:    "#9EBDB2",
		sidebarBorder:   "#2B463E",
		sidebarActiveBG: "#26423A",
		sidebarAccent:   "#E6885E",
		sidebarIsLight:  false,
		railBG:          "#12201C",
		railFG:          "#A8C6BC",
		railActiveBG:    "#223933",
		topBarBG:        "#162621",
		topBarFG:        "#EFF7F3",
		topBarMuted:     "#9CBAB0",
		topBarBorder:    "#264038",
		topBarActiveBG:  "#223A32",
		swatches:        [4]string{"#192B26", "#ECE7DC", "#B84A24", "#277A5D"},
	},
	"slate-terracotta": {
		tagline:         "Bauhaus cool stone with charcoal frame & clay accent",
		canvasBG:        "#E7EBF0",
		surface:         "#FFFFFF",
		raised:          "#F2F4F8",
		border:          "#D3D9E3",
		selection:       "#F4E1DA",
		accentSecondary: "#1E7A8C",
		sidebarBG:       "#222730",
		sidebarSurface:  "#2B313D",
		sidebarFG:       "#ECEFF5",
		sidebarMuted:    "#A4AEBF",
		sidebarBorder:   "#353D4B",
		sidebarActiveBG: "#313948",
		sidebarAccent:   "#EA845E",
		sidebarIsLight:  false,
		railBG:          "#1A1D24",
		railFG:          "#AEB7C7",
		railActiveBG:    "#2B313D",
		topBarBG:        "#1E222B",
		topBarFG:        "#F0F3F8",
		topBarMuted:     "#A2ACBD",
		topBarBorder:    "#303744",
		topBarActiveBG:  "#2C3340",
		swatches:        [4]string{"#222730", "#E7EBF0", "#BC4F29", "#1E7A8C"},
	},
	"pearl-plum": {
		tagline:         "Soft pearl canvas contrasted with deep oxblood plum",
		canvasBG:        "#EEEBF1",
		surface:         "#FFFFFF",
		raised:          "#F5F2F8",
		border:          "#DCD5E2",
		selection:       "#F2DCE3",
		accentSecondary: "#46639A",
		sidebarBG:       "#2B1B29",
		sidebarSurface:  "#382436",
		sidebarFG:       "#F6ECF4",
		sidebarMuted:    "#C4ACC0",
		sidebarBorder:   "#462E43",
		sidebarActiveBG: "#412A3E",
		sidebarAccent:   "#E4809C",
		sidebarIsLight:  false,
		railBG:          "#211520",
		railFG:          "#CCAEC7",
		railActiveBG:    "#382436",
		topBarBG:        "#261824",
		topBarFG:        "#F8F0F7",
		topBarMuted:     "#C0A7BC",
		topBarBorder:    "#3E283B",
		topBarActiveBG:  "#392437",
		swatches:        [4]string{"#2B1B29", "#EEEBF1", "#A03855", "#46639A"},
	},
	"cloud-indigo": {
		tagline:         "Crisp cloud workspace wrapped in muted royal indigo",
		canvasBG:        "#ECEFF8",
		surface:         "#FFFFFF",
		raised:          "#F4F6FC",
		border:          "#D4DBEC",
		selection:       "#E0E3FA",
		accentSecondary: "#0D9468",
		sidebarBG:       "#212B4A",
		sidebarSurface:  "#2B375E",
		sidebarFG:       "#EDF1FC",
		sidebarMuted:    "#A6B3D6",
		sidebarBorder:   "#344370",
		sidebarActiveBG: "#2F3E6B",
		sidebarAccent:   "#8B95FF",
		sidebarIsLight:  false,
		railBG:          "#192038",
		railFG:          "#B0BCE0",
		railActiveBG:    "#2B375E",
		topBarBG:        "#1D2642",
		topBarFG:        "#F1F4FD",
		topBarMuted:     "#A3B0D4",
		topBarBorder:    "#2F3D66",
		topBarActiveBG:  "#2B385F",
		swatches:        [4]string{"#212B4A", "#ECEFF8", "#4338CA", "#0D9468"},
	},
	"midnight-amber": {
		tagline:         "Midnight navy canvas paired with warm espresso chrome",
		canvasBG:        "#0E131F",
		surface:         "#161E2E",
		raised:          "#1E283C",
		border:          "#2B3852",
		selection:       "#2B354D",
		accentSecondary: "#6BB6F7",
		sidebarBG:       "#201C18",
		sidebarSurface:  "#2A2520",
		sidebarFG:       "#F3EDE4",
		sidebarMuted:    "#B8AEA0",
		sidebarBorder:   "#38312A",
		sidebarActiveBG: "#332C24",
		sidebarAccent:   "#E8A849",
		sidebarIsLight:  false,
		railBG:          "#171412",
		railFG:          "#BFB5A8",
		railActiveBG:    "#2A2520",
		topBarBG:        "#1C1916",
		topBarFG:        "#F6F1EA",
		topBarMuted:     "#B5ABA0",
		topBarBorder:    "#322C26",
		topBarActiveBG:  "#2C2620",
		swatches:        [4]string{"#201C18", "#0E131F", "#E8A849", "#6BB6F7"},
	},
	"obsidian-pine": {
		tagline:         "Calm carbon obsidian framed in dark botanical pine",
		canvasBG:        "#111318",
		surface:         "#1A1D24",
		raised:          "#222630",
		border:          "#313744",
		selection:       "#233731",
		accentSecondary: "#E0BC84",
		sidebarBG:       "#152520",
		sidebarSurface:  "#1D322B",
		sidebarFG:       "#E8F5EF",
		sidebarMuted:    "#9BBBAE",
		sidebarBorder:   "#274138",
		sidebarActiveBG: "#223A32",
		sidebarAccent:   "#68C9A1",
		sidebarIsLight:  false,
		railBG:          "#0E1A16",
		railFG:          "#A5C4B7",
		railActiveBG:    "#1D322B",
		topBarBG:        "#12201B",
		topBarFG:        "#ECF7F2",
		topBarMuted:     "#98B8AB",
		topBarBorder:    "#223A32",
		topBarActiveBG:  "#1E332C",
		swatches:        [4]string{"#152520", "#111318", "#68C9A1", "#E0BC84"},
	},
	"nordic-rust": {
		tagline:         "Nordic indigo ink chrome with cool slate & rust cues",
		canvasBG:        "#171C25",
		surface:         "#222834",
		raised:          "#2B3242",
		border:          "#3A4356",
		selection:       "#363139",
		accentSecondary: "#6BC4D8",
		sidebarBG:       "#141C2C",
		sidebarSurface:  "#1C273D",
		sidebarFG:       "#E8EEF9",
		sidebarMuted:    "#9BB0CE",
		sidebarBorder:   "#263552",
		sidebarActiveBG: "#22304B",
		sidebarAccent:   "#E58569",
		sidebarIsLight:  false,
		railBG:          "#0E1420",
		railFG:          "#A3B7D4",
		railActiveBG:    "#1C273D",
		topBarBG:        "#111826",
		topBarFG:        "#ECF1FA",
		topBarMuted:     "#98ADCB",
		topBarBorder:    "#212E47",
		topBarActiveBG:  "#1D2940",
		swatches:        [4]string{"#141C2C", "#171C25", "#E58569", "#6BC4D8"},
	},
}

func curatedGUIThemes(presets []config.ThemePreset, active string) []daemon.GUIThemeDTO {
	byName := make(map[string]config.ThemePreset, len(presets))
	for _, pr := range presets {
		key := strings.ToLower(strings.TrimSpace(pr.Theme.Name))
		if key == "" || key == "auto" || key == "terminal-default" {
			continue
		}
		byName[key] = pr
	}

	out := make([]daemon.GUIThemeDTO, 0, len(guiContrastThemeOrder)+len(guiMonoThemeOrder)+2)
	seen := make(map[string]bool, 16)

	addByName := func(name, category string) {
		key := strings.ToLower(strings.TrimSpace(name))
		if seen[key] {
			return
		}
		pr, ok := byName[key]
		if !ok {
			return
		}
		seen[key] = true
		dto := themePresetToDTO(pr)
		dto.Category = category
		if category == "mono" {
			switch key {
			case "dodo":
				dto.Label = "Dodo Slate"
				dto.Tagline = "Neutral slate & sky blue"
			case "tokyo-night":
				dto.Label = "Tokyo Night"
				dto.Tagline = "Twilight blue & soft violet"
			case "dodo-paper":
				dto.Label = "Dodo Paper"
				dto.Tagline = "Warm linen & terracotta"
			}
		}
		out = append(out, dto)
	}

	for _, name := range guiContrastThemeOrder {
		addByName(name, "contrast")
	}
	for _, name := range guiMonoThemeOrder {
		addByName(name, "mono")
	}
	// Include any custom user-installed themes.
	for _, pr := range presets {
		if !pr.Custom {
			continue
		}
		addByName(pr.Theme.Name, "mono")
	}
	// Keep an already-active legacy theme visible so switching doesn't orphan it.
	if act := strings.ToLower(strings.TrimSpace(active)); act != "" && !seen[act] && act != "auto" && act != "terminal-default" {
		addByName(act, "mono")
	}
	return out
}

func applyGUIChromeOverlay(dto *daemon.GUIThemeDTO) {
	key := strings.ToLower(strings.TrimSpace(dto.Name))
	if ov, ok := guiContrastOverlays[key]; ok {
		dto.Category = "contrast"
		dto.Tagline = ov.tagline
		dto.CanvasBG = ov.canvasBG
		dto.Surface = ov.surface
		dto.Raised = ov.raised
		dto.Border = ov.border
		dto.Selection = ov.selection
		dto.AccentSecondary = ov.accentSecondary
		dto.ChromeBG = ov.topBarBG
		dto.SidebarBG = ov.sidebarBG
		dto.SidebarSurface = ov.sidebarSurface
		dto.SidebarFG = ov.sidebarFG
		dto.SidebarMuted = ov.sidebarMuted
		dto.SidebarBorder = ov.sidebarBorder
		dto.SidebarActiveBG = ov.sidebarActiveBG
		dto.SidebarAccent = ov.sidebarAccent
		dto.SidebarIsLight = ov.sidebarIsLight
		dto.RailBG = ov.railBG
		dto.RailFG = ov.railFG
		dto.RailActiveBG = ov.railActiveBG
		dto.TopBarBG = ov.topBarBG
		dto.TopBarFG = ov.topBarFG
		dto.TopBarMuted = ov.topBarMuted
		dto.TopBarBorder = ov.topBarBorder
		dto.TopBarActiveBG = ov.topBarActiveBG
		dto.Swatches = ov.swatches
		return
	}

	// Derive cohesive monochrome studio chrome tokens for mono/custom themes.
	dto.Category = "mono"
	if dto.Tagline == "" {
		dto.Tagline = dto.Description
	}
	if dto.IsLight {
		dto.CanvasBG = mixHex(dto.Background, dto.Foreground, 0.05)
		dto.RailBG = mixHex(dto.Background, dto.Foreground, 0.08)
		dto.SidebarBG = mixHex(dto.Background, dto.Foreground, 0.04)
		dto.SidebarSurface = mixHex(dto.Background, dto.Foreground, 0.08)
		dto.TopBarBG = mixHex(dto.Background, dto.Foreground, 0.03)
		dto.TopBarActiveBG = mixHex(dto.Background, dto.Foreground, 0.09)
	} else {
		dto.CanvasBG = mixHex(dto.Background, "#000000", 0.22)
		dto.RailBG = mixHex(dto.Background, "#000000", 0.30)
		dto.SidebarBG = mixHex(dto.Background, dto.Foreground, 0.03)
		dto.SidebarSurface = mixHex(dto.Background, dto.Foreground, 0.07)
		dto.TopBarBG = mixHex(dto.Background, dto.Foreground, 0.025)
		dto.TopBarActiveBG = mixHex(dto.Background, dto.Foreground, 0.10)
	}
	dto.SidebarFG = dto.Foreground
	dto.SidebarMuted = dto.Muted
	dto.SidebarBorder = dto.Border
	dto.SidebarActiveBG = dto.Selection
	dto.SidebarAccent = dto.Accent
	dto.SidebarIsLight = dto.IsLight
	dto.RailFG = dto.Muted
	dto.RailActiveBG = dto.Selection
	dto.TopBarFG = dto.Foreground
	dto.TopBarMuted = dto.Muted
	dto.TopBarBorder = dto.Border
	dto.AccentSecondary = dto.Info
	dto.Swatches = [4]string{dto.SidebarBG, dto.CanvasBG, dto.Accent, dto.AccentSecondary}
}
