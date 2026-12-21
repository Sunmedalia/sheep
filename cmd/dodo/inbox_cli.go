package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"dodo/internal/config"
	"dodo/internal/daemon"
	"dodo/internal/inbox"
)

func runInboxCLI(args []string) (int, error) {
	return runInboxCLIWithGlobals(muxGlobalOpts{ConfigPath: config.ResolveGlobalConfigPath("")}, args, defaultMuxCLIEnv())
}

func runInboxCLIWithGlobals(globals muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	globals, args = peelInboxGlobals(globals, args)
	if len(args) == 0 {
		return inboxCmdList(globals, nil, env, false, false)
	}
	sub := strings.ToLower(strings.TrimSpace(args[0]))
	subArgs := args[1:]
	if !isInboxSubcommand(sub) && strings.HasPrefix(args[0], "-") {
		// Flags may also be written before the subcommand (e.g.
		// `dodo inbox --inbox-file f send ...`). Locate the subcommand and hand
		// the remaining flags to its own flag set instead of silently treating
		// the whole line as `list`.
		if idx := inboxSubcommandIndex(args); idx > 0 {
			sub = strings.ToLower(strings.TrimSpace(args[idx]))
			subArgs = append(append([]string{}, args[:idx]...), args[idx+1:]...)
		}
	}
	switch sub {
	case "help", "-h", "--help":
		printInboxHelp(env.Stdout)
		return 0, nil
	case "unread":
		return inboxCmdList(globals, append(subArgs, "--unread"), env, false, true)
	case "count", "status":
		return inboxCmdList(globals, subArgs, env, true, true)
	case "list", "ls", "read":
		return inboxCmdList(globals, subArgs, env, false, false)
	case "get", "show":
		return inboxCmdGet(globals, subArgs, env)
	case "send", "post", "push":
		return inboxCmdSend(globals, subArgs, env)
	case "ack", "mark-read":
		return inboxCmdMark(globals, subArgs, env, false)
	case "unack", "mark-unread":
		return inboxCmdMark(globals, subArgs, env, true)
	case "delete", "del", "rm":
		return inboxCmdDelete(globals, subArgs, env)
	case "watch", "tail", "follow":
		return inboxCmdWatch(globals, subArgs, env)
	case "clear":
		return inboxCmdClear(globals, subArgs, env)
	case "path":
		return inboxCmdPath(globals, subArgs, env)
	default:
		if strings.HasPrefix(sub, "-") {
			return inboxCmdList(globals, args, env, false, false)
		}
		return 1, fmt.Errorf("unknown inbox subcommand %q (run 'dodo inbox help')", sub)
	}
}

// peelInboxGlobals strips leading global flags so `dodo inbox --socket S path`
// behaves exactly like `dodo inbox path --socket S`, matching `dodo mux`.
// Tokens that are not globals (e.g. --inbox-file, -h) stop the peel so the
// subcommand's own flag set can handle them.
func peelInboxGlobals(g muxGlobalOpts, args []string) (muxGlobalOpts, []string) {
	changed := false
	i := 0
	finalize := func(rest []string) (muxGlobalOpts, []string) {
		if changed && strings.TrimSpace(g.ConfigPath) != "" {
			if abs, err := filepath.Abs(g.ConfigPath); err == nil {
				g.ConfigPath = abs
			}
		}
		return g, rest
	}
	for i < len(args) {
		a := args[i]
		needValue := func() (string, bool) {
			if i+1 >= len(args) {
				return "", false
			}
			return args[i+1], true
		}
		switch {
		case a == "--json":
			g.JSON = true
			changed = true
			i++
		case a == "--config" || a == "-config":
			v, ok := needValue()
			if !ok {
				return finalize(args[i:])
			}
			g.ConfigPath = v
			changed = true
			i += 2
		case strings.HasPrefix(a, "--config="):
			g.ConfigPath = strings.TrimPrefix(a, "--config=")
			changed = true
			i++
		case a == "--daemon":
			v, ok := needValue()
			if !ok {
				return finalize(args[i:])
			}
			g.DaemonID = v
			changed = true
			i += 2
		case strings.HasPrefix(a, "--daemon="):
			g.DaemonID = strings.TrimPrefix(a, "--daemon=")
			changed = true
			i++
		case a == "--socket":
			v, ok := needValue()
			if !ok {
				return finalize(args[i:])
			}
			g.SocketPath = v
			changed = true
			i += 2
		case strings.HasPrefix(a, "--socket="):
			g.SocketPath = strings.TrimPrefix(a, "--socket=")
			changed = true
			i++
		case a == "--dir":
			v, ok := needValue()
			if !ok {
				return finalize(args[i:])
			}
			g.Dir = v
			changed = true
			i += 2
		case strings.HasPrefix(a, "--dir="):
			g.Dir = strings.TrimPrefix(a, "--dir=")
			changed = true
			i++
		case a == "-t" || a == "--target":
			v, ok := needValue()
			if !ok {
				return finalize(args[i:])
			}
			g.Target = v
			changed = true
			i += 2
		case strings.HasPrefix(a, "--target="):
			g.Target = strings.TrimPrefix(a, "--target=")
			changed = true
			i++
		default:
			return finalize(args[i:])
		}
	}
	return finalize(nil)
}

func isInboxSubcommandWord(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "help",
		"list", "ls", "read", "count", "unread", "status",
		"get", "show",
		"send", "post", "push",
		"ack", "mark-read",
		"unack", "mark-unread",
		"delete", "del", "rm",
		"watch", "tail", "follow",
		"clear", "path":
		return true
	}
	return false
}

func isInboxSubcommand(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "-h", "--help":
		return true
	}
	return isInboxSubcommandWord(s)
}

func inboxFlagTakesValue(flagTok string) bool {
	switch strings.TrimLeft(flagTok, "-") {
	case "inbox-file", "from", "to", "kind", "reader", "since", "limit",
		"workspace", "w", "title", "body-file", "file", "reply-to", "supersedes", "up-to", "timeout", "events",
		"config", "daemon", "socket", "dir", "t", "target":
		return true
	}
	return false
}

func inboxSubcommandIndex(args []string) int {
	for i := 0; i < len(args); {
		a := args[i]
		if a == "--" {
			return -1
		}
		if strings.HasPrefix(a, "-") && a != "-" {
			if strings.Contains(a, "=") || !inboxFlagTakesValue(a) {
				i++
			} else {
				i += 2
			}
			continue
		}
		if isInboxSubcommandWord(a) {
			return i
		}
		return -1
	}
	return -1
}

