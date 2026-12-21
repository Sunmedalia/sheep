package tui

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/group"
	o "dodo/internal/orchestration"
)

func (a *App) openGroupAddMemberModal(groupID string) {
	if a.mgr == nil || strings.TrimSpace(groupID) == "" {
		return
	}
	m := &Modal{mouseSelect: true,
		Title:       "Add Agent to Group",
		Filterable:  true,
		Loading:     true,
		Wide:        true,
		Placeholder: "Search running panes or recognized agents…",
		Hint:        "Enter configure & add   Esc cancel",
	}
	a.openModal(m)
	post := a.groupModalPost()
	a.spawnBG(func(ctx context.Context) {
		cands, err := a.mgr.ListGroupCandidates(groupID)
		post(func() {
			if a.modal != m {
				return
			}
			m.Loading = false
			if err != nil {
				m.BodyLines = []string{err.Error()}
				return
			}
			var items []ModalItem
			for _, c := range cands {
				cand := c
				label := cand.DisplayName
				detailParts := []string{}
				badge := ""
				switch cand.Kind {
				case "running_pane":
					label = fmt.Sprintf("Attach · %s", cand.DisplayName)
					detailParts = append(detailParts, cand.PaneRef, cand.WorkspaceTitle)
					if cand.State != "" {
						detailParts = append(detailParts, cand.State)
					}
					badge = "attach"
				case "native":
					label = "Launch · Dodo (Built-in)"
					detailParts = append(detailParts, "native agent")
					badge = "hooked"
				case "installed_cli":
					label = fmt.Sprintf("Launch · %s", cand.DisplayName)
					detailParts = append(detailParts, cand.AgentID)
					if cand.Hooked {
						badge = "hooked"
					} else if cand.SupportsHook {
						badge = "unhooked"
					} else {
						badge = "pty"
					}
				}
				if cand.Unavailable != "" {
					badge = "unavailable"
					detailParts = append([]string{cand.Unavailable}, detailParts...)
				}
				if cand.AlreadyInGroup != "" {
					detailParts = append(detailParts, "joined as @"+cand.AlreadyInGroup)
				}
				items = append(items, ModalItem{
					Label:  label,
					Detail: strings.Join(detailParts, a.dotSep()),
					Badge:  badge,
					Value:  cand.AgentID + " " + cand.DisplayName + " " + cand.PaneRef,
					Action: func() {
						if cand.Unavailable != "" {
							a.Toast(cand.Unavailable)
							return
						}
						a.openGroupAddMemberForm(groupID, cand)
					},
				})
			}
			if len(items) == 0 {
				m.BodyLines = []string{"No running agent panes or installed CLI agents detected."}
			}
			m.Items = items
			m.refilter()
		})
	})
}

