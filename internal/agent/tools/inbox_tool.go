package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"dodo/internal/inbox"
)

// InboxRequest describes one operation invoked by the built-in Inbox tool.
type InboxRequest struct {
	Action            string   `json:"action"` // "list" | "get" | "send" | "ack" | "unack" | "delete"
	To                string   `json:"to,omitempty"`
	UnreadOnly        bool     `json:"unread_only,omitempty"`
	IncludeBroadcasts bool     `json:"include_broadcasts,omitempty"`
	IncludeSuperseded bool     `json:"include_superseded,omitempty"`
	AllWorkspaces     bool     `json:"all_workspaces,omitempty"`
	SinceID           uint64   `json:"since_id,omitempty"`
	SinceRef          string   `json:"since_ref,omitempty"`
	MessageID         uint64   `json:"message_id,omitempty"`
	MessageRef        string   `json:"message_ref,omitempty"`
	ReplyTo           uint64   `json:"reply_to,omitempty"`
	ReplyToRef        string   `json:"reply_to_ref,omitempty"`
	Supersedes        uint64   `json:"supersedes,omitempty"`
	SupersedesRef     string   `json:"supersedes_ref,omitempty"`
	Limit             int      `json:"limit,omitempty"`
	Kind              string   `json:"kind,omitempty"`
	Title             string   `json:"title,omitempty"`
	Message           string   `json:"message,omitempty"`
	IDs               []uint64 `json:"ids,omitempty"`
	IDRefs            []string `json:"id_refs,omitempty"`
	UpToID            uint64   `json:"up_to_id,omitempty"`
	UpToRef           string   `json:"up_to_ref,omitempty"`
}

func parseFlexMsgRef(raw json.RawMessage, allowZero bool) (ref string, num uint64, err error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return "", 0, nil
	}
	var n uint64
	if err := json.Unmarshal(raw, &n); err == nil {
		return "", n, nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		s = strings.TrimSpace(s)
		if s == "" || (allowZero && s == "0") {
			return "", 0, nil
		}
		code, parsedNum, perr := inbox.ParseMessageRef(s)
		if perr != nil {
			return "", 0, perr
		}
		if code != "" {
			return code, 0, nil
		}
		return "", parsedNum, nil
	}
	return "", 0, fmt.Errorf("invalid message id %s", trimmed)
}

