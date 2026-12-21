package guiserver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"dodo/internal/core"
	"dodo/internal/daemon"
)

// ProjectBackend abstracts a single project's control and event/PTY stream plane,
// supporting both daemon sockets (multi-project / SSH) and direct in-process managers (--no-daemon).
type ProjectBackend interface {
	ID() string
	Root() string
	Running() bool
	Control(ctx context.Context, action string, payload json.RawMessage) (json.RawMessage, error)
	Subscribe(ctx context.Context, req daemon.MuxSubscribeRequest, emit func(json.RawMessage) error) error
}

// ProjectSummary is returned by GET /api/v1/projects and periodic event frames.
type ProjectSummary struct {
	ID                 string `json:"id"`
	Root               string `json:"root"`
	Name               string `json:"name"`
	Running            bool   `json:"running"`
	Unavailable        bool   `json:"unavailable,omitempty"`
	Recent             bool   `json:"recent,omitempty"`
	Missing            bool   `json:"missing,omitempty"`
	Direct             bool   `json:"direct,omitempty"`
	ActiveAgents       int    `json:"activeAgents"`
	PendingPermissions int    `json:"pendingPermissions"`
	AgentErrors        int    `json:"agentErrors"`
	UnreadDone         int    `json:"unreadDone"`
	Terminals          int    `json:"terminals"`
	PendingReviews     int    `json:"pendingReviews"`
}

// DirectBackend attaches directly to an in-process WorkspaceManager (--no-daemon mode).
type DirectBackend struct {
	id   string
	root string
	mgr  *core.WorkspaceManager
}

// NewDirectBackend wraps an in-process WorkspaceManager.
func NewDirectBackend(id, root string, mgr *core.WorkspaceManager) *DirectBackend {
	if id == "" {
		id = "local"
	}
	return &DirectBackend{
		id:   id,
		root: daemon.CanonicalPath(root),
		mgr:  mgr,
	}
}

func (d *DirectBackend) ID() string    { return d.id }
func (d *DirectBackend) Root() string  { return d.root }
func (d *DirectBackend) Running() bool { return d.mgr != nil }

func (d *DirectBackend) Control(ctx context.Context, action string, payload json.RawMessage) (json.RawMessage, error) {
	if d.mgr == nil {
		return nil, errors.New("workspace manager unavailable")
	}
	return d.mgr.HandleControlRPC(ctx, action, payload)
}

func (d *DirectBackend) Subscribe(ctx context.Context, req daemon.MuxSubscribeRequest, emit func(json.RawMessage) error) error {
	if d.mgr == nil {
		return errors.New("workspace manager unavailable")
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return err
	}
	return d.mgr.HandleSubscribeRPC(ctx, raw, emit)
}

// DaemonBackend proxies RPC and streaming subscriptions to a running Dodo daemon socket.
type DaemonBackend struct {
	id   string
	root string
	sock string
}

func (d *DaemonBackend) ID() string    { return d.id }
func (d *DaemonBackend) Root() string  { return d.root }
func (d *DaemonBackend) Running() bool { return d.sock != "" }

func (d *DaemonBackend) Control(ctx context.Context, action string, payload json.RawMessage) (json.RawMessage, error) {
	var req any
	if len(payload) > 0 && string(payload) != "null" {
		req = payload
	}
	var resp json.RawMessage
	if err := daemon.Control(ctx, d.sock, action, req, &resp); err != nil {
		return nil, err
	}
	return resp, nil
}

func (d *DaemonBackend) Subscribe(ctx context.Context, req daemon.MuxSubscribeRequest, emit func(json.RawMessage) error) error {
	return daemon.Subscribe(ctx, d.sock, req, emit)
}

// Hub aggregates either a single DirectBackend (--no-daemon) or all discovered
// multi-project daemons for a given configPath.
type Hub struct {
	cfgPath       string
	daemonMode    bool
	spawnFn       func(ctx context.Context, root string) (string, string, error) // returns (id, sockPath, err)
	mu            sync.RWMutex
	direct        *DirectBackend
	directMap     map[string]*DirectBackend
	directFactory func(root string) (*core.WorkspaceManager, error)
}

// NewDirectHub creates a Hub backed by a single in-process WorkspaceManager.
func NewDirectHub(root string, mgr *core.WorkspaceManager) *Hub {
	d := NewDirectBackend("local", root, mgr)
	return &Hub{
		daemonMode: false,
		direct:     d,
		directMap:  map[string]*DirectBackend{d.id: d},
	}
}

