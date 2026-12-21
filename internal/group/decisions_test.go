package group

import (
	"fmt"
	"testing"
)

func TestListDecisionsAndPinnedDecisions(t *testing.T) {
	e, g := discussion(t, DefaultPolicy())
	s := e.Store()

	// Empty group.
	if got, err := s.ListDecisions(g.ID, 0, 0); err != nil || len(got) != 0 {
		t.Fatalf("empty ListDecisions: got=%v err=%v", got, err)
	}
	if count, err := s.CountDecisions(g.ID); err != nil || count != 0 {
		t.Fatalf("empty CountDecisions: got=%d err=%v", count, err)
	}
	if _, err := s.ListDecisions("missing-group", 0, 10); err == nil {
		t.Fatal("expected error for missing group")
	}

	// Create two rounds and interleave normal messages, human decisions, and an agent message with intent=decision.
	r1 := postRoundMessage(t, e, g, "round 1 start", "")
	r2 := postRoundMessage(t, e, g, "round 2 start", "")
	d1, err := e.PostMessage(PostInput{GroupRef: g.ID, SenderType: SenderHuman, ReplyToRef: r1.Message.Code, Intent: "decision", Body: "r1 decision one"})
	if err != nil {
		t.Fatal(err)
	}
	agentDec, err := e.PostMessage(PostInput{GroupRef: g.ID, SenderType: SenderAgent, SenderAlias: "alice", ReplyToRef: r1.Message.Code, Intent: "decision", Body: "agent claim"})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 25; i++ {
		if _, err := e.PostMessage(PostInput{
			GroupRef:   g.ID,
			SenderType: SenderHuman,
			ReplyToRef: r2.Message.Code,
			Intent:     "decision",
			Body:       fmt.Sprintf("r2 decision %02d", i),
		}); err != nil {
			t.Fatal(err)
		}
	}

	// Default limit (20) returns the latest 20 in ascending group_seq order.
	latest, err := s.ListDecisions(g.ID, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(latest) != DefaultDecisionsLimit {
		t.Fatalf("expected %d decisions, got %d", DefaultDecisionsLimit, len(latest))
	}
	for i := 1; i < len(latest); i++ {
		if latest[i].GroupSeq <= latest[i-1].GroupSeq {
			t.Fatalf("not sorted ascending: %d <= %d", latest[i].GroupSeq, latest[i-1].GroupSeq)
		}
	}
	if latest[len(latest)-1].Body != "r2 decision 24" || latest[0].Body != "r2 decision 05" {
		t.Fatalf("unexpected default window: first=%q last=%q", latest[0].Body, latest[len(latest)-1].Body)
	}

	// Filter by roundSeq (excludes untrusted agent decision).
	r1Decs, err := s.ListDecisions(g.ID, r1.Message.GroupSeq, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(r1Decs) != 1 || r1Decs[0].Code != d1.Message.Code {
		t.Fatalf("unexpected round 1 decisions: %+v", r1Decs)
	}

	// CountDecisions counts confirmed human intent=decision rows only.
	if count, err := s.CountDecisions(g.ID); err != nil || count != 26 {
		t.Fatalf("expected 26 human decisions, got %d err=%v", count, err)
	}

	// PinnedDecisions excludes agent decisions and messages at or after beforeSeq.
	pinned, total, err := s.PinnedDecisions(g.ID, agentDec.Message.GroupSeq, 10)
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(pinned) != 1 || pinned[0].Code != d1.Message.Code {
		t.Fatalf("expected only d1 before agentDec, got total=%d pinned=%+v", total, pinned)
	}
	pinnedAll, totalAll, err := s.PinnedDecisions(g.ID, 9999, 5)
	if err != nil {
		t.Fatal(err)
	}
	if totalAll != 26 || len(pinnedAll) != 5 {
		t.Fatalf("expected total=26 (excluding agent) and len=5, got total=%d len=%d", totalAll, len(pinnedAll))
	}
	for _, m := range pinnedAll {
		if m.SenderType != SenderHuman || m.Intent != "decision" {
			t.Fatalf("non-human or non-decision leaked into PinnedDecisions: %+v", m)
		}
	}
	if pinnedAll[0].Body != "r2 decision 20" || pinnedAll[4].Body != "r2 decision 24" {
		t.Fatalf("unexpected pinned window: first=%q last=%q", pinnedAll[0].Body, pinnedAll[4].Body)
	}
}
