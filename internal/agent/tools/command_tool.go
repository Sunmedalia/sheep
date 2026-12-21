package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/x/ansi"

	"dodo/internal/acp"
	"dodo/internal/agent"
)

// CommandRisk classifies shell command blast radius for deterministic approval policy.
// The classifier lives in internal/acp so approval memory can enforce the same rules.
type CommandRisk = acp.CommandRisk

const (
	RiskLow    = acp.RiskLow
	RiskMedium = acp.RiskMedium
	RiskHigh   = acp.RiskHigh
)

// ClassifyCommandRisk inspects a shell command string conservatively.
func ClassifyCommandRisk(command string) (CommandRisk, string) {
	return acp.ClassifyCommandRisk(command)
}

// BashTool executes workspace shell commands via HostEnv (local & Remote-SSH).
type BashTool struct{}
type commandInput struct {
	Command    string `json:"command"`
	CWD        string `json:"cwd"`
	TimeoutMs  int    `json:"timeout"`
	Background bool   `json:"background"`
	program    string
	args       []string
	script     bool
	rawScript  string
}

func (BashTool) Name() string   { return "Bash" }
func (BashTool) Kind() string   { return "execute" }
func (BashTool) ReadOnly() bool { return false }
func (BashTool) Description() string {
	return "Run a shell command in the workspace root (or an optional cwd; external cwd requires bypass mode). Long output is head/tail truncated with the full text saved to a file you can Read. Set background=true to start a long-running process (dev server, watcher) managed via BashProcess."
}
func (BashTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"command":{"type":"string"},"cwd":{"type":"string","description":"Optional working directory (default workspace root; external cwd requires bypass mode)"},"timeout":{"type":"integer","description":"Timeout in ms (default 120000, max 600000)"},"background":{"type":"boolean","description":"Run in background (for dev servers/watchers) and return process_id/log_path immediately; inspect or stop with BashProcess"}},"required":["command"]}`)
}

func (BashTool) Execute(ctx context.Context, ec *ExecContext, raw json.RawMessage) ToolOutput {
	var in commandInput
	if err := json.Unmarshal(raw, &in); err != nil || strings.TrimSpace(in.Command) == "" {
		return ToolOutput{IsError: true, Text: "Bash requires non-empty \"command\"."}
	}
	return runCommand(ctx, ec, in)
}
func runCommand(ctx context.Context, ec *ExecContext, in commandInput) ToolOutput {
	if ec.Host.ReadOnly() {
		return ToolOutput{IsError: true, Title: "Run: " + in.Command, Text: "Bash is unavailable: the workspace is read-only (untrusted). Ask the user to trust the folder first."}
	}
	// Read-only modes (ask, plan; legacy review -> ask) strictly forbid shell execution
	// so PathGuard and SensitiveFilePolicy cannot be bypassed via shell arguments or side effects.
	if m := strings.ToLower(strings.TrimSpace(ec.Mode)); m == "ask" || m == "plan" || m == "review" {
		if m == "review" {
			m = "ask"
		}
		return ToolOutput{
			IsError: true,
			Title:   "Blocked in " + m + " mode: " + in.Command,
			Text:    fmt.Sprintf("Bash is disabled in %s mode (strictly read-only). Use ListDir, Outline, Read, Glob, Grep or spawn_subagent, or switch to Auto mode (/auto).", m),
		}
	}
	cwd := ec.Host.WorkspaceRoot()
	cwdOutside := false
	if strings.TrimSpace(in.CWD) != "" {
		resolvedCWD, err := ec.Host.PathGuard().ResolveDir(ctx, in.CWD)
		if err != nil && errors.Is(err, acp.ErrPathOutsideWorkspace) && canAccessOutsideWorkspace(ec) {
			extCWD, isOut, extErr := ec.Host.PathGuard().ResolveDirExternal(ctx, in.CWD)
			if extErr == nil {
				resolvedCWD = extCWD
				cwdOutside = isOut
				err = nil
			}
		}
		if err != nil {
			return ToolOutput{
				IsError:  true,
				Metadata: pathPolicyMetadata(err),
				Title:    "Bash cwd denied: " + in.CWD,
				Text:     fmt.Sprintf("Bash cwd denied: %v", err),
			}
		}
		cwd = resolvedCWD
	}

	if !ec.BypassPermissions {
		if denied := reviewBashCommand(ctx, ec, in, cwd); denied != nil {
			return *denied
		}
	}

	timeout := time.Duration(in.TimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = 120 * time.Second
	}
	timeout = min(timeout, 600*time.Second)

	const streamTailThrottle = 80 * time.Millisecond
	var (
		tailMu       sync.Mutex
		tailBuf      strings.Builder
		lastTailEmit time.Time
		lastTailText string
		tailDirty    bool
	)
	emitTailLocked := func(force bool) {
		if ec.OnStreamTail == nil || !tailDirty {
			return
		}
		now := time.Now()
		if !force && !lastTailEmit.IsZero() && now.Sub(lastTailEmit) < streamTailThrottle {
			return
		}
		tail := lastNLines(collapseCarriageReturns(ansi.Strip(tailBuf.String())), 6)
		tailDirty = false
		if tail == lastTailText {
			return
		}
		lastTailEmit = now
		lastTailText = tail
		ec.OnStreamTail(tail)
	}

	// Bypass skips approval, but neither command arguments nor an external
	// working directory grant additional sandbox write access.
	req := agent.CommandRequest{Program: in.program, Args: in.args,
		Command:               in.Command,
		CWD:                   cwd,
		Sandbox:               ec.SandboxCommands,
		AllowOutsideWorkspace: cwdOutside,
		SpillDir:              ec.ScratchDir,
	}
	if in.Background {
		if ec.BgProcs == nil {
			return ToolOutput{
				IsError: true,
				Title:   "Run (bg): " + in.Command,
				Text:    "Background process execution is unavailable in this session.",
			}
		}
		info, err := ec.BgProcs.Start(ctx, req)
		if err != nil {
			return ToolOutput{
				IsError: true,
				Title:   "Run (bg): " + in.Command,
				Text:    fmt.Sprintf("Failed to start background process: %v", err),
			}
		}
		return formatBgProcessOutput("Started background process", info)
	}
	req.Timeout = timeout
	req.OutputCap = 512 * 1024
	res, err := ec.Host.RunHostCommand(ctx, req, func(chunk []byte) {
		if ec.OnStreamTail == nil || len(chunk) == 0 {
			return
		}
		tailMu.Lock()
		tailBuf.Write(chunk)
		if tailBuf.Len() > 4096 {
			s := validUTF8Suffix(tailBuf.String(), 2048)
			tailBuf.Reset()
			tailBuf.WriteString(s)
		}
		tailDirty = true
		emitTailLocked(false)
		tailMu.Unlock()
	})
	tailMu.Lock()
	emitTailLocked(true)
	tailMu.Unlock()
	if err != nil {
		errText := fmt.Sprintf("Command failed to start: %v", err)
		if cleanOut := strings.TrimSpace(ansi.Strip(res.Output)); cleanOut != "" {
			errText += "\n\nOutput:\n" + cleanOut
		}
		return ToolOutput{
			IsError: true,
			Title:   "Run: " + in.Command,
			Text:    errText,
		}
	}

	cleanOut := collapseCarriageReturns(ansi.Strip(res.Output))
	shaped, spill := ShapeOutputWithSpill(cleanOut, res.SpillPath, ec.ScratchDir, "cmd", 16*1024)
	var sb strings.Builder
	fmt.Fprintf(&sb, "Command: %s\nExit code: %d (elapsed: %s", compactCommandHeader(in.Command), res.ExitCode, res.Duration.Round(time.Millisecond))
	if res.Signal != "" {
		fmt.Fprintf(&sb, ", terminated by signal: %s", res.Signal)
	}
	if res.TimedOut {
		sb.WriteString(", TIMED OUT")
	}
	if res.Truncated {
		fmt.Fprintf(&sb, ", TRUNCATED: %d bytes total, %d omitted from middle", res.TotalBytes, res.OmittedBytes)
	}
	sb.WriteString(")\n")
	if res.SandboxWarning != "" {
		fmt.Fprintf(&sb, "Warning: %s\n", res.SandboxWarning)
	}
	if res.Truncated && spill != "" && !strings.Contains(shaped, spill) {
		fmt.Fprintf(&sb, "Full raw output saved to %s (search with Grep path=%s pattern=... or page with Read file_path=%s offset=N)\n", spill, spill, spill)
	}
	if res.SpillTruncated && spill != "" {
		fmt.Fprintf(&sb, "Note: raw spill file %s reached the 32 MiB cap; later bytes beyond 32 MiB were not written to disk (tail is still preserved below).\n", spill)
	}
	if strings.TrimSpace(shaped) != "" {
		sb.WriteString("\nOutput:\n")
		sb.WriteString(shaped)
	} else {
		sb.WriteString("\n(no output)")
	}
	meta := map[string]any{
		"executedCommand": in.Command,
		"cwd":             cwd,
		"exitCode":        res.ExitCode,
		"timedOut":        res.TimedOut,
		"truncated":       res.Truncated,
	}
	title := fmt.Sprintf("Run: %s (exit %d)", in.Command, res.ExitCode)
	if res.Signal != "" {
		meta["signal"] = res.Signal
		title = fmt.Sprintf("Run: %s (signal %s)", in.Command, res.Signal)
	}
	if res.SpillTruncated {
		meta["spillTruncated"] = true
	}
	if res.TotalBytes > 0 {
		meta["totalBytes"] = res.TotalBytes
	}
	if res.OmittedBytes > 0 {
		meta["omittedBytes"] = res.OmittedBytes
	}
	if res.SandboxWarning != "" {
		meta["sandboxWarning"] = res.SandboxWarning
	}
	return ToolOutput{
		Metadata:  meta,
		IsError:   res.ExitCode != 0 || res.TimedOut || res.Signal != "",
		Title:     title,
		Text:      sb.String(),
		TermTail:  lastNLines(cleanOut, 8),
		SpillPath: spill,
	}
}

func reviewBashCommand(ctx context.Context, ec *ExecContext, in commandInput, cwd string) *ToolOutput {
	command := in.Command
	localCWD := cwd
	if ec.Host.IsRemote() {
		localCWD = ""
	}
	var (
		risk             CommandRisk
		reason           string
		isCrossWorkspace bool
		xwsReason        string
		sensPath         string
		hasSens          bool
	)
	switch {
	case in.script:
		exe := filepath.Base(strings.TrimSpace(in.program))
		if exe == "" || exe == "." {
			exe = "powershell.exe"
		}
		psArgs := []string{"-NoProfile", "-NonInteractive", "-Command", in.rawScript}
		risk = RiskHigh
		reason = "PowerShell script execution requires explicit approval"
		isCrossWorkspace, xwsReason = acp.DetectCrossWorkspaceExecInDir(exe, psArgs, ec.Host.WorkspaceRoot(), cwd)
		if ec.SensitiveFilePolicy != "allow" {
			sensPath, hasSens = acp.DetectSensitiveFileExec(exe, psArgs)
		}
	case in.program != "":
		risk, reason = acp.ClassifyExecRiskInDir(in.program, in.args, ec.Host.WorkspaceRoot(), localCWD)
		isCrossWorkspace, xwsReason = acp.DetectCrossWorkspaceExecInDir(in.program, in.args, ec.Host.WorkspaceRoot(), cwd)
		if ec.SensitiveFilePolicy != "allow" {
			sensPath, hasSens = acp.DetectSensitiveFileExec(in.program, in.args)
		}
	default:
		risk, reason = acp.ClassifyCommandRiskInDir(command, ec.Host.WorkspaceRoot(), localCWD)
		isCrossWorkspace, xwsReason = acp.DetectCrossWorkspaceCommandInDir(command, ec.Host.WorkspaceRoot(), cwd)
		if ec.SensitiveFilePolicy != "allow" {
			sensPath, hasSens = acp.DetectSensitiveFileCommand(command)
		}
	}

	// Enforce SensitiveFilePolicy on Bash/Exec/PowerShell commands so `cat .env` / `findstr`
	// cannot silently bypass Read/Grep sensitive-file controls as RiskLow.
	sensitiveFile := ""
	if hasSens {
		if ec.SensitiveFilePolicy == "block" {
			return &ToolOutput{
				IsError:  true,
				Metadata: map[string]any{"permissionDenied": true},
				Title:    "Bash blocked (sensitive file): " + sensPath,
				Text:     fmt.Sprintf("Command references sensitive file %s, which is blocked by sensitiveFilePolicy=block.", sensPath),
			}
		}
		sensitiveFile = sensPath
	}

	if in.script || isCrossWorkspace || sensitiveFile != "" {
		risk = RiskHigh
	}
	if risk != RiskHigh && (!ec.RequireCommandPermission || risk == RiskLow) {
		return nil
	}

	rawPayload := map[string]any{"command": command, "cwd": cwd, "risk": risk.String()}
	var reasons []string
	if reason != "" {
		reasons = append(reasons, reason)
	}
	if sensitiveFile != "" {
		rawPayload["sensitive_file"] = sensitiveFile
		reasons = append(reasons, "references sensitive file: "+sensitiveFile)
	}
	if isCrossWorkspace {
		rawPayload["cross_workspace"] = true
		rawPayload["cross_workspace_reason"] = xwsReason
		reasons = append(reasons, "cross-workspace: "+xwsReason)
	}
	rawPayload["reason"] = strings.Join(reasons, "; ")
	rawIn, _ := json.Marshal(rawPayload)
	opts := []acp.PermissionOption{
		{OptionID: "allow_once", Name: "Allow once", Kind: acp.PermissionAllowOnce},
	}
	// High-risk, sensitive-file, and cross-workspace commands never allow
	// persistent allow_always so each execution is explicitly reviewed.
	if risk != RiskHigh {
		opts = append(opts, acp.PermissionOption{
			OptionID: "allow_always",
			Name:     "Allow always (this exact command)",
			Kind:     acp.PermissionAllowAlways,
		})
	}
	opts = append(opts, acp.PermissionOption{
		OptionID: "reject_once",
		Name:     "Reject",
		Kind:     acp.PermissionRejectOnce,
	})
	toolCallID := "native-cmd-" + sanitizeTag(command)
	title := fmt.Sprintf("Run [%s]: %s", strings.ToUpper(risk.String()), command)
	if isCrossWorkspace {
		toolCallID = "native-xws-cmd-" + sanitizeTag(command)
		title = fmt.Sprintf("Cross-workspace Run [%s]: %s", strings.ToUpper(risk.String()), command)
	} else if sensitiveFile != "" {
		toolCallID = "native-sensitive-cmd-" + sanitizeTag(command)
		title = fmt.Sprintf("Run sensitive file command (%s): %s", sensitiveFile, command)
	}
	perm, perr := ec.Host.RequestPermission(ctx, acp.RequestPermissionParams{
		ToolCall: acp.ToolCallSummary{
			ToolCallID: toolCallID,
			Title:      title,
			Kind:       "execute",
			RawInput:   rawIn,
		},
		Options: opts,
	})
	if perr != nil || perm.Outcome.Outcome != acp.OutcomeSelected || strings.HasPrefix(perm.Outcome.OptionID, "reject") {
		meta := map[string]any{"rejectedCommand": command}
		if isCrossWorkspace {
			meta["crossWorkspace"] = true
		}
		return &ToolOutput{
			IsError:  true,
			Metadata: meta,
			Title:    "Command rejected: " + command,
			Text:     "Command execution was rejected by the user. Stop and ask the user before proceeding. Do not retry through another tool or path.",
		}
	}
	return nil
}

func collapseCarriageReturns(s string) string {
	if !strings.ContainsRune(s, '\r') {
		return s
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	if !strings.ContainsRune(s, '\r') {
		return s
	}
	var sb strings.Builder
	sb.Grow(len(s))
	rest := s
	for {
		nl := strings.IndexByte(rest, '\n')
		var line string
		hasNL := nl >= 0
		if hasNL {
			line = rest[:nl]
			rest = rest[nl+1:]
		} else {
			line = rest
			rest = ""
		}
		if strings.ContainsRune(line, '\r') {
			parts := strings.Split(line, "\r")
			chosen := ""
			for i := len(parts) - 1; i >= 0; i-- {
				if parts[i] != "" {
					chosen = parts[i]
					break
				}
			}
			sb.WriteString(chosen)
		} else {
			sb.WriteString(line)
		}
		if hasNL {
			sb.WriteByte('\n')
		}
		if rest == "" {
			break
		}
	}
	return sb.String()
}

func compactCommandHeader(cmd string) string {
	norm := strings.TrimSpace(strings.ReplaceAll(cmd, "\r\n", "\n"))
	if !strings.ContainsRune(norm, '\n') {
		if len(norm) <= 140 {
			return norm
		}
		return validUTF8Prefix(norm, 136) + "..."
	}
	lines := strings.Split(norm, "\n")
	first := ""
	for _, l := range lines {
		if t := strings.TrimSpace(l); t != "" {
			first = t
			break
		}
	}
	if len(first) > 120 {
		first = validUTF8Prefix(first, 116) + "..."
	}
	return fmt.Sprintf("%s ... (%d lines)", first, len(lines))
}

func lastNLines(s string, n int) string {
	if s == "" || n <= 0 {
		return ""
	}
	lines := strings.Split(strings.TrimRight(strings.ReplaceAll(s, "\r\n", "\n"), "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// BashProcessTool manages session-scoped background processes started via
// Bash(background=true): list, inspect status, read log tail, or stop them.
type BashProcessTool struct{}

func (BashProcessTool) Name() string   { return "BashProcess" }
func (BashProcessTool) Kind() string   { return "execute" }
func (BashProcessTool) ReadOnly() bool { return false }
func (BashProcessTool) Description() string {
	return "Manage background processes started with Bash(background=true): list active/completed processes, check status, read recent output logs, or stop a running process."
}
func (BashProcessTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"action":{"type":"string","enum":["list","status","logs","stop"],"description":"Operation to perform"},"process_id":{"type":"string","description":"Background process ID (e.g. bg-1); required for status, logs, stop"},"tail_lines":{"type":"integer","description":"Number of recent log lines to return for action=logs (default 80, max 500)"}},"required":["action"]}`)
}

