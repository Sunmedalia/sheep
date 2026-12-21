package group

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func discussion(t *testing.T, p GroupPolicy) (*Engine, Group) {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	g, err := s.CreateGroup("review", "", 1, p)
	if err != nil {
		t.Fatal(err)
	}
	for _, alias := range []string{"alice", "bob"} {
		if _, err := s.AddMember(Member{GroupID: g.ID, Alias: alias, AgentID: alias, PaneUID: "pn_" + alias}, false); err != nil {
			t.Fatal(err)
		}
	}
	return NewEngine(s, nil), g
}

func TestRoundHandoffsAndBudget(t *testing.T) {
	p := DefaultPolicy()
	p.MaxDispatchesPerRound = 2
	e, g := discussion(t, p)
	post := func(body string) PostResult {
		r, err := e.PostMessage(PostInput{GroupRef: g.ID, SenderType: SenderHuman, Body: body})
		if err != nil || len(r.Dispatches) != 1 {
			t.Fatal(r, err)
		}
		return r
	}
	first := post("@alice check")
	if _, _, ok, err := e.SettleReply(SettleInput{DispatchID: first.Dispatches[0].ID, Body: "I agree with @bob"}); err != nil || !ok {
		t.Fatal(err)
	}
	r, err := e.store.Round(g.ID, "latest")
	if err != nil || len(r.Dispatches) != 1 || r.Replied != 1 {
		t.Fatalf("plain mention routed: %+v %v", r, err)
	}
	second := post("@bob check")
	d := second.Dispatches[0]
	if _, _, ok, err := e.SettleReply(SettleInput{DispatchID: d.ID, Body: "check", HandoffTo: []string{"all"}}); err == nil || ok {
		t.Fatal("agent broadcast accepted")
	}
	m, _, ok, err := e.SettleReply(SettleInput{DispatchID: d.ID, Body: "please review", HandoffTo: []string{"alice", "@alice"}})
	if err != nil || !ok || m.Intent != "handoff" {
		t.Fatal(m, err)
	}
	r, err = e.store.Round(g.ID, m.Code)
	if err != nil || r.Root != second.Message.GroupSeq || len(r.Dispatches) != 2 || r.Active != 1 {
		t.Fatal(r, err)
	}
	_, _, ok, err = e.SettleReply(SettleInput{DispatchID: r.Dispatches[1].ID, Body: "over budget", HandoffTo: []string{"bob"}})
	if err != nil || !ok {
		t.Fatal(err)
	}
	if _, err = e.ContinueLoop(g.ID, 1); !errors.Is(err, ErrRoundFull) {
		t.Fatal("continue bypassed budget", err)
	}
	if _, err = e.PostMessage(PostInput{GroupRef: g.ID, SenderType: SenderHuman, Body: "@bob go", ReplyToRef: m.Code}); !errors.Is(err, ErrRoundFull) {
		t.Fatal("reply bypassed budget", err)
	}
	if _, err = e.PostMessage(PostInput{GroupRef: g.ID, SenderType: SenderHuman, Body: "@bob go"}); err != nil {
		t.Fatal(err)
	}
}

