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
)

func TestGUIPhase4SyncInputAndZoomGuard(t *testing.T) {
	dir := t.TempDir()
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        dir,
		Config:      config.Default(),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	// Split a second terminal pane in active tab.
	sp := callTestRPC[daemon.MuxSplitResponse](t, mgr, daemon.ActionMuxSplit, daemon.MuxSplitRequest{
		Axis: "horizontal",
		Kind: "terminal",
	})
	if sp.Pane.UID == "" {
		t.Fatal("expected split pane UID")
	}

	// Enable SyncInput.
	syncResp := callTestRPC[daemon.MuxSyncInputResponse](t, mgr, daemon.ActionMuxSyncInput, daemon.MuxSyncInputRequest{Mode: "on"})
	if !syncResp.SyncInput {
		t.Fatal("expected syncInput=true")
	}
	snap := callTestRPC[daemon.GUISnapshotResponse](t, mgr, daemon.ActionGUISnapshot, nil)
	if !snap.Workspaces[0].Tabs[0].SyncInput {
		t.Fatal("expected gui.snapshot tab syncInput=true")
	}

	// Disable via toggle.
	syncOff := callTestRPC[daemon.MuxSyncInputResponse](t, mgr, daemon.ActionMuxSyncInput, daemon.MuxSyncInputRequest{Mode: "toggle"})
	if syncOff.SyncInput {
		t.Fatal("expected syncInput=false after toggle")
	}

	// Agent metadata exposes availableAgents & non-nil slashCommands.
	agPane := callTestRPC[daemon.MuxSplitResponse](t, mgr, daemon.ActionMuxSplit, daemon.MuxSplitRequest{
		Axis: "vertical",
		Kind: "agent",
	})
	rawAg, err := mgr.HandleControlRPC(context.Background(), daemon.ActionGUIAgentSnapshot, mustJSON(t, daemon.GUIAgentSnapshotRequest{Target: agPane.Pane.UID}))
	if err != nil {
		t.Fatal(err)
	}
	var agMap map[string]json.RawMessage
	if err := json.Unmarshal(rawAg, &agMap); err != nil {
		t.Fatal(err)
	}
	if len(agMap["availableAgents"]) == 0 || string(agMap["availableAgents"]) == "null" {
		t.Fatalf("expected non-null availableAgents, got %s", string(agMap["availableAgents"]))
	}
	if len(agMap["slashCommands"]) == 0 || string(agMap["slashCommands"]) == "null" {
		t.Fatalf("expected non-null slashCommands, got %s", string(agMap["slashCommands"]))
	}
}

