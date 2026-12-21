package core

import (
	"fmt"
	"strings"

	"dodo/internal/daemon"
	"dodo/internal/inbox"
	"dodo/internal/review"
	"dodo/internal/terminal"
)

type paneInspectTask struct {
	wsIdx       int
	paneIdx     int
	customTitle bool
	detStatus   *DetectedTerminalAgent
	snap        terminal.MetadataSnapshot
	shellIdle   bool
}

func detectedAgentBadge(id, name string, det *DetectedTerminalAgent) *daemon.MuxAgentBadge {
	badge := &daemon.MuxAgentBadge{ID: id, Name: name}
	if det != nil && det.Agent == id {
		badge.Running = det.Running
		badge.Completed = det.CodexDone()
	}
	return badge
}

func applyInspectTasks(workspaces []*daemon.MuxWorkspaceInfo, tasks []paneInspectTask) {
	for _, task := range tasks {
		if task.wsIdx < 0 || task.wsIdx >= len(workspaces) {
			continue
		}
		ws := workspaces[task.wsIdx]
		if task.paneIdx < 0 || task.paneIdx >= len(ws.Panes) {
			continue
		}
		insp := terminal.InspectSnapshot(task.snap)
		p := &ws.Panes[task.paneIdx]
		// Apply the same staleness rule as `mux wait --external-agent-ready`
		// so `ls` never reports a leftover hook state the waiter would ignore.
		applyExternalAgentStaleness(p, task.shellIdle, insp, task.detStatus)
		p.Foreground = insp.Foreground
		if insp.Agent != "" {
			p.DetectedAgent = detectedAgentBadge(insp.Agent, insp.AgentName, task.detStatus)
			if !task.customTitle {
				p.Title = insp.AgentName
			}
		} else if insp.ShellPID > 0 || insp.ForegroundPGID > 0 {
			// Live OS process inspection succeeded and confirmed no agent is running;
			// clear any stale cached DetectedAgent from the background inspector.
			p.DetectedAgent = nil
		}
		p.State = computeUnifiedPaneState(*p)
	}
}

// looksLikeHostCWDTitle reports whether an automatic shell OSC title is just
// a boilerplate "user@host:cwd" or raw directory path duplicating CWD.
func looksLikeHostCWDTitle(title, cwd string) bool {
	t := strings.TrimSpace(title)
	if t == "" {
		return false
	}
	c := strings.TrimSpace(cwd)
	if c != "" && (t == c || strings.HasSuffix(t, ":"+c) || strings.HasSuffix(t, ": "+c)) {
		return true
	}
	if at := strings.IndexByte(t, '@'); at > 0 {
		if colon := strings.IndexByte(t[at:], ':'); colon > 0 {
			rest := strings.TrimSpace(t[at+colon+1:])
			if strings.HasPrefix(rest, "/") || strings.HasPrefix(rest, "~") {
				return true
			}
		}
	}
	return false
}

// isGenericShellTitle reports whether a terminal pane title is just a bare
// shell name (e.g. "zsh", "bash") that duplicates the PROC/AGENT column.
func isGenericShellTitle(title string) bool {
	s := strings.ToLower(strings.TrimSpace(title))
	s = strings.TrimSuffix(s, ".exe")
	switch s {
	case "", "sh", "zsh", "bash", "fish", "dash", "ksh", "tcsh", "csh", "ash", "nu", "pwsh", "powershell", "cmd", "terminal", "term":
		return true
	default:
		return false
	}
}

func defaultTerminalPaneTitle(ref string, paneID int) string {
	if ref != "" {
		return "Term " + ref
	}
	return fmt.Sprintf("Term p%d", paneID)
}

func (m *WorkspaceManager) paneTabMetaLocked(ws *Workspace, tab *WorkspaceTab) (tabID, tabIdx int, tabTitle string) {
	if tab == nil {
		return 0, 0, ""
	}
	for i, t := range ws.tabs {
		if t == tab {
			return tab.ID, i + 1, tabTitleLocked(ws, tab)
		}
	}
	return tab.ID, 0, tabTitleLocked(ws, tab)
}

