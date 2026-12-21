package core

import (
	"fmt"
	"strings"
	"testing"

	"dodo/internal/group"
)

func TestPinnedDecisionsInjectionAndDedup(t *testing.T) {
	m, e, g := groupFixture(t)
	post := func(in group.PostInput) group.PostResult {
		t.Helper()
		in.GroupRef = g.ID
		r, err := e.PostMessage(in)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}

	root := post(group.PostInput{SenderType: group.SenderHuman, Body: "architecture kickoff"})
	early := post(group.PostInput{
		SenderType: group.SenderHuman,
		ReplyToRef: root.Message.Code,
		Intent:     "decision",
		Body:       "EARLY_PINNED_DECISION use SQLite WAL mode",
	})
	post(group.PostInput{
		SenderType:  group.SenderAgent,
		SenderAlias: "alice",
		ReplyToRef:  root.Message.Code,
		Intent:      "decision",
		Body:        "UNCONFIRMED_AGENT_DECISION ignore me",
	})
	// Push early decision well outside ContextWindowMsgs (20).
	for i := 0; i < 25; i++ {
		post(group.PostInput{SenderType: group.SenderHuman, Body: fmt.Sprintf("chatter %02d", i)})
	}
	recent := post(group.PostInput{
		SenderType: group.SenderHuman,
		ReplyToRef: root.Message.Code,
		Intent:     "decision",
		Body:       "RECENT_PINNED_DECISION keep schema v4",
	})
	trig := post(group.PostInput{SenderType: group.SenderHuman, Body: "@alice what is next?"})
	// Future decision after trigger must NOT appear.
	post(group.PostInput{
		SenderType: group.SenderHuman,
		ReplyToRef: root.Message.Code,
		Intent:     "decision",
		Body:       "FUTURE_DECISION_HIDDEN",
	})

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
	env := m.groups.dispatcher.buildContextEnvelope(g, members, alice, trig.Message, trig.Dispatches[0], false)

	membersIdx := strings.Index(env, "Members: ")
	decIdx := strings.Index(env, "<group_decisions>")
	discIdx := strings.Index(env, "Discussion context:")
	if membersIdx < 0 || decIdx < 0 || discIdx < 0 || !(membersIdx < decIdx && decIdx < discIdx) {
		t.Fatalf("expected <group_decisions> between Members and Discussion context:\n%s", env)
	}
	if strings.Count(env, "EARLY_PINNED_DECISION") != 1 {
		t.Fatalf("expected early decision injected once:\n%s", env)
	}
	if strings.Count(env, "RECENT_PINNED_DECISION") != 1 {
		t.Fatalf("expected recent decision deduplicated out of Discussion context:\n%s", env)
	}
	if strings.Contains(env, "UNCONFIRMED_AGENT_DECISION") {
		t.Fatalf("agent decision leaked into <group_decisions>:\n%s", env)
	}
	if strings.Contains(env, "FUTURE_DECISION_HIDDEN") {
		t.Fatalf("future decision leaked into <group_decisions>:\n%s", env)
	}
	if !strings.Contains(env, early.Message.Code) || !strings.Contains(env, recent.Message.Code) {
		t.Fatalf("expected decision codes in envelope:\n%s", env)
	}

	// Independent mode must also receive pinned human decisions.
	ind := g
	ind.Policy.DispatchMode = group.DispatchModeIndependent
	indEnv := m.groups.dispatcher.buildContextEnvelope(ind, members, alice, trig.Message, trig.Dispatches[0], false)
	if !strings.Contains(indEnv, "<group_decisions>") || !strings.Contains(indEnv, "EARLY_PINNED_DECISION") || !strings.Contains(indEnv, "RECENT_PINNED_DECISION") {
		t.Fatalf("independent mode missing pinned decisions:\n%s", indEnv)
	}
	if strings.Contains(indEnv, "UNCONFIRMED_AGENT_DECISION") {
		t.Fatalf("independent mode leaked agent decision:\n%s", indEnv)
	}
}

