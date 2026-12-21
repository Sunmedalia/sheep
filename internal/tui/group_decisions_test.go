package tui

import (
	"strconv"
	"strings"
	"testing"

	"dodo/internal/group"
)

func TestGroupDecisionsSlashCmdAndModal(t *testing.T) {
	a, scr, _, _ := newTestApp(t, 120, 26)
	a.openGroupPane()
	ws := a.mgr.ActiveWorkspace()
	p := ws.ActivePane()
	v := a.groupView(p.ID)
	e, err := a.mgr.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}

	// Empty state modal via /decisions autocomplete + Enter.
	v.input = []rune("/decisions")
	v.cursor = len(v.input)
	a.updateGroupAutocomplete(ws, p, v)
	if v.acMode != "/" || len(v.acItems) != 1 || strings.TrimSpace(v.acItems[0].label) != "/decisions" {
		t.Fatalf("expected /decisions autocomplete item, got mode=%q items=%+v", v.acMode, v.acItems)
	}
	a.handleGroupKey(nil, "enter")
	if a.modal == nil || !strings.Contains(a.modal.Title, "Decisions") {
		t.Fatalf("expected Decisions modal, got %+v", a.modal)
	}
	if len(a.modal.Items) != 0 || len(a.modal.BodyLines) == 0 || !strings.Contains(a.modal.BodyLines[0], "No decisions") {
		t.Fatalf("expected empty decisions message, got items=%d body=%v", len(a.modal.Items), a.modal.BodyLines)
	}
	a.dismissAllModals()

	// Create two rounds with decisions.
	r1, err := e.PostMessage(group.PostInput{GroupRef: v.groupID, SenderType: group.SenderHuman, Body: "first topic"})
	if err != nil {
		t.Fatal(err)
	}
	d1, err := e.PostMessage(group.PostInput{GroupRef: v.groupID, SenderType: group.SenderHuman, ReplyToRef: r1.Message.Code, Intent: "decision", Body: "adopt sqlite"})
	if err != nil {
		t.Fatal(err)
	}
	r2, err := e.PostMessage(group.PostInput{GroupRef: v.groupID, SenderType: group.SenderHuman, Body: "second topic"})
	if err != nil {
		t.Fatal(err)
	}
	d2, err := e.PostMessage(group.PostInput{GroupRef: v.groupID, SenderType: group.SenderHuman, ReplyToRef: r2.Message.Code, Intent: "decision", Body: "keep v4 schema"})
	if err != nil {
		t.Fatal(err)
	}

	// Scope bar shows clickable Decisions chip.
	a.Draw()
	txt := screenText(scr)
	if !strings.Contains(txt, "Decisions 2") {
		t.Fatalf("expected Decisions 2 chip in scope bar:\n%s", txt)
	}
	clickGroupText(t, a, scr, "Decisions 2")
	if a.modal == nil || len(a.modal.Items) != 2 {
		t.Fatalf("expected 2 decisions in modal, got %+v", a.modal)
	}

	// Newest decision appears first with #seq, Round #, and body.
	firstItem := a.modal.Items[0]
	if !strings.Contains(firstItem.Label, "keep v4 schema") || !strings.Contains(firstItem.Detail, "Round #"+strconv.FormatInt(r2.Message.GroupSeq, 10)) || !strings.Contains(firstItem.Detail, d2.Message.Code) {
		t.Fatalf("unexpected newest decision item: %+v", firstItem)
	}
	secondItem := a.modal.Items[1]
	if !strings.Contains(secondItem.Label, "adopt sqlite") || !strings.Contains(secondItem.Detail, "Round #"+strconv.FormatInt(r1.Message.GroupSeq, 10)) || !strings.Contains(secondItem.Detail, d1.Message.Code) {
		t.Fatalf("unexpected older decision item: %+v", secondItem)
	}

	// Activating the older decision focuses Round #1.
	secondItem.Action()
	if v.roundRef != r1.Message.Code {
		t.Fatalf("expected roundRef %s, got %s", r1.Message.Code, v.roundRef)
	}
}
