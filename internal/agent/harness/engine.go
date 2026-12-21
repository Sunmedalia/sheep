package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"dodo/internal/acp"
	"dodo/internal/agent"
	"dodo/internal/agent/llm"
	"dodo/internal/agent/skills"
	"dodo/internal/agent/tools"
	"dodo/internal/config"
	"dodo/internal/toolpath"
)

// EventKind categorizes real-time Harness lifecycle events streamed to UI / CLI / ACP server.
type EventKind uint8

const (
	EventTurnStart EventKind = iota
	EventTextDelta
	EventThinkingDelta
	EventThinkingDone
	EventPlanUpdate
	EventToolStart
	EventToolUpdate
	EventToolDone
	EventSubagentStart
	EventSubagentDone
	EventUsageUpdate
	EventModeChanged
	EventCompacted
	EventCheckpointCreated
	EventMCPStatusChanged
	EventSystemNotice
	EventTurnDone
	// EventUserMessageInjected reports a queued steering / follow-up user
	// message delivered into the running turn (SystemKind = "steering" | "follow_up").
	EventUserMessageInjected
	EventVerification
	EventThinkingStart
	EventStepReset
	EventEffortChanged
)

// Event carries one streaming harness notification.
type Event struct {
	ErrorKind             string          `json:",omitempty"`
	Checks                []CheckEvidence `json:",omitempty"`
	EditVersion           int             `json:",omitempty"`
	EditedFiles           []string        `json:",omitempty"`
	Kind                  EventKind
	TurnID                string
	MessageID             string
	Text                  string
	Title                 string
	ToolCallID            string
	ToolName              string
	ToolKind              string
	Status                string // "pending" | "in_progress" | "completed" | "failed"
	RawInput              json.RawMessage
	DurationMs            int64
	OutputTokensPerSecond float64
	SpillPath             string
	MCPServer             string
	SystemKind            string // "info" | "notice" | "error" | "checkpoint" | "compaction" | "skill" | "mcp"
	Redacted              bool
	Locations             []acp.ToolCallLocation
	Diffs                 []tools.FileDiff
	TermTail              string
	Plan                  []acp.PlanEntry
	Mode                  string
	Effort                string
	SubagentID            string
	SubagentRole          string
	Subagent              *SubagentResult `json:",omitempty"`
	CheckpointID          string
	Usage                 *llm.Usage
	TotalUsage            *llm.Usage
	LastPromptTokens      int
	PromptEstimated       bool
	LastCacheReadTokens   int
	ContextWindow         int
	ContextWindowExplicit bool
	MCPServers            []tools.MCPServerStatus
	StopReason            string
	IsError               bool
	Labels                []string // context chip labels for EventUserMessageInjected
}

// StreamOutput describes which live response events a client can retract.
type StreamOutput uint8

const (
	StreamResettable            StreamOutput = iota // workbench and JSON event consumers
	StreamAppendText                                // CLI stdout
	StreamAppendTextAndThinking                     // ACP v1
)

// FallbackEntry pairs a backup provider, config, and model tried in order when
// the primary provider fails before streaming visible output.
type FallbackEntry struct {
	ProviderID  string
	ProviderCfg config.LLMProviderConfig
	Provider    llm.Provider
	Model       string
}

// Options configures a Harness Session.
type Options struct {
	PromptVersion string
	StreamOutput  StreamOutput
	Interactive   bool // Native workbench references and post-edit verification
	AgentName     string
	WorkspaceKey  string
	SessionID     string
	SessionDir    string // optional override for tests
	CheckpointDir string // optional override for tests
	ScratchDir    string // optional override for tests
	ConfigDir     string // directory containing config.json (used for user skills)
	HomeDir       string // optional override for tests
	Config        config.NativeAgentConfig
	MCPSecrets    map[string]config.BoundMCPSecret
	// WorkspaceMCPTrusted controls whether project-level .dodo/mcp.json and
	// .mcp.json servers may be discovered and launched. Defaults to false unless
	// explicitly granted by a trusted TUI workspace, saved trustedFolders match,
	// or explicit CLI opt-in.
	WorkspaceMCPTrusted bool
	ProviderID          string
	ProviderCfg         config.LLMProviderConfig
	Provider            llm.Provider
	Model               string
	SubagentProvider    llm.Provider
	SubagentModel       string
	CompactionProvider  llm.Provider
	CompactionModel     string
	CompactionProvCfg   config.LLMProviderConfig
	Fallbacks           []FallbackEntry
	Host                agent.HostEnv
	Registry            *tools.Registry
	InboxHandler        func(ctx context.Context, req tools.InboxRequest) (string, error)
	OnEvent             func(Event)
}

// ErrSessionBusy is returned by Prompt when another turn is already running
// on the same Session; turns must be strictly serialized per session.
var ErrSessionBusy = errors.New("harness: a prompt turn is already running for this session")

// Session owns the full stateful Agent Harness runtime for one workspace conversation.
type Session struct {
	childSlots          chan struct{}
	promptVersion       string
	interactive         bool
	streamOutput        StreamOutput
	mu                  sync.Mutex
	emitMu              sync.Mutex // serializes onEvent callbacks (tools may run in parallel)
	busy                atomic.Bool
	agentName           string
	workspaceKey        string
	sessionDir          string
	checkpointDir       string
	scratchDir          string
	reads               *tools.ReadTracker // files Read this session (Edit/Write precondition)
	bgProcs             *agent.BackgroundProcessManager
	ownsScratch         bool
	configDir           string
	homeDir             string
	cfg                 config.NativeAgentConfig
	mcpSecrets          map[string]config.BoundMCPSecret
	workspaceMCPTrusted bool
	mcpAllocRev         uint64
	mcpAppliedConfigRev uint64
	closed              bool
	sessionCtx          context.Context
	sessionCancel       context.CancelFunc
	webCalls            map[context.Context]context.CancelFunc // protected by mu
	providerID          string
	providerCfg         config.LLMProviderConfig
	provider            llm.Provider
	model               string
	modelInfo           llm.ModelInfo
	subagentProvider    llm.Provider
	subagentModel       string
	compactionProvider  llm.Provider
	compactionModel     string
	compactionProvCfg   config.LLMProviderConfig
	fallbacks           []FallbackEntry
	mode                string
	reasoningEffort     string
	host                agent.HostEnv
	registry            *tools.Registry
	store               *SessionStore
	checkpoints         *CheckpointStore
	hooks               *HookRunner
	mcpMgr              *tools.MCPManager
	skillsCatalog       *skills.Catalog
	loadedSkills        map[string]bool
	skillsReloadedAt    int
	inboxHandler        func(ctx context.Context, req tools.InboxRequest) (string, error)
	onEvent             func(Event)

	symbols            symbolLRUCache
	projectMem         ProjectMemory
	projectMemLoaded   bool
	repoMapCache       string
	repoMapAt          time.Time
	warmupMu           sync.Mutex
	warmupDone         chan struct{}
	microCompactCutoff int
	requestMetrics     RequestMetrics
	calibration        promptCalibration

	totalUsage            llm.Usage
	lastPromptTokens      int
	promptEstimated       bool
	lastCacheReadTokens   int
	explicitContextWindow bool
	turnSeq               atomic.Uint64
	activeCancel          context.CancelFunc

	// Pi-style mid-run input queues (guarded by mu).
	acceptingQueue bool
	steeringQueue  []QueuedInput
	followUpQueue  []QueuedInput

	// turnCostNano tracks total estimated spend (main model + AutoCompact +
	// subagents) for the active request so maxCostUSDPerTurn is enforced
	// uniformly across every model call.
	turnCostNano atomic.Int64
}

func (s *Session) costBudgetExceeded(maxCostUSD float64) bool {
	return maxCostUSD > 0 && float64(s.turnCostNano.Load())/1e9 >= maxCostUSD
}

func (s *Session) effectiveMaxCostUSD() float64 {
	s.mu.Lock()
	v := s.cfg.MaxCostUSDPerTurn
	s.mu.Unlock()
	return v
}

// NewSession initializes a Native Agent Harness Session with persistent JSONL
// tree storage, checkpointing, hooks, and IDE-native ACI tools.
func NewSession(opts Options) (*Session, error) {
	if opts.Host == nil {
		return nil, errors.New("harness: HostEnv is required")
	}
	if opts.AgentName == "" {
		opts.AgentName = config.NativeAgentID
	}
	wsKey := opts.WorkspaceKey
	if wsKey == "" {
		wsKey = opts.Host.WorkspaceRoot()
	}
	store, err := OpenSessionStore(opts.SessionDir, wsKey, opts.SessionID)
	if err != nil {
		return nil, err
	}
	cpStore, err := NewCheckpointStore(opts.CheckpointDir, wsKey, store.SessionID())
	if err != nil {
		return nil, err
	}
	scratch := opts.ScratchDir
	ownsScratch := false
	if scratch == "" {
		scratch = filepath.Join(scratchBaseDir(), store.SessionID())
		ownsScratch = true
	}
	reg := opts.Registry
	if reg == nil {
		reg = tools.DefaultRegistry()
	}
	mode := opts.Config.EffectiveMode()
	if opts.Host.ReadOnly() && config.IsWritableMode(mode) {
		mode = "plan"
	}
	sessCtx, sessCancel := context.WithCancel(context.Background())
	s := &Session{
		interactive:         opts.Interactive,
		promptVersion:       opts.PromptVersion,
		streamOutput:        opts.StreamOutput,
		agentName:           opts.AgentName,
		workspaceKey:        wsKey,
		sessionDir:          opts.SessionDir,
		checkpointDir:       opts.CheckpointDir,
		scratchDir:          scratch,
		reads:               tools.NewReadTracker(),
		bgProcs:             agent.NewBackgroundProcessManager(opts.Host, scratch),
		ownsScratch:         ownsScratch,
		configDir:           opts.ConfigDir,
		homeDir:             opts.HomeDir,
		cfg:                 config.CloneNativeAgentConfig(opts.Config),
		mcpSecrets:          config.CloneAgentMCPSecrets(opts.MCPSecrets),
		workspaceMCPTrusted: opts.WorkspaceMCPTrusted,
		sessionCtx:          sessCtx,
		sessionCancel:       sessCancel,
		providerID:          opts.ProviderID,
		providerCfg:         opts.ProviderCfg,
		provider:            opts.Provider,
		model:               opts.Model,
		childSlots:          make(chan struct{}, 3),
		modelInfo:           llm.ResolveModelInfoWithOverrides(opts.Model, opts.ProviderCfg, opts.Config.ContextWindow, opts.Config.MaxOutputTokens),
		subagentProvider:    opts.SubagentProvider,
		subagentModel:       opts.SubagentModel,
		compactionProvider:  opts.CompactionProvider,
		compactionModel:     opts.CompactionModel,
		compactionProvCfg:   opts.CompactionProvCfg,
		fallbacks:           append([]FallbackEntry(nil), opts.Fallbacks...),
		mode:                mode,
		reasoningEffort:     opts.Config.ReasoningEffort,
		host:                opts.Host,
		registry:            reg,
		store:               store,
		checkpoints:         cpStore,
		hooks:               NewHookRunner(opts.Host.WorkspaceRoot(), opts.Host.ReadOnly(), opts.Host.IsRemote(), opts.Config.Hooks),
		inboxHandler:        opts.InboxHandler,
		onEvent:             opts.OnEvent,
	}
	var hostResolver *toolpath.Resolver
	if b := opts.Host.Backend(); b != nil {
		hostResolver = b.ToolResolver()
	}
	s.hooks.SetToolResolver(hostResolver)
	s.mcpMgr = tools.NewMCPManager(reg, agent.ProviderSecretEnvNames(opts.Config), func(statuses []tools.MCPServerStatus) {
		s.emit(Event{Kind: EventMCPStatusChanged, MCPServers: statuses})
	})
	s.mcpMgr.SetDeferredLoadingMode(opts.Config.EffectiveMCPDeferredLoading())
	s.mcpMgr.SetToolResolver(hostResolver)
	s.configureOptionalBuiltins(opts)
	s.restoreFromStore()
	return s, nil
}

// configureOptionalBuiltins hides optional built-in tools (load_skill,
// mcp_tool_search, and standalone Inbox) from req.Tools when unused in this
// session to avoid upfront schema bloat. They remain callable and are
// automatically promoted via ActivateDeferred if skills or MCP servers appear.
func (s *Session) configureOptionalBuiltins(opts Options) {
	if s.registry == nil {
		return
	}
	if !opts.Host.IsRemote() {
		switch opts.Host.TargetOS() {
		case "windows":
			tools.RegisterWindowsTools(s.registry)
		case "linux":
			tools.RegisterLinuxTools(s.registry)
		}
	}
	s.registry.DeferIfPresent("load_skill")
	s.registry.DeferIfPresent("mcp_tool_search")
	if len(opts.Config.MCPServers) > 0 || (opts.WorkspaceMCPTrusted && hasWorkspaceMCPConfigFile(opts.Host)) {
		s.registry.ActivateDeferred("mcp_tool_search")
	}
	if opts.InboxHandler == nil && strings.TrimSpace(os.Getenv("DODO_INBOX_FILE")) == "" {
		s.registry.DeferIfPresent("Inbox")
	}
}

func hasWorkspaceMCPConfigFile(host agent.HostEnv) bool {
	if host == nil || host.IsRemote() || host.Backend() == nil {
		return false
	}
	root := host.WorkspaceRoot()
	for _, rel := range []string{".mcp.json", ".dodo/mcp.json", ".dodo/config.jsonc", ".dodo/config.json"} {
		if _, err := host.Backend().Stat(context.Background(), joinHostPath(root, rel, false)); err == nil {
			return true
		}
	}
	return false
}