func printInboxHelp(w io.Writer) {
	fmt.Fprint(w, `Dodo Inbox CLI — shared multi-harness mailbox for hooks & agent collaboration

Usage:
  dodo inbox <command> [options] [args...]
  dodo mux inbox <command> [options] [args...]

Commands:
  list (ls, read)    List messages in the shared inbox (online via daemon, or offline JSONL fallback)
  get (show)         Fetch a single message by ID (e.g. msg_a7f3c91e4b2d or legacy 1)
  send (post)        Post a message to the shared inbox (broadcast "*" or direct "@claude", "@codex", etc.)
  unread             List unread messages (excludes broadcasts for named recipients unless --include-broadcasts)
  count, status      Count unread messages (excludes broadcasts for named recipients unless --include-broadcasts)
  ack, unack         Require --reader NAME and IDs, --up-to ID or --all. Use -w ID for workspace.
  delete (rm)        Delete IDs atomically, or use --skip-invalid for partial success
  watch              Stream live events [--to NAME] [--direct] [--from NAME] [--kind KIND] [-w ID]
                     [--events message,delivered,acked|all] [--once] [--timeout DUR] (exit 124 on timeout)

Filters and input:
  list [--all | -w ID] [--to NAME] [--direct | --include-broadcasts] [--include-superseded]
       [--reader NAME] [--unread] [--from NAME] [--kind KIND] [--since ID] [--limit N] [--json]
  * marks unread. Blank means read. Dates are UTC. Default limit 30 (also for unread; "total" has the full count).
  --json always includes messages ([] when empty), total, unread and truncated; unread uses the same filters.
  send [--from NAME] [--to NAME | -t PANE] [--title TITLE] [--file PATH] [--reply-to ID] [--supersedes ID]
       [TEXT | - | --stdin | --body-file PATH] (title 160 bytes, body 4096 bytes)
       [--wait-reply [--timeout DUR]]  block until a --reply-to answer arrives (exit 124 on timeout)
  Send warns when the recipient has no agent hook (no auto-delivery; it must poll 'dodo inbox unread').
  Unacked direct mail is re-injected at turn start every 5m, at most 3 times ([injected n/3] in list).
  Sender labels are not authenticated. Use --reader human only for the operator.
  One JSONL file per project. -w scopes records within it.

  clear              Clear inbox messages (current workspace or --all)
  path               Print the persistent JSONL inbox file path ($DODO_INBOX_FILE)

Examples:
  dodo inbox list --unread
  dodo inbox list --to codex --unread --json
  dodo inbox send --from claude --to codex "Auth refactor ready for review"
  dodo inbox ack --reader codex --all
  dodo inbox watch --json
  dodo inbox path
`)
}

func resolveOfflineInboxPath(cfgPath, dirFlag, fileOverride string) string {
	if p := strings.TrimSpace(fileOverride); p != "" {
		return p
	}
	if p := strings.TrimSpace(os.Getenv("DODO_INBOX_FILE")); p != "" {
		return p
	}
	root := strings.TrimSpace(dirFlag)
	if root == "" {
		root, _ = os.Getwd()
	}
	cfgDir := ""
	if strings.TrimSpace(cfgPath) != "" {
		cfgDir = filepath.Dir(cfgPath)
	}
	return inbox.DefaultPath(cfgDir, root)
}

