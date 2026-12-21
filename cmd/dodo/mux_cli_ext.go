package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"dodo/internal/core"
	"dodo/internal/daemon"
	"dodo/internal/terminal"
)

func muxCmdStop(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux stop", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	var force, idleOnly, keepSession bool
	fs.BoolVar(&force, "f", false, "force shutdown even with active terminals/agents")
	fs.BoolVar(&force, "force", false, "force shutdown even with active terminals/agents")
	fs.BoolVar(&idleOnly, "idle", false, "only shut down if daemon has no active clients, agents, or terminals")
	fs.BoolVar(&keepSession, "keep-session", false, "preserve saved workbench session snapshot after stopping")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(posArgs) > 0 && g.Dir == "" {
		g.Dir = posArgs[0]
	}
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	stopOpts := daemon.ShutdownOptions{
		Force:       force,
		IdleOnly:    idleOnly && !force,
		KeepSession: keepSession,
		Timeout:     5 * time.Second,
	}
	var targetInfo *daemon.Info
	if runtimeDir, rerr := daemon.RuntimeDir(g.ConfigPath); rerr == nil {
		if list, lerr := daemon.ListInDir(runtimeDir); lerr == nil {
			for i := range list {
				if list[i].SocketPath == rd.SocketPath || (rd.DaemonID != "" && list[i].ID == rd.DaemonID) {
					targetInfo = &list[i]
					break
				}
			}
		}
	}
	if targetInfo == nil {
		info := daemon.Info{
			ID:         rd.DaemonID,
			SocketPath: rd.SocketPath,
			Root:       rd.Root,
		}
		if resp, perr := daemon.Ping(rd.SocketPath, 2*time.Second); perr == nil {
			if info.ID == "" {
				info.ID = resp.ID
			}
			info.PID = resp.PID
			if info.Root == "" {
				info.Root = resp.Root
			}
			info.SafeShutdown = resp.SafeShutdown
			info.IdleShutdown = resp.IdleShutdown
		}
		targetInfo = &info
	}
	if rd.Root == "" {
		rd.Root = targetInfo.Root
	}
	if rd.DaemonID == "" {
		rd.DaemonID = targetInfo.ID
	}
	if targetInfo.PID > 0 {
		err = daemon.StopDaemonWithOptions(*targetInfo, stopOpts)
	} else {
		err = daemon.RequestShutdownWithOptions(rd.SocketPath, stopOpts)
	}
	if err != nil {
		return 1, err
	}
	if !keepSession {
		clearDaemonSessionSnapshot(g.ConfigPath, rd.Root)
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, map[string]any{"ok": true, "daemonId": rd.DaemonID, "root": rd.Root})
	}
	label := rd.DaemonID
	if label == "" {
		label = rd.SocketPath
	}
	fmt.Fprintf(env.Stdout, "Stopped Dodo daemon %s\n", label)
	return 0, nil
}

func muxCmdShellInit(_ muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux shell-init", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	shell := "zsh"
	if len(posArgs) > 0 {
		shell = posArgs[0]
	}
	script, err := terminal.ShellInitScript(shell)
	if err != nil {
		return 1, err
	}
	fmt.Fprint(env.Stdout, script)
	return 0, nil
}

func muxCmdEvents(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux events", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	var typesCSV, timeoutStr string
	var sinceSeq uint64
	var replay, noFollow bool
	var limit int
	fs.StringVar(&typesCSV, "types", "", "comma-separated event types filter (e.g. pane.exited,agent.permission)")
	fs.StringVar(&timeoutStr, "timeout", "", "optional stream duration before exiting with code 124 (e.g. 30s)")
	fs.Uint64Var(&sinceSeq, "since-seq", 0, "replay buffered daemon events with seq > N before streaming live events (0 replays all buffered events)")
	fs.BoolVar(&replay, "replay", false, "replay buffered daemon events from the start of the ring buffer")
	fs.BoolVar(&noFollow, "no-follow", false, "print matching buffered events and exit immediately without waiting for new events")
	fs.IntVar(&limit, "limit", 0, "stop cleanly after emitting N matching events")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return 1, err
	}
	if limit < 0 {
		return 1, fmt.Errorf("invalid --limit %d: must be >= 0", limit)
	}
	sinceSeqExplicit := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "since-seq" {
			sinceSeqExplicit = true
		}
	})
	var types []string
	for _, t := range strings.Split(typesCSV, ",") {
		if t = strings.TrimSpace(t); t != "" {
			types = append(types, t)
		}
	}
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	sigCtx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	ctx := sigCtx
	if strings.TrimSpace(timeoutStr) != "" {
		dur, err := parseFlexibleDuration(timeoutStr, 0)
		if err != nil {
			return 1, err
		}
		if dur > 0 {
			var tCancel context.CancelFunc
			ctx, tCancel = context.WithTimeout(sigCtx, dur)
			defer tCancel()
		}
	}
	err = daemon.Subscribe(ctx, rd.SocketPath, daemon.MuxSubscribeRequest{
		Kind:          "events",
		Target:        strings.TrimSpace(g.Target),
		Types:         types,
		Replay:        replay || sinceSeqExplicit,
		SinceSeq:      sinceSeq,
		NoFollow:      noFollow,
		Limit:         limit,
		CallerPaneUID: strings.TrimSpace(os.Getenv("DODO_PANE_UID")),
		CallerPaneRef: strings.TrimSpace(os.Getenv("DODO_PANE_REF")),
	}, func(raw json.RawMessage) error {
		if g.JSON {
			_, werr := fmt.Fprintf(env.Stdout, "%s\n", string(raw))
			return werr
		}
		var ev daemon.MuxEvent
		if json.Unmarshal(raw, &ev) != nil {
			_, werr := fmt.Fprintf(env.Stdout, "%s\n", string(raw))
			return werr
		}
		ts := time.UnixMilli(ev.TimestampMs).Format("15:04:05.000")
		var parts []string
		if ev.Seq > 0 {
			parts = append(parts, fmt.Sprintf("#%d", ev.Seq))
		}
		if ev.PaneRef != "" {
			parts = append(parts, "pane="+ev.PaneRef)
		} else {
			if ev.WorkspaceRef != "" {
				parts = append(parts, "ws="+ev.WorkspaceRef)
			} else if ev.WorkspaceID > 0 {
				parts = append(parts, fmt.Sprintf("ws=w%d", ev.WorkspaceID))
			}
			if ev.PaneID > 0 {
				parts = append(parts, fmt.Sprintf("pane=p%d", ev.PaneID))
			}
		}
		if ev.ExitCode != nil {
			parts = append(parts, fmt.Sprintf("exit=%d", *ev.ExitCode))
		}
		if ev.Detail != "" {
			parts = append(parts, ev.Detail)
		}
		_, werr := fmt.Fprintf(env.Stdout, "%s  %-22s  %s\n", ts, ev.Type, strings.Join(parts, " "))
		return werr
	})
	if err != nil {
		if (errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded)) && sigCtx.Err() == nil {
			return muxExitTimeout, nil
		}
		return 1, err
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) && sigCtx.Err() == nil {
		return muxExitTimeout, nil
	}
	return 0, nil
}

