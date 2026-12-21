package core

import (
	"context"
	"errors"
	"fmt"
	"image/color"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"dodo/internal/agent/tools"
	"dodo/internal/config"
	"dodo/internal/daemon"
	gitservice "dodo/internal/git"
	"dodo/internal/inbox"
	"dodo/internal/terminal"
	"dodo/internal/toolpath"
	"dodo/internal/workspace"
	uv "github.com/charmbracelet/ultraviolet"
)

// DefaultTerminalDrainBytes bounds each coalesced PTY drain slice so bursty
// terminal output cannot starve UI input or rendering.
const DefaultTerminalDrainBytes = 64 * 1024

// TerminalTab represents one live PTY session inside a Terminal pane.
type TerminalTab struct {
	ID            int
	Title         string
	CustomTitle   bool
	Dir           string
	VTMu          sync.Mutex
	Session       *terminal.Session
	Exited        bool
	ExitCode      int
	ExitErr       error
	Scroll        int // lines scrolled up into scrollback (0 = live bottom)
	UnreadAlert   atomic.Bool
	startingAt    time.Time // protected by VTMu
	pendingInput  []startupInput
	pendingBytes  int
	inputOverflow bool

	wsID    int
	wsTabID int
	paneID  int
}

type startupInput struct {
	key   uv.Key
	paste string
}

func (i startupInput) send(s *terminal.Session) {
	if i.paste != "" {
		s.Paste(i.paste)
	} else {
		s.Key(i.key)
	}
}

// StartingAtLocked returns zero unless the shell is starting. Caller holds VTMu.
func (t *TerminalTab) StartingAtLocked() time.Time { return t.startingAt }

// SendInputLocked preserves ordering across startup. Discard the entire pending
// batch on overflow so Enter cannot submit a partially buffered command.
// Caller holds VTMu. A non-empty paste takes precedence over key.
func (t *TerminalTab) SendInputLocked(key uv.Key, paste string) bool {
	if t.Exited {
		return false
	}
	in := startupInput{key, paste}
	if t.Session != nil {
		in.send(t.Session)
		return true
	}
	if t.startingAt.IsZero() || t.inputOverflow {
		return false
	}
	if len(t.pendingInput) >= 128 || t.pendingBytes+len(paste)+len(key.Text) > 1<<20 {
		t.pendingInput = nil
		t.inputOverflow = true
		return false
	}
	t.pendingBytes += len(paste) + len(key.Text)
	t.pendingInput = append(t.pendingInput, in)
	return true
}

// ActiveSession returns a thread-safe snapshot of the tab's terminal session.
func (t *TerminalTab) ActiveSession() *terminal.Session {
	if t == nil {
		return nil
	}
	t.VTMu.Lock()
	sess := t.Session
	t.VTMu.Unlock()
	return sess
}

// IsExited reports whether the terminal tab's process has exited.
func (t *TerminalTab) IsExited() bool {
	if t == nil {
		return true
	}
	t.VTMu.Lock()
	exited := t.Exited
	t.VTMu.Unlock()
	return exited
}

// ExitStatus returns a thread-safe snapshot of the tab's exit state.
func (t *TerminalTab) ExitStatus() (exited bool, code int, err error) {
	if t == nil {
		return true, 0, nil
	}
	t.VTMu.Lock()
	exited, code, err = t.Exited, t.ExitCode, t.ExitErr
	t.VTMu.Unlock()
	return exited, code, err
}

// SetExited records process exit state under VTMu.
func (t *TerminalTab) SetExited(code int, err error) {
	if t == nil {
		return
	}
	t.VTMu.Lock()
	t.Exited = true
	t.ExitCode = code
	t.ExitErr = err
	t.VTMu.Unlock()
}

// TitleSnapshot returns a thread-safe snapshot of the tab's title and whether
// it is a user-assigned custom title.
func (t *TerminalTab) TitleSnapshot() (title string, custom bool) {
	if t == nil {
		return "", false
	}
	t.VTMu.Lock()
	title, custom = t.Title, t.CustomTitle
	t.VTMu.Unlock()
	return title, custom
}

// SetTitleState updates the tab's title and CustomTitle flag under VTMu.
func (t *TerminalTab) SetTitleState(title string, custom bool) {
	if t == nil {
		return
	}
	t.VTMu.Lock()
	t.Title = title
	t.CustomTitle = custom
	t.VTMu.Unlock()
}

type terminalStart struct {
	ws   *Workspace
	pane *Pane
	tab  *TerminalTab
	run  func(context.Context)
}

type terminalSpawnOpts struct {
	program        string
	programArgs    []string
	cleanupProgram func()
	interactive    bool
	startQueue     *[]terminalStart
	Dir            string
	Title          string
	Cmd            string
	DirectCmd      bool
	ExtraEnv       []string
	PresetPaneID   int
	PresetUID      string
}

func shellDirectCommandArgs(shell, cmd string) []string {
	base := strings.ToLower(strings.TrimSuffix(filepath.Base(strings.TrimSpace(shell)), ".exe"))
	base = strings.TrimPrefix(base, "-")
	switch base {
	case "cmd":
		return []string{"/C", cmd}
	case "pwsh", "powershell":
		return []string{"-NoLogo", "-Command", cmd}
	case "fish":
		return []string{"-l", "-c", cmd}
	case "zsh", "bash":
		return []string{"-lc", cmd}
	default:
		return []string{"-c", cmd}
	}
}

func staleAgentHook(ext *ExternalAgentStatus, insp terminal.Inspection, before time.Time) bool {
	if insp.Agent == "" || ext.UpdatedAt.After(before) {
		return false
	}
	switch ext.State {
	case "completed", "idle", "error":
		id, err := config.NormalizeHookAgentID(ext.Agent)
		return err == nil && id != insp.Agent
	}
	return false
}

// DetectedTerminalAgent holds the latest background-inspected foreground
// process and AI CLI agent metadata for a PaneTerminal.
type DetectedTerminalAgent struct {
	CompletedAt   time.Time                  // inferred end of a hookless Codex turn
	Agent         string                     // canonical agent id, e.g. "claude", "codex", "agy", "opencode", "pi", "omp", "grok"
	AgentName     string                     // human display name, e.g. "Claude", "codex", "agy"
	Foreground    string                     // foreground command binary name when non-idle
	Running       bool                       // true when actively executing (streaming output / progress / non-agent cmd)
	CommandActive bool                       // true when a foreground child process is alive (!shellIdle)
	ScreenState   *terminal.ScreenAgentState // heuristic approval/confirmation prompt detected from viewport bottom lines
	UpdatedAt     time.Time                  // time of last inspection
}

// CodexRunning is a display fallback when no lifecycle hook has arrived.
func (d *DetectedTerminalAgent) CodexRunning() bool {
	return d != nil && d.Agent == "codex" && d.CommandActive && d.Running && !d.IsScreenBlocked()
}

// Keep inferred completion separate from hook events and clear it on new activity.
func (d *DetectedTerminalAgent) trackCodexCompletion(prev *DetectedTerminalAgent, interrupt, lastActivity time.Time) {
	if d.Agent != "codex" || !d.CommandActive || d.Running || d.IsScreenBlocked() || prev == nil || prev.Agent != d.Agent || !prev.CommandActive || interrupt.After(prev.UpdatedAt) {
		return
	}
	if prev.CodexRunning() {
		if !interrupt.IsZero() && !lastActivity.After(interrupt) {
			return
		}
		d.CompletedAt = d.UpdatedAt
	} else {
		d.CompletedAt = prev.CompletedAt
	}
}

func (d *DetectedTerminalAgent) CodexDone() bool {
	return d != nil && d.Agent == "codex" && d.CommandActive && !d.Running && !d.IsScreenBlocked() && !d.CompletedAt.IsZero()
}

// IsScreenBlocked reports whether the detected terminal state indicates an
// active screen-classified interactive approval/confirmation prompt.
func (d *DetectedTerminalAgent) IsScreenBlocked() bool {
	return d != nil && d.ScreenState != nil && d.ScreenState.State == "blocked"
}

// paneBlockStatus returns the unified blocked/approval state for any pane,
// strictly prioritizing Native > Hook > Screen signals.
func paneBlockStatus(p *Pane) (blocked bool, source, kind, summary, agentName, permID string) {
	if p == nil {
		return false, "", "", "", "", ""
	}
	if p.Agent != nil {
		snap := p.Agent.summary()
		if len(snap.Permissions) > 0 {
			perm := snap.Permissions[0]
			return true, "native", "permission", perm.Title, snap.AgentName, perm.ID
		}
	}
	if ext := p.ExternalAgentStatus(); ext != nil && ext.State == "permission" {
		msg := strings.TrimSpace(ext.Message)
		if msg == "" {
			msg = ext.Agent + " waiting for approval"
		}
		return true, "hook", "permission", msg, ext.Agent, fmt.Sprintf("ext-perm-%d", p.ID)
	}
	if det := p.DetectedAgentStatus(); det.IsScreenBlocked() {
		ss := det.ScreenState
		ag := det.AgentName
		if ag == "" {
			ag = det.Agent
		}
		if ag == "" {
			ag = det.Foreground
		}
		if ag == "" {
			ag = "terminal"
		}
		msg := strings.TrimSpace(ss.PromptLine)
		if msg == "" {
			msg = ag + " waiting for confirmation"
		}
		k := ss.Kind
		if k == "" {
			k = "permission"
		}
		return true, "screen", k, msg, ag, fmt.Sprintf("screen-block-%d", p.ID)
	}
	return false, "", "", "", "", ""
}

// Pane is one leaf view inside a workspace tab's BSP layout.
type Pane struct {
	ID           int
	UID          string // opaque persistent pane UID, e.g. "pn_9f2a8c1b"
	Kind         PaneKind
	GroupID      string // optional active group ID for PaneGroup
	OwnerGroupID string // group ID that spawned this member pane (used for persistent Hide button)
	CustomTitle  string // optional user-assigned pane title (empty = auto)
	Agent        *AgentController
	Files        *FilesController
	tab          *WorkspaceTab

	// Terminal pane state (1..N tabs).
	Terms     []*TerminalTab
	ActiveTab int
	NextTabID int

	// Live external CLI agent telemetry reported via `dodo hook` / `dodo mux hook`.
	// Accessed concurrently by daemon RPC/PTY callbacks and the TUI render loop.
	externalAgent atomic.Pointer[ExternalAgentStatus]

	// Consecutive tool failure count for the current turn (guarded by WorkspaceManager.mu).
	toolFailureStreak int

	// Live foreground process / CLI agent detection from background PTY inspection.
	detectedAgent atomic.Pointer[DetectedTerminalAgent]

	// Cached last layout rect for mouse hits and mux capture/resize.
	Rect     Rect
	BodyRect Rect
}

// ExternalAgentStatus returns a thread-safe snapshot of the pane's external CLI
// agent telemetry (or nil when none is active).
func (p *Pane) ExternalAgentStatus() *ExternalAgentStatus {
	if p == nil {
		return nil
	}
	return p.externalAgent.Load()
}

// SetExternalAgent atomically replaces the pane's external CLI agent status.
// Callers must pass an immutable *ExternalAgentStatus (or nil to clear).
func (p *Pane) SetExternalAgent(st *ExternalAgentStatus) {
	if p == nil {
		return
	}
	p.externalAgent.Store(st)
}

// CompareAndSetExternalAgent atomically replaces the pane's external CLI agent
// status only if it still equals expected, preventing background polling from
// clobbering concurrent hook updates.
func (p *Pane) CompareAndSetExternalAgent(expected, next *ExternalAgentStatus) bool {
	if p == nil {
		return false
	}
	return p.externalAgent.CompareAndSwap(expected, next)
}

// DetectedAgentStatus returns a thread-safe snapshot of the pane's detected
// foreground CLI agent / command state (or nil when idle at shell prompt).
func (p *Pane) DetectedAgentStatus() *DetectedTerminalAgent {
	if p == nil {
		return nil
	}
	return p.detectedAgent.Load()
}

// SetDetectedAgent atomically replaces the pane's detected terminal agent state.
func (p *Pane) SetDetectedAgent(st *DetectedTerminalAgent) {
	if p == nil {
		return
	}
	p.detectedAgent.Store(st)
}

// WorkspaceTab owns one split layout and remembers its focus and zoom.
type WorkspaceTab struct {
	ID           int
	UID          string // opaque persistent tab UID, e.g. "tb_3d7e10a4"
	Title        string // user-assigned name; empty means auto
	Layout       *LayoutNode
	ActivePaneID int
	ZoomedPaneID int
	SyncInput    bool // broadcast terminal input across all visible terminal panes in this tab
	// Hidden panes keep their resources alive while out of the layout.
	Hidden []*HiddenPane
}

func (p *Pane) ActiveTerminal() *TerminalTab {
	if p == nil || len(p.Terms) == 0 {
		return nil
	}
	idx := p.ActiveTab
	if idx < 0 || idx >= len(p.Terms) {
		idx = 0
	}
	return p.Terms[idx]
}

// Workspace represents one isolated development workspace (either sharing the main
// repository root or running in its own Git Worktree & branch).
type Workspace struct {
	ID         int
	UID        string // opaque persistent workspace UID, e.g. "ws_a1b2c3d4"
	Title      string
	Root       string
	IsWorktree bool
	Branch     string
	BaseRef    string
	Panes      map[int]*Pane

	*WorkspaceTab // active tab
	tabs          []*WorkspaceTab
	nextTabID     int
	Floating      *FloatingPane

	// Thread-safe worktree copy/setup lifecycle telemetry.
	setupStatus atomic.Pointer[WorktreeSetupStatus]

	Review *ReviewController
	Files  *FilesController
}

// ScopeRef returns the canonical workspace handle (e.g. "w1").
func (ws *Workspace) ScopeRef() string {
	if ws == nil {
		return ""
	}
	return WorkspaceRef(ws.ID)
}

// ScopeRef returns the canonical tab handle within wsID (e.g. "w1:t2").
func (tab *WorkspaceTab) ScopeRef(wsID int) string {
	if tab == nil {
		return ""
	}
	return TabRef(wsID, tab.ID)
}

// ScopeRef returns the canonical pane handle within wsID (e.g. "w1:t2:p5").
func (p *Pane) ScopeRef(wsID int) string {
	if p == nil || p.tab == nil {
		return ""
	}
	return PaneRef(wsID, p.tab.ID, p.ID)
}

// SetupStatus returns a thread-safe snapshot of the workspace's worktree
// copy/setup lifecycle state, or nil if none has run.
func (ws *Workspace) SetupStatus() *WorktreeSetupStatus {
	if ws == nil {
		return nil
	}
	return ws.setupStatus.Load()
}

// SetSetupStatus atomically updates the workspace's worktree setup status.
func (ws *Workspace) SetSetupStatus(st *WorktreeSetupStatus) {
	if ws == nil {
		return
	}
	ws.setupStatus.Store(st)
}

func (ws *Workspace) DisplayTitle() string {
	if ws == nil {
		return "main"
	}
	if t := strings.TrimSpace(ws.Title); t != "" {
		return t
	}
	if ws.IsWorktree && strings.TrimSpace(ws.Branch) != "" {
		return strings.TrimPrefix(ws.Branch, "dodo/")
	}
	base := filepath.Base(strings.TrimSpace(ws.Root))
	if base != "" && base != "." && base != "/" {
		return base
	}
	return fmt.Sprintf("ws-%d", ws.ID)
}

