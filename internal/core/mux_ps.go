package core

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"dodo/internal/daemon"
	gitservice "dodo/internal/git"
)

const muxPSCacheTTL = 2 * time.Second

type psCacheState struct {
	mu           sync.Mutex
	at           time.Time
	wsFilter     string
	includePorts bool
	resp         daemon.MuxPSResponse
}

// WorkspacePSOverview aggregates cross-worktree status (Git dirty/ahead/behind,
// Diff review counts, aggregated Agent & blocked state, setup state, and
// listening ports) using bounded concurrency and a short TTL cache.
func (m *WorkspaceManager) WorkspacePSOverview(ctx context.Context, req daemon.MuxPSRequest) (daemon.MuxPSResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	includePorts := true
	if req.IncludePorts != nil {
		includePorts = *req.IncludePorts
	}
	wsFilter := strings.TrimSpace(req.Workspace)

	if !req.NoCache {
		m.psCache.mu.Lock()
		if !m.psCache.at.IsZero() && time.Since(m.psCache.at) < muxPSCacheTTL &&
			m.psCache.wsFilter == wsFilter && m.psCache.includePorts == includePorts {
			cached := cloneMuxPSResponse(m.psCache.resp)
			m.psCache.mu.Unlock()
			return cached, nil
		}
		m.psCache.mu.Unlock()
	}

	type wsSnap struct {
		info    daemon.MuxWorkspacePSInfo
		baseRef string
	}

	m.mu.RLock()
	var filterWS *Workspace
	if wsFilter != "" {
		var err error
		filterWS, err = m.resolveWorkspaceTargetLocked(wsFilter)
		if err != nil {
			m.mu.RUnlock()
			return daemon.MuxPSResponse{}, err
		}
	}
	daemonID := m.daemonID
	repoRoot := m.root
	snaps := make([]wsSnap, 0, len(m.workspaces))
	for _, ws := range m.workspaces {
		if filterWS != nil && ws != filterWS {
			continue
		}
		item := daemon.MuxWorkspacePSInfo{
			DaemonID:   daemonID,
			Ref:        ws.ScopeRef(),
			UID:        ws.UID,
			ID:         ws.ID,
			Title:      ws.DisplayTitle(),
			Active:     ws.ID == m.activeWSID,
			Worktree:   ws.IsWorktree,
			Root:       ws.Root,
			Branch:     ws.Branch,
			AgentState: "idle",
			TabCount:   len(ws.tabs),
			PaneCount:  len(ws.Panes),
		}
		if ws.Review != nil {
			item.PendingReviews = ws.Review.Summary().PendingFiles
		}
		if st := ws.SetupStatus(); st != nil {
			item.SetupState = st.State
			if ms := st.UpdatedAt.UnixMilli(); ms > item.LastActivityMs {
				item.LastActivityMs = ms
			}
		}

		hasError := false
		for _, tab := range ws.tabs {
			for _, id := range tab.allPaneIDs() {
				p := ws.Panes[id]
				if p == nil {
					continue
				}
				if p.Agent != nil {
					item.ActiveAgents++
					as := p.Agent.summary()
					if as.TurnActive {
						item.RunningAgents++
					}
					if len(as.Permissions) > 0 {
						item.PendingPermissions += len(as.Permissions)
					}
					if strings.TrimSpace(as.LastError) != "" && !as.TurnActive {
						hasError = true
					}
				}
				if p.Kind == PaneTerminal {
					if ext := p.ExternalAgentStatus(); ext != nil {
						item.ActiveAgents++
						if ms := ext.UpdatedAt.UnixMilli(); ms > item.LastActivityMs {
							item.LastActivityMs = ms
						}
						switch ext.State {
						case "running":
							item.RunningAgents++
						case "permission":
							item.PendingPermissions++
						case "error":
							hasError = true
						}
					} else if det := p.DetectedAgentStatus(); det != nil && det.Agent != "" {
						item.ActiveAgents++
						if ms := det.UpdatedAt.UnixMilli(); ms > item.LastActivityMs {
							item.LastActivityMs = ms
						}
						if det.IsScreenBlocked() {
							item.PendingPermissions++
						} else if det.Running {
							item.RunningAgents++
						}
					} else if det := p.DetectedAgentStatus(); det.IsScreenBlocked() {
						item.PendingPermissions++
					}
					if sess := p.ActiveTerminal().ActiveSession(); sess != nil {
						if lastOut := sess.LastOutputAt(); !lastOut.IsZero() {
							if ms := lastOut.UnixMilli(); ms > item.LastActivityMs {
								item.LastActivityMs = ms
							}
						}
					}
				}
				if blocked, src, _, summary, _, _ := paneBlockStatus(p); blocked && item.BlockedPaneRef == "" {
					item.BlockedPaneRef = p.ScopeRef(ws.ID)
					item.BlockSource = src
					item.BlockSummary = summary
				}
			}
		}
		switch {
		case item.PendingPermissions > 0 || item.BlockedPaneRef != "":
			item.AgentState = "blocked"
		case hasError:
			item.AgentState = "error"
		case item.RunningAgents > 0:
			item.AgentState = "running"
		default:
			item.AgentState = "idle"
		}
		snaps = append(snaps, wsSnap{info: item, baseRef: ws.BaseRef})
	}
	m.mu.RUnlock()

	// Collect listening ports once if requested.
	portsByWS := map[int][]daemon.MuxPortInfo{}
	if includePorts {
		if pres, err := m.ListListeningPorts(wsFilter); err == nil {
			for _, pt := range pres.Ports {
				portsByWS[pt.WorkspaceID] = append(portsByWS[pt.WorkspaceID], pt)
			}
		}
	}

	// Probe Git status concurrently across workspaces with bounded parallelism.
	type gitProbeResult struct {
		dirty      bool
		dirtyFiles int
		ahead      int
		behind     int
		baseBranch string
		conflicts  bool
	}
	gitResults := make([]gitProbeResult, len(snaps))
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for i := range snaps {
		i := i
		sn := snaps[i]
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			if sn.info.Worktree && sn.info.Branch != "" {
				st, err := gitservice.InspectWorktreeMerge(probeCtx, repoRoot, sn.info.Root, sn.info.Branch, sn.baseRef)
				if err == nil || errors.Is(err, gitservice.ErrMergeTreeUnsupported) {
					gitResults[i] = gitProbeResult{
						dirty:      st.Dirty,
						dirtyFiles: st.ChangedFiles,
						ahead:      st.Ahead,
						behind:     st.Behind,
						baseBranch: st.BaseBranch,
						conflicts:  st.MergeConflicts,
					}
					return
				}
			}
			if dirty, changed, err := gitservice.WorktreeDirty(probeCtx, filepath.Clean(sn.info.Root)); err == nil {
				gitResults[i] = gitProbeResult{
					dirty:      dirty,
					dirtyFiles: changed,
				}
			}
		}()
	}
	wg.Wait()

	out := make([]daemon.MuxWorkspacePSInfo, len(snaps))
	for i, sn := range snaps {
		item := sn.info
		gr := gitResults[i]
		item.Dirty = gr.dirty
		item.DirtyFiles = gr.dirtyFiles
		item.Ahead = gr.ahead
		item.Behind = gr.behind
		item.BaseBranch = gr.baseBranch
		item.MergeConflicts = gr.conflicts
		if ports := portsByWS[item.ID]; len(ports) > 0 {
			item.Ports = ports
		}
		out[i] = item
	}

	resp := daemon.MuxPSResponse{
		DaemonID:   daemonID,
		Root:       repoRoot,
		Workspaces: out,
	}
	m.psCache.mu.Lock()
	m.psCache.at = time.Now()
	m.psCache.wsFilter = wsFilter
	m.psCache.includePorts = includePorts
	m.psCache.resp = cloneMuxPSResponse(resp)
	m.psCache.mu.Unlock()
	return resp, nil
}

func cloneMuxPSResponse(in daemon.MuxPSResponse) daemon.MuxPSResponse {
	out := in
	if len(in.Workspaces) > 0 {
		out.Workspaces = make([]daemon.MuxWorkspacePSInfo, len(in.Workspaces))
		for i, ws := range in.Workspaces {
			cp := ws
			if len(ws.Ports) > 0 {
				cp.Ports = append([]daemon.MuxPortInfo(nil), ws.Ports...)
			}
			out.Workspaces[i] = cp
		}
	}
	return out
}

func (m *WorkspaceManager) muxPS(ctx context.Context, req daemon.MuxPSRequest) (daemon.MuxPSResponse, error) {
	return m.WorkspacePSOverview(ctx, req)
}
