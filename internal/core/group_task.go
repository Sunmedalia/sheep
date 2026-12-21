package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"dodo/internal/group"
	o "dodo/internal/orchestration"
)

// StartGroupTask records the creation receipt first and links the task back to
// the originating group round so terminal/blocked updates flow back idempotently.
func (m *WorkspaceManager) StartGroupTask(ctx context.Context, id, root string, q o.Request) (o.Response, error) {
	if q.Op != "worker.start" || q.Worktree != "new" || !o.SupportsWorkerAgent(q.Agent) {
		return o.Response{}, errors.New("invalid group worker request")
	}
	eng, err := m.GroupEngine()
	if err != nil {
		return o.Response{}, err
	}
	msg, err := eng.Store().GetMessageByRef(id, root)
	if err != nil {
		return o.Response{}, err
	}
	if g, gerr := eng.Store().GetGroup(msg.GroupID); gerr != nil {
		return o.Response{}, gerr
	} else if g.Archived {
		return o.Response{}, group.ErrGroupArchived
	}
	q.SourceGroupID = msg.GroupID
	q.SourceGroupRootCode = msg.Code
	q.SourceGroupRoundSeq = msg.RoundSeq

	// Hold a guard until the "Created" receipt is posted so a very fast launch
	// failure cannot race ahead of it in the group timeline.
	guardKey := q.ID
	if guardKey == "" {
		if q.RequestID != "" {
			guardKey = "req:" + q.RequestID
		} else {
			q.ID = o.ID("task")
			guardKey = q.ID
		}
	}
	m.holdGroupTaskCreated(guardKey)
	released := false
	release := func() {
		if !released {
			released = true
			m.releaseGroupTaskCreated(guardKey)
			m.signalGroupFeedback()
		}
	}
	defer release()

	out, err := m.Orchestrate(ctx, q)
	if err != nil {
		return out, err
	}
	post := func(status string) error {
		_, err := eng.PostMessage(group.PostInput{GroupRef: msg.GroupID, ReplyToRef: msg.Code, SenderType: group.SenderSystem, Intent: "task", Body: fmt.Sprintf("%s · %s · run %s · task %s. Open /tasks for details.", status, q.Agent, out.RunID, out.TaskID)})
		return err
	}
	if err = post("Created"); err != nil {
		return out, fmt.Errorf("created task %s but could not link it: %w", out.TaskID, err)
	}
	release()

	m.spawnBG(func(ctx context.Context) {
		// Wait up to 3 minutes for a startup receipt. Subsequent terminal and
		// blocked updates are tracked durably by serveGroupFeedback, including
		// across daemon restarts.
		watch, cancel := context.WithTimeout(ctx, 3*time.Minute)
		defer cancel()
		tick := time.NewTicker(500 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-watch.Done():
				if ctx.Err() == nil {
					_ = post("Startup unconfirmed")
				}
				return
			case <-tick.C:
				res, err := m.Orchestrate(watch, o.Request{Op: "task.show", Run: out.RunID, ID: out.TaskID})
				if err != nil || len(res.Tasks) != 1 {
					continue
				}
				status := res.Tasks[0].Status
				switch status {
				case "running":
					_ = post("Started")
				case "succeeded", "failed", "cancelled", "blocked", "unknown":
					// Let the serialized serveGroupFeedback loop post the durable update
					// so feedback cannot race out of order or bypass shutdown ordering.
					m.signalGroupFeedback()
				default:
					continue
				}
				return
			}
		}
	})
	return out, nil
}

func (m *WorkspaceManager) holdGroupTaskCreated(key string) {
	m.orch.mu.Lock()
	if m.orch.pendingCreated == nil {
		m.orch.pendingCreated = make(map[string]int)
	}
	m.orch.pendingCreated[key]++
	m.orch.mu.Unlock()
}

func (m *WorkspaceManager) releaseGroupTaskCreated(key string) {
	m.orch.mu.Lock()
	if m.orch.pendingCreated[key] <= 1 {
		delete(m.orch.pendingCreated, key)
	} else {
		m.orch.pendingCreated[key]--
	}
	m.orch.mu.Unlock()
}

