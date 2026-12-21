package tui

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"dodo/internal/clipboard"
	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/daemon"
	"dodo/internal/terminal"
	"dodo/internal/workspace"
	"github.com/gdamore/tcell/v3"
)

const (
	sidebarDefaultWidth    = 24
	sidebarMinWidth        = 14
	sidebarMaxWidth        = 44
	sidebarHideThreshold   = 4
	defaultMouseFlags      = tcell.MouseButtonEvents | tcell.MouseDragEvents
	keyFrameMinInterval    = 4 * time.Millisecond
	inputFrameMinInterval  = time.Second / 60
	notifyFrameMinInterval = time.Second / 30
	maxEventBatchDrain     = 64
)

// Avoid waiting a full background output frame for interactive shell echo.
func terminalFrameInterval(lastInput time.Time) time.Duration {
	if time.Since(lastInput) < 40*time.Millisecond {
		return keyFrameMinInterval
	}
	return inputFrameMinInterval
}

func sidebarMaxForScreen(screenW int) int {
	byCanvas := screenW - 24 // at least 24 cols for canvas
	byRatio := (screenW * 2) / 5
	lim := min(sidebarMaxWidth, byCanvas, byRatio)
	if lim < sidebarMinWidth {
		return max(8, min(sidebarMinWidth, screenW/3))
	}
	return lim
}

// FocusTarget is a strongly-typed focus enum replacing the old 20+ string focus model.
type FocusTarget uint8

const (
	FocusAgentInput FocusTarget = iota
	FocusAgentLog
	FocusTerminal
	FocusDiff
	FocusFiles
	FocusConfig
	FocusInbox
	FocusSidebar
	FocusGroupInput
	FocusGroupLog
)

func (f FocusTarget) Label() string {
	switch f {
	case FocusAgentInput:
		return "Agent"
	case FocusAgentLog:
		return "Agent (Scroll)"
	case FocusTerminal:
		return "Terminal"
	case FocusDiff:
		return "Diff Review"
	case FocusFiles:
		return "Files (RO)"
	case FocusConfig:
		return "Settings"
	case FocusInbox:
		return "Inbox"
	case FocusSidebar:
		return "Workspaces"
	case FocusGroupInput:
		return "Group"
	case FocusGroupLog:
		return "Group (Scroll)"
	default:
		return "Agent"
	}
}

type clickTarget struct {
	rect core.Rect
	fn   func()
}

type scrollbarTarget struct {
	rect     core.Rect
	total    int
	visible  int
	offset   int // 0 = top, maxOffset = max(0, total-visible)
	onScroll func(topOffset int)
}

type scrollbarDragState struct {
	target     scrollbarTarget
	grabOffset int // pointer offset from top of thumb
	clientID   uint64
}

type tabDragHit struct {
	rect   core.Rect
	wsID   int
	tabID  int
	index  int // 0-based tab index
	label  string
	active bool
}

type tabDragState struct {
	wsID      int
	tabID     int
	label     string
	origIndex int
	reordered bool
	startX    int
	startY    int
	curX      int
	curY      int
	dragging  bool
	drop      paneDropTarget
	clientID  uint64
}

type paneHeaderHit struct {
	rect   core.Rect
	wsID   int
	tabID  int
	paneID int
	label  string
}

type paneDragState struct {
	wsID         int
	tabID        int
	paneID       int
	label        string
	startX       int
	startY       int
	curX         int
	curY         int
	targetPaneID int
	drop         paneDropTarget
	dragging     bool
	clientID     uint64
}

// AppOptions configures a new TUI workbench instance.
type AppOptions struct {
	Manager                   *core.WorkspaceManager
	Config                    config.Config
	Screen                    tcell.Screen
	ColorTTY                  *terminal.ColorTty
	Daemon                    *daemon.Server
	Headless                  bool
	Version                   string
	SessionAutoSave           bool
	PauseAutoSaveUntilRestore bool
	StartupToast              string
	RestoreSidebarOpen        *bool
	RestoreSidebarWidth       int
	OnQuit                    func()
}

// sidebarTabKey scopes sidebar tab expansion by (workspaceID, tabID) because
// tab IDs are monotonic per workspace rather than globally unique.
type sidebarTabKey struct {
	wsID  int
	tabID int
}

// App is the clean presentation & input-routing shell for dodo.
type App struct {
	launchChecked        bool
	launchRoot           string
	launchTools          []launchTool
	hookedRoot           string
	hookedTools          []launchTool
	mgr                  *core.WorkspaceManager
	cfg                  config.Config
	screen               renderSurface
	rawScreen            tcell.Screen // non-nil only in standalone mode
	colorSource          terminalColorSource
	daemon               *daemon.Server
	headless             bool
	version              string
	sessionAutoSave      bool
	pauseSessionAutoSave bool
	sessionSaver         *core.SessionAutoSaver
	uiStateMu            sync.RWMutex
	savedSideOpen        bool
	savedSideWidth       int

	palette         Palette
	styles          Styles
	themeCache      map[string]builtThemeCacheEntry
	cfgRevision     uint64
	terminalColors  terminal.DefaultColors
	terminalScheme  terminal.ColorScheme
	noColor         bool
	lowColor        bool
	themePreviewing bool
	ascii           bool
	clip            clipboard.Clipboard
	clipWriteFn     func(string) bool
	localMux        clipboard.Multiplexer
	localTerm       string

	// Layout & focus state
	focus               FocusTarget
	windowFocused       bool
	focusedTermTab      *core.TerminalTab
	focusedTermSess     *terminal.Session
	sidebarOpen         bool
	sidebarManual       bool
	sidebarWidth        int // 0 = auto default; >0 = user-resized width within [min, max]
	sidebarIdx          int
	sidebarScroll       int
	sidebarFollowCursor bool
	sidebarListRect     core.Rect
	sidebarTotalRows    int
	zen                 bool
	recentViews         [4]int
	launcher            launcherState
	sidebarMode         sidebarMode
	groupList           sidebarGroupList
	showArchivedGroups  bool
	sidebarAnchor       sidebarSelection
	sidebarExpanded     map[int]bool           // workspaces explicitly expanded in sidebar
	sidebarTabExpanded  map[sidebarTabKey]bool // multi-tab workspace tabs explicitly expanded to show panes
	prefix              string                 // armed chord prefix (e.g. "ctrl+space")
	bindings            map[string]string
	termLocked          bool // Zellij-style passthrough lock for FocusTerminal
	lockedPending       []*tcell.EventKey
	paste               pasteState
	keyRouter           *keyRouter
	mru                 *mruStore
	compHistory         *composerHistoryStore

	// Per-pane / per-workspace lightweight view state
	agentViews      map[int]*agentPaneView
	termViews       map[int]*termPaneView
	diffViews       map[int]*diffPaneView
	filesViews      map[int]*filesPaneView
	configViews     map[int]*configPaneView
	inboxViews      map[int]*inboxPaneView
	groupViews      map[int]*groupPaneView
	prStates        map[string]*prState         // gh pull request cache keyed by workspace root
	issueStates     map[string]*issueState      // gh issue cache keyed by workspace root
	historyStates   map[string]*gitHistoryState // git commit/branch/stash cache keyed by workspace root
	prSeq           uint64                      // monotonic gh/git request id; rejects stale results
	harnessDetectFn func(config.HarnessDetectOptions) []config.ExternalHarnessStatus

	// Modal overlay (Tier 1 input) with hierarchical back stack
	modal         *Modal
	modalStack    []*Modal
	formModal     *FormModal
	gitPushing    map[string]bool
	inModalAction bool

	// Per-frame geometry & mouse hitboxes
	inDrawFrame         bool
	frameStatusesValid  bool
	frameStatuses       []core.WorkspaceStatus
	frameStatsValid     bool
	frameStats          core.GlobalStats
	topBarRect          core.Rect
	tabStripEndX        int
	sidebarRect         core.Rect
	sidebarDivider      core.Rect
	canvasRect          core.Rect
	bottomBarRect       core.Rect
	dividers            []core.Divider
	groupRailDividers   []groupRailDividerHit
	dragSidebar         bool
	dragDivider         *core.LayoutNode
	dragGroupRailPaneID int
	dragGroupRailBounds core.Rect
	dragAxis            core.SplitAxis
	dragBounds          core.Rect
	dragClientID        uint64
	dragScrollbar       *scrollbarDragState
	dragTab             *tabDragState
	dragPane            *paneDragState
	ptyMousePaneID      int
	ptyMouseClientID    uint64
	sel                 textSelection
	lastMouseBtns       tcell.ButtonMask
	lastChromeAt        time.Time
	lastChromeX         int
	lastChromeY         int
	lastPaneHeaderID    int
	clicks              []clickTarget
	rightClicks         []clickTarget
	doubleClicks        []clickTarget
	scrollbars          []scrollbarTarget
	tabHits             []tabDragHit
	paneHeaders         []paneHeaderHit
	popupClicks         []clickTarget
	inPopupRender       bool
	activeTiledFrame    core.Rect
	tiledPaneCount      int
	tabPaneStatus       paneBarStatus
	paneRects           map[int]core.Rect
	paneContentRects    map[int]core.Rect

	// Transient toast notification, history & animation
	paneReturn        notificationReturn
	toast             string
	toastLevel        ToastLevel
	toastAt           time.Time
	toastUntil        time.Time
	toastHistory      []toastEntry
	animFrame         int
	lastInboxNoticeID uint64
	clipSeq           atomic.Uint64
	clipWriteMu       sync.Mutex
	branchPickerSeq   uint64
	resumeSeq         uint64

	// Per-pane visual attention rings & desktop notification emitter (OSC 9/99/777)
	attention    paneAttentionTracker
	notifyWriter io.Writer // optional override for deterministic tests

	// Automatic fsnotify config watcher & non-destructive error banner state
	cfgWatcher               *config.ConfigWatcher
	configWatchErr           string
	configWatchErrPath       string
	lastWatchedWorkspaceRoot string

	// Event loop channels & tracked background task lifecycle
	notifyCh               chan struct{}
	termNotifyCh           chan struct{}
	moreTermOutput         bool
	termDataCh             chan struct{}
	readyTabs              readyTabQueue
	clipReadyCh            chan struct{}
	pendingClipMu          sync.Mutex
	pendingClipText        string
	hasPendingClip         bool
	postCh                 chan func()
	quitCh                 chan struct{}
	quitOnce               sync.Once
	quitFlag               atomic.Bool
	clearSnapshotOnExit    atomic.Bool
	preserveSnapshotOnExit atomic.Bool
	loopRunning            atomic.Bool
	detachReq              bool
	projects               projectPanel

	bgMu     sync.Mutex
	bgClosed bool
	bgCtx    context.Context
	bgCancel context.CancelFunc
	bgWG     sync.WaitGroup

	// Active daemon attachment state
	mirror             *mirrorScreen
	nextClientID       uint64
	activeClientID     uint64
	lastActiveClientID uint64
	attachedCount      int
	screenMu           sync.Mutex

	// Read-only view selector (used in independent multi-client mode and per-frame Draw snapshot).
	viewOverride bool
	viewWSID     int
	viewTabID    int
	curView      core.ViewSnapshot
}