func TestGUIPhase4MCPNativeHooksSkillsAndWorkflow(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.jsonc")
	if err := os.WriteFile(cfgPath, []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	// Seed a workspace skill.
	skillDir := filepath.Join(dir, ".dodo", "skills", "demo-skill")
	if err := os.MkdirAll(skillDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: Demo Skill\ndescription: A demo skill\n---\nHello world\n"), 0644); err != nil {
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

	// 1. MCP upsert with secret env — assert raw JSON NEVER leaks secret value!
	const mcpSecret = "mcp-secret-token-never-expose-777"
	callTestRPC[daemon.GUIMCPActionResponse](t, mgr, daemon.ActionGUIMCPAction, daemon.GUIMCPActionRequest{
		Op:        "upsert",
		ServerID:  "demo-mcp",
		Transport: "stdio",
		Command:   "echo",
		Args:      []string{"ok"},
		Env:       map[string]string{"MY_API_SECRET": mcpSecret},
	})
	rawMCP, err := mgr.HandleControlRPC(context.Background(), daemon.ActionGUIMCPAction, json.RawMessage(`{"op":"list"}`))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawMCP), mcpSecret) {
		t.Fatalf("SECURITY VIOLATION: MCP env secret leaked: %s", string(rawMCP))
	}
	var mcpResp daemon.GUIMCPActionResponse
	if err := json.Unmarshal(rawMCP, &mcpResp); err != nil {
		t.Fatal(err)
	}
	if len(mcpResp.Servers) != 1 || len(mcpResp.Servers[0].EnvKeys) != 1 || mcpResp.Servers[0].EnvKeys[0] != "MY_API_SECRET" {
		t.Fatalf("unexpected MCP servers list: %+v", mcpResp.Servers)
	}
	toggled := callTestRPC[daemon.GUIMCPActionResponse](t, mgr, daemon.ActionGUIMCPAction, daemon.GUIMCPActionRequest{
		Op:       "toggle",
		ServerID: "demo-mcp",
		Disabled: true,
	})
	if !toggled.Servers[0].Disabled {
		t.Fatal("expected demo-mcp disabled")
	}
	deleted := callTestRPC[daemon.GUIMCPActionResponse](t, mgr, daemon.ActionGUIMCPAction, daemon.GUIMCPActionRequest{
		Op:       "delete",
		ServerID: "demo-mcp",
	})
	if len(deleted.Servers) != 0 {
		t.Fatalf("expected 0 servers after delete, got %d", len(deleted.Servers))
	}

	// 2. Native lifecycle hooks CRUD.
	hAdd := callTestRPC[daemon.GUINativeHooksActionResponse](t, mgr, daemon.ActionGUINativeHooksAction, daemon.GUINativeHooksActionRequest{
		Op:        "upsert",
		Index:     -1,
		Event:     "PostEdit",
		MatchTool: "edit_file",
		Command:   "gofmt",
		Args:      []string{"-w"},
	})
	if len(hAdd.Hooks) != 1 || hAdd.Hooks[0].Event != "PostEdit" {
		t.Fatalf("unexpected hooks after add: %+v", hAdd.Hooks)
	}
	hTog := callTestRPC[daemon.GUINativeHooksActionResponse](t, mgr, daemon.ActionGUINativeHooksAction, daemon.GUINativeHooksActionRequest{
		Op:       "toggle",
		Index:    0,
		Disabled: true,
	})
	if !hTog.Hooks[0].Disabled {
		t.Fatal("expected hook disabled")
	}
	hDel := callTestRPC[daemon.GUINativeHooksActionResponse](t, mgr, daemon.ActionGUINativeHooksAction, daemon.GUINativeHooksActionRequest{
		Op:    "delete",
		Index: 0,
	})
	if len(hDel.Hooks) != 0 {
		t.Fatalf("expected 0 hooks after delete, got %d", len(hDel.Hooks))
	}

	// 3. Skills list & toggle.
	skList := callTestRPC[daemon.GUISkillsActionResponse](t, mgr, daemon.ActionGUISkillsAction, daemon.GUISkillsActionRequest{Op: "list"})
	foundDemo := false
	for _, s := range skList.Skills {
		if s.ID == "demo-skill" {
			foundDemo = true
		}
	}
	if !foundDemo {
		t.Fatalf("expected demo-skill discovered, got %+v", skList.Skills)
	}
	skTog := callTestRPC[daemon.GUISkillsActionResponse](t, mgr, daemon.ActionGUISkillsAction, daemon.GUISkillsActionRequest{
		Op:       "toggle",
		SkillID:  "demo-skill",
		Disabled: true,
	})
	for _, s := range skTog.Skills {
		if s.ID == "demo-skill" && !s.Disabled {
			t.Fatal("expected demo-skill disabled after toggle")
		}
	}

	// 4. Workflows: reject invalid YAML, trust check, run & schedule/unschedule.
	if _, err := mgr.HandleControlRPC(context.Background(), daemon.ActionGUIWorkflowAction, mustJSON(t, daemon.GUIWorkflowActionRequest{
		Op:   "run",
		YAML: "not: [valid: yaml",
	})); err == nil {
		t.Fatal("expected invalid YAML error")
	}

	validYAML := "name: demo-wf\nmax_parallel: 2\ntasks:\n  plan:\n    agent: dodo\n    worktree: current\n    prompt: say hi\n"
	if _, err := mgr.HandleControlRPC(context.Background(), daemon.ActionGUIWorkflowAction, mustJSON(t, daemon.GUIWorkflowActionRequest{
		Op:   "run",
		YAML: validYAML,
	})); err == nil {
		t.Fatal("expected trust error before trusting folder")
	}

	trust := true
	callTestRPC[daemon.GUISettingsSnapshotResponse](t, mgr, daemon.ActionGUISettingsSave, daemon.GUISettingsSaveRequest{
		TrustCurrentFolder: &trust,
	})

	wfRun := callTestRPC[daemon.GUIWorkflowActionResponse](t, mgr, daemon.ActionGUIWorkflowAction, daemon.GUIWorkflowActionRequest{
		Op:   "run",
		YAML: validYAML,
	})
	if wfRun.RunID == "" {
		t.Fatalf("expected non-empty runId from workflow.run, got %+v", wfRun)
	}
	wfSched := callTestRPC[daemon.GUIWorkflowActionResponse](t, mgr, daemon.ActionGUIWorkflowAction, daemon.GUIWorkflowActionRequest{
		Op:           "schedule",
		YAML:         validYAML,
		EveryMinutes: 10,
	})
	if len(wfSched.Schedules) != 1 || wfSched.Schedules[0].Name != "demo-wf" {
		t.Fatalf("expected 1 schedule, got %+v", wfSched.Schedules)
	}
	wfUn := callTestRPC[daemon.GUIWorkflowActionResponse](t, mgr, daemon.ActionGUIWorkflowAction, daemon.GUIWorkflowActionRequest{
		Op:         "unschedule",
		ScheduleID: wfSched.Schedules[0].ID,
	})
	if len(wfUn.Schedules) != 0 {
		t.Fatalf("expected 0 schedules after unschedule, got %d", len(wfUn.Schedules))
	}
}

