package tui

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"dodo/internal/core"
	gitservice "dodo/internal/git"
	"github.com/gdamore/tcell/v3"
)

func TestGitWorkbenchTabsPRStateFilterDiffAndSendToAgent(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 150, 42)
	ws := app.mgr.ActiveWorkspace()
	app.mgr.SetWorkspaceBranch(ws.ID, "feat/wb")

	st := app.prStateFor(ws.Root)
	openLC := st.listFor(gitservice.PRStateOpen)
	openLC.fetched = true
	openLC.items = []gitservice.PRSummary{
		{Number: 101, Title: "Open feature PR", State: "OPEN", HeadRef: "feat/wb", BaseRef: "main", Author: "alice"},
	}
	mergedLC := st.listFor(gitservice.PRStateMerged)
	mergedLC.fetched = true
	mergedLC.items = []gitservice.PRSummary{
		{Number: 88, Title: "Merged perf PR", State: "MERGED", HeadRef: "perf/render", BaseRef: "main", Author: "bob", MergedAt: "2026-12-01T10:00:00Z"},
	}
	closedLC := st.listFor(gitservice.PRStateClosed)
	closedLC.fetched = true
	closedLC.items = []gitservice.PRSummary{
		{Number: 77, Title: "Closed experiment", State: "CLOSED", HeadRef: "exp/old", BaseRef: "main", Author: "carol"},
	}

	st.details[prKey(0, "feat/wb")] = &prDetail{pr: &gitservice.PullRequest{
		Number: 101, Title: "Open feature PR", State: "OPEN", Author: "alice",
		HeadRef: "feat/wb", BaseRef: "main", Additions: 12, Deletions: 3, ChangedFiles: 1,
		Body: "## Summary\nAdds **Git Workbench**.", URL: "https://github.com/o/r/pull/101",
		CommentList: []gitservice.PRComment{{Author: "reviewer", Body: "Looks great!", CreatedAt: "2026-12-02T10:00:00Z"}},
	}}
	st.details[prKey(88, "")] = &prDetail{pr: &gitservice.PullRequest{
		Number: 88, Title: "Merged perf PR", State: "MERGED", Author: "bob",
		HeadRef: "perf/render", BaseRef: "main", MergedAt: "2026-12-01T10:00:00Z",
		Body: "Merged optimization.", URL: "https://github.com/o/r/pull/88",
	}}
	st.diffs[101] = &prDiffCache{
		files: gitservice.ParseUnifiedDiff("diff --git a/main.go b/main.go\n--- a/main.go\n+++ b/main.go\n@@ -1,2 +1,3 @@\n package main\n+func workbench() {}\n"),
	}

	// Open Diff/Git workbench and jump to PRs via '3'.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "d", tcell.ModAlt))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "3", tcell.ModNone))
	app.Draw()

	p := ws.FindPaneByKind(core.PaneDiff)
	v := app.diffView(p.ID)
	if v.tab != gitTabPRs {
		t.Fatalf("expected PRs tab, got %v", v.tab)
	}
	txt := screenText(scr)
	for _, want := range []string{"Changes", "History", "PR #101", "Issues", "OPEN PULL REQUESTS (1)", "Open feature PR", "Looks great!", "COMMENTS (1)"} {
		if !strings.Contains(txt, want) {
			t.Fatalf("PR Open view missing %q:\n%s", want, txt)
		}
	}

	// Toggle PR Diff view with 'd' on PR #101 and confirm row cache populates.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "d", tcell.ModNone))
	app.Draw()
	if !v.prShowDiff {
		t.Fatal("d should toggle PR diff sub-view")
	}
	diffTxt := screenText(scr)
	if !strings.Contains(diffTxt, "PR #101 CHANGED FILES (1)") || !strings.Contains(diffTxt, "func workbench()") {
		t.Fatalf("PR diff sub-view not rendered:\n%s", diffTxt)
	}
	if len(st.diffs[101].rowCache) != 1 {
		t.Fatalf("expected PR diff rowCache populated, got %d entries", len(st.diffs[101].rowCache))
	}

	// Cycle state filter with 'f' -> Merged PRs auto-selects #88 and exits diff view!
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "f", tcell.ModNone))
	app.Draw()
	if v.prState != gitservice.PRStateMerged || v.prNumber != 88 || v.prShowDiff {
		t.Fatalf("expected merged auto-select #88: state=%q num=%d showDiff=%v", v.prState, v.prNumber, v.prShowDiff)
	}
	txt = screenText(scr)
	if !strings.Contains(txt, "MERGED PULL REQUESTS (1)") || !strings.Contains(txt, "Merged perf PR") || !strings.Contains(txt, "Merged optimization.") {
		t.Fatalf("Merged PR list/detail not rendered:\n%s", txt)
	}

	// Cycle again -> Closed PRs!
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "f", tcell.ModNone))
	app.Draw()
	if v.prState != gitservice.PRStateClosed {
		t.Fatalf("expected prState=closed, got %q", v.prState)
	}
	if !strings.Contains(screenText(scr), "Closed experiment") {
		t.Fatalf("Closed PR list not rendered:\n%s", screenText(scr))
	}

	// Return to current branch PR (#101) via 'c' and Send PR to Agent ('A').
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "c", tcell.ModNone))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "A", tcell.ModNone))
	if app.focus != FocusAgentInput {
		t.Fatalf("expected FocusAgentInput after Send to Agent, got %v", app.focus)
	}
	agPane := ws.FindPaneByKind(core.PaneAgent)
	if agPane == nil {
		t.Fatal("missing agent pane")
	}
	if got := string(app.agentView(agPane.ID).input); !strings.Contains(got, "#101") || !strings.Contains(got, "Open feature PR") {
		t.Fatalf("Agent composer not prefilled with PR context: %q", got)
	}
}