func (a *App) openGroupAddMemberForm(groupID string, cand group.AgentCandidate) {
	fields := []FormField{
		newTextField("alias", "Alias (@handle)", "e.g. claude, reviewer", cand.SuggestedAlias, true),
		newTextField("role", "Role (optional)", "e.g. Security reviewer, Test writer", "", false),
	}
	if cand.Kind != "running_pane" {
		model, efforts := core.GroupLaunchOptions(cand.AgentID)
		if cand.AgentID == config.NativeAgentID {
			options := []string{"Default"}
			for _, m := range a.cfg.NativeAgent.EffectiveModels() {
				if provider, ok := a.cfg.NativeAgent.EffectiveProviderConfig(m.Provider); ok && !provider.Disabled && !m.Disabled {
					options = append(options, m.Provider+"/"+m.ID)
				}
			}
			fields = append(fields, newSelectField("model", "Model", options, 0))
		} else if model {
			fields = append(fields, newTextField("model", "Model", "CLI default (or enter model ID)", "", false))
		}
		if len(efforts) > 0 {
			fields = append(fields, newSelectField("effort", "Reasoning effort", append([]string{"Default"}, efforts...), 0))
		}
		fields = append(fields, newSelectField("worktree", "Workspace", []string{"Shared workspace", "New Git worktree"}, 0))
		if cand.AgentID == "codex" {
			fields = append(fields, codexPrivilegeField("full"))
		}
		fields = append(fields, newToggleField("hidden", "Keep pane hidden (background)", true))
	}
	fm := &FormModal{
		Title:       "Add " + cand.DisplayName,
		Subtitle:    "Click or press Enter to choose   Tab next   Ctrl+S add",
		SubmitLabel: "Add Member",
		Fields:      fields,
		OnSubmit: func(values map[string]string, bools map[string]bool) error {
			alias := group.NormalizeAlias(values["alias"])
			if !group.ValidAlias(alias) {
				return fmt.Errorf("invalid alias %q", values["alias"])
			}
			req := group.AddMemberRequest{
				Group:           groupID,
				Alias:           alias,
				Role:            strings.TrimSpace(values["role"]),
				AutoSuffixAlias: true,
			}
			if cand.Kind == "running_pane" {
				req.Source = group.SourceAttached
				req.Pane = cand.PaneUID
			} else {
				req.Source = group.SourceSpawned
				req.AgentID = cand.AgentID
				req.PrivilegeMode = values["privilegeMode"]
				model := strings.TrimSpace(values["model"])
				if cand.AgentID == config.NativeAgentID {
					if model != "" && model != "Default" {
						req.ProviderOverride, req.ModelOverride, _ = strings.Cut(model, "/")
					}
				} else {
					req.ModelOverride = model
				}
				if values["effort"] != "Default" {
					req.ReasoningEffort = values["effort"]
				}
				if values["worktree"] == "New Git worktree" {
					req.WorktreeMode = group.WorktreeIsolated
				} else {
					req.WorktreeMode = group.WorktreeShared
				}
				hidden := bools["hidden"]
				req.ManagedHidden = &hidden
			}
			post := a.groupModalPost()
			a.Toast("Adding @" + alias + "…")
			a.spawnBG(func(ctx context.Context) {
				mem, err := a.mgr.AddGroupMember(ctx, req)
				post(func() {
					if err != nil {
						a.Toast("Add failed: " + err.Error())
						return
					}
					a.groupList = sidebarGroupList{}
					a.Toast(fmt.Sprintf("Added @%s (%s)", mem.Alias, mem.AgentID))
				})
			})
			return nil
		},
	}
	for i := range fm.Fields {
		f := &fm.Fields[i]
		f.picker = f.Kind == FormFieldSelect || f.Key == "model"
		if f.Key == "model" && f.Kind == FormFieldText {
			f.Options = []string{""}
		}
	}
	if cand.Kind == "running_pane" {
		fm.Subtitle = "Attach to the running session with its current settings"
	}
	a.openFormModal(fm)
	if cand.Kind == "installed_cli" && filepath.IsAbs(cand.BinaryPath) {
		a.loadGroupModels(fm, cand)
	}
}

func (a *App) toggleShowArchivedGroups() {
	a.showArchivedGroups = !a.showArchivedGroups
	a.groupList = sidebarGroupList{}
	if a.showArchivedGroups {
		a.Toast("Showing archived groups")
	} else {
		a.Toast("Hiding archived groups")
	}
}

func (a *App) confirmArchiveGroup(groupID, groupName string) {
	label := groupName
	if label == "" {
		label = groupID
	}
	if !strings.HasPrefix(label, "#") {
		label = "#" + label
	}
	a.openConfirmModal(
		"Archive "+label+"?",
		"Active dispatches will be cancelled. History and members are preserved and can be restored anytime.",
		"Archive",
		func() {
			g, err := a.mgr.ArchiveGroup(groupID)
			if err != nil {
				a.Toast("Archive failed: " + err.Error())
				return
			}
			a.groupList = sidebarGroupList{}
			a.Toast("Archived #" + g.Name)
		},
	)
}

func (a *App) unarchiveGroup(groupID string) {
	g, err := a.mgr.UnarchiveGroup(groupID)
	if err != nil {
		a.Toast("Unarchive failed: " + err.Error())
		return
	}
	a.groupList = sidebarGroupList{}
	a.Toast("Unarchived #" + g.Name)
}

func (a *App) openGroupTopicModal(groupID, groupName string) {
	eng, err := a.mgr.GroupEngine()
	if err != nil {
		a.Toast(err.Error())
		return
	}
	g, err := eng.Store().GetGroup(groupID)
	if err != nil {
		a.Toast(err.Error())
		return
	}
	label := groupName
	if label == "" {
		label = "#" + g.Name
	}
	m := &Modal{
		Title:       "Edit Topic · " + label,
		Input:       g.Topic,
		Placeholder: "Group topic (empty clears topic)…",
		Hint:        "Enter saves · ←/→ edit existing · Esc cancels",
		OnSubmit: func(topic string) {
			updated, err := eng.Store().UpdateGroupTopic(groupID, strings.TrimSpace(topic))
			if err != nil {
				a.Toast("Topic update failed: " + err.Error())
				return
			}
			a.groupList = sidebarGroupList{}
			a.Toast("Updated topic for #" + updated.Name)
		},
	}
	m.textInput.SetValueSelected(g.Topic)
	a.openModal(m)
}

