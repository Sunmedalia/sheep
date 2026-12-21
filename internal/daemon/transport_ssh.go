package daemon

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

const SSHRemoteEndpointPrefix = "ssh://"

// SSHRemoteSpec describes a remote host and target dodo daemon accessed via
// an SSH stdio bridge (`ssh -T <host> dodo daemon bridge ...`).
type SSHRemoteSpec struct {
	User      string
	Host      string
	Port      int
	Dir       string
	DaemonID  string
	Socket    string
	RemoteBin string // remote dodo executable name/path (default "dodo")
	AutoStart bool
}

// IsSSHEndpoint reports whether endpoint is an SSH bridge daemon URI.
func IsSSHEndpoint(endpoint string) bool {
	return strings.HasPrefix(strings.TrimSpace(endpoint), SSHRemoteEndpointPrefix)
}

// DialEndpoint dials either a local daemon socket/pipe or an `ssh://` remote
// bridge endpoint transparently.
func DialEndpoint(ctx context.Context, endpoint string, timeout time.Duration) (net.Conn, error) {
	if IsSSHEndpoint(endpoint) {
		spec, err := ParseSSHRemote(endpoint)
		if err != nil {
			return nil, err
		}
		return DialSSHBridge(ctx, spec, timeout)
	}
	return DialDaemonContext(ctx, endpoint, timeout)
}

// ParseSSHRemote parses either a shorthand host spec (`host`, `user@host`,
// `user@host:2222`, `[::1]:2222`) or a full `ssh://user@host:2222/path?...` URI.
func ParseSSHRemote(raw string) (SSHRemoteSpec, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return SSHRemoteSpec{}, errors.New("empty remote host specification")
	}

	var spec SSHRemoteSpec
	if strings.HasPrefix(s, SSHRemoteEndpointPrefix) {
		u, err := url.Parse(s)
		if err != nil {
			return SSHRemoteSpec{}, fmt.Errorf("invalid ssh remote URI %q: %w", raw, err)
		}
		if u.User != nil {
			spec.User = u.User.Username()
		}
		spec.Host = u.Hostname()
		if p := u.Port(); p != "" {
			port, err := strconv.Atoi(p)
			if err != nil || port <= 0 || port > 65535 {
				return SSHRemoteSpec{}, fmt.Errorf("invalid ssh port %q", p)
			}
			spec.Port = port
		}
		if u.Path != "" && u.Path != "/" {
			spec.Dir = u.Path
		}
		q := u.Query()
		if v := strings.TrimSpace(q.Get("dir")); v != "" {
			spec.Dir = v
		}
		spec.DaemonID = strings.TrimSpace(q.Get("daemon"))
		spec.Socket = strings.TrimSpace(q.Get("socket"))
		spec.RemoteBin = strings.TrimSpace(q.Get("bin"))
		if v := strings.ToLower(strings.TrimSpace(q.Get("auto_start"))); v == "1" || v == "true" || v == "yes" {
			spec.AutoStart = true
		}
	} else {
		hostPart := s
		if at := strings.LastIndexByte(hostPart, '@'); at >= 0 {
			spec.User = strings.TrimSpace(hostPart[:at])
			hostPart = strings.TrimSpace(hostPart[at+1:])
		}
		if strings.HasPrefix(hostPart, "[") {
			h, p, err := net.SplitHostPort(hostPart)
			if err == nil {
				spec.Host = h
				port, perr := strconv.Atoi(p)
				if perr != nil || port <= 0 || port > 65535 {
					return SSHRemoteSpec{}, fmt.Errorf("invalid ssh port %q", p)
				}
				spec.Port = port
			} else {
				spec.Host = strings.TrimSuffix(strings.TrimPrefix(hostPart, "["), "]")
			}
		} else if strings.Count(hostPart, ":") == 1 {
			h, p, err := net.SplitHostPort(hostPart)
			if err != nil {
				return SSHRemoteSpec{}, fmt.Errorf("invalid remote host:port %q: %w", hostPart, err)
			}
			port, perr := strconv.Atoi(p)
			if perr != nil || port <= 0 || port > 65535 {
				return SSHRemoteSpec{}, fmt.Errorf("invalid ssh port %q", p)
			}
			spec.Host = h
			spec.Port = port
		} else {
			spec.Host = hostPart
		}
	}

	if err := validateSSHSpec(spec); err != nil {
		return SSHRemoteSpec{}, err
	}
	return spec, nil
}

