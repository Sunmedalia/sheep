package core

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"dodo/internal/daemon"
	"dodo/internal/group"
)

func TestCritiqueContextAnonymizationAndBudget(t *testing.T) {
	m, e, g := groupFixture(t)
	pol := g.Policy
	pol.ContextMaxBytes = 2048
	g, err := e.Store().UpdateGroupPolicy(g.ID, pol)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Store().AddMember(group.Member{GroupID: g.ID, Alias: "carol", AgentID: "gemini-cli", PaneUID: "pn_carol"}, false); err != nil {
		t.Fatal(err)
	}
	members, err := e.Store().ListMembers(g.ID)
	if err != nil {
		t.Fatal(err)
	}

	root, err := e.PostMessage(group.PostInput{GroupRef: g.ID, SenderType: group.SenderHuman, Body: "@alice @bob @carol Audit JWT validation"})
	if err != nil || len(root.Dispatches) != 3 {
		t.Fatalf("root post: %+v %v", root, err)
	}
	longBody := "bob-secret-finding <script>alert(1)</script> " + strings.Repeat("x", 4000)
	replies := map[string]string{
		"alice": "alice-own-finding should not appear in alice critique",
		"bob":   longBody,
		"carol": "carol-concise-finding references @bob",
	}
	for _, d := range root.Dispatches {
		if _, _, _, err := e.SettleReply(group.SettleInput{DispatchID: d.ID, Body: replies[d.MemberAlias]}); err != nil {
			t.Fatal(err)
		}
	}

	crit, err := e.Critique(g.ID, root.Message.Code, nil, true)
	if err != nil {
		t.Fatalf("Critique: %v", err)
	}
	var alice group.Member
	for _, mem := range members {
		if mem.Alias == "alice" {
			alice = mem
		}
	}
	env := m.groups.dispatcher.buildContextEnvelope(g, members, alice, crit.Message, crit.Dispatches[0], true)
	if env == "" {
		t.Fatal("expected non-empty critique envelope")
	}
	// Must hide peer aliases and agent IDs in anonymous mode.
	for _, leaked := range []string{"@bob", "@carol", "gemini-cli", "alice-own-finding"} {
		if strings.Contains(env, leaked) {
			t.Fatalf("anonymous critique envelope leaked %q:\n%s", leaked, env)
		}
	}
	// Must include anonymized Response labels, untrusted attribute, HTML escaping, and both peer reviews despite bob's huge body.
	for _, want := range []string{"Response A", "Response B", `untrusted="true"`, "&lt;script&gt;", "Audit JWT validation", "bob-secret-finding", "carol-concise-finding", "P0-P3"} {
		if !strings.Contains(env, want) {
			t.Fatalf("anonymous critique envelope missing %q:\n%s", want, env)
		}
	}
	// Must NOT advertise handoff instructions.
	if strings.Contains(env, "handoff_to") {
		t.Fatalf("critique envelope should forbid handoffs:\n%s", env)
	}
	// Stop first critique so attributed critique can start cleanly.
	if _, err := m.StopRoundDispatches(g.ID, root.Message.Code, ""); err != nil {
		t.Fatal(err)
	}
	// Attributed mode exposes peer from="@alias".
	attrCrit, err := e.Critique(g.ID, root.Message.Code, []string{"alice"}, false)
	if err != nil {
		t.Fatal(err)
	}
	attrEnv := m.groups.dispatcher.buildContextEnvelope(g, members, alice, attrCrit.Message, attrCrit.Dispatches[0], true)
	if !strings.Contains(attrEnv, `from="@bob"`) || !strings.Contains(attrEnv, `from="@carol"`) {
		t.Fatalf("attributed critique missing peer aliases:\n%s", attrEnv)
	}
}