// restoreFromStore replays persisted usage and last mode when resuming an existing session.
func (s *Session) restoreFromStore() {
	if s.store == nil {
		return
	}
	for _, n := range s.store.Nodes() {
		if n.Usage != nil {
			s.totalUsage.Add(*n.Usage)
		}
	}
	lineage := s.store.ActiveLineageNodes()
	if len(lineage) == 0 {
		return
	}
	var lastMode string
	for _, n := range lineage {
		switch {
		case n.Kind == NodeCompaction:
			s.lastPromptTokens, s.lastCacheReadTokens, s.promptEstimated = 0, 0, true
		case n.Usage != nil && n.Usage.TotalPromptTokens() > 0:
			s.lastPromptTokens = n.Usage.TotalPromptTokens()
			s.lastCacheReadTokens = n.Usage.CacheReadTokens
			s.promptEstimated = false
		case n.EstimatedPromptTokens > 0:
			s.lastPromptTokens, s.lastCacheReadTokens, s.promptEstimated = n.EstimatedPromptTokens, 0, true
		}
		if n.Mode != "" {
			if norm, ok := config.NormalizeAgentMode(n.Mode); ok && norm != "" {
				lastMode = norm
			}
		}
	}
	// A compaction with no subsequent reply replaces the previous prompt.
	if s.promptEstimated && s.lastPromptTokens == 0 {
		for _, msg := range s.store.ActiveMessages() {
			s.lastPromptTokens += estimateSingleMessageTokens(msg)
		}
	}
	if lastMode != "" && lastMode != "bypass" && !config.IsWritableMode(lastMode) && s.mode == "auto" {
		s.mode = lastMode
	}
	if cutoffID, cutoffOff := s.store.MicroCompactCutoffAnchor(); cutoffID != "" {
		s.microCompactCutoff = s.store.ResolveMicroCompactCutoffIndex(cutoffID, cutoffOff)
	}
	if n := s.store.CorruptLineCount(); n > 0 {
		s.emit(Event{
			Kind:       EventSystemNotice,
			SystemKind: "error",
			IsError:    true,
			Text:       fmt.Sprintf("Session log skipped %d corrupted line(s) during reload; earlier history may be incomplete.", n),
		})
	}
}

// AllocateMCPRevision allocates the next monotonic MCP config revision for this session.
// Callers submitting async MCP startup or reconcile tasks should allocate a revision on
// the submitting thread before spawning a goroutine so slower workspace discovery can
// never overwrite a newer configuration snapshot.
func (s *Session) AllocateMCPRevision() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mcpAllocRev++
	return s.mcpAllocRev
}

type combinedSessionContext struct {
	context.Context
	caller context.Context
}

func (c combinedSessionContext) Err() error {
	if c.caller != nil {
		if err := c.caller.Err(); err != nil {
			return err
		}
	}
	return c.Context.Err()
}

func (s *Session) deriveSessionContext(ctx context.Context) (context.Context, func()) {
	s.mu.Lock()
	base := s.sessionCtx
	s.mu.Unlock()
	if base == nil {
		if ctx == nil {
			return context.Background(), func() {}
		}
		return ctx, func() {}
	}
	runCtx, cancel := context.WithCancel(base)
	if ctx == nil {
		return runCtx, cancel
	}
	stopAfter := context.AfterFunc(ctx, cancel)
	if ctx.Err() != nil {
		cancel()
	}
	return combinedSessionContext{Context: runCtx, caller: ctx}, func() {
		stopAfter()
		cancel()
	}
}

// ConnectMCPServers attaches configured global MCP servers and, only when the
// workspace is explicitly trusted for project MCP execution, workspace-declared
// .dodo/mcp.json / .mcp.json servers.
func (s *Session) ConnectMCPServers(ctx context.Context) []string {
	rev := s.AllocateMCPRevision()
	notes, _ := s.ConnectMCPServersWithRevision(ctx, rev)
	return notes
}

// ConnectMCPServersWithRevision connects MCP servers using a caller-allocated monotonic
// revision. Stale revisions and closed/cancelled sessions are rejected before updating
// MCPManager state.
func (s *Session) ConnectMCPServersWithRevision(ctx context.Context, rev uint64) ([]string, bool) {
	if s.host.ReadOnly() {
		return nil, false
	}
	s.mu.Lock()
	if s.closed || (rev > 0 && rev < s.mcpAllocRev) {
		s.mu.Unlock()
		return nil, false
	}
	if rev == 0 {
		s.mcpAllocRev++
		rev = s.mcpAllocRev
	}
	globalMCP := config.CloneMCPServersMap(s.cfg.MCPServers)
	secrets := config.CloneAgentMCPSecrets(s.mcpSecrets)
	trustWS := s.workspaceMCPTrusted
	s.mu.Unlock()

	runCtx, stop := s.deriveSessionContext(ctx)
	defer stop()
	if runCtx.Err() != nil {
		return nil, false
	}
	var wsMCP []config.DiscoveredMCPServer
	if trustWS {
		wsMCP = tools.DiscoverWorkspaceMCP(runCtx, s.host.Backend(), s.host.WorkspaceRoot(), s.host.IsRemote())
	}
	s.mu.Lock()
	stale := s.closed || runCtx.Err() != nil || (rev > 0 && rev < s.mcpAllocRev)
	s.mu.Unlock()
	if stale || s.host.ReadOnly() {
		return nil, false
	}
	merged := config.MergeMCPServers(globalMCP, wsMCP)
	if len(merged) > 0 && s.registry != nil {
		s.registry.ActivateDeferred("mcp_tool_search")
	}
	return s.mcpMgr.ReconcileWithRevision(runCtx, rev, merged, secrets)
}

// ReconcileMCPServers hot-reloads MCP server connections without restarting the session.
func (s *Session) ReconcileMCPServers(ctx context.Context, cfg config.NativeAgentConfig, mcpSecrets map[string]config.BoundMCPSecret) []string {
	rev := s.AllocateMCPRevision()
	notes, _ := s.ReconcileMCPServersWithRevision(ctx, rev, cfg, mcpSecrets)
	return notes
}

// ReconcileMCPServersWithRevision hot-reloads MCP server connections using a monotonic
// revision so out-of-order background reloads or post-Close discoveries are discarded.
func (s *Session) ReconcileMCPServersWithRevision(ctx context.Context, rev uint64, cfg config.NativeAgentConfig, mcpSecrets map[string]config.BoundMCPSecret) ([]string, bool) {
	return s.reconcileMCPServersWithRevision(ctx, rev, cfg, mcpSecrets, false, false)
}

// ReconcileMCPServersWithTrust hot-reloads MCP server connections while also
// updating workspace MCP trust state and scrubbed provider secret env names.
func (s *Session) ReconcileMCPServersWithTrust(ctx context.Context, rev uint64, cfg config.NativeAgentConfig, mcpSecrets map[string]config.BoundMCPSecret, workspaceTrusted bool) ([]string, bool) {
	return s.reconcileMCPServersWithRevision(ctx, rev, cfg, mcpSecrets, true, workspaceTrusted)
}

// ReconcileMCPServersWithTrustRevision hot-reloads MCP server connections and updates
// workspace MCP trust atomically under the same monotonic revision gate so out-of-order
// reloads can never resurrect a revoked workspace trust decision.
func (s *Session) ReconcileMCPServersWithTrustRevision(ctx context.Context, rev uint64, cfg config.NativeAgentConfig, mcpSecrets map[string]config.BoundMCPSecret, workspaceTrusted bool) ([]string, bool) {
	return s.reconcileMCPServersWithRevision(ctx, rev, cfg, mcpSecrets, true, workspaceTrusted)
}

func (s *Session) reconcileMCPServersWithRevision(ctx context.Context, rev uint64, cfg config.NativeAgentConfig, mcpSecrets map[string]config.BoundMCPSecret, setTrust bool, workspaceTrusted bool) ([]string, bool) {
	clonedMCP := config.CloneMCPServersMap(cfg.MCPServers)
	clonedSecrets := config.CloneAgentMCPSecrets(mcpSecrets)
	s.mu.Lock()
	if s.closed || (rev > 0 && rev < s.mcpAllocRev) {
		s.mu.Unlock()
		return nil, false
	}
	if rev == 0 {
		s.mcpAllocRev++
		rev = s.mcpAllocRev
	}
	if rev >= s.mcpAppliedConfigRev {
		s.mcpAppliedConfigRev = rev
		s.cfg.MCPServers = clonedMCP
		s.mcpSecrets = clonedSecrets
		if setTrust {
			s.workspaceMCPTrusted = workspaceTrusted
		}
	}
	trustWS := s.workspaceMCPTrusted
	s.mu.Unlock()

	if s.mcpMgr != nil {
		s.mcpMgr.SetSecretEnvNames(agent.ProviderSecretEnvNames(cfg))
	}

	runCtx, stop := s.deriveSessionContext(ctx)
	defer stop()
	if runCtx.Err() != nil {
		return nil, false
	}
	if s.host.ReadOnly() {
		return s.mcpMgr.ReconcileWithRevision(runCtx, rev, nil, nil)
	}
	var wsMCP []config.DiscoveredMCPServer
	if trustWS {
		wsMCP = tools.DiscoverWorkspaceMCP(runCtx, s.host.Backend(), s.host.WorkspaceRoot(), s.host.IsRemote())
	}
	s.mu.Lock()
	stale := s.closed || runCtx.Err() != nil || (rev > 0 && rev < s.mcpAllocRev)
	s.mu.Unlock()
	if stale {
		return nil, false
	}
	if s.host.ReadOnly() {
		return s.mcpMgr.ReconcileWithRevision(runCtx, rev, nil, nil)
	}
	merged := config.MergeMCPServers(clonedMCP, wsMCP)
	if len(merged) > 0 && s.registry != nil {
		s.registry.ActivateDeferred("mcp_tool_search")
	}
	return s.mcpMgr.ReconcileWithRevision(runCtx, rev, merged, clonedSecrets)
}

// SetMCPHTTPTransport overrides the HTTP transport used by managed HTTP MCP servers (primarily for tests).
func (s *Session) SetMCPHTTPTransport(rt http.RoundTripper) {
	if s.mcpMgr != nil {
		s.mcpMgr.SetHTTPTransport(rt)
	}
}

// ReconnectMCPServer reconnects one managed MCP server by ID.
func (s *Session) ReconnectMCPServer(ctx context.Context, serverID string) (string, error) {
	if s.host.ReadOnly() {
		return "", errors.New("workspace is read-only")
	}
	return s.mcpMgr.ReconnectOne(ctx, serverID)
}

// DisconnectMCPServer disconnects one managed MCP server by ID.
func (s *Session) DisconnectMCPServer(serverID string) {
	s.mcpMgr.DisconnectOne(serverID)
}

// MCPStatus returns live status snapshots for all configured MCP servers.
func (s *Session) MCPStatus() []tools.MCPServerStatus {
	if s.mcpMgr == nil {
		return nil
	}
	return s.mcpMgr.Snapshot()
}

// MCPResources returns all resources exposed by connected MCP servers.
func (s *Session) MCPResources() []tools.MCPResourceDescriptor {
	if s.mcpMgr == nil {
		return nil
	}
	return s.mcpMgr.AllResources()
}

// MCPPrompts returns all prompt templates exposed by connected MCP servers.
func (s *Session) MCPPrompts() []tools.MCPPromptDescriptor {
	if s.mcpMgr == nil {
		return nil
	}
	return s.mcpMgr.AllPrompts()
}

// ReadMCPResource reads a resource URI from a connected MCP server.
func (s *Session) ReadMCPResource(ctx context.Context, serverID, uri string) (string, string, error) {
	if s.mcpMgr == nil {
		return "", "", tools.ErrMCPNotConnected
	}
	return s.mcpMgr.ReadResource(ctx, serverID, uri)
}

// GetMCPPrompt retrieves an expanded prompt from a connected MCP server.
func (s *Session) GetMCPPrompt(ctx context.Context, serverID, name string, args map[string]string) (string, error) {
	if s.mcpMgr == nil {
		return "", tools.ErrMCPNotConnected
	}
	return s.mcpMgr.GetPrompt(ctx, serverID, name, args)
}

// Skills returns discovered skills for this session, lazily scanning on first access.
func (s *Session) Skills(ctx context.Context) []skills.Skill {
	return s.ensureSkillsCatalog(ctx).All()
}

// ReloadSkills rescans all skill directories and refreshes cached project memory.
func (s *Session) ReloadSkills(ctx context.Context, skillsCfg config.NativeSkillsConfig) []skills.Skill {
	s.mu.Lock()
	s.cfg.Skills = skillsCfg
	s.skillsCatalog = nil
	s.projectMemLoaded = false
	s.loadedSkills = nil
	if s.store != nil {
		s.skillsReloadedAt = len(s.store.ActiveMessages())
	} else {
		s.skillsReloadedAt = 0
	}
	s.mu.Unlock()
	return s.ensureSkillsCatalog(ctx).All()
}

func hasActiveSkillInMessages(msgs []llm.Message, startIdx int, skillID string) bool {
	if skillID == "" || len(msgs) == 0 {
		return false
	}
	if startIdx < 0 {
		startIdx = 0
	}
	marker := `<active_skill name="` + skillID + `" scope=`
	for i := len(msgs) - 1; i >= startIdx; i-- {
		for _, p := range msgs[i].Parts {
			if (p.Type == "tool_result" || p.Type == "text") && strings.Contains(p.Text, marker) && !strings.Contains(p.Text, "[pruned load_skill output:") {
				return true
			}
		}
	}
	return false
}

func (s *Session) isSkillActiveInContext(skillID string) bool {
	if skillID == "" {
		return false
	}
	s.mu.Lock()
	inMem := s.loadedSkills[skillID]
	reloadedAt := s.skillsReloadedAt
	cutoff := s.microCompactCutoff
	store := s.store
	s.mu.Unlock()

	if store != nil {
		msgs := store.ActiveMessages()
		if cutoff > 0 {
			msgs, _ = MicroCompactUpTo(msgs, cutoff)
		}
		return hasActiveSkillInMessages(msgs, reloadedAt, skillID)
	}
	return inMem
}

