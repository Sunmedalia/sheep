package guiserver

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"dodo/internal/daemon"
	"golang.org/x/net/websocket"
)

const (
	wsFrameData    byte = 0x00
	wsFrameControl byte = 0x01
	wsWriteTimeout      = 5 * time.Second
)

// Options configures the local Dodo desktop-engine HTTP/WebSocket API server.
type Options struct {
	ListenAddr          string
	Version             string
	Hub                 *Hub
	DefaultProjectID    string
	AuthToken           string
	ExtraAllowedOrigins []string
	AllowQueryTokenWS   bool
}

// Server serves local REST/WebSocket RPC endpoints for the Dodo desktop client,
// bridging traffic to local or multi-project Dodo daemons (or an in-process WorkspaceManager).
type Server struct {
	hub                 *Hub
	version             string
	authToken           string
	defaultProjectID    string
	allowedHost         string
	allowAnyHost        bool
	extraAllowedOrigins []string
	allowQueryTokenWS   bool

	httpSrv  *http.Server
	listener net.Listener
	addr     string

	mu     sync.Mutex
	closed bool
}

// New constructs a Server ready to Start.
func New(opts Options) (*Server, error) {
	if opts.Hub == nil {
		return nil, errors.New("guiserver requires a Hub")
	}
	listenAddr := strings.TrimSpace(opts.ListenAddr)
	if listenAddr == "" {
		listenAddr = "127.0.0.1:0"
	}
	tok := strings.TrimSpace(opts.AuthToken)
	if tok == "" {
		var err error
		tok, err = generateAuthToken()
		if err != nil {
			return nil, err
		}
	}
	allowedHost := ""
	allowAnyHost := false
	if h, _, err := net.SplitHostPort(listenAddr); err == nil {
		allowedHost = strings.Trim(strings.ToLower(h), "[]")
		if allowedHost == "0.0.0.0" || allowedHost == "::" {
			// Explicit wildcard bind permits any request Host header provided auth passes.
			allowedHost = ""
			allowAnyHost = true
		}
	}
	s := &Server{
		hub:                 opts.Hub,
		version:             opts.Version,
		authToken:           tok,
		defaultProjectID:    opts.DefaultProjectID,
		allowedHost:         allowedHost,
		allowAnyHost:        allowAnyHost,
		extraAllowedOrigins: normalizeAllowedOrigins(opts.ExtraAllowedOrigins),
		allowQueryTokenWS:   opts.AllowQueryTokenWS,
		httpSrv: &http.Server{
			Addr:              listenAddr,
			ReadHeaderTimeout: 10 * time.Second,
		},
	}
	s.httpSrv.Handler = s.secureMiddleware(s.routes())
	return s, nil
}

func (s *Server) AuthToken() string { return s.authToken }

// Addr returns the bound listener address (available after Start).
func (s *Server) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.addr
}

// Start binds the TCP listener and begins serving HTTP/WS requests.
func (s *Server) Start() error {
	ln, err := net.Listen("tcp", s.httpSrv.Addr)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.listener = ln
	s.addr = ln.Addr().String()
	s.mu.Unlock()

	go func() {
		_ = s.httpSrv.Serve(ln)
	}()
	return nil
}

// Shutdown gracefully stops the HTTP/WS server without killing project daemons.
func (s *Server) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.mu.Unlock()
	return s.httpSrv.Shutdown(ctx)
}

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/health", s.requireAuth(s.handleHealth))
	mux.HandleFunc("GET /api/v1/projects", s.requireAuth(s.handleListProjects))
	mux.HandleFunc("POST /api/v1/projects/open", s.requireAuth(s.handleOpenProject))
	mux.HandleFunc("POST /api/v1/projects/{id}/rpc", s.requireAuth(s.handleProjectRPC))

	mux.Handle("GET /api/v1/events/ws", s.wsHandler(s.handleEventsWS))
	mux.Handle("GET /api/v1/pty/ws", s.wsHandler(s.handlePTYWS))
	return mux
}

