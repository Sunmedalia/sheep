package core

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dodo/internal/agent/tools"
	"dodo/internal/config"
	"dodo/internal/daemon"
	"dodo/internal/inbox"
)

func TestHookAutoDeliversHighSignalEventsAndTargetedAdditionalContext(t *testing.T) {
	dir := t.TempDir()
	inboxPath := filepath.Join(dir, "inbox.jsonl")
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        dir,
		Config:      config.Default(),
		InboxPath:   inboxPath,
		SkipTermPTY: true,
	})
	defer mgr.Close()

	termPane := mgr.FocusKind(PaneTerminal)
	termRef := mgr.PaneRefByID(termPane.ID)
	evCh, unsub := mgr.events.Subscribe(0, 32)
	defer unsub()

	// 1. High-frequency PreToolUse must NOT auto-deliver to inbox.
	raw, err := mgr.HandleControlRPC(context.Background(), daemon.ActionMuxHook, mustMarshal(t, daemon.MuxHookRequest{
		Target:  termRef,
		Agent:   "claude",
		Event:   "PreToolUse",
		Tool:    "Read",
		Message: "main.go",
	}))
	if err != nil {
		t.Fatal(err)
	}
	var preResp daemon.MuxHookResponse
	_ = json.Unmarshal(raw, &preResp)
	if preResp.InboxID != 0 {
		t.Fatalf("expected PreToolUse not to spam inbox, got InboxID=%d", preResp.InboxID)
	}
	if len(mgr.ListInbox(inbox.Filter{})) != 0 {
		t.Fatal("expected empty inbox after noisy PreToolUse")
	}

	// 2. High-signal Stop hook DOES auto-deliver to inbox and increments UnreadInbox.
	raw, err = mgr.HandleControlRPC(context.Background(), daemon.ActionMuxHook, mustMarshal(t, daemon.MuxHookRequest{
		Target:  termRef,
		Agent:   "claude",
		Event:   "Stop",
		Message: "Finished refactoring auth middleware",
	}))
	if err != nil {
		t.Fatal(err)
	}
	var stopResp daemon.MuxHookResponse
	_ = json.Unmarshal(raw, &stopResp)
	if stopResp.InboxID == 0 {
		t.Fatalf("expected Stop hook to deliver to inbox, got %+v", stopResp)
	}
	if g := mgr.GlobalStats(); g.UnreadInbox != 1 {
		t.Fatalf("expected UnreadInbox=1, got %+v", g)
	}

	// Verify inbox.message event emitted on muxEventBus.
	gotInboxEv := false
	deadline := time.After(500 * time.Millisecond)
	for !gotInboxEv {
		select {
		case ev := <-evCh:
			if ev.Type == "inbox.message" {
				gotInboxEv = true
			}
		case <-deadline:
			t.Fatal("timed out waiting for inbox.message mux event")
		}
	}

	// 3. Another harness (codex) sends a direct message to @claude via mux.inbox RPC.
	sendRaw, err := mgr.HandleControlRPC(context.Background(), daemon.ActionMuxInbox, mustMarshal(t, daemon.MuxInboxRequest{
		Action: "send",
		From:   "codex",
		To:     "@claude",
		Body:   "Please fix nil check on line 42",
	}))
	if err != nil {
		t.Fatalf("mux.inbox send failed: %v", err)
	}
	var sendRes daemon.MuxInboxResponse
	_ = json.Unmarshal(sendRaw, &sendRes)
	if !sendRes.OK || sendRes.Message == nil || sendRes.Message.To != "claude" {
		t.Fatalf("unexpected mux.inbox send response: %+v", sendRes)
	}

	// 4. Claude triggers UserPromptSubmit -> receives AdditionalContext ONLY for its unread direct message, and auto-acks it.
	raw, err = mgr.HandleControlRPC(context.Background(), daemon.ActionMuxHook, mustMarshal(t, daemon.MuxHookRequest{
		Target: termRef,
		Agent:  "claude",
		Event:  "UserPromptSubmit",
	}))
	if err != nil {
		t.Fatal(err)
	}
	var submitResp daemon.MuxHookResponse
	_ = json.Unmarshal(raw, &submitResp)
	if !strings.Contains(submitResp.AdditionalContext, "Please fix nil check on line 42") {
		t.Fatalf("expected direct @claude message injected as AdditionalContext, got %q", submitResp.AdditionalContext)
	}
	if strings.Contains(submitResp.AdditionalContext, "Finished refactoring auth middleware") {
		t.Fatalf("broadcast message should not be injected as direct AdditionalContext: %q", submitResp.AdditionalContext)
	}

	// Second UserPromptSubmit does not re-inject the already-acked message.
	raw, err = mgr.HandleControlRPC(context.Background(), daemon.ActionMuxHook, mustMarshal(t, daemon.MuxHookRequest{
		Target: termRef,
		Agent:  "claude",
		Event:  "UserPromptSubmit",
	}))
	if err != nil {
		t.Fatal(err)
	}
	var submitResp2 daemon.MuxHookResponse
	_ = json.Unmarshal(raw, &submitResp2)
	if submitResp2.AdditionalContext != "" {
		t.Fatalf("expected no duplicate AdditionalContext after auto-ack, got %q", submitResp2.AdditionalContext)
	}

	// 5. Native agent Inbox tool handler can list and post messages through WorkspaceManager.
	ws := mgr.ActiveWorkspace()
	out, err := mgr.handleAgentInboxTool(context.Background(), ws.ID, ws.ActivePaneID, "dodo", tools.InboxRequest{
		Action:  "send",
		To:      "codex",
		Message: "Tests are green",
	})
	if err != nil || !strings.Contains(out, "dodo -> codex") {
		t.Fatalf("native Inbox tool send failed: out=%q err=%v", out, err)
	}
	listOut, err := mgr.handleAgentInboxTool(context.Background(), ws.ID, ws.ActivePaneID, "codex", tools.InboxRequest{
		Action:     "list",
		UnreadOnly: true,
	})
	if err != nil || !strings.Contains(listOut, "Tests are green") {
		t.Fatalf("native Inbox tool list for codex failed: out=%q err=%v", listOut, err)
	}
}