func TestIndependentRoundAndSummary(t *testing.T) {
	p := DefaultPolicy()
	p.DispatchMode = DispatchModeIndependent
	e, g := discussion(t, p)
	start, err := e.PostMessage(PostInput{GroupRef: g.ID, SenderType: SenderHuman, Body: "@all review"})
	if err != nil || len(start.Dispatches) != 2 {
		t.Fatal(start, err)
	}
	for i, d := range start.Dispatches {
		if _, err := e.Summarize(g.ID, start.Message.Code, "bob"); err == nil {
			t.Fatal("summary started with outstanding reviews")
		}
		msgs, err := e.store.ContextMessages(g.ID, Member{}, start.Message, p)
		if err != nil || len(msgs) != 0 {
			t.Fatal("leaked peer context", msgs, err)
		}
		if i == 0 {
			_, err = e.PostMessage(PostInput{GroupRef: g.ID, Body: "unrelated", SenderType: SenderHuman})
			if err != nil {
				t.Fatal(err)
			}
		}
		if _, _, _, err = e.SettleReply(SettleInput{DispatchID: d.ID, Body: "review by " + d.MemberAlias}); err != nil {
			t.Fatal(err)
		}
	}
	sum, err := e.Summarize(g.ID, start.Message.Code, "@bob")
	if err != nil || len(sum.Dispatches) != 1 || sum.Dispatches[0].MemberAlias != "bob" {
		t.Fatal(sum, err)
	}
	msgs, err := e.store.ContextMessages(g.ID, Member{LastSeenSeq: 99}, sum.Message, p)
	if err != nil || len(msgs) != 3 {
		t.Fatal(msgs, err)
	}
	for _, m := range msgs {
		if m.Body == "unrelated" {
			t.Fatal("cross-round leak")
		}
	}
	decision, err := e.PostMessage(PostInput{GroupRef: g.ID, SenderType: SenderHuman, ReplyToRef: sum.Message.Code, Intent: "decision", Body: "@all accepted"})
	if err != nil || len(decision.Dispatches) != 0 || decision.Message.RoundSeq != start.Message.GroupSeq {
		t.Fatal(decision, err)
	}
}

