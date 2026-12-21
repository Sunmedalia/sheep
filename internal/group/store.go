package group

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite"
)

const schemaVersion = 5

// Store persists groups, members, messages, and dispatches in SQLite (WAL mode).
type Store struct {
	db     *sql.DB
	mu     sync.Mutex
	path   string
	owner  string
	closed bool
	ver    atomic.Uint64
}

// Version returns a monotonically increasing counter bumped after every
// committed store mutation (used by TUI caches to avoid redundant per-frame reads).
func (s *Store) Version() uint64 {
	if s == nil {
		return 0
	}
	return s.ver.Load()
}

func (s *Store) bumpVersion() {
	if s != nil {
		s.ver.Add(1)
	}
}

// Open opens (or initializes) a group SQLite database at path with 0600 perms.
func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	_ = f.Close()
	_ = os.Chmod(path, 0600)

	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)

	var ver int
	if err := db.QueryRow("PRAGMA user_version").Scan(&ver); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("read group database version: %w", err)
	}
	if ver > schemaVersion {
		_ = db.Close()
		return nil, fmt.Errorf("unsupported group database version %d (this build supports up to %d); upgrade Dodo", ver, schemaVersion)
	}

	_, err = db.Exec(`PRAGMA journal_mode=WAL;
PRAGMA busy_timeout=5000;
PRAGMA foreign_keys=ON;
BEGIN IMMEDIATE;
CREATE TABLE IF NOT EXISTS groups (
    id                TEXT PRIMARY KEY,
    name              TEXT NOT NULL UNIQUE,
    topic             TEXT NOT NULL DEFAULT '',
    workspace_id      INTEGER NOT NULL DEFAULT 0,
    policy_json       BLOB NOT NULL,
    consecutive_hops  INTEGER NOT NULL DEFAULT 0,
    loop_paused       INTEGER NOT NULL DEFAULT 0,
    loop_pause_reason TEXT NOT NULL DEFAULT '',
    pending_json      BLOB NOT NULL DEFAULT '[]',
    archived          INTEGER NOT NULL DEFAULT 0,
    created_at        INTEGER NOT NULL,
    updated_at        INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS group_members (
    id                TEXT PRIMARY KEY,
    group_id          TEXT NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
    alias             TEXT NOT NULL,
    agent_id          TEXT NOT NULL,
    display_name      TEXT NOT NULL,
    role              TEXT NOT NULL DEFAULT '',
    source            TEXT NOT NULL,
    pane_uid          TEXT NOT NULL DEFAULT '',
    workspace_uid     TEXT NOT NULL DEFAULT '',
    worktree_mode     TEXT NOT NULL DEFAULT 'shared',
    managed_hidden    INTEGER NOT NULL DEFAULT 1,
    provider_override TEXT NOT NULL DEFAULT '',
    model_override    TEXT NOT NULL DEFAULT '',
    reasoning_effort  TEXT NOT NULL DEFAULT '',
    privilege_mode    TEXT NOT NULL DEFAULT '',
    last_seen_seq     INTEGER NOT NULL DEFAULT 0,
    joined_at         INTEGER NOT NULL,
    UNIQUE(group_id, alias)
);
CREATE INDEX IF NOT EXISTS idx_group_members_pane ON group_members(pane_uid);

CREATE TABLE IF NOT EXISTS group_member_memory (
    member_id      TEXT PRIMARY KEY REFERENCES group_members(id) ON DELETE CASCADE,
    joined_seq     INTEGER NOT NULL,
    native_session TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS group_messages (
    seq              INTEGER PRIMARY KEY AUTOINCREMENT,
    code             TEXT NOT NULL UNIQUE,
    group_id         TEXT NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
    group_seq        INTEGER NOT NULL,
    sender_type      TEXT NOT NULL,
    sender_alias     TEXT NOT NULL,
    sender_agent_id  TEXT NOT NULL DEFAULT '',
    sender_pane_uid  TEXT NOT NULL DEFAULT '',
    reply_to_seq     INTEGER NOT NULL DEFAULT 0,
    reply_to_code    TEXT NOT NULL DEFAULT '',
    mentions_json    BLOB NOT NULL DEFAULT '[]',
    attachments_json BLOB NOT NULL DEFAULT '[]',
    body             TEXT NOT NULL,
    capture_source   TEXT NOT NULL,
    hop_depth        INTEGER NOT NULL DEFAULT 0,
    created_at       INTEGER NOT NULL,
    UNIQUE(group_id, group_seq)
);
CREATE INDEX IF NOT EXISTS idx_group_messages_group ON group_messages(group_id, group_seq);

CREATE TABLE IF NOT EXISTS group_dispatches (
    id               TEXT PRIMARY KEY,
    group_id         TEXT NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
    trigger_msg_seq  INTEGER NOT NULL,
    trigger_msg_code TEXT NOT NULL,
    member_id        TEXT NOT NULL,
    member_alias     TEXT NOT NULL,
    pane_uid         TEXT NOT NULL,
    status           TEXT NOT NULL,
    hop_depth        INTEGER NOT NULL DEFAULT 0,
    reply_msg_seq    INTEGER NOT NULL DEFAULT 0,
    capture_source   TEXT NOT NULL DEFAULT '',
    error_text       TEXT NOT NULL DEFAULT '',
    created_at       INTEGER NOT NULL,
    started_at       INTEGER NOT NULL DEFAULT 0,
    finished_at      INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_group_dispatches_active ON group_dispatches(group_id, status);
CREATE INDEX IF NOT EXISTS idx_group_dispatches_trigger ON group_dispatches(group_id, trigger_msg_seq);
CREATE TABLE IF NOT EXISTS group_dispatch_state (
    dispatch_id TEXT PRIMARY KEY REFERENCES group_dispatches(id) ON DELETE CASCADE,
    owner TEXT NOT NULL,
    pid INTEGER NOT NULL,
    hop_limit INTEGER NOT NULL
);
`)
	if err == nil {
		err = db.QueryRow("PRAGMA user_version").Scan(&ver)
	}
	if err == nil && ver < 2 {
		_, err = db.Exec(`ALTER TABLE group_messages ADD COLUMN round_seq INTEGER NOT NULL DEFAULT 0;
ALTER TABLE group_messages ADD COLUMN intent TEXT NOT NULL DEFAULT '';
CREATE INDEX idx_group_round ON group_messages(group_id,round_seq,group_seq);
CREATE INDEX idx_group_parent ON group_messages(group_id,reply_to_seq);
WITH RECURSIVE tree(code,group_id,group_seq,root) AS (
 SELECT code,group_id,group_seq,group_seq FROM group_messages WHERE reply_to_seq=0
 UNION ALL SELECT m.code,m.group_id,m.group_seq,t.root FROM group_messages m JOIN tree t
 ON m.group_id=t.group_id AND m.reply_to_seq=t.group_seq AND m.group_seq>t.group_seq
)
UPDATE group_messages SET round_seq=COALESCE((SELECT root FROM tree WHERE tree.code=group_messages.code),group_seq);
PRAGMA user_version=2;`)
	}
	if err == nil && ver < 3 {
		// Existing rounds inherit the current policy once. Old pending aliases
		// have no verifiable identity and must never be routed to new members.
		_, err = db.Exec(`CREATE TABLE IF NOT EXISTS group_round_policy (
			root_code TEXT PRIMARY KEY REFERENCES group_messages(code) ON DELETE CASCADE,
			policy_json BLOB NOT NULL
		);
		INSERT OR IGNORE INTO group_round_policy SELECT m.code,g.policy_json
			FROM group_messages m JOIN groups g ON g.id=m.group_id WHERE m.group_seq=m.round_seq;
		UPDATE groups SET loop_pause_reason='Legacy handoff without member IDs. Stop this round and resend.',
			pending_json=(SELECT json_group_array(json_set(x.value,
				'$.roundSeq', m.round_seq, '$.targets', json('[]'),
				'$.reason', 'Legacy handoff without member IDs. Stop this round and resend.'))
				FROM json_each(CAST(groups.pending_json AS TEXT)) x
				LEFT JOIN group_messages m ON m.group_id=groups.id AND m.code=json_extract(x.value,'$.triggerMsgCode'))
			WHERE loop_paused=1;
		PRAGMA user_version=3;`)
	}
	if err == nil && ver < 4 {
		// A database restored with an older user_version may already have the column.
		var hasCol bool
		err = db.QueryRow(`SELECT EXISTS(SELECT 1 FROM pragma_table_info('group_members')
			WHERE name = 'reasoning_effort')`).Scan(&hasCol)
		if err == nil && !hasCol {
			_, err = db.Exec(`ALTER TABLE group_members ADD COLUMN reasoning_effort TEXT NOT NULL DEFAULT ''`)
		}
		if err == nil {
			_, err = db.Exec(`PRAGMA user_version=4`)
		}
	}
	if err == nil && ver < 5 {
		// Legacy sessions inherit the CLI policy until explicitly edited.
		var exists bool
		err = db.QueryRow(`SELECT EXISTS(SELECT 1 FROM pragma_table_info('group_members') WHERE name='privilege_mode')`).Scan(&exists)
		if err == nil && !exists {
			_, err = db.Exec(`ALTER TABLE group_members ADD COLUMN privilege_mode TEXT NOT NULL DEFAULT ''`)
		}
		if err == nil {
			_, err = db.Exec(`PRAGMA user_version=5`)
		}
	}
	if err == nil {
		_, err = db.Exec("COMMIT")
	} else {
		_, _ = db.Exec("ROLLBACK")
	}
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	return &Store{db: db, path: path, owner: genHexID("store_")}, nil
}

