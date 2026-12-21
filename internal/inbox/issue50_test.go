package inbox

import (
	"path/filepath"
	"strings"
	"testing"
)

// B4: retention evicts lifecycle notices before agent-to-agent mail.
func TestRetentionEvictsLowPriorityFirst(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "inbox.jsonl"), 3)
	if err != nil {
		t.Fatal(err)
	}
	real, err := st.Post(Message{From: "claude", To: "codex", Kind: "message", Title: "real work"})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		if _, err := st.Post(Message{From: "claude", To: "human", Kind: "permission", Event: "PermissionRequest", Title: "perm"}); err != nil {
			t.Fatal(err)
		}
	}
	msgs := st.List(Filter{IncludeSuperseded: true})
	if len(msgs) != 3 {
		t.Fatalf("want 3 retained, got %d", len(msgs))
	}
	if msgs[0].ID != real.ID {
		t.Fatalf("real message was evicted by hook noise: %+v", msgs)
	}
}

// B5: pane-addressed mail to a closed pane stops counting as unread.
func TestExpireRecipientDropsGhostUnread(t *testing.T) {
	st, err := Open("", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Post(Message{From: "claude", To: "pn_dead1", Title: "hi"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Post(Message{From: "claude", To: "pn_live1", Title: "hi"}); err != nil {
		t.Fatal(err)
	}
	if got := st.UnreadCount("human", 0); got != 2 {
		t.Fatalf("precondition: want 2 unread, got %d", got)
	}
	n, err := st.ExpireRecipient([]string{"pn_dead1"}, "recipient pane closed")
	if err != nil || n != 1 {
		t.Fatalf("expire: n=%d err=%v", n, err)
	}
	if got := st.UnreadCount("human", 0); got != 1 {
		t.Fatalf("want 1 unread after expiry, got %d", got)
	}
	if got := st.List(Filter{DirectTo: "pn_dead1", UnreadFor: "pn_dead1"}); len(got) != 0 {
		t.Fatalf("expired mail still unread for dead pane: %+v", got)
	}
	if got := st.List(Filter{}); len(got) != 2 || !got[0].Expired {
		t.Fatalf("expired mail should stay listed and flagged: %+v", got)
	}
}

// B6: a pane querying under its harness name also sees its pane mailbox.
func TestPaneAliasesMatchUnnamedPaneMail(t *testing.T) {
	st, err := Open("", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Post(Message{From: "codex", To: "pn_abc", RecipientRef: "w1:t1:p2", Title: "for pane"}); err != nil {
		t.Fatal(err)
	}
	if got := st.List(Filter{DirectTo: "claude", UnreadFor: "claude"}); len(got) != 0 {
		t.Fatalf("without aliases the name reader must not see pane mail: %+v", got)
	}
	got := st.List(Filter{DirectTo: "claude", UnreadFor: "claude", PaneAliases: []string{"pn_abc", "w1:t1:p2"}})
	if len(got) != 1 {
		t.Fatalf("want pane mail via aliases, got %+v", got)
	}
	if _, err := st.Ack("pn_abc", 0, []uint64{got[0].ID}); err != nil {
		t.Fatal(err)
	}
	if got := st.List(Filter{DirectTo: "claude", UnreadFor: "claude", PaneAliases: []string{"pn_abc"}}); len(got) != 0 {
		t.Fatalf("pane-key ack must clear it: %+v", got)
	}
}

// B11: injections are counted per reader and reset on unack.
func TestInjectCountTrackedAndReset(t *testing.T) {
	st, err := Open("", 0)
	if err != nil {
		t.Fatal(err)
	}
	m, err := st.Post(Message{From: "claude", To: "codex", Title: "x"})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < DefaultMaxInjections; i++ {
		if _, err := st.MarkInjected("codex", []uint64{m.ID}); err != nil {
			t.Fatal(err)
		}
	}
	got, _ := st.Get(m.ID)
	if got.InjectionsFor("codex") != DefaultMaxInjections || got.TotalInjections() != DefaultMaxInjections {
		t.Fatalf("want %d injections, got %+v", DefaultMaxInjections, got.InjectCount)
	}
	if _, err := st.Unack("codex", []uint64{m.ID}); err != nil {
		t.Fatal(err)
	}
	got, _ = st.Get(m.ID)
	if got.InjectionsFor("codex") != 0 {
		t.Fatalf("unack must reset inject budget: %+v", got.InjectCount)
	}
}

// Review #1: expiring a dead ref must not expire mail whose To is a live UID
// that merely recorded the same RecipientRef.
func TestExpireRecipientMatchesToOnly(t *testing.T) {
	st, err := Open("", 0)
	if err != nil {
		t.Fatal(err)
	}
	live, _ := st.Post(Message{From: "a", To: "pn_live", RecipientRef: "w1:t1:p2", Title: "x"})
	if _, err := st.Post(Message{From: "a", To: "w1:t1:p2", Title: "y"}); err != nil {
		t.Fatal(err)
	}
	if n, _ := st.ExpireRecipient([]string{"w1:t1:p2"}, "gone"); n != 1 {
		t.Fatalf("want 1 expired, got %d", n)
	}
	if got, _ := st.Get(live.ID); got.Expired {
		t.Fatal("mail to live UID was expired via RecipientRef")
	}
}

// Review #2: the message being posted is never the one evicted.
func TestRetentionKeepsNewLowPriorityMessage(t *testing.T) {
	st, err := Open("", 2)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := st.Post(Message{From: "a", To: "b", Title: "agent"}); err != nil {
			t.Fatal(err)
		}
	}
	saved, err := st.Post(Message{From: "a", To: "human", Kind: "permission", Event: "PermissionRequest", Title: "perm"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := st.Get(saved.ID); !ok {
		t.Fatal("newly posted notice was evicted by its own Post")
	}
}

// Review #6: displayed injection counts are per reader and never exceed the cap.
func TestMaxInjectionsPerReader(t *testing.T) {
	m := Message{InjectCount: map[string]int{"claude-1": 2, "claude-2": 3}}
	if m.MaxInjections() != 3 {
		t.Fatalf("want 3, got %d", m.MaxInjections())
	}
	out := FormatDirectContextCounts("claude-1", []Message{{ID: 7, From: "x", Title: "t", InjectCount: m.InjectCount}}, map[uint64]int{7: 2})
	if !strings.Contains(out, "redelivery 3/3") {
		t.Fatalf("want per-reader redelivery 3/3, got %q", out)
	}
}
