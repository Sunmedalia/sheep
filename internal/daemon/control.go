package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	"dodo/internal/inbox"
)

const (
	ActionMuxList            = "mux.list"
	ActionMuxCapture         = "mux.capture"
	ActionMuxSend            = "mux.send"
	ActionMuxWait            = "mux.wait"
	ActionMuxExec            = "mux.exec"
	ActionMuxSplit           = "mux.split"
	ActionMuxNewWorkspace    = "mux.new_workspace"
	ActionMuxFocus           = "mux.focus"
	ActionMuxZoom            = "mux.zoom"
	ActionMuxResize          = "mux.resize"
	ActionMuxLayout          = "mux.layout"
	ActionMuxKillPane        = "mux.kill_pane"
	ActionMuxKillWorkspace   = "mux.kill_workspace"
	ActionMuxHide            = "mux.hide"
	ActionMuxShow            = "mux.show"
	ActionMuxToggle          = "mux.toggle"
	ActionMuxNewTab          = "mux.new_tab"
	ActionMuxListTabs        = "mux.list_tabs"
	ActionMuxSwitchTab       = "mux.switch_tab"
	ActionMuxRenameTab       = "mux.rename_tab"
	ActionMuxKillTab         = "mux.kill_tab"
	ActionMuxRenameWorkspace = "mux.rename_workspace"
	ActionMuxRenamePane      = "mux.rename_pane"
	ActionMuxRespawnPane     = "mux.respawn_pane"
	ActionMuxSwapPane        = "mux.swap_pane"
	ActionMuxPermissions     = "mux.permissions"
	ActionMuxApprove         = "mux.approve"
	ActionMuxAgent           = "mux.agent"
	ActionMuxOpen            = "mux.open"
	ActionMuxDumpLayout      = "mux.dump_layout"
	ActionMuxApplyLayout     = "mux.apply_layout"
	ActionMuxBatch           = "mux.batch"
	ActionMuxHook            = "mux.hook"
	ActionMuxInbox           = "mux.inbox"
	ActionMuxGroup           = "mux.group"
	ActionMuxSaveSession     = "mux.save_session"
	ActionMuxRestoreSession  = "mux.restore_session"
	ActionMuxBalanceLayout   = "mux.balance_layout"
	ActionMuxBreakPane       = "mux.break_pane"
	ActionMuxJoinPane        = "mux.join_pane"
	ActionMuxSyncInput       = "mux.sync_input"
	ActionMuxPopup           = "mux.popup"
	ActionMuxScripts         = "mux.scripts"
	ActionMuxRunScript       = "mux.run_script"
	ActionMuxPrompt          = "mux.prompt"
	ActionMuxPorts           = "mux.ports"
	ActionMuxPS              = "mux.ps"
	ActionGUISnapshot        = "gui.snapshot"
	ActionGUIAgentSnapshot   = "gui.agent.snapshot"
	ActionGUIAgentSend       = "gui.agent.send"
	ActionGUILayoutSetRatio  = "gui.layout.set_ratio"
	ActionGUILayoutDock      = "gui.layout.dock"
	ActionGUIPTYInput        = "gui.pty_input"
	ActionGUIPTYResize       = "gui.pty_resize"
	ActionGUIPTYTab          = "gui.pty_tab"
	ActionGUIThemes          = "gui.themes"
	ActionGUISetTheme        = "gui.set_theme"
	ActionGUISwitchWorkspace = "gui.switch_workspace"
	ActionGUIDiffSnapshot    = "gui.diff.snapshot"
	ActionGUIDiffAction      = "gui.diff.action"
	ActionGUIGit             = "gui.git"
	ActionGUIFilesTree        = "gui.files.tree"
	ActionGUIFilesRead        = "gui.files.read"
	ActionGUIFilesSearch      = "gui.files.search"
	ActionGUIGroupSetPane     = "gui.group.set_pane"
	ActionGUISettingsSnapshot  = "gui.settings.snapshot"
	ActionGUISettingsSave      = "gui.settings.save"
	ActionGUIProviderAction    = "gui.provider.action"
	ActionGUIHookAction        = "gui.hook.action"
	ActionGUIAgentSessions     = "gui.agent.sessions"
	ActionGUIAgentRewinds      = "gui.agent.rewinds"
	ActionGUIAgentRewind       = "gui.agent.rewind"
	ActionGUIMCPAction         = "gui.mcp.action"
	ActionGUISkillsAction      = "gui.skills.action"
	ActionGUINativeHooksAction = "gui.native_hooks.action"
	ActionGUIWorkflowAction    = "gui.workflow.action"
)

// ControlError is returned by Control handlers and clients to carry a machine
// readable error code (e.g., CodeControlTimeout, CodeControlNotFound).
type ControlError struct {
	Code    string
	Message string
	Payload json.RawMessage
}

func (e *ControlError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return e.Message
	}
	return e.Code
}

// --- Shared Mux Control DTOs ---

type MuxAgentBadge struct {
	Completed bool   `json:"completed,omitempty"`
	ID        string `json:"id"`
	Name      string `json:"name"`
	Running   bool   `json:"running,omitempty"`
}

type MuxCursorInfo struct {
	X       int  `json:"x"`
	Y       int  `json:"y"`
	Visible bool `json:"visible"`
}

type MuxPaneInfo struct {
	Ref                string         `json:"ref,omitempty"`          // canonical scoped stable handle, e.g. "w1:t1:p2"
	UID                string         `json:"uid,omitempty"`          // opaque persistent pane UID, e.g. "pn_9f2a8c1b"
	WorkspaceRef       string         `json:"workspaceRef,omitempty"` // canonical workspace handle, e.g. "w1"
	TabRef             string         `json:"tabRef,omitempty"`       // canonical tab handle, e.g. "w1:t1"
	PaneID             int            `json:"paneId"`
	WorkspaceID        int            `json:"workspaceId"`
	WorkspaceTitle     string         `json:"workspaceTitle"`
	TabID              int            `json:"tabId,omitempty"`
	TabIndex           int            `json:"tabIndex,omitempty"`
	TabTitle           string         `json:"tabTitle,omitempty"`
	Kind               string         `json:"kind"` // "agent" | "terminal" | "files" | "diff" | "config" | "inbox" | "group"
	GroupID            string         `json:"groupId,omitempty"`
	Title              string         `json:"title"`
	Focused            bool           `json:"focused"`
	Zoomed             bool           `json:"zoomed,omitempty"`
	Collapsed          bool           `json:"collapsed,omitempty"`
	Width              int            `json:"width"`
	Height             int            `json:"height"`
	CWD                string         `json:"cwd,omitempty"`
	Branch             string         `json:"branch,omitempty"`
	Worktree           bool           `json:"worktree,omitempty"`
	Foreground         string         `json:"foreground,omitempty"`
	DetectedAgent      *MuxAgentBadge `json:"detectedAgent,omitempty"`
	Idle               *bool          `json:"idle,omitempty"`
	AltScreen          bool           `json:"altScreen,omitempty"`
	Exited             bool           `json:"exited,omitempty"`
	ExitCode           int            `json:"exitCode,omitempty"`
	FeedSeq            uint64         `json:"feedSeq,omitempty"`
	ShellState         string         `json:"shellState,omitempty"`
	LastExitCode       *int           `json:"lastExitCode,omitempty"`
	AgentID            string         `json:"agentId,omitempty"`
	AgentState         string         `json:"agentState,omitempty"`
	AgentTurnActive    bool           `json:"agentTurnActive,omitempty"`
	PendingPermissions int            `json:"pendingPermissions,omitempty"`
	ExternalAgent      string         `json:"externalAgent,omitempty"`
	ExternalAgentState string         `json:"externalAgentState,omitempty"`
	ExternalAgentMsg   string         `json:"externalAgentMessage,omitempty"`
	// ExternalAgentStale is true when the cached hook state is contradicted by
	// the live terminal (shell prompt, exited, or another foreground program);
	// the unified State then ignores ExternalAgentState, matching `mux wait`.
	ExternalAgentStale bool   `json:"externalAgentStale,omitempty"`
	State              string `json:"state,omitempty"` // unified pane state: "idle" | "busy" | "running" | "completed" | "blocked" | "error" | "exited"
	Blocked            bool   `json:"blocked,omitempty"`
	BlockSource        string `json:"blockSource,omitempty"` // "native" | "hook" | "screen"
	BlockKind          string `json:"blockKind,omitempty"`   // "permission" | "confirm" | "question" | "input"
	BlockSummary       string `json:"blockSummary,omitempty"`
}