// Path returns the SQLite database path.
func (s *Store) Path() string { return s.path }

// Close closes the underlying SQLite connection.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	// Do not invalidate another manager's work in the same project database.
	_, err := s.db.Exec(`UPDATE group_dispatches SET status = 'failed', error_text = 'manager closed', finished_at = ?
        WHERE status IN ('queued','delivering','working','permission')
        AND id IN (SELECT dispatch_id FROM group_dispatch_state WHERE owner = ?)`, time.Now().UnixMilli(), s.owner)
	return errors.Join(err, s.db.Close())
}

// Recover handles legacy rows and work abandoned by previous processes.
// Sharing a project database between live managers must not invalidate their turns.
func (s *Store) Recover() error { return s.RecoverWithLiveness(nil) }

func (s *Store) RecoverWithLiveness(alive func(int) bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`SELECT d.id, COALESCE(st.pid,0) FROM group_dispatches d
        LEFT JOIN group_dispatch_state st ON st.dispatch_id = d.id
        WHERE d.status IN ('queued','delivering','working','permission')`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var stale []string
	for rows.Next() {
		var id string
		var pid int
		if err := rows.Scan(&id, &pid); err != nil {
			return err
		}
		if pid == os.Getpid() || (pid > 0 && alive != nil && alive(pid)) {
			continue
		}
		stale = append(stale, id)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range stale {
		if _, err := s.db.Exec(`UPDATE group_dispatches SET status='failed', error_text='daemon restarted', finished_at=?
            WHERE id=? AND status IN ('queued','delivering','working','permission')`, time.Now().UnixMilli(), id); err != nil {
			return err
		}
	}
	return nil
}

func scanGroup(row interface{ Scan(...any) error }) (Group, error) {
	var g Group
	var policyRaw, pendingRaw []byte
	var pausedInt, archivedInt int
	var createdMs, updatedMs int64
	if err := row.Scan(
		&g.ID, &g.Name, &g.Topic, &g.WorkspaceID, &policyRaw,
		&g.LoopGuard.ConsecutiveHops, &pausedInt, &g.LoopGuard.PauseReason, &pendingRaw,
		&archivedInt, &createdMs, &updatedMs,
	); err != nil {
		return Group{}, err
	}
	g.LoopGuard.Paused = pausedInt != 0
	g.Archived = archivedInt != 0
	g.CreatedAt = time.UnixMilli(createdMs)
	g.UpdatedAt = time.UnixMilli(updatedMs)
	g.Policy = DefaultPolicy()
	if len(policyRaw) > 0 {
		_ = json.Unmarshal(policyRaw, &g.Policy)
		g.Policy = g.Policy.Normalize()
	}
	if len(pendingRaw) > 0 {
		_ = json.Unmarshal(pendingRaw, &g.LoopGuard.Pending)
	}
	return g, nil
}

const groupSelectCols = `id, name, topic, workspace_id, policy_json,
	consecutive_hops, loop_paused, loop_pause_reason, pending_json,
	archived, created_at, updated_at`

func (s *Store) getGroupLocked(tx *sql.Tx, ref string) (Group, error) {
	r := strings.TrimSpace(ref)
	if r == "" {
		return Group{}, ErrGroupNotFound
	}
	normName := NormalizeGroupName(r)
	var row *sql.Row
	if tx != nil {
		row = tx.QueryRow(`SELECT `+groupSelectCols+` FROM groups WHERE id = ? OR name = ? LIMIT 1`, r, normName)
	} else {
		row = s.db.QueryRow(`SELECT `+groupSelectCols+` FROM groups WHERE id = ? OR name = ? LIMIT 1`, r, normName)
	}
	g, err := scanGroup(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Group{}, ErrGroupNotFound
	}
	return g, err
}

// CreateGroup creates a new group channel.
func (s *Store) CreateGroup(name, topic string, workspaceID int, policy GroupPolicy) (Group, error) {
	normName := NormalizeGroupName(name)
	if !ValidGroupName(normName) {
		return Group{}, fmt.Errorf("invalid group name %q (use letters, digits, '.', '_', '-')", name)
	}
	topic = strings.TrimSpace(topic)
	if len(topic) > MaxTopicBytes {
		topic = strings.ToValidUTF8(topic[:MaxTopicBytes], "")
	}
	policy = policy.Normalize()
	now := time.Now()
	nowMs := now.UnixMilli()
	g := Group{
		ID:          NewGroupID(),
		Name:        normName,
		Topic:       topic,
		WorkspaceID: workspaceID,
		Policy:      policy,
		CreatedAt:   now,
		UpdatedAt:   now,
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(
		`INSERT INTO groups (`+groupSelectCols+`) VALUES (?, ?, ?, ?, ?, 0, 0, '', '[]', 0, ?, ?)`,
		g.ID, g.Name, g.Topic, g.WorkspaceID, marshalJSONOr(g.Policy, "{}"), nowMs, nowMs,
	)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return Group{}, ErrGroupNameTaken
		}
		return Group{}, err
	}
	s.bumpVersion()
	return g, nil
}

