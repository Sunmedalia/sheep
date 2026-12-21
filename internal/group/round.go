package group

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// A round is the transitive reply tree rooted at one message. Group sequence
// numbers are stable within a group and make compact CLI and TUI references.
type Round struct {
	Mode       string         `json:"mode"`
	LoopGuard  LoopGuardState `json:"loopGuard"`
	Root       int64          `json:"root"`
	Messages   []Message      `json:"messages"`
	Dispatches []Dispatch     `json:"dispatches"`
	Budget     int            `json:"budget"`
	Replied    int            `json:"replied"`
	Active     int            `json:"active"`
	Failed     int            `json:"failed"`
	Deadline   time.Time      `json:"deadline"`
}

const roundFilter = `group_id=? AND trigger_msg_code IN (SELECT code FROM group_messages WHERE group_id=? AND round_seq=?)`

// Freeze the mode and wall-clock deadline at the root. Later policy changes
// can tighten handoff permissions, but cannot grant them retroactively.
// Operators may still adjust the group concurrency cap and invocation budget.
func applyRoundPolicy(tx *sql.Tx, g *Group, seq int64) error {
	var raw []byte
	err := tx.QueryRow(`SELECT p.policy_json FROM group_messages m
	JOIN group_messages root ON root.group_id=m.group_id AND root.group_seq=m.round_seq
	JOIN group_round_policy p ON p.root_code=root.code
	WHERE m.group_id=? AND m.group_seq=?`, g.ID, seq).Scan(&raw)
	if err != nil {
		return err
	}
	initial := DefaultPolicy()
	if err = json.Unmarshal(raw, &initial); err != nil {
		return err
	}
	initial = initial.Normalize()
	p := &g.Policy
	if p.DispatchMode != DispatchModeIndependent {
		p.DispatchMode = initial.DispatchMode
	}
	p.RoundTimeoutSec = initial.RoundTimeoutSec
	p.AllowAgentMentions = p.AllowAgentMentions && initial.AllowAgentMentions
	p.AllowAgentBroadcast = p.AllowAgentBroadcast && initial.AllowAgentBroadcast
	p.AutoAgentMentions = p.AutoAgentMentions && initial.AutoAgentMentions
	return nil
}

func checkBudget(tx *sql.Tx, g Group, root int64, n int) error {
	if n == 0 {
		return nil
	}
	var used int
	var started int64
	if err := tx.QueryRow("SELECT created_at FROM group_messages WHERE group_id=? AND group_seq=?", g.ID, root).Scan(&started); err != nil {
		return err
	}
	if time.Since(time.UnixMilli(started)) >= time.Duration(g.Policy.RoundTimeoutSec)*time.Second {
		return ErrRoundExpired
	}
	if err := tx.QueryRow("SELECT count(*) FROM group_dispatches WHERE "+roundFilter, g.ID, g.ID, root).Scan(&used); err != nil {
		return err
	}
	if used+n > g.Policy.MaxDispatchesPerRound {
		return ErrRoundFull
	}
	return nil
}

var (
	ErrRoundFull    = errors.New("round dispatch limit reached; start a new round or raise the limit")
	ErrRoundExpired = errors.New("round deadline reached; start a new round")
)

func readMessages(rows *sql.Rows, err error) ([]Message, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var msgs []Message
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, err
		}
		msgs = append(msgs, m)
	}
	return msgs, rows.Err()
}

func (s *Store) allMessages(id string) ([]Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return readMessages(s.db.Query("SELECT "+msgSelectCols+" FROM group_messages WHERE group_id=? ORDER BY group_seq", id))
}

func (s *Store) roundRootTx(tx *sql.Tx, id, ref string) (int64, error) {
	var root int64
	var err error
	if ref == "" || ref == "latest" {
		err = tx.QueryRow("SELECT round_seq FROM group_messages WHERE group_id=? AND sender_type='human' ORDER BY group_seq DESC LIMIT 1", id).Scan(&root)
	} else {
		seq, _, e := s.resolveMsgRefLocked(tx, id, ref)
		if e != nil {
			return 0, e
		}
		err = tx.QueryRow("SELECT round_seq FROM group_messages WHERE group_id=? AND group_seq=?", id, seq).Scan(&root)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrMessageNotFound
	}
	return root, err
}