func (m *WorkspaceManager) paneInfoLocked(ws *Workspace, p *Pane) (daemon.MuxPaneInfo, *terminal.MetadataSnapshot) {
	tabID, tabIdx, tabTitle := m.paneTabMetaLocked(ws, p.tab)
	info := daemon.MuxPaneInfo{
		Ref:            PaneRef(ws.ID, tabID, p.ID),
		UID:            p.UID,
		WorkspaceRef:   WorkspaceRef(ws.ID),
		TabRef:         TabRef(ws.ID, tabID),
		PaneID:         p.ID,
		WorkspaceID:    ws.ID,
		WorkspaceTitle: ws.DisplayTitle(),
		TabID:          tabID,
		TabIndex:       tabIdx,
		TabTitle:       tabTitle,
		Kind:           string(p.Kind),
		Focused:        ws.ID == m.activeWSID && ws.WorkspaceTab == p.tab && ws.ActivePaneID == p.ID,
		Zoomed:         p.tab != nil && p.tab.ZoomedPaneID == p.ID,
		Collapsed:      p.tab != nil && p.tab.hiddenIndex(p.ID) >= 0,
		Width:          p.Rect.W,
		Height:         p.Rect.H,
		CWD:            ws.Root,
		Branch:         ws.Branch,
		Worktree:       ws.IsWorktree,
	}
	var metaSnap *terminal.MetadataSnapshot
	switch p.Kind {
	case PaneAgent:
		if p.Agent != nil {
			snap := p.Agent.Snapshot()
			info.Title = snap.AgentName
			info.AgentID = snap.AgentID
			info.AgentState = snap.State
			info.AgentTurnActive = snap.TurnActive
			info.PendingPermissions = len(snap.Permissions)
			info.FeedSeq = p.Agent.Revision()
			idle := !snap.TurnActive
			info.Idle = &idle
		} else {
			info.Title = "agent"
		}
	case PaneTerminal:
		if t := p.ActiveTerminal(); t != nil {
			tabTitle, tabCustom := t.TitleSnapshot()
			info.Title = tabTitle
			info.CWD = t.Dir
			exited, exitCode, _ := t.ExitStatus()
			info.Exited = exited
			info.ExitCode = exitCode
			if t.Session != nil {
				t.VTMu.Lock()
				info.Width = t.Session.Width
				info.Height = t.Session.Height
				info.AltScreen = t.Session.AltScreen
				if t.Session.CWD != "" {
					info.CWD = t.Session.CWD
				}
				if !t.CustomTitle && t.Session.Title != "" && !looksLikeHostCWDTitle(t.Session.Title, info.CWD) {
					info.Title = t.Session.Title
				}
				if !t.CustomTitle && isGenericShellTitle(info.Title) {
					info.Title = defaultTerminalPaneTitle(info.Ref, p.ID)
				}
				if !t.Exited {
					snap := t.Session.SnapshotMetadata(m.cfg.Shell)
					metaSnap = &snap
				}
				exited = t.Exited
				info.Exited = exited
				info.ExitCode = t.ExitCode
				t.VTMu.Unlock()

				info.FeedSeq = t.Session.CurrentFeedSeq()
				osc := t.Session.OSC133State()
				info.ShellState = osc.State
				if osc.HasExitCode {
					ec := osc.LastExitCode
					info.LastExitCode = &ec
				}
				idle := !exited && t.Session.IsShellIdle()
				info.Idle = &idle
			} else if !tabCustom && isGenericShellTitle(info.Title) {
				info.Title = defaultTerminalPaneTitle(info.Ref, p.ID)
			}
		} else {
			info.Title = defaultTerminalPaneTitle(info.Ref, p.ID)
		}
		if det := p.DetectedAgentStatus(); det != nil && det.Agent != "" {
			info.DetectedAgent = detectedAgentBadge(det.Agent, det.AgentName, det)
			if info.Foreground == "" && det.Foreground != "" {
				info.Foreground = det.Foreground
			}
		}
		if ext := p.ExternalAgentStatus(); ext != nil {
			info.ExternalAgent = ext.Agent
			info.ExternalAgentState = ext.State
			info.ExternalAgentMsg = ext.Message
			if ext.State == "permission" {
				info.PendingPermissions = 1
			}
			if ext.State == "running" {
				busy := false
				info.Idle = &busy
			}
		}
		if blocked, src, kind, summary, _, _ := paneBlockStatus(p); blocked {
			info.Blocked = true
			info.BlockSource = src
			info.BlockKind = kind
			info.BlockSummary = summary
			if info.PendingPermissions == 0 {
				info.PendingPermissions = 1
			}
			busy := false
			info.Idle = &busy
		}
	case PaneDiff:
		sum := ws.Review.Summary()
		info.Title = fmt.Sprintf("Diff (%d)", sum.PendingFiles)
	case PaneFiles:
		fc := p.Files
		if fc == nil {
			fc = ws.Files
		}
		snap := fc.Snapshot()
		if snap.RelPath != "" {
			info.Title = snap.RelPath
		} else {
			info.Title = "Files"
		}
	case PaneConfig:
		info.Title = "Settings"
	case PaneInbox:
		info.Title = "Inbox"
	case PaneGroup:
		info.Title = "Group"
		info.GroupID = p.GroupID
	}
	if p.Kind == PaneAgent && info.PendingPermissions > 0 {
		if blocked, src, kind, summary, _, _ := paneBlockStatus(p); blocked {
			info.Blocked = true
			info.BlockSource = src
			info.BlockKind = kind
			info.BlockSummary = summary
		}
	}
	if ct := strings.TrimSpace(p.CustomTitle); ct != "" {
		info.Title = ct
	}
	info.State = computeUnifiedPaneState(info)
	return info, metaSnap
}

