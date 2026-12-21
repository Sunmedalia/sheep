package orchestration

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

type Store struct {
	db   *sql.DB
	mu   sync.Mutex
	path string
}

func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	f.Close()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	var version int
	if err = db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version > 2 {
		db.Close()
		return nil, fmt.Errorf("unsupported orchestration database version %d (%v)", version, err)
	}
	migration := ""
	if version < 2 {
		migration = `ALTER TABLE notices ADD COLUMN batch TEXT NOT NULL DEFAULT '';
 CREATE INDEX notices_batch ON notices(batch);
 CREATE TABLE run_refs(kind TEXT,ref TEXT,run TEXT,PRIMARY KEY(kind,ref,run)) WITHOUT ROWID;
 INSERT OR IGNORE INTO run_refs
 SELECT j.key,j.value,r.id FROM runs r,json_tree(CAST(r.body AS TEXT)) j
 WHERE j.key IN ('taskId','dispatchId','workerId','gateId','paneUid');
 `
	}
	_, err = db.Exec(`PRAGMA busy_timeout=5000;
 BEGIN IMMEDIATE;
 CREATE TABLE IF NOT EXISTS runs(id TEXT PRIMARY KEY,body BLOB NOT NULL);
 CREATE INDEX IF NOT EXISTS runs_status ON runs(json_extract(CAST(body AS TEXT), '$.status'));
 CREATE TABLE IF NOT EXISTS requests(id TEXT PRIMARY KEY,hash BLOB,response BLOB);
 CREATE TABLE IF NOT EXISTS events(seq INTEGER PRIMARY KEY,run TEXT,kind TEXT,detail TEXT,stamp INTEGER);
 CREATE TABLE IF NOT EXISTS schedules(id TEXT PRIMARY KEY, interval_ns INTEGER,due INTEGER,spec BLOB);
 CREATE TABLE IF NOT EXISTS notices(seq INTEGER PRIMARY KEY,run TEXT,pane TEXT,body TEXT,due INTEGER,state TEXT);
 CREATE INDEX IF NOT EXISTS notices_state ON notices(state,seq);
 ` + migration + `PRAGMA user_version=2; COMMIT;`)
	if err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db, path: path}, nil
}

func (s *Store) Close() error { return s.db.Close() }
func load(tx *sql.Tx, where string, args ...any) ([]*Run, error) {
	rows, err := tx.Query("SELECT body FROM runs "+where+" ORDER BY rowid DESC", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var runs []*Run
	for rows.Next() {
		var b []byte
		var r Run
		if err = rows.Scan(&b); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(b, &r); err != nil {
			return nil, err
		}
		runs = append(runs, &r)
	}
	return runs, rows.Err()
}

func save(tx *sql.Tx, r *Run, kind, detail string) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if _, err = tx.Exec("INSERT INTO runs VALUES(?,?) ON CONFLICT(id) DO UPDATE SET body=excluded.body", r.ID, b); err != nil {
		return err
	}
	// Task, dispatch and gate identities are append-only, including retries.
	if _, err = tx.Exec(`INSERT OR IGNORE INTO run_refs
 SELECT key,value,? FROM json_tree(CAST(? AS TEXT))
 WHERE key IN ('taskId','dispatchId','workerId','gateId','paneUid')`, r.ID, b); err != nil {
		return err
	}
	_, err = tx.Exec("INSERT INTO events(run,kind,detail,stamp) VALUES(?,?,?,?)", r.ID, kind, detail, time.Now().UnixMilli())
	return err
}

func notify(tx *sql.Tx, r *Run, pane, msg string, delay time.Duration) error {
	if pane == "" {
		return nil
	}
	_, err := tx.Exec("INSERT INTO notices(run,pane,body,due,state) VALUES(?,?,?,?,'pending')", r.ID, pane, msg, time.Now().Add(delay).UnixMilli())
	return err
}

