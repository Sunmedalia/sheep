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

func TestGroupPresetsCreateAndPartialSkip(t *testing.T) {
	root := t.TempDir()
	cfg := testNativeConfig("anthropic", "claude-sonnet-4-5")
	cfg.AgentSecrets = map[string]string{"anthropic": "test-key"}
	mode := "independent"
	hops := 2
	cfg.GroupPresets = map[string]config.GroupPreset{
		"mixed": {
			Description: "One valid native + one missing CLI",
			Topic:       "Preset topic",
			Policy: &config.GroupPresetPolicy{
				DispatchMode: &mode,
				MaxAgentHops: &hops,
			},
			Members: []config.GroupPresetMember{
				{Agent: config.NativeAgentID, Alias: "lead", Role: "Chair", Provider: "anthropic", Model: "claude-sonnet-4-5", Effort: "high"},
				{Agent: "definitely-nonexistent-cli-xyz", Alias: "missing", Role: "Missing"},
			},
		},
	}
	m := NewWorkspaceManager(ManagerOptions{
		Root:        root,
		Config:      cfg,
		InboxPath:   filepath.Join(root, "inbox", "test.jsonl"),
		SkipTermPTY: true,
	})
	t.Cleanup(m.Close)

	presets := m.ListGroupPresets()
	foundMixed := false
	for _, p := range presets {
		if p.ID == "mixed" {
			foundMixed = true
		}
	}
	if !foundMixed {
		t.Fatalf("expected mixed preset in ListGroupPresets, got %+v", presets)
	}

	res, err := m.CreateGroupFromPreset(t.Context(), "preset-room", "", "mixed", 0, nil, nil)
	if err != nil {
		t.Fatalf("CreateGroupFromPreset: %v", err)
	}
	if res.Group.Topic != "Preset topic" || res.Group.Policy.DispatchMode != group.DispatchModeIndependent || res.Group.Policy.MaxAgentHops != 2 {
		t.Fatalf("unexpected group from preset: %+v", res.Group)
	}
	if len(res.Added) != 1 || res.Added[0].Alias != "lead" || res.Added[0].ModelOverride != "claude-sonnet-4-5" || res.Added[0].ReasoningEffort != "high" {
		t.Fatalf("unexpected added members: %+v", res.Added)
	}
	if len(res.Skipped) != 1 || res.Skipped[0].Alias != "missing" || res.Skipped[0].Error == "" {
		t.Fatalf("unexpected skipped members: %+v", res.Skipped)
	}
}

