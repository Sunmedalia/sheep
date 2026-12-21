package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"dodo/internal/config"
	"dodo/internal/daemon"
	"dodo/internal/group"
)

func runGroupCLI(args []string) (int, error) {
	return runGroupCLIWithGlobals(muxGlobalOpts{ConfigPath: config.ResolveGlobalConfigPath("")}, args, defaultMuxCLIEnv())
}

func runGroupCLIWithGlobals(globals muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	globals, args = peelGroupGlobals(globals, args)
	if len(args) == 0 {
		return groupCmdList(globals, nil, env)
	}
	sub := strings.ToLower(strings.TrimSpace(args[0]))
	subArgs := args[1:]
	switch sub {
	case "help", "-h", "--help":
		printGroupHelp(env.Stdout)
		return 0, nil
	case "presets":
		return groupCmdPresets(globals, subArgs, env)
	case "create", "new":
		return groupCmdCreate(globals, subArgs, env)
	case "list", "ls":
		return groupCmdList(globals, subArgs, env)
	case "archive":
		return groupCmdSetArchived(globals, true, subArgs, env)
	case "unarchive":
		return groupCmdSetArchived(globals, false, subArgs, env)
	case "show", "get", "info":
		return groupCmdShow(globals, subArgs, env)
	case "delete", "rm", "del":
		return groupCmdDelete(globals, subArgs, env)
	case "topic":
		return groupCmdTopic(globals, subArgs, env)
	case "policy":
		return groupCmdPolicy(globals, subArgs, env)
	case "candidates", "agents", "discover":
		return groupCmdCandidates(globals, subArgs, env)
	case "add", "join":
		return groupCmdAdd(globals, subArgs, env)
	case "edit", "update-member":
		return groupCmdEditMember(globals, subArgs, env)
	case "member":
		return groupCmdMember(globals, subArgs, env)
	case "remove", "leave", "kick":
		return groupCmdRemove(globals, subArgs, env)
	case "send", "post":
		return groupCmdSend(globals, subArgs, env)
	case "reply", "respond":
		return groupCmdReply(globals, subArgs, env)
	case "round", "summarize":
		return groupCmdRound(globals, sub, subArgs, env)
	case "critique":
		return groupCmdCritique(globals, subArgs, env)
	case "council":
		return groupCmdCouncil(globals, subArgs, env)
	case "decisions":
		return groupCmdDecisions(globals, subArgs, env)
	case "decision":
		return groupCmdDecision(globals, subArgs, env)
	case "history", "log", "messages":
		return groupCmdHistory(globals, subArgs, env)
	case "search", "find":
		return groupCmdSearch(globals, subArgs, env)
	case "continue", "resume":
		return groupCmdContinue(globals, subArgs, env)
	case "stop", "cancel":
		return groupCmdStop(globals, subArgs, env)
	case "compact":
		return groupCmdCompact(globals, subArgs, env)
	case "clear":
		return groupCmdClear(globals, subArgs, env)
	case "export":
		return groupCmdExport(globals, subArgs, env)
	case "watch", "tail", "follow":
		return groupCmdWatch(globals, subArgs, env)
	default:
		return 1, fmt.Errorf("unknown group subcommand %q (run 'dodo group help')", sub)
	}
}

func peelGroupGlobals(g muxGlobalOpts, args []string) (muxGlobalOpts, []string) {
	var rest []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			rest = append(rest, args[i:]...)
			break
		}
		switch {
		case a == "--json":
			g.JSON = true
		case a == "--socket" && i+1 < len(args):
			i++
			g.SocketPath = args[i]
		case strings.HasPrefix(a, "--socket="):
			g.SocketPath = strings.TrimPrefix(a, "--socket=")
		case a == "--daemon" && i+1 < len(args):
			i++
			g.DaemonID = args[i]
		case strings.HasPrefix(a, "--daemon="):
			g.DaemonID = strings.TrimPrefix(a, "--daemon=")
		case a == "--dir" && i+1 < len(args):
			i++
			g.Dir = args[i]
		case strings.HasPrefix(a, "--dir="):
			g.Dir = strings.TrimPrefix(a, "--dir=")
		case a == "--config" && i+1 < len(args):
			i++
			g.ConfigPath = args[i]
		case strings.HasPrefix(a, "--config="):
			g.ConfigPath = strings.TrimPrefix(a, "--config=")
		default:
			rest = append(rest, args[i:]...)
			return g, rest
		}
	}
	return g, rest
}

func printGroupHelp(w io.Writer) {
	fmt.Fprint(w, `Dodo Agent Group CLI — multi-agent @mention chat rooms

Usage:
  dodo group [global-flags] <command> [options] [args...]
  dodo mux group [global-flags] <command> [options] [args...]

Commands:
  presets                    List built-in and configured group presets
  create <name>              Create a group (--preset <id>, --topic, --max-hops 3, --mode parallel|sequential|independent)
  list                       List groups (--all | --archived)
  archive <group>            Cancel active dispatches and archive a group
  unarchive <group>          Restore an archived group
  show <group>               Show group details, members, policy, and active dispatches
  delete <group>             Delete a group (--yes)
  topic <group> "<topic>"    Update a group's topic
  policy <group>             Update routing & Loop Guard (--max-hops, --agent-mentions, --require-mention, --mode, --timeout)
  candidates [--group <g>]   Discover running agent panes, built-in dodo, and installed CLIs
  add <group>                Add member (--agent <id> | --pane <ref|uid>) [--as <alias>] [--role] [--worktree shared|new] [--model <id>] [--effort <level>] [--privilege-mode <mode>] [--visible]
  edit <group> <alias>       Edit member config ([--as <new>] [--role <text>] [--model <id|default>] [--effort <level|default>] [--privilege-mode <mode>] [--worktree shared|worktree] [--restart])
  remove <group> <alias>     Remove member (--close-pane for spawned members)
  send <group> "<msg>"       Send message with @mentions (--discuss for sequential replies, --reply-to, --stdin, --body-file, --wait, --timeout 5m)
  reply "<msg>"              Reply from member pane (--dispatch ID required, --handoff alias, --group, --reply-to, --stdin)
  round <group> [seq|code]   Show one discussion and all dispatch outcomes (default latest)
  summarize <group> @alias [seq|code]   Ask one member to summarize a finished round
  critique <group> [round] [--targets @a,@b] [--no-anonymous] [--json]   Run blind Stage 2 cross-critique
  council <group> --reviewers @a,@b --chair @c [--no-anonymous] [--wait] [--timeout 10m] "<prompt>"   Run 3-stage council
  decisions <group>          List pinned decisions (--round seq|code, --limit 20)
  decision <group> "<text>"  Record a human decision without waking agents (--round seq|code)
  history <group>            Print messages (--since <seq>, --before <seq>, --limit 50)
  search <group> <query>     Search messages by text, @alias, or code (--limit 30, --json)
  continue <group>           Resume a paused round (--round seq|code, --hops 3)
  stop <group> [@alias] [--round seq|code]      Cancel active dispatches
  compact <group> [@alias]   Compact spawned member sessions
  clear <group>              Clear messages and reset Loop Guard
  export <group>             Export group conversation as Markdown (--out <file>)
  watch <group>              Stream live group.* events

Round policy flags for create and policy:
  --max-dispatches N         Total invocations per discussion (default 12)
  --max-parallel N           Simultaneous invocations per group (default 3)
  --round-timeout N          Wall-clock deadline in seconds (default 600)
  --auto-mentions on|off     Dispatch ordinary mentions in explicit replies (default off)
  --agent-broadcast on|off   Allow an agent to hand off to all peers (default off)

Global Flags:
  --socket <path>            Explicit Dodo daemon Unix socket path
  --daemon <id>              Target Dodo daemon ID
  --dir <path>               Project directory to match a running Dodo daemon
  --json                     Emit machine-readable JSON output
`)
}

