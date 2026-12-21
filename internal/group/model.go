package group

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

const (
	Action                 = "mux.group"
	MaxMessageBytes        = 32768
	MaxTopicBytes          = 240
	DefaultMaxHops         = 3
	MaxAllowedHops         = 10
	DefaultReplyTimeoutSec = 300
	MinReplyTimeoutSec     = 10
	MaxReplyTimeoutSec     = 3600
	DefaultContextMsgs     = 20
	DefaultContextBytes    = 12288
	DefaultGroupName       = "general"
)

// Dispatch statuses.
const (
	DispatchQueued     = "queued"
	DispatchDelivering = "delivering"
	DispatchWorking    = "working"
	DispatchPermission = "permission"
	DispatchReplied    = "replied"
	DispatchTimeout    = "timeout"
	DispatchCancelled  = "cancelled"
	DispatchFailed     = "failed"
)

// Sender types.
const (
	SenderHuman  = "human"
	SenderAgent  = "agent"
	SenderSystem = "system"
)

// Member sources.
const (
	SourceSpawned  = "spawned"
	SourceAttached = "attached"
)

// Worktree modes.
const (
	WorktreeShared   = "shared"
	WorktreeIsolated = "worktree"
)

// Dispatch modes.
const (
	DispatchModeParallel    = "parallel"
	DispatchModeSequential  = "sequential"
	DispatchModeIndependent = "independent"
)

// Capture sources.
const (
	CaptureHuman      = "human"
	CaptureNativeTool = "native_tool"
	CaptureNativeTurn = "native_turn"
	CaptureCLIReply   = "cli_reply"
	CaptureHookStop   = "hook_stop"
	CapturePTYCapture = "pty_capture"
	CaptureSystem     = "system"
)

