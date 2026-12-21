package tui

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dodo/internal/acp"
	"dodo/internal/clipboard"
	"dodo/internal/config"
	"dodo/internal/core"
	gitservice "dodo/internal/git"
	"dodo/internal/inbox"
	"dodo/internal/terminal"
	"github.com/gdamore/tcell/v3"
	"github.com/gdamore/tcell/v3/vt"
)

func drainAppPosts(app *App, timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		select {
		case fn := <-app.postCh:
			fn()
		case <-time.After(15 * time.Millisecond):
			return
		}
	}
}

func TestDefaultMouseFlagsExcludeHoverTracking(t *testing.T) {
	if defaultMouseFlags&tcell.MouseMotionEvents != 0 {
		t.Fatalf("defaultMouseFlags must NOT enable MouseMotionEvents (DECSET 1003 hover flood), got %v", defaultMouseFlags)
	}
	if defaultMouseFlags&tcell.MouseButtonEvents == 0 {
		t.Fatalf("defaultMouseFlags must enable MouseButtonEvents")
	}
	if defaultMouseFlags&tcell.MouseDragEvents == 0 {
		t.Fatalf("defaultMouseFlags must enable MouseDragEvents")
	}
}

func TestMouseHoverReturnsNotDirtyAndFocusUpdatesState(t *testing.T) {
	app, _, _, _ := newTestApp(t, 120, 36)

	// 100 hover movements with ButtonNone outside any drag must return dirty=false.
	for i := 0; i < 100; i++ {
		ev := tcell.NewEventMouse(i%100, i%30, tcell.ButtonNone, tcell.ModNone)
		if dirty := app.HandleEvent(ev); dirty {
			t.Fatalf("hover mouse event #%d unexpectedly returned dirty=true", i)
		}
	}

	// EventFocus tracks terminal focus accurately and does not force a full redraw when unchanged.
	app.HandleEvent(tcell.NewEventFocus(false))
	if app.isTerminalFocused() {
		t.Fatal("expected EventFocus(false) to mark terminal unfocused")
	}
	app.HandleEvent(tcell.NewEventFocus(true))
	if !app.isTerminalFocused() {
		t.Fatal("expected EventFocus(true) to mark terminal focused")
	}
}

func TestHasActiveSpinnerCoversPRModalDiffFilesConfigAndAttention(t *testing.T) {
	app, _, _, _ := newTestApp(t, 120, 36)
	if app.hasActiveSpinner() {
		t.Fatal("expected idle app to have hasActiveSpinner()==false")
	}

	// PR loading must keep spinner ticking even with 0 running agents.
	ws := app.mgr.ActiveWorkspace()
	st := app.prStateFor(ws.Root)
	st.listFor(gitservice.PRStateOpen).loading = true
	if !app.hasActiveSpinner() {
		t.Fatal("expected hasActiveSpinner()==true while PR is loading")
	}
	st.listFor(gitservice.PRStateOpen).loading = false

	// Async modal loading keeps spinner active.
	app.openModal(&Modal{Title: "Sessions", Loading: true})
	if !app.hasActiveSpinner() {
		t.Fatal("expected hasActiveSpinner()==true while modal is loading")
	}
	app.dismissAllModals()

	// Async diff refresh keeps spinner active.
	dp := app.mgr.FocusKind(core.PaneDiff)
	dv := app.diffView(dp.ID)
	dv.refreshing = true
	if !app.hasActiveSpinner() {
		t.Fatal("expected hasActiveSpinner()==true while diff is refreshing")
	}
	dv.refreshing = false

	// Static approval badges must not schedule idle redraws.
	app.attention.ensureInit()
	app.attention.current[dp.ID] = AttentionPermission
	if app.hasActiveSpinner() {
		t.Fatal("approval alone should not wake the animation timer")
	}
	delete(app.attention.current, dp.ID)
	if app.hasActiveSpinner() {
		t.Fatal("expected hasActiveSpinner()==false after clearing all active sources")
	}
}

func TestStreamingMarkdownIncrementalMatchesFullRender(t *testing.T) {
	app, _, _, _ := newTestApp(t, 100, 30)
	doc := strings.Join([]string{
		"# Title Heading",
		"",
		"Intro paragraph with **bold** and `inline` code.",
		"",
		"- item one",
		"- item two",
		"",
		"```go",
		"package main",
		"func add(a, b int) int { return a + b }",
		"```",
		"",
		"| Key | Value |",
		"| --- | --- |",
		"| alpha | 1 |",
		"| beta | 2 |",
		"",
		"> Quoted note line",
		"",
		"Final streaming tail paragraph.",
	}, "\n")

	for _, streaming := range []bool{false, true} {
		var state streamingMarkdownState
		// Stream in small uneven chunks to exercise mid-line, mid-fence, and block-boundary transitions.
		for pos := 5; pos <= len(doc); pos += 7 {
			end := min(pos, len(doc))
			prefix := doc[:end]
			opts := mdRenderOpts{Streaming: streaming, ShowCodeLineNums: true}
			got := app.renderMarkdownIncremental(prefix, 72, opts, &state)
			want := app.renderMarkdown(prefix, 72, opts)
			if len(got) != len(want) {
				t.Fatalf("streaming=%v at offset %d: incremental lines=%d != full lines=%d", streaming, end, len(got), len(want))
			}
			for i := range want {
				if renderedLineText(got[i]) != renderedLineText(want[i]) {
					t.Fatalf("streaming=%v at offset %d row %d: got %q, want %q", streaming, end, i, renderedLineText(got[i]), renderedLineText(want[i]))
				}
			}
		}
		if state.frozenByteOffset == 0 {
			t.Fatalf("streaming=%v: expected closed markdown blocks to be frozen (frozenByteOffset > 0), got 0", streaming)
		}
	}
}

func renderedLineText(rl renderedLine) string {
	if len(rl.runs) == 0 {
		return rl.text
	}
	var b strings.Builder
	for _, r := range rl.runs {
		b.WriteString(r.text)
	}
	return b.String()
}

type nopTermBackend struct {
	closed chan struct{}
}

func newNopTermBackend() *nopTermBackend {
	return &nopTermBackend{closed: make(chan struct{})}
}

func (b *nopTermBackend) Read(p []byte) (int, error) {
	<-b.closed
	return 0, os.ErrClosed
}
func (b *nopTermBackend) Write(p []byte) (int, error) { return len(p), nil }
func (b *nopTermBackend) Close() error {
	select {
	case <-b.closed:
	default:
		close(b.closed)
	}
	return nil
}
func (b *nopTermBackend) Resize(w, h int) error { return nil }
func (b *nopTermBackend) Wait() error           { <-b.closed; return nil }
func (b *nopTermBackend) Inspect(string, string) (terminal.Inspection, bool) {
	return terminal.Inspection{}, false
}