type MuxTabInfo struct {
	Ref           string `json:"ref,omitempty"`           // canonical scoped tab handle, e.g. "w1:t2"
	UID           string `json:"uid,omitempty"`           // opaque persistent tab UID, e.g. "tb_3d7e10a4"
	WorkspaceRef  string `json:"workspaceRef,omitempty"`  // canonical workspace handle, e.g. "w1"
	ActivePaneRef string `json:"activePaneRef,omitempty"` // canonical active pane handle, e.g. "w1:t2:p5"
	ID            int    `json:"id"`
	WorkspaceID   int    `json:"workspaceId"`
	Index         int    `json:"index"`
	Title         string `json:"title"`
	Active        bool   `json:"active"`
	ActivePaneID  int    `json:"activePaneId"`
	ZoomedPaneID  int    `json:"zoomedPaneId,omitempty"`
	PaneCount     int    `json:"paneCount"`
	HiddenCount   int    `json:"hiddenCount,omitempty"`
}

type MuxWorkspaceInfo struct {
	Ref          string        `json:"ref,omitempty"` // canonical workspace handle, e.g. "w1"
	UID          string        `json:"uid,omitempty"` // opaque persistent workspace UID, e.g. "ws_a1b2c3d4"
	ID           int           `json:"id"`
	Title        string        `json:"title"`
	Active       bool          `json:"active"`
	Worktree     bool          `json:"worktree,omitempty"`
	WorkRoot     string        `json:"workRoot,omitempty"`
	Branch       string        `json:"branch,omitempty"`
	SetupState   string        `json:"setupState,omitempty"`   // "" | "running" | "ok" | "failed" | "skipped_untrusted"
	SetupMessage string        `json:"setupMessage,omitempty"` // human summary of last copy/setup outcome
	CopiedFiles  []string      `json:"copiedFiles,omitempty"`  // relative paths copied into the worktree
	ActiveTabID  int           `json:"activeTabId,omitempty"`
	ActivePaneID int           `json:"activePaneId"`
	ZoomedPaneID int           `json:"zoomedPaneId,omitempty"`
	Tabs         []MuxTabInfo  `json:"tabs,omitempty"`
	Panes        []MuxPaneInfo `json:"panes"`
}

type MuxListRequest struct {
	Workspace string `json:"workspace,omitempty"`
	Kind      string `json:"kind,omitempty"`
}

type MuxListResponse struct {
	DaemonID       string             `json:"daemonId,omitempty"`
	Root           string             `json:"root"`
	ActiveWSID     int                `json:"activeWorkspaceId"`
	ActivePaneID   int                `json:"activePaneId"`
	EventSeq       uint64             `json:"eventSeq,omitempty"`
	Workspaces     []MuxWorkspaceInfo `json:"workspaces"`
	TotalPanes     int                `json:"totalPanes"`
	TotalTerminals int                `json:"totalTerminals"`
	TotalAgents    int                `json:"totalAgents"`
}

type MuxCaptureRequest struct {
	Target          string `json:"target,omitempty"`
	ScrollbackLines int    `json:"scrollbackLines,omitempty"`
	LastLines       int    `json:"lastLines,omitempty"`
	ANSI            bool   `json:"ansi,omitempty"`
	Raw             bool   `json:"raw,omitempty"`
	JoinWrapped     bool   `json:"joinWrapped,omitempty"`
	LastCommand     bool   `json:"lastCommand,omitempty"`
	Full            bool   `json:"full,omitempty"`
	SinceHash       string `json:"sinceHash,omitempty"`
	SinceSeq        uint64 `json:"sinceSeq,omitempty"`
}

type MuxPermissionOption struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	Name string `json:"name,omitempty"`
}

type MuxPermissionInfo struct {
	ID          string                `json:"id"`
	WorkspaceID int                   `json:"workspaceId"`
	PaneID      int                   `json:"paneId"`
	AgentName   string                `json:"agentName,omitempty"`
	ToolName    string                `json:"toolName,omitempty"`
	Title       string                `json:"title"`
	Detail      string                `json:"detail,omitempty"`
	Risk        string                `json:"risk,omitempty"`
	CanAlways   bool                  `json:"canAlways,omitempty"`
	Options     []MuxPermissionOption `json:"options,omitempty"`
}

type MuxAgentToolCallInfo struct {
	ID         string `json:"id,omitempty"`
	Name       string `json:"name,omitempty"`
	Title      string `json:"title,omitempty"`
	Status     string `json:"status,omitempty"`
	DurationMs int64  `json:"durationMs,omitempty"`
}

type MuxAgentCapture struct {
	AgentID           string                 `json:"agentId,omitempty"`
	AgentName         string                 `json:"agentName,omitempty"`
	ProviderID        string                 `json:"providerId,omitempty"`
	Model             string                 `json:"model,omitempty"`
	Mode              string                 `json:"mode,omitempty"`
	State             string                 `json:"state,omitempty"`
	TurnActive        bool                   `json:"turnActive"`
	LastAssistantText string                 `json:"lastAssistantText,omitempty"`
	ToolCalls         []MuxAgentToolCallInfo `json:"toolCalls,omitempty"`
	Permissions       []MuxPermissionInfo    `json:"permissions,omitempty"`
	InputTokens       int                    `json:"inputTokens,omitempty"`
	OutputTokens      int                    `json:"outputTokens,omitempty"`
	CostUSD           float64                `json:"costUsd,omitempty"`
	Verification      string                 `json:"verification,omitempty"`
	LastError         string                 `json:"lastError,omitempty"`
	Queued            []string               `json:"queued,omitempty"`
}

