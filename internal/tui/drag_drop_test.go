package tui

import (
	"strings"
	"testing"

	"dodo/internal/core"
	"github.com/gdamore/tcell/v3"
	"github.com/gdamore/tcell/v3/vt"
)

func findPaneHeader(t *testing.T, a *App, paneID int) paneHeaderHit {
	t.Helper()
	for _, h := range a.paneHeaders {
		if h.paneID == paneID {
			return h
		}
	}
	t.Fatalf("pane header hitbox not found for pane %d (headers=%+v)", paneID, a.paneHeaders)
	return paneHeaderHit{}
}

func findTabHit(t *testing.T, a *App, tabID int) tabDragHit {
	t.Helper()
	for _, h := range a.tabHits {
		if h.tabID == tabID {
			return h
		}
	}
	t.Fatalf("tab hitbox not found for tab %d (tabHits=%+v)", tabID, a.tabHits)
	return tabDragHit{}
}

func TestPaneDragSplitAllDirectionsAndCenterSwap(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 140, 40)
	app.sidebarOpen = false
	app.sidebarManual = true

	pA := app.currentPane()
	pB, err := app.mgr.SplitActive(core.SplitHorizontal, core.PaneTerminal)
	if err != nil {
		t.Fatal(err)
	}
	app.Draw()

	dragPaneTo := func(srcID int, targetX, targetY int, wantKind paneDropKind, wantBadge string) {
		t.Helper()
		hdr := findPaneHeader(t, app, srcID)
		app.HandleEvent(tcell.NewEventMouse(hdr.rect.X+1, hdr.rect.Y, tcell.Button1, tcell.ModNone))
		app.HandleEvent(tcell.NewEventMouse(targetX, targetY, tcell.Button1, tcell.ModNone))
		if app.dragPane == nil || !app.dragPane.dragging {
			t.Fatalf("expected active dragPane for src=%d", srcID)
		}
		if app.dragPane.drop.kind != wantKind {
			t.Fatalf("expected drop kind %v at (%d,%d), got %v", wantKind, targetX, targetY, app.dragPane.drop.kind)
		}
		app.Draw()
		pr := app.dragPane.drop.previewRect
		txt := screenRegionText(scr, pr.X, pr.Y, pr.W, pr.H)
		if wantBadge != "" && !strings.Contains(txt, wantBadge) {
			t.Fatalf("expected drop preview overlay to contain %q, got %q", wantBadge, txt)
		}
		// Release to execute drop.
		app.HandleEvent(tcell.NewEventMouse(targetX, targetY, tcell.ButtonNone, tcell.ModNone))
		app.Draw()
	}

	// 1. Drag A onto B's bottom edge -> converts horizontal [A | B] to vertical [B / A].
	rB := app.paneRect(pB)
	dragPaneTo(pA.ID, rB.X+rB.W/2, rB.Y+rB.H-2, dropSplitBottom, "Split Bottom")
	root := app.curView.Layout
	if root.Axis != core.SplitVertical || root.Left.PaneID != pB.ID || root.Right.PaneID != pA.ID {
		t.Fatalf("expected SplitVertical(B, A), got axis=%v leaves=%v", root.Axis, root.LeafIDs())
	}

	// 2. Drag A onto B's top edge -> vertical [A / B].
	rB = app.paneRect(pB)
	dragPaneTo(pA.ID, rB.X+rB.W/2, rB.Y+1, dropSplitTop, "Split Top")
	root = app.curView.Layout
	if root.Axis != core.SplitVertical || root.Left.PaneID != pA.ID || root.Right.PaneID != pB.ID {
		t.Fatalf("expected SplitVertical(A, B), got axis=%v leaves=%v", root.Axis, root.LeafIDs())
	}

	// 3. Drag A onto B's right edge -> horizontal [B | A].
	rB = app.paneRect(pB)
	dragPaneTo(pA.ID, rB.X+rB.W-2, rB.Y+rB.H/2, dropSplitRight, "Split Right")
	root = app.curView.Layout
	if root.Axis != core.SplitHorizontal || root.Left.PaneID != pB.ID || root.Right.PaneID != pA.ID {
		t.Fatalf("expected SplitHorizontal(B, A), got axis=%v leaves=%v", root.Axis, root.LeafIDs())
	}

	// 4. Drag A onto B's left edge -> horizontal [A | B].
	rB = app.paneRect(pB)
	dragPaneTo(pA.ID, rB.X+2, rB.Y+rB.H/2, dropSplitLeft, "Split Left")
	root = app.curView.Layout
	if root.Axis != core.SplitHorizontal || root.Left.PaneID != pA.ID || root.Right.PaneID != pB.ID {
		t.Fatalf("expected SplitHorizontal(A, B), got axis=%v leaves=%v", root.Axis, root.LeafIDs())
	}

	// 5. Drag A onto B's center -> swaps back to [B | A].
	rB = app.paneRect(pB)
	dragPaneTo(pA.ID, rB.X+rB.W/2, rB.Y+rB.H/2, dropSwap, "Swap")
	root = app.curView.Layout
	if root.Axis != core.SplitHorizontal || root.Left.PaneID != pB.ID || root.Right.PaneID != pA.ID {
		t.Fatalf("expected swapped SplitHorizontal(B, A), got axis=%v leaves=%v", root.Axis, root.LeafIDs())
	}
}

