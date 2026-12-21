package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"dodo/internal/toolpath"
)

const (
	maxActiveBgProcs  = 4
	maxHistoryBgProcs = 16
	bgRingCapBytes    = 64 * 1024
	bgLogCapBytes     = 32 * 1024 * 1024
	bgStartupProbe    = 200 * time.Millisecond
)

// BackgroundProcessInfo is an immutable status snapshot of a managed background process.
type BackgroundProcessInfo struct {
	ID             string
	Command        string
	CWD            string
	PID            int
	Running        bool
	ExitCode       int
	StartedAt      time.Time
	EndedAt        time.Time
	TotalBytes     int64
	LogPath        string
	LogTruncated   bool
	SandboxWarning string
	Tail           string
}

type bgProcessEntry struct {
	mu             sync.Mutex
	id             string
	command        string
	cwd            string
	pid            int
	running        bool
	exitCode       int
	startedAt      time.Time
	endedAt        time.Time
	totalBytes     int64
	ring           []byte
	logPath        string
	logFile        *os.File
	logWritten     int64
	logTruncated   bool
	sandboxWarning string
	cmd            *exec.Cmd
	cancel         context.CancelFunc
	jobCloser      io.Closer
	done           chan struct{}
}

func (e *bgProcessEntry) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.totalBytes += int64(len(p))
	if e.logFile != nil && !e.logTruncated {
		rem := bgLogCapBytes - e.logWritten
		if rem > 0 {
			toWrite := p
			if int64(len(toWrite)) > rem {
				toWrite = toWrite[:rem]
				e.logTruncated = true
			}
			if n, err := e.logFile.Write(toWrite); err == nil {
				e.logWritten += int64(n)
			}
		} else {
			e.logTruncated = true
		}
	}
	if len(p) >= bgRingCapBytes {
		e.ring = append(e.ring[:0], p[len(p)-bgRingCapBytes:]...)
	} else {
		need := len(e.ring) + len(p) - bgRingCapBytes
		if need > 0 {
			e.ring = append(e.ring[:0], e.ring[need:]...)
		}
		e.ring = append(e.ring, p...)
	}
	return len(p), nil
}

func (e *bgProcessEntry) snapshot(tailLines int) BackgroundProcessInfo {
	e.mu.Lock()
	defer e.mu.Unlock()
	tail := ""
	if tailLines > 0 && len(e.ring) > 0 {
		tail = tailLinesOf(string(e.ring), tailLines)
	}
	return BackgroundProcessInfo{
		ID:             e.id,
		Command:        e.command,
		CWD:            e.cwd,
		PID:            e.pid,
		Running:        e.running,
		ExitCode:       e.exitCode,
		StartedAt:      e.startedAt,
		EndedAt:        e.endedAt,
		TotalBytes:     e.totalBytes,
		LogPath:        e.logPath,
		LogTruncated:   e.logTruncated,
		SandboxWarning: e.sandboxWarning,
		Tail:           tail,
	}
}

func (e *bgProcessEntry) stop() {
	e.mu.Lock()
	running := e.running
	cmd := e.cmd
	cancel := e.cancel
	closer := e.jobCloser
	e.mu.Unlock()

	if !running {
		return
	}
	terminateCommandProcGroup(cmd)
	select {
	case <-e.done:
		return
	case <-time.After(400 * time.Millisecond):
	}
	if cancel != nil {
		cancel()
	}
	killCommandProcGroup(cmd)
	if closer != nil {
		_ = closer.Close()
	}
	select {
	case <-e.done:
	case <-time.After(2 * time.Second):
	}
}

// BackgroundProcessManager tracks session-scoped long-running processes
// (dev servers, watchers) and reaps their entire process groups on CloseAll.
type BackgroundProcessManager struct {
	mu         sync.Mutex
	host       HostEnv
	scratchDir string
	closed     bool
	seq        int
	entries    map[string]*bgProcessEntry
	order      []string
}

// NewBackgroundProcessManager constructs a session-scoped background process manager.
func NewBackgroundProcessManager(host HostEnv, scratchDir string) *BackgroundProcessManager {
	return &BackgroundProcessManager{
		host:       host,
		scratchDir: scratchDir,
		entries:    map[string]*bgProcessEntry{},
	}
}

