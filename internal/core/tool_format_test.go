package core

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dodo/internal/agent/harness"
	"dodo/internal/agent/llm"
	"dodo/internal/agent/tools"
	"dodo/internal/config"
)

func TestFormatToolTitleFromInput(t *testing.T) {
	ws := filepath.Join(t.TempDir(), "repo")
	inside := filepath.Join(ws, "internal", "tui", "transcript.go")

	cases := []struct {
		name  string
		input string
		want  string
	}{
		{"Read", `{"file_path":"` + filepath.ToSlash(inside) + `"}`, "Read internal/tui/transcript.go"},
		{"Read", `{"file_path":"main.go","offset":10,"limit":25}`, "Read main.go L10-L34"},
		{"ReadMany", `{"files":[{"file_path":"` + filepath.ToSlash(inside) + `"},{"file_path":"README.md"}]}`, "Read internal/tui/transcript.go (+1)"},
		{"ReadMany", `{"paths":["` + filepath.ToSlash(inside) + `","README.md"]}`, "Read internal/tui/transcript.go (+1)"},
		{"Read", `{"file_path":"` + filepath.ToSlash(filepath.Join(ws, "..foo.go")) + `"}`, "Read ..foo.go"},
		{"Edit", `{"file_path":"` + filepath.ToSlash(inside) + `","old_string":"a","new_string":"b"}`, "Edit internal/tui/transcript.go"},
		{"MultiEdit", `{"file_path":"main.go"}`, "Edit main.go"},
		{"Write", `{"file_path":"new.go","content":"package main"}`, "Write new.go"},
		{"FileInfo", `{"file_path":"go.mod"}`, "FileInfo go.mod"},
		{"Outline", `{"file_path":"main.go"}`, "Outline main.go"},
		{"ListDir", `{}`, "ListDir ."},
		{"ListDir", `{"path":"internal/tui"}`, "ListDir internal/tui"},
		{"Glob", `{"pattern":"**/*.go"}`, "Glob **/*.go"},
		{"Grep", `{"pattern":"TODO","path":"internal/tui"}`, "Grep TODO in internal/tui"},
		{"Bash", `{"command":"go test ./internal/tui\n# extra"}`, "Bash go test ./internal/tui # extra"},
		{"Exec", `{"program":"git","args":["status","-s"]}`, "Exec git status -s"},
		{"PowerShell", `{"script":"Get-ChildItem"}`, "PowerShell Get-ChildItem"},
		{"Git", `{"subcommand":"diff","path":"main.go"}`, "Git diff main.go"},
		{"web_search", `{"query":"go 1.26 release"}`, "WebSearch go 1.26 release"},
		{"web_fetch", `{"url":"https://go.dev/doc/effective_go/"}`, "WebFetch go.dev/doc/effective_go"},
		{"load_skill", `{"name":"web-search"}`, "Skill web-search"},
		{"mcp_tool_search", `{"query":"github"}`, "MCP Search github"},
		{"spawn_subagent", `{"role":"explore","prompt":"find rendering code"}`, "Agent explore · find rendering code"},
		{"update_plan", `{}`, "Plan"},
		{"Inbox", `{"action":"list"}`, "Inbox list"},
		{"mcp__github__list_issues", `{}`, "MCP github/list_issues"},
	}

	for _, tc := range cases {
		got := FormatToolTitleFromInput(tc.name, json.RawMessage(tc.input), ws)
		if got != tc.want {
			t.Errorf("FormatToolTitleFromInput(%s, %s) = %q, want %q", tc.name, tc.input, got, tc.want)
		}
	}
}

