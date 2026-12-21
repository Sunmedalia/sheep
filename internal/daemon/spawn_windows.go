//go:build windows

package daemon

import (
	"errors"
	"fmt"
	"os/exec"
	"time"

	"golang.org/x/sys/windows"
)

const SpawnHelperArg = "--daemon-spawn-helper"

func IgnoreSIGHUP() {}

func RunSpawnHelper([]string) error { return ErrUnsupported }

// SpawnAndWait launches a detached Windows background daemon process and waits
// until its Named Pipe endpoint responds to Ping or the timeout expires.
func SpawnAndWait(exe string, args []string, timeout time.Duration) error {
	if timeout <= 0 {
		timeout = 8 * time.Second
	}
	endpoint := ""
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "--daemon-sock" {
			endpoint = args[i+1]
			break
		}
	}
	if endpoint == "" {
		return errors.New("missing --daemon-sock endpoint for Windows daemon spawn")
	}

	cmd := exec.Command(exe, args...)
	cmd.SysProcAttr = &windows.SysProcAttr{
		CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_NO_WINDOW,
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("spawn daemon: %w", err)
	}
	pid := cmd.Process.Pid
	_ = cmd.Process.Release()

	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if _, err := Ping(endpoint, 200*time.Millisecond); err == nil {
			return nil
		}
		if !processAlive(pid) {
			return errors.New("daemon process exited before becoming ready")
		}
		time.Sleep(40 * time.Millisecond)
	}
	return fmt.Errorf("timed out waiting for Windows daemon %s to become ready", endpoint)
}

func SignalReady(int, error) {}
