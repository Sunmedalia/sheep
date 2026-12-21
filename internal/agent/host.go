package agent

import (
	"context"
	"errors"
	"fmt"
	"time"

	"dodo/internal/acp"
	"dodo/internal/workspace"
)

// ErrWriteConflict is returned when a target file changed on disk between read and conditional write.
var ErrWriteConflict = errors.New("file changed on disk since read")

// WriteCondition is an optional compare-and-swap guard for WriteWorkspaceText.
type WriteCondition struct {
	SourceEncoding        string
	Format                *workspace.TextFormat
	RestoreRaw            []byte
	RequireOldState       bool     // fail with ErrWriteConflict if disk existence or bytes changed since read
	ExpectedOldExist      bool     // whether target existed on disk at read time
	ExpectedOldHash       [32]byte // expected SHA-256 of existing disk bytes when HasExpectedHash is true
	HasExpectedHash       bool
	AllowOutsideWorkspace bool // external target in bypass mode
}

// WriteOutcome reports the before/after state of an agent-initiated file write.
type WriteOutcome struct {
	OldRaw      []byte `json:"-"` // immutable pre-write snapshot for whole-file review rejection
	OldEncoding string
	Encoding    string
	AbsPath     string
	OldText     string
	OldExists   bool
	NewText     string
	NewHash     [32]byte // SHA-256 of the bytes now on disk
	Added       int
	Removed     int
}

// CommandRequest describes a workspace-scoped shell/command execution.
type CommandRequest struct {
	Program                string // When set, launch this executable directly without a shell.
	Args                   []string
	Command                string
	CWD                    string
	Timeout                time.Duration
	Sandbox                bool
	SandboxExtraWriteRoots []string // explicit external write targets when Sandbox is true
	AllowOutsideWorkspace  bool     // external target in bypass mode
	OutputCap              int
	SpillDir               string // optional: stream full raw output here when output exceeds OutputCap
}

// CommandResult captures bounded execution results from RunHostCommand.
type CommandResult struct {
	Output         string
	ExitCode       int
	Signal         string
	TimedOut       bool
	Truncated      bool
	TotalBytes     int64
	OmittedBytes   int64
	SpillPath      string
	SpillTruncated bool
	SandboxWarning string
	Duration       time.Duration
}

// DiskText is a decoded (LF-normalized, BOM-stripped) text file read straight
// from the workspace backend, plus the SHA-256 of its raw on-disk bytes.
type DiskText struct {
	AfterEncoding string
	Raw           []byte
	Format        workspace.TextFormat
	Text          string
	Hash          [32]byte
	Exists        bool
}

// DiskBytes holds raw bytes read from the workspace backend along with its SHA-256 hash.
type DiskBytes struct {
	Data   []byte
	Hash   [32]byte
	Exists bool
}

// ReadDiskBytes reads raw bytes from absPath (already PathGuard-resolved) enforcing
// maxBytes before slurping oversized files into memory.
func ReadDiskBytes(host HostEnv, absPath string, maxBytes int64) (DiskBytes, error) {
	_, data, exists, st, err := workspace.OpenDataBounded(host.Backend().FileStore(), absPath, maxBytes)
	if errors.Is(err, workspace.ErrFileTooLarge) {
		return DiskBytes{}, acp.ErrFileTooLarge
	}
	if err != nil || !exists {
		return DiskBytes{}, err
	}
	return DiskBytes{Data: data, Hash: st.Hash, Exists: true}, nil
}

// ReadDiskText reads absPath (already PathGuard-resolved) from host.Backend().
// A missing file returns Exists=false with a nil error; binary or oversized
// files return acp.ErrInvalidTextContent / acp.ErrFileTooLarge.
func ReadDiskText(host HostEnv, absPath string) (DiskText, error) {
	return ReadDiskTextAs(host, absPath, "")
}
func ReadDiskTextAs(host HostEnv, absPath, hint string) (DiskText, error) {
	return ReadDiskTextBounded(host, absPath, hint, acp.MaxReadFileBytes)
}

// ReadDiskTextBounded allows rewind to validate files up to the write limit.
func ReadDiskTextBounded(host HostEnv, absPath, hint string, limit int64) (DiskText, error) {
	raw, err := ReadDiskBytes(host, absPath, limit)
	if err != nil || !raw.Exists {
		return DiskText{}, err
	}
	text, format, err := workspace.DecodeFile(raw.Data, hint)
	if err != nil {
		return DiskText{}, fmt.Errorf("%v: %w", err, acp.ErrInvalidTextContent)
	}
	return DiskText{Text: text, Raw: raw.Data, Format: format, Hash: raw.Hash, Exists: true}, nil
}

// HostEnv decouples internal/agent from internal/ui so the exact same harness
// runs inside the TUI, over Remote-SSH, in headless CLI, ACP server mode, and
// deterministic eval tests. Tools read files straight from Backend(); writes go
// through the host so it can keep Review / self-write bookkeeping in sync.
type HostEnv interface {
	WorkspaceRoot() string
	IsRemote() bool
	TargetOS() string
	ReadOnly() bool
	Backend() workspace.Backend
	PathGuard() acp.PathGuard

	// WriteWorkspaceText writes LF text to absPath (re-applying the existing
	// file's BOM/CRLF). cond is an optional compare-and-swap guard.
	WriteWorkspaceText(ctx context.Context, absPath, content, agentName string, cond WriteCondition) (WriteOutcome, error)

	RequestPermission(ctx context.Context, req acp.RequestPermissionParams) (acp.RequestPermissionResult, error)
	RunHostCommand(ctx context.Context, req CommandRequest, onOutput func(chunk []byte)) (CommandResult, error)
	RemoteProxyURL(ctx context.Context) (string, error)
}