func TestPaneDragRootSplitOnThreePanes(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 140, 40)
	app.sidebarOpen = false
	app.sidebarManual = true

	pA := app.currentPane()
	pB, err := app.mgr.SplitActive(core.SplitHorizontal, core.PaneTerminal)
	if err != nil {
		t.Fatal(err)
	}
	pC, err := app.mgr.SplitActive(core.SplitVertical, core.PaneTerminal)
	if err != nil {
		t.Fatal(err)
	}
	app.Draw()

	// Drag C to the outermost bottom row of the canvas -> root vertical split [(A | B) / C].
	hdrC := findPaneHeader(t, app, pC.ID)
	targetX := app.canvasRect.X + app.canvasRect.W/2
	targetY := app.canvasRect.Y + app.canvasRect.H - 1
	app.HandleEvent(tcell.NewEventMouse(hdrC.rect.X+1, hdrC.rect.Y, tcell.Button1, tcell.ModNone))
	app.HandleEvent(tcell.NewEventMouse(targetX, targetY, tcell.Button1, tcell.ModNone))
	if app.dragPane == nil || app.dragPane.drop.kind != dropRootBottom {
		t.Fatalf("expected dropRootBottom at canvas bottom edge, got %+v", app.dragPane)
	}
	if app.dragPane.drop.previewRect.W != app.canvasRect.W {
		t.Fatalf("expected full-width root preview rect, got %+v vs canvas %+v", app.dragPane.drop.previewRect, app.canvasRect)
	}
	app.Draw()
	pr := app.dragPane.drop.previewRect
	if txt := screenRegionText(scr, pr.X, pr.Y, pr.W, pr.H); !strings.Contains(txt, "Canvas Bottom") {
		t.Fatalf("expected root split badge 'Canvas Bottom' in preview, got %q", txt)
	}
	app.HandleEvent(tcell.NewEventMouse(targetX, targetY, tcell.ButtonNone, tcell.ModNone))
	app.Draw()

	root := app.curView.Layout
	if root.Axis != core.SplitVertical || root.Right == nil || !root.Right.IsLeaf() || root.Right.PaneID != pC.ID {
		t.Fatalf("expected root SplitVertical with C on Right, got axis=%v left=%v right=%v", root.Axis, root.Left.LeafIDs(), root.Right.LeafIDs())
	}
	left := root.Left.LeafIDs()
	if len(left) != 2 || left[0] != pA.ID || left[1] != pB.ID {
		t.Fatalf("expected top subtree [%d %d], got %v", pA.ID, pB.ID, left)
	}
}