func (BashProcessTool) Execute(_ context.Context, ec *ExecContext, raw json.RawMessage) ToolOutput {
	var in struct {
		Action    string `json:"action"`
		ProcessID string `json:"process_id"`
		TailLines int    `json:"tail_lines"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return ToolOutput{IsError: true, Text: `BashProcess requires "action" ("list", "status", "logs", or "stop").`}
	}
	if ec.Host.ReadOnly() {
		return ToolOutput{IsError: true, Title: "BashProcess", Text: "BashProcess is unavailable: the workspace is read-only."}
	}
	if m := strings.ToLower(strings.TrimSpace(ec.Mode)); m == "ask" || m == "plan" || m == "review" {
		if m == "review" {
			m = "ask"
		}
		return ToolOutput{IsError: true, Title: "BashProcess", Text: fmt.Sprintf("BashProcess is disabled in %s mode (read-only).", m)}
	}
	if ec.BgProcs == nil {
		return ToolOutput{IsError: true, Title: "BashProcess", Text: "Background process manager is unavailable in this session."}
	}

	action := strings.ToLower(strings.TrimSpace(in.Action))
	switch action {
	case "list":
		items := ec.BgProcs.List()
		if len(items) == 0 {
			return ToolOutput{Title: "BashProcess list", Text: "No background processes have been started in this session."}
		}
		var sb strings.Builder
		for _, info := range items {
			state := "running"
			if !info.Running {
				state = fmt.Sprintf("exited(%d)", info.ExitCode)
			}
			fmt.Fprintf(&sb, "- %s [%s] pid=%d cmd=%q", info.ID, state, info.PID, info.Command)
			if info.LogPath != "" {
				fmt.Fprintf(&sb, " log=%s", info.LogPath)
			}
			sb.WriteByte('\n')
		}
		return ToolOutput{Title: fmt.Sprintf("BashProcess list (%d)", len(items)), Text: strings.TrimRight(sb.String(), "\n")}
	case "status":
		if strings.TrimSpace(in.ProcessID) == "" {
			return ToolOutput{IsError: true, Text: `BashProcess action="status" requires "process_id".`}
		}
		info, err := ec.BgProcs.Status(in.ProcessID)
		if err != nil {
			return ToolOutput{IsError: true, Title: "BashProcess status", Text: err.Error()}
		}
		return formatBgProcessOutput("Status for", info)
	case "logs":
		if strings.TrimSpace(in.ProcessID) == "" {
			return ToolOutput{IsError: true, Text: `BashProcess action="logs" requires "process_id".`}
		}
		info, err := ec.BgProcs.Logs(in.ProcessID, in.TailLines)
		if err != nil {
			return ToolOutput{IsError: true, Title: "BashProcess logs", Text: err.Error()}
		}
		return formatBgProcessOutput("Logs for", info)
	case "stop":
		if strings.TrimSpace(in.ProcessID) == "" {
			return ToolOutput{IsError: true, Text: `BashProcess action="stop" requires "process_id".`}
		}
		info, err := ec.BgProcs.Stop(in.ProcessID)
		if err != nil {
			return ToolOutput{IsError: true, Title: "BashProcess stop", Text: err.Error()}
		}
		return formatBgProcessOutput("Stopped", info)
	default:
		return ToolOutput{IsError: true, Text: fmt.Sprintf("Unknown BashProcess action %q; expected list, status, logs, or stop.", in.Action)}
	}
}

func formatBgProcessOutput(verb string, info agent.BackgroundProcessInfo) ToolOutput {
	state := "running"
	if !info.Running {
		state = fmt.Sprintf("exited (code %d)", info.ExitCode)
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s %s: %s\n", verb, info.ID, state)
	fmt.Fprintf(&sb, "PID: %d | CWD: %s\n", info.PID, info.CWD)
	fmt.Fprintf(&sb, "Command: %s\n", info.Command)
	if info.LogPath != "" {
		fmt.Fprintf(&sb, "Log file: %s (inspect with Read if needed)\n", info.LogPath)
	}
	if info.SandboxWarning != "" {
		fmt.Fprintf(&sb, "Warning: %s\n", info.SandboxWarning)
	}
	cleanTail := collapseCarriageReturns(ansi.Strip(info.Tail))
	if strings.TrimSpace(cleanTail) != "" {
		sb.WriteString("\nRecent output:\n")
		sb.WriteString(cleanTail)
	} else {
		sb.WriteString("\n(no output yet)")
	}
	meta := map[string]any{
		"processId": info.ID,
		"pid":       info.PID,
		"running":   info.Running,
		"exitCode":  info.ExitCode,
	}
	if info.SandboxWarning != "" {
		meta["sandboxWarning"] = info.SandboxWarning
	}
	isErr := !info.Running && info.ExitCode != 0 && verb == "Started background process"
	return ToolOutput{
		IsError:   isErr,
		Metadata:  meta,
		Title:     fmt.Sprintf("%s %s (%s)", verb, info.ID, state),
		Text:      sb.String(),
		TermTail:  lastNLines(cleanTail, 8),
		SpillPath: info.LogPath,
	}
}
