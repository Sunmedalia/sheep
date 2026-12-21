package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dodo/internal/daemon"
)

func TestInboxCLIOfflineSendListAckClearAndPath(t *testing.T) {
	inboxFile := filepath.Join(t.TempDir(), "inbox.jsonl")

	// 1. Send two messages (broadcast from claude, direct to codex from human).
	var out bytes.Buffer
	code, err := runInboxCLIWithGlobals(muxGlobalOpts{}, []string{
		"send", "--inbox-file", inboxFile, "--from", "claude", "--to", "*", "Build succeeded",
	}, muxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 || !strings.Contains(out.String(), "Posted inbox msg_") {
		t.Fatalf("inbox send 1 failed: code=%d err=%v out=%q", code, err, out.String())
	}

	out.Reset()
	code, err = runInboxCLIWithGlobals(muxGlobalOpts{}, []string{
		"send", "--inbox-file", inboxFile, "--from", "human", "--to", "@codex", "Please review PR #13",
	}, muxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 {
		t.Fatalf("inbox send 2 failed: code=%d err=%v", code, err)
	}

	// 2. List unread for codex in JSON format.
	out.Reset()
	code, err = runInboxCLIWithGlobals(muxGlobalOpts{JSON: true}, []string{
		"list", "--inbox-file", inboxFile, "--to", "codex", "--unread",
	}, muxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 {
		t.Fatalf("inbox list failed: code=%d err=%v", code, err)
	}
	var listResp daemon.MuxInboxResponse
	if err := json.Unmarshal(out.Bytes(), &listResp); err != nil {
		t.Fatalf("unmarshal list json failed: %v\n%s", err, out.String())
	}
	if len(listResp.Messages) != 2 || listResp.Unread != 2 {
		t.Fatalf("expected 2 unread messages for codex, got %+v", listResp)
	}

	// 3. Ack for codex -> codex has 0 unread, human still has 1 unread (claude's broadcast).
	out.Reset()
	code, err = runInboxCLIWithGlobals(muxGlobalOpts{}, []string{
		"ack", "--inbox-file", inboxFile, "--reader", "codex", "--all",
	}, muxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 || !strings.Contains(out.String(), "Marked 2 message(s)") {
		t.Fatalf("inbox ack failed: code=%d err=%v out=%q", code, err, out.String())
	}

	out.Reset()
	code, err = runInboxCLIWithGlobals(muxGlobalOpts{JSON: true}, []string{
		"list", "--inbox-file", inboxFile, "--unread", "--reader", "human",
	}, muxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 {
		t.Fatalf("inbox list human failed: code=%d err=%v", code, err)
	}
	var humanResp daemon.MuxInboxResponse
	_ = json.Unmarshal(out.Bytes(), &humanResp)
	if len(humanResp.Messages) != 1 || humanResp.Messages[0].From != "claude" {
		t.Fatalf("expected human still to see 1 unread broadcast from claude, got %+v", humanResp)
	}

	// 4. Clear inbox explicitly with --all.
	out.Reset()
	code, err = runInboxCLIWithGlobals(muxGlobalOpts{}, []string{
		"clear", "--all", "--inbox-file", inboxFile,
	}, muxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 || !strings.Contains(out.String(), "Cleared 2") {
		t.Fatalf("inbox clear failed: code=%d err=%v out=%q", code, err, out.String())
	}
}

func TestInboxCLIClearWorkspaceScopingOffline(t *testing.T) {
	t.Setenv("DODO_WORKSPACE_ID", "")
	inboxFile := filepath.Join(t.TempDir(), "inbox-clear.jsonl")

	var out bytes.Buffer
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{}, []string{
		"send", "--inbox-file", inboxFile, "--workspace", "1", "--from", "claude", "ws1 message",
	}, muxCLIEnv{Stdout: &out, Stderr: &out}); err != nil || code != 0 {
		t.Fatalf("seed ws1 failed: code=%d err=%v", code, err)
	}
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{}, []string{
		"send", "--inbox-file", inboxFile, "--workspace", "2", "--from", "codex", "ws2 message",
	}, muxCLIEnv{Stdout: &out, Stderr: &out}); err != nil || code != 0 {
		t.Fatalf("seed ws2 failed: code=%d err=%v", code, err)
	}

	// 1. Offline clear with --all=false and no workspace ID must REFUSE to delete.
	out.Reset()
	code, err := runInboxCLIWithGlobals(muxGlobalOpts{}, []string{
		"clear", "--all=false", "--inbox-file", inboxFile,
	}, muxCLIEnv{Stdout: &out, Stderr: &out})
	if err == nil || code == 0 {
		t.Fatalf("expected clear --all=false without workspace to refuse, got code=%d err=%v out=%q", code, err, out.String())
	}
	// Verify both messages are still intact.
	out.Reset()
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{JSON: true}, []string{
		"list", "--inbox-file", inboxFile,
	}, muxCLIEnv{Stdout: &out, Stderr: &out}); err != nil || code != 0 {
		t.Fatalf("list after refused clear failed: %v", err)
	}
	var listResp daemon.MuxInboxResponse
	_ = json.Unmarshal(out.Bytes(), &listResp)
	if len(listResp.Messages) != 2 {
		t.Fatalf("expected both messages preserved after refused clear, got %+v", listResp.Messages)
	}

	// 2. Offline clear with --all=false --workspace 1 deletes ONLY workspace 1 and keeps workspace 2.
	out.Reset()
	code, err = runInboxCLIWithGlobals(muxGlobalOpts{}, []string{
		"clear", "--all=false", "--workspace", "1", "--inbox-file", inboxFile,
	}, muxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 || !strings.Contains(out.String(), "Cleared 1") {
		t.Fatalf("clear --workspace 1 failed: code=%d err=%v out=%q", code, err, out.String())
	}
	out.Reset()
	_, _ = runInboxCLIWithGlobals(muxGlobalOpts{JSON: true}, []string{
		"list", "--inbox-file", inboxFile,
	}, muxCLIEnv{Stdout: &out, Stderr: &out})
	listResp = daemon.MuxInboxResponse{}
	_ = json.Unmarshal(out.Bytes(), &listResp)
	if len(listResp.Messages) != 1 || listResp.Messages[0].WorkspaceID != 2 || listResp.Messages[0].Title != "ws2 message" {
		t.Fatalf("expected workspace 2 message preserved, got %+v", listResp.Messages)
	}

	// 3. Offline list honors --workspace and --all overrides.
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{}, []string{
		"send", "--inbox-file", inboxFile, "--workspace", "1", "--from", "claude", "ws1 back",
	}, muxCLIEnv{Stdout: &out, Stderr: &out}); err != nil || code != 0 {
		t.Fatalf("re-seed ws1 failed: code=%d err=%v", code, err)
	}
	out.Reset()
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{JSON: true}, []string{
		"list", "--inbox-file", inboxFile, "--workspace", "2",
	}, muxCLIEnv{Stdout: &out, Stderr: &out}); err != nil || code != 0 {
		t.Fatalf("list --workspace 2 failed: code=%d err=%v", code, err)
	}
	listResp = daemon.MuxInboxResponse{}
	_ = json.Unmarshal(out.Bytes(), &listResp)
	if len(listResp.Messages) != 1 || listResp.Messages[0].WorkspaceID != 2 {
		t.Fatalf("expected only workspace 2 message, got %+v", listResp.Messages)
	}
	out.Reset()
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{JSON: true}, []string{
		"list", "--inbox-file", inboxFile, "--workspace", "2", "--all",
	}, muxCLIEnv{Stdout: &out, Stderr: &out}); err != nil || code != 0 {
		t.Fatalf("list --all failed: code=%d err=%v", code, err)
	}
	listResp = daemon.MuxInboxResponse{}
	_ = json.Unmarshal(out.Bytes(), &listResp)
	if len(listResp.Messages) != 2 {
		t.Fatalf("expected --all to return both workspaces (2), got %+v", listResp.Messages)
	}
}

func TestInboxCLIAckZeroRejectedAndAckAllStillWorks(t *testing.T) {
	t.Setenv("DODO_WORKSPACE_ID", "")
	inboxFile := filepath.Join(t.TempDir(), "inbox-ack-zero.jsonl")

	var out bytes.Buffer
	for _, msg := range []string{"first unread", "second unread"} {
		if code, err := runInboxCLIWithGlobals(muxGlobalOpts{}, []string{
			"send", "--inbox-file", inboxFile, "--from", "claude", msg,
		}, muxCLIEnv{Stdout: &out, Stderr: &out}); err != nil || code != 0 {
			t.Fatalf("seed failed: code=%d err=%v", code, err)
		}
	}

	// `dodo inbox ack 0` must be rejected and leave both messages unread.
	out.Reset()
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{}, []string{
		"ack", "--inbox-file", inboxFile, "0",
	}, muxCLIEnv{Stdout: &out, Stderr: &out}); err == nil || code == 0 {
		t.Fatalf("expected ack 0 to fail, got code=%d err=%v out=%q", code, err, out.String())
	}
	out.Reset()
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{JSON: true}, []string{
		"list", "--inbox-file", inboxFile, "--unread", "--reader", "human",
	}, muxCLIEnv{Stdout: &out, Stderr: &out}); err != nil || code != 0 {
		t.Fatalf("list after rejected ack 0 failed: code=%d err=%v", code, err)
	}
	var listResp daemon.MuxInboxResponse
	_ = json.Unmarshal(out.Bytes(), &listResp)
	if len(listResp.Messages) != 2 || listResp.Unread != 2 {
		t.Fatalf("expected both messages still unread after ack 0, got %+v", listResp)
	}

	// `dodo inbox ack --up-to 0` must also be rejected.
	out.Reset()
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{}, []string{
		"ack", "--inbox-file", inboxFile, "--up-to", "0",
	}, muxCLIEnv{Stdout: &out, Stderr: &out}); err == nil || code == 0 {
		t.Fatalf("expected ack --up-to 0 to fail, got code=%d err=%v out=%q", code, err, out.String())
	}

	// `dodo inbox ack --all` still marks all messages read.
	out.Reset()
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{}, []string{
		"ack", "--inbox-file", inboxFile, "--reader", "human", "--all",
	}, muxCLIEnv{Stdout: &out, Stderr: &out}); err != nil || code != 0 || !strings.Contains(out.String(), "Marked 2 message(s)") {
		t.Fatalf("expected ack --all to mark 2 messages, got code=%d err=%v out=%q", code, err, out.String())
	}
}

