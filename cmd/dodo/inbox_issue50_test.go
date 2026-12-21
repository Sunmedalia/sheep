package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"dodo/internal/daemon"
)

func runInboxTest(t *testing.T, json bool, args ...string) (int, string, string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	code, err := runInboxCLIWithGlobals(muxGlobalOpts{JSON: json}, args, muxCLIEnv{Stdout: &out, Stderr: &errOut})
	return code, out.String(), errOut.String(), err
}

// B2: list/unread JSON always carries messages ([]), total, unread, truncated.
func TestInboxListJSONContractOnEmpty(t *testing.T) {
	f := filepath.Join(t.TempDir(), "inbox.jsonl")
	for _, sub := range []string{"list", "unread"} {
		code, out, _, err := runInboxTest(t, true, sub, "--inbox-file", f, "--to", "codex")
		if err != nil || code != 0 {
			t.Fatalf("%s: code=%d err=%v", sub, code, err)
		}
		var raw map[string]json.RawMessage
		if err := json.Unmarshal([]byte(out), &raw); err != nil {
			t.Fatalf("%s: bad json %v\n%s", sub, err, out)
		}
		for _, k := range []string{"messages", "total", "unread", "truncated"} {
			if _, ok := raw[k]; !ok {
				t.Fatalf("%s: field %q missing in %s", sub, k, out)
			}
		}
		if string(raw["messages"]) != "[]" {
			t.Fatalf("%s: messages should be [], got %s", sub, raw["messages"])
		}
	}
}

// B1: `unread` field follows --to/--direct and equals `count`.
func TestInboxUnreadFieldMatchesCount(t *testing.T) {
	f := filepath.Join(t.TempDir(), "inbox.jsonl")
	for _, a := range [][]string{
		{"--from", "claude", "--to", "*", "broadcast"},
		{"--from", "claude", "--to", "codex", "direct to codex"},
		{"--from", "claude", "--to", "gemini", "direct to gemini"},
	} {
		if code, _, _, err := runInboxTest(t, false, append([]string{"send", "--inbox-file", f}, a...)...); err != nil || code != 0 {
			t.Fatalf("send: %v", err)
		}
	}
	_, out, _, err := runInboxTest(t, true, "unread", "--inbox-file", f, "--to", "codex")
	if err != nil {
		t.Fatal(err)
	}
	var resp inboxListJSON
	if err := json.Unmarshal([]byte(out), &resp); err != nil {
		t.Fatal(err)
	}
	_, cnt, _, err := runInboxTest(t, false, "count", "--inbox-file", f, "--to", "codex")
	if err != nil {
		t.Fatal(err)
	}
	n, _ := strconv.Atoi(strings.TrimSpace(cnt))
	if resp.Unread != 1 || resp.Total != 1 || n != 1 {
		t.Fatalf("want unread=total=count=1 for direct codex, got unread=%d total=%d count=%d", resp.Unread, resp.Total, n)
	}
}

// B3: unread is capped by the default list limit and reports truncation.
func TestInboxUnreadDefaultLimit(t *testing.T) {
	f := filepath.Join(t.TempDir(), "inbox.jsonl")
	for i := 0; i < 35; i++ {
		if code, _, _, err := runInboxTest(t, false, "send", "--inbox-file", f, "--from", "claude", "--to", "codex", "msg "+strconv.Itoa(i)); err != nil || code != 0 {
			t.Fatalf("send: %v", err)
		}
	}
	_, out, _, err := runInboxTest(t, true, "unread", "--inbox-file", f, "--to", "codex")
	if err != nil {
		t.Fatal(err)
	}
	var resp inboxListJSON
	if err := json.Unmarshal([]byte(out), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Messages) != 30 || resp.Total != 35 || !resp.Truncated || resp.Unread != 35 {
		t.Fatalf("want 30 shown of 35 (truncated), got shown=%d total=%d unread=%d truncated=%v", len(resp.Messages), resp.Total, resp.Unread, resp.Truncated)
	}
}