func TestTabDragIntoCanvasCreatesSplitAndClickStillSwitches(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 140, 40)
	app.sidebarOpen = false
	app.sidebarManual = true

	tab1ID := app.curView.TabID
	p1 := app.currentPane()
	p2 := app.mgr.NewWorkspaceTabWithKind(core.PaneTerminal)
	tab2ID := app.currentView().TabID
	// Switch back to tab 1 so tab 2 is inactive.
	app.switchWorkspaceTab(app.curView.WSID, tab1ID)
	app.Draw()

	// 1. Clicking (press + release without drag) on inactive tab 2 switches to tab 2.
	t2Hit := findTabHit(t, app, tab2ID)
	app.HandleEvent(tcell.NewEventMouse(t2Hit.rect.X+1, t2Hit.rect.Y, tcell.Button1, tcell.ModNone))
	if app.currentView().TabID != tab1ID {
		t.Fatalf("expected mouse-down on inactive tab to keep current canvas tab %d visible for drag", tab1ID)
	}
	app.HandleEvent(tcell.NewEventMouse(t2Hit.rect.X+1, t2Hit.rect.Y, tcell.ButtonNone, tcell.ModNone))
	app.Draw()
	if app.currentView().TabID != tab2ID {
		t.Fatalf("expected click release on tab 2 to switch to tab %d, got %d", tab2ID, app.currentView().TabID)
	}

	// Switch back to tab 1 for drag-to-split test.
	app.switchWorkspaceTab(app.curView.WSID, tab1ID)
	app.Draw()

	// 2. Drag inactive tab 2 down onto the right half of tab 1's pane.
	t2Hit = findTabHit(t, app, tab2ID)
	r1 := app.paneRect(p1)
	dropX := r1.X + r1.W - 4
	dropY := r1.Y + r1.H/2
	app.HandleEvent(tcell.NewEventMouse(t2Hit.rect.X+1, t2Hit.rect.Y, tcell.Button1, tcell.ModNone))
	app.HandleEvent(tcell.NewEventMouse(dropX, dropY, tcell.Button1, tcell.ModNone))
	if app.dragTab == nil || !app.dragTab.dragging || app.dragTab.drop.kind != dropSplitRight {
		t.Fatalf("expected active tab drag with dropSplitRight, got %+v", app.dragTab)
	}
	if app.currentView().TabID != tab1ID {
		t.Fatalf("expected tab 1 canvas to remain visible during tab drag, got tab %d", app.currentView().TabID)
	}
	app.Draw()
	pr := app.dragTab.drop.previewRect
	if txt := screenRegionText(scr, pr.X, pr.Y, pr.W, pr.H); !strings.Contains(txt, "Split Right") {
		t.Fatalf("expected 'Split Right' preview badge during tab drag, got %q", txt)
	}
	// Release merges tab 2 into tab 1 on the right!
	app.HandleEvent(tcell.NewEventMouse(dropX, dropY, tcell.ButtonNone, tcell.ModNone))
	app.Draw()

	_, tabs := app.mgr.WorkspaceTabs()
	if len(tabs) != 1 {
		t.Fatalf("expected 1 tab after merging tab 2 into tab 1, got %d", len(tabs))
	}
	root := app.curView.Layout
	if root.Axis != core.SplitHorizontal || root.Left.PaneID != p1.ID || root.Right.PaneID != p2.ID {
		t.Fatalf("expected SplitHorizontal(%d, %d), got axis=%v leaves=%v", p1.ID, p2.ID, root.Axis, root.LeafIDs())
	}
	if app.curView.ActivePaneID != p2.ID {
		t.Fatalf("expected merged pane %d focused, got %d", p2.ID, app.curView.ActivePaneID)
	}
}

