package core

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"dodo/internal/config"
	"dodo/internal/daemon"
	"dodo/internal/terminal"
	"dodo/internal/toolpath"
)

const (
	guiPTYInitChunkBytes = 48 * 1024
	guiPTYDataChunkBytes = 32 * 1024
	guiPTYCoalesceWindow = 4 * time.Millisecond
)

type guiLaunchCache struct {
	mu            sync.Mutex
	root          string
	probing       bool
	ready         bool
	tools         []daemon.GUILaunchTool
	agentEmitLast map[int]time.Time
}

func (m *WorkspaceManager) emitThrottledAgentUpdated(wsID, tabID, paneID int, paneUID string) {
	if m == nil || paneID <= 0 {
		return
	}
	now := time.Now()
	m.guiLaunch.mu.Lock()
	if m.guiLaunch.agentEmitLast == nil {
		m.guiLaunch.agentEmitLast = make(map[int]time.Time)
	}
	if prev, ok := m.guiLaunch.agentEmitLast[paneID]; ok && now.Sub(prev) < 50*time.Millisecond {
		m.guiLaunch.mu.Unlock()
		return
	}
	m.guiLaunch.agentEmitLast[paneID] = now
	m.guiLaunch.mu.Unlock()

	m.publishEvent(daemon.MuxEvent{
		Type:        "agent.updated",
		WorkspaceID: wsID,
		TabID:       tabID,
		PaneID:      paneID,
		PaneUID:     paneUID,
	})
}

func (m *WorkspaceManager) guiLaunchTools(root string) []daemon.GUILaunchTool {
	if m == nil || root == "" {
		return nil
	}
	m.guiLaunch.mu.Lock()
	if m.guiLaunch.root == root && m.guiLaunch.ready {
		out := append([]daemon.GUILaunchTool(nil), m.guiLaunch.tools...)
		m.guiLaunch.mu.Unlock()
		return out
	}
	if m.guiLaunch.root == root && m.guiLaunch.probing {
		out := append([]daemon.GUILaunchTool(nil), m.guiLaunch.tools...)
		m.guiLaunch.mu.Unlock()
		return out
	}
	m.guiLaunch.root = root
	m.guiLaunch.probing = true
	m.guiLaunch.mu.Unlock()

	m.mu.RLock()
	extra := append([]string(nil), m.cfg.ExtraPaths...)
	var resolver *toolpath.Resolver
	if m.backend != nil {
		resolver = m.backend.ToolResolver()
	}
	m.mu.RUnlock()

	m.spawnBG(func(ctx context.Context) {
		var found []daemon.GUILaunchTool
		seen := map[string]bool{}
		if resolver != nil {
			for _, id := range []string{"claude", "codex", "gemini"} {
				if ctx.Err() != nil {
					break
				}
				if res, err := resolver.Resolve(toolpath.ResolveRequest{
					Primary:       toolpath.Candidate{Command: id},
					DisallowBatch: true,
				}); err == nil && res.Path != "" {
					seen[id] = true
					found = append(found, daemon.GUILaunchTool{
						ID:    id,
						Label: terminal.AgentDisplayName(id),
						Path:  res.Path,
					})
				}
			}
			hooked := config.LaunchableHarnesses(root, extra, resolver, nil)
			for _, h := range hooked {
				if seen[h.ID] {
					for i := range found {
						if found[i].ID == h.ID {
							found[i].Hooked = true
						}
					}
					continue
				}
				seen[h.ID] = true
				found = append(found, daemon.GUILaunchTool{
					ID:     h.ID,
					Label:  h.Name,
					Path:   h.BinaryPath,
					Hooked: true,
				})
			}
		}
		m.guiLaunch.mu.Lock()
		if m.guiLaunch.root == root {
			m.guiLaunch.tools = found
			m.guiLaunch.ready = true
			m.guiLaunch.probing = false
		}
		m.guiLaunch.mu.Unlock()
		m.publishEvent(daemon.MuxEvent{Type: "gui.launch_tools"})
	})
	return nil
}

// --- Snapshot ---

