package core

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dodo/internal/config"
	"dodo/internal/daemon"
	"dodo/internal/orchestration"
)

func TestGUIPhase3FloatingPopupAndPTYResolution(t *testing.T) {
	dir := t.TempDir()
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        dir,
		Config:      config.Default(),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	pop := callTestRPC[daemon.MuxPopupResponse](t, mgr, daemon.ActionMuxPopup, daemon.MuxPopupRequest{
		Title:     "Scratchpad",
		WidthPct:  80,
		HeightPct: 70,
	})
	if !pop.OK || !pop.Visible || pop.Pane == nil || pop.Pane.UID == "" {
		t.Fatalf("unexpected popup response: %+v", pop)
	}

	snap := callTestRPC[daemon.GUISnapshotResponse](t, mgr, daemon.ActionGUISnapshot, nil)
	if len(snap.Workspaces) == 0 || snap.Workspaces[0].Floating == nil {
		t.Fatalf("expected floating pane metadata in gui.snapshot, got %+v", snap.Workspaces)
	}
	fl := snap.Workspaces[0].Floating
	if !fl.Visible || fl.PaneUID != pop.Pane.UID || fl.Title != "Scratchpad" {
		t.Fatalf("unexpected floating metadata: %+v", fl)
	}

	// Ensure resolveTerminalTabLocked resolves the floating pane UID for PTY WS streaming.
	mgr.mu.RLock()
	_, p, tt, err := mgr.resolveTerminalTabLocked(fl.PaneUID, 0)
	mgr.mu.RUnlock()
	if err != nil || p == nil || tt == nil || p.UID != fl.PaneUID {
		t.Fatalf("expected resolveTerminalTabLocked to resolve floating pane UID, err=%v p=%v tt=%v", err, p, tt)
	}

	// Toggle hides while preserving live floating metadata.
	popHide := callTestRPC[daemon.MuxPopupResponse](t, mgr, daemon.ActionMuxPopup, daemon.MuxPopupRequest{
		Toggle: true,
	})
	if !popHide.OK || popHide.Visible {
		t.Fatalf("expected toggle to hide popup, got %+v", popHide)
	}
	snapHidden := callTestRPC[daemon.GUISnapshotResponse](t, mgr, daemon.ActionGUISnapshot, nil)
	if snapHidden.Workspaces[0].Floating == nil || snapHidden.Workspaces[0].Floating.Visible {
		t.Fatalf("expected floating present with visible=false, got %+v", snapHidden.Workspaces[0].Floating)
	}

	// Close removes floating metadata.
	popClose := callTestRPC[daemon.MuxPopupResponse](t, mgr, daemon.ActionMuxPopup, daemon.MuxPopupRequest{
		Close: true,
	})
	if !popClose.OK || popClose.Visible {
		t.Fatalf("expected close ok, got %+v", popClose)
	}
	snapClosed := callTestRPC[daemon.GUISnapshotResponse](t, mgr, daemon.ActionGUISnapshot, nil)
	if snapClosed.Workspaces[0].Floating != nil {
		t.Fatalf("expected floating nil after close, got %+v", snapClosed.Workspaces[0].Floating)
	}
}