func callGroupRPC(g muxGlobalOpts, timeout time.Duration, req group.Request) (group.Response, error) {
	req.CallerPaneUID = strings.TrimSpace(os.Getenv("DODO_PANE_UID"))
	req.CallerPaneRef = strings.TrimSpace(os.Getenv("DODO_PANE_REF"))
	if g.ConfigPath == "" {
		g.ConfigPath = config.ResolveGlobalConfigPath("")
	}
	d, err := resolveMuxDaemon(g)
	if err != nil {
		return group.Response{}, err
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	var resp group.Response
	if err := daemon.Control(ctx, d.SocketPath, daemon.ActionMuxGroup, req, &resp); err != nil {
		return group.Response{}, err
	}
	return resp, nil
}

func newGroupFlagSet(name string, g muxGlobalOpts) (*flag.FlagSet, *muxGlobalOpts) {
	fs := flag.NewFlagSet("group "+name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	opts := g
	fs.StringVar(&opts.SocketPath, "socket", g.SocketPath, "")
	fs.StringVar(&opts.DaemonID, "daemon", g.DaemonID, "")
	fs.StringVar(&opts.Dir, "dir", g.Dir, "")
	fs.StringVar(&opts.ConfigPath, "config", g.ConfigPath, "")
	fs.BoolVar(&opts.JSON, "json", g.JSON, "")
	return fs, &opts
}

func printGroupJSON(w io.Writer, v any) (int, error) {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return 1, err
	}
	return 0, nil
}

func readGroupMessageBody(pos []string, useStdin bool, bodyFile string, stdin io.Reader) (string, error) {
	if strings.TrimSpace(bodyFile) != "" {
		data, err := os.ReadFile(strings.TrimSpace(bodyFile))
		if err != nil {
			return "", err
		}
		return string(data), nil
	}
	if useStdin || (len(pos) == 1 && pos[0] == "-") {
		if stdin == nil {
			return "", errors.New("stdin unavailable")
		}
		data, err := io.ReadAll(io.LimitReader(stdin, group.MaxMessageBytes+1))
		if err != nil {
			return "", err
		}
		return string(data), nil
	}
	if len(pos) > 0 {
		return strings.Join(pos, " "), nil
	}
	if stdin != nil && !isTerminalReader(stdin) {
		data, err := io.ReadAll(io.LimitReader(stdin, group.MaxMessageBytes+1))
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(string(data)) != "" {
			return string(data), nil
		}
	}
	return "", errors.New("message text is required (pass argument, --stdin, or --body-file)")
}

func parseOnOffBool(raw string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "on", "true", "1", "yes", "enable", "enabled":
		return true, nil
	case "off", "false", "0", "no", "disable", "disabled":
		return false, nil
	default:
		return false, fmt.Errorf("invalid boolean value %q (use on|off)", raw)
	}
}

func bindRoundPolicy(fs *flag.FlagSet, patch *group.PolicyPatch) {
	for name, field := range map[string]**int{"max-dispatches": &patch.MaxDispatchesPerRound, "max-parallel": &patch.MaxParallelAgents, "round-timeout": &patch.RoundTimeoutSec} {
		fs.Func(name, "positive integer", func(raw string) error {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 {
				return errors.New("expected a positive integer")
			}
			*field = &n
			return nil
		})
	}
	for name, field := range map[string]**bool{"auto-mentions": &patch.AutoAgentMentions, "agent-broadcast": &patch.AllowAgentBroadcast} {
		fs.Func(name, "on or off", func(raw string) error {
			v, err := parseOnOffBool(raw)
			if err == nil {
				*field = &v
			}
			return err
		})
	}
}

func printRoundPolicy(w io.Writer, p group.GroupPolicy) {
	fmt.Fprintf(w, "Round: maxDispatches=%d maxParallel=%d deadline=%ds autoMentions=%v agentBroadcast=%v\n", p.MaxDispatchesPerRound, p.MaxParallelAgents, p.RoundTimeoutSec, p.AutoAgentMentions, p.AllowAgentBroadcast)
}

func validateGroupMode(mode string) error {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case group.DispatchModeParallel, group.DispatchModeSequential, group.DispatchModeIndependent:
		return nil
	}
	return errors.New("expected --mode parallel, independent or sequential")
}

