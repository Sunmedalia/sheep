package tui

import (
	"fmt"
	"strings"
	"time"

	"dodo/internal/core"
	"dodo/internal/inbox"
)

// syncInboxNotice pops a bottom-bar Toast whenever a new high-signal message
// arrives in the shared inbox (e.g. from an external agent hook or peer harness).
func (a *App) syncInboxNotice() {
	if a.mgr == nil {
		return
	}
	id, msg := a.mgr.LatestInboxNotice()
	if id == 0 || id <= a.lastInboxNoticeID || msg == nil {
		return
	}
	a.lastInboxNoticeID = id
	if inbox.NormalizeRecipient(msg.From) == "human" {
		return
	}
	icon := a.inboxKindIcon(msg.Kind)
	route := msg.From
	if !msg.IsBroadcast() {
		route += a.arrowRight() + "@" + msg.To
	}
	level := ToastInfo
	switch msg.Kind {
	case "error":
		level = ToastError
	case "permission":
		level = ToastWarn
	case "done":
		level = ToastSuccess
	}
	text := fmt.Sprintf("%s [%s] %s", icon, route, msg.Summary())
	now := time.Now()
	// Avoid clobbering an interactive user-action toast set within the last 500ms,
	// while still recording every inbox alert in toast history.
	if a.toast != "" && !a.toastAt.IsZero() && now.Sub(a.toastAt) < 500*time.Millisecond {
		a.recordToastHistory(level, text, now)
		return
	}
	a.ToastWithLevel(level, text, 5*time.Second)
}

func (a *App) inboxKindIcon(kind string) string {
	switch kind {
	case "permission":
		if a.ascii {
			return "!"
		}
		return "⚠"
	case "error":
		if a.ascii {
			return "x"
		}
		return "✕"
	case "done":
		if a.ascii {
			return "ok"
		}
		return "✓"
	default:
		if a.ascii {
			return "M"
		}
		return "✉"
	}
}

func (a *App) openSendInboxModal() {
	a.openModal(&Modal{
		Title:       "Send to Agent Inbox",
		Placeholder: "@codex review auth.go  (or plain text to broadcast to all harnesses)…",
		Hint:        "Prefix @agent for direct delivery · Enter sends · Esc cancels",
		OnSubmit: func(raw string) {
			a.postHumanInboxText(raw)
		},
	})
}

func parseHumanInboxInput(raw string) (to, body, errMsg string) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return "", "", "Message cannot be empty"
	}
	if strings.HasPrefix(text, "@") {
		sp := strings.IndexAny(text, " \t")
		if sp < 0 {
			recip := strings.TrimSpace(strings.TrimPrefix(text, "@"))
			if recip == "" {
				return "", "", "Enter @agent followed by a message"
			}
			return "", "", fmt.Sprintf("Enter a message after @%s", recip)
		}
		recip := strings.TrimSpace(strings.TrimPrefix(text[:sp], "@"))
		rest := strings.TrimSpace(text[sp+1:])
		if recip == "" {
			return "", "", "Enter @agent followed by a message"
		}
		if rest == "" {
			return "", "", fmt.Sprintf("Enter a message after @%s", recip)
		}
		return recip, rest, ""
	}
	return "*", text, ""
}

func (a *App) postHumanInboxText(raw string) bool {
	to, body, errMsg := parseHumanInboxInput(raw)
	if errMsg != "" {
		a.Toast(errMsg)
		return false
	}
	return a.postHumanInboxMessage(to, body)
}

func (a *App) postHumanInboxMessage(to, body string) bool {
	return a.postHumanInboxMessageWithReply(to, body, 0)
}

func (a *App) postHumanInboxMessageWithReply(to, body string, replyTo uint64) bool {
	body = strings.TrimSpace(body)
	if body == "" || a.mgr == nil {
		if body == "" {
			a.Toast("Message cannot be empty")
		}
		return false
	}
	to = strings.TrimSpace(to)
	if to == "" {
		to = "*"
	}
	wsID, wsTitle, paneID := 0, "", 0
	if vs := a.currentView(); vs.WS != nil {
		wsID = vs.WSID
		wsTitle = vs.WS.DisplayTitle()
		if p := vs.ActivePane; p != nil && p.Kind != core.PaneInbox {
			paneID = p.ID
		}
	}
	if replyTo > 0 {
		if _, ok := a.mgr.GetInbox(replyTo); !ok {
			replyTo = 0
		}
	}
	saved := a.mgr.PostInbox(inbox.Message{
		WorkspaceID: wsID,
		Workspace:   wsTitle,
		PaneID:      paneID,
		ReplyTo:     replyTo,
		From:        "human",
		To:          to,
		Kind:        "message",
		Title:       body,
		Body:        body,
	})
	if saved.ID == 0 {
		a.Toast("Failed to send inbox message")
		return false
	}
	dest := "all harnesses"
	if !saved.IsBroadcast() {
		dest = "@" + saved.To
	}
	a.Toast(fmt.Sprintf("Sent inbox %s to %s", saved.DisplayID(), dest))
	return true
}
