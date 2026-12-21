package tui

import (
	"context"
	"fmt"
	"strings"

	"dodo/internal/agent/harness"
	"dodo/internal/config"
	"dodo/internal/core"
)

func (a *App) activeAgent() *core.AgentController {
	vs := a.currentView()
	if vs.WS == nil {
		return nil
	}
	if p := vs.ActivePane; p != nil && p.Agent != nil {
		return p.Agent
	}
	return vs.WS.PrimaryAgent()
}

func boolBadge(v bool) string {
	if v {
		return "ON"
	}
	return "OFF"
}

func (a *App) applyVerifyPreference(ag *core.AgentController, policy string) bool {
	norm, ok := config.NormalizeAutoVerify(policy)
	if !ok || norm == "" {
		a.Toast(fmt.Sprintf("Invalid verify policy %q (expected off|on_failure|always)", policy))
		return false
	}
	if err := a.persistNativeConfig(func(na *config.NativeAgentConfig) error {
		na.AutoVerify = norm
		return nil
	}); err != nil {
		a.Toast("Save verify policy failed: " + err.Error())
		return false
	}
	effective := a.cfg.NativeAgent.EffectiveAutoVerify()
	if ag != nil {
		_ = ag.SetAutoVerify(norm)
	}
	if effective != norm {
		if ag != nil {
			a.Toast(fmt.Sprintf("Post-Edit Verification: %s for session (project/env config keeps %s)", norm, effective))
		} else {
			a.Toast(fmt.Sprintf("Saved global verify=%s, but project/env config overrides to %s", norm, effective))
		}
		return true
	}
	a.Toast("Post-Edit Verification: " + norm)
	return true
}

func (a *App) openVerifyPolicyModal(ag *core.AgentController) {
	cur := a.cfg.NativeAgent.EffectiveAutoVerify()
	if ag != nil {
		cur = ag.AutoVerify()
	}
	choices := []struct {
		id, label, desc string
	}{
		{"on_failure", "on_failure", "Skip extra verify turn; remind once only if a check failed"},
		{"off", "off", "Disable post-edit verification reminders and unverified badge"},
		{"always", "always", "Remind to run a check after edits in recognized projects"},
	}
	items := make([]ModalItem, 0, len(choices))
	selected := 0
	for i, c := range choices {
		if c.id == cur {
			selected = i
		}
		val := c.id
		items = append(items, ModalItem{
			Label:  c.label,
			Detail: c.desc,
			Active: c.id == cur,
			Action: func() {
				a.applyVerifyPreference(ag, val)
			},
		})
	}
	a.openModal(&Modal{
		Title:       "Post-Edit Verification",
		Placeholder: "Select verification policy…",
		Hint:        "* Current · Enter applies live & saves to config",
		Items:       items,
		Selected:    selected,
		mouseSelect: true,
	})
}

func (a *App) applyEffortPreference(ag *core.AgentController, effort string) bool {
	norm, ok := config.NormalizeReasoningEffort(effort)
	if !ok {
		a.Toast(fmt.Sprintf("Invalid effort %q (expected off|low|medium|high|max)", effort))
		return false
	}
	if err := a.persistNativeConfig(func(na *config.NativeAgentConfig) error {
		na.ReasoningEffort = norm
		return nil
	}); err != nil {
		a.Toast("Save effort failed: " + err.Error())
		return false
	}
	if ag != nil {
		_ = ag.SetReasoningEffort(norm)
	}
	lbl := norm
	if lbl == "" {
		lbl = "default"
	}
	a.Toast("Reasoning effort: " + lbl)
	return true
}

