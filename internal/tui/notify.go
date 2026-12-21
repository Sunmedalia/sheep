package tui

import (
	"fmt"
	"io"
	"os"
	"strings"
	"time"
	"unicode"

	"dodo/internal/clipboard"
	"dodo/internal/core"
)

// PaneAttention represents the visual notification ring priority on a pane
// (inspired by cmux's parallel-agent attention indicators).
type PaneAttention uint8

const (
	AttentionNone       PaneAttention = iota
	AttentionDone                     // unacknowledged completion in an unfocused pane
	AttentionError                    // agent or external CLI hook error
	AttentionPermission               // waiting for user approval (highest priority, pulsing)
)

type desktopNotifyProtocol uint8

const (
	notifyOSC777 desktopNotifyProtocol = iota // VTE, rxvt, Foot, generic fallback
	notifyOSC9                                // cmux, iTerm2, WezTerm, Windows Terminal / ConEmu
	notifyOSC99                               // Kitty, Ghostty
)

const (
	desktopNotifyCooldown = 3 * time.Second
	agentDoneNoticeTTL    = 6 * time.Second
)

type completedAgentNotice struct {
	paneID    int
	wsID      int
	wsTitle   string
	agentName string
	at        time.Time
}

type paneAttentionTracker struct {
	lastState       map[int]string
	lastCompletedAt map[int]time.Time
	unreadDone      map[int]bool
	unreadDoneInfo  map[int]completedAgentNotice
	current         map[int]PaneAttention
	lastNotifyAt    map[int]time.Time
	recentDone      *completedAgentNotice
	recentDoneUntil time.Time
}

func (t *paneAttentionTracker) ensureInit() {
	if t.lastState == nil {
		t.lastState = map[int]string{}
	}
	if t.lastCompletedAt == nil {
		t.lastCompletedAt = map[int]time.Time{}
	}
	if t.unreadDone == nil {
		t.unreadDone = map[int]bool{}
	}
	if t.unreadDoneInfo == nil {
		t.unreadDoneInfo = map[int]completedAgentNotice{}
	}
	if t.current == nil {
		t.current = map[int]PaneAttention{}
	}
	if t.lastNotifyAt == nil {
		t.lastNotifyAt = map[int]time.Time{}
	}
}

func (t *paneAttentionTracker) prune(live map[int]struct{}) {
	for id := range t.lastState {
		if _, ok := live[id]; !ok {
			delete(t.lastState, id)
		}
	}
	for id := range t.lastCompletedAt {
		if _, ok := live[id]; !ok {
			delete(t.lastCompletedAt, id)
		}
	}
	for id := range t.unreadDone {
		if _, ok := live[id]; !ok {
			delete(t.unreadDone, id)
		}
	}
	for id := range t.unreadDoneInfo {
		if _, ok := live[id]; !ok {
			delete(t.unreadDoneInfo, id)
		}
	}
	for id := range t.current {
		if _, ok := live[id]; !ok {
			delete(t.current, id)
		}
	}
	for id := range t.lastNotifyAt {
		if _, ok := live[id]; !ok {
			delete(t.lastNotifyAt, id)
		}
	}
	if t.recentDone != nil {
		if _, ok := live[t.recentDone.paneID]; !ok {
			t.recentDone = nil
			t.recentDoneUntil = time.Time{}
		}
	}
}

// detectDesktopNotifyProtocol selects the best terminal desktop notification
// escape protocol (OSC 99, OSC 9, or OSC 777) for the target terminal.
func detectDesktopNotifyProtocol(termName string, env map[string]string) desktopNotifyProtocol {
	lookup := func(k string) string {
		if env != nil {
			return strings.TrimSpace(env[k])
		}
		return strings.TrimSpace(os.Getenv(k))
	}
	termLow := strings.ToLower(strings.TrimSpace(termName))
	if termLow == "" {
		termLow = strings.ToLower(lookup("TERM"))
	}
	progLow := strings.ToLower(lookup("TERM_PROGRAM"))

	if lookup("KITTY_WINDOW_ID") != "" ||
		strings.Contains(termLow, "kitty") ||
		strings.Contains(progLow, "kitty") {
		return notifyOSC99
	}
	if lookup("GHOSTTY_RESOURCES_DIR") != "" ||
		strings.Contains(termLow, "ghostty") ||
		strings.Contains(progLow, "ghostty") {
		// Ghostty stably supports OSC 777 across 1.0-1.2+ (OSC 99 support in 1.0-1.1 is partial).
		return notifyOSC777
	}
	if lookup("CMUX_SURFACE_ID") != "" ||
		lookup("ITERM_SESSION_ID") != "" ||
		lookup("WEZTERM_EXECUTABLE") != "" ||
		lookup("WT_SESSION") != "" ||
		strings.Contains(progLow, "cmux") ||
		strings.Contains(progLow, "iterm") ||
		strings.Contains(progLow, "wezterm") ||
		strings.Contains(termLow, "wezterm") {
		return notifyOSC9
	}
	return notifyOSC777
}

