package harness

import (
	"encoding/base64"
	"os"
	"strings"
	"testing"

	"dodo/internal/agent/llm"
)

func TestImageCompactionTokenEstimateAndSessionDiskSanitization(t *testing.T) {
	bigB64 := base64.StdEncoding.EncodeToString(make([]byte, 512*1024))
	imgMsg := llm.Message{
		Role: llm.RoleUser,
		Parts: []llm.ContentPart{
			{Type: "text", Text: "Look at this UI screenshot"},
			{Type: "image", MimeType: "image/png", Data: bigB64},
		},
	}

	// 1. Harness token estimator uses fixed EstimatedImageTokens (not 6 and not raw base64 size).
	est := estimateSingleMessageTokens(imgMsg)
	if est < llm.EstimatedImageTokens || est > llm.EstimatedImageTokens+100 {
		t.Fatalf("estimateSingleMessageTokens(imgMsg) = %d, expected around %d", est, llm.EstimatedImageTokens)
	}

	// 2. Compaction transcript records an explicit placeholder for attached images.
	tr := BuildCompactionTranscript([]llm.Message{imgMsg}, 4096)
	if !strings.Contains(tr, "[Attached image (image/png)]") {
		t.Fatalf("expected compaction transcript to mention attached image, got %q", tr)
	}

	// 3. SessionStore omits raw base64 from JSONL on disk (both Message and PreservedTail)
	// while keeping the full in-memory message intact for the live session.
	store, err := OpenSessionStore(t.TempDir(), "ws-img-test", "sess-img-1")
	if err != nil {
		t.Fatalf("OpenSessionStore failed: %v", err)
	}
	msgCopy := imgMsg
	if _, err := store.Append(SessionNode{
		Kind:    NodeMessage,
		Message: &msgCopy,
	}); err != nil {
		t.Fatalf("Append(NodeMessage) failed: %v", err)
	}
	if _, err := store.Append(SessionNode{
		Kind:          NodeCompaction,
		Summary:       "compacted",
		PreservedTail: []llm.Message{imgMsg},
	}); err != nil {
		t.Fatalf("Append(NodeCompaction) failed: %v", err)
	}

	// Live in-memory nodes still retain full image data.
	active := store.ActiveMessages()
	if len(active) == 0 || len(active[len(active)-1].Parts) < 2 || active[len(active)-1].Parts[1].Data != bigB64 {
		t.Fatal("expected in-memory session messages to preserve full image payload")
	}

	// On-disk JSONL must NOT contain the base64 blob and MUST contain the omission placeholder.
	raw, err := os.ReadFile(store.Path())
	if err != nil {
		t.Fatalf("ReadFile(%s) failed: %v", store.Path(), err)
	}
	disk := string(raw)
	if strings.Contains(disk, bigB64[:64]) {
		t.Fatal("expected session JSONL on disk NOT to persist raw base64 image payload")
	}
	if strings.Count(disk, "[Attached image (image/png) omitted from session log]") != 2 {
		t.Fatalf("expected omission placeholder for both Message and PreservedTail, got:\n%s", disk)
	}
}
