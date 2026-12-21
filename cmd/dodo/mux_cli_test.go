package main

import (
	"bytes"
	"flag"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dodo/internal/daemon"
)

func TestExtractMuxGlobals(t *testing.T) {
	opts, rest, err := extractMuxGlobals([]string{"--daemon", "abc123", "--json", "-t", "term", "capture", "-n", "20"})
	if err != nil {
		t.Fatalf("extractMuxGlobals failed: %v", err)
	}
	if opts.DaemonID != "abc123" || !opts.JSON || opts.Target != "term" {
		t.Fatalf("unexpected globals: %+v", opts)
	}
	if len(rest) != 3 || rest[0] != "capture" || rest[1] != "-n" || rest[2] != "20" {
		t.Fatalf("unexpected rest: %v", rest)
	}

	// Inline -tw1:t1:p3 and --socket=...
	opts2, rest2, err := extractMuxGlobals([]string{"--socket=/tmp/x.sock", "-tw1:t1:p3", "ls"})
	if err != nil {
		t.Fatalf("extractMuxGlobals 2 failed: %v", err)
	}
	if opts2.SocketPath != "/tmp/x.sock" || opts2.Target != "w1:t1:p3" || len(rest2) != 1 || rest2[0] != "ls" {
		t.Fatalf("unexpected globals2=%+v rest2=%v", opts2, rest2)
	}
}

func TestParseInterspersedFlags(t *testing.T) {
	fs := flag.NewFlagSet("send", flag.ContinueOnError)
	var target string
	var waitIdle, capture bool
	var scrollback int
	fs.StringVar(&target, "t", "", "")
	fs.BoolVar(&waitIdle, "wait-idle", false, "")
	fs.BoolVar(&capture, "capture", false, "")
	fs.IntVar(&scrollback, "S", 0, "")

	pos, err := parseInterspersedFlags(fs, []string{
		"-t", "term", "go test ./...", "Enter", "--wait-idle", "--capture", "-S", "-200", "--", "--literal-flag",
	})
	if err != nil {
		t.Fatalf("parseInterspersedFlags failed: %v", err)
	}
	if target != "term" || !waitIdle || !capture || scrollback != -200 {
		t.Fatalf("unexpected parsed flags: target=%q waitIdle=%v capture=%v S=%d", target, waitIdle, capture, scrollback)
	}
	wantPos := []string{"go test ./...", "Enter", "--literal-flag"}
	if len(pos) != len(wantPos) {
		t.Fatalf("unexpected pos len: got %v want %v", pos, wantPos)
	}
	for i := range wantPos {
		if pos[i] != wantPos[i] {
			t.Fatalf("pos[%d]=%q want %q", i, pos[i], wantPos[i])
		}
	}
}

func TestParseFlexibleDuration(t *testing.T) {
	d, err := parseFlexibleDuration("500ms", time.Second)
	if err != nil || d != 500*time.Millisecond {
		t.Fatalf("got %v, %v", d, err)
	}
	d, err = parseFlexibleDuration("2.5", time.Second)
	if err != nil || d != 2500*time.Millisecond {
		t.Fatalf("got %v, %v", d, err)
	}
	d, err = parseFlexibleDuration("", 3*time.Second)
	if err != nil || d != 3*time.Second {
		t.Fatalf("got %v, %v", d, err)
	}
	if _, err := parseFlexibleDuration("not-a-dur", time.Second); err == nil {
		t.Fatal("expected error for invalid duration")
	}
}

