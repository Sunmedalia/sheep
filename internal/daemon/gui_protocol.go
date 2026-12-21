package daemon

// --- GUI Snapshot & Workbench DTOs ---

// GUILayoutNode mirrors core.LayoutNode so the browser BSP renderer stays 100% isomorphic.
type GUILayoutNode struct {
	PaneID int            `json:"paneId,omitempty"`
	Axis   string         `json:"axis,omitempty"` // "horizontal" | "vertical"
	Ratio  float64        `json:"ratio,omitempty"`
	Left   *GUILayoutNode `json:"left,omitempty"`
	Right  *GUILayoutNode `json:"right,omitempty"`
}

// GUITerminalTabInfo summarizes one shell sub-tab inside a terminal pane.
type GUITerminalTabInfo struct {
	ID          int    `json:"id"`
	Title       string `json:"title"`
	CustomTitle bool   `json:"customTitle,omitempty"`
	Dir         string `json:"dir,omitempty"`
	Active      bool   `json:"active"`
	Exited      bool   `json:"exited,omitempty"`
	ExitCode    int    `json:"exitCode,omitempty"`
	UnreadAlert bool   `json:"unreadAlert,omitempty"`
}

// GUIPaneInfo describes one pane inside a workspace tab.
type GUIPaneInfo struct {
	ID                 int                  `json:"id"`
	Ref                string               `json:"ref"`
	UID                string               `json:"uid"`
	WorkspaceID        int                  `json:"workspaceId"`
	TabID              int                  `json:"tabId"`
	Kind               string               `json:"kind"`
	Title              string               `json:"title"`
	CustomTitle        bool                 `json:"customTitle,omitempty"`
	GroupID            string               `json:"groupId,omitempty"`
	Active             bool                 `json:"active"`
	Hidden             bool                 `json:"hidden,omitempty"`
	Zoomed             bool                 `json:"zoomed,omitempty"`
	CWD                string               `json:"cwd,omitempty"`
	Branch             string               `json:"branch,omitempty"`
	State              string               `json:"state,omitempty"` // "idle" | "running" | "permission" | "blocked" | "done" | "error" | "exited"
	Activity           string               `json:"activity,omitempty"`
	Running            bool                 `json:"running,omitempty"`
	AgentID            string               `json:"agentId,omitempty"`
	AgentName          string               `json:"agentName,omitempty"`
	Tool               string               `json:"tool,omitempty"`
	Model              string               `json:"model,omitempty"`
	ProviderID         string               `json:"providerId,omitempty"`
	Mode               string               `json:"mode,omitempty"`
	PendingPermissions int                  `json:"pendingPermissions,omitempty"`
	ExternalAgent      string               `json:"externalAgent,omitempty"`
	ExternalAgentState string               `json:"externalAgentState,omitempty"`
	ExternalAgentMsg   string               `json:"externalAgentMessage,omitempty"`
	Blocked            bool                 `json:"blocked,omitempty"`
	BlockSource        string               `json:"blockSource,omitempty"` // "native" | "hook" | "screen"
	BlockKind          string               `json:"blockKind,omitempty"`
	BlockSummary       string               `json:"blockSummary,omitempty"`
	ActiveTermTabID    int                  `json:"activeTermTabId,omitempty"`
	TerminalTabs       []GUITerminalTabInfo `json:"terminalTabs,omitempty"`
}

// GUIWorkspaceTabInfo describes one tab inside a workspace.
type GUIWorkspaceTabInfo struct {
	ID           int            `json:"id"`
	Ref          string         `json:"ref"`
	Index        int            `json:"index"`
	Title        string         `json:"title"`
	CustomTitle  bool           `json:"customTitle,omitempty"`
	Active       bool           `json:"active"`
	ActivePaneID int            `json:"activePaneId"`
	ZoomedPaneID int            `json:"zoomedPaneId,omitempty"`
	SyncInput    bool           `json:"syncInput,omitempty"`
	Layout       *GUILayoutNode `json:"layout,omitempty"`
	HiddenIDs    []int          `json:"hiddenIds,omitempty"`
	Panes        []GUIPaneInfo  `json:"panes"`
	RunningCount int            `json:"runningCount,omitempty"`
	PermCount    int            `json:"permCount,omitempty"`
	HasError     bool           `json:"hasError,omitempty"`
}

// GUIFloatingPaneInfo describes a workspace's persistent floating popup terminal overlay.
type GUIFloatingPaneInfo struct {
	Visible         bool   `json:"visible"`
	Title           string `json:"title"`
	PaneID          int    `json:"paneId"`
	PaneUID         string `json:"paneUid"`
	WidthPct        int    `json:"widthPct"`
	HeightPct       int    `json:"heightPct"`
	CWD             string `json:"cwd,omitempty"`
	Exited          bool   `json:"exited,omitempty"`
	ExitCode        int    `json:"exitCode,omitempty"`
	ActiveTermTabID int    `json:"activeTermTabId,omitempty"`
}

// GUIWorkspaceInfo describes one workspace (shared directory or git worktree).
type GUIWorkspaceInfo struct {
	ID           int                   `json:"id"`
	Ref          string                `json:"ref"`
	UID          string                `json:"uid,omitempty"`
	Title        string                `json:"title"`
	Root         string                `json:"root"`
	Branch       string                `json:"branch,omitempty"`
	Ahead        int                   `json:"ahead,omitempty"`
	Behind       int                   `json:"behind,omitempty"`
	DirtyFiles   int                   `json:"dirtyFiles,omitempty"`
	IsWorktree   bool                  `json:"isWorktree,omitempty"`
	Active       bool                  `json:"active"`
	ActiveTabID  int                   `json:"activeTabId"`
	ReviewFiles  int                   `json:"reviewFiles,omitempty"`
	RunningCount int                   `json:"runningCount,omitempty"`
	PermCount    int                   `json:"permCount,omitempty"`
	HasError     bool                  `json:"hasError,omitempty"`
	Floating     *GUIFloatingPaneInfo  `json:"floating,omitempty"`
	Tabs         []GUIWorkspaceTabInfo `json:"tabs"`
}