func muxCmdFollow(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux follow", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	var ansiOut, noSnapshot bool
	var scrollback int
	var timeoutStr string
	fs.BoolVar(&ansiOut, "e", false, "preserve ANSI colors and attributes")
	fs.BoolVar(&ansiOut, "ansi", false, "preserve ANSI colors and attributes")
	fs.BoolVar(&noSnapshot, "no-snapshot", false, "only emit new output arriving after attach")
	fs.IntVar(&scrollback, "S", 200, "scrollback lines to track for delta detection")
	fs.IntVar(&scrollback, "scrollback", 200, "scrollback lines to track for delta detection")
	fs.StringVar(&timeoutStr, "timeout", "", "optional follow duration before exiting")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	target := g.Target
	if target == "" && len(posArgs) > 0 {
		target = posArgs[0]
	}
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	sigCtx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	ctx := sigCtx
	if strings.TrimSpace(timeoutStr) != "" {
		dur, err := parseFlexibleDuration(timeoutStr, 0)
		if err != nil {
			return 1, err
		}
		if dur > 0 {
			var tCancel context.CancelFunc
			ctx, tCancel = context.WithTimeout(sigCtx, dur)
			defer tCancel()
		}
	}
	err = daemon.Subscribe(ctx, rd.SocketPath, daemon.MuxSubscribeRequest{
		Kind:            "follow",
		Target:          effectivePaneTarget(target, rd),
		ANSI:            ansiOut,
		ScrollbackLines: scrollback,
		IncludeSnapshot: !noSnapshot,
	}, func(raw json.RawMessage) error {
		if g.JSON {
			_, werr := fmt.Fprintf(env.Stdout, "%s\n", string(raw))
			return werr
		}
		var ev daemon.MuxEvent
		if json.Unmarshal(raw, &ev) != nil {
			return nil
		}
		if ev.Text != "" {
			_, werr := fmt.Fprintln(env.Stdout, ev.Text)
			return werr
		}
		return nil
	})
	if err != nil {
		if (errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded)) && sigCtx.Err() == nil {
			return muxExitTimeout, nil
		}
		return 1, err
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) && sigCtx.Err() == nil {
		return muxExitTimeout, nil
	}
	return 0, nil
}

func muxCmdHide(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	return muxSimpleTargetAction(g, args, env, "mux hide", daemon.ActionMuxHide)
}

func muxCmdShow(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	return muxSimpleTargetAction(g, args, env, "mux show", daemon.ActionMuxShow)
}

