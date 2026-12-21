package inbox

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestMessageIDFormatParseGetUnackDelete(t *testing.T) {
	path := filepath.Join(t.TempDir(), "inbox.jsonl")
	st, err := Open(path, 50)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	m1, err := st.Post(Message{From: "claude", To: "human", Kind: "message", Title: "first", PaneTag: "1a"})
	if err != nil {
		t.Fatal(err)
	}
	m2, err := st.Post(Message{From: "codex", To: "human", Kind: "message", Title: "second", ReplyTo: m1.ID})
	if err != nil {
		t.Fatal(err)
	}
	// Independently generated long non-sequential message IDs: msg_<12 random hex>.
	for _, m := range []Message{m1, m2} {
		id := m.DisplayID()
		if !strings.HasPrefix(id, "msg_") || len(id) != 16 || !isHexString(id[4:]) {
			t.Fatalf("expected generated msg_<12hex> display ID, got %q", id)
		}
	}
	if m1.DisplayID() == m2.DisplayID() {
		t.Fatalf("expected distinct generated message IDs, both got %q", m1.DisplayID())
	}
	if m2.ReplyDisplayID() != m1.DisplayID() {
		t.Fatalf("expected ReplyDisplayID %q, got %q", m1.DisplayID(), m2.ReplyDisplayID())
	}

	// ResolveID supports full generated ID, case-insensitive, unambiguous prefix, and legacy numeric refs.
	for _, ref := range []string{
		m1.DisplayID(),
		strings.ToUpper(m1.DisplayID()),
		m1.DisplayID()[:12],
		"M001", "m001", "M-001", "M1", "msg-1", "#1", "1",
	} {
		got, err := st.ResolveID(ref)
		if err != nil || got != m1.ID {
			t.Fatalf("ResolveID(%q) = (%d, %v), want (%d, nil)", ref, got, err, m1.ID)
		}
	}
	if _, err := ParseMessageID("0"); err == nil {
		t.Fatal("expected error for id 0")
	}
	if _, err := st.ResolveID("msg_000000000000"); err == nil {
		t.Fatal("expected not-found error for bogus generated code")
	}

	// Get by numeric ID and by generated code ref.
	got, ok := st.Get(m2.ID)
	if !ok || got.ReplyTo != m1.ID || got.DisplayID() != m2.DisplayID() {
		t.Fatalf("Get(2) = (%+v, %v)", got, ok)
	}
	gotByRef, err := st.GetByRef(m2.DisplayID())
	if err != nil || gotByRef.ID != m2.ID || gotByRef.ReplyToCode != m1.DisplayID() {
		t.Fatalf("GetByRef(%q) = (%+v, %v)", m2.DisplayID(), gotByRef, err)
	}

	// Ack & Unack by ID
	if n, err := st.Ack("human", 0, []uint64{m1.ID}); err != nil || n != 1 {
		t.Fatalf("Ack: n=%d err=%v", n, err)
	}
	if g1, _ := st.Get(m1.ID); !g1.IsReadBy("human") {
		t.Fatalf("expected %s read after Ack", m1.DisplayID())
	}
	if n, err := st.Unack("human", []uint64{m1.ID}); err != nil || n != 1 {
		t.Fatalf("Unack: n=%d err=%v", n, err)
	}
	if g1, _ := st.Get(m1.ID); g1.IsReadBy("human") {
		t.Fatalf("expected %s unread after Unack", m1.DisplayID())
	}

	// Delete single message by ID and verify generated code persistence across reload.
	if n, err := st.Delete([]uint64{m1.ID}); err != nil || n != 1 {
		t.Fatalf("Delete: n=%d err=%v", n, err)
	}
	reloaded, err := Open(path, 50)
	if err != nil {
		t.Fatalf("re-Open: %v", err)
	}
	if _, ok := reloaded.Get(m1.ID); ok {
		t.Fatalf("expected %s deleted after reload", m1.DisplayID())
	}
	if g2, ok := reloaded.Get(m2.ID); !ok || g2.DisplayID() != m2.DisplayID() || g2.ReplyDisplayID() != m1.DisplayID() {
		t.Fatalf("expected %s preserved after reload, got (%+v, %v)", m2.DisplayID(), g2, ok)
	}
}

