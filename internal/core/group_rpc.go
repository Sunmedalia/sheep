package core

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"dodo/internal/group"
)

func (m *WorkspaceManager) StopGroupDispatches(groupRef, alias string) ([]group.Dispatch, error) {
	return m.StopRoundDispatches(groupRef, "", alias)
}

func (m *WorkspaceManager) StopRoundDispatches(groupRef, roundRef, alias string) ([]group.Dispatch, error) {
	eng, disp, err := m.groupEngine()
	if err != nil {
		return nil, err
	}
	r, err := eng.Stop(groupRef, roundRef, alias, false)
	if err != nil {
		return nil, err
	}
	return disp.stopOwned(r), nil
}

// A pane that belongs to another group or can no longer be resolved must
// never silently acquire the operator's routing privileges. MCP bridge callers
// are strictly unprivileged and fail closed when no member pane identity is present.
func (m *WorkspaceManager) groupCallerInfo(store *group.Store, req group.Request) ([]group.Member, string, bool, error) {
	ref := strings.TrimSpace(req.CallerPaneUID)
	if ref == "" {
		ref = strings.TrimSpace(req.CallerPaneRef)
	}
	if req.CallerIsMCP {
		if ref == "" {
			return nil, "", false, nil
		}
		uid := ref
		m.mu.RLock()
		if _, p, err := m.resolveTargetLocked(ref); err == nil && p != nil {
			uid = p.UID
		}
		m.mu.RUnlock()
		members, err := store.FindMembersByPaneUID(uid)
		return members, uid, false, err
	}
	if ref == "" {
		return nil, "", true, nil
	}
	uid, operator := ref, false
	m.mu.RLock()
	if _, p, err := m.resolveTargetLocked(ref); err == nil && p != nil {
		uid = p.UID
		operator = p.Kind == PaneTerminal && p.ExternalAgentStatus() == nil && p.DetectedAgentStatus() == nil
	}
	m.mu.RUnlock()
	members, err := store.FindMembersByPaneUID(uid)
	return members, uid, operator && len(members) == 0, err
}

func (m *WorkspaceManager) groupCaller(store *group.Store, req group.Request) ([]group.Member, bool, error) {
	members, _, operator, err := m.groupCallerInfo(store, req)
	return members, operator, err
}