// New creates a TUI App bound to opts.Manager.
func New(opts AppOptions) *App {
	cfg := opts.Config
	if cfg.Shell == "" {
		cfg = config.Default()
	}
	caps := terminal.DetectCurrentIconCapabilities()
	ascii := config.ResolveActivityIcons(cfg.ActivityIcons, caps) == "ascii"

	sidebarOpen := true
	if opts.RestoreSidebarOpen != nil {
		sidebarOpen = *opts.RestoreSidebarOpen
	}
	bgCtx, bgCancel := context.WithCancel(context.Background())
	a := &App{
		mgr:                  opts.Manager,
		cfg:                  cfg,
		screen:               opts.Screen,
		rawScreen:            opts.Screen,
		daemon:               opts.Daemon,
		headless:             opts.Headless,
		version:              opts.Version,
		sessionAutoSave:      opts.SessionAutoSave,
		pauseSessionAutoSave: opts.PauseAutoSaveUntilRestore,
		ascii:                ascii,
		clip:                 clipboard.Clipboard{},
		focus:                FocusAgentInput,
		windowFocused:        true,
		sidebarOpen:          sidebarOpen,
		sidebarWidth:         opts.RestoreSidebarWidth,
		sidebarFollowCursor:  true,
		savedSideOpen:        sidebarOpen,
		savedSideWidth:       opts.RestoreSidebarWidth,
		sidebarExpanded:      map[int]bool{},
		sidebarTabExpanded:   map[sidebarTabKey]bool{},
		mru:                  loadMRUStore(cfg.FilePath),
		compHistory:          loadComposerHistoryStore(cfg.FilePath),
		agentViews:           map[int]*agentPaneView{},
		termViews:            map[int]*termPaneView{},
		diffViews:            map[int]*diffPaneView{},
		filesViews:           map[int]*filesPaneView{},
		configViews:          map[int]*configPaneView{},
		inboxViews:           map[int]*inboxPaneView{},
		groupViews:           map[int]*groupPaneView{},
		notifyCh:             make(chan struct{}, 1),
		termNotifyCh:         make(chan struct{}, 1),
		termDataCh:           make(chan struct{}, 1),
		clipReadyCh:          make(chan struct{}, 1),
		postCh:               make(chan func(), 64),
		quitCh:               make(chan struct{}),
		bgCtx:                bgCtx,
		bgCancel:             bgCancel,
	}
	if a.daemon != nil && a.mgr != nil {
		root := a.mgr.Root()
		a.projects.names = map[string]string{root: workspace.ProjectName(root)}
	}
	if opts.ColorTTY != nil {
		a.colorSource = opts.ColorTTY
	} else if opts.Screen != nil {
		if tty, ok := opts.Screen.Tty(); ok {
			if cs, ok := tty.(terminalColorSource); ok {
				a.colorSource = cs
			}
		}
	}
	if a.colorSource != nil {
		a.colorSource.SetOnChange(a.Notify)
	}
	a.terminalColors, a.terminalScheme, a.noColor, a.lowColor = a.readTerminalEnvironment()
	a.palette, a.styles = buildThemeWithOptions(cfg.Theme, a.themeBuildOpts())
	a.syncTerminalThemeColors()
	invalidKeys := a.rebuildKeybindings()
	if len(cfg.LoadWarnings) > 0 {
		a.ToastWithLevel(ToastWarn, "Config warning: "+cfg.LoadWarnings[0], 6*time.Second)
	} else if len(invalidKeys) > 0 {
		a.ToastWithLevel(ToastWarn, "Ignored invalid keybinding: "+invalidKeys[0], 6*time.Second)
	} else if opts.StartupToast != "" {
		a.ToastWithLevel(ToastInfo, opts.StartupToast, 6*time.Second)
	}
	if opts.Manager != nil {
		opts.Manager.SetUIStateProvider(a.uiStateSnapshot)
		a.lastWatchedWorkspaceRoot = a.activeWorkspaceRoot()
		if latestID, _ := opts.Manager.LatestInboxNotice(); latestID > 0 {
			a.lastInboxNoticeID = latestID
		}
		opts.Manager.SetClipboardHandler(a.enqueueTerminalClipboard)
		if !opts.Headless {
			opts.Manager.SetLastPaneExitedHandler(a.RequestQuit)
		}
		if cfg.SidebarShowPanes {
			a.expandAllSidebarNodes()
		}
	}
	if opts.Daemon != nil && opts.Manager != nil {
		a.InstallDaemonHandlers()
	}
	return a
}

func (a *App) signalTerminalDataReady(tab *core.TerminalTab) {
	a.readyTabs.add(tab)
	select {
	case a.termDataCh <- struct{}{}:
	default:
	}
}

func (a *App) enqueueTerminalClipboard(text string) {
	if text == "" {
		return
	}
	a.pendingClipMu.Lock()
	a.pendingClipText = text
	a.hasPendingClip = true
	a.pendingClipMu.Unlock()
	select {
	case a.clipReadyCh <- struct{}{}:
	default:
	}
}

func (a *App) drainPendingClipboard() {
	a.pendingClipMu.Lock()
	if !a.hasPendingClip {
		a.pendingClipMu.Unlock()
		return
	}
	text := a.pendingClipText
	a.pendingClipText = ""
	a.hasPendingClip = false
	a.pendingClipMu.Unlock()
	if text != "" {
		a.HandleTerminalClipboard(text)
	}
}

// Notify signals the event loop to repaint on the next tick/iteration.
func (a *App) Notify() {
	select {
	case a.notifyCh <- struct{}{}:
	default:
	}
}

// NotifyTerm signals that a visible terminal has buffered PTY output ready for
// bounded draining on the next rendered frame. Unlike Notify, it does not write
// daemon state metadata to disk.
func (a *App) NotifyTerm() {
	select {
	case a.termNotifyCh <- struct{}{}:
	default:
	}
}

// Post schedules fn to run safely on the single UI event loop.
func (a *App) Post(fn func()) {
	if fn == nil {
		return
	}
	select {
	case a.postCh <- fn:
	case <-a.quitCh:
	}
}

// ToastLevel classifies bottom-bar toast notifications with semantic styling.
type ToastLevel uint8

const (
	ToastInfo ToastLevel = iota
	ToastSuccess
	ToastWarn
	ToastError
)

type toastEntry struct {
	Text  string
	Level ToastLevel
	At    time.Time
}

func (a *App) syncSavedUIState() {
	a.uiStateMu.Lock()
	a.savedSideOpen = a.sidebarOpen
	a.savedSideWidth = a.sidebarWidth
	a.uiStateMu.Unlock()
}

func (a *App) uiStateSnapshot() *core.WorkbenchUIState {
	a.uiStateMu.RLock()
	open := a.savedSideOpen
	width := a.savedSideWidth
	a.uiStateMu.RUnlock()
	return &core.WorkbenchUIState{
		SidebarOpen:  &open,
		SidebarWidth: width,
	}
}

func (a *App) saveSessionSnapshotNow() {
	if a.mgr == nil {
		return
	}
	a.pauseSessionAutoSave = false
	if a.sessionSaver != nil {
		a.sessionSaver.SetPaused(false)
	}
	a.syncSavedUIState()
	path, snap, err := a.mgr.SaveWorkbenchSnapshot("", a.uiStateSnapshot())
	if err != nil {
		a.Toast("Save session failed: " + err.Error())
		return
	}
	a.Toast(fmt.Sprintf("Saved session (%d workspace(s)) -> %s", len(snap.Workspaces), filepath.Base(path)))
}

func (a *App) restoreSessionSnapshotNow() {
	if a.mgr == nil {
		return
	}
	path := a.mgr.SessionSnapshotPath()
	snap, err := core.LoadWorkbenchSnapshot(path)
	if err != nil {
		a.Toast("No saved session: " + err.Error())
		return
	}
	res, err := a.mgr.RestoreWorkbenchSnapshot(context.Background(), snap)
	if err != nil {
		a.Toast("Restore session failed: " + err.Error())
		return
	}
	a.pauseSessionAutoSave = false
	if a.sessionSaver != nil {
		a.sessionSaver.SetPaused(false)
	}
	if res.SidebarOpen != nil {
		a.sidebarOpen = *res.SidebarOpen
	}
	if res.SidebarWidth > 0 {
		a.sidebarWidth = res.SidebarWidth
	}
	a.syncSavedUIState()
	a.SyncFocusWithActivePane()
	a.Toast(fmt.Sprintf("Restored %d workspace(s), %d tab(s), %d pane(s)", res.Workspaces, res.Tabs, res.Panes))
}

const maxToastHistory = 50

func classifyToastLevel(msg string) ToastLevel {
	low := strings.ToLower(strings.TrimSpace(msg))
	switch {
	case strings.Contains(low, "failed"),
		strings.Contains(low, "error"),
		strings.Contains(low, "invalid"),
		strings.Contains(low, "cannot "),
		strings.HasPrefix(low, "✕ "),
		strings.HasPrefix(low, "x ["):
		return ToastError
	case strings.Contains(low, "warning"),
		strings.Contains(low, "warn"),
		strings.Contains(low, "reloading"),
		strings.Contains(low, "permission needed"),
		strings.Contains(low, "unknown prefix"),
		strings.Contains(low, "shadowed"),
		strings.Contains(low, "truncated"),
		strings.Contains(low, "internal only"),
		strings.HasPrefix(low, "⚠ "),
		strings.HasPrefix(low, "! ["):
		return ToastWarn
	case strings.HasPrefix(low, "saved"),
		strings.HasPrefix(low, "copied"),
		strings.HasPrefix(low, "accepted"),
		strings.HasPrefix(low, "rejected"),
		strings.HasPrefix(low, "refreshed"),
		strings.HasPrefix(low, "switched"),
		strings.HasPrefix(low, "resumed"),
		strings.HasPrefix(low, "installed"),
		strings.HasPrefix(low, "uninstalled"),
		strings.HasPrefix(low, "cleared"),
		strings.HasPrefix(low, "marked"),
		strings.HasPrefix(low, "focused"),
		strings.HasPrefix(low, "inserted"),
		strings.HasPrefix(low, "sent "),
		strings.HasPrefix(low, "restarted"),
		strings.HasPrefix(low, "config reloaded"),
		strings.HasPrefix(low, "created"),
		strings.HasPrefix(low, "removed"),
		strings.HasPrefix(low, "allowed"),
		strings.HasPrefix(low, "✓ "):
		return ToastSuccess
	default:
		return ToastInfo
	}
}

// ToastWithLevel records a leveled toast in history and displays it in the bottom bar.
func (a *App) ToastWithLevel(level ToastLevel, msg string, ttl time.Duration) {
	msg = strings.TrimSpace(msg)
	if msg == "" {
		return
	}
	if ttl <= 0 {
		ttl = 3 * time.Second
	}
	now := time.Now()
	a.toast = msg
	a.toastLevel = level
	a.toastAt = now
	a.toastUntil = now.Add(ttl)
	a.recordToastHistory(level, msg, now)
}

func (a *App) recordToastHistory(level ToastLevel, msg string, at time.Time) {
	if n := len(a.toastHistory); n > 0 {
		last := &a.toastHistory[n-1]
		if last.Text == msg && last.Level == level && at.Sub(last.At) < time.Second {
			last.At = at
			return
		}
	}
	a.toastHistory = append(a.toastHistory, toastEntry{Text: msg, Level: level, At: at})
	if len(a.toastHistory) > maxToastHistory {
		a.toastHistory = append([]toastEntry(nil), a.toastHistory[len(a.toastHistory)-maxToastHistory:]...)
	}
}

// Toast displays a brief transient message in the bottom bar, automatically
// inferring its semantic severity level and recording it in toastHistory.
func (a *App) Toast(msg string) {
	a.ToastWithLevel(classifyToastLevel(msg), msg, 3*time.Second)
}

func (a *App) ToastInfo(msg string)    { a.ToastWithLevel(ToastInfo, msg, 3*time.Second) }
func (a *App) ToastSuccess(msg string) { a.ToastWithLevel(ToastSuccess, msg, 3*time.Second) }
func (a *App) ToastWarn(msg string)    { a.ToastWithLevel(ToastWarn, msg, 4*time.Second) }
func (a *App) ToastError(msg string)   { a.ToastWithLevel(ToastError, msg, 5*time.Second) }

func (a *App) openToastHistoryModal() {
	if len(a.toastHistory) == 0 {
		a.ToastInfo("No recent notifications")
		return
	}
	items := make([]ModalItem, 0, len(a.toastHistory))
	for i := len(a.toastHistory) - 1; i >= 0; i-- {
		e := a.toastHistory[i]
		badge := "info"
		switch e.Level {
		case ToastSuccess:
			badge = "ok"
		case ToastWarn:
			badge = "warn"
		case ToastError:
			badge = "error"
		}
		txt := e.Text
		items = append(items, ModalItem{
			Label:  a.cleanASCII(txt),
			Detail: e.At.Local().Format("15:04:05"),
			Badge:  badge,
			Action: func() {
				a.copyToClipboard(txt, "notification")
			},
		})
	}
	a.openModal(&Modal{
		Title:       "Notification & Toast History",
		Placeholder: "Filter notifications" + a.ellipsis(),
		Hint:        "Enter copies entry" + a.dotSep() + "Esc closes",
		Filterable:  true,
		mouseSelect: true,
		Items:       items,
	})
}

// RequestQuit stops the main event loop and cancels in-flight UI background tasks.
// Explicit quit marks the saved workbench session snapshot for cleanup unless
// RequestQuitPreservingSnapshot (or a keep-session shutdown RPC) was invoked.
func (a *App) RequestQuit() {
	if !a.preserveSnapshotOnExit.Load() {
		a.clearSnapshotOnExit.Store(true)
	}
	a.quitFlag.Store(true)
	a.bgMu.Lock()
	a.bgClosed = true
	cancel := a.bgCancel
	a.bgMu.Unlock()
	if cancel != nil {
		cancel()
	}
	a.quitOnce.Do(func() { close(a.quitCh) })
}