func TestGUIPhase3SettingsProvidersSecretsMaskingAndHooks(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.jsonc")
	if err := os.WriteFile(cfgPath, []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.FilePath = cfgPath

	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        dir,
		Config:      cfg,
		SkipTermPTY: true,
	})
	defer mgr.Close()

	const rawSecret = "sk-super-secret-value-never-leak-12345"

	// 1. Add provider with API key.
	addResp := callTestRPC[daemon.GUIProviderActionResponse](t, mgr, daemon.ActionGUIProviderAction, daemon.GUIProviderActionRequest{
		Op:         "upsert_provider",
		ProviderID: "acme",
		Kind:       "openai-chat",
		Name:       "ACME AI",
		BaseURL:    "https://api.acme.example/v1",
		APIKey:     rawSecret,
	})
	if !addResp.OK || addResp.Settings == nil {
		t.Fatalf("upsert_provider failed: %+v", addResp)
	}

	// 2. Assert raw JSON snapshot NEVER contains secret string, yet reports hasApiKey: true.
	rawSnap, err := mgr.HandleControlRPC(context.Background(), daemon.ActionGUISettingsSnapshot, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawSnap), rawSecret) {
		t.Fatalf("SECURITY VIOLATION: raw secret leaked in gui.settings.snapshot: %s", string(rawSnap))
	}
	var snap daemon.GUISettingsSnapshotResponse
	if err := json.Unmarshal(rawSnap, &snap); err != nil {
		t.Fatal(err)
	}
	if len(snap.Providers) != 1 || !snap.Providers[0].HasAPIKey {
		t.Fatalf("expected 1 provider with hasApiKey=true, got %+v", snap.Providers)
	}

	// 3. Add model & set default model.
	callTestRPC[daemon.GUIProviderActionResponse](t, mgr, daemon.ActionGUIProviderAction, daemon.GUIProviderActionRequest{
		Op:            "upsert_model",
		ProviderID:    "acme",
		ModelID:       "acme-coder-v1",
		ModelName:     "ACME Coder",
		ContextWindow: 128000,
	})
	defResp := callTestRPC[daemon.GUIProviderActionResponse](t, mgr, daemon.ActionGUIProviderAction, daemon.GUIProviderActionRequest{
		Op:         "set_default_model",
		ProviderID: "acme",
		ModelID:    "acme-coder-v1",
	})
	if defResp.Settings.DefaultProvider != "acme" || defResp.Settings.DefaultModel != "acme-coder-v1" {
		t.Fatalf("expected default acme/acme-coder-v1, got %s/%s", defResp.Settings.DefaultProvider, defResp.Settings.DefaultModel)
	}

	// 4. Save safety & native web settings.
	mode := "plan"
	pol := "block"
	webEnabled := false
	reqPerm := true
	trust := true
	maxRes := 8
	saved := callTestRPC[daemon.GUISettingsSnapshotResponse](t, mgr, daemon.ActionGUISettingsSave, daemon.GUISettingsSaveRequest{
		DefaultMode:              &mode,
		SensitiveFilePolicy:      &pol,
		RequireCommandPermission: &reqPerm,
		TrustCurrentFolder:       &trust,
		WebEnabled:               &webEnabled,
		WebRequirePermission:     &reqPerm,
		WebMaxResults:            &maxRes,
	})
	if saved.DefaultMode != "plan" || saved.SensitiveFilePolicy != "block" || !saved.RequireCommandPermission || !saved.FolderTrusted || saved.Web.Enabled || !saved.Web.RequirePermission || saved.Web.MaxResults != 8 {
		t.Fatalf("unexpected saved settings: %+v", saved)
	}

	// 5. Hook list returns non-nil slices.
	hookRaw, err := mgr.HandleControlRPC(context.Background(), daemon.ActionGUIHookAction, json.RawMessage(`{"op":"list","scope":"project"}`))
	if err != nil {
		t.Fatal(err)
	}
	var hookResp daemon.GUIHookActionResponse
	if err := json.Unmarshal(hookRaw, &hookResp); err != nil {
		t.Fatal(err)
	}
	if !hookResp.OK || hookResp.Scope != "project" || len(hookResp.Harnesses) == 0 {
		t.Fatalf("unexpected hook list response: %+v", hookResp)
	}
	for _, h := range hookResp.Harnesses {
		if h.HookEvents == nil || h.HookIssues == nil {
			t.Fatalf("expected non-nil hookEvents/hookIssues for %s", h.ID)
		}
	}

	// 6. Verify deleting secret clears hasApiKey.
	clr := callTestRPC[daemon.GUIProviderActionResponse](t, mgr, daemon.ActionGUIProviderAction, daemon.GUIProviderActionRequest{
		Op:          "set_api_key",
		ProviderID:  "acme",
		ClearAPIKey: true,
	})
	if clr.Settings.Providers[0].HasAPIKey {
		t.Fatalf("expected hasApiKey=false after clear")
	}
}

func TestGUIPhase3InboxAndOrchestrationRPCs(t *testing.T) {
	dir := t.TempDir()
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        dir,
		Config:      config.Default(),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	// Inbox send, list, ack, delete.
	sent := callTestRPC[daemon.MuxInboxResponse](t, mgr, daemon.ActionMuxInbox, daemon.MuxInboxRequest{
		Action: "send",
		From:   "claude",
		To:     "human",
		Kind:   "handoff",
		Title:  "Phase 3 ready",
		Body:   "All checks passed.",
	})
	if !sent.OK || sent.Message == nil || sent.Message.ID == 0 {
		t.Fatalf("unexpected inbox send response: %+v", sent)
	}
	list := callTestRPC[daemon.MuxInboxResponse](t, mgr, daemon.ActionMuxInbox, daemon.MuxInboxRequest{
		Action:        "list",
		AllWorkspaces: true,
	})
	if len(list.Messages) != 1 || list.Unread != 1 {
		t.Fatalf("expected 1 unread inbox message, got len=%d unread=%d", len(list.Messages), list.Unread)
	}
	callTestRPC[daemon.MuxInboxResponse](t, mgr, daemon.ActionMuxInbox, daemon.MuxInboxRequest{
		Action:    "ack",
		Reader:    "human",
		MessageID: sent.Message.ID,
	})
	listAfter := callTestRPC[daemon.MuxInboxResponse](t, mgr, daemon.ActionMuxInbox, daemon.MuxInboxRequest{
		Action:        "list",
		AllWorkspaces: true,
	})
	if listAfter.Unread != 0 {
		t.Fatalf("expected 0 unread after ack, got %d", listAfter.Unread)
	}

	// Orchestration run.create + task.create + run.list.
	runCreated := callTestRPC[orchestration.Response](t, mgr, orchestration.Action, orchestration.Request{
		Op:    "run.create",
		Title: "Phase 3 GUI",
		Limit: 2,
	})
	if runCreated.RunID == "" {
		t.Fatalf("expected non-empty runId, got %+v", runCreated)
	}
	runs := callTestRPC[orchestration.Response](t, mgr, orchestration.Action, orchestration.Request{
		Op: "run.list",
	})
	if len(runs.Runs) != 1 || runs.Runs[0].Title != "Phase 3 GUI" {
		t.Fatalf("unexpected run.list response: %+v", runs)
	}
}
