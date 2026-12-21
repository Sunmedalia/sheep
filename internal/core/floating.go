package core

import (
	"fmt"
	"strings"
)

// FloatingPane represents a temporary or scratchpad floating terminal overlay
// (comparable to tmux display-popup / Zellij Floating Panes) that runs above
// the workspace canvas without disturbing the BSP split layout.
type FloatingPane struct {
	Pane        *Pane
	Title       string
	WidthPct    int // 20..98, default 84
	HeightPct   int // 20..95, default 78
	Visible     bool
	CloseOnExit bool
}

// PopupOptions configures opening or toggling a workspace floating pane.
type PopupOptions struct {
	WorkspaceID int // 0 = active workspace
	Cmd         string
	Dir         string
	Title       string
	WidthPct    int
	HeightPct   int
	CloseOnExit *bool
	Toggle      bool
	ExtraEnv    []string
}

func clampPopupPct(v, lo, hi, def int) int {
	if v <= 0 {
		return def
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// ActiveFloatingPane returns the active workspace's floating pane when visible.
func (m *WorkspaceManager) ActiveFloatingPane() *FloatingPane {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ws := m.activeWorkspaceLocked()
	if ws == nil || ws.Floating == nil || !ws.Floating.Visible {
		return nil
	}
	cp := *ws.Floating
	return &cp
}

// OpenOrTogglePopup opens, shows, toggles, or replaces the floating popup
// terminal on the target workspace without altering any BSP splits.
func (m *WorkspaceManager) OpenOrTogglePopup(opts PopupOptions) (*FloatingPane, error) {
	m.mu.Lock()
	var ws *Workspace
	if opts.WorkspaceID > 0 {
		for _, cand := range m.workspaces {
			if cand.ID == opts.WorkspaceID {
				ws = cand
				break
			}
		}
	} else {
		ws = m.activeWorkspaceLocked()
	}
	if ws == nil {
		m.mu.Unlock()
		return nil, fmt.Errorf("workspace not found")
	}

	cmdStr := strings.TrimSpace(opts.Cmd)
	// Toggle existing persistent floating pane when no new command was given.
	if opts.Toggle && cmdStr == "" && ws.Floating != nil && ws.Floating.Pane != nil {
		tab := ws.Floating.Pane.ActiveTerminal()
		if tab != nil && !tab.IsExited() {
			ws.Floating.Visible = !ws.Floating.Visible
			cp := *ws.Floating
			m.mu.Unlock()
			m.emitChange()
			return &cp, nil
		}
	}

	// Reuse hidden live scratchpad popup when simply showing without a new cmd.
	if cmdStr == "" && ws.Floating != nil && ws.Floating.Pane != nil {
		tab := ws.Floating.Pane.ActiveTerminal()
		if tab != nil && !tab.IsExited() {
			ws.Floating.Visible = true
			cp := *ws.Floating
			m.mu.Unlock()
			m.emitChange()
			return &cp, nil
		}
	}

	// Replace any existing floating pane.
	var oldPane *Pane
	if ws.Floating != nil && ws.Floating.Pane != nil {
		oldPane = ws.Floating.Pane
	}

	title := strings.TrimSpace(opts.Title)
	if title == "" {
		if cmdStr != "" {
			title = cmdStr
		} else {
			title = "Popup Terminal"
		}
	}
	closeOnExit := true
	if opts.CloseOnExit != nil {
		closeOnExit = *opts.CloseOnExit
	}

	id := m.nextPaneID
	m.nextPaneID++
	p := &Pane{
		ID:        id,
		UID:       NewEntityUID(UIDPrefixPane),
		Kind:      PaneTerminal,
		NextTabID: 1,
	}
	m.spawnTerminalTabWithOptsLocked(ws, p, terminalSpawnOpts{
		Dir:       opts.Dir,
		Title:     title,
		Cmd:       cmdStr,
		DirectCmd: cmdStr != "" && closeOnExit,
		ExtraEnv:  opts.ExtraEnv,
	})
	fp := &FloatingPane{
		Pane:        p,
		Title:       title,
		WidthPct:    clampPopupPct(opts.WidthPct, 25, 98, 84),
		HeightPct:   clampPopupPct(opts.HeightPct, 25, 95, 78),
		Visible:     true,
		CloseOnExit: closeOnExit,
	}
	ws.Floating = fp
	cp := *fp
	m.mu.Unlock()

	if oldPane != nil {
		go closePaneResources(oldPane)
	}
	m.emitChange()
	return &cp, nil
}

// HidePopup hides the floating pane while keeping its PTY running in background.
func (m *WorkspaceManager) HidePopup(wsID int) bool {
	m.mu.Lock()
	ws := m.workspaceByIDOrActiveLocked(wsID)
	if ws == nil || ws.Floating == nil || !ws.Floating.Visible {
		m.mu.Unlock()
		return false
	}
	ws.Floating.Visible = false
	m.mu.Unlock()
	m.emitChange()
	return true
}

// ClosePopup terminates and removes the floating pane on wsID (0 = active).
func (m *WorkspaceManager) ClosePopup(wsID int) bool {
	m.mu.Lock()
	ws := m.workspaceByIDOrActiveLocked(wsID)
	if ws == nil || ws.Floating == nil {
		m.mu.Unlock()
		return false
	}
	old := ws.Floating.Pane
	ws.Floating = nil
	m.mu.Unlock()
	if old != nil {
		go closePaneResources(old)
	}
	m.emitChange()
	return true
}

func (m *WorkspaceManager) workspaceByIDOrActiveLocked(wsID int) *Workspace {
	if wsID <= 0 {
		return m.activeWorkspaceLocked()
	}
	for _, ws := range m.workspaces {
		if ws.ID == wsID {
			return ws
		}
	}
	return nil
}
