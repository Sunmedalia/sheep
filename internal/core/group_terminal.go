package core

import (
	"context"
	"strings"
	"time"

	"dodo/internal/daemon"
	"dodo/internal/group"
	"dodo/internal/terminal"
)

// Deliberately process-local. Restoring a terminal pane UID restores a shell,
// not the original agent process. It must be explicitly reattached.
type groupTerminalBinding struct {
	uid               string
	session           *terminal.Session
	processID         int
	sessionID         string
	groupSubmit       time.Time
	repliedSubmit     time.Time
	deferredAckSubmit time.Time
	deferredAckAfter  time.Time
}

func (d *groupDispatcher) bindTerminal(id string, b groupTerminalBinding) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if b.session == nil {
		delete(d.terminals, id)
		delete(d.sessions, id)
		return
	}
	if prev, ok := d.terminals[id]; !ok || prev.session != b.session || prev.uid != b.uid {
		delete(d.sessions, id)
	}
	d.terminals[id] = b
}

func (d *groupDispatcher) terminalMatches(member group.Member, s *terminal.Session, ready bool) bool {
	d.mu.Lock()
	b := d.terminals[member.ID]
	d.mu.Unlock()
	if s == nil || b.session != s || !s.BracketedPasteEnabled() {
		return false
	}
	insp := s.InspectForeground()
	if !sameNormalizedHookAgent(insp.Agent, member.AgentID) || insp.Agent == "" || insp.InputProcessID() <= 0 || b.processID != 0 && b.processID != insp.InputProcessID() {
		return false
	}

	m := d.mgr
	m.mu.RLock()
	defer m.mu.RUnlock()
	if member.PaneUID == "" {
		return false
	}
	_, p, err := m.resolveTargetLocked(member.PaneUID)
	if err != nil || p == nil || p.ActiveTerminal().IsExited() || p.ActiveTerminal().ActiveSession() != s {
		return false
	}
	ext := p.ExternalAgentStatus()
	if ext != nil && (!sameNormalizedHookAgent(ext.Agent, member.AgentID) || ext.State == "permission" || ext.State == "error") {
		return false
	}
	if b.sessionID != "" && (ext == nil || ext.SessionID != b.sessionID) {
		return false
	}
	if det := p.DetectedAgentStatus(); det != nil && (det.IsScreenBlocked() || ready && ext == nil && det.Running) {
		return false
	}
	if ready {
		// SessionStart can precede the composer, and an extension can keep
		// redrawing a startup spinner. Check the live screen before pasting.
		if member.AgentID == "codex" {
			tab := p.ActiveTerminal()
			tab.VTMu.Lock()
			lines := s.CaptureBottomLines(0)
			tab.VTMu.Unlock()
			if ready, _ := codexComposerState(lines); !ready {
				return false
			}
		}
		if ext != nil {
			if ext.State != "idle" && ext.State != "completed" {
				return false
			}
			if !s.LastSubmitAt().After(ext.UpdatedAt) {
				return true
			}
			// Some installations emit only SessionStart. An exact marked
			// answer (or deferred ack after stop/timeout/failure/compact)
			// acknowledges just our own submit, never a later manual edit.
			if member.AgentID != "codex" {
				return false
			}
			lastSubmit := s.LastSubmitAt()
			replied := lastSubmit.Equal(b.repliedSubmit)
			deferred := lastSubmit.Equal(b.deferredAckSubmit) && !time.Now().Before(b.deferredAckAfter)
			if !replied && !deferred {
				return false
			}
		}
		return !s.LastOutputAt().IsZero() && time.Since(s.LastOutputAt()) >= 400*time.Millisecond
	}
	return true
}

