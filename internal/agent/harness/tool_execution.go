package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"dodo/internal/acp"
	"dodo/internal/agent"
	"dodo/internal/agent/llm"
	"dodo/internal/agent/skills"
	"dodo/internal/agent/tools"
	"dodo/internal/config"
)

func (s *Session) emitToolStart(turnID, msgID, id, name string) {
	tKind := "other"
	mcpSrv := ""
	if t, ok := s.registry.Get(name); ok {
		tKind = t.Kind()
		if ma, ok := t.(tools.MCPToolAdapter); ok {
			mcpSrv = ma.Desc.ServerID
		}
	}
	start := Event{
		Kind:       EventToolStart,
		TurnID:     turnID,
		MessageID:  msgID,
		ToolCallID: id,
		ToolName:   name,
		ToolKind:   tKind,
		MCPServer:  mcpSrv,
		Title:      name,
		Status:     "pending",
	}
	s.emit(start)
}

// A denial ends the entire batch, including delegated work. Already running
// reads can finish. Each skipped call still needs a matching tool_result.
type permissionStop struct{ reason atomic.Pointer[string] }

func permissionDenied(out tools.ToolOutput) bool {
	return out.Metadata["permissionDenied"] == true || out.Metadata["rejectedCommand"] != nil
}

func (p *permissionStop) observe(out tools.ToolOutput) {
	if permissionDenied(out) {
		reason, _ := out.Metadata["denialReason"].(string)
		if reason == "" {
			reason = out.Text
		}
		reason = safeUTF8Prefix(reason, 512)
		p.reason.CompareAndSwap(nil, &reason)
	}
}

