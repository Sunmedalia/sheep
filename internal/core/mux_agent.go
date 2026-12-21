package core

import (
	"context"
	"fmt"
	"strings"

	"dodo/internal/daemon"
)

// --- AI-Agent Native Control Plane ---

func (m *WorkspaceManager) muxPermissions(req daemon.MuxPermissionsRequest) (daemon.MuxPermissionsResponse, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []daemon.MuxPermissionInfo
	if strings.TrimSpace(req.Target) != "" {
		ws, p, err := m.resolveTargetLocked(req.Target)
		if err != nil {
			return daemon.MuxPermissionsResponse{}, err
		}
		if p.Agent != nil {
			for _, perm := range p.Agent.Snapshot().Permissions {
				out = append(out, permissionToDTO(ws.ID, p.ID, perm))
			}
		}
		return daemon.MuxPermissionsResponse{Permissions: out}, nil
	}
	for _, ws := range m.workspaces {
		for _, tab := range ws.tabs {
			for _, id := range tab.allPaneIDs() {
				if p := ws.Panes[id]; p != nil && p.Agent != nil {
					for _, perm := range p.Agent.Snapshot().Permissions {
						out = append(out, permissionToDTO(ws.ID, p.ID, perm))
					}
				}
			}
		}
	}
	return daemon.MuxPermissionsResponse{Permissions: out}, nil
}

func (m *WorkspaceManager) muxApprove(req daemon.MuxApproveRequest) (daemon.MuxApproveResponse, error) {
	decision := strings.ToLower(strings.TrimSpace(req.Decision))
	switch decision {
	case "allow", "allow_once", "once", "yes", "y":
		decision = "allow_once"
	case "always", "allow_always":
		decision = "allow_always"
	case "deny", "reject", "no", "n":
		decision = "reject"
	case "cancel":
		decision = "cancel"
	default:
		return daemon.MuxApproveResponse{}, invalidControl("invalid decision " + req.Decision + " (use allow|always|deny|cancel)")
	}

	m.mu.RLock()
	var targetWS *Workspace
	var targetPane *Pane
	var permID string

	if strings.TrimSpace(req.Target) != "" {
		ws, p, err := m.resolveTargetLocked(req.Target)
		if err != nil {
			m.mu.RUnlock()
			return daemon.MuxApproveResponse{}, err
		}
		targetWS, targetPane = ws, p
	} else {
		// Search for matching permission ID or first pending permission across all workspaces.
		for _, ws := range m.workspaces {
			for _, tab := range ws.tabs {
				for _, id := range tab.allPaneIDs() {
					p := ws.Panes[id]
					if p == nil || p.Agent == nil {
						continue
					}
					for _, perm := range p.Agent.Snapshot().Permissions {
						if req.PermissionID == "" || perm.ID == req.PermissionID {
							targetWS, targetPane, permID = ws, p, perm.ID
							break
						}
					}
					if targetPane != nil {
						break
					}
				}
				if targetPane != nil {
					break
				}
			}
			if targetPane != nil {
				break
			}
		}
	}
	if targetPane == nil || targetPane.Agent == nil {
		m.mu.RUnlock()
		return daemon.MuxApproveResponse{}, notFoundControl("no agent pane with pending permission found")
	}
	agentCtrl := targetPane.Agent
	wsID, paneID := targetWS.ID, targetPane.ID
	if permID == "" {
		permID = strings.TrimSpace(req.PermissionID)
		if permID == "" {
			if perms := agentCtrl.Snapshot().Permissions; len(perms) > 0 {
				permID = perms[0].ID
			}
		}
	}
	m.mu.RUnlock()

	if !agentCtrl.ResolvePermission(permID, decision) {
		return daemon.MuxApproveResponse{}, invalidControl("could not resolve permission (not found or allow_always not permitted for high-risk command)")
	}
	return daemon.MuxApproveResponse{
		OK:           true,
		WorkspaceID:  wsID,
		PaneID:       paneID,
		PermissionID: permID,
		Decision:     decision,
	}, nil
}