// SetDirectFactory enables standalone multi-project opening in direct mode (used by Dodo Desktop).
func (h *Hub) SetDirectFactory(fn func(root string) (*core.WorkspaceManager, error)) {
	h.mu.Lock()
	h.directFactory = fn
	h.mu.Unlock()
}

// Close shuts down all direct in-process workspace managers managed by this Hub.
func (h *Hub) Close() {
	h.mu.Lock()
	seen := map[*core.WorkspaceManager]bool{}
	var managers []*core.WorkspaceManager
	if h.direct != nil && h.direct.mgr != nil && !seen[h.direct.mgr] {
		seen[h.direct.mgr] = true
		managers = append(managers, h.direct.mgr)
	}
	for _, d := range h.directMap {
		if d != nil && d.mgr != nil && !seen[d.mgr] {
			seen[d.mgr] = true
			managers = append(managers, d.mgr)
		}
	}
	h.mu.Unlock()
	for _, m := range managers {
		m.Close()
	}
}

// NewDaemonHub creates a Hub that discovers and manages project daemons for cfgPath.
func NewDaemonHub(cfgPath string, spawnFn func(ctx context.Context, root string) (string, string, error)) *Hub {
	return &Hub{
		cfgPath:    daemon.CanonicalPath(cfgPath),
		daemonMode: true,
		spawnFn:    spawnFn,
	}
}

func (h *Hub) DaemonMode() bool { return h.daemonMode }

func stableStoppedID(root string) string {
	sum := sha256.Sum256([]byte(daemon.CanonicalPath(root)))
	return "proj_" + hex.EncodeToString(sum[:6])
}

func (h *Hub) ListProjects() ([]ProjectSummary, error) {
	if !h.daemonMode {
		h.mu.RLock()
		items := make([]*DirectBackend, 0, len(h.directMap)+1)
		seen := map[string]bool{}
		if h.direct != nil {
			seen[h.direct.id] = true
			items = append(items, h.direct)
		}
		for _, d := range h.directMap {
			if d != nil && !seen[d.id] {
				seen[d.id] = true
				items = append(items, d)
			}
		}
		h.mu.RUnlock()
		out := make([]ProjectSummary, 0, len(items))
		for _, d := range items {
			stats := d.mgr.GlobalStats()
			out = append(out, ProjectSummary{
				ID:                 d.id,
				Root:               d.root,
				Name:               filepath.Base(d.root),
				Running:            true,
				Direct:             true,
				ActiveAgents:       stats.ActiveAgents,
				PendingPermissions: stats.PendingPermissions,
				Terminals:          stats.Terminals,
				PendingReviews:     stats.PendingReviews,
			})
		}
		return out, nil
	}
	projects, err := daemon.Projects(h.cfgPath)
	if err != nil {
		return nil, err
	}
	out := make([]ProjectSummary, 0, len(projects))
	for _, p := range projects {
		id := p.ID
		if id == "" {
			id = stableStoppedID(p.Root)
		}
		name := filepath.Base(p.Root)
		if name == "" || name == "." || name == string(os.PathSeparator) {
			name = p.Root
		}
		out = append(out, ProjectSummary{
			ID:                 id,
			Root:               p.Root,
			Name:               name,
			Running:            p.Running(),
			Unavailable:        p.Unavailable,
			Recent:             p.Recent,
			Missing:            p.Missing,
			ActiveAgents:       p.Status.ActiveAgents,
			PendingPermissions: p.Status.PendingPermissions,
			AgentErrors:        p.Status.AgentErrors,
			UnreadDone:         p.Status.UnreadDone,
			Terminals:          p.Status.Terminals,
			PendingReviews:     p.Status.PendingReviews,
		})
	}
	return out, nil
}

