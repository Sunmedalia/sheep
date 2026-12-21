package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dodo/internal/agent"
)

func TestBypassSandboxDoesNotGrantExternalWrites(t *testing.T) {
	if _, err := os.Stat("/usr/bin/sandbox-exec"); err != nil {
		t.Skip("sandbox-exec unavailable")
	}
	ws := t.TempDir()
	other := reviewFixtureDir(t)
	script := filepath.Join(other, "probe.sh")
	// The command names only the input script. Its sibling must stay read-only.
	if err := os.WriteFile(script, []byte(`echo started
echo unexpected > "${0%/*}/sibling"
`), 0600); err != nil {
		t.Fatal(err)
	}
	host := agent.NewLocalHostEnv(ws, false, false)
	mgr := agent.NewBackgroundProcessManager(host, t.TempDir())
	defer mgr.CloseAll()
	ec := &ExecContext{Host: host, Mode: "bypass", BypassPermissions: true, SandboxCommands: true, BgProcs: mgr}
	for _, tc := range []struct {
		command, cwd string
		background   bool
	}{
		{"sh '" + strings.ReplaceAll(script, "'", "'\\''") + "'", ws, false},
		{"sh ./probe.sh", other, true},
	} {
		raw, _ := json.Marshal(map[string]any{"command": tc.command, "cwd": tc.cwd, "background": tc.background})
		out := (BashTool{}).Execute(context.Background(), ec, raw)
		failed, log := out.IsError, out.Text
		if tc.background {
			info := waitForBackgroundExit(t, mgr, out)
			failed, log = info.ExitCode != 0, info.Tail
		}
		if !failed || !strings.Contains(log, "started") || !strings.Contains(log, "sibling") {
			t.Fatalf("expected script to run and fail writing sibling: %s", log)
		}
		if _, err := os.Stat(filepath.Join(other, "sibling")); !os.IsNotExist(err) {
			t.Fatalf("unexpected external write, stat error: %v", err)
		}
	}
}
