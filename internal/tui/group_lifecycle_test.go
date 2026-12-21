package tui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/group"
)

func newTestGroupAppWithConfig(t *testing.T, cfg config.Config) (*App, *core.WorkspaceManager) {
	t.Helper()
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "README.md"), []byte("# test\n"), 0o644)
	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        dir,
		Config:      cfg,
		InboxPath:   filepath.Join(dir, "inbox", "tui.jsonl"),
		SkipTermPTY: true,
	})
	t.Cleanup(mgr.Close)
	app := New(AppOptions{
		Manager: mgr,
		Config:  cfg,
	})
	return app, mgr
}

func TestGroupEditMemberFormSpawnedAndAttached(t *testing.T) {
	cfg := config.Default()
	cfg.NativeAgent.Providers = map[string]config.LLMProviderConfig{
		"anthropic": {
			Kind:    "anthropic",
			BaseURL: "https://example.com",
			Models: []config.ModelConfig{
				{ID: "claude-sonnet-4-5"},
				{ID: "claude-opus-4-5"},
			},
		},
	}
	cfg.NativeAgent.DefaultProvider = "anthropic"
	cfg.NativeAgent.DefaultModel = "claude-sonnet-4-5"
	cfg.AgentSecrets = map[string]string{"anthropic": "test-key"}
	app, mgr := newTestGroupAppWithConfig(t, cfg)

	g, err := mgr.EnsureDefaultGroup()
	if err != nil {
		t.Fatal(err)
	}
	mem, err := mgr.AddGroupMember(context.Background(), group.AddMemberRequest{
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

	app.editGroupMember(mem)
	fm := app.formModal
	if fm == nil {
		t.Fatal("expected editGroupMember to open FormModal")
	}
	keys := map[string]FormField{}
	for _, f := range fm.Fields {
		keys[f.Key] = f
	}
	for _, want := range []string{"alias", "role", "model", "effort", "worktree", "apply"} {
		if _, ok := keys[want]; !ok {
			t.Fatalf("expected field %q on spawned online edit form, got %+v", want, fm.Fields)
		}
	}

	err = fm.OnSubmit(map[string]string{
		"alias":    "lead",
		"role":     "Chair",
		"model":    "anthropic/claude-opus-4-5",
		"effort":   "high",
		"worktree": "New Git worktree",
		"apply":    "Save (next Reopen)",
	}, nil)
	if err != nil {
		t.Fatalf("OnSubmit save-only: %v", err)
	}
	eng, _ := mgr.GroupEngine()
	got, err := eng.Store().ListMembers(g.ID)
	if err != nil || len(got) != 1 {
		t.Fatalf("ListMembers: %+v err=%v", got, err)
	}
	if got[0].ID != mem.ID || got[0].Alias != "lead" || got[0].ModelOverride != "claude-opus-4-5" || got[0].ReasoningEffort != "high" || got[0].WorktreeMode != group.WorktreeIsolated {
		t.Fatalf("unexpected updated member: %+v", got[0])
	}

	// Attached member form should hide launch settings.
	ws := mgr.ActiveWorkspace()
	att, err := mgr.AddGroupMember(context.Background(), group.AddMemberRequest{
		Group:  g.ID,
		Pane:   ws.ActivePane().UID,
		Alias:  "att",
		Source: group.SourceAttached,
	})
	if err != nil {
		t.Fatal(err)
	}
	app.editGroupMember(att)
	for _, f := range app.formModal.Fields {
		if f.Key == "model" || f.Key == "effort" || f.Key == "worktree" || f.Key == "apply" {
			t.Fatalf("attached member edit form must not expose %q", f.Key)
		}
	}
}

func TestGroupArchiveSidebarSwitcherAndSlashAutocomplete(t *testing.T) {
	app, mgr := newTestGroupApp(t)
	g1, err := mgr.EnsureDefaultGroup()
	if err != nil {
		t.Fatal(err)
	}
	app.openGroupPaneWithID(g1.ID)
	ws := mgr.ActiveWorkspace()
	p := ws.ActivePane()
	v := app.groupView(p.ID)

	// Slash command autocomplete includes /presets and /archive.
	v.input = []rune("/pre")
	v.cursor = len(v.input)
	app.updateGroupAutocomplete(ws, p, v)
	if len(v.acItems) == 0 || !strings.HasPrefix(v.acItems[0].insert, "/presets") {
		t.Fatalf("expected /presets autocomplete, got %+v", v.acItems)
	}
	v.input = []rune("/arc")
	v.cursor = len(v.input)
	app.updateGroupAutocomplete(ws, p, v)
	if len(v.acItems) == 0 || !strings.HasPrefix(v.acItems[0].insert, "/archive") {
		t.Fatalf("expected /archive autocomplete, got %+v", v.acItems)
	}

	// Archive hides from default sidebar and switcher, shows when toggled.
	if _, err := mgr.ArchiveGroup(g1.ID); err != nil {
		t.Fatal(err)
	}
	app.groupList = sidebarGroupList{}
	if entries := app.groupSidebarEntries(); len(entries) != 0 {
		t.Fatalf("expected archived group hidden from sidebar, got %+v", entries)
	}
	app.toggleShowArchivedGroups()
	entries := app.groupSidebarEntries()
	if len(entries) != 1 || !entries[0].groupArchived {
		t.Fatalf("expected archived group visible when toggled, got %+v", entries)
	}

	app.openGroupSwitcherModal(p.ID)
	if app.modal == nil {
		t.Fatal("expected switcher modal")
	}
	foundArchived := false
	for _, it := range app.modal.Items {
		if it.Label == "#"+g1.Name && it.Badge == "archived" {
			foundArchived = true
		}
	}
	if !foundArchived {
		t.Fatalf("expected archived group in switcher modal, got %+v", app.modal.Items)
	}

	// Create modal offers presets.
	app.openGroupCreateModal(p.ID)
	if app.formModal == nil {
		t.Fatal("expected create group FormModal")
	}
	hasPreset := false
	for _, f := range app.formModal.Fields {
		if f.Key == "preset" && len(f.Options) >= 3 {
			hasPreset = true
		}
	}
	if !hasPreset {
		t.Fatalf("expected preset selector in create group modal, got %+v", app.formModal.Fields)
	}
}
