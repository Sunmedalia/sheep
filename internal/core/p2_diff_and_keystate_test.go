package core

import (
	"fmt"
	"strings"
	"testing"

	"dodo/internal/agent/harness"
	"dodo/internal/agent/tools"
	"dodo/internal/config"
)

func TestAgentKeyStateReflectsFlagsWithoutCopyingItems(t *testing.T) {
	a := NewAgentController(t.TempDir(), config.Default(), nil, nil, nil)
	ks := a.KeyState()
	if ks.HasItems || ks.TurnActive || !ks.IsNative || len(ks.Permissions) != 0 {
		t.Fatalf("unexpected initial KeyState: %+v", ks)
	}

	a.handleHarnessEvent(harness.Event{Kind: harness.EventTextDelta, MessageID: "m1", Text: "hello"})
	ks = a.KeyState()
	if !ks.HasItems {
		t.Fatal("expected HasItems=true after text delta")
	}
}

func TestEventToolDoneUnifiedDiffPreviewAndCompactAutoExpand(t *testing.T) {
	root := t.TempDir()
	a := NewAgentController(root, config.Default(), nil, nil, nil)

	// Compact diff (<= 16 lines) auto-expands and carries unified diff markers.
	a.handleHarnessEvent(harness.Event{
		Kind:       harness.EventToolDone,
		TurnID:     "t1",
		ToolCallID: "e1",
		ToolName:   "Edit",
		Title:      "Edit foo.go (+1 -1)",
		Status:     "completed",
		Text:       "Edited foo.go (1 replacement(s), +1 -1).",
		Diffs: []tools.FileDiff{{
			Path:      root + "/foo.go",
			OldExists: true,
			OldText:   "package main\n\nfunc hello() string {\n\treturn \"old\"\n}\n",
			NewText:   "package main\n\nfunc hello() string {\n\treturn \"new\"\n}\n",
			Added:     1,
			Removed:   1,
		}},
	})

	// Large diff (> 16 lines) remains collapsed by default while preserving unified diff in Detail.
	var bigNew strings.Builder
	for i := 1; i <= 30; i++ {
		fmt.Fprintf(&bigNew, "line %d\n", i)
	}
	a.handleHarnessEvent(harness.Event{
		Kind:       harness.EventToolDone,
		TurnID:     "t1",
		ToolCallID: "w1",
		ToolName:   "Write",
		Title:      "Write big.go (+30 -0)",
		Status:     "completed",
		Text:       "Created big.go (30 lines).",
		Diffs: []tools.FileDiff{{
			Path:      root + "/big.go",
			OldExists: false,
			OldText:   "",
			NewText:   bigNew.String(),
			Added:     30,
			Removed:   0,
		}},
	})

	items := a.Snapshot().Items
	if len(items) != 2 {
		t.Fatalf("expected 2 tool items, got %d", len(items))
	}
	small := items[0]
	if small.Collapsed {
		t.Fatalf("expected compact diff to auto-expand, got Collapsed=true; detail:\n%s", small.Detail)
	}
	if !strings.Contains(small.Detail, "@@ ") || !strings.Contains(small.Detail, "-\treturn \"old\"") || !strings.Contains(small.Detail, "+\treturn \"new\"") {
		t.Fatalf("expected unified diff preview in Detail, got:\n%s", small.Detail)
	}

	large := items[1]
	if !large.Collapsed {
		t.Fatalf("expected large 30-line diff to stay collapsed, got Collapsed=false")
	}
	if !strings.Contains(large.Detail, "@@ ") || !strings.Contains(large.Detail, "+line 1") {
		t.Fatalf("expected unified diff preview in large Detail, got:\n%s", large.Detail)
	}
}

func TestStreamDeltaDoesNotBumpStructuralRevision(t *testing.T) {
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        t.TempDir(),
		Config:      config.Default(),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	ws := mgr.ActiveWorkspace()
	if ws == nil {
		t.Fatal("expected active workspace")
	}
	pane, _ := mgr.newTabIn(ws.ID, PaneAgent, true, terminalSpawnOpts{})
	if pane == nil || pane.Agent == nil {
		t.Fatal("expected agent pane")
	}

	baseStruct := mgr.StructuralRevision()
	baseAgent := pane.Agent.Revision()

	// High-frequency streaming deltas bump AgentController.Revision() but NOT StructuralRevision().
	pane.Agent.handleHarnessEvent(harness.Event{Kind: harness.EventTextDelta, MessageID: "m1", Text: "tok1"})
	pane.Agent.handleHarnessEvent(harness.Event{Kind: harness.EventThinkingDelta, MessageID: "m1", Text: "think1"})
	pane.Agent.handleHarnessEvent(harness.Event{Kind: harness.EventToolUpdate, TurnID: "t1", ToolCallID: "c1", ToolName: "Bash", TermTail: "running..."})

	if pane.Agent.Revision() <= baseAgent {
		t.Fatal("expected AgentController.Revision() to increment on streaming deltas")
	}
	if got := mgr.StructuralRevision(); got != baseStruct {
		t.Fatalf("streaming deltas must NOT bump StructuralRevision (before=%d after=%d)", baseStruct, got)
	}

	// Structural event MUST bump StructuralRevision().
	pane.Agent.handleHarnessEvent(harness.Event{Kind: harness.EventToolDone, TurnID: "t1", ToolCallID: "c1", ToolName: "Bash", Title: "Run: echo hi", Status: "completed"})
	if got := mgr.StructuralRevision(); got <= baseStruct {
		t.Fatalf("expected EventToolDone to bump StructuralRevision (before=%d after=%d)", baseStruct, got)
	}
}