// GUIGroupSummary summarizes one multi-agent group room for the sidebar.
type GUIGroupSummary struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Topic       string `json:"topic,omitempty"`
	Mode        string `json:"mode,omitempty"`
	MemberCount int    `json:"memberCount"`
	Archived    bool   `json:"archived,omitempty"`
}

// GUIPermissionEntry represents one unified blocked/approval request (Native, Hook, or Screen).
type GUIPermissionEntry struct {
	ID          string                `json:"id"`
	WorkspaceID int                   `json:"workspaceId"`
	TabID       int                   `json:"tabId"`
	PaneID      int                   `json:"paneId"`
	PaneRef     string                `json:"paneRef"`
	PaneUID     string                `json:"paneUid"`
	Source      string                `json:"source"` // "native" | "hook" | "screen"
	Kind        string                `json:"kind,omitempty"`
	AgentName   string                `json:"agentName"`
	ToolName    string                `json:"toolName,omitempty"`
	Title       string                `json:"title"`
	Detail      string                `json:"detail,omitempty"`
	FullDetail  string                `json:"fullDetail,omitempty"`
	Risk        string                `json:"risk,omitempty"`
	CanAlways   bool                  `json:"canAlways,omitempty"`
	Options     []GUIPermissionOption `json:"options,omitempty"`
	CreatedAtMs int64                 `json:"createdAtMs,omitempty"`
}

// GUIPermissionOption describes one resolution action for a permission request.
type GUIPermissionOption struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Kind  string `json:"kind"`
}

// GUILaunchTool describes an installed CLI agent or tool shown in the quick-launcher.
type GUILaunchTool struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Path   string `json:"path,omitempty"`
	Hooked bool   `json:"hooked,omitempty"`
}

// GUISnapshotResponse is the full structural snapshot served to Dodo GUI.
type GUISnapshotResponse struct {
	DaemonID           string               `json:"daemonId,omitempty"`
	Root               string               `json:"root"`
	Version            string               `json:"version,omitempty"`
	EventSeq           uint64               `json:"eventSeq"`
	ActiveWorkspaceID  int                  `json:"activeWorkspaceId"`
	ActiveTabID        int                  `json:"activeTabId"`
	ActivePaneID       int                  `json:"activePaneId"`
	ActiveTheme        string               `json:"activeTheme,omitempty"`
	TerminalScrollback int                  `json:"terminalScrollback,omitempty"`
	Workspaces         []GUIWorkspaceInfo   `json:"workspaces"`
	Groups             []GUIGroupSummary    `json:"groups"`
	Permissions        []GUIPermissionEntry `json:"permissions"`
	Ports              []MuxPortInfo        `json:"ports"`
	LaunchTools        []GUILaunchTool      `json:"launchTools"`
	UnreadInbox        int                  `json:"unreadInbox,omitempty"`
}

// --- GUI Agent DTOs ---

type GUIAgentSnapshotRequest struct {
	Target string `json:"target,omitempty"`
}

type GUITranscriptItem struct {
	ID          string `json:"id"`
	StepID      string `json:"stepId,omitempty"`
	Kind        string `json:"kind"` // "user" | "assistant" | "thinking" | "tool" | "system" | "error"
	Text        string `json:"text"`
	Title       string `json:"title,omitempty"`
	ToolName    string `json:"toolName,omitempty"`
	ToolStatus  string `json:"toolStatus,omitempty"` // "running" | "done" | "failed"
	Summary     string `json:"summary,omitempty"`
	Args        string `json:"args,omitempty"`
	IsDiff      bool   `json:"isDiff,omitempty"`
	Detail      string `json:"detail,omitempty"`
	DurationMs  int64  `json:"durationMs,omitempty"`
	Collapsed   bool   `json:"collapsed,omitempty"`
	Finished    bool   `json:"finished,omitempty"`
	CreatedAtMs int64  `json:"createdAtMs,omitempty"`
}

type GUIPlanEntry struct {
	Content  string `json:"content"`
	Priority string `json:"priority,omitempty"`
	Status   string `json:"status"`
}

type GUIAvailableModel struct {
	ProviderID string `json:"providerId"`
	Model      string `json:"model"`
	Label      string `json:"label"`
}

type GUIAgentSnapshotResponse struct {
	WorkspaceID           int                  `json:"workspaceId"`
	TabID                 int                  `json:"tabId"`
	PaneID                int                  `json:"paneId"`
	PaneUID               string               `json:"paneUid"`
	PaneRef               string               `json:"paneRef"`
	Revision              uint64               `json:"revision"`
	AgentID               string               `json:"agentId"`
	AgentName             string               `json:"agentName"`
	SessionID             string               `json:"sessionId,omitempty"`
	IsNative              bool                 `json:"isNative"`
	ProviderID            string               `json:"providerId,omitempty"`
	Model                 string               `json:"model,omitempty"`
	Mode                  string               `json:"mode"`
	ReasoningEffort       string               `json:"reasoningEffort,omitempty"`
	ThinkingDisplay       string               `json:"thinkingDisplay,omitempty"`
	State                 string               `json:"state"`
	TurnActive            bool                 `json:"turnActive"`
	TurnStartedAtMs       int64                `json:"turnStartedAtMs,omitempty"`
	Items                 []GUITranscriptItem  `json:"items"`
	Plan                  []GUIPlanEntry       `json:"plan"`
	Permissions           []GUIPermissionEntry `json:"permissions"`
	Queued                []string             `json:"queued"`
	Draft                 string               `json:"draft,omitempty"`
	InputTokens           int                  `json:"inputTokens"`
	OutputTokens          int                  `json:"outputTokens"`
	LastPrompt            int                  `json:"lastPrompt"`
	ContextWindow         int                  `json:"contextWindow"`
	FallbackWindow        int                  `json:"fallbackWindow,omitempty"`
	PromptEstimated       bool                 `json:"promptEstimated,omitempty"`
	LastCacheRead         int                  `json:"lastCacheRead"`
	CacheReadTokens       int                  `json:"cacheReadTokens"`
	CacheWriteTokens      int                  `json:"cacheWriteTokens"`
	CostUSD               float64              `json:"costUsd"`
	HasPricing            bool                 `json:"hasPricing,omitempty"`
	OutputTokensPerSecond float64              `json:"outputTokensPerSecond"`
	SpeedEstimated        bool                 `json:"speedEstimated,omitempty"`
	Verification          string               `json:"verification,omitempty"`
	LastError             string               `json:"lastError,omitempty"`
	AvailableModels       []GUIAvailableModel  `json:"availableModels"`
	AvailableAgents       []GUIAvailableAgent  `json:"availableAgents"`
	SlashCommands         []GUISlashCommandDTO `json:"slashCommands"`
	RewindCount           int                  `json:"rewindCount,omitempty"`
}

