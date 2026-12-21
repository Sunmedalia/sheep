package core

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dodo/internal/config"
	"dodo/internal/daemon"
	"dodo/internal/inbox"
	"dodo/internal/terminal"
)

func review2Mgr(t *testing.T) *WorkspaceManager {
	dir := t.TempDir()
	m := NewWorkspaceManager(ManagerOptions{Root: dir, Config: config.Default(), InboxPath: filepath.Join(dir, "inbox.jsonl"), SkipTermPTY: true})
	t.Cleanup(m.Close)
	return m
}

func review2Drain(ch <-chan daemon.MuxEvent, typ string) []daemon.MuxEvent {
	var out []daemon.MuxEvent
	deadline := time.After(200 * time.Millisecond)
	for {
		select {
		case ev := <-ch:
			if ev.Type == typ {
				out = append(out, ev)
			}
		case <-deadline:
			return out
		}
	}
}

// R1: ack of a message the reader cannot see must not emit inbox.acked.
func TestReview2_AckEventForInvisibleMessage(t *testing.T) {
	m := review2Mgr(t)
	m.FocusKind(PaneTerminal)
	a, _ := m.muxInbox(daemon.MuxInboxRequest{Action: "send", From: "claude", To: "pi-2", Body: "for pi-2"})
	b, _ := m.muxInbox(daemon.MuxInboxRequest{Action: "send", From: "claude", To: "pi-3", Body: "for pi-3"})
	ch, cancel := m.events.Subscribe(0, 256)
	defer cancel()
	res, err := m.muxInbox(daemon.MuxInboxRequest{Action: "ack", Reader: "pi-2", IDs: []uint64{a.Message.ID, b.Message.ID}})
	t.Logf("ack affected=%d err=%v", res.Affected, err)
	if got, _ := m.GetInbox(b.Message.ID); got.IsReadBy("pi-2") {
		t.Logf("NOTE: pi-3's message actually marked read by pi-2")
	}
	for _, ev := range review2Drain(ch, "inbox.acked") {
		if ev.InboxID == b.Message.DisplayID() {
			t.Errorf("regression: inbox.acked emitted for pi-3's message %s by pi-2 (not actually acked)", ev.InboxID)
		}
	}
}

// R2: closing any pane expires mail to panes owned by another process.
func TestReview2_SweepExpiresForeignPaneMail(t *testing.T) {
	m := review2Mgr(t)
	m.FocusKind(PaneTerminal)
	victim, err := m.SplitActive(SplitVertical, PaneTerminal)
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := m.inbox.Post(inbox.Message{From: "codex", To: "pn_otherproc", Title: "for another dodo process"})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.ClosePane(victim.ID); err != nil {
		t.Fatal(err)
	}
	m.sweepDeadPaneInbox()
	if got, _ := m.GetInbox(foreign.ID); got.Expired {
		t.Errorf("regression: closing local pane expired mail to foreign pane pn_otherproc (reason=%q)", got.ExpiredReason)
	}
}

// R3: bulk ack event carries no InboxFrom / WorkspaceID.
func TestReview2_BulkAckEventMissingFrom(t *testing.T) {
	m := review2Mgr(t)
	m.FocusKind(PaneTerminal)
	if _, err := m.muxInbox(daemon.MuxInboxRequest{Action: "send", From: "alice", To: "pi-2", Body: "x"}); err != nil {
		t.Fatal(err)
	}
	ch, cancel := m.events.Subscribe(0, 256)
	defer cancel()
	if _, err := m.muxInbox(daemon.MuxInboxRequest{Action: "ack", Reader: "pi-2", AllMessages: true}); err != nil {
		t.Fatal(err)
	}
	evs := review2Drain(ch, "inbox.acked")
	if len(evs) == 0 {
		t.Fatal("no acked event at all")
	}
	for _, ev := range evs {
		t.Logf("bulk acked event: from=%q to=%q ws=%d id=%q", ev.InboxFrom, ev.InboxTo, ev.WorkspaceID, ev.InboxID)
		if ev.InboxFrom == "" {
			t.Errorf("regression: bulk inbox.acked has empty InboxFrom; `watch --from alice` can never match it")
		}
	}
}

