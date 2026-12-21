package core

import (
	"strings"

	"dodo/internal/config"
	"dodo/internal/daemon"
)

const guiDefaultThemeName = "mist-navy"

var guiContrastThemeOrder = []string{
	"midnight-amber",
	"obsidian-pine",
	"bordeaux-ink",
	"cobalt-clay",
	"nordic-rust",
	"amethyst-carbon",
	"sand-forest",
	"mist-navy",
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
		tagline:         "Porcelain & Navy — airy porcelain canvas with deep navy chrome",
		canvasBG:        "#E2E8F2",
		surface:         "#F2F5FA",
		raised:          "#E9EEF6",
		border:          "#CDD6E5",
		selection:       "#D5E2F8",
		accentSecondary: "#D97706",
		sidebarBG:       "#131E33",
		sidebarSurface:  "#1B2A47",
		sidebarFG:       "#EAF0FA",
		sidebarMuted:    "#95A9C7",
		sidebarBorder:   "#223456",
		sidebarActiveBG: "#203254",
		sidebarAccent:   "#6EA6FF",
		sidebarIsLight:  false,
		railBG:          "#0E1728",
		railFG:          "#A1B4D2",
		railActiveBG:    "#1D2D4D",
		topBarBG:        "#121C30",
		topBarFG:        "#EEF3FC",
		topBarMuted:     "#95A9C7",
		topBarBorder:    "#203152",
		topBarActiveBG:  "#1F3050",
		swatches:        [4]string{"#131E33", "#E2E8F2", "#2563EB", "#D97706"},
	},
	"sand-forest": {
		tagline:         "Stoneware & Pine — warm stoneware canvas with cedar forest chrome",
		canvasBG:        "#E5DDD0",
		surface:         "#F0EAE0",
		raised:          "#E8E0D4",
		border:          "#CFC5B4",
		selection:       "#E8D6C8",
		accentSecondary: "#1E7557",
		sidebarBG:       "#152520",
		sidebarSurface:  "#1E332D",
		sidebarFG:       "#ECF5F1",
		sidebarMuted:    "#96B3A8",
		sidebarBorder:   "#243E36",
		sidebarActiveBG: "#213932",
		sidebarAccent:   "#E38961",
		sidebarIsLight:  false,
		railBG:          "#0E1A16",
		railFG:          "#9FBBAE",
		railActiveBG:    "#1D322C",
		topBarBG:        "#13221D",
		topBarFG:        "#EFF7F4",
		topBarMuted:     "#96B3A8",
		topBarBorder:    "#223B33",
		topBarActiveBG:  "#1F362F",
		swatches:        [4]string{"#152520", "#E5DDD0", "#B54D27", "#1E7557"},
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
		tagline:         "Nocturne & Amber — warm charcoal chrome over deep abyssal navy",
		canvasBG:        "#0E121B",
		surface:         "#141925",
		raised:          "#1C2232",
		border:          "#283044",
		selection:       "#2E2B2E",
		accentSecondary: "#68B8F8",
		sidebarBG:       "#151314",
		sidebarSurface:  "#1F1C1D",
		sidebarFG:       "#F4EFE9",
		sidebarMuted:    "#ABA29A",
		sidebarBorder:   "#2A2526",
		sidebarActiveBG: "#262122",
		sidebarAccent:   "#EFA94A",
		sidebarIsLight:  false,
		railBG:          "#0F0E0F",
		railFG:          "#B3AAA2",
		railActiveBG:    "#211D1E",
		topBarBG:        "#131112",
		topBarFG:        "#F6F2EC",
		topBarMuted:     "#ABA29A",
		topBarBorder:    "#272223",
		topBarActiveBG:  "#231F20",
		swatches:        [4]string{"#151314", "#0E121B", "#EFA94A", "#68B8F8"},
	},
	"obsidian-pine": {
		tagline:         "Evergreen & Carbon — quiet jade frame on smoked carbon",
		canvasBG:        "#121417",
		surface:         "#181B20",
		raised:          "#21252C",
		border:          "#2E333C",
		selection:       "#1D332C",
		accentSecondary: "#E2B97B",
		sidebarBG:       "#0F1D19",
		sidebarSurface:  "#162A24",
		sidebarFG:       "#EAF5F1",
		sidebarMuted:    "#8FAEA4",
		sidebarBorder:   "#1D352E",
		sidebarActiveBG: "#1A3029",
		sidebarAccent:   "#58CFA5",
		sidebarIsLight:  false,
		railBG:          "#0A1411",
		railFG:          "#97B5AB",
		railActiveBG:    "#152822",
		topBarBG:        "#0D1916",
		topBarFG:        "#EDF7F4",
		topBarMuted:     "#8FAEA4",
		topBarBorder:    "#1B312B",
		topBarActiveBG:  "#182C26",
		swatches:        [4]string{"#0F1D19", "#121417", "#58CFA5", "#E2B97B"},
	},
	"nordic-rust": {
		tagline:         "Fjord Slate & Copper — cool maritime slate with muted copper",
		canvasBG:        "#141820",
		surface:         "#1B202B",
		raised:          "#242A38",
		border:          "#31384A",
		selection:       "#30292B",
		accentSecondary: "#68C9C2",
		sidebarBG:       "#101D26",
		sidebarSurface:  "#172935",
		sidebarFG:       "#E8F1F6",
		sidebarMuted:    "#90AAB8",
		sidebarBorder:   "#1E3442",
		sidebarActiveBG: "#1B2F3C",
		sidebarAccent:   "#E38866",
		sidebarIsLight:  false,
		railBG:          "#0B151C",
		railFG:          "#98B2C0",
		railActiveBG:    "#162733",
		topBarBG:        "#0E1A22",
		topBarFG:        "#ECF4F8",
		topBarMuted:     "#90AAB8",
		topBarBorder:    "#1C313E",
		topBarActiveBG:  "#192C38",
		swatches:        [4]string{"#101D26", "#141820", "#E38866", "#68C9C2"},
	},
	"bordeaux-ink": {
		tagline:         "Velvet Plum & Slate — restrained plum chrome over indigo slate",
		canvasBG:        "#10131C",
		surface:         "#161A26",
		raised:          "#1F2434",
		border:          "#2C3246",
		selection:       "#31202F",
		accentSecondary: "#E9C478",
		sidebarBG:       "#1E131B",
		sidebarSurface:  "#291A25",
		sidebarFG:       "#F5EDF2",
		sidebarMuted:    "#B59BAA",
		sidebarBorder:   "#352230",
		sidebarActiveBG: "#301E2B",
		sidebarAccent:   "#EB829D",
		sidebarIsLight:  false,
		railBG:          "#150D13",
		railFG:          "#BCA2B1",
		railActiveBG:    "#271823",
		topBarBG:        "#1A1017",
		topBarFG:        "#F7EFF4",
		topBarMuted:     "#B59BAA",
		topBarBorder:    "#311F2C",
		topBarActiveBG:  "#2C1C27",
		swatches:        [4]string{"#1E131B", "#10131C", "#EB829D", "#E9C478"},
	},
	"cobalt-clay": {
		tagline:         "Architectural Cobalt & Stone — deep cobalt chrome on warm basalt",
		canvasBG:        "#141519",
		surface:         "#1B1C22",
		raised:          "#24262E",
		border:          "#323540",
		selection:       "#2F2321",
		accentSecondary: "#6BA6FF",
		sidebarBG:       "#111B33",
		sidebarSurface:  "#182647",
		sidebarFG:       "#ECF1FB",
		sidebarMuted:    "#95A6C9",
		sidebarBorder:   "#20325C",
		sidebarActiveBG: "#1D2D53",
		sidebarAccent:   "#E87E56",
		sidebarIsLight:  false,
		railBG:          "#0B1324",
		railFG:          "#9FB0D2",
		railActiveBG:    "#172444",
		topBarBG:        "#0F182E",
		topBarFG:        "#EFF3FC",
		topBarMuted:     "#95A6C9",
		topBarBorder:    "#1D2E54",
		topBarActiveBG:  "#1A294B",
		swatches:        [4]string{"#111B33", "#141519", "#E87E56", "#6BA6FF"},
	},
	"amethyst-carbon": {
		tagline:         "Linear Violet & Carbon — refined twilight violet on pure carbon",
		canvasBG:        "#0F1117",
		surface:         "#151821",
		raised:          "#1E222E",
		border:          "#2C3141",
		selection:       "#26213A",
		accentSecondary: "#4ADEA8",
		sidebarBG:       "#181429",
		sidebarSurface:  "#211C38",
		sidebarFG:       "#F1EEFA",
		sidebarMuted:    "#A69DC2",
		sidebarBorder:   "#2C254A",
		sidebarActiveBG: "#282243",
		sidebarAccent:   "#9B8AFB",
		sidebarIsLight:  false,
		railBG:          "#110E1E",
		railFG:          "#AEA5C9",
		railActiveBG:    "#201B36",
		topBarBG:        "#151124",
		topBarFG:        "#F3F0FC",
		topBarMuted:     "#A69DC2",
		topBarBorder:    "#282144",
		topBarActiveBG:  "#241E3D",
		swatches:        [4]string{"#181429", "#0F1117", "#9B8AFB", "#4ADEA8"},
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