func groupCmdPresets(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("presets", g)
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return 1, err
	}
	resp, err := callGroupRPC(*opts, 0, group.Request{Op: "group.presets"})
	if err != nil {
		return 1, err
	}
	if opts.JSON {
		return printGroupJSON(env.Stdout, resp)
	}
	if len(resp.Presets) == 0 {
		fmt.Fprintln(env.Stdout, "No group presets available.")
		return 0, nil
	}
	for _, p := range resp.Presets {
		src := p.Source
		if src == "" {
			src = "builtin"
		}
		fmt.Fprintf(env.Stdout, "%-18s [%s]  %d member(s)", p.ID, src, len(p.Members))
		if p.Description != "" {
			fmt.Fprintf(env.Stdout, "  %s", p.Description)
		}
		fmt.Fprintln(env.Stdout)
		if p.Policy != nil && p.Policy.DispatchMode != nil {
			fmt.Fprintf(env.Stdout, "  mode=%s", *p.Policy.DispatchMode)
			if p.Policy.MaxAgentHops != nil {
				fmt.Fprintf(env.Stdout, " maxHops=%d", *p.Policy.MaxAgentHops)
			}
			if p.Policy.MaxParallelAgents != nil {
				fmt.Fprintf(env.Stdout, " maxParallel=%d", *p.Policy.MaxParallelAgents)
			}
			fmt.Fprintln(env.Stdout)
		}
		for _, m := range p.Members {
			label := m.Alias
			if label == "" {
				label = m.Agent
			}
			fmt.Fprintf(env.Stdout, "  - @%s (%s)", label, m.Agent)
			if m.Model != "" {
				if m.Provider != "" {
					fmt.Fprintf(env.Stdout, " %s/%s", m.Provider, m.Model)
				} else {
					fmt.Fprintf(env.Stdout, " %s", m.Model)
				}
			}
			if m.Effort != "" {
				fmt.Fprintf(env.Stdout, " effort=%s", m.Effort)
			}
			if m.Role != "" {
				fmt.Fprintf(env.Stdout, " role=%q", m.Role)
			}
			fmt.Fprintln(env.Stdout)
		}
	}
	return 0, nil
}

func groupCmdCreate(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("create", g)
	var limits group.PolicyPatch
	bindRoundPolicy(fs, &limits)
	preset := fs.String("preset", "", "")
	topic := fs.String("topic", "", "")
	maxHops := fs.Int("max-hops", group.DefaultMaxHops, "")
	mode := fs.String("mode", group.DispatchModeParallel, "")
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) == 0 {
		return 1, errors.New("usage: dodo group create <name> [--preset <id>] [--topic ...] [--max-hops 3] [--mode parallel|sequential|independent]")
	}
	visited := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { visited[f.Name] = true })
	if visited["mode"] {
		if err := validateGroupMode(*mode); err != nil {
			return 1, err
		}
	}

	req := group.Request{
		Op:     "group.create",
		Name:   pos[0],
		Topic:  *topic,
		Preset: strings.TrimSpace(*preset),
	}
	timeout := 30 * time.Second
	if req.Preset != "" {
		timeout = 2 * time.Minute
		patch := limits
		if visited["max-hops"] {
			h := *maxHops
			patch.MaxAgentHops = &h
		}
		if visited["mode"] {
			m := strings.ToLower(strings.TrimSpace(*mode))
			patch.DispatchMode = &m
		}
		req.PolicyPatch = &patch
	} else {
		pol := group.DefaultPolicy()
		if visited["max-hops"] {
			pol.MaxAgentHops = *maxHops
		}
		if visited["mode"] {
			pol.DispatchMode = *mode
		}
		pol = limits.Apply(pol)
		req.Policy = &pol
	}
	resp, err := callGroupRPC(*opts, timeout, req)
	if err != nil {
		return 1, err
	}
	if opts.JSON {
		return printGroupJSON(env.Stdout, resp)
	}
	if resp.Group != nil {
		fmt.Fprintf(env.Stdout, "Created group #%s (%s)\n", resp.Group.Name, resp.Group.ID)
	}
	if pr := resp.PresetResult; pr != nil {
		fmt.Fprintf(env.Stdout, "Preset %s: added %d, skipped %d\n", pr.PresetID, len(pr.Added), len(pr.Skipped))
		for _, r := range pr.Results {
			if r.Status == "added" {
				fmt.Fprintf(env.Stdout, "  + @%s (%s) pane=%s\n", r.Alias, r.AgentID, r.PaneRef)
			} else {
				fmt.Fprintf(env.Stdout, "  ! @%s (%s) skipped: %s\n", r.Alias, r.AgentID, r.Error)
			}
		}
	}
	return 0, nil
}

func groupCmdList(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("list", g)
	showAll := fs.Bool("all", false, "")
	archivedOnly := fs.Bool("archived", false, "")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return 1, err
	}
	if *showAll && *archivedOnly {
		return 1, errors.New("use either --all or --archived, not both")
	}
	resp, err := callGroupRPC(*opts, 0, group.Request{
		Op:              "group.list",
		IncludeArchived: *showAll,
		ArchivedOnly:    *archivedOnly,
	})
	if err != nil {
		return 1, err
	}
	if opts.JSON {
		return printGroupJSON(env.Stdout, resp)
	}
	if len(resp.Groups) == 0 {
		if *archivedOnly {
			fmt.Fprintln(env.Stdout, "No archived groups.")
		} else {
			fmt.Fprintln(env.Stdout, "No groups yet. Create one with: dodo group create general")
		}
		return 0, nil
	}
	for _, grp := range resp.Groups {
		state := ""
		if grp.Archived {
			state += " [archived]"
		}
		if grp.LoopGuard.Paused {
			state += " [loop-paused]"
		}
		fmt.Fprintf(env.Stdout, "#%-20s %s  members=%d msgs=%d%s\n", grp.Name, grp.ID, grp.MemberCount, grp.MsgCount, state)
	}
	return 0, nil
}

func groupCmdSetArchived(g muxGlobalOpts, archived bool, args []string, env muxCLIEnv) (int, error) {
	opName := "archive"
	verb := "Archived"
	if !archived {
		opName = "unarchive"
		verb = "Unarchived"
	}
	fs, opts := newGroupFlagSet(opName, g)
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) == 0 {
		return 1, fmt.Errorf("usage: dodo group %s <group>", opName)
	}
	resp, err := callGroupRPC(*opts, 0, group.Request{Op: "group." + opName, Group: pos[0]})
	if err != nil {
		return 1, err
	}
	if opts.JSON {
		return printGroupJSON(env.Stdout, resp)
	}
	if resp.Group != nil {
		fmt.Fprintf(env.Stdout, "%s group #%s (%s)\n", verb, resp.Group.Name, resp.Group.ID)
	}
	return 0, nil
}

func groupCmdMember(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	if len(args) == 0 {
		return 1, errors.New("usage: dodo group member edit <group> <alias> [flags]")
	}
	sub := strings.ToLower(strings.TrimSpace(args[0]))
	switch sub {
	case "edit", "update":
		return groupCmdEditMember(g, args[1:], env)
	default:
		return 1, fmt.Errorf("unknown group member subcommand %q (supported: edit)", sub)
	}
}

func groupPrivilegeLabel(m group.Member) string {
	if m.PrivilegeMode == "" {
		return ""
	}
	return " privilegeMode=" + m.PrivilegeMode
}

