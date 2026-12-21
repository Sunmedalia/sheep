package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestOpenDataBoundedRejectsOversizedBeforeReading(t *testing.T) {
	dir := t.TempDir()
	bigPath := filepath.Join(dir, "huge.bin")
	f, err := os.Create(bigPath)
	if err != nil {
		t.Fatal(err)
	}
	// Create a 32 MiB sparse file so test stays instant on disk while exceeding 4 MiB.
	if err := f.Truncate(32 * 1024 * 1024); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	_ = f.Close()

	store := LocalFileStore{}
	_, data, exists, _, err := OpenDataBounded(store, bigPath, 4*1024*1024)
	if !errors.Is(err, ErrFileTooLarge) {
		t.Fatalf("expected ErrFileTooLarge, got err=%v exists=%v len=%d", err, exists, len(data))
	}
	if len(data) != 0 {
		t.Fatalf("expected nil/empty data when rejected by stat size check, got %d bytes", len(data))
	}

	smallPath := filepath.Join(dir, "exact.txt")
	payload := []byte("0123456789")
	if err := os.WriteFile(smallPath, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	_, got, exists, _, err := OpenDataBounded(store, smallPath, int64(len(payload)))
	if err != nil || !exists || string(got) != string(payload) {
		t.Fatalf("exact cap should succeed: exists=%v err=%v got=%q", exists, err, string(got))
	}
	_, _, _, _, err = OpenDataBounded(store, smallPath, int64(len(payload)-1))
	if !errors.Is(err, ErrFileTooLarge) {
		t.Fatalf("expected ErrFileTooLarge for len-1 cap, got %v", err)
	}
}
