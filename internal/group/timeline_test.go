package group

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func TestListMessagesBeforePagination(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "groups.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	g, err := s.CreateGroup("paged", "", 1, DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	eng := NewEngine(s, nil)

	// Empty group.
	msgs, hasMore, err := s.ListMessagesBefore(g.ID, 0, 10)
	if err != nil || len(msgs) != 0 || hasMore {
		t.Fatalf("empty group got msgs=%d hasMore=%v err=%v", len(msgs), hasMore, err)
	}

	for i := 1; i <= 25; i++ {
		if _, err := eng.PostMessage(PostInput{
			GroupRef:    g.ID,
			SenderType:  SenderHuman,
			SenderAlias: "human",
			Body:        fmt.Sprintf("msg-%02d", i),
		}); err != nil {
			t.Fatal(err)
		}
	}

	// Page 1: latest 10 (16..25), hasMore=true.
	p1, more1, err := s.ListMessagesBefore(g.ID, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(p1) != 10 || !more1 {
		t.Fatalf("page1 got len=%d hasMore=%v", len(p1), more1)
	}
	if p1[0].GroupSeq != 16 || p1[9].GroupSeq != 25 {
		t.Fatalf("page1 range got %d..%d, want 16..25", p1[0].GroupSeq, p1[9].GroupSeq)
	}

	// Page 2: strictly before 16 (6..15), hasMore=true.
	p2, more2, err := s.ListMessagesBefore(g.ID, p1[0].GroupSeq, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(p2) != 10 || !more2 {
		t.Fatalf("page2 got len=%d hasMore=%v", len(p2), more2)
	}
	if p2[0].GroupSeq != 6 || p2[9].GroupSeq != 15 {
		t.Fatalf("page2 range got %d..%d, want 6..15", p2[0].GroupSeq, p2[9].GroupSeq)
	}

	// Page 3: strictly before 6 (1..5), hasMore=false.
	p3, more3, err := s.ListMessagesBefore(g.ID, p2[0].GroupSeq, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(p3) != 5 || more3 {
		t.Fatalf("page3 got len=%d hasMore=%v", len(p3), more3)
	}
	if p3[0].GroupSeq != 1 || p3[4].GroupSeq != 5 {
		t.Fatalf("page3 range got %d..%d, want 1..5", p3[0].GroupSeq, p3[4].GroupSeq)
	}

	// Exact boundary: beforeSeq=1 returns empty, hasMore=false.
	p4, more4, err := s.ListMessagesBefore(g.ID, 1, 10)
	if err != nil || len(p4) != 0 || more4 {
		t.Fatalf("beforeSeq=1 got len=%d hasMore=%v err=%v", len(p4), more4, err)
	}

	// Exact fit: limit=25 returns all 25 with hasMore=false.
	all, moreAll, err := s.ListMessagesBefore(g.ID, 0, 25)
	if err != nil || len(all) != 25 || moreAll {
		t.Fatalf("exact fit got len=%d hasMore=%v err=%v", len(all), moreAll, err)
	}
}

func TestSearchMessagesEscapesLikeWildcards(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "groups.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	g, err := s.CreateGroup("search", "", 1, DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	eng := NewEngine(s, nil)

	m1, err := eng.PostMessage(PostInput{GroupRef: g.ID, SenderType: SenderHuman, Body: "100% coverage achieved"})
	if err != nil {
		t.Fatal(err)
	}
	m2, err := eng.PostMessage(PostInput{GroupRef: g.ID, SenderType: SenderAgent, SenderAlias: "codex_bot", Body: "checked path C:\\temp\\foo"})
	if err != nil {
		t.Fatal(err)
	}
	m3, err := eng.PostMessage(PostInput{GroupRef: g.ID, SenderType: SenderHuman, Body: "1000 unrelated items and codexXbot"})
	if err != nil {
		t.Fatal(err)
	}
	m4, err := eng.PostMessage(PostInput{GroupRef: g.ID, SenderType: SenderHuman, Body: "100% second hit"})
	if err != nil {
		t.Fatal(err)
	}

	// Blank query returns empty without error.
	if res, err := s.SearchMessages(g.ID, "   ", 10); err != nil || len(res) != 0 {
		t.Fatalf("blank query got %v %v", res, err)
	}

	// Literal '%' must NOT match '1000'. Results ordered newest-first.
	pct, err := s.SearchMessages(g.ID, "100%", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(pct) != 2 || pct[0].Code != m4.Message.Code || pct[1].Code != m1.Message.Code {
		t.Fatalf("percent search got %+v, want [%s %s]", pct, m4.Message.Code, m1.Message.Code)
	}

	// Limit respected.
	pctOne, err := s.SearchMessages(g.ID, "100%", 1)
	if err != nil || len(pctOne) != 1 || pctOne[0].Code != m4.Message.Code {
		t.Fatalf("percent limit=1 got %+v err=%v", pctOne, err)
	}

	// Literal '_' must NOT match 'X' in 'codexXbot'.
	under, err := s.SearchMessages(g.ID, "codex_bot", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(under) != 1 || under[0].Code != m2.Message.Code {
		t.Fatalf("underscore search got %+v, want [%s]", under, m2.Message.Code)
	}

	// Literal '\' escapes properly.
	bs, err := s.SearchMessages(g.ID, `C:\temp\foo`, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(bs) != 1 || bs[0].Code != m2.Message.Code {
		t.Fatalf("backslash search got %+v, want [%s]", bs, m2.Message.Code)
	}

	// Search by message code.
	byCode, err := s.SearchMessages(g.ID, m3.Message.Code, 10)
	if err != nil || len(byCode) != 1 || byCode[0].Code != m3.Message.Code {
		t.Fatalf("code search got %+v err=%v", byCode, err)
	}

	// Search by @alias strips leading '@' for sender_alias match.
	byAlias, err := s.SearchMessages(g.ID, "@codex", 10)
	if err != nil || len(byAlias) == 0 {
		t.Fatalf("@alias search got %+v err=%v", byAlias, err)
	}
	foundCodexSender := false
	for _, msg := range byAlias {
		if strings.Contains(msg.SenderAlias, "codex") {
			foundCodexSender = true
		}
	}
	if !foundCodexSender {
		t.Fatalf("expected @codex search to match sender_alias containing codex, got %+v", byAlias)
	}

	// Blank query on nonexistent group must return ErrGroupNotFound.
	if _, err := s.SearchMessages("no-such-group", "   ", 10); err == nil {
		t.Fatal("expected ErrGroupNotFound for blank query on missing group")
	}

	// ListMessagesSince returns accurate hasMore for forward pagination.
	sincePage, more, err := s.ListMessagesSince(g.ID, 1, 2)
	if err != nil || len(sincePage) != 2 || !more {
		t.Fatalf("ListMessagesSince(1,2) got len=%d hasMore=%v err=%v", len(sincePage), more, err)
	}
}