func (ws *Workspace) ActivePane() *Pane {
	if ws == nil {
		return nil
	}
	if p := ws.Panes[ws.ActivePaneID]; p != nil {
		return p
	}
	for _, id := range ws.Layout.LeafIDs() {
		if p := ws.Panes[id]; p != nil {
			ws.ActivePaneID = id
			return p
		}
	}
	return nil
}

func (ws *Workspace) FindPaneByKind(kind PaneKind) *Pane {
	if ws == nil {
		return nil
	}
	for _, id := range ws.Layout.LeafIDs() {
		if p := ws.Panes[id]; p != nil && p.Kind == kind {
			return p
		}
	}
	return nil
}

// FindPaneByKindAny searches active tab visible panes, then active tab hidden
// panes, then all other tabs (visible then hidden) in this workspace.
func (ws *Workspace) FindPaneByKindAny(kind PaneKind) *Pane {
	if ws == nil {
		return nil
	}
	if p := ws.FindPaneByKind(kind); p != nil {
		return p
	}
	if ws.WorkspaceTab != nil {
		if idx := ws.WorkspaceTab.hiddenIndexByKind(kind); idx >= 0 {
			if p := ws.Panes[ws.WorkspaceTab.Hidden[idx].PaneID]; p != nil {
				return p
			}
		}
	}
	for _, tab := range ws.tabs {
		if tab == ws.WorkspaceTab {
			continue
		}
		for _, id := range tab.allPaneIDs() {
			if p := ws.Panes[id]; p != nil && p.Kind == kind {
				return p
			}
		}
	}
	return nil
}

func (ws *Workspace) PrimaryAgent() *AgentController {
	if p := ws.FindPaneByKind(PaneAgent); p != nil {
		return p.Agent
	}
	return nil
}

// WorkspaceStatus summarizes live activity for the left Workspace Rail.
type WorkspaceStatus struct {
	WorkspaceID  int
	Title        string
	Branch       string
	IsWorktree   bool
	Active       bool
	RunningCount int
	PermCount    int
	ReviewFiles  int
	PaneCount    int
	TabCount     int
	HasError     bool
	Tabs         []WorkspaceTabStatus
}

// GlobalStats aggregates live telemetry for the TopBar and daemon StateSnapshot.
type GlobalStats struct {
	Workspaces         int
	TotalPanes         int
	RunningAgents      int
	ActiveAgents       int
	Terminals          int
	PendingPermissions int
	PendingReviews     int
	UnreadInbox        int
}

// ManagerOptions configures a WorkspaceManager.
type ManagerOptions struct {
	Root            string
	Config          config.Config
	Backend         workspace.Backend
	DaemonID        string
	DaemonSock      string
	InboxPath       string // optional override for shared inbox JSONL persistence
	OnChange        func()
	OnClipboard     func(string)
	OnTermOutput    func() // optional lightweight terminal repaint hook (does not rewrite daemon metadata)
	OnTermClipboard func(text string)
	OnTermNotify    func(title, body string)
	OnTermProgress  func(p terminal.ProgressInfo)
	SkipTermPTY     bool // for lightweight unit tests that don't spawn a shell
}

// WorkspaceManager is the single source of truth for all workspaces, panes,
// agents, terminals, diff reviews, and file previews.
type WorkspaceManager struct {
	orch            orchestrationState
	groups          groupState
	mu              sync.RWMutex
	root            string
	cfg             config.Config
	backend         workspace.Backend
	daemonID        string
	daemonSock      string
	sessionPath     string
	snapshotSaveMu  sync.Mutex
	uiStateFn       func() *WorkbenchUIState
	onChange        func()
	onTermOutput    func()
	onTermClipboard func(string)
	onTermNotify    func(title, body string)
	onTermProgress  func(terminal.ProgressInfo)
	skipTermPTY     bool

	uiAttached    atomic.Bool
	drainOnce     sync.Once
	drainStopOnce sync.Once
	drainStarted  atomic.Bool
	drainClosed   atomic.Bool
	guiLaunch     guiLaunchCache
	drainCh       chan struct{}
	drainStop     chan struct{}
	drainDone     chan struct{}

	termEventOnce     sync.Once
	termEventStopOnce sync.Once
	termEventStarted  atomic.Bool
	termEventClosed   atomic.Bool
	termEventCh       chan func()
	termEventStop     chan struct{}
	termEventDone     chan struct{}

	workspaces     []*Workspace
	visibleViews   []TabViewRef
	switching      map[string]bool // checkout roots with a branch switch running
	activeWSID     int
	lastPaneID     int
	nextWSID       int
	nextPaneID     int
	events         *muxEventBus
	inbox          *inbox.Store
	injectCooldown time.Duration // defaults to inbox.DefaultInjectCooldown when <= 0
	// inboxOwnedPanes: pane addresses this process owned (see noteInboxPanes).
	inboxPanesMu    sync.Mutex
	inboxOwnedPanes map[string]bool

	// Tracked lifecycle context for background workspace tasks (e.g. initial
	// tree index scan) so Close() cancels and waits before closing backend.
	bgMu     sync.Mutex
	bgClosed bool
	bgCtx    context.Context
	bgCancel context.CancelFunc
	bgWG     sync.WaitGroup

	cbMu             sync.RWMutex
	onClipboard      func(string)
	onTermDataReady  func(*TerminalTab)
	onLastPaneExited func()

	termDrainOnce   sync.Once
	termDrainCh     chan struct{}
	termDrainStop   chan struct{}
	termDrainDone   chan struct{}
	termInspectStop chan struct{}
	termInspectDone chan struct{}
	closed          atomic.Bool
	structuralRev   atomic.Uint64
	psCache         psCacheState

	customTermTheme  bool
	customTermColors TerminalThemeColors
}

// TerminalThemeColors carries the resolved default foreground/background, ANSI
// 0-15 palette, and dark/light polarity synchronized into embedded PTYs.
type TerminalThemeColors struct {
	FG           color.Color
	BG           color.Color
	Palette      *[16]color.Color
	IsLight      bool
	IsLightKnown bool
}

func NewWorkspaceManager(opts ManagerOptions) *WorkspaceManager {
	root := opts.Root
	if root == "" {
		root, _ = os.Getwd()
	}
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	root = filepath.Clean(root)
	cfg := opts.Config
	if cfg.Shell == "" {
		cfg = config.Default()
	}
	backend := opts.Backend
	if backend == nil {
		backend = workspace.NewLocalBackendWithResolver(toolpath.NewResolver(cfg.ToolResolverConfig(opts.SkipTermPTY)))
	}
	inboxPath := strings.TrimSpace(opts.InboxPath)
	if inboxPath == "" && !opts.SkipTermPTY {
		cfgDir := ""
		if cfg.FilePath != "" {
			cfgDir = filepath.Dir(cfg.FilePath)
		}
		inboxPath = inbox.DefaultPath(cfgDir, root)
	}
	inboxStore, err := inbox.Open(inboxPath, inbox.DefaultMaxMessages)
	if err != nil {
		inboxStore, _ = inbox.Open("", inbox.DefaultMaxMessages)
	}
	bgCtx, bgCancel := context.WithCancel(context.Background())
	m := &WorkspaceManager{
		root:            root,
		cfg:             cfg,
		backend:         backend,
		daemonID:        opts.DaemonID,
		daemonSock:      opts.DaemonSock,
		onChange:        opts.OnChange,
		onClipboard:     opts.OnClipboard,
		onTermOutput:    opts.OnTermOutput,
		onTermClipboard: opts.OnTermClipboard,
		onTermNotify:    opts.OnTermNotify,
		onTermProgress:  opts.OnTermProgress,
		skipTermPTY:     opts.SkipTermPTY,
		drainCh:         make(chan struct{}, 1),
		drainStop:       make(chan struct{}),
		drainDone:       make(chan struct{}),
		termEventCh:     make(chan func(), 256),
		termEventStop:   make(chan struct{}),
		termEventDone:   make(chan struct{}),
		nextWSID:        1,
		nextPaneID:      1,
		events:          newMuxEventBus(),
		inbox:           inboxStore,
		bgCtx:           bgCtx,
		bgCancel:        bgCancel,
		termDrainCh:     make(chan struct{}, 1),
		termDrainStop:   make(chan struct{}),
		termDrainDone:   make(chan struct{}),
		termInspectStop: make(chan struct{}),
		termInspectDone: make(chan struct{}),
	}
	// Initialize workspace #1 on main repo root with a primary Agent pane.
	// The local workbench only needs the branch label here. A full status
	// walks untracked files and can block first paint in a large checkout.
	branch, _ := gitservice.ReadHeadBranch(root)
	if opts.Backend != nil {
		if st, err := backend.GitReadStatus(context.Background(), root); err == nil && st.Branch != "" {
			branch = st.Branch
		}
	}
	ws, _ := m.newWorkspaceLocked("main", root, false, branch, "", PaneAgent)
	m.workspaces = append(m.workspaces, ws)
	m.activeWSID = ws.ID
	if !opts.SkipTermPTY {
		m.startTerminalInspector()
	} else {
		close(m.termInspectDone)
	}
	return m
}

func (m *WorkspaceManager) startTerminalInspector() {
	go func() {
		defer close(m.termInspectDone)
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		ticks := 0
		for {
			select {
			case <-m.termInspectStop:
				return
			case <-ticker.C:
				m.RefreshTerminalStates()
				ticks++
				if ticks%2 == 0 {
					m.RefreshWorkspaceBranches()
				}
			}
		}
	}()
}

// RefreshWorkspaceBranches checks each workspace's .git/HEAD without spawning
// git subprocesses and syncs ws.Branch whenever a branch switch occurs outside
// Dodo's own branch switcher (e.g. via an integrated/external terminal or agent).
func (m *WorkspaceManager) RefreshWorkspaceBranches() bool {
	if m == nil {
		return false
	}
	type rootProbe struct {
		root   string
		branch string
	}
	m.mu.RLock()
	seen := make(map[string]struct{}, len(m.workspaces))
	probes := make([]rootProbe, 0, len(m.workspaces))
	for _, ws := range m.workspaces {
		if ws == nil || ws.Root == "" {
			continue
		}
		root := filepath.Clean(ws.Root)
		if m.switching[root] {
			continue
		}
		if _, dup := seen[root]; dup {
			continue
		}
		seen[root] = struct{}{}
		probes = append(probes, rootProbe{root: root, branch: ws.Branch})
	}
	m.mu.RUnlock()

	changed := false
	for _, pr := range probes {
		headBranch, detachedOID, ok := gitservice.ReadHeadRef(pr.root)
		if !ok || headBranch == "" || headBranch == pr.branch {
			continue
		}
		// When HEAD is detached, git rev-parse --short may return 8-12 hex chars
		// while ReadHeadRef returns a 7-char prefix; treat matching hex prefixes
		// of the same full OID as unchanged to avoid a 1 Hz refresh loop.
		if detachedOID != "" && len(pr.branch) >= 7 && strings.HasPrefix(detachedOID, strings.ToLower(pr.branch)) {
			continue
		}
		if !m.syncCheckoutBranchIfIdle(pr.root, headBranch) {
			continue
		}
		changed = true

		// Refresh reviews on this checkout asynchronously so ahead/behind counts
		// and Diff baselines follow the new branch too.
		m.mu.RLock()
		var reviews []*ReviewController
		for _, ws := range m.workspaces {
			if ws != nil && filepath.Clean(ws.Root) == pr.root && ws.Review != nil {
				reviews = append(reviews, ws.Review)
			}
		}
		m.mu.RUnlock()
		for _, rev := range reviews {
			r := rev
			m.spawnBG(func(ctx context.Context) {
				subCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
				defer cancel()
				_ = r.RefreshFromGit(subCtx)
			})
		}
	}
	return changed
}