func computeUnifiedPaneState(info daemon.MuxPaneInfo) string {
	switch info.Kind {
	case string(PaneTerminal):
		if info.Exited {
			return "exited"
		}
		if info.Blocked || (info.ExternalAgentState == "permission" && !info.ExternalAgentStale) {
			return "blocked"
		}
		if info.ExternalAgent != "" && info.ExternalAgentState != "" && !info.ExternalAgentStale {
			return info.ExternalAgentState
		}
		if info.DetectedAgent != nil && info.DetectedAgent.ID != "" {
			if info.DetectedAgent.Completed {
				return "completed"
			}
			if info.DetectedAgent.Running {
				return "running"
			}
			return "idle"
		}
		if info.Idle != nil && *info.Idle {
			return "idle"
		}
		return "busy"
	case string(PaneAgent):
		if info.AgentTurnActive {
			return "running"
		}
		if info.Blocked || info.PendingPermissions > 0 {
			return "blocked"
		}
		if info.AgentState != "" {
			return info.AgentState
		}
		return "idle"
	default:
		return ""
	}
}

func (m *WorkspaceManager) wsTabsInfoLocked(ws *Workspace) []daemon.MuxTabInfo {
	tabs := make([]daemon.MuxTabInfo, 0, len(ws.tabs))
	for i, tab := range ws.tabs {
		tabs = append(tabs, daemon.MuxTabInfo{
			Ref:           TabRef(ws.ID, tab.ID),
			UID:           tab.UID,
			WorkspaceRef:  WorkspaceRef(ws.ID),
			ActivePaneRef: PaneRef(ws.ID, tab.ID, tab.ActivePaneID),
			ID:            tab.ID,
			WorkspaceID:   ws.ID,
			Index:         i + 1,
			Title:         tabTitleLocked(ws, tab),
			Active:        tab == ws.WorkspaceTab,
			ActivePaneID:  tab.ActivePaneID,
			ZoomedPaneID:  tab.ZoomedPaneID,
			PaneCount:     len(tab.allPaneIDs()),
			HiddenCount:   len(tab.Hidden),
		})
	}
	return tabs
}