type MuxCaptureResponse struct {
	DaemonID               string           `json:"daemonId,omitempty"`
	WorkspaceRef           string           `json:"workspaceRef,omitempty"`
	TabRef                 string           `json:"tabRef,omitempty"`
	PaneRef                string           `json:"paneRef,omitempty"`
	PaneUID                string           `json:"paneUid,omitempty"`
	WorkspaceID            int              `json:"workspaceId"`
	WorkspaceTitle         string           `json:"workspaceTitle"`
	TabID                  int              `json:"tabId,omitempty"`
	PaneID                 int              `json:"paneId"`
	Kind                   string           `json:"kind"`
	Focused                bool             `json:"focused"`
	Width                  int              `json:"width"`
	Height                 int              `json:"height"`
	Cursor                 *MuxCursorInfo   `json:"cursor,omitempty"`
	AltScreen              bool             `json:"altScreen,omitempty"`
	BracketedPaste         bool             `json:"bracketedPaste,omitempty"`
	CWD                    string           `json:"cwd,omitempty"`
	Title                  string           `json:"title,omitempty"`
	Foreground             string           `json:"foreground,omitempty"`
	DetectedAgent          *MuxAgentBadge   `json:"detectedAgent,omitempty"`
	Idle                   *bool            `json:"idle,omitempty"`
	Exited                 bool             `json:"exited,omitempty"`
	ExitCode               int              `json:"exitCode,omitempty"`
	ScrollbackLen          int              `json:"scrollbackLen,omitempty"`
	FeedSeq                uint64           `json:"feedSeq,omitempty"`
	ShellState             string           `json:"shellState,omitempty"`
	CmdSeq                 uint64           `json:"cmdSeq,omitempty"`
	LastExitCode           *int             `json:"lastExitCode,omitempty"`
	AgentID                string           `json:"agentId,omitempty"`
	AgentState             string           `json:"agentState,omitempty"`
	AgentTurnActive        bool             `json:"agentTurnActive,omitempty"`
	PendingPermissions     int              `json:"pendingPermissions,omitempty"`
	Blocked                bool             `json:"blocked,omitempty"`
	BlockSource            string           `json:"blockSource,omitempty"`
	BlockKind              string           `json:"blockKind,omitempty"`
	BlockSummary           string           `json:"blockSummary,omitempty"`
	ExternalAgent          string           `json:"externalAgent,omitempty"`
	ExternalAgentState     string           `json:"externalAgentState,omitempty"`
	ExternalAgentUpdatedMs int64            `json:"externalAgentUpdatedMs,omitempty"`
	State                  string           `json:"state,omitempty"`
	Agent                  *MuxAgentCapture `json:"agent,omitempty"`
	Hash                   string           `json:"hash"`
	Changed                bool             `json:"changed"`
	Text                   string           `json:"text"`
	Lines                  []string         `json:"lines"`
}

type MuxBlockInfo struct {
	Source       string `json:"source"`         // "native" | "hook" | "screen"
	Kind         string `json:"kind,omitempty"` // "permission" | "confirm" | "question" | "input"
	Summary      string `json:"summary,omitempty"`
	PermissionID string `json:"permissionId,omitempty"`
}

type MuxStallInfo struct {
	SilentMs    int64  `json:"silentMs"`
	LastFeedSeq uint64 `json:"lastFeedSeq,omitempty"`
	Foreground  string `json:"foreground,omitempty"`
}

type MuxWaitRequest struct {
	Target               string `json:"target,omitempty"`
	Match                string `json:"match,omitempty"`
	Idle                 bool   `json:"idle,omitempty"`
	Permission           bool   `json:"permission,omitempty"`
	Blocked              bool   `json:"blocked,omitempty"`
	StallMs              int    `json:"stallMs,omitempty"`
	Error                bool   `json:"error,omitempty"`
	StableMs             int    `json:"stableMs,omitempty"`
	Exit                 bool   `json:"exit,omitempty"`
	ExternalState        string `json:"externalState,omitempty"`      // comma/pipe-separated: idle|completed|turn-end|ready|running|permission|error
	ExternalAgentReady   bool   `json:"externalAgentReady,omitempty"` // wait for hooked external agent in idle/completed state
	PreExternalUpdatedMs int64  `json:"preExternalUpdatedMs,omitempty"`
	IntervalMs           int    `json:"intervalMs,omitempty"`
	TimeoutMs            int    `json:"timeoutMs,omitempty"`
	Capture              bool   `json:"capture,omitempty"`
	ScrollbackLines      int    `json:"scrollbackLines,omitempty"`
	LastLines            int    `json:"lastLines,omitempty"`
	JoinWrapped          bool   `json:"joinWrapped,omitempty"`
	LastCommand          bool   `json:"lastCommand,omitempty"`
	AfterSend            bool   `json:"afterSend,omitempty"`
	WaitForCommand       bool   `json:"waitForCommand,omitempty"`
	PreFeedSeq           uint64 `json:"preFeedSeq,omitempty"`
	PreCmdSeq            uint64 `json:"preCmdSeq,omitempty"`
	PreEventSeq          uint64 `json:"preEventSeq,omitempty"`
	HasPreEventSeq       bool   `json:"hasPreEventSeq,omitempty"`
}

type MuxWaitResponse struct {
	PaneRef            string              `json:"paneRef,omitempty"`
	PaneUID            string              `json:"paneUid,omitempty"`
	WorkspaceRef       string              `json:"workspaceRef,omitempty"`
	PaneID             int                 `json:"paneId"`
	WorkspaceID        int                 `json:"workspaceId"`
	Matched            bool                `json:"matched"`
	State              string              `json:"state,omitempty"` // "completed" | "idle" | "running" | "blocked" | "stalled" | "error" | "exited" | "matched" | "timeout"
	Reason             string              `json:"reason"`          // "match" | "idle" | "stable" | "exit" | "permission" | "blocked" | "stalled" | "error" | "external_state" | "external_agent_ready" | "timeout"
	ExternalAgent      string              `json:"externalAgent,omitempty"`
	ExternalAgentState string              `json:"externalAgentState,omitempty"`
	MatchedLine        string              `json:"matchedLine,omitempty"`
	ErrorMessage       string              `json:"errorMessage,omitempty"`
	BlockInfo          *MuxBlockInfo       `json:"blockInfo,omitempty"`
	StallInfo          *MuxStallInfo       `json:"stallInfo,omitempty"`
	ElapsedMs          int64               `json:"elapsedMs"`
	Capture            *MuxCaptureResponse `json:"capture,omitempty"`
}

type MuxPromptRequest struct {
	Target          string `json:"target,omitempty"`
	Prompt          string `json:"prompt"`
	Wait            bool   `json:"wait,omitempty"`
	TimeoutMs       int    `json:"timeoutMs,omitempty"`
	StallMs         int    `json:"stallMs,omitempty"`
	Capture         bool   `json:"capture,omitempty"`
	ScrollbackLines int    `json:"scrollbackLines,omitempty"`
	LastLines       int    `json:"lastLines,omitempty"`
	JoinWrapped     bool   `json:"joinWrapped,omitempty"`
}