// sanitizeNotifyText strips all C0/C1 control sequences and protocol delimiters
// so untrusted agent titles/messages can never inject terminal escape sequences.
func sanitizeNotifyText(s string, maxRunes int) string {
	var b strings.Builder
	b.Grow(min(len(s), maxRunes*2))
	count := 0
	prevSpace := false
	for _, r := range s {
		if r == '\r' || r == '\n' || r == '\t' {
			r = ' '
		}
		// Strip C0, DEL, and C1 control ranges (ESC, BEL, ST, etc.).
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) || !unicode.IsPrint(r) {
			continue
		}
		// Semicolon is a parameter separator in OSC 777 / OSC 99.
		if r == ';' {
			r = ':'
		}
		if r == ' ' {
			if prevSpace || count == 0 {
				continue
			}
			prevSpace = true
		} else {
			prevSpace = false
		}
		if maxRunes > 0 && count >= maxRunes {
			break
		}
		b.WriteRune(r)
		count++
	}
	return strings.TrimSpace(b.String())
}

const screenNotifyDCSChunkSize = 252

// encodeDesktopNotification formats an OSC 99, OSC 9, or OSC 777 notification
// and wraps it in tmux or GNU screen DCS passthrough when inside a multiplexer.
func encodeDesktopNotification(proto desktopNotifyProtocol, title, body string, mux clipboard.Multiplexer) string {
	t := sanitizeNotifyText(title, 64)
	b := sanitizeNotifyText(body, 180)
	if t == "" && b == "" {
		return ""
	}
	if t == "" {
		t = "dodo"
	}
	// Inside GNU screen DCS passthrough (\x1bP...\x1b\\), an inner ST (\x1b\\)
	// would prematurely close the outer DCS wrapper and corrupt terminal state.
	// Use BEL (\x07) to terminate inner OSC sequences under GNU screen.
	termSeq := "\x1b\\"
	if mux == clipboard.MultiplexerScreen {
		termSeq = "\x07"
	}
	var seq string
	switch proto {
	case notifyOSC99:
		if b != "" {
			seq = fmt.Sprintf("\x1b]99;i=dodo:d=0:p=title;%s%s\x1b]99;i=dodo:d=1:p=body;%s%s", t, termSeq, b, termSeq)
		} else {
			seq = fmt.Sprintf("\x1b]99;i=dodo:d=1:p=title;%s%s", t, termSeq)
		}
	case notifyOSC9:
		msg := t
		if b != "" {
			msg = t + ": " + b
		}
		seq = fmt.Sprintf("\x1b]9;%s\x07", msg)
	default: // notifyOSC777
		seq = fmt.Sprintf("\x1b]777;notify;%s;%s%s", t, b, termSeq)
	}
	return wrapMultiplexerPassthrough(seq, mux)
}

