package core

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dodo/internal/agent/llm"
	"dodo/internal/config"
	"dodo/internal/group"
)

func TestGroupReopenRestoresNativeSession(t *testing.T) {
	home := t.TempDir()
	for _, key := range []string{"HOME", "XDG_CONFIG_HOME", "APPDATA"} {
		t.Setenv(key, home)
	}
	root := t.TempDir()
	cfg := testNativeConfig("anthropic", "claude-sonnet-4-5")
	cfg.AgentSecrets = map[string]string{"anthropic": "test-key"}
	m := NewWorkspaceManager(ManagerOptions{Root: root, Config: cfg, InboxPath: filepath.Join(root, "inbox", "test.jsonl"), SkipTermPTY: true})
	t.Cleanup(m.Close)
	g, err := m.EnsureDefaultGroup()
	if err != nil {
		t.Fatal(err)
	}
	mem, err := m.AddGroupMember(t.Context(), group.AddMemberRequest{Group: g.ID, Alias: "alice", AgentID: config.NativeAgentID})
	if err != nil {
		t.Fatal(err)
	}
	agent := func(uid string) *AgentController {
		t.Helper()
		m.mu.RLock()
		defer m.mu.RUnlock()
		_, p, err := m.resolveTargetLocked(uid)
		if err != nil || p == nil || p.Agent == nil {
			t.Fatal("missing agent", err)
		}
		return p.Agent
	}
	old := agent(mem.PaneUID)
	old.SetProviderFactory(func(_ string, _ config.LLMProviderConfig, _, _ string) (llm.Provider, error) {
		return noopCoreProvider{}, nil
	})
	const prompt = "remember the blue lighthouse"
	if err := old.Send(prompt, nil); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(5 * time.Second); old.Snapshot().TurnActive; {
		if time.Now().After(end) {
			t.Fatal("turn still running")
		}
		time.Sleep(10 * time.Millisecond)
	}
	session := old.SessionID()
	if session == "" {
		t.Fatal("session missing", old.Snapshot().LastError)
	}
	if err := m.ClosePane(m.WorkerPaneID(mem.PaneUID)); err != nil {
		t.Fatal(err)
	}
	got, err := m.ReopenGroupMember(t.Context(), g.ID, mem.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	reopened := agent(got.PaneUID)
	if !got.SessionResumed || reopened.SessionID() != session {
		t.Fatalf("wanted original session %s, got %s", session, reopened.SessionID())
	}
	found := false
	for _, item := range reopened.Snapshot().Items {
		if item.Kind == ItemUser && strings.Contains(item.Text, prompt) {
			found = true
		}
	}
	if !found || reopened.Snapshot().TurnActive {
		t.Fatal("expected restored transcript with no new turn")
	}
	// Restart the workbench before clearing. The restored controller must
	// still update the original member, including for hidden panes.
	snap := m.DumpWorkbenchSnapshot(nil)
	m.Close()
	m = NewWorkspaceManager(ManagerOptions{Root: root, Config: cfg, InboxPath: filepath.Join(root, "inbox", "test.jsonl"), SkipTermPTY: true})
	t.Cleanup(m.Close)
	if _, err := m.RestoreWorkbenchSnapshot(t.Context(), snap); err != nil {
		t.Fatal(err)
	}
	reopened = agent(got.PaneUID)
	if reopened.SessionID() != session {
		t.Fatal("snapshot did not resume original session")
	}
	if err := reopened.Clear(); err != nil {
		t.Fatal(err)
	}
	e, err := m.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}
	memory, err := e.Store().MemberMemory(mem.ID)
	if err != nil || memory.NativeSession != "" {
		t.Fatal("cleared session would be restored", memory, err)
	}
	if err := m.ClosePane(m.WorkerPaneID(got.PaneUID)); err != nil {
		t.Fatal(err)
	}
	fresh, err := m.ReopenGroupMember(t.Context(), g.ID, mem.ID, nil)
	if err != nil || fresh.SessionResumed || agent(fresh.PaneUID).SessionID() != "" {
		t.Fatal("reopened cleared session", err)
	}
}

