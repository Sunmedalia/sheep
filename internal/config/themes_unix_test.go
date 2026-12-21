//go:build unix

package config

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestLoadExternalThemesSkipsFIFOWithoutBlocking(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	themesDir := filepath.Join(dir, "themes")
	if err := os.MkdirAll(themesDir, 0755); err != nil {
		t.Fatal(err)
	}
	fifoPath := filepath.Join(themesDir, "pipe.json")
	if err := syscall.Mkfifo(fifoPath, 0600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}

	InvalidateExternalThemeCache()
	done := make(chan struct{})
	go func() {
		defer close(done)
		presets, _ := LoadExternalThemes(cfgPath)
		for _, pr := range presets {
			if pr.Theme.Name == "pipe" {
				t.Errorf("FIFO should not be loaded as theme")
			}
		}
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("LoadExternalThemes blocked on FIFO in themes directory")
	}
}
