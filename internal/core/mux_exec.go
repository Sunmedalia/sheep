package core

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"dodo/internal/agent"
	"dodo/internal/daemon"
	"dodo/internal/terminal"
	uv "github.com/charmbracelet/ultraviolet"
)

// --- Send ---

func (m *WorkspaceManager) muxSend(ctx context.Context, req daemon.MuxSendRequest) (daemon.MuxSendResponse, error) {
	// Validate wait parameters upfront so invalid flags never send partial input.
	if req.WaitMatch != "" {
		if _, err := regexp.Compile(req.WaitMatch); err != nil {
			return daemon.MuxSendResponse{}, invalidControl("invalid match regex: " + err.Error())
		}
	}
	if req.WaitExternalState != "" {
		if _, err := parseExternalStateSpec(req.WaitExternalState); err != nil {
			return daemon.MuxSendResponse{}, invalidControl(err.Error())
		}
	}
	req.Target = m.preResolveAgentPredicate(req.Target)
	m.mu.RLock()
	ws, p, err := m.resolveTargetLocked(req.Target)
	if err != nil {
		m.mu.RUnlock()
		return daemon.MuxSendResponse{}, err
	}
	kind := p.Kind
	paneID := p.ID
	paneRef := p.ScopeRef(ws.ID)
	paneUID := p.UID
	wsID := ws.ID
	wsRef := ws.ScopeRef()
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
	wasIdle := false
	submits := false
	sent := 0

	switch kind {
	case PaneAgent:
		if agentCtrl == nil {
			return daemon.MuxSendResponse{}, invalidControl("agent pane has no controller")
		}
		prompt := strings.Join(req.Args, " ")
		if prompt != "" {
			if err := agentCtrl.Send(prompt, nil); err != nil {
				return daemon.MuxSendResponse{}, invalidControl(err.Error())
			}
			sent = 1
		}
	case PaneTerminal:
		if termSess == nil {
			return daemon.MuxSendResponse{}, invalidControl("terminal pane has no running shell")
		}
		preFeedSeq = termSess.CurrentFeedSeq()
		preCmdSeq = termSess.OSC133State().CmdSeq
		wasIdle = termSess.IsShellIdle()

		delay := time.Duration(req.DelayMs) * time.Millisecond
		if req.Paste {
			payload := strings.Join(req.Args, " ")
			termSess.Paste(payload)
			sent++
			if req.Enter {
				submits = true
				submitDelay := delay
				if submitDelay <= 0 {
					submitDelay = 150 * time.Millisecond
					if len(payload) > 120 || strings.ContainsAny(payload, "\r\n") {
						submitDelay = 250 * time.Millisecond
					}
				}
				select {
				case <-time.After(submitDelay):
				case <-ctx.Done():
					return daemon.MuxSendResponse{}, ctx.Err()
				}
				termSess.Key(uv.Key{Code: uv.KeyEnter})
				sent++
			}
		} else {
			actions := terminal.ParseSendArgs(req.Args, req.Literal)
			if req.Enter {
				actions = append(actions, terminal.KeyAction{IsKey: true, Key: uv.Key{Code: uv.KeyEnter}})
			}
			for i, act := range actions {
				if i > 0 && delay > 0 {
					select {
					case <-time.After(delay):
					case <-ctx.Done():
						return daemon.MuxSendResponse{}, ctx.Err()
					}
				}
				if act.IsKey {
					if act.Key.Code == uv.KeyEnter {
						submits = true
					}
					termSess.Key(act.Key)
				} else if act.Text != "" {
					if strings.ContainsAny(act.Text, "\r\n") {
						submits = true
					}
					_ = termSess.SendInput(act.Text, terminal.InputOptions{AllowUnbracketedMultiline: true})
				}
				sent++
			}
		}
	default:
		return daemon.MuxSendResponse{}, invalidControl("cannot send input to " + string(kind) + " pane")
	}

	res := daemon.MuxSendResponse{
		PaneRef:      paneRef,
		PaneUID:      paneUID,
		WorkspaceRef: wsRef,
		PaneID:       paneID,
		WorkspaceID:  wsID,
		Kind:         string(kind),
		SentActions:  sent,
		EventSeq:     preEventSeq,
	}
	waitTarget := paneUID
	if waitTarget == "" {
		waitTarget = paneRef
	}
	if req.WaitMatch != "" || req.WaitIdle || req.WaitPermission || req.WaitExternalState != "" || req.StableMs > 0 || req.WaitExit {
		afterSend := kind == PaneTerminal && submits && (wasIdle || req.WaitExternalState != "")
		wres, err := m.muxWait(ctx, daemon.MuxWaitRequest{
			Target:               waitTarget,
			Match:                req.WaitMatch,
			Idle:                 req.WaitIdle,
			Permission:           req.WaitPermission,
			ExternalState:        req.WaitExternalState,
			PreExternalUpdatedMs: preExtUpdatedMs,
			StableMs:             req.StableMs,
			Exit:                 req.WaitExit,
			TimeoutMs:            req.TimeoutMs,
			Capture:              req.Capture,
			ScrollbackLines:      req.ScrollbackLines,
			LastLines:            req.LastLines,
			JoinWrapped:          req.JoinWrapped,
			LastCommand:          req.LastCommand,
			AfterSend:            afterSend,
			PreFeedSeq:           preFeedSeq,
			PreCmdSeq:            preCmdSeq,
			PreEventSeq:          preEventSeq,
			HasPreEventSeq:       true,
		})
		if err != nil {
			return res, err
		}
		res.Wait = &wres
		res.Capture = wres.Capture
		return res, nil
	}
	if req.Capture {
		cap, err := m.muxCapture(daemon.MuxCaptureRequest{
			Target:          waitTarget,
			ScrollbackLines: req.ScrollbackLines,
			LastLines:       req.LastLines,
			JoinWrapped:     req.JoinWrapped,
			LastCommand:     req.LastCommand,
		})
		if err == nil {
			res.Capture = &cap
		}
	}
	return res, nil
}