func (s *Session) executeToolBatch(ctx context.Context, turnID string, cfgSnap config.NativeAgentConfig, calls []llm.ContentPart, argErrs []string, doom *DoomLoopDetector, checks *verification, stop *permissionStop) (parts []llm.ContentPart, doomHalt bool, doomNotice string, edited bool) {
	outputs := make([]tools.ToolOutput, len(calls))
	durations := make([]time.Duration, len(calls))
	skipped := make([]bool, len(calls))

	planUpdated := false
	var batchSkillsMu sync.Mutex
	batchSkills := make(map[string]bool)

	runOne := func(i int, call llm.ContentPart) {
		started := time.Now()
		defer func() {
			durations[i] = time.Since(started)
		}()
		if stop.reason.Load() != nil {
			skipped[i] = true
			outputs[i] = tools.ToolOutput{IsError: true, Text: "Skipped after permission denial. Wait for user direction."}
			return
		}
		// Pi-style steering: once the user queues a correction, tool calls that
		// have not started yet are skipped. Each still gets a tool_result so the
		// tool_use/tool_result pairing required by providers stays intact.
		if s.hasSteering() {
			skipped[i] = true
			outputs[i] = tools.ToolOutput{
				IsError: true,
				Title:   call.ToolName + " (skipped)",
				Text:    "Skipped due to queued user steering message.",
			}
			return
		}
		if i < len(argErrs) && argErrs[i] != "" {
			outputs[i] = invalidArgsOutput(call.ToolName, argErrs[i])
			return
		}
		t, ok := s.registry.Get(call.ToolName)
		if !ok {
			outputs[i] = tools.ToolOutput{
				IsError: true,
				Title:   call.ToolName,
				Text:    fmt.Sprintf("unknown tool %q", call.ToolName),
			}
			return
		}
		// Recheck at dispatch, including between serial calls in one response.
		mode := s.Mode()
		bypass := mode == "bypass"
		if !tools.AllowedInMode(t, mode, true) {
			outputs[i] = tools.ToolOutput{Metadata: map[string]any{"permissionDenied": true},
				IsError: true,
				Title:   call.ToolName,
				Text:    fmt.Sprintf("tool %q is disabled in %s mode (read-only). Switch to auto mode via /auto (or Shift+Tab) to modify files.", call.ToolName, mode),
			}
			return
		}

		mcpSrv := ""
		if ma, ok := t.(tools.MCPToolAdapter); ok {
			mcpSrv = ma.Desc.ServerID
		}

		sensPolicy := cfgSnap.EffectiveSensitiveFilePolicy()
		reqPerm := cfgSnap.EffectiveRequireCommandPermission()
		if bypass {
			sensPolicy = "allow"
			reqPerm = false
		}

		ec := &tools.ExecContext{
			Host:                     s.host,
			Mode:                     mode,
			AgentName:                s.agentName,
			ScratchDir:               s.scratchDir,
			AllowedReadRoots:         s.skillAllowedReadRoots(ctx),
			Reads:                    s.reads,
			BgProcs:                  s.bgProcs,
			SensitiveFilePolicy:      sensPolicy,
			RequireCommandPermission: reqPerm,
			BypassPermissions:        bypass,
			SandboxCommands:          cfgSnap.SandboxCommands,
			AllowSubagent:            true,
			OnStreamTail: func(tail string) {
				s.emit(Event{
					Kind:       EventToolUpdate,
					TurnID:     turnID,
					ToolCallID: call.ToolCallID,
					ToolName:   call.ToolName,
					ToolKind:   t.Kind(),
					MCPServer:  mcpSrv,
					RawInput:   call.Input,
					Status:     "in_progress",
					TermTail:   tail,
				})
			},
			OnPlanUpdate: func(entries []acp.PlanEntry) {
				planUpdated = true
				checks.setPlan(entries)
				s.emit(Event{Kind: EventPlanUpdate, TurnID: turnID, Plan: entries})
			},
			RecordWritten: s.cps().RecordWritten,
			SpawnSubagent: func(c context.Context, req tools.SubagentRequest) (string, error) {
				var result SubagentResult
				_, err := s.runSubagentWithStop(c, turnID, mode, cfgSnap, req, &result, stop)
				if err != nil && result.Status == "" {
					return "", err
				}
				data, _ := json.Marshal(result)
				return string(data), err
			},
			LoadSkill: func(c context.Context, name string) (string, error) {
				sk, err := s.resolveSkillForModel(c, name)
				if err != nil {
					return "", err
				}
				batchSkillsMu.Lock()
				already := batchSkills[sk.ID] || s.isSkillActiveInContext(sk.ID)
				if !already {
					batchSkills[sk.ID] = true
				}
				batchSkillsMu.Unlock()
				if already {
					return skills.FormatAlreadyLoadedSkill(sk), nil
				}
				loaded, err := skills.LoadBody(c, s.host.Backend(), sk)
				if err != nil {
					batchSkillsMu.Lock()
					delete(batchSkills, sk.ID)
					batchSkillsMu.Unlock()
					return "", err
				}
				s.markSkillLoaded(sk.ID)
				return skills.FormatLoadedSkill(loaded), nil
			},
			ReadMCPResource: func(c context.Context, serverID, uri string) (string, string, error) {
				return s.ReadMCPResource(c, serverID, uri)
			},
			SearchMCPTools: func(_ context.Context, query, server string, limit int) (string, error) {
				if s.mcpMgr == nil {
					return "No MCP servers are configured for this session.", nil
				}
				return s.mcpMgr.SearchAndActivateTools(query, server, limit), nil
			},
			SearchMCPToolsWithOptions: func(_ context.Context, query, server string, limit int, activate *bool) (string, error) {
				if s.mcpMgr == nil {
					return "No MCP servers are configured for this session.", nil
				}
				return s.mcpMgr.SearchTools(query, server, limit, activate), nil
			},
			InboxHandler: s.inboxHandler,
		}

		outputs[i] = s.runToolGated(ctx, t, call, ec, func() {
			s.emit(Event{
				Kind:       EventToolUpdate,
				TurnID:     turnID,
				ToolCallID: call.ToolCallID,
				ToolName:   call.ToolName,
				ToolKind:   t.Kind(),
				MCPServer:  mcpSrv,
				RawInput:   call.Input,
				Title:      call.ToolName,
				Status:     "in_progress",
			})
		})
	}

	// Execute contiguous read-only / low-risk command runs concurrently (up to 8
	// goroutines) while keeping mutating tool calls strictly serial for
	// deterministic checkpoints & diffs.
	runParallelSafeBatches(ctx, len(calls), func(idx int) bool {
		errMsg := ""
		if idx < len(argErrs) {
			errMsg = argErrs[idx]
		}
		if calls[idx].ToolName == "spawn_subagent" && cfgSnap.MaxCostUSDPerTurn > 0 {
			return false
		}
		bypass, webReq := s.webParallelGate()
		return isParallelSafeToolCall(s.registry, calls[idx], errMsg, s.host.WorkspaceRoot(), bypass, webReq)
	}, func(idx int) {
		if ctx.Err() != nil {
			outputs[idx] = tools.ToolOutput{IsError: true, Text: "cancelled"}
			return
		}
		runOne(idx, calls[idx])
		stop.observe(outputs[idx])
	})

	parts = make([]llm.ContentPart, 0, len(calls))
	for i, call := range calls {
		out := outputs[i]
		status := "completed"
		if out.IsError {
			status = "failed"
		}
		title := out.Title
		if title == "" {
			title = call.ToolName
		}
		tKind := "other"
		mcpSrv := ""
		if t, ok := s.registry.Get(call.ToolName); ok {
			tKind = t.Kind()
			if ma, ok := t.(tools.MCPToolAdapter); ok {
				mcpSrv = ma.Desc.ServerID
			}
		}
		if mcpSrv == "" && out.Metadata != nil {
			if srv, ok := out.Metadata["mcpServer"].(string); ok {
				mcpSrv = srv
			}
		}
		if len(out.Diffs) > 0 && !out.IsError {
			edited = true
			checks.changed(out.Diffs)
		} else if checks.edited && !skipped[i] {
			switch call.ToolName {
			case "Bash", "Exec", "PowerShell":
				checks.observe(out)
			case "spawn_subagent":
				var req tools.SubagentRequest
				if json.Unmarshal(call.Input, &req) == nil && strings.EqualFold(strings.TrimSpace(req.Role), "verify") {
					checks.observeVerifySubagent(out)
				}
			}
		}

		if !skipped[i] {
			t, ok := s.registry.Get(call.ToolName)
			readOnly := ok && t.ReadOnly()
			nudge, halt := doom.ObserveCall(call.ToolName, call.Input, readOnly, len(out.Diffs) > 0, out.IsError, out.Text)
			if halt {
				doomHalt = true
				doomNotice = nudge
			}
			if nudge != "" {
				out.Text += "\n\n" + nudge
			}
		}

		var errorKind string
		if out.IsError {
			switch {
			case skipped[i] || ctx.Err() != nil:
				errorKind = "interrupted"
			case i < len(argErrs) && argErrs[i] != "":
				errorKind = "arguments"
			case permissionDenied(out):
				errorKind = "permission"
			default:
				errorKind = "execution"
			}
		}
		s.emit(Event{
			Kind:       EventToolDone,
			ErrorKind:  errorKind,
			TurnID:     turnID,
			ToolCallID: call.ToolCallID,
			ToolName:   call.ToolName,
			ToolKind:   tKind,
			MCPServer:  mcpSrv,
			RawInput:   call.Input,
			DurationMs: durations[i].Milliseconds(),
			SpillPath:  out.SpillPath,
			Title:      title,
			Status:     status,
			Locations:  out.Locations,
			Diffs:      out.Diffs,
			TermTail:   out.TermTail,
			Text:       out.Text,
			IsError:    out.IsError,
		})

		parts = append(parts, llm.ContentPart{
			Type:       "tool_result",
			ToolCallID: call.ToolCallID,
			ToolName:   call.ToolName,
			Text:       out.Text,
			IsError:    out.IsError,
			Images:     out.Images,
		})
	}
	if stop.reason.Load() == nil && !planUpdated && ctx.Err() == nil && !doomHalt && !s.hasSteering() && len(parts) > 0 && checks.hasIncompletePlan() {
		targetIdx := -1
		for i := len(parts) - 1; i >= 0; i-- {
			if parts[i].IsError {
				continue
			}
			if targetIdx < 0 {
				targetIdx = i
			}
			if parts[i].ToolName != "spawn_subagent" {
				targetIdx = i
				break
			}
		}
		if targetIdx >= 0 && checks.shouldRemindPlanSync(edited) {
			if note := checks.planSyncReminder(s.Mode()); note != "" {
				target := &parts[targetIdx]
				if strings.TrimSpace(target.Text) != "" {
					target.Text += "\n\n" + note
				} else {
					target.Text = note
				}
			}
		}
	}
	return parts, doomHalt, doomNotice, edited
}

