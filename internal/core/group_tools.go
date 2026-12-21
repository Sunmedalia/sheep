package core

import (
	"context"
	"encoding/json"
	"strings"

	"dodo/internal/agent/tools"
	"dodo/internal/group"
)

type groupTool struct {
	mgr             *WorkspaceManager
	name, desc, uid string
	readOnly        bool
}

func (m *WorkspaceManager) groupTools(paneUID string) []tools.Tool {
	return []tools.Tool{
		groupTool{mgr: m, name: "GroupPost", desc: "Post a message or reply to an Agent Group you belong to (optionally mentioning @alias).", uid: paneUID, readOnly: false},
		groupTool{mgr: m, name: "GroupRead", desc: "Read recent or incremental messages from an Agent Group.", uid: paneUID, readOnly: true},
		groupTool{mgr: m, name: "GroupMembers", desc: "List members, aliases, roles, and live status in an Agent Group.", uid: paneUID, readOnly: true},
	}
}

func (t groupTool) Name() string        { return t.name }
func (t groupTool) Kind() string        { return "other" }
func (t groupTool) ReadOnly() bool      { return t.readOnly }
func (t groupTool) Description() string { return t.desc }

func (t groupTool) Schema() json.RawMessage {
	switch t.name {
	case "GroupPost":
		return json.RawMessage(`{"type":"object","properties":{"group":{"type":"string","description":"Group ID or name (optional when replying to active dispatch)"},"dispatch":{"type":"string","description":"Use the exact dispatch ID (gdsp_...) to reply. Omit only for a standalone note."},"reply_to":{"type":"string","description":"Optional parent message code (gmsg_...) or seq"},"body":{"type":"string","description":"Markdown reply. Mentions are references by default."},"handoff_to":{"type":"array","items":{"type":"string"},"description":"Explicitly request a response from named peers"}},"required":["body"],"additionalProperties":false}`)
	case "GroupRead":
		return json.RawMessage(`{"type":"object","properties":{"group":{"type":"string","description":"Group ID or name"},"since_seq":{"type":"integer","description":"Return messages with groupSeq > since_seq"},"limit":{"type":"integer","description":"Max messages to return (default 30)"}},"required":["group"],"additionalProperties":false}`)
	case "GroupMembers":
		return json.RawMessage(`{"type":"object","properties":{"group":{"type":"string","description":"Group ID or name"}},"required":["group"],"additionalProperties":false}`)
	default:
		return json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)
	}
}

func (t groupTool) Execute(_ context.Context, ec *tools.ExecContext, raw json.RawMessage) tools.ToolOutput {
	fail := func(msg string) tools.ToolOutput { return tools.ToolOutput{IsError: true, Text: msg} }
	eng, disp, err := t.mgr.groupEngine()
	if err != nil {
		return fail(err.Error())
	}
	var in struct {
		HandoffTo []string `json:"handoff_to"`
		Group     string   `json:"group"`
		Dispatch  string   `json:"dispatch"`
		ReplyTo   string   `json:"reply_to"`
		Body      string   `json:"body"`
		SinceSeq  int64    `json:"since_seq"`
		Limit     int      `json:"limit"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return fail(err.Error())
	}

	if t.name != "GroupPost" {
		g, err := eng.Store().GetGroup(in.Group)
		if err != nil {
			return fail(err.Error())
		}
		members, err := eng.Store().FindMembersByPaneUID(t.uid)
		if err != nil {
			return fail(err.Error())
		}
		joined := false
		for _, mem := range members {
			if mem.GroupID == g.ID {
				joined = true
				break
			}
		}
		if !joined {
			return fail(group.ErrUnauthorized.Error())
		}
		if blind, berr := eng.Store().HasBlindActiveDispatchForPane(g.ID, t.uid); berr != nil {
			return fail(berr.Error())
		} else if blind {
			return fail("group read tools are disabled during blind independent review or anonymous critique; rely on the provided context envelope")
		}
	}
	switch t.name {
	case "GroupMembers":
		g, err := eng.Store().GetGroup(in.Group)
		if err != nil {
			return fail(err.Error())
		}
		members, err := eng.Store().ListMembers(g.ID)
		if err != nil {
			return fail(err.Error())
		}
		members = t.mgr.enrichMembers(g.ID, members)
		for i := range members {
			members[i].ID = ""
			members[i].PaneUID = ""
			members[i].WorkspaceUID = ""
		}
		b, _ := json.Marshal(members)
		return tools.ToolOutput{Text: string(b)}

	case "GroupRead":
		g, err := eng.Store().GetGroup(in.Group)
		if err != nil {
			return fail(err.Error())
		}
		limit := in.Limit
		if limit <= 0 {
			limit = 30
		}
		msgs, err := eng.Store().ListMessages(g.ID, in.SinceSeq, limit)
		if err != nil {
			return fail(err.Error())
		}
		for i := range msgs {
			msgs[i].SenderPaneUID = ""
		}
		b, _ := json.Marshal(msgs)
		return tools.ToolOutput{Text: string(b)}

	case "GroupPost":
		groupRef := strings.TrimSpace(in.Group)
		memberships, _ := eng.Store().FindMembersByPaneUID(t.uid)
		var matched *group.Member
		if groupRef != "" {
			if g, gerr := eng.Store().GetGroup(groupRef); gerr == nil {
				for i := range memberships {
					if memberships[i].GroupID == g.ID {
						matched = &memberships[i]
						break
					}
				}
			}
		} else if len(memberships) == 1 {
			matched = &memberships[0]
			groupRef = matched.GroupID
		} else if d, ok, _ := eng.Store().FindActiveDispatchForPane(t.uid); ok {
			groupRef = d.GroupID
			for i := range memberships {
				if memberships[i].ID == d.MemberID {
					matched = &memberships[i]
					break
				}
			}
		}
		if matched == nil {
			return fail("this agent pane is not a member of the specified group")
		}
		if strings.TrimSpace(in.Dispatch) == "" {
			if blind, berr := eng.Store().HasBlindActiveDispatchForPane(matched.GroupID, t.uid); berr != nil {
				return fail(berr.Error())
			} else if blind {
				return fail("standalone group posts are disabled during blind independent review or anonymous critique; reply using your active dispatch ID")
			}
		}
		msg, d, settled, err := eng.SettleReply(group.SettleInput{
			GroupRef:      groupRef,
			DispatchID:    strings.TrimSpace(in.Dispatch),
			MemberID:      matched.ID,
			MemberAlias:   matched.Alias,
			PaneUID:       t.uid,
			ReplyToRef:    strings.TrimSpace(in.ReplyTo),
			Body:          in.Body,
			CaptureSource: group.CaptureNativeTool,
			HandoffTo:     in.HandoffTo,
		})
		if err != nil {
			return fail(err.Error())
		}
		if disp != nil && d.ID != "" {
			disp.replyReceived(d.ID)
		}
		b, _ := json.Marshal(map[string]any{
			"ok":      settled,
			"message": msg,
			"code":    msg.Code,
			"settled": settled,
		})
		return tools.ToolOutput{Text: string(b)}
	}
	return fail("unknown group tool " + t.name)
}