// RefreshTerminalStates inspects live terminal panes outside m.mu to detect
// running CLI agents (Claude, Codex, AGY, OpenCode, Pi, OMP, Grok, etc.),
// update accurate running/idle state, and clear stale external-hook or OSC 9;4
// progress indicators after Ctrl+C interrupts or process exits.
func (m *WorkspaceManager) RefreshTerminalStates() bool {
	type termProbe struct {
		wsID             int
		tabID            int
		pane             *Pane
		session          *terminal.Session
		meta             terminal.MetadataSnapshot
		bottomLines      []string
		cmdRunning       bool
		shellIdle        bool
		lastOutputAt     time.Time
		lastAutoOutputAt time.Time
		lastInterrupt    time.Time
		prog             terminal.ProgressInfo
		progUpdatedAt    time.Time
	}

	nowSnap := time.Now()
	m.mu.RLock()
	var probes []termProbe
	for _, ws := range m.workspaces {
		for _, p := range ws.Panes {
			if p == nil || p.Kind != PaneTerminal {
				continue
			}
			tab := p.ActiveTerminal()
			if tab == nil {
				continue
			}
			tabID := 0
			if p.tab != nil {
				tabID = p.tab.ID
			}
			tab.VTMu.Lock()
			sess := tab.Session
			exited := tab.Exited
			shell := m.cfg.Shell
			if shell == "" {
				shell = tab.Title
			}
			var meta terminal.MetadataSnapshot
			var bottomLines []string
			var cmdRunning bool
			var lastOutputAt time.Time
			if sess != nil && !exited {
				meta = sess.SnapshotMetadata(shell)
				cmdRunning = sess.IsCommandRunning()
				lastOutputAt = sess.LastOutputAt()
				if cmdRunning && (lastOutputAt.IsZero() || nowSnap.Sub(lastOutputAt) >= terminal.DefaultScreenBlockQuietDuration) {
					bottomLines = sess.CaptureBottomLines(16)
				}
			}
			tab.VTMu.Unlock()
			if sess == nil || exited {
				continue
			}
			probes = append(probes, termProbe{
				wsID:             ws.ID,
				tabID:            tabID,
				pane:             p,
				session:          sess,
				meta:             meta,
				bottomLines:      bottomLines,
				cmdRunning:       cmdRunning,
				shellIdle:        sess.IsShellIdle(),
				lastOutputAt:     lastOutputAt,
				lastAutoOutputAt: sess.LastAutonomousOutputAt(),
				lastInterrupt:    sess.LastInterruptAt(),
				prog:             sess.ProgressState(),
				progUpdatedAt:    sess.ProgressUpdatedAt(),
			})
		}
	}
	m.mu.RUnlock()

	now := time.Now()
	changed := false

	for _, pr := range probes {
		ext := pr.pane.ExternalAgentStatus()
		prevDet := pr.pane.DetectedAgentStatus()
		prevBlocked := prevDet.IsScreenBlocked()

		if !pr.cmdRunning {
			// Shell is idle at prompt: clear any stuck OSC 9;4 progress and stale
			// running/permission external agent status (e.g. after exiting Claude).
			if pr.prog.State != terminal.ProgressHidden {
				pr.session.ClearProgress()
				changed = true
			}
			if !pr.lastAutoOutputAt.IsZero() {
				pr.session.ResetAutonomousOutput()
			}
			if ext != nil && pr.shellIdle {
				staleAfterExit := ext.State == "running" || ext.State == "permission" || ext.State == "idle"
				interrupted := !pr.lastInterrupt.IsZero() && pr.lastInterrupt.After(ext.UpdatedAt)
				if staleAfterExit && (interrupted || now.Sub(ext.UpdatedAt) >= 800*time.Millisecond) {
					if pr.pane.CompareAndSetExternalAgent(ext, nil) {
						changed = true
					}
				}
			}
			if prevDet != nil {
				pr.pane.SetDetectedAgent(nil)
				changed = true
				if prevBlocked {
					m.publishEvent(daemon.MuxEvent{
						Type:        "agent.resumed",
						WorkspaceID: pr.wsID,
						TabID:       pr.tabID,
						PaneID:      pr.pane.ID,
						PaneUID:     pr.pane.UID,
						Detail:      "shell idle",
					})
				}
			}
			continue
		}

		// Foreground child process is running: inspect process group / OSC title.
		insp := terminal.InspectSnapshot(pr.meta)

		// A completed hook can outlive its CLI when the same pane is reused.
		// Keep live approvals and concurrent updates intact.
		if ext != nil && staleAgentHook(ext, insp, nowSnap) && pr.pane.CompareAndSetExternalAgent(ext, nil) {
			ext = nil
			changed = true
		}

		lastActivityAt := pr.lastAutoOutputAt
		if pr.progUpdatedAt.After(lastActivityAt) {
			lastActivityAt = pr.progUpdatedAt
		}

		// Handle Ctrl+C / Esc interrupt while an interactive CLI agent (like Claude)
		// stays open at its prompt without emitting a Stop hook or OSC 9;4;0.
		if !pr.lastInterrupt.IsZero() && now.Sub(pr.lastInterrupt) >= 1200*time.Millisecond {
			outputQuiet := pr.lastOutputAt.IsZero() || now.Sub(pr.lastOutputAt) >= 1000*time.Millisecond
			if outputQuiet {
				if pr.prog.State == terminal.ProgressIndeterminate && !pr.progUpdatedAt.After(pr.lastInterrupt) {
					pr.session.ClearProgress()
					pr.prog = terminal.ProgressInfo{}
					changed = true
				}
				if !pr.lastAutoOutputAt.IsZero() && !pr.lastAutoOutputAt.After(pr.lastInterrupt) {
					pr.session.ResetAutonomousOutput()
					pr.lastAutoOutputAt = time.Time{}
				}
				if ext != nil && ext.State == "running" && !ext.UpdatedAt.After(pr.lastInterrupt) {
					nextExt := *ext
					nextExt.State = "idle"
					nextExt.Tool = ""
					nextExt.UpdatedAt = now
					if pr.pane.CompareAndSetExternalAgent(ext, &nextExt) {
						ext = &nextExt
						changed = true
					} else {
						ext = pr.pane.ExternalAgentStatus()
					}
				}
			}
		}

		// Re-read external agent status atomically in case a concurrent muxHook
		// updated this pane while we were inspecting the process table.
		ext = pr.pane.ExternalAgentStatus()

		// Heuristic screen-based approval detection (Hook permission/error takes precedence).
		var screenState *terminal.ScreenAgentState
		if len(pr.bottomLines) > 0 && (ext == nil || (ext.State != "permission" && ext.State != "error")) {
			quietFor := terminal.DefaultScreenBlockQuietDuration
			if !pr.lastOutputAt.IsZero() {
				quietFor = now.Sub(pr.lastOutputAt)
			}
			classified := terminal.ClassifyScreenState(pr.bottomLines, terminal.ScreenClassifyOptions{
				Agent:         insp.Agent,
				QuietFor:      quietFor,
				CommandActive: true,
			})
			if classified.State == "blocked" {
				stCopy := classified
				screenState = &stCopy
			}
		}

		// Determine whether the foreground process is actively busy/running vs
		// an open interactive CLI agent sitting quietly at its own prompt.
		progActive := pr.prog.State == terminal.ProgressIndeterminate || pr.prog.State == terminal.ProgressNormal
		recentAutonomous := !pr.lastAutoOutputAt.IsZero() && now.Sub(pr.lastAutoOutputAt) < 2*time.Second
		running := true
		if screenState != nil {
			running = false
		} else if insp.Agent != "" {
			if ext != nil {
				running = ext.State == "running"
			} else {
				running = progActive || recentAutonomous
			}
		}

		nextDet := &DetectedTerminalAgent{
			Agent:         insp.Agent,
			AgentName:     insp.AgentName,
			Foreground:    insp.Foreground,
			Running:       running,
			CommandActive: true,
			ScreenState:   screenState,
			UpdatedAt:     now,
		}
		if ext == nil {
			nextDet.trackCodexCompletion(prevDet, pr.lastInterrupt, lastActivityAt)
		}
		nextBlocked := nextDet.IsScreenBlocked()
		prevPrompt := ""
		if prevDet != nil && prevDet.ScreenState != nil {
			prevPrompt = prevDet.ScreenState.PromptLine
		}
		nextPrompt := ""
		if nextDet.ScreenState != nil {
			nextPrompt = nextDet.ScreenState.PromptLine
		}
		if prevDet == nil ||
			prevDet.Agent != nextDet.Agent ||
			prevDet.AgentName != nextDet.AgentName ||
			prevDet.Foreground != nextDet.Foreground ||
			prevDet.Running != nextDet.Running ||
			!prevDet.CompletedAt.Equal(nextDet.CompletedAt) ||
			prevDet.CommandActive != nextDet.CommandActive ||
			prevBlocked != nextBlocked ||
			prevPrompt != nextPrompt {
			pr.pane.SetDetectedAgent(nextDet)
			changed = true
			if !prevBlocked && nextBlocked {
				m.publishEvent(daemon.MuxEvent{
					Type:        "agent.blocked",
					WorkspaceID: pr.wsID,
					TabID:       pr.tabID,
					PaneID:      pr.pane.ID,
					PaneUID:     pr.pane.UID,
					Detail:      nextPrompt,
				})
			} else if prevBlocked && !nextBlocked {
				m.publishEvent(daemon.MuxEvent{
					Type:        "agent.resumed",
					WorkspaceID: pr.wsID,
					TabID:       pr.tabID,
					PaneID:      pr.pane.ID,
					PaneUID:     pr.pane.UID,
					Detail:      "screen prompt cleared",
				})
			}
		}
	}

	if changed {
		m.emitChange()
	}
	return changed
}

// StructuralRevision increments on structural workbench/agent state changes
// (tabs, workspaces, turns, permissions, tool completion), but NOT on high-
// frequency streaming token deltas.
func (m *WorkspaceManager) StructuralRevision() uint64 {
	if m == nil {
		return 0
	}
	return m.structuralRev.Load()
}

func (m *WorkspaceManager) emitChange() {
	m.structuralRev.Add(1)
	m.nudgeBackgroundDrainIfStarted()
	if m.onChange != nil {
		m.onChange()
	}
}

// emitStreamPaint requests a lightweight UI redraw for streaming agent deltas
// without bumping StructuralRevision (avoiding per-token session autosave or
// daemon GlobalStats churn).
func (m *WorkspaceManager) emitStreamPaint() {
	if m.onChange != nil {
		m.onChange()
	}
}

func (m *WorkspaceManager) spawnBG(fn func(context.Context)) {
	if fn == nil {
		return
	}
	m.bgMu.Lock()
	if m.bgClosed {
		m.bgMu.Unlock()
		return
	}
	ctx := m.bgCtx
	m.bgWG.Add(1)
	m.bgMu.Unlock()
	go func() {
		defer m.bgWG.Done()
		fn(ctx)
	}()
}

// SetClipboardHandler registers a callback invoked when a child PTY emits an
// OSC 52 clipboard write. Callbacks must not acquire m.mu or TerminalTab.VTMu.
func (m *WorkspaceManager) SetClipboardHandler(fn func(string)) {
	m.cbMu.Lock()
	m.onClipboard = fn
	m.cbMu.Unlock()
}

func (m *WorkspaceManager) emitClipboard(text string) {
	if text == "" {
		return
	}
	m.cbMu.RLock()
	fn := m.onClipboard
	m.cbMu.RUnlock()
	if fn != nil {
		fn(text)
	}
}

// SetLastPaneExitedHandler registers a callback invoked when the sole remaining
// terminal pane in the workbench exits cleanly, allowing an interactive TUI
// host to quit instead of leaving an exited shell frame behind. Callbacks must
// not acquire m.mu or TerminalTab.VTMu.
func (m *WorkspaceManager) SetLastPaneExitedHandler(fn func()) {
	m.cbMu.Lock()
	m.onLastPaneExited = fn
	m.cbMu.Unlock()
}

func (m *WorkspaceManager) emitLastPaneExited() bool {
	if m.closed.Load() {
		return false
	}
	m.cbMu.RLock()
	fn := m.onLastPaneExited
	m.cbMu.RUnlock()
	if fn == nil {
		return false
	}
	fn()
	return true
}

// SetTerminalDataReadyHandler installs an external event-loop wake callback
// (used by tui.App) so coalesced terminal PTY output is drained cooperatively
// via DrainAllTerminals on the UI loop. Passing nil restores the built-in
// headless background drainer.
func (m *WorkspaceManager) SetTerminalDataReadyHandler(fn func()) {
	if fn == nil {
		m.SetReadyTabHandler(nil)
		return
	}
	m.SetReadyTabHandler(func(*TerminalTab) { fn() })
}

// SetReadyTabHandler identifies the producer so the UI need not scan all
// workspaces on every PTY write. A nil tab requests a catch-up scan.
func (m *WorkspaceManager) SetReadyTabHandler(fn func(*TerminalTab)) {
	m.cbMu.Lock()
	m.onTermDataReady = fn
	m.cbMu.Unlock()
	if !m.hasPendingTerminalOutput() {
		return
	}
	if fn != nil {
		fn(nil)
		return
	}
	if !m.closed.Load() {
		m.ensureHeadlessDrainer()
		select {
		case m.termDrainCh <- struct{}{}:
		default:
		}
	}
}

func (m *WorkspaceManager) signalTerminalDataReady() {
	if m.closed.Load() {
		return
	}
	m.cbMu.RLock()
	fn := m.onTermDataReady
	m.cbMu.RUnlock()
	if fn != nil {
		fn(nil)
		return
	}
	m.ensureHeadlessDrainer()
	select {
	case m.termDrainCh <- struct{}{}:
	default:
	}
}

func (m *WorkspaceManager) ensureHeadlessDrainer() {
	m.termDrainOnce.Do(func() {
		go func() {
			defer close(m.termDrainDone)
			for {
				select {
				case <-m.termDrainStop:
					return
				case <-m.termDrainCh:
					for !m.closed.Load() {
						// If an external UI loop took ownership, stop draining in background.
						m.cbMu.RLock()
						hasExternal := m.onTermDataReady != nil
						m.cbMu.RUnlock()
						if hasExternal {
							break
						}
						if !m.DrainAllTerminals(DefaultTerminalDrainBytes) {
							break
						}
					}
				}
			}
		}()
	})
}

func (m *WorkspaceManager) hasPendingTerminalOutput() bool {
	m.mu.RLock()
	var tabs []*TerminalTab
	for _, ws := range m.workspaces {
		for _, p := range ws.Panes {
			tabs = append(tabs, p.Terms...)
		}
	}
	m.mu.RUnlock()
	for _, tab := range tabs {
		tab.VTMu.Lock()
		sess := tab.Session
		tab.VTMu.Unlock()
		if sess != nil && sess.HasPendingOutput() {
			return true
		}
	}
	return false
}

// maxRPCPreReadDrainBatches bounds synchronous RPC pre-read draining (2 * 64 KiB
// = 128 KiB max per pane) so high-throughput PTY floods cannot starve m.mu or
// stutter TUI rendering.
const maxRPCPreReadDrainBatches = 2

type terminalDrainNotice struct {
	wsID    int
	wsTabID int
	paneID  int
	drained bool
	more    bool
}

// drainTerminalTabVTMuLocked drains up to maxBytes of buffered PTY output from
// tab while the caller already holds tab.VTMu. It returns whether any bytes
// were fed into the VT emulator and whether more buffered bytes remain.
func (m *WorkspaceManager) drainTerminalTabVTMuLocked(tab *TerminalTab, maxBytes int) (drained bool, more bool) {
	if tab == nil || tab.Session == nil {
		return false, false
	}
	chunk, more := tab.Session.DrainOutput(maxBytes)
	if len(chunk) > 0 {
		tab.Session.Feed(chunk)
		return true, more
	}
	return false, more
}

// drainTerminalTabBoundedVTMuLocked drains at most maxBatches chunks of
// DefaultTerminalDrainBytes while the caller holds tab.VTMu so high-throughput
// PTY streams cannot starve locks during synchronous RPC pre-reads.
func (m *WorkspaceManager) drainTerminalTabBoundedVTMuLocked(tab *TerminalTab, maxBatches int) (drained bool, more bool) {
	if tab == nil || tab.Session == nil {
		return false, false
	}
	if maxBatches <= 0 {
		maxBatches = 1
	}
	for i := 0; i < maxBatches; i++ {
		d, rem := m.drainTerminalTabVTMuLocked(tab, DefaultTerminalDrainBytes)
		if d {
			drained = true
		}
		more = rem
		if !more {
			break
		}
	}
	return drained, more
}

// notifyTerminalDrained publishes pane.output events, triggers UI repaints, and
// re-arms terminal data draining for tabs drained during synchronous RPC reads.
// Must be called after releasing both tab.VTMu and m.mu.
func (m *WorkspaceManager) notifyTerminalDrained(notices []terminalDrainNotice) {
	if len(notices) == 0 {
		return
	}
	anyDrained := false
	anyMore := false
	for _, n := range notices {
		if n.drained {
			anyDrained = true
			m.publishEvent(daemon.MuxEvent{
				Type:        "pane.output",
				WorkspaceID: n.wsID,
				TabID:       n.wsTabID,
				PaneID:      n.paneID,
			})
		}
		if n.more {
			anyMore = true
		}
	}
	if anyDrained {
		m.emitChange()
	}
	if anyMore {
		m.signalTerminalDataReady()
	}
}

// drainTerminalTabSimple drains up to maxBytes of coalesced PTY output from tab into
// its VT emulator and emits pane.output / UI change notifications.
func (m *WorkspaceManager) drainTerminalTabSimple(tab *TerminalTab, maxBytes int) (drained bool, more bool) {
	if tab == nil {
		return false, false
	}
	if maxBytes <= 0 {
		maxBytes = DefaultTerminalDrainBytes
	}
	tab.VTMu.Lock()
	drained, more = m.drainTerminalTabVTMuLocked(tab, maxBytes)
	tab.VTMu.Unlock()
	if drained {
		m.publishEvent(daemon.MuxEvent{
			Type:        "pane.output",
			WorkspaceID: tab.wsID,
			TabID:       tab.wsTabID,
			PaneID:      tab.paneID,
		})
		m.emitChange()
	}
	return drained, more
}

// FlushTerminalTab drains all currently buffered PTY output for tab.
func (m *WorkspaceManager) FlushTerminalTab(tab *TerminalTab) {
	if tab == nil {
		return
	}
	for {
		_, more := m.drainTerminalTabSimple(tab, DefaultTerminalDrainBytes)
		if !more {
			return
		}
	}
}