func TestPinnedDecisionsQuotaAndTruncation(t *testing.T) {
	m, e, g := groupFixture(t)
	root, err := e.PostMessage(group.PostInput{GroupRef: g.ID, SenderType: group.SenderHuman, Body: "quota test"})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 12; i++ {
		if _, err := e.PostMessage(group.PostInput{
			GroupRef:   g.ID,
			SenderType: group.SenderHuman,
			ReplyToRef: root.Message.Code,
			Intent:     "decision",
			Body:       fmt.Sprintf("DEC_%02d %s", i, strings.Repeat("a", 300)),
		}); err != nil {
			t.Fatal(err)
		}
	}
	trig, err := e.PostMessage(group.PostInput{GroupRef: g.ID, SenderType: group.SenderHuman, Body: "@alice check"})
	if err != nil {
		t.Fatal(err)
	}

	pol := g.Policy.Normalize()
	res := m.groups.dispatcher.renderPinnedDecisions(g, trig.Message, pol)
	quota := min(pol.ContextMaxBytes/5, groupDecisionsMaxBytes)
	if len(res.block) == 0 || len(res.block) > quota {
		t.Fatalf("expected non-empty block within quota %d, got %d bytes", quota, len(res.block))
	}
	if !strings.Contains(res.block, "earlier decision(s) omitted") {
		t.Fatalf("expected omitted count notice:\n%s", res.block)
	}
	if !strings.Contains(res.block, "DEC_11") || strings.Contains(res.block, "DEC_00") {
		t.Fatalf("expected newest decisions kept and oldest omitted:\n%s", res.block)
	}

	// Single huge newest decision is safely truncated on UTF-8 / entity boundary.
	hugeBody := strings.Repeat("决策<&", 1000)
	if _, err := e.PostMessage(group.PostInput{
		GroupRef:   g.ID,
		SenderType: group.SenderHuman,
		ReplyToRef: root.Message.Code,
		Intent:     "decision",
		Body:       hugeBody,
	}); err != nil {
		t.Fatal(err)
	}
	trig2, err := e.PostMessage(group.PostInput{GroupRef: g.ID, SenderType: group.SenderHuman, Body: "@alice after huge"})
	if err != nil {
		t.Fatal(err)
	}
	res2 := m.groups.dispatcher.renderPinnedDecisions(g, trig2.Message, pol)
	if len(res2.block) == 0 || len(res2.block) > quota {
		t.Fatalf("huge decision exceeded quota %d: got %d bytes", quota, len(res2.block))
	}
	if !strings.Contains(res2.block, "(truncated)") || strings.Contains(res2.block, "\uFFFD") {
		t.Fatalf("expected clean UTF-8 truncation:\n%s", res2.block)
	}
}

func TestPinnedDecisionsSummaryDedup(t *testing.T) {
	m, e, g := groupFixture(t)
	root, err := e.PostMessage(group.PostInput{GroupRef: g.ID, SenderType: group.SenderHuman, Body: "@alice review"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := e.SettleReply(group.SettleInput{DispatchID: root.Dispatches[0].ID, Body: "alice review output"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.PostMessage(group.PostInput{
		GroupRef:   g.ID,
		SenderType: group.SenderHuman,
		ReplyToRef: root.Message.Code,
		Intent:     "decision",
		Body:       "SUMMARY_DEDUP_DECISION",
	}); err != nil {
		t.Fatal(err)
	}
	sum, err := e.Summarize(g.ID, root.Message.Code, "bob")
	if err != nil {
		t.Fatal(err)
	}
	members, err := e.Store().ListMembers(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	var bob group.Member
	for _, mem := range members {
		if mem.Alias == "bob" {
			bob = mem
		}
	}
	env := m.groups.dispatcher.buildContextEnvelope(g, members, bob, sum.Message, sum.Dispatches[0], false)
	if strings.Count(env, "SUMMARY_DEDUP_DECISION") != 1 {
		t.Fatalf("expected decision once in summary envelope:\n%s", env)
	}
}

func TestGroupRPCDecisionsAndOperatorGuard(t *testing.T) {
	m, e, g := groupFixture(t)
	root, err := e.PostMessage(group.PostInput{GroupRef: g.ID, SenderType: group.SenderHuman, Body: "@alice hello"})
	if err != nil {
		t.Fatal(err)
	}
	// Mark trigger dispatch replied so active list stays clear.
	if _, _, _, err := e.SettleReply(group.SettleInput{DispatchID: root.Dispatches[0].ID, Body: "hi"}); err != nil {
		t.Fatal(err)
	}

	// Agent pane must be rejected for group.decision.
	if _, err := m.muxGroup(t.Context(), group.Request{
		Op:            "group.decision",
		Group:         g.ID,
		CallerPaneUID: root.Dispatches[0].PaneUID,
		Body:          "unauthorized decision",
	}); err == nil {
		t.Fatal("expected agent caller to be rejected for group.decision")
	}

	// Operator records a decision mentioning @alice — must NOT wake any agent.
	resp, err := m.muxGroup(t.Context(), group.Request{
		Op:    "group.decision",
		Group: g.ID,
		Body:  "@alice ship v1",
	})
	if err != nil {
		t.Fatalf("group.decision failed: %v", err)
	}
	if !resp.OK || resp.Message == nil || resp.Message.Intent != "decision" || resp.Message.SenderType != group.SenderHuman || resp.Message.RoundSeq != root.Message.GroupSeq {
		t.Fatalf("unexpected group.decision response: %+v", resp)
	}
	active, err := e.Store().ActiveDispatches(g.ID)
	if err != nil || len(active) != 0 {
		t.Fatalf("decision unexpectedly woke agent(s): %+v err=%v", active, err)
	}

	// group.decisions lists recorded decisions and supports round filter.
	listResp, err := m.muxGroup(t.Context(), group.Request{
		Op:       "group.decisions",
		Group:    g.ID,
		RoundRef: root.Message.Code,
		Limit:    10,
	})
	if err != nil {
		t.Fatalf("group.decisions failed: %v", err)
	}
	if !listResp.OK || len(listResp.Messages) != 1 || listResp.Messages[0].Code != resp.Message.Code {
		t.Fatalf("unexpected group.decisions response: %+v", listResp)
	}
}
