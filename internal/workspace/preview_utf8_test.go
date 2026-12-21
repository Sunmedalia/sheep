package workspace

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"unicode/utf8"
)

func TestReadPreviewTruncatesAtUTF8Boundary(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "multibyte.txt")

	// Construct > 1 MiB file where a 3-byte UTF-8 rune ("中", 0xE4 0xB8 0xAD)
	// straddles the exact maxBytes boundary (bytes 1023..1025 when maxBytes=1024).
	const capBytes = 1024
	var buf bytes.Buffer
	buf.Write(bytes.Repeat([]byte("a"), capBytes-1))
	buf.WriteString("中文测试尾部的长文本内容")

	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}

	b := NewLocalBackend()
	defer b.Close()

	prev, err := b.ReadPreview(context.Background(), path, capBytes)
	if err != nil {
		t.Fatalf("ReadPreview failed: %v", err)
	}
	if !prev.Truncated {
		t.Fatalf("expected Truncated=true for %d-byte file capped at %d", buf.Len(), capBytes)
	}
	if !utf8.Valid(prev.Data) {
		t.Fatalf("expected truncated preview data to remain valid UTF-8, got trailing bytes %x", prev.Data[max(0, len(prev.Data)-4):])
	}
	if len(prev.Data) != capBytes-1 {
		t.Fatalf("expected incomplete leading byte trimmed to %d bytes, got %d", capBytes-1, len(prev.Data))
	}
}

func TestLocalBackendClosePreventsSearchCacheResurrection(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	b := NewLocalBackend()
	if err := b.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if c := b.searchCacheInst(); c != nil {
		t.Fatalf("expected searchCacheInst()==nil after Close, got %v", c)
	}
	// Invoking ListFiles/ReadTree after Close must never recreate WorkspaceCache or leak watchers.
	_, _ = b.ListFiles(context.Background(), dir)
	_, _, _ = b.ReadTree(context.Background(), dir, nil, 100)
	if c := b.searchCacheInst(); c != nil {
		t.Fatalf("expected searchCache not resurrected after Close, got %v", c)
	}
}