func TestInboxValidationTruncationNotFoundAckAndTagAliases(t *testing.T) {
	path := filepath.Join(t.TempDir(), "inbox.jsonl")
	st, err := Open(path, 50)
	if err != nil {
		t.Fatal(err)
	}

	// BUG-5: invalid kind rejected; valid kinds accepted.
	if _, err := st.Post(Message{From: "claude", Kind: "bogus_kind", Title: "nope"}); err == nil {
		t.Fatal("expected invalid kind to fail")
	}
	if _, err := st.Post(Message{From: "terminal", Kind: "alert", Title: "ok alert"}); err != nil {
		t.Fatalf("expected alert kind to succeed, got %v", err)
	}

	// BUG-10: title & body truncation strictly within maxTitleBytes (160) & maxBodyBytes (4096) bytes.
	longASCII := make([]byte, 300)
	for i := range longASCII {
		longASCII[i] = 'a'
	}
	longBody := make([]byte, 5000)
	for i := range longBody {
		longBody[i] = 'b'
	}
	mLong, err := st.Post(Message{From: "claude", Title: string(longASCII), Body: string(longBody)})
	if err != nil {
		t.Fatal(err)
	}
	if len(mLong.Title) > maxTitleBytes {
		t.Fatalf("expected title bytes <= %d, got %d", maxTitleBytes, len(mLong.Title))
	}
	if len(mLong.Body) > maxBodyBytes {
		t.Fatalf("expected body bytes <= %d, got %d", maxBodyBytes, len(mLong.Body))
	}
	// Multi-byte UTF-8 boundary check.
	longZH := ""
	for i := 0; i < 80; i++ {
		longZH += "测"
	}
	mZH, err := st.Post(Message{From: "claude", Title: longZH})
	if err != nil {
		t.Fatal(err)
	}
	if len(mZH.Title) > maxTitleBytes {
		t.Fatalf("expected UTF-8 title bytes <= %d, got %d", maxTitleBytes, len(mZH.Title))
	}

	// BUG-7 & BUG-3: Ack, Unack, and Delete on non-existent ID 99999 all return not-found error.
	if _, err := st.Ack("human", 0, []uint64{99999}); err == nil {
		t.Fatal("expected Ack on non-existent ID 99999 to return error")
	}
	if _, err := st.Unack("human", []uint64{99999}); err == nil {
		t.Fatal("expected Unack on non-existent ID 99999 to return error")
	}
	if _, err := st.Delete([]uint64{99999}); err == nil {
		t.Fatal("expected Delete on non-existent ID 99999 to return error")
	}

	// BUG-4: ListWithMeta reports total & truncated accurately.
	msgs, total, truncated := st.ListWithMeta(Filter{Limit: 2})
	if len(msgs) != 2 || total < 3 || !truncated {
		t.Fatalf("expected ListWithMeta(Limit=2) truncated with total>=3, got len=%d total=%d truncated=%v", len(msgs), total, truncated)
	}

	// Req #1: DirectToAny & ToAny match canonical pane refs and UIDs like "w1:t1:p2" or "pn_7c1e4a09".
	mTag, err := st.Post(Message{From: "dodo", To: "@w1:t1:p2", Title: "for pane w1:t1:p2"})
	if err != nil {
		t.Fatal(err)
	}
	matched := st.List(Filter{DirectToAny: []string{"claude", "w1:t1:p2", "pn_7c1e4a09"}})
	if len(matched) != 1 || matched[0].ID != mTag.ID {
		t.Fatalf("expected DirectToAny to match @w1:t1:p2 message, got %+v", matched)
	}
}
