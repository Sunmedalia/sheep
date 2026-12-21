package core

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"testing"
	"time"

	"dodo/internal/config"
	"dodo/internal/daemon"
	"dodo/internal/terminal"
)

func newGUITestManager(t *testing.T) *WorkspaceManager {
	t.Helper()
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        t.TempDir(),
		Config:      config.Default(),
		SkipTermPTY: true,
	})
	t.Cleanup(func() { mgr.Close() })
	return mgr
}

func callTestRPC[T any](t *testing.T, mgr *WorkspaceManager, action string, req any) T {
	t.Helper()
	var payload json.RawMessage
	if req != nil {
		b, err := json.Marshal(req)
		if err != nil {
			t.Fatalf("marshal %s: %v", action, err)
		}
		payload = b
	}
	raw, err := mgr.HandleControlRPC(context.Background(), action, payload)
	if err != nil {
		t.Fatalf("RPC %s failed: %v", action, err)
	}
	var out T
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal %s: %v", action, err)
	}
	return out
}

func TestGUISnapshotLayoutAndThemes(t *testing.T) {
	mgr := newGUITestManager(t)

	snap := callTestRPC[daemon.GUISnapshotResponse](t, mgr, daemon.ActionGUISnapshot, nil)
	if len(snap.Workspaces) == 0 {
		t.Fatal("expected at least one workspace")
	}
	ws := snap.Workspaces[0]
	if len(ws.Tabs) == 0 || ws.Tabs[0].Layout == nil {
		t.Fatal("expected initial tab with BSP layout")
	}
	agentPane := ws.Tabs[0].Panes[0]

	// Split right to get a terminal pane.
	splitResp := callTestRPC[daemon.MuxSplitResponse](t, mgr, daemon.ActionMuxSplit, daemon.MuxSplitRequest{
		Axis: "horizontal",
		Kind: "terminal",
	})
	if splitResp.Pane.UID == "" {
		t.Fatal("expected terminal pane UID")
	}

	// Update split ratio.
	callTestRPC[daemon.MuxOKResponse](t, mgr, daemon.ActionGUILayoutSetRatio, daemon.GUILayoutSetRatioRequest{
		WorkspaceID: ws.ID,
		TabID:       ws.Tabs[0].ID,
		Path:        nil,
		Ratio:       0.62,
	})
	snap2 := callTestRPC[daemon.GUISnapshotResponse](t, mgr, daemon.ActionGUISnapshot, nil)
	layout := snap2.Workspaces[0].Tabs[0].Layout
	if layout == nil || layout.Left == nil || layout.Right == nil {
		t.Fatal("expected split layout after mux.split")
	}
	if layout.Ratio < 0.61 || layout.Ratio > 0.63 {
		t.Fatalf("expected ratio ~0.62, got %v", layout.Ratio)
	}

	// Dock (swap) panes.
	callTestRPC[daemon.MuxOKResponse](t, mgr, daemon.ActionGUILayoutDock, daemon.GUILayoutDockRequest{
		WorkspaceID:   ws.ID,
		TabID:         ws.Tabs[0].ID,
		SourcePaneUID: agentPane.UID,
		TargetPaneUID: splitResp.Pane.UID,
		Position:      "swap",
	})
	snap3 := callTestRPC[daemon.GUISnapshotResponse](t, mgr, daemon.ActionGUISnapshot, nil)
	if snap3.Workspaces[0].Tabs[0].Layout.Left.PaneID == layout.Left.PaneID {
		t.Fatal("expected left pane ID to change after swap")
	}

	// Dock top (re-split vertically).
	callTestRPC[daemon.MuxOKResponse](t, mgr, daemon.ActionGUILayoutDock, daemon.GUILayoutDockRequest{
		WorkspaceID:   ws.ID,
		TabID:         ws.Tabs[0].ID,
		SourcePaneUID: splitResp.Pane.UID,
		TargetPaneUID: agentPane.UID,
		Position:      "top",
	})
	snap4 := callTestRPC[daemon.GUISnapshotResponse](t, mgr, daemon.ActionGUISnapshot, nil)
	if snap4.Workspaces[0].Tabs[0].Layout.Axis != "vertical" {
		t.Fatalf("expected vertical axis after docking top, got %s", snap4.Workspaces[0].Tabs[0].Layout.Axis)
	}

	// Agent snapshot.
	agRaw, err := mgr.HandleControlRPC(context.Background(), daemon.ActionGUIAgentSnapshot, json.RawMessage(`{"target":"`+agentPane.UID+`"}`))
	if err != nil {
		t.Fatalf("gui.agent.snapshot failed: %v", err)
	}
	var agSnap daemon.GUIAgentSnapshotResponse
	if err := json.Unmarshal(agRaw, &agSnap); err != nil {
		t.Fatalf("unmarshal gui.agent.snapshot: %v", err)
	}
	if agSnap.PaneUID != agentPane.UID {
		t.Fatalf("expected agent paneUid %s, got %s", agentPane.UID, agSnap.PaneUID)
	}
	var agMap map[string]json.RawMessage
	if err := json.Unmarshal(agRaw, &agMap); err != nil {
		t.Fatalf("unmarshal agent map: %v", err)
	}
	for _, field := range []string{"items", "plan", "permissions", "queued", "availableModels"} {
		if string(agMap[field]) == "null" || len(agMap[field]) == 0 {
			t.Fatalf("expected %s to marshal as [], got %q", field, string(agMap[field]))
		}
	}

	// Themes list & set.
	themes := callTestRPC[daemon.GUIThemesResponse](t, mgr, daemon.ActionGUIThemes, nil)
	if themes.ActiveName != "mist-navy" {
		t.Fatalf("expected default GUI theme mist-navy, got %q", themes.ActiveName)
	}
	contrastCount, monoCount := 0, 0
	var mist *daemon.GUIThemeDTO
	for i := range themes.Themes {
		th := &themes.Themes[i]
		if th.Category == "contrast" {
			contrastCount++
		} else if th.Category == "mono" {
			monoCount++
		}
		if th.Name == "mist-navy" {
			mist = th
		}
	}
	if contrastCount != 8 || monoCount != 3 {
		t.Fatalf("expected 8 contrast and 3 mono themes, got contrast=%d mono=%d", contrastCount, monoCount)
	}
	if mist == nil || mist.SidebarBG == "" || mist.TopBarBG == "" || mist.CanvasBG == "" || mist.AccentSecondary == "" {
		t.Fatalf("expected mist-navy dual-tone studio tokens populated, got %+v", mist)
	}
	if mist.SidebarIsLight || !mist.IsLight {
		t.Fatalf("expected mist-navy to pair dark chrome (sidebarIsLight=false) with light canvas (isLight=true), got %+v", mist)
	}
	updated := callTestRPC[daemon.GUIThemesResponse](t, mgr, daemon.ActionGUISetTheme, daemon.GUISetThemeRequest{
		Name: "dodo-mint",
	})
	if updated.ActiveName != "dodo-mint" {
		t.Fatalf("expected active theme dodo-mint, got %q", updated.ActiveName)
	}
	if mgr.cfg.Theme.GUI != "dodo-mint" {
		t.Fatalf("expected cfg.Theme.GUI=dodo-mint, got %q", mgr.cfg.Theme.GUI)
	}
	if mgr.cfg.Theme.Name != "dodo" {
		t.Fatalf("expected TUI cfg.Theme.Name to remain dodo, got %q", mgr.cfg.Theme.Name)
	}
}