func TestPaneDragToTopBarBreaksOrJoinsTab(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 140, 40)
	app.sidebarOpen = false
	app.sidebarManual = true

	tab1ID := app.curView.TabID
	pA := app.currentPane()
	pB, err := app.mgr.SplitActive(core.SplitHorizontal, core.PaneTerminal)
	if err != nil {
		t.Fatal(err)
	}
	app.Draw()

	// 1. Drag pane B header up onto top bar -> breaks out into a brand-new tab.
	hdrB := findPaneHeader(t, app, pB.ID)
	topX := app.tabStripEndX
	topY := app.topBarRect.Y
	app.HandleEvent(tcell.NewEventMouse(hdrB.rect.X+1, hdrB.rect.Y, tcell.Button1, tcell.ModNone))
	app.HandleEvent(tcell.NewEventMouse(topX, topY, tcell.Button1, tcell.ModNone))
	if app.dragPane == nil || app.dragPane.drop.kind != dropNewTab {
		t.Fatalf("expected dropNewTab when dragging pane to top bar, got %+v", app.dragPane)
	}
	app.Draw()
	if topRow := screenRegionText(scr, app.topBarRect.X, app.topBarRect.Y, app.topBarRect.W, 1); !strings.Contains(topRow, "+ New Tab") {
		t.Fatalf("expected '+ New Tab' cue on top bar, got %q", topRow)
	}
	app.HandleEvent(tcell.NewEventMouse(topX, topY, tcell.ButtonNone, tcell.ModNone))
	app.Draw()

	_, tabs := app.mgr.WorkspaceTabs()
	if len(tabs) != 2 {
		t.Fatalf("expected 2 tabs after breaking pane B to top bar, got %d", len(tabs))
	}
	tab2ID := app.curView.TabID
	if tab2ID == tab1ID || app.curView.ActivePaneID != pB.ID {
		t.Fatalf("expected new tab focused on pane B (%d), got tab=%d active=%d", pB.ID, tab2ID, app.curView.ActivePaneID)
	}

	// 2. Switch back to tab 1, split with pane C, then drag C onto tab 2's pill -> joins into tab 2.
	app.switchWorkspaceTab(app.curView.WSID, tab1ID)
	app.focusPane(pA.ID)
	pC, err := app.mgr.SplitActive(core.SplitHorizontal, core.PaneTerminal)
	if err != nil {
		t.Fatal(err)
	}
	app.Draw()

	hdrC := findPaneHeader(t, app, pC.ID)
	t2Hit := findTabHit(t, app, tab2ID)
	app.HandleEvent(tcell.NewEventMouse(hdrC.rect.X+1, hdrC.rect.Y, tcell.Button1, tcell.ModNone))
	app.HandleEvent(tcell.NewEventMouse(t2Hit.rect.X+1, t2Hit.rect.Y, tcell.Button1, tcell.ModNone))
	if app.dragPane == nil || app.dragPane.drop.kind != dropIntoTab || app.dragPane.drop.tabID != tab2ID {
		t.Fatalf("expected dropIntoTab targeting tab %d, got %+v", tab2ID, app.dragPane)
	}
	app.HandleEvent(tcell.NewEventMouse(t2Hit.rect.X+1, t2Hit.rect.Y, tcell.ButtonNone, tcell.ModNone))
	app.Draw()

	if app.curView.TabID != tab2ID {
		t.Fatalf("expected view switched to tab %d after dropping pane into it, got %d", tab2ID, app.curView.TabID)
	}
	if leaves := app.curView.LeafIDs; len(leaves) != 2 || leaves[0] != pB.ID || leaves[1] != pC.ID {
		t.Fatalf("expected tab 2 leaves [%d %d], got %v", pB.ID, pC.ID, leaves)
	}
}