func wrapMultiplexerPassthrough(seq string, mux clipboard.Multiplexer) string {
	if seq == "" {
		return ""
	}
	switch mux {
	case clipboard.MultiplexerTmux:
		return "\x1bPtmux;" + strings.ReplaceAll(seq, "\x1b", "\x1b\x1b") + "\x1b\\"
	case clipboard.MultiplexerScreen:
		// GNU screen 4.0.3 enforces MAXSTR=256 on DCS strings; chunk bodies to <=252 bytes
		// (aligned with clipboard.EncodeOSC52Passthrough). Never end a chunk on a bare ESC
		// byte (\x1b), which would merge with the closing \x1b\\ terminator.
		var out strings.Builder
		out.Grow(len(seq) + (len(seq)/screenNotifyDCSChunkSize+1)*4)
		for i := 0; i < len(seq); {
			end := min(i+screenNotifyDCSChunkSize, len(seq))
			if end < len(seq) && end-i > 1 && seq[end-1] == '\x1b' {
				end--
			}
			out.WriteString("\x1bP")
			out.WriteString(seq[i:end])
			out.WriteString("\x1b\\")
			i = end
		}
		return out.String()
	default:
		return seq
	}
}

func (a *App) emitDesktopNotification(title, body string) {
	mode := a.cfg.EffectiveDesktopNotifications()
	if mode == "off" {
		return
	}
	if a.notifyWriter != nil {
		proto := detectDesktopNotifyProtocol("", nil)
		mux := clipboard.DetectMultiplexer(os.Getenv)
		if seq := encodeDesktopNotification(proto, title, body, mux); seq != "" {
			_, _ = io.WriteString(a.notifyWriter, seq)
		}
		return
	}
	if a.mirror != nil {
		for _, c := range a.mirror.clients {
			if c == nil || c.screen == nil {
				continue
			}
			termName, _ := c.screen.Terminal()
			if termName == "" {
				termName = c.term
			}
			proto := detectDesktopNotifyProtocol(termName, c.clientEnv)
			mux := c.multiplexer
			if mux == clipboard.MultiplexerNone && c.clientEnv != nil {
				mux = clipboard.DetectMultiplexer(func(k string) string { return c.clientEnv[k] })
			}
			seq := encodeDesktopNotification(proto, title, body, mux)
			if seq == "" {
				continue
			}
			var w io.Writer
			if c.colorTTY != nil {
				w = c.colorTTY
			} else if tty, ok := c.screen.Tty(); ok {
				w = tty
			}
			if w != nil {
				_, _ = io.WriteString(w, seq)
			} else {
				c.screen.ShowNotification(sanitizeNotifyText(title, 64), sanitizeNotifyText(body, 180))
			}
		}
		return
	}
	if a.rawScreen != nil {
		termName, _ := a.rawScreen.Terminal()
		if termName == "" {
			termName = a.resolveLocalTerm()
		}
		proto := detectDesktopNotifyProtocol(termName, nil)
		mux := a.resolveLocalMux()
		seq := encodeDesktopNotification(proto, title, body, mux)
		if seq == "" {
			return
		}
		var w io.Writer
		if cw, ok := a.colorSource.(io.Writer); ok {
			w = cw
		} else if tty, ok := a.rawScreen.Tty(); ok {
			w = tty
		}
		if w != nil {
			_, _ = io.WriteString(w, seq)
		} else {
			a.rawScreen.ShowNotification(sanitizeNotifyText(title, 64), sanitizeNotifyText(body, 180))
		}
	}
}

func paneLiveState(p *core.Pane) (state, agentLabel, detail string, completedAt time.Time) {
	if p == nil {
		return "idle", "", "", time.Time{}
	}
	if p.Agent != nil {
		sum := p.Agent.AttentionSummary()
		label := sum.AgentName
		if label == "" {
			label = "dodo"
		}
		switch {
		case sum.PermissionCount > 0:
			return "permission", label, sum.FirstPermissionTitle, time.Time{}
		case sum.TurnActive:
			return "running", label, sum.State, time.Time{}
		case sum.State == "error":
			return "error", label, sum.LastError, time.Time{}
		case sum.State == "completed":
			return "completed", label, "Turn completed", sum.CompletedAt
		default:
			return "idle", label, "", time.Time{}
		}
	}
	if ext := p.ExternalAgentStatus(); ext != nil {
		label := ext.Agent
		if label == "" {
			label = "agent"
		}
		detail = ext.Message
		if detail == "" {
			detail = ext.Tool
		}
		switch ext.State {
		case "permission", "running", "error":
			return ext.State, label, detail, time.Time{}
		case "completed":
			return "completed", label, detail, ext.UpdatedAt
		}
	} else if det := p.DetectedAgentStatus(); det.CodexRunning() {
		return "running", "codex", "", time.Time{}
	} else if det.CodexDone() {
		return "completed", "codex", "Turn completed", det.CompletedAt
	}
	return "idle", "", "", time.Time{}
}