func TestGUIPhase4ScriptsPSAndPowerMux(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Makefile"), []byte("hello:\n\techo hi\n"), 0644); err != nil {
		t.Fatal(err)
	}
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        dir,
		Config:      config.Default(),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	scripts := callTestRPC[daemon.MuxScriptsResponse](t, mgr, daemon.ActionMuxScripts, daemon.MuxScriptsRequest{})
	if len(scripts.Scripts) == 0 {
		t.Fatalf("expected discovered Makefile script, got %+v", scripts)
	}

	ps := callTestRPC[daemon.MuxPSResponse](t, mgr, daemon.ActionMuxPS, daemon.MuxPSRequest{NoCache: true})
	if len(ps.Workspaces) == 0 {
		t.Fatalf("expected workspaces in mux.ps, got %+v", ps)
	}

	saved := callTestRPC[daemon.MuxSessionSnapshotResponse](t, mgr, daemon.ActionMuxSaveSession, daemon.MuxSessionSnapshotRequest{
		Path: filepath.Join(dir, "session.json"),
	})
	if !saved.OK || saved.Workspaces < 1 {
		t.Fatalf("unexpected save_session response: %+v", saved)
	}

	// Agent sessions & rewinds return non-nil arrays.
	agPane := callTestRPC[daemon.MuxSplitResponse](t, mgr, daemon.ActionMuxSplit, daemon.MuxSplitRequest{
		Axis: "horizontal",
		Kind: "agent",
	})
	sessRaw, err := mgr.HandleControlRPC(context.Background(), daemon.ActionGUIAgentSessions, mustJSON(t, daemon.GUIAgentSessionsRequest{Target: agPane.Pane.UID}))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(sessRaw), `"sessions":[`) {
		t.Fatalf("expected non-null sessions array, got %s", string(sessRaw))
	}
	rwRaw, err := mgr.HandleControlRPC(context.Background(), daemon.ActionGUIAgentRewinds, mustJSON(t, daemon.GUIAgentRewindsRequest{Target: agPane.Pane.UID}))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rwRaw), `"points":[`) {
		t.Fatalf("expected non-null points array, got %s", string(rwRaw))
	}

	// Rename & balance & break_pane.
	callTestRPC[daemon.MuxOKResponse](t, mgr, daemon.ActionMuxRenamePane, daemon.MuxRenameRequest{Target: agPane.Pane.UID, Title: "MyAgent"})
	callTestRPC[daemon.MuxOKResponse](t, mgr, daemon.ActionMuxBalanceLayout, daemon.MuxTargetRequest{})
	br := callTestRPC[daemon.MuxBreakPaneResponse](t, mgr, daemon.ActionMuxBreakPane, daemon.MuxBreakPaneRequest{Target: agPane.Pane.UID, Title: "BrokenTab"})
	if !br.OK || br.Tab.ID == 0 {
		t.Fatalf("unexpected break_pane response: %+v", br)
	}
}