// DrainAllTerminals drains up to maxBytesPerTab of coalesced PTY output across
// every live terminal tab and reports whether any tab still has buffered bytes.
func (m *WorkspaceManager) DrainAllTerminals(maxBytesPerTab int) bool {
	if maxBytesPerTab <= 0 {
		maxBytesPerTab = DefaultTerminalDrainBytes
	}
	m.mu.RLock()
	var tabs []*TerminalTab
	for _, ws := range m.workspaces {
		for _, p := range ws.Panes {
			tabs = append(tabs, p.Terms...)
		}
	}
	m.mu.RUnlock()

	anyMore := false
	for _, tab := range tabs {
		_, more := m.drainTerminalTabSimple(tab, maxBytesPerTab)
		if more {
			anyMore = true
		}
	}
	return anyMore
}

func (m *WorkspaceManager) Root() string               { return m.root }
func (m *WorkspaceManager) Backend() workspace.Backend { return m.backend }

func (m *WorkspaceManager) Config() config.Config {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.cfg
}

func parseHexStdColor(raw string) color.Color {
	s := strings.TrimPrefix(strings.TrimSpace(raw), "#")
	if len(s) == 3 {
		s = string([]byte{s[0], s[0], s[1], s[1], s[2], s[2]})
	}
	if len(s) != 6 {
		return nil
	}
	v, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		return nil
	}
	return color.RGBA{R: uint8((v >> 16) & 0xff), G: uint8((v >> 8) & 0xff), B: uint8(v & 0xff), A: 0xff}
}

func themeDefaultColors(t config.Theme) (fg, bg color.Color) {
	if strings.EqualFold(strings.TrimSpace(t.Name), "terminal-default") {
		return nil, nil
	}
	return parseHexStdColor(t.Foreground), parseHexStdColor(t.Background)
}

func themeTerminalColors(t config.Theme) TerminalThemeColors {
	if strings.EqualFold(strings.TrimSpace(t.Name), "terminal-default") {
		return TerminalThemeColors{}
	}
	fg, bg := themeDefaultColors(t)
	var pal [16]color.Color
	hasPal := false
	for i := range 16 {
		if c := parseHexStdColor(t.ANSI[i]); c != nil {
			pal[i] = c
			hasPal = true
		}
	}
	var palPtr *[16]color.Color
	if hasPal {
		palPtr = &pal
	}
	isLight := false
	if bg != nil {
		r, g, b, _ := bg.RGBA()
		isLight = (299*int(r>>8)+587*int(g>>8)+114*int(b>>8))/1000 > 128
	}
	return TerminalThemeColors{FG: fg, BG: bg, Palette: palPtr, IsLight: isLight, IsLightKnown: bg != nil}
}

func (m *WorkspaceManager) effectiveTerminalColorsLocked() TerminalThemeColors {
	if m.customTermTheme {
		return m.customTermColors
	}
	return themeTerminalColors(m.cfg.Theme)
}

// SetTerminalDefaultColors updates the effective OSC 10/11/12 default colors
// reported by all live and future child PTYs.
func (m *WorkspaceManager) SetTerminalDefaultColors(fg, bg color.Color) {
	isLight := false
	if bg != nil {
		r, g, b, _ := bg.RGBA()
		isLight = (299*int(r>>8)+587*int(g>>8)+114*int(b>>8))/1000 > 128
	}
	m.SetTerminalThemeColors(TerminalThemeColors{
		FG:           fg,
		BG:           bg,
		IsLight:      isLight,
		IsLightKnown: bg != nil,
	})
}

// SetTerminalThemeColors synchronizes the resolved theme's foreground,
// background, ANSI 0-15 palette, and light/dark flag into all live and future
// embedded PTYs.
func (m *WorkspaceManager) SetTerminalThemeColors(tc TerminalThemeColors) {
	if tc.Palette != nil {
		cp := *tc.Palette
		tc.Palette = &cp
	}
	m.mu.Lock()
	m.customTermTheme = true
	m.customTermColors = tc
	for _, ws := range m.workspaces {
		for _, p := range ws.Panes {
			for _, tab := range p.Terms {
				tab.VTMu.Lock()
				if tab.Session != nil {
					tab.Session.SetThemeColors(tc.FG, tc.BG, tc.Palette, tc.IsLight)
				}
				tab.VTMu.Unlock()
			}
		}
	}
	m.mu.Unlock()
}

func (m *WorkspaceManager) UpdateConfig(cfg config.Config) {
	m.updateConfig(cfg, false, nil)
}

// ReloadConfig applies freshly loaded configuration across all workspaces and
// forces MCP server re-discovery/reconciliation so manual reloads pick up
// workspace .mcp.json edits even when config.json itself did not change.
func (m *WorkspaceManager) ReloadConfig(cfg config.Config) {
	m.updateConfig(cfg, true, nil)
}

// UpdateConfigWithTerminalColors atomically updates config, agents, and all
// live/future embedded PTY theme colors in a single pass, preventing double
// DEC Mode 2031 polarity flips when the TUI has already resolved overrides,
// auto mode, transparent reference BG, or NO_COLOR.
func (m *WorkspaceManager) UpdateConfigWithTerminalColors(cfg config.Config, tc TerminalThemeColors) {
	m.updateConfig(cfg, false, &tc)
}

// ReloadConfigWithTerminalColors combines ReloadConfig with atomic terminal
// theme synchronization.
func (m *WorkspaceManager) ReloadConfigWithTerminalColors(cfg config.Config, tc TerminalThemeColors) {
	m.updateConfig(cfg, true, &tc)
}

func (m *WorkspaceManager) updateConfig(cfg config.Config, forceMCPReconcile bool, explicitTC *TerminalThemeColors) {
	if m.backend != nil {
		if r := m.backend.ToolResolver(); r != nil {
			r.Configure(cfg.ToolResolverConfig(m.skipTermPTY))
		}
	}
	var agents []*AgentController
	m.mu.Lock()
	scrollbackChanged := cfg.TerminalScrollback > 0 && cfg.TerminalScrollback != m.cfg.TerminalScrollback
	syncTerminals := false
	var tc TerminalThemeColors
	if explicitTC != nil {
		tc = *explicitTC
		if tc.Palette != nil {
			cp := *tc.Palette
			tc.Palette = &cp
		}
		m.cfg = cfg
		m.customTermTheme = true
		m.customTermColors = tc
		syncTerminals = true
	} else {
		themeChanged := !m.cfg.Theme.Equal(cfg.Theme)
		m.cfg = cfg
		if themeChanged {
			name := strings.ToLower(strings.TrimSpace(cfg.Theme.Name))
			if !cfg.Theme.IsAuto() && name != "terminal-default" && !cfg.Theme.IsTransparent() {
				m.customTermTheme = false
				m.customTermColors = TerminalThemeColors{}
			}
			tc = m.effectiveTerminalColorsLocked()
			syncTerminals = true
		}
	}
	for _, ws := range m.workspaces {
		for _, p := range ws.Panes {
			if p.Agent != nil {
				agents = append(agents, p.Agent)
			}
			if !syncTerminals && !scrollbackChanged {
				continue
			}
			for _, tab := range p.Terms {
				tab.VTMu.Lock()
				if tab.Session != nil {
					if syncTerminals {
						tab.Session.SetThemeColors(tc.FG, tc.BG, tc.Palette, tc.IsLight)
					}
					if scrollbackChanged {
						tab.Session.SetScrollbackSize(cfg.TerminalScrollback)
						if tab.Session.VT != nil {
							if sbLen := tab.Session.VT.ScrollbackLen(); tab.Scroll > sbLen {
								tab.Scroll = sbLen
							}
						}
					}
				}
				tab.VTMu.Unlock()
			}
		}
	}
	m.mu.Unlock()
	for _, ag := range agents {
		if forceMCPReconcile {
			ag.ReloadConfig(cfg)
		} else {
			ag.UpdateConfig(cfg)
		}
	}
	m.emitChange()
}

// UpdateClientToolEnv forwards an attaching daemon client's toolchain
// environment snapshot (PATH, VIRTUAL_ENV, GOPATH, NVM_DIR, etc.) into the
// workspace backend's layered toolpath resolver.
func (m *WorkspaceManager) UpdateClientToolEnv(env map[string]string) bool {
	if m == nil || m.backend == nil || len(env) == 0 {
		return false
	}
	if r := m.backend.ToolResolver(); r != nil {
		return r.SetClientEnv(env)
	}
	return false
}

func (m *WorkspaceManager) newEmptyWorkspaceLocked(title, root string, isWT bool, branch, baseRef string) *Workspace {
	id := m.nextWSID
	m.nextWSID++
	ws := &Workspace{
		ID:         id,
		UID:        NewEntityUID(UIDPrefixWorkspace),
		Title:      title,
		Root:       filepath.Clean(root),
		IsWorktree: isWT,
		Branch:     branch,
		BaseRef:    baseRef,
		Panes:      map[int]*Pane{},
		nextTabID:  1,
		Review:     NewReviewController(root, m.backend, m.emitChange),
		Files:      NewFilesController(root, m.backend),
	}
	checkoutRoot := ws.Root
	ws.Review.onCheckout = func(branch string) { m.syncCheckoutBranch(checkoutRoot, branch) }
	if ws.Files != nil {
		fc := ws.Files
		m.spawnBG(func(ctx context.Context) {
			if err := fc.RefreshTree(ctx); err != nil || ctx.Err() != nil {
				return
			}
			m.emitChange()
		})
	}
	return ws
}

func (m *WorkspaceManager) newWorkspaceLocked(title, root string, isWT bool, branch, baseRef string, kind PaneKind) (*Workspace, *Pane) {
	ws := m.newEmptyWorkspaceLocked(title, root, isWT, branch, baseRef)
	return ws, m.newWorkspaceTabLocked(ws, kind)
}

func (m *WorkspaceManager) newWorkspaceTabLocked(ws *Workspace, kind PaneKind) *Pane {
	return m.newWorkspaceTabWithOptsLocked(ws, kind, terminalSpawnOpts{})
}

func (m *WorkspaceManager) newWorkspaceTabWithOptsLocked(ws *Workspace, kind PaneKind, opts terminalSpawnOpts) *Pane {
	tab := &WorkspaceTab{
		ID:  ws.nextTabID,
		UID: NewEntityUID(UIDPrefixTab),
	}
	ws.nextTabID++
	p := m.newPaneWithOptsLocked(ws, tab, kind, opts)
	tab.Layout = &LayoutNode{PaneID: p.ID}
	tab.ActivePaneID = p.ID
	ws.tabs = append(ws.tabs, tab)
	ws.WorkspaceTab = tab
	return p
}

func (m *WorkspaceManager) paneMuxEnvForLocked(ws *Workspace, tab *WorkspaceTab, p *Pane) []string {
	wsID, tabID, paneID := 0, 0, 0
	wsUID, paneUID := "", ""
	if ws != nil {
		wsID = ws.ID
		wsUID = ws.UID
	}
	if tab != nil {
		tabID = tab.ID
	} else if p != nil && p.tab != nil {
		tabID = p.tab.ID
	}
	if p != nil {
		paneID = p.ID
		paneUID = p.UID
	}
	env := []string{
		fmt.Sprintf("DODO_WORKSPACE_ID=%d", wsID),
	}
	if ref := WorkspaceRef(wsID); ref != "" {
		env = append(env, "DODO_WORKSPACE_REF="+ref)
	}
	if wsUID != "" {
		env = append(env, "DODO_WORKSPACE_UID="+wsUID)
	}
	if ref := TabRef(wsID, tabID); ref != "" {
		env = append(env, "DODO_TAB_REF="+ref)
	}
	if ref := PaneRef(wsID, tabID, paneID); ref != "" {
		env = append(env, "DODO_PANE_REF="+ref)
	}
	if paneUID != "" {
		env = append(env, "DODO_PANE_UID="+paneUID)
	}
	if m.daemonID != "" {
		env = append(env, "DODO_DAEMON_ID="+m.daemonID)
	}
	if m.daemonSock != "" {
		if exe, err := os.Executable(); err == nil {
			env = append(env, "DODO_CLI="+exe)
		}
		env = append(env, "DODO_DAEMON_SOCK="+m.daemonSock)
	}
	if m.inbox != nil && m.inbox.Path() != "" {
		env = append(env, "DODO_INBOX_FILE="+m.inbox.Path())
	}
	return env
}

func (m *WorkspaceManager) paneMuxEnvLocked(wsID, paneID int) []string {
	var ws *Workspace
	var p *Pane
	for _, cand := range m.workspaces {
		if cand.ID == wsID {
			ws = cand
			if paneID > 0 {
				p = cand.Panes[paneID]
			}
			break
		}
	}
	if ws != nil && p != nil {
		return m.paneMuxEnvForLocked(ws, p.tab, p)
	}
	var tab *WorkspaceTab
	if ws != nil {
		tab = ws.WorkspaceTab
	}
	env := m.paneMuxEnvForLocked(ws, tab, p)
	if ws == nil && wsID > 0 {
		env = append(env, "DODO_WORKSPACE_REF="+WorkspaceRef(wsID))
	}
	return env
}

func (m *WorkspaceManager) newPaneLocked(ws *Workspace, tab *WorkspaceTab, kind PaneKind) *Pane {
	return m.newPaneWithOptsLocked(ws, tab, kind, terminalSpawnOpts{})
}