// isParallelSafeToolCall reports whether call can safely execute concurrently
// with adjacent read-only calls in the same LLM turn. In addition to tools
// declaring ReadOnly()==true, low-risk read-only Bash invocations (which
// never mutate files or trigger interactive permission prompts) are eligible.
func isParallelSafeToolCall(reg *tools.Registry, call llm.ContentPart, argErr, workspaceRoot string, bypass, webRequirePerm bool) bool {
	if argErr != "" {
		return true
	}
	t, ok := reg.Get(call.ToolName)
	if !ok {
		return false
	}
	switch call.ToolName {
	case "update_plan":
		return false
	case "web_search", "web_fetch":
		return bypass || !webRequirePerm
	case "Inbox":
		var req tools.InboxRequest
		return json.Unmarshal(call.Input, &req) == nil && (req.Action == "" || req.Action == "list")
	case "spawn_subagent":
		var req tools.SubagentRequest
		return json.Unmarshal(call.Input, &req) == nil && (req.Role == "" || req.Role == "explore" || req.Role == "review")
	}
	if t.ReadOnly() {
		return true
	}
	if call.ToolName == "Bash" {
		var in struct {
			Command string `json:"command"`
			CWD     string `json:"cwd"`
		}
		if json.Unmarshal(call.Input, &in) == nil && strings.TrimSpace(in.Command) != "" {
			if strings.TrimSpace(in.CWD) != "" {
				return false
			}
			risk, _ := tools.ClassifyCommandRisk(in.Command)
			if risk != tools.RiskLow {
				return false
			}
			if !bypass {
				if _, sensitive := acp.DetectSensitiveFileCommand(in.Command); sensitive {
					return false
				}
				if outside, _ := acp.DetectCrossWorkspaceCommand(in.Command, workspaceRoot); outside {
					return false
				}
			}
			return true
		}
	}
	if call.ToolName == "Exec" {
		var in struct {
			Program string   `json:"program"`
			Args    []string `json:"args"`
			CWD     string   `json:"cwd"`
		}
		if json.Unmarshal(call.Input, &in) == nil && strings.TrimSpace(in.Program) != "" {
			if strings.TrimSpace(in.CWD) != "" {
				return false
			}
			risk, _ := acp.ClassifyExecRiskInDir(in.Program, in.Args, workspaceRoot, "")
			if risk != tools.RiskLow {
				return false
			}
			if !bypass {
				if _, sensitive := acp.DetectSensitiveFileExec(in.Program, in.Args); sensitive {
					return false
				}
				if outside, _ := acp.DetectCrossWorkspaceExecInDir(in.Program, in.Args, workspaceRoot, ""); outside {
					return false
				}
			}
			return true
		}
	}
	return false
}

