package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestConfigWatcherHotReloadErrorRecoveryAndSelfWriteDedupe(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.jsonc")
	wsRoot := filepath.Join(dir, "ws")
	if err := os.MkdirAll(wsRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, []byte("{\n  \"theme\": { \"name\": \"dodo\" }\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	w, err := NewConfigWatcherWithDebounce(LoadOptions{
		GlobalPath:    cfgPath,
		WorkspaceRoot: wsRoot,
		SkipEnvLayer:  true,
	}, 40*time.Millisecond)
	if err != nil {
		t.Fatalf("NewConfigWatcher: %v", err)
	}
	defer w.Close()

	waitEvent := func(timeout time.Duration) (WatchEvent, bool) {
		select {
		case ev := <-w.Events():
			return ev, true
		case <-time.After(timeout):
			return WatchEvent{}, false
		}
	}

	// 1. External edit -> hot reload.
	if err := os.WriteFile(cfgPath, []byte("{\n  // changed\n  \"theme\": { \"name\": \"nord\" }\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ev, ok := waitEvent(2 * time.Second)
	if !ok || ev.Err != nil || ev.Config.Theme.Name != "nord" {
		t.Fatalf("expected nord reload event, ok=%v err=%v theme=%q", ok, ev.Err, ev.Config.Theme.Name)
	}

	// 2. Broken syntax -> emits Err without modifying user file!
	broken := "{\n  \"theme\": { \"name\": \"nord\" \n"
	if err := os.WriteFile(cfgPath, []byte(broken), 0o600); err != nil {
		t.Fatal(err)
	}
	ev, ok = waitEvent(2 * time.Second)
	if !ok || ev.Err == nil {
		t.Fatalf("expected syntax error watch event, ok=%v err=%v", ok, ev.Err)
	}
	onDisk, _ := os.ReadFile(cfgPath)
	if string(onDisk) != broken {
		t.Fatalf("watcher must never overwrite invalid user file")
	}

	// 3. Fix syntax -> recovers cleanly.
	if err := os.WriteFile(cfgPath, []byte("{\n  \"theme\": { \"name\": \"dracula\" }\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ev, ok = waitEvent(2 * time.Second)
	if !ok || ev.Err != nil || ev.Config.Theme.Name != "dracula" {
		t.Fatalf("expected recovery to dracula, ok=%v err=%v theme=%q", ok, ev.Err, ev.Config.Theme.Name)
	}

	// 4. Project .dodo/config.jsonc created live -> triggers reload with project layer!
	if err := os.MkdirAll(filepath.Join(wsRoot, ".dodo"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsRoot, ".dodo", "config.jsonc"), []byte(`{"nativeAgent":{"maxStepsPerTurn":33}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	gotProject := false
	for time.Now().Before(deadline) {
		ev, ok := waitEvent(500 * time.Millisecond)
		if ok && ev.Err == nil && ev.Config.NativeAgent.MaxStepsPerTurn == 33 {
			gotProject = true
			break
		}
	}
	if !gotProject {
		t.Fatal("expected live creation of .dodo/config.jsonc to trigger reload")
	}

	// 5. Self-write suppression: SaveTheme + MarkSelfWrite should not emit duplicate reload.
	if err := SaveTheme(cfgPath, "github-light"); err != nil {
		t.Fatal(err)
	}
	w.MarkSelfWrite()
	if ev, ok := waitEvent(200 * time.Millisecond); ok && strings.EqualFold(ev.Config.Theme.Name, "github-light") {
		t.Fatalf("expected self-write suppressed, got event: %+v", ev)
	}
}
