package tui

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"dodo/internal/core"
	"dodo/internal/inbox"
	"github.com/gdamore/tcell/v3"
)

type inboxPaneView struct {
	selected       int
	selectedID     uint64 // stable message ID so new incoming messages never shift selection
	scroll         int    // index of first visible message in the filtered list
	detailID       uint64
	detailScroll   int
	filterKind     string // "" | "unread" | "permission" | "error" | "done" | "message"
	search         string
	searchInput    TextInput
	searching      bool
	composing      bool
	composeTo      string
	composeReplyTo uint64
	composePrompt  string
	composeInput   string
	composeEditor  TextInput
	returnTabID    int
	listRect       core.Rect
	detailRect     core.Rect
}

func (v *inboxPaneView) syncSelection(filtered []inbox.Message) {
	if len(filtered) == 0 {
		v.selected = 0
		v.selectedID = 0
		return
	}
	if v.selectedID != 0 {
		for i, m := range filtered {
			if m.ID == v.selectedID {
				v.selected = i
				return
			}
		}
	}
	if v.selected < 0 {
		v.selected = 0
	}
	if v.selected >= len(filtered) {
		v.selected = len(filtered) - 1
	}
	v.selectedID = filtered[v.selected].ID
}

func (v *inboxPaneView) setSelectedIndex(filtered []inbox.Message, idx int) {
	if len(filtered) == 0 {
		v.selected = 0
		v.selectedID = 0
		return
	}
	idx = max(0, min(len(filtered)-1, idx))
	v.selected = idx
	v.selectedID = filtered[idx].ID
}

var inboxFilterKinds = []struct {
	key   string
	label string
}{
	{"", "All"},
	{"unread", "Unread"},
	{"permission", "Perm"},
	{"error", "Err"},
	{"done", "Done"},
	{"message", "Msg"},
}

// openInboxPane opens or focuses the Agent Inbox as its own workspace tab
// (or focuses an existing Inbox pane in the current workspace), remembering
// the previous tab so Esc returns cleanly.
func (a *App) openInboxPane() {
	if a.mgr == nil {
		return
	}
	wsID, tabID := a.viewScope()
	p, targetTabID, prevTabID, _ := a.mgr.FocusOrOpenTabWithKindIn(wsID, tabID, core.PaneInbox, !a.viewOverride)
	if a.viewOverride && targetTabID > 0 {
		a.viewTabID = targetTabID
	}
	if p != nil {
		v := a.inboxView(p.ID)
		if prevTabID != 0 {
			v.returnTabID = prevTabID
		}
	}
	a.SyncFocusWithActivePane()
}

func (a *App) closeInboxPane(p *core.Pane, v *inboxPaneView) {
	if p == nil || a.mgr == nil {
		return
	}
	vs := a.currentView()
	if len(vs.LeafIDs) > 1 {
		a.closePane(p.ID)
		return
	}
	wsID, tabID := vs.WSID, vs.TabID
	if a.mgr.CanCloseWorkspaceTab(wsID, tabID) {
		returnTabID := 0
		if v != nil {
			returnTabID = v.returnTabID
		}
		a.closeWorkspaceTabThen(wsID, tabID, func() {
			if returnTabID != 0 && returnTabID != tabID {
				a.switchWorkspaceTab(wsID, returnTabID)
			}
		})
	}
}

func (a *App) inboxAllNewestFirst() []inbox.Message {
	if a.mgr == nil {
		return nil
	}
	raw := a.mgr.ListInbox(inbox.Filter{Limit: inbox.DefaultMaxMessages})
	n := len(raw)
	out := make([]inbox.Message, n)
	for i := 0; i < n; i++ {
		out[i] = raw[n-1-i]
	}
	return out
}

func filterInboxMessages(newestFirst []inbox.Message, filterKind, search string) []inbox.Message {
	q := strings.ToLower(strings.TrimSpace(search))
	out := make([]inbox.Message, 0, len(newestFirst))
	for _, m := range newestFirst {
		switch filterKind {
		case "":
		case "unread":
			if m.IsReadBy("human") {
				continue
			}
		default:
			if m.Kind != filterKind {
				continue
			}
		}
		if q != "" {
			if !inboxMatchesQuery(m, q) {
				continue
			}
		}
		out = append(out, m)
	}
	return out
}

func inboxMatchesQuery(m inbox.Message, lowQ string) bool {
	if strings.Contains(strings.ToLower(m.Title), lowQ) ||
		strings.Contains(strings.ToLower(m.Body), lowQ) ||
		strings.Contains(strings.ToLower(m.From), lowQ) ||
		strings.Contains(strings.ToLower(m.To), lowQ) ||
		strings.Contains(strings.ToLower(m.Kind), lowQ) ||
		strings.Contains(strings.ToLower(m.Event), lowQ) ||
		strings.Contains(strings.ToLower(m.PaneRef), lowQ) ||
		strings.Contains(strings.ToLower(m.PaneTag), lowQ) ||
		strings.Contains(strings.ToLower(m.Workspace), lowQ) ||
		strings.Contains(strings.ToLower(m.FilePath), lowQ) ||
		strings.Contains(strings.ToLower(m.DisplayID()), lowQ) ||
		strings.Contains(strings.ToLower(m.ReplyDisplayID()), lowQ) ||
		strings.Contains(strings.ToLower(m.SupersedesDisplayID()), lowQ) ||
		strings.Contains(strings.ToLower(m.SupersededByDisplayID()), lowQ) {
		return true
	}
	return strings.Contains(fmt.Sprintf("#%d", m.ID), lowQ)
}

func findInboxMessageByID(msgs []inbox.Message, id uint64) (inbox.Message, bool) {
	for _, m := range msgs {
		if m.ID == id {
			return m, true
		}
	}
	return inbox.Message{}, false
}