// callMuxInbox tries to forward req to a running Dodo daemon.
// It returns (resp, handled, err):
//   - handled == true, err == nil: daemon succeeded and populated resp.
//   - handled == true, err != nil: daemon returned an RPC error (or an explicit
//     --socket/--daemon target failed), so callers MUST surface err rather than
//     silently falling back to offline mode.
//   - handled == false: no live daemon was reachable, so offline JSONL fallback
//     is appropriate.
func callMuxInbox(g muxGlobalOpts, req daemon.MuxInboxRequest) (daemon.MuxInboxResponse, bool, error) {
	explicitDaemon := strings.TrimSpace(g.SocketPath) != "" || strings.TrimSpace(g.DaemonID) != ""
	d, err := resolveMuxDaemon(g)
	if err != nil {
		if explicitDaemon {
			return daemon.MuxInboxResponse{}, true, err
		}
		return daemon.MuxInboxResponse{}, false, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// Old daemons silently ignore workspace and recipient limits on bulk
	// mutations. Use distinct actions so unsupported requests fail closed.
	if req.Action == "ack" || req.Action == "unack" {
		req.Action = "scoped-" + req.Action
	}
	var resp daemon.MuxInboxResponse
	if err := daemon.Control(ctx, d.SocketPath, daemon.ActionMuxInbox, req, &resp); err != nil {
		var ce *daemon.ControlError
		if strings.HasPrefix(req.Action, "scoped-") && strings.Contains(err.Error(), "unknown inbox action") {
			return daemon.MuxInboxResponse{}, true, errors.New("restart this project's Dodo daemon to enable recipient-scoped ack/unack")
		}
		if errors.As(err, &ce) || explicitDaemon {
			return daemon.MuxInboxResponse{}, true, err
		}
		var opErr *net.OpError
		if errors.As(err, &opErr) {
			// Stale/unreachable default socket: allow clean offline JSONL fallback.
			return daemon.MuxInboxResponse{}, false, err
		}
		return daemon.MuxInboxResponse{}, true, err
	}
	return resp, true, nil
}

func parseInboxFlags(fs *flag.FlagSet, args []string, out io.Writer) ([]string, bool, error) {
	pos, err := parseInterspersedFlags(fs, args)
	if errors.Is(err, flag.ErrHelp) {
		if out != nil {
			fmt.Fprintf(out, "Usage: dodo %s [options]\n", fs.Name())
			fs.SetOutput(out)
			fs.PrintDefaults()
		}
		return nil, true, nil
	}
	return pos, false, err
}

func inboxCmdList(g muxGlobalOpts, args []string, env muxCLIEnv, countOnly, defaultDirectForAgent bool) (int, error) {
	fs := flag.NewFlagSet("inbox list", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)

	unread := fs.Bool("unread", false, "only show unread messages")
	to := fs.String("to", "", "filter messages addressed to recipient (plus broadcasts unless --direct or unread/count)")
	direct := fs.Bool("direct", false, "with --to, only match direct messages (exclude broadcasts)")
	includeBroadcasts := fs.Bool("include-broadcasts", false, "include broadcast (*) messages in unread/count for a specific recipient")
	includeSuperseded := fs.Bool("include-superseded", false, "include older messages replaced via --supersedes")
	from := fs.String("from", "", "filter by sender")
	kind := fs.String("kind", "", "filter by kind (hook|message|permission|error|done|alert)")
	reader := fs.String("reader", "", "reader identity for unread status (default: --to or human)")
	sinceRaw := fs.String("since", "", "only return messages after this message ID (e.g. msg_a7f3c91e4b2d or numeric sequence)")
	limit := fs.Int("limit", 30, "maximum number of messages to show")
	wsFlag := fs.Int("workspace", 0, "workspace ID to filter (defaults to $DODO_WORKSPACE_ID or target workspace)")
	wsShort := fs.Int("w", 0, "workspace ID to filter")
	allWS := fs.Bool("all", false, "include messages from all workspaces")
	fileOverride := fs.String("inbox-file", "", "override JSONL inbox file path (offline mode)")

	if _, helped, err := parseInboxFlags(fs, args, env.Stdout); err != nil {
		return 1, err
	} else if helped {
		return 0, nil
	}
	if countOnly {
		*unread = true
	}
	if *direct && *includeBroadcasts {
		return 1, errors.New("cannot combine --direct with --include-broadcasts")
	}
	if *direct && *to == "" {
		return 1, errors.New("--direct requires --to")
	}
	if *reader == "" && *to != "" && *to != "*" {
		*reader = *to
	}
	if *unread && *reader != "" && inbox.NormalizeRecipient(*reader) != "human" && *to == "" {
		*to = *reader
	}
	if defaultDirectForAgent && !*includeBroadcasts && !*direct && *to != "" && *to != "*" && inbox.NormalizeRecipient(*to) != "human" {
		*direct = true
	}
	var sinceID uint64
	var sinceRef string
	if raw := strings.TrimSpace(*sinceRaw); raw != "" && raw != "0" {
		code, num, rerr := inbox.ParseMessageRef(raw)
		if rerr != nil {
			return 1, fmt.Errorf("invalid --since %q: %w", raw, rerr)
		}
		sinceRef = code
		sinceID = num
	}
	limitExplicit := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "limit" {
			limitExplicit = true
		}
	})
	if *limit < 0 || (limitExplicit && *limit <= 0) {
		return 1, fmt.Errorf("invalid --limit %d: must be >= 1", *limit)
	}
	wsID := resolveWorkspaceIDFlag(*wsFlag, *wsShort)
	if *allWS {
		wsID = 0
	}

	req := daemon.MuxInboxRequest{
		Action:            "list",
		Target:            firstString(g.Target, os.Getenv("DODO_PANE_REF"), os.Getenv("DODO_PANE_UID")),
		WorkspaceID:       wsID,
		AllWorkspaces:     *allWS,
		From:              *from,
		To:                *to,
		DirectOnly:        *direct,
		IncludeSuperseded: *includeSuperseded,
		Kind:              *kind,
		Reader:            *reader,
		UnreadOnly:        *unread,
		SinceID:           sinceID,
		SinceRef:          sinceRef,
		Limit:             *limit,
	}

	var resp daemon.MuxInboxResponse
	if *fileOverride == "" {
		if r, handled, err := callMuxInbox(g, req); handled {
			if err != nil {
				return 1, err
			}
			resp = r
		}
	}
	if !resp.OK {
		// Offline JSONL fallback so any harness can inspect the inbox even without a daemon.
		path := resolveOfflineInboxPath(g.ConfigPath, g.Dir, *fileOverride)
		st, err := inbox.Open(path, inbox.DefaultMaxMessages)
		if err != nil {
			return 1, err
		}
		effSinceID := sinceID
		if effSinceID == 0 && sinceRef != "" {
			rid, rerr := st.ResolveID(sinceRef)
			if rerr != nil {
				return 1, rerr
			}
			effSinceID = rid
		}
		f := inbox.Filter{
			WorkspaceID:       wsID,
			SinceID:           effSinceID,
			From:              *from,
			Kind:              *kind,
			IncludeSuperseded: *includeSuperseded,
			Limit:             *limit,
		}
		if *direct && *to != "" {
			f.DirectTo = *to
		} else if *to != "" {
			f.To = *to
		}
		rdr := strings.TrimSpace(*reader)
		if rdr == "" {
			if *to != "" && *to != "*" {
				rdr = *to
			} else {
				rdr = "human"
			}
		}
		if *unread {
			f.UnreadFor = rdr
		}
		msgs, total, truncated := st.ListWithMeta(f)
		// `unread` uses exactly the same scope as the listing (minus --limit),
		// so it always agrees with `inbox count`.
		uf := f
		uf.Limit, uf.UnreadFor, uf.IncludeSuperseded = 0, rdr, false
		if uf.To == "" && uf.DirectTo == "" && inbox.NormalizeRecipient(rdr) != "human" {
			uf.To = rdr
		}
		_, unreadTotal, _ := st.ListWithMeta(uf)
		resp = daemon.MuxInboxResponse{
			OK:        true,
			Path:      path,
			Messages:  msgs,
			Total:     total,
			Truncated: truncated,
			Unread:    unreadTotal,
		}
	}

	if countOnly {
		if g.JSON {
			return 0, json.NewEncoder(env.Stdout).Encode(map[string]any{"unread": resp.Total})
		}
		fmt.Fprintln(env.Stdout, resp.Total)
		return 0, nil
	}
	if g.JSON {
		enc := json.NewEncoder(env.Stdout)
		enc.SetIndent("", "  ")
		return 0, enc.Encode(newInboxListJSON(resp))
	}
	if len(resp.Messages) == 0 {
		fmt.Fprintln(env.Stdout, "(inbox empty)")
		return 0, nil
	}
	checkReader := strings.TrimSpace(*reader)
	if checkReader == "" {
		if *to != "" && *to != "*" {
			checkReader = *to
		} else {
			checkReader = "human"
		}
	}
	if resp.Truncated && resp.Total > len(resp.Messages) {
		fmt.Fprintf(env.Stdout, "(showing %d of %d messages; use --limit to see more)\n", len(resp.Messages), resp.Total)
	}
	paneAliases := []string{
		inbox.NormalizeRecipient(g.Target),
		inbox.NormalizeRecipient(os.Getenv("DODO_PANE_UID")),
		inbox.NormalizeRecipient(os.Getenv("DODO_PANE_REF")),
	}
	matchesSelfPane := func(m inbox.Message) bool {
		if !inbox.IsPaneAddress(m.To) || m.RecipientName != "" {
			return false
		}
		for _, a := range paneAliases {
			if a != "" && m.IsDirectTo(a) {
				return true
			}
		}
		return false
	}
	for _, m := range resp.Messages {
		m.Sanitize()
		mark := " "
		if (inbox.NormalizeRecipient(checkReader) == "human" || m.MatchesRecipient(checkReader)) && !m.IsReadBy(checkReader) {
			mark = "*"
		} else if matchesSelfPane(m) && !m.IsReadBy(m.To) {
			mark = "*"
		}
		route := m.From
		if !m.IsBroadcast() {
			route += " -> @" + m.To
		}
		paneLbl := ""
		if m.PaneRef != "" {
			paneLbl = " [" + m.PaneRef + "]"
		} else if m.PaneTag != "" {
			paneLbl = " [" + m.PaneTag + "]"
		} else if m.PaneID > 0 {
			paneLbl = fmt.Sprintf(" [p%d]", m.PaneID)
		}
		replyTag := ""
		if rd := m.ReplyDisplayID(); rd != "" {
			replyTag = " ->" + rd
		}
		if sd := m.SupersedesDisplayID(); sd != "" {
			replyTag += " [replaces " + sd + "]"
		}
		if sbd := m.SupersededByDisplayID(); sbd != "" {
			replyTag += " [superseded by " + sbd + "]"
		}
		if n := m.MaxInjections(); n > 0 {
			replyTag += fmt.Sprintf(" [injected %d/%d]", n, inbox.DefaultMaxInjections)
		}
		if m.Expired {
			mark = " "
			replyTag += " [expired: " + firstString(m.ExpiredReason, "recipient gone") + "]"
		}
		fmt.Fprintf(env.Stdout, "%s %-16s %s  [%-16s%s] (%s)%s  %s\n",
			mark, m.DisplayID(), m.Timestamp.UTC().Format(time.RFC3339), route, paneLbl, m.Kind, replyTag, m.Summary())
		if m.FilePath != "" {
			fmt.Fprintf(env.Stdout, "        File: %s\n", m.FilePath)
		}
		if m.Body != "" && m.Body != m.Title {
			fmt.Fprintf(env.Stdout, "        %s\n", strings.ReplaceAll(strings.TrimSpace(m.Body), "\n", "\n        "))
		}
	}
	return 0, nil
}

