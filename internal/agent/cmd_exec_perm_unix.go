//go:build !windows

package agent

import (
	"os"

	"golang.org/x/sys/unix"
)

func isExecutableFile(p string) bool {
	info, err := os.Stat(p)
	if err != nil || info.IsDir() {
		return false
	}
	return unix.Access(p, unix.X_OK) == nil
}
