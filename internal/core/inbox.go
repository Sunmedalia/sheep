package core

import (
	"context"
	"fmt"
	"strings"

	"dodo/internal/agent/tools"
	"dodo/internal/daemon"
	"dodo/internal/inbox"
)

func (m *WorkspaceManager) workspaceByIDLocked(id int) *Workspace {
	for _, ws := range m.workspaces {
		if ws.ID == id {
			return ws
		}
	}
	return nil
}

// InboxPath returns the backing JSONL file path of the shared inbox (or "" in-memory).
func (m *WorkspaceManager) InboxPath() string {
	if m == nil || m.inbox == nil {
		return ""
	}
	return m.inbox.Path()
}

// PostInbox appends a message to the shared inbox, emits an `inbox.message`
// mux event, and notifies attached UI clients.
func (m *WorkspaceManager) PostInbox(msg inbox.Message) inbox.Message {
	saved, _ := m.postInboxErr(msg)
	return saved
}

// inboxPaneRecipientName returns a stable per-pane recipient identity for
// pane-addressed messages. Unnamed terminal panes keep RecipientName empty so
// generic harness readers (e.g. "pi") cannot read or ack a sibling pane's mail.
func inboxPaneRecipientName(p *Pane) string {
	if p.Kind == PaneAgent {
		return "dodo"
	}
	if inbox.ValidIdentity(p.CustomTitle) {
		return inbox.NormalizeRecipient(p.CustomTitle)
	}
	return ""
}

// inboxPaneName is called with the workspace lock held. Named terminal
// instances (pi-1, pi-2) have independent mailboxes.
func inboxPaneName(p *Pane) string {
	if name := inboxPaneRecipientName(p); name != "" {
		return name
	}
	if det := p.DetectedAgentStatus(); det != nil && det.Agent != "" {
		return inbox.NormalizeRecipient(det.Agent)
	}
	if ext := p.ExternalAgentStatus(); ext != nil && ext.Agent != "" {
		return inbox.NormalizeRecipient(ext.Agent)
	}
	return ""
}

func (m *WorkspaceManager) postInboxErr(msg inbox.Message) (inbox.Message, error) {
	if m == nil || m.inbox == nil {
		return msg, fmt.Errorf("shared inbox is unavailable")
	}
	var notice func(string) error
	if kind, _, ok := strings.Cut(msg.To, ":"); ok && (kind == "task" || kind == "dispatch" || kind == "worker" || kind == "run") {
		e, err := m.engine()
		if err != nil {
			return msg, err
		}
		runID, target, err := e.ResolveRecipient(context.Background(), msg.To)
		if err != nil {
			return msg, err
		}
		m.mu.RLock()
		ws, _, err := m.resolveTargetLocked(target)
		if err == nil {
			msg.WorkspaceID = ws.ID
			msg.Workspace = ws.DisplayTitle()
		}
		m.mu.RUnlock()
		if err != nil {
			return msg, err
		}
		msg.To = target
		switch msg.Kind {
		case "question", "reply", "blocked", "dispatch", "handoff", "worker_done", "worker_failed":
			notice = func(id string) error { return e.NotifyMessage(runID, target, id, msg.Kind) }
		}
	}
	if inbox.IsPaneAddress(msg.To) {
		m.mu.RLock()
		ws, p, err := m.resolveTargetLocked(inbox.NormalizeRecipient(msg.To))
		if err == nil && p != nil {
			msg.WorkspaceID, msg.Workspace = ws.ID, ws.DisplayTitle()
			msg.RecipientRef, msg.RecipientName = p.ScopeRef(ws.ID), inboxPaneRecipientName(p)
			msg.To = p.UID
			if msg.To == "" {
				msg.To = msg.RecipientRef
			}
		}
		m.mu.RUnlock()
		if err == nil && p != nil {
			m.noteInboxPanes(msg.To, msg.RecipientRef)
		}
		if err != nil {
			return msg, err
		}
		if p == nil {
			return msg, fmt.Errorf("unknown inbox pane")
		}
	}
	if msg.Workspace == "" && msg.WorkspaceID > 0 {
		m.mu.RLock()
		if ws := m.workspaceByIDLocked(msg.WorkspaceID); ws != nil {
			msg.Workspace = ws.DisplayTitle()
		}
		m.mu.RUnlock()
	}
	if msg.PaneRef == "" && msg.PaneID > 0 {
		msg.PaneRef = m.PaneRefByID(msg.PaneID)
	}
	saved, err := m.inbox.Post(msg)
	if err != nil {
		return inbox.Message{}, err
	}
	if notice != nil {
		if err := notice(saved.DisplayID()); err != nil {
			return saved, fmt.Errorf("stored %s but scheduling notification failed: %w", saved.DisplayID(), err)
		}
	}
	detail := saved.From
	if saved.To != "" && saved.To != "*" {
		detail += "->" + saved.To
	}
	if saved.Kind != "" {
		detail += ":" + saved.Kind
	}
	m.publishEvent(daemon.MuxEvent{
		Type:      "inbox.message",
		InboxFrom: saved.From, InboxTo: saved.To, InboxKind: saved.Kind, InboxRecipient: saved.RecipientName, InboxRef: saved.RecipientRef, InboxID: saved.DisplayID(),
		WorkspaceID: saved.WorkspaceID,
		PaneID:      saved.PaneID,
		PaneRef:     saved.PaneRef,
		Detail:      detail,
		Text:        saved.Summary(),
	})
	m.emitChange()
	return saved, nil
}