func TestUpdateGroupMemberHotEditAndRestart(t *testing.T) {
	root := t.TempDir()
	cfg := testNativeConfig("anthropic", "claude-sonnet-4-5")
	cfg.NativeAgent.Providers["anthropic"] = config.LLMProviderConfig{
		Kind:    "anthropic",
		BaseURL: "https://example.com",
		Models: []config.ModelConfig{
			{ID: "claude-sonnet-4-5"},
			{ID: "claude-opus-4-5"},
		},
	}
	cfg.AgentSecrets = map[string]string{"anthropic": "test-key"}
	m := NewWorkspaceManager(ManagerOptions{
		Root:        root,
		Config:      cfg,
		InboxPath:   filepath.Join(root, "inbox", "test.jsonl"),
		SkipTermPTY: true,
	})
	t.Cleanup(m.Close)

	g, err := m.EnsureDefaultGroup()
	if err != nil {
		t.Fatal(err)
	}
	mem, err := m.AddGroupMember(t.Context(), group.AddMemberRequest{
		Group:            g.ID,
		Alias:            "dodo",
		AgentID:          config.NativeAgentID,
		ProviderOverride: "anthropic",
		ModelOverride:    "claude-sonnet-4-5",
		ReasoningEffort:  "low",
	})
	if err != nil {
		t.Fatal(err)
	}
	eng, err := m.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}
	if err := eng.Store().SaveNativeSession(mem.ID, mem.PaneUID, "sess_preserve"); err != nil {
		t.Fatal(err)
	}

	// Reject invalid effort.
	badEffort := "warp-speed"
	if _, err := m.UpdateGroupMember(t.Context(), group.UpdateMemberRequest{
		Group:           g.ID,
		Member:          mem.ID,
		ReasoningEffort: &badEffort,
	}); err == nil {
		t.Fatal("expected invalid effort error")
	}

	// Reject unavailable model.
	badModel := "anthropic/does-not-exist"
	if _, err := m.UpdateGroupMember(t.Context(), group.UpdateMemberRequest{
		Group:         g.ID,
		Member:        mem.ID,
		ModelOverride: &badModel,
	}); err == nil {
		t.Fatal("expected unavailable model error")
	}

	// Save-only edit while online keeps original pane UID and updates stored config.
	newModel := "claude-opus-4-5"
	newProv := "anthropic"
	newEffort := "high"
	newRole := "Lead Reviewer"
	saved, err := m.UpdateGroupMember(t.Context(), group.UpdateMemberRequest{
		Group:            g.ID,
		Member:           mem.ID,
		NewAlias:         "lead",
		Role:             &newRole,
		ProviderOverride: &newProv,
		ModelOverride:    &newModel,
		ReasoningEffort:  &newEffort,
		Restart:          false,
	})
	if err != nil {
		t.Fatalf("save-only UpdateGroupMember: %v", err)
	}
	if saved.ID != mem.ID || saved.PaneUID != mem.PaneUID || saved.ModelOverride != "claude-opus-4-5" || saved.ReasoningEffort != "high" {
		t.Fatalf("unexpected saved member: %+v", saved)
	}
	memory, err := eng.Store().MemberMemory(mem.ID)
	if err != nil || memory.NativeSession != "sess_preserve" {
		t.Fatalf("memory lost after save-only edit: %+v err=%v", memory, err)
	}

	// Restart edit replaces the pane with the new model & effort while preserving member ID & memory.
	restarted, err := m.UpdateGroupMember(t.Context(), group.UpdateMemberRequest{
		Group:   g.ID,
		Member:  saved.ID,
		Restart: true,
	})
	if err != nil {
		t.Fatalf("restart UpdateGroupMember: %v", err)
	}
	if restarted.ID != mem.ID || restarted.PaneUID == mem.PaneUID {
		t.Fatalf("expected same member ID and new pane UID, before=%s/%s after=%s/%s", mem.ID, mem.PaneUID, restarted.ID, restarted.PaneUID)
	}
	if restarted.EffectiveModel != "claude-opus-4-5" || restarted.EffectiveEffort != "high" {
		t.Fatalf("restarted pane missing updated config: %+v", restarted)
	}
	memory, err = eng.Store().MemberMemory(mem.ID)
	if err != nil || memory.NativeSession != "sess_preserve" {
		t.Fatalf("memory lost after restart: %+v err=%v", memory, err)
	}

	// Attached member refuses launch overrides.
	ws := m.ActiveWorkspace()
	att, err := m.AddGroupMember(t.Context(), group.AddMemberRequest{
		Group:  g.ID,
		Pane:   ws.ActivePane().UID,
		Alias:  "attached",
		Source: group.SourceAttached,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.UpdateGroupMember(t.Context(), group.UpdateMemberRequest{
		Group:           g.ID,
		Member:          att.ID,
		ReasoningEffort: &newEffort,
	}); err == nil || !strings.Contains(err.Error(), "attached") {
		t.Fatalf("expected attached rejection, got %v", err)
	}
}

func TestArchiveGroupCancelsDispatchesAndUnarchives(t *testing.T) {
	m, eng, g := groupFixture(t)
	postRes, err := eng.PostMessage(group.PostInput{
		GroupRef:   g.ID,
		SenderType: group.SenderHuman,
		Body:       "@bob hello",
	})
	if err != nil || len(postRes.Dispatches) != 1 {
		t.Fatalf("expected 1 dispatch: %+v err=%v", postRes, err)
	}

	archived, err := m.ArchiveGroup(g.ID)
	if err != nil {
		t.Fatalf("ArchiveGroup: %v", err)
	}
	if !archived.Archived {
		t.Fatal("expected archived=true")
	}
	d, err := eng.Store().GetDispatch(postRes.Dispatches[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if d.Status != group.DispatchCancelled {
		t.Fatalf("expected dispatch cancelled on archive, got %s", d.Status)
	}
	active, _ := m.ListGroups()
	if len(active) != 0 {
		t.Fatalf("expected 0 active groups, got %+v", active)
	}
	all, _ := m.ListGroupsWithOptions(true)
	if len(all) != 1 || !all[0].Archived {
		t.Fatalf("expected 1 archived group, got %+v", all)
	}

	unarchived, err := m.UnarchiveGroup(g.ID)
	if err != nil || unarchived.Archived {
		t.Fatalf("UnarchiveGroup failed: %+v err=%v", unarchived, err)
	}
	active, _ = m.ListGroups()
	if len(active) != 1 || active[0].ID != g.ID {
		t.Fatalf("expected group restored to active list, got %+v", active)
	}
}

func TestUpdateGroupMemberRestartPreservesReasoningEffortOnSessionResume(t *testing.T) {
	home := t.TempDir()
	for _, key := range []string{"HOME", "XDG_CONFIG_HOME", "APPDATA"} {
		t.Setenv(key, home)
	}
	root := t.TempDir()
	cfg := testNativeConfig("anthropic", "claude-sonnet-4-5")
	cfg.AgentSecrets = map[string]string{"anthropic": "test-key"}
	cfg.NativeAgent.ReasoningEffort = "low"
	m := NewWorkspaceManager(ManagerOptions{Root: root, Config: cfg, InboxPath: filepath.Join(root, "inbox", "test.jsonl"), SkipTermPTY: true})
	t.Cleanup(m.Close)

	g, err := m.EnsureDefaultGroup()
	if err != nil {
		t.Fatal(err)
	}
	mem, err := m.AddGroupMember(t.Context(), group.AddMemberRequest{
		Group:   g.ID,
		Alias:   "alice",
		AgentID: config.NativeAgentID,
	})
	if err != nil {
		t.Fatal(err)
	}
	agentFor := func(uid string) *AgentController {
		t.Helper()
		m.mu.RLock()
		defer m.mu.RUnlock()
		_, p, err := m.resolveTargetLocked(uid)
		if err != nil || p == nil || p.Agent == nil {
			t.Fatal("missing agent", err)
		}
		return p.Agent
	}
	old := agentFor(mem.PaneUID)
	old.SetProviderFactory(func(_ string, _ config.LLMProviderConfig, _, _ string) (llm.Provider, error) {
		return noopCoreProvider{}, nil
	})
	if err := old.Send("remember this session", nil); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(5 * time.Second); old.Snapshot().TurnActive; {
		if time.Now().After(end) {
			t.Fatal("turn still running")
		}
		time.Sleep(10 * time.Millisecond)
	}
	origSess := old.SessionID()
	if origSess == "" {
		t.Fatalf("missing session id: %s", old.Snapshot().LastError)
	}

	newEffort := "high"
	restarted, err := m.UpdateGroupMember(t.Context(), group.UpdateMemberRequest{
		Group:           g.ID,
		Member:          mem.ID,
		ReasoningEffort: &newEffort,
		Restart:         true,
	})
	if err != nil {
		t.Fatalf("UpdateGroupMember restart: %v", err)
	}
	if !restarted.SessionResumed {
		t.Fatalf("expected original session %s to be resumed", origSess)
	}
	if got := restarted.EffectiveEffort; got != "high" {
		t.Fatalf("expected restarted EffectiveEffort=high after session resume, got %q", got)
	}
	if got := agentFor(restarted.PaneUID).summary().ReasoningEffort; got != "high" {
		t.Fatalf("expected controller ReasoningEffort=high after session resume, got %q", got)
	}

	// ReopenGroupMember must also reapply the member's saved effort on session resume.
	if err := m.ClosePane(m.WorkerPaneID(restarted.PaneUID)); err != nil {
		t.Fatal(err)
	}
	reopened, err := m.ReopenGroupMember(t.Context(), g.ID, mem.ID, nil)
	if err != nil {
		t.Fatalf("ReopenGroupMember: %v", err)
	}
	if !reopened.SessionResumed {
		t.Fatalf("expected session %s resumed on reopen", origSess)
	}
	if got := reopened.EffectiveEffort; got != "high" {
		t.Fatalf("expected reopened EffectiveEffort=high after session resume, got %q", got)
	}
	if got := agentFor(reopened.PaneUID).summary().ReasoningEffort; got != "high" {
		t.Fatalf("expected reopened controller ReasoningEffort=high after session resume, got %q", got)
	}
}

func TestArchivedGroupRejectsMutationsAndEnsureDefaultSkipsArchived(t *testing.T) {
	m, eng, g := groupFixture(t)
	if _, err := m.ArchiveGroup(g.ID); err != nil {
		t.Fatalf("ArchiveGroup: %v", err)
	}
	if _, err := eng.PostMessage(group.PostInput{GroupRef: g.ID, SenderType: group.SenderHuman, Body: "nope"}); !errors.Is(err, group.ErrGroupArchived) {
		t.Fatalf("expected ErrGroupArchived on PostMessage, got %v", err)
	}
	if _, err := eng.Store().UpdateGroupTopic(g.ID, "nope"); !errors.Is(err, group.ErrGroupArchived) {
		t.Fatalf("expected ErrGroupArchived on UpdateGroupTopic, got %v", err)
	}
	if _, err := m.UpdateGroupMember(t.Context(), group.UpdateMemberRequest{Group: g.ID, Member: "alice", NewAlias: "al"}); !errors.Is(err, group.ErrGroupArchived) {
		t.Fatalf("expected ErrGroupArchived on UpdateGroupMember, got %v", err)
	}

	// Archiving #general must not cause EnsureDefaultGroup to return an archived group.
	gen, err := eng.Store().EnsureDefaultGroup(1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.ArchiveGroup(gen.ID); err != nil {
		t.Fatal(err)
	}
	next, err := eng.Store().EnsureDefaultGroup(1)
	if err != nil {
		t.Fatal(err)
	}
	if next.Archived || next.ID == gen.ID {
		t.Fatalf("expected active replacement default group, got %+v", next)
	}
}

func TestUpdateGroupMemberRejectsMalformedModelSlash(t *testing.T) {
	root := t.TempDir()
	cfg := testNativeConfig("anthropic", "claude-sonnet-4-5")
	cfg.AgentSecrets = map[string]string{"anthropic": "test-key"}
	m := NewWorkspaceManager(ManagerOptions{
		Root:        root,
		Config:      cfg,
		InboxPath:   filepath.Join(root, "inbox", "test.jsonl"),
		SkipTermPTY: true,
	})
	t.Cleanup(m.Close)
	eng, err := m.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}
	g, err := eng.Store().CreateGroup("edit-slash", "", 1, group.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	mem, err := m.AddGroupMember(t.Context(), group.AddMemberRequest{
		Group:            g.ID,
		AgentID:          config.NativeAgentID,
		Alias:            "dodo",
		Source:           group.SourceSpawned,
		ProviderOverride: "anthropic",
		ModelOverride:    "claude-sonnet-4-5",
	})
	if err != nil {
		t.Fatal(err)
	}
	bad := "anthropic/"
	if _, err := m.UpdateGroupMember(t.Context(), group.UpdateMemberRequest{
		Group:         g.ID,
		Member:        mem.ID,
		ModelOverride: &bad,
	}); err == nil {
		t.Fatal("expected trailing-slash model override to fail")
	}
}

func TestStoreUpdateMemberPersistsSourceAndArchivedRejectsMembers(t *testing.T) {
	m, eng, g := groupFixture(t)
	if _, err := eng.Store().UpdateMember(g.ID, "alice", func(mem *group.Member) error {
		mem.Source = group.SourceAttached
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Promote back to spawned and re-read from SQLite.
	if _, err := eng.Store().UpdateMember(g.ID, "alice", func(mem *group.Member) error {
		mem.Source = group.SourceSpawned
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	members, err := eng.Store().ListMembers(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, mem := range members {
		if mem.Alias == "alice" && mem.Source != group.SourceSpawned {
			t.Fatalf("expected source=spawned persisted in SQLite, got %q", mem.Source)
		}
	}
	if _, err := m.ArchiveGroup(g.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Store().AddMember(group.Member{GroupID: g.ID, Alias: "dave", AgentID: "codex"}, false); !errors.Is(err, group.ErrGroupArchived) {
		t.Fatalf("expected ErrGroupArchived from Store.AddMember, got %v", err)
	}
	if _, err := eng.Store().UpdateMember(g.ID, "alice", func(mem *group.Member) error {
		mem.Role = "x"
		return nil
	}); !errors.Is(err, group.ErrGroupArchived) {
		t.Fatalf("expected ErrGroupArchived from Store.UpdateMember, got %v", err)
	}
}