func TestRunningToolAndThinkingSpinnerRefreshesOnlyHeaderRow(t *testing.T) {
	app, _, _, _ := newTestApp(t, 100, 30)
	ws := app.mgr.ActiveWorkspace()
	p := ws.ActivePane()
	v := app.agentView(p.ID)
	r := core.Rect{X: 0, Y: 0, W: 90, H: 20}

	var detail strings.Builder
	for i := 1; i <= 12; i++ {
		fmt.Fprintf(&detail, "line %d\n", i)
	}
	snap := core.AgentSnapshot{
		TurnActive:      true,
		ThinkingDisplay: config.ThinkingDisplayStreamCollapse,
		Items: []core.TranscriptItem{
			{
				ID:        "think1",
				Kind:      core.ItemThinking,
				Text:      "step one\nstep two\nstep three\nstep four",
				Finished:  false,
				Collapsed: false,
				CreatedAt: time.Now().Add(-2 * time.Second),
			},
			{
				ID:         "tool1",
				Kind:       core.ItemToolCall,
				ToolName:   "Bash",
				ToolStatus: "running",
				Title:      "Run go test ./...",
				Detail:     detail.String(),
				Collapsed:  false,
				CreatedAt:  time.Now().Add(-3 * time.Second),
			},
		},
	}

	app.animFrame = 0
	app.drawAgentTranscript(r, snap, v, p.Agent)
	toolBefore := v.cache["tool1"]
	thinkBefore := v.cache["think1"]
	if len(toolBefore.rows) < 3 || len(thinkBefore.rows) < 3 {
		t.Fatalf("expected multi-line running blocks, got tool=%d think=%d", len(toolBefore.rows), len(thinkBefore.rows))
	}
	toolHdr0 := renderedLineText(toolBefore.rows[0])
	toolBody0 := renderedLineText(toolBefore.rows[1])
	thinkHdr0 := renderedLineText(thinkBefore.rows[0])
	thinkBody0 := renderedLineText(thinkBefore.rows[1])

	// Advance spinner frame; header row should animate while cached body rows remain untouched.
	app.animFrame = 1
	app.drawAgentTranscript(r, snap, v, p.Agent)
	toolAfter := v.cache["tool1"]
	thinkAfter := v.cache["think1"]

	if renderedLineText(toolAfter.rows[0]) == toolHdr0 {
		t.Fatalf("expected running tool header row to update spinner on animFrame change: %q", toolHdr0)
	}
	if renderedLineText(toolAfter.rows[1]) != toolBody0 {
		t.Fatalf("expected running tool body row to stay frozen: %q vs %q", renderedLineText(toolAfter.rows[1]), toolBody0)
	}
	if renderedLineText(thinkAfter.rows[0]) == thinkHdr0 {
		t.Fatalf("expected running thinking header row to update spinner on animFrame change: %q", thinkHdr0)
	}
	if renderedLineText(thinkAfter.rows[1]) != thinkBody0 {
		t.Fatalf("expected running thinking body row to stay frozen: %q vs %q", renderedLineText(thinkAfter.rows[1]), thinkBody0)
	}
}

func TestTerminalPaneViewCachesGridByFeedSeq(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 120, 32)
	tp := app.mgr.FocusKind(core.PaneTerminal)
	if tp == nil {
		t.Fatal("expected terminal pane")
	}
	sess, err := terminal.StartBackendWithOptions(newNopTermBackend(), terminal.StartOptions{Width: 80, Height: 24})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	tp.Terms = []*core.TerminalTab{{Title: "shell", Session: sess}}
	tp.ActiveTab = 0
	tab := tp.ActiveTerminal()
	tab.Session.Feed([]byte("CACHE_PROBE_ALPHA\r\n"))
	app.Draw()

	tv := app.termView(tp.ID)
	seq1 := tab.Session.CurrentFeedSeq()
	if tv.feedSeq != seq1 || len(tv.cells) == 0 {
		t.Fatalf("expected termPaneView cached at feedSeq=%d with cells, got feedSeq=%d cells=%d", seq1, tv.feedSeq, len(tv.cells))
	}
	if !strings.Contains(screenText(scr), "CACHE_PROBE_ALPHA") {
		t.Fatalf("expected terminal output rendered:\n%s", screenText(scr))
	}

	// Re-drawing with unchanged FeedSeq hits cache and preserves identical output.
	app.Draw()
	if tv.feedSeq != seq1 {
		t.Fatalf("expected feedSeq unchanged on cache hit: got %d, want %d", tv.feedSeq, seq1)
	}
	if !strings.Contains(screenText(scr), "CACHE_PROBE_ALPHA") {
		t.Fatal("expected cached terminal replay to render CACHE_PROBE_ALPHA")
	}

	// Feeding new bytes bumps FeedSeq and invalidates the cache cleanly.
	tab.Session.Feed([]byte("CACHE_PROBE_BETA\r\n"))
	app.Draw()
	if tv.feedSeq == seq1 {
		t.Fatal("expected termPaneView feedSeq to advance after new terminal output")
	}
	if !strings.Contains(screenText(scr), "CACHE_PROBE_BETA") {
		t.Fatal("expected updated terminal output rendered after FeedSeq bump")
	}
}