// ListInbox returns inbox messages matching filter in ascending ID order.
func (m *WorkspaceManager) ListInbox(f inbox.Filter) []inbox.Message {
	if m == nil || m.inbox == nil {
		return nil
	}
	return m.inbox.List(f)
}

// ListInboxWithMeta returns matching inbox messages plus total matching count and truncation flag.
func (m *WorkspaceManager) ListInboxWithMeta(f inbox.Filter) ([]inbox.Message, int, bool) {
	if m == nil || m.inbox == nil {
		return nil, 0, false
	}
	return m.inbox.ListWithMeta(f)
}

// AckInbox marks messages as read for reader and notifies attached UI clients.
func (m *WorkspaceManager) AckInbox(reader string, upToID uint64, ids []uint64) int {
	n, _ := m.ackInboxErr(reader, upToID, ids)
	return n
}

func (m *WorkspaceManager) ackInboxErr(reader string, upToID uint64, ids []uint64) (int, error) {
	if m == nil || m.inbox == nil {
		return 0, fmt.Errorf("shared inbox is unavailable")
	}
	var changed []uint64
	n, err := m.inbox.SetRead(inbox.ReadChange{Reader: reader, UpTo: upToID, IDs: ids, Changed: &changed})
	if err != nil {
		return 0, err
	}
	if n > 0 {
		m.publishAckEvents(reader, changed)
		m.emitChange()
	}
	return n, nil
}

// GetInbox retrieves a single inbox message by ID.
func (m *WorkspaceManager) GetInbox(id uint64) (inbox.Message, bool) {
	if m == nil || m.inbox == nil {
		return inbox.Message{}, false
	}
	return m.inbox.Get(id)
}

// ResolveInboxID resolves a generated message code ("msg_...") or numeric ID to its internal ID.
func (m *WorkspaceManager) ResolveInboxID(ref string) (uint64, error) {
	if m == nil || m.inbox == nil {
		return 0, fmt.Errorf("shared inbox is unavailable")
	}
	return m.inbox.ResolveID(ref)
}

// ResolveInboxIDs resolves generated message codes or numeric IDs to internal IDs.
func (m *WorkspaceManager) ResolveInboxIDs(refs []string) ([]uint64, error) {
	if m == nil || m.inbox == nil {
		return nil, fmt.Errorf("shared inbox is unavailable")
	}
	return m.inbox.ResolveIDs(refs)
}

// UnackInbox marks the specified message IDs as unread for reader.
func (m *WorkspaceManager) UnackInbox(reader string, ids []uint64) int {
	if m == nil || m.inbox == nil {
		return 0
	}
	n, err := m.inbox.Unack(reader, ids)
	if err == nil && n > 0 {
		m.emitChange()
	}
	return n
}

// DeleteInbox deletes specific inbox messages by ID and notifies UI clients.
func (m *WorkspaceManager) DeleteInbox(ids []uint64) int {
	n, _ := m.deleteInboxErr(ids)
	return n
}

func (m *WorkspaceManager) deleteInboxErr(ids []uint64) (int, error) {
	if m == nil || m.inbox == nil {
		return 0, fmt.Errorf("shared inbox is unavailable")
	}
	n, err := m.inbox.Delete(ids)
	if err != nil {
		return 0, err
	}
	if n > 0 {
		m.emitChange()
	}
	return n, nil
}

// ClearInbox removes inbox messages (all when workspaceID <= 0, or scoped to workspaceID).
func (m *WorkspaceManager) ClearInbox(workspaceID int) int {
	n, _ := m.clearInboxErr(workspaceID)
	return n
}

func (m *WorkspaceManager) clearInboxErr(workspaceID int) (int, error) {
	if m == nil || m.inbox == nil {
		return 0, fmt.Errorf("shared inbox is unavailable")
	}
	n, err := m.inbox.Clear(workspaceID)
	if err != nil {
		return 0, err
	}
	if n > 0 {
		m.emitChange()
	}
	return n, nil
}

// UnreadInboxCount returns unread messages for reader across all or one workspace.
func (m *WorkspaceManager) UnreadInboxCount(reader string, workspaceID int) int {
	if m == nil || m.inbox == nil {
		return 0
	}
	return m.inbox.UnreadCount(reader, workspaceID)
}

// LatestInboxNotice returns the latest message ID and copy for TUI toast triggers.
func (m *WorkspaceManager) LatestInboxNotice() (uint64, *inbox.Message) {
	if m == nil || m.inbox == nil {
		return 0, nil
	}
	return m.inbox.LatestNotice()
}

