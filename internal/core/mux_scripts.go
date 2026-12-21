package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"dodo/internal/agent"
	"dodo/internal/config"
	"dodo/internal/daemon"
)

// ListProjectScripts lists configured (.dodo/config.jsonc) and optionally
// discovered (package.json / Makefile) shortcut commands for a workspace.
func (m *WorkspaceManager) ListProjectScripts(wsTarget string, includeDiscovered bool) (daemon.MuxScriptsResponse, error) {
	m.mu.RLock()
	ws, err := m.resolveWorkspaceTargetLocked(wsTarget)
	if err != nil {
		m.mu.RUnlock()
		return daemon.MuxScriptsResponse{}, err
	}
	wsID := ws.ID
	wsRef := ws.ScopeRef()
	wsRoot := ws.Root
	cfg := m.cfg
	repoRoot := m.root
	m.mu.RUnlock()

	wsTrusted := config.IsLocalFolderTrusted(cfg.TrustedFolders, wsRoot) ||
		config.IsLocalFolderTrusted(cfg.TrustedFolders, repoRoot)

	var configured []daemon.MuxScriptInfo
	seen := make(map[string]bool, len(cfg.Scripts))
	if len(cfg.Scripts) > 0 {
		names := make([]string, 0, len(cfg.Scripts))
		for k := range cfg.Scripts {
			names = append(names, k)
		}
		sort.Strings(names)
		for _, name := range names {
			sc := cfg.Scripts[name]
			seen[name] = true
			configured = append(configured, daemon.MuxScriptInfo{
				Name:        name,
				Cmd:         strings.TrimSpace(sc.Cmd),
				CWD:         strings.TrimSpace(sc.CWD),
				Env:         sc.Clone().Env,
				Mode:        sc.EffectiveMode(),
				Title:       sc.EffectiveTitle(name),
				Description: strings.TrimSpace(sc.Description),
				Source:      "config",
				Trusted:     true,
			})
		}
	}

	var discovered []daemon.MuxScriptInfo
	if includeDiscovered {
		for _, d := range config.DiscoverProjectScripts(wsRoot) {
			if seen[d.Name] {
				continue
			}
			seen[d.Name] = true
			discovered = append(discovered, daemon.MuxScriptInfo{
				Name:        d.Name,
				Cmd:         strings.TrimSpace(d.Script.Cmd),
				CWD:         strings.TrimSpace(d.Script.CWD),
				Mode:        d.Script.EffectiveMode(),
				Title:       d.Script.EffectiveTitle(d.Name),
				Description: strings.TrimSpace(d.Description),
				Source:      d.Source,
				Trusted:     wsTrusted,
			})
		}
	}

	all := make([]daemon.MuxScriptInfo, 0, len(configured)+len(discovered))
	all = append(all, configured...)
	all = append(all, discovered...)
	return daemon.MuxScriptsResponse{
		WorkspaceRef:     wsRef,
		WorkspaceID:      wsID,
		WorkspaceRoot:    wsRoot,
		WorkspaceTrusted: wsTrusted,
		Scripts:          all,
	}, nil
}