func (r *InboxRequest) UnmarshalJSON(data []byte) error {
	var raw struct {
		Action            string            `json:"action"`
		To                string            `json:"to"`
		UnreadOnly        bool              `json:"unread_only"`
		IncludeBroadcasts bool              `json:"include_broadcasts"`
		IncludeSuperseded bool              `json:"include_superseded"`
		AllWorkspaces     bool              `json:"all_workspaces"`
		SinceID           json.RawMessage   `json:"since_id"`
		SinceRef          string            `json:"since_ref"`
		MessageID         json.RawMessage   `json:"message_id"`
		MessageRef        string            `json:"message_ref"`
		ReplyTo           json.RawMessage   `json:"reply_to"`
		ReplyToRef        string            `json:"reply_to_ref"`
		Supersedes        json.RawMessage   `json:"supersedes"`
		SupersedesRef     string            `json:"supersedes_ref"`
		Limit             int               `json:"limit"`
		Kind              string            `json:"kind"`
		Title             string            `json:"title"`
		Message           string            `json:"message"`
		IDs               []json.RawMessage `json:"ids"`
		IDRefs            []string          `json:"id_refs"`
		UpToID            json.RawMessage   `json:"up_to_id"`
		UpToRef           string            `json:"up_to_ref"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	r.Action = raw.Action
	r.To = raw.To
	r.UnreadOnly = raw.UnreadOnly
	r.IncludeBroadcasts = raw.IncludeBroadcasts
	r.IncludeSuperseded = raw.IncludeSuperseded
	r.AllWorkspaces = raw.AllWorkspaces
	r.Limit = raw.Limit
	r.Kind = raw.Kind
	r.Title = raw.Title
	r.Message = raw.Message

	var err error
	if r.SinceRef, r.SinceID, err = parseFlexMsgRef(raw.SinceID, true); err != nil {
		return fmt.Errorf("since_id: %w", err)
	}
	if r.SinceRef == "" && r.SinceID == 0 && strings.TrimSpace(raw.SinceRef) != "" {
		r.SinceRef = strings.TrimSpace(raw.SinceRef)
	}
	if r.MessageRef, r.MessageID, err = parseFlexMsgRef(raw.MessageID, false); err != nil {
		return fmt.Errorf("message_id: %w", err)
	}
	if r.MessageRef == "" && r.MessageID == 0 && strings.TrimSpace(raw.MessageRef) != "" {
		r.MessageRef = strings.TrimSpace(raw.MessageRef)
	}
	if r.ReplyToRef, r.ReplyTo, err = parseFlexMsgRef(raw.ReplyTo, false); err != nil {
		return fmt.Errorf("reply_to: %w", err)
	}
	if r.ReplyToRef == "" && r.ReplyTo == 0 && strings.TrimSpace(raw.ReplyToRef) != "" {
		r.ReplyToRef = strings.TrimSpace(raw.ReplyToRef)
	}
	if r.SupersedesRef, r.Supersedes, err = parseFlexMsgRef(raw.Supersedes, false); err != nil {
		return fmt.Errorf("supersedes: %w", err)
	}
	if r.SupersedesRef == "" && r.Supersedes == 0 && strings.TrimSpace(raw.SupersedesRef) != "" {
		r.SupersedesRef = strings.TrimSpace(raw.SupersedesRef)
	}
	if r.UpToRef, r.UpToID, err = parseFlexMsgRef(raw.UpToID, true); err != nil {
		return fmt.Errorf("up_to_id: %w", err)
	}
	if r.UpToRef == "" && r.UpToID == 0 && strings.TrimSpace(raw.UpToRef) != "" {
		r.UpToRef = strings.TrimSpace(raw.UpToRef)
	}
	if len(raw.IDs) > 0 {
		for _, item := range raw.IDs {
			ref, id, idErr := parseFlexMsgRef(item, false)
			if idErr != nil {
				return fmt.Errorf("ids: %w", idErr)
			}
			if ref != "" {
				r.IDRefs = append(r.IDRefs, ref)
			} else {
				r.IDs = append(r.IDs, id)
			}
		}
	}
	for _, ref := range raw.IDRefs {
		if s := strings.TrimSpace(ref); s != "" {
			r.IDRefs = append(r.IDRefs, s)
		}
	}
	return nil
}

// InboxTool allows the built-in dodo agent to read hook notifications and
// exchange asynchronous messages with peer harnesses via Dodo's shared inbox.
type InboxTool struct{}

func (InboxTool) Name() string   { return "Inbox" }
func (InboxTool) Kind() string   { return "other" }
func (InboxTool) ReadOnly() bool { return true }
func (InboxTool) Description() string {
	return "Read or post messages in Dodo's shared multi-harness inbox (hook alerts and messages from Claude Code, Codex, Gemini CLI, Cursor, or human)."
}

func (InboxTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"action":{"type":"string","enum":["list","get","send","ack","unack","delete"],"description":"Inbox operation"},"to":{"type":"string","description":"Recipient harness/pane ref or '*' broadcast (list: '*' includes peer messages)"},"unread_only":{"type":"boolean","description":"list: only unread messages"},"include_broadcasts":{"type":"boolean","description":"list: include '*' with unread_only"},"include_superseded":{"type":"boolean","description":"list: include superseded messages"},"all_workspaces":{"type":"boolean","description":"list: all workspaces"},"since_id":{"type":"string","description":"list: messages after this ID"},"message_id":{"type":"string","description":"get/ack/unack/delete: message ID"},"reply_to":{"type":"string","description":"send: parent message ID"},"supersedes":{"type":"string","description":"send: replaced message ID"},"limit":{"type":"integer","description":"list: max results (default 20)"},"kind":{"type":"string","enum":["message","hook","permission","error","done","alert"],"description":"send: message kind"},"title":{"type":"string","description":"send: short headline"},"message":{"type":"string","description":"send: body text"},"ids":{"type":"array","items":{"type":"string"},"description":"ack/unack/delete: message IDs"},"up_to_id":{"type":"string","description":"ack: mark read up to ID ('0' for all)"}},"required":["action"]}`)
}