func TestMuxInboxClearWorkspaceScopingOnline(t *testing.T) {
	dir := t.TempDir()
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        dir,
		Config:      config.Default(),
		InboxPath:   filepath.Join(dir, "inbox.jsonl"),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	ws1 := mgr.ActiveWorkspace()
	ws2, _ := mgr.CreateSharedWorkspace("second", PaneAgent)

	mgr.PostInbox(inbox.Message{WorkspaceID: ws1.ID, From: "claude", Title: "ws1 msg"})
	mgr.PostInbox(inbox.Message{WorkspaceID: ws2.ID, From: "codex", Title: "ws2 msg"})

	// Active workspace is ws2; clear with AllWorkspaces=false must clear ONLY ws2 and keep ws1.
	raw, err := mgr.HandleControlRPC(context.Background(), daemon.ActionMuxInbox, mustMarshal(t, daemon.MuxInboxRequest{
		Action:        "clear",
		AllWorkspaces: false,
	}))
	if err != nil {
		t.Fatalf("mux.inbox clear active workspace failed: %v", err)
	}
	var res daemon.MuxInboxResponse
	_ = json.Unmarshal(raw, &res)
	if res.Affected != 1 {
		t.Fatalf("expected 1 message cleared for ws2, got %+v", res)
	}
	rem := mgr.ListInbox(inbox.Filter{})
	if len(rem) != 1 || rem[0].WorkspaceID != ws1.ID || rem[0].Title != "ws1 msg" {
		t.Fatalf("expected ws1 message preserved after clearing ws2, got %+v", rem)
	}

	// Re-add ws2 message and explicitly clear ws1 via WorkspaceID -> preserves ws2.
	mgr.PostInbox(inbox.Message{WorkspaceID: ws2.ID, From: "codex", Title: "ws2 msg 2"})
	if _, err := mgr.HandleControlRPC(context.Background(), daemon.ActionMuxInbox, mustMarshal(t, daemon.MuxInboxRequest{
		Action:        "clear",
		WorkspaceID:   ws1.ID,
		AllWorkspaces: false,
	})); err != nil {
		t.Fatalf("mux.inbox clear ws1 failed: %v", err)
	}
	rem = mgr.ListInbox(inbox.Filter{})
	if len(rem) != 1 || rem[0].WorkspaceID != ws2.ID {
		t.Fatalf("expected ws2 message preserved after clearing ws1, got %+v", rem)
	}

	// Clear with AllWorkspaces=true clears everything.
	mgr.PostInbox(inbox.Message{WorkspaceID: ws1.ID, From: "claude", Title: "ws1 msg 2"})
	if _, err := mgr.HandleControlRPC(context.Background(), daemon.ActionMuxInbox, mustMarshal(t, daemon.MuxInboxRequest{
		Action:        "clear",
		AllWorkspaces: true,
	})); err != nil {
		t.Fatalf("mux.inbox clear --all failed: %v", err)
	}
	if rem := mgr.ListInbox(inbox.Filter{}); len(rem) != 0 {
		t.Fatalf("expected empty inbox after AllWorkspaces=true clear, got %+v", rem)
	}
}