func (s *Session) markSkillLoaded(skillID string) {
	if skillID == "" {
		return
	}
	s.mu.Lock()
	if s.loadedSkills == nil {
		s.loadedSkills = make(map[string]bool)
	}
	s.loadedSkills[skillID] = true
	s.mu.Unlock()
}

func (s *Session) resetLoadedSkillsLocked() {
	s.loadedSkills = nil
	s.skillsReloadedAt = 0
}

func (s *Session) resolveSkillForModel(ctx context.Context, name string) (skills.Skill, error) {
	cat := s.ensureSkillsCatalog(ctx)
	sk, ok := cat.Find(name)
	if !ok {
		if dis, exists := cat.FindAny(name); exists && dis.Disabled {
			return skills.Skill{}, fmt.Errorf("skill %q is disabled in configuration", dis.ID)
		}
		return skills.Skill{}, fmt.Errorf("unknown skill %q", name)
	}
	if sk.DisableModelInvocation {
		return skills.Skill{}, fmt.Errorf("skill %q disables model invocation and must be invoked explicitly by the user (/skill %s)", sk.ID, sk.ID)
	}
	return sk, nil
}

// LoadSkillBody loads the full body of an enabled skill by ID or name for explicit
// user invocations (/skill, /<skill-name>, @skill:).
func (s *Session) LoadSkillBody(ctx context.Context, name string) (skills.LoadedSkill, error) {
	return s.loadSkillBody(ctx, name, false)
}

// LoadSkillBodyForModel loads an enabled skill for an autonomous model tool call
// (load_skill), enforcing frontmatter disable-model-invocation restrictions.
func (s *Session) LoadSkillBodyForModel(ctx context.Context, name string) (skills.LoadedSkill, error) {
	return s.loadSkillBody(ctx, name, true)
}

func (s *Session) loadSkillBody(ctx context.Context, name string, forModel bool) (skills.LoadedSkill, error) {
	cat := s.ensureSkillsCatalog(ctx)
	sk, ok := cat.Find(name)
	if !ok {
		if dis, exists := cat.FindAny(name); exists && dis.Disabled {
			return skills.LoadedSkill{}, fmt.Errorf("skill %q is disabled in configuration", dis.ID)
		}
		return skills.LoadedSkill{}, fmt.Errorf("unknown skill %q", name)
	}
	if forModel && sk.DisableModelInvocation {
		return skills.LoadedSkill{}, fmt.Errorf("skill %q disables model invocation and must be invoked explicitly by the user (/skill %s)", sk.ID, sk.ID)
	}
	return skills.LoadBody(ctx, s.host.Backend(), sk)
}

func (s *Session) skillAllowedReadRoots(ctx context.Context) []string {
	if s.host == nil || s.host.IsRemote() {
		return nil
	}
	cat := s.ensureSkillsCatalog(ctx)
	if cat == nil {
		return nil
	}
	seen := map[string]struct{}{}
	var roots []string
	for _, sk := range cat.All() {
		if sk.Disabled || strings.TrimSpace(sk.DirPath) == "" {
			continue
		}
		// Only user- and admin-configured external skill scopes may be read
		// outside WorkspaceRoot. Workspace-scoped skills remain strictly bounded
		// by PathGuard so an untrusted repo cannot escape via .dodo/skills symlinks.
		switch sk.Scope {
		case skills.ScopeUser, skills.ScopeCompatUser, skills.ScopeExtra:
		default:
			continue
		}
		dir := filepath.Clean(sk.DirPath)
		if _, dup := seen[dir]; dup {
			continue
		}
		seen[dir] = struct{}{}
		roots = append(roots, dir)
	}
	return roots
}

func (s *Session) ensureSkillsCatalog(ctx context.Context) *skills.Catalog {
	s.mu.Lock()
	if s.skillsCatalog != nil {
		cat := s.skillsCatalog
		s.mu.Unlock()
		return cat
	}
	cfg := config.CloneNativeAgentConfig(s.cfg).Skills
	cfgDir := s.configDir
	homeDir := s.homeDir
	s.mu.Unlock()

	cat := skills.Discover(ctx, skills.DiscoverOptions{
		WorkspaceRoot: s.host.WorkspaceRoot(),
		IsRemote:      s.host.IsRemote(),
		Backend:       s.host.Backend(),
		ConfigDir:     cfgDir,
		HomeDir:       homeDir,
		Config:        cfg,
	})
	if ctx.Err() != nil {
		return cat
	}
	s.mu.Lock()
	s.skillsCatalog = cat
	s.mu.Unlock()
	if s.registry != nil && cat != nil && len(cat.ModelVisible()) > 0 {
		s.registry.ActivateDeferred("load_skill")
	}
	return cat
}

func (s *Session) Close() {
	s.mu.Lock()
	s.closed = true
	s.cancelWebCallsLocked()
	cancel := s.sessionCancel
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	s.Cancel()
	if s.bgProcs != nil {
		s.bgProcs.CloseAll()
	}
	if s.mcpMgr != nil {
		s.mcpMgr.CloseAll()
	}
	if s.ownsScratch && isStrictChild(scratchBaseDir(), s.scratchDir) {
		_ = os.RemoveAll(s.scratchDir)
	}
}

func scratchBaseDir() string {
	return filepath.Join(os.TempDir(), "dodo-agent-scratch")
}

// isStrictChild reports whether child lies strictly inside base (never base itself).
func isStrictChild(base, child string) bool {
	if base == "" || child == "" {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(base), filepath.Clean(child))
	if err != nil || rel == "." || filepath.IsAbs(rel) {
		return false
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	for _, seg := range strings.Split(filepath.ToSlash(rel), "/") {
		if seg == ".." {
			return false
		}
	}
	return true
}

func (s *Session) SessionID() string { return s.Store().SessionID() }

// Busy reports whether a prompt turn is currently running.
func (s *Session) Busy() bool { return s.busy.Load() }
func (s *Session) Mode() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mode
}
func (s *Session) Model() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.model
}
func (s *Session) ProviderID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.providerID
}

func (s *Session) SetMode(mode string) error {
	m, ok := config.NormalizeAgentMode(mode)
	if !ok || m == "" {
		return fmt.Errorf("unknown mode %q (expected auto, plan, ask, or bypass)", mode)
	}
	if s.host.ReadOnly() && config.IsWritableMode(m) {
		return fmt.Errorf("cannot enter %s mode in a read-only workspace", m)
	}
	s.mu.Lock()
	prev := s.mode
	s.mode = m
	if prev == "bypass" && m != "bypass" && (s.cfg.Web.RequirePermission || s.cfg.EffectiveRequireCommandPermission()) {
		s.cancelWebCallsLocked()
	}
	s.mu.Unlock()
	s.emit(Event{Kind: EventModeChanged, Mode: m})
	return nil
}

func (s *Session) SetProviderModel(providerID string, cfg config.LLMProviderConfig, provider llm.Provider, model string) {
	s.mu.Lock()
	s.calibration = promptCalibration{}
	s.providerID = providerID
	s.providerCfg = cfg
	s.provider = provider
	s.model = model
	s.modelInfo = llm.ResolveModelInfoWithOverrides(model, cfg, s.cfg.ContextWindow, s.cfg.MaxOutputTokens)
	win := s.modelInfo.ContextWindow
	explicitWin := s.explicitContextWindow || s.cfg.ContextWindow > 0 || llm.KnownContextWindow(model, cfg, s.cfg.ContextWindow) > 0
	tot := s.totalUsage
	lastP := s.lastPromptTokens
	lastCache := s.lastCacheReadTokens
	estimatedPrompt := s.promptEstimated
	s.mu.Unlock()
	tCopy := tot
	s.emit(Event{
		Kind:                  EventUsageUpdate,
		TotalUsage:            &tCopy,
		LastPromptTokens:      lastP,
		PromptEstimated:       estimatedPrompt,
		LastCacheReadTokens:   lastCache,
		ContextWindow:         win,
		ContextWindowExplicit: explicitWin,
	})
}

// Read the current web policy at dispatch too, even for a turn started before a settings change.
func (s *Session) webConfig() config.NativeWebConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg.Web
}

func (s *Session) applyWebPolicy(sections []llm.SystemSection, specs []llm.ToolSpec) ([]llm.SystemSection, []llm.ToolSpec) {
	if s.webConfig().IsEnabled() {
		return sections, specs
	}
	sections = append(sections, llm.SystemSection{Text: "Native web access is disabled. Do not use external tools or shell commands to work around this setting. Use local sources only unless the user explicitly requests an external integration."})
	return sections, slices.DeleteFunc(specs, func(spec llm.ToolSpec) bool {
		return spec.Name == "web_search" || spec.Name == "web_fetch"
	})
}

// runtimeConfigSnapshot returns a deep-cloned, immutable snapshot of s.cfg under s.mu.
func (s *Session) runtimeConfigSnapshot() config.NativeAgentConfig {
	s.mu.Lock()
	snap := config.CloneNativeAgentConfig(s.cfg)
	s.mu.Unlock()
	return snap
}

func (s *Session) hasKnownContextWindowLocked() bool {
	return s.explicitContextWindow || s.cfg.ContextWindow > 0 || llm.KnownContextWindow(s.model, s.providerCfg, s.cfg.ContextWindow) > 0
}

// UpdateRuntimeConfig hot-applies context window, max output, AutoCompact,
// reasoning effort, hooks, skills, and security settings to a live session
// without restarting or losing prompt cache state.
func (s *Session) UpdateRuntimeConfig(naCfg config.NativeAgentConfig, provCfg config.LLMProviderConfig) {
	cloned := config.CloneNativeAgentConfig(naCfg)
	normEffort, ok := config.NormalizeReasoningEffort(cloned.ReasoningEffort)
	if !ok {
		normEffort = ""
	}
	s.mu.Lock()
	s.cfg.ContextWindow = cloned.ContextWindow
	s.cfg.MaxOutputTokens = cloned.MaxOutputTokens
	s.cfg.AutoCompact = cloned.AutoCompact
	s.cfg.BackgroundCompaction = cloned.BackgroundCompaction
	s.cfg.CompactionThreshold = cloned.CompactionThreshold
	s.cfg.AutoVerify = cloned.AutoVerify
	s.cfg.MaxStepsPerTurn = cloned.MaxStepsPerTurn
	s.cfg.MaxCostUSDPerTurn = cloned.MaxCostUSDPerTurn
	s.cfg.EnableRepoMap = cloned.EnableRepoMap
	s.cfg.SandboxCommands = cloned.SandboxCommands
	s.cfg.SensitiveFilePolicy = cloned.SensitiveFilePolicy
	// Revoke the old policy before publishing its replacement. A quick
	// off/on cycle must not allow an earlier search to resume its fallback.
	if !cloned.Web.IsEnabled() || s.cfg.Web.SearchProvider != cloned.Web.SearchProvider ||
		s.cfg.Web.RequirePermission != cloned.Web.RequirePermission ||
		s.cfg.EffectiveRequireCommandPermission() != cloned.EffectiveRequireCommandPermission() {
		s.cancelWebCallsLocked()
	}
	s.cfg.RequireCommandPermission = cloned.RequireCommandPermission
	s.cfg.Web = cloned.Web
	s.cfg.PermissionTimeoutSec = cloned.PermissionTimeoutSec
	s.cfg.PromptCacheTTL = cloned.PromptCacheTTL
	s.cfg.MCPDeferredLoading = cloned.MCPDeferredLoading
	mcpMgr := s.mcpMgr
	mcpDeferredMode := cloned.EffectiveMCPDeferredLoading()
	s.cfg.CompactionProvider = cloned.CompactionProvider
	s.cfg.CompactionModel = cloned.CompactionModel
	s.cfg.FallbackModels = cloned.FallbackModels
	s.cfg.ReasoningEffort = normEffort
	s.cfg.Hooks = cloned.Hooks
	s.cfg.Skills = cloned.Skills
	s.cfg.UI = cloned.UI
	effortChanged := s.reasoningEffort != normEffort
	s.reasoningEffort = normEffort
	var hostResolver *toolpath.Resolver
	if b := s.host.Backend(); b != nil {
		hostResolver = b.ToolResolver()
	}
	s.hooks = NewHookRunner(s.host.WorkspaceRoot(), s.host.ReadOnly(), s.host.IsRemote(), cloned.Hooks).SetToolResolver(hostResolver)
	s.skillsCatalog = nil // reload lazily on next Skills() / prompt
	s.projectMemLoaded = false
	if s.mcpMgr != nil {
		s.mcpMgr.SetSecretEnvNames(agent.ProviderSecretEnvNames(cloned))
	}
	s.providerCfg = provCfg
	if up, ok := s.provider.(llm.ConfigUpdatable); ok {
		up.UpdateConfig(provCfg)
	}
	s.modelInfo = llm.ResolveModelInfoWithOverrides(s.model, provCfg, s.cfg.ContextWindow, s.cfg.MaxOutputTokens)
	win := s.modelInfo.ContextWindow
	explicitWin := s.hasKnownContextWindowLocked()
	tot := s.totalUsage
	lastP := s.lastPromptTokens
	lastCache := s.lastCacheReadTokens
	estimatedPrompt := s.promptEstimated
	s.mu.Unlock()
	if mcpMgr != nil {
		mcpMgr.SetDeferredLoadingMode(mcpDeferredMode)
	}
	if effortChanged {
		s.emit(Event{Kind: EventEffortChanged, Effort: normEffort})
	}
	tCopy := tot
	s.emit(Event{
		Kind:                  EventUsageUpdate,
		TotalUsage:            &tCopy,
		LastPromptTokens:      lastP,
		PromptEstimated:       estimatedPrompt,
		LastCacheReadTokens:   lastCache,
		ContextWindow:         win,
		ContextWindowExplicit: explicitWin,
	})
}

func (s *Session) currentHooks() *HookRunner {
	s.mu.Lock()
	h := s.hooks
	s.mu.Unlock()
	return h
}