func (a *App) confirmDeleteGroup(groupID, groupName string) {
	label := groupName
	if label == "" {
		label = groupID
	}
	if !strings.HasPrefix(label, "#") {
		label = "#" + label
	}
	a.openConfirmModal(
		"Delete "+label+"?",
		"Active dispatches will be stopped and group history will be permanently deleted.",
		"Delete group",
		func() {
			g, err := a.mgr.DeleteGroup(groupID)
			if err != nil {
				a.Toast("Delete failed: " + err.Error())
				return
			}
			a.groupList = sidebarGroupList{}
			a.Toast("Deleted #" + g.Name)
		},
	)
}

func (a *App) openGroupSidebarMenu(groupID, groupName string, archived bool) {
	a.openGroupSidebarMenuAt(nil, groupID, groupName, archived)
}

func (a *App) openGroupSidebarMenuAt(anchor *core.Rect, groupID, groupName string, archived bool) {
	items := []ModalItem{
		{Label: "Open group", Action: func() { a.openGroupPaneWithID(groupID) }},
		{Label: "Manage members…", Action: func() { a.openGroupMembers(groupID) }},
		{Label: "Edit topic…", Action: func() { a.openGroupTopicModal(groupID, groupName) }},
		{Label: "Group policy…", Action: func() { a.openGroupPolicyModal(groupID) }},
	}
	if archived {
		items = append(items, ModalItem{
			Label:  "Unarchive group",
			Detail: "Restore to active list",
			Action: func() { a.unarchiveGroup(groupID) },
		})
	} else {
		items = append(items, ModalItem{
			Label:  "Archive group…",
			Detail: "Cancel active dispatches and hide from active list",
			Action: func() { a.confirmArchiveGroup(groupID, groupName) },
		})
	}
	toggleLbl := "Show archived groups"
	if a.showArchivedGroups {
		toggleLbl = "Hide archived groups"
	}
	items = append(items,
		ModalItem{
			Label:  toggleLbl,
			Action: func() { a.toggleShowArchivedGroups() },
		},
		ModalItem{
			Label:   "Delete group…",
			warning: true,
			Detail:  "Permanently delete this group and its history",
			Action:  func() { a.confirmDeleteGroup(groupID, groupName) },
		},
	)
	var anchorCopy *core.Rect
	if anchor != nil {
		c := *anchor
		anchorCopy = &c
	}
	a.openModal(&Modal{
		mouseSelect: true,
		Title:       groupName,
		Dropdown:    anchorCopy != nil,
		Anchor:      anchorCopy,
		Items:       items,
		Hint:        "Enter select   Esc cancel",
	})
}

func (a *App) openGroupPresetsModal(paneID int) {
	presets := a.mgr.ListGroupPresets()
	items := make([]ModalItem, 0, len(presets))
	for _, pr := range presets {
		p := pr
		members := make([]string, 0, len(p.Members))
		for _, m := range p.Members {
			lbl := m.Alias
			if lbl == "" {
				lbl = m.Agent
			}
			members = append(members, "@"+lbl)
		}
		detail := p.Description
		if detail == "" {
			detail = p.Topic
		}
		if len(members) > 0 {
			if detail != "" {
				detail += a.dotSep()
			}
			detail += strings.Join(members, ", ")
		}
		badge := p.Source
		if badge == "" {
			badge = "builtin"
		}
		items = append(items, ModalItem{
			Label:  p.ID,
			Detail: detail,
			Badge:  badge,
			Value:  p.ID + " " + detail,
			Action: func() { a.openGroupCreateModalWithPreset(paneID, p.ID) },
		})
	}
	m := &Modal{
		mouseSelect: true,
		Wide:        true,
		Title:       "Group Presets",
		Filterable:  true,
		Items:       items,
		Placeholder: "Choose a preset to create a group…",
		Hint:        "Enter create from preset   Esc cancel",
	}
	if len(items) == 0 {
		m.BodyLines = []string{"No group presets available."}
	}
	a.openModal(m)
}