func inboxCmdSend(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("inbox send", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)

	from := fs.String("from", "", "sender harness/agent name (e.g. claude, codex, dodo, human)")
	stdin := fs.Bool("stdin", false, "read message from stdin")
	bodyFile := fs.String("body-file", "", "read message from a UTF-8 text file")
	to := fs.String("to", "", "recipient (* for broadcast, or agent name like claude/codex)")
	kind := fs.String("kind", "message", "message kind (message|hook|permission|error|done|alert)")
	title := fs.String("title", "", "optional concise headline")
	attach := fs.String("file", "", "optional related file path")
	replyToRaw := fs.String("reply-to", "", "optional parent message ID to reply to (e.g. msg_a7f3c91e4b2d)")
	supersedesRaw := fs.String("supersedes", "", "optional older message ID replaced by this message (collapses old message in list/unread)")
	wsFlag := fs.Int("workspace", 0, "workspace ID (defaults to $DODO_WORKSPACE_ID or active workspace)")
	wsShort := fs.Int("w", 0, "workspace ID")
	fileOverride := fs.String("inbox-file", "", "override JSONL inbox file path (offline mode)")
	waitReply := fs.Bool("wait-reply", false, "after sending, block until a reply (--reply-to this message) arrives")
	waitTimeout := fs.Duration("timeout", 0, "with --wait-reply: give up after this duration (exit 124); 0 waits forever")

	pos, helped, err := parseInboxFlags(fs, args, env.Stdout)
	if err != nil {
		return 1, err
	}
	if helped {
		return 0, nil
	}
	if *waitTimeout < 0 {
		return 1, errors.New("invalid --timeout: must be >= 0")
	}
	if *waitTimeout > 0 && !*waitReply {
		return 1, errors.New("--timeout requires --wait-reply")
	}
	if g.Target != "" && *to != "" {
		return 1, errors.New("use either -t or --to")
	}
	if g.Target != "" && !inbox.IsPaneAddress(g.Target) {
		return 1, errors.New("inbox -t requires a pane ref or UID")
	}
	if g.Target != "" {
		*to = g.Target
	}
	if *to == "" {
		*to = "*"
	}
	if !inbox.ValidIdentity(*to) && *to != "*" {
		return 1, fmt.Errorf("invalid recipient %q", *to)
	}
	if *from != "" && !inbox.ValidIdentity(*from) {
		return 1, fmt.Errorf("invalid sender %q", *from)
	}
	if (*stdin && *bodyFile != "") || ((*stdin || *bodyFile != "") && len(pos) > 0) {
		return 1, errors.New("choose one of text, -, --stdin or --body-file")
	}
	body := strings.Join(pos, " ")
	var input io.Reader
	if *bodyFile != "" {
		f, e := os.Open(*bodyFile)
		if e != nil {
			return 1, e
		}
		defer f.Close()
		input = f
	} else if *stdin || (len(pos) == 1 && body == "-") || (len(pos) == 0 && env.Stdin != nil && !isTerminalReader(env.Stdin)) {
		if env.Stdin == nil {
			return 1, errors.New("stdin unavailable")
		}
		input = env.Stdin
	}
	if input != nil {
		b, e := io.ReadAll(io.LimitReader(input, 4097))
		if e != nil {
			return 1, e
		}
		body = string(b)
	}
	if err := inbox.ValidateContent(*title, body); err != nil {
		return 1, err
	}
	body = strings.TrimSpace(body)
	if input == nil && env.Stderr != nil && strings.Count(body, "`")%2 == 1 {
		fmt.Fprintln(env.Stderr, "Warning: unmatched backtick in message body; prefer `--stdin <<'EOF'` or `--body-file` to avoid shell quoting/expansion issues.")
	}
	if *attach != "" {
		if inbox.HasUnsafeText(*attach) {
			return 1, errors.New("invalid control character in file path")
		}
		info, e := os.Stat(*attach)
		if e != nil {
			return 1, e
		}
		if !info.Mode().IsRegular() {
			return 1, errors.New("--file requires a regular file")
		}
	}
	if body == "" && strings.TrimSpace(*title) == "" {
		return 1, errors.New("usage: dodo inbox send [--from <agent>] [--to <target|*>] <message>")
	}
	validKind, kerr := inbox.ValidateKind(*kind)
	if kerr != nil {
		return 1, kerr
	}
	*kind = validKind
	senderPane := firstString(os.Getenv("DODO_PANE_UID"), os.Getenv("DODO_PANE_REF"))
	sender := strings.TrimSpace(*from)
	if sender == "" && senderPane == "" {
		sender = firstString(os.Getenv("DODO_WORKER_ID"), "cli")
	}
	var replyTo uint64
	var replyToRef string
	if strings.TrimSpace(*replyToRaw) != "" {
		code, num, rerr := inbox.ParseMessageRef(*replyToRaw)
		if rerr != nil {
			return 1, rerr
		}
		replyToRef = code
		replyTo = num
	}
	var supersedes uint64
	var supersedesRef string
	if strings.TrimSpace(*supersedesRaw) != "" {
		code, num, serr := inbox.ParseMessageRef(*supersedesRaw)
		if serr != nil {
			return 1, serr
		}
		supersedesRef = code
		supersedes = num
	}
	wsExplicit := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "w" || f.Name == "workspace" {
			wsExplicit = true
		}
	})
	var wsID int
	if wsExplicit {
		if *wsFlag < 0 || *wsShort < 0 {
			return 1, errors.New("invalid workspace ID")
		}
		wsID = *wsFlag
		if wsID == 0 {
			wsID = *wsShort
		}
	} else if !inbox.IsPaneAddress(*to) {
		wsID = resolveWorkspaceIDFlag(0, 0)
	}

	req := daemon.MuxInboxRequest{
		Action:        "send",
		SenderPane:    senderPane,
		Target:        g.Target,
		WorkspaceID:   wsID,
		From:          sender,
		To:            *to,
		Kind:          *kind,
		Title:         *title,
		Body:          body,
		FilePath:      *attach,
		ReplyTo:       replyTo,
		ReplyToRef:    replyToRef,
		Supersedes:    supersedes,
		SupersedesRef: supersedesRef,
	}

	var resp daemon.MuxInboxResponse
	if *fileOverride == "" {
		if r, ok, err := callMuxInbox(g, req); ok {
			if err != nil {
				return 1, err
			}
			resp = r
		}
	}
	if !resp.OK {
		path := resolveOfflineInboxPath(g.ConfigPath, g.Dir, *fileOverride)
		st, err := inbox.Open(path, inbox.DefaultMaxMessages)
		if err != nil {
			return 1, err
		}
		if sender == "" {
			sender = firstString(os.Getenv("DODO_WORKER_ID"), senderPane, "cli")
		}
		t := strings.TrimSpace(*title)
		if t == "" {
			t = body
			if nl := strings.IndexByte(t, '\n'); nl >= 0 {
				t = t[:nl]
			}
		}
		saved, err := st.Post(inbox.Message{
			WorkspaceID:    wsID,
			PaneRef:        strings.TrimSpace(os.Getenv("DODO_PANE_REF")),
			ReplyTo:        replyTo,
			ReplyToCode:    replyToRef,
			Supersedes:     supersedes,
			SupersedesCode: supersedesRef,
			From:           sender,
			To:             *to,
			Kind:           *kind,
			Title:          t,
			Body:           body,
			FilePath:       *attach,
		})
		if err != nil {
			return 1, err
		}
		resp = daemon.MuxInboxResponse{
			OK:       true,
			Path:     path,
			Message:  &saved,
			Affected: 1,
		}
	}

	if resp.Warning != "" && env.Stderr != nil {
		fmt.Fprintln(env.Stderr, "Warning: "+resp.Warning)
	}
	if *waitReply {
		if resp.Message == nil {
			return 1, errors.New("--wait-reply: daemon did not return the posted message")
		}
		reply, err := waitInboxReply(g, *fileOverride, *resp.Message, *waitTimeout)
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				return 124, fmt.Errorf("no reply to %s within %s", resp.Message.DisplayID(), *waitTimeout)
			}
			return 1, err
		}
		if g.JSON {
			enc := json.NewEncoder(env.Stdout)
			enc.SetIndent("", "  ")
			return 0, enc.Encode(map[string]any{"ok": true, "sent": resp.Message, "reply": reply, "warning": resp.Warning})
		}
		reply.Sanitize()
		fmt.Fprintf(env.Stdout, "Reply %s from %s to %s: %s\n", reply.DisplayID(), reply.From, resp.Message.DisplayID(), reply.Summary())
		if reply.Body != "" && reply.Body != reply.Title {
			fmt.Fprintf(env.Stdout, "\n%s\n", reply.Body)
		}
		return 0, nil
	}
	if g.JSON {
		enc := json.NewEncoder(env.Stdout)
		enc.SetIndent("", "  ")
		return 0, enc.Encode(resp)
	}
	if resp.Message != nil {
		resp.Message.Sanitize()
		fmt.Fprintf(env.Stdout, "Posted inbox %s (%s -> %s): %s\n",
			resp.Message.DisplayID(), resp.Message.From, resp.Message.To, resp.Message.Summary())
	}
	return 0, nil
}

