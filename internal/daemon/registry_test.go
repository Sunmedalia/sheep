package daemon

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCanonicalPathAndIsPathWithin(t *testing.T) {
	base := t.TempDir()
	sub := filepath.Join(base, "sub", "dir")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if !IsPathWithin(base, base) {
		t.Fatal("expected base within itself")
	}
	if !IsPathWithin(base, sub) {
		t.Fatal("expected sub within base")
	}
	if !IsPathWithin(base, filepath.Join(sub, "missing-leaf.txt")) {
		t.Fatal("expected non-existent leaf inside base to be within base")
	}
	other := t.TempDir()
	if IsPathWithin(base, other) {
		t.Fatalf("expected %s not within %s", other, base)
	}
	if IsPathWithin(base, "") || IsPathWithin("", base) {
		t.Fatal("expected empty path not within")
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(base, link); err == nil {
		if CanonicalPath(link) != CanonicalPath(base) {
			t.Fatalf("expected symlink canonical equality: %q vs %q", CanonicalPath(link), CanonicalPath(base))
		}
		if !IsPathWithin(link, sub) {
			t.Fatal("expected sub within symlink to base")
		}
	}
}

func TestProcessAlive(t *testing.T) {
	if !ProcessAlive(os.Getpid()) {
		t.Fatal("expected current process to be alive")
	}
	if ProcessAlive(0) || ProcessAlive(-1) {
		t.Fatal("expected non-positive PID not to be alive")
	}
}
