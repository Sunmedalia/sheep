package core

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"dodo/internal/config"
	"dodo/internal/group"
)

func presetPolicyToPatch(p *config.GroupPresetPolicy) *group.PolicyPatch {
	if p == nil {
		return nil
	}
	return &group.PolicyPatch{
		DispatchMode:          p.DispatchMode,
		MaxAgentHops:          p.MaxAgentHops,
		MaxDispatchesPerRound: p.MaxDispatchesPerRound,
		MaxParallelAgents:     p.MaxParallelAgents,
		RoundTimeoutSec:       p.RoundTimeoutSec,
		RequireMention:        p.RequireMention,
		AllowAgentMentions:    p.AllowAgentMentions,
		AutoAgentMentions:     p.AutoAgentMentions,
		AllowAgentBroadcast:   p.AllowAgentBroadcast,
		ReplyTimeoutSec:       p.ReplyTimeoutSec,
	}
}

// ListGroupPresets returns all effective group presets (built-ins merged with global/project config).
func (m *WorkspaceManager) ListGroupPresets() []group.PresetInfo {
	presets := m.Config().SortedGroupPresets()
	out := make([]group.PresetInfo, 0, len(presets))
	for _, p := range presets {
		info := group.PresetInfo{
			ID:          p.ID,
			Description: p.Description,
			Topic:       p.Topic,
			Policy:      presetPolicyToPatch(p.Policy),
			Source:      p.Source,
		}
		if len(p.Members) > 0 {
			info.Members = make([]group.PresetMemberInfo, len(p.Members))
			for i, pm := range p.Members {
				info.Members[i] = group.PresetMemberInfo{
					Agent:         pm.Agent,
					Alias:         pm.Alias,
					Role:          pm.Role,
					Provider:      pm.Provider,
					Model:         pm.Model,
					Effort:        pm.Effort,
					PrivilegeMode: pm.PrivilegeMode,
					Worktree:      pm.Worktree,
					Hidden:        pm.Hidden,
				}
			}
		}
		out = append(out, info)
	}
	return out
}

// CreateGroupFromPreset creates a group from presetID and spawns each configured member.
// If an individual member fails to launch (e.g., an external CLI is not installed),
// it is recorded in result.Skipped instead of aborting group creation.
func (m *WorkspaceManager) CreateGroupFromPreset(
	ctx context.Context,
	name, topic, presetID string,
	wsID int,
	overridePolicy *group.GroupPolicy,
	patch *group.PolicyPatch,
) (group.PresetCreateResult, error) {
	cfg := m.Config()
	preset, ok := cfg.ResolveGroupPreset(presetID)
	if !ok {
		all := cfg.SortedGroupPresets()
		ids := make([]string, 0, len(all))
		for _, p := range all {
			ids = append(ids, p.ID)
		}
		return group.PresetCreateResult{}, fmt.Errorf("unknown group preset %q (available: %s)", presetID, strings.Join(ids, ", "))
	}

	eng, _, err := m.groupEngine()
	if err != nil {
		return group.PresetCreateResult{}, err
	}

	pol := group.DefaultPolicy()
	if preset.Policy != nil {
		pol = presetPolicyToPatch(preset.Policy).Apply(pol)
	}
	if overridePolicy != nil {
		pol = overridePolicy.Normalize()
	}
	if patch != nil {
		pol = patch.Apply(pol)
	}

	effTopic := strings.TrimSpace(topic)
	if effTopic == "" {
		effTopic = strings.TrimSpace(preset.Topic)
	}
	if wsID == 0 {
		m.mu.RLock()
		if ws := m.activeWorkspaceLocked(); ws != nil {
			wsID = ws.ID
		}
		m.mu.RUnlock()
	}

	g, err := eng.Store().CreateGroup(name, effTopic, wsID, pol)
	if err != nil {
		return group.PresetCreateResult{}, err
	}
	m.publishGroupEvent("group.created", g.ID, "", g.Name, g.Topic)

	res := group.PresetCreateResult{
		PresetID: preset.ID,
		Group:    g,
	}
	for _, pm := range preset.Members {
		agentID := strings.ToLower(strings.TrimSpace(pm.Agent))
		alias := strings.TrimSpace(pm.Alias)
		if alias == "" {
			alias = group.SanitizeAlias(agentID)
		}
		hidden := true
		if pm.Hidden != nil {
			hidden = *pm.Hidden
		}
		wtMode := group.WorktreeShared
		if strings.EqualFold(strings.TrimSpace(pm.Worktree), group.WorktreeIsolated) || strings.EqualFold(strings.TrimSpace(pm.Worktree), "new") {
			wtMode = group.WorktreeIsolated
		}
		provOverride := strings.TrimSpace(pm.Provider)
		modelOverride := strings.TrimSpace(pm.Model)
		if agentID == config.NativeAgentID && provOverride == "" && strings.Contains(modelOverride, "/") {
			p, mdl, _ := strings.Cut(modelOverride, "/")
			provOverride, modelOverride = strings.TrimSpace(p), strings.TrimSpace(mdl)
		}

		mem, merr := m.AddGroupMember(ctx, group.AddMemberRequest{
			Group:            g.ID,
			AgentID:          agentID,
			Alias:            alias,
			Role:             strings.TrimSpace(pm.Role),
			Source:           group.SourceSpawned,
			WorktreeMode:     wtMode,
			ManagedHidden:    &hidden,
			ProviderOverride: provOverride,
			ModelOverride:    modelOverride,
			ReasoningEffort:  strings.TrimSpace(pm.Effort),
			PrivilegeMode:    pm.PrivilegeMode,
			AutoSuffixAlias:  strings.TrimSpace(pm.Alias) == "",
		})
		if merr != nil {
			if ctx.Err() != nil || errors.Is(merr, context.Canceled) || errors.Is(merr, context.DeadlineExceeded) {
				if refreshed, rerr := eng.Store().GetGroup(g.ID); rerr == nil {
					res.Group = refreshed
				}
				if ctx.Err() != nil {
					return res, ctx.Err()
				}
				return res, merr
			}
			skip := group.PresetMemberResult{
				Alias:   strings.TrimPrefix(alias, "@"),
				AgentID: agentID,
				Status:  "skipped",
				Error:   merr.Error(),
			}
			res.Skipped = append(res.Skipped, skip)
			res.Results = append(res.Results, skip)
			continue
		}
		added := group.PresetMemberResult{
			Alias:   mem.Alias,
			AgentID: mem.AgentID,
			Status:  "added",
			PaneRef: mem.PaneRef,
		}
		res.Added = append(res.Added, mem)
		res.Results = append(res.Results, added)
	}

	if refreshed, rerr := eng.Store().GetGroup(g.ID); rerr == nil {
		res.Group = refreshed
	}
	return res, nil
}