// handleAgentInboxTool executes a built-in native agent's Inbox tool request
// through WorkspaceManager so sent messages publish mux events and update TUI.
func (m *WorkspaceManager) handleAgentInboxTool(_ context.Context, wsID, paneID int, agentName string, req tools.InboxRequest) (string, error) {
	if m == nil || m.inbox == nil {
		return "", fmt.Errorf("shared inbox is unavailable")
	}
	if req.Action == "send" {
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
		from := inbox.NormalizeRecipient(agentName)
		if from == "" {
			from = "dodo"
		}
		kind, kerr := inbox.ValidateKind(req.Kind)
		if kerr != nil {
			return "", kerr
		}
		saved, err := m.postInboxErr(inbox.Message{
			WorkspaceID:    wsID,
			PaneID:         paneID,
			ReplyTo:        req.ReplyTo,
			ReplyToCode:    strings.TrimSpace(req.ReplyToRef),
			Supersedes:     req.Supersedes,
			SupersedesCode: strings.TrimSpace(req.SupersedesRef),
			From:           from,
			To:             req.To,
			Kind:           kind,
			Title:          title,
			Body:           body,
		})
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Posted inbox %s (%s -> %s): %s", saved.DisplayID(), saved.From, saved.To, saved.Summary()), nil
	}
	wsTitle := ""
	var aliases []string
	m.mu.RLock()
	if ws := m.workspaceByIDLocked(wsID); ws != nil {
		wsTitle = ws.DisplayTitle()
		if paneID > 0 {
			if p := ws.Panes[paneID]; p != nil {
				if ref := p.ScopeRef(ws.ID); ref != "" {
					aliases = append(aliases, ref)
				}
				if p.UID != "" {
					aliases = append(aliases, p.UID)
				}
			}
		}
	}
	m.mu.RUnlock()
	out, err := tools.ExecuteInboxRequestWithAliases(m.inbox, agentName, aliases, wsID, wsTitle, paneID, req)
	if err == nil && (req.Action == "ack" || req.Action == "unack" || req.Action == "delete") {
		m.emitChange()
	}
	return out, err
}

// FocusPaneByID switches to the workspace & tab containing paneID and focuses it.
func (m *WorkspaceManager) FocusPaneByID(paneID int) (*Workspace, *Pane) {
	if paneID <= 0 {
		return nil, nil
	}
	m.mu.Lock()
	for _, ws := range m.workspaces {
		if p := ws.Panes[paneID]; p != nil {
			m.focusPaneLocked(ws, p)
			if p.tab != nil {
				p.tab.ZoomedPaneID = 0
			}
			m.mu.Unlock()
			m.emitChange()
			return ws, p
		}
	}
	m.mu.Unlock()
	return nil, nil
}

func inboxControlErr(err error) error {
	if err == nil {
		return nil
	}
	if strings.Contains(err.Error(), "not found") {
		return notFoundControl(err.Error())
	}
	return invalidControl(err.Error())
}

