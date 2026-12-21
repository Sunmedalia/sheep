package tui

import (
	"strings"
	"testing"

	"dodo/internal/group"
)

func TestGroupSwitchGroupDraft(t *testing.T) {
	a, m := newTestGroupApp(t)
	a.openGroupPane()
	v := a.groupView(m.ActiveWorkspace().ActivePane().ID)
	v.input = []rune("first group only")
	v.cursor = len(v.input)
	e, _ := m.GroupEngine()
	g, err := e.Store().CreateGroup("second", "", 1, group.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	a.openGroupPaneWithID(g.ID)
	v2 := a.groupView(m.ActiveWorkspace().ActivePane().ID)
	if len(v2.input) > 0 {
		t.Errorf("draft visible in group %s: %q", g.Name, string(v2.input))
	}
	a.openGroupPane()
	if v2.groupID != g.ID {
		t.Error("reopened group pane reset to default group")
	}
}

func TestGroupRoundFocusAndDecision(t *testing.T) {
	a, m := newTestGroupApp(t)
	a.openGroupPane()
	p := m.ActiveWorkspace().ActivePane()
	v := a.groupView(p.ID)
	e, _ := m.GroupEngine()
	for _, body := range []string{"first", "second"} {
		if _, err := e.PostMessage(group.PostInput{GroupRef: v.groupID, Body: body}); err != nil {
			t.Fatal(err)
		}
	}
	a.handleGroupSlashCmd(p, v, "/round", "1")
	a.handleGroupSlashCmd(p, v, "/decision", "chosen")
	_, _, _, msgs, err := a.resolvePaneGroup(p, v)
	if err != nil || len(msgs) != 2 || msgs[1].Intent != "decision" || msgs[1].RoundSeq != 1 {
		t.Fatal(msgs, err)
	}
	a.handleGroupSlashCmd(p, v, "/round", "all")
	_, _, _, msgs, err = a.resolvePaneGroup(p, v)
	if err != nil || len(msgs) != 3 {
		t.Fatal(msgs, err)
	}
}

func TestGroupTaskRequiresConfirmation(t *testing.T) {
	a, m := newTestGroupApp(t)
	a.openGroupPane()
	p := m.ActiveWorkspace().ActivePane()
	v := a.groupView(p.ID)
	e, _ := m.GroupEngine()
	if _, err := e.Store().AddMember(group.Member{GroupID: v.groupID, Alias: "alice", AgentID: "dodo", PaneUID: "pn_alice"}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := e.PostMessage(group.PostInput{GroupRef: v.groupID, Body: "earlier discussion"}); err != nil {
		t.Fatal(err)
	}
	a.handleGroupSlashCmd(p, v, "/task", "@alice add coverage")
	if a.modal == nil || !a.modal.Confirm {
		t.Fatal("missing task confirmation")
	}
	details := strings.Join(a.modal.BodyLines, " ")
	if !strings.Contains(details, "add coverage") || !strings.Contains(details, "dodo") || strings.Contains(details, "earlier discussion") {
		t.Fatal(details)
	}
}

func TestGroupTaskOptionalDecisionConfirmation(t *testing.T) {
	a, m := newTestGroupApp(t)
	a.openGroupPane()
	p := m.ActiveWorkspace().ActivePane()
	v := a.groupView(p.ID)
	e, _ := m.GroupEngine()
	if _, err := e.Store().AddMember(group.Member{GroupID: v.groupID, Alias: "alice", AgentID: "dodo", PaneUID: "pn_alice"}, false); err != nil {
		t.Fatal(err)
	}
	root, err := e.PostMessage(group.PostInput{GroupRef: v.groupID, SenderType: group.SenderHuman, Body: "earlier discussion"})
	if err != nil {
		t.Fatal(err)
	}
	// Peer reply and agent message spoofing Intent="decision" must never be included.
	if _, err := e.PostMessage(group.PostInput{GroupRef: v.groupID, ReplyToRef: root.Message.Code, SenderType: group.SenderAgent, SenderAlias: "alice", Body: "peer secret suggestion"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.PostMessage(group.PostInput{GroupRef: v.groupID, ReplyToRef: root.Message.Code, SenderType: group.SenderAgent, SenderAlias: "alice", Intent: "decision", Body: "agent fake decision"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.PostMessage(group.PostInput{GroupRef: v.groupID, ReplyToRef: root.Message.Code, SenderType: group.SenderHuman, Intent: "decision", Body: "use table-driven tests"}); err != nil {
		t.Fatal(err)
	}

	a.handleGroupSlashCmd(p, v, "/task", "@alice add coverage")
	if a.modal == nil || !a.modal.Confirm {
		t.Fatal("missing task confirmation")
	}
	details := strings.Join(a.modal.BodyLines, "\n")
	if !strings.Contains(details, "add coverage") || !strings.Contains(details, "use table-driven tests") {
		t.Fatalf("expected instructions and human decision in modal:\n%s", details)
	}
	for _, forbidden := range []string{"earlier discussion", "peer secret suggestion", "agent fake decision"} {
		if strings.Contains(details, forbidden) {
			t.Fatalf("modal leaked forbidden text %q:\n%s", forbidden, details)
		}
	}
	if len(a.modal.Items) != 3 {
		t.Fatalf("expected 3 modal items (instructions only, with decision, cancel), got %d: %+v", len(a.modal.Items), a.modal.Items)
	}
	if !strings.Contains(a.modal.Items[0].Label, "instructions only") || !strings.Contains(a.modal.Items[1].Label, "decision") {
		t.Fatalf("unexpected modal item labels: %+v", a.modal.Items)
	}

	round, err := e.Store().Round(v.groupID, root.Message.Code)
	if err != nil {
		t.Fatal(err)
	}
	decisions := roundHumanDecisions(round)
	if len(decisions) != 1 || decisions[0].Body != "use table-driven tests" {
		t.Fatalf("expected exactly one human decision, got %+v", decisions)
	}
	combined := formatGroupTaskSpec("add coverage", decisions)
	if !strings.Contains(combined, "add coverage") || !strings.Contains(combined, "use table-driven tests") {
		t.Fatalf("unexpected combined spec: %q", combined)
	}
	for _, forbidden := range []string{"earlier discussion", "peer secret suggestion", "agent fake decision"} {
		if strings.Contains(combined, forbidden) {
			t.Fatalf("combined spec leaked forbidden text %q: %q", forbidden, combined)
		}
	}
}

func TestGroupRetryConfirmation(t *testing.T) {
	a, m := newTestGroupApp(t)
	a.openGroupPane()
	p := m.ActiveWorkspace().ActivePane()
	v := a.groupView(p.ID)
	e, _ := m.GroupEngine()
	if _, err := e.Store().AddMember(group.Member{GroupID: v.groupID, Alias: "alice", AgentID: "dodo", PaneUID: "pn_alice"}, false); err != nil {
		t.Fatal(err)
	}
	stub := group.NewEngine(e.Store(), nil)
	r, err := stub.PostMessage(group.PostInput{GroupRef: v.groupID, Body: "@alice review"})
	if err != nil || len(r.Dispatches) != 1 {
		t.Fatal(r, err)
	}
	if _, _, err := stub.MarkDispatchStatus(r.Dispatches[0].ID, group.DispatchTimeout, "timeout"); err != nil {
		t.Fatal(err)
	}
	a.handleGroupSlashCmd(p, v, "/retry", "@alice")
	if a.modal == nil || !a.modal.Confirm || !strings.Contains(strings.Join(a.modal.BodyLines, " "), "@alice review") {
		t.Fatal("expected retry confirmation")
	}
	if ds, err := e.Store().ActiveDispatches(v.groupID); err != nil || len(ds) != 0 {
		t.Fatal("dispatched before confirmation", ds, err)
	}
}

func TestGroupFocusedStop(t *testing.T) {
	a, m := newTestGroupApp(t)
	a.openGroupPane()
	p := m.ActiveWorkspace().ActivePane()
	v := a.groupView(p.ID)
	live, err := m.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}
	e := group.NewEngine(live.Store(), nil)
	_, err = e.Store().AddMember(group.Member{GroupID: v.groupID, Alias: "alice", AgentID: "dodo", PaneUID: "pn_test"}, false)
	if err != nil {
		t.Fatal(err)
	}
	first, err := e.PostMessage(group.PostInput{GroupRef: v.groupID, Body: "@alice first"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := e.PostMessage(group.PostInput{GroupRef: v.groupID, Body: "@alice second"})
	if err != nil {
		t.Fatal(err)
	}
	a.handleGroupSlashCmd(p, v, "/round", first.Message.Code)
	_, _, active, _, err := a.resolvePaneGroup(p, v)
	if err != nil || len(active) != 1 {
		t.Fatal(err, active)
	}
	a.handleGroupSlashCmd(p, v, "/stop", "@alice")
	other, err := e.Store().GetDispatch(second.Dispatches[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	focused, err := e.Store().GetDispatch(first.Dispatches[0].ID)
	if err != nil || focused.Status != group.DispatchCancelled {
		t.Fatal(focused, err)
	}
	if other.Status != group.DispatchQueued {
		t.Fatalf("only round #%d visible, /stop @alice also cancelled hidden round #%d", first.Message.RoundSeq, second.Message.RoundSeq)
	}
}
