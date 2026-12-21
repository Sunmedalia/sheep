package core

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dodo/internal/config"
	"dodo/internal/daemon"
	"dodo/internal/inbox"
)

// B4 + B11: hook notices go to the operator, not every agent; unacked direct
// mail is injected at most DefaultMaxInjections times.
func TestIssue50HookNoticesAndInjectionCap(t *testing.T) {
	dir := t.TempDir()
	m := NewWorkspaceManager(ManagerOptions{Root: dir, Config: config.Default(), InboxPath: filepath.Join(dir, "inbox.jsonl"), SkipTermPTY: true})
	defer m.Close()
	m.injectCooldown = 5 * time.Millisecond

	p := m.FocusKind(PaneTerminal)
	m.RenamePane(p.ID, "pi-1")
	ref := m.PaneRefByID(p.ID)

	perm, err := m.muxHook(t.Context(), daemon.MuxHookRequest{Agent: "pi", Target: ref, Event: "PermissionRequest", Tool: "Bash", Message: "rm -rf build"})
	if err != nil || perm.InboxID == 0 {
		t.Fatalf("permission hook: %+v %v", perm, err)
	}
	if msg, _ := m.GetInbox(perm.InboxID); msg.To != "human" || msg.IsBroadcast() {
		t.Fatalf("permission notice must target human, got to=%q", msg.To)
	}
	res, err := m.muxInbox(daemon.MuxInboxRequest{Action: "list", To: "codex", UnreadOnly: true})
	if err != nil || res.Total != 0 || res.Unread != 0 {
		t.Fatalf("agents must not see hook notices: %+v %v", res, err)
	}

	sent, err := m.muxInbox(daemon.MuxInboxRequest{Action: "send", From: "dodo", To: "pi-1", Body: "cap me"})
	if err != nil || sent.Message == nil {
		t.Fatalf("send: %+v %v", sent, err)
	}
	accept := true
	injections := 0
	for i := 0; i < 6; i++ {
		r, _ := m.muxHook(t.Context(), daemon.MuxHookRequest{Agent: "pi", Target: ref, Event: "UserPromptSubmit", AcceptContext: &accept})
		if strings.Contains(r.AdditionalContext, "cap me") {
			injections++
		}
		time.Sleep(10 * time.Millisecond)
	}
	if injections != 3 {
		t.Fatalf("want exactly 3 injections, got %d", injections)
	}
	if msg, _ := m.GetInbox(sent.Message.ID); msg.TotalInjections() != 3 {
		t.Fatalf("injection count not observable: %+v", msg.InjectCount)
	}
}

// B8: sending to a recipient without hooks returns a warning.
func TestIssue50SendWarnsWithoutHooks(t *testing.T) {
	dir := t.TempDir()
	m := NewWorkspaceManager(ManagerOptions{Root: dir, Config: config.Default(), InboxPath: filepath.Join(dir, "inbox.jsonl"), SkipTermPTY: true})
	defer m.Close()
	p := m.FocusKind(PaneTerminal)
	ref := m.PaneRefByID(p.ID)

	r, err := m.muxInbox(daemon.MuxInboxRequest{Action: "send", From: "human", To: ref, Body: "hello"})
	if err != nil || !strings.Contains(r.Warning, "no agent hook") {
		t.Fatalf("want no-hook warning, got %+v %v", r, err)
	}
	r, err = m.muxInbox(daemon.MuxInboxRequest{Action: "send", From: "human", To: "codex", Body: "hello"})
	if err != nil || !strings.Contains(r.Warning, "no live pane") {
		t.Fatalf("want no-live-pane warning, got %+v %v", r, err)
	}
	r, err = m.muxInbox(daemon.MuxInboxRequest{Action: "send", From: "human", To: "*", Body: "hello"})
	if err != nil || r.Warning != "" {
		t.Fatalf("broadcast must not warn, got %+v %v", r, err)
	}
}

// B5: mail to a closed pane expires and no longer counts as unread.
func TestIssue50ClosedPaneMailExpires(t *testing.T) {
	dir := t.TempDir()
	m := NewWorkspaceManager(ManagerOptions{Root: dir, Config: config.Default(), InboxPath: filepath.Join(dir, "inbox.jsonl"), SkipTermPTY: true})
	defer m.Close()
	keep := m.FocusKind(PaneTerminal)
	_ = keep
	victim, err := m.SplitActive(SplitVertical, PaneTerminal)
	if err != nil || victim == nil {
		t.Skipf("split unavailable in this harness: %v", err)
	}
	ref := m.PaneRefByID(victim.ID)
	if _, err := m.muxInbox(daemon.MuxInboxRequest{Action: "send", From: "human", To: ref, Body: "ghost"}); err != nil {
		t.Fatal(err)
	}
	before := m.UnreadInboxCount("human", 0)
	if err := m.ClosePane(victim.ID); err != nil {
		t.Fatal(err)
	}
	m.sweepDeadPaneInbox()
	if after := m.UnreadInboxCount("human", 0); after != before-1 {
		t.Fatalf("want unread %d after close, got %d", before-1, after)
	}
}

// Review #3 (unread scoping) + #4 (sweep not on read path) + ack event nit.
func TestIssue50ReviewFollowups(t *testing.T) {
	dir := t.TempDir()
	m := NewWorkspaceManager(ManagerOptions{Root: dir, Config: config.Default(), InboxPath: filepath.Join(dir, "inbox.jsonl"), SkipTermPTY: true})
	defer m.Close()
	m.FocusKind(PaneTerminal)

	for _, to := range []string{"codex", "gemini", "*"} {
		if _, err := m.muxInbox(daemon.MuxInboxRequest{Action: "send", From: "claude", To: to, Body: "hi " + to}); err != nil {
			t.Fatal(err)
		}
	}
	res, err := m.muxInbox(daemon.MuxInboxRequest{Action: "list", Reader: "codex"})
	if err != nil || res.Unread != 2 {
		t.Fatalf("--reader codex unread should count only codex+broadcast (2), got %+v %v", res, err)
	}

	// A message to a pane UID that no longer exists stays untouched by list;
	// only a close event sweeps.
	if _, err := m.inbox.Post(inbox.Message{From: "claude", To: "pn_gone", Title: "ghost"}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.muxInbox(daemon.MuxInboxRequest{Action: "list"}); err != nil {
		t.Fatal(err)
	}
	for _, msg := range m.ListInbox(inbox.Filter{IncludeSuperseded: true}) {
		if msg.Expired {
			t.Fatal("list must not run the dead-pane sweep")
		}
	}

	// Re-acking an already-read ID publishes no per-message acked event.
	sent, _ := m.muxInbox(daemon.MuxInboxRequest{Action: "send", From: "claude", To: "codex", Body: "ack me"})
	if _, err := m.muxInbox(daemon.MuxInboxRequest{Action: "ack", Reader: "codex", IDs: []uint64{sent.Message.ID}}); err != nil {
		t.Fatal(err)
	}
	other, _ := m.muxInbox(daemon.MuxInboxRequest{Action: "send", From: "claude", To: "codex", Body: "second"})
	seq := m.events.CurrentSeq()
	if _, err := m.muxInbox(daemon.MuxInboxRequest{Action: "ack", Reader: "codex", IDs: []uint64{sent.Message.ID, other.Message.ID}}); err != nil {
		t.Fatal(err)
	}
	if got := m.events.CurrentSeq() - seq; got != 1 {
		t.Fatalf("want exactly 1 acked event (only the newly acked ID), got %d", got)
	}
}
