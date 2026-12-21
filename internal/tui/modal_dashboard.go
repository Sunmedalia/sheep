package tui

import (
	"context"
	"fmt"
	"strings"

	"dodo/internal/daemon"
)

// openWorktreeDashboardModal displays a cross-worktree overview modal combining
// Git status (dirty, ahead/behind, conflicts), aggregated Agent/blocked state,
// pending Diff counts, and live listening TCP ports.
func (a *App) openWorktreeDashboardModal() {
	m := &Modal{
		Title:       "Workspaces & Worktrees Overview",
		Placeholder: "Filter workspaces by ref, title, branch, state, or port…",
		Hint:        "Enter focuses workspace (or its blocked pane) · Esc closes",
		Filterable:  true,
		mouseSelect: true,
		Loading:     true,
	}
	a.openModal(m)

	a.spawnBG(func(bgCtx context.Context) {
		incPorts := true
		res, err := a.mgr.WorkspacePSOverview(bgCtx, daemon.MuxPSRequest{
			IncludePorts: &incPorts,
			NoCache:      true,
		})
		if bgCtx.Err() != nil {
			return
		}
		a.Post(func() {
			if a.modal != m {
				return
			}
			m.Loading = false
			if err != nil {
				a.Toast("Overview error: " + err.Error())
				a.closeModalOrBack()
				return
			}
			items := make([]ModalItem, 0, len(res.Workspaces))
			for _, ws := range res.Workspaces {
				ws := ws
				lbl := fmt.Sprintf("%s %s", ws.Ref, ws.Title)
				if ws.Active {
					lbl += " *"
				}
				var badgeParts []string
				switch ws.AgentState {
				case "blocked":
					if ws.BlockSource != "" {
						badgeParts = append(badgeParts, fmt.Sprintf("⚠ blocked(%s)", ws.BlockSource))
					} else {
						badgeParts = append(badgeParts, "⚠ blocked")
					}
				case "error":
					badgeParts = append(badgeParts, "✕ error")
				case "running":
					badgeParts = append(badgeParts, fmt.Sprintf("⠋ %d running", max(1, ws.RunningAgents)))
				default:
					badgeParts = append(badgeParts, "● idle")
				}
				if len(ws.Ports) > 0 {
					ps := make([]string, 0, len(ws.Ports))
					for _, pt := range ws.Ports {
						ps = append(ps, fmt.Sprintf(":%d", pt.Port))
					}
					badgeParts = append(badgeParts, strings.Join(ps, ","))
				}

				var detailParts []string
				if ws.Branch != "" {
					b := "⎇ " + ws.Branch
					if ws.Ahead > 0 || ws.Behind > 0 {
						b += fmt.Sprintf(" ↑%d ↓%d", ws.Ahead, ws.Behind)
					}
					detailParts = append(detailParts, b)
				}
				if ws.Dirty {
					detailParts = append(detailParts, fmt.Sprintf("±%d dirty", ws.DirtyFiles))
				}
				if ws.MergeConflicts {
					detailParts = append(detailParts, "!conflict")
				}
				if ws.PendingReviews > 0 {
					detailParts = append(detailParts, fmt.Sprintf("Δ%d review", ws.PendingReviews))
				}
				if ws.SetupState != "" && ws.SetupState != "ok" {
					detailParts = append(detailParts, "setup:"+ws.SetupState)
				}
				if ws.BlockSummary != "" {
					detailParts = append(detailParts, ws.BlockSummary)
				} else if ws.Worktree {
					detailParts = append(detailParts, ws.Root)
				}

				items = append(items, ModalItem{
					Label:  lbl,
					Detail: strings.Join(detailParts, " · "),
					Badge:  strings.Join(badgeParts, " · "),
					Value:  ws.Ref,
					Active: ws.Active,
					Action: func() {
						a.switchWorkspaceByID(ws.ID)
						if ws.BlockedPaneRef != "" {
							_, _, _, _ = a.mgr.JumpToPendingPermissionIn(!a.viewOverride)
						}
						a.SyncFocusWithActivePane()
					},
				})
			}
			m.Items = items
			m.refilter()
		})
	})
}
