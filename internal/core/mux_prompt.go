package core

import (
	"context"
	"errors"
	"strings"
	"time"

	"dodo/internal/daemon"
	"dodo/internal/terminal"
	uv "github.com/charmbracelet/ultraviolet"
)

const (
	defaultPromptTimeoutMs = 10 * 60 * 1000 // 10m
)

// muxPrompt provides a first-class agent prompting primitive that works across
// both built-in dodo Agent panes and external CLI agents running inside Terminal
// panes, optionally waiting and classifying completion vs blocked vs stalled.
func (m *WorkspaceManager) muxPrompt(ctx context.Context, req daemon.MuxPromptRequest) (daemon.MuxPromptResponse, error) {
	prompt := strings.TrimSpace(req.Prompt)
	if prompt == "" {
		return daemon.MuxPromptResponse{}, invalidControl("prompt text is required")
	}

	target := strings.TrimSpace(req.Target)
	if target == "" {
		target = "agent"
	}
	target = m.preResolveAgentPredicate(target)

	m.mu.RLock()
	ws, p, err := m.resolveTargetLocked(target)
	if err != nil {
		m.mu.RUnlock()
		return daemon.MuxPromptResponse{}, err
	}
	kind := p.Kind
	wsID := ws.ID
	wsRef := ws.ScopeRef()
	paneID := p.ID
	paneRef := p.ScopeRef(wsID)
	paneUID := p.UID
	agentCtrl := p.Agent
	var termSess *terminal.Session
	var preExtUpdatedMs int64
	if kind == PaneTerminal {
		termSess = p.ActiveTerminal().ActiveSession()
		if ext := p.ExternalAgentStatus(); ext != nil && !ext.UpdatedAt.IsZero() {
			preExtUpdatedMs = ext.UpdatedAt.UnixMilli()
		}
	}
	m.mu.RUnlock()

	preEventSeq := m.events.CurrentSeq()
	var preFeedSeq, preCmdSeq uint64
	switch kind {
	case PaneAgent:
		if agentCtrl == nil {
			return daemon.MuxPromptResponse{}, invalidControl("agent pane has no controller")
		}
		preFeedSeq = agentCtrl.Revision()
		if err := agentCtrl.Send(prompt, nil); err != nil {
			return daemon.MuxPromptResponse{}, invalidControl(err.Error())
		}
	case PaneTerminal:
		if termSess == nil {
			return daemon.MuxPromptResponse{}, invalidControl("terminal pane has no running shell/agent")
		}
		preFeedSeq = termSess.CurrentFeedSeq()
		preCmdSeq = termSess.OSC133State().CmdSeq
		termSess.Paste(prompt)
		submitDelay := 180 * time.Millisecond
		if len(prompt) > 120 || strings.ContainsAny(prompt, "\r\n") {
			submitDelay = 300 * time.Millisecond
		}
		select {
		case <-time.After(submitDelay):
		case <-ctx.Done():
			return daemon.MuxPromptResponse{}, ctx.Err()
		}
		termSess.Key(uv.Key{Code: uv.KeyEnter})
	default:
		return daemon.MuxPromptResponse{}, invalidControl("cannot prompt pane of kind " + string(kind))
	}

	res := daemon.MuxPromptResponse{
		OK:           true,
		WorkspaceRef: wsRef,
		PaneRef:      paneRef,
		PaneUID:      paneUID,
		WorkspaceID:  wsID,
		PaneID:       paneID,
		Kind:         string(kind),
		State:        "sent",
	}

	if !req.Wait {
		if req.Capture {
			if cap, cerr := m.muxCapture(daemon.MuxCaptureRequest{
				Target:          paneRef,
				ScrollbackLines: req.ScrollbackLines,
				LastLines:       req.LastLines,
				JoinWrapped:     req.JoinWrapped,
			}); cerr == nil {
				res.Capture = &cap
				res.Reply = extractPromptReply(&cap)
			}
		}
		return res, nil
	}

	timeoutMs := req.TimeoutMs
	if timeoutMs <= 0 {
		timeoutMs = defaultPromptTimeoutMs
	}
	wres, werr := m.muxWait(ctx, daemon.MuxWaitRequest{
		Target:               paneRef,
		Idle:                 true,
		Blocked:              true,
		Error:                true,
		Exit:                 true,
		StallMs:              req.StallMs,
		TimeoutMs:            timeoutMs,
		Capture:              true,
		ScrollbackLines:      req.ScrollbackLines,
		LastLines:            req.LastLines,
		JoinWrapped:          req.JoinWrapped,
		AfterSend:            true,
		PreFeedSeq:           preFeedSeq,
		PreCmdSeq:            preCmdSeq,
		PreExternalUpdatedMs: preExtUpdatedMs,
		PreEventSeq:          preEventSeq,
		HasPreEventSeq:       true,
	})
	if werr != nil {
		var ce *daemon.ControlError
		if errors.As(werr, &ce) && ce.Code == daemon.CodeControlTimeout {
			res.OK = false
			res.State = "timeout"
			res.ElapsedMs = wres.ElapsedMs
			res.Wait = &wres
			res.Capture = wres.Capture
			res.Reply = extractPromptReply(wres.Capture)
			return res, nil
		}
		return res, werr
	}

	res.Wait = &wres
	res.ElapsedMs = wres.ElapsedMs
	res.State = wres.State
	if res.State == "" {
		res.State = wres.Reason
	}
	res.BlockInfo = wres.BlockInfo
	res.StallInfo = wres.StallInfo
	res.ErrorMessage = wres.ErrorMessage
	res.Capture = wres.Capture
	res.Reply = extractPromptReply(wres.Capture)
	res.OK = res.State == "completed" || res.State == "idle"
	return res, nil
}

func extractPromptReply(cap *daemon.MuxCaptureResponse) string {
	if cap == nil {
		return ""
	}
	if cap.Agent != nil && strings.TrimSpace(cap.Agent.LastAssistantText) != "" {
		return strings.TrimSpace(cap.Agent.LastAssistantText)
	}
	return strings.TrimSpace(cap.Text)
}