func (m *WorkspaceManager) guiSnapshot() daemon.GUISnapshotResponse {
	m.mu.RLock()
	resp := daemon.GUISnapshotResponse{
		DaemonID:           m.daemonID,
		Root:               m.root,
		EventSeq:           m.events.CurrentSeq(),
		ActiveWorkspaceID:  m.activeWSID,
		ActiveTheme:        strings.TrimSpace(m.cfg.Theme.GUI),
		TerminalScrollback: m.cfg.TerminalScrollback,
		Workspaces:         make([]daemon.GUIWorkspaceInfo, 0, len(m.workspaces)),
		Permissions:        make([]daemon.GUIPermissionEntry, 0),
		Groups:             make([]daemon.GUIGroupSummary, 0),
		Ports:              make([]daemon.MuxPortInfo, 0),
		LaunchTools:        make([]daemon.GUILaunchTool, 0),
	}
	if resp.ActiveTheme == "" || strings.EqualFold(resp.ActiveTheme, "auto") {
		resp.ActiveTheme = guiDefaultThemeName
	}
	activeRoot := m.root
	if aws := m.activeWorkspaceLocked(); aws != nil {
		activeRoot = aws.Root
		resp.ActiveWorkspaceID = aws.ID
		if aws.WorkspaceTab != nil {
			resp.ActiveTabID = aws.WorkspaceTab.ID
			resp.ActivePaneID = aws.WorkspaceTab.ActivePaneID
		}
	}

	if m.inbox != nil {
		resp.UnreadInbox = m.inbox.UnreadCount("human", 0)
	}

	for _, ws := range m.workspaces {
		wsInfo := daemon.GUIWorkspaceInfo{
			ID:         ws.ID,
			Ref:        ws.ScopeRef(),
			UID:        ws.UID,
			Title:      ws.DisplayTitle(),
			Root:       ws.Root,
			Branch:     ws.Branch,
			IsWorktree: ws.IsWorktree,
			Active:     ws.ID == resp.ActiveWorkspaceID,
			Tabs:       make([]daemon.GUIWorkspaceTabInfo, 0, len(ws.tabs)),
		}
		if ws.WorkspaceTab != nil {
			wsInfo.ActiveTabID = ws.WorkspaceTab.ID
		}
		if ws.Floating != nil && ws.Floating.Pane != nil {
			fp := ws.Floating
			fInfo := &daemon.GUIFloatingPaneInfo{
				Visible:   fp.Visible,
				Title:     fp.Title,
				PaneID:    fp.Pane.ID,
				PaneUID:   fp.Pane.UID,
				WidthPct:  fp.WidthPct,
				HeightPct: fp.HeightPct,
			}
			if tt := fp.Pane.ActiveTerminal(); tt != nil {
				tt.VTMu.Lock()
				fInfo.ActiveTermTabID = tt.ID
				fInfo.CWD = tt.Dir
				fInfo.Exited = tt.Exited
				fInfo.ExitCode = tt.ExitCode
				if tt.Session != nil {
					if cwd := tt.Session.CWDString(); cwd != "" {
						fInfo.CWD = cwd
					}
				}
				tt.VTMu.Unlock()
			}
			wsInfo.Floating = fInfo
		}
		if ws.Review != nil {
			st := ws.Review.GitStatus()
			wsInfo.Ahead = st.Ahead
			wsInfo.Behind = st.Behind
			wsInfo.DirtyFiles = len(st.Files)
			if wsInfo.Branch == "" && st.Branch != "" {
				wsInfo.Branch = st.Branch
			}
			wsInfo.ReviewFiles = ws.Review.Summary().PendingFiles
		}
		for idx, tab := range ws.tabs {
			tInfo := daemon.GUIWorkspaceTabInfo{
				ID:           tab.ID,
				Ref:          TabRef(ws.ID, tab.ID),
				Index:        idx + 1,
				Title:        tabTitleLocked(ws, tab),
				CustomTitle:  strings.TrimSpace(tab.Title) != "",
				Active:       tab == ws.WorkspaceTab,
				ActivePaneID: tab.ActivePaneID,
				ZoomedPaneID: tab.ZoomedPaneID,
				SyncInput:    tab.SyncInput,
				Layout:       layoutNodeToDTO(tab.Layout),
				HiddenIDs:    make([]int, 0, len(tab.Hidden)),
				Panes:        make([]daemon.GUIPaneInfo, 0),
			}
			hiddenSet := make(map[int]bool, len(tab.Hidden))
			for _, h := range tab.Hidden {
				hiddenSet[h.PaneID] = true
				tInfo.HiddenIDs = append(tInfo.HiddenIDs, h.PaneID)
			}
			for _, pid := range tab.allPaneIDs() {
				p := ws.Panes[pid]
				if p == nil {
					continue
				}
				hidden := hiddenSet[pid]
				ps, rc, pc, hasErr := paneStatusLocked(p, pid == tab.ActivePaneID, hidden)
				pInfo := daemon.GUIPaneInfo{
					ID:          p.ID,
					Ref:         p.ScopeRef(ws.ID),
					UID:         p.UID,
					WorkspaceID: ws.ID,
					TabID:       tab.ID,
					Kind:        string(p.Kind),
					Title:       ps.Title,
					CustomTitle: ps.CustomTitle,
					GroupID:     p.GroupID,
					Active:      pid == tab.ActivePaneID,
					Hidden:      hidden,
					Zoomed:      tab.ZoomedPaneID == pid,
					Branch:      wsInfo.Branch,
					State:       ps.State,
					Activity:    ps.Activity,
					Running:     ps.Running,
					AgentID:     ps.AgentID,
					AgentName:   ps.AgentName,
					Tool:        ps.Tool,
				}
				if pInfo.State == "" && pInfo.Activity != "" {
					pInfo.State = pInfo.Activity
				}
				if pInfo.State == "" {
					pInfo.State = "idle"
				}
				if p.Kind == PaneAgent && p.Agent != nil {
					snap := p.Agent.summary()
					pInfo.Model = snap.Model
					pInfo.ProviderID = snap.ProviderID
					pInfo.Mode = snap.Mode
					pInfo.PendingPermissions = len(snap.Permissions)
					for _, perm := range snap.Permissions {
						opts := make([]daemon.GUIPermissionOption, 0, len(perm.Options))
						for _, o := range perm.Options {
							opts = append(opts, daemon.GUIPermissionOption{
								ID:    o.OptionID,
								Label: o.Name,
								Kind:  string(o.Kind),
							})
						}
						resp.Permissions = append(resp.Permissions, daemon.GUIPermissionEntry{
							ID:          perm.ID,
							WorkspaceID: ws.ID,
							TabID:       tab.ID,
							PaneID:      p.ID,
							PaneRef:     pInfo.Ref,
							PaneUID:     p.UID,
							Source:      "native",
							Kind:        "permission",
							AgentName:   perm.AgentName,
							ToolName:    perm.ToolName,
							Title:       perm.Title,
							Detail:      perm.Detail,
							FullDetail:  perm.FullDetail,
							Risk:        perm.Risk,
							CanAlways:   perm.CanAlways(),
							Options:     opts,
							CreatedAtMs: perm.CreatedAt.UnixMilli(),
						})
					}
				}
				if p.Kind == PaneTerminal {
					pInfo.TerminalTabs = make([]daemon.GUITerminalTabInfo, 0, len(p.Terms))
					activeTerm := p.ActiveTerminal()
					for _, tt := range p.Terms {
						if tt == nil {
							continue
						}
						tt.VTMu.Lock()
						title := tt.Title
						custom := tt.CustomTitle
						dir := tt.Dir
						exited := tt.Exited
						code := tt.ExitCode
						if tt.Session != nil {
							if cwd := tt.Session.CWDString(); cwd != "" {
								dir = cwd
							}
							if title == "" {
								if t := tt.Session.TitleString(); t != "" {
									title = t
								}
							}
						}
						tt.VTMu.Unlock()
						if title == "" {
							title = "shell"
						}
						if tt == activeTerm {
							pInfo.ActiveTermTabID = tt.ID
							pInfo.CWD = dir
						}
						pInfo.TerminalTabs = append(pInfo.TerminalTabs, daemon.GUITerminalTabInfo{
							ID:          tt.ID,
							Title:       title,
							CustomTitle: custom,
							Dir:         dir,
							Active:      tt == activeTerm,
							Exited:      exited,
							ExitCode:    code,
							UnreadAlert: tt.UnreadAlert.Load(),
						})
					}
					if ext := p.ExternalAgentStatus(); ext != nil {
						pInfo.ExternalAgent = ext.Agent
						pInfo.ExternalAgentState = ext.State
						pInfo.ExternalAgentMsg = ext.Message
					}
					if blocked, src, bkind, summary, agName, permID := paneBlockStatus(p); blocked {
						pInfo.Blocked = true
						pInfo.BlockSource = src
						pInfo.BlockKind = bkind
						pInfo.BlockSummary = summary
						if src != "native" {
							pInfo.State = "blocked"
							resp.Permissions = append(resp.Permissions, daemon.GUIPermissionEntry{
								ID:          permID,
								WorkspaceID: ws.ID,
								TabID:       tab.ID,
								PaneID:      p.ID,
								PaneRef:     pInfo.Ref,
								PaneUID:     p.UID,
								Source:      src,
								Kind:        bkind,
								AgentName:   agName,
								Title:       summary,
								Detail:      summary,
								Risk:        "medium",
							})
						}
					}
				}
				tInfo.Panes = append(tInfo.Panes, pInfo)
				tInfo.RunningCount += rc
				tInfo.PermCount += pc
				if hasErr {
					tInfo.HasError = true
				}
			}
			wsInfo.Tabs = append(wsInfo.Tabs, tInfo)
			wsInfo.RunningCount += tInfo.RunningCount
			wsInfo.PermCount += tInfo.PermCount
			if tInfo.HasError {
				wsInfo.HasError = true
			}
		}
		resp.Workspaces = append(resp.Workspaces, wsInfo)
	}
	m.mu.RUnlock()

	// Non-blocking group summary (only when group engine is already initialized).
	if groups, loaded, err := m.ListLoadedGroups(true); loaded && err == nil {
		for _, g := range groups {
			resp.Groups = append(resp.Groups, daemon.GUIGroupSummary{
				ID:          g.ID,
				Name:        g.Name,
				Topic:       g.Topic,
				Mode:        g.Policy.DispatchMode,
				MemberCount: g.MemberCount,
				Archived:    g.Archived,
			})
		}
	}

	// Best-effort listening port scan (fast local lookup).
	if portsResp, err := m.ListListeningPorts(""); err == nil && len(portsResp.Ports) > 0 {
		resp.Ports = portsResp.Ports
	}

	if tools := m.guiLaunchTools(activeRoot); len(tools) > 0 {
		resp.LaunchTools = tools
	}
	return resp
}

