package tui

import (
	"fmt"
	"strconv"
	"strings"

	"dodo/internal/core"
	"dodo/internal/group"
)

const groupTimelinePageSize = 120

// loadGroupHistoryWindow loads messages from historyFromSeq (or the latest
// groupTimelinePageSize messages when historyFromSeq <= 0) through the latest
// message in ascending group_seq order. If historyFromSeq points beyond the
// current messages (for example after an external /clear reset group_seq to 1),
// it falls back to the latest page.
func loadGroupHistoryWindow(store *group.Store, groupID string, historyFromSeq int64) ([]group.Message, bool, error) {
	if historyFromSeq <= 0 {
		return store.ListMessagesBefore(groupID, 0, groupTimelinePageSize)
	}
	msgs, hasMore, err := store.ListMessagesFrom(groupID, historyFromSeq, 0)
	if err != nil {
		return nil, false, err
	}
	if len(msgs) == 0 {
		return store.ListMessagesBefore(groupID, 0, groupTimelinePageSize)
	}
	return msgs, hasMore, nil
}

func (a *App) loadEarlierGroupMessages(v *groupPaneView) {
	if a.mgr == nil || v == nil || v.roundRef != "" || !v.hasMoreHistory || v.lastEarliestSeq <= 1 {
		return
	}
	eng, err := a.mgr.GroupEngine()
	if err != nil {
		a.Toast("Group error: " + err.Error())
		return
	}
	prev, more, err := eng.Store().ListMessagesBefore(v.groupID, v.lastEarliestSeq, groupTimelinePageSize)
	if err != nil {
		a.Toast("Load earlier failed: " + err.Error())
		return
	}
	if len(prev) == 0 {
		v.hasMoreHistory = false
		return
	}
	if v.anchorCode == "" && v.lastFirstCode != "" {
		v.anchorCode = v.lastFirstCode
		v.anchorOffset = 0
	}
	v.historyFromSeq = prev[0].GroupSeq
	v.lastEarliestSeq = prev[0].GroupSeq
	v.hasMoreHistory = more
	v.forceAnchor = v.anchorCode != ""
	a.Toast(fmt.Sprintf("Loaded %d earlier message(s)", len(prev)))
}

func (a *App) focusGroupRound(v *groupPaneView, roundRef string, focusInput bool) {
	a.focusGroupMessage(v, roundRef, "", focusInput)
}

func (a *App) focusGroupMessage(v *groupPaneView, roundRef, targetCode string, focusInput bool) {
	if a.mgr == nil || v == nil || strings.TrimSpace(v.groupID) == "" {
		return
	}
	eng, err := a.mgr.GroupEngine()
	if err != nil {
		a.Toast("Group error: " + err.Error())
		return
	}
	r, err := eng.Store().Round(v.groupID, roundRef)
	if err != nil {
		a.Toast(err.Error())
		return
	}
	v.roundRef = r.Messages[0].Code
	v.scrollLines = 0
	if targetCode != "" {
		v.anchorCode = targetCode
		v.anchorOffset = 0
		v.forceAnchor = true
	} else {
		v.anchorCode = ""
		v.forceAnchor = false
	}
	if focusInput {
		// Round accepts any message code. Reply to the selected answer,
		// keeping any draft intact and routing by explicit mention.
		for _, msg := range r.Messages {
			if targetCode != "" && msg.Code == targetCode {
				v.roundRef = msg.Code
				if msg.SenderType == group.SenderAgent && len(v.input) == 0 {
					v.input = []rune("@" + msg.SenderAlias + " ")
					v.cursor = len(v.input)
				}
				break
			}
		}
		v.railFilterFocus = false
		a.focus = FocusGroupInput
		a.syncTerminalFocus()
		a.Toast(fmt.Sprintf("Replying to Round #%d · /round all to return", r.Root))
		return
	}
	a.Toast(fmt.Sprintf("Focused Round #%d · /round all to return", r.Root))
}