// syncPaneAttention updates per-pane attention rings, top-right completion
// indicators, and edge-triggered desktop notifications (OSC 9 / 99 / 777)
// on permission, error, and completion transitions.
func (a *App) syncPaneAttention() {
	if a.mgr == nil {
		return
	}
	a.attention.ensureInit()

	activeWS := a.mgr.ActiveWorkspace()
	focusedPanes := map[int]bool{}
	visiblePanes := map[int]bool{}
	if a.isIndependentMultiClient() && a.mirror != nil && len(a.mirror.clients) > 0 {
		for _, c := range a.mirror.clients {
			if c == nil {
				continue
			}
			cv := a.ensureClientView(c)
			vs := a.mgr.ViewSnapshotFor(cv.wsID, cv.tabByWS[cv.wsID])
			if vs.WS == nil {
				continue
			}
			for _, id := range vs.LeafIDs {
				visiblePanes[id] = true
			}
			if cv.focus != FocusSidebar && cv.modal == nil && vs.ActivePaneID > 0 {
				focusedPanes[vs.ActivePaneID] = true
			}
		}
		if a.viewOverride && a.curView.WS != nil {
			for _, id := range a.curView.LeafIDs {
				visiblePanes[id] = true
			}
			if a.focus != FocusSidebar && a.modal == nil && a.curView.ActivePaneID > 0 {
				focusedPanes[a.curView.ActivePaneID] = true
			}
		}
	} else if a.viewOverride && a.curView.WS != nil {
		if a.focus != FocusSidebar && a.modal == nil && a.curView.ActivePaneID > 0 {
			focusedPanes[a.curView.ActivePaneID] = true
		}
		for _, id := range a.curView.LeafIDs {
			visiblePanes[id] = true
		}
	} else if activeWS != nil {
		if a.focus != FocusSidebar && a.modal == nil {
			if ap := activeWS.ActivePane(); ap != nil && ap.ID > 0 {
				focusedPanes[ap.ID] = true
			}
		}
		if activeWS.Layout != nil {
			for _, id := range activeWS.Layout.LeafIDs() {
				visiblePanes[id] = true
			}
		}
	}
	now := time.Now()
	termFocused := a.isTerminalFocused()
	if termFocused {
		for pid := range focusedPanes {
			delete(a.attention.unreadDone, pid)
			delete(a.attention.unreadDoneInfo, pid)
		}
	}
	if a.attention.recentDone != nil && !now.Before(a.attention.recentDoneUntil) {
		a.attention.recentDone = nil
		a.attention.recentDoneUntil = time.Time{}
	}

	mode := a.cfg.EffectiveDesktopNotifications()
	canNotify := func(paneID int) bool {
		if mode == "off" {
			return false
		}
		if last, ok := a.attention.lastNotifyAt[paneID]; ok && now.Sub(last) < desktopNotifyCooldown {
			return false
		}
		return true
	}

	for _, ws := range a.mgr.Workspaces() {
		if ws == nil {
			continue
		}
		wsTitle := ws.DisplayTitle()
		for pid, p := range ws.Panes {
			if p == nil {
				continue
			}
			state, agentLabel, detail, completedAt := paneLiveState(p)
			prev, seen := a.attention.lastState[pid]
			prevCompletedAt := a.attention.lastCompletedAt[pid]
			a.attention.lastState[pid] = state
			if !completedAt.IsZero() {
				a.attention.lastCompletedAt[pid] = completedAt
			}

			isFocusedPane := focusedPanes[pid] && termFocused
			inBackgroundTab := !visiblePanes[pid]

			if state == "running" {
				delete(a.attention.unreadDone, pid)
				delete(a.attention.unreadDoneInfo, pid)
				if a.attention.recentDone != nil && a.attention.recentDone.paneID == pid {
					a.attention.recentDone = nil
					a.attention.recentDoneUntil = time.Time{}
				}
			}

			repeatHookCompletion := seen && state == "completed" && !completedAt.IsZero() && !completedAt.Equal(prevCompletedAt)
			// Edge-triggered transitions
			if (seen && state != prev) || repeatHookCompletion {
				switch state {
				case "permission":
					if canNotify(pid) && (mode == "always" || !isFocusedPane) {
						body := detail
						if body == "" {
							body = "Approval required"
						}
						a.emitDesktopNotification(fmt.Sprintf("dodo · %s (%s)", wsTitle, agentLabel), "Permission needed: "+body)
						a.attention.lastNotifyAt[pid] = now
					}
				case "error":
					if canNotify(pid) && (mode == "always" || !isFocusedPane) {
						body := detail
						if body == "" {
							body = "Agent encountered an error"
						}
						a.emitDesktopNotification(fmt.Sprintf("dodo · %s (%s)", wsTitle, agentLabel), "Error: "+body)
						a.attention.lastNotifyAt[pid] = now
					}
				case "completed":
					notice := completedAgentNotice{
						paneID:    pid,
						wsID:      ws.ID,
						wsTitle:   wsTitle,
						agentName: agentLabel,
						at:        now,
					}
					if !isFocusedPane {
						a.attention.unreadDone[pid] = true
						a.attention.unreadDoneInfo[pid] = notice
					} else {
						a.attention.recentDone = &notice
						a.attention.recentDoneUntil = now.Add(agentDoneNoticeTTL)
					}
					if (prev == "running" || repeatHookCompletion) && canNotify(pid) && (mode == "always" || !termFocused || inBackgroundTab) {
						body := detail
						if body == "" {
							body = "Task completed"
						}
						a.emitDesktopNotification(fmt.Sprintf("dodo · %s (%s)", wsTitle, agentLabel), body)
						a.attention.lastNotifyAt[pid] = now
					}
				}
			}

			// Compute current visual attention priority for this pane.
			switch {
			case state == "permission":
				a.attention.current[pid] = AttentionPermission
			case state == "error":
				a.attention.current[pid] = AttentionError
			case a.attention.unreadDone[pid]:
				a.attention.current[pid] = AttentionDone
			default:
				delete(a.attention.current, pid)
			}
		}
	}
}

