package harness

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dodo/internal/agent/llm"
)

func TestSearchSessionsFullTextFiltersAndSidecarCache(t *testing.T) {
	baseDir := t.TempDir()
	wsA := "/repo/alpha"
	wsB := "/repo/beta"

	// Session 1 in wsA: user + assistant + tool_result + image (base64 must be skipped).
	st1, err := OpenSessionStore(baseDir, wsA, "sess-alpha-1")
	if err != nil {
		t.Fatalf("OpenSessionStore(1): %v", err)
	}
	if _, err := st1.Append(SessionNode{
		Kind:     NodeMessage,
		Mode:     "auto",
		Provider: "anthropic",
		Model:    "claude-sonnet",
		Message: &llm.Message{
			Role: llm.RoleUser,
			Parts: []llm.ContentPart{
				{Type: "text", Text: "Investigate JWT refresh token expiration bug"},
				{Type: "image", MimeType: "image/png", Data: "BASE64_SECRET_MARKER_DO_NOT_INDEX"},
			},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st1.Append(SessionNode{
		Kind:     NodeMessage,
		Mode:     "auto",
		Provider: "anthropic",
		Model:    "claude-sonnet",
		Message: &llm.Message{
			Role: llm.RoleAssistant,
			Parts: []llm.ContentPart{
				{Type: "thinking", Text: "Need to inspect oauth_refresh_clock skew handling"},
				{Type: "tool_use", ToolName: "read_file", Input: json.RawMessage(`{"path":"auth/jwt.go"}`)},
				{Type: "tool_result", ToolName: "read_file", Text: "func verifyRefreshToken() error { return ErrClockSkew }"},
				{Type: "text", Text: "Found the root cause: clock skew tolerance was 0s in auth/jwt.go."},
			},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Session 2 in wsB: separate workspace.
	st2, err := OpenSessionStore(baseDir, wsB, "sess-beta-1")
	if err != nil {
		t.Fatalf("OpenSessionStore(2): %v", err)
	}
	if _, err := st2.Append(SessionNode{
		Kind:     NodeMessage,
		Mode:     "auto",
		Provider: "openai",
		Model:    "gpt-4.1",
		Message: &llm.Message{
			Role:  llm.RoleUser,
			Parts: []llm.ContentPart{{Type: "text", Text: "Optimize postgres vacuum schedule for beta"}},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Substring + multi-term AND search in wsA.
	hits, err := SearchSessions(SessionSearchOptions{
		BaseDir:      baseDir,
		WorkspaceKey: wsA,
		Query:        "clock skew",
	})
	if err != nil {
		t.Fatalf("SearchSessions: %v", err)
	}
	if len(hits) != 1 || hits[0].SessionID != "sess-alpha-1" || !strings.Contains(strings.ToLower(hits[0].Snippet), "clock skew") {
		t.Fatalf("unexpected wsA search hits: %+v", hits)
	}

	// Verify sidecar index was created on disk.
	sidecarPath := filepath.Join(baseDir, hashShort(wsA), searchSidecarFileName)
	if _, err := os.Stat(sidecarPath); err != nil {
		t.Fatalf("expected sidecar search index at %s: %v", sidecarPath, err)
	}

	// 2. Base64 image data must NOT be indexed or matched.
	imgHits, err := SearchSessions(SessionSearchOptions{
		BaseDir:      baseDir,
		WorkspaceKey: wsA,
		Query:        "BASE64_SECRET_MARKER_DO_NOT_INDEX",
	})
	if err != nil {
		t.Fatalf("SearchSessions(image): %v", err)
	}
	if len(imgHits) != 0 {
		t.Fatalf("expected image base64 payload to be skipped, got %+v", imgHits)
	}

	// 3. Role filter: tool matches ErrClockSkew, user does not.
	toolHits, err := SearchSessions(SessionSearchOptions{
		BaseDir:      baseDir,
		WorkspaceKey: wsA,
		Query:        "ErrClockSkew",
		Role:         "tool",
	})
	if err != nil || len(toolHits) != 1 || toolHits[0].MatchedRole != "tool" || toolHits[0].MatchedTool != "read_file" {
		t.Fatalf("expected tool role hit for ErrClockSkew, got %+v err=%v", toolHits, err)
	}
	userHits, err := SearchSessions(SessionSearchOptions{
		BaseDir:      baseDir,
		WorkspaceKey: wsA,
		Query:        "ErrClockSkew",
		Role:         "user",
	})
	if err != nil || len(userHits) != 0 {
		t.Fatalf("expected 0 user-role hits for ErrClockSkew, got %+v err=%v", userHits, err)
	}

	// 4. Regex search across all workspaces.
	reHits, err := SearchSessions(SessionSearchOptions{
		BaseDir:       baseDir,
		AllWorkspaces: true,
		Query:         `postgres\s+vacuum`,
		Regex:         true,
	})
	if err != nil || len(reHits) != 1 || reHits[0].SessionID != "sess-beta-1" {
		t.Fatalf("expected regex hit in wsB, got %+v err=%v", reHits, err)
	}

	// 5. Incremental cache invalidation when new message is appended.
	if _, err := st1.Append(SessionNode{
		Kind:     NodeMessage,
		Mode:     "auto",
		Provider: "anthropic",
		Model:    "claude-sonnet",
		Message: &llm.Message{
			Role:  llm.RoleAssistant,
			Parts: []llm.ContentPart{{Type: "text", Text: "Added NEW_UNIQUE_TOKEN_98765 after cache creation."}},
		},
	}); err != nil {
		t.Fatal(err)
	}
	// Ensure mtime/size update triggers cache refresh.
	incHits, err := SearchSessions(SessionSearchOptions{
		BaseDir:      baseDir,
		WorkspaceKey: wsA,
		Query:        "NEW_UNIQUE_TOKEN_98765",
	})
	if err != nil || len(incHits) != 1 || incHits[0].SessionID != "sess-alpha-1" {
		t.Fatalf("expected incremental cache refresh to find appended message, got %+v err=%v", incHits, err)
	}

	// 6. Future Since filter excludes older sessions.
	futureHits, err := SearchSessions(SessionSearchOptions{
		BaseDir:       baseDir,
		AllWorkspaces: true,
		Query:         "postgres",
		Since:         time.Now().Add(1 * time.Hour),
	})
	if err != nil || len(futureHits) != 0 {
		t.Fatalf("expected 0 hits for future Since filter, got %+v err=%v", futureHits, err)
	}
}

func TestBuildCenteredSnippetWithHeavyWhitespace(t *testing.T) {
	prefix := strings.Repeat("        \n\n    alpha\n", 30)
	target := "NEEDLE_TOKEN_42"
	suffix := strings.Repeat("   beta\n", 30)
	text := prefix + target + suffix
	idx := strings.Index(text, target)
	snippet := buildCenteredSnippet(text, idx, len(target), 120)
	if !strings.Contains(snippet, target) {
		t.Fatalf("expected snippet to contain %q, got %q", target, snippet)
	}
}
