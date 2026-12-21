package tui

import (
	"strings"
	"testing"
	"time"

	"dodo/internal/core"
	"dodo/internal/group"
)

func TestGroupCouncilSlashArgsAndAutocomplete(t *testing.T) {
	app, mgr := newTestGroupApp(t)
	ws := mgr.ActiveWorkspace()
	app.openGroupPane()
	ap := ws.ActivePane()
	gv := app.groupView(ap.ID)

	// Slash autocomplete includes /critique and /council.
	gv.input = []rune("/c")
	gv.cursor = len(gv.input)
	app.updateGroupAutocomplete(ws, ap, gv)
	foundCrit, foundCouncil := false, false
	for _, it := range gv.acItems {
		name := strings.TrimSpace(it.label)
		if name == "/critique" {
			foundCrit = true
		}
		if name == "/council" {
			foundCouncil = true
		}
	}
	if !foundCrit || !foundCouncil {
		t.Fatalf("expected /critique and /council in autocomplete, got %+v", gv.acItems)
	}

	// parseCritiqueSlashArgs
	targets, roundRef, anon, err := parseCritiqueSlashArgs("@alice @bob 12 --no-anonymous", "")
	if err != nil || len(targets) != 2 || roundRef != "12" || anon {
		t.Fatalf("unexpected parseCritiqueSlashArgs: targets=%v round=%q anon=%v err=%v", targets, roundRef, anon, err)
	}
	targets, roundRef, anon, err = parseCritiqueSlashArgs("", "gmsg_root")
	if err != nil || len(targets) != 0 || roundRef != "gmsg_root" || !anon {
		t.Fatalf("unexpected default parseCritiqueSlashArgs: targets=%v round=%q anon=%v err=%v", targets, roundRef, anon, err)
	}
	if _, _, _, err := parseCritiqueSlashArgs("12 34", ""); err == nil {
		t.Fatal("expected error for extra round ref")
	}

	// parseCouncilSlashArgs
	req, err := parseCouncilSlashArgs("grp_1", "@alice @bob --chair @chair Review auth flow")
	if err != nil {
		t.Fatalf("parseCouncilSlashArgs: %v", err)
	}
	if req.GroupRef != "grp_1" || len(req.Reviewers) != 2 || req.Chair != "chair" || !req.Anonymous || req.Prompt != "Review auth flow" {
		t.Fatalf("unexpected council req: %+v", req)
	}
	if _, err := parseCouncilSlashArgs("grp_1", "@alice --chair @chair missing second"); err == nil {
		t.Fatal("expected error when fewer than 2 reviewers")
	}
	if _, err := parseCouncilSlashArgs("grp_1", "@alice @bob missing chair"); err == nil {
		t.Fatal("expected error when --chair missing")
	}
}

func TestGroupTimelineRendersCritiqueAndCouncilIntent(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 80, 10)
	gv := newGroupPaneView()

	for _, intent := range []string{group.IntentCritique, group.IntentCouncil} {
		scr.Clear()
		app.drawGroupMessageHeader(core.Rect{X: 0, Y: 0, W: 70, H: 1}, gv, group.Message{
			GroupSeq:    3,
			Code:        "gmsg_x",
			SenderType:  group.SenderHuman,
			SenderAlias: "human",
			Intent:      intent,
			CreatedAt:   time.Now(),
		})
		app.screen.Show()
		text := screenText(scr)
		if !strings.Contains(text, intent) {
			t.Fatalf("expected timeline header to render intent %q, got %q", intent, text)
		}
	}
}