func (m *WorkspaceManager) muxInbox(req daemon.MuxInboxRequest) (daemon.MuxInboxResponse, error) {
	action := strings.ToLower(strings.TrimSpace(req.Action))
	if action == "" {
		action = "list"
	}
	if action == "scoped-ack" || action == "scoped-unack" {
		action = strings.TrimPrefix(action, "scoped-")
	}
	switch action {
	case "identity":
		m.mu.RLock()
		defer m.mu.RUnlock()
		_, p, err := m.resolveTargetLocked(req.Target)
		if err != nil || p == nil {
			return daemon.MuxInboxResponse{}, invalidControl("unknown inbox pane")
		}
		return daemon.MuxInboxResponse{OK: true, Identity: inboxPaneName(p)}, nil
	case "path":
		return daemon.MuxInboxResponse{
			OK:   true,
			Path: m.InboxPath(),
		}, nil

	case "get":
		id := req.MessageID
		if strings.TrimSpace(req.MessageRef) != "" {
			rid, rerr := m.ResolveInboxID(req.MessageRef)
			if rerr != nil {
				return daemon.MuxInboxResponse{}, inboxControlErr(rerr)
			}
			id = rid
		} else if id == 0 && len(req.MessageRefs) > 0 {
			rid, rerr := m.ResolveInboxID(req.MessageRefs[0])
			if rerr != nil {
				return daemon.MuxInboxResponse{}, inboxControlErr(rerr)
			}
			id = rid
		} else if id == 0 && len(req.IDs) > 0 {
			id = req.IDs[0]
		}
		if id == 0 {
			return daemon.MuxInboxResponse{}, invalidControl("inbox get requires a message id")
		}
		msg, ok := m.GetInbox(id)
		if !ok {
			return daemon.MuxInboxResponse{}, notFoundControl(fmt.Sprintf("inbox message %s not found", inbox.FormatMessageID(id)))
		}
		return daemon.MuxInboxResponse{
			OK:      true,
			Path:    m.InboxPath(),
			Message: &msg,
		}, nil

	case "list":
		if req.Limit < 0 {
			return daemon.MuxInboxResponse{}, invalidControl(fmt.Sprintf("invalid limit %d: must be >= 0", req.Limit))
		}
		sinceID := req.SinceID
		if sinceID == 0 && strings.TrimSpace(req.SinceRef) != "" {
			rid, rerr := m.ResolveInboxID(req.SinceRef)
			if rerr != nil {
				return daemon.MuxInboxResponse{}, inboxControlErr(rerr)
			}
			sinceID = rid
		}
		wsID := 0
		if !req.AllWorkspaces {
			wsID = req.WorkspaceID
			if wsID <= 0 && strings.TrimSpace(req.Target) != "" {
				m.mu.RLock()
				if ws, _, err := m.resolveTargetLocked(req.Target); err == nil && ws != nil {
					wsID = ws.ID
				}
				m.mu.RUnlock()
			}
		}
		reader := strings.TrimSpace(req.Reader)
		if reader == "" && req.To != "" && req.To != "*" {
			reader = req.To
		}
		// Inside a pane, the pane's own mailbox (pane-addressed mail with no
		// recipient name, e.g. unnamed terminal panes) is part of the reader's
		// identity. Without this, `--to claude` from an unnamed pane running
		// claude never sees mail addressed to that pane.
		var paneAliases []string
		if t := strings.TrimSpace(req.Target); t != "" && reader != "" {
			m.mu.RLock()
			if ws, p, err := m.resolveTargetLocked(t); err == nil && ws != nil && p != nil {
				rn := inbox.NormalizeRecipient(reader)
				ref := inbox.NormalizeRecipient(p.ScopeRef(ws.ID))
				uid := inbox.NormalizeRecipient(p.UID)
				if rn == inboxPaneName(p) || (uid != "" && rn == uid) || (ref != "" && rn == ref) {
					for _, a := range []string{uid, ref} {
						if a != "" {
							paneAliases = append(paneAliases, a)
						}
					}
				}
			}
			m.mu.RUnlock()
		}
		f := inbox.Filter{
			WorkspaceID:       wsID,
			SinceID:           sinceID,
			From:              req.From,
			Kind:              req.Kind,
			IncludeSuperseded: req.IncludeSuperseded,
			Limit:             req.Limit,
			PaneAliases:       paneAliases,
		}
		if req.DirectOnly && req.To != "" {
			f.DirectTo = req.To
		} else if req.To != "" {
			f.To = req.To
		}
		if reader == "" {
			reader = "human"
		}
		if req.UnreadOnly {
			f.UnreadFor = reader
		}
		if f.To == "" && f.DirectTo == "" && inbox.NormalizeRecipient(reader) != "human" && (req.UnreadOnly || len(paneAliases) > 0) {
			f.To = reader
		}
		msgs, total, truncated := m.ListInboxWithMeta(f)
		return daemon.MuxInboxResponse{
			OK:        true,
			Path:      m.InboxPath(),
			Messages:  msgs,
			Total:     total,
			Truncated: truncated,
			Unread:    m.unreadForFilter(f, reader),
		}, nil

	case "send":
		if err := inbox.ValidateContent(req.Title, req.Body); err != nil {
			return daemon.MuxInboxResponse{}, invalidControl(err.Error())
		}
		body := strings.TrimSpace(req.Body)
		title := strings.TrimSpace(req.Title)
		if body == "" && title == "" {
			return daemon.MuxInboxResponse{}, invalidControl("inbox send requires title or body")
		}
		if title == "" {
			title = body
			if nl := strings.IndexByte(title, '\n'); nl >= 0 {
				title = title[:nl]
			}
		}
		wsID := req.WorkspaceID
		wsTitle := ""
		paneID := 0
		m.mu.RLock()
		if req.SenderPane != "" {
			senderWS, sender, e := m.resolveTargetLocked(req.SenderPane)
			if e != nil || sender == nil {
				m.mu.RUnlock()
				return daemon.MuxInboxResponse{}, invalidControl("invalid sender pane")
			}
			paneID = sender.ID
			if wsID <= 0 && !inbox.IsPaneAddress(req.To) && req.Target == "" && senderWS != nil {
				wsID = senderWS.ID
				wsTitle = senderWS.DisplayTitle()
			}
			name := inboxPaneName(sender)
			if name != "" {
				if req.From != "" && inbox.NormalizeRecipient(req.From) != name {
					m.mu.RUnlock()
					return daemon.MuxInboxResponse{}, invalidControl("sender does not match pane identity")
				}
				req.From = name
			} else if req.From == "" {
				req.From = sender.UID
			}
		}
		if req.To == "" && req.Target != "" {
			ws, p, e := m.resolveTargetLocked(req.Target)
			if e != nil || p == nil || (wsID > 0 && wsID != ws.ID) {
				m.mu.RUnlock()
				return daemon.MuxInboxResponse{}, invalidControl("invalid or conflicting inbox target")
			}
			wsID = ws.ID
			wsTitle = ws.DisplayTitle()
			req.To = p.ScopeRef(ws.ID)
		} else if inbox.IsPaneAddress(req.To) {
			ws, p, e := m.resolveTargetLocked(inbox.NormalizeRecipient(req.To))
			if e != nil || p == nil || (wsID > 0 && wsID != ws.ID) {
				m.mu.RUnlock()
				return daemon.MuxInboxResponse{}, invalidControl("invalid or conflicting inbox target")
			}
			wsID = ws.ID
			wsTitle = ws.DisplayTitle()
		} else if req.SenderPane == "" && strings.TrimSpace(req.Target) != "" {
			if ws, p, err := m.resolveTargetLocked(req.Target); err == nil && ws != nil {
				if wsID <= 0 {
					wsID = ws.ID
					wsTitle = ws.DisplayTitle()
					if p != nil {
						paneID = p.ID
					}
				} else if ws.ID == wsID {
					wsTitle = ws.DisplayTitle()
					if p != nil {
						paneID = p.ID
					}
				}
			}
		}
		if wsID == 0 {
			if ws := m.activeWorkspaceLocked(); ws != nil {
				wsID = ws.ID
				wsTitle = ws.DisplayTitle()
				if paneID == 0 {
					if p := ws.ActivePane(); p != nil {
						paneID = p.ID
					}
				}
			}
		} else if wsTitle == "" {
			if ws := m.workspaceByIDLocked(wsID); ws != nil {
				wsTitle = ws.DisplayTitle()
			}
		}
		m.mu.RUnlock()

		from := strings.TrimSpace(req.From)
		if from == "" {
			from = "external"
		}
		kind, kerr := inbox.ValidateKind(req.Kind)
		if kerr != nil {
			return daemon.MuxInboxResponse{}, invalidControl(kerr.Error())
		}
		saved, err := m.postInboxErr(inbox.Message{
			WorkspaceID:    wsID,
			Workspace:      wsTitle,
			PaneID:         paneID,
			ReplyTo:        req.ReplyTo,
			ReplyToCode:    strings.TrimSpace(req.ReplyToRef),
			Supersedes:     req.Supersedes,
			SupersedesCode: strings.TrimSpace(req.SupersedesRef),
			From:           from,
			To:             req.To,
			Kind:           kind,
			Event:          req.Event,
			Title:          title,
			Body:           body,
			FilePath:       req.FilePath,
		})
		if err != nil {
			return daemon.MuxInboxResponse{}, inboxControlErr(err)
		}
		return daemon.MuxInboxResponse{
			OK:       true,
			Path:     m.InboxPath(),
			Message:  &saved,
			Affected: 1,
			Warning:  m.inboxDeliveryWarning(saved),
		}, nil

	case "ack", "unack":
		reader := strings.TrimSpace(req.Reader)
		inferredFromPane := false
		unnamedPane := false
		var senderPaneUID, senderPaneRef string
		if strings.TrimSpace(req.SenderPane) != "" {
			m.mu.RLock()
			if senderWS, sender, e := m.resolveTargetLocked(req.SenderPane); e == nil && sender != nil {
				uid := sender.UID
				ref := ""
				if senderWS != nil {
					ref = sender.ScopeRef(senderWS.ID)
				}
				named := inboxPaneRecipientName(sender)
				if reader == "" {
					inferredFromPane = true
					senderPaneUID = uid
					senderPaneRef = ref
					if named != "" {
						reader = named
					} else {
						unnamedPane = true
						reader = inboxPaneName(sender)
						if reader == "" {
							reader = senderPaneUID
						}
					}
				} else if named == "" {
					// Inside an unnamed pane running a harness (e.g. "claude"),
					// passing `--reader claude` explicitly must also ack the
					// pane-addressed mail that B6 exposed to `--to claude`.
					rn := inbox.NormalizeRecipient(reader)
					if rn != "" && (rn == inboxPaneName(sender) || (ref != "" && rn == inbox.NormalizeRecipient(ref))) {
						unnamedPane = true
						senderPaneUID = uid
						senderPaneRef = ref
					}
				}
			}
			m.mu.RUnlock()
		}
		if !inbox.ValidIdentity(reader) {
			return daemon.MuxInboxResponse{}, invalidControl("ack/unack requires a valid reader")
		}
		ids := append([]uint64(nil), req.IDs...)
		if len(req.MessageRefs) > 0 {
			resolved, rerr := m.ResolveInboxIDs(req.MessageRefs)
			if rerr != nil {
				return daemon.MuxInboxResponse{}, inboxControlErr(rerr)
			}
			ids = append(ids, resolved...)
		}
		upToID := req.UpToID
		if upToID == 0 && strings.TrimSpace(req.UpToRef) != "" {
			rid, rerr := m.ResolveInboxID(req.UpToRef)
			if rerr != nil {
				return daemon.MuxInboxResponse{}, inboxControlErr(rerr)
			}
			upToID = rid
		}
		if len(ids) == 0 && upToID == 0 && strings.TrimSpace(req.MessageRef) != "" {
			rid, rerr := m.ResolveInboxID(req.MessageRef)
			if rerr != nil {
				return daemon.MuxInboxResponse{}, inboxControlErr(rerr)
			}
			ids = []uint64{rid}
		}
		if len(ids) == 0 && upToID == 0 && req.MessageID > 0 {
			ids = []uint64{req.MessageID}
		}
		if req.WorkspaceID < 0 || (req.AllMessages && (len(ids) > 0 || upToID > 0)) || (len(ids) > 0 && upToID > 0) {
			return daemon.MuxInboxResponse{}, invalidControl("invalid inbox read scope")
		}
		if len(ids) == 0 && upToID == 0 && !req.AllMessages {
			return daemon.MuxInboxResponse{}, invalidControl("specify IDs, --up-to or --all")
		}
		requireKnown := !inferredFromPane
		// IDs whose read state actually changed, split by the key they are
		// tracked under, so inbox.acked never reports mail that was not acked.
		var paneChanged, readerChanged []uint64
		var n int
		var err error
		if unnamedPane && senderPaneUID != "" && !strings.EqualFold(reader, senderPaneUID) {
			// For unnamed panes running a detected/hooked harness (e.g. "claude" / "pi"),
			// pane-addressed messages keep RecipientName="" and track read state under
			// the pane UID, while harness/broadcast messages track under reader.
			var paneIDs, otherIDs []uint64
			if len(ids) > 0 {
				for _, id := range ids {
					if msg, ok := m.GetInbox(id); ok && msg.RecipientName == "" && inbox.IsPaneAddress(msg.To) &&
						(msg.IsDirectTo(senderPaneUID) || (senderPaneRef != "" && msg.IsDirectTo(senderPaneRef))) {
						paneIDs = append(paneIDs, id)
					} else {
						otherIDs = append(otherIDs, id)
					}
				}
				if len(paneIDs) > 0 {
					var pn int
					pn, err = m.inbox.SetRead(inbox.ReadChange{Changed: &paneChanged, Reader: senderPaneUID, IDs: paneIDs, WorkspaceID: req.WorkspaceID, Unread: action == "unack", RequireKnown: false})
					n += pn
					if len(otherIDs) == 0 {
						reader = senderPaneUID
					}
				}
				if err == nil && len(otherIDs) > 0 {
					var on int
					on, err = m.inbox.SetRead(inbox.ReadChange{Changed: &readerChanged, Reader: reader, IDs: otherIDs, WorkspaceID: req.WorkspaceID, Unread: action == "unack", RequireKnown: false})
					n += on
				}
			} else {
				// Bulk --all / --up-to: mark this pane's own pane-addressed messages under
				// senderPaneUID AND harness/broadcast messages under reader.
				paneAliases := []string{senderPaneUID}
				if senderPaneRef != "" {
					paneAliases = append(paneAliases, senderPaneRef)
				}
				for _, msg := range m.ListInbox(inbox.Filter{WorkspaceID: req.WorkspaceID, DirectToAny: paneAliases, IncludeSuperseded: true}) {
					if upToID > 0 && msg.ID > upToID {
						continue
					}
					if msg.RecipientName == "" && inbox.IsPaneAddress(msg.To) {
						paneIDs = append(paneIDs, msg.ID)
					}
				}
				if len(paneIDs) > 0 {
					var pn int
					pn, err = m.inbox.SetRead(inbox.ReadChange{Changed: &paneChanged, Reader: senderPaneUID, IDs: paneIDs, WorkspaceID: req.WorkspaceID, Unread: action == "unack", RequireKnown: false})
					n += pn
				}
				if err == nil {
					var on int
					on, err = m.inbox.SetRead(inbox.ReadChange{Changed: &readerChanged, Reader: reader, UpTo: upToID, WorkspaceID: req.WorkspaceID, Unread: action == "unack", RequireKnown: false})
					n += on
				}
			}
		} else {
			n, err = m.inbox.SetRead(inbox.ReadChange{Changed: &readerChanged, Reader: reader, UpTo: upToID, IDs: ids, WorkspaceID: req.WorkspaceID, Unread: action == "unack", RequireKnown: requireKnown})
		}
		if n > 0 {
			m.emitChange()
		}
		if err != nil {
			return daemon.MuxInboxResponse{}, inboxControlErr(err)
		}
		if action == "ack" {
			m.publishAckEvents(senderPaneUID, paneChanged)
			m.publishAckEvents(reader, readerChanged)
		}
		unreadRem := m.UnreadInboxCount(reader, req.WorkspaceID)
		if unnamedPane && senderPaneUID != "" && !strings.EqualFold(reader, senderPaneUID) {
			paneAliases := []string{senderPaneUID}
			if senderPaneRef != "" {
				paneAliases = append(paneAliases, senderPaneRef)
			}
			for _, msg := range m.ListInbox(inbox.Filter{WorkspaceID: req.WorkspaceID, DirectToAny: paneAliases, UnreadFor: senderPaneUID}) {
				if msg.RecipientName == "" && inbox.IsPaneAddress(msg.To) {
					unreadRem++
				}
			}
		}
		return daemon.MuxInboxResponse{
			OK:       true,
			Path:     m.InboxPath(),
			Identity: reader,
			Affected: n,
			Unread:   unreadRem,
		}, nil

	case "delete":
		if req.SkipInvalid {
			n, skipped, err := m.inbox.DeleteAvailable(req.MessageRefs)
			if err != nil {
				return daemon.MuxInboxResponse{}, inboxControlErr(err)
			}
			if n > 0 {
				m.emitChange()
			}
			return daemon.MuxInboxResponse{OK: true, Path: m.InboxPath(), Affected: n, Skipped: skipped}, nil
		}
		ids := append([]uint64(nil), req.IDs...)
		if len(req.MessageRefs) > 0 {
			resolved, rerr := m.ResolveInboxIDs(req.MessageRefs)
			if rerr != nil {
				return daemon.MuxInboxResponse{}, inboxControlErr(rerr)
			}
			ids = append(ids, resolved...)
		}
		if len(ids) == 0 && strings.TrimSpace(req.MessageRef) != "" {
			rid, rerr := m.ResolveInboxID(req.MessageRef)
			if rerr != nil {
				return daemon.MuxInboxResponse{}, inboxControlErr(rerr)
			}
			ids = []uint64{rid}
		}
		if len(ids) == 0 && req.MessageID > 0 {
			ids = []uint64{req.MessageID}
		}
		if len(ids) == 0 {
			return daemon.MuxInboxResponse{}, invalidControl("inbox delete requires at least one message id")
		}
		n, err := m.deleteInboxErr(ids)
		if err != nil {
			return daemon.MuxInboxResponse{}, inboxControlErr(err)
		}
		return daemon.MuxInboxResponse{
			OK:       true,
			Path:     m.InboxPath(),
			Affected: n,
		}, nil

	case "clear":
		if req.AllWorkspaces {
			n, err := m.clearInboxErr(0)
			if err != nil {
				return daemon.MuxInboxResponse{}, err
			}
			return daemon.MuxInboxResponse{
				OK:       true,
				Path:     m.InboxPath(),
				Affected: n,
			}, nil
		}
		wsID := req.WorkspaceID
		if wsID <= 0 && strings.TrimSpace(req.Target) != "" {
			m.mu.RLock()
			ws, _, err := m.resolveTargetLocked(req.Target)
			m.mu.RUnlock()
			if err != nil {
				return daemon.MuxInboxResponse{}, err
			}
			if ws != nil {
				wsID = ws.ID
			}
		}
		if wsID <= 0 {
			m.mu.RLock()
			if ws := m.activeWorkspaceLocked(); ws != nil {
				wsID = ws.ID
			}
			m.mu.RUnlock()
		}
		if wsID <= 0 {
			return daemon.MuxInboxResponse{}, invalidControl("cannot determine workspace to clear; specify --workspace or pass --all")
		}
		n, err := m.clearInboxErr(wsID)
		if err != nil {
			return daemon.MuxInboxResponse{}, err
		}
		return daemon.MuxInboxResponse{
			OK:       true,
			Path:     m.InboxPath(),
			Affected: n,
		}, nil

	default:
		return daemon.MuxInboxResponse{}, invalidControl(fmt.Sprintf("unknown inbox action %q (expected list|get|send|ack|unack|delete|clear|path)", req.Action))
	}
}

