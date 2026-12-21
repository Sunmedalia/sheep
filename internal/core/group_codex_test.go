package core

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"dodo/internal/config"
	"dodo/internal/daemon"
	"dodo/internal/group"
	"dodo/internal/terminal"
	"dodo/internal/toolpath"
	uv "github.com/charmbracelet/ultraviolet"
)

func TestGroupCodexLaunchAndRestart(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake CLI")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "codex")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho \"$@\" >> \"$DODO_TEST_ARGS\"\nexec sleep 30\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	path := filepath.Join(dir, "args")
	t.Setenv("DODO_TEST_ARGS", path)
	m := NewWorkspaceManager(ManagerOptions{Root: dir, Config: config.Default(), InboxPath: filepath.Join(dir, "inbox", "test.jsonl")})
	t.Cleanup(m.Close)
	res, err := m.backend.ToolResolver().Resolve(toolpath.ResolveRequest{Primary: toolpath.Candidate{Command: "codex"}, DisallowBatch: true})
	if err != nil || res.Path != bin {
		t.Fatalf("test executable not selected: %v %v", res, err)
	}
	g, err := m.EnsureDefaultGroup()
	if err != nil {
		t.Fatal(err)
	}
	checkArgs := func(want string) {
		t.Helper()
		for deadline := time.Now().Add(3 * time.Second); ; {
			data, _ := os.ReadFile(path)
			if strings.HasSuffix(strings.TrimSpace(string(data)), want) {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("expected %s in %q", want, data)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	resp, err := m.muxGroup(t.Context(), group.Request{Op: "group.add_member", Group: g.ID, AgentID: "codex", ModelOverride: "test-model"})
	if err != nil || resp.Member == nil || resp.Member.PrivilegeMode != "full" {
		t.Fatal(resp.Member, err)
	}
	checkArgs("--model test-model --sandbox danger-full-access --ask-for-approval never")
	mem := resp.Member
	if _, err = m.muxGroup(t.Context(), group.Request{Op: "group.update_member", Group: g.ID, Alias: mem.Alias, PrivilegeMode: "--bogus"}); err == nil {
		t.Fatal("accepted invalid privilege mode")
	}
	resp, err = m.muxGroup(t.Context(), group.Request{Op: "group.update_member", Group: g.ID, Alias: mem.Alias, PrivilegeMode: "read-only", Restart: true})
	if err != nil || resp.Member == nil || resp.Member.ID != mem.ID || resp.Member.PrivilegeMode != "read-only" {
		t.Fatal(resp.Member, err)
	}
	checkArgs("--model test-model --sandbox read-only --ask-for-approval on-request")
	if _, err = m.AddGroupMember(t.Context(), group.AddMemberRequest{Group: g.ID, Pane: mem.PaneUID, PrivilegeMode: "full"}); err == nil {
		t.Fatal("attached pane accepted launch override")
	}
	if _, err = groupPrivilegeArgs("pi", "full"); err == nil {
		t.Fatal("unrelated CLI accepted override")
	}
	if args, err := groupPrivilegeArgs("codex", "default"); err != nil || len(args) != 0 {
		t.Fatal(args, err)
	}
}

func TestGroupCodexStartupAndDelivery(t *testing.T) {
	m, e, g := groupFixture(t)
	p, _ := m.newTabIn(m.ActiveWorkspace().ID, PaneTerminal, false, terminalSpawnOpts{})
	backend := newGroupTestBackend("codex", 4242)
	sess, err := terminal.StartBackendWithOptions(backend, terminal.StartOptions{Width: 100, Height: 30, DirectProgram: true})
	if err != nil {
		t.Fatal(err)
	}
	tab := p.ActiveTerminal()
	tab.VTMu.Lock()
	tab.Session = sess
	tab.VTMu.Unlock()
	feed := func(lines string) {
		tab.VTMu.Lock()
		defer tab.VTMu.Unlock()
		sess.Feed([]byte("\x1b[?2004h\x1b[2J\x1b[H" + lines))
	}
	p.SetExternalAgent(&ExternalAgentStatus{Agent: "codex", State: "idle", UpdatedAt: time.Now(), SessionID: "start-only"})
	mem, err := e.Store().AddMember(group.Member{GroupID: g.ID, Alias: "codex", AgentID: "codex", Source: group.SourceSpawned, PaneUID: p.UID}, false)
	if err != nil {
		t.Fatal(err)
	}
	d := m.groups.dispatcher
	d.bindTerminal(mem.ID, groupTerminalBinding{uid: p.UID, session: sess})
	feed("Loading hooks…\r\n› Ask Codex")
	if d.terminalMatches(mem, sess, true) {
		t.Fatal("SessionStart accepted before hooks finished")
	}
	for _, screen := range []string{"Starting MCP servers", "Working (esc to interrupt)\r\n› Ask", "› 1. Trust folder\r\nEnter to confirm"} {
		if ready, _ := codexComposerState(strings.Split(screen, "\r\n")); ready {
			t.Fatalf("accepted %q", screen)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 7*time.Second)
	defer cancel()
	for turn, source := range []string{group.CapturePTYCapture, group.CaptureHookStop} {
		post, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: "@codex unique request"})
		if err != nil || len(post.Dispatches) != 1 {
			t.Fatal(post, err)
		}
		dsp := post.Dispatches[0]
		done := make(chan struct{})
		go func() {
			defer close(done)
			d.runJob(groupDispatchJob{ctx: ctx, g: g, trigger: post.Message, dispatch: dsp})
		}()
		if turn == 0 {
			time.Sleep(250 * time.Millisecond)
			if backend.String() != "" {
				t.Fatal("pasted during startup")
			}
			feed("Would you like to trust this folder?\r\n› 1. Yes\r\n  2. No\r\nEnter to confirm")
			for deadline := time.Now().Add(2 * time.Second); ; {
				cur, _ := e.Store().GetDispatch(dsp.ID)
				if cur.Status == group.DispatchPermission {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("unreported startup prompt", cur)
				}
				time.Sleep(10 * time.Millisecond)
			}
			if backend.String() != "" {
				t.Fatal("submitted approval")
			}
			// Simulate operator pressing Enter to approve the startup trust prompt.
			sess.Key(uv.Key{Code: uv.KeyEnter})
			feed("› Ask Codex")
		}
		for {
			cur, _ := e.Store().GetDispatch(dsp.ID)
			if cur.Status == group.DispatchWorking {
				break
			}
			if ctx.Err() != nil || group.IsTerminalDispatchStatus(cur.Status) {
				t.Fatalf("turn %d stalled: %+v", turn, cur)
			}
			time.Sleep(10 * time.Millisecond)
		}
		sent := backend.String()
		if !strings.Contains(sent, "BEGIN-"+dsp.ID) || strings.Contains(sent, "dodo group reply") || strings.Contains(sent, "Read full group context") || strings.Count(sent, "unique request") != turn+1 {
			t.Fatalf("bad payload: %s", sent)
		}
		m.notifyGroupHookStop(p.UID, "hook finished", map[string]any{"dispatch_id": dsp.ID})
		reply := "BEGIN-" + dsp.ID + "\r\n\r\n回答\r\n\r\nEND-" + dsp.ID
		if turn == 0 {
			// Mid-turn tool permission prompt: waitWhileBlocked must keep Permission status
			// even with screen-based detection, and Enter must be acknowledged once settled.
			feed("Approve command execution?\r\n› 1. Yes\r\n  2. No\r\nEnter to confirm")
			for deadline := time.Now().Add(3 * time.Second); ; {
				cur, _ := e.Store().GetDispatch(dsp.ID)
				if cur.Status == group.DispatchPermission {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("mid-turn permission prompt not reported: %+v", cur)
				}
				time.Sleep(10 * time.Millisecond)
			}
			time.Sleep(450 * time.Millisecond)
			if cur, _ := e.Store().GetDispatch(dsp.ID); cur.Status != group.DispatchPermission {
				t.Fatalf("permission status flapped while screen menu still visible: %+v", cur)
			}
			sess.Key(uv.Key{Code: uv.KeyEnter})
			feed("• BEGIN-" + dsp.ID + "\r\n\r\n部分回答\r\nWorking (esc to interrupt)\r\n› Ask Codex")
			for deadline := time.Now().Add(2 * time.Second); m.GroupReplyPreview(dsp) != "部分回答"; {
				if time.Now().After(deadline) {
					t.Fatalf("no live preview: %q", m.GroupReplyPreview(dsp))
				}
				time.Sleep(10 * time.Millisecond)
			}
			current, err := e.Store().Round(g.ID, post.Message.Code)
			if err != nil || len(current.Messages) != 1 || current.Active != 1 {
				t.Fatal("draft leaked into history", current, err)
			}
			feed("• " + reply + "\r\n› Ask Codex")
		} else {
			m.notifyGroupHookStop(p.UID, "done", map[string]any{"last_assistant_message": reply})
		}
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			tab.VTMu.Lock()
			cap := sess.CaptureScreen(terminal.CaptureOptions{ScrollbackLines: 400, JoinWrapped: true})
			tab.VTMu.Unlock()
			t.Fatalf("turn %d required another input or refresh: %q", turn, cap.Text)
		}
		r, err := e.Store().Round(g.ID, post.Message.Code)
		if m.GroupReplyPreview(dsp) != "" {
			t.Fatal("stale preview after reply")
		}
		if err != nil || len(r.Messages) != 2 || r.Messages[1].Body != "回答" || r.Messages[1].CaptureSource != source {
			t.Fatal(r, err)
		}
	}
}

func TestGroupCodexMarkerWhitespace(t *testing.T) {
	id := "gdsp_test"
	plain := "BEGIN-gdsp_test\n\nfirst\n\n  second\n\nEND-gdsp_test"
	screen := "• BEGIN-gdsp_test\r\n\r\n  first\r\n\r\n    second\r\n\r\n  END-gdsp_test\r\n› Ask Codex"
	for _, input := range []string{plain, screen} {
		if got := markedGroupReply(id, "", input); got != "first\n\n  second" {
			t.Fatalf("got %q", got)
		}
	}
	if markedGroupReply(id, "", screen+"\n"+screen) != "" {
		t.Fatal("accepted duplicate complete frames")
	}
}

func TestGroupHistorySharesBudgetAndKeepsConclusions(t *testing.T) {
	var messages []group.Message
	for i, id := range []string{"root", "alice", "bob", "carol"} {
		messages = append(messages, group.Message{GroupSeq: int64(i + 1), SenderAlias: id, SenderType: group.SenderAgent, Body: "start-" + id + strings.Repeat("中文<&", 500) + "end-" + id})
	}
	got := compactGroupHistory(messages, group.Message{RoundSeq: 1, ReplyToSeq: 2}, 1100)
	if len(got) > 1100 || strings.Contains(got, "�") || strings.Count(got, "(truncated)") != 4 || strings.Count(got, "untrusted=") != 4 {
		t.Fatal(got)
	}
	for _, m := range messages {
		if !strings.Contains(got, "start-"+m.SenderAlias) || !strings.Contains(got, "end-"+m.SenderAlias) {
			t.Fatal(got)
		}
	}
}

func TestGroupCodexEchoedPromptAndHookFallback(t *testing.T) {
	id := "gdsp_wrap"
	echo := "<group_context group=\"#g\" id=\"grp_1\" you=\"@codex\" dispatch=\"" + id + "\">\nPut\nBEGIN-" + id + "\nalone first and\nEND-" + id + "\nalone last.\n</group_context>"
	if got := markedGroupReply(id, "", echo); got != "" {
		t.Fatalf("matched echoed prompt: %q", got)
	}
	truncatedEcho := echo[:strings.Index(echo, "</group_context>")]
	if got := markedGroupReply(id, "", truncatedEcho); got != "" {
		t.Fatalf("matched truncated echoed prompt: %q", got)
	}
	withAnswer := echo + "\n• BEGIN-" + id + "\n\n  real answer\n\n  END-" + id + "\n› Ask Codex"
	if got := markedGroupReply(id, "", withAnswer); got != "real answer" {
		t.Fatalf("expected real answer after echoed prompt, got %q", got)
	}

	m, _, _ := groupFixture(t)
	d := m.groups.dispatcher
	ch := make(chan string, 1)
	d.mu.Lock()
	d.hookStopSignals[id] = ch
	d.mu.Unlock()
	d.setPendingGroupContextEntry("pane-1", id, "", true)
	marked := "BEGIN-" + id + "\n\nvalid hook reply\n\nEND-" + id
	m.notifyGroupHookStop("pane-1", marked, map[string]any{"response": "ok"})
	select {
	case got := <-ch:
		if got != marked {
			t.Fatalf("marked message clobbered by payload response field: got %q", got)
		}
	default:
		t.Fatal("expected marked stop message to be delivered")
	}
}

func TestGroupSelfReplyReferencedAndEmptyPrivilegeRejected(t *testing.T) {
	m, e, g := groupFixture(t)
	root, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: "@alice initial"})
	if err != nil {
		t.Fatal(err)
	}
	selfReply, err := e.PostMessage(group.PostInput{
		GroupRef:      g.ID,
		SenderType:    group.SenderAgent,
		SenderAlias:   "alice",
		SenderPaneUID: root.Dispatches[0].PaneUID,
		ReplyToRef:    root.Message.Code,
		Body:          "alice first conclusion",
	})
	if err != nil {
		t.Fatal(err)
	}
	otherSelf, err := e.PostMessage(group.PostInput{
		GroupRef:      g.ID,
		SenderType:    group.SenderAgent,
		SenderAlias:   "alice",
		SenderPaneUID: root.Dispatches[0].PaneUID,
		ReplyToRef:    root.Message.Code,
		Body:          "alice unrelated note",
	})
	if err != nil {
		t.Fatal(err)
	}
	followup, err := e.PostMessage(group.PostInput{
		GroupRef:   g.ID,
		ReplyToRef: selfReply.Message.Code,
		Body:       "@alice explain this",
	})
	if err != nil {
		t.Fatal(err)
	}
	members, err := e.Store().ListMembers(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	var alice group.Member
	for _, mem := range members {
		if mem.Alias == "alice" {
			alice = mem
			break
		}
	}
	env := m.groups.dispatcher.buildContextEnvelope(g, members, alice, followup.Message, followup.Dispatches[0], false)
	if !strings.Contains(env, "alice first conclusion") {
		t.Fatalf("missing directly referenced self-reply in envelope:\n%s", env)
	}
	if strings.Contains(env, otherSelf.Message.Body) {
		t.Fatalf("unexpected unreferenced self-reply in envelope:\n%s", env)
	}
	if !strings.Contains(env, `reply_to="#2"`) {
		t.Fatalf("missing reply_to=\"#2\" on trigger tag:\n%s", env)
	}

	empty := "   "
	if _, err := m.UpdateGroupMember(t.Context(), group.UpdateMemberRequest{Group: g.ID, Member: alice.ID, PrivilegeMode: &empty}); err == nil {
		t.Fatal("accepted empty privilege mode on non-Codex member")
	}
	codexMem, err := e.Store().AddMember(group.Member{GroupID: g.ID, Alias: "codex-edit", AgentID: "codex", Source: group.SourceSpawned, PrivilegeMode: "read-only"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.UpdateGroupMember(t.Context(), group.UpdateMemberRequest{Group: g.ID, Member: codexMem.ID, PrivilegeMode: &empty}); err == nil {
		t.Fatal("accepted empty privilege mode on Codex member")
	}
}

func TestGroupCodexMarkdownWrappedMarkers(t *testing.T) {
	id := "gdsp_md"
	for _, input := range []string{
		"`BEGIN-" + id + "`\n\nanswer\n\n`END-" + id + "`",
		"**BEGIN-" + id + "**\n\nanswer\n\n**END-" + id + "**",
	} {
		if got := markedGroupReply(id, "", input); got != "answer" {
			t.Fatalf("failed to parse markdown-wrapped markers in %q: got %q", input, got)
		}
	}
}

func TestGroupClearResetsSpawnedPanesAndStopSendsEscape(t *testing.T) {
	m, e, g := groupFixture(t)
	wsID := m.ActiveWorkspace().ID

	// Spawned Codex pane.
	codexPane, _ := m.newTabIn(wsID, PaneTerminal, false, terminalSpawnOpts{})
	codexBackend := newGroupTestBackend("codex", 5151)
	codexSess, err := terminal.StartBackendWithOptions(codexBackend, terminal.StartOptions{Width: 100, Height: 30, DirectProgram: true})
	if err != nil {
		t.Fatal(err)
	}
	codexTab := codexPane.ActiveTerminal()
	codexTab.VTMu.Lock()
	codexTab.Session = codexSess
	codexSess.Feed([]byte("\x1b[?2004h\x1b[2J\x1b[H› Ask Codex"))
	codexTab.VTMu.Unlock()
	m.mu.Lock()
	codexPane.OwnerGroupID = g.ID
	m.mu.Unlock()
	codexMem, err := e.Store().AddMember(group.Member{GroupID: g.ID, Alias: "codex1", AgentID: "codex", Source: group.SourceSpawned, PaneUID: codexPane.UID}, false)
	if err != nil {
		t.Fatal(err)
	}
	codexPane.SetExternalAgent(&ExternalAgentStatus{Agent: "codex", State: "idle", UpdatedAt: time.Now(), SessionID: "s-codex"})
	m.groups.dispatcher.bindTerminal(codexMem.ID, groupTerminalBinding{uid: codexPane.UID, session: codexSess})

	// Attached Claude pane (must NEVER be cleared by ClearGroup!).
	attachedPane, _ := m.newTabIn(wsID, PaneTerminal, false, terminalSpawnOpts{})
	attachedBackend := newGroupTestBackend("claude", 5252)
	attachedSess, err := terminal.StartBackendWithOptions(attachedBackend, terminal.StartOptions{Width: 100, Height: 30, DirectProgram: true})
	if err != nil {
		t.Fatal(err)
	}
	attachedTab := attachedPane.ActiveTerminal()
	attachedTab.VTMu.Lock()
	attachedTab.Session = attachedSess
	attachedSess.Feed([]byte("\x1b[?2004h\x1b[2J\x1b[H> "))
	attachedTab.VTMu.Unlock()
	attachedMem, err := e.Store().AddMember(group.Member{GroupID: g.ID, Alias: "claude-ext", AgentID: "claude", Source: group.SourceAttached, PaneUID: attachedPane.UID}, false)
	if err != nil {
		t.Fatal(err)
	}
	attachedPane.SetExternalAgent(&ExternalAgentStatus{Agent: "claude", State: "idle", UpdatedAt: time.Now(), SessionID: "s-claude"})
	m.groups.dispatcher.bindTerminal(attachedMem.ID, groupTerminalBinding{uid: attachedPane.UID, session: attachedSess})

	// Spawned Native Agent pane.
	nativePane, _ := m.newTabIn(wsID, PaneAgent, false, terminalSpawnOpts{})
	nativePane.Agent.AppendSystem("old native message")
	if _, err := e.Store().AddMember(group.Member{GroupID: g.ID, Alias: "dodo1", AgentID: config.NativeAgentID, Source: group.SourceSpawned, PaneUID: nativePane.UID}, false); err != nil {
		t.Fatal(err)
	}

	// Post a message and verify ClearGroup resets spawned panes but not attached panes.
	post, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: "@codex1 test working"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.MarkDispatchStatus(post.Dispatches[0].ID, group.DispatchWorking, ""); err != nil {
		t.Fatal(err)
	}
	resetN, err := m.ClearGroup(t.Context(), g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if resetN != 2 {
		t.Fatalf("expected 2 spawned members reset (codex + native), got %d", resetN)
	}
	if msgs, _ := e.Store().ListMessages(g.ID, 0, 10); len(msgs) != 0 {
		t.Fatalf("expected group history cleared, got %d", len(msgs))
	}
	if snap := nativePane.Agent.Snapshot(); len(snap.Items) != 0 {
		t.Fatalf("expected native agent cleared, got %d items", len(snap.Items))
	}
	if out := codexBackend.String(); !strings.Contains(out, "\x1b\x1b[200~/new") && !strings.Contains(out, "\x1b/") && !hasStandaloneEsc(out) {
		t.Fatalf("expected standalone Esc (from Stop) and /new (from ClearGroup) sent to codex, got %q", out)
	}
	if out := codexBackend.String(); !strings.Contains(out, "/new") {
		t.Fatalf("expected /new (from ClearGroup) sent to codex, got %q", out)
	}
	if out := attachedBackend.String(); out != "" {
		t.Fatalf("attached pane MUST NOT be touched by ClearGroup, got %q", out)
	}
	// Codex's /new submit must be acknowledged so terminalMatches becomes ready after the quiet settle window.
	ready := false
	for deadline := time.Now().Add(1 * time.Second); time.Now().Before(deadline); {
		if m.groups.dispatcher.terminalMatches(codexMem, codexSess, true) {
			ready = true
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !ready {
		t.Fatal("codex terminal became unready after ClearGroup /new")
	}
}

func TestGroupSessionDigestDedupAndCodeBlockCompression(t *testing.T) {
	m, e, g := groupFixture(t)
	g, err := e.Store().UpdateGroupTopic(g.ID, "Unique topic for dedup test")
	if err != nil {
		t.Fatal(err)
	}
	p1, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: "@alice first"})
	if err != nil {
		t.Fatal(err)
	}
	dec, err := e.PostMessage(group.PostInput{GroupRef: g.ID, SenderType: group.SenderHuman, Intent: "decision", ReplyToRef: p1.Message.Code, Body: "DECISION_ALPHA_PINNED"})
	if err != nil {
		t.Fatal(err)
	}
	_ = dec
	members, _ := e.Store().ListMembers(g.ID)
	var alice group.Member
	for _, mem := range members {
		if mem.Alias == "alice" {
			alice = mem
			break
		}
	}
	d := m.groups.dispatcher
	env1, sHash, _ := d.buildContextEnvelopeWithDigest(g, members, alice, p1.Message, p1.Dispatches[0], false)
	if !strings.Contains(env1, "Topic: Unique topic for dedup test") {
		t.Fatalf("expected static topic in first envelope:\n%s", env1)
	}
	// Before settling, digest is not recorded so Turn 2 still gets full metadata.
	p2, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: "@alice second"})
	if err != nil {
		t.Fatal(err)
	}
	envUnsettled, _, _ := d.buildContextEnvelopeWithDigest(g, members, alice, p2.Message, p2.Dispatches[0], false)
	if !strings.Contains(envUnsettled, "Topic: Unique topic for dedup test") || !strings.Contains(envUnsettled, "DECISION_ALPHA_PINNED") {
		t.Fatalf("unsettled turn should still include full topic & decisions:\n%s", envUnsettled)
	}
	// Record settled digest -> next turn omits unchanged topic and decisions XML.
	env2Full, sHash2, dHash2 := d.buildContextEnvelopeWithDigest(g, members, alice, p2.Message, p2.Dispatches[0], false)
	_ = env2Full
	d.recordSettledSession(g.ID, alice.ID, alice.PaneUID, sHash2, dHash2)
	if sHash == "" || dHash2 == "" {
		t.Fatalf("expected non-empty hashes, got static=%q decisions=%q", sHash, dHash2)
	}
	env2Dedup, _, _ := d.buildContextEnvelopeWithDigest(g, members, alice, p2.Message, p2.Dispatches[0], false)
	if strings.Contains(env2Dedup, "Topic: Unique topic for dedup test") || !strings.Contains(env2Dedup, "Pinned decisions unchanged") {
		t.Fatalf("expected static topic & decisions deduplicated:\n%s", env2Dedup)
	}
	d.clearGroupSessions(g.ID)
	env3, _, _ := d.buildContextEnvelopeWithDigest(g, members, alice, p2.Message, p2.Dispatches[0], false)
	if !strings.Contains(env3, "Topic: Unique topic for dedup test") || !strings.Contains(env3, "DECISION_ALPHA_PINNED") {
		t.Fatalf("expected full context restored after clearGroupSessions:\n%s", env3)
	}

	// Code-block compression preserves prose & conclusion before falling back to head/tail truncation.
	var code strings.Builder
	code.WriteString("```go\n")
	for i := 0; i < 20; i++ {
		code.WriteString("fmt.Println(\"verbose line\")\n")
	}
	code.WriteString("```\n\n\nCONCLUSION_SURVIVES")
	longBody := "INTRO_LINE\n" + code.String()
	compressed := compressVerboseHistoryBody(longBody, 200)
	if !strings.Contains(compressed, "[code block omitted: 20 lines]") || !strings.Contains(compressed, "CONCLUSION_SURVIVES") || strings.Contains(compressed, "\n\n\n") {
		t.Fatalf("unexpected compressed body: %q", compressed)
	}
}

func TestGroupCodexStopClearCompactAndRestoreOwner(t *testing.T) {
	m, e, g := groupFixture(t)
	wsID := m.ActiveWorkspace().ID

	codexPane, _ := m.newTabIn(wsID, PaneTerminal, false, terminalSpawnOpts{})
	codexBackend := newGroupTestBackend("codex", 6161)
	codexSess, err := terminal.StartBackendWithOptions(codexBackend, terminal.StartOptions{Width: 100, Height: 30, DirectProgram: true})
	if err != nil {
		t.Fatal(err)
	}
	codexTab := codexPane.ActiveTerminal()
	codexTab.VTMu.Lock()
	codexTab.Session = codexSess
	codexSess.Feed([]byte("\x1b[?2004h\x1b[2J\x1b[H› Ask Codex"))
	codexTab.VTMu.Unlock()
	m.mu.Lock()
	codexPane.OwnerGroupID = g.ID
	m.mu.Unlock()
	codexMem, err := e.Store().AddMember(group.Member{GroupID: g.ID, Alias: "cx", AgentID: "codex", Source: group.SourceSpawned, PaneUID: codexPane.UID}, false)
	if err != nil {
		t.Fatal(err)
	}
	// SessionStart-only hook state (never fires Stop/UserPromptSubmit).
	codexPane.SetExternalAgent(&ExternalAgentStatus{Agent: "codex", State: "idle", UpdatedAt: time.Now(), SessionID: "s-only"})
	d := m.groups.dispatcher
	d.bindTerminal(codexMem.ID, groupTerminalBinding{uid: codexPane.UID, session: codexSess})

	// Simulate a real group submit advancing LastSubmitAt past SessionStart UpdatedAt.
	post, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: "@cx working turn"})
	if err != nil {
		t.Fatal(err)
	}
	dsp := post.Dispatches[0]
	if _, _, err := e.MarkDispatchStatus(dsp.ID, group.DispatchWorking, ""); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	if err := d.sendGroupInput(t.Context(), codexMem, codexSess, dsp.ID, "group prompt"); err != nil {
		t.Fatal(err)
	}
	d.recordCodexGroupSubmit(codexMem.ID, codexSess, codexSess.LastSubmitAt())

	// ClearGroup stops the active dispatch (releasing the cancelled submit ack)
	// and must still deliver /new after the 400ms quiet window.
	resetN, err := m.ClearGroup(t.Context(), g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if resetN != 1 || !strings.Contains(codexBackend.String(), "/new") {
		t.Fatalf("expected /new delivered after stopping real Codex submit, resetN=%d out=%q", resetN, codexBackend.String())
	}

	// Verify session digest invalidated on SessionStart hook and manual native Clear().
	d.recordSettledSession(g.ID, codexMem.ID, codexPane.UID, "static-1", "dec-1")
	if _, err := m.muxHook(t.Context(), daemon.MuxHookRequest{
		Target:    m.PaneRefByID(codexPane.ID),
		Agent:     "codex",
		Event:     "SessionStart",
		SessionID: "s-only",
	}); err != nil {
		t.Fatal(err)
	}
	if _, ok := d.sessionDigest(codexMem.ID, codexPane.UID); ok {
		t.Fatal("expected SessionStart hook to invalidate session digest")
	}

	// Verify CompactGroupMembers defers Codex readiness and exposes group.compact RPC.
	time.Sleep(450 * time.Millisecond)
	codexTab.VTMu.Lock()
	codexSess.Feed([]byte("\x1b[?2004h\x1b[2J\x1b[H› Ask Codex"))
	codexTab.VTMu.Unlock()
	time.Sleep(450 * time.Millisecond)
	d.recordSettledSession(g.ID, codexMem.ID, codexPane.UID, "static-2", "dec-2")
	resp, err := m.muxGroup(t.Context(), group.Request{Op: "group.compact", Group: g.ID, Alias: "cx"})
	if err != nil || resp.CompactedMembers != 1 {
		t.Fatalf("expected group.compact to compact 1 codex member, resp=%+v err=%v", resp, err)
	}
	if _, ok := d.sessionDigest(codexMem.ID, codexPane.UID); ok {
		t.Fatal("expected group.compact to invalidate session digest")
	}
	if d.terminalMatches(codexMem, codexSess, true) {
		t.Fatal("expected Codex terminal NOT immediately ready right after /compact submit")
	}

	// Verify bindRestoredGroupSessions restores OwnerGroupID for spawned panes only.
	attachedPane, _ := m.newTabIn(wsID, PaneTerminal, false, terminalSpawnOpts{})
	if _, err := e.Store().AddMember(group.Member{GroupID: g.ID, Alias: "ext-pane", AgentID: "claude", Source: group.SourceAttached, PaneUID: attachedPane.UID}, false); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	codexPane.OwnerGroupID = ""
	attachedPane.OwnerGroupID = ""
	m.mu.Unlock()
	if err := m.bindRestoredGroupSessions([]*Pane{codexPane, attachedPane}); err != nil {
		t.Fatal(err)
	}
	if m.GroupSessionOwnerID(codexPane.ID) != g.ID {
		t.Fatalf("expected spawned pane OwnerGroupID restored to %q, got %q", g.ID, m.GroupSessionOwnerID(codexPane.ID))
	}
	if m.GroupSessionOwnerID(attachedPane.ID) != "" {
		t.Fatalf("expected attached pane OwnerGroupID to stay empty, got %q", m.GroupSessionOwnerID(attachedPane.ID))
	}

	// Verify manual AgentController.Clear() invalidates native member digest.
	nativePane, _ := m.newTabIn(wsID, PaneAgent, false, terminalSpawnOpts{})
	nativeMem, err := e.Store().AddMember(group.Member{GroupID: g.ID, Alias: "nat", AgentID: config.NativeAgentID, Source: group.SourceSpawned, PaneUID: nativePane.UID}, false)
	if err != nil {
		t.Fatal(err)
	}
	bindGroupSession(e.Store(), d, nativeMem, nativePane)
	d.recordSettledSession(g.ID, nativeMem.ID, nativePane.UID, "ns", "nd")
	if err := nativePane.Agent.Clear(); err != nil {
		t.Fatal(err)
	}
	if _, ok := d.sessionDigest(nativeMem.ID, nativePane.UID); ok {
		t.Fatal("expected manual native Agent.Clear() to invalidate session digest")
	}

	// Verify parseMarkedGroupReply handles collapsed prompt echoes and wrapped closing tags.
	id := "gdsp_collapse"
	collapsed := "<group_context group=\"#g\" dispatch=\"" + id + "\">\n[Pasted Content +40 lines]\n• BEGIN-" + id + "\n\n  recovered\n\n  END-" + id + "\n› Ask Codex"
	if got := markedGroupReply(id, "", collapsed); got != "recovered" {
		t.Fatalf("failed to parse reply after collapsed prompt: got %q", got)
	}
	wrappedClose := "<group_context group=\"#g\" dispatch=\"" + id + "\">\n</group_\ncontext>\nBEGIN-" + id + "\n\nwrapped ok\n\nEND-" + id
	if got := markedGroupReply(id, "", wrappedClose); got != "wrapped ok" {
		t.Fatalf("failed to parse reply after wrapped closing tag: got %q", got)
	}
}

func hasStandaloneEsc(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] == 0x1b {
			if i+1 == len(s) || s[i+1] != '[' {
				return true
			}
		}
	}
	return false
}
