package config

// ThemePresets returns the full built-in catalog for config lookup
// and auto pairs. UI shortlists do not change the set of valid theme names.
func ThemePresets() []ThemePreset {
	return []ThemePreset{
		// --- Dark themes ---
		{
			Label: "dodo", Description: "Dark · slate & sky blue",
			Theme: Theme{
				Name: "dodo", Background: "#1E1F24", Foreground: "#F6F8FF", Accent: "#8DBEFF",
				Surface: "#23252C", Raised: "#2B2E37", ChromeBG: "#23252C", Selection: "#35445D", Muted: "#C5CDDF", Disabled: "#A9B3C7", Border: "#424653",
				Success: "#94DBB3", Warning: "#F2E09C", Danger: "#FF96A8", Info: "#86D9E2",
				DiffAddBG: "#20332F", DiffAddFG: "#A3E5BA", DiffDelBG: "#38262F", DiffDelFG: "#FFA0B0",
				ANSI: [16]string{
					"#191A20", "#EE8094", "#84CDA0", "#E3D38B", "#83B4F5", "#C4A1F2", "#76CACD", "#E1E6F2",
					"#B8C2D7", "#FF96A8", "#A3E5BA", "#F2E09C", "#9BC9FF", "#D5B9FF", "#94E4E9", "#FDFEFF",
				},
			},
		},
		{
			Label: "Dodo Mint", Description: "Dark · pine & mint",
			Theme: Theme{
				Name: "dodo-mint", Background: "#182320", Foreground: "#F3FFF9", Accent: "#75E3BA",
				Surface: "#1D2A26", Raised: "#253630", ChromeBG: "#1D2A26", Selection: "#2D4C40", Muted: "#C6DAD1", Disabled: "#A6C1B6", Border: "#40584F",
				Success: "#AEE698", Warning: "#F1E29C", Danger: "#FF99A9", Info: "#91CCFF",
				DiffAddBG: "#203B2B", DiffAddFG: "#B2F1AC", DiffDelBG: "#39282D", DiffDelFG: "#FFAAB4",
				ANSI: [16]string{
					"#131D1B", "#EF8594", "#9CD887", "#E4D58D", "#85BEF3", "#CCAAF6", "#69D7B6", "#E1F1E9",
					"#B4CDC2", "#FF99A9", "#B2F1AC", "#F1E29C", "#A0D3FF", "#DFC0FF", "#90EDD1", "#FAFFFC",
				},
			},
		},
		{
			Label: "Dodo Iris", Description: "Dark · charcoal & lilac",
			Theme: Theme{
				Name: "dodo-iris", Background: "#221F2B", Foreground: "#FBF8FF", Accent: "#CCADFF",
				Surface: "#292536", Raised: "#322D41", ChromeBG: "#292536", Selection: "#493B60", Muted: "#D7CEEA", Disabled: "#BAAFD0", Border: "#514961",
				Success: "#91DFB3", Warning: "#F2DF9E", Danger: "#FF97B1", Info: "#91CEFA",
				DiffAddBG: "#203633", DiffAddFG: "#9CE6C8", DiffDelBG: "#402637", DiffDelFG: "#FFABC2",
				ANSI: [16]string{
					"#1A1723", "#F085A0", "#85D5A6", "#E9D28E", "#8FB9FF", "#C39BF2", "#7AD8DA", "#EDE6F8",
					"#C9BEE0", "#FF97B1", "#9CE6C8", "#F2DF9E", "#A6CFFF", "#DCBFFF", "#97E8EB", "#FEFCFF",
				},
			},
		},
		{
			Label: "Dodo Frost", Description: "Dark · deep navy & ice",
			Theme: Theme{
				Name: "dodo-frost", Background: "#14212D", Foreground: "#F2FCFF", Accent: "#73DDF4",
				Surface: "#192937", Raised: "#213444", ChromeBG: "#192937", Selection: "#284960", Muted: "#C3D7E9", Disabled: "#A5BDD0", Border: "#39546A",
				Success: "#96E0AE", Warning: "#F2E19B", Danger: "#FF96A2", Info: "#A6B8FF",
				DiffAddBG: "#193631", DiffAddFG: "#A2EDBF", DiffDelBG: "#392834", DiffDelFG: "#FFABB6",
				ANSI: [16]string{
					"#101C27", "#F08493", "#86D5A8", "#E2D38E", "#8AAEFF", "#C2A7F8", "#65CDE6", "#DFEFFC",
					"#B0CADF", "#FF96A2", "#A2EDBF", "#F2E19B", "#A9C4FF", "#DAC1FF", "#94E9FA", "#FAFFFF",
				},
			},
		},
		{
			Label: "Tokyo Night", Description: "Dark · blue & violet",
			Theme: Theme{
				Name: "tokyo-night", Background: "#1a1b26", Foreground: "#D5DDF8", Accent: "#7aa2f7",
				Success: "#9ece6a", Warning: "#e0af68", Danger: "#f7768e", Info: "#7dcfff",
				DiffAddBG: "#20303b", DiffAddFG: "#9ece6a", DiffDelBG: "#37222c", DiffDelFG: "#f7768e",
				ANSI: [16]string{
					"#15161e", "#f7768e", "#9ece6a", "#e0af68", "#7aa2f7", "#bb9af7", "#7dcfff", "#a9b1d6",
					"#969FC6", "#ff899d", "#9fe044", "#faba4a", "#8db0ff", "#c7a9ff", "#a4daff", "#c0caf5",
				},
			},
		},
		{
			Label: "Dracula", Description: "Dark · purple & pink",
			Theme: Theme{
				Name: "dracula", Background: "#282a36", Foreground: "#f8f8f2", Accent: "#bd93f9",
				Success: "#50fa7b", Warning: "#f1fa8c", Danger: "#ff6e6e", Info: "#8be9fd",
				DiffAddBG: "#1f3a2e", DiffAddFG: "#50fa7b", DiffDelBG: "#442530", DiffDelFG: "#ff8080",
				ANSI: [16]string{
					"#21222c", "#ff5555", "#50fa7b", "#f1fa8c", "#bd93f9", "#ff79c6", "#8be9fd", "#f8f8f2",
					"#7d8cc4", "#ff6e6e", "#69ff94", "#ffffa5", "#d6acff", "#ff92df", "#a4ffff", "#ffffff",
				},
			},
		},
		{
			Label: "Nord", Description: "Dark · arctic blue",
			Theme: Theme{
				Name: "nord", Background: "#2e3440", Foreground: "#eceff4", Accent: "#88c0d0",
				Success: "#a3be8c", Warning: "#ebcb8b", Danger: "#df848c", Info: "#8db1d4",
				DiffAddBG: "#2c3d36", DiffAddFG: "#b5d19d", DiffDelBG: "#432f37", DiffDelFG: "#eb949c",
				ANSI: [16]string{
					"#3b4252", "#d06f79", "#a3be8c", "#ebcb8b", "#81a1c1", "#b48ead", "#88c0d0", "#e5e9f0",
					"#7b88a1", "#df848c", "#b5d19d", "#f0d49c", "#8db1d4", "#c8a5c2", "#9ad0df", "#eceff4",
				},
			},
		},
		{
			Label: "Gruvbox Dark", Description: "Dark · warm earth",
			Theme: Theme{
				Name: "gruvbox-dark", Background: "#282828", Foreground: "#ebdbb2", Accent: "#fabd2f",
				Success: "#b8bb26", Warning: "#fe8019", Danger: "#fb634f", Info: "#83a598",
				DiffAddBG: "#2d3623", DiffAddFG: "#c7ca3c", DiffDelBG: "#422422", DiffDelFG: "#fc7966",
				ANSI: [16]string{
					"#282828", "#fb4934", "#98971a", "#d79921", "#689d9e", "#d3869b", "#689d6a", "#d5c4a1",
					"#928374", "#fb634f", "#b8bb26", "#fabd2f", "#83a598", "#dfa0b0", "#8ec07c", "#ebdbb2",
				},
			},
		},
		{
			Label: "Catppuccin Mocha", Description: "Dark · soothing pastel",
			Theme: Theme{
				Name: "catppuccin-mocha", Background: "#1e1e2e", Foreground: "#DEE3FA", Accent: "#cba6f7",
				Success: "#a6e3a1", Warning: "#f9e2af", Danger: "#f38ba8", Info: "#89b4fa",
				DiffAddBG: "#24372d", DiffAddFG: "#a6e3a1", DiffDelBG: "#3e2431", DiffDelFG: "#f38ba8",
				ANSI: [16]string{
					"#45475a", "#f38ba8", "#a6e3a1", "#f9e2af", "#89b4fa", "#f5c2e7", "#94e2d5", "#bac2de",
					"#A3AAC5", "#f38ba8", "#a6e3a1", "#f9e2af", "#89b4fa", "#f5c2e7", "#94e2d5", "#cdd6f4",
				},
			},
		},
		{
			Label: "One Dark", Description: "Dark · charcoal & sky",
			Theme: Theme{
				Name: "one-dark", Background: "#282c34", Foreground: "#abb2bf", Accent: "#61afef",
				Success: "#98c379", Warning: "#e5c07b", Danger: "#eb7d86", Info: "#56b6c2",
				DiffAddBG: "#26372c", DiffAddFG: "#a5cf87", DiffDelBG: "#3f272c", DiffDelFG: "#f28e96",
				ANSI: [16]string{
					"#282c34", "#e06c75", "#98c379", "#e5c07b", "#61afef", "#c678dd", "#56b6c2", "#abb2bf",
					"#7a8394", "#eb7d86", "#a5cf87", "#ecd092", "#79bef5", "#d492e8", "#6ec7d2", "#dcdfe4",
				},
			},
		},
		{
			Label: "Monokai", Description: "Dark · vivid lime & pink",
			Theme: Theme{
				Name: "monokai", Background: "#272822", Foreground: "#f8f8f2", Accent: "#a6e22e",
				Success: "#a6e22e", Warning: "#e6db74", Danger: "#ff668c", Info: "#66d9ef",
				DiffAddBG: "#2c361d", DiffAddFG: "#b5eb46", DiffDelBG: "#42222c", DiffDelFG: "#ff7a9b",
				ANSI: [16]string{
					"#272822", "#ff6188", "#a6e22e", "#f4bf75", "#66d9ef", "#ae81ff", "#a1efe4", "#f8f8f2",
					"#8f8b75", "#ff7597", "#b8ed4c", "#e6db74", "#7ee3f5", "#c29dff", "#b7f5ec", "#ffffff",
				},
			},
		},
		{
			Label: "Rosé Pine", Description: "Dark · muted pine & rose",
			Theme: Theme{
				Name: "rose-pine", Background: "#191724", Foreground: "#e0def4", Accent: "#ebbcba",
				Success: "#9ccfd8", Warning: "#f6c177", Danger: "#eb6f92", Info: "#c4a7e7",
				DiffAddBG: "#1f3038", DiffAddFG: "#a8d8e0", DiffDelBG: "#3a2130", DiffDelFG: "#f283a3",
				ANSI: [16]string{
					"#26233a", "#eb6f92", "#9ccfd8", "#f6c177", "#6aa8c2", "#c4a7e7", "#ebbcba", "#e0def4",
					"#847f9e", "#f283a3", "#aedbe3", "#f8cf94", "#7db8d1", "#d2baf0", "#f2cdc9", "#f4f2fc",
				},
			},
		},
		{
			Label: "Solarized Dark", Description: "Dark · deep ocean teal",
			Theme: Theme{
				Name: "solarized-dark", Background: "#002b36", Foreground: "#93a1a1", Accent: "#38c2b7",
				Success: "#96ad00", Warning: "#d49f00", Danger: "#f26360", Info: "#4ca3e0",
				DiffAddBG: "#073c36", DiffAddFG: "#a8bf1c", DiffDelBG: "#3c222a", DiffDelFG: "#f77875",
				ANSI: [16]string{
					"#073642", "#f26360", "#96ad00", "#d49f00", "#4ca3e0", "#e268a4", "#38c2b7", "#eee8d5",
					"#6e878e", "#f77875", "#a8bf1c", "#e5b219", "#6ab5eb", "#ec82b7", "#52d4ca", "#fdf6e3",
				},
			},
		},
		{
			Label: "GitHub Dark", Description: "Dark · ink & sky blue",
			Theme: Theme{
				Name: "github-dark", Background: "#0d1117", Foreground: "#e6edf3", Accent: "#58a6ff",
				Success: "#3fb950", Warning: "#d29922", Danger: "#f86860", Info: "#58a6ff",
				DiffAddBG: "#12261e", DiffAddFG: "#56d364", DiffDelBG: "#321a1e", DiffDelFG: "#ff7b72",
				ANSI: [16]string{
					"#161b22", "#f85149", "#3fb950", "#d29922", "#58a6ff", "#bc8cff", "#39c5cf", "#b1bac4",
					"#7d8590", "#ff7b72", "#56d364", "#e3b341", "#79c0ff", "#d2a8ff", "#56d4dd", "#f0f6fc",
				},
			},
		},
		{
			Label: "Evergarden", Description: "Dark · forest moss & sage",
			Theme: Theme{
				Name: "evergarden", Background: "#252b2e", Foreground: "#d6cbb4", Accent: "#b2c98f",
				Success: "#a7c080", Warning: "#dbbc7f", Danger: "#ec8a8c", Info: "#83c092",
				DiffAddBG: "#2c392f", DiffAddFG: "#b5cf8e", DiffDelBG: "#3f292c", DiffDelFG: "#f29b9d",
				ANSI: [16]string{
					"#2e363a", "#e67e80", "#a7c080", "#dbbc7f", "#7fbbb3", "#d699b6", "#83c092", "#d6cbb4",
					"#859289", "#ec8a8c", "#b5cf8e", "#e6ca91", "#93cac2", "#e0adc5", "#96cfa4", "#eae1ce",
				},
			},
		},
		{
			Label: "Catppuccin Macchiato", Description: "Dark · warm lavender pastel",
			Theme: Theme{
				Name: "catppuccin-macchiato", Background: "#24273a", Foreground: "#cad3f5", Accent: "#c6a0f6",
				Success: "#a6da95", Warning: "#eed49f", Danger: "#ed8796", Info: "#8aadf4",
				DiffAddBG: "#283931", DiffAddFG: "#b8e6a8", DiffDelBG: "#3e2632", DiffDelFG: "#f49eab",
				ANSI: [16]string{
					"#494d64", "#ed8796", "#a6da95", "#eed49f", "#8aadf4", "#f5bde6", "#8bd5ca", "#b8c0e0",
					"#8087a2", "#f49eab", "#b8e6a8", "#f4e0b5", "#a1bff8", "#f8cef0", "#a3e0d6", "#cad3f5",
				},
			},
		},
		{
			Label: "Catppuccin Frappé", Description: "Dark · muted twilight pastel",
			Theme: Theme{
				Name: "catppuccin-frappe", Background: "#303446", Foreground: "#c6d0f5", Accent: "#ca9ee6",
				Success: "#a6d189", Warning: "#e5c890", Danger: "#e78284", Info: "#8caaee",
				DiffAddBG: "#2f3f36", DiffAddFG: "#bce0a3", DiffDelBG: "#472c36", DiffDelFG: "#f29b9d",
				ANSI: [16]string{
					"#51576d", "#e78284", "#a6d189", "#e5c890", "#8caaee", "#f4b8e4", "#81c8be", "#b5bfe2",
					"#838ba7", "#f29b9d", "#bce0a3", "#edd6a8", "#a4bdf5", "#f8cdf0", "#9ad6ce", "#c6d0f5",
				},
			},
		},
		{
			Label: "Tokyo Night Storm", Description: "Dark · stormy slate & blue",
			Theme: Theme{
				Name: "tokyo-night-storm", Background: "#24283b", Foreground: "#c0caf5", Accent: "#7aa2f7",
				Success: "#9ece6a", Warning: "#e0af68", Danger: "#f7768e", Info: "#7dcfff",
				DiffAddBG: "#243734", DiffAddFG: "#b4e085", DiffDelBG: "#402636", DiffDelFG: "#ff94a8",
				ANSI: [16]string{
					"#414868", "#f7768e", "#9ece6a", "#e0af68", "#7aa2f7", "#bb9af7", "#7dcfff", "#a9b1d6",
					"#737aa2", "#ff8ea3", "#b4e085", "#edc280", "#95b7ff", "#cbb0ff", "#9ce0ff", "#c0caf5",
				},
			},
		},
		{
			Label: "Tokyo Night Moon", Description: "Dark · midnight indigo & sky",
			Theme: Theme{
				Name: "tokyo-night-moon", Background: "#222436", Foreground: "#c8d3f5", Accent: "#82aaff",
				Success: "#c3e88d", Warning: "#ffc777", Danger: "#ff757f", Info: "#86e1fc",
				DiffAddBG: "#263830", DiffAddFG: "#d3f2a6", DiffDelBG: "#422431", DiffDelFG: "#ff949c",
				ANSI: [16]string{
					"#444a73", "#ff757f", "#c3e88d", "#ffc777", "#82aaff", "#c099ff", "#86e1fc", "#a9b8e8",
					"#7a88cf", "#ff949c", "#d3f2a6", "#ffd699", "#9ec0ff", "#d1b3ff", "#a5ebff", "#c8d3f5",
				},
			},
		},
		{
			Label: "Kanagawa Wave", Description: "Dark · sumi ink & autumn gold",
			Theme: Theme{
				Name: "kanagawa-wave", Background: "#1f1f28", Foreground: "#dcd7ba", Accent: "#7e9cd8",
				Success: "#98bb6c", Warning: "#e6c384", Danger: "#e46876", Info: "#7fb4ca",
				DiffAddBG: "#243326", DiffAddFG: "#b0d186", DiffDelBG: "#3d2229", DiffDelFG: "#f08a96",
				ANSI: [16]string{
					"#363646", "#c34043", "#76946a", "#c0a36e", "#7e9cd8", "#957fb8", "#6a9589", "#c8c093",
					"#727169", "#e82424", "#98bb6c", "#e6c384", "#7fb4ca", "#a892cc", "#7aa89f", "#dcd7ba",
				},
			},
		},
		{
			Label: "Kanagawa Dragon", Description: "Dark · charcoal ink & moss",
			Theme: Theme{
				Name: "kanagawa-dragon", Background: "#181616", Foreground: "#c5c9c5", Accent: "#8ba4b0",
				Success: "#87a987", Warning: "#c4b28a", Danger: "#e46876", Info: "#8ea4a2",
				DiffAddBG: "#202e23", DiffAddFG: "#a3c4a3", DiffDelBG: "#3a1e22", DiffDelFG: "#f08a96",
				ANSI: [16]string{
					"#282727", "#c4746e", "#8a9a7b", "#c4b28a", "#8ba4b0", "#a292a3", "#8ea4a2", "#c8c093",
					"#737c73", "#e46876", "#87a987", "#e6c384", "#7fb4ca", "#b39eb5", "#9bb5b3", "#dcd7ba",
				},
			},
		},
		{
			Label: "Rosé Pine Moon", Description: "Dark · dusk indigo & iris",
			Theme: Theme{
				Name: "rose-pine-moon", Background: "#232136", Foreground: "#e0def4", Accent: "#ea9a97",
				Success: "#9ccfd8", Warning: "#f6c177", Danger: "#eb6f92", Info: "#c4a7e7",
				DiffAddBG: "#22343c", DiffAddFG: "#b5e0e8", DiffDelBG: "#412333", DiffDelFG: "#f590ac",
				ANSI: [16]string{
					"#393552", "#eb6f92", "#9ccfd8", "#f6c177", "#6fb1c9", "#c4a7e7", "#ea9a97", "#e0def4",
					"#817c9c", "#f590ac", "#b5e0e8", "#fad298", "#8bc6dc", "#d6c0f0", "#f2b5b2", "#f0eefc",
				},
			},
		},
		{
			Label: "Everforest Dark", Description: "Dark · warm forest & sage",
			Theme: Theme{
				Name: "everforest-dark", Background: "#2d353b", Foreground: "#d3c6aa", Accent: "#a7c080",
				Success: "#a7c080", Warning: "#dbbc7f", Danger: "#e67e80", Info: "#7fbbb3",
				DiffAddBG: "#314233", DiffAddFG: "#bdd698", DiffDelBG: "#482c31", DiffDelFG: "#f0999b",
				ANSI: [16]string{
					"#475258", "#e67e80", "#a7c080", "#dbbc7f", "#7fbbb3", "#d699b6", "#83c092", "#d3c6aa",
					"#859289", "#f0999b", "#bdd698", "#e8cd97", "#99cfc8", "#e3b0c9", "#9bd4a9", "#e6dec8",
				},
			},
		},
		{
			Label: "Ayu Dark", Description: "Dark · deep obsidian & amber",
			Theme: Theme{
				Name: "ayu-dark", Background: "#0b0e14", Foreground: "#bfbdb6", Accent: "#e6b450",
				Success: "#aad94c", Warning: "#ffb454", Danger: "#f07178", Info: "#59c2ff",
				DiffAddBG: "#1a2a19", DiffAddFG: "#bfe86c", DiffDelBG: "#341920", DiffDelFG: "#f79298",
				ANSI: [16]string{
					"#1e232b", "#f07178", "#aad94c", "#ffb454", "#59c2ff", "#d2a6ff", "#95e6cb", "#bfbdb6",
					"#6c7380", "#ff8f96", "#c0eb6a", "#ffc87a", "#7dd1ff", "#e0bfff", "#b3f0db", "#e6e4dc",
				},
			},
		},
		{
			Label: "Ayu Mirage", Description: "Dark · slate twilight & gold",
			Theme: Theme{
				Name: "ayu-mirage", Background: "#1f2430", Foreground: "#cccac2", Accent: "#ffcc66",
				Success: "#d5ff80", Warning: "#ffd173", Danger: "#f28779", Info: "#73d0ff",
				DiffAddBG: "#283629", DiffAddFG: "#e0ff9e", DiffDelBG: "#3f2629", DiffDelFG: "#faa498",
				ANSI: [16]string{
					"#333b4d", "#f28779", "#bae67e", "#ffd173", "#73d0ff", "#dfbfff", "#95e6cb", "#cccac2",
					"#707a8c", "#faa498", "#d5ff80", "#ffdf99", "#94dcff", "#ebd4ff", "#b3f0db", "#eceae2",
				},
			},
		},
		{
			Label: "Vesper", Description: "Dark · minimal black & warm peach",
			Theme: Theme{
				Name: "vesper", Background: "#101010", Foreground: "#e6e6e6", Accent: "#ffc799",
				Success: "#99ffe4", Warning: "#ffc799", Danger: "#ff8080", Info: "#a0c4ff",
				DiffAddBG: "#162d27", DiffAddFG: "#b5ffeb", DiffDelBG: "#361a1a", DiffDelFG: "#ffa3a3",
				ANSI: [16]string{
					"#282828", "#ff8080", "#99ffe4", "#ffc799", "#8ab4f8", "#d4a8ff", "#7de2d1", "#d4d4d4",
					"#7e7e7e", "#ffa3a3", "#b8ffed", "#ffd8b8", "#a8c7ff", "#e3c2ff", "#9eece0", "#ffffff",
				},
			},
		},
		{
			Label: "Nightfox", Description: "Dark · deep navy & cobalt",
			Theme: Theme{
				Name: "nightfox", Background: "#192330", Foreground: "#cdcecf", Accent: "#719cd6",
				Success: "#81b29a", Warning: "#dbc074", Danger: "#df6070", Info: "#63cdcf",
				DiffAddBG: "#1e332e", DiffAddFG: "#9ecbb5", DiffDelBG: "#3c1f28", DiffDelFG: "#ee8290",
				ANSI: [16]string{
					"#393b44", "#df6070", "#81b29a", "#dbc074", "#719cd6", "#9d79d6", "#63cdcf", "#dfdfe0",
					"#738091", "#ee8290", "#9ecbb5", "#e8d18e", "#8eb3e6", "#b698e6", "#83dce0", "#f0f0f2",
				},
			},
		},
		{
			Label: "Carbonfox", Description: "Dark · IBM carbon & violet",
			Theme: Theme{
				Name: "carbonfox", Background: "#161616", Foreground: "#f2f4f8", Accent: "#be95ff",
				Success: "#42be65", Warning: "#f1c21b", Danger: "#ee5396", Info: "#78a9ff",
				DiffAddBG: "#173022", DiffAddFG: "#6fdc8c", DiffDelBG: "#3a1929", DiffDelFG: "#ff7eb6",
				ANSI: [16]string{
					"#282828", "#ee5396", "#42be65", "#f1c21b", "#78a9ff", "#be95ff", "#3ddbd9", "#dfdfe0",
					"#767676", "#ff7eb6", "#6fdc8c", "#f7d45c", "#a6c8ff", "#d4bbff", "#78eceb", "#ffffff",
				},
			},
		},
		{
			Label: "Flexoki Dark", Description: "Dark · inky paper & warm ochre",
			Theme: Theme{
				Name: "flexoki-dark", Background: "#100f0f", Foreground: "#cecdc3", Accent: "#da702c",
				Success: "#879a39", Warning: "#d0a215", Danger: "#d14d41", Info: "#4385be",
				DiffAddBG: "#202917", DiffAddFG: "#a7bc52", DiffDelBG: "#361a18", DiffDelFG: "#e87066",
				ANSI: [16]string{
					"#282726", "#d14d41", "#879a39", "#d0a215", "#4385be", "#ce5d97", "#3aa99f", "#cecdc3",
					"#878580", "#e87066", "#a7bc52", "#e3ba3b", "#66a3d6", "#e084b3", "#5ec4bb", "#f2f0e5",
				},
			},
		},
		{
			Label: "Synthwave '84", Description: "Dark · neon magenta & cyan",
			Theme: Theme{
				Name: "synthwave-84", Background: "#262335", Foreground: "#f0eff1", Accent: "#ff7edb",
				Success: "#72f1b8", Warning: "#fede5d", Danger: "#fe4450", Info: "#36f9f6",
				DiffAddBG: "#1e3a34", DiffAddFG: "#99f7cc", DiffDelBG: "#452030", DiffDelFG: "#ff7580",
				ANSI: [16]string{
					"#3d3854", "#fe4450", "#72f1b8", "#fede5d", "#36f9f6", "#ff7edb", "#36f9f6", "#e4e2ea",
					"#848bbd", "#ff7580", "#99f7cc", "#ffea8a", "#72fbf9", "#ffa6e6", "#72fbf9", "#ffffff",
				},
			},
		},
		{
			Label: "Oxocarbon Dark", Description: "Dark · IBM carbon & electric cyan",
			Theme: Theme{
				Name: "oxocarbon-dark", Background: "#161616", Foreground: "#f2f4f8", Accent: "#3ddbd9",
				Success: "#42be65", Warning: "#f1c21b", Danger: "#ee5396", Info: "#78a9ff",
				DiffAddBG: "#162e20", DiffAddFG: "#6fdc8c", DiffDelBG: "#3a1929", DiffDelFG: "#ff7eb6",
				ANSI: [16]string{
					"#262626", "#ee5396", "#42be65", "#f1c21b", "#78a9ff", "#be95ff", "#3ddbd9", "#dde1e6",
					"#787878", "#ff7eb6", "#6fdc8c", "#f7d45c", "#a6c8ff", "#d4bbff", "#82cfff", "#ffffff",
				},
			},
		},
		// --- Light themes ---
		{
			Label: "dodo Paper", Description: "Light · warm linen & terracotta",
			Theme: Theme{
				Name: "dodo-paper", Background: "#F7F3EC", Foreground: "#241F1C", Accent: "#A84318",
				Success: "#1C6E3E", Warning: "#944B06", Danger: "#B52626", Info: "#1B5899",
				DiffAddBG: "#E2F0E5", DiffAddFG: "#155730", DiffDelBG: "#F6E0DF", DiffDelFG: "#981D1D",
				ANSI: [16]string{
					"#241F1C", "#B52626", "#1C6E3E", "#8F4D00", "#1B5899", "#83388A", "#0F6B6B", "#5E564F",
					"#6B635B", "#9E1F1F", "#155E34", "#7A4000", "#144982", "#6E2B75", "#0A5959", "#3B342F",
				},
			},
		},
		{
			Label: "GitHub Light", Description: "Light · white & blue",
			Theme: Theme{
				Name: "github-light", Background: "#ffffff", Foreground: "#24292e", Accent: "#0969da",
				Success: "#1a7f37", Warning: "#9a6700", Danger: "#cf222e", Info: "#0969da",
				DiffAddBG: "#dafbe1", DiffAddFG: "#116329", DiffDelBG: "#ffebe9", DiffDelFG: "#a40e26",
				ANSI: [16]string{
					"#24292f", "#cf222e", "#1a7f37", "#9a6700", "#0969da", "#8250df", "#1b7c83", "#57606a",
					"#5F6771", "#a40e26", "#116329", "#7d4e00", "#0550ae", "#6639ba", "#156369", "#32383f",
				},
			},
		},
		{
			Label: "Catppuccin Latte", Description: "Light · soft pastel",
			Theme: Theme{
				Name: "catppuccin-latte", Background: "#eff1f5", Foreground: "#4c4f69", Accent: "#7c2ee6",
				Success: "#2b7320", Warning: "#925700", Danger: "#c20f35", Info: "#1957d4",
				DiffAddBG: "#dcefd8", DiffAddFG: "#215c18", DiffDelBG: "#f6dce2", DiffDelFG: "#a30c2c",
				ANSI: [16]string{
					"#4c4f69", "#c20f35", "#2b7320", "#8c5300", "#1957d4", "#8839ef", "#0f707c", "#5c5f77",
					"#656880", "#a60d2d", "#225e18", "#754400", "#1347b0", "#6f26cf", "#0b5c66", "#3b3e54",
				},
			},
		},
		{
			Label: "Tokyo Night Day", Description: "Light · cool mist & cobalt",
			Theme: Theme{
				Name: "tokyo-night-day", Background: "#e1e2e7", Foreground: "#2b4d9b", Accent: "#1d55b8",
				Success: "#346816", Warning: "#7d5406", Danger: "#b51d3f", Info: "#005e85",
				DiffAddBG: "#cfe2cc", DiffAddFG: "#26520e", DiffDelBG: "#ebd0d7", DiffDelFG: "#991734",
				ANSI: [16]string{
					"#2b4d9b", "#b51d3f", "#346816", "#7d5406", "#1d55b8", "#7038a8", "#005e85", "#4c5a8a",
					"#586387", "#991734", "#28540f", "#664304", "#154396", "#5c2b8c", "#004c6e", "#2b4d9b",
				},
			},
		},
		{
			Label: "Gruvbox Light", Description: "Light · warm parchment",
			Theme: Theme{
				Name: "gruvbox-light", Background: "#fbf1c7", Foreground: "#3c3836", Accent: "#af3a03",
				Success: "#585c04", Warning: "#945802", Danger: "#9d0006", Info: "#076678",
				DiffAddBG: "#e7eac0", DiffAddFG: "#464903", DiffDelBG: "#f5d8c8", DiffDelFG: "#880005",
				ANSI: [16]string{
					"#3c3836", "#9d0006", "#585c04", "#945802", "#076678", "#8f3f71", "#2e6d4b", "#5c544e",
					"#6b6159", "#850005", "#474a03", "#7a4700", "#055261", "#78325d", "#24573c", "#3c3836",
				},
			},
		},
		{
			Label: "Rosé Pine Dawn", Description: "Light · warm rose paper",
			Theme: Theme{
				Name: "rose-pine-dawn", Background: "#faf4ed", Foreground: "#575279", Accent: "#9a435d",
				Success: "#23627a", Warning: "#91580b", Danger: "#a63856", Info: "#684b8f",
				DiffAddBG: "#dfecee", DiffAddFG: "#1b5064", DiffDelBG: "#f5dfe4", DiffDelFG: "#8f2c47",
				ANSI: [16]string{
					"#575279", "#a63856", "#23627a", "#91580b", "#286983", "#684b8f", "#9a435d", "#665f82",
					"#716a8c", "#8f2c47", "#1b5064", "#784708", "#1e556b", "#553b78", "#80344c", "#423e5e",
				},
			},
		},
		{
			Label: "Solarized Light", Description: "Light · sand & cyan",
			Theme: Theme{
				Name: "solarized-light", Background: "#fdf6e3", Foreground: "#41575e", Accent: "#1764a3",
				Success: "#586600", Warning: "#8a6200", Danger: "#bd2320", Info: "#1764a3",
				DiffAddBG: "#e8eed0", DiffAddFG: "#465200", DiffDelBG: "#f7ded8", DiffDelFG: "#9e1c19",
				ANSI: [16]string{
					"#073642", "#bd2320", "#586600", "#8a6200", "#1764a3", "#a82464", "#126e68", "#536970",
					"#5d737a", "#9e1c19", "#465200", "#735100", "#115187", "#8f1b53", "#0c5954", "#364b52",
				},
			},
		},
		{
			Label: "Everforest Light", Description: "Light · soft parchment & pine",
			Theme: Theme{
				Name: "everforest-light", Background: "#fdf6e3", Foreground: "#4c565c", Accent: "#537a00",
				Success: "#537a00", Warning: "#8f6500", Danger: "#b83034", Info: "#246c8a",
				DiffAddBG: "#e4edd1", DiffAddFG: "#416100", DiffDelBG: "#f7dede", DiffDelFG: "#992428",
				ANSI: [16]string{
					"#4c565c", "#b83034", "#537a00", "#8f6500", "#246c8a", "#9c406f", "#277052", "#5d686e",
					"#69757b", "#992428", "#416100", "#755200", "#1b5670", "#82315b", "#1d5940", "#3a4247",
				},
			},
		},
		{
			Label: "Kanagawa Lotus", Description: "Light · washi paper & indigo",
			Theme: Theme{
				Name: "kanagawa-lotus", Background: "#f2ecbc", Foreground: "#434357", Accent: "#3d5594",
				Success: "#4c6626", Warning: "#8a5a00", Danger: "#b5333d", Info: "#3b6b7a",
				DiffAddBG: "#dfe8bf", DiffAddFG: "#3a501b", DiffDelBG: "#f2d6d2", DiffDelFG: "#94242d",
				ANSI: [16]string{
					"#434357", "#b5333d", "#4c6626", "#8a5a00", "#3d5594", "#78498a", "#3b6b7a", "#5c5c70",
					"#68687d", "#94242d", "#3a501b", "#704800", "#2e4278", "#613870", "#2d5561", "#313142",
				},
			},
		},
		{
			Label: "Ayu Light", Description: "Light · crisp alabaster & tangerine",
			Theme: Theme{
				Name: "ayu-light", Background: "#fafafa", Foreground: "#4c5560", Accent: "#b55200",
				Success: "#4f7a00", Warning: "#966000", Danger: "#c42b33", Info: "#186ba8",
				DiffAddBG: "#e3f2d5", DiffAddFG: "#3c5e00", DiffDelBG: "#fae0e0", DiffDelFG: "#a32027",
				ANSI: [16]string{
					"#3f4752", "#c42b33", "#4f7a00", "#966000", "#186ba8", "#7d44a8", "#207a64", "#5c6673",
					"#6a7582", "#a32027", "#3c5e00", "#7a4e00", "#12568a", "#66348c", "#17614f", "#2e353d",
				},
			},
		},
		{
			Label: "Flexoki Light", Description: "Light · warm book paper & ink",
			Theme: Theme{
				Name: "flexoki-light", Background: "#fffcf0", Foreground: "#100f0f", Accent: "#9e4915",
				Success: "#4f5e0c", Warning: "#8a6700", Danger: "#af3029", Info: "#205ea6",
				DiffAddBG: "#e7edd1", DiffAddFG: "#3e4a08", DiffDelBG: "#f9dfdc", DiffDelFG: "#8f241e",
				ANSI: [16]string{
					"#100f0f", "#af3029", "#4f5e0c", "#8a6700", "#205ea6", "#a02f6f", "#24736c", "#575653",
					"#666561", "#8f241e", "#3e4a08", "#705300", "#184b87", "#822359", "#1a5c56", "#100f0f",
				},
			},
		},
		{
			Label: "One Light", Description: "Light · clean porcelain & azure",
			Theme: Theme{
				Name: "one-light", Background: "#fafafa", Foreground: "#383a42", Accent: "#2b5fd9",
				Success: "#34783a", Warning: "#946200", Danger: "#c9352b", Info: "#017090",
				DiffAddBG: "#e0f2e2", DiffAddFG: "#265e2b", DiffDelBG: "#fae0de", DiffDelFG: "#a6281f",
				ANSI: [16]string{
					"#383a42", "#c9352b", "#34783a", "#946200", "#2b5fd9", "#8c2294", "#017090", "#5b5e6b",
					"#696c77", "#a6281f", "#265e2b", "#784f00", "#214bb3", "#701878", "#015973", "#23252b",
				},
			},
		},
		{
			Label: "Nord Light", Description: "Light · snow storm & frost",
			Theme: Theme{
				Name: "nord-light", Background: "#eceff4", Foreground: "#2e3440", Accent: "#3b6594",
				Success: "#436e36", Warning: "#8c5c00", Danger: "#a83640", Info: "#29697d",
				DiffAddBG: "#dcead9", DiffAddFG: "#34572a", DiffDelBG: "#f2dce0", DiffDelFG: "#8a2932",
				ANSI: [16]string{
					"#2e3440", "#a83640", "#436e36", "#8c5c00", "#3b6594", "#7e4d7a", "#29697d", "#4c566a",
					"#586378", "#8a2932", "#34572a", "#734b00", "#2d5078", "#663c63", "#1f5363", "#242933",
				},
			},
		},
		// --- Adaptive terminal themes ---
		{
			Label: "Auto", Description: "Follow terminal appearance · auto dark / light",
			Theme: Theme{
				Name: "auto", Mode: "auto", Dark: "dodo", Light: "github-light",
				Background: "#121110", Foreground: "#EDE8E1", Accent: "#E87A48",
			},
		},
		{
			Label: "Terminal Default", Description: "No background · terminal foreground and ANSI palette",
			Theme: Theme{
				Name: "terminal-default", Background: "#121110", Foreground: "#EDE8E1", Accent: "#E87A48",
			},
		},
		{
			Label: "dodo-classic", Description: "Dark · obsidian & terracotta",
			Theme: Theme{
				Name: "dodo-classic", Background: "#121110", Foreground: "#EDE8E1", Accent: "#E87A48",
				Success: "#78C27A", Warning: "#E6B455", Danger: "#E87880", Info: "#73B8F1",
				DiffAddBG: "#1C2D20", DiffAddFG: "#8EDB93", DiffDelBG: "#331D20", DiffDelFG: "#F0888F",
				ANSI: [16]string{
					"#1C1A18", "#E06C75", "#78C27A", "#E6B455", "#73B8F1", "#D48BC4", "#66C2B5", "#D6CFC5",
					"#877F76", "#F0888F", "#8EDB93", "#F2C879", "#93CCF7", "#E5A8D8", "#85D6CA", "#EDE8E1",
				},
			},
		},
		// --- Designer dual-tone contrast themes (GUI studio series) ---
		{
			Label: "Mist & Navy", Description: "Light · porcelain & deep navy",
			Theme: Theme{
				Name: "mist-navy", Background: "#E9EEF6", Foreground: "#182234", Accent: "#2563EB",
				Success: "#157A4B", Warning: "#A35700", Danger: "#C42B3B", Info: "#1668A8",
				DiffAddBG: "#DCF2E6", DiffAddFG: "#115D38", DiffDelBG: "#FAE2E4", DiffDelFG: "#9E1F2D",
				ANSI: [16]string{
					"#182234", "#C42B3B", "#157A4B", "#945000", "#1E56B8", "#7A3EB1", "#0E6B78", "#4E5B70",
					"#5C697E", "#A6202E", "#10603A", "#7A4200", "#174696", "#642E96", "#0A5863", "#24324A",
				},
			},
		},
		{
			Label: "Sand & Forest", Description: "Light · stoneware & pine forest",
			Theme: Theme{
				Name: "sand-forest", Background: "#ECE5DA", Foreground: "#22201C", Accent: "#B54D27",
				Success: "#1D6B4A", Warning: "#985408", Danger: "#B82A2A", Info: "#1C5D8C",
				DiffAddBG: "#DFEFE5", DiffAddFG: "#155438", DiffDelBG: "#F7E1DF", DiffDelFG: "#951F1F",
				ANSI: [16]string{
					"#22201C", "#B82A2A", "#1D6B4A", "#8A4C06", "#1C5D8C", "#833B78", "#176961", "#57524A",
					"#645E55", "#9B2020", "#155438", "#733E04", "#154A70", "#6B2D62", "#11554E", "#33302A",
				},
			},
		},
		{
			Label: "Slate & Terracotta", Description: "Light · architectural slate & clay",
			Theme: Theme{
				Name: "slate-terracotta", Background: "#EFF1F5", Foreground: "#1C212B", Accent: "#BC4F29",
				Success: "#197349", Warning: "#995700", Danger: "#BD2938", Info: "#1B6D7E",
				DiffAddBG: "#DDF0E6", DiffAddFG: "#125937", DiffDelBG: "#F8E0E2", DiffDelFG: "#971E2B",
				ANSI: [16]string{
					"#1C212B", "#BD2938", "#197349", "#8A4E00", "#1D5BA3", "#7F409C", "#1B6D7E", "#505969",
					"#5E6778", "#9D202D", "#125937", "#734100", "#164985", "#683282", "#145766", "#2A3140",
				},
			},
		},
		{
			Label: "Pearl & Plum", Description: "Light · soft pearl & oxblood plum",
			Theme: Theme{
				Name: "pearl-plum", Background: "#F5F3F7", Foreground: "#241D26", Accent: "#A03855",
				Success: "#1B6F4A", Warning: "#975405", Danger: "#B9263D", Info: "#385796",
				DiffAddBG: "#DEF0E7", DiffAddFG: "#145739", DiffDelBG: "#F8DFE4", DiffDelFG: "#961C30",
				ANSI: [16]string{
					"#241D26", "#B9263D", "#1B6F4A", "#894C04", "#385796", "#873873", "#1A6A73", "#5A515E",
					"#685E6C", "#991E32", "#145739", "#723F03", "#2B467A", "#6D2B5D", "#13545C", "#362C3A",
				},
			},
		},
		{
			Label: "Cloud & Indigo", Description: "Light · pure cloud & steel indigo",
			Theme: Theme{
				Name: "cloud-indigo", Background: "#F4F6FB", Foreground: "#1A2033", Accent: "#4338CA",
				Success: "#0F7A55", Warning: "#9C5600", Danger: "#C4273C", Info: "#1D63B8",
				DiffAddBG: "#DBF2EA", DiffAddFG: "#0B5E41", DiffDelBG: "#FAE0E4", DiffDelFG: "#9E1C2E",
				ANSI: [16]string{
					"#1A2033", "#C4273C", "#0F7A55", "#8E4E00", "#1D63B8", "#6D34B5", "#0C6E7A", "#4F5770",
					"#5E6680", "#A41F31", "#0B5E41", "#774100", "#164F94", "#582796", "#085862", "#262F4A",
				},
			},
		},
		{
			Label: "Midnight & Amber", Description: "Dark · nocturne navy & muted amber",
			Theme: Theme{
				Name: "midnight-amber", Background: "#0E121B", Foreground: "#EDF2FC", Accent: "#EFA94A",
				Success: "#7CD9A3", Warning: "#F3C56B", Danger: "#F77F8E", Info: "#72BCF7",
				DiffAddBG: "#183029", DiffAddFG: "#92E6B5", DiffDelBG: "#381E28", DiffDelFG: "#FF97A4",
				ANSI: [16]string{
					"#192236", "#F07182", "#74CFA0", "#E8B75C", "#6BAEF0", "#C59CF5", "#6CD4D4", "#D5DEF0",
					"#8FA0C2", "#FF8FA0", "#92E6B5", "#F7CE7C", "#8CC4FA", "#D8BAFF", "#8BE6E6", "#F5F8FF",
				},
			},
		},
		{
			Label: "Obsidian & Pine", Description: "Dark · evergreen & smoked carbon",
			Theme: Theme{
				Name: "obsidian-pine", Background: "#121417", Foreground: "#EEF2F7", Accent: "#58CFA5",
				Success: "#86DBA1", Warning: "#E9C478", Danger: "#F48490", Info: "#7DC4F0",
				DiffAddBG: "#1A3129", DiffAddFG: "#9CE8B6", DiffDelBG: "#382026", DiffDelFG: "#FF9BA6",
				ANSI: [16]string{
					"#1D2129", "#EC7784", "#7CD198", "#E3BA68", "#74B8E8", "#C4A0F2", "#62C7B8", "#D7DFE8",
					"#94A0B2", "#FF9BA6", "#9CE8B6", "#F2D18B", "#94CCFA", "#D7BAFA", "#84DEC8", "#F7FAFC",
				},
			},
		},
		{
			Label: "Nordic Ink & Rust", Description: "Dark · fjord slate & copper",
			Theme: Theme{
				Name: "nordic-rust", Background: "#141820", Foreground: "#EEF2F9", Accent: "#E38866",
				Success: "#8BD4A3", Warning: "#ECC578", Danger: "#F5838D", Info: "#73C6DB",
				DiffAddBG: "#1E342C", DiffAddFG: "#A1E3B7", DiffDelBG: "#3C2229", DiffDelFG: "#FF9CA5",
				ANSI: [16]string{
					"#232936", "#EE7782", "#7FCCA0", "#E3BA6A", "#7EB3E6", "#C29FF0", "#68BBD1", "#D8E0EE",
					"#95A2B8", "#FF9CA5", "#A1E3B7", "#F2D28B", "#9AC7F2", "#D5BAFA", "#89D4E8", "#F7F9FC",
				},
			},
		},
		{
			Label: "Bordeaux & Ink", Description: "Dark · velvet plum & indigo slate",
			Theme: Theme{
				Name: "bordeaux-ink", Background: "#10131C", Foreground: "#F2EDF5", Accent: "#EB829D",
				Success: "#78D8A8", Warning: "#F0C674", Danger: "#FF8095", Info: "#84B6F7",
				DiffAddBG: "#173128", DiffAddFG: "#98E8BF", DiffDelBG: "#3B1B2A", DiffDelFG: "#FF9FB0",
				ANSI: [16]string{
					"#171B2C", "#F27B9B", "#78D8A8", "#F0C674", "#84B6F7", "#CF9BF7", "#6CD4D4", "#DDD5E6",
					"#988CA6", "#FF9FB0", "#98E8BF", "#F7D996", "#A6CBFC", "#DFBAFF", "#90E6E6", "#FAF7FC",
				},
			},
		},
		{
			Label: "Cobalt & Clay", Description: "Dark · architectural cobalt & stone",
			Theme: Theme{
				Name: "cobalt-clay", Background: "#141519", Foreground: "#F2EFEA", Accent: "#E87E56",
				Success: "#78D4A4", Warning: "#F2C46D", Danger: "#FA7D82", Info: "#63A4FF",
				DiffAddBG: "#183026", DiffAddFG: "#96E3BC", DiffDelBG: "#3B1F22", DiffDelFG: "#FF9FA3",
				ANSI: [16]string{
					"#201E23", "#FA7D82", "#78D4A4", "#F2C46D", "#63A4FF", "#C69AF5", "#68CBD4", "#DCD6CF",
					"#9B938A", "#FF9FA3", "#96E3BC", "#F7D68F", "#87BAFF", "#D8B8FF", "#8AE0E8", "#FAF8F5",
				},
			},
		},
		{
			Label: "Amethyst & Obsidian", Description: "Dark · linear violet & pure carbon",
			Theme: Theme{
				Name: "amethyst-carbon", Background: "#0F1117", Foreground: "#EEF0F8", Accent: "#9B8AFB",
				Success: "#34D399", Warning: "#FBBF64", Danger: "#FB7185", Info: "#60A5FA",
				DiffAddBG: "#122E27", DiffAddFG: "#6EE7B7", DiffDelBG: "#381B26", DiffDelFG: "#FDA4AF",
				ANSI: [16]string{
					"#171A23", "#FB7185", "#34D399", "#FBBF64", "#60A5FA", "#A78BFA", "#22D3EE", "#D6DAE8",
					"#8E95AD", "#FDA4AF", "#6EE7B7", "#FCD385", "#93C5FD", "#C4B5FD", "#67E8F9", "#F8FAFC",
				},
			},
		},
	}
}
