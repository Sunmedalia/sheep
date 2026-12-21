package guiserver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"dodo/internal/core"
	"dodo/internal/daemon"
)

// ProjectBackend abstracts a single project's control and event/PTY stream plane.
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

// DirectBackend attaches directly to an in-process WorkspaceManager.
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

// Hub manages one or more in-process project WorkspaceManagers for Sheep Desktop.
type Hub struct {
	mu            sync.RWMutex
	direct        *DirectBackend
	directMap     map[string]*DirectBackend
	directFactory func(root string) (*core.WorkspaceManager, error)
	hookBaseURL   string
	hookToken     string
	hookCLIPath   string
}

// NewDirectHub creates a Hub backed by an initial in-process WorkspaceManager.
func NewDirectHub(root string, mgr *core.WorkspaceManager) *Hub {
	d := NewDirectBackend("local", root, mgr)
	return &Hub{
		direct:    d,
		directMap: map[string]*DirectBackend{d.id: d},
	}
}

// DaemonMode reports false for standalone direct-mode Sheep Desktop.
func (h *Hub) DaemonMode() bool { return false }

// SetDirectFactory enables standalone multi-project opening in-process.
func (h *Hub) SetDirectFactory(fn func(root string) (*core.WorkspaceManager, error)) {
	h.mu.Lock()
	h.directFactory = fn
	h.mu.Unlock()
}

func hookURLForProject(baseURL, projectID string) string {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		return ""
	}
	return base + "/api/v1/projects/" + url.PathEscape(projectID) + "/rpc"
}

// SetHookBridge configures loopback HTTP hook delivery details on all existing
// and future in-process WorkspaceManagers managed by this Hub.
func (h *Hub) SetHookBridge(baseURL, token, cliPath string) {
	h.mu.Lock()
	h.hookBaseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	h.hookToken = strings.TrimSpace(token)
	h.hookCLIPath = strings.TrimSpace(cliPath)
	seen := map[*DirectBackend]bool{}
	var backends []*DirectBackend
	if h.direct != nil && !seen[h.direct] {
		seen[h.direct] = true
		backends = append(backends, h.direct)
	}
	for _, b := range h.directMap {
		if b != nil && !seen[b] {
			seen[b] = true
			backends = append(backends, b)
		}
	}
	h.mu.Unlock()
	for _, b := range backends {
		if b.mgr != nil {
			b.mgr.SetHookBridge(hookURLForProject(baseURL, b.id), token, cliPath)
		}
	}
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

func stableProjectID(root string) string {
	sum := sha256.Sum256([]byte(daemon.CanonicalPath(root)))
	return "proj_" + hex.EncodeToString(sum[:6])
}

func (h *Hub) ListProjects() ([]ProjectSummary, error) {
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

func (h *Hub) ResolveBackend(id string) (ProjectBackend, error) {
	id = strings.TrimSpace(id)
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

func (h *Hub) OpenProject(_ context.Context, rawDir string) (ProjectSummary, error) {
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
	h.mu.RLock()
	d := h.direct
	factory := h.directFactory
	hookBase := h.hookBaseURL
	hookTok := h.hookToken
	hookCLI := h.hookCLIPath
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
		return ProjectSummary{}, errors.New("opening additional projects is not configured")
	}
	mgr, ferr := factory(canon)
	if ferr != nil {
		return ProjectSummary{}, ferr
	}
	id := stableProjectID(canon)
	if hookBase != "" {
		mgr.SetHookBridge(hookURLForProject(hookBase, id), hookTok, hookCLI)
	}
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