func (m *WorkspaceManager) wsInfoWithInspectLocked(ws *Workspace) (daemon.MuxWorkspaceInfo, []paneInspectTask) {
	panes := make([]daemon.MuxPaneInfo, 0, len(ws.Panes))
	var tasks []paneInspectTask
	for _, tab := range ws.tabs {
		for _, id := range tab.allPaneIDs() {
			if p := ws.Panes[id]; p != nil {
				info, meta := m.paneInfoLocked(ws, p)
				panes = append(panes, info)
				if meta != nil {
					custom := strings.TrimSpace(p.CustomTitle) != ""
					if !custom {
						if t := p.ActiveTerminal(); t != nil {
							_, custom = t.TitleSnapshot()
						}
					}
					tasks = append(tasks, paneInspectTask{
						wsIdx:       0,
						paneIdx:     len(panes) - 1,
						customTitle: custom,
						detStatus:   p.DetectedAgentStatus(),
						snap:        *meta,
						shellIdle:   paneShellIdle(p),
					})
				}
			}
		}
	}
	activeTabID := 0
	if ws.WorkspaceTab != nil {
		activeTabID = ws.WorkspaceTab.ID
	}
	wi := daemon.MuxWorkspaceInfo{
		Ref:          WorkspaceRef(ws.ID),
		UID:          ws.UID,
		ID:           ws.ID,
		Title:        ws.DisplayTitle(),
		Active:       ws.ID == m.activeWSID,
		Worktree:     ws.IsWorktree,
		WorkRoot:     ws.Root,
		Branch:       ws.Branch,
		ActiveTabID:  activeTabID,
		ActivePaneID: ws.ActivePaneID,
		ZoomedPaneID: ws.ZoomedPaneID,
		Tabs:         m.wsTabsInfoLocked(ws),
		Panes:        panes,
	}
	if st := ws.SetupStatus(); st != nil {
		wi.SetupState = st.State
		wi.SetupMessage = st.Message
		if len(st.CopiedFiles) > 0 {
			wi.CopiedFiles = append([]string(nil), st.CopiedFiles...)
		}
	}
	return wi, tasks
}

// --- List ---

func (m *WorkspaceManager) muxList(req daemon.MuxListRequest) daemon.MuxListResponse {
	m.flushAllPendingTerminals(req.Workspace)
	m.mu.RLock()
	res := daemon.MuxListResponse{
		DaemonID:   m.daemonID,
		Root:       m.root,
		ActiveWSID: m.activeWSID,
		EventSeq:   m.events.CurrentSeq(),
	}
	if aws := m.activeWorkspaceLocked(); aws != nil {
		res.ActivePaneID = aws.ActivePaneID
	}
	wantKind, hasKind := NormalizePaneKind(strings.ToLower(strings.TrimSpace(req.Kind)))
	var allTasks []paneInspectTask
	for _, ws := range m.workspaces {
		if req.Workspace != "" {
			if m.findWorkspaceByTargetLocked(req.Workspace) != ws {
				continue
			}
		}
		wi, wsTasks := m.wsInfoWithInspectLocked(ws)
		wsIdx := len(res.Workspaces)
		if hasKind {
			var filtered []daemon.MuxPaneInfo
			var filteredTasks []paneInspectTask
			taskByOldIdx := make(map[int]paneInspectTask, len(wsTasks))
			for _, tk := range wsTasks {
				taskByOldIdx[tk.paneIdx] = tk
			}
			for oldIdx, pi := range wi.Panes {
				if PaneKind(pi.Kind) == wantKind {
					newIdx := len(filtered)
					filtered = append(filtered, pi)
					if tk, ok := taskByOldIdx[oldIdx]; ok {
						tk.wsIdx = wsIdx
						tk.paneIdx = newIdx
						filteredTasks = append(filteredTasks, tk)
					}
				}
			}
			wi.Panes = filtered
			allTasks = append(allTasks, filteredTasks...)
		} else {
			for _, tk := range wsTasks {
				tk.wsIdx = wsIdx
				allTasks = append(allTasks, tk)
			}
		}
		for _, pi := range wi.Panes {
			res.TotalPanes++
			if pi.Kind == string(PaneTerminal) {
				res.TotalTerminals++
			}
			if pi.Kind == string(PaneAgent) {
				res.TotalAgents++
			}
		}
		res.Workspaces = append(res.Workspaces, wi)
	}
	m.mu.RUnlock()

	wsPtrs := make([]*daemon.MuxWorkspaceInfo, len(res.Workspaces))
	for i := range res.Workspaces {
		wsPtrs[i] = &res.Workspaces[i]
	}
	applyInspectTasks(wsPtrs, allTasks)
	return res
}

