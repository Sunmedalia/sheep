package tui

import (
	"strings"
	"testing"
	"time"

	"dodo/internal/config"
	"dodo/internal/core"
)

func TestSingleGlyphToolHeadersAndMiddlePathTruncation(t *testing.T) {
	app, _, _, _ := newTestApp(t, 100, 30)

	// Single leading status symbol (no ▸ ✓ double icon stacking).
	doneRow := app.renderToolItemHeaderLine(core.TranscriptItem{
		Kind:       core.ItemToolCall,
		ToolName:   "Read",
		Title:      "Read internal/tui/transcript.go",
		ToolStatus: "done",
		Collapsed:  true,
		Summary:    "Read 120 lines",
	}, 80, " · 42ms")
	if !strings.HasPrefix(doneRow.text, "  ● Read ") {
		t.Fatalf("expected 2-col indented single '  ● ' prefix without caret, got %q", doneRow.text)
	}
	if !strings.Contains(doneRow.text, "Read 120 lines") || !strings.Contains(doneRow.text, "42ms") {
		t.Fatalf("expected inline summary and duration on single Read row, got %q", doneRow.text)
	}

	failRow := app.renderToolItemHeaderLine(core.TranscriptItem{
		Kind:       core.ItemToolCall,
		ToolName:   "Bash",
		Title:      "Bash go test ./...",
		ToolStatus: "failed",
		Collapsed:  true,
	}, 80, "")
	if !strings.HasPrefix(failRow.text, "  ✗ Bash ") {
		t.Fatalf("expected '  ✗ ' failure prefix, got %q", failRow.text)
	}

	// Narrow width middle-truncates long paths while preserving the basename.
	longPath := "internal/agent/harness/very/deep/nested/tool_execution.go"
	got := fitMiddlePath(longPath, 30, false)
	if !strings.HasSuffix(got, "tool_execution.go") || !strings.Contains(got, "…/") || displayWidth(got) > 30 {
		t.Fatalf("fitMiddlePath(%q, 30) = %q (w=%d), expected middle ellipsis preserving basename", longPath, got, displayWidth(got))
	}
}

func TestLiveExplorationGroupAndExpandedTreeIndent(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 100, 30)
	ws := app.mgr.ActiveWorkspace()
	p := ws.ActivePane()
	v := app.agentView(p.ID)
	r := core.Rect{X: 0, Y: 0, W: 90, H: 20}

	liveSnap := core.AgentSnapshot{
		TurnActive: true,
		Items: []core.TranscriptItem{
			{ID: "r1", Kind: core.ItemToolCall, ToolName: "ReadMany", ToolStatus: "done", Title: "Read a.go (+1)", DurationMs: 25},
			{ID: "r2", Kind: core.ItemToolCall, ToolName: "Git", ToolStatus: "done", Title: "Git status", DurationMs: 15},
			{ID: "r3", Kind: core.ItemToolCall, ToolName: "web_search", ToolStatus: "running", Title: "WebSearch go 1.26", CreatedAt: time.Now().Add(-200 * time.Millisecond)},
		},
	}
	app.drawAgentTranscript(r, liveSnap, v, p.Agent)
	txt := screenText(scr)
	if !strings.Contains(txt, "Exploring") || !strings.Contains(txt, "1 file") || !strings.Contains(txt, "1 search") || !strings.Contains(txt, "1 check") {
		t.Fatalf("expected live Exploring group with breakdown:\n%s", txt)
	}
	if !strings.Contains(txt, "⎿ WebSearch go 1.26") {
		t.Fatalf("expected active running item shown under live Exploring group:\n%s", txt)
	}

	// Failed items must NOT be swallowed into the exploration group.
	failSnap := core.AgentSnapshot{
		Items: []core.TranscriptItem{
			{ID: "r1", Kind: core.ItemToolCall, ToolName: "Read", ToolStatus: "done", Title: "Read a.go"},
			{ID: "r2", Kind: core.ItemToolCall, ToolName: "Grep", ToolStatus: "done", Title: "Grep foo"},
			{ID: "r3", Kind: core.ItemToolCall, ToolName: "Read", ToolStatus: "failed", Title: "Read secret.env", Summary: "blocked by policy"},
		},
	}
	v.expanded = nil
	scr.Clear()
	app.drawAgentTranscript(r, failSnap, v, p.Agent)
	if len(v.blocks) != 2 || v.blocks[0] != "group:r1" || v.blocks[1] != "r3" {
		t.Fatalf("expected failed Read to stay outside group, blocks=%v", v.blocks)
	}

	// Expanding group indents child items with tree connectors.
	v.expanded = map[string]bool{"group:r1": true}
	scr.Clear()
	app.drawAgentTranscript(r, failSnap, v, p.Agent)
	expTxt := screenText(scr)
	if !strings.Contains(expTxt, "    │ ● Read a.go") || !strings.Contains(expTxt, "    ╰ ● Grep foo") {
		t.Fatalf("expected expanded group children nested under col 4 with tree lines:\n%s", expTxt)
	}
}