type MuxPromptResponse struct {
	OK           bool                `json:"ok"`
	WorkspaceRef string              `json:"workspaceRef,omitempty"`
	PaneRef      string              `json:"paneRef,omitempty"`
	PaneUID      string              `json:"paneUid,omitempty"`
	WorkspaceID  int                 `json:"workspaceId"`
	PaneID       int                 `json:"paneId"`
	Kind         string              `json:"kind"`            // "agent" | "terminal"
	State        string              `json:"state,omitempty"` // "sent" | "completed" | "blocked" | "stalled" | "error" | "exited" | "timeout"
	ElapsedMs    int64               `json:"elapsedMs,omitempty"`
	BlockInfo    *MuxBlockInfo       `json:"blockInfo,omitempty"`
	StallInfo    *MuxStallInfo       `json:"stallInfo,omitempty"`
	ErrorMessage string              `json:"errorMessage,omitempty"`
	Reply        string              `json:"reply,omitempty"`
	Wait         *MuxWaitResponse    `json:"wait,omitempty"`
	Capture      *MuxCaptureResponse `json:"capture,omitempty"`
}

type MuxSendRequest struct {
	Target            string   `json:"target,omitempty"`
	Args              []string `json:"args,omitempty"`
	Literal           bool     `json:"literal,omitempty"`
	Paste             bool     `json:"paste,omitempty"`
	Enter             bool     `json:"enter,omitempty"`
	DelayMs           int      `json:"delayMs,omitempty"`
	WaitMatch         string   `json:"waitMatch,omitempty"`
	WaitIdle          bool     `json:"waitIdle,omitempty"`
	WaitPermission    bool     `json:"waitPermission,omitempty"`
	WaitExternalState string   `json:"waitExternalState,omitempty"`
	StableMs          int      `json:"stableMs,omitempty"`
	WaitExit          bool     `json:"waitExit,omitempty"`
	TimeoutMs         int      `json:"timeoutMs,omitempty"`
	Capture           bool     `json:"capture,omitempty"`
	ScrollbackLines   int      `json:"scrollbackLines,omitempty"`
	LastLines         int      `json:"lastLines,omitempty"`
	JoinWrapped       bool     `json:"joinWrapped,omitempty"`
	LastCommand       bool     `json:"lastCommand,omitempty"`
}

type MuxSendResponse struct {
	PaneRef      string              `json:"paneRef,omitempty"`
	PaneUID      string              `json:"paneUid,omitempty"`
	WorkspaceRef string              `json:"workspaceRef,omitempty"`
	PaneID       int                 `json:"paneId"`
	WorkspaceID  int                 `json:"workspaceId"`
	Kind         string              `json:"kind"`
	SentActions  int                 `json:"sentActions"`
	EventSeq     uint64              `json:"eventSeq,omitempty"`
	Wait         *MuxWaitResponse    `json:"wait,omitempty"`
	Capture      *MuxCaptureResponse `json:"capture,omitempty"`
}

type MuxExecRequest struct {
	Target    string `json:"target,omitempty"`
	Command   string `json:"command"`
	TimeoutMs int    `json:"timeoutMs,omitempty"`
	Create    bool   `json:"create,omitempty"`
	InPane    bool   `json:"inPane,omitempty"`
}

type MuxExecResponse struct {
	PaneRef      string `json:"paneRef,omitempty"`
	WorkspaceRef string `json:"workspaceRef,omitempty"`
	PaneID       int    `json:"paneId"`
	WorkspaceID  int    `json:"workspaceId"`
	ExitCode     int    `json:"exitCode"`
	Output       string `json:"output"`
	ElapsedMs    int64  `json:"elapsedMs"`
	InPane       bool   `json:"inPane,omitempty"`
}

type MuxSplitRequest struct {
	Agent  string  `json:"agent,omitempty"`
	Target string  `json:"target,omitempty"`
	Axis   string  `json:"axis,omitempty"` // "horizontal" | "vertical"
	Kind   string  `json:"kind,omitempty"` // "terminal" | "agent" | "files" | "diff"
	Dir    string  `json:"dir,omitempty"`
	Cmd    string  `json:"cmd,omitempty"`
	Title  string  `json:"title,omitempty"`
	Ratio  float64 `json:"ratio,omitempty"`
	Before bool    `json:"before,omitempty"`
	Focus  *bool   `json:"focus,omitempty"`
}

type MuxSplitResponse struct {
	Pane MuxPaneInfo `json:"pane"`
}

type MuxNewWorkspaceRequest struct {
	Title     string `json:"title,omitempty"`
	Worktree  string `json:"worktree,omitempty"`
	AgentID   string `json:"agentId,omitempty"`
	Kind      string `json:"kind,omitempty"` // optional initial pane kind
	NoSetup   bool   `json:"noSetup,omitempty"`
	WaitSetup bool   `json:"waitSetup,omitempty"`
}

type MuxNewWorkspaceResponse struct {
	Workspace MuxWorkspaceInfo `json:"workspace"`
}

type MuxTargetRequest struct {
	Target         string `json:"target,omitempty"`
	Force          bool   `json:"force,omitempty"`
	RemoveWorktree bool   `json:"removeWorktree,omitempty"`
	NoTeardown     bool   `json:"noTeardown,omitempty"`
}

type MuxZoomRequest struct {
	Target string `json:"target,omitempty"`
	Mode   string `json:"mode,omitempty"` // "toggle" | "on" | "off"
}

type MuxZoomResponse struct {
	WorkspaceID  int  `json:"workspaceId"`
	PaneID       int  `json:"paneId"`
	Zoomed       bool `json:"zoomed"`
	ZoomedPaneID int  `json:"zoomedPaneId,omitempty"`
}

type MuxResizeRequest struct {
	Target string  `json:"target,omitempty"`
	Dir    string  `json:"dir"` // "left" | "right" | "up" | "down"
	Step   float64 `json:"step,omitempty"`
}

type MuxLayoutRequest struct {
	Workspace string `json:"workspace,omitempty"`
	Tab       string `json:"tab,omitempty"`
	Preset    string `json:"preset"` // "main-left" | "columns" | "rows" | "grid"
}

type MuxToggleRequest struct {
	Workspace string `json:"workspace,omitempty"`
	Kind      string `json:"kind"`
}

type MuxNewTabRequest struct {
	Agent     string `json:"agent,omitempty"`
	Workspace string `json:"workspace,omitempty"`
	Kind      string `json:"kind,omitempty"`
	Title     string `json:"title,omitempty"`
	Focus     *bool  `json:"focus,omitempty"`
}

type MuxNewTabResponse struct {
	Tab  MuxTabInfo  `json:"tab"`
	Pane MuxPaneInfo `json:"pane"`
}

type MuxListTabsRequest struct {
	Workspace string `json:"workspace,omitempty"`
}