func (m *WorkspaceManager) muxCapture(req daemon.MuxCaptureRequest) (daemon.MuxCaptureResponse, error) {
	req.Target = m.preResolveAgentPredicate(req.Target)
	m.flushTargetTerminal(req.Target)
	m.mu.RLock()
	ws, p, err := m.resolveTargetLocked(req.Target)
	if err != nil {
		m.mu.RUnlock()
		return daemon.MuxCaptureResponse{}, err
	}
	info, metaSnap := m.paneInfoLocked(ws, p)
	var extUpdatedMs int64
	if ext := p.ExternalAgentStatus(); ext != nil && !ext.UpdatedAt.IsZero() {
		extUpdatedMs = ext.UpdatedAt.UnixMilli()
	}

	// Fast unchanged path via SinceSeq before doing any screen/transcript rendering.
	if req.SinceSeq > 0 && info.FeedSeq > 0 && info.FeedSeq == req.SinceSeq {
		m.mu.RUnlock()
		return daemon.MuxCaptureResponse{
			DaemonID:               m.daemonID,
			WorkspaceRef:           info.WorkspaceRef,
			TabRef:                 info.TabRef,
			PaneRef:                info.Ref,
			PaneUID:                info.UID,
			WorkspaceID:            info.WorkspaceID,
			WorkspaceTitle:         info.WorkspaceTitle,
			TabID:                  info.TabID,
			PaneID:                 info.PaneID,
			Kind:                   info.Kind,
			Focused:                info.Focused,
			Width:                  info.Width,
			Height:                 info.Height,
			AltScreen:              info.AltScreen,
			CWD:                    info.CWD,
			Title:                  info.Title,
			Idle:                   info.Idle,
			Exited:                 info.Exited,
			ExitCode:               info.ExitCode,
			FeedSeq:                info.FeedSeq,
			ShellState:             info.ShellState,
			LastExitCode:           info.LastExitCode,
			AgentID:                info.AgentID,
			AgentState:             info.AgentState,
			AgentTurnActive:        info.AgentTurnActive,
			PendingPermissions:     info.PendingPermissions,
			Blocked:                info.Blocked,
			BlockSource:            info.BlockSource,
			BlockKind:              info.BlockKind,
			BlockSummary:           info.BlockSummary,
			ExternalAgent:          info.ExternalAgent,
			ExternalAgentState:     info.ExternalAgentState,
			ExternalAgentUpdatedMs: extUpdatedMs,
			State:                  info.State,
			Changed:                false,
		}, nil
	}

	var text string
	var cursor *daemon.MuxCursorInfo
	var scrollbackLen int
	var altScreen, bracketedPaste bool
	var feedSeq, cmdSeq uint64
	var shellState string
	var lastExitCode *int
	var agentCap *daemon.MuxAgentCapture
	detStatus := p.DetectedAgentStatus()
	shellIdle := paneShellIdle(p)

	captureInbox := false
	captureGroup := false
	captureGroupID := ""
	switch p.Kind {
	case PaneTerminal:
		if t := p.ActiveTerminal(); t != nil {
			t.VTMu.Lock()
			if t.Session != nil {
				cap := t.Session.CaptureScreen(terminal.CaptureOptions{
					ScrollbackLines: req.ScrollbackLines,
					ANSI:            req.ANSI,
					Raw:             req.Raw,
					JoinWrapped:     req.JoinWrapped,
					LastCommand:     req.LastCommand,
				})
				text = cap.Text
				cursor = &daemon.MuxCursorInfo{X: cap.CursorX, Y: cap.CursorY, Visible: cap.CursorVisible}
				scrollbackLen = cap.ScrollbackLen
				altScreen = cap.AltScreen
				bracketedPaste = cap.BracketedPaste
				feedSeq = cap.FeedSeq
				shellState = cap.ShellState
				cmdSeq = cap.CmdSeq
				lastExitCode = cap.LastExitCode
				info.Width = cap.Width
				info.Height = cap.Height
				if cap.CWD != "" {
					info.CWD = cap.CWD
				}
			}
			t.VTMu.Unlock()
		}
	case PaneAgent:
		if p.Agent != nil {
			text = p.Agent.RenderPlainText()
			feedSeq = p.Agent.Revision()
			agentCap = buildAgentCapture(ws.ID, p.ID, p.Agent.Snapshot())
		}
	case PaneDiff:
		files := ws.Review.Files()
		text = renderDiffCapture(files, req.Full)
	case PaneFiles:
		fc := p.Files
		if fc == nil {
			fc = ws.Files
		}
		snap := fc.Snapshot()
		text = strings.Join(snap.Lines, "\n")
	case PaneConfig:
		text = "Native Agent Settings"
	case PaneInbox:
		captureInbox = true
	case PaneGroup:
		captureGroup = true
		captureGroupID = p.GroupID
	}
	m.mu.RUnlock()

	if captureInbox {
		msgs := m.ListInbox(inbox.Filter{Limit: 50})
		if len(msgs) == 0 {
			text = "Agent Inbox (empty)"
		} else {
			var sb strings.Builder
			fmt.Fprintf(&sb, "Agent Inbox (%d messages, %d unread)\n", len(msgs), m.UnreadInboxCount("human", 0))
			for i := len(msgs) - 1; i >= 0; i-- {
				msg := msgs[i]
				mark := " "
				if !msg.IsReadBy("human") {
					mark = "*"
				}
				fmt.Fprintf(&sb, "%s %s [%s] (%s) %s\n", mark, msg.DisplayID(), msg.From, msg.Kind, msg.Summary())
			}
			text = strings.TrimRight(sb.String(), "\n")
		}
	}
	if captureGroup {
		if eng, _, gerr := m.groupEngine(); gerr == nil {
			g, err := eng.Store().EnsureDefaultGroup(0)
			if strings.TrimSpace(captureGroupID) != "" {
				if g2, e2 := eng.Store().GetGroup(captureGroupID); e2 == nil {
					g, err = g2, nil
				}
			}
			if err == nil {
				members, _ := eng.Store().ListMembers(g.ID)
				msgs, _ := eng.Store().ListMessages(g.ID, 0, 30)
				var sb strings.Builder
				fmt.Fprintf(&sb, "Group #%s (%d members, %d messages)\n", g.Name, len(members), len(msgs))
				for _, msg := range msgs {
					fmt.Fprintf(&sb, "%s [@%s] %s\n", msg.Code, msg.SenderAlias, msg.Body)
				}
				text = strings.TrimRight(sb.String(), "\n")
			}
		}
	}

	var fg string
	var detAgent *daemon.MuxAgentBadge
	inspectedLive := false
	if metaSnap != nil {
		insp := terminal.InspectSnapshot(*metaSnap)
		applyExternalAgentStaleness(&info, shellIdle, insp, detStatus)
		fg = insp.Foreground
		if insp.ShellPID > 0 || insp.ForegroundPGID > 0 || insp.Agent != "" {
			inspectedLive = true
		}
		if insp.Agent != "" {
			detAgent = detectedAgentBadge(insp.Agent, insp.AgentName, detStatus)

		}
	}
	if !inspectedLive && detAgent == nil && detStatus != nil && detStatus.Agent != "" {
		detAgent = detectedAgentBadge(detStatus.Agent, detStatus.AgentName, detStatus)
		if fg == "" {
			fg = detStatus.Foreground
		}
	}
	if inspectedLive || detAgent != nil || info.ExternalAgentStale {
		info.Foreground = fg
		info.DetectedAgent = detAgent
		info.State = computeUnifiedPaneState(info)
	}

	var lines []string
	if text != "" {
		lines = strings.Split(text, "\n")
	} else {
		lines = []string{}
	}
	if req.LastLines > 0 && len(lines) > req.LastLines {
		lines = lines[len(lines)-req.LastLines:]
		text = strings.Join(lines, "\n")
	}
	hash := terminal.HashScreenText(text)
	changed := req.SinceHash == "" || req.SinceHash != hash
	if !changed {
		text = ""
		lines = nil
	}
	return daemon.MuxCaptureResponse{
		DaemonID:               m.daemonID,
		WorkspaceRef:           info.WorkspaceRef,
		TabRef:                 info.TabRef,
		PaneRef:                info.Ref,
		PaneUID:                info.UID,
		WorkspaceID:            info.WorkspaceID,
		WorkspaceTitle:         info.WorkspaceTitle,
		TabID:                  info.TabID,
		PaneID:                 info.PaneID,
		Kind:                   info.Kind,
		Focused:                info.Focused,
		Width:                  info.Width,
		Height:                 info.Height,
		Cursor:                 cursor,
		AltScreen:              altScreen,
		BracketedPaste:         bracketedPaste,
		CWD:                    info.CWD,
		Title:                  info.Title,
		Foreground:             fg,
		DetectedAgent:          detAgent,
		Idle:                   info.Idle,
		Exited:                 info.Exited,
		ExitCode:               info.ExitCode,
		ScrollbackLen:          scrollbackLen,
		FeedSeq:                feedSeq,
		ShellState:             shellState,
		CmdSeq:                 cmdSeq,
		LastExitCode:           lastExitCode,
		AgentID:                info.AgentID,
		AgentState:             info.AgentState,
		AgentTurnActive:        info.AgentTurnActive,
		PendingPermissions:     info.PendingPermissions,
		Blocked:                info.Blocked,
		BlockSource:            info.BlockSource,
		BlockKind:              info.BlockKind,
		BlockSummary:           info.BlockSummary,
		ExternalAgent:          info.ExternalAgent,
		ExternalAgentState:     info.ExternalAgentState,
		ExternalAgentUpdatedMs: extUpdatedMs,
		State:                  info.State,
		Agent:                  agentCap,
		Hash:                   hash,
		Changed:                changed,
		Text:                   text,
		Lines:                  lines,
	}, nil
}