func (a *App) applyThinkingDisplayPreference(ag *core.AgentController, mode string) bool {
	mode = strings.ToLower(strings.TrimSpace(mode))
	switch mode {
	case "stream":
		mode = config.ThinkingDisplayStreamCollapse
	case "expand":
		mode = config.ThinkingDisplayExpanded
	case "collapse":
		mode = config.ThinkingDisplayCollapsed
	case "hide", "off":
		mode = config.ThinkingDisplayHidden
	}
	if !config.ValidThinkingDisplay(mode) {
		a.Toast(fmt.Sprintf("Invalid thinking display %q (stream_collapse|expanded|collapsed|hidden)", mode))
		return false
	}
	if mode == "" {
		mode = config.ThinkingDisplayStreamCollapse
	}
	if err := a.persistNativeConfig(func(na *config.NativeAgentConfig) error {
		na.UI.ThinkingDisplay = mode
		return nil
	}); err != nil {
		a.Toast("Save failed: " + err.Error())
		return false
	}
	if ag != nil {
		if err := ag.SetThinkingDisplay(mode); err != nil {
			a.Toast(err.Error())
			return false
		}
	}
	a.Toast("Thinking display: " + mode)
	return true
}

func (a *App) openEffortPickerModal() {
	a.openEffortPicker(nil)
}

func (a *App) openEffortDropdown(anchor core.Rect) {
	a.openEffortPicker(&anchor)
}

func (a *App) openEffortPicker(anchor *core.Rect) {
	choices, selected := a.buildEffortChoices(a.activeAgent())
	items := make([]ModalItem, 0, len(choices))
	for _, c := range choices {
		items = append(items, c.toModalItem())
	}
	title := "Reasoning Effort"
	if anchor != nil {
		title = "Effort"
	}
	a.openModal(&Modal{
		Title:       title,
		Placeholder: "Select effort level…",
		Hint:        "* Current · Enter applies live & saves to config",
		Items:       items,
		Selected:    selected,
		Dropdown:    anchor != nil,
		Anchor:      anchor,
		mouseSelect: true,
	})
}

func (a *App) openModeDropdown(ag *core.AgentController, anchor *core.Rect) {
	if ag == nil {
		ag = a.activeAgent()
	}
	if ag == nil {
		return
	}
	choices, selected := a.buildModeChoices(ag, false)
	items := make([]ModalItem, 0, len(choices))
	for _, c := range choices {
		items = append(items, c.toModalItem())
	}
	title := "Mode"
	if anchor == nil {
		title = "Select Agent Mode"
	}
	a.openModal(&Modal{
		Title:       title,
		Placeholder: "Select mode…",
		Hint:        "* Current · Tab cycles modes · Esc closes",
		Items:       items,
		Selected:    selected,
		Dropdown:    anchor != nil,
		Anchor:      anchor,
		mouseSelect: true,
	})
}

func (a *App) openThinkingDisplayModal() {
	choices, selected := a.buildThinkingDisplayChoices(a.activeAgent())
	items := make([]ModalItem, 0, len(choices))
	for _, c := range choices {
		items = append(items, c.toModalItem())
	}
	a.openModal(&Modal{
		Title:       "Thinking Chain Display",
		Placeholder: "Select thinking display mode…",
		Hint:        "* Current · Ctrl+O toggles latest · t toggles all in browse mode",
		Items:       items,
		Selected:    selected,
		mouseSelect: true,
	})
}

func (a *App) enabledProviderIDs() []string {
	var out []string
	for _, pid := range config.SortedProviderIDs(a.cfg.NativeAgent.Providers) {
		if !a.cfg.NativeAgent.Providers[pid].Disabled {
			out = append(out, pid)
		}
	}
	return out
}