// SetSubagentProviderModel updates the subagent provider/model override on a live session.
func (s *Session) SetSubagentProviderModel(provider llm.Provider, model string) {
	s.mu.Lock()
	s.subagentProvider = provider
	s.subagentModel = strings.TrimSpace(model)
	s.mu.Unlock()
}

// SetCompactionProviderModel updates the compaction summary provider/model at runtime.
func (s *Session) SetCompactionProviderModel(provider llm.Provider, provCfg config.LLMProviderConfig, model string) {
	s.mu.Lock()
	s.compactionProvider = provider
	s.compactionProvCfg = provCfg
	s.compactionModel = strings.TrimSpace(model)
	s.mu.Unlock()
}

// SetFallbacks updates the ordered provider/model failover chain at runtime.
func (s *Session) SetFallbacks(entries []FallbackEntry) {
	s.mu.Lock()
	s.fallbacks = append([]FallbackEntry(nil), entries...)
	s.mu.Unlock()
}

// SetContextWindow overrides the active session's context window and max output
// tokens immediately without rebuilding the session.
func (s *Session) SetContextWindow(contextWindow, maxOutput int) {
	s.mu.Lock()
	if contextWindow > 0 {
		s.cfg.ContextWindow = contextWindow
		s.modelInfo.ContextWindow = contextWindow
		s.explicitContextWindow = true
	}
	if maxOutput > 0 {
		s.cfg.MaxOutputTokens = maxOutput
		s.modelInfo.MaxOutputTokens = maxOutput
	}
	win := s.modelInfo.ContextWindow
	explicitWin := s.explicitContextWindow || s.cfg.ContextWindow > 0 || llm.KnownContextWindow(s.model, s.providerCfg, s.cfg.ContextWindow) > 0
	tot := s.totalUsage
	lastP := s.lastPromptTokens
	lastCache := s.lastCacheReadTokens
	estimatedPrompt := s.promptEstimated
	s.mu.Unlock()
	tCopy := tot
	s.emit(Event{
		Kind:                  EventUsageUpdate,
		TotalUsage:            &tCopy,
		LastPromptTokens:      lastP,
		PromptEstimated:       estimatedPrompt,
		LastCacheReadTokens:   lastCache,
		ContextWindow:         win,
		ContextWindowExplicit: explicitWin,
	})
}

func (s *Session) SetAutoVerify(policy string) bool {
	norm, ok := config.NormalizeAutoVerify(policy)
	if !ok || norm == "" {
		return false
	}
	s.mu.Lock()
	s.cfg.AutoVerify = norm
	s.mu.Unlock()
	return true
}

func (s *Session) SetReasoningEffort(effort string) {
	norm, ok := config.NormalizeReasoningEffort(effort)
	if !ok {
		return
	}
	s.mu.Lock()
	s.reasoningEffort = norm
	s.cfg.ReasoningEffort = norm
	s.mu.Unlock()
	s.emit(Event{Kind: EventEffortChanged, Effort: norm})
}

func (s *Session) ReasoningEffort() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reasoningEffort
}

func (s *Session) Telemetry() (total llm.Usage, lastPrompt int, ctxWindow int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.totalUsage, s.lastPromptTokens, s.modelInfo.ContextWindow
}

// PromptTelemetry reports only known capacity, never the fallback budget
// used internally for compaction of uncatalogued models.
func (s *Session) PromptTelemetry() (prompt, cached, window int, estimated bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.hasKnownContextWindowLocked() {
		window = s.modelInfo.ContextWindow
	}
	return s.lastPromptTokens, s.lastCacheReadTokens, window, s.promptEstimated
}

// LastCacheReadTokens returns the cache-read tokens of the most recent main-session prompt.
func (s *Session) LastCacheReadTokens() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastCacheReadTokens
}

func (s *Session) Checkpoints() []Checkpoint {
	return s.cps().List()
}

// Store returns the active session store (swapped by /fork), safe for concurrent use.
func (s *Session) Store() *SessionStore {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.store
}

func (s *Session) cps() *CheckpointStore {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.checkpoints
}