func (s *Store) Recover() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	runs, err := load(tx, activeRuns)
	if err != nil {
		return err
	}
	for _, r := range runs {
		dirty := false
		for _, t := range r.Tasks {
			d := t.Current()
			if d != nil && (d.Status == "running" || d.Status == "dispatching" || d.Status == "blocked") {
				t.Status, d.Status, t.Reason = "unknown", "unknown", "daemon restarted; verify worker before retry"
				if err = notify(tx, r, r.Coordinator, t.ID+" "+t.Reason, 0); err != nil {
					return err
				}
				dirty = true
			}
		}
		if dirty {
			r.schedule("")
			if err = save(tx, r, "recovery", "unconfirmed workers marked unknown"); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

func (s *Store) Do(ctx context.Context, q Request) (Response, error) {
	if q.Op == "run.ack" {
		return Response{}, s.ackNotice(ctx, q.Caller, q.ID)
	}
	original := q
	s.mu.Lock()
	defer s.mu.Unlock()
	var out Response
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	if q.RequestID != "" {
		data, _ := json.Marshal(q)
		hash := sha256.Sum256(data)
		var old, reply []byte
		err = tx.QueryRow("SELECT hash,response FROM requests WHERE id=?", q.RequestID).Scan(&old, &reply)
		if err == nil {
			if string(old) != string(hash[:]) {
				return out, errors.New("request ID conflict")
			}
			err = json.Unmarshal(reply, &out)
			return out, err
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return out, err
		}
	}
	if q.Op == "run.events" {
		return readEvents(tx, q)
	}
	runs, err := requestRuns(tx, q)
	if err != nil {
		return out, err
	}
	var r *Run
	var t *Task
	var d *Dispatch
	var gate *Gate
	runID := q.Run
	if q.Op == "run.show" {
		runID = q.ID
	}
	if q.Op == "run.show" && runID == "" {
		return out, errors.New("run ID required")
	}
	for _, a := range runs {
		if runID != "" && a.ID != runID {
			continue
		}
		if runID != "" {
			r = a
		}
		switch q.Op {
		case "run.active", "run.list", "run.show":
			out.Runs = append(out.Runs, a)
		case "task.list":
			out.Tasks = append(out.Tasks, a.Tasks...)
		}
		for _, b := range a.Tasks {
			if q.ID != "" && b.ID == q.ID && (q.Op == "task.show" || q.Op == "task.retry") {
				if t != nil {
					return out, errors.New("ambiguous task ID, specify --run")
				}
				r, t = a, b
			}
			for _, g := range b.Gates {
				if q.Op == "gate.list" && g.Resolution == "" {
					out.Gates = append(out.Gates, g)
				}
				if q.Op == "gate.resolve" && g.ID == q.ID {
					r, t, d, gate = a, b, b.Current(), g
				}
			}
			for _, c := range b.Attempts {
				if q.Op == "worker.list" {
					out.Workers = append(out.Workers, c)
				}
				if (q.Op == "worker.stop" && c.Worker == q.ID) || ((q.Op == "worker.done" || q.Op == "task.ask") && q.Dispatch != "" && c.ID == q.Dispatch) {
					r, t, d = a, b, c
				}
			}
		}
	}
	if runID != "" && r == nil {
		return out, errors.New("unknown run")
	}
	switch q.Op {
	case "run.active", "run.list", "run.show", "task.list", "worker.list", "gate.list":
		return out, nil
	case "task.show":
		if t == nil {
			return out, errors.New("unknown task")
		}
		out.Tasks = []*Task{t}
		out.RunID = r.ID
		return out, nil
	case "run.create", "worker.start", "task.create", "workflow.run":
		if q.Op == "task.create" && r == nil {
			return out, errors.New("--run required")
		}
		if q.Op == "workflow.run" && q.Workflow == nil {
			return out, errors.New("workflow required")
		}
		if q.Op == "run.create" || q.Op == "workflow.run" {
			r = nil
		}
		if r == nil {
			if q.Limit == 0 {
				q.Limit = 3
			}
			if q.Limit < 1 || q.Limit > 64 {
				return out, errors.New("max parallel must be 1..64")
			}
			if q.Coordinator == "" {
				q.Coordinator = q.Caller
			}
			r = &Run{ID: ID("run"), Title: q.Title, Coordinator: q.Coordinator, Limit: q.Limit}
		}
		if q.Op == "workflow.run" {
			if err = q.Workflow.apply(r); err != nil {
				return out, err
			}
		} else if q.Op != "run.create" {
			t, err = r.add(q)
			if err != nil {
				return out, err
			}
		}
		if r.Title == "" && t != nil {
			r.Title = t.Title
		}
		if err = r.validate(); err != nil {
			return out, err
		}
	case "task.retry":
		if t == nil || !(t.Status == "failed" || t.Status == "cancelled" || t.Status == "unknown") {
			return out, errors.New("retry requires failed, cancelled or verified unknown task")
		}
		if t.openGate() != nil {
			return out, errors.New("resolve gate before retry")
		}
		if q.Agent != "" {
			if !SupportsWorkerAgent(q.Agent) {
				return out, errors.New("unsupported agent")
			}
			t.Agent = q.Agent
		}
		t.Status, t.Reason = "pending", ""
		t.GroupFeedbackPosted, t.GroupFeedbackStatus = false, ""
	case "worker.done", "worker.stop", "task.ask", "gate.resolve":
		if d == nil || t.Current() != d || Terminal(d.Status) {
			if d != nil && q.Op == "worker.done" && d.Pane == q.Caller && q.Caller != "" {
				if _, err = tx.Exec("INSERT INTO events(run,kind,detail,stamp) VALUES(?,?,?,?)", r.ID, "worker.late_report", d.ID+" "+q.Status+" "+q.Summary, time.Now().UnixMilli()); err != nil {
					return out, err
				}
				if err = tx.Commit(); err != nil {
					return out, err
				}
			}

			return out, errors.New("no active matching dispatch")
		}
		if (q.Op == "worker.done" || q.Op == "task.ask") && (q.Caller == "" || q.Caller != d.Pane) {
			return out, errors.New("report from wrong worker pane")
		}
		gate, err = applyDispatch(tx, r, t, d, gate, q)
		if err != nil {
			return out, err
		}
	default:
		return out, fmt.Errorf("unsupported operation %q", q.Op)
	}
	r.schedule(q.RequestID)
	out.RunID = r.ID
	if gate != nil {
		out.Gates = []*Gate{gate}
	}
	if t != nil {
		out.TaskID = t.ID
		out.Tasks = []*Task{t}
		if d == nil {
			d = t.Current()
		}
		if d != nil {
			out.DispatchID = d.ID
			out.WorkerID = d.Worker
		}
	}
	if err = save(tx, r, q.Op, out.TaskID+" "+out.DispatchID); err != nil {
		return out, err
	}
	if err = saveReceipt(tx, original, out); err != nil {
		return out, err
	}
	return out, tx.Commit()
}

func saveReceipt(tx *sql.Tx, q Request, out Response) error {
	if q.RequestID == "" {
		return nil
	}
	data, err := json.Marshal(q)
	if err != nil {
		return err
	}
	hash := sha256.Sum256(data)
	b, err := json.Marshal(out)
	if err != nil {
		return err
	}
	_, err = tx.Exec("INSERT INTO requests VALUES(?,?,?)", q.RequestID, hash[:], b)
	return err
}

func finish(tx *sql.Tx, r *Run, t *Task, d *Dispatch, res Result) error {
	now := time.Now().UTC()
	d.Finished = &now
	d.Result = &res
	d.Status, t.Status, t.Reason = res.Status, res.Status, ""
	for _, g := range t.Gates {
		if g.Resolution == "" {
			g.Resolution = "closed"
		}
	}
	delay := 2 * time.Second
	if res.Status == "failed" {
		delay = 0
		if t.Retries > 0 {
			t.Retries--
			t.Status = "pending"
		}
	}
	return notify(tx, r, r.Coordinator, fmt.Sprintf("%s %s: %.500s", t.ID, res.Status, res.Summary), delay)
}

// SupportsWorkerAgent reports whether a worker can be launched with this agent.
func SupportsWorkerAgent(s string) bool {
	return s == "codex" || s == "claude" || s == "dodo" || s == "sheep" || s == "gemini"
}
func (r *Run) add(q Request) (*Task, error) {
	if q.ID == "" {
		q.ID = ID("task")
	}
	if q.Agent == "" || q.Agent == "sheep" {
		q.Agent = "dodo"
	}
	if q.Spec == "" {
		q.Spec = q.Title
	}
	if q.Title == "" {
		q.Title = fmt.Sprintf("%.80s", q.Spec)
	}
	if q.Worktree == "" {
		q.Worktree = "new"
	}
	if q.Worktree == "existing:" {
		return nil, errors.New("existing worktree requires a workspace")
	}
	if q.Spec == "" || !SupportsWorkerAgent(q.Agent) || r.task(q.ID) != nil || q.Retries < 0 || q.Retries > 10 {
		return nil, errors.New("missing task, invalid agent/retries or duplicate task ID")
	}
	if q.Worktree != "new" && q.Worktree != "new-child" && q.Worktree != "current" && !strings.HasPrefix(q.Worktree, "existing:") {
		return nil, errors.New("invalid worktree mode")
	}
	t := &Task{
		ID:                  q.ID,
		Title:               q.Title,
		Spec:                q.Spec,
		Agent:               q.Agent,
		Depends:             q.Depends,
		Name:                q.Name,
		Worktree:            q.Worktree,
		Retries:             q.Retries,
		Status:              "pending",
		SourceGroupID:       q.SourceGroupID,
		SourceGroupRootCode: q.SourceGroupRootCode,
		SourceGroupRoundSeq: q.SourceGroupRoundSeq,
	}
	r.Tasks = append(r.Tasks, t)
	return t, nil
}

func (s *Store) RecordIntegration(id, root, reason string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var raw []byte
	var r Run
	if err = tx.QueryRow("SELECT body FROM runs WHERE id=?", id).Scan(&raw); err != nil {
		return err
	}
	if err = json.Unmarshal(raw, &r); err != nil {
		return err
	}
	r.Integration, r.Conflict = root, reason
	if err = save(tx, &r, "run.integrate", root+" "+reason); err != nil {
		return err
	}
	return tx.Commit()
}

func readEvents(tx *sql.Tx, q Request) (out Response, err error) {
	rows, e := tx.Query("SELECT seq,run,kind,detail,stamp FROM events WHERE seq>? AND (?='' OR run=?) ORDER BY seq LIMIT 500", q.Since, q.ID, q.ID)
	if e != nil {
		return out, e
	}
	defer rows.Close()
	for rows.Next() {
		var ev Event
		var ms int64
		if e = rows.Scan(&ev.Seq, &ev.Run, &ev.Type, &ev.Detail, &ms); e != nil {
			return out, e
		}
		ev.Time = time.UnixMilli(ms)
		out.Events = append(out.Events, ev)
	}
	return out, rows.Err()
}

func applyDispatch(tx *sql.Tx, r *Run, t *Task, d *Dispatch, gate *Gate, q Request) (*Gate, error) {
	var err error
	switch q.Op {
	case "worker.done", "worker.stop":
		if q.Op == "worker.stop" {
			q.Status = "cancelled"
		} else if q.Status != "succeeded" && q.Status != "failed" {
			return nil, errors.New("expected succeeded or failed")
		}
		if t.openGate() != nil && q.Status == "succeeded" {
			return nil, errors.New("resolve gate first")
		}
		err = finish(tx, r, t, d, Result{q.Status, q.Summary, q.Evidence, q.Artifacts})
	case "task.ask":
		if q.Question == "" || d.Status == "blocked" || t.openGate() != nil {
			return nil, errors.New("question required or already blocked")
		}
		gate = &Gate{ID: ID("gate"), Question: q.Question, Options: q.Options}
		t.Gates = append(t.Gates, gate)
		t.Status, d.Status, t.Reason = "blocked", "blocked", gate.ID
		err = notify(tx, r, r.Coordinator, gate.ID+" "+q.Question, 0)
	case "gate.resolve":
		if q.Choice == "" || t.openGate() != gate {
			return nil, errors.New("invalid gate or choice")
		}
		if len(gate.Options) > 0 {
			var i int
			if _, e := fmt.Sscan(q.Choice, &i); e != nil || i < 1 || i > len(gate.Options) {
				return nil, errors.New("choice must be a 1-based option number")
			}
			q.Choice = gate.Options[i-1]
		}
		gate.Resolution = q.Choice
		if d.Status == "unknown" {
			err = notify(tx, r, r.Coordinator, gate.ID+" resolved; verify worker before retry", 0)
		} else {
			t.Status, d.Status, t.Reason = "running", "running", ""
			err = notify(tx, r, d.Pane, gate.ID+" resolved: "+q.Choice, 0)
		}
	}

	return gate, err
}

const activeRuns = "WHERE json_extract(CAST(body AS TEXT), '$.status') IN ('running','blocked')"

func referencedRuns(tx *sql.Tx, kind, id string) ([]*Run, error) {
	return load(tx, "WHERE id IN (SELECT run FROM run_refs WHERE kind=? AND ref=?)", kind, id)
}

// Restrict decoding to the requested run or matching IDs. Task aliases may
// occur in several runs, so preserve ambiguity checks in the caller.
func requestRuns(tx *sql.Tx, q Request) ([]*Run, error) {
	switch q.Op {
	case "worker.start", "task.create", "workflow.run", "task.retry":
		if q.Caller != "" {
			var worker bool
			if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM run_refs WHERE kind='paneUid' AND ref=?)", q.Caller).Scan(&worker); err != nil {
				return nil, err
			}
			if worker {
				return nil, errors.New("worker delegation disabled")
			}
		}
	}
	if q.Op == "run.show" {
		return load(tx, "WHERE id=?", q.ID)
	}
	if q.Run != "" {
		return load(tx, "WHERE id=?", q.Run)
	}
	switch q.Op {
	case "run.active":
		return load(tx, activeRuns)
	case "task.show", "task.retry":
		return referencedRuns(tx, "taskId", q.ID)
	case "worker.stop":
		return referencedRuns(tx, "workerId", q.ID)
	case "gate.resolve":
		return referencedRuns(tx, "gateId", q.ID)
	case "worker.done", "task.ask":
		return referencedRuns(tx, "dispatchId", q.Dispatch)
	case "run.list", "task.list", "worker.list", "gate.list":
		return load(tx, "")
	}
	return nil, nil
}