func groupCmdEditMember(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("edit", g)
	newAlias := fs.String("as", "", "")
	role := fs.String("role", "", "")
	model := fs.String("model", "", "")
	effort := fs.String("effort", "", "")
	privilege := fs.String("privilege-mode", "", "Codex: full, workspace-write, read-only or default")
	worktree := fs.String("worktree", "", "")
	restart := fs.Bool("restart", false, "")
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) < 2 {
		return 1, errors.New("usage: dodo group edit <group> <alias> [--as <new>] [--role <text>] [--model <id|default>] [--effort <level|default>] [--privilege-mode <mode>] [--worktree shared|worktree] [--restart]")
	}
	visited := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { visited[f.Name] = true })

	req := group.Request{
		Op:       "group.update_member",
		Group:    pos[0],
		Alias:    pos[1],
		NewAlias: strings.TrimSpace(*newAlias),
		Restart:  *restart,
	}
	if visited["privilege-mode"] {
		pm := strings.TrimSpace(*privilege)
		if pm == "" {
			return 1, errors.New("privilege-mode must be full, workspace-write, read-only, or default")
		}
		req.PrivilegeMode = pm
	}
	if visited["role"] {
		if strings.TrimSpace(*role) == "" {
			req.ClearRole = true
		} else {
			req.Role = strings.TrimSpace(*role)
		}
	}
	if visited["model"] {
		m := strings.TrimSpace(*model)
		if m == "" || strings.EqualFold(m, "default") {
			req.ClearModel = true
		} else {
			req.ModelOverride = m
		}
	}
	if visited["effort"] {
		ef := strings.TrimSpace(*effort)
		if ef == "" || strings.EqualFold(ef, "default") {
			req.ClearEffort = true
		} else {
			req.ReasoningEffort = ef
		}
	}
	if visited["worktree"] {
		req.WorktreeMode = strings.TrimSpace(*worktree)
	}
	timeout := 30 * time.Second
	if *restart {
		timeout = 60 * time.Second
	}
	resp, err := callGroupRPC(*opts, timeout, req)
	if err != nil {
		return 1, err
	}
	if opts.JSON {
		return printGroupJSON(env.Stdout, resp)
	}
	if resp.Member != nil {
		m := resp.Member
		modelLabel := m.ModelOverride
		if m.ProviderOverride != "" && m.ModelOverride != "" {
			modelLabel = m.ProviderOverride + "/" + m.ModelOverride
		}
		if modelLabel == "" {
			modelLabel = "default"
		}
		effLabel := m.ReasoningEffort
		if effLabel == "" {
			effLabel = "default"
		}
		fmt.Fprintf(env.Stdout, "Updated @%s (%s) model=%s effort=%s worktree=%s status=%s%s\n",
			m.Alias, m.AgentID, modelLabel, effLabel, m.WorktreeMode, m.Status, groupPrivilegeLabel(*m))
	}
	return 0, nil
}

func groupCmdShow(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("show", g)
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) == 0 {
		return 1, errors.New("usage: dodo group show <group>")
	}
	resp, err := callGroupRPC(*opts, 0, group.Request{Op: "group.show", Group: pos[0]})
	if err != nil {
		return 1, err
	}
	if opts.JSON {
		return printGroupJSON(env.Stdout, resp)
	}
	grp := resp.Group
	if grp == nil {
		return 0, nil
	}
	fmt.Fprintf(env.Stdout, "#%s (%s)\n", grp.Name, grp.ID)
	if grp.Topic != "" {
		fmt.Fprintf(env.Stdout, "Topic: %s\n", grp.Topic)
	}
	fmt.Fprintf(env.Stdout, "Policy: requireMention=%v allowAgentMentions=%v maxHops=%d mode=%s timeout=%ds\n",
		grp.Policy.RequireMention, grp.Policy.AllowAgentMentions, grp.Policy.MaxAgentHops, grp.Policy.DispatchMode, grp.Policy.ReplyTimeoutSec)
	printRoundPolicy(env.Stdout, grp.Policy)
	if grp.LoopGuard.Paused {
		for _, p := range grp.LoopGuard.Pending {
			fmt.Fprintf(env.Stdout, "Round #%d paused · request #%d · %s\n", p.RoundSeq, p.TriggerMsgSeq, p.Reason)
		}
	}
	fmt.Fprintf(env.Stdout, "Members (%d):\n", len(resp.Members))
	for _, m := range resp.Members {
		fmt.Fprintf(env.Stdout, "  @%-16s %-10s %-8s %-10s %s%s\n", m.Alias, m.AgentID, m.Source, m.Status, m.PaneRef, groupPrivilegeLabel(m))
	}
	if len(resp.Dispatches) > 0 {
		fmt.Fprintf(env.Stdout, "Active dispatches (%d):\n", len(resp.Dispatches))
		for _, d := range resp.Dispatches {
			fmt.Fprintf(env.Stdout, "  %s  @%-12s %-10s trigger=%s\n", d.ID, d.MemberAlias, d.Status, d.TriggerMsgCode)
		}
	}
	return 0, nil
}

func groupCmdDelete(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("delete", g)
	yes := fs.Bool("yes", false, "")
	yesShort := fs.Bool("y", false, "")
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) == 0 {
		return 1, errors.New("usage: dodo group delete <group> --yes")
	}
	if !(*yes || *yesShort) {
		return 1, errors.New("refusing to delete group without --yes")
	}
	resp, err := callGroupRPC(*opts, 0, group.Request{Op: "group.delete", Group: pos[0]})
	if err != nil {
		return 1, err
	}
	if opts.JSON {
		return printGroupJSON(env.Stdout, resp)
	}
	if resp.Group != nil {
		fmt.Fprintf(env.Stdout, "Deleted group #%s (%s)\n", resp.Group.Name, resp.Group.ID)
	}
	return 0, nil
}

func groupCmdTopic(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("topic", g)
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) < 2 {
		return 1, errors.New(`usage: dodo group topic <group> "<topic>"`)
	}
	resp, err := callGroupRPC(*opts, 0, group.Request{Op: "group.topic", Group: pos[0], Topic: strings.Join(pos[1:], " ")})
	if err != nil {
		return 1, err
	}
	if opts.JSON {
		return printGroupJSON(env.Stdout, resp)
	}
	fmt.Fprintf(env.Stdout, "Updated topic for #%s\n", resp.Group.Name)
	return 0, nil
}