// inboxListJSON is the stable JSON contract of `inbox list/unread`: every
// field is always present, and `messages` is [] (never omitted) when empty.
type inboxListJSON struct {
	OK        bool            `json:"ok"`
	Path      string          `json:"path,omitempty"`
	Messages  []inbox.Message `json:"messages"`
	Total     int             `json:"total"`
	Unread    int             `json:"unread"`
	Truncated bool            `json:"truncated"`
}

func newInboxListJSON(resp daemon.MuxInboxResponse) inboxListJSON {
	msgs := resp.Messages
	if msgs == nil {
		msgs = []inbox.Message{}
	}
	return inboxListJSON{OK: resp.OK, Path: resp.Path, Messages: msgs, Total: resp.Total, Unread: resp.Unread, Truncated: resp.Truncated}
}

// inboxReplyPollInterval is how often --wait-reply polls for a reply.
var inboxReplyPollInterval = 500 * time.Millisecond

// waitInboxReply polls the inbox (daemon or offline JSONL) until a message
// replying to sent appears, the timeout elapses, or polling fails.
func waitInboxReply(g muxGlobalOpts, fileOverride string, sent inbox.Message, timeout time.Duration) (inbox.Message, error) {
	ctx := context.Background()
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	sentCode := strings.ToLower(sent.DisplayID())
	match := func(msgs []inbox.Message) (inbox.Message, bool) {
		for _, m := range msgs {
			if m.ID > sent.ID && (strings.EqualFold(m.ReplyToCode, sentCode) || (m.ReplyToCode == "" && m.ReplyTo == sent.ID)) {
				return m, true
			}
		}
		return inbox.Message{}, false
	}
	for {
		var msgs []inbox.Message
		handled := false
		if fileOverride == "" {
			r, ok, err := callMuxInbox(g, daemon.MuxInboxRequest{Action: "list", AllWorkspaces: true, SinceID: sent.ID, IncludeSuperseded: true})
			if ok {
				if err != nil {
					return inbox.Message{}, err
				}
				msgs, handled = r.Messages, true
			}
		}
		if !handled {
			st, err := inbox.Open(resolveOfflineInboxPath(g.ConfigPath, g.Dir, fileOverride), inbox.DefaultMaxMessages)
			if err != nil {
				return inbox.Message{}, err
			}
			msgs = st.List(inbox.Filter{SinceID: sent.ID, IncludeSuperseded: true})
		}
		if m, ok := match(msgs); ok {
			return m, nil
		}
		select {
		case <-ctx.Done():
			return inbox.Message{}, ctx.Err()
		case <-time.After(inboxReplyPollInterval):
		}
	}
}

