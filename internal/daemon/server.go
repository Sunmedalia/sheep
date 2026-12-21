package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"sync"
	"time"

	"dodo/internal/clipboard"
	"dodo/internal/terminal"
	"github.com/gdamore/tcell/v3"
	"github.com/gdamore/tcell/v3/tty"
)

// AttachConnection carries an initialized remote screen ready to be installed
// into the UI event loop.
type AttachConnection struct {
	ProjectSwitch bool
	ProjectView   *ProjectView
	ViewWorkspace int
	ViewTab       int
	Notice        string
	Screen        tcell.Screen
	ColorTTY      *terminal.ColorTty
	RemoteTTY     *RemoteTty
	TargetDir     string
	TargetFile    string
	WorkspaceMode string
	ClientEnv     map[string]string
	IconCaps      terminal.IconCapabilities
	ToolEnv       map[string]string
	Multiplexer   string
	Term          string
	ColorFGBG     string
	NoColor       bool
	SSH           bool
}

// StateSnapshot holds live workspace metadata reported by App to the daemon server.
type StateSnapshot struct {
	AgentErrors        int
	UnreadDone         int
	Root               string
	Attached           bool
	AttachedClients    int
	OpenDocs           int
	DirtyDocs          int
	Terminals          int
	ForwardedPorts     int
	ActiveAgents       int
	PendingPermissions int
	PendingReviews     int
	WorkspaceMode      string
	ActiveLanes        int
	RunningLanes       int
}

// ShutdownOptions carries parameters for ModeShutdown RPC requests.
type ShutdownOptions struct {
	Force       bool
	IdleOnly    bool
	KeepSession bool
	Timeout     time.Duration
}

// Server listens on a Unix domain socket and brokers client attach, ping, and
// shutdown requests for a single Dodo workspace daemon.
type Server struct {
	id         string
	sockPath   string
	metaPath   string
	configPath string
	version    string
	buildID    string
	binaryHash string
	startedAt  time.Time

	listener net.Listener

	attachCh          chan AttachConnection
	reloadCh          chan struct{}
	shutdownCh        chan struct{}
	shutOnce          sync.Once
	beginShutdownOnce sync.Once
	closeOnce         sync.Once

	firstAttachCh   chan struct{}
	firstAttachOnce sync.Once

	stateMu                sync.RWMutex
	state                  StateSnapshot
	cachedRawRoot          string
	cachedCanonRoot        string
	lastAttachedAt         time.Time
	shutdownHandler        func(force bool, timeout time.Duration) error
	idleShutdownHandler    func(force, idleOnly bool, timeout time.Duration) error
	shutdownOptionsHandler func(opts ShutdownOptions) error
	controlHandler         func(ctx context.Context, action string, payload json.RawMessage) (json.RawMessage, error)
	subscribeHandler       func(ctx context.Context, payload json.RawMessage, emit func(json.RawMessage) error) error

	wg sync.WaitGroup
}

func NewServer(id, sockPath, metaPath, configPath, version, initialRoot string) (*Server, error) {
	if !Supported() {
		return nil, ErrUnsupported
	}
	ln, err := ListenDaemon(sockPath)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	s := &Server{
		id:            id,
		sockPath:      sockPath,
		metaPath:      metaPath,
		configPath:    CanonicalPath(configPath),
		version:       version,
		binaryHash:    CurrentBinaryHash(),
		startedAt:     now,
		listener:      ln,
		attachCh:      make(chan AttachConnection, 4),
		reloadCh:      make(chan struct{}, 1),
		shutdownCh:    make(chan struct{}),
		firstAttachCh: make(chan struct{}),
		state: StateSnapshot{
			Root: CanonicalPath(initialRoot),
		},
	}
	if err := s.writeMetadataLocked(); err != nil {
		_ = ln.Close()
		RemoveFiles(sockPath, metaPath)
		return nil, err
	}
	return s, nil
}

// SetBuildIdentity records the daemon binary's build ID (and optional override
// binary hash) so attaching clients can detect binary upgrades smoothly.
func (s *Server) SetBuildIdentity(buildID, binaryHash string) {
	s.stateMu.Lock()
	s.buildID = buildID
	if binaryHash != "" {
		s.binaryHash = binaryHash
	}
	select {
	case <-s.shutdownCh:
	default:
		_ = s.writeMetadataLocked()
	}
	s.stateMu.Unlock()
}