func TestInlineLineNumberedDiffAndRedundantArgSuppression(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	app, _, _, _ := newTestApp(t, 100, 30)
	app.SetTheme("github-dark", false)

	it := core.TranscriptItem{
		ID:         "e1",
		Kind:       core.ItemToolCall,
		ToolName:   "Edit",
		Title:      "Edit main.go  +2 −1",
		ToolStatus: "done",
		IsDiff:     true,
		Collapsed:  false,
		Args:       `{"file_path":"main.go","old_string":"old","new_string":"new","replace_all":true}`,
		Detail:     "@@ -10,3 +10,4 @@\n ctx\n-old\n+new1\n+new2\n@@ -30,2 +31,2 @@\n-a\n+b",
	}
	rows := app.renderToolBodyRows(it, 80)
	var joined strings.Builder
	hasAddBG, hasDelBG := false, false
	for _, row := range rows {
		joined.WriteString(row.text)
		joined.WriteByte('\n')
		for _, rn := range row.runs {
			if rn.style.GetBackground() == app.palette.DiffAddBG && strings.Contains(rn.text, "new1") {
				hasAddBG = true
			}
			if rn.style.GetBackground() == app.palette.DiffDelBG && strings.Contains(rn.text, "old") {
				hasDelBG = true
			}
		}
	}
	out := joined.String()
	if strings.Contains(out, "old_string:") || strings.Contains(out, "new_string:") || strings.Contains(out, "file_path:") {
		t.Fatalf("expected redundant Edit args suppressed:\n%s", out)
	}
	if !strings.Contains(out, "replace_all: true") {
		t.Fatalf("expected non-redundant arg replace_all kept:\n%s", out)
	}
	if strings.Contains(out, "@@ -10") {
		t.Fatalf("expected raw first hunk header suppressed:\n%s", out)
	}
	if !strings.Contains(out, "···") || !strings.Contains(out, "10") || !strings.Contains(out, "31") {
		t.Fatalf("expected multi-hunk separator and exact line numbers:\n%s", out)
	}
	if !hasAddBG || !hasDelBG {
		t.Fatalf("expected soft diff tinted backgrounds add=%v del=%v:\n%s", hasAddBG, hasDelBG, out)
	}

	// Bash suppresses redundant command arg but preserves cwd.
	bashIt := core.TranscriptItem{
		ID:         "b1",
		Kind:       core.ItemToolCall,
		ToolName:   "Bash",
		Title:      "Bash go test ./...",
		ToolStatus: "done",
		Collapsed:  false,
		Args:       `{"command":"go test ./...","cwd":"./internal"}`,
		Detail:     "ok dodo/internal",
	}
	var bashOut strings.Builder
	for _, row := range app.renderToolBodyRows(bashIt, 80) {
		bashOut.WriteString(row.text + "\n")
	}
	if strings.Contains(bashOut.String(), "command:") || !strings.Contains(bashOut.String(), "cwd: ./internal") {
		t.Fatalf("expected Bash command arg suppressed and cwd retained:\n%s", bashOut.String())
	}
}

