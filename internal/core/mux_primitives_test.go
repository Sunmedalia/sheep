package core

import (
	"context"
	"encoding/json"
	"math"
	"testing"

	"dodo/internal/config"
	"dodo/internal/daemon"
)

func TestBuildPresetLayoutRecursiveBalanceAndBalanceRatios(t *testing.T) {
	// 8 panes in even-h must distribute near-equally without right-skew clamping at 0.15.
	ids := []int{1, 2, 3, 4, 5, 6, 7, 8}
	root, err := BuildPresetLayout(ids, PresetEvenH)
	if err != nil {
		t.Fatalf("BuildPresetLayout even-h failed: %v", err)
	}
	rects, _ := root.Layout(Rect{X: 0, Y: 0, W: 160, H: 40}, 0)
	for _, id := range ids {
		r := rects[id]
		if r.W < 18 || r.W > 22 {
			t.Fatalf("expected balanced width ~20 for pane %d among 8 panes, got %d", id, r.W)
		}
	}

	// PresetSingle must succeed even with multiple panes.
	if _, err := BuildPresetLayout(ids, PresetSingle); err != nil {
		t.Fatalf("BuildPresetLayout single failed: %v", err)
	}

	// BalanceRatios equalizes skewed ratios without altering split topology.
	skewed := &LayoutNode{
		Axis:  SplitHorizontal,
		Ratio: 0.2,
		Left:  &LayoutNode{PaneID: 1},
		Right: &LayoutNode{
			Axis:  SplitHorizontal,
			Ratio: 0.8,
			Left:  &LayoutNode{PaneID: 2},
			Right: &LayoutNode{PaneID: 3},
		},
	}
	skewed.BalanceRatios()
	if math.Abs(skewed.Ratio-1.0/3.0) > 0.02 || math.Abs(skewed.Right.Ratio-0.5) > 0.02 {
		t.Fatalf("expected balanced ratios ~0.333 and ~0.50, got %.3f and %.3f", skewed.Ratio, skewed.Right.Ratio)
	}
}

func TestBreakJoinSwapSyncAndPopupPrimitivesAndRPC(t *testing.T) {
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
		t.Fatalf("SplitActive failed: %v", err)
	}

	// Swap cycle via public API
	if !mgr.SwapActivePaneCycle(1) {
		t.Fatal("SwapActivePaneCycle failed")
	}
	leaves := ws.Layout.LeafIDs()
	if leaves[0] != p2.ID || leaves[1] != p1.ID {
		t.Fatalf("expected swapped leaves [%d, %d], got %v", p2.ID, p1.ID, leaves)
	}

	// Break p2 into its own tab via RPC
	raw, err := mgr.HandleControlRPC(context.Background(), daemon.ActionMuxBreakPane, mustJSON(t, daemon.MuxBreakPaneRequest{
		Target: mgr.PaneRefByID(p2.ID),
		Title:  "broken-term",
	}))
	if err != nil {
		t.Fatalf("mux.break_pane failed: %v", err)
	}
	var breakResp daemon.MuxBreakPaneResponse
	if err := json.Unmarshal(raw, &breakResp); err != nil {
		t.Fatal(err)
	}
	if !breakResp.OK || breakResp.Tab.Title != "broken-term" || len(ws.tabs) != 2 {
		t.Fatalf("unexpected break response: %+v tabs=%d", breakResp, len(ws.tabs))
	}
	if breakResp.Tab.Ref != "w1:t2" || !ValidEntityUID(breakResp.Tab.UID, UIDPrefixTab) || breakResp.Tab.WorkspaceRef != "w1" || breakResp.Tab.WorkspaceID != ws.ID || breakResp.Tab.ActivePaneRef != PaneRef(ws.ID, breakResp.Tab.ID, p2.ID) {
		t.Fatalf("expected canonical tab ref/uid/activePaneRef in break response, got %+v", breakResp.Tab)
	}

	// Switch back to tab1 and ensure 2 leaves exist before testing balance_layout.
	_ = mgr.SwitchWorkspaceTab(ws.ID, ws.tabs[0].ID)
	if _, err := mgr.SplitActive(SplitHorizontal, PaneTerminal); err != nil {
		t.Fatalf("split before balance failed: %v", err)
	}
	// Balance layout via RPC
	ws.Layout.Ratio = 0.2
	if _, err := mgr.HandleControlRPC(context.Background(), daemon.ActionMuxBalanceLayout, nil); err != nil {
		t.Fatalf("mux.balance_layout failed: %v", err)
	}
	if math.Abs(ws.Layout.Ratio-0.5) > 0.01 {
		t.Fatalf("expected ratio 0.50 after balance, got %.3f", ws.Layout.Ratio)
	}

	// Synchronize-panes via RPC
	syncRaw, err := mgr.HandleControlRPC(context.Background(), daemon.ActionMuxSyncInput, mustJSON(t, daemon.MuxSyncInputRequest{Mode: "on"}))
	if err != nil {
		t.Fatalf("mux.sync_input failed: %v", err)
	}
	var syncResp daemon.MuxSyncInputResponse
	_ = json.Unmarshal(syncRaw, &syncResp)
	if !syncResp.SyncInput || !ws.WorkspaceTab.SyncInput {
		t.Fatalf("expected SyncInput=true, got %+v", syncResp)
	}

	// Floating popup open -> toggle hide -> toggle show -> close via RPC (leaves BSP intact)
	popRaw, err := mgr.HandleControlRPC(context.Background(), daemon.ActionMuxPopup, mustJSON(t, daemon.MuxPopupRequest{
		Title:  "scratch",
		Toggle: true,
	}))
	if err != nil {
		t.Fatalf("mux.popup open failed: %v", err)
	}
	var popResp daemon.MuxPopupResponse
	_ = json.Unmarshal(popRaw, &popResp)
	if !popResp.Visible || popResp.Pane == nil {
		t.Fatalf("expected visible popup pane, got %+v", popResp)
	}
	if len(ws.Layout.LeafIDs()) != 2 {
		t.Fatalf("floating popup must not disturb BSP layout leaves: %v", ws.Layout.LeafIDs())
	}

	// Toggle hides popup without destroying it
	popRaw2, err := mgr.HandleControlRPC(context.Background(), daemon.ActionMuxPopup, mustJSON(t, daemon.MuxPopupRequest{Toggle: true}))
	if err != nil {
		t.Fatalf("mux.popup hide failed: %v", err)
	}
	var popResp2 daemon.MuxPopupResponse
	_ = json.Unmarshal(popRaw2, &popResp2)
	if popResp2.Visible || ws.Floating == nil {
		t.Fatalf("expected hidden keep-alive popup, got resp=%+v floating=%+v", popResp2, ws.Floating)
	}

	// Close destroys popup
	if _, err := mgr.HandleControlRPC(context.Background(), daemon.ActionMuxPopup, mustJSON(t, daemon.MuxPopupRequest{Close: true})); err != nil {
		t.Fatalf("mux.popup close failed: %v", err)
	}
	if ws.Floating != nil {
		t.Fatalf("expected ws.Floating nil after close")
	}
}

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