func hasControlChar(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

func validateSSHSpec(spec SSHRemoteSpec) error {
	if strings.TrimSpace(spec.Host) == "" {
		return errors.New("remote ssh host is required")
	}
	if strings.HasPrefix(spec.Host, "-") {
		return fmt.Errorf("invalid ssh host %q (must not start with '-')", spec.Host)
	}
	if strings.ContainsAny(spec.Host, " \t\r\n") || hasControlChar(spec.Host) {
		return fmt.Errorf("invalid ssh host %q (must not contain whitespace or control characters)", spec.Host)
	}
	if spec.User != "" {
		if strings.HasPrefix(spec.User, "-") || strings.ContainsAny(spec.User, " \t\r\n") || hasControlChar(spec.User) {
			return fmt.Errorf("invalid ssh user %q", spec.User)
		}
	}
	if spec.RemoteBin != "" && hasControlChar(spec.RemoteBin) {
		return fmt.Errorf("invalid remote dodo binary %q", spec.RemoteBin)
	}
	if spec.Port < 0 || spec.Port > 65535 {
		return fmt.Errorf("invalid ssh port %d", spec.Port)
	}
	return nil
}

// FormatSSHRemoteEndpoint encodes spec into a canonical `ssh://...` URI suitable
// for passing to DialEndpoint, Control, Subscribe, or AttachWithOptions.
func FormatSSHRemoteEndpoint(spec SSHRemoteSpec) string {
	u := &url.URL{Scheme: "ssh"}
	if spec.User != "" {
		u.User = url.User(spec.User)
	}
	if spec.Port > 0 {
		u.Host = net.JoinHostPort(spec.Host, strconv.Itoa(spec.Port))
	} else {
		u.Host = spec.Host
	}
	q := url.Values{}
	if spec.Dir != "" {
		q.Set("dir", spec.Dir)
	}
	if spec.DaemonID != "" {
		q.Set("daemon", spec.DaemonID)
	}
	if spec.Socket != "" {
		q.Set("socket", spec.Socket)
	}
	if spec.RemoteBin != "" {
		q.Set("bin", spec.RemoteBin)
	}
	if spec.AutoStart {
		q.Set("auto_start", "1")
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// BuildSSHBridgeArgs returns the ssh binary arguments for bridging spec to
// `dodo daemon bridge` on the remote machine.
func BuildSSHBridgeArgs(spec SSHRemoteSpec, connectTimeout time.Duration) []string {
	args := []string{
		"-T",
		"-o", "ServerAliveInterval=30",
		"-o", "ServerAliveCountMax=3",
	}
	if connectTimeout > 0 {
		secs := int(connectTimeout.Seconds())
		if secs < 1 {
			secs = 1
		}
		args = append(args, "-o", fmt.Sprintf("ConnectTimeout=%d", secs))
	}
	if v := strings.ToLower(strings.TrimSpace(os.Getenv("DODO_SSH_BATCH"))); v == "1" || v == "true" {
		args = append(args, "-o", "BatchMode=yes")
	}
	if spec.Port > 0 {
		args = append(args, "-p", strconv.Itoa(spec.Port))
	}
	target := spec.Host
	if spec.User != "" {
		target = spec.User + "@" + spec.Host
	}
	args = append(args, "--", target, buildRemoteBridgeCommand(spec))
	return args
}

func buildRemoteBridgeCommand(spec SSHRemoteSpec) string {
	bin := strings.TrimSpace(spec.RemoteBin)
	if bin == "" {
		bin = "dodo"
	}
	parts := []string{shellQuotePOSIX(bin), "daemon", "bridge"}
	if spec.Dir != "" {
		parts = append(parts, "--dir", shellQuotePOSIX(spec.Dir))
	}
	if spec.DaemonID != "" {
		parts = append(parts, "--daemon", shellQuotePOSIX(spec.DaemonID))
	}
	if spec.Socket != "" {
		parts = append(parts, "--socket", shellQuotePOSIX(spec.Socket))
	}
	if spec.AutoStart {
		parts = append(parts, "--auto-start")
	}
	return strings.Join(parts, " ")
}

func shellQuotePOSIX(s string) string {
	if s == "" {
		return "''"
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// DialSSHBridge spawns `ssh -T <host> dodo daemon bridge ...` and wraps its
// stdin/stdout pipes as a full-duplex net.Conn speaking the dodo daemon binary
// frame protocol.
func DialSSHBridge(ctx context.Context, spec SSHRemoteSpec, timeout time.Duration) (net.Conn, error) {
	if err := validateSSHSpec(spec); err != nil {
		return nil, err
	}
	sshBin := strings.TrimSpace(os.Getenv("DODO_SSH_BIN"))
	if sshBin == "" {
		sshBin = "ssh"
	}
	args := BuildSSHBridgeArgs(spec, timeout)
	return DialBridgeCommand(ctx, sshBin, args...)
}

// DialBridgeCommand spawns an arbitrary bridge process (such as `ssh` or a
// local test `dodo daemon bridge`) and wraps its stdin/stdout as a net.Conn.
func DialBridgeCommand(ctx context.Context, bin string, args ...string) (net.Conn, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("bridge stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("bridge stdout pipe: %w", err)
	}
	stderrBuf := &lockedTailBuf{limit: 4096}
	cmd.Stderr = stderrBuf

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, fmt.Errorf("start %s bridge: %w", bin, err)
	}

	c := &stdioBridgeConn{
		cmd:       cmd,
		stdin:     stdin,
		stdout:    stdout,
		stderrBuf: stderrBuf,
		label:     bin,
		waitDone:  make(chan struct{}),
	}
	go func() {
		c.waitErr = cmd.Wait()
		close(c.waitDone)
	}()
	return c, nil
}

type lockedTailBuf struct {
	mu    sync.Mutex
	limit int
	buf   bytes.Buffer
}

func (b *lockedTailBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(p)
	if len(p) >= b.limit {
		b.buf.Reset()
		_, _ = b.buf.Write(p[len(p)-b.limit:])
		return n, nil
	}
	if b.buf.Len()+len(p) > b.limit {
		keep := append([]byte(nil), b.buf.Bytes()[b.buf.Len()+len(p)-b.limit:]...)
		b.buf.Reset()
		_, _ = b.buf.Write(keep)
	}
	_, _ = b.buf.Write(p)
	return n, nil
}

func (b *lockedTailBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.TrimSpace(b.buf.String())
}

type bridgeAddr string

func (a bridgeAddr) Network() string { return "ssh-bridge" }
func (a bridgeAddr) String() string  { return string(a) }

type stdioBridgeConn struct {
	cmd       *exec.Cmd
	stdin     io.WriteCloser
	stdout    io.ReadCloser
	stderrBuf *lockedTailBuf
	label     string

	mu            sync.Mutex
	closed        bool
	timedOut      bool
	deadlineTimer *time.Timer

	waitDone chan struct{}
	waitErr  error
}

func (c *stdioBridgeConn) Read(p []byte) (int, error) {
	n, err := c.stdout.Read(p)
	if err != nil {
		c.mu.Lock()
		to := c.timedOut
		c.mu.Unlock()
		if to {
			return n, os.ErrDeadlineExceeded
		}
		if errors.Is(err, io.EOF) {
			// Give the subprocess a brief moment to flush stderr if it exited abnormally.
			select {
			case <-c.waitDone:
				if c.waitErr != nil {
					if msg := c.stderrBuf.String(); msg != "" {
						return n, fmt.Errorf("%s bridge exited: %s", c.label, msg)
					}
					return n, fmt.Errorf("%s bridge exited: %w", c.label, c.waitErr)
				}
			case <-time.After(80 * time.Millisecond):
			}
		}
	}
	return n, err
}

func (c *stdioBridgeConn) Write(p []byte) (int, error) {
	n, err := c.stdin.Write(p)
	if err != nil {
		c.mu.Lock()
		to := c.timedOut
		c.mu.Unlock()
		if to {
			return n, os.ErrDeadlineExceeded
		}
	}
	return n, err
}

func (c *stdioBridgeConn) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	if c.deadlineTimer != nil {
		c.deadlineTimer.Stop()
		c.deadlineTimer = nil
	}
	c.mu.Unlock()

	_ = c.stdin.Close()
	_ = c.stdout.Close()
	select {
	case <-c.waitDone:
	case <-time.After(150 * time.Millisecond):
		if c.cmd.Process != nil {
			_ = c.cmd.Process.Kill()
		}
		<-c.waitDone
	}
	return nil
}

func (c *stdioBridgeConn) LocalAddr() net.Addr  { return bridgeAddr("local") }
func (c *stdioBridgeConn) RemoteAddr() net.Addr { return bridgeAddr(c.label) }

func (c *stdioBridgeConn) SetDeadline(t time.Time) error {
	c.mu.Lock()
	if c.deadlineTimer != nil {
		c.deadlineTimer.Stop()
		c.deadlineTimer = nil
	}
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	if !t.IsZero() {
		d := time.Until(t)
		if d <= 0 {
			c.timedOut = true
			c.mu.Unlock()
			_ = c.Close()
			return nil
		}
		c.deadlineTimer = time.AfterFunc(d, func() {
			c.mu.Lock()
			c.timedOut = true
			c.mu.Unlock()
			_ = c.Close()
		})
	}
	c.mu.Unlock()
	return nil
}

func (c *stdioBridgeConn) SetReadDeadline(t time.Time) error  { return c.SetDeadline(t) }
func (c *stdioBridgeConn) SetWriteDeadline(t time.Time) error { return c.SetDeadline(t) }