func layoutNodeToDTO(n *LayoutNode) *daemon.GUILayoutNode {
	if n == nil {
		return nil
	}
	if n.IsLeaf() {
		return &daemon.GUILayoutNode{PaneID: n.PaneID}
	}
	axis := "horizontal"
	if n.Axis == SplitVertical {
		axis = "vertical"
	}
	return &daemon.GUILayoutNode{
		Axis:  axis,
		Ratio: clampRatio(n.Ratio),
		Left:  layoutNodeToDTO(n.Left),
		Right: layoutNodeToDTO(n.Right),
	}
}

// --- Agent Snapshot & Send ---

func (m *WorkspaceManager) guiAgentSnapshot(req daemon.GUIAgentSnapshotRequest) (daemon.GUIAgentSnapshotResponse, error) {
	target := strings.TrimSpace(req.Target)
	if target == "" {
		target = "agent"
	}
	m.mu.RLock()
	ws, p, err := m.resolveTargetLocked(target)
	if err != nil {
		m.mu.RUnlock()
		return daemon.GUIAgentSnapshotResponse{}, err
	}
	if p.Kind != PaneAgent || p.Agent == nil {
		m.mu.RUnlock()
		return daemon.GUIAgentSnapshotResponse{}, invalidControl(fmt.Sprintf("pane p%d is not an agent pane", p.ID))
	}
	ag := p.Agent
	wsID, paneID, paneUID, paneRef := ws.ID, p.ID, p.UID, p.ScopeRef(ws.ID)
	tabID := 0
	if p.tab != nil {
		tabID = p.tab.ID
	}
	cfg := m.cfg
	m.mu.RUnlock()

	snap := ag.Snapshot()
	items := make([]daemon.GUITranscriptItem, 0, len(snap.Items))
	for _, it := range snap.Items {
		items = append(items, daemon.GUITranscriptItem{
			ID:          it.ID,
			StepID:      it.StepID,
			Kind:        itemKindString(it.Kind),
			Text:        it.Text,
			Title:       it.Title,
			ToolName:    it.ToolName,
			ToolStatus:  it.ToolStatus,
			Summary:     it.Summary,
			Args:        it.Args,
			IsDiff:      it.IsDiff,
			Detail:      it.Detail,
			DurationMs:  it.DurationMs,
			Collapsed:   it.Collapsed,
			Finished:    it.Finished,
			CreatedAtMs: it.CreatedAt.UnixMilli(),
		})
	}
	plan := make([]daemon.GUIPlanEntry, 0, len(snap.Plan))
	for _, pe := range snap.Plan {
		plan = append(plan, daemon.GUIPlanEntry{
			Content:  pe.Content,
			Priority: pe.Priority,
			Status:   pe.Status,
		})
	}
	perms := make([]daemon.GUIPermissionEntry, 0, len(snap.Permissions))
	for _, perm := range snap.Permissions {
		opts := make([]daemon.GUIPermissionOption, 0, len(perm.Options))
		for _, o := range perm.Options {
			opts = append(opts, daemon.GUIPermissionOption{
				ID:    o.OptionID,
				Label: o.Name,
				Kind:  string(o.Kind),
			})
		}
		perms = append(perms, daemon.GUIPermissionEntry{
			ID:          perm.ID,
			WorkspaceID: wsID,
			TabID:       tabID,
			PaneID:      paneID,
			PaneRef:     paneRef,
			PaneUID:     paneUID,
			Source:      "native",
			Kind:        "permission",
			AgentName:   perm.AgentName,
			ToolName:    perm.ToolName,
			Title:       perm.Title,
			Detail:      perm.Detail,
			FullDetail:  perm.FullDetail,
			Risk:        perm.Risk,
			CanAlways:   perm.CanAlways(),
			Options:     opts,
			CreatedAtMs: perm.CreatedAt.UnixMilli(),
		})
	}
	models := listConfiguredGUIModels(cfg)
	availAgents := listConfiguredGUIAgents(cfg)
	rawSlash := ag.AvailableSlashCommands()
	slashCmds := make([]daemon.GUISlashCommandDTO, 0, len(rawSlash))
	for _, sc := range rawSlash {
		slashCmds = append(slashCmds, daemon.GUISlashCommandDTO{
			Name:        sc.Name,
			Description: sc.Description,
		})
	}
	rewindCount := len(ag.ListRewindPoints())
	queued := make([]string, len(snap.Queued))
	copy(queued, snap.Queued)
	var startedMs int64
	if !snap.TurnStartedAt.IsZero() {
		startedMs = snap.TurnStartedAt.UnixMilli()
	}
	return daemon.GUIAgentSnapshotResponse{
		WorkspaceID:           wsID,
		TabID:                 tabID,
		PaneID:                paneID,
		PaneUID:               paneUID,
		PaneRef:               paneRef,
		Revision:              ag.Revision(),
		AgentID:               snap.AgentID,
		AgentName:             snap.AgentName,
		SessionID:             snap.SessionID,
		IsNative:              snap.IsNative,
		ProviderID:            snap.ProviderID,
		Model:                 snap.Model,
		Mode:                  snap.Mode,
		ReasoningEffort:       snap.ReasoningEffort,
		ThinkingDisplay:       snap.ThinkingDisplay,
		State:                 snap.State,
		TurnActive:            snap.TurnActive,
		TurnStartedAtMs:       startedMs,
		Items:                 items,
		Plan:                  plan,
		Permissions:           perms,
		Queued:                queued,
		Draft:                 snap.Draft,
		InputTokens:           snap.InputTokens,
		OutputTokens:          snap.OutputTokens,
		LastPrompt:            snap.LastPrompt,
		ContextWindow:         snap.ContextWindow,
		FallbackWindow:        snap.FallbackWindow,
		PromptEstimated:       snap.PromptEstimated,
		LastCacheRead:         snap.LastCacheRead,
		CacheReadTokens:       snap.CacheReadTokens,
		CacheWriteTokens:      snap.CacheWriteTokens,
		CostUSD:               snap.CostUSD,
		HasPricing:            snap.HasPricing,
		OutputTokensPerSecond: snap.OutputTokensPerSecond,
		SpeedEstimated:        snap.SpeedEstimated,
		Verification:          snap.Verification,
		LastError:             snap.LastError,
		AvailableModels:       models,
		AvailableAgents:       availAgents,
		SlashCommands:         slashCmds,
		RewindCount:           rewindCount,
	}, nil
}

