package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"dodo/internal/daemon"
	"dodo/internal/group"
	"dodo/internal/orchestration"
)

// HandleControlRPC implements daemon.Server.SetControlHandler for all `dodo mux` actions.
func (m *WorkspaceManager) HandleControlRPC(ctx context.Context, action string, payload json.RawMessage) (json.RawMessage, error) {
	switch action {
	case orchestration.Action:
		var req orchestration.Request
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.Orchestrate(ctx, req)
		if err != nil {
			return nil, invalidControl(err.Error())
		}
		return marshalControl(res)

	case daemon.ActionMuxList:
		var req daemon.MuxListRequest
		_ = decodeOptionalJSON(payload, &req)
		return marshalControl(m.muxList(req))

	case daemon.ActionMuxCapture:
		var req daemon.MuxCaptureRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxCapture(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxSend:
		var req daemon.MuxSendRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxSend(ctx, req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxWait:
		var req daemon.MuxWaitRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxWait(ctx, req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxExec:
		var req daemon.MuxExecRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxExec(ctx, req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxSplit:
		var req daemon.MuxSplitRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxSplit(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxNewWorkspace:
		var req daemon.MuxNewWorkspaceRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxNewWorkspace(ctx, req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxFocus:
		var req daemon.MuxTargetRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxFocus(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxZoom:
		var req daemon.MuxZoomRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxZoom(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxResize:
		var req daemon.MuxResizeRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxResize(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxLayout:
		var req daemon.MuxLayoutRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxLayout(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxKillPane:
		var req daemon.MuxTargetRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxKillPane(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxKillWorkspace:
		var req daemon.MuxTargetRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxKillWorkspace(ctx, req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxHide:
		var req daemon.MuxTargetRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxHide(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxShow:
		var req daemon.MuxTargetRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxShow(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxToggle:
		var req daemon.MuxToggleRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxToggle(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxNewTab:
		var req daemon.MuxNewTabRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxNewTab(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxListTabs:
		var req daemon.MuxListTabsRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxListTabs(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxSwitchTab:
		var req daemon.MuxSwitchTabRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxSwitchTab(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxRenameTab:
		var req daemon.MuxRenameRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxRenameTab(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxKillTab:
		var req daemon.MuxKillTabRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxKillTab(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxRenameWorkspace:
		var req daemon.MuxRenameRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxRenameWorkspace(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxRenamePane:
		var req daemon.MuxRenameRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxRenamePane(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxRespawnPane:
		var req daemon.MuxTargetRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxRespawnPane(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxSwapPane:
		var req daemon.MuxSwapPaneRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxSwapPane(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxPermissions:
		var req daemon.MuxPermissionsRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxPermissions(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxApprove:
		var req daemon.MuxApproveRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxApprove(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxAgent:
		var req daemon.MuxAgentRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxAgent(ctx, req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxOpen:
		var req daemon.MuxOpenRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxOpen(ctx, req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxHook:
		var req daemon.MuxHookRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxHook(ctx, req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxInbox:
		var req daemon.MuxInboxRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxInbox(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxGroup:
		var req group.Request
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxGroup(ctx, req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxDumpLayout:
		var req daemon.MuxTargetRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxDumpLayout(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxApplyLayout:
		var req daemon.MuxApplyLayoutRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxApplyLayout(ctx, req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxSaveSession:
		var req daemon.MuxSessionSnapshotRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxSaveSession(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxRestoreSession:
		var req daemon.MuxSessionSnapshotRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxRestoreSession(ctx, req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxBalanceLayout:
		var req daemon.MuxTargetRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxBalanceLayout(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxBreakPane:
		var req daemon.MuxBreakPaneRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxBreakPane(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxJoinPane:
		var req daemon.MuxJoinPaneRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxJoinPane(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxSyncInput:
		var req daemon.MuxSyncInputRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxSyncInput(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxPopup:
		var req daemon.MuxPopupRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxPopup(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxScripts:
		var req daemon.MuxScriptsRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxScripts(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxRunScript:
		var req daemon.MuxRunScriptRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxRunScript(ctx, req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxPrompt:
		var req daemon.MuxPromptRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxPrompt(ctx, req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxPorts:
		var req daemon.MuxPortsRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxPorts(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxPS:
		var req daemon.MuxPSRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxPS(ctx, req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxBatch:
		var req daemon.MuxBatchRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxBatch(ctx, req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionGUISnapshot:
		return marshalControl(m.guiSnapshot())

	case daemon.ActionGUIAgentSnapshot:
		var req daemon.GUIAgentSnapshotRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.guiAgentSnapshot(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionGUIAgentSend:
		var req daemon.GUIAgentSendRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.guiAgentSend(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionGUILayoutSetRatio:
		var req daemon.GUILayoutSetRatioRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.guiLayoutSetRatio(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionGUILayoutDock:
		var req daemon.GUILayoutDockRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.guiLayoutDock(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionGUIPTYInput:
		var req daemon.GUIPTYInputRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.guiPTYInput(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionGUIPTYResize:
		var req daemon.GUIPTYResizeRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.guiPTYResize(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionGUIPTYTab:
		var req daemon.GUIPTYTabRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.guiPTYTab(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionGUIThemes:
		return marshalControl(m.guiThemes())

	case daemon.ActionGUISetTheme:
		var req daemon.GUISetThemeRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.guiSetTheme(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionGUISwitchWorkspace:
		var req daemon.GUISwitchWorkspaceRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.guiSwitchWorkspace(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionGUIDiffSnapshot:
		var req daemon.GUIDiffSnapshotRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.guiDiffSnapshot(ctx, req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionGUIDiffAction:
		var req daemon.GUIDiffActionRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.guiDiffAction(ctx, req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionGUIGit:
		var req daemon.GUIGitRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.guiGit(ctx, req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionGUIFilesTree:
		var req daemon.GUIFilesTreeRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.guiFilesTree(ctx, req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionGUIFilesRead:
		var req daemon.GUIFilesReadRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.guiFilesRead(ctx, req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionGUIFilesSearch:
		var req daemon.GUIFilesSearchRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.guiFilesSearch(ctx, req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionGUIGroupSetPane:
		var req daemon.GUIGroupSetPaneRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.guiGroupSetPane(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionGUISettingsSnapshot:
		var req daemon.GUISettingsSnapshotRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		return marshalControl(m.guiSettingsSnapshot(req.Scope))

	case daemon.ActionGUISettingsSave:
		var req daemon.GUISettingsSaveRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.guiSettingsSave(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionGUIProviderAction:
		var req daemon.GUIProviderActionRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.guiProviderAction(ctx, req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionGUIHookAction:
		var req daemon.GUIHookActionRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.guiHookAction(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionGUIAgentSessions:
		var req daemon.GUIAgentSessionsRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.guiAgentSessions(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionGUIAgentRewinds:
		var req daemon.GUIAgentRewindsRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.guiAgentRewinds(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionGUIAgentRewind:
		var req daemon.GUIAgentRewindRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.guiAgentRewind(ctx, req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionGUIMCPAction:
		var req daemon.GUIMCPActionRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.guiMCPAction(ctx, req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionGUISkillsAction:
		var req daemon.GUISkillsActionRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.guiSkillsAction(ctx, req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionGUINativeHooksAction:
		var req daemon.GUINativeHooksActionRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.guiNativeHooksAction(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionGUIWorkflowAction:
		var req daemon.GUIWorkflowActionRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.guiWorkflowAction(ctx, req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	default:
		return nil, &daemon.ControlError{
			Code:    daemon.CodeControlUnsupported,
			Message: fmt.Sprintf("unsupported control action %q", action),
		}
	}
}

func decodeOptionalJSON(raw json.RawMessage, dst any) error {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	return json.Unmarshal(raw, dst)
}

func marshalControl(v any) (json.RawMessage, error) {
	b, err := json.Marshal(v)
	return b, err
}

func invalidControl(msg string) error {
	return &daemon.ControlError{Code: daemon.CodeControlInvalid, Message: msg}
}

func notFoundControl(msg string) error {
	return &daemon.ControlError{Code: daemon.CodeControlNotFound, Message: msg}
}

func busyControl(msg string) error {
	return &daemon.ControlError{Code: daemon.CodeControlBusy, Message: msg}
}

// --- Batch RPC ---

func (m *WorkspaceManager) muxBatch(ctx context.Context, req daemon.MuxBatchRequest) (daemon.MuxBatchResponse, error) {
	if len(req.Items) == 0 {
		return daemon.MuxBatchResponse{OK: true, Results: []daemon.MuxBatchResult{}}, nil
	}
	resp := daemon.MuxBatchResponse{
		OK:      true,
		Results: make([]daemon.MuxBatchResult, 0, len(req.Items)),
	}
	for i, item := range req.Items {
		if ctx.Err() != nil {
			return resp, ctx.Err()
		}
		if item.Action == daemon.ActionMuxBatch {
			resp.OK = false
			resp.Results = append(resp.Results, daemon.MuxBatchResult{
				Index:  i,
				Action: item.Action,
				OK:     false,
				Code:   daemon.CodeControlInvalid,
				Error:  "nested mux.batch is not allowed",
			})
			if req.StopOnError {
				break
			}
			continue
		}
		raw, err := m.HandleControlRPC(ctx, item.Action, item.Payload)
		if err != nil {
			resp.OK = false
			code := ""
			var ce *daemon.ControlError
			if errors.As(err, &ce) {
				code = ce.Code
			}
			resp.Results = append(resp.Results, daemon.MuxBatchResult{
				Index:  i,
				Action: item.Action,
				OK:     false,
				Code:   code,
				Error:  err.Error(),
			})
			if req.StopOnError {
				break
			}
			continue
		}
		resp.Results = append(resp.Results, daemon.MuxBatchResult{
			Index:  i,
			Action: item.Action,
			OK:     true,
			Result: raw,
		})
	}
	return resp, nil
}
