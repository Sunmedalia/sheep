package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"dodo/internal/acp"
	"dodo/internal/agent"
	"dodo/internal/agent/harness"
	"dodo/internal/agent/llm"
	"dodo/internal/agent/tools"
	"dodo/internal/config"
	"dodo/internal/workspace"
)

// ItemKind identifies a single transcript entry in the Agent conversation stream.
type ItemKind uint8

const (
	ItemUser ItemKind = iota
	ItemAssistant
	ItemThinking
	ItemToolCall
	ItemSystem
	ItemError
)

// TranscriptItem represents one rendered block in the Agent conversation log.
type TranscriptItem struct {
	Args       string
	StepID     string
	Manual     bool
	Finished   bool
	ID         string
	Kind       ItemKind
	Text       string
	Title      string
	ToolName   string
	ToolStatus string // "running" | "done" | "failed"
	Summary    string // concise 1-line human summary shown when collapsed
	IsDiff     bool   // true when Detail contains a structured unified diff
	Detail     string
	DurationMs int64
	Collapsed  bool
	CreatedAt  time.Time
}

// PendingPermission is an interactive approval request waiting on the user.
type PendingPermission struct {
	ID         string
	AgentName  string
	ToolName   string
	Title      string
	Detail     string // compact summary shown inline on the permission card
	FullDetail string // complete untruncated RawInput payload for the Details viewer
	Risk       string
	Options    []acp.PermissionOption
	CreatedAt  time.Time

	ruleKey string
	respCh  chan acp.RequestPermissionResult
	once    sync.Once
}

func (p *PendingPermission) CanAlways() bool {
	for _, o := range p.Options {
		if o.Kind == acp.PermissionAllowAlways {
			return true
		}
	}
	return false
}

// Resolve delivers a user decision to the blocked agent tool call.
func (p *PendingPermission) Resolve(res acp.RequestPermissionResult) {
	if p == nil {
		return
	}
	p.once.Do(func() {
		p.respCh <- res
		close(p.respCh)
	})
}

// AgentSnapshot is a thread-safe, read-only copy of an AgentController's state for rendering or RPC.
type AgentSnapshot struct {
	Queued                    []string
	Pending                   int
	Draft                     string
	LastPrompt, ContextWindow int
	FallbackWindow            int // Native budget used only when the actual window is unknown.
	PromptEstimated           bool
	LastCacheRead             int
	CacheReadTokens           int
	CacheWriteTokens          int
	CostUSD                   float64
	HasPricing                bool
	Verification              string
	AgentID                   string
	AgentName                 string
	SessionID                 string
	IsNative                  bool
	ProviderID                string
	Model                     string
	Mode                      string
	ReasoningEffort           string
	ThinkingDisplay           string
	State                     string
	TurnActive                bool
	TurnStartedAt             time.Time
	ActiveTool                string
	Items                     []TranscriptItem
	Plan                      []acp.PlanEntry
	Permissions               []*PendingPermission
	InputTokens               int
	OutputTokens              int
	OutputTokensPerSecond     float64
	SpeedEstimated            bool
	LastError                 string
}

// ImageAttachment represents a user-attached image (clipboard paste or dragged file).
type ImageAttachment struct {
	Path     string
	Label    string
	MimeType string
	Data     string // base64-encoded image bytes
}

type agentRunner interface {
	Send(ctx context.Context, prompt string, focusPaths []string) error
	Cancel()
	SetMode(mode string) error
	Rewind(ctx context.Context, checkpointID string) (string, error)
	Compact(ctx context.Context, focus string) (string, error)
	Close()
}

type imageSender interface {
	SendWithImages(ctx context.Context, prompt string, focusPaths []string, images []ImageAttachment) error
}

// AgentController provides the conversation & tool-execution state machine
// backed by Dodo's built-in agent (dodo).
type AgentController struct {
	mu           sync.RWMutex
	root         string
	cfg          config.Config
	backend      workspace.Backend
	review       *ReviewController
	notify       func()
	streamNotify func()

	agentID         string
	agentName       string
	isNative        bool
	providerID      string
	model           string
	mode            string
	reasoningEffort string
	state           string
	turnActive      bool
	turnStartedAt   time.Time
	completedAt     time.Time
	allowedRules    map[string]bool
	items           []TranscriptItem
	plan            []acp.PlanEntry
	permissions     []*PendingPermission
	inputTokens     int
	outputTokens    int
	outputRate      float64
	speedEstimated  bool
	lastError       string
	seq             int

	steering, followUps       []string
	sessionSeq                int
	draft                     string
	lastPrompt, contextWindow int
	promptEstimated           bool
	lastCacheRead             int
	cacheReadTokens           int
	cacheWriteTokens          int
	costUSD                   float64
	verification              string
	closed                    bool
	switching                 bool
	modeOverridden            bool
	modelOverridden           bool
	pendingProviderRebuild    bool
	cfgVersion                uint64
	appliedCfgVersion         uint64
	rebuildMu                 sync.Mutex
	cancel                    context.CancelFunc
	runner                    agentRunner
	providerFactory           func(id string, cfg config.LLMProviderConfig, apiKey, proxyURL string) (llm.Provider, error)
	muxEnv                    []string
	onMuxEvent                func(eventType, detail string)
	onNewGroupSession         func(sessionID string)
	onGroupCompact            func()
	orchestrationTools        []tools.Tool
	inboxHandler              func(ctx context.Context, req tools.InboxRequest) (string, error)
	mcpHTTPTransport          http.RoundTripper
	mcpStatuses               []tools.MCPServerStatus
	rev                       atomic.Uint64
}

func NewAgentController(root string, cfg config.Config, backend workspace.Backend, rev *ReviewController, notify func()) *AgentController {
	ac := &AgentController{
		root:            root,
		cfg:             cfg,
		backend:         backend,
		review:          rev,
		notify:          notify,
		agentID:         config.NativeAgentID,
		agentName:       config.NativeAgentID,
		isNative:        true,
		mode:            cfg.NativeAgent.EffectiveMode(),
		reasoningEffort: cfg.NativeAgent.ReasoningEffort,
		state:           "ready",
		allowedRules:    map[string]bool{},
		providerFactory: llm.NewProvider,
	}
	pid, _, mod := config.ResolveActiveNativeProvider(cfg.NativeAgent, cfg.AgentSecrets)
	ac.providerID = pid
	ac.model = mod
	if ac.mode == "" {
		ac.mode = "auto"
	}
	return ac
}

// SetProviderFactory overrides LLM provider construction (primarily for deterministic unit tests).
func (a *AgentController) SetProviderFactory(fn func(id string, cfg config.LLMProviderConfig, apiKey, proxyURL string) (llm.Provider, error)) {
	a.mu.Lock()
	a.providerFactory = fn
	a.mu.Unlock()
}

// SetMCPHTTPTransport overrides the HTTP transport used by managed HTTP MCP servers (primarily for tests).
func (a *AgentController) SetMCPHTTPTransport(rt http.RoundTripper) {
	a.mu.Lock()
	a.mcpHTTPTransport = rt
	nr, _ := a.runner.(*nativeRunner)
	a.mu.Unlock()
	if nr != nil && nr.sess != nil {
		nr.sess.SetMCPHTTPTransport(rt)
	}
}

// SetMuxHooks injects daemon/pane environment variables for child commands and
// installs an event callback for mux wait/subscribe consumers.
func (a *AgentController) SetMuxHooks(env []string, onEvent func(eventType, detail string)) {
	a.mu.Lock()
	a.muxEnv = append([]string(nil), env...)
	a.onMuxEvent = onEvent
	a.mu.Unlock()
}

// SetInboxHandler binds the shared workbench inbox to this agent's native Inbox tool.
func (a *AgentController) SetInboxHandler(fn func(ctx context.Context, req tools.InboxRequest) (string, error)) {
	a.mu.Lock()
	a.inboxHandler = fn
	a.mu.Unlock()
}

// Revision returns a monotonically increasing state revision counter.
func (a *AgentController) Revision() uint64 {
	if a == nil {
		return 0
	}
	return a.rev.Load()
}

func (a *AgentController) emitMuxEvent(eventType, detail string) {
	a.mu.RLock()
	fn := a.onMuxEvent
	a.mu.RUnlock()
	if fn != nil {
		fn(eventType, detail)
	}
}

// SetStreamNotify registers a lightweight repaint callback used for high-frequency
// streaming deltas (text/thinking/tool-tail) so callers can avoid triggering
// structural session saves or daemon stats recomputation on every token.
func (a *AgentController) SetStreamNotify(fn func()) {
	a.mu.Lock()
	a.streamNotify = fn
	a.mu.Unlock()
}

func (a *AgentController) emitNotify() {
	a.rev.Add(1)
	if a.notify != nil {
		a.notify()
	}
}

func (a *AgentController) emitStreamNotify() {
	a.rev.Add(1)
	a.mu.RLock()
	fn := a.streamNotify
	a.mu.RUnlock()
	if fn != nil {
		fn()
		return
	}
	if a.notify != nil {
		a.notify()
	}
}

func mcpConfigChanged(prev, next config.Config, root string) bool {
	if config.IsLocalFolderTrusted(prev.TrustedFolders, root) != config.IsLocalFolderTrusted(next.TrustedFolders, root) {
		return true
	}
	if !reflect.DeepEqual(prev.NativeAgent.MCPServers, next.NativeAgent.MCPServers) {
		return true
	}
	if !reflect.DeepEqual(prev.ProjectMCPServers, next.ProjectMCPServers) || prev.ProjectFilePath != next.ProjectFilePath {
		return true
	}
	return !reflect.DeepEqual(prev.AgentMCPSecrets, next.AgentMCPSecrets)
}

type mcpReconcileTask struct {
	nr      *nativeRunner
	rev     uint64
	naCfg   config.NativeAgentConfig
	secrets map[string]config.BoundMCPSecret
	trusted bool
}