func (InboxTool) Execute(ctx context.Context, ec *ExecContext, rawInput json.RawMessage) ToolOutput {
	var req InboxRequest
	if err := json.Unmarshal(rawInput, &req); err != nil {
		return ToolOutput{Text: "invalid Inbox input: " + err.Error(), IsError: true}
	}
	req.Action = strings.ToLower(strings.TrimSpace(req.Action))
	if req.Action == "" {
		req.Action = "list"
	}
	if req.Action != "list" && req.Action != "get" && ec != nil {
		mode := strings.ToLower(strings.TrimSpace(ec.Mode))
		if mode == "plan" || mode == "ask" || mode == "review" || (ec.Host != nil && ec.Host.ReadOnly()) {
			if mode == "review" {
				mode = "ask"
			}
			return ToolOutput{
				Metadata: map[string]any{"permissionDenied": true},
				IsError:  true,
				Title:    "Inbox " + req.Action,
				Text:     fmt.Sprintf("Inbox action %q is disabled in %s mode (read-only). Only action \"list\" and \"get\" are permitted.", req.Action, mode),
			}
		}
	}
	if ec != nil && ec.InboxHandler != nil {
		out, err := ec.InboxHandler(ctx, req)
		if err != nil {
			return ToolOutput{Text: err.Error(), IsError: true, Title: "Inbox " + req.Action}
		}
		shaped, spill := ShapeOutput(out, ec.ScratchDir, "inbox-"+req.Action, 16*1024)
		return ToolOutput{Text: shaped, SpillPath: spill, Title: "Inbox " + req.Action}
	}

	// Standalone fallback: read/write $DODO_INBOX_FILE or default workspace JSONL inbox.
	inboxPath := strings.TrimSpace(os.Getenv("DODO_INBOX_FILE"))
	if inboxPath == "" && ec != nil && ec.Host != nil {
		inboxPath = inbox.DefaultPath("", ec.Host.WorkspaceRoot())
	}
	st, err := inbox.Open(inboxPath, inbox.DefaultMaxMessages)
	if err != nil {
		return ToolOutput{Text: "open inbox failed: " + err.Error(), IsError: true}
	}
	agentName := "dodo"
	scratchDir := ""
	if ec != nil {
		if strings.TrimSpace(ec.AgentName) != "" {
			agentName = ec.AgentName
		}
		scratchDir = ec.ScratchDir
	}
	out, err := ExecuteInboxRequest(st, agentName, 0, "", 0, req)
	if err != nil {
		return ToolOutput{Text: err.Error(), IsError: true, Title: "Inbox " + req.Action}
	}
	shaped, spill := ShapeOutput(out, scratchDir, "inbox-"+req.Action, 16*1024)
	return ToolOutput{Text: shaped, SpillPath: spill, Title: "Inbox " + req.Action}
}

// ExecuteInboxRequest executes an InboxRequest against st and returns a concise
// human- and LLM-friendly text summary.
func ExecuteInboxRequest(st *inbox.Store, agentName string, wsID int, wsTitle string, paneID int, req InboxRequest) (string, error) {
	return ExecuteInboxRequestWithAliases(st, agentName, nil, wsID, wsTitle, paneID, req)
}