func groupCmdPolicy(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("policy", g)
	maxHops := fs.Int("max-hops", -1, "")
	agentMentions := fs.String("agent-mentions", "", "")
	reqMention := fs.String("require-mention", "", "")
	mode := fs.String("mode", "", "")
	timeoutSec := fs.Int("timeout", 0, "")
	patch := &group.PolicyPatch{}
	bindRoundPolicy(fs, patch)
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) == 0 {
		return 1, errors.New("usage: dodo group policy <group> [--max-hops N] [--agent-mentions on|off] [--require-mention on|off] [--mode parallel|sequential|independent] [--timeout <sec>]")
	}
	if *maxHops >= 0 {
		patch.MaxAgentHops = maxHops
	}
	if *agentMentions != "" {
		v, err := parseOnOffBool(*agentMentions)
		if err != nil {
			return 1, err
		}
		patch.AllowAgentMentions = &v
	}
	if *reqMention != "" {
		v, err := parseOnOffBool(*reqMention)
		if err != nil {
			return 1, err
		}
		patch.RequireMention = &v
	}
	if *mode != "" {
		if err := validateGroupMode(*mode); err != nil {
			return 1, err
		}
		m := strings.ToLower(strings.TrimSpace(*mode))
		patch.DispatchMode = &m
	}
	if *timeoutSec > 0 {
		patch.ReplyTimeoutSec = timeoutSec
	}
	resp, err := callGroupRPC(*opts, 0, group.Request{Op: "group.policy", Group: pos[0], PolicyPatch: patch})
	if err != nil {
		return 1, err
	}
	if opts.JSON {
		return printGroupJSON(env.Stdout, resp)
	}
	p := resp.Group.Policy
	fmt.Fprintf(env.Stdout, "Policy for #%s: requireMention=%v allowAgentMentions=%v maxHops=%d mode=%s timeout=%ds\n",
		resp.Group.Name, p.RequireMention, p.AllowAgentMentions, p.MaxAgentHops, p.DispatchMode, p.ReplyTimeoutSec)
	printRoundPolicy(env.Stdout, p)
	return 0, nil
}

func groupCmdCandidates(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("candidates", g)
	grp := fs.String("group", "", "")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return 1, err
	}
	resp, err := callGroupRPC(*opts, 0, group.Request{Op: "group.candidates", Group: *grp})
	if err != nil {
		return 1, err
	}
	if opts.JSON {
		return printGroupJSON(env.Stdout, resp)
	}
	if len(resp.Candidates) == 0 {
		fmt.Fprintln(env.Stdout, "No agent candidates found.")
		return 0, nil
	}
	for _, c := range resp.Candidates {
		hookTag := ""
		if c.Hooked {
			hookTag = "hooked"
		} else if c.SupportsHook {
			hookTag = "unhooked"
		}
		if c.Unavailable != "" {
			fmt.Fprintf(env.Stdout, "%s  %s  unavailable  %s\n", c.Kind, c.AgentID, c.Unavailable)
			continue
		}
		target := c.PaneRef
		if target == "" {
			target = c.BinaryPath
		}
		fmt.Fprintf(env.Stdout, "%-14s %-12s %-18s %-10s %s\n", c.Kind, c.AgentID, c.DisplayName, hookTag, target)
	}
	return 0, nil
}

func groupCmdAdd(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("add", g)
	agentID := fs.String("agent", "", "")
	pane := fs.String("pane", "", "")
	alias := fs.String("as", "", "")
	role := fs.String("role", "", "")
	worktree := fs.String("worktree", group.WorktreeShared, "")
	model := fs.String("model", "", "")
	effort := fs.String("effort", "", "")
	privilege := fs.String("privilege-mode", "", "Codex: full, workspace-write, read-only or default")
	visible := fs.Bool("visible", false, "")
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) == 0 || (*agentID == "" && *pane == "") {
		return 1, errors.New("usage: dodo group add <group> (--agent <id> | --pane <ref|uid>) [--as <alias>] [--role ...] [--worktree shared|new] [--model <id>] [--effort <level>] [--privilege-mode <mode>] [--visible]")
	}
	var provOverride string
	modelOverride := strings.TrimSpace(*model)
	if *model != "" && strings.EqualFold(*agentID, config.NativeAgentID) {
		p, m, _ := strings.Cut(*model, "/")
		provOverride, modelOverride = strings.TrimSpace(p), strings.TrimSpace(m)
		if provOverride == "" || modelOverride == "" {
			return 1, errors.New("--model requires provider/model")
		}
	}
	hidden := !*visible
	source := group.SourceSpawned
	if strings.TrimSpace(*pane) != "" {
		source = group.SourceAttached
	}
	resp, err := callGroupRPC(*opts, 60*time.Second, group.Request{
		Op:               "group.add_member",
		Group:            pos[0],
		AgentID:          *agentID,
		Pane:             *pane,
		Alias:            *alias,
		Role:             *role,
		Source:           source,
		WorktreeMode:     *worktree,
		ManagedHidden:    &hidden,
		ProviderOverride: provOverride,
		ModelOverride:    modelOverride,
		ReasoningEffort:  *effort,
		PrivilegeMode:    *privilege,
		AutoSuffixAlias:  *alias == "",
	})
	if err != nil {
		return 1, err
	}
	if opts.JSON {
		return printGroupJSON(env.Stdout, resp)
	}
	if resp.Member != nil {
		fmt.Fprintf(env.Stdout, "Added @%s (%s, %s) pane=%s%s\n", resp.Member.Alias, resp.Member.AgentID, resp.Member.Source, resp.Member.PaneRef, groupPrivilegeLabel(*resp.Member))
	}
	return 0, nil
}

func groupCmdRemove(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("remove", g)
	closePane := fs.Bool("close-pane", false, "")
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) < 2 {
		return 1, errors.New("usage: dodo group remove <group> <alias> [--close-pane]")
	}
	resp, err := callGroupRPC(*opts, 0, group.Request{
		Op:        "group.remove_member",
		Group:     pos[0],
		Alias:     pos[1],
		ClosePane: *closePane,
	})
	if err != nil {
		return 1, err
	}
	if opts.JSON {
		return printGroupJSON(env.Stdout, resp)
	}
	if resp.Member != nil {
		fmt.Fprintf(env.Stdout, "Removed @%s\n", resp.Member.Alias)
	}
	return 0, nil
}