// runParallelSafeBatches runs contiguous spans where isParallel(i) is true
// concurrently (bounded to 8 workers) while executing all other items serially.
func runParallelSafeBatches(ctx context.Context, n int, isParallel func(int) bool, runOne func(int)) {
	for i := 0; i < n; {
		if ctx.Err() != nil {
			runOne(i)
			i++
			continue
		}
		if !isParallel(i) {
			runOne(i)
			i++
			continue
		}
		j := i + 1
		for j < n && isParallel(j) {
			j++
		}
		if j-i == 1 {
			runOne(i)
		} else {
			sem := make(chan struct{}, 8)
			var wg sync.WaitGroup
			for k := i; k < j; k++ {
				wg.Add(1)
				go func(idx int) {
					defer wg.Done()
					sem <- struct{}{}
					defer func() { <-sem }()
					runOne(idx)
				}(k)
			}
			wg.Wait()
		}
		i = j
	}
}

func invalidArgsOutput(toolName, reason string) tools.ToolOutput {
	return tools.ToolOutput{
		IsError: true,
		Title:   toolName + " (invalid arguments)",
		Text: fmt.Sprintf("Tool %q was NOT executed: %s. Resend the call with arguments as a single valid JSON object matching the tool's input schema.",
			toolName, reason),
	}
}

func (s *Session) recordBeforeWrite(absPath string, prev agent.DiskText) error {
	return s.cps().RecordBeforeWrite(absPath, prev)
}

func (s *Session) cancelWebCallsLocked() {
	for _, cancel := range s.webCalls {
		cancel()
	}
	clear(s.webCalls)
}

func (s *Session) webParallelGate() (bypass, webRequirePerm bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mode == "bypass", s.cfg.Web.RequirePermission || s.cfg.EffectiveRequireCommandPermission()
}

// Register atomically with the policy snapshot. Subagents share their execution
// context across parallel calls, so only update a private copy here.
func (s *Session) executeWebTool(ctx context.Context, t tools.Tool, ec *tools.ExecContext, input json.RawMessage) tools.ToolOutput {
	s.mu.Lock()
	if s.closed || !s.cfg.Web.IsEnabled() {
		s.mu.Unlock()
		return tools.ToolOutput{Title: t.Name(), IsError: true, Text: "Native web access is disabled. Do not retry via another tool."}
	}
	local := *ec
	local.Web = s.cfg.Web
	local.RequireCommandPermission = s.cfg.EffectiveRequireCommandPermission()
	local.BypassPermissions = local.BypassPermissions && s.mode == "bypass"
	run, cancel := context.WithCancel(ctx)
	if s.webCalls == nil {
		s.webCalls = make(map[context.Context]context.CancelFunc)
	}
	s.webCalls[run] = cancel
	s.mu.Unlock()
	defer func() {
		cancel()
		s.mu.Lock()
		delete(s.webCalls, run)
		s.mu.Unlock()
	}()
	out := t.Execute(run, &local, input)
	if run.Err() != nil {
		return tools.ToolOutput{Title: t.Name(), IsError: true, Text: "Web request canceled. Do not retry via another tool."}
	}
	return out
}