func (s *Server) ConfigPath() string                { return s.configPath }
func (s *Server) ID() string                        { return s.id }
func (s *Server) SocketPath() string                { return s.sockPath }
func (s *Server) MetaPath() string                  { return s.metaPath }
func (s *Server) AttachCh() <-chan AttachConnection { return s.attachCh }
func (s *Server) ReloadCh() <-chan struct{}         { return s.reloadCh }
func (s *Server) ShutdownCh() <-chan struct{}       { return s.shutdownCh }

func (s *Server) RequestShutdown() {
	s.shutOnce.Do(func() { close(s.shutdownCh) })
}

// BeginShutdown stops accepting new connections and removes socket/metadata
// files immediately (without waiting for in-flight RPC handlers) so new
// clients never discover or attach to a daemon that is already shutting down.
func (s *Server) BeginShutdown() {
	s.beginShutdownOnce.Do(func() {
		s.RequestShutdown()
		_ = s.listener.Close()
		s.stateMu.Lock()
		RemoveFiles(s.sockPath, s.metaPath)
		s.stateMu.Unlock()
	})
}

// SetShutdownHandler installs a synchronous callback invoked when a client
// sends ModeShutdown. Returning ErrUnsavedChanges (or any error) rejects the
// shutdown request and keeps the daemon running.
func (s *Server) SetShutdownHandler(fn func(force bool, timeout time.Duration) error) {
	s.stateMu.Lock()
	s.shutdownHandler = fn
	s.stateMu.Unlock()
}

// SetShutdownHandlerWithOptions installs a shutdown callback that receives
// both force and idleOnly flags so idle-only batch shutdowns can atomically
// refuse attached sessions or running terminals before committing exit.
func (s *Server) SetShutdownHandlerWithOptions(fn func(force, idleOnly bool, timeout time.Duration) error) {
	s.stateMu.Lock()
	s.idleShutdownHandler = fn
	s.stateMu.Unlock()
}

// SetShutdownOptionsHandler installs a shutdown callback receiving full ShutdownOptions
// including Force, IdleOnly, KeepSession, and Timeout.
func (s *Server) SetShutdownOptionsHandler(fn func(opts ShutdownOptions) error) {
	s.stateMu.Lock()
	s.shutdownOptionsHandler = fn
	s.stateMu.Unlock()
}

// SetControlHandler installs the handler invoked for ModeControl RPC requests
// (such as `dodo mux list/capture/send/wait/exec/split`).
func (s *Server) SetControlHandler(fn func(ctx context.Context, action string, payload json.RawMessage) (json.RawMessage, error)) {
	s.stateMu.Lock()
	s.controlHandler = fn
	s.stateMu.Unlock()
}

// SetSubscribeHandler installs the handler invoked for streaming ModeSubscribe
// requests (such as `dodo mux events` and `dodo mux follow`).
func (s *Server) SetSubscribeHandler(fn func(ctx context.Context, payload json.RawMessage, emit func(json.RawMessage) error) error) {
	s.stateMu.Lock()
	s.subscribeHandler = fn
	s.stateMu.Unlock()
}

func (s *Server) UpdateState(st StateSnapshot) {
	s.stateMu.Lock()
	wasAttached := s.state.Attached
	prevClients := s.state.AttachedClients
	if st.Root != "" {
		if st.Root == s.cachedRawRoot && s.cachedCanonRoot != "" {
			st.Root = s.cachedCanonRoot
		} else {
			canon := CanonicalPath(st.Root)
			s.cachedRawRoot = st.Root
			s.cachedCanonRoot = canon
			st.Root = canon
		}
	} else {
		st.Root = s.state.Root
	}
	if st.AttachedClients < 0 {
		st.AttachedClients = 0
	}
	if st.AttachedClients > 0 {
		st.Attached = true
	} else if st.Attached {
		st.AttachedClients = 1
	}
	st.WorkspaceMode = NormalizeWorkspaceMode(st.WorkspaceMode)
	if st.ActiveLanes < 0 {
		st.ActiveLanes = 0
	}
	if st.RunningLanes < 0 {
		st.RunningLanes = 0
	}
	if st == s.state {
		s.stateMu.Unlock()
		return
	}
	s.state = st
	if (st.Attached && !wasAttached) || st.AttachedClients > prevClients {
		s.lastAttachedAt = time.Now().UTC()
	}
	select {
	case <-s.shutdownCh:
	default:
		_ = s.writeMetadataLocked()
	}
	s.stateMu.Unlock()
}

