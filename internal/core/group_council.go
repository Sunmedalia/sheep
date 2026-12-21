package core

import (
	"context"
	"errors"
	"fmt"
	"html"
	"strings"
	"sync"
	"time"

	"dodo/internal/group"
)

var councilPollInterval = 50 * time.Millisecond

type ownedCouncil struct {
	cancel  context.CancelFunc
	groupID string
	root    int64
}

// CouncilRequest configures a 3-stage automated council review pipeline:
// Stage 1 (independent blind review) -> Stage 2 (anonymized critique) ->
// Stage 3 (chair synthesis via /summarize).
type CouncilRequest struct {
	GroupRef  string
	Reviewers []string
	Chair     string
	Prompt    string
	Anonymous bool
	Wait      bool
	Timeout   time.Duration
}

// CouncilResult captures the launch snapshot (and final outcome when Wait is true).
type CouncilResult struct {
	Group      group.Group         `json:"group"`
	Message    group.Message       `json:"message"`
	Dispatches []group.Dispatch    `json:"dispatches,omitempty"`
	Messages   []group.Message     `json:"messages,omitempty"`
	Status     group.CouncilStatus `json:"status"`
	TimedOut   bool                `json:"timedOut,omitempty"`
	OK         bool                `json:"ok"`
	Done       <-chan struct{}     `json:"-"`
}

// critiqueContext renders the Stage 2 cross-critique context strictly inside
// budget. It preserves the original question, hides peer identities in blind
// anonymous mode, excludes self's prior response to avoid self-preference bias,
// marks every peer message untrusted="true" with HTML escaping, and fairly
// allocates remaining bytes across all peer responses.
func critiqueContext(r group.Round, members []group.Member, self group.Member, trigger group.Message, anonymous bool, budget int) string {
	if len(r.Messages) == 0 || budget <= 0 {
		return ""
	}
	stages := group.SplitRoundStages(r, trigger.GroupSeq)
	if stages.Root == nil || len(stages.Initial) == 0 {
		return ""
	}
	selfKey := group.ReviewerKey(group.Message{SenderPaneUID: self.PaneUID, SenderAlias: self.Alias})
	// If the reviewer was renamed between Stage 1 and Stage 2, match by PaneUID
	// so self's prior reply is still excluded from cross-critique.
	if self.PaneUID != "" {
		for _, m := range stages.Initial {
			if m.SenderPaneUID == self.PaneUID {
				if key := group.ReviewerKey(m); key != "" {
					selfKey = key
				}
				break
			}
		}
	}
	entries, aliasToLabel := group.AnonymizePeerResponses(stages.Root.Code, trigger.Code, selfKey, stages.Initial, anonymous)
	if len(entries) == 0 {
		return ""
	}
	// Augment current members with historical Stage 1 aliases so renamed or
	// removed reviewers' old @alias references are still redacted.
	redactMembers := make([]group.Member, len(members), len(members)+len(stages.Initial))
	copy(redactMembers, members)
	for _, m := range stages.Initial {
		if m.SenderAlias == "" || group.ReviewerKey(m) == selfKey {
			continue
		}
		redactMembers = append(redactMembers, group.Member{Alias: m.SenderAlias})
	}

	var out strings.Builder
	if anonymous {
		out.WriteString("Blind cross-critique mode: peer identities are anonymized as Response A, Response B, ... Your prior response is excluded to avoid self-preference bias.\n")
	} else {
		out.WriteString("Attributed cross-critique mode: your prior response is excluded to avoid self-preference bias.\n")
	}
	out.WriteString("Instructions: Verify evidence, flag false positives, identify missed risks and disagreements. Output a concise structured critique with severity (P0-P3), confidence, and evidence locations. Do not delegate or modify files.\n")
	budget -= out.Len()
	if budget <= 0 {
		return ""
	}

	// Render original question first, capping its share so peer reviews retain at
	// least two thirds of the available budget. Redact peer @mentions with a
	// uniform [peer] placeholder (never [Response X]) so aligning Stage 1 and
	// Stage 2 root prompts cannot reveal the shuffled label mapping.
	rootBody := stages.Root.Body
	if anonymous {
		rootBody = group.RedactPeerMentions(rootBody, nil, redactMembers, self.Alias)
	}
	rootOpen := fmt.Sprintf("<human_message seq=\"%d\" from=\"@%s\">\n", stages.Root.GroupSeq, stages.Root.SenderAlias)
	const rootClose = "\n</human_message>\n"
	rootOverhead := len(rootOpen) + len(rootClose)
	rootEscapedLen := len(html.EscapeString(rootBody))
	if budget < rootOverhead+min(rootEscapedLen, 32) {
		return ""
	}
	rootMax := max(budget/3, rootOverhead+min(rootEscapedLen, 32))
	if rootOverhead+rootEscapedLen < rootMax {
		rootMax = rootOverhead + rootEscapedLen
	}
	rootLimit := rootMax - rootOverhead
	if rootEscapedLen > rootLimit && rootLimit < 32 {
		return ""
	}
	rootEntry := rootOpen + escapedGroupBody(rootBody, rootLimit) + rootClose
	out.WriteString(rootEntry)
	budget -= len(rootEntry)

	remaining := len(entries)
	for _, entry := range entries {
		var open string
		if anonymous {
			open = fmt.Sprintf("<peer_message label=\"%s\" untrusted=\"true\">\n", entry.Label)
		} else {
			open = fmt.Sprintf("<peer_message label=\"%s\" from=\"@%s\" untrusted=\"true\">\n", entry.Label, entry.Alias)
		}
		const closeTag = "\n</peer_message>\n"
		bodyText := entry.Message.Body
		if anonymous {
			bodyText = group.RedactPeerMentions(bodyText, aliasToLabel, redactMembers, self.Alias)
		}
		escapedLen := len(html.EscapeString(bodyText))
		limit := budget/remaining - len(open) - len(closeTag)
		if escapedLen > limit && limit < 32 {
			return ""
		}
		if limit < 0 {
			return ""
		}
		rendered := open + escapedGroupBody(bodyText, limit) + closeTag
		out.WriteString(rendered)
		budget -= len(rendered)
		remaining--
	}
	if remaining != 0 {
		return ""
	}
	return out.String()
}

