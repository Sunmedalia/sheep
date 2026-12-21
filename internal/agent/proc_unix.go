//go:build unix

package agent

import (
	"io"
	"os"
	"os/exec"
	"syscall"
)

// configureCommandProcGroup runs cmd in its own session (Setsid: true) so it
// detaches from any controlling /dev/tty (preventing interactive password/TTY
// hangs) AND becomes its own process group leader (pgid == pid). Note that
// POSIX setsid(2) and setpgid(2) are mutually exclusive; Setsid alone gives us
// full process-group tree termination via syscall.Kill(-pid, ...).
func configureCommandProcGroup(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setsid = true
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		return cmd.Process.Kill()
	}
}

// terminateCommandProcGroup sends SIGTERM to cmd's process group for graceful shutdown.
func terminateCommandProcGroup(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil || cmd.Process.Pid <= 0 {
		return
	}
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
}

// killCommandProcGroup reaps any processes left in cmd's group after it exits.
func killCommandProcGroup(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil || cmd.Process.Pid <= 0 {
		return
	}
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
}

func processSignalName(ps *os.ProcessState) string {
	if ps == nil {
		return ""
	}
	if ws, ok := ps.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return ws.Signal().String()
	}
	return ""
}

// ConfigureBackgroundCmd places background helper processes (MCP servers,
// lifecycle hooks, background Bash processes) in their own session and process
// group for detached non-TTY execution and clean tree termination.
// Unlike configureCommandProcGroup, it only wraps cmd.Cancel when cmd was
// created with exec.CommandContext (cmd.Cancel != nil), so long-lived
// exec.Command children (such as stdio MCP servers) start cleanly.
func ConfigureBackgroundCmd(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setsid = true
	if cmd.Cancel != nil {
		cmd.Cancel = func() error {
			if cmd.Process == nil {
				return nil
			}
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			return cmd.Process.Kill()
		}
	}
}

type unixProcGroupCloser struct {
	cmd *exec.Cmd
}

func (c unixProcGroupCloser) Close() error {
	killCommandProcGroup(c.cmd)
	return nil
}

// AttachProcessJob returns a closer that kills the subprocess's process group.
func AttachProcessJob(cmd *exec.Cmd) io.Closer {
	return unixProcGroupCloser{cmd: cmd}
}