func (m *WorkspaceManager) newPaneWithOptsLocked(ws *Workspace, tab *WorkspaceTab, kind PaneKind, termOpts terminalSpawnOpts) *Pane {
	id := m.nextPaneID
	if termOpts.PresetPaneID > 0 {
		used := false
		for _, existingWS := range m.workspaces {
			if existingWS.Panes[termOpts.PresetPaneID] != nil {
				used = true
				break
			}
		}
		if !used && ws.Panes[termOpts.PresetPaneID] == nil {
			id = termOpts.PresetPaneID
		}
	}
	if id >= m.nextPaneID {
		m.nextPaneID = id + 1
	}
	uid := termOpts.PresetUID
	if !ValidEntityUID(uid, UIDPrefixPane) {
		uid = NewEntityUID(UIDPrefixPane)
	}
	p := &Pane{
		ID:        id,
		UID:       uid,
		Kind:      kind,
		tab:       tab,
		NextTabID: 1,
	}
	switch kind {
	case PaneAgent:
		wsID := ws.ID
		tabID := tab.ID
		paneID := id
		paneUID := p.UID
		p.Agent = NewAgentController(ws.Root, m.cfg, m.backend, ws.Review, func() {
			m.emitThrottledAgentUpdated(wsID, tabID, paneID, paneUID)
			m.emitChange()
		})
		p.Agent.SetStreamNotify(func() {
			m.emitThrottledAgentUpdated(wsID, tabID, paneID, paneUID)
			m.emitStreamPaint()
		})
		p.Agent.orchestrationTools = append(m.workerTools(paneUID, termOpts.ExtraEnv), m.groupTools(paneUID)...)
		p.Agent.SetInboxHandler(func(ctx context.Context, req tools.InboxRequest) (string, error) {
			agName := config.NativeAgentID
			if snap := p.Agent.summary(); snap.AgentID != "" {
				agName = snap.AgentID
			}
			return m.handleAgentInboxTool(ctx, wsID, paneID, agName, req)
		})
		p.Agent.SetMuxHooks(append(m.paneMuxEnvForLocked(ws, tab, p), termOpts.ExtraEnv...), func(evType, detail string) {
			m.publishEvent(daemon.MuxEvent{
				Type:        evType,
				WorkspaceID: wsID,
				TabID:       tabID,
				PaneID:      paneID,
				PaneUID:     paneUID,
				Detail:      detail,
			})
			switch evType {
			case "agent.permission":
				agID := config.NativeAgentID
				if snap := p.Agent.summary(); snap.AgentID != "" {
					agID = snap.AgentID
				}
				title := "Permission requested"
				if strings.TrimSpace(detail) != "" {
					title = "Permission: " + strings.TrimSpace(detail)
				}
				m.PostInbox(inbox.Message{
					WorkspaceID: wsID,
					PaneID:      paneID,
					From:        agID,
					To:          "human",
					Kind:        "permission",
					Event:       "PermissionRequest",
					Title:       title,
					Body:        strings.TrimSpace(detail),
				})
			case "agent.error":
				agID := config.NativeAgentID
				if snap := p.Agent.summary(); snap.AgentID != "" {
					agID = snap.AgentID
				}
				title := "Agent error"
				if strings.TrimSpace(detail) != "" {
					title = "Error: " + strings.TrimSpace(detail)
				}
				m.PostInbox(inbox.Message{
					WorkspaceID: wsID,
					PaneID:      paneID,
					From:        agID,
					To:          "human",
					Kind:        "error",
					Event:       "Error",
					Title:       title,
					Body:        strings.TrimSpace(detail),
				})
			}
		})
	case PaneTerminal:
		m.spawnTerminalTabWithOptsLocked(ws, p, termOpts)
	case PaneDiff:
		rev := ws.Review
		m.spawnBG(func(ctx context.Context) {
			_ = rev.RefreshFromGit(ctx)
			if ctx.Err() == nil {
				m.emitChange()
			}
		})
	case PaneFiles:
		fc := NewFilesController(ws.Root, m.backend)
		p.Files = fc
		m.spawnBG(func(ctx context.Context) {
			_ = fc.RefreshTree(ctx)
			if ctx.Err() == nil {
				m.emitChange()
			}
		})
	}
	if ct := strings.TrimSpace(termOpts.Title); ct != "" {
		p.CustomTitle = ct
	}
	ws.Panes[id] = p
	m.publishEvent(daemon.MuxEvent{
		Type:        "pane.created",
		WorkspaceID: ws.ID,
		TabID:       tab.ID,
		PaneID:      id,
		PaneUID:     p.UID,
		Detail:      string(kind),
	})
	return p
}

func (m *WorkspaceManager) spawnTerminalTabLocked(ws *Workspace, p *Pane, cmdOverride string) *TerminalTab {
	return m.spawnTerminalTabWithOptsLocked(ws, p, terminalSpawnOpts{Cmd: cmdOverride})
}

func (m *WorkspaceManager) spawnTerminalTabWithOptsLocked(ws *Workspace, p *Pane, spawnOpts terminalSpawnOpts) *TerminalTab {
	tabID := p.NextTabID
	p.NextTabID++
	shell := m.cfg.Shell
	if shell == "" {
		shell = terminal.DefaultShell()
	}
	if spawnOpts.program != "" {
		shell = spawnOpts.program
	}
	title := strings.TrimSpace(spawnOpts.Title)
	customTitle := title != ""
	if title == "" {
		title = filepath.Base(shell)
		if title == "" {
			title = "shell"
		}
	}
	dir := strings.TrimSpace(spawnOpts.Dir)
	if dir == "" {
		dir = ws.Root
	} else if !filepath.IsAbs(dir) {
		dir = filepath.Join(ws.Root, dir)
	}
	dir = filepath.Clean(dir)
	wsTabID := 0
	if p.tab != nil {
		wsTabID = p.tab.ID
	}
	tab := &TerminalTab{
		ID:          tabID,
		Title:       title,
		CustomTitle: customTitle,
		Dir:         dir,
		wsID:        ws.ID,
		wsTabID:     wsTabID,
		paneID:      p.ID,
	}
	if !m.skipTermPTY {
		env := m.paneMuxEnvForLocked(ws, p.tab, p)
		if len(spawnOpts.ExtraEnv) > 0 {
			env = append(env, spawnOpts.ExtraEnv...)
		}
		wsID := ws.ID
		paneID := p.ID
		tc := m.effectiveTerminalColorsLocked()
		isLight := tc.IsLight
		var isLightPtr *bool
		if tc.BG != nil || tc.IsLightKnown {
			isLightPtr = &isLight
		}
		shellArgs := m.cfg.ShellArgs
		disableSI := !m.cfg.ShellIntegrationEnabled()
		if spawnOpts.program != "" {
			shellArgs = spawnOpts.programArgs
			disableSI = true
		}
		directCmd := spawnOpts.DirectCmd && strings.TrimSpace(spawnOpts.Cmd) != ""
		if directCmd {
			shellArgs = shellDirectCommandArgs(shell, strings.TrimSpace(spawnOpts.Cmd))
			disableSI = true
		}
		sessionReady := make(chan struct{})
		discarded := false // published by closing sessionReady
		opts := terminal.StartOptions{
			Shell:                   shell,
			Args:                    shellArgs,
			Dir:                     dir,
			Width:                   100,
			Height:                  30,
			ScrollbackLines:         m.cfg.TerminalScrollback,
			DefaultFG:               tc.FG,
			DefaultBG:               tc.BG,
			Palette:                 tc.Palette,
			IsLight:                 isLightPtr,
			Env:                     env,
			DisableShellIntegration: disableSI,
			DirectProgram:           spawnOpts.program != "",
			OnDataReady: func() {
				m.onTerminalDataReady(wsID, paneID, tab)
				m.cbMu.RLock()
				fn := m.onTermDataReady
				m.cbMu.RUnlock()
				if fn != nil && !m.closed.Load() {
					fn(tab)
				}
			},
			OnClipboard: func(text string) {
				m.emitClipboard(text)
				if m.onTermClipboard != nil {
					m.enqueueTermEvent(func() {
						m.onTermClipboard(text)
					})
				}
			},
			OnProgress: func(info terminal.ProgressInfo) {
				m.enqueueTermEvent(func() {
					m.publishEvent(daemon.MuxEvent{
						Type:        "pane.progress",
						WorkspaceID: wsID,
						TabID:       wsTabID,
						PaneID:      paneID,
						Detail:      fmt.Sprintf("%d:%d", int(info.State), info.Percent),
					})
					if m.onTermProgress != nil {
						m.onTermProgress(info)
					}
					m.emitTermOutput()
				})
			},
			OnNotification: func(n terminal.Notification) {
				tab.UnreadAlert.Store(true)
				title := n.Title
				if title == "" {
					if ref := PaneRef(wsID, wsTabID, paneID); ref != "" {
						title = "Terminal " + ref
					} else {
						title = "Terminal p" + strconv.Itoa(paneID)
					}
				}
				m.enqueueTermEvent(func() {
					m.publishEvent(daemon.MuxEvent{
						Type:        "pane.notify",
						WorkspaceID: wsID,
						TabID:       wsTabID,
						PaneID:      paneID,
						Detail:      n.Source,
						Text:        strings.TrimSpace(title + ": " + n.Body),
					})
					if m.Config().TerminalNotificationsToInbox() {
						_ = m.PostInbox(inbox.Message{
							WorkspaceID: wsID,
							PaneID:      paneID,
							From:        "terminal",
							To:          "human",
							Kind:        "alert",
							Event:       "terminal.notify",
							Title:       title,
							Body:        n.Body,
						})
					}
					if m.onTermNotify != nil {
						m.onTermNotify(title, n.Body)
					}
					m.emitChange()
				})
			},
			OnBell: func() {
				m.enqueueTermEvent(func() {
					m.publishEvent(daemon.MuxEvent{
						Type:        "pane.bell",
						WorkspaceID: wsID,
						TabID:       wsTabID,
						PaneID:      paneID,
					})
				})
			},
			OnCommandFinished: func(exitCode int, hasCode bool) {
				clearedExt := p.externalAgent.Swap(nil) != nil
				clearedDet := p.detectedAgent.Swap(nil) != nil
				m.enqueueTermEvent(func() {
					ev := daemon.MuxEvent{
						Type:        "pane.cmd_done",
						WorkspaceID: wsID,
						TabID:       wsTabID,
						PaneID:      paneID,
					}
					if hasCode {
						ec := exitCode
						ev.ExitCode = &ec
					}
					m.publishEvent(ev)
					if clearedExt || clearedDet {
						m.emitChange()
					}
				})
			},
			OnExited: func(info terminal.ExitInfo) {
				if spawnOpts.cleanupProgram != nil {
					spawnOpts.cleanupProgram()
				}
				var closeFloating *Pane
				var closeLastApp bool
				// Wait until tab.Session is populated so fast-exiting commands
				// never skip the final FlushTerminalTab and lose output.
				<-sessionReady
				// A late start may have been discarded after close or restart.
				// Do not report an exit for the replacement pane.
				if discarded {
					return
				}
				// Drain any final buffered output before marking the tab exited.
				m.FlushTerminalTab(tab)
				tab.SetExited(info.Code, info.Err)
				m.mu.Lock()
				p.SetExternalAgent(nil)
				p.SetDetectedAgent(nil)
				if !m.closed.Load() && m.workspaceIndexLocked(ws) >= 0 {
					if ws.Floating != nil && ws.Floating.Pane == p {
						if info.Code == 0 && info.Err == nil && ws.Floating.CloseOnExit && p.ActiveTerminal() == tab {
							closeFloating = ws.Floating.Pane
							ws.Floating = nil
						}
					} else if info.Code == 0 && info.Err == nil {
						closeLastApp, _ = m.closeTerminalTabCascadeLocked(ws, p, tab)
					}
				}
				m.mu.Unlock()
				if closeFloating != nil {
					go closePaneResources(closeFloating)
				}
				ec := info.Code
				m.publishEvent(daemon.MuxEvent{
					Type:        "pane.exited",
					WorkspaceID: wsID,
					TabID:       wsTabID,
					PaneID:      paneID,
					ExitCode:    &ec,
				})
				m.emitChange()
				if closeLastApp {
					m.emitLastPaneExited()
				}
			},
		}
		if spawnOpts.interactive || spawnOpts.startQueue != nil {
			tab.startingAt = time.Now()
			p.Terms = append(p.Terms, tab)
			p.ActiveTab = len(p.Terms) - 1
			// Publish the layout immediately. Queued starts run after releasing
			// m.mu so restoration and worker dispatch can wait for the actual PTY.
			live := func() bool {
				return !m.closed.Load() && m.workspaceIndexLocked(ws) >= 0 && ws.Panes[p.ID] == p && slices.Contains(p.Terms, tab)
			}
			start := func(ctx context.Context) {
				m.mu.RLock()
				ok := live()
				m.mu.RUnlock()
				if !ok || ctx.Err() != nil {
					return
				}
				timer := time.AfterFunc(150*time.Millisecond, m.emitChange)
				sess, err := m.backend.StartTerminalWithOptions(ctx, opts)
				timer.Stop()
				m.mu.Lock()
				if !live() {
					discarded = true
					m.mu.Unlock()
					close(sessionReady)
					if sess != nil {
						sess.Close()
					}
					return
				}
				tab.VTMu.Lock()
				tab.startingAt = time.Time{}
				if err != nil {
					tab.Exited, tab.ExitErr = true, err
				} else {
					tab.Session = sess
					for _, in := range tab.pendingInput {
						in.send(sess)
					}
				}
				tab.pendingInput = nil
				tab.VTMu.Unlock()
				close(sessionReady)
				if sess != nil && sess.HasPendingOutput() {
					m.onTerminalDataReadyLocked(ws, p, tab)
				}
				m.mu.Unlock()
				m.emitChange()
			}
			if q := spawnOpts.startQueue; q != nil {
				*q = append(*q, terminalStart{ws, p, tab, start})
			} else {
				m.spawnBG(start)
			}
			return tab
		}
		var startedSess *terminal.Session
		if sess, err := m.backend.StartTerminalWithOptions(context.Background(), opts); err == nil {
			m.startBackgroundDrain()
			tab.VTMu.Lock()
			tab.Session = sess
			tab.VTMu.Unlock()
			startedSess = sess
			close(sessionReady)
			if !directCmd && strings.TrimSpace(spawnOpts.Cmd) != "" {
				_ = sess.SendInput(spawnOpts.Cmd, terminal.InputOptions{Submit: true})
			}
		} else {
			close(sessionReady)
			tab.SetExited(0, err)
		}
		p.Terms = append(p.Terms, tab)
		p.ActiveTab = len(p.Terms) - 1
		if startedSess != nil && startedSess.HasPendingOutput() {
			m.onTerminalDataReadyLocked(ws, p, tab)
		}
		return tab
	}
	p.Terms = append(p.Terms, tab)
	p.ActiveTab = len(p.Terms) - 1
	return tab
}

func (m *WorkspaceManager) ActiveWorkspace() *Workspace {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.activeWorkspaceLocked()
}

func (m *WorkspaceManager) activeWorkspaceLocked() *Workspace {
	for _, ws := range m.workspaces {
		if ws.ID == m.activeWSID {
			return ws
		}
	}
	if len(m.workspaces) > 0 {
		m.activeWSID = m.workspaces[0].ID
		return m.workspaces[0]
	}
	return nil
}

// SetWorkspaceBranch records the branch a workspace now has checked out.
func (m *WorkspaceManager) SetWorkspaceBranch(wsID int, branch string) {
	m.mu.Lock()
	for _, ws := range m.workspaces {
		if ws.ID == wsID {
			ws.Branch = branch
		}
	}
	m.mu.Unlock()
	m.emitChange()
}

// ErrSwitchInProgress is returned when a checkout already has a branch switch running.
var ErrSwitchInProgress = errors.New("a branch switch is already running for this checkout")

// ErrReviewRebuild wraps a failure that happened after the checkout itself
// succeeded: the branch changed, but the Diff review could not be rebuilt.
var ErrReviewRebuild = errors.New("switched branch, but the Diff review could not be rebuilt")

// ErrSwitchIncomplete wraps a `git switch` error reported after the checkout
// had already changed (e.g. a failing post-checkout hook) or when the
// resulting HEAD could not be confirmed. The tasks were updated and their
// review baselines rebuilt for the new HEAD anyway.
var ErrSwitchIncomplete = errors.New("git switch reported an error, but the checkout changed")

// ErrCheckoutUnconfirmed accompanies ErrSwitchIncomplete when the branch
// after the failed switch could not be read; task branch labels are left as
// they were.
var ErrCheckoutUnconfirmed = errors.New("the resulting branch could not be confirmed")

// BeginBranchSwitch freezes the Diff review of every task whose checkout is
// root, so no Accept/Reject can write an old baseline while HEAD moves. Call
// it on the UI loop; the returned function runs `git switch` (blocking), then
// updates the branch of all those tasks and rebuilds their review baselines
// from the new HEAD. On failure the reviews are unfrozen unchanged.
//
// Switches are serialized per checkout: while one is running, another call
// for the same root returns ErrSwitchInProgress. The returned function must be
// called exactly once.
func (m *WorkspaceManager) BeginBranchSwitch(root string) (func(ctx context.Context, name string) error, error) {
	runOp, err := m.BeginCheckoutOp(root)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, name string) error {
		return runOp(ctx, name, func(ctx context.Context) error {
			return m.backend.GitSwitchBranch(ctx, root, name)
		})
	}, nil
}