func TestCollapsedResultPreviewUserTimestampThinkingAndWorkingPulse(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 100, 30)
	ws := app.mgr.ActiveWorkspace()
	p := ws.ActivePane()
	v := app.agentView(p.ID)
	r := core.Rect{X: 0, Y: 0, W: 80, H: 24}

	ts := time.Date(2026, 4, 20, 14, 30, 0, 0, time.Local)
	snap := core.AgentSnapshot{
		TurnActive:      true,
		TurnStartedAt:   time.Now().Add(-4 * time.Second),
		State:           "verifying",
		ThinkingDisplay: config.ThinkingDisplayStreamCollapse,
		Items: []core.TranscriptItem{
			{ID: "u1", Kind: core.ItemUser, Text: "Refine output layout across narrow and wide panes cleanly.", CreatedAt: ts},
			{ID: "th1", Kind: core.ItemThinking, Text: "Plan the layout tweaks\nmore", Finished: true, Collapsed: true, DurationMs: 2400},
			{ID: "b1", Kind: core.ItemToolCall, ToolName: "Bash", Title: "Bash go test ./...", ToolStatus: "done", Collapsed: true, Summary: "ok  dodo/internal/tui  1.14s", DurationMs: 1140},
		},
	}

	app.drawAgentTranscript(r, snap, v, p.Agent)
	txt := screenText(scr)
	if !strings.Contains(txt, "Thought for 2.4s · Plan the layout tweaks") {
		t.Fatalf("expected past-tense folded thinking header:\n%s", txt)
	}
	if !strings.Contains(txt, "⎿ ok  dodo/internal/tui  1.14s") {
		t.Fatalf("expected collapsed Bash 1-line summary with ⎿:\n%s", txt)
	}
	if !strings.Contains(txt, "Verifying…") || !strings.Contains(txt, "Esc to stop") {
		t.Fatalf("expected inline verifying pulse at transcript bottom:\n%s", txt)
	}
	// Timestamp should appear on row 0 on the right side (not before the user prompt text).
	lines := strings.Split(txt, "\n")
	if len(lines) == 0 || !strings.Contains(lines[0], "14:30") || strings.Index(lines[0], "Refine") > strings.Index(lines[0], "14:30") {
		t.Fatalf("expected right-aligned timestamp on user message row 0, got %q", lines[0])
	}
	// Verify no leading blank row at top of transcript.
	if strings.TrimSpace(lines[0]) == "" {
		t.Fatalf("expected no leading blank row at top of transcript:\n%s", txt)
	}

	// Verify dark/light/transparent/terminal-default/ASCII/NO_COLOR sweep without panic.
	for _, themeName := range []string{"dodo", "github-light", "terminal-default"} {
		app.SetTheme(themeName, false)
		app.ascii = themeName == "terminal-default"
		scr.Clear()
		app.drawAgentTranscript(r, snap, v, p.Agent)
	}
	app.palette.NoColor = true
	app.ascii = true
	scr.Clear()
	app.drawAgentTranscript(r, snap, v, p.Agent)
}

func TestTranscriptBlockSpacingRhythm(t *testing.T) {
	if needsSpacerBetween(blockNone, blockUser, false) {
		t.Fatal("first block must never get a leading spacer")
	}
	if !needsSpacerBetween(blockUser, blockAction, true) {
		t.Fatal("expected spacer between user message and action block")
	}
	if !needsSpacerBetween(blockAction, blockAction, false) {
		t.Fatal("expected breathable 1-line spacing between consecutive top-level actions")
	}
	if !needsSpacerBetween(blockAction, blockAction, true) {
		t.Fatal("expected spacer after expanded multi-line action before next action")
	}
	if !needsSpacerBetween(blockAction, blockAssistant, false) {
		t.Fatal("expected spacer before assistant prose")
	}
	if needsSpacerBetween(blockSystem, blockSystem, false) {
		t.Fatal("expected 0-line spacing between consecutive system notices")
	}
}