func TestMuxInboxSendExplicitWorkspaceAndNonInjectingAgentPreservesUnread(t *testing.T) {
	dir := t.TempDir()
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        dir,
		Config:      config.Default(),
		InboxPath:   filepath.Join(dir, "inbox.jsonl"),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	ws1 := mgr.ActiveWorkspace()
	ws1Pane := ws1.ActivePane()
	ws2, _ := mgr.CreateSharedWorkspace("second", PaneAgent)

	// Send with explicit WorkspaceID=ws2.ID while Target points to ws1Pane -> must keep ws2.ID!
	raw, err := mgr.HandleControlRPC(context.Background(), daemon.ActionMuxInbox, mustMarshal(t, daemon.MuxInboxRequest{
		Action:      "send",
		Target:      mgr.PaneRefByID(ws1Pane.ID),
		WorkspaceID: ws2.ID,
		From:        "claude",
		To:          "codex",
		Body:        "targeted for ws2",
	}))
	if err != nil {
		t.Fatalf("mux.inbox send failed: %v", err)
	}
	var sendResp daemon.MuxInboxResponse
	_ = json.Unmarshal(raw, &sendResp)
	if sendResp.Message == nil || sendResp.Message.WorkspaceID != ws2.ID {
		t.Fatalf("expected explicit WorkspaceID=%d preserved over Target, got %+v", ws2.ID, sendResp.Message)
	}

	// Turn-start hook for cursor (which does not inject additionalContext by default) must NOT ack @cursor unread messages.
	mgr.PostInbox(inbox.Message{WorkspaceID: ws2.ID, From: "claude", To: "cursor", Title: "for cursor"})
	cursorHookRaw, err := mgr.HandleControlRPC(context.Background(), daemon.ActionMuxHook, mustMarshal(t, daemon.MuxHookRequest{
		Agent: "cursor",
		Event: "UserPromptSubmit",
	}))
	if err != nil {
		t.Fatalf("mux.hook cursor failed: %v", err)
	}
	var cursorHookResp daemon.MuxHookResponse
	_ = json.Unmarshal(cursorHookRaw, &cursorHookResp)
	if cursorHookResp.AdditionalContext != "" {
		t.Fatalf("expected no AdditionalContext for cursor, got %q", cursorHookResp.AdditionalContext)
	}
	if unread := mgr.UnreadInboxCount("cursor", ws2.ID); unread != 1 {
		t.Fatalf("expected cursor direct message to remain unread (1), got %d", unread)
	}

	// Even for claude, explicit AcceptContext=false must preserve unread; subsequent default call injects once.
	mgr.PostInbox(inbox.Message{WorkspaceID: ws2.ID, From: "codex", To: "claude", Title: "for claude"})
	noCtx := false
	claudeNoCtxRaw, err := mgr.HandleControlRPC(context.Background(), daemon.ActionMuxHook, mustMarshal(t, daemon.MuxHookRequest{
		Agent:         "claude",
		Event:         "UserPromptSubmit",
		AcceptContext: &noCtx,
	}))
	if err != nil {
		t.Fatalf("mux.hook claude AcceptContext=false failed: %v", err)
	}
	var claudeNoCtxResp daemon.MuxHookResponse
	_ = json.Unmarshal(claudeNoCtxRaw, &claudeNoCtxResp)
	if claudeNoCtxResp.AdditionalContext != "" || mgr.UnreadInboxCount("claude", ws2.ID) != 1 {
		t.Fatalf("expected AcceptContext=false to preserve claude unread, resp=%+v unread=%d", claudeNoCtxResp, mgr.UnreadInboxCount("claude", ws2.ID))
	}
	claudeOnceRaw, err := mgr.HandleControlRPC(context.Background(), daemon.ActionMuxHook, mustMarshal(t, daemon.MuxHookRequest{
		Agent: "claude",
		Event: "UserPromptSubmit",
	}))
	if err != nil {
		t.Fatalf("mux.hook claude failed: %v", err)
	}
	var claudeOnceResp daemon.MuxHookResponse
	_ = json.Unmarshal(claudeOnceRaw, &claudeOnceResp)
	if !strings.Contains(claudeOnceResp.AdditionalContext, "for claude") {
		t.Fatalf("expected claude to receive direct context once, got %+v", claudeOnceResp)
	}
	claudeSecondRaw, _ := mgr.HandleControlRPC(context.Background(), daemon.ActionMuxHook, mustMarshal(t, daemon.MuxHookRequest{
		Agent: "claude",
		Event: "UserPromptSubmit",
	}))
	var claudeSecondResp daemon.MuxHookResponse
	_ = json.Unmarshal(claudeSecondRaw, &claudeSecondResp)
	if claudeSecondResp.AdditionalContext != "" {
		t.Fatalf("expected second claude prompt not to re-inject acked message, got %q", claudeSecondResp.AdditionalContext)
	}

	// Gemini BeforeAgent also injects once and acks.
	mgr.PostInbox(inbox.Message{WorkspaceID: ws2.ID, From: "codex", To: "gemini", Title: "for gemini"})
	gemOnceRaw, err := mgr.HandleControlRPC(context.Background(), daemon.ActionMuxHook, mustMarshal(t, daemon.MuxHookRequest{
		Agent: "gemini",
		Event: "BeforeAgent",
	}))
	if err != nil {
		t.Fatalf("mux.hook gemini failed: %v", err)
	}
	var gemOnceResp daemon.MuxHookResponse
	_ = json.Unmarshal(gemOnceRaw, &gemOnceResp)
	if !strings.Contains(gemOnceResp.AdditionalContext, "for gemini") {
		t.Fatalf("expected gemini to receive direct context once, got %+v", gemOnceResp)
	}
	gemSecondRaw, _ := mgr.HandleControlRPC(context.Background(), daemon.ActionMuxHook, mustMarshal(t, daemon.MuxHookRequest{
		Agent: "gemini",
		Event: "BeforeAgent",
	}))
	var gemSecondResp daemon.MuxHookResponse
	_ = json.Unmarshal(gemSecondRaw, &gemSecondResp)
	if gemSecondResp.AdditionalContext != "" {
		t.Fatalf("expected second gemini BeforeAgent not to re-inject acked message, got %q", gemSecondResp.AdditionalContext)
	}
}