func (a *App) openGroupSwitcherModal(paneID int) {
	groups, err := a.mgr.ListGroupsWithOptions(a.showArchivedGroups)
	if err != nil {
		a.Toast("Failed to list groups: " + err.Error())
		return
	}
	items := make([]ModalItem, 0, len(groups)+3)
	items = append(items,
		ModalItem{
			Label:  "+ New Group…",
			Detail: "Create a new multi-agent channel (optional preset)",
			Action: func() { a.openGroupCreateModal(paneID) },
		},
		ModalItem{
			Label:  "Presets…",
			Detail: "Create a group from a built-in or configured preset",
			Action: func() { a.openGroupPresetsModal(paneID) },
		},
	)
	toggleLabel := "Show archived groups"
	if a.showArchivedGroups {
		toggleLabel = "Hide archived groups"
	}
	items = append(items, ModalItem{
		Label: toggleLabel,
		Action: func() {
			a.toggleShowArchivedGroups()
			a.openGroupSwitcherModal(paneID)
		},
	})
	for _, grp := range groups {
		g := grp
		badge := fmt.Sprintf("%d members", g.MemberCount)
		if g.Archived {
			badge = "archived"
		} else if g.LoopGuard.Paused {
			badge = "paused"
		}
		var buttons []modalButton
		if g.Archived {
			buttons = append(buttons, modalButton{
				label: "Unarchive",
				action: func() {
					a.unarchiveGroup(g.ID)
					a.openGroupSwitcherModal(paneID)
				},
			})
		} else {
			buttons = append(buttons, modalButton{
				label:  "Archive",
				action: func() { a.confirmArchiveGroup(g.ID, g.Name) },
			})
		}
		items = append(items, ModalItem{
			Label:   "#" + g.Name,
			Detail:  g.Topic,
			Badge:   badge,
			buttons: buttons,
			Value:   g.Name + " " + g.Topic,
			Action: func() {
				a.openGroupPaneWithID(g.ID)
			},
		})
	}
	a.openModal(&Modal{mouseSelect: true,
		Wide:        true,
		Title:       "Agent Groups",
		Filterable:  true,
		Items:       items,
		Placeholder: "Switch group, use a preset, or archive…",
		Hint:        "Enter open   Esc cancel",
	})
}

func (a *App) openGroupCreateModal(paneID int) {
	a.openGroupCreateModalWithPreset(paneID, "")
}

func (a *App) openGroupCreateModalWithPreset(paneID int, initialPreset string) {
	presets := a.mgr.ListGroupPresets()
	presetOpts := make([]string, 0, len(presets)+1)
	presetOpts = append(presetOpts, "None (custom)")
	presetByID := make(map[string]group.PresetInfo, len(presets))
	presetIdx := 0
	for _, p := range presets {
		presetByID[p.ID] = p
		presetOpts = append(presetOpts, p.ID)
		if initialPreset != "" && strings.EqualFold(p.ID, initialPreset) {
			presetIdx = len(presetOpts) - 1
		}
	}

	initTopic := ""
	initHops := "3"
	initModeIdx := 0
	if presetIdx > 0 {
		if p, ok := presetByID[presetOpts[presetIdx]]; ok {
			initTopic = p.Topic
			if p.Policy != nil {
				if p.Policy.MaxAgentHops != nil {
					initHops = strconv.Itoa(*p.Policy.MaxAgentHops)
				}
				if p.Policy.DispatchMode != nil {
					switch strings.ToLower(strings.TrimSpace(*p.Policy.DispatchMode)) {
					case group.DispatchModeSequential:
						initModeIdx = 1
					case group.DispatchModeIndependent:
						initModeIdx = 2
					}
				}
			}
		}
	}

	fm := &FormModal{
		Title:       "Create Agent Group",
		SubmitLabel: "Create",
		Fields: []FormField{
			newTextField("name", "Group Name", "e.g. auth-review", "", true),
			newSelectField("preset", "Preset", presetOpts, presetIdx),
			newTextField("topic", "Topic (optional)", "e.g. Review token middleware", initTopic, false),
			newTextField("hops", "Max Agent Hops", "3", initHops, false),
			newSelectField("mode", "Dispatch Mode", []string{"parallel", "sequential", "independent"}, initModeIdx),
		},
		OnSubmit: func(values map[string]string, _ map[string]bool) error {
			presetID := strings.TrimSpace(values["preset"])
			if presetID == "None (custom)" {
				presetID = ""
			}
			pol := group.DefaultPolicy()
			rawHops := strings.TrimSpace(values["hops"])
			if rawHops != "" {
				n, err := strconv.Atoi(rawHops)
				if err != nil || n < 0 || n > group.MaxAllowedHops {
					return fmt.Errorf("max agent hops must be an integer between 0 and %d", group.MaxAllowedHops)
				}
				pol.MaxAgentHops = n
			}
			pol.DispatchMode = values["mode"]

			if presetID != "" {
				name := strings.TrimSpace(values["name"])
				if !group.ValidGroupName(name) {
					return fmt.Errorf("invalid group name %q (use letters, digits, '.', '_', '-')", values["name"])
				}
				topic := values["topic"]
				patch := group.PolicyPatch{
					MaxAgentHops: &pol.MaxAgentHops,
					DispatchMode: &pol.DispatchMode,
				}
				post := a.groupModalPost()
				a.Toast("Creating group from preset " + presetID + "…")
				a.spawnBG(func(ctx context.Context) {
					res, err := a.mgr.CreateGroupFromPreset(ctx, name, topic, presetID, 0, nil, &patch)
					post(func() {
						if err != nil {
							a.Toast("Create failed: " + err.Error())
							return
						}
						a.groupList = sidebarGroupList{}
						a.openGroupPaneWithID(res.Group.ID)
						if len(res.Skipped) > 0 {
							a.Toast(fmt.Sprintf("Created #%s (%d added, %d skipped)", res.Group.Name, len(res.Added), len(res.Skipped)))
						} else {
							a.Toast(fmt.Sprintf("Created #%s (%d member(s))", res.Group.Name, len(res.Added)))
						}
					})
				})
				return nil
			}

			eng, err := a.mgr.GroupEngine()
			if err != nil {
				return err
			}
			g, err := eng.Store().CreateGroup(values["name"], values["topic"], 0, pol)
			if err != nil {
				return err
			}
			a.groupList = sidebarGroupList{}
			a.openGroupPaneWithID(g.ID)
			a.Toast("Created #" + g.Name)
			return nil
		},
	}
	for i := range fm.Fields {
		if fm.Fields[i].Kind == FormFieldSelect {
			fm.Fields[i].picker = true
		}
	}
	fm.onChange = func(changed *FormField) {
		if changed.Key != "preset" {
			return
		}
		p, hasPreset := presetByID[changed.TextValue()]
		for i := range fm.Fields {
			f := &fm.Fields[i]
			switch f.Key {
			case "topic":
				topic := ""
				if hasPreset {
					topic = p.Topic
				}
				f.input.SetValue(topic)
			case "hops":
				hops := strconv.Itoa(group.DefaultMaxHops)
				if hasPreset && p.Policy != nil && p.Policy.MaxAgentHops != nil {
					hops = strconv.Itoa(*p.Policy.MaxAgentHops)
				}
				f.input.SetValue(hops)
			case "mode":
				idx := 0
				if hasPreset && p.Policy != nil && p.Policy.DispatchMode != nil {
					switch strings.ToLower(strings.TrimSpace(*p.Policy.DispatchMode)) {
					case group.DispatchModeParallel:
						idx = 0
					case group.DispatchModeSequential:
						idx = 1
					case group.DispatchModeIndependent:
						idx = 2
					}
				}
				f.SelectIdx = idx
			}
		}
	}
	a.openFormModal(fm)
}

