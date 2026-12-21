package tui

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/inbox"
	"github.com/gdamore/tcell/v3"
	"github.com/gdamore/tcell/v3/vt"
)

func TestGroupedIndependentMultiClientViewsAndSameTabNegotiation(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	newMock := func(w, h int) tcell.Screen {
		mt := vt.NewMockTerm(vt.MockOptSize{X: vt.Col(w), Y: vt.Row(h)})
		scr, err := tcell.NewTerminfoScreenFromTty(mt)
		if err != nil {
			t.Fatal(err)
		}
		if err := scr.Init(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { scr.Fini() })
		return scr
	}

	scrA := newMock(140, 40)
	scrB := newMock(95, 28)

	cfg := config.Default()
	cfg.MultiClientMode = "independent"
	cfg.WindowSizePolicy = "smallest"
	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        dir,
		Config:      cfg,
		SkipTermPTY: true,
	})
	t.Cleanup(func() { mgr.Close() })

	ws1 := mgr.Workspaces()[0]
	ws2, _ := mgr.CreateSharedWorkspace("backend-service", core.PaneTerminal)
	ws2.ActivePane().SetExternalAgent(&core.ExternalAgentStatus{Agent: "codex", State: "running", Tool: "backend-task"})

	// Reset manager active workspace to ws1 before attaching clients.
	mgr.SwitchWorkspaceByID(ws1.ID)

	app := New(AppOptions{Manager: mgr, Config: cfg, Version: "test"})
	app.ascii = false
	app.mirror = newMirrorScreen()
	clientA := &attachedClient{id: 1, screen: scrA, width: 140, height: 40}
	clientB := &attachedClient{id: 2, screen: scrB, width: 95, height: 28}
	app.mirror.add(clientA)
	app.mirror.add(clientB)
	app.screen = app.mirror
	app.setAttachedClientCount(2)

	// Point Client A at ws1 and Client B at ws2 independently.
	viewA := app.ensureClientView(clientA)
	viewB := app.ensureClientView(clientB)
	viewA.wsID = ws1.ID
	viewA.tabByWS[ws1.ID] = ws1.WorkspaceTab.ID
	viewB.wsID = ws2.ID
	viewB.tabByWS[ws2.ID] = ws2.WorkspaceTab.ID

	// Disjoint workspaces -> each client gets its full native viewport!
	vwA, vhA, gA := app.computeGroupViewport(clientA)
	vwB, vhB, gB := app.computeGroupViewport(clientB)
	if vwA != 140 || vhA != 40 || gA != 1 {
		t.Fatalf("expected Client A full native 140x40 group=1, got %dx%d group=%d", vwA, vhA, gA)
	}
	if vwB != 95 || vhB != 28 || gB != 1 {
		t.Fatalf("expected Client B full native 95x28 group=1, got %dx%d group=%d", vwB, vhB, gB)
	}

	app.drawIndependentClients()

	// Client A renders ws1 (Agent pane), Client B renders ws2 ("backend-task" terminal pane)!
	textA := screenText(scrA)
	textB := screenText(scrB)
	if strings.Contains(textA, "backend-task") {
		t.Fatalf("Client A (viewing ws1) should not render ws2's backend-task pane")
	}
	if !strings.Contains(textB, "backend-task") {
		t.Fatalf("Client B (viewing ws2) must render backend-task pane; got:\n%s", textB)
	}
	// Larger Client A must have NO smallest-client margin border while on a disjoint workspace!
	if strings.Contains(textA, "(smallest)") {
		t.Fatalf("disjoint Client A must not display (smallest) margin border")
	}

	// Now move Client B onto the SAME (ws1, tab1) as Client A -> must negotiate shared 95x28 viewport!
	viewB.wsID = ws1.ID
	viewB.tabByWS[ws1.ID] = ws1.WorkspaceTab.ID
	vwA2, vhA2, gA2 := app.computeGroupViewport(clientA)
	if vwA2 != 95 || vhA2 != 28 || gA2 != 2 {
		t.Fatalf("expected shared-tab group viewport 95x28 group=2 to prevent PTY SIGWINCH thrashing, got %dx%d group=%d", vwA2, vhA2, gA2)
	}

	// Regression test for P1-6: Client B switching workspaces/tabs & rendering
	// concurrently with snapshot/active queries MUST NOT mutate mgr.ActiveWorkspace().
	app.withClientView(clientB, func() {
		app.handleKey(tcell.NewEventKey(tcell.KeyRune, "2", tcell.ModAlt))
	})
	if viewB.wsID != ws2.ID {
		t.Fatalf("expected Client B Alt+2 to switch Client B view to ws2 (%d), got %d", ws2.ID, viewB.wsID)
	}
	if got := mgr.ActiveWorkspace().ID; got != ws1.ID {
		t.Fatalf("independent Client B navigation must not mutate manager activeWSID: got %d want %d", got, ws1.ID)
	}

	var wg sync.WaitGroup
	stopCh := make(chan struct{})
	var drifted bool
	var driftMu sync.Mutex
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stopCh:
				return
			default:
				if mgr.ActiveWorkspace().ID != ws1.ID {
					driftMu.Lock()
					drifted = true
					driftMu.Unlock()
				}
				_ = mgr.DumpWorkbenchSnapshot(nil)
			}
		}
	}()
	for i := 0; i < 40; i++ {
		app.drawIndependentClients()
	}
	close(stopCh)
	wg.Wait()
	if drifted {
		t.Fatal("drawIndependentClients mutated shared manager activeWSID during concurrent reads")
	}

	// Regression test for Round-2 P1 #1: Client B interactions (split/toggle/focus/zoom/sync/break)
	// MUST operate on ws2 (Client B's view) and MUST NOT disturb ws1 (Client A / global active).
	ws1OrigLeaves := len(mgr.ViewSnapshotFor(ws1.ID, 0).LeafIDs)
	ws1OrigSync := mgr.ViewSnapshotFor(ws1.ID, 0).SyncInput
	ws1OrigZoom := mgr.ViewSnapshotFor(ws1.ID, 0).ZoomedPaneID
	ws2OrigTabID := viewB.tabByWS[ws2.ID]

	app.withClientView(clientB, func() {
		// Split a Diff pane in ws2 via Alt+D (togglePane).
		app.handleKey(tcell.NewEventKey(tcell.KeyRune, "d", tcell.ModAlt))
		// Verify Menu PaneState reflects ws2 (Diff visible), not ws1 (Diff absent).
		if st := app.paneState(core.PaneDiff); st != core.PaneVisible {
			t.Fatalf("expected Client B paneState(Diff)=Visible on ws2, got %v", st)
		}
		// Toggle SyncInput & Zoom on ws2.
		app.handleKey(tcell.NewEventKey(tcell.KeyRune, " ", tcell.ModCtrl))
		app.handleKey(tcell.NewEventKey(tcell.KeyRune, "S", tcell.ModNone))
		app.handleKey(tcell.NewEventKey(tcell.KeyRune, "z", tcell.ModAlt))
		// Unzoom and click-focus ws2's other pane (FocusPaneInTab must NOT overwrite global activeWSID).
		app.handleKey(tcell.NewEventKey(tcell.KeyRune, "z", tcell.ModAlt))
		ws2Snap := app.currentView()
		if len(ws2Snap.LeafIDs) < 2 {
			t.Fatalf("expected >=2 panes in ws2 after Alt+D, got %d", len(ws2Snap.LeafIDs))
		}
		app.focusPane(ws2Snap.LeafIDs[0])
		// Break active pane of ws2 into a new tab for Client B only.
		app.handleKey(tcell.NewEventKey(tcell.KeyRune, " ", tcell.ModCtrl))
		app.handleKey(tcell.NewEventKey(tcell.KeyRune, "!", tcell.ModNone))
	})

	if got := mgr.ActiveWorkspace().ID; got != ws1.ID {
		t.Fatalf("Client B interactions mutated global activeWSID: got %d want %d", got, ws1.ID)
	}
	ws1After := mgr.ViewSnapshotFor(ws1.ID, 0)
	if len(ws1After.LeafIDs) != ws1OrigLeaves || ws1After.SyncInput != ws1OrigSync || ws1After.ZoomedPaneID != ws1OrigZoom {
		t.Fatalf("Client B interactions leaked into ws1: leaves=%d(want %d) sync=%v zoom=%d",
			len(ws1After.LeafIDs), ws1OrigLeaves, ws1After.SyncInput, ws1After.ZoomedPaneID)
	}
	ws2OrigSnap := mgr.ViewSnapshotFor(ws2.ID, ws2OrigTabID)
	if !ws2OrigSnap.SyncInput {
		t.Fatal("expected Client B's Ctrl+Space S to enable SyncInput on ws2's tab")
	}
	if viewB.tabByWS[ws2.ID] == ws2OrigTabID {
		t.Fatal("expected Client B's BreakPane to move Client B onto the newly created tab in ws2")
	}
}