// --- Event-Driven Wait ---

func parseExternalStateSpec(spec string) (map[string]bool, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return nil, nil
	}
	want := make(map[string]bool)
	parts := strings.FieldsFunc(spec, func(r rune) bool {
		return r == ',' || r == '|'
	})
	for _, raw := range parts {
		tok := strings.ToLower(strings.TrimSpace(raw))
		if tok == "" {
			continue
		}
		switch tok {
		case "idle":
			want["idle"] = true
		case "completed":
			want["completed"] = true
		case "turn-end", "turn_end", "done", "ready":
			want["idle"] = true
			want["completed"] = true
		case "running":
			want["running"] = true
		case "permission", "blocked":
			want["permission"] = true
		case "error":
			want["error"] = true
		default:
			return nil, fmt.Errorf("invalid external state %q (expected idle, completed, turn-end, ready, running, permission, or error)", raw)
		}
	}
	if len(want) == 0 {
		return nil, fmt.Errorf("invalid external state %q", spec)
	}
	return want, nil
}

func (m *WorkspaceManager) muxWait(ctx context.Context, req daemon.MuxWaitRequest) (daemon.MuxWaitResponse, error) {
	return m.muxWaitWithOutput(ctx, req, nil)
}

// An in-process consumer can inspect changed output and recognize a complete
// answer without a second polling loop or an extra terminal capture.
func (m *WorkspaceManager) muxWaitWithOutput(ctx context.Context, req daemon.MuxWaitRequest, onOutput func(string) bool) (daemon.MuxWaitResponse, error) {
	var re *regexp.Regexp
	if req.Match != "" {
		var err error
		re, err = regexp.Compile(req.Match)
		if err != nil {
			return daemon.MuxWaitResponse{}, invalidControl("invalid match regex: " + err.Error())
		}
	}
	wantExtStates, err := parseExternalStateSpec(req.ExternalState)
	if err != nil {
		return daemon.MuxWaitResponse{}, invalidControl(err.Error())
	}
	if req.ExternalAgentReady {
		if wantExtStates == nil {
			wantExtStates = make(map[string]bool, 2)
		}
		wantExtStates["idle"] = true
		wantExtStates["completed"] = true
	}
	fallbackInterval := time.Duration(req.IntervalMs) * time.Millisecond
	if fallbackInterval <= 0 {
		fallbackInterval = 100 * time.Millisecond
	}
	timeout := time.Duration(req.TimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	stableDur := time.Duration(req.StableMs) * time.Millisecond

	// Resolve target pane ID upfront so we can subscribe to its events directly.
	req.Target = m.preResolveAgentPredicate(req.Target)
	m.mu.RLock()
	initWS, initPane, err := m.resolveTargetLocked(req.Target)
	if err != nil {
		m.mu.RUnlock()
		return daemon.MuxWaitResponse{}, err
	}
	initWSID := initWS.ID
	initWSRef := initWS.ScopeRef()
	targetPaneID := initPane.ID
	targetPaneUID := initPane.UID
	targetPaneRef := initPane.ScopeRef(initWSID)
	targetSpec := targetPaneUID
	if targetSpec == "" {
		targetSpec = targetPaneRef
	}
	var initLastOutputAt time.Time
	if initPane.Kind == PaneTerminal {
		if t := initPane.ActiveTerminal(); t != nil && t.Session != nil {
			initLastOutputAt = t.Session.LastOutputAt()
		}
	}
	m.mu.RUnlock()

	replayed, evCh, unsub := m.events.SubscribeWithReplay(targetPaneID, 64, req.PreEventSeq, req.AfterSend && req.HasPreEventSeq, false)
	defer unsub()

	start := time.Now()
	deadline := start.Add(timeout)
	stallDur := time.Duration(req.StallMs) * time.Millisecond

	lastHash := ""
	lastSeq := uint64(0)
	hasSeq := false
	stableSince := start
	lastFeedAt := start
	if !initLastOutputAt.IsZero() && initLastOutputAt.Before(start) {
		lastFeedAt = initLastOutputAt
	}
	lastActivityAt := start
	sawBusy := false
	sawDetectedRunning := false
	sawNewOutput := false
	sawExternalUpdate := false
	sawExternalRunning := false
	sawExternalTurnEnd := false

	noteExtEvent := func(e daemon.MuxEvent) {
		switch e.Type {
		case "agent.turn_start":
			sawExternalRunning = true
			sawExternalUpdate = true
		case "agent.turn_end":
			sawExternalTurnEnd = true
			sawExternalUpdate = true
		case "external_agent.hook", "agent.permission", "agent.error":
			sawExternalUpdate = true
		}
	}
	for _, ev := range replayed {
		noteExtEvent(ev)
	}

	const afterSendGrace = 180 * time.Millisecond
	const afterSendQuietGrace = 120 * time.Millisecond
	const detectedAgentQuietGrace = 3 * time.Second
	const externalReadyDetectedQuietGrace = 600 * time.Millisecond
	const freshCommandStartupGrace = 1500 * time.Millisecond
	const freshCommandQuietGrace = 500 * time.Millisecond

	var lastCap daemon.MuxCaptureResponse
	haveCap := false

	ticker := time.NewTicker(fallbackInterval)
	defer ticker.Stop()

	for {
		// Fast-skip CaptureScreen when only matching text and FeedSeq has not advanced.
		needCapture := !haveCap || req.Idle || req.Exit || req.Permission || req.Blocked || req.Error || len(wantExtStates) > 0 || stableDur > 0 || stallDur > 0
		if !needCapture {
			curSeq := m.paneCurrentSeq(targetPaneID)
			if curSeq == 0 || !hasSeq || curSeq != lastSeq {
				needCapture = true
			}
		}

		outputMatched := false
		if needCapture {
			cap, err := m.muxCapture(daemon.MuxCaptureRequest{
				Target:          targetSpec,
				ScrollbackLines: req.ScrollbackLines,
				LastLines:       req.LastLines,
				JoinWrapped:     req.JoinWrapped,
				LastCommand:     req.LastCommand,
			})
			if err != nil {
				// Terminal panes exiting with code 0 are auto-closed by OnExited;
				// when waiting for --exit, treat pane disappearance as an exit match.
				var ce *daemon.ControlError
				if req.Exit && errors.As(err, &ce) && ce.Code == daemon.CodeControlNotFound {
					exitRef := targetPaneRef
					if haveCap && lastCap.PaneRef != "" {
						exitRef = lastCap.PaneRef
					}
					resp := daemon.MuxWaitResponse{
						PaneRef:      exitRef,
						PaneUID:      targetPaneUID,
						WorkspaceRef: initWSRef,
						PaneID:       targetPaneID,
						WorkspaceID:  initWSID,
						Matched:      true,
						State:        "exited",
						Reason:       "exit",
						ElapsedMs:    time.Since(start).Milliseconds(),
					}
					if req.Capture && haveCap {
						capCopy := lastCap
						capCopy.Exited = true
						resp.Capture = &capCopy
					}
					return resp, nil
				}
				return daemon.MuxWaitResponse{}, err
			}
			nowTick := time.Now()
			if haveCap && cap.Hash != lastCap.Hash {
				lastActivityAt = nowTick
			}
			if onOutput != nil && (!haveCap || cap.Hash != lastCap.Hash) {
				outputMatched = onOutput(cap.Text)
			}
			lastCap = cap
			haveCap = true
			if cap.FeedSeq > 0 {
				if hasSeq && cap.FeedSeq != lastSeq {
					lastFeedAt = nowTick
					lastActivityAt = nowTick
				}
				if req.AfterSend && cap.FeedSeq > req.PreFeedSeq {
					sawNewOutput = true
				}
				lastSeq = cap.FeedSeq
				hasSeq = true
			}
		}

		cap := lastCap
		if cap.Idle != nil && !*cap.Idle {
			sawBusy = true
		}
		if cap.AgentTurnActive || cap.ExternalAgentState == "running" {
			sawBusy = true
		}
		if cap.ExternalAgentState == "running" {
			sawExternalRunning = true
		}
		if req.PreExternalUpdatedMs > 0 && cap.ExternalAgentUpdatedMs > req.PreExternalUpdatedMs {
			sawExternalUpdate = true
			if cap.ExternalAgentState == "completed" {
				sawExternalTurnEnd = true
			}
		}
		if cap.DetectedAgent != nil && cap.DetectedAgent.Running {
			sawBusy = true
			sawDetectedRunning = true
		}

		// On-demand heuristic screen approval check for active terminals so wait --blocked
		// doesn't have to lag behind the 500ms background terminal inspector, and
		// --external-agent-ready / --external-state never declare ready while stuck on a
		// folder trust dialog or permission prompt.
		wantNonPermExt := len(wantExtStates) > 0 && (wantExtStates["idle"] || wantExtStates["completed"])
		if (req.Blocked || req.Permission || req.ExternalAgentReady || wantNonPermExt) && !cap.Blocked && cap.Kind == string(PaneTerminal) && !cap.Exited &&
			cap.Idle != nil && !*cap.Idle {
			extSettled := cap.ExternalAgent != "" && (cap.ExternalAgentState == "idle" || cap.ExternalAgentState == "completed")
			if extSettled || time.Since(lastFeedAt) >= terminal.DefaultScreenBlockQuietDuration {
				detAgentID := ""
				if cap.DetectedAgent != nil {
					detAgentID = cap.DetectedAgent.ID
				} else if cap.ExternalAgent != "" {
					detAgentID = cap.ExternalAgent
				}
				opts := terminal.ScreenClassifyOptions{
					Agent: detAgentID, QuietFor: time.Since(lastFeedAt),
					BypassQuiet: extSettled, CommandActive: true,
				}
				sc := terminal.ClassifyScreenState(cap.Lines, opts)
				if sc.State == "blocked" && req.ScrollbackLines != 0 && cap.ScrollbackLen > 0 {
					// A dismissed startup menu can remain in scrollback.
					// Recheck only the live screen before pausing a turn.
					live, err := m.muxCapture(daemon.MuxCaptureRequest{Target: targetSpec, JoinWrapped: req.JoinWrapped})
					if err != nil {
						return daemon.MuxWaitResponse{}, err
					}
					sc = terminal.ClassifyScreenState(live.Lines, opts)
				}
				if sc.State == "blocked" {
					cap.Blocked = true
					cap.BlockSource = sc.Source
					cap.BlockKind = sc.Kind
					cap.BlockSummary = sc.PromptLine
					if cap.PendingPermissions == 0 {
						cap.PendingPermissions = 1
					}
					lastCap = cap
				}
			}
		}

		matched := false
		state := ""
		reason := ""
		matchedLine := ""
		errMsg := ""
		var blockInfo *daemon.MuxBlockInfo
		var stallInfo *daemon.MuxStallInfo

		if outputMatched {
			matched, state, reason = true, "matched", "match"
		} else if re != nil {
			for _, line := range cap.Lines {
				if re.MatchString(line) {
					matched = true
					state = "matched"
					reason = "match"
					matchedLine = line
					break
				}
			}
		}
		if !matched && req.Exit && cap.Exited {
			matched = true
			reason = "exit"
			state = "exited"
			if req.Error && cap.ExitCode != 0 {
				state = "error"
				errMsg = fmt.Sprintf("process exited with code %d", cap.ExitCode)
			}
		}
		if !matched && (req.Blocked || req.Permission) && (cap.Blocked || cap.PendingPermissions > 0) {
			matched = true
			state = "blocked"
			if req.Blocked {
				reason = "blocked"
			} else {
				reason = "permission"
			}
			src := cap.BlockSource
			if src == "" {
				if cap.Kind == string(PaneAgent) {
					src = "native"
				} else {
					src = "hook"
				}
			}
			kind := cap.BlockKind
			if kind == "" {
				kind = "permission"
			}
			permID := ""
			if cap.Agent != nil && len(cap.Agent.Permissions) > 0 {
				permID = cap.Agent.Permissions[0].ID
			}
			blockInfo = &daemon.MuxBlockInfo{
				Source:       src,
				Kind:         kind,
				Summary:      cap.BlockSummary,
				PermissionID: permID,
			}
		}
		if !matched && req.Error {
			if cap.Agent != nil && !cap.AgentTurnActive && strings.TrimSpace(cap.Agent.LastError) != "" {
				matched = true
				state = "error"
				reason = "error"
				errMsg = strings.TrimSpace(cap.Agent.LastError)
			} else if cap.ExternalAgentState == "error" {
				matched = true
				state = "error"
				reason = "error"
				errMsg = "external agent reported error"
			}
		}
		extStale := cap.Kind == string(PaneTerminal) && cap.ExternalAgent != "" &&
			(len(wantExtStates) > 0 || req.Idle) &&
			m.paneExternalAgentStale(targetPaneID, cap.ExternalAgent)
		blockedForReady := (cap.Blocked || cap.PendingPermissions > 0) && cap.ExternalAgentState != "permission" &&
			(req.ExternalAgentReady || cap.ExternalAgentState == "idle" || cap.ExternalAgentState == "completed")
		if !matched && len(wantExtStates) > 0 && cap.ExternalAgent != "" && !extStale && wantExtStates[cap.ExternalAgentState] && !blockedForReady {
			extTransitionOK := !req.AfterSend
			if req.AfterSend {
				if cap.ExternalAgentState == "completed" || cap.ExternalAgentState == "idle" {
					extTransitionOK = sawExternalRunning || sawExternalTurnEnd
				} else {
					extTransitionOK = sawExternalUpdate || sawExternalRunning
				}
			}
			if extTransitionOK {
				matched = true
				if req.ExternalAgentReady && strings.TrimSpace(req.ExternalState) == "" {
					reason = "external_agent_ready"
				} else {
					reason = "external_state"
				}
				switch cap.ExternalAgentState {
				case "error":
					state = "error"
					errMsg = "external agent reported error"
				case "permission":
					state = "blocked"
				default:
					state = cap.ExternalAgentState
				}
			}
		}
		// Fallback for --external-agent-ready when a CLI agent (e.g. Codex/Claude)
		// has not emitted SessionStart yet: detect the interactive TUI process
		// settled quietly at its prompt (BracketedPaste or AltScreen active).
		if !matched && req.ExternalAgentReady && cap.Kind == string(PaneTerminal) && !cap.Exited &&
			(cap.ExternalAgent == "" || extStale) && cap.DetectedAgent != nil && cap.DetectedAgent.ID != "" &&
			!cap.DetectedAgent.Running && !cap.Blocked && cap.PendingPermissions == 0 &&
			(cap.BracketedPaste || cap.AltScreen) && time.Since(lastFeedAt) >= externalReadyDetectedQuietGrace {
			matched = true
			reason = "external_agent_ready"
			state = "idle"
			cap.ExternalAgent = cap.DetectedAgent.ID
			cap.ExternalAgentState = "idle"
		}
		hookedExternalIdle := cap.Kind == string(PaneTerminal) && cap.ExternalAgent != "" && !extStale &&
			(cap.ExternalAgentState == "completed" || cap.ExternalAgentState == "idle") &&
			!cap.Blocked && cap.PendingPermissions == 0
		detectedAgentIdle := cap.Kind == string(PaneTerminal) && (cap.ExternalAgentState == "" || extStale) &&
			cap.DetectedAgent != nil && cap.DetectedAgent.ID != "" &&
			!cap.DetectedAgent.Running && !cap.Blocked && cap.PendingPermissions == 0
		if !matched && req.Idle && ((cap.Idle != nil && *cap.Idle) || hookedExternalIdle || detectedAgentIdle) {
			if !req.AfterSend {
				matched = true
				state = "completed"
				reason = "idle"
			} else if hookedExternalIdle && (cap.Idle == nil || !*cap.Idle) {
				// Hooked external CLI agent running inside a terminal pane: never let
				// short shell grace timers match a stale completed/idle state from the
				// previous turn; wait for an actual running->completed transition or
				// a fresh post-send turn_end update.
				if sawExternalRunning || sawExternalTurnEnd {
					matched = true
					state = "completed"
					reason = "idle"
				}
			} else if detectedAgentIdle && (cap.Idle == nil || !*cap.Idle) {
				// Hookless (or pre-first-hook) external CLI agent running inside a terminal
				// pane: require an observed running->idle transition or a full quiet settle
				// window so composer paste echo cannot trigger a premature 120ms completion.
				if sawDetectedRunning || sawExternalRunning || sawExternalTurnEnd || (sawNewOutput && time.Since(lastFeedAt) >= detectedAgentQuietGrace) {
					matched = true
					state = "completed"
					reason = "idle"
				}
			} else if req.WaitForCommand {
				// Freshly spawned interactive shell running an initial command:
				// when OSC 133 shell integration is active, require an actual command
				// completion (CmdSeq > PreCmdSeq) or observed busy -> idle transition
				// instead of matching the initial startup prompt prematurely.
				if cap.CmdSeq > req.PreCmdSeq || sawBusy {
					matched = true
					state = "completed"
					reason = "idle"
				} else if cap.ShellState == "" && ((sawNewOutput && time.Since(lastFeedAt) >= freshCommandQuietGrace) || (!sawNewOutput && time.Since(start) >= freshCommandStartupGrace)) {
					matched = true
					state = "completed"
					reason = "idle"
				}
			} else {
				// Anti-race gate after `send`/`prompt`:
				// 1. OSC 133 command completion incremented CmdSeq -> deterministic!
				// 2. Observed busy -> idle transition -> deterministic!
				// 3. Builtin command / fast turn: wait brief quiet grace after output.
				if cap.CmdSeq > req.PreCmdSeq {
					matched = true
					state = "completed"
					reason = "idle"
				} else if sawBusy {
					matched = true
					state = "completed"
					reason = "idle"
				} else if sawNewOutput && time.Since(lastFeedAt) >= afterSendQuietGrace {
					matched = true
					state = "completed"
					reason = "idle"
				} else if time.Since(start) >= afterSendGrace && !sawNewOutput {
					matched = true
					state = "completed"
					reason = "idle"
				}
			}
		}
		if !matched && stableDur > 0 {
			if cap.Hash != lastHash {
				lastHash = cap.Hash
				stableSince = time.Now()
			} else if (!req.AfterSend || sawNewOutput || time.Since(start) >= afterSendGrace) && time.Since(stableSince) >= stableDur {
				matched = true
				state = "completed"
				reason = "stable"
			}
		}
		if !matched && stallDur > 0 && !cap.Exited && !cap.Blocked && cap.PendingPermissions == 0 {
			isBusy := cap.AgentTurnActive || cap.ExternalAgentState == "running" || (cap.DetectedAgent != nil && cap.DetectedAgent.Running) || (cap.Idle != nil && !*cap.Idle)
			if isBusy && time.Since(lastActivityAt) >= stallDur {
				matched = true
				state = "stalled"
				reason = "stalled"
				stallInfo = &daemon.MuxStallInfo{
					SilentMs:    time.Since(lastActivityAt).Milliseconds(),
					LastFeedSeq: cap.FeedSeq,
					Foreground:  cap.Foreground,
				}
			}
		}
		if matched {
			resp := daemon.MuxWaitResponse{
				PaneRef:            cap.PaneRef,
				PaneUID:            cap.PaneUID,
				WorkspaceRef:       cap.WorkspaceRef,
				PaneID:             cap.PaneID,
				WorkspaceID:        cap.WorkspaceID,
				Matched:            true,
				State:              state,
				Reason:             reason,
				ExternalAgent:      cap.ExternalAgent,
				ExternalAgentState: cap.ExternalAgentState,
				MatchedLine:        matchedLine,
				ErrorMessage:       errMsg,
				BlockInfo:          blockInfo,
				StallInfo:          stallInfo,
				ElapsedMs:          time.Since(start).Milliseconds(),
			}
			if req.Capture {
				resp.Capture = &cap
			}
			return resp, nil
		}

		remaining := time.Until(deadline)
		if remaining <= 0 {
			resp := daemon.MuxWaitResponse{
				PaneRef:            cap.PaneRef,
				PaneUID:            cap.PaneUID,
				WorkspaceRef:       cap.WorkspaceRef,
				PaneID:             cap.PaneID,
				WorkspaceID:        cap.WorkspaceID,
				Matched:            false,
				State:              "timeout",
				Reason:             "timeout",
				ExternalAgent:      cap.ExternalAgent,
				ExternalAgentState: cap.ExternalAgentState,
				ElapsedMs:          time.Since(start).Milliseconds(),
			}
			if req.Capture {
				resp.Capture = &cap
			}
			raw, _ := json.Marshal(resp)
			return resp, &daemon.ControlError{
				Code:    daemon.CodeControlTimeout,
				Message: "mux wait timed out",
				Payload: raw,
			}
		}

		waitTimer := time.NewTimer(remaining)
		select {
		case ev := <-evCh:
			waitTimer.Stop()
			noteExtEvent(ev)
			// Drain bursty events for this pane so we re-check once per burst.
			for draining := true; draining; {
				select {
				case next := <-evCh:
					noteExtEvent(next)
				default:
					draining = false
				}
			}
		case <-ticker.C:
			waitTimer.Stop()
		case <-waitTimer.C:
		case <-ctx.Done():
			waitTimer.Stop()
			return daemon.MuxWaitResponse{}, ctx.Err()
		}
	}
}

func (m *WorkspaceManager) paneCurrentSeq(paneID int) uint64 {
	m.mu.RLock()
	var termTab *TerminalTab
	var agentSeq uint64
	for _, ws := range m.workspaces {
		if p := ws.Panes[paneID]; p != nil {
			switch p.Kind {
			case PaneTerminal:
				if t := p.ActiveTerminal(); t != nil && t.Session != nil {
					termTab = t
				}
			case PaneAgent:
				if p.Agent != nil {
					agentSeq = p.Agent.Revision()
				}
			}
			break
		}
	}
	m.mu.RUnlock()
	if termTab != nil {
		if termTab.Session.HasPendingOutput() {
			termTab.VTMu.Lock()
			termTab.FlushOutputLocked(TermDrainBudgetBytes, maxTermFlushChunks)
			termTab.VTMu.Unlock()
		}
		return termTab.Session.CurrentFeedSeq()
	}
	return agentSeq
}

// paneExternalAgentStale reports whether a terminal pane's cached
// ExternalAgentStatus is contradicted by its live terminal state (exited,
// back at an idle shell prompt, or running a different foreground command
// such as `make` or another CLI agent).
func (m *WorkspaceManager) paneExternalAgentStale(paneID int, extAgent string) bool {
	if strings.TrimSpace(extAgent) == "" {
		return false
	}
	m.mu.RLock()
	var p *Pane
	for _, ws := range m.workspaces {
		if cand := ws.Panes[paneID]; cand != nil {
			p = cand
			break
		}
	}
	if p == nil || p.Kind != PaneTerminal {
		m.mu.RUnlock()
		return false
	}
	det := p.DetectedAgentStatus()
	t := p.ActiveTerminal()
	if t == nil || t.Session == nil {
		m.mu.RUnlock()
		return externalAgentStaleFromInspection(extAgent, terminal.Inspection{}, det)
	}
	if t.IsExited() || t.Session.IsShellIdle() {
		m.mu.RUnlock()
		return true
	}
	t.VTMu.Lock()
	snap := t.Session.SnapshotMetadata("")
	t.VTMu.Unlock()
	m.mu.RUnlock()

	return externalAgentStaleFromInspection(extAgent, terminal.InspectSnapshot(snap), det)
}

// externalAgentStaleFromInspection is the lock-free core of
// paneExternalAgentStale, shared with `mux ls` so both report the same state.
func externalAgentStaleFromInspection(extAgent string, insp terminal.Inspection, det *DetectedTerminalAgent) bool {
	if insp.Agent != "" {
		return !(strings.EqualFold(insp.Agent, extAgent) || strings.EqualFold(extAgent, "external"))
	}
	if insp.ShellPID > 0 || insp.ForegroundPGID > 0 {
		// Live OS inspection confirmed no agent is in the foreground (e.g. `make`).
		return true
	}
	// Stub PTY without live PID: check cached DetectedAgent when present.
	if det != nil {
		if det.Agent != "" {
			return !(strings.EqualFold(det.Agent, extAgent) || strings.EqualFold(extAgent, "external"))
		}
		if det.Foreground != "" {
			return true
		}
	}
	return false
}

// --- Exec (Stateless Fast Default + Optional --in-pane Real PTY Shell Execution) ---

func (m *WorkspaceManager) muxExec(ctx context.Context, req daemon.MuxExecRequest) (daemon.MuxExecResponse, error) {
	if strings.TrimSpace(req.Command) == "" {
		return daemon.MuxExecResponse{}, invalidControl("command is required")
	}
	if req.InPane {
		return m.muxExecInPane(ctx, req)
	}

	if strings.TrimSpace(req.Target) != "" {
		req.Target = m.preResolveAgentPredicate(req.Target)
	}
	m.mu.RLock()
	var ws *Workspace
	var p *Pane
	var err error
	if strings.TrimSpace(req.Target) != "" {
		ws, p, err = m.resolveTargetLocked(req.Target)
		if err != nil {
			m.mu.RUnlock()
			return daemon.MuxExecResponse{}, err
		}
	} else {
		ws = m.activeWorkspaceLocked()
		if ws == nil {
			m.mu.RUnlock()
			return daemon.MuxExecResponse{}, notFoundControl("no active workspace")
		}
		p = ws.ActivePane()
	}
	cwd := ws.Root
	wsID := ws.ID
	paneID := 0
	if p != nil {
		paneID = p.ID
		if p.Kind == PaneTerminal {
			if t := p.ActiveTerminal(); t != nil {
				if t.Session != nil {
					t.VTMu.Lock()
					if t.Session.CWD != "" {
						cwd = t.Session.CWD
					} else if t.Dir != "" {
						cwd = t.Dir
					}
					t.VTMu.Unlock()
				} else if t.Dir != "" {
					cwd = t.Dir
				}
			}
		}
	}
	muxEnv := m.paneMuxEnvLocked(wsID, paneID)
	m.mu.RUnlock()

	timeout := time.Duration(req.TimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	start := time.Now()
	host := agent.NewLocalHostEnvWithBackend(cwd, false, true, m.backend)
	host.ExtraEnv = muxEnv
	res, err := host.RunHostCommand(ctx, agent.CommandRequest{
		Command: req.Command,
		CWD:     cwd,
		Timeout: timeout,
	}, nil)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return daemon.MuxExecResponse{}, &daemon.ControlError{
				Code:    daemon.CodeControlTimeout,
				Message: "mux exec timed out",
			}
		}
		return daemon.MuxExecResponse{}, invalidControl(err.Error())
	}
	return daemon.MuxExecResponse{
		PaneID:      paneID,
		WorkspaceID: wsID,
		ExitCode:    res.ExitCode,
		Output:      res.Output,
		ElapsedMs:   time.Since(start).Milliseconds(),
		InPane:      false,
	}, nil
}