type GUIImageAttachment struct {
	Path     string `json:"path,omitempty"`
	Label    string `json:"label,omitempty"`
	MimeType string `json:"mimeType"`
	Data     string `json:"data"`
}

type GUIAgentSendRequest struct {
	Target     string               `json:"target,omitempty"`
	Prompt     string               `json:"prompt"`
	FocusPaths []string             `json:"focusPaths,omitempty"`
	Images     []GUIImageAttachment `json:"images,omitempty"`
	Queue      bool                 `json:"queue,omitempty"`
	FollowUp   bool                 `json:"followUp,omitempty"`
	Effort     string               `json:"effort,omitempty"`
}

// --- GUI Layout & Workspace DTOs ---

type GUILayoutSetRatioRequest struct {
	WorkspaceID int      `json:"workspaceId"`
	TabID       int      `json:"tabId"`
	Path        []string `json:"path"` // sequence of "L" / "R"
	Ratio       float64  `json:"ratio"`
}

type GUILayoutDockRequest struct {
	WorkspaceID   int    `json:"workspaceId"`
	TabID         int    `json:"tabId"`
	SourcePaneUID string `json:"sourcePaneUid,omitempty"`
	SourcePaneID  int    `json:"sourcePaneId,omitempty"`
	TargetPaneUID string `json:"targetPaneUid,omitempty"`
	TargetPaneID  int    `json:"targetPaneId,omitempty"`
	Position      string `json:"position"` // "left" | "right" | "top" | "bottom" | "swap"
}

type GUITabMoveRequest struct {
	WorkspaceID int `json:"workspaceId"`
	TabID       int `json:"tabId"`
	NewIndex    int `json:"newIndex"`
}

type GUILayoutMovePaneToTabRequest struct {
	WorkspaceID   int    `json:"workspaceId"`
	SourcePaneUID string `json:"sourcePaneUid,omitempty"`
	SourcePaneID  int    `json:"sourcePaneId,omitempty"`
	TargetTabID   int    `json:"targetTabId"`
}

type GUISwitchWorkspaceRequest struct {
	WorkspaceID int    `json:"workspaceId,omitempty"`
	TabID       int    `json:"tabId,omitempty"`
	PaneID      int    `json:"paneId,omitempty"`
	Target      string `json:"target,omitempty"`
}

// --- GUI PTY Control & Stream DTOs ---

type GUIPTYInputRequest struct {
	Target     string `json:"target"`
	TermTabID  int    `json:"termTabId,omitempty"`
	DataBase64 string `json:"dataBase64"`
}

type GUIPTYResizeRequest struct {
	Target    string `json:"target"`
	TermTabID int    `json:"termTabId,omitempty"`
	Cols      int    `json:"cols"`
	Rows      int    `json:"rows"`
}

type GUIPTYTabRequest struct {
	Op        string `json:"op"` // "new" | "switch" | "close" | "rename" | "move"
	Target    string `json:"target"`
	TermTabID int    `json:"termTabId,omitempty"`
	Title     string `json:"title,omitempty"`
	Cmd       string `json:"cmd,omitempty"`
	Dir       string `json:"dir,omitempty"`
	NewIndex  int    `json:"newIndex,omitempty"`
}

type GUIPTYTabResponse struct {
	OK        bool                 `json:"ok"`
	TermTabID int                  `json:"termTabId,omitempty"`
	Tabs      []GUITerminalTabInfo `json:"tabs"`
}

type GUIPTYStreamEvent struct {
	Type       string `json:"type"` // "pty.init" | "pty.data" | "pty.exited" | "pty.error"
	PaneUID    string `json:"paneUid,omitempty"`
	TermTabID  int    `json:"termTabId,omitempty"`
	Title      string `json:"title,omitempty"`
	CWD        string `json:"cwd,omitempty"`
	Cols       int    `json:"cols,omitempty"`
	Rows       int    `json:"rows,omitempty"`
	Exited     bool   `json:"exited,omitempty"`
	ExitCode   int    `json:"exitCode,omitempty"`
	More       bool   `json:"more,omitempty"`
	DataBase64 string `json:"dataBase64,omitempty"`
	Error      string `json:"error,omitempty"`
}

// --- GUI Theme DTOs ---

