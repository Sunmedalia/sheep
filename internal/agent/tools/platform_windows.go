package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"runtime"
	"strings"

	"dodo/internal/agent"
	"golang.org/x/sys/windows"
)

func RegisterLinuxTools(*Registry) {}

func RegisterWindowsTools(r *Registry) {
	if !r.standard {
		return
	}
	r.Register(SystemInfoTool{registry: r})
	if _, ok := r.Get("Read"); ok {
		r.RegisterDeferred(ReadManyTool{})
		r.RegisterDeferred(FileInfoTool{})
	}
	if _, ok := r.Get("Bash"); ok {
		r.RegisterDeferred(ExecTool{})
		r.RegisterDeferred(PowerShellTool{})
	}
}

type ExecTool struct{ BashTool }

func (ExecTool) Name() string { return "Exec" }
func (ExecTool) Description() string {
	return "Run an .exe directly with literal arguments. No shell expansion or pipelines."
}
func (ExecTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"program":{"type":"string"},"args":{"type":"array","items":{"type":"string"}},"cwd":{"type":"string"},"timeout":{"type":"integer"}},"required":["program"]}`)
}
func (ExecTool) Execute(ctx context.Context, ec *ExecContext, raw json.RawMessage) ToolOutput {
	var in struct {
		Program, CWD string
		Args         []string
		Timeout      int
	}
	if json.Unmarshal(raw, &in) != nil || strings.TrimSpace(in.Program) == "" {
		return ToolOutput{IsError: true, Text: "Exec requires program and optional args"}
	}
	cmd, err := agent.BuildWin32CommandLine(in.Program, in.Args)
	if err != nil {
		return fileFailure("Exec", err)
	}
	return runCommand(ctx, ec, commandInput{Command: cmd, program: in.Program, args: in.Args, CWD: in.CWD, TimeoutMs: in.Timeout})
}

type PowerShellTool struct{ BashTool }

func (PowerShellTool) Name() string { return "PowerShell" }
func (PowerShellTool) Description() string {
	return "Run a non-interactive PowerShell script without profiles. Uses pwsh or Windows PowerShell."
}
func (PowerShellTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"script":{"type":"string"},"cwd":{"type":"string"},"timeout":{"type":"integer"}},"required":["script"]}`)
}
func (PowerShellTool) Execute(ctx context.Context, ec *ExecContext, raw json.RawMessage) ToolOutput {
	var in struct {
		Script, CWD string
		Timeout     int
	}
	if json.Unmarshal(raw, &in) != nil || strings.TrimSpace(in.Script) == "" {
		return ToolOutput{IsError: true, Text: "PowerShell requires script"}
	}
	for _, name := range []string{"pwsh.exe", "powershell.exe"} {
		p, e := exec.LookPath(name)
		if e != nil {
			continue
		}
		script := "[Console]::OutputEncoding = $OutputEncoding = [Text.UTF8Encoding]::new($false)\n" + in.Script
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(in.Script)), "using ") {
			script = in.Script
		}
		return runCommand(ctx, ec, commandInput{Command: name + " -NoProfile -NonInteractive -Command " + in.Script, program: p, args: []string{"-NoProfile", "-NonInteractive", "-Command", script}, CWD: in.CWD, TimeoutMs: in.Timeout, script: true, rawScript: in.Script})
	}
	return ToolOutput{IsError: true, Text: "SHELL_NOT_FOUND: pwsh.exe and powershell.exe unavailable"}
}

type SystemInfoTool struct{ registry *Registry }

func (SystemInfoTool) Name() string   { return "SystemInfo" }
func (SystemInfoTool) Kind() string   { return "read" }
func (SystemInfoTool) ReadOnly() bool { return true }
func (SystemInfoTool) Description() string {
	return "Load ReadMany, FileInfo, Exec and PowerShell schemas. Inspect Windows version, architecture, code pages and available developer tools."
}
func (SystemInfoTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{}}`)
}
func (t SystemInfoTool) Execute(context.Context, *ExecContext, json.RawMessage) ToolOutput {
	if t.registry != nil {
		for _, name := range []string{"ReadMany", "FileInfo", "Exec", "PowerShell"} {
			t.registry.ActivateDeferred(name)
		}
	}
	v := windows.RtlGetVersion()
	var b strings.Builder
	fmt.Fprintf(&b, "Windows %d.%d build %d %s | ANSI CP%d | Bash uses cmd.exe\n", v.MajorVersion, v.MinorVersion, v.BuildNumber, runtime.GOARCH, windows.GetACP())
	if cp, err := windows.GetConsoleOutputCP(); err == nil {
		fmt.Fprintf(&b, "Console CP%d\n", cp)
	}
	for _, name := range []string{"pwsh", "powershell", "cmd", "git", "go", "python", "node", "dotnet", "rg", "cargo", "cl"} {
		if p, e := exec.LookPath(name); e == nil {
			fmt.Fprintf(&b, "%s: %s\n", name, p)
		}
	}
	return ToolOutput{Title: "SystemInfo", Text: b.String()}
}
