package core

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"dodo/internal/config"
	"dodo/internal/daemon"
)

func TestCanonicalScopedRefsAndLegacySyntaxRejection(t *testing.T) {
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        t.TempDir(),
		Config:      config.Default(),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	ws := mgr.ActiveWorkspace()
	p1 := ws.ActivePane()
	p2, err := mgr.SplitActive(SplitHorizontal, PaneTerminal)
	if err != nil {
		t.Fatalf("SplitActive: %v", err)
	}
	p3 := mgr.NewWorkspaceTabWithKind(PaneFiles)
	tab2 := p3.tab

	r1 := mgr.PaneRefByID(p1.ID)
	r2 := mgr.PaneRefByID(p2.ID)
	r3 := mgr.PaneRefByID(p3.ID)
	if r1 != "w1:t1:p1" || r2 != "w1:t1:p2" || r3 != "w1:t2:p3" {
		t.Fatalf("canonical refs = (%q, %q, %q), want (w1:t1:p1, w1:t1:p2, w1:t2:p3)", r1, r2, r3)
	}

	func() {
		mgr.mu.RLock()
		defer mgr.mu.RUnlock()
		for target, wantID := range map[string]int{
			r1:                              p1.ID,
			r2:                              p2.ID,
			r3:                              p3.ID,
			p1.UID:                          p1.ID,
			p2.UID:                          p2.ID,
			"w1:p2":                         p2.ID,
			"w1:t2":                         p3.ID,
			"ref:" + r1:                     p1.ID,
			"uid:" + p2.UID:                 p2.ID,
			ws.UID + ":term":                p2.ID,
			ws.UID + ":t2:p3":               p3.ID,
			ws.UID + ":" + tab2.UID + ":p3": p3.ID,
			"w1:" + tab2.UID + ":p3":        p3.ID,
			"w1:" + tab2.UID + ".files":     p3.ID,
			tab2.UID + ":p3":                p3.ID,
			tab2.UID + ".files":             p3.ID,
		} {
			_, got, err := mgr.resolveTargetLocked(target)
			if err != nil || got == nil || got.ID != wantID {
				t.Fatalf("resolveTargetLocked(%q) = (pane=%v, err=%v), want paneID=%d", target, got, err, wantID)
			}
		}

		// uid: predicate requires a bare UID (no scoped suffix).
		if _, _, err := mgr.resolveTargetLocked("uid:" + ws.UID + ":term"); err == nil {
			t.Fatal("expected uid: with scoped suffix to fail")
		}

		// Explicit missing tab in ws:tab:pane fails fast with tab-not-found error.
		if _, _, err := mgr.resolveTargetLocked(ws.DisplayTitle() + ":t99:p3"); err == nil || !strings.Contains(err.Error(), "tab") {
			t.Fatalf("expected explicit missing tab error, got %v", err)
		}

		// Legacy target syntaxes (%N, @N, 1a/2b/a, tag:, bare numeric IDs, unscoped pN/tN, signed +N) must be rejected.
		for _, legacy := range []string{"%1", "%2", "@1", "@2", "@2.a", "1a", "1b", "2a", "a", "1:1b", "tag:1a", "1", "1:2", "w1:1", "w1:1:p2", "w1:t1.1", "w1:t1:2", "w1:t1:1:p2", "w1:t1.a", "p2", "t1", "w+1", "w1:t+1", "w1:p+2", "w1:t1:p+2"} {
			if _, got, err := mgr.resolveTargetLocked(legacy); err == nil {
				t.Fatalf("expected legacy/invalid target %q to be rejected, resolved to pane %+v", legacy, got)
			}
		}
	}()

	// Non-hex titles starting with pn_/tb_/ws_ must resolve as titles/names rather than missing opaque UIDs.
	if _, err := mgr.muxRenameTab(daemon.MuxRenameRequest{Tab: "w1:t2", Title: "tb_notes"}); err != nil {
		t.Fatalf("rename tab to tb_notes: %v", err)
	}
	if _, err := mgr.muxRenamePane(daemon.MuxRenameRequest{Target: r2, Title: "pn_logs"}); err != nil {
		t.Fatalf("rename pane to pn_logs: %v", err)
	}
	wsFix, wsFixPane := mgr.CreateSharedWorkspace("ws_fix", PaneTerminal)
	func() {
		mgr.mu.RLock()
		defer mgr.mu.RUnlock()
		if _, got, err := mgr.resolveTargetLocked("pn_logs"); err != nil || got == nil || got.ID != p2.ID {
			t.Fatalf("expected pane titled pn_logs to resolve to p%d, got pane=%v err=%v", p2.ID, got, err)
		}
		if _, got, err := mgr.resolveTargetLocked("w1:tb_notes:p3"); err != nil || got == nil || got.ID != p3.ID {
			t.Fatalf("expected tab titled tb_notes to resolve to p%d, got pane=%v err=%v", p3.ID, got, err)
		}
		if _, got, err := mgr.resolveTargetLocked("ws_fix"); err != nil || got == nil || got.ID != wsFixPane.ID {
			t.Fatalf("expected workspace titled ws_fix to resolve to p%d, got pane=%v err=%v", wsFixPane.ID, got, err)
		}
		if gotWS := mgr.findWorkspaceByTargetLocked("ws_fix"); gotWS == nil || gotWS.ID != wsFix.ID {
			t.Fatalf("expected workspace ws_fix lookup, got %v", gotWS)
		}
	}()
	mgr.SwitchWorkspaceByID(ws.ID)

	// Cross-workspace canonical tab commands (w2:t1 and tb_<hex>) must work without -w.
	ws2, _ := mgr.CreateSharedWorkspace("second", PaneTerminal)
	ws2Tab1Ref := TabRef(ws2.ID, ws2.WorkspaceTab.ID)
	ws2Tab1UID := ws2.WorkspaceTab.UID
	ws2P2 := mgr.NewWorkspaceTabWithKind(PaneTerminal)
	ws2Tab2Ref := TabRef(ws2.ID, ws2P2.tab.ID)
	// Switch active workspace back to w1.
	mgr.SwitchWorkspaceByID(ws.ID)

	if _, err := mgr.muxRenameTab(daemon.MuxRenameRequest{Tab: ws2Tab2Ref, Title: "Build"}); err != nil {
		t.Fatalf("cross-workspace muxRenameTab(%s): %v", ws2Tab2Ref, err)
	}
	if _, err := mgr.muxSwitchTab(daemon.MuxSwitchTabRequest{Tab: ws2Tab1UID}); err != nil {
		t.Fatalf("cross-workspace muxSwitchTab(%s): %v", ws2Tab1UID, err)
	}
	if mgr.ActiveWorkspace().ID != ws2.ID || mgr.ActiveWorkspace().WorkspaceTab.UID != ws2Tab1UID {
		t.Fatalf("expected active tab %s (%s), got ws=%d tab=%s", ws2Tab1Ref, ws2Tab1UID, mgr.ActiveWorkspace().ID, mgr.ActiveWorkspace().WorkspaceTab.UID)
	}
	// Explicit mismatched -w w1 must still reject w2:t1.
	if _, err := mgr.muxSwitchTab(daemon.MuxSwitchTabRequest{Workspace: "w1", Tab: ws2Tab1Ref}); err == nil {
		t.Fatalf("expected mismatched workspace -w w1 with tab %s to fail", ws2Tab1Ref)
	}
	mgr.SwitchWorkspaceByID(ws.ID)
	if _, err := mgr.muxKillTab(daemon.MuxKillTabRequest{Tab: ws2Tab2Ref, Force: true}); err != nil {
		t.Fatalf("cross-workspace muxKillTab(%s): %v", ws2Tab2Ref, err)
	}
	if len(ws2.tabs) != 1 {
		t.Fatalf("expected ws2 to have 1 tab remaining after cross-workspace kill-tab, got %d", len(ws2.tabs))
	}
}