func TestInboxCLIMonotonicIDAcrossClearAndSinceCursor(t *testing.T) {
	t.Setenv("DODO_WORKSPACE_ID", "")
	inboxFile := filepath.Join(t.TempDir(), "inbox-since.jsonl")

	// 1. send A (#1) -> clear --all -> send C (#2) -> list --since 1 sees C.
	var out bytes.Buffer
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{JSON: true}, []string{
		"send", "--inbox-file", inboxFile, "--workspace", "1", "--from", "claude", "A",
	}, muxCLIEnv{Stdout: &out, Stderr: &out}); err != nil || code != 0 {
		t.Fatalf("send A failed: code=%d err=%v", code, err)
	}
	var respA daemon.MuxInboxResponse
	_ = json.Unmarshal(out.Bytes(), &respA)
	if respA.Message == nil || respA.Message.ID != 1 {
		t.Fatalf("expected A to have ID 1, got %+v", respA)
	}

	out.Reset()
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{}, []string{
		"clear", "--all", "--inbox-file", inboxFile,
	}, muxCLIEnv{Stdout: &out, Stderr: &out}); err != nil || code != 0 {
		t.Fatalf("clear --all failed: code=%d err=%v", code, err)
	}

	out.Reset()
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{JSON: true}, []string{
		"send", "--inbox-file", inboxFile, "--workspace", "1", "--from", "claude", "C",
	}, muxCLIEnv{Stdout: &out, Stderr: &out}); err != nil || code != 0 {
		t.Fatalf("send C failed: code=%d err=%v", code, err)
	}
	var respC daemon.MuxInboxResponse
	_ = json.Unmarshal(out.Bytes(), &respC)
	if respC.Message == nil || respC.Message.ID <= respA.Message.ID {
		t.Fatalf("expected C ID > %d after clear --all, got %+v", respA.Message.ID, respC.Message)
	}

	out.Reset()
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{JSON: true}, []string{
		"list", "--inbox-file", inboxFile, "--since", "1",
	}, muxCLIEnv{Stdout: &out, Stderr: &out}); err != nil || code != 0 {
		t.Fatalf("list --since 1 failed: code=%d err=%v", code, err)
	}
	var listResp daemon.MuxInboxResponse
	_ = json.Unmarshal(out.Bytes(), &listResp)
	if len(listResp.Messages) != 1 || listResp.Messages[0].Title != "C" {
		t.Fatalf("expected list --since 1 to return C, got %+v", listResp)
	}

	// 2. send ws2 D (#3) -> clear --workspace 2 -> send ws1 E (#4) -> list --since 3 sees E.
	out.Reset()
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{JSON: true}, []string{
		"send", "--inbox-file", inboxFile, "--workspace", "2", "--from", "codex", "D",
	}, muxCLIEnv{Stdout: &out, Stderr: &out}); err != nil || code != 0 {
		t.Fatalf("send D failed: code=%d err=%v", code, err)
	}
	var respD daemon.MuxInboxResponse
	_ = json.Unmarshal(out.Bytes(), &respD)
	if respD.Message == nil || respD.Message.ID != 3 {
		t.Fatalf("expected D to have ID 3, got %+v", respD.Message)
	}

	out.Reset()
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{}, []string{
		"clear", "--workspace", "2", "--inbox-file", inboxFile,
	}, muxCLIEnv{Stdout: &out, Stderr: &out}); err != nil || code != 0 {
		t.Fatalf("clear --workspace 2 failed: code=%d err=%v", code, err)
	}

	out.Reset()
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{JSON: true}, []string{
		"send", "--inbox-file", inboxFile, "--workspace", "1", "--from", "gemini", "E",
	}, muxCLIEnv{Stdout: &out, Stderr: &out}); err != nil || code != 0 {
		t.Fatalf("send E failed: code=%d err=%v", code, err)
	}
	var respE daemon.MuxInboxResponse
	_ = json.Unmarshal(out.Bytes(), &respE)
	if respE.Message == nil || respE.Message.ID <= respD.Message.ID {
		t.Fatalf("expected E ID > %d after clearing ws2, got %+v", respD.Message.ID, respE.Message)
	}

	out.Reset()
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{JSON: true}, []string{
		"list", "--inbox-file", inboxFile, "--since", "3",
	}, muxCLIEnv{Stdout: &out, Stderr: &out}); err != nil || code != 0 {
		t.Fatalf("list --since 3 failed: code=%d err=%v", code, err)
	}
	listResp = daemon.MuxInboxResponse{}
	_ = json.Unmarshal(out.Bytes(), &listResp)
	if len(listResp.Messages) != 1 || listResp.Messages[0].Title != "E" {
		t.Fatalf("expected list --since 3 to return E, got %+v", listResp)
	}
}

