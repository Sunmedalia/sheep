//go:build !darwin

package agent

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
)

func buildSandboxedShellCommand(ctx context.Context, root, cwd, command string, sandbox bool, extraWriteRoots []string) (*exec.Cmd, []string, string) {
	if runtime.GOOS == "windows" {
		cmd := exec.CommandContext(ctx, "cmd.exe", "/C", command)
		cmd.Dir = cwd
		warn := ""
		if sandbox {
			warn = "Command sandboxing is not supported on Windows; command ran unsandboxed."
		}
		return cmd, nil, warn
	}
	shell := resolveUnixShell()
	return buildSandboxedExecCommand(ctx, root, cwd, []string{shell, "-c", command}, sandbox, extraWriteRoots)
}

func buildSandboxedExecCommand(ctx context.Context, root, cwd string, argv []string, sandbox bool, extraWriteRoots []string) (*exec.Cmd, []string, string) {
	if len(argv) == 0 {
		shell := resolveUnixShell()
		argv = []string{shell, "-c", ""}
	}
	if !sandbox {
		cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
		cmd.Dir = cwd
		return cmd, nil, ""
	}

	if runtime.GOOS == "linux" {
		probe := probeLinuxBwrap()
		if probe.available && probe.path != "" {
			args := buildLinuxBwrapArgsForArgv(root, cwd, argv, extraWriteRoots)
			cmd := exec.CommandContext(ctx, probe.path, args...)
			cmd.Dir = cwd
			return cmd, sandboxCacheEnv(), ""
		}
		cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
		cmd.Dir = cwd
		return cmd, nil, fmt.Sprintf("Command sandboxing requested, but %s; command ran unsandboxed.", probe.reason)
	}

	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = cwd
	return cmd, nil, fmt.Sprintf("Command sandboxing is not supported on %s; command ran unsandboxed.", runtime.GOOS)
}