func (h *Hub) ResolveBackend(id string) (ProjectBackend, error) {
	id = strings.TrimSpace(id)
	if !h.daemonMode {
		h.mu.RLock()
		d := h.direct
		mapped := h.directMap[id]
		h.mu.RUnlock()
		if mapped != nil {
			return mapped, nil
		}
		if d == nil {
			return nil, errors.New("no direct backend available")
		}
		if id == "" || id == d.id {
			return d, nil
		}
		return nil, &daemon.ControlError{Code: daemon.CodeControlNotFound, Message: "project not found: " + id}
	}
	projects, err := daemon.Projects(h.cfgPath)
	if err != nil {
		return nil, err
	}
	for _, p := range projects {
		pid := p.ID
		if pid == "" {
			pid = stableStoppedID(p.Root)
		}
		if (id == "" && p.Running()) || pid == id || daemon.CanonicalPath(p.Root) == daemon.CanonicalPath(id) {
			if !p.Running() {
				if h.spawnFn != nil && !p.Missing {
					newID, sock, spawnErr := h.spawnFn(context.Background(), p.Root)
					if spawnErr != nil {
						return nil, spawnErr
					}
					return &DaemonBackend{id: newID, root: p.Root, sock: sock}, nil
				}
				return nil, &daemon.ControlError{Code: daemon.CodeControlNotFound, Message: "project daemon is not running: " + p.Root}
			}
			return &DaemonBackend{id: pid, root: p.Root, sock: p.Socket}, nil
		}
	}
	return nil, &daemon.ControlError{Code: daemon.CodeControlNotFound, Message: "project not found: " + id}
}

func (h *Hub) OpenProject(ctx context.Context, rawDir string) (ProjectSummary, error) {
	dir := strings.TrimSpace(rawDir)
	if dir == "" {
		return ProjectSummary{}, errors.New("project directory is required")
	}
	if !filepath.IsAbs(dir) {
		abs, err := filepath.Abs(dir)
		if err != nil {
			return ProjectSummary{}, err
		}
		dir = abs
	}
	canon := daemon.CanonicalPath(dir)
	st, err := os.Stat(canon)
	if err != nil || !st.IsDir() {
		return ProjectSummary{}, fmt.Errorf("invalid project directory: %s", rawDir)
	}
	if !h.daemonMode {
		h.mu.RLock()
		d := h.direct
		factory := h.directFactory
		var existing *DirectBackend
		for _, cand := range h.directMap {
			if cand != nil && daemon.CanonicalPath(cand.root) == canon {
				existing = cand
				break
			}
		}
		if existing == nil && d != nil && daemon.CanonicalPath(d.root) == canon {
			existing = d
		}
		h.mu.RUnlock()
		if existing != nil {
			stats := existing.mgr.GlobalStats()
			return ProjectSummary{
				ID:                 existing.id,
				Root:               existing.root,
				Name:               filepath.Base(existing.root),
				Running:            true,
				Direct:             true,
				ActiveAgents:       stats.ActiveAgents,
				PendingPermissions: stats.PendingPermissions,
				Terminals:          stats.Terminals,
				PendingReviews:     stats.PendingReviews,
			}, nil
		}
		if factory == nil {
			return ProjectSummary{}, errors.New("opening additional projects requires daemon mode (remove --no-daemon)")
		}
		mgr, ferr := factory(canon)
		if ferr != nil {
			return ProjectSummary{}, ferr
		}
		id := stableStoppedID(canon)
		nb := NewDirectBackend(id, canon, mgr)
		h.mu.Lock()
		if h.directMap == nil {
			h.directMap = map[string]*DirectBackend{}
		}
		h.directMap[id] = nb
		h.mu.Unlock()
		stats := mgr.GlobalStats()
		return ProjectSummary{
			ID:                 id,
			Root:               canon,
			Name:               filepath.Base(canon),
			Running:            true,
			Direct:             true,
			ActiveAgents:       stats.ActiveAgents,
			PendingPermissions: stats.PendingPermissions,
			Terminals:          stats.Terminals,
			PendingReviews:     stats.PendingReviews,
		}, nil
	}
	if h.spawnFn == nil {
		return ProjectSummary{}, errors.New("daemon spawning is not configured")
	}
	id, sock, err := h.spawnFn(ctx, canon)
	if err != nil {
		return ProjectSummary{}, err
	}
	_ = daemon.UpdateRecentProject(h.cfgPath, canon, false)
	status, _ := daemon.Ping(sock, 2*time.Second)
	return ProjectSummary{
		ID:                 id,
		Root:               canon,
		Name:               filepath.Base(canon),
		Running:            true,
		Recent:             true,
		ActiveAgents:       status.ActiveAgents,
		PendingPermissions: status.PendingPermissions,
		AgentErrors:        status.AgentErrors,
		UnreadDone:         status.UnreadDone,
		Terminals:          status.Terminals,
		PendingReviews:     status.PendingReviews,
	}, nil
}
