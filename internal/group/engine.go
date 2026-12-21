package group

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// Runtime decouples the pure-Go group engine from WorkspaceManager PTY/Agent IO.
type Runtime interface {
	EnqueueDispatches(g Group, trigger Message, dispatches []Dispatch)
	OnGroupEvent(evType, groupID, alias, detail, text string)
}

// Engine coordinates group messages, @mention routing, Loop Guard, and atomic
// dispatch settlement.
type Engine struct {
	store *Store
	rt    Runtime
}

// NewEngine creates an Engine backed by store and optional Runtime callbacks.
func NewEngine(store *Store, rt Runtime) *Engine {
	return &Engine{store: store, rt: rt}
}

// Store returns the underlying SQLite store.
func (e *Engine) Store() *Store { return e.store }

func (e *Engine) emit(evType, groupID, alias, detail, text string) {
	if e != nil && e.rt != nil {
		e.rt.OnGroupEvent(evType, groupID, alias, detail, text)
	}
}

func validateBody(raw string) (string, error) {
	if !utf8.ValidString(raw) {
		return "", errors.New("message body must be valid UTF-8")
	}
	body := strings.TrimSpace(raw)
	if body == "" {
		return "", errors.New("message body cannot be empty")
	}
	if len(body) > MaxMessageBytes {
		return "", fmt.Errorf("message body exceeds %d bytes", MaxMessageBytes)
	}
	return body, nil
}