type GUIThemeDTO struct {
	Name            string     `json:"name"`
	Label           string     `json:"label"`
	Description     string     `json:"description,omitempty"`
	Category        string     `json:"category,omitempty"` // "contrast" | "mono"
	Tagline         string     `json:"tagline,omitempty"`
	Tone            string     `json:"tone"` // "dark" | "light" | "terminal"
	Custom          bool       `json:"custom,omitempty"`
	IsLight         bool       `json:"isLight"`
	Background      string     `json:"background"`
	Foreground      string     `json:"foreground"`
	Surface         string     `json:"surface"`
	Raised          string     `json:"raised"`
	ChromeBG        string     `json:"chromeBg"`
	Muted           string     `json:"muted"`
	Disabled        string     `json:"disabled"`
	Accent          string     `json:"accent"`
	AccentSecondary string     `json:"accentSecondary,omitempty"`
	OnAccent        string     `json:"onAccent"`
	Border          string     `json:"border"`
	BorderFocus     string     `json:"borderFocus"`
	Selection       string     `json:"selection"`
	Success         string     `json:"success"`
	Warning         string     `json:"warning"`
	Danger          string     `json:"danger"`
	Info            string     `json:"info"`
	DiffAddBG       string     `json:"diffAddBg"`
	DiffAddFG       string     `json:"diffAddFg"`
	DiffDelBG       string     `json:"diffDelBg"`
	DiffDelFG       string     `json:"diffDelFg"`
	ANSI            [16]string `json:"ansi"`
	// Dual-tone studio chrome tokens
	CanvasBG        string    `json:"canvasBg,omitempty"`
	SidebarBG       string    `json:"sidebarBg,omitempty"`
	SidebarSurface  string    `json:"sidebarSurface,omitempty"`
	SidebarFG       string    `json:"sidebarFg,omitempty"`
	SidebarMuted    string    `json:"sidebarMuted,omitempty"`
	SidebarBorder   string    `json:"sidebarBorder,omitempty"`
	SidebarActiveBG string    `json:"sidebarActiveBg,omitempty"`
	SidebarAccent   string    `json:"sidebarAccent,omitempty"`
	SidebarIsLight  bool      `json:"sidebarIsLight,omitempty"`
	RailBG          string    `json:"railBg,omitempty"`
	RailFG          string    `json:"railFg,omitempty"`
	RailActiveBG    string    `json:"railActiveBg,omitempty"`
	TopBarBG        string    `json:"topbarBg,omitempty"`
	TopBarFG        string    `json:"topbarFg,omitempty"`
	TopBarMuted     string    `json:"topbarMuted,omitempty"`
	TopBarBorder    string    `json:"topbarBorder,omitempty"`
	TopBarActiveBG  string    `json:"topbarActiveBg,omitempty"`
	Swatches        [4]string `json:"swatches,omitempty"`
}

type GUIThemesResponse struct {
	ActiveName string        `json:"activeName"`
	Mode       string        `json:"mode,omitempty"`
	Themes     []GUIThemeDTO `json:"themes"`
}

type GUISetThemeRequest struct {
	Name string `json:"name"`
}

// --- Phase 2: Diff Review & Git Workbench DTOs ---

type GUIDiffSnapshotRequest struct {
	WorkspaceID int  `json:"workspaceId,omitempty"`
	Refresh     bool `json:"refresh,omitempty"`
}

type GUIDiffSummaryDTO struct {
	PendingFiles int `json:"pendingFiles"`
	PendingHunks int `json:"pendingHunks"`
	Added        int `json:"added"`
	Removed      int `json:"removed"`
}

type GUIDiffIssueDTO struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

type GUIDiffSpanDTO struct {
	Start int `json:"start"`
	End   int `json:"end"`
}

type GUIDiffRowDTO struct {
	OldLine  string           `json:"oldLine"`
	NewLine  string           `json:"newLine"`
	OldNum   int              `json:"oldNum"`
	NewNum   int              `json:"newNum"`
	Removed  bool             `json:"removed,omitempty"`
	Added    bool             `json:"added,omitempty"`
	OldSpans []GUIDiffSpanDTO `json:"oldSpans"`
	NewSpans []GUIDiffSpanDTO `json:"newSpans"`
}

type GUIDiffHunkDTO struct {
	ID            string          `json:"id"`
	Index         int             `json:"index"`
	BaseStartLine int             `json:"baseStartLine"`
	BaseLineCount int             `json:"baseLineCount"`
	CurrStartLine int             `json:"currStartLine"`
	CurrLineCount int             `json:"currLineCount"`
	Added         int             `json:"added"`
	Removed       int             `json:"removed"`
	Rows          []GUIDiffRowDTO `json:"rows"`
}

type GUIDiffFileDTO struct {
	AbsPath          string           `json:"absPath"`
	RelPath          string           `json:"relPath"`
	Rev              uint64           `json:"rev"`
	Source           string           `json:"source"`
	AgentName        string           `json:"agentName,omitempty"`
	BaseExists       bool             `json:"baseExists"`
	CurrExists       bool             `json:"currExists"`
	Binary           bool             `json:"binary,omitempty"`
	TooLarge         bool             `json:"tooLarge,omitempty"`
	ExternalConflict bool             `json:"externalConflict,omitempty"`
	Added            int              `json:"added"`
	Removed          int              `json:"removed"`
	CanUndo          bool             `json:"canUndo,omitempty"`
	GitStaged        bool             `json:"gitStaged,omitempty"`
	GitUnstaged      bool             `json:"gitUnstaged,omitempty"`
	GitUntracked     bool             `json:"gitUntracked,omitempty"`
	GitConflicted    bool             `json:"gitConflicted,omitempty"`
	GitIndex         string           `json:"gitIndex,omitempty"`
	GitWorktree      string           `json:"gitWorktree,omitempty"`
	Hunks            []GUIDiffHunkDTO `json:"hunks"`
}

type GUIGitStatusFileDTO struct {
	Path       string `json:"path"`
	OldPath    string `json:"oldPath,omitempty"`
	Index      string `json:"index,omitempty"`
	Worktree   string `json:"worktree,omitempty"`
	Staged     bool   `json:"staged,omitempty"`
	Unstaged   bool   `json:"unstaged,omitempty"`
	Untracked  bool   `json:"untracked,omitempty"`
	Conflicted bool   `json:"conflicted,omitempty"`
}

