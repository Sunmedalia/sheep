package tools

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"dodo/internal/config"
	"dodo/internal/toolpath"
	"dodo/internal/workspace"
)

const (
	MCPStateDisabled     = "disabled"
	MCPStateDisconnected = "disconnected"
	MCPStateConnecting   = "connecting"
	MCPStateConnected    = "connected"
	MCPStateError        = "error"
)

// MCPServerStatus captures the live connection state and capabilities of one MCP server.
type MCPServerStatus struct {
	ID                   string
	Source               string // "global" | "workspace:.dodo/mcp.json" | "workspace:.dodo/mcp.json" | "workspace:.mcp.json"
	BindingScope         string // canonical workspace identity for workspace-declared servers
	Config               config.MCPServerConfig
	State                string
	ServerName           string
	ServerVersion        string
	Capabilities         MCPServerCapabilities
	Tools                []MCPToolDescriptor
	Resources            []MCPResourceDescriptor
	Prompts              []MCPPromptDescriptor
	LastError            string
	StderrTail           string
	SecretRebindRequired bool
	ConnectedAt          time.Time
}

// DiscoveredEntry returns the canonical DiscoveredMCPServer corresponding to s for credential binding.
func (s MCPServerStatus) DiscoveredEntry() config.DiscoveredMCPServer {
	return config.DiscoveredMCPServer{
		ID:           s.ID,
		Source:       s.Source,
		BindingScope: s.BindingScope,
		Config:       s.Config,
	}
}

// MCPTestResult reports the outcome of a standalone MCP server smoke test.
type MCPTestResult struct {
	ServerID     string
	ServerInfo   MCPServerInfo
	Capabilities MCPServerCapabilities
	Tools        []MCPToolDescriptor
	Resources    []MCPResourceDescriptor
	Prompts      []MCPPromptDescriptor
	StderrTail   string
	Elapsed      time.Duration
	Err          error
}

type managedMCPServer struct {
	entry                config.DiscoveredMCPServer
	secrets              map[string]string
	secretRebindRequired bool
	fingerprint          string
	attemptGen           uint64
	cancel               context.CancelFunc
	client               *MCPClient
	status               MCPServerStatus
}

const mcpAutoEagerThreshold = 6

// MCPManager manages the lifecycle, dynamic tool registration, resources, and prompts
// of all configured global and trusted-workspace MCP servers for one session.
type MCPManager struct {
	mu             sync.Mutex
	notifyMu       sync.Mutex // serializes onChange notifications so newer snapshots are never overtaken
	genSeq         uint64
	appliedRev     uint64
	closed         bool
	deferredMode   string // ""/"never" | "auto" | "always"
	prefixLocked   bool   // true once the first LLM turn starts; "auto" defers later arrivals for KV stability
	registry       *Registry
	secretEnvNames []string
	toolResolver   *toolpath.Resolver
	httpTransport  http.RoundTripper
	onChange       func([]MCPServerStatus)
	servers        map[string]*managedMCPServer
}

// LockToolPrefix signals that the primary prompt tool prefix is active so
// "auto" deferred loading keeps late-arriving MCP tools deferred instead of
// mutating req.Tools mid-session and invalidating provider KV caches.
func (m *MCPManager) LockToolPrefix() {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.prefixLocked = true
	m.mu.Unlock()
}

// SetDeferredLoading controls whether dynamically discovered MCP tools and
// mcp_read_resource are registered as deferred ("always") vs eager ("never").
// Switching from deferred to eager immediately promotes any already-connected
// deferred MCP tools into StableSpecs.
func (m *MCPManager) SetDeferredLoading(enabled bool) {
	if enabled {
		m.SetDeferredLoadingMode("always")
	} else {
		m.SetDeferredLoadingMode("never")
	}
}

// SetDeferredLoadingMode configures MCP deferred loading policy:
//   - "never":  always register MCP tools eagerly into StableSpecs
//   - "always": always register MCP tools deferred until mcp_tool_search activates them
//   - "auto":   register small toolsets (<= 6 total tools) eagerly before Turn 1
//     and defer larger toolsets or async arrivals after LockToolPrefix()
func (m *MCPManager) SetDeferredLoadingMode(mode string) {
	if m == nil {
		return
	}
	norm := strings.ToLower(strings.TrimSpace(mode))
	switch norm {
	case "auto", "always", "never":
	default:
		norm = "never"
	}
	m.mu.Lock()
	m.deferredMode = norm
	reg := m.registry
	var candidates []string
	if norm == "never" && reg != nil {
		seen := make(map[string]struct{})
		addCandidate := func(name string) {
			if _, dup := seen[name]; dup {
				return
			}
			seen[name] = struct{}{}
			candidates = append(candidates, name)
		}
		for _, srv := range m.servers {
			if srv.client != nil && srv.status.State == MCPStateConnected {
				for _, d := range srv.status.Tools {
					addCandidate(MCPToolName(d.ServerID, d.Name))
				}
				if srv.status.Capabilities.Resources || len(srv.status.Resources) > 0 {
					addCandidate("mcp_read_resource")
				}
			}
		}
	}
	m.mu.Unlock()
	if len(candidates) == 0 {
		return
	}
	var toPromote []string
	for _, name := range candidates {
		if reg.IsDeferred(name) {
			toPromote = append(toPromote, name)
		}
	}
	sort.Strings(toPromote)
	for _, name := range toPromote {
		reg.ActivateDeferred(name)
	}
}

func (m *MCPManager) shouldDeferToolsLocked(serverID string, incomingCount int) bool {
	switch m.deferredMode {
	case "always":
		return true
	case "auto":
		if m.prefixLocked {
			return true
		}
		total := incomingCount
		for id, srv := range m.servers {
			if id == serverID {
				continue
			}
			if srv.client != nil && srv.status.State == MCPStateConnected {
				total += len(srv.status.Tools)
			}
		}
		return total > mcpAutoEagerThreshold
	default: // "" or "never"
		return false
	}
}

