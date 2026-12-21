package group

import (
	"path/filepath"
	"testing"
)

func TestGroupArchiveAndListOptions(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "groups.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	g1, err := store.CreateGroup("alpha", "First", 1, DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	g2, err := store.CreateGroup("beta", "Second", 1, DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}

	arch, err := store.SetGroupArchived(g1.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if !arch.Archived {
		t.Fatal("expected archived=true")
	}

	active, err := store.ListGroups()
	if err != nil {
		t.Fatal(err)
	}
	if len(active) != 1 || active[0].ID != g2.ID {
		t.Fatalf("expected only beta in active list, got %+v", active)
	}

	all, err := store.ListGroupsWithOptions(true)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 {
		t.Fatalf("expected 2 groups with includeArchived=true, got %d", len(all))
	}
	// Active groups sorted before archived groups.
	if all[0].ID != g2.ID || all[1].ID != g1.ID || !all[1].Archived {
		t.Fatalf("unexpected ordering/flags: %+v", all)
	}

	restored, err := store.SetGroupArchived(g1.Name, false)
	if err != nil {
		t.Fatal(err)
	}
	if restored.Archived {
		t.Fatal("expected archived=false after unarchive")
	}
	active, err = store.ListGroups()
	if err != nil || len(active) != 2 {
		t.Fatalf("expected 2 active groups after unarchive, got %+v err=%v", active, err)
	}
}

func TestUpdateMemberFullConfigPreservesIDAndMemory(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "groups.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	g, err := store.CreateGroup("review", "", 1, DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	mem, err := store.AddMember(Member{
		GroupID:          g.ID,
		Alias:            "dodo",
		AgentID:          "dodo",
		Source:           SourceSpawned,
		PaneUID:          "pane_1",
		WorktreeMode:     WorktreeShared,
		ProviderOverride: "prov-a",
		ModelOverride:    "model-a",
		ReasoningEffort:  "medium",
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveNativeSession(mem.ID, "pane_1", "sess_keep_me"); err != nil {
		t.Fatal(err)
	}

	updated, err := store.UpdateMember(g.ID, mem.Alias, func(m *Member) error {
		m.Alias = "lead"
		m.Role = "Architect"
		m.ProviderOverride = "prov-b"
		m.ModelOverride = "model-b"
		m.ReasoningEffort = "high"
		m.WorktreeMode = WorktreeIsolated
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if updated.ID != mem.ID {
		t.Fatalf("member ID changed: got %s want %s", updated.ID, mem.ID)
	}
	if updated.ProviderOverride != "prov-b" || updated.ModelOverride != "model-b" || updated.ReasoningEffort != "high" || updated.WorktreeMode != WorktreeIsolated {
		t.Fatalf("config not updated: %+v", updated)
	}

	memory, err := store.MemberMemory(mem.ID)
	if err != nil {
		t.Fatal(err)
	}
	if memory.NativeSession != "sess_keep_me" {
		t.Fatalf("member memory lost: got %q", memory.NativeSession)
	}
}
