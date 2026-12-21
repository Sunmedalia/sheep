package tui

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"

	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/terminal"
	"dodo/internal/toolpath"
)

// Launcher navigation belongs to a client, even when two clients share a pane.
type launcherState struct {
	paneID  int
	visible bool
	choice  string
}

type launchTool struct {
	id, label, path string
	workspaceID     int
}

func (a *App) rememberView(id int) {
	if id <= 0 || a.recentViews[0] == id {
		return
	}
	for i, prev := range a.recentViews {
		a.recentViews[i] = id
		if prev == 0 || prev == a.recentViews[0] && i > 0 {
			break
		}
		id = prev
	}
}

func (a *App) toolResolver() *toolpath.Resolver {
	if a.mgr == nil || a.mgr.Backend() == nil {
		return nil
	}
	return a.mgr.Backend().ToolResolver()
}

func probeHookedLaunchTools(root string, extra []string, resolver *toolpath.Resolver, detect func(config.HarnessDetectOptions) []config.ExternalHarnessStatus) []launchTool {
	harnesses := config.LaunchableHarnesses(root, extra, resolver, detect)
	if len(harnesses) == 0 {
		return nil
	}
	out := make([]launchTool, 0, len(harnesses))
	for _, h := range harnesses {
		out = append(out, launchTool{id: h.ID, label: h.Name, path: h.BinaryPath})
	}
	return out
}

// Probe lazily on the daemon host, only when an empty conversation is visible.
// Keep selection by name so a late result cannot change the action under Enter.
func (a *App) discoverLaunchTools() {
	if !a.loopRunning.Load() || a.mgr == nil {
		return
	}
	root := a.activeWorkspaceRoot()
	if a.launchChecked && a.launchRoot == root {
		return
	}
	a.launchChecked, a.launchRoot = true, root
	a.launchTools = nil
	extra := append([]string(nil), a.cfg.ExtraPaths...)
	detect := a.harnessDetectFn
	resolver := a.toolResolver()
	if resolver == nil {
		return
	}
	a.spawnBG(func(ctx context.Context) {
		var found []launchTool
		for _, id := range []string{"claude", "codex", "gemini"} {
			if ctx.Err() != nil {
				return
			}
			result, err := resolver.Resolve(toolpath.ResolveRequest{Primary: toolpath.Candidate{Command: id}, DisallowBatch: true})
			if err == nil && filepath.IsAbs(result.Path) {
				found = append(found, launchTool{id: id, label: terminal.AgentDisplayName(id), path: result.Path})
			}
		}
		seen := map[string]bool{}
		for _, tool := range found {
			seen[tool.id] = true
		}
		hooked := probeHookedLaunchTools(root, extra, resolver, detect)
		for _, tool := range hooked {
			if !seen[tool.id] {
				found = append(found, tool)
			}
		}
		if ctx.Err() == nil {
			a.Post(func() {
				if a.launchRoot == root {
					a.launchTools = found
				}
				if a.activeWorkspaceRoot() == root {
					a.hookedRoot = root
					a.hookedTools = hooked
				}
			})
		}
	})
}

func (a *App) launchChoices() []launchTool {
	rows := append([]launchTool(nil), a.launchTools...)
	rows = append(rows, launchTool{id: "native", label: config.NativeAgentID}, launchTool{id: "shell", label: "Terminal"}, launchTool{id: "workspace", label: "New workspace"}, launchTool{id: "resume", label: "Resume a conversation"})
	if a.recentViews[1] != 0 {
		statuses := a.frameWorkspaceStatuses()
		for _, id := range a.recentViews[1:] {
			for _, ws := range statuses {
				if id != 0 && ws.WorkspaceID == id {
					rows = append(rows, launchTool{id: "ws-" + strconv.Itoa(id), label: "Recent  " + ws.Title, workspaceID: id})
					break
				}
			}
		}
	}
	return rows
}

func (a *App) activateLaunch(tool launchTool, model string) {
	if tool.workspaceID > 0 {
		a.switchWorkspaceByID(tool.workspaceID)
		return
	}
	switch tool.id {
	case "native":
		if model == "" {
			a.openModelPickerModal()
		} else {
			a.SyncFocusWithActivePane()
		}
	case "shell":
		a.newWorkspaceTabWithKind(core.PaneTerminal)
	case "workspace":
		a.openNewWorkspaceModal()
	case "resume":
		a.openSessionsModal()
	default:
		wsID, _ := a.viewScope()
		pane, tabID := a.mgr.NewProgramTabIn(wsID, tool.path, tool.label, !a.viewOverride)
		if pane == nil {
			a.Toast("Could not open " + tool.label)
			return
		}
		if a.viewOverride {
			a.viewTabID = tabID
		}
		a.SyncFocusWithActivePane()
	}
}

