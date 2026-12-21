package core

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"dodo/internal/agent/harness"
	"dodo/internal/agent/skills"
	"dodo/internal/agent/tools"
	"dodo/internal/config"
	"dodo/internal/daemon"
	"dodo/internal/orchestration"
)

func sortedMapKeys(m map[string]string) []string {
	if len(m) == 0 {
		return make([]string, 0)
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func (m *WorkspaceManager) resolveAgentController(target string) (*Workspace, *Pane, *AgentController, error) {
	t := strings.TrimSpace(target)
	if t == "" {
		t = "agent"
	}
	m.mu.RLock()
	ws, p, err := m.resolveTargetLocked(t)
	if err != nil {
		m.mu.RUnlock()
		return nil, nil, nil, err
	}
	if p == nil || p.Kind != PaneAgent || p.Agent == nil {
		m.mu.RUnlock()
		return nil, nil, nil, invalidControl("target pane is not an agent pane")
	}
	ag := p.Agent
	m.mu.RUnlock()
	return ws, p, ag, nil
}

// --- Agent Session History & Checkpoint Rewind ---

func (m *WorkspaceManager) guiAgentSessions(req daemon.GUIAgentSessionsRequest) (daemon.GUIAgentSessionsResponse, error) {
	_, _, ag, err := m.resolveAgentController(req.Target)
	if err != nil {
		return daemon.GUIAgentSessionsResponse{Sessions: make([]daemon.GUIAgentSessionDTO, 0)}, err
	}
	lim := req.Limit
	if lim <= 0 {
		lim = 50
	}
	if lim > 200 {
		lim = 200
	}
	q := strings.TrimSpace(req.Query)
	if q != "" {
		hits, serr := ag.SearchSessions(harness.SessionSearchOptions{
			Query:         q,
			Limit:         lim,
			AllWorkspaces: req.AllWorkspaces,
		})
		if serr != nil {
			return daemon.GUIAgentSessionsResponse{Sessions: make([]daemon.GUIAgentSessionDTO, 0)}, invalidControl(serr.Error())
		}
		out := make([]daemon.GUIAgentSessionDTO, 0, len(hits))
		for _, h := range hits {
			var ts int64
			if !h.UpdatedAt.IsZero() {
				ts = h.UpdatedAt.UnixMilli()
			} else if !h.Timestamp.IsZero() {
				ts = h.Timestamp.UnixMilli()
			}
			out = append(out, daemon.GUIAgentSessionDTO{
				SessionID:   h.SessionID,
				Title:       h.Title,
				Model:       h.Model,
				Mode:        h.Mode,
				Preview:     h.Snippet,
				UpdatedAtMs: ts,
				MatchCount:  h.MatchCount,
			})
		}
		return daemon.GUIAgentSessionsResponse{Sessions: out}, nil
	}

	list, lerr := ag.ListSessions(lim)
	if lerr != nil {
		return daemon.GUIAgentSessionsResponse{Sessions: make([]daemon.GUIAgentSessionDTO, 0)}, invalidControl(lerr.Error())
	}
	out := make([]daemon.GUIAgentSessionDTO, 0, len(list))
	for _, s := range list {
		var cMs, uMs int64
		if !s.CreatedAt.IsZero() {
			cMs = s.CreatedAt.UnixMilli()
		}
		if !s.UpdatedAt.IsZero() {
			uMs = s.UpdatedAt.UnixMilli()
		}
		out = append(out, daemon.GUIAgentSessionDTO{
			SessionID:    s.SessionID,
			Title:        s.Title,
			Model:        s.Model,
			Provider:     s.Provider,
			Mode:         s.Mode,
			TurnCount:    s.TurnCount,
			MessageCount: s.MessageCount,
			TotalCostUSD: s.TotalCostUSD,
			Preview:      s.PreviewSnippet,
			CreatedAtMs:  cMs,
			UpdatedAtMs:  uMs,
		})
	}
	return daemon.GUIAgentSessionsResponse{Sessions: out}, nil
}

func (m *WorkspaceManager) guiAgentRewinds(req daemon.GUIAgentRewindsRequest) (daemon.GUIAgentRewindsResponse, error) {
	_, _, ag, err := m.resolveAgentController(req.Target)
	if err != nil {
		return daemon.GUIAgentRewindsResponse{Points: make([]daemon.GUIRewindPointDTO, 0)}, err
	}
	raw := ag.ListRewindPoints()
	points := make([]daemon.GUIRewindPointDTO, 0, len(raw))
	for _, pt := range raw {
		var ts int64
		if !pt.CreatedAt.IsZero() {
			ts = pt.CreatedAt.UnixMilli()
		}
		points = append(points, daemon.GUIRewindPointDTO{
			CheckpointID: pt.CheckpointID,
			BeforeNodeID: pt.BeforeNodeID,
			Prompt:       pt.Prompt,
			CreatedAtMs:  ts,
			FilesCount:   pt.FilesCount,
			Files:        nonNilStrings(pt.Files),
		})
	}
	return daemon.GUIAgentRewindsResponse{Points: points}, nil
}

func (m *WorkspaceManager) guiAgentRewind(ctx context.Context, req daemon.GUIAgentRewindRequest) (daemon.GUIAgentRewindResponse, error) {
	ws, p, ag, err := m.resolveAgentController(req.Target)
	if err != nil {
		return daemon.GUIAgentRewindResponse{}, err
	}
	pts := ag.ListRewindPoints()
	if len(pts) == 0 {
		return daemon.GUIAgentRewindResponse{}, notFoundControl("no rewind points available")
	}
	var chosen *RewindPoint
	cpID := strings.TrimSpace(req.CheckpointID)
	nodeID := strings.TrimSpace(req.BeforeNodeID)
	for i := range pts {
		if (cpID != "" && pts[i].CheckpointID == cpID) || (nodeID != "" && pts[i].BeforeNodeID == nodeID) {
			chosen = &pts[i]
			break
		}
	}
	if chosen == nil && cpID == "" && nodeID == "" {
		chosen = &pts[0]
	}
	if chosen == nil {
		return daemon.GUIAgentRewindResponse{}, notFoundControl("rewind point not found")
	}
	msg, rerr := ag.RewindToPoint(ctx, *chosen, req.RestoreFiles)
	if rerr != nil {
		return daemon.GUIAgentRewindResponse{}, invalidControl(rerr.Error())
	}
	m.publishEvent(daemon.MuxEvent{Type: "agent.updated", WorkspaceID: ws.ID, PaneID: p.ID, PaneUID: p.UID})
	m.publishEvent(daemon.MuxEvent{Type: "diff.updated", WorkspaceID: ws.ID})
	m.emitChange()
	return daemon.GUIAgentRewindResponse{OK: true, Message: msg}, nil
}

// --- MCP Servers ---

func (m *WorkspaceManager) listGUIMCPServers(target string) []daemon.GUIMCPServerDTO {
	m.mu.RLock()
	cfg := m.cfg
	var ag *AgentController
	if strings.TrimSpace(target) != "" {
		if _, p, err := m.resolveTargetLocked(target); err == nil && p != nil && p.Agent != nil {
			ag = p.Agent
		}
	}
	if ag == nil {
		if ws := m.activeWorkspaceLocked(); ws != nil {
			if p := ws.FindPaneByKindAny(PaneAgent); p != nil {
				ag = p.Agent
			}
		}
	}
	m.mu.RUnlock()

	live := map[string]tools.MCPServerStatus{}
	if ag != nil {
		for _, st := range ag.MCPStatus() {
			live[st.ID] = st
		}
	}

	seen := map[string]bool{}
	ids := make([]string, 0, len(cfg.NativeAgent.MCPServers)+len(live))
	for id := range cfg.NativeAgent.MCPServers {
		seen[id] = true
		ids = append(ids, id)
	}
	for id := range live {
		if !seen[id] {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)

	out := make([]daemon.GUIMCPServerDTO, 0, len(ids))
	for _, id := range ids {
		sc, hasCfg := cfg.NativeAgent.MCPServers[id]
		st, hasLive := live[id]
		if !hasCfg && hasLive {
			sc = st.Config
		}
		state := "disconnected"
		if sc.Disabled {
			state = "disabled"
		} else if hasLive && st.State != "" {
			state = st.State
		}
		dto := daemon.GUIMCPServerDTO{
			ID:         id,
			Source:     st.Source,
			Transport:  sc.EffectiveTransport(),
			Command:    sc.Command,
			Args:       nonNilStrings(sc.Args),
			URL:        sc.URL,
			TimeoutSec: sc.EffectiveTimeoutSec(),
			Disabled:   sc.Disabled,
			State:      state,
			EnvKeys:    sortedMapKeys(sc.Env),
			HeaderKeys: sortedMapKeys(sc.Headers),
		}
		if dto.Source == "" {
			dto.Source = "global"
		}
		if hasLive {
			dto.ServerName = st.ServerName
			dto.ServerVersion = st.ServerVersion
			dto.ToolCount = len(st.Tools)
			dto.ResourceCount = len(st.Resources)
			dto.PromptCount = len(st.Prompts)
			dto.LastError = st.LastError
		}
		out = append(out, dto)
	}
	return out
}

func (m *WorkspaceManager) guiMCPAction(ctx context.Context, req daemon.GUIMCPActionRequest) (daemon.GUIMCPActionResponse, error) {
	cfgPath := m.guiConfigPath()
	op := strings.ToLower(strings.TrimSpace(req.Op))
	if op == "" {
		op = "list"
	}
	resp := daemon.GUIMCPActionResponse{OK: true}

	switch op {
	case "list":
		resp.Servers = m.listGUIMCPServers(req.Target)
		return resp, nil

	case "reconnect":
		id := strings.TrimSpace(req.ServerID)
		if id == "" {
			return resp, invalidControl("serverId is required")
		}
		_, _, ag, err := m.resolveAgentController(req.Target)
		if err != nil {
			return resp, err
		}
		rctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		msg, rerr := ag.ReconnectMCPServer(rctx, id)
		if rerr != nil {
			return resp, invalidControl(rerr.Error())
		}
		resp.Message = msg
		resp.Servers = m.listGUIMCPServers(req.Target)
		return resp, nil

	case "upsert":
		id := strings.TrimSpace(req.ServerID)
		if id == "" {
			return resp, invalidControl("serverId is required")
		}
		srv := config.MCPServerConfig{
			Transport:  strings.TrimSpace(req.Transport),
			Command:    strings.TrimSpace(req.Command),
			Args:       req.Args,
			URL:        strings.TrimSpace(req.URL),
			Env:        req.Env,
			Headers:    req.Headers,
			TimeoutSec: req.TimeoutSec,
			Disabled:   req.Disabled,
		}
		if err := config.ValidateMCPServerConfig(id, srv); err != nil {
			return resp, invalidControl(err.Error())
		}
		if err := config.UpdateNativeAgentConfig(cfgPath, func(na *config.NativeAgentConfig) error {
			if na.MCPServers == nil {
				na.MCPServers = map[string]config.MCPServerConfig{}
			}
			// Preserve existing env/headers when caller omits them on edit.
			if prev, exists := na.MCPServers[id]; exists {
				if len(srv.Env) == 0 && len(prev.Env) > 0 {
					srv.Env = prev.Env
				}
				if len(srv.Headers) == 0 && len(prev.Headers) > 0 {
					srv.Headers = prev.Headers
				}
			}
			na.MCPServers[id] = srv
			return nil
		}); err != nil {
			return resp, invalidControl(err.Error())
		}
		resp.Message = "Saved MCP server " + id

	case "delete":
		id := strings.TrimSpace(req.ServerID)
		if id == "" {
			return resp, invalidControl("serverId is required")
		}
		if err := config.UpdateNativeAgentConfig(cfgPath, func(na *config.NativeAgentConfig) error {
			delete(na.MCPServers, id)
			return nil
		}); err != nil {
			return resp, invalidControl(err.Error())
		}
		resp.Message = "Deleted MCP server " + id

	case "toggle":
		id := strings.TrimSpace(req.ServerID)
		if id == "" {
			return resp, invalidControl("serverId is required")
		}
		if err := config.UpdateNativeAgentConfig(cfgPath, func(na *config.NativeAgentConfig) error {
			sc, ok := na.MCPServers[id]
			if !ok {
				return fmt.Errorf("MCP server %q not found", id)
			}
			sc.Disabled = req.Disabled
			na.MCPServers[id] = sc
			return nil
		}); err != nil {
			return resp, invalidControl(err.Error())
		}
		if req.Disabled {
			resp.Message = "Disabled MCP server " + id
		} else {
			resp.Message = "Enabled MCP server " + id
		}

	default:
		return resp, invalidControl("unknown mcp action: " + req.Op)
	}

	if err := m.reloadGUIConfig(cfgPath); err != nil {
		return resp, invalidControl("reload config failed: " + err.Error())
	}
	resp.Servers = m.listGUIMCPServers(req.Target)
	return resp, nil
}

// --- Skills ---

func (m *WorkspaceManager) listGUISkills(ctx context.Context) []daemon.GUISkillDTO {
	m.mu.RLock()
	cfg := m.cfg
	wsRoot := m.root
	if aws := m.activeWorkspaceLocked(); aws != nil && aws.Root != "" {
		wsRoot = aws.Root
	}
	m.mu.RUnlock()

	cfgDir := ""
	if cfg.FilePath != "" {
		cfgDir = filepath.Dir(cfg.FilePath)
	} else if p := config.Path(); p != "" {
		cfgDir = filepath.Dir(p)
	}

	dctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cat := skills.Discover(dctx, skills.DiscoverOptions{
		WorkspaceRoot: wsRoot,
		ConfigDir:     cfgDir,
		Config:        cfg.NativeAgent.Skills,
	})
	raw := cat.All()
	out := make([]daemon.GUISkillDTO, 0, len(raw))
	for _, sk := range raw {
		out = append(out, daemon.GUISkillDTO{
			ID:            sk.ID,
			Name:          sk.Name,
			Description:   sk.Description,
			Scope:         string(sk.Scope),
			ScopeTag:      sk.ScopeTag(),
			SourceLabel:   sk.SourceLabel,
			FilePath:      sk.FilePath,
			Disabled:      sk.Disabled || cfg.NativeAgent.Skills.IsDisabled(sk.ID),
			UserInvocable: sk.UserInvocable,
		})
	}
	return out
}

func (m *WorkspaceManager) guiSkillsAction(ctx context.Context, req daemon.GUISkillsActionRequest) (daemon.GUISkillsActionResponse, error) {
	cfgPath := m.guiConfigPath()
	op := strings.ToLower(strings.TrimSpace(req.Op))
	if op == "" {
		op = "list"
	}
	resp := daemon.GUISkillsActionResponse{OK: true}

	if op == "toggle" {
		skID := strings.TrimSpace(req.SkillID)
		if skID == "" {
			return resp, invalidControl("skillId is required")
		}
		if err := config.UpdateNativeAgentConfig(cfgPath, func(na *config.NativeAgentConfig) error {
			next := make([]string, 0, len(na.Skills.Disabled)+1)
			for _, existing := range na.Skills.Disabled {
				if !strings.EqualFold(strings.TrimSpace(existing), skID) {
					next = append(next, existing)
				}
			}
			if req.Disabled {
				next = append(next, skID)
			}
			na.Skills.Disabled = next
			return nil
		}); err != nil {
			return resp, invalidControl(err.Error())
		}
		if err := m.reloadGUIConfig(cfgPath); err != nil {
			return resp, invalidControl("reload config failed: " + err.Error())
		}
		if req.Disabled {
			resp.Message = "Disabled skill " + skID
		} else {
			resp.Message = "Enabled skill " + skID
		}
	} else if op != "list" {
		return resp, invalidControl("unknown skills action: " + req.Op)
	}

	resp.Skills = m.listGUISkills(ctx)
	return resp, nil
}

// --- Native Agent Lifecycle Hooks ---

func (m *WorkspaceManager) listGUINativeHooks() []daemon.GUINativeHookDTO {
	m.mu.RLock()
	raw := append([]config.AgentHookConfig(nil), m.cfg.NativeAgent.Hooks...)
	m.mu.RUnlock()

	out := make([]daemon.GUINativeHookDTO, 0, len(raw))
	for i, h := range raw {
		out = append(out, daemon.GUINativeHookDTO{
			Index:      i,
			Event:      h.Event,
			MatchTool:  h.MatchTool,
			Command:    h.Command,
			Args:       nonNilStrings(h.Args),
			TimeoutSec: h.EffectiveTimeoutSec(),
			Disabled:   h.Disabled,
		})
	}
	return out
}

func (m *WorkspaceManager) guiNativeHooksAction(req daemon.GUINativeHooksActionRequest) (daemon.GUINativeHooksActionResponse, error) {
	cfgPath := m.guiConfigPath()
	op := strings.ToLower(strings.TrimSpace(req.Op))
	if op == "" {
		op = "list"
	}
	resp := daemon.GUINativeHooksActionResponse{OK: true}

	switch op {
	case "list":
		resp.Hooks = m.listGUINativeHooks()
		return resp, nil

	case "upsert":
		entry := config.AgentHookConfig{
			Event:      strings.TrimSpace(req.Event),
			MatchTool:  strings.TrimSpace(req.MatchTool),
			Command:    strings.TrimSpace(req.Command),
			Args:       req.Args,
			TimeoutSec: req.TimeoutSec,
			Disabled:   req.Disabled,
		}
		if err := config.UpdateNativeAgentConfig(cfgPath, func(na *config.NativeAgentConfig) error {
			if req.Index >= 0 && req.Index < len(na.Hooks) {
				na.Hooks[req.Index] = entry
			} else {
				na.Hooks = append(na.Hooks, entry)
			}
			return nil
		}); err != nil {
			return resp, invalidControl(err.Error())
		}
		resp.Message = "Saved lifecycle hook"

	case "delete":
		if err := config.UpdateNativeAgentConfig(cfgPath, func(na *config.NativeAgentConfig) error {
			if req.Index < 0 || req.Index >= len(na.Hooks) {
				return fmt.Errorf("hook index %d out of range", req.Index)
			}
			na.Hooks = append(na.Hooks[:req.Index], na.Hooks[req.Index+1:]...)
			return nil
		}); err != nil {
			return resp, invalidControl(err.Error())
		}
		resp.Message = "Deleted lifecycle hook"

	case "toggle":
		if err := config.UpdateNativeAgentConfig(cfgPath, func(na *config.NativeAgentConfig) error {
			if req.Index < 0 || req.Index >= len(na.Hooks) {
				return fmt.Errorf("hook index %d out of range", req.Index)
			}
			na.Hooks[req.Index].Disabled = req.Disabled
			return nil
		}); err != nil {
			return resp, invalidControl(err.Error())
		}
		resp.Message = "Updated lifecycle hook"

	default:
		return resp, invalidControl("unknown native_hooks action: " + req.Op)
	}

	if err := m.reloadGUIConfig(cfgPath); err != nil {
		return resp, invalidControl("reload config failed: " + err.Error())
	}
	resp.Hooks = m.listGUINativeHooks()
	return resp, nil
}

// --- YAML Workflows & Schedules ---

func (m *WorkspaceManager) listGUIWorkflowSchedules(ctx context.Context) ([]daemon.GUIWorkflowScheduleDTO, error) {
	out, err := m.Orchestrate(ctx, orchestration.Request{Op: "workflow.list"})
	if err != nil {
		return make([]daemon.GUIWorkflowScheduleDTO, 0), err
	}
	schedules := make([]daemon.GUIWorkflowScheduleDTO, 0, len(out.Schedules))
	for _, s := range out.Schedules {
		name := s.ID
		taskCount := 0
		maxParallel := 0
		if s.Workflow != nil {
			if s.Workflow.Name != "" {
				name = s.Workflow.Name
			}
			taskCount = len(s.Workflow.Tasks)
			maxParallel = s.Workflow.MaxParallel
		}
		schedules = append(schedules, daemon.GUIWorkflowScheduleDTO{
			ID:          s.ID,
			Name:        name,
			EverySec:    int64(s.Every / time.Second),
			NextMs:      s.Next.UnixMilli(),
			TaskCount:   taskCount,
			MaxParallel: maxParallel,
		})
	}
	return schedules, nil
}

func (m *WorkspaceManager) guiWorkflowAction(ctx context.Context, req daemon.GUIWorkflowActionRequest) (daemon.GUIWorkflowActionResponse, error) {
	op := strings.ToLower(strings.TrimSpace(req.Op))
	if op == "" {
		op = "list"
	}
	resp := daemon.GUIWorkflowActionResponse{
		OK:        true,
		Schedules: make([]daemon.GUIWorkflowScheduleDTO, 0),
	}

	switch op {
	case "list":
		scheds, err := m.listGUIWorkflowSchedules(ctx)
		if err != nil {
			return resp, invalidControl(err.Error())
		}
		resp.Schedules = scheds
		return resp, nil

	case "run":
		wf, err := orchestration.ParseWorkflow([]byte(req.YAML))
		if err != nil {
			return resp, invalidControl("invalid workflow YAML: " + err.Error())
		}
		out, err := m.Orchestrate(ctx, orchestration.Request{Op: "workflow.run", Workflow: wf})
		if err != nil {
			return resp, invalidControl(err.Error())
		}
		resp.RunID = out.RunID
		resp.Message = "Started workflow " + wf.Name

	case "schedule":
		if req.EveryMinutes < 1 {
			return resp, invalidControl("everyMinutes must be >= 1")
		}
		wf, err := orchestration.ParseWorkflow([]byte(req.YAML))
		if err != nil {
			return resp, invalidControl("invalid workflow YAML: " + err.Error())
		}
		_, err = m.Orchestrate(ctx, orchestration.Request{
			Op:       "workflow.schedule",
			Workflow: wf,
			Every:    time.Duration(req.EveryMinutes) * time.Minute,
		})
		if err != nil {
			return resp, invalidControl(err.Error())
		}
		resp.Message = fmt.Sprintf("Scheduled workflow %s every %dm", wf.Name, req.EveryMinutes)

	case "unschedule":
		id := strings.TrimSpace(req.ScheduleID)
		if id == "" {
			return resp, invalidControl("scheduleId is required")
		}
		if _, err := m.Orchestrate(ctx, orchestration.Request{Op: "workflow.unschedule", ID: id}); err != nil {
			return resp, invalidControl(err.Error())
		}
		resp.Message = "Removed schedule " + id

	default:
		return resp, invalidControl("unknown workflow action: " + req.Op)
	}

	scheds, _ := m.listGUIWorkflowSchedules(ctx)
	resp.Schedules = scheds
	return resp, nil
}
