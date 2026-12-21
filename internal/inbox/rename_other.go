//go:build !windows

package inbox

import "os"

func renameAtomic(src, dst string) error {
	return os.Rename(src, dst)
}