func (l LoopGuardState) forRound(root int64) LoopGuardState {
	var r LoopGuardState
	for _, p := range l.Pending {
		if p.RoundSeq == root {
			r.Paused = true
			r.PauseReason = p.Reason
			r.ConsecutiveHops = max(r.ConsecutiveHops, p.HopDepth)
			r.Pending = append(r.Pending, p)
		}
	}
	return r
}

// discardPending keeps unrelated rounds and recipients intact.
func discardPending(tx *sql.Tx, g *Group, root int64, memberID string) error {
	var keep LoopGuardState
	for _, p := range g.LoopGuard.Pending {
		if root == 0 || p.RoundSeq == root {
			if memberID == "" {
				continue
			}
			// A member-scoped stop cannot identify legacy recipients by alias.
			if len(p.Targets) == 0 {
				keep.Pending = append(keep.Pending, p)
				continue
			}
			var targets []PendingTarget
			var aliases []string
			for i, t := range p.Targets {
				if t.MemberID != memberID {
					targets = append(targets, t)
					if i < len(p.TargetAliases) {
						aliases = append(aliases, p.TargetAliases[i])
					}
				}
			}
			if len(targets) == 0 {
				continue
			}
			p.Targets, p.TargetAliases = targets, aliases
		}
		keep.Pending = append(keep.Pending, p)
	}
	if n := len(keep.Pending); n > 0 {
		keep.Paused = true
		keep.PauseReason = keep.Pending[n-1].Reason
	}
	for _, p := range keep.Pending {
		keep.ConsecutiveHops = max(keep.ConsecutiveHops, p.HopDepth)
	}
	g.LoopGuard = keep
	_, err := tx.Exec(`UPDATE groups SET consecutive_hops=?,loop_paused=?,loop_pause_reason=?,pending_json=?,updated_at=? WHERE id=?`, keep.ConsecutiveHops, keep.Paused, keep.PauseReason, marshalJSONOr(keep.Pending, "[]"), time.Now().UnixMilli(), g.ID)
	return err
}

// Round returns a consistent snapshot by message number/code or the latest
// human-initiated discussion. Interleaved traffic in other rounds is omitted.
func (s *Store) Round(groupRef, ref string) (Round, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return Round{}, err
	}
	defer tx.Rollback()
	g, err := s.getGroupLocked(tx, groupRef)
	if err != nil {
		return Round{}, err
	}
	r := Round{Budget: g.Policy.MaxDispatchesPerRound}
	r.Root, err = s.roundRootTx(tx, g.ID, ref)
	if err != nil {
		return Round{}, err
	}
	r.Messages, err = readMessages(tx.Query("SELECT "+msgSelectCols+" FROM group_messages WHERE group_id=? AND round_seq=? ORDER BY group_seq", g.ID, r.Root))
	if err != nil {
		return Round{}, err
	}
	if len(r.Messages) == 0 {
		return Round{}, ErrMessageNotFound
	}
	if err = applyRoundPolicy(tx, &g, r.Root); err != nil {
		return Round{}, err
	}
	r.Mode = g.Policy.DispatchMode
	r.LoopGuard = g.LoopGuard.forRound(r.Root)
	r.Deadline = r.Messages[0].CreatedAt.Add(time.Duration(g.Policy.RoundTimeoutSec) * time.Second)
	rows, err := tx.Query("SELECT "+dispatchSelectCols+" FROM group_dispatches WHERE "+roundFilter+" ORDER BY created_at,rowid", g.ID, g.ID, r.Root)
	if err != nil {
		return Round{}, err
	}
	defer rows.Close()
	for rows.Next() {
		d, err := scanDispatch(rows)
		if err != nil {
			return Round{}, err
		}
		r.Dispatches = append(r.Dispatches, d)
		switch {
		case d.Status == DispatchReplied:
			r.Replied++
		case IsTerminalDispatchStatus(d.Status):
			r.Failed++
		default:
			r.Active++
			r.LoopGuard.ConsecutiveHops = max(r.LoopGuard.ConsecutiveHops, d.HopDepth)
		}
	}
	return r, rows.Err()
}

func (r Round) Status() string {
	return fmt.Sprintf("Round #%d · %d/%d replied · %d active · %d unsuccessful · budget %d/%d", r.Root, r.Replied, len(r.Dispatches), r.Active, r.Failed, len(r.Dispatches), r.Budget)
}