// R4: send --to <harness> warns even though hook injection delivers it.
func TestReview2_WarningForHarnessName(t *testing.T) {
	m := review2Mgr(t)
	p := m.FocusKind(PaneTerminal)
	m.RenamePane(p.ID, "claude-1")
	ref := m.PaneRefByID(p.ID)
	if _, err := m.muxHook(t.Context(), daemon.MuxHookRequest{Agent: "claude", Target: ref, Event: "SessionStart"}); err != nil {
		t.Fatal(err)
	}
	r, err := m.muxInbox(daemon.MuxInboxRequest{Action: "send", From: "human", To: "claude", Body: "harness-addressed"})
	if err != nil {
		t.Fatal(err)
	}
	accept := true
	hr, _ := m.muxHook(t.Context(), daemon.MuxHookRequest{Agent: "claude", Target: ref, Event: "UserPromptSubmit", AcceptContext: &accept})
	delivered := hr.AdditionalContext != ""
	t.Logf("warning=%q delivered=%v", r.Warning, delivered)
	if r.Warning != "" && delivered {
		t.Errorf("regression: send warned %q but the message was injected", r.Warning)
	}
}

// R5 (nit): delivered event names the harness, not the pane key the state lives under.
func TestReview2_DeliveredRecipientForUnnamedPane(t *testing.T) {
	m := review2Mgr(t)
	p := m.FocusKind(PaneTerminal)
	ref := m.PaneRefByID(p.ID)
	if _, err := m.muxHook(t.Context(), daemon.MuxHookRequest{Agent: "claude", Target: ref, Event: "SessionStart"}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.muxInbox(daemon.MuxInboxRequest{Action: "send", From: "human", To: ref, Body: "to the pane"}); err != nil {
		t.Fatal(err)
	}
	ch, cancel := m.events.Subscribe(0, 256)
	defer cancel()
	accept := true
	if _, err := m.muxHook(t.Context(), daemon.MuxHookRequest{Agent: "claude", Target: ref, Event: "UserPromptSubmit", AcceptContext: &accept}); err != nil {
		t.Fatal(err)
	}
	evs := review2Drain(ch, "inbox.delivered")
	if len(evs) == 0 {
		t.Fatal("no delivered event")
	}
	for _, ev := range evs {
		t.Logf("delivered: recipient=%q to=%q pane uid=%q ref=%q", ev.InboxRecipient, ev.InboxTo, p.UID, ref)
		if ev.InboxRecipient != inbox.NormalizeRecipient(p.UID) && ev.InboxRecipient != ref {
			t.Errorf("regression: delivered recipient=%q, not the pane key", ev.InboxRecipient)
		}
	}
}

// Review3 #1: Pi extension injects context via --json; sending to pi-1/pi must not warn.
func TestReview3_PiHookNoSpuriousWarning(t *testing.T) {
	m := review2Mgr(t)
	p := m.FocusKind(PaneTerminal)
	m.RenamePane(p.ID, "pi-1")
	ref := m.PaneRefByID(p.ID)
	if _, err := m.muxHook(t.Context(), daemon.MuxHookRequest{Agent: "pi", Target: ref, Event: "SessionStart"}); err != nil {
		t.Fatal(err)
	}
	for _, to := range []string{"pi-1", "pi", ref} {
		r, err := m.muxInbox(daemon.MuxInboxRequest{Action: "send", From: "human", To: to, Body: "hi pi"})
		if err != nil {
			t.Fatalf("send to %s: %v", to, err)
		}
		if r.Warning != "" {
			t.Errorf("send to %s warned %q, want empty", to, r.Warning)
		}
	}
	// Stale external agent (shell exited / different foreground) must still warn.
	p.SetDetectedAgent(&DetectedTerminalAgent{Foreground: "make"})
	r, err := m.muxInbox(daemon.MuxInboxRequest{Action: "send", From: "human", To: "pi-1", Body: "after exit"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(r.Warning, "stale") {
		t.Errorf("want stale-hook warning when foreground is make, got %q", r.Warning)
	}
}

// Review3 #2: CloseWorkspaceTab (kill-tab) emits pane.closed and expires mail to closed tab panes.
func TestReview3_CloseWorkspaceTabExpiresPaneMail(t *testing.T) {
	m := review2Mgr(t)
	m.FocusKind(PaneTerminal)
	ws := m.ActiveWorkspace()
	m.NewWorkspaceTab()
	tab := ws.WorkspaceTab
	p := ws.ActivePane()
	if tab == nil || p == nil {
		t.Fatal("NewWorkspaceTab created no tab/pane")
	}
	ref := m.PaneRefByID(p.ID)
	sent, err := m.muxInbox(daemon.MuxInboxRequest{Action: "send", From: "human", To: ref, Body: "tab mail"})
	if err != nil || sent.Message == nil {
		t.Fatalf("send: %v", err)
	}
	if err := m.CloseWorkspaceTab(ws.ID, tab.ID); err != nil {
		t.Fatalf("CloseWorkspaceTab: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if got, ok := m.GetInbox(sent.Message.ID); ok && got.Expired {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("mail to pane in killed tab was not expired")
}

// Review3 #3: stale permission hook must clear hook-sourced Blocked so State is not stuck in "blocked".
func TestReview3_StalePermissionHookClearsBlockedState(t *testing.T) {
	busy := false
	info := daemon.MuxPaneInfo{
		Kind:               string(PaneTerminal),
		ExternalAgent:      "claude",
		ExternalAgentState: "permission",
		Blocked:            true,
		BlockSource:        "hook",
		BlockKind:          "permission",
		BlockSummary:       "claude waiting for approval",
		PendingPermissions: 1,
		Idle:               &busy,
	}
	applyExternalAgentStaleness(&info, true, terminal.Inspection{}, nil)
	info.State = computeUnifiedPaneState(info)
	if !info.ExternalAgentStale {
		t.Fatal("want ExternalAgentStale=true")
	}
	if info.Blocked || info.PendingPermissions != 0 {
		t.Fatalf("want hook block cleared, got blocked=%v pending=%d", info.Blocked, info.PendingPermissions)
	}
	if info.State != "idle" {
		t.Fatalf("want state=idle after stale permission clears, got %q", info.State)
	}
}

// Review3 #4: explicit --reader <harness> inside an unnamed pane acks pane-addressed mail shown by B6.
func TestReview3_AckWithExplicitReaderInUnnamedPane(t *testing.T) {
	m := review2Mgr(t)
	p := m.FocusKind(PaneTerminal)
	ref := m.PaneRefByID(p.ID)
	if _, err := m.muxHook(t.Context(), daemon.MuxHookRequest{Agent: "claude", Target: ref, Event: "SessionStart"}); err != nil {
		t.Fatal(err)
	}
	sent, err := m.muxInbox(daemon.MuxInboxRequest{Action: "send", From: "codex", To: ref, Body: "for unnamed pane"})
	if err != nil || sent.Message == nil {
		t.Fatalf("send: %v", err)
	}
	listed, err := m.muxInbox(daemon.MuxInboxRequest{Action: "list", Target: ref, To: "claude", DirectOnly: true, UnreadOnly: true})
	if err != nil || listed.Total != 1 {
		t.Fatalf("precondition B6 list failed: %+v %v", listed, err)
	}
	acked, err := m.muxInbox(daemon.MuxInboxRequest{Action: "ack", SenderPane: p.UID, Reader: "claude", IDs: []uint64{sent.Message.ID}})
	if err != nil || acked.Affected != 1 {
		t.Fatalf("ack --reader claude inside unnamed pane failed: %+v %v", acked, err)
	}
	after, err := m.muxInbox(daemon.MuxInboxRequest{Action: "list", Target: ref, To: "claude", DirectOnly: true, UnreadOnly: true})
	if err != nil || after.Total != 0 {
		t.Fatalf("pane mail still unread after ack: %+v %v", after, err)
	}
}

// Review3 #6: programmatic AckInbox (used by TUI) also emits inbox.acked.
func TestReview3_AckInboxEmitsAckedEvent(t *testing.T) {
	m := review2Mgr(t)
	m.FocusKind(PaneTerminal)
	sent, err := m.muxInbox(daemon.MuxInboxRequest{Action: "send", From: "claude", To: "human", Body: "for operator"})
	if err != nil || sent.Message == nil {
		t.Fatal(err)
	}
	ch, cancel := m.events.Subscribe(0, 64)
	defer cancel()
	if n := m.AckInbox("human", 0, []uint64{sent.Message.ID}); n != 1 {
		t.Fatalf("AckInbox affected=%d want 1", n)
	}
	evs := review2Drain(ch, "inbox.acked")
	if len(evs) != 1 || evs[0].InboxID != sent.Message.DisplayID() {
		t.Fatalf("want 1 inbox.acked event for %s, got %+v", sent.Message.DisplayID(), evs)
	}
}
