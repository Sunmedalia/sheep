package core

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	uv "github.com/charmbracelet/ultraviolet"

	"dodo/internal/config"
	"dodo/internal/daemon"
	"dodo/internal/inbox"
	o "dodo/internal/orchestration"
	"dodo/internal/terminal"
	"dodo/internal/toolpath"
)

func TestWorkerWorktreeReportAndIntegration(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake CLI")
	}
	for _, attached := range []bool{true, false} {
		name := "headless"
		if attached {
			name = "attached"
		}
		t.Run(name, func(t *testing.T) { testWorkerWorktree(t, attached) })
	}
}
func testWorkerWorktree(t *testing.T, attached bool) {
	root := initTestGitRepo(t)
	bin := t.TempDir()
	// The test executable never calls a model. It stays alive until the host
	// simulates an explicit report from its pane.
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte(`#!/bin/sh
printf '%s' "$DODO_DISPATCH_ID" > result.txt
exec sleep 30
`), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	m := NewWorkspaceManager(ManagerOptions{Root: root, Config: config.Default(), InboxPath: filepath.Join(t.TempDir(), "inbox", "test.jsonl")})
	defer m.Close()
	m.SetUIAttached(attached)
	found, err := m.backend.ToolResolver().Resolve(toolpath.ResolveRequest{Primary: toolpath.Candidate{Command: "codex"}, DisallowBatch: true})
	if err != nil || found.Path != filepath.Join(bin, "codex") {
		t.Fatalf("expected fake executable: %s %v", found.Path, err)
	}
	invoke := func(q o.Request) o.Response {
		t.Helper()
		res, err := m.Orchestrate(t.Context(), q)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	start := invoke(o.Request{Op: "worker.start", Agent: "codex", Spec: "no model", RequestID: "first"})
	var d *o.Dispatch
	until := time.Now().Add(10 * time.Second)
	for {
		d = invoke(o.Request{Op: "task.show", ID: start.TaskID}).Tasks[0].Current()
		if d.Status == "failed" || time.Now().After(until) {
			t.Fatalf("worker failed %+v %+v", d, d.Result)
		}
		if b, err := os.ReadFile(filepath.Join(d.Root, "result.txt")); err == nil && string(b) == d.ID && d.Status == "running" {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if d.Root == root || d.Delivery != "argv" {
		t.Fatal(d)
	}
	if _, err := os.Stat(filepath.Join(root, "result.txt")); !os.IsNotExist(err) {
		t.Fatal("worker wrote to project root")
	}
	msg, err := m.postInboxErr(inbox.Message{To: "task:" + start.TaskID, Kind: "question", Body: "ready?"})
	if err != nil || msg.To != d.Pane {
		t.Fatal(msg, err)
	}
	if _, err = m.muxHook(t.Context(), daemon.MuxHookRequest{Target: d.Pane, Agent: "codex", Event: "Stop"}); err != nil {
		t.Fatal(err)
	}
	if got := invoke(o.Request{Op: "task.show", ID: start.TaskID}).Tasks[0].Status; got != "running" {
		t.Fatal("Stop incorrectly settled task:", got)
	}
	invoke(o.Request{Op: "worker.done", Caller: d.Pane, Dispatch: d.ID, Status: "succeeded", Summary: "ok"})
	if diff := invoke(o.Request{Op: "run.diff", ID: start.RunID}).Output; !strings.Contains(diff, d.ID) {
		t.Fatal(diff)
	}
	wt := invoke(o.Request{Op: "run.integrate", ID: start.RunID}).Output
	if b, err := os.ReadFile(filepath.Join(wt, "result.txt")); err != nil || string(b) != d.ID {
		t.Fatal(err, string(b))
	}
	verify := o.Request{Op: "run.verify", ID: start.RunID}
	invoke(verify)
	if err := os.WriteFile(filepath.Join(wt, "new.txt"), []byte("bad   \n"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Orchestrate(t.Context(), verify); err == nil || !strings.Contains(err.Error(), "new.txt") {
		t.Fatalf("missed untracked whitespace: %v", err)
	}
	staged, err := workerGit(t.Context(), wt, "", nil, "diff", "--cached", "--name-only")
	if err != nil || len(staged) != 0 {
		t.Fatalf("real index changed %s %v", staged, err)
	}
}

// A program launched directly into the PTY is its own foreground group.
// Simulate a CLI with bracketed paste, without calling a model.
func TestDirectProgramReceivesWake(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("local process groups")
	}
	root := t.TempDir()
	m := NewWorkspaceManager(ManagerOptions{Root: root, Config: config.Default(), InboxPath: filepath.Join(t.TempDir(), "inbox", "test.jsonl")})
	defer m.Close()
	program := filepath.Join(root, "cli")
	if err := os.WriteFile(program, []byte(`#!/bin/bash
printf '\033[?2004h'
exec -a codex /bin/cat > received
`), 0755); err != nil {
		t.Fatal(err)
	}
	p, _ := m.NewProgramTabIn(m.ActiveWorkspace().ID, program, "codex", false)
	if p == nil {
		t.Fatal("no pane")
	}
	w := workerRuntime{m}
	until := time.Now().Add(5 * time.Second)
	for {
		_, s, _ := w.target(p.UID)
		if s != nil && s.BracketedPasteEnabled() {
			if s.IsShellIdle() || !s.IsCommandRunning() {
				t.Fatal("direct CLI reported as idle shell")
			}
			break
		}
		if time.Now().After(until) {
			t.Fatal("no PTY readiness")
		}
		time.Sleep(10 * time.Millisecond)
	}
	_, pty, _ := w.target(p.UID)
	m.orch.sessions.Store(p.UID, managedSession{pty: pty, agent: "codex", hook: "original"})
	p.SetExternalAgent(&ExternalAgentStatus{Agent: "codex", SessionID: "replacement", State: "completed", UpdatedAt: time.Now().Add(-2 * time.Second)})
	if w.Wake(t.Context(), p.UID, "stale") {
		t.Fatal("woke replacement session")
	}
	p.SetExternalAgent(&ExternalAgentStatus{Agent: "claude", State: "completed", UpdatedAt: time.Now().Add(-2 * time.Second)})
	if w.Wake(t.Context(), p.UID, "wrong") {
		t.Fatal("woke wrong program")
	}
	p.SetExternalAgent(&ExternalAgentStatus{Agent: "codex", SessionID: "original", State: "completed", UpdatedAt: time.Now().Add(-2 * time.Second)})
	for !w.Wake(t.Context(), p.UID, "receipt") {
		if time.Now().After(until) {
			t.Fatal("did not wake direct CLI")
		}
		time.Sleep(20 * time.Millisecond)
	}
	for {
		b, _ := os.ReadFile(filepath.Join(root, "received"))
		if strings.Contains(string(b), "receipt") {
			break
		}
		if time.Now().After(until) {
			t.Fatal("wake not received")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestWorkerWakeIgnoresPassiveActivityAfterIdleAndProtectsDraft(t *testing.T) {
	m := NewWorkspaceManager(ManagerOptions{Root: t.TempDir(), Config: config.Default(), InboxPath: filepath.Join(t.TempDir(), "inbox", "test.jsonl"), SkipTermPTY: true})
	defer m.Close()
	p, _ := m.newTabIn(m.ActiveWorkspace().ID, PaneTerminal, false, terminalSpawnOpts{})
	backend := newGroupTestBackend("pi", 4242)
	sess, err := terminal.StartBackendWithOptions(backend, terminal.StartOptions{Width: 80, Height: 24})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	tab := p.ActiveTerminal()
	tab.VTMu.Lock()
	tab.Session = sess
	tab.VTMu.Unlock()
	sess.Feed([]byte("\x1b[?2004h\x1b[?1004h\x1b[?1000h"))

	m.orch.sessions.Store(p.UID, managedSession{pty: sess, agent: "pi", hook: "s1"})
	p.SetExternalAgent(&ExternalAgentStatus{Agent: "pi", SessionID: "s1", State: "idle", UpdatedAt: time.Now().Add(-2 * time.Second)})

	sess.Paste("previous")
	sess.Key(uv.Key{Code: uv.KeyEnter})
	sess.ResetAutonomousOutput()
	sess.Focus()
	sess.Mouse(uv.MouseClickEvent{X: 2, Y: 1, Button: uv.MouseLeft})
	if err := sess.Resize(90, 25); err != nil {
		t.Fatal(err)
	}
	sess.Blur()
	if !sess.LastInteractionAt().After(sess.LastSubmitAt()) {
		t.Fatal("expected passive UI interaction after idle reset")
	}

	w := workerRuntime{m}
	if !w.Wake(t.Context(), p.UID, "wake-after-ui") {
		t.Fatal("expected Wake to succeed after passive UI activity")
	}
	deadline := time.Now().Add(2 * time.Second)
	for !strings.Contains(backend.String(), "wake-after-ui") {
		if time.Now().After(deadline) {
			t.Fatalf("wake payload not written: %q", backend.String())
		}
		time.Sleep(10 * time.Millisecond)
	}

	sess.ResetAutonomousOutput()
	sess.Key(uv.Key{Code: 'd', Text: "d"})
	if w.Wake(t.Context(), p.UID, "blocked-by-draft") {
		t.Fatal("Wake submitted over pending draft")
	}
	sess.Key(uv.Key{Code: 'c', Mod: uv.ModCtrl})
	if !w.Wake(t.Context(), p.UID, "wake-after-ctrlc") {
		t.Fatal("expected Wake to recover after Ctrl+C")
	}
}