func listConfiguredGUIAgents(cfg config.Config) []daemon.GUIAvailableAgent {
	out := make([]daemon.GUIAvailableAgent, 0, 1+len(cfg.Agents))
	out = append(out, daemon.GUIAvailableAgent{
		ID:       config.NativeAgentID,
		Label:    "Sheep (Native)",
		IsNative: true,
	})
	ids := make([]string, 0, len(cfg.Agents))
	for id := range cfg.Agents {
		if config.IsReservedAgentKey(id) {
			continue
		}
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		ag := cfg.Agents[id]
		label := strings.TrimSpace(ag.Name)
		if label == "" {
			label = id
		}
		out = append(out, daemon.GUIAvailableAgent{
			ID:      id,
			Label:   label,
			Command: ag.Command,
		})
	}
	return out
}

func itemKindString(k ItemKind) string {
	switch k {
	case ItemUser:
		return "user"
	case ItemAssistant:
		return "assistant"
	case ItemThinking:
		return "thinking"
	case ItemToolCall:
		return "tool"
	case ItemSystem:
		return "system"
	case ItemError:
		return "error"
	default:
		return "system"
	}
}

func listConfiguredGUIModels(cfg config.Config) []daemon.GUIAvailableModel {
	out := make([]daemon.GUIAvailableModel, 0)
	provIDs := make([]string, 0, len(cfg.NativeAgent.Providers))
	for id, pc := range cfg.NativeAgent.Providers {
		if !pc.Disabled {
			provIDs = append(provIDs, id)
		}
	}
	sort.Strings(provIDs)
	for _, id := range provIDs {
		pc := cfg.NativeAgent.Providers[id]
		labelPrefix := pc.EffectiveName(id)
		for _, mc := range pc.Models {
			mID := strings.TrimSpace(mc.ID)
			if mID == "" {
				continue
			}
			out = append(out, daemon.GUIAvailableModel{
				ProviderID: id,
				Model:      mID,
				Label:      labelPrefix + " / " + mID,
			})
		}
	}
	return out
}

func (m *WorkspaceManager) guiAgentSend(req daemon.GUIAgentSendRequest) (daemon.MuxOKResponse, error) {
	target := strings.TrimSpace(req.Target)
	if target == "" {
		target = "agent"
	}
	m.mu.RLock()
	ws, p, err := m.resolveTargetLocked(target)
	if err != nil {
		m.mu.RUnlock()
		return daemon.MuxOKResponse{}, err
	}
	if p.Kind != PaneAgent || p.Agent == nil {
		m.mu.RUnlock()
		return daemon.MuxOKResponse{}, invalidControl(fmt.Sprintf("pane p%d is not an agent pane", p.ID))
	}
	ag := p.Agent
	wsID, paneID, paneUID, paneRef := ws.ID, p.ID, p.UID, p.ScopeRef(ws.ID)
	tabID := 0
	if p.tab != nil {
		tabID = p.tab.ID
	}
	m.mu.RUnlock()

	if strings.TrimSpace(req.Effort) != "" {
		if err := ag.SetReasoningEffort(strings.TrimSpace(req.Effort)); err != nil {
			return daemon.MuxOKResponse{}, invalidControl(err.Error())
		}
	}
	if strings.TrimSpace(req.Prompt) == "" && len(req.Images) == 0 {
		return daemon.MuxOKResponse{OK: true, WorkspaceID: wsID, TabID: tabID, PaneID: paneID, PaneUID: paneUID, PaneRef: paneRef}, nil
	}
	if req.Queue {
		if err := ag.Queue(req.Prompt, req.FocusPaths, req.FollowUp); err != nil {
			return daemon.MuxOKResponse{}, invalidControl(err.Error())
		}
	} else {
		var imgs []ImageAttachment
		for _, im := range req.Images {
			imgs = append(imgs, ImageAttachment{
				Path:     im.Path,
				Label:    im.Label,
				MimeType: im.MimeType,
				Data:     im.Data,
			})
		}
		if err := ag.SendWithAttachments(req.Prompt, req.FocusPaths, imgs); err != nil {
			return daemon.MuxOKResponse{}, invalidControl(err.Error())
		}
	}
	return daemon.MuxOKResponse{
		OK:          true,
		WorkspaceID: wsID,
		TabID:       tabID,
		PaneID:      paneID,
		PaneUID:     paneUID,
		PaneRef:     paneRef,
	}, nil
}

// --- Layout Mutations ---

func (m *WorkspaceManager) guiLayoutSetRatio(req daemon.GUILayoutSetRatioRequest) (daemon.MuxOKResponse, error) {
	m.mu.Lock()
	ws, tab := m.findWorkspaceAndTabLocked(req.WorkspaceID, req.TabID)
	if ws == nil || tab == nil || tab.Layout == nil {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, notFoundControl("workspace tab layout not found")
	}
	cur := tab.Layout
	for _, step := range req.Path {
		if cur == nil || cur.IsLeaf() {
			m.mu.Unlock()
			return daemon.MuxOKResponse{}, invalidControl("invalid layout path")
		}
		switch step {
		case "L", "left":
			cur = cur.Left
		case "R", "right":
			cur = cur.Right
		default:
			m.mu.Unlock()
			return daemon.MuxOKResponse{}, invalidControl("invalid layout path step: " + step)
		}
	}
	if cur == nil || cur.IsLeaf() {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, invalidControl("target layout node is not a split")
	}
	cur.Ratio = clampRatio(req.Ratio)
	wsID, tabID := ws.ID, tab.ID
	m.mu.Unlock()

	m.publishEvent(daemon.MuxEvent{Type: "layout.changed", WorkspaceID: wsID, TabID: tabID})
	m.emitChange()
	return daemon.MuxOKResponse{OK: true, WorkspaceID: wsID, TabID: tabID}, nil
}