// unreadForFilter counts unread messages for reader using the exact recipient,
// direct, sender, kind, workspace and cursor scope of f (ignoring Limit), so the
// `unread` field of a list response always agrees with `inbox count`.
func (m *WorkspaceManager) unreadForFilter(f inbox.Filter, reader string) int {
	if m == nil || m.inbox == nil {
		return 0
	}
	f.Limit = 0
	f.UnreadFor = reader
	f.IncludeSuperseded = false // superseded mail is never unread (matches count)
	// A named reader only has unread mail it can see (its own + broadcasts),
	// even when the listing itself is not recipient-scoped.
	if f.To == "" && f.DirectTo == "" && inbox.NormalizeRecipient(reader) != "human" {
		f.To = reader
	}
	_, total, _ := m.inbox.ListWithMeta(f)
	return total
}

// noteInboxPanes records pane addresses (UID / scoped ref) that belong to this
// process, so a later close can expire their mail. Addresses never seen here
// (panes of another Dodo process sharing the JSONL) are never expired.
func (m *WorkspaceManager) noteInboxPanes(addrs ...string) {
	if m == nil {
		return
	}
	m.inboxPanesMu.Lock()
	defer m.inboxPanesMu.Unlock()
	if m.inboxOwnedPanes == nil {
		m.inboxOwnedPanes = map[string]bool{}
	}
	for _, a := range addrs {
		if a = inbox.NormalizeRecipient(a); a != "" && inbox.IsPaneAddress(a) {
			m.inboxOwnedPanes[a] = true
		}
	}
}

