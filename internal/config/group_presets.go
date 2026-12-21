package config

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// GroupPresetPolicy configures routing and Loop Guard overrides for a group preset.
type GroupPresetPolicy struct {
	DispatchMode          *string `json:"dispatchMode,omitempty"`
	MaxAgentHops          *int    `json:"maxAgentHops,omitempty"`
	MaxDispatchesPerRound *int    `json:"maxDispatchesPerRound,omitempty"`
	MaxParallelAgents     *int    `json:"maxParallelAgents,omitempty"`
	RoundTimeoutSec       *int    `json:"roundTimeoutSec,omitempty"`
	RequireMention        *bool   `json:"requireMention,omitempty"`
	AllowAgentMentions    *bool   `json:"allowAgentMentions,omitempty"`
	AutoAgentMentions     *bool   `json:"autoAgentMentions,omitempty"`
	AllowAgentBroadcast   *bool   `json:"allowAgentBroadcast,omitempty"`
	ReplyTimeoutSec       *int    `json:"replyTimeoutSec,omitempty"`
}

// Clone returns a deep copy of the policy patch.
func (p *GroupPresetPolicy) Clone() *GroupPresetPolicy {
	if p == nil {
		return nil
	}
	cp := *p
	if p.DispatchMode != nil {
		v := *p.DispatchMode
		cp.DispatchMode = &v
	}
	if p.MaxAgentHops != nil {
		v := *p.MaxAgentHops
		cp.MaxAgentHops = &v
	}
	if p.MaxDispatchesPerRound != nil {
		v := *p.MaxDispatchesPerRound
		cp.MaxDispatchesPerRound = &v
	}
	if p.MaxParallelAgents != nil {
		v := *p.MaxParallelAgents
		cp.MaxParallelAgents = &v
	}
	if p.RoundTimeoutSec != nil {
		v := *p.RoundTimeoutSec
		cp.RoundTimeoutSec = &v
	}
	if p.RequireMention != nil {
		v := *p.RequireMention
		cp.RequireMention = &v
	}
	if p.AllowAgentMentions != nil {
		v := *p.AllowAgentMentions
		cp.AllowAgentMentions = &v
	}
	if p.AutoAgentMentions != nil {
		v := *p.AutoAgentMentions
		cp.AutoAgentMentions = &v
	}
	if p.AllowAgentBroadcast != nil {
		v := *p.AllowAgentBroadcast
		cp.AllowAgentBroadcast = &v
	}
	if p.ReplyTimeoutSec != nil {
		v := *p.ReplyTimeoutSec
		cp.ReplyTimeoutSec = &v
	}
	return &cp
}