func TestDragDropEscCancelsAndMultiClientIsolation(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 140, 40)
	app.sidebarOpen = false
	app.sidebarManual = true

	pA := app.currentPane()
	pB, err := app.mgr.SplitActive(core.SplitHorizontal, core.PaneTerminal)
	if err != nil {
		t.Fatal(err)
	}
	app.Draw()

	// 1. Escape cancels an active pane drag without mutating layout.
	hdrA := findPaneHeader(t, app, pA.ID)
	rB := app.paneRect(pB)
	app.HandleEvent(tcell.NewEventMouse(hdrA.rect.X+1, hdrA.rect.Y, tcell.Button1, tcell.ModNone))
	app.HandleEvent(tcell.NewEventMouse(rB.X+rB.W/2, rB.Y+rB.H-2, tcell.Button1, tcell.ModNone))
	if app.dragPane == nil || !app.dragPane.dragging {
		t.Fatal("expected active dragPane before Escape")
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEscape, "", tcell.ModNone))
	if app.dragPane != nil {
		t.Fatal("expected Escape to cancel active dragPane")
	}
	app.HandleEvent(tcell.NewEventMouse(rB.X+rB.W/2, rB.Y+rB.H-2, tcell.ButtonNone, tcell.ModNone))
	app.Draw()
	if app.curView.Layout.Axis != core.SplitHorizontal || app.curView.Layout.Left.PaneID != pA.ID {
		t.Fatalf("expected layout unchanged after Escape cancel, got axis=%v leaves=%v", app.curView.Layout.Axis, app.curView.Layout.LeafIDs())
	}

	// 2. Another client's drag overlay must not render onto this client's screen.
	app.activeClientID = 1
	app.dragPane = &paneDragState{
		wsID:         app.curView.WSID,
		tabID:        app.curView.TabID,
		paneID:       pA.ID,
		dragging:     true,
		targetPaneID: pB.ID,
		drop: paneDropTarget{
			kind:        dropSplitRight,
			paneID:      pB.ID,
			previewRect: leafPreviewRect(rB, dropSplitRight),
		},
		clientID: 99,
	}
	app.Draw()
	pr := app.dragPane.drop.previewRect
	if txt := screenRegionText(scr, pr.X, pr.Y, pr.W, pr.H); strings.Contains(txt, "Split Right") {
		t.Fatalf("expected client 99 drag preview not rendered on client 1 screen, got %q", txt)
	}
}

func TestPaneDragPreviewMatchesPostDropRect(t *testing.T) {
	app, _, _, _ := newTestApp(t, 140, 40)
	app.sidebarOpen = false
	app.sidebarManual = true

	pA := app.currentPane()
	pB, err := app.mgr.SplitActive(core.SplitHorizontal, core.PaneTerminal)
	if err != nil {
		t.Fatal(err)
	}
	app.Draw()

	// 1. Side-by-side [A | B]: dragging A onto B's bottom must preview full-width bottom half,
	// matching the actual post-drop rectangle of A cell-for-cell.
	hdrA := findPaneHeader(t, app, pA.ID)
	rB := app.paneRect(pB)
	tx, ty := rB.X+rB.W/2, rB.Y+rB.H-2
	app.HandleEvent(tcell.NewEventMouse(hdrA.rect.X+1, hdrA.rect.Y, tcell.Button1, tcell.ModNone))
	app.HandleEvent(tcell.NewEventMouse(tx, ty, tcell.Button1, tcell.ModNone))
	if app.dragPane == nil || app.dragPane.drop.kind != dropSplitBottom {
		t.Fatalf("expected dropSplitBottom, got %+v", app.dragPane)
	}
	preview := app.dragPane.drop.previewRect
	app.HandleEvent(tcell.NewEventMouse(tx, ty, tcell.ButtonNone, tcell.ModNone))
	app.Draw()

	actual := app.paneRect(pA)
	if preview != actual {
		t.Fatalf("2-pane preview mismatch: preview=%+v actual=%+v", preview, actual)
	}

	// 2. 3-pane [B / (A | C)] or [A | (B / C)]: dragging C onto its sibling B's right
	// must account for B expanding when C detaches, matching post-drop rect exactly.
	app2, _, _, _ := newTestApp(t, 140, 40)
	app2.sidebarOpen = false
	app2.sidebarManual = true
	p1 := app2.currentPane()
	p2, err := app2.mgr.SplitActive(core.SplitHorizontal, core.PaneTerminal)
	if err != nil {
		t.Fatal(err)
	}
	p3, err := app2.mgr.SplitActive(core.SplitVertical, core.PaneTerminal)
	if err != nil {
		t.Fatal(err)
	}
	_ = p1
	app2.Draw()

	hdr3 := findPaneHeader(t, app2, p3.ID)
	r2 := app2.paneRect(p2)
	tx2, ty2 := r2.X+r2.W-5, r2.Y+r2.H/2
	app2.HandleEvent(tcell.NewEventMouse(hdr3.rect.X+1, hdr3.rect.Y, tcell.Button1, tcell.ModNone))
	app2.HandleEvent(tcell.NewEventMouse(tx2, ty2, tcell.Button1, tcell.ModNone))
	if app2.dragPane == nil || app2.dragPane.drop.kind != dropSplitRight {
		t.Fatalf("expected dropSplitRight for 3-pane sibling move, got %+v", app2.dragPane)
	}
	preview3 := app2.dragPane.drop.previewRect
	app2.HandleEvent(tcell.NewEventMouse(tx2, ty2, tcell.ButtonNone, tcell.ModNone))
	app2.Draw()

	actual3 := app2.paneRect(p3)
	if preview3 != actual3 {
		t.Fatalf("3-pane preview mismatch: preview=%+v actual=%+v", preview3, actual3)
	}
}