func TestTieredSummaryContextWithCritiques(t *testing.T) {
	_, e, g := groupFixture(t)
	pol := g.Policy
	pol.ContextMaxBytes = 2048
	g, err := e.Store().UpdateGroupPolicy(g.ID, pol)
	if err != nil {
		t.Fatal(err)
	}
	root, err := e.PostMessage(group.PostInput{GroupRef: g.ID, SenderType: group.SenderHuman, Body: "@alice @bob Review cache race"})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range root.Dispatches {
		body := "initial-" + d.MemberAlias + " " + strings.Repeat("a", 1500)
		if _, _, _, err := e.SettleReply(group.SettleInput{DispatchID: d.ID, Body: body}); err != nil {
			t.Fatal(err)
		}
	}
	crit, err := e.Critique(g.ID, root.Message.Code, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range crit.Dispatches {
		body := "critique-" + d.MemberAlias + " P1 confirmed"
		if _, _, _, err := e.SettleReply(group.SettleInput{DispatchID: d.ID, Body: body}); err != nil {
			t.Fatal(err)
		}
	}
	sum, err := e.Summarize(g.ID, root.Message.Code, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sum.Message.Body, "refuted false positives") || !strings.Contains(sum.Message.Body, "P0-P3") {
		t.Fatalf("expected 3-stage summary prompt, got %q", sum.Message.Body)
	}
	r, err := e.Store().Round(g.ID, root.Message.Code)
	if err != nil {
		t.Fatal(err)
	}
	ctxText := summaryContext(r, sum.Message, 1600)
	for _, want := range []string{"Original question:", "Stage 1", "Stage 2", "Review cache race", "initial-alice", "initial-bob", "critique-alice", "critique-bob"} {
		if !strings.Contains(ctxText, want) {
			t.Fatalf("tiered summary context missing %q:\n%s", want, ctxText)
		}
	}
}

func TestStartCouncilFullFlowAndAborts(t *testing.T) {
	oldPoll := councilPollInterval
	councilPollInterval = 10 * time.Millisecond
	defer func() { councilPollInterval = oldPoll }()

	m, e, g := groupFixture(t)
	if _, err := e.Store().AddMember(group.Member{GroupID: g.ID, Alias: "chair", AgentID: "dodo", PaneUID: "pn_chair"}, false); err != nil {
		t.Fatal(err)
	}

	// 1. Full 3-stage flow: Stage 1 independent -> Stage 2 anonymous critique -> Stage 3 summary.
	res, err := m.StartCouncil(context.Background(), CouncilRequest{
		GroupRef:  g.ID,
		Reviewers: []string{"alice", "bob"},
		Chair:     "chair",
		Prompt:    "Review auth middleware",
		Anonymous: true,
	})
	if err != nil {
		t.Fatalf("StartCouncil: %v", err)
	}
	if res.Message.Intent != group.IntentCouncil {
		t.Fatalf("expected council intent, got %q", res.Message.Intent)
	}
	// Stage 1 round must freeze independent mode even though group default is parallel.
	r1, err := e.Store().Round(g.ID, res.Message.Code)
	if err != nil || r1.Mode != group.DispatchModeIndependent {
		t.Fatalf("expected independent round mode, got mode=%q err=%v", r1.Mode, err)
	}
	// Complete Stage 1.
	for _, d := range res.Dispatches {
		if _, _, _, err := e.SettleReply(group.SettleInput{DispatchID: d.ID, Body: "stage1-" + d.MemberAlias}); err != nil {
			t.Fatal(err)
		}
	}
	// Wait for Stage 2 critique dispatches to appear and complete them.
	waitFor := func(cond func() []group.Dispatch) []group.Dispatch {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if ds := cond(); len(ds) > 0 {
				return ds
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("timed out waiting for next council stage")
		return nil
	}
	s2Disps := waitFor(func() []group.Dispatch {
		r, err := e.Store().Round(g.ID, res.Message.Code)
		if err != nil {
			return nil
		}
		var out []group.Dispatch
		for _, d := range r.Dispatches {
			msg, _ := e.Store().GetMessageByRef(g.ID, d.TriggerMsgCode)
			if msg.Intent == group.IntentCritique {
				out = append(out, d)
			}
		}
		return out
	})
	if len(s2Disps) != 2 {
		t.Fatalf("expected 2 stage 2 critique dispatches, got %d", len(s2Disps))
	}
	for _, d := range s2Disps {
		if _, _, _, err := e.SettleReply(group.SettleInput{DispatchID: d.ID, Body: "stage2-" + d.MemberAlias}); err != nil {
			t.Fatal(err)
		}
	}
	// Wait for Stage 3 summary dispatch and complete it.
	s3Disps := waitFor(func() []group.Dispatch {
		r, err := e.Store().Round(g.ID, res.Message.Code)
		if err != nil {
			return nil
		}
		var out []group.Dispatch
		for _, d := range r.Dispatches {
			msg, _ := e.Store().GetMessageByRef(g.ID, d.TriggerMsgCode)
			if msg.Intent == "summary" {
				out = append(out, d)
			}
		}
		return out
	})
	if len(s3Disps) != 1 || s3Disps[0].MemberAlias != "chair" {
		t.Fatalf("expected 1 chair summary dispatch, got %+v", s3Disps)
	}
	if _, _, _, err := e.SettleReply(group.SettleInput{DispatchID: s3Disps[0].ID, Body: "final synthesis"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-res.Done:
	case <-time.After(3 * time.Second):
		t.Fatal("council did not complete")
	}
	finalRound, _ := e.Store().Round(g.ID, res.Message.Code)
	sawComplete := false
	for _, msg := range finalRound.Messages {
		if msg.SenderType == group.SenderSystem && strings.Contains(msg.Body, "complete") {
			sawComplete = true
		}
	}
	if !sawComplete {
		t.Fatalf("expected completion system notice in %+v", finalRound.Messages)
	}

	// 2. Abort after Stage 1 failure (<2 replies).
	abortRes, err := m.StartCouncil(context.Background(), CouncilRequest{
		GroupRef:  g.ID,
		Reviewers: []string{"alice", "bob"},
		Chair:     "chair",
		Prompt:    "Second council",
		Anonymous: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _, _, _ = e.SettleReply(group.SettleInput{DispatchID: abortRes.Dispatches[0].ID, Body: "only alice"})
	_, _, _ = e.MarkDispatchStatus(abortRes.Dispatches[1].ID, group.DispatchTimeout, "timed out")
	select {
	case <-abortRes.Done:
	case <-time.After(3 * time.Second):
		t.Fatal("aborted council did not exit")
	}
	abortedRound, _ := e.Store().Round(g.ID, abortRes.Message.Code)
	sawAbort := false
	for _, msg := range abortedRound.Messages {
		if msg.SenderType == group.SenderSystem && strings.Contains(msg.Body, "aborted after stage 1") {
			sawAbort = true
		}
	}
	if !sawAbort {
		t.Fatalf("expected stage 1 abort notice, got %+v", abortedRound.Messages)
	}

	// 3. Cancel via StopRoundDispatches.
	stopRes, err := m.StartCouncil(context.Background(), CouncilRequest{
		GroupRef:  g.ID,
		Reviewers: []string{"alice", "bob"},
		Chair:     "chair",
		Prompt:    "Third council",
		Anonymous: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.StopRoundDispatches(g.ID, stopRes.Message.Code, ""); err != nil {
		t.Fatal(err)
	}
	select {
	case <-stopRes.Done:
	case <-time.After(3 * time.Second):
		t.Fatal("stopped council did not exit")
	}
	stoppedRound, _ := e.Store().Round(g.ID, stopRes.Message.Code)
	sawCancel := false
	for _, msg := range stoppedRound.Messages {
		if msg.SenderType == group.SenderSystem && strings.Contains(msg.Body, "cancelled by stop") {
			sawCancel = true
		}
	}
	if !sawCancel {
		t.Fatalf("expected cancel notice, got %+v", stoppedRound.Messages)
	}
}

func TestCouncilAndCritiqueRPCOperatorCheck(t *testing.T) {
	m, _, g := groupFixture(t)
	if _, err := m.muxGroup(context.Background(), group.Request{
		Op:            "group.critique",
		Group:         g.ID,
		CallerPaneUID: "pn_alice",
	}); err == nil || !strings.Contains(err.Error(), "only the operator") {
		t.Fatalf("expected non-operator critique rejection, got %v", err)
	}
	if _, err := m.muxGroup(context.Background(), group.Request{
		Op:            "group.council",
		Group:         g.ID,
		Reviewers:     []string{"alice", "bob"},
		Chair:         "alice",
		Body:          "review",
		CallerPaneUID: "pn_alice",
	}); err == nil || !strings.Contains(err.Error(), "only the operator") {
		t.Fatalf("expected non-operator council rejection, got %v", err)
	}
}

func TestBlindCritiqueRootAndTriggerLineHidePeerMapping(t *testing.T) {
	m, e, g := groupFixture(t)
	if _, err := e.Store().AddMember(group.Member{GroupID: g.ID, Alias: "carol", AgentID: "gemini-cli", PaneUID: "pn_carol"}, false); err != nil {
		t.Fatal(err)
	}
	root, err := e.PostMessage(group.PostInput{
		GroupRef:   g.ID,
		SenderType: group.SenderHuman,
		Targets:    []string{"alice", "bob", "carol"},
		Body:       "@alice @bob @carol Audit auth middleware",
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range root.Dispatches {
		if _, _, _, err := e.SettleReply(group.SettleInput{DispatchID: d.ID, Body: "finding from " + d.MemberAlias}); err != nil {
			t.Fatal(err)
		}
	}
	crit, err := e.Critique(g.ID, root.Message.Code, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	members, err := e.Store().ListMembers(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	var alice group.Member
	for _, mem := range members {
		if mem.Alias == "alice" {
			alice = mem
		}
	}
	env := m.groups.dispatcher.buildContextEnvelope(g, members, alice, crit.Message, crit.Dispatches[0], false)
	if strings.Contains(env, "@bob") || strings.Contains(env, "@carol") {
		t.Fatalf("anonymous critique envelope leaked peer alias:\n%s", env)
	}
	// Root prompt must use uniform [peer], never [Response X] bijection.
	rootStart := strings.Index(env, "<human_message")
	rootEnd := strings.Index(env, "</human_message>")
	if rootStart < 0 || rootEnd < rootStart {
		t.Fatalf("missing root human_message in critique envelope:\n%s", env)
	}
	rootSection := env[rootStart:rootEnd]
	if strings.Contains(rootSection, "[Response ") {
		t.Fatalf("root prompt leaked [Response X] label mapping:\n%s", rootSection)
	}
	if !strings.Contains(rootSection, "[peer]") {
		t.Fatalf("expected uniform [peer] redaction in root prompt:\n%s", rootSection)
	}
	// Compact trigger line for external CLIs must not leak peer @aliases.
	trigLine := buildCompactTriggerLine(g, crit.Message, crit.Dispatches[0], alice)
	if strings.Contains(trigLine, "@bob") || strings.Contains(trigLine, "@carol") {
		t.Fatalf("compact trigger line leaked peer alias: %q", trigLine)
	}
}

func TestStartCouncilPreflightBudgetAndArchivedGroup(t *testing.T) {
	m, e, g := groupFixture(t)
	if _, err := e.Store().UpdateGroupPolicy(g.ID, group.GroupPolicy{MaxDispatchesPerRound: 4}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.StartCouncil(context.Background(), CouncilRequest{
		GroupRef:  g.ID,
		Reviewers: []string{"alice", "bob"},
		Chair:     "alice",
		Prompt:    "check",
		Anonymous: true,
	}); err == nil || !strings.Contains(err.Error(), "maxDispatchesPerRound") {
		t.Fatalf("expected preflight maxDispatchesPerRound error, got %v", err)
	}

	if _, err := m.ArchiveGroup(g.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := m.StartCouncil(context.Background(), CouncilRequest{
		GroupRef:  g.ID,
		Reviewers: []string{"alice", "bob"},
		Chair:     "alice",
		Prompt:    "check archived",
		Anonymous: true,
	}); !errors.Is(err, group.ErrGroupArchived) {
		t.Fatalf("expected ErrGroupArchived, got %v", err)
	}
}

func TestTieredSummaryContextLongAliasesTightBudget(t *testing.T) {
	longA := "reviewer-alpha-security-01"
	longB := "reviewer-beta-concurrency-02"
	longC := "reviewer-gamma-regression-03"
	r := group.Round{
		Root: 1,
		Messages: []group.Message{
			{GroupSeq: 1, Code: "m1", RoundSeq: 1, SenderType: group.SenderHuman, SenderAlias: "human", Body: "Audit everything carefully"},
			{GroupSeq: 2, Code: "m2", RoundSeq: 1, SenderType: group.SenderAgent, SenderAlias: longA, Body: strings.Repeat("initial A ", 20)},
			{GroupSeq: 3, Code: "m3", RoundSeq: 1, SenderType: group.SenderAgent, SenderAlias: longB, Body: strings.Repeat("initial B ", 20)},
			{GroupSeq: 4, Code: "m4", RoundSeq: 1, SenderType: group.SenderAgent, SenderAlias: longC, Body: strings.Repeat("initial C ", 20)},
			{GroupSeq: 5, Code: "m5", RoundSeq: 1, SenderType: group.SenderHuman, SenderAlias: "human", Intent: group.IntentCritique, Body: "Cross-critique"},
			{GroupSeq: 6, Code: "m6", RoundSeq: 1, SenderType: group.SenderAgent, SenderAlias: longA, ReplyToCode: "m5", Body: strings.Repeat("critique A ", 20)},
			{GroupSeq: 7, Code: "m7", RoundSeq: 1, SenderType: group.SenderAgent, SenderAlias: longB, ReplyToCode: "m5", Body: strings.Repeat("critique B ", 20)},
			{GroupSeq: 8, Code: "m8", RoundSeq: 1, SenderType: group.SenderAgent, SenderAlias: longC, ReplyToCode: "m5", Body: strings.Repeat("critique C ", 20)},
		},
	}
	trig := group.Message{GroupSeq: 9, Code: "m9", RoundSeq: 1, Intent: "summary"}
	// Tight budget that previously starved Stage 2 under the hardcoded 96-byte floor.
	got := summaryContext(r, trig, 1100)
	if got == "" {
		t.Fatal("expected tieredSummaryContext to succeed with long aliases and tight budget")
	}
	if !strings.Contains(got, "Stage 1 — Initial reviews:") || !strings.Contains(got, "Stage 2 — Cross-critiques:") {
		t.Fatalf("missing stage sections:\n%s", got)
	}
}

func TestBlindCritiqueRenameSelfExclusionAndDecisionSendBlock(t *testing.T) {
	m, e, g := groupFixture(t)
	if _, err := e.Store().AddMember(group.Member{GroupID: g.ID, Alias: "carol", AgentID: "gemini-cli", PaneUID: "pn_carol"}, false); err != nil {
		t.Fatal(err)
	}
	root, err := e.PostMessage(group.PostInput{
		GroupRef:   g.ID,
		SenderType: group.SenderHuman,
		Targets:    []string{"alice", "bob", "carol"},
		Body:       "@alice @bob @carol Audit auth",
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range root.Dispatches {
		if _, _, _, err := e.SettleReply(group.SettleInput{DispatchID: d.ID, Body: "S1_BODY_" + strings.ToUpper(d.MemberAlias)}); err != nil {
			t.Fatal(err)
		}
	}
	// Rename alice -> alpha before Stage 2.
	if _, err := e.Store().UpdateMember(g.ID, "alice", func(mem *group.Member) error {
		mem.Alias = "alpha"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	crit, err := e.Critique(g.ID, root.Message.Code, []string{"alpha", "bob", "carol"}, true)
	if err != nil {
		t.Fatal(err)
	}
	members, err := e.Store().ListMembers(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	var alpha group.Member
	for _, mem := range members {
		if mem.Alias == "alpha" {
			alpha = mem
		}
	}
	env := m.groups.dispatcher.buildContextEnvelope(g, members, alpha, crit.Message, crit.Dispatches[0], false)
	if strings.Contains(env, "S1_BODY_ALICE") {
		t.Fatalf("renamed reviewer @alpha received own Stage 1 reply:\n%s", env)
	}

	// Blind dispatch must block group.decisions and group.send for active member.
	for _, op := range []string{"group.decisions", "group.send"} {
		if _, err := m.muxGroup(context.Background(), group.Request{
			Op:            op,
			Group:         g.ID,
			Body:          "probe @bob",
			CallerPaneUID: "pn_bob",
		}); err == nil || !strings.Contains(err.Error(), "blind") {
			t.Fatalf("expected %s blocked during blind critique, got %v", op, err)
		}
	}

	// Event subscription replay must suppress group.* events for non-operator
	// callers during blind critique and for cross-group callers.
	var received []string
	err = m.handleSubscribeEvents(context.Background(), daemon.MuxSubscribeRequest{
		Kind:          "events",
		Types:         []string{"group.message", "group.dispatch"},
		Replay:        true,
		NoFollow:      true,
		CallerPaneUID: "pn_bob",
	}, func(raw json.RawMessage) error {
		if len(raw) > 0 {
			received = append(received, string(raw))
		}
		return nil
	})
	if err != nil {
		t.Fatalf("handleSubscribeEvents: %v", err)
	}
	if len(received) != 0 {
		t.Fatalf("expected blind-phase group events suppressed, got %v", received)
	}
}