func (m *WorkspaceManager) isGroupTaskPendingCreated(t *o.Task) bool {
	if t == nil {
		return false
	}
	m.orch.mu.Lock()
	defer m.orch.mu.Unlock()
	if len(m.orch.pendingCreated) == 0 {
		return false
	}
	if m.orch.pendingCreated[t.ID] > 0 {
		return true
	}
	if d := t.Current(); d != nil && d.RequestID != "" && m.orch.pendingCreated["req:"+d.RequestID] > 0 {
		return true
	}
	return false
}

func (m *WorkspaceManager) signalGroupFeedback() {
	m.orch.mu.Lock()
	ch := m.orch.feedbackKick
	m.orch.mu.Unlock()
	if ch == nil {
		return
	}
	select {
	case ch <- struct{}{}:
	default:
	}
}

func (m *WorkspaceManager) serveGroupFeedback(ctx context.Context, e *o.Engine) {
	m.orch.mu.Lock()
	kick := m.orch.feedbackKick
	m.orch.mu.Unlock()
	// Flush immediately on startup to recover any group-linked tasks that
	// reached a terminal or blocked state before a daemon restart.
	m.flushGroupFeedback(ctx, e)
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-kick:
			m.flushGroupFeedback(ctx, e)
		case <-tick.C:
			m.flushGroupFeedback(ctx, e)
		}
	}
}

func (m *WorkspaceManager) flushGroupFeedback(ctx context.Context, e *o.Engine) {
	if ctx.Err() != nil || m.closed.Load() {
		return
	}
	candidates, err := e.PendingGroupFeedback()
	if err != nil || len(candidates) == 0 {
		return
	}
	for _, c := range candidates {
		if ctx.Err() != nil || m.closed.Load() {
			return
		}
		if m.isGroupTaskPendingCreated(c.Task) {
			continue
		}
		m.postGroupTaskFeedback(ctx, e, c.RunID, c.Task)
	}
}

func (m *WorkspaceManager) postGroupTaskFeedback(ctx context.Context, e *o.Engine, runID string, snapshot *o.Task) {
	if ctx.Err() != nil || m.closed.Load() || snapshot == nil {
		return
	}
	taskID := snapshot.ID
	eng, err := m.GroupEngine()
	if err != nil {
		return
	}
	// Run expensive git diff --stat BEFORE claiming feedback so a crash/kill
	// during subprocess execution never leaves GroupFeedbackPosted stuck true.
	var preDiffStat string
	var preRoot, preBase string
	if d := snapshot.Current(); d != nil && snapshot.Status != "blocked" && snapshot.Status != "unknown" && d.Root != "" && d.Base != "" {
		preRoot, preBase = d.Root, d.Base
		preDiffStat = workerDiffStat(ctx, d)
	}
	if ctx.Err() != nil || m.closed.Load() {
		return
	}
	t, key, terminal, claimed, err := e.ClaimGroupFeedback(runID, taskID)
	if err != nil || !claimed || t == nil {
		return
	}
	replyTo := strings.TrimSpace(t.SourceGroupRootCode)
	if replyTo == "" && t.SourceGroupRoundSeq > 0 {
		replyTo = fmt.Sprintf("%d", t.SourceGroupRoundSeq)
	}
	diffStat := preDiffStat
	if d := t.Current(); d != nil && t.Status != "blocked" && t.Status != "unknown" && d.Root != "" && d.Base != "" && (d.Root != preRoot || d.Base != preBase) {
		diffStat = workerDiffStat(ctx, d)
	}
	body := m.buildGroupTaskFeedbackBody(runID, t, diffStat)
	// Always post as SenderSystem so feedback never wakes agents automatically.
	_, postErr := eng.PostMessage(group.PostInput{
		GroupRef:   t.SourceGroupID,
		ReplyToRef: replyTo,
		SenderType: group.SenderSystem,
		Intent:     "task",
		Body:       body,
	})
	if postErr != nil {
		if !errors.Is(postErr, group.ErrGroupNotFound) &&
			!errors.Is(postErr, group.ErrMessageNotFound) &&
			!errors.Is(postErr, group.ErrGroupArchived) &&
			!strings.Contains(postErr.Error(), "valid UTF-8") &&
			!strings.Contains(postErr.Error(), "exceeds") {
			_ = e.ReleaseGroupFeedback(runID, taskID, key, terminal)
		}
		return
	}
	m.emitChange()
}