func TestNormalizeToolTitle(t *testing.T) {
	ws := "/repo"
	cases := []struct {
		tool  string
		raw   string
		input string
		isErr bool
		want  string
	}{
		{"Read", "Read", `{"file_path":"internal/a.go"}`, false, "Read internal/a.go"},
		{"Read", "", `{"file_path":"/repo/main.go"}`, false, "Read main.go"},
		{"Bash", "Run: go test ./... (exit 0)", ``, false, "Bash go test ./..."},
		{"Bash", "Run: go test ./... (exit 1)", ``, true, "Bash go test ./... (exit 1)"},
		{"Bash", "Bash echo +1 -2", ``, false, "Bash echo +1 -2"},
		{"Bash", "Run (bg): npm run dev", ``, false, "Bash (bg) npm run dev"},
		{"load_skill", "load_skill web-search", ``, false, "Skill web-search"},
		{"mcp_tool_search", "mcp_tool_search github", ``, false, "MCP Search github"},
		{"Edit", "Edit main.go (+3 -1)", ``, false, "Edit main.go  +3 −1"},
		{"Edit", "Edit main.go +5 -2", ``, false, "Edit main.go  +5 −2"},
	}
	for _, tc := range cases {
		got := NormalizeToolTitle(tc.tool, tc.raw, json.RawMessage(tc.input), ws, tc.isErr)
		if got != tc.want {
			t.Errorf("NormalizeToolTitle(%s, %q, isErr=%v) = %q, want %q", tc.tool, tc.raw, tc.isErr, got, tc.want)
		}
	}
}

func TestSummarizeToolResult(t *testing.T) {
	// 1. Bash success strips boilerplate and summarizes single line.
	rawOK := "Command: go test ./internal/tui\nExit code: 0 (elapsed: 1.1s)\n\nOutput:\nok  dodo/internal/tui  1.14s"
	sum, detail := SummarizeToolResult("Bash", rawOK, "", nil, false)
	if sum != "ok  dodo/internal/tui  1.14s" {
		t.Fatalf("bash single-line summary = %q", sum)
	}
	if strings.Contains(detail, "Command:") || strings.Contains(detail, "Exit code:") || strings.Contains(detail, "Output:") {
		t.Fatalf("expected boilerplate stripped from bash detail, got %q", detail)
	}

	// 2. Bash multi-line success shows last line + (+N lines).
	rawMulti := "Command: go test ./...\nExit code: 0 (elapsed: 2s)\n\nOutput:\n?   a\nok  b  0.1s\nok  c  0.2s"
	sum, detail = SummarizeToolResult("Bash", rawMulti, "", nil, false)
	if sum != "ok  c  0.2s (+2 lines)" {
		t.Fatalf("bash multi-line summary = %q", sum)
	}
	if !strings.Contains(detail, "ok  b") {
		t.Fatalf("expected detail to retain lines, got %q", detail)
	}

	// 3. Bash error includes exit code and key error line, preserving warning diagnostics.
	rawErr := "Command: go build\nExit code: 2 (elapsed: 0.3s)\nWarning: sandboxed\n\nOutput:\nmain.go:10: undefined: foo"
	sum, detail = SummarizeToolResult("Bash", rawErr, "", nil, true)
	if sum != "exit 2 · main.go:10: undefined: foo" {
		t.Fatalf("bash error summary = %q", sum)
	}
	if !strings.Contains(detail, "Warning: sandboxed") || !strings.Contains(detail, "undefined: foo") {
		t.Fatalf("expected diagnostics preserved in detail, got %q", detail)
	}

	// 4. Bash empty output.
	rawEmpty := "Command: mkdir tmp\nExit code: 0 (elapsed: 1ms)\n\n(no output)"
	sum, detail = SummarizeToolResult("Bash", rawEmpty, "", nil, false)
	if sum != "" || detail != "" {
		t.Fatalf("expected empty summary/detail for no-output command, got %q / %q", sum, detail)
	}

	// 5. Read / Grep / Glob / ListDir / Edit.
	if s, _ := SummarizeToolResult("Read", "1\tpackage main\n2\tfunc main() {}", "", nil, false); s != "Read 2 lines" {
		t.Fatalf("Read summary = %q", s)
	}
	if s, _ := SummarizeToolResult("Read", "Image logo.png (image/png, 100x50, 2048 bytes)", "", nil, false); !strings.Contains(s, "100x50") {
		t.Fatalf("Read image summary = %q", s)
	}
	if s, _ := SummarizeToolResult("Grep", "--- a.go ---\n1:foo\n2:bar\n--- b.go ---\n5:foo", "", nil, false); s != "3 matches in 2 files" {
		t.Fatalf("Grep content summary = %q", s)
	}
	if s, _ := SummarizeToolResult("Grep", "a.go\nb.go\n(results capped at head_limit=2)", "", nil, false); s != "2 files matched" {
		t.Fatalf("Grep files_with_matches summary = %q", s)
	}
	if s, _ := SummarizeToolResult("Grep", "a.go:3\nb.go:2", "", nil, false); s != "5 matches in 2 files" {
		t.Fatalf("Grep count summary = %q", s)
	}
	if s, _ := SummarizeToolResult("Grep", "C:/tmp/a.go\nC:/tmp/b.go", "", nil, false); s != "2 files matched" {
		t.Fatalf("Grep Windows path files_with_matches summary = %q", s)
	}
	if s, _ := SummarizeToolResult("Grep", "C:/tmp/a.go:3\nC:/tmp/b.go:2", "", nil, false); s != "5 matches in 2 files" {
		t.Fatalf("Grep Windows path count summary = %q", s)
	}
	if s, _ := SummarizeToolResult("Grep", "No matches found.", "", nil, false); s != "No matches" {
		t.Fatalf("Grep no matches summary = %q", s)
	}
	if s, _ := SummarizeToolResult("Glob", "a.go\nb.go\nc.go", "", nil, false); s != "3 files" {
		t.Fatalf("Glob summary = %q", s)
	}
	if s, _ := SummarizeToolResult("ListDir", "cmd/\ninternal/", "", nil, false); s != "2 entries" {
		t.Fatalf("ListDir summary = %q", s)
	}
	if s, _ := SummarizeToolResult("Edit", "", "", []tools.FileDiff{{Added: 4, Removed: 1}}, false); s != "Updated +4 −1" {
		t.Fatalf("Edit diff summary = %q", s)
	}
}

