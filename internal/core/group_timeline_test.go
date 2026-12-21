package core

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"dodo/internal/config"
	"dodo/internal/group"
)

func TestGroupRPCSearchAndHistoryBefore(t *testing.T) {
	t.Setenv("DODO_PANE_UID", "")
	t.Setenv("DODO_PANE_REF", "")
	root := t.TempDir()
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        root,
		Config:      config.Default(),
		InboxPath:   filepath.Join(root, "inbox.jsonl"),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	eng, err := mgr.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}
	g, err := eng.Store().CreateGroup("rpc-timeline", "", 1, group.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 5; i++ {
		body := fmt.Sprintf("entry %d", i)
		if i == 2 {
			body = "special 50%_literal token"
		}
		if _, err := eng.PostMessage(group.PostInput{GroupRef: g.ID, SenderType: group.SenderHuman, Body: body}); err != nil {
			t.Fatal(err)
		}
	}

	// group.history with default sinceSeq=0 returns hasMore=true when limited.
	hResp, err := mgr.muxGroup(context.Background(), group.Request{
		Op:    "group.history",
		Group: g.ID,
		Limit: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !hResp.HasMore || len(hResp.Messages) != 2 || hResp.Messages[0].GroupSeq != 4 || hResp.Messages[1].GroupSeq != 5 {
		t.Fatalf("unexpected history page1: hasMore=%v msgs=%+v", hResp.HasMore, hResp.Messages)
	}

	// group.history with beforeSeq returns older page.
	hResp2, err := mgr.muxGroup(context.Background(), group.Request{
		Op:        "group.history",
		Group:     g.ID,
		BeforeSeq: hResp.Messages[0].GroupSeq,
		Limit:     3,
	})
	if err != nil {
		t.Fatal(err)
	}
	if hResp2.HasMore || len(hResp2.Messages) != 3 || hResp2.Messages[0].GroupSeq != 1 || hResp2.Messages[2].GroupSeq != 3 {
		t.Fatalf("unexpected history page2: hasMore=%v msgs=%+v", hResp2.HasMore, hResp2.Messages)
	}

	// group.search matches escaped literal.
	sResp, err := mgr.muxGroup(context.Background(), group.Request{
		Op:    "group.search",
		Group: g.ID,
		Query: "50%_",
		Limit: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(sResp.Messages) != 1 || sResp.Messages[0].GroupSeq != 2 {
		t.Fatalf("unexpected search response: %+v", sResp.Messages)
	}
}

func TestEnrichMembersNativeLiveToolAndTokens(t *testing.T) {
	root := t.TempDir()
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        root,
		Config:      config.Default(),
		InboxPath:   filepath.Join(root, "inbox.jsonl"),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	ws := mgr.ActiveWorkspace()
	ap := ws.ActivePane()
	if ap == nil || ap.Kind != PaneAgent || ap.Agent == nil {
		t.Fatalf("expected active native agent pane, got %+v", ap)
	}
	ap.Agent.mu.Lock()
	ap.Agent.turnActive = true
	ap.Agent.inputTokens = 1200
	ap.Agent.outputTokens = 350
	ap.Agent.items = []TranscriptItem{
		{Kind: ItemUser, Text: "inspect repo"},
		{Kind: ItemToolCall, ToolName: "read_file", ToolStatus: "done", Finished: true},
		{Kind: ItemToolCall, ToolName: "edit_file", ToolStatus: "running", Finished: false},
	}
	ap.Agent.mu.Unlock()

	eng, err := mgr.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}
	g, err := eng.Store().CreateGroup("telemetry", "", ws.ID, group.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	mem, err := eng.Store().AddMember(group.Member{
		GroupID: g.ID,
		Alias:   "dodo",
		AgentID: config.NativeAgentID,
		Source:  group.SourceAttached,
		PaneUID: ap.UID,
	}, false)
	if err != nil {
		t.Fatal(err)
	}

	got := mgr.enrichMembers(g.ID, []group.Member{mem})
	if len(got) != 1 {
		t.Fatalf("expected 1 member, got %d", len(got))
	}
	if got[0].Status != "working" || got[0].Tool != "edit_file" {
		t.Fatalf("expected working edit_file, got status=%q tool=%q", got[0].Status, got[0].Tool)
	}
	if got[0].InputTokens != 1200 || got[0].OutputTokens != 350 {
		t.Fatalf("expected tokens 1200/350, got %d/%d", got[0].InputTokens, got[0].OutputTokens)
	}

	// Thinking fallback when no tool call is running.
	ap.Agent.mu.Lock()
	ap.Agent.items = []TranscriptItem{
		{Kind: ItemUser, Text: "think"},
		{Kind: ItemThinking, Finished: false},
	}
	ap.Agent.mu.Unlock()
	got = mgr.enrichMembers(g.ID, []group.Member{mem})
	if got[0].Tool != "Thinking" {
		t.Fatalf("expected Thinking tool summary, got %q", got[0].Tool)
	}

	// Idle agent clears ActiveTool.
	ap.Agent.mu.Lock()
	ap.Agent.turnActive = false
	ap.Agent.items = nil
	ap.Agent.mu.Unlock()
	got = mgr.enrichMembers(g.ID, []group.Member{mem})
	if got[0].Tool != "" || got[0].Status != "idle" {
		t.Fatalf("expected idle empty tool, got status=%q tool=%q", got[0].Status, got[0].Tool)
	}
}