// Start launches a detached background process, waits briefly to catch instant
// startup failures, and returns its initial status snapshot.
func (m *BackgroundProcessManager) Start(ctx context.Context, req CommandRequest) (BackgroundProcessInfo, error) {
	if m == nil || m.host == nil {
		return BackgroundProcessInfo{}, errors.New("background process manager is unavailable")
	}
	if m.host.IsRemote() {
		return BackgroundProcessInfo{}, errors.New("background processes are not supported on remote SSH hosts")
	}
	if m.host.ReadOnly() {
		return BackgroundProcessInfo{}, errors.New("workspace is read-only")
	}
	if strings.TrimSpace(req.Command) == "" {
		return BackgroundProcessInfo{}, errors.New("command is required")
	}

	var (
		cwd string
		err error
	)
	if req.AllowOutsideWorkspace {
		cwd, _, err = m.host.PathGuard().ResolveDirExternal(ctx, req.CWD)
	} else {
		cwd, err = m.host.PathGuard().ResolveDir(ctx, req.CWD)
	}
	if err != nil {
		return BackgroundProcessInfo{}, err
	}

	var env []string
	if lh, ok := m.host.(*LocalHostEnv); ok {
		env = lh.buildCommandEnv()
	} else {
		env = SanitizedCommandEnv()
		if b := m.host.Backend(); b != nil {
			if r := b.ToolResolver(); r != nil {
				env = toolpath.ApplyEnv(env, r.ChildEnvPATH(), r.ClientEnv(), nil)
			}
		}
		env = mergeEnvPairs(env, nonInteractiveEnvDefaults)
	}

	procCtx, cancel := context.WithCancel(context.Background())
	cmd, sandboxEnv, sandboxWarn := buildSandboxedShellCommand(procCtx, m.host.WorkspaceRoot(), cwd, req.Command, req.Sandbox, req.SandboxExtraWriteRoots)
	if len(sandboxEnv) > 0 {
		env = mergeEnvPairs(env, sandboxEnv)
	}
	cmd.Env = env
	cmd.Stdin = nil
	ConfigureBackgroundCmd(cmd)

	// CloseAll must see either no launch or a registered process with a waiter.
	// Keep the capacity check, launch and registration in one critical section.
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		cancel()
		return BackgroundProcessInfo{}, errors.New("session is closed")
	}
	active := 0
	for _, e := range m.entries {
		e.mu.Lock()
		if e.running {
			active++
		}
		e.mu.Unlock()
	}
	if active >= maxActiveBgProcs {
		m.mu.Unlock()
		cancel()
		return BackgroundProcessInfo{}, fmt.Errorf("too many active background processes (%d/%d); stop an existing one with BashProcess first", active, maxActiveBgProcs)
	}
	m.seq++
	id := fmt.Sprintf("bg-%d", m.seq)

	entry := &bgProcessEntry{
		id:             id,
		command:        req.Command,
		cwd:            cwd,
		running:        true,
		startedAt:      time.Now(),
		sandboxWarning: sandboxWarn,
		cmd:            cmd,
		cancel:         cancel,
		done:           make(chan struct{}),
	}

	logDir := req.SpillDir
	if logDir == "" {
		logDir = m.scratchDir
	}
	if logDir != "" {
		if err := os.MkdirAll(logDir, 0o700); err == nil {
			logPath := filepath.Join(logDir, fmt.Sprintf("bgproc-%s-%d.log", id, time.Now().UnixNano()))
			if f, ferr := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600); ferr == nil {
				entry.logFile = f
				entry.logPath = logPath
			}
		}
	}

	cmd.Stdout = entry
	cmd.Stderr = entry
	if err := cmd.Start(); err != nil {
		m.mu.Unlock()
		cancel()
		if entry.logFile != nil {
			_ = entry.logFile.Close()
		}
		return BackgroundProcessInfo{}, fmt.Errorf("start background command: %w", err)
	}
	entry.pid = cmd.Process.Pid
	entry.jobCloser = AttachProcessJob(cmd)

	m.entries[id] = entry
	m.order = append(m.order, id)
	m.pruneHistoryLocked()

	go func() {
		waitErr := cmd.Wait()
		killCommandProcGroup(cmd)
		exitCode := 0
		if waitErr != nil {
			var ee *exec.ExitError
			if errors.As(waitErr, &ee) {
				exitCode = ee.ExitCode()
			} else {
				exitCode = -1
			}
		}
		entry.mu.Lock()
		entry.running = false
		entry.exitCode = exitCode
		entry.endedAt = time.Now()
		if entry.logFile != nil {
			_ = entry.logFile.Close()
			entry.logFile = nil
		}
		closer := entry.jobCloser
		entry.jobCloser = nil
		entry.mu.Unlock()
		if closer != nil {
			_ = closer.Close()
		}
		cancel()
		close(entry.done)
	}()

	m.mu.Unlock()

	// Probe briefly so instant startup failures surface immediately.
	select {
	case <-entry.done:
	case <-ctx.Done():
	case <-time.After(bgStartupProbe):
	}
	return entry.snapshot(25), nil
}