func (s *Session) Cancel() {
	s.mu.Lock()
	cancel := s.activeCancel
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// AvailableModes returns the ACP-compatible primary mode list for UI mode switchers.
func AvailableModes(current string) *acp.SessionModeState {
	if norm, ok := config.NormalizeAgentMode(current); ok && norm != "" {
		current = norm
	}
	return &acp.SessionModeState{
		CurrentModeID: current,
		AvailableModes: []acp.SessionMode{
			{ID: "auto", Name: "Auto", Description: "Run routine commands automatically and review risky actions"},
			{ID: "plan", Name: "Plan", Description: "Read-only research & structured implementation plan"},
			{ID: "ask", Name: "Ask", Description: "Strictly read-only Q&A using path-guarded read, search, Outline & Git tools"},
			{ID: "bypass", Name: "Bypass", Description: "Run commands and edit files anywhere without approval"},
		},
	}
}

// AvailableCommands advertises built-in harness slash commands for the composer picker.
func AvailableCommands() []acp.AvailableCommand {
	return []acp.AvailableCommand{
		{Name: "auto", Description: "Switch to Auto editing mode"},
		{Name: "plan", Description: "Switch to read-only Plan mode"},
		{Name: "bypass", Description: "Bypass approvals for commands and files, including external paths"},
		{Name: "ask", Description: "Switch to read-only Ask mode"},
		{Name: "effort", Description: "Set reasoning effort: /effort [off|low|medium|high|max]"},
		{Name: "verify", Description: "Set post-edit verification policy: /verify [off|on_failure|always]"},
		{Name: "compact", Description: "Compact conversation context: /compact [focus]"},
		{Name: "context", Description: "Show or set context window size: /context [e.g. 200k, 1m]"},
		{Name: "checkpoint", Description: "List workspace checkpoints captured this session"},
		{Name: "rewind", Description: "Rewind files & conversation to the latest (or specified) checkpoint"},
		{Name: "fork", Description: "Fork conversation into a new session branch from current state"},
		{Name: "cost", Description: "Show token usage, KV cache hit rate, and estimated cost"},
		{Name: "skills", Description: "List discovered workspace and user skills"},
		{Name: "skill", Description: "Invoke an enabled skill: /skill <name> [instructions]"},
		{Name: "mcp", Description: "Show MCP servers, connected tools, resources, and prompts"},
		{Name: "memory", Description: "Show or reload loaded project instructions (DODO.md/AGENTS.md)"},
		{Name: "init", Description: "Generate a project AGENTS.md guide from the current codebase"},
	}
}

// Prompt executes one user turn (including slash commands, multi-step tool loop,
// automatic LSP verification, compaction, checkpoints, guardrails, and hooks).
func (s *Session) Prompt(parent context.Context, userPrompt string, extraContext []string, focusPaths []string) (stopReason string, turnErr error) {
	return s.PromptWithImages(parent, userPrompt, extraContext, focusPaths, nil)
}

func (s *Session) PromptWithImages(parent context.Context, userPrompt string, extraContext []string, focusPaths []string, images []llm.ContentPart) (stopReason string, turnErr error) {
	if !s.busy.CompareAndSwap(false, true) {
		return "error", ErrSessionBusy
	}
	defer s.busy.Store(false)
	ctx, cancel := context.WithCancel(parent)
	s.mu.Lock()
	s.activeCancel = cancel
	s.mu.Unlock()
	defer func() {
		cancel()
		s.mu.Lock()
		s.activeCancel = nil
		s.mu.Unlock()
	}()

	trimmed := strings.TrimSpace(userPrompt)
	if pending := s.cps().PendingRewind(); pending != "" {
		fields := strings.Fields(trimmed)
		if len(fields) < 2 || !strings.EqualFold(fields[0], "/rewind") {
			return "error", fmt.Errorf("finish the interrupted rewind with /rewind %s", pending)
		}
	}
	if strings.HasPrefix(trimmed, "/") {
		handled, rewritePrompt, stopReason, err := s.handleSlashCommand(ctx, trimmed)
		if handled {
			return stopReason, err
		}
		if rewritePrompt != "" {
			userPrompt = rewritePrompt
		}
	}

	s.mu.Lock()
	provider := s.provider
	model := s.model
	mode := s.mode
	effort := s.reasoningEffort
	modelInfo := s.modelInfo
	providerID := s.providerID
	s.mu.Unlock()

	if provider == nil || strings.TrimSpace(model) == "" {
		return "error", errors.New("no LLM provider or model configured; open Configure dodo to set a provider and API key")
	}

	// /fork (handled above) may have swapped the store; pin it for this turn.
	store := s.Store()
	checkpoints := s.cps()

	turnID := fmt.Sprintf("turn-%d", s.turnSeq.Add(1))
	beforeNodeID := store.LeafID()
	checkpoints.BeginTurn(turnID, summarizeLabel(userPrompt), beforeNodeID)
	checks := verification{remote: s.host.IsRemote()}
	var background *pendingSummary

	var editedAnyFile bool
	defer func() {
		background.stop()
		checks.finish(s, turnID, s.runtimeConfigSnapshot().EffectiveAutoVerify())
		if cp, err := checkpoints.CommitTurn(); err != nil {
			s.emit(Event{Kind: EventSystemNotice, TurnID: turnID, IsError: true, Text: "Failed to save checkpoint: " + err.Error()})
		} else if cp != nil {
			if _, err := store.Append(SessionNode{Kind: NodeCheckpoint, CheckpointID: cp.ID, Label: cp.Label}); err != nil {
				s.emit(Event{Kind: EventSystemNotice, TurnID: turnID, IsError: true, Text: "Failed to record checkpoint in session: " + err.Error()})
			}
			s.emit(Event{Kind: EventCheckpointCreated, TurnID: turnID, CheckpointID: cp.ID,
				Text: fmt.Sprintf("Checkpoint %s saved (%d file(s))", cp.ID, len(cp.Files))})
		}
		if turnErr == nil && ctx.Err() == nil {
			if dec := s.currentHooks().RunEvent(ctx, "Stop", "", map[string]any{"turnId": turnID, "stopReason": stopReason, "edited": editedAnyFile}); dec.Feedback != "" {
				s.emit(Event{Kind: EventSystemNotice, TurnID: turnID, Text: dec.Feedback})
			}
		}
		done := Event{Kind: EventTurnDone, TurnID: turnID, StopReason: stopReason}
		if turnErr != nil {
			done.IsError = true
			done.Text = turnErr.Error()
		}
		s.emit(done)
	}()
	s.emit(Event{Kind: EventTurnStart, TurnID: turnID, Mode: mode})

	var stop permissionStop
	refuse := func(msgID string) (string, error) {
		reason := stop.reason.Load()
		reply := "I stopped after a permission denial. " + *reason
		if len(checks.files) > 0 {
			reply += "\nFiles changed so far: " + strings.Join(checks.files, ", ")
		}
		reply += "\nShould I skip this operation, or do you have another permitted approach in mind?"
		msg := llm.Message{Role: llm.RoleAssistant, Parts: []llm.ContentPart{{Type: "text", Text: reply}}}
		if _, err := store.Append(SessionNode{Kind: NodeMessage, Mode: s.Mode(), Message: &msg}); err != nil {
			return "error", err
		}
		s.emit(Event{Kind: EventTextDelta, TurnID: turnID, MessageID: msgID + "-denial", Text: reply})
		return acp.StopReasonRefusal, nil
	}

	if s.interactive {
		extraContext = append(extraContext, s.referenceContext(ctx, focusPaths, &stop)...)
		if ctx.Err() != nil {
			return acp.StopReasonCancelled, nil
		}
	}

	if stop.reason.Load() != nil {
		msg := llm.Message{Role: llm.RoleUser, Parts: []llm.ContentPart{{Type: "text", Text: userPrompt}}}
		if _, err := store.Append(SessionNode{Kind: NodeMessage, Mode: mode, Message: &msg, Task: &TaskState{Goal: trimmed}}); err != nil {
			return "error", err
		}
		return refuse(turnID)
	}

	// Wait for any in-flight background warmup so we reuse its cached memory
	// and repo map instead of duplicating ListFiles / git / file scans.
	s.waitWarmup(ctx)
	if ctx.Err() != nil {
		return acp.StopReasonCancelled, nil
	}

	// Parallelize turn-startup context discovery (project memory/skills +
	// single shared ListFiles -> concurrent RepoMap & RelatedFiles) so cold
	// turns avoid redundant directory walks and sequential I/O.
	cfgSnap := s.runtimeConfigSnapshot()
	enableRepoMap := cfgSnap.EffectiveEnableRepoMap()
	needRelated := s.promptVersion != "v1" && !strings.HasPrefix(trimmed, "/") && enableRepoMap && !s.host.IsRemote() && shouldRunRelatedFiles(userPrompt, focusPaths)
	needRepoMapBuild := enableRepoMap && s.cachedRepoMap() == ""

	var (
		pm          ProjectMemory
		sharedFiles []string
		relatedText string
		repoMap     string
	)
	if enableRepoMap && !needRepoMapBuild {
		repoMap = s.cachedRepoMap()
	}

	var prepWG sync.WaitGroup
	prepWG.Add(1)
	go func() {
		defer prepWG.Done()
		pm = s.ensureProjectMemory(ctx)
	}()
	if needRelated || needRepoMapBuild {
		prepWG.Add(1)
		go func() {
			defer prepWG.Done()
			if ws := s.host.Backend(); ws != nil {
				if listed, lerr := ws.ListFiles(ctx, s.host.WorkspaceRoot()); lerr == nil {
					sharedFiles = listed
				}
			}
		}()
	}
	prepWG.Wait()
	if ctx.Err() != nil {
		return acp.StopReasonCancelled, nil
	}
	if needRelated || needRepoMapBuild {
		var scanWG sync.WaitGroup
		if needRelated {
			scanWG.Add(1)
			go func() {
				defer scanWG.Done()
				relatedText = s.relatedFilesWithFiles(ctx, userPrompt, focusPaths, sharedFiles)
			}()
		}
		if needRepoMapBuild {
			scanWG.Add(1)
			go func() {
				defer scanWG.Done()
				repoMap = s.ensureRepoMapWithFiles(ctx, sharedFiles)
			}()
		}
		scanWG.Wait()
	}
	if ctx.Err() != nil {
		return acp.StopReasonCancelled, nil
	}

	// Assemble user message (context blocks + prompt text).
	var userParts []llm.ContentPart
	if s.promptVersion != "v1" && !strings.HasPrefix(trimmed, "/") {
		if guide := taskGuide(mode, userPrompt); guide != "" {
			userParts = append(userParts, llm.ContentPart{Type: "text", Text: guide})
		}
		if relatedText != "" {
			userParts = append(userParts, llm.ContentPart{Type: "text", Text: relatedText})
		}
	}
	for _, cb := range extraContext {
		if strings.TrimSpace(cb) != "" {
			userParts = append(userParts, llm.ContentPart{Type: "text", Text: cb})
		}
	}
	// Place attached images BEFORE the user's prompt text so userPrompt remains
	// the final text part even after disk sanitization replaces images with
	// "[Attached image (...) omitted from session log]" placeholders.
	for _, img := range images {
		if img.Type == "image" && img.Data != "" {
			userParts = append(userParts, img)
		}
	}
	userParts = append(userParts, llm.ContentPart{Type: "text", Text: userPrompt})
	userMsg := llm.Message{Role: llm.RoleUser, Parts: userParts}
	if _, err := store.Append(SessionNode{
		Kind:     NodeMessage,
		Mode:     mode,
		Provider: providerID,
		Model:    model,
		Message:  &userMsg,
		Task:     &TaskState{Goal: trimmed},
	}); err != nil {
		return "error", fmt.Errorf("persist user message: %w", err)
	}

	doom := &DoomLoopDetector{}
	var (
		overflowRetries        int
		streamRetries          int
		emptyRetries           int
		stage2Compactions      int
		compactionNudged       bool
		omitRepoMapForOverflow bool
		llmCalls               int
		nextAttempt            modelRetry
		lastCompactedLeaf      string
	)
	stopReason = acp.StopReasonEndTurn

	// injectQueued persists queued steering / follow-up input as a user message
	// and resets loop guardrails so the agent starts fresh in the new direction.
	// If persisting fails, the batch is put back at the front of its queue so the
	// accepted input (text and context) stays recoverable via ClearQueues.
	injectQueued := func(kind string, msgs []QueuedInput) error {
		enriched := make([]QueuedInput, len(msgs))
		copy(enriched, msgs)
		if s.interactive {
			for i := range enriched {
				refs := s.referenceContext(ctx, enriched[i].Labels, &stop)
				if stop.reason.Load() != nil {
					s.requeueFront(kind, msgs)
					return nil
				}
				if len(refs) > 0 {
					merged := make([]string, 0, len(enriched[i].ExtraContext)+len(refs))
					merged = append(merged, enriched[i].ExtraContext...)
					merged = append(merged, refs...)
					enriched[i].ExtraContext = merged
				}
			}
		}
		if err := ctx.Err(); err != nil {
			s.requeueFront(kind, msgs)
			return err
		}
		m := queuedUserMessage(enriched)
		var instructions []string
		for _, in := range msgs {
			instructions = append(instructions, in.Text)
		}
		task := &TaskState{Steering: strings.Join(instructions, "\n")}
		if kind == queueKindFollowUp {
			task.Goal, task.Steering = task.Steering, ""
		}
		if _, err := store.Append(SessionNode{Kind: NodeMessage, Mode: mode, Provider: providerID, Model: model, Message: &m, Task: task}); err != nil {
			s.requeueFront(kind, msgs)
			return fmt.Errorf("persist %s message: %w", kind, err)
		}
		for _, in := range msgs {
			s.emit(Event{Kind: EventUserMessageInjected, TurnID: turnID, SystemKind: kind, Text: in.Text, Labels: in.Labels})
		}
		doom.Reset()
		return nil
	}

	// Like Pi's agent loop there is no implicit step ceiling: the turn runs until
	// the model stops calling tools, the user cancels or steers, a semantic loop
	// guardrail fires, or an optional maxStepsPerTurn / maxCostUSDPerTurn budget
	// is reached. Mid-run user input is accepted via Steer / FollowUp.
	s.openQueue()
	defer s.closeQueue()
	s.turnCostNano.Store(0)
	fallbackIdx := 0
	var activeFallback *FallbackEntry
	triedFallbacks := map[string]bool{providerID + "\x00" + model: true}

turnLoop:
	for step := 1; ; step++ {
		if err := ctx.Err(); err != nil {
			stopReason = acp.StopReasonCancelled
			break
		}

		s.mu.Lock()
		mode = s.mode
		effort = s.reasoningEffort
		modelInfo = s.modelInfo
		providerCfg := s.providerCfg
		fallbacks := append([]FallbackEntry(nil), s.fallbacks...)
		cfgSnap = config.CloneNativeAgentConfig(s.cfg)
		pinnedCutoff := s.microCompactCutoff
		calibration := s.calibration
		s.mu.Unlock()
		stepProvider := provider
		stepProviderID := providerID
		stepModel := model
		stepProviderCfg := providerCfg
		stepModelInfo := modelInfo
		if activeFallback != nil && activeFallback.Provider != nil {
			stepProvider = activeFallback.Provider
			stepProviderID = activeFallback.ProviderID
			stepModel = activeFallback.Model
			stepProviderCfg = activeFallback.ProviderCfg
			stepModelInfo = llm.ResolveModelInfoWithOverrides(stepModel, stepProviderCfg, 0, 0)
		}

		autoCompactOn := cfgSnap.EffectiveAutoCompact()
		compactRatio := cfgSnap.EffectiveCompactionThreshold()
		maxSteps := cfgSnap.EffectiveMaxSteps() // 0 = unlimited; hot-reloadable

		// Single budget gate before EVERY model request (normal continuation,
		// steering, verification nudges, retries). Undelivered steering stays
		// queued so the UI can restore it as a draft.
		if s.costBudgetExceeded(cfgSnap.MaxCostUSDPerTurn) {
			s.emit(Event{Kind: EventSystemNotice, Text: fmt.Sprintf("Turn paused: reached maxCostUSDPerTurn budget ($%.2f).", cfgSnap.MaxCostUSDPerTurn)})
			stopReason = acp.StopReasonMaxTurnRequests
			break
		}
		if maxSteps > 0 && step > maxSteps {
			s.emit(Event{Kind: EventSystemNotice, Text: fmt.Sprintf("Reached maxStepsPerTurn limit (%d). Send a follow-up prompt to continue.", maxSteps)})
			stopReason = acp.StopReasonMaxTurnRequests
			break
		}

		// Deliver every steering message queued so far right before assembling
		// the request, so a message sent during a previous injection is not
		// delayed by a round. This point always follows a complete user / tool
		// result message, so appending a user message keeps the transcript valid.
		// Repeat until empty: input can arrive while a batch is being injected.
		for steer := s.drainSteering(); len(steer) > 0; steer = s.drainSteering() {
			if err := injectQueued(queueKindSteering, steer); err != nil {
				if ctx.Err() != nil {
					stopReason = acp.StopReasonCancelled
					break turnLoop
				}
				return "error", err
			}
			if stop.reason.Load() != nil {
				return refuse(turnID)
			}
		}

		if cfgSnap.EffectiveEnableRepoMap() && repoMap == "" && !omitRepoMapForOverflow {
			repoMap = s.ensureRepoMap(ctx)
		}

		sysSections := BuildSystemSectionsWithVerify(mode, s.runtimeConfigSnapshot().EffectiveAutoVerify(), s.host, pm, repoMap)
		if s.mcpMgr != nil {
			s.mcpMgr.LockToolPrefix()
		}
		var toolSpecs []llm.ToolSpec
		if stepModelInfo.SupportsTools {
			sysSections, toolSpecs = s.applyWebPolicy(sysSections, s.registry.StableSpecs(true))
		}
		if background != nil && (!cfgSnap.BackgroundCompaction || cfgSnap.MaxCostUSDPerTurn > 0 || !autoCompactOn) {
			background.stop()
			background = nil
		}
		history := store.ActiveMessages()
		effBudget, effMaxOut := effectiveBudgets(stepModelInfo)
		req := llm.StreamRequest{
			Model:           stepModel,
			SystemSections:  sysSections,
			Tools:           toolSpecs,
			MaxOutputTokens: effMaxOut,
			ReasoningEffort: effort,
			SessionAffinity: store.SessionID(),
			CacheTTL:        cfgSnap.EffectivePromptCacheTTL(stepProviderCfg),
		}
		req.Messages, _ = MicroCompactUpTo(history, pinnedCutoff)

		threshold := int(float64(effBudget) * compactRatio)
		var estimated int
		summaryTried := false
		for {
			estimated = llm.EstimateMessagesTokens(req)
			if autoCompactOn && threshold > 0 && calibration.estimate(req, estimated) > threshold && len(history) >= 4 {
				candidateCutoff := len(history) - microCompactKeepTail
				// If the recent window alone exceeds half the threshold, protect
				// the last two exchanges and try trimming older outputs first.
				if len(history) > microCompactKeepTail {
					tailTokens := 0
					for i := len(history) - 1; i >= candidateCutoff; i-- {
						tailTokens += estimateSingleMessageTokens(history[i])
						if tailTokens > threshold/2 {
							candidateCutoff = min(i+1, len(history)-4)
							break
						}
					}
				}
				prunedEnough := false
				if candidateCutoff > pinnedCutoff {
					estimated, prunedEnough = s.pruneRequest(turnID, &req, candidateCutoff, estimated, threshold)
					if prunedEnough {
						pinnedCutoff = candidateCutoff
						calibration = promptCalibration{}
						doom.NoteContextChanged()
					}
				}

				// Keep at most one proactive summary call per model step, even
				// if the user adds more input while that summary is streaming.
				if !prunedEnough && !summaryTried && store.LeafID() != lastCompactedLeaf {
					summaryTried = true
					prefixCtx := &compactionPrefixContext{
						SystemSections:     req.SystemSections,
						Tools:              req.Tools,
						SessionAffinity:    req.SessionAffinity,
						CacheTTL:           req.CacheTTL,
						MicroCompactCutoff: pinnedCutoff,
					}
					_, err := s.compactPreparedWithContext(ctx, "", true, false, background, stepProvider, stepModel, stepModelInfo, prefixCtx)
					background = nil
					if errors.Is(err, context.Canceled) || ctx.Err() != nil {
						stopReason = acp.StopReasonCancelled
						break turnLoop
					}
					if err == nil {
						stage2Compactions++
						lastCompactedLeaf = store.LeafID()
						calibration = promptCalibration{}
						doom.NoteContextChanged()
						pinnedCutoff = 0
						// Keep SystemSections / repoMap pinned so static prefix KV cache survives compaction.
						history = store.ActiveMessages()
						req.Messages = history
						estimated = llm.EstimateMessagesTokens(req)
					}
				}
			}

			// A summary call can consume the remaining budget. Check before
			// accepting more steering into the model-facing history.
			if maxCost := s.effectiveMaxCostUSD(); s.costBudgetExceeded(maxCost) {
				s.emit(Event{Kind: EventSystemNotice, TurnID: turnID, Text: fmt.Sprintf("Turn paused: reached maxCostUSDPerTurn budget ($%.2f).", maxCost)})
				stopReason = acp.StopReasonMaxTurnRequests
				break turnLoop
			}
			if stage2Compactions >= compactThrashHaltAt {
				s.emit(Event{Kind: EventSystemNotice, TurnID: turnID, SystemKind: "compaction", IsError: true, Text: fmt.Sprintf(
					"Turn paused: context was fully compacted %d times in this turn without converging. Review progress and send a follow-up prompt to continue.", stage2Compactions)})
				stopReason = acp.StopReasonMaxTurnRequests
				break turnLoop
			}

			historyChanged := false
			if stage2Compactions >= compactThrashNudgeAt && !compactionNudged {
				compactionNudged = true
				nudge := llm.Message{Role: llm.RoleUser, Parts: []llm.ContentPart{{Type: "text", Text: fmt.Sprintf(
					"Harness notice: the conversation context has been compacted %d times during this request. Converge now: summarize what is done, finish the remaining essential work with minimal additional reading, or ask the user to narrow the scope.", stage2Compactions)}}}
				if _, err := store.Append(SessionNode{Kind: NodeMessage, Mode: mode, Message: &nudge}); err != nil {
					return "error", fmt.Errorf("persist compaction notice: %w", err)
				}
				historyChanged = true
				s.emit(Event{Kind: EventSystemNotice, TurnID: turnID, SystemKind: "compaction", Text: "Context compacted repeatedly this turn; asked the agent to converge."})
			}

			for steer := s.drainSteering(); len(steer) > 0; steer = s.drainSteering() {
				if err := injectQueued(queueKindSteering, steer); err != nil {
					if ctx.Err() != nil {
						stopReason = acp.StopReasonCancelled
						break turnLoop
					}
					return "error", err
				}
				if stop.reason.Load() != nil {
					return refuse(turnID)
				}
				historyChanged = true
			}
			if !historyChanged {
				break
			}
			history = store.ActiveMessages()
			req.Messages, _ = MicroCompactUpTo(history, pinnedCutoff)
		}

		if ctx.Err() != nil {
			stopReason = acp.StopReasonCancelled
			break
		}
		// Estimates guide proactive compaction. The provider decides whether
		// its encoded request fits and can trigger bounded overflow recovery.

		llmCalls++
		msgID := fmt.Sprintf("%s-step-%d", turnID, llmCalls)
		var (
			textBuf         strings.Builder
			textSig         string
			orderedParts    []llm.ContentPart // complete blocks in exact stream order
			pendingCalls    []llm.ContentPart
			argErrs         []string // aligned with pendingCalls; non-empty => malformed args
			thinkingStarted time.Time
			thinkingOpen    bool
		)
		flushTextPart := func() {
			if textBuf.Len() > 0 {
				orderedParts = append(orderedParts, llm.ContentPart{Type: "text", Text: textBuf.String(), Signature: textSig})
				textBuf.Reset()
				textSig = ""
			}
		}
		closeThinking := func(redacted bool) {
			if !thinkingOpen {
				if redacted {
					s.emit(Event{Kind: EventThinkingDone, TurnID: turnID, MessageID: msgID, Redacted: true})
				}
				return
			}
			var durMs int64
			if !thinkingStarted.IsZero() {
				durMs = time.Since(thinkingStarted).Milliseconds()
			}
			thinkingStarted = time.Time{}
			thinkingOpen = false
			s.emit(Event{
				Kind:       EventThinkingDone,
				TurnID:     turnID,
				MessageID:  msgID,
				DurationMs: durMs,
				Redacted:   redacted,
			})
		}

		outputPublished := false
		if background == nil && cfgSnap.BackgroundCompaction && autoCompactOn && cfgSnap.MaxCostUSDPerTurn == 0 &&
			len(history) >= 4 && estimated >= threshold*4/5 && estimated < threshold {
			prefixCtx := &compactionPrefixContext{
				SystemSections:     req.SystemSections,
				Tools:              req.Tools,
				SessionAffinity:    req.SessionAffinity,
				CacheTTL:           req.CacheTTL,
				MicroCompactCutoff: pinnedCutoff,
			}
			background = s.prepareSummaryWithPrefix(ctx, stepProvider, stepModel, stepModelInfo, store, history, prefixCtx)
		}
		if stepModelInfo.ContextWindow > 0 && (stepModelInfo.ContextWindow >= 65536 || len(req.Messages) > 1) {
			actualEst := calibration.estimate(req, estimated)
			if actualEst+req.MaxOutputTokens > stepModelInfo.ContextWindow {
				room := stepModelInfo.ContextWindow - actualEst
				if room > 1536 {
					room -= 256
				}
				floor := min(1024, req.MaxOutputTokens)
				if room > floor {
					req.MaxOutputTokens = room
				} else {
					req.MaxOutputTokens = floor
				}
			}
		}
		s.recordModelRequest(estimated, nextAttempt)
		nextAttempt = modelInitial
		// Measure each model request separately, excluding tools and user waits.
		streamStart := time.Now()
		var estimate llm.TokenEstimate
		emitDelta := func(kind EventKind, text string) {
			estimate.Add(text)
			var rate float64
			if elapsed := time.Since(streamStart); elapsed >= 250*time.Millisecond {
				rate = float64(estimate.Tokens()) / elapsed.Seconds()
			}
			s.emit(Event{Kind: kind, TurnID: turnID, MessageID: msgID, Text: text, OutputTokensPerSecond: rate})
		}
		usage, stepStop, err := stepProvider.Stream(ctx, req, func(ev llm.StreamEvent) {
			switch ev.Kind {
			case llm.EventThinkingStart:
				if !thinkingOpen {
					thinkingOpen = true
					thinkingStarted = time.Now()
					s.emit(Event{Kind: EventThinkingStart, TurnID: turnID, MessageID: msgID})
				}
			case llm.EventTextDelta:
				if ev.Signature != "" {
					textSig = ev.Signature
				}
				if ev.Text != "" {
					if s.streamOutput != StreamResettable {
						outputPublished = true
					}
					closeThinking(false)
					textBuf.WriteString(ev.Text)
					emitDelta(EventTextDelta, ev.Text)
				}
			case llm.EventThinkingDelta:
				// Deltas are for live display only; persistence uses EventThinkingBlockDone.
				if ev.Text != "" {
					if s.streamOutput == StreamAppendTextAndThinking {
						outputPublished = true
					}
					if !thinkingOpen {
						thinkingOpen = true
						thinkingStarted = time.Now()
						s.emit(Event{Kind: EventThinkingStart, TurnID: turnID, MessageID: msgID})
					}
					emitDelta(EventThinkingDelta, ev.Text)
				}
			case llm.EventThinkingBlockDone:
				if b := thinkingBlockPart(ev); b != nil {
					flushTextPart()
					orderedParts = append(orderedParts, *b)
					closeThinking(b.Type == "redacted_thinking")
				}
			case llm.EventToolCallStart:
				closeThinking(false)
				if s.streamOutput != StreamAppendTextAndThinking {
					s.emitToolStart(turnID, msgID, ev.ToolCallID, ev.ToolName)
				}
			case llm.EventToolCallDone:
				if duplicateToolCall(pendingCalls, ev.ToolCallID) {
					return
				}
				flushTextPart()
				tu := toolUsePart(ev)
				orderedParts = append(orderedParts, tu)
				pendingCalls = append(pendingCalls, tu)
				argErrs = append(argErrs, invalidArgsReason(ev))
			}
		})

		elapsed := time.Since(streamStart)
		s.turnCostNano.Add(usage.EstimatedCostNano)
		if err != nil || len(orderedParts) == 0 && textBuf.Len() == 0 {
			s.persistAdditionalUsage("attempt", usage)
		}
		estimatedPrompt := 0
		if usage != (llm.Usage{}) || err == nil && (len(orderedParts) > 0 || textBuf.Len() > 0) {
			promptTokens := 0
			if err == nil {
				promptTokens = usage.TotalPromptTokens()
				if promptTokens > 0 {
					s.mu.Lock()
					s.calibration = newPromptCalibration(req, estimated, promptTokens)
					s.mu.Unlock()
				} else {
					// Display an estimate without adding it to billed token totals.
					promptTokens = estimated
					estimatedPrompt = estimated
				}
			}
			s.recordUsageForModel(usage, promptTokens, estimatedPrompt > 0, stepModel, stepProviderCfg, stepModelInfo, elapsed)
		}
		if err != nil {
			if errors.Is(err, context.Canceled) || ctx.Err() != nil {
				closeThinking(false)
				stopReason = acp.StopReasonCancelled
				break
			}
			if !outputPublished && errors.Is(err, llm.ErrContextOverflow) && overflowRetries < 2 && len(req.Messages) >= 2 {
				if s.costBudgetExceeded(s.effectiveMaxCostUSD()) {
					s.emit(Event{Kind: EventSystemNotice, TurnID: turnID, Text: "Turn paused: reached maxCostUSDPerTurn before overflow recovery."})
					stopReason = acp.StopReasonMaxTurnRequests
					break
				}
				overflowRetries++
				forceFull := overflowRetries >= 2
				s.emit(Event{Kind: EventStepReset, TurnID: turnID, MessageID: msgID})
				s.emit(Event{Kind: EventSystemNotice, SystemKind: "compaction", Text: "Context window exceeded; running emergency structured compaction and retrying…"})
				background.stop()
				background = nil
				leaf := store.LeafID()
				if _, cerr := s.compactPreparedWithContext(ctx, "", true, forceFull, nil, stepProvider, stepModel, stepModelInfo, nil); cerr == nil && leaf != store.LeafID() {
					stage2Compactions++
					lastCompactedLeaf = store.LeafID()
					doom.NoteContextChanged()
					repoMap = ""
					omitRepoMapForOverflow = true
					nextAttempt = modelOverflowRetry
					step--
					continue
				}
			}
			if ctx.Err() != nil {
				closeThinking(false)
				stopReason = acp.StopReasonCancelled
				break
			}
			if !outputPublished && isRetryableStreamError(err) && streamRetries < maxStreamRetries {
				// Discard this step's partial text / thinking / tool calls (nothing was
				// persisted yet) and retry the same step.
				streamRetries++
				waitDur := streamRetryDelay(err, streamRetries)
				s.emit(Event{Kind: EventStepReset, TurnID: turnID, MessageID: msgID})
				s.emit(Event{Kind: EventSystemNotice, TurnID: turnID, IsError: true, Text: fmt.Sprintf(
					"Model stream interrupted (%v); retrying in %s (%d/%d)…", err, waitDur.Round(time.Millisecond), streamRetries, maxStreamRetries)})
				if !sleepCtx(ctx, waitDur) {
					stopReason = acp.StopReasonCancelled
					break
				}
				nextAttempt = modelStreamRetry
				step--
				continue
			}
			if !outputPublished && llm.ShouldFallback(err) && fallbackIdx < len(fallbacks) {
				var nextFB *FallbackEntry
				for fallbackIdx < len(fallbacks) {
					cand := fallbacks[fallbackIdx]
					fallbackIdx++
					if cand.Provider == nil || strings.TrimSpace(cand.Model) == "" {
						continue
					}
					key := cand.ProviderID + "\x00" + cand.Model
					if triedFallbacks[key] || (cand.ProviderID == stepProviderID && cand.Model == stepModel) {
						continue
					}
					triedFallbacks[key] = true
					cp := cand
					nextFB = &cp
					break
				}
				if nextFB != nil {
					activeFallback = nextFB
					streamRetries = 0
					s.mu.Lock()
					s.calibration = promptCalibration{}
					s.mu.Unlock()
					s.emit(Event{Kind: EventStepReset, TurnID: turnID, MessageID: msgID})
					s.emit(Event{Kind: EventSystemNotice, TurnID: turnID, Text: fmt.Sprintf(
						"Provider %s/%s unavailable (%v); failing over to %s/%s…",
						stepProviderID, stepModel, err, nextFB.ProviderID, nextFB.Model)})
					nextAttempt = modelStreamRetry
					step--
					continue
				}
			}
			closeThinking(false)
			return "error", err
		}
		closeThinking(false)
		flushTextPart()
		if len(orderedParts) == 0 && len(pendingCalls) == 0 {
			if !outputPublished && emptyRetries < 1 {
				emptyRetries++
				nextAttempt = modelEmptyRetry
				s.emit(Event{Kind: EventStepReset, TurnID: turnID, MessageID: msgID})
				step--
				continue
			}
			return "error", llm.ErrEmptyResponse
		}
		streamRetries = 0
		emptyRetries = 0

		// The user may have changed mode while the response streamed.
		mode = s.Mode()
		// Persist assistant message node preserving exact stream block order.
		aParts := orderedParts
		if len(aParts) > 0 {
			aMsg := llm.Message{Role: llm.RoleAssistant, Parts: aParts}
			uCopy := usage
			if _, err := store.Append(SessionNode{
				Kind:                  NodeMessage,
				Mode:                  mode,
				Provider:              stepProviderID,
				Model:                 stepModel,
				Message:               &aMsg,
				Usage:                 &uCopy,
				EstimatedPromptTokens: estimatedPrompt,
			}); err != nil {
				// Never execute tool calls whose tool_use was not persisted: history would be corrupt.
				return "error", fmt.Errorf("persist assistant message: %w", err)
			}
		}

		// If model finished without calling tools, run verification nudge check before completing.
		if len(pendingCalls) == 0 {
			// A steering message that arrived while the model was answering takes
			// priority; the loop top applies the budget gate and delivers it.
			if s.hasSteering() {
				continue
			}
			var advice string
			if s.interactive && config.IsWritableMode(mode) && mapStopReason(stepStop) == acp.StopReasonEndTurn && ctx.Err() == nil {
				advice = checks.reminder(ctx, s, s.runtimeConfigSnapshot().EffectiveAutoVerify())
			}
			if advice != "" {
				reminder := llm.Message{Role: llm.RoleUser, Parts: []llm.ContentPart{{Type: "text", Text: advice}}}
				if _, err := store.Append(SessionNode{Kind: NodeMessage, Mode: mode, Message: &reminder}); err != nil {
					return "error", err
				}
				s.emit(Event{Kind: EventVerification, TurnID: turnID, Status: "running", Text: "Checking latest edits"})
				continue
			}
			// The turn would end here: deliver queued input atomically or close the
			// queue so later Steer/FollowUp calls are rejected (never lost).
			switch kind, msgs := s.takeQueuedOrClose(); kind {
			case queueKindSteering:
				continue // delivered at the loop top after the budget gate
			case queueKindFollowUp:
				checks.finish(s, turnID, s.runtimeConfigSnapshot().EffectiveAutoVerify())
				background.stop()
				background = nil
				checks = verification{remote: s.host.IsRemote()}
				if err := injectQueued(kind, msgs); err != nil {
					if ctx.Err() != nil {
						stopReason = acp.StopReasonCancelled
						break turnLoop
					}
					return "error", err
				}
				if stop.reason.Load() != nil {
					return refuse(turnID)
				}
				// A follow-up is a new user request: per-request budgets restart.
				overflowRetries = 0
				step = 0
				s.turnCostNano.Store(0)
				stage2Compactions = 0
				compactionNudged = false
				continue
			}
			stopReason = mapStopReason(stepStop)
			break
		}

		// ACP cannot retract speculative cards. Announce only committed calls.
		if s.streamOutput == StreamAppendTextAndThinking {
			for _, call := range pendingCalls {
				s.emitToolStart(turnID, msgID, call.ToolCallID, call.ToolName)
			}
		}
		// Execute tool calls: parallel for pure read-only batches, strictly serial for mutations.
		results, doomHalt, doomNotice, stepEdited := s.executeToolBatch(ctx, turnID, cfgSnap, pendingCalls, argErrs, doom, &checks, &stop)
		if stepEdited {
			editedAnyFile = true
		}

		toolMsg := llm.Message{Role: llm.RoleTool, Parts: results}
		if _, err := store.Append(SessionNode{Kind: NodeMessage, Mode: s.Mode(), Message: &toolMsg, Task: checks.snapshot()}); err != nil {
			return "error", fmt.Errorf("persist tool results: %w", err)
		}

		if stop.reason.Load() != nil && ctx.Err() == nil {
			return refuse(msgID)
		}

		// Budgets are enforced by the gate at the top of the loop, before the next
		// model request. User steering supersedes guardrail halts: the human just
		// gave new direction (the gate still applies before it is delivered).
		if s.hasSteering() {
			continue
		}
		if doomHalt {
			s.emit(Event{Kind: EventSystemNotice, Text: doomNotice, IsError: true})
			stopReason = acp.StopReasonMaxTurnRequests
			break
		}
	}

	return stopReason, nil
}

// Bounded retry policy for truncated / transiently failed model streams.
const maxStreamRetries = 2

var streamRetryBackoff = 500 * time.Millisecond

func isRetryableStreamError(err error) bool {
	if err == nil || errors.Is(err, llm.ErrContextOverflow) {
		return false
	}
	if errors.Is(err, llm.ErrStreamTruncated) {
		return true
	}
	var apiErr *llm.APIError
	if errors.As(err, &apiErr) {
		// Pre-stream HTTP errors already exhausted transport-level retries;
		// avoid multiplying retries (3x4=12) and proceed straight to fallback/error.
		if apiErr.PreStream {
			return false
		}
		return apiErr.Retryable()
	}
	return false
}

func streamRetryDelay(err error, attempt int) time.Duration {
	var apiErr *llm.APIError
	if errors.As(err, &apiErr) && apiErr.RetryAfter > 0 {
		if apiErr.RetryAfter > 60*time.Second {
			return 60 * time.Second
		}
		return apiErr.RetryAfter
	}
	return time.Duration(attempt) * streamRetryBackoff
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// thinkingBlockPart returns a verbatim copy of a completed reasoning block.
func thinkingBlockPart(ev llm.StreamEvent) *llm.ContentPart {
	if ev.Block == nil {
		return nil
	}
	b := *ev.Block
	switch b.Type {
	case "thinking":
		if b.Text == "" && b.Signature == "" {
			return nil
		}
	case "redacted_thinking":
		if b.Data == "" {
			return nil
		}
	default:
		return nil
	}
	return &b
}

// Deduplicate only within one model step. Independent calls may have identical arguments.
func duplicateToolCall(calls []llm.ContentPart, id string) bool {
	if id != "" {
		for _, call := range calls {
			if call.ToolCallID == id {
				return true
			}
		}
	}
	return false
}

// toolUsePart converts EventToolCallDone into a tool_use part, preserving the
// provider signature (Gemini thoughtSignature must round-trip on this part).
func toolUsePart(ev llm.StreamEvent) llm.ContentPart {
	return llm.ContentPart{
		Type:       "tool_use",
		ToolCallID: ev.ToolCallID,
		ToolName:   ev.ToolName,
		Input:      ev.Args,
		Signature:  ev.Signature,
	}
}

func invalidArgsReason(ev llm.StreamEvent) string {
	if !ev.ArgsInvalid {
		return ""
	}
	if strings.TrimSpace(ev.ArgsError) != "" {
		return ev.ArgsError
	}
	return "tool call arguments are not a valid JSON object"
}

// Rewind restores files and session branch state to before checkpointID.
func (s *Session) Rewind(ctx context.Context, checkpointID string) ([]string, error) {
	if !s.busy.CompareAndSwap(false, true) {
		return nil, ErrSessionBusy
	}
	defer s.busy.Store(false)
	return s.rewindInternal(ctx, checkpointID)
}

// RewindConversation moves the session branch leaf back to beforeNodeID without
// touching files on disk. Pass "" to rewind to before the first turn.
func (s *Session) RewindConversation(beforeNodeID string) error {
	if !s.busy.CompareAndSwap(false, true) {
		return ErrSessionBusy
	}
	defer s.busy.Store(false)
	store := s.Store()
	if store == nil {
		return errors.New("session store unavailable")
	}
	if err := store.SetLeaf(beforeNodeID); err != nil {
		return err
	}
	s.mu.Lock()
	s.microCompactCutoff = 0
	s.calibration = promptCalibration{}
	s.resetLoadedSkillsLocked()
	s.mu.Unlock()
	_ = store.SetMicroCompactCutoff("", 0)
	return nil
}

func (s *Session) rewindInternal(ctx context.Context, checkpointID string) ([]string, error) {
	store := s.Store()
	_, restored, err := s.cps().rewind(ctx, s.host, checkpointID, s.agentName, store.HasNode, store.SetLeaf)
	if err != nil {
		return restored, err
	}
	s.mu.Lock()
	s.microCompactCutoff = 0
	s.calibration = promptCalibration{}
	s.resetLoadedSkillsLocked()
	s.mu.Unlock()
	if store := s.Store(); store != nil {
		_ = store.SetMicroCompactCutoff("", 0)
	}
	label := checkpointID
	if label == "" {
		label = "latest"
	}
	s.emit(Event{
		Kind: EventSystemNotice,
		Text: fmt.Sprintf("Rewound %d file(s) and restored conversation to checkpoint %s", len(restored), label),
	})
	return restored, nil
}

func (s *Session) handleSlashCommand(ctx context.Context, raw string) (handled bool, rewrite string, stopReason string, err error) {
	fields := strings.Fields(raw)
	if len(fields) == 0 {
		return false, "", "", nil
	}
	rawCmd := fields[0]
	cmd := strings.ToLower(rawCmd)
	arg := strings.TrimSpace(strings.TrimPrefix(raw, rawCmd))

	switch cmd {
	case "/auto", "/code", "/plan", "/bypass", "/ask":
		mode := strings.TrimPrefix(cmd, "/")
		if err := s.SetMode(mode); err != nil {
			s.emit(Event{Kind: EventSystemNotice, Text: err.Error(), IsError: true})
			return true, "", acp.StopReasonEndTurn, nil
		}
		norm := s.Mode()
		s.emit(Event{Kind: EventSystemNotice, Text: "Switched dodo mode to " + norm})
		if arg != "" {
			return false, arg, "", nil
		}
		return true, "", acp.StopReasonEndTurn, nil

	case "/verify":
		if arg == "" {
			cur := s.runtimeConfigSnapshot().EffectiveAutoVerify()
			s.emit(Event{Kind: EventSystemNotice, Text: fmt.Sprintf("Post-edit verification: %s (use /verify off|on_failure|always)", cur)})
			return true, "", acp.StopReasonEndTurn, nil
		}
		if !s.SetAutoVerify(arg) {
			s.emit(Event{Kind: EventSystemNotice, Text: fmt.Sprintf("Invalid verify policy %q (expected off|on_failure|always)", arg), IsError: true})
			return true, "", acp.StopReasonEndTurn, nil
		}
		norm := s.runtimeConfigSnapshot().EffectiveAutoVerify()
		s.emit(Event{Kind: EventSystemNotice, Text: "Post-edit verification set to " + norm})
		return true, "", acp.StopReasonEndTurn, nil

	case "/effort":
		if arg == "" {
			cur := s.ReasoningEffort()
			if cur == "" {
				cur = "default"
			}
			s.emit(Event{Kind: EventSystemNotice, Text: fmt.Sprintf("Reasoning effort: %s (use /effort off|low|medium|high|max)", cur)})
			return true, "", acp.StopReasonEndTurn, nil
		}
		norm, ok := config.NormalizeReasoningEffort(arg)
		if !ok {
			s.emit(Event{Kind: EventSystemNotice, Text: fmt.Sprintf("Invalid reasoning effort %q (expected off|low|medium|high|max)", arg), IsError: true})
			return true, "", acp.StopReasonEndTurn, nil
		}
		s.SetReasoningEffort(norm)
		lbl := norm
		if lbl == "" {
			lbl = "default"
		}
		s.emit(Event{Kind: EventSystemNotice, Text: "Reasoning effort set to " + lbl})
		return true, "", acp.StopReasonEndTurn, nil

	case "/compact":
		sum, err := s.compactInternal(ctx, arg, false, false)
		if err != nil {
			s.emit(Event{Kind: EventSystemNotice, Text: "Compact failed: " + err.Error(), IsError: true})
			return true, "", "error", err
		}
		s.emit(Event{Kind: EventTextDelta, Text: "### Compacted Context Summary\n\n" + sum})
		return true, "", acp.StopReasonEndTurn, nil

	case "/context":
		if arg != "" {
			parsed, perr := parseContextTokenArg(arg)
			if perr != nil {
				s.emit(Event{Kind: EventSystemNotice, Text: perr.Error(), IsError: true})
				return true, "", acp.StopReasonEndTurn, nil
			}
			s.SetContextWindow(parsed, 0)
			s.emit(Event{Kind: EventSystemNotice, Text: fmt.Sprintf("Session context window set to %s tokens", formatTokenCount(parsed))})
			return true, "", acp.StopReasonEndTurn, nil
		}
		s.mu.Lock()
		mi := s.modelInfo
		autoOn := s.cfg.EffectiveAutoCompact()
		thr := s.cfg.EffectiveCompactionThreshold()
		lastP := s.lastPromptTokens
		tot := s.totalUsage
		s.mu.Unlock()
		effBudget, effMaxOut := effectiveBudgets(mi)
		pct := 0
		if mi.ContextWindow > 0 {
			pct = min(100, lastP*100/mi.ContextWindow)
		}
		autoLbl := "ON"
		if !autoOn {
			autoLbl = "OFF"
		}
		msg := fmt.Sprintf("Model: %s (%s)\nContext window: %s tokens (usable input budget: %s, max output: %s)\nCurrent prompt: %d%% (%s tokens)\nAuto-Compact: %s (threshold: %.0f%% -> %s tokens)\nKV Cache hit rate: %.0f%%\n\nTip: run `/context 400k` or `/context 1m` to adjust this session's context window.",
			s.Model(), s.ProviderID(),
			formatTokenCount(mi.ContextWindow), formatTokenCount(effBudget), formatTokenCount(effMaxOut),
			pct, formatTokenCount(lastP),
			autoLbl, thr*100, formatTokenCount(int(float64(effBudget)*thr)),
			tot.CacheHitRatio()*100)
		s.emit(Event{Kind: EventTextDelta, Text: msg})
		return true, "", acp.StopReasonEndTurn, nil

	case "/checkpoint", "/checkpoints":
		cps := s.cps().List()
		if len(cps) == 0 {
			s.emit(Event{Kind: EventSystemNotice, Text: "No checkpoints recorded yet in this workspace."})
			return true, "", acp.StopReasonEndTurn, nil
		}
		var sb strings.Builder
		sb.WriteString("### Workspace Checkpoints\n")
		for _, cp := range cps {
			fmt.Fprintf(&sb, "- `%s` · %s · %d file(s) · %s\n", cp.ID, cp.CreatedAt.Local().Format("15:04:05"), len(cp.Files), cp.Label)
		}
		sb.WriteString("\nRun `/rewind <checkpoint-id>` (or `/rewind` for latest) to restore files & conversation.")
		s.emit(Event{Kind: EventTextDelta, Text: sb.String()})
		return true, "", acp.StopReasonEndTurn, nil

	case "/rewind":
		restored, err := s.rewindInternal(ctx, arg)
		if err != nil {
			s.emit(Event{Kind: EventSystemNotice, Text: "Rewind failed: " + err.Error(), IsError: true})
			return true, "", acp.StopReasonEndTurn, nil
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "Rewound %d file(s):\n", len(restored))
		for _, p := range restored {
			fmt.Fprintf(&sb, "- `%s`\n", normalizeRelPath(s.host.WorkspaceRoot(), p, s.host.IsRemote()))
		}
		s.emit(Event{Kind: EventTextDelta, Text: sb.String()})
		return true, "", acp.StopReasonEndTurn, nil

	case "/fork":
		forked, err := s.Store().Fork(s.sessionDir, s.workspaceKey, "")
		if err != nil {
			s.emit(Event{Kind: EventSystemNotice, Text: "Fork failed: " + err.Error(), IsError: true})
			return true, "", acp.StopReasonEndTurn, nil
		}
		forkedCPs, err := NewCheckpointStore(s.checkpointDir, s.workspaceKey, forked.SessionID())
		if err != nil {
			s.emit(Event{Kind: EventSystemNotice, Text: "Fork failed: " + err.Error(), IsError: true})
			return true, "", acp.StopReasonEndTurn, nil
		}
		s.mu.Lock()
		s.store = forked
		s.checkpoints = forkedCPs
		s.microCompactCutoff = 0
		s.calibration = promptCalibration{}
		s.resetLoadedSkillsLocked()
		s.totalUsage = llm.Usage{}
		for _, n := range forked.Nodes() {
			if n.Usage != nil {
				s.totalUsage.Add(*n.Usage)
			}
		}
		s.mu.Unlock()
		s.emit(Event{Kind: EventSystemNotice, Text: "Forked into new session branch " + forked.SessionID()})
		return true, "", acp.StopReasonEndTurn, nil

	case "/cost":
		tot, lastP, win := s.Telemetry()
		s.mu.Lock()
		hasPrice := s.modelInfo.HasPricing()
		s.mu.Unlock()
		pct := 0
		if win > 0 {
			pct = min(100, lastP*100/win)
		}
		costLine := "Estimated cost: n/a (pricing not configured for this model)"
		if hasPrice {
			costLine = fmt.Sprintf("Estimated cost: $%.4f", tot.EstimatedCostUSD())
		}
		msg := fmt.Sprintf("Model: %s (%s)\nContext: %d%% (%d / %d tokens)\nTotal tokens: %d input (%d cache read, %.0f%% hit) + %d output\n%s",
			s.Model(), s.ProviderID(), pct, lastP, win,
			tot.TotalPromptTokens(), tot.CacheReadTokens, tot.CacheHitRatio()*100, tot.OutputTokens, costLine)
		s.emit(Event{Kind: EventTextDelta, Text: msg})
		return true, "", acp.StopReasonEndTurn, nil

	case "/memory":
		if strings.EqualFold(strings.TrimSpace(arg), "reload") {
			s.mu.Lock()
			s.projectMemLoaded = false
			s.mu.Unlock()
		}
		pm := s.ensureProjectMemory(ctx)
		if len(pm.Sources) == 0 {
			s.emit(Event{Kind: EventSystemNotice, Text: "No project instruction files loaded (checked DODO.md, AGENTS.md, CLAUDE.md, .dodo/rules/*.md)."})
			return true, "", acp.StopReasonEndTurn, nil
		}
		var sb strings.Builder
		sb.WriteString("### Loaded Project Memory\n")
		for _, src := range pm.Sources {
			fmt.Fprintf(&sb, "- `%s`\n", src)
		}
		sb.WriteString("\nRun `/memory reload` to refresh after editing instruction files.")
		s.emit(Event{Kind: EventTextDelta, Text: sb.String()})
		return true, "", acp.StopReasonEndTurn, nil

	case "/skills":
		list := s.Skills(ctx)
		if len(list) == 0 {
			s.emit(Event{Kind: EventSystemNotice, SystemKind: "skill", Text: "No skills discovered (.dodo/skills, .agents/skills, .claude/skills, or user config/skills)."})
			return true, "", acp.StopReasonEndTurn, nil
		}
		var sb strings.Builder
		sb.WriteString("### Discovered Skills\n")
		for _, sk := range list {
			state := "ON"
			if sk.Disabled {
				state = "OFF"
			}
			fmt.Fprintf(&sb, "- `%s` [%s · %s] — %s\n", sk.ID, sk.ScopeTag(), state, sk.Description)
		}
		sb.WriteString("\nInvoke with `/skill <name> [instructions]` or `/<name> [instructions]`.")
		s.emit(Event{Kind: EventTextDelta, Text: sb.String()})
		return true, "", acp.StopReasonEndTurn, nil

	case "/skill":
		if arg == "" {
			s.emit(Event{Kind: EventSystemNotice, SystemKind: "skill", Text: "Usage: /skill <skill-name> [instructions]"})
			return true, "", acp.StopReasonEndTurn, nil
		}
		parts := strings.Fields(arg)
		skillName := parts[0]
		rest := strings.TrimSpace(strings.TrimPrefix(arg, skillName))
		loaded, err := s.LoadSkillBody(ctx, skillName)
		if err != nil {
			s.emit(Event{Kind: EventSystemNotice, SystemKind: "error", Text: "Skill load failed: " + err.Error(), IsError: true})
			return true, "", acp.StopReasonEndTurn, nil
		}
		s.markSkillLoaded(loaded.Skill.ID)
		if rest == "" {
			rest = fmt.Sprintf("Follow the %s skill instructions for the current workspace context.", loaded.Skill.ID)
		}
		s.emit(Event{Kind: EventSystemNotice, SystemKind: "skill", Text: fmt.Sprintf("Skill loaded: %s (%s)", loaded.Skill.ID, loaded.Skill.SourceLabel)})
		return false, skills.FormatLoadedSkill(loaded) + "\n\n" + rest, "", nil

	case "/mcp":
		snaps := s.MCPStatus()
		if len(snaps) == 0 {
			s.emit(Event{Kind: EventSystemNotice, SystemKind: "mcp", Text: "No MCP servers configured. Open Agent Config → MCP tab or add .dodo/mcp.json."})
			return true, "", acp.StopReasonEndTurn, nil
		}
		var sb strings.Builder
		sb.WriteString("### MCP Servers\n")
		for _, st := range snaps {
			fmt.Fprintf(&sb, "- `%s` [%s · %s] — %d tool(s), %d resource(s), %d prompt(s)",
				st.ID, st.State, st.Source, len(st.Tools), len(st.Resources), len(st.Prompts))
			if st.LastError != "" {
				fmt.Fprintf(&sb, " · error: %s", st.LastError)
			}
			sb.WriteByte('\n')
		}
		s.emit(Event{Kind: EventTextDelta, Text: sb.String()})
		return true, "", acp.StopReasonEndTurn, nil

	case "/init":
		return false, "Inspect this repository (files, build/test commands, architecture, coding conventions) and draft a concise, high-signal AGENTS.md at the workspace root. Verify all commands exist before writing.", "", nil
	}

	// Support /mcp:<server>:<prompt> [args]: match /mcp: case-insensitively while
	// preserving exact server ID and prompt name casing from the raw command.
	if len(rawCmd) > len("/mcp:") && strings.EqualFold(rawCmd[:len("/mcp:")], "/mcp:") {
		spec := rawCmd[len("/mcp:"):]
		srvID, promptName, ok := strings.Cut(spec, ":")
		if ok && srvID != "" && promptName != "" {
			promptArgs := parseMCPPromptArgs(arg)
			expanded, err := s.GetMCPPrompt(ctx, srvID, promptName, promptArgs)
			if err != nil {
				s.emit(Event{Kind: EventSystemNotice, SystemKind: "error", Text: fmt.Sprintf("MCP prompt %s/%s failed: %v", srvID, promptName, err), IsError: true})
				return true, "", acp.StopReasonEndTurn, nil
			}
			s.emit(Event{Kind: EventSystemNotice, SystemKind: "mcp", Text: fmt.Sprintf("MCP prompt loaded: %s/%s", srvID, promptName)})
			if arg != "" && len(promptArgs) == 0 {
				expanded += "\n\n" + arg
			}
			return false, expanded, "", nil
		}
	}

	// Support direct /<skill-name> [instructions] for enabled user-invocable skills.
	if candidate := strings.TrimPrefix(cmd, "/"); candidate != "" {
		cat := s.ensureSkillsCatalog(ctx)
		if sk, ok := cat.Find(candidate); ok && sk.UserInvocable {
			rest := arg
			if rest == "" {
				rest = fmt.Sprintf("Follow the %s skill instructions for the current workspace context.", sk.ID)
			}
			loaded, err := skills.LoadBody(ctx, s.host.Backend(), sk)
			if err != nil {
				s.emit(Event{Kind: EventSystemNotice, SystemKind: "error", Text: "Skill load failed: " + err.Error(), IsError: true})
				return true, "", acp.StopReasonEndTurn, nil
			}
			s.markSkillLoaded(sk.ID)
			s.emit(Event{Kind: EventSystemNotice, SystemKind: "skill", Text: fmt.Sprintf("Skill loaded: %s (%s)", loaded.Skill.ID, loaded.Skill.SourceLabel)})
			return false, skills.FormatLoadedSkill(loaded) + "\n\n" + rest, "", nil
		}
	}
	return false, "", "", nil
}

func parseMCPPromptArgs(raw string) map[string]string {
	out := map[string]string{}
	for _, field := range strings.Fields(raw) {
		k, v, ok := strings.Cut(field, "=")
		if ok && k != "" {
			out[k] = strings.Trim(v, `"'`)
		}
	}
	return out
}

func (s *Session) ensureProjectMemory(ctx context.Context) ProjectMemory {
	s.mu.Lock()
	if s.projectMemLoaded {
		pm := s.projectMem
		s.mu.Unlock()
		return pm
	}
	s.mu.Unlock()
	cat := s.ensureSkillsCatalog(ctx)
	pm := LoadProjectMemoryWithSkills(ctx, s.host, cat)
	if ctx.Err() != nil {
		return pm
	}
	s.mu.Lock()
	s.projectMem = pm
	s.projectMemLoaded = true
	s.mu.Unlock()
	return pm
}

func parseContextTokenArg(raw string) (int, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	mult := 1
	switch {
	case strings.HasSuffix(s, "m"):
		mult = 1_000_000
		s = strings.TrimSuffix(s, "m")
	case strings.HasSuffix(s, "k"):
		mult = 1_000
		s = strings.TrimSuffix(s, "k")
	}
	val, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || val <= 0 {
		return 0, fmt.Errorf("invalid context size %q (examples: 128k, 200k, 400k, 1m)", raw)
	}
	tokens := int(val * float64(mult))
	if tokens < 8192 || tokens > 2000000 {
		return 0, fmt.Errorf("context window %d out of range (must be between 8192 and 2000000)", tokens)
	}
	return tokens, nil
}

func (s *Session) cachedRepoMap() string {
	s.mu.Lock()
	rm := s.repoMapCache
	s.mu.Unlock()
	return rm
}

// Warmup preloads project memory, skills metadata, and (when enabled) the
// session-pinned RepoMap in the background so the first prompt avoids cold I/O.
func (s *Session) Warmup(parent context.Context) {
	if s == nil {
		return
	}
	s.mu.Lock()
	closed := s.closed
	pmLoaded := s.projectMemLoaded
	enableRepoMap := s.cfg.EffectiveEnableRepoMap()
	hasRepoMap := s.repoMapCache != ""
	s.mu.Unlock()
	if closed || (pmLoaded && (!enableRepoMap || s.host.IsRemote() || hasRepoMap)) {
		return
	}
	s.warmupMu.Lock()
	if s.warmupDone != nil {
		s.warmupMu.Unlock()
		return
	}
	done := make(chan struct{})
	s.warmupDone = done
	s.warmupMu.Unlock()
	defer func() {
		s.warmupMu.Lock()
		if s.warmupDone == done {
			s.warmupDone = nil
		}
		close(done)
		s.warmupMu.Unlock()
	}()

	runCtx, stop := s.deriveSessionContext(parent)
	defer stop()
	if runCtx.Err() != nil {
		return
	}
	var wg sync.WaitGroup
	if !pmLoaded {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = s.ensureProjectMemory(runCtx)
		}()
	}
	if enableRepoMap && !s.host.IsRemote() && !hasRepoMap {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ws := s.host.Backend()
			if ws == nil {
				return
			}
			listed, err := ws.ListFiles(runCtx, s.host.WorkspaceRoot())
			if err != nil || runCtx.Err() != nil {
				return
			}
			_ = s.ensureRepoMapWithFiles(runCtx, listed)
		}()
	}
	wg.Wait()
}