func (a *App) inboxKindColor(kind string) tcell.Color {
	switch kind {
	case "permission":
		return a.palette.Warning
	case "error":
		return a.palette.Danger
	case "done":
		return a.palette.Success
	case "message":
		return a.palette.Info
	default:
		return a.palette.Accent
	}
}

func formatInboxTime(ts time.Time) string {
	if ts.IsZero() {
		return ""
	}
	loc := ts.Local()
	now := time.Now()
	if loc.Year() == now.Year() && loc.YearDay() == now.YearDay() {
		return loc.Format("15:04:05")
	}
	return loc.Format("01-02 15:04")
}

func inboxRouteLabel(m inbox.Message) string {
	from := strings.TrimSpace(m.From)
	if from == "" {
		from = "agent"
	}
	if m.IsBroadcast() {
		return from
	}
	return from + "→@" + m.To
}

func (a *App) inboxRouteDisplay(m inbox.Message) string {
	from := strings.TrimSpace(m.From)
	if from == "" {
		from = "agent"
	}
	if m.IsBroadcast() {
		return from
	}
	return from + a.arrowRight() + "@" + m.To
}

func (a *App) openInboxDetail(v *inboxPaneView, msg inbox.Message) {
	if v == nil {
		return
	}
	if !msg.IsReadBy("human") && a.mgr != nil {
		a.mgr.AckInbox("human", 0, []uint64{msg.ID})
	}
	v.detailID = msg.ID
	v.detailScroll = 0
}

func (a *App) inboxPaneLabel(msg inbox.Message) string {
	if msg.PaneID > 0 && a.mgr != nil {
		if ref := a.mgr.PaneRefByID(msg.PaneID); ref != "" {
			return ref
		}
	}
	if msg.PaneRef != "" {
		return msg.PaneRef
	}
	if msg.PaneTag != "" {
		return msg.PaneTag
	}
	if msg.PaneID > 0 {
		return fmt.Sprintf("p%d", msg.PaneID)
	}
	return ""
}

func (a *App) jumpToInboxPane(msg inbox.Message) {
	if a.mgr == nil {
		return
	}
	if !msg.IsReadBy("human") {
		a.mgr.AckInbox("human", 0, []uint64{msg.ID})
	}
	if msg.PaneID <= 0 {
		a.Toast("This message is not linked to a specific pane")
		return
	}
	if a.focusNotificationPane(msg.PaneID) {
		a.Toast(fmt.Sprintf("Focused %s [%s]", a.inboxPaneLabel(msg), msg.From))
		return
	}
	a.Toast(fmt.Sprintf("Source pane %s is no longer open", a.inboxPaneLabel(msg)))
}

func (a *App) startInboxCompose(v *inboxPaneView, replyTo string) {
	a.startInboxComposeReply(v, replyTo, 0)
}

func (a *App) startInboxComposeReply(v *inboxPaneView, replyTo string, replyToID uint64) {
	if v == nil {
		return
	}
	v.searching = false
	v.composing = true
	v.composeInput = ""
	v.composeReplyTo = replyToID
	replyTo = inbox.NormalizeRecipient(replyTo)
	if replyTo != "" && replyTo != "human" {
		v.composeTo = replyTo
		if replyToID > 0 {
			parentLbl := inbox.FormatMessageID(replyToID)
			if parent, ok := a.mgr.GetInbox(replyToID); ok {
				parentLbl = parent.DisplayID()
			}
			v.composePrompt = fmt.Sprintf("Reply to @%s (%s)", replyTo, parentLbl)
		} else {
			v.composePrompt = "Reply to @" + replyTo
		}
	} else {
		v.composeTo = ""
		v.composePrompt = "Send to Agent Inbox"
	}
}

func (a *App) toggleInboxMessageRead(msg inbox.Message) {
	if a.mgr == nil || msg.ID == 0 {
		return
	}
	if msg.IsReadBy("human") {
		a.mgr.UnackInbox("human", []uint64{msg.ID})
		a.Toast("Marked " + msg.DisplayID() + " unread")
	} else {
		a.mgr.AckInbox("human", 0, []uint64{msg.ID})
		a.Toast("Marked " + msg.DisplayID() + " read")
	}
}

func (a *App) deleteInboxMessage(v *inboxPaneView, msg inbox.Message) {
	if a.mgr == nil || msg.ID == 0 {
		return
	}
	if a.mgr.DeleteInbox([]uint64{msg.ID}) > 0 {
		if v != nil && v.detailID == msg.ID {
			v.detailID = 0
			v.detailScroll = 0
		}
		if v != nil && v.selectedID == msg.ID {
			v.selectedID = 0
		}
		a.Toast("Deleted inbox message " + msg.DisplayID())
	}
}

func (a *App) confirmClearInbox() {
	if a.mgr == nil {
		return
	}
	a.openConfirmModal(
		"Clear Agent Inbox?",
		"All messages in the shared inbox will be removed",
		"Clear inbox",
		func() {
			n := a.mgr.ClearInbox(0)
			a.Toast(fmt.Sprintf("Cleared %d inbox message(s)", n))
		},
	)
}

func (a *App) copyInboxMessage(msg inbox.Message) {
	var sb strings.Builder
	fmt.Fprintf(&sb, "[%s] %s", inboxRouteLabel(msg), msg.Summary())
	if body := strings.TrimSpace(msg.Body); body != "" && body != strings.TrimSpace(msg.Title) {
		sb.WriteString("\n\n")
		sb.WriteString(body)
	}
	a.copyToClipboard(sb.String(), fmt.Sprintf("message %s", msg.DisplayID()))
}