func TestMuxWaitSurvivesPaneTabMove(t *testing.T) {
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        t.TempDir(),
		Config:      config.Default(),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	p2, err := mgr.SplitActive(SplitHorizontal, PaneTerminal)
	if err != nil {
		t.Fatalf("SplitActive: %v", err)
	}
	initRef := mgr.PaneRefByID(p2.ID)
	if initRef != "w1:t1:p2" {
		t.Fatalf("initial ref = %q, want w1:t1:p2", initRef)
	}

	doneBreak := make(chan error, 1)
	go func() {
		time.Sleep(40 * time.Millisecond)
		_, berr := mgr.BreakPane(p2.ID, "moved")
		doneBreak <- berr
	}()

	res, err := mgr.muxWait(context.Background(), daemon.MuxWaitRequest{
		Target:     initRef,
		Exit:       true,
		IntervalMs: 15,
		TimeoutMs:  200,
	})
	if berr := <-doneBreak; berr != nil {
		t.Fatalf("BreakPane failed: %v", berr)
	}
	var ce *daemon.ControlError
	if !errors.As(err, &ce) || ce.Code != daemon.CodeControlTimeout {
		t.Fatalf("expected timeout control error after tab move (not false exit), got res=%+v err=%v", res, err)
	}
	if res.Matched || res.Reason != "timeout" {
		t.Fatalf("expected muxWait --exit to survive tab move and time out, got matched=%v reason=%q state=%q", res.Matched, res.Reason, res.State)
	}
	movedRef := mgr.PaneRefByID(p2.ID)
	if res.PaneRef != movedRef || res.PaneUID != p2.UID {
		t.Fatalf("expected updated ref=%q uid=%q after tab move, got ref=%q uid=%q", movedRef, p2.UID, res.PaneRef, res.PaneUID)
	}
}

func TestACPDisabledInAgentController(t *testing.T) {
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        t.TempDir(),
		Config:      config.Default(),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	p := mgr.ActiveWorkspace().ActivePane()
	if !p.Agent.Snapshot().IsNative {
		t.Fatal("expected built-in native dodo agent by default")
	}
	if err := p.Agent.SwitchAgent("claude"); err == nil {
		t.Fatal("expected external ACP SwitchAgent('claude') to fail when ACP is removed")
	}
	if err := p.Agent.SwitchAgent("dodo"); err != nil {
		t.Fatalf("expected SwitchAgent('dodo') to succeed, got %v", err)
	}
}

func TestSeamlessLayoutHasTwoCellDividerSeam(t *testing.T) {
	root := &LayoutNode{PaneID: 1}
	root.SplitLeaf(1, SplitHorizontal, 2, 0.5)
	rects, divs := root.Layout(Rect{X: 0, Y: 0, W: 100, H: 40}, 0)
	if len(divs) != 1 {
		t.Fatalf("expected 1 divider, got %d", len(divs))
	}
	r1, r2 := rects[1], rects[2]
	if r1.X+r1.W != r2.X {
		t.Fatalf("expected flush panes with no middle line gap: r1=%+v r2=%+v", r1, r2)
	}
	if divs[0].Rect.W != 2 || divs[0].Rect.X != r1.X+r1.W-1 {
		t.Fatalf("expected 2-cell seam divider at %d, got %+v", r1.X+r1.W-1, divs[0].Rect)
	}
}