// RequestQuitPreservingSnapshot requests shutdown while keeping/flushing the
// saved workbench session snapshot (used for SIGTERM/SIGINT and keep-session restarts).
func (a *App) RequestQuitPreservingSnapshot() {
	a.preserveSnapshotOnExit.Store(true)
	a.clearSnapshotOnExit.Store(false)
	a.RequestQuit()
}

// Close cancels all tracked App background tasks (gh/git/files/diff/config) and
// waits for them to exit cleanly so working directories and subprocesses are
// released before teardown.
func (a *App) Close() {
	a.RequestQuit()
	a.bgWG.Wait()
}

// spawnBG runs fn in a tracked goroutine bound to the App's cancellable lifecycle context.
func (a *App) spawnBG(fn func(context.Context)) {
	if fn == nil {
		return
	}
	a.bgMu.Lock()
	if a.bgClosed {
		a.bgMu.Unlock()
		return
	}
	ctx := a.bgCtx
	if ctx == nil {
		ctx = context.Background()
	}
	a.bgWG.Add(1)
	a.bgMu.Unlock()
	go func() {
		defer a.bgWG.Done()
		fn(ctx)
	}()
}

func (a *App) activeWorkspaceRoot() string {
	if a.mgr == nil {
		return ""
	}
	if ws := a.currentWorkspace(); ws != nil {
		return ws.Root
	}
	return a.mgr.Root()
}

func (a *App) startConfigWatcher() *config.ConfigWatcher {
	if a.cfg.FilePath == "" {
		return nil
	}
	w, err := config.NewConfigWatcher(config.LoadOptions{
		GlobalPath:    a.cfg.FilePath,
		WorkspaceRoot: a.activeWorkspaceRoot(),
	})
	if err != nil {
		return nil
	}
	a.cfgWatcher = w
	return w
}

func (a *App) handleConfigWatchEvent(ev config.WatchEvent) {
	if ev.Err != nil {
		a.configWatchErr = ev.Err.Error()
		a.configWatchErrPath = ev.ChangedPath
		a.Toast("Config error (keeping last valid config): " + ev.Err.Error())
		return
	}
	a.configWatchErr = ""
	a.configWatchErrPath = ""
	invalidKeys := a.applyLoadedConfig(ev.Config, false)
	if len(ev.Config.LoadWarnings) == 0 && len(invalidKeys) == 0 {
		a.Toast("Config auto-reloaded")
	}
}

func (a *App) markConfigSelfWrite() {
	if a.cfgWatcher != nil {
		a.cfgWatcher.MarkSelfWrite()
	}
}

func (a *App) notifyConfigChanged(path string) {
	a.markConfigSelfWrite()
	if path == "" {
		return
	}
	excludeID := ""
	if a.daemon != nil {
		excludeID = a.daemon.ID()
	}
	go func(p, ex string) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		daemon.NotifyConfigChanged(ctx, p, ex)
	}(path, excludeID)
}

// reloadAfterGlobalSave reloads effective layered config (global + project + env + secrets)
// right after an in-process global save so Config.Sources, project overrides, and backend
// secrets stay synchronized without overwriting the caller's toast or disrupting test flags.
func (a *App) reloadAfterGlobalSave() bool {
	if a.cfg.FilePath == "" {
		return false
	}
	fresh, err := config.LoadWithOptions(config.LoadOptions{
		GlobalPath:    a.cfg.FilePath,
		WorkspaceRoot: a.activeWorkspaceRoot(),
	})
	if err != nil {
		return false
	}
	prevIcons := a.cfg.ActivityIcons
	prevASCII := a.ascii
	a.configWatchErr = ""
	a.configWatchErrPath = ""
	_ = a.applyLoadedConfigQuiet(fresh, false)
	if fresh.ActivityIcons == prevIcons {
		a.ascii = prevASCII
	}
	return true
}

func (a *App) applyLoadedConfigQuiet(fresh config.Config, forceMCPReconcile bool) []string {
	a.cfg = fresh
	a.themePreviewing = false
	for _, v := range a.configViews {
		if v != nil {
			v.themePreviewActive = false
			v.themePresets = nil
		}
	}
	if fresh.Theme.IsAuto() || strings.EqualFold(fresh.Theme.Name, "terminal-default") {
		a.requestTerminalColorProbe()
	}
	a.terminalColors, a.terminalScheme, a.noColor, a.lowColor = a.readTerminalEnvironment()
	a.palette, a.styles = buildThemeWithOptions(fresh.Theme, a.themeBuildOpts())
	invalidKeys := a.rebuildKeybindings()
	a.syncEffectiveASCII()
	a.setMouseCapture(fresh.MouseCapture)
	if a.mirror != nil {
		a.mirror.setPolicy(fresh.WindowSizePolicy)
	}
	split := fresh.AgentReview.EffectiveViewMode() == "split"
	for _, dv := range a.diffViews {
		if dv != nil {
			dv.sideBySide = split
		}
	}
	a.invalidateConfigMCPCache()
	if a.mgr != nil {
		tc := a.paletteToTerminalColors()
		if forceMCPReconcile {
			a.mgr.ReloadConfigWithTerminalColors(fresh, tc)
		} else {
			a.mgr.UpdateConfigWithTerminalColors(fresh, tc)
		}
	}
	a.cfgRevision++
	if a.themeCache != nil {
		clear(a.themeCache)
	}
	for _, cv := range a.configViews {
		if cv != nil {
			cv.wsMCPDone = false
			cv.secPermDone = false
			cv.trustCacheKey = ""
			cv.modCountKey = ""
			cv.searchableKey = ""
			cv.themePresets = nil
			a.refreshConfigHarnessesAsync(cv)
			if cv.skillsDone {
				a.refreshConfigSkills(cv)
			}
		}
	}
	return invalidKeys
}

// SetTheme applies a theme preset live and optionally persists it to config.json.
func (a *App) SetTheme(name string, persist bool) {
	preset, ok := config.FindThemeInConfig(a.cfg.FilePath, name)
	if !ok {
		return
	}
	if persist && a.cfg.FilePath != "" {
		if err := config.SaveTheme(a.cfg.FilePath, name); err != nil {
			a.Toast("Theme save failed: " + err.Error())
			return
		}
		a.notifyConfigChanged(a.cfg.FilePath)
	}
	a.themePreviewing = false
	a.cfg.Theme = a.mergedThemeCandidate(preset)
	a.cfgRevision++
	if a.cfg.Theme.IsAuto() || strings.EqualFold(name, "terminal-default") {
		a.requestTerminalColorProbe()
		a.terminalColors, a.terminalScheme, a.noColor, a.lowColor = a.readTerminalEnvironment()
	}
	a.palette, a.styles = a.buildThemeCached(a.cfg.Theme, nil)
	if a.mgr != nil {
		a.mgr.UpdateConfigWithTerminalColors(a.cfg, a.paletteToTerminalColors())
	}
	label := preset.Label
	if a.cfg.Theme.IsAuto() && a.palette.ResolvedName != "" {
		label = fmt.Sprintf("%s (%s)", preset.Label, a.palette.ResolvedName)
	}
	a.Toast("Theme: " + label)
}

// reloadConfig reloads layered global + project config + secrets from disk and applies them live.
func (a *App) reloadConfig(announce bool) {
	if a.cfg.FilePath == "" {
		if announce {
			a.Toast("No config file path configured")
		}
		return
	}
	config.InvalidateExternalThemeCache()
	fresh, err := config.LoadWithOptions(config.LoadOptions{
		GlobalPath:    a.cfg.FilePath,
		WorkspaceRoot: a.activeWorkspaceRoot(),
	})
	if err != nil {
		a.configWatchErr = err.Error()
		a.configWatchErrPath = a.cfg.FilePath
		a.Toast("Reload config failed: " + err.Error())
		return
	}
	a.configWatchErr = ""
	a.configWatchErrPath = ""
	a.applyLoadedConfig(fresh, announce)
}

func (a *App) applyLoadedConfig(fresh config.Config, announce bool) []string {
	invalidKeys := a.applyLoadedConfigQuiet(fresh, true)
	if len(fresh.LoadWarnings) > 0 {
		a.Toast("Config reloaded (warning: " + fresh.LoadWarnings[0] + ")")
	} else if len(invalidKeys) > 0 {
		a.Toast("Config reloaded (ignored invalid keybinding: " + invalidKeys[0] + ")")
	} else if announce {
		a.Toast("Config reloaded")
	}
	return invalidKeys
}

// persistNativeConfig atomically updates the global on-disk nativeAgent section
// (running mutate once, validating, and preserving nested JSONC comments), then
// reloads the effective layered config so Sources and project overrides stay accurate.
func (a *App) bumpConfigRevision() {
	a.cfgRevision++
	for _, cv := range a.configViews {
		if cv != nil {
			cv.modCountKey = ""
			cv.searchableKey = ""
			cv.trustCacheKey = ""
		}
	}
}

func (a *App) updateManagerConfig() {
	a.bumpConfigRevision()
	if a.mgr != nil {
		a.mgr.UpdateConfig(a.cfg)
	}
}

func (a *App) persistNativeConfig(mutate func(na *config.NativeAgentConfig) error) error {
	if a.cfg.FilePath != "" {
		if err := config.UpdateNativeAgentConfig(a.cfg.FilePath, mutate); err != nil {
			return err
		}
		a.markConfigSelfWrite()
		if !a.reloadAfterGlobalSave() {
			candidate := config.CloneNativeAgentConfig(a.cfg.NativeAgent)
			if err := mutate(&candidate); err == nil {
				a.cfg.NativeAgent = candidate
				a.updateManagerConfig()
			}
		}
		a.notifyConfigChanged(a.cfg.FilePath)
		return nil
	}
	candidate := config.CloneNativeAgentConfig(a.cfg.NativeAgent)
	if err := mutate(&candidate); err != nil {
		return err
	}
	if err := config.ValidateNativeAgent(candidate); err != nil {
		return err
	}
	a.cfg.NativeAgent = candidate
	a.updateManagerConfig()
	return nil
}

func (a *App) persistActivityIcons(mode string) error {
	if !config.ValidActivityIconMode(mode) {
		return config.SaveActivityIcons("", mode)
	}
	if a.cfg.FilePath != "" {
		if err := config.SaveActivityIcons(a.cfg.FilePath, mode); err != nil {
			return err
		}
		a.notifyConfigChanged(a.cfg.FilePath)
	}
	a.cfg.ActivityIcons = mode
	a.syncEffectiveASCII()
	a.updateManagerConfig()
	return nil
}

// syncEffectiveASCII resolves a.ascii per attached client without reading a
// mutated global daemon environment. When multiple clients are attached in
// mirror mode, any ASCII-only client safely degrades the shared canvas until
// it detaches.
func (a *App) syncEffectiveASCII() {
	if a.mirror != nil && a.mirror.count() > 0 {
		for _, c := range a.mirror.clients {
			c.ascii = config.ResolveActivityIcons(a.cfg.ActivityIcons, c.iconCaps) == "ascii"
		}
		a.ascii = a.mirror.anyClientASCII()
		return
	}
	caps := terminal.DetectCurrentIconCapabilities()
	a.ascii = config.ResolveActivityIcons(a.cfg.ActivityIcons, caps) == "ascii"
}

func (a *App) persistMouseCapture(enabled bool) error {
	if a.cfg.FilePath != "" {
		if err := config.SaveMouseCapture(a.cfg.FilePath, enabled); err != nil {
			return err
		}
		a.notifyConfigChanged(a.cfg.FilePath)
	}
	a.cfg.MouseCapture = enabled
	a.setMouseCapture(enabled)
	a.updateManagerConfig()
	return nil
}

func (a *App) persistSidebarShowPanes(enabled bool) error {
	if a.cfg.FilePath != "" {
		if err := config.SaveSidebarShowPanes(a.cfg.FilePath, enabled); err != nil {
			return err
		}
		a.notifyConfigChanged(a.cfg.FilePath)
	}
	a.cfg.SidebarShowPanes = enabled
	a.updateManagerConfig()
	return nil
}

func (a *App) expandAllSidebarNodes() {
	if a.sidebarExpanded == nil {
		a.sidebarExpanded = map[int]bool{}
	}
	if a.sidebarTabExpanded == nil {
		a.sidebarTabExpanded = map[sidebarTabKey]bool{}
	}
	for _, st := range a.mgr.WorkspaceStatuses() {
		if len(st.Tabs) > 1 || (len(st.Tabs) == 1 && len(st.Tabs[0].Panes) > 1) {
			a.sidebarExpanded[st.WorkspaceID] = true
		}
		for _, tab := range st.Tabs {
			if len(tab.Panes) > 1 {
				a.sidebarTabExpanded[sidebarTabKey{wsID: st.WorkspaceID, tabID: tab.ID}] = true
			}
		}
	}
}

