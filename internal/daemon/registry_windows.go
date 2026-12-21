//go:build windows

package daemon

import (
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

func Supported() bool { return true }

func platformRuntimeCandidates(key string) []string {
	var out []string
	if localApp := os.Getenv("LOCALAPPDATA"); localApp != "" {
		out = append(out, filepath.Join(localApp, "dodo", "daemons", key))
	}
	if tmp := os.TempDir(); tmp != "" {
		out = append(out, filepath.Join(tmp, "dodo-"+key))
	}
	return out
}

func enforceRuntimeDirMaxLen() bool { return false }

func ensurePrivateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	st, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return fmt.Errorf("daemon directory %s is not a directory", dir)
	}
	return nil
}

// WithRegistryLock acquires an exclusive advisory Win32 LockFileEx lock inside
// dir for the duration of fn to serialize daemon lookup and spawning.
func WithRegistryLock(dir string, fn func() error) error {
	if err := ensurePrivateDir(dir); err != nil {
		return err
	}
	lockPath := filepath.Join(dir, "registry.lock")
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()

	var ov windows.Overlapped
	if err := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, &ov); err != nil {
		return err
	}
	defer func() {
		var uov windows.Overlapped
		_ = windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &uov)
	}()
	return fn()
}

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	res, err := windows.WaitForSingleObject(h, 0)
	return err == nil && res == uint32(windows.WAIT_TIMEOUT)
}

func terminateProcess(pid int) error {
	if pid <= 0 {
		return nil
	}
	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(h)
	return windows.TerminateProcess(h, 1)
}