// PostMessage appends a message, parses @mentions/@files, applies Loop Guard,
// and dispatches any triggered members.
func (e *Engine) PostMessage(in PostInput) (PostResult, error) {
	body, err := validateBody(in.Body)
	if err != nil {
		return PostResult{}, err
	}
	senderType := strings.ToLower(strings.TrimSpace(in.SenderType))
	switch senderType {
	case SenderHuman, SenderAgent, SenderSystem:
	default:
		senderType = SenderHuman
	}
	senderAlias := strings.TrimSpace(in.SenderAlias)
	if senderAlias == "" {
		switch senderType {
		case SenderHuman:
			senderAlias = "human"
		case SenderSystem:
			senderAlias = "system"
		default:
			senderAlias = "agent"
		}
	}
	capture := strings.TrimSpace(in.CaptureSource)
	if capture == "" {
		switch senderType {
		case SenderHuman:
			capture = CaptureHuman
		case SenderSystem:
			capture = CaptureSystem
		default:
			capture = CaptureCLIReply
		}
	}

	var result PostResult
	var triggerMsg Message
	var updatedGroup Group
	var createdDispatches []Dispatch
	var noticeMsg *Message

	e.store.mu.Lock()
	tx, err := e.store.db.Begin()
	if err != nil {
		e.store.mu.Unlock()
		return PostResult{}, err
	}
	defer func() { _ = tx.Rollback() }()

	g, err := e.store.getGroupLocked(tx, in.GroupRef)
	if err != nil {
		e.store.mu.Unlock()
		return PostResult{}, err
	}
	if g.Archived {
		e.store.mu.Unlock()
		return PostResult{}, ErrGroupArchived
	}
	members, err := e.store.listMembersLocked(tx, g.ID)
	if err != nil {
		e.store.mu.Unlock()
		return PostResult{}, err
	}
	replySeq, replyCode, err := e.store.resolveMsgRefLocked(tx, g.ID, in.ReplyToRef)
	if err != nil {
		e.store.mu.Unlock()
		return PostResult{}, err
	}

	if replySeq != 0 {
		if err = applyRoundPolicy(tx, &g, replySeq); err != nil {
			e.store.mu.Unlock()
			return PostResult{}, err
		}
	}
	parsed := ParseMentions(body, members, senderAlias)
	targets := parsed.Targets
	if in.Discuss {
		// Only a new operator question can select this one-pass mode.
		if g.Policy.DispatchMode == DispatchModeIndependent {
			e.store.mu.Unlock()
			return PostResult{}, errors.New("discussions require a parallel or sequential group")
		}
		if senderType != SenderHuman || replySeq != 0 || in.Intent != "" || in.ForceIndependent || len(in.Targets) > 0 || in.Target != "" || len(targets) < 2 || len(parsed.UnknownMentions) > 0 {
			e.store.mu.Unlock()
			return PostResult{}, errors.New("start a new discussion with at least two known @members or @all")
		}
		in.Intent = "discuss"
	}
	if len(targets) == 0 && senderType == SenderHuman && (!g.Policy.RequireMention || in.BypassRequireMention) {
		for _, m := range members {
			if NormalizeAlias(m.Alias) != NormalizeAlias(senderAlias) {
				targets = append(targets, m)
			}
		}
	}

	if in.Intent == "decision" {
		targets = nil
	}
	if in.Target != "" {
		targets = nil
		for _, m := range members {
			if m.Alias == NormalizeAlias(in.Target) {
				targets = []Member{m}
				break
			}
		}
		if len(targets) == 0 {
			e.store.mu.Unlock()
			return PostResult{}, ErrMemberNotFound
		}
		parsed.MentionAliases = []string{targets[0].Alias}
	} else if len(in.Targets) > 0 {
		targets = nil
		seen := make(map[string]bool, len(in.Targets))
		var aliases []string
		for _, raw := range in.Targets {
			norm := NormalizeAlias(raw)
			if norm == "" || seen[norm] {
				continue
			}
			var found *Member
			for i := range members {
				if NormalizeAlias(members[i].Alias) == norm {
					found = &members[i]
					break
				}
			}
			if found == nil {
				e.store.mu.Unlock()
				return PostResult{}, fmt.Errorf("%w: @%s", ErrMemberNotFound, norm)
			}
			seen[norm] = true
			targets = append(targets, *found)
			aliases = append(aliases, found.Alias)
		}
		if len(targets) == 0 {
			e.store.mu.Unlock()
			return PostResult{}, ErrMemberNotFound
		}
		parsed.MentionAliases = aliases
	}
	msg, err := e.store.appendMessageTx(tx, Message{
		Intent:        in.Intent,
		GroupID:       g.ID,
		SenderType:    senderType,
		SenderAlias:   senderAlias,
		SenderAgentID: in.SenderAgentID,
		SenderPaneUID: in.SenderPaneUID,
		ReplyToSeq:    replySeq,
		ReplyToCode:   replyCode,
		Mentions:      parsed.MentionAliases,
		Attachments:   parsed.FileRefs,
		Body:          body,
		CaptureSource: capture,
		HopDepth:      in.HopDepth,
	})
	if err != nil {
		e.store.mu.Unlock()
		return PostResult{}, err
	}
	if (in.ForceIndependent || in.Discuss) && msg.RoundSeq == msg.GroupSeq {
		g.Policy.DispatchMode = DispatchModeIndependent
		if in.Discuss {
			g.Policy.DispatchMode = DispatchModeSequential
		}
		g.Policy.AllowAgentMentions = false
		g.Policy.AllowAgentBroadcast = false
		g.Policy.AutoAgentMentions = false
		if _, err := tx.Exec(`UPDATE group_round_policy SET policy_json=? WHERE root_code=?`, marshalJSONOr(g.Policy, "{}"), msg.Code); err != nil {
			e.store.mu.Unlock()
			return PostResult{}, err
		}
	}
	triggerMsg = msg

	// Route targets according to sender type and Loop Guard.
	now := time.Now()
	if senderType == SenderHuman && in.Intent != "decision" {
		if in.retryID != "" {
			if err := checkRetry(tx, msg, targets[0], in.retryID); err != nil {
				e.store.mu.Unlock()
				return PostResult{}, err
			}
		}
		// Test and reserve the summary/critique in the same transaction. Another caller
		// may have added a dispatch since the operator selected the round.
		if in.Intent == "summary" || in.Intent == IntentCritique {
			var busy bool
			err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM group_dispatches WHERE "+roundFilter+" AND status IN (?, ?, ?, ?))",
				g.ID, g.ID, msg.RoundSeq, DispatchQueued, DispatchDelivering, DispatchWorking, DispatchPermission).Scan(&busy)
			if err != nil || busy {
				e.store.mu.Unlock()
				if err != nil {
					return PostResult{}, err
				}
				if in.Intent == IntentCritique {
					return PostResult{}, errors.New("wait for pending replies or stop the round before requesting critique")
				}
				return PostResult{}, errors.New("wait for pending replies or stop the round before summarizing")
			}
			if in.Intent == IntentCritique {
				n, cerr := countInitialReviewersTx(tx, g.ID, msg.RoundSeq, msg.GroupSeq)
				if cerr != nil {
					e.store.mu.Unlock()
					return PostResult{}, cerr
				}
				if n < MinCritiqueResponses {
					e.store.mu.Unlock()
					return PostResult{}, fmt.Errorf("critique requires at least %d initial replies from distinct reviewers (got %d)", MinCritiqueResponses, n)
				}
			}
		}
		if err := checkBudget(tx, g, msg.RoundSeq, len(targets)); err != nil {
			e.store.mu.Unlock()
			return PostResult{}, err
		}
		for _, tgt := range targets {
			d, err := e.store.insertDispatchTx(tx, Dispatch{
				GroupID:        g.ID,
				TriggerMsgSeq:  msg.GroupSeq,
				TriggerMsgCode: msg.Code,
				MemberID:       tgt.ID,
				MemberAlias:    tgt.Alias,
				PaneUID:        tgt.PaneUID,
				Status:         DispatchQueued,
				HopDepth:       0,
				CreatedAt:      now,
			}, g.Policy.MaxAgentHops)
			if err != nil {
				e.store.mu.Unlock()
				return PostResult{}, err
			}
			createdDispatches = append(createdDispatches, d)
		}
	}
	updatedGroup = g

	if err := tx.Commit(); err != nil {
		e.store.mu.Unlock()
		return PostResult{}, err
	}
	e.store.bumpVersion()
	e.store.mu.Unlock()

	result = PostResult{
		Group:           updatedGroup,
		Message:         triggerMsg,
		Dispatches:      createdDispatches,
		LoopPaused:      noticeMsg != nil,
		NoticeMessage:   noticeMsg,
		UnknownMentions: parsed.UnknownMentions,
	}

	e.emit("group.message", updatedGroup.ID, triggerMsg.SenderAlias, triggerMsg.Code, triggerMsg.Body)
	if noticeMsg != nil {
		e.emit("group.loop_paused", updatedGroup.ID, "", updatedGroup.LoopGuard.PauseReason, noticeMsg.Body)
	}
	if len(createdDispatches) > 0 && e.rt != nil {
		e.rt.EnqueueDispatches(updatedGroup, triggerMsg, createdDispatches)
	}
	return result, nil
}

