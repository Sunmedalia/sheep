package core

import (
	"fmt"
	"strings"

	"dodo/internal/terminal"
)

// --- Target Resolution v2 ---

func (m *WorkspaceManager) resolveTargetLocked(target string) (*Workspace, *Pane, error) {
	t := strings.TrimSpace(target)
	low := strings.ToLower(t)

	// 1. Empty / active / "." -> active pane in active workspace.
	if t == "" || low == "active" || t == "." {
		ws := m.activeWorkspaceLocked()
		if ws == nil {
			return nil, nil, notFoundControl("no active workspace")
		}
		p := ws.ActivePane()
		if p == nil {
			return nil, nil, notFoundControl("no active pane")
		}
		return ws, p, nil
	}

	// 1.1 Canonical opaque entity UIDs: pn_<hex>, tb_<hex>, ws_<hex>.
	if ws, p, matched, err := m.resolveOpaqueUIDLocked(t); matched {
		return ws, p, err
	}

	// 1.2 Canonical scoped stable handles: w<N>:t<N>:p<N>, w<N>:t<N>, w<N>.
	if ref, ok := ParseScopedRef(t); ok {
		return m.resolveScopedRefLocked(ref)
	}

	// 2. Relative / directional targets (tmux & WezTerm style).
	switch low {
	case "last", "{last}":
		if m.lastPaneID > 0 {
			if ws, p, err := m.findPaneByIDLocked(m.lastPaneID); err == nil {
				return ws, p, nil
			}
		}
		return nil, nil, notFoundControl("no previous pane")
	case "next", "{next}", "prev", "{prev}":
		ws := m.activeWorkspaceLocked()
		if ws == nil || ws.WorkspaceTab == nil {
			return nil, nil, notFoundControl("no active workspace")
		}
		ids := ws.Layout.LeafIDs()
		if len(ids) == 0 {
			return nil, nil, notFoundControl("no visible panes")
		}
		curIdx := 0
		for i, id := range ids {
			if id == ws.ActivePaneID {
				curIdx = i
				break
			}
		}
		delta := 1
		if low == "prev" || low == "{prev}" {
			delta = -1
		}
		nextID := ids[(curIdx+delta+len(ids))%len(ids)]
		return ws, ws.Panes[nextID], nil
	case "left", "right", "up", "down":
		ws := m.activeWorkspaceLocked()
		if ws == nil || ws.WorkspaceTab == nil {
			return nil, nil, notFoundControl("no active workspace")
		}
		dir := DirLeft
		switch low {
		case "right":
			dir = DirRight
		case "up":
			dir = DirUp
		case "down":
			dir = DirDown
		}
		ids := ws.Layout.LeafIDs()
		rects := make(map[int]Rect, len(ids))
		for _, id := range ids {
			if p := ws.Panes[id]; p != nil && p.Rect.W > 0 && p.Rect.H > 0 {
				rects[id] = p.Rect
			}
		}
		if nextID, ok := NavigateRects(rects, ws.ActivePaneID, dir); ok {
			return ws, ws.Panes[nextID], nil
		}
		return nil, nil, notFoundControl("no pane in direction " + low)
	}

	// 3. Predicate selectors (Kitty-inspired): uid:<id>, ref:<ref>, agent:<id>, title:<substr>, cwd:<substr>, state:<busy|idle|perm|hidden|exited>, kind:<k>.
	if ws, p, matched, err := m.resolvePredicateTargetLocked(t); matched {
		return ws, p, err
	}

	// 4. Scoped target: ws:pane or ws:tab:pane (e.g. "w1:term", "fix-auth:term", "fix-auth:t2:p3").
	if colon := strings.IndexByte(t, ':'); colon >= 0 {
		wsPart := strings.TrimSpace(t[:colon])
		panePart := strings.TrimSpace(t[colon+1:])
		ws := m.findWorkspaceByTargetLocked(wsPart)
		if ws == nil {
			return nil, nil, notFoundControl("workspace " + wsPart + " not found")
		}
		return m.resolvePaneInWorkspaceLocked(ws, panePart)
	}

	// 5. Pane kind alias (searches active tab visible -> active tab hidden -> other tabs -> other workspaces).
	if kind, ok := NormalizePaneKind(low); ok {
		if ws := m.activeWorkspaceLocked(); ws != nil {
			if p := ws.FindPaneByKindAny(kind); p != nil {
				return ws, p, nil
			}
		}
		for _, ws := range m.workspaces {
			if p := ws.FindPaneByKindAny(kind); p != nil {
				return ws, p, nil
			}
		}
		return nil, nil, notFoundControl("no pane of kind " + string(kind))
	}

	// 6. Workspace target (canonical wN, ws_<hex>, title, or branch).
	if ws := m.findWorkspaceByTargetLocked(t); ws != nil {
		if p := ws.ActivePane(); p != nil {
			return ws, p, nil
		}
	}

	// 7. Pane title match (active workspace first, then all workspaces).
	// Reject bare numeric strings and unscoped p<N>/t<N> refs loudly rather than
	// letting them accidentally substring-match titles like "Term w1:t1:p2".
	if isAllDigits(t) {
		return nil, nil, invalidControl(fmt.Sprintf("bare numeric target %q is not supported; use w<N>, w<N>:t<M>:p<K>, or pn_<hex>", t))
	}
	if _, ok := parsePrefixedPositiveInt(t, 'p'); ok {
		return nil, nil, invalidControl(fmt.Sprintf("unscoped pane ref %q requires a workspace scope (e.g. w1:%s or w1:t1:%s)", t, t, t))
	}
	if _, ok := parsePrefixedPositiveInt(t, 't'); ok {
		return nil, nil, invalidControl(fmt.Sprintf("unscoped tab ref %q requires a workspace scope (e.g. w1:%s)", t, t))
	}
	if ws := m.activeWorkspaceLocked(); ws != nil {
		if p := m.findPaneByTitleInWorkspaceLocked(ws, t); p != nil {
			return ws, p, nil
		}
	}
	for _, ws := range m.workspaces {
		if p := m.findPaneByTitleInWorkspaceLocked(ws, t); p != nil {
			return ws, p, nil
		}
	}

	return nil, nil, notFoundControl("target " + t + " not found")
}