// A selected menu item can have the same leading glyph as the composer.
// Never paste into approval prompts or submit a menu selection.
func codexComposerState(lines []string) (ready, blocked bool) {
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	lines = lines[max(0, len(lines)-10):]
	if terminal.ClassifyScreenState(lines, terminal.ScreenClassifyOptions{Agent: "codex", CommandActive: true, BypassQuiet: true}).State == "blocked" {
		return false, true
	}
	for i, stop := len(lines)-1, 0; i >= stop; i-- {
		line := strings.ToLower(strings.TrimSpace(lines[i]))
		if strings.Contains(line, "enter to confirm") || strings.Contains(line, "enter to select") || strings.Contains(line, "esc to cancel") {
			return false, true
		}
		if strings.Contains(line, "esc to interrupt") || strings.Contains(line, "starting mcp") || strings.Contains(line, "running startup hooks") || strings.Contains(line, "loading hooks") {
			return false, false
		}
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "›") || strings.HasPrefix(line, "❯") || strings.HasPrefix(line, ">") {
			text := strings.TrimSpace(strings.TrimLeft(line, "›❯>"))
			if len(text) > 2 && text[0] >= '0' && text[0] <= '9' && (text[1] == '.' || text[1] == ')') {
				return false, true
			}
			if ready {
				break
			}
			ready = true
			// Don't scan the full transcript for old activity messages.
			stop = max(0, i-3)
		}
	}
	return ready, false
}

func (d *groupDispatcher) recordCodexGroupSubmit(memberID string, s *terminal.Session, submitted time.Time) {
	if submitted.IsZero() {
		return
	}
	d.mu.Lock()
	if binding := d.terminals[memberID]; binding.session == s {
		binding.groupSubmit = submitted
		d.terminals[memberID] = binding
	}
	d.mu.Unlock()
}

func (d *groupDispatcher) ackCodexSubmit(memberID string, s *terminal.Session, submitted time.Time) {
	if submitted.IsZero() {
		return
	}
	d.mu.Lock()
	if binding := d.terminals[memberID]; binding.session == s {
		binding.repliedSubmit = submitted
		d.terminals[memberID] = binding
	}
	d.mu.Unlock()
}

func (d *groupDispatcher) deferAckCodexSubmit(memberID string, s *terminal.Session, submitted time.Time, delay time.Duration) {
	if submitted.IsZero() {
		return
	}
	d.mu.Lock()
	if binding := d.terminals[memberID]; binding.session == s {
		binding.deferredAckSubmit = submitted
		binding.deferredAckAfter = time.Now().Add(delay)
		d.terminals[memberID] = binding
	}
	d.mu.Unlock()
}

func (d *groupDispatcher) waitForTerminalReady(ctx context.Context, member group.Member, s *terminal.Session, id string, timeout time.Duration) bool {
	d.mu.Lock()
	bound := d.terminals[member.ID].session == s
	d.mu.Unlock()
	if !bound {
		return false
	}
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	last := time.Now()
	blocked := false
	for timeout > 0 && ctx.Err() == nil {
		if d.terminalMatches(member, s, true) {
			if blocked {
				if _, ok, err := d.engine.MarkDispatchStatus(id, group.DispatchDelivering, ""); err != nil || !ok {
					return false
				}
			}
			return true
		}
		if member.AgentID == "codex" {
			cap, err := d.mgr.muxCapture(daemon.MuxCaptureRequest{Target: member.PaneUID, LastLines: 12})
			if err != nil || cap.Exited {
				return false
			}
			_, menu := codexComposerState(cap.Lines)
			waiting := menu || cap.Blocked || cap.ExternalAgentState == "permission"
			if waiting != blocked {
				if blocked {
					d.ackCodexSubmit(member.ID, s, s.LastSubmitAt())
				}
				blocked = waiting
				status, detail := group.DispatchDelivering, ""
				if blocked {
					status, detail = group.DispatchPermission, "Open the Codex pane to review the startup prompt"
				}
				if _, ok, err := d.engine.MarkDispatchStatus(id, status, detail); err != nil || !ok {
					return false
				}
			}
		}
		select {
		case <-ctx.Done():
			return false
		case now := <-ticker.C:
			if !blocked {
				timeout -= now.Sub(last)
			}
			last = now
		}
	}
	return false
}

func (d *groupDispatcher) sendGroupInput(ctx context.Context, member group.Member, s *terminal.Session, id, text string) error {
	// Check readiness on the writer just before paste. Once pasted, the
	// agent may redraw, so only revalidate the binding before Enter.
	beforePaste := true
	return s.SubmitGuarded(text, func() bool {
		if ctx.Err() != nil || !d.terminalMatches(member, s, beforePaste) {
			return false
		}
		beforePaste = false
		cur, err := d.engine.Store().GetDispatch(id)
		return ctx.Err() == nil && err == nil && !group.IsTerminalDispatchStatus(cur.Status)
	})
}