func (a *App) drawInboxPane(ws *core.Workspace, p *core.Pane, r core.Rect, focused bool) {
	if p == nil {
		return
	}
	v := a.inboxView(p.ID)
	all := a.inboxAllNewestFirst()
	unread := 0
	for _, m := range all {
		if !m.IsReadBy("human") {
			unread++
		}
	}

	var detailMsg inbox.Message
	inDetail := false
	if v.detailID != 0 {
		if m, ok := findInboxMessageByID(all, v.detailID); ok {
			detailMsg = m
			inDetail = true
		} else {
			v.detailID = 0
			v.detailScroll = 0
		}
	}

	mark := "✉"
	sep := "›"
	if a.ascii {
		mark = "M"
		sep = ">"
	}
	title := mark + " Inbox"
	badge := "Esc close"
	if inDetail {
		title = fmt.Sprintf("%s Inbox %s %s", mark, sep, detailMsg.DisplayID())
		badge = "Esc back"
	} else if unread > 0 {
		title = fmt.Sprintf("%s Inbox (%d unread)", mark, unread)
	}
	if v.composing {
		badge = "Esc cancel"
	} else if v.searching {
		badge = "Esc clear"
	}

	inner := a.drawWorkbenchPaneFrame(r, title, badge, a.styles.Muted, focused, true, p.ID)
	if inner.W < 8 || inner.H < 4 {
		return
	}

	if inDetail {
		a.drawInboxDetailView(p, v, all, detailMsg, inner, focused)
	} else {
		a.drawInboxListView(p, v, all, unread, inner, focused)
	}
}