func (e *Engine) routeAgentMentionsTx(tx *sql.Tx, g *Group, msg Message, targets []Member, currentHop, hopLimit int, now time.Time) ([]Dispatch, *Message, error) {
	nextHop := currentHop + 1
	budgetErr := checkBudget(tx, *g, msg.RoundSeq, len(targets))
	if budgetErr != nil && !errors.Is(budgetErr, ErrRoundFull) && !errors.Is(budgetErr, ErrRoundExpired) {
		return nil, nil, budgetErr
	}
	paused := g.LoopGuard.forRound(msg.RoundSeq)
	if paused.Paused || nextHop > hopLimit || budgetErr != nil {
		aliases := make([]string, 0, len(targets))
		var bindings []PendingTarget
		for _, t := range targets {
			bindings = append(bindings, PendingTarget{MemberID: t.ID, PaneUID: t.PaneUID})
			aliases = append(aliases, t.Alias)
		}
		g.LoopGuard.ConsecutiveHops = max(g.LoopGuard.ConsecutiveHops, currentHop)
		g.LoopGuard.Paused = true
		g.LoopGuard.PauseReason = fmt.Sprintf("reached %d consecutive agent-to-agent hops", hopLimit)
		if paused.Paused {
			g.LoopGuard.PauseReason = paused.PauseReason
		}
		if budgetErr != nil {
			g.LoopGuard.PauseReason = budgetErr.Error()
		}
		g.LoopGuard.Pending = append(g.LoopGuard.Pending, PendingTrigger{
			TriggerMsgSeq:  msg.GroupSeq,
			TriggerMsgCode: msg.Code,
			SenderAlias:    msg.SenderAlias,
			TargetAliases:  aliases,
			Targets:        bindings,
			RoundSeq:       msg.RoundSeq,
			Reason:         g.LoopGuard.PauseReason,
			HopDepth:       currentHop,
		})
		if _, err := tx.Exec(
			`UPDATE groups SET consecutive_hops = ?, loop_paused = 1, loop_pause_reason = ?, pending_json = ?, updated_at = ? WHERE id = ?`,
			g.LoopGuard.ConsecutiveHops, g.LoopGuard.PauseReason, marshalJSONOr(g.LoopGuard.Pending, "[]"), now.UnixMilli(), g.ID,
		); err != nil {
			return nil, nil, err
		}
		tagged := make([]string, 0, len(aliases))
		for _, a := range aliases {
			tagged = append(tagged, "@"+a)
		}
		notice, err := e.store.appendMessageTx(tx, Message{
			GroupID:     g.ID,
			SenderType:  SenderSystem,
			SenderAlias: "system",
			ReplyToSeq:  msg.GroupSeq, ReplyToCode: msg.Code,
			Body:          fmt.Sprintf("Loop Guard paused (%s). Pending: %s.", g.LoopGuard.PauseReason, strings.Join(tagged, ", ")),
			CaptureSource: CaptureSystem,
			HopDepth:      currentHop,
			CreatedAt:     now,
		})
		if err != nil {
			return nil, nil, err
		}
		return nil, &notice, nil
	}

	if nextHop > g.LoopGuard.ConsecutiveHops {
		g.LoopGuard.ConsecutiveHops = nextHop
	}
	if _, err := tx.Exec(
		`UPDATE groups SET consecutive_hops = ?, updated_at = ? WHERE id = ?`,
		g.LoopGuard.ConsecutiveHops, now.UnixMilli(), g.ID,
	); err != nil {
		return nil, nil, err
	}
	var dispatches []Dispatch
	for _, tgt := range targets {
		d, err := e.store.insertDispatchTx(tx, Dispatch{
			GroupID:        g.ID,
			TriggerMsgSeq:  msg.GroupSeq,
			TriggerMsgCode: msg.Code,
			MemberID:       tgt.ID,
			MemberAlias:    tgt.Alias,
			PaneUID:        tgt.PaneUID,
			Status:         DispatchQueued,
			HopDepth:       nextHop,
			CreatedAt:      now,
		}, hopLimit)
		if err != nil {
			return nil, nil, err
		}
		dispatches = append(dispatches, d)
	}
	return dispatches, nil, nil
}

