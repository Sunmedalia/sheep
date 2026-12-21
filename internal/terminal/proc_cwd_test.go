package terminal

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestProcessCWDCurrentProcess(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("OS CWD inspection tested on darwin/linux")
	}
	want, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	got := processCWD(os.Getpid())
	if got == "" {
		t.Fatalf("processCWD(%d) returned empty string", os.Getpid())
	}
	wantReal, _ := filepath.EvalSymlinks(want)
	gotReal, _ := filepath.EvalSymlinks(got)
	if wantReal != gotReal {
		t.Fatalf("processCWD mismatch: got %q (%q), want %q (%q)", got, gotReal, want, wantReal)
	}
}