type GUIGitCommitFileDTO struct {
	Path    string `json:"path"`
	OldPath string `json:"oldPath,omitempty"`
	Status  string `json:"status"`
}

type GUIGitCommitDiffDTO struct {
	Hash     string           `json:"hash,omitempty"`
	Path     string           `json:"path"`
	OldPath  string           `json:"oldPath,omitempty"`
	Status   string           `json:"status,omitempty"`
	OldLabel string           `json:"oldLabel,omitempty"`
	NewLabel string           `json:"newLabel,omitempty"`
	Binary   bool             `json:"binary,omitempty"`
	TooLarge bool             `json:"tooLarge,omitempty"`
	Added    int              `json:"added"`
	Removed  int              `json:"removed"`
	Hunks    []GUIDiffHunkDTO `json:"hunks"`
}

type GUIDiffSnapshotResponse struct {
	WorkspaceID     int                   `json:"workspaceId"`
	Root            string                `json:"root"`
	Branch          string                `json:"branch,omitempty"`
	Upstream        string                `json:"upstream,omitempty"`
	Ahead           int                   `json:"ahead,omitempty"`
	Behind          int                   `json:"behind,omitempty"`
	Detached        bool                  `json:"detached,omitempty"`
	Reloading       bool                  `json:"reloading,omitempty"`
	MergeInProgress bool                  `json:"mergeInProgress,omitempty"`
	Summary         GUIDiffSummaryDTO     `json:"summary"`
	Issues          []GUIDiffIssueDTO     `json:"issues"`
	Files           []GUIDiffFileDTO      `json:"files"`
	GitFiles        []GUIGitStatusFileDTO `json:"gitFiles"`
}

type GUIDiffActionRequest struct {
	WorkspaceID int    `json:"workspaceId,omitempty"`
	Op          string `json:"op"` // "refresh"|"accept_hunk"|"reject_hunk"|"accept_file"|"reject_file"|"undo_accept"|"accept_all"|"reject_all"
	AbsPath     string `json:"absPath,omitempty"`
	ExpectedRev uint64 `json:"expectedRev,omitempty"`
	HunkIdx     int    `json:"hunkIdx,omitempty"`
}

type GUIGitRequest struct {
	WorkspaceID int    `json:"workspaceId,omitempty"`
	Op          string `json:"op"` // "branches"|"switch_branch"|"log"|"status"|"stage_file"|"unstage_file"|"stage_all"|"unstage_all"|"commit"|"create_branch"|"delete_branch"|"merge_branch"|"abort_merge"|"fetch"|"pull"|"push"|"commit_diff"|"file_diff"
	Branch      string `json:"branch,omitempty"`
	Limit       int    `json:"limit,omitempty"`
	Hash        string `json:"hash,omitempty"`
	Path        string `json:"path,omitempty"`
	OldPath     string `json:"oldPath,omitempty"`
	Status      string `json:"status,omitempty"`
	From        string `json:"from,omitempty"`
	Ref         string `json:"ref,omitempty"`
	Message     string `json:"message,omitempty"`
	Amend       bool   `json:"amend,omitempty"`
	StageAll    bool   `json:"stageAll,omitempty"`
	SwitchTo    bool   `json:"switchTo,omitempty"`
	Track       bool   `json:"track,omitempty"`
	SetUpstream bool   `json:"setUpstream,omitempty"`
	Staged      bool   `json:"staged,omitempty"`
}

type GUIGitBranchDTO struct {
	Name     string `json:"name"`
	Ref      string `json:"ref"`
	Upstream string `json:"upstream,omitempty"`
	Hash     string `json:"hash,omitempty"`
	Subject  string `json:"subject,omitempty"`
	Worktree string `json:"worktree,omitempty"`
	Current  bool   `json:"current,omitempty"`
	Remote   bool   `json:"remote,omitempty"`
}

type GUIGitCommitDTO struct {
	Hash    string                `json:"hash"`
	Short   string                `json:"short"`
	Author  string                `json:"author,omitempty"`
	Age     string                `json:"age,omitempty"`
	Date    string                `json:"date,omitempty"`
	Refs    string                `json:"refs,omitempty"`
	Subject string                `json:"subject"`
	Files   []GUIGitCommitFileDTO `json:"files"`
}

type GUIGitResponse struct {
	OK              bool                  `json:"ok"`
	Branch          string                `json:"branch,omitempty"`
	Upstream        string                `json:"upstream,omitempty"`
	Ahead           int                   `json:"ahead,omitempty"`
	Behind          int                   `json:"behind,omitempty"`
	MergeInProgress bool                  `json:"mergeInProgress,omitempty"`
	Output          string                `json:"output,omitempty"`
	Branches        []GUIGitBranchDTO     `json:"branches"`
	Commits         []GUIGitCommitDTO     `json:"commits"`
	GitFiles        []GUIGitStatusFileDTO `json:"gitFiles"`
	CommitDiff      *GUIGitCommitDiffDTO  `json:"commitDiff,omitempty"`
}

// --- Phase 2: Files Viewer & Quick Open DTOs ---

type GUIFilesTreeRequest struct {
	WorkspaceID int    `json:"workspaceId,omitempty"`
	PaneUID     string `json:"paneUid,omitempty"`
	Filter      string `json:"filter,omitempty"`
	TogglePath  string `json:"togglePath,omitempty"`
	Refresh     bool   `json:"refresh,omitempty"`
}

type GUIFilesTreeRowDTO struct {
	Path     string `json:"path"`
	RelPath  string `json:"relPath"`
	Name     string `json:"name"`
	Depth    int    `json:"depth"`
	Dir      bool   `json:"dir"`
	Expanded bool   `json:"expanded,omitempty"`
}

type GUIFilesTreeResponse struct {
	Root          string               `json:"root"`
	Rev           uint64               `json:"rev"`
	Truncated     bool                 `json:"truncated,omitempty"`
	Rows          []GUIFilesTreeRowDTO `json:"rows"`
	AllFilesCount int                  `json:"allFilesCount"`
}

