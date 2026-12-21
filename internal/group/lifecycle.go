package group

import (
	"encoding/json"
	"time"
)

// PresetMemberInfo describes a member template inside a group preset.
type PresetMemberInfo struct {
	Agent         string `json:"agent"`
	Alias         string `json:"alias,omitempty"`
	Role          string `json:"role,omitempty"`
	Provider      string `json:"provider,omitempty"`
	Model         string `json:"model,omitempty"`
	PrivilegeMode string `json:"privilegeMode,omitempty"`
	Effort        string `json:"effort,omitempty"`
	Worktree      string `json:"worktree,omitempty"`
	Hidden        *bool  `json:"hidden,omitempty"`
}

// PresetInfo describes an available group preset returned by group.presets.
type PresetInfo struct {
	ID          string             `json:"id"`
	Description string             `json:"description,omitempty"`
	Topic       string             `json:"topic,omitempty"`
	Policy      *PolicyPatch       `json:"policy,omitempty"`
	Members     []PresetMemberInfo `json:"members,omitempty"`
	Source      string             `json:"source,omitempty"`
}

// PresetMemberResult summarizes the outcome for one preset member during creation.
type PresetMemberResult struct {
	Alias   string `json:"alias"`
	AgentID string `json:"agentId"`
	Status  string `json:"status"` // "added" | "skipped"
	PaneRef string `json:"paneRef,omitempty"`
	Error   string `json:"error,omitempty"`
}

// PresetCreateResult is returned when creating a group from a preset.
type PresetCreateResult struct {
	PresetID string               `json:"presetId"`
	Group    Group                `json:"group"`
	Added    []Member             `json:"added,omitempty"`
	Results  []PresetMemberResult `json:"results,omitempty"`
	Skipped  []PresetMemberResult `json:"skipped,omitempty"`
}

// UpdateMemberRequest specifies hot-editable fields for an existing group member.
// Pointer fields allow distinguishing "omitted (leave unchanged)" from "explicitly cleared".
type UpdateMemberRequest struct {
	Group            string  `json:"group"`
	Member           string  `json:"member"` // alias or member ID
	NewAlias         string  `json:"newAlias,omitempty"`
	Role             *string `json:"role,omitempty"`
	ProviderOverride *string `json:"providerOverride,omitempty"`
	ModelOverride    *string `json:"modelOverride,omitempty"`
	PrivilegeMode    *string `json:"privilegeMode,omitempty"`
	ReasoningEffort  *string `json:"reasoningEffort,omitempty"`
	WorktreeMode     *string `json:"worktreeMode,omitempty"`
	Restart          bool    `json:"restart,omitempty"`
}

// SetGroupArchived marks a group as archived (archived=true) or active (archived=false)
// without upgrading the SQLite schema version.
func (s *Store) SetGroupArchived(groupRef string, archived bool) (Group, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, err := s.getGroupLocked(nil, groupRef)
	if err != nil {
		return Group{}, err
	}
	archInt := 0
	if archived {
		archInt = 1
	}
	now := time.Now()
	if _, err := s.db.Exec(`UPDATE groups SET archived = ?, updated_at = ? WHERE id = ?`, archInt, now.UnixMilli(), g.ID); err != nil {
		return Group{}, err
	}
	s.bumpVersion()
	g.Archived = archived
	g.UpdatedAt = now
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM group_members WHERE group_id = ?`, g.ID).Scan(&g.MemberCount)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM group_messages WHERE group_id = ?`, g.ID).Scan(&g.MsgCount)
	return g, nil
}

// ListGroupsWithOptions returns groups with member and message counts.
// When includeArchived is false, archived groups are omitted.
func (s *Store) ListGroupsWithOptions(includeArchived bool) ([]Group, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	where := "WHERE g.archived = 0"
	if includeArchived {
		where = ""
	}
	rows, err := s.db.Query(
		`SELECT g.id, g.name, g.topic, g.workspace_id, g.policy_json,
		        g.consecutive_hops, g.loop_paused, g.loop_pause_reason, g.pending_json,
		        g.archived, g.created_at, g.updated_at,
		        (SELECT COUNT(*) FROM group_members m WHERE m.group_id = g.id),
		        (SELECT COUNT(*) FROM group_messages msg WHERE msg.group_id = g.id)
		 FROM groups g
		 ` + where + `
		 ORDER BY g.archived ASC, g.updated_at DESC, g.name ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Group
	for rows.Next() {
		var g Group
		var policyRaw, pendingRaw []byte
		var pausedInt, archivedInt int
		var createdMs, updatedMs int64
		if err := rows.Scan(
			&g.ID, &g.Name, &g.Topic, &g.WorkspaceID, &policyRaw,
			&g.LoopGuard.ConsecutiveHops, &pausedInt, &g.LoopGuard.PauseReason, &pendingRaw,
			&archivedInt, &createdMs, &updatedMs,
			&g.MemberCount, &g.MsgCount,
		); err != nil {
			return nil, err
		}
		g.LoopGuard.Paused = pausedInt != 0
		g.Archived = archivedInt != 0
		g.CreatedAt = time.UnixMilli(createdMs)
		g.UpdatedAt = time.UnixMilli(updatedMs)
		g.Policy = DefaultPolicy()
		if len(policyRaw) > 0 {
			_ = json.Unmarshal(policyRaw, &g.Policy)
			g.Policy = g.Policy.Normalize()
		}
		if len(pendingRaw) > 0 {
			_ = json.Unmarshal(pendingRaw, &g.LoopGuard.Pending)
		}
		out = append(out, g)
	}
	return out, rows.Err()
}