func (m *WorkspaceManager) muxAgent(ctx context.Context, req daemon.MuxAgentRequest) (daemon.MuxAgentResponse, error) {
	target := strings.TrimSpace(req.Target)
	if target == "" {
		target = "agent"
	}
	m.mu.RLock()
	ws, p, err := m.resolveTargetLocked(target)
	if err != nil {
		m.mu.RUnlock()
		return daemon.MuxAgentResponse{}, err
	}
	if p.Kind != PaneAgent || p.Agent == nil {
		m.mu.RUnlock()
		return daemon.MuxAgentResponse{}, invalidControl(fmt.Sprintf("pane p%d is not an agent pane", p.ID))
	}
	ag := p.Agent
	wsID, paneID := ws.ID, p.ID
	m.mu.RUnlock()

	op := strings.ToLower(strings.TrimSpace(req.Op))
	resp := daemon.MuxAgentResponse{
		OK:          true,
		WorkspaceID: wsID,
		PaneID:      paneID,
		Op:          op,
	}
	switch op {
	case "cancel":
		ag.Cancel()
		resp.Message = "cancelled"
	case "mode":
		if strings.TrimSpace(req.Value) == "" {
			return daemon.MuxAgentResponse{}, invalidControl("mode value is required (auto|plan|ask|review|bypass)")
		}
		if err := ag.SetMode(strings.TrimSpace(req.Value)); err != nil {
			return daemon.MuxAgentResponse{}, invalidControl(err.Error())
		}
		resp.Mode = ag.Snapshot().Mode
	case "model":
		provID := strings.TrimSpace(req.ProviderID)
		model := strings.TrimSpace(req.Value)
		if provID == "" && strings.Contains(model, "/") {
			if p0, m0, ok := strings.Cut(model, "/"); ok {
				provID, model = strings.TrimSpace(p0), strings.TrimSpace(m0)
			}
		}
		if model == "" {
			return daemon.MuxAgentResponse{}, invalidControl("model value is required (e.g. provider/model or model-id)")
		}
		if provID == "" {
			provID = ag.Snapshot().ProviderID
		}
		if err := ag.SetNativeProviderModel(provID, model); err != nil {
			return daemon.MuxAgentResponse{}, invalidControl(err.Error())
		}
		snap := ag.Snapshot()
		resp.Model = snap.Model
	case "switch":
		if strings.TrimSpace(req.Value) == "" {
			return daemon.MuxAgentResponse{}, invalidControl("agent id is required")
		}
		if err := ag.SwitchAgent(strings.TrimSpace(req.Value)); err != nil {
			return daemon.MuxAgentResponse{}, invalidControl(err.Error())
		}
		resp.AgentID = ag.Snapshot().AgentID
	case "queue":
		if strings.TrimSpace(req.Value) == "" {
			return daemon.MuxAgentResponse{}, invalidControl("queue prompt is required")
		}
		if err := ag.Queue(req.Value, nil, req.FollowUp); err != nil {
			return daemon.MuxAgentResponse{}, invalidControl(err.Error())
		}
		resp.Message = "queued"
	case "clear":
		if err := ag.Clear(); err != nil {
			return daemon.MuxAgentResponse{}, invalidControl(err.Error())
		}
		resp.Message = "cleared"
	case "compact":
		msg, err := ag.CompactWithFocus(ctx, req.Value)
		if err != nil {
			return daemon.MuxAgentResponse{}, invalidControl(err.Error())
		}
		resp.Message = msg
	case "rewind":
		msg, err := ag.RewindTo(ctx, req.Value)
		if err != nil {
			return daemon.MuxAgentResponse{}, invalidControl(err.Error())
		}
		resp.Message = msg
	case "resume":
		sid := strings.TrimSpace(req.Value)
		if sid == "" {
			return daemon.MuxAgentResponse{}, invalidControl("session id is required for resume")
		}
		if err := ag.ResumeSession(sid); err != nil {
			return daemon.MuxAgentResponse{}, invalidControl(err.Error())
		}
		resp.Message = "resumed " + sid
	default:
		return daemon.MuxAgentResponse{}, invalidControl("unknown agent op " + req.Op + " (use cancel|mode|model|switch|queue|clear|compact|rewind|resume)")
	}
	return resp, nil
}
