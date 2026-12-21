package groupmcp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"dodo/internal/daemon"
	"dodo/internal/group"
)

const defaultRPCTimeout = 30 * time.Second

// Caller captures the Dodo pane and default group identity inherited from the
// launching environment. It is injected server-side onto every RPC request and
// can never be overridden by MCP tool arguments.
type Caller struct {
	PaneUID      string
	PaneRef      string
	DefaultGroup string
}

// CallerFromEnv reads the Dodo identity variables from the current process environment.
func CallerFromEnv() Caller {
	return Caller{
		PaneUID:      strings.TrimSpace(os.Getenv("DODO_PANE_UID")),
		PaneRef:      strings.TrimSpace(os.Getenv("DODO_PANE_REF")),
		DefaultGroup: strings.TrimSpace(os.Getenv("DODO_GROUP_ID")),
	}
}

// Backend executes allowlisted group RPC requests against a Dodo daemon or test double.
type Backend interface {
	Call(ctx context.Context, req group.Request) (group.Response, error)
}

// DaemonBackend forwards allowlisted group RPC requests to a Dodo daemon socket
// via daemon.ActionMuxGroup.
type DaemonBackend struct {
	SocketPath string
	Timeout    time.Duration
}

// Call invokes daemon.ActionMuxGroup with a defensive allowlist check.
func (b DaemonBackend) Call(ctx context.Context, req group.Request) (group.Response, error) {
	if !IsAllowedOp(req.Op) {
		return group.Response{}, fmt.Errorf("group mcp op %q is not permitted", req.Op)
	}
	if strings.TrimSpace(b.SocketPath) == "" {
		return group.Response{}, errors.New("daemon socket path is empty")
	}
	timeout := b.Timeout
	if timeout <= 0 {
		timeout = defaultRPCTimeout
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	var resp group.Response
	if err := daemon.Control(ctx, b.SocketPath, daemon.ActionMuxGroup, req, &resp); err != nil {
		return group.Response{}, err
	}
	return resp, nil
}
