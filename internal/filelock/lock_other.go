//go:build !unix && !windows

package filelock

// Acquire is a no-op fallback on unsupported platforms.
func Acquire(string) (func(), error) {
	return func() {}, nil
}