func TestTabDragEscRestoresOriginalOrder(t *testing.T) {
	app, _, _, _ := newTestApp(t, 140, 40)
	_ = app.mgr.NewWorkspaceTabWithKind(core.PaneTerminal)
	_, origTabs := app.mgr.WorkspaceTabs()
	if len(origTabs) != 2 {
		t.Fatalf("expected 2 tabs, got %d", len(origTabs))
	}
	firstID, secondID := origTabs[0].ID, origTabs[1].ID
	app.Draw()

	t0 := findTabHit(t, app, firstID).rect
	t1 := findTabHit(t, app, secondID).rect
	// Drag tab 0 past tab 1 so live reorder swaps them to [second, first].
	app.HandleEvent(tcell.NewEventMouse(t0.X+1, t0.Y, tcell.Button1, tcell.ModNone))
	app.HandleEvent(tcell.NewEventMouse(t1.X+1, t1.Y, tcell.Button1, tcell.ModNone))
	_, midTabs := app.mgr.WorkspaceTabs()
	if midTabs[0].ID != secondID || midTabs[1].ID != firstID {
		t.Fatalf("expected live reorder to [%d %d], got [%d %d]", secondID, firstID, midTabs[0].ID, midTabs[1].ID)
	}

	// Press Esc to cancel drag -> tab order must roll back to [first, second].
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEscape, "", tcell.ModNone))
	if app.dragTab != nil {
		t.Fatal("expected dragTab cleared on Escape")
	}
	_, afterTabs := app.mgr.WorkspaceTabs()
	if len(afterTabs) != 2 || afterTabs[0].ID != firstID || afterTabs[1].ID != secondID {
		t.Fatalf("expected tab order restored to [%d %d] after Escape, got [%d %d]", firstID, secondID, afterTabs[0].ID, afterTabs[1].ID)
	}
}

func TestPaneDragIntoClosedTabIsIgnored(t *testing.T) {
	app, _, _, _ := newTestApp(t, 140, 40)
	app.sidebarOpen = false
	app.sidebarManual = true

	tab1ID := app.curView.TabID
	pA := app.currentPane()
	pB, err := app.mgr.SplitActive(core.SplitHorizontal, core.PaneTerminal)
	if err != nil {
		t.Fatal(err)
	}
	_ = app.mgr.NewWorkspaceTabWithKind(core.PaneTerminal)
	tab2ID := app.currentView().TabID
	_ = app.mgr.NewWorkspaceTabWithKind(core.PaneTerminal)
	tab3ID := app.currentView().TabID

	app.switchWorkspaceTab(app.curView.WSID, tab1ID)
	app.Draw()

	hdrB := findPaneHeader(t, app, pB.ID)
	t2Hit := findTabHit(t, app, tab2ID)
	app.HandleEvent(tcell.NewEventMouse(hdrB.rect.X+1, hdrB.rect.Y, tcell.Button1, tcell.ModNone))
	app.HandleEvent(tcell.NewEventMouse(t2Hit.rect.X+1, t2Hit.rect.Y, tcell.Button1, tcell.ModNone))
	if app.dragPane == nil || app.dragPane.drop.kind != dropIntoTab || app.dragPane.drop.tabID != tab2ID {
		t.Fatalf("expected dropIntoTab targeting tab %d, got %+v", tab2ID, app.dragPane)
	}

	// Simulate another client closing tab2 while current client's hitboxes have not refreshed yet.
	if err := app.mgr.CloseWorkspaceTab(app.curView.WSID, tab2ID); err != nil {
		t.Fatalf("CloseWorkspaceTab(%d): %v", tab2ID, err)
	}
	// Release on stale tab2 hitbox -> must safely no-op and not move pB into tab3 or fallback tab.
	app.HandleEvent(tcell.NewEventMouse(t2Hit.rect.X+1, t2Hit.rect.Y, tcell.ButtonNone, tcell.ModNone))
	app.Draw()

	vs1 := app.mgr.ViewSnapshotFor(app.curView.WSID, tab1ID)
	if len(vs1.LeafIDs) != 2 || vs1.LeafIDs[0] != pA.ID || vs1.LeafIDs[1] != pB.ID {
		t.Fatalf("expected pB to remain in tab1 [%d %d] after target tab closed, got %v", pA.ID, pB.ID, vs1.LeafIDs)
	}
	vs3 := app.mgr.ViewSnapshotFor(app.curView.WSID, tab3ID)
	if len(vs3.LeafIDs) != 1 {
		t.Fatalf("expected tab3 unaffected (1 leaf), got %v", vs3.LeafIDs)
	}
}