// prepareNativeMCPReconcileLocked allocates the monotonic MCP revision and
// snapshots config/trust state while the caller holds a.mu so concurrent
// runner installs and UpdateConfig calls cannot invert revision order.
func (a *AgentController) prepareNativeMCPReconcileLocked(nr *nativeRunner, cfg config.Config) *mcpReconcileTask {
	if nr == nil || nr.sess == nil {
		return nil
	}
	return &mcpReconcileTask{
		nr:      nr,
		rev:     nr.sess.AllocateMCPRevision(),
		naCfg:   config.CloneNativeAgentConfig(cfg.NativeAgent),
		secrets: config.CloneAgentMCPSecrets(cfg.AgentMCPSecrets),
		trusted: config.IsLocalFolderTrusted(cfg.TrustedFolders, a.root),
	}
}

func (a *AgentController) launchNativeMCPReconcile(task *mcpReconcileTask) {
	if task == nil || task.nr == nil || task.nr.sess == nil {
		return
	}
	go func(t *mcpReconcileTask) {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		notes, applied := t.nr.sess.ReconcileMCPServersWithTrustRevision(ctx, t.rev, t.naCfg, t.secrets, t.trusted)
		if !applied {
			return
		}
		statuses := t.nr.sess.MCPStatus()
		a.mu.Lock()
		if !a.closed && a.runner == t.nr {
			a.mcpStatuses = statuses
			for _, note := range notes {
				if strings.TrimSpace(note) != "" {
					a.appendSystemLocked(note)
				}
			}
		}
		a.mu.Unlock()
		a.emitNotify()
	}(task)
}

// MCPStatus returns the latest live MCP server status snapshots for a native session.
func (a *AgentController) MCPStatus() []tools.MCPServerStatus {
	a.mu.RLock()
	nr, _ := a.runner.(*nativeRunner)
	cached := append([]tools.MCPServerStatus(nil), a.mcpStatuses...)
	a.mu.RUnlock()
	if nr != nil && nr.sess != nil {
		return nr.sess.MCPStatus()
	}
	return cached
}

// ReconnectMCPServer reconnects one managed MCP server on the active native session.
func (a *AgentController) ReconnectMCPServer(ctx context.Context, serverID string) (string, error) {
	a.mu.RLock()
	nr, _ := a.runner.(*nativeRunner)
	a.mu.RUnlock()
	if nr == nil || nr.sess == nil {
		return "", fmt.Errorf("no active native agent session (send a prompt first)")
	}
	msg, err := nr.sess.ReconnectMCPServer(ctx, serverID)
	statuses := nr.sess.MCPStatus()
	a.mu.Lock()
	if !a.closed && a.runner == nr {
		a.mcpStatuses = statuses
	}
	a.mu.Unlock()
	a.emitNotify()
	return msg, err
}

func (a *AgentController) UpdateConfig(cfg config.Config) {
	a.updateConfig(cfg, false)
}

// ReloadConfig applies fresh configuration and forces MCP reconciliation so
// manual reloads also pick up edits to workspace .mcp.json / .dodo/mcp.json.
func (a *AgentController) ReloadConfig(cfg config.Config) {
	a.updateConfig(cfg, true)
}

func (a *AgentController) updateConfig(cfg config.Config, forceMCPReconcile bool) {
	a.mu.Lock()
	prevCfg := a.cfg
	a.cfg = cfg
	a.cfgVersion++
	mcpChanged := forceMCPReconcile || mcpConfigChanged(prevCfg, cfg, a.root)
	na := cfg.NativeAgent
	a.reasoningEffort = na.ReasoningEffort
	thinkMode := na.UI.EffectiveThinkingDisplay()
	for i := range a.items {
		it := &a.items[i]
		if it.Kind != ItemThinking || it.Manual {
			continue
		}
		if it.Finished {
			it.Collapsed = thinkMode != config.ThinkingDisplayExpanded
		} else {
			it.Collapsed = thinkMode == config.ThinkingDisplayCollapsed
		}
	}
	if !a.isNative {
		if agCfg, ok := cfg.Agents[a.agentID]; ok {
			a.agentName = agCfg.EffectiveName(a.agentID)
		}
		a.mu.Unlock()
		a.emitNotify()
		return
	}
	if a.modelOverridden {
		pc, ok := na.Providers[a.providerID]
		_, wasConfigured := prevCfg.NativeAgent.FindModel(a.providerID, a.model)
		m, configured := na.FindModel(a.providerID, a.model)
		if !ok || pc.Disabled || m.Disabled || (wasConfigured && !configured) {
			a.modelOverridden = false
		}
	}
	if a.runner == nil {
		if !a.modeOverridden {
			if m := na.EffectiveMode(); m != "" {
				a.mode = m
			}
		}
		if !a.modelOverridden {
			pid, _, mod := config.ResolveActiveNativeProvider(na, cfg.AgentSecrets)
			a.providerID = pid
			a.model = mod
		}
		if a.turnActive {
			a.pendingProviderRebuild = true
		}
		a.mu.Unlock()
		a.emitNotify()
		return
	}
	native, _ := a.runner.(*nativeRunner)
	var mcpTask *mcpReconcileTask
	if native != nil && mcpChanged {
		mcpTask = a.prepareNativeMCPReconcileLocked(native, cfg)
	}
	if a.turnActive {
		a.pendingProviderRebuild = true
		provCfg, _ := na.EffectiveProviderConfig(a.providerID)
		a.mu.Unlock()
		if native != nil {
			native.sess.UpdateRuntimeConfig(na, provCfg)
			a.launchNativeMCPReconcile(mcpTask)
		}
		a.emitNotify()
		return
	}
	a.mu.Unlock()

	if native != nil {
		a.syncNativeRunnerConfig(native)
		a.launchNativeMCPReconcile(mcpTask)
	}
	a.emitNotify()
}

type nativeConfigApplyResult struct {
	providerID string
	model      string
	mode       string
	effort     string
}

func (a *AgentController) applyNativeConfigToRunner(
	nr *nativeRunner,
	cfg config.Config,
	curProvID, curModel, curMode string,
	modelOverridden, modeOverridden bool,
	overrideProvID, overrideModel string,
	factory func(id string, cfg config.LLMProviderConfig, apiKey, proxyURL string) (llm.Provider, error),
) nativeConfigApplyResult {
	res := nativeConfigApplyResult{
		providerID: curProvID,
		model:      curModel,
		mode:       curMode,
		effort:     cfg.NativeAgent.ReasoningEffort,
	}
	if nr == nil {
		return res
	}
	na := cfg.NativeAgent
	targetProvID := curProvID
	targetModel := curModel
	effectiveOverridden := false
	if modelOverridden && overrideProvID != "" && overrideModel != "" {
		if pc, ok := na.EffectiveProviderConfig(overrideProvID); ok && !pc.Disabled {
			targetProvID = overrideProvID
			targetModel = overrideModel
			effectiveOverridden = true
		}
	}
	targetPCfg, _ := na.EffectiveProviderConfig(targetProvID)
	if !effectiveOverridden {
		if newPID, newPCfg, newModel := config.ResolveActiveNativeProvider(na, cfg.AgentSecrets); newPID != "" && newModel != "" {
			targetProvID = newPID
			targetPCfg = newPCfg
			targetModel = newModel
		} else {
			targetProvID = ""
			targetModel = ""
			res.providerID = ""
			res.model = ""
		}
	}
	if nr.localHost != nil {
		nr.localHost.SetSecretEnv(agent.ProviderSecretEnvNames(na))
	}
	nr.sess.UpdateRuntimeConfig(na, targetPCfg)
	if !modeOverridden {
		if m := na.EffectiveMode(); m != "" && m != nr.sess.Mode() {
			if err := nr.SetMode(m); err == nil {
				res.mode = m
			}
		}
	}
	var activeProv llm.Provider
	if factory != nil && targetProvID != "" && targetModel != "" {
		apiKey, _ := config.ResolveProviderAPIKey(targetProvID, targetPCfg, cfg.AgentSecrets)
		if prov, err := factory(targetProvID, config.ExpandProviderConfigHeaders(targetPCfg, cfg.AgentSecrets), apiKey, ""); err == nil {
			activeProv = prov
			nr.sess.SetProviderModel(targetProvID, targetPCfg, prov, targetModel)
			res.providerID = targetProvID
			res.model = targetModel
		}
	}
	var subProv llm.Provider
	subModel := strings.TrimSpace(na.SubagentModel)
	if spID := strings.TrimSpace(na.SubagentProvider); spID != "" && factory != nil {
		if spCfg, ok := na.EffectiveProviderConfig(spID); ok && !spCfg.Disabled {
			spKey, _ := config.ResolveProviderAPIKey(spID, spCfg, cfg.AgentSecrets)
			if sp, err := factory(spID, config.ExpandProviderConfigHeaders(spCfg, cfg.AgentSecrets), spKey, ""); err == nil {
				subProv = sp
				if subModel == "" {
					subModel = na.DefaultModelForProvider(spID)
				}
			}
		}
	}
	nr.sess.SetSubagentProviderModel(subProv, subModel)
	if factory != nil {
		compProv, compProvCfg, compModel, fallbacks := resolveCompactionAndFallbacks(na, cfg.AgentSecrets, targetProvID, targetPCfg, activeProv, factory)
		nr.sess.SetCompactionProviderModel(compProv, compProvCfg, compModel)
		nr.sess.SetFallbacks(fallbacks)
	}
	return res
}

