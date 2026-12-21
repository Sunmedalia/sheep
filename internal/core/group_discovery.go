package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"dodo/internal/config"
	"dodo/internal/daemon"
	gitservice "dodo/internal/git"
	"dodo/internal/group"
	"dodo/internal/inbox"
	"dodo/internal/terminal"
	"dodo/internal/toolpath"
)

type groupState struct {
	mu         sync.Mutex
	engine     *group.Engine
	dispatcher *groupDispatcher
	closed     bool
}

func (m *WorkspaceManager) groupDBPath() string {
	path := m.InboxPath()
	if path == "" {
		path = inbox.DefaultPath("", m.root)
	}
	return filepath.Join(filepath.Dir(filepath.Dir(path)), "groups", strings.TrimSuffix(filepath.Base(path), ".jsonl")+".db")
}

func (m *WorkspaceManager) groupEngine() (*group.Engine, *groupDispatcher, error) {
	m.groups.mu.Lock()
	defer m.groups.mu.Unlock()
	if m.closed.Load() || m.groups.closed {
		return nil, nil, errors.New("workspace closed")
	}
	if m.groups.engine != nil {
		return m.groups.engine, m.groups.dispatcher, nil
	}
	store, err := group.Open(m.groupDBPath())
	if err != nil {
		return nil, nil, err
	}
	if err := store.RecoverWithLiveness(daemon.ProcessAlive); err != nil {
		_ = store.Close()
		return nil, nil, err
	}
	disp := newGroupDispatcher(m)
	eng := group.NewEngine(store, disp)
	disp.engine = eng
	disp.start()
	m.groups.engine = eng
	m.groups.dispatcher = disp
	return eng, disp, nil
}

func (m *WorkspaceManager) closeGroups() {
	m.groups.mu.Lock()
	m.groups.closed = true
	disp := m.groups.dispatcher
	eng := m.groups.engine
	m.groups.dispatcher = nil
	m.groups.engine = nil
	m.groups.mu.Unlock()
	if disp != nil {
		disp.stop()
	}
	if eng != nil {
		_ = eng.Store().Close()
	}
}

// GroupEngine exposes the lazily initialized group engine (primarily for TUI/tests).
func (m *WorkspaceManager) GroupEngine() (*group.Engine, error) {
	eng, _, err := m.groupEngine()
	return eng, err
}