func TestDiffPaneFileScrollHunkSyncWrapAndShrinkingNoPanic(t *testing.T) {
	app, scr, _, dir := newTestApp(t, 140, 22)
	ws := app.mgr.ActiveWorkspace()

	// Populate 35 modified files so the left file list overflows vertically (listH ~= 17).
	for i := 0; i < 35; i++ {
		p := filepath.Join(dir, fmt.Sprintf("file_%02d.go", i))
		ws.Review.RecordAgentWrite(p, "package main\nfunc old() {}\n", true, fmt.Sprintf("package main\nfunc f%d() {}\n", i), "dodo")
	}

	dp := app.mgr.FocusKind(core.PaneDiff)
	app.SyncFocusWithActivePane()
	dv := app.diffView(dp.ID)
	dv.focusFiles = true
	app.Draw()

	// Step down 25 files -> fileScroll must scroll so file_25.go is visible on screen.
	for i := 0; i < 25; i++ {
		app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "j", tcell.ModNone))
	}
	app.Draw()
	if dv.fileScroll <= 0 {
		t.Fatalf("expected diff fileScroll > 0 after moving down 25 files, got %d", dv.fileScroll)
	}
	if !strings.Contains(screenText(scr), "file_25.go") {
		t.Fatalf("expected selected file_25.go scrolled into view:\n%s", screenText(scr))
	}

	// Build a file with 2 widely separated hunks and a 160-col long line.
	var oldB, newB strings.Builder
	oldB.WriteString("package main\n")
	newB.WriteString("package main\n")
	for i := 1; i <= 80; i++ {
		if i == 2 {
			oldB.WriteString("var first = \"before\"\n")
			newB.WriteString("var first = \"after_" + strings.Repeat("LONGTAIL", 18) + "\"\n")
		} else if i == 70 {
			oldB.WriteString("var second = 1\n")
			newB.WriteString("var second = 2\n")
		} else {
			fmt.Fprintf(&oldB, "var line%d = %d\n", i, i)
			fmt.Fprintf(&newB, "var line%d = %d\n", i, i)
		}
	}
	multiPath := filepath.Join(dir, "00_multi.go")
	ws.Review.RecordAgentWrite(multiPath, oldB.String(), true, newB.String(), "dodo")
	dv.fileIdx = 0
	dv.fileScroll = 0
	dv.scroll = 0
	dv.hunkIdx = 0
	dv.focusFiles = false
	app.Draw()

	// Press 'n' to jump to hunk 2 -> scroll viewport must jump with the hunk.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "n", tcell.ModNone))
	app.Draw()
	if dv.hunkIdx != 1 {
		t.Fatalf("expected hunkIdx=1 after 'n', got %d", dv.hunkIdx)
	}
	if dv.scroll == 0 {
		t.Fatalf("expected diff viewport scroll to follow hunk 2, got scroll=0")
	}

	// Horizontal scroll ('l'/'L'/'0') and soft-wrap ('w').
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "L", tcell.ModNone))
	if dv.horizScroll <= 0 {
		t.Fatalf("expected horizScroll > 0 after 'L', got %d", dv.horizScroll)
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "0", tcell.ModNone))
	if dv.horizScroll != 0 {
		t.Fatalf("expected horizScroll == 0 after '0', got %d", dv.horizScroll)
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "w", tcell.ModNone))
	app.Draw()
	if !dv.wrap {
		t.Fatal("expected 'w' to enable diff soft-wrap")
	}
	if !strings.Contains(screenText(scr), "wrap") {
		t.Fatalf("expected wrap indicator in diff header:\n%s", screenText(scr))
	}

	// Regression: stale out-of-range fileIdx + pressing 'N' must never panic.
	dv.fileIdx = 999
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "N", tcell.ModNone))
	app.Draw()
}

func TestFilesPaneLargeLineNumbersTruncatedBannerAndWrap(t *testing.T) {
	app, scr, _, dir := newTestApp(t, 130, 32)
	ws := app.mgr.ActiveWorkspace()

	// Write a >1 MiB Go file with >10,000 lines so Preview triggers Truncated=true
	// AND line numbers reach >= 10000 (5 digits).
	bigPath := filepath.Join(dir, "big.go")
	var buf strings.Builder
	buf.WriteString("package main\n")
	linePayload := "// " + strings.Repeat("x", 110) + "\n"
	for i := 0; i < 10500; i++ {
		buf.WriteString(linePayload)
	}
	if err := os.WriteFile(bigPath, []byte(buf.String()), 0o600); err != nil {
		t.Fatal(err)
	}

	fp := app.mgr.FocusKind(core.PaneFiles)
	app.SyncFocusWithActivePane()
	fc := paneFilesCtrl(ws, fp)
	if err := fc.OpenFile(context.Background(), bigPath); err != nil {
		t.Fatalf("OpenFile failed: %v", err)
	}
	fv := app.filesView(fp.ID)
	fv.focusTree = false

	// Jump to end of preview (G) and render.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "G", tcell.ModNone))
	app.Draw()
	txt := screenText(scr)
	if !strings.Contains(txt, "TRUNCATED") {
		t.Fatalf("expected TRUNCATED banner/badge for >1 MiB file:\n%s", txt)
	}
	// Verify dynamic gutter accommodates 4/5-digit line numbers without clipping last line.
	fsnap := fc.Snapshot()
	lastNum := fmt.Sprintf("%d", len(fsnap.Lines))
	if !strings.Contains(txt, lastNum) {
		t.Fatalf("expected last line number %s to appear unclipped in gutter:\n%s", lastNum, txt)
	}

	// Verify horizontal scroll ('L'/'0') and soft-wrap ('w').
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "L", tcell.ModNone))
	if fv.horizScroll <= 0 {
		t.Fatalf("expected files horizScroll > 0 after 'L', got %d", fv.horizScroll)
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "0", tcell.ModNone))
	if fv.horizScroll != 0 {
		t.Fatalf("expected files horizScroll == 0 after '0', got %d", fv.horizScroll)
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "w", tcell.ModNone))
	app.Draw()
	if !fv.wrap {
		t.Fatal("expected 'w' to enable files soft-wrap")
	}
}

func TestSingleLineInputHorizontalPanningEditingAndSecretMask(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 60, 20)

	var ti TextInput
	for _, r := range "abcdefghijklmnopqrstuvwxyz0123456789_TAIL_VISIBLE" {
		ti.HandleKey(tcell.NewEventKey(tcell.KeyRune, string(r), tcell.ModNone), "")
	}

	scr.Clear()
	ti.Render(app, 2, 2, 16, app.styles.Base, app.styles.Muted, "placeholder", false)
	scr.Show()
	row := strings.Split(screenText(scr), "\n")[2]
	if !strings.Contains(row, "TAIL_VISIBLE") {
		t.Fatalf("expected cursor-following input viewport to show newly typed tail, got row %q", row)
	}
	if strings.Contains(row, "…") {
		t.Fatalf("expected no right-truncation ellipsis hiding active input, got row %q", row)
	}

	// Home pans back to the prefix.
	ti.HandleKey(tcell.NewEventKey(tcell.KeyHome, "", tcell.ModNone), "home")
	scr.Clear()
	ti.Render(app, 2, 2, 16, app.styles.Base, app.styles.Muted, "", false)
	scr.Show()
	row = strings.Split(screenText(scr), "\n")[2]
	if !strings.Contains(row, "abcdefghij") {
		t.Fatalf("expected Home to pan back to prefix, got row %q", row)
	}

	// Secret mode masks with • (or * in ASCII mode) and never leaks plaintext.
	app.ascii = true
	ti.SetValue("super_secret_key_value")
	scr.Clear()
	ti.Render(app, 2, 3, 12, app.styles.Base, app.styles.Muted, "", true)
	scr.Show()
	secRow := strings.Split(screenText(scr), "\n")[3]
	if strings.Contains(secRow, "super") || strings.Contains(secRow, "value") || !strings.Contains(secRow, "***") {
		t.Fatalf("expected secret input masked with ASCII '*', got %q", secRow)
	}
}