func groupCmdSend(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("send", g)
	discuss := fs.Bool("discuss", false, "ask mentioned agents to respond in order")
	replyTo := fs.String("reply-to", "", "")
	useStdin := fs.Bool("stdin", false, "")
	bodyFile := fs.String("body-file", "", "")
	wait := fs.Bool("wait", false, "")
	timeout := fs.Duration("timeout", 5*time.Minute, "")
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) == 0 {
		return 1, errors.New(`usage: dodo group send <group> [--discuss | --reply-to <code|seq>] [--stdin | --body-file <path>] [--wait --timeout 5m] "<msg>"`)
	}
	grp := pos[0]
	body, err := readGroupMessageBody(pos[1:], *useStdin, *bodyFile, env.Stdin)
	if err != nil {
		return 1, err
	}
	rpcTimeout := 30 * time.Second
	if *wait && *timeout > 0 {
		rpcTimeout = *timeout + 10*time.Second
	}
	resp, err := callGroupRPC(*opts, rpcTimeout, group.Request{
		Op:        "group.send",
		Discuss:   *discuss,
		Group:     grp,
		ReplyTo:   *replyTo,
		Body:      body,
		Wait:      *wait,
		TimeoutMs: int(timeout.Milliseconds()),
	})
	if err != nil {
		return 1, err
	}
	if opts.JSON {
		code, err := printGroupJSON(env.Stdout, resp)
		if err == nil && resp.TimedOut {
			return 124, nil
		}
		if err == nil && *wait && !resp.OK {
			return 1, nil
		}
		return code, err
	}
	if resp.Message != nil {
		fmt.Fprintf(env.Stdout, "Sent %s (%d dispatch(es))\n", resp.Message.Code, len(resp.Dispatches))
	}
	for _, m := range resp.Messages {
		fmt.Fprintf(env.Stdout, "[@%s · %s] %s\n", m.SenderAlias, m.CaptureSource, m.Body)
	}
	if *wait {
		for _, d := range resp.Dispatches {
			if group.IsTerminalDispatchStatus(d.Status) && d.Status != group.DispatchReplied {
				fmt.Fprintf(env.Stderr, "@%s %s  %s\n", d.MemberAlias, d.Status, d.ErrorText)
			}
		}
	}
	if resp.TimedOut {
		fmt.Fprintln(env.Stderr, "Timed out waiting for replies; pending dispatches may still run.")
		return 124, nil
	}
	if *wait && !resp.OK {
		return 1, nil
	}
	return 0, nil
}

func groupCmdReply(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("reply", g)
	grp := fs.String("group", strings.TrimSpace(os.Getenv("DODO_GROUP_ID")), "")
	dispID := fs.String("dispatch", "", "")
	handoff := fs.String("handoff", "", "")
	replyTo := fs.String("reply-to", "", "")
	useStdin := fs.Bool("stdin", false, "")
	bodyFile := fs.String("body-file", "", "")
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	body, err := readGroupMessageBody(pos, *useStdin, *bodyFile, env.Stdin)
	if err != nil {
		return 1, err
	}
	var targets []string
	if *handoff != "" {
		targets = strings.Split(*handoff, ",")
	}
	resp, err := callGroupRPC(*opts, 0, group.Request{
		HandoffTo:  targets,
		Op:         "group.reply",
		Group:      *grp,
		DispatchID: *dispID,
		ReplyTo:    *replyTo,
		Body:       body,
	})
	if err != nil {
		return 1, err
	}
	if opts.JSON {
		return printGroupJSON(env.Stdout, resp)
	}
	if resp.Settled && resp.Message != nil {
		fmt.Fprintf(env.Stdout, "Replied %s\n", resp.Message.Code)
	} else {
		fmt.Fprintln(env.Stdout, "Dispatch was already settled.")
	}
	return 0, nil
}

func groupCmdHistory(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("history", g)
	since := fs.Int64("since", 0, "")
	before := fs.Int64("before", 0, "")
	limit := fs.Int("limit", 50, "")
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) == 0 {
		return 1, errors.New("usage: dodo group history <group> [--since <seq>] [--before <seq>] [--limit 50]")
	}
	if *since < 0 || *before < 0 {
		return 1, errors.New("--since and --before must be non-negative")
	}
	if *limit < 0 {
		return 1, errors.New("--limit must be non-negative")
	}
	if *since > 0 && *before > 0 {
		return 1, errors.New("use either --since or --before, not both")
	}
	resp, err := callGroupRPC(*opts, 0, group.Request{
		Op:        "group.history",
		Group:     pos[0],
		SinceSeq:  *since,
		BeforeSeq: *before,
		Limit:     *limit,
	})
	if err != nil {
		return 1, err
	}
	if opts.JSON {
		return printGroupJSON(env.Stdout, resp)
	}
	for _, m := range resp.Messages {
		ts := m.CreatedAt.Local().Format("15:04:05")
		fmt.Fprintf(env.Stdout, "%s #%d %s [%s] %s\n", ts, m.GroupSeq, m.Code, m.SenderAlias, m.Body)
	}
	return 0, nil
}

func groupCmdSearch(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("search", g)
	limit := fs.Int("limit", group.DefaultSearchLimit, "")
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) < 2 {
		return 1, errors.New("usage: dodo group search <group> <query> [--limit 30] [--json]")
	}
	if *limit < 0 {
		return 1, errors.New("--limit must be non-negative")
	}
	query := strings.Join(pos[1:], " ")
	resp, err := callGroupRPC(*opts, 0, group.Request{
		Op:    "group.search",
		Group: pos[0],
		Query: query,
		Limit: *limit,
	})
	if err != nil {
		return 1, err
	}
	if opts.JSON {
		return printGroupJSON(env.Stdout, resp)
	}
	if len(resp.Messages) == 0 {
		fmt.Fprintln(env.Stdout, "No matching messages.")
		return 0, nil
	}
	for _, m := range resp.Messages {
		ts := m.CreatedAt.Local().Format("2006-01-02 15:04:05")
		fmt.Fprintf(env.Stdout, "%s #%d (round #%d) %s [%s] %s\n", ts, m.GroupSeq, m.RoundSeq, m.Code, m.SenderAlias, m.Body)
	}
	return 0, nil
}

func groupCmdContinue(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("continue", g)
	round := fs.String("round", "", "")
	hops := fs.Int("hops", group.DefaultMaxHops, "")
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) == 0 {
		return 1, errors.New("usage: dodo group continue <group> [--round seq|code] [--hops 3]")
	}
	resp, err := callGroupRPC(*opts, 0, group.Request{Op: "group.continue", RoundRef: *round, Group: pos[0], ExtraHops: *hops})
	if err != nil {
		return 1, err
	}
	if opts.JSON {
		return printGroupJSON(env.Stdout, resp)
	}
	fmt.Fprintf(env.Stdout, "Resumed group (%d pending dispatch(es))\n", len(resp.Dispatches))
	return 0, nil
}

