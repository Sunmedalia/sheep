package tui

import (
	"sort"
	"strings"
)

// defaultGlobalKeybindings returns the default Tier 2 global shortcut map
// (normalized lowercase key name -> workbench command ID).
func defaultGlobalKeybindings() map[string]string {
	return map[string]string{
		"ctrl+space":      "app.prefix",
		"ctrl+q":          "app.quit",
		"alt+q":           "app.quit",
		"ctrl+k":          "app.commands",
		"f1":              "app.commands",
		"ctrl+p":          "app.quickOpen",
		"ctrl+b":          "view.toggleSidebar",
		"alt+a":           "pane.agent",
		"alt+t":           "pane.terminal",
		"alt+d":           "pane.diff",
		"alt+f":           "pane.files",
		"alt+i":           "pane.inbox",
		"alt+g":           "pane.group",
		"alt+n":           "workspace.new",
		"alt+shift+n":     "tab.new",
		"alt+,":           "tab.prev",
		"alt+.":           "tab.next",
		"alt+shift+w":     "tab.close",
		"alt+w":           "pane.close",
		"alt+z":           "view.toggleZoom",
		"alt+p":           "agent.jumpPermission",
		"alt+v":           "pane.splitRight",
		"alt+s":           "pane.splitDown",
		"alt+h":           "pane.focusLeft",
		"alt+left":        "pane.focusLeft",
		"alt+l":           "pane.focusRight",
		"alt+right":       "pane.focusRight",
		"alt+k":           "pane.focusUp",
		"alt+up":          "pane.focusUp",
		"alt+j":           "pane.focusDown",
		"alt+down":        "pane.focusDown",
		"alt+shift+h":     "pane.resizeLeft",
		"alt+shift+left":  "pane.resizeLeft",
		"alt+shift+l":     "pane.resizeRight",
		"alt+shift+right": "pane.resizeRight",
		"alt+shift+k":     "pane.resizeUp",
		"alt+shift+up":    "pane.resizeUp",
		"alt+shift+j":     "pane.resizeDown",
		"alt+shift+down":  "pane.resizeDown",
		"alt+1":           "workspace.1",
		"alt+2":           "workspace.2",
		"alt+3":           "workspace.3",
		"alt+4":           "workspace.4",
		"alt+5":           "workspace.5",
		"alt+6":           "workspace.6",
		"alt+7":           "workspace.7",
		"alt+8":           "workspace.8",
		"alt+9":           "workspace.9",
	}
}

// normalizeKeybindingKey canonicalizes a user-configured keybinding string such
// as "Shift+Alt+N" or "Ctrl+Esc" into normalizeKey's canonical format
// ("ctrl+alt+shift+<key>"). Unrecognized modifiers (e.g. "cmd+k", "super+t",
// "ctr+k") are rejected by returning "" so they cannot silently strip to a bare
// printable key and hijack typing globally.
func normalizeKeybindingKey(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	if s == "+" {
		return "+"
	}
	parts := strings.Split(s, "+")
	var hasCtrl, hasAlt, hasShift bool
	var key string
	for i := 0; i < len(parts); i++ {
		p := strings.TrimSpace(parts[i])
		if i < len(parts)-1 {
			// Handle literal "+" key like "alt++" where trailing split parts are ["", ""].
			if p == "" && i == len(parts)-2 && strings.TrimSpace(parts[len(parts)-1]) == "" {
				key = "+"
				break
			}
			switch p {
			case "ctrl", "control":
				hasCtrl = true
			case "alt", "opt", "option", "meta":
				hasAlt = true
			case "shift":
				hasShift = true
			default:
				return ""
			}
			continue
		}
		if p == "" {
			return ""
		}
		switch p {
		case "ctrl", "control", "alt", "opt", "option", "meta", "shift":
			return ""
		}
		key = p
	}
	switch key {
	case "esc":
		key = "escape"
	case "return":
		key = "enter"
	case "pgup":
		key = "pageup"
	case "pgdn", "pgdown":
		key = "pagedown"
	case "del":
		key = "delete"
	case " ":
		key = "space"
	}
	if key == "" {
		return ""
	}
	var b strings.Builder
	if hasCtrl {
		b.WriteString("ctrl+")
	}
	if hasAlt {
		b.WriteString("alt+")
	}
	if hasShift {
		b.WriteString("shift+")
	}
	b.WriteString(key)
	return b.String()
}

// formatKeybindingBadge formats a normalized key name ("alt+shift+n") for display ("Alt+Shift+N").
func formatKeybindingBadge(key string) string {
	if key == "" {
		return ""
	}
	parts := strings.Split(key, "+")
	for i, p := range parts {
		switch p {
		case "ctrl":
			parts[i] = "Ctrl"
		case "alt":
			parts[i] = "Alt"
		case "shift":
			parts[i] = "Shift"
		case "space":
			parts[i] = "Space"
		case "escape":
			parts[i] = "Esc"
		case "enter":
			parts[i] = "Enter"
		case "tab":
			parts[i] = "Tab"
		case "pageup":
			parts[i] = "PgUp"
		case "pagedown":
			parts[i] = "PgDn"
		default:
			if len(p) == 1 && p[0] >= 'a' && p[0] <= 'z' {
				parts[i] = strings.ToUpper(p)
			} else if strings.HasPrefix(p, "f") && len(p) <= 3 {
				parts[i] = strings.ToUpper(p)
			} else if len(p) > 0 {
				parts[i] = strings.ToUpper(p[:1]) + p[1:]
			}
		}
	}
	return strings.Join(parts, "+")
}

// rebuildKeybindings constructs the active keybinding trie and single-step
// global shortcut lookup table from defaults overlaid with a.cfg.Keybindings,
// returning any rejected user keybinding specs in sorted order.
func (a *App) rebuildKeybindings() []string {
	router := newKeyRouter(a.cfg.Keybindings)
	a.keyRouter = router
	bindings := make(map[string]string, len(router.root.children))
	for k, node := range router.root.children {
		if node != nil && node.entry != nil {
			bindings[k] = node.entry.action
		}
	}
	a.bindings = bindings
	return router.invalidKeys
}

// shortcutBadge returns a formatted display badge for cmdID reflecting active
// user keybinding overrides. If cmdID has no bound key, returns fallback
// (typically a slash command hint like "/settings" or "").
func (a *App) shortcutBadge(cmdID, fallback string) string {
	want := canonicalKeyAction(cmdID)
	var keys []string
	for k, id := range a.bindings {
		if canonicalKeyAction(id) == want {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return fallback
	}
	defs := defaultGlobalKeybindings()
	sort.Slice(keys, func(i, j int) bool {
		// Prefer custom keys over defaults, and concise keys (e.g. ctrl+k over f1, alt+h over alt+left).
		_, iDef := defs[keys[i]]
		_, jDef := defs[keys[j]]
		if iDef != jDef {
			return !iDef
		}
		if len(keys[i]) != len(keys[j]) {
			return len(keys[i]) < len(keys[j])
		}
		return keys[i] < keys[j]
	})
	return formatKeybindingBadge(keys[0])
}

// executeGlobalCommand executes a named Tier 2 global workbench command.
// It returns true if cmdID is a recognized command.
func (a *App) executeGlobalCommand(cmdID string) bool {
	return a.executeKeyAction(cmdID)
}