// BeginCheckoutOp freezes every workspace review sharing root before running an
// operation that may move HEAD or rewrite the working tree (branch switch,
// create+switch, PR checkout, merge, pull, commit, stash pop). The returned
// function must be called exactly once.
func (m *WorkspaceManager) BeginCheckoutOp(root string) (func(ctx context.Context, fallbackBranch string, op func(context.Context) error) error, error) {
	root = filepath.Clean(root)
	m.mu.Lock()
	if m.switching[root] {
		m.mu.Unlock()
		return nil, ErrSwitchInProgress
	}
	if m.switching == nil {
		m.switching = map[string]bool{}
	}
	m.switching[root] = true
	var targets []*Workspace
	for _, ws := range m.workspaces {
		if filepath.Clean(ws.Root) == root {
			targets = append(targets, ws)
		}
	}
	m.mu.Unlock()
	for _, ws := range targets {
		ws.Review.BeginRebase()
	}
	return func(ctx context.Context, fallbackBranch string, op func(context.Context) error) error {
		released := false
		defer func() {
			if !released {
				for _, ws := range targets {
					_ = ws.Review.EndRebase(context.Background(), false)
				}
			}
			m.mu.Lock()
			delete(m.switching, root)
			m.mu.Unlock()
			m.emitChange()
		}()
		before, beforeErr := m.backend.GitReadStatus(ctx, root)
		opErr := op(ctx)
		after, afterErr := m.backend.GitReadStatus(ctx, root)
		if opErr != nil {
			// git exits non-zero for failures after the worktree was updated
			// too (post-checkout hooks), so only an unchanged, confirmed HEAD
			// proves the old baselines are still valid.
			unchanged := beforeErr == nil && afterErr == nil && sameCheckout(before, after)
			if unchanged {
				for _, ws := range targets {
					_ = ws.Review.EndRebase(ctx, false)
				}
				released = true
				return opErr
			}
		}
		if afterErr == nil && after.Branch != "" {
			m.mu.Lock()
			for _, ws := range targets {
				ws.Branch = after.Branch
			}
			m.mu.Unlock()
		} else if opErr == nil && fallbackBranch != "" {
			m.mu.Lock()
			for _, ws := range targets {
				ws.Branch = fallbackBranch
			}
			m.mu.Unlock()
		}
		// Rebuild (or, if git cannot be read, clear) every baseline.
		var rebuildErr error
		for _, ws := range targets {
			if err := ws.Review.EndRebase(ctx, true); err != nil && rebuildErr == nil {
				rebuildErr = err
			}
		}
		released = true
		var errs []error
		if opErr != nil {
			errs = append(errs, fmt.Errorf("%w: %v", ErrSwitchIncomplete, opErr))
			if afterErr != nil {
				errs = append(errs, fmt.Errorf("%w: %v", ErrCheckoutUnconfirmed, afterErr))
			}
		}
		if rebuildErr != nil {
			errs = append(errs, fmt.Errorf("%w: %v", ErrReviewRebuild, rebuildErr))
		}
		return errors.Join(errs...)
	}, nil
}

// syncCheckoutBranch records the branch a status read found for root on every
// task using that checkout, e.g. after a terminal `git switch` or once git can
// be read again after an unconfirmed switch. Branch-keyed PR details follow
// the label automatically. Must not be called with m.mu held.
func (m *WorkspaceManager) syncCheckoutBranch(root, branch string) {
	if branch == "" {
		return
	}
	root = filepath.Clean(root)
	changed := false
	m.mu.Lock()
	for _, ws := range m.workspaces {
		if filepath.Clean(ws.Root) == root && ws.Branch != branch {
			ws.Branch = branch
			changed = true
		}
	}
	m.mu.Unlock()
	if changed {
		m.emitChange()
	}
}

// syncCheckoutBranchIfIdle updates ws.Branch only when no checkout op is
// actively running for root, preventing TOCTOU races with BeginCheckoutOp.
func (m *WorkspaceManager) syncCheckoutBranchIfIdle(root, branch string) bool {
	if branch == "" {
		return false
	}
	root = filepath.Clean(root)
	changed := false
	m.mu.Lock()
	if m.switching[root] {
		m.mu.Unlock()
		return false
	}
	for _, ws := range m.workspaces {
		if filepath.Clean(ws.Root) == root && ws.Branch != branch {
			ws.Branch = branch
			changed = true
		}
	}
	m.mu.Unlock()
	if changed {
		m.emitChange()
	}
	return changed
}

// sameCheckout reports whether two status reads show the same HEAD commit and branch.
func sameCheckout(a, b gitservice.Status) bool {
	return a.Head == b.Head && a.Branch == b.Branch && a.Detached == b.Detached && a.HasCommits == b.HasCommits
}

// WorkspaceBranch returns the branch recorded for a workspace under the manager lock.
func (m *WorkspaceManager) WorkspaceBranch(ws *Workspace) string {
	if ws == nil {
		return ""
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return ws.Branch
}

func (m *WorkspaceManager) Workspaces() []*Workspace {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*Workspace, len(m.workspaces))
	copy(out, m.workspaces)
	return out
}

// PaneReferences captures the pane set while mux clients may be changing
// the layout. Only thread-safe agent status accessors may be read afterwards.
func (m *WorkspaceManager) PaneReferences() map[int]*Pane {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make(map[int]*Pane)
	for _, ws := range m.workspaces {
		for id, p := range ws.Panes {
			out[id] = p
		}
	}
	return out
}

func (m *WorkspaceManager) WorkspaceStatuses() []WorkspaceStatus {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]WorkspaceStatus, 0, len(m.workspaces))
	for _, ws := range m.workspaces {
		st := WorkspaceStatus{
			WorkspaceID: ws.ID,
			Title:       ws.DisplayTitle(),
			Branch:      ws.Branch,
			IsWorktree:  ws.IsWorktree,
			Active:      ws.ID == m.activeWSID,
			PaneCount:   len(ws.Panes),
			TabCount:    len(ws.tabs),
			Tabs:        make([]WorkspaceTabStatus, 0, len(ws.tabs)),
		}
		if ws.Review != nil {
			st.ReviewFiles = ws.Review.Summary().PendingFiles
		}
		for i, tab := range ws.tabs {
			ts := tabStatusLocked(ws, tab, i)
			st.RunningCount += ts.RunningCount
			st.PermCount += ts.PermCount
			if ts.HasError {
				st.HasError = true
			}
			st.Tabs = append(st.Tabs, ts)
		}
		out = append(out, st)
	}
	return out
}

func (m *WorkspaceManager) GlobalStats() GlobalStats {
	m.mu.RLock()
	var g GlobalStats
	g.Workspaces = len(m.workspaces)
	for _, ws := range m.workspaces {
		g.TotalPanes += len(ws.Panes)
		if ws.Review != nil {
			g.PendingReviews += ws.Review.Summary().PendingFiles
		}
		for _, p := range ws.Panes {
			if p.Agent != nil {
				g.ActiveAgents++
				as := p.Agent.summary()
				if as.TurnActive {
					g.RunningAgents++
				}
				g.PendingPermissions += len(as.Permissions)
			}
			if p.Kind == PaneTerminal {
				if ext := p.ExternalAgentStatus(); ext != nil {
					g.ActiveAgents++
					switch ext.State {
					case "running":
						g.RunningAgents++
					case "permission":
						g.PendingPermissions++
					}
				}
				g.Terminals += len(p.Terms)
			}
		}
	}
	inb := m.inbox
	m.mu.RUnlock()
	if inb != nil {
		g.UnreadInbox = inb.UnreadCount("human", 0)
	}
	return g
}

// SwitchWorkspaceByIndex activates 1-based workspace slot.
func (m *WorkspaceManager) SwitchWorkspaceByIndex(slot int) bool {
	m.mu.Lock()
	if slot < 1 || slot > len(m.workspaces) {
		m.mu.Unlock()
		return false
	}
	m.activeWSID = m.workspaces[slot-1].ID
	m.mu.Unlock()
	m.emitChange()
	return true
}

func (m *WorkspaceManager) SwitchWorkspaceByID(id int) bool {
	m.mu.Lock()
	for _, ws := range m.workspaces {
		if ws.ID == id {
			m.activeWSID = ws.ID
			m.mu.Unlock()
			m.emitChange()
			return true
		}
	}
	m.mu.Unlock()
	return false
}

// CreateSharedWorkspace creates a new workspace sharing the main repository root.
func (m *WorkspaceManager) CreateSharedWorkspace(title string, initialKind PaneKind) (*Workspace, *Pane) {
	return m.CreateSharedWorkspaceIn(title, initialKind, true)
}

// CreateSharedWorkspaceIn creates a new shared workspace and optionally switches global activeWSID to it.
func (m *WorkspaceManager) CreateSharedWorkspaceIn(title string, initialKind PaneKind, activate bool) (*Workspace, *Pane) {
	if initialKind == "" {
		initialKind = PaneAgent
	}
	// Read git status before taking the lock: it spawns a subprocess and
	// every render path needs m.mu.
	branch := ""
	if st, err := m.backend.GitReadStatus(context.Background(), m.root); err == nil {
		branch = st.Branch
	}
	m.mu.Lock()
	if strings.TrimSpace(title) == "" {
		title = fmt.Sprintf("workspace-%d", m.nextWSID)
	}
	ws, p := m.newWorkspaceLocked(title, m.root, false, branch, "", initialKind)
	m.workspaces = append(m.workspaces, ws)
	if activate {
		m.activeWSID = ws.ID
	}
	wsID := ws.ID
	m.mu.Unlock()
	m.publishEvent(daemon.MuxEvent{Type: "workspace.created", WorkspaceID: wsID, Detail: title})
	m.emitChange()
	return ws, p
}

// CreateWorktreeWorkspace creates a Git worktree on a new branch and opens an isolated workspace for it.
func (m *WorkspaceManager) CreateWorktreeWorkspace(ctx context.Context, name, baseRef string, initialKind PaneKind) (*Workspace, *Pane, error) {
	return m.CreateWorktreeWorkspaceWithOptions(ctx, WorktreeCreateOptions{
		Name:        name,
		BaseRef:     baseRef,
		InitialKind: initialKind,
		Activate:    true,
	})
}

// CreateWorktreeWorkspaceIn creates a Git worktree workspace and optionally switches global activeWSID to it.
func (m *WorkspaceManager) CreateWorktreeWorkspaceIn(ctx context.Context, name, baseRef string, initialKind PaneKind, activate bool) (*Workspace, *Pane, error) {
	return m.CreateWorktreeWorkspaceWithOptions(ctx, WorktreeCreateOptions{
		Name:        name,
		BaseRef:     baseRef,
		InitialKind: initialKind,
		Activate:    activate,
	})
}

// CreateWorktreeWorkspaceWithOptions creates a Git worktree workspace and runs
// configured worktree copyFiles and setup commands (subject to TrustedFolders).
func (m *WorkspaceManager) CreateWorktreeWorkspaceWithOptions(ctx context.Context, opts WorktreeCreateOptions) (*Workspace, *Pane, error) {
	initialKind := opts.InitialKind
	if initialKind == "" {
		initialKind = PaneAgent
	}
	slug := gitservice.SanitizeWorktreeSlug(opts.Name)
	branch := opts.Name
	if !strings.Contains(branch, "/") {
		branch = "dodo/" + slug
	}
	wtDir := filepath.Join(m.root, ".worktrees", slug)
	info, err := gitservice.AddWorktree(ctx, m.root, wtDir, branch, opts.BaseRef)
	if err != nil {
		return nil, nil, err
	}

	m.mu.RLock()
	cfg := m.cfg
	m.mu.RUnlock()

	var copyRes WorktreeCopyResult
	var copyErr error
	skippedUntrusted := !opts.NoSetup && !cfg.Worktree.HasLifecycle() && cfg.HasUntrustedSkippedKey("worktree")
	if !opts.NoSetup && len(cfg.Worktree.CopyFiles) > 0 {
		copyRes, copyErr = CopyWorktreeFiles(m.root, info.Path, cfg.Worktree.CopyFiles)
	}

	m.mu.Lock()
	ws, p := m.newWorkspaceLocked(slug, info.Path, true, info.Branch, opts.BaseRef, initialKind)
	if skippedUntrusted {
		ws.SetSetupStatus(&WorktreeSetupStatus{
			State:     "skipped_untrusted",
			Message:   "worktree copyFiles/setup skipped (trust workspace in Settings to enable)",
			UpdatedAt: time.Now(),
		})
	} else if copyErr != nil {
		ws.SetSetupStatus(&WorktreeSetupStatus{
			State:       "failed",
			CopiedFiles: append([]string(nil), copyRes.Copied...),
			Message:     "copyFiles failed: " + copyErr.Error(),
			UpdatedAt:   time.Now(),
		})
	}
	m.workspaces = append(m.workspaces, ws)
	if opts.Activate {
		m.activeWSID = ws.ID
	}
	wsID := ws.ID
	m.mu.Unlock()
	m.publishEvent(daemon.MuxEvent{Type: "workspace.created", WorkspaceID: wsID, Detail: slug})
	m.emitChange()

	if !opts.NoSetup && copyErr == nil && !skippedUntrusted {
		if setupErr := m.runWorktreeSetupLifecycle(ctx, ws, cfg, copyRes, opts.WaitSetup); setupErr != nil && opts.WaitSetup {
			return ws, p, setupErr
		}
	}
	if opts.WaitSetup && copyErr != nil {
		return ws, p, copyErr
	}
	return ws, p, nil
}

// AttachExistingWorktreeWorkspace attaches an existing Git worktree directory
// on disk as a workspace (used by session resurrection when the worktree already
// exists so we never fail with git.ErrWorktreeExists).
func (m *WorkspaceManager) AttachExistingWorktreeWorkspace(ctx context.Context, title, wtDir, branch, baseRef string, initialKind PaneKind) (*Workspace, *Pane, error) {
	if initialKind == "" {
		initialKind = PaneAgent
	}
	wtDir = filepath.Clean(strings.TrimSpace(wtDir))
	if wtDir == "" {
		return nil, nil, errors.New("worktree path is required")
	}
	st, err := os.Stat(wtDir)
	if err != nil || !st.IsDir() {
		return nil, nil, fmt.Errorf("worktree directory %q does not exist", wtDir)
	}
	if gs, gerr := m.backend.GitReadStatus(ctx, wtDir); gerr == nil && gs.Branch != "" {
		branch = gs.Branch
	}
	if strings.TrimSpace(title) == "" {
		title = filepath.Base(wtDir)
	}
	m.mu.Lock()
	ws, p := m.newWorkspaceLocked(title, wtDir, true, branch, baseRef, initialKind)
	m.workspaces = append(m.workspaces, ws)
	m.activeWSID = ws.ID
	wsID := ws.ID
	m.mu.Unlock()
	m.publishEvent(daemon.MuxEvent{Type: "workspace.created", WorkspaceID: wsID, Detail: title})
	m.emitChange()
	return ws, p, nil
}