func (a *App) openGroupPolicyModal(groupID string) {
	eng, err := a.mgr.GroupEngine()
	if err != nil {
		return
	}
	g, err := eng.Store().GetGroup(groupID)
	if err != nil {
		a.Toast(err.Error())
		return
	}
	modeIdx := 0
	if g.Policy.DispatchMode == group.DispatchModeSequential {
		modeIdx = 1
	} else if g.Policy.DispatchMode == group.DispatchModeIndependent {
		modeIdx = 2
	}
	fm := &FormModal{
		Title:       "Group Policy · #" + g.Name,
		SubmitLabel: "Save",
		Fields: []FormField{
			newToggleField("requireMention", "Require @mention to invoke agents", g.Policy.RequireMention),
			newToggleField("allowAgentMentions", "Allow agent handoffs", g.Policy.AllowAgentMentions),
			newToggleField("auto", "Route plain @mentions in explicit replies", g.Policy.AutoAgentMentions),
			newToggleField("broadcast", "Allow agent @all broadcasts", g.Policy.AllowAgentBroadcast),
			newTextField("budget", "Dispatches per round", "12", strconv.Itoa(g.Policy.MaxDispatchesPerRound), true),
			newTextField("parallel", "Concurrent agents", "3", strconv.Itoa(g.Policy.MaxParallelAgents), true),
			newTextField("deadline", "Round deadline (seconds)", "600", strconv.Itoa(g.Policy.RoundTimeoutSec), true),
			newTextField("maxHops", "Max consecutive agent hops", "3", strconv.Itoa(g.Policy.MaxAgentHops), false),
			newSelectField("mode", "Dispatch mode", []string{"parallel", "sequential", "independent"}, modeIdx),
			newTextField("timeout", "Reply timeout (seconds)", "300", strconv.Itoa(g.Policy.ReplyTimeoutSec), false),
		},
		OnSubmit: func(values map[string]string, bools map[string]bool) error {
			pol := g.Policy
			pol.RequireMention = bools["requireMention"]
			pol.AllowAgentMentions = bools["allowAgentMentions"]
			pol.AutoAgentMentions = bools["auto"]
			pol.AllowAgentBroadcast = bools["broadcast"]
			for key, field := range map[string]*int{"budget": &pol.MaxDispatchesPerRound, "parallel": &pol.MaxParallelAgents, "deadline": &pol.RoundTimeoutSec} {
				n, err := strconv.Atoi(values[key])
				if err != nil || n < 1 {
					return fmt.Errorf("%s must be a positive number", key)
				}
				*field = n
			}
			if n, err := strconv.Atoi(strings.TrimSpace(values["maxHops"])); err == nil && n >= 0 {
				pol.MaxAgentHops = n
			}
			pol.DispatchMode = values["mode"]
			if n, err := strconv.Atoi(strings.TrimSpace(values["timeout"])); err == nil && n > 0 {
				pol.ReplyTimeoutSec = n
			}
			if _, err := eng.Store().UpdateGroupPolicy(g.ID, pol); err != nil {
				return err
			}
			a.Toast("Saved policy for #" + g.Name)
			return nil
		},
	}
	a.openFormModal(fm)
}