func groupCmdStop(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("stop", g)
	round := fs.String("round", "", "")
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) == 0 {
		return 1, errors.New("usage: dodo group stop <group> [@alias] [--round seq|code]")
	}
	alias := ""
	if len(pos) > 1 {
		alias = pos[1]
	}
	resp, err := callGroupRPC(*opts, 0, group.Request{Op: "group.stop", RoundRef: *round, Group: pos[0], Alias: alias})
	if err != nil {
		return 1, err
	}
	if opts.JSON {
		return printGroupJSON(env.Stdout, resp)
	}
	fmt.Fprintf(env.Stdout, "Cancelled %d dispatch(es)\n", resp.Cancelled)
	return 0, nil
}

func groupCmdCompact(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("compact", g)
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) == 0 {
		return 1, errors.New("usage: dodo group compact <group> [@alias]")
	}
	alias := ""
	if len(pos) > 1 {
		alias = pos[1]
	}
	resp, err := callGroupRPC(*opts, 0, group.Request{Op: "group.compact", Group: pos[0], Alias: alias})
	if err != nil {
		return 1, err
	}
	if opts.JSON {
		return printGroupJSON(env.Stdout, resp)
	}
	if resp.CompactedMembers > 0 {
		fmt.Fprintf(env.Stdout, "Compacted %d member session(s).\n", resp.CompactedMembers)
	} else {
		fmt.Fprintln(env.Stdout, "No eligible spawned member sessions ready to compact.")
	}
	return 0, nil
}

func groupCmdClear(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("clear", g)
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) == 0 {
		return 1, errors.New("usage: dodo group clear <group>")
	}
	resp, err := callGroupRPC(*opts, 0, group.Request{Op: "group.clear", Group: pos[0]})
	if err != nil {
		return 1, err
	}
	if opts.JSON {
		return printGroupJSON(env.Stdout, resp)
	}
	if resp.ResetMembers > 0 {
		fmt.Fprintf(env.Stdout, "Cleared group history (reset %d member session(s)).\n", resp.ResetMembers)
	} else {
		fmt.Fprintln(env.Stdout, "Cleared group history.")
	}
	return 0, nil
}

func groupCmdExport(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("export", g)
	outPath := fs.String("out", "", "")
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) == 0 {
		return 1, errors.New("usage: dodo group export <group> [--out <file>]")
	}
	resp, err := callGroupRPC(*opts, 0, group.Request{Op: "group.export", Group: pos[0]})
	if err != nil {
		return 1, err
	}
	if strings.TrimSpace(*outPath) != "" {
		if err := os.WriteFile(strings.TrimSpace(*outPath), []byte(resp.Markdown), 0644); err != nil {
			return 1, err
		}
		if opts.JSON {
			return printGroupJSON(env.Stdout, map[string]any{"ok": true, "path": *outPath})
		}
		fmt.Fprintf(env.Stdout, "Exported to %s\n", *outPath)
		return 0, nil
	}
	if opts.JSON {
		return printGroupJSON(env.Stdout, resp)
	}
	fmt.Fprint(env.Stdout, resp.Markdown)
	return 0, nil
}

func groupCmdWatch(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("watch", g)
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) == 0 {
		return 1, errors.New("usage: dodo group watch <group>")
	}
	showResp, err := callGroupRPC(*opts, 0, group.Request{Op: "group.show", Group: pos[0]})
	if err != nil {
		return 1, err
	}
	targetID := ""
	if showResp.Group != nil {
		targetID = showResp.Group.ID
	}
	d, err := resolveMuxDaemon(*opts)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	subReq := daemon.MuxSubscribeRequest{
		Types:         []string{"group.message", "group.dispatch", "group.member", "group.loop_paused", "group.updated"},
		CallerPaneUID: strings.TrimSpace(os.Getenv("DODO_PANE_UID")),
		CallerPaneRef: strings.TrimSpace(os.Getenv("DODO_PANE_REF")),
	}
	err = daemon.Subscribe(ctx, d.SocketPath, subReq, func(raw json.RawMessage) error {
		var ev daemon.MuxEvent
		if err := json.Unmarshal(raw, &ev); err != nil {
			return nil
		}
		if targetID != "" && ev.GroupID != targetID {
			return nil
		}
		if opts.JSON {
			fmt.Fprintln(env.Stdout, string(raw))
		} else {
			fmt.Fprintf(env.Stdout, "%s  %s  @%s  %s  %s\n",
				time.UnixMilli(ev.TimestampMs).Local().Format("15:04:05"), ev.Type, ev.GroupAlias, ev.Detail, ev.Text)
		}
		return nil
	})
	if err != nil && !errors.Is(err, context.Canceled) {
		return 1, err
	}
	return 0, nil
}

func groupCmdRound(g muxGlobalOpts, op string, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet(op, g)
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	n := 1
	if op == "summarize" {
		n = 2
	}
	if len(pos) < n || len(pos) > n+1 {
		return 1, errors.New("usage: dodo group round <group> [seq|code] or summarize <group> @alias [seq|code]")
	}
	req := group.Request{Op: "group." + op, Group: pos[0]}
	if n == 2 {
		req.Alias = pos[1]
	}
	if len(pos) > n {
		req.RoundRef = pos[n]
	}
	resp, err := callGroupRPC(*opts, 0, req)
	if err != nil {
		return 1, err
	}
	if opts.JSON {
		return printGroupJSON(env.Stdout, resp)
	}
	if r := resp.Round; r != nil {
		fmt.Fprintln(env.Stdout, r.Status())
		if r.LoopGuard.Paused {
			fmt.Fprintln(env.Stdout, "Handoffs paused ·", r.LoopGuard.PauseReason)
		}
		for _, m := range r.Messages {
			fmt.Fprintf(env.Stdout, "#%d @%s  %s\n", m.GroupSeq, m.SenderAlias, m.Body)
		}
		for _, d := range r.Dispatches {
			fmt.Fprintf(env.Stdout, "@%s  %s  %s\n", d.MemberAlias, d.Status, d.ErrorText)
		}
	} else if resp.Message != nil {
		fmt.Fprintf(env.Stdout, "Requested summary for round #%d\n", resp.Message.RoundSeq)
	}
	return 0, nil
}