func TestGUISubscribePTYRaw(t *testing.T) {
	mgr := newGUITestManager(t)
	splitResp := callTestRPC[daemon.MuxSplitResponse](t, mgr, daemon.ActionMuxSplit, daemon.MuxSplitRequest{
		Axis: "horizontal",
		Kind: "terminal",
	})

	// Attach a pipe session to the terminal tab so we can feed deterministic bytes.
	mgr.mu.Lock()
	_, p, tt, err := mgr.resolveTerminalTabLocked(splitResp.Pane.UID, 0)
	if err != nil {
		mgr.mu.Unlock()
		t.Fatalf("resolveTerminalTabLocked: %v", err)
	}
	sess := terminal.NewPipeSession(nil, 80, 24, nil)
	tt.VTMu.Lock()
	tt.Session = sess
	tt.Exited = false
	tt.VTMu.Unlock()
	paneUID := p.UID
	mgr.mu.Unlock()
	defer sess.Close()

	sess.Feed([]byte("HELLO_INIT"))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events := make(chan daemon.GUIPTYStreamEvent, 16)
	done := make(chan error, 1)
	payload, _ := json.Marshal(daemon.MuxSubscribeRequest{
		Kind:   "pty_raw",
		Target: paneUID,
	})
	go func() {
		done <- mgr.HandleSubscribeRPC(ctx, payload, func(raw json.RawMessage) error {
			if len(raw) == 0 {
				return nil
			}
			var ev daemon.GUIPTYStreamEvent
			if err := json.Unmarshal(raw, &ev); err != nil {
				return err
			}
			events <- ev
			return nil
		})
	}()

	// Expect pty.init with HELLO_INIT.
	select {
	case ev := <-events:
		if ev.Type != "pty.init" {
			t.Fatalf("expected pty.init, got %s", ev.Type)
		}
		got, _ := base64.StdEncoding.DecodeString(ev.DataBase64)
		if string(got) != "HELLO_INIT" {
			t.Fatalf("expected HELLO_INIT, got %q", string(got))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for pty.init")
	}

	// Feed live chunk and verify delivery.
	sess.Feed([]byte("LIVE_OK"))
	select {
	case ev := <-events:
		if ev.Type != "pty.data" {
			t.Fatalf("expected pty.data, got %s", ev.Type)
		}
		got, _ := base64.StdEncoding.DecodeString(ev.DataBase64)
		if string(got) != "LIVE_OK" {
			t.Fatalf("expected LIVE_OK, got %q", string(got))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for live pty.data")
	}

	// Resize via RPC.
	callTestRPC[daemon.MuxOKResponse](t, mgr, daemon.ActionGUIPTYResize, daemon.GUIPTYResizeRequest{
		Target: paneUID,
		Cols:   100,
		Rows:   32,
	})
	if sess.Width != 100 || sess.Height != 32 {
		t.Fatalf("expected 100x32 after resize, got %dx%d", sess.Width, sess.Height)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("subscribe returned error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("subscribe did not stop after cancel")
	}
}

func TestGUITabMoveAndMovePaneToTabAndPTYTabMove(t *testing.T) {
	mgr := newGUITestManager(t)
	// Create a second tab with a terminal pane.
	tab2Resp := callTestRPC[daemon.MuxNewTabResponse](t, mgr, daemon.ActionMuxNewTab, daemon.MuxNewTabRequest{
		Kind: "terminal",
	})
	snap1 := callTestRPC[daemon.GUISnapshotResponse](t, mgr, daemon.ActionGUISnapshot, nil)
	ws := snap1.Workspaces[0]
	if len(ws.Tabs) != 2 {
		t.Fatalf("expected 2 tabs, got %d", len(ws.Tabs))
	}
	firstTabID := ws.Tabs[0].ID
	secondTabID := ws.Tabs[1].ID

	// Move second tab to index 0.
	callTestRPC[daemon.MuxOKResponse](t, mgr, daemon.ActionGUITabMove, daemon.GUITabMoveRequest{
		WorkspaceID: ws.ID,
		TabID:       secondTabID,
		NewIndex:    0,
	})
	snap2 := callTestRPC[daemon.GUISnapshotResponse](t, mgr, daemon.ActionGUISnapshot, nil)
	if snap2.Workspaces[0].Tabs[0].ID != secondTabID {
		t.Fatalf("expected tab %d moved to index 0, got %d", secondTabID, snap2.Workspaces[0].Tabs[0].ID)
	}

	// Split tab 2 so it has two panes, then move one into firstTabID.
	splitResp := callTestRPC[daemon.MuxSplitResponse](t, mgr, daemon.ActionMuxSplit, daemon.MuxSplitRequest{
		Axis: "horizontal",
		Kind: "terminal",
	})
	callTestRPC[daemon.MuxOKResponse](t, mgr, daemon.ActionGUILayoutMovePaneToTab, daemon.GUILayoutMovePaneToTabRequest{
		WorkspaceID:   ws.ID,
		SourcePaneUID: splitResp.Pane.UID,
		TargetTabID:   firstTabID,
	})
	snap3 := callTestRPC[daemon.GUISnapshotResponse](t, mgr, daemon.ActionGUISnapshot, nil)
	var foundInFirst bool
	for _, tab := range snap3.Workspaces[0].Tabs {
		if tab.ID == firstTabID {
			for _, p := range tab.Panes {
				if p.UID == splitResp.Pane.UID {
					foundInFirst = true
				}
			}
		}
	}
	if !foundInFirst {
		t.Fatalf("expected moved pane %s to appear in tab %d", splitResp.Pane.UID, firstTabID)
	}

	// Create a second terminal sub-tab and reorder it to index 0.
	termUID := tab2Resp.Pane.UID
	ptNew := callTestRPC[daemon.GUIPTYTabResponse](t, mgr, daemon.ActionGUIPTYTab, daemon.GUIPTYTabRequest{
		Op:     "new",
		Target: termUID,
		Title:  "second",
	})
	if len(ptNew.Tabs) != 2 {
		t.Fatalf("expected 2 terminal tabs, got %d", len(ptNew.Tabs))
	}
	movedID := ptNew.Tabs[1].ID
	ptMove := callTestRPC[daemon.GUIPTYTabResponse](t, mgr, daemon.ActionGUIPTYTab, daemon.GUIPTYTabRequest{
		Op:        "move",
		Target:    termUID,
		TermTabID: movedID,
		NewIndex:  0,
	})
	if ptMove.Tabs[0].ID != movedID {
		t.Fatalf("expected terminal tab %d moved to index 0, got %d", movedID, ptMove.Tabs[0].ID)
	}
}