func inboxCmdMark(g muxGlobalOpts, args []string, env muxCLIEnv, unread bool) (int, error) {
	action := "ack"
	if unread {
		action = "unack"
	}
	fs := flag.NewFlagSet("inbox "+action, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	bindCommonMuxFlags(fs, &g)

	reader := fs.String("reader", "", "required harness, numbered instance or addressed recipient")
	ws := fs.Int("workspace", 0, "workspace ID (0 for all workspaces)")
	short := fs.Int("w", 0, "workspace ID (0 for all workspaces)")
	allWS := fs.Bool("all-workspaces", false, "apply across all workspaces (overrides $DODO_WORKSPACE_ID)")
	upToRaw := fs.String("up-to", "", "change visible messages up to and including this message ID (e.g. msg_a7f3c91e4b2d or numeric)")
	all := fs.Bool("all", false, "change all visible messages for reader")
	fileOverride := fs.String("inbox-file", "", "override JSONL inbox file path (offline mode)")

	pos, helped, err := parseInboxFlags(fs, args, env.Stdout)
	if err != nil {
		return 1, err
	}
	if helped {
		return 0, nil
	}
	upToExplicit := false
	wsExplicit := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "up-to" {
			upToExplicit = true
		}
		if f.Name == "w" || f.Name == "workspace" {
			wsExplicit = true
		}
	})
	var upToID uint64
	var upToRef string
	if upToExplicit {
		raw := strings.TrimSpace(*upToRaw)
		if (raw == "" || raw == "0") && !*all {
			return 1, errors.New("invalid --up-to 0: message IDs must be >= 1 (use --all to mark all read)")
		}
		if raw != "" && raw != "0" {
			code, num, rerr := inbox.ParseMessageRef(raw)
			if rerr != nil {
				return 1, fmt.Errorf("invalid --up-to %q: %w", raw, rerr)
			}
			upToRef = code
			upToID = num
		}
	}
	var ids []uint64
	var refs []string
	for _, p := range pos {
		code, n, parseErr := inbox.ParseMessageRef(p)
		if parseErr != nil {
			return 1, parseErr
		}
		if code != "" {
			refs = append(refs, code)
		} else {
			ids = append(ids, n)
		}
	}
	if !*all && upToID == 0 && upToRef == "" && len(ids) == 0 && len(refs) == 0 {
		return 1, fmt.Errorf("inbox %s requires IDs, --up-to or --all", action)
	}

	senderPane := firstString(os.Getenv("DODO_PANE_UID"), os.Getenv("DODO_PANE_REF"))
	effReader := strings.TrimSpace(*reader)
	if effReader == "" {
		if senderPane == "" {
			effReader = strings.TrimSpace(os.Getenv("DODO_WORKER_ID"))
		}
		if effReader == "" && senderPane == "" {
			return 1, errors.New("ack/unack requires an explicit valid --reader (or run inside a Dodo pane)")
		}
	}
	if effReader != "" && !inbox.ValidIdentity(effReader) {
		return 1, errors.New("ack/unack requires an explicit valid --reader")
	}
	if *ws < 0 || *short < 0 {
		return 1, errors.New("invalid workspace ID")
	}
	if *allWS && (*ws > 0 || *short > 0) {
		return 1, errors.New("cannot combine --all-workspaces with -w/--workspace")
	}
	if (*all && (upToExplicit || len(pos) > 0)) || (upToExplicit && len(pos) > 0) {
		return 1, errors.New("choose only one of IDs, --up-to or --all")
	}
	var wsID int
	switch {
	case *allWS:
		wsID = 0
	case wsExplicit:
		wsID = *ws
		if wsID == 0 {
			wsID = *short
		}
	case len(ids) > 0 || len(refs) > 0:
		// Explicit message IDs already identify their target records; do not
		// silently drop cross-workspace IDs via inherited $DODO_WORKSPACE_ID.
		wsID = 0
	default:
		wsID = resolveWorkspaceIDFlag(0, 0)
	}
	req := daemon.MuxInboxRequest{
		Action: action, AllMessages: *all, WorkspaceID: wsID,
		SenderPane:  senderPane,
		Reader:      effReader,
		UpToID:      upToID,
		UpToRef:     upToRef,
		IDs:         ids,
		MessageRefs: refs,
	}
	var resp daemon.MuxInboxResponse
	if *fileOverride == "" {
		if r, handled, err := callMuxInbox(g, req); handled {
			if err != nil {
				return 1, err
			}
			resp = r
			if resp.Identity != "" {
				effReader = resp.Identity
			}
		}
	}
	if !resp.OK {
		if effReader == "" {
			effReader = firstString(os.Getenv("DODO_WORKER_ID"), senderPane)
		}
		if !inbox.ValidIdentity(effReader) {
			return 1, errors.New("ack/unack requires an explicit valid --reader")
		}
		path := resolveOfflineInboxPath(g.ConfigPath, g.Dir, *fileOverride)
		st, err := inbox.Open(path, inbox.DefaultMaxMessages)
		if err != nil {
			return 1, err
		}
		effUpToID := upToID
		if effUpToID == 0 && upToRef != "" {
			rid, rerr := st.ResolveID(upToRef)
			if rerr != nil {
				return 1, rerr
			}
			effUpToID = rid
		}
		allIDs := append([]uint64(nil), ids...)
		if len(refs) > 0 {
			resolved, rerr := st.ResolveIDs(refs)
			if rerr != nil {
				return 1, rerr
			}
			allIDs = append(allIDs, resolved...)
		}
		n, err := st.SetRead(inbox.ReadChange{Reader: effReader, IDs: allIDs, UpTo: effUpToID, WorkspaceID: wsID, Unread: unread, RequireKnown: true})
		if err != nil {
			return 1, err
		}
		resp = daemon.MuxInboxResponse{
			OK:       true,
			Path:     path,
			Identity: effReader,
			Affected: n,
			Unread:   st.UnreadCount(effReader, wsID),
		}
	}
	if g.JSON {
		enc := json.NewEncoder(env.Stdout)
		enc.SetIndent("", "  ")
		return 0, enc.Encode(resp)
	}
	if unread {
		fmt.Fprintf(env.Stdout, "Marked %d message(s) unread for %s (%d unread)\n", resp.Affected, effReader, resp.Unread)
		return 0, nil
	}
	fmt.Fprintf(env.Stdout, "Marked %d message(s) read for %s (%d remaining unread)\n", resp.Affected, effReader, resp.Unread)
	return 0, nil
}

func inboxCmdGet(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("inbox get", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	bindCommonMuxFlags(fs, &g)
	fileOverride := fs.String("inbox-file", "", "override JSONL inbox file path (offline mode)")

	pos, helped, err := parseInboxFlags(fs, args, env.Stdout)
	if err != nil {
		return 1, err
	}
	if helped {
		return 0, nil
	}
	if len(pos) == 0 {
		return 1, errors.New("usage: dodo inbox get <message-id> (e.g. msg_a7f3c91e4b2d or 1)")
	}
	code, id, err := inbox.ParseMessageRef(pos[0])
	if err != nil {
		return 1, err
	}
	req := daemon.MuxInboxRequest{Action: "get", MessageID: id, MessageRef: code}
	var resp daemon.MuxInboxResponse
	if *fileOverride == "" {
		if r, handled, err := callMuxInbox(g, req); handled {
			if err != nil {
				return 1, err
			}
			resp = r
		}
	}
	if !resp.OK {
		path := resolveOfflineInboxPath(g.ConfigPath, g.Dir, *fileOverride)
		st, err := inbox.Open(path, inbox.DefaultMaxMessages)
		if err != nil {
			return 1, err
		}
		var msg inbox.Message
		if code != "" {
			msg, err = st.GetByRef(code)
			if err != nil {
				return 1, err
			}
		} else {
			var ok bool
			msg, ok = st.Get(id)
			if !ok {
				return 1, fmt.Errorf("inbox message %s not found", pos[0])
			}
		}
		resp = daemon.MuxInboxResponse{OK: true, Path: path, Message: &msg}
	}
	if g.JSON {
		enc := json.NewEncoder(env.Stdout)
		enc.SetIndent("", "  ")
		return 0, enc.Encode(resp)
	}
	m := resp.Message
	if m == nil {
		return 1, fmt.Errorf("inbox message %s not found", pos[0])
	}
	m.Sanitize()
	fmt.Fprintf(env.Stdout, "%s  %s  [%s -> %s] (%s)\n", m.DisplayID(), m.Timestamp.UTC().Format(time.RFC3339), m.From, m.To, m.Kind)
	if rd := m.ReplyDisplayID(); rd != "" {
		fmt.Fprintf(env.Stdout, "Reply-To: %s\n", rd)
	}
	if sd := m.SupersedesDisplayID(); sd != "" {
		fmt.Fprintf(env.Stdout, "Supersedes: %s\n", sd)
	}
	if sbd := m.SupersededByDisplayID(); sbd != "" {
		fmt.Fprintf(env.Stdout, "Superseded-By: %s\n", sbd)
	}
	if m.FilePath != "" {
		fmt.Fprintf(env.Stdout, "File: %s\n", m.FilePath)
	}
	if m.Title != "" {
		fmt.Fprintf(env.Stdout, "Title: %s\n", m.Title)
	}
	if m.Body != "" && m.Body != m.Title {
		fmt.Fprintf(env.Stdout, "\n%s\n", m.Body)
	}
	return 0, nil
}

func inboxCmdDelete(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("inbox delete", flag.ContinueOnError)
	skip := fs.Bool("skip-invalid", false, "skip invalid or missing message IDs")
	fs.SetOutput(io.Discard)
	bindCommonMuxFlags(fs, &g)
	fileOverride := fs.String("inbox-file", "", "override JSONL inbox file path (offline mode)")

	pos, helped, err := parseInboxFlags(fs, args, env.Stdout)
	if err != nil {
		return 1, err
	}
	if helped {
		return 0, nil
	}
	if len(pos) == 0 {
		return 1, errors.New("usage: dodo inbox delete <message-id...> (e.g. msg_a7f3c91e4b2d)")
	}
	req := daemon.MuxInboxRequest{Action: "delete", MessageRefs: pos, SkipInvalid: *skip}
	var resp daemon.MuxInboxResponse
	if *fileOverride == "" {
		if r, handled, err := callMuxInbox(g, req); handled {
			if err != nil {
				return 1, err
			}
			resp = r
		}
	}
	if !resp.OK {
		path := resolveOfflineInboxPath(g.ConfigPath, g.Dir, *fileOverride)
		st, err := inbox.Open(path, inbox.DefaultMaxMessages)
		if err != nil {
			return 1, err
		}
		var n int
		var skipped []string
		if *skip {
			n, skipped, err = st.DeleteAvailable(pos)
		} else {
			ids, e := st.ResolveIDs(pos)
			if e != nil {
				return 1, e
			}
			n, err = st.Delete(ids)
		}
		if err != nil {
			return 1, err
		}
		resp = daemon.MuxInboxResponse{OK: true, Path: path, Affected: n, Skipped: skipped}
	}
	if g.JSON {
		enc := json.NewEncoder(env.Stdout)
		enc.SetIndent("", "  ")
		return 0, enc.Encode(resp)
	}
	if len(resp.Skipped) > 0 {
		fmt.Fprintf(env.Stdout, "Skipped %q\n", resp.Skipped)
	}
	fmt.Fprintf(env.Stdout, "Deleted %d inbox message(s)\n", resp.Affected)
	return 0, nil
}

func resolveWorkspaceIDFlag(wsFlag, wsShort int) int {
	if wsFlag > 0 {
		return wsFlag
	}
	if wsShort > 0 {
		return wsShort
	}
	if raw := strings.TrimSpace(os.Getenv("DODO_WORKSPACE_ID")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			return n
		}
	}
	return 0
}