func (s *Session) waitWarmup(ctx context.Context) {
	s.warmupMu.Lock()
	done := s.warmupDone
	s.warmupMu.Unlock()
	if done == nil {
		return
	}
	select {
	case <-done:
	case <-ctx.Done():
	}
}

func (s *Session) ensureRepoMap(ctx context.Context) string {
	return s.ensureRepoMapWithFiles(ctx, nil)
}

func (s *Session) ensureRepoMapWithFiles(ctx context.Context, files []string) string {
	s.mu.Lock()
	if s.repoMapCache != "" {
		rm := s.repoMapCache
		s.mu.Unlock()
		return rm
	}
	s.mu.Unlock()
	rm, err := BuildRepoMapWithFiles(ctx, s.host, nil, files, 2200)
	if err != nil || ctx.Err() != nil {
		return ""
	}
	s.mu.Lock()
	if s.repoMapCache == "" {
		s.repoMapCache = rm
		s.repoMapAt = time.Now()
	} else {
		rm = s.repoMapCache
	}
	s.mu.Unlock()
	return rm
}

// Non-message charges are journaled independently of the conversation leaf.
func (s *Session) persistAdditionalUsage(kind string, u llm.Usage) {
	if u == (llm.Usage{}) {
		return
	}
	if _, err := s.Store().Append(SessionNode{Kind: NodeMeta, MetaKind: "usage:" + kind, Usage: &u}); err != nil {
		s.emit(Event{Kind: EventSystemNotice, IsError: true, Text: "Could not persist usage: " + err.Error()})
	}
}

