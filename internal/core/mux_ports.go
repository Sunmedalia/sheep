package core

import (
	"sort"
	"strings"

	"dodo/internal/daemon"
	"dodo/internal/terminal"
)

// ListListeningPorts scans the process trees of live terminal panes in the
// target workspace (or all workspaces when wsTarget is empty) and attributes
// each listening TCP port to its owning workspace and pane.
func (m *WorkspaceManager) ListListeningPorts(wsTarget string) (daemon.MuxPortsResponse, error) {
	type panePIDEntry struct {
		wsID      int
		wsRef     string
		wsTitle   string
		paneID    int
		paneRef   string
		paneUID   string
		paneTitle string
		shellPID  int
	}

	m.mu.RLock()
	var filterWS *Workspace
	if strings.TrimSpace(wsTarget) != "" {
		var err error
		filterWS, err = m.resolveWorkspaceTargetLocked(wsTarget)
		if err != nil {
			m.mu.RUnlock()
			return daemon.MuxPortsResponse{}, err
		}
	}
	var entries []panePIDEntry
	var rootPIDs []int
	for _, ws := range m.workspaces {
		if filterWS != nil && ws != filterWS {
			continue
		}
		for _, tab := range ws.tabs {
			for _, id := range tab.allPaneIDs() {
				p := ws.Panes[id]
				if p == nil || p.Kind != PaneTerminal {
					continue
				}
				info, _ := m.paneInfoLocked(ws, p)
				for _, termTab := range p.Terms {
					if termTab == nil {
						continue
					}
					termTab.VTMu.Lock()
					sess := termTab.Session
					exited := termTab.Exited
					termTab.VTMu.Unlock()
					if sess == nil || exited {
						continue
					}
					if pid := sess.ShellPID(); pid > 0 {
						entries = append(entries, panePIDEntry{
							wsID:      ws.ID,
							wsRef:     ws.ScopeRef(),
							wsTitle:   ws.DisplayTitle(),
							paneID:    p.ID,
							paneRef:   info.Ref,
							paneUID:   p.UID,
							paneTitle: info.Title,
							shellPID:  pid,
						})
						rootPIDs = append(rootPIDs, pid)
					}
				}
			}
		}
	}
	daemonID := m.daemonID
	root := m.root
	m.mu.RUnlock()

	byRoot := terminal.ListeningPortsForPIDTrees(rootPIDs)
	var ports []daemon.MuxPortInfo
	for _, ent := range entries {
		for _, lp := range byRoot[ent.shellPID] {
			ports = append(ports, daemon.MuxPortInfo{
				WorkspaceRef:   ent.wsRef,
				WorkspaceID:    ent.wsID,
				WorkspaceTitle: ent.wsTitle,
				PaneRef:        ent.paneRef,
				PaneUID:        ent.paneUID,
				PaneID:         ent.paneID,
				PaneTitle:      ent.paneTitle,
				Proto:          lp.Proto,
				Address:        lp.Address,
				Port:           lp.Port,
				PID:            lp.PID,
				Process:        lp.Process,
				URL:            lp.URL,
			})
		}
	}
	sort.Slice(ports, func(i, j int) bool {
		if ports[i].WorkspaceID != ports[j].WorkspaceID {
			return ports[i].WorkspaceID < ports[j].WorkspaceID
		}
		if ports[i].Port != ports[j].Port {
			return ports[i].Port < ports[j].Port
		}
		return ports[i].PaneID < ports[j].PaneID
	})
	return daemon.MuxPortsResponse{
		DaemonID: daemonID,
		Root:     root,
		Ports:    ports,
	}, nil
}

func (m *WorkspaceManager) muxPorts(req daemon.MuxPortsRequest) (daemon.MuxPortsResponse, error) {
	return m.ListListeningPorts(req.Workspace)
}