func (a *App) collapseAllSidebarNodes() {
	a.sidebarExpanded = map[int]bool{}
	a.sidebarTabExpanded = map[sidebarTabKey]bool{}
}

func (a *App) focusLabel() string {
	if a.focus == FocusSidebar {
		return sidebarNames[a.sidebarMode]
	}
	return a.focus.Label()
}

func (a *App) anySidebarNodeExpanded() bool {
	for _, open := range a.sidebarExpanded {
		if open {
			return true
		}
	}
	for _, open := range a.sidebarTabExpanded {
		if open {
			return true
		}
	}
	return false
}

func (a *App) toggleSidebarExpandAll() {
	if a.anySidebarNodeExpanded() {
		a.collapseAllSidebarNodes()
		a.sidebarScroll = 0
		a.sidebarFollowCursor = true
		a.Toast("Collapsed all spaces")
		return
	}
	a.expandAllSidebarNodes()
	a.sidebarFollowCursor = true
	a.Toast("Expanded all spaces")
}

func (a *App) toggleSidebarShowPanes() {
	next := !a.cfg.SidebarShowPanes
	if err := a.persistSidebarShowPanes(next); err != nil {
		a.Toast("Save failed: " + err.Error())
		return
	}
	if next {
		a.expandAllSidebarNodes()
		a.Toast("Sidebar panes: Expanded")
	} else {
		a.collapseAllSidebarNodes()
		a.Toast("Sidebar panes: Collapsed")
	}
}

func (a *App) persistDesktopNotifications(mode string) error {
	if !config.ValidDesktopNotificationMode(mode) {
		return config.SaveDesktopNotifications("", mode)
	}
	mode = strings.ToLower(strings.TrimSpace(mode))
	if a.cfg.FilePath != "" {
		if err := config.SaveDesktopNotifications(a.cfg.FilePath, mode); err != nil {
			return err
		}
		a.notifyConfigChanged(a.cfg.FilePath)
	}
	a.cfg.DesktopNotifications = mode
	a.updateManagerConfig()
	return nil
}

func (a *App) setMouseCapture(enabled bool) {
	if a.mirror != nil {
		a.mirror.setMouseCapture(enabled)
		return
	}
	if a.rawScreen != nil {
		if enabled {
			a.rawScreen.EnableMouse(defaultMouseFlags)
		} else {
			a.rawScreen.DisableMouse()
		}
	}
}

func (a *App) isTerminalFocused() bool {
	return a.anyWindowFocused()
}

func (a *App) hasActiveSpinner() bool {
	if a.hasEdgeAutoScroll() {
		return true
	}
	if a.mgr != nil && (a.mgr.GlobalStats().RunningAgents > 0 || a.mgr.HasActiveGroupDispatches()) {
		return true
	}
	if a.hasLoadingPR() || a.hasRefreshingDiff() || a.hasLoadingFiles() || a.hasLoadingConfig() {
		return true
	}
	if a.modal != nil && a.modal.Loading {
		return true
	}
	if a.mgr != nil {
		for _, ws := range a.mgr.Workspaces() {
			if ws != nil && ws.Review != nil && ws.Review.Reloading() {
				return true
			}
		}
	}
	return false
}

func stopTimerClean(t *time.Timer) {
	if !t.Stop() {
		select {
		case <-t.C:
		default:
		}
	}
}

func (a *App) attachedClientCount() int {
	a.screenMu.Lock()
	n := a.attachedCount
	a.screenMu.Unlock()
	return n
}

func (a *App) setAttachedClientCount(n int) {
	a.screenMu.Lock()
	a.attachedCount = n
	a.screenMu.Unlock()
}

func (a *App) persistTerminalScrollback(lines int) error {
	if lines < 500 || lines > 100000 {
		return config.SaveTerminalScrollback("", lines)
	}
	if a.cfg.FilePath != "" {
		if err := config.SaveTerminalScrollback(a.cfg.FilePath, lines); err != nil {
			return err
		}
		a.notifyConfigChanged(a.cfg.FilePath)
	}
	a.cfg.TerminalScrollback = lines
	a.updateManagerConfig()
	return nil
}

func (a *App) persistShell(shell string) error {
	shell = strings.TrimSpace(shell)
	if a.cfg.FilePath != "" {
		if err := config.SaveShell(a.cfg.FilePath, shell); err != nil {
			return err
		}
		a.notifyConfigChanged(a.cfg.FilePath)
	}
	if shell == "" {
		a.cfg.Shell = terminal.DefaultShell()
	} else {
		a.cfg.Shell = shell
	}
	a.updateManagerConfig()
	return nil
}

func (a *App) persistExtraPaths(paths []string) error {
	return a.mutateExtraPaths(func(_ []string) ([]string, error) {
		return paths, nil
	})
}

func (a *App) mutateExtraPaths(mutate func(paths []string) ([]string, error)) error {
	if a.cfg.FilePath != "" {
		if err := config.UpdateExtraPathsConfig(a.cfg.FilePath, mutate); err != nil {
			return err
		}
		a.markConfigSelfWrite()
		if !a.reloadAfterGlobalSave() {
			if next, err := mutate(append([]string(nil), a.cfg.ExtraPaths...)); err == nil {
				a.cfg.ExtraPaths = next
				a.updateManagerConfig()
			}
		}
		a.notifyConfigChanged(a.cfg.FilePath)
		return nil
	}
	next, err := mutate(append([]string(nil), a.cfg.ExtraPaths...))
	if err != nil {
		return err
	}
	cleaned := make([]string, 0, len(next))
	seen := make(map[string]bool, len(next))
	for _, raw := range next {
		p := strings.TrimSpace(raw)
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		cleaned = append(cleaned, p)
	}
	a.cfg.ExtraPaths = cleaned
	a.updateManagerConfig()
	return nil
}

func (a *App) persistAgentReview(review config.AgentReviewConfig) error {
	return a.mutateAgentReview(func(r *config.AgentReviewConfig) error {
		*r = review
		return nil
	})
}

func (a *App) mutateAgentReview(mutate func(r *config.AgentReviewConfig) error) error {
	if a.cfg.FilePath != "" {
		if err := config.UpdateAgentReviewConfig(a.cfg.FilePath, mutate); err != nil {
			return err
		}
		a.markConfigSelfWrite()
		if !a.reloadAfterGlobalSave() {
			next := a.cfg.AgentReview
			if err := mutate(&next); err == nil {
				a.cfg.AgentReview = next
				split := next.EffectiveViewMode() == "split"
				for _, dv := range a.diffViews {
					dv.sideBySide = split
				}
				a.updateManagerConfig()
			}
		}
		a.notifyConfigChanged(a.cfg.FilePath)
		return nil
	}
	next := a.cfg.AgentReview
	if err := mutate(&next); err != nil {
		return err
	}
	a.cfg.AgentReview = next
	split := next.EffectiveViewMode() == "split"
	for _, dv := range a.diffViews {
		dv.sideBySide = split
	}
	a.updateManagerConfig()
	return nil
}

func (a *App) persistTrustedFolders(folders []string) error {
	cleaned := make([]string, 0, len(folders))
	seen := make(map[string]bool, len(folders))
	for _, raw := range folders {
		p := strings.TrimSpace(raw)
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		cleaned = append(cleaned, p)
	}
	if a.cfg.FilePath != "" {
		if err := config.SaveTrustedFolders(a.cfg.FilePath, cleaned); err != nil {
			return err
		}
		a.markConfigSelfWrite()
		if !a.reloadAfterGlobalSave() {
			a.cfg.TrustedFolders = cleaned
			a.updateManagerConfig()
		}
		a.notifyConfigChanged(a.cfg.FilePath)
		return nil
	}
	a.cfg.TrustedFolders = cleaned
	a.updateManagerConfig()
	return nil
}

func (a *App) persistTools(tools map[string]string) error {
	return a.mutateTools(func(m map[string]string) error {
		for k := range m {
			delete(m, k)
		}
		for k, v := range tools {
			m[k] = v
		}
		return nil
	})
}

func (a *App) mutateTools(mutate func(tools map[string]string) error) error {
	if a.cfg.FilePath != "" {
		if err := config.UpdateToolsConfig(a.cfg.FilePath, mutate); err != nil {
			return err
		}
		a.markConfigSelfWrite()
		if !a.reloadAfterGlobalSave() {
			a.updateManagerConfig()
		}
		a.notifyConfigChanged(a.cfg.FilePath)
		return nil
	}
	candidate := make(map[string]string, len(a.cfg.Tools))
	for k, v := range a.cfg.Tools {
		candidate[k] = v
	}
	if err := mutate(candidate); err != nil {
		return err
	}
	cleaned := make(map[string]string, len(candidate))
	for rawID, rawCmd := range candidate {
		id := strings.TrimSpace(rawID)
		cmd := strings.TrimSpace(rawCmd)
		if id == "" || cmd == "" {
			continue
		}
		cleaned[id] = cmd
	}
	if err := config.ValidateTools(cleaned); err != nil {
		return err
	}
	a.cfg.Tools = cleaned
	a.updateManagerConfig()
	return nil
}

func (a *App) persistShellArgs(args []string) error {
	cleaned := make([]string, 0, len(args))
	for _, arg := range args {
		if arg != "" {
			cleaned = append(cleaned, arg)
		}
	}
	if a.cfg.FilePath != "" {
		if err := config.SaveShellArgs(a.cfg.FilePath, cleaned); err != nil {
			return err
		}
		a.notifyConfigChanged(a.cfg.FilePath)
	}
	a.cfg.ShellArgs = cleaned
	a.updateManagerConfig()
	return nil
}

func (a *App) persistAgentSecrets(mutate func(secrets map[string]string) error) error {
	candidate := make(map[string]string, len(a.cfg.AgentSecrets))
	for k, v := range a.cfg.AgentSecrets {
		candidate[k] = v
	}
	if err := mutate(candidate); err != nil {
		return err
	}
	cfgPath := a.cfg.FilePath
	if cfgPath == "" {
		cfgPath = config.ResolveGlobalConfigPath("")
	}
	store, openWarns := config.OpenSecretStore(cfgPath, a.cfg.SecretBackend)
	if err := store.SaveProviders(candidate); err != nil {
		return err
	}
	a.markConfigSelfWrite()
	if a.cfg.FilePath == "" {
		a.cfg.FilePath = cfgPath
	}
	a.cfg.AgentSecrets = candidate
	if len(openWarns) > 0 {
		a.cfg.LoadWarnings = append(a.cfg.LoadWarnings, openWarns...)
		a.Toast("Warning: " + openWarns[0])
	}
	a.updateManagerConfig()
	a.notifyConfigChanged(a.cfg.FilePath)
	return nil
}

func (a *App) persistAgentMCPSecrets(mutate func(mcpSecrets map[string]config.BoundMCPSecret) error) error {
	candidate := config.CloneAgentMCPSecrets(a.cfg.AgentMCPSecrets)
	if candidate == nil {
		candidate = map[string]config.BoundMCPSecret{}
	}
	if err := mutate(candidate); err != nil {
		return err
	}
	cfgPath := a.cfg.FilePath
	if cfgPath == "" {
		cfgPath = config.ResolveGlobalConfigPath("")
	}
	store, openWarns := config.OpenSecretStore(cfgPath, a.cfg.SecretBackend)
	if err := store.SaveMCPSecrets(candidate); err != nil {
		return err
	}
	a.markConfigSelfWrite()
	if a.cfg.FilePath == "" {
		a.cfg.FilePath = cfgPath
	}
	a.cfg.AgentMCPSecrets = candidate
	if len(openWarns) > 0 {
		a.cfg.LoadWarnings = append(a.cfg.LoadWarnings, openWarns...)
		a.Toast("Warning: " + openWarns[0])
	}
	a.updateManagerConfig()
	a.notifyConfigChanged(a.cfg.FilePath)
	return nil
}

func (a *App) persistSecretBackend(backend string) error {
	norm := strings.ToLower(strings.TrimSpace(backend))
	if a.cfg.FilePath != "" {
		if err := config.SaveSecretBackend(a.cfg.FilePath, norm); err != nil {
			return err
		}
		a.markConfigSelfWrite()
		if !a.reloadAfterGlobalSave() {
			a.cfg.SecretBackend = norm
			store, openWarns := config.OpenSecretStore(a.cfg.FilePath, norm)
			if bundle, loadWarns, err := store.Load(); err == nil {
				a.cfg.AgentSecrets = bundle.Providers
				a.cfg.AgentMCPSecrets = bundle.MCPSecrets
				a.cfg.LoadWarnings = append(a.cfg.LoadWarnings, append(openWarns, loadWarns...)...)
			}
			a.updateManagerConfig()
		}
		a.notifyConfigChanged(a.cfg.FilePath)
		return nil
	}
	a.cfg.SecretBackend = norm
	a.updateManagerConfig()
	return nil
}