// Detached daemons have no draw pass. Track transitions without emitting
// terminal notifications or treating the last selected pane as focused.
func (a *App) syncDetachedAttention() {
	tr := &a.attention
	tr.ensureInit()
	now := time.Now()
	live := map[int]struct{}{}
	for id, p := range a.mgr.PaneReferences() {
		live[id] = struct{}{}
		state, agentLabel, _, at := paneLiveState(p)
		prev, seen := tr.lastState[id]
		prevCompletedAt := tr.lastCompletedAt[id]
		tr.lastState[id] = state
		if !at.IsZero() {
			tr.lastCompletedAt[id] = at
		}
		if state == "completed" && seen && (prev != state || (!at.IsZero() && !at.Equal(prevCompletedAt))) {
			tr.unreadDone[id] = true
			tr.unreadDoneInfo[id] = completedAgentNotice{
				paneID:    id,
				agentName: agentLabel,
				at:        now,
			}
		}
		if state == "running" {
			delete(tr.unreadDone, id)
			delete(tr.unreadDoneInfo, id)
		}
		switch {
		case state == "permission":
			tr.current[id] = AttentionPermission
		case state == "error":
			tr.current[id] = AttentionError
		case tr.unreadDone[id]:
			tr.current[id] = AttentionDone
		default:
			delete(tr.current, id)
		}
	}
	tr.prune(live)
}