// openAddModelProviderPicker lets the user select which configured provider to add
// models to (or jump straight to adding a new provider).
func (a *App) openAddModelProviderPicker(preferredPID string) {
	providers := a.cfg.NativeAgent.Providers
	items := make([]ModalItem, 0, len(providers)+1)
	selected := 0
	for _, pid := range config.SortedProviderIDs(providers) {
		pID := pid
		pc := providers[pid]
		if pc.Disabled {
			continue
		}
		if pID == preferredPID {
			selected = len(items)
		}
		_, keySrc := config.ResolveProviderAPIKey(pID, pc, a.cfg.AgentSecrets)
		badge := pc.Kind
		if keySrc != "" {
			badge = keySrc
		} else if config.ProviderIsLocal(pc) {
			badge = "local"
		}
		detail := pc.EffectiveName(pID)
		if strings.TrimSpace(pc.BaseURL) != "" {
			detail += a.dotSep() + pc.BaseURL
		}
		items = append(items, ModalItem{
			Label:  pID,
			Detail: detail,
			Badge:  badge,
			Action: func() {
				a.openAddModelConfigPane(pID)
			},
		})
	}
	items = append(items, ModalItem{
		Label:  "+ Add Provider…",
		Detail: "Set protocol, endpoint and credentials",
		Badge:  "New",
		Action: func() {
			a.openNewProviderConfigPane()
		},
	})
	a.openModal(&Modal{
		Title:       "Select Provider",
		Placeholder: "Filter providers…",
		Hint:        "Choose a configured provider, or add a new provider",
		Filterable:  true,
		Selected:    selected,
		mouseSelect: true,
		Items:       items,
	})
}

func (a *App) resumeSessionAsync(ag *core.AgentController, sid string) {
	if ag == nil || strings.TrimSpace(sid) == "" {
		return
	}
	a.resumeSeq++
	seq := a.resumeSeq
	a.Toast("Resuming session " + sid + a.ellipsis())
	a.spawnBG(func(bgCtx context.Context) {
		err := ag.ResumeSession(sid)
		if bgCtx.Err() != nil {
			return
		}
		a.Post(func() {
			if a.resumeSeq != seq {
				return
			}
			if err != nil {
				a.Toast(err.Error())
				return
			}
			a.Toast("Resumed session " + sid)
		})
	})
}

func (a *App) resumeLatestSessionAsync(ag *core.AgentController) {
	if ag == nil {
		return
	}
	a.resumeSeq++
	seq := a.resumeSeq
	a.Toast("Resuming latest session" + a.ellipsis())
	a.spawnBG(func(bgCtx context.Context) {
		sid, err := ag.ResumeLatestSession()
		if bgCtx.Err() != nil {
			return
		}
		a.Post(func() {
			if a.resumeSeq != seq {
				return
			}
			if err != nil {
				a.Toast(err.Error())
				return
			}
			a.Toast("Resumed session " + sid)
		})
	})
}

func (a *App) openSessionsModal() {
	ag := a.activeAgent()
	if ag == nil {
		return
	}
	curSID := ag.SessionID()
	loadingModal := &Modal{
		Title:       "Resume Saved Session",
		Placeholder: "Filter sessions" + a.ellipsis(),
		Hint:        "Loading saved sessions" + a.ellipsis() + a.dotSep() + "Esc cancel",
		Filterable:  true,
		Loading:     true,
		mouseSelect: true,
	}
	a.openModal(loadingModal)
	a.spawnBG(func(bgCtx context.Context) {
		sessions, err := ag.ListSessions(30)
		if bgCtx.Err() != nil {
			return
		}
		a.Post(func() {
			if a.modal != loadingModal {
				return
			}
			loadingModal.Loading = false
			if err != nil {
				a.closeModalOrBack()
				a.Toast("List sessions failed: " + err.Error())
				return
			}
			if len(sessions) == 0 {
				a.closeModalOrBack()
				a.Toast("No saved Native Agent sessions in this workspace")
				return
			}
			items := make([]ModalItem, 0, len(sessions)+1)
			items = append(items, ModalItem{
				Label:  "Search Across All Transcripts (Full-Text)…",
				Detail: "Search message bodies, tool calls, and outputs across saved sessions",
				Badge:  "search",
				Action: a.openSessionSearchModal,
			})
			for _, s := range sessions {
				sid := s.SessionID
				title := s.Title
				if title == "" {
					title = s.PreviewSnippet
				}
				if title == "" {
					title = sid
				}
				badge := s.Mode
				active := sid == curSID && curSID != ""
				if active {
					title = "* " + title
					badge = "current"
				}
				detail := fmt.Sprintf("%s%s%d msg(s)%s%s", s.UpdatedAt.Local().Format("01-02 15:04"), a.dotSep(), s.MessageCount, a.dotSep(), s.Model)
				items = append(items, ModalItem{
					Label:  a.fit(title, 48),
					Detail: detail,
					Badge:  badge,
					Active: active,
					Action: func() {
						a.resumeSessionAsync(ag, sid)
					},
				})
			}
			loadingModal.Items = items
			loadingModal.Hint = "Enter resumes conversation history" + a.dotSep() + "Esc cancel"
			loadingModal.refilter()
		})
	})
}