// SetSecretEnvNames updates the LLM provider secret env var names scrubbed from
// stdio MCP child processes and blocked from workspace ${env:...} expansion.
func (m *MCPManager) SetSecretEnvNames(names []string) {
	if m == nil {
		return
	}
	copied := append([]string(nil), names...)
	m.mu.Lock()
	m.secretEnvNames = copied
	m.mu.Unlock()
}

// SetToolResolver sets the toolpath.Resolver used to locate stdio MCP binaries
// and inject ExtraPaths into stdio child PATH.
func (m *MCPManager) SetToolResolver(r *toolpath.Resolver) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.toolResolver = r
	m.mu.Unlock()
}

// SetHTTPTransport overrides the HTTP RoundTripper used for Streamable HTTP MCP servers (primarily for tests).
func (m *MCPManager) SetHTTPTransport(rt http.RoundTripper) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.httpTransport = rt
	m.mu.Unlock()
}

func (m *MCPManager) nextGenLocked() uint64 {
	m.genSeq++
	return m.genSeq
}

func canonicalWorkspaceMCPScope(backend workspace.Backend, root string, isRemote bool) string {
	root = strings.TrimSpace(root)
	if root == "" {
		return ""
	}
	if backend != nil {
		if k := strings.TrimSpace(backend.TrustKey(root)); k != "" {
			return k
		}
	}
	if isRemote {
		return "remote:" + strings.TrimRight(root, "/")
	}
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	root = filepath.Clean(root)
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = filepath.Clean(real)
	}
	return root
}

// NewMCPManager creates an MCPManager bound to reg.
func NewMCPManager(reg *Registry, secretEnvNames []string, onChange func([]MCPServerStatus)) *MCPManager {
	return &MCPManager{
		registry:       reg,
		secretEnvNames: append([]string(nil), secretEnvNames...),
		onChange:       onChange,
		servers:        make(map[string]*managedMCPServer),
	}
}