func (m *WorkspaceManager) muxExecInPane(ctx context.Context, req daemon.MuxExecRequest) (daemon.MuxExecResponse, error) {
	timeout := time.Duration(req.TimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	start := time.Now()
	deadline := start.Add(timeout)

	if strings.TrimSpace(req.Target) != "" {
		req.Target = m.preResolveAgentPredicate(req.Target)
	}
	m.mu.Lock()
	var ws *Workspace
	var p *Pane
	var err error
	created := false
	if strings.TrimSpace(req.Target) != "" {
		ws, p, err = m.resolveTargetLocked(req.Target)
		if err != nil {
			if !req.Create {
				m.mu.Unlock()
				return daemon.MuxExecResponse{}, err
			}
			ws = m.activeWorkspaceLocked()
			if ws == nil {
				m.mu.Unlock()
				return daemon.MuxExecResponse{}, notFoundControl("no active workspace")
			}
			p = m.splitPaneLocked(ws, ws.ActivePane(), SplitHorizontal, PaneTerminal, 0.50)
			created = true
		}
	} else {
		ws = m.activeWorkspaceLocked()
		if ws == nil {
			m.mu.Unlock()
			return daemon.MuxExecResponse{}, notFoundControl("no active workspace")
		}
		p = ws.FindPaneByKindAny(PaneTerminal)
		if p == nil && req.Create {
			p = m.splitPaneLocked(ws, ws.ActivePane(), SplitHorizontal, PaneTerminal, 0.50)
			created = true
		}
		if p == nil {
			m.mu.Unlock()
			return daemon.MuxExecResponse{}, notFoundControl("no terminal pane found (pass --create to open one)")
		}
	}
	if p.Kind != PaneTerminal {
		if req.Create {
			p = m.splitPaneLocked(ws, p, SplitHorizontal, PaneTerminal, 0.50)
			created = true
		} else {
			m.mu.Unlock()
			return daemon.MuxExecResponse{}, invalidControl(fmt.Sprintf("pane %s is %s, not a terminal pane", p.ScopeRef(ws.ID), p.Kind))
		}
	}
	t := p.ActiveTerminal()
	if t == nil || t.Session == nil || t.IsExited() {
		m.mu.Unlock()
		return daemon.MuxExecResponse{}, invalidControl("target terminal pane has no running shell")
	}
	sess := t.Session
	paneID := p.ID
	wsID := ws.ID
	paneRef := p.ScopeRef(ws.ID)
	targetSpec := p.UID
	if targetSpec == "" {
		targetSpec = paneRef
	}
	m.mu.Unlock()

	if created {
		m.emitChange()
		// Wait briefly for the newly spawned shell's startup scripts to finish and reach prompt.
		initTimeout := min(time.Until(deadline), 3*time.Second)
		if initTimeout > 0 {
			_, _ = m.muxWait(ctx, daemon.MuxWaitRequest{
				Target:    targetSpec,
				Idle:      true,
				TimeoutMs: int(initTimeout / time.Millisecond),
			})
		}
	}

	if !sess.IsShellIdle() {
		paneLbl := paneRef
		if paneLbl == "" {
			paneLbl = fmt.Sprintf("p%d", paneID)
		}
		return daemon.MuxExecResponse{}, busyControl(fmt.Sprintf("terminal pane %s is busy; wait for idle or target another pane", paneLbl))
	}

	tok := randomHexToken(6)
	startMarker := "__DODO_S_" + tok + "__"
	endPrefix := "__DODO_E_" + tok + ":"
	endRe := regexp.MustCompile(`^__DODO_E_` + tok + `:(-?[0-9]+)__$`)

	wrapped := fmt.Sprintf(" printf '\\n%s\\n'; { %s\n}; __dodo_ec=$?; printf '\\n%s%%d__\\n' \"$__dodo_ec\"", startMarker, req.Command, endPrefix)

	evCh, unsub := m.events.Subscribe(paneID, 64)
	defer unsub()

	if err := sess.SendInput(wrapped, terminal.InputOptions{Submit: true, AllowUnbracketedMultiline: true}); err != nil {
		return daemon.MuxExecResponse{}, invalidControl(err.Error())
	}

	ticker := time.NewTicker(40 * time.Millisecond)
	defer ticker.Stop()

	var lastCap daemon.MuxCaptureResponse
	haveCap := false
	for {
		cap, err := m.muxCapture(daemon.MuxCaptureRequest{
			Target:          targetSpec,
			ScrollbackLines: 2000,
			JoinWrapped:     true,
		})
		if err != nil {
			// If the command exited the shell itself with code 0, OnExited auto-closes the pane.
			var ce *daemon.ControlError
			if errors.As(err, &ce) && ce.Code == daemon.CodeControlNotFound {
				var out string
				if haveCap {
					out = extractOutputAfterMarker(lastCap.Lines, startMarker)
				}
				exitRef := paneRef
				if haveCap && lastCap.PaneRef != "" {
					exitRef = lastCap.PaneRef
				}
				return daemon.MuxExecResponse{
					PaneRef:      exitRef,
					WorkspaceRef: WorkspaceRef(wsID),
					PaneID:       paneID,
					WorkspaceID:  wsID,
					ExitCode:     0,
					Output:       out,
					ElapsedMs:    time.Since(start).Milliseconds(),
					InPane:       true,
				}, nil
			}
			return daemon.MuxExecResponse{}, err
		}
		lastCap = cap
		haveCap = true
		// Scan from bottom up to find exact endMarker line and matching startMarker line.
		endIdx := -1
		exitCode := 0
		for i := len(cap.Lines) - 1; i >= 0; i-- {
			line := strings.TrimSpace(cap.Lines[i])
			if m := endRe.FindStringSubmatch(line); len(m) == 2 {
				endIdx = i
				exitCode, _ = strconv.Atoi(m[1])
				break
			}
		}
		if endIdx >= 0 {
			startIdx := -1
			for i := endIdx - 1; i >= 0; i-- {
				if strings.TrimSpace(cap.Lines[i]) == startMarker {
					startIdx = i
					break
				}
			}
			var outLines []string
			if startIdx >= 0 && startIdx+1 <= endIdx {
				outLines = cap.Lines[startIdx+1 : endIdx]
				// Strip the single trailing blank line caused by the `\n` prefix
				// before endMarker when the command already ended with a newline.
				if len(outLines) > 0 && outLines[len(outLines)-1] == "" {
					outLines = outLines[:len(outLines)-1]
				}
			}
			return daemon.MuxExecResponse{
				PaneID:      paneID,
				WorkspaceID: wsID,
				ExitCode:    exitCode,
				Output:      strings.Join(outLines, "\n"),
				ElapsedMs:   time.Since(start).Milliseconds(),
				InPane:      true,
			}, nil
		}
		if cap.Exited {
			return daemon.MuxExecResponse{
				PaneID:      paneID,
				WorkspaceID: wsID,
				ExitCode:    cap.ExitCode,
				Output:      extractOutputAfterMarker(cap.Lines, startMarker),
				ElapsedMs:   time.Since(start).Milliseconds(),
				InPane:      true,
			}, nil
		}

		remaining := time.Until(deadline)
		if remaining <= 0 {
			return daemon.MuxExecResponse{}, &daemon.ControlError{
				Code:    daemon.CodeControlTimeout,
				Message: "mux exec --in-pane timed out",
			}
		}
		waitTimer := time.NewTimer(remaining)
		select {
		case <-evCh:
			waitTimer.Stop()
			for draining := true; draining; {
				select {
				case <-evCh:
				default:
					draining = false
				}
			}
		case <-ticker.C:
			waitTimer.Stop()
		case <-waitTimer.C:
		case <-ctx.Done():
			waitTimer.Stop()
			return daemon.MuxExecResponse{}, ctx.Err()
		}
	}
}

func extractOutputAfterMarker(lines []string, startMarker string) string {
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.TrimSpace(lines[i]) == startMarker {
			if i+1 < len(lines) {
				return strings.Join(lines[i+1:], "\n")
			}
			return ""
		}
	}
	return ""
}

func randomHexToken(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