// BindGroupPane safely updates a PaneGroup's bound group ID and display title under m.mu.
func (m *WorkspaceManager) BindGroupPane(paneID int, groupID, title string) bool {
	if m == nil || paneID <= 0 {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, ws := range m.workspaces {
		if p := ws.Panes[paneID]; p != nil && p.Kind == PaneGroup {
			p.GroupID = strings.TrimSpace(groupID)
			if strings.TrimSpace(title) != "" {
				p.CustomTitle = strings.TrimSpace(title)
			}
			return true
		}
	}
	return false
}

// GroupPaneID safely reads a PaneGroup's bound group ID under m.mu.
func (m *WorkspaceManager) GroupPaneID(paneID int) string {
	if m == nil || paneID <= 0 {
		return ""
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, ws := range m.workspaces {
		if p := ws.Panes[paneID]; p != nil && p.Kind == PaneGroup {
			return strings.TrimSpace(p.GroupID)
		}
	}
	return ""
}

// GroupSessionOwnerID safely reads the owning group ID of a spawned group
// member pane (terminal or native agent) under m.mu.
func (m *WorkspaceManager) GroupSessionOwnerID(paneID int) string {
	if m == nil || paneID <= 0 {
		return ""
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, ws := range m.workspaces {
		if p := ws.Panes[paneID]; p != nil && (p.Kind == PaneTerminal || p.Kind == PaneAgent) {
			return strings.TrimSpace(p.OwnerGroupID)
		}
	}
	return ""
}

// EnsureDefaultGroup ensures at least one group exists (creating #general) and returns it.
func (m *WorkspaceManager) EnsureDefaultGroup() (group.Group, error) {
	eng, _, err := m.groupEngine()
	if err != nil {
		return group.Group{}, err
	}
	wsID := 0
	m.mu.RLock()
	if ws := m.activeWorkspaceLocked(); ws != nil {
		wsID = ws.ID
	}
	m.mu.RUnlock()
	return eng.Store().EnsureDefaultGroup(wsID)
}

// ListGroups returns all non-archived groups.
func (m *WorkspaceManager) ListGroups() ([]group.Group, error) {
	eng, _, err := m.groupEngine()
	if err != nil {
		return nil, err
	}
	return eng.Store().ListGroups()
}

// GroupSummary returns display label and aggregate badge status for a PaneGroup.
func (m *WorkspaceManager) GroupSummary(groupID string) (name string, memberCount int, status string) {
	m.groups.mu.Lock()
	eng := m.groups.engine
	m.groups.mu.Unlock()
	if eng == nil {
		return "Group", 0, ""
	}
	var g group.Group
	var err error
	if strings.TrimSpace(groupID) != "" {
		g, err = eng.Store().GetGroup(groupID)
	} else {
		g, err = eng.Store().EnsureDefaultGroup(0)
	}
	if err != nil {
		return "Group", 0, ""
	}
	members, _ := eng.Store().ListMembers(g.ID)
	active, _ := eng.Store().ActiveDispatches(g.ID)
	for _, d := range active {
		if d.Status == group.DispatchPermission {
			return "#" + g.Name, len(members), "permission"
		}
	}
	for _, d := range active {
		if d.Status == group.DispatchWorking || d.Status == group.DispatchDelivering || d.Status == group.DispatchQueued {
			return "#" + g.Name, len(members), "running"
		}
	}
	if g.LoopGuard.Paused {
		return "#" + g.Name, len(members), "paused"
	}
	return "#" + g.Name, len(members), "idle"
}

// GroupMembers resolves live member state for all clients.
func (m *WorkspaceManager) GroupMembers(ref string) ([]group.Member, error) {
	eng, err := m.GroupEngine()
	if err != nil {
		return nil, err
	}
	members, err := eng.Store().ListMembers(ref)
	if err != nil {
		return nil, err
	}
	return m.enrichMembers(ref, members), nil
}

// enrichMembers populates live runtime telemetry fields on each member.
// Must NOT be called while holding WorkspaceManager.mu.
func (m *WorkspaceManager) enrichMembers(groupID string, members []group.Member) []group.Member {
	if len(members) == 0 {
		return members
	}
	m.groups.mu.Lock()
	eng, dispatcher := m.groups.engine, m.groups.dispatcher
	m.groups.mu.Unlock()
	bindings := make(map[string]groupTerminalBinding)
	if dispatcher != nil {
		dispatcher.mu.Lock()
		for _, mem := range members {
			bindings[mem.ID] = dispatcher.terminals[mem.ID]
		}
		dispatcher.mu.Unlock()
	}
	var activeDispatches []group.Dispatch
	if eng != nil {
		activeDispatches, _ = eng.Store().ActiveDispatches(groupID)
	}
	dispByMember := make(map[string]group.Dispatch, len(activeDispatches))
	for _, d := range activeDispatches {
		if prev, ok := dispByMember[d.MemberID]; !ok || prev.Status == group.DispatchQueued {
			dispByMember[d.MemberID] = d
		}
	}

	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]group.Member, len(members))
	for i, mem := range members {
		mem.EffectiveModel = mem.ModelOverride
		mem.EffectiveEffort = mem.ReasoningEffort
		if d, ok := dispByMember[mem.ID]; ok {
			switch d.Status {
			case group.DispatchPermission:
				mem.Status = "permission"
			case group.DispatchWorking, group.DispatchDelivering:
				mem.Status = "working"
			case group.DispatchQueued:
				mem.Status = "queued"
			}
		}
		if strings.TrimSpace(mem.PaneUID) == "" {
			if mem.Status == "" {
				mem.Status = "offline"
			}
			out[i] = mem
			continue
		}
		ws, p, err := m.resolveTargetLocked(mem.PaneUID)
		if err != nil || p == nil {
			if mem.Status == "" {
				mem.Status = "offline"
			}
			out[i] = mem
			continue
		}
		mem.PaneRef = p.ScopeRef(ws.ID)
		mem.Hidden = p.tab != nil && p.tab.hiddenIndex(p.ID) >= 0
		if p.Kind == PaneAgent && p.Agent != nil {
			as := p.Agent.summary()
			mem.Hooked = true
			if as.ActiveTool != "" {
				mem.Tool = as.ActiveTool
			}
			mem.InputTokens = as.InputTokens
			mem.OutputTokens = as.OutputTokens
			if as.Model != "" {
				mem.EffectiveModel = as.Model
			}
			if as.ReasoningEffort != "" {
				mem.EffectiveEffort = as.ReasoningEffort
			}
			if mem.Status == "" {
				switch {
				case len(as.Permissions) > 0:
					mem.Status = "permission"
				case as.TurnActive:
					mem.Status = "working"
				case as.State == "error":
					mem.Status = "error"
				default:
					mem.Status = "idle"
				}
			}
		} else if p.Kind == PaneTerminal {
			t := p.ActiveTerminal()
			if t == nil || t.IsExited() || bindings[mem.ID].session == nil || bindings[mem.ID].session != t.ActiveSession() {
				if mem.Status == "" {
					mem.Status = "offline"
				}
			} else if ext := p.ExternalAgentStatus(); ext != nil {
				mem.Hooked = true
				mem.Tool = ext.Tool
				if ext.Model != "" {
					mem.EffectiveModel = ext.Model
				}
				if ext.ReasoningEffort != "" {
					mem.EffectiveEffort = ext.ReasoningEffort
				}
				if mem.Status == "" {
					switch ext.State {
					case "permission":
						mem.Status = "permission"
					case "running":
						mem.Status = "working"
					case "error":
						mem.Status = "error"
					default:
						mem.Status = "idle"
					}
				}
			} else if mem.Status == "" {
				mem.Status = "idle"
			}
		}
		out[i] = mem
	}
	return out
}

// ListGroupCandidates returns all agents discoverable for joining groupRef:
// running agent panes (Attach), built-in dodo native agent (Spawn), and
// installed external CLIs detected on the host (Spawn).
func (m *WorkspaceManager) ListGroupCandidates(groupRef string) ([]group.AgentCandidate, error) {
	eng, _, err := m.groupEngine()
	if err != nil {
		return nil, err
	}
	boundByPane := map[string]string{}
	if strings.TrimSpace(groupRef) != "" {
		if members, merr := eng.Store().ListMembers(groupRef); merr == nil {
			for _, mem := range members {
				if mem.PaneUID != "" {
					boundByPane[mem.PaneUID] = mem.Alias
				}
			}
		}
	}

	var out []group.AgentCandidate
	m.mu.RLock()
	root := m.root
	extraPaths := append([]string(nil), m.cfg.ExtraPaths...)
	nativeEnabled := m.cfg.NativeAgent.Enabled == nil || *m.cfg.NativeAgent.Enabled
	for _, ws := range m.workspaces {
		for _, tab := range ws.tabs {
			for _, id := range tab.allPaneIDs() {
				p := ws.Panes[id]
				if p == nil {
					continue
				}
				switch p.Kind {
				case PaneAgent:
					state := "idle"
					name := "Dodo"
					agentID := config.NativeAgentID
					if p.Agent != nil {
						snap := p.Agent.summary()
						if snap.TurnActive {
							state = "running"
						}
						if len(snap.Permissions) > 0 {
							state = "permission"
						}
					}
					alias := group.SanitizeAlias(p.CustomTitle)
					if strings.TrimSpace(p.CustomTitle) == "" {
						alias = config.NativeAgentID
					}
					out = append(out, group.AgentCandidate{
						Kind:           "running_pane",
						AgentID:        agentID,
						DisplayName:    name,
						SuggestedAlias: alias,
						PaneUID:        p.UID,
						PaneRef:        p.ScopeRef(ws.ID),
						WorkspaceRef:   ws.ScopeRef(),
						WorkspaceTitle: ws.DisplayTitle(),
						Branch:         ws.Branch,
						State:          state,
						SupportsHook:   true,
						Hooked:         true,
						AlreadyInGroup: boundByPane[p.UID],
					})
				case PaneTerminal:
					t := p.ActiveTerminal()
					if t == nil || t.IsExited() {
						continue
					}
					ext := p.ExternalAgentStatus()
					det := p.DetectedAgentStatus()
					agentID := ""
					displayName := ""
					state := "open"
					hooked := false
					if ext != nil && ext.Agent != "" {
						agentID = ext.Agent
						displayName = terminal.AgentDisplayName(ext.Agent)
						state = ext.State
						hooked = true
					} else if det != nil && det.Agent != "" && det.CommandActive {
						agentID = det.Agent
						displayName = det.AgentName
						if det.Running {
							state = "running"
						}
					} else {
						continue
					}
					title, custom := t.TitleSnapshot()
					alias := group.SanitizeAlias(agentID)
					if custom && group.ValidAlias(title) {
						alias = group.NormalizeAlias(title)
					}
					out = append(out, group.AgentCandidate{
						Kind:           "running_pane",
						AgentID:        agentID,
						DisplayName:    displayName,
						SuggestedAlias: alias,
						PaneUID:        p.UID,
						PaneRef:        p.ScopeRef(ws.ID),
						WorkspaceRef:   ws.ScopeRef(),
						WorkspaceTitle: ws.DisplayTitle(),
						Branch:         ws.Branch,
						State:          state,
						SupportsHook:   hooked,
						Hooked:         hooked,
						AlreadyInGroup: boundByPane[p.UID],
					})
				}
			}
		}
	}
	resolver := m.backend.ToolResolver()
	targetOS := m.backend.Target().OS
	m.mu.RUnlock()

	if nativeEnabled {
		out = append(out, group.AgentCandidate{
			Kind:           "native",
			AgentID:        config.NativeAgentID,
			DisplayName:    "Dodo (Built-in)",
			SuggestedAlias: config.NativeAgentID,
			SupportsHook:   true,
			Hooked:         true,
		})
	}

	lookPath := func(name string) (string, error) {
		if resolver == nil {
			return exec.LookPath(name)
		}
		res, err := resolver.Resolve(toolpath.ResolveRequest{
			Primary:       toolpath.Candidate{Command: name},
			DisallowBatch: true,
		})
		if err != nil {
			return "", err
		}
		return res.Path, nil
	}
	detected := config.DetectExternalHarnesses(config.HarnessDetectOptions{
		ProjectDir: root,
		ExtraPaths: extraPaths,
		LookPath:   lookPath,
	})
	seenCLI := map[string]bool{}
	for _, h := range detected {
		if !h.Detected || h.BinaryPath == "" {
			continue
		}
		seenCLI[h.ID] = true
		out = append(out, group.AgentCandidate{
			Kind:           "installed_cli",
			AgentID:        h.ID,
			DisplayName:    h.Name,
			SuggestedAlias: group.SanitizeAlias(h.ID),
			BinaryPath:     h.BinaryPath,
			SupportsHook:   h.SupportsHook,
			Hooked:         h.Hooked,
		})
	}
	// Supplement additional CLIs known to terminal detection but not in DetectExternalHarnesses.
	for _, extraID := range []string{"omp", "kilo", "grok"} {
		if seenCLI[extraID] {
			continue
		}
		if bin, err := lookPath(extraID); err == nil && filepath.IsAbs(bin) {
			out = append(out, group.AgentCandidate{
				Kind:           "installed_cli",
				AgentID:        extraID,
				DisplayName:    terminal.AgentDisplayName(extraID),
				SuggestedAlias: group.SanitizeAlias(extraID),
				BinaryPath:     bin,
			})
		}
	}
	if targetOS == "windows" {
		for i := range out {
			c := &out[i]
			switch c.Kind {
			case "running_pane":
				if c.AgentID != config.NativeAgentID {
					m.mu.RLock()
					_, p, err := m.resolveTargetLocked(c.PaneUID)
					var s *terminal.Session
					if err == nil && p != nil && p.ActiveTerminal() != nil {
						s = p.ActiveTerminal().ActiveSession()
					}
					m.mu.RUnlock()
					if s == nil || s.InspectForeground().InputProcessID() <= 0 {
						c.Unavailable = windowsGroupRequirement
					}
				}
			case "installed_cli":
				if !windowsAgentExecutable(c.BinaryPath, c.AgentID) {
					c.Unavailable = windowsGroupRequirement
				}
			}
		}
	}
	return out, nil
}

const windowsGroupRequirement = "Windows requires a directly launched agent .exe with a verifiable single-process console"

func windowsAgentExecutable(path, id string) bool {
	agent, _ := terminal.WindowsAgentExecutable(path)
	return agent != "" && strings.EqualFold(agent, id)
}

// AddGroupMember adds an agent to a group either by attaching an existing live
// pane or by spawning a managed native/external-CLI pane (optionally in a new worktree).
func (m *WorkspaceManager) AddGroupMember(ctx context.Context, req group.AddMemberRequest) (group.Member, error) {
	eng, disp, err := m.groupEngine()
	if err != nil {
		return group.Member{}, err
	}
	g, err := eng.Store().GetGroup(req.Group)
	if err != nil {
		return group.Member{}, err
	}
	if g.Archived {
		return group.Member{}, group.ErrGroupArchived
	}

	source := strings.ToLower(strings.TrimSpace(req.Source))
	if source == "" {
		if strings.TrimSpace(req.Pane) != "" {
			source = group.SourceAttached
		} else {
			source = group.SourceSpawned
		}
	}
	req.ProviderOverride = strings.TrimSpace(req.ProviderOverride)
	req.ModelOverride = strings.TrimSpace(req.ModelOverride)
	agentID := strings.ToLower(strings.TrimSpace(req.AgentID))
	req.ReasoningEffort = strings.TrimSpace(req.ReasoningEffort)
	req.PrivilegeMode = strings.TrimSpace(req.PrivilegeMode)
	if source != group.SourceSpawned && (req.ProviderOverride != "" || req.ModelOverride != "" || req.ReasoningEffort != "" || req.PrivilegeMode != "") {
		return group.Member{}, errors.New("only new agents accept launch settings")
	}
	if _, err := groupLaunchArgs(agentID, req.ModelOverride, req.ReasoningEffort); err != nil {
		return group.Member{}, err
	}
	if source == group.SourceSpawned {
		if _, err := groupPrivilegeArgs(agentID, req.PrivilegeMode); err != nil {
			return group.Member{}, err
		}
	}
	if req.ProviderOverride != "" || (agentID == config.NativeAgentID && req.ModelOverride != "") {
		if source != group.SourceSpawned || !strings.EqualFold(strings.TrimSpace(req.AgentID), config.NativeAgentID) || req.ProviderOverride == "" || req.ModelOverride == "" {
			return group.Member{}, errors.New("a model override requires a new Dodo agent and provider/model")
		}
		m.mu.RLock()
		provider, available := m.cfg.NativeAgent.EffectiveProviderConfig(req.ProviderOverride)
		model, found := m.cfg.NativeAgent.FindModel(req.ProviderOverride, req.ModelOverride)
		m.mu.RUnlock()
		if !available || provider.Disabled || !found || model.Disabled {
			return group.Member{}, fmt.Errorf("unavailable provider or model %s/%s", req.ProviderOverride, req.ModelOverride)
		}
		req.ModelOverride = model.ID
	}
	managedHidden := true
	if req.ManagedHidden != nil {
		managedHidden = *req.ManagedHidden
	}
	worktreeMode := group.WorktreeShared
	if strings.EqualFold(strings.TrimSpace(req.WorktreeMode), group.WorktreeIsolated) || strings.EqualFold(strings.TrimSpace(req.WorktreeMode), "new") {
		worktreeMode = group.WorktreeIsolated
	}

	if source == group.SourceAttached {
		if strings.TrimSpace(req.Pane) == "" {
			return group.Member{}, errors.New("pane target is required when attaching an existing agent")
		}
		m.mu.RLock()
		ws, p, rerr := m.resolveTargetLocked(req.Pane)
		if rerr != nil || p == nil {
			m.mu.RUnlock()
			if rerr == nil {
				rerr = errors.New("pane not found")
			}
			return group.Member{}, rerr
		}
		agentID := config.NativeAgentID
		displayName := "Dodo"
		var bound groupTerminalBinding
		switch p.Kind {
		case PaneAgent:
		case PaneTerminal:
			t := p.ActiveTerminal()
			if t == nil || t.IsExited() || t.ActiveSession() == nil {
				m.mu.RUnlock()
				return group.Member{}, errors.New("cannot attach an unidentified or exited terminal")
			}
			bound.session = t.ActiveSession()
			bound.uid = p.UID
			if ext := p.ExternalAgentStatus(); ext != nil {
				bound.sessionID = ext.SessionID
			}
		default:
			m.mu.RUnlock()
			return group.Member{}, fmt.Errorf("cannot attach pane of kind %s to group", p.Kind)
		}
		paneUID := p.UID
		wsUID := ws.UID
		m.mu.RUnlock()
		if bound.session != nil {
			insp := bound.session.InspectForeground()
			if insp.Agent == "" || insp.InputProcessID() <= 0 {
				if m.backend.Target().OS == "windows" {
					return group.Member{}, errors.New(windowsGroupRequirement)
				}
				return group.Member{}, errors.New("no verified foreground agent in terminal")
			}
			agentID, displayName = insp.Agent, insp.AgentName
			bound.processID = insp.InputProcessID()
		}

		alias := strings.TrimSpace(req.Alias)
		if alias == "" {
			alias = group.SanitizeAlias(agentID)
		}
		mem, err := eng.Store().AddMember(group.Member{
			GroupID:       g.ID,
			Alias:         alias,
			AgentID:       agentID,
			DisplayName:   displayName,
			Role:          strings.TrimSpace(req.Role),
			Source:        group.SourceAttached,
			PaneUID:       paneUID,
			WorkspaceUID:  wsUID,
			WorktreeMode:  group.WorktreeShared,
			ManagedHidden: false,
		}, req.AutoSuffixAlias)
		if err != nil {
			return group.Member{}, err
		}
		if bound.session != nil {
			disp.bindTerminal(mem.ID, bound)
		}
		m.publishGroupEvent("group.member", g.ID, mem.Alias, "attached", mem.AgentID)
		return m.enrichMembers(g.ID, []group.Member{mem})[0], nil
	}

	// Spawn mode.
	if agentID == "codex" && req.PrivilegeMode == "" {
		req.PrivilegeMode = "full"
	}
	if agentID == "" {
		return group.Member{}, errors.New("agentId is required to spawn a group member")
	}
	alias := strings.TrimSpace(req.Alias)
	if alias == "" {
		alias = group.SanitizeAlias(agentID)
	}
	memberID := group.NewMemberID()
	displayName := terminal.AgentDisplayName(agentID)
	if agentID == config.NativeAgentID {
		displayName = "Dodo"
	}

	targetPane, wsUID, sess, err := m.spawnGroupMemberPane(ctx, groupSpawnSpec{
		group:            g,
		memberID:         memberID,
		alias:            alias,
		agentID:          agentID,
		providerOverride: req.ProviderOverride,
		modelOverride:    req.ModelOverride,
		reasoningEffort:  req.ReasoningEffort,
		privilegeMode:    req.PrivilegeMode,
		worktreeMode:     worktreeMode,
		managedHidden:    managedHidden,
	})
	if err != nil {
		return group.Member{}, err
	}

	mem, err := eng.Store().AddMember(group.Member{
		ID:               memberID,
		GroupID:          g.ID,
		Alias:            alias,
		AgentID:          agentID,
		DisplayName:      displayName,
		Role:             strings.TrimSpace(req.Role),
		Source:           group.SourceSpawned,
		PaneUID:          targetPane.UID,
		WorkspaceUID:     wsUID,
		WorktreeMode:     worktreeMode,
		ManagedHidden:    managedHidden,
		ProviderOverride: strings.TrimSpace(req.ProviderOverride),
		ModelOverride:    strings.TrimSpace(req.ModelOverride),
		ReasoningEffort:  req.ReasoningEffort,
		PrivilegeMode:    req.PrivilegeMode,
	}, req.AutoSuffixAlias)
	if err != nil {
		if targetPane.Kind == PaneTerminal || targetPane.Kind == PaneAgent {
			_ = m.ClosePane(targetPane.ID)
		}
		return group.Member{}, err
	}
	bindGroupSession(eng.Store(), disp, mem, targetPane)
	if targetPane.Kind == PaneTerminal && sess != nil {
		disp.bindTerminal(mem.ID, groupTerminalBinding{uid: mem.PaneUID, session: sess})
	}
	if mem.Alias != alias {
		m.mu.Lock()
		targetPane.CustomTitle = mem.Alias
		m.mu.Unlock()
	}
	m.publishGroupEvent("group.member", g.ID, mem.Alias, "spawned", mem.AgentID)
	return m.enrichMembers(g.ID, []group.Member{mem})[0], nil
}

type groupSpawnSpec struct {
	group            group.Group
	memberID         string
	alias            string
	agentID          string
	providerOverride string
	modelOverride    string
	reasoningEffort  string
	privilegeMode    string
	worktreeMode     string
	workspaceUID     string
	managedHidden    bool
}

func (m *WorkspaceManager) spawnGroupMemberPane(ctx context.Context, spec groupSpawnSpec) (*Pane, string, *terminal.Session, error) {
	agentID := strings.ToLower(strings.TrimSpace(spec.agentID))
	if agentID == "" {
		return nil, "", nil, errors.New("agentId is required to spawn a group member")
	}
	providerOverride := strings.TrimSpace(spec.providerOverride)
	modelOverride := strings.TrimSpace(spec.modelOverride)
	reasoningEffort := strings.TrimSpace(spec.reasoningEffort)
	args, err := groupLaunchArgs(agentID, modelOverride, reasoningEffort)
	if err != nil {
		return nil, "", nil, err
	}
	privilegeArgs, err := groupPrivilegeArgs(agentID, spec.privilegeMode)
	if err != nil {
		return nil, "", nil, err
	}
	args = append(args, privilegeArgs...)
	if providerOverride != "" || (agentID == config.NativeAgentID && modelOverride != "") {
		if agentID != config.NativeAgentID || providerOverride == "" || modelOverride == "" {
			return nil, "", nil, errors.New("a model override requires a new Dodo agent and provider/model")
		}
		m.mu.RLock()
		provider, available := m.cfg.NativeAgent.EffectiveProviderConfig(providerOverride)
		model, found := m.cfg.NativeAgent.FindModel(providerOverride, modelOverride)
		m.mu.RUnlock()
		if !available || provider.Disabled || !found || model.Disabled {
			return nil, "", nil, fmt.Errorf("unavailable provider or model %s/%s", providerOverride, modelOverride)
		}
		modelOverride = model.ID
	}

	var binPath string
	if agentID != config.NativeAgentID {
		m.mu.RLock()
		resolver := m.backend.ToolResolver()
		m.mu.RUnlock()
		if resolver == nil {
			return nil, "", nil, errors.New("tool resolver unavailable")
		}
		launch := toolpath.ResolveRequest{Primary: toolpath.Candidate{Command: agentID}, DisallowBatch: true}
		if names := config.HarnessBinaries(agentID); len(names) > 0 {
			launch.Primary.Command = names[0]
			for _, name := range names[1:] {
				launch.Fallbacks = append(launch.Fallbacks, toolpath.Candidate{Command: name})
			}
		}
		res, err := resolver.Resolve(launch)
		if err != nil || !filepath.IsAbs(res.Path) {
			if err != nil {
				return nil, "", nil, fmt.Errorf("%s executable not found: %w", agentID, err)
			}
			return nil, "", nil, fmt.Errorf("%s executable not found", agentID)
		}
		binPath = res.Path
		if m.backend.Target().OS == "windows" && !windowsAgentExecutable(binPath, agentID) {
			return nil, "", nil, errors.New(windowsGroupRequirement)
		}
	}

	g := spec.group
	alias := spec.alias
	var ws *Workspace
	// An alias can be renamed or auto-suffixed after spawn. Only the member
	// ID is stable and unique across new members and daemon restarts.
	wtName := "grp-" + spec.memberID
	m.mu.RLock()
	root := m.root
	if spec.workspaceUID != "" {
		for _, cand := range m.workspaces {
			if cand != nil && cand.UID == spec.workspaceUID {
				ws = cand
				break
			}
		}
	}
	if ws == nil && spec.worktreeMode != group.WorktreeIsolated {
		if g.WorkspaceID > 0 {
			ws = m.workspaceByIDLocked(g.WorkspaceID)
		}
		if ws == nil {
			ws = m.activeWorkspaceLocked()
		}
	}
	if ws != nil {
		root = ws.Root
	}
	m.mu.RUnlock()

	if ws == nil && spec.worktreeMode == group.WorktreeIsolated {
		// Only reopen a registered checkout of this repository. A directory
		// with a matching name alone does not establish worktree ownership.
		// Checking even when spec.workspaceUID is empty allows switching a
		// member worktree -> shared -> worktree without hitting ErrWorktreeExists.
		trees, err := gitservice.ListWorktrees(ctx, root)
		if err != nil {
			return nil, "", nil, err
		}
		slug := gitservice.SanitizeWorktreeSlug(wtName)
		// Git reports physical paths even when the project was opened via a symlink.
		physicalRoot, err := filepath.EvalSymlinks(root)
		if err != nil {
			return nil, "", nil, err
		}
		path := filepath.Join(physicalRoot, ".worktrees", slug)
		for _, tree := range trees {
			if tree.IsMain || tree.Prunable || !sameLocalPath(tree.Path, path) {
				continue
			}
			m.mu.Lock()
			for _, cand := range m.workspaces {
				if cand != nil && cand.IsWorktree && sameLocalPath(cand.Root, path) {
					ws = cand
					break
				}
			}
			if ws == nil {
				ws, _ = m.newWorkspaceLocked(slug, path, true, tree.Branch, "", PaneDiff)
				m.workspaces = append(m.workspaces, ws)
			}
			m.mu.Unlock()
			break
		}
	}

	if ws == nil && spec.worktreeMode == group.WorktreeIsolated {
		head, err := exec.CommandContext(ctx, "git", "-C", root, "rev-parse", "--verify", "HEAD").Output()
		if err != nil {
			return nil, "", nil, fmt.Errorf("cannot resolve git HEAD for worktree isolation: %w", err)
		}
		wtWS, _, err := m.CreateWorktreeWorkspaceWithOptions(ctx, WorktreeCreateOptions{
			Name:        wtName,
			BaseRef:     strings.TrimSpace(string(head)),
			InitialKind: PaneDiff,
			WaitSetup:   true,
		})
		if err != nil {
			return nil, "", nil, err
		}
		ws = wtWS
	}
	if ws == nil {
		return nil, "", nil, errors.New("workspace unavailable")
	}

	paneUID := NewEntityUID(UIDPrefixPane)
	env := []string{
		"DODO_GROUP_ID=" + g.ID,
		"DODO_GROUP_NAME=" + g.Name,
		"DODO_GROUP_MEMBER=" + spec.memberID,
		"DODO_GROUP_ALIAS=" + alias,
	}
	opts := terminalSpawnOpts{
		Title:     alias,
		ExtraEnv:  env,
		PresetUID: paneUID,
	}
	kind := PaneAgent
	var starts []terminalStart
	if agentID != config.NativeAgentID {
		kind = PaneTerminal
		opts.program = binPath
		opts.programArgs = args
		opts.startQueue = &starts
		if modelOverride != "" && agentID == "opencode" {
			opts.programArgs = openCodeInteractiveArgs(ctx, binPath, args)
		}
		if modelOverride != "" && agentID == "goose" {
			opts.ExtraEnv = append(opts.ExtraEnv, "GOOSE_MODEL="+modelOverride)
		}
		if agentID == "droid" && (modelOverride != "" || reasoningEffort != "") {
			path, err := droidGroupSettings(modelOverride, reasoningEffort)
			if err != nil {
				return nil, "", nil, err
			}
			opts.programArgs = []string{"--settings", path}
			opts.cleanupProgram = func() { _ = os.Remove(path) }
			defer func() {
				if len(starts) == 0 {
					opts.cleanupProgram()
				}
			}()
		}
	}

	m.mu.Lock()
	targetWS := m.workspaceByIDLocked(ws.ID)
	if targetWS == nil {
		m.mu.Unlock()
		return nil, "", nil, errors.New("workspace closed during member spawn")
	}
	wsUID := targetWS.UID
	var targetPane *Pane
	if spec.managedHidden && targetWS.WorkspaceTab != nil {
		targetPane = m.newPaneWithOptsLocked(targetWS, targetWS.WorkspaceTab, kind, opts)
		targetWS.WorkspaceTab.Hidden = append(targetWS.WorkspaceTab.Hidden, &HiddenPane{
			PaneID: targetPane.ID, Kind: targetPane.Kind, GroupManaged: true,
			Axis:  SplitHorizontal,
			Ratio: 0.5,
		})
	} else {
		m.mu.Unlock()
		targetPane, _ = m.newTabIn(targetWS.ID, kind, false, opts)
		m.mu.Lock()
	}
	m.mu.Unlock()

	if targetPane == nil {
		return nil, "", nil, errors.New("failed to create member pane")
	}
	m.mu.Lock()
	targetPane.OwnerGroupID = g.ID
	m.mu.Unlock()
	var sess *terminal.Session
	if kind == PaneTerminal {
		for _, st := range starts {
			st.run(ctx)
			if st.tab.ActiveSession() == nil {
				if opts.cleanupProgram != nil {
					opts.cleanupProgram()
				}
				_, _, startErr := st.tab.ExitStatus()
				if startErr == nil {
					startErr = ctx.Err()
				}
				if startErr == nil {
					startErr = errors.New("terminal did not start")
				}
				return nil, "", nil, errors.Join(fmt.Errorf("start %s: %w", agentID, startErr), m.ClosePane(targetPane.ID))
			}
		}
		m.mu.RLock()
		if tab := targetPane.ActiveTerminal(); tab != nil {
			sess = tab.ActiveSession()
		}
		m.mu.RUnlock()
	} else if modelOverride != "" || reasoningEffort != "" {
		if targetPane.Agent == nil {
			err = errors.New("native agent unavailable")
		} else {
			if modelOverride != "" {
				err = targetPane.Agent.SetNativeProviderModel(providerOverride, modelOverride)
			}
			if err == nil && reasoningEffort != "" {
				err = targetPane.Agent.SetReasoningEffort(reasoningEffort)
			}
		}
		if err != nil {
			return nil, "", nil, errors.Join(fmt.Errorf("set group member model: %w", err), m.ClosePane(targetPane.ID))
		}
	}
	return targetPane, wsUID, sess, nil
}

// A group-created native agent owns its session. Attached agents may have
// private conversations outside the group, so their sessions are never copied.
func bindGroupSession(store *group.Store, disp *groupDispatcher, mem group.Member, pane *Pane) {
	if pane.Kind != PaneAgent || pane.Agent == nil || mem.Source != group.SourceSpawned {
		return
	}
	id, uid := mem.ID, mem.PaneUID
	a := pane.Agent
	a.mu.Lock()
	a.onNewGroupSession = func(sessionID string) {
		_ = store.SaveNativeSession(id, uid, sessionID)
		if sessionID == "" && disp != nil {
			disp.clearMemberSession(id)
		}
	}
	a.onGroupCompact = func() {
		if disp != nil {
			disp.clearMemberSession(id)
		}
	}
	a.mu.Unlock()
}

func (m *WorkspaceManager) bindRestoredGroupSessions(panes []*Pane) error {
	if len(panes) == 0 {
		return nil
	}
	// Workbench restore also runs for projects that have never used groups.
	if _, err := os.Stat(m.groupDBPath()); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	eng, disp, err := m.groupEngine()
	if err != nil {
		return err
	}
	store := eng.Store()
	for _, p := range panes {
		members, err := store.FindMembersByPaneUID(p.UID)
		if err != nil {
			return err
		}
		for _, mem := range members {
			if mem.Source == group.SourceSpawned && (p.Kind == PaneTerminal || p.Kind == PaneAgent) {
				m.mu.Lock()
				p.OwnerGroupID = mem.GroupID
				m.mu.Unlock()
			}
			bindGroupSession(store, disp, mem, p)
		}
	}
	return nil
}

// ReopenGroupMember launches a fresh pane for an offline group member using its
// saved configuration (agent, provider/model, reasoning effort, worktree mode).
func (m *WorkspaceManager) ReopenGroupMember(ctx context.Context, groupRef, memberRef string, forceHidden *bool) (group.Member, error) {
	eng, disp, err := m.groupEngine()
	if err != nil {
		return group.Member{}, err
	}
	g, err := eng.Store().GetGroup(groupRef)
	if err != nil {
		return group.Member{}, err
	}
	if g.Archived {
		return group.Member{}, group.ErrGroupArchived
	}
	members, err := eng.Store().ListMembers(g.ID)
	if err != nil {
		return group.Member{}, err
	}
	norm := group.NormalizeAlias(memberRef)
	var mem group.Member
	found := false
	for _, cand := range members {
		if cand.ID == strings.TrimSpace(memberRef) || group.NormalizeAlias(cand.Alias) == norm {
			mem = cand
			found = true
			break
		}
	}
	if !found {
		return group.Member{}, group.ErrMemberNotFound
	}

	disp.mu.Lock()
	if disp.reopening[mem.ID] {
		disp.mu.Unlock()
		return group.Member{}, errors.New("member is already reopening")
	}
	disp.reopening[mem.ID] = true
	disp.mu.Unlock()
	defer func() {
		disp.mu.Lock()
		delete(disp.reopening, mem.ID)
		disp.mu.Unlock()
	}()
	return m.reopenGroupMemberHeld(ctx, eng, disp, g.ID, mem.ID, forceHidden)
}

func sameLocalPath(a, b string) bool {
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if ra, err := filepath.EvalSymlinks(ca); err == nil {
		ca = filepath.Clean(ra)
	}
	if rb, err := filepath.EvalSymlinks(cb); err == nil {
		cb = filepath.Clean(rb)
	}
	if runtime.GOOS == "windows" {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}

// reopenGroupMemberHeld reopens memberID while caller already holds disp.reopening[memberID].
func (m *WorkspaceManager) reopenGroupMemberHeld(ctx context.Context, eng *group.Engine, disp *groupDispatcher, groupID, memberID string, forceHidden *bool) (group.Member, error) {
	g, err := eng.Store().GetGroup(groupID)
	if err != nil {
		return group.Member{}, err
	}
	if g.Archived {
		return group.Member{}, group.ErrGroupArchived
	}
	members, err := eng.Store().ListMembers(g.ID)
	if err != nil {
		return group.Member{}, err
	}
	var mem group.Member
	found := false
	for _, cand := range members {
		if cand.ID == memberID {
			mem = cand
			found = true
			break
		}
	}
	if !found {
		return group.Member{}, group.ErrMemberNotFound
	}

	enriched := m.enrichMembers(g.ID, []group.Member{mem})[0]
	if enriched.Status != "offline" && enriched.PaneRef != "" {
		return enriched, nil
	}

	oldPaneID := 0
	if mem.PaneUID != "" {
		m.mu.RLock()
		if _, p, rerr := m.resolveTargetLocked(mem.PaneUID); rerr == nil && p != nil && p.Kind == PaneTerminal && mem.Source == group.SourceSpawned {
			t := p.ActiveTerminal()
			if t == nil || t.IsExited() || t.ActiveSession() == nil {
				oldPaneID = p.ID
			}
		}
		m.mu.RUnlock()
	}

	memory, err := eng.Store().MemberMemory(mem.ID)
	if err != nil {
		return group.Member{}, err
	}
	managedHidden := mem.ManagedHidden
	if forceHidden != nil {
		managedHidden = *forceHidden
	}
	targetPane, wsUID, sess, err := m.spawnGroupMemberPane(ctx, groupSpawnSpec{
		group:            g,
		memberID:         mem.ID,
		alias:            mem.Alias,
		agentID:          mem.AgentID,
		providerOverride: mem.ProviderOverride,
		modelOverride:    mem.ModelOverride,
		reasoningEffort:  mem.ReasoningEffort,
		privilegeMode:    mem.PrivilegeMode,
		worktreeMode:     mem.WorktreeMode,
		workspaceUID:     mem.WorkspaceUID,
		managedHidden:    managedHidden,
	})
	if err != nil {
		return group.Member{}, err
	}

	// Resume only this member's exact session in the target workspace. A
	// missing session or unavailable provider falls back to group context.
	resumed := false
	if mem.Source == group.SourceSpawned && targetPane.Agent != nil && memory.NativeSession != "" {
		resumed = targetPane.Agent.ResumeSession(memory.NativeSession) == nil
	}
	if resumed && mem.ReasoningEffort != "" {
		_ = targetPane.Agent.SetReasoningEffort(mem.ReasoningEffort)
	}
	updated, err := eng.Store().UpdateMember(g.ID, mem.ID, func(target *group.Member) error {
		if target.ID != mem.ID {
			return group.ErrMemberNotFound
		}
		// A close may have cleared the old UID. Never overwrite a newer binding.
		if target.PaneUID != "" && target.PaneUID != mem.PaneUID {
			return errors.New("member pane changed while reopening")
		}
		if !resumed {
			// Reuse normal policy-aware context selection on the next dispatch.
			// Never submit a synthetic turn or replay old commands on reopen.
			target.LastSeenSeq = min(target.LastSeenSeq, memory.JoinedSeq)
		}
		target.PaneUID = targetPane.UID
		target.WorkspaceUID = wsUID
		target.Source = group.SourceSpawned
		target.ManagedHidden = managedHidden
		return nil
	})
	if err != nil {
		_ = m.ClosePane(targetPane.ID)
		return group.Member{}, err
	}
	bindGroupSession(eng.Store(), disp, updated, targetPane)
	if targetPane.Kind == PaneTerminal && sess != nil {
		disp.bindTerminal(updated.ID, groupTerminalBinding{uid: updated.PaneUID, session: sess})
	}
	if oldPaneID > 0 && oldPaneID != targetPane.ID && m.CanClosePane(oldPaneID) {
		_ = m.ClosePane(oldPaneID)
	}
	m.publishGroupEvent("group.member", g.ID, updated.Alias, "reopened", updated.AgentID)
	result := m.enrichMembers(g.ID, []group.Member{updated})[0]
	result.SessionResumed = resumed
	return result, nil
}

// RemoveGroupMember removes alias from groupRef, cancels active dispatches,
// and closes the backing pane ONLY when source=="spawned" and closePane==true.
func (m *WorkspaceManager) RemoveGroupMember(groupRef, alias string, closePane bool) (group.Member, error) {
	return m.removeGroupMember(groupRef, alias, "", closePane)
}

func (m *WorkspaceManager) RemoveGroupMemberByID(groupRef, id string, closePane bool) (group.Member, error) {
	if id == "" {
		return group.Member{}, group.ErrMemberNotFound
	}
	return m.removeGroupMember(groupRef, "", id, closePane)
}

func (m *WorkspaceManager) removeGroupMember(groupRef, alias, id string, closePane bool) (group.Member, error) {
	eng, disp, err := m.groupEngine()
	if err != nil {
		return group.Member{}, err
	}
	var stopped group.StopResult
	if id != "" {
		stopped, err = eng.RemoveMemberByID(groupRef, id)
	} else {
		stopped, err = eng.Stop(groupRef, "", alias, true)
	}
	if err != nil {
		return group.Member{}, err
	}
	disp.stopOwned(stopped)
	mem := stopped.Member
	disp.bindTerminal(mem.ID, groupTerminalBinding{})
	if mem.Source == group.SourceSpawned && mem.PaneUID != "" {
		if closePane {
			m.mu.RLock()
			_, p, rerr := m.resolveTargetLocked(mem.PaneUID)
			paneID := 0
			if rerr == nil && p != nil {
				paneID = p.ID
			}
			m.mu.RUnlock()
			if paneID > 0 {
				_ = m.ClosePane(paneID)
			}
		} else {
			m.mu.Lock()
			if _, p, rerr := m.resolveTargetLocked(mem.PaneUID); rerr == nil && p != nil && p.OwnerGroupID == mem.GroupID {
				p.OwnerGroupID = ""
			}
			m.mu.Unlock()
		}
	}
	disp.clearMemberSession(mem.ID)
	m.publishGroupEvent("group.member", mem.GroupID, mem.Alias, "removed", mem.AgentID)
	return mem, nil
}