func TestIndependentClientsSameWorkspaceDifferentTabsPreservePaneRectsAndMouseHitTesting(t *testing.T) {
	dir := t.TempDir()
	newMock := func(w, h int) tcell.Screen {
		mt := vt.NewMockTerm(vt.MockOptSize{X: vt.Col(w), Y: vt.Row(h)})
		scr, err := tcell.NewTerminfoScreenFromTty(mt)
		if err != nil {
			t.Fatal(err)
		}
		if err := scr.Init(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { scr.Fini() })
		return scr
	}

	scrA := newMock(120, 34)
	scrB := newMock(100, 30)

	cfg := config.Default()
	cfg.MultiClientMode = "independent"
	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        dir,
		Config:      cfg,
		SkipTermPTY: true,
	})
	t.Cleanup(func() { mgr.Close() })

	ws := mgr.Workspaces()[0]
	tab1ID := ws.WorkspaceTab.ID
	paneLeft := ws.ActivePane()
	paneRight, err := mgr.SplitActiveIn(ws.ID, tab1ID, core.SplitHorizontal, core.PaneTerminal)
	if err != nil || paneRight == nil {
		t.Fatalf("failed to split tab1: %v", err)
	}
	mgr.FocusPaneInTab(paneLeft.ID)

	_, tab2ID := mgr.NewWorkspaceTabIn(ws.ID, core.PaneDiff, false)
	if tab2ID == 0 {
		t.Fatal("failed to create tab2")
	}

	app := New(AppOptions{Manager: mgr, Config: cfg, Version: "test"})
	app.mirror = newMirrorScreen()
	clientA := &attachedClient{id: 1, screen: scrA, width: 120, height: 34}
	clientB := &attachedClient{id: 2, screen: scrB, width: 100, height: 30}
	app.mirror.add(clientA)
	app.mirror.add(clientB)
	app.screen = app.mirror
	app.setAttachedClientCount(2)

	viewA := app.ensureClientView(clientA)
	viewB := app.ensureClientView(clientB)
	viewA.wsID = ws.ID
	viewA.tabByWS[ws.ID] = tab1ID
	viewB.wsID = ws.ID
	viewB.tabByWS[ws.ID] = tab2ID

	// Render both clients (Client A renders Tab1, then Client B renders Tab2 of the SAME workspace).
	app.drawIndependentClients()

	// Client B rendering Tab2 must NOT zero Tab1's pane rects or Client A's per-client paneRects.
	if paneLeft.Rect.W == 0 || paneRight.Rect.W == 0 {
		t.Fatalf("Client B rendering Tab2 wiped Tab1 pane rects: left=%+v right=%+v", paneLeft.Rect, paneRight.Rect)
	}
	rRight := viewA.paneRects[paneRight.ID]
	if rRight.W == 0 || rRight.H == 0 {
		t.Fatalf("Client A missing per-client rect for Tab1 right pane: %+v", rRight)
	}

	// Client A clicks inside the right pane of Tab1 -> must focus paneRight.
	app.activeClientID = clientA.id
	app.withClientView(clientA, func() {
		cx := rRight.X + rRight.W/2
		cy := rRight.Y + rRight.H/2
		app.HandleEvent(tcell.NewEventMouse(cx, cy, tcell.Button1, tcell.ModNone))
		app.HandleEvent(tcell.NewEventMouse(cx, cy, tcell.ButtonNone, tcell.ModNone))
	})
	app.activeClientID = 0

	if got := mgr.ViewSnapshotFor(ws.ID, tab1ID).ActivePaneID; got != paneRight.ID {
		t.Fatalf("expected Client A click on Tab1 right pane to focus %d, got %d", paneRight.ID, got)
	}

	// Client A presses Alt+H -> spatial NavigateIn must move focus back to paneLeft.
	app.activeClientID = clientA.id
	app.withClientView(clientA, func() {
		app.handleKey(tcell.NewEventKey(tcell.KeyRune, "h", tcell.ModAlt))
	})
	app.activeClientID = 0

	if got := mgr.ViewSnapshotFor(ws.ID, tab1ID).ActivePaneID; got != paneLeft.ID {
		t.Fatalf("expected Client A Alt+H to navigate back to %d, got %d", paneLeft.ID, got)
	}
}

