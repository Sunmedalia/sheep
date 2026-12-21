//go:build windows

package daemon

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	winPipeBufSize      = 64 * 1024
	winPipeRejectRemote = 0x00000008 // PIPE_REJECT_REMOTE_CLIENTS
	winSDDLCurrentOwner = "D:P(A;;GA;;;OW)"
)

var (
	modKernel32        = windows.NewLazySystemDLL("kernel32.dll")
	procWaitNamedPipeW = modKernel32.NewProc("WaitNamedPipeW")
	procReadFile       = modKernel32.NewProc("ReadFile")
	procWriteFile      = modKernel32.NewProc("WriteFile")
)

func winOverlappedFileIO(proc *windows.LazyProc, h windows.Handle, buf []byte, ov *windows.Overlapped) error {
	var p *byte
	if len(buf) > 0 {
		p = &buf[0]
	}
	// Per MSDN, pass NULL (0) for lpNumberOfBytes* when using an OVERLAPPED
	// struct and read the transferred count via GetOverlappedResult. Calling
	// kernel32 ReadFile/WriteFile directly also avoids golang.org/x/sys/windows
	// unconditionally dereferencing *done when built with -race.
	r1, _, err := proc.Call(
		uintptr(h),
		uintptr(unsafe.Pointer(p)),
		uintptr(uint32(len(buf))),
		0,
		uintptr(unsafe.Pointer(ov)),
	)
	runtime.KeepAlive(buf)
	runtime.KeepAlive(ov)
	if r1 == 0 {
		if err == nil || errors.Is(err, windows.ERROR_SUCCESS) {
			return windows.ERROR_INVALID_FUNCTION
		}
		return err
	}
	return nil
}

func waitNamedPipe(pathUTF16 *uint16, timeoutMs uint32) error {
	r1, _, err := procWaitNamedPipeW.Call(uintptr(unsafe.Pointer(pathUTF16)), uintptr(timeoutMs))
	if r1 == 0 {
		return err
	}
	return nil
}

// DaemonEndpoint returns a per-user Windows Named Pipe endpoint scoped to
// configPath and daemon id: \\.\pipe\dodo-<cfgKey>-<id>.
func DaemonEndpoint(_ string, configPath, id string) string {
	return fmt.Sprintf(`\\.\pipe\dodo-%s-%s`, configNamespaceKey(configPath), id)
}

// RemoveEndpoint is a no-op for Windows Named Pipes (the kernel destroys a
// pipe automatically once all server/client handles are closed).
func RemoveEndpoint(string) {}

// IsRetryableAttachError reports whether err indicates a stale, missing, or
// shutting-down Windows Named Pipe daemon that should be retried once.
func IsRetryableAttachError(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, windows.ERROR_FILE_NOT_FOUND) ||
		errors.Is(err, windows.ERROR_PIPE_BUSY) ||
		errors.Is(err, windows.ERROR_BROKEN_PIPE) ||
		errors.Is(err, windows.ERROR_NO_DATA) ||
		os.IsNotExist(err) ||
		strings.Contains(err.Error(), "shutting down")
}

type winPipeAddr string

func (a winPipeAddr) Network() string { return "pipe" }
func (a winPipeAddr) String() string  { return string(a) }

type winTimeoutError struct{}

func (winTimeoutError) Error() string   { return "i/o timeout" }
func (winTimeoutError) Timeout() bool   { return true }
func (winTimeoutError) Temporary() bool { return true }

type winPipeListener struct {
	path      string
	pathUTF16 *uint16
	sd        *windows.SECURITY_DESCRIPTOR

	acceptMu sync.Mutex
	mu       sync.Mutex
	closed   bool
	accepts  int
	curH     windows.Handle
	closeEv  windows.Handle
	acceptEv windows.Handle
}