func TestPR77ReviewRegressions(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	app, scr, _, _ := newTestApp(t, 100, 30)
	app.SetTheme("github-dark", false)
	ws := app.mgr.ActiveWorkspace()
	p := ws.ActivePane()
	v := app.agentView(p.ID)

	// 1. Long diff lines wrap with continuation rows preserving tail text and tint.
	diffIt := core.TranscriptItem{
		ID:         "d1",
		Kind:       core.ItemToolCall,
		ToolName:   "Edit",
		Title:      "Edit a.go  +1 −1",
		ToolStatus: "done",
		IsDiff:     true,
		Collapsed:  false,
		Detail:     "@@ -5,1 +5,1 @@\n-oldVeryLongLineName := computeSomething(\"beforeValueTAIL_OLD\")\n+newVeryLongLineName := computeSomething(\"afterValueTAIL_NEW\")",
	}
	dRows := app.renderToolBodyRows(diffIt, 42)
	var dText strings.Builder
	sawTailAddBG := false
	for _, row := range dRows {
		dText.WriteString(row.text + "\n")
		for _, rn := range row.runs {
			if strings.Contains(rn.text, "TAIL_NEW") && rn.style.GetBackground() == app.palette.DiffAddBG {
				sawTailAddBG = true
			}
		}
	}
	if !strings.Contains(dText.String(), "TAIL_OLD") || !sawTailAddBG {
		t.Fatalf("expected long diff lines wrapped preserving tail text and tint:\n%s", dText.String())
	}

	// 2. Plain Bash stdout containing '-' and '+' lines must NOT be rendered as a line-numbered diff.
	bashIt := core.TranscriptItem{
		ID:         "b2",
		Kind:       core.ItemToolCall,
		ToolName:   "Bash",
		Title:      "Bash echo list",
		ToolStatus: "done",
		Collapsed:  false,
		Detail:     "- item one\n+1 ok result",
	}
	bRows := app.renderToolBodyRows(bashIt, 60)
	for _, row := range bRows {
		for _, rn := range row.runs {
			if rn.style.GetBackground() == app.palette.DiffAddBG || rn.style.GetBackground() == app.palette.DiffDelBG {
				t.Fatalf("plain Bash output misclassified as diff: %+v", row.runs)
			}
		}
	}

	// 3. ItemUser multi-line continuation rows use full width rather than shrinking for row-0 timestamp.
	ts := time.Date(2026, 4, 20, 14, 30, 0, 0, time.Local)
	uRows := app.transcriptRows(core.TranscriptItem{
		Kind:      core.ItemUser,
		Text:      "one two three four five six seven eight nine ten eleven twelve thirteen fourteen fifteen",
		CreatedAt: ts,
	}, 52, "", false)
	if len(uRows) < 2 {
		t.Fatalf("expected wrapped user message, got %d rows", len(uRows))
	}
	if !strings.Contains(uRows[0].text, "14:30") {
		t.Fatalf("expected timestamp on user row 0, got %q", uRows[0].text)
	}
	// Continuation row should wrap near full width (52 cols), wider than row-0's reduced text budget (<= 43 cols).
	if displayWidth(uRows[1].text) <= 44 {
		t.Fatalf("expected continuation row to use full width (>44), got %d: %q", displayWidth(uRows[1].text), uRows[1].text)
	}

	// 4. Expanded exploration group child fits inside w (duration kept) and retains tree connectors across theme changes.
	r := core.Rect{X: 0, Y: 0, W: 56, H: 20}
	grpSnap := core.AgentSnapshot{
		Items: []core.TranscriptItem{
			{ID: "g1", Kind: core.ItemToolCall, ToolName: "Read", ToolStatus: "done", Title: "Read internal/tui/transcript.go", DurationMs: 42},
			{ID: "g2", Kind: core.ItemToolCall, ToolName: "Grep", ToolStatus: "done", Title: "Grep renderInlineDiffRows", DurationMs: 18},
		},
	}
	v.expanded = map[string]bool{"group:g1": true}
	scr.Clear()
	app.drawAgentTranscript(r, grpSnap, v, p.Agent)
	txt := screenText(scr)
	if !strings.Contains(txt, "42ms") || !strings.Contains(txt, "│") || !strings.Contains(txt, "╰") {
		t.Fatalf("expected expanded child duration and tree connectors to fit inside width %d:\n%s", r.W, txt)
	}
	app.SetTheme("github-light", false)
	scr.Clear()
	app.drawAgentTranscript(r, grpSnap, v, p.Agent)
	txtAfter := screenText(scr)
	if !strings.Contains(txtAfter, "│") || !strings.Contains(txtAfter, "╰") {
		t.Fatalf("expected tree connectors preserved after live theme change:\n%s", txtAfter)
	}

	// 5. Streaming non-empty assistant reply with State="thinking" must NOT show "Thinking…" pulse below it.
	streamSnap := core.AgentSnapshot{
		TurnActive:    true,
		TurnStartedAt: time.Now().Add(-3 * time.Second),
		State:         "thinking",
		Items: []core.TranscriptItem{
			{ID: "u1", Kind: core.ItemUser, Text: "Explain"},
			{ID: "a1", Kind: core.ItemAssistant, Text: "Streaming answer text here."},
		},
	}
	scr.Clear()
	app.drawAgentTranscript(r, streamSnap, v, p.Agent)
	if strings.Contains(screenText(scr), "Thinking…") {
		t.Fatalf("unexpected Thinking… pulse under actively streaming assistant reply:\n%s", screenText(scr))
	}

	// 6. fitMiddlePath ultra-narrow fallback keeps extension with a single leading ellipsis.
	narrow := fitMiddlePath("internal/agent/harness/tool_execution.go", 10, false)
	if !strings.HasPrefix(narrow, "…") || !strings.HasSuffix(narrow, ".go") || strings.Count(narrow, "…") != 1 || displayWidth(narrow) > 10 {
		t.Fatalf("fitMiddlePath ultra-narrow = %q (w=%d), want single leading … and .go suffix", narrow, displayWidth(narrow))
	}

	// 7. Single Grep with "(N files)" in title does not duplicate "files matched" summary inline.
	grepHdr := app.renderToolItemHeaderLine(core.TranscriptItem{
		Kind:       core.ItemToolCall,
		ToolName:   "Grep",
		Title:      "Grep foo (3 files)",
		Summary:    "3 files matched",
		ToolStatus: "done",
		Collapsed:  true,
	}, 80, "")
	if strings.Contains(grepHdr.text, "3 files matched") {
		t.Fatalf("expected redundant Grep inline summary omitted, got %q", grepHdr.text)
	}

	// 8. ItemUser with leading tab and long first line + timestamp must NOT duplicate line 0.
	tabRows := app.transcriptRows(core.TranscriptItem{
		Kind:      core.ItemUser,
		Text:      "\talpha beta gamma delta epsilon zeta eta theta iota kappa lambda mu nu xi omicron pi rho sigma",
		CreatedAt: ts,
	}, 52, "", false)
	if len(tabRows) < 2 {
		t.Fatalf("expected wrapped tabbed user message, got %d rows", len(tabRows))
	}
	if strings.Contains(tabRows[1].text, "alpha") {
		t.Fatalf("expected tabbed user row 0 not duplicated onto row 1:\nrow0=%q\nrow1=%q", tabRows[0].text, tabRows[1].text)
	}
	if displayWidth(tabRows[1].text) <= 44 {
		t.Fatalf("expected tabbed user continuation row to use full width (>44), got %d: %q", displayWidth(tabRows[1].text), tabRows[1].text)
	}

	// 9. Expanded running exploration group with a finished trailing child must NOT show bottom Thinking… pulse.
	expLiveSnap := core.AgentSnapshot{
		TurnActive:    true,
		TurnStartedAt: time.Now().Add(-2 * time.Second),
		State:         "thinking",
		Items: []core.TranscriptItem{
			{ID: "el1", Kind: core.ItemToolCall, ToolName: "Read", ToolStatus: "running", Title: "Read a.go", CreatedAt: time.Now().Add(-200 * time.Millisecond)},
			{ID: "el2", Kind: core.ItemToolCall, ToolName: "Read", ToolStatus: "done", Title: "Read b.go", DurationMs: 12},
		},
	}
	v.expanded = map[string]bool{"group:el1": true}
	scr.Clear()
	app.drawAgentTranscript(r, expLiveSnap, v, p.Agent)
	if strings.Contains(screenText(scr), "Thinking…") {
		t.Fatalf("unexpected Thinking… pulse below expanded running exploration group:\n%s", screenText(scr))
	}
}

