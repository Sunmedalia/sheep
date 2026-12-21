package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	uv "github.com/charmbracelet/ultraviolet"

	"dodo/internal/config"
	"dodo/internal/daemon"
	"dodo/internal/group"
	o "dodo/internal/orchestration"
	"dodo/internal/terminal"
	"dodo/internal/toolpath"
)

func groupFixture(t *testing.T) (*WorkspaceManager, *group.Engine, group.Group) {
	dir := t.TempDir()
	m := NewWorkspaceManager(ManagerOptions{Root: dir, Config: config.Default(), InboxPath: filepath.Join(dir, "inbox", "test.jsonl"), SkipTermPTY: true})
	t.Cleanup(m.Close)
	orig, _, err := m.groupEngine()
	if err != nil {
		t.Fatal(err)
	}
	// Share the real SQLite store with the manager, but control delivery manually.
	// No live PTY, model, or external command is used.
	e := group.NewEngine(orig.Store(), nil)
	m.groups.mu.Lock()
	m.groups.engine = e
	m.groups.mu.Unlock()
	g, err := e.Store().CreateGroup("review", "", 1, group.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"alice", "bob"} {
		_, err = e.Store().AddMember(group.Member{Alias: n, PaneUID: "pn_" + n, AgentID: n, GroupID: g.ID}, false)
		if err != nil {
			t.Fatal(err)
		}
	}
	return m, e, g
}