func (a *App) persistThemeColorOverride(field, val string) error {
	f := strings.ToLower(strings.TrimSpace(field))
	v := strings.TrimSpace(val)
	if a.cfg.FilePath != "" {
		if err := config.SaveThemeColorOverride(a.cfg.FilePath, f, v); err != nil {
			return err
		}
		a.markConfigSelfWrite()
		if !a.reloadAfterGlobalSave() {
			a.applyThemeColorOverrideMemory(f, v)
		}
		a.notifyConfigChanged(a.cfg.FilePath)
		return nil
	}
	if v != "" && f != "syntax" && !config.ValidHexColor(v) {
		return config.SaveThemeColorOverride("", f, v)
	}
	a.applyThemeColorOverrideMemory(f, v)
	return nil
}

func (a *App) applyThemeColorOverrideMemory(field, val string) {
	preset := a.cfg.Theme
	if p, ok := config.FindThemeInConfig(a.cfg.FilePath, a.cfg.Theme.Name); ok {
		preset = p.Theme
	}
	switch field {
	case "background":
		if val == "" {
			a.cfg.Theme.Background = preset.Background
		} else {
			a.cfg.Theme.Background = val
		}
	case "foreground":
		if val == "" {
			a.cfg.Theme.Foreground = preset.Foreground
		} else {
			a.cfg.Theme.Foreground = val
		}
	case "accent":
		if val == "" {
			a.cfg.Theme.Accent = preset.Accent
		} else {
			a.cfg.Theme.Accent = val
		}
	case "syntax":
		if val == "" {
			a.cfg.Theme.Syntax = preset.Syntax
		} else {
			a.cfg.Theme.Syntax = val
		}
	}
	a.cfgRevision++
	a.palette, a.styles = a.buildThemeCached(a.cfg.Theme, nil)
	if a.mgr != nil {
		a.mgr.UpdateConfigWithTerminalColors(a.cfg, a.paletteToTerminalColors())
	}
}

func (a *App) persistThemeOverrides(overrides config.Theme) error {
	if a.cfg.FilePath != "" {
		if err := config.SaveThemeOverrides(a.cfg.FilePath, overrides); err != nil {
			return err
		}
		a.markConfigSelfWrite()
		a.notifyConfigChanged(a.cfg.FilePath)
	}
	base := a.cfg.Theme.Clone()
	if preset, ok := config.FindThemeInConfig(a.cfg.FilePath, base.Name); ok {
		base = preset.Theme.Clone()
	}
	if v := strings.TrimSpace(overrides.Background); v != "" {
		base.Background = v
	}
	if v := strings.TrimSpace(overrides.Foreground); v != "" {
		base.Foreground = v
	}
	if v := strings.TrimSpace(overrides.Accent); v != "" {
		base.Accent = v
	}
	if v := strings.TrimSpace(overrides.Syntax); v != "" {
		base.Syntax = v
	}
	a.cfg.Theme = base
	a.cfgRevision++
	a.palette, a.styles = a.buildThemeCached(a.cfg.Theme, nil)
	if a.mgr != nil {
		a.mgr.UpdateConfigWithTerminalColors(a.cfg, a.paletteToTerminalColors())
	}
	return nil
}

func (a *App) resetThemeOverrides() error {
	if a.cfg.FilePath != "" {
		if err := config.ResetThemeOverrides(a.cfg.FilePath); err != nil {
			return err
		}
		a.markConfigSelfWrite()
		a.notifyConfigChanged(a.cfg.FilePath)
	}
	if preset, ok := config.FindThemeInConfig(a.cfg.FilePath, a.cfg.Theme.Name); ok {
		a.cfg.Theme = preset.Theme.Clone()
	} else {
		a.cfg.Theme.Overrides = nil
	}
	a.cfgRevision++
	a.palette, a.styles = a.buildThemeCached(a.cfg.Theme, nil)
	if a.mgr != nil {
		a.mgr.UpdateConfigWithTerminalColors(a.cfg, a.paletteToTerminalColors())
	}
	return nil
}

func (a *App) resetSettingPath(keyPath []string) error {
	if a.cfg.FilePath == "" {
		return nil
	}
	if err := config.DeleteSettingPath(a.cfg.FilePath, keyPath); err != nil {
		return err
	}
	a.markConfigSelfWrite()
	a.notifyConfigChanged(a.cfg.FilePath)
	a.reloadConfig(false)
	return nil
}

// SyncFocusWithActivePane aligns a.focus with the active pane's kind whenever
// navigation/switching changes the active pane.
func (a *App) SyncFocusWithActivePane() {
	vs := a.currentView()
	ws := vs.WS
	if ws == nil {
		return
	}
	if !a.viewOverride && ws.Root != a.lastWatchedWorkspaceRoot {
		prevRoot := a.lastWatchedWorkspaceRoot
		a.lastWatchedWorkspaceRoot = ws.Root
		if a.cfgWatcher != nil {
			a.cfgWatcher.SetWorkspaceRoot(ws.Root)
		}
		for _, cv := range a.configViews {
			if cv != nil {
				cv.wsMCPDone = false
				cv.trustCacheKey = ""
			}
		}
		if prevRoot != "" && a.cfg.FilePath != "" {
			a.reloadConfig(false)
		}
	}
	p := vs.ActivePane
	if p == nil {
		return
	}
	switch p.Kind {
	case core.PaneAgent:
		a.focus = FocusAgentInput
	case core.PaneTerminal:
		a.focus = FocusTerminal
	case core.PaneDiff:
		a.focus = FocusDiff
	case core.PaneFiles:
		a.focus = FocusFiles
	case core.PaneConfig:
		a.focus = FocusConfig
	case core.PaneInbox:
		a.focus = FocusInbox
	case core.PaneGroup:
		a.focus = FocusGroupInput
	}
	a.syncTerminalFocus()
}

func (a *App) agentView(paneID int) *agentPaneView {
	v, ok := a.agentViews[paneID]
	if !ok {
		v = newAgentPaneView()
		if a.compHistory != nil {
			wsRoot := ""
			if ws := a.currentWorkspace(); ws != nil {
				wsRoot = ws.Root
			}
			v.history = a.compHistory.TextsForWorkspace(wsRoot)
		}
		a.agentViews[paneID] = v
	}
	return v
}

func (a *App) diffView(paneID int) *diffPaneView {
	v, ok := a.diffViews[paneID]
	if !ok {
		v = &diffPaneView{
			sideBySide: a.cfg.AgentReview.EffectiveViewMode() == "split",
		}
		a.diffViews[paneID] = v
	}
	return v
}

func (a *App) filesView(paneID int) *filesPaneView {
	v, ok := a.filesViews[paneID]
	if !ok {
		v = newFilesPaneView()
		a.filesViews[paneID] = v
	}
	return v
}

func (a *App) inboxView(paneID int) *inboxPaneView {
	v, ok := a.inboxViews[paneID]
	if !ok {
		v = &inboxPaneView{}
		a.inboxViews[paneID] = v
	}
	return v
}

// Run runs the foreground interactive TUI loop until the user quits.
func (a *App) Run(ctx context.Context) error {
	defer a.Close()
	defer func() {
		if a.colorSource != nil {
			a.colorSource.SetOnChange(nil)
		}
	}()
	if a.rawScreen == nil {
		scr, err := tcell.NewScreen()
		if err != nil {
			return err
		}
		if err := scr.Init(); err != nil {
			return err
		}
		if a.cfg.MouseCapture {
			scr.EnableMouse(defaultMouseFlags)
		}
		scr.EnablePaste()
		scr.EnableFocus()
		a.rawScreen = scr
		a.screen = scr
		defer scr.Fini()
	}

	if a.mgr != nil {
		a.mgr.SetReadyTabHandler(a.signalTerminalDataReady)
		defer a.mgr.SetTerminalDataReadyHandler(nil)
	}

	evCh := make(chan tcell.Event, 64)
	stopPoll := make(chan struct{})
	go pollScreenEvents(a.rawScreen, evCh, stopPoll)
	defer close(stopPoll)

	a.mgr.SetUIAttached(true)
	defer a.mgr.SetUIAttached(false)

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	reloadSigCh := make(chan os.Signal, 1)
	if sigs := reloadSignals(); len(sigs) > 0 {
		signal.Notify(reloadSigCh, sigs...)
		defer signal.Stop(reloadSigCh)
	}

	frameTimer := time.NewTimer(time.Hour)
	stopTimerClean(frameTimer)
	defer frameTimer.Stop()
	framePending := false
	frameDeadline := time.Time{}
	lastDraw := time.Time{}
	var lastInput time.Time

	animTimer := time.NewTimer(time.Hour)
	stopTimerClean(animTimer)
	defer animTimer.Stop()
	animArmed := false

	toastTimer := time.NewTimer(time.Hour)
	stopTimerClean(toastTimer)
	defer toastTimer.Stop()
	toastArmed := false
	toastDeadline := time.Time{}

	drainTimer := time.NewTimer(time.Hour)
	stopTimerClean(drainTimer)
	defer drainTimer.Stop()
	drainArmed := false
	drainTerminals := func() {
		if a.mgr == nil {
			return
		}
		if a.drainReadyTabs() {
			if !drainArmed {
				drainTimer.Reset(4 * time.Millisecond)
				drainArmed = true
			}
		}
	}

	syncTimers := func() {
		if a.hasActiveSpinner() {
			if !animArmed {
				animTimer.Reset(80 * time.Millisecond)
				animArmed = true
			}
		} else if animArmed {
			stopTimerClean(animTimer)
			animArmed = false
		}
		if dl := a.nextNoticeDeadline(); !dl.IsZero() {
			if !toastArmed || !toastDeadline.Equal(dl) {
				stopTimerClean(toastTimer)
				wait := time.Until(dl)
				if wait < time.Millisecond {
					wait = time.Millisecond
				}
				toastTimer.Reset(wait)
				toastArmed = true
				toastDeadline = dl
			}
		} else if toastArmed {
			stopTimerClean(toastTimer)
			toastArmed = false
			toastDeadline = time.Time{}
		}
	}
	drawNow := func() {
		if framePending {
			stopTimerClean(frameTimer)
			framePending = false
			frameDeadline = time.Time{}
		}
		select {
		case <-a.notifyCh:
		default:
		}
		select {
		case <-a.termNotifyCh:
		default:
		}
		a.Draw()
		lastDraw = time.Now()
		if a.moreTermOutput && !framePending {
			frameTimer.Reset(inputFrameMinInterval)
			framePending = true
			frameDeadline = time.Now().Add(inputFrameMinInterval)
		}
		syncTimers()
	}
	scheduleDraw := func(minInterval time.Duration) {
		wait := minInterval - time.Since(lastDraw)
		if wait <= 0 {
			drawNow()
			return
		}
		target := time.Now().Add(wait)
		if !framePending || target.Before(frameDeadline) {
			stopTimerClean(frameTimer)
			frameTimer.Reset(wait)
			framePending = true
			frameDeadline = target
		}
	}

	cfgWatcher := a.startConfigWatcher()
	var watchCh <-chan config.WatchEvent
	if cfgWatcher != nil {
		defer cfgWatcher.Close()
		watchCh = cfgWatcher.Events()
	}

	a.loopRunning.Store(true)
	defer a.loopRunning.Store(false)

	// tcell can queue an initial resize for the dimensions already painted.
	// Avoid a second full-screen write that can block the first keystroke.
	initialW, initialH := a.screen.Size()
	firstResize := true
	drawNow()
	for !a.quitFlag.Load() {
		select {
		case <-ctx.Done():
			return nil
		case <-sigCh:
			return nil
		case <-reloadSigCh:
			a.reloadConfig(true)
			drawNow()
		case wev, ok := <-watchCh:
			if !ok {
				watchCh = nil
				continue
			}
			a.handleConfigWatchEvent(wev)
			drawNow()
		case <-a.quitCh:
			return nil
		case fn := <-a.postCh:
			fn()
			for n := 1; n < maxEventBatchDrain && !a.quitFlag.Load(); n++ {
				select {
				case nextFn := <-a.postCh:
					nextFn()
				default:
					n = maxEventBatchDrain
				}
			}
			if !a.quitFlag.Load() {
				scheduleDraw(inputFrameMinInterval)
			}
		case <-a.clipReadyCh:
			a.drainPendingClipboard()
			scheduleDraw(notifyFrameMinInterval)
		case ev, ok := <-evCh:
			if !ok {
				return nil
			}
			_, sawResize := ev.(*tcell.EventResize)
			if sawResize && firstResize {
				firstResize = false
				if w, h := a.screen.Size(); w == initialW && h == initialH {
					continue
				}
			}
			batchStart := time.Now()
			dirty := !sawResize && a.HandleEvent(ev)
			closed := false
			for n := 1; n < maxEventBatchDrain && !a.quitFlag.Load() && time.Since(batchStart) < 2*time.Millisecond; n++ {
				select {
				case nextEv, ok := <-evCh:
					if !ok {
						closed = true
						n = maxEventBatchDrain
						break
					}
					if _, isResize := nextEv.(*tcell.EventResize); isResize {
						sawResize = true
						continue
					}
					if a.HandleEvent(nextEv) {
						dirty = true
					}
				default:
					n = maxEventBatchDrain
				}
			}
			if closed {
				return nil
			}
			if sawResize {
				firstResize = false
				a.screen.Sync()
				drawNow()
			} else if dirty {
				lastInput = batchStart
				scheduleDraw(keyFrameMinInterval)
			}
		case <-a.termNotifyCh:
			scheduleDraw(terminalFrameInterval(lastInput))
		case <-a.termDataCh:
			drainTerminals()
		case <-drainTimer.C:
			drainArmed = false
			drainTerminals()
		case <-a.notifyCh:
			scheduleDraw(notifyFrameMinInterval)
		case <-frameTimer.C:
			framePending = false
			frameDeadline = time.Time{}
			drawNow()
		case <-toastTimer.C:
			toastArmed = false
			toastDeadline = time.Time{}
			if a.expireNotices(time.Now()) {
				drawNow()
			} else {
				syncTimers()
			}
		case <-animTimer.C:
			animArmed = false
			if a.hasActiveSpinner() {
				a.tickDragAutoScroll()
				a.animFrame++
				drawNow()
			} else {
				syncTimers()
			}
		}
	}
	return nil
}