func TestCenteredModalScrollbarMatchCountReadOnlyAndAsyncSessions(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 100, 30)

	// 1. Filterable modal with 25 items shows match count X/Y and scrollbar.
	items := make([]ModalItem, 25)
	for i := range items {
		items[i] = ModalItem{Label: fmt.Sprintf("Command Item %02d", i+1), Detail: "detail"}
	}
	app.openModal(&Modal{
		Title:      "Test Palette",
		Filterable: true,
		Items:      items,
	})
	app.Draw()
	txt := screenText(scr)
	if !strings.Contains(txt, "1/25") {
		t.Fatalf("expected match count 1/25 in centered modal header:\n%s", txt)
	}
	if !strings.Contains(txt, "┃") {
		t.Fatalf("expected scrollbar thumb in overflowing centered modal:\n%s", txt)
	}

	// Filtering narrows match count to X/Y (Total); fuzzy matching "Item 0" matches 01..09 + 10 + 20 = 11 items.
	for _, ch := range "Item 0" {
		app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, string(ch), tcell.ModNone))
	}
	app.Draw()
	txt = screenText(scr)
	if !strings.Contains(txt, "1/11 (25)") {
		t.Fatalf("expected filtered match count 1/11 (25) in modal header:\n%s", txt)
	}
	app.dismissAllModals()

	// 2. Read-only modal (Filterable=false, OnSubmit=nil) must NOT render an input box row.
	app.openConfirmModal("Delete?", "Confirm action", "Yes", func() {})
	app.Draw()
	confirmModal := app.modal
	if confirmModal == nil {
		t.Fatal("expected confirm modal open")
	}
	if confirmModal.itemRect.Y != confirmModal.rect.Y+1 {
		t.Fatalf("expected read-only confirm modal to start items right below top border (no input row), got itemRect=%+v rect=%+v", confirmModal.itemRect, confirmModal.rect)
	}
	app.dismissAllModals()

	// 3. openSessionsModal opens immediately with Loading=true and finishes asynchronously.
	app.openSessionsModal()
	if app.modal == nil {
		t.Fatal("expected sessions modal to open immediately without blocking")
	}
	drainAppPosts(app, 2*time.Second)
	if app.modal != nil && app.modal.Loading {
		t.Fatal("expected sessions modal Loading to clear after async post completes")
	}
}

func TestLeveledToastsHistoryAndAgentHeaderDedup(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 120, 32)

	// Verify Agent pane header does NOT duplicate model or mode (they live in Composer footer).
	ws := app.mgr.ActiveWorkspace()
	p := ws.ActivePane()
	app.Draw()
	headerRow := ""
	for x := p.Rect.X; x < p.Rect.X+p.Rect.W; x++ {
		ch, _, _ := scr.Get(x, p.Rect.Y)
		if ch == "" {
			ch = " "
		}
		headerRow += ch
	}
	if strings.Contains(headerRow, " / ") {
		t.Fatalf("expected Agent pane title not to duplicate model/mode: %q", headerRow)
	}

	// Verify leveled toasts render with distinct semantic foreground colors.
	levels := []struct {
		level ToastLevel
		msg   string
		want  tcell.Color
	}{
		{ToastError, "Disk error happened", app.palette.Danger},
		{ToastWarn, "Config warning noticed", app.palette.Warning},
		{ToastSuccess, "Saved configuration", app.palette.Success},
		{ToastInfo, "Plain info notice", app.palette.Info},
	}
	for _, tc := range levels {
		app.ToastWithLevel(tc.level, tc.msg, 4*time.Second)
		app.Draw()
		foundColor := false
		y := app.bottomBarRect.Y
		for x := 0; x < app.bottomBarRect.W; x++ {
			ch, st, _ := scr.Get(x, y)
			if ch != "" && ch != " " && st.GetForeground() == tc.want {
				foundColor = true
				break
			}
		}
		if !foundColor {
			t.Fatalf("expected toast %q (level %d) to use semantic foreground %v", tc.msg, tc.level, tc.want)
		}
	}

	// History cap & modal display.
	for i := 0; i < 60; i++ {
		app.Toast(fmt.Sprintf("history entry %02d", i))
	}
	if len(app.toastHistory) != maxToastHistory {
		t.Fatalf("expected toastHistory capped at %d, got %d", maxToastHistory, len(app.toastHistory))
	}
	app.openToastHistoryModal()
	app.Draw()
	if app.modal == nil || !strings.Contains(app.modal.Title, "History") {
		t.Fatalf("expected Notification & Toast History modal, got %+v", app.modal)
	}
	if !strings.Contains(screenText(scr), "history entry 59") {
		t.Fatalf("expected newest toast history entry shown first:\n%s", screenText(scr))
	}
}