func inboxCmdClear(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("inbox clear", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	allWS := fs.Bool("all", false, "clear messages across all workspaces")
	wsFlag := fs.Int("workspace", 0, "workspace ID to clear (defaults to $DODO_WORKSPACE_ID or active workspace)")
	wsShort := fs.Int("w", 0, "workspace ID to clear")
	fileOverride := fs.String("inbox-file", "", "override JSONL inbox file path (offline mode)")

	if pos, helped, err := parseInboxFlags(fs, args, env.Stdout); err != nil {
		return 1, err
	} else if helped {
		return 0, nil
	} else if len(pos) > 0 {
		return 1, fmt.Errorf("unexpected argument %q for inbox clear", pos[0])
	}
	wsID := resolveWorkspaceIDFlag(*wsFlag, *wsShort)
	req := daemon.MuxInboxRequest{
		Action:        "clear",
		Target:        firstString(g.Target, os.Getenv("DODO_PANE_REF"), os.Getenv("DODO_PANE_UID")),
		WorkspaceID:   wsID,
		AllWorkspaces: *allWS,
	}
	var resp daemon.MuxInboxResponse
	if *fileOverride == "" {
		if r, ok, err := callMuxInbox(g, req); ok {
			if err != nil {
				return 1, err
			}
			resp = r
		}
	}
	if !resp.OK {
		if !*allWS && wsID <= 0 {
			return 1, errors.New("cannot determine current workspace to clear; specify --workspace <id> or pass --all to clear all workspaces")
		}
		path := resolveOfflineInboxPath(g.ConfigPath, g.Dir, *fileOverride)
		st, err := inbox.Open(path, inbox.DefaultMaxMessages)
		if err != nil {
			return 1, err
		}
		clearWS := wsID
		if *allWS {
			clearWS = 0
		}
		n, err := st.Clear(clearWS)
		if err != nil {
			return 1, err
		}
		resp = daemon.MuxInboxResponse{OK: true, Path: path, Affected: n}
	}
	if g.JSON {
		enc := json.NewEncoder(env.Stdout)
		enc.SetIndent("", "  ")
		return 0, enc.Encode(resp)
	}
	fmt.Fprintf(env.Stdout, "Cleared %d inbox message(s)\n", resp.Affected)
	return 0, nil
}

func inboxCmdPath(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("inbox path", flag.ContinueOnError)
	fs.Int("w", 0, "all workspaces share the project inbox file")
	fs.Int("workspace", 0, "all workspaces share the project inbox file")
	fs.SetOutput(io.Discard)
	bindCommonMuxFlags(fs, &g)
	if _, helped, err := parseInboxFlags(fs, args, env.Stdout); err != nil {
		return 1, err
	} else if helped {
		return 0, nil
	}
	path := ""
	if r, ok, err := callMuxInbox(g, daemon.MuxInboxRequest{Action: "path"}); ok && err == nil && r.Path != "" {
		path = r.Path
	}
	if path == "" {
		path = resolveOfflineInboxPath(g.ConfigPath, g.Dir, "")
	}
	if g.JSON {
		return 0, json.NewEncoder(env.Stdout).Encode(map[string]any{"ok": true, "path": path})
	}
	fmt.Fprintln(env.Stdout, path)
	return 0, nil
}

func inboxCmdWatch(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("inbox watch", flag.ContinueOnError)
	pane := fs.Bool("for-pane", false, "also match this Dodo pane and its named instance")
	to := fs.String("to", "", "recipient including broadcasts")
	from := fs.String("from", "", "sender")
	kind := fs.String("kind", "", "message kind")
	direct := fs.Bool("direct", false, "direct messages only")
	ws := fs.Int("workspace", 0, "workspace ID")
	short := fs.Int("w", 0, "workspace ID")
	timeout := fs.Duration("timeout", 0, "stop watching after this duration (exit 124 if nothing matched); 0 = forever")
	once := fs.Bool("once", false, "exit after the first matching event")
	events := fs.String("events", "message", "comma-separated event kinds: message,delivered,acked (or all)")
	fs.SetOutput(io.Discard)
	bindCommonMuxFlags(fs, &g)
	if _, helped, err := parseInboxFlags(fs, args, env.Stdout); err != nil {
		return 1, err
	} else if helped {
		return 0, nil
	}
	if *timeout < 0 {
		return 1, errors.New("invalid --timeout: must be >= 0")
	}
	evTypes, err := parseInboxWatchEvents(*events)
	if err != nil {
		return 1, err
	}
	if *direct && *to == "" {
		return 1, errors.New("--direct requires --to")
	}
	wsID := resolveWorkspaceIDFlag(*ws, *short)
	d, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	uid, ref, instance := "", "", ""
	if *pane {
		uid = inbox.NormalizeRecipient(os.Getenv("DODO_PANE_UID"))
		ref = inbox.NormalizeRecipient(os.Getenv("DODO_PANE_REF"))
		if uid == "" && ref == "" {
			return 1, errors.New("--for-pane requires Dodo pane environment")
		}
		if r, _, e := callMuxInbox(g, daemon.MuxInboxRequest{Action: "identity", Target: firstString(uid, ref)}); e == nil {
			instance = r.Identity
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if *timeout > 0 {
		ctx, cancel = context.WithTimeout(ctx, *timeout)
		defer cancel()
	}
	subReq := daemon.MuxSubscribeRequest{
		Kind:  "events",
		Types: evTypes,
	}
	wanted := make(map[string]bool, len(evTypes))
	for _, t := range evTypes {
		wanted[t] = true
	}
	matchedAny := false
	errStopWatch := errors.New("inbox watch: done")
	err = daemon.Subscribe(ctx, d.SocketPath, subReq, func(raw json.RawMessage) error {
		var ev daemon.MuxEvent
		if json.Unmarshal(raw, &ev) != nil || !wanted[ev.Type] {
			return nil
		}
		var msg inbox.Message
		var ok bool
		if ev.Type == "inbox.message" {
			msg, ok = matchWatchEvent(ev, wsID, *pane, uid, ref, instance, *to, *from, *kind, *direct)
		} else {
			msg, ok = matchLifecycleEvent(ev, wsID, *pane, uid, ref, instance, *to, *from, *kind)
		}
		if !ok {
			return nil
		}
		matchedAny = true
		if g.JSON {
			fmt.Fprintln(env.Stdout, string(raw))
			if *once {
				return errStopWatch
			}
			return nil
		}
		if ev.Type != "inbox.message" {
			label := strings.TrimPrefix(ev.Type, "inbox.")
			if msg.Code != "" {
				fmt.Fprintf(env.Stdout, "%s  %s %s by %s  %s\n", time.UnixMilli(ev.TimestampMs).UTC().Format(time.RFC3339), label, msg.Code, msg.RecipientName, msg.Title)
			} else {
				fmt.Fprintf(env.Stdout, "%s  %s by %s  %s\n", time.UnixMilli(ev.TimestampMs).UTC().Format(time.RFC3339), label, msg.RecipientName, msg.Title)
			}
			if *once {
				return errStopWatch
			}
			return nil
		}
		ev.PaneRef, ev.Detail, ev.Text = msg.PaneRef, msg.Event, msg.Title
		if f, ok := env.Stdout.(*os.File); ok && isTerminalReader(f) && os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb" {
			color := "36"
			switch msg.Kind {
			case "permission", "blocked", "alert":
				color = "33"
			case "error", "worker_failed":
				color = "31"
			case "done", "worker_done":
				color = "32"
			}
			ev.Detail = "\x1b[" + color + "m" + ev.Detail + "\x1b[0m"
		}
		ts := time.UnixMilli(ev.TimestampMs).UTC().Format(time.RFC3339)
		loc := ev.PaneRef
		if loc == "" && ev.PaneID > 0 {
			if ev.WorkspaceID > 0 {
				loc = fmt.Sprintf("w%d:p%d", ev.WorkspaceID, ev.PaneID)
			} else {
				loc = fmt.Sprintf("p%d", ev.PaneID)
			}
		}
		if loc == "" {
			loc = ev.WorkspaceRef
			if loc == "" && ev.WorkspaceID > 0 {
				loc = fmt.Sprintf("w%d", ev.WorkspaceID)
			}
		}
		if loc != "" {
			fmt.Fprintf(env.Stdout, "%s  [%s] %s  %s\n", ts, loc, ev.Detail, ev.Text)
		} else {
			fmt.Fprintf(env.Stdout, "%s  %s  %s\n", ts, ev.Detail, ev.Text)
		}
		if *once {
			return errStopWatch
		}
		return nil
	})
	if errors.Is(err, errStopWatch) {
		return 0, nil
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		// Real --timeout expiry (Subscribe returns nil or DeadlineExceeded).
		if matchedAny {
			return 0, nil
		}
		return 124, nil
	}
	if err != nil {
		return 1, err
	}
	if *timeout > 0 || *once {
		// The daemon closed the stream (restart/shutdown) before the timeout
		// or the first match: that is an error, not a timeout.
		return 1, errors.New("inbox watch: daemon closed the event stream")
	}
	return 0, nil
}

func parseInboxWatchEvents(spec string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	add := func(t string) {
		if !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	for _, part := range strings.Split(spec, ",") {
		switch strings.ToLower(strings.TrimSpace(part)) {
		case "", "message", "messages":
			add("inbox.message")
		case "delivered", "delivery":
			add("inbox.delivered")
		case "acked", "ack":
			add("inbox.acked")
		case "all":
			add("inbox.message")
			add("inbox.delivered")
			add("inbox.acked")
		default:
			return nil, fmt.Errorf("invalid --events %q (expected message, delivered, acked or all)", part)
		}
	}
	return out, nil
}

// matchLifecycleEvent filters inbox.delivered / inbox.acked events. For these,
// --to (and --for-pane) select the reader that received or acknowledged mail;
// they are never treated as broadcasts. Returned fields are sanitized.
func matchLifecycleEvent(ev daemon.MuxEvent, wsID int, pane bool, uid, ref, instance, to, from, kind string) (inbox.Message, bool) {
	if wsID > 0 && ev.WorkspaceID > 0 && ev.WorkspaceID != wsID {
		return inbox.Message{}, false
	}
	msg := inbox.Message{Code: ev.InboxID, From: ev.InboxFrom, To: ev.InboxTo, Kind: ev.InboxKind, RecipientName: ev.InboxRecipient, RecipientRef: ev.InboxRef, Title: ev.Text}
	msg.Sanitize()
	who := inbox.NormalizeRecipient(msg.RecipientName)
	// Pane-keyed state (unnamed panes) is reported under the pane UID; also
	// accept the pane's scoped ref.
	isWho := func(name string) bool {
		name = inbox.NormalizeRecipient(name)
		if name == "" {
			return false
		}
		if name == who {
			return true
		}
		return inbox.IsPaneAddress(who) && (name == inbox.NormalizeRecipient(msg.To) || name == inbox.NormalizeRecipient(msg.RecipientRef))
	}
	if to != "" && !isWho(to) {
		return inbox.Message{}, false
	}
	if pane {
		mine := isWho(instance) || isWho(uid) || isWho(ref)
		if !mine {
			return inbox.Message{}, false
		}
	}
	if from != "" && inbox.NormalizeRecipient(msg.From) != inbox.NormalizeRecipient(from) {
		return inbox.Message{}, false
	}
	if kind != "" && !strings.EqualFold(msg.Kind, kind) {
		return inbox.Message{}, false
	}
	return msg, true
}

func matchWatchEvent(ev daemon.MuxEvent, wsID int, pane bool, uid, ref, instance, to, from, kind string, direct bool) (inbox.Message, bool) {
	if wsID > 0 && ev.WorkspaceID > 0 && ev.WorkspaceID != wsID {
		return inbox.Message{}, false
	}
	msg := inbox.Message{From: ev.InboxFrom, To: ev.InboxTo, Kind: ev.InboxKind, RecipientName: ev.InboxRecipient, RecipientRef: ev.InboxRef, Title: ev.Text, Event: ev.Detail, PaneRef: ev.PaneRef}
	if msg.Kind == "" {
		if i := strings.LastIndex(ev.Detail, ":"); i >= 0 {
			msg.Kind = ev.Detail[i+1:]
			msg.From, msg.To, _ = strings.Cut(ev.Detail[:i], "->")
		}
	}
	msg.Sanitize()
	match := to == "" || msg.MatchesRecipient(to)
	if pane && !msg.IsBroadcast() {
		match = (instance != "" && msg.IsDirectTo(instance)) || (to != "" && msg.IsDirectTo(to))
		if inbox.IsPaneAddress(msg.To) {
			toNorm := inbox.NormalizeRecipient(msg.To)
			refNorm := inbox.NormalizeRecipient(msg.RecipientRef)
			match = (uid != "" && toNorm == uid) || (ref != "" && (toNorm == ref || refNorm == ref))
		}
	}
	if !match || (direct && msg.IsBroadcast()) || (from != "" && inbox.NormalizeRecipient(msg.From) != inbox.NormalizeRecipient(from)) || (kind != "" && !strings.EqualFold(msg.Kind, kind)) {
		return inbox.Message{}, false
	}
	return msg, true
}