func (s *Server) writeMetadataLocked() error {
	meta := Metadata{
		ProtocolVersion:    ProtocolVersion,
		ID:                 s.id,
		PID:                os.Getpid(),
		Root:               s.state.Root,
		ConfigPath:         s.configPath,
		SocketPath:         s.sockPath,
		Version:            s.version,
		BuildID:            s.buildID,
		BinaryHash:         s.binaryHash,
		StartedAt:          s.startedAt,
		Attached:           s.state.Attached,
		AttachedClients:    s.state.AttachedClients,
		LastAttachedAt:     s.lastAttachedAt,
		OpenDocs:           s.state.OpenDocs,
		DirtyDocs:          s.state.DirtyDocs,
		Terminals:          s.state.Terminals,
		ForwardedPorts:     s.state.ForwardedPorts,
		ActiveAgents:       s.state.ActiveAgents,
		PendingPermissions: s.state.PendingPermissions,
		PendingReviews:     s.state.PendingReviews,
		WorkspaceMode:      s.state.WorkspaceMode,
		ActiveLanes:        s.state.ActiveLanes,
		RunningLanes:       s.state.RunningLanes,
	}
	return WriteMetadata(s.metaPath, meta)
}

func (s *Server) currentWelcome(ok bool, errMsg string) WelcomeResponse {
	s.stateMu.RLock()
	st := s.state
	buildID := s.buildID
	binaryHash := s.binaryHash
	s.stateMu.RUnlock()
	return WelcomeResponse{
		ProjectSwitch:      true,
		AgentErrors:        st.AgentErrors,
		UnreadDone:         st.UnreadDone,
		OK:                 ok,
		Error:              errMsg,
		ProtocolVersion:    ProtocolVersion,
		Version:            s.version,
		BuildID:            buildID,
		BinaryHash:         binaryHash,
		ID:                 s.id,
		PID:                os.Getpid(),
		Root:               st.Root,
		Attached:           st.Attached,
		AttachedClients:    st.AttachedClients,
		OpenDocs:           st.OpenDocs,
		DirtyDocs:          st.DirtyDocs,
		Terminals:          st.Terminals,
		ForwardedPorts:     st.ForwardedPorts,
		ActiveAgents:       st.ActiveAgents,
		PendingPermissions: st.PendingPermissions,
		PendingReviews:     st.PendingReviews,
		WorkspaceMode:      st.WorkspaceMode,
		ActiveLanes:        st.ActiveLanes,
		RunningLanes:       st.RunningLanes,
		StartedAt:          s.startedAt,
		SafeShutdown:       true,
		IdleShutdown:       true,
	}
}

// Start begins accepting client connections. If initialAttachTimeout > 0, the
// daemon shuts down automatically if no client attaches within that window.
func (s *Server) Start(initialAttachTimeout time.Duration) {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.acceptLoop()
	}()
	if initialAttachTimeout > 0 {
		go func() {
			timer := time.NewTimer(initialAttachTimeout)
			defer timer.Stop()
			select {
			case <-s.firstAttachCh:
			case <-s.shutdownCh:
			case <-timer.C:
				s.RequestShutdown()
			}
		}()
	}
}

func (s *Server) acceptLoop() {
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			select {
			case <-s.shutdownCh:
				return
			default:
				time.Sleep(10 * time.Millisecond)
				continue
			}
		}
		s.wg.Add(1)
		go func(c net.Conn) {
			defer s.wg.Done()
			s.handleConn(c)
		}(conn)
	}
}

