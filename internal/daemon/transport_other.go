//go:build !(darwin || linux || freebsd || openbsd || netbsd || dragonfly || windows)

package daemon

import (
	"context"
	"net"
	"path/filepath"
	"time"
)

func DaemonEndpoint(runtimeDir, _ string, id string) string {
	return filepath.Join(runtimeDir, id+".sock")
}

func ListenDaemon(string) (net.Listener, error) {
	return nil, ErrUnsupported
}

func DialDaemonContext(context.Context, string, time.Duration) (net.Conn, error) {
	return nil, ErrUnsupported
}

func RemoveEndpoint(string) {}

func IsRetryableAttachError(error) bool { return false }
