package git

import (
	"errors"
	"testing"
)

func TestParsePullRequest(t *testing.T) {
	data := []byte(`{"number":7,"title":"feat: x","state":"MERGED","url":"https://github.com/o/r/pull/7",
	"author":{"login":"alice"},"baseRefName":"main","headRefName":"feat/x","isDraft":false,
	"reviewDecision":"CHANGES_REQUESTED","mergeable":"MERGEABLE","additions":10,"deletions":2,"changedFiles":3,
	"body":"hello","createdAt":"2026-12-01T08:00:00Z","updatedAt":"2026-12-01T10:00:00Z","mergedAt":"2026-12-01T11:00:00Z",
	"labels":[{"name":"feature"}],"assignees":[{"login":"alice"}],
	"files":[{"path":"a.go","additions":8,"deletions":1}],
	"comments":[{"author":{"login":"dave"},"body":"Nice work","createdAt":"2026-12-01T09:00:00Z"},{}],
	"reviews":[{"author":{"login":"bob"},"state":"APPROVED","body":"LGTM"}],
	"statusCheckRollup":[
	  {"__typename":"CheckRun","name":"test","status":"COMPLETED","conclusion":"SUCCESS"},
	  {"__typename":"CheckRun","name":"lint","status":"IN_PROGRESS","conclusion":""},
	  {"__typename":"StatusContext","context":"ci/legacy","state":"FAILURE"}]}`)
	pr, err := parsePullRequest(data)
	if err != nil {
		t.Fatal(err)
	}
	if pr.Number != 7 || pr.State != "MERGED" || pr.MergedAt == "" || pr.Author != "alice" || pr.HeadRef != "feat/x" || pr.Comments != 2 || pr.ChangedFiles != 3 {
		t.Fatalf("unexpected PR: %+v", pr)
	}
	if len(pr.Labels) != 1 || pr.Labels[0] != "feature" || len(pr.Files) != 1 || pr.Files[0].Path != "a.go" {
		t.Fatalf("unexpected labels/files: %+v %+v", pr.Labels, pr.Files)
	}
	if len(pr.CommentList) != 2 || pr.CommentList[0].Author != "dave" || pr.CommentList[0].Body != "Nice work" {
		t.Fatalf("unexpected comments: %+v", pr.CommentList)
	}
	if len(pr.Reviews) != 1 || pr.Reviews[0].Author != "bob" || pr.Reviews[0].Body != "LGTM" {
		t.Fatalf("unexpected reviews: %+v", pr.Reviews)
	}
	want := []string{"pass", "pending", "fail"}
	if len(pr.Checks) != len(want) {
		t.Fatalf("checks: %+v", pr.Checks)
	}
	for i, c := range pr.Checks {
		if c.State() != want[i] {
			t.Fatalf("check %q state %q, want %q", c.Name, c.State(), want[i])
		}
	}
	if pr.Checks[2].Name != "ci/legacy" {
		t.Fatalf("status context name not used: %+v", pr.Checks[2])
	}
}

func TestParsePRList(t *testing.T) {
	list, err := parsePRList([]byte(`[
	  {"number":3,"title":"a","state":"OPEN","baseRefName":"main","headRefName":"b","author":{"login":"c"},"isDraft":false,"additions":4,"deletions":1,"changedFiles":2},
	  {"number":2,"title":"merged pr","state":"MERGED","baseRefName":"main","headRefName":"m","author":{"login":"d"},"mergedAt":"2026-12-01T10:00:00Z"}
	]`))
	if err != nil || len(list) != 2 || list[0].Number != 3 || list[0].BaseRef != "main" || list[0].Additions != 4 || list[1].State != "MERGED" || list[1].MergedAt == "" {
		t.Fatalf("list=%+v err=%v", list, err)
	}
	if _, err := parsePRList([]byte(`not json`)); err == nil {
		t.Fatal("expected parse error")
	}
	if NormalizePRState("merged") != PRStateMerged || NormalizePRState("closed") != PRStateClosed || NormalizePRState("all") != PRStateAll || NormalizePRState("") != PRStateOpen {
		t.Fatal("NormalizePRState failed")
	}
}

func TestPRWriteValidation(t *testing.T) {
	dir := t.TempDir()
	if _, err := CreatePullRequest(t.Context(), dir, CreatePROptions{}); err == nil {
		t.Fatal("expected empty title error")
	}
	if err := MergePullRequest(t.Context(), dir, 1, "bad", false); err == nil {
		t.Fatal("expected unknown merge method error")
	}
	if err := ReviewPullRequest(t.Context(), dir, 1, PRReviewRequestChanges, ""); err == nil {
		t.Fatal("expected body required error for request-changes")
	}
	if err := CommentPullRequest(t.Context(), dir, 1, " "); err == nil {
		t.Fatal("expected empty comment error")
	}
}

func TestTrimTruncatedDiffBytesUTF8AndLineBoundary(t *testing.T) {
	// Cut right inside a 3-byte Chinese rune on the second line.
	raw := "line1\n+中文测试\n"
	cut := []byte(raw)[:len("line1\n+")+2]
	got := string(trimTruncatedDiffBytes(cut))
	if got != "line1\n" {
		t.Fatalf("expected clean line boundary %q, got %q", "line1\n", got)
	}
	single := []byte("+中文")[:len("+")+2]
	gotSingle := string(trimTruncatedDiffBytes(single))
	if gotSingle != "+" {
		t.Fatalf("expected valid UTF-8 prefix %q, got %q", "+", gotSingle)
	}
}

func TestIsNoPR(t *testing.T) {
	if !isNoPR(errors.New(`gh: no pull requests found for branch "x"`)) {
		t.Fatal("expected no-PR match")
	}
	if isNoPR(errors.New("gh: HTTP 401")) || isNoPR(nil) {
		t.Fatal("unexpected no-PR match")
	}
}