// B9: send --wait-reply returns the reply, and times out with exit 124.
func TestInboxSendWaitReply(t *testing.T) {
	old := inboxReplyPollInterval
	inboxReplyPollInterval = 20 * time.Millisecond
	defer func() { inboxReplyPollInterval = old }()
	f := filepath.Join(t.TempDir(), "inbox.jsonl")

	code, _, _, err := runInboxTest(t, false, "send", "--inbox-file", f, "--from", "claude", "--to", "codex", "--wait-reply", "--timeout", "100ms", "ping")
	if code != 124 || err == nil {
		t.Fatalf("want timeout exit 124, got code=%d err=%v", code, err)
	}

	done := make(chan struct{})
	var out string
	go func() {
		defer close(done)
		code, out, _, err = runInboxTest(t, true, "send", "--inbox-file", f, "--from", "claude", "--to", "codex", "--wait-reply", "--timeout", "5s", "ping2")
	}()
	var sentCode string
	deadline := time.Now().Add(3 * time.Second)
	for sentCode == "" && time.Now().Before(deadline) {
		_, list, _, _ := runInboxTest(t, true, "list", "--inbox-file", f, "--all")
		var resp inboxListJSON
		_ = json.Unmarshal([]byte(list), &resp)
		for _, m := range resp.Messages {
			if m.Title == "ping2" {
				sentCode = m.DisplayID()
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if sentCode == "" {
		t.Fatal("sent message never appeared")
	}
	if c, _, _, e := runInboxTest(t, false, "send", "--inbox-file", f, "--from", "codex", "--to", "claude", "--reply-to", sentCode, "pong"); e != nil || c != 0 {
		t.Fatalf("reply send failed: %v", e)
	}
	<-done
	if err != nil || code != 0 || !strings.Contains(out, "pong") {
		t.Fatalf("wait-reply: code=%d err=%v out=%s", code, err, out)
	}
}

func TestInboxWatchEventsParse(t *testing.T) {
	got, err := parseInboxWatchEvents("all")
	if err != nil || len(got) != 3 {
		t.Fatalf("all: %v %v", got, err)
	}
	if _, err := parseInboxWatchEvents("bogus"); err == nil {
		t.Fatal("want error for bogus event kind")
	}
}

// B10: kill-tab -t accepts tab refs and pane refs.
func TestKillTabTargetMapping(t *testing.T) {
	for in, want := range map[string]string{"w1:t2:p3": "w1:t2", "w1:t2": "w1:t2", "tb_abc": "tb_abc", "": ""} {
		if got := paneRefToTabRef(in); got != want {
			t.Fatalf("paneRefToTabRef(%q)=%q want %q", in, got, want)
		}
	}
}

// Review #5 + sanitize nit: lifecycle events match by reader, never as broadcast.
func TestMatchLifecycleEventByReader(t *testing.T) {
	bulk := daemon.MuxEvent{Type: "inbox.acked", InboxTo: "pi", InboxKind: "ack", InboxRecipient: "pi", Text: "3 message(s) acknowledged"}
	if _, ok := matchLifecycleEvent(bulk, 0, false, "", "", "", "codex", "", ""); ok {
		t.Fatal("pi's bulk ack must not match --to codex")
	}
	if _, ok := matchLifecycleEvent(bulk, 0, false, "", "", "", "pi", "", ""); !ok {
		t.Fatal("pi's bulk ack must match --to pi")
	}
	ref := daemon.MuxEvent{Type: "inbox.acked", InboxRecipient: "w1:t2:p3", Detail: "w1:t2:p3", Text: "evil\x1b]0;x\x07title"}
	msg, ok := matchLifecycleEvent(ref, 0, false, "", "", "", "w1:t2:p3", "", "")
	if !ok || strings.ContainsRune(msg.Title, 0x1b) {
		t.Fatalf("pane reader match/sanitize failed: ok=%v title=%q", ok, msg.Title)
	}
}

// kill-tab -t: only tab refs / tab UIDs are used as-is; everything else is
// resolved by the daemon.
func TestIsTabTarget(t *testing.T) {
	for in, want := range map[string]bool{"w1:t2": true, "t2": true, "tb_x": true, "pn_abc": false, "t2:p3": false, "p3": false, "w1:term": false, "term": false, "agent": false} {
		if got := isTabTarget(in); got != want {
			t.Fatalf("isTabTarget(%q)=%v want %v", in, got, want)
		}
	}
}
