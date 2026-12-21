package groupmcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
)

const (
	// ServerName identifies the Dodo Group MCP bridge in initialize responses.
	ServerName = "dodo-group"
	// DefaultProtocolVersion is negotiated when the client requests an unsupported version.
	DefaultProtocolVersion = "2025-03-26"
	// MaxFrameBytes bounds a single newline-delimited JSON-RPC frame (4 MiB, comfortably > 1 MiB).
	MaxFrameBytes = 4 << 20
	// DefaultIOBufferBytes sets the initial stdio reader buffer size.
	DefaultIOBufferBytes = 64 << 10

	errCodeParseError     = -32700
	errCodeInvalidRequest = -32600
	errCodeMethodNotFound = -32601
	errCodeInvalidParams  = -32602
)

var supportedProtocolVersions = map[string]bool{
	"2024-11-05": true,
	"2025-03-26": true,
}

// Options configures optional Server metadata and diagnostic output.
type Options struct {
	Version string
	Stderr  io.Writer
	// MaxLineBytes overrides MaxFrameBytes when positive.
	MaxLineBytes int
}

// Server is a lightweight, zero-external-dependency MCP stdio JSON-RPC 2.0 server
// bridging external CLI agents to a Dodo daemon's group RPCs.
type Server struct {
	backend      Backend
	caller       Caller
	version      string
	stderr       io.Writer
	maxLineBytes int
	writeMu      sync.Mutex
}