// TestInboxCLIFlagsBeforeSubcommand guards against global (and subcommand)
// flags written before the subcommand silently degrading the command into
// `list`, which exited 0 while dropping the message/ack/clear.
func TestInboxCLIFlagsBeforeSubcommand(t *testing.T) {
	inboxFile := filepath.Join(t.TempDir(), "inbox.jsonl")
	var out bytes.Buffer

	// 1. `--json` before `send` must still send (previously became `list`).
	code, err := runInboxCLIWithGlobals(muxGlobalOpts{}, []string{
		"--json", "send", "--inbox-file", inboxFile, "--from", "claude", "--to", "codex", "--title", "before", "hello",
	}, muxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 {
		t.Fatalf("send with leading --json failed: code=%d err=%v out=%q", code, err, out.String())
	}
	var sendResp daemon.MuxInboxResponse
	if err := json.Unmarshal(out.Bytes(), &sendResp); err != nil {
		t.Fatalf("send with leading --json did not emit a JSON message: %v out=%q", err, out.String())
	}
	if sendResp.Message == nil || sendResp.Message.Title != "before" {
		t.Fatalf("send with leading --json was swallowed (got %+v)", sendResp)
	}

	// 2. A non-global flag before the subcommand is forwarded, not swallowed.
	out.Reset()
	code, err = runInboxCLIWithGlobals(muxGlobalOpts{JSON: true}, []string{
		"--inbox-file", inboxFile, "ack", "--reader", "codex", "--all",
	}, muxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 {
		t.Fatalf("ack with leading --inbox-file failed: code=%d err=%v out=%q", code, err, out.String())
	}
	var ackResp daemon.MuxInboxResponse
	if err := json.Unmarshal(out.Bytes(), &ackResp); err != nil || ackResp.Affected != 1 {
		t.Fatalf("ack with leading --inbox-file was swallowed: affected=%d err=%v out=%q", ackResp.Affected, err, out.String())
	}

	// 3. `path` behind a global flag must print a path, never "(inbox empty)".
	out.Reset()
	code, err = runInboxCLIWithGlobals(muxGlobalOpts{}, []string{
		"--socket", filepath.Join(t.TempDir(), "no-daemon.sock"), "path",
	}, muxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 {
		t.Fatalf("path with leading --socket failed: code=%d err=%v out=%q", code, err, out.String())
	}
	if strings.Contains(out.String(), "(inbox empty)") || !strings.Contains(out.String(), ".jsonl") {
		t.Fatalf("path with leading --socket was swallowed: out=%q", out.String())
	}

	// 4. Bare `--json` (no subcommand) still means `list --json`.
	out.Reset()
	code, err = runInboxCLIWithGlobals(muxGlobalOpts{}, []string{
		"--json", "--inbox-file", inboxFile,
	}, muxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 {
		t.Fatalf("bare --json list failed: code=%d err=%v out=%q", code, err, out.String())
	}
	var listResp daemon.MuxInboxResponse
	if err := json.Unmarshal(out.Bytes(), &listResp); err != nil || len(listResp.Messages) != 1 {
		t.Fatalf("bare --json did not list the inbox: err=%v out=%q", err, out.String())
	}

	// 5. Unknown subcommands still fail loudly instead of listing.
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{}, []string{"bogus"}, muxCLIEnv{Stdout: &out, Stderr: &out}); err == nil || code == 0 {
		t.Fatalf("expected unknown subcommand to fail, got code=%d err=%v", code, err)
	}
}

func TestRound3CLIBugFixes(t *testing.T) {
	t.Setenv("DODO_WORKSPACE_ID", "")
	inboxFile := filepath.Join(t.TempDir(), "round3-inbox.jsonl")
	var out bytes.Buffer

	// BUG-5: invalid --kind rejected.
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{}, []string{
		"send", "--inbox-file", inboxFile, "--kind", "bogus_kind", "hello",
	}, muxCLIEnv{Stdout: &out, Stderr: &out}); err == nil || code == 0 {
		t.Fatalf("expected invalid --kind to fail, got code=%d err=%v", code, err)
	}

	// Seed 1 valid message.
	out.Reset()
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{}, []string{
		"send", "--inbox-file", inboxFile, "--from", "claude", "valid msg",
	}, muxCLIEnv{Stdout: &out, Stderr: &out}); err != nil || code != 0 {
		t.Fatalf("seed failed: code=%d err=%v", code, err)
	}

	// BUG-6: --limit 0 and --limit -1 rejected.
	for _, lim := range []string{"0", "-1"} {
		out.Reset()
		if code, err := runInboxCLIWithGlobals(muxGlobalOpts{}, []string{
			"list", "--inbox-file", inboxFile, "--limit", lim,
		}, muxCLIEnv{Stdout: &out, Stderr: &out}); err == nil || code == 0 {
			t.Fatalf("expected --limit %s to fail, got code=%d err=%v", lim, code, err)
		}
	}

	// BUG-7: ack on non-existent ID fails; ack JSON always includes "affected": 0 when already read.
	out.Reset()
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{JSON: true}, []string{
		"ack", "--inbox-file", inboxFile, "99999",
	}, muxCLIEnv{Stdout: &out, Stderr: &out}); err == nil || code == 0 {
		t.Fatalf("expected ack 99999 to fail, got code=%d err=%v out=%q", code, err, out.String())
	}
	out.Reset()
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{JSON: true}, []string{
		"ack", "--inbox-file", inboxFile, "--reader", "human", "--all",
	}, muxCLIEnv{Stdout: &out, Stderr: &out}); err != nil || code != 0 {
		t.Fatalf("first ack --all failed: code=%d err=%v", code, err)
	}
	out.Reset()
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{JSON: true}, []string{
		"ack", "--inbox-file", inboxFile, "--reader", "human", "--all",
	}, muxCLIEnv{Stdout: &out, Stderr: &out}); err != nil || code != 0 {
		t.Fatalf("second ack --all failed: code=%d err=%v", code, err)
	}
	if !strings.Contains(out.String(), `"affected": 0`) {
		t.Fatalf("expected JSON to explicitly contain affected: 0, got:\n%s", out.String())
	}

	// BUG-8: `dodo hook status --json` succeeds and outputs valid JSON.
	out.Reset()
	code, err := runHookCLIWithGlobals(muxGlobalOpts{}, []string{"status", "--json"}, muxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 {
		t.Fatalf("hook status --json failed: code=%d err=%v out=%q", code, err, out.String())
	}
	var hookStatus map[string]any
	if err := json.Unmarshal(out.Bytes(), &hookStatus); err != nil || hookStatus["ok"] != true {
		t.Fatalf("expected valid hook status JSON, got err=%v out=%q", err, out.String())
	}

	// BUG-9: `dodo mux exec "" --json` fails with missing command instead of running `--json`.
	out.Reset()
	if code, err := muxCmdExec(muxGlobalOpts{}, []string{"", "--json"}, muxCLIEnv{Stdout: &out, Stderr: &out}); err == nil || code == 0 || !strings.Contains(err.Error(), "exec requires a command") {
		t.Fatalf("expected mux exec \"\" --json to reject empty command, got code=%d err=%v", code, err)
	}

	// BUG-3 & BUG-4 positional spec detection (canonical refs & UIDs only).
	if !looksLikeTabSpec("t2") || !looksLikeTabSpec("w1:t2") || !looksLikeTabSpec("tb_1234abcd") || !looksLikeTabSpec("previous") || looksLikeTabSpec("t+1") || looksLikeTabSpec("w+1:t1") || looksLikeTabSpec("1") || looksLikeTabSpec("@2") || looksLikeTabSpec("my-tab-name") {
		t.Fatal("looksLikeTabSpec mismatch")
	}
	if !looksLikePaneTargetSpec("w1:t1:p2") || !looksLikePaneTargetSpec("pn_1234abcd") || !looksLikePaneTargetSpec("uid:pn_1234abcd") || !looksLikePaneTargetSpec("ref:w1:t1:p2") || !looksLikePaneTargetSpec("w1:p2") || !looksLikePaneTargetSpec("fix-auth:t2:p3") || !looksLikePaneTargetSpec("w1:tb_1234abcd:p2") || !looksLikePaneTargetSpec("ws_1234abcd:t2:p3") || !looksLikePaneTargetSpec("w1:t2:pn_1234abcd") || looksLikePaneTargetSpec("ref:w+1:t1:p2") || looksLikePaneTargetSpec("w1:p+2") || looksLikePaneTargetSpec("w1:t+1:p2") || looksLikePaneTargetSpec("%2") || looksLikePaneTargetSpec("1b") || looksLikePaneTargetSpec("1:1b") || looksLikePaneTargetSpec("custom title") {
		t.Fatal("looksLikePaneTargetSpec mismatch")
	}

	// Round 4 BUG-2: `dodo mux exec "echo hi" --json` rejects trailing mux flags.
	out.Reset()
	if code, err := muxCmdExec(muxGlobalOpts{}, []string{"echo hi", "--json"}, muxCLIEnv{Stdout: &out, Stderr: &out}); err == nil || code == 0 || !strings.Contains(err.Error(), "must appear before the command") {
		t.Fatalf("expected trailing --json on mux exec to error, got code=%d err=%v", code, err)
	}

	// Round 4 BUG-3: unack & delete on non-existent ID fail just like ack & get.
	out.Reset()
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{JSON: true}, []string{
		"unack", "--inbox-file", inboxFile, "99999",
	}, muxCLIEnv{Stdout: &out, Stderr: &out}); err == nil || code == 0 {
		t.Fatalf("expected unack 99999 to fail, got code=%d err=%v", code, err)
	}
	out.Reset()
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{JSON: true}, []string{
		"delete", "--inbox-file", inboxFile, "99999",
	}, muxCLIEnv{Stdout: &out, Stderr: &out}); err == nil || code == 0 {
		t.Fatalf("expected delete 99999 to fail, got code=%d err=%v", code, err)
	}

	// Round 4 BUG-4: inbox list reports total & truncated in JSON and human output when capped by limit.
	for i := 0; i < 4; i++ {
		out.Reset()
		_, _ = runInboxCLIWithGlobals(muxGlobalOpts{}, []string{
			"send", "--inbox-file", inboxFile, "--from", "claude", "extra msg",
		}, muxCLIEnv{Stdout: &out, Stderr: &out})
	}
	out.Reset()
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{JSON: true}, []string{
		"list", "--inbox-file", inboxFile, "--limit", "2",
	}, muxCLIEnv{Stdout: &out, Stderr: &out}); err != nil || code != 0 {
		t.Fatalf("list --limit 2 json failed: code=%d err=%v", code, err)
	}
	var truncResp daemon.MuxInboxResponse
	if err := json.Unmarshal(out.Bytes(), &truncResp); err != nil || !truncResp.Truncated || truncResp.Total < 5 || len(truncResp.Messages) != 2 {
		t.Fatalf("expected truncated JSON response with total>=5, got %+v err=%v", truncResp, err)
	}
	out.Reset()
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{}, []string{
		"list", "--inbox-file", inboxFile, "--limit", "2",
	}, muxCLIEnv{Stdout: &out, Stderr: &out}); err != nil || code != 0 || !strings.Contains(out.String(), "use --limit to see more") {
		t.Fatalf("expected human truncation notice, got code=%d err=%v out=%q", code, err, out.String())
	}

	// Round 4 BUG-5: `dodo inbox list -h` prints usage and exits 0.
	out.Reset()
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{}, []string{"list", "-h"}, muxCLIEnv{Stdout: &out, Stderr: &out}); err != nil || code != 0 || !strings.Contains(out.String(), "-limit") {
		t.Fatalf("expected inbox list -h to print usage and exit 0, got code=%d err=%v out=%q", code, err, out.String())
	}

	// Round 4 BUG-6: `dodo mux split -h` prints help and exits 0 without touching any daemon.
	out.Reset()
	if code, err := muxCmdSplit(muxGlobalOpts{}, []string{"-h"}, muxCLIEnv{Stdout: &out, Stderr: &out}); err != nil || code != 0 || !strings.Contains(out.String(), "horizontal") {
		t.Fatalf("expected mux split -h to print help and exit 0, got code=%d err=%v out=%q", code, err, out.String())
	}
}