func (m *WorkspaceManager) resolveOpaqueUIDLocked(raw string) (*Workspace, *Pane, bool, error) {
	s := strings.TrimSpace(raw)
	if ValidEntityUID(s, UIDPrefixPane) {
		for _, ws := range m.workspaces {
			for _, p := range ws.Panes {
				if p != nil && strings.EqualFold(p.UID, s) {
					return ws, p, true, nil
				}
			}
		}
		return nil, nil, true, notFoundControl("pane uid " + s + " not found")
	}
	tabUID := s
	panePart := ""
	if idx := strings.IndexAny(s, ":."); idx > 0 {
		tabUID = strings.TrimSpace(s[:idx])
		panePart = strings.TrimSpace(s[idx+1:])
	}
	if ValidEntityUID(tabUID, UIDPrefixTab) {
		for _, ws := range m.workspaces {
			for _, tab := range ws.tabs {
				if tab != nil && strings.EqualFold(tab.UID, tabUID) {
					if panePart == "" {
						p, err := tabActivePaneLocked(ws, tab)
						return ws, p, true, err
					}
					rws, p, err := m.resolvePaneInTabLocked(ws, tab, panePart)
					return rws, p, true, err
				}
			}
		}
		return nil, nil, true, notFoundControl("tab uid " + tabUID + " not found")
	}
	if ValidEntityUID(s, UIDPrefixWorkspace) {
		for _, ws := range m.workspaces {
			if strings.EqualFold(ws.UID, s) {
				p := ws.ActivePane()
				if p == nil {
					return nil, nil, true, notFoundControl("workspace " + ws.ScopeRef() + " has no active pane")
				}
				return ws, p, true, nil
			}
		}
		return nil, nil, true, notFoundControl("workspace uid " + s + " not found")
	}
	return nil, nil, false, nil
}

func (m *WorkspaceManager) resolveScopedRefLocked(ref ScopedRef) (*Workspace, *Pane, error) {
	var ws *Workspace
	for _, cand := range m.workspaces {
		if cand.ID == ref.WorkspaceID {
			ws = cand
			break
		}
	}
	if ws == nil {
		return nil, nil, notFoundControl("workspace " + WorkspaceRef(ref.WorkspaceID) + " not found")
	}
	switch ref.Kind {
	case ScopedRefWorkspace:
		p := ws.ActivePane()
		if p == nil {
			return nil, nil, notFoundControl("workspace " + ws.ScopeRef() + " has no active pane")
		}
		return ws, p, nil
	case ScopedRefTab:
		for _, tab := range ws.tabs {
			if tab.ID == ref.TabID {
				p, err := tabActivePaneLocked(ws, tab)
				return ws, p, err
			}
		}
		return nil, nil, notFoundControl("tab " + TabRef(ref.WorkspaceID, ref.TabID) + " not found")
	case ScopedRefPane:
		p := ws.Panes[ref.PaneID]
		if p == nil || p.tab == nil || p.tab.ID != ref.TabID {
			return nil, nil, notFoundControl("pane " + PaneRef(ref.WorkspaceID, ref.TabID, ref.PaneID) + " not found")
		}
		return ws, p, nil
	default:
		return nil, nil, invalidControl("invalid scoped ref")
	}
}