// livePaneAddrsLocked returns UIDs and scoped refs of all panes. Caller holds m.mu.
func (m *WorkspaceManager) livePaneAddrsLocked() map[string]bool {
	live := map[string]bool{}
	for _, ws := range m.workspaces {
		for _, p := range ws.Panes {
			if p == nil {
				continue
			}
			if uid := inbox.NormalizeRecipient(p.UID); uid != "" {
				live[uid] = true
			}
			if ref := inbox.NormalizeRecipient(p.ScopeRef(ws.ID)); ref != "" {
				live[ref] = true
			}
		}
	}
	return live
}

// sweepDeadPaneInbox expires mail addressed to panes this process owned and
// that no longer exist, so it stops showing up as unread forever. It runs only
// after close events (never on read paths). Ownership is learned when this
// process addresses, hooks or observes a pane, so mail to panes of another
// Dodo process sharing the same JSONL is never expired here, and nothing is
// expired at startup before any pane has been observed.
func (m *WorkspaceManager) sweepDeadPaneInbox() int {
	if m == nil || m.inbox == nil {
		return 0
	}
	m.mu.RLock()
	live := m.livePaneAddrsLocked()
	m.mu.RUnlock()
	m.inboxPanesMu.Lock()
	var dead []string
	for addr := range m.inboxOwnedPanes {
		if !live[addr] {
			dead = append(dead, addr)
			delete(m.inboxOwnedPanes, addr)
		}
	}
	m.inboxPanesMu.Unlock()
	if len(dead) == 0 {
		return 0
	}
	n, err := m.inbox.ExpireRecipient(dead, "recipient pane closed")
	if err != nil {
		return 0
	}
	if n > 0 {
		m.emitChange()
	}
	return n
}

