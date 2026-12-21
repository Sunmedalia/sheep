package groupmcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"dodo/internal/group"
)

const (
	ToolGroupReply     = "group_reply"
	ToolGroupRead      = "group_read"
	ToolGroupMembers   = "group_members"
	ToolGroupDecisions = "group_decisions"
	ToolGroupRound     = "group_round"
	ToolGroupSearch    = "group_search"

	defaultReadLimit      = 30
	defaultDecisionsLimit = 20
	defaultSearchLimit    = 20
)

var allowedOps = map[string]bool{
	"group.reply":     true,
	"group.history":   true,
	"group.show":      true,
	"group.decisions": true,
	"group.round":     true,
	"group.search":    true,
}

// IsAllowedOp reports whether op belongs to the safe MCP bridge allowlist.
// Operator-privileged operations (create, delete, policy, send as human,
// continue, summarize, decision, stop, clear, etc.) are intentionally excluded.
func IsAllowedOp(op string) bool {
	return allowedOps[strings.ToLower(strings.TrimSpace(op))]
}

// ToolDefinition describes one MCP tool returned by tools/list.
type ToolDefinition struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

// ToolContent represents one content block inside an MCP tools/call result.
type ToolContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// ToolResult is the MCP tools/call result envelope.
type ToolResult struct {
	Content []ToolContent `json:"content"`
	IsError bool          `json:"isError,omitempty"`
}

var toolDefinitions = []ToolDefinition{
	{
		Name:        ToolGroupReply,
		Description: "Submit an explicit reply to an active Dodo Agent Group dispatch (supports Markdown body and explicit handoff_to peers).",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"group":{"type":"string","description":"Group ID or name (optional; defaults to DODO_GROUP_ID or resolved from dispatch)."},"dispatch":{"type":"string","description":"Exact active dispatch ID (gdsp_...) from the group context envelope."},"reply_to":{"type":"string","description":"Optional parent message code (gmsg_...) or sequence number."},"body":{"type":"string","description":"Markdown reply body. Ordinary @mentions are references unless passed in handoff_to."},"handoff_to":{"type":"array","items":{"type":"string"},"description":"Optional list of member aliases to explicitly hand off to."}},"required":["dispatch","body"],"additionalProperties":false}`),
	},
	{
		Name:        ToolGroupRead,
		Description: "Read recent, paginated, or incremental messages from a Dodo Agent Group you belong to.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"group":{"type":"string","description":"Group ID or name (optional; defaults to DODO_GROUP_ID)."},"since_seq":{"type":"integer","minimum":0,"description":"Return messages with groupSeq > since_seq (mutually exclusive with before_seq)."},"before_seq":{"type":"integer","minimum":0,"description":"Return messages with groupSeq < before_seq (mutually exclusive with since_seq)."},"limit":{"type":"integer","minimum":1,"maximum":200,"description":"Maximum messages to return (default 30)."}},"additionalProperties":false}`),
	},
	{
		Name:        ToolGroupMembers,
		Description: "List members of a Dodo Agent Group you belong to, including aliases, agent IDs, roles, live status, and effective models.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"group":{"type":"string","description":"Group ID or name (optional; defaults to DODO_GROUP_ID)."}},"additionalProperties":false}`),
	},
	{
		Name:        ToolGroupDecisions,
		Description: "List pinned human decisions in a Dodo Agent Group you belong to.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"group":{"type":"string","description":"Group ID or name (optional; defaults to DODO_GROUP_ID)."},"round":{"type":"string","description":"Optional round message seq or code to filter decisions."},"limit":{"type":"integer","minimum":1,"maximum":200,"description":"Maximum decisions to return (default 20)."}},"additionalProperties":false}`),
	},
	{
		Name:        ToolGroupRound,
		Description: "Inspect one discussion round and its dispatch outcomes in a Dodo Agent Group you belong to (defaults to the latest round).",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"group":{"type":"string","description":"Group ID or name (optional; defaults to DODO_GROUP_ID)."},"round":{"type":"string","description":"Optional round message seq or code (defaults to latest)."}},"additionalProperties":false}`),
	},
	{
		Name:        ToolGroupSearch,
		Description: "Search message history in a Dodo Agent Group you belong to by text, @alias, or message code.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"group":{"type":"string","description":"Group ID or name (optional; defaults to DODO_GROUP_ID)."},"query":{"type":"string","description":"Search query string."},"limit":{"type":"integer","minimum":1,"maximum":200,"description":"Maximum matching messages to return (default 20)."}},"required":["query"],"additionalProperties":false}`),
	},
}