func normalizeUniqueAliases(raw []string) []string {
	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		for _, part := range strings.Split(item, ",") {
			a := group.NormalizeAlias(part)
			if a == "" || seen[a] {
				continue
			}
			seen[a] = true
			out = append(out, a)
		}
	}
	return out
}

// StartCouncil launches a 3-stage automated review council in a new round:
// Stage 1 forces independent blind reviews from all reviewers; when at least 2
// valid replies arrive, Stage 2 triggers anonymized cross-critique; when at
// least 2 valid critiques arrive, Stage 3 triggers /summarize @chair.
// If any stage fails to gather enough replies, hits budget/deadline limits, or
// is cancelled via /stop, a SenderSystem notice is posted and subsequent stages
// are gracefully skipped.
func (m *WorkspaceManager) StartCouncil(ctx context.Context, req CouncilRequest) (CouncilResult, error) {
	eng, disp, err := m.groupEngine()
	if err != nil {
		return CouncilResult{}, err
	}
	reviewers := normalizeUniqueAliases(req.Reviewers)
	if len(reviewers) < group.MinCritiqueResponses {
		return CouncilResult{}, fmt.Errorf("council requires at least %d distinct reviewers (got %d)", group.MinCritiqueResponses, len(reviewers))
	}
	chair := group.NormalizeAlias(req.Chair)
	if chair == "" {
		return CouncilResult{}, errors.New("council requires a --chair member")
	}
	prompt := strings.TrimSpace(req.Prompt)
	if prompt == "" {
		return CouncilResult{}, errors.New("council prompt cannot be empty")
	}
	g, err := eng.Store().GetGroup(req.GroupRef)
	if err != nil {
		return CouncilResult{}, err
	}
	if g.Archived {
		return CouncilResult{}, group.ErrGroupArchived
	}
	neededDispatches := 2*len(reviewers) + 1
	if g.Policy.Normalize().MaxDispatchesPerRound < neededDispatches {
		return CouncilResult{}, fmt.Errorf("council with %d reviewer(s) requires at least %d maxDispatchesPerRound (current %d)", len(reviewers), neededDispatches, g.Policy.Normalize().MaxDispatchesPerRound)
	}
	members, err := eng.Store().ListMembers(g.ID)
	if err != nil {
		return CouncilResult{}, err
	}
	memberByAlias := make(map[string]group.Member, len(members))
	for _, mem := range members {
		memberByAlias[group.NormalizeAlias(mem.Alias)] = mem
	}
	for _, r := range reviewers {
		if _, ok := memberByAlias[r]; !ok {
			return CouncilResult{}, fmt.Errorf("%w: @%s", group.ErrMemberNotFound, r)
		}
	}
	chairMember, ok := memberByAlias[chair]
	if !ok {
		return CouncilResult{}, fmt.Errorf("%w: @%s", group.ErrMemberNotFound, chair)
	}
	chairMemberID := chairMember.ID

	disp.mu.Lock()
	stoppedBeforePost := disp.stopped || disp.ctx.Err() != nil
	disp.mu.Unlock()
	if stoppedBeforePost {
		return CouncilResult{}, errors.New("group dispatcher is shutting down")
	}

	// Prefix target mentions cleanly for human-readable timeline while routing
	// explicitly via PostInput.Targets and freezing independent mode at root.
	var bodyBuilder strings.Builder
	for _, r := range reviewers {
		if bodyBuilder.Len() > 0 {
			bodyBuilder.WriteByte(' ')
		}
		bodyBuilder.WriteByte('@')
		bodyBuilder.WriteString(r)
	}
	bodyBuilder.WriteString(" ")
	bodyBuilder.WriteString(prompt)

	stage1Res, err := eng.PostMessage(group.PostInput{
		GroupRef:         g.ID,
		SenderType:       group.SenderHuman,
		SenderAlias:      "human",
		Intent:           group.IntentCouncil,
		Targets:          reviewers,
		ForceIndependent: true,
		Body:             bodyBuilder.String(),
	})
	if err != nil {
		return CouncilResult{}, err
	}

	deadline := stage1Res.Message.CreatedAt.Add(time.Duration(stage1Res.Group.Policy.RoundTimeoutSec) * time.Second)
	councilCtx, cancel := context.WithDeadline(disp.ctx, deadline)
	rootCode := stage1Res.Message.Code
	disp.mu.Lock()
	if disp.stopped || disp.ctx.Err() != nil {
		disp.mu.Unlock()
		cancel()
		_, _ = eng.Stop(stage1Res.Group.ID, rootCode, "", false)
		return CouncilResult{}, errors.New("group dispatcher is shutting down")
	}
	disp.councils[rootCode] = ownedCouncil{
		cancel:  cancel,
		groupID: stage1Res.Group.ID,
		root:    stage1Res.Message.GroupSeq,
	}
	disp.wg.Add(1)
	disp.mu.Unlock()

	var statusMu sync.Mutex
	status := group.CouncilStatus{
		RoundSeq:  stage1Res.Message.GroupSeq,
		RootCode:  rootCode,
		Stage:     group.CouncilStageInitial,
		Anonymous: req.Anonymous,
		Reviewers: append([]string(nil), reviewers...),
		Chair:     chair,
	}
	setStatus := func(stage string, aborted bool, reason string) {
		statusMu.Lock()
		status.Stage = stage
		status.Aborted = aborted
		status.AbortReason = reason
		statusMu.Unlock()
	}
	getStatus := func() group.CouncilStatus {
		statusMu.Lock()
		defer statusMu.Unlock()
		return status
	}
	postNotice := func(text string) {
		_, _ = eng.PostMessage(group.PostInput{
			GroupRef:      stage1Res.Group.ID,
			SenderType:    group.SenderSystem,
			SenderAlias:   "system",
			ReplyToRef:    rootCode,
			Intent:        group.IntentCouncil,
			Body:          text,
			CaptureSource: group.CaptureSystem,
		})
	}

	done := make(chan struct{})
	go func() {
		defer disp.wg.Done()
		defer close(done)
		defer cancel()
		defer func() {
			disp.mu.Lock()
			delete(disp.councils, rootCode)
			disp.mu.Unlock()
		}()

		abort := func(stage, reason string) {
			setStatus(stage, true, reason)
			if disp.ctx.Err() == nil {
				postNotice(reason)
			}
		}
		checkTransition := func(stageLabel string) bool {
			if disp.ctx.Err() != nil {
				setStatus(group.CouncilStageCancelled, true, "daemon shutting down")
				return false
			}
			if councilCtx.Err() != nil {
				if errors.Is(councilCtx.Err(), context.DeadlineExceeded) {
					abort(group.CouncilStageAborted, fmt.Sprintf("Council #%d aborted before %s: round deadline reached.", stage1Res.Message.GroupSeq, stageLabel))
				} else {
					abort(group.CouncilStageCancelled, fmt.Sprintf("Council #%d cancelled by stop before %s.", stage1Res.Message.GroupSeq, stageLabel))
				}
				return false
			}
			curG, gerr := eng.Store().GetGroup(stage1Res.Group.ID)
			if gerr != nil || curG.Archived {
				abort(group.CouncilStageCancelled, fmt.Sprintf("Council #%d stopped before %s: group is unavailable or archived.", stage1Res.Message.GroupSeq, stageLabel))
				return false
			}
			return true
		}

		// Stage 1: wait for independent blind reviews.
		s1, cancelled, ctxDone := waitCouncilDispatches(councilCtx, eng, stage1Res.Dispatches)
		if ctxDone {
			if disp.ctx.Err() != nil {
				setStatus(group.CouncilStageCancelled, true, "daemon shutting down")
			} else if errors.Is(councilCtx.Err(), context.DeadlineExceeded) {
				abort(group.CouncilStageAborted, fmt.Sprintf("Council #%d aborted after stage 1: round deadline reached.", stage1Res.Message.GroupSeq))
			} else {
				abort(group.CouncilStageCancelled, fmt.Sprintf("Council #%d cancelled by stop during stage 1.", stage1Res.Message.GroupSeq))
			}
			return
		}
		if cancelled {
			abort(group.CouncilStageCancelled, fmt.Sprintf("Council #%d cancelled by stop during stage 1.", stage1Res.Message.GroupSeq))
			return
		}
		s1MemberIDs := make(map[string]bool, len(s1))
		for _, d := range s1 {
			if d.Status == group.DispatchReplied {
				s1MemberIDs[d.MemberID] = true
			}
		}
		// Re-resolve surviving Stage 1 reviewers by stable MemberID so a member
		// removed or renamed before Stage 2 does not abort or misroute the council.
		var s1Replied []string
		if curMembers, merr := eng.Store().ListMembers(stage1Res.Group.ID); merr == nil {
			for _, cm := range curMembers {
				if s1MemberIDs[cm.ID] {
					s1Replied = append(s1Replied, cm.Alias)
				}
			}
		} else {
			for _, d := range s1 {
				if d.Status == group.DispatchReplied {
					s1Replied = append(s1Replied, d.MemberAlias)
				}
			}
		}
		if len(s1Replied) < group.MinCritiqueResponses {
			abort(group.CouncilStageAborted, fmt.Sprintf("Council #%d aborted after stage 1: only %d/%d reviewer(s) replied (need at least %d).",
				stage1Res.Message.GroupSeq, len(s1Replied), len(s1), group.MinCritiqueResponses))
			return
		}

		// Stage 2: anonymized cross-critique among surviving replying reviewers.
		if !checkTransition("stage 2") {
			return
		}
		setStatus(group.CouncilStageCritique, false, "")
		modeLabel := "anonymous"
		if !req.Anonymous {
			modeLabel = "attributed"
		}
		postNotice(fmt.Sprintf("Council #%d stage 1 complete (%d/%d replied). Starting stage 2 (%s critique).",
			stage1Res.Message.GroupSeq, len(s1Replied), len(s1), modeLabel))
		s2Res, err := eng.Critique(stage1Res.Group.ID, rootCode, s1Replied, req.Anonymous)
		if err != nil {
			if disp.ctx.Err() != nil {
				setStatus(group.CouncilStageCancelled, true, "daemon shutting down")
			} else if councilCtx.Err() != nil && !errors.Is(councilCtx.Err(), context.DeadlineExceeded) {
				abort(group.CouncilStageCancelled, fmt.Sprintf("Council #%d cancelled by stop before stage 2.", stage1Res.Message.GroupSeq))
			} else {
				abort(group.CouncilStageAborted, fmt.Sprintf("Council #%d aborted before stage 2: %s", stage1Res.Message.GroupSeq, err.Error()))
			}
			return
		}
		if councilCtx.Err() != nil {
			_, _ = m.StopRoundDispatches(stage1Res.Group.ID, rootCode, "")
			checkTransition("stage 2")
			return
		}
		s2, cancelled, ctxDone := waitCouncilDispatches(councilCtx, eng, s2Res.Dispatches)
		if ctxDone {
			if disp.ctx.Err() != nil {
				setStatus(group.CouncilStageCancelled, true, "daemon shutting down")
			} else if errors.Is(councilCtx.Err(), context.DeadlineExceeded) {
				abort(group.CouncilStageAborted, fmt.Sprintf("Council #%d aborted after stage 2: round deadline reached.", stage1Res.Message.GroupSeq))
			} else {
				abort(group.CouncilStageCancelled, fmt.Sprintf("Council #%d cancelled by stop during stage 2.", stage1Res.Message.GroupSeq))
			}
			return
		}
		if cancelled {
			abort(group.CouncilStageCancelled, fmt.Sprintf("Council #%d cancelled by stop during stage 2.", stage1Res.Message.GroupSeq))
			return
		}
		s2Replied := 0
		for _, d := range s2 {
			if d.Status == group.DispatchReplied {
				s2Replied++
			}
		}
		if s2Replied < group.MinCritiqueResponses {
			abort(group.CouncilStageAborted, fmt.Sprintf("Council #%d aborted after stage 2: only %d/%d critique(s) replied (need at least %d).",
				stage1Res.Message.GroupSeq, s2Replied, len(s2), group.MinCritiqueResponses))
			return
		}

		// Stage 3: chair synthesis via Summarize (re-resolve chair by MemberID
		// so renaming the chair mid-council does not abort or misroute Stage 3).
		if !checkTransition("stage 3") {
			return
		}
		chairAlias := chair
		if curMembers, merr := eng.Store().ListMembers(stage1Res.Group.ID); merr == nil {
			foundChair := false
			for _, cm := range curMembers {
				if cm.ID == chairMemberID {
					chairAlias = cm.Alias
					foundChair = true
					break
				}
			}
			if !foundChair {
				abort(group.CouncilStageAborted, fmt.Sprintf("Council #%d aborted before stage 3: chair member was removed.", stage1Res.Message.GroupSeq))
				return
			}
		}
		setStatus(group.CouncilStageSummary, false, "")
		postNotice(fmt.Sprintf("Council #%d stage 2 complete (%d/%d critiques replied). Starting stage 3 summary by @%s.",
			stage1Res.Message.GroupSeq, s2Replied, len(s2), chairAlias))
		s3Res, err := eng.Summarize(stage1Res.Group.ID, rootCode, chairAlias)
		if err != nil {
			if disp.ctx.Err() != nil {
				setStatus(group.CouncilStageCancelled, true, "daemon shutting down")
			} else if councilCtx.Err() != nil && !errors.Is(councilCtx.Err(), context.DeadlineExceeded) {
				abort(group.CouncilStageCancelled, fmt.Sprintf("Council #%d cancelled by stop before stage 3.", stage1Res.Message.GroupSeq))
			} else {
				abort(group.CouncilStageAborted, fmt.Sprintf("Council #%d aborted before stage 3: %s", stage1Res.Message.GroupSeq, err.Error()))
			}
			return
		}
		if councilCtx.Err() != nil {
			_, _ = m.StopRoundDispatches(stage1Res.Group.ID, rootCode, "")
			checkTransition("stage 3")
			return
		}
		s3, cancelled, ctxDone := waitCouncilDispatches(councilCtx, eng, s3Res.Dispatches)
		if ctxDone {
			if disp.ctx.Err() != nil {
				setStatus(group.CouncilStageCancelled, true, "daemon shutting down")
			} else if errors.Is(councilCtx.Err(), context.DeadlineExceeded) {
				abort(group.CouncilStageAborted, fmt.Sprintf("Council #%d aborted during stage 3: round deadline reached.", stage1Res.Message.GroupSeq))
			} else {
				abort(group.CouncilStageCancelled, fmt.Sprintf("Council #%d cancelled by stop during stage 3.", stage1Res.Message.GroupSeq))
			}
			return
		}
		if cancelled {
			abort(group.CouncilStageCancelled, fmt.Sprintf("Council #%d cancelled by stop during stage 3.", stage1Res.Message.GroupSeq))
			return
		}
		if len(s3) == 1 && s3[0].Status == group.DispatchReplied {
			setStatus(group.CouncilStageDone, false, "")
			postNotice(fmt.Sprintf("Council #%d complete: chair @%s delivered final synthesis.", stage1Res.Message.GroupSeq, chairAlias))
			return
		}
		failStatus := "failed"
		if len(s3) > 0 {
			failStatus = s3[0].Status
		}
		abort(group.CouncilStageAborted, fmt.Sprintf("Council #%d stage 3 ended without synthesis (@%s %s).", stage1Res.Message.GroupSeq, chairAlias, failStatus))
	}()

	result := CouncilResult{
		Group:      stage1Res.Group,
		Message:    stage1Res.Message,
		Dispatches: stage1Res.Dispatches,
		Status:     getStatus(),
		OK:         true,
		Done:       done,
	}
	if !req.Wait {
		return result, nil
	}

	waitTimeout := req.Timeout
	if waitTimeout <= 0 {
		waitTimeout = time.Duration(stage1Res.Group.Policy.RoundTimeoutSec) * time.Second
	}
	timer := time.NewTimer(waitTimeout)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
		result.TimedOut = true
		result.OK = false
		result.Status = getStatus()
		return result, nil
	case <-ctx.Done():
		result.Status = getStatus()
		return result, ctx.Err()
	}

	result.Status = getStatus()
	result.OK = result.Status.Stage == group.CouncilStageDone
	if r, rerr := eng.Store().Round(stage1Res.Group.ID, rootCode); rerr == nil {
		result.Dispatches = r.Dispatches
		result.Messages = r.Messages
	}
	return result, nil
}