func TestGitWorkbenchIssuesTabLifecycleAndSendToAgent(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 150, 42)
	ws := app.mgr.ActiveWorkspace()

	ist := app.issueStateFor(ws.Root)
	openLC := ist.listFor(gitservice.IssueStateOpen)
	openLC.fetched = true
	openLC.items = []gitservice.IssueSummary{
		{Number: 15, Title: "Support merged PRs and Issues", State: "OPEN", Author: "alice", Labels: []gitservice.IssueLabel{{Name: "enhancement"}}, Comments: 1},
	}
	closedLC := ist.listFor(gitservice.IssueStateClosed)
	closedLC.fetched = true
	closedLC.items = []gitservice.IssueSummary{
		{Number: 3, Title: "Old fixed bug", State: "CLOSED", StateReason: "COMPLETED", Author: "bob"},
	}
	ist.details[15] = &issueDetail{issue: &gitservice.Issue{
		Number: 15, Title: "Support merged PRs and Issues", State: "OPEN", Author: "alice",
		URL: "https://github.com/o/r/issues/15", Milestone: "v0.3",
		Labels:    []gitservice.IssueLabel{{Name: "enhancement"}},
		Assignees: []string{"alice"},
		Body:      "We want a complete Git workbench.",
		Comments:  []gitservice.IssueComment{{Author: "carol", Body: "+1 please add comments thread", CreatedAt: "2026-12-03T12:00:00Z"}},
	}}

	// Open Diff pane and press 'i' (or '4') to enter Issues tab.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "d", tcell.ModAlt))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "i", tcell.ModNone))
	app.Draw()

	p := ws.FindPaneByKind(core.PaneDiff)
	v := app.diffView(p.ID)
	if v.tab != gitTabIssues {
		t.Fatalf("expected Issues tab, got %v", v.tab)
	}
	txt := screenText(scr)
	for _, want := range []string{"OPEN ISSUES (1)", "#15  Support merged PRs and Issues", "[enhancement]", "Milestone: v0.3", "We want a complete Git workbench.", "+1 please add comments thread"} {
		if !strings.Contains(txt, want) {
			t.Fatalf("Issues view missing %q:\n%s", want, txt)
		}
	}

	// Switch to Closed issues with 'f'.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "f", tcell.ModNone))
	app.Draw()
	if v.issueState != gitservice.IssueStateClosed {
		t.Fatalf("expected issueState=closed, got %q", v.issueState)
	}
	if !strings.Contains(screenText(scr), "Old fixed bug") {
		t.Fatalf("Closed issues list not rendered:\n%s", screenText(scr))
	}

	// Select #15 again and send to Agent ('A').
	app.selectIssue(ws, v, 15)
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "A", tcell.ModNone))
	agPane := ws.FindPaneByKind(core.PaneAgent)
	if got := string(app.agentView(agPane.ID).input); !strings.Contains(got, "Issue #15") || !strings.Contains(got, "Support merged PRs and Issues") {
		t.Fatalf("Agent composer not prefilled with issue context: %q", got)
	}
}