func (a *App) openSessionSearchModal() {
	ag := a.activeAgent()
	if ag == nil {
		a.Toast("No active agent pane")
		return
	}
	a.openModal(&Modal{
		Title:       "Search Agent Sessions (Full-Text)",
		Placeholder: "Enter search query across saved session transcripts…",
		Hint:        "Enter searches transcripts in this workspace · Esc cancel",
		OnSubmit: func(query string) {
			query = strings.TrimSpace(query)
			if query == "" {
				return
			}
			resultsModal := &Modal{
				Title:       fmt.Sprintf("Session Matches: %q", query),
				Placeholder: "Filter matches…",
				Hint:        "Searching saved sessions… · Esc cancel",
				Filterable:  true,
				Loading:     true,
				mouseSelect: true,
			}
			a.openModal(resultsModal)
			a.spawnBG(func(bgCtx context.Context) {
				hits, err := ag.SearchSessions(harness.SessionSearchOptions{
					Query: query,
					Limit: 40,
				})
				if bgCtx.Err() != nil {
					return
				}
				a.Post(func() {
					if a.modal != resultsModal {
						return
					}
					resultsModal.Loading = false
					if err != nil {
						a.closeModalOrBack()
						a.Toast("Session search failed: " + err.Error())
						return
					}
					if len(hits) == 0 {
						a.closeModalOrBack()
						a.Toast(fmt.Sprintf("No saved sessions matched %q", query))
						return
					}
					items := make([]ModalItem, 0, len(hits))
					for _, h := range hits {
						h := h
						role := h.MatchedRole
						if h.MatchedTool != "" {
							role += ":" + h.MatchedTool
						}
						badge := fmt.Sprintf("%s · %d hit(s)", role, h.MatchCount)
						detail := h.Snippet
						if !h.UpdatedAt.IsZero() {
							detail = h.UpdatedAt.Local().Format("01-02 15:04") + a.dotSep() + detail
						}
						items = append(items, ModalItem{
							Label:  a.fit(h.Title, 48),
							Detail: detail,
							Badge:  badge,
							Value:  h.SessionID,
							Action: func() {
								a.resumeSessionAsync(ag, h.SessionID)
							},
						})
					}
					resultsModal.Items = items
					resultsModal.Hint = "Enter resumes matching session" + a.dotSep() + "Esc cancel"
					resultsModal.refilter()
				})
			})
		},
	})
}