func (a *App) drawInboxListView(p *core.Pane, v *inboxPaneView, all []inbox.Message, unread int, inner core.Rect, focused bool) {
	v.detailRect = core.Rect{}
	g := a.glyphs()
	y := inner.Y

	// Row 0: Filter tabs (left) + Quick action pills (right).
	toolbarR := core.Rect{X: inner.X, Y: y, W: inner.W, H: 1}
	a.fill(toolbarR, a.styles.Surface)

	rx := inner.X + inner.W - 1
	drawRightAction := func(label string, st tcell.Style, fn func()) {
		w := displayWidth(label)
		if w <= 0 || rx-w < inner.X+14 {
			return
		}
		rx -= w
		a.drawPill(rx, y, label, st)
		a.registerClick(core.Rect{X: rx, Y: y, W: w, H: 1}, func() {
			a.focusPane(p.ID)
			a.SyncFocusWithActivePane()
			fn()
		})
		rx--
	}
	if len(all) > 0 {
		clearLbl := " × Clear "
		if a.ascii {
			clearLbl = " x Clear "
		}
		drawRightAction(clearLbl, a.styles.Raised.Foreground(a.palette.Muted), a.confirmClearInbox)
	}
	if unread > 0 {
		ackLbl := " ✓ Ack All "
		if a.ascii {
			ackLbl = " ok Ack All "
		}
		drawRightAction(ackLbl, a.styles.Raised.Foreground(a.palette.Success), func() {
			n := a.mgr.AckInbox("human", 0, nil)
			a.Toast(fmt.Sprintf("Marked %d inbox message(s) read", n))
		})
	}
	drawRightAction(" + Send ", a.styles.AccentPill, func() {
		a.startInboxCompose(v, "")
	})

	fx := inner.X + 1
	for _, fk := range inboxFilterKinds {
		lbl := " " + fk.label + " "
		if fk.key == "unread" && unread > 0 {
			lbl = fmt.Sprintf(" Unread (%d) ", unread)
		}
		w := displayWidth(lbl)
		if fx+w > rx {
			break
		}
		st := a.styles.Surface.Foreground(a.palette.Muted)
		if v.filterKind == fk.key {
			st = a.styles.Selection.Bold(true)
		}
		a.drawPill(fx, y, lbl, st)
		key := fk.key
		a.registerClick(core.Rect{X: fx, Y: y, W: w, H: 1}, func() {
			a.focusPane(p.ID)
			a.SyncFocusWithActivePane()
			v.filterKind = key
			v.selected = 0
			v.selectedID = 0
			v.scroll = 0
		})
		fx += w + 1
	}
	y++

	filtered := filterInboxMessages(all, v.filterKind, v.search)

	// Optional search bar.
	if (v.searching || v.search != "") && y < inner.Y+inner.H-2 {
		searchR := core.Rect{X: inner.X, Y: y, W: inner.W, H: 1}
		a.fill(searchR, a.styles.Raised)
		prefix := " / "
		a.put(inner.X, y, 3, prefix, a.styles.Raised.Foreground(a.palette.Accent).Bold(true))
		countLbl := fmt.Sprintf(" %d match ", len(filtered))
		if len(filtered) != 1 {
			countLbl = fmt.Sprintf(" %d matches ", len(filtered))
		}
		cw := displayWidth(countLbl)
		if inner.W > cw+10 {
			a.put(inner.X+inner.W-cw, y, cw, countLbl, a.styles.Raised.Foreground(a.palette.Muted))
		} else {
			cw = 0
		}
		qW := max(1, inner.W-3-cw)
		v.searchInput.SyncFrom(v.search)
		cx := v.searchInput.Render(
			a,
			inner.X+3, y, qW,
			a.styles.Raised.Foreground(a.palette.FG),
			a.styles.Raised.Foreground(a.palette.Muted),
			"Search sender, title, body, event, workspace"+a.ellipsis(),
			false,
		)
		if focused && v.searching && a.screen != nil && a.modal == nil {
			a.screen.ShowCursor(cx, y)
		}
		y++
	}

	// Hairline divider below toolbar.
	if y < inner.Y+inner.H-2 {
		a.put(inner.X, y, inner.W, strings.Repeat(g.h, inner.W), a.styles.Border)
		y++
	}

	// Reserve bottom hint line + optional inline compose box.
	bottomY := inner.Y + inner.H - 1
	composeH := 0
	if v.composing && bottomY-y >= 5 {
		composeH = 3
	}
	listBottom := bottomY - composeH
	listH := max(0, listBottom-y)
	v.listRect = core.Rect{X: inner.X, Y: y, W: inner.W, H: listH}

	if len(filtered) == 0 {
		if listH >= 2 {
			msg := "Inbox is empty"
			sub := "Hook alerts (PermissionRequest, Stop, Error) & cross-harness messages appear here."
			if len(all) > 0 {
				msg = "No messages match the current filter"
				sub = "Press f to cycle filters or Esc to clear search."
			}
			a.put(inner.X+2, y+1, max(0, inner.W-4), fitLabel(msg, max(0, inner.W-4)), a.styles.Base.Foreground(a.palette.FG).Bold(true))
			if listH >= 3 {
				a.put(inner.X+2, y+2, max(0, inner.W-4), fitLabel(sub, max(0, inner.W-4)), a.styles.Muted)
			}
			if listH >= 5 {
				btnY := y + 4
				if len(all) > 0 {
					lbl := " Show All Messages "
					bw := a.drawPill(inner.X+2, btnY, lbl, a.styles.Raised.Foreground(a.palette.Accent).Bold(true))
					a.registerClick(core.Rect{X: inner.X + 2, Y: btnY, W: bw, H: 1}, func() {
						v.filterKind = ""
						v.search = ""
						v.searching = false
						v.selected = 0
						v.selectedID = 0
						v.scroll = 0
					})
				} else {
					lbl := " + Send a Message "
					bw := a.drawPill(inner.X+2, btnY, lbl, a.styles.AccentPill)
					a.registerClick(core.Rect{X: inner.X + 2, Y: btnY, W: bw, H: 1}, func() {
						a.startInboxCompose(v, "")
					})
				}
			}
		}
	} else {
		rowH := 2
		if listH < 4 {
			rowH = 1
		}
		visibleRows := max(1, listH/rowH)
		v.syncSelection(filtered)
		if v.selected < v.scroll {
			v.scroll = v.selected
		}
		if v.selected >= v.scroll+visibleRows {
			v.scroll = v.selected - visibleRows + 1
		}
		maxScroll := max(0, len(filtered)-visibleRows)
		if v.scroll > maxScroll {
			v.scroll = maxScroll
		}
		if v.scroll < 0 {
			v.scroll = 0
		}

		needSB := len(filtered) > visibleRows
		contentW := inner.W
		if needSB {
			contentW = max(8, inner.W-1)
		}

		curY := y
		for idx := v.scroll; idx < len(filtered) && curY+rowH <= listBottom; idx++ {
			m := filtered[idx]
			isSel := idx == v.selected
			isUnread := !m.IsReadBy("human")
			rowRect := core.Rect{X: inner.X, Y: curY, W: contentW, H: rowH}

			baseSt := a.styles.Base
			if isSel && focused {
				baseSt = a.styles.Selection
			} else if isSel {
				baseSt = a.styles.Raised
			}
			a.fill(rowRect, baseSt)

			if isSel {
				bar := "┃"
				if a.ascii {
					bar = ">"
				}
				a.put(inner.X, curY, 1, bar, baseSt.Foreground(a.palette.Accent).Bold(true))
				if rowH > 1 {
					a.put(inner.X, curY+1, 1, bar, baseSt.Foreground(a.palette.Accent))
				}
			}

			// Right side of line 1: timestamp + kind/new badge.
			kindColor := a.inboxKindColor(m.Kind)
			tsStr := formatInboxTime(m.Timestamp)
			kindTag := m.Kind
			if kindTag == "" {
				kindTag = "msg"
			}
			rightText := kindTag
			if isUnread {
				rightText = "NEW" + a.dotSep() + kindTag
			}
			if tsStr != "" {
				rightText += "  " + tsStr
			}
			rightW := displayWidth(rightText) + 1
			if rightW < contentW/2 {
				rightSt := baseSt.Foreground(a.palette.Muted)
				if isUnread {
					rightSt = baseSt.Foreground(kindColor).Bold(true)
				}
				a.put(inner.X+contentW-rightW, curY, rightW, rightText, rightSt)
			} else {
				rightW = 0
			}

			// Left side of line 1: unread dot + kind icon + [route] + summary.
			cx := inner.X + 2
			line1End := inner.X + contentW - rightW - 1
			if isUnread {
				dot := "● "
				if a.ascii {
					dot = "* "
				}
				cx += a.put(cx, curY, max(0, line1End-cx), dot, baseSt.Foreground(kindColor).Bold(true))
			} else {
				cx += 2
			}
			iconStr := a.inboxKindIcon(m.Kind) + " "
			cx += a.put(cx, curY, max(0, line1End-cx), iconStr, baseSt.Foreground(kindColor).Bold(true))

			idDisplay := m.DisplayID()
			idShortened := false
			if contentW < 56 && len(idDisplay) > 10 {
				idDisplay = idDisplay[:10]
				idShortened = true
			}
			idTag := idDisplay + " "
			cx += a.put(cx, curY, max(0, line1End-cx), idTag, baseSt.Foreground(a.palette.Muted).Bold(isUnread))

			routeStr := "[" + a.inboxRouteDisplay(m) + "] "
			cx += a.put(cx, curY, max(0, line1End-cx), routeStr, baseSt.Foreground(a.palette.Accent).Bold(true))

			sumSt := baseSt.Foreground(a.palette.FG)
			if isUnread || isSel {
				sumSt = sumSt.Bold(true)
			}
			if rem := line1End - cx; rem > 0 {
				a.put(cx, curY, rem, a.fit(m.Summary(), rem), sumSt)
			}

			// Line 2: preview snippet + metadata (reply-to / workspace / pane ref / event).
			if rowH > 1 {
				var meta []string
				if idShortened {
					meta = append(meta, m.DisplayID())
				}
				if rd := m.ReplyDisplayID(); rd != "" {
					replyArrow := "↪ "
					if a.ascii {
						replyArrow = "-> "
					}
					meta = append(meta, replyArrow+rd)
				}
				if sd := m.SupersedesDisplayID(); sd != "" {
					meta = append(meta, "replaces "+sd)
				}
				if m.Event != "" {
					meta = append(meta, m.Event)
				}
				if m.Workspace != "" {
					meta = append(meta, m.Workspace)
				}
				if pLbl := a.inboxPaneLabel(m); pLbl != "" {
					meta = append(meta, "["+pLbl+"]")
				}
				if m.FilePath != "" {
					meta = append(meta, m.FilePath)
				}
				bodyPreview := strings.TrimSpace(m.Body)
				if bodyPreview != "" && bodyPreview != strings.TrimSpace(m.Title) {
					bodyPreview = strings.Join(strings.Fields(bodyPreview), " ")
					meta = append(meta, bodyPreview)
				}
				subText := strings.Join(meta, a.dotSep())
				subSt := baseSt.Foreground(a.palette.Muted)
				a.put(inner.X+4, curY+1, max(0, contentW-5), a.fit(subText, max(0, contentW-5)), subSt)
			}

			rowIdx := idx
			msgCopy := m
			a.registerClick(rowRect, func() {
				a.focusPane(p.ID)
				a.SyncFocusWithActivePane()
				v.selected = rowIdx
				v.selectedID = msgCopy.ID
				a.openInboxDetail(v, msgCopy)
			})
			curY += rowH
		}

		if needSB {
			filteredSnap := filtered
			visSnap := visibleRows
			a.drawInteractiveScrollbar(inner.X+inner.W-1, y, listH, len(filtered), v.scroll, visibleRows, func(topOffset int) {
				v.scroll = max(0, min(maxScroll, topOffset))
				if len(filteredSnap) > 0 {
					if v.selected < v.scroll {
						v.setSelectedIndex(filteredSnap, v.scroll)
					} else if v.selected >= v.scroll+visSnap {
						v.setSelectedIndex(filteredSnap, v.scroll+visSnap-1)
					}
				}
			})
		}
	}

	if composeH > 0 {
		a.drawInboxComposeBar(v, core.Rect{X: inner.X, Y: listBottom, W: inner.W, H: composeH}, focused)
	}

	hint := "Enter open · n send · r reply · m read/unread · d del · o pane · a ack all · / search · Esc close"
	if v.composing {
		hint = "Enter send · Esc cancel · prefix @agent for direct delivery"
	} else if v.searching {
		hint = "Type to filter · Enter keep · Esc clear"
	}
	a.put(inner.X+1, bottomY, max(0, inner.W-2), a.fit(a.cleanASCII(hint), max(0, inner.W-2)), a.styles.Muted)
}