// DiscoverWorkspaceMCP reads project-level .mcp.json, .dodo/mcp.json, and .dodo/mcp.json (in order,
// with .dodo/mcp.json taking highest precedence). Callers must ONLY invoke this for trusted workspaces.
func DiscoverWorkspaceMCP(ctx context.Context, backend workspace.Backend, root string, isRemote bool) []config.DiscoveredMCPServer {
	if strings.TrimSpace(root) == "" {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	readRel := func(rel string) ([]byte, bool) {
		var abs string
		if isRemote {
			abs = strings.TrimRight(root, "/") + "/" + strings.TrimLeft(rel, "/")
		} else {
			abs = filepath.Join(root, filepath.FromSlash(rel))
		}
		if backend != nil {
			prev, err := backend.ReadPreview(ctx, abs, 128*1024)
			if err != nil || len(prev.Data) == 0 {
				return nil, false
			}
			return prev.Data, true
		}
		data, err := os.ReadFile(abs)
		if err != nil || len(data) == 0 {
			return nil, false
		}
		return data, true
	}

	scope := canonicalWorkspaceMCPScope(backend, root, isRemote)
	var batches [][]config.DiscoveredMCPServer
	// 1. Project config (.dodo/config.jsonc preferred over .dodo/config.json)
	//    nativeAgent.mcpServers stay workspace-scoped (never promoted to global).
	for _, rel := range []string{".dodo/config.jsonc", ".dodo/config.json"} {
		data, ok := readRel(rel)
		if !ok {
			continue
		}
		source := "workspace:" + rel
		parsed, err := config.ParseProjectConfigMCPServers(data, source)
		if err != nil {
			batches = append(batches, []config.DiscoveredMCPServer{{
				ID:           rel,
				Source:       source,
				BindingScope: scope,
				Error:        err.Error(),
			}})
		} else if len(parsed) > 0 {
			for i := range parsed {
				parsed[i].BindingScope = scope
			}
			batches = append(batches, parsed)
		}
		break
	}
	// 2. Dedicated workspace MCP manifests (.mcp.json, .dodo/mcp.json).
	for _, rel := range []string{".mcp.json", ".dodo/mcp.json"} {
		data, ok := readRel(rel)
		if !ok {
			continue
		}
		source := "workspace:" + rel
		parsed, err := config.ParseMCPConfigFile(data, source)
		if err != nil {
			batches = append(batches, []config.DiscoveredMCPServer{{
				ID:           rel,
				Source:       source,
				BindingScope: scope,
				Error:        err.Error(),
			}})
			continue
		}
		if len(parsed) > 0 {
			for i := range parsed {
				parsed[i].BindingScope = scope
			}
			batches = append(batches, parsed)
		}
	}
	if len(batches) == 0 {
		return nil
	}
	return config.MergeMCPServers(nil, batches...)
}

type mcpConnectTask struct {
	id  string
	gen uint64
}

// Reconcile synchronizes live MCP connections with targetEntries.
// Unchanged healthy connections are kept alive; removed/disabled/changed servers
// are cleanly disconnected and their tools unregistered before reconnecting.
// Credentials are resolved strictly by (server ID, config source, workspace scope,
// connection target) binding so overrides or target changes never inherit prior secrets.
func (m *MCPManager) Reconcile(ctx context.Context, targetEntries []config.DiscoveredMCPServer, mcpSecrets map[string]config.BoundMCPSecret) []string {
	notes, _ := m.ReconcileWithRevision(ctx, 0, targetEntries, mcpSecrets)
	return notes
}

// ReconcileWithRevision synchronizes live MCP connections with targetEntries only if
// the manager is still open, ctx is not cancelled, and rev is at least the highest
// revision already applied (when rev > 0). Returns (notes, applied).
func (m *MCPManager) ReconcileWithRevision(ctx context.Context, rev uint64, targetEntries []config.DiscoveredMCPServer, mcpSecrets map[string]config.BoundMCPSecret) ([]string, bool) {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return nil, false
	}
	targetByID := make(map[string]config.DiscoveredMCPServer, len(targetEntries))
	for _, e := range targetEntries {
		targetByID[e.ID] = e
	}

	var (
		toClose   []*MCPClient
		toCancel  []context.CancelFunc
		toConnect []mcpConnectTask
		notes     []string
	)

	m.mu.Lock()
	if m.closed || ctx.Err() != nil {
		m.mu.Unlock()
		return nil, false
	}
	if rev > 0 && rev < m.appliedRev {
		m.mu.Unlock()
		return nil, false
	}
	if rev > m.appliedRev {
		m.appliedRev = rev
	}
	if len(m.servers) == 0 && len(targetEntries) == 0 {
		m.mu.Unlock()
		return nil, true
	}
	// 1. Remove servers no longer in targetEntries.
	for id, srv := range m.servers {
		if _, ok := targetByID[id]; !ok {
			if srv.cancel != nil {
				toCancel = append(toCancel, srv.cancel)
				srv.cancel = nil
			}
			srv.attemptGen = m.nextGenLocked()
			if srv.client != nil {
				toClose = append(toClose, srv.client)
				srv.client = nil
			}
			m.unregisterServerToolsLocked(id)
			delete(m.servers, id)
		}
	}

	// 2. Reconcile existing & new entries.
	for _, rawEntry := range targetEntries {
		entry := rawEntry
		entry.Source = entry.EffectiveSource()
		entry.BindingScope = entry.EffectiveBindingScope()
		entry.Config = config.CloneMCPServerConfig(rawEntry.Config)

		secrets, rebindRequired := config.ResolveBoundMCPSecrets(entry, mcpSecrets)
		fp := mcpEntryFingerprint(entry, secrets)
		existing := m.servers[entry.ID]

		if entry.Error != "" {
			if existing != nil {
				if existing.cancel != nil {
					toCancel = append(toCancel, existing.cancel)
					existing.cancel = nil
				}
				if existing.client != nil {
					toClose = append(toClose, existing.client)
					m.unregisterServerToolsLocked(entry.ID)
				}
			}
			gen := m.nextGenLocked()
			m.servers[entry.ID] = &managedMCPServer{
				entry:                entry,
				secrets:              secrets,
				secretRebindRequired: rebindRequired,
				fingerprint:          fp,
				attemptGen:           gen,
				status: MCPServerStatus{
					ID:                   entry.ID,
					Source:               entry.Source,
					BindingScope:         entry.BindingScope,
					Config:               config.CloneMCPServerConfig(entry.Config),
					State:                MCPStateError,
					LastError:            entry.Error,
					SecretRebindRequired: rebindRequired,
				},
			}
			notes = append(notes, fmt.Sprintf("MCP %s config error: %s", entry.ID, entry.Error))
			continue
		}

		if entry.Config.Disabled {
			if existing != nil {
				if existing.cancel != nil {
					toCancel = append(toCancel, existing.cancel)
					existing.cancel = nil
				}
				if existing.client != nil {
					toClose = append(toClose, existing.client)
					m.unregisterServerToolsLocked(entry.ID)
				}
			}
			gen := m.nextGenLocked()
			m.servers[entry.ID] = &managedMCPServer{
				entry:                entry,
				secrets:              secrets,
				secretRebindRequired: rebindRequired,
				fingerprint:          fp,
				attemptGen:           gen,
				status: MCPServerStatus{
					ID:                   entry.ID,
					Source:               entry.Source,
					BindingScope:         entry.BindingScope,
					Config:               config.CloneMCPServerConfig(entry.Config),
					State:                MCPStateDisabled,
					SecretRebindRequired: rebindRequired,
				},
			}
			continue
		}

		if rebindRequired {
			notes = append(notes, fmt.Sprintf("MCP %s: saved credentials belong to a different source or target and were withheld; re-bind in Agent Config → MCP", entry.ID))
		}

		// Keep healthy or in-flight unchanged connections intact (avoid killing an
		// active handshake when a concurrent Reconcile arrives with identical config).
		if existing != nil && existing.fingerprint == fp &&
			((existing.client != nil && existing.status.State == MCPStateConnected) || existing.status.State == MCPStateConnecting) {
			existing.entry = entry
			existing.secretRebindRequired = rebindRequired
			existing.status.Source = entry.Source
			existing.status.BindingScope = entry.BindingScope
			existing.status.SecretRebindRequired = rebindRequired
			continue
		}

		if existing != nil {
			if existing.cancel != nil {
				toCancel = append(toCancel, existing.cancel)
				existing.cancel = nil
			}
			if existing.client != nil {
				toClose = append(toClose, existing.client)
				m.unregisterServerToolsLocked(entry.ID)
			}
		}
		gen := m.nextGenLocked()
		m.servers[entry.ID] = &managedMCPServer{
			entry:                entry,
			secrets:              secrets,
			secretRebindRequired: rebindRequired,
			fingerprint:          fp,
			attemptGen:           gen,
			status: MCPServerStatus{
				ID:                   entry.ID,
				Source:               entry.Source,
				BindingScope:         entry.BindingScope,
				Config:               config.CloneMCPServerConfig(entry.Config),
				State:                MCPStateConnecting,
				SecretRebindRequired: rebindRequired,
			},
		}
		toConnect = append(toConnect, mcpConnectTask{id: entry.ID, gen: gen})
	}
	m.syncResourceToolLocked()
	m.mu.Unlock()

	for _, cancel := range toCancel {
		cancel()
	}
	for _, cl := range toClose {
		_ = cl.Close()
	}
	m.notifyChanged()

	if len(toConnect) == 0 {
		return notes, true
	}
	// Connect independent MCP servers concurrently with bounded parallelism so
	// one slow stdio/HTTP server never blocks others or exhausts a shared budget.
	const maxParallelMCPConnect = 8
	results := make([]string, len(toConnect))
	started := make([]bool, len(toConnect))
	sem := make(chan struct{}, min(len(toConnect), maxParallelMCPConnect))
	var wg sync.WaitGroup
	for i, task := range toConnect {
		if ctx.Err() != nil {
			break
		}
		started[i] = true
		wg.Add(1)
		sem <- struct{}{}
		go func(idx int, t mcpConnectTask) {
			defer wg.Done()
			defer func() { <-sem }()
			if ctx.Err() != nil {
				m.markConnectCancelled(t.id, t.gen)
				return
			}
			if note, err := m.connectServer(ctx, t.id, t.gen); err != nil {
				results[idx] = fmt.Sprintf("MCP %s unavailable: %v", t.id, err)
			} else if note != "" {
				results[idx] = note
			}
		}(i, task)
	}
	wg.Wait()
	cancelledAny := false
	for i, task := range toConnect {
		if !started[i] {
			if m.markConnectCancelled(task.id, task.gen) {
				cancelledAny = true
			}
		}
	}
	if cancelledAny {
		m.notifyChanged()
	}
	for _, r := range results {
		if r != "" {
			notes = append(notes, r)
		}
	}
	return notes, true
}

