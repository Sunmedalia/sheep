package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"dodo/internal/daemon"
	"dodo/internal/terminal"
)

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