func (a *App) drawInboxDetailView(p *core.Pane, v *inboxPaneView, all []inbox.Message, msg inbox.Message, inner core.Rect, focused bool) {
	v.listRect = core.Rect{}
	g := a.glyphs()
	y := inner.Y

	// Row 0: Navigation bar with clickable Back + kind/read pill + Prev/Next buttons.
	navR := core.Rect{X: inner.X, Y: y, W: inner.W, H: 1}
	a.fill(navR, a.styles.Surface)

	backLbl := " ← Back "
	if a.ascii {
		backLbl = " <- Back "
	}
	bw := a.drawPill(inner.X+1, y, backLbl, a.styles.Raised.Foreground(a.palette.Accent).Bold(true))
	a.registerClick(core.Rect{X: inner.X + 1, Y: y, W: bw, H: 1}, func() {
		a.focusPane(p.ID)
		a.SyncFocusWithActivePane()
		v.detailID = 0
		v.detailScroll = 0
	})

	// Locate current index in newest-first list for Prev/Next stepping.
	curIdx := -1
	for i, m := range all {
		if m.ID == msg.ID {
			curIdx = i
			break
		}
	}

	rx := inner.X + inner.W - 1
	if len(all) > 1 && curIdx >= 0 {
		nextLbl := " Next › "
		prevLbl := " ‹ Prev "
		if a.ascii {
			nextLbl = " Next > "
			prevLbl = " < Prev "
		}
		nw := displayWidth(nextLbl)
		pw := displayWidth(prevLbl)
		if rx-nw-pw-3 > inner.X+bw+16 {
			rx -= nw
			nst := a.styles.Raised.Foreground(a.palette.FG)
			if curIdx+1 >= len(all) {
				nst = a.styles.Surface.Foreground(a.palette.Disabled)
			}
			a.drawPill(rx, y, nextLbl, nst)
			if curIdx+1 < len(all) {
				nextMsg := all[curIdx+1]
				a.registerClick(core.Rect{X: rx, Y: y, W: nw, H: 1}, func() {
					a.openInboxDetail(v, nextMsg)
				})
			}
			rx -= pw + 1
			pst := a.styles.Raised.Foreground(a.palette.FG)
			if curIdx <= 0 {
				pst = a.styles.Surface.Foreground(a.palette.Disabled)
			}
			a.drawPill(rx, y, prevLbl, pst)
			if curIdx > 0 {
				prevMsg := all[curIdx-1]
				a.registerClick(core.Rect{X: rx, Y: y, W: pw, H: 1}, func() {
					a.openInboxDetail(v, prevMsg)
				})
			}
			rx--
		}
	}

	// Kind pill + position indicator in nav bar.
	kindColor := a.inboxKindColor(msg.Kind)
	kindTag := msg.Kind
	if kindTag == "" {
		kindTag = "message"
	}
	kindPill := fmt.Sprintf(" %s %s ", a.inboxKindIcon(msg.Kind), kindTag)
	kx := inner.X + 1 + bw + 2
	if kx+displayWidth(kindPill) < rx {
		kx += a.drawPill(kx, y, kindPill, a.styles.Surface.Foreground(kindColor).Bold(true)) + 1
	}
	if curIdx >= 0 {
		posLbl := fmt.Sprintf("%s (%d/%d)", msg.DisplayID(), curIdx+1, len(all))
		if rem := rx - kx; rem > 2 {
			a.put(kx, y, rem, fitLabel(posLbl, rem), a.styles.Surface.Foreground(a.palette.Muted))
		}
	}
	y++

	// Metadata card (compact 2-3 lines on Surface background).
	toText := "All harnesses (broadcast)"
	if !msg.IsBroadcast() {
		toText = "@" + msg.To
	}
	timeText := ""
	if !msg.Timestamp.IsZero() {
		timeText = msg.Timestamp.Local().Format("2006-01-02 15:04:05")
	}
	var metaLines []string
	lineA := fmt.Sprintf("ID: %s   From: %s   To: %s", msg.DisplayID(), msg.From, toText)
	if rd := msg.ReplyDisplayID(); rd != "" {
		lineA += "   ReplyTo: " + rd
	}
	if timeText != "" {
		lineA += "   Time: " + timeText
	}
	metaLines = append(metaLines, lineA)

	var details []string
	if msg.Event != "" {
		details = append(details, "Event: "+msg.Event)
	}
	if msg.Workspace != "" {
		details = append(details, "Workspace: "+msg.Workspace)
	}
	if pLbl := a.inboxPaneLabel(msg); pLbl != "" {
		details = append(details, "Pane: "+pLbl)
	}
	if msg.FilePath != "" {
		details = append(details, "File: "+msg.FilePath)
	}
	if len(msg.ReadBy) > 0 {
		readers := make([]string, 0, len(msg.ReadBy))
		for reader := range msg.ReadBy {
			readers = append(readers, reader)
		}
		sort.Strings(readers)
		details = append(details, "Read by: "+strings.Join(readers, ", "))
	}
	if len(details) > 0 {
		metaLines = append(metaLines, strings.Join(details, a.dotSep()))
	}

	if y+len(metaLines)+2 < inner.Y+inner.H {
		metaR := core.Rect{X: inner.X, Y: y, W: inner.W, H: len(metaLines)}
		a.fill(metaR, a.styles.Raised)
		for i, ml := range metaLines {
			a.put(inner.X+2, y+i, max(0, inner.W-4), a.fit(a.cleanASCII(ml), max(0, inner.W-4)), a.styles.Raised.Foreground(a.palette.Muted))
		}
		y += len(metaLines)
		a.put(inner.X, y, inner.W, strings.Repeat(g.h, inner.W), a.styles.Border)
		y++
	}

	// Reserve bottom hint line + action bar + optional compose box.
	bottomY := inner.Y + inner.H - 1
	actionBarH := 0
	if bottomY-y >= 4 {
		actionBarH = 2 // hairline + pill bar
	}
	composeH := 0
	if v.composing && bottomY-actionBarH-y >= 5 {
		composeH = 3
	}
	bodyBottom := bottomY - actionBarH - composeH
	bodyH := max(0, bodyBottom-y)
	v.detailRect = core.Rect{X: inner.X, Y: y, W: inner.W, H: bodyH}

	// Build styled detail lines (Title + full wrapped Body, never truncated).
	type detailLine struct {
		text  string
		style tcell.Style
	}
	bodyW := max(8, inner.W-5)
	var lines []detailLine
	titleStr := strings.TrimSpace(msg.Title)
	bodyStr := strings.TrimSpace(msg.Body)
	if titleStr == "" {
		titleStr = msg.Summary()
	}
	for _, wl := range wrapWordText(titleStr, bodyW) {
		lines = append(lines, detailLine{text: wl, style: a.styles.Base.Foreground(a.palette.FG).Bold(true)})
	}
	if bodyStr != "" && bodyStr != titleStr {
		lines = append(lines, detailLine{text: "", style: a.styles.Base})
		for _, wl := range wrapWordText(bodyStr, bodyW) {
			lines = append(lines, detailLine{text: wl, style: a.styles.Base.Foreground(a.palette.FG)})
		}
	} else if bodyStr == "" {
		lines = append(lines, detailLine{text: "", style: a.styles.Base})
		lines = append(lines, detailLine{text: "(No additional message body)", style: a.styles.Muted})
	}

	maxScroll := max(0, len(lines)-bodyH)
	if v.detailScroll > maxScroll {
		v.detailScroll = maxScroll
	}
	if v.detailScroll < 0 {
		v.detailScroll = 0
	}

	for row := 0; row < bodyH; row++ {
		idx := v.detailScroll + row
		if idx >= len(lines) {
			break
		}
		a.put(inner.X+2, y+row, bodyW, lines[idx].text, lines[idx].style)
	}
	if len(lines) > bodyH && bodyH > 0 {
		a.drawInteractiveScrollbar(inner.X+inner.W-1, y, bodyH, len(lines), v.detailScroll, bodyH, func(topOffset int) {
			v.detailScroll = max(0, min(maxScroll, topOffset))
		})
	}

	if composeH > 0 {
		a.drawInboxComposeBar(v, core.Rect{X: inner.X, Y: bodyBottom, W: inner.W, H: composeH}, focused)
	}

	if actionBarH > 0 {
		ay := bottomY - actionBarH
		a.put(inner.X, ay, inner.W, strings.Repeat(g.h, inner.W), a.styles.Border)
		ay++
		a.fill(core.Rect{X: inner.X, Y: ay, W: inner.W, H: 1}, a.styles.Surface)
		ax := inner.X + 1
		drawBtn := func(lbl string, st tcell.Style, fn func()) {
			w := displayWidth(lbl)
			if ax+w > inner.X+inner.W-1 {
				return
			}
			a.drawPill(ax, ay, lbl, st)
			a.registerClick(core.Rect{X: ax, Y: ay, W: w, H: 1}, func() {
				a.focusPane(p.ID)
				a.SyncFocusWithActivePane()
				fn()
			})
			ax += w + 1
		}
		if msg.PaneID > 0 {
			pLbl := a.inboxPaneLabel(msg)
			drawBtn(" g Jump "+pLbl+" ", a.styles.AccentPill, func() {
				a.jumpToInboxPane(msg)
			})
		}
		if sender := inbox.NormalizeRecipient(msg.From); sender != "" && sender != "human" {
			drawBtn(" r Reply @"+sender+" ", a.styles.Raised.Foreground(a.palette.Accent).Bold(true), func() {
				a.startInboxComposeReply(v, msg.From, msg.ID)
			})
		}
		readLbl := " m Unread "
		if !msg.IsReadBy("human") {
			readLbl = " m Read "
		}
		drawBtn(readLbl, a.styles.Raised.Foreground(a.palette.FG), func() {
			a.toggleInboxMessageRead(msg)
		})
		drawBtn(" y Copy ", a.styles.Raised.Foreground(a.palette.FG), func() {
			a.copyInboxMessage(msg)
		})
		drawBtn(" d Del ", a.styles.Raised.Foreground(a.palette.Danger), func() {
			a.deleteInboxMessage(v, msg)
		})
		drawBtn(" n New ", a.styles.Raised.Foreground(a.palette.FG), func() {
			a.startInboxCompose(v, "")
		})
	}

	hint := "j/k scroll · g pane · r reply · m read/unread · d del · y copy · [/] prev/next · Esc back"
	if v.composing {
		hint = "Enter send · Esc cancel · prefix @agent for direct delivery"
	}
	a.put(inner.X+1, bottomY, max(0, inner.W-2), a.fit(a.cleanASCII(hint), max(0, inner.W-2)), a.styles.Muted)
}