func buildAgentCapture(wsID, paneID int, snap AgentSnapshot) *daemon.MuxAgentCapture {
	ac := &daemon.MuxAgentCapture{
		AgentID:      snap.AgentID,
		AgentName:    snap.AgentName,
		ProviderID:   snap.ProviderID,
		Model:        snap.Model,
		Mode:         snap.Mode,
		State:        snap.State,
		TurnActive:   snap.TurnActive,
		InputTokens:  snap.InputTokens,
		OutputTokens: snap.OutputTokens,
		CostUSD:      snap.CostUSD,
		Verification: snap.Verification,
		LastError:    snap.LastError,
		Queued:       append([]string(nil), snap.Queued...),
	}
	for _, it := range snap.Items {
		switch it.Kind {
		case ItemAssistant:
			if strings.TrimSpace(it.Text) != "" {
				ac.LastAssistantText = it.Text
			}
		case ItemToolCall:
			ac.ToolCalls = append(ac.ToolCalls, daemon.MuxAgentToolCallInfo{
				ID:         it.ID,
				Name:       it.ToolName,
				Title:      it.Title,
				Status:     it.ToolStatus,
				DurationMs: it.DurationMs,
			})
		}
	}
	for _, perm := range snap.Permissions {
		ac.Permissions = append(ac.Permissions, permissionToDTO(wsID, paneID, perm))
	}
	return ac
}