// ToolDefinitions returns a copy of the registered MCP tool definitions.
func ToolDefinitions() []ToolDefinition {
	out := make([]ToolDefinition, len(toolDefinitions))
	copy(out, toolDefinitions)
	return out
}

func isKnownTool(name string) bool {
	for _, td := range toolDefinitions {
		if td.Name == name {
			return true
		}
	}
	return false
}

func decodeStrictArgs(raw json.RawMessage, dst any) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		trimmed = []byte("{}")
	}
	if trimmed[0] != '{' {
		return errors.New("tool arguments must be a JSON object")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("invalid arguments: %w", err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return errors.New("invalid arguments: unexpected trailing JSON data")
	}
	return nil
}

func textResult(text string) ToolResult {
	return ToolResult{
		Content: []ToolContent{{Type: "text", Text: text}},
	}
}

func errorResult(msg string) ToolResult {
	return ToolResult{
		Content: []ToolContent{{Type: "text", Text: msg}},
		IsError: true,
	}
}

func jsonResult(v any) ToolResult {
	b, err := json.Marshal(v)
	if err != nil {
		return errorResult("failed to encode response: " + err.Error())
	}
	return textResult(string(b))
}

func (s *Server) resolveGroup(explicit string, required bool) (string, error) {
	g := strings.TrimSpace(explicit)
	if g == "" {
		g = strings.TrimSpace(s.caller.DefaultGroup)
	}
	if g == "" && required {
		return "", errors.New("group is required (pass group argument or set DODO_GROUP_ID)")
	}
	return g, nil
}

func (s *Server) attachCaller(req group.Request) group.Request {
	req.CallerPaneUID = s.caller.PaneUID
	req.CallerPaneRef = s.caller.PaneRef
	req.CallerIsMCP = true
	return req
}

func (s *Server) callBackend(ctx context.Context, req group.Request) (group.Response, error) {
	if !IsAllowedOp(req.Op) {
		return group.Response{}, fmt.Errorf("op %q is not allowed through group mcp bridge", req.Op)
	}
	if s.backend == nil {
		return group.Response{}, errors.New("group mcp backend is not configured")
	}
	return s.backend.Call(ctx, s.attachCaller(req))
}

type memberView struct {
	Alias           string    `json:"alias"`
	AgentID         string    `json:"agentId"`
	DisplayName     string    `json:"displayName,omitempty"`
	Role            string    `json:"role,omitempty"`
	Status          string    `json:"status,omitempty"`
	Tool            string    `json:"tool,omitempty"`
	EffectiveModel  string    `json:"effectiveModel,omitempty"`
	EffectiveEffort string    `json:"effectiveEffort,omitempty"`
	Source          string    `json:"source,omitempty"`
	WorktreeMode    string    `json:"worktreeMode,omitempty"`
	Hidden          bool      `json:"hidden,omitempty"`
	InputTokens     int       `json:"inputTokens,omitempty"`
	OutputTokens    int       `json:"outputTokens,omitempty"`
	Hooked          bool      `json:"hooked,omitempty"`
	PaneRef         string    `json:"paneRef,omitempty"`
	SessionResumed  bool      `json:"sessionResumed,omitempty"`
	LastSeenSeq     int64     `json:"lastSeenSeq,omitempty"`
	JoinedAt        time.Time `json:"joinedAt,omitempty"`
}

func projectMembers(members []group.Member) []memberView {
	out := make([]memberView, 0, len(members))
	for _, m := range members {
		out = append(out, memberView{
			Alias:           m.Alias,
			AgentID:         m.AgentID,
			DisplayName:     m.DisplayName,
			Role:            m.Role,
			Status:          m.Status,
			Tool:            m.Tool,
			EffectiveModel:  m.EffectiveModel,
			EffectiveEffort: m.EffectiveEffort,
			Source:          m.Source,
			WorktreeMode:    m.WorktreeMode,
			Hidden:          m.Hidden,
			InputTokens:     m.InputTokens,
			OutputTokens:    m.OutputTokens,
			Hooked:          m.Hooked,
			PaneRef:         m.PaneRef,
			SessionResumed:  m.SessionResumed,
			LastSeenSeq:     m.LastSeenSeq,
			JoinedAt:        m.JoinedAt,
		})
	}
	return out
}