// installNativeRunner reconciles any config updates that arrived while initNativeRunner was running
// before publishing nr as a.runner, preventing stale initialization snapshots from clobbering hot reloads.
func (a *AgentController) installNativeRunner(ctx context.Context, init nativeRunnerInit, postInstallLocked func(nr *nativeRunner)) bool {
	nr := init.runner
	appliedVer := init.cfgVersion
	curProvID := init.providerID
	curModel := init.model
	curMode := init.mode
	curEffort := init.effort
	needMCPReconcile := false

	a.rebuildMu.Lock()
	defer a.rebuildMu.Unlock()

	for {
		a.mu.Lock()
		if a.closed || (ctx != nil && ctx.Err() != nil) {
			a.mu.Unlock()
			nr.Close()
			return false
		}
		targetVer := a.cfgVersion
		if targetVer == appliedVer {
			// The first turn may still be building its provider when the user
			// switches modes. SetMode emits events, so release mu first.
			if a.turnActive && a.modeOverridden && a.mode != curMode {
				selected := a.mode
				a.mu.Unlock()
				err := nr.SetMode(selected)
				if err == nil {
					curMode = selected
					continue
				}
				nr.Close()
				a.finishTurnError(err)
				return false
			}
			prev := a.runner
			a.runner = nr
			if prev != nil && prev != nr {
				a.mcpStatuses = nil
			}
			a.sessionSeq++
			a.providerID = curProvID
			a.model = curModel
			a.mode = curMode
			a.reasoningEffort = curEffort
			a.appliedCfgVersion = appliedVer
			a.pendingProviderRebuild = false
			if postInstallLocked != nil {
				postInstallLocked(nr)
			}
			var mcpTask *mcpReconcileTask
			if needMCPReconcile {
				mcpTask = a.prepareNativeMCPReconcileLocked(nr, a.cfg)
			}
			a.mu.Unlock()
			if prev != nil && prev != nr {
				prev.Close()
			}
			a.launchNativeMCPReconcile(mcpTask)
			return true
		}
		cfg := a.cfg
		overridden := a.modelOverridden
		modeOverridden := a.modeOverridden
		overrideProvID := a.providerID
		overrideModel := a.model
		factory := a.providerFactory
		a.mu.Unlock()

		res := a.applyNativeConfigToRunner(nr, cfg, curProvID, curModel, curMode, overridden, modeOverridden, overrideProvID, overrideModel, factory)
		curProvID = res.providerID
		curModel = res.model
		curMode = res.mode
		curEffort = res.effort
		appliedVer = targetVer
		needMCPReconcile = true
	}
}

func (a *AgentController) syncNativeRunnerConfig(nr *nativeRunner) {
	if nr == nil {
		return
	}
	a.rebuildMu.Lock()
	defer a.rebuildMu.Unlock()

	for {
		a.mu.Lock()
		if a.closed || a.runner != nr || a.turnActive {
			a.mu.Unlock()
			return
		}
		targetVer := a.cfgVersion
		if a.appliedCfgVersion == targetVer && !a.pendingProviderRebuild {
			a.mu.Unlock()
			return
		}
		cfg := a.cfg
		curProvID := a.providerID
		curModel := a.model
		curMode := a.mode
		overridden := a.modelOverridden
		modeOverridden := a.modeOverridden
		factory := a.providerFactory
		a.mu.Unlock()

		res := a.applyNativeConfigToRunner(nr, cfg, curProvID, curModel, curMode, overridden, modeOverridden, curProvID, curModel, factory)

		a.mu.Lock()
		if a.closed || a.runner != nr {
			a.mu.Unlock()
			return
		}
		a.providerID = res.providerID
		a.model = res.model
		if !a.modeOverridden {
			a.mode = res.mode
		}
		if a.cfgVersion == targetVer {
			a.appliedCfgVersion = targetVer
			a.pendingProviderRebuild = false
			a.mu.Unlock()
			return
		}
		a.mu.Unlock()
	}
}

func (a *AgentController) RunningNative() bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.turnActive && a.isNative
}

func (a *AgentController) summary() AgentSnapshot {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return AgentSnapshot{
		ProviderID:      a.providerID,
		Model:           a.model,
		ReasoningEffort: a.reasoningEffort,
		TurnActive:      a.turnActive,
		ActiveTool:      a.activeToolSummaryLocked(),
		State:           a.state,
		Permissions:     append([]*PendingPermission(nil), a.permissions...),
		InputTokens:     a.inputTokens,
		OutputTokens:    a.outputTokens,
	}
}

func (a *AgentController) activeToolSummaryLocked() string {
	if len(a.permissions) > 0 {
		if tool := compactActivityLabel(a.permissions[0].ToolName); tool != "" {
			return tool
		}
		if title := compactActivityLabel(a.permissions[0].Title); title != "" {
			return title
		}
	}
	if !a.turnActive {
		return ""
	}
	for i := len(a.items) - 1; i >= 0; i-- {
		it := a.items[i]
		if it.Kind == ItemUser {
			break
		}
		if it.Kind == ItemToolCall && (it.ToolStatus == "running" || !it.Finished) {
			if tool := compactActivityLabel(it.ToolName); tool != "" {
				return tool
			}
			if title := compactActivityLabel(it.Title); title != "" {
				return title
			}
		}
	}
	for i := len(a.items) - 1; i >= 0; i-- {
		it := a.items[i]
		if it.Kind == ItemUser {
			break
		}
		if it.Kind == ItemThinking && !it.Finished {
			return "Thinking"
		}
		if it.Kind == ItemAssistant && !it.Finished {
			return "Writing"
		}
	}
	return ""
}

func compactActivityLabel(raw string) string {
	s := strings.Join(strings.Fields(raw), " ")
	if s == "" {
		return ""
	}
	const maxRunes = 36
	rs := []rune(s)
	if len(rs) > maxRunes {
		return string(rs[:maxRunes-1]) + "…"
	}
	return s
}