func (a *App) openGroupMemberMenu(r core.Rect, groupID string, m group.Member) {
	model := strings.TrimSpace(m.EffectiveModel)
	if model == "" {
		model = strings.TrimSpace(m.ModelOverride)
	}
	effort := strings.TrimSpace(m.EffectiveEffort)
	if effort == "" {
		effort = strings.TrimSpace(m.ReasoningEffort)
	}
	body := []string{"Agent: " + m.AgentID}
	if model != "" {
		body = append(body, "Model: "+model)
	}
	if m.PrivilegeMode != "" {
		body = append(body, "Privilege mode (launch): "+m.PrivilegeMode)
	}
	if effort != "" {
		body = append(body, "Reasoning effort: "+effort)
	}
	if role := strings.TrimSpace(m.Role); role != "" {
		body = append(body, "Role: "+role)
	}
	var sessionParts []string
	if m.Source != "" {
		sessionParts = append(sessionParts, m.Source)
	}
	if m.Hidden {
		sessionParts = append(sessionParts, "hidden (background)")
	}
	if m.WorktreeMode == group.WorktreeIsolated {
		sessionParts = append(sessionParts, "worktree")
	}
	if len(sessionParts) > 0 {
		body = append(body, "Session: "+strings.Join(sessionParts, a.dotSep()))
	}
	var items []ModalItem
	online := m.PaneRef != "" && m.Status != "offline"
	if online {
		items = append(items, ModalItem{
			Label:  "Jump to pane",
			Detail: m.PaneRef,
			Action: func() { a.jumpToGroupMember(m) },
		})
		if !m.Hidden {
			items = append(items, ModalItem{Label: "Hide in background", Detail: "Keep session running", Action: func() { a.hideGroupSession(a.mgr.WorkerPaneID(m.PaneUID), groupID) }})
		}
	} else {
		items = append(items,
			ModalItem{Label: "Reopen pane", Detail: "Relaunch with saved settings", Action: func() { a.reopenGroupMember(m, true) }},
			ModalItem{Label: "Restart in background", Detail: "Keep session hidden", Action: func() { a.reopenGroupMember(m, false) }},
		)
	}
	items = append(items, ModalItem{Label: "Edit member…", Action: func() { a.editGroupMember(m) }}, ModalItem{Label: "Remove from group", Detail: m.Source, Action: func() { a.confirmRemoveGroupTarget(groupID, m) }})
	a.openModal(&Modal{mouseSelect: true,
		Title:     "@" + m.Alias + " (" + m.AgentID + ")",
		BodyLines: body,
		Items:     items,
		Hint:      "Enter select   Esc cancel",
	})
}

func (a *App) confirmRemoveGroupMember(groupID, alias string) {
	eng, err := a.mgr.GroupEngine()
	if err != nil {
		return
	}
	norm := group.NormalizeAlias(alias)
	members, _ := eng.Store().ListMembers(groupID)
	var target *group.Member
	for i := range members {
		if group.NormalizeAlias(members[i].Alias) == norm {
			target = &members[i]
			break
		}
	}
	if target == nil {
		a.Toast("Member not found: @" + norm)
		return
	}
	a.confirmRemoveGroupTarget(groupID, *target)
}