type messageView struct {
	RoundSeq      int64           `json:"roundSeq"`
	Intent        string          `json:"intent,omitempty"`
	Seq           int64           `json:"seq"`
	GroupSeq      int64           `json:"groupSeq"`
	Code          string          `json:"code"`
	GroupID       string          `json:"groupId"`
	SenderType    string          `json:"senderType"`
	SenderAlias   string          `json:"senderAlias"`
	SenderAgentID string          `json:"senderAgentId,omitempty"`
	ReplyToSeq    int64           `json:"replyToSeq,omitempty"`
	ReplyToCode   string          `json:"replyToCode,omitempty"`
	Mentions      []string        `json:"mentions,omitempty"`
	Attachments   []group.FileRef `json:"attachments,omitempty"`
	Body          string          `json:"body"`
	CaptureSource string          `json:"captureSource"`
	HopDepth      int             `json:"hopDepth,omitempty"`
	CreatedAt     time.Time       `json:"createdAt"`
}

func projectMessage(m *group.Message) *messageView {
	if m == nil {
		return nil
	}
	return &messageView{
		RoundSeq:      m.RoundSeq,
		Intent:        m.Intent,
		Seq:           m.Seq,
		GroupSeq:      m.GroupSeq,
		Code:          m.Code,
		GroupID:       m.GroupID,
		SenderType:    m.SenderType,
		SenderAlias:   m.SenderAlias,
		SenderAgentID: m.SenderAgentID,
		ReplyToSeq:    m.ReplyToSeq,
		ReplyToCode:   m.ReplyToCode,
		Mentions:      m.Mentions,
		Attachments:   m.Attachments,
		Body:          m.Body,
		CaptureSource: m.CaptureSource,
		HopDepth:      m.HopDepth,
		CreatedAt:     m.CreatedAt,
	}
}

func projectMessages(msgs []group.Message) []messageView {
	out := make([]messageView, 0, len(msgs))
	for i := range msgs {
		out = append(out, *projectMessage(&msgs[i]))
	}
	return out
}

type dispatchView struct {
	ID             string    `json:"id,omitempty"`
	GroupID        string    `json:"groupId"`
	TriggerMsgSeq  int64     `json:"triggerMsgSeq"`
	TriggerMsgCode string    `json:"triggerMsgCode"`
	MemberAlias    string    `json:"memberAlias"`
	Status         string    `json:"status"`
	HopDepth       int       `json:"hopDepth"`
	ReplyMsgSeq    int64     `json:"replyMsgSeq,omitempty"`
	CaptureSource  string    `json:"captureSource,omitempty"`
	ErrorText      string    `json:"errorText,omitempty"`
	CreatedAt      time.Time `json:"createdAt"`
	StartedAt      time.Time `json:"startedAt,omitempty"`
	FinishedAt     time.Time `json:"finishedAt,omitempty"`
}

func projectDispatch(d *group.Dispatch, includeID bool) *dispatchView {
	if d == nil {
		return nil
	}
	id := ""
	if includeID {
		id = d.ID
	}
	return &dispatchView{
		ID:             id,
		GroupID:        d.GroupID,
		TriggerMsgSeq:  d.TriggerMsgSeq,
		TriggerMsgCode: d.TriggerMsgCode,
		MemberAlias:    d.MemberAlias,
		Status:         d.Status,
		HopDepth:       d.HopDepth,
		ReplyMsgSeq:    d.ReplyMsgSeq,
		CaptureSource:  d.CaptureSource,
		ErrorText:      d.ErrorText,
		CreatedAt:      d.CreatedAt,
		StartedAt:      d.StartedAt,
		FinishedAt:     d.FinishedAt,
	}
}

type pendingTriggerView struct {
	RoundSeq       int64    `json:"roundSeq"`
	Reason         string   `json:"reason"`
	HopDepth       int      `json:"hopDepth"`
	TriggerMsgSeq  int64    `json:"triggerMsgSeq"`
	TriggerMsgCode string   `json:"triggerMsgCode"`
	SenderAlias    string   `json:"senderAlias"`
	TargetAliases  []string `json:"targetAliases"`
}