func TestInboxCLIGeneratedMessageIDsEndToEnd(t *testing.T) {
	t.Setenv("DODO_WORKSPACE_ID", "")
	inboxFile := filepath.Join(t.TempDir(), "gen-id-inbox.jsonl")
	var out bytes.Buffer

	// Send first message and extract its generated msg_<12hex> code.
	code, err := runInboxCLIWithGlobals(muxGlobalOpts{JSON: true}, []string{
		"send", "--inbox-file", inboxFile, "--from", "claude", "--to", "codex", "First generated ID",
	}, muxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 {
		t.Fatalf("send 1 failed: code=%d err=%v out=%q", code, err, out.String())
	}
	var resp1 daemon.MuxInboxResponse
	if err := json.Unmarshal(out.Bytes(), &resp1); err != nil || resp1.Message == nil {
		t.Fatalf("unmarshal send 1 failed: %v out=%q", err, out.String())
	}
	id1 := resp1.Message.DisplayID()
	if !strings.HasPrefix(id1, "msg_") || len(id1) != 16 {
		t.Fatalf("expected 16-char generated msg_ id, got %q", id1)
	}

	// Send a reply referencing the generated ID via --reply-to.
	out.Reset()
	code, err = runInboxCLIWithGlobals(muxGlobalOpts{JSON: true}, []string{
		"send", "--inbox-file", inboxFile, "--from", "codex", "--to", "claude", "--reply-to", id1, "Second reply",
	}, muxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 {
		t.Fatalf("send reply failed: code=%d err=%v out=%q", code, err, out.String())
	}
	var resp2 daemon.MuxInboxResponse
	if err := json.Unmarshal(out.Bytes(), &resp2); err != nil || resp2.Message == nil {
		t.Fatalf("unmarshal reply failed: %v out=%q", err, out.String())
	}
	id2 := resp2.Message.DisplayID()
	if id2 == id1 || !strings.HasPrefix(id2, "msg_") || resp2.Message.ReplyTo != resp1.Message.ID || resp2.Message.ReplyDisplayID() != id1 {
		t.Fatalf("unexpected reply message: %+v", resp2.Message)
	}

	// get, ack, unack, delete all work with generated msg_ ID (and prefix).
	out.Reset()
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{}, []string{
		"get", "--inbox-file", inboxFile, id2[:12],
	}, muxCLIEnv{Stdout: &out, Stderr: &out}); err != nil || code != 0 || !strings.Contains(out.String(), id2) || !strings.Contains(out.String(), id1) {
		t.Fatalf("get by prefix failed: code=%d err=%v out=%q", code, err, out.String())
	}

	out.Reset()
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{}, []string{
		"ack", "--inbox-file", inboxFile, "--reader", "codex", id1,
	}, muxCLIEnv{Stdout: &out, Stderr: &out}); err != nil || code != 0 || !strings.Contains(out.String(), "Marked 1") {
		t.Fatalf("ack by generated id failed: code=%d err=%v out=%q", code, err, out.String())
	}

	out.Reset()
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{}, []string{
		"unack", "--inbox-file", inboxFile, "--reader", "codex", id1,
	}, muxCLIEnv{Stdout: &out, Stderr: &out}); err != nil || code != 0 || !strings.Contains(out.String(), "Marked 1") {
		t.Fatalf("unack by generated id failed: code=%d err=%v out=%q", code, err, out.String())
	}

	out.Reset()
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{}, []string{
		"delete", "--inbox-file", inboxFile, id1,
	}, muxCLIEnv{Stdout: &out, Stderr: &out}); err != nil || code != 0 || !strings.Contains(out.String(), "Deleted 1") {
		t.Fatalf("delete by generated id failed: code=%d err=%v out=%q", code, err, out.String())
	}

	// --since and --up-to accept generated msg_... IDs; nonexistent --reply-to fails; typo before clear does NOT clear!
	out.Reset()
	_, _ = runInboxCLIWithGlobals(muxGlobalOpts{JSON: true}, []string{
		"send", "--inbox-file", inboxFile, "--from", "claude", "--to", "codex", "Third message",
	}, muxCLIEnv{Stdout: &out, Stderr: &out})
	var resp3 daemon.MuxInboxResponse
	_ = json.Unmarshal(out.Bytes(), &resp3)
	id3 := resp3.Message.DisplayID()

	out.Reset()
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{JSON: true}, []string{
		"list", "--inbox-file", inboxFile, "--since", id2,
	}, muxCLIEnv{Stdout: &out, Stderr: &out}); err != nil || code != 0 {
		t.Fatalf("list --since %s failed: code=%d err=%v", id2, code, err)
	}
	var sinceResp daemon.MuxInboxResponse
	_ = json.Unmarshal(out.Bytes(), &sinceResp)
	if len(sinceResp.Messages) != 1 || sinceResp.Messages[0].DisplayID() != id3 {
		t.Fatalf("expected list --since %s to return only %s, got %+v", id2, id3, sinceResp.Messages)
	}

	out.Reset()
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{}, []string{
		"ack", "--inbox-file", inboxFile, "--reader", "claude", "--up-to", id2,
	}, muxCLIEnv{Stdout: &out, Stderr: &out}); err != nil || code != 0 || !strings.Contains(out.String(), "Marked 1") {
		t.Fatalf("ack --up-to %s failed: code=%d err=%v out=%q", id2, code, err, out.String())
	}

	out.Reset()
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{}, []string{
		"send", "--inbox-file", inboxFile, "--reply-to", "msg_000000000000", "bad reply",
	}, muxCLIEnv{Stdout: &out, Stderr: &out}); err == nil || code == 0 {
		t.Fatalf("expected nonexistent --reply-to to fail, got code=%d err=%v", code, err)
	}

	out.Reset()
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{}, []string{
		"typo", "clear", "--all", "--inbox-file", inboxFile,
	}, muxCLIEnv{Stdout: &out, Stderr: &out}); err == nil || code == 0 || !strings.Contains(err.Error(), "unknown inbox subcommand") {
		t.Fatalf("expected 'typo clear --all' to fail as unknown subcommand, got code=%d err=%v", code, err)
	}
	// Verify inbox was NOT wiped by 'typo clear --all'.
	out.Reset()
	_, _ = runInboxCLIWithGlobals(muxGlobalOpts{JSON: true}, []string{
		"list", "--inbox-file", inboxFile,
	}, muxCLIEnv{Stdout: &out, Stderr: &out})
	var afterTypo daemon.MuxInboxResponse
	_ = json.Unmarshal(out.Bytes(), &afterTypo)
	if len(afterTypo.Messages) < 2 {
		t.Fatalf("expected messages preserved after rejected typo command, got %d", len(afterTypo.Messages))
	}
}