// SessionID returns the active agent session identifier for session
// persistence and resurrection, or "" if the runner has not been initialized yet.
func (a *AgentController) SessionID() string {
	if a == nil {
		return ""
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.sessionIDLocked()
}

func (a *AgentController) sessionIDLocked() string {
	if r, ok := a.runner.(*nativeRunner); ok && r != nil && r.sess != nil {
		return r.sess.SessionID()
	}
	return ""
}

// AgentAttentionSummary is a lightweight, zero-allocation snapshot of an
// agent's attention state used by per-frame TUI attention rings and desktop
// notifications without deep-copying transcript items or plans.
type AgentAttentionSummary struct {
	AgentName            string
	State                string
	TurnActive           bool
	CompletedAt          time.Time
	LastError            string
	PermissionCount      int
	FirstPermissionTitle string
}

// AttentionSummary returns the current attention state under a brief read lock.
func (a *AgentController) AttentionSummary() AgentAttentionSummary {
	if a == nil {
		return AgentAttentionSummary{}
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	sum := AgentAttentionSummary{
		AgentName:       a.agentName,
		State:           a.state,
		TurnActive:      a.turnActive,
		CompletedAt:     a.completedAt,
		LastError:       a.lastError,
		PermissionCount: len(a.permissions),
	}
	if len(a.permissions) > 0 && a.permissions[0] != nil {
		sum.FirstPermissionTitle = a.permissions[0].Title
	}
	return sum
}

// AgentKeyState is a minimal, zero-item-copy state projection for hot keyboard
// dispatch (avoiding cloning Items, Plan, Queued, or computing pricing metadata
// on every keystroke).
type AgentKeyState struct {
	HasItems    bool
	TurnActive  bool
	IsNative    bool
	Model       string
	Permissions []*PendingPermission
}

// KeyState returns only the fields required by key dispatch without copying
// transcript items, plan entries, or queues.
func (a *AgentController) KeyState() AgentKeyState {
	a.mu.RLock()
	defer a.mu.RUnlock()
	var perms []*PendingPermission
	if len(a.permissions) > 0 {
		perms = make([]*PendingPermission, len(a.permissions))
		copy(perms, a.permissions)
	}
	return AgentKeyState{
		HasItems:    len(a.items) > 0,
		TurnActive:  a.turnActive,
		IsNative:    a.isNative,
		Model:       a.model,
		Permissions: perms,
	}
}

func (a *AgentController) Snapshot() AgentSnapshot {
	a.mu.RLock()
	defer a.mu.RUnlock()
	items := make([]TranscriptItem, len(a.items))
	copy(items, a.items)
	plan := make([]acp.PlanEntry, len(a.plan))
	copy(plan, a.plan)
	perms := make([]*PendingPermission, len(a.permissions))
	copy(perms, a.permissions)
	queued := append(append([]string(nil), a.steering...), a.followUps...)
	provCfg, _ := a.cfg.NativeAgent.EffectiveProviderConfig(a.providerID)
	ctxWin := a.contextWindow
	var fallbackWindow int
	var hasPricing bool
	if a.isNative {
		na := a.cfg.NativeAgent
		info := llm.ResolveModelInfoWithOverrides(a.model, provCfg, na.ContextWindow, na.MaxOutputTokens)
		hasPricing = info.HasPricing()
		if ctxWin <= 0 && a.model != "" {
			ctxWin = llm.KnownContextWindow(a.model, provCfg, na.ContextWindow)
			if ctxWin <= 0 {
				fallbackWindow = info.ContextWindow
			}
		}
	}
	return AgentSnapshot{
		Pending:          len(queued),
		Queued:           queued,
		Draft:            a.draft,
		LastPrompt:       a.lastPrompt,
		PromptEstimated:  a.promptEstimated,
		ContextWindow:    ctxWin,
		FallbackWindow:   fallbackWindow,
		LastCacheRead:    a.lastCacheRead,
		CacheReadTokens:  a.cacheReadTokens,
		CacheWriteTokens: a.cacheWriteTokens,
		CostUSD:          a.costUSD,
		HasPricing:       hasPricing,
		Verification:     a.verification,
		AgentID:          a.agentID,
		AgentName:        a.agentName,
		SessionID:        a.sessionIDLocked(),
		IsNative:         a.isNative,
		ProviderID:       a.providerID,
		Model:            a.model,
		Mode:             a.mode,
		ReasoningEffort:  a.reasoningEffort,
		ThinkingDisplay:  a.cfg.NativeAgent.UI.EffectiveThinkingDisplay(),
		State:            a.state,
		TurnActive:       a.turnActive,
		TurnStartedAt:    a.turnStartedAt,
		Items:            items,
		Plan:             plan,
		Permissions:      perms,
		InputTokens:      a.inputTokens,
		OutputTokens:     a.outputTokens,

		OutputTokensPerSecond: a.outputRate,
		SpeedEstimated:        a.speedEstimated,
		LastError:             a.lastError,
	}
}

// SwitchAgent resets the active built-in dodo native agent session.
// External ACP agents are disabled.
func (a *AgentController) SwitchAgent(agentID string) error {
	agentID = strings.TrimSpace(agentID)
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return fmt.Errorf("agent controller is closed")
	}
	if a.turnActive || a.switching {
		a.mu.Unlock()
		return fmt.Errorf("wait for the current turn before switching agents")
	}
	if agentID != "" && !config.SelectsNativeAgent(a.cfg.Agents, agentID) {
		a.mu.Unlock()
		return fmt.Errorf("external ACP agents are disabled; built-in dodo agent is active")
	}
	a.resetUsageLocked()
	old := a.runner
	a.runner = nil
	a.mcpStatuses = nil
	a.pendingProviderRebuild = false
	a.appliedCfgVersion = 0
	a.turnActive = false
	a.draft = ""
	a.allowedRules = map[string]bool{}
	a.lastError = ""
	a.cancelAllPermissionsLocked()

	a.agentID = config.NativeAgentID
	a.agentName = config.NativeAgentID
	a.isNative = true
	pid, _, mod := config.ResolveActiveNativeProvider(a.cfg.NativeAgent, a.cfg.AgentSecrets)
	a.providerID = pid
	a.model = mod
	if a.mode == "" {
		a.mode = a.cfg.NativeAgent.EffectiveMode()
	}
	if a.mode == "" {
		a.mode = "auto"
	}
	a.state = "ready"
	a.appendSystemLocked("Switched to dodo (" + a.modelLabelLocked() + ")")
	a.mu.Unlock()
	if old != nil {
		old.Close()
	}
	a.emitNotify()
	return nil
}

func (a *AgentController) resetUsageLocked() {
	a.promptEstimated = false
	a.outputRate, a.speedEstimated = 0, false
	a.inputTokens, a.outputTokens, a.lastPrompt, a.lastCacheRead, a.cacheReadTokens, a.cacheWriteTokens, a.contextWindow, a.costUSD = 0, 0, 0, 0, 0, 0, 0, 0
	a.verification = ""
	a.plan = nil
}

// Validate the provider before changing selection. Preserve native session history.
func (a *AgentController) SetNativeProviderModel(providerID, model string) error {
	providerID, model = strings.TrimSpace(providerID), strings.TrimSpace(model)
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return fmt.Errorf("agent controller is closed")
	}
	if a.turnActive || a.switching {
		a.mu.Unlock()
		return fmt.Errorf("wait for the current turn before changing models")
	}
	pc, ok := a.cfg.NativeAgent.EffectiveProviderConfig(providerID)
	if !ok || pc.Disabled || model == "" || a.providerFactory == nil {
		a.mu.Unlock()
		return fmt.Errorf("unavailable model or provider")
	}
	key, _ := config.ResolveProviderAPIKey(providerID, pc, a.cfg.AgentSecrets)
	prov, err := a.providerFactory(providerID, config.ExpandProviderConfigHeaders(pc, a.cfg.AgentSecrets), key, "")
	if err != nil {
		a.mu.Unlock()
		return err
	}
	old := a.runner
	native, _ := old.(*nativeRunner)
	if native == nil {
		if !a.isNative {
			a.mode = a.cfg.NativeAgent.EffectiveMode()
		}
		a.runner = nil
		a.mcpStatuses = nil
		a.resetUsageLocked()
	}
	a.isNative = true
	a.agentID, a.agentName = config.NativeAgentID, config.NativeAgentID
	a.providerID, a.model = providerID, model
	a.modelOverridden = true
	a.cfg.NativeAgent.DefaultProvider, a.cfg.NativeAgent.DefaultModel = providerID, model
	a.state, a.lastError = "ready", ""
	a.appendSystemLocked("Model set to " + providerID + " / " + model)
	naSnap := config.CloneNativeAgentConfig(a.cfg.NativeAgent)
	secretsSnap := a.cfg.AgentSecrets
	factorySnap := a.providerFactory
	a.mu.Unlock()
	if native != nil {
		native.sess.SetProviderModel(providerID, pc, prov, model)
		if factorySnap != nil {
			compProv, compProvCfg, compModel, fallbacks := resolveCompactionAndFallbacks(naSnap, secretsSnap, providerID, pc, prov, factorySnap)
			native.sess.SetCompactionProviderModel(compProv, compProvCfg, compModel)
			native.sess.SetFallbacks(fallbacks)
		}
	} else if old != nil {
		old.Close()
	}
	a.emitNotify()
	return nil
}

func (a *AgentController) CycleMode() (string, error) {
	a.mu.RLock()
	cur := a.mode
	a.mu.RUnlock()
	next := map[string]string{
		"auto":   "plan",
		"plan":   "ask",
		"ask":    "bypass",
		"bypass": "auto",
	}[cur]
	if next == "" {
		next = "auto"
	}
	return next, a.SetMode(next)
}

func (a *AgentController) SetMode(mode string) error {
	// Serialize the mode override with runner installation and config reload.
	a.rebuildMu.Lock()
	defer a.rebuildMu.Unlock()
	a.mu.RLock()
	native, r := a.isNative, a.runner
	a.mu.RUnlock()
	if native {
		m, ok := config.NormalizeAgentMode(mode)
		if !ok || m == "" {
			return fmt.Errorf("unknown mode %q", mode)
		}
		mode = m
	}
	if r != nil {
		if err := r.SetMode(mode); err != nil {
			return err
		}
	}
	a.mu.Lock()
	a.mode = mode
	a.modeOverridden = true
	a.mu.Unlock()
	a.emitNotify()
	return nil
}

// Clear resets the visual transcript and closes the underlying runner so the next prompt starts fresh.
func (a *AgentController) Clear() error {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return fmt.Errorf("agent controller is closed")
	}
	if a.turnActive || a.switching {
		a.mu.Unlock()
		return fmt.Errorf("cancel the active turn before clearing")
	}
	a.resetUsageLocked()
	old := a.runner
	a.runner = nil
	a.mcpStatuses = nil
	a.pendingProviderRebuild = false
	a.appliedCfgVersion = 0
	a.turnActive = false
	a.draft = ""
	a.allowedRules = map[string]bool{}
	a.items = nil
	a.plan = nil
	a.lastError = ""
	a.state = "ready"
	a.cancelAllPermissionsLocked()
	onSession := a.onNewGroupSession
	a.mu.Unlock()
	if onSession != nil {
		onSession("")
	}
	if old != nil {
		old.Close()
	}
	a.emitNotify()
	return nil
}

// TakeDraft transfers undelivered text once, without overwriting current typing.
func (a *AgentController) TakeDraft() string {
	a.mu.Lock()
	d := a.draft
	a.draft = ""
	a.mu.Unlock()
	if d != "" {
		a.rev.Add(1)
	}
	return d
}

func (a *AgentController) Queue(prompt string, refs []string, follow bool) error {
	a.mu.Lock()
	r, ok := a.runner.(*nativeRunner)
	if !ok || !a.turnActive {
		a.mu.Unlock()
		return fmt.Errorf("agent not accepting messages yet")
	}
	in := harness.QueuedInput{Text: prompt, Labels: refs}
	var accepted bool
	if follow {
		accepted = r.sess.FollowUpInput(in)
	} else {
		accepted = r.sess.SteerInput(in)
	}
	if accepted {
		if follow {
			a.followUps = append(a.followUps, "Next · "+prompt)
		} else {
			a.steering = append(a.steering, "Steer · "+prompt)
		}
	}
	a.mu.Unlock()
	if !accepted {
		return fmt.Errorf("turn closing; press Enter again to send")
	}
	a.emitNotify()
	return nil
}

// Send submits a user prompt asynchronously to the active runner.
func (a *AgentController) Send(prompt string, focusPaths []string) error {
	return a.SendWithAttachments(prompt, focusPaths, nil)
}

// SendWithAttachments submits a user prompt with optional image attachments.
func (a *AgentController) SendWithAttachments(prompt string, focusPaths []string, images []ImageAttachment) error {
	return a.sendTurn(context.Background(), prompt, focusPaths, images, nil)
}

type agentTurnResult struct {
	text string
	err  error
}

