package core

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dodo/internal/config"
	"dodo/internal/daemon"
	"dodo/internal/group"
	"dodo/internal/inbox"
)

func newTestGroupManager(t *testing.T, dir string) *WorkspaceManager {
	t.Helper()
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        dir,
		Config:      config.Default(),
		InboxPath:   filepath.Join(dir, "inbox.jsonl"),
		SkipTermPTY: true,
	})
	t.Cleanup(mgr.Close)
	return mgr
}

func TestExtractPTYReplyDelta(t *testing.T) {
	before := strings.Join([]string{
		"╭──────────────╮",
		"│ Welcome CLI  │",
		"╰──────────────╯",
		">",
	}, "\n")
	trigger := "[Group #general | @human -> @aider | gmsg_123 | dispatch gdsp_456] explain main.go"
	after := strings.Join([]string{
		"╭──────────────╮",
		"│ Welcome CLI  │",
		"╰──────────────╯",
		">",
		trigger,
		"\x1b[32mHere is the summary:\x1b[0m",
		"- main.go starts the CLI",
		"──────────────────────────",
		">",
	}, "\n")
	got := ExtractPTYReplyDelta(before, after, trigger)
	want := "Here is the summary:\n- main.go starts the CLI"
	if got != want {
		t.Fatalf("ExtractPTYReplyDelta mismatch:\ngot:  %q\nwant: %q", got, want)
	}
}

func TestGroupAttachDoesNotClosePaneOnRemove(t *testing.T) {
	dir := t.TempDir()
	mgr := newTestGroupManager(t, dir)

	ws := mgr.ActiveWorkspace()
	agentPane := ws.ActivePane()
	if agentPane == nil || agentPane.Kind != PaneAgent {
		t.Fatalf("expected initial PaneAgent, got %+v", agentPane)
	}

	g, err := mgr.EnsureDefaultGroup()
	if err != nil {
		t.Fatalf("EnsureDefaultGroup: %v", err)
	}

	cands, err := mgr.ListGroupCandidates(g.ID)
	if err != nil {
		t.Fatalf("ListGroupCandidates: %v", err)
	}
	foundRunning := false
	for _, c := range cands {
		if c.Kind == "running_pane" && c.PaneUID == agentPane.UID {
			foundRunning = true
			break
		}
	}
	if !foundRunning {
		t.Fatalf("expected running PaneAgent %s in candidates: %+v", agentPane.UID, cands)
	}

	mem, err := mgr.AddGroupMember(context.Background(), group.AddMemberRequest{
		Group:  g.ID,
		Pane:   agentPane.UID,
		Alias:  "dodo",
		Source: group.SourceAttached,
	})
	if err != nil {
		t.Fatalf("AddGroupMember attach: %v", err)
	}
	if mem.Source != group.SourceAttached || mem.PaneUID != agentPane.UID {
		t.Fatalf("unexpected attached member: %+v", mem)
	}

	if _, err := mgr.RemoveGroupMember(g.ID, "dodo", true); err != nil {
		t.Fatalf("RemoveGroupMember: %v", err)
	}
	// Attached pane MUST remain alive even when closePane=true.
	mgr.mu.RLock()
	stillAlive := ws.Panes[agentPane.ID] != nil
	mgr.mu.RUnlock()
	if !stillAlive {
		t.Fatal("attached pane was closed on RemoveGroupMember")
	}
}