type GUIFilesReadRequest struct {
	WorkspaceID int    `json:"workspaceId,omitempty"`
	PaneUID     string `json:"paneUid,omitempty"`
	Path        string `json:"path,omitempty"`
}

type GUISyntaxSpanDTO struct {
	Start int    `json:"start"`
	End   int    `json:"end"`
	Token string `json:"token"`
}

type GUIFilesReadResponse struct {
	AbsPath   string               `json:"absPath"`
	RelPath   string               `json:"relPath"`
	Lines     []string             `json:"lines"`
	LineSpans [][]GUISyntaxSpanDTO `json:"lineSpans"`
	Truncated bool                 `json:"truncated,omitempty"`
	Binary    bool                 `json:"binary,omitempty"`
	LoadErr   string               `json:"loadErr,omitempty"`
}

type GUIFilesSearchRequest struct {
	WorkspaceID int    `json:"workspaceId,omitempty"`
	Query       string `json:"query"`
	Limit       int    `json:"limit,omitempty"`
}

type GUIFilesSearchResponse struct {
	Root  string   `json:"root"`
	Files []string `json:"files"`
}

// --- Phase 2: Group Pane DTO ---

type GUIGroupSetPaneRequest struct {
	Target  string `json:"target,omitempty"`
	GroupID string `json:"groupId"`
	Open    bool   `json:"open,omitempty"`
}

// --- Phase 3: Settings, Providers, Models & External Hooks DTOs ---

type GUIModelConfigDTO struct {
	ID               string `json:"id"`
	Name             string `json:"name,omitempty"`
	ContextWindow    int    `json:"contextWindow,omitempty"`
	MaxOutputTokens  int    `json:"maxOutputTokens,omitempty"`
	Disabled         bool   `json:"disabled,omitempty"`
	SupportsThinking *bool  `json:"supportsThinking,omitempty"`
	SupportsTools    *bool  `json:"supportsTools,omitempty"`
}

// GUIProviderDTO intentionally omits any raw API key value.
type GUIProviderDTO struct {
	ID                string              `json:"id"`
	Kind              string              `json:"kind"`
	Name              string              `json:"name,omitempty"`
	BaseURL           string              `json:"baseUrl"`
	APIKeyEnv         string              `json:"apiKeyEnv,omitempty"`
	HasAPIKey         bool                `json:"hasApiKey"`
	APIKeySource      string              `json:"apiKeySource,omitempty"`
	IsLocal           bool                `json:"isLocal,omitempty"`
	AllowInsecureHTTP bool                `json:"allowInsecureHttp,omitempty"`
	TimeoutSec        int                 `json:"timeoutSec,omitempty"`
	PromptCacheTTL    string              `json:"promptCacheTtl,omitempty"`
	Disabled          bool                `json:"disabled,omitempty"`
	HeaderCount       int                 `json:"headerCount,omitempty"`
	Models            []GUIModelConfigDTO `json:"models"`
}

type GUINativeWebDTO struct {
	Enabled           bool   `json:"enabled"`
	SearchProvider    string `json:"searchProvider,omitempty"`
	RequirePermission bool   `json:"requirePermission"`
	TimeoutSeconds    int    `json:"timeoutSeconds,omitempty"`
	MaxResults        int    `json:"maxResults,omitempty"`
}

type GUIHarnessStatusDTO struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Detected     bool     `json:"detected"`
	BinaryPath   string   `json:"binaryPath,omitempty"`
	ConfigDirHit bool     `json:"configDirHit,omitempty"`
	SupportsHook bool     `json:"supportsHook"`
	Hooked       bool     `json:"hooked"`
	NeedsRepair  bool     `json:"needsRepair,omitempty"`
	HookEvents   []string `json:"hookEvents"`
	HookIssues   []string `json:"hookIssues"`
	SettingsPath string   `json:"settingsPath,omitempty"`
	Scope        string   `json:"scope,omitempty"`
	Note         string   `json:"note,omitempty"`
}

type GUISettingsSnapshotRequest struct {
	Scope string `json:"scope,omitempty"` // "user" | "project"
}

type GUISettingsSnapshotResponse struct {
	ConfigPath               string                `json:"configPath"`
	ProjectRoot              string                `json:"projectRoot"`
	FolderTrusted            bool                  `json:"folderTrusted"`
	DefaultAgent             string                `json:"defaultAgent"`
	Shell                    string                `json:"shell"`
	TerminalScrollback       int                   `json:"terminalScrollback"`
	DesktopNotifications     string                `json:"desktopNotifications"`
	DefaultProvider          string                `json:"defaultProvider"`
	DefaultModel             string                `json:"defaultModel"`
	DefaultMode              string                `json:"defaultMode"`
	ReasoningEffort          string                `json:"reasoningEffort"`
	ThinkingDisplay          string                `json:"thinkingDisplay"`
	AutoVerify               string                `json:"autoVerify"`
	AutoCompact              bool                  `json:"autoCompact"`
	CompactionThreshold      float64               `json:"compactionThreshold"`
	EnableRepoMap            bool                  `json:"enableRepoMap"`
	SandboxCommands          bool                  `json:"sandboxCommands"`
	SensitiveFilePolicy      string                `json:"sensitiveFilePolicy"`
	RequireCommandPermission bool                  `json:"requireCommandPermission"`
	PermissionTimeoutSec     int                   `json:"permissionTimeoutSec"`
	Web                      GUINativeWebDTO       `json:"web"`
	Providers                []GUIProviderDTO      `json:"providers"`
	Harnesses                []GUIHarnessStatusDTO `json:"harnesses"`
}

