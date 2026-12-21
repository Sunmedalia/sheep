//go:build !unix && !windows

package agent

import (
	"io"
	"os"
	"os/exec"
)

func configureCommandProcGroup(cmd *exec.Cmd) {
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return cmd.Process.Kill()
	}
}

func terminateCommandProcGroup(cmd *exec.Cmd) {
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

func killCommandProcGroup(_ *exec.Cmd) {}

func processSignalName(_ *os.ProcessState) string { return "" }

// ConfigureBackgroundCmd is a no-op on platforms without console window flags.
func ConfigureBackgroundCmd(_ *exec.Cmd) {}

type noopCloser struct{}

func (noopCloser) Close() error { return nil }

// AttachProcessJob returns a no-op closer on platforms without OS job objects.
func AttachProcessJob(_ *exec.Cmd) io.Closer {
	return noopCloser{}
}
