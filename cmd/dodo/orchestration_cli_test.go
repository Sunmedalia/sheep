package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	o "dodo/internal/orchestration"
)

func TestGitHubWorkflowTrigger(t *testing.T) {
	path := filepath.Join(t.TempDir(), "event.json")
	t.Setenv("GITHUB_EVENT_NAME", "pull_request")
	t.Setenv("GITHUB_EVENT_PATH", path)
	if err := os.WriteFile(path, []byte(`{"number":123,"action":"opened","pull_request":{"title":"untrusted text"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	q := o.Request{Workflow: &o.Workflow{Name: "check", Tasks: map[string]o.Step{"review": {Prompt: "review"}}}}
	if err := githubTrigger(&q); err != nil {
		t.Fatal(err)
	}
	text := q.Workflow.Tasks["review"].Prompt
	if !strings.Contains(text, "#123") || strings.Contains(text, "untrusted") || q.RequestID == "" {
		t.Fatal(q)
	}
}