func TestMuxInboxSendPersistenceFailureReturnsErrorAndPublishesNoEvent(t *testing.T) {
	dir := t.TempDir()
	inboxPath := filepath.Join(dir, "inbox.jsonl")
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        dir,
		Config:      config.Default(),
		InboxPath:   inboxPath,
		SkipTermPTY: true,
	})
	defer mgr.Close()

	evCh, unsub := mgr.events.Subscribe(0, 16)
	defer unsub()

	// Replace the JSONL file path with a directory of the same name to force disk failure.
	_ = os.Remove(inboxPath)
	if err := os.Mkdir(inboxPath, 0o700); err != nil {
		t.Fatal(err)
	}

	_, err := mgr.HandleControlRPC(context.Background(), daemon.ActionMuxInbox, mustMarshal(t, daemon.MuxInboxRequest{
		Action: "send",
		From:   "claude",
		Body:   "must fail on disk error",
	}))
	if err == nil {
		t.Fatal("expected mux.inbox send to return an error when inbox path is replaced by a directory")
	}

	// Ensure no inbox.message event was published.
	select {
	case ev := <-evCh:
		if ev.Type == "inbox.message" {
			t.Fatalf("expected no inbox.message event on persistence failure, got %+v", ev)
		}
	case <-time.After(50 * time.Millisecond):
	}

	// Ensure failed message was not committed to in-memory store.
	if msgs := mgr.ListInbox(inbox.Filter{}); len(msgs) != 0 {
		t.Fatalf("expected in-memory inbox unchanged (0 msgs) on persistence failure, got %+v", msgs)
	}

	// Also ensure mux.inbox ack [0] returns an error rather than marking all read.
	if _, err := mgr.HandleControlRPC(context.Background(), daemon.ActionMuxInbox, mustMarshal(t, daemon.MuxInboxRequest{
		Action: "ack",
		Reader: "human",
		IDs:    []uint64{0},
	})); err == nil {
		t.Fatal("expected mux.inbox ack with ID 0 to fail")
	}
}