func (m *WorkspaceManager) guiLayoutDock(req daemon.GUILayoutDockRequest) (daemon.MuxOKResponse, error) {
	pos := strings.ToLower(strings.TrimSpace(req.Position))
	switch pos {
	case "left", "right", "top", "bottom", "swap":
	default:
		return daemon.MuxOKResponse{}, invalidControl("invalid dock position: " + req.Position)
	}
	m.mu.Lock()
	ws, tab := m.findWorkspaceAndTabLocked(req.WorkspaceID, req.TabID)
	if ws == nil || tab == nil || tab.Layout == nil {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, notFoundControl("workspace tab layout not found")
	}
	srcID := req.SourcePaneID
	if srcID <= 0 && req.SourcePaneUID != "" {
		for id, p := range ws.Panes {
			if p != nil && p.UID == req.SourcePaneUID {
				srcID = id
				break
			}
		}
	}
	dstID := req.TargetPaneID
	if dstID <= 0 && req.TargetPaneUID != "" {
		for id, p := range ws.Panes {
			if p != nil && p.UID == req.TargetPaneUID {
				dstID = id
				break
			}
		}
	}
	if srcID <= 0 || dstID <= 0 || srcID == dstID {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, invalidControl("source and target panes must be distinct valid panes")
	}
	srcLeaf := tab.Layout.FindLeaf(srcID)
	dstLeaf := tab.Layout.FindLeaf(dstID)
	if srcLeaf == nil || dstLeaf == nil {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, notFoundControl("source or target pane not visible in tab layout")
	}
	if pos == "swap" {
		srcLeaf.PaneID, dstLeaf.PaneID = dstID, srcID
	} else {
		newRoot, ok := RemoveLeaf(tab.Layout, srcID)
		if !ok || newRoot == nil {
			m.mu.Unlock()
			return daemon.MuxOKResponse{}, invalidControl("could not detach source pane from layout")
		}
		axis := SplitHorizontal
		before := false
		switch pos {
		case "left":
			axis, before = SplitHorizontal, true
		case "right":
			axis, before = SplitHorizontal, false
		case "top":
			axis, before = SplitVertical, true
		case "bottom":
			axis, before = SplitVertical, false
		}
		if !newRoot.SplitLeafAt(dstID, axis, srcID, 0.5, before) {
			m.mu.Unlock()
			return daemon.MuxOKResponse{}, invalidControl("could not dock pane into target")
		}
		tab.Layout = newRoot
	}
	wsID, tabID := ws.ID, tab.ID
	m.mu.Unlock()

	m.publishEvent(daemon.MuxEvent{Type: "layout.changed", WorkspaceID: wsID, TabID: tabID})
	m.emitChange()
	return daemon.MuxOKResponse{OK: true, WorkspaceID: wsID, TabID: tabID}, nil
}

func (m *WorkspaceManager) guiTabMove(req daemon.GUITabMoveRequest) (daemon.MuxOKResponse, error) {
	wsID := req.WorkspaceID
	if wsID <= 0 {
		m.mu.RLock()
		if ws := m.activeWorkspaceLocked(); ws != nil {
			wsID = ws.ID
		}
		m.mu.RUnlock()
	}
	if wsID <= 0 || req.TabID <= 0 {
		return daemon.MuxOKResponse{}, invalidControl("workspaceId and tabId are required")
	}
	if !m.MoveWorkspaceTab(wsID, req.TabID, req.NewIndex) {
		return daemon.MuxOKResponse{OK: true, WorkspaceID: wsID, TabID: req.TabID}, nil
	}
	m.publishEvent(daemon.MuxEvent{Type: "tab.moved", WorkspaceID: wsID, TabID: req.TabID})
	return daemon.MuxOKResponse{OK: true, WorkspaceID: wsID, TabID: req.TabID}, nil
}

func (m *WorkspaceManager) guiLayoutMovePaneToTab(req daemon.GUILayoutMovePaneToTabRequest) (daemon.MuxOKResponse, error) {
	if req.TargetTabID <= 0 {
		return daemon.MuxOKResponse{}, invalidControl("targetTabId is required")
	}
	m.mu.RLock()
	var ws *Workspace
	if req.WorkspaceID > 0 {
		for _, cand := range m.workspaces {
			if cand != nil && cand.ID == req.WorkspaceID {
				ws = cand
				break
			}
		}
	} else {
		ws = m.activeWorkspaceLocked()
	}
	if ws == nil {
		m.mu.RUnlock()
		return daemon.MuxOKResponse{}, notFoundControl("workspace not found")
	}
	srcID := req.SourcePaneID
	if srcID <= 0 && req.SourcePaneUID != "" {
		for id, p := range ws.Panes {
			if p != nil && p.UID == req.SourcePaneUID {
				srcID = id
				break
			}
		}
	}
	srcPane := ws.Panes[srcID]
	var dstTab *WorkspaceTab
	for _, t := range ws.tabs {
		if t != nil && t.ID == req.TargetTabID {
			dstTab = t
			break
		}
	}
	if srcPane == nil || dstTab == nil {
		m.mu.RUnlock()
		return daemon.MuxOKResponse{}, notFoundControl("source pane or target tab not found")
	}
	if srcPane.tab == dstTab {
		m.mu.RUnlock()
		return daemon.MuxOKResponse{OK: true, WorkspaceID: ws.ID, TabID: dstTab.ID, PaneID: srcID}, nil
	}
	dstPaneID := dstTab.ActivePaneID
	if dstPaneID <= 0 || dstTab.Layout == nil || dstTab.Layout.FindLeaf(dstPaneID) == nil {
		if dstTab.Layout != nil {
			if leaves := dstTab.Layout.LeafIDs(); len(leaves) > 0 {
				dstPaneID = leaves[0]
			}
		}
	}
	wsID := ws.ID
	m.mu.RUnlock()

	if dstPaneID <= 0 {
		return daemon.MuxOKResponse{}, notFoundControl("target tab has no visible destination pane")
	}
	if err := m.JoinPane(srcID, dstPaneID, SplitHorizontal, 0.5, false); err != nil {
		return daemon.MuxOKResponse{}, invalidControl(err.Error())
	}
	m.publishEvent(daemon.MuxEvent{Type: "layout.changed", WorkspaceID: wsID, TabID: req.TargetTabID, PaneID: srcID})
	return daemon.MuxOKResponse{OK: true, WorkspaceID: wsID, TabID: req.TargetTabID, PaneID: srcID}, nil
}

func (m *WorkspaceManager) findWorkspaceAndTabLocked(wsID, tabID int) (*Workspace, *WorkspaceTab) {
	var ws *Workspace
	if wsID > 0 {
		for _, cand := range m.workspaces {
			if cand.ID == wsID {
				ws = cand
				break
			}
		}
	} else {
		ws = m.activeWorkspaceLocked()
	}
	if ws == nil {
		return nil, nil
	}
	if tabID > 0 {
		for _, t := range ws.tabs {
			if t.ID == tabID {
				return ws, t
			}
		}
		return ws, nil
	}
	return ws, ws.WorkspaceTab
}