// EnsureDefaultGroup returns the existing "general" group (or first non-archived group),
// creating "general" if no groups exist yet.
func (s *Store) EnsureDefaultGroup(workspaceID int) (Group, error) {
	groups, err := s.ListGroups()
	if err != nil {
		return Group{}, err
	}
	for _, g := range groups {
		if g.Name == DefaultGroupName {
			return g, nil
		}
	}
	if len(groups) > 0 {
		return groups[0], nil
	}
	g, err := s.CreateGroup(DefaultGroupName, "Default agent group channel", workspaceID, DefaultPolicy())
	if errors.Is(err, ErrGroupNameTaken) {
		existing, gerr := s.GetGroup(DefaultGroupName)
		if gerr == nil && !existing.Archived {
			return existing, nil
		}
		for i := 2; i < 1000; i++ {
			candidate := fmt.Sprintf("%s-%d", DefaultGroupName, i)
			alt, aerr := s.CreateGroup(candidate, "Default agent group channel", workspaceID, DefaultPolicy())
			if aerr == nil {
				return alt, nil
			}
			if !errors.Is(aerr, ErrGroupNameTaken) {
				return Group{}, aerr
			}
			if existingAlt, egerr := s.GetGroup(candidate); egerr == nil && !existingAlt.Archived {
				return existingAlt, nil
			}
		}
	}
	return g, err
}

// ListGroups returns all non-archived groups with member and message counts.
func (s *Store) ListGroups() ([]Group, error) {
	return s.ListGroupsWithOptions(false)
}

// GetGroup retrieves a group by ID or name slug.
func (s *Store) GetGroup(ref string) (Group, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, err := s.getGroupLocked(nil, ref)
	if err != nil {
		return Group{}, err
	}
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM group_members WHERE group_id = ?`, g.ID).Scan(&g.MemberCount)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM group_messages WHERE group_id = ?`, g.ID).Scan(&g.MsgCount)
	return g, nil
}