func TestPaneAttentionRingsAndClearOnFocus(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 140, 34)
	ws := app.mgr.ActiveWorkspace()
	paneA := ws.ActivePane()
	paneB, err := app.mgr.SplitActive(core.SplitHorizontal, core.PaneTerminal)
	if err != nil || paneB == nil {
		t.Fatalf("expected split terminal pane B: %v", err)
	}
	// Keep focus on paneA so paneB is unfocused and visible.
	app.mgr.FocusPane(paneA.ID)
	app.SyncFocusWithActivePane()
	app.Draw()

	// 1. Permission attention on unfocused pane B -> AttentionPermission + status badge, unchanged shared border.
	paneB.SetExternalAgent(&core.ExternalAgentStatus{
		Agent:   "claude",
		State:   "permission",
		Tool:    "Bash",
		Message: "Run rm -rf build",
	})
	app.animFrame = 0
	app.Draw()
	if got := app.paneAttentionFor(paneB.ID); got != AttentionPermission {
		t.Fatalf("expected AttentionPermission for paneB, got %v", got)
	}
	_, leftSt, _ := scr.Get(paneB.Rect.X, paneB.Rect.Y+1)
	if leftSt.GetForeground() != app.palette.BorderFocus {
		t.Fatalf("expected shared focus border color on paneB, got fg=%v want=%v", leftSt.GetForeground(), app.palette.BorderFocus)
	}

	// 2. Error attention on unfocused pane B -> AttentionError, uniform border.
	paneB.SetExternalAgent(&core.ExternalAgentStatus{
		Agent:   "claude",
		State:   "error",
		Message: "command failed",
	})
	app.Draw()
	if got := app.paneAttentionFor(paneB.ID); got != AttentionError {
		t.Fatalf("expected AttentionError for paneB, got %v", got)
	}
	_, errLeftSt, _ := scr.Get(paneB.Rect.X, paneB.Rect.Y+1)
	if errLeftSt.GetForeground() != app.palette.BorderFocus {
		t.Fatalf("expected shared focus border color on error pane, got fg=%v want=%v", errLeftSt.GetForeground(), app.palette.BorderFocus)
	}

	// 3. Running -> Completed transition while unfocused -> AttentionDone + tab/workspace badge, cleared on focus.
	paneB.SetExternalAgent(&core.ExternalAgentStatus{Agent: "claude", State: "running", Tool: "Edit"})
	app.Draw()
	paneB.SetExternalAgent(&core.ExternalAgentStatus{Agent: "claude", State: "completed", Message: "Done"})
	app.Draw()
	if got := app.paneAttentionFor(paneB.ID); got != AttentionDone {
		t.Fatalf("expected AttentionDone after background completion, got %v", got)
	}
	_, doneLeftSt, _ := scr.Get(paneB.Rect.X, paneB.Rect.Y+1)
	if doneLeftSt.GetForeground() != app.palette.BorderFocus {
		t.Fatalf("expected shared focus border color on unread-done pane, got fg=%v want=%v", doneLeftSt.GetForeground(), app.palette.BorderFocus)
	}
	statuses := app.mgr.WorkspaceStatuses()
	if len(statuses) == 0 || !app.workspaceHasUnreadDone(statuses[0]) {
		t.Fatalf("expected workspaceHasUnreadDone()==true before focusing paneB")
	}

	// Focusing pane B while terminal is focused clears AttentionDone.
	app.mgr.FocusPane(paneB.ID)
	app.SyncFocusWithActivePane()
	app.Draw()
	if got := app.paneAttentionFor(paneB.ID); got != AttentionNone {
		t.Fatalf("expected focusing paneB to clear AttentionDone, got %v", got)
	}
}

func TestDesktopNotificationProtocolsPassthroughSanitizationAndModes(t *testing.T) {
	// Protocol detection matrix
	if got := detectDesktopNotifyProtocol("xterm-kitty", map[string]string{}); got != notifyOSC99 {
		t.Fatalf("expected kitty -> OSC 99, got %v", got)
	}
	if got := detectDesktopNotifyProtocol("xterm-256color", map[string]string{"GHOSTTY_RESOURCES_DIR": "/usr/share/ghostty"}); got != notifyOSC777 {
		t.Fatalf("expected ghostty -> OSC 777, got %v", got)
	}
	if got := detectDesktopNotifyProtocol("xterm-256color", map[string]string{"CMUX_SURFACE_ID": "surf-1"}); got != notifyOSC9 {
		t.Fatalf("expected cmux -> OSC 9, got %v", got)
	}
	if got := detectDesktopNotifyProtocol("xterm-256color", map[string]string{"ITERM_SESSION_ID": "w0t0p0"}); got != notifyOSC9 {
		t.Fatalf("expected iTerm2 -> OSC 9, got %v", got)
	}
	if got := detectDesktopNotifyProtocol("xterm-256color", map[string]string{"TERM_PROGRAM": "WezTerm"}); got != notifyOSC9 {
		t.Fatalf("expected WezTerm -> OSC 9, got %v", got)
	}
	if got := detectDesktopNotifyProtocol("xterm-256color", map[string]string{}); got != notifyOSC777 {
		t.Fatalf("expected fallback -> OSC 777, got %v", got)
	}

	// Sanitization prevents control/escape/semicolon injection
	dirty := "bad\x1b]52;c;evil\x07\x9btitle;with\nnewline"
	clean := sanitizeNotifyText(dirty, 80)
	if strings.ContainsAny(clean, "\x1b\x07\n;") || strings.ContainsRune(clean, 0x9b) {
		t.Fatalf("sanitizeNotifyText leaked control or delimiter chars: %q", clean)
	}

	// Encoding & multiplexer passthrough
	osc99 := encodeDesktopNotification(notifyOSC99, "dodo", "Need approval", clipboard.MultiplexerNone)
	if !strings.Contains(osc99, "\x1b]99;i=dodo:d=0:p=title;dodo\x1b\\") || !strings.Contains(osc99, "\x1b]99;i=dodo:d=1:p=body;Need approval\x1b\\") {
		t.Fatalf("unexpected OSC 99 sequence: %q", osc99)
	}
	osc9Tmux := encodeDesktopNotification(notifyOSC9, "dodo", "Ready", clipboard.MultiplexerTmux)
	if !strings.HasPrefix(osc9Tmux, "\x1bPtmux;\x1b\x1b]9;dodo: Ready\x07\x1b\\") {
		t.Fatalf("unexpected tmux-wrapped OSC 9 sequence: %q", osc9Tmux)
	}
	osc777Screen := encodeDesktopNotification(notifyOSC777, "dodo", "Done", clipboard.MultiplexerScreen)
	if osc777Screen != "\x1bP\x1b]777;notify;dodo;Done\x07\x1b\\" {
		t.Fatalf("unexpected screen-wrapped OSC 777 sequence: %q", osc777Screen)
	}
	// Verify long GNU screen notification chunks bodies to <=252 bytes without inner ST (\x1b\\).
	longScreen := encodeDesktopNotification(notifyOSC99, "dodo · very-long-workspace-title", strings.Repeat("A", 180), clipboard.MultiplexerScreen)
	chunks := strings.Split(longScreen, "\x1b\\")
	if len(chunks) < 3 { // at least 2 DCS chunks + trailing empty
		t.Fatalf("expected long GNU screen notification split into multiple DCS chunks, got %d chunks: %q", len(chunks)-1, longScreen)
	}
	for i, ch := range chunks[:len(chunks)-1] {
		if !strings.HasPrefix(ch, "\x1bP") {
			t.Fatalf("chunk %d missing DCS prefix: %q", i, ch)
		}
		body := ch[2:]
		if len(body) > screenNotifyDCSChunkSize {
			t.Fatalf("chunk %d body len=%d exceeds GNU screen limit %d", i, len(body), screenNotifyDCSChunkSize)
		}
		if strings.Contains(body, "\x1b\\") {
			t.Fatalf("chunk %d contains inner ST that would terminate DCS early: %q", i, body)
		}
		if strings.HasSuffix(body, "\x1b") {
			t.Fatalf("chunk %d ends with bare ESC byte before DCS terminator: %q", i, body)
		}
	}
	// Explicit boundary test: payload with ESC at index 251 (last byte of a 252-byte chunk)
	// must step back by 1 byte so the chunk does not end with bare \x1b before \x1b\\.
	escAtBoundary := strings.Repeat("X", screenNotifyDCSChunkSize-1) + "\x1b]9;tail\x07"
	wrappedBoundary := wrapMultiplexerPassthrough(escAtBoundary, clipboard.MultiplexerScreen)
	bChunks := strings.Split(wrappedBoundary, "\x1b\\")
	for i, ch := range bChunks[:len(bChunks)-1] {
		body := strings.TrimPrefix(ch, "\x1bP")
		if strings.HasSuffix(body, "\x1b") {
			t.Fatalf("boundary chunk %d ended on bare ESC: %q", i, body)
		}
	}

	// Mode policy: off vs auto vs always + cooldown
	app, _, _, _ := newTestApp(t, 120, 32)
	var out bytes.Buffer
	app.notifyWriter = &out

	ws := app.mgr.ActiveWorkspace()
	paneA := ws.ActivePane()
	tp, err := app.mgr.SplitActive(core.SplitHorizontal, core.PaneTerminal)
	if err != nil || tp == nil {
		t.Fatalf("expected split terminal pane: %v", err)
	}
	// Focus paneA (termFocused=true) so tp is unfocused.
	app.mgr.FocusPane(paneA.ID)
	app.SyncFocusWithActivePane()
	app.Draw()

	// Mode "off" suppresses all notifications.
	app.cfg.DesktopNotifications = "off"
	tp.SetExternalAgent(&core.ExternalAgentStatus{Agent: "claude", State: "permission", Message: "Approve"})
	app.Draw()
	if out.Len() != 0 {
		t.Fatalf("expected desktopNotifications=off to emit nothing, got %q", out.String())
	}

	// Mode "auto" emits on unfocused pane permission transition.
	app.cfg.DesktopNotifications = "auto"
	tp.SetExternalAgent(&core.ExternalAgentStatus{Agent: "claude", State: "running"})
	app.Draw()
	out.Reset()
	tp.SetExternalAgent(&core.ExternalAgentStatus{Agent: "claude", State: "permission", Message: "Approve edit"})
	app.Draw()
	if out.Len() == 0 || !strings.Contains(out.String(), "Approve edit") {
		t.Fatalf("expected desktopNotifications=auto to notify on unfocused permission, got %q", out.String())
	}

	// Cooldown blocks rapid duplicate notifications on same pane within 3s.
	out.Reset()
	tp.SetExternalAgent(&core.ExternalAgentStatus{Agent: "claude", State: "error", Message: "Burst error"})
	app.Draw()
	if out.Len() != 0 {
		t.Fatalf("expected per-pane cooldown to suppress rapid burst notification, got %q", out.String())
	}

	// Mode "auto" suppresses notification when the target pane IS focused & terminal IS focused.
	app.attention.lastNotifyAt[tp.ID] = time.Now().Add(-10 * time.Second)
	app.mgr.FocusPane(tp.ID)
	app.SyncFocusWithActivePane()
	tp.SetExternalAgent(&core.ExternalAgentStatus{Agent: "claude", State: "running"})
	app.Draw()
	out.Reset()
	tp.SetExternalAgent(&core.ExternalAgentStatus{Agent: "claude", State: "permission", Message: "Focused perm"})
	app.Draw()
	if out.Len() != 0 {
		t.Fatalf("expected desktopNotifications=auto to suppress focused pane alert, got %q", out.String())
	}

	// Mode "always" emits even when the target pane is focused.
	app.cfg.DesktopNotifications = "always"
	app.attention.lastNotifyAt[tp.ID] = time.Now().Add(-10 * time.Second)
	tp.SetExternalAgent(&core.ExternalAgentStatus{Agent: "claude", State: "running"})
	app.Draw()
	out.Reset()
	tp.SetExternalAgent(&core.ExternalAgentStatus{Agent: "claude", State: "permission", Message: "Always perm"})
	app.Draw()
	if out.Len() == 0 || !strings.Contains(out.String(), "Always perm") {
		t.Fatalf("expected desktopNotifications=always to notify even when focused, got %q", out.String())
	}
}

