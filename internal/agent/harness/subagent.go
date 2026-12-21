package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"dodo/internal/agent/llm"
	"dodo/internal/agent/skills"
	"dodo/internal/agent/tools"
	"dodo/internal/config"
)

// runSubagent executes a narrow, isolated child agent loop with a clean context
// window, restricted tool permissions, bounded step count, and optional fast
// provider/model routing. Nested subagents are strictly disallowed.
//
// parentMode is the mode of the turn that spawned the subagent; a subagent can
// never gain capabilities its parent does not have (verify, which may run
// commands, requires a writable workspace and a parent in code mode).
func (s *Session) runSubagent(ctx context.Context, parentMode string, req tools.SubagentRequest) (string, error) {
	return s.runSubagentTurn(ctx, "", parentMode, s.runtimeConfigSnapshot(), req, nil)
}

func (s *Session) runSubagentWithConfig(ctx context.Context, parentMode string, cfgSnap config.NativeAgentConfig, req tools.SubagentRequest) (string, error) {
	return s.runSubagentTurn(ctx, "", parentMode, cfgSnap, req, nil)
}

type SubagentResult struct {
	Status       string          `json:"status"`
	StopReason   string          `json:"stopReason"`
	Report       string          `json:"report"`
	Evidence     []string        `json:"evidence,omitempty"`
	Files        []string        `json:"files,omitempty"`
	Diagnostic   string          `json:"diagnostic,omitempty"`
	Usage        llm.Usage       `json:"usage"`
	Checks       []CheckEvidence `json:"checks,omitempty"`
	VerifyResult string          `json:"verifyResult,omitempty"` // "passed" | "failed" | ""
	VerifyCmd    string          `json:"verifyCommand,omitempty"`
	VerifyFail   string          `json:"verifyFailure,omitempty"`
	VerifyReason string          `json:"verifyReason,omitempty"`
}

func (s *Session) runSubagentTurn(ctx context.Context, turnID, parentMode string, cfgSnap config.NativeAgentConfig, req tools.SubagentRequest, result *SubagentResult) (report string, retErr error) {
	return s.runSubagentWithStop(ctx, turnID, parentMode, cfgSnap, req, result, &permissionStop{})
}

