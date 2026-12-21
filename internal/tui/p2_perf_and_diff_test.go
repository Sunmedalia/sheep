package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"dodo/internal/config"
	"dodo/internal/core"
)

func TestTranscriptCollapsedExplorationGroupNoPerFrameRebuild(t *testing.T) {
	app, _, _, _ := newTestApp(t, 100, 30)
	pane := app.mgr.ActiveWorkspace().ActivePane()
	v := app.agentView(pane.ID)

	snap := core.AgentSnapshot{
		TurnActive: true,
		Items: []core.TranscriptItem{
			{ID: "r1", Kind: core.ItemToolCall, ToolName: "Read", Title: "Read a.go", ToolStatus: "done", DurationMs: 5},
			{ID: "r2", Kind: core.ItemToolCall, ToolName: "Grep", Title: "Grep foo", ToolStatus: "done", DurationMs: 7},
			{ID: "a1", Kind: core.ItemAssistant, Text: "Working on it..."},
		},
	}
	r := core.Rect{X: 0, Y: 0, W: 90, H: 20}
	app.drawAgentTranscript(r, snap, v, pane.Agent)
	if len(v.groupCache) != 1 {
		t.Fatalf("expected 1 cached exploration group, got %d", len(v.groupCache))
	}
	if len(v.transcriptLines) < 2 {
		t.Fatalf("expected transcriptLines populated, got %d", len(v.transcriptLines))
	}

	// Place a sentinel in line 0 (the frozen exploration group row). On an identical
	// frame AND on a streaming delta to the trailing assistant block, line 0 must NOT
	// be overwritten because the exploration group did not mutate!
	const sentinel = "__UNTOUCHED_GROUP_ROW__"
	v.transcriptLines[0] = sentinel

	app.drawAgentTranscript(r, snap, v, pane.Agent)
	if v.transcriptLines[0] != sentinel {
		t.Fatalf("identical frame rebuilt collapsed exploration group row: got %q", v.transcriptLines[0])
	}

	snap.Items[2].Text += "\nMore streaming text."
	app.drawAgentTranscript(r, snap, v, pane.Agent)
	if v.transcriptLines[0] != sentinel {
		t.Fatalf("trailing streaming delta rebuilt prefix exploration group row: got %q", v.transcriptLines[0])
	}
}

func TestTranscriptStreamingSkipsCodeBlockScanAndReleasesMdState(t *testing.T) {
	app, _, _, _ := newTestApp(t, 100, 30)
	pane := app.mgr.ActiveWorkspace().ActivePane()
	v := app.agentView(pane.ID)

	md := "Here is code:\n```go\npackage main\nfunc main() {}\n```\nDone."
	r := core.Rect{X: 0, Y: 0, W: 90, H: 20}

	// While streaming: codeBlocks is skipped (nil) and mdState is active.
	streamingSnap := core.AgentSnapshot{
		TurnActive: true,
		Items:      []core.TranscriptItem{{ID: "a1", Kind: core.ItemAssistant, Text: md}},
	}
	app.drawAgentTranscript(r, streamingSnap, v, pane.Agent)
	cb := v.cache["a1"]
	if len(cb.codeBlocks) != 0 {
		t.Fatalf("expected codeBlocks skipped while streaming, got %d", len(cb.codeBlocks))
	}
	if cb.mdState == nil {
		t.Fatal("expected mdState retained while streaming")
	}

	// Once turn completes: codeBlocks populated and mdState released for GC.
	doneSnap := core.AgentSnapshot{
		TurnActive: false,
		Items:      []core.TranscriptItem{{ID: "a1", Kind: core.ItemAssistant, Text: md}},
	}
	app.drawAgentTranscript(r, doneSnap, v, pane.Agent)
	cb = v.cache["a1"]
	if len(cb.codeBlocks) != 1 || !strings.Contains(cb.codeBlocks[0].code, "func main()") {
		t.Fatalf("expected finalized codeBlocks populated, got %+v", cb.codeBlocks)
	}
	if cb.mdState != nil {
		t.Fatal("expected mdState released (nil) after streaming ends")
	}
}

