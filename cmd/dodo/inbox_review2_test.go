package main

import (
	"bytes"
	"encoding/json"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"dodo/internal/daemon"
	"dodo/internal/inbox"
)

// R3 (CLI side): ack events now carry the sender, so --from filters match.
func TestReview2_WatchFromMatchesAck(t *testing.T) {
	ev := daemon.MuxEvent{Type: "inbox.acked", InboxFrom: "alice", InboxTo: "pi-2", InboxRecipient: "pi-2", InboxID: "msg_aaaa1111"}
	if _, ok := matchLifecycleEvent(ev, 0, false, "", "", "", "", "alice", ""); !ok {
		t.Fatal("watch --events acked --from alice must see pi-2's ack of alice's mail")
	}
	if _, ok := matchLifecycleEvent(ev, 0, false, "", "", "", "codex", "", ""); ok {
		t.Fatal("pi-2's ack must not match --to codex")
	}
}

// R5 (CLI side): delivery to an unnamed pane is keyed by its UID and also
// matches its scoped ref.
func TestReview2_WatchPaneMatchesDelivered(t *testing.T) {
	ev := daemon.MuxEvent{Type: "inbox.delivered", InboxTo: "pn_abc", InboxRef: "w1:t1:p2", InboxRecipient: "pn_abc"}
	for _, to := range []string{"pn_abc", "w1:t1:p2"} {
		if _, ok := matchLifecycleEvent(ev, 0, false, "", "", "", to, "", ""); !ok {
			t.Fatalf("watch --to %s --events delivered must match", to)
		}
	}
	if _, ok := matchLifecycleEvent(ev, 0, false, "", "", "", "claude", "", ""); ok {
		t.Fatal("pane-keyed delivery must not match an unrelated harness name")
	}
}

// R6: --include-superseded inflates unread vs count.
func TestReview2_IncludeSupersededUnread(t *testing.T) {
	f := filepath.Join(t.TempDir(), "inbox.jsonl")
	run := func(js bool, args ...string) string {
		var out, e bytes.Buffer
		if _, err := runInboxCLIWithGlobals(muxGlobalOpts{JSON: js}, args, muxCLIEnv{Stdout: &out, Stderr: &e}); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		return out.String()
	}
	run(false, "send", "--inbox-file", f, "--from", "claude", "--to", "codex", "v1")
	var first inboxListJSON
	_ = json.Unmarshal([]byte(run(true, "list", "--inbox-file", f, "--all")), &first)
	run(false, "send", "--inbox-file", f, "--from", "claude", "--to", "codex", "--supersedes", first.Messages[0].DisplayID(), "v2")
	var resp inboxListJSON
	_ = json.Unmarshal([]byte(run(true, "list", "--inbox-file", f, "--to", "codex", "--include-superseded")), &resp)
	cnt, _ := strconv.Atoi(strings.TrimSpace(run(false, "count", "--inbox-file", f, "--to", "codex")))
	t.Logf("list --include-superseded unread=%d, count=%d", resp.Unread, cnt)
	if resp.Unread != cnt {
		t.Errorf("regression: unread=%d with --include-superseded but count=%d", resp.Unread, cnt)
	}
}