type GUISettingsSaveRequest struct {
	DefaultAgent             *string  `json:"defaultAgent,omitempty"`
	Shell                    *string  `json:"shell,omitempty"`
	TerminalScrollback       *int     `json:"terminalScrollback,omitempty"`
	DesktopNotifications     *string  `json:"desktopNotifications,omitempty"`
	TrustCurrentFolder       *bool    `json:"trustCurrentFolder,omitempty"`
	DefaultMode              *string  `json:"defaultMode,omitempty"`
	ReasoningEffort          *string  `json:"reasoningEffort,omitempty"`
	ThinkingDisplay          *string  `json:"thinkingDisplay,omitempty"`
	AutoVerify               *string  `json:"autoVerify,omitempty"`
	AutoCompact              *bool    `json:"autoCompact,omitempty"`
	CompactionThreshold      *float64 `json:"compactionThreshold,omitempty"`
	EnableRepoMap            *bool    `json:"enableRepoMap,omitempty"`
	SandboxCommands          *bool    `json:"sandboxCommands,omitempty"`
	SensitiveFilePolicy      *string  `json:"sensitiveFilePolicy,omitempty"`
	RequireCommandPermission *bool    `json:"requireCommandPermission,omitempty"`
	PermissionTimeoutSec     *int     `json:"permissionTimeoutSec,omitempty"`
	WebEnabled               *bool    `json:"webEnabled,omitempty"`
	WebSearchProvider        *string  `json:"webSearchProvider,omitempty"`
	WebRequirePermission     *bool    `json:"webRequirePermission,omitempty"`
	WebTimeoutSeconds        *int     `json:"webTimeoutSeconds,omitempty"`
	WebMaxResults            *int     `json:"webMaxResults,omitempty"`
}

type GUIProviderActionRequest struct {
	Op                string `json:"op"` // "upsert_provider"|"delete_provider"|"set_api_key"|"set_default_model"|"upsert_model"|"delete_model"|"fetch_models"
	ProviderID        string `json:"providerId"`
	Kind              string `json:"kind,omitempty"`
	Name              string `json:"name,omitempty"`
	BaseURL           string `json:"baseUrl,omitempty"`
	APIKeyEnv         string `json:"apiKeyEnv,omitempty"`
	APIKey            string `json:"apiKey,omitempty"`
	ClearAPIKey       bool   `json:"clearApiKey,omitempty"`
	AllowInsecureHTTP bool   `json:"allowInsecureHttp,omitempty"`
	Disabled          bool   `json:"disabled,omitempty"`
	TimeoutSec        int    `json:"timeoutSec,omitempty"`
	PromptCacheTTL    string `json:"promptCacheTtl,omitempty"`
	ModelID           string `json:"modelId,omitempty"`
	ModelName         string `json:"modelName,omitempty"`
	ContextWindow     int    `json:"contextWindow,omitempty"`
	MaxOutputTokens   int    `json:"maxOutputTokens,omitempty"`
	ModelDisabled     bool   `json:"modelDisabled,omitempty"`
}

type GUIRemoteModelDTO struct {
	ID              string `json:"id"`
	DisplayName     string `json:"displayName,omitempty"`
	ContextWindow   int    `json:"contextWindow,omitempty"`
	MaxOutputTokens int    `json:"maxOutputTokens,omitempty"`
}

type GUIProviderActionResponse struct {
	OK           bool                         `json:"ok"`
	Message      string                       `json:"message,omitempty"`
	Settings     *GUISettingsSnapshotResponse `json:"settings,omitempty"`
	RemoteModels []GUIRemoteModelDTO          `json:"remoteModels"`
}

type GUIHookActionRequest struct {
	Op      string `json:"op"`              // "list"|"install"|"repair"|"uninstall"|"test"|"install_all"|"repair_all"
	Scope   string `json:"scope,omitempty"` // "user"|"project"
	AgentID string `json:"agentId,omitempty"`
}

type GUIHookTestResult struct {
	AgentID       string   `json:"agentId"`
	OK            bool     `json:"ok"`
	Installed     bool     `json:"installed"`
	NeedsRepair   bool     `json:"needsRepair"`
	Binary        string   `json:"binary,omitempty"`
	BinaryFound   bool     `json:"binaryFound"`
	SettingsPath  string   `json:"settingsPath,omitempty"`
	Events        []string `json:"events"`
	MissingEvents []string `json:"missingEvents"`
	Issues        []string `json:"issues"`
	Summary       string   `json:"summary"`
}

type GUIHookActionResponse struct {
	OK         bool                  `json:"ok"`
	Scope      string                `json:"scope"`
	Message    string                `json:"message,omitempty"`
	Harnesses  []GUIHarnessStatusDTO `json:"harnesses"`
	TestResult *GUIHookTestResult    `json:"testResult,omitempty"`
}

// --- Phase 4: Agent Sessions, Rewind, Slash, MCP, Skills, Native Hooks & Workflows ---

type GUIAvailableAgent struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	IsNative bool   `json:"isNative,omitempty"`
	Command  string `json:"command,omitempty"`
}

type GUISlashCommandDTO struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

type GUIAgentSessionsRequest struct {
	Target        string `json:"target,omitempty"`
	Query         string `json:"query,omitempty"`
	Limit         int    `json:"limit,omitempty"`
	AllWorkspaces bool   `json:"allWorkspaces,omitempty"`
}

type GUIAgentSessionDTO struct {
	SessionID    string  `json:"sessionId"`
	Title        string  `json:"title"`
	Model        string  `json:"model,omitempty"`
	Provider     string  `json:"provider,omitempty"`
	Mode         string  `json:"mode,omitempty"`
	TurnCount    int     `json:"turnCount,omitempty"`
	MessageCount int     `json:"messageCount,omitempty"`
	TotalCostUSD float64 `json:"totalCostUsd,omitempty"`
	Preview      string  `json:"preview,omitempty"`
	CreatedAtMs  int64   `json:"createdAtMs,omitempty"`
	UpdatedAtMs  int64   `json:"updatedAtMs,omitempty"`
	MatchCount   int     `json:"matchCount,omitempty"`
}