func (m *WorkspaceManager) findPaneByIDLocked(id int) (*Workspace, *Pane, error) {
	for _, ws := range m.workspaces {
		if p := ws.Panes[id]; p != nil {
			return ws, p, nil
		}
	}
	return nil, nil, notFoundControl(fmt.Sprintf("pane p%d not found", id))
}

func (m *WorkspaceManager) resolvePredicateTargetLocked(t string) (*Workspace, *Pane, bool, error) {
	colon := strings.IndexByte(t, ':')
	if colon <= 0 {
		return nil, nil, false, nil
	}
	prefix := strings.ToLower(strings.TrimSpace(t[:colon]))
	val := strings.TrimSpace(t[colon+1:])
	switch prefix {
	case "uid", "ref", "kind", "title", "cwd", "agent", "state":
	default:
		return nil, nil, false, nil
	}
	if val == "" {
		return nil, nil, true, invalidControl("empty predicate value in " + t)
	}
	if prefix == "uid" {
		if strings.ContainsAny(val, ":.") {
			return nil, nil, true, invalidControl("invalid uid " + val)
		}
		ws, p, matched, err := m.resolveOpaqueUIDLocked(val)
		if matched {
			return ws, p, true, err
		}
		return nil, nil, true, notFoundControl("uid " + val + " not found")
	}
	if prefix == "ref" {
		ref, ok := ParseScopedRef(val)
		if !ok {
			return nil, nil, true, invalidControl("invalid scoped ref " + val)
		}
		ws, p, err := m.resolveScopedRefLocked(ref)
		return ws, p, true, err
	}
	valLow := strings.ToLower(val)

	// Search active workspace first, then remaining workspaces.
	order := make([]*Workspace, 0, len(m.workspaces))
	if aws := m.activeWorkspaceLocked(); aws != nil {
		order = append(order, aws)
	}
	for _, ws := range m.workspaces {
		if len(order) > 0 && ws == order[0] {
			continue
		}
		order = append(order, ws)
	}
	for _, ws := range order {
		for _, tab := range ws.tabs {
			for _, id := range tab.allPaneIDs() {
				p := ws.Panes[id]
				if p == nil {
					continue
				}
				info, _ := m.paneInfoLocked(ws, p)
				switch prefix {
				case "kind":
					if k, ok := NormalizePaneKind(valLow); ok && p.Kind == k {
						return ws, p, true, nil
					}
				case "title":
					if strings.Contains(strings.ToLower(info.Title), valLow) {
						return ws, p, true, nil
					}
				case "cwd":
					if strings.Contains(strings.ToLower(info.CWD), valLow) {
						return ws, p, true, nil
					}
				case "agent":
					if strings.EqualFold(info.AgentID, val) || strings.Contains(strings.ToLower(info.Title), valLow) {
						return ws, p, true, nil
					}
				case "state":
					switch valLow {
					case "busy", "running":
						if !info.Exited && (info.State == "busy" || info.State == "running" || info.AgentTurnActive) {
							return ws, p, true, nil
						}
					case "idle":
						if !info.Exited && (info.State == "idle" || info.State == "completed" || (info.ExternalAgent == "" && info.Idle != nil && *info.Idle)) {
							return ws, p, true, nil
						}
					case "completed":
						if !info.Exited && info.State == "completed" {
							return ws, p, true, nil
						}
					case "error":
						if !info.Exited && info.State == "error" {
							return ws, p, true, nil
						}
					case "perm", "permission", "blocked":
						if info.Blocked || info.PendingPermissions > 0 {
							return ws, p, true, nil
						}
					case "hidden":
						if info.Collapsed {
							return ws, p, true, nil
						}
					case "exited":
						if info.Exited {
							return ws, p, true, nil
						}
					}
				}
			}
		}
	}
	return nil, nil, true, notFoundControl("no pane matching " + t)
}