func TestGitWorkbenchHistoryAndChangesRealRepo(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	app, scr, _, dir := newTestApp(t, 150, 42)
	gitT(t, dir, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "app.go"), []byte("package main\n\nfunc main() {}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	gitT(t, dir, "add", ".")
	gitT(t, dir, "commit", "-qm", "initial commit")

	// Modify file locally to exercise Changes tab + Git status badges + filter + Undo Accept.
	if err := os.WriteFile(filepath.Join(dir, "app.go"), []byte("package main\n\nfunc main() { println(\"hi\") }\n"), 0644); err != nil {
		t.Fatal(err)
	}
	ws := app.mgr.ActiveWorkspace()
	if err := ws.Review.RefreshFromGit(context.Background()); err != nil {
		t.Fatal(err)
	}

	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "d", tcell.ModAlt))
	app.Draw()
	txt := screenText(scr)
	if !strings.Contains(txt, "app.go") || !strings.Contains(txt, "Commit") || !strings.Contains(txt, "Staged 0") {
		t.Fatalf("Changes toolbar/list missing expected content:\n%s", txt)
	}

	// Open History tab ('2') and verify commits load and render.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "2", tcell.ModNone))
	drainPosts(t, app)
	app.Draw()
	p := ws.FindPaneByKind(core.PaneDiff)
	v := app.diffView(p.ID)
	if v.tab != gitTabHistory {
		t.Fatalf("expected History tab, got %v", v.tab)
	}
	if !strings.Contains(screenText(scr), "initial commit") {
		t.Fatalf("History commits not rendered:\n%s", screenText(scr))
	}

	// Switch to Branches sub-tab ('b') and verify main branch renders.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "b", tcell.ModNone))
	drainPosts(t, app)
	app.Draw()
	if v.histSub != historySubBranches || !strings.Contains(screenText(scr), "main") {
		t.Fatalf("Branches sub-tab not rendered:\n%s", screenText(scr))
	}
}

