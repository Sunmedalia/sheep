package tui

import (
	"fmt"
	"strings"
	"time"
	"unicode"

	"dodo/internal/core"
	"dodo/internal/terminal"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/gdamore/tcell/v3"
)

// normalizeKey converts a tcell.EventKey into a canonical lowercase key name
// like "ctrl+k", "alt+t", "alt+enter", "shift+tab", "escape", "a".
func normalizeKey(e *tcell.EventKey) string {
	k := e.Key()
	m := e.Modifiers()
	name := ""
	switch {
	case k >= tcell.KeyCtrlA && k <= tcell.KeyCtrlZ:
		name = string(rune('a' + k - tcell.KeyCtrlA))
		if m&tcell.ModAlt == 0 || m&tcell.ModCtrl != 0 {
			m |= tcell.ModCtrl
		}
	case k == tcell.KeyRune:
		s := e.Str()
		if len(s) == 1 && s[0] >= 'A' && s[0] <= 'Z' && m&(tcell.ModCtrl|tcell.ModAlt) != 0 {
			m |= tcell.ModShift
		}
		name = strings.ToLower(s)
	case k >= 32 && k < 127:
		if k >= 'A' && k <= 'Z' && m&(tcell.ModCtrl|tcell.ModAlt) != 0 {
			m |= tcell.ModShift
		}
		name = strings.ToLower(string(rune(k)))
	case k == tcell.KeyNUL:
		name = "space"
		m |= tcell.ModCtrl
	case k == tcell.KeyFS:
		name = "\\"
		m |= tcell.ModCtrl
	case k == tcell.KeyGS:
		name = "]"
		m |= tcell.ModCtrl
	case k == tcell.KeyRS:
		name = "^"
		m |= tcell.ModCtrl
	case k == tcell.KeyUS:
		name = "_"
		m |= tcell.ModCtrl
	case k == tcell.KeyBacktab:
		name = "tab"
		m |= tcell.ModShift
	case k == tcell.KeyPgUp:
		name = "pageup"
	case k == tcell.KeyPgDn:
		name = "pagedown"
	case k == tcell.KeyEsc:
		name = "escape"
	case k == tcell.KeyEnter:
		name = "enter"
	case k == tcell.KeyTab:
		name = "tab"
	case k == tcell.KeyBackspace, k == tcell.KeyBackspace2:
		name = "backspace"
	case k == tcell.KeyDelete:
		name = "delete"
	case k == tcell.KeyUp:
		name = "up"
	case k == tcell.KeyDown:
		name = "down"
	case k == tcell.KeyLeft:
		name = "left"
	case k == tcell.KeyRight:
		name = "right"
	case k == tcell.KeyHome:
		name = "home"
	case k == tcell.KeyEnd:
		name = "end"
	default:
		name = strings.ToLower(tcell.KeyNames[k])
	}
	if name == " " {
		name = "space"
	}
	var prefix strings.Builder
	if m&tcell.ModCtrl != 0 {
		prefix.WriteString("ctrl+")
	}
	if m&tcell.ModAlt != 0 {
		prefix.WriteString("alt+")
	}
	if m&tcell.ModShift != 0 {
		prefix.WriteString("shift+")
	}
	return prefix.String() + name
}

// HandleEvent processes a single tcell event on the UI event loop and reports
// whether visible UI state may have changed (dirty == false skips redrawing).
func (a *App) HandleEvent(ev tcell.Event) bool {
	prevColors := a.terminalColors
	a.refreshTerminalTheme()
	dirty := a.terminalColors != prevColors
	switch e := ev.(type) {
	case *tcell.EventResize:
		if a.screen != nil && a.mirror == nil {
			a.screen.Sync()
		}
		dirty = true
	case *tcell.EventPaste:
		ps := a.clientPaste()
		if e.Start() {
			ps.buf.Reset()
			ps.active = true
			ps.overflow = false
		} else if ps.active {
			text := ps.buf.String()
			overflowed := ps.overflow
			ps.buf.Reset()
			ps.active = false
			ps.overflow = false
			a.handlePaste(text, overflowed)
			dirty = true
		}
	case *terminal.EventInputOverflow:
		ps := a.clientPaste()
		if ps.active {
			ps.overflow = true
		} else {
			a.Toast("Input burst overflow — some keystrokes were dropped")
			dirty = true
		}
	case *tcell.EventKey:
		if !e.Pressed() {
			return dirty
		}
		if ps := a.clientPaste(); ps.active {
			a.appendPasteKey(ps, e)
			return dirty
		}
		a.handleKey(e)
		dirty = true
	case *tcell.EventMouse:
		if a.handleMouse(e) {
			dirty = true
		}
	case *tcell.EventFocus:
		if a.handleFocusEvent(e) {
			dirty = true
		}
	}
	a.syncTerminalFocus()
	return dirty
}

func (a *App) handleFocusEvent(e *tcell.EventFocus) bool {
	if a.mirror != nil && a.activeClientID != 0 {
		if c := a.mirror.find(a.activeClientID); c != nil {
			c.focused = e.Focused
		}
	} else {
		a.windowFocused = e.Focused
	}
	dirty := false
	if !e.Focused {
		// Cancel this client's in-flight pointer drags on window focus loss so
		// releases outside the terminal window never leave stale drag state,
		// without interrupting another attached client's active drag.
		owner := a.activeClientID
		if (a.dragSidebar || a.dragDivider != nil || a.dragGroupRailPaneID != 0) && a.dragClientID == owner {
			a.dragSidebar = false
			a.dragDivider = nil
			a.dragGroupRailPaneID = 0
			a.dragClientID = 0
			dirty = true
		}
		if a.dragScrollbar != nil && a.dragScrollbar.clientID == owner {
			a.dragScrollbar = nil
			dirty = true
		}
		if a.dragTab != nil && a.dragTab.clientID == owner {
			a.cancelTabDrag()
			dirty = true
		}
		if a.dragPane != nil && a.dragPane.clientID == owner {
			a.dragPane = nil
			dirty = true
		}
	}
	if e.Focused {
		prevColors := a.terminalColors
		prevScheme := a.terminalScheme
		a.requestTerminalColorProbe()
		a.refreshTerminalTheme()
		branchChanged := a.mgr != nil && a.mgr.RefreshWorkspaceBranches()
		if a.terminalColors != prevColors || a.terminalScheme != prevScheme || a.hasUnreadDoneAttention() || branchChanged {
			dirty = true
		}
	}
	return dirty
}

func singleLinePaste(s string) string {
	s = strings.Trim(s, "\r\n")
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return s
}

func (a *App) clientPaste() *pasteState {
	if a.mirror != nil && a.activeClientID != 0 {
		if c := a.mirror.find(a.activeClientID); c != nil {
			return &c.paste
		}
	}
	return &a.paste
}

func (a *App) appendPasteKey(ps *pasteState, e *tcell.EventKey) {
	var chunk string
	switch e.Key() {
	case tcell.KeyEnter:
		chunk = "\r"
	case tcell.KeyCtrlJ:
		chunk = "\n"
	case tcell.KeyTab:
		chunk = "\t"
	case tcell.KeyRune:
		chunk = e.Str()
	default:
		if s := e.Str(); s != "" {
			chunk = s
		}
	}
	if chunk == "" {
		return
	}
	if ps.buf.Len()+len(chunk) > maxPasteBytes {
		ps.overflow = true
		return
	}
	ps.buf.WriteString(chunk)
}

