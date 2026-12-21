//go:build !(darwin || linux || freebsd || openbsd || netbsd || dragonfly || windows)

package daemon

func processAlive(int) bool { return false }