func (s *Server) wsHandler(fn func(*websocket.Conn)) http.Handler {
	return websocket.Server{
		Handshake: func(cfg *websocket.Config, req *http.Request) error {
			if !s.isAllowedHost(req.Host) {
				return errors.New("forbidden host")
			}
			if !s.isAllowedOrigin(req) {
				return errors.New("forbidden origin")
			}
			if !s.isAuthenticated(req) {
				return errors.New("unauthorized")
			}
			return nil
		},
		Handler: fn,
	}
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":               true,
		"version":          s.version,
		"daemonMode":       s.hub.DaemonMode(),
		"defaultProjectId": s.defaultProjectID,
	})
}

func (s *Server) handleListProjects(w http.ResponseWriter, r *http.Request) {
	list, err := s.hub.ListProjects()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if list == nil {
		list = []ProjectSummary{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "projects": list})
}

func (s *Server) handleOpenProject(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Path string `json:"path"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid request body"})
		return
	}
	proj, err := s.hub.OpenProject(r.Context(), body.Path)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "project": proj})
}

func (s *Server) handleProjectRPC(w http.ResponseWriter, r *http.Request) {
	projID := r.PathValue("id")
	var req struct {
		Action  string          `json:"action"`
		Payload json.RawMessage `json:"payload"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<20)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "code": "invalid", "error": "invalid JSON body"})
		return
	}
	if strings.TrimSpace(req.Action) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "code": "invalid", "error": "action is required"})
		return
	}
	backend, err := s.hub.ResolveBackend(projID)
	if err != nil {
		writeControlError(w, err)
		return
	}
	res, err := backend.Control(r.Context(), req.Action, req.Payload)
	if err != nil {
		writeControlError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"result": json.RawMessage(res),
	})
}

func (s *Server) handleEventsWS(ws *websocket.Conn) {
	defer ws.Close()
	r := ws.Request()
	projID := strings.TrimSpace(r.URL.Query().Get("projectId"))

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	var writeMu sync.Mutex
	sendJSON := func(v any) error {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = ws.SetWriteDeadline(time.Now().Add(wsWriteTimeout))
		return websocket.Message.Send(ws, string(b))
	}

	// Detect client disconnect promptly.
	go func() {
		var tmp string
		for {
			if err := websocket.Message.Receive(ws, &tmp); err != nil {
				cancel()
				return
			}
		}
	}()

	// Periodic cross-project badge summary + ping keepalive.
	go func() {
		projTicker := time.NewTicker(3 * time.Second)
		pingTicker := time.NewTicker(25 * time.Second)
		defer projTicker.Stop()
		defer pingTicker.Stop()
		if list, err := s.hub.ListProjects(); err == nil {
			_ = sendJSON(map[string]any{"type": "projects", "projects": list})
		}
		for {
			select {
			case <-ctx.Done():
				return
			case <-projTicker.C:
				if list, err := s.hub.ListProjects(); err == nil {
					if err := sendJSON(map[string]any{"type": "projects", "projects": list}); err != nil {
						cancel()
						return
					}
				}
			case <-pingTicker.C:
				if err := sendJSON(map[string]any{"type": "ping", "ts": time.Now().UnixMilli()}); err != nil {
					cancel()
					return
				}
			}
		}
	}()

	backend, err := s.hub.ResolveBackend(projID)
	if err != nil {
		_ = sendJSON(map[string]any{"type": "error", "error": err.Error()})
		return
	}
	_ = sendJSON(map[string]any{"type": "ready", "projectId": backend.ID()})

	_ = backend.Subscribe(ctx, daemon.MuxSubscribeRequest{
		Kind:   "events",
		Replay: false,
	}, func(raw json.RawMessage) error {
		if len(raw) == 0 {
			return nil
		}
		return sendJSON(map[string]any{
			"type":      "event",
			"projectId": backend.ID(),
			"event":     json.RawMessage(raw),
		})
	})
}