func (a *App) drawInboxComposeBar(v *inboxPaneView, r core.Rect, focused bool) {
	if r.H < 3 || r.W < 10 {
		return
	}
	g := a.glyphs()
	a.put(r.X, r.Y, r.W, strings.Repeat(g.h, r.W), a.styles.BorderFocus)
	hdrR := core.Rect{X: r.X, Y: r.Y + 1, W: r.W, H: 1}
	a.fill(hdrR, a.styles.Raised)
	prompt := v.composePrompt
	if prompt == "" {
		prompt = "Send to Agent Inbox"
	}
	editMark := "✎ "
	if a.ascii {
		editMark = "* "
	}
	a.put(r.X+1, r.Y+1, max(0, r.W-2), a.fit(editMark+prompt+" (Enter send"+a.dotSep()+"Esc cancel)", max(0, r.W-2)), a.styles.Raised.Foreground(a.palette.Accent).Bold(true))

	inR := core.Rect{X: r.X, Y: r.Y + 2, W: r.W, H: 1}
	a.fill(inR, a.styles.Surface)
	px := r.X + 1
	px += a.put(px, r.Y+2, 2, "> ", a.styles.Surface.Foreground(a.palette.Accent).Bold(true))
	placeholder := "@codex please review (or plain text to broadcast)" + a.ellipsis()
	if v.composeTo != "" {
		toPrefix := "@" + v.composeTo + " "
		maxPrefix := max(0, r.X+r.W-px-6)
		px += a.put(px, r.Y+2, maxPrefix, a.fit(toPrefix, maxPrefix), a.styles.Surface.Foreground(a.palette.Info).Bold(true))
		placeholder = "Type reply message" + a.ellipsis()
	}
	inW := max(1, r.X+r.W-px-1)
	v.composeEditor.SyncFrom(v.composeInput)
	cx := v.composeEditor.Render(
		a,
		px, r.Y+2, inW,
		a.styles.Surface.Foreground(a.palette.FG),
		a.styles.Surface.Foreground(a.palette.Muted),
		placeholder,
		false,
	)
	if focused && a.screen != nil && a.modal == nil {
		a.screen.ShowCursor(cx, r.Y+2)
	}
}