func TestMuxHelpAndListFormatting(t *testing.T) {
	var out, errBuf bytes.Buffer
	code, err := runMuxCLIWithEnv([]string{"help"}, muxCLIEnv{Stdout: &out, Stderr: &errBuf})
	if err != nil || code != 0 {
		t.Fatalf("mux help failed: code=%d err=%v", code, err)
	}
	if !strings.Contains(out.String(), "dodo mux") || !strings.Contains(out.String(), "capture") || !strings.Contains(out.String(), "send-keys") {
		t.Fatalf("unexpected help output: %s", out.String())
	}

	idleTrue := true
	resp := daemon.MuxListResponse{
		DaemonID:   "d123",
		Root:       "/repo",
		TotalPanes: 2,
		Workspaces: []daemon.MuxWorkspaceInfo{
			{
				ID:     1,
				Title:  "main",
				Active: true,
				Panes: []daemon.MuxPaneInfo{
					{PaneID: 1, WorkspaceID: 1, Kind: "agent", Title: "Native", Width: 60, Height: 30, Focused: true, AgentID: "native", AgentState: "idle"},
					{PaneID: 2, WorkspaceID: 1, Kind: "terminal", Title: "zsh", Width: 60, Height: 30, Idle: &idleTrue, DetectedAgent: &daemon.MuxAgentBadge{ID: "claude", Name: "Claude Code"}, CWD: "/repo"},
				},
			},
		},
	}
	var tbl bytes.Buffer
	if err := formatMuxListOutput(&tbl, resp, "tree"); err != nil {
		t.Fatalf("formatMuxListOutput failed: %v", err)
	}
	s := tbl.String()
	for _, want := range []string{"p1*", "p2", "Claude Code", "idle", "main", "/repo"} {
		if !strings.Contains(s, want) {
			t.Fatalf("expected %q in list output:\n%s", want, s)
		}
	}

	// Canonical scoped ref output takes precedence when Ref/TabID is populated.
	resp.Workspaces[0].Ref = "w1"
	resp.Workspaces[0].UID = "ws_12345678"
	resp.Workspaces[0].Panes[0].Ref = "w1:t1:p1"
	resp.Workspaces[0].Panes[0].TabID = 1
	resp.Workspaces[0].Panes[1].Ref = "w1:t1:p2"
	resp.Workspaces[0].Panes[1].TabID = 1
	tbl.Reset()
	if err := formatMuxListOutput(&tbl, resp, "tree"); err != nil {
		t.Fatalf("formatMuxListOutput (canonical refs) failed: %v", err)
	}
	sCanon := tbl.String()
	for _, want := range []string{"w1:t1:p1*", "w1:t1:p2", "w1:main"} {
		if !strings.Contains(sCanon, want) {
			t.Fatalf("expected %q in canonical list output:\n%s", want, sCanon)
		}
	}
}

func TestMuxExitCodeForState(t *testing.T) {
	cases := map[string]int{
		"completed": 0,
		"idle":      0,
		"sent":      0,
		"blocked":   muxExitBlocked,
		"stalled":   muxExitStalled,
		"error":     muxExitError,
		"timeout":   muxExitTimeout,
	}
	for st, want := range cases {
		if got := muxExitCodeForState(st); got != want {
			t.Fatalf("muxExitCodeForState(%q) = %d, want %d", st, got, want)
		}
	}
}

func TestResolveMuxDaemonRemoteSSHEndpoint(t *testing.T) {
	rd, err := resolveMuxDaemon(muxGlobalOpts{
		Remote:    "alice@devbox:2222",
		Dir:       "/srv/app",
		RemoteBin: "/opt/bin/dodo",
	})
	if err != nil {
		t.Fatalf("resolveMuxDaemon(--remote): %v", err)
	}
	if !daemon.IsSSHEndpoint(rd.SocketPath) {
		t.Fatalf("expected ssh:// endpoint, got %q", rd.SocketPath)
	}
	spec, err := daemon.ParseSSHRemote(rd.SocketPath)
	if err != nil {
		t.Fatalf("ParseSSHRemote: %v", err)
	}
	if spec.User != "alice" || spec.Host != "devbox" || spec.Port != 2222 || spec.Dir != "/srv/app" || spec.RemoteBin != "/opt/bin/dodo" {
		t.Fatalf("unexpected remote spec: %+v", spec)
	}
}

