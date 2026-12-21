package daemon

import (
	"os"
	"path/filepath"
	"strings"
)

// CanonicalPath returns an absolute, clean path with symlinks resolved on the
// longest existing prefix so /tmp and /private/tmp (or non-existent files inside
// symlinked dirs) always compare equal. Filesystem whitespace is preserved verbatim.
func CanonicalPath(path string) string {
	if path == "" {
		return ""
	}
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	path = filepath.Clean(path)
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return filepath.Clean(real)
	}
	cur := path
	var tail []string
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return path
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
		if real, err := filepath.EvalSymlinks(cur); err == nil {
			for i := len(tail) - 1; i >= 0; i-- {
				real = filepath.Join(real, tail[i])
			}
			return filepath.Clean(real)
		}
	}
}

// IsPathWithin reports whether target equals base or lies strictly inside base.
func IsPathWithin(base, target string) bool {
	base = CanonicalPath(base)
	target = CanonicalPath(target)
	if base == "" || target == "" {
		return false
	}
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// ProcessAlive reports whether pid refers to a currently running process.
func ProcessAlive(pid int) bool { return processAlive(pid) }

// Exists reports whether path exists (helper kept minimal).
func Exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
