package harness

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"dodo/internal/acp"
	"dodo/internal/agent"
	"dodo/internal/filelock"
	"dodo/internal/workspace"
)

// FileBaseline captures a file's state right before a turn modifies it.
type FileBaseline struct {
	RawVersion     int    `json:"rawVersion,omitempty"`
	Encoding       string `json:"encoding,omitempty"`
	AfterEncoding  string `json:"afterEncoding,omitempty"`
	AbsPath        string `json:"absPath"`
	Existed        bool   `json:"existed"`
	BeforeHash     string `json:"beforeHash,omitempty"`
	AfterHash      string `json:"afterHash,omitempty"`
	ExternalChange bool   `json:"externalChange,omitempty"`
	BlobHash       string `json:"blobHash,omitempty"`
}

// Checkpoint records the exact pre-turn workspace file baselines and session
// tree node pointer so /rewind can atomically restore both files and context
// without polluting user Git history or stashes.
type Checkpoint struct {
	ID           string                  `json:"id"`
	SessionID    string                  `json:"sessionId,omitempty"`
	TurnID       string                  `json:"turnId"`
	Label        string                  `json:"label"`
	BeforeNodeID string                  `json:"beforeNodeId,omitempty"`
	CreatedAt    time.Time               `json:"createdAt"`
	Rewinding    bool                    `json:"rewinding,omitempty"`
	InProgress   bool                    `json:"inProgress,omitempty"`
	Files        map[string]FileBaseline `json:"files"`
}

const defaultBlobGCGrace = time.Hour

// CheckpointStore manages content-addressed file blobs (shared per workspace)
// and turn checkpoints scoped to a single session (one index file per session),
// so concurrent sessions in the same workspace never see or clobber each
// other's checkpoints.
type CheckpointStore struct {
	mu          sync.Mutex
	rootDir     string
	blobsDir    string
	indexPath   string
	sessionID   string
	checkpoints []Checkpoint
	active      *Checkpoint
}

func defaultCheckpointBaseDir(baseDir string) string {
	if baseDir != "" {
		return baseDir
	}
	ucd, err := os.UserCacheDir()
	if err != nil || ucd == "" {
		ucd = os.TempDir()
	}
	return filepath.Join(ucd, "Dodo", "agent-checkpoints")
}

func checkpointSessionIndexPath(baseDir, workspaceKey, sessionID string) string {
	rootDir := filepath.Join(defaultCheckpointBaseDir(baseDir), hashShort(workspaceKey))
	return filepath.Join(rootDir, "sessions", sessionID+".json")
}

func NewCheckpointStore(baseDir, workspaceKey, sessionID string) (*CheckpointStore, error) {
	if !ValidSessionID(sessionID) {
		return nil, ErrInvalidSessionID
	}
	baseDir = defaultCheckpointBaseDir(baseDir)
	rootDir := filepath.Join(baseDir, hashShort(workspaceKey))
	blobsDir := filepath.Join(rootDir, "blobs")
	sessDir := filepath.Join(rootDir, "sessions")
	for _, d := range []string{blobsDir, sessDir} {
		if err := os.MkdirAll(d, 0700); err != nil {
			return nil, fmt.Errorf("create checkpoint dir: %w", err)
		}
	}
	cs := &CheckpointStore{
		rootDir:   rootDir,
		blobsDir:  blobsDir,
		indexPath: checkpointSessionIndexPath(baseDir, workspaceKey, sessionID),
		sessionID: sessionID,
	}
	if err := cs.loadIndex(); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return cs, nil
}

// BeginTurn prepares a lazy turn checkpoint; it is persisted only if at least
// one file write is recorded during the turn.
func (c *CheckpointStore) BeginTurn(turnID, label, beforeNodeID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.active = &Checkpoint{
		ID:           fmt.Sprintf("cp-%d-%s", len(c.checkpoints)+1, randomHex(3)),
		SessionID:    c.sessionID,
		TurnID:       turnID,
		Label:        strings.TrimSpace(label),
		BeforeNodeID: beforeNodeID,
		CreatedAt:    time.Now().UTC(),
		Files:        make(map[string]FileBaseline),
	}
}

// RecordBeforeWrite captures absPath's pre-turn content once per turn.
func (c *CheckpointStore) RecordBeforeWrite(absPath string, dt agent.DiskText) error {
	return c.recordBaseline(absPath, dt, nil)
}