func (a *App) handleInboxKey(e *tcell.EventKey, name string) {
	vs := a.currentView()
	ws := vs.WS
	if ws == nil {
		return
	}
	p := vs.ActivePane
	if p == nil || p.Kind != core.PaneInbox {
		return
	}
	v := a.inboxView(p.ID)

	// 1. Inline compose / reply input.
	if v.composing {
		switch name {
		case "escape":
			v.composing = false
			v.composeTo = ""
			v.composeReplyTo = 0
			v.composeInput = ""
			v.composeEditor.Clear()
		case "enter":
			body := strings.TrimSpace(v.composeInput)
			if v.composeTo != "" {
				if body == "" {
					a.Toast("Reply message cannot be empty")
					return
				}
				if !a.postHumanInboxMessageWithReply(v.composeTo, body, v.composeReplyTo) {
					return
				}
			} else {
				if !a.postHumanInboxText(body) {
					return
				}
			}
			v.composing = false
			v.composeTo = ""
			v.composeReplyTo = 0
			v.composeInput = ""
			v.composeEditor.Clear()
		default:
			v.composeEditor.SyncFrom(v.composeInput)
			if handled, changed := v.composeEditor.HandleKey(e, name); handled && changed {
				v.composeInput = v.composeEditor.Value()
			}
		}
		return
	}

	all := a.inboxAllNewestFirst()

	// 2. Detail view controls.
	if v.detailID != 0 {
		msg, ok := findInboxMessageByID(all, v.detailID)
		if !ok {
			v.detailID = 0
			v.detailScroll = 0
			return
		}
		switch name {
		case "escape", "backspace", "h", "left", "q":
			v.detailID = 0
			v.detailScroll = 0
		case "j", "down":
			v.detailScroll++
		case "k", "up":
			v.detailScroll = max(0, v.detailScroll-1)
		case "pagedown", "ctrl+d":
			v.detailScroll += max(1, v.detailRect.H-2)
		case "pageup", "ctrl+u":
			v.detailScroll = max(0, v.detailScroll-max(1, v.detailRect.H-2))
		case "home":
			v.detailScroll = 0
		case "shift+g", "end":
			v.detailScroll += 10000
		case "g":
			if e.Str() == "G" {
				v.detailScroll += 10000
			} else {
				a.jumpToInboxPane(msg)
			}
		case "o", "enter":
			a.jumpToInboxPane(msg)
		case "r":
			a.startInboxComposeReply(v, msg.From, msg.ID)
		case "m":
			a.toggleInboxMessageRead(msg)
		case "d", "delete":
			a.deleteInboxMessage(v, msg)
		case "n":
			a.startInboxCompose(v, "")
		case "y":
			a.copyInboxMessage(msg)
		case "[":
			for i, m := range all {
				if m.ID == msg.ID && i > 0 {
					a.openInboxDetail(v, all[i-1])
					break
				}
			}
		case "]":
			for i, m := range all {
				if m.ID == msg.ID && i+1 < len(all) {
					a.openInboxDetail(v, all[i+1])
					break
				}
			}
		}
		return
	}

	filtered := filterInboxMessages(all, v.filterKind, v.search)

	// 3. Live search input.
	if v.searching {
		v.syncSelection(filtered)
		switch name {
		case "escape":
			v.searching = false
			v.search = ""
			v.searchInput.Clear()
			v.selected = 0
			v.selectedID = 0
			v.scroll = 0
		case "enter":
			v.searching = false
		case "up", "ctrl+p":
			v.setSelectedIndex(filtered, v.selected-1)
		case "down", "ctrl+n":
			v.setSelectedIndex(filtered, v.selected+1)
		case "backspace":
			v.searchInput.SyncFrom(v.search)
			if v.searchInput.Empty() {
				v.searching = false
			} else if v.searchInput.Backspace() {
				v.search = v.searchInput.Value()
				v.selected = 0
				v.selectedID = 0
				v.scroll = 0
			}
		default:
			v.searchInput.SyncFrom(v.search)
			if handled, changed := v.searchInput.HandleKey(e, name); handled && changed {
				v.search = v.searchInput.Value()
				v.selected = 0
				v.selectedID = 0
				v.scroll = 0
			}
		}
		return
	}

	// 4. List navigation & actions (keep selection anchored by stable message ID).
	v.syncSelection(filtered)
	switch name {
	case "escape":
		if v.search != "" {
			v.search = ""
			v.searchInput.Clear()
			v.selected = 0
			v.selectedID = 0
			v.scroll = 0
			return
		}
		a.closeInboxPane(p, v)
	case "/":
		v.searching = true
	case "j", "down", "ctrl+n":
		v.setSelectedIndex(filtered, v.selected+1)
	case "k", "up":
		v.setSelectedIndex(filtered, v.selected-1)
	case "pagedown":
		v.setSelectedIndex(filtered, v.selected+5)
	case "pageup":
		v.setSelectedIndex(filtered, v.selected-5)
	case "home":
		v.setSelectedIndex(filtered, 0)
		v.scroll = 0
	case "g":
		if e.Str() == "G" {
			v.setSelectedIndex(filtered, len(filtered)-1)
		} else {
			v.setSelectedIndex(filtered, 0)
			v.scroll = 0
		}
	case "shift+g", "end":
		v.setSelectedIndex(filtered, len(filtered)-1)
	case "enter", "space", "l", "right":
		if v.selected >= 0 && v.selected < len(filtered) {
			a.openInboxDetail(v, filtered[v.selected])
		}
	case "o":
		if v.selected >= 0 && v.selected < len(filtered) {
			a.jumpToInboxPane(filtered[v.selected])
		}
	case "n":
		a.startInboxCompose(v, "")
	case "r":
		if v.selected >= 0 && v.selected < len(filtered) {
			a.startInboxComposeReply(v, filtered[v.selected].From, filtered[v.selected].ID)
		} else {
			a.startInboxCompose(v, "")
		}
	case "m":
		if v.selected >= 0 && v.selected < len(filtered) {
			a.toggleInboxMessageRead(filtered[v.selected])
		}
	case "d", "delete":
		if v.selected >= 0 && v.selected < len(filtered) {
			a.deleteInboxMessage(v, filtered[v.selected])
		}
	case "y":
		if v.selected >= 0 && v.selected < len(filtered) {
			a.copyInboxMessage(filtered[v.selected])
		}
	case "a":
		n := a.mgr.AckInbox("human", 0, nil)
		if n > 0 {
			a.Toast(fmt.Sprintf("Marked %d inbox message(s) read", n))
		} else {
			a.Toast("All inbox messages are already read")
		}
	case "f", "tab":
		cur := 0
		for i, fk := range inboxFilterKinds {
			if fk.key == v.filterKind {
				cur = i
				break
			}
		}
		v.filterKind = inboxFilterKinds[(cur+1)%len(inboxFilterKinds)].key
		v.selected = 0
		v.selectedID = 0
		v.scroll = 0
	case "shift+tab":
		cur := 0
		for i, fk := range inboxFilterKinds {
			if fk.key == v.filterKind {
				cur = i
				break
			}
		}
		v.filterKind = inboxFilterKinds[(cur-1+len(inboxFilterKinds))%len(inboxFilterKinds)].key
		v.selected = 0
		v.selectedID = 0
		v.scroll = 0
	case "shift+c":
		if len(all) > 0 {
			a.confirmClearInbox()
		}
	case "c":
		if e.Str() == "C" && len(all) > 0 {
			a.confirmClearInbox()
		}
	}
}