func TestFullUIASCIIModeZeroUnicodeLeaks(t *testing.T) {
	app, scr, mt, dir := newTestApp(t, 140, 36)
	app.ascii = true

	// Prepare sample files, diff, inbox, multi-tab workspace, and external agent badge.
	sampleFile := filepath.Join(dir, "main.go")
	if err := os.WriteFile(sampleFile, []byte("package main\nfunc main() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ws := app.mgr.ActiveWorkspace()
	ws.Review.RecordAgentWrite(sampleFile, "package main\nfunc old() {}\n", true, "package main\nfunc main() {}\n", "dodo")
	ws.Files.RefreshTree(context.Background())
	ws.Files.OpenFile(context.Background(), sampleFile)
	app.mgr.PostInbox(inbox.Message{
		From:  "claude",
		To:    "dodo",
		Kind:  "message",
		Title: "Ready for review",
		Body:  "Please check main.go",
	})
	app.newWorkspaceTab()
	app.ToastWithLevel(ToastWarn, "Pane hidden — still running (Ctrl+K → Restore Hidden Pane)", 5*time.Second)

	assertNoNonASCII := func(label string) {
		t.Helper()
		w, h := scr.Size()
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				ch, _, _ := scr.Get(x, y)
				for _, r := range ch {
					if r > 127 {
						t.Fatalf("[%s] non-ASCII rune %q (U+%04X) leaked at (%d,%d) in ASCII mode:\n%s",
							label, string(r), r, x, y, screenText(scr))
					}
				}
			}
		}
	}

	// 1. Default workbench + expanded sidebar + Toast
	app.sidebarExpanded[ws.ID] = true
	app.Draw()
	assertNoNonASCII("workbench-wide")

	// 2. Diff pane
	app.mgr.FocusKind(core.PaneDiff)
	app.SyncFocusWithActivePane()
	app.Draw()
	assertNoNonASCII("diff-pane")

	// 3. Files pane
	app.mgr.FocusKind(core.PaneFiles)
	app.SyncFocusWithActivePane()
	app.Draw()
	assertNoNonASCII("files-pane")

	// 4. Terminal pane with external agent badge
	tp := app.mgr.FocusKind(core.PaneTerminal)
	tp.SetExternalAgent(&core.ExternalAgentStatus{Agent: "claude", State: "permission", Tool: "Bash", Message: "Approve"})
	app.SyncFocusWithActivePane()
	app.Draw()
	assertNoNonASCII("terminal-pane")

	// 5. Settings pane (root + General + inline edit)
	cp := app.mgr.FocusKind(core.PaneConfig)
	app.initConfigPane(cp)
	app.SyncFocusWithActivePane()
	app.Draw()
	assertNoNonASCII("settings-root")
	cv := app.configView(cp.ID)
	cv.push(configPageFrame{kind: configPageGeneral})
	app.Draw()
	assertNoNonASCII("settings-general")

	// 6. Inbox pane
	app.openInboxPane()
	app.Draw()
	assertNoNonASCII("inbox-pane")

	// 7. Command Palette modal
	app.openCommandPalette()
	app.Draw()
	assertNoNonASCII("command-palette-modal")
	app.dismissAllModals()

	// 8. Toast History modal
	app.openToastHistoryModal()
	app.Draw()
	assertNoNonASCII("toast-history-modal")
	app.dismissAllModals()

	// 9. Narrow & tiny screens
	mt.SetSize(vt.Coord{X: 40, Y: 16})
	scr.Sync()
	app.Draw()
	assertNoNonASCII("narrow-40x16")

	mt.SetSize(vt.Coord{X: 24, Y: 6})
	scr.Sync()
	app.Draw()
	assertNoNonASCII("tiny-24x6")

	// Prevent unused import if terminal package is only used for helper verification
	_ = terminal.DefaultShell
}