// GroupPresetMember describes one member spawned when creating a group from a preset.
type GroupPresetMember struct {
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

// Clone returns a deep copy of a preset member definition.
func (m GroupPresetMember) Clone() GroupPresetMember {
	cp := m
	if m.Hidden != nil {
		v := *m.Hidden
		cp.Hidden = &v
	}
	return cp
}

// GroupPreset defines a reusable Agent Group template (topic, policy patch, members).
type GroupPreset struct {
	ID          string              `json:"-"`
	Description string              `json:"description,omitempty"`
	Topic       string              `json:"topic,omitempty"`
	Policy      *GroupPresetPolicy  `json:"policy,omitempty"`
	Members     []GroupPresetMember `json:"members,omitempty"`
	Source      string              `json:"-"`
}

// Clone returns a deep copy of the group preset.
func (p GroupPreset) Clone() GroupPreset {
	cp := p
	cp.Policy = p.Policy.Clone()
	if len(p.Members) > 0 {
		cp.Members = make([]GroupPresetMember, len(p.Members))
		for i, m := range p.Members {
			cp.Members[i] = m.Clone()
		}
	}
	return cp
}

var (
	groupPresetIDRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,47}$`)
	groupPresetAliasRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)
	reservedGroupAlias = map[string]bool{
		"all": true, "everyone": true, "human": true, "system": true, "here": true,
	}
)

func normalizeGroupPresetID(id string) string {
	return strings.ToLower(strings.TrimSpace(id))
}

func intPtr(v int) *int       { return &v }
func strPtr(v string) *string { return &v }

// BuiltinGroupPresets returns the built-in Agent Group presets shipped with Dodo.
// Users may override any built-in preset by defining the same key in global or project config.
func BuiltinGroupPresets() map[string]GroupPreset {
	return map[string]GroupPreset{
		"review-council": {
			ID:          "review-council",
			Description: "Independent code review council (codex, claude, dodo)",
			Topic:       "Independent multi-agent code review",
			Policy: &GroupPresetPolicy{
				DispatchMode:          strPtr("independent"),
				MaxAgentHops:          intPtr(2),
				MaxDispatchesPerRound: intPtr(12),
				MaxParallelAgents:     intPtr(3),
				RoundTimeoutSec:       intPtr(600),
				RequireMention:        BoolPtr(true),
			},
			Members: []GroupPresetMember{
				{Agent: "codex", Alias: "codex", Role: "Reviewer (regressions)", Hidden: BoolPtr(true)},
				{Agent: "claude", Alias: "claude", Role: "Reviewer (tests)", Hidden: BoolPtr(true)},
				{Agent: NativeAgentID, Alias: NativeAgentID, Role: "Summarizer", Hidden: BoolPtr(true)},
			},
			Source: "builtin",
		},
		"pair-dev": {
			ID:          "pair-dev",
			Description: "Pair development (dodo driver + codex reviewer)",
			Topic:       "Pair development and review",
			Policy: &GroupPresetPolicy{
				DispatchMode:          strPtr("sequential"),
				MaxAgentHops:          intPtr(3),
				MaxDispatchesPerRound: intPtr(12),
				MaxParallelAgents:     intPtr(2),
				RoundTimeoutSec:       intPtr(600),
				RequireMention:        BoolPtr(true),
			},
			Members: []GroupPresetMember{
				{Agent: NativeAgentID, Alias: NativeAgentID, Role: "Driver", Hidden: BoolPtr(true)},
				{Agent: "codex", Alias: "codex", Role: "Reviewer", Hidden: BoolPtr(true)},
			},
			Source: "builtin",
		},
	}
}

// EffectiveGroupPresets returns built-in presets merged with user-configured presets
// (global and project layers already merged by key in Config.GroupPresets).
func (c Config) EffectiveGroupPresets() map[string]GroupPreset {
	out := BuiltinGroupPresets()
	for rawID, p := range c.GroupPresets {
		id := normalizeGroupPresetID(rawID)
		if id == "" {
			continue
		}
		cp := p.Clone()
		cp.ID = id
		if cp.Source == "" {
			if src, ok := c.Sources["groupPresets."+rawID]; ok && src != "" {
				cp.Source = string(src)
			} else {
				cp.Source = string(SourceGlobal)
			}
		}
		out[id] = cp
	}
	return out
}

// SortedGroupPresets returns all effective group presets ordered by ID.
func (c Config) SortedGroupPresets() []GroupPreset {
	eff := c.EffectiveGroupPresets()
	keys := make([]string, 0, len(eff))
	for k := range eff {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]GroupPreset, 0, len(keys))
	for _, k := range keys {
		out = append(out, eff[k])
	}
	return out
}

// ResolveGroupPreset looks up a group preset by ID (case-insensitive).
func (c Config) ResolveGroupPreset(id string) (GroupPreset, bool) {
	norm := normalizeGroupPresetID(id)
	if norm == "" {
		return GroupPreset{}, false
	}
	p, ok := c.EffectiveGroupPresets()[norm]
	return p, ok
}

// ValidateGroupPresets validates user-supplied group presets.
func ValidateGroupPresets(presets map[string]GroupPreset) error {
	for rawID, p := range presets {
		id := normalizeGroupPresetID(rawID)
		if !groupPresetIDRe.MatchString(id) {
			return fmt.Errorf("groupPresets.%s: invalid preset ID (use letters, digits, '.', '_', '-')", rawID)
		}
		if p.Policy != nil {
			if p.Policy.DispatchMode != nil {
				switch strings.ToLower(strings.TrimSpace(*p.Policy.DispatchMode)) {
				case "", "parallel", "sequential", "independent":
				default:
					return fmt.Errorf("groupPresets.%s.policy.dispatchMode: must be parallel, sequential, or independent", rawID)
				}
			}
			if p.Policy.MaxAgentHops != nil && (*p.Policy.MaxAgentHops < 0 || *p.Policy.MaxAgentHops > 10) {
				return fmt.Errorf("groupPresets.%s.policy.maxAgentHops: must be between 0 and 10", rawID)
			}
			if p.Policy.MaxDispatchesPerRound != nil && (*p.Policy.MaxDispatchesPerRound < 1 || *p.Policy.MaxDispatchesPerRound > 128) {
				return fmt.Errorf("groupPresets.%s.policy.maxDispatchesPerRound: must be between 1 and 128", rawID)
			}
			if p.Policy.MaxParallelAgents != nil && (*p.Policy.MaxParallelAgents < 1 || *p.Policy.MaxParallelAgents > 16) {
				return fmt.Errorf("groupPresets.%s.policy.maxParallelAgents: must be between 1 and 16", rawID)
			}
			if p.Policy.RoundTimeoutSec != nil && (*p.Policy.RoundTimeoutSec < 1 || *p.Policy.RoundTimeoutSec > 86400) {
				return fmt.Errorf("groupPresets.%s.policy.roundTimeoutSec: must be between 1 and 86400", rawID)
			}
			if p.Policy.ReplyTimeoutSec != nil && (*p.Policy.ReplyTimeoutSec < 10 || *p.Policy.ReplyTimeoutSec > 3600) {
				return fmt.Errorf("groupPresets.%s.policy.replyTimeoutSec: must be between 10 and 3600", rawID)
			}
		}
		seenAliases := make(map[string]bool, len(p.Members))
		for i, m := range p.Members {
			if strings.TrimSpace(m.Agent) == "" {
				return fmt.Errorf("groupPresets.%s.members[%d].agent: is required", rawID, i)
			}
			if rawAlias := strings.TrimSpace(m.Alias); rawAlias != "" {
				normAlias := strings.ToLower(strings.TrimPrefix(rawAlias, "@"))
				if !groupPresetAliasRe.MatchString(normAlias) || reservedGroupAlias[normAlias] {
					return fmt.Errorf("groupPresets.%s.members[%d].alias: invalid or reserved alias %q", rawID, i, m.Alias)
				}
				if seenAliases[normAlias] {
					return fmt.Errorf("groupPresets.%s.members[%d].alias: duplicate alias %q", rawID, i, m.Alias)
				}
				seenAliases[normAlias] = true
			}
			switch strings.ToLower(strings.TrimSpace(m.Worktree)) {
			case "", "shared", "worktree", "new":
			default:
				return fmt.Errorf("groupPresets.%s.members[%d].worktree: must be shared, worktree, or new", rawID, i)
			}
			if pm := strings.TrimSpace(m.PrivilegeMode); pm != "" {
				if !strings.EqualFold(strings.TrimSpace(m.Agent), "codex") {
					return fmt.Errorf("groupPresets.%s.members[%d].privilegeMode: unsupported for %s", rawID, i, m.Agent)
				}
				switch pm {
				case "full", "workspace-write", "read-only", "default":
				default:
					return fmt.Errorf("groupPresets.%s.members[%d].privilegeMode: must be full, workspace-write, read-only, or default", rawID, i)
				}
			}
		}
	}
	return nil
}

func cloneGroupPresetsMap(m map[string]GroupPreset) map[string]GroupPreset {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]GroupPreset, len(m))
	for k, v := range m {
		out[k] = v.Clone()
	}
	return out
}