type loopGuardView struct {
	ConsecutiveHops int                  `json:"consecutiveHops"`
	Paused          bool                 `json:"paused"`
	PauseReason     string               `json:"pauseReason,omitempty"`
	Pending         []pendingTriggerView `json:"pending,omitempty"`
}

func projectLoopGuard(lg group.LoopGuardState) loopGuardView {
	out := loopGuardView{
		ConsecutiveHops: lg.ConsecutiveHops,
		Paused:          lg.Paused,
		PauseReason:     lg.PauseReason,
	}
	if len(lg.Pending) > 0 {
		out.Pending = make([]pendingTriggerView, 0, len(lg.Pending))
		for _, p := range lg.Pending {
			out.Pending = append(out.Pending, pendingTriggerView{
				RoundSeq:       p.RoundSeq,
				Reason:         p.Reason,
				HopDepth:       p.HopDepth,
				TriggerMsgSeq:  p.TriggerMsgSeq,
				TriggerMsgCode: p.TriggerMsgCode,
				SenderAlias:    p.SenderAlias,
				TargetAliases:  p.TargetAliases,
			})
		}
	}
	return out
}

type roundView struct {
	Mode       string         `json:"mode"`
	LoopGuard  loopGuardView  `json:"loopGuard"`
	Root       int64          `json:"root"`
	Messages   []messageView  `json:"messages"`
	Dispatches []dispatchView `json:"dispatches"`
	Budget     int            `json:"budget"`
	Replied    int            `json:"replied"`
	Active     int            `json:"active"`
	Failed     int            `json:"failed"`
	Deadline   time.Time      `json:"deadline"`
}

func projectRound(r *group.Round) *roundView {
	if r == nil {
		return nil
	}
	disps := make([]dispatchView, 0, len(r.Dispatches))
	for i := range r.Dispatches {
		disps = append(disps, *projectDispatch(&r.Dispatches[i], false))
	}
	return &roundView{
		Mode:       r.Mode,
		LoopGuard:  projectLoopGuard(r.LoopGuard),
		Root:       r.Root,
		Messages:   projectMessages(r.Messages),
		Dispatches: disps,
		Budget:     r.Budget,
		Replied:    r.Replied,
		Active:     r.Active,
		Failed:     r.Failed,
		Deadline:   r.Deadline,
	}
}