func TestThinkingIncrementalWrapMatchesFullWrapAndReleasesState(t *testing.T) {
	chunks := []string{
		"First paragraph with several words that should wrap cleanly across narrow width",
		"\n\nSecond paragraph",
		" still growing on the same line",
		"\r\nThird line\nFourth line end.",
	}
	state := &streamingThinkingState{}
	var acc string
	const width = 28
	for _, ch := range chunks {
		acc += ch
		inc := wrapThinkingIncremental(acc, width, state)
		full := wrapWordText(strings.TrimSpace(acc), width)
		if strings.Join(inc, "\n") != strings.Join(full, "\n") {
			t.Fatalf("incremental wrap mismatch for %q:\ninc:  %q\nfull: %q", acc, inc, full)
		}
	}

	// Verify cachedBlock releases thinkState when Finished flips to true.
	app, _, _, _ := newTestApp(t, 100, 30)
	pane := app.mgr.ActiveWorkspace().ActivePane()
	v := app.agentView(pane.ID)
	r := core.Rect{X: 0, Y: 0, W: 80, H: 20}

	liveSnap := core.AgentSnapshot{
		TurnActive:      true,
		ThinkingDisplay: config.ThinkingDisplayExpanded,
		Items: []core.TranscriptItem{{
			ID:        "th1",
			Kind:      core.ItemThinking,
			Text:      acc,
			Finished:  false,
			Collapsed: false,
			CreatedAt: time.Now(),
		}},
	}
	app.drawAgentTranscript(r, liveSnap, v, pane.Agent)
	if v.cache["th1"].thinkState == nil {
		t.Fatal("expected thinkState active while thinking is unfinished")
	}

	liveSnap.Items[0].Finished = true
	liveSnap.TurnActive = false
	app.drawAgentTranscript(r, liveSnap, v, pane.Agent)
	if v.cache["th1"].thinkState != nil {
		t.Fatal("expected thinkState released once thinking is finished")
	}
}

func TestBuiltInEditDiffStatBadgeAndInlinePreview(t *testing.T) {
	app, _, _, _ := newTestApp(t, 100, 30)
	// Match both parenthesized native tool title and unparenthesized format.
	for _, title := range []string{"Edit foo.go (+3 -1)", "MultiEdit internal/a.go (+12 -4)", "Edit bar.go  +2 −1"} {
		row := app.renderToolHeaderLine("● ", title, "", "", 80, app.styles.Success)
		var sawAdd, sawDel bool
		for _, rn := range row.runs {
			if strings.Contains(rn.text, "+") && rn.style == app.styles.Success.Bold(true) {
				sawAdd = true
			}
			if (strings.Contains(rn.text, "-") || strings.Contains(rn.text, "−")) && rn.style == app.styles.Danger.Bold(true) {
				sawDel = true
			}
		}
		if !sawAdd || !sawDel {
			t.Fatalf("title %q missing colored +N/-M badge runs: %+v", title, row.runs)
		}
	}

	// Tool body with unified diff renders green '+' and red '-' diff markers.
	it := core.TranscriptItem{
		ID:         "e1",
		Kind:       core.ItemToolCall,
		ToolName:   "Edit",
		Title:      "Edit foo.go (+1 -1)",
		ToolStatus: "done",
		Collapsed:  false,
		Detail:     "@@ -1,3 +1,3 @@\n package main\n-var x = 1\n+var x = 2",
	}
	bodyRows := app.renderToolBodyRows(it, 80)
	var sawPlusMarker, sawMinusMarker bool
	for _, row := range bodyRows {
		for _, rn := range row.runs {
			if strings.TrimSpace(rn.text) == "+" && rn.style.GetForeground() == app.palette.Success {
				sawPlusMarker = true
			}
			if strings.TrimSpace(rn.text) == "-" && rn.style.GetForeground() == app.palette.Danger {
				sawMinusMarker = true
			}
		}
	}
	if !sawPlusMarker || !sawMinusMarker {
		t.Fatalf("expected colored +/- diff markers in tool body rows, got %+v", bodyRows)
	}
}

func TestHandleDaemonNotifySkipsSaveOnStreamDelta(t *testing.T) {
	app, _, _, _ := newTestApp(t, 100, 30)
	lastRev := app.mgr.StructuralRevision()

	// Without structural revision change (e.g. token delta), handleDaemonNotify returns false.
	if app.handleDaemonNotify(&lastRev) {
		t.Fatal("expected handleDaemonNotify=false when StructuralRevision is unchanged")
	}

	// Structural change (new tab) bumps StructuralRevision and triggers handleDaemonNotify=true.
	ws := app.mgr.ActiveWorkspace()
	app.mgr.NewWorkspaceTabIn(ws.ID, core.PaneTerminal, false)
	if !app.handleDaemonNotify(&lastRev) {
		t.Fatal("expected handleDaemonNotify=true after structural workspace change")
	}
	if lastRev != app.mgr.StructuralRevision() {
		t.Fatalf("expected lastRev synced to %d, got %d", app.mgr.StructuralRevision(), lastRev)
	}
	// Immediate second call without another structural change returns false.
	if app.handleDaemonNotify(&lastRev) {
		t.Fatal("expected second handleDaemonNotify=false with no new structural change")
	}
}

func BenchmarkAgentKeyStateVsSnapshot(b *testing.B) {
	ag := core.NewAgentController(b.TempDir(), config.Default(), nil, nil, nil)
	for i := 0; i < 400; i++ {
		ag.AppendSystem(fmt.Sprintf("history entry %d", i))
	}
	b.Run("KeyState", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			ks := ag.KeyState()
			if !ks.HasItems {
				b.Fatal("expected items")
			}
		}
	})
	b.Run("Snapshot", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			s := ag.Snapshot()
			if len(s.Items) == 0 {
				b.Fatal("expected items")
			}
		}
	})
}