func (s *Server) handleConn(conn net.Conn) {
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	typ, payload, err := ReadFrame(conn)
	if err != nil || typ != FrameHello {
		_ = conn.Close()
		return
	}
	var hello HelloRequest
	if err := DecodeJSONFrame(payload, &hello); err != nil {
		_ = WriteJSONFrame(conn, FrameWelcome, s.currentWelcome(false, "invalid handshake payload"))
		_ = conn.Close()
		return
	}
	if hello.ProtocolVersion != ProtocolVersion {
		_ = WriteJSONFrame(conn, FrameWelcome, s.currentWelcome(false, fmt.Sprintf("protocol version mismatch: client=%d daemon=%d", hello.ProtocolVersion, ProtocolVersion)))
		_ = conn.Close()
		return
	}

	switch hello.Mode {
	case ModePing:
		_ = WriteJSONFrame(conn, FrameWelcome, s.currentWelcome(true, ""))
		_ = conn.Close()
		return
	case ModeShutdown:
		s.handleShutdown(conn, hello)
		return
	case ModeReloadConfig:
		s.handleReloadConfig(conn)
		return
	case ModeControl:
		s.handleControl(conn, hello)
		return
	case ModeSubscribe:
		s.handleSubscribe(conn, hello)
		return
	case ModeAttach:
		s.handleAttach(conn, hello)
	default:
		_ = WriteJSONFrame(conn, FrameWelcome, s.currentWelcome(false, "unknown mode: "+hello.Mode))
		_ = conn.Close()
	}
}

func (s *Server) handleShutdown(conn net.Conn, hello HelloRequest) {
	defer conn.Close()
	s.stateMu.RLock()
	fullOptHandler := s.shutdownOptionsHandler
	optHandler := s.idleShutdownHandler
	handler := s.shutdownHandler
	st := s.state
	s.stateMu.RUnlock()

	checkTimeout := 1500 * time.Millisecond
	if hello.TimeoutMs > 0 {
		checkTimeout = time.Duration(hello.TimeoutMs) * time.Millisecond
	}

	var err error
	if fullOptHandler != nil {
		err = fullOptHandler(ShutdownOptions{
			Force:       hello.Force,
			IdleOnly:    hello.IdleOnly,
			KeepSession: hello.KeepSession,
			Timeout:     checkTimeout,
		})
	} else if optHandler != nil {
		err = optHandler(hello.Force, hello.IdleOnly, checkTimeout)
	} else {
		if !hello.Force && hello.IdleOnly {
			if st.Attached || st.AttachedClients > 0 {
				err = &ShutdownRefusedError{
					Message: attachedRefusalMessage(st.Root, st.AttachedClients),
				}
			} else if st.Terminals > 0 {
				err = &ShutdownRefusedError{
					Message: fmt.Sprintf("cannot stop active daemon for %s: %d running terminal(s)", st.Root, st.Terminals),
				}
			} else if st.ForwardedPorts > 0 {
				err = &ShutdownRefusedError{
					Message: fmt.Sprintf("cannot stop active daemon for %s: %d forwarded port(s)", st.Root, st.ForwardedPorts),
				}
			} else if st.ActiveAgents > 0 || st.PendingPermissions > 0 || st.RunningLanes > 0 {
				err = &ShutdownRefusedError{
					Message: activeWorkRefusalMessage(st.Root, st.ActiveAgents, st.PendingPermissions, st.RunningLanes),
				}
			}
		}
		if err == nil {
			if handler != nil {
				err = handler(hello.Force, checkTimeout)
			} else if !hello.Force && st.DirtyDocs > 0 {
				err = &UnsavedChangesError{
					Root:      st.Root,
					DirtyDocs: st.DirtyDocs,
				}
			}
		}
	}
	if err != nil {
		resp := s.currentWelcome(false, err.Error())
		switch {
		case errors.Is(err, ErrUnsavedChanges):
			resp.Code = CodeUnsavedChanges
			var ue *UnsavedChangesError
			if errors.As(err, &ue) && ue.DirtyDocs > 0 {
				resp.DirtyDocs = ue.DirtyDocs
			}
		case errors.Is(err, ErrShutdownInProgress):
			resp.Code = CodeShutdownInProgress
		case errors.Is(err, ErrShutdownTimeout):
			resp.Code = CodeShutdownTimeout
		default:
			resp.Code = CodeShutdownRefused
		}
		_ = WriteJSONFrame(conn, FrameWelcome, resp)
		return
	}
	_ = WriteJSONFrame(conn, FrameWelcome, s.currentWelcome(true, ""))
	s.RequestShutdown()
}

func (s *Server) handleReloadConfig(conn net.Conn) {
	defer conn.Close()
	select {
	case <-s.shutdownCh:
		_ = WriteJSONFrame(conn, FrameWelcome, s.currentWelcome(false, "Dodo daemon is shutting down"))
		return
	default:
	}
	select {
	case s.reloadCh <- struct{}{}:
	default:
	}
	_ = WriteJSONFrame(conn, FrameWelcome, s.currentWelcome(true, ""))
}