func (a *App) welcomeKey(v *agentPaneView, model string, name string) bool {
	if !a.launcher.visible || a.launcher.paneID != v.paneID || v.histSearchActive || a.focus != FocusAgentInput {
		return false
	}
	if name == "up" && a.launcher.choice == "" && len(v.history) > 0 {
		return false
	}
	if name != "up" && name != "down" && name != "enter" {
		a.launcher.choice = ""
		return false
	}
	rows := a.launchChoices()
	idx := -1
	for i, row := range rows {
		if row.id == a.launcher.choice {
			idx = i
		}
	}
	if name == "enter" {
		if idx < 0 {
			return false
		}
		a.launcher.choice = ""
		a.activateLaunch(rows[idx], model)
		return true
	}
	if name == "up" {
		if idx <= 0 {
			idx = len(rows)
		}
		idx--
	} else {
		idx = (idx + 1) % len(rows)
	}
	a.launcher.choice = rows[idx].id
	return true
}

func (a *App) drawAgentWelcome(r core.Rect, snap core.AgentSnapshot, v *agentPaneView, vsPaneID int) {
	if a.modal != nil || r.W < 12 || r.H < 2 {
		return
	}
	active := vsPaneID == a.curView.ActivePaneID
	if snap.TurnActive || len(snap.Permissions) > 0 || len(v.input) > 0 || len(v.attachments) > 0 || v.histSearchActive {
		if active {
			a.launcher.choice = ""
		}
		return
	}
	a.discoverLaunchTools()
	rows := a.launchChoices()
	w := min(39, r.W-2)
	x := r.X + (r.W-w)/2
	y := r.Y + max(0, (r.H-len(rows)-5)/2)
	a.put(x, y, w, a.fit("Start a session", w), a.styles.Base.Bold(true))
	if w >= 31 {
		hint := "Ctrl+K"
		a.put(x+w-displayWidth(hint)-1, y, displayWidth(hint), hint, a.styles.Muted)
		a.registerClick(core.Rect{X: x + w - displayWidth(hint) - 1, Y: y, W: displayWidth(hint), H: 1}, a.openCommandPalette)
	}
	y += 2
	n := min(len(rows), max(0, r.Y+r.H-y-1))
	if n == 0 {
		return
	}
	choice := ""
	if active {
		a.launcher.paneID = vsPaneID
		a.launcher.visible = true
		choice = a.launcher.choice
	}
	first := 0
	for i, row := range rows {
		if row.id == choice {
			first = max(0, i-n+1)
		}
	}

	for _, row := range rows[first : first+n] {
		line := core.Rect{X: x, Y: y, W: w, H: 1}
		st := a.styles.Base
		if row.id == choice {
			st = a.styles.Selection.Bold(true)
			a.fill(line, st)
			a.put(x, y, 1, ">", st.Foreground(a.palette.Accent))
		}
		a.put(x+2, y, w-2, a.fit(row.label, w-2), st)
		var hint string
		switch row.id {
		case "native":
			hint = snap.Model
			if hint == "" {
				hint = "Choose model"
			}
		case "shell":
			hint = "Shell"
		case "workspace":
			hint = "Alt+N"
		case "resume":
			hint = "/resume"
		default:
			if row.path != "" && !strings.EqualFold(row.label, row.id) {
				hint = row.id
			}
		}
		if free := w - displayWidth(row.label) - 5; free >= 6 && hint != "" {
			hint = a.fit(hint, free)
			hintStyle := st.Foreground(a.palette.Muted)
			if row.id == choice {
				hintStyle = st.Foreground(a.palette.Accent)
			}
			a.put(x+w-displayWidth(hint)-1, y, displayWidth(hint), hint, hintStyle)
		}
		a.registerClick(line, func() {
			if !a.focusPane(vsPaneID) {
				return
			}
			a.SyncFocusWithActivePane()
			a.launcher.choice = ""
			a.activateLaunch(row, snap.Model)
		})
		y++
	}
	if y+1 < r.Y+r.H {
		hint := "↑↓ Select   Enter Open"
		if w >= 36 {
			hint += "   Type to chat"
		}
		if a.ascii {
			hint = "Up/Down Select   Enter Open"
		}
		a.put(x, y+1, w, a.fit(hint, w), a.styles.Muted)
	}
}
