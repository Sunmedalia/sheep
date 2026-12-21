package filelock

import (
	"os"
	"path/filepath"
	"strings"
)

const maxSymlinkHops = 40

// ResolveTarget resolves symlinks on path (including dangling symlinks and
// non-existent targets whose parent directory contains symlinks) so symlink
// aliases and canonical targets serialize on the same lock file and atomic
// rename writes to the link target without replacing the symlink itself.
func ResolveTarget(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return filepath.Clean(real)
	}

	// Follow dangling or multi-hop symlinks manually so creating a new file
	// through a dangling dotfiles symlink writes to the target path instead of
	// overwriting the symlink entry.
	cur := filepath.Clean(path)
	for hop := 0; hop < maxSymlinkHops; hop++ {
		info, err := os.Lstat(cur)
		if err != nil {
			break
		}
		if info.Mode()&os.ModeSymlink == 0 {
			break
		}
		linkTarget, err := os.Readlink(cur)
		if err != nil || strings.TrimSpace(linkTarget) == "" {
			break
		}
		if !filepath.IsAbs(linkTarget) {
			linkTarget = filepath.Join(filepath.Dir(cur), linkTarget)
		}
		cur = filepath.Clean(linkTarget)
		if real, err := filepath.EvalSymlinks(cur); err == nil {
			return filepath.Clean(real)
		}
	}

	dir := filepath.Dir(cur)
	if realDir, err := filepath.EvalSymlinks(dir); err == nil {
		return filepath.Clean(filepath.Join(realDir, filepath.Base(cur)))
	}
	return filepath.Clean(cur)
}