func TestFormModalValidationNavigationAndSubmit(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 120, 36)
	var gotTitle, gotBody, gotMethod string
	var gotDraft bool

	app.openFormModal(&FormModal{
		Title:       "Test PR Form",
		SubmitLabel: "Create",
		Fields: []FormField{
			newTextField("title", "Title", "enter title", "", true),
			newMultilineField("body", "Body", "enter body", "", false),
			newSelectField("method", "Method", []string{"squash", "merge", "rebase"}, 0),
			newToggleField("draft", "Draft", false),
		},
		OnSubmit: func(values map[string]string, bools map[string]bool) error {
			gotTitle = values["title"]
			gotBody = values["body"]
			gotMethod = values["method"]
			gotDraft = bools["draft"]
			return nil
		},
	})

	// Submitting while required title is empty shows error and keeps modal open.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "s", tcell.ModCtrl))
	if app.formModal == nil || app.formModal.errMsg == "" {
		t.Fatal("expected required field validation error")
	}

	// Type title, Tab to multiline body, type two lines, Tab to select -> right ("merge"), Tab to toggle -> space (true).
	for _, r := range "Fix bug" {
		app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, string(r), tcell.ModNone))
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyTab, "", tcell.ModNone))
	for _, r := range "line1" {
		app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, string(r), tcell.ModNone))
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	for _, r := range "line2" {
		app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, string(r), tcell.ModNone))
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyTab, "", tcell.ModNone))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRight, "", tcell.ModNone))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyTab, "", tcell.ModNone))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, " ", tcell.ModNone))
	app.Draw()
	if !strings.Contains(screenText(scr), "Test PR Form") || !strings.Contains(screenText(scr), "[x] Draft") {
		t.Fatalf("FormModal not rendered properly:\n%s", screenText(scr))
	}
	// Mouse hover/release inside FormModal must not request a redraw.
	if dirty := app.HandleEvent(tcell.NewEventMouse(10, 10, tcell.ButtonNone, tcell.ModNone)); dirty {
		t.Fatal("mouse hover without button press should not mark dirty")
	}

	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "s", tcell.ModCtrl))
	if app.formModal != nil {
		t.Fatalf("expected FormModal to close on submit, err=%q", app.formModal.errMsg)
	}
	if gotTitle != "Fix bug" || gotBody != "line1\nline2" || gotMethod != "merge" || !gotDraft {
		t.Fatalf("unexpected form values: title=%q body=%q method=%q draft=%v", gotTitle, gotBody, gotMethod, gotDraft)
	}
}

func TestGitWorkbenchChangesStageUndoAcceptFilterAndASCII(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	app, scr, _, dir := newTestApp(t, 180, 40)
	gitT(t, dir, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "alpha.go"), []byte("package main\n\nfunc a() int { return 1 }\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "beta.go"), []byte("package main\n\nfunc b() int { return 2 }\n"), 0644); err != nil {
		t.Fatal(err)
	}
	gitT(t, dir, "add", ".")
	gitT(t, dir, "commit", "-qm", "init")

	if err := os.WriteFile(filepath.Join(dir, "alpha.go"), []byte("package main\n\nfunc a() int { return 42 }\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "beta.go"), []byte("package main\n\nfunc b() int { return 99 }\n"), 0644); err != nil {
		t.Fatal(err)
	}
	ws := app.mgr.ActiveWorkspace()
	if err := ws.Review.RefreshFromGit(context.Background()); err != nil {
		t.Fatal(err)
	}

	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "d", tcell.ModAlt))
	app.Draw()

	// Filter to beta.go using '/'.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "/", tcell.ModNone))
	for _, r := range "beta" {
		app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, string(r), tcell.ModNone))
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	app.Draw()
	if !strings.Contains(screenText(scr), "beta.go") {
		t.Fatalf("filtered file beta.go not visible:\n%s", screenText(scr))
	}

	// Stage beta.go with 's'.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "s", tcell.ModNone))
	drainPosts(t, app)
	if gf, ok := ws.Review.GitFileStatus("beta.go"); !ok || !gf.Staged() {
		t.Fatalf("expected beta.go to be staged, got %+v ok=%v", gf, ok)
	}

	// Pressing 'x' on a staged-only file must warn instead of opening a no-op discard modal.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "x", tcell.ModNone))
	if app.modal != nil {
		t.Fatal("expected staged-only discard to toast instead of opening confirm modal")
	}
	if !strings.Contains(app.toast, "unstage") {
		t.Fatalf("expected unstage hint toast, got %q", app.toast)
	}

	// Modifier chords like Alt+c must NOT trigger bare-rune Commit modal.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "c", tcell.ModAlt))
	if app.formModal != nil {
		t.Fatal("Alt+c should not trigger bare 'c' Commit modal")
	}

	// Clear filter with Esc, test ASCII mode rendering across PRs and Issues tabs.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone))
	app.ascii = true
	p := ws.FindPaneByKind(core.PaneDiff)
	v := app.diffView(p.ID)
	st := app.prStateFor(ws.Root)
	st.listFor(gitservice.PRStateOpen).fetched = true
	st.details[prKey(0, "main")] = &prDetail{}
	ist := app.issueStateFor(ws.Root)
	ist.listFor(gitservice.IssueStateOpen).fetched = true
	for _, tab := range []gitWorkbenchTab{gitTabChanges, gitTabPRs, gitTabIssues} {
		v.tab = tab
		app.Draw()
	}
}

