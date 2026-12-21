//go:build unix

package terminal

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

func shellIntegrationFallbackBase() string {
	return filepath.Join(os.TempDir(), fmt.Sprintf("dodo-%d", os.Getuid()))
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
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("unable to verify owner of %s", path)
	}
	if int(st.Uid) != os.Getuid() {
		return fmt.Errorf("shell integration directory %s owned by uid %d, want %d", path, st.Uid, os.Getuid())
	}
	if fi.Mode().Perm()&0o077 != 0 {
		if err := os.Chmod(path, 0o700); err != nil {
			return fmt.Errorf("tighten permissions on %s: %w", path, err)
		}
		fi2, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if fi2.Mode()&os.ModeSymlink != 0 || !fi2.IsDir() || fi2.Mode().Perm()&0o077 != 0 {
			return fmt.Errorf("shell integration directory %s failed permission check", path)
		}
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
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || int(st.Uid) != os.Getuid() {
		return false, fmt.Errorf("shell integration file %s not owned by current user", path)
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return false, fmt.Errorf("shell integration file %s has unsafe permissions %o", path, fi.Mode().Perm())
	}
	return true, nil
}