func (a *App) executeRewindPointAsync(ag *core.AgentController, pt core.RewindPoint, restoreFiles bool) {
	if ag == nil {
		return
	}
	originClientID := a.activeClientID
	independent := a.viewOverride || a.isIndependentMultiClient()
	a.spawnBG(func(bgCtx context.Context) {
		msg, err := ag.RewindToPoint(bgCtx, pt, restoreFiles)
		if bgCtx.Err() != nil {
			return
		}
		a.Post(func() {
			apply := func() {
				if err != nil {
					a.Toast(err.Error())
					return
				}
				// Restore the rewound turn's prompt into the composer so the user
				// can immediately edit and resend it (Claude Code Esc-Esc workflow).
				if p := a.currentPane(); p != nil && p.Agent == ag {
					v := a.agentView(p.ID)
					v.scrollLines = 0
					if strings.TrimSpace(pt.Prompt) != "" {
						v.recordUndo(editKindOther)
						v.input = []rune(pt.Prompt)
						v.cursor = len(v.input)
						v.desiredCol = -1
						v.inputScrollManual = false
						v.pastedChunks = nil
						v.dismissPastePreview()
					}
					a.focus = FocusAgentInput
				}
				a.Toast(msg)
			}
			if independent && a.mirror != nil && originClientID != 0 {
				if c := a.mirror.find(originClientID); c != nil {
					a.withClientView(c, apply)
					return
				}
			}
			apply()
		})
	})
}

// openRewindModal opens the interactive rewind point picker (triggered by
// double-Esc in the Agent pane, /rewind, or the Command Palette).
func (a *App) openRewindModal(ag *core.AgentController) {
	if ag == nil {
		ag = a.activeAgent()
	}
	if ag == nil {
		a.Toast("No active agent session")
		return
	}
	if ag.Snapshot().TurnActive {
		a.Toast("Wait for the active turn to finish before rewinding")
		return
	}
	pts := ag.ListRewindPoints()
	if len(pts) == 0 {
		a.Toast("No conversation turns or checkpoints to rewind")
		return
	}
	items := make([]ModalItem, 0, len(pts))
	for i, pt := range pts {
		point := pt
		promptLine := strings.ReplaceAll(strings.TrimSpace(point.Prompt), "\n", " ")
		if promptLine == "" {
			promptLine = point.ID
		}
		label := fmt.Sprintf("%d. %s", i+1, a.fit(promptLine, 46))
		ts := ""
		if !point.CreatedAt.IsZero() {
			ts = point.CreatedAt.Local().Format("15:04:05")
		}
		badge := "chat"
		detail := "conversation only"
		if point.CheckpointID != "" && point.FilesCount > 0 {
			badge = fmt.Sprintf("%df", point.FilesCount)
			previewFiles := point.Files
			if len(previewFiles) > 3 {
				previewFiles = previewFiles[:3]
			}
			detail = fmt.Sprintf("%d file(s): %s", point.FilesCount, strings.Join(previewFiles, ", "))
			if point.FilesCount > 3 {
				detail += "…"
			}
		}
		if ts != "" {
			detail = ts + a.dotSep() + detail
		}
		items = append(items, ModalItem{
			Label:  label,
			Detail: detail,
			Badge:  badge,
			Action: func() {
				if point.CheckpointID != "" && point.FilesCount > 0 {
					a.openModal(&Modal{
						Title: "Rewind Options",
						Hint:  "Choose what to restore before this turn" + a.dotSep() + "Esc back",
						Items: []ModalItem{
							{
								Label:  "Restore code and conversation",
								Detail: fmt.Sprintf("Revert %d modified file(s) and roll back conversation", point.FilesCount),
								Badge:  "files+chat",
								Action: func() {
									a.executeRewindPointAsync(ag, point, true)
								},
							},
							{
								Label:  "Restore conversation only",
								Detail: "Roll back conversation branch while keeping file edits on disk",
								Badge:  "chat only",
								Action: func() {
									a.executeRewindPointAsync(ag, point, false)
								},
							},
						},
						mouseSelect: true,
					})
					return
				}
				a.executeRewindPointAsync(ag, point, false)
			},
		})
	}
	a.openModal(&Modal{
		Title:       "Rewind Conversation & Checkpoints",
		Placeholder: "Filter turns or checkpoints" + a.ellipsis(),
		Hint:        "Enter selects rewind point" + a.dotSep() + "Esc cancel",
		Filterable:  true,
		mouseSelect: true,
		Items:       items,
	})
}