type MuxListTabsResponse struct {
	WorkspaceID int          `json:"workspaceId"`
	Tabs        []MuxTabInfo `json:"tabs"`
}

type MuxSwitchTabRequest struct {
	Workspace string `json:"workspace,omitempty"`
	Tab       string `json:"tab"` // canonical tab ref (t<N>, w<N>:t<N>), UID (tb_<hex>), title, "next", or "prev"
}

type MuxRenameRequest struct {
	Target    string `json:"target,omitempty"`
	Workspace string `json:"workspace,omitempty"`
	Tab       string `json:"tab,omitempty"`
	Title     string `json:"title"`
}

type MuxKillTabRequest struct {
	Workspace string `json:"workspace,omitempty"`
	Tab       string `json:"tab,omitempty"`
	Force     bool   `json:"force,omitempty"`
}

type MuxSwapPaneRequest struct {
	Source string `json:"source,omitempty"`
	Target string `json:"target"`
}

type MuxPermissionsRequest struct {
	Target string `json:"target,omitempty"`
}

type MuxPermissionsResponse struct {
	Permissions []MuxPermissionInfo `json:"permissions"`
}

type MuxApproveRequest struct {
	Target       string `json:"target,omitempty"`
	PermissionID string `json:"permissionId,omitempty"`
	Decision     string `json:"decision"` // "allow_once" | "allow_always" | "reject" | "cancel"
}

type MuxApproveResponse struct {
	OK           bool   `json:"ok"`
	WorkspaceID  int    `json:"workspaceId"`
	PaneID       int    `json:"paneId"`
	PermissionID string `json:"permissionId"`
	Decision     string `json:"decision"`
}

type MuxAgentRequest struct {
	Target     string `json:"target,omitempty"`
	Op         string `json:"op"` // "cancel" | "mode" | "model" | "switch" | "queue" | "clear" | "compact" | "rewind"
	Value      string `json:"value,omitempty"`
	ProviderID string `json:"providerId,omitempty"`
	FollowUp   bool   `json:"followUp,omitempty"`
}

type MuxAgentResponse struct {
	OK          bool   `json:"ok"`
	WorkspaceID int    `json:"workspaceId"`
	PaneID      int    `json:"paneId"`
	Op          string `json:"op"`
	Message     string `json:"message,omitempty"`
	Mode        string `json:"mode,omitempty"`
	Model       string `json:"model,omitempty"`
	AgentID     string `json:"agentId,omitempty"`
}

type MuxOpenRequest struct {
	Target string `json:"target,omitempty"`
	Path   string `json:"path"`
	Line   int    `json:"line,omitempty"`
}

type MuxOpenResponse struct {
	OK          bool   `json:"ok"`
	WorkspaceID int    `json:"workspaceId"`
	PaneID      int    `json:"paneId"`
	Path        string `json:"path"`
	Line        int    `json:"line,omitempty"`
}

// --- Declarative Layout Spec & Session Resurrection Snapshot ---

type MuxTerminalTabSpec struct {
	Title       string `json:"title,omitempty"`
	CustomTitle bool   `json:"customTitle,omitempty"`
	Dir         string `json:"dir,omitempty"`
	Active      bool   `json:"active,omitempty"`
}

type MuxLayoutNodeSpec struct {
	NodeID int                `json:"nodeId,omitempty"`
	PaneID int                `json:"paneId,omitempty"` // preserved stable numeric ID for session resurrection
	UID    string             `json:"uid,omitempty"`    // preserved opaque pane UID
	Axis   string             `json:"axis,omitempty"`   // "horizontal" | "vertical"
	Ratio  float64            `json:"ratio,omitempty"`
	Left   *MuxLayoutNodeSpec `json:"left,omitempty"`
	Right  *MuxLayoutNodeSpec `json:"right,omitempty"`
	// Leaf fields:
	Kind           string               `json:"kind,omitempty"` // "agent" | "terminal" | "files" | "diff" | "config" | "inbox" | "group"
	GroupID        string               `json:"groupId,omitempty"`
	Title          string               `json:"title,omitempty"`
	Dir            string               `json:"dir,omitempty"`
	TerminalCWD    string               `json:"terminalCWD,omitempty"`
	Terms          []MuxTerminalTabSpec `json:"terms,omitempty"`
	Cmd            string               `json:"cmd,omitempty"`
	AgentID        string               `json:"agentId,omitempty"`
	AgentSessionID string               `json:"agentSessionId,omitempty"`
	ProviderID     string               `json:"providerId,omitempty"`
	Model          string               `json:"model,omitempty"`
	Mode           string               `json:"mode,omitempty"`
	File           string               `json:"file,omitempty"`
	Focused        bool                 `json:"focused,omitempty"`
	Hidden         bool                 `json:"hidden,omitempty"`
}

type MuxHiddenPaneSpec struct {
	Pane     MuxLayoutNodeSpec `json:"pane"`
	Siblings []int             `json:"siblings,omitempty"` // references visible leaf NodeIDs
	Axis     string            `json:"axis,omitempty"`
	Ratio    float64           `json:"ratio,omitempty"`
	First    bool              `json:"first,omitempty"`
}

type MuxTabLayoutSpec struct {
	TabID       int                 `json:"tabId,omitempty"`
	UID         string              `json:"uid,omitempty"`
	Title       string              `json:"title,omitempty"`
	Active      bool                `json:"active,omitempty"`
	ZoomedNode  int                 `json:"zoomedNode,omitempty"`
	SyncInput   bool                `json:"syncInput,omitempty"`
	Layout      *MuxLayoutNodeSpec  `json:"layout"`
	HiddenPanes []MuxHiddenPaneSpec `json:"hiddenPanes,omitempty"`
}

type MuxLayoutSpec struct {
	Version     int                `json:"version"`
	WorkspaceID int                `json:"workspaceId,omitempty"`
	UID         string             `json:"uid,omitempty"`
	NextTabID   int                `json:"nextTabId,omitempty"`
	Workspace   string             `json:"workspace,omitempty"`
	Root        string             `json:"root,omitempty"`
	IsWorktree  bool               `json:"isWorktree,omitempty"`
	Worktree    string             `json:"worktree,omitempty"`
	BaseRef     string             `json:"baseRef,omitempty"`
	Tabs        []MuxTabLayoutSpec `json:"tabs"`
}

type WorkbenchSnapshot struct {
	Version         int             `json:"version"`
	SavedAt         time.Time       `json:"savedAt"`
	ProjectRoot     string          `json:"projectRoot"`
	ActiveWorkspace int             `json:"activeWorkspace"`
	NextWSID        int             `json:"nextWorkspaceId,omitempty"`
	NextPaneID      int             `json:"nextPaneId,omitempty"`
	SidebarOpen     *bool           `json:"sidebarOpen,omitempty"`
	SidebarWidth    int             `json:"sidebarWidth,omitempty"`
	Workspaces      []MuxLayoutSpec `json:"workspaces"`
}