func tabActivePaneLocked(ws *Workspace, tab *WorkspaceTab) (*Pane, error) {
	if ws == nil || tab == nil {
		return nil, notFoundControl("tab not found")
	}
	if p := ws.Panes[tab.ActivePaneID]; p != nil {
		return p, nil
	}
	if ids := tab.allPaneIDs(); len(ids) > 0 {
		if p := ws.Panes[ids[0]]; p != nil {
			return p, nil
		}
	}
	return nil, notFoundControl("tab has no panes")
}

func (m *WorkspaceManager) resolvePaneInTabLocked(ws *Workspace, tab *WorkspaceTab, panePart string) (*Workspace, *Pane, error) {
	if panePart == "" || strings.EqualFold(panePart, "active") {
		p, err := tabActivePaneLocked(ws, tab)
		return ws, p, err
	}
	// Canonical opaque pane UID inside this tab.
	if ValidEntityUID(panePart, UIDPrefixPane) {
		for _, id := range tab.allPaneIDs() {
			if p := ws.Panes[id]; p != nil && strings.EqualFold(p.UID, panePart) {
				return ws, p, nil
			}
		}
		return nil, nil, notFoundControl(fmt.Sprintf("pane %s not found in tab %s", panePart, tab.ScopeRef(ws.ID)))
	}
	// Canonical local p<N> pane ref inside this tab.
	if id, ok := parsePrefixedPositiveInt(panePart, 'p'); ok {
		if p := ws.Panes[id]; p != nil && p.tab == tab {
			return ws, p, nil
		}
		return nil, nil, notFoundControl(fmt.Sprintf("pane %s not found in tab %s", PaneRef(ws.ID, tab.ID, id), tab.ScopeRef(ws.ID)))
	}
	// Kind alias.
	if kind, ok := NormalizePaneKind(strings.ToLower(panePart)); ok {
		for _, id := range tab.allPaneIDs() {
			if p := ws.Panes[id]; p != nil && p.Kind == kind {
				return ws, p, nil
			}
		}
		return nil, nil, notFoundControl("no pane of kind " + string(kind) + " in tab")
	}
	if isAllDigits(panePart) {
		return nil, nil, invalidControl(fmt.Sprintf("bare numeric pane target %q is not supported; use %s:p<N> or pn_<hex>", panePart, tab.ScopeRef(ws.ID)))
	}
	if colon := strings.IndexByte(panePart, ':'); colon > 0 {
		head := strings.TrimSpace(panePart[:colon])
		if isAllDigits(head) || isExplicitTabLocator(head) {
			return nil, nil, invalidControl(fmt.Sprintf("invalid pane target %q inside tab %s; use %s:p<N> or pn_<hex>", panePart, tab.ScopeRef(ws.ID), tab.ScopeRef(ws.ID)))
		}
	}
	// Title match within tab.
	low := strings.ToLower(panePart)
	for _, id := range tab.allPaneIDs() {
		if p := ws.Panes[id]; p != nil {
			info, _ := m.paneInfoLocked(ws, p)
			if strings.EqualFold(info.Title, panePart) || (len(low) >= 2 && strings.Contains(strings.ToLower(info.Title), low)) {
				return ws, p, nil
			}
		}
	}
	return nil, nil, notFoundControl("pane " + panePart + " not found in tab")
}