func TestParseSinceFilter(t *testing.T) {
	now := time.Date(2026, 12, 14, 20, 0, 0, 0, time.UTC)
	if got, err := parseSinceFilter("7d", now); err != nil || !got.Equal(now.Add(-7*24*time.Hour)) {
		t.Fatalf("parseSinceFilter(7d) = (%v, %v)", got, err)
	}
	if got, err := parseSinceFilter("24h", now); err != nil || !got.Equal(now.Add(-24*time.Hour)) {
		t.Fatalf("parseSinceFilter(24h) = (%v, %v)", got, err)
	}
	if got, err := parseSinceFilter("2026-01-15", now); err != nil || got.Year() != 2026 || got.Month() != 1 || got.Day() != 15 {
		t.Fatalf("parseSinceFilter(date) = (%v, %v)", got, err)
	}
	if _, err := parseSinceFilter("not-a-date", now); err == nil {
		t.Fatal("expected error for invalid --since filter")
	}
}

func TestEffectivePaneTargetEnvFallback(t *testing.T) {
	t.Setenv("DODO_PANE_REF", "")
	t.Setenv("DODO_PANE_UID", "")
	t.Setenv("DODO_PANE_ID", "%7")
	if got := effectivePaneTarget("", resolvedDaemon{SameEnv: true}); got != "" {
		t.Fatalf("expected legacy DODO_PANE_ID to be ignored, got %q", got)
	}
	t.Setenv("DODO_PANE_UID", "pn_abcdef12")
	if got := effectivePaneTarget("", resolvedDaemon{SameEnv: true}); got != "pn_abcdef12" {
		t.Fatalf("expected DODO_PANE_UID fallback, got %q", got)
	}
	t.Setenv("DODO_PANE_REF", "w1:t2:p7")
	if got := effectivePaneTarget("", resolvedDaemon{SameEnv: true}); got != "w1:t2:p7" {
		t.Fatalf("expected DODO_PANE_REF to beat DODO_PANE_UID, got %q", got)
	}
	if got := effectivePaneTarget("term", resolvedDaemon{SameEnv: true}); got != "term" {
		t.Fatalf("explicit target should override env, got %q", got)
	}
	if got := effectivePaneTarget("", resolvedDaemon{SameEnv: false}); got != "" {
		t.Fatalf("different daemon should not inherit pane env, got %q", got)
	}
}

func TestMuxSubcommandsDoNotPanicOnFlagRegistration(t *testing.T) {
	cmds := []struct {
		name string
		fn   func(muxGlobalOpts, []string, muxCLIEnv) (int, error)
	}{
		{"start", muxCmdStart},
		{"stop", muxCmdStop},
		{"attach", muxCmdAttach},
		{"ls", func(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
			return muxCmdList(g, args, env, "all")
		}},
		{"capture", muxCmdCapture},
		{"send", muxCmdSend},
		{"wait", muxCmdWait},
		{"exec", muxCmdExec},
		{"events", muxCmdEvents},
		{"follow", muxCmdFollow},
		{"shell-init", muxCmdShellInit},
		{"split", muxCmdSplit},
		{"new-workspace", muxCmdNewWorkspace},
		{"focus", muxCmdFocus},
		{"zoom", muxCmdZoom},
		{"resize", muxCmdResize},
		{"layout", muxCmdLayout},
		{"hide", muxCmdHide},
		{"show", muxCmdShow},
		{"toggle", muxCmdToggle},
		{"new-tab", muxCmdNewTab},
		{"list-tabs", muxCmdListTabs},
		{"switch-tab", muxCmdSwitchTab},
		{"rename-tab", muxCmdRenameTab},
		{"kill-tab", muxCmdKillTab},
		{"rename-workspace", muxCmdRenameWorkspace},
		{"rename-pane", muxCmdRenamePane},
		{"respawn-pane", muxCmdRespawnPane},
		{"swap-pane", muxCmdSwapPane},
		{"scripts", muxCmdScripts},
		{"run-script", muxCmdRunScript},
		{"prompt", muxCmdPrompt},
		{"ports", muxCmdPorts},
		{"ps", muxCmdPS},
		{"kill-pane", muxCmdKillPane},
		{"kill-workspace", muxCmdKillWorkspace},
		{"permissions", muxCmdPermissions},
		{"approve", muxCmdApprove},
		{"agent", muxCmdAgent},
		{"open", muxCmdOpen},
		{"dump-layout", muxCmdDumpLayout},
		{"apply", muxCmdApplyLayout},
		{"batch", muxCmdBatch},
	}
	for _, c := range cmds {
		t.Run(c.name, func(t *testing.T) {
			var out, errb bytes.Buffer
			env := muxCLIEnv{Stdout: &out, Stderr: &errb}
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("mux %s panicked during flag registration: %v", c.name, r)
				}
			}()
			_, _ = c.fn(muxGlobalOpts{}, []string{"-h"}, env)
		})
	}
}