type MuxSessionSnapshotRequest struct {
	Path  string `json:"path,omitempty"`
	Force bool   `json:"force,omitempty"`
}

type MuxSessionSnapshotResponse struct {
	OK          bool     `json:"ok"`
	Path        string   `json:"path,omitempty"`
	Workspaces  int      `json:"workspaces"`
	Tabs        int      `json:"tabs"`
	Panes       int      `json:"panes"`
	HiddenPanes int      `json:"hiddenPanes,omitempty"`
	Resumed     int      `json:"resumedAgents,omitempty"`
	Warnings    []string `json:"warnings,omitempty"`
}

type MuxBreakPaneRequest struct {
	Target string `json:"target,omitempty"`
	Title  string `json:"title,omitempty"`
}

type MuxBreakPaneResponse struct {
	OK          bool        `json:"ok"`
	WorkspaceID int         `json:"workspaceId"`
	Tab         MuxTabInfo  `json:"tab"`
	Pane        MuxPaneInfo `json:"pane"`
}

type MuxJoinPaneRequest struct {
	Source string  `json:"source"`
	Target string  `json:"target,omitempty"`
	Axis   string  `json:"axis,omitempty"` // "horizontal" | "vertical"
	Ratio  float64 `json:"ratio,omitempty"`
	Before bool    `json:"before,omitempty"`
}

type MuxSyncInputRequest struct {
	Target string `json:"target,omitempty"`
	Mode   string `json:"mode,omitempty"` // "toggle" (default) | "on" | "off"
}

type MuxSyncInputResponse struct {
	OK          bool `json:"ok"`
	WorkspaceID int  `json:"workspaceId"`
	TabID       int  `json:"tabId"`
	SyncInput   bool `json:"syncInput"`
}

type MuxPopupRequest struct {
	Target      string `json:"target,omitempty"`
	Cmd         string `json:"cmd,omitempty"`
	Dir         string `json:"dir,omitempty"`
	Title       string `json:"title,omitempty"`
	WidthPct    int    `json:"widthPct,omitempty"`
	HeightPct   int    `json:"heightPct,omitempty"`
	CloseOnExit *bool  `json:"closeOnExit,omitempty"`
	Toggle      bool   `json:"toggle,omitempty"`
	Close       bool   `json:"close,omitempty"`
}

type MuxPopupResponse struct {
	OK          bool         `json:"ok"`
	WorkspaceID int          `json:"workspaceId"`
	Visible     bool         `json:"visible"`
	Pane        *MuxPaneInfo `json:"pane,omitempty"`
}

type MuxApplyLayoutRequest struct {
	Workspace    string        `json:"workspace,omitempty"`
	NewWorkspace bool          `json:"newWorkspace,omitempty"`
	Force        bool          `json:"force,omitempty"`
	Spec         MuxLayoutSpec `json:"spec"`
}

type MuxApplyLayoutResponse struct {
	OK        bool             `json:"ok"`
	Workspace MuxWorkspaceInfo `json:"workspace"`
}

// --- Batch RPC ---

type MuxBatchItem struct {
	Action  string          `json:"action"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

type MuxBatchRequest struct {
	Items       []MuxBatchItem `json:"items"`
	StopOnError bool           `json:"stopOnError,omitempty"`
}

type MuxBatchResult struct {
	Index  int             `json:"index"`
	Action string          `json:"action"`
	OK     bool            `json:"ok"`
	Code   string          `json:"code,omitempty"`
	Error  string          `json:"error,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
}

type MuxBatchResponse struct {
	OK      bool             `json:"ok"`
	Results []MuxBatchResult `json:"results"`
}

// --- Streaming Subscribe (events / follow) ---

type MuxSubscribeRequest struct {
	Kind            string   `json:"kind"` // "events" | "follow" | "pty_raw"
	Target          string   `json:"target,omitempty"`
	TermTabID       int      `json:"termTabId,omitempty"`
	Types           []string `json:"types,omitempty"`
	Replay          bool     `json:"replay,omitempty"`
	SinceSeq        uint64   `json:"sinceSeq,omitempty"`
	NoFollow        bool     `json:"noFollow,omitempty"`
	Limit           int      `json:"limit,omitempty"`
	ANSI            bool     `json:"ansi,omitempty"`
	ScrollbackLines int      `json:"scrollbackLines,omitempty"`
	IncludeSnapshot bool     `json:"includeSnapshot,omitempty"`
	CallerPaneUID   string   `json:"callerPaneUid,omitempty"`
	CallerPaneRef   string   `json:"callerPaneRef,omitempty"`
}

type MuxEvent struct {
	InboxFrom      string `json:"inboxFrom,omitempty"`
	InboxTo        string `json:"inboxTo,omitempty"`
	InboxKind      string `json:"inboxKind,omitempty"`
	InboxRecipient string `json:"inboxRecipient,omitempty"`
	InboxRef       string `json:"inboxRef,omitempty"`
	InboxID        string `json:"inboxId,omitempty"`
	GroupID        string `json:"groupId,omitempty"`
	GroupAlias     string `json:"groupAlias,omitempty"`
	Seq            uint64 `json:"seq"`
	Type           string `json:"type"`
	TimestampMs    int64  `json:"timestampMs"`
	WorkspaceRef   string `json:"workspaceRef,omitempty"`
	TabRef         string `json:"tabRef,omitempty"`
	PaneRef        string `json:"paneRef,omitempty"`
	PaneUID        string `json:"paneUid,omitempty"`
	WorkspaceID    int    `json:"workspaceId,omitempty"`
	TabID          int    `json:"tabId,omitempty"`
	PaneID         int    `json:"paneId,omitempty"`
	ExitCode       *int   `json:"exitCode,omitempty"`
	Detail         string `json:"detail,omitempty"`
	Text           string `json:"text,omitempty"`
}

type MuxOKResponse struct {
	OK           bool   `json:"ok"`
	Message      string `json:"message,omitempty"`
	WorkspaceRef string `json:"workspaceRef,omitempty"`
	TabRef       string `json:"tabRef,omitempty"`
	PaneRef      string `json:"paneRef,omitempty"`
	PaneUID      string `json:"paneUid,omitempty"`
	WorkspaceID  int    `json:"workspaceId,omitempty"`
	PaneID       int    `json:"paneId,omitempty"`
	TabID        int    `json:"tabId,omitempty"`
}

// PiPolicyInput is separate from the telemetry payload. Only matching
// PreToolUse hooks receive fields explicitly authorized by the Pi user.
type PiPolicyInput struct {
	Fields     map[string]any `json:"fields,omitempty"`
	Incomplete bool           `json:"incomplete,omitempty"`
}