func groupCmdDecisions(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("decisions", g)
	round := fs.String("round", "", "")
	limit := fs.Int("limit", group.DefaultDecisionsLimit, "")
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) != 1 {
		return 1, errors.New("usage: dodo group decisions <group> [--round seq|code] [--limit 20] [--json]")
	}
	resp, err := callGroupRPC(*opts, 0, group.Request{
		Op:       "group.decisions",
		Group:    pos[0],
		RoundRef: *round,
		Limit:    *limit,
	})
	if err != nil {
		return 1, err
	}
	if opts.JSON {
		return printGroupJSON(env.Stdout, resp)
	}
	if len(resp.Messages) == 0 {
		fmt.Fprintln(env.Stdout, "No decisions recorded yet.")
		return 0, nil
	}
	for _, m := range resp.Messages {
		ts := m.CreatedAt.Local().Format("2006-01-02 15:04:05")
		fmt.Fprintf(env.Stdout, "%s #%d (round #%d) %s [%s] %s\n", ts, m.GroupSeq, m.RoundSeq, m.Code, m.SenderAlias, m.Body)
	}
	return 0, nil
}

func groupCmdDecision(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("decision", g)
	round := fs.String("round", "", "")
	useStdin := fs.Bool("stdin", false, "")
	bodyFile := fs.String("body-file", "", "")
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) == 0 {
		return 1, errors.New(`usage: dodo group decision <group> "<text>" [--round seq|code] [--json]`)
	}
	body, err := readGroupMessageBody(pos[1:], *useStdin, *bodyFile, env.Stdin)
	if err != nil {
		return 1, err
	}
	resp, err := callGroupRPC(*opts, 0, group.Request{
		Op:       "group.decision",
		Group:    pos[0],
		RoundRef: *round,
		Body:     body,
	})
	if err != nil {
		return 1, err
	}
	if opts.JSON {
		return printGroupJSON(env.Stdout, resp)
	}
	if resp.Message != nil {
		fmt.Fprintf(env.Stdout, "Recorded decision %s (#%d, round #%d)\n", resp.Message.Code, resp.Message.GroupSeq, resp.Message.RoundSeq)
	}
	return 0, nil
}

func splitCSVAliases(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if a := strings.TrimSpace(part); a != "" {
			out = append(out, a)
		}
	}
	return out
}

func groupCmdCritique(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("critique", g)
	targetsFlag := fs.String("targets", "", "")
	noAnon := fs.Bool("no-anonymous", false, "")
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) < 1 || len(pos) > 2 {
		return 1, errors.New("usage: dodo group critique <group> [round] [--targets @a,@b] [--no-anonymous] [--json]")
	}
	roundRef := ""
	if len(pos) == 2 {
		roundRef = pos[1]
	}
	anon := !*noAnon
	var targets []string
	if strings.TrimSpace(*targetsFlag) != "" {
		targets = splitCSVAliases(*targetsFlag)
	}
	resp, err := callGroupRPC(*opts, 0, group.Request{
		Op:        "group.critique",
		Group:     pos[0],
		RoundRef:  roundRef,
		Targets:   targets,
		Anonymous: &anon,
	})
	if err != nil {
		return 1, err
	}
	if opts.JSON {
		return printGroupJSON(env.Stdout, resp)
	}
	mode := "anonymous"
	if !anon {
		mode = "attributed"
	}
	if resp.Message != nil {
		fmt.Fprintf(env.Stdout, "Requested %s critique for round #%d (%d dispatch(es))\n", mode, resp.Message.RoundSeq, len(resp.Dispatches))
	}
	return 0, nil
}

func groupCmdCouncil(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("council", g)
	reviewersFlag := fs.String("reviewers", "", "")
	chairFlag := fs.String("chair", "", "")
	noAnon := fs.Bool("no-anonymous", false, "")
	wait := fs.Bool("wait", false, "")
	timeout := fs.Duration("timeout", 10*time.Minute, "")
	useStdin := fs.Bool("stdin", false, "")
	bodyFile := fs.String("body-file", "", "")
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) == 0 || strings.TrimSpace(*reviewersFlag) == "" || strings.TrimSpace(*chairFlag) == "" {
		return 1, errors.New(`usage: dodo group council <group> --reviewers @a,@b --chair @c [--no-anonymous] [--wait] [--timeout 10m] "<prompt>" [--json]`)
	}
	body, err := readGroupMessageBody(pos[1:], *useStdin, *bodyFile, env.Stdin)
	if err != nil {
		return 1, err
	}
	anon := !*noAnon
	rpcTimeout := 30 * time.Second
	if *wait && *timeout > 0 {
		rpcTimeout = *timeout + 10*time.Second
	}
	resp, err := callGroupRPC(*opts, rpcTimeout, group.Request{
		Op:        "group.council",
		Group:     pos[0],
		Reviewers: splitCSVAliases(*reviewersFlag),
		Chair:     strings.TrimSpace(*chairFlag),
		Body:      body,
		Anonymous: &anon,
		Wait:      *wait,
		TimeoutMs: int(timeout.Milliseconds()),
	})
	if err != nil {
		return 1, err
	}
	if opts.JSON {
		code, err := printGroupJSON(env.Stdout, resp)
		if err == nil && resp.TimedOut {
			return 124, nil
		}
		if err == nil && *wait && !resp.OK {
			return 1, nil
		}
		return code, err
	}
	if resp.Message != nil {
		mode := "anonymous"
		if !anon {
			mode = "attributed"
		}
		stage := group.CouncilStageInitial
		if resp.Council != nil && resp.Council.Stage != "" {
			stage = resp.Council.Stage
		}
		fmt.Fprintf(env.Stdout, "Council round #%d (%s) stage=%s (%d dispatch(es))\n", resp.Message.RoundSeq, mode, stage, len(resp.Dispatches))
	}
	if resp.Council != nil && resp.Council.Aborted && resp.Council.AbortReason != "" {
		fmt.Fprintln(env.Stderr, resp.Council.AbortReason)
	}
	for _, m := range resp.Messages {
		if m.SenderType == group.SenderAgent {
			fmt.Fprintf(env.Stdout, "[@%s · %s] %s\n", m.SenderAlias, m.CaptureSource, m.Body)
		}
	}
	if resp.TimedOut {
		fmt.Fprintln(env.Stderr, "Timed out waiting for council; pipeline may still be running.")
		return 124, nil
	}
	if *wait && !resp.OK {
		return 1, nil
	}
	return 0, nil
}
