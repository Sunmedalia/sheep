//go:build !(darwin || linux || freebsd || openbsd || netbsd || dragonfly || windows)

package daemon

func Supported() bool { return false }

func platformRuntimeCandidates(string) []string { return nil }

func enforceRuntimeDirMaxLen() bool { return true }

func ensurePrivateDir(string) error { return ErrUnsupported }

func WithRegistryLock(string, func() error) error { return ErrUnsupported }

func processAlive(int) bool { return false }

func terminateProcess(int) error { return ErrUnsupported }