func (m *WorkspaceManager) resolvePaneInWorkspaceLocked(ws *Workspace, panePart string) (*Workspace, *Pane, error) {
	if panePart == "" || strings.EqualFold(panePart, "active") {
		p := ws.ActivePane()
		if p == nil {
			return nil, nil, notFoundControl("workspace has no active pane")
		}
		return ws, p, nil
	}

	// Canonical opaque UID inside workspace.
	if ValidEntityUID(panePart, UIDPrefixPane) {
		for _, p := range ws.Panes {
			if p != nil && strings.EqualFold(p.UID, panePart) {
				return ws, p, nil
			}
		}
		return nil, nil, notFoundControl(fmt.Sprintf("pane %s not found in workspace %s", panePart, ws.ScopeRef()))
	}
	if ValidEntityUID(panePart, UIDPrefixTab) {
		for _, tab := range ws.tabs {
			if tab != nil && strings.EqualFold(tab.UID, panePart) {
				p, pErr := tabActivePaneLocked(ws, tab)
				return ws, p, pErr
			}
		}
		return nil, nil, notFoundControl(fmt.Sprintf("tab %s not found in workspace %s", panePart, ws.ScopeRef()))
	}

	// Canonical scoped tab:pane inside workspace (e.g. "fix-auth:t2:p5" or "fix-auth:t2:term").
	if colon := strings.IndexByte(panePart, ':'); colon > 0 {
		tabPart := strings.TrimSpace(panePart[:colon])
		rest := strings.TrimSpace(panePart[colon+1:])
		if isAllDigits(tabPart) {
			return nil, nil, invalidControl(fmt.Sprintf("bare numeric tab target %q is not supported; use %s:t<N>", tabPart, ws.ScopeRef()))
		}
		tb, err := m.findTabInWorkspaceStrictLocked(ws, tabPart)
		if err == nil && tb != nil {
			return m.resolvePaneInTabLocked(ws, tb, rest)
		}
		if isExplicitTabLocator(tabPart) || (err != nil && strings.Contains(err.Error(), "ambiguous")) {
			return nil, nil, err
		}
	}

	// Canonical local p<N> or t<N> inside workspace (e.g. "w1:p3", "fix-auth:t2").
	if id, ok := parsePrefixedPositiveInt(panePart, 'p'); ok {
		if p := ws.Panes[id]; p != nil {
			return ws, p, nil
		}
		return nil, nil, notFoundControl(fmt.Sprintf("pane p%d not found in workspace %s", id, ws.ScopeRef()))
	}
	if id, ok := parsePrefixedPositiveInt(panePart, 't'); ok {
		for _, tab := range ws.tabs {
			if tab.ID == id {
				p, pErr := tabActivePaneLocked(ws, tab)
				return ws, p, pErr
			}
		}
		return nil, nil, notFoundControl(fmt.Sprintf("tab %s not found in workspace %s", TabRef(ws.ID, id), ws.ScopeRef()))
	}

	// Support tab.pane syntax (e.g. "t1.term", "tests.agent"),
	// while still falling back to dotted pane titles (e.g. "README.md", "v1.2")
	// when the prefix before '.' is not an explicit tab locator and no tab matches.
	if dot := strings.IndexByte(panePart, '.'); dot > 0 {
		tabPart := strings.TrimSpace(panePart[:dot])
		rest := strings.TrimSpace(panePart[dot+1:])
		if isAllDigits(tabPart) {
			if p := m.findPaneByTitleInWorkspaceLocked(ws, panePart); p != nil {
				return ws, p, nil
			}
			return nil, nil, invalidControl(fmt.Sprintf("bare numeric tab target %q is not supported; use %s:t<N>", tabPart, ws.ScopeRef()))
		}
		tb, err := m.findTabInWorkspaceStrictLocked(ws, tabPart)
		if err != nil {
			if !isExplicitTabLocator(tabPart) && !strings.Contains(err.Error(), "ambiguous") {
				if p := m.findPaneByTitleInWorkspaceLocked(ws, panePart); p != nil {
					return ws, p, nil
				}
			}
			return nil, nil, err
		}
		return m.resolvePaneInTabLocked(ws, tb, rest)
	}

	// Kind alias.
	if kind, ok := NormalizePaneKind(strings.ToLower(panePart)); ok {
		if p := ws.FindPaneByKindAny(kind); p != nil {
			return ws, p, nil
		}
		return nil, nil, notFoundControl("no pane of kind " + string(kind) + " in workspace " + ws.DisplayTitle())
	}

	if isAllDigits(panePart) {
		return nil, nil, invalidControl(fmt.Sprintf("bare numeric target %q is not supported; use %s:t<N>:p<M> or pn_<hex>", panePart, ws.ScopeRef()))
	}

	// Pane title match.
	if p := m.findPaneByTitleInWorkspaceLocked(ws, panePart); p != nil {
		return ws, p, nil
	}

	// Fallback: unique tab title match inside workspace (e.g. "w1:logs").
	if tb, err := m.findTabInWorkspaceStrictLocked(ws, panePart); err == nil && tb != nil {
		p, pErr := tabActivePaneLocked(ws, tb)
		return ws, p, pErr
	}
	return nil, nil, notFoundControl("pane " + panePart + " not found in workspace " + ws.DisplayTitle())
}