// ResetLastWorkspace replaces the sole remaining workspace wsID with a fresh
// default workspace on m.root after stopping all panes/shells/agents of wsID.
func (m *WorkspaceManager) ResetLastWorkspace(wsID int) error {
	branch := ""
	if st, err := m.backend.GitReadStatus(context.Background(), m.root); err == nil {
		branch = st.Branch
	}
	m.mu.Lock()
	idx := -1
	for i, ws := range m.workspaces {
		if ws.ID == wsID {
			idx = i
			break
		}
	}
	if idx < 0 {
		m.mu.Unlock()
		return fmt.Errorf("workspace %d not found", wsID)
	}
	oldWS := m.workspaces[idx]
	panes := make([]*Pane, 0, len(oldWS.Panes)+1)
	for _, p := range oldWS.Panes {
		panes = append(panes, p)
	}
	if oldWS.Floating != nil && oldWS.Floating.Pane != nil {
		panes = append(panes, oldWS.Floating.Pane)
	}
	freshWS, _ := m.newWorkspaceLocked("main", m.root, false, branch, "", PaneAgent)
	m.workspaces[idx] = freshWS
	m.activeWSID = freshWS.ID
	m.mu.Unlock()

	for _, p := range panes {
		if p != nil {
			var tabID int
			if p.tab != nil {
				tabID = p.tab.ID
			}
			m.publishEvent(daemon.MuxEvent{Type: "pane.closed", WorkspaceID: oldWS.ID, TabID: tabID, PaneID: p.ID, PaneUID: p.UID})
		}
		closePaneResources(p)
	}
	m.publishEvent(daemon.MuxEvent{Type: "workspace.closed", WorkspaceID: oldWS.ID, Detail: oldWS.DisplayTitle()})
	m.emitChange()
	return nil
}

func (m *WorkspaceManager) defaultShellBaseTitleLocked() string {
	shell := m.cfg.Shell
	if shell == "" {
		shell = terminal.DefaultShell()
	}
	base := filepath.Base(shell)
	if base == "" {
		return "shell"
	}
	return base
}

func (m *WorkspaceManager) applyPaneRenameLocked(p *Pane, trimmed string) {
	if p == nil {
		return
	}
	p.CustomTitle = trimmed
	if p.Kind != PaneTerminal {
		return
	}
	if trimmed == "" {
		fallback := m.defaultShellBaseTitleLocked()
		for _, t := range p.Terms {
			if t == nil {
				continue
			}
			t.VTMu.Lock()
			t.CustomTitle = false
			if t.Session != nil && t.Session.Title != "" && !looksLikeHostCWDTitle(t.Session.Title, t.Session.CWD) {
				t.Title = t.Session.Title
			} else {
				t.Title = fallback
			}
			t.VTMu.Unlock()
		}
		return
	}
	if t := p.ActiveTerminal(); t != nil {
		t.SetTitleState(trimmed, true)
	}
}

func (m *WorkspaceManager) RenamePane(paneID int, title string) bool {
	if m == nil || paneID <= 0 {
		return false
	}
	trimmed := strings.TrimSpace(title)
	m.mu.Lock()
	var found bool
	for _, ws := range m.workspaces {
		p := ws.Panes[paneID]
		if p == nil {
			continue
		}
		m.applyPaneRenameLocked(p, trimmed)
		found = true
		break
	}
	m.mu.Unlock()
	if found {
		m.emitChange()
	}
	return found
}