var (
	ErrGroupNotFound    = errors.New("group not found")
	ErrMemberNotFound   = errors.New("group member not found")
	ErrMessageNotFound  = errors.New("group message not found")
	ErrDispatchNotFound = errors.New("group dispatch not found")
	ErrAliasTaken       = errors.New("group alias already taken")
	ErrGroupNameTaken   = errors.New("group name already exists")
	ErrGroupArchived    = errors.New("group is archived")
	ErrUnauthorized     = errors.New("caller is not authorized for this group action")

	aliasRe     = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)
	groupNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,47}$`)

	reservedAliases = map[string]bool{
		"all":      true,
		"everyone": true,
		"human":    true,
		"system":   true,
		"here":     true,
	}
)

func genHexID(prefix string) string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		sum := sha256.Sum256([]byte(fmt.Sprintf("%s:%d", prefix, time.Now().UnixNano())))
		copy(b[:], sum[:6])
	}
	return prefix + hex.EncodeToString(b[:])
}

func NewGroupID() string     { return genHexID("grp_") }
func NewMemberID() string    { return genHexID("mbr_") }
func NewMessageCode() string { return genHexID("gmsg_") }
func NewDispatchID() string  { return genHexID("gdsp_") }

// NormalizeAlias trims whitespace, strips leading '@', and lowercases the alias.
func NormalizeAlias(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "@")
	return strings.ToLower(strings.TrimSpace(s))
}

// ValidAlias reports whether raw normalizes to a valid non-reserved member alias.
func ValidAlias(raw string) bool {
	a := NormalizeAlias(raw)
	if !aliasRe.MatchString(a) {
		return false
	}
	return !reservedAliases[a]
}

// IsReservedAlias reports whether raw matches a reserved broadcast/system handle.
func IsReservedAlias(raw string) bool {
	return reservedAliases[NormalizeAlias(raw)]
}

// SanitizeAlias converts an arbitrary label (e.g. "Cursor Agent") into a valid
// member alias slug, falling back to "agent" if empty or reserved.
func SanitizeAlias(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.TrimPrefix(s, "@")
	var b strings.Builder
	prevDash := false
	for _, r := range s {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_':
			b.WriteRune(r)
			prevDash = false
		case r == '-' || r == ' ' || r == '.' || r == ':':
			if b.Len() > 0 && !prevDash {
				b.WriteByte('-')
				prevDash = true
			}
		}
		if b.Len() >= 32 {
			break
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" || reservedAliases[out] {
		return "agent"
	}
	return out
}

// NormalizeGroupName trims whitespace, strips leading '#', and lowercases.
func NormalizeGroupName(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "#")
	return strings.ToLower(strings.TrimSpace(s))
}

// ValidGroupName reports whether raw normalizes to a valid group slug.
func ValidGroupName(raw string) bool {
	return groupNameRe.MatchString(NormalizeGroupName(raw))
}

// IsTerminalDispatchStatus reports whether a dispatch status is final.
func IsTerminalDispatchStatus(status string) bool {
	switch status {
	case DispatchReplied, DispatchTimeout, DispatchCancelled, DispatchFailed:
		return true
	default:
		return false
	}
}

// GroupPolicy configures routing, Loop Guard, and context windowing for a group.
type GroupPolicy struct {
	RoundTimeoutSec       int    `json:"roundTimeoutSec"`
	MaxParallelAgents     int    `json:"maxParallelAgents"`
	MaxDispatchesPerRound int    `json:"maxDispatchesPerRound"`
	AutoAgentMentions     bool   `json:"autoAgentMentions"`
	AllowAgentBroadcast   bool   `json:"allowAgentBroadcast"`
	RequireMention        bool   `json:"requireMention"`
	AllowAgentMentions    bool   `json:"allowAgentMentions"`
	MaxAgentHops          int    `json:"maxAgentHops"`
	DispatchMode          string `json:"dispatchMode"`
	ReplyTimeoutSec       int    `json:"replyTimeoutSec"`
	ContextWindowMsgs     int    `json:"contextWindowMsgs"`
	ContextMaxBytes       int    `json:"contextMaxBytes"`
}

// DefaultPolicy returns the recommended defaults: mention-gated, agent-to-agent
// explicit handoffs allowed up to 3 consecutive hops, parallel dispatch, 5m timeout.
func DefaultPolicy() GroupPolicy {
	return GroupPolicy{
		RequireMention:        true,
		MaxDispatchesPerRound: 12,
		MaxParallelAgents:     3,
		RoundTimeoutSec:       600,
		AllowAgentMentions:    true,
		MaxAgentHops:          DefaultMaxHops,
		DispatchMode:          DispatchModeParallel,
		ReplyTimeoutSec:       DefaultReplyTimeoutSec,
		ContextWindowMsgs:     DefaultContextMsgs,
		ContextMaxBytes:       DefaultContextBytes,
	}
}

// Normalize clamps out-of-range fields on GroupPolicy to safe bounds.
func (p GroupPolicy) Normalize() GroupPolicy {
	def := DefaultPolicy()
	if p.MaxDispatchesPerRound <= 0 {
		p.MaxDispatchesPerRound = def.MaxDispatchesPerRound
	}
	if p.MaxParallelAgents <= 0 {
		p.MaxParallelAgents = def.MaxParallelAgents
	}
	if p.RoundTimeoutSec <= 0 {
		p.RoundTimeoutSec = def.RoundTimeoutSec
	}
	p.MaxDispatchesPerRound = min(p.MaxDispatchesPerRound, 128)
	p.MaxParallelAgents = min(p.MaxParallelAgents, 16)
	p.RoundTimeoutSec = min(p.RoundTimeoutSec, 86400)
	if p.MaxAgentHops < 0 {
		p.MaxAgentHops = 0
	}
	if p.MaxAgentHops > MaxAllowedHops {
		p.MaxAgentHops = MaxAllowedHops
	}
	switch strings.ToLower(strings.TrimSpace(p.DispatchMode)) {
	case DispatchModeIndependent:
		p.DispatchMode = DispatchModeIndependent
	case DispatchModeSequential:
		p.DispatchMode = DispatchModeSequential
	default:
		p.DispatchMode = DispatchModeParallel
	}
	if p.ReplyTimeoutSec <= 0 {
		p.ReplyTimeoutSec = DefaultReplyTimeoutSec
	} else if p.ReplyTimeoutSec < MinReplyTimeoutSec {
		p.ReplyTimeoutSec = MinReplyTimeoutSec
	} else if p.ReplyTimeoutSec > MaxReplyTimeoutSec {
		p.ReplyTimeoutSec = MaxReplyTimeoutSec
	}
	if p.ContextWindowMsgs <= 0 {
		p.ContextWindowMsgs = DefaultContextMsgs
	} else if p.ContextWindowMsgs > 100 {
		p.ContextWindowMsgs = 100
	}
	if p.ContextMaxBytes <= 0 {
		p.ContextMaxBytes = DefaultContextBytes
	} else if p.ContextMaxBytes > 64*1024 {
		p.ContextMaxBytes = 64 * 1024
	}
	return p
}

// PendingTarget pins a deferred handoff to its original membership and pane.
type PendingTarget struct {
	MemberID string `json:"memberId"`
	PaneUID  string `json:"paneUid"`
}

// PendingTrigger records one deferred handoff. Aliases are display-only.
type PendingTrigger struct {
	RoundSeq       int64           `json:"roundSeq"`
	Reason         string          `json:"reason"`
	HopDepth       int             `json:"hopDepth"`
	Targets        []PendingTarget `json:"targets"`
	TriggerMsgSeq  int64           `json:"triggerMsgSeq"`
	TriggerMsgCode string          `json:"triggerMsgCode"`
	SenderAlias    string          `json:"senderAlias"`
	TargetAliases  []string        `json:"targetAliases"`
}

// LoopGuardState tracks consecutive agent-to-agent hops and pause status.
type LoopGuardState struct {
	ConsecutiveHops int              `json:"consecutiveHops"`
	Paused          bool             `json:"paused"`
	PauseReason     string           `json:"pauseReason,omitempty"`
	Pending         []PendingTrigger `json:"pending,omitempty"`
}

// Group is a multi-agent chat channel scoped to a project.
type Group struct {
	ID          string         `json:"id"`
	Name        string         `json:"name"`
	Topic       string         `json:"topic,omitempty"`
	WorkspaceID int            `json:"workspaceId,omitempty"`
	Policy      GroupPolicy    `json:"policy"`
	LoopGuard   LoopGuardState `json:"loopGuard"`
	Archived    bool           `json:"archived,omitempty"`
	CreatedAt   time.Time      `json:"createdAt"`
	UpdatedAt   time.Time      `json:"updatedAt"`
	// Populated optionally for list/show views.
	MemberCount int `json:"memberCount,omitempty"`
	MsgCount    int `json:"msgCount,omitempty"`
}

// Member represents an agent (built-in or external CLI) belonging to a group.
type Member struct {
	ID               string    `json:"id"`
	GroupID          string    `json:"groupId"`
	Alias            string    `json:"alias"`
	AgentID          string    `json:"agentId"`
	DisplayName      string    `json:"displayName"`
	Role             string    `json:"role,omitempty"`
	Source           string    `json:"source"` // "spawned" | "attached"
	PaneUID          string    `json:"paneUid,omitempty"`
	WorkspaceUID     string    `json:"workspaceUid,omitempty"`
	WorktreeMode     string    `json:"worktreeMode"` // "shared" | "worktree"
	ManagedHidden    bool      `json:"managedHidden"`
	ProviderOverride string    `json:"providerOverride,omitempty"`
	ModelOverride    string    `json:"modelOverride,omitempty"`
	PrivilegeMode    string    `json:"privilegeMode,omitempty"`
	ReasoningEffort  string    `json:"reasoningEffort,omitempty"`
	LastSeenSeq      int64     `json:"lastSeenSeq"`
	JoinedAt         time.Time `json:"joinedAt"`

	// Runtime-only telemetry populated by core.
	SessionResumed  bool   `json:"sessionResumed,omitempty"`
	EffectiveModel  string `json:"effectiveModel,omitempty"`
	EffectiveEffort string `json:"effectiveEffort,omitempty"`
	Hidden          bool   `json:"hidden,omitempty"`
	Status          string `json:"status,omitempty"` // "idle"|"working"|"permission"|"error"|"offline"|"queued"
	Tool            string `json:"tool,omitempty"`
	InputTokens     int    `json:"inputTokens,omitempty"`
	OutputTokens    int    `json:"outputTokens,omitempty"`
	Hooked          bool   `json:"hooked,omitempty"`
	PaneRef         string `json:"paneRef,omitempty"`
}

// FileRef represents a parsed @path[:L1[-L2]] code reference inside a message.
type FileRef struct {
	Path      string `json:"path"`
	StartLine int    `json:"startLine,omitempty"`
	EndLine   int    `json:"endLine,omitempty"`
}

// Message is one chronological entry in a group's conversation log.
type Message struct {
	RoundSeq      int64     `json:"roundSeq"`
	Intent        string    `json:"intent,omitempty"`
	Seq           int64     `json:"seq"`
	GroupSeq      int64     `json:"groupSeq"`
	Code          string    `json:"code"`
	GroupID       string    `json:"groupId"`
	SenderType    string    `json:"senderType"` // "human" | "agent" | "system"
	SenderAlias   string    `json:"senderAlias"`
	SenderAgentID string    `json:"senderAgentId,omitempty"`
	SenderPaneUID string    `json:"senderPaneUid,omitempty"`
	ReplyToSeq    int64     `json:"replyToSeq,omitempty"`
	ReplyToCode   string    `json:"replyToCode,omitempty"`
	Mentions      []string  `json:"mentions,omitempty"`
	Attachments   []FileRef `json:"attachments,omitempty"`
	Body          string    `json:"body"`
	CaptureSource string    `json:"captureSource"`
	HopDepth      int       `json:"hopDepth,omitempty"`
	CreatedAt     time.Time `json:"createdAt"`
}

// Dispatch tracks one targeted invocation of a group member triggered by a message.
type Dispatch struct {
	ID             string    `json:"id"`
	GroupID        string    `json:"groupId"`
	TriggerMsgSeq  int64     `json:"triggerMsgSeq"`
	TriggerMsgCode string    `json:"triggerMsgCode"`
	MemberID       string    `json:"memberId"`
	MemberAlias    string    `json:"memberAlias"`
	PaneUID        string    `json:"paneUid"`
	Status         string    `json:"status"`
	HopDepth       int       `json:"hopDepth"`
	ReplyMsgSeq    int64     `json:"replyMsgSeq,omitempty"`
	CaptureSource  string    `json:"captureSource,omitempty"`
	ErrorText      string    `json:"errorText,omitempty"`
	CreatedAt      time.Time `json:"createdAt"`
	StartedAt      time.Time `json:"startedAt,omitempty"`
	FinishedAt     time.Time `json:"finishedAt,omitempty"`
}

// AgentCandidate describes an agent discoverable for joining a group.
type AgentCandidate struct {
	Unavailable    string `json:"unavailable,omitempty"`
	Kind           string `json:"kind"` // "running_pane" | "native" | "installed_cli"
	AgentID        string `json:"agentId"`
	DisplayName    string `json:"displayName"`
	SuggestedAlias string `json:"suggestedAlias"`
	PaneUID        string `json:"paneUid,omitempty"`
	PaneRef        string `json:"paneRef,omitempty"`
	WorkspaceRef   string `json:"workspaceRef,omitempty"`
	WorkspaceTitle string `json:"workspaceTitle,omitempty"`
	Branch         string `json:"branch,omitempty"`
	State          string `json:"state,omitempty"`
	BinaryPath     string `json:"binaryPath,omitempty"`
	SupportsHook   bool   `json:"supportsHook"`
	Hooked         bool   `json:"hooked"`
	AlreadyInGroup string `json:"alreadyInGroup,omitempty"`
}

// AddMemberRequest specifies adding an agent via Attach or Spawn.
type AddMemberRequest struct {
	PrivilegeMode    string `json:"privilegeMode,omitempty"`
	ReasoningEffort  string `json:"reasoningEffort,omitempty"`
	Group            string `json:"group"`
	AgentID          string `json:"agentId,omitempty"`
	Pane             string `json:"pane,omitempty"`
	Alias            string `json:"alias,omitempty"`
	Role             string `json:"role,omitempty"`
	Source           string `json:"source,omitempty"`       // "spawned" | "attached"
	WorktreeMode     string `json:"worktreeMode,omitempty"` // "shared" | "worktree"
	ManagedHidden    *bool  `json:"managedHidden,omitempty"`
	ProviderOverride string `json:"providerOverride,omitempty"`
	ModelOverride    string `json:"modelOverride,omitempty"`
	AutoSuffixAlias  bool   `json:"autoSuffixAlias,omitempty"`
}

// PostInput is the engine input for appending a message and evaluating routing.
type PostInput struct {
	retryID          string
	Intent           string
	Target           string
	Targets          []string
	Discuss          bool
	ForceIndependent bool
	GroupRef         string
	SenderType       string // "human" | "agent" | "system"
	SenderAlias      string
	SenderAgentID    string
	SenderPaneUID    string
	ReplyToRef       string
	Body             string
	CaptureSource    string
	HopDepth         int
	// BypassRequireMention overrides Policy.RequireMention when explicitly set by caller.
	BypassRequireMention bool
}

// PostResult returns the appended message, any created dispatches, and loop state.
type PostResult struct {
	Group           Group      `json:"group"`
	Message         Message    `json:"message"`
	Dispatches      []Dispatch `json:"dispatches,omitempty"`
	LoopPaused      bool       `json:"loopPaused,omitempty"`
	NoticeMessage   *Message   `json:"noticeMessage,omitempty"`
	UnknownMentions []string   `json:"unknownMentions,omitempty"`
}

// SettleInput settles an active dispatch with an agent's reply.
type SettleInput struct {
	HandoffTo     []string
	GroupRef      string
	DispatchID    string
	MemberID      string
	MemberAlias   string
	PaneUID       string
	ReplyToRef    string
	Body          string
	CaptureSource string
}

// Request is the unified RPC payload for daemon.ActionMuxGroup.
type Request struct {
	HandoffTo        []string     `json:"handoffTo,omitempty"`
	RoundRef         string       `json:"round,omitempty"`
	Op               string       `json:"op"`
	Group            string       `json:"group,omitempty"`
	Name             string       `json:"name,omitempty"`
	Topic            string       `json:"topic,omitempty"`
	Preset           string       `json:"preset,omitempty"`
	IncludeArchived  bool         `json:"includeArchived,omitempty"`
	ArchivedOnly     bool         `json:"archivedOnly,omitempty"`
	WorkspaceID      int          `json:"workspaceId,omitempty"`
	Policy           *GroupPolicy `json:"policy,omitempty"`
	PolicyPatch      *PolicyPatch `json:"policyPatch,omitempty"`
	AgentID          string       `json:"agentId,omitempty"`
	Pane             string       `json:"pane,omitempty"`
	Alias            string       `json:"alias,omitempty"`
	NewAlias         string       `json:"newAlias,omitempty"`
	Role             string       `json:"role,omitempty"`
	ClearRole        bool         `json:"clearRole,omitempty"`
	Source           string       `json:"source,omitempty"`
	WorktreeMode     string       `json:"worktreeMode,omitempty"`
	ManagedHidden    *bool        `json:"managedHidden,omitempty"`
	ProviderOverride string       `json:"providerOverride,omitempty"`
	ModelOverride    string       `json:"modelOverride,omitempty"`
	ClearModel       bool         `json:"clearModel,omitempty"`
	PrivilegeMode    string       `json:"privilegeMode,omitempty"`
	ReasoningEffort  string       `json:"reasoningEffort,omitempty"`
	ClearEffort      bool         `json:"clearEffort,omitempty"`
	Restart          bool         `json:"restart,omitempty"`
	AutoSuffixAlias  bool         `json:"autoSuffixAlias,omitempty"`
	ClosePane        bool         `json:"closePane,omitempty"`
	CallerPaneUID    string       `json:"callerPaneUid,omitempty"`
	CallerPaneRef    string       `json:"callerPaneRef,omitempty"`
	CallerIsMCP      bool         `json:"callerIsMcp,omitempty"`
	DispatchID       string       `json:"dispatchId,omitempty"`
	ReplyTo          string       `json:"replyTo,omitempty"`
	Discuss          bool         `json:"discuss,omitempty"`
	Body             string       `json:"body,omitempty"`
	SinceSeq         int64        `json:"sinceSeq,omitempty"`
	BeforeSeq        int64        `json:"beforeSeq,omitempty"`
	Query            string       `json:"query,omitempty"`
	Limit            int          `json:"limit,omitempty"`
	ExtraHops        int          `json:"extraHops,omitempty"`
	Wait             bool         `json:"wait,omitempty"`
	TimeoutMs        int          `json:"timeoutMs,omitempty"`
	Targets          []string     `json:"targets,omitempty"`
	Reviewers        []string     `json:"reviewers,omitempty"`
	Chair            string       `json:"chair,omitempty"`
	Anonymous        *bool        `json:"anonymous,omitempty"`
}

// PolicyPatch supports partial updates to a GroupPolicy.
type PolicyPatch struct {
	RoundTimeoutSec       *int    `json:"roundTimeoutSec,omitempty"`
	MaxParallelAgents     *int    `json:"maxParallelAgents,omitempty"`
	MaxDispatchesPerRound *int    `json:"maxDispatchesPerRound,omitempty"`
	AutoAgentMentions     *bool   `json:"autoAgentMentions,omitempty"`
	AllowAgentBroadcast   *bool   `json:"allowAgentBroadcast,omitempty"`
	RequireMention        *bool   `json:"requireMention,omitempty"`
	AllowAgentMentions    *bool   `json:"allowAgentMentions,omitempty"`
	MaxAgentHops          *int    `json:"maxAgentHops,omitempty"`
	DispatchMode          *string `json:"dispatchMode,omitempty"`
	ReplyTimeoutSec       *int    `json:"replyTimeoutSec,omitempty"`
	ContextWindowMsgs     *int    `json:"contextWindowMsgs,omitempty"`
	ContextMaxBytes       *int    `json:"contextMaxBytes,omitempty"`
}

// Apply merges non-nil patch fields onto base and normalizes.
func (pp PolicyPatch) Apply(base GroupPolicy) GroupPolicy {
	if pp.RequireMention != nil {
		base.RequireMention = *pp.RequireMention
	}
	if pp.AllowAgentMentions != nil {
		base.AllowAgentMentions = *pp.AllowAgentMentions
	}
	if pp.MaxAgentHops != nil {
		base.MaxAgentHops = *pp.MaxAgentHops
	}
	if pp.DispatchMode != nil {
		base.DispatchMode = *pp.DispatchMode
	}
	if pp.ReplyTimeoutSec != nil {
		base.ReplyTimeoutSec = *pp.ReplyTimeoutSec
	}
	if pp.ContextWindowMsgs != nil {
		base.ContextWindowMsgs = *pp.ContextWindowMsgs
	}
	if pp.ContextMaxBytes != nil {
		base.ContextMaxBytes = *pp.ContextMaxBytes
	}
	if pp.AllowAgentBroadcast != nil {
		base.AllowAgentBroadcast = *pp.AllowAgentBroadcast
	}
	if pp.AutoAgentMentions != nil {
		base.AutoAgentMentions = *pp.AutoAgentMentions
	}
	if pp.MaxDispatchesPerRound != nil {
		base.MaxDispatchesPerRound = *pp.MaxDispatchesPerRound
	}
	if pp.MaxParallelAgents != nil {
		base.MaxParallelAgents = *pp.MaxParallelAgents
	}
	if pp.RoundTimeoutSec != nil {
		base.RoundTimeoutSec = *pp.RoundTimeoutSec
	}
	return base.Normalize()
}

// Response is the unified RPC response for daemon.ActionMuxGroup.
type Response struct {
	Round            *Round              `json:"round,omitempty"`
	OK               bool                `json:"ok"`
	Group            *Group              `json:"group,omitempty"`
	Groups           []Group             `json:"groups,omitempty"`
	Member           *Member             `json:"member,omitempty"`
	Members          []Member            `json:"members,omitempty"`
	Candidates       []AgentCandidate    `json:"candidates,omitempty"`
	Message          *Message            `json:"message,omitempty"`
	NoticeMessage    *Message            `json:"noticeMessage,omitempty"`
	Messages         []Message           `json:"messages,omitempty"`
	HasMore          bool                `json:"hasMore,omitempty"`
	Dispatch         *Dispatch           `json:"dispatch,omitempty"`
	Dispatches       []Dispatch          `json:"dispatches,omitempty"`
	TimedOut         bool                `json:"timedOut,omitempty"`
	Settled          bool                `json:"settled,omitempty"`
	LoopPaused       bool                `json:"loopPaused,omitempty"`
	UnknownMentions  []string            `json:"unknownMentions,omitempty"`
	Cancelled        int                 `json:"cancelled,omitempty"`
	ResetMembers     int                 `json:"resetMembers,omitempty"`
	CompactedMembers int                 `json:"compactedMembers,omitempty"`
	Markdown         string              `json:"markdown,omitempty"`
	Presets          []PresetInfo        `json:"presets,omitempty"`
	PresetResult     *PresetCreateResult `json:"presetResult,omitempty"`
	Council          *CouncilStatus      `json:"council,omitempty"`
}

func marshalJSONOr(v any, fallback string) []byte {
	b, err := json.Marshal(v)
	if err != nil || len(b) == 0 || string(b) == "null" {
		return []byte(fallback)
	}
	return b
}