func permissionToDTO(wsID, paneID int, p *PendingPermission) daemon.MuxPermissionInfo {
	pi := daemon.MuxPermissionInfo{
		ID:          p.ID,
		WorkspaceID: wsID,
		PaneID:      paneID,
		AgentName:   p.AgentName,
		ToolName:    p.ToolName,
		Title:       p.Title,
		Detail:      p.Detail,
		Risk:        p.Risk,
		CanAlways:   p.CanAlways(),
	}
	for _, o := range p.Options {
		pi.Options = append(pi.Options, daemon.MuxPermissionOption{
			ID:   o.OptionID,
			Kind: o.Kind,
			Name: o.Name,
		})
	}
	return pi
}

func renderDiffCapture(files []*review.File, full bool) string {
	var b strings.Builder
	for _, f := range files {
		if !full {
			fmt.Fprintf(&b, "%s (+%d -%d)\n", f.RelPath, f.Added, f.Removed)
			continue
		}
		fmt.Fprintf(&b, "--- a/%s\n+++ b/%s\n", f.RelPath, f.RelPath)
		for _, h := range f.Hunks {
			fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n", h.DisplayOldLo+1, max(0, h.DisplayOldHi-h.DisplayOldLo), h.DisplayNewLo+1, max(0, h.DisplayNewHi-h.DisplayNewLo))
			for _, row := range h.Rows {
				switch {
				case row.Removed && row.Added:
					fmt.Fprintf(&b, "-%s\n+%s\n", row.OldLine, row.NewLine)
				case row.Removed:
					fmt.Fprintf(&b, "-%s\n", row.OldLine)
				case row.Added:
					fmt.Fprintf(&b, "+%s\n", row.NewLine)
				default:
					fmt.Fprintf(&b, " %s\n", row.NewLine)
				}
			}
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// paneShellIdle reports whether a terminal pane's shell is back at its prompt
// (or exited). Called with the workspace lock held.
func paneShellIdle(p *Pane) bool {
	t := p.ActiveTerminal()
	if t == nil || t.Session == nil {
		return false
	}
	return t.IsExited() || t.Session.IsShellIdle()
}

// applyExternalAgentStaleness marks cached hook state stale when contradicted
// by live terminal state, clearing hook-sourced permission blocks so unified
// State does not stay stuck in "blocked".
func applyExternalAgentStaleness(p *daemon.MuxPaneInfo, shellIdle bool, insp terminal.Inspection, detStatus *DetectedTerminalAgent) {
	if p == nil || p.ExternalAgent == "" {
		return
	}
	if !shellIdle && !externalAgentStaleFromInspection(p.ExternalAgent, insp, detStatus) {
		return
	}
	p.ExternalAgentStale = true
	if p.BlockSource == "hook" {
		p.Blocked = false
		p.BlockSource = ""
		p.BlockKind = ""
		p.BlockSummary = ""
		p.PendingPermissions = 0
	}
	if (p.ExternalAgentState == "running" || p.ExternalAgentState == "permission") && !p.Blocked {
		idle := !p.Exited && shellIdle
		p.Idle = &idle
	}
}
