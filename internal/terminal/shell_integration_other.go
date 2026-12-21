//go:build !unix

package terminal

import (
	"fmt"
	"os"
	"path/filepath"
)

func shellIntegrationFallbackBase() string {
	return filepath.Join(os.TempDir(), "dodo")
}

func verifyOwnedDir(path string) error {
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("shell integration path %s is a symlink", path)
	}
	if !fi.IsDir() {
		return fmt.Errorf("shell integration path %s is not a directory", path)
	}
	return nil
}

func verifyOwnedRegularFile(path string) (bool, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return false, fmt.Errorf("shell integration file %s is a symlink", path)
	}
	if !fi.Mode().IsRegular() {
		return false, fmt.Errorf("shell integration file %s is not a regular file", path)
	}
	return true, nil
}