type GUIAgentSessionsResponse struct {
	Sessions []GUIAgentSessionDTO `json:"sessions"`
}

type GUIAgentRewindsRequest struct {
	Target string `json:"target,omitempty"`
}

type GUIRewindPointDTO struct {
	CheckpointID string   `json:"checkpointId"`
	BeforeNodeID string   `json:"beforeNodeId"`
	Prompt       string   `json:"prompt"`
	CreatedAtMs  int64    `json:"createdAtMs,omitempty"`
	FilesCount   int      `json:"filesCount"`
	Files        []string `json:"files"`
}

type GUIAgentRewindsResponse struct {
	Points []GUIRewindPointDTO `json:"points"`
}

type GUIAgentRewindRequest struct {
	Target       string `json:"target,omitempty"`
	CheckpointID string `json:"checkpointId,omitempty"`
	BeforeNodeID string `json:"beforeNodeId,omitempty"`
	RestoreFiles bool   `json:"restoreFiles,omitempty"`
}

type GUIAgentRewindResponse struct {
	OK      bool   `json:"ok"`
	Message string `json:"message,omitempty"`
}

// GUIMCPServerDTO intentionally omits raw env/header values to prevent secret leakage.
type GUIMCPServerDTO struct {
	ID            string   `json:"id"`
	Source        string   `json:"source,omitempty"`
	Transport     string   `json:"transport"`
	Command       string   `json:"command,omitempty"`
	Args          []string `json:"args"`
	URL           string   `json:"url,omitempty"`
	TimeoutSec    int      `json:"timeoutSec,omitempty"`
	Disabled      bool     `json:"disabled,omitempty"`
	State         string   `json:"state"`
	ServerName    string   `json:"serverName,omitempty"`
	ServerVersion string   `json:"serverVersion,omitempty"`
	ToolCount     int      `json:"toolCount,omitempty"`
	ResourceCount int      `json:"resourceCount,omitempty"`
	PromptCount   int      `json:"promptCount,omitempty"`
	LastError     string   `json:"lastError,omitempty"`
	EnvKeys       []string `json:"envKeys"`
	HeaderKeys    []string `json:"headerKeys"`
}

type GUIMCPActionRequest struct {
	Op         string            `json:"op"` // "list"|"reconnect"|"upsert"|"delete"|"toggle"
	Target     string            `json:"target,omitempty"`
	ServerID   string            `json:"serverId,omitempty"`
	Transport  string            `json:"transport,omitempty"`
	Command    string            `json:"command,omitempty"`
	Args       []string          `json:"args,omitempty"`
	URL        string            `json:"url,omitempty"`
	Env        map[string]string `json:"env,omitempty"`
	Headers    map[string]string `json:"headers,omitempty"`
	TimeoutSec int               `json:"timeoutSec,omitempty"`
	Disabled   bool              `json:"disabled,omitempty"`
}

type GUIMCPActionResponse struct {
	OK      bool              `json:"ok"`
	Message string            `json:"message,omitempty"`
	Servers []GUIMCPServerDTO `json:"servers"`
}

type GUISkillDTO struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Description   string `json:"description,omitempty"`
	Scope         string `json:"scope"`
	ScopeTag      string `json:"scopeTag"`
	SourceLabel   string `json:"sourceLabel,omitempty"`
	FilePath      string `json:"filePath,omitempty"`
	Disabled      bool   `json:"disabled,omitempty"`
	UserInvocable bool   `json:"userInvocable,omitempty"`
}

type GUISkillsActionRequest struct {
	Op       string `json:"op"` // "list"|"toggle"
	SkillID  string `json:"skillId,omitempty"`
	Disabled bool   `json:"disabled,omitempty"`
}

type GUISkillsActionResponse struct {
	OK      bool          `json:"ok"`
	Message string        `json:"message,omitempty"`
	Skills  []GUISkillDTO `json:"skills"`
}

type GUINativeHookDTO struct {
	Index      int      `json:"index"`
	Event      string   `json:"event"`
	MatchTool  string   `json:"matchTool,omitempty"`
	Command    string   `json:"command"`
	Args       []string `json:"args"`
	TimeoutSec int      `json:"timeoutSec,omitempty"`
	Disabled   bool     `json:"disabled,omitempty"`
}

type GUINativeHooksActionRequest struct {
	Op         string   `json:"op"` // "list"|"upsert"|"delete"|"toggle"
	Index      int      `json:"index"`
	Event      string   `json:"event,omitempty"`
	MatchTool  string   `json:"matchTool,omitempty"`
	Command    string   `json:"command,omitempty"`
	Args       []string `json:"args,omitempty"`
	TimeoutSec int      `json:"timeoutSec,omitempty"`
	Disabled   bool     `json:"disabled,omitempty"`
}

type GUINativeHooksActionResponse struct {
	OK      bool               `json:"ok"`
	Message string             `json:"message,omitempty"`
	Hooks   []GUINativeHookDTO `json:"hooks"`
}

type GUIWorkflowScheduleDTO struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	EverySec    int64  `json:"everySec"`
	NextMs      int64  `json:"nextMs"`
	TaskCount   int    `json:"taskCount"`
	MaxParallel int    `json:"maxParallel"`
}

type GUIWorkflowActionRequest struct {
	Op           string `json:"op"` // "run"|"schedule"|"list"|"unschedule"
	YAML         string `json:"yaml,omitempty"`
	EveryMinutes int    `json:"everyMinutes,omitempty"`
	ScheduleID   string `json:"scheduleId,omitempty"`
}

type GUIWorkflowActionResponse struct {
	OK        bool                     `json:"ok"`
	Message   string                   `json:"message,omitempty"`
	RunID     string                   `json:"runId,omitempty"`
	Schedules []GUIWorkflowScheduleDTO `json:"schedules"`
}