// sendTurn ties completion and cancellation to this invocation. A later turn
// on the same pane must never inherit its reply or cancellation.
func (a *AgentController) sendTurn(parent context.Context, prompt string, focusPaths []string, images []ImageAttachment, done chan<- agentTurnResult) error {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" && len(images) == 0 {
		return nil
	}
	if prompt == "" {
		prompt = "Please analyze the attached image(s)."
	}
	displayPrompt := prompt
	if len(images) > 0 {
		var labels []string
		for _, img := range images {
			lbl := img.Label
			if lbl == "" {
				lbl = img.Path
			}
			if lbl == "" {
				lbl = "image"
			}
			labels = append(labels, "[Image: "+lbl+"]")
		}
		displayPrompt = strings.Join(labels, " ") + "\n" + prompt
	}
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return fmt.Errorf("agent controller is closed")
	}
	if a.turnActive {
		a.mu.Unlock()
		return fmt.Errorf("agent is currently busy; press Ctrl+C to cancel first")
	}
	if a.switching {
		a.mu.Unlock()
		return fmt.Errorf("session switch is in progress; please wait")
	}
	if a.isNative && a.runner != nil && (a.providerID == "" || a.model == "") {
		a.mu.Unlock()
		return fmt.Errorf("no model configured, open Settings → Providers")
	}
	a.appendItemLocked(TranscriptItem{
		Kind:      ItemUser,
		Text:      displayPrompt,
		CreatedAt: time.Now(),
	})
	start := len(a.items)
	ctx, cancel := context.WithCancel(parent)
	a.cancel = cancel
	a.plan = nil
	a.verification = ""
	a.turnActive = true
	a.turnStartedAt = time.Now()
	a.state = "thinking"
	a.lastError = ""
	runner := a.runner
	onSession := a.onNewGroupSession
	a.mu.Unlock()
	a.emitNotify()
	a.emitMuxEvent("agent.turn_start", "")

	go func() {
		defer cancel()
		var err error
		var reply string
		if done != nil {
			defer func() {
				if err == nil {
					err = ctx.Err()
				}
				done <- agentTurnResult{text: reply, err: err}
			}()
		}
		if runner == nil {
			var init nativeRunnerInit
			init, err = a.initNativeRunner()
			if err != nil {
				a.finishTurnError(err)
				return
			}
			if !a.installNativeRunner(ctx, init, nil) {
				a.mu.Lock()
				a.turnActive = false
				a.cancel = nil
				if ctx.Err() != nil {
					a.state = "cancelled"
				}
				a.mu.Unlock()
				a.emitNotify()
				return
			}
			runner = init.runner
			// Only remember sessions created here, never an unrelated session
			// explicitly opened by the operator in this pane.
			if onSession != nil {
				onSession(init.runner.sess.SessionID())
			}
			a.emitNotify()
		}
		if len(images) > 0 {
			if sender, ok := runner.(imageSender); ok {
				err = sender.SendWithImages(ctx, prompt, focusPaths, images)
			} else {
				err = runner.Send(ctx, prompt, focusPaths)
			}
		} else {
			err = runner.Send(ctx, prompt, focusPaths)
		}
		a.mu.Lock()
		if r, ok := runner.(*nativeRunner); ok {
			steer, follow := r.sess.ClearQueues()
			for _, m := range append(steer, follow...) {
				if a.draft != "" {
					a.draft += "\n"
				}
				a.draft += m.Text
			}
			a.steering, a.followUps = nil, nil
		}
		a.finishOpenThinkingLocked(a.cfg.NativeAgent.UI)
		if done != nil {
			for i := len(a.items) - 1; i >= start; i-- {
				if a.items[i].Kind == ItemAssistant && strings.TrimSpace(a.items[i].Text) != "" {
					reply = a.items[i].Text
					break
				}
			}
		}
		a.turnActive = false
		a.cancel = nil
		rebuildNative, _ := a.runner.(*nativeRunner)
		needSync := rebuildNative != nil && (a.pendingProviderRebuild || a.appliedCfgVersion != a.cfgVersion)
		if ctx.Err() != nil {
			a.state = "cancelled"
		} else if err != nil {
			a.state = "error"
			a.lastError = err.Error()
			a.appendItemLocked(TranscriptItem{Kind: ItemError, Text: a.lastError, CreatedAt: time.Now()})
		} else if a.state == "thinking" || a.state == "verifying" {
			a.state = "ready"
		}
		a.mu.Unlock()
		if needSync {
			a.syncNativeRunnerConfig(rebuildNative)
		}
		a.emitNotify()
		if err != nil && ctx.Err() == nil {
			a.emitMuxEvent("agent.error", err.Error())
		}
		a.emitMuxEvent("agent.turn_end", "")
		if a.review != nil {
			go func() { _ = a.review.RefreshFromGit(context.Background()) }()
		}
	}()
	return nil
}

func (a *AgentController) finishTurnError(err error) {
	a.mu.Lock()
	a.turnActive = false
	a.cancel = nil
	a.state = "error"
	a.lastError = err.Error()
	a.appendItemLocked(TranscriptItem{
		Kind:      ItemError,
		Text:      err.Error(),
		CreatedAt: time.Now(),
	})
	a.mu.Unlock()
	a.emitNotify()
	a.emitMuxEvent("agent.error", err.Error())
	a.emitMuxEvent("agent.turn_end", "")
}

// Cancel interrupts an in-flight turn and cancels any waiting permission prompts.
func (a *AgentController) Cancel() {
	a.mu.Lock()
	if a.cancel != nil {
		a.cancel()
	}
	r := a.runner
	a.cancelAllPermissionsLocked()
	a.mu.Unlock()
	if r != nil {
		r.Cancel()
	}
	a.emitNotify()
}

// RewindPoint describes one rewindable user turn or file checkpoint in the
// active Native Agent conversation lineage.
type RewindPoint struct {
	ID           string    // checkpoint ID or "node:<beforeNodeID>"
	CheckpointID string    // earliest checkpoint ID to restore files from (if any)
	BeforeNodeID string    // lineage node ID immediately before this turn ("" = empty session)
	Prompt       string    // user prompt text sent at this turn
	CreatedAt    time.Time // timestamp of the turn/checkpoint
	FilesCount   int       // number of distinct modified files from this point onward
	Files        []string  // distinct file paths modified from this point onward
}

// ListRewindPoints returns rewindable turns/checkpoints in the active Native
// Agent session ordered newest-first.
func (a *AgentController) ListRewindPoints() []RewindPoint {
	a.mu.Lock()
	nr, _ := a.runner.(*nativeRunner)
	a.mu.Unlock()
	if nr == nil || nr.sess == nil || nr.sess.Store() == nil {
		return nil
	}
	lineage := nr.sess.Store().ActiveLineageNodes()
	cps := nr.sess.Checkpoints() // newest-first

	// Map active-lineage NodeCheckpoint positions so abandoned-branch checkpoints
	// created before a conversation-only rewind are never misattributed to active turns.
	lineageCPPos := make(map[string]int)
	for i, n := range lineage {
		if n.Kind == harness.NodeCheckpoint && n.CheckpointID != "" {
			lineageCPPos[n.CheckpointID] = i
		}
	}
	// CheckpointStore.rewind(target) rolls back target and every newer checkpoint
	// (cps[0..targetIdx] since cps is newest-first). Compute the exact union of
	// affected file paths so the UI never under-reports reverted files.
	unionFilesFrom := func(cpIdx int) []string {
		if cpIdx < 0 || cpIdx >= len(cps) {
			return nil
		}
		fileSet := make(map[string]bool)
		var files []string
		for j := 0; j <= cpIdx; j++ {
			for fp := range cps[j].Files {
				if !fileSet[fp] {
					fileSet[fp] = true
					files = append(files, fp)
				}
			}
		}
		sort.Strings(files)
		return files
	}

	var pts []RewindPoint
	usedCPs := make(map[string]bool)
	for i := len(lineage) - 1; i >= 0; i-- {
		node := lineage[i]
		if node.Kind != harness.NodeMessage || node.Message == nil || node.Message.Role != llm.RoleUser {
			continue
		}
		prompt := strings.TrimSpace(harness.ExtractUserPromptText(node.Message.Parts))
		if prompt == "" {
			continue
		}
		// Find the oldest active-lineage checkpoint created at or after this user turn.
		var earliestCPID string
		earliestCPIdx := -1
		for ci := len(cps) - 1; ci >= 0; ci-- {
			cp := cps[ci]
			cpPos, onActiveBranch := lineageCPPos[cp.ID]
			if !onActiveBranch || cpPos <= i {
				continue
			}
			if earliestCPID == "" {
				earliestCPID = cp.ID
				earliestCPIdx = ci
			}
			usedCPs[cp.ID] = true
		}
		files := unionFilesFrom(earliestCPIdx)
		id := "node:" + node.ParentID
		if earliestCPID != "" {
			id = earliestCPID
		}
		pts = append(pts, RewindPoint{
			ID:           id,
			CheckpointID: earliestCPID,
			BeforeNodeID: node.ParentID,
			Prompt:       prompt,
			CreatedAt:    node.Timestamp,
			FilesCount:   len(files),
			Files:        files,
		})
	}

	// Include any standalone active-lineage checkpoints not mapped to a user message node.
	for ci, cp := range cps {
		if usedCPs[cp.ID] {
			continue
		}
		if _, onActiveBranch := lineageCPPos[cp.ID]; !onActiveBranch {
			continue
		}
		files := unionFilesFrom(ci)
		label := strings.TrimSpace(cp.Label)
		if label == "" {
			label = cp.ID
		}
		pts = append(pts, RewindPoint{
			ID:           cp.ID,
			CheckpointID: cp.ID,
			BeforeNodeID: cp.BeforeNodeID,
			Prompt:       label,
			CreatedAt:    cp.CreatedAt,
			FilesCount:   len(files),
			Files:        files,
		})
	}
	return pts
}

// Rewind rolls back the last native-agent checkpoint.
func (a *AgentController) Rewind(ctx context.Context) (string, error) {
	return a.RewindTo(ctx, "")
}

// RewindTo rolls back the workspace and conversation to checkpointID (or latest if empty).
func (a *AgentController) RewindTo(ctx context.Context, checkpointID string) (string, error) {
	a.mu.Lock()
	if a.turnActive || a.switching {
		a.mu.Unlock()
		return "", fmt.Errorf("wait for the active turn before rewinding")
	}
	r := a.runner
	if r == nil {
		a.mu.Unlock()
		return "", fmt.Errorf("no active session to rewind")
	}
	a.turnActive = true
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.turnActive = false
		nr, _ := a.runner.(*nativeRunner)
		needSync := nr != nil && (a.pendingProviderRebuild || a.appliedCfgVersion != a.cfgVersion)
		a.mu.Unlock()
		if needSync {
			a.syncNativeRunnerConfig(nr)
		}
		a.emitNotify()
	}()
	msg, err := r.Rewind(ctx, checkpointID)
	if err != nil {
		return "", err
	}
	if nr, isNative := r.(*nativeRunner); isNative && nr.sess != nil && nr.sess.Store() != nil {
		lineage := nr.sess.Store().ActiveLineageNodes()
		a.mu.Lock()
		a.items = nil
		a.draft = ""
		a.replayLineageLocked(lineage)
		a.appendSystemLocked(msg)
		a.mu.Unlock()
	} else {
		a.AppendSystem(msg)
	}
	if a.review != nil {
		_ = a.review.RefreshFromGit(ctx)
	}
	return msg, nil
}