func TestIndependentClientGlobalActionsStayScopedToInvokingClient(t *testing.T) {
	dir := t.TempDir()
	newMock := func(w, h int) tcell.Screen {
		mt := vt.NewMockTerm(vt.MockOptSize{X: vt.Col(w), Y: vt.Row(h)})
		scr, err := tcell.NewTerminfoScreenFromTty(mt)
		if err != nil {
			t.Fatal(err)
		}
		if err := scr.Init(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { scr.Fini() })
		return scr
	}

	scrA := newMock(120, 34)
	scrB := newMock(120, 34)

	cfg := config.Default()
	cfg.MultiClientMode = "independent"
	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        dir,
		Config:      cfg,
		SkipTermPTY: true,
	})
	t.Cleanup(func() { mgr.Close() })

	ws1 := mgr.Workspaces()[0]
	ws2, ws2Pane := mgr.CreateSharedWorkspace("ws-two", core.PaneTerminal)
	mgr.SwitchWorkspaceByID(ws1.ID)

	app := New(AppOptions{Manager: mgr, Config: cfg, Version: "test"})
	app.mirror = newMirrorScreen()
	clientA := &attachedClient{id: 1, screen: scrA, width: 120, height: 34}
	clientB := &attachedClient{id: 2, screen: scrB, width: 120, height: 34}
	app.mirror.add(clientA)
	app.mirror.add(clientB)
	app.screen = app.mirror
	app.setAttachedClientCount(2)

	viewA := app.ensureClientView(clientA)
	viewB := app.ensureClientView(clientB)
	viewA.wsID = ws1.ID
	viewA.tabByWS[ws1.ID] = ws1.WorkspaceTab.ID
	viewB.wsID = ws1.ID
	viewB.tabByWS[ws1.ID] = ws1.WorkspaceTab.ID

	// 1. jumpToInboxPane invoked by Client B targeting ws2Pane moves ONLY Client B to ws2.
	app.activeClientID = clientB.id
	app.withClientView(clientB, func() {
		app.jumpToInboxPane(inbox.Message{ID: 1, From: "codex", PaneID: ws2Pane.ID})
	})
	app.activeClientID = 0
	if viewB.wsID != ws2.ID {
		t.Fatalf("expected Client B jumpToInboxPane to move Client B to ws2 (%d), got %d", ws2.ID, viewB.wsID)
	}
	if viewA.wsID != ws1.ID || mgr.ActiveWorkspace().ID != ws1.ID {
		t.Fatalf("jumpToInboxPane leaked to Client A (%d) or global activeWS (%d), want ws1 (%d)", viewA.wsID, mgr.ActiveWorkspace().ID, ws1.ID)
	}

	// 2. jumpToPermission invoked by Client B (reset back to ws1) for a pending external permission on ws2Pane.
	viewB.wsID = ws1.ID
	ws2Pane.SetExternalAgent(&core.ExternalAgentStatus{
		Agent:   "claude",
		State:   "permission",
		Tool:    "bash",
		Message: "Approve command",
	})
	app.activeClientID = clientB.id
	app.withClientView(clientB, func() {
		app.jumpToPermission()
	})
	app.activeClientID = 0
	if viewB.wsID != ws2.ID {
		t.Fatalf("expected Client B jumpToPermission to move Client B to ws2 (%d), got %d", ws2.ID, viewB.wsID)
	}
	if viewA.wsID != ws1.ID || mgr.ActiveWorkspace().ID != ws1.ID {
		t.Fatalf("jumpToPermission leaked to Client A (%d) or global activeWS (%d), want ws1 (%d)", viewA.wsID, mgr.ActiveWorkspace().ID, ws1.ID)
	}

	if viewA.paneReturn.from != 0 || app.paneReturn.from != 0 || viewB.paneReturn.to != ws2Pane.ID {
		t.Fatal("permission return must belong only to client B")
	}
	app.withClientView(clientB, func() { app.returnFromNotification() })
	if viewB.wsID != ws1.ID || viewB.paneReturn.from != 0 {
		t.Fatal("client B did not return")
	}

	// 3. openNewWorkspaceModal -> "New Shared Workspace" invoked by Client B switches ONLY Client B to ws3.
	app.activeClientID = clientB.id
	app.withClientView(clientB, func() {
		app.openNewWorkspaceModal()
		if app.modal == nil || len(app.modal.Items) < 2 {
			t.Fatalf("expected New Workspace modal with shared option")
		}
		app.modal.Items[1].Action()
	})
	app.activeClientID = 0
	if viewB.wsID == ws1.ID || viewB.wsID == ws2.ID {
		t.Fatalf("expected Client B to switch to newly created workspace, still on %d", viewB.wsID)
	}
	if viewA.wsID != ws1.ID || mgr.ActiveWorkspace().ID != ws1.ID {
		t.Fatalf("New Shared Workspace leaked to Client A (%d) or global activeWS (%d), want ws1 (%d)", viewA.wsID, mgr.ActiveWorkspace().ID, ws1.ID)
	}
}
