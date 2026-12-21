//go:build windows

package inbox

import (
	"errors"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

var winAtomicRenameBackoff = []time.Duration{
	10 * time.Millisecond,
	25 * time.Millisecond,
	50 * time.Millisecond,
	100 * time.Millisecond,
	150 * time.Millisecond,
}

func isTransientWinRenameErr(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, windows.ERROR_ACCESS_DENIED) ||
		errors.Is(err, windows.ERROR_SHARING_VIOLATION) ||
		errors.Is(err, windows.ERROR_LOCK_VIOLATION)
}

func renameAtomic(src, dst string) error {
	for attempt := 0; ; attempt++ {
		err := os.Rename(src, dst)
		if err == nil || attempt >= len(winAtomicRenameBackoff) || !isTransientWinRenameErr(err) {
			return err
		}
		time.Sleep(winAtomicRenameBackoff[attempt])
	}
}