func TestMuxShellInitAndBatchParsing(t *testing.T) {
	var out, errb bytes.Buffer
	code, err := runMuxCLIWithEnv([]string{"shell-init", "zsh"}, muxCLIEnv{Stdout: &out, Stderr: &errb})
	if err != nil || code != 0 || !strings.Contains(out.String(), "133;D") {
		t.Fatalf("shell-init zsh failed: code=%d err=%v out=%q", code, err, out.String())
	}

	items, err := parseMuxBatchItems([]byte(`
# comment line
{"action":"mux.list"}
{"action":"mux.split","payload":{"kind":"terminal"}}
`))
	if err != nil || len(items) != 2 || items[0].Action != "mux.list" || items[1].Action != "mux.split" {
		t.Fatalf("parseMuxBatchItems JSONL failed: %+v err=%v", items, err)
	}

	arrItems, err := parseMuxBatchItems([]byte(`[{"action":"mux.list"}]`))
	if err != nil || len(arrItems) != 1 || arrItems[0].Action != "mux.list" {
		t.Fatalf("parseMuxBatchItems JSON array failed: %+v err=%v", arrItems, err)
	}

	// Conflicting approve flags must error before dialing daemon.
	if code, err := runMuxCLIWithEnv([]string{"approve", "--allow", "--deny"}, muxCLIEnv{Stdout: &out, Stderr: &errb}); err == nil || code == 0 {
		t.Fatalf("expected error on conflicting approve flags, got code=%d err=%v", code, err)
	}
}

func TestFormatMuxDaemonsOutputIncludesClients(t *testing.T) {
	var buf bytes.Buffer
	list := []daemon.Info{
		{
			ID:              "abcd1234",
			PID:             4242,
			Attached:        true,
			AttachedClients: 2,
			Terminals:       3,
			ActiveAgents:    1,
			Root:            "/repo/a",
		},
		{
			ID:              "efgh5678",
			PID:             5151,
			Attached:        false,
			AttachedClients: 0,
			Terminals:       0,
			ActiveAgents:    0,
			Root:            "/repo/b",
		},
	}
	if err := formatMuxDaemonsOutput(&buf, list); err != nil {
		t.Fatalf("formatMuxDaemonsOutput failed: %v", err)
	}
	got := buf.String()
	for _, want := range []string{"CLIENTS", "abcd1234", "attached", "efgh5678", "headless", "/repo/a", "/repo/b"} {
		if !strings.Contains(got, want) {
			t.Fatalf("expected %q in daemon list output:\n%s", want, got)
		}
	}
	lines := strings.Split(strings.TrimSpace(got), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 lines (header + 2 daemons), got %d:\n%s", len(lines), got)
	}
	fields := strings.Fields(lines[1])
	// ID PID STATE CLIENTS TERMS AGENTS ROOT
	if len(fields) != 7 || fields[2] != "attached" || fields[3] != "2" || fields[4] != "3" || fields[5] != "1" {
		t.Fatalf("unexpected row fields %q from:\n%s", fields, got)
	}
}