// InstallDaemonHandlers binds control, subscribe, and shutdown RPC handlers plus
// initial daemon state onto a.daemon. Safe to invoke before daemon.Server.Start
// so clients waking from SignalReady never race handler installation.
func (a *App) InstallDaemonHandlers() {
	if a.daemon == nil || a.mgr == nil {
		return
	}
	a.mgr.ResumeOrchestration()
	a.daemon.SetControlHandler(a.mgr.HandleControlRPC)
	a.daemon.SetSubscribeHandler(a.mgr.HandleSubscribeRPC)
	a.daemon.SetShutdownOptionsHandler(func(opts daemon.ShutdownOptions) error {
		stats := a.mgr.GlobalStats()
		if opts.IdleOnly && !opts.Force {
			attached := a.attachedClientCount()
			if attached > 1 {
				return &daemon.ShutdownRefusedError{
					Message: fmt.Sprintf("cannot stop active daemon for %s: %d client terminals are currently attached", a.mgr.Root(), attached),
				}
			}
			if attached == 1 {
				return &daemon.ShutdownRefusedError{
					Message: fmt.Sprintf("cannot stop active daemon for %s: client terminal is currently attached", a.mgr.Root()),
				}
			}
			if stats.RunningAgents > 0 || stats.Terminals > 0 {
				return &daemon.ShutdownRefusedError{Message: "daemon has active agents or terminals"}
			}
		}
		if opts.KeepSession {
			a.RequestQuitPreservingSnapshot()
		} else {
			a.RequestQuit()
		}
		return nil
	})
	a.updateDaemonState(0)
}

// RunDaemon runs the workbench attached to a background daemon.Server, supporting
// headless startup, concurrent multi-terminal synchronized attach/detach, and live
// `dodo mux` control RPCs.
func (a *App) RunDaemon(ctx context.Context) error {
	if a.daemon == nil {
		return a.Run(ctx)
	}
	defer a.Close()
	a.mirror = newMirrorScreen()
	a.mirror.setPolicy(a.cfg.WindowSizePolicy)
	a.screen = nil
	a.setAttachedClientCount(0)
	a.loopRunning.Store(true)
	defer a.loopRunning.Store(false)
	if a.mgr != nil {
		a.mgr.SetReadyTabHandler(a.signalTerminalDataReady)
		defer a.mgr.SetTerminalDataReadyHandler(nil)
	}

	a.InstallDaemonHandlers()

	clientEvCh := make(chan clientEvent, 128)

	clearClientDrag := func(id uint64) {
		if (a.dragSidebar || a.dragDivider != nil || a.dragGroupRailPaneID != 0) && a.dragClientID == id {
			a.dragSidebar = false
			a.dragDivider = nil
			a.dragGroupRailPaneID = 0
			a.dragClientID = 0
		}
		if a.dragScrollbar != nil && a.dragScrollbar.clientID == id {
			a.dragScrollbar = nil
		}
		if a.dragTab != nil && a.dragTab.clientID == id {
			a.dragTab = nil
		}
		if a.dragPane != nil && a.dragPane.clientID == id {
			a.dragPane = nil
		}
		if a.ptyMousePaneID != 0 && a.ptyMouseClientID == id {
			a.ptyMousePaneID = 0
			a.ptyMouseClientID = 0
		}
		if (a.sel.pending || a.sel.dragging) && a.sel.clientID == id {
			a.clearSelection()
		}
	}

	syncSurface := func() {
		n := a.mirror.count()
		if n > 0 {
			a.screen = a.mirror
		} else {
			a.screen = nil
		}
		a.mgr.SetUIAttached(n > 0)
		a.setAttachedClientCount(n)
		a.updateDaemonState(n)
	}

	detachClient := func(id uint64, reason string) bool {
		c, _ := a.mirror.remove(id)
		if c == nil {
			return false
		}
		clearClientDrag(id)
		if a.lastActiveClientID == id {
			a.lastActiveClientID = 0
			if len(a.mirror.clients) > 0 {
				a.lastActiveClientID = a.mirror.clients[0].id
			}
		}
		remaining := a.mirror.count()
		msg := a.detachNoticeText(reason, remaining)
		finalizeAttachedClient(c, reason, msg)
		a.syncVisibleViewsToManager()
		a.syncEffectiveASCII()
		syncSurface()
		a.syncTerminalFocus()
		if remaining > 0 {
			vw, vh := a.mirror.Size()
			a.Toast(fmt.Sprintf("Terminal detached (%d remaining · %dx%d)", remaining, vw, vh))
		}
		return true
	}

	detachAllClients := func(reason string) {
		all := a.mirror.takeAll()
		a.dragSidebar = false
		a.dragDivider = nil
		a.dragGroupRailPaneID = 0
		a.dragClientID = 0
		a.dragScrollbar = nil
		a.dragTab = nil
		a.dragPane = nil
		a.lastActiveClientID = 0
		a.ptyMousePaneID = 0
		a.ptyMouseClientID = 0
		a.clearSelection()
		syncSurface()
		a.syncTerminalFocus()
		if len(all) == 0 {
			return
		}
		msg := a.detachNoticeText(reason, 0)
		var wg sync.WaitGroup
		for _, c := range all {
			wg.Add(1)
			go func(cl *attachedClient) {
				defer wg.Done()
				finalizeAttachedClient(cl, reason, msg)
			}(c)
		}
		wg.Wait()
	}

	attachClient := func(conn daemon.AttachConnection) {
		if conn.Screen == nil {
			return
		}
		if len(conn.ToolEnv) > 0 && a.mgr != nil {
			a.mgr.UpdateClientToolEnv(conn.ToolEnv)
		}
		if a.cfg.MouseCapture && !strings.EqualFold(strings.TrimSpace(conn.ClientEnv["TCELL_MOUSE"]), "disable") {
			conn.Screen.EnableMouse(defaultMouseFlags)
		}
		conn.Screen.EnablePaste()
		conn.Screen.EnableFocus()
		if conn.ColorTTY != nil {
			conn.ColorTTY.SetOnChange(a.Notify)
			conn.ColorTTY.RequestColors()
			conn.ColorTTY.EnableColorSchemeNotifications()
		}

		a.nextClientID++
		c := &attachedClient{
			id:            a.nextClientID,
			projectSwitch: conn.ProjectSwitch,
			screen:        conn.Screen,
			remoteTTY:     conn.RemoteTTY,
			colorTTY:      conn.ColorTTY,
			clientEnv:     conn.ClientEnv,
			iconCaps:      conn.IconCaps,
			multiplexer:   clipboard.ParseMultiplexer(conn.Multiplexer),
			term:          conn.Term,
			colorFGBG:     conn.ColorFGBG,
			noColor:       conn.NoColor,
			isSSH:         conn.SSH,
			focused:       true,
			ascii:         config.ResolveActivityIcons(a.cfg.ActivityIcons, conn.IconCaps) == "ascii",
			stopPoll:      make(chan struct{}),
			pollDone:      make(chan struct{}),
		}
		c.startRenderLoop()
		a.mirror.add(c)
		if c.projectSwitch {
			a.refreshProjects(true)
		}
		if a.isIndependentMultiClient() {
			a.restoreProjectView(c, conn)
			a.syncVisibleViewsToManager()
		}
		a.syncEffectiveASCII()
		a.lastActiveClientID = c.id
		a.refreshTerminalTheme()
		go pollClientEvents(c.id, c.screen, c.remoteTTY, clientEvCh, c.stopPoll, c.pollDone)
		syncSurface()
		a.syncTerminalFocus()
		if n := a.mirror.count(); n > 1 {
			vw, vh := a.mirror.Size()
			a.Toast(fmt.Sprintf("Terminal attached (%d synced · %dx%d)", n, vw, vh))
		}
		if conn.Notice != "" {
			a.toastForClient(c.id, conn.Notice)
		}
	}

	reloadSigCh := make(chan os.Signal, 1)
	if sigs := reloadSignals(); len(sigs) > 0 {
		signal.Notify(reloadSigCh, sigs...)
		defer signal.Stop(reloadSigCh)
	}
	termSigCh := make(chan os.Signal, 2)
	signal.Notify(termSigCh, syscall.SIGTERM, os.Interrupt)
	defer signal.Stop(termSigCh)

	frameTimer := time.NewTimer(time.Hour)
	stopTimerClean(frameTimer)
	defer frameTimer.Stop()
	framePending := false
	frameDeadline := time.Time{}
	lastDraw := time.Time{}
	var lastInput time.Time

	animTimer := time.NewTimer(time.Hour)
	stopTimerClean(animTimer)
	defer animTimer.Stop()
	animArmed := false

	toastTimer := time.NewTimer(time.Hour)
	stopTimerClean(toastTimer)
	defer toastTimer.Stop()
	toastArmed := false
	toastDeadline := time.Time{}

	drainTimer := time.NewTimer(time.Hour)
	stopTimerClean(drainTimer)
	defer drainTimer.Stop()
	drainArmed := false
	drainTerminals := func() {
		if a.mgr == nil {
			return
		}
		if a.drainReadyTabs() {
			if !drainArmed {
				drainTimer.Reset(4 * time.Millisecond)
				drainArmed = true
			}
		}
	}
	defer detachAllClients(daemon.DetachShutdown)

	if a.sessionAutoSave && a.mgr != nil {
		a.sessionSaver = core.NewSessionAutoSaver(a.mgr, a.uiStateSnapshot)
		if a.pauseSessionAutoSave {
			a.sessionSaver.SetPaused(true)
		}
		a.sessionSaver.Start()
	}
	defer func() {
		if a.clearSnapshotOnExit.Load() && !a.preserveSnapshotOnExit.Load() {
			if a.sessionSaver != nil {
				a.sessionSaver.StopWithoutFlush()
			}
			if a.mgr != nil {
				_ = a.mgr.ClearSessionSnapshot()
			}
			return
		}
		if a.sessionSaver != nil {
			a.syncSavedUIState()
			_ = a.sessionSaver.StopAndFlush()
		}
	}()

	syncTimers := func() {
		if a.screen == nil {
			if animArmed {
				stopTimerClean(animTimer)
				animArmed = false
			}
			if toastArmed {
				stopTimerClean(toastTimer)
				toastArmed = false
				toastDeadline = time.Time{}
			}
			return
		}
		if a.hasActiveSpinner() {
			if !animArmed {
				animTimer.Reset(100 * time.Millisecond)
				animArmed = true
			}
		} else if animArmed {
			stopTimerClean(animTimer)
			animArmed = false
		}
		if dl := a.nextNoticeDeadline(); !dl.IsZero() {
			if !toastArmed || !toastDeadline.Equal(dl) {
				stopTimerClean(toastTimer)
				wait := time.Until(dl)
				if wait < time.Millisecond {
					wait = time.Millisecond
				}
				toastTimer.Reset(wait)
				toastArmed = true
				toastDeadline = dl
			}
		} else if toastArmed {
			stopTimerClean(toastTimer)
			toastArmed = false
			toastDeadline = time.Time{}
		}
	}
	var drawNow func()
	drawNow = func() {
		if framePending {
			stopTimerClean(frameTimer)
			framePending = false
			frameDeadline = time.Time{}
		}
		select {
		case <-a.notifyCh:
		default:
		}
		select {
		case <-a.termNotifyCh:
		default:
		}
		if a.isIndependentMultiClient() {
			a.drawIndependentClients()
		} else {
			a.Draw()
		}
		lastDraw = time.Now()
		// Prune any client whose socket failed or timed out during Show(),
		// then re-render once if remaining clients expanded to a new viewport.
		if dead := a.mirror.disconnectedIDs(); len(dead) > 0 {
			for _, id := range dead {
				detachClient(id, daemon.DetachDisconnect)
			}
			if a.screen != nil {
				if a.isIndependentMultiClient() {
					a.drawIndependentClients()
				} else {
					a.Draw()
				}
				lastDraw = time.Now()
			}
		}
		if a.screen != nil && a.moreTermOutput && !framePending {
			frameTimer.Reset(inputFrameMinInterval)
			framePending = true
			frameDeadline = time.Now().Add(inputFrameMinInterval)
		}
		syncTimers()
	}
	scheduleDraw := func(minInterval time.Duration) {
		if a.screen == nil {
			return
		}
		wait := minInterval - time.Since(lastDraw)
		if wait <= 0 {
			drawNow()
			return
		}
		target := time.Now().Add(wait)
		if !framePending || target.Before(frameDeadline) {
			stopTimerClean(frameTimer)
			frameTimer.Reset(wait)
			framePending = true
			frameDeadline = target
		}
	}

	processClientEvent := func(ce clientEvent) (dirty, immediate bool) {
		c := a.mirror.find(ce.clientID)
		if c == nil {
			return false, false
		}
		if ce.closed {
			detachClient(ce.clientID, daemon.DetachDisconnect)
			return a.screen != nil, a.screen != nil
		}
		if resizeEv, isResize := ce.ev.(*tcell.EventResize); isResize {
			a.lastActiveClientID = ce.clientID
			w, h := resizeEv.Size()
			if w == c.width && h == c.height {
				return false, false
			}
			if w > 0 && h > 0 {
				c.width, c.height = w, h
			}
			c.enqueueSync()
			a.mirror.recomputeSize()
			return true, true
		}
		a.mirror.setLastActive(ce.clientID)
		a.activeClientID = ce.clientID
		a.lastActiveClientID = ce.clientID
		var evDirty bool
		if a.isIndependentMultiClient() {
			a.withClientView(c, func() {
				evDirty = a.HandleEvent(ce.ev)
			})
			a.syncVisibleViewsToManager()
		} else {
			evDirty = a.HandleEvent(ce.ev)
		}
		a.activeClientID = 0
		if a.quitFlag.Load() {
			return false, false
		}
		if a.detachReq {
			a.detachReq = false
			detachClient(ce.clientID, daemon.DetachBackground)
			return a.screen != nil, a.screen != nil
		}
		return evDirty, false
	}

	cfgWatcher := a.startConfigWatcher()
	var watchCh <-chan config.WatchEvent
	if cfgWatcher != nil {
		defer cfgWatcher.Close()
		watchCh = cfgWatcher.Events()
	}

	lastStructuralRev := a.mgr.StructuralRevision()
	projectTick := time.NewTicker(3 * time.Second)
	defer projectTick.Stop()
	daemonSyncPending := false
	flushDaemonState := func() {
		if !daemonSyncPending {
			return
		}
		daemonSyncPending = false
		a.updateDaemonState(a.mirror.count())
	}

	for !a.quitFlag.Load() {
		select {
		case <-ctx.Done():
			return nil
		case <-termSigCh:
			a.RequestQuitPreservingSnapshot()
			return nil
		case <-a.daemon.ShutdownCh():
			return nil
		case <-a.quitCh:
			return nil
		case <-projectTick.C:
			// Agent activity can change without a structural workspace revision.
			a.updateDaemonState(a.mirror.count())
			if a.mirror.count() > 0 {
				a.refreshProjects(false)
			}
		case conn := <-a.daemon.AttachCh():
			attachClient(conn)
			drawNow()
		case <-a.daemon.ReloadCh():
			a.reloadConfig(false)
			drawNow()
		case <-reloadSigCh:
			a.reloadConfig(true)
			drawNow()
		case wev, ok := <-watchCh:
			if !ok {
				watchCh = nil
				continue
			}
			a.handleConfigWatchEvent(wev)
			drawNow()
		case fn := <-a.postCh:
			fn()
			for n := 1; n < maxEventBatchDrain && !a.quitFlag.Load(); n++ {
				select {
				case nextFn := <-a.postCh:
					nextFn()
				default:
					n = maxEventBatchDrain
				}
			}
			if !a.quitFlag.Load() {
				scheduleDraw(inputFrameMinInterval)
			}
		case <-a.clipReadyCh:
			a.drainPendingClipboard()
			scheduleDraw(notifyFrameMinInterval)
		case ce := <-clientEvCh:
			batchStart := time.Now()
			dirty, immediate := processClientEvent(ce)
			for n := 1; n < maxEventBatchDrain && !a.quitFlag.Load() && time.Since(batchStart) < 2*time.Millisecond; n++ {
				select {
				case nextCE := <-clientEvCh:
					d, imm := processClientEvent(nextCE)
					if d {
						dirty = true
					}
					if imm {
						immediate = true
					}
				default:
					n = maxEventBatchDrain
				}
			}
			if a.quitFlag.Load() || a.screen == nil {
				continue
			}
			if immediate {
				drawNow()
			} else if dirty {
				lastInput = batchStart
				scheduleDraw(keyFrameMinInterval)
			}
		case <-a.termNotifyCh:
			if a.screen == nil {
				continue
			}
			scheduleDraw(terminalFrameInterval(lastInput))
		case <-a.termDataCh:
			drainTerminals()
		case <-drainTimer.C:
			drainArmed = false
			drainTerminals()
		case <-a.notifyCh:
			if a.handleDaemonNotify(&lastStructuralRev) {
				daemonSyncPending = true
				if a.screen == nil {
					flushDaemonState()
				}
			}
			scheduleDraw(notifyFrameMinInterval)
			if daemonSyncPending && !framePending {
				flushDaemonState()
			}
		case <-frameTimer.C:
			framePending = false
			frameDeadline = time.Time{}
			flushDaemonState()
			drawNow()
		case <-toastTimer.C:
			toastArmed = false
			toastDeadline = time.Time{}
			if a.screen == nil {
				continue
			}
			if a.expireNotices(time.Now()) {
				drawNow()
			} else {
				syncTimers()
			}
		case <-animTimer.C:
			animArmed = false
			if a.screen == nil {
				continue
			}
			if a.hasActiveSpinner() {
				a.tickDragAutoScroll()
				a.animFrame++
				drawNow()
			} else {
				syncTimers()
			}
		}
	}
	return nil
}