func TestRoundMigrationAndExport(t *testing.T) {
	e, g := discussion(t, DefaultPolicy())
	first, err := e.PostMessage(PostInput{GroupRef: g.ID, Body: "first record"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.PostMessage(PostInput{GroupRef: g.ID, ReplyToRef: first.Message.Code, Body: "second record"}); err != nil {
		t.Fatal(err)
	}
	s := e.Store()
	if _, err = s.db.Exec(`DROP INDEX idx_group_round; DROP INDEX idx_group_parent; ALTER TABLE group_messages DROP COLUMN round_seq; ALTER TABLE group_messages DROP COLUMN intent; PRAGMA user_version=1;`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = Open(s.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	r, err := s.Round(g.ID, "2")
	if err != nil || r.Root != 1 || len(r.Messages) != 2 {
		t.Fatal(r, err)
	}
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 500; i++ {
		if _, err := s.appendMessageTx(tx, Message{GroupID: g.ID, SenderType: SenderHuman, Body: "entry"}); err != nil {
			tx.Rollback()
			t.Fatal(err)
		}
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	md, err := s.ExportMarkdown(g.ID)
	if err != nil || !strings.Contains(md, "first record") || strings.Count(md, "### ") != 502 {
		t.Fatal("export truncated", err)
	}
}

func TestRoundSummaryCannotDelegate(t *testing.T) {
	p := DefaultPolicy()
	p.AutoAgentMentions = true
	e, g := discussion(t, p)
	start, err := e.PostMessage(PostInput{GroupRef: g.ID, Body: "notes"})
	if err != nil {
		t.Fatal(err)
	}
	sum, err := e.Summarize(g.ID, start.Message.Code, "alice")
	if err != nil || len(sum.Dispatches) != 1 {
		t.Fatal(sum, err)
	}
	in := SettleInput{DispatchID: sum.Dispatches[0].ID, Body: "According to @bob", HandoffTo: []string{"bob"}}
	if _, _, ok, err := e.SettleReply(in); err == nil || ok {
		t.Fatal("summary delegated")
	}
	in.HandoffTo = nil
	if _, _, ok, err := e.SettleReply(in); err != nil || !ok {
		t.Fatal(err)
	}
	r, err := e.store.Round(g.ID, start.Message.Code)
	if err != nil || len(r.Dispatches) != 1 || r.Replied != 1 || len(r.Messages) != 3 {
		t.Fatal(r, err)
	}
}

func TestRoundRetryOnlyFailedMember(t *testing.T) {
	p := DefaultPolicy()
	p.MaxDispatchesPerRound = 3
	e, g := discussion(t, p)
	start, err := e.PostMessage(PostInput{GroupRef: g.ID, Body: "@all review"})
	if err != nil || len(start.Dispatches) != 2 {
		t.Fatal(start, err)
	}
	a, b := start.Dispatches[0], start.Dispatches[1]
	if _, _, _, err = e.SettleReply(SettleInput{DispatchID: a.ID, Body: "done"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err = e.MarkDispatchStatus(b.ID, DispatchFailed, "offline"); err != nil {
		t.Fatal(err)
	}
	if _, err = e.Retry(a.ID); err == nil {
		t.Fatal("retried a success")
	}
	retry, err := e.Retry(b.ID)
	if err != nil || len(retry.Dispatches) != 1 || retry.Dispatches[0].MemberID != b.MemberID || retry.Message.RoundSeq != start.Message.RoundSeq || len(retry.Message.Mentions) != 1 {
		t.Fatal(retry, err)
	}
	if _, err = e.Retry(b.ID); err == nil {
		t.Fatal("retried twice")
	}
	last := retry.Dispatches[0].ID
	if _, _, err = e.MarkDispatchStatus(last, DispatchTimeout, "timeout"); err != nil {
		t.Fatal(err)
	}
	if _, err = e.Retry(last); !errors.Is(err, ErrRoundFull) {
		t.Fatal(err)
	}
	r, err := e.store.Round(g.ID, "")
	if err != nil || len(r.Dispatches) != 3 || len(r.Messages) != 3 {
		t.Fatal(r, err)
	}
}

func TestRoundDeadline(t *testing.T) {
	e, g := discussion(t, DefaultPolicy())
	start, err := e.PostMessage(PostInput{GroupRef: g.ID, Body: "@alice review"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.store.db.Exec("UPDATE group_messages SET created_at=1 WHERE code=?", start.Message.Code); err != nil {
		t.Fatal(err)
	}
	d := start.Dispatches[0]
	if _, _, err = e.MarkDispatchStatus(d.ID, DispatchTimeout, "timeout"); err != nil {
		t.Fatal(err)
	}
	if _, err = e.Retry(d.ID); !errors.Is(err, ErrRoundExpired) {
		t.Fatal(err)
	}
	if _, err = e.Summarize(g.ID, start.Message.Code, "bob"); !errors.Is(err, ErrRoundExpired) {
		t.Fatal(err)
	}
	if _, err = e.PostMessage(PostInput{GroupRef: g.ID, ReplyToRef: start.Message.Code, Intent: "decision", Body: "@all stop"}); err != nil {
		t.Fatal(err)
	}
}

func postRoundMessage(t *testing.T, e *Engine, g Group, body, ref string) PostResult {
	t.Helper()
	p, err := e.PostMessage(PostInput{GroupRef: g.ID, SenderType: SenderHuman, Body: body, ReplyToRef: ref})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func replyInRound(t *testing.T, e *Engine, d Dispatch, body string, targets ...string) Message {
	t.Helper()
	m, _, ok, err := e.SettleReply(SettleInput{DispatchID: d.ID, PaneUID: d.PaneUID, MemberID: d.MemberID, Body: body, HandoffTo: targets, CaptureSource: CaptureNativeTool})
	if err != nil || !ok {
		t.Fatal(err, ok)
	}
	return m
}

func pausedRound(t *testing.T) (*Engine, Group) {
	p := DefaultPolicy()
	p.MaxAgentHops = 0
	e, g := discussion(t, p)
	start := postRoundMessage(t, e, g, "@alice review", "")
	replyInRound(t, e, start.Dispatches[0], "Please check the tests", "bob")
	cur, err := e.store.GetGroup(g.ID)
	if err != nil || !cur.LoopGuard.Paused || len(cur.LoopGuard.Pending) != 1 {
		t.Fatal(cur, err)
	}
	return e, g
}

func TestGroupAliasReused(t *testing.T) {
	e, g := pausedRound(t)
	old, err := e.store.RemoveMember(g.ID, "bob")
	if err != nil {
		t.Fatal(err)
	}
	other, err := e.store.AddMember(Member{GroupID: g.ID, Alias: "bob", AgentID: "other", PaneUID: "pn_replacement"}, false)
	if err != nil {
		t.Fatal(err)
	}
	res, err := e.ContinueLoop(g.ID, 1)
	if err == nil || len(res.Dispatches) > 0 {
		t.Fatalf("paused handoff for %s resumed on replacement %s", old.PaneUID, other.PaneUID)
	}
}

func TestGroupPauseLost(t *testing.T) {
	e, g := pausedRound(t)
	postRoundMessage(t, e, g, "unrelated human note", "")
	r, err := e.ContinueLoop(g.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Dispatches) != 1 {
		t.Fatalf("pending dispatches before note=1, resumed after note=%d", len(r.Dispatches))
	}
}

func TestGroupBudgetAcrossRounds(t *testing.T) {
	p := DefaultPolicy()
	p.MaxDispatchesPerRound = 2
	e, g := discussion(t, p)
	a := postRoundMessage(t, e, g, "@all first", "")
	b := postRoundMessage(t, e, g, "@alice second", "")
	replyInRound(t, e, a.Dispatches[0], "out of budget", "bob")
	replyInRound(t, e, b.Dispatches[0], "enough budget", "bob")
	r, err := e.store.Round(g.ID, b.Message.Code)
	if err != nil {
		t.Fatal(err)
	}
	_, resumeErr := e.ContinueLoop(g.ID, 1)
	if r.Active != 1 || len(r.Dispatches) != 2 || !errors.Is(resumeErr, ErrRoundFull) {
		t.Fatalf("round B used %d/%d, no active handoff. Continue blocked by A: %s", len(r.Dispatches), r.Budget, resumeErr)
	}
}

func TestGroupSequentialFollowup(t *testing.T) {
	p := DefaultPolicy()
	p.DispatchMode = DispatchModeSequential
	e, g := discussion(t, p)
	root := postRoundMessage(t, e, g, "original question", "")
	followup := postRoundMessage(t, e, g, "@all sequential follow-up", root.Message.Code)
	a, b := followup.Dispatches[0], followup.Dispatches[1]
	first := replyInRound(t, e, a, "first review")
	msgs, err := e.store.ContextMessages(g.ID, Member{ID: b.MemberID, PaneUID: b.PaneUID}, followup.Message, p)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range msgs {
		if m.Code == first.Code {
			return
		}
	}
	t.Fatalf("second reviewer @%s did not receive first review #%d, context count=%d", b.MemberAlias, first.GroupSeq, len(msgs))
}

func TestGroupIndependentChanged(t *testing.T) {
	p := DefaultPolicy()
	p.DispatchMode = DispatchModeIndependent
	e, g := discussion(t, p)
	start := postRoundMessage(t, e, g, "@alice independent review", "")
	if _, err := e.store.UpdateGroupPolicy(g.ID, DefaultPolicy()); err != nil {
		t.Fatal(err)
	}
	d := start.Dispatches[0]
	_, _, _, err := e.SettleReply(SettleInput{DispatchID: d.ID, Body: "handoff", HandoffTo: []string{"bob"}, CaptureSource: CaptureNativeTool})
	if err == nil {
		t.Fatal("independent handoff accepted")
	}
	r, err := e.store.Round(g.ID, start.Message.Code)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Dispatches) != 1 {
		t.Fatalf("independent review created %d dispatches after group default changed", len(r.Dispatches))
	}
}

func TestGroupResumeSelectedRoundAfterRename(t *testing.T) {
	e, g := pausedRound(t)
	b := postRoundMessage(t, e, g, "@alice second", "")
	replyInRound(t, e, b.Dispatches[0], "second handoff", "bob")
	if _, err := e.ContinueLoop(g.ID, 1); err == nil {
		t.Fatal("ambiguous resume")
	}
	bob, err := e.store.UpdateMember(g.ID, "bob", func(m *Member) error { m.Alias = "robert"; return nil })
	if err != nil {
		t.Fatal(err)
	}
	res, err := e.ContinueRound(g.ID, b.Message.Code, 1)
	if err != nil || len(res.Dispatches) != 1 || res.Dispatches[0].MemberID != bob.ID || res.Dispatches[0].MemberAlias != "robert" {
		t.Fatal(res, err)
	}
	first, err := e.store.Round(g.ID, "1")
	if err != nil || !first.LoopGuard.Paused || first.Active != 0 {
		t.Fatal(first, err)
	}
	second, err := e.store.Round(g.ID, b.Message.Code)
	if err != nil || second.LoopGuard.Paused || second.Active != 1 {
		t.Fatal(second, err)
	}
}

func TestGroupLegacyPauseMigration(t *testing.T) {
	e, g := pausedRound(t)
	path := e.store.Path()
	if _, err := e.store.db.Exec(`UPDATE groups SET pending_json=json_remove(CAST(pending_json AS TEXT),
			'$[0].roundSeq','$[0].targets','$[0].reason');
			DROP TABLE group_round_policy;
			PRAGMA user_version=2;`); err != nil {
		t.Fatal(err)
	}
	e.store.Close()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	e = NewEngine(s, nil)
	if _, err = e.ContinueRound(g.ID, "1", 1); err == nil {
		t.Fatal("resumed unverifiable legacy recipient")
	}
	if _, err = e.Stop(g.ID, "1", "bob", false); err != nil {
		t.Fatal(err)
	}
	r, err := s.Round(g.ID, "1")
	if err != nil || len(r.LoopGuard.Pending) != 1 || !r.LoopGuard.Paused || r.Active != 0 || !strings.Contains(r.LoopGuard.PauseReason, "Legacy") {
		t.Fatal(r, err)
	}
	if _, err = e.Stop(g.ID, "1", "", false); err != nil {
		t.Fatal(err)
	}
	r, err = s.Round(g.ID, "1")
	if err != nil || r.LoopGuard.Paused {
		t.Fatal(r, err)
	}
}

func TestGroupSequentialReadCursor(t *testing.T) {
	p := DefaultPolicy()
	p.DispatchMode = DispatchModeSequential
	e, g := discussion(t, p)
	root := postRoundMessage(t, e, g, "@all sequential review", "")
	first := replyInRound(t, e, root.Dispatches[0], "first answer")
	other := postRoundMessage(t, e, g, "unrelated note", "")
	msgs, err := e.store.ContextMessages(g.ID, Member{LastSeenSeq: other.Message.GroupSeq}, root.Message, p)
	if err != nil || len(msgs) != 1 || msgs[0].Code != first.Code {
		t.Fatal(msgs, err)
	}
}

func TestGroupMemberReasoningEffortMigrationAndPersistence(t *testing.T) {
	e, g := discussion(t, DefaultPolicy())
	m, err := e.store.AddMember(Member{
		GroupID:         g.ID,
		Alias:           "thinker",
		AgentID:         "codex",
		PaneUID:         "pn_thinker",
		ModelOverride:   "gpt-5-codex",
		ReasoningEffort: "xhigh",
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	path := e.store.Path()
	// Reset user_version to 3 without dropping the column to verify idempotency.
	if _, err := e.store.db.Exec(`PRAGMA user_version=3`); err != nil {
		t.Fatal(err)
	}
	e.store.Close()

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	members, err := s.ListMembers(g.ID)
	if err != nil {
		s.Close()
		t.Fatal(err)
	}
	found := false
	for _, mem := range members {
		if mem.ID == m.ID {
			found = true
			if mem.ReasoningEffort != "xhigh" || mem.ModelOverride != "gpt-5-codex" {
				s.Close()
				t.Fatalf("lost reasoning effort or model after idempotent v4 open: %+v", mem)
			}
		}
	}
	if !found {
		s.Close()
		t.Fatal("member missing after reopen")
	}

	// Verify UpdateMember persists ReasoningEffort changes.
	updated, err := s.UpdateMember(g.ID, m.Alias, func(target *Member) error {
		target.ReasoningEffort = "high"
		return nil
	})
	if err != nil || updated.ReasoningEffort != "high" {
		s.Close()
		t.Fatalf("UpdateMember effort failed: updated=%+v err=%v", updated, err)
	}

	// Verify real v3 -> v4 upgrade when reasoning_effort column is absent.
	if _, err := s.db.Exec(`ALTER TABLE group_members DROP COLUMN reasoning_effort; PRAGMA user_version=3;`); err != nil {
		s.Close()
		t.Fatal(err)
	}
	s.Close()

	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	members2, err := s2.ListMembers(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(members2) == 0 {
		t.Fatal("expected members after v3->v4 migration")
	}
	added, err := s2.AddMember(Member{
		GroupID:         g.ID,
		Alias:           "migrated",
		AgentID:         "claude",
		PaneUID:         "pn_migrated",
		ReasoningEffort: "medium",
	}, false)
	if err != nil || added.ReasoningEffort != "medium" {
		t.Fatalf("post-migration add failed: %+v %v", added, err)
	}
}

func TestGroupDetachMemberPanePreservesConfigAndGuardsStaleUID(t *testing.T) {
	e, g := discussion(t, DefaultPolicy())
	m, err := e.store.AddMember(Member{
		GroupID:         g.ID,
		Alias:           "keepme",
		AgentID:         "codex",
		Role:            "reviewer",
		PaneUID:         "pn_old",
		ModelOverride:   "gpt-5-codex",
		ReasoningEffort: "xhigh",
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	res, err := e.PostMessage(PostInput{GroupRef: g.ID, Body: "@keepme check"})
	if err != nil || len(res.Dispatches) != 1 {
		t.Fatal(res, err)
	}
	// Mismatched paneUID must be a no-op (guards against stale pane.closed events).
	noop, err := e.DetachMemberPaneByID(g.ID, m.ID, "pn_other")
	if err != nil || noop.Member.ID != "" || len(noop.Dispatches) != 0 {
		t.Fatalf("expected stale detach to be ignored: res=%+v err=%v", noop, err)
	}
	stillBound, err := e.store.FindMembersByPaneUID("pn_old")
	if err != nil || len(stillBound) != 1 {
		t.Fatalf("stale detach cleared binding: %+v %v", stillBound, err)
	}

	// Matching paneUID cancels active dispatch, clears pane_uid, and preserves member config.
	stopped, err := e.DetachMemberPaneByID(g.ID, m.ID, "pn_old")
	if err != nil || stopped.Member.ID != m.ID || stopped.Member.PaneUID != "" || len(stopped.Dispatches) != 1 {
		t.Fatalf("unexpected detach result: %+v err=%v", stopped, err)
	}
	d, err := e.store.GetDispatch(res.Dispatches[0].ID)
	if err != nil || d.Status != DispatchCancelled || d.ErrorText != "pane closed" {
		t.Fatalf("expected dispatch cancelled with 'pane closed', got %+v %v", d, err)
	}
	members, err := e.store.ListMembers(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	var got Member
	for _, row := range members {
		if row.ID == m.ID {
			got = row
		}
	}
	if got.ID == "" || got.PaneUID != "" || got.ModelOverride != "gpt-5-codex" || got.ReasoningEffort != "xhigh" || got.Role != "reviewer" {
		t.Fatalf("detach lost member config: %+v", got)
	}
}

func TestGroupDiscussOrderedAndBounded(t *testing.T) {
	p := DefaultPolicy()
	p.AutoAgentMentions = true
	e, g := discussion(t, p)
	postRoundMessage(t, e, g, "unrelated task", "")
	for _, in := range []PostInput{
		{Body: "@alice just one"}, {Body: "@all @missing unknown"},
		{Body: "@all agent", SenderType: SenderAgent},
		{Body: "@all existing", ReplyToRef: "1"},
	} {
		in.GroupRef, in.Discuss = g.ID, true
		if _, err := e.PostMessage(in); err == nil {
			t.Fatalf("accepted %+v", in)
		}
	}
	start, err := e.PostMessage(PostInput{GroupRef: g.ID, Body: "@bob @alice compare", Discuss: true})
	if err != nil || len(start.Dispatches) != 2 || start.Dispatches[0].MemberAlias != "bob" || start.Group.Policy.DispatchMode != DispatchModeSequential || start.Group.Policy.AllowAgentMentions {
		t.Fatal(start, err)
	}
	first := replyInRound(t, e, start.Dispatches[0], "@alice my evidence")
	b := start.Dispatches[1]
	msgs, err := e.store.ContextMessages(g.ID, Member{ID: b.MemberID, PaneUID: b.PaneUID}, start.Message, start.Group.Policy)
	if err != nil || len(msgs) != 1 || msgs[0].Code != first.Code {
		t.Fatal(msgs, err)
	}
	replyInRound(t, e, b, "@bob agreed")
	r, err := e.store.Round(g.ID, start.Message.Code)
	if err != nil || r.Mode != DispatchModeSequential || r.Replied != 2 || len(r.Dispatches) != 2 {
		t.Fatal(r, err)
	}
	saved, err := e.store.GetGroup(g.ID)
	if err != nil || saved.Policy.DispatchMode != DispatchModeParallel || !saved.Policy.AllowAgentMentions {
		t.Fatal(saved, err)
	}
	p.DispatchMode = DispatchModeIndependent
	if _, err = e.store.UpdateGroupPolicy(g.ID, p); err != nil {
		t.Fatal(err)
	}
	if _, err = e.PostMessage(PostInput{GroupRef: g.ID, Body: "@all compare", Discuss: true}); err == nil {
		t.Fatal("blind review accepted discussion")
	}
}

func TestGroupFollowupKeepsReferenceAndSkipsSeenHistory(t *testing.T) {
	p := DefaultPolicy()
	e, g := discussion(t, p)
	root := postRoundMessage(t, e, g, "original", "")
	seen := postRoundMessage(t, e, g, "@bob old", root.Message.Code)
	old := replyInRound(t, e, seen.Dispatches[0], "old answer")
	last := postRoundMessage(t, e, g, "@alice read", root.Message.Code)
	a := last.Dispatches[0]
	replyInRound(t, e, a, "read")
	fresh := postRoundMessage(t, e, g, "new evidence", root.Message.Code)
	other := postRoundMessage(t, e, g, "different round", "")
	next := postRoundMessage(t, e, g, "@alice follow up", old.Code)
	self := Member{ID: a.MemberID, PaneUID: a.PaneUID, LastSeenSeq: other.Message.GroupSeq}
	msgs, err := e.store.ContextMessages(g.ID, self, next.Message, p)
	if err != nil || len(msgs) != 4 || msgs[0].Code != root.Message.Code || msgs[1].Code != old.Code || msgs[3].Code != fresh.Message.Code {
		t.Fatal(msgs, err)
	}
	p.ContextWindowMsgs = 2
	msgs, err = e.store.ContextMessages(g.ID, self, next.Message, p)
	if err != nil || len(msgs) != 2 || msgs[0].Code != root.Message.Code || msgs[1].Code != old.Code {
		t.Fatal(msgs, err)
	}
}

func TestGroupPrivilegeModeMigration(t *testing.T) {
	e, g := discussion(t, DefaultPolicy())
	path := e.store.Path()
	if _, err := e.store.db.Exec(`ALTER TABLE group_members DROP COLUMN privilege_mode; PRAGMA user_version=4`); err != nil {
		t.Fatal(err)
	}
	if err := e.store.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	members, err := s.ListMembers(g.ID)
	if err != nil || len(members) != 2 || members[0].PrivilegeMode != "" {
		t.Fatal(members, err)
	}
}

func TestGroupSequentialFollowupSkipsAlreadySeenPeerReplies(t *testing.T) {
	p := DefaultPolicy()
	p.DispatchMode = DispatchModeSequential
	e, g := discussion(t, p)
	start := postRoundMessage(t, e, g, "@bob @alice initial question", "")
	bobReply := replyInRound(t, e, start.Dispatches[0], "bob initial evidence")
	aliceDisp := start.Dispatches[1]
	// Alice sees Bob's reply during the initial sequential pass.
	msgs, err := e.store.ContextMessages(g.ID, Member{ID: aliceDisp.MemberID, PaneUID: aliceDisp.PaneUID}, start.Message, p)
	if err != nil || len(msgs) != 1 || msgs[0].Code != bobReply.Code {
		t.Fatalf("expected bob reply in sequential pass, got %+v err=%v", msgs, err)
	}
	replyInRound(t, e, aliceDisp, "alice initial answer")
	// On a follow-up in the same round, Alice should NOT re-receive bobReply (unless explicitly referenced).
	followup := postRoundMessage(t, e, g, "@alice follow up", start.Message.Code)
	msgs, err = e.store.ContextMessages(g.ID, Member{ID: aliceDisp.MemberID, PaneUID: aliceDisp.PaneUID}, followup.Message, p)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range msgs {
		if m.Code == bobReply.Code {
			t.Fatalf("expected already-seen sequential peer reply %s to be skipped, got %+v", bobReply.Code, msgs)
		}
	}
	// If the follow-up explicitly replies to bobReply, it MUST still be included.
	direct := postRoundMessage(t, e, g, "@alice explain bob's point", bobReply.Code)
	msgs, err = e.store.ContextMessages(g.ID, Member{ID: aliceDisp.MemberID, PaneUID: aliceDisp.PaneUID}, direct.Message, p)
	if err != nil {
		t.Fatal(err)
	}
	foundBob := false
	for _, m := range msgs {
		if m.Code == bobReply.Code {
			foundBob = true
		}
	}
	if !foundBob {
		t.Fatalf("expected explicitly referenced peer reply %s to stay included, got %+v", bobReply.Code, msgs)
	}
}

func TestGroupSequentialDedupUsesFrozenRoundPolicy(t *testing.T) {
	// Case 1: Round started in parallel, later group switched to sequential.
	// Alice never saw Bob's reply in the parallel pass, so follow-up must keep it.
	parPol := DefaultPolicy()
	parPol.DispatchMode = DispatchModeParallel
	e, g := discussion(t, parPol)
	parStart := postRoundMessage(t, e, g, "@bob @alice parallel q", "")
	bobPar := replyInRound(t, e, parStart.Dispatches[0], "bob parallel reply")
	aliceParDisp := parStart.Dispatches[1]
	replyInRound(t, e, aliceParDisp, "alice parallel reply")

	seqPol := parPol
	seqPol.DispatchMode = DispatchModeSequential
	if _, err := e.store.UpdateGroupPolicy(g.ID, seqPol); err != nil {
		t.Fatal(err)
	}
	parFollow := postRoundMessage(t, e, g, "@alice follow up", parStart.Message.Code)
	msgs, err := e.store.ContextMessages(g.ID, Member{ID: aliceParDisp.MemberID, PaneUID: aliceParDisp.PaneUID}, parFollow.Message, seqPol)
	if err != nil {
		t.Fatal(err)
	}
	foundBobPar := false
	for _, m := range msgs {
		if m.Code == bobPar.Code {
			foundBobPar = true
		}
	}
	if !foundBobPar {
		t.Fatalf("expected unseen parallel peer reply %s to remain after group switched to sequential, got %+v", bobPar.Code, msgs)
	}

	// Case 2: /discuss round started inside a parallel group IS sequential.
	// Alice already saw Bob's reply during /discuss, so follow-up skips it.
	if _, err := e.store.UpdateGroupPolicy(g.ID, parPol); err != nil {
		t.Fatal(err)
	}
	discStart, err := e.PostMessage(PostInput{GroupRef: g.ID, Body: "@bob @alice ordered q", Discuss: true})
	if err != nil {
		t.Fatal(err)
	}
	bobDisc := replyInRound(t, e, discStart.Dispatches[0], "bob discuss reply")
	aliceDiscDisp := discStart.Dispatches[1]
	replyInRound(t, e, aliceDiscDisp, "alice discuss reply")
	discFollow := postRoundMessage(t, e, g, "@alice follow up", discStart.Message.Code)
	msgs, err = e.store.ContextMessages(g.ID, Member{ID: aliceDiscDisp.MemberID, PaneUID: aliceDiscDisp.PaneUID}, discFollow.Message, parPol)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range msgs {
		if m.Code == bobDisc.Code {
			t.Fatalf("expected already-seen /discuss peer reply %s to be skipped in parallel group, got %+v", bobDisc.Code, msgs)
		}
	}
}