func (m *MCPManager) markConnectCancelled(id string, expectedGen uint64) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur := m.servers[id]
	if m.closed || cur == nil || cur.attemptGen != expectedGen || cur.status.State != MCPStateConnecting {
		return false
	}
	cur.cancel = nil
	cur.status.State = MCPStateDisconnected
	cur.status.LastError = "connection cancelled"
	return true
}

// ReconnectOne disconnects (if connected) and reconnects server id.
func (m *MCPManager) ReconnectOne(ctx context.Context, id string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	m.DisconnectOne(id)
	m.mu.Lock()
	if m.closed || ctx.Err() != nil {
		m.mu.Unlock()
		return "", ErrMCPNotConnected
	}
	srv, ok := m.servers[id]
	if !ok {
		m.mu.Unlock()
		return "", fmt.Errorf("unknown MCP server %q", id)
	}
	if srv.entry.Config.Disabled {
		m.mu.Unlock()
		return "", fmt.Errorf("MCP server %q is disabled", id)
	}
	if srv.cancel != nil {
		prevCancel := srv.cancel
		srv.cancel = nil
		prevCancel()
	}
	gen := m.nextGenLocked()
	srv.attemptGen = gen
	srv.status.State = MCPStateConnecting
	srv.status.LastError = ""
	m.mu.Unlock()
	m.notifyChanged()
	return m.connectServer(ctx, id, gen)
}

// DisconnectOne closes server id, cancels any in-flight handshake, and unregisters its tools.
func (m *MCPManager) DisconnectOne(id string) {
	m.mu.Lock()
	srv := m.servers[id]
	var (
		cl     *MCPClient
		cancel context.CancelFunc
	)
	if srv != nil {
		cancel = srv.cancel
		srv.cancel = nil
		srv.attemptGen = m.nextGenLocked()
		cl = srv.client
		srv.client = nil
		m.unregisterServerToolsLocked(id)
		if srv.entry.Config.Disabled {
			srv.status.State = MCPStateDisabled
		} else {
			srv.status.State = MCPStateDisconnected
		}
		srv.status.LastError = ""
		srv.status.Tools = nil
		srv.status.Resources = nil
		srv.status.Prompts = nil
		if cl != nil {
			srv.status.StderrTail = cl.RecentStderr()
		}
		m.syncResourceToolLocked()
	}
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if cl != nil {
		_ = cl.Close()
	}
	m.notifyChanged()
}

func (m *MCPManager) connectServer(ctx context.Context, id string, expectedGen uint64) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	m.mu.Lock()
	srv, ok := m.servers[id]
	if m.closed || !ok || srv.attemptGen != expectedGen || ctx.Err() != nil {
		m.mu.Unlock()
		return "", nil
	}
	perServerTimeout := time.Duration(srv.entry.Config.EffectiveTimeoutSec()) * time.Second
	attemptCtx, cancel := context.WithTimeout(ctx, perServerTimeout)
	if srv.cancel != nil {
		prev := srv.cancel
		prev()
	}
	srv.cancel = cancel
	entry := srv.entry
	entry.Config = config.CloneMCPServerConfig(srv.entry.Config)
	secrets := cloneStringMap(srv.secrets)
	rebindRequired := srv.secretRebindRequired
	secretEnvs := append([]string(nil), m.secretEnvNames...)
	resolver := m.toolResolver
	rt := m.httpTransport
	m.mu.Unlock()
	defer cancel()

	client, err := ConnectMCPWithOptions(attemptCtx, id, entry.Config, ConnectMCPOptions{
		Secrets:        secrets,
		SecretEnvNames: secretEnvs,
		WorkspaceScope: entry.EffectiveSource() != "global",
		ToolResolver:   resolver,
		HTTPTransport:  rt,
	})
	if err != nil {
		m.mu.Lock()
		cur := m.servers[id]
		if m.closed || cur == nil || cur.attemptGen != expectedGen {
			m.mu.Unlock()
			return "", nil
		}
		cur.cancel = nil
		cur.status.State = MCPStateError
		cur.status.LastError = err.Error()
		m.mu.Unlock()
		m.notifyChanged()
		return "", err
	}

	caps := client.Capabilities()
	info := client.ServerInfo()

	var (
		toolDescs []MCPToolDescriptor
		resDescs  []MCPResourceDescriptor
		prmDescs  []MCPPromptDescriptor
	)
	if list, lerr := client.ListTools(attemptCtx); lerr == nil {
		toolDescs = list
	} else if caps.Tools || (!caps.Resources && !caps.Prompts) {
		stderr := client.RecentStderr()
		_ = client.Close()
		m.mu.Lock()
		cur := m.servers[id]
		if m.closed || cur == nil || cur.attemptGen != expectedGen {
			m.mu.Unlock()
			return "", nil
		}
		cur.cancel = nil
		cur.status.State = MCPStateError
		cur.status.LastError = fmt.Sprintf("tools/list failed: %v", lerr)
		cur.status.StderrTail = stderr
		m.mu.Unlock()
		m.notifyChanged()
		return "", fmt.Errorf("tools/list failed: %w", lerr)
	}
	if caps.Resources {
		if list, rerr := client.ListResources(attemptCtx); rerr == nil {
			resDescs = list
		}
	}
	if caps.Prompts {
		if list, perr := client.ListPrompts(attemptCtx); perr == nil {
			prmDescs = list
		}
	}

	m.mu.Lock()
	cur := m.servers[id]
	if m.closed || cur == nil || cur.attemptGen != expectedGen {
		m.mu.Unlock()
		_ = client.Close()
		return "", nil
	}
	cur.cancel = nil
	if cur.client != nil {
		old := cur.client
		go old.Close()
	}
	cur.client = client
	client.SetOnDisconnect(func(derr error) {
		m.handleClientDisconnect(id, expectedGen, client, derr)
	})
	cur.status = MCPServerStatus{
		ID:                   id,
		Source:               entry.Source,
		BindingScope:         entry.BindingScope,
		Config:               config.CloneMCPServerConfig(entry.Config),
		State:                MCPStateConnected,
		ServerName:           info.Name,
		ServerVersion:        info.Version,
		Capabilities:         caps,
		Tools:                toolDescs,
		Resources:            resDescs,
		Prompts:              prmDescs,
		StderrTail:           client.RecentStderr(),
		SecretRebindRequired: rebindRequired,
		ConnectedAt:          time.Now(),
	}
	m.unregisterServerToolsLocked(id)
	deferTools := m.shouldDeferToolsLocked(id, len(toolDescs))
	if m.registry != nil {
		for _, d := range toolDescs {
			adapter := MCPToolAdapter{
				Client: client,
				Desc:   d,
				Reconnect: func(rctx context.Context, serverID string) (*MCPClient, error) {
					return m.reconnectClient(rctx, serverID)
				},
			}
			if deferTools {
				m.registry.RegisterDeferred(adapter)
			} else {
				m.registry.Register(adapter)
			}
		}
	}
	m.syncResourceToolLocked()
	m.mu.Unlock()
	m.notifyChanged()

	var capsSummary []string
	capsSummary = append(capsSummary, fmt.Sprintf("%d tool(s)", len(toolDescs)))
	if len(resDescs) > 0 {
		capsSummary = append(capsSummary, fmt.Sprintf("%d resource(s)", len(resDescs)))
	}
	if len(prmDescs) > 0 {
		capsSummary = append(capsSummary, fmt.Sprintf("%d prompt(s)", len(prmDescs)))
	}
	return fmt.Sprintf("MCP %s connected (%s)", id, strings.Join(capsSummary, ", ")), nil
}