func TestGroupReopenReplaysHistoryOnce(t *testing.T) {
	m, e, g := groupFixture(t)
	post := func(body string) group.PostResult {
		t.Helper()
		r, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: body})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	post("before membership")
	mem, err := e.Store().AddMember(group.Member{GroupID: g.ID, Alias: "writer", AgentID: config.NativeAgentID, Source: group.SourceSpawned, PaneUID: "pn_old"}, false)
	if err != nil {
		t.Fatal(err)
	}
	post("remember this decision")
	turn := post("@writer original question")
	if err := e.Store().UpdateMemberLastSeen(mem.ID, mem.PaneUID, turn.Message.GroupSeq); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := e.SettleReply(group.SettleInput{DispatchID: turn.Dispatches[0].ID, Body: "original answer"}); err != nil {
		t.Fatal(err)
	}
	if err := e.Store().SaveNativeSession(mem.ID, mem.PaneUID, "missing-session"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.DetachMemberPaneByID(g.ID, mem.ID, mem.PaneUID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Store().UpdateMember(g.ID, mem.ID, func(x *group.Member) error { x.Alias = "author"; return nil }); err != nil {
		t.Fatal(err)
	}
	got, err := m.ReopenGroupMember(t.Context(), g.ID, mem.ID, nil)
	if err != nil || got.SessionResumed {
		t.Fatal(got, err)
	}
	if ds, err := e.Store().ActiveDispatches(g.ID); err != nil || len(ds) > 0 {
		t.Fatal("unexpected automatic dispatch", ds, err)
	}
	if err := e.Store().UpdateMemberLastSeen(mem.ID, mem.PaneUID, 999); err != nil {
		t.Fatal(err)
	}
	next := post("@author continue")
	envelope := func(r group.PostResult, native bool) string {
		t.Helper()
		ms, err := e.Store().ListMembers(g.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, member := range ms {
			if member.ID == mem.ID {
				return m.groups.dispatcher.buildContextEnvelope(g, ms, member, r.Message, r.Dispatches[0], native)
			}
		}
		t.Fatal("missing member")
		return ""
	}
	for _, native := range []bool{true, false} {
		text := envelope(next, native)
		for _, want := range []string{"remember this decision", "original question", "original answer", "@author continue"} {
			if strings.Count(text, want) != 1 {
				t.Fatalf("expected %q once: %s", want, text)
			}
		}
		if strings.Contains(text, "before membership") {
			t.Fatal("inherited pre-join history")
		}
	}
	// A turn accepted by sendTurn can still fail during async initialization.
	m.mu.RLock()
	_, pane, err := m.resolveTargetLocked(got.PaneUID)
	m.mu.RUnlock()
	if err != nil || pane == nil || pane.Agent == nil {
		t.Fatal("missing reopened pane", err)
	}
	pane.Agent.SetProviderFactory(func(_ string, _ config.LLMProviderConfig, _, _ string) (llm.Provider, error) {
		return nil, errors.New("provider unavailable")
	})
	job := groupDispatchJob{g: g, trigger: next.Message, dispatch: next.Dispatches[0], ctx: t.Context()}
	m.groups.dispatcher.runJob(job)
	failed, err := e.Store().GetDispatch(job.dispatch.ID)
	if err != nil || failed.Status != group.DispatchFailed {
		t.Fatal("expected initialization failure", failed, err)
	}
	retry := post("@author try again")
	if !strings.Contains(envelope(retry, true), "original question") {
		t.Fatal("failed turn consumed recovery history")
	}
	if _, _, ok, err := e.SettleReply(group.SettleInput{DispatchID: retry.Dispatches[0].ID, Body: "received", CaptureSource: group.CaptureNativeTurn}); err != nil || !ok {
		t.Fatal("settle retry", err)
	}
	again := post("@author next")
	if strings.Contains(envelope(again, true), "original question") {
		t.Fatal("replayed history twice")
	}
}

func TestGroupHistoryClipsLongReplyAndRetainsQuestion(t *testing.T) {
	m, e, g := groupFixture(t)
	a := postWorking(t, e, g, "@alice prior question")
	if _, _, _, err := e.SettleReply(group.SettleInput{DispatchID: a.ID, Body: "prior answer " + strings.Repeat("中文<&", 3000)}); err != nil {
		t.Fatal(err)
	}
	b := postWorking(t, e, g, "@bob continue")
	msg, err := e.Store().GetMessageByRef(g.ID, b.TriggerMsgCode)
	if err != nil {
		t.Fatal(err)
	}
	members, err := e.Store().ListMembers(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	g.Policy.ContextMaxBytes = 1024
	context := m.groups.dispatcher.buildContextEnvelope(g, members, group.Member{ID: b.MemberID, PaneUID: b.PaneUID, Alias: b.MemberAlias}, msg, b, false)
	for _, want := range []string{"prior question", "prior answer", "(truncated)", "&lt;&amp;", "@bob continue"} {
		if !strings.Contains(context, want) {
			t.Fatalf("missing %s in %s", want, context)
		}
	}
	if strings.Contains(context, "�") || strings.Index(context, "Latest message addressed") > g.Policy.ContextMaxBytes+1 {
		t.Fatalf("invalid history: %s", context)
	}
}

func TestGroupHistoryFitsWithoutTruncation(t *testing.T) {
	m, e, g := groupFixture(t)
	a := postWorking(t, e, g, "@alice question")
	answer := strings.Repeat("x", 9000) + " FINAL_DECISION"
	if _, _, _, err := e.SettleReply(group.SettleInput{DispatchID: a.ID, Body: answer}); err != nil {
		t.Fatal(err)
	}
	b := postWorking(t, e, g, "@bob continue")
	msg, err := e.Store().GetMessageByRef(g.ID, b.TriggerMsgCode)
	if err != nil {
		t.Fatal(err)
	}
	members, err := e.Store().ListMembers(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	self := group.Member{ID: b.MemberID, PaneUID: b.PaneUID, Alias: b.MemberAlias}
	prompt := m.groups.dispatcher.buildContextEnvelope(g, members, self, msg, b, false)
	if !strings.Contains(prompt, answer) || !strings.Contains(prompt, "@alice question") {
		t.Fatal("history truncated despite sufficient space")
	}
}