// fakeDaemon accepts one connection per call to serve and runs handler.
func fakeDaemon(t *testing.T, handler func(net.Conn, daemon.HelloRequest)) string {
	id := "r2-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	sock := daemon.DaemonEndpoint(t.TempDir(), "", id)
	if !strings.HasPrefix(sock, `\\.\pipe\`) && len(sock) > 100 {
		sock = daemon.DaemonEndpoint("/tmp", "", id)
	}
	ln, err := daemon.ListenDaemon(sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = ln.Close()
		daemon.RemoveEndpoint(sock)
	})
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_, raw, err := daemon.ReadFrame(c)
				if err != nil {
					return
				}
				var h daemon.HelloRequest
				_ = daemon.DecodeJSONFrame(raw, &h)
				handler(c, h)
			}()
		}
	}()
	return sock
}

// R7: daemon closing the subscription early is an error, not a timeout.
func TestReview2_WatchEOFIsNotTimeout(t *testing.T) {
	sock := fakeDaemon(t, func(c net.Conn, h daemon.HelloRequest) {
		_ = daemon.WriteJSONFrame(c, daemon.FrameWelcome, daemon.WelcomeResponse{OK: true, ProtocolVersion: daemon.ProtocolVersion})
	})
	var out bytes.Buffer
	code, err := runInboxCLIWithGlobals(muxGlobalOpts{SocketPath: sock}, []string{"watch", "--timeout", "10m"}, muxCLIEnv{Stdout: &out, Stderr: &out})
	if code != 1 || err == nil || !strings.Contains(err.Error(), "closed the event stream") {
		t.Fatalf("want exit 1 with stream-closed error, got code=%d err=%v", code, err)
	}
}

// R7b: a real timeout still exits 124.
func TestReview2_WatchRealTimeout(t *testing.T) {
	sock := fakeDaemon(t, func(c net.Conn, h daemon.HelloRequest) {
		_ = daemon.WriteJSONFrame(c, daemon.FrameWelcome, daemon.WelcomeResponse{OK: true, ProtocolVersion: daemon.ProtocolVersion})
		time.Sleep(2 * time.Second)
	})
	var out bytes.Buffer
	code, err := runInboxCLIWithGlobals(muxGlobalOpts{SocketPath: sock}, []string{"watch", "--timeout", "150ms"}, muxCLIEnv{Stdout: &out, Stderr: &out})
	if code != 124 || err != nil {
		t.Fatalf("want 124 on real timeout, got code=%d err=%v", code, err)
	}
}

// R8: kill-tab -t w1:term is resolved by the daemon to the pane's tab.
func TestReview2_KillTabTermTarget(t *testing.T) {
	calls := make(chan string, 4)
	sock := fakeDaemon(t, func(c net.Conn, h daemon.HelloRequest) {
		var res []byte
		switch h.ControlAction {
		case daemon.ActionMuxCapture:
			var req daemon.MuxCaptureRequest
			_ = json.Unmarshal(h.ControlPayload, &req)
			calls <- "capture:" + req.Target
			res, _ = json.Marshal(daemon.MuxCaptureResponse{TabRef: "w1:t3"})
		case daemon.ActionMuxKillTab:
			var req daemon.MuxKillTabRequest
			_ = json.Unmarshal(h.ControlPayload, &req)
			calls <- "kill:" + req.Tab
			res, _ = json.Marshal(daemon.MuxOKResponse{OK: true})
		}
		_ = daemon.WriteJSONFrame(c, daemon.FrameWelcome, daemon.WelcomeResponse{OK: true, ProtocolVersion: daemon.ProtocolVersion, ControlResult: res})
	})
	var out bytes.Buffer
	if code, err := muxCmdKillTab(muxGlobalOpts{SocketPath: sock}, []string{"-t", "w1:term"}, muxCLIEnv{Stdout: &out, Stderr: &out}); err != nil || code != 0 {
		t.Fatalf("kill-tab: code=%d err=%v", code, err)
	}
	if a, b := <-calls, <-calls; a != "capture:w1:term" || b != "kill:w1:t3" {
		t.Fatalf("want capture:w1:term then kill:w1:t3, got %q, %q", a, b)
	}
}

// Review3 #4b: text `inbox list --to claude` inside a pane marks unread pane-addressed mail with `*`.
func TestReview3_ListTextMarksUnreadPaneMail(t *testing.T) {
	t.Setenv("DODO_PANE_UID", "pn_self1")
	sock := fakeDaemon(t, func(c net.Conn, h daemon.HelloRequest) {
		res, _ := json.Marshal(daemon.MuxInboxResponse{
			OK:    true,
			Total: 1,
			Messages: []inbox.Message{{
				ID:           1,
				Code:         "msg_1111aaaa",
				Timestamp:    time.Now().UTC(),
				From:         "codex",
				To:           "pn_self1",
				RecipientRef: "w1:t1:p2",
				Kind:         "message",
				Title:        "pane mail",
			}},
		})
		_ = daemon.WriteJSONFrame(c, daemon.FrameWelcome, daemon.WelcomeResponse{OK: true, ProtocolVersion: daemon.ProtocolVersion, ControlResult: res})
	})
	var out bytes.Buffer
	code, err := runInboxCLIWithGlobals(muxGlobalOpts{SocketPath: sock}, []string{"list", "--to", "claude"}, muxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 {
		t.Fatalf("list: code=%d err=%v", code, err)
	}
	if !strings.HasPrefix(out.String(), "* ") {
		t.Fatalf("want unread `*` marker for pane-addressed mail, got:\n%s", out.String())
	}
}