// RecordWritten records the successful write and its preimage in one index update.
func (c *CheckpointStore) RecordWritten(path string, prev agent.DiskText, hash [32]byte) error {
	return c.recordBaseline(path, prev, &hash)
}

// Serialize publication with GC across sessions and processes. A reused blob
// can be older than the grace period, so publish even a pre-write reference
// before releasing the workspace lock.
func (c *CheckpointStore) recordBaseline(path string, prev agent.DiskText, after *[32]byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.active == nil {
		return nil
	}
	fb, exists := c.active.Files[path]
	if exists && after == nil {
		return nil
	}
	unlock, err := filelock.Acquire(c.blobsDir)
	if err != nil {
		return err
	}
	defer unlock()
	if !exists {
		fb = FileBaseline{AbsPath: path, Existed: prev.Exists}
		if prev.Exists {
			fb.BeforeHash = hex.EncodeToString(prev.Hash[:])
			data := []byte(prev.Text)
			if prev.Format.Encoding != "" {
				fb.RawVersion = 1
				fb.Encoding = prev.Format.Encoding
				data = prev.Raw
			}
			fb.BlobHash, err = c.writeBlob(data)
			if err != nil {
				return err
			}
		}
	}
	if after != nil {
		if fb.AfterHash != "" && (!prev.Exists || fb.AfterHash != hex.EncodeToString(prev.Hash[:])) {
			fb.ExternalChange = true
		}
		fb.AfterEncoding = prev.AfterEncoding
		fb.AfterHash = hex.EncodeToString(after[:])
	}
	c.active.Files[path] = fb
	c.active.InProgress = true
	err = c.saveIndexWithActiveLocked()
	if err != nil && after == nil {
		// A failed pre-write must not make a retry skip publication.
		delete(c.active.Files, path)
	}
	return err
}

func (c *CheckpointStore) PendingRewind() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, cp := range c.checkpoints {
		if cp.Rewinding {
			return cp.ID
		}
	}
	return ""
}

// CommitTurn finalizes the active checkpoint if any file was modified.
func (c *CheckpointStore) CommitTurn() (*Checkpoint, error) {
	c.mu.Lock()
	active := c.active
	c.active = nil
	if active == nil || len(active.Files) == 0 {
		c.mu.Unlock()
		return nil, nil
	}
	active.InProgress = false
	c.checkpoints = append(c.checkpoints, *active)
	// Keep at most 64 checkpoints in the rolling index.
	trimmed := false
	if len(c.checkpoints) > 64 {
		c.checkpoints = c.checkpoints[len(c.checkpoints)-64:]
		trimmed = true
	}
	err := c.saveIndexLocked()
	cp := *active
	c.mu.Unlock()
	if err != nil {
		return &cp, err
	}
	if trimmed {
		go func() {
			_, _ = c.GCBlobs(defaultBlobGCGrace)
		}()
	}
	return &cp, nil
}

// List returns this session's checkpoints newest-first.
func (c *CheckpointStore) List() []Checkpoint {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]Checkpoint, 0, len(c.checkpoints))
	for i := len(c.checkpoints) - 1; i >= 0; i-- {
		if c.checkpoints[i].SessionID == c.sessionID {
			out = append(out, c.checkpoints[i])
		}
	}
	return out
}

// Only the workspace root may be an alias. A redirected child must still
// fail the comparison with the path returned by ResolveWrite.
func canonicalCheckpointPath(root, canonical, abs string, remote bool) string {
	if remote {
		prefix := strings.TrimSuffix(path.Clean(root), "/") + "/"
		if rel, ok := strings.CutPrefix(abs, prefix); ok && path.Clean(abs) == abs {
			return path.Join(canonical, rel)
		}
	} else if rel, err := filepath.Rel(root, abs); err == nil && filepath.IsLocal(rel) {
		return filepath.Join(canonical, rel)
	}
	return abs
}

type rewindOp struct {
	raw      []byte
	format   *workspace.TextFormat
	origPath string
	resolved string
	existed  bool
	blob     []byte
	expected agent.DiskText
}

// Rewind restores all files modified in checkpointID and any subsequent
// checkpoints back to their earliest captured pre-edit baselines, returning
// the target BeforeNodeID and list of restored paths.
//
// Everything is validated before any file is touched: the workspace must be
// writable, nodeExists must accept the target conversation node, every path
// must resolve inside the workspace via PathGuard.ResolveWrite, and every
// referenced blob must be readable.
func (c *CheckpointStore) Rewind(ctx context.Context, host agent.HostEnv, checkpointID, agentName string, nodeExists func(string) bool) (beforeNodeID string, restored []string, err error) {
	return c.rewind(ctx, host, checkpointID, agentName, nodeExists, nil)
}