func (m *MCPManager) unregisterServerToolsLocked(serverID string) {
	if m.registry == nil {
		return
	}
	m.registry.UnregisterWhere(func(t Tool) bool {
		if adapter, ok := t.(MCPToolAdapter); ok {
			return adapter.Desc.ServerID == serverID
		}
		return false
	})
}

func (m *MCPManager) handleClientDisconnect(id string, expectedGen uint64, client *MCPClient, derr error) {
	m.mu.Lock()
	cur := m.servers[id]
	if m.closed || cur == nil || cur.attemptGen != expectedGen || cur.client != client {
		m.mu.Unlock()
		return
	}
	cur.client = nil
	cur.status.State = MCPStateError
	if derr != nil {
		cur.status.LastError = fmt.Sprintf("disconnected unexpectedly: %v", derr)
	} else {
		cur.status.LastError = "disconnected unexpectedly"
	}
	if tail := client.RecentStderr(); tail != "" {
		cur.status.StderrTail = tail
	}
	m.unregisterServerToolsLocked(id)
	m.syncResourceToolLocked()
	m.mu.Unlock()
	_ = client.Close()
	m.notifyChanged()
}

func (m *MCPManager) reconnectClient(ctx context.Context, serverID string) (*MCPClient, error) {
	if _, err := m.ReconnectOne(ctx, serverID); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if srv := m.servers[serverID]; srv != nil && srv.client != nil && srv.status.State == MCPStateConnected {
		return srv.client, nil
	}
	return nil, ErrMCPNotConnected
}

func (m *MCPManager) syncResourceToolLocked() {
	if m.registry == nil {
		return
	}
	hasResources := false
	for _, srv := range m.servers {
		if srv.client != nil && srv.status.State == MCPStateConnected && (srv.status.Capabilities.Resources || len(srv.status.Resources) > 0) {
			hasResources = true
			break
		}
	}
	if hasResources {
		// The resource adapter is shared by all servers. A refresh after
		// prefix lock must not demote an adapter already visible to the model.
		if _, ok := m.registry.Get("mcp_read_resource"); ok {
			return
		}
		if m.shouldDeferToolsLocked("", 0) {
			m.registry.RegisterDeferred(MCPReadResourceTool{})
		} else {
			m.registry.Register(MCPReadResourceTool{})
		}
	} else {
		m.registry.Unregister("mcp_read_resource")
	}
}

// SearchAndActivateTools queries managed MCP servers; non-empty queries search
// and activate matching tools while empty queries browse connected servers,
// tool summaries, and resource URIs without activating schemas.
func (m *MCPManager) SearchAndActivateTools(query, serverFilter string, limit int) string {
	return m.SearchTools(query, serverFilter, limit, nil)
}