func TestInboxScopedMarksAndInput(t *testing.T) {
	for _, k := range []string{"DODO_PANE_UID", "DODO_PANE_REF", "DODO_WORKSPACE_ID", "DODO_WORKER_ID"} {
		t.Setenv(k, "")
	}
	file := filepath.Join(t.TempDir(), "inbox.jsonl")
	run := func(ok bool, args ...string) string {
		t.Helper()
		var out bytes.Buffer
		code, err := runInboxCLIWithGlobals(muxGlobalOpts{}, append([]string{"--inbox-file", file}, args...), muxCLIEnv{Stdout: &out, Stderr: &out, Stdin: strings.NewReader("hello\nworld")})
		if (err == nil && code == 0) != ok {
			t.Fatalf("%q: %v %s", args, err, out.String())
		}
		return out.String()
	}
	run(true, "send", "-w", "1", "--to", "pi-1", "--title", "ANSI\x1b[31mRED", "-")
	run(true, "send", "-w", "2", "--to", "pi-1", "--stdin")
	run(true, "send", "-w", "1", "--to", "pi-2", "private")
	run(true, "send", "-w", "1", "shared")
	run(false, "ack", "--reader", "pi-1")
	run(false, "ack", "--all")
	run(false, "ack", "--reader", "not-a-harness", "--all")
	run(false, "ack", "--reader", "../../etc/passwd", "--all")
	run(false, "send", "--from", "bad\nfake", "message")
	run(false, "send", strings.Repeat("a", 4097))
	run(false, "send", "--title", strings.Repeat("a", 161))
	run(false, "send", "--file", file+".missing", "x")
	if got := run(true, "unread", "--reader", "pi-1", "-w", "1"); strings.Contains(got, "private") || strings.Contains(got, "\x1b") || !strings.Contains(got, "world") {
		t.Fatal(got)
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"count", "--to", "pi-1", "-w", "1"}, "1\n"},
		{[]string{"count", "--to", "pi-1", "-w", "1", "--include-broadcasts"}, "2\n"},
		{[]string{"ack", "--reader", "pi-1", "-w", "1", "--all"}, "Marked 2"},
		{[]string{"count", "--to", "pi-1"}, "1\n"},
		{[]string{"unack", "--reader", "pi-1", "1"}, "Marked 1"},
		{[]string{"unack", "--reader", "pi-1", "--all"}, "Marked 1"},
		{[]string{"delete", "--skip-invalid", "1", "bad", "999"}, "Deleted 1"},
	} {
		if got := run(true, tc.args...); !strings.Contains(got, tc.want) {
			t.Fatal(tc.args, got)
		}
	}

	// List --reader pi-1 without --to must not mark pi-2's private message as unread (*).
	listOut := run(true, "list", "--all", "--reader", "pi-1")
	for _, line := range strings.Split(listOut, "\n") {
		if strings.Contains(line, "private") && strings.HasPrefix(line, "*") {
			t.Fatalf("pi-2 private message should not be starred for pi-1: %q", line)
		}
	}

	// Explicit message IDs and --all-workspaces must work even when $DODO_WORKSPACE_ID=1 is set.
	t.Setenv("DODO_WORKSPACE_ID", "1")
	if got := run(true, "ack", "--reader", "pi-1", "2"); !strings.Contains(got, "Marked 1") {
		t.Fatalf("explicit cross-workspace ack ID should not be blocked by DODO_WORKSPACE_ID=1: %s", got)
	}
	if got := run(true, "unack", "--reader", "pi-1", "--all-workspaces", "--all"); !strings.Contains(got, "Marked 1") {
		t.Fatalf("--all-workspaces should override DODO_WORKSPACE_ID=1: %s", got)
	}

	// Oversized multi-byte UTF-8 body file must report byte limit, not UTF-8 error.
	bigUTF8 := filepath.Join(t.TempDir(), "big.txt")
	if err := os.WriteFile(bigUTF8, []byte(strings.Repeat("中", 2000)), 0o600); err != nil {
		t.Fatal(err)
	}
	var errOut bytes.Buffer
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{}, []string{"--inbox-file", file, "send", "--body-file", bigUTF8}, muxCLIEnv{Stdout: &errOut, Stderr: &errOut}); code == 0 || err == nil || !strings.Contains(err.Error(), "exceeds 4096 bytes") {
		t.Fatalf("expected size limit error for oversized UTF-8 file, got code=%d err=%v", code, err)
	}

	// --file must reject bidi/control characters.
	run(false, "send", "--file", "/tmp/bad\u202ename.txt", "x")

	// watch --for-pane with only DODO_PANE_REF set must still match events whose InboxTo was normalized to pn_...
	ev := daemon.MuxEvent{Type: "inbox.message", WorkspaceID: 1, InboxFrom: "dodo", InboxTo: "pn_abc123", InboxRef: "w1:t2:p5", InboxKind: "message", Text: "hi"}
	if _, ok := matchWatchEvent(ev, 1, true, "", "w1:t2:p5", "pi", "pi", "", "", false); !ok {
		t.Fatal("expected matchWatchEvent to match DODO_PANE_REF via InboxRef")
	}
	if _, ok := matchWatchEvent(ev, 1, true, "", "w1:t1:p1", "pi", "pi", "", "", false); ok {
		t.Fatal("expected matchWatchEvent not to match sibling pane ref")
	}
}