func (c *CheckpointStore) rewind(ctx context.Context, host agent.HostEnv, checkpointID, agentName string, nodeExists func(string) bool, setLeaf func(string) error) (beforeNodeID string, restored []string, err error) {
	checkpointID, confirmLegacy := strings.CutPrefix(checkpointID, "--confirm-legacy ")
	if confirmLegacy && checkpointID == "" {
		return "", nil, errors.New("specify a legacy checkpoint ID")
	}
	if pending := c.PendingRewind(); pending != "" && checkpointID != pending {
		return "", nil, fmt.Errorf("finish the interrupted rewind with /rewind %s", pending)
	}
	if host.ReadOnly() {
		return "", nil, errors.New("cannot rewind in a read-only workspace")
	}
	c.mu.Lock()
	targetIdx := -1
	if checkpointID == "" {
		for i := len(c.checkpoints) - 1; i >= 0; i-- {
			if c.checkpoints[i].SessionID == c.sessionID {
				targetIdx = i
				break
			}
		}
	} else {
		for i := range c.checkpoints {
			if c.checkpoints[i].ID == checkpointID && c.checkpoints[i].SessionID == c.sessionID {
				targetIdx = i
				break
			}
		}
	}
	if targetIdx < 0 {
		c.mu.Unlock()
		return "", nil, fmt.Errorf("checkpoint %q not found in this session", checkpointID)
	}
	target := c.checkpoints[targetIdx]
	beforeNodeID = target.BeforeNodeID
	// Earliest baseline across [targetIdx .. end] wins for each path.
	toRestore := make(map[string]FileBaseline)
	var order []string
	latestEncoding := map[string]string{}
	latest := make(map[string]string)
	var conflicts, legacy []string
	for i := targetIdx; i < len(c.checkpoints); i++ {
		if c.checkpoints[i].SessionID != c.sessionID {
			continue
		}
		for p, fb := range c.checkpoints[i].Files {
			if fb.ExternalChange || (latest[p] != "" && latest[p] != fb.BeforeHash) {
				conflicts = append(conflicts, p)
			}
			latestEncoding[p] = fb.AfterEncoding
			latest[p] = fb.AfterHash
			if _, exists := toRestore[p]; !exists {
				toRestore[p] = fb
				order = append(order, p)
			}
		}
	}
	c.mu.Unlock()

	if nodeExists != nil && !nodeExists(beforeNodeID) {
		return "", nil, fmt.Errorf("checkpoint %s references conversation node %q which is not present in the current session", target.ID, beforeNodeID)
	}

	// Phase 1: validate every path and blob before mutating anything.
	guard := host.PathGuard()
	root := host.WorkspaceRoot()
	ops := make([]rewindOp, 0, len(order))
	sort.Strings(order)
	for _, absPath := range order {
		fb := toRestore[absPath]
		resolved, rerr := guard.ResolveWrite(ctx, root, absPath)
		if rerr != nil {
			return "", nil, fmt.Errorf("refusing to rewind %s: %w", absPath, rerr)
		}
		op := rewindOp{origPath: absPath, resolved: resolved, existed: fb.Existed}
		if fb.Existed {
			blob, berr := c.readBlob(fb.BlobHash)
			if berr != nil {
				return "", nil, fmt.Errorf("read checkpoint blob for %s: %w", absPath, berr)
			}
			op.blob = blob
			if fb.RawVersion == 1 {
				text, format, e := workspace.DecodeFile(blob, fb.Encoding)
				if e != nil {
					return "", nil, e
				}
				op.raw = blob
				op.format = &format
				op.blob = []byte(text)
			}
		}
		expectedPath := absPath
		if canonical, err := host.Backend().EvalSymlinks(ctx, root); err == nil {
			expectedPath = canonicalCheckpointPath(root, canonical, absPath, host.IsRemote())
		}
		if resolved != expectedPath {
			return "", nil, fmt.Errorf("rewind path changed: %s", absPath)
		}
		disk, err := agent.ReadDiskTextBounded(host, resolved, latestEncoding[absPath], acp.MaxWriteFileBytes)
		if err != nil && fb.RawVersion == 1 && errors.Is(err, acp.ErrInvalidTextContent) {
			// A resumed rewind may already have restored the original encoding.
			disk, err = agent.ReadDiskTextBounded(host, resolved, fb.Encoding, acp.MaxWriteFileBytes)
		}
		if err != nil {
			return "", nil, err
		}
		if disk.Exists == fb.Existed && (!disk.Exists || (op.format == nil && disk.Text == string(op.blob)) || (op.format != nil && hex.EncodeToString(disk.Hash[:]) == fb.BeforeHash)) {
			continue
		}
		if latest[absPath] == "" {
			if !confirmLegacy {
				legacy = append(legacy, absPath)
			}
		} else if !disk.Exists || latest[absPath] != hex.EncodeToString(disk.Hash[:]) {
			conflicts = append(conflicts, absPath)
		}
		op.expected = disk
		ops = append(ops, op)
	}

	if len(conflicts) > 0 {
		sort.Strings(conflicts)
		return "", nil, fmt.Errorf("%w: files changed outside this checkpoint: %s", agent.ErrWriteConflict, strings.Join(slices.Compact(conflicts), ", "))
	}
	if len(legacy) > 0 {
		return "", nil, fmt.Errorf("legacy checkpoint lacks write hashes for %s. To confirm overwrite or deletion use /rewind --confirm-legacy %s", strings.Join(legacy, ", "), target.ID)
	}
	// Persist intent first. On retry, files already at their baseline are skipped.
	if !target.Rewinding {
		c.mu.Lock()
		c.checkpoints[targetIdx].Rewinding = true
		err := c.saveIndexLocked()
		if err != nil {
			c.checkpoints[targetIdx].Rewinding = false
		}
		c.mu.Unlock()
		if err != nil {
			return "", nil, err
		}
	}
	// Phase 2: apply.
	for _, op := range ops {
		if err := ctx.Err(); err != nil {
			return "", restored, err
		}
		if op.existed {
			if _, werr := host.WriteWorkspaceText(ctx, op.resolved, string(op.blob), agentName+" (rewind)", agent.WriteCondition{RestoreRaw: op.raw, Format: op.format, SourceEncoding: op.expected.Format.Encoding, RequireOldState: true, ExpectedOldExist: op.expected.Exists, HasExpectedHash: op.expected.Exists, ExpectedOldHash: op.expected.Hash}); werr != nil {
				return "", restored, fmt.Errorf("restore %s: %w", op.origPath, werr)
			}
		} else {
			info, err := host.Backend().Lstat(ctx, op.resolved)
			if err != nil {
				return "", restored, err
			}
			cur, err := agent.ReadDiskTextBounded(host, op.resolved, op.expected.Format.Encoding, acp.MaxWriteFileBytes)
			if err != nil || !cur.Exists || cur.Hash != op.expected.Hash || info.IsSymlink {
				return "", restored, fmt.Errorf("%w before removing %s", agent.ErrWriteConflict, op.origPath)
			}
			if rerr := host.Backend().Remove(ctx, op.resolved, &info); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
				return "", restored, fmt.Errorf("remove newly created %s: %w", op.origPath, rerr)
			}
		}
		restored = append(restored, op.origPath)
	}

	if setLeaf != nil {
		if err := setLeaf(beforeNodeID); err != nil {
			return beforeNodeID, restored, fmt.Errorf("failed to persist conversation branch pointer after restoring files: %w", err)
		}
	}
	c.mu.Lock()
	previous := c.checkpoints
	c.checkpoints = previous[:targetIdx]
	serr := c.saveIndexLocked()
	if serr != nil {
		c.checkpoints = previous
	}
	c.mu.Unlock()
	if serr != nil {
		return beforeNodeID, restored, fmt.Errorf("files restored but checkpoint index update failed: %w", serr)
	}
	return beforeNodeID, restored, nil
}