func normalizePasteNewlines(s string) string {
	if !strings.ContainsRune(s, '\r') {
		return s
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.ReplaceAll(s, "\r", "\n")
}

func sanitizeSingleLinePaste(s string) string {
	s = normalizePasteNewlines(s)
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r == '\n' || r == '\t' {
			b.WriteByte(' ')
			continue
		}
		if unicode.IsControl(r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func (a *App) handlePaste(raw string, overflowed bool) {
	text := normalizePasteNewlines(raw)
	if text == "" {
		if overflowed {
			a.Toast("Large paste truncated (input queue overflow)")
		}
		return
	}

	// Tier 1: Modal overlay takes priority over underlying panes.
	if fm := a.formModal; fm != nil {
		if fm.FocusIdx >= 0 && fm.FocusIdx < len(fm.Fields) {
			f := &fm.Fields[fm.FocusIdx]
			switch f.Kind {
			case FormFieldText:
				if f.input.Insert(text) {
					fm.errMsg = ""
				}
			case FormFieldMultiline:
				if f.mlInsertText(text) {
					fm.errMsg = ""
				}
			}
		}
		if overflowed {
			a.Toast("Large paste truncated at input limit")
		}
		return
	}
	if m := a.modal; m != nil {
		if m.Filterable || m.OnSubmit != nil {
			m.textInput.SyncFrom(m.Input)
			if m.textInput.Insert(text) {
				m.applyTextChange()
			}
		}
		if overflowed {
			a.Toast("Large paste truncated at input limit")
		}
		return
	}

	vs := a.currentView()
	ws := vs.WS
	if ws == nil {
		return
	}
	p := vs.ActivePane
	if p == nil {
		return
	}

	switch a.focus {
	case FocusTerminal:
		if p.Kind != core.PaneTerminal {
			return
		}
		tab := p.ActiveTerminal()
		if tab == nil || tab.IsExited() || text == "" {
			return
		}
		if overflowed {
			a.Toast("Large paste truncated (input overflow) — cancelled for terminal safety")
			return
		}
		tab.VTMu.Lock()
		tab.Scroll = 0
		sent := tab.SendInputLocked(uv.Key{}, strings.ReplaceAll(text, "\n", "\r"))
		tab.VTMu.Unlock()
		if !sent {
			a.Toast("Terminal unavailable or input buffer full — paste cancelled")
		}

	case FocusAgentInput, FocusAgentLog:
		if p.Agent == nil {
			return
		}
		a.focus = FocusAgentInput
		v := a.agentView(p.ID)
		if v.histSearchActive {
			if v.histSearchInput.Insert(text) {
				v.histSearchIdx = 0
				a.refreshHistorySearch(ws, v)
			}
			return
		}
		if !a.tryAttachDraggedPaths(ws, v, text) {
			v.recordUndo(editKindOther)
			v.insertPastedText(text)
			v.histIdx = -1
			v.desiredCol = -1
			a.refreshAgentAutocomplete(ws, v)
		}
		if overflowed {
			a.Toast("Large paste truncated at input limit")
		}

	case FocusDiff:
		if p.Kind != core.PaneDiff {
			return
		}
		v := a.diffView(p.ID)
		singleLine := strings.ReplaceAll(strings.ReplaceAll(text, "\r", " "), "\n", " ")
		switch {
		case v.tab == gitTabChanges && v.filterActive:
			if v.filterInput.Insert(singleLine) {
				v.filterQuery = strings.TrimSpace(v.filterInput.Value())
				v.fileIdx = 0
				v.fileScroll = 0
			}
		case v.tab == gitTabHistory && v.histFilterOn:
			if v.histFilterInput.Insert(singleLine) {
				v.histFilterQuery = strings.TrimSpace(v.histFilterInput.Value())
			}
		case v.tab == gitTabPRs && v.prSearchOn:
			v.prSearchInput.Insert(singleLine)
		case v.tab == gitTabIssues && v.issueSearchOn:
			v.issueSearchInput.Insert(singleLine)
		}

	case FocusFiles:
		v := a.filesView(p.ID)
		if v.filterMode {
			v.filterInput.SyncFrom(v.filter)
			if v.filterInput.Insert(text) {
				v.filter = v.filterInput.Value()
				v.treeIdx = 0
			}
		} else if v.searchMode {
			v.searchInput.SyncFrom(v.searchQuery)
			if v.searchInput.Insert(text) {
				v.searchQuery = v.searchInput.Value()
			}
		}

	case FocusInbox:
		v := a.inboxView(p.ID)
		if v.composing {
			v.composeEditor.SyncFrom(v.composeInput)
			if v.composeEditor.Insert(text) {
				v.composeInput = v.composeEditor.Value()
			}
		} else if v.searching {
			v.searchInput.SyncFrom(v.search)
			if v.searchInput.Insert(text) {
				v.search = v.searchInput.Value()
				v.selected = 0
				v.selectedID = 0
				v.scroll = 0
			}
		}

	case FocusGroupInput, FocusGroupLog:
		a.focus = FocusGroupInput
		v := a.groupView(p.ID)
		if v.railTab == groupRailTabManage && v.railFilterFocus && v.railRect.H > 1 {
			clean := strings.ReplaceAll(strings.ReplaceAll(text, "\r", " "), "\n", " ")
			if rs := []rune(clean); len(rs) > 0 {
				v.railFilter = append(v.railFilter, rs...)
				v.railScroll = 0
				v.railSelected = 0
			}
			break
		}
		if v.histSearchActive {
			if v.histSearchInput.Insert(text) {
				v.histSearchIdx = 0
				a.refreshHistorySearchFor(ws, &v.composerBuffer)
			}
			break
		}
		v.recordUndo(editKindOther)
		v.insertPastedText(text)
		v.histIdx = -1
		v.desiredCol = -1
		a.updateGroupAutocomplete(ws, p, v)
		if overflowed {
			a.Toast("Large paste truncated at input limit")
		}

	case FocusConfig:
		v := a.configView(p.ID)
		if v.edit != nil {
			v.edit.input.SyncFrom(v.edit.value)
			if v.edit.input.Insert(text) {
				v.edit.value = v.edit.input.Value()
				v.edit.errMsg = ""
			}
		} else if cur := v.current(); cur != nil && cur.filtering {
			cur.filterInput.SyncFrom(cur.filter)
			if cur.filterInput.Insert(text) {
				cur.filter = cur.filterInput.Value()
				cur.selected = 0
				cur.scroll = 0
			}
		}
	}
}

func (a *App) clientPrefix() string {
	if a.mirror != nil && a.activeClientID != 0 {
		if c := a.mirror.find(a.activeClientID); c != nil {
			return c.prefix
		}
	}
	return a.prefix
}

func (a *App) setClientPrefix(prefix string) {
	if a.mirror != nil && a.activeClientID != 0 {
		if c := a.mirror.find(a.activeClientID); c != nil {
			c.prefix = prefix
			return
		}
	}
	a.prefix = prefix
}

func (a *App) activePrefix() string {
	if a.mirror != nil {
		return a.mirror.activePrefix()
	}
	return a.prefix
}

func (a *App) activePaneClaimsInlineCtrlP() bool {
	vs := a.currentView()
	if vs.WS == nil || vs.ActivePane == nil {
		return false
	}
	p := vs.ActivePane
	switch a.focus {
	case FocusAgentInput:
		if p.Kind == core.PaneAgent && a.agentView(p.ID).histSearchActive {
			return true
		}
	case FocusGroupInput:
		if p.Kind == core.PaneGroup && a.groupView(p.ID).histSearchActive {
			return true
		}
	case FocusConfig:
		if p.Kind == core.PaneConfig {
			if cur := a.configView(p.ID).current(); cur != nil && cur.filtering {
				return true
			}
		}
	case FocusInbox:
		if p.Kind == core.PaneInbox {
			if a.inboxView(p.ID).searching {
				return true
			}
		}
	}
	return false
}

// normalizeChordStep normalizes a follow-up key pressed after an armed chord prefix.
// Uppercase ASCII letters always map to "shift+<lower>" (regardless of whether the
// terminal attached ModShift), while shifted punctuation drops redundant "shift+"
// so defaults like "ctrl+space>{", "ctrl+space>!", "ctrl+space>shift+s" match reliably.
func normalizeChordStep(e *tcell.EventKey, fallback string) string {
	if e != nil && e.Key() == tcell.KeyRune && e.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) == 0 {
		s := e.Str()
		if len(s) == 1 {
			if s[0] >= 'A' && s[0] <= 'Z' {
				return "shift+" + strings.ToLower(s)
			}
			if s[0] < 'a' || s[0] > 'z' {
				return s
			}
		}
	}
	return fallback
}

func (a *App) hasVisibleFloatingPopup() bool {
	vs := a.currentView()
	return vs.WS != nil && vs.Floating != nil && vs.Floating.Visible && vs.Floating.Pane != nil
}

// handleKey implements the configurable 3-Tier Input Router:
//
//	Tier 1: Modal overlay (blocks everything underneath)
//	Tier 1.5: Visible floating popup overlay (below Modals, above regular panes; chord prefixes still work)
//	Tier 2: Configurable Ghostty-style chord trie & workbench shortcuts
//	        (bypassed in Terminal Locked / Passthrough mode except unlock/send_prefix)
//	Tier 3: Focused pane local input (strictly by FocusTarget)
func (a *App) handleKey(e *tcell.EventKey) {
	if a.sel.active || a.sel.pending || a.sel.dragging {
		a.clearSelection()
	}
	name := normalizeKey(e)
	if name == "escape" {
		if a.dragPane != nil && a.dragPane.clientID == a.activeClientID {
			a.dragPane = nil
			return
		}
		if a.dragTab != nil && a.dragTab.clientID == a.activeClientID {
			a.cancelTabDrag()
			return
		}
	}

	// --- Tier 1: Modal Overlay ---
	if a.formModal != nil {
		a.setClientPrefix("")
		a.setClientLockedPending(nil)
		a.handleFormModalKey(e, name)
		return
	}
	if a.modal != nil {
		a.setClientPrefix("")
		a.setClientLockedPending(nil)
		a.handleModalKey(e, name)
		return
	}

	router := a.keyRouter
	if router == nil {
		router = newKeyRouter(a.cfg.Keybindings)
		a.keyRouter = router
	}
	floatingOpen := a.hasVisibleFloatingPopup()

	// --- Terminal Locked / Passthrough Mode (Zellij / tmux style) ---
	if !floatingOpen && a.focus == FocusTerminal && a.clientTermLocked() {
		pfx := a.clientPrefix()
		if pfx != "" {
			if name == "escape" {
				a.setClientPrefix("")
				a.setClientLockedPending(nil)
				return
			}
			step := normalizeChordStep(e, name)
			steps := append(strings.Split(pfx, ">"), step)
			node := router.lockedRoot.lookup(steps)
			if node == nil && step != name {
				steps = append(strings.Split(pfx, ">"), name)
				node = router.lockedRoot.lookup(steps)
			}
			if node != nil {
				if node.entry != nil && len(node.children) == 0 {
					a.setClientPrefix("")
					a.setClientLockedPending(nil)
					a.executeKeyAction(node.entry.action)
					return
				}
				if len(node.children) > 0 {
					a.setClientPrefix(strings.Join(steps, ">"))
					a.setClientLockedPending(append(a.clientLockedPending(), e))
					return
				}
			}
			// Not an unlock / send_prefix chord: flush held leader key(s) + this key directly to PTY.
			pending := a.clientLockedPending()
			a.setClientPrefix("")
			a.setClientLockedPending(nil)
			for _, pe := range pending {
				a.handleTerminalKey(pe, normalizeKey(pe))
			}
			a.handleTerminalKey(e, name)
			return
		}
		if node := router.lockedRoot.lookup([]string{name}); node != nil {
			if node.entry != nil && len(node.children) == 0 {
				a.executeKeyAction(node.entry.action)
				return
			}
			if len(node.children) > 0 {
				a.setClientPrefix(name)
				a.setClientLockedPending([]*tcell.EventKey{e})
				return
			}
		}
		a.handleTerminalKey(e, name)
		return
	}

	// --- Tier 2a: Armed chord prefix (e.g. Ctrl+Space ...) ---
	if pfx := a.clientPrefix(); pfx != "" {
		if name == "escape" {
			a.setClientPrefix("")
			return
		}
		step := normalizeChordStep(e, name)
		steps := append(strings.Split(pfx, ">"), step)
		node := router.root.lookup(steps)
		if node == nil && step != name {
			steps = append(strings.Split(pfx, ">"), name)
			node = router.root.lookup(steps)
		}
		if node != nil {
			if len(node.children) > 0 && node.entry == nil {
				a.setClientPrefix(strings.Join(steps, ">"))
				return
			}
			if node.entry != nil {
				a.setClientPrefix("")
				a.executeKeyAction(node.entry.action)
				return
			}
		}
		a.setClientPrefix("")
		a.Toast("Unknown prefix key: " + name)
		return
	}

	// --- Tier 1.5: Floating Popup Terminal Overlay ---
	// Allow chord prefix leaders (e.g. Ctrl+Space) to arm even while a floating popup
	// is visible so Ctrl+Space [ (copy mode) and Ctrl+Space P (hide) continue to work.
	if floatingOpen {
		if node := router.root.lookup([]string{name}); node != nil && node.entry == nil && len(node.children) > 0 {
			a.setClientPrefix(name)
			return
		}
		if a.handleFloatingKey(e, name) {
			return
		}
	}

	// --- Tier 2b: Global workbench shortcuts & chord roots ---
	if !(name == "ctrl+p" && a.activePaneClaimsInlineCtrlP()) {
		if node := router.root.lookup([]string{name}); node != nil {
			if node.entry != nil {
				if node.entry.scope != scopeNonTerminal || a.focus != FocusTerminal {
					a.executeKeyAction(node.entry.action)
					return
				}
			} else if len(node.children) > 0 {
				a.setClientPrefix(name)
				return
			}
		}
	}

	// --- Tier 3: Focused Pane Local Input ---
	switch a.focus {
	case FocusSidebar:
		a.handleSidebarKey(e, name)
	case FocusAgentInput, FocusAgentLog:
		a.handleAgentKey(e, name)
	case FocusTerminal:
		a.handleTerminalKey(e, name)
	case FocusDiff:
		a.handleDiffKey(e, name)
	case FocusFiles:
		a.handleFilesKey(e, name)
	case FocusConfig:
		a.handleConfigKey(e, name)
	case FocusInbox:
		a.handleInboxKey(e, name)
	case FocusGroupInput, FocusGroupLog:
		a.handleGroupKey(e, name)
	}
}

func (a *App) jumpToPermission() {
	from := a.currentView()
	ws, tabID, p, perm := a.mgr.JumpToPendingPermissionIn(!a.viewOverride)
	if perm == nil {
		a.Toast("No pending permissions")
		return
	}
	if a.viewOverride && ws != nil {
		a.viewWSID = ws.ID
		if tabID > 0 {
			a.viewTabID = tabID
		}
	}
	a.SyncFocusWithActivePane()
	if p != nil {
		a.rememberNotificationJump(from, p.ID)
	}
	if p != nil && p.Kind == core.PaneTerminal {
		a.Toast(fmt.Sprintf("Permission needed in %s (%s): %s", ws.DisplayTitle(), perm.AgentName, perm.Title))
		return
	}
	a.Toast(fmt.Sprintf("Permission needed in %s: %s (press a/A/r)", ws.DisplayTitle(), perm.Title))
}

func (a *App) handleSidebarKey(e *tcell.EventKey, name string) {
	entries := a.sidebarEntries()
	if a.sidebarIdx >= len(entries) {
		a.sidebarIdx = max(0, len(entries)-1)
	}
	if e != nil && e.Key() == tcell.KeyRune && e.Str() == "G" && e.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) == 0 {
		if len(entries) > 0 {
			a.sidebarIdx = len(entries) - 1
			a.sidebarFollowCursor = true
		}
		return
	}
	if a.sidebarMode == sidebarGroups {
		switch name {
		case "n":
			a.openGroupCreateModal(0)
			return
		case "a":
			a.toggleShowArchivedGroups()
			return
		case "m", "space":
			if a.sidebarIdx >= 0 && a.sidebarIdx < len(entries) {
				a.openGroupMembers(entries[a.sidebarIdx].groupID)
			}
			return
		case "r":
			if a.sidebarIdx >= 0 && a.sidebarIdx < len(entries) {
				e := entries[a.sidebarIdx]
				a.openGroupTopicModal(e.groupID, e.groupName)
			}
			return
		case "x", "delete":
			if a.sidebarIdx >= 0 && a.sidebarIdx < len(entries) {
				e := entries[a.sidebarIdx]
				a.confirmDeleteGroup(e.groupID, e.groupName)
			}
			return
		case "t":
			return
		}
	}
	switch name {
	case "escape":
		a.SyncFocusWithActivePane()
	case "tab":
		a.setSidebarMode((a.sidebarMode + 1) % sidebarModeCount)
	case "backtab", "shift+tab":
		a.setSidebarMode((a.sidebarMode + sidebarModeCount - 1) % sidebarModeCount)
	case "space":
		if a.sidebarIdx >= 0 && a.sidebarIdx < len(entries) {
			e := entries[a.sidebarIdx]
			if !e.isTab && !e.isPane && (e.ws.TabCount > 1 || (len(e.ws.Tabs) == 1 && len(e.ws.Tabs[0].Panes) > 1)) {
				if a.sidebarExpanded == nil {
					a.sidebarExpanded = map[int]bool{}
				}
				a.sidebarExpanded[e.wsID] = !a.sidebarExpanded[e.wsID]
			} else if e.isTab && len(e.tab.Panes) > 1 {
				if a.sidebarTabExpanded == nil {
					a.sidebarTabExpanded = map[sidebarTabKey]bool{}
				}
				k := sidebarTabKey{wsID: e.wsID, tabID: e.tabID}
				a.sidebarTabExpanded[k] = !a.sidebarTabExpanded[k]
			}
		}
	case "p":
		if a.sidebarMode == sidebarSpaces {
			a.toggleSidebarShowPanes()
		}
	case "l", "right":
		if a.sidebarIdx >= 0 && a.sidebarIdx < len(entries) {
			e := entries[a.sidebarIdx]
			if !e.isTab && !e.isPane && (e.ws.TabCount > 1 || (len(e.ws.Tabs) == 1 && len(e.ws.Tabs[0].Panes) > 1)) && !a.sidebarExpanded[e.wsID] {
				if a.sidebarExpanded == nil {
					a.sidebarExpanded = map[int]bool{}
				}
				a.sidebarExpanded[e.wsID] = true
				return
			}
			k := sidebarTabKey{wsID: e.wsID, tabID: e.tabID}
			if e.isTab && len(e.tab.Panes) > 1 && !a.sidebarTabExpanded[k] {
				if a.sidebarTabExpanded == nil {
					a.sidebarTabExpanded = map[sidebarTabKey]bool{}
				}
				a.sidebarTabExpanded[k] = true
				return
			}
		}
		a.SyncFocusWithActivePane()
	case "h", "left":
		if a.sidebarMode != sidebarSpaces {
			a.setSidebarMode((a.sidebarMode + sidebarModeCount - 1) % sidebarModeCount)
			return
		}
		if a.sidebarIdx >= 0 && a.sidebarIdx < len(entries) {
			e := entries[a.sidebarIdx]
			k := sidebarTabKey{wsID: e.wsID, tabID: e.tabID}
			if e.isPane && e.parentHasTabs && a.sidebarTabExpanded[k] {
				delete(a.sidebarTabExpanded, k)
				for i := a.sidebarIdx - 1; i >= 0; i-- {
					if entries[i].isTab && entries[i].wsID == e.wsID && entries[i].tabID == e.tabID {
						a.sidebarIdx = i
						a.sidebarFollowCursor = true
						break
					}
				}
				return
			}
			if e.isTab && a.sidebarTabExpanded[k] {
				delete(a.sidebarTabExpanded, k)
				return
			}
			if a.sidebarExpanded[e.wsID] {
				delete(a.sidebarExpanded, e.wsID)
				for i := a.sidebarIdx; i >= 0; i-- {
					if !entries[i].isTab && !entries[i].isPane && entries[i].wsID == e.wsID {
						a.sidebarIdx = i
						a.sidebarFollowCursor = true
						break
					}
				}
			}
		}
	case "j", "down":
		if a.sidebarIdx+1 < len(entries) {
			a.sidebarIdx++
			a.sidebarFollowCursor = true
		}
	case "k", "up":
		if a.sidebarIdx > 0 {
			a.sidebarIdx--
			a.sidebarFollowCursor = true
		}
	case "g", "home":
		if len(entries) > 0 {
			a.sidebarIdx = 0
			a.sidebarScroll = 0
			a.sidebarFollowCursor = true
		}
	case "G", "shift+g", "end":
		if len(entries) > 0 {
			a.sidebarIdx = len(entries) - 1
			a.sidebarFollowCursor = true
		}
	case "pageup":
		if len(entries) > 0 {
			step := max(1, a.sidebarListRect.H)
			if a.sidebarMode != sidebarSpaces {
				step = max(1, step/2)
			}
			a.sidebarIdx = max(0, a.sidebarIdx-step)
			a.sidebarFollowCursor = true
		}
	case "pagedown":
		if len(entries) > 0 {
			step := max(1, a.sidebarListRect.H)
			if a.sidebarMode != sidebarSpaces {
				step = max(1, step/2)
			}
			a.sidebarIdx = min(len(entries)-1, a.sidebarIdx+step)
			a.sidebarFollowCursor = true
		}
	case "/":
		switch a.sidebarMode {
		case sidebarAgents:
			a.openAgentSwitcher("")
		case sidebarGroups:
			a.openGroupSwitcherModal(0)
		default:
			a.openJumpPaneModal()
		}
	case "enter":
		if a.sidebarIdx >= 0 && a.sidebarIdx < len(entries) {
			e := entries[a.sidebarIdx]
			switch {
			case a.sidebarMode == sidebarGroups:
				a.openGroupPaneWithID(e.groupID)
			case a.sidebarMode == sidebarAgents:
				a.focusAgentPane(e.paneID)
			case e.isPane:
				a.switchWorkspaceTab(e.wsID, e.tabID)
				if e.pane.Hidden {
					a.restorePane(e.paneID)
				} else {
					a.focusPane(e.paneID)
				}
				a.SyncFocusWithActivePane()
			case e.isTab:
				a.switchWorkspaceTab(e.wsID, e.tabID)
			default:
				a.switchWorkspaceByID(e.wsID)
			}
		}
	case "t":
		if a.sidebarIdx >= 0 && a.sidebarIdx < len(entries) {
			a.switchWorkspaceByID(entries[a.sidebarIdx].wsID)
		}
		a.openNewTabPickerModal()
	case "n":
		if a.sidebarMode == sidebarAgents {
			a.openNewTabPickerModal()
			return
		}
		a.openNewWorkspaceModal()
	case "x", "delete":
		if a.sidebarIdx >= 0 && a.sidebarIdx < len(entries) {
			e := entries[a.sidebarIdx]
			switch {
			case e.isPane:
				a.closePane(e.paneID)
			case e.isTab:
				a.closeWorkspaceTab(e.wsID, e.tabID)
			default:
				a.closeWorkspace(e.wsID)
			}
		}
	case "r":
		if a.sidebarIdx >= 0 && a.sidebarIdx < len(entries) {
			e := entries[a.sidebarIdx]
			switch {
			case e.isTab:
				a.switchWorkspaceTab(e.wsID, e.tabID)
				a.openRenameTabModalFor(e.wsID, e.tabID)
			case e.isPane:
				a.openRenamePaneModal(e.paneID)
			default:
				a.openRenameWorkspaceModal(e.wsID)
			}
		}
	}
}

func (a *App) clientMouseBtns() tcell.ButtonMask {
	if a.mirror != nil && a.activeClientID != 0 {
		if c := a.mirror.find(a.activeClientID); c != nil {
			return c.lastMouseBtns
		}
	}
	return a.lastMouseBtns
}

func (a *App) setClientMouseBtns(btns tcell.ButtonMask) {
	if a.mirror != nil && a.activeClientID != 0 {
		if c := a.mirror.find(a.activeClientID); c != nil {
			c.lastMouseBtns = btns
			return
		}
	}
	a.lastMouseBtns = btns
}

func tcellMouseModsToUV(m tcell.ModMask) uv.KeyMod {
	var out uv.KeyMod
	if m&tcell.ModShift != 0 {
		out |= uv.ModShift
	}
	if m&tcell.ModAlt != 0 {
		out |= uv.ModAlt
	}
	if m&tcell.ModCtrl != 0 {
		out |= uv.ModCtrl
	}
	return out
}

const ptyClickButtonsMask = tcell.ButtonPrimary | tcell.ButtonSecondary | tcell.ButtonMiddle

func (a *App) forwardPTYMouseToPane(p *core.Pane, x, y int, btns, prevBtns tcell.ButtonMask, mod tcell.ModMask) bool {
	if p == nil || p.Kind != core.PaneTerminal {
		return false
	}
	tab := p.ActiveTerminal()
	if tab == nil {
		return false
	}
	r := a.paneContentRect(p)
	if r.W <= 0 || r.H <= 0 {
		return false
	}

	tab.VTMu.Lock()
	defer tab.VTMu.Unlock()
	if tab.Exited || tab.Session == nil || !tab.Session.MouseReporting {
		return false
	}

	cx, cy := clampToRect(x, y, r)
	relX := cx - r.X
	relY := cy - r.Y
	uvMod := tcellMouseModsToUV(mod)

	btnMap := []struct {
		mask tcell.ButtonMask
		btn  uv.MouseButton
	}{
		{tcell.ButtonPrimary, uv.MouseLeft},
		{tcell.ButtonSecondary, uv.MouseRight},
		{tcell.ButtonMiddle, uv.MouseMiddle},
	}

	sentEdge := false
	for _, bm := range btnMap {
		wasDown := prevBtns&bm.mask != 0
		isDown := btns&bm.mask != 0
		if isDown && !wasDown {
			tab.Session.Mouse(uv.MouseClickEvent{X: relX, Y: relY, Button: bm.btn, Mod: uvMod})
			sentEdge = true
		} else if !isDown && wasDown {
			tab.Session.Mouse(uv.MouseReleaseEvent{X: relX, Y: relY, Button: bm.btn, Mod: uvMod})
			sentEdge = true
		}
	}
	if !sentEdge {
		heldBtn := uv.MouseNone
		switch {
		case btns&tcell.ButtonPrimary != 0:
			heldBtn = uv.MouseLeft
		case btns&tcell.ButtonSecondary != 0:
			heldBtn = uv.MouseRight
		case btns&tcell.ButtonMiddle != 0:
			heldBtn = uv.MouseMiddle
		}
		tab.Session.Mouse(uv.MouseMotionEvent{X: relX, Y: relY, Button: heldBtn, Mod: uvMod})
	}
	return true
}

func (a *App) handleMouse(e *tcell.EventMouse) bool {
	x, y := e.Position()
	btns := e.Buttons()
	mods := e.Modifiers()
	prevBtns := a.clientMouseBtns()
	a.setClientMouseBtns(btns)
	pressed := btns&tcell.Button1 != 0 && prevBtns&tcell.Button1 == 0
	anyPressed := btns&ptyClickButtonsMask != 0 && prevBtns&ptyClickButtonsMask == 0
	shiftHeld := mods&tcell.ModShift != 0

	// Prevent another attached terminal from disrupting an active drag or selection.
	if (a.dragSidebar || a.dragDivider != nil || a.dragGroupRailPaneID != 0) && a.dragClientID != a.activeClientID {
		return false
	}
	if a.dragScrollbar != nil && a.dragScrollbar.clientID != a.activeClientID {
		return false
	}
	if a.dragTab != nil && a.dragTab.clientID != a.activeClientID {
		return false
	}
	if a.dragPane != nil && a.dragPane.clientID != a.activeClientID {
		return false
	}
	if a.ptyMousePaneID != 0 && a.ptyMouseClientID != a.activeClientID {
		return false
	}
	if (a.sel.pending || a.sel.dragging) && a.sel.clientID != a.activeClientID {
		return false
	}

	// Active sidebar resize drag via the leftmost pane border (clamp within [min, max], or drag past hide threshold to collapse)
	if a.dragSidebar {
		if btns&tcell.Button1 == 0 {
			a.dragSidebar = false
			a.dragClientID = 0
			return true
		}
		screenW := a.topBarRect.W
		if screenW <= 0 && a.screen != nil {
			screenW, _ = a.screen.Size()
		}
		if x <= sidebarHideThreshold {
			changed := a.sidebarOpen || !a.sidebarManual || a.focus == FocusSidebar
			a.sidebarOpen = false
			a.sidebarManual = true
			if a.focus == FocusSidebar {
				a.SyncFocusWithActivePane()
			}
			if a.modal != nil && a.modal.Dropdown && a.modal.projectMode == switchProjects {
				a.dismissAllModals()
				changed = true
			}
			return changed
		}
		maxW := sidebarMaxForScreen(screenW)
		minW := min(sidebarMinWidth, maxW)
		nextW := max(minW, min(maxW, x))
		changed := !a.sidebarOpen || !a.sidebarManual || a.sidebarWidth != nextW
		a.sidebarOpen = true
		a.sidebarManual = true
		a.sidebarWidth = nextW
		return changed
	}

	// Active divider drag
	if a.dragDivider != nil {
		if btns&tcell.Button1 == 0 {
			a.dragDivider = nil
			a.dragClientID = 0
			return true
		}
		prevRatio := a.dragDivider.Ratio
		if a.dragAxis == core.SplitHorizontal && a.dragBounds.W > 2 {
			ratio := float64(x-a.dragBounds.X) / float64(a.dragBounds.W)
			if ratio < 0.15 {
				ratio = 0.15
			}
			if ratio > 0.85 {
				ratio = 0.85
			}
			a.dragDivider.Ratio = ratio
		} else if a.dragAxis == core.SplitVertical && a.dragBounds.H > 2 {
			ratio := float64(y-a.dragBounds.Y) / float64(a.dragBounds.H)
			if ratio < 0.15 {
				ratio = 0.15
			}
			if ratio > 0.85 {
				ratio = 0.85
			}
			a.dragDivider.Ratio = ratio
		}
		return a.dragDivider.Ratio != prevRatio
	}

	// Active group right-sidebar resize drag
	if a.dragGroupRailPaneID != 0 {
		if btns&tcell.Button1 == 0 {
			a.dragGroupRailPaneID = 0
			a.dragClientID = 0
			return true
		}
		v := a.groupViews[a.dragGroupRailPaneID]
		if v == nil {
			a.dragGroupRailPaneID = 0
			a.dragClientID = 0
			return true
		}
		bounds := a.dragGroupRailBounds
		if v.innerRect.W > 0 {
			bounds = v.innerRect
			a.dragGroupRailBounds = bounds
		}
		maxW := groupRailMaxForPane(bounds.W)
		if maxW < groupRailMinWidth {
			return false
		}
		rawW := bounds.X + bounds.W - x
		if rawW <= groupRailHideThreshold {
			changed := v.railOpen || !v.railManual
			v.railOpen = false
			v.railManual = true
			return changed
		}
		nextW := max(groupRailMinWidth, min(maxW, rawW))
		changed := !v.railOpen || !v.railManual || v.railWidth != nextW
		v.railOpen = true
		v.railManual = true
		v.railWidth = nextW
		return changed
	}

	// Active scrollbar thumb drag
	if a.dragScrollbar != nil {
		if btns&tcell.Button1 == 0 {
			a.dragScrollbar = nil
			return true
		}
		sb := a.dragScrollbar.target
		_, thumbH := scrollbarGeometry(sb.rect.H, sb.total, sb.offset, sb.visible)
		trackSpan := max(1, sb.rect.H-thumbH)
		maxOff := max(0, sb.total-sb.visible)
		rel := max(0, min(trackSpan, y-sb.rect.Y-a.dragScrollbar.grabOffset))
		newOff := 0
		if maxOff > 0 {
			newOff = (rel*maxOff + trackSpan/2) / trackSpan
		}
		changed := newOff != sb.offset
		a.dragScrollbar.target.offset = newOff
		sb.onScroll(newOff)
		return changed
	}

	// Active top-bar tab drag: horizontal reorder along top bar, or drag down into canvas to split.
	if a.dragTab != nil {
		if btns&tcell.Button1 == 0 {
			dt := a.dragTab
			a.dragTab = nil
			if !dt.dragging {
				a.switchWorkspaceTab(dt.wsID, dt.tabID)
				return true
			}
			vsNow := a.currentView()
			drop := dt.drop
			if y >= a.canvasRect.Y {
				if vsNow.WS != nil && vsNow.WSID == dt.wsID && vsNow.TabID != dt.tabID && vsNow.ZoomedPaneID == 0 {
					drop = a.computeCanvasDropTarget(vsNow, 0, x, y, false)
				} else {
					drop = paneDropTarget{}
				}
			} else if y < a.canvasRect.Y {
				drop = paneDropTarget{}
			}
			if drop.kind != dropNone {
				a.executeTabDrop(vsNow, dt, drop)
			}
			return true
		}
		dxStart := x - a.dragTab.startX
		if dxStart < 0 {
			dxStart = -dxStart
		}
		dyStart := y - a.dragTab.startY
		if dyStart < 0 {
			dyStart = -dyStart
		}
		if !a.dragTab.dragging && dxStart+dyStart >= 2 {
			a.dragTab.dragging = true
			a.lastChromeAt = time.Time{}
			a.lastPaneHeaderID = 0
		}
		stepDX := x - a.dragTab.curX
		a.dragTab.curX = x
		a.dragTab.curY = y
		if a.dragTab.dragging {
			if y >= a.canvasRect.Y {
				vsNow := a.currentView()
				if vsNow.WS != nil && vsNow.WSID == a.dragTab.wsID && vsNow.TabID != a.dragTab.tabID && vsNow.ZoomedPaneID == 0 {
					a.dragTab.drop = a.computeCanvasDropTarget(vsNow, 0, x, y, false)
				} else {
					a.dragTab.drop = paneDropTarget{}
				}
				return true
			}
			a.dragTab.drop = paneDropTarget{}
			curIdx := -1
			targetIdx := -1
			var firstHit, lastHit *tabDragHit
			for i := range a.tabHits {
				h := &a.tabHits[i]
				if h.wsID != a.dragTab.wsID {
					continue
				}
				if h.tabID == a.dragTab.tabID {
					curIdx = h.index
				}
				if firstHit == nil {
					firstHit = h
				}
				lastHit = h
				if x >= h.rect.X && x < h.rect.X+h.rect.W && h.tabID != a.dragTab.tabID {
					targetIdx = h.index
				}
			}
			if targetIdx < 0 && firstHit != nil && lastHit != nil {
				if x < firstHit.rect.X && firstHit.tabID != a.dragTab.tabID {
					targetIdx = firstHit.index
				} else if x >= lastHit.rect.X+lastHit.rect.W && lastHit.tabID != a.dragTab.tabID {
					targetIdx = lastHit.index
				}
			}
			// Directional gating prevents narrow-vs-wide tab ping-pong oscillation
			// (including vertical pointer jitter with stepDX == 0).
			if targetIdx >= 0 && curIdx >= 0 {
				if (targetIdx > curIdx && stepDX <= 0) || (targetIdx < curIdx && stepDX >= 0) {
					targetIdx = -1
				}
			}
			if targetIdx >= 0 {
				if a.mgr.MoveWorkspaceTab(a.dragTab.wsID, a.dragTab.tabID, targetIdx) {
					a.dragTab.reordered = true
				}
			}
			return true
		}
		return false
	}

	// Active pane title drag: swap (center), split (L/R/T/B edges & 3+ pane root edges),
	// or break/join on top bar.
	if a.dragPane != nil {
		if btns&tcell.Button1 == 0 {
			dp := a.dragPane
			a.dragPane = nil
			if dp.dragging {
				vsNow := a.currentView()
				drop := a.computePaneDropTarget(vsNow, dp, x, y)
				a.executePaneDrop(vsNow, dp, drop)
			}
			return true
		}
		dx := x - a.dragPane.startX
		if dx < 0 {
			dx = -dx
		}
		dy := y - a.dragPane.startY
		if dy < 0 {
			dy = -dy
		}
		if !a.dragPane.dragging && dx+dy >= 2 {
			a.dragPane.dragging = true
			a.lastChromeAt = time.Time{}
			a.lastPaneHeaderID = 0
		}
		moved := x != a.dragPane.curX || y != a.dragPane.curY
		a.dragPane.curX = x
		a.dragPane.curY = y
		if a.dragPane.dragging {
			vsNow := a.currentView()
			if vsNow.WS == nil || vsNow.WSID != a.dragPane.wsID || vsNow.TabID != a.dragPane.tabID || vsNow.ZoomedPaneID != 0 {
				a.dragPane = nil
				return true
			}
			prevDrop := a.dragPane.drop
			drop := a.computePaneDropTarget(vsNow, a.dragPane, x, y)
			a.dragPane.drop = drop
			a.dragPane.targetPaneID = drop.paneID
			return drop != prevDrop || moved || dx+dy >= 2
		}
		return false
	}

	// Active PTY mouse grab: deliver drag & release clamped to pane even if pointer leaves bounds.
	if a.ptyMousePaneID != 0 {
		if ws := a.currentWorkspace(); ws != nil {
			if p := ws.Panes[a.ptyMousePaneID]; p != nil {
				a.forwardPTYMouseToPane(p, x, y, btns, prevBtns, mods)
			}
		}
		if btns&ptyClickButtonsMask == 0 {
			a.ptyMousePaneID = 0
			a.ptyMouseClientID = 0
		}
		return false
	}

	// Active local text drag-selection across any pane.
	if a.sel.pending || a.sel.dragging {
		// Allow wheel scrolling mid-drag to extend logical transcript selection.
		if btns&(tcell.WheelUp|tcell.WheelDown) != 0 && a.sel.logical {
			a.handleMouseWheel(x, y, btns, mods)
			if v := a.agentViews[a.sel.paneID]; v != nil {
				cx, cy := clampToRect(x, y, a.sel.clipRect)
				a.syncLogicalSelectionFocus(v, cx, cy)
			}
			return true
		}
		if btns&tcell.Button1 != 0 {
			prevDragging := a.sel.dragging
			prevFX, prevFY := a.sel.focusX, a.sel.focusY
			prevFLine, prevFCol := a.sel.focusLine, a.sel.focusCol
			a.updateDragSelection(x, y)
			return a.sel.dragging != prevDragging || a.sel.focusX != prevFX || a.sel.focusY != prevFY || a.sel.focusLine != prevFLine || a.sel.focusCol != prevFCol
		}
		a.finishDragSelection()
		return true
	}

	// Ignore clicks/scrolls in the dim margin outside the shared viewport.
	if a.screen != nil {
		vw, vh := a.screen.Size()
		if x < 0 || y < 0 || x >= vw || y >= vh {
			return false
		}
	}

	if a.formModal != nil {
		return a.handleFormModalMouse(e, pressed)
	}
	if m := a.modal; m != nil {
		if btns&tcell.WheelUp != 0 {
			if m.ScrollableBody && len(m.bodyWrapped) > m.bodyViewH && !m.itemRect.Contains(x, y) {
				if m.bodyScroll > 0 {
					m.bodyScroll = max(0, m.bodyScroll-3)
					return true
				}
				return false
			}
			return m.stepSelection(-1)
		}
		if btns&tcell.WheelDown != 0 {
			if m.ScrollableBody && len(m.bodyWrapped) > m.bodyViewH && !m.itemRect.Contains(x, y) {
				maxScroll := len(m.bodyWrapped) - m.bodyViewH
				if m.bodyScroll < maxScroll {
					m.bodyScroll = min(maxScroll, m.bodyScroll+3)
					return true
				}
				return false
			}
			return m.stepSelection(1)
		}
		rightPressed := btns&tcell.ButtonSecondary != 0 && prevBtns&tcell.ButtonSecondary == 0
		if rightPressed && m.mouseSelect && m.itemRect.Contains(x, y) {
			idx := m.firstItem + y - m.itemRect.Y
			if !m.isSelectable(idx) {
				return false
			}
			if m.Visible[idx].OnRightClick != nil {
				m.Selected = idx
				m.notifyHighlight()
				prev := m
				fn := m.Visible[idx].OnRightClick
				a.inModalAction = true
				fn(core.Rect{X: x, Y: y, W: 1, H: 1})
				a.inModalAction = false
				if a.modal != nil && a.modal != prev && !a.modal.NoBack && !prev.Confirm && a.modal.Title != prev.Title {
					a.modalStack = append(a.modalStack, prev)
				}
				return true
			}
		}
		if pressed {
			if !m.rect.Contains(x, y) {
				if m.formOwner != nil {
					a.closeModalOrBack()
					return true
				}
				a.dismissAllModals()
				return true
			}
			if m.mouseSelect && m.itemRect.Contains(x, y) {
				idx := m.firstItem + y - m.itemRect.Y
				if !m.isSelectable(idx) {
					return false
				}
				for _, b := range m.Visible[idx].buttons {
					if b.rect.Contains(x, y) {
						return a.activateModalAction(b.action)
					}
				}
				a.activateModalItem(idx)
				return true
			}
		}
		return false
	}

	// Tier 1.5: Visible floating popup intercepts mouse scroll & clicks so
	// pointer events never bleed through into underlying BSP panes/dividers.
	vs := a.currentView()
	if vs.WS != nil && vs.Floating != nil && vs.Floating.Visible && vs.Floating.Pane != nil {
		fp := vs.Floating.Pane
		if btns&tcell.WheelUp != 0 || btns&tcell.WheelDown != 0 {
			if fp.Rect.Contains(x, y) {
				if tab := fp.ActiveTerminal(); tab != nil {
					tab.VTMu.Lock()
					if tab.Session == nil {
						tab.VTMu.Unlock()
						return false
					}
					sbLen := tab.Session.VT.ScrollbackLen()
					if btns&tcell.WheelUp != 0 {
						tab.Scroll = min(sbLen, tab.Scroll+3)
					} else {
						tab.Scroll = max(0, tab.Scroll-3)
					}
					tab.VTMu.Unlock()
					return true
				}
			}
			return false
		}
		if pressed {
			for i := len(a.popupClicks) - 1; i >= 0; i-- {
				if a.popupClicks[i].rect.Contains(x, y) {
					a.popupClicks[i].fn()
					return true
				}
			}
			if fp.Rect.Contains(x, y) && mods&(tcell.ModCtrl|tcell.ModMeta) != 0 {
				v := a.termView(fp.ID)
				if tab := fp.ActiveTerminal(); tab != nil && v.lastInnerRect.Contains(x, y) {
					col := x - v.lastInnerRect.X
					row := y - v.lastInnerRect.Y
					tab.VTMu.Lock()
					if tab.Session == nil {
						tab.VTMu.Unlock()
						return false
					}
					sbLen := tab.Session.VT.ScrollbackLen()
					cell := termAbsCellAtLocked(tab.Session, sbLen, sbLen-tab.Scroll+row, col)
					linkURL := ""
					if cell != nil {
						linkURL = cell.Link.URL
					}
					tab.VTMu.Unlock()
					if linkURL != "" {
						a.openTerminalURL(linkURL)
						return true
					}
				}
			}
		}
		return false
	}

	// Mouse wheel scrolling (supports PTY mouse forwarding + AltScroll ?1007 + Shift override)
	if btns&(tcell.WheelUp|tcell.WheelDown|tcell.WheelLeft|tcell.WheelRight) != 0 {
		a.clearSelection()
		a.handleMouseWheel(x, y, btns, mods)
		return true
	}

	// Pure hover motion (no button held before or now) inside a mouse-reporting terminal pane
	// (e.g. DEC ?1003 any-event). Guarding both cur and prev buttons prevents cross-pane drag
	// releases from injecting ghost mouse releases into a terminal.
	ws := vs.WS
	if !anyPressed {
		hoverDirty := a.handleAgentPasteHover(x, y)
		if !shiftHeld && btns&ptyClickButtonsMask == 0 && prevBtns&ptyClickButtonsMask == 0 && ws != nil {
			for _, id := range vs.LeafIDs {
				p := ws.Panes[id]
				if p == nil || p.Kind != core.PaneTerminal {
					continue
				}
				if a.paneContentRect(p).Contains(x, y) {
					a.forwardPTYMouseToPane(p, x, y, btns, prevBtns, mods)
					return hoverDirty
				}
			}
		}
		return hoverDirty
	}

	// Clear any previous highlight when starting a new click.
	hadSel := a.sel.active
	a.clearSelection()

	// Right/middle clicks: check chrome context menus first, then forward to mouse-reporting terminal PTY.
	if !pressed {
		rightPressed := btns&tcell.ButtonSecondary != 0 && prevBtns&tcell.ButtonSecondary == 0
		if rightPressed {
			for i := len(a.rightClicks) - 1; i >= 0; i-- {
				if a.rightClicks[i].rect.Contains(x, y) {
					a.rightClicks[i].fn()
					return true
				}
			}
		}
		if !shiftHeld && ws != nil {
			for _, id := range vs.LeafIDs {
				p := ws.Panes[id]
				if p == nil || p.Kind != core.PaneTerminal {
					continue
				}
				if a.paneContentRect(p).Contains(x, y) {
					a.focusPane(p.ID)
					a.SyncFocusWithActivePane()
					if a.forwardPTYMouseToPane(p, x, y, btns, prevBtns, mods) {
						if btns&ptyClickButtonsMask != 0 {
							a.ptyMousePaneID = p.ID
							a.ptyMouseClientID = a.activeClientID
						}
					}
					return true
				}
			}
		}
		return hadSel
	}

	// 1. Check sidebar resize drag start on the leftmost pane border
	if pressed && a.sidebarDivider.Contains(x, y) {
		a.dragSidebar = true
		a.dragClientID = a.activeClientID
		return true
	}

	// 2. Check split seam drag start (2-cell border seam between adjacent panes).
	// On vertical-split seams, let header action buttons (split/close on bottom pane's top border)
	// win over seam dragging if clicked directly.
	if pressed {
		for _, d := range a.dividers {
			if !d.Rect.Contains(x, y) {
				continue
			}
			if d.Axis == core.SplitVertical {
				hitHeader := false
				for i := len(a.clicks) - 1; i >= 0; i-- {
					if a.clicks[i].rect.Contains(x, y) {
						hitHeader = true
						break
					}
				}
				if !hitHeader {
					for i := len(a.paneHeaders) - 1; i >= 0; i-- {
						if a.paneHeaders[i].rect.Contains(x, y) {
							hitHeader = true
							break
						}
					}
				}
				if hitHeader {
					break
				}
			}
			a.dragDivider = d.Node
			a.dragAxis = d.Axis
			a.dragBounds = d.Bounds
			a.dragClientID = a.activeClientID
			return true
		}
		for _, d := range a.groupRailDividers {
			if d.rect.Contains(x, y) {
				a.dragGroupRailPaneID = d.paneID
				a.dragGroupRailBounds = d.bounds
				a.dragClientID = a.activeClientID
				return true
			}
		}
	}

	// 2.5 Check interactive scrollbar press / drag start before pane selection.
	if pressed {
		for i := len(a.scrollbars) - 1; i >= 0; i-- {
			sb := a.scrollbars[i]
			if !sb.rect.Contains(x, y) {
				continue
			}
			thumbY, thumbH := scrollbarGeometry(sb.rect.H, sb.total, sb.offset, sb.visible)
			relY := y - sb.rect.Y
			grabOffset := thumbH / 2
			if relY >= thumbY && relY < thumbY+thumbH {
				grabOffset = relY - thumbY
			} else {
				// Clicked on track outside thumb: jump immediately to that position.
				trackSpan := max(1, sb.rect.H-thumbH)
				maxOff := max(0, sb.total-sb.visible)
				rel := max(0, min(trackSpan, relY-grabOffset))
				newOff := 0
				if maxOff > 0 {
					newOff = (rel*maxOff + trackSpan/2) / trackSpan
				}
				sb.offset = newOff
				sb.onScroll(newOff)
			}
			a.dragScrollbar = &scrollbarDragState{
				target:     sb,
				grabOffset: grabOffset,
				clientID:   a.activeClientID,
			}
			return true
		}
	}

	// 3. Find pane under pointer (if any) and check whether click landed in its content area.
	var hitPane *core.Pane
	var hitContent core.Rect
	if ws != nil {
		for _, id := range vs.LeafIDs {
			if p := ws.Panes[id]; p != nil && a.paneRect(p).Contains(x, y) {
				hitPane = p
				hitContent = a.paneContentRect(p)
				break
			}
		}
	}

	// 3.5 Ctrl/Meta+Click opens an OSC 8 hyperlink embedded at the clicked terminal cell.
	if hitPane != nil && hitPane.Kind == core.PaneTerminal && mods&(tcell.ModCtrl|tcell.ModMeta) != 0 {
		v := a.termView(hitPane.ID)
		if tab := hitPane.ActiveTerminal(); tab != nil && v.lastInnerRect.Contains(x, y) {
			col := x - v.lastInnerRect.X
			row := y - v.lastInnerRect.Y
			tab.VTMu.Lock()
			if tab.Session == nil {
				tab.VTMu.Unlock()
				return false
			}
			sbLen := tab.Session.VT.ScrollbackLen()
			cell := termAbsCellAtLocked(tab.Session, sbLen, sbLen-tab.Scroll+row, col)
			linkURL := ""
			if cell != nil {
				linkURL = cell.Link.URL
			}
			tab.VTMu.Unlock()
			if linkURL != "" {
				a.focusPane(hitPane.ID)
				a.SyncFocusWithActivePane()
				a.openTerminalURL(linkURL)
				return true
			}
		}
	}

	// 4. PTY mouse forwarding for Terminal content clicks (Shift bypasses to local drag-select).
	if hitPane != nil && hitPane.Kind == core.PaneTerminal && hitContent.Contains(x, y) && !shiftHeld {
		a.focusPane(hitPane.ID)
		a.SyncFocusWithActivePane()
		if a.forwardPTYMouseToPane(hitPane, x, y, btns, prevBtns, mods) {
			a.ptyMousePaneID = hitPane.ID
			a.ptyMouseClientID = a.activeClientID
			return true
		}
	}

	// 4.5 Check press on a pane's title name: double-click renames the pane,
	// single-click focuses it & arms pane drag-to-swap.
	for i := len(a.paneHeaders) - 1; i >= 0; i-- {
		ph := a.paneHeaders[i]
		if !ph.rect.Contains(x, y) {
			continue
		}
		now := time.Now()
		dx := x - a.lastChromeX
		if dx < 0 {
			dx = -dx
		}
		if a.lastPaneHeaderID == ph.paneID && now.Sub(a.lastChromeAt) <= doubleClickWindow && dx <= 1 && y == a.lastChromeY {
			a.lastChromeAt = time.Time{}
			a.lastPaneHeaderID = 0
			a.focusPane(ph.paneID)
			a.SyncFocusWithActivePane()
			a.openRenamePaneModal(ph.paneID)
			return true
		}
		a.lastChromeAt = now
		a.lastChromeX = x
		a.lastChromeY = y
		a.lastPaneHeaderID = ph.paneID
		a.focusPane(ph.paneID)
		a.SyncFocusWithActivePane()
		if vs.ZoomedPaneID == 0 && (len(vs.LeafIDs) > 1 || a.currentWorkspaceTabCount() > 1) {
			a.dragPane = &paneDragState{
				wsID:         ph.wsID,
				tabID:        ph.tabID,
				paneID:       ph.paneID,
				label:        ph.label,
				startX:       x,
				startY:       y,
				curX:         x,
				curY:         y,
				targetPaneID: ph.paneID,
				clientID:     a.activeClientID,
			}
		}
		return true
	}

	// 5. Check registered button/tab/row clicks (in reverse so topmost wins).
	var matchedClick func()
	for i := len(a.clicks) - 1; i >= 0; i-- {
		if a.clicks[i].rect.Contains(x, y) {
			matchedClick = a.clicks[i].fn
			break
		}
	}

	// Chrome, pane border buttons, terminal tab bar, or Shift-free non-content clicks execute immediately.
	if matchedClick != nil && (hitPane == nil || !hitContent.Contains(x, y)) {
		now := time.Now()
		var dblFn func()
		dx := x - a.lastChromeX
		if dx < 0 {
			dx = -dx
		}
		if now.Sub(a.lastChromeAt) <= doubleClickWindow && dx <= 1 && y == a.lastChromeY {
			for i := len(a.doubleClicks) - 1; i >= 0; i-- {
				if a.doubleClicks[i].rect.Contains(x, y) {
					dblFn = a.doubleClicks[i].fn
					break
				}
			}
		}
		if dblFn != nil {
			a.lastChromeAt = time.Time{}
			dblFn()
			return true
		}
		a.lastChromeAt = now
		a.lastChromeX = x
		a.lastChromeY = y
		// If the press landed on a top-bar tab title pill, arm drag (horizontal
		// reorder or drag-down-to-split) and defer tab switch until release so
		// the current canvas stays visible for tab-to-canvas splitting.
		for i := len(a.tabHits) - 1; i >= 0; i-- {
			th := a.tabHits[i]
			if th.rect.Contains(x, y) {
				a.dragTab = &tabDragState{
					wsID:      th.wsID,
					tabID:     th.tabID,
					label:     th.label,
					origIndex: th.index,
					startX:    x,
					startY:    y,
					curX:      x,
					curY:      y,
					clientID:  a.activeClientID,
				}
				return true
			}
		}
		matchedClick()
		return true
	}

	// Inside a pane's content area: focus it and start a pending drag-selection
	// (if the user releases without moving, matchedClick executes cleanly; if they
	// drag, text is selected and copied on release without toggling underlying rows).
	if hitPane != nil {
		a.focusPane(hitPane.ID)
		a.SyncFocusWithActivePane()
		if matchedClick != nil {
			if hitPane.Kind == core.PaneAgent {
				if av := a.agentViews[hitPane.ID]; av != nil && av.pastePreviewRect.Contains(x, y) {
					matchedClick()
					return true
				}
			} else if hitPane.Kind == core.PaneGroup {
				if gv := a.groupViews[hitPane.ID]; gv != nil && gv.pastePreviewRect.Contains(x, y) {
					matchedClick()
					return true
				}
			}
		}
		if hitContent.Contains(x, y) {
			a.beginPendingSelection(x, y, hitPane, hitContent, matchedClick)
			return true
		}
		return true
	}
	if a.sidebarRect.Contains(x, y) {
		a.focusSidebar()
		return true
	}
	return hadSel
}

func (a *App) focusSidebar() {
	a.focus = FocusSidebar
	a.syncTerminalFocus()
}

func (a *App) handleMouseWheel(x, y int, btns tcell.ButtonMask, mods tcell.ModMask) {
	vs := a.currentView()
	ws := vs.WS
	if ws == nil {
		return
	}
	shiftHeld := mods&tcell.ModShift != 0
	var delta int
	var uvWheel uv.MouseButton
	switch {
	case btns&tcell.WheelUp != 0:
		delta = -3
		uvWheel = uv.MouseWheelUp
	case btns&tcell.WheelDown != 0:
		delta = 3
		uvWheel = uv.MouseWheelDown
	case btns&tcell.WheelLeft != 0:
		uvWheel = uv.MouseWheelLeft
	case btns&tcell.WheelRight != 0:
		uvWheel = uv.MouseWheelRight
	default:
		return
	}

	if a.sidebarRect.W > 0 && a.sidebarRect.Contains(x, y) && delta != 0 {
		maxScroll := max(0, a.sidebarTotalRows-max(1, a.sidebarListRect.H))
		if maxScroll > 0 {
			step := 2
			if delta < 0 {
				step = -2
			}
			a.sidebarScroll = max(0, min(maxScroll, a.sidebarScroll+step))
			a.sidebarFollowCursor = false
		}
		return
	}

	for _, id := range vs.LeafIDs {
		p := ws.Panes[id]
		if p == nil || !a.paneRect(p).Contains(x, y) {
			continue
		}
		switch p.Kind {
		case core.PaneAgent:
			if delta == 0 {
				return
			}
			v := a.agentView(p.ID)
			if v.histSearchActive && len(v.histSearchHits) > 0 && v.histSearchRect.Contains(x, y) {
				if delta < 0 && v.histSearchIdx > 0 {
					v.histSearchIdx--
				} else if delta > 0 && v.histSearchIdx+1 < len(v.histSearchHits) {
					v.histSearchIdx++
				}
				return
			}
			if v.acMode != "" && len(v.acItems) > 0 && v.acRect.Contains(x, y) {
				if delta < 0 && v.acIdx > 0 {
					v.acIdx--
				} else if delta > 0 && v.acIdx+1 < len(v.acItems) {
					v.acIdx++
				}
				return
			}
			if v.pastePreviewRect.Contains(x, y) && v.pastePreviewID != 0 {
				if ch := v.pastedChunkByID(v.pastePreviewID); ch != nil {
					bodyW := max(8, v.pastePreviewRect.W-4)
					bodyH := max(1, v.pastePreviewRect.H-3)
					lines, _ := wrapPastePreviewVisualLines(ch.Content, bodyW, bodyH)
					maxScroll := max(0, len(lines)-bodyH)
					step := 2
					if delta < 0 {
						step = -2
					}
					v.pastePreviewScroll = max(0, min(maxScroll, v.pastePreviewScroll+step))
					return
				}
			}
			if v.inputAreaRect.Contains(x, y) {
				lines, _, _ := v.wrapComposerCached(max(1, v.composerWidth))
				maxScroll := max(0, len(lines)-v.visibleInputRows())
				if maxScroll > 0 {
					step := 1
					if delta < 0 {
						step = -1
					}
					v.inputScroll = max(0, min(maxScroll, v.inputScroll+step))
					v.inputScrollManual = true
					return
				}
			}
			v.scrollBy(-delta) // wheel up -> increase scroll offset from bottom
		case core.PaneTerminal:
			t := p.ActiveTerminal()
			if t == nil {
				return
			}
			r := a.paneContentRect(p)
			t.VTMu.Lock()
			if t.Session == nil {
				t.VTMu.Unlock()
				return
			}
			if t.Session.MouseReporting && !shiftHeld && r.Contains(x, y) {
				t.Session.Mouse(uv.MouseWheelEvent{
					X:      x - r.X,
					Y:      y - r.Y,
					Button: uvWheel,
					Mod:    tcellMouseModsToUV(mods),
				})
				t.VTMu.Unlock()
				return
			}
			if t.Session.AltScreen {
				if t.Session.AltScroll && delta != 0 {
					key := uv.KeyUp
					if delta > 0 {
						key = uv.KeyDown
					}
					for range 3 {
						t.Session.Key(uv.Key{Code: key})
					}
				}
				t.VTMu.Unlock()
				return
			}
			if delta != 0 {
				sbLen := t.Session.VT.ScrollbackLen()
				t.Scroll = max(0, min(sbLen, t.Scroll-delta))
			}
			t.VTMu.Unlock()
		case core.PaneDiff:
			if delta == 0 {
				return
			}
			dv := a.diffView(p.ID)
			switch dv.tab {
			case gitTabPRs:
				if dv.prListRect.Contains(x, y) {
					dv.prListManualScroll = true
					dv.prListScroll = max(0, dv.prListScroll+delta)
				} else if dv.prShowDiff {
					dv.prDiffScroll = max(0, dv.prDiffScroll+delta)
				} else {
					dv.prScroll = max(0, dv.prScroll+delta)
				}
			case gitTabIssues:
				if dv.issueListRect.Contains(x, y) {
					dv.issueListManualScroll = true
					dv.issueListScroll = max(0, dv.issueListScroll+delta)
				} else {
					dv.issueScroll = max(0, dv.issueScroll+delta)
				}
			case gitTabHistory:
				switch {
				case dv.histDiffRect.Contains(x, y):
					dv.histDiffScr = max(0, dv.histDiffScr+delta)
				case dv.histFilesRect.Contains(x, y):
					dv.histFileManualScr = true
					dv.histFileScr = max(0, dv.histFileScr+delta)
				default:
					switch dv.histSub {
					case historySubBranches:
						dv.histBranchManualScr = true
						dv.histBranchScr = max(0, dv.histBranchScr+delta)
					case historySubStashes:
						dv.histStashManualScr = true
						dv.histStashScr = max(0, dv.histStashScr+delta)
					default:
						dv.histCommitManualScr = true
						dv.histCommitScr = max(0, dv.histCommitScr+delta)
					}
				}
			default:
				if dv.fileRect.Contains(x, y) || (dv.diffRect.W == 0 && dv.focusFiles) {
					dv.followFiles = false
					dv.fileScroll = max(0, dv.fileScroll+delta)
				} else {
					dv.scroll = max(0, dv.scroll+delta)
				}
			}
		case core.PaneFiles:
			if delta == 0 {
				return
			}
			fv := a.filesView(p.ID)
			scrollTree := fv.focusTree
			if fv.treeRect.Contains(x, y) {
				scrollTree = true
			} else if fv.codeRect.Contains(x, y) {
				scrollTree = false
			}
			if scrollTree {
				fv.followTree = false
				fv.treeScroll = max(0, fv.treeScroll+delta)
			} else if fc := paneFilesCtrl(ws, p); fc != nil && isMarkdownFile(fc.Snapshot().RelPath) && !fv.mdRawMode {
				fv.mdScroll = max(0, fv.mdScroll+delta)
			} else {
				fv.followCode = false
				fv.codeScroll = max(0, fv.codeScroll+delta)
			}
		case core.PaneConfig:
			if delta == 0 {
				return
			}
			cv := a.configView(p.ID)
			cur := cv.current()
			cur.selected = max(0, cur.selected+delta)
			a.syncConfigHighlight(cv, p.ID)
		case core.PaneInbox:
			if delta == 0 {
				return
			}
			iv := a.inboxView(p.ID)
			if iv.detailID != 0 {
				iv.detailScroll = max(0, iv.detailScroll+delta)
			} else {
				filtered := filterInboxMessages(a.inboxAllNewestFirst(), iv.filterKind, iv.search)
				iv.syncSelection(filtered)
				step := 1
				if delta < 0 {
					step = -1
				}
				iv.setSelectedIndex(filtered, iv.selected+step)
			}
		case core.PaneGroup:
			if delta == 0 {
				return
			}
			gv := a.groupView(p.ID)
			if gv.histSearchActive && gv.histSearchRect.Contains(x, y) {
				if delta < 0 && gv.histSearchIdx > 0 {
					gv.histSearchIdx--
				} else if delta > 0 && gv.histSearchIdx+1 < len(gv.histSearchHits) {
					gv.histSearchIdx++
				}
				return
			}
			if gv.acRect.Contains(x, y) && len(gv.acItems) > 0 {
				if delta < 0 {
					gv.acIdx = max(0, gv.acIdx-1)
				} else {
					gv.acIdx = min(len(gv.acItems)-1, gv.acIdx+1)
				}
				return
			}
			if gv.pastePreviewRect.Contains(x, y) && gv.pastePreviewID != 0 {
				if ch := gv.pastedChunkByID(gv.pastePreviewID); ch != nil {
					bodyW := max(8, gv.pastePreviewRect.W-4)
					bodyH := max(1, gv.pastePreviewRect.H-3)
					lines, _ := wrapPastePreviewVisualLines(ch.Content, bodyW, bodyH)
					maxScroll := max(0, len(lines)-bodyH)
					step := 2
					if delta < 0 {
						step = -2
					}
					gv.pastePreviewScroll = max(0, min(maxScroll, gv.pastePreviewScroll+step))
					return
				}
			}
			if gv.inputAreaRect.Contains(x, y) {
				lines, _, _ := wrapComposerLines(gv.input, gv.cursor, max(1, gv.composerWidth))
				maxScroll := max(0, len(lines)-gv.visibleInputRows())
				if maxScroll > 0 {
					step := 1
					if delta < 0 {
						step = -1
					}
					gv.inputScroll = max(0, min(maxScroll, gv.inputScroll+step))
					gv.inputScrollManual = true
					return
				}
			}
			if gv.railRect.H > 1 && gv.railRect.Contains(x, y) {
				maxScroll := max(0, gv.railTotalH-gv.railViewH)
				gv.railScroll = max(0, min(maxScroll, gv.railScroll+delta))
				return
			}
			if gv.logRect.Contains(x, y) {
				gv.scrollLines = max(0, gv.scrollLines-delta)
			}
		}
		return
	}
}