func cleanWorkerFeedbackText(raw string, maxBytes int) string {
	return truncateUTF8(strings.ToValidUTF8(strings.TrimSpace(raw), ""), maxBytes)
}

func (m *WorkspaceManager) buildGroupTaskFeedbackBody(runID string, t *o.Task, diffStat string) string {
	d := t.Current()
	agent := t.Agent
	if agent == "" && d != nil {
		agent = d.Agent
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Worker %s · %s · run %s · task %s", t.Status, agent, runID, t.ID)

	if d != nil {
		var loc []string
		if d.Branch != "" {
			loc = append(loc, "Branch: "+d.Branch)
		}
		if d.Root != "" {
			loc = append(loc, "Worktree: "+d.Root)
		}
		if len(loc) > 0 {
			b.WriteByte('\n')
			b.WriteString(strings.Join(loc, " · "))
		}
	}

	switch t.Status {
	case "blocked":
		if g := t.OpenGate(); g != nil {
			fmt.Fprintf(&b, "\nGate %s: %s", g.ID, cleanWorkerFeedbackText(g.Question, 1500))
			if len(g.Options) > 0 {
				fmt.Fprintf(&b, "\nOptions: %s", cleanWorkerFeedbackText(strings.Join(g.Options, " | "), 500))
			}
		} else if t.Reason == "permission" {
			b.WriteString("\nReason: waiting for permission approval in worker pane")
		} else if reason := strings.TrimSpace(t.Reason); reason != "" {
			fmt.Fprintf(&b, "\nReason: %s", cleanWorkerFeedbackText(reason, 1500))
		}
		b.WriteString("\nOpen /tasks to resolve gate or check worker permissions.")
	case "unknown":
		b.WriteString("\nReason: worker status unknown (process exited or daemon restarted)")
		b.WriteString("\nOpen /tasks to inspect or retry.")
	default:
		if d != nil && d.Result != nil && strings.TrimSpace(d.Result.Summary) != "" {
			fmt.Fprintf(&b, "\nSummary: %s", cleanWorkerFeedbackText(d.Result.Summary, 2000))
		} else if reason := strings.TrimSpace(t.Reason); reason != "" {
			fmt.Fprintf(&b, "\nReason: %s", cleanWorkerFeedbackText(reason, 1500))
		}
		if diffStat != "" {
			b.WriteString("\nDiff stat:\n")
			b.WriteString(cleanWorkerFeedbackText(diffStat, 500))
		}
		b.WriteString("\nOpen /tasks to view diff, or @member to review.")
	}
	return b.String()
}

func workerDiffStat(ctx context.Context, d *o.Dispatch) string {
	if d == nil || d.Root == "" || d.Base == "" {
		return ""
	}
	if _, err := os.Stat(d.Root); err != nil {
		return ""
	}
	gctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	tmp, err := os.MkdirTemp("", "dodo-stat-")
	if err != nil {
		return ""
	}
	defer os.RemoveAll(tmp)
	idx, err := snapshotIndex(gctx, d.Root, d.Base, tmp)
	if err != nil {
		return ""
	}
	out, err := workerGit(gctx, d.Root, idx, nil, "diff", "--cached", "--stat", "--no-ext-diff", "--no-textconv", d.Base, "--")
	if err != nil {
		return ""
	}
	return truncateDiffStat(strings.ToValidUTF8(string(out), ""), 6, 500)
}

func truncateDiffStat(raw string, maxLines, maxBytes int) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	lines := strings.Split(trimmed, "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " \t\r")
	}
	if len(lines) > maxLines && maxLines >= 2 {
		last := lines[len(lines)-1]
		lines = append(lines[:maxLines-2], "...", last)
	}
	return truncateUTF8(strings.Join(lines, "\n"), maxBytes)
}

func truncateUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	if maxBytes <= 3 {
		end := maxBytes
		for end > 0 && !utf8.RuneStart(s[end]) {
			end--
		}
		return s[:end]
	}
	limit := maxBytes - 3
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}
	return s[:limit] + "..."
}