// MuxHookRequest carries an external CLI agent lifecycle event (e.g. Claude Code,
// Codex, Gemini CLI, OpenCode) forwarded via `dodo hook` / `dodo mux hook`.
type MuxHookRequest struct {
	PiPolicy          *PiPolicyInput `json:"piPolicy,omitempty"`
	Target            string         `json:"target,omitempty"`
	TargetFromEnv     bool           `json:"targetFromEnv,omitempty"`
	RequireAgentMatch bool           `json:"requireAgentMatch,omitempty"`
	Agent             string         `json:"agent,omitempty"`
	Event             string         `json:"event"`
	Tool              string         `json:"tool,omitempty"`
	Message           string         `json:"message,omitempty"`
	FilePath          string         `json:"filePath,omitempty"`
	SessionID         string         `json:"sessionId,omitempty"`
	CWD               string         `json:"cwd,omitempty"`
	DeliverInbox      *bool          `json:"deliverInbox,omitempty"`
	AcceptContext     *bool          `json:"acceptContext,omitempty"`
	FromHook          bool           `json:"fromHook,omitempty"`
	Payload           map[string]any `json:"payload,omitempty"`
}

// MuxHookResponse acknowledges an external agent hook event and optionally
// returns a policy decision when configured dodo hooks evaluated the event,
// plus optional targeted unread inbox context for the calling harness.
type MuxHookResponse struct {
	PiPolicyChecked   bool   `json:"piPolicyChecked,omitempty"`
	OK                bool   `json:"ok"`
	WorkspaceID       int    `json:"workspaceId,omitempty"`
	PaneID            int    `json:"paneId,omitempty"`
	Agent             string `json:"agent,omitempty"`
	State             string `json:"state,omitempty"`
	Decision          string `json:"decision,omitempty"` // "allow" | "deny" | "ask"
	Reason            string `json:"reason,omitempty"`
	Feedback          string `json:"feedback,omitempty"`
	InboxID           uint64 `json:"inboxId,omitempty"`
	AdditionalContext string `json:"additionalContext,omitempty"`
}

// MuxInboxRequest operates on Dodo's shared multi-harness inbox.
type MuxInboxRequest struct {
	SkipInvalid       bool     `json:"skipInvalid,omitempty"`
	AllMessages       bool     `json:"allMessages,omitempty"`
	SenderPane        string   `json:"senderPane,omitempty"`
	Action            string   `json:"action"` // "list" | "get" | "send" | "ack" | "unack" | "delete" | "clear" | "path"
	Target            string   `json:"target,omitempty"`
	WorkspaceID       int      `json:"workspaceId,omitempty"`
	AllWorkspaces     bool     `json:"allWorkspaces,omitempty"`
	From              string   `json:"from,omitempty"`
	To                string   `json:"to,omitempty"`
	DirectOnly        bool     `json:"directOnly,omitempty"`
	Kind              string   `json:"kind,omitempty"`
	Event             string   `json:"event,omitempty"`
	Title             string   `json:"title,omitempty"`
	Body              string   `json:"body,omitempty"`
	FilePath          string   `json:"filePath,omitempty"`
	ReplyTo           uint64   `json:"replyTo,omitempty"`
	ReplyToRef        string   `json:"replyToRef,omitempty"`
	Supersedes        uint64   `json:"supersedes,omitempty"`
	SupersedesRef     string   `json:"supersedesRef,omitempty"`
	IncludeSuperseded bool     `json:"includeSuperseded,omitempty"`
	MessageID         uint64   `json:"messageId,omitempty"`
	MessageRef        string   `json:"messageRef,omitempty"`
	Reader            string   `json:"reader,omitempty"`
	UnreadOnly        bool     `json:"unreadOnly,omitempty"`
	SinceID           uint64   `json:"sinceId,omitempty"`
	SinceRef          string   `json:"sinceRef,omitempty"`
	UpToID            uint64   `json:"upToId,omitempty"`
	UpToRef           string   `json:"upToRef,omitempty"`
	IDs               []uint64 `json:"ids,omitempty"`
	MessageRefs       []string `json:"messageRefs,omitempty"`
	Limit             int      `json:"limit,omitempty"`
}

// MuxInboxResponse returns inbox items, mutation counts, or the backing JSONL path.
type MuxInboxResponse struct {
	Skipped   []string        `json:"skipped,omitempty"`
	Identity  string          `json:"identity,omitempty"`
	OK        bool            `json:"ok"`
	Path      string          `json:"path,omitempty"`
	Message   *inbox.Message  `json:"message,omitempty"`
	Messages  []inbox.Message `json:"messages,omitempty"`
	Total     int             `json:"total,omitempty"`
	Truncated bool            `json:"truncated,omitempty"`
	Unread    int             `json:"unread,omitempty"`
	Affected  int             `json:"affected"`
	// Warning flags a send that was stored but will likely not be delivered
	// automatically (e.g. the recipient pane has no Dodo hook reporting).
	Warning string `json:"warning,omitempty"`
}

// --- Project Scripts ---

type MuxScriptInfo struct {
	Name        string            `json:"name"`
	Cmd         string            `json:"cmd"`
	CWD         string            `json:"cwd,omitempty"`
	Env         map[string]string `json:"env,omitempty"`
	Mode        string            `json:"mode"` // "once" | "service" | "popup"
	Title       string            `json:"title,omitempty"`
	Description string            `json:"description,omitempty"`
	Source      string            `json:"source"` // "config" | "package.json" | "Makefile"
	Trusted     bool              `json:"trusted"`
}

type MuxScriptsRequest struct {
	Workspace         string `json:"workspace,omitempty"`
	IncludeDiscovered *bool  `json:"includeDiscovered,omitempty"`
}

type MuxScriptsResponse struct {
	WorkspaceRef     string          `json:"workspaceRef,omitempty"`
	WorkspaceID      int             `json:"workspaceId"`
	WorkspaceRoot    string          `json:"workspaceRoot"`
	WorkspaceTrusted bool            `json:"workspaceTrusted"`
	Scripts          []MuxScriptInfo `json:"scripts"`
}

type MuxRunScriptRequest struct {
	Workspace         string `json:"workspace,omitempty"`
	Name              string `json:"name"`
	Restart           bool   `json:"restart,omitempty"`
	Popup             bool   `json:"popup,omitempty"`
	InPane            bool   `json:"inPane,omitempty"`
	Wait              bool   `json:"wait,omitempty"`
	TimeoutMs         int    `json:"timeoutMs,omitempty"`
	AllowDiscovered   *bool  `json:"allowDiscovered,omitempty"`
	AllowUntrustedRun bool   `json:"allowUntrustedRun,omitempty"`
}

type MuxRunScriptResponse struct {
	OK           bool          `json:"ok"`
	WorkspaceRef string        `json:"workspaceRef,omitempty"`
	WorkspaceID  int           `json:"workspaceId"`
	PaneRef      string        `json:"paneRef,omitempty"`
	PaneUID      string        `json:"paneUid,omitempty"`
	PaneID       int           `json:"paneId,omitempty"`
	Script       MuxScriptInfo `json:"script"`
	Reused       bool          `json:"reused,omitempty"`
	Popup        bool          `json:"popup,omitempty"`
	ExitCode     *int          `json:"exitCode,omitempty"`
	Output       string        `json:"output,omitempty"`
	ElapsedMs    int64         `json:"elapsedMs,omitempty"`
}