func TestPRRowCacheIsolatedPerDiffPane(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 140, 32)
	ws := app.mgr.ActiveWorkspace()
	app.mgr.SetWorkspaceBranch(ws.ID, "feat/pr-cache")

	st := app.prStateFor(ws.Root)
	openLC := st.listFor(gitservice.PRStateOpen)
	openLC.fetched = true
	openLC.items = []gitservice.PRSummary{
		{Number: 10, Title: "First PR", State: "OPEN", HeadRef: "feat/pr-cache", Author: "alice"},
		{Number: 20, Title: "Second PR", State: "OPEN", HeadRef: "feat/other", Author: "bob"},
	}
	st.details[prKey(0, "feat/pr-cache")] = &prDetail{seq: 1, pr: &gitservice.PullRequest{Number: 10, Title: "First PR", State: "OPEN"}}
	st.details[prKey(10, "feat/pr-cache")] = &prDetail{seq: 2, pr: &gitservice.PullRequest{Number: 10, Title: "First PR", State: "OPEN"}}
	st.details[prKey(20, "feat/pr-cache")] = &prDetail{seq: 3, pr: &gitservice.PullRequest{Number: 20, Title: "Second PR", State: "OPEN"}}

	p1 := app.mgr.FocusKind(core.PaneDiff)
	p2, err := app.mgr.SplitActive(core.SplitHorizontal, core.PaneDiff)
	if err != nil || p2 == nil {
		t.Fatalf("SplitActive PaneDiff failed: %v", err)
	}
	v1 := app.diffView(p1.ID)
	v2 := app.diffView(p2.ID)
	v1.tab = gitTabPRs
	v2.tab = gitTabPRs
	app.Draw()

	if !v1.prRowsCacheValid || !v2.prRowsCacheValid {
		t.Fatalf("expected independent valid PR row caches for both diff panes: v1=%v v2=%v", v1.prRowsCacheValid, v2.prRowsCacheValid)
	}

	// Click "#20" inside pane 2 -> must update v2.prNumber ONLY (not v1.prNumber!).
	clickX, clickY := -1, -1
	for y := p2.Rect.Y + 1; y < p2.Rect.Y+p2.Rect.H-1; y++ {
		var row strings.Builder
		for x := p2.Rect.X; x < p2.Rect.X+p2.Rect.W; x++ {
			ch, _, _ := scr.Get(x, y)
			if ch == "" {
				ch = " "
			}
			row.WriteString(ch)
		}
		if idx := strings.Index(row.String(), "#20"); idx >= 0 {
			clickX = p2.Rect.X + displayWidth(row.String()[:idx]) + 1
			clickY = y
			break
		}
	}
	if clickX < 0 {
		t.Fatalf("could not find #20 in pane 2:\n%s", screenText(scr))
	}
	app.HandleEvent(tcell.NewEventMouse(clickX, clickY, tcell.Button1, tcell.ModNone))
	app.HandleEvent(tcell.NewEventMouse(clickX, clickY, tcell.ButtonNone, tcell.ModNone))
	app.Draw()

	if v2.prNumber != 20 {
		t.Fatalf("expected pane 2 prNumber=20 after click, got %d", v2.prNumber)
	}
	if v1.prNumber != 0 {
		t.Fatalf("pane 1 prNumber was corrupted by pane 2 click: got %d, want 0", v1.prNumber)
	}
}

func TestEventFocusTrueReturnsDirtyAndClearsUnreadDone(t *testing.T) {
	app, _, _, _ := newTestApp(t, 120, 32)
	tp := app.mgr.FocusKind(core.PaneTerminal)
	app.SyncFocusWithActivePane()
	app.Draw()

	// Unfocus terminal, transition running -> completed -> pane gets AttentionDone.
	app.HandleEvent(tcell.NewEventFocus(false))
	tp.SetExternalAgent(&core.ExternalAgentStatus{Agent: "claude", State: "running"})
	app.Draw()
	tp.SetExternalAgent(&core.ExternalAgentStatus{Agent: "claude", State: "completed"})
	app.Draw()
	if got := app.paneAttentionFor(tp.ID); got != AttentionDone {
		t.Fatalf("expected AttentionDone while terminal unfocused, got %v", got)
	}

	// Returning terminal focus must report dirty=true so Draw() clears AttentionDone immediately.
	if dirty := app.HandleEvent(tcell.NewEventFocus(true)); !dirty {
		t.Fatal("expected EventFocus(true) to return dirty=true while unreadDone exists")
	}
	app.Draw()
	if got := app.paneAttentionFor(tp.ID); got != AttentionNone {
		t.Fatalf("expected AttentionDone cleared immediately on focus return, got %v", got)
	}
}