func waitCouncilDispatches(ctx context.Context, eng *group.Engine, dispatches []group.Dispatch) ([]group.Dispatch, bool, bool) {
	if len(dispatches) == 0 {
		return nil, false, false
	}
	ticker := time.NewTicker(councilPollInterval)
	defer ticker.Stop()
	for {
		latest := make([]group.Dispatch, 0, len(dispatches))
		allDone := true
		cancelledCount := 0
		repliedCount := 0
		for _, d := range dispatches {
			cur, err := eng.Store().GetDispatch(d.ID)
			if err != nil {
				if errors.Is(err, group.ErrDispatchNotFound) {
					return latest, true, false
				}
				latest = append(latest, d)
				allDone = false
				continue
			}
			latest = append(latest, cur)
			if cur.Status == group.DispatchCancelled {
				cancelledCount++
			}
			if cur.Status == group.DispatchReplied {
				repliedCount++
			}
			if !group.IsTerminalDispatchStatus(cur.Status) {
				allDone = false
			}
		}
		if ctx.Err() != nil {
			return latest, false, true
		}
		if allDone {
			// Treat as cancelled only when cancellation left fewer than the
			// minimum required replies (or cancelled the single chair dispatch).
			need := group.MinCritiqueResponses
			if len(dispatches) < need {
				need = len(dispatches)
			}
			allNonRepliedCancelled := cancelledCount > 0 && cancelledCount == len(dispatches)-repliedCount
			return latest, allNonRepliedCancelled && repliedCount < need, false
		}
		select {
		case <-ctx.Done():
			return latest, false, true
		case <-ticker.C:
		}
	}
}