// UpdateGroupTopic updates a group's topic.
func (s *Store) UpdateGroupTopic(ref, topic string) (Group, error) {
	topic = strings.TrimSpace(topic)
	if len(topic) > MaxTopicBytes {
		topic = strings.ToValidUTF8(topic[:MaxTopicBytes], "")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	g, err := s.getGroupLocked(nil, ref)
	if err != nil {
		return Group{}, err
	}
	if g.Archived {
		return Group{}, ErrGroupArchived
	}
	now := time.Now()
	if _, err := s.db.Exec(`UPDATE groups SET topic = ?, updated_at = ? WHERE id = ?`, topic, now.UnixMilli(), g.ID); err != nil {
		return Group{}, err
	}
	g.Topic = topic
	g.UpdatedAt = now
	s.bumpVersion()
	return g, nil
}

// UpdateGroupPolicy updates a group's routing and Loop Guard policy.
func (s *Store) UpdateGroupPolicy(ref string, policy GroupPolicy) (Group, error) {
	policy = policy.Normalize()
	s.mu.Lock()
	defer s.mu.Unlock()
	g, err := s.getGroupLocked(nil, ref)
	if err != nil {
		return Group{}, err
	}
	if g.Archived {
		return Group{}, ErrGroupArchived
	}
	now := time.Now()
	if _, err := s.db.Exec(`UPDATE groups SET policy_json = ?, updated_at = ? WHERE id = ?`, marshalJSONOr(policy, "{}"), now.UnixMilli(), g.ID); err != nil {
		return Group{}, err
	}
	g.Policy = policy
	g.UpdatedAt = now
	s.bumpVersion()
	return g, nil
}

// DeleteGroup permanently deletes a group and cascades members, messages, and dispatches.
func (s *Store) DeleteGroup(ref string) (Group, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, err := s.getGroupLocked(nil, ref)
	if err != nil {
		return Group{}, err
	}
	if _, err := s.db.Exec(`DELETE FROM groups WHERE id = ?`, g.ID); err != nil {
		return Group{}, err
	}
	s.bumpVersion()
	return g, nil
}

const memberSelectCols = `id, group_id, alias, agent_id, display_name, role, source,
	pane_uid, workspace_uid, worktree_mode, managed_hidden,
	provider_override, model_override, reasoning_effort, privilege_mode, last_seen_seq, joined_at`

func scanMember(row interface{ Scan(...any) error }) (Member, error) {
	var m Member
	var hiddenInt int
	var joinedMs int64
	if err := row.Scan(
		&m.ID, &m.GroupID, &m.Alias, &m.AgentID, &m.DisplayName, &m.Role, &m.Source,
		&m.PaneUID, &m.WorkspaceUID, &m.WorktreeMode, &hiddenInt,
		&m.ProviderOverride, &m.ModelOverride, &m.ReasoningEffort, &m.PrivilegeMode, &m.LastSeenSeq, &joinedMs,
	); err != nil {
		return Member{}, err
	}
	m.ManagedHidden = hiddenInt != 0
	m.JoinedAt = time.UnixMilli(joinedMs)
	return m, nil
}

func (s *Store) listMembersLocked(tx *sql.Tx, groupID string) ([]Member, error) {
	var rows *sql.Rows
	var err error
	if tx != nil {
		rows, err = tx.Query(`SELECT `+memberSelectCols+` FROM group_members WHERE group_id = ? ORDER BY joined_at ASC, alias ASC`, groupID)
	} else {
		rows, err = s.db.Query(`SELECT `+memberSelectCols+` FROM group_members WHERE group_id = ? ORDER BY joined_at ASC, alias ASC`, groupID)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Member
	for rows.Next() {
		m, err := scanMember(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ListMembers returns all members in a group ordered by join time.
func (s *Store) ListMembers(groupRef string) ([]Member, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, err := s.getGroupLocked(nil, groupRef)
	if err != nil {
		return nil, err
	}
	return s.listMembersLocked(nil, g.ID)
}

// FindMembersByPaneUID returns all group memberships bound to paneUID.
func (s *Store) FindMembersByPaneUID(paneUID string) ([]Member, error) {
	if strings.TrimSpace(paneUID) == "" {
		return nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`SELECT `+memberSelectCols+` FROM group_members WHERE pane_uid = ? ORDER BY joined_at ASC`, paneUID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Member
	for rows.Next() {
		m, err := scanMember(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// AddMember inserts a member into a group. If autoSuffix is true and the desired
// alias collides, it picks alias-2, alias-3, etc.
func (s *Store) AddMember(m Member, autoSuffix bool) (Member, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, err := s.getGroupLocked(nil, m.GroupID)
	if err != nil {
		return Member{}, err
	}
	if g.Archived {
		return Member{}, ErrGroupArchived
	}
	m.GroupID = g.ID
	if m.ID == "" {
		m.ID = NewMemberID()
	}
	baseAlias := NormalizeAlias(m.Alias)
	if baseAlias == "" {
		baseAlias = SanitizeAlias(m.AgentID)
	}
	if !ValidAlias(baseAlias) {
		return Member{}, fmt.Errorf("invalid alias %q (use letters/digits/._- and avoid reserved words like all, human, system)", m.Alias)
	}
	if m.Source != SourceAttached {
		m.Source = SourceSpawned
	}
	if m.WorktreeMode != WorktreeIsolated {
		m.WorktreeMode = WorktreeShared
	}
	if m.DisplayName == "" {
		m.DisplayName = m.AgentID
	}
	if m.JoinedAt.IsZero() {
		m.JoinedAt = time.Now()
	}

	tx, err := s.db.Begin()
	if err != nil {
		return Member{}, err
	}
	defer func() { _ = tx.Rollback() }()

	existing, err := s.listMembersLocked(tx, g.ID)
	if err != nil {
		return Member{}, err
	}
	taken := make(map[string]bool, len(existing))
	for _, em := range existing {
		if m.PaneUID != "" && em.PaneUID == m.PaneUID {
			return Member{}, fmt.Errorf("pane already joined as @%s", em.Alias)
		}
		taken[NormalizeAlias(em.Alias)] = true
	}
	alias := baseAlias
	if taken[alias] {
		if !autoSuffix {
			return Member{}, fmt.Errorf("%w: @%s", ErrAliasTaken, alias)
		}
		found := false
		for i := 2; i <= 99; i++ {
			suf := fmt.Sprintf("-%d", i)
			cand := baseAlias
			if len(cand)+len(suf) > 32 {
				cand = strings.TrimRight(cand[:32-len(suf)], "-")
			}
			cand += suf
			if !taken[cand] && ValidAlias(cand) {
				alias = cand
				found = true
				break
			}
		}
		if !found {
			return Member{}, fmt.Errorf("%w: @%s", ErrAliasTaken, baseAlias)
		}
	}
	m.Alias = alias

	// Initialize LastSeenSeq to current latest message so newly added members
	// don't inherit unbounded old history unless explicitly read.
	var maxSeq int64
	if err := tx.QueryRow(`SELECT COALESCE(MAX(group_seq), 0) FROM group_messages WHERE group_id = ?`, g.ID).Scan(&maxSeq); err != nil {
		return Member{}, err
	}
	if m.LastSeenSeq == 0 {
		m.LastSeenSeq = maxSeq
	}

	hiddenInt := 0
	if m.ManagedHidden {
		hiddenInt = 1
	}
	if _, err := tx.Exec(
		`INSERT INTO group_members (`+memberSelectCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		m.ID, m.GroupID, m.Alias, m.AgentID, m.DisplayName, m.Role, m.Source,
		m.PaneUID, m.WorkspaceUID, m.WorktreeMode, hiddenInt,
		m.ProviderOverride, m.ModelOverride, m.ReasoningEffort, m.PrivilegeMode, m.LastSeenSeq, m.JoinedAt.UnixMilli(),
	); err != nil {
		return Member{}, err
	}
	if _, err := tx.Exec(`INSERT INTO group_member_memory(member_id,joined_seq) VALUES (?,?)`, m.ID, maxSeq); err != nil {
		return Member{}, err
	}
	_, _ = tx.Exec(`UPDATE groups SET updated_at = ? WHERE id = ?`, time.Now().UnixMilli(), g.ID)
	if err := tx.Commit(); err != nil {
		return Member{}, err
	}
	s.bumpVersion()
	return m, nil
}

// UpdateMember updates alias, role, source, pane binding, launch overrides, or last seen sequence.
func (s *Store) UpdateMember(groupRef, alias string, fn func(*Member) error) (Member, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, err := s.getGroupLocked(nil, groupRef)
	if err != nil {
		return Member{}, err
	}
	if g.Archived {
		return Member{}, ErrGroupArchived
	}
	norm := NormalizeAlias(alias)
	m, err := scanMember(s.db.QueryRow(`SELECT `+memberSelectCols+` FROM group_members WHERE group_id = ? AND (alias = ? OR id = ?) LIMIT 1`, g.ID, norm, strings.TrimSpace(alias)))
	if errors.Is(err, sql.ErrNoRows) {
		return Member{}, ErrMemberNotFound
	}
	if err != nil {
		return Member{}, err
	}
	oldAlias := m.Alias
	if err := fn(&m); err != nil {
		return Member{}, err
	}
	m.Alias = NormalizeAlias(m.Alias)
	if !ValidAlias(m.Alias) {
		return Member{}, fmt.Errorf("invalid alias %q", m.Alias)
	}
	hiddenInt := 0
	if m.ManagedHidden {
		hiddenInt = 1
	}
	if _, err := s.db.Exec(
		`UPDATE group_members
		 SET alias = ?, display_name = ?, role = ?, source = ?, pane_uid = ?, workspace_uid = ?,
		     worktree_mode = ?, managed_hidden = ?, provider_override = ?, model_override = ?, reasoning_effort = ?, privilege_mode = ?, last_seen_seq = ?
		 WHERE id = ?`,
		m.Alias, m.DisplayName, m.Role, m.Source, m.PaneUID, m.WorkspaceUID,
		m.WorktreeMode, hiddenInt, m.ProviderOverride, m.ModelOverride, m.ReasoningEffort, m.PrivilegeMode, m.LastSeenSeq, m.ID,
	); err != nil {
		if m.Alias != oldAlias && strings.Contains(strings.ToLower(err.Error()), "unique") {
			return Member{}, fmt.Errorf("%w: @%s", ErrAliasTaken, m.Alias)
		}
		return Member{}, err
	}
	s.bumpVersion()
	return m, nil
}

const advanceMemberCursor = `UPDATE group_members SET last_seen_seq = MAX(last_seen_seq, ?) WHERE id = ? AND pane_uid = ?`

// UpdateMemberLastSeen advances member.last_seen_seq monotonically.
func (s *Store) UpdateMemberLastSeen(memberID, paneUID string, seq int64) error {
	if memberID == "" || seq <= 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(advanceMemberCursor, seq, memberID, paneUID)
	return err
}

// RemoveMember removes a member and cancels its outstanding work atomically.
func (s *Store) RemoveMember(groupRef, alias string) (Member, error) {
	r, err := s.stopDispatches(groupRef, "", alias, "", "", true, memberStopRemove)
	return r.Member, err
}

type memberStopMode uint8

const (
	memberStopKeep memberStopMode = iota
	memberStopDetach
	memberStopRemove
)

// StopResult carries the resolved identities so the runtime can also cancel
// native turns which have already posted their answer.
type StopResult struct {
	GroupID    string
	Root       int64
	Member     Member
	Dispatches []Dispatch
	WasWorking map[string]bool
}

func (s *Store) stopDispatches(groupRef, ref, alias, memberID, matchPaneUID string, discard bool, mode memberStopMode) (StopResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return StopResult{}, err
	}
	defer tx.Rollback()
	g, err := s.getGroupLocked(tx, groupRef)
	if err != nil {
		return StopResult{}, err
	}
	r := StopResult{GroupID: g.ID}
	query := "SELECT " + dispatchSelectCols + " FROM group_dispatches WHERE group_id=? AND status IN (?,?,?,?)"
	args := []any{g.ID, DispatchQueued, DispatchDelivering, DispatchWorking, DispatchPermission}
	if ref != "" {
		if mode != memberStopKeep {
			return StopResult{}, errors.New("member removal requires group scope")
		}
		r.Root, err = s.roundRootTx(tx, g.ID, ref)
		if err != nil {
			return StopResult{}, err
		}
		query += " AND " + roundFilter
		args = append(args, g.ID, g.ID, r.Root)
	}
	if alias != "" || mode != memberStopKeep {
		if memberID != "" {
			r.Member, err = scanMember(tx.QueryRow("SELECT "+memberSelectCols+" FROM group_members WHERE group_id=? AND id=?", g.ID, memberID))
		} else {
			r.Member, err = scanMember(tx.QueryRow("SELECT "+memberSelectCols+" FROM group_members WHERE group_id=? AND (alias=? OR id=?)", g.ID, NormalizeAlias(alias), strings.TrimSpace(alias)))
		}
		if errors.Is(err, sql.ErrNoRows) {
			return StopResult{}, ErrMemberNotFound
		}
		if err != nil {
			return StopResult{}, err
		}
		if mode == memberStopDetach && matchPaneUID != "" && r.Member.PaneUID != matchPaneUID {
			// Guard against a stale pane.closed event arriving after the member
			// has already been rebound to a newly reopened pane.
			return StopResult{}, nil
		}
		query += " AND member_id=?"
		args = append(args, r.Member.ID)
	}
	rows, err := tx.Query(query, args...)
	if err != nil {
		return StopResult{}, err
	}
	defer rows.Close()
	for rows.Next() {
		d, err := scanDispatch(rows)
		if err != nil {
			return StopResult{}, err
		}
		r.Dispatches = append(r.Dispatches, d)
	}
	if err = rows.Err(); err != nil {
		return StopResult{}, err
	}
	errText := "cancelled by user"
	if mode == memberStopDetach {
		errText = "pane closed"
	}
	now := time.Now()
	for i := range r.Dispatches {
		d := &r.Dispatches[i]
		if d.Status == DispatchWorking {
			if r.WasWorking == nil {
				r.WasWorking = map[string]bool{}
			}
			r.WasWorking[d.ID] = true
		}
		d.FinishedAt, d.Status, d.ErrorText = now, DispatchCancelled, errText
		if _, err = tx.Exec("UPDATE group_dispatches SET status=?,error_text=?,finished_at=? WHERE id=?", d.Status, d.ErrorText, now.UnixMilli(), d.ID); err != nil {
			return StopResult{}, err
		}
	}
	if discard && len(g.LoopGuard.Pending) > 0 {
		if err = discardPending(tx, &g, r.Root, r.Member.ID); err != nil {
			return StopResult{}, err
		}
	}
	switch mode {
	case memberStopDetach:
		if _, err = tx.Exec("UPDATE group_members SET pane_uid='' WHERE id=?", r.Member.ID); err != nil {
			return StopResult{}, err
		}
		if _, err = tx.Exec("UPDATE groups SET updated_at=? WHERE id=?", now.UnixMilli(), g.ID); err != nil {
			return StopResult{}, err
		}
		r.Member.PaneUID = ""
	case memberStopRemove:
		if _, err = tx.Exec("DELETE FROM group_members WHERE id=?", r.Member.ID); err != nil {
			return StopResult{}, err
		}
		if _, err = tx.Exec("UPDATE groups SET updated_at=? WHERE id=?", now.UnixMilli(), g.ID); err != nil {
			return StopResult{}, err
		}
	}
	if err = tx.Commit(); err != nil {
		return StopResult{}, err
	}
	s.bumpVersion()
	return r, nil
}

const msgSelectCols = `seq, code, group_id, group_seq, sender_type, sender_alias,
	sender_agent_id, sender_pane_uid, reply_to_seq, reply_to_code,
	mentions_json, attachments_json, body, capture_source, hop_depth, created_at, round_seq, intent`

func scanMessage(row interface{ Scan(...any) error }) (Message, error) {
	var msg Message
	var mentionsRaw, attachRaw []byte
	var createdMs int64
	if err := row.Scan(
		&msg.Seq, &msg.Code, &msg.GroupID, &msg.GroupSeq, &msg.SenderType, &msg.SenderAlias,
		&msg.SenderAgentID, &msg.SenderPaneUID, &msg.ReplyToSeq, &msg.ReplyToCode,
		&mentionsRaw, &attachRaw, &msg.Body, &msg.CaptureSource, &msg.HopDepth, &createdMs, &msg.RoundSeq, &msg.Intent,
	); err != nil {
		return Message{}, err
	}
	msg.CreatedAt = time.UnixMilli(createdMs)
	if len(mentionsRaw) > 0 {
		_ = json.Unmarshal(mentionsRaw, &msg.Mentions)
	}
	if len(attachRaw) > 0 {
		_ = json.Unmarshal(attachRaw, &msg.Attachments)
	}
	return msg, nil
}

func (s *Store) resolveMsgRefLocked(tx *sql.Tx, groupID, ref string) (seq int64, code string, err error) {
	r := strings.TrimSpace(ref)
	if r == "" {
		return 0, "", nil
	}
	if strings.HasPrefix(strings.ToLower(r), "gmsg_") {
		err = tx.QueryRow(`SELECT group_seq, code FROM group_messages WHERE group_id = ? AND code = ? LIMIT 1`, groupID, strings.ToLower(r)).Scan(&seq, &code)
		if errors.Is(err, sql.ErrNoRows) {
			return 0, "", ErrMessageNotFound
		}
		return seq, code, err
	}
	n, perr := strconv.ParseInt(strings.TrimPrefix(r, "#"), 10, 64)
	if perr != nil || n <= 0 {
		return 0, "", ErrMessageNotFound
	}
	err = tx.QueryRow(`SELECT group_seq, code FROM group_messages WHERE group_id = ? AND group_seq = ? LIMIT 1`, groupID, n).Scan(&seq, &code)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", ErrMessageNotFound
	}
	return seq, code, err
}

func (s *Store) appendMessageTx(tx *sql.Tx, msg Message) (Message, error) {
	if msg.Code == "" {
		msg.Code = NewMessageCode()
	}
	if msg.CreatedAt.IsZero() {
		msg.CreatedAt = time.Now()
	}
	var nextSeq int64
	if err := tx.QueryRow(`SELECT COALESCE(MAX(group_seq), 0) + 1 FROM group_messages WHERE group_id = ?`, msg.GroupID).Scan(&nextSeq); err != nil {
		return Message{}, err
	}
	msg.GroupSeq = nextSeq
	msg.RoundSeq = nextSeq
	if msg.ReplyToSeq != 0 {
		if err := tx.QueryRow("SELECT round_seq FROM group_messages WHERE group_id=? AND group_seq=?", msg.GroupID, msg.ReplyToSeq).Scan(&msg.RoundSeq); err != nil {
			return Message{}, err
		}
	}
	res, err := tx.Exec(
		`INSERT INTO group_messages (
			code, group_id, group_seq, sender_type, sender_alias,
			sender_agent_id, sender_pane_uid, reply_to_seq, reply_to_code,
			mentions_json, attachments_json, body, capture_source, hop_depth, created_at, round_seq, intent
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		msg.Code, msg.GroupID, msg.GroupSeq, msg.SenderType, msg.SenderAlias,
		msg.SenderAgentID, msg.SenderPaneUID, msg.ReplyToSeq, msg.ReplyToCode,
		marshalJSONOr(msg.Mentions, "[]"), marshalJSONOr(msg.Attachments, "[]"),
		msg.Body, msg.CaptureSource, msg.HopDepth, msg.CreatedAt.UnixMilli(), msg.RoundSeq, msg.Intent,
	)
	if err != nil {
		return Message{}, err
	}
	msg.Seq, _ = res.LastInsertId()
	if msg.RoundSeq == msg.GroupSeq {
		if _, err := tx.Exec("INSERT INTO group_round_policy SELECT ?, policy_json FROM groups WHERE id=?", msg.Code, msg.GroupID); err != nil {
			return Message{}, err
		}
	}
	_, _ = tx.Exec(`UPDATE groups SET updated_at = ? WHERE id = ?`, msg.CreatedAt.UnixMilli(), msg.GroupID)
	return msg, nil
}

// ListMessages returns messages in ascending group_seq order.
// When sinceSeq == 0 and limit > 0, it returns the latest `limit` messages.
func (s *Store) ListMessages(groupRef string, sinceSeq int64, limit int) ([]Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, err := s.getGroupLocked(nil, groupRef)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	var rows *sql.Rows
	if sinceSeq > 0 {
		rows, err = s.db.Query(
			`SELECT `+msgSelectCols+` FROM group_messages
			 WHERE group_id = ? AND group_seq > ?
			 ORDER BY group_seq ASC LIMIT ?`,
			g.ID, sinceSeq, limit,
		)
	} else {
		rows, err = s.db.Query(
			`SELECT `+msgSelectCols+` FROM (
				SELECT `+msgSelectCols+` FROM group_messages
				WHERE group_id = ?
				ORDER BY group_seq DESC LIMIT ?
			) ORDER BY group_seq ASC`,
			g.ID, limit,
		)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Message
	for rows.Next() {
		msg, err := scanMessage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, msg)
	}
	return out, rows.Err()
}

// GetMessageByRef retrieves a message by code (gmsg_...) or group_seq.
func (s *Store) GetMessageByRef(groupRef, msgRef string) (Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, err := s.getGroupLocked(nil, groupRef)
	if err != nil {
		return Message{}, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return Message{}, err
	}
	defer func() { _ = tx.Rollback() }()
	seq, _, err := s.resolveMsgRefLocked(tx, g.ID, msgRef)
	if err != nil {
		return Message{}, err
	}
	msg, err := scanMessage(tx.QueryRow(`SELECT `+msgSelectCols+` FROM group_messages WHERE group_id = ? AND group_seq = ?`, g.ID, seq))
	if errors.Is(err, sql.ErrNoRows) {
		return Message{}, ErrMessageNotFound
	}
	return msg, err
}

// ClearMessages removes all messages and dispatches in a group and resets loop state.
func (s *Store) ClearMessages(groupRef string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, err := s.getGroupLocked(nil, groupRef)
	if err != nil {
		return err
	}
	if g.Archived {
		return ErrGroupArchived
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`DELETE FROM group_dispatches WHERE group_id = ?`, g.ID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM group_messages WHERE group_id = ?`, g.ID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE group_member_memory SET joined_seq=0,native_session=''
		WHERE member_id IN (SELECT id FROM group_members WHERE group_id=?)`, g.ID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE group_members SET last_seen_seq = 0 WHERE group_id = ?`, g.ID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE groups SET consecutive_hops = 0, loop_paused = 0, loop_pause_reason = '', pending_json = '[]', updated_at = ? WHERE id = ?`, time.Now().UnixMilli(), g.ID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.bumpVersion()
	return nil
}

const dispatchSelectCols = `id, group_id, trigger_msg_seq, trigger_msg_code, member_id,
	member_alias, pane_uid, status, hop_depth, reply_msg_seq, capture_source,
	error_text, created_at, started_at, finished_at`

func scanDispatch(row interface{ Scan(...any) error }) (Dispatch, error) {
	var d Dispatch
	var createdMs, startedMs, finishedMs int64
	if err := row.Scan(
		&d.ID, &d.GroupID, &d.TriggerMsgSeq, &d.TriggerMsgCode, &d.MemberID,
		&d.MemberAlias, &d.PaneUID, &d.Status, &d.HopDepth, &d.ReplyMsgSeq, &d.CaptureSource,
		&d.ErrorText, &createdMs, &startedMs, &finishedMs,
	); err != nil {
		return Dispatch{}, err
	}
	if createdMs > 0 {
		d.CreatedAt = time.UnixMilli(createdMs)
	}
	if startedMs > 0 {
		d.StartedAt = time.UnixMilli(startedMs)
	}
	if finishedMs > 0 {
		d.FinishedAt = time.UnixMilli(finishedMs)
	}
	return d, nil
}

func (s *Store) insertDispatchTx(tx *sql.Tx, d Dispatch, hopLimit int) (Dispatch, error) {
	if d.ID == "" {
		d.ID = NewDispatchID()
	}
	if d.Status == "" {
		d.Status = DispatchQueued
	}
	if d.CreatedAt.IsZero() {
		d.CreatedAt = time.Now()
	}
	var startedMs, finishedMs int64
	if !d.StartedAt.IsZero() {
		startedMs = d.StartedAt.UnixMilli()
	}
	if !d.FinishedAt.IsZero() {
		finishedMs = d.FinishedAt.UnixMilli()
	}
	if _, err := tx.Exec(
		`INSERT INTO group_dispatches (`+dispatchSelectCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		d.ID, d.GroupID, d.TriggerMsgSeq, d.TriggerMsgCode, d.MemberID,
		d.MemberAlias, d.PaneUID, d.Status, d.HopDepth, d.ReplyMsgSeq, d.CaptureSource,
		d.ErrorText, d.CreatedAt.UnixMilli(), startedMs, finishedMs,
	); err != nil {
		return Dispatch{}, err
	}
	if _, err := tx.Exec("INSERT INTO group_dispatch_state(dispatch_id,owner,pid,hop_limit) VALUES (?,?,?,?)", d.ID, s.owner, os.Getpid(), hopLimit); err != nil {
		return Dispatch{}, err
	}
	return d, nil
}

// GetDispatch fetches a dispatch by ID.
func (s *Store) GetDispatch(id string) (Dispatch, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, err := scanDispatch(s.db.QueryRow(`SELECT `+dispatchSelectCols+` FROM group_dispatches WHERE id = ?`, strings.TrimSpace(id)))
	if errors.Is(err, sql.ErrNoRows) {
		return Dispatch{}, ErrDispatchNotFound
	}
	return d, err
}

// ActiveDispatches returns non-terminal dispatches for a group (or all groups if groupRef == "").
func (s *Store) ActiveDispatches(groupRef string) ([]Dispatch, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var rows *sql.Rows
	var err error
	if strings.TrimSpace(groupRef) != "" {
		g, gerr := s.getGroupLocked(nil, groupRef)
		if gerr != nil {
			return nil, gerr
		}
		rows, err = s.db.Query(
			`SELECT `+dispatchSelectCols+` FROM group_dispatches
			 WHERE group_id = ? AND status IN (?, ?, ?, ?)
			 ORDER BY created_at ASC`,
			g.ID, DispatchQueued, DispatchDelivering, DispatchWorking, DispatchPermission,
		)
	} else {
		rows, err = s.db.Query(
			`SELECT `+dispatchSelectCols+` FROM group_dispatches
			 WHERE status IN (?, ?, ?, ?)
			 ORDER BY created_at ASC`,
			DispatchQueued, DispatchDelivering, DispatchWorking, DispatchPermission,
		)
	}
	return readDispatches(rows, err)
}

// DispatchesForMessages returns attempts in insertion order for a contiguous
// message window. Include successful and pending attempts to supersede failures.
func (s *Store) DispatchesForMessages(groupID string, first, last int64) ([]Dispatch, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return readDispatches(s.db.Query(`SELECT `+dispatchSelectCols+` FROM group_dispatches
		WHERE group_id = ? AND trigger_msg_seq BETWEEN ? AND ? ORDER BY rowid`, groupID, first, last))
}

func readDispatches(rows *sql.Rows, err error) ([]Dispatch, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Dispatch
	for rows.Next() {
		d, err := scanDispatch(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// FindActiveDispatchForPane returns the oldest in-flight dispatch targeting paneUID.
func (s *Store) FindActiveDispatchForPane(paneUID string) (Dispatch, bool, error) {
	if strings.TrimSpace(paneUID) == "" {
		return Dispatch{}, false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	d, err := scanDispatch(s.db.QueryRow(
		`SELECT `+dispatchSelectCols+` FROM group_dispatches
		 WHERE pane_uid = ? AND status IN (?, ?, ?, ?)
		 ORDER BY CASE status WHEN 'working' THEN 0 WHEN 'permission' THEN 1 WHEN 'delivering' THEN 2 ELSE 3 END, created_at ASC
		 LIMIT 1`,
		paneUID, DispatchWorking, DispatchPermission, DispatchDelivering, DispatchQueued,
	))
	if errors.Is(err, sql.ErrNoRows) {
		return Dispatch{}, false, nil
	}
	if err != nil {
		return Dispatch{}, false, err
	}
	return d, true, nil
}

// UpdateDispatchStatus updates a non-terminal dispatch's status and timestamps.
func (s *Store) UpdateDispatchStatus(dispatchID, status, errText string) (Dispatch, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	nowMs := now.UnixMilli()
	d, err := scanDispatch(s.db.QueryRow(`SELECT `+dispatchSelectCols+` FROM group_dispatches WHERE id = ?`, dispatchID))
	if errors.Is(err, sql.ErrNoRows) {
		return Dispatch{}, false, ErrDispatchNotFound
	}
	if err != nil {
		return Dispatch{}, false, err
	}
	if IsTerminalDispatchStatus(d.Status) {
		return d, false, nil
	}
	var startedMs, finishedMs int64
	if !d.StartedAt.IsZero() {
		startedMs = d.StartedAt.UnixMilli()
	}
	if (status == DispatchDelivering || status == DispatchWorking || status == DispatchPermission) && startedMs == 0 {
		startedMs = nowMs
		d.StartedAt = now
	}
	if IsTerminalDispatchStatus(status) {
		finishedMs = nowMs
		d.FinishedAt = now
	}
	res, err := s.db.Exec(
		`UPDATE group_dispatches
		 SET status = ?, error_text = ?, started_at = ?, finished_at = ?
		 WHERE id = ? AND status IN (?, ?, ?, ?)`,
		status, errText, startedMs, finishedMs, dispatchID,
		DispatchQueued, DispatchDelivering, DispatchWorking, DispatchPermission,
	)
	if err != nil {
		return Dispatch{}, false, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return d, false, nil
	}
	s.bumpVersion()
	d.Status = status
	d.ErrorText = errText
	return d, true, nil
}

// ExportMarkdown renders a group's full conversation log as clean Markdown.
func (s *Store) ExportMarkdown(groupRef string) (string, error) {
	g, err := s.GetGroup(groupRef)
	if err != nil {
		return "", err
	}
	members, err := s.ListMembers(g.ID)
	if err != nil {
		return "", err
	}
	msgs, err := s.allMessages(g.ID)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# #%s\n\n", g.Name)
	if g.Topic != "" {
		fmt.Fprintf(&b, "> %s\n\n", g.Topic)
	}
	if len(members) > 0 {
		b.WriteString("## Members\n\n")
		for _, m := range members {
			line := fmt.Sprintf("- **@%s** (`%s`, %s)", m.Alias, m.AgentID, m.Source)
			if m.Role != "" {
				line += " — " + m.Role
			}
			b.WriteString(line + "\n")
		}
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "## Messages (%d)\n\n", len(msgs))
	for _, msg := range msgs {
		ts := msg.CreatedAt.Local().Format("2006-01-02 15:04:05")
		header := fmt.Sprintf("### %s · %s (`%s`)", ts, msg.SenderAlias, msg.Code)
		header += fmt.Sprintf(" · Round #%d", msg.RoundSeq)
		if msg.Intent != "" {
			header += " · " + msg.Intent
		}
		if msg.CaptureSource != "" && msg.CaptureSource != CaptureHuman && msg.CaptureSource != CaptureSystem {
			header += fmt.Sprintf(" _[%s]_", msg.CaptureSource)
		}
		b.WriteString(header + "\n\n")
		if msg.ReplyToCode != "" {
			fmt.Fprintf(&b, "> Replying to `%s`\n\n", msg.ReplyToCode)
		}
		b.WriteString(msg.Body + "\n\n")
	}
	return b.String(), nil
}

// MemberModels returns a short list of model overrides used by this agent.
func (s *Store) MemberModels(agent string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`SELECT model_override FROM group_members WHERE agent_id=? AND model_override<>'' GROUP BY model_override ORDER BY MAX(joined_at) DESC LIMIT 20`, agent)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