func (a *App) handleDaemonNotify(lastStructuralRev *uint64) bool {
	if a.mgr == nil {
		return false
	}
	cur := a.mgr.StructuralRevision()
	if lastStructuralRev != nil && cur == *lastStructuralRev {
		return false
	}
	if lastStructuralRev != nil {
		*lastStructuralRev = cur
	}
	a.syncSavedUIState()
	if a.sessionSaver != nil {
		a.sessionSaver.MarkDirty()
	}
	return true
}

func (a *App) updateDaemonState(attachedClients int) {
	if a.daemon == nil {
		return
	}
	g := a.mgr.GlobalStats()
	if attachedClients == 0 {
		a.syncDetachedAttention()
	}
	errors := 0
	for _, st := range a.attention.current {
		if st == AttentionError {
			errors++
		}
	}
	a.daemon.UpdateState(daemon.StateSnapshot{
		AgentErrors:        errors,
		UnreadDone:         len(a.attention.unreadDone),
		Root:               a.mgr.Root(),
		Attached:           attachedClients > 0,
		AttachedClients:    attachedClients,
		Terminals:          g.Terminals,
		ActiveAgents:       g.ActiveAgents,
		PendingPermissions: g.PendingPermissions,
		PendingReviews:     g.PendingReviews,
		WorkspaceMode:      "ade",
		ActiveLanes:        g.Workspaces,
		RunningLanes:       g.RunningAgents,
	})
}

func pollScreenEvents(scr tcell.Screen, out chan<- tcell.Event, stop <-chan struct{}) {
	defer close(out)
	for {
		ev := <-scr.EventQ()
		if ev == nil {
			return
		}
		select {
		case out <- ev:
		case <-stop:
			return
		}
	}
}

func (a *App) defaultCursorColor() tcell.Color {
	if a.palette.NoColor || !a.palette.FG.IsRGB() {
		return tcell.ColorReset
	}
	return a.palette.FG
}

// Child applications can override the default input cursor with DECSCUSR.
const inputCursorStyle = tcell.CursorStyleSteadyBlock

// Draw the block into the frame so it survives hosts that omit the hardware
// cursor on colored cells. A thin native caret keeps IME positioning intact
// without inverting the entire block a second time.
func (a *App) showComposerCursor(x, y int) {
	ch, st, width := a.screen.Get(x, y)
	bg := st.GetBackground()
	if !bg.Valid() {
		bg = a.palette.ReferenceBG
	}
	fill := tcell.ColorReset
	st = st.Dim(false)
	if !a.palette.NoColor && bg.IsRGB() {
		fill = a.palette.Accent
		if !fill.IsRGB() || contrastRatio(fill, bg) < 3 {
			fill = bestOnColor(bg)
		}
		st = st.Reverse(false).Background(fill).Foreground(bestOnColor(fill))
	} else {
		st = st.Reverse(!st.HasReverse())
	}
	if a.showInputCursor(x, y, tcell.CursorStyleSteadyBar, fill) && width > 0 {
		a.screen.Put(x, y, ch, st)
	}
}

// showInputCursor reports whether the cursor was shown outside a selection.
func (a *App) showInputCursor(x, y int, style tcell.CursorStyle, color tcell.Color) bool {
	// The outer terminal paints its cursor after SGR selection highlighting.
	// Logical selections are confined to the transcript, outside the input.
	if a.sel.active && !a.sel.logical && a.sel.clipRect.Contains(x, y) {
		sx, sy, ex, ey := a.sel.ordered()
		if (y > sy || y == sy && x >= sx) && (y < ey || y == ey && x <= ex) {
			a.screen.HideCursor()
			return false
		}
	}
	a.screen.SetCursorStyle(style, color)
	a.screen.ShowCursor(x, y)
	return true
}

