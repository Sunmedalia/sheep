//go:build !windows && !darwin && !linux && !freebsd && !openbsd && !netbsd

package search

func startPlatformDirWatcher(_ string, _ *WorkspaceCache) dirWatcher {
	return nil
}