func (s *Session) recordUsage(delta llm.Usage, promptTokens int) {
	s.mu.Lock()
	m, pCfg, mInfo := s.model, s.providerCfg, s.modelInfo
	s.mu.Unlock()
	s.recordUsageForModel(delta, promptTokens, false, m, pCfg, mInfo, 0)
}

func (s *Session) recordUsageForModel(delta llm.Usage, promptTokens int, useEstimate bool, activeModel string, activeProvCfg config.LLMProviderConfig, activeInfo llm.ModelInfo, elapsed time.Duration) {
	s.mu.Lock()
	s.totalUsage.Add(delta)
	if promptTokens > 0 {
		s.lastPromptTokens = promptTokens
		s.promptEstimated = useEstimate
		s.lastCacheReadTokens = delta.CacheReadTokens
	}
	tot := s.totalUsage
	lastP := s.lastPromptTokens
	lastCache := s.lastCacheReadTokens
	estimatedPrompt := s.promptEstimated
	win := activeInfo.ContextWindow
	if win <= 0 {
		win = s.modelInfo.ContextWindow
	}
	explicitWin := s.explicitContextWindow || s.cfg.ContextWindow > 0 || llm.KnownContextWindow(activeModel, activeProvCfg, s.cfg.ContextWindow) > 0
	s.mu.Unlock()

	dCopy := delta
	tCopy := tot
	var rate float64
	if elapsed > 0 && delta.OutputTokens > 0 {
		rate = float64(delta.OutputTokens) / elapsed.Seconds()
	}
	s.emit(Event{
		OutputTokensPerSecond: rate,
		Kind:                  EventUsageUpdate,
		Usage:                 &dCopy,
		TotalUsage:            &tCopy,
		LastPromptTokens:      lastP,
		PromptEstimated:       estimatedPrompt,
		LastCacheReadTokens:   lastCache,
		ContextWindow:         win,
		ContextWindowExplicit: explicitWin,
	})
}

// emit delivers ev to the OnEvent callback. Calls are serialized because
// read-only tool batches execute concurrently; callbacks must not call back
// into methods of this Session that emit (that would self-deadlock).
func (s *Session) emit(ev Event) {
	if s.onEvent == nil {
		return
	}
	s.emitMu.Lock()
	defer s.emitMu.Unlock()
	s.onEvent(ev)
}

func mapStopReason(r string) string {
	switch r {
	case "max_tokens":
		return acp.StopReasonMaxTokens
	case "cancelled":
		return acp.StopReasonCancelled
	case "refusal":
		return acp.StopReasonRefusal
	default:
		return acp.StopReasonEndTurn
	}
}

func summarizeLabel(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	if len(line) > 64 {
		return safeUTF8Prefix(line, 64) + "…"
	}
	return line
}