// GroupFeedbackCandidate describes a group-linked task whose current terminal
// or blocked state has not yet been posted back to its source group.
type GroupFeedbackCandidate struct {
	RunID    string
	Task     *Task
	Key      string
	Terminal bool
}

// GroupFeedbackState returns the idempotency key and terminality for a task
// status that should be reported back to its source group. ok is false for
// non-group tasks or non-reportable states (pending, ready, dispatching, running).
func GroupFeedbackState(t *Task) (key string, terminal bool, ok bool) {
	if t == nil || t.SourceGroupID == "" {
		return "", false, false
	}
	attempt := 0
	if d := t.Current(); d != nil {
		attempt = d.Attempt
	}
	switch {
	case Terminal(t.Status):
		return fmt.Sprintf("%d:%s", attempt, t.Status), true, true
	case t.Status == "blocked":
		if g := t.openGate(); g != nil {
			return fmt.Sprintf("%d:blocked:%s", attempt, g.ID), false, true
		}
		if reason := strings.TrimSpace(t.Reason); reason != "" {
			return fmt.Sprintf("%d:blocked:%s", attempt, reason), false, true
		}
		return fmt.Sprintf("%d:blocked", attempt), false, true
	case t.Status == "unknown":
		return fmt.Sprintf("%d:unknown", attempt), false, true
	default:
		return "", false, false
	}
}