// RewindToPoint rolls back to a specific RewindPoint, optionally restoring
// modified files when restoreFiles is true and a checkpoint covers the turn.
func (a *AgentController) RewindToPoint(ctx context.Context, pt RewindPoint, restoreFiles bool) (string, error) {
	a.mu.Lock()
	if a.turnActive || a.switching {
		a.mu.Unlock()
		return "", fmt.Errorf("wait for the active turn before rewinding")
	}
	nr, _ := a.runner.(*nativeRunner)
	if nr == nil || nr.sess == nil || nr.sess.Store() == nil {
		a.mu.Unlock()
		return "", fmt.Errorf("no active session to rewind")
	}
	a.turnActive = true
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.turnActive = false
		curNR, _ := a.runner.(*nativeRunner)
		needSync := curNR != nil && (a.pendingProviderRebuild || a.appliedCfgVersion != a.cfgVersion)
		a.mu.Unlock()
		if needSync {
			a.syncNativeRunnerConfig(curNR)
		}
		a.emitNotify()
	}()

	var msg string
	var rewindErr error
	filesRestored := false
	if restoreFiles && pt.CheckpointID != "" {
		restored, err := nr.sess.Rewind(ctx, pt.CheckpointID)
		if err != nil {
			return "", err
		}
		filesRestored = true
		// Ensure conversation also sits at pt.BeforeNodeID if the selected
		// turn preceded the earliest file-editing checkpoint.
		if nr.sess.Store().LeafID() != pt.BeforeNodeID {
			if err := nr.sess.RewindConversation(pt.BeforeNodeID); err != nil {
				rewindErr = err
			}
		}
		msg = fmt.Sprintf("Rewound conversation and restored %d file(s)", len(restored))
	} else {
		if err := nr.sess.RewindConversation(pt.BeforeNodeID); err != nil {
			return "", err
		}
		msg = "Rewound conversation"
	}

	lineage := nr.sess.Store().ActiveLineageNodes()
	a.mu.Lock()
	a.items = nil
	a.draft = ""
	a.replayLineageLocked(lineage)
	if rewindErr == nil {
		a.appendSystemLocked(msg)
	}
	a.mu.Unlock()

	if filesRestored && a.review != nil {
		_ = a.review.RefreshFromGit(ctx)
	}
	if rewindErr != nil {
		return "", rewindErr
	}
	return msg, nil
}

// ResumeLatestSession resumes the most recently updated saved Native Agent session
// in this workspace (skipping the currently active empty session if needed).
func (a *AgentController) ResumeLatestSession() (string, error) {
	sessions, err := a.ListSessions(10)
	if err != nil {
		return "", err
	}
	if len(sessions) == 0 {
		return "", fmt.Errorf("no saved sessions in this workspace")
	}
	curID := a.SessionID()
	target := sessions[0].SessionID
	if target == curID && len(sessions) > 1 {
		target = sessions[1].SessionID
	}
	if err := a.ResumeSession(target); err != nil {
		return "", err
	}
	return target, nil
}

// Compact summarizes conversation history to free context window.
func (a *AgentController) Compact(ctx context.Context) (string, error) {
	return a.CompactWithFocus(ctx, "")
}

// CompactWithFocus summarizes conversation history with optional focus instructions.
func (a *AgentController) CompactWithFocus(ctx context.Context, focus string) (string, error) {
	a.mu.Lock()
	if a.turnActive || a.switching {
		a.mu.Unlock()
		return "", fmt.Errorf("wait for the active turn before compacting")
	}
	r := a.runner
	if r == nil {
		a.mu.Unlock()
		return "", fmt.Errorf("no active session to compact")
	}
	a.turnActive = true
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.turnActive = false
		nr, _ := a.runner.(*nativeRunner)
		needSync := nr != nil && (a.pendingProviderRebuild || a.appliedCfgVersion != a.cfgVersion)
		a.mu.Unlock()
		if needSync {
			a.syncNativeRunnerConfig(nr)
		}
		a.emitNotify()
	}()
	msg, err := r.Compact(ctx, focus)
	if err != nil {
		return "", err
	}
	a.mu.Lock()
	onCompact := a.onGroupCompact
	a.mu.Unlock()
	if onCompact != nil {
		onCompact()
	}
	if _, isNative := r.(*nativeRunner); !isNative {
		a.AppendSystem(msg)
	}
	return msg, nil
}

// ResolvePermission resolves the front-most (or matching ID) pending permission request.
// decision: "allow_once" | "allow_always" | "reject" | "cancel".
func (a *AgentController) ResolvePermission(id, decision string) bool {
	a.mu.Lock()
	idx := -1
	for i, p := range a.permissions {
		if id == "" || p.ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		a.mu.Unlock()
		return false
	}
	perm := a.permissions[idx]
	if decision == "allow_always" && !perm.CanAlways() {
		a.mu.Unlock()
		return false
	}
	a.permissions = append(a.permissions[:idx], a.permissions[idx+1:]...)
	if decision == "allow_always" && perm.ruleKey != "" {
		if a.allowedRules == nil {
			a.allowedRules = map[string]bool{}
		}
		a.allowedRules[perm.ruleKey] = true
	}
	a.mu.Unlock()

	var res acp.RequestPermissionResult
	switch decision {
	case "allow_once":
		res = pickPermissionResult(perm.Options, acp.PermissionAllowOnce, acp.PermissionAllowAlways)
	case "allow_always":
		res = pickPermissionResult(perm.Options, acp.PermissionAllowAlways, acp.PermissionAllowOnce)
	case "reject":
		res = pickPermissionResult(perm.Options, acp.PermissionRejectOnce, acp.PermissionRejectAlways)
	default:
		res = acp.CancelledPermissionResult()
	}
	perm.Resolve(res)
	a.emitNotify()
	a.emitMuxEvent("agent.permission_resolved", decision)
	return true
}

func pickPermissionResult(opts []acp.PermissionOption, preferred ...string) acp.RequestPermissionResult {
	for _, want := range preferred {
		for _, o := range opts {
			if o.Kind == want {
				return acp.SelectedPermissionResult(o.OptionID)
			}
		}
	}
	return acp.CancelledPermissionResult()
}

// RequestPermission blocks until the user resolves req or ctx/timeout expires.
func (a *AgentController) RequestPermission(ctx context.Context, req acp.RequestPermissionParams) (acp.RequestPermissionResult, error) {
	return a.requestPermission(ctx, req)
}

func (a *AgentController) requestPermission(ctx context.Context, req acp.RequestPermissionParams) (acp.RequestPermissionResult, error) {
	title := "Permission Request"
	toolName := ""
	detail := ""
	if req.ToolCall.Title != "" {
		title = req.ToolCall.Title
	}
	if req.ToolCall.Kind != "" {
		toolName = req.ToolCall.Kind
	}
	fullDetail := ""
	risk := ""
	if len(req.ToolCall.RawInput) > 0 {
		fullDetail = string(req.ToolCall.RawInput)
		detail = fullDetail
		if len(detail) > 240 {
			detail = strings.ToValidUTF8(detail[:240], "") + "…"
		}
		var meta struct {
			Risk string `json:"risk"`
		}
		if json.Unmarshal(req.ToolCall.RawInput, &meta) == nil {
			risk = strings.TrimSpace(meta.Risk)
		}
	}
	ruleKey := permissionRuleKeyForCall(req.ToolCall.ToolCallID, toolName, title, string(req.ToolCall.RawInput))
	allowAlwaysOffered := false
	for _, o := range req.Options {
		if o.Kind == acp.PermissionAllowAlways {
			allowAlwaysOffered = true
			break
		}
	}
	a.mu.Lock()
	if allowAlwaysOffered && ruleKey != "" && a.allowedRules[ruleKey] {
		if res := pickPermissionResult(req.Options, acp.PermissionAllowAlways, acp.PermissionAllowOnce); res.Outcome.Outcome == "selected" {
			a.mu.Unlock()
			return res, nil
		}
	}
	timeoutSec := a.cfg.NativeAgent.EffectivePermissionTimeoutSec()
	if !a.isNative {
		if agCfg, ok := a.cfg.Agents[a.agentID]; ok {
			timeoutSec = agCfg.EffectivePermissionTimeoutSec()
		}
	}
	a.seq++
	perm := &PendingPermission{
		ID:         fmt.Sprintf("perm-%d", a.seq),
		AgentName:  a.agentName,
		ToolName:   toolName,
		Title:      title,
		Detail:     detail,
		FullDetail: fullDetail,
		Risk:       risk,
		Options:    append([]acp.PermissionOption(nil), req.Options...),
		CreatedAt:  time.Now(),
		ruleKey:    ruleKey,
		respCh:     make(chan acp.RequestPermissionResult, 1),
	}
	a.permissions = append(a.permissions, perm)
	a.mu.Unlock()
	a.emitNotify()
	a.emitMuxEvent("agent.permission", title)

	waitCtx := ctx
	var cancelTimeout context.CancelFunc
	if timeoutSec > 0 {
		waitCtx, cancelTimeout = context.WithTimeout(ctx, time.Duration(timeoutSec)*time.Second)
		defer cancelTimeout()
	}

	select {
	case res := <-perm.respCh:
		return res, nil
	case <-waitCtx.Done():
		a.mu.Lock()
		for i, p := range a.permissions {
			if p == perm {
				a.permissions = append(a.permissions[:i], a.permissions[i+1:]...)
				break
			}
		}
		a.mu.Unlock()
		if errors.Is(waitCtx.Err(), context.DeadlineExceeded) {
			a.AppendSystem(fmt.Sprintf("Permission timed out after %ds: %s", timeoutSec, title))
		}
		a.emitNotify()
		return acp.CancelledPermissionResult(), waitCtx.Err()
	}
}

