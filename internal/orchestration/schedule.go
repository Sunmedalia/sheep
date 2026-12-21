package orchestration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// A schedule pins an explicitly enabled workflow, never reloading changed
// project files in the background.
type Schedule struct {
	ID       string        `json:"id"`
	Every    time.Duration `json:"everyNs"`
	Next     time.Time     `json:"next"`
	Workflow *Workflow     `json:"workflow"`
}

func (s *Store) Schedules(ctx context.Context, q Request) (Response, error) {
	var out Response
	switch q.Op {
	case "workflow.schedule":
		if q.Workflow == nil || q.Every < time.Minute {
			return out, errors.New("workflow and --every >= 1m required")
		}
		if err := q.Workflow.apply(&Run{Limit: 3}); err != nil {
			return out, err
		}
		rec := Schedule{ID: ID("schedule"), Every: q.Every, Next: time.Now().Add(q.Every).UTC(), Workflow: q.Workflow}
		b, _ := json.Marshal(rec.Workflow)
		_, err := s.db.ExecContext(ctx, "INSERT INTO schedules VALUES(?,?,?,?)", rec.ID, rec.Every, rec.Next.UnixMilli(), b)
		out.Schedules = []Schedule{rec}
		return out, err
	case "workflow.unschedule":
		_, err := s.db.ExecContext(ctx, "DELETE FROM schedules WHERE id=?", q.ID)
		return out, err
	case "workflow.list":
		rows, err := s.db.QueryContext(ctx, "SELECT id,interval_ns,due,spec FROM schedules ORDER BY due")
		if err != nil {
			return out, err
		}
		defer rows.Close()
		for rows.Next() {
			var a Schedule
			var due int64
			var b []byte
			if err = rows.Scan(&a.ID, &a.Every, &due, &b); err != nil {
				return out, err
			}
			a.Next = time.UnixMilli(due).UTC()
			if err = json.Unmarshal(b, &a.Workflow); err != nil {
				return out, err
			}
			out.Schedules = append(out.Schedules, a)
		}
		return out, rows.Err()
	}
	return out, errors.New("unknown schedule operation")
}

func (e *Engine) TickSchedules(ctx context.Context, now time.Time) error {
	out, err := e.Schedules(ctx, Request{Op: "workflow.list"})
	if err != nil {
		return err
	}
	for _, a := range out.Schedules {
		if now.Before(a.Next) {
			break
		}
		started, err := e.tickSchedule(ctx, a, now)
		if err != nil {
			return err
		}
		if started {
			e.Signal()
		}
	}
	return nil
}

// Claim the tick, check earlier runs and persist the next dispatch in one
// transaction. Concurrent ticks and unschedules cannot create an extra run.
func (s *Store) tickSchedule(ctx context.Context, a Schedule, now time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	res, err := tx.Exec("UPDATE schedules SET due=? WHERE id=? AND due=?", now.Add(a.Every).UnixMilli(), a.ID, a.Next.UnixMilli())
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil || n == 0 {
		return false, err
	}
	// Older versions also use scheduleID/due as the request key.
	var busy bool
	key := fmt.Sprintf("%s/%d", a.ID, a.Next.UnixMilli())
	err = tx.QueryRow(`SELECT EXISTS(
 SELECT 1 FROM requests q JOIN runs r ON r.id=json_extract(CAST(q.response AS TEXT),'$.runId')
 WHERE q.id>=? AND q.id<? AND (q.id=? OR
 json_extract(CAST(r.body AS TEXT),'$.status') IN ('pending','running','blocked'))
 )`, a.ID+"/", a.ID+"0", key).Scan(&busy)
	if err != nil {
		return false, err
	}
	if busy {
		return false, tx.Commit()
	}
	req := Request{Op: "workflow.run", RequestID: key, Workflow: a.Workflow}
	r := &Run{ID: ID("run"), Limit: 3}
	if err = a.Workflow.apply(r); err != nil {
		return false, err
	}
	r.schedule(key)
	if err = save(tx, r, req.Op, key); err != nil {
		return false, err
	}
	if err = saveReceipt(tx, req, Response{RunID: r.ID}); err != nil {
		return false, err
	}
	return true, tx.Commit()
}