// PendingGroupFeedback returns all group-linked tasks currently in a terminal
// or blocked state whose feedback has not yet been claimed/posted.
func (s *Store) PendingGroupFeedback() ([]GroupFeedbackCandidate, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	runs, err := load(tx, `WHERE CAST(body AS TEXT) LIKE '%"sourceGroupId":%'`)
	if err != nil {
		return nil, err
	}
	var out []GroupFeedbackCandidate
	for _, r := range runs {
		for _, t := range r.Tasks {
			key, terminal, ok := GroupFeedbackState(t)
			if !ok {
				continue
			}
			if (terminal && t.GroupFeedbackPosted) || t.GroupFeedbackStatus == key {
				continue
			}
			out = append(out, GroupFeedbackCandidate{
				RunID:    r.ID,
				Task:     t,
				Key:      key,
				Terminal: terminal,
			})
		}
	}
	return out, nil
}

// ClaimGroupFeedback atomically marks a task's current feedback state as
// claimed so concurrent watchers or daemon restarts never post duplicates.
// If claimed is true, task is the authoritative snapshot to format and post.
func (s *Store) ClaimGroupFeedback(runID, taskID string) (task *Task, key string, terminal bool, claimed bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return nil, "", false, false, err
	}
	defer tx.Rollback()
	var raw []byte
	var r Run
	if err = tx.QueryRow("SELECT body FROM runs WHERE id=?", runID).Scan(&raw); err != nil {
		return nil, "", false, false, err
	}
	if err = json.Unmarshal(raw, &r); err != nil {
		return nil, "", false, false, err
	}
	t := r.task(taskID)
	if t == nil {
		return nil, "", false, false, nil
	}
	var ok bool
	key, terminal, ok = GroupFeedbackState(t)
	if !ok {
		return nil, "", false, false, nil
	}
	if (terminal && t.GroupFeedbackPosted) || t.GroupFeedbackStatus == key {
		return nil, "", false, false, nil
	}
	t.GroupFeedbackStatus = key
	if terminal {
		t.GroupFeedbackPosted = true
	}
	if err = save(tx, &r, "group.feedback", t.ID+" "+key); err != nil {
		return nil, "", false, false, err
	}
	if err = tx.Commit(); err != nil {
		return nil, "", false, false, err
	}
	return t, key, terminal, true, nil
}

// ReleaseGroupFeedback reverts a claimed feedback marker after a transient
// posting error, leaving it eligible for retry on the next scan or restart.
func (s *Store) ReleaseGroupFeedback(runID, taskID, key string, terminal bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var raw []byte
	var r Run
	if err = tx.QueryRow("SELECT body FROM runs WHERE id=?", runID).Scan(&raw); err != nil {
		return err
	}
	if err = json.Unmarshal(raw, &r); err != nil {
		return err
	}
	t := r.task(taskID)
	if t == nil || t.GroupFeedbackStatus != key {
		return nil
	}
	t.GroupFeedbackStatus = ""
	if terminal {
		t.GroupFeedbackPosted = false
	}
	b, err := json.Marshal(&r)
	if err != nil {
		return err
	}
	if _, err = tx.Exec("UPDATE runs SET body=? WHERE id=?", b, r.ID); err != nil {
		return err
	}
	return tx.Commit()
}