func TestInboxPaneRoutingAndPiIsolation(t *testing.T) {
	dir := t.TempDir()
	m := NewWorkspaceManager(ManagerOptions{Root: dir, Config: config.Default(), InboxPath: filepath.Join(dir, "inbox.jsonl"), SkipTermPTY: true})
	defer m.Close()
	ws := m.ActiveWorkspace()
	native := ws.ActivePane()
	one := m.FocusKind(PaneTerminal)
	two := m.NewWorkspaceTabWithKind(PaneTerminal)
	m.RenamePane(one.ID, "pi-1")
	m.RenamePane(two.ID, "pi-2")
	ref := m.PaneRefByID(two.ID)
	for _, req := range []daemon.MuxInboxRequest{
		{Action: "send", From: "dodo", Target: ref, Body: "by target"},
		{Action: "send", From: "dodo", To: ref, Body: "by ref"},
		{Action: "send", From: "dodo", To: two.UID, Body: "by uid"},
		{Action: "send", From: "pi-1", To: "@PI-2", Body: "by name"},
	} {
		res, err := m.muxInbox(req)
		if err != nil || res.Message.IsBroadcast() || !res.Message.IsDirectTo("pi-2") || !res.Message.IsReadBy(req.From) {
			t.Fatalf("%+v: %+v %v", req, res.Message, err)
		}
	}
	if _, err := m.muxInbox(daemon.MuxInboxRequest{Action: "send", SenderPane: one.UID, From: "human", Body: "fake"}); err == nil {
		t.Fatal("spoofed sender accepted")
	}
	res, err := m.muxInbox(daemon.MuxInboxRequest{Action: "ack", Reader: "pi-1", AllMessages: true})
	if err != nil || res.Affected != 0 || m.UnreadInboxCount("pi-2", ws.ID) != 4 {
		t.Fatal(res, err)
	}
	out, err := m.handleAgentInboxTool(t.Context(), ws.ID, native.ID, "dodo", tools.InboxRequest{Action: "list"})
	if err != nil || !strings.Contains(out, "by name") {
		t.Fatal(out, err)
	}
	accept := true
	submit := func(p *Pane) string {
		r, e := m.muxHook(t.Context(), daemon.MuxHookRequest{Agent: "pi", Target: p.UID, Event: "UserPromptSubmit", AcceptContext: &accept})
		if e != nil {
			t.Fatal(e)
		}
		return r.AdditionalContext
	}
	if got := submit(one); got != "" {
		t.Fatal(got)
	}
	got := submit(two)
	for _, want := range []string{"by target", "by ref", "by uid", "by name"} {
		if !strings.Contains(got, want) {
			t.Fatal(got)
		}
	}
	if second, unread := submit(two), m.UnreadInboxCount("pi-2", ws.ID); second != "" || unread != 4 {
		t.Fatalf("expected no duplicate immediate injection while staying unread until ack: second=%q unread=%d", second, unread)
	}
	if res, err = m.muxInbox(daemon.MuxInboxRequest{Action: "ack", Reader: "pi-2", AllMessages: true}); err != nil || res.Affected != 4 || res.Unread != 0 {
		t.Fatalf("explicit ack failed: %+v %v", res, err)
	}
	res, err = m.muxInbox(daemon.MuxInboxRequest{Action: "unack", Reader: "pi-2", IDs: []uint64{1}})
	if err != nil || res.Affected != 1 || res.Unread != 1 {
		t.Fatal(res, err)
	}
}