func (a *App) openGroupMessageMenu(v *groupPaneView, anchor core.Rect, m group.Message) {
	if v == nil {
		return
	}
	roundNum := m.RoundSeq
	if roundNum <= 0 {
		roundNum = m.GroupSeq
	}
	roundRef := strconv.FormatInt(roundNum, 10)
	anchorCopy := anchor
	items := []ModalItem{
		{
			Label:  fmt.Sprintf("Focus round #%d", roundNum),
			Detail: "Show only messages in this discussion",
			Action: func() {
				a.focusGroupRound(v, roundRef, false)
			},
		},
		{
			Label:  fmt.Sprintf("Reply to #%d", m.GroupSeq),
			Detail: fmt.Sprintf("Focus round #%d and switch to composer", roundNum),
			Action: func() {
				a.focusGroupMessage(v, m.Code, m.Code, true)
			},
		},
		{
			Label:  "Copy message",
			Detail: "Copy original Markdown",
			Action: func() {
				if m.Body == "" {
					a.Toast("Message is empty")
					return
				}
				a.copyToClipboard(m.Body, fmt.Sprintf("message #%d", m.GroupSeq))
			},
		},
	}
	a.openModal(&Modal{
		Title:       fmt.Sprintf("Message #%d · @%s", m.GroupSeq, m.SenderAlias),
		Dropdown:    true,
		Anchor:      &anchorCopy,
		Items:       items,
		mouseSelect: true,
	})
}

func (a *App) openGroupSearchModal(v *groupPaneView, initialQuery string) {
	if a.mgr == nil || v == nil || strings.TrimSpace(v.groupID) == "" {
		return
	}
	groupID := v.groupID
	eng, err := a.mgr.GroupEngine()
	if err != nil {
		a.Toast("Group error: " + err.Error())
		return
	}
	gName := groupID
	if g, gerr := eng.Store().GetGroup(groupID); gerr == nil {
		gName = "#" + g.Name
	}

	m := &Modal{
		mouseSelect: true,
		Title:       "Search · " + gName,
		Wide:        true,
		Input:       strings.TrimSpace(initialQuery),
		Placeholder: "Search messages by text, @alias, or gmsg_...",
		Hint:        "Enter focus round   Esc cancel",
	}

	buildItems := func(q string) {
		q = strings.TrimSpace(q)
		var msgs []group.Message
		var qerr error
		if q == "" {
			recent, _, err := eng.Store().ListMessagesBefore(groupID, 0, 30)
			qerr = err
			// Reverse to newest-first to match search order.
			for i, j := 0, len(recent)-1; i < j; i, j = i+1, j-1 {
				recent[i], recent[j] = recent[j], recent[i]
			}
			msgs = recent
		} else {
			msgs, qerr = eng.Store().SearchMessages(groupID, q, 50)
		}
		if qerr != nil {
			m.Items = nil
			m.BodyLines = []string{"Search error: " + qerr.Error()}
			m.Selected = 0
			return
		}
		items := make([]ModalItem, 0, len(msgs))
		for _, msg := range msgs {
			msgCopy := msg
			ts := msg.CreatedAt.Local().Format("01-02 15:04")
			snippet := strings.Join(strings.Fields(msg.Body), " ")
			if rs := []rune(snippet); len(rs) > 96 {
				snippet = string(rs[:95]) + "…"
			}
			roundNum := msg.RoundSeq
			if roundNum <= 0 {
				roundNum = msg.GroupSeq
			}
			roundRef := strconv.FormatInt(roundNum, 10)
			badge := "@" + msg.SenderAlias
			switch msg.SenderType {
			case group.SenderHuman:
				badge = "human"
			case group.SenderSystem:
				badge = "system"
			}
			items = append(items, ModalItem{
				Label:  fmt.Sprintf("#%d · %s", msg.GroupSeq, snippet),
				Detail: fmt.Sprintf("Round #%d%s%s%s%s", roundNum, a.dotSep(), ts, a.dotSep(), msg.Code),
				Badge:  badge,
				Value:  msg.Code,
				Action: func() {
					a.focusGroupMessage(v, roundRef, msgCopy.Code, false)
				},
				OnRightClick: func(anchor core.Rect) {
					a.openGroupMessageMenu(v, anchor, msgCopy)
				},
			})
		}
		m.Items = items
		m.Selected = 0
		if len(items) == 0 {
			if q == "" {
				m.BodyLines = []string{"No messages in this group yet."}
			} else {
				m.BodyLines = []string{fmt.Sprintf("No messages matching %q.", q)}
			}
		} else {
			m.BodyLines = nil
		}
	}

	m.OnInputChange = func(input string) {
		buildItems(input)
	}
	m.OnSubmit = func(input string) {
		if strings.TrimSpace(input) != "" {
			a.Toast(fmt.Sprintf("No messages matching %q", strings.TrimSpace(input)))
		}
	}

	buildItems(m.Input)
	a.openModal(m)
}