func (a *App) confirmRemoveGroupTarget(groupID string, target group.Member) {
	remove := func(closePane bool) func() {
		return func() {
			if _, err := a.mgr.RemoveGroupMemberByID(groupID, target.ID, closePane); err != nil {
				a.Toast(err.Error())
				return
			}
			a.groupList = sidebarGroupList{}
			a.Toast("Removed @" + target.Alias)
		}
	}
	var extra []ModalItem
	if target.Source == group.SourceSpawned {
		extra = append(extra, ModalItem{Label: "Remove & Close pane", Detail: "Preserve worktree files", Action: remove(true)})
	}
	a.openConfirmModal("Remove @"+target.Alias+"?", "Cancel group work and keep the pane open.", "Remove member", remove(false), extra...)
}

// Only operator-entered instructions (and, when explicitly chosen in the
// confirmation modal, human /decision records from the same round) cross into
// orchestration. Peer messages remain discussion data and are never promoted
// to executable work implicitly.
func roundHumanDecisions(r group.Round) []group.Message {
	var out []group.Message
	for _, m := range r.Messages {
		if m.SenderType == group.SenderHuman && m.Intent == "decision" && strings.TrimSpace(m.Body) != "" {
			out = append(out, m)
		}
	}
	return out
}

func formatGroupTaskSpec(spec string, decisions []group.Message) string {
	if len(decisions) == 0 {
		return spec
	}
	var b strings.Builder
	b.WriteString(spec)
	b.WriteString("\n\nConfirmed decision(s):")
	for _, d := range decisions {
		fmt.Fprintf(&b, "\n- [%s] %s", d.Code, strings.TrimSpace(d.Body))
	}
	return b.String()
}

func (a *App) confirmGroupTask(eng *group.Engine, id, ref, arg string) {
	alias, spec, ok := strings.Cut(strings.TrimSpace(arg), " ")
	spec = strings.TrimSpace(spec)
	if !ok || spec == "" {
		a.Toast("Usage: /task @alias <instructions>")
		return
	}
	r, err := eng.Store().Round(id, ref)
	if err != nil {
		a.Toast(err.Error())
		return
	}
	members, err := eng.Store().ListMembers(id)
	if err != nil {
		a.Toast(err.Error())
		return
	}
	for _, member := range members {
		if member.Alias != group.NormalizeAlias(alias) {
			continue
		}
		agent := member.AgentID
		if !o.SupportsWorkerAgent(agent) {
			a.Toast("Unsupported worker agent " + agent + " · choose dodo, codex, claude or gemini")
			return
		}
		root := r.Messages[0].Code
		mgr := a.mgr
		post := a.groupModalPost()
		titleSpec := truncateRunes(spec, 60, "…")
		start := func(taskSpec string) func() {
			return func() {
				q := o.Request{
					Op:        "worker.start",
					RequestID: group.NewMessageCode(),
					Agent:     agent,
					Worktree:  "new",
					Title:     fmt.Sprintf("Round #%d · %s", r.Root, titleSpec),
					Spec:      taskSpec,
				}
				a.spawnBG(func(ctx context.Context) {
					out, err := mgr.StartGroupTask(ctx, id, root, q)
					post(func() {
						if err != nil {
							a.Toast(err.Error())
							return
						}
						a.Toast("Created " + out.TaskID + " · /tasks")
					})
				})
			}
		}
		decisions := roundHumanDecisions(r)
		if len(decisions) == 0 {
			a.openConfirmDetailsModal(
				"Start a separate worker?",
				[]string{"Agent: " + agent + " · new Git worktree from project HEAD", "Source: " + root, "Only these instructions will be sent:", spec},
				"Start task",
				start(spec),
			)
			return
		}
		lines := []string{
			"Agent: " + agent + " · new Git worktree from project HEAD",
			"Source: " + root,
			"Instructions:",
			spec,
			"Confirmed human /decision record(s) in this round (optional):",
		}
		for _, d := range decisions {
			lines = append(lines, fmt.Sprintf("  [%s] %s", d.Code, strings.TrimSpace(d.Body)))
		}
		lines = append(lines, "Peer messages are never included.")
		a.openModal(&Modal{
			Title:          "Start a separate worker?",
			Wide:           true,
			ScrollableBody: true,
			BodyLines:      lines,
			Hint:           "Tab switch option · ↑↓ scroll · y / Enter confirm · n / Esc cancel",
			Items: []ModalItem{
				{Label: "Start task (instructions only)", Badge: "y", Action: start(spec)},
				{
					Label:  "Start task with confirmed decision(s)",
					Detail: fmt.Sprintf("Append %d human /decision record(s)", len(decisions)),
					Action: start(formatGroupTaskSpec(spec, decisions)),
				},
				{Label: "Cancel", Badge: "n", Action: func() {}},
			},
			Confirm:     true,
			NoBack:      true,
			mouseSelect: true,
		})
		return
	}
	a.Toast("Unknown group member")
}