func (s *Server) handleControl(conn net.Conn, hello HelloRequest) {
	defer conn.Close()
	select {
	case <-s.shutdownCh:
		_ = WriteJSONFrame(conn, FrameWelcome, s.currentWelcome(false, "Dodo daemon is shutting down"))
		return
	default:
	}
	// Receiving a control request keeps a freshly spawned daemon alive even if
	// no interactive TUI has attached yet.
	s.firstAttachOnce.Do(func() { close(s.firstAttachCh) })

	s.stateMu.RLock()
	handler := s.controlHandler
	s.stateMu.RUnlock()
	if handler == nil {
		resp := s.currentWelcome(false, "daemon does not support mux control RPC")
		resp.Code = CodeControlUnsupported
		_ = WriteJSONFrame(conn, FrameWelcome, resp)
		return
	}

	_ = conn.SetReadDeadline(time.Time{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Cancel ctx when the daemon shuts down or client disconnects mid-request.
	stopWatch := make(chan struct{})
	defer close(stopWatch)
	go func() {
		select {
		case <-s.shutdownCh:
			cancel()
			_ = conn.SetDeadline(time.Now())
		case <-stopWatch:
		}
	}()
	go func() {
		var buf [1]byte
		_, err := conn.Read(buf[:])
		if err != nil {
			cancel()
		}
	}()

	result, err := handler(ctx, hello.ControlAction, hello.ControlPayload)
	if err != nil {
		resp := s.currentWelcome(false, err.Error())
		var ce *ControlError
		if errors.As(err, &ce) {
			resp.Code = ce.Code
			resp.ControlResult = ce.Payload
		}
		_ = WriteJSONFrame(conn, FrameWelcome, resp)
		return
	}
	resp := s.currentWelcome(true, "")
	resp.ControlResult = result
	_ = WriteJSONFrame(conn, FrameWelcome, resp)
}

func (s *Server) handleSubscribe(conn net.Conn, hello HelloRequest) {
	defer conn.Close()
	select {
	case <-s.shutdownCh:
		_ = WriteJSONFrame(conn, FrameWelcome, s.currentWelcome(false, "Dodo daemon is shutting down"))
		return
	default:
	}
	s.firstAttachOnce.Do(func() { close(s.firstAttachCh) })

	s.stateMu.RLock()
	handler := s.subscribeHandler
	s.stateMu.RUnlock()
	if handler == nil {
		resp := s.currentWelcome(false, "daemon does not support mux event streaming")
		resp.Code = CodeControlUnsupported
		_ = WriteJSONFrame(conn, FrameWelcome, resp)
		return
	}

	_ = conn.SetReadDeadline(time.Time{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	stopWatch := make(chan struct{})
	defer close(stopWatch)
	go func() {
		select {
		case <-s.shutdownCh:
			cancel()
			_ = conn.SetDeadline(time.Now())
		case <-stopWatch:
		}
	}()
	go func() {
		var buf [1]byte
		_, err := conn.Read(buf[:])
		if err != nil {
			cancel()
		}
	}()

	var writeMu sync.Mutex
	sentWelcome := false
	ensureWelcome := func() error {
		writeMu.Lock()
		defer writeMu.Unlock()
		if sentWelcome {
			return nil
		}
		sentWelcome = true
		return WriteJSONFrame(conn, FrameWelcome, s.currentWelcome(true, ""))
	}
	emit := func(raw json.RawMessage) error {
		if err := ensureWelcome(); err != nil {
			return err
		}
		if len(raw) == 0 {
			return nil
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		return WriteFrame(conn, FrameEvent, raw)
	}

	wasWelcomeSent := func() bool {
		writeMu.Lock()
		defer writeMu.Unlock()
		return sentWelcome
	}

	// Send Welcome immediately after validation when handler emits or finishes cleanly,
	// or allow handler to return an upfront validation error before Welcome is sent.
	err := handler(ctx, hello.ControlPayload, emit)
	if err != nil && !wasWelcomeSent() {
		resp := s.currentWelcome(false, err.Error())
		var ce *ControlError
		if errors.As(err, &ce) {
			resp.Code = ce.Code
			resp.ControlResult = ce.Payload
		}
		writeMu.Lock()
		_ = WriteJSONFrame(conn, FrameWelcome, resp)
		writeMu.Unlock()
		return
	}
	if !wasWelcomeSent() {
		_ = ensureWelcome()
	}
	writeMu.Lock()
	_ = WriteJSONFrame(conn, FrameDetach, DetachPayload{Reason: DetachShutdown})
	writeMu.Unlock()
}

func (s *Server) handleAttach(conn net.Conn, hello HelloRequest) {
	select {
	case <-s.shutdownCh:
		_ = WriteJSONFrame(conn, FrameWelcome, s.currentWelcome(false, "Dodo daemon is shutting down"))
		_ = conn.Close()
		return
	default:
	}
	_ = conn.SetReadDeadline(time.Time{})
	// Send Welcome BEFORE Screen.Init so the client enters raw mode and starts
	// proxying terminal capability probe replies back to tcell.
	if err := WriteJSONFrame(conn, FrameWelcome, s.currentWelcome(true, "")); err != nil {
		_ = conn.Close()
		return
	}
	rt := NewRemoteTty(conn, tty.WindowSize{
		Width:       hello.Width,
		Height:      hello.Height,
		PixelWidth:  hello.PixelWidth,
		PixelHeight: hello.PixelHeight,
	})
	clientEnv := FilterClientEnv(hello.Env)
	_ = rt.SetWriteDeadline(time.Now().Add(3 * time.Second))
	screen, colorTTY, err := InitRemoteScreen(rt, clientEnv)
	_ = rt.SetWriteDeadline(time.Time{})
	if err != nil {
		rt.SetDetachNotice(DetachError, "failed to initialize terminal screen: "+err.Error(), 1)
		_ = rt.SetWriteDeadline(time.Now().Add(300 * time.Millisecond))
		_ = rt.Close()
		return
	}
	ac := AttachConnection{
		ProjectSwitch: hello.ProjectSwitch,
		ProjectView:   hello.ProjectView,
		ViewWorkspace: hello.ViewWorkspace,
		ViewTab:       hello.ViewTab,
		Notice:        hello.Notice,
		Screen:        screen,
		ColorTTY:      colorTTY,
		RemoteTTY:     rt,
		TargetDir:     CanonicalPath(hello.TargetDir),
		TargetFile:    CanonicalPath(hello.TargetFile),
		WorkspaceMode: NormalizeWorkspaceMode(hello.WorkspaceMode),
		ClientEnv:     clientEnv,
		IconCaps:      DetectClientIconCapabilities(clientEnv),
		ToolEnv:       FilterToolEnv(hello.ToolEnv),
		Multiplexer:   string(clipboard.ParseMultiplexer(hello.Multiplexer)),
		Term:          hello.Env["TERM"],
		ColorFGBG:     hello.Env["COLORFGBG"],
		NoColor:       hello.Env["NO_COLOR"] != "",
		SSH:           hello.Env["SSH_CONNECTION"] != "" || hello.Env["SSH_TTY"] != "" || hello.Env["SSH_CLIENT"] != "",
	}
	select {
	case s.attachCh <- ac:
		s.firstAttachOnce.Do(func() { close(s.firstAttachCh) })
	case <-s.shutdownCh:
		rt.SetDetachNotice(DetachShutdown, "Dodo daemon is shutting down", 0)
		_ = rt.SetWriteDeadline(time.Now().Add(300 * time.Millisecond))
		screen.Fini()
	case <-rt.Disconnected():
		_ = rt.SetWriteDeadline(time.Now().Add(200 * time.Millisecond))
		screen.Fini()
	}
}

// Close stops accepting new connections and removes socket and metadata files.
func (s *Server) Close() {
	s.closeOnce.Do(func() {
		s.BeginShutdown()
		s.wg.Wait()
		// Drain any unconsumed attach connections so no client hangs.
		for {
			select {
			case ac := <-s.attachCh:
				ac.RemoteTTY.SetDetachNotice(DetachShutdown, "Dodo daemon stopped", 0)
				_ = ac.RemoteTTY.SetWriteDeadline(time.Now().Add(200 * time.Millisecond))
				ac.Screen.Fini()
			default:
				RemoveFiles(s.sockPath, s.metaPath)
				return
			}
		}
	})
}