func permissionRuleKey(toolName, title, rawInput string) string {
	return permissionRuleKeyForCall("", toolName, title, rawInput)
}

func permissionRuleKeyForCall(toolCallID, toolName, title, rawInput string) string {
	tn := strings.TrimSpace(toolName)
	tl := strings.TrimSpace(title)
	// MCP "Allow always (this MCP tool)" scopes to the MCP server/tool identity
	// rather than exact JSON arguments so subsequent calls with different args match.
	if strings.HasPrefix(tl, "MCP ") || strings.HasPrefix(strings.TrimSpace(toolCallID), "mcp-") {
		if tn == "" && tl == "" {
			return ""
		}
		return "mcp|" + tn + "|" + tl
	}
	key := tn + "|" + tl + "|" + strings.TrimSpace(rawInput)
	if key == "||" {
		return ""
	}
	return key
}

func (a *AgentController) cancelAllPermissionsLocked() {
	for _, p := range a.permissions {
		p.Resolve(acp.CancelledPermissionResult())
	}
	a.permissions = nil
}

// AutoVerify returns the active post-edit verification policy for this agent.
func (a *AgentController) AutoVerify() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cfg.NativeAgent.EffectiveAutoVerify()
}

// SetAutoVerify updates the post-edit verification policy for the active native session.
func (a *AgentController) SetAutoVerify(policy string) error {
	norm, ok := config.NormalizeAutoVerify(policy)
	if !ok || norm == "" {
		return fmt.Errorf("invalid verify policy %q (expected off|on_failure|always)", policy)
	}
	a.mu.Lock()
	a.cfg.NativeAgent.AutoVerify = norm
	prevVer := a.cfgVersion
	a.cfgVersion++
	native, _ := a.runner.(*nativeRunner)
	if native != nil && a.appliedCfgVersion == prevVer {
		a.appliedCfgVersion = a.cfgVersion
	}
	a.mu.Unlock()
	if native != nil {
		native.sess.SetAutoVerify(norm)
	}
	a.emitNotify()
	return nil
}

// SetReasoningEffort updates reasoning effort for the native session.
func (a *AgentController) SetReasoningEffort(effort string) error {
	norm, ok := config.NormalizeReasoningEffort(effort)
	if !ok {
		return fmt.Errorf("invalid reasoning effort %q (expected off|low|medium|high|max)", effort)
	}
	a.mu.Lock()
	a.reasoningEffort = norm
	a.cfg.NativeAgent.ReasoningEffort = norm
	prevVer := a.cfgVersion
	a.cfgVersion++
	native, _ := a.runner.(*nativeRunner)
	if native != nil && a.appliedCfgVersion == prevVer {
		a.appliedCfgVersion = a.cfgVersion
	}
	a.mu.Unlock()
	if native != nil {
		native.sess.SetReasoningEffort(norm)
	}
	a.emitNotify()
	return nil
}

// SetThinkingDisplay updates thinking display policy and refreshes non-manual items.
func (a *AgentController) SetThinkingDisplay(mode string) error {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if !config.ValidThinkingDisplay(mode) {
		return fmt.Errorf("invalid thinking display %q (expected stream_collapse|expanded|collapsed|hidden)", mode)
	}
	if mode == "" {
		mode = config.ThinkingDisplayStreamCollapse
	}
	a.mu.Lock()
	a.cfg.NativeAgent.UI.ThinkingDisplay = mode
	for i := range a.items {
		it := &a.items[i]
		if it.Kind != ItemThinking || it.Manual {
			continue
		}
		if it.Finished {
			it.Collapsed = mode != config.ThinkingDisplayExpanded
		} else {
			it.Collapsed = mode == config.ThinkingDisplayCollapsed
		}
	}
	a.mu.Unlock()
	a.emitNotify()
	return nil
}

// ToggleLatestThinking toggles the most recent thinking block, falling back to the last tool item.
func (a *AgentController) ToggleLatestThinking() bool {
	a.mu.Lock()
	toggled := false
	for i := len(a.items) - 1; i >= 0; i-- {
		if a.items[i].Kind == ItemThinking {
			a.items[i].Manual = true
			a.items[i].Collapsed = !a.items[i].Collapsed
			toggled = true
			break
		}
	}
	if !toggled {
		for i := len(a.items) - 1; i >= 0; i-- {
			if a.items[i].Kind == ItemToolCall {
				a.items[i].Manual = true
				a.items[i].Collapsed = !a.items[i].Collapsed
				toggled = true
				break
			}
		}
	}
	a.mu.Unlock()
	if toggled {
		a.emitNotify()
	}
	return toggled
}

// ToggleAllThinking expands all thinking blocks if any are collapsed, otherwise collapses all.
func (a *AgentController) ToggleAllThinking() (expanded bool, count int) {
	a.mu.Lock()
	anyCollapsed := false
	for _, it := range a.items {
		if it.Kind == ItemThinking {
			count++
			if it.Collapsed {
				anyCollapsed = true
			}
		}
	}
	if count > 0 {
		expanded = anyCollapsed
		for i := range a.items {
			if a.items[i].Kind == ItemThinking {
				a.items[i].Manual = true
				a.items[i].Collapsed = !expanded
			}
		}
	}
	a.mu.Unlock()
	if count > 0 {
		a.emitNotify()
	}
	return expanded, count
}

func (a *AgentController) finishOpenThinkingLocked(ui config.AgentUIConfig) {
	for i := range a.items {
		it := &a.items[i]
		if it.Kind == ItemThinking && !it.Finished {
			it.Finished = true
			if it.DurationMs == 0 && !it.CreatedAt.IsZero() {
				it.DurationMs = time.Since(it.CreatedAt).Milliseconds()
			}
			if !it.Manual {
				it.Collapsed = ui.EffectiveThinkingDisplay() != config.ThinkingDisplayExpanded
			}
		}
	}
}

// SlashCommand describes one discoverable slash command for TUI autocomplete.
type SlashCommand struct {
	Name        string
	Description string
}

// AvailableSlashCommands returns Harness commands, discovered skills, and MCP prompts.
func (a *AgentController) AvailableSlashCommands() []SlashCommand {
	a.mu.RLock()
	isNative := a.isNative
	native, _ := a.runner.(*nativeRunner)
	a.mu.RUnlock()
	if !isNative {
		return nil
	}
	var out []SlashCommand
	for _, c := range harness.AvailableCommands() {
		out = append(out, SlashCommand{Name: "/" + c.Name, Description: c.Description})
	}
	if native != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		defer cancel()
		for _, sk := range native.sess.Skills(ctx) {
			if sk.Disabled {
				continue
			}
			desc := sk.Description
			if desc == "" {
				desc = "Invoke skill " + sk.ID
			}
			out = append(out, SlashCommand{Name: "/" + sk.ID, Description: "[skill] " + desc})
		}
		for _, pr := range native.sess.MCPPrompts() {
			desc := pr.Description
			if desc == "" {
				desc = "MCP prompt from " + pr.ServerID
			}
			out = append(out, SlashCommand{Name: fmt.Sprintf("/mcp:%s:%s", pr.ServerID, pr.Name), Description: "[mcp] " + desc})
		}
	}
	return out
}

// ListSessions returns saved Native Agent sessions for this workspace (newest first).
func (a *AgentController) ListSessions(limit int) ([]harness.SessionSummary, error) {
	a.mu.RLock()
	root := a.root
	a.mu.RUnlock()
	return harness.ListWorkspaceSessions("", root, limit)
}

// SearchSessions performs full-text search across saved Native Agent sessions
// in this workspace (or across all workspaces when opts.AllWorkspaces is true).
func (a *AgentController) SearchSessions(opts harness.SessionSearchOptions) ([]harness.SessionSearchHit, error) {
	if !opts.AllWorkspaces && strings.TrimSpace(opts.WorkspaceKey) == "" {
		a.mu.RLock()
		opts.WorkspaceKey = a.root
		a.mu.RUnlock()
	}
	return harness.SearchSessions(opts)
}

// ResumeSession switches this Agent controller (Native or external ACP) to a
// previously saved session ID. The previous active runner is kept intact until
// the target session initializes cleanly, and concurrent lifecycle operations
// are gated while the switch is in flight.
func (a *AgentController) ResumeSession(sessionID string) error {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return fmt.Errorf("empty session ID")
	}
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return fmt.Errorf("agent controller is closed")
	}
	if a.turnActive {
		a.mu.Unlock()
		return fmt.Errorf("wait for the active turn before switching sessions")
	}
	if a.switching {
		a.mu.Unlock()
		return fmt.Errorf("session switch already in progress")
	}
	a.switching = true
	root := a.root
	a.mu.Unlock()

	clearedSwitching := false
	defer func() {
		if !clearedSwitching {
			a.mu.Lock()
			a.switching = false
			a.mu.Unlock()
		}
	}()

	exists, err := harness.SessionExists("", root, sessionID)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("session %q not found", sessionID)
	}

	// Initialize the replacement runner BEFORE touching or closing the current
	// runner so a failed resume leaves the previous session completely intact.
	init, err := a.initNativeRunnerWithSession(sessionID)
	if err != nil {
		return err
	}
	lineage := init.runner.sess.Store().ActiveLineageNodes()

	installed := a.installNativeRunner(context.Background(), init, func(nr *nativeRunner) {
		a.switching = false
		clearedSwitching = true
		a.isNative = true
		a.agentID, a.agentName = config.NativeAgentID, config.NativeAgentID
		a.mode = nr.sess.Mode()
		a.resetUsageLocked()
		a.items = nil
		a.draft = ""
		a.allowedRules = map[string]bool{}
		a.state = "ready"
		a.lastError = ""
		a.replayLineageLocked(lineage)
		a.appendSystemLocked("Resumed session " + sessionID)
		tot, _, _ := nr.sess.Telemetry()
		a.inputTokens = tot.TotalPromptTokens()
		a.cacheReadTokens = tot.CacheReadTokens
		a.cacheWriteTokens = tot.CacheWriteTokens
		a.outputTokens = tot.OutputTokens
		a.costUSD = tot.EstimatedCostUSD()
		a.lastPrompt, a.lastCacheRead, a.contextWindow, a.promptEstimated = nr.sess.PromptTelemetry()
	})
	if !installed {
		return fmt.Errorf("agent controller is closed")
	}
	a.emitNotify()
	return nil
}