func TestBottomBarBranchFollowsExternalGitSwitch(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	app, scr, _, dir := newTestApp(t, 140, 36)
	gitT(t, dir, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte("v1\n"), 0644); err != nil {
		t.Fatal(err)
	}
	gitT(t, dir, "add", ".")
	gitT(t, dir, "commit", "-qm", "init")

	ws := app.mgr.ActiveWorkspace()
	app.mgr.SetWorkspaceBranch(ws.ID, "main")
	app.Draw()
	lines := strings.Split(strings.TrimSuffix(screenText(scr), "\n"), "\n")
	if bottom := lines[len(lines)-1]; !strings.Contains(bottom, "⎇ main ▴") {
		t.Fatalf("expected initial bottom bar to show main, got: %s", bottom)
	}

	// Simulate an external or terminal `git checkout -b feat/live-follow`.
	gitT(t, dir, "checkout", "-q", "-b", "feat/live-follow")

	// Window focus gain triggers RefreshWorkspaceBranches and marks UI dirty.
	dirty := app.HandleEvent(tcell.NewEventFocus(true))
	if !dirty {
		t.Fatal("expected EventFocus(true) after branch change to return dirty=true")
	}
	if got := app.mgr.WorkspaceBranch(ws); got != "feat/live-follow" {
		t.Fatalf("workspace branch = %q, want feat/live-follow", got)
	}
	app.Draw()
	lines = strings.Split(strings.TrimSuffix(screenText(scr), "\n"), "\n")
	if bottom := lines[len(lines)-1]; !strings.Contains(bottom, "⎇ feat/live-follow ▴") {
		t.Fatalf("bottom bar did not follow switched branch: %s", bottom)
	}

	// Detached HEAD with longer abbreviated SHA (e.g. 10 chars from git rev-parse --short)
	// must NOT oscillate or trigger repeated refreshes on RefreshWorkspaceBranches.
	gitT(t, dir, "checkout", "-q", "--detach", "HEAD")
	_, fullOID, ok := gitservice.ReadHeadRef(dir)
	if !ok || len(fullOID) < 10 {
		t.Fatalf("expected detached fullOID, got (%q, %v)", fullOID, ok)
	}
	app.mgr.SetWorkspaceBranch(ws.ID, fullOID[:10])
	if changed := app.mgr.RefreshWorkspaceBranches(); changed {
		t.Fatalf("expected RefreshWorkspaceBranches to treat 10-char prefix of detached OID as unchanged")
	}
}

func TestPR29ReviewFixesFormModalDismissAndUTF8Truncate(t *testing.T) {
	app, _, _, _ := newTestApp(t, 120, 36)
	canceled := false
	app.openFormModal(&FormModal{
		Title:    "Test Form",
		Fields:   []FormField{newTextField("a", "A", "", "", false)},
		OnCancel: func() { canceled = true },
	})
	if app.formModal == nil {
		t.Fatal("expected formModal open")
	}
	app.dismissAllModals()
	if app.formModal != nil || !canceled {
		t.Fatalf("expected dismissAllModals to clear and cancel formModal, modal=%v canceled=%v", app.formModal, canceled)
	}

	// UTF-8 safe truncation never splits multi-byte runes.
	got := truncateRunes("你好世界测试", 3, "…")
	if got != "你好世…" {
		t.Fatalf("truncateRunes = %q, want 你好世…", got)
	}
}