func (s *Server) handlePTYWS(ws *websocket.Conn) {
	defer ws.Close()
	r := ws.Request()
	projID := strings.TrimSpace(r.URL.Query().Get("projectId"))
	target := strings.TrimSpace(r.URL.Query().Get("target"))
	tabID := 0
	if raw := strings.TrimSpace(r.URL.Query().Get("tabId")); raw != "" {
		_, _ = fmt.Sscanf(raw, "%d", &tabID)
	}
	if target == "" {
		return
	}

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	var writeMu sync.Mutex
	sendBinary := func(tag byte, payload []byte) error {
		frame := make([]byte, 1+len(payload))
		frame[0] = tag
		copy(frame[1:], payload)
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = ws.SetWriteDeadline(time.Now().Add(wsWriteTimeout))
		return websocket.Message.Send(ws, frame)
	}
	sendCtrl := func(ev daemon.GUIPTYStreamEvent) error {
		b, err := json.Marshal(ev)
		if err != nil {
			return err
		}
		return sendBinary(wsFrameControl, b)
	}

	backend, err := s.hub.ResolveBackend(projID)
	if err != nil {
		_ = sendCtrl(daemon.GUIPTYStreamEvent{Type: "pty.error", Error: err.Error()})
		return
	}

	// Reader goroutine: forward raw keyboard bytes & resize control frames to backend.
	go func() {
		defer cancel()
		for {
			var frame []byte
			if err := websocket.Message.Receive(ws, &frame); err != nil {
				return
			}
			if len(frame) == 0 {
				continue
			}
			tag := frame[0]
			body := frame[1:]
			switch tag {
			case wsFrameData:
				if len(body) == 0 {
					continue
				}
				payload, _ := json.Marshal(daemon.GUIPTYInputRequest{
					Target:     target,
					TermTabID:  tabID,
					DataBase64: base64.StdEncoding.EncodeToString(body),
				})
				_, _ = backend.Control(ctx, daemon.ActionGUIPTYInput, payload)
			case wsFrameControl:
				var ctrl struct {
					Type string `json:"type"`
					Cols int    `json:"cols"`
					Rows int    `json:"rows"`
				}
				if json.Unmarshal(body, &ctrl) == nil && ctrl.Type == "resize" && ctrl.Cols > 0 && ctrl.Rows > 0 {
					payload, _ := json.Marshal(daemon.GUIPTYResizeRequest{
						Target:    target,
						TermTabID: tabID,
						Cols:      ctrl.Cols,
						Rows:      ctrl.Rows,
					})
					_, _ = backend.Control(ctx, daemon.ActionGUIPTYResize, payload)
				}
			}
		}
	}()

	err = backend.Subscribe(ctx, daemon.MuxSubscribeRequest{
		Kind:      "pty_raw",
		Target:    target,
		TermTabID: tabID,
	}, func(raw json.RawMessage) error {
		if len(raw) == 0 {
			return nil
		}
		var ev daemon.GUIPTYStreamEvent
		if err := json.Unmarshal(raw, &ev); err != nil {
			return nil
		}
		if ev.Type == "pty.init" {
			dataB64 := ev.DataBase64
			ev.DataBase64 = ""
			if err := sendCtrl(ev); err != nil {
				return err
			}
			if dataB64 != "" {
				if data, err := base64.StdEncoding.DecodeString(dataB64); err == nil && len(data) > 0 {
					return sendBinary(wsFrameData, data)
				}
			}
			return nil
		}
		if ev.Type == "pty.data" {
			if ev.DataBase64 != "" {
				if data, err := base64.StdEncoding.DecodeString(ev.DataBase64); err == nil && len(data) > 0 {
					return sendBinary(wsFrameData, data)
				}
			}
			return nil
		}
		return sendCtrl(ev)
	})
	if err != nil && ctx.Err() == nil {
		_ = sendCtrl(daemon.GUIPTYStreamEvent{Type: "pty.error", Error: err.Error()})
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeControlError(w http.ResponseWriter, err error) {
	var ce *daemon.ControlError
	status := http.StatusInternalServerError
	code := "error"
	if errors.As(err, &ce) {
		code = ce.Code
		switch ce.Code {
		case daemon.CodeControlNotFound:
			status = http.StatusNotFound
		case daemon.CodeControlInvalid:
			status = http.StatusBadRequest
		case daemon.CodeControlBusy:
			status = http.StatusConflict
		case daemon.CodeControlTimeout:
			status = http.StatusGatewayTimeout
		case daemon.CodeControlUnsupported:
			status = http.StatusNotImplemented
		}
	}
	writeJSON(w, status, map[string]any{
		"ok":    false,
		"code":  code,
		"error": err.Error(),
	})
}
