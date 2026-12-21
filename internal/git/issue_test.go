package git

import (
	"context"
	"testing"
)

func TestParseIssueList(t *testing.T) {
	data := []byte(`[
	  {"number":12,"title":"Fix crash","state":"OPEN","author":{"login":"alice"},"updatedAt":"2026-12-01T10:00:00Z",
	   "labels":[{"name":"bug","color":"d73a4a"}],"assignees":[{"login":"bob"}],"comments":[{},{}]},
	  {"number":9,"title":"Old issue","state":"CLOSED","stateReason":"COMPLETED","author":{"login":"carol"},"updatedAt":"2026-11-20T08:00:00Z",
	   "labels":[],"assignees":[],"comments":[]}
	]`)
	list, err := parseIssueList(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("expected 2 issues, got %d", len(list))
	}
	if list[0].Number != 12 || list[0].State != "OPEN" || list[0].Comments != 2 || len(list[0].Labels) != 1 || list[0].Labels[0].Name != "bug" || len(list[0].Assignees) != 1 || list[0].Assignees[0] != "bob" {
		t.Fatalf("unexpected issue[0]: %+v", list[0])
	}
	if list[1].Number != 9 || list[1].State != "CLOSED" || list[1].StateReason != "COMPLETED" {
		t.Fatalf("unexpected issue[1]: %+v", list[1])
	}
	if _, err := parseIssueList([]byte("bad")); err == nil {
		t.Fatal("expected parse error")
	}
}

func TestParseIssueDetail(t *testing.T) {
	data := []byte(`{"number":15,"title":"Add workbench","state":"OPEN","url":"https://github.com/o/r/issues/15",
	  "author":{"login":"alice"},"body":"Details here","createdAt":"2026-12-01T09:00:00Z","updatedAt":"2026-12-02T11:00:00Z",
	  "milestone":{"title":"v0.3"},"labels":[{"name":"enhancement","color":"a2eeef"}],
	  "assignees":[{"login":"bob"}],
	  "comments":[{"author":{"login":"carol"},"body":"Looks good","createdAt":"2026-12-02T10:00:00Z","url":"https://example.com/c1"}]}`)
	iss, err := parseIssue(data)
	if err != nil {
		t.Fatal(err)
	}
	if iss.Number != 15 || iss.Milestone != "v0.3" || len(iss.Comments) != 1 || iss.Comments[0].Author != "carol" || iss.Comments[0].Body != "Looks good" {
		t.Fatalf("unexpected issue detail: %+v", iss)
	}
	if NormalizeIssueState("CLOSED") != IssueStateClosed || NormalizeIssueState("all") != IssueStateAll || NormalizeIssueState("") != IssueStateOpen {
		t.Fatal("NormalizeIssueState failed")
	}
	if _, err := CreateIssue(context.Background(), t.TempDir(), CreateIssueOptions{}); err == nil {
		t.Fatal("expected empty title validation error")
	}
	if err := CommentIssue(context.Background(), t.TempDir(), 1, "   "); err == nil {
		t.Fatal("expected empty comment validation error")
	}
	if err := CloseIssue(context.Background(), t.TempDir(), 0); err == nil {
		t.Fatal("expected invalid issue number error")
	}
}