// Summarize addresses exactly one chosen member and preserves the original round.
func (e *Engine) Summarize(groupRef, ref, alias string) (PostResult, error) {
	r, err := e.store.Round(groupRef, ref)
	if err != nil {
		return PostResult{}, err
	}
	if !ValidAlias(alias) {
		return PostResult{}, ErrMemberNotFound
	}
	target := NormalizeAlias(alias)
	body := fmt.Sprintf("@%s Summarize round #%d. Identify consensus, disagreements, evidence and open decisions. Flag missing answers. Do not delegate or change files.", target, r.Root)
	if len(SplitRoundStages(r, 0).Critiques) > 0 {
		body = fmt.Sprintf("@%s Summarize round #%d across all three council stages (initial reviews, cross-critiques, and final synthesis). Produce: consensus, disagreements, refuted false positives, a P0-P3 prioritized final checklist with evidence locations, and open decisions. Flag missing answers. Do not delegate or change files.", target, r.Root)
	}
	return e.PostMessage(PostInput{GroupRef: groupRef, SenderType: SenderHuman, ReplyToRef: r.Messages[0].Code, Intent: "summary", Target: target, Body: body})
}

// Retry repeats only the original operator's request for one failed member.
// The transaction in PostMessage rejects a stale confirmation or a rebound alias.
func (e *Engine) Retry(dispatchID string) (PostResult, error) {
	d, err := e.store.GetDispatch(dispatchID)
	if err != nil {
		return PostResult{}, err
	}
	m, err := e.store.GetMessageByRef(d.GroupID, d.TriggerMsgCode)
	if err != nil {
		return PostResult{}, err
	}
	if m.SenderType != SenderHuman {
		return PostResult{}, errors.New("start a new request to retry a peer handoff")
	}
	intent := "retry"
	if m.Intent == "summary" || m.Intent == IntentCritique {
		intent = m.Intent
	}
	return e.PostMessage(PostInput{GroupRef: d.GroupID, ReplyToRef: m.Code, Target: d.MemberAlias,
		SenderType: SenderHuman, Intent: intent, Body: m.Body, retryID: d.ID})
}

func checkRetry(tx *sql.Tx, msg Message, member Member, id string) error {
	var lastID, status string
	err := tx.QueryRow("SELECT id,status FROM group_dispatches WHERE "+roundFilter+" AND member_id=? AND pane_uid=? ORDER BY rowid DESC LIMIT 1",
		msg.GroupID, msg.GroupID, msg.RoundSeq, member.ID, member.PaneUID).Scan(&lastID, &status)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if id != lastID || (status != DispatchTimeout && status != DispatchFailed) {
		return errors.New("retry requires the same member and a latest failed or timed-out dispatch")
	}
	return nil
}

// Handoff targets are structured data, never parsed from quoted conversation.
func handoffTargets(in SettleInput, members []Member, self Member, pol GroupPolicy, parsed ParseResult) ([]Member, error) {
	if in.DispatchID == "" || (in.CaptureSource != "" && in.CaptureSource != CaptureCLIReply && in.CaptureSource != CaptureNativeTool) {
		if len(in.HandoffTo) > 0 {
			return nil, ErrUnauthorized
		}
		return nil, nil
	}
	if !pol.AllowAgentMentions || pol.DispatchMode == DispatchModeIndependent {
		if len(in.HandoffTo) > 0 {
			return nil, errors.New("handoffs disabled for this group")
		}
		return nil, nil
	}
	if len(in.HandoffTo) == 0 {
		if pol.AutoAgentMentions && (!parsed.Broadcast || pol.AllowAgentBroadcast) {
			return parsed.Targets, nil
		}
		return nil, nil
	}
	seen := map[string]bool{}
	var targets []Member
	for _, raw := range in.HandoffTo {
		alias := NormalizeAlias(raw)
		all := alias == "all" || alias == "everyone"
		if all && !pol.AllowAgentBroadcast {
			return nil, errors.New("agent broadcasts disabled")
		}
		if !all && (!ValidAlias(alias) || alias == self.Alias || strings.TrimSpace(raw) == "") {
			return nil, fmt.Errorf("invalid handoff target %q", raw)
		}
		found := false
		for _, m := range members {
			if (all || m.Alias == alias) && m.ID != self.ID {
				found = true
				if !seen[m.ID] {
					targets = append(targets, m)
					seen[m.ID] = true
				}
			}
		}
		if !found {
			return nil, fmt.Errorf("%w: @%s", ErrMemberNotFound, alias)
		}
	}
	return targets, nil
}