func (m *WorkspaceManager) findPaneByTitleInWorkspaceLocked(ws *Workspace, title string) *Pane {
	low := strings.ToLower(strings.TrimSpace(title))
	if low == "" {
		return nil
	}
	var partial *Pane
	for _, tab := range ws.tabs {
		for _, id := range tab.allPaneIDs() {
			p := ws.Panes[id]
			if p == nil {
				continue
			}
			info, _ := m.paneInfoLocked(ws, p)
			tLow := strings.ToLower(info.Title)
			if tLow == low {
				return p
			}
			if partial == nil && len(low) >= 2 && strings.Contains(tLow, low) {
				partial = p
			}
		}
	}
	return partial
}

func isExplicitTabLocator(spec string) bool {
	s := strings.TrimSpace(spec)
	if s == "" {
		return false
	}
	if ValidEntityUID(s, UIDPrefixTab) {
		return true
	}
	if _, ok := parsePrefixedPositiveInt(s, 't'); ok {
		return true
	}
	if ref, ok := ParseScopedRef(s); ok && ref.Kind == ScopedRefTab {
		return true
	}
	switch strings.ToLower(s) {
	case "active", "next", "prev", "previous":
		return true
	}
	return false
}

func (m *WorkspaceManager) findTabInWorkspaceLocked(ws *Workspace, spec string) *WorkspaceTab {
	tab, _ := m.findTabInWorkspaceStrictLocked(ws, spec)
	return tab
}