// SearchTools queries managed MCP servers with explicit browse vs activate control.
// When activate is nil, non-empty queries activate matching tools and empty queries
// browse without mutating the active req.Tools prefix.
func (m *MCPManager) SearchTools(query, serverFilter string, limit int, activate *bool) string {
	if m == nil {
		return "No MCP servers are configured."
	}
	if limit <= 0 {
		limit = 8
	}
	if limit > 20 {
		limit = 20
	}
	snaps := m.Snapshot()
	if len(snaps) == 0 {
		return "No MCP servers are configured for this session."
	}

	query = strings.TrimSpace(query)
	shouldActivate := query != ""
	if activate != nil {
		shouldActivate = *activate
	}

	var statusParts []string
	var visibleResources []MCPResourceDescriptor
	hasResources := false
	for _, st := range snaps {
		if serverFilter != "" && !strings.EqualFold(st.ID, serverFilter) {
			continue
		}
		if st.State == MCPStateConnected {
			statusParts = append(statusParts, fmt.Sprintf("%s (connected: %d tools, %d resources)", st.ID, len(st.Tools), len(st.Resources)))
			if st.Capabilities.Resources || len(st.Resources) > 0 {
				hasResources = true
				visibleResources = append(visibleResources, st.Resources...)
			}
		} else {
			statusParts = append(statusParts, fmt.Sprintf("%s (%s)", st.ID, st.State))
		}
	}
	if len(statusParts) == 0 {
		return fmt.Sprintf("No MCP server matching %q.", serverFilter)
	}

	tokens := strings.Fields(strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(query, "_", " "), "-", " ")))
	type matchItem struct {
		toolName   string
		serverID   string
		rawName    string
		desc       string
		readOnly   bool
		schema     json.RawMessage
		score      int
		isResource bool
	}
	var matches []matchItem
	scoreText := func(name, server, desc string, schema json.RawMessage) int {
		if len(tokens) == 0 {
			return 1
		}
		hayName := strings.ToLower(name + " " + server)
		hayDesc := strings.ToLower(desc)
		haySchema := extractSchemaSearchTerms(schema)
		score := 0
		for _, tok := range tokens {
			if strings.Contains(hayName, tok) {
				score += 10
			} else if strings.Contains(hayDesc, tok) {
				score += 5
			} else if haySchema != "" && strings.Contains(haySchema, tok) {
				score += 2
			}
		}
		return score
	}
	for _, st := range snaps {
		if st.State != MCPStateConnected {
			continue
		}
		if serverFilter != "" && !strings.EqualFold(st.ID, serverFilter) {
			continue
		}
		for _, d := range st.Tools {
			tName := MCPToolName(d.ServerID, d.Name)
			sc := scoreText(tName+" "+d.Name, d.ServerID, d.Description, d.InputSchema)
			if sc > 0 {
				matches = append(matches, matchItem{
					toolName: tName,
					serverID: d.ServerID,
					rawName:  d.Name,
					desc:     d.Description,
					readOnly: d.ReadOnlyHint,
					schema:   d.InputSchema,
					score:    sc,
				})
			}
		}
	}
	if hasResources {
		resTool := MCPReadResourceTool{}
		resHay := resTool.Description()
		includeResourceURIsInScore := len(matches) == 0 || strings.Contains(query, "://")
		if !includeResourceURIsInScore {
			for _, tok := range tokens {
				if tok == "resource" || tok == "resources" || tok == "uri" {
					includeResourceURIsInScore = true
					break
				}
			}
		}
		if includeResourceURIsInScore {
			for _, r := range visibleResources {
				resHay += " " + r.URI + " " + r.Name + " " + r.Description
			}
		}
		if sc := scoreText(resTool.Name(), "mcp resource", resHay, resTool.Schema()); sc > 0 {
			matches = append(matches, matchItem{
				toolName:   resTool.Name(),
				serverID:   "mcp",
				rawName:    resTool.Name(),
				desc:       resTool.Description(),
				readOnly:   true,
				schema:     resTool.Schema(),
				score:      sc,
				isResource: true,
			})
		}
	}
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].score != matches[j].score {
			return matches[i].score > matches[j].score
		}
		return matches[i].toolName < matches[j].toolName
	})

	var sb strings.Builder
	fmt.Fprintf(&sb, "MCP Servers: %s\n", strings.Join(statusParts, "; "))
	if len(matches) == 0 && (shouldActivate || len(visibleResources) == 0) {
		if query != "" {
			fmt.Fprintf(&sb, "No connected MCP tools matched %q. Call mcp_tool_search with an empty query to browse available tools and resources.", query)
		} else {
			sb.WriteString("No connected MCP tools are currently available.")
		}
		return sb.String()
	}
	totalMatches := len(matches)
	if len(matches) > limit {
		matches = matches[:limit]
	}

	// Browse-only mode: concise index + resource URIs without activating schemas
	// (keeps req.Tools lean and preserves provider KV prompt caches).
	if !shouldActivate {
		if len(matches) > 0 {
			fmt.Fprintf(&sb, "Available MCP tools (%d of %d shown; call mcp_tool_search(query=...) to activate):\n", len(matches), totalMatches)
			for _, it := range matches {
				modeTag := "mutating"
				if it.readOnly {
					modeTag = "read-only"
				}
				desc := singleLineMCPDesc(it.desc, 120)
				if desc != "" {
					fmt.Fprintf(&sb, "- %s [%s] — %s\n", it.toolName, modeTag, desc)
				} else {
					fmt.Fprintf(&sb, "- %s [%s]\n", it.toolName, modeTag)
				}
			}
		}
		appendMCPResourceListing(&sb, visibleResources, nil)
		return strings.TrimRight(sb.String(), "\n")
	}

	fmt.Fprintf(&sb, "Activated %d of %d matching MCP tool(s):\n", len(matches), totalMatches)
	matchedResourceTool := false
	for _, it := range matches {
		if it.isResource {
			matchedResourceTool = true
		}
		if m.registry != nil {
			m.registry.ActivateDeferred(it.toolName)
		}
		modeTag := "mutating"
		if it.readOnly {
			modeTag = "read-only"
		}
		fmt.Fprintf(&sb, "\n- %s [%s]", it.toolName, modeTag)
		if !it.isResource {
			fmt.Fprintf(&sb, " (server=%s, tool=%s)", it.serverID, it.rawName)
		}
		if strings.TrimSpace(it.desc) != "" {
			fmt.Fprintf(&sb, "\n  Description: %s", strings.TrimSpace(it.desc))
		}
		if len(it.schema) > 0 {
			fmt.Fprintf(&sb, "\n  Schema: %s", strings.TrimSpace(string(it.schema)))
		}
	}
	if matchedResourceTool && len(visibleResources) > 0 {
		sb.WriteByte('\n')
		appendMCPResourceListing(&sb, visibleResources, tokens)
	}
	return strings.TrimRight(sb.String(), "\n")
}