func (s *Session) runSubagentWithStop(ctx context.Context, turnID, parentMode string, cfgSnap config.NativeAgentConfig, req tools.SubagentRequest, result *SubagentResult, stop *permissionStop) (report string, retErr error) {
	role := strings.ToLower(strings.TrimSpace(req.Role))
	if role == "" {
		role = "explore"
	}
	switch role {
	case "explore", "review", "verify":
	default:
		return "", fmt.Errorf("unsupported subagent role %q", req.Role)
	}
	if role == "verify" && (!config.IsWritableMode(parentMode) || s.host.ReadOnly()) {
		return "", fmt.Errorf("subagent role \"verify\" may run commands and is only available when the parent session is in auto or bypass mode on a writable workspace (current mode: %s); use role \"explore\" or \"review\" instead", parentMode)
	}
	maxSteps := req.MaxSteps
	if maxSteps <= 0 {
		maxSteps = tools.DefaultSubagentMaxSteps
	}
	if maxSteps > tools.MaxSubagentMaxSteps {
		maxSteps = tools.MaxSubagentMaxSteps
	}

	s.mu.Lock()
	mainProvider, mainModel, mainCfg := s.provider, s.model, s.providerCfg
	subProvider := s.subagentProvider
	subModel := s.subagentModel
	parentSessionID := ""
	if s.store != nil {
		parentSessionID = s.store.SessionID()
	}
	if subProvider == nil {
		subProvider = s.provider
	}
	if strings.TrimSpace(subModel) == "" {
		subModel = s.model
	}
	s.mu.Unlock()
	if subProvider == nil || subModel == "" {
		return "", fmt.Errorf("no LLM provider/model configured for subagent")
	}

	if s.childSlots != nil {
		select {
		case s.childSlots <- struct{}{}:
			defer func() { <-s.childSlots }()
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	providerCfg, ok := cfgSnap.Providers[subProvider.ID()]
	if !ok && mainProvider != nil && subProvider.ID() == mainProvider.ID() {
		providerCfg = mainCfg
	}
	window, output := 0, 0
	if subModel == mainModel {
		window, output = cfgSnap.ContextWindow, cfgSnap.MaxOutputTokens
	}
	info := llm.ResolveModelInfoWithOverrides(subModel, providerCfg, window, output)
	inputBudget, maxOutput := effectiveBudgets(info)
	subID := fmt.Sprintf("sub-%s-%s", role, randomHex(3))
	s.emit(Event{
		Kind:         EventSubagentStart,
		TurnID:       turnID,
		SubagentID:   subID,
		SubagentRole: role,
		Title:        fmt.Sprintf("Subagent[%s] (%s)", role, subModel),
		Text:         req.Prompt,
	})

	mode := "ask"
	rolePrompt := ""
	switch role {
	case "explore":
		mode = "ask"
		rolePrompt = "You are an isolated EXPLORE subagent. Inspect the codebase thoroughly using read-only tools and return a concise, factual report citing exact file paths, line numbers, and symbol names."
	case "review":
		mode = "ask"
		rolePrompt = "You are an isolated CODE REVIEW subagent. Audit recent changes and relevant files critically for bugs, race conditions, edge cases, and missing tests. Report concrete actionable findings with file:line citations."
	case "verify":
		mode = "auto"
		if strings.EqualFold(strings.TrimSpace(parentMode), "bypass") {
			mode = "bypass"
		}
		rolePrompt = "You are an isolated VERIFICATION subagent. Inspect diagnostics and run read-only/test verification commands (do NOT edit source files). Report pass/fail results and exact failure outputs."
	}

	subReg := buildSubagentRegistry(s.registry, role)

	sysSections := []llm.SystemSection{
		{Text: rolePrompt, CachePoint: true},
		{Text: fmt.Sprintf("Workspace root: %s (OS: %s)", s.host.WorkspaceRoot(), s.host.TargetOS()), CachePoint: true},
	}
	messages := []llm.Message{
		{Role: llm.RoleUser, Parts: []llm.ContentPart{{Type: "text", Text: req.Prompt}}},
	}

	var finalText strings.Builder
	var subUsage llm.Usage
	subChecks := verification{remote: s.host.IsRemote()}
	if result == nil {
		result = &SubagentResult{}
	}
	result.Status, result.StopReason = "partial", "step_limit"
	defer func() {
		if ctx.Err() != nil {
			retErr = ctx.Err()
		}
		if retErr != nil {
			result.Status, result.StopReason = "failed", "error"
			report = retErr.Error()
			if errors.Is(retErr, context.Canceled) || errors.Is(retErr, context.DeadlineExceeded) {
				result.Status, result.StopReason = "cancelled", "cancelled"
			}
		}
		if role == "verify" {
			if len(subChecks.checks) > 0 {
				result.Checks = append([]CheckEvidence(nil), subChecks.checks...)
			}
			if f := subChecks.firstFailure(); f != "" {
				result.VerifyResult = "failed"
				result.VerifyCmd = f
				result.VerifyFail = subChecks.failures[f]
			} else if subChecks.result == "passed" {
				result.VerifyResult = "passed"
				result.VerifyCmd = subChecks.command
			} else if subChecks.reason != "" {
				result.VerifyReason = subChecks.reason
				result.VerifyCmd = subChecks.command
			}
		}
		result.Report = limitCompactionTranscript(report, 8192)
		result.Usage = subUsage
		s.emit(Event{Kind: EventSubagentDone, TurnID: turnID, SubagentID: subID, SubagentRole: role, Subagent: result, IsError: retErr != nil || result.Status == "failed", Title: fmt.Sprintf("Subagent[%s] %s (%d in / %d out)", role, result.Status, subUsage.TotalPromptTokens(), subUsage.OutputTokens), Text: report, Usage: &subUsage})
	}()
	baseSysSections := sysSections
	subAffinity := subID
	if parentSessionID != "" {
		subAffinity = parentSessionID + ":" + subID
	}
	subCacheTTL := cfgSnap.EffectivePromptCacheTTL(providerCfg)

	subMicroCutoff := 0
	var subLoadedMu sync.Mutex
	subLoaded := make(map[string]bool)
	compactSubagentHistory := func(tailBudget int) bool {
		if len(messages) <= 2 {
			return false
		}
		split := SelectCompactionSplit(messages, tailBudget)
		if split < 2 {
			split = len(messages)
		}
		// Convert token budget (~half of inputBudget) to bytes (~3 bytes/token),
		// then verify estimated tokens fit within half of inputBudget.
		byteBudget := max(256, inputBudget*3/2)
		summary := limitCompactionTranscript(BuildExtractiveFallbackSummary(messages[1:split], ""), byteBudget)
		if tokCap := max(64, inputBudget/2); llm.EstimateTokens(summary) > tokCap {
			summary = limitCompactionTranscript(summary, max(128, 2*tokCap-1))
		}
		// Merge original task + compacted summary into a single RoleUser message
		// so Anthropic does not merge two adjacent user turns into one cache bucket.
		mergedText := req.Prompt + "\n\n[Subagent Context Compacted]\n" + summary
		compacted := []llm.Message{
			{Role: llm.RoleUser, Parts: []llm.ContentPart{{Type: "text", Text: mergedText}}},
		}
		if split < len(messages) {
			compacted = append(compacted, messages[split:]...)
		}
		messages = compacted
		subMicroCutoff = 0
		subLoadedMu.Lock()
		clear(subLoaded)
		subLoadedMu.Unlock()
		return true
	}

	request := func(sections []llm.SystemSection, specs []llm.ToolSpec) llm.StreamRequest {
		r := llm.StreamRequest{
			Model:           subModel,
			SystemSections:  sections,
			Messages:        messages,
			Tools:           specs,
			MaxOutputTokens: maxOutput,
			ReasoningEffort: "low",
			SessionAffinity: subAffinity,
			CacheTTL:        subCacheTTL,
		}
		if subMicroCutoff > 0 && subMicroCutoff < len(messages) {
			r.Messages, _ = MicroCompactUpTo(messages, subMicroCutoff)
		}
		if len(messages) > 2 && llm.EstimateMessagesTokens(r) > inputBudget {
			candCutoff := max(1, len(messages)-2)
			pruned, count := MicroCompactUpTo(messages, candCutoff)
			if count > 0 {
				r.Messages = pruned
				subMicroCutoff = candCutoff
			}
			if llm.EstimateMessagesTokens(r) > inputBudget {
				if compactSubagentHistory(inputBudget / 3) {
					r.Messages = messages
				}
			}
		}
		return r
	}
	streamRetries := 0
	overflowTrimmed := false
	doom := &DoomLoopDetector{}
	finished := false
	budgetPaused := false
	maxCostUSD := func() float64 {
		return s.effectiveMaxCostUSD()
	}
	for step := 1; step <= maxSteps; step++ {
		if reason := stop.reason.Load(); reason != nil {
			result.Status, result.StopReason, result.Diagnostic = "failed", "permission_denied", *reason
			return *reason, nil
		}
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if s.costBudgetExceeded(maxCostUSD()) {
			budgetPaused = true
			break
		}
		var assistantText strings.Builder
		var aParts, pendingCalls []llm.ContentPart
		var text strings.Builder
		flush := func() {
			if text.Len() > 0 {
				aParts = append(aParts, llm.ContentPart{Type: "text", Text: text.String()})
				text.Reset()
			}
		}
		var argErrs []string
		stepSys, stepTools := s.applyWebPolicy(append([]llm.SystemSection(nil), baseSysSections...), subReg.SpecsForMode(mode, false))
		u, stopReason, err := subProvider.Stream(ctx, request(stepSys, stepTools), func(ev llm.StreamEvent) {
			switch ev.Kind {
			case llm.EventTextDelta:
				assistantText.WriteString(ev.Text)
				text.WriteString(ev.Text)
			case llm.EventThinkingBlockDone:
				if b := thinkingBlockPart(ev); b != nil {
					flush()
					aParts = append(aParts, *b)
				}
			case llm.EventToolCallDone:
				if duplicateToolCall(pendingCalls, ev.ToolCallID) {
					return
				}
				flush()
				call := toolUsePart(ev)
				aParts = append(aParts, call)
				pendingCalls = append(pendingCalls, call)
				argErrs = append(argErrs, invalidArgsReason(ev))
			}
		})
		subUsage.Add(u)
		s.recordSubagentUsage(u)
		if err != nil && ctx.Err() == nil && errors.Is(err, llm.ErrContextOverflow) && !overflowTrimmed && len(messages) > 2 {
			overflowTrimmed = true
			if compactSubagentHistory(inputBudget / 6) {
				step--
				continue
			}
		}
		if err != nil && ctx.Err() == nil && isRetryableStreamError(err) && streamRetries < maxStreamRetries {
			streamRetries++
			if sleepCtx(ctx, streamRetryDelay(err, streamRetries)) {
				step--
				continue
			}
		}
		if err != nil {
			return "", err
		}
		streamRetries = 0

		flush()
		messages = append(messages, llm.Message{Role: llm.RoleAssistant, Parts: aParts})

		if len(pendingCalls) == 0 || stopReason != "tool_use" {
			finalText.WriteString(assistantText.String())
			result.StopReason = stopReason
			if len(pendingCalls) == 0 && stopReason == "end_turn" && strings.TrimSpace(assistantText.String()) != "" {
				result.Status = "completed"
			} else if stopReason == "refusal" || assistantText.Len() == 0 {
				result.Status = "failed"
			}
			finished = true
			break
		}

		liveCfg := s.runtimeConfigSnapshot()
		bypass := strings.EqualFold(strings.TrimSpace(parentMode), "bypass") && strings.EqualFold(strings.TrimSpace(s.Mode()), "bypass")
		stepMode := mode
		if !bypass && stepMode == "bypass" {
			stepMode = "auto"
		}
		sensPolicy := cfgSnap.EffectiveSensitiveFilePolicy()
		reqPerm := liveCfg.EffectiveRequireCommandPermission()
		if bypass {
			sensPolicy = "allow"
			reqPerm = false
		}
		visibleMsgs := messages
		if subMicroCutoff > 0 && subMicroCutoff < len(messages) {
			visibleMsgs, _ = MicroCompactUpTo(messages, subMicroCutoff)
		}
		batchLoaded := make(map[string]bool)
		ec := &tools.ExecContext{
			Host:                     s.host,
			Mode:                     stepMode,
			AgentName:                s.agentName + " (" + role + ")",
			ScratchDir:               s.scratchDir,
			AllowedReadRoots:         s.skillAllowedReadRoots(ctx),
			SensitiveFilePolicy:      sensPolicy,
			RequireCommandPermission: reqPerm,
			BypassPermissions:        bypass,
			SandboxCommands:          cfgSnap.SandboxCommands,
			AllowSubagent:            false,
			RecordWritten:            s.cps().RecordWritten,
			LoadSkill: func(c context.Context, name string) (string, error) {
				sk, err := s.resolveSkillForModel(c, name)
				if err != nil {
					return "", err
				}
				subLoadedMu.Lock()
				already := batchLoaded[sk.ID] || (subLoaded[sk.ID] && hasActiveSkillInMessages(visibleMsgs, 0, sk.ID))
				if !already {
					batchLoaded[sk.ID] = true
					subLoaded[sk.ID] = true
				}
				subLoadedMu.Unlock()
				if already {
					return skills.FormatAlreadyLoadedSkill(sk), nil
				}
				loaded, err := skills.LoadBody(c, s.host.Backend(), sk)
				if err != nil {
					subLoadedMu.Lock()
					delete(batchLoaded, sk.ID)
					delete(subLoaded, sk.ID)
					subLoadedMu.Unlock()
					return "", err
				}
				return skills.FormatLoadedSkill(loaded), nil
			},
		}
		webPerm := liveCfg.Web.RequirePermission || reqPerm
		outputs := make([]tools.ToolOutput, len(pendingCalls))
		runParallelSafeBatches(ctx, len(pendingCalls), func(ci int) bool {
			return isParallelSafeToolCall(subReg, pendingCalls[ci], argErrs[ci], s.host.WorkspaceRoot(), bypass, webPerm)
		}, func(ci int) {
			call := pendingCalls[ci]
			t, ok := subReg.Get(call.ToolName)
			var out tools.ToolOutput
			if stop.reason.Load() != nil {
				return
			}
			if ctx.Err() != nil {
				out = tools.ToolOutput{IsError: true, Text: "cancelled"}
			} else if argErrs[ci] != "" {
				out = invalidArgsOutput(call.ToolName, argErrs[ci])
			} else if !ok {
				out = tools.ToolOutput{IsError: true, Text: fmt.Sprintf("tool %q not allowed for subagent role %q", call.ToolName, role)}
			} else {
				// Same deterministic PreToolUse/PostToolUse hook gate as the main loop.
				out = s.runToolGated(ctx, t, call, ec, nil)
			}
			outputs[ci] = out
			stop.observe(out)
		})
		if reason := stop.reason.Load(); reason != nil {
			result.Status, result.StopReason, result.Diagnostic = "failed", "permission_denied", *reason
			return *reason, nil
		}
		resultParts := make([]llm.ContentPart, 0, len(pendingCalls))
		doomHalt := false
		for ci, call := range pendingCalls {
			out := outputs[ci]
			if out.IsError {
				result.Diagnostic = safeUTF8Suffix(out.Text, 512)
			}
			if len(result.Evidence) < 12 {
				var arg struct {
					Path string `json:"file_path"`
				}
				_ = json.Unmarshal(call.Input, &arg)
				if arg.Path != "" {
					result.Files = append(result.Files, safeUTF8Prefix(arg.Path, 128))
				}
				result.Evidence = append(result.Evidence, fmt.Sprintf("%s error=%t %s", call.ToolName, out.IsError, safeUTF8Prefix(out.Text, 100)))
			}
			t, ok := subReg.Get(call.ToolName)
			if role == "verify" && ctx.Err() == nil && argErrs[ci] == "" && ok {
				switch call.ToolName {
				case "Bash", "Exec", "PowerShell":
					subChecks.observe(out)
				}
			}
			nudge, halt := doom.ObserveCall(call.ToolName, call.Input, ok && t.ReadOnly(), len(out.Diffs) > 0, out.IsError, out.Text)
			if nudge != "" {
				out.Text += "\n\n" + nudge
			}
			if halt {
				doomHalt = true
			}
			resultParts = append(resultParts, llm.ContentPart{
				Type:       "tool_result",
				ToolCallID: call.ToolCallID,
				ToolName:   call.ToolName,
				Text:       out.Text,
				IsError:    out.IsError,
				Images:     out.Images,
			})
		}
		messages = append(messages, llm.Message{Role: llm.RoleTool, Parts: resultParts})
		if doomHalt {
			result.StopReason = "loop_guard"
			break
		}
	}

	// Graceful wrap-up (as in pi-subagents): when the step budget or a loop
	// guardrail ends the loop mid-investigation, ask once more without tools so
	// the evidence gathered so far is summarized instead of being discarded.
	// Skip the wrap-up call if the shared per-turn cost budget is already spent.
	if !finished && !budgetPaused && strings.TrimSpace(finalText.String()) == "" && ctx.Err() == nil && !s.costBudgetExceeded(maxCostUSD()) {
		messages = append(messages, llm.Message{Role: llm.RoleUser, Parts: []llm.ContentPart{{Type: "text", Text: subagentWrapUpPrompt}}})
		var wrapText strings.Builder
		wrapSys, _ := s.applyWebPolicy(append([]llm.SystemSection(nil), baseSysSections...), nil)
		u, _, err := subProvider.Stream(ctx, request(wrapSys, nil), func(ev llm.StreamEvent) {
			if ev.Kind == llm.EventTextDelta {
				wrapText.WriteString(ev.Text)
			}
		})
		subUsage.Add(u)
		s.recordSubagentUsage(u)
		if err != nil {
			result.Diagnostic = safeUTF8Prefix(err.Error(), 512)
			result.StopReason = "wrap_error"
		} else {
			finalText.WriteString(wrapText.String())
		}
	}

	if budgetPaused || (!finished && finalText.Len() == 0 && s.costBudgetExceeded(maxCostUSD())) {
		result.Status, result.StopReason = "budget_exceeded", "cost_limit"
	}
	report = strings.TrimSpace(finalText.String())
	if report == "" {
		if budgetPaused || s.costBudgetExceeded(maxCostUSD()) {
			report = fmt.Sprintf("Subagent[%s] paused: reached maxCostUSDPerTurn budget ($%.2f).", role, maxCostUSD())
		} else {
			report = fmt.Sprintf("Subagent[%s] reached its step limit (%d) without a final summary.", role, maxSteps)
		}
	}
	return report, nil
}

// subagentWrapUpPrompt forces a final tool-free report when a subagent runs out
// of steps or trips a loop guardrail.
const subagentWrapUpPrompt = "Your step budget for this delegated task is exhausted (or you were repeating yourself). Do NOT call any more tools. Write your final report now based only on the evidence you already gathered: concrete findings with file:line citations, what you verified, and any open gaps or uncertainties the parent agent should follow up on."

// subagentDeniedTools are never exposed to subagents even if they report ReadOnly.
var subagentDeniedTools = map[string]bool{
	"Edit":              true,
	"MultiEdit":         true,
	"Write":             true,
	"BashProcess":       true,
	"Inbox":             true,
	"spawn_subagent":    true,
	"update_plan":       true,
	"load_skill":        true,
	"mcp_tool_search":   true,
	"mcp_read_resource": true,
	"SystemInfo":        true,
}

// buildSubagentRegistry builds a strict WHITELIST registry for a subagent role:
// only built-in tools reporting ReadOnly()==true, plus Bash for the
// verify role (callers must have already authorized verify). MCP tools, edits,
// plan updates, and nested subagents are never included.
func buildSubagentRegistry(parent *tools.Registry, role string) *tools.Registry {
	subReg := tools.NewRegistry()
	for _, spec := range parent.SpecsForMode("auto", true) {
		t, ok := parent.Get(spec.Name)
		if !ok {
			continue
		}
		name := t.Name()
		if strings.HasPrefix(name, "mcp__") || subagentDeniedTools[name] {
			continue
		}
		if name == "Bash" {
			if role == "verify" {
				subReg.Register(t)
			}
			continue
		}
		if t.ReadOnly() {
			subReg.Register(t)
		}
	}
	return subReg
}

// recordSubagentUsage records subagent token usage in session telemetry and
// charges its estimated cost to the shared parent turn budget.
func (s *Session) recordSubagentUsage(u llm.Usage) {
	s.persistAdditionalUsage("subagent", u)
	s.recordUsage(u, 0)
	s.turnCostNano.Add(u.EstimatedCostNano)
}
