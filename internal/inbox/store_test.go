package inbox

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestStorePostListMultiReaderAckAndPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "inbox.jsonl")
	st, err := Open(path, 5)
	if err != nil {
		t.Fatal(err)
	}

	m1, err := st.Post(Message{
		WorkspaceID: 1,
		PaneID:      2,
		From:        "claude",
		To:          "*",
		Kind:        "done",
		Event:       "Stop",
		Title:       "Implemented auth fix",
		Body:        "All tests pass",
	})
	if err != nil || m1.ID != 1 {
		t.Fatalf("Post m1 failed: m=%+v err=%v", m1, err)
	}
	m2, err := st.Post(Message{
		WorkspaceID: 1,
		PaneID:      3,
		From:        "human",
		To:          "@codex",
		Kind:        "message",
		Title:       "Please review auth.go",
	})
	if err != nil || m2.ID != 2 || m2.To != "codex" {
		t.Fatalf("Post m2 failed: m=%+v err=%v", m2, err)
	}
	if _, err := st.Post(Message{
		WorkspaceID: 2,
		From:        "gemini",
		To:          "@claude",
		Kind:        "message",
		Title:       "Other workspace note",
	}); err != nil {
		t.Fatal(err)
	}

	// Sender is auto-marked as having read its own message; other readers still see it unread.
	if got := st.UnreadCount("codex", 1); got != 2 {
		t.Fatalf("expected codex unread=2 in ws1 (broadcast + direct), got %d", got)
	}
	if got := st.UnreadCount("claude", 1); got != 0 {
		t.Fatalf("expected claude unread=0 in ws1 (own broadcast, m2 is for codex), got %d", got)
	}
	if got := st.UnreadCount("human", 0); got != 2 {
		t.Fatalf("expected human unread=2 globally (m1 broadcast + m3 gemini->claude), got %d", got)
	}

	// DirectTo filters strictly to explicit recipient (excludes broadcast).
	directCodex := st.List(Filter{DirectTo: "codex", UnreadFor: "codex"})
	if len(directCodex) != 1 || directCodex[0].ID != m2.ID {
		t.Fatalf("expected only m2 direct to codex, got %+v", directCodex)
	}

	// Ack by codex does NOT affect human's unread state.
	n, err := st.Ack("codex", m2.ID, nil)
	if err != nil || n != 2 {
		t.Fatalf("Ack(codex) = (%d, %v), want 2", n, err)
	}
	if got := st.UnreadCount("codex", 1); got != 0 {
		t.Fatalf("expected codex unread=0 after ack, got %d", got)
	}
	if got := st.UnreadCount("human", 1); got != 1 {
		t.Fatalf("expected human still unread=1 (m1) after codex ack, got %d", got)
	}

	// Reload from JSONL file -> messages, nextID, and ReadBy persist.
	reloaded, err := Open(path, 5)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(reloaded.List(Filter{})); got != 3 {
		t.Fatalf("expected 3 persisted messages, got %d", got)
	}
	if got := reloaded.UnreadCount("codex", 1); got != 0 {
		t.Fatalf("expected codex ack persisted across reload, got unread=%d", got)
	}

	// Retention bound (maxMsgs=5) trims oldest messages cleanly.
	for i := 0; i < 6; i++ {
		if _, err := reloaded.Post(Message{From: "dodo", Title: "burst"}); err != nil {
			t.Fatal(err)
		}
	}
	all := reloaded.List(Filter{})
	if len(all) != 5 || all[len(all)-1].ID != 9 {
		t.Fatalf("expected bounded 5 messages ending at ID 9, got len=%d last=%+v", len(all), all[len(all)-1])
	}

	// FormatDirectContext renders concise structured summary.
	ctxText := FormatDirectContext("codex", []Message{m2})
	if !strings.Contains(ctxText, "for @codex") || !strings.Contains(ctxText, "Please review auth.go") || !strings.Contains(ctxText, "`dodo inbox ack <id>`") || strings.Contains(ctxText, "dodo inbox ack --reader") {
		t.Fatalf("unexpected FormatDirectContext:\n%s", ctxText)
	}
}

func TestInboxHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_INBOX_HELPER") != "1" {
		return
	}
	path := os.Getenv("INBOX_HELPER_PATH")
	msg := os.Getenv("INBOX_HELPER_MSG")
	st, err := Open(path, DefaultMaxMessages)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if _, err := st.Post(Message{
		WorkspaceID: 1,
		From:        "claude",
		To:          "codex",
		Kind:        "message",
		Title:       msg,
		Body:        msg,
	}); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(3)
	}
	os.Exit(0)
}

func TestStoreConcurrentMultiProcessPostUniqueIDsAndSingleAck(t *testing.T) {
	path := filepath.Join(t.TempDir(), "concurrent-inbox.jsonl")
	const procs = 24

	var wg sync.WaitGroup
	errs := make(chan error, procs)
	for i := 0; i < procs; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			cmd := exec.Command(os.Args[0], "-test.run=^TestInboxHelperProcess$")
			cmd.Env = append(os.Environ(),
				"GO_WANT_INBOX_HELPER=1",
				"INBOX_HELPER_PATH="+path,
				fmt.Sprintf("INBOX_HELPER_MSG=msg-%02d", idx),
			)
			if out, err := cmd.CombinedOutput(); err != nil {
				errs <- fmt.Errorf("worker %d failed: %v\n%s", idx, err, string(out))
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	st, err := Open(path, DefaultMaxMessages)
	if err != nil {
		t.Fatal(err)
	}
	msgs := st.List(Filter{})
	if len(msgs) != procs {
		t.Fatalf("expected %d messages from concurrent processes, got %d", procs, len(msgs))
	}
	seenIDs := make(map[uint64]bool, procs)
	seenTitles := make(map[string]bool, procs)
	for _, m := range msgs {
		if m.ID == 0 || seenIDs[m.ID] {
			t.Fatalf("duplicate or zero message ID detected: %d (all=%+v)", m.ID, msgs)
		}
		seenIDs[m.ID] = true
		seenTitles[m.Title] = true
	}
	if len(seenTitles) != procs {
		t.Fatalf("expected %d distinct messages, got %d", procs, len(seenTitles))
	}

	// Single-ID ack marks strictly 1 message and leaves the other 23 unread.
	targetID := msgs[procs/2].ID
	n, err := st.Ack("codex", 0, []uint64{targetID})
	if err != nil || n != 1 {
		t.Fatalf("Ack single ID %d = (%d, %v), want (1, nil)", targetID, n, err)
	}
	if unread := st.UnreadCount("codex", 1); unread != procs-1 {
		t.Fatalf("expected %d unread remaining for codex after single-ID ack, got %d", procs-1, unread)
	}
}

func TestStoreAckZeroIDRejectedAndPreservesUnread(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ack-zero.jsonl")
	st, err := Open(path, DefaultMaxMessages)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Post(Message{From: "claude", Title: "one"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Post(Message{From: "codex", Title: "two"}); err != nil {
		t.Fatal(err)
	}

	if n, err := st.Ack("human", 0, []uint64{0}); err == nil || n != 0 {
		t.Fatalf("expected Ack with ID 0 to fail without marking anything, got (%d, %v)", n, err)
	}
	if unread := st.UnreadCount("human", 0); unread != 2 {
		t.Fatalf("expected both messages still unread (2) after Ack([0]), got %d", unread)
	}
	if n, err := st.Ack("human", 0, nil); err != nil || n != 2 {
		t.Fatalf("expected Ack all (nil ids) to mark 2, got (%d, %v)", n, err)
	}
	if unread := st.UnreadCount("human", 0); unread != 0 {
		t.Fatalf("expected 0 unread after Ack all, got %d", unread)
	}
}

func TestStoreMonotonicIDAfterClearAllAndWorkspaceClearReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "monotonic.jsonl")

	// 1. Post A (#1), reopen & Clear all, reopen & Post C -> must allocate #2 so SinceID=1 finds C.
	st1, err := Open(path, DefaultMaxMessages)
	if err != nil {
		t.Fatal(err)
	}
	mA, err := st1.Post(Message{WorkspaceID: 1, From: "claude", Title: "A"})
	if err != nil || mA.ID != 1 {
		t.Fatalf("post A = (%+v, %v), want ID 1", mA, err)
	}

	st2, err := Open(path, DefaultMaxMessages)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := st2.Clear(0); err != nil || n != 1 {
		t.Fatalf("clear all = (%d, %v), want (1, nil)", n, err)
	}

	st3, err := Open(path, DefaultMaxMessages)
	if err != nil {
		t.Fatal(err)
	}
	mC, err := st3.Post(Message{WorkspaceID: 1, From: "claude", Title: "C"})
	if err != nil || mC.ID <= mA.ID {
		t.Fatalf("expected C ID > %d after clear all + reopen, got (%+v, %v)", mA.ID, mC, err)
	}
	sinceA := st3.List(Filter{SinceID: mA.ID})
	if len(sinceA) != 1 || sinceA[0].Title != "C" || sinceA[0].ID != mC.ID {
		t.Fatalf("expected List(SinceID=%d) to return C, got %+v", mA.ID, sinceA)
	}

	// 2. Post ws2 B (highest ID #3), reopen & Clear(ws2) removing highest ID, reopen & Post ws1 D -> must allocate #4 so SinceID=3 finds D.
	mB, err := st3.Post(Message{WorkspaceID: 2, From: "codex", Title: "B"})
	if err != nil || mB.ID <= mC.ID {
		t.Fatalf("post B = (%+v, %v)", mB, err)
	}
	st4, err := Open(path, DefaultMaxMessages)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := st4.Clear(2); err != nil || n != 1 {
		t.Fatalf("clear ws2 = (%d, %v), want (1, nil)", n, err)
	}
	st5, err := Open(path, DefaultMaxMessages)
	if err != nil {
		t.Fatal(err)
	}
	mD, err := st5.Post(Message{WorkspaceID: 1, From: "gemini", Title: "D"})
	if err != nil || mD.ID <= mB.ID {
		t.Fatalf("expected D ID > %d after clearing ws2 holding max ID, got (%+v, %v)", mB.ID, mD, err)
	}
	sinceB := st5.List(Filter{SinceID: mB.ID})
	if len(sinceB) != 1 || sinceB[0].Title != "D" || sinceB[0].ID != mD.ID {
		t.Fatalf("expected List(SinceID=%d) to return D, got %+v", mB.ID, sinceB)
	}
}

func TestSameAgentPaneDeliveryAndReply(t *testing.T) {
	path := filepath.Join(t.TempDir(), "messages.jsonl")
	st, err := Open(path, 10)
	if err != nil {
		t.Fatal(err)
	}
	q, err := st.Post(Message{From: "codex", To: "pn_01234567", Kind: "question", Body: "ready?"})
	if err != nil || q.IsReadBy("codex") {
		t.Fatal(err, q)
	}
	if _, err = st.MarkInjected("codex", []uint64{q.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err = st.Post(Message{From: "codex", ReplyTo: q.ID, Kind: "reply", Body: "yes"}); err != nil {
		t.Fatal(err)
	}
	st, err = Open(path, 10)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := st.Get(q.ID)
	if !ok || got.InjectedBy["codex"] == 0 || got.RepliedBy["codex"] == 0 {
		t.Fatal(got)
	}
}

func TestInboxLegacyControlsAndSequence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mail.jsonl")
	legacy := `{"id":9999,"from":"fake\nheader","title":"bad\u001b[2J","body":"body\u009b2J","to":"pi-2"}` + "\n"
	if err := os.WriteFile(path, []byte(legacy), 0600); err != nil {
		t.Fatal(err)
	}
	st, err := Open(path, 20)
	if err != nil {
		t.Fatal(err)
	}
	old, _ := st.Get(9999)
	if strings.ContainsAny(old.From+old.Title+old.Body, "\n\x1b\u009b") {
		t.Fatal(old)
	}
	msg, err := st.Post(Message{From: "pi-1", To: "pi-2", Title: "next"})
	if err != nil || msg.ID != 10000 {
		t.Fatal(msg, err)
	}
	if n, e := st.Ack("pi-1", 0, []uint64{9999}); e != nil || n != 0 {
		t.Fatal(n, e)
	}
	if err := os.WriteFile(path, []byte(legacy+legacy), 0600); err != nil {
		t.Fatal(err)
	}
	if _, e := Open(path, 20); e == nil {
		t.Fatal("accepted duplicate ID")
	}
}

func TestValidateContentChecksLengthBeforeUTF8AndUnnamedPaneReadKey(t *testing.T) {
	// A >4096-byte UTF-8 body sliced at byte 4097 mid-rune must report size limit, not invalid UTF-8.
	multi := strings.Repeat("中", 2000)
	sliced := multi[:4097]
	err := ValidateContent("", sliced)
	if err == nil || !strings.Contains(err.Error(), "exceeds 4096 bytes") {
		t.Fatalf("expected size limit error for sliced UTF-8 body, got %v", err)
	}
	if err := ValidateContent("", string([]byte{0xff, 0xfe})); err == nil || !strings.Contains(err.Error(), "valid UTF-8") {
		t.Fatalf("expected UTF-8 error for invalid short body, got %v", err)
	}

	st, err := Open(filepath.Join(t.TempDir(), "mail.jsonl"), 20)
	if err != nil {
		t.Fatal(err)
	}
	m, err := st.Post(Message{From: "dodo", To: "pn_b2", RecipientRef: "w1:t2:p2", Body: "for unnamed pane"})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := st.SetRead(ReadChange{Reader: "w1:t2:p2", IDs: []uint64{m.ID}}); err != nil || n != 1 {
		t.Fatalf("ack by ref failed: n=%d err=%v", n, err)
	}
	if unread := st.UnreadCount("pn_b2", 0); unread != 0 {
		t.Fatalf("expected pn_b2 unread=0 after w1:t2:p2 ack, got %d", unread)
	}
	n, skipped, err := st.DeleteAvailable([]string{m.Code, "missing", "999"})
	if err != nil || n != 1 || len(skipped) != 2 {
		t.Fatalf("DeleteAvailable got n=%d skipped=%v err=%v", n, skipped, err)
	}
}

func TestSupersedesCollapsesOldMessageAndInjectDoesNotMarkRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "supersedes.jsonl")
	st, err := Open(path, DefaultMaxMessages)
	if err != nil {
		t.Fatal(err)
	}
	orig, err := st.Post(Message{WorkspaceID: 1, PaneRef: "w1:t1:p4", From: "pi-1", To: "dodo", Body: "draft with broken backticks"})
	if err != nil {
		t.Fatal(err)
	}

	// MarkInjected sets InjectedBy without marking ReadBy.
	if n, err := st.MarkInjected("dodo", []uint64{orig.ID}); err != nil || n != 1 {
		t.Fatalf("MarkInjected = (%d, %v), want (1, nil)", n, err)
	}
	gotOrig, ok := st.Get(orig.ID)
	if !ok {
		t.Fatal("orig missing")
	}
	if gotOrig.InjectedBy["dodo"] == 0 {
		t.Fatalf("expected InjectedBy[dodo] set, got %+v", gotOrig)
	}
	if gotOrig.IsReadBy("dodo") {
		t.Fatalf("MarkInjected must not mark ReadBy[dodo], got %+v", gotOrig.ReadBy)
	}
	if !gotOrig.IsRecentlyInjectedFor("dodo", time.Now(), DefaultInjectCooldown) {
		t.Fatal("expected IsRecentlyInjectedFor=true within cooldown")
	}
	if gotOrig.IsRecentlyInjectedFor("dodo", time.Now().Add(DefaultInjectCooldown+time.Second), DefaultInjectCooldown) {
		t.Fatal("expected IsRecentlyInjectedFor=false after cooldown")
	}

	// Another sender cannot supersede pi-1's message.
	if _, err := st.Post(Message{WorkspaceID: 1, From: "pi-2", To: "dodo", SupersedesCode: orig.Code, Body: "hijack"}); err == nil {
		t.Fatal("expected different sender supersede to fail")
	}

	// Same sender supersedes orig -> old message collapsed from default list & unread count.
	fixed, err := st.Post(Message{WorkspaceID: 1, PaneRef: "w1:t1:p4", From: "pi-1", To: "dodo", SupersedesCode: orig.Code, Body: "fixed message"})
	if err != nil {
		t.Fatalf("supersede post failed: %v", err)
	}
	if fixed.Supersedes != orig.ID || fixed.SupersedesDisplayID() != orig.Code {
		t.Fatalf("expected Supersedes=%d/%s, got %+v", orig.ID, orig.Code, fixed)
	}
	visible := st.List(Filter{WorkspaceID: 1, To: "dodo"})
	if len(visible) != 1 || visible[0].ID != fixed.ID {
		t.Fatalf("expected only replacement visible by default, got %+v", visible)
	}
	if unread := st.UnreadCount("dodo", 1); unread != 1 {
		t.Fatalf("expected unread=1 (superseded old excluded), got %d", unread)
	}
	all := st.List(Filter{WorkspaceID: 1, To: "dodo", IncludeSuperseded: true})
	if len(all) != 2 || !all[0].IsSuperseded() || all[0].SupersededByDisplayID() != fixed.Code {
		t.Fatalf("expected IncludeSuperseded to return both messages with link, got %+v", all)
	}

	// Verify persistence across reopen.
	reloaded, err := Open(path, DefaultMaxMessages)
	if err != nil {
		t.Fatal(err)
	}
	gotOld, ok := reloaded.Get(orig.ID)
	if !ok || !gotOld.IsSuperseded() || gotOld.SupersededBy != fixed.ID || gotOld.SupersededByCode != fixed.Code {
		t.Fatalf("reloaded superseded message lost metadata: %+v", gotOld)
	}

	// Superseding an already-superseded message must fail and point to the latest replacement.
	if _, err := reloaded.Post(Message{WorkspaceID: 1, PaneRef: "w1:t1:p4", From: "pi-1", To: "dodo", SupersedesCode: orig.Code, Body: "stale supersede"}); err == nil || !strings.Contains(err.Error(), fixed.Code) {
		t.Fatalf("expected error pointing to %s when superseding already-superseded message, got %v", fixed.Code, err)
	}

	// Unack clears InjectedBy even when message was only injected (not acked yet).
	if n, err := reloaded.MarkInjected("dodo", []uint64{fixed.ID}); err != nil || n != 1 {
		t.Fatalf("MarkInjected fixed = (%d, %v)", n, err)
	}
	if n, err := reloaded.Unack("dodo", []uint64{fixed.ID}); err != nil || n != 1 {
		t.Fatalf("Unack injected-only message = (%d, %v), want (1, nil)", n, err)
	}
	afterUnack, _ := reloaded.Get(fixed.ID)
	if afterUnack.IsRecentlyInjectedFor("dodo", time.Now(), DefaultInjectCooldown) {
		t.Fatalf("expected Unack to clear InjectedBy, got %+v", afterUnack.InjectedBy)
	}
}