// Draw renders the entire frame cleanly from top to bottom.
func (a *App) Draw() {
	a.moreTermOutput = false
	if a.screen == nil {
		return
	}
	a.inDrawFrame = true
	a.frameStatusesValid = false
	a.frameStatsValid = false
	defer func() {
		a.inDrawFrame = false
		a.frameStatusesValid = false
		a.frameStatsValid = false
		a.frameStatuses = nil
	}()
	a.reconcileThemePreview()
	a.refreshTerminalTheme()
	if a.mirror != nil {
		a.mirror.setTheme(a.styles.Surface, a.styles.Border, a.styles.Surface.Foreground(a.palette.Muted), a.ascii)
	}
	a.syncInboxNotice()
	a.curView = core.ViewSnapshot{}
	a.curView = a.currentView()
	if a.paneReturn.to != a.curView.ActivePaneID {
		a.paneReturn = notificationReturn{}
	}
	a.rememberView(a.curView.WSID)
	if a.launcher.paneID != a.curView.ActivePaneID {
		a.launcher = launcherState{}
	}
	a.launcher.visible = false
	a.reconcileFocus()
	a.syncPaneAttention()
	a.syncTerminalFocus()
	w, h := a.screen.Size()
	a.clicks = a.clicks[:0]
	a.rightClicks = a.rightClicks[:0]
	a.doubleClicks = a.doubleClicks[:0]
	a.scrollbars = a.scrollbars[:0]
	a.tabHits = a.tabHits[:0]
	a.paneHeaders = a.paneHeaders[:0]
	a.groupRailDividers = a.groupRailDividers[:0]
	a.popupClicks = a.popupClicks[:0]
	a.screen.Fill(' ', a.styles.Base)
	a.screen.HideCursor()
	a.screen.SetCursorStyle(tcell.CursorStyleDefault, a.defaultCursorColor())

	if w < 28 || h < 8 {
		msg := "◆ dodo — enlarge terminal"
		if a.ascii {
			msg = "* dodo -- enlarge terminal"
		}
		a.put(1, 0, max(0, w-2), msg, a.styles.Accent.Bold(true))
		a.screen.Show()
		return
	}

	if fullscreen := a.curView.ZoomedPaneID > 0 && a.curView.Layout != nil && a.curView.Layout.FindLeaf(a.curView.ZoomedPaneID) != nil; fullscreen || a.zen {
		a.topBarRect = core.Rect{}
		a.bottomBarRect = core.Rect{}
		a.sidebarRect = core.Rect{}
		a.sidebarDivider = core.Rect{}
		a.canvasRect = core.Rect{X: 0, Y: 0, W: w, H: h}
		if a.focus == FocusSidebar {
			a.SyncFocusWithActivePane()
		}
		a.drawCanvas()
		a.drawSelectionOverlay()
		a.syncSavedUIState()
	} else {
		bodyY := 1
		a.syncSidebarIndex()
		a.topBarRect = core.Rect{X: 0, Y: 0, W: w, H: 1}
		a.bottomBarRect = core.Rect{X: 0, Y: h - 1, W: w, H: 1}
		bodyH := h - bodyY - 1

		sideW := 0
		a.sidebarDivider = core.Rect{}
		if a.sidebarOpen && (w >= 90 || a.sidebarManual) {
			maxW := sidebarMaxForScreen(w)
			minW := min(sidebarMinWidth, maxW)
			want := a.sidebarWidth
			if want <= 0 {
				want = sidebarDefaultWidth
				if w < 120 {
					want = 22
				}
			}
			sideW = max(minW, min(maxW, want))
		}
		if sideW > 0 {
			a.sidebarRect = core.Rect{X: 0, Y: bodyY, W: sideW, H: bodyH}
			a.canvasRect = core.Rect{X: sideW, Y: bodyY, W: w - sideW, H: bodyH}
			// Resize the sidebar by dragging the leftmost pane border directly (no separate divider line).
			a.sidebarDivider = core.Rect{X: a.canvasRect.X, Y: bodyY, W: 1, H: bodyH}
		} else {
			a.sidebarRect = core.Rect{}
			a.canvasRect = core.Rect{X: 0, Y: bodyY, W: w, H: bodyH}
			if a.focus == FocusSidebar {
				a.SyncFocusWithActivePane()
			}
		}

		if sideW > 0 {
			a.drawSidebar()
		}
		a.tabPaneStatus = paneBarStatus{}
		a.drawCanvas()
		// The single pane supplies its live status while drawing its body.
		a.drawTopBar()
		a.drawSelectionOverlay()
		a.drawDragDropOverlay()
		a.drawBottomBar()
		a.syncSavedUIState()
	}

	if a.curView.WS != nil {
		a.drawFloatingPane(a.curView, w, h)
	}

	if a.modal != nil {
		a.drawModal(w, h)
	} else if a.formModal != nil {
		a.drawFormModal(w, h)
	}

	a.screen.Show()
	a.pruneClosedPaneViews()
}

// pruneClosedPaneViews drops cached view state for panes that no longer exist
// in any workspace so long-running daemons do not retain stale transcript caches.
func (a *App) pruneClosedPaneViews() {
	if len(a.agentViews)+len(a.termViews)+len(a.diffViews)+len(a.filesViews)+len(a.configViews)+len(a.inboxViews)+len(a.groupViews)+len(a.prStates)+len(a.issueStates)+len(a.historyStates)+len(a.attention.lastState) == 0 {
		return
	}
	live := a.mgr.LivePaneIDs()
	liveRoots := make(map[string]struct{})
	for _, ws := range a.mgr.Workspaces() {
		if ws.Root != "" {
			liveRoots[ws.Root] = struct{}{}
		}
	}
	for id, av := range a.agentViews {
		if _, ok := live[id]; !ok {
			av.clearAttachments()
			delete(a.agentViews, id)
		}
	}
	for id := range a.termViews {
		if _, ok := live[id]; !ok {
			delete(a.termViews, id)
		}
	}
	for id := range a.diffViews {
		if _, ok := live[id]; !ok {
			delete(a.diffViews, id)
		}
	}
	for id := range a.filesViews {
		if _, ok := live[id]; !ok {
			delete(a.filesViews, id)
		}
	}
	for id, v := range a.configViews {
		if _, ok := live[id]; !ok {
			if v != nil && v.themePreviewActive {
				a.cancelConfigPaneThemePreview(id)
			}
			delete(a.configViews, id)
		}
	}
	for id := range a.inboxViews {
		if _, ok := live[id]; !ok {
			delete(a.inboxViews, id)
		}
	}
	for id := range a.groupViews {
		if _, ok := live[id]; !ok {
			delete(a.groupViews, id)
			if a.dragGroupRailPaneID == id {
				a.dragGroupRailPaneID = 0
				a.dragClientID = 0
			}
		}
	}
	for root := range a.prStates {
		if _, ok := liveRoots[root]; !ok {
			delete(a.prStates, root)
		}
	}
	for root := range a.issueStates {
		if _, ok := liveRoots[root]; !ok {
			delete(a.issueStates, root)
		}
	}
	for root := range a.historyStates {
		if _, ok := liveRoots[root]; !ok {
			delete(a.historyStates, root)
		}
	}
	a.attention.prune(live)
}

// syncSidebarIndex keeps the sidebar cursor on the active pane/tab (when expanded)
// or active workspace unless the user is browsing the sidebar.
func (a *App) syncSidebarIndex() {
	if a.focus == FocusSidebar {
		return
	}
	a.selectCurrentSidebarEntry()
}

func (a *App) selectCurrentSidebarEntry() {
	entries := a.sidebarEntries()
	next := -1
	if a.sidebarMode == sidebarGroups {
		for i, e := range entries {
			if e.groupActive {
				next = i
				break
			}
		}
	} else {
		fallbackTab := -1
		fallbackWS := -1
		for i, e := range entries {
			if e.isPane && e.ws.Active && e.tab.Active && e.pane.Active {
				next = i
				break
			}
			if e.isTab && e.ws.Active && e.tab.Active {
				fallbackTab = i
			}
			if !e.isTab && !e.isPane && e.ws.Active {
				fallbackWS = i
			}
		}
		if next < 0 && fallbackTab >= 0 {
			next = fallbackTab
		} else if next < 0 && fallbackWS >= 0 {
			next = fallbackWS
		}
	}
	if next >= 0 && next != a.sidebarIdx {
		a.sidebarIdx = next
		a.sidebarFollowCursor = true
	}
}

// reconcileFocus keeps a.focus aligned with the active pane whenever a pane is
// closed asynchronously (e.g. shell exit or `dodo mux kill-pane`).
func (a *App) reconcileFocus() {
	if a.focus == FocusSidebar {
		return
	}
	p := a.currentPane()
	if p == nil {
		return
	}
	switch p.Kind {
	case core.PaneAgent:
		if a.focus != FocusAgentInput && a.focus != FocusAgentLog {
			a.focus = FocusAgentInput
		}
	case core.PaneTerminal:
		a.focus = FocusTerminal
	case core.PaneDiff:
		a.focus = FocusDiff
	case core.PaneFiles:
		a.focus = FocusFiles
	case core.PaneConfig:
		a.focus = FocusConfig
	case core.PaneInbox:
		a.focus = FocusInbox
	case core.PaneGroup:
		if a.focus != FocusGroupInput && a.focus != FocusGroupLog {
			a.focus = FocusGroupInput
		}
	}
	a.syncTerminalFocus()
}

func (a *App) registerClick(r core.Rect, fn func()) {
	if r.W > 0 && r.H > 0 && fn != nil {
		if a.inPopupRender {
			a.popupClicks = append(a.popupClicks, clickTarget{rect: r, fn: fn})
		} else {
			a.clicks = append(a.clicks, clickTarget{rect: r, fn: fn})
		}
	}
}

func (a *App) registerRightClick(r core.Rect, fn func()) {
	if r.W > 0 && r.H > 0 && fn != nil {
		a.rightClicks = append(a.rightClicks, clickTarget{rect: r, fn: fn})
	}
}

func (a *App) registerDoubleClick(r core.Rect, fn func()) {
	if r.W > 0 && r.H > 0 && fn != nil {
		a.doubleClicks = append(a.doubleClicks, clickTarget{rect: r, fn: fn})
	}
}

func (a *App) registerScrollbar(sb scrollbarTarget) {
	if sb.rect.W > 0 && sb.rect.H > 0 && sb.total > sb.visible && sb.onScroll != nil {
		a.scrollbars = append(a.scrollbars, sb)
	}
}

func (a *App) drawCanvas() {
	vs := a.currentView()
	a.curView = vs
	ws := vs.WS
	if ws == nil || vs.Layout == nil {
		return
	}
	zoom := vs.ZoomedPaneID
	if a.zen {
		zoom = vs.ActivePaneID
	}
	rects, divs := vs.Layout.Layout(a.canvasRect, zoom)
	// Temporarily isolate the active pane when the split tree no longer fits.
	// Never rewrite the saved tree or the shared zoom flag.
	if zoom == 0 && a.canvasRect.W < 90 && len(vs.LeafIDs) > 1 {
		for _, rect := range rects {
			if rect.W < 32 || rect.H < 7 || len(rects) < len(vs.LeafIDs) {
				rects, divs = vs.Layout.Layout(a.canvasRect, vs.ActivePaneID)
				break
			}
		}
	}
	// Only the leading edge of the next pane is a divider. The last
	// row of the previous pane now belongs to its content.
	for i := range divs {
		d := &divs[i]
		if d.Axis == core.SplitVertical {
			d.Rect.Y++
			d.Rect.H--
		}
	}
	a.dividers = divs

	// Refresh mouse hitboxes for visible panes without clobbering sibling tabs'
	// rects when multiple independent clients render different tabs of ws.
	if a.paneRects == nil {
		a.paneRects = make(map[int]core.Rect, len(rects))
	} else {
		clear(a.paneRects)
	}
	if a.paneContentRects == nil {
		a.paneContentRects = make(map[int]core.Rect, len(rects))
	} else {
		clear(a.paneContentRects)
	}
	if !a.viewOverride {
		for id, p := range ws.Panes {
			if p == nil {
				continue
			}
			if _, visible := rects[id]; !visible {
				p.Rect = core.Rect{}
				p.BodyRect = core.Rect{}
				if tv := a.termViews[id]; tv != nil {
					tv.contentRect = core.Rect{}
				}
			}
		}
	}
	a.tiledPaneCount = len(rects)
	a.activeTiledFrame = core.Rect{}
	for _, id := range vs.LeafIDs {
		p := ws.Panes[id]
		if p == nil {
			continue
		}
		r, visible := rects[id]
		if !visible {
			if !a.viewOverride {
				p.Rect = core.Rect{}
				p.BodyRect = core.Rect{}
				if tv := a.termViews[id]; tv != nil {
					tv.contentRect = core.Rect{}
				}
			}
			continue
		}
		a.paneRects[id] = r
		p.Rect = r
		focused := vs.ActivePaneID == id && a.focus != FocusSidebar && a.modal == nil && a.formModal == nil
		switch p.Kind {
		case core.PaneAgent:
			a.drawAgentPane(ws, p, r, focused)
		case core.PaneTerminal:
			a.drawTerminalPane(ws, p, r, focused)
		case core.PaneDiff:
			a.drawDiffPane(ws, p, r, focused)
		case core.PaneFiles:
			a.drawFilesPane(ws, p, r, focused)
		case core.PaneConfig:
			a.drawConfigPane(ws, p, r, focused)
		case core.PaneInbox:
			a.drawInboxPane(ws, p, r, focused)
		case core.PaneGroup:
			a.drawGroupPane(ws, p, r, focused)
		}
	}
	// A resize guide replaces all focus corners, including those away from
	// the moving seam. Restore the outline on the first frame after release.
	if (a.dragSidebar || a.dragDivider != nil || a.dragGroupRailPaneID != 0) && a.dragVisibleForDraw(a.dragClientID) {
		a.drawResizeGuide()
	} else if a.activeTiledFrame.W > 0 {
		a.drawFocusOutline(a.activeTiledFrame)
	} else if a.tiledPaneCount > 1 && a.sidebarRect.W > 0 && a.focus == FocusSidebar && a.modal == nil && a.formModal == nil && !a.hasVisibleFloatingPopup() {
		a.drawFocusOutline(a.sidebarRect)
	}
	a.activeTiledFrame = core.Rect{}
}