// topBarDoneNotice returns the top-right completion pill text and target pane
// when one or more agents have finished executing.
func (a *App) topBarDoneNotice() (label string, targetPaneID int, isUnread bool) {
	mark := "✓"
	if a.ascii {
		mark = "ok"
	}
	if n := len(a.attention.unreadDone); n > 0 {
		var latest completedAgentNotice
		hasLatest := false
		for pid := range a.attention.unreadDone {
			info, ok := a.attention.unreadDoneInfo[pid]
			if !ok {
				info = completedAgentNotice{paneID: pid}
			}
			if !hasLatest || info.at.After(latest.at) || (info.at.Equal(latest.at) && info.paneID > latest.paneID) {
				latest = info
				hasLatest = true
			}
		}
		if n == 1 {
			name := strings.TrimSpace(latest.agentName)
			if name == "" {
				name = "agent"
			}
			return fmt.Sprintf(" %s %s done ", mark, a.fit(name, 14)), latest.paneID, true
		}
		return fmt.Sprintf(" %s %d done ", mark, n), latest.paneID, true
	}
	if a.attention.recentDone != nil && time.Now().Before(a.attention.recentDoneUntil) {
		name := strings.TrimSpace(a.attention.recentDone.agentName)
		if name == "" {
			name = "agent"
		}
		return fmt.Sprintf(" %s %s done ", mark, a.fit(name, 14)), a.attention.recentDone.paneID, false
	}
	return "", 0, false
}

func (a *App) jumpToCompletedAgent(paneID int) {
	if paneID <= 0 || a.mgr == nil {
		return
	}
	delete(a.attention.unreadDone, paneID)
	delete(a.attention.unreadDoneInfo, paneID)
	delete(a.attention.current, paneID)
	if a.attention.recentDone != nil && a.attention.recentDone.paneID == paneID {
		a.attention.recentDone = nil
		a.attention.recentDoneUntil = time.Time{}
	}
	if !a.focusNotificationPane(paneID) {
		a.Toast("Agent pane closed")
	}
}

type notificationReturn struct {
	from, to int
	groupID  string
	zoomed   bool
}

func (a *App) rememberNotificationJump(from core.ViewSnapshot, to int) {
	if from.ActivePaneID > 0 && from.ActivePaneID != to {
		a.paneReturn = notificationReturn{from: from.ActivePaneID, to: to, zoomed: from.ZoomedPaneID == from.ActivePaneID}
	}
}

func (a *App) focusNotificationPane(id int) bool {
	from := a.currentView()
	if !a.focusPaneByID(id, false) {
		return false
	}
	a.rememberNotificationJump(from, id)
	return true
}

func (a *App) returnFromNotification() {
	jump := a.paneReturn
	if jump.groupID != "" && jump.to == a.currentView().ActivePaneID {
		a.hideGroupSession(jump.to, jump.groupID)
		return
	}
	a.paneReturn = notificationReturn{}
	if jump.from > 0 && jump.to == a.currentView().ActivePaneID && !a.focusPaneByID(jump.from, jump.zoomed) {
		a.Toast("Previous pane closed")
	}
}

func (a *App) dismissRecentDoneNotice() {
	a.attention.recentDone = nil
	a.attention.recentDoneUntil = time.Time{}
}

func (a *App) nextNoticeDeadline() time.Time {
	var dl time.Time
	if a.toast != "" && !a.toastUntil.IsZero() {
		dl = a.toastUntil
	}
	if a.attention.recentDone != nil && !a.attention.recentDoneUntil.IsZero() {
		if dl.IsZero() || a.attention.recentDoneUntil.Before(dl) {
			dl = a.attention.recentDoneUntil
		}
	}
	return dl
}

func (a *App) expireNotices(now time.Time) bool {
	changed := false
	if a.toast != "" && !a.toastUntil.IsZero() && !now.Before(a.toastUntil) {
		a.toast = ""
		changed = true
	}
	if a.attention.recentDone != nil && !a.attention.recentDoneUntil.IsZero() && !now.Before(a.attention.recentDoneUntil) {
		a.attention.recentDone = nil
		a.attention.recentDoneUntil = time.Time{}
		changed = true
	}
	return changed
}

func (a *App) paneAttentionFor(paneID int) PaneAttention {
	if a.attention.current == nil {
		return AttentionNone
	}
	return a.attention.current[paneID]
}

func (a *App) hasUnreadDoneAttention() bool {
	return len(a.attention.unreadDone) > 0
}

func (a *App) tabHasUnreadDone(tab core.WorkspaceTabStatus) bool {
	for _, pid := range tab.PaneIDs {
		if a.attention.unreadDone[pid] {
			return true
		}
	}
	return false
}

func (a *App) workspaceHasUnreadDone(st core.WorkspaceStatus) bool {
	for _, tab := range st.Tabs {
		if a.tabHasUnreadDone(tab) {
			return true
		}
	}
	return false
}