// agentSupportsInboxInjection reports whether agentName's Dodo hook/extension
// consumes `additionalContext` at turn start (including Pi's managed JS
// extension, which invokes `dodo hook emit --agent pi --json`).
func agentSupportsInboxInjection(agentName string) bool {
	if supportsHookContextInjection(agentName) {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(agentName), "pi")
}

// inboxDeliveryWarning explains when a stored message is unlikely to reach its
// recipient automatically: Dodo only injects mail at turn start through agent
// hooks, so a recipient without hooks must poll `dodo inbox unread` itself.
func (m *WorkspaceManager) inboxDeliveryWarning(msg inbox.Message) string {
	if m == nil || msg.IsBroadcast() {
		return ""
	}
	to := inbox.NormalizeRecipient(msg.To)
	if to == "human" || to == "cli" || to == "external" {
		return ""
	}
	type candidate struct {
		paneID   int
		kind     PaneKind
		extAgent string
	}
	checkCandidate := func(c candidate) (bool, string) {
		if c.kind == PaneAgent {
			return true, ""
		}
		if c.extAgent == "" {
			return false, "no agent hook has reported from this pane"
		}
		if m.paneExternalAgentStale(c.paneID, c.extAgent) {
			return false, fmt.Sprintf("agent %q hook state is stale (no longer running in this pane)", c.extAgent)
		}
		if !agentSupportsInboxInjection(c.extAgent) {
			return false, fmt.Sprintf("agent %q does not support hook context injection", c.extAgent)
		}
		return true, ""
	}
	const poll = "; the recipient must run `dodo inbox unread` to see it"
	if inbox.IsPaneAddress(to) {
		m.mu.RLock()
		_, p, err := m.resolveTargetLocked(to)
		if err != nil || p == nil {
			m.mu.RUnlock()
			return "recipient pane not found; message will not be delivered"
		}
		c := candidate{paneID: p.ID, kind: p.Kind}
		if ext := p.ExternalAgentStatus(); ext != nil {
			c.extAgent = strings.TrimSpace(ext.Agent)
		}
		m.mu.RUnlock()
		if ok, why := checkCandidate(c); !ok {
			return "stored but not auto-deliverable: " + why + poll
		}
		return ""
	}
	if strings.Contains(to, ":") {
		return ""
	}
	var cands []candidate
	m.mu.RLock()
	for _, ws := range m.workspaces {
		for _, p := range ws.Panes {
			if p == nil || !paneAnswersTo(p, to) {
				continue
			}
			c := candidate{paneID: p.ID, kind: p.Kind}
			if ext := p.ExternalAgentStatus(); ext != nil {
				c.extAgent = strings.TrimSpace(ext.Agent)
			}
			cands = append(cands, c)
		}
	}
	m.mu.RUnlock()
	if len(cands) == 0 {
		return fmt.Sprintf("no live pane identifies as @%s%s", to, poll)
	}
	why := ""
	for _, c := range cands {
		ok, reason := checkCandidate(c)
		if ok {
			return ""
		}
		why = reason
	}
	return "stored but not auto-deliverable: " + why + poll
}