// PaneCustomTitle returns the user-assigned custom title for paneID, or "".
func (m *WorkspaceManager) PaneCustomTitle(paneID int) string {
	if m == nil || paneID <= 0 {
		return ""
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, ws := range m.workspaces {
		if p := ws.Panes[paneID]; p != nil {
			if p.CustomTitle != "" {
				return p.CustomTitle
			}
			if p.Kind == PaneTerminal {
				if t := p.ActiveTerminal(); t != nil {
					if title, custom := t.TitleSnapshot(); custom && strings.TrimSpace(title) != "" {
						return strings.TrimSpace(title)
					}
				}
			}
			return ""
		}
	}
	return ""
}

// PaneDisplayTitle returns the current display title of paneID (custom title if set, else auto title).
func (m *WorkspaceManager) PaneDisplayTitle(paneID int) string {
	if m == nil || paneID <= 0 {
		return ""
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, ws := range m.workspaces {
		if p := ws.Panes[paneID]; p != nil {
			ps, _, _, _ := paneStatusLocked(p, false, false)
			return ps.Title
		}
	}
	return ""
}

// CloseWorkspace closes a workspace and stops its shells and agents (refuses
// closing the last remaining workspace). It never touches the disk; use
// RemoveWorktree afterwards to delete a worktree workspace's directory.
//
// The closed *Workspace is left untouched: renderers may still hold it while it
// is being detached, so it must not be mutated here.
func (m *WorkspaceManager) CloseWorkspace(wsID int) error {
	m.mu.Lock()
	if len(m.workspaces) <= 1 {
		m.mu.Unlock()
		return fmt.Errorf("cannot close the last workspace")
	}
	idx := -1
	for i, ws := range m.workspaces {
		if ws.ID == wsID {
			idx = i
			break
		}
	}
	if idx < 0 {
		m.mu.Unlock()
		return fmt.Errorf("workspace %d not found", wsID)
	}
	ws := m.workspaces[idx]
	panes := make([]*Pane, 0, len(ws.Panes)+1)
	for _, p := range ws.Panes {
		panes = append(panes, p)
	}
	if ws.Floating != nil && ws.Floating.Pane != nil {
		panes = append(panes, ws.Floating.Pane)
	}
	m.workspaces = append(m.workspaces[:idx], m.workspaces[idx+1:]...)
	if m.activeWSID == ws.ID {
		nextIdx := idx
		if nextIdx >= len(m.workspaces) {
			nextIdx = len(m.workspaces) - 1
		}
		m.activeWSID = m.workspaces[nextIdx].ID
	}
	m.mu.Unlock()

	for _, p := range panes {
		if p != nil {
			var tabID int
			if p.tab != nil {
				tabID = p.tab.ID
			}
			m.publishEvent(daemon.MuxEvent{Type: "pane.closed", WorkspaceID: ws.ID, TabID: tabID, PaneID: p.ID, PaneUID: p.UID})
		}
		closePaneResources(p)
	}
	m.publishEvent(daemon.MuxEvent{Type: "workspace.closed", WorkspaceID: ws.ID})
	m.emitChange()
	return nil
}

// ErrWorktreeKept reports that a workspace was closed but its worktree could not be removed.
var ErrWorktreeKept = errors.New("workspace closed, but worktree kept")

// WorktreeChangedError reports that a worktree's uncommitted changes differ from
// the ones the user confirmed discarding, so the forced removal was not run.
type WorktreeChangedError struct {
	Current gitservice.WorktreeSnapshot
}

func (e *WorktreeChangedError) Error() string {
	return fmt.Sprintf("uncommitted changes differ from the confirmed ones (now %d change(s))", e.Current.Len())
}

// RemoveWorktree deletes the directory of an already closed worktree workspace;
// its branch is always kept. With confirmed == nil the removal is safe and git
// refuses a dirty worktree. Otherwise the removal is forced, but only if the
// worktree's changes still equal confirmed, i.e. exactly what the user agreed to
// discard; if not, the returned error wraps a *WorktreeChangedError carrying the
// current changes. Every failure wraps ErrWorktreeKept.
func (m *WorkspaceManager) RemoveWorktree(ctx context.Context, root string, confirmed *gitservice.WorktreeSnapshot) error {
	return m.RemoveWorktreeWithOptions(ctx, root, confirmed, WorktreeRemoveOptions{})
}

// RemoveWorktreeWithOptions runs configured worktree teardown commands (unless
// opts.NoTeardown is set) and removes the worktree directory safely.
func (m *WorkspaceManager) RemoveWorktreeWithOptions(ctx context.Context, root string, confirmed *gitservice.WorktreeSnapshot, opts WorktreeRemoveOptions) error {
	kept := func(err error) error { return fmt.Errorf("%w: %w", ErrWorktreeKept, err) }
	m.mu.RLock()
	for _, ws := range m.workspaces {
		if filepath.Clean(ws.Root) == filepath.Clean(root) {
			m.mu.RUnlock()
			return kept(fmt.Errorf("workspace %q still uses %s", ws.DisplayTitle(), root))
		}
	}
	cfg := m.cfg
	m.mu.RUnlock()

	force := confirmed != nil || opts.Force
	if confirmed != nil {
		// Re-read right before removing: shells, agents or the user may have
		// written files since the confirmation was shown.
		current, err := gitservice.SnapshotWorktreeChanges(ctx, root)
		if err != nil {
			return kept(err)
		}
		if !current.Equal(*confirmed) {
			return kept(&WorktreeChangedError{Current: current})
		}
	}
	if !opts.NoTeardown && len(cfg.Worktree.Teardown) > 0 {
		branch := ""
		if st, err := m.backend.GitReadStatus(ctx, root); err == nil {
			branch = st.Branch
		}
		timeout := time.Duration(cfg.Worktree.EffectiveTeardownTimeoutSec()) * time.Second
		if _, err := runWorktreeLifecycleCommands(ctx, worktreeHookRunOpts{
			Phase:        "teardown",
			RepoRoot:     m.root,
			WorktreeRoot: root,
			Branch:       branch,
			Shell:        cfg.Shell,
			Timeout:      timeout,
			Commands:     cfg.Worktree.Teardown,
		}); err != nil && !opts.Force {
			return kept(err)
		}
	}
	if err := gitservice.RemoveWorktree(ctx, m.root, root, force, false); err != nil {
		return kept(err)
	}
	return nil
}

func closePaneResources(p *Pane) {
	if p == nil {
		return
	}
	if p.Agent != nil {
		p.Agent.Close()
	}
	for _, t := range p.Terms {
		t.VTMu.Lock()
		sess := t.Session
		t.Session = nil
		t.VTMu.Unlock()
		if sess != nil {
			sess.Close()
		}
	}
}

// SplitActive splits the active pane along axis and creates a new pane of kind.
func (m *WorkspaceManager) SplitActive(axis SplitAxis, kind PaneKind) (*Pane, error) {
	m.mu.Lock()
	ws := m.activeWorkspaceLocked()
	if ws == nil {
		m.mu.Unlock()
		return nil, fmt.Errorf("no active workspace")
	}
	p := m.splitPaneLocked(ws, ws.ActivePane(), axis, kind, 0.50)
	m.mu.Unlock()
	m.emitChange()
	return p, nil
}

func (m *WorkspaceManager) splitPaneLocked(ws *Workspace, target *Pane, axis SplitAxis, kind PaneKind, ratio float64) *Pane {
	return m.splitPaneWithOptsLocked(ws, target, axis, kind, ratio, false, terminalSpawnOpts{})
}

func (m *WorkspaceManager) splitPaneWithOptsLocked(ws *Workspace, target *Pane, axis SplitAxis, kind PaneKind, ratio float64, before bool, termOpts terminalSpawnOpts) *Pane {
	if kind == "" {
		kind = PaneTerminal
	}
	if ratio <= 0 {
		ratio = 0.50
	}
	tab := target.tab
	m.ensureVisibleLocked(target)
	tab.ZoomedPaneID = 0
	p := m.newPaneWithOptsLocked(ws, tab, kind, termOpts)
	tab.Layout.SplitLeafAt(target.ID, axis, p.ID, ratio, before)
	if ws.ID == m.activeWSID && tab.ActivePaneID != 0 && tab.ActivePaneID != p.ID {
		m.lastPaneID = tab.ActivePaneID
	}
	tab.ActivePaneID = p.ID
	return p
}

// CloseActivePane closes the active pane (returns error if it's the last pane in the workspace).
func (m *WorkspaceManager) CloseActivePane() error {
	m.mu.Lock()
	ws := m.activeWorkspaceLocked()
	if ws == nil {
		m.mu.Unlock()
		return fmt.Errorf("no active workspace")
	}
	err := m.closePaneLocked(ws, ws.ActivePaneID)
	m.mu.Unlock()
	if err == nil {
		m.emitChange()
	}
	return err
}

// ClosePane closes a specific pane by ID in any workspace.
func (m *WorkspaceManager) ClosePane(paneID int) error {
	m.mu.Lock()
	for _, ws := range m.workspaces {
		if _, ok := ws.Panes[paneID]; ok {
			err := m.closePaneLocked(ws, paneID)
			m.mu.Unlock()
			if err == nil {
				m.emitChange()
			}
			return err
		}
	}
	m.mu.Unlock()
	return fmt.Errorf("pane p%d not found", paneID)
}

// CloseActiveTerminalTab closes the active tab inside a terminal pane; if it was the
// last tab, cascades to closing the pane, its workspace tab, its workspace, or
// invoking the last-pane exit handler when it was the sole remaining pane.
func (m *WorkspaceManager) CloseActiveTerminalTab(paneID int) error {
	m.mu.Lock()
	var ws *Workspace
	var p *Pane
	for _, cand := range m.workspaces {
		if cp := cand.Panes[paneID]; cp != nil {
			ws, p = cand, cp
			break
		}
	}
	if ws == nil || p == nil || p.Kind != PaneTerminal {
		m.mu.Unlock()
		return fmt.Errorf("terminal pane not found")
	}
	tab := p.ActiveTerminal()
	lastPane, err := m.closeTerminalTabCascadeLocked(ws, p, tab)
	m.mu.Unlock()
	if lastPane && m.emitLastPaneExited() {
		return nil
	}
	if err == nil {
		m.emitChange()
	}
	return err
}

// RestartActiveTerminalTab replaces an exited terminal tab with a fresh shell.
func (m *WorkspaceManager) RestartActiveTerminalTab(paneID int) {
	m.mu.Lock()
	var ws *Workspace
	var p *Pane
	for _, cand := range m.workspaces {
		if cp := cand.Panes[paneID]; cp != nil {
			ws, p = cand, cp
			break
		}
	}
	if ws == nil || p == nil || p.Kind != PaneTerminal {
		m.mu.Unlock()
		return
	}
	if old := p.ActiveTerminal(); old != nil {
		for i, t := range p.Terms {
			if t == old {
				p.Terms = append(p.Terms[:i], p.Terms[i+1:]...)
				if old.Session != nil {
					go old.Session.Close()
				}
				break
			}
		}
	}
	m.spawnTerminalTabLocked(ws, p, "")
	m.mu.Unlock()
	m.emitChange()
}

func (m *WorkspaceManager) workspaceIndexLocked(ws *Workspace) int {
	for i, cand := range m.workspaces {
		if cand == ws {
			return i
		}
	}
	return -1
}

func (m *WorkspaceManager) closeTerminalTabLocked(ws *Workspace, p *Pane, target *TerminalTab) error {
	_, err := m.closeTerminalTabCascadeLocked(ws, p, target)
	return err
}

func (m *WorkspaceManager) closeTerminalTabCascadeLocked(ws *Workspace, p *Pane, target *TerminalTab) (bool, error) {
	if ws == nil || p == nil {
		return false, fmt.Errorf("terminal pane not found")
	}
	wsIdx := m.workspaceIndexLocked(ws)
	if wsIdx < 0 {
		return false, nil
	}
	if _, stillExists := ws.Panes[p.ID]; !stillExists {
		return false, nil
	}
	if target != nil {
		targetIdx := -1
		for i, t := range p.Terms {
			if t == target {
				targetIdx = i
				break
			}
		}
		if targetIdx < 0 {
			// Stale callback for a terminal tab that was already closed or restarted.
			return false, nil
		}
		if len(p.Terms) > 1 {
			t := p.Terms[targetIdx]
			p.Terms = append(p.Terms[:targetIdx], p.Terms[targetIdx+1:]...)
			if p.ActiveTab >= len(p.Terms) {
				p.ActiveTab = len(p.Terms) - 1
			}
			t.VTMu.Lock()
			sess := t.Session
			t.Session = nil
			t.VTMu.Unlock()
			if sess != nil {
				go sess.Close()
			}
			return false, nil
		}
	}
	if p.tab != nil && (p.tab.hiddenIndex(p.ID) >= 0 || len(p.tab.Layout.LeafIDs()) > 1) {
		return false, m.closePaneLocked(ws, p.ID)
	}
	// If this pane is the only visible pane in its tab but valid hidden panes exist,
	// promote the first valid hidden pane instead of destroying hidden work.
	if p.tab != nil && len(p.tab.Hidden) > 0 {
		tab := p.tab
		var promoted *HiddenPane
		for len(tab.Hidden) > 0 {
			cand := tab.Hidden[0]
			tab.Hidden = tab.Hidden[1:]
			if cand != nil && ws.Panes[cand.PaneID] != nil {
				promoted = cand
				break
			}
		}
		if promoted != nil {
			delete(ws.Panes, p.ID)
			tab.Layout = &LayoutNode{PaneID: promoted.PaneID}
			tab.ActivePaneID = promoted.PaneID
			tab.ZoomedPaneID = 0
			m.publishEvent(daemon.MuxEvent{Type: "pane.closed", WorkspaceID: ws.ID, TabID: tab.ID, PaneID: p.ID, PaneUID: p.UID})
			go closePaneResources(p)
			return false, nil
		}
	}
	// If this pane is the sole pane in a workspace tab and other tabs exist, close the tab.
	if p.tab != nil && len(ws.tabs) > 1 {
		tab := p.tab
		idx := -1
		for i, t := range ws.tabs {
			if t == tab {
				idx = i
				break
			}
		}
		if idx >= 0 {
			delete(ws.Panes, p.ID)
			ws.tabs = append(ws.tabs[:idx], ws.tabs[idx+1:]...)
			if tab == ws.WorkspaceTab {
				ws.WorkspaceTab = ws.tabs[min(idx, len(ws.tabs)-1)]
			}
			m.publishEvent(daemon.MuxEvent{Type: "pane.closed", WorkspaceID: ws.ID, TabID: tab.ID, PaneID: p.ID, PaneUID: p.UID})
			go closePaneResources(p)
			return false, nil
		}
	}
	// Keep the workspace alive if a floating popup is currently open in it so a
	// background terminal exiting cannot kill the active popup or quit the app.
	if ws.Floating != nil {
		return false, fmt.Errorf("cannot close workspace while popup is open")
	}
	// If this pane is the sole pane in the workspace and other workspaces exist, close the workspace.
	if len(m.workspaces) > 1 {
		panes := make([]*Pane, 0, len(ws.Panes))
		for _, wp := range ws.Panes {
			panes = append(panes, wp)
		}
		m.workspaces = append(m.workspaces[:wsIdx], m.workspaces[wsIdx+1:]...)
		if m.activeWSID == ws.ID {
			m.activeWSID = m.workspaces[min(wsIdx, len(m.workspaces)-1)].ID
		}
		for _, wp := range panes {
			if wp != nil {
				var wpTabID int
				if wp.tab != nil {
					wpTabID = wp.tab.ID
				}
				m.publishEvent(daemon.MuxEvent{Type: "pane.closed", WorkspaceID: ws.ID, TabID: wpTabID, PaneID: wp.ID, PaneUID: wp.UID})
			}
		}
		m.publishEvent(daemon.MuxEvent{Type: "workspace.closed", WorkspaceID: ws.ID})
		for _, wp := range panes {
			go closePaneResources(wp)
		}
		return false, nil
	}
	return true, fmt.Errorf("cannot close the only pane in workspace")
}

func (m *WorkspaceManager) closePaneLocked(ws *Workspace, paneID int) error {
	p := ws.Panes[paneID]
	if p == nil {
		return fmt.Errorf("pane p%d not found", paneID)
	}
	tab := p.tab
	if idx := tab.hiddenIndex(paneID); idx >= 0 {
		tab.Hidden = append(tab.Hidden[:idx], tab.Hidden[idx+1:]...)
		delete(ws.Panes, paneID)
		m.publishEvent(daemon.MuxEvent{Type: "pane.closed", WorkspaceID: ws.ID, TabID: tab.ID, PaneID: paneID, PaneUID: p.UID})
		go closePaneResources(p)
		return nil
	}
	leaves := tab.Layout.LeafIDs()
	if len(leaves) <= 1 {
		// Promote the first valid hidden pane if this tab still has hidden panes.
		if len(tab.Hidden) > 0 {
			var promoted *HiddenPane
			for len(tab.Hidden) > 0 {
				cand := tab.Hidden[0]
				tab.Hidden = tab.Hidden[1:]
				if cand != nil && ws.Panes[cand.PaneID] != nil {
					promoted = cand
					break
				}
			}
			if promoted != nil {
				delete(ws.Panes, paneID)
				tab.Layout = &LayoutNode{PaneID: promoted.PaneID}
				tab.ActivePaneID = promoted.PaneID
				tab.ZoomedPaneID = 0
				m.publishEvent(daemon.MuxEvent{Type: "pane.closed", WorkspaceID: ws.ID, TabID: tab.ID, PaneID: paneID, PaneUID: p.UID})
				go closePaneResources(p)
				return nil
			}
		}
		// If this pane is the sole pane in its tab and other tabs exist, close the tab.
		if len(ws.tabs) > 1 {
			idx := -1
			for i, t := range ws.tabs {
				if t == tab {
					idx = i
					break
				}
			}
			if idx >= 0 {
				delete(ws.Panes, paneID)
				ws.tabs = append(ws.tabs[:idx], ws.tabs[idx+1:]...)
				if tab == ws.WorkspaceTab {
					ws.WorkspaceTab = ws.tabs[min(idx, len(ws.tabs)-1)]
				}
				m.publishEvent(daemon.MuxEvent{Type: "pane.closed", WorkspaceID: ws.ID, TabID: tab.ID, PaneID: paneID, PaneUID: p.UID})
				go closePaneResources(p)
				return nil
			}
		}
		return fmt.Errorf("cannot close the only pane in workspace")
	}
	newRoot, ok := RemoveLeaf(tab.Layout, paneID)
	if !ok || newRoot == nil {
		return fmt.Errorf("pane p%d not found", paneID)
	}
	delete(ws.Panes, paneID)
	tab.Layout = newRoot
	if tab.ZoomedPaneID == paneID || (tab.ZoomedPaneID > 0 && tab.Layout.FindLeaf(tab.ZoomedPaneID) == nil) {
		tab.ZoomedPaneID = 0
	}
	if tab.ActivePaneID == paneID {
		tab.ActivePaneID = tab.Layout.LeafIDs()[0]
	}
	m.publishEvent(daemon.MuxEvent{Type: "pane.closed", WorkspaceID: ws.ID, TabID: tab.ID, PaneID: paneID, PaneUID: p.UID})
	go closePaneResources(p)
	return nil
}

func (m *WorkspaceManager) ToggleZoom() bool {
	m.mu.Lock()
	ws := m.activeWorkspaceLocked()
	if ws == nil {
		m.mu.Unlock()
		return false
	}
	if ws.ZoomedPaneID == ws.ActivePaneID {
		ws.ZoomedPaneID = 0
	} else {
		ws.ZoomedPaneID = ws.ActivePaneID
	}
	zoomed := ws.ZoomedPaneID != 0
	m.mu.Unlock()
	m.emitChange()
	return zoomed
}

func (m *WorkspaceManager) Navigate(dir NavDir) bool {
	m.mu.Lock()
	ws := m.activeWorkspaceLocked()
	if ws == nil || ws.ZoomedPaneID != 0 {
		m.mu.Unlock()
		return false
	}
	ids := ws.Layout.LeafIDs()
	rects := make(map[int]Rect, len(ids))
	for _, id := range ids {
		if p := ws.Panes[id]; p != nil && p.Rect.W > 0 && p.Rect.H > 0 {
			rects[id] = p.Rect
		}
	}
	nextID, ok := NavigateRects(rects, ws.ActivePaneID, dir)
	if ok {
		if ws.ActivePaneID != 0 && ws.ActivePaneID != nextID {
			m.lastPaneID = ws.ActivePaneID
		}
		ws.ActivePaneID = nextID
		m.publishEvent(daemon.MuxEvent{Type: "pane.focused", WorkspaceID: ws.ID, TabID: ws.WorkspaceTab.ID, PaneID: nextID})
	}
	m.mu.Unlock()
	if ok {
		m.emitChange()
	}
	return ok
}

func (m *WorkspaceManager) ResizeActive(dir NavDir, delta float64) bool {
	m.mu.Lock()
	ws := m.activeWorkspaceLocked()
	if ws == nil {
		m.mu.Unlock()
		return false
	}
	ok := ResizePane(ws.Layout, ws.ActivePaneID, dir, delta)
	m.mu.Unlock()
	if ok {
		m.emitChange()
	}
	return ok
}

func (m *WorkspaceManager) FocusPane(paneID int) bool {
	m.mu.Lock()
	for _, ws := range m.workspaces {
		if p := ws.Panes[paneID]; p != nil {
			m.focusPaneLocked(ws, p)
			m.mu.Unlock()
			m.emitChange()
			return true
		}
	}
	m.mu.Unlock()
	return false
}

func (m *WorkspaceManager) focusPaneLocked(ws *Workspace, p *Pane) {
	if aws := m.activeWorkspaceLocked(); aws != nil && aws.ActivePaneID != 0 && aws.ActivePaneID != p.ID {
		m.lastPaneID = aws.ActivePaneID
	}
	m.ensureVisibleLocked(p)
	m.activeWSID = ws.ID
	ws.WorkspaceTab = p.tab
	ws.ActivePaneID = p.ID
	if ws.ZoomedPaneID != p.ID {
		ws.ZoomedPaneID = 0
	}
	m.publishEvent(daemon.MuxEvent{Type: "pane.focused", WorkspaceID: ws.ID, TabID: p.tab.ID, PaneID: p.ID})
}

// AddTerminalTab adds a new shell tab to the active (or first) terminal pane.
func (m *WorkspaceManager) AddTerminalTab() *TerminalTab {
	m.mu.Lock()
	ws := m.activeWorkspaceLocked()
	if ws == nil {
		m.mu.Unlock()
		return nil
	}
	p := ws.ActivePane()
	if p == nil || p.Kind != PaneTerminal {
		p = ws.FindPaneByKind(PaneTerminal)
	}
	if p == nil {
		if idx := ws.hiddenIndexByKind(PaneTerminal); idx >= 0 {
			p = ws.Panes[ws.Hidden[idx].PaneID]
			m.ensureVisibleLocked(p)
		}
	}
	if p == nil {
		m.mu.Unlock()
		p = m.FocusKind(PaneTerminal)
		if p == nil {
			return nil
		}
		return p.ActiveTerminal()
	}
	tab := m.spawnTerminalTabLocked(ws, p, "")
	ws.ActivePaneID = p.ID
	m.mu.Unlock()
	m.emitChange()
	return tab
}

// JumpToPendingPermission focuses the first workspace & pane (Agent or Terminal
// with an external agent hook) that has a pending permission request.
func (m *WorkspaceManager) JumpToPendingPermission() (*Workspace, *Pane, *PendingPermission) {
	m.mu.Lock()
	for _, ws := range m.workspaces {
		for _, tab := range ws.tabs {
			for _, id := range tab.allPaneIDs() {
				p := ws.Panes[id]
				if p == nil {
					continue
				}
				if p.Agent != nil {
					snap := p.Agent.summary()
					if len(snap.Permissions) > 0 {
						m.focusPaneLocked(ws, p)
						tab.ZoomedPaneID = 0
						m.mu.Unlock()
						m.emitChange()
						return ws, p, snap.Permissions[0]
					}
				}
				if ext := p.ExternalAgentStatus(); ext != nil && ext.State == "permission" {
					title := ext.Message
					if title == "" {
						title = ext.Agent + " waiting for approval"
					}
					perm := &PendingPermission{
						ID:        fmt.Sprintf("ext-perm-%d", p.ID),
						AgentName: ext.Agent,
						ToolName:  ext.Tool,
						Title:     title,
						CreatedAt: ext.UpdatedAt,
					}
					m.focusPaneLocked(ws, p)
					tab.ZoomedPaneID = 0
					m.mu.Unlock()
					m.emitChange()
					return ws, p, perm
				}
			}
		}
	}
	m.mu.Unlock()
	return nil, nil, nil
}

// Close tears down every agent session, terminal PTY, background task, and backend cleanly.
func (m *WorkspaceManager) Close() {
	if m.closed.Swap(true) {
		return
	}
	m.stopBackgroundDrain()
	m.stopGroupFeedback()
	m.closeGroups()
	m.bgMu.Lock()
	m.bgClosed = true
	cancel := m.bgCancel
	m.bgMu.Unlock()
	if cancel != nil {
		cancel()
	}
	close(m.termInspectStop)
	<-m.termInspectDone
	close(m.termDrainStop)
	// Ensure termDrainOnce won't spawn a new goroutine after Close, and wait if it did.
	drainerStarted := true
	m.termDrainOnce.Do(func() { drainerStarted = false })
	if drainerStarted {
		<-m.termDrainDone
	}
	m.mu.Lock()
	var panes []*Pane
	for _, ws := range m.workspaces {
		for _, p := range ws.Panes {
			panes = append(panes, p)
		}
		if ws.Floating != nil && ws.Floating.Pane != nil {
			panes = append(panes, ws.Floating.Pane)
			ws.Floating = nil
		}
		ws.Panes = nil
	}
	m.workspaces = nil
	m.mu.Unlock()
	for _, p := range panes {
		closePaneResources(p)
	}
	m.stopTermEventWorker()
	// Wait for tracked background goroutines (e.g. initial RefreshTree) to finish
	// before closing the backend so Windows directory watchers/handles cannot resurrect.
	m.bgWG.Wait()
	if m.backend != nil {
		_ = m.backend.Close()
	}
}

// SetActiveTerminalTab switches the active sub-tab within terminal paneID
// under WorkspaceManager's lock and nudges background drain for newly hidden tabs.
func (m *WorkspaceManager) SetActiveTerminalTab(paneID, idx int) bool {
	m.mu.Lock()
	changed := false
	for _, ws := range m.workspaces {
		p := ws.Panes[paneID]
		if p == nil && ws.Floating != nil && ws.Floating.Pane != nil && ws.Floating.Pane.ID == paneID {
			p = ws.Floating.Pane
		}
		if p != nil && p.Kind == PaneTerminal && idx >= 0 && idx < len(p.Terms) {
			if p.ActiveTab != idx {
				p.ActiveTab = idx
				changed = true
			}
			break
		}
	}
	m.mu.Unlock()
	if changed {
		m.emitChange()
	}
	return changed
}