func (m *WorkspaceManager) guiSwitchWorkspace(req daemon.GUISwitchWorkspaceRequest) (daemon.MuxOKResponse, error) {
	m.mu.Lock()
	if strings.TrimSpace(req.Target) != "" {
		ws, p, err := m.resolveTargetLocked(req.Target)
		if err != nil {
			m.mu.Unlock()
			return daemon.MuxOKResponse{}, err
		}
		m.activeWSID = ws.ID
		if p != nil {
			m.focusPaneLocked(ws, p)
		}
		wsID, tabID, paneID := ws.ID, 0, ws.ActivePaneID
		if ws.WorkspaceTab != nil {
			tabID = ws.WorkspaceTab.ID
		}
		m.mu.Unlock()
		m.publishEvent(daemon.MuxEvent{Type: "workspace.switched", WorkspaceID: wsID, TabID: tabID, PaneID: paneID})
		m.emitChange()
		return daemon.MuxOKResponse{OK: true, WorkspaceID: wsID, TabID: tabID, PaneID: paneID}, nil
	}
	ws, tab := m.findWorkspaceAndTabLocked(req.WorkspaceID, req.TabID)
	if ws == nil {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, notFoundControl("workspace not found")
	}
	m.activeWSID = ws.ID
	if tab != nil {
		ws.WorkspaceTab = tab
	}
	if req.PaneID > 0 {
		if p := ws.Panes[req.PaneID]; p != nil {
			m.focusPaneLocked(ws, p)
		}
	}
	wsID, tabID, paneID := ws.ID, 0, ws.ActivePaneID
	if ws.WorkspaceTab != nil {
		tabID = ws.WorkspaceTab.ID
	}
	m.mu.Unlock()
	m.publishEvent(daemon.MuxEvent{Type: "workspace.switched", WorkspaceID: wsID, TabID: tabID, PaneID: paneID})
	m.emitChange()
	return daemon.MuxOKResponse{OK: true, WorkspaceID: wsID, TabID: tabID, PaneID: paneID}, nil
}

// --- PTY Control & Raw Streaming ---

func (m *WorkspaceManager) resolveTerminalTabLocked(target string, termTabID int) (*Workspace, *Pane, *TerminalTab, error) {
	ws, p, err := m.resolveTargetLocked(target)
	if err != nil {
		// Allow attaching directly to a workspace's persistent floating popup pane by UID.
		trimmed := strings.TrimSpace(target)
		if trimmed != "" {
			for _, cand := range m.workspaces {
				if cand.Floating != nil && cand.Floating.Pane != nil && strings.EqualFold(cand.Floating.Pane.UID, trimmed) {
					ws = cand
					p = cand.Floating.Pane
					err = nil
					break
				}
			}
		}
		if err != nil {
			return nil, nil, nil, err
		}
	}
	if p == nil || p.Kind != PaneTerminal {
		return nil, nil, nil, invalidControl("target pane is not a terminal pane")
	}
	if termTabID > 0 {
		for _, tt := range p.Terms {
			if tt != nil && tt.ID == termTabID {
				return ws, p, tt, nil
			}
		}
		return nil, nil, nil, notFoundControl(fmt.Sprintf("terminal tab %d not found", termTabID))
	}
	tt := p.ActiveTerminal()
	if tt == nil {
		return nil, nil, nil, notFoundControl("terminal pane has no active tab")
	}
	return ws, p, tt, nil
}

func (m *WorkspaceManager) guiPTYInput(req daemon.GUIPTYInputRequest) (daemon.MuxOKResponse, error) {
	data, err := base64.StdEncoding.DecodeString(req.DataBase64)
	if err != nil {
		return daemon.MuxOKResponse{}, invalidControl("invalid base64 data")
	}
	if len(data) == 0 {
		return daemon.MuxOKResponse{OK: true}, nil
	}
	m.mu.RLock()
	ws, p, tt, err := m.resolveTerminalTabLocked(req.Target, req.TermTabID)
	if err != nil {
		m.mu.RUnlock()
		return daemon.MuxOKResponse{}, err
	}
	paneUID := p.UID
	targets := []*TerminalTab{tt}
	// Broadcast only when tab SyncInput is active, tab is NOT zoomed, and target is not a floating popup.
	if p.tab != nil && p.tab.SyncInput && p.tab.ZoomedPaneID == 0 && p.tab.Layout != nil {
		seen := map[*TerminalTab]bool{tt: true}
		for _, id := range p.tab.Layout.LeafIDs() {
			sp := ws.Panes[id]
			if sp == nil || sp.Kind != PaneTerminal {
				continue
			}
			stt := sp.ActiveTerminal()
			if stt != nil && !seen[stt] {
				seen[stt] = true
				targets = append(targets, stt)
			}
		}
	}
	m.mu.RUnlock()

	wroteAny := false
	var firstErr error
	for _, targetTT := range targets {
		targetTT.VTMu.Lock()
		sess := targetTT.Session
		exited := targetTT.Exited
		targetTT.VTMu.Unlock()
		if exited || sess == nil {
			continue
		}
		if werr := sess.WriteRawInput(data); werr != nil {
			if firstErr == nil {
				firstErr = werr
			}
			continue
		}
		wroteAny = true
	}
	if !wroteAny {
		if firstErr != nil {
			return daemon.MuxOKResponse{}, invalidControl(firstErr.Error())
		}
		return daemon.MuxOKResponse{OK: false, PaneUID: paneUID, Message: "terminal exited"}, nil
	}
	return daemon.MuxOKResponse{OK: true, PaneUID: paneUID}, nil
}

func (m *WorkspaceManager) guiPTYResize(req daemon.GUIPTYResizeRequest) (daemon.MuxOKResponse, error) {
	if req.Cols <= 0 || req.Rows <= 0 || req.Cols > 1000 || req.Rows > 500 {
		return daemon.MuxOKResponse{}, invalidControl("invalid terminal dimensions")
	}
	m.mu.RLock()
	_, p, tt, err := m.resolveTerminalTabLocked(req.Target, req.TermTabID)
	if err != nil {
		m.mu.RUnlock()
		return daemon.MuxOKResponse{}, err
	}
	paneUID := p.UID
	m.mu.RUnlock()

	tt.VTMu.Lock()
	sess := tt.Session
	if sess != nil {
		err = sess.Resize(req.Cols, req.Rows)
	}
	tt.VTMu.Unlock()
	if err != nil {
		return daemon.MuxOKResponse{}, invalidControl(err.Error())
	}
	return daemon.MuxOKResponse{OK: true, PaneUID: paneUID}, nil
}