func TestGroupHookContextMergeAndStopDedup(t *testing.T) {
	dir := t.TempDir()
	mgr := newTestGroupManager(t, dir)

	ws := mgr.ActiveWorkspace()
	termPane := mgr.FocusKind(PaneTerminal)
	if termPane == nil {
		t.Fatal("failed to create terminal pane")
	}
	termPane.SetExternalAgent(&ExternalAgentStatus{
		Agent:     "claude",
		State:     "idle",
		UpdatedAt: time.Now(),
	})

	// Seed an unread direct inbox message for claude.
	mgr.PostInbox(inbox.Message{
		WorkspaceID: ws.ID,
		From:        "human",
		To:          "claude",
		Kind:        "message",
		Title:       "Inbox note",
		Body:        "Check CI too",
	})

	eng, disp, err := mgr.groupEngine()
	if err != nil {
		t.Fatalf("groupEngine: %v", err)
	}
	g, err := eng.Store().CreateGroup("dev", "", ws.ID, group.DefaultPolicy())
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	_, err = eng.Store().AddMember(group.Member{
		GroupID: g.ID,
		Alias:   "claude",
		AgentID: "claude",
		Source:  group.SourceAttached,
		PaneUID: termPane.UID,
	}, false)
	if err != nil {
		t.Fatalf("AddMember: %v", err)
	}

	disp.setPendingGroupContext(termPane.UID, "gdsp_test", "<group_context group=\"#dev\">hello</group_context>")
	accept := true
	resp, err := mgr.muxHook(context.Background(), daemon.MuxHookRequest{
		Target:        termPane.UID,
		Agent:         "claude",
		Event:         "UserPromptSubmit",
		Message:       "[Group #dev | dispatch gdsp_test] hello",
		CWD:           dir,
		AcceptContext: &accept,
	})
	if err != nil {
		t.Fatalf("muxHook UserPromptSubmit: %v", err)
	}
	if !strings.Contains(resp.AdditionalContext, "<group_context") || !strings.Contains(resp.AdditionalContext, "Check CI too") {
		t.Fatalf("expected merged group + inbox context, got %q", resp.AdditionalContext)
	}

	// Verify Tier 1 vs Tier 2 dedup: post human message creating dispatch, settle via Tier 1, then emit Stop hook.
	res, err := group.NewEngine(eng.Store(), nil).PostMessage(group.PostInput{
		GroupRef:   g.ID,
		SenderType: group.SenderHuman,
		Body:       "@claude answer",
	})
	if err != nil || len(res.Dispatches) != 1 {
		t.Fatalf("PostMessage: %+v err=%v", res, err)
	}
	dispID := res.Dispatches[0].ID

	if _, _, ok, err := eng.SettleReply(group.SettleInput{
		DispatchID:    dispID,
		Body:          "tier-1 explicit reply",
		CaptureSource: group.CaptureCLIReply,
	}); err != nil || !ok {
		t.Fatalf("Tier 1 settle failed: ok=%v err=%v", ok, err)
	}

	// Fire Hook Stop with a different body; should NOT double post.
	mgr.notifyGroupHookStop(termPane.UID, "tier-2 stop reply", nil)
	time.Sleep(groupHookGraceWindow + 100*time.Millisecond)

	msgs, _ := eng.Store().ListMessages(g.ID, 0, 20)
	if len(msgs) != 2 {
		t.Fatalf("expected 2 messages (no double post), got %d: %+v", len(msgs), msgs)
	}
	if msgs[1].Body != "tier-1 explicit reply" {
		t.Fatalf("expected Tier 1 body to win, got %q", msgs[1].Body)
	}
}

func TestGroupSessionSnapshotRoundTrip(t *testing.T) {
	dir := t.TempDir()
	mgr := newTestGroupManager(t, dir)
	ws := mgr.ActiveWorkspace()
	p, _, _, _ := mgr.FocusOrOpenTabWithKindIn(ws.ID, ws.WorkspaceTab.ID, PaneGroup, true)
	if p == nil || p.Kind != PaneGroup {
		t.Fatalf("expected PaneGroup, got %+v", p)
	}
	p.GroupID = "grp_abc123def456"
	snap := mgr.DumpWorkbenchSnapshot(nil)

	raw, _ := json.Marshal(snap)
	if !strings.Contains(string(raw), "grp_abc123def456") {
		t.Fatalf("expected GroupID in snapshot JSON: %s", string(raw))
	}

	mgr2 := newTestGroupManager(t, dir)
	if _, err := mgr2.RestoreWorkbenchSnapshot(context.Background(), snap); err != nil {
		t.Fatalf("RestoreWorkbenchSnapshot: %v", err)
	}
	found := false
	for _, w := range mgr2.workspaces {
		for _, pn := range w.Panes {
			if pn.Kind == PaneGroup && pn.GroupID == "grp_abc123def456" {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("restored snapshot did not preserve PaneGroup.GroupID")
	}
}

func TestGroupRPCSenderIdentityEnforcement(t *testing.T) {
	dir := t.TempDir()
	mgr := newTestGroupManager(t, dir)
	ws := mgr.ActiveWorkspace()
	agentPane := ws.ActivePane()

	g, err := mgr.EnsureDefaultGroup()
	if err != nil {
		t.Fatalf("EnsureDefaultGroup: %v", err)
	}
	if _, err := mgr.AddGroupMember(context.Background(), group.AddMemberRequest{
		Group:  g.ID,
		Pane:   agentPane.UID,
		Alias:  "dodo",
		Source: group.SourceAttached,
	}); err != nil {
		t.Fatalf("AddGroupMember: %v", err)
	}

	// Same pane calling group.send is attributed to member @dodo (agent), not human.
	payload, _ := json.Marshal(group.Request{
		Op:            "group.send",
		Group:         g.ID,
		CallerPaneUID: agentPane.UID,
		Body:          "hello from pane",
	})
	rawResp, err := mgr.HandleControlRPC(context.Background(), daemon.ActionMuxGroup, payload)
	if err != nil {
		t.Fatalf("HandleControlRPC group.send: %v", err)
	}
	var resp group.Response
	if err := json.Unmarshal(rawResp, &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp.Message == nil || resp.Message.SenderType != group.SenderAgent || resp.Message.SenderAlias != "dodo" {
		t.Fatalf("expected sender agent @dodo, got %+v", resp.Message)
	}

	// Keep config import referenced if needed.
	_ = config.NativeAgentID
}