func (e *Engine) ContinueLoop(groupRef string, extraHops int) (PostResult, error) {
	return e.ContinueRound(groupRef, "", extraHops)
}

// ContinueRound resumes one discussion. An unqualified resume is only safe
// when there is exactly one paused round.
func (e *Engine) ContinueRound(groupRef, ref string, extraHops int) (PostResult, error) {
	if extraHops <= 0 {
		extraHops = DefaultMaxHops
	}
	extraHops = min(extraHops, MaxAllowedHops)
	type batch struct {
		trigger    Message
		dispatches []Dispatch
	}
	var batches []batch
	var updatedGroup Group
	var noticeMsg Message

	e.store.mu.Lock()
	tx, err := e.store.db.Begin()
	if err != nil {
		e.store.mu.Unlock()
		return PostResult{}, err
	}
	defer func() { _ = tx.Rollback() }()

	g, err := e.store.getGroupLocked(tx, groupRef)
	if err != nil {
		e.store.mu.Unlock()
		return PostResult{}, err
	}
	if g.Archived {
		e.store.mu.Unlock()
		return PostResult{}, ErrGroupArchived
	}
	members, err := e.store.listMembersLocked(tx, g.ID)
	if err != nil {
		e.store.mu.Unlock()
		return PostResult{}, err
	}
	byID := make(map[string]Member, len(members))
	for _, m := range members {
		byID[m.ID] = m
	}
	var root int64
	if ref != "" {
		root, err = e.store.roundRootTx(tx, g.ID, ref)
		if err != nil {
			e.store.mu.Unlock()
			return PostResult{}, err
		}
	} else {
		for _, p := range g.LoopGuard.Pending {
			if root != 0 && p.RoundSeq != root {
				e.store.mu.Unlock()
				return PostResult{}, errors.New("multiple rounds paused; select a round first")
			}
			root = p.RoundSeq
		}
	}
	pending := g.LoopGuard.forRound(root).Pending
	if root == 0 || len(pending) == 0 {
		e.store.mu.Unlock()
		return PostResult{}, errors.New("no pending handoff for this round")
	}
	if err = applyRoundPolicy(tx, &g, root); err != nil {
		e.store.mu.Unlock()
		return PostResult{}, err
	}
	now := time.Now()
	if err = discardPending(tx, &g, root, ""); err != nil {
		e.store.mu.Unlock()
		return PostResult{}, err
	}
	var allDispatches []Dispatch
	for _, p := range pending {
		trig, err := scanMessage(tx.QueryRow(`SELECT `+msgSelectCols+` FROM group_messages WHERE group_id = ? AND group_seq = ?`, g.ID, p.TriggerMsgSeq))
		if err != nil || trig.Code != p.TriggerMsgCode || trig.RoundSeq != root || len(p.Targets) == 0 {
			e.store.mu.Unlock()
			return PostResult{}, errors.New("handoff is stale; send a new request")
		}
		if !g.Policy.AllowAgentMentions || g.Policy.DispatchMode == DispatchModeIndependent {
			e.store.mu.Unlock()
			return PostResult{}, errors.New("handoffs disabled for this group")
		}
		if err := checkBudget(tx, g, trig.RoundSeq, len(p.Targets)); err != nil {
			e.store.mu.Unlock()
			return PostResult{}, err
		}
		var ds []Dispatch
		for _, target := range p.Targets {
			m, ok := byID[target.MemberID]
			if !ok || m.PaneUID != target.PaneUID {
				e.store.mu.Unlock()
				return PostResult{}, errors.New("handoff target changed; send a new request")
			}
			d, err := e.store.insertDispatchTx(tx, Dispatch{
				GroupID:        g.ID,
				TriggerMsgSeq:  trig.GroupSeq,
				TriggerMsgCode: trig.Code,
				MemberID:       m.ID,
				MemberAlias:    m.Alias,
				PaneUID:        m.PaneUID,
				Status:         DispatchQueued,
				HopDepth:       0,
				CreatedAt:      now,
			}, extraHops)
			if err != nil {
				e.store.mu.Unlock()
				return PostResult{}, err
			}
			ds = append(ds, d)
			allDispatches = append(allDispatches, d)
		}
		if len(ds) > 0 {
			batches = append(batches, batch{trigger: trig, dispatches: ds})
		}
	}

	text := fmt.Sprintf("Loop Guard resumed (%d pending dispatch(es), budget %d hops).", len(allDispatches), extraHops)
	noticeMsg, err = e.store.appendMessageTx(tx, Message{
		GroupID:       g.ID,
		SenderType:    SenderSystem,
		SenderAlias:   "system",
		Body:          text,
		ReplyToSeq:    pending[0].TriggerMsgSeq,
		ReplyToCode:   pending[0].TriggerMsgCode,
		CaptureSource: CaptureSystem,
		CreatedAt:     now,
	})
	if err != nil {
		e.store.mu.Unlock()
		return PostResult{}, err
	}
	updatedGroup = g

	if err := tx.Commit(); err != nil {
		e.store.mu.Unlock()
		return PostResult{}, err
	}
	e.store.bumpVersion()
	e.store.mu.Unlock()

	e.emit("group.message", updatedGroup.ID, "system", noticeMsg.Code, noticeMsg.Body)
	if e.rt != nil {
		for _, b := range batches {
			e.rt.EnqueueDispatches(updatedGroup, b.trigger, b.dispatches)
		}
	}
	return PostResult{
		Group:      updatedGroup,
		Message:    noticeMsg,
		Dispatches: allDispatches,
	}, nil
}