func (m *WorkspaceManager) guiPTYTab(req daemon.GUIPTYTabRequest) (daemon.GUIPTYTabResponse, error) {
	op := strings.ToLower(strings.TrimSpace(req.Op))
	m.mu.Lock()
	ws, p, err := m.resolveTargetLocked(req.Target)
	if err != nil {
		m.mu.Unlock()
		return daemon.GUIPTYTabResponse{}, err
	}
	if p == nil || p.Kind != PaneTerminal {
		m.mu.Unlock()
		return daemon.GUIPTYTabResponse{}, invalidControl("target pane is not a terminal pane")
	}
	var outID int
	switch op {
	case "new":
		tt := m.spawnTerminalTabWithOptsLocked(ws, p, terminalSpawnOpts{
			Title: strings.TrimSpace(req.Title),
			Cmd:   strings.TrimSpace(req.Cmd),
			Dir:   strings.TrimSpace(req.Dir),
		})
		if tt != nil {
			outID = tt.ID
		}
	case "switch":
		found := false
		for i, tt := range p.Terms {
			if tt != nil && tt.ID == req.TermTabID {
				p.ActiveTab = i
				outID = tt.ID
				found = true
				break
			}
		}
		if !found {
			m.mu.Unlock()
			return daemon.GUIPTYTabResponse{}, notFoundControl("terminal tab not found")
		}
	case "rename":
		found := false
		for _, tt := range p.Terms {
			if tt != nil && tt.ID == req.TermTabID {
				tt.SetTitleState(strings.TrimSpace(req.Title), strings.TrimSpace(req.Title) != "")
				outID = tt.ID
				found = true
				break
			}
		}
		if !found {
			m.mu.Unlock()
			return daemon.GUIPTYTabResponse{}, notFoundControl("terminal tab not found")
		}
	case "close":
		var targetTT *TerminalTab
		for _, tt := range p.Terms {
			if tt != nil && tt.ID == req.TermTabID {
				targetTT = tt
				break
			}
		}
		if targetTT == nil {
			m.mu.Unlock()
			return daemon.GUIPTYTabResponse{}, notFoundControl("terminal tab not found")
		}
		if err := m.closeTerminalTabLocked(ws, p, targetTT); err != nil {
			m.mu.Unlock()
			return daemon.GUIPTYTabResponse{}, invalidControl(err.Error())
		}
	case "move":
		if len(p.Terms) < 2 {
			outID = req.TermTabID
			break
		}
		oldIdx := -1
		for i, tt := range p.Terms {
			if tt != nil && tt.ID == req.TermTabID {
				oldIdx = i
				break
			}
		}
		if oldIdx < 0 {
			m.mu.Unlock()
			return daemon.GUIPTYTabResponse{}, notFoundControl("terminal tab not found")
		}
		newIdx := req.NewIndex
		if newIdx < 0 {
			newIdx = 0
		}
		if newIdx >= len(p.Terms) {
			newIdx = len(p.Terms) - 1
		}
		if newIdx != oldIdx {
			var activeTT *TerminalTab
			if p.ActiveTab >= 0 && p.ActiveTab < len(p.Terms) {
				activeTT = p.Terms[p.ActiveTab]
			}
			moved := p.Terms[oldIdx]
			p.Terms = append(p.Terms[:oldIdx], p.Terms[oldIdx+1:]...)
			p.Terms = append(p.Terms[:newIdx], append([]*TerminalTab{moved}, p.Terms[newIdx:]...)...)
			if activeTT != nil {
				for i, tt := range p.Terms {
					if tt == activeTT {
						p.ActiveTab = i
						break
					}
				}
			}
		}
		outID = req.TermTabID
	default:
		m.mu.Unlock()
		return daemon.GUIPTYTabResponse{}, invalidControl("unknown pty_tab op " + req.Op)
	}
	active := p.ActiveTerminal()
	tabs := make([]daemon.GUITerminalTabInfo, 0, len(p.Terms))
	for _, tt := range p.Terms {
		if tt == nil {
			continue
		}
		title, custom := tt.TitleSnapshot()
		if title == "" {
			title = "shell"
		}
		exited, code, _ := tt.ExitStatus()
		tabs = append(tabs, daemon.GUITerminalTabInfo{
			ID:          tt.ID,
			Title:       title,
			CustomTitle: custom,
			Dir:         tt.Dir,
			Active:      tt == active,
			Exited:      exited,
			ExitCode:    code,
			UnreadAlert: tt.UnreadAlert.Load(),
		})
	}
	m.mu.Unlock()
	m.emitChange()
	return daemon.GUIPTYTabResponse{OK: true, TermTabID: outID, Tabs: tabs}, nil
}

var guiRawSubs atomic.Int64

func (m *WorkspaceManager) handleSubscribePTYRaw(ctx context.Context, req daemon.MuxSubscribeRequest, emit func(json.RawMessage) error) error {
	target := m.preResolveAgentPredicate(req.Target)
	m.mu.RLock()
	_, p, tt, err := m.resolveTerminalTabLocked(target, req.TermTabID)
	if err != nil {
		m.mu.RUnlock()
		return err
	}
	paneUID := p.UID
	termTabID := tt.ID
	m.mu.RUnlock()

	// Ensure headless background drain keeps feeding VT & raw ring while GUI is viewing.
	guiRawSubs.Add(1)
	defer guiRawSubs.Add(-1)
	m.nudgeBackgroundDrain()

	// Flush pending bytes so raw ring snapshot reflects the latest output.
	tt.VTMu.Lock()
	_, _ = tt.FlushOutputLocked(TermDrainBudgetBytes, maxTermFlushChunks)
	sess := tt.Session
	exited := tt.Exited
	exitCode := tt.ExitCode
	title := tt.Title
	cwd := tt.Dir
	tt.VTMu.Unlock()

	var (
		snapshot []byte
		rawCh    <-chan []byte
		unsub    = func() {}
		cols     = 80
		rows     = 24
	)
	if sess != nil {
		snapshot, rawCh, unsub = sess.SubscribeRawOutput()
		defer unsub()
		cols = max(1, sess.Width)
		rows = max(1, sess.Height)
		if c := sess.CWDString(); c != "" {
			cwd = c
		}
		if title == "" {
			title = sess.TitleString()
		}
	}

	// Complete subscribe handshake immediately.
	if err := emit(nil); err != nil {
		return err
	}

	sendEv := func(ev daemon.GUIPTYStreamEvent) error {
		b, err := json.Marshal(ev)
		if err != nil {
			return err
		}
		return emit(b)
	}

	if len(snapshot) == 0 {
		if err := sendEv(daemon.GUIPTYStreamEvent{
			Type:      "pty.init",
			PaneUID:   paneUID,
			TermTabID: termTabID,
			Title:     title,
			CWD:       cwd,
			Cols:      cols,
			Rows:      rows,
			Exited:    exited,
			ExitCode:  exitCode,
		}); err != nil {
			return err
		}
	} else {
		for offset := 0; offset < len(snapshot); offset += guiPTYInitChunkBytes {
			end := min(len(snapshot), offset+guiPTYInitChunkBytes)
			more := end < len(snapshot)
			evType := "pty.data"
			if offset == 0 {
				evType = "pty.init"
			}
			if err := sendEv(daemon.GUIPTYStreamEvent{
				Type:       evType,
				PaneUID:    paneUID,
				TermTabID:  termTabID,
				Title:      title,
				CWD:        cwd,
				Cols:       cols,
				Rows:       rows,
				Exited:     exited && !more,
				ExitCode:   exitCode,
				More:       more,
				DataBase64: base64.StdEncoding.EncodeToString(snapshot[offset:end]),
			}); err != nil {
				return err
			}
		}
	}

	if exited || sess == nil || rawCh == nil {
		return nil
	}

	// Coalesce bursty output up to 4ms / 32KiB before sending each frame.
	var pending []byte
	flush := func() error {
		if len(pending) == 0 {
			return nil
		}
		b64 := base64.StdEncoding.EncodeToString(pending)
		pending = pending[:0]
		return sendEv(daemon.GUIPTYStreamEvent{
			Type:       "pty.data",
			PaneUID:    paneUID,
			TermTabID:  termTabID,
			DataBase64: b64,
		})
	}

	timer := time.NewTimer(time.Hour)
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}
	defer timer.Stop()
	armed := false

	for {
		select {
		case <-ctx.Done():
			return nil
		case chunk, ok := <-rawCh:
			if !ok {
				_ = flush()
				_, code, _ := tt.ExitStatus()
				_ = sendEv(daemon.GUIPTYStreamEvent{
					Type:      "pty.exited",
					PaneUID:   paneUID,
					TermTabID: termTabID,
					Exited:    true,
					ExitCode:  code,
				})
				return nil
			}
			pending = append(pending, chunk...)
			if len(pending) >= guiPTYDataChunkBytes {
				if armed {
					timer.Stop()
					armed = false
				}
				if err := flush(); err != nil {
					return err
				}
				continue
			}
			if !armed {
				timer.Reset(guiPTYCoalesceWindow)
				armed = true
			}
		case <-timer.C:
			armed = false
			if err := flush(); err != nil {
				return err
			}
		}
	}
}