// ContextMessages freezes independent reviews at the user's prompt. A summary
// replays the selected round even when the reviewer has already seen part of it.
func (s *Store) ContextMessages(id string, self Member, trigger Message, pol GroupPolicy) ([]Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	query := "SELECT " + msgSelectCols + " FROM group_messages WHERE group_id=?"
	args := []any{id}
	switch {
	case trigger.Intent == "summary" || trigger.Intent == IntentCritique:
		query += " AND round_seq=? AND group_seq<?"
		args = append(args, trigger.RoundSeq, trigger.GroupSeq)
	case pol.DispatchMode == DispatchModeIndependent:
		query += " AND group_seq<? AND sender_type='human'"
		args = append(args, trigger.GroupSeq)
		if trigger.ReplyToSeq != 0 {
			query += " AND round_seq=?"
			args = append(args, trigger.RoundSeq)
		}
	default:
		query += " AND ((group_seq<?"
		args = append(args, trigger.GroupSeq)
		if trigger.ReplyToSeq != 0 {
			// Replay the root and the referenced message, plus changes since
			// this pane last answered *this* round. A group-wide read cursor
			// may have advanced past a different, interleaved discussion.
			query += ` AND round_seq=? AND (group_seq IN (?,?) OR group_seq>COALESCE((
                SELECT MAX(d.trigger_msg_seq) FROM group_dispatches d
                JOIN group_messages t ON t.code=d.trigger_msg_code AND t.group_id=d.group_id
                WHERE d.group_id=? AND t.round_seq=? AND d.member_id=? AND d.pane_uid=?
                AND d.status=? AND d.trigger_msg_seq<?),0))`
			args = append(args, trigger.RoundSeq, trigger.RoundSeq, trigger.ReplyToSeq, id, trigger.RoundSeq, self.ID, self.PaneUID, DispatchReplied, trigger.GroupSeq)
			roundSequential := pol.DispatchMode == DispatchModeSequential
			var rawPolicy []byte
			if qerr := s.db.QueryRow(`SELECT p.policy_json FROM group_messages root
				JOIN group_round_policy p ON p.root_code=root.code
				WHERE root.group_id=? AND root.group_seq=?`, id, trigger.RoundSeq).Scan(&rawPolicy); qerr == nil {
				rp := DefaultPolicy()
				if json.Unmarshal(rawPolicy, &rp) == nil {
					roundSequential = rp.Normalize().DispatchMode == DispatchModeSequential
				}
			}
			if roundSequential {
				// Avoid re-sending earlier peer replies this pane already saw in
				// an earlier sequential turn unless explicitly referenced.
				query += ` AND (group_seq=? OR group_seq NOT IN (
                SELECT p.reply_msg_seq FROM group_dispatches p
                JOIN group_dispatches me ON me.group_id=p.group_id AND me.trigger_msg_code=p.trigger_msg_code
                WHERE me.group_id=? AND me.member_id=? AND me.pane_uid=? AND me.status=?
                AND p.status=? AND p.reply_msg_seq>0 AND p.reply_msg_seq<me.reply_msg_seq))`
				args = append(args, trigger.ReplyToSeq, id, self.ID, self.PaneUID, DispatchReplied, DispatchReplied)
			}
		} else if trigger.Intent == "discuss" {
			// A new discussion is self-contained. Include only answers to
			// this request in the sequential branch below.
			query += " AND 0"
		} else {
			query += " AND group_seq>?"
			args = append(args, self.LastSeenSeq)
		}
		query += ")"
		if pol.DispatchMode == DispatchModeSequential {
			// Earlier reviewers' answers belong to this request regardless
			// of whether a different round has advanced our read cursor.
			query += " OR group_seq IN (SELECT reply_msg_seq FROM group_dispatches WHERE group_id=? AND trigger_msg_code=? AND status=?)"
			args = append(args, id, trigger.Code, DispatchReplied)
		}
		query += ")"
	}
	if trigger.ReplyToSeq != 0 && trigger.Intent != "summary" && trigger.Intent != IntentCritique {
		query += " ORDER BY (group_seq=?) DESC, (group_seq=?) DESC, group_seq DESC"
		args = append(args, trigger.ReplyToSeq, trigger.RoundSeq)
	} else {
		query += " ORDER BY group_seq DESC"
	}
	query = "SELECT * FROM (" + query + " LIMIT ?) ORDER BY group_seq"
	return readMessages(s.db.Query(query, append(args, pol.ContextWindowMsgs)...))
}