func TestUnnamedSiblingPaneIsolationAndSenderPanePreserved(t *testing.T) {
	dir := t.TempDir()
	m := NewWorkspaceManager(ManagerOptions{Root: dir, Config: config.Default(), InboxPath: filepath.Join(dir, "inbox.jsonl"), SkipTermPTY: true})
	defer m.Close()
	ws1 := m.ActiveWorkspace()
	ws2, _ := m.CreateSharedWorkspace("second", PaneAgent)
	paneA := m.FocusKind(PaneTerminal)
	paneB := m.NewWorkspaceTabWithKind(PaneTerminal)
	paneA.SetDetectedAgent(&DetectedTerminalAgent{Agent: "pi", AgentName: "pi", CommandActive: true})
	paneB.SetDetectedAgent(&DetectedTerminalAgent{Agent: "pi", AgentName: "pi", CommandActive: true})

	refA := m.PaneRefByID(paneA.ID)
	refB := m.PaneRefByID(paneB.ID)
	// Conflicting workspace with pane target must fail even when To is populated.
	if _, err := m.muxInbox(daemon.MuxInboxRequest{
		Action:      "send",
		SenderPane:  paneA.UID,
		Target:      refB,
		To:          refB,
		WorkspaceID: ws1.ID,
		Body:        "wrong workspace",
	}); err == nil {
		t.Fatal("expected workspace conflict error for pane-targeted send")
	}

	// Sending from paneA to unnamed paneB must record paneA as sender PaneRef and leave RecipientName empty.
	sendRes, err := m.muxInbox(daemon.MuxInboxRequest{
		Action:     "send",
		SenderPane: paneA.UID,
		Target:     refB,
		To:         refB,
		Body:       "only for unnamed paneB",
	})
	if err != nil || sendRes.Message == nil {
		t.Fatalf("send failed: %+v %v", sendRes, err)
	}
	if sendRes.Message.PaneRef != refA {
		t.Fatalf("expected sender PaneRef=%q, got %q", refA, sendRes.Message.PaneRef)
	}
	if sendRes.Message.RecipientName != "" || sendRes.Message.To != paneB.UID {
		t.Fatalf("expected unnamed paneB to have empty RecipientName and To=%q, got %+v", paneB.UID, sendRes.Message)
	}

	// Generic harness reader "pi" must not see or ack paneB's pane-addressed message.
	if got := m.ListInbox(inbox.Filter{WorkspaceID: ws2.ID, To: "pi"}); len(got) != 0 {
		t.Fatalf("generic --to pi leaked unnamed pane message: %+v", got)
	}
	ackRes, err := m.muxInbox(daemon.MuxInboxRequest{Action: "ack", Reader: "pi", WorkspaceID: ws2.ID, AllMessages: true})
	if err != nil || ackRes.Affected != 0 || m.UnreadInboxCount(paneB.UID, ws2.ID) != 1 {
		t.Fatalf("generic pi ack stole unnamed paneB message: %+v err=%v unread=%d", ackRes, err, m.UnreadInboxCount(paneB.UID, ws2.ID))
	}

	// Turn-start hook delivers to paneB only, clears paneB's unread count, and does not duplicate.
	accept := true
	submit := func(p *Pane) string {
		r, e := m.muxHook(t.Context(), daemon.MuxHookRequest{Agent: "pi", Target: p.UID, Event: "UserPromptSubmit", AcceptContext: &accept})
		if e != nil {
			t.Fatal(e)
		}
		return r.AdditionalContext
	}
	if got := submit(paneA); got != "" {
		t.Fatalf("paneA unexpectedly received paneB mail: %q", got)
	}
	if got := submit(paneB); !strings.Contains(got, "only for unnamed paneB") {
		t.Fatalf("paneB did not receive its mail: %q", got)
	}
	if m.UnreadInboxCount(paneB.UID, ws2.ID) != 1 || submit(paneB) != "" {
		t.Fatalf("expected paneB unread=1 until explicit ack and no duplicate immediate injection, unread=%d", m.UnreadInboxCount(paneB.UID, ws2.ID))
	}
	if res, err := m.muxInbox(daemon.MuxInboxRequest{Action: "ack", Reader: refB, IDs: []uint64{sendRes.Message.ID}}); err != nil || res.Affected != 1 || m.UnreadInboxCount(paneB.UID, ws2.ID) != 0 {
		t.Fatalf("ack by refB failed: %+v err=%v unread=%d", res, err, m.UnreadInboxCount(paneB.UID, ws2.ID))
	}
	// Unacking via pane ref restores unread for paneB.
	if res, err := m.muxInbox(daemon.MuxInboxRequest{Action: "unack", Reader: refB, IDs: []uint64{sendRes.Message.ID}}); err != nil || res.Affected != 1 || m.UnreadInboxCount(paneB.UID, ws2.ID) != 1 {
		t.Fatalf("unack by refB failed: %+v err=%v unread=%d", res, err, m.UnreadInboxCount(paneB.UID, ws2.ID))
	}
	// Auto-inferred ack from unnamed paneB (even when running detected "pi") acks its pane-addressed message under paneB.UID.
	if res, err := m.muxInbox(daemon.MuxInboxRequest{Action: "ack", SenderPane: paneB.UID, IDs: []uint64{sendRes.Message.ID}}); err != nil || res.Affected != 1 || m.UnreadInboxCount(paneB.UID, ws2.ID) != 0 {
		t.Fatalf("inferred ack from unnamed paneB failed: %+v err=%v unread=%d", res, err, m.UnreadInboxCount(paneB.UID, ws2.ID))
	}
	// Bulk unack --all and ack --all / --up-to from unnamed paneB must also cover pane-addressed messages.
	if res, err := m.muxInbox(daemon.MuxInboxRequest{Action: "unack", SenderPane: paneB.UID, WorkspaceID: ws2.ID, AllMessages: true}); err != nil || res.Affected < 1 || m.UnreadInboxCount(paneB.UID, ws2.ID) != 1 {
		t.Fatalf("inferred bulk unack --all from unnamed paneB failed: %+v err=%v unread=%d", res, err, m.UnreadInboxCount(paneB.UID, ws2.ID))
	}
	if res, err := m.muxInbox(daemon.MuxInboxRequest{Action: "ack", SenderPane: paneB.UID, WorkspaceID: ws2.ID, AllMessages: true}); err != nil || res.Affected < 1 || m.UnreadInboxCount(paneB.UID, ws2.ID) != 0 || res.Unread != 0 {
		t.Fatalf("inferred bulk ack --all from unnamed paneB failed: %+v err=%v unread=%d", res, err, m.UnreadInboxCount(paneB.UID, ws2.ID))
	}
	if res, err := m.muxInbox(daemon.MuxInboxRequest{Action: "unack", SenderPane: paneB.UID, WorkspaceID: ws2.ID, UpToID: sendRes.Message.ID}); err != nil || res.Affected < 1 || m.UnreadInboxCount(paneB.UID, ws2.ID) != 1 {
		t.Fatalf("inferred bulk unack --up-to from unnamed paneB failed: %+v err=%v unread=%d", res, err, m.UnreadInboxCount(paneB.UID, ws2.ID))
	}
	if res, err := m.muxInbox(daemon.MuxInboxRequest{Action: "ack", SenderPane: paneB.UID, WorkspaceID: ws2.ID, UpToID: sendRes.Message.ID}); err != nil || res.Affected < 1 || m.UnreadInboxCount(paneB.UID, ws2.ID) != 0 {
		t.Fatalf("inferred bulk ack --up-to from unnamed paneB failed: %+v err=%v unread=%d", res, err, m.UnreadInboxCount(paneB.UID, ws2.ID))
	}
}