func (c *CheckpointStore) writeBlob(data []byte) (string, error) {
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])
	dst := filepath.Join(c.blobsDir, hash)
	if _, err := os.Stat(dst); err == nil {
		return hash, nil
	}
	tmp, err := os.CreateTemp(c.blobsDir, ".blob-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	_ = tmp.Chmod(0600)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(tmp.Name(), dst); err != nil {
		return "", err
	}
	return hash, nil
}

func (c *CheckpointStore) readBlob(hash string) ([]byte, error) {
	if len(hash) != 64 {
		return nil, fmt.Errorf("invalid blob hash %q", hash)
	}
	if _, err := hex.DecodeString(hash); err != nil {
		return nil, fmt.Errorf("invalid blob hash %q", hash)
	}
	data, err := os.ReadFile(filepath.Join(c.blobsDir, hash))
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != hash {
		return nil, fmt.Errorf("checkpoint blob %s is corrupted", hash)
	}
	return data, nil
}

func (c *CheckpointStore) loadIndex() error {
	data, err := os.ReadFile(c.indexPath)
	if err != nil {
		return err
	}
	var list []Checkpoint
	if err := json.Unmarshal(data, &list); err != nil {
		return err
	}
	kept := list[:0]
	for _, cp := range list {
		if cp.SessionID != c.sessionID {
			continue
		}
		if cp.InProgress {
			if len(cp.Files) == 0 {
				continue
			}
			// A prior process crashed mid-turn after writing file(s); promote
			// the captured baselines into a finalized recoverable checkpoint.
			cp.InProgress = false
		}
		kept = append(kept, cp)
	}
	c.checkpoints = kept
	return nil
}