func (m *WorkspaceManager) muxGroup(ctx context.Context, req group.Request) (group.Response, error) {
	eng, disp, err := m.groupEngine()
	if err != nil {
		return group.Response{}, err
	}
	op := strings.ToLower(strings.TrimSpace(req.Op))

	switch op {
	case "group.presets", "group.create", "group.list", "group.archive", "group.unarchive",
		"group.delete", "group.topic", "group.policy", "group.candidates",
		"group.add_member", "group.update_member", "group.remove_member", "group.reopen_member",
		"group.summarize", "group.critique", "group.council", "group.continue",
		"group.decision", "group.stop", "group.clear", "group.export":
		_, operator, err := m.groupCaller(eng.Store(), req)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		if !operator {
			if req.CallerIsMCP {
				return group.Response{}, invalidControl(group.ErrUnauthorized.Error())
			}
			return group.Response{}, invalidControl("only the operator may " + strings.TrimPrefix(op, "group."))
		}

	case "group.show", "group.history", "group.round", "group.decisions", "group.search":
		memberships, callerUID, operator, err := m.groupCallerInfo(eng.Store(), req)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		if !operator {
			if len(memberships) == 0 {
				return group.Response{}, invalidControl(group.ErrUnauthorized.Error())
			}
			g, err := eng.Store().GetGroup(req.Group)
			if err != nil {
				return group.Response{}, mapGroupErr(err)
			}
			joined := false
			for _, mem := range memberships {
				if mem.GroupID == g.ID {
					joined = true
					break
				}
			}
			if !joined {
				return group.Response{}, invalidControl(group.ErrUnauthorized.Error())
			}
			if blind, berr := eng.Store().HasBlindActiveDispatchForPane(g.ID, callerUID); berr != nil {
				return group.Response{}, mapGroupErr(berr)
			} else if blind {
				return group.Response{}, invalidControl("group read tools are disabled during blind independent review or anonymous critique; rely on the provided context envelope")
			}
		}
	}
	switch op {
	case "group.presets":
		return group.Response{OK: true, Presets: m.ListGroupPresets()}, nil

	case "group.create":
		if strings.TrimSpace(req.Preset) != "" {
			res, err := m.CreateGroupFromPreset(ctx, req.Name, req.Topic, req.Preset, req.WorkspaceID, req.Policy, req.PolicyPatch)
			if err != nil {
				return group.Response{}, invalidControl(err.Error())
			}
			return group.Response{
				OK:           true,
				Group:        &res.Group,
				Members:      res.Added,
				PresetResult: &res,
			}, nil
		}
		pol := group.DefaultPolicy()
		if req.Policy != nil {
			pol = req.Policy.Normalize()
		}
		if req.PolicyPatch != nil {
			pol = req.PolicyPatch.Apply(pol)
		}
		wsID := req.WorkspaceID
		if wsID == 0 {
			m.mu.RLock()
			if ws := m.activeWorkspaceLocked(); ws != nil {
				wsID = ws.ID
			}
			m.mu.RUnlock()
		}
		g, err := eng.Store().CreateGroup(req.Name, req.Topic, wsID, pol)
		if err != nil {
			return group.Response{}, invalidControl(err.Error())
		}
		m.publishGroupEvent("group.created", g.ID, "", g.Name, g.Topic)
		return group.Response{OK: true, Group: &g}, nil

	case "group.list":
		groups, err := eng.Store().ListGroupsWithOptions(req.IncludeArchived || req.ArchivedOnly)
		if err != nil {
			return group.Response{}, invalidControl(err.Error())
		}
		if req.ArchivedOnly {
			filtered := make([]group.Group, 0, len(groups))
			for _, g := range groups {
				if g.Archived {
					filtered = append(filtered, g)
				}
			}
			groups = filtered
		}
		return group.Response{OK: true, Groups: groups}, nil

	case "group.archive":
		g, err := m.ArchiveGroup(req.Group)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		return group.Response{OK: true, Group: &g}, nil

	case "group.unarchive":
		g, err := m.UnarchiveGroup(req.Group)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		return group.Response{OK: true, Group: &g}, nil

	case "group.show":
		g, err := eng.Store().GetGroup(req.Group)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		members, err := eng.Store().ListMembers(g.ID)
		if err != nil {
			return group.Response{}, invalidControl(err.Error())
		}
		members = m.enrichMembers(g.ID, members)
		active, _ := eng.Store().ActiveDispatches(g.ID)
		_, callerUID, operator, _ := m.groupCallerInfo(eng.Store(), req)
		if !operator {
			for i := range members {
				members[i].ID = ""
				members[i].PaneUID = ""
				members[i].WorkspaceUID = ""
			}
			filtered := make([]group.Dispatch, 0, len(active))
			for _, d := range active {
				if d.PaneUID == callerUID {
					d.MemberID = ""
					d.PaneUID = ""
					filtered = append(filtered, d)
				}
			}
			active = filtered
			g.LoopGuard.Pending = nil
		}
		return group.Response{OK: true, Group: &g, Members: members, Dispatches: active}, nil

	case "group.delete":
		g, err := m.DeleteGroup(req.Group)
		if err != nil {
			return group.Response{}, err
		}
		return group.Response{OK: true, Group: &g}, nil

	case "group.topic":
		g, err := eng.Store().UpdateGroupTopic(req.Group, req.Topic)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		m.publishGroupEvent("group.updated", g.ID, "", "topic", g.Topic)
		return group.Response{OK: true, Group: &g}, nil

	case "group.policy":
		g, err := eng.Store().GetGroup(req.Group)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		pol := g.Policy
		if req.Policy != nil {
			pol = req.Policy.Normalize()
		}
		if req.PolicyPatch != nil {
			pol = req.PolicyPatch.Apply(pol)
		}
		updated, err := eng.Store().UpdateGroupPolicy(g.ID, pol)
		if err != nil {
			return group.Response{}, invalidControl(err.Error())
		}
		m.publishGroupEvent("group.updated", updated.ID, "", "policy", "")
		return group.Response{OK: true, Group: &updated}, nil

	case "group.candidates":
		cands, err := m.ListGroupCandidates(req.Group)
		if err != nil {
			return group.Response{}, invalidControl(err.Error())
		}
		return group.Response{OK: true, Candidates: cands}, nil

	case "group.add_member":
		mem, err := m.AddGroupMember(ctx, group.AddMemberRequest{
			Group:            req.Group,
			AgentID:          req.AgentID,
			Pane:             req.Pane,
			Alias:            req.Alias,
			Role:             req.Role,
			Source:           req.Source,
			WorktreeMode:     req.WorktreeMode,
			ManagedHidden:    req.ManagedHidden,
			ProviderOverride: req.ProviderOverride,
			ModelOverride:    req.ModelOverride,
			ReasoningEffort:  req.ReasoningEffort,
			PrivilegeMode:    req.PrivilegeMode,
			AutoSuffixAlias:  req.AutoSuffixAlias,
		})
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		return group.Response{OK: true, Member: &mem}, nil

	case "group.update_member":
		upd := group.UpdateMemberRequest{
			Group:    req.Group,
			Member:   req.Alias,
			NewAlias: req.NewAlias,
			Restart:  req.Restart,
		}
		if req.ClearRole {
			empty := ""
			upd.Role = &empty
		} else if req.Role != "" {
			r := req.Role
			upd.Role = &r
		}
		if req.ClearModel {
			empty := ""
			upd.ProviderOverride = &empty
			upd.ModelOverride = &empty
		} else if req.ProviderOverride != "" || req.ModelOverride != "" {
			if req.ProviderOverride != "" {
				p := req.ProviderOverride
				upd.ProviderOverride = &p
			}
			if req.ModelOverride != "" {
				mdl := req.ModelOverride
				upd.ModelOverride = &mdl
			}
		}
		if req.PrivilegeMode != "" {
			upd.PrivilegeMode = &req.PrivilegeMode
		}
		if req.ClearEffort {
			empty := ""
			upd.ReasoningEffort = &empty
		} else if req.ReasoningEffort != "" {
			eff := req.ReasoningEffort
			upd.ReasoningEffort = &eff
		}
		if req.WorktreeMode != "" {
			wt := req.WorktreeMode
			upd.WorktreeMode = &wt
		}
		mem, err := m.UpdateGroupMember(ctx, upd)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		return group.Response{OK: true, Member: &mem}, nil

	case "group.remove_member":
		mem, err := m.RemoveGroupMember(req.Group, req.Alias, req.ClosePane)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		return group.Response{OK: true, Member: &mem}, nil

	case "group.reopen_member":
		mem, err := m.ReopenGroupMember(ctx, req.Group, req.Alias, req.ManagedHidden)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		return group.Response{OK: true, Member: &mem}, nil

	case "group.send":
		if req.CallerIsMCP {
			return group.Response{}, invalidControl(group.ErrUnauthorized.Error())
		}
		senderType := group.SenderHuman
		senderAlias := "human"
		senderAgentID := ""
		senderPaneUID := ""
		memberships, callerUID, operator, err := m.groupCallerInfo(eng.Store(), req)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		if !operator {
			g, err := eng.Store().GetGroup(req.Group)
			if err != nil {
				return group.Response{}, mapGroupErr(err)
			}
			for _, mem := range memberships {
				if mem.GroupID == g.ID {
					senderType, senderAlias = group.SenderAgent, mem.Alias
					senderAgentID, senderPaneUID = mem.AgentID, mem.PaneUID
					break
				}
			}
			if senderType != group.SenderAgent {
				return group.Response{}, invalidControl(group.ErrUnauthorized.Error())
			}
			if blind, berr := eng.Store().HasBlindActiveDispatchForPane(g.ID, callerUID); berr != nil {
				return group.Response{}, mapGroupErr(berr)
			} else if blind {
				return group.Response{}, invalidControl("group send is disabled during blind independent review or anonymous critique; reply to your active dispatch instead")
			}
		} else if strings.TrimSpace(req.Alias) != "" && group.NormalizeAlias(req.Alias) != "human" {
			return group.Response{}, invalidControl(group.ErrUnauthorized.Error())
		}

		res, err := eng.PostMessage(group.PostInput{
			GroupRef:      req.Group,
			SenderType:    senderType,
			Discuss:       req.Discuss,
			SenderAlias:   senderAlias,
			SenderAgentID: senderAgentID,
			SenderPaneUID: senderPaneUID,
			ReplyToRef:    req.ReplyTo,
			Body:          req.Body,
		})
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		resp := group.Response{
			OK:              true,
			Group:           &res.Group,
			Message:         &res.Message,
			NoticeMessage:   res.NoticeMessage,
			Dispatches:      res.Dispatches,
			LoopPaused:      res.LoopPaused,
			UnknownMentions: res.UnknownMentions,
		}
		if req.Wait && len(res.Dispatches) > 0 {
			timeout := time.Duration(req.TimeoutMs) * time.Millisecond
			if timeout <= 0 {
				timeout = time.Duration(res.Group.Policy.Normalize().ReplyTimeoutSec) * time.Second
			}
			deadline := time.Now().Add(timeout)
			timer := time.NewTimer(timeout)
			defer timer.Stop()
			ticker := time.NewTicker(150 * time.Millisecond)
			defer ticker.Stop()
			for {
				allDone := true
				resp.Dispatches = nil
				for _, d := range res.Dispatches {
					latest, err := eng.Store().GetDispatch(d.ID)
					if err != nil {
						return group.Response{}, mapGroupErr(err)
					}
					resp.Dispatches = append(resp.Dispatches, latest)
					allDone = allDone && group.IsTerminalDispatchStatus(latest.Status)
				}
				if allDone {
					break
				}
				if !time.Now().Before(deadline) {
					resp.TimedOut = true
					resp.OK = false
					break
				}
				select {
				case <-ctx.Done():
					return resp, ctx.Err()
				case <-timer.C:
				case <-ticker.C:
				}
			}
			for _, d := range resp.Dispatches {
				if group.IsTerminalDispatchStatus(d.Status) && d.Status != group.DispatchReplied {
					resp.OK = false
				}
				if d.ReplyMsgSeq == 0 {
					continue
				}
				msg, err := eng.Store().GetMessageByRef(d.GroupID, fmt.Sprint(d.ReplyMsgSeq))
				if err != nil {
					return group.Response{}, mapGroupErr(err)
				}
				resp.Messages = append(resp.Messages, msg)
			}
		}
		return resp, nil

	case "group.reply":
		callerRef := strings.TrimSpace(req.CallerPaneUID)
		if callerRef == "" {
			callerRef = strings.TrimSpace(req.CallerPaneRef)
		}
		resolvedUID := ""
		if callerRef != "" {
			resolvedUID = callerRef
			m.mu.RLock()
			if _, p, rerr := m.resolveTargetLocked(callerRef); rerr == nil && p != nil {
				resolvedUID = p.UID
			}
			m.mu.RUnlock()
		}
		settleIn := group.SettleInput{
			GroupRef:      req.Group,
			DispatchID:    req.DispatchID,
			PaneUID:       resolvedUID,
			MemberAlias:   req.Alias,
			ReplyToRef:    req.ReplyTo,
			Body:          req.Body,
			CaptureSource: group.CaptureCLIReply,
			HandoffTo:     req.HandoffTo,
		}
		if resolvedUID == "" || strings.TrimSpace(req.DispatchID) == "" {
			return group.Response{}, invalidControl("reply requires a member pane and an explicit dispatch ID")
		}
		msg, d, settled, err := eng.SettleReply(settleIn)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		if disp != nil && settled && d.ID != "" {
			disp.replyReceived(d.ID)
		}
		return group.Response{OK: true, Message: &msg, Dispatch: &d, Settled: settled}, nil

	case "group.round":
		round, err := eng.Store().Round(req.Group, req.RoundRef)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		return group.Response{OK: true, Round: &round}, nil
	case "group.summarize":
		res, err := eng.Summarize(req.Group, req.RoundRef, req.Alias)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		return group.Response{OK: true, Message: &res.Message, Dispatches: res.Dispatches}, nil
	case "group.critique":
		anonymous := true
		if req.Anonymous != nil {
			anonymous = *req.Anonymous
		}
		res, err := eng.Critique(req.Group, req.RoundRef, req.Targets, anonymous)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		return group.Response{OK: true, Group: &res.Group, Message: &res.Message, Dispatches: res.Dispatches}, nil
	case "group.council":
		anonymous := true
		if req.Anonymous != nil {
			anonymous = *req.Anonymous
		}
		res, err := m.StartCouncil(ctx, CouncilRequest{
			GroupRef:  req.Group,
			Reviewers: req.Reviewers,
			Chair:     req.Chair,
			Prompt:    req.Body,
			Anonymous: anonymous,
			Wait:      req.Wait,
			Timeout:   time.Duration(req.TimeoutMs) * time.Millisecond,
		})
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		return group.Response{
			OK:         res.OK,
			Group:      &res.Group,
			Message:    &res.Message,
			Dispatches: res.Dispatches,
			Messages:   res.Messages,
			TimedOut:   res.TimedOut,
			Council:    &res.Status,
		}, nil
	case "group.history":
		if req.SinceSeq < 0 || req.BeforeSeq < 0 {
			return group.Response{}, invalidControl("sinceSeq and beforeSeq must be non-negative")
		}
		if req.Limit < 0 {
			return group.Response{}, invalidControl("limit must be non-negative")
		}
		if req.SinceSeq > 0 && req.BeforeSeq > 0 {
			return group.Response{}, invalidControl("sinceSeq and beforeSeq are mutually exclusive")
		}
		if req.BeforeSeq > 0 || req.SinceSeq <= 0 {
			msgs, hasMore, err := eng.Store().ListMessagesBefore(req.Group, req.BeforeSeq, req.Limit)
			if err != nil {
				return group.Response{}, mapGroupErr(err)
			}
			return group.Response{OK: true, Messages: msgs, HasMore: hasMore}, nil
		}
		msgs, hasMore, err := eng.Store().ListMessagesSince(req.Group, req.SinceSeq, req.Limit)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		return group.Response{OK: true, Messages: msgs, HasMore: hasMore}, nil

	case "group.search":
		msgs, err := eng.Store().SearchMessages(req.Group, req.Query, req.Limit)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		return group.Response{OK: true, Messages: msgs}, nil

	case "group.decisions":
		var roundSeq int64
		if strings.TrimSpace(req.RoundRef) != "" {
			r, err := eng.Store().Round(req.Group, req.RoundRef)
			if err != nil {
				return group.Response{}, mapGroupErr(err)
			}
			roundSeq = r.Root
		}
		msgs, err := eng.Store().ListDecisions(req.Group, roundSeq, req.Limit)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		return group.Response{OK: true, Messages: msgs}, nil

	case "group.decision":
		replyTo := ""
		if strings.TrimSpace(req.RoundRef) != "" {
			r, err := eng.Store().Round(req.Group, req.RoundRef)
			if err != nil {
				return group.Response{}, mapGroupErr(err)
			}
			replyTo = r.Messages[0].Code
		} else if r, err := eng.Store().Round(req.Group, ""); err == nil {
			replyTo = r.Messages[0].Code
		} else if !errors.Is(err, group.ErrMessageNotFound) {
			return group.Response{}, mapGroupErr(err)
		}
		res, err := eng.PostMessage(group.PostInput{
			GroupRef:    req.Group,
			SenderType:  group.SenderHuman,
			SenderAlias: "human",
			ReplyToRef:  replyTo,
			Intent:      "decision",
			Body:        req.Body,
		})
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		return group.Response{
			OK:      true,
			Group:   &res.Group,
			Message: &res.Message,
		}, nil

	case "group.continue":
		res, err := eng.ContinueRound(req.Group, req.RoundRef, req.ExtraHops)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		return group.Response{OK: true, Group: &res.Group, Message: &res.Message, Dispatches: res.Dispatches}, nil

	case "group.stop":
		cancelled, err := m.StopRoundDispatches(req.Group, req.RoundRef, req.Alias)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		return group.Response{OK: true, Dispatches: cancelled, Cancelled: len(cancelled)}, nil

	case "group.clear":
		resetCount, err := m.ClearGroup(ctx, req.Group)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		return group.Response{OK: true, ResetMembers: resetCount}, nil

	case "group.compact":
		compacted, err := m.CompactGroupMembers(ctx, req.Group, req.Alias)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		return group.Response{OK: true, CompactedMembers: compacted}, nil

	case "group.export":
		md, err := eng.Store().ExportMarkdown(req.Group)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		return group.Response{OK: true, Markdown: md}, nil

	default:
		return group.Response{}, invalidControl(fmt.Sprintf("unknown group op %q", req.Op))
	}
}

// DeleteGroup stops active dispatches, deletes the group, and publishes group.deleted.
func (m *WorkspaceManager) DeleteGroup(ref string) (group.Group, error) {
	eng, err := m.GroupEngine()
	if err != nil {
		return group.Group{}, err
	}
	if _, err := m.StopGroupDispatches(ref, ""); err != nil {
		return group.Group{}, mapGroupErr(err)
	}
	g, err := eng.Store().DeleteGroup(ref)
	if err != nil {
		return group.Group{}, mapGroupErr(err)
	}
	m.mu.Lock()
	for _, ws := range m.workspaces {
		for _, p := range ws.Panes {
			if p != nil && p.OwnerGroupID == g.ID {
				p.OwnerGroupID = ""
			}
		}
	}
	m.mu.Unlock()
	m.publishGroupEvent("group.deleted", g.ID, "", g.Name, "")
	return g, nil
}

func mapGroupErr(err error) error {
	if errors.Is(err, group.ErrGroupNotFound) ||
		errors.Is(err, group.ErrMemberNotFound) ||
		errors.Is(err, group.ErrMessageNotFound) ||
		errors.Is(err, group.ErrDispatchNotFound) {
		return notFoundControl(err.Error())
	}
	return invalidControl(err.Error())
}