func TestMuxExtSubcommandFlagsDoNotPanic(t *testing.T) {
	// Regression test for P0-3: ensure mux popup and all new mux subcommands
	// register flags cleanly without duplicate flag panics (e.g. --dir).
	cases := [][]string{
		{"popup", "--help"},
		{"popup", "--cwd", "/tmp", "--title", "git", "--help"},
		{"-t", "w1:t1:p1", "popup", "--help"},
		{"balance", "--help"},
		{"-t", "w1", "balance", "--help"},
		{"break-pane", "--help"},
		{"-t", "w1:t1:p2", "break-pane", "--help"},
		{"join-pane", "--help"},
		{"sync-panes", "--help"},
		{"save-session", "--help"},
		{"restore-session", "--help"},
		{"restart", "--help"},
	}
	for _, argv := range cases {
		var out, errBuf bytes.Buffer
		_, err := runMuxCLIWithEnv(argv, muxCLIEnv{Stdout: &out, Stderr: &errBuf})
		if err != nil && !strings.Contains(err.Error(), "help requested") {
			t.Fatalf("argv %v returned unexpected error: %v (stderr=%s)", argv, err, errBuf.String())
		}
	}
}

func TestMuxSplitCmdFlagAndLsExternalAgentStateAndEventsTimeout(t *testing.T) {
	// 1. split rejects mixing --cmd and positional command args.
	var out, errBuf bytes.Buffer
	code, err := muxCmdSplit(muxGlobalOpts{}, []string{"--cmd", "pi --approve", "extra"}, muxCLIEnv{Stdout: &out, Stderr: &errBuf})
	if err == nil || code == 0 || !strings.Contains(err.Error(), "not both") {
		t.Fatalf("expected mixed --cmd and positional args to error, got code=%d err=%v", code, err)
	}

	// 2. printPaneRow displays externalAgentState (e.g. completed/idle) instead of misleading "busy".
	out.Reset()
	shellIdleFalse := false
	err = formatMuxListOutput(&out, daemon.MuxListResponse{
		DaemonID:   "d1",
		Root:       "/repo",
		TotalPanes: 1,
		Workspaces: []daemon.MuxWorkspaceInfo{{
			ID:    1,
			Ref:   "w1",
			Title: "main",
			Panes: []daemon.MuxPaneInfo{{
				Ref:                "w1:t1:p3",
				PaneID:             3,
				WorkspaceID:        1,
				TabID:              1,
				Kind:               "terminal",
				Title:              "pi-1",
				Width:              80,
				Height:             24,
				Foreground:         "pi",
				Idle:               &shellIdleFalse,
				ExternalAgent:      "pi",
				ExternalAgentState: "completed",
				State:              "completed",
				CWD:                "/repo",
			}},
		}},
	}, "panes")
	if err != nil {
		t.Fatalf("formatMuxListOutput failed: %v", err)
	}
	if !strings.Contains(out.String(), "completed") || strings.Contains(out.String(), "\tbusy\t") || strings.Contains(out.String(), " busy ") {
		t.Fatalf("expected mux ls table to show completed instead of busy:\n%s", out.String())
	}

	// 3. mux wait accepts --external-state and --external-agent-ready in flag parsing (errors only on daemon resolution when none running).
	out.Reset()
	errBuf.Reset()
	code, err = muxCmdWait(muxGlobalOpts{SocketPath: filepath.Join(t.TempDir(), "missing.sock")}, []string{"--external-state", "turn-end", "--timeout", "1s"}, muxCLIEnv{Stdout: &out, Stderr: &errBuf})
	if code == 0 || err == nil || strings.Contains(err.Error(), "wait requires at least one") {
		t.Fatalf("expected --external-state to pass wait condition validation, got code=%d err=%v", code, err)
	}
}