// --- Listening Ports & Cross-Worktree Overview (mux ports / mux ps) ---

type MuxPortInfo struct {
	WorkspaceRef   string `json:"workspaceRef,omitempty"`
	WorkspaceID    int    `json:"workspaceId"`
	WorkspaceTitle string `json:"workspaceTitle,omitempty"`
	PaneRef        string `json:"paneRef,omitempty"`
	PaneUID        string `json:"paneUid,omitempty"`
	PaneID         int    `json:"paneId"`
	PaneTitle      string `json:"paneTitle,omitempty"`
	Proto          string `json:"proto"` // "tcp" | "tcp6"
	Address        string `json:"address"`
	Port           int    `json:"port"`
	PID            int    `json:"pid"`
	Process        string `json:"process,omitempty"`
	URL            string `json:"url,omitempty"`
}

type MuxPortsRequest struct {
	Workspace string `json:"workspace,omitempty"`
}

type MuxPortsResponse struct {
	DaemonID string        `json:"daemonId,omitempty"`
	Root     string        `json:"root,omitempty"`
	Ports    []MuxPortInfo `json:"ports"`
}

type MuxWorkspacePSInfo struct {
	DaemonID           string        `json:"daemonId,omitempty"`
	Ref                string        `json:"ref"`
	UID                string        `json:"uid,omitempty"`
	ID                 int           `json:"id"`
	Title              string        `json:"title"`
	Active             bool          `json:"active"`
	Worktree           bool          `json:"worktree,omitempty"`
	Root               string        `json:"root"`
	Branch             string        `json:"branch,omitempty"`
	BaseBranch         string        `json:"baseBranch,omitempty"`
	Dirty              bool          `json:"dirty,omitempty"`
	DirtyFiles         int           `json:"dirtyFiles,omitempty"`
	Ahead              int           `json:"ahead,omitempty"`
	Behind             int           `json:"behind,omitempty"`
	MergeConflicts     bool          `json:"mergeConflicts,omitempty"`
	PendingReviews     int           `json:"pendingReviews,omitempty"`
	AgentState         string        `json:"agentState"` // "blocked" | "error" | "running" | "idle"
	ActiveAgents       int           `json:"activeAgents,omitempty"`
	RunningAgents      int           `json:"runningAgents,omitempty"`
	PendingPermissions int           `json:"pendingPermissions,omitempty"`
	BlockedPaneRef     string        `json:"blockedPaneRef,omitempty"`
	BlockSource        string        `json:"blockSource,omitempty"`
	BlockSummary       string        `json:"blockSummary,omitempty"`
	SetupState         string        `json:"setupState,omitempty"`
	TabCount           int           `json:"tabCount"`
	PaneCount          int           `json:"paneCount"`
	Ports              []MuxPortInfo `json:"ports,omitempty"`
	LastActivityMs     int64         `json:"lastActivityMs,omitempty"`
}

type MuxPSRequest struct {
	Workspace    string `json:"workspace,omitempty"`
	IncludePorts *bool  `json:"includePorts,omitempty"`
	NoCache      bool   `json:"noCache,omitempty"`
}

type MuxPSResponse struct {
	DaemonID   string               `json:"daemonId,omitempty"`
	Root       string               `json:"root"`
	Workspaces []MuxWorkspacePSInfo `json:"workspaces"`
}

// Control sends a single ModeControl RPC to a running Dodo daemon socket and
// decodes its JSON response into resp (when resp is non-nil).
func Control(ctx context.Context, sockPath, action string, req any, resp any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	var payload json.RawMessage
	if req != nil {
		b, err := json.Marshal(req)
		if err != nil {
			return err
		}
		payload = b
	}
	conn, err := DialEndpoint(ctx, sockPath, 3*time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()

	// Cancel blocked read immediately if ctx expires or is canceled.
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.SetDeadline(time.Now())
		case <-done:
		}
	}()
	defer close(done)

	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	hello := HelloRequest{
		ProtocolVersion: ProtocolVersion,
		Mode:            ModeControl,
		ControlAction:   action,
		ControlPayload:  payload,
	}
	if err := WriteJSONFrame(conn, FrameHello, hello); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	typ, raw, err := ReadFrame(conn)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	if typ != FrameWelcome {
		return fmt.Errorf("unexpected control response frame %d", typ)
	}
	var welcome WelcomeResponse
	if err := DecodeJSONFrame(raw, &welcome); err != nil {
		return err
	}
	if !welcome.OK {
		if welcome.Code != "" {
			return &ControlError{
				Code:    welcome.Code,
				Message: welcome.Error,
				Payload: welcome.ControlResult,
			}
		}
		if welcome.Error != "" {
			return errors.New(welcome.Error)
		}
		return errors.New("daemon control request failed")
	}
	if resp != nil && len(welcome.ControlResult) > 0 {
		if err := json.Unmarshal(welcome.ControlResult, resp); err != nil {
			return err
		}
	}
	return nil
}

// Subscribe opens a streaming ModeSubscribe connection to a running Dodo daemon
// and invokes onEvent for every FrameEvent pushed by the server until ctx is
// canceled, the server closes the stream, or onEvent returns an error.
func Subscribe(ctx context.Context, sockPath string, req MuxSubscribeRequest, onEvent func(json.RawMessage) error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	payload, err := json.Marshal(req)
	if err != nil {
		return err
	}
	conn, err := DialEndpoint(ctx, sockPath, 3*time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()

	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.SetDeadline(time.Now())
		case <-done:
		}
	}()
	defer close(done)

	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	hello := HelloRequest{
		ProtocolVersion: ProtocolVersion,
		Mode:            ModeSubscribe,
		ControlPayload:  payload,
	}
	if err := WriteJSONFrame(conn, FrameHello, hello); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	typ, raw, err := ReadFrame(conn)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	if typ != FrameWelcome {
		return fmt.Errorf("unexpected subscribe handshake frame %d", typ)
	}
	var welcome WelcomeResponse
	if err := DecodeJSONFrame(raw, &welcome); err != nil {
		return err
	}
	if !welcome.OK {
		if welcome.Code != "" {
			return &ControlError{
				Code:    welcome.Code,
				Message: welcome.Error,
				Payload: welcome.ControlResult,
			}
		}
		if welcome.Error != "" {
			return errors.New(welcome.Error)
		}
		return errors.New("daemon subscribe request failed")
	}

	// Clear handshake deadline; streaming continues until ctx is canceled or server closes.
	_ = conn.SetDeadline(time.Time{})
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	if ctx.Err() != nil {
		return nil
	}

	for {
		typ, evRaw, err := ReadFrame(conn)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			var netErr net.Error
			if errors.As(err, &netErr) && netErr.Timeout() {
				if _, hasDeadline := ctx.Deadline(); hasDeadline {
					return context.DeadlineExceeded
				}
			}
			if errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		switch typ {
		case FrameEvent:
			if onEvent != nil {
				if err := onEvent(evRaw); err != nil {
					return err
				}
			}
		case FrameDetach:
			return nil
		}
	}
}