// publishAckEvents emits one inbox.acked event per message whose read state
// recipient actually changed. Large bulk acks are aggregated per sender and
// workspace (still carrying From/To/WorkspaceID so filtered watchers match).
func (m *WorkspaceManager) publishAckEvents(recipient string, ids []uint64) {
	const maxPerAck = 50
	if recipient == "" || len(ids) == 0 {
		return
	}
	type key struct {
		from string
		ws   int
	}
	overflow := map[key]int{}
	var order []key
	for i, id := range ids {
		msg, ok := m.GetInbox(id)
		if !ok {
			continue
		}
		if i >= maxPerAck {
			k := key{msg.From, msg.WorkspaceID}
			if overflow[k] == 0 {
				order = append(order, k)
			}
			overflow[k]++
			continue
		}
		m.publishEvent(daemon.MuxEvent{
			Type:      "inbox.acked",
			InboxFrom: msg.From, InboxTo: msg.To, InboxKind: msg.Kind, InboxRecipient: recipient, InboxRef: msg.RecipientRef, InboxID: msg.DisplayID(),
			WorkspaceID: msg.WorkspaceID,
			Detail:      recipient,
			Text:        msg.Summary(),
		})
	}
	for _, k := range order {
		m.publishEvent(daemon.MuxEvent{
			Type:           "inbox.acked",
			InboxFrom:      k.from,
			InboxTo:        recipient,
			InboxKind:      "ack",
			InboxRecipient: recipient,
			WorkspaceID:    k.ws,
			Detail:         recipient,
			Text:           fmt.Sprintf("%d more message(s) acknowledged", overflow[k]),
		})
	}
}

// paneAnswersTo reports whether pane p receives turn-start injection for
// direct mail addressed to name: its instance name (pi-1), or the harness it
// runs (pi), matching the aliases used by hook injection.
func paneAnswersTo(p *Pane, name string) bool {
	if inboxPaneName(p) == name {
		return true
	}
	if ext := p.ExternalAgentStatus(); ext != nil && inbox.NormalizeRecipient(ext.Agent) == name {
		return true
	}
	if det := p.DetectedAgentStatus(); det != nil && inbox.NormalizeRecipient(det.Agent) == name {
		return true
	}
	return false
}
