//go:build darwin || linux || freebsd || openbsd || netbsd || dragonfly

package daemon

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// DaemonEndpoint returns the Unix domain socket path for daemon id.
func DaemonEndpoint(runtimeDir, _ string, id string) string {
	return filepath.Join(runtimeDir, id+".sock")
}

// ListenDaemon creates a 0600-protected Unix domain socket listener.
func ListenDaemon(endpoint string) (net.Listener, error) {
	_ = os.Remove(endpoint)
	ln, err := net.Listen("unix", endpoint)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(endpoint, 0600); err != nil {
		_ = ln.Close()
		_ = os.Remove(endpoint)
		return nil, err
	}
	return ln, nil
}

// DialDaemonContext connects to a Unix domain socket daemon endpoint.
func DialDaemonContext(ctx context.Context, endpoint string, timeout time.Duration) (net.Conn, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	dialer := net.Dialer{Timeout: timeout}
	return dialer.DialContext(ctx, "unix", endpoint)
}

// RemoveEndpoint unlinks a Unix domain socket file.
func RemoveEndpoint(endpoint string) {
	if endpoint != "" {
		_ = os.Remove(endpoint)
	}
}

// IsRetryableAttachError reports whether attachErr indicates a stale or
// shutting-down daemon endpoint that should be retried once.
func IsRetryableAttachError(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, syscall.ECONNREFUSED) ||
		errors.Is(err, syscall.ECONNRESET) ||
		os.IsNotExist(err) ||
		strings.Contains(err.Error(), "shutting down")
}