func appendMCPResourceListing(sb *strings.Builder, resources []MCPResourceDescriptor, filterTokens []string) {
	if len(resources) == 0 {
		return
	}
	var shown []MCPResourceDescriptor
	if len(filterTokens) > 0 {
		for _, r := range resources {
			hay := strings.ToLower(r.ServerID + " " + r.URI + " " + r.Name + " " + r.Description)
			for _, tok := range filterTokens {
				if tok == "resource" || tok == "resources" || tok == "uri" || strings.Contains(hay, tok) {
					shown = append(shown, r)
					break
				}
			}
		}
	}
	if len(shown) == 0 {
		shown = resources
	}
	const maxResourcesShown = 25
	total := len(shown)
	if len(shown) > maxResourcesShown {
		shown = shown[:maxResourcesShown]
	}
	fmt.Fprintf(sb, "\nAvailable MCP Resources (%d of %d; use mcp_read_resource with server and uri):\n", len(shown), total)
	for _, r := range shown {
		fmt.Fprintf(sb, "- server=%s uri=%s", r.ServerID, r.URI)
		if r.Name != "" {
			fmt.Fprintf(sb, " (%s", r.Name)
			if r.MimeType != "" {
				fmt.Fprintf(sb, ", %s", r.MimeType)
			}
			sb.WriteByte(')')
		} else if r.MimeType != "" {
			fmt.Fprintf(sb, " (%s)", r.MimeType)
		}
		if desc := singleLineMCPDesc(r.Description, 100); desc != "" {
			fmt.Fprintf(sb, " — %s", desc)
		}
		sb.WriteByte('\n')
	}
}

func singleLineMCPDesc(s string, maxBytes int) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	line = strings.Join(strings.Fields(line), " ")
	if maxBytes > 0 && len(line) > maxBytes {
		return validUTF8Prefix(line, maxBytes) + "…"
	}
	return line
}

// extractSchemaSearchTerms collects only parameter property names and property
// descriptions from a JSON Schema so search queries never falsely match JSON
// Schema meta-keywords like "type", "string", "object", "properties", "required".
func extractSchemaSearchTerms(schema json.RawMessage) string {
	if len(bytes.TrimSpace(schema)) == 0 {
		return ""
	}
	var doc struct {
		Properties map[string]struct {
			Description string `json:"description"`
			Title       string `json:"title"`
		} `json:"properties"`
	}
	if json.Unmarshal(schema, &doc) != nil || len(doc.Properties) == 0 {
		return ""
	}
	var parts []string
	for k, prop := range doc.Properties {
		parts = append(parts, k)
		if prop.Title != "" {
			parts = append(parts, prop.Title)
		}
		if prop.Description != "" {
			parts = append(parts, prop.Description)
		}
	}
	return strings.ToLower(strings.Join(parts, " "))
}

// Snapshot returns a sorted copy of every managed MCP server status.
func (m *MCPManager) Snapshot() []MCPServerStatus {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]MCPServerStatus, 0, len(m.servers))
	for _, srv := range m.servers {
		st := srv.status
		st.Config = config.CloneMCPServerConfig(st.Config)
		if srv.client != nil {
			if tail := srv.client.RecentStderr(); tail != "" {
				st.StderrTail = tail
			}
		}
		st.Tools = append([]MCPToolDescriptor(nil), st.Tools...)
		st.Resources = append([]MCPResourceDescriptor(nil), st.Resources...)
		st.Prompts = append([]MCPPromptDescriptor(nil), st.Prompts...)
		out = append(out, st)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].ID < out[j].ID
	})
	return out
}

// AllResources returns all resources advertised by currently connected MCP servers.
func (m *MCPManager) AllResources() []MCPResourceDescriptor {
	snaps := m.Snapshot()
	var out []MCPResourceDescriptor
	for _, s := range snaps {
		if s.State == MCPStateConnected {
			out = append(out, s.Resources...)
		}
	}
	return out
}

// AllPrompts returns all prompts advertised by currently connected MCP servers.
func (m *MCPManager) AllPrompts() []MCPPromptDescriptor {
	snaps := m.Snapshot()
	var out []MCPPromptDescriptor
	for _, s := range snaps {
		if s.State == MCPStateConnected {
			out = append(out, s.Prompts...)
		}
	}
	return out
}

// ReadResource reads uri from connected serverID.
func (m *MCPManager) ReadResource(ctx context.Context, serverID, uri string) (string, string, error) {
	m.mu.Lock()
	srv := m.servers[serverID]
	var cl *MCPClient
	if srv != nil {
		cl = srv.client
	}
	m.mu.Unlock()
	if cl == nil {
		return "", "", fmt.Errorf("MCP server %q is not connected", serverID)
	}
	return cl.ReadResource(ctx, uri)
}

// GetPrompt fetches prompt name from connected serverID.
func (m *MCPManager) GetPrompt(ctx context.Context, serverID, name string, args map[string]string) (string, error) {
	m.mu.Lock()
	srv := m.servers[serverID]
	var cl *MCPClient
	if srv != nil {
		cl = srv.client
	}
	m.mu.Unlock()
	if cl == nil {
		return "", fmt.Errorf("MCP server %q is not connected", serverID)
	}
	return cl.GetPrompt(ctx, name, args)
}

// CloseAll permanently closes the manager, closes all managed MCP clients,
// cancels in-flight handshakes, and unregisters their tools so subsequent stale
// reconciles can never repopulate state after shutdown.
func (m *MCPManager) CloseAll() {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.closed = true
	var (
		toClose  []*MCPClient
		toCancel []context.CancelFunc
	)
	for id, srv := range m.servers {
		if srv.cancel != nil {
			toCancel = append(toCancel, srv.cancel)
			srv.cancel = nil
		}
		srv.attemptGen = m.nextGenLocked()
		if srv.client != nil {
			toClose = append(toClose, srv.client)
			srv.client = nil
		}
		m.unregisterServerToolsLocked(id)
	}
	clear(m.servers)
	m.syncResourceToolLocked()
	m.mu.Unlock()
	for _, cancel := range toCancel {
		cancel()
	}
	for _, cl := range toClose {
		_ = cl.Close()
	}
}

