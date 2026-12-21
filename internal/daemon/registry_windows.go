//go:build windows

package daemon

import "golang.org/x/sys/windows"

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