func TestHookBroadcastInstanceIdentityToolFailureAggregationAndReinjectCooldown(t *testing.T) {
	dir := t.TempDir()
	m := NewWorkspaceManager(ManagerOptions{Root: dir, Config: config.Default(), InboxPath: filepath.Join(dir, "inbox.jsonl"), SkipTermPTY: true})
	defer m.Close()
	m.injectCooldown = 25 * time.Millisecond

	p := m.FocusKind(PaneTerminal)
	m.RenamePane(p.ID, "pi-1")
	ref := m.PaneRefByID(p.ID)

	// 1. Stop hook broadcast uses custom instance name "pi-1" instead of generic "pi".
	stopRes, err := m.muxHook(t.Context(), daemon.MuxHookRequest{Agent: "pi", Target: ref, Event: "Stop", Message: "round 1 done"})
	if err != nil || stopRes.InboxID == 0 {
		t.Fatalf("Stop hook failed: %+v %v", stopRes, err)
	}
	msg, ok := m.GetInbox(stopRes.InboxID)
	if !ok || msg.From != "pi-1" || msg.Kind != "done" || msg.PaneRef != ref {
		t.Fatalf("expected hook broadcast from=pi-1 paneRef=%s, got %+v", ref, msg)
	}

	// 2. Single and double PostToolUseFailure stay running mid-turn and do NOT spam inbox;
	// 3rd consecutive failure posts aggregated alert EVEN when PreToolUse / model hooks fire in between.
	for i := 1; i <= 2; i++ {
		_, _ = m.muxHook(t.Context(), daemon.MuxHookRequest{Agent: "pi", Target: ref, Event: "PreToolUse", Tool: "Bash"})
		r, err := m.muxHook(t.Context(), daemon.MuxHookRequest{Agent: "pi", Target: ref, Event: "PostToolUseFailure", Tool: "Bash", Message: "bad flag"})
		if err != nil || r.State != "running" || r.InboxID != 0 {
			t.Fatalf("failure #%d should stay running and not post to inbox: resp=%+v err=%v", i, r, err)
		}
		_, _ = m.muxHook(t.Context(), daemon.MuxHookRequest{Agent: "pi", Target: ref, Event: "BeforeModel"})
	}
	_, _ = m.muxHook(t.Context(), daemon.MuxHookRequest{Agent: "pi", Target: ref, Event: "PreToolUse", Tool: "Bash"})
	r3, err := m.muxHook(t.Context(), daemon.MuxHookRequest{Agent: "pi", Target: ref, Event: "PostToolUseFailure", Tool: "Bash", Message: "bad flag"})
	if err != nil || r3.InboxID == 0 {
		t.Fatalf("3rd consecutive failure should post aggregated inbox alert: resp=%+v err=%v", r3, err)
	}
	errMsg, ok := m.GetInbox(r3.InboxID)
	if !ok || errMsg.From != "pi-1" || errMsg.Kind != "error" || !strings.Contains(errMsg.Title, "Repeated tool failures (3x") {
		t.Fatalf("unexpected aggregated failure inbox message: %+v", errMsg)
	}

	// Successful PostToolUse resets streak so next single failure stays quiet.
	_, _ = m.muxHook(t.Context(), daemon.MuxHookRequest{Agent: "pi", Target: ref, Event: "PostToolUse", Tool: "Bash"})
	rAfter, err := m.muxHook(t.Context(), daemon.MuxHookRequest{Agent: "pi", Target: ref, Event: "PostToolUseFailure", Tool: "Bash", Message: "one-off"})
	if err != nil || rAfter.InboxID != 0 {
		t.Fatalf("expected reset streak after PostToolUse success, got resp=%+v err=%v", rAfter, err)
	}

	// 3. Turn-start injection re-injects after cooldown expires if unacked, and stops once acked.
	sent, err := m.muxInbox(daemon.MuxInboxRequest{Action: "send", From: "dodo", To: "pi-1", Body: "please check crash recovery"})
	if err != nil || sent.Message == nil {
		t.Fatalf("send failed: %+v %v", sent, err)
	}
	accept := true
	first, _ := m.muxHook(t.Context(), daemon.MuxHookRequest{Agent: "pi", Target: ref, Event: "UserPromptSubmit", AcceptContext: &accept})
	if !strings.Contains(first.AdditionalContext, "please check crash recovery") {
		t.Fatalf("expected initial injection, got %q", first.AdditionalContext)
	}
	immediate, _ := m.muxHook(t.Context(), daemon.MuxHookRequest{Agent: "pi", Target: ref, Event: "UserPromptSubmit", AcceptContext: &accept})
	if immediate.AdditionalContext != "" {
		t.Fatalf("expected cooldown to prevent immediate duplicate injection, got %q", immediate.AdditionalContext)
	}
	time.Sleep(35 * time.Millisecond)
	reinjected, _ := m.muxHook(t.Context(), daemon.MuxHookRequest{Agent: "pi", Target: ref, Event: "UserPromptSubmit", AcceptContext: &accept})
	if !strings.Contains(reinjected.AdditionalContext, "please check crash recovery") {
		t.Fatalf("expected unacked message to re-inject after cooldown, got %q", reinjected.AdditionalContext)
	}
	// After explicit ack, never re-injects even after cooldown.
	if _, err := m.muxInbox(daemon.MuxInboxRequest{Action: "ack", Reader: "pi-1", IDs: []uint64{sent.Message.ID}}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(35 * time.Millisecond)
	afterAck, _ := m.muxHook(t.Context(), daemon.MuxHookRequest{Agent: "pi", Target: ref, Event: "UserPromptSubmit", AcceptContext: &accept})
	if afterAck.AdditionalContext != "" {
		t.Fatalf("expected no re-injection after explicit ack, got %q", afterAck.AdditionalContext)
	}
	// Unack clears both ReadBy and InjectedBy so message is immediately eligible for re-injection
	// even when cooldown is long.
	m.injectCooldown = time.Hour
	if _, err := m.muxInbox(daemon.MuxInboxRequest{Action: "unack", Reader: "pi-1", IDs: []uint64{sent.Message.ID}}); err != nil {
		t.Fatal(err)
	}
	afterUnack, _ := m.muxHook(t.Context(), daemon.MuxHookRequest{Agent: "pi", Target: ref, Event: "UserPromptSubmit", AcceptContext: &accept})
	if !strings.Contains(afterUnack.AdditionalContext, "please check crash recovery") {
		t.Fatalf("expected immediate re-injection after unack, got %q", afterUnack.AdditionalContext)
	}
}