func (m *MCPManager) notifyChanged() {
	if m == nil || m.onChange == nil {
		return
	}
	m.notifyMu.Lock()
	defer m.notifyMu.Unlock()
	m.mu.Lock()
	closed := m.closed
	m.mu.Unlock()
	if closed {
		return
	}
	m.onChange(m.Snapshot())
}

// TestMCPServer performs a standalone connect + discovery check without modifying any live session.
func TestMCPServer(ctx context.Context, id string, cfg config.MCPServerConfig, secrets map[string]string, secretEnvNames []string) MCPTestResult {
	return TestMCPServerWithOptions(ctx, id, cfg, ConnectMCPOptions{
		Secrets:        secrets,
		SecretEnvNames: secretEnvNames,
	})
}

// TestMCPServerWithOptions performs a standalone connect + discovery check with explicit ConnectMCPOptions.
func TestMCPServerWithOptions(ctx context.Context, id string, cfg config.MCPServerConfig, opts ConnectMCPOptions) MCPTestResult {
	start := time.Now()
	res := MCPTestResult{ServerID: id}
	if err := config.ValidateMCPServerConfig(id, cfg); err != nil {
		res.Err = err
		res.Elapsed = time.Since(start)
		return res
	}
	cfg.Disabled = false
	cl, err := ConnectMCPWithOptions(ctx, id, cfg, opts)
	if err != nil {
		res.Err = err
		res.Elapsed = time.Since(start)
		return res
	}
	defer cl.Close()
	res.ServerInfo = cl.ServerInfo()
	res.Capabilities = cl.Capabilities()
	if list, lerr := cl.ListTools(ctx); lerr == nil {
		res.Tools = list
	} else if res.Capabilities.Tools || (!res.Capabilities.Resources && !res.Capabilities.Prompts) {
		res.Err = fmt.Errorf("tools/list failed: %w", lerr)
	}
	if res.Capabilities.Resources {
		if list, rerr := cl.ListResources(ctx); rerr == nil {
			res.Resources = list
		}
	}
	if res.Capabilities.Prompts {
		if list, perr := cl.ListPrompts(ctx); perr == nil {
			res.Prompts = list
		}
	}
	res.StderrTail = cl.RecentStderr()
	res.Elapsed = time.Since(start)
	return res
}

// MCPReadResourceTool lets the agent read a resource exposed by a connected MCP server.
type MCPReadResourceTool struct{}

func (MCPReadResourceTool) Name() string   { return "mcp_read_resource" }
func (MCPReadResourceTool) Kind() string   { return "read" }
func (MCPReadResourceTool) ReadOnly() bool { return true }
func (MCPReadResourceTool) Description() string {
	return "Read a resource URI exposed by a connected MCP server."
}
func (MCPReadResourceTool) Schema() json.RawMessage {
	return json.RawMessage(`{
  "type": "object",
  "properties": {
    "server": {"type": "string", "description": "Connected MCP server ID"},
    "uri": {"type": "string", "description": "Resource URI advertised by the MCP server"}
  },
  "required": ["server", "uri"],
  "additionalProperties": false
}`)
}

func (MCPReadResourceTool) Execute(ctx context.Context, ec *ExecContext, raw json.RawMessage) ToolOutput {
	var args struct {
		Server string `json:"server"`
		URI    string `json:"uri"`
	}
	if err := json.Unmarshal(raw, &args); err != nil {
		return ToolOutput{IsError: true, Title: "mcp_read_resource", Text: fmt.Sprintf("invalid arguments: %v", err)}
	}
	args.Server = strings.TrimSpace(args.Server)
	args.URI = strings.TrimSpace(args.URI)
	if args.Server == "" || args.URI == "" {
		return ToolOutput{IsError: true, Title: "mcp_read_resource", Text: "both server and uri are required"}
	}
	if ec == nil || ec.ReadMCPResource == nil {
		return ToolOutput{IsError: true, Title: "mcp_read_resource", Text: "MCP resource reader is unavailable"}
	}
	content, mime, err := ec.ReadMCPResource(ctx, args.Server, args.URI)
	if err != nil {
		return ToolOutput{IsError: true, Title: fmt.Sprintf("MCP %s read %s", args.Server, args.URI), Text: err.Error()}
	}
	shaped, spill := ShapeOutput(content, ec.ScratchDir, "mcp-res-"+args.Server, 16*1024)
	header := ""
	if mime != "" {
		header = fmt.Sprintf("[MIME: %s]\n", mime)
	}
	return ToolOutput{
		Title:     fmt.Sprintf("MCP %s: %s", args.Server, args.URI),
		Text:      header + shaped,
		SpillPath: spill,
		Metadata:  map[string]any{"mcpServer": args.Server, "uri": args.URI},
	}
}

func mcpEntryFingerprint(entry config.DiscoveredMCPServer, secrets map[string]string) string {
	b, _ := json.Marshal(entry.Config)
	h := sha256.New()
	_, _ = h.Write([]byte(entry.ID + "\x00" + entry.EffectiveSource() + "\x00" + entry.EffectiveBindingScope() + "\x00" + entry.Error + "\x00"))
	_, _ = h.Write(b)
	if len(secrets) > 0 {
		keys := sortedKeys(secrets)
		for _, k := range keys {
			_, _ = h.Write([]byte("\x00" + k + "=" + secrets[k]))
		}
	}
	return hex.EncodeToString(h.Sum(nil)[:12])
}

func cloneStringMap(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// ErrMCPNotConnected indicates an operation targeted an unconnected MCP server.
var ErrMCPNotConnected = errors.New("mcp server not connected")