func (a *App) confirmGroupRetry(eng *group.Engine, id, ref, alias string) {
	r, err := eng.Store().Round(id, ref)
	if err != nil {
		a.Toast(err.Error())
		return
	}
	for i := len(r.Dispatches) - 1; i >= 0; i-- {
		d := r.Dispatches[i]
		if d.MemberAlias != group.NormalizeAlias(alias) {
			continue
		}
		if d.Status != group.DispatchFailed && d.Status != group.DispatchTimeout {
			break
		}
		for _, m := range r.Messages {
			if m.Code != d.TriggerMsgCode {
				continue
			}
			if m.SenderType != group.SenderHuman {
				a.Toast("Start a new request to retry a peer handoff")
				return
			}
			a.confirmGroupDispatchRetry(eng, m, d)
			return
		}
	}
	a.Toast("No failed or timed-out request to retry for this member")
}

// Bind the confirmation to the exact request displayed. Engine.Retry checks
// that the dispatch is still the latest attempt for the same member and pane.
func (a *App) confirmGroupDispatchRetry(eng *group.Engine, m group.Message, d group.Dispatch) {
	a.openConfirmDetailsModal("Retry only @"+d.MemberAlias+"?", []string{
		fmt.Sprintf("Round #%d%srequest #%d%s%s", m.RoundSeq, a.dotSep(), m.GroupSeq, a.dotSep(), d.Status),
		"Check for work already performed. This uses one more dispatch.",
		"Original request:", m.Body,
	}, "Retry", func() {
		if _, err := eng.Retry(d.ID); err != nil {
			a.Toast(err.Error())
			return
		}
		a.Toast("Retried @" + d.MemberAlias)
	})
}

func (a *App) openGroupDecisionsModal(v *groupPaneView) {
	if a.mgr == nil || v == nil || strings.TrimSpace(v.groupID) == "" {
		return
	}
	groupID := v.groupID
	eng, err := a.mgr.GroupEngine()
	if err != nil {
		a.Toast("Group error: " + err.Error())
		return
	}
	decisions, err := eng.Store().ListDecisions(groupID, 0, 50)
	if err != nil {
		a.Toast(err.Error())
		return
	}
	gName := groupID
	if g, gerr := eng.Store().GetGroup(groupID); gerr == nil {
		gName = "#" + g.Name
	}
	items := make([]ModalItem, 0, len(decisions))
	for i := len(decisions) - 1; i >= 0; i-- {
		d := decisions[i]
		ts := d.CreatedAt.Local().Format("01-02 15:04")
		summary := strings.Join(strings.Fields(d.Body), " ")
		roundRef := strconv.FormatInt(d.RoundSeq, 10)
		badge := "human"
		if d.SenderType != group.SenderHuman {
			badge = d.SenderAlias
		}
		items = append(items, ModalItem{
			Label:  fmt.Sprintf("#%d · %s", d.GroupSeq, summary),
			Detail: fmt.Sprintf("Round #%d%s%s%s%s", d.RoundSeq, a.dotSep(), ts, a.dotSep(), d.Code),
			Badge:  badge,
			Value:  fmt.Sprintf("%d %d %s %s %s", d.GroupSeq, d.RoundSeq, d.Code, d.SenderAlias, d.Body),
			Action: func() {
				r, rerr := eng.Store().Round(groupID, roundRef)
				if rerr != nil {
					a.Toast(rerr.Error())
					return
				}
				v.roundRef = r.Messages[0].Code
				v.scrollLines = 0
				a.Toast(fmt.Sprintf("Focused Round #%d · /round all to return", r.Root))
			},
		})
	}
	m := &Modal{
		mouseSelect: true,
		Title:       "Decisions · " + gName,
		Filterable:  true,
		Wide:        true,
		Placeholder: "Search decisions…",
		Items:       items,
		Hint:        "Enter focus round   Esc cancel",
	}
	if len(items) == 0 {
		m.BodyLines = []string{"No decisions recorded yet. Use /decision <outcome> to pin one."}
	}
	a.openModal(m)
}

// Independent clients keep their modals on the client view between frames.
func (a *App) groupModalPost() func(func()) {
	if !a.viewOverride {
		return a.Post
	}
	id := a.activeClientID
	return func(fn func()) {
		a.Post(func() {
			if a.mirror != nil {
				if c := a.mirror.find(id); c != nil {
					a.withClientView(c, fn)
				}
			}
		})
	}
}