func TestInboxCLISupersedesBroadcastFilterAndBacktickWarning(t *testing.T) {
	t.Setenv("DODO_WORKSPACE_ID", "")
	file := filepath.Join(t.TempDir(), "inbox-opt.jsonl")
	var out, errb bytes.Buffer
	run := func(args ...string) (int, error) {
		out.Reset()
		errb.Reset()
		return runInboxCLIWithGlobals(muxGlobalOpts{}, append([]string{"--inbox-file", file}, args...), muxCLIEnv{Stdout: &out, Stderr: &errb})
	}

	// Broadcast + direct message to dodo.
	if code, err := run("send", "--from", "pi-1", "--to", "*", "--kind", "done", "Turn completed"); err != nil || code != 0 {
		t.Fatalf("broadcast failed: %d %v", code, err)
	}
	if code, err := run("send", "--json", "--from", "pi-1", "--to", "dodo", "Draft with unmatched `backtick"); err != nil || code != 0 {
		t.Fatalf("direct send failed: %d %v", code, err)
	}
	if !strings.Contains(errb.String(), "unmatched backtick") {
		t.Fatalf("expected unmatched backtick warning on stderr, got %q", errb.String())
	}
	var firstResp daemon.MuxInboxResponse
	if err := json.Unmarshal(out.Bytes(), &firstResp); err != nil || firstResp.Message == nil {
		t.Fatalf("decode send failed: %v %s", err, out.String())
	}
	origCode := firstResp.Message.DisplayID()

	// count/unread exclude broadcasts by default for named recipient "dodo".
	if code, err := run("count", "--to", "dodo"); err != nil || code != 0 || strings.TrimSpace(out.String()) != "1" {
		t.Fatalf("expected count --to dodo = 1, got code=%d err=%v out=%q", code, err, out.String())
	}
	if code, err := run("count", "--to", "dodo", "--include-broadcasts"); err != nil || code != 0 || strings.TrimSpace(out.String()) != "2" {
		t.Fatalf("expected count --to dodo --include-broadcasts = 2, got code=%d err=%v out=%q", code, err, out.String())
	}
	if code, err := run("unread", "--to", "dodo"); err != nil || code != 0 || strings.Contains(out.String(), "Turn completed") || !strings.Contains(out.String(), origCode) {
		t.Fatalf("expected unread --to dodo to exclude broadcast, got code=%d err=%v out=%q", code, err, out.String())
	}
	if code, err := run("list", "--to", "dodo", "--direct", "--include-broadcasts"); err == nil || code == 0 {
		t.Fatal("expected --direct + --include-broadcasts to error")
	}

	// Supersede origCode with corrected message.
	if code, err := run("send", "--json", "--from", "pi-1", "--to", "dodo", "--supersedes", origCode, "Corrected body"); err != nil || code != 0 {
		t.Fatalf("supersede send failed: %d %v", code, err)
	}
	var supResp daemon.MuxInboxResponse
	_ = json.Unmarshal(out.Bytes(), &supResp)
	supCode := supResp.Message.DisplayID()

	if code, err := run("unread", "--to", "dodo"); err != nil || code != 0 || strings.Contains(out.String(), "Draft with unmatched") || !strings.Contains(out.String(), "Corrected body") || !strings.Contains(out.String(), "[replaces "+origCode+"]") {
		t.Fatalf("expected unread to collapse superseded message and show replaces tag, got %q", out.String())
	}
	if code, err := run("count", "--to", "dodo"); err != nil || code != 0 || strings.TrimSpace(out.String()) != "1" {
		t.Fatalf("expected count=1 after supersede, got %q", out.String())
	}
	if code, err := run("list", "--to", "dodo", "--include-superseded"); err != nil || code != 0 || !strings.Contains(out.String(), origCode) || !strings.Contains(out.String(), "[superseded by "+supCode+"]") {
		t.Fatalf("expected --include-superseded to show old message, got %q", out.String())
	}
	if code, err := run("get", origCode); err != nil || code != 0 || !strings.Contains(out.String(), "Superseded-By: "+supCode) {
		t.Fatalf("expected get on superseded message to show Superseded-By, got %q", out.String())
	}

	// Inside a Dodo pane (DODO_PANE_UID / DODO_PANE_REF set), offline send preserves PaneRef
	// and `ack` without explicit --reader auto-infers pane reader cleanly.
	t.Setenv("DODO_PANE_UID", "pn_2e36d700")
	t.Setenv("DODO_PANE_REF", "w1:t2:p6")
	if code, err := run("send", "--json", "--to", "pn_2e36d700", "note from sandboxed pane"); err != nil || code != 0 {
		t.Fatalf("pane send failed: %d %v %s", code, err, out.String())
	}
	var paneSendResp daemon.MuxInboxResponse
	_ = json.Unmarshal(out.Bytes(), &paneSendResp)
	if paneSendResp.Message == nil || paneSendResp.Message.PaneRef != "w1:t2:p6" {
		t.Fatalf("expected offline send inside pane to preserve PaneRef=w1:t2:p6, got %+v", paneSendResp.Message)
	}
	if code, err := run("ack", paneSendResp.Message.DisplayID()); err != nil || code != 0 || !strings.Contains(out.String(), "Marked 1") {
		t.Fatalf("expected ack without --reader inside Dodo pane to auto-infer reader, got code=%d err=%v out=%q", code, err, out.String())
	}
}