func postWorking(t *testing.T, e *group.Engine, g group.Group, body string) group.Dispatch {
	r, err := e.PostMessage(group.PostInput{GroupRef: g.ID, SenderType: group.SenderHuman, Body: body})
	if err != nil || len(r.Dispatches) != 1 {
		t.Fatal(err, r)
	}
	d := r.Dispatches[0]
	_, _, err = e.MarkDispatchStatus(d.ID, group.DispatchWorking, "")
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestGroupLateStop(t *testing.T) {
	m, e, g := groupFixture(t)
	a := postWorking(t, e, g, "@alice first")
	_, _, ok, err := e.SettleReply(group.SettleInput{DispatchID: a.ID, Body: "answer first"})
	if !ok || err != nil {
		t.Fatal(err)
	}
	b := postWorking(t, e, g, "@alice second")
	disp := m.groups.dispatcher
	ch := make(chan string, 1)
	disp.mu.Lock()
	disp.hookStopSignals[b.ID] = ch
	disp.mu.Unlock()
	disp.setPendingGroupContext(b.PaneUID, b.ID, "second")
	req := daemon.MuxHookRequest{SessionID: "s", Message: "[dispatch " + b.ID + "]", Payload: map[string]any{"turn_id": "turn-b"}}
	if m.takePendingGroupContext(b.PaneUID, req) != "second" {
		t.Fatal("context not bound")
	}
	m.notifyGroupHookStop(a.PaneUID, "late stop from first", nil)
	m.notifyGroupHookStop(a.PaneUID, "late turn", map[string]any{"turn_id": "turn-a", "session_id": "s"})
	m.notifyGroupHookStop(b.PaneUID, "right turn", map[string]any{"turn_id": "turn-b", "session_id": "s"})
	select {
	case got := <-ch:
		if got != "right turn" {
			t.Fatal(got)
		}
	default:
		t.Fatal("missing correlated hook")
	}

	d, _ := e.Store().GetDispatch(b.ID)
	msgs, _ := e.Store().ListMessages(g.ID, 0, 10)
	if d.Status == group.DispatchReplied {
		t.Errorf("second dispatch already replied with %q", msgs[len(msgs)-1].Body)
	}
}

func TestGroupNativeToolMembership(t *testing.T) {
	m, e, g := groupFixture(t)
	d := postWorking(t, e, g, "@bob review")
	raw, _ := json.Marshal(map[string]string{"group": g.ID, "dispatch": d.ID, "body": "reply by alice"})
	out := m.groupTools("pn_alice")[0].Execute(context.Background(), nil, raw)
	updated, _ := e.Store().GetDispatch(d.ID)
	if !out.IsError || updated.Status != group.DispatchWorking {
		t.Errorf("alice settled bob's dispatch: %s", out.Text)
	}
}

func TestGroupPauseAndResume(t *testing.T) {
	m, e, g := groupFixture(t)
	d := postWorking(t, e, g, "@alice test")
	handoff := func(d group.Dispatch) []group.Dispatch {
		peer := "alice"
		if d.MemberAlias == "alice" {
			peer = "bob"
		}
		_, _, ok, err := e.SettleReply(group.SettleInput{DispatchID: d.ID, Body: "@" + peer + " go", HandoffTo: []string{peer}})
		if !ok || err != nil {
			t.Fatal(err)
		}
		active, _ := e.Store().ActiveDispatches(g.ID)
		return active
	}
	for i := 0; i < 3; i++ {
		next := handoff(d)
		if len(next) != 1 {
			t.Fatal("expected one handoff", next)
		}
		d = next[0]
	}
	if len(handoff(d)) != 0 {
		t.Fatal("did not pause")
	}
	r, err := m.muxGroup(context.Background(), group.Request{Op: "group.send", Group: g.ID, CallerPaneUID: "pn_alice", Body: "@bob go"})
	if err == nil && len(r.Dispatches) > 0 {
		t.Errorf("group paused=%t yet group.send scheduled %d dispatch", r.Group.LoopGuard.Paused, len(r.Dispatches))
	}
	_, _ = e.CancelDispatches(g.ID, "")
	c, err := e.ContinueLoop(g.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Dispatches) == 0 {
		t.Fatal("no resumed dispatch")
	}
	first := handoff(c.Dispatches[0])
	if len(first) != 1 {
		t.Fatalf("expected one additional hop, got %d", len(first))
	}
	if ds := handoff(first[0]); len(ds) > 0 {
		t.Errorf("continue(1) still allowed hop %d", ds[0].HopDepth)
	}
}

func TestGroupUnread(t *testing.T) {
	m, e, g := groupFixture(t)
	a := postWorking(t, e, g, "@alice first")
	e.Store().UpdateMemberLastSeen(a.MemberID, a.PaneUID, a.TriggerMsgSeq)
	_, err := e.PostMessage(group.PostInput{GroupRef: g.ID, SenderType: group.SenderHuman, Body: "important note while working"})
	if err != nil {
		t.Fatal(err)
	}
	_, _, _, err = e.SettleReply(group.SettleInput{DispatchID: a.ID, Body: "done"})
	if err != nil {
		t.Fatal(err)
	}
	b := postWorking(t, e, g, "@alice next")
	msgs, _ := e.Store().ListMessages(g.ID, 0, 20)
	mem, _ := e.Store().ListMembers(g.ID)
	for _, self := range mem {
		if self.ID == b.MemberID {
			env := m.groups.dispatcher.buildContextEnvelope(g, mem, self, msgs[len(msgs)-1], b, true)
			if !strings.Contains(env, "important note") {
				t.Errorf("message #2 missing from next envelope, lastSeen=%d", self.LastSeenSeq)
			}
		}
	}
}

func TestGroupEcho(t *testing.T) {
	m, e, g := groupFixture(t)
	d := postWorking(t, e, g, "@alice hello")
	msgs, _ := e.Store().ListMessages(g.ID, 0, 20)
	mem, _ := e.Store().ListMembers(g.ID)
	env := m.groups.dispatcher.buildContextEnvelope(g, mem, mem[0], msgs[0], d, false)
	trigger := buildCompactTriggerLine(g, msgs[0], d, mem[0])
	delta := ExtractPTYReplyDelta(">", fmt.Sprint("> ", env, "\nmy actual reply\n>"), trigger)
	parsed := group.ParseMentions(delta, mem, "alice")
	if delta != "" || len(parsed.Targets) > 0 {
		t.Errorf("inline echo of %d bytes routed reply to %v", len(env), parsed.MentionAliases)
	}
}

func TestGroupAttachUnidentifiedTerminal(t *testing.T) {
	m, _, g := groupFixture(t)
	pane := m.FocusKind(PaneTerminal)
	if pane.DetectedAgentStatus() != nil || pane.ExternalAgentStatus() != nil {
		t.Fatal("unexpected agent")
	}
	member, err := m.AddGroupMember(context.Background(), group.AddMemberRequest{Group: g.ID, Pane: pane.UID, Alias: "test"})
	if err == nil {
		t.Errorf("accepted a terminal with no identified agent: agentID=%s", member.AgentID)
	}
}

func TestGroupSecondManager(t *testing.T) {
	m, e, g := groupFixture(t)
	d := postWorking(t, e, g, "@alice first")
	m2 := NewWorkspaceManager(ManagerOptions{Root: m.root, Config: config.Default(), InboxPath: m.InboxPath(), SkipTermPTY: true})
	defer m2.Close()
	_, err := m2.ListGroups()
	if err != nil {
		t.Fatal(err)
	}
	actual, _ := e.Store().GetDispatch(d.ID)
	if actual.Status != group.DispatchWorking {
		t.Errorf("opening a second manager changed first dispatch to %s: %s", actual.Status, actual.ErrorText)
	}
}

func TestGroupWaitTimeout(t *testing.T) {
	m, _, g := groupFixture(t)
	// The stubbed delivery queue cannot complete before the wait deadline.
	r, err := m.muxGroup(context.Background(), group.Request{Op: "group.send", Group: g.ID, Body: "@alice ping", Wait: true, TimeoutMs: 20})
	if err != nil || r.OK || !r.TimedOut || len(r.Dispatches) != 1 {
		t.Fatalf("timeout: %+v %v", r, err)
	}
	if r.Dispatches[0].Status != group.DispatchQueued {
		t.Errorf("reported OK, status=%s, replies=%d", r.Dispatches[0].Status, len(r.Messages))
	}
}

func TestGroupConcurrentSlotLimit(t *testing.T) {
	m, _, g := groupFixture(t)
	d := m.groups.dispatcher
	g.Policy.MaxParallelAgents = 1
	if !d.acquire(t.Context(), g) {
		t.Fatal("first slot refused")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if d.acquire(ctx, g) {
		t.Fatal("exceeded concurrency limit")
	}
	d.release(g.ID)
	if !d.acquire(t.Context(), g) {
		t.Fatal("slot not released")
	}
	d.release(g.ID)
}

func TestGroupNoOperatorFallback(t *testing.T) {
	m, e, g := groupFixture(t)
	other, err := e.Store().CreateGroup("other", "", 1, group.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	for _, req := range []group.Request{
		{Op: "group.send", Group: other.ID, CallerPaneUID: "pn_alice", Body: "@all cross-group"},
		{Op: "group.send", Group: g.ID, CallerPaneRef: "pn_unknown", Body: "@all stale"},
		{Op: "group.continue", Group: g.ID, CallerPaneRef: "pn_alice"},
		{Op: "group.summarize", Group: g.ID, CallerPaneUID: "pn_alice", Alias: "bob"},
	} {
		if _, err := m.muxGroup(context.Background(), req); err == nil {
			t.Errorf("allowed %+v", req)
		}
	}
	r, err := m.muxGroup(context.Background(), group.Request{Op: "group.send", Group: g.ID, CallerPaneUID: "pn_alice", Body: "@bob note"})
	if err != nil || r.Message == nil || r.Message.SenderType != group.SenderAgent || len(r.Dispatches) != 0 {
		t.Fatal(r, err)
	}
}

type waitingGroupRunner struct {
	agentRunner
	started chan context.Context
}

func (r *waitingGroupRunner) Send(ctx context.Context, prompt string, _ []string) error {
	select {
	case r.started <- ctx:
	case <-ctx.Done():
		return ctx.Err()
	}
	<-ctx.Done()
	return ctx.Err()
}

func (r *waitingGroupRunner) Cancel() {}

func (r *waitingGroupRunner) Close() {}

func liveGroupRunner(t *testing.T) (*WorkspaceManager, *group.Engine, group.Group, *Pane, *waitingGroupRunner) {
	t.Helper()
	m := newTestGroupManager(t, t.TempDir())
	e, err := m.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}
	g, err := e.Store().CreateGroup("test", "", 1, group.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	p := m.ActiveWorkspace().ActivePane()
	if p.Agent == nil {
		t.Fatal("no native pane")
	}
	runner := &waitingGroupRunner{started: make(chan context.Context, 1)}
	p.Agent.mu.Lock()
	p.Agent.runner = runner
	p.Agent.providerID = "local"
	p.Agent.model = "test"
	p.Agent.mu.Unlock()
	_, err = m.AddGroupMember(t.Context(), group.AddMemberRequest{Group: g.ID, Pane: p.UID, Source: group.SourceAttached, Alias: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	return m, e, g, p, runner
}

func startWaitingGroupTurn(t *testing.T, e *group.Engine, g group.Group, r *waitingGroupRunner) (group.Dispatch, context.Context) {
	t.Helper()
	post, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: "@alice first question"})
	if err != nil || len(post.Dispatches) != 1 {
		t.Fatal(post, err)
	}
	select {
	case ctx := <-r.started:
		return post.Dispatches[0], ctx
	case <-time.After(3 * time.Second):
		t.Fatal("native runner not started")
	}
	panic("unreachable")
}

func TestGroupStopAfterPost(t *testing.T) {
	m, e, g, p, r := liveGroupRunner(t)
	d, ctx := startWaitingGroupTurn(t, e, g, r)
	raw, _ := json.Marshal(map[string]string{"group": g.ID, "dispatch": d.ID, "body": "message delivered"})
	out := m.groupTools(p.UID)[0].Execute(ctx, nil, raw)
	if out.IsError {
		t.Fatal(out.Text)
	}
	members, err := e.Store().ListMembers(g.ID)
	if err != nil || len(members) != 1 || members[0].LastSeenSeq != d.TriggerMsgSeq {
		t.Fatal("GroupPost did not acknowledge the original request", members, err)
	}
	ds, err := m.StopGroupDispatches(g.ID, "alice")
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("stopped turn still running")
	}
	cur, err := e.Store().GetDispatch(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cur.Status != group.DispatchReplied || len(ds) != 1 {
		t.Fatalf("after GroupPost, /stop cancelled %d, status=%s, owned turn still active, context err=%v", len(ds), cur.Status, ctx.Err())
	}
}

func TestGroupQueueDeadline(t *testing.T) {
	m, e, g, p, r := liveGroupRunner(t)
	_, _ = startWaitingGroupTurn(t, e, g, r)
	pol := group.DefaultPolicy()
	pol.RoundTimeoutSec = 1
	g2, err := e.Store().CreateGroup("fast", "", 1, pol)
	if err != nil {
		t.Fatal(err)
	}
	_, err = m.AddGroupMember(t.Context(), group.AddMemberRequest{Group: g2.ID, Pane: p.UID, Source: group.SourceAttached, Alias: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	res, err := e.PostMessage(group.PostInput{GroupRef: g2.ID, Body: "@alice quick"})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(4 * time.Second)
	for {
		cur, err := e.Store().GetDispatch(res.Dispatches[0].ID)
		if err != nil {
			t.Fatal(err)
		}
		if cur.Status == group.DispatchTimeout {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("queued dispatch still %s past deadline", cur.Status)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func TestGroupWaitAllFailed(t *testing.T) {
	m := newTestGroupManager(t, t.TempDir())
	e, err := m.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}
	g, err := e.Store().CreateGroup("test", "", 1, group.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.Store().AddMember(group.Member{GroupID: g.ID, Alias: "alice", AgentID: "dodo", PaneUID: "pn_nonexistent"}, false)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := m.muxGroup(t.Context(), group.Request{Op: "group.send", Group: g.ID, Body: "@alice check", Wait: true, TimeoutMs: 1500})
	if err != nil {
		t.Fatal(err)
	}
	if resp.OK || resp.TimedOut || len(resp.Dispatches) != 1 || resp.Dispatches[0].Status != group.DispatchFailed {
		t.Fatalf("incorrect failure receipt: %+v", resp)
	}
}

func TestGroupInvalidModel(t *testing.T) {
	m := newTestGroupManager(t, t.TempDir())
	g, err := m.EnsureDefaultGroup()
	if err != nil {
		t.Fatal(err)
	}
	_, err = m.AddGroupMember(t.Context(), group.AddMemberRequest{Group: g.ID, Source: group.SourceSpawned, AgentID: config.NativeAgentID, Alias: "reviewer", ProviderOverride: "no-such-provider", ModelOverride: "review-model"})
	if err == nil {
		t.Fatal("invalid override accepted")
	}
	ms, err := m.GroupMembers(g.ID)
	if err != nil || len(ms) != 0 {
		t.Fatal(ms, err)
	}
}

func TestGroupSummaryLongResponse(t *testing.T) {
	m, e, g := groupFixture(t)
	start, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: "@all original question"})
	if err != nil {
		t.Fatal(err)
	}
	for i, d := range start.Dispatches {
		body := "first opinion marker"
		if i == 1 {
			body = "second opinion marker" + strings.Repeat("x", 13000)
		}
		if _, _, _, err = e.SettleReply(group.SettleInput{DispatchID: d.ID, Body: body}); err != nil {
			t.Fatal(err)
		}
	}
	sum, err := e.Summarize(g.ID, start.Message.Code, "bob")
	if err != nil {
		t.Fatal(err)
	}
	members, err := e.Store().ListMembers(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, mem := range members {
		if mem.Alias == "bob" {
			prompt := m.groups.dispatcher.buildContextEnvelope(g, members, mem, sum.Message, sum.Dispatches[0], true)
			if !strings.Contains(prompt, "first opinion marker") || !strings.Contains(prompt, "second opinion marker") || !strings.Contains(prompt, "original question") || !strings.Contains(prompt, "truncated") {
				t.Fatalf("summary omitted the question and both reviews; prompt length=%d bytes, truncation notice=%t", len(prompt), strings.Contains(prompt, "truncated"))
			}
		}
	}
}

func TestGroupRemoveRenamed(t *testing.T) {
	m, e, g, p, r := liveGroupRunner(t)
	d, ctx := startWaitingGroupTurn(t, e, g, r)
	_, err := e.Store().UpdateMember(g.ID, "alice", func(mem *group.Member) error { mem.Alias = "newname"; return nil })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.RemoveGroupMember(g.ID, "newname", false); err != nil {
		t.Fatal(err)
	}
	cur, err := e.Store().GetDispatch(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cur.Status != group.DispatchCancelled || ctx.Err() == nil {
		t.Fatalf("removed renamed member, dispatch still %s, turn active=%v", cur.Status, p.Agent.summary().TurnActive)
	}
}

func TestGroupWorkerLaunchFailure(t *testing.T) {
	// An empty, non-Git project can accept a request but cannot create a worktree.
	checkGroupWorkerReceipt(t, newTestGroupManager(t, t.TempDir()), "dodo", "Worker failed")
}

func TestGroupWorkerLaunchSuccess(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake CLI")
	}
	bin := t.TempDir()
	path := filepath.Join(bin, "codex")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexec sleep 30\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	m := NewWorkspaceManager(ManagerOptions{Root: initTestGitRepo(t), Config: config.Default(), InboxPath: filepath.Join(t.TempDir(), "inbox", "test.jsonl")})
	defer m.Close()
	found, err := m.backend.ToolResolver().Resolve(toolpath.ResolveRequest{Primary: toolpath.Candidate{Command: "codex"}, DisallowBatch: true})
	if err != nil || found.Path != path {
		t.Fatalf("expected test executable: %s %v", found.Path, err)
	}
	checkGroupWorkerReceipt(t, m, "codex", "Started")
}

func checkGroupWorkerReceipt(t *testing.T, m *WorkspaceManager, agent, want string) {
	t.Helper()
	e, err := m.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}
	g, err := m.EnsureDefaultGroup()
	if err != nil {
		t.Fatal(err)
	}
	start, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: "design discussion"})
	if err != nil {
		t.Fatal(err)
	}
	out, err := m.StartGroupTask(t.Context(), g.ID, start.Message.Code, o.Request{Op: "worker.start", Agent: agent, Spec: "test task", Worktree: "new", RequestID: group.NewMessageCode()})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(8 * time.Second)
	for {
		r, err := e.Store().Round(g.ID, start.Message.Code)
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Messages) >= 3 {
			if !strings.HasPrefix(r.Messages[1].Body, "Created") || !strings.Contains(r.Messages[1].Body, out.TaskID) || !strings.HasPrefix(r.Messages[2].Body, want) || len(r.Dispatches) != 0 {
				t.Fatal(r)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("missing startup receipt", r)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestGroupAGYReplyWithoutDaemonCommand(t *testing.T) {
	m, e, g := groupFixture(t)
	req, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: "@alice hi"})
	if err != nil || len(req.Dispatches) != 1 {
		t.Fatal(err)
	}
	d := req.Dispatches[0]
	members, _ := e.Store().ListMembers(g.ID)
	self := group.Member{AgentID: "agy", Alias: "alice", ID: d.MemberID}
	dispatcher := m.groups.dispatcher
	prompt := dispatcher.buildContextEnvelope(g, members, self, req.Message, d, false)
	if !strings.Contains(prompt, "BEGIN-"+d.ID) || strings.Contains(prompt, "dodo group reply") || strings.Contains(prompt, "--handoff") {
		t.Fatal(prompt)
	}
	reply := "● BEGIN-" + d.ID + "\r\n你好！\nEND-" + d.ID + "\nstatus"
	for _, bad := range []string{prompt, reply + reply, strings.ReplaceAll(reply, d.ID, "other"), "BEGIN-" + d.ID + "\npartial"} {
		if markedGroupReply(d.ID, "", bad) != "" {
			t.Fatal("accepted ambiguous capture")
		}
	}
	dispatcher.settleFromPTYCapture(d.ID, "", prompt+"\n"+reply, "", true)
	r, err := e.Store().Round(g.ID, req.Message.Code)
	if err != nil || len(r.Messages) != 2 || r.Messages[1].Body != "你好！" || r.Replied != 1 {
		t.Fatal(r, err)
	}
}

func TestGroupPaneCloseClearsMembershipsAndQueues(t *testing.T) {
	m, e, g := groupFixture(t)
	p, err := m.SplitActive(SplitHorizontal, PaneTerminal)
	if err != nil {
		t.Fatal(err)
	}
	other, err := e.Store().CreateGroup("other", "", 1, group.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	var ds []group.Dispatch
	for _, id := range []string{g.ID, other.ID} {
		if _, err = e.Store().AddMember(group.Member{GroupID: id, AgentID: "pi", Alias: "pi", PaneUID: p.UID, Source: group.SourceSpawned}, false); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			res, err := e.PostMessage(group.PostInput{GroupRef: id, Body: "@pi test"})
			if err != nil || len(res.Dispatches) != 1 {
				t.Fatal(res, err)
			}
			ds = append(ds, res.Dispatches...)
		}
	}
	if err = m.ClosePane(p.ID); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(3 * time.Second); ; {
		rows, err := e.Store().FindMembersByPaneUID(p.UID)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("stale member", rows)
		}
		time.Sleep(10 * time.Millisecond)
	}
	for _, d := range ds {
		current, err := e.Store().GetDispatch(d.ID)
		if err != nil || current.Status != group.DispatchCancelled {
			t.Fatal(current, err)
		}
	}
}

func TestGroupLaunchSettings(t *testing.T) {
	for _, tc := range []struct{ agent, level, want string }{
		{"agy", "max", "--model model --effort max"}, {"pi", "off", "--model model --thinking off"}, {"codex", "high", "--model model -c model_reasoning_effort=\"high\""}, {"grok", "low", "--model model --effort low"}, {"opencode", "", "--model model"},
	} {
		args, err := groupLaunchArgs(tc.agent, "model", tc.level)
		if err != nil || strings.Join(args, " ") != tc.want {
			t.Fatal(args, err)
		}
	}
	if _, err := groupLaunchArgs("pi", "model", "wrong"); err == nil {
		t.Fatal("invalid thinking level")
	}
}

func TestGroupRemovalPinnedToMemberID(t *testing.T) {
	m, e, g := groupFixture(t)
	members, err := e.Store().ListMembers(g.ID)
	if err != nil || len(members) != 2 {
		t.Fatal(members, err)
	}
	old := members[0]
	if _, err = e.Store().UpdateMember(g.ID, old.Alias, func(row *group.Member) error { row.Alias = "renamed"; return nil }); err != nil {
		t.Fatal(err)
	}
	replacement, err := e.Store().AddMember(group.Member{GroupID: g.ID, Alias: old.Alias, AgentID: "pi", PaneUID: "pn_new"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.RemoveGroupMemberByID(g.ID, old.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err = m.RemoveGroupMemberByID(g.ID, old.ID, false); err == nil {
		t.Fatal("stale confirmation succeeded")
	}
	rows, err := e.Store().FindMembersByPaneUID(replacement.PaneUID)
	if err != nil || len(rows) != 1 || rows[0].ID != replacement.ID {
		t.Fatal(rows, err)
	}
}

func TestGroupNativeLaunchEffort(t *testing.T) {
	m, _, g := groupFixture(t)
	mem, err := m.AddGroupMember(t.Context(), group.AddMemberRequest{Group: g.ID, AgentID: "dodo", ReasoningEffort: "high"})
	if err != nil {
		t.Fatal(err)
	}
	p := m.ActiveWorkspace().Panes[m.WorkerPaneID(mem.PaneUID)]
	if p == nil || p.Agent == nil || p.Agent.Snapshot().ReasoningEffort != "high" {
		t.Fatal("effort not applied")
	}
}

func TestGroupInteractiveLaunchVariants(t *testing.T) {
	for _, tc := range []struct{ agent, effort, want string }{
		{"amp", "high", "--model model --effort high"},
		{"cline", "xhigh", "--model model --thinking xhigh"},
		{"kimi", "off", "--model model --no-thinking"},
		{"kimi", "on", "--model model --thinking"},
		{"copilot", "medium", "--model model --reasoning-effort medium"},
		{"kiro", "", "chat --model model"},
		{"goose", "", "session"},
		{"omp", "auto", "--model model --thinking=auto"},
		{"kilo", "", "--model model"},
	} {
		args, err := groupLaunchArgs(tc.agent, "model", tc.effort)
		if err != nil || strings.Join(args, " ") != tc.want {
			t.Fatal(tc.agent, args, err)
		}
	}
	path, err := droidGroupSettings("provider/name", "high")
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(path)
	raw, err := os.ReadFile(path)
	if err != nil || strings.TrimSpace(string(raw)) != `{"sessionDefaultSettings":{"model":"provider/name","reasoningEffort":"high"}}` {
		t.Fatal(string(raw), err)
	}
	if runtime.GOOS != "windows" {
		bin := filepath.Join(t.TempDir(), "opencode")
		for _, tc := range []struct{ help, want string }{{"  mini  Start the minimal interactive interface", "mini --model provider/id"}, {"  --model, -m  Model to use", "--model provider/id"}} {
			if err := os.WriteFile(bin, []byte("#!/bin/sh\necho '"+tc.help+"'\n"), 0700); err != nil {
				t.Fatal(err)
			}
			args := openCodeInteractiveArgs(t.Context(), bin, []string{"--model", "provider/id"})
			if strings.Join(args, " ") != tc.want {
				t.Fatal(tc.help, args)
			}
		}
	}
}

func TestGroupAGYStopHookAndCRLF(t *testing.T) {
	m, e, g := groupFixture(t)
	d := postWorking(t, e, g, "@alice check")
	disp := m.groups.dispatcher
	ch := make(chan string, 1)
	disp.mu.Lock()
	disp.hookStopSignals[d.ID] = ch
	disp.mu.Unlock()
	disp.setPendingGroupContextEntry(d.PaneUID, d.ID, "ctx", true)
	req := daemon.MuxHookRequest{SessionID: "conv-1", Message: "[dispatch " + d.ID + "]", Payload: map[string]any{"conversationId": "conv-1"}}
	if m.takePendingGroupContext(d.PaneUID, req) != "ctx" {
		t.Fatal("context not bound")
	}

	// Unmarked Stop, stale markers, and mismatched conversationId must be rejected.
	m.notifyGroupHookStop(d.PaneUID, "", map[string]any{"conversationId": "conv-1", "terminationReason": "NO_TOOL_CALL"})
	m.notifyGroupHookStop(d.PaneUID, "BEGIN-other\r\nstale\r\nEND-other", map[string]any{"conversationId": "conv-1"})
	m.notifyGroupHookStop(d.PaneUID, "BEGIN-"+d.ID+"\r\nwrong\r\nEND-"+d.ID, map[string]any{"conversationId": "conv-2"})
	select {
	case got := <-ch:
		t.Fatalf("unexpected stop delivery: %q", got)
	default:
	}

	// Valid AGY Stop with conversationId and CRLF multiline body delivers and normalizes line endings.
	msg := "BEGIN-" + d.ID + "\r\nline1\r\nline2\r\nEND-" + d.ID + "\r\nfooter"
	m.notifyGroupHookStop(d.PaneUID, "", map[string]any{"conversationId": "conv-1", "last_assistant_message": msg})
	select {
	case got := <-ch:
		parsed := markedGroupReply(d.ID, "", got)
		if parsed != "line1\nline2" || strings.Contains(parsed, "\r") {
			t.Fatalf("got %q want %q", parsed, "line1\\nline2")
		}
	default:
		t.Fatal("missing AGY stop hook delivery")
	}
}

func TestGroupWorkspaceCloseAndOutputBurstCleanup(t *testing.T) {
	m, e, g := groupFixture(t)
	ws2, pVis := m.CreateSharedWorkspace("wt2", PaneTerminal)
	if ws2 == nil || pVis == nil {
		t.Fatal("failed to create second workspace")
	}
	m.mu.Lock()
	pHidden := m.newPaneWithOptsLocked(ws2, ws2.WorkspaceTab, PaneTerminal, terminalSpawnOpts{})
	ws2.WorkspaceTab.Hidden = append(ws2.WorkspaceTab.Hidden, &HiddenPane{
		PaneID: pHidden.ID, Kind: pHidden.Kind, GroupManaged: true, Axis: SplitHorizontal, Ratio: 0.5,
	})
	m.mu.Unlock()

	var ds []group.Dispatch
	for i, p := range []*Pane{pVis, pHidden} {
		alias := fmt.Sprintf("wt%d", i+1)
		if _, err := e.Store().AddMember(group.Member{GroupID: g.ID, AgentID: "pi", Alias: alias, PaneUID: p.UID, Source: group.SourceSpawned}, false); err != nil {
			t.Fatal(err)
		}
		res, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: "@" + alias + " test"})
		if err != nil || len(res.Dispatches) != 1 {
			t.Fatal(res, err)
		}
		ds = append(ds, res.Dispatches...)
	}

	for i := 0; i < 100; i++ {
		m.publishEvent(daemon.MuxEvent{Type: "pane.output", WorkspaceID: ws2.ID, PaneID: pVis.ID, Text: "burst"})
	}
	if err := m.CloseWorkspace(ws2.ID); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 100; i++ {
		m.publishEvent(daemon.MuxEvent{Type: "pane.output", WorkspaceID: ws2.ID, PaneID: pVis.ID, Text: "burst"})
	}

	for deadline := time.Now().Add(3 * time.Second); ; {
		rows1, err1 := e.Store().FindMembersByPaneUID(pVis.UID)
		rows2, err2 := e.Store().FindMembersByPaneUID(pHidden.UID)
		if err1 != nil || err2 != nil {
			t.Fatal(err1, err2)
		}
		if len(rows1) == 0 && len(rows2) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("stale members after workspace close: vis=%v hidden=%v", rows1, rows2)
		}
		time.Sleep(10 * time.Millisecond)
	}
	for _, d := range ds {
		cur, err := e.Store().GetDispatch(d.ID)
		if err != nil || cur.Status != group.DispatchCancelled {
			t.Fatalf("dispatch %s status=%v err=%v", d.ID, cur.Status, err)
		}
	}
}

func TestGroupHideSessionTitleAndKindIsolation(t *testing.T) {
	m, _, g := groupFixture(t)
	ws2, p := m.CreateSharedWorkspace("wt2", PaneTerminal)
	if ws2 == nil || p == nil {
		t.Fatal("failed to create second workspace")
	}
	if err := m.HideGroupSession(p.ID, g.ID); err != nil {
		t.Fatal(err)
	}
	m.mu.RLock()
	grpPane := ws2.Panes[ws2.WorkspaceTab.ActivePaneID]
	m.mu.RUnlock()
	if grpPane == nil || grpPane.Kind != PaneGroup || grpPane.GroupID != g.ID || grpPane.CustomTitle != "#review" {
		t.Fatalf("unexpected fallback group pane: %+v", grpPane)
	}

	// Group-managed hidden terminal must not be hijacked by PaneState/TogglePane(PaneTerminal).
	if st := m.PaneState(PaneTerminal); st != PaneAbsent {
		t.Fatalf("PaneState(PaneTerminal)=%v want PaneAbsent", st)
	}
	toggled := m.TogglePane(PaneTerminal)
	if toggled == nil || toggled.ID == p.ID {
		t.Fatalf("TogglePane(PaneTerminal) hijacked hidden group pane %d", p.ID)
	}

	// Hide the group pane inside its tab, then hide a sole-pane member in another tab of ws2;
	// HideGroupSession must fold into the existing tab instead of creating a duplicate PaneGroup.
	m.mu.Lock()
	grpTab := grpPane.tab
	if err := m.hidePaneLocked(grpPane); err != nil {
		m.mu.Unlock()
		t.Fatal(err)
	}
	m.mu.Unlock()
	solePane, _ := m.newTabIn(ws2.ID, PaneTerminal, false, terminalSpawnOpts{})
	if err := m.HideGroupSession(solePane.ID, g.ID); err != nil {
		t.Fatal(err)
	}
	m.mu.RLock()
	groupPaneCount := 0
	for _, wp := range ws2.Panes {
		if wp != nil && wp.Kind == PaneGroup && wp.GroupID == g.ID {
			groupPaneCount++
		}
	}
	folded := solePane.tab == grpTab
	m.mu.RUnlock()
	if groupPaneCount != 1 || !folded {
		t.Fatalf("expected sole pane folded into existing group tab: groupPaneCount=%d folded=%t", groupPaneCount, folded)
	}
}

func TestGroupMemberModelAndEffortEnrichment(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	m := NewWorkspaceManager(ManagerOptions{Root: dir, Config: cfg, InboxPath: filepath.Join(dir, "inbox", "test.jsonl"), SkipTermPTY: true})
	t.Cleanup(m.Close)

	g, err := m.EnsureDefaultGroup()
	if err != nil {
		t.Fatal(err)
	}
	// Spawned native member persists ReasoningEffort and reflects live updates.
	mem, err := m.AddGroupMember(t.Context(), group.AddMemberRequest{
		Group:           g.ID,
		AgentID:         config.NativeAgentID,
		Alias:           "planner",
		ReasoningEffort: "high",
	})
	if err != nil {
		t.Fatal(err)
	}
	if mem.ReasoningEffort != "high" || mem.EffectiveEffort != "high" {
		t.Fatalf("expected persisted & effective effort high, got %+v", mem)
	}

	paneID := m.WorkerPaneID(mem.PaneUID)
	m.mu.RLock()
	nativePane := m.ActiveWorkspace().Panes[paneID]
	m.mu.RUnlock()
	if nativePane == nil || nativePane.Agent == nil {
		t.Fatal("missing native pane")
	}
	if err := nativePane.Agent.SetReasoningEffort("max"); err != nil {
		t.Fatal(err)
	}

	// External terminal pane receives model & reasoning effort from hook payload.
	termPane, _ := m.newTabIn(m.ActiveWorkspace().ID, PaneTerminal, false, terminalSpawnOpts{})
	tab := termPane.ActiveTerminal()
	sess := terminal.NewPipeSession(io.Discard, 80, 24, nil)
	defer sess.Close()
	tab.Session = sess
	eng, disp, err := m.groupEngine()
	if err != nil {
		t.Fatal(err)
	}
	extMem, err := eng.Store().AddMember(group.Member{
		GroupID:       g.ID,
		Alias:         "ext-codex",
		AgentID:       "codex",
		Source:        group.SourceAttached,
		PaneUID:       termPane.UID,
		ModelOverride: "fallback-model",
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	disp.bindTerminal(extMem.ID, groupTerminalBinding{uid: termPane.UID, session: sess})

	wsID := m.ActiveWorkspace().ID
	if _, err := m.muxHook(context.Background(), daemon.MuxHookRequest{
		Agent:     "codex",
		Event:     "UserPromptSubmit",
		Target:    termPane.ScopeRef(wsID),
		SessionID: "sess-1",
		Payload:   map[string]any{"model": "gpt-5-codex", "reasoning_effort": "xhigh"},
	}); err != nil {
		t.Fatal(err)
	}
	// Subsequent hook without model/effort preserves values for the same session.
	if _, err := m.muxHook(context.Background(), daemon.MuxHookRequest{
		Agent:     "codex",
		Event:     "PreToolUse",
		Tool:      "shell",
		Target:    termPane.ScopeRef(wsID),
		SessionID: "sess-1",
	}); err != nil {
		t.Fatal(err)
	}

	members, err := m.GroupMembers(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	byAlias := map[string]group.Member{}
	for _, mm := range members {
		byAlias[mm.Alias] = mm
	}
	if got := byAlias["planner"]; got.ReasoningEffort != "high" || got.EffectiveEffort != "max" {
		t.Fatalf("planner expected stored=high effective=max, got %+v", got)
	}
	if got := byAlias["ext-codex"]; got.EffectiveModel != "gpt-5-codex" || got.EffectiveEffort != "xhigh" {
		t.Fatalf("ext-codex expected live model/effort gpt-5-codex/xhigh, got %+v", got)
	}

	// Offline member falls back to stored overrides.
	offMem, err := eng.Store().AddMember(group.Member{
		GroupID:         g.ID,
		Alias:           "offline-pi",
		AgentID:         "pi",
		PaneUID:         "pn_offline",
		ModelOverride:   "acme/smart",
		ReasoningEffort: "medium",
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	members, err = m.GroupMembers(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, mm := range members {
		if mm.ID == offMem.ID {
			if mm.EffectiveModel != "acme/smart" || mm.EffectiveEffort != "medium" {
				t.Fatalf("offline member should fall back to stored overrides, got %+v", mm)
			}
		}
	}
}

func TestGroupReopenMemberAfterCloseOrOffline(t *testing.T) {
	dir := t.TempDir()
	m := NewWorkspaceManager(ManagerOptions{Root: dir, Config: config.Default(), InboxPath: filepath.Join(dir, "inbox", "test.jsonl"), SkipTermPTY: true})
	t.Cleanup(m.Close)

	g, err := m.EnsureDefaultGroup()
	if err != nil {
		t.Fatal(err)
	}
	mem, err := m.AddGroupMember(t.Context(), group.AddMemberRequest{
		Group:           g.ID,
		AgentID:         config.NativeAgentID,
		Alias:           "reopenable",
		Role:            "reviewer",
		ReasoningEffort: "high",
	})
	if err != nil {
		t.Fatal(err)
	}
	oldPaneID := m.WorkerPaneID(mem.PaneUID)
	if oldPaneID == 0 {
		t.Fatal("expected spawned pane")
	}
	if err := m.ClosePane(oldPaneID); err != nil {
		t.Fatal(err)
	}

	// Wait for async pane.closed handler to detach (not remove) the member.
	for deadline := time.Now().Add(3 * time.Second); ; {
		members, err := m.GroupMembers(g.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(members) == 1 && members[0].ID == mem.ID && members[0].Status == "offline" && members[0].PaneUID == "" {
			if members[0].ReasoningEffort != "high" || members[0].Role != "reviewer" {
				t.Fatalf("detached member lost config: %+v", members[0])
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected member detached to offline, got %+v", members)
		}
		time.Sleep(10 * time.Millisecond)
	}

	reopened, err := m.ReopenGroupMember(t.Context(), g.ID, mem.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.ID != mem.ID || reopened.Status == "offline" || reopened.PaneUID == "" || reopened.PaneUID == mem.PaneUID {
		t.Fatalf("expected reopened member bound to new live pane: %+v (old=%s)", reopened, mem.PaneUID)
	}
	if reopened.EffectiveEffort != "high" || reopened.Role != "reviewer" {
		t.Fatalf("reopened member lost effort/role: %+v", reopened)
	}

	// Calling ReopenGroupMember on a live member is idempotent.
	same, err := m.ReopenGroupMember(t.Context(), g.ID, mem.ID, nil)
	if err != nil || same.PaneUID != reopened.PaneUID {
		t.Fatalf("reopen live member should be idempotent: got=%+v wantUID=%s err=%v", same, reopened.PaneUID, err)
	}

	// Offline attached member can also be reopened.
	e, err := m.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}
	att, err := e.Store().AddMember(group.Member{
		GroupID: g.ID,
		Alias:   "att-dodo",
		AgentID: config.NativeAgentID,
		Source:  group.SourceAttached,
		PaneUID: "pn_gone",
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	attReopened, err := m.ReopenGroupMember(t.Context(), g.ID, att.Alias, nil)
	if err != nil || attReopened.Status == "offline" || attReopened.PaneRef == "" || attReopened.Source != group.SourceSpawned {
		t.Fatalf("expected offline attached member reopened: %+v err=%v", attReopened, err)
	}
}

func TestGroupIsolatedWorktreesSurviveReopen(t *testing.T) {
	dir := initTestGitRepo(t)
	m := NewWorkspaceManager(ManagerOptions{Root: dir, Config: config.Default(), InboxPath: filepath.Join(dir, "inbox", "test.jsonl"), SkipTermPTY: true})
	t.Cleanup(m.Close)
	g, err := m.EnsureDefaultGroup()
	if err != nil {
		t.Fatal(err)
	}
	add := func() group.Member {
		mem, err := m.AddGroupMember(t.Context(), group.AddMemberRequest{Group: g.ID, AgentID: config.NativeAgentID, Alias: "coder", AutoSuffixAlias: true, WorktreeMode: group.WorktreeIsolated})
		if err != nil {
			t.Fatal(err)
		}
		return mem
	}
	a, b := add(), add()
	if a.WorkspaceUID == b.WorkspaceUID {
		t.Fatalf("%s and %s share isolated workspace %s", a.Alias, b.Alias, a.WorkspaceUID)
	}
	workspace := func(mem group.Member) *Workspace {
		t.Helper()
		for _, ws := range m.Workspaces() {
			if ws.UID == mem.WorkspaceUID && ws.IsWorktree {
				return ws
			}
		}
		t.Fatalf("missing worktree for %s", mem.Alias)
		return nil
	}
	first, second := workspace(a), workspace(b)
	if first.Root == second.Root {
		t.Fatal("new members share a checkout")
	}
	// Close the workspace without deleting its checkout. The alias was
	// auto-suffixed, so looking up the checkout by alias would be incorrect.
	if err := m.CloseWorkspace(second.ID); err != nil {
		t.Fatal(err)
	}
	reopened, err := m.ReopenGroupMember(t.Context(), g.ID, b.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := workspace(reopened).Root; got != second.Root {
		t.Fatalf("reopened in %q, expected %q", got, second.Root)
	}
}

func TestGroupQueuedDispatchDoesNotFollowReopenedPane(t *testing.T) {
	m, live, g, pane, runner := liveGroupRunner(t)
	// Hold an offline request before its worker gets a slot, then bind a live pane.
	store := live.Store()
	bind := func(uid string) {
		t.Helper()
		_, err := store.UpdateMember(g.ID, "alice", func(mem *group.Member) error {
			mem.PaneUID = uid
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	bind("")
	post, err := group.NewEngine(store, nil).PostMessage(group.PostInput{GroupRef: g.ID, Body: "@alice queued"})
	if err != nil || len(post.Dispatches) != 1 {
		t.Fatal(post, err)
	}
	bind(pane.UID)
	_, dispatcher, err := m.groupEngine()
	if err != nil {
		t.Fatal(err)
	}
	job := groupDispatchJob{g: g, trigger: post.Message, dispatch: post.Dispatches[0], ctx: t.Context(), done: make(chan struct{})}
	dispatcher.enqueueOne(job)
	select {
	case <-runner.started:
		t.Fatal("offline request was sent to the new pane")
	case <-job.done:
		d, err := store.GetDispatch(job.dispatch.ID)
		if err != nil || d.Status != group.DispatchCancelled {
			t.Fatal(d, err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("stale dispatch did not settle")
	}
}

type groupTestBackend struct {
	mu    sync.Mutex
	buf   bytes.Buffer
	agent string
	pgid  int
	done  chan struct{}
	once  sync.Once
}

func newGroupTestBackend(agent string, pgid int) *groupTestBackend {
	return &groupTestBackend{agent: agent, pgid: pgid, done: make(chan struct{})}
}

func (b *groupTestBackend) Read([]byte) (int, error) {
	<-b.done
	return 0, io.EOF
}

func (b *groupTestBackend) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *groupTestBackend) Resize(int, int) error { return nil }
func (b *groupTestBackend) Wait() error           { <-b.done; return nil }
func (b *groupTestBackend) Close() error {
	b.once.Do(func() { close(b.done) })
	return nil
}
func (b *groupTestBackend) Inspect(string, string) (terminal.Inspection, bool) {
	return terminal.Inspection{Agent: b.agent, ForegroundPGID: b.pgid}, true
}
func (b *groupTestBackend) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestGroupSendInputIgnoresPassiveUIAndRecoversAfterCtrlC(t *testing.T) {
	m, e, g := groupFixture(t)
	wsID := m.ActiveWorkspace().ID
	termPane, _ := m.newTabIn(wsID, PaneTerminal, false, terminalSpawnOpts{})
	backend := newGroupTestBackend("pi", 4242)
	sess, err := terminal.StartBackendWithOptions(backend, terminal.StartOptions{Width: 80, Height: 24})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	tab := termPane.ActiveTerminal()
	tab.VTMu.Lock()
	tab.Session = sess
	tab.VTMu.Unlock()
	sess.Feed([]byte("\x1b[?2004h\x1b[?1004h\x1b[?1000h"))

	mem, err := e.Store().AddMember(group.Member{
		GroupID: g.ID,
		Alias:   "pi",
		AgentID: "pi",
		Source:  group.SourceAttached,
		PaneUID: termPane.UID,
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	disp := m.groups.dispatcher
	disp.bindTerminal(mem.ID, groupTerminalBinding{uid: termPane.UID, session: sess, processID: 4242, sessionID: "pi-sess-1"})

	idle := func() {
		t.Helper()
		if _, err := m.muxHook(context.Background(), daemon.MuxHookRequest{
			Agent:     "pi",
			Event:     "idle",
			Target:    termPane.ScopeRef(wsID),
			SessionID: "pi-sess-1",
		}); err != nil {
			t.Fatal(err)
		}
	}

	sess.Paste("previous")
	sess.Key(uv.Key{Code: uv.KeyEnter})
	idle()
	sess.Focus()
	sess.Mouse(uv.MouseClickEvent{X: 2, Y: 1, Button: uv.MouseLeft})
	if err := sess.Resize(90, 25); err != nil {
		t.Fatal(err)
	}
	sess.Key(uv.Key{Code: uv.KeyPgUp})
	sess.Blur()
	if !sess.LastInteractionAt().After(sess.LastSubmitAt()) {
		t.Fatal("expected passive UI interaction after idle hook")
	}

	d1 := postWorking(t, e, g, "@pi first")
	if err := disp.sendGroupInput(t.Context(), mem, sess, d1.ID, "first-group-msg"); err != nil {
		t.Fatalf("sendGroupInput after passive UI failed: %v", err)
	}
	if out := backend.String(); !strings.Contains(out, "first-group-msg") || !strings.Contains(out, "\r") {
		t.Fatalf("expected payload and Enter in backend, got %q", out)
	}

	idle()
	sess.Key(uv.Key{Code: 'x', Text: "x"})
	d2 := postWorking(t, e, g, "@pi blocked-by-draft")
	if err := disp.sendGroupInput(t.Context(), mem, sess, d2.ID, "blocked-msg"); !errors.Is(err, terminal.ErrPendingInput) {
		t.Fatalf("expected ErrPendingInput with draft, got %v", err)
	}
	sess.Key(uv.Key{Code: uv.KeyEscape})
	if err := disp.sendGroupInput(t.Context(), mem, sess, d2.ID, "still-blocked"); !errors.Is(err, terminal.ErrPendingInput) {
		t.Fatalf("expected ErrPendingInput after Esc, got %v", err)
	}
	sess.Key(uv.Key{Code: 'c', Mod: uv.ModCtrl})
	if !disp.terminalMatches(mem, sess, true) {
		t.Fatal("expected terminal ready after Ctrl+C")
	}
	if err := disp.sendGroupInput(t.Context(), mem, sess, d2.ID, "recovered-msg"); err != nil {
		t.Fatalf("sendGroupInput after Ctrl+C failed: %v", err)
	}
	if out := backend.String(); !strings.Contains(out, "recovered-msg") {
		t.Fatalf("expected recovered payload in backend, got %q", out)
	}
}