func TestReplayLineageRestoresFormattedToolTitlesAndSummaries(t *testing.T) {
	ac := NewAgentController("/repo", config.Default(), nil, nil, nil)
	now := time.Now()
	u := llm.Message{Role: llm.RoleUser, Parts: []llm.ContentPart{{Type: "text", Text: "check"}}}
	a := llm.Message{Role: llm.RoleAssistant, Parts: []llm.ContentPart{
		{Type: "tool_use", ToolCallID: "tc1", ToolName: "Read", Input: json.RawMessage(`{"file_path":"/repo/internal/tui/transcript.go"}`)},
		{Type: "tool_use", ToolCallID: "tc2", ToolName: "Bash", Input: json.RawMessage(`{"command":"go test ./internal/core"}`)},
	}}
	tr := llm.Message{Role: llm.RoleTool, Parts: []llm.ContentPart{
		{Type: "tool_result", ToolCallID: "tc1", ToolName: "Read", Text: "1\tpackage tui\n2\t// ok"},
		{Type: "tool_result", ToolCallID: "tc2", ToolName: "Bash", Text: "Command: go test ./internal/core\nExit code: 0 (elapsed: 0.4s)\n\nOutput:\nok  dodo/internal/core  0.4s"},
	}}
	lineage := []harness.SessionNode{
		{Kind: harness.NodeMessage, Timestamp: now, Message: &u},
		{Kind: harness.NodeMessage, Timestamp: now, Message: &a},
		{Kind: harness.NodeMessage, Timestamp: now, Message: &tr},
	}

	ac.mu.Lock()
	ac.replayLineageLocked(lineage)
	ac.mu.Unlock()

	snap := ac.Snapshot()
	if len(snap.Items) != 3 {
		t.Fatalf("expected 3 items, got %d", len(snap.Items))
	}
	readIt := snap.Items[1]
	if readIt.Title != "Read internal/tui/transcript.go" || readIt.Summary != "Read 2 lines" {
		t.Fatalf("unexpected replayed Read item: title=%q summary=%q", readIt.Title, readIt.Summary)
	}
	bashIt := snap.Items[2]
	if bashIt.Title != "Bash go test ./internal/core" || bashIt.Summary != "ok  dodo/internal/core  0.4s" {
		t.Fatalf("unexpected replayed Bash item: title=%q summary=%q", bashIt.Title, bashIt.Summary)
	}
	if strings.Contains(bashIt.Detail, "Command:") {
		t.Fatalf("expected bash detail boilerplate stripped on replay, got %q", bashIt.Detail)
	}
}
