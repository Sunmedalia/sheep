package group

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestCritiqueValidationAndNoHandoff(t *testing.T) {
	p := DefaultPolicy()
	e, g := discussion(t, p)
	if _, err := e.store.AddMember(Member{GroupID: g.ID, Alias: "carol", AgentID: "gemini", PaneUID: "pn_carol"}, false); err != nil {
		t.Fatal(err)
	}

	root, err := e.PostMessage(PostInput{GroupRef: g.ID, SenderType: SenderHuman, Body: "@alice @bob review auth"})
	if err != nil || len(root.Dispatches) != 2 {
		t.Fatalf("post root: %+v %v", root, err)
	}
	// Active dispatches must block critique.
	if _, err := e.Critique(g.ID, root.Message.Code, nil, true); err == nil {
		t.Fatal("expected critique to fail while dispatches are active")
	}

	// Only 1 replied (bob failed) -> fewer than 2 distinct initial replies.
	if _, _, ok, err := e.SettleReply(SettleInput{DispatchID: root.Dispatches[0].ID, Body: "alice finding"}); err != nil || !ok {
		t.Fatalf("settle alice: %v", err)
	}
	if _, _, err := e.MarkDispatchStatus(root.Dispatches[1].ID, DispatchFailed, "boom"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Critique(g.ID, root.Message.Code, nil, true); err == nil {
		t.Fatal("expected critique to fail with only 1 initial reply")
	}

	// Follow-up from bob within the same round supplies the 2nd distinct reviewer.
	follow, err := e.PostMessage(PostInput{GroupRef: g.ID, SenderType: SenderHuman, ReplyToRef: root.Message.Code, Body: "@bob retry please"})
	if err != nil || len(follow.Dispatches) != 1 {
		t.Fatalf("follow up: %+v %v", follow, err)
	}
	if _, _, ok, err := e.SettleReply(SettleInput{DispatchID: follow.Dispatches[0].ID, Body: "bob finding"}); err != nil || !ok {
		t.Fatalf("settle bob: %v", err)
	}

	// Critique defaults to anonymous=true and participating initial reviewers.
	crit, err := e.Critique(g.ID, root.Message.Code, nil, true)
	if err != nil {
		t.Fatalf("critique failed: %v", err)
	}
	if crit.Message.Intent != IntentCritique || !CritiqueIsAnonymous(crit.Message) {
		t.Fatalf("unexpected critique message: %+v", crit.Message)
	}
	if crit.Message.RoundSeq != root.Message.GroupSeq {
		t.Fatalf("expected same roundSeq %d, got %d", root.Message.GroupSeq, crit.Message.RoundSeq)
	}
	if len(crit.Dispatches) != 2 {
		t.Fatalf("expected 2 critique dispatches, got %d", len(crit.Dispatches))
	}

	// Explicit handoff during critique must be rejected.
	if _, _, ok, err := e.SettleReply(SettleInput{DispatchID: crit.Dispatches[0].ID, Body: "pass to @carol", HandoffTo: []string{"carol"}}); err == nil || ok {
		t.Fatalf("expected critique handoff rejection, got ok=%v err=%v", ok, err)
	}

	// Plain @carol mention in critique reply must never schedule a handoff.
	m, _, ok, err := e.SettleReply(SettleInput{DispatchID: crit.Dispatches[0].ID, Body: "disagree with @carol and @bob"})
	if err != nil || !ok {
		t.Fatalf("settle critique: %v", err)
	}
	if m.Intent == "handoff" {
		t.Fatalf("critique reply unexpectedly scheduled handoff: %+v", m)
	}
	r, err := e.store.Round(g.ID, root.Message.Code)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Dispatches) != 5 { // 2 initial + 1 follow + 2 critique
		t.Fatalf("unexpected dispatch count (possible leaked handoff): %d", len(r.Dispatches))
	}
}