func (s *Server) callTool(ctx context.Context, name string, rawArgs json.RawMessage) ToolResult {
	switch name {
	case ToolGroupReply:
		var in struct {
			Group     string   `json:"group"`
			Dispatch  string   `json:"dispatch"`
			ReplyTo   string   `json:"reply_to"`
			Body      string   `json:"body"`
			HandoffTo []string `json:"handoff_to"`
		}
		if err := decodeStrictArgs(rawArgs, &in); err != nil {
			return errorResult(err.Error())
		}
		dispatchID := strings.TrimSpace(in.Dispatch)
		if dispatchID == "" {
			return errorResult("dispatch is required (use exact gdsp_... ID)")
		}
		if strings.TrimSpace(in.Body) == "" {
			return errorResult("body is required")
		}
		groupRef, _ := s.resolveGroup(in.Group, false)
		var handoff []string
		for _, h := range in.HandoffTo {
			if trimmed := strings.TrimSpace(h); trimmed != "" {
				handoff = append(handoff, trimmed)
			}
		}
		resp, err := s.callBackend(ctx, group.Request{
			Op:         "group.reply",
			Group:      groupRef,
			DispatchID: dispatchID,
			ReplyTo:    strings.TrimSpace(in.ReplyTo),
			Body:       in.Body,
			HandoffTo:  handoff,
		})
		if err != nil {
			return errorResult(err.Error())
		}
		out := map[string]any{
			"ok":       resp.OK,
			"settled":  resp.Settled,
			"message":  projectMessage(resp.Message),
			"dispatch": projectDispatch(resp.Dispatch, true),
		}
		if resp.Message != nil {
			out["code"] = resp.Message.Code
		}
		return jsonResult(out)

	case ToolGroupRead:
		var in struct {
			Group     string `json:"group"`
			SinceSeq  int64  `json:"since_seq"`
			BeforeSeq int64  `json:"before_seq"`
			Limit     int    `json:"limit"`
		}
		if err := decodeStrictArgs(rawArgs, &in); err != nil {
			return errorResult(err.Error())
		}
		if in.SinceSeq < 0 || in.BeforeSeq < 0 {
			return errorResult("since_seq and before_seq must be non-negative")
		}
		if in.SinceSeq > 0 && in.BeforeSeq > 0 {
			return errorResult("since_seq and before_seq are mutually exclusive")
		}
		if in.Limit < 0 {
			return errorResult("limit must be positive")
		}
		limit := in.Limit
		if limit == 0 {
			limit = defaultReadLimit
		} else if limit > 200 {
			limit = 200
		}
		groupRef, err := s.resolveGroup(in.Group, true)
		if err != nil {
			return errorResult(err.Error())
		}
		resp, err := s.callBackend(ctx, group.Request{
			Op:        "group.history",
			Group:     groupRef,
			SinceSeq:  in.SinceSeq,
			BeforeSeq: in.BeforeSeq,
			Limit:     limit,
		})
		if err != nil {
			return errorResult(err.Error())
		}
		return jsonResult(map[string]any{
			"group":    groupRef,
			"messages": projectMessages(resp.Messages),
			"hasMore":  resp.HasMore,
		})

	case ToolGroupMembers:
		var in struct {
			Group string `json:"group"`
		}
		if err := decodeStrictArgs(rawArgs, &in); err != nil {
			return errorResult(err.Error())
		}
		groupRef, err := s.resolveGroup(in.Group, true)
		if err != nil {
			return errorResult(err.Error())
		}
		resp, err := s.callBackend(ctx, group.Request{
			Op:    "group.show",
			Group: groupRef,
		})
		if err != nil {
			return errorResult(err.Error())
		}
		return jsonResult(projectMembers(resp.Members))

	case ToolGroupDecisions:
		var in struct {
			Group string `json:"group"`
			Round string `json:"round"`
			Limit int    `json:"limit"`
		}
		if err := decodeStrictArgs(rawArgs, &in); err != nil {
			return errorResult(err.Error())
		}
		if in.Limit < 0 {
			return errorResult("limit must be positive")
		}
		limit := in.Limit
		if limit == 0 {
			limit = defaultDecisionsLimit
		} else if limit > 200 {
			limit = 200
		}
		groupRef, err := s.resolveGroup(in.Group, true)
		if err != nil {
			return errorResult(err.Error())
		}
		resp, err := s.callBackend(ctx, group.Request{
			Op:       "group.decisions",
			Group:    groupRef,
			RoundRef: strings.TrimSpace(in.Round),
			Limit:    limit,
		})
		if err != nil {
			return errorResult(err.Error())
		}
		return jsonResult(map[string]any{
			"group":     groupRef,
			"decisions": projectMessages(resp.Messages),
		})

	case ToolGroupRound:
		var in struct {
			Group string `json:"group"`
			Round string `json:"round"`
		}
		if err := decodeStrictArgs(rawArgs, &in); err != nil {
			return errorResult(err.Error())
		}
		groupRef, err := s.resolveGroup(in.Group, true)
		if err != nil {
			return errorResult(err.Error())
		}
		resp, err := s.callBackend(ctx, group.Request{
			Op:       "group.round",
			Group:    groupRef,
			RoundRef: strings.TrimSpace(in.Round),
		})
		if err != nil {
			return errorResult(err.Error())
		}
		return jsonResult(projectRound(resp.Round))

	case ToolGroupSearch:
		var in struct {
			Group string `json:"group"`
			Query string `json:"query"`
			Limit int    `json:"limit"`
		}
		if err := decodeStrictArgs(rawArgs, &in); err != nil {
			return errorResult(err.Error())
		}
		query := strings.TrimSpace(in.Query)
		if query == "" {
			return errorResult("query is required")
		}
		if in.Limit < 0 {
			return errorResult("limit must be positive")
		}
		limit := in.Limit
		if limit == 0 {
			limit = defaultSearchLimit
		} else if limit > 200 {
			limit = 200
		}
		groupRef, err := s.resolveGroup(in.Group, true)
		if err != nil {
			return errorResult(err.Error())
		}
		resp, err := s.callBackend(ctx, group.Request{
			Op:    "group.search",
			Group: groupRef,
			Query: query,
			Limit: limit,
		})
		if err != nil {
			return errorResult(err.Error())
		}
		return jsonResult(map[string]any{
			"group":    groupRef,
			"query":    query,
			"messages": projectMessages(resp.Messages),
		})

	default:
		return errorResult(fmt.Sprintf("unknown tool %q", name))
	}
}