func TestWrappedFilesCursorStaysVisibleAndHorizScrollBounded(t *testing.T) {
	app, scr, _, dir := newTestApp(t, 90, 14)
	ws := app.mgr.ActiveWorkspace()
	fp := app.mgr.FocusKind(core.PaneFiles)
	app.SyncFocusWithActivePane()

	// Build a file whose first 2 lines are very long (each wrapping into ~6 visual rows)
	// followed by 8 short lines.
	p := filepath.Join(dir, "wrap.txt")
	var b strings.Builder
	b.WriteString("L0_" + strings.Repeat("abcdef", 40) + "\n")
	b.WriteString("L1_" + strings.Repeat("ghijkl", 40) + "\n")
	for i := 2; i < 10; i++ {
		fmt.Fprintf(&b, "SHORT_LINE_%d\n", i)
	}
	if err := os.WriteFile(p, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	fc := paneFilesCtrl(ws, fp)
	if err := fc.OpenFile(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	fv := app.filesView(fp.ID)
	fv.focusTree = false
	app.Draw()

	// Unwrapped: pressing L repeatedly must clamp at maxHorizScroll (never unbounded).
	for i := 0; i < 100; i++ {
		app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "L", tcell.ModNone))
	}
	if fv.horizScroll > fv.maxHorizScroll {
		t.Fatalf("expected horizScroll (%d) bounded by maxHorizScroll (%d)", fv.horizScroll, fv.maxHorizScroll)
	}

	// Enable soft-wrap and step down to line 3 -> codeScroll must advance past long wrapped lines
	// so SHORT_LINE_3 is actually visible on screen.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "w", tcell.ModNone))
	for i := 0; i < 3; i++ {
		app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "j", tcell.ModNone))
	}
	app.Draw()
	if !strings.Contains(screenText(scr), "SHORT_LINE_3") {
		t.Fatalf("expected wrapped cursor line SHORT_LINE_3 scrolled into view:\n%s", screenText(scr))
	}
}

func TestSingleLineInputWideCharUnderCursorNotSplitByOverflowMarker(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 40, 12)
	// "abcd中ef": width = 4 + 2 + 2 = 8; viewport width = 6 so "abcd中" fills cols [0..5]
	// with cursor on '中' at col 4 == width-2, and "ef" overflows to the right.
	ti := TextInput{runes: []rune("abcd中ef"), cursor: 4, scrollX: 0}
	scr.Clear()
	ti.Render(app, 2, 2, 6, app.styles.Base, app.styles.Muted, "", false)
	scr.Show()

	ch, _, _ := scr.Get(2+4, 2)
	if ch != "中" {
		t.Fatalf("expected wide char '中' under cursor intact at col 4, got %q", ch)
	}
	rightCh, _, _ := scr.Get(2+5, 2)
	if rightCh == "›" || rightCh == ">" {
		t.Fatalf("wide char under cursor must not be split by overflow marker, got %q at col 5", rightCh)
	}

	// When viewport width = 5, cursor on 2-cell '中' at col 4 must pan scrollX so '中' renders intact.
	tiNarrow := TextInput{runes: []rune("abcd中ef"), cursor: 4, scrollX: 0}
	scr.Clear()
	cx := tiNarrow.Render(app, 2, 4, 5, app.styles.Base, app.styles.Muted, "", false)
	scr.Show()
	narrowCh, _, _ := scr.Get(cx, 4)
	if narrowCh != "中" {
		t.Fatalf("expected wide char '中' intact at cursor column %d when width=5, got %q", cx, narrowCh)
	}
}

func TestDrawPlanStripHighlightsCompletedAndActiveSteps(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 60, 14)

	// 1. Mid-turn progress: completed step 1 lit up in Success, active step 2 animated in Accent, pending steps in Muted.
	scr.Clear()
	app.animFrame = 0
	snap := core.AgentSnapshot{
		TurnActive: true,
		Plan: []acp.PlanEntry{
			{Content: "Inspect codebase", Status: "completed"},
			{Content: "Implement fix", Status: "in_progress"},
			{Content: "Run tests", Status: "pending"},
			{Content: "Summarize", Status: "pending"},
		},
	}
	app.drawPlanStrip(core.Rect{X: 0, Y: 0, W: 50, H: 5}, snap)
	scr.Show()

	got := screenText(scr)
	if !strings.Contains(got, "Progress   1/4") {
		t.Fatalf("expected Progress 1/4 header, got:\n%s", got)
	}
	if !strings.Contains(got, "✓ Inspect codebase") {
		t.Fatalf("expected completed step lit up with ✓, got:\n%s", got)
	}
	if !strings.Contains(got, spinnerGlyph(0, app.ascii)+" Implement fix") {
		t.Fatalf("expected active step rendered with live spinner, got:\n%s", got)
	}
	if !strings.Contains(got, "○ Run tests") {
		t.Fatalf("expected pending step rendered with ○, got:\n%s", got)
	}
	// Verify completed checkmark cell uses Success foreground color.
	ch, st, _ := scr.Get(1, 1)
	if ch != "✓" || st.GetForeground() != app.palette.Success {
		t.Fatalf("expected completed checkmark in Success color, got ch=%q fg=%v want=%v", ch, st.GetForeground(), app.palette.Success)
	}

	// 2. Fallback when no step is in_progress: window must scroll to keep upcoming pending step visible.
	scr.Clear()
	snapNoActive := core.AgentSnapshot{
		TurnActive: false,
		Plan: []acp.PlanEntry{
			{Content: "Step 1", Status: "completed"},
			{Content: "Step 2", Status: "completed"},
			{Content: "Step 3", Status: "completed"},
			{Content: "Step 4", Status: "pending"},
			{Content: "Step 5", Status: "pending"},
		},
	}
	app.drawPlanStrip(core.Rect{X: 0, Y: 0, W: 50, H: 4}, snapNoActive)
	scr.Show()
	gotNoActive := screenText(scr)
	if !strings.Contains(gotNoActive, "○ Step 4") {
		t.Fatalf("expected upcoming pending Step 4 scrolled into view when no step is in_progress:\n%s", gotNoActive)
	}

	// 3. All completed collapses cleanly to single summary line.
	scr.Clear()
	snapDone := core.AgentSnapshot{
		TurnActive: false,
		Plan: []acp.PlanEntry{
			{Content: "Step 1", Status: "completed"},
			{Content: "Step 2", Status: "completed"},
		},
	}
	app.drawPlanStrip(core.Rect{X: 0, Y: 0, W: 50, H: 1}, snapDone)
	scr.Show()
	if !strings.Contains(screenText(scr), "✓ Progress  2/2 completed") {
		t.Fatalf("expected collapsed completed summary, got:\n%s", screenText(scr))
	}

	// 4. Narrow rect and multiline step content must render safely on one line without panicking.
	scr.Clear()
	snapWeird := core.AgentSnapshot{
		TurnActive: false,
		Plan: []acp.PlanEntry{
			{Content: "First\nline", Status: "in_progress"},
		},
	}
	app.drawPlanStrip(core.Rect{X: 0, Y: 0, W: 2, H: 2}, snapWeird)
	app.drawPlanStrip(core.Rect{X: 0, Y: 2, W: 30, H: 2}, snapWeird)
	scr.Show()
	if !strings.Contains(screenText(scr), "▸ First line") {
		t.Fatalf("expected multiline plan content collapsed to single line, got:\n%s", screenText(scr))
	}
}