func TestAnonymizeAndRedactPeerResponses(t *testing.T) {
	initial := []Message{
		{GroupSeq: 2, Code: "m2", SenderType: SenderAgent, SenderAlias: "alice", SenderAgentID: "claude", SenderPaneUID: "pn_alice", Body: "I saw a bug similar to @bob's report."},
		{GroupSeq: 3, Code: "m3", SenderType: SenderAgent, SenderAlias: "bob", SenderAgentID: "codex", SenderPaneUID: "pn_bob", Body: "Checked @alice and @carol notes."},
		{GroupSeq: 4, Code: "m4", SenderType: SenderAgent, SenderAlias: "carol", SenderAgentID: "gemini", SenderPaneUID: "pn_carol", Body: "Email test@example.com should stay intact."},
	}
	members := []Member{
		{Alias: "alice", AgentID: "claude"},
		{Alias: "bob", AgentID: "codex"},
		{Alias: "carol", AgentID: "gemini"},
	}

	entries, mapA := AnonymizePeerResponses("root1", "trig1", "alice", initial, true)
	if len(entries) != 2 {
		t.Fatalf("expected self excluded leaving 2 peers, got %d", len(entries))
	}
	for i, e := range entries {
		wantLabel := "Response " + string(rune('A'+i))
		if e.Label != wantLabel {
			t.Fatalf("expected label %q, got %q", wantLabel, e.Label)
		}
		if e.Alias != "" || e.AgentID != "" {
			t.Fatalf("anonymous entry leaked identity: %+v", e)
		}
		if e.Message.SenderPaneUID == "pn_alice" {
			t.Fatal("self reply was not excluded")
		}
	}

	// Deterministic across calls.
	entries2, _ := AnonymizePeerResponses("root1", "trig1", "alice", initial, true)
	if entries[0].Message.Code != entries2[0].Message.Code || entries[1].Message.Code != entries2[1].Message.Code {
		t.Fatal("anonymous shuffle was not deterministic")
	}

	redacted := RedactPeerMentions("Check @bob and @carol and test@example.com and @alice", mapA, members, "alice")
	if strings.Contains(redacted, "@bob") || strings.Contains(redacted, "@carol") {
		t.Fatalf("peer mentions not redacted: %q", redacted)
	}
	if !strings.Contains(redacted, "[Response ") || !strings.Contains(redacted, "test@example.com") || !strings.Contains(redacted, "@alice") {
		t.Fatalf("unexpected redaction result: %q", redacted)
	}

	// Adjacent and punctuation-prefixed mentions must also be redacted.
	adj := RedactPeerMentions("@bob@carol @bob/@carol done.@bob -@carol _@bob test@example.com", mapA, members, "alice")
	if strings.Contains(adj, "@bob") || strings.Contains(adj, "@carol") {
		t.Fatalf("adjacent/punctuated peer mentions not redacted: %q", adj)
	}
	if !strings.Contains(adj, "test@example.com") {
		t.Fatalf("email should remain intact: %q", adj)
	}

	// Markdown emphasis (_@bob_, __@bob__, @bob--) and unredacted adjacent (@alice@bob, @all@bob).
	md := RedactPeerMentions("_@bob_ __@carol__ @bob-- @alice@bob @all@carol @codex_bot test@example.com", mapA, members, "alice")
	for _, leaked := range []string{"@bob", "@carol"} {
		if strings.Contains(md, leaked) {
			t.Fatalf("Markdown/adjacent mention %s leaked in %q", leaked, md)
		}
	}
	if !strings.Contains(md, "@alice") || !strings.Contains(md, "@all") || !strings.Contains(md, "@codex_bot") || !strings.Contains(md, "test@example.com") {
		t.Fatalf("non-peer tokens unexpectedly modified: %q", md)
	}

	// Attributed mode preserves chronological order and alias/agentId.
	attr, _ := AnonymizePeerResponses("root1", "trig1", "alice", initial, false)
	if len(attr) != 2 || attr[0].Alias != "bob" || attr[0].AgentID != "codex" || attr[1].Alias != "carol" {
		t.Fatalf("unexpected attributed entries: %+v", attr)
	}
}