// --- Themes ---

func (m *WorkspaceManager) guiThemes() daemon.GUIThemesResponse {
	m.mu.RLock()
	cfg := m.cfg
	m.mu.RUnlock()

	presets := config.AllThemePresets(cfg.FilePath)
	active := strings.TrimSpace(cfg.Theme.GUI)
	if active == "" || strings.EqualFold(active, "auto") {
		active = guiDefaultThemeName
	}
	if _, ok := config.FindThemeInConfig(cfg.FilePath, active); !ok {
		active = guiDefaultThemeName
	}
	out := curatedGUIThemes(presets, active)
	return daemon.GUIThemesResponse{
		ActiveName: active,
		Mode:       cfg.Theme.Mode,
		Themes:     out,
	}
}

func (m *WorkspaceManager) guiSetTheme(req daemon.GUISetThemeRequest) (daemon.GUIThemesResponse, error) {
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return daemon.GUIThemesResponse{}, invalidControl("theme name is required")
	}
	m.mu.RLock()
	cfg := m.cfg
	m.mu.RUnlock()

	preset, ok := config.FindThemeInConfig(cfg.FilePath, name)
	if !ok {
		return daemon.GUIThemesResponse{}, notFoundControl("unknown theme: " + name)
	}
	if cfg.FilePath != "" {
		if err := config.SaveGUITheme(cfg.FilePath, preset.Theme.Name); err != nil {
			return daemon.GUIThemesResponse{}, invalidControl("save theme failed: " + err.Error())
		}
	}
	m.mu.Lock()
	m.cfg.Theme.GUI = preset.Theme.Name
	m.mu.Unlock()
	m.publishEvent(daemon.MuxEvent{Type: "theme.changed", Detail: preset.Theme.Name})
	m.emitChange()
	return m.guiThemes(), nil
}

func themePresetToDTO(pr config.ThemePreset) daemon.GUIThemeDTO {
	t := pr.Theme
	bg := normHex(t.Background, "#1e1f24")
	fg := normHex(t.Foreground, "#f6f8ff")
	accent := normHex(t.Accent, "#8dbeff")
	isLight := isHexLight(bg)

	mixDefault := func(explicit, a, b string, ratio float64) string {
		if v, ok := config.NormalizeHexColor(explicit); ok {
			return v
		}
		return mixHex(a, b, ratio)
	}
	surface := mixDefault(t.Surface, bg, fg, 0.04)
	raised := mixDefault(t.Raised, bg, fg, 0.08)
	chrome := mixDefault(t.ChromeBG, bg, fg, 0.03)
	if isLight {
		surface = mixDefault(t.Surface, bg, fg, 0.03)
		raised = mixDefault(t.Raised, bg, fg, 0.06)
		chrome = mixDefault(t.ChromeBG, bg, fg, 0.04)
	}
	border := mixDefault(t.Border, bg, fg, 0.16)
	muted := mixDefault(t.Muted, bg, fg, 0.65)
	disabled := mixDefault(t.Disabled, bg, fg, 0.45)
	selection := mixDefault(t.Selection, bg, accent, 0.28)
	onAccent := "#101318"
	if !isHexLight(accent) {
		onAccent = "#ffffff"
	}
	success := normHex(t.Success, "#94dbb3")
	warning := normHex(t.Warning, "#f2e09c")
	danger := normHex(t.Danger, "#ff96a8")
	info := normHex(t.Info, "#86d9e2")
	diffAddBG := mixDefault(t.DiffAddBG, bg, success, 0.16)
	diffAddFG := normHex(t.DiffAddFG, success)
	diffDelBG := mixDefault(t.DiffDelBG, bg, danger, 0.16)
	diffDelFG := normHex(t.DiffDelFG, danger)

	var ansi [16]string
	for i := range 16 {
		if v, ok := config.NormalizeHexColor(t.ANSI[i]); ok {
			ansi[i] = v
		} else {
			ansi[i] = fg
		}
	}
	dto := daemon.GUIThemeDTO{
		Name:        t.Name,
		Label:       pr.Label,
		Description: pr.Description,
		Tone:        pr.Tone(),
		Custom:      pr.Custom,
		IsLight:     isLight,
		Background:  bg,
		Foreground:  fg,
		Surface:     surface,
		Raised:      raised,
		ChromeBG:    chrome,
		Muted:       muted,
		Disabled:    disabled,
		Accent:      accent,
		OnAccent:    onAccent,
		Border:      border,
		BorderFocus: accent,
		Selection:   selection,
		Success:     success,
		Warning:     warning,
		Danger:      danger,
		Info:        info,
		DiffAddBG:   diffAddBG,
		DiffAddFG:   diffAddFG,
		DiffDelBG:   diffDelBG,
		DiffDelFG:   diffDelFG,
		ANSI:        ansi,
	}
	applyGUIChromeOverlay(&dto)
	return dto
}

func normHex(raw, fallback string) string {
	if v, ok := config.NormalizeHexColor(raw); ok {
		return v
	}
	return fallback
}

func parseRGB(hex string) (uint8, uint8, uint8) {
	s := strings.TrimPrefix(normHex(hex, "#000000"), "#")
	r, _ := strconv.ParseUint(s[0:2], 16, 8)
	g, _ := strconv.ParseUint(s[2:4], 16, 8)
	b, _ := strconv.ParseUint(s[4:6], 16, 8)
	return uint8(r), uint8(g), uint8(b)
}

func isHexLight(hex string) bool {
	r, g, b := parseRGB(hex)
	lin := func(v uint8) float64 {
		x := float64(v) / 255.0
		if x <= 0.04045 {
			return x / 12.92
		}
		return math.Pow((x+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(r)+0.7152*lin(g)+0.0722*lin(b) > 0.179
}

func mixHex(a, b string, t float64) string {
	r1, g1, b1 := parseRGB(a)
	r2, g2, b2 := parseRGB(b)
	lerp := func(x, y uint8) uint8 {
		v := math.Round(float64(x)*(1-t) + float64(y)*t)
		if v < 0 {
			return 0
		}
		if v > 255 {
			return 255
		}
		return uint8(v)
	}
	return fmt.Sprintf("#%02x%02x%02x", lerp(r1, r2), lerp(g1, g2), lerp(b1, b2))
}