func (m *BackgroundProcessManager) pruneHistoryLocked() {
	for len(m.order) > maxHistoryBgProcs {
		evicted := false
		for i, id := range m.order {
			e := m.entries[id]
			if e == nil {
				m.order = append(m.order[:i], m.order[i+1:]...)
				evicted = true
				break
			}
			e.mu.Lock()
			stillRunning := e.running
			e.mu.Unlock()
			if !stillRunning {
				delete(m.entries, id)
				m.order = append(m.order[:i], m.order[i+1:]...)
				evicted = true
				break
			}
		}
		if !evicted {
			break
		}
	}
}

func (m *BackgroundProcessManager) get(id string) (*bgProcessEntry, error) {
	if m == nil {
		return nil, errors.New("background process manager is unavailable")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.entries[strings.TrimSpace(id)]
	if !ok {
		return nil, fmt.Errorf("unknown background process %q", id)
	}
	return e, nil
}

// Status returns current status and a short output tail for process id.
func (m *BackgroundProcessManager) Status(id string) (BackgroundProcessInfo, error) {
	e, err := m.get(id)
	if err != nil {
		return BackgroundProcessInfo{}, err
	}
	return e.snapshot(20), nil
}

// Logs returns the last tailLines lines of combined output for process id.
func (m *BackgroundProcessManager) Logs(id string, tailLines int) (BackgroundProcessInfo, error) {
	e, err := m.get(id)
	if err != nil {
		return BackgroundProcessInfo{}, err
	}
	if tailLines <= 0 {
		tailLines = 80
	}
	if tailLines > 500 {
		tailLines = 500
	}
	return e.snapshot(tailLines), nil
}

// Stop terminates process id (and its entire process group) and returns its final snapshot.
func (m *BackgroundProcessManager) Stop(id string) (BackgroundProcessInfo, error) {
	e, err := m.get(id)
	if err != nil {
		return BackgroundProcessInfo{}, err
	}
	e.stop()
	return e.snapshot(20), nil
}

// List returns snapshots of all tracked background processes in start order.
func (m *BackgroundProcessManager) List() []BackgroundProcessInfo {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	entries := make([]*bgProcessEntry, 0, len(m.order))
	for _, id := range m.order {
		if e := m.entries[id]; e != nil {
			entries = append(entries, e)
		}
	}
	m.mu.Unlock()
	out := make([]BackgroundProcessInfo, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.snapshot(0))
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].StartedAt.Before(out[j].StartedAt)
	})
	return out
}

// CloseAll terminates every running background process and prevents new starts.
func (m *BackgroundProcessManager) CloseAll() {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.closed = true
	entries := make([]*bgProcessEntry, 0, len(m.entries))
	for _, e := range m.entries {
		entries = append(entries, e)
	}
	m.mu.Unlock()

	var wg sync.WaitGroup
	for _, e := range entries {
		wg.Add(1)
		go func(entry *bgProcessEntry) {
			defer wg.Done()
			entry.stop()
		}(e)
	}
	wg.Wait()
}

func tailLinesOf(s string, n int) string {
	if s == "" || n <= 0 {
		return ""
	}
	lines := strings.Split(strings.TrimRight(strings.ReplaceAll(s, "\r\n", "\n"), "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