// NewServer constructs a Group MCP Server backed by backend with caller identity.
func NewServer(backend Backend, caller Caller, opts Options) *Server {
	ver := strings.TrimSpace(opts.Version)
	if ver == "" {
		ver = "0.1.6"
	}
	stderr := opts.Stderr
	if stderr == nil {
		stderr = io.Discard
	}
	maxBytes := opts.MaxLineBytes
	if maxBytes <= 0 {
		maxBytes = MaxFrameBytes
	}
	return &Server{
		backend:      backend,
		caller:       caller,
		version:      ver,
		stderr:       stderr,
		maxLineBytes: maxBytes,
	}
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type readEvent struct {
	line    []byte
	tooLong bool
	err     error
}

// Serve runs the newline-delimited JSON-RPC 2.0 loop until EOF on r or ctx cancellation.
// All diagnostic output goes strictly to stderr, never to w.
func (s *Server) Serve(ctx context.Context, r io.Reader, w io.Writer) error {
	if r == nil {
		return errors.New("mcp input reader is nil")
	}
	if w == nil {
		return errors.New("mcp output writer is nil")
	}

	br := bufio.NewReaderSize(r, DefaultIOBufferBytes)
	events := make(chan readEvent, 1)
	go func() {
		defer close(events)
		for {
			line, tooLong, err := readBoundedLine(br, s.maxLineBytes)
			if err != nil && len(line) == 0 && !tooLong {
				select {
				case events <- readEvent{err: err}:
				case <-ctx.Done():
				}
				return
			}
			select {
			case events <- readEvent{line: line, tooLong: tooLong, err: err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()

	for {
		select {
		case <-ctx.Done():
			return nil
		case ev, ok := <-events:
			if !ok {
				return nil
			}
			if ev.tooLong {
				s.logf("frame exceeded max size (%d bytes)", s.maxLineBytes)
				if err := s.writeError(w, json.RawMessage("null"), errCodeInvalidRequest, fmt.Sprintf("frame exceeds maximum size of %d bytes", s.maxLineBytes)); err != nil {
					return err
				}
				if errors.Is(ev.err, io.EOF) {
					return nil
				}
				if ev.err != nil {
					s.logf("read error: %v", ev.err)
					return ev.err
				}
				continue
			}
			if len(ev.line) > 0 {
				if err := s.handleLine(ctx, ev.line, w); err != nil {
					return err
				}
			}
			if ev.err != nil {
				if errors.Is(ev.err, io.EOF) {
					return nil
				}
				s.logf("read error: %v", ev.err)
				return ev.err
			}
		}
	}
}

func readBoundedLine(br *bufio.Reader, maxBytes int) ([]byte, bool, error) {
	var buf bytes.Buffer
	tooLong := false
	for {
		chunk, err := br.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			if !tooLong {
				if buf.Len()+len(chunk) > maxBytes {
					tooLong = true
					buf.Reset()
				} else {
					buf.Write(chunk)
				}
			}
			continue
		}
		if !tooLong {
			if buf.Len()+len(chunk) > maxBytes {
				tooLong = true
				buf.Reset()
			} else {
				buf.Write(chunk)
			}
		}
		if err != nil {
			return buf.Bytes(), tooLong, err
		}
		return buf.Bytes(), tooLong, nil
	}
}

func isValidRequestID(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return false
	}
	switch trimmed[0] {
	case '"':
		var s string
		return json.Unmarshal(trimmed, &s) == nil
	case '-', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
		var n json.Number
		return json.Unmarshal(trimmed, &n) == nil
	default:
		return false
	}
}

func (s *Server) handleLine(ctx context.Context, raw []byte, w io.Writer) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	if trimmed[0] != '{' {
		if json.Valid(trimmed) {
			return s.writeError(w, json.RawMessage("null"), errCodeInvalidRequest, "invalid JSON-RPC 2.0 request")
		}
		s.logf("parse error: invalid JSON")
		return s.writeError(w, json.RawMessage("null"), errCodeParseError, "parse error: invalid JSON")
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		s.logf("parse error: %v", err)
		return s.writeError(w, json.RawMessage("null"), errCodeParseError, "parse error: "+err.Error())
	}
	idRaw, hasID := obj["id"]
	if hasID && !isValidRequestID(idRaw) {
		return s.writeError(w, json.RawMessage("null"), errCodeInvalidRequest, "invalid JSON-RPC 2.0 request id")
	}
	var req rpcRequest
	if err := json.Unmarshal(trimmed, &req); err != nil {
		s.logf("parse error: %v", err)
		respID := json.RawMessage("null")
		if hasID {
			respID = idRaw
		}
		return s.writeError(w, respID, errCodeInvalidRequest, "invalid JSON-RPC 2.0 request")
	}
	if req.JSONRPC != "2.0" || strings.TrimSpace(req.Method) == "" {
		respID := json.RawMessage("null")
		if hasID {
			respID = idRaw
		}
		return s.writeError(w, respID, errCodeInvalidRequest, "invalid JSON-RPC 2.0 request")
	}
	isNotification := !hasID

	switch req.Method {
	case "notifications/initialized":
		// Notification: never emit a response.
		return nil

	case "initialize":
		if isNotification {
			return nil
		}
		var in struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if len(bytes.TrimSpace(req.Params)) > 0 {
			if err := json.Unmarshal(req.Params, &in); err != nil {
				return s.writeError(w, idRaw, errCodeInvalidParams, "invalid initialize params: "+err.Error())
			}
		}
		proto := negotiateProtocolVersion(in.ProtocolVersion)
		result := map[string]any{
			"protocolVersion": proto,
			"capabilities": map[string]any{
				"tools": map[string]any{
					"listChanged": false,
				},
			},
			"serverInfo": map[string]any{
				"name":    ServerName,
				"version": s.version,
			},
			"instructions": "Use group_reply with the exact dispatch ID (gdsp_...) from <group_context> to reply to a group dispatch; use handoff_to to explicitly hand off to peers. Use group_read, group_members, group_decisions, group_round, and group_search to inspect groups you belong to.",
		}
		return s.writeResult(w, idRaw, result)

	case "ping":
		if isNotification {
			return nil
		}
		return s.writeResult(w, idRaw, map[string]any{})

	case "tools/list":
		if isNotification {
			return nil
		}
		return s.writeResult(w, idRaw, map[string]any{
			"tools": ToolDefinitions(),
		})

	case "tools/call":
		if isNotification {
			return nil
		}
		var in struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &in); err != nil {
			return s.writeError(w, idRaw, errCodeInvalidParams, "invalid tools/call params: "+err.Error())
		}
		name := strings.TrimSpace(in.Name)
		if name == "" || !isKnownTool(name) {
			return s.writeError(w, idRaw, errCodeInvalidParams, fmt.Sprintf("unknown tool %q", name))
		}
		res := s.callTool(ctx, name, in.Arguments)
		return s.writeResult(w, idRaw, res)

	default:
		// Per JSON-RPC 2.0, notifications receive no response (even for unknown notifications).
		if isNotification {
			s.logf("ignoring notification %q", req.Method)
			return nil
		}
		return s.writeError(w, idRaw, errCodeMethodNotFound, fmt.Sprintf("method not found: %s", req.Method))
	}
}

func negotiateProtocolVersion(requested string) string {
	req := strings.TrimSpace(requested)
	if supportedProtocolVersions[req] {
		return req
	}
	return DefaultProtocolVersion
}

func (s *Server) writeResult(w io.Writer, id json.RawMessage, result any) error {
	return s.writeJSON(w, rpcResponse{
		JSONRPC: "2.0",
		ID:      cloneID(id),
		Result:  result,
	})
}

func (s *Server) writeError(w io.Writer, id json.RawMessage, code int, msg string) error {
	return s.writeJSON(w, rpcResponse{
		JSONRPC: "2.0",
		ID:      cloneID(id),
		Error: &rpcError{
			Code:    code,
			Message: msg,
		},
	})
}

func (s *Server) writeJSON(w io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err = w.Write(b)
	return err
}

func cloneID(id json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(id)
	if len(trimmed) == 0 {
		return json.RawMessage("null")
	}
	cp := make(json.RawMessage, len(trimmed))
	copy(cp, trimmed)
	return cp
}

func (s *Server) logf(format string, args ...any) {
	if s.stderr == nil {
		return
	}
	_, _ = fmt.Fprintf(s.stderr, "dodo-group-mcp: "+format+"\n", args...)
}