// ListenDaemon creates a current-owner-only overlapped Windows Named Pipe
// listener rejecting remote SMB connections.
func ListenDaemon(endpoint string) (net.Listener, error) {
	if !strings.HasPrefix(endpoint, `\\.\pipe\`) {
		return nil, fmt.Errorf("invalid Windows named pipe endpoint %q", endpoint)
	}
	pathPtr, err := windows.UTF16PtrFromString(endpoint)
	if err != nil {
		return nil, err
	}
	sd, err := windows.SecurityDescriptorFromString(winSDDLCurrentOwner)
	if err != nil {
		return nil, fmt.Errorf("build named pipe security descriptor: %w", err)
	}
	closeEv, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return nil, err
	}
	acceptEv, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		_ = windows.CloseHandle(closeEv)
		return nil, err
	}
	ln := &winPipeListener{
		path:      endpoint,
		pathUTF16: pathPtr,
		sd:        sd,
		closeEv:   closeEv,
		acceptEv:  acceptEv,
	}
	h, err := ln.createInstance(true)
	if err != nil {
		_ = windows.CloseHandle(acceptEv)
		_ = windows.CloseHandle(closeEv)
		return nil, err
	}
	ln.curH = h
	return ln, nil
}

func (l *winPipeListener) createInstance(first bool) (windows.Handle, error) {
	openMode := uint32(windows.PIPE_ACCESS_DUPLEX | windows.FILE_FLAG_OVERLAPPED)
	if first {
		openMode |= windows.FILE_FLAG_FIRST_PIPE_INSTANCE
	}
	pipeMode := uint32(windows.PIPE_TYPE_BYTE | windows.PIPE_READMODE_BYTE | windows.PIPE_WAIT | winPipeRejectRemote)
	sa := windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: l.sd,
	}
	h, err := windows.CreateNamedPipe(
		l.pathUTF16,
		openMode,
		pipeMode,
		windows.PIPE_UNLIMITED_INSTANCES,
		winPipeBufSize,
		winPipeBufSize,
		0,
		&sa,
	)
	if err != nil {
		return windows.InvalidHandle, err
	}
	return h, nil
}

func (l *winPipeListener) releaseEventsLocked() {
	if l.closed && l.accepts == 0 {
		if l.acceptEv != 0 {
			_ = windows.CloseHandle(l.acceptEv)
			l.acceptEv = 0
		}
		if l.closeEv != 0 {
			_ = windows.CloseHandle(l.closeEv)
			l.closeEv = 0
		}
	}
}

func (l *winPipeListener) Accept() (net.Conn, error) {
	l.acceptMu.Lock()
	defer l.acceptMu.Unlock()

	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return nil, net.ErrClosed
	}
	l.accepts++
	acceptEv := l.acceptEv
	closeEv := l.closeEv
	l.mu.Unlock()

	defer func() {
		l.mu.Lock()
		l.accepts--
		l.releaseEventsLocked()
		l.mu.Unlock()
	}()

	for {
		l.mu.Lock()
		if l.closed {
			l.mu.Unlock()
			return nil, net.ErrClosed
		}
		h := l.curH
		l.curH = 0
		l.mu.Unlock()

		var err error
		if h == 0 || h == windows.InvalidHandle {
			h, err = l.createInstance(false)
			if err != nil {
				l.mu.Lock()
				closed := l.closed
				l.mu.Unlock()
				if closed {
					return nil, net.ErrClosed
				}
				return nil, err
			}
		}

		// Pre-create next pipe instance so concurrent clients never see ERROR_PIPE_BUSY.
		if nextH, nerr := l.createInstance(false); nerr == nil {
			l.mu.Lock()
			if l.closed {
				l.mu.Unlock()
				_ = windows.CloseHandle(nextH)
				_ = windows.CloseHandle(h)
				return nil, net.ErrClosed
			}
			l.curH = nextH
			l.mu.Unlock()
		}

		_ = windows.ResetEvent(acceptEv)
		var ov windows.Overlapped
		ov.HEvent = acceptEv

		err = windows.ConnectNamedPipe(h, &ov)
		if err == windows.ERROR_PIPE_CONNECTED {
			return newWinPipeConn(h, l.path)
		}
		if err == windows.ERROR_IO_PENDING {
			waitRes, werr := windows.WaitForMultipleObjects([]windows.Handle{acceptEv, closeEv}, false, windows.INFINITE)
			if werr != nil {
				_ = windows.CancelIoEx(h, &ov)
				var ignored uint32
				_ = windows.GetOverlappedResult(h, &ov, &ignored, true)
				_ = windows.CloseHandle(h)
				return nil, werr
			}
			if waitRes == windows.WAIT_OBJECT_0+1 {
				_ = windows.CancelIoEx(h, &ov)
				var ignored uint32
				_ = windows.GetOverlappedResult(h, &ov, &ignored, true)
				_ = windows.CloseHandle(h)
				return nil, net.ErrClosed
			}
			var transferred uint32
			err = windows.GetOverlappedResult(h, &ov, &transferred, false)
		}
		if err != nil {
			_ = windows.CloseHandle(h)
			l.mu.Lock()
			closed := l.closed
			l.mu.Unlock()
			if closed {
				return nil, net.ErrClosed
			}
			if errors.Is(err, windows.ERROR_NO_DATA) {
				continue
			}
			return nil, err
		}
		return newWinPipeConn(h, l.path)
	}
}

func (l *winPipeListener) Close() error {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return nil
	}
	l.closed = true
	if l.closeEv != 0 {
		_ = windows.SetEvent(l.closeEv)
	}
	if l.curH != 0 && l.curH != windows.InvalidHandle {
		_ = windows.CloseHandle(l.curH)
		l.curH = 0
	}
	l.releaseEventsLocked()
	l.mu.Unlock()
	return nil
}

func (l *winPipeListener) Addr() net.Addr { return winPipeAddr(l.path) }

// DialDaemonContext connects to a Windows Named Pipe endpoint with timeout and
// context cancellation support.
func DialDaemonContext(ctx context.Context, endpoint string, timeout time.Duration) (net.Conn, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	deadline := time.Time{}
	if timeout > 0 {
		deadline = time.Now().Add(timeout)
	}
	if dl, ok := ctx.Deadline(); ok && (deadline.IsZero() || dl.Before(deadline)) {
		deadline = dl
	}
	pathPtr, err := windows.UTF16PtrFromString(endpoint)
	if err != nil {
		return nil, err
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		h, err := windows.CreateFile(
			pathPtr,
			windows.GENERIC_READ|windows.GENERIC_WRITE,
			0,
			nil,
			windows.OPEN_EXISTING,
			windows.FILE_FLAG_OVERLAPPED|windows.SECURITY_SQOS_PRESENT|windows.SECURITY_IDENTIFICATION,
			0,
		)
		if err == nil {
			return newWinPipeConn(h, endpoint)
		}
		if !errors.Is(err, windows.ERROR_PIPE_BUSY) {
			return nil, err
		}
		if !deadline.IsZero() && !time.Now().Before(deadline) {
			return nil, winTimeoutError{}
		}
		waitMs := uint32(50)
		if !deadline.IsZero() {
			if rem := time.Until(deadline); rem < 50*time.Millisecond {
				if rem <= 0 {
					return nil, winTimeoutError{}
				}
				waitMs = max(uint32(1), uint32(rem/time.Millisecond))
			}
		}
		_ = waitNamedPipe(pathPtr, waitMs)
	}
}

// winPipeConn implements net.Conn over an overlapped Windows Named Pipe handle
// with reference-counted handle teardown (preventing CloseHandle while an I/O
// is in flight) and reused per-direction manual-reset Win32 events (zero
// goroutine or CreateEvent allocations per Read/Write).
type winPipeConn struct {
	path string

	mu            sync.Mutex
	h             windows.Handle
	closed        bool
	ioRefs        int
	closeEv       windows.Handle
	readEv        windows.Handle
	writeEv       windows.Handle
	readDlEv      windows.Handle
	writeDlEv     windows.Handle
	readDeadline  time.Time
	writeDeadline time.Time

	readMu  sync.Mutex
	writeMu sync.Mutex
}

func newWinPipeConn(h windows.Handle, path string) (*winPipeConn, error) {
	evs := make([]windows.Handle, 5)
	for i := range evs {
		ev, err := windows.CreateEvent(nil, 1, 0, nil)
		if err != nil {
			for j := 0; j < i; j++ {
				_ = windows.CloseHandle(evs[j])
			}
			_ = windows.CloseHandle(h)
			return nil, err
		}
		evs[i] = ev
	}
	return &winPipeConn{
		path:      path,
		h:         h,
		closeEv:   evs[0],
		readEv:    evs[1],
		writeEv:   evs[2],
		readDlEv:  evs[3],
		writeDlEv: evs[4],
	}, nil
}

func (c *winPipeConn) acquireIO(isRead bool) (h, ioEv, closeEv, dlEv windows.Handle, dl time.Time, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.h == 0 || c.h == windows.InvalidHandle {
		return 0, 0, 0, 0, time.Time{}, false
	}
	c.ioRefs++
	if isRead {
		_ = windows.ResetEvent(c.readEv)
		_ = windows.ResetEvent(c.readDlEv)
		return c.h, c.readEv, c.closeEv, c.readDlEv, c.readDeadline, true
	}
	_ = windows.ResetEvent(c.writeEv)
	_ = windows.ResetEvent(c.writeDlEv)
	return c.h, c.writeEv, c.closeEv, c.writeDlEv, c.writeDeadline, true
}

func (c *winPipeConn) releaseIO() {
	c.mu.Lock()
	c.ioRefs--
	c.finalizeHandlesLocked()
	c.mu.Unlock()
}

func (c *winPipeConn) finalizeHandlesLocked() {
	if !c.closed || c.ioRefs > 0 {
		return
	}
	if c.h != 0 && c.h != windows.InvalidHandle {
		_ = windows.CloseHandle(c.h)
		c.h = 0
	}
	for _, hp := range []*windows.Handle{&c.closeEv, &c.readEv, &c.writeEv, &c.readDlEv, &c.writeDlEv} {
		if *hp != 0 {
			_ = windows.CloseHandle(*hp)
			*hp = 0
		}
	}
}

func (c *winPipeConn) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	c.readMu.Lock()
	defer c.readMu.Unlock()
	return c.overlappedIO(p, true)
}

func (c *winPipeConn) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return c.overlappedIO(p, false)
}

func (c *winPipeConn) overlappedIO(buf []byte, isRead bool) (int, error) {
	h, ioEv, closeEv, dlEv, dl, ok := c.acquireIO(isRead)
	if !ok {
		return 0, net.ErrClosed
	}
	defer c.releaseIO()
	// Keep caller's buffer alive across the entire asynchronous overlapped I/O
	// lifetime until GetOverlappedResult / CancelIoEx finishes.
	defer runtime.KeepAlive(buf)

	if !dl.IsZero() && !time.Now().Before(dl) {
		return 0, winTimeoutError{}
	}

	var ov windows.Overlapped
	ov.HEvent = ioEv

	var err error
	if isRead {
		err = winOverlappedFileIO(procReadFile, h, buf, &ov)
	} else {
		err = winOverlappedFileIO(procWriteFile, h, buf, &ov)
	}
	if err == nil {
		var n uint32
		if gerr := windows.GetOverlappedResult(h, &ov, &n, false); gerr != nil {
			if isRead && (errors.Is(gerr, windows.ERROR_BROKEN_PIPE) || errors.Is(gerr, windows.ERROR_PIPE_NOT_CONNECTED)) {
				return 0, io.EOF
			}
			return int(n), gerr
		}
		return int(n), nil
	}
	if !errors.Is(err, windows.ERROR_IO_PENDING) {
		if isRead && (errors.Is(err, windows.ERROR_BROKEN_PIPE) || errors.Is(err, windows.ERROR_PIPE_NOT_CONNECTED)) {
			return 0, io.EOF
		}
		return 0, err
	}

	waitHandles := []windows.Handle{ioEv, closeEv, dlEv}
	timedOut := false
	for {
		waitMs := uint32(windows.INFINITE)
		if !dl.IsZero() {
			rem := time.Until(dl)
			if rem <= 0 {
				timedOut = true
				_ = windows.CancelIoEx(h, &ov)
				break
			}
			ms := rem / time.Millisecond
			if ms <= 0 {
				ms = 1
			}
			if ms > 0x7fffffff {
				ms = 0x7fffffff
			}
			waitMs = uint32(ms)
		}

		res, werr := windows.WaitForMultipleObjects(waitHandles, false, waitMs)
		if werr != nil {
			_ = windows.CancelIoEx(h, &ov)
			var n uint32
			_ = windows.GetOverlappedResult(h, &ov, &n, true)
			return int(n), werr
		}
		switch res {
		case windows.WAIT_OBJECT_0:
			// Overlapped I/O completed.
			goto finish
		case windows.WAIT_OBJECT_0 + 1:
			// Connection closed.
			_ = windows.CancelIoEx(h, &ov)
			var n uint32
			_ = windows.GetOverlappedResult(h, &ov, &n, true)
			return 0, net.ErrClosed
		case windows.WAIT_OBJECT_0 + 2:
			// Deadline updated; re-read under lock and reset dlEv.
			c.mu.Lock()
			if c.closed {
				c.mu.Unlock()
				_ = windows.CancelIoEx(h, &ov)
				var n uint32
				_ = windows.GetOverlappedResult(h, &ov, &n, true)
				return 0, net.ErrClosed
			}
			_ = windows.ResetEvent(dlEv)
			if isRead {
				dl = c.readDeadline
			} else {
				dl = c.writeDeadline
			}
			c.mu.Unlock()
		case uint32(windows.WAIT_TIMEOUT):
			if !dl.IsZero() && time.Now().Before(dl) {
				// Deadline exceeded 0x7fffffff ms (~24.8 days) wait slice; keep waiting.
				continue
			}
			timedOut = true
			_ = windows.CancelIoEx(h, &ov)
			goto finish
		default:
			_ = windows.CancelIoEx(h, &ov)
			goto finish
		}
	}

finish:
	var n uint32
	gerr := windows.GetOverlappedResult(h, &ov, &n, true)
	if gerr == nil {
		return int(n), nil
	}
	if timedOut && errors.Is(gerr, windows.ERROR_OPERATION_ABORTED) {
		return 0, winTimeoutError{}
	}
	c.mu.Lock()
	closed := c.closed
	c.mu.Unlock()
	if closed {
		return 0, net.ErrClosed
	}
	if isRead && (errors.Is(gerr, windows.ERROR_BROKEN_PIPE) || errors.Is(gerr, windows.ERROR_PIPE_NOT_CONNECTED)) {
		return 0, io.EOF
	}
	return int(n), gerr
}

func (c *winPipeConn) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	if c.closeEv != 0 {
		_ = windows.SetEvent(c.closeEv)
	}
	if c.h != 0 && c.h != windows.InvalidHandle && c.ioRefs > 0 {
		_ = windows.CancelIoEx(c.h, nil)
	}
	c.finalizeHandlesLocked()
	c.mu.Unlock()
	return nil
}

func (c *winPipeConn) LocalAddr() net.Addr  { return winPipeAddr(c.path) }
func (c *winPipeConn) RemoteAddr() net.Addr { return winPipeAddr(c.path) }

func (c *winPipeConn) SetDeadline(t time.Time) error {
	c.mu.Lock()
	if !c.closed {
		c.readDeadline = t
		c.writeDeadline = t
		if c.readDlEv != 0 {
			_ = windows.SetEvent(c.readDlEv)
		}
		if c.writeDlEv != 0 {
			_ = windows.SetEvent(c.writeDlEv)
		}
	}
	c.mu.Unlock()
	return nil
}

func (c *winPipeConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	if !c.closed {
		c.readDeadline = t
		if c.readDlEv != 0 {
			_ = windows.SetEvent(c.readDlEv)
		}
	}
	c.mu.Unlock()
	return nil
}

func (c *winPipeConn) SetWriteDeadline(t time.Time) error {
	c.mu.Lock()
	if !c.closed {
		c.writeDeadline = t
		if c.writeDlEv != 0 {
			_ = windows.SetEvent(c.writeDlEv)
		}
	}
	c.mu.Unlock()
	return nil
}
