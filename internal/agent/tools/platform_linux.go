//go:build linux

package tools

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"runtime"
	"strings"

	"dodo/internal/agent"
)

func RegisterWindowsTools(*Registry) {}

// RegisterLinuxTools attaches Linux-optimized tools using deferred schema loading
// so the default req.Tools prompt-cache prefix stays minimal until SystemInfo is called.
func RegisterLinuxTools(r *Registry) {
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
	}
}

// ExecTool launches an executable directly via execve with literal arguments
// (no shell expansion, pipelines, or quoting hazards).
type ExecTool struct{ BashTool }

func (ExecTool) Name() string { return "Exec" }
func (ExecTool) Description() string {
	return "Run a Linux executable directly with literal arguments (execve). No shell expansion, globbing, or pipelines."
}
func (ExecTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"program":{"type":"string"},"args":{"type":"array","items":{"type":"string"}},"cwd":{"type":"string"},"timeout":{"type":"integer"}},"required":["program"]}`)
}
func (ExecTool) Execute(ctx context.Context, ec *ExecContext, raw json.RawMessage) ToolOutput {
	var in struct {
		Program string   `json:"program"`
		Args    []string `json:"args"`
		CWD     string   `json:"cwd"`
		Timeout int      `json:"timeout"`
	}
	if json.Unmarshal(raw, &in) != nil || strings.TrimSpace(in.Program) == "" {
		return ToolOutput{IsError: true, Text: "Exec requires program and optional args"}
	}
	if strings.ContainsRune(in.Program, 0) {
		return ToolOutput{IsError: true, Text: "Exec program contains embedded NUL"}
	}
	for _, a := range in.Args {
		if strings.ContainsRune(a, 0) {
			return ToolOutput{IsError: true, Text: "Exec argument contains embedded NUL"}
		}
	}
	display := formatExecDisplayCommand(in.Program, in.Args)
	return runCommand(ctx, ec, commandInput{
		Command:   display,
		program:   in.Program,
		args:      in.Args,
		CWD:       in.CWD,
		TimeoutMs: in.Timeout,
	})
}

// SystemInfoTool inspects Linux distro, kernel, CPU, container/WSL, shell,
// sandbox status, and available developer tools in a single read-only call,
// activating ReadMany, FileInfo, and Exec schemas on demand.
type SystemInfoTool struct{ registry *Registry }

func (SystemInfoTool) Name() string   { return "SystemInfo" }
func (SystemInfoTool) Kind() string   { return "read" }
func (SystemInfoTool) ReadOnly() bool { return true }
func (SystemInfoTool) Description() string {
	return "Load ReadMany, FileInfo and Exec schemas. Inspect Linux distro, kernel, architecture, container/WSL status, sandbox state and available developer tools."
}
func (SystemInfoTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{}}`)
}
func (t SystemInfoTool) Execute(_ context.Context, ec *ExecContext, _ json.RawMessage) ToolOutput {
	if t.registry != nil {
		for _, name := range []string{"ReadMany", "FileInfo", "Exec"} {
			t.registry.ActivateDeferred(name)
		}
	}
	osRelease, _ := os.ReadFile("/etc/os-release")
	kernel, _ := os.ReadFile("/proc/sys/kernel/osrelease")
	procVer, _ := os.ReadFile("/proc/version")
	_, dockerErr := os.Stat("/.dockerenv")
	_, containerErr := os.Stat("/run/.containerenv")

	lookPath := exec.LookPath
	if ec != nil && ec.Host != nil && ec.Host.Backend() != nil {
		if r := ec.Host.Backend().ToolResolver(); r != nil {
			lookPath = r.LookPath
		}
	}
	candidates := []string{"bash", "git", "rg", "fd", "fdfind", "go", "python3", "uv", "node", "pnpm", "cargo", "gcc", "clang", "make", "cmake", "docker", "jq", "bwrap"}
	var found []namedToolPath
	for _, name := range candidates {
		if p, err := lookPath(name); err == nil && p != "" {
			found = append(found, namedToolPath{Name: name, Path: p})
		}
	}

	text := formatLinuxSystemInfo(linuxSystemInfoData{
		Distro:    parseOSReleasePrettyName(string(osRelease)),
		Kernel:    strings.TrimSpace(string(kernel)),
		Arch:      runtime.GOARCH,
		CPUs:      runtime.NumCPU(),
		EnvTag:    detectLinuxEnvTag(dockerErr == nil, containerErr == nil, string(procVer)),
		Shell:     agent.ResolveUnixShell(),
		Sandbox:   agent.LinuxSandboxStatus(),
		ToolPaths: found,
	})
	return ToolOutput{Title: "SystemInfo", Text: text}
}