func TestDaemonMirrorAndIndependentDragPreviewVisibility(t *testing.T) {
	// 1. Daemon mirror mode: HandleEvent runs with activeClientID = 1, then resets
	// activeClientID = 0 before Draw(). The shared viewport must still render the
	// live drag-drop preview overlay.
	app, scr, _, _ := newTestApp(t, 140, 40)
	app.sidebarOpen = false
	app.sidebarManual = true

	tab1ID := app.curView.TabID
	_ = app.mgr.NewWorkspaceTabWithKind(core.PaneTerminal)
	tab2ID := app.currentView().TabID
	app.switchWorkspaceTab(app.curView.WSID, tab1ID)
	app.Draw()

	t2Hit := findTabHit(t, app, tab2ID)
	dropX := app.canvasRect.X + app.canvasRect.W - 4
	dropY := app.canvasRect.Y + app.canvasRect.H/2

	app.activeClientID = 1
	app.HandleEvent(tcell.NewEventMouse(t2Hit.rect.X+1, t2Hit.rect.Y, tcell.Button1, tcell.ModNone))
	app.HandleEvent(tcell.NewEventMouse(dropX, dropY, tcell.Button1, tcell.ModNone))
	app.activeClientID = 0

	if app.dragTab == nil || !app.dragTab.dragging || app.dragTab.clientID != 1 {
		t.Fatalf("expected active dragTab owned by client 1, got %+v", app.dragTab)
	}
	app.Draw()
	pr := app.dragTab.drop.previewRect
	if txt := screenRegionText(scr, pr.X, pr.Y, pr.W, pr.H); !strings.Contains(txt, "Split Right") {
		t.Fatalf("expected daemon mirror Draw() (activeClientID=0) to render drop preview for client 1, got %q", txt)
	}

	// 2. Daemon independent multi-client mode: drawIndependentClients() must render
	// client 1's drag preview on client 1's screen while isolating client 2's screen.
	appInd, _, _, _ := newTestApp(t, 140, 40)
	appInd.cfg.MultiClientMode = "independent"
	appInd.sidebarOpen = false
	appInd.sidebarManual = true

	ws := appInd.currentView().WS
	indTab1 := appInd.currentView().TabID
	_ = appInd.mgr.NewWorkspaceTabWithKind(core.PaneTerminal)
	indTab2 := appInd.currentView().TabID
	appInd.switchWorkspaceTab(ws.ID, indTab1)

	newMock := func(w, h int) tcell.Screen {
		mt := vt.NewMockTerm(vt.MockOptSize{X: vt.Col(w), Y: vt.Row(h)})
		s, err := tcell.NewTerminfoScreenFromTty(mt)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Init(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Fini() })
		return s
	}
	scrA := newMock(140, 40)
	scrB := newMock(140, 40)
	mirror := newMirrorScreen()
	clientA := &attachedClient{id: 1, screen: scrA, width: 140, height: 40, focused: true}
	clientB := &attachedClient{id: 2, screen: scrB, width: 140, height: 40, focused: true}
	mirror.add(clientA)
	mirror.add(clientB)
	appInd.mirror = mirror
	appInd.screen = mirror
	appInd.setAttachedClientCount(2)

	vA := appInd.ensureClientView(clientA)
	vB := appInd.ensureClientView(clientB)
	vA.wsID = ws.ID
	vA.tabByWS[ws.ID] = indTab1
	vB.wsID = ws.ID
	vB.tabByWS[ws.ID] = indTab1
	appInd.drawIndependentClients()

	// Find tab2 hitbox from clientA's view and drag into right half as client 1.
	var hitA tabDragHit
	for _, h := range vA.tabHits {
		if h.tabID == indTab2 {
			hitA = h
			break
		}
	}
	if hitA.tabID != indTab2 {
		t.Fatalf("tab2 hitbox not found in clientA view: %+v", vA.tabHits)
	}
	indDropX := vA.canvasRect.X + vA.canvasRect.W - 4
	indDropY := vA.canvasRect.Y + vA.canvasRect.H/2
	appInd.activeClientID = clientA.id
	appInd.withClientView(clientA, func() {
		appInd.HandleEvent(tcell.NewEventMouse(hitA.rect.X+1, hitA.rect.Y, tcell.Button1, tcell.ModNone))
		appInd.HandleEvent(tcell.NewEventMouse(indDropX, indDropY, tcell.Button1, tcell.ModNone))
	})
	appInd.activeClientID = 0

	appInd.drawIndependentClients()
	indPR := appInd.dragTab.drop.previewRect
	if txtA := screenRegionText(scrA, indPR.X, indPR.Y, indPR.W, indPR.H); !strings.Contains(txtA, "Split Right") {
		t.Fatalf("expected client 1 screen to render its drag preview, got %q", txtA)
	}
	if txtB := screenRegionText(scrB, indPR.X, indPR.Y, indPR.W, indPR.H); strings.Contains(txtB, "Split Right") {
		t.Fatalf("expected client 2 screen to isolate client 1 drag preview, got %q", txtB)
	}
}