func TestSplitRoundStages(t *testing.T) {
	r := Round{
		Root: 1,
		Messages: []Message{
			{GroupSeq: 1, Code: "m1", SenderType: SenderHuman, Body: "root question"},
			{GroupSeq: 2, Code: "m2", SenderType: SenderAgent, SenderAlias: "alice", SenderPaneUID: "p1", ReplyToCode: "m1", Body: "alice v1"},
			{GroupSeq: 3, Code: "m3", SenderType: SenderAgent, SenderAlias: "alice", SenderPaneUID: "p1", ReplyToCode: "m1", Body: "alice v2"},
			{GroupSeq: 4, Code: "m4", SenderType: SenderAgent, SenderAlias: "bob", SenderPaneUID: "p2", ReplyToCode: "m1", Body: "bob v1"},
			{GroupSeq: 5, Code: "m5", SenderType: SenderSystem, Intent: IntentCouncil, ReplyToCode: "m1", Body: "stage notice"},
			{GroupSeq: 6, Code: "m6", SenderType: SenderHuman, Intent: IntentCritique, ReplyToCode: "m1", Body: "critique trigger"},
			{GroupSeq: 7, Code: "m7", SenderType: SenderAgent, SenderAlias: "alice", SenderPaneUID: "p1", ReplyToCode: "m6", Body: "alice critique"},
			{GroupSeq: 8, Code: "m8", SenderType: SenderAgent, SenderAlias: "bob", SenderPaneUID: "p2", ReplyToCode: "m6", Body: "bob critique"},
			{GroupSeq: 9, Code: "m9", SenderType: SenderHuman, Intent: "summary", ReplyToCode: "m1", Body: "summary trigger"},
		},
	}
	stages := SplitRoundStages(r, 9)
	if stages.Root == nil || stages.Root.GroupSeq != 1 {
		t.Fatalf("unexpected root: %+v", stages.Root)
	}
	if len(stages.Initial) != 2 || stages.Initial[0].Body != "alice v2" || stages.Initial[1].Body != "bob v1" {
		t.Fatalf("unexpected initial stage: %+v", stages.Initial)
	}
	if len(stages.Critiques) != 2 || stages.Critiques[0].Body != "alice critique" || stages.Critiques[1].Body != "bob critique" {
		t.Fatalf("unexpected critique stage: %+v", stages.Critiques)
	}
}

func TestCritiqueTriggerBodyAndTargets(t *testing.T) {
	p := DefaultPolicy()
	e, g := discussion(t, p)
	if _, err := e.store.AddMember(Member{GroupID: g.ID, Alias: "chair", AgentID: "dodo", PaneUID: "pn_chair"}, false); err != nil {
		t.Fatal(err)
	}
	root, err := e.PostMessage(PostInput{GroupRef: g.ID, SenderType: SenderHuman, Body: "@alice @bob review"})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range root.Dispatches {
		if _, _, _, err := e.SettleReply(SettleInput{DispatchID: d.ID, Body: "initial finding"}); err != nil {
			t.Fatal(err)
		}
	}
	crit, err := e.Critique(g.ID, root.Message.Code, []string{"@chair"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if CritiqueIsAnonymous(crit.Message) {
		t.Fatal("expected attributed critique")
	}
	if len(crit.Dispatches) != 1 || crit.Dispatches[0].MemberAlias != "chair" {
		t.Fatalf("unexpected targeted critique dispatches: %+v", crit.Dispatches)
	}
}

func TestHasBlindActiveDispatchAttributedCritiqueAllowed(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "groups.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	e := NewEngine(s, nil)
	pol := DefaultPolicy()
	pol.DispatchMode = DispatchModeIndependent
	g, err := s.CreateGroup("blind-check", "", 1, pol)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range []string{"alice", "bob"} {
		if _, err := s.AddMember(Member{GroupID: g.ID, Alias: a, AgentID: a, PaneUID: "pn_" + a}, false); err != nil {
			t.Fatal(err)
		}
	}
	r1, err := e.PostMessage(PostInput{GroupRef: g.ID, SenderType: SenderHuman, Body: "@alice @bob initial"})
	if err != nil {
		t.Fatal(err)
	}
	if blind, err := s.HasBlindActiveDispatchForPane(g.ID, "pn_alice"); err != nil || !blind {
		t.Fatalf("expected blind=true during independent Stage 1, got blind=%v err=%v", blind, err)
	}
	for _, d := range r1.Dispatches {
		if _, _, _, err := e.SettleReply(SettleInput{DispatchID: d.ID, Body: "reply " + d.MemberAlias}); err != nil {
			t.Fatal(err)
		}
	}
	// Attributed critique (--no-anonymous) must NOT block read tools.
	if _, err := e.Critique(g.ID, r1.Message.Code, nil, false); err != nil {
		t.Fatal(err)
	}
	if blind, err := s.HasBlindActiveDispatchForPane(g.ID, "pn_alice"); err != nil || blind {
		t.Fatalf("expected blind=false during attributed critique, got blind=%v err=%v", blind, err)
	}
}