// replayLineageLocked populates a.items from a session store's active lineage nodes.
func (a *AgentController) replayLineageLocked(lineage []harness.SessionNode) {
	toolIdxByCallID := make(map[string]int)
	replayMsg := func(msg llm.Message, ts time.Time) {
		switch msg.Role {
		case llm.RoleUser:
			if text := harness.ExtractUserPromptText(msg.Parts); strings.TrimSpace(text) != "" {
				a.appendItemLocked(TranscriptItem{Kind: ItemUser, Text: text, CreatedAt: ts})
			}
		case llm.RoleAssistant:
			for _, p := range msg.Parts {
				switch p.Type {
				case "thinking":
					if p.Text != "" {
						a.appendItemLocked(TranscriptItem{Kind: ItemThinking, Text: p.Text, Finished: true, Collapsed: true, CreatedAt: ts})
					}
				case "redacted_thinking":
					a.appendItemLocked(TranscriptItem{Kind: ItemThinking, Text: "[Encrypted reasoning (redacted)]", Finished: true, Collapsed: true, CreatedAt: ts})
				case "text":
					if p.Text != "" {
						a.appendItemLocked(TranscriptItem{Kind: ItemAssistant, Text: p.Text, Finished: true, CreatedAt: ts})
					}
				case "tool_use":
					args := ""
					if a.cfg.NativeAgent.UI.EffectiveShowToolArgs() && len(p.Input) > 0 {
						args = boundedDetail(string(p.Input))
					}
					title := FormatToolTitleFromInput(p.ToolName, p.Input, a.root)
					idx := len(a.items)
					a.appendItemLocked(TranscriptItem{
						Kind:       ItemToolCall,
						ID:         p.ToolCallID,
						ToolName:   p.ToolName,
						Title:      title,
						Args:       args,
						ToolStatus: "done",
						Collapsed:  true,
						CreatedAt:  ts,
					})
					if p.ToolCallID != "" {
						toolIdxByCallID[p.ToolCallID] = idx
					}
				}
			}
		case llm.RoleTool:
			for _, p := range msg.Parts {
				if p.Type != "tool_result" {
					continue
				}
				st := "done"
				if p.IsError {
					st = "failed"
				}
				toolName := p.ToolName
				if idx, ok := toolIdxByCallID[p.ToolCallID]; ok && idx < len(a.items) {
					if toolName == "" {
						toolName = a.items[idx].ToolName
					}
					summary, cleanDetail := SummarizeToolResult(toolName, p.Text, "", nil, p.IsError)
					a.items[idx].ToolStatus = st
					a.items[idx].Summary = summary
					a.items[idx].Detail = boundedDetail(cleanDetail)
					if p.IsError {
						a.items[idx].Collapsed = false
					}
				} else {
					title := toolName
					if title == "" {
						title = "Tool"
					}
					summary, cleanDetail := SummarizeToolResult(toolName, p.Text, "", nil, p.IsError)
					a.appendItemLocked(TranscriptItem{
						Kind:       ItemToolCall,
						ID:         p.ToolCallID,
						ToolName:   toolName,
						Title:      NormalizeToolTitle(toolName, title, nil, a.root, p.IsError),
						Summary:    summary,
						Detail:     boundedDetail(cleanDetail),
						ToolStatus: st,
						Collapsed:  !p.IsError,
						CreatedAt:  ts,
					})
				}
			}
		}
	}
	for _, node := range lineage {
		switch node.Kind {
		case harness.NodeCompaction:
			if strings.TrimSpace(node.Summary) != "" {
				a.appendItemLocked(TranscriptItem{
					Kind:      ItemSystem,
					Text:      "Context compacted:\n" + node.Summary,
					CreatedAt: node.Timestamp,
				})
			}
			for _, tm := range node.PreservedTail {
				replayMsg(tm, node.Timestamp)
			}
		case harness.NodeMessage:
			if node.Message != nil {
				replayMsg(*node.Message, node.Timestamp)
			}
		case harness.NodeCheckpoint:
			if node.CheckpointID != "" {
				label := strings.TrimSpace(node.Label)
				if label != "" {
					a.appendItemLocked(TranscriptItem{Kind: ItemSystem, Text: fmt.Sprintf("Checkpoint %s (%s)", node.CheckpointID, label), CreatedAt: node.Timestamp})
				} else {
					a.appendItemLocked(TranscriptItem{Kind: ItemSystem, Text: "Checkpoint " + node.CheckpointID, CreatedAt: node.Timestamp})
				}
			}
		}
	}
}

// ToggleLatestCollapse toggles collapsed state on the last thinking/tool item.
func (a *AgentController) ToggleLatestCollapse() { a.ToggleItem("") }
func (a *AgentController) ToggleItem(id string) {
	a.mu.Lock()
	for i := len(a.items) - 1; i >= 0; i-- {
		if (id == "" || a.items[i].ID == id) && (a.items[i].Kind == ItemThinking || a.items[i].Kind == ItemToolCall) {
			a.items[i].Manual = true
			a.items[i].Collapsed = !a.items[i].Collapsed
			break
		}
	}
	a.mu.Unlock()
	a.emitNotify()
}

func (a *AgentController) AppendSystem(msg string) {
	a.mu.Lock()
	a.appendSystemLocked(msg)
	a.mu.Unlock()
	a.emitNotify()
}

func (a *AgentController) appendSystemLocked(msg string) {
	a.appendItemLocked(TranscriptItem{
		Kind:      ItemSystem,
		Text:      msg,
		CreatedAt: time.Now(),
	})
}

func (a *AgentController) appendItemLocked(it TranscriptItem) {
	a.seq++
	if it.ID == "" {
		it.ID = fmt.Sprintf("msg-%d", a.seq)
	}
	a.items = append(a.items, it)
}

func (a *AgentController) appendDeltaLocked(kind ItemKind, text, stepID string) {
	if text == "" {
		return
	}
	if n := len(a.items); n > 0 && a.items[n-1].Kind == kind && a.items[n-1].StepID == stepID && !a.items[n-1].Finished {
		a.items[n-1].Text += text
		return
	}
	a.appendItemLocked(TranscriptItem{
		Kind:      kind,
		StepID:    stepID,
		Text:      text,
		Collapsed: kind == ItemThinking,
		CreatedAt: time.Now(),
	})
}

func (a *AgentController) upsertToolCallLocked(id, name, title, status, detail string, durMs int64) *TranscriptItem {
	for i := len(a.items) - 1; i >= 0; i-- {
		if a.items[i].Kind == ItemToolCall && a.items[i].ID == id && id != "" {
			if title != "" {
				a.items[i].Title = title
			}
			if name != "" {
				a.items[i].ToolName = name
			}
			if status != "" {
				a.items[i].ToolStatus = status
			}
			if detail != "" {
				a.items[i].Detail = detail
			}
			if durMs > 0 {
				a.items[i].DurationMs = durMs
			}
			return &a.items[i]
		}
	}
	a.appendItemLocked(TranscriptItem{
		ID:         id,
		Kind:       ItemToolCall,
		ToolName:   name,
		Title:      title,
		ToolStatus: status,
		Detail:     detail,
		DurationMs: durMs,
		Collapsed:  true,
		CreatedAt:  time.Now(),
	})
	return &a.items[len(a.items)-1]
}

func (a *AgentController) modelLabelLocked() string {
	if a.model != "" {
		return a.model
	}
	if a.providerID != "" {
		return a.providerID
	}
	return "unconfigured"
}

// RenderPlainText returns a clean text transcript for `dodo mux capture` on an Agent pane.
func (a *AgentController) RenderPlainText() string {
	snap := a.Snapshot()
	var b strings.Builder
	fmt.Fprintf(&b, "Agent: %s", snap.AgentName)
	if snap.Model != "" {
		fmt.Fprintf(&b, " (%s)", snap.Model)
	}
	if snap.Mode != "" {
		fmt.Fprintf(&b, " [%s]", snap.Mode)
	}
	fmt.Fprintf(&b, " state=%s\n", snap.State)
	for _, it := range snap.Items {
		switch it.Kind {
		case ItemUser:
			fmt.Fprintf(&b, "\n> %s\n", it.Text)
		case ItemAssistant:
			fmt.Fprintf(&b, "\n%s\n", it.Text)
		case ItemToolCall:
			lbl := it.Title
			if lbl == "" {
				lbl = it.ToolName
			}
			fmt.Fprintf(&b, "[tool:%s %s]\n", lbl, it.ToolStatus)
		case ItemSystem:
			fmt.Fprintf(&b, "-- %s\n", it.Text)
		case ItemError:
			fmt.Fprintf(&b, "ERROR: %s\n", it.Text)
		}
	}
	for _, p := range snap.Permissions {
		fmt.Fprintf(&b, "\n[PENDING PERMISSION %s] %s\n", p.ID, p.Title)
	}
	return b.String()
}

func (a *AgentController) Close() {
	a.mu.Lock()
	a.closed = true
	if a.cancel != nil {
		a.cancel()
	}
	r := a.runner
	a.runner = nil
	a.mcpStatuses = nil
	a.cancelAllPermissionsLocked()
	a.mu.Unlock()
	if r != nil {
		r.Close()
	}
}