func (c *CheckpointStore) saveIndexLocked() error {
	return c.writeIndexSliceLocked(c.checkpoints)
}

func (c *CheckpointStore) saveIndexWithActiveLocked() error {
	if c.active == nil || len(c.active.Files) == 0 {
		return c.writeIndexSliceLocked(c.checkpoints)
	}
	snapshot := make([]Checkpoint, 0, len(c.checkpoints)+1)
	snapshot = append(snapshot, c.checkpoints...)
	activeCopy := *c.active
	activeCopy.Files = make(map[string]FileBaseline, len(c.active.Files))
	for k, v := range c.active.Files {
		activeCopy.Files[k] = v
	}
	snapshot = append(snapshot, activeCopy)
	return c.writeIndexSliceLocked(snapshot)
}

func (c *CheckpointStore) writeIndexSliceLocked(list []Checkpoint) error {
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(c.indexPath), ".cp-index-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_ = tmp.Chmod(0600)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), c.indexPath)
}

// GCBlobs removes unreferenced content-addressed blobs under this workspace's
// checkpoint directory whose modification time is older than grace.
func (c *CheckpointStore) GCBlobs(grace time.Duration) (int, error) {
	return gcCheckpointBlobsInRoot(c.rootDir, grace)
}

func gcWorkspaceCheckpointBlobs(baseDir, workspaceKey string, grace time.Duration) (int, error) {
	rootDir := filepath.Join(defaultCheckpointBaseDir(baseDir), hashShort(workspaceKey))
	return gcCheckpointBlobsInRoot(rootDir, grace)
}

func gcCheckpointBlobsInRoot(rootDir string, grace time.Duration) (int, error) {
	blobsDir := filepath.Join(rootDir, "blobs")
	sessDir := filepath.Join(rootDir, "sessions")
	if _, err := os.Stat(blobsDir); errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	unlock, err := filelock.Acquire(blobsDir)
	if err != nil {
		return 0, err
	}
	defer unlock()
	blobEntries, err := os.ReadDir(blobsDir)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if len(blobEntries) == 0 {
		return 0, nil
	}

	referenced := make(map[string]bool)
	sessEntries, err := os.ReadDir(sessDir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return 0, err
	}
	for _, e := range sessEntries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		raw, rerr := os.ReadFile(filepath.Join(sessDir, e.Name()))
		if errors.Is(rerr, os.ErrNotExist) {
			continue
		}
		if rerr != nil {
			// Fail safe: abort GC rather than risk deleting blobs referenced by an unreadable index.
			return 0, rerr
		}
		var list []Checkpoint
		if uerr := json.Unmarshal(raw, &list); uerr != nil {
			return 0, uerr
		}
		for _, cp := range list {
			for _, fb := range cp.Files {
				if fb.BlobHash != "" {
					referenced[fb.BlobHash] = true
				}
			}
		}
	}

	now := time.Now()
	removed := 0
	for _, e := range blobEntries {
		if e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if referenced[e.Name()] {
			continue
		}
		info, ierr := e.Info()
		if ierr != nil {
			continue
		}
		if grace > 0 && now.Sub(info.ModTime()) < grace {
			continue
		}
		if rerr := os.Remove(filepath.Join(blobsDir, e.Name())); rerr == nil {
			removed++
		}
	}
	return removed, nil
}