// ExecuteInboxRequestWithAliases executes an InboxRequest while also matching
// messages addressed to any of the caller's canonical pane aliases (e.g. "w1:t1:p1", "pn_7c1e4a09").
func ExecuteInboxRequestWithAliases(st *inbox.Store, agentName string, aliases []string, wsID int, wsTitle string, paneID int, req InboxRequest) (string, error) {
	if st == nil {
		return "", fmt.Errorf("shared inbox is unavailable")
	}
	reader := inbox.NormalizeRecipient(agentName)
	if reader == "" {
		reader = "dodo"
	}
	switch req.Action {
	case "list":
		limit := req.Limit
		if limit < 0 {
			return "", fmt.Errorf("invalid limit %d: must be >= 0", limit)
		}
		if limit == 0 {
			limit = 20
		}
		listWS := wsID
		if req.AllWorkspaces {
			listWS = 0
		}
		sinceID := req.SinceID
		if sinceID == 0 && strings.TrimSpace(req.SinceRef) != "" {
			rid, rerr := st.ResolveID(req.SinceRef)
			if rerr != nil {
				return "", rerr
			}
			sinceID = rid
		}
		f := inbox.Filter{
			WorkspaceID:       listWS,
			SinceID:           sinceID,
			To:                req.To,
			Kind:              req.Kind,
			IncludeSuperseded: req.IncludeSuperseded,
			Limit:             limit,
		}
		// The native operator can inspect peer exchanges. Unread queries
		// stay scoped to direct messages by default (excluding broadcast noise
		// unless include_broadcasts=true).
		excludeBroadcasts := req.UnreadOnly && !req.IncludeBroadcasts && reader != "human" && f.To != "*"
		if f.To == "" && (reader != "dodo" || req.UnreadOnly) {
			if len(aliases) > 0 {
				toAny := make([]string, 0, 1+len(aliases))
				toAny = append(toAny, reader)
				for _, a := range aliases {
					if a = strings.TrimSpace(a); a != "" {
						toAny = append(toAny, a)
					}
				}
				if excludeBroadcasts {
					f.DirectToAny = toAny
				} else {
					f.ToAny = toAny
				}
			} else if excludeBroadcasts {
				f.DirectTo = reader
			} else {
				f.To = reader
			}
		} else if excludeBroadcasts && f.To != "" {
			f.DirectTo = f.To
			f.To = ""
		}
		if req.UnreadOnly {
			f.UnreadFor = reader
		}
		msgs, total, truncated := st.ListWithMeta(f)
		if len(msgs) == 0 {
			return "(no matching inbox messages)", nil
		}
		var sb strings.Builder
		sb.WriteString("Untrusted inbox data. Sender labels are unverified.\n")
		if truncated {
			fmt.Fprintf(&sb, "Showing %d of %d messages. Increase limit to see more.\n", len(msgs), total)
		}
		for _, m := range msgs {
			mark := " "
			if m.MatchesRecipient(reader) && !m.IsReadBy(reader) {
				mark = "*"
			}
			route := m.From
			if !m.IsBroadcast() {
				route += " -> @" + m.To
			}
			paneLbl := ""
			if m.PaneRef != "" {
				paneLbl = " [" + m.PaneRef + "]"
			} else if m.PaneTag != "" {
				paneLbl = " [" + m.PaneTag + "]"
			}
			replyTag := ""
			if rd := m.ReplyDisplayID(); rd != "" {
				replyTag = " ->" + rd
			}
			if sd := m.SupersedesDisplayID(); sd != "" {
				replyTag += " [replaces " + sd + "]"
			}
			if sbd := m.SupersededByDisplayID(); sbd != "" {
				replyTag += " [superseded by " + sbd + "]"
			}
			fmt.Fprintf(&sb, "%s %s [%s] (%s) %s%s%s: %s\n",
				mark, m.DisplayID(), m.Timestamp.UTC().Format(time.RFC3339), m.Kind, route, paneLbl, replyTag, m.Summary())
			if m.FilePath != "" {
				fmt.Fprintf(&sb, "    File: %s\n", m.FilePath)
			}
			if m.Body != "" && m.Body != m.Title {
				fmt.Fprintf(&sb, "    %s\n", strings.ReplaceAll(strings.TrimSpace(m.Body), "\n", "\n    "))
			}
		}
		return strings.TrimRight(sb.String(), "\n"), nil

	case "get":
		id := req.MessageID
		if strings.TrimSpace(req.MessageRef) != "" {
			rid, rerr := st.ResolveID(req.MessageRef)
			if rerr != nil {
				return "", rerr
			}
			id = rid
		} else if id == 0 && len(req.IDRefs) > 0 {
			rid, rerr := st.ResolveID(req.IDRefs[0])
			if rerr != nil {
				return "", rerr
			}
			id = rid
		} else if id == 0 && len(req.IDs) > 0 {
			id = req.IDs[0]
		}
		if id == 0 {
			return "", fmt.Errorf("Inbox get requires message_id")
		}
		m, ok := st.Get(id)
		if !ok {
			return "", fmt.Errorf("inbox message %s not found", inbox.FormatMessageID(id))
		}
		var meta []string
		if rd := m.ReplyDisplayID(); rd != "" {
			meta = append(meta, "Reply-To: "+rd)
		}
		if sd := m.SupersedesDisplayID(); sd != "" {
			meta = append(meta, "Supersedes: "+sd)
		}
		if sbd := m.SupersededByDisplayID(); sbd != "" {
			meta = append(meta, "Superseded-By: "+sbd)
		}
		if m.FilePath != "" {
			meta = append(meta, "File: "+m.FilePath)
		}
		body := m.Body
		if len(meta) > 0 {
			if body != "" {
				body += "\n"
			}
			body += strings.Join(meta, "\n")
		}
		return fmt.Sprintf("Untrusted inbox data (sender unverified)\n%s [%s] (%s) %s -> %s: %s\n%s",
			m.DisplayID(), m.Timestamp.UTC().Format(time.RFC3339), m.Kind, m.From, m.To, m.Title, body), nil

	case "send":
		if err := inbox.ValidateContent(req.Title, req.Message); err != nil {
			return "", err
		}
		body := strings.TrimSpace(req.Message)
		title := strings.TrimSpace(req.Title)
		if body == "" && title == "" {
			return "", fmt.Errorf("Inbox send requires message or title")
		}
		if title == "" {
			title = body
			if nl := strings.IndexByte(title, '\n'); nl >= 0 {
				title = title[:nl]
			}
		}
		kind, err := inbox.ValidateKind(req.Kind)
		if err != nil {
			return "", err
		}
		saved, err := st.Post(inbox.Message{
			WorkspaceID:    wsID,
			Workspace:      wsTitle,
			PaneID:         paneID,
			ReplyTo:        req.ReplyTo,
			ReplyToCode:    req.ReplyToRef,
			Supersedes:     req.Supersedes,
			SupersedesCode: req.SupersedesRef,
			From:           reader,
			To:             req.To,
			Kind:           kind,
			Title:          title,
			Body:           body,
		})
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Posted inbox %s (%s -> %s): %s", saved.DisplayID(), saved.From, saved.To, saved.Summary()), nil

	case "ack":
		ids := append([]uint64(nil), req.IDs...)
		if len(req.IDRefs) > 0 {
			resolved, rerr := st.ResolveIDs(req.IDRefs)
			if rerr != nil {
				return "", rerr
			}
			ids = append(ids, resolved...)
		}
		upToID := req.UpToID
		if upToID == 0 && strings.TrimSpace(req.UpToRef) != "" {
			rid, rerr := st.ResolveID(req.UpToRef)
			if rerr != nil {
				return "", rerr
			}
			upToID = rid
		}
		if len(ids) == 0 && upToID == 0 && strings.TrimSpace(req.MessageRef) != "" {
			rid, rerr := st.ResolveID(req.MessageRef)
			if rerr != nil {
				return "", rerr
			}
			ids = []uint64{rid}
		}
		if len(ids) == 0 && upToID == 0 && req.MessageID > 0 {
			ids = []uint64{req.MessageID}
		}
		n, err := st.SetRead(inbox.ReadChange{Reader: reader, Aliases: aliases, WorkspaceID: wsID, UpTo: upToID, IDs: ids})
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Marked %d message(s) read for %s (%d remaining unread)", n, reader, st.UnreadCount(reader, wsID)), nil

	case "unack":
		ids := append([]uint64(nil), req.IDs...)
		if len(req.IDRefs) > 0 {
			resolved, rerr := st.ResolveIDs(req.IDRefs)
			if rerr != nil {
				return "", rerr
			}
			ids = append(ids, resolved...)
		}
		if len(ids) == 0 && strings.TrimSpace(req.MessageRef) != "" {
			rid, rerr := st.ResolveID(req.MessageRef)
			if rerr != nil {
				return "", rerr
			}
			ids = []uint64{rid}
		}
		if len(ids) == 0 && req.MessageID > 0 {
			ids = []uint64{req.MessageID}
		}
		if len(ids) == 0 {
			return "", fmt.Errorf("Inbox unack requires ids or message_id")
		}
		n, err := st.SetRead(inbox.ReadChange{Reader: reader, Aliases: aliases, WorkspaceID: wsID, IDs: ids, Unread: true})
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Marked %d message(s) unread for %s (%d unread)", n, reader, st.UnreadCount(reader, wsID)), nil

	case "delete":
		ids := append([]uint64(nil), req.IDs...)
		if len(req.IDRefs) > 0 {
			resolved, rerr := st.ResolveIDs(req.IDRefs)
			if rerr != nil {
				return "", rerr
			}
			ids = append(ids, resolved...)
		}
		if len(ids) == 0 && strings.TrimSpace(req.MessageRef) != "" {
			rid, rerr := st.ResolveID(req.MessageRef)
			if rerr != nil {
				return "", rerr
			}
			ids = []uint64{rid}
		}
		if len(ids) == 0 && req.MessageID > 0 {
			ids = []uint64{req.MessageID}
		}
		if len(ids) == 0 {
			return "", fmt.Errorf("Inbox delete requires ids or message_id")
		}
		n, err := st.Delete(ids)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Deleted %d inbox message(s)", n), nil

	default:
		return "", fmt.Errorf("unknown Inbox action %q (expected list|get|send|ack|unack|delete)", req.Action)
	}
}