// RunProjectScript executes a named project script in the target workspace
// (supporting once, service, and popup execution modes).
func (m *WorkspaceManager) RunProjectScript(ctx context.Context, req daemon.MuxRunScriptRequest) (daemon.MuxRunScriptResponse, error) {
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return daemon.MuxRunScriptResponse{}, invalidControl("script name is required")
	}
	allowDiscovered := true
	if req.AllowDiscovered != nil {
		allowDiscovered = *req.AllowDiscovered
	}
	listed, err := m.ListProjectScripts(req.Workspace, allowDiscovered)
	if err != nil {
		return daemon.MuxRunScriptResponse{}, err
	}

	var chosen *daemon.MuxScriptInfo
	for i := range listed.Scripts {
		if listed.Scripts[i].Name == name {
			chosen = &listed.Scripts[i]
			break
		}
	}
	if chosen == nil {
		for i := range listed.Scripts {
			if strings.EqualFold(listed.Scripts[i].Name, name) {
				chosen = &listed.Scripts[i]
				break
			}
		}
	}
	if chosen == nil {
		return daemon.MuxRunScriptResponse{}, notFoundControl(fmt.Sprintf("project script %q not found in workspace %s", name, listed.WorkspaceRef))
	}
	if !chosen.Trusted && !req.AllowUntrustedRun {
		return daemon.MuxRunScriptResponse{}, invalidControl(fmt.Sprintf("script %q (%s) is in an untrusted workspace; trust workspace in Settings or pass --allow-untrusted", chosen.Name, chosen.Source))
	}

	runDir := listed.WorkspaceRoot
	if chosen.CWD != "" {
		cand := chosen.CWD
		if !filepath.IsAbs(cand) {
			cand = filepath.Join(listed.WorkspaceRoot, cand)
		}
		cand = filepath.Clean(cand)
		st, statErr := os.Stat(cand)
		if statErr != nil || !st.IsDir() {
			return daemon.MuxRunScriptResponse{}, invalidControl(fmt.Sprintf("script %q invalid cwd %q", chosen.Name, chosen.CWD))
		}
		runDir = cand
	}

	extraEnv := formatSortedEnvSlice(chosen.Env)
	mode := chosen.Mode
	if req.Popup {
		mode = config.ScriptModePopup
	}

	// 1. Popup execution mode.
	if mode == config.ScriptModePopup {
		closeOnExit := false
		fp, err := m.OpenOrTogglePopup(PopupOptions{
			WorkspaceID: listed.WorkspaceID,
			Cmd:         chosen.Cmd,
			Dir:         runDir,
			Title:       chosen.Title,
			CloseOnExit: &closeOnExit,
			ExtraEnv:    extraEnv,
		})
		if err != nil {
			return daemon.MuxRunScriptResponse{}, invalidControl(err.Error())
		}
		resp := daemon.MuxRunScriptResponse{
			OK:           true,
			WorkspaceRef: listed.WorkspaceRef,
			WorkspaceID:  listed.WorkspaceID,
			Script:       *chosen,
			Popup:        true,
		}
		if fp != nil && fp.Pane != nil {
			resp.PaneID = fp.Pane.ID
			resp.PaneUID = fp.Pane.UID
		}
		return resp, nil
	}

	// 2. Stateless headless wait mode (`dodo mux run-script test --wait` without `--in-pane`).
	if req.Wait && !req.InPane && mode == config.ScriptModeOnce {
		m.mu.RLock()
		ws := m.workspaceByIDLocked(listed.WorkspaceID)
		paneID := 0
		if ws != nil {
			paneID = ws.ActivePaneID
		}
		muxEnv := m.paneMuxEnvLocked(listed.WorkspaceID, paneID)
		m.mu.RUnlock()

		timeout := time.Duration(req.TimeoutMs) * time.Millisecond
		if timeout <= 0 {
			timeout = 5 * time.Minute
		}
		start := time.Now()
		host := agent.NewLocalHostEnvWithBackend(runDir, false, true, m.backend)
		host.ExtraEnv = append(muxEnv, extraEnv...)
		res, runErr := host.RunHostCommand(ctx, agent.CommandRequest{
			Command: chosen.Cmd,
			CWD:     runDir,
			Timeout: timeout,
		}, nil)
		if runErr != nil {
			if errors.Is(runErr, context.DeadlineExceeded) {
				return daemon.MuxRunScriptResponse{}, &daemon.ControlError{
					Code:    daemon.CodeControlTimeout,
					Message: fmt.Sprintf("script %q timed out", chosen.Name),
				}
			}
			return daemon.MuxRunScriptResponse{}, invalidControl(runErr.Error())
		}
		ec := res.ExitCode
		return daemon.MuxRunScriptResponse{
			OK:           ec == 0,
			WorkspaceRef: listed.WorkspaceRef,
			WorkspaceID:  listed.WorkspaceID,
			Script:       *chosen,
			ExitCode:     &ec,
			Output:       res.Output,
			ElapsedMs:    time.Since(start).Milliseconds(),
		}, nil
	}

	// 3. Managed terminal pane execution (service reuse or interactive once-in-pane).
	m.mu.Lock()
	ws := m.workspaceByIDLocked(listed.WorkspaceID)
	if ws == nil {
		m.mu.Unlock()
		return daemon.MuxRunScriptResponse{}, notFoundControl("workspace not found")
	}

	var existing *Pane
	for _, tab := range ws.tabs {
		for _, id := range tab.allPaneIDs() {
			p := ws.Panes[id]
			if p == nil || p.Kind != PaneTerminal {
				continue
			}
			if strings.EqualFold(strings.TrimSpace(p.CustomTitle), chosen.Title) {
				existing = p
				break
			}
		}
		if existing != nil {
			break
		}
	}

	var targetPane *Pane
	reused := false
	var oldTerms []*TerminalTab

	if existing != nil {
		activeTerm := existing.ActiveTerminal()
		alive := activeTerm != nil && !activeTerm.IsExited()
		if mode == config.ScriptModeService && alive && !req.Restart {
			m.focusPaneLocked(ws, existing)
			targetPane = existing
			reused = true
		} else {
			// Replace/restart the terminal session in the existing script pane.
			oldTerms = append([]*TerminalTab(nil), existing.Terms...)
			existing.Terms = nil
			existing.ActiveTab = 0
			m.spawnTerminalTabWithOptsLocked(ws, existing, terminalSpawnOpts{
				Dir:      runDir,
				Title:    chosen.Title,
				Cmd:      chosen.Cmd,
				ExtraEnv: extraEnv,
			})
			existing.CustomTitle = chosen.Title
			m.focusPaneLocked(ws, existing)
			targetPane = existing
			reused = true
		}
	} else {
		anchor := ws.ActivePane()
		if anchor == nil {
			targetPane = m.newWorkspaceTabLocked(ws, PaneTerminal)
			// Re-spawn inside new pane with script options.
			oldTerms = append([]*TerminalTab(nil), targetPane.Terms...)
			targetPane.Terms = nil
			targetPane.ActiveTab = 0
			m.spawnTerminalTabWithOptsLocked(ws, targetPane, terminalSpawnOpts{
				Dir:      runDir,
				Title:    chosen.Title,
				Cmd:      chosen.Cmd,
				ExtraEnv: extraEnv,
			})
			targetPane.CustomTitle = chosen.Title
		} else {
			axis := SplitVertical
			if anchor.Kind == PaneAgent {
				axis = SplitHorizontal
			}
			targetPane = m.splitPaneWithOptsLocked(ws, anchor, axis, PaneTerminal, 0.45, false, terminalSpawnOpts{
				Dir:      runDir,
				Title:    chosen.Title,
				Cmd:      chosen.Cmd,
				ExtraEnv: extraEnv,
			})
			targetPane.CustomTitle = chosen.Title
		}
		m.focusPaneLocked(ws, targetPane)
	}

	paneID := targetPane.ID
	paneRef := targetPane.ScopeRef(ws.ID)
	paneUID := targetPane.UID
	m.mu.Unlock()

	for _, ot := range oldTerms {
		if sess := ot.ActiveSession(); sess != nil {
			sess.Close()
		}
	}
	m.publishEvent(daemon.MuxEvent{
		Type:        "script.started",
		WorkspaceID: listed.WorkspaceID,
		PaneID:      paneID,
		PaneRef:     paneRef,
		PaneUID:     paneUID,
		Detail:      chosen.Name,
	})
	m.emitChange()

	resp := daemon.MuxRunScriptResponse{
		OK:           true,
		WorkspaceRef: listed.WorkspaceRef,
		WorkspaceID:  listed.WorkspaceID,
		PaneRef:      paneRef,
		PaneUID:      paneUID,
		PaneID:       paneID,
		Script:       *chosen,
		Reused:       reused,
	}

	if req.Wait {
		wres, werr := m.muxWait(ctx, daemon.MuxWaitRequest{
			Target:         paneRef,
			Idle:           true,
			Exit:           true,
			TimeoutMs:      req.TimeoutMs,
			Capture:        true,
			AfterSend:      true,
			WaitForCommand: !reused || req.Restart,
		})
		if werr != nil {
			return resp, werr
		}
		if wres.Capture != nil {
			resp.Output = wres.Capture.Text
			if wres.Capture.LastExitCode != nil {
				ec := *wres.Capture.LastExitCode
				resp.ExitCode = &ec
				resp.OK = ec == 0
			}
		}
		resp.ElapsedMs = wres.ElapsedMs
	}
	return resp, nil
}

func formatSortedEnvSlice(env map[string]string) []string {
	if len(env) == 0 {
		return nil
	}
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+env[k])
	}
	return out
}

func (m *WorkspaceManager) muxScripts(req daemon.MuxScriptsRequest) (daemon.MuxScriptsResponse, error) {
	inc := true
	if req.IncludeDiscovered != nil {
		inc = *req.IncludeDiscovered
	}
	return m.ListProjectScripts(req.Workspace, inc)
}

func (m *WorkspaceManager) muxRunScript(ctx context.Context, req daemon.MuxRunScriptRequest) (daemon.MuxRunScriptResponse, error) {
	return m.RunProjectScript(ctx, req)
}