func muxSimpleTargetAction(g muxGlobalOpts, args []string, env muxCLIEnv, name, action string) (int, error) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	target := g.Target
	if target == "" && len(posArgs) > 0 {
		target = posArgs[0]
	}
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var resp daemon.MuxOKResponse
	if err := daemon.Control(ctx, rd.SocketPath, action, daemon.MuxTargetRequest{
		Target: effectivePaneTarget(target, rd),
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	return 0, nil
}

func muxCmdToggle(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux toggle", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	var ws string
	fs.StringVar(&ws, "w", "", "target workspace")
	fs.StringVar(&ws, "workspace", "", "target workspace")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(posArgs) == 0 {
		return 1, errors.New("toggle requires a pane kind (terminal|diff|files|agent)")
	}
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var resp daemon.MuxOKResponse
	if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxToggle, daemon.MuxToggleRequest{
		Workspace: ws,
		Kind:      posArgs[0],
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	paneRef := resp.PaneRef
	if paneRef == "" {
		if resp.WorkspaceID > 0 {
			paneRef = fmt.Sprintf("w%d:p%d", resp.WorkspaceID, resp.PaneID)
		} else {
			paneRef = fmt.Sprintf("p%d", resp.PaneID)
		}
	}
	fmt.Fprintf(env.Stdout, "%s %s\n", resp.Message, paneRef)
	return 0, nil
}

func muxCmdNewTab(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux new-tab", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	var ws, kind, title, agent string
	fs.StringVar(&agent, "agent", "", "launch a hooked CLI agent (e.g. pi)")
	var detach bool
	fs.StringVar(&ws, "w", "", "target workspace")
	fs.StringVar(&ws, "workspace", "", "target workspace")
	fs.StringVar(&kind, "k", "", "initial pane kind: agent|terminal|files|diff")
	fs.StringVar(&kind, "kind", "", "initial pane kind: agent|terminal|files|diff")
	fs.StringVar(&title, "title", "", "tab title")
	fs.StringVar(&title, "n", "", "tab title")
	fs.BoolVar(&detach, "d", false, "do not focus the newly created tab")
	fs.BoolVar(&detach, "detach", false, "do not focus the newly created tab")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if title == "" && len(posArgs) > 0 {
		title = posArgs[0]
	}
	focus := !detach
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if kind == "" {
		kind = "agent"
		if agent != "" {
			kind = "terminal"
		}
	}
	var resp daemon.MuxNewTabResponse
	if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxNewTab, daemon.MuxNewTabRequest{
		Agent:     agent,
		Workspace: ws,
		Kind:      kind,
		Title:     title,
		Focus:     &focus,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	tabRef := resp.Tab.Ref
	if tabRef == "" {
		tabRef = fmt.Sprintf("t%d", resp.Tab.ID)
	}
	paneRef := resp.Pane.Ref
	if paneRef == "" {
		paneRef = fmt.Sprintf("p%d", resp.Pane.PaneID)
	}
	fmt.Fprintf(env.Stdout, "%s (%s)\n", tabRef, paneRef)
	return 0, nil
}

func muxCmdListTabs(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux list-tabs", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	var ws string
	fs.StringVar(&ws, "w", "", "target workspace")
	fs.StringVar(&ws, "workspace", "", "target workspace")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return 1, err
	}
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var resp daemon.MuxListTabsResponse
	if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxListTabs, daemon.MuxListTabsRequest{
		Workspace: ws,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	tw := tabwriter.NewWriter(env.Stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "TAB\tUID\tINDEX\tTITLE\tPANES\tHIDDEN\tACTIVE_PANE")
	for _, tb := range resp.Tabs {
		idStr := tb.Ref
		if idStr == "" {
			idStr = fmt.Sprintf("w%d:t%d", tb.WorkspaceID, tb.ID)
		}
		if tb.Active {
			idStr += "*"
		}
		tbUID := tb.UID
		if tbUID == "" {
			tbUID = "-"
		}
		activePaneRef := tb.ActivePaneRef
		if activePaneRef == "" {
			if tb.ActivePaneID > 0 {
				activePaneRef = fmt.Sprintf("w%d:t%d:p%d", tb.WorkspaceID, tb.ID, tb.ActivePaneID)
			} else {
				activePaneRef = "-"
			}
		}
		fmt.Fprintf(tw, "%s\t%s\t%d\t%s\t%d\t%d\t%s\n", idStr, tbUID, tb.Index, tb.Title, tb.PaneCount, tb.HiddenCount, activePaneRef)
	}
	return 0, tw.Flush()
}

func muxCmdSwitchTab(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux switch-tab", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	var ws string
	fs.StringVar(&ws, "w", "", "target workspace")
	fs.StringVar(&ws, "workspace", "", "target workspace")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(posArgs) == 0 {
		return 1, errors.New("switch-tab requires a tab spec (t<N>, w<N>:t<N>, tb_<hex>, title, next, or prev)")
	}
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var resp daemon.MuxOKResponse
	if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxSwitchTab, daemon.MuxSwitchTabRequest{
		Workspace: ws,
		Tab:       posArgs[0],
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	return 0, nil
}

func muxCmdRenameTab(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux rename-tab", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	var ws, tab string
	fs.StringVar(&ws, "w", "", "target workspace")
	fs.StringVar(&ws, "workspace", "", "target workspace")
	fs.StringVar(&tab, "tab", "", "target tab (defaults to active tab)")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if tab == "" && len(posArgs) >= 2 && looksLikeTabSpec(posArgs[0]) {
		tab = posArgs[0]
		posArgs = posArgs[1:]
	}
	title := strings.Join(posArgs, " ")
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var resp daemon.MuxOKResponse
	if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxRenameTab, daemon.MuxRenameRequest{
		Workspace: ws,
		Tab:       tab,
		Title:     title,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	return 0, nil
}

func muxCmdKillTab(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux kill-tab", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	var ws, tab string
	var force bool
	fs.StringVar(&ws, "w", "", "target workspace")
	fs.StringVar(&ws, "workspace", "", "target workspace")
	fs.StringVar(&tab, "tab", "", "target tab (defaults to active tab)")
	fs.BoolVar(&force, "f", false, "force close tab with busy agents/terminals")
	fs.BoolVar(&force, "force", false, "force close tab with busy agents/terminals")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if tab != "" && g.Target != "" && tab != g.Target {
		return 1, errors.New("use either -t/--target or --tab")
	}
	if tab == "" {
		// -t accepts a tab ref (w1:t2 / t2) or tab UID directly; any other
		// target (pane ref, pane UID, term, agent, w1:term, ...) is resolved
		// by the daemon to the tab containing that pane.
		tab = paneRefToTabRef(g.Target)
	}
	if tab == "" && len(posArgs) > 0 {
		tab = posArgs[0]
	}
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if g.Target != "" && tab == strings.TrimSpace(g.Target) && !isTabTarget(tab) {
		resolved, err := resolvePaneTabRef(ctx, rd.SocketPath, ws, tab)
		if err != nil {
			return 1, err
		}
		tab = resolved
	}
	var resp daemon.MuxOKResponse
	if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxKillTab, daemon.MuxKillTabRequest{
		Workspace: ws,
		Tab:       tab,
		Force:     force,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	return 0, nil
}

func muxCmdRenameWorkspace(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux rename-workspace", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	var ws string
	fs.StringVar(&ws, "w", "", "target workspace")
	fs.StringVar(&ws, "workspace", "", "target workspace")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if ws == "" {
		ws = g.Target
	}
	title := strings.Join(posArgs, " ")
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var resp daemon.MuxOKResponse
	if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxRenameWorkspace, daemon.MuxRenameRequest{
		Workspace: ws,
		Title:     title,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	return 0, nil
}

func muxCmdRenamePane(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux rename-pane", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if g.Target == "" && len(posArgs) >= 2 && looksLikePaneTargetSpec(posArgs[0]) {
		g.Target = posArgs[0]
		posArgs = posArgs[1:]
	}
	title := strings.Join(posArgs, " ")
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var resp daemon.MuxOKResponse
	if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxRenamePane, daemon.MuxRenameRequest{
		Target: effectivePaneTarget(g.Target, rd),
		Title:  title,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	return 0, nil
}

func isPositivePrefixedDigits(s string, prefix byte) bool {
	if len(s) < 2 {
		return false
	}
	if s[0] != prefix && s[0] != prefix-('a'-'A') {
		return false
	}
	for i := 1; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	n, err := strconv.Atoi(s[1:])
	return err == nil && n > 0
}

func looksLikeTabSpec(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	low := strings.ToLower(s)
	if low == "active" || low == "next" || low == "prev" || low == "previous" {
		return true
	}
	if core.ValidEntityUID(s, core.UIDPrefixTab) {
		return true
	}
	if ref, ok := core.ParseScopedRef(s); ok && ref.Kind == core.ScopedRefTab {
		return true
	}
	return isPositivePrefixedDigits(s, 't')
}

func looksLikePaneTargetSpec(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	low := strings.ToLower(s)
	if strings.HasPrefix(low, "uid:") {
		return core.ValidEntityUID(strings.TrimSpace(s[4:]), core.UIDPrefixPane)
	}
	if strings.HasPrefix(low, "ref:") {
		ref, ok := core.ParseScopedRef(strings.TrimSpace(s[4:]))
		return ok && ref.Kind == core.ScopedRefPane
	}
	if core.ValidEntityUID(s, core.UIDPrefixPane) {
		return true
	}
	if ref, ok := core.ParseScopedRef(s); ok && ref.Kind == core.ScopedRefPane {
		return true
	}
	if colon := strings.IndexByte(s, ':'); colon > 0 && colon < len(s)-1 {
		wsPart := strings.TrimSpace(s[:colon])
		if wsPart == "" || strings.ContainsAny(wsPart, " \t") {
			return false
		}
		rest := strings.TrimSpace(s[colon+1:])
		if core.ValidEntityUID(rest, core.UIDPrefixPane) || isPositivePrefixedDigits(rest, 'p') {
			return true
		}
		if subColon := strings.IndexByte(rest, ':'); subColon > 0 && subColon < len(rest)-1 {
			tPart := strings.TrimSpace(rest[:subColon])
			pPart := strings.TrimSpace(rest[subColon+1:])
			tOK := core.ValidEntityUID(tPart, core.UIDPrefixTab) || isPositivePrefixedDigits(tPart, 't')
			pOK := core.ValidEntityUID(pPart, core.UIDPrefixPane) || isPositivePrefixedDigits(pPart, 'p')
			if tOK && pOK {
				return true
			}
		}
	}
	return false
}

func muxCmdRespawnPane(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux respawn-pane", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	var force bool
	fs.BoolVar(&force, "f", false, "force respawn busy terminal pane")
	fs.BoolVar(&force, "force", false, "force respawn busy terminal pane")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	target := g.Target
	if target == "" && len(posArgs) > 0 {
		target = posArgs[0]
	}
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var resp daemon.MuxOKResponse
	if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxRespawnPane, daemon.MuxTargetRequest{
		Target: effectivePaneTarget(target, rd),
		Force:  force,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	return 0, nil
}

func muxCmdSwapPane(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux swap-pane", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	var src string
	fs.StringVar(&src, "s", "", "source pane (defaults to active pane)")
	fs.StringVar(&src, "source", "", "source pane (defaults to active pane)")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	dst := g.Target
	if len(posArgs) >= 2 && src == "" && dst == "" {
		src, dst = posArgs[0], posArgs[1]
	} else if len(posArgs) >= 1 && dst == "" {
		dst = posArgs[0]
	}
	if strings.TrimSpace(dst) == "" {
		return 1, errors.New("swap-pane requires a target pane (e.g. dodo mux swap-pane w1:t1:p2 or swap-pane w1:t1:p1 w1:t1:p2)")
	}
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var resp daemon.MuxOKResponse
	if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxSwapPane, daemon.MuxSwapPaneRequest{
		Source: effectivePaneTarget(src, rd),
		Target: dst,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	return 0, nil
}

func muxCmdPermissions(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux permissions", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return 1, err
	}
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var resp daemon.MuxPermissionsResponse
	if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxPermissions, daemon.MuxPermissionsRequest{
		Target: strings.TrimSpace(g.Target),
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	if len(resp.Permissions) == 0 {
		fmt.Fprintln(env.Stdout, "No pending permission requests.")
		return 0, nil
	}
	tw := tabwriter.NewWriter(env.Stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tPANE\tAGENT\tTOOL\tTITLE\tDETAIL")
	for _, p := range resp.Permissions {
		paneLbl := fmt.Sprintf("p%d", p.PaneID)
		if p.WorkspaceID > 0 {
			paneLbl = fmt.Sprintf("w%d:p%d", p.WorkspaceID, p.PaneID)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", p.ID, paneLbl, p.AgentName, p.ToolName, p.Title, p.Detail)
	}
	return 0, tw.Flush()
}

func muxCmdApprove(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux approve", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	var permID string
	var allow, always, deny, cancelFlag bool
	fs.StringVar(&permID, "id", "", "specific permission ID (defaults to oldest pending)")
	fs.BoolVar(&allow, "allow", false, "allow once")
	fs.BoolVar(&always, "always", false, "allow always (when permitted)")
	fs.BoolVar(&deny, "deny", false, "reject permission request")
	fs.BoolVar(&deny, "reject", false, "reject permission request")
	fs.BoolVar(&cancelFlag, "cancel", false, "cancel permission request")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if permID == "" && len(posArgs) > 0 {
		permID = posArgs[0]
	}
	chosen := 0
	for _, b := range []bool{allow, always, deny, cancelFlag} {
		if b {
			chosen++
		}
	}
	if chosen > 1 {
		return 1, errors.New("approve accepts only one of --allow, --always, --deny, or --cancel")
	}
	decision := ""
	switch {
	case always:
		decision = "allow_always"
	case deny:
		decision = "reject"
	case cancelFlag:
		decision = "cancel"
	case allow:
		decision = "allow_once"
	default:
		return 1, errors.New("approve requires one of --allow, --always, --deny, or --cancel")
	}
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var resp daemon.MuxApproveResponse
	if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxApprove, daemon.MuxApproveRequest{
		Target:       strings.TrimSpace(g.Target),
		PermissionID: permID,
		Decision:     decision,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	paneLbl := fmt.Sprintf("p%d", resp.PaneID)
	if resp.WorkspaceID > 0 {
		paneLbl = fmt.Sprintf("w%d:p%d", resp.WorkspaceID, resp.PaneID)
	}
	fmt.Fprintf(env.Stdout, "%s %s on %s\n", resp.Decision, resp.PermissionID, paneLbl)
	return 0, nil
}

func muxCmdAgent(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux agent", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	var providerID string
	var followUp bool
	fs.StringVar(&providerID, "provider", "", "provider ID (for `agent model`)")
	fs.BoolVar(&followUp, "follow", false, "queue as follow-up after current turn (for `agent queue`)")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(posArgs) == 0 {
		return 1, errors.New("agent requires an operation: cancel|mode|model|switch|queue|clear|compact|rewind")
	}
	op := posArgs[0]
	val := strings.TrimSpace(strings.Join(posArgs[1:], " "))
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var resp daemon.MuxAgentResponse
	if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxAgent, daemon.MuxAgentRequest{
		Target:     strings.TrimSpace(g.Target),
		Op:         op,
		Value:      val,
		ProviderID: providerID,
		FollowUp:   followUp,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	if resp.Message != "" {
		fmt.Fprintln(env.Stdout, resp.Message)
	} else if resp.Mode != "" {
		fmt.Fprintln(env.Stdout, resp.Mode)
	} else if resp.Model != "" {
		fmt.Fprintln(env.Stdout, resp.Model)
	} else if resp.AgentID != "" {
		fmt.Fprintln(env.Stdout, resp.AgentID)
	}
	return 0, nil
}

func muxCmdOpen(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux open", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(posArgs) == 0 {
		return 1, errors.New("open requires a file path (e.g. dodo mux open main.go:42)")
	}
	pathSpec := posArgs[0]
	line := 0
	if idx := strings.LastIndexByte(pathSpec, ':'); idx > 0 {
		if n, err := strconv.Atoi(pathSpec[idx+1:]); err == nil && n > 0 {
			line = n
			pathSpec = pathSpec[:idx]
		}
	}
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var resp daemon.MuxOpenResponse
	if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxOpen, daemon.MuxOpenRequest{
		Target: strings.TrimSpace(g.Target),
		Path:   pathSpec,
		Line:   line,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	paneLbl := fmt.Sprintf("p%d", resp.PaneID)
	if resp.WorkspaceID > 0 {
		paneLbl = fmt.Sprintf("w%d:p%d", resp.WorkspaceID, resp.PaneID)
	}
	fmt.Fprintf(env.Stdout, "opened %s in %s\n", resp.Path, paneLbl)
	return 0, nil
}

func muxCmdDumpLayout(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux dump-layout", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	var ws string
	fs.StringVar(&ws, "w", "", "target workspace")
	fs.StringVar(&ws, "workspace", "", "target workspace")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if ws == "" && len(posArgs) > 0 {
		ws = posArgs[0]
	}
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var spec daemon.MuxLayoutSpec
	if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxDumpLayout, daemon.MuxTargetRequest{
		Target: ws,
	}, &spec); err != nil {
		return 1, err
	}
	return 0, writeJSON(env.Stdout, spec)
}

func muxCmdApplyLayout(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux apply", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	var ws string
	var newWS, force bool
	fs.StringVar(&ws, "w", "", "target workspace")
	fs.StringVar(&ws, "workspace", "", "target workspace")
	fs.BoolVar(&newWS, "new-workspace", false, "create a new workspace instead of replacing current workspace tabs")
	fs.BoolVar(&force, "f", false, "force replace busy agents/terminals in target workspace")
	fs.BoolVar(&force, "force", false, "force replace busy agents/terminals in target workspace")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(posArgs) == 0 {
		return 1, errors.New("apply requires a layout JSON file path (or '-' for stdin)")
	}
	var raw []byte
	if posArgs[0] == "-" {
		raw, err = io.ReadAll(env.Stdin)
	} else {
		raw, err = os.ReadFile(posArgs[0])
	}
	if err != nil {
		return 1, err
	}
	var spec daemon.MuxLayoutSpec
	if err := json.Unmarshal(raw, &spec); err != nil {
		return 1, fmt.Errorf("invalid layout JSON: %w", err)
	}
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	var resp daemon.MuxApplyLayoutResponse
	if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxApplyLayout, daemon.MuxApplyLayoutRequest{
		Workspace:    ws,
		NewWorkspace: newWS,
		Force:        force,
		Spec:         spec,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	wsRef := resp.Workspace.Ref
	if wsRef == "" {
		wsRef = fmt.Sprintf("w%d", resp.Workspace.ID)
	}
	fmt.Fprintf(env.Stdout, "applied layout to workspace %s (%s, %d tab(s), %d pane(s))\n",
		wsRef, resp.Workspace.Title, len(resp.Workspace.Tabs), len(resp.Workspace.Panes))
	return 0, nil
}

func muxCmdBatch(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux batch", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	var stopOnError bool
	var timeoutStr string
	fs.BoolVar(&stopOnError, "stop-on-error", false, "stop executing remaining batch items after first error")
	fs.StringVar(&timeoutStr, "timeout", "60s", "batch RPC timeout (default 60s)")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	timeout, err := parseFlexibleDuration(timeoutStr, 60*time.Second)
	if err != nil {
		return 1, err
	}
	var r io.Reader = env.Stdin
	if len(posArgs) > 0 && posArgs[0] != "-" {
		f, err := os.Open(posArgs[0])
		if err != nil {
			return 1, err
		}
		defer f.Close()
		r = f
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return 1, err
	}
	items, err := parseMuxBatchItems(data)
	if err != nil {
		return 1, err
	}
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout+5*time.Second)
	defer cancel()
	var resp daemon.MuxBatchResponse
	if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxBatch, daemon.MuxBatchRequest{
		Items:       items,
		StopOnError: stopOnError,
	}, &resp); err != nil {
		return 1, err
	}
	if err := writeJSON(env.Stdout, resp); err != nil {
		return 1, err
	}
	if !resp.OK {
		return 1, nil
	}
	return 0, nil
}

func parseMuxBatchItems(data []byte) ([]daemon.MuxBatchItem, error) {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" {
		return nil, errors.New("batch input is empty")
	}
	// Accept either a JSON array of items or newline-delimited JSON objects (JSONL).
	if strings.HasPrefix(trimmed, "[") {
		var items []daemon.MuxBatchItem
		if err := json.Unmarshal([]byte(trimmed), &items); err != nil {
			return nil, fmt.Errorf("invalid batch JSON array: %w", err)
		}
		return items, nil
	}
	var items []daemon.MuxBatchItem
	sc := bufio.NewScanner(strings.NewReader(trimmed))
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	lineNo := 0
	for sc.Scan() {
		lineNo++
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "//") {
			continue
		}
		var item daemon.MuxBatchItem
		if err := json.Unmarshal([]byte(line), &item); err != nil {
			return nil, fmt.Errorf("invalid batch JSONL line %d: %w", lineNo, err)
		}
		if strings.TrimSpace(item.Action) == "" {
			return nil, fmt.Errorf("batch line %d missing action", lineNo)
		}
		items = append(items, item)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return items, nil
}

func muxCmdSaveSession(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux save-session", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	var outPath string
	fs.StringVar(&outPath, "out", "", "optional custom snapshot output path")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return 1, err
	}
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var resp daemon.MuxSessionSnapshotResponse
	if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxSaveSession, daemon.MuxSessionSnapshotRequest{
		Path: outPath,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	fmt.Fprintf(env.Stdout, "saved session snapshot (%d workspace(s), %d tab(s), %d pane(s), %d hidden) -> %s\n",
		resp.Workspaces, resp.Tabs, resp.Panes, resp.HiddenPanes, resp.Path)
	return 0, nil
}

func muxCmdRestoreSession(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux restore-session", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	var inPath string
	var force bool
	fs.StringVar(&inPath, "file", "", "optional custom snapshot file path")
	fs.BoolVar(&force, "force", false, "force restore even if panes are busy")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return 1, err
	}
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var resp daemon.MuxSessionSnapshotResponse
	if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxRestoreSession, daemon.MuxSessionSnapshotRequest{
		Path:  inPath,
		Force: force,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	fmt.Fprintf(env.Stdout, "restored session (%d workspace(s), %d tab(s), %d pane(s), %d hidden, %d agent(s) resumed)\n",
		resp.Workspaces, resp.Tabs, resp.Panes, resp.HiddenPanes, resp.Resumed)
	for _, w := range resp.Warnings {
		fmt.Fprintf(env.Stderr, "warning: %s\n", w)
	}
	return 0, nil
}

func muxCmdRestart(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux restart", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	var force bool
	fs.BoolVar(&force, "force", false, "force stop active daemon after saving session snapshot (bypasses unsaved-buffer check)")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return 1, err
	}
	if !daemon.Supported() {
		return 1, daemon.ErrUnsupported
	}
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	// 1. Persist full workbench snapshot before stopping old daemon (bounded timeout).
	saveCtx, saveCancel := context.WithTimeout(context.Background(), 10*time.Second)
	var saveResp daemon.MuxSessionSnapshotResponse
	if err := daemon.Control(saveCtx, rd.SocketPath, daemon.ActionMuxSaveSession, daemon.MuxSessionSnapshotRequest{}, &saveResp); err != nil {
		if !g.JSON {
			fmt.Fprintf(env.Stderr, "warning: pre-restart snapshot save failed (older daemon?): %v\n", err)
		}
	}
	saveCancel()
	// 2. Stop existing daemon cleanly (synthesizing Info when resolved via --socket/env).
	var targetInfo *daemon.Info
	if runtimeDir, rerr := daemon.RuntimeDir(g.ConfigPath); rerr == nil {
		if list, lerr := daemon.ListInDir(runtimeDir); lerr == nil {
			for i := range list {
				if list[i].SocketPath == rd.SocketPath || (rd.DaemonID != "" && list[i].ID == rd.DaemonID) {
					targetInfo = &list[i]
					break
				}
			}
		}
	}
	root := rd.Root
	if targetInfo == nil {
		info := daemon.Info{
			ID:         rd.DaemonID,
			SocketPath: rd.SocketPath,
			Root:       rd.Root,
		}
		if resp, perr := daemon.Ping(rd.SocketPath, 2*time.Second); perr == nil {
			if info.ID == "" {
				info.ID = resp.ID
			}
			info.PID = resp.PID
			if info.Root == "" {
				info.Root = resp.Root
			}
			info.SafeShutdown = resp.SafeShutdown
			info.IdleShutdown = resp.IdleShutdown
		}
		targetInfo = &info
	}
	if root == "" {
		root = targetInfo.Root
	}
	if err := daemon.StopDaemonWithOptions(*targetInfo, daemon.ShutdownOptions{
		Force:       force,
		KeepSession: true,
		Timeout:     5 * time.Second,
	}); err != nil {
		return 1, fmt.Errorf("stop existing daemon %s: %w", targetInfo.ID, err)
	}
	// 3. Spawn replacement daemon with current binary (auto-restores saved snapshot).
	startGlobals := g
	startGlobals.DaemonID = ""
	startGlobals.SocketPath = ""
	if root != "" {
		startGlobals.Dir = root
	}
	return muxCmdStart(startGlobals, []string{"--restore-session"}, env)
}

func muxCmdBalanceLayout(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux balance", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return 1, err
	}
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var resp daemon.MuxOKResponse
	if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxBalanceLayout, daemon.MuxTargetRequest{Target: g.Target}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	wsRef := resp.WorkspaceRef
	if wsRef == "" {
		wsRef = fmt.Sprintf("w%d", resp.WorkspaceID)
	}
	fmt.Fprintf(env.Stdout, "balanced layout in workspace %s\n", wsRef)
	return 0, nil
}

func muxCmdBreakPane(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux break-pane", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	var title string
	fs.StringVar(&title, "title", "", "optional new tab title")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	target := g.Target
	if target == "" && len(posArgs) > 0 {
		target = posArgs[0]
	}
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var resp daemon.MuxBreakPaneResponse
	if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxBreakPane, daemon.MuxBreakPaneRequest{
		Target: effectivePaneTarget(target, rd),
		Title:  title,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	paneRef := resp.Pane.Ref
	if paneRef == "" {
		paneRef = fmt.Sprintf("p%d", resp.Pane.PaneID)
	}
	tabRef := resp.Tab.Ref
	if tabRef == "" {
		tabRef = fmt.Sprintf("t%d", resp.Tab.ID)
	}
	fmt.Fprintf(env.Stdout, "broke pane %s into tab %s (%s)\n", paneRef, tabRef, resp.Tab.Title)
	return 0, nil
}

func muxCmdJoinPane(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux join-pane", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	var src, axis string
	var ratio float64
	var before bool
	fs.StringVar(&src, "s", "", "source pane target")
	fs.StringVar(&src, "source", "", "source pane target")
	fs.StringVar(&axis, "axis", "horizontal", "split axis (horizontal|vertical)")
	fs.Float64Var(&ratio, "ratio", 0.5, "split ratio (0.15..0.85)")
	fs.BoolVar(&before, "before", false, "insert before destination pane")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	dst := g.Target
	if src == "" && len(posArgs) > 0 {
		src = posArgs[0]
	}
	if dst == "" && len(posArgs) > 1 {
		dst = posArgs[1]
	}
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var resp daemon.MuxOKResponse
	if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxJoinPane, daemon.MuxJoinPaneRequest{
		Source: src,
		Target: dst,
		Axis:   axis,
		Ratio:  ratio,
		Before: before,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	paneRef := resp.PaneRef
	if paneRef == "" {
		if resp.WorkspaceID > 0 {
			paneRef = fmt.Sprintf("w%d:p%d", resp.WorkspaceID, resp.PaneID)
		} else {
			paneRef = fmt.Sprintf("p%d", resp.PaneID)
		}
	}
	fmt.Fprintf(env.Stdout, "joined pane %s\n", paneRef)
	return 0, nil
}

func muxCmdSyncInput(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux sync-panes", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	var on, off bool
	fs.BoolVar(&on, "on", false, "enable synchronize-panes")
	fs.BoolVar(&off, "off", false, "disable synchronize-panes")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return 1, err
	}
	mode := "toggle"
	if on {
		mode = "on"
	} else if off {
		mode = "off"
	}
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var resp daemon.MuxSyncInputResponse
	if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxSyncInput, daemon.MuxSyncInputRequest{
		Target: g.Target,
		Mode:   mode,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	state := "off"
	if resp.SyncInput {
		state = "on"
	}
	fmt.Fprintf(env.Stdout, "synchronize-panes %s (w%d:t%d)\n", state, resp.WorkspaceID, resp.TabID)
	return 0, nil
}

func muxCmdPopup(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux popup", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	var cwd, title string
	var widthPct, heightPct int
	var toggle, closePopup, keepOpen bool
	fs.StringVar(&cwd, "cwd", "", "working directory for popup process")
	fs.StringVar(&cwd, "c", "", "working directory for popup process (shorthand)")
	fs.StringVar(&title, "title", "", "popup window title")
	fs.IntVar(&widthPct, "width", 84, "popup width percentage (25..98)")
	fs.IntVar(&heightPct, "height", 78, "popup height percentage (25..95)")
	fs.BoolVar(&toggle, "toggle", false, "toggle existing popup visibility")
	fs.BoolVar(&closePopup, "close", false, "close and destroy popup")
	fs.BoolVar(&keepOpen, "keep-open", false, "keep popup open after command exits")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	cmdStr := strings.Join(posArgs, " ")
	var closeOnExit *bool
	if keepOpen {
		v := false
		closeOnExit = &v
	}
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var resp daemon.MuxPopupResponse
	if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxPopup, daemon.MuxPopupRequest{
		Target:      g.Target,
		Cmd:         cmdStr,
		Dir:         cwd,
		Title:       title,
		WidthPct:    widthPct,
		HeightPct:   heightPct,
		CloseOnExit: closeOnExit,
		Toggle:      toggle,
		Close:       closePopup,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	if !resp.Visible {
		fmt.Fprintf(env.Stdout, "popup closed/hidden in workspace w%d\n", resp.WorkspaceID)
	} else if resp.Pane != nil {
		ref := resp.Pane.Ref
		if ref == "" {
			ref = fmt.Sprintf("p%d", resp.Pane.PaneID)
		}
		fmt.Fprintf(env.Stdout, "popup %s open in workspace w%d (%s)\n", ref, resp.WorkspaceID, resp.Pane.Title)
	}
	return 0, nil
}

func muxCmdScripts(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux scripts", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	var ws string
	var noDiscover bool
	fs.StringVar(&ws, "w", "", "target workspace (e.g. w1 or title)")
	fs.StringVar(&ws, "workspace", "", "target workspace (e.g. w1 or title)")
	fs.BoolVar(&noDiscover, "no-discover", false, "show only scripts explicitly declared in config")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0, nil
		}
		return 1, err
	}
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	inc := !noDiscover
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var resp daemon.MuxScriptsResponse
	if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxScripts, daemon.MuxScriptsRequest{
		Workspace:         ws,
		IncludeDiscovered: &inc,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	if len(resp.Scripts) == 0 {
		fmt.Fprintf(env.Stdout, "No project scripts found in %s (%s).\n", resp.WorkspaceRef, resp.WorkspaceRoot)
		return 0, nil
	}
	tw := tabwriter.NewWriter(env.Stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tMODE\tSOURCE\tTRUSTED\tCOMMAND")
	for _, sc := range resp.Scripts {
		tr := "yes"
		if !sc.Trusted {
			tr = "no"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", sc.Name, sc.Mode, sc.Source, tr, sc.Cmd)
	}
	return 0, tw.Flush()
}

func muxCmdRunScript(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux run-script", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	var ws, timeoutStr string
	var restart, popup, inPane, wait, noDiscover, allowUntrusted bool
	fs.StringVar(&ws, "w", "", "target workspace (e.g. w1 or title)")
	fs.StringVar(&ws, "workspace", "", "target workspace (e.g. w1 or title)")
	fs.BoolVar(&restart, "restart", false, "restart an already-running service script pane")
	fs.BoolVar(&popup, "popup", false, "run script in a floating popup terminal")
	fs.BoolVar(&inPane, "in-pane", false, "run inside a managed terminal pane (even with --wait)")
	fs.BoolVar(&wait, "wait", false, "wait for script completion and print output/exit code")
	fs.StringVar(&timeoutStr, "timeout", "", "timeout duration when --wait is set (e.g. 5m)")
	fs.BoolVar(&noDiscover, "no-discover", false, "only resolve scripts explicitly declared in config")
	fs.BoolVar(&allowUntrusted, "allow-untrusted", false, "allow running a discovered script in an untrusted workspace")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0, nil
		}
		return 1, err
	}
	if len(posArgs) == 0 {
		return 1, errors.New("script name is required (use 'dodo mux scripts' to list available scripts)")
	}
	name := strings.TrimSpace(posArgs[0])
	timeoutDur, err := parseFlexibleDuration(timeoutStr, 5*time.Minute)
	if err != nil {
		return 1, err
	}
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	allowDisc := !noDiscover
	rpcTimeout := 15 * time.Second
	if wait {
		rpcTimeout = timeoutDur + 10*time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), rpcTimeout)
	defer cancel()
	var resp daemon.MuxRunScriptResponse
	if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxRunScript, daemon.MuxRunScriptRequest{
		Workspace:         ws,
		Name:              name,
		Restart:           restart,
		Popup:             popup,
		InPane:            inPane,
		Wait:              wait,
		TimeoutMs:         int(timeoutDur.Milliseconds()),
		AllowDiscovered:   &allowDisc,
		AllowUntrustedRun: allowUntrusted,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		if err := writeJSON(env.Stdout, resp); err != nil {
			return 1, err
		}
		if resp.ExitCode != nil && *resp.ExitCode != 0 {
			return *resp.ExitCode, nil
		}
		return 0, nil
	}
	if wait {
		if resp.Output != "" {
			fmt.Fprint(env.Stdout, resp.Output)
			if !strings.HasSuffix(resp.Output, "\n") {
				fmt.Fprintln(env.Stdout)
			}
		}
		if resp.ExitCode != nil && *resp.ExitCode != 0 {
			return *resp.ExitCode, nil
		}
		return 0, nil
	}
	if resp.Popup {
		fmt.Fprintf(env.Stdout, "script %s started in popup (%s)\n", resp.Script.Name, resp.WorkspaceRef)
		return 0, nil
	}
	action := "started"
	if resp.Reused {
		action = "focused/reused"
		if restart {
			action = "restarted"
		}
	}
	fmt.Fprintf(env.Stdout, "script %s %s in %s (%s)\n", resp.Script.Name, action, resp.PaneRef, resp.Script.Cmd)
	return 0, nil
}

func muxCmdPrompt(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux prompt", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	var wait, capture, joinWrapped bool
	var timeoutStr, stallStr string
	var scrollback, lastLines int
	fs.BoolVar(&wait, "wait", false, "wait for turn completion, blocking approval (exit 10), stall (exit 11), error (exit 12), or timeout (exit 124)")
	fs.StringVar(&timeoutStr, "timeout", "10m", "wait timeout when --wait is set (default 10m)")
	fs.StringVar(&stallStr, "stall", "", "mark stalled (exit 11) if busy with no activity for duration (e.g. 120s)")
	fs.BoolVar(&capture, "capture", false, "include captured reply/screen output")
	fs.BoolVar(&joinWrapped, "J", false, "join soft-wrapped lines when capturing")
	fs.IntVar(&scrollback, "S", 0, "scrollback lines to capture")
	fs.IntVar(&lastLines, "n", 0, "last N lines to capture")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0, nil
		}
		return 1, err
	}
	promptText := strings.TrimSpace(strings.Join(posArgs, " "))
	if promptText == "" {
		return 1, errors.New("prompt text is required")
	}
	timeoutDur, err := parseFlexibleDuration(timeoutStr, 10*time.Minute)
	if err != nil {
		return 1, err
	}
	stallDur, err := parseFlexibleDuration(stallStr, 0)
	if err != nil {
		return 1, err
	}
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	rpcTimeout := 15 * time.Second
	if wait {
		rpcTimeout = timeoutDur + 10*time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), rpcTimeout)
	defer cancel()
	var resp daemon.MuxPromptResponse
	if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxPrompt, daemon.MuxPromptRequest{
		Target:          effectivePaneTarget(g.Target, rd),
		Prompt:          promptText,
		Wait:            wait,
		TimeoutMs:       int(timeoutDur / time.Millisecond),
		StallMs:         int(stallDur / time.Millisecond),
		Capture:         capture,
		ScrollbackLines: scrollback,
		LastLines:       lastLines,
		JoinWrapped:     joinWrapped,
	}, &resp); err != nil {
		return 1, err
	}
	exitCode := muxExitCodeForState(resp.State)
	if g.JSON {
		return exitCode, writeJSON(env.Stdout, resp)
	}
	switch resp.State {
	case "blocked":
		src := "unknown"
		summary := ""
		if resp.BlockInfo != nil {
			if resp.BlockInfo.Source != "" {
				src = resp.BlockInfo.Source
			}
			summary = resp.BlockInfo.Summary
		}
		if summary != "" {
			fmt.Fprintf(env.Stdout, "blocked (%s) on %s: %s\n", src, resp.PaneRef, summary)
		} else {
			fmt.Fprintf(env.Stdout, "blocked (%s) on %s\n", src, resp.PaneRef)
		}
	case "stalled":
		silentMs := int64(0)
		if resp.StallInfo != nil {
			silentMs = resp.StallInfo.SilentMs
		}
		fmt.Fprintf(env.Stdout, "stalled on %s (no activity for %dms)\n", resp.PaneRef, silentMs)
	case "error":
		fmt.Fprintf(env.Stdout, "error on %s: %s\n", resp.PaneRef, resp.ErrorMessage)
	case "timeout":
		fmt.Fprintf(env.Stdout, "timeout on %s after %dms\n", resp.PaneRef, resp.ElapsedMs)
	case "sent":
		fmt.Fprintf(env.Stdout, "sent to %s\n", resp.PaneRef)
	default:
		if (capture || wait) && resp.Reply != "" {
			fmt.Fprintln(env.Stdout, resp.Reply)
		} else {
			fmt.Fprintf(env.Stdout, "%s on %s (%dms)\n", resp.State, resp.PaneRef, resp.ElapsedMs)
		}
	}
	return exitCode, nil
}

func muxCmdPorts(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux ports", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	var ws string
	var allDaemons bool
	fs.StringVar(&ws, "w", "", "filter by workspace (e.g. w1 or title)")
	fs.StringVar(&ws, "workspace", "", "filter by workspace (e.g. w1 or title)")
	fs.BoolVar(&allDaemons, "all", false, "aggregate listening ports across all running daemons")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0, nil
		}
		return 1, err
	}

	var allPorts []daemon.MuxPortInfo
	var singleResp daemon.MuxPortsResponse

	if allDaemons {
		list, err := daemon.List(g.ConfigPath)
		if err != nil {
			return 1, err
		}
		for _, info := range list {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			var resp daemon.MuxPortsResponse
			err := daemon.Control(ctx, info.SocketPath, daemon.ActionMuxPorts, daemon.MuxPortsRequest{Workspace: ws}, &resp)
			cancel()
			if err != nil {
				continue
			}
			allPorts = append(allPorts, resp.Ports...)
		}
		singleResp = daemon.MuxPortsResponse{Ports: allPorts}
	} else {
		rd, err := resolveMuxDaemon(g)
		if err != nil {
			return 1, err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxPorts, daemon.MuxPortsRequest{Workspace: ws}, &singleResp); err != nil {
			return 1, err
		}
		allPorts = singleResp.Ports
	}

	if g.JSON {
		return 0, writeJSON(env.Stdout, singleResp)
	}
	if len(allPorts) == 0 {
		fmt.Fprintln(env.Stdout, "No listening TCP ports detected in managed terminal panes.")
		return 0, nil
	}
	tw := tabwriter.NewWriter(env.Stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "PORT\tPROTO\tADDRESS\tPID\tPROCESS\tWS\tPANE\tURL")
	for _, pt := range allPorts {
		wsLbl := pt.WorkspaceRef
		if pt.WorkspaceTitle != "" {
			wsLbl += ":" + pt.WorkspaceTitle
		}
		url := pt.URL
		if url == "" {
			url = "-"
		}
		proc := pt.Process
		if proc == "" {
			proc = "-"
		}
		fmt.Fprintf(tw, "%d\t%s\t%s\t%d\t%s\t%s\t%s\t%s\n", pt.Port, pt.Proto, pt.Address, pt.PID, proc, wsLbl, pt.PaneRef, url)
	}
	return 0, tw.Flush()
}

func muxCmdPS(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux ps", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	var ws string
	var allDaemons, noPorts, noCache bool
	fs.StringVar(&ws, "w", "", "filter by workspace (e.g. w1 or title)")
	fs.StringVar(&ws, "workspace", "", "filter by workspace (e.g. w1 or title)")
	fs.BoolVar(&allDaemons, "all", false, "aggregate worktrees across all running daemons")
	fs.BoolVar(&noPorts, "no-ports", false, "skip listening port scanning")
	fs.BoolVar(&noCache, "no-cache", false, "bypass 2s overview cache")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0, nil
		}
		return 1, err
	}

	incPorts := !noPorts
	var workspaces []daemon.MuxWorkspacePSInfo
	var singleResp daemon.MuxPSResponse

	if allDaemons {
		list, err := daemon.List(g.ConfigPath)
		if err != nil {
			return 1, err
		}
		for _, info := range list {
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			var resp daemon.MuxPSResponse
			err := daemon.Control(ctx, info.SocketPath, daemon.ActionMuxPS, daemon.MuxPSRequest{
				Workspace:    ws,
				IncludePorts: &incPorts,
				NoCache:      noCache,
			}, &resp)
			cancel()
			if err != nil {
				continue
			}
			workspaces = append(workspaces, resp.Workspaces...)
		}
		singleResp = daemon.MuxPSResponse{Workspaces: workspaces}
	} else {
		rd, err := resolveMuxDaemon(g)
		if err != nil {
			return 1, err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxPS, daemon.MuxPSRequest{
			Workspace:    ws,
			IncludePorts: &incPorts,
			NoCache:      noCache,
		}, &singleResp); err != nil {
			return 1, err
		}
		workspaces = singleResp.Workspaces
	}

	if g.JSON {
		return 0, writeJSON(env.Stdout, singleResp)
	}
	if len(workspaces) == 0 {
		fmt.Fprintln(env.Stdout, "No active workspaces.")
		return 0, nil
	}
	tw := tabwriter.NewWriter(env.Stdout, 0, 2, 2, ' ', 0)
	if allDaemons {
		fmt.Fprintln(tw, "DAEMON\tREF\tTITLE\tBRANCH\tGIT\tAGENT\tDIFF\tPORTS\tDETAIL")
	} else {
		fmt.Fprintln(tw, "REF\tTITLE\tBRANCH\tGIT\tAGENT\tDIFF\tPORTS\tDETAIL")
	}
	for _, w := range workspaces {
		ref := w.Ref
		if w.Active {
			ref += "*"
		}
		branch := w.Branch
		if branch == "" {
			branch = "-"
		}
		var gitParts []string
		if w.Dirty {
			gitParts = append(gitParts, fmt.Sprintf("±%d", w.DirtyFiles))
		} else {
			gitParts = append(gitParts, "clean")
		}
		if w.Ahead > 0 {
			gitParts = append(gitParts, fmt.Sprintf("↑%d", w.Ahead))
		}
		if w.Behind > 0 {
			gitParts = append(gitParts, fmt.Sprintf("↓%d", w.Behind))
		}
		if w.MergeConflicts {
			gitParts = append(gitParts, "!conflict")
		}
		gitCol := strings.Join(gitParts, " ")

		agCol := w.AgentState
		if w.AgentState == "blocked" && w.BlockSource != "" {
			agCol = fmt.Sprintf("blocked(%s)", w.BlockSource)
		} else if w.AgentState == "running" && w.RunningAgents > 0 {
			agCol = fmt.Sprintf("running(%d)", w.RunningAgents)
		}

		diffCol := "-"
		if w.PendingReviews > 0 {
			diffCol = fmt.Sprintf("Δ%d", w.PendingReviews)
		}

		portCol := "-"
		if len(w.Ports) > 0 {
			ps := make([]string, 0, len(w.Ports))
			for _, pt := range w.Ports {
				ps = append(ps, fmt.Sprintf(":%d", pt.Port))
			}
			portCol = strings.Join(ps, ",")
		}

		detail := w.BlockSummary
		if detail == "" && w.SetupState != "" && w.SetupState != "ok" {
			detail = "setup:" + w.SetupState
		}
		if detail == "" {
			detail = w.Root
		}
		if allDaemons {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", w.DaemonID, ref, w.Title, branch, gitCol, agCol, diffCol, portCol, detail)
		} else {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", ref, w.Title, branch, gitCol, agCol, diffCol, portCol, detail)
		}
	}
	return 0, tw.Flush()
}

var paneRefTabPrefix = regexp.MustCompile(`^(w[0-9]+:t[0-9]+):p[0-9]+$`)

// paneRefToTabRef maps a scoped pane ref (w1:t2:p3) to its tab ref (w1:t2);
// any other target is returned unchanged.
func paneRefToTabRef(target string) string {
	t := strings.TrimSpace(target)
	if m := paneRefTabPrefix.FindStringSubmatch(strings.ToLower(t)); m != nil {
		return m[1]
	}
	return t
}

var tabTargetRef = regexp.MustCompile(`^(w[0-9]+:)?t[0-9]+$`)

// isTabTarget reports whether target already names a tab (scoped/unscoped tab
// ref or tab UID) rather than a pane target that must be resolved.
func isTabTarget(target string) bool {
	t := strings.ToLower(strings.TrimSpace(target))
	return strings.HasPrefix(t, "tb_") || tabTargetRef.MatchString(t)
}

// resolvePaneTabRef asks the daemon to resolve any pane target (pane ref,
// pane UID, term, agent, w1:term, ...) with the same rules as other mux
// subcommands, and returns the ref of the tab containing it.
func resolvePaneTabRef(ctx context.Context, sock, wsFilter, target string) (string, error) {
	t := strings.TrimSpace(target)
	if wsFilter != "" && !strings.Contains(t, ":") && !strings.HasPrefix(strings.ToLower(t), "pn_") {
		t = wsFilter + ":" + t
	}
	var cap daemon.MuxCaptureResponse
	if err := daemon.Control(ctx, sock, daemon.ActionMuxCapture, daemon.MuxCaptureRequest{Target: t, LastLines: 1}, &cap); err != nil {
		return "", fmt.Errorf("resolve -t %s: %w", target, err)
	}
	if cap.TabRef == "" {
		return "", fmt.Errorf("resolve -t %s: daemon returned no tab", target)
	}
	return cap.TabRef, nil
}