// SettleReply atomically settles an active dispatch (if present) and posts the
// agent's reply exactly once. If the specified dispatch was already settled,
// it returns (Message{}, false, nil) so lower-tier capture never double-posts.
func (e *Engine) SettleReply(in SettleInput) (Message, Dispatch, bool, error) {
	body, err := validateBody(in.Body)
	if err != nil {
		return Message{}, Dispatch{}, false, err
	}
	capture := strings.TrimSpace(in.CaptureSource)
	if capture == "" {
		capture = CaptureCLIReply
	}

	var savedMsg Message
	var settledDispatch Dispatch
	var nextDispatches []Dispatch
	var noticeMsg *Message
	var updatedGroup Group
	var hasDispatch bool

	e.store.mu.Lock()
	tx, err := e.store.db.Begin()
	if err != nil {
		e.store.mu.Unlock()
		return Message{}, Dispatch{}, false, err
	}
	defer func() { _ = tx.Rollback() }()

	// Locate target dispatch (explicit ID or oldest active for member/pane).
	var disp Dispatch
	if id := strings.TrimSpace(in.DispatchID); id != "" {
		d, err := scanDispatch(tx.QueryRow(`SELECT `+dispatchSelectCols+` FROM group_dispatches WHERE id = ?`, id))
		if errors.Is(err, sql.ErrNoRows) {
			e.store.mu.Unlock()
			return Message{}, Dispatch{}, false, ErrDispatchNotFound
		}
		if err != nil {
			e.store.mu.Unlock()
			return Message{}, Dispatch{}, false, err
		}
		if (in.MemberID != "" && in.MemberID != d.MemberID) || (in.PaneUID != "" && in.PaneUID != d.PaneUID) {
			e.store.mu.Unlock()
			return Message{}, Dispatch{}, false, ErrUnauthorized
		}
		if in.GroupRef != "" {
			claimed, err := e.store.getGroupLocked(tx, in.GroupRef)
			if err != nil || claimed.ID != d.GroupID {
				e.store.mu.Unlock()
				return Message{}, Dispatch{}, false, ErrUnauthorized
			}
		}
		if IsTerminalDispatchStatus(d.Status) {
			// Already settled by a higher-priority tier (e.g. CLI reply before Hook Stop).
			e.store.mu.Unlock()
			return Message{}, d, false, nil
		}
		disp = d
		hasDispatch = true
	}

	groupRef := in.GroupRef
	if hasDispatch {
		groupRef = disp.GroupID
	}
	g, err := e.store.getGroupLocked(tx, groupRef)
	if err != nil {
		e.store.mu.Unlock()
		return Message{}, Dispatch{}, false, err
	}
	if g.Archived {
		e.store.mu.Unlock()
		return Message{}, Dispatch{}, false, ErrGroupArchived
	}
	members, err := e.store.listMembersLocked(tx, g.ID)
	if err != nil {
		e.store.mu.Unlock()
		return Message{}, Dispatch{}, false, err
	}

	var member Member
	foundMember := false
	for _, m := range members {
		if (!hasDispatch || m.ID == disp.MemberID) &&
			(in.MemberID == "" || m.ID == in.MemberID) &&
			(in.MemberAlias == "" || NormalizeAlias(m.Alias) == NormalizeAlias(in.MemberAlias)) &&
			(in.PaneUID == "" || m.PaneUID == in.PaneUID) &&
			(hasDispatch || in.MemberID != "" || in.PaneUID != "") {
			member = m
			foundMember = true
			break
		}
	}
	if !foundMember {
		e.store.mu.Unlock()
		return Message{}, Dispatch{}, false, ErrMemberNotFound
	}

	var replySeq int64
	var replyCode string
	if strings.TrimSpace(in.ReplyToRef) != "" {
		replySeq, replyCode, err = e.store.resolveMsgRefLocked(tx, g.ID, in.ReplyToRef)
		if err != nil || (hasDispatch && replySeq != disp.TriggerMsgSeq) {
			e.store.mu.Unlock()
			return Message{}, Dispatch{}, false, ErrMessageNotFound
		}
	} else if hasDispatch {
		replySeq, replyCode = disp.TriggerMsgSeq, disp.TriggerMsgCode
	}

	now := time.Now()
	if hasDispatch {
		// Conditional atomic transition prevents race double-posting across capture tiers.
		res, err := tx.Exec(
			`UPDATE group_dispatches
			 SET status = ?, capture_source = ?, finished_at = ?
			 WHERE id = ? AND status IN (?, ?, ?, ?)`,
			DispatchReplied, capture, now.UnixMilli(), disp.ID,
			DispatchQueued, DispatchDelivering, DispatchWorking, DispatchPermission,
		)
		if err != nil {
			e.store.mu.Unlock()
			return Message{}, Dispatch{}, false, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			e.store.mu.Unlock()
			return Message{}, disp, false, nil
		}
	}

	if hasDispatch {
		if err = applyRoundPolicy(tx, &g, disp.TriggerMsgSeq); err != nil {
			e.store.mu.Unlock()
			return Message{}, Dispatch{}, false, err
		}
	}
	parsed := ParseMentions(body, members, member.Alias)
	targets, err := handoffTargets(in, members, member, g.Policy, parsed)
	if err != nil {
		e.store.mu.Unlock()
		return Message{}, Dispatch{}, false, err
	}
	if len(targets) > 0 {
		var parentIntent string
		if err := tx.QueryRow("SELECT intent FROM group_messages WHERE code=?", disp.TriggerMsgCode).Scan(&parentIntent); err != nil {
			e.store.mu.Unlock()
			return Message{}, Dispatch{}, false, err
		}
		if parentIntent == "summary" || parentIntent == IntentCritique {
			if len(in.HandoffTo) > 0 {
				e.store.mu.Unlock()
				return Message{}, Dispatch{}, false, fmt.Errorf("%s cannot delegate", parentIntent)
			}
			// Quoting a reviewer in a summary or critique never schedules more work.
			targets = nil
		}
	}
	intent := ""
	if len(targets) > 0 {
		intent = "handoff"
		parsed.MentionAliases = nil
		for _, target := range targets {
			parsed.MentionAliases = append(parsed.MentionAliases, target.Alias)
		}
	}
	savedMsg, err = e.store.appendMessageTx(tx, Message{
		Intent:        intent,
		GroupID:       g.ID,
		SenderType:    SenderAgent,
		SenderAlias:   member.Alias,
		SenderAgentID: member.AgentID,
		SenderPaneUID: member.PaneUID,
		ReplyToSeq:    replySeq,
		ReplyToCode:   replyCode,
		Mentions:      parsed.MentionAliases,
		Attachments:   parsed.FileRefs,
		Body:          body,
		CaptureSource: capture,
		HopDepth:      disp.HopDepth,
		CreatedAt:     now,
	})
	if err != nil {
		e.store.mu.Unlock()
		return Message{}, Dispatch{}, false, err
	}

	if hasDispatch {
		if _, err := tx.Exec(`UPDATE group_dispatches SET reply_msg_seq = ? WHERE id = ?`, savedMsg.GroupSeq, disp.ID); err != nil {
			e.store.mu.Unlock()
			return Message{}, Dispatch{}, false, err
		}
		// Native delivery is asynchronous. Commit the cursor with the reply
		// (including explicit GroupPost), never on queueing or runner failure.
		if capture == CaptureNativeTurn || capture == CaptureNativeTool {
			if _, err := tx.Exec(advanceMemberCursor, disp.TriggerMsgSeq, disp.MemberID, disp.PaneUID); err != nil {
				e.store.mu.Unlock()
				return Message{}, Dispatch{}, false, err
			}
		}
		disp.Status = DispatchReplied
		disp.CaptureSource = capture
		disp.ReplyMsgSeq = savedMsg.GroupSeq
		disp.FinishedAt = now
		settledDispatch = disp
	}

	if len(targets) > 0 {
		var limit int
		if err := tx.QueryRow("SELECT hop_limit FROM group_dispatch_state WHERE dispatch_id=?", disp.ID).Scan(&limit); err != nil {
			e.store.mu.Unlock()
			return Message{}, Dispatch{}, false, err
		}
		nextDispatches, noticeMsg, err = e.routeAgentMentionsTx(tx, &g, savedMsg, targets, disp.HopDepth, limit, now)
		if err != nil {
			e.store.mu.Unlock()
			return Message{}, Dispatch{}, false, err
		}
	}
	updatedGroup = g

	if err := tx.Commit(); err != nil {
		e.store.mu.Unlock()
		return Message{}, Dispatch{}, false, err
	}
	e.store.bumpVersion()
	e.store.mu.Unlock()

	e.emit("group.message", updatedGroup.ID, savedMsg.SenderAlias, savedMsg.Code, savedMsg.Body)
	if hasDispatch {
		e.emit("group.dispatch", updatedGroup.ID, settledDispatch.MemberAlias, settledDispatch.Status, settledDispatch.ID)
	}
	if noticeMsg != nil {
		e.emit("group.loop_paused", updatedGroup.ID, "", updatedGroup.LoopGuard.PauseReason, noticeMsg.Body)
	}
	if len(nextDispatches) > 0 && e.rt != nil {
		e.rt.EnqueueDispatches(updatedGroup, savedMsg, nextDispatches)
	}
	return savedMsg, settledDispatch, true, nil
}