func TestSinglePaneGripJoinsAnotherTab(t *testing.T) {
	for _, ascii := range []bool{false, true} {
		a, scr, _, _ := newTestApp(t, 80, 24)
		a.sidebarOpen, a.ascii = false, ascii
		dst := a.curView.TabID
		first := a.currentPane()
		p := a.mgr.NewWorkspaceTabWithKind(core.PaneTerminal)
		a.SyncFocusWithActivePane()
		a.Draw()

		grip := findPaneHeader(t, a, p.ID).rect
		x := grip.X + grip.W/2
		want := "⠿"
		if ascii {
			want = ":"
		}
		if ch, _, _ := scr.Get(x, 0); grip.Y != 0 || ch != want {
			t.Fatalf("missing top-bar grip at %+v, got %q", grip, ch)
		}
		target := findTabHit(t, a, dst).rect
		a.HandleEvent(tcell.NewEventMouse(x, 0, tcell.Button1, tcell.ModNone))
		a.HandleEvent(tcell.NewEventMouse(target.X+1, 0, tcell.Button1, tcell.ModNone))
		if a.dragPane == nil || a.dragPane.drop.kind != dropIntoTab || a.dragPane.drop.tabID != dst {
			t.Fatalf("expected pane drop onto tab %d, got %+v", dst, a.dragPane)
		}
		a.Draw()
		a.HandleEvent(tcell.NewEventMouse(target.X+1, 0, tcell.ButtonNone, tcell.ModNone))
		a.Draw()
		_, tabs := a.mgr.WorkspaceTabs()
		ids := a.curView.LeafIDs
		if len(tabs) != 1 || a.curView.TabID != dst || len(ids) != 2 || ids[0] != first.ID || ids[1] != p.ID {
			t.Fatalf("expected both panes in tab %d, got %+v", dst, tabs)
		}
	}
}