func TestThreeTierVisualHierarchy(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	app, scr, _, _ := newTestApp(t, 100, 32)
	app.SetTheme("github-dark", false)
	ws := app.mgr.ActiveWorkspace()
	p := ws.ActivePane()
	v := app.agentView(p.ID)
	r := core.Rect{X: 0, Y: 0, W: 80, H: 28}

	// 1. User input uses Raised background, ┃ ❯ prefix, and bold FG text.
	uRows := app.transcriptRows(core.TranscriptItem{
		Kind: core.ItemUser,
		Text: "Fix the sidebar layout",
	}, 70, "", false)
	if len(uRows) != 1 || !strings.HasPrefix(uRows[0].text, "┃ ❯ Fix") {
		t.Fatalf("expected user card prefix '┃ ❯ ', got %+v", uRows)
	}
	if uRows[0].style.GetBackground() != app.palette.Raised {
		t.Fatalf("expected user card on Raised background, got %v vs %v", uRows[0].style.GetBackground(), app.palette.Raised)
	}
	foundBoldPrompt := false
	for _, rn := range uRows[0].runs {
		if strings.Contains(rn.text, "Fix") && rn.style.HasBold() && rn.style.GetForeground() == app.palette.FG {
			foundBoldPrompt = true
		}
	}
	if !foundBoldPrompt {
		t.Fatalf("expected bold FG user prompt text, got %+v", uRows[0].runs)
	}

	// 2. Thinking block is indented 2 cols, dimmed Disabled fg, with ◌ Thought & ┆ rail.
	thRows := app.transcriptRows(core.TranscriptItem{
		Kind:       core.ItemThinking,
		Text:       "Consider layout options\nCheck contrast",
		Finished:   true,
		Collapsed:  false,
		DurationMs: 1800,
	}, 70, config.ThinkingDisplayExpanded, false)
	if len(thRows) < 3 || !strings.HasPrefix(thRows[0].text, "  ▾ Thought for 1.8s") {
		t.Fatalf("expected indented thinking header, got %+v", thRows)
	}
	if thRows[0].style.GetForeground() != app.palette.Disabled || !thRows[0].style.HasDim() {
		t.Fatalf("expected dimmed Disabled thinking header, got fg=%v dim=%v", thRows[0].style.GetForeground(), thRows[0].style.HasDim())
	}
	if !strings.HasPrefix(thRows[1].text, "    ┆ ") {
		t.Fatalf("expected dashed '    ┆ ' thinking rail, got %q", thRows[1].text)
	}

	// 3. Routine tool header is muted non-bold (subordinate to conclusion); failed tool keeps bold verb.
	okHdr := app.renderToolItemHeaderLine(core.TranscriptItem{
		Kind:       core.ItemToolCall,
		ToolName:   "Read",
		Title:      "Read main.go",
		ToolStatus: "done",
		Collapsed:  true,
	}, 70, "")
	if okHdr.runs[1].style.HasBold() || okHdr.runs[1].style.GetForeground() != app.palette.Muted {
		t.Fatalf("expected calm non-bold muted verb on routine tool, got %+v", okHdr.runs[1])
	}
	failHdr := app.renderToolItemHeaderLine(core.TranscriptItem{
		Kind:       core.ItemToolCall,
		ToolName:   "Bash",
		Title:      "Bash go test",
		ToolStatus: "failed",
		Collapsed:  true,
	}, 70, "")
	if !failHdr.runs[1].style.HasBold() || failHdr.runs[1].style.GetForeground() != app.palette.FG {
		t.Fatalf("expected bold FG verb on failed tool, got %+v", failHdr.runs[1])
	}

	// 4. Full transcript separates User Input, Thinking/Tools, Assistant Conclusion (◆ dodo), and Turn 2 divider (─).
	snap := core.AgentSnapshot{
		AgentName:       "dodo",
		ThinkingDisplay: config.ThinkingDisplayStreamCollapse,
		Items: []core.TranscriptItem{
			{ID: "u1", Kind: core.ItemUser, Text: "First request"},
			{ID: "t1", Kind: core.ItemThinking, Text: "Analyze code", Finished: true, Collapsed: true, DurationMs: 900},
			{ID: "b1", Kind: core.ItemToolCall, ToolName: "Bash", Title: "Bash go test", ToolStatus: "done", Collapsed: true, Summary: "ok"},
			{ID: "a1", Kind: core.ItemAssistant, Text: "Conclusion ready."},
			{ID: "u2", Kind: core.ItemUser, Text: "Second request"},
		},
	}
	scr.Clear()
	app.drawAgentTranscript(r, snap, v, p.Agent)
	txt := screenText(scr)
	for _, want := range []string{"┃ ❯ First request", "  ◌ Thought for 900ms", "  ● Bash go test", "◆ dodo", "Conclusion ready.", "────────", "┃ ❯ Second request"} {
		if !strings.Contains(txt, want) {
			t.Fatalf("missing %q in three-tier transcript:\n%s", want, txt)
		}
	}
	// First turn must NOT start with a divider line.
	lines := strings.Split(txt, "\n")
	if strings.Contains(lines[0], "────") || !strings.Contains(lines[0], "┃ ❯ First request") {
		t.Fatalf("expected turn 1 to start directly without leading divider, got %q", lines[0])
	}
	// Verify breathable blank lines around divider, between thinking/tool, and below ◆ dodo.
	idxOf := func(sub string) int {
		for i, ln := range lines {
			if strings.Contains(ln, sub) {
				return i
			}
		}
		return -1
	}
	iU1 := idxOf("┃ ❯ First request")
	iTh := idxOf("  ◌ Thought for 900ms")
	iB1 := idxOf("  ● Bash go test")
	iRole := idxOf("◆ dodo")
	iBody := idxOf("Conclusion ready.")
	iDiv := idxOf("────────")
	iU2 := idxOf("┃ ❯ Second request")
	if iTh-iU1 < 2 || iB1-iTh < 2 || iRole-iB1 < 2 || iBody-iRole < 2 || iDiv-iBody < 2 || iU2-iDiv < 2 {
		t.Fatalf("expected blank-line breathing room between sections (u1=%d th=%d b1=%d role=%d body=%d div=%d u2=%d):\n%s",
			iU1, iTh, iB1, iRole, iBody, iDiv, iU2, txt)
	}

	// 5. Agent Markdown adds 1 breathing blank line after fenced code blocks without doubling existing blanks.
	mdRows := app.renderMarkdown("```go\nx := 1\n```\nDone.", 50, mdRenderOpts{AgentOutput: true})
	if len(mdRows) < 4 || strings.TrimSpace(mdRows[len(mdRows)-1].text) != "Done." || strings.TrimSpace(mdRows[len(mdRows)-2].text) != "" {
		t.Fatalf("expected single blank line after code block before Done., got %+v", mdRows)
	}
	mdDouble := app.renderMarkdown("```go\nx := 1\n```\n\nDone.", 50, mdRenderOpts{AgentOutput: true})
	if len(mdDouble) != len(mdRows) {
		t.Fatalf("expected existing blank line not doubled: got %d vs %d", len(mdDouble), len(mdRows))
	}
}
