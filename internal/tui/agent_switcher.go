package tui

import (
	"fmt"
	"strings"

	"dodo/internal/core"
)

// Use the same hook-backed states as the status bar. A detected CLI without
// lifecycle evidence can still be focused, but is never labelled as idle.
func (a *App) openAgentSwitcher(filter string) {
	title := "Agents"
	switch filter {
	case "done":
		title = "Unread completions"
	case "running":
		title = "Working agents"
	}
	var items []ModalItem
	for _, ws := range a.mgr.WorkspaceStatuses() {
		for _, tab := range ws.Tabs {
			for _, p := range tab.Panes {
				if !isAgentPane(p) {
					continue
				}
				if (filter == "done" && !a.attention.unreadDone[p.ID]) || (filter == "running" && !p.Running) {
					continue
				}
				displayState := agentDisplayState(p)
				state, priority := agentStateLabel(displayState)
				label := agentPaneLabel(p)
				parts := []string{ws.Title}
				if len(ws.Tabs) > 1 || !strings.EqualFold(tab.Title, label) {
					parts = append(parts, tab.Label())
				}
				if p.CustomTitle && p.AgentName != "" && !strings.EqualFold(p.AgentName, label) {
					parts = append(parts, p.AgentName)
				}
				if p.Tool != "" && p.Running {
					parts = append(parts, p.Tool)
				}
				if p.Hidden {
					parts = append(parts, "hidden")
				}
				items = append(items, ModalItem{
					Label: label, AgentState: displayState, Detail: strings.Join(parts, a.dotSep()), Badge: state,
					Value:    fmt.Sprintf("%s %s %s", p.AgentName, ws.Branch, p.Ref),
					MRUBoost: priority,
					Action: func() {
						if filter == "done" {
							a.jumpToCompletedAgent(p.ID)
							return
						}
						a.focusAgentPane(p.ID)
					},
				})
			}
		}
	}
	if len(items) == 0 {
		a.Toast("No matching agents")
		return
	}
	if filter != "" && len(items) == 1 {
		items[0].Action()
		return
	}
	a.openModal(&Modal{Title: title, Filterable: true, Items: items, Placeholder: "Find agent, workspace, branch or status", Hint: "Enter Focus   Esc Back"})
}

func isAgentPane(p core.PaneStatus) bool {
	return p.Kind == core.PaneAgent || (p.Kind == core.PaneTerminal && p.AgentName != "")
}

func agentDisplayState(p core.PaneStatus) string {
	if p.State != "" {
		return p.State
	}
	if p.Activity != "" {
		return p.Activity
	}
	return "detected"
}

func agentStateLabel(status string) (string, int) {
	state, priority := "Detected", 0
	switch status {
	case "active":
		state = "Active"
	case "open":
		state = "Open"
	case "blocked":
		state, priority = "Blocked", 5
	case "permission":
		state, priority = "Approval", 5
	case "error":
		state, priority = "Error", 4
	case "running":
		state, priority = "Working", 3
	case "done":
		state, priority = "Done", 2
	case "idle":
		state, priority = "Idle", 1
	}
	return state, priority
}

func agentPaneLabel(p core.PaneStatus) string {
	label := p.Title
	if !p.CustomTitle && p.AgentName != "" {
		label = p.AgentName
	}
	return label
}

func (a *App) focusAgentPane(id int) {
	if !a.focusPaneByID(id, false) {
		a.Toast("Agent pane closed")
	}
}

func (a *App) focusPaneByID(id int, zoom bool) bool {
	// Re-resolve at activation in case the pane was moved or closed.
	target, tabID, pane := a.mgr.FocusPaneByIDIn(id, !a.viewOverride, zoom)
	if target == nil || pane == nil {
		return false
	}
	if a.viewOverride {
		a.viewWSID, a.viewTabID = target.ID, tabID
	}
	a.SyncFocusWithActivePane()
	return true
}