// runToolGated executes one tool call through the shared deterministic gate
// used by both the main loop and subagents: PreToolUse hooks (deny / ask with
// host permission), execution, then PostEdit / PostToolUse hook feedback.
func (s *Session) runToolGated(ctx context.Context, t tools.Tool, call llm.ContentPart, ec *tools.ExecContext, onStart func()) tools.ToolOutput {
	var rawMap map[string]any
	_ = json.Unmarshal(call.Input, &rawMap)
	hooks := s.currentHooks()
	dec := hooks.RunEvent(ctx, "PreToolUse", call.ToolName, rawMap)
	switch dec.Decision {
	case "allow":
	case "ask":
		if !ec.BypassPermissions && !s.confirmHookAsk(ctx, t, call, dec) {
			reason := dec.Reason
			if reason == "" {
				reason = "approval requested by hook was not granted"
			}
			return tools.ToolOutput{
				IsError:  true,
				Metadata: map[string]any{"permissionDenied": true},
				Title:    call.ToolName + " (not approved)",
				Text:     "Blocked by PreToolUse hook (approval denied): " + reason,
			}
		}
	default: // "deny" and anything unexpected fail closed
		return tools.ToolOutput{
			IsError:  true,
			Metadata: map[string]any{"permissionDenied": true},
			Title:    call.ToolName + " (blocked by hook)",
			Text:     "Blocked by PreToolUse hook: " + dec.Reason,
		}
	}

	if onStart != nil {
		onStart()
	}
	var out tools.ToolOutput
	switch t.Name() {
	case "web_search", "web_fetch":
		out = s.executeWebTool(ctx, t, ec, call.Input)
	default:
		out = t.Execute(ctx, ec, call.Input)
	}

	// PostEdit & PostToolUse hooks append deterministic feedback back into observation.
	if !out.IsError && len(out.Diffs) > 0 {
		if pd := hooks.RunEvent(ctx, "PostEdit", call.ToolName, map[string]any{"path": out.Diffs[0].Path}); pd.Feedback != "" {
			out.Text += "\n\n[PostEdit Hook]\n" + pd.Feedback
		}
	}
	if pd := hooks.RunEvent(ctx, "PostToolUse", call.ToolName, map[string]any{"isError": out.IsError, "title": out.Title}); pd.Feedback != "" {
		out.Text += "\n\n[PostToolUse Hook]\n" + pd.Feedback
	}
	return out
}

// confirmHookAsk asks the host/user to approve a tool call that a PreToolUse
// hook flagged with decision "ask". Only an explicit allow_once selection passes.
func (s *Session) confirmHookAsk(ctx context.Context, t tools.Tool, call llm.ContentPart, dec HookDecision) bool {
	rawIn, _ := json.Marshal(map[string]any{
		"hook":   "PreToolUse",
		"tool":   call.ToolName,
		"reason": dec.Reason,
		"input":  json.RawMessage(nonEmptyJSON(call.Input)),
	})
	title := fmt.Sprintf("Hook requests approval for %s", call.ToolName)
	if dec.Reason != "" {
		title += ": " + dec.Reason
	}
	res, err := s.host.RequestPermission(ctx, acp.RequestPermissionParams{
		ToolCall: acp.ToolCallSummary{
			ToolCallID: call.ToolCallID,
			Title:      title,
			Kind:       t.Kind(),
			RawInput:   rawIn,
		},
		Options: []acp.PermissionOption{
			{OptionID: "allow_once", Name: "Allow once", Kind: acp.PermissionAllowOnce},
			{OptionID: "reject_once", Name: "Reject", Kind: acp.PermissionRejectOnce},
		},
	})
	return err == nil && res.Outcome.Outcome == acp.OutcomeSelected && res.Outcome.OptionID == "allow_once"
}

func nonEmptyJSON(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 || !json.Valid(raw) {
		return json.RawMessage("null")
	}
	return raw
}