// MarkDispatchStatus transitions an active dispatch and emits group.dispatch.
func (e *Engine) MarkDispatchStatus(dispatchID, status, errText string) (Dispatch, bool, error) {
	d, changed, err := e.store.UpdateDispatchStatus(dispatchID, status, errText)
	if err != nil || !changed {
		return d, changed, err
	}
	e.emit("group.dispatch", d.GroupID, d.MemberAlias, d.Status, d.ErrorText)
	return d, true, nil
}

// CancelDispatches only cancels scheduled work. Operator stops additionally
// discard paused handoffs in their scope.
func (e *Engine) CancelDispatches(groupRef, alias string) ([]Dispatch, error) {
	r, err := e.store.stopDispatches(groupRef, "", alias, "", "", false, memberStopKeep)
	if err == nil {
		e.emitCancelled(r.Dispatches)
	}
	return r.Dispatches, err
}

func (e *Engine) emitCancelled(ds []Dispatch) {
	for _, d := range ds {
		e.emit("group.dispatch", d.GroupID, d.MemberAlias, d.Status, d.ID)
	}
}

func (e *Engine) Stop(groupRef, roundRef, alias string, remove bool) (StopResult, error) {
	mode := memberStopKeep
	if remove {
		mode = memberStopRemove
	}
	r, err := e.store.stopDispatches(groupRef, roundRef, alias, "", "", true, mode)
	if err != nil {
		return StopResult{}, err
	}
	e.emitCancelled(r.Dispatches)
	return r, nil
}

// RemoveMemberByID pins a pending confirmation or pane-close event to the
// original membership even when another agent has taken over its alias.
func (e *Engine) RemoveMemberByID(groupRef, id string) (StopResult, error) {
	if id == "" {
		return StopResult{}, ErrMemberNotFound
	}
	r, err := e.store.stopDispatches(groupRef, "", "", id, "", true, memberStopRemove)
	if err == nil {
		e.emitCancelled(r.Dispatches)
	}
	return r, err
}

// DetachMemberPaneByID clears a closed pane binding while keeping the member
// configuration intact so it can be reopened later. When paneUID is non-empty,
// it verifies the member is still bound to that exact pane to ignore stale events.
func (e *Engine) DetachMemberPaneByID(groupRef, id, paneUID string) (StopResult, error) {
	if id == "" {
		return StopResult{}, ErrMemberNotFound
	}
	r, err := e.store.stopDispatches(groupRef, "", "", id, paneUID, true, memberStopDetach)
	if err == nil && r.Member.ID != "" {
		e.emitCancelled(r.Dispatches)
	}
	return r, err
}