func (m *WorkspaceManager) findTabInWorkspaceStrictLocked(ws *Workspace, spec string) (*WorkspaceTab, error) {
	if ws == nil {
		return nil, notFoundControl("workspace not found")
	}
	s := strings.TrimSpace(spec)
	if s == "" || strings.EqualFold(s, "active") {
		if ws.WorkspaceTab == nil {
			return nil, notFoundControl("no active tab")
		}
		return ws.WorkspaceTab, nil
	}
	// Canonical opaque tab UID (tb_<hex>).
	if ValidEntityUID(s, UIDPrefixTab) {
		for _, tab := range ws.tabs {
			if tab != nil && strings.EqualFold(tab.UID, s) {
				return tab, nil
			}
		}
		return nil, notFoundControl("tab " + s + " not found")
	}
	// Canonical scoped tab ref (w<N>:t<M>).
	if ref, ok := ParseScopedRef(s); ok && ref.Kind == ScopedRefTab {
		if ref.WorkspaceID != ws.ID {
			return nil, notFoundControl("tab " + s + " not found in workspace " + ws.ScopeRef())
		}
		for _, tab := range ws.tabs {
			if tab.ID == ref.TabID {
				return tab, nil
			}
		}
		return nil, notFoundControl("tab " + s + " not found")
	}
	// Canonical local tab ref (t<M>).
	if id, ok := parsePrefixedPositiveInt(s, 't'); ok {
		for _, tab := range ws.tabs {
			if tab.ID == id {
				return tab, nil
			}
		}
		return nil, notFoundControl("tab " + TabRef(ws.ID, id) + " not found")
	}
	low := strings.ToLower(s)
	if low == "next" || low == "prev" || low == "previous" {
		if len(ws.tabs) == 0 {
			return nil, notFoundControl("workspace has no tabs")
		}
		cur := 0
		for i, tab := range ws.tabs {
			if tab == ws.WorkspaceTab {
				cur = i
				break
			}
		}
		delta := 1
		if low == "prev" || low == "previous" {
			delta = -1
		}
		return ws.tabs[(cur+delta+len(ws.tabs))%len(ws.tabs)], nil
	}
	// Title match — reject ambiguous duplicate titles so destructive commands
	// like `kill-tab Term` never silently destroy the wrong tab.
	var matches []*WorkspaceTab
	var matchDescs []string
	for _, tab := range ws.tabs {
		if strings.EqualFold(tabTitleLocked(ws, tab), s) || strings.EqualFold(tab.Title, s) {
			matches = append(matches, tab)
			matchDescs = append(matchDescs, tab.ScopeRef(ws.ID))
		}
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	if len(matches) > 1 {
		return nil, invalidControl(fmt.Sprintf("ambiguous tab title %q matches %d tabs (%s); specify tab ref (e.g. %s)", s, len(matches), strings.Join(matchDescs, ", "), matchDescs[0]))
	}
	return nil, notFoundControl("tab " + s + " not found")
}

// resolveWorkspaceAndTabLocked resolves a (workspace, tab) pair. When wsSpec is
// omitted and tabSpec is a globally unambiguous canonical tab handle ("w2:t1"
// or "tb_<hex>"), it locates the owning workspace across all workspaces rather
// than restricting lookup to the currently active workspace.
func (m *WorkspaceManager) resolveWorkspaceAndTabLocked(wsSpec, tabSpec string) (*Workspace, *WorkspaceTab, error) {
	wsTrim := strings.TrimSpace(wsSpec)
	tabTrim := strings.TrimSpace(tabSpec)
	if wsTrim == "" && tabTrim != "" {
		if ValidEntityUID(tabTrim, UIDPrefixTab) {
			for _, ws := range m.workspaces {
				for _, tab := range ws.tabs {
					if tab != nil && strings.EqualFold(tab.UID, tabTrim) {
						return ws, tab, nil
					}
				}
			}
			return nil, nil, notFoundControl("tab " + tabTrim + " not found")
		}
		if ref, ok := ParseScopedRef(tabTrim); ok && ref.Kind == ScopedRefTab {
			ws := m.findWorkspaceByIDLocked(ref.WorkspaceID)
			if ws == nil {
				return nil, nil, notFoundControl("workspace " + WorkspaceRef(ref.WorkspaceID) + " not found")
			}
			for _, tab := range ws.tabs {
				if tab.ID == ref.TabID {
					return ws, tab, nil
				}
			}
			return nil, nil, notFoundControl("tab " + tabTrim + " not found")
		}
	}
	ws := m.findWorkspaceByTargetLocked(wsTrim)
	if ws == nil {
		return nil, nil, notFoundControl("workspace not found")
	}
	tab, err := m.findTabInWorkspaceStrictLocked(ws, tabTrim)
	if err != nil {
		return nil, nil, err
	}
	return ws, tab, nil
}

func (m *WorkspaceManager) findWorkspaceByIDLocked(id int) *Workspace {
	for _, ws := range m.workspaces {
		if ws.ID == id {
			return ws
		}
	}
	return nil
}

func (m *WorkspaceManager) resolveWorkspaceTargetLocked(target string) (*Workspace, error) {
	t := strings.TrimSpace(target)
	ws := m.findWorkspaceByTargetLocked(t)
	if ws == nil {
		if t == "" {
			return nil, notFoundControl("no active workspace")
		}
		return nil, notFoundControl("workspace " + t + " not found")
	}
	return ws, nil
}

func (m *WorkspaceManager) findWorkspaceByTargetLocked(target string) *Workspace {
	t := strings.TrimSpace(target)
	if t == "" || strings.EqualFold(t, "active") {
		return m.activeWorkspaceLocked()
	}
	// Canonical opaque workspace UID (ws_<hex>).
	if ValidEntityUID(t, UIDPrefixWorkspace) {
		for _, ws := range m.workspaces {
			if strings.EqualFold(ws.UID, t) {
				return ws
			}
		}
		return nil
	}
	// Canonical workspace ref (w<N>).
	if id, ok := parsePrefixedPositiveInt(t, 'w'); ok {
		return m.findWorkspaceByIDLocked(id)
	}
	low := strings.ToLower(t)
	for _, ws := range m.workspaces {
		if strings.ToLower(ws.DisplayTitle()) == low || strings.ToLower(ws.Branch) == low {
			return ws
		}
	}
	return nil
}

// --- Busy Protection Helper ---

func paneBusyForMuxLocked(p *Pane) (bool, string) {
	if p == nil {
		return false, ""
	}
	if p.Agent != nil {
		snap := p.Agent.summary()
		if snap.TurnActive {
			return true, fmt.Sprintf("agent pane p%d has an active turn (use -f/--force to close)", p.ID)
		}
		if len(snap.Permissions) > 0 {
			return true, fmt.Sprintf("agent pane p%d has %d pending permission(s) (use -f/--force to close)", p.ID, len(snap.Permissions))
		}
	}
	if p.Kind == PaneTerminal {
		ext := p.ExternalAgentStatus()
		if ext != nil {
			switch ext.State {
			case "running":
				return true, fmt.Sprintf("terminal pane p%d has an active %s turn (use -f/--force to close)", p.ID, ext.Agent)
			case "permission":
				return true, fmt.Sprintf("terminal pane p%d has %s waiting for permission (use -f/--force to close)", p.ID, ext.Agent)
			}
		}
		extIdle := ext != nil && (ext.State == "idle" || ext.State == "completed")
		activeTab := p.ActiveTerminal()
		for _, t := range p.Terms {
			if t.Session != nil && !t.IsExited() && !t.Session.IsShellIdle() {
				if extIdle && t == activeTab && activeTerminalMatchesExternalAgent(p, t, ext.Agent) {
					continue
				}
				return true, fmt.Sprintf("terminal pane p%d has a running foreground command (use -f/--force to close)", p.ID)
			}
		}
	}
	return false, ""
}

// activeTerminalMatchesExternalAgent verifies that a busy terminal's foreground
// process is still the hooked external agent (and not a subsequent shell command
// like `make` started after the agent exited with stale `completed` state).
func activeTerminalMatchesExternalAgent(p *Pane, t *TerminalTab, extAgent string) bool {
	if p == nil || t == nil || t.Session == nil || strings.TrimSpace(extAgent) == "" {
		return false
	}
	det := p.DetectedAgentStatus()
	t.VTMu.Lock()
	snap := t.Session.SnapshotMetadata("")
	t.VTMu.Unlock()

	insp := terminal.InspectSnapshot(snap)
	if insp.Agent != "" {
		if det != nil && strings.EqualFold(det.Agent, insp.Agent) && det.Running {
			return false
		}
		return strings.EqualFold(insp.Agent, extAgent) || strings.EqualFold(extAgent, "external")
	}
	if insp.ShellPID > 0 || insp.ForegroundPGID > 0 {
		// Live OS process inspection succeeded and confirmed no agent is in the foreground.
		return false
	}
	// No live OS PID (e.g. stub PTY backend in tests): require cached DetectedAgent
	// to match the external agent and not be actively running.
	if det != nil && det.Agent != "" {
		if det.Running {
			return false
		}
		return strings.EqualFold(det.Agent, extAgent) || strings.EqualFold(extAgent, "external")
	}
	return false
}

// --- Capture ---

// preResolveAgentPredicate resolves `agent:<id>` selectors against live
// terminal-hosted AI agents (e.g. Claude Code / Codex running inside a PTY)
// without holding m.mu during OS process-table inspection.
func (m *WorkspaceManager) preResolveAgentPredicate(target string) string {
	trimmed := strings.TrimSpace(target)
	colon := strings.IndexByte(trimmed, ':')
	if colon <= 0 || !strings.EqualFold(strings.TrimSpace(trimmed[:colon]), "agent") {
		return target
	}
	val := strings.TrimSpace(trimmed[colon+1:])
	if val == "" {
		return target
	}
	// Fast path: already matches a PaneAgent or pane title under lock.
	m.mu.RLock()
	if _, _, err := m.resolveTargetLocked(trimmed); err == nil {
		m.mu.RUnlock()
		return target
	}
	type termCand struct {
		paneUID string
		paneRef string
		snap    terminal.MetadataSnapshot
	}
	var cands []termCand
	order := make([]*Workspace, 0, len(m.workspaces))
	if aws := m.activeWorkspaceLocked(); aws != nil {
		order = append(order, aws)
	}
	for _, ws := range m.workspaces {
		if len(order) > 0 && ws == order[0] {
			continue
		}
		order = append(order, ws)
	}
	for _, ws := range order {
		for _, tab := range ws.tabs {
			for _, id := range tab.allPaneIDs() {
				p := ws.Panes[id]
				if p == nil || p.Kind != PaneTerminal {
					continue
				}
				t := p.ActiveTerminal()
				if t == nil || t.Session == nil || t.IsExited() {
					continue
				}
				t.VTMu.Lock()
				snap := t.Session.SnapshotMetadata(m.cfg.Shell)
				t.VTMu.Unlock()
				cands = append(cands, termCand{paneUID: p.UID, paneRef: PaneRef(ws.ID, tab.ID, p.ID), snap: snap})
			}
		}
	}
	m.mu.RUnlock()

	valLow := strings.ToLower(val)
	for _, c := range cands {
		insp := terminal.InspectSnapshot(c.snap)
		if insp.Agent != "" && (strings.EqualFold(insp.Agent, val) || strings.Contains(strings.ToLower(insp.AgentName), valLow)) {
			if c.paneUID != "" {
				return c.paneUID
			}
			if c.paneRef != "" {
				return c.paneRef
			}
		}
	}
	return target
}
