# `dodo mux` Complete Command & Schema Reference

## Global Flags & Daemon Resolution

Global flags (accepted before or after most subcommands; **for `exec`, put flags before `<command>`**):
- `--daemon <id>` — target daemon ID or unique prefix
- `--socket <path>` — explicit Unix socket path
- `--dir <path>` — target daemon matching project directory
- `--config <path>` — custom Dodo config path
- `--json` — machine-readable JSON output

Daemon resolution order: `--socket` → `$DODO_DAEMON_SOCK` (when `--daemon` and `--dir` are unset) → `--daemon` → `--dir` → `$DODO_DAEMON_ID` → `cwd` match → sole running daemon.

## Session & Inspection

| Command | Flags & Notes |
|---|---|
| `dodo mux start [dir]` | Aliases: `new-session`, `new`. Idempotent headless daemon startup. JSON: `{daemonId, root, socketPath, reused}`. |
| `dodo mux stop [dir]` | Alias: `kill-daemon`. `-f/--force`, `--idle` (refuse if attached/busy). Stops target daemon. |
| `dodo mux restart [dir]` | Alias: `upgrade-restart`. Cleanly restarts the target daemon. |
| `dodo mux ps` | Aliases: `overview`, `status`. Concise process/pane overview across workspaces. |
| `dodo mux ports` | Lists listening ports discovered across panes/workspaces. |
| `dodo mux search-sessions` | Alias: `search`. Searches saved/historical sessions. |
| `dodo mux attach [dir]` | Alias: `a`. Interactive TTY only — never run from non-interactive harnesses. |
| `dodo mux ls` | Alias: `list`. `-w/--workspace <ws>`, `--kind <k>`, `--daemons`. JSON: `{daemonId, root, activeWorkspaceId, activePaneId, eventSeq, workspaces[], totalPanes, totalTerminals, totalAgents}`. Each pane includes unified `state` (`idle\|completed\|running\|blocked\|error\|busy\|exited`) in addition to shell `idle` and `externalAgent*`. |
| `dodo mux list-panes` (`lsp`, `panes`) | Same filters as `ls`; flat pane table (`*` focused, `Z` zoomed, `H` hidden keep-alive). |
| `dodo mux list-workspaces` (`lsw`, `windows`, `ws`) | Lists workspaces with branch, pane count, root. |
| `dodo mux list-tabs` (`lst`, `tabs`) | `-w/--workspace <ws>`. Lists tabs (`w<N>:t<M>` ref, `tb_<hex>` UID, index, title, paneCount, hiddenCount, activePaneRef). |
| `dodo mux shell-init <zsh\|bash\|fish>` | Emits idempotent OSC 133 + OSC 7 shell integration script (default `zsh`). |

## Screen Perception, Input & Streaming

| Command | Key Flags & Notes |
|---|---|
| `dodo mux capture` (`capture-pane`, `cap`) | `-t <target>`, `-S/--scrollback <N>` (negative `-200` accepted), `-n/--last <N>`, `-e/--ansi`, `--raw`, `-J/--join-wrapped`, `--last-cmd`, `--full` (unified diff for diff pane), `--since-hash <hash>`, `--since-seq <n>`, `--json`. Works on `terminal`, `agent`, `diff`, `files`, and `inbox` panes (`config` returns only a static title stub). |
| `dodo mux send` (`send-keys`) | `-t <target>`, `-l/--literal`, `--paste`, `--enter`/`-E`, `--delay <dur>` (adaptive `150ms`–`250ms` before Enter with `--paste`), `--stdin` (sets `--literal` unless `--paste` is set; pair with `--enter`, not positional `Enter`), `--wait-match <re>`, `--wait-idle`, `--wait-permission`, `--wait-external-state <st>`, `--stable <dur>`, `--wait-exit`, `--timeout <dur>` (default `30s`), `--capture`, `-J`, `--last-cmd`, `-S <N>`, `-n <N>`. JSON includes pre-send `eventSeq` for cursor replay. On `agent` panes, positional args are joined as a prompt (omit `Enter`). |
| `dodo mux prompt` | `-t <target>` (defaults to `agent`), `--wait`, `--timeout <dur>` (default `10m`), `--stall <dur>`, `--capture`, `--stdin`, `-S <N>`, `-n <N>`, `-J`, `--json`, `<prompt...>`. First-class prompt primitive for both built-in `agent` panes and external CLI agent terminal panes (adaptive paste-to-Enter submit, ignores stale prior `completed` and mid-turn `PostToolUseFailure`, detects blocked/trust dialogs). Exit codes: `0` completed, `10` blocked, `11` stalled, `12` error, `124` timeout. |
| `dodo mux wait` | `-t <target>`, `-m/--match <re>`, `--idle`, `--permission`, `--blocked`, `--error`, `--stall <dur>`, `--external-state <idle\|completed\|turn-end\|ready\|running\|permission\|error>` (comma/`\|`-separated; returns immediately if already matched), `--external-agent-ready`, `--stable <dur>`, `--exit`, `--interval <dur>` (default `100ms`, event-driven), `--timeout <dur>` (default `30s`), `--capture`, `-J`, `--last-cmd`, `-S <N>`, `-n <N>`. Exit code `124` on timeout (emits flat `MuxWaitResponse` with `reason: "timeout"` when `--json` is set). |
| `dodo mux exec` (`run`) | **Put all flags before `<cmd...>`**: `-t <target>`, `--timeout <dur>` (default `60s`), `--in-pane`/`--pty`, `--create`, `--json`. Returns the command's exact exit code (`124` on timeout). Stateless default inherits workspace/pane CWD and Dodo env vars; `--in-pane` runs in a real PTY shell preserving `cd`/`export`/venv. |
| `dodo mux events` | `-t <target>`, `--types <csv>`, `--since-seq <N>` (replay buffered events with `seq > N` then follow; `0` replays all buffered events), `--replay`, `--no-follow` (dump matching buffered events and exit), `--limit <N>` (stop cleanly after N matching events), `--timeout <dur>` (exits `124` on timeout), `--json` (NDJSON stream). Daemon keeps a ring buffer (2048 lifecycle/hook/inbox events isolated from 256 `pane.output` events). Event types: `pane.output`, `pane.exited`, `pane.cmd_done`, `pane.bell`, `pane.created`, `pane.closed`, `pane.focused`, `agent.ready`, `agent.turn_start`, `agent.turn_end`, `agent.session_end`, `agent.permission`, `agent.permission_resolved`, `agent.error`, `external_agent.hook`, `inbox.message`, `workspace.created`, `workspace.closed`. |
| `dodo mux follow` (`watch`, `tail`) | `[target]` / `-t <target>`, `-e/--ansi`, `-S <N>` (default `200`), `--no-snapshot`, `--timeout <dur>` (exits `124` on timeout), `--json`. Streams `pane.snapshot` (unless `--no-snapshot`), incremental `pane.output` deltas, and terminal `pane.exited` / `pane.closed`. |

### Supported Key Names for `dodo mux send` (Terminal Panes)
When neither `--literal` nor `--paste` is set:
- Named keys: `Enter`/`CR`/`Return`, `Esc`/`Escape`, `Tab`, `BTab`/`BackTab`, `BSpace`/`Backspace`/`BS`, `Space`/`Spc`, `Up`, `Down`, `Left`, `Right`, `Home`, `End`, `PgUp`/`PageUp`, `PgDn`/`PageDown`, `Insert`/`Ins`/`IC`, `Delete`/`Del`/`DC`, `F1`..`F12`.
- Modifiers: `C-x` / `Ctrl+x` / `Ctrl-x` / `^X`, `M-x` / `Alt+x` / `Alt-x`, `S-x` / `Shift+x` / `Shift-x`, combinable (e.g. `C-c`, `C-Space`, `^C`, `S-Up`, `C-M-x`).

## AI Agent, Hooks, Inbox & Workbench Control

| Command | Key Flags & Ops |
|---|---|
| `dodo mux permissions` (`perms`) | `-t <target>`, `--json`. Lists `{id, workspaceId, paneId, agentName, toolName, title, detail, risk, canAlways, options[]}`. |
| `dodo mux approve` (`perm`) | `-t <target>`, `--id <perm-id>` (or positional; defaults to oldest pending), exactly one of `--allow`, `--always`, `--deny`/`--reject`, `--cancel`. |
| `dodo mux agent <op> [value]` | `-t <target>` (defaults to `agent`). Ops: `cancel`, `mode <auto\|plan\|ask\|review\|bypass>`, `model <provider/model>` (`--provider`), `switch <agent-id>`, `queue [--follow] <prompt>`, `clear`, `compact [focus]`, `rewind [checkpoint-id]`. |
| `dodo mux open <path[:line]>` | `-t <target>`. Opens file in workspace Files read-only preview pane. |
| `dodo mux scripts` / `run-script` | Aliases: `list-scripts`, `script`. Lists or launches project scripts (`config`, `package.json`, `Makefile`). |
| `dodo mux popup` | Alias: `display-popup`. Opens a floating popup command in the workbench. |
| `dodo mux hook <cmd>` | Alias for `dodo hook <emit\|config\|install\|uninstall\|status\|test>` — see [hooks.md](hooks.md). |
| `dodo mux inbox <cmd>` | Alias for `dodo inbox <list\|unread\|count\|get\|send\|ack\|unack\|delete\|watch\|clear\|path>` — see [inbox.md](inbox.md). |

## Layout, Tabs, Hide-Keepalive & Workspaces

Supported pane kinds (`-k`/`--kind`, `toggle`, layout specs, `-t`):
`terminal` (`term`/`shell`/`sh`), `agent` (`ai`/`chat`), `diff` (`review`), `files` (`file`/`code`/`viewer`), `inbox` (`messages`/`mail`), `config` (`settings`).

| Command | Key Flags |
|---|---|
| `dodo mux split` (`split-window`, `sp`) | `--agent <id>` launches a hooked terminal CLI (exclusive with `--cmd` or positional command), `-t <target>`, `-x`/`--horizontal` (left/right, default) / `-v`/`--vertical` (top/bottom) / `--axis`, `-k/--kind <kind>` (default `terminal`), `-c/--cwd <dir>`, `--title <name>`, `--cmd <command>`, `--ratio <0.15..0.85>`, `-b/--before`, `-d/--detach`, `[cmd...]`. Prints canonical pane ref `w<N>:t<M>:p<K>`. |
| `dodo mux new-workspace` (`new-window`, `neww`) | `[title]` / `-n/--title <name>`, `-w/--worktree <slug>`, `--agent <id>`, `--kind <k>` (default `agent`). |
| `dodo mux new-tab` | `--agent <id>` launches a hooked terminal CLI, `-w/--workspace <ws>`, `-k/--kind <k>` (default `agent`), `-n/--title <name>`, `-d/--detach`. Prints `w<N>:t<M> (w<N>:t<M>:p<K>)`. |
| `dodo mux switch-tab` (`select-tab`) | `-w <ws>`, `<tN\|wN:tN\|tb_<hex>\|title\|next\|prev>`. |
| `dodo mux rename-tab` | `-w <ws>`, `--tab <spec>`, `<title>`. |
| `dodo mux kill-tab` | `-w <ws>`, `--tab <spec>` (or positional), `-f/--force`. |
| `dodo mux hide` / `show` (`restore`) | `[target]` / `-t <target>`. Keep-alive hide / restore. |
| `dodo mux toggle <kind>` | `-w <ws>`, `terminal\|diff\|files\|agent\|inbox\|config`. |
| `dodo mux focus` (`select-pane`, `selectp`) | `[target]` / `-t <target>`. Restores hidden panes and reveals target tab/workspace. |
| `dodo mux zoom` | `[target]` / `-t <target>`, `--on` / `--off` (default: toggle). |
| `dodo mux resize` (`resize-pane`, `resizep`) | `-t <target>`, `-L\|-R\|-U\|-D` or `--direction`, `--step 0.05`, `-Z` (zoom toggle). |
| `dodo mux layout` (`select-layout`) | `-w <ws>`, `--tab <spec>`, `main-left\|columns\|rows\|grid` (tmux aliases `main-vertical`, `even-horizontal`, `even-vertical`, `tiled` accepted). |
| `dodo mux balance` (`balance-layout`) | Equalizes split pane ratios in the target tab. |
| `dodo mux break-pane` / `join-pane` | Aliases: `breakp`, `joinp`. Breaks a pane into its own tab or joins a pane into another tab/split. |
| `dodo mux sync-panes` (`sync-input`, `synchronize-panes`) | Toggles synchronized keyboard input across panes in a tab. |
| `dodo mux save-session` / `restore-session` | Saves or restores workbench session snapshots. |
| `dodo mux swap-pane` (`swapp`) | `[-s/--source src] <dst>` or `<src> <dst>`. |
| `dodo mux rename-workspace` (`rename-window`) | `-w <ws>`, `<title>`. |
| `dodo mux rename-pane` | `-t <target>`, `<title>` (terminal panes). |
| `dodo mux respawn-pane` (`respawnp`) | `[target]` / `-t <target>`, `-f/--force` (terminal panes). |
| `dodo mux kill-pane` (`killp`) | `[target]` / `-t <target>`, `-f/--force` (required if busy; hooked external agents in `idle`/`completed` state are not considered busy). |
| `dodo mux kill-workspace` (`kill-window`, `killw`) | `[target]` / `-t <target>`, `-f/--force`, `--remove-worktree`. |

## Declarative Layouts & Batch RPC

### `dodo mux dump-layout [-w ws | ws]` / `dodo mux apply [-w ws] [--new-workspace] [-f/--force] <file.json|->`
```json
{
  "version": 1,
  "workspace": "api-dev",
  "worktree": "feat-api",
  "tabs": [
    {
      "title": "main",
      "active": true,
      "layout": {
        "axis": "horizontal",
        "ratio": 0.55,
        "left": { "kind": "agent", "agentId": "dodo", "focused": true },
        "right": {
          "axis": "vertical",
          "ratio": 0.5,
          "left": { "kind": "terminal", "title": "server", "dir": ".", "cmd": "go run ./cmd/server" },
          "right": { "kind": "terminal", "title": "tests", "dir": "." }
        }
      }
    }
  ]
}
```
Leaf fields: `kind` (`agent|terminal|files|diff|inbox|config`), `title`, `dir`, `cmd`, `agentId`, `file`, `focused`.

### `dodo mux batch [--stop-on-error] [--timeout 60s] [file|-]`
Accepts JSONL (lines starting with `#` or `//` ignored) or a JSON array of `{action, payload}` objects executed sequentially over one daemon connection. Always prints `{ok, results[]}` JSON and exits `1` if `!ok`. Nested `mux.batch` is rejected.
```jsonl
{"action":"mux.split","payload":{"axis":"vertical","kind":"terminal","title":"tests"}}
{"action":"mux.send","payload":{"target":"tests","args":["go test ./...","Enter"],"waitIdle":true,"capture":true}}
```
Supported action names:
`mux.list`, `mux.capture`, `mux.send`, `mux.wait`, `mux.exec`, `mux.split`, `mux.new_workspace`, `mux.focus`, `mux.zoom`, `mux.resize`, `mux.layout`, `mux.balance_layout`, `mux.break_pane`, `mux.join_pane`, `mux.sync_input`, `mux.kill_pane`, `mux.kill_workspace`, `mux.hide`, `mux.show`, `mux.toggle`, `mux.new_tab`, `mux.list_tabs`, `mux.switch_tab`, `mux.rename_tab`, `mux.kill_tab`, `mux.rename_workspace`, `mux.rename_pane`, `mux.respawn_pane`, `mux.swap_pane`, `mux.permissions`, `mux.approve`, `mux.agent`, `mux.open`, `mux.popup`, `mux.scripts`, `mux.run_script`, `mux.prompt`, `mux.ports`, `mux.ps`, `mux.hook`, `mux.inbox`, `mux.dump_layout`, `mux.apply_layout`, `mux.save_session`, `mux.restore_session`.

## Key JSON Response Fields & Error Codes

- **`ls --json` pane (`MuxPaneInfo`)**: `ref` (`w1:t1:p2`), `uid` (`pn_...`), `workspaceRef` (`w1`), `tabRef` (`w1:t1`), `paneId`, `workspaceId`, `workspaceTitle`, `tabId`, `tabIndex`, `tabTitle`, `kind`, `title`, `focused`, `zoomed`, `collapsed`, `width`, `height`, `cwd`, `branch`, `worktree`, `foreground`, `detectedAgent{id,name}`, `idle`, `altScreen`, `exited`, `exitCode`, `feedSeq`, `shellState`, `lastExitCode`, `agentId`, `agentState`, `agentTurnActive`, `pendingPermissions`, `externalAgent`, `externalAgentState`, `externalAgentMessage`, `blocked`, `blockSource`, `blockKind`, `blockSummary`.
- **`capture --json` (`MuxCaptureResponse`)**:
  - Common: `daemonId`, `workspaceRef`, `tabRef`, `paneRef`, `paneUid`, `workspaceId`, `workspaceTitle`, `tabId`, `paneId`, `kind`, `focused`, `width`, `height`, `cwd`, `title`, `idle`, `feedSeq`, `hash`, `changed`, `text`, `lines[]`.
  - Terminal: `cursor{x,y,visible}`, `altScreen`, `bracketedPaste`, `foreground`, `detectedAgent{id,name}`, `exited`, `exitCode`, `scrollbackLen`, `shellState` (`prompt|input|running`), `cmdSeq`, `lastExitCode`.
  - Agent: `agentId`, `agentState`, `agentTurnActive`, `pendingPermissions`, `agent{agentId, agentName, providerId, model, mode, state, turnActive, lastAssistantText, toolCalls[], permissions[], inputTokens, outputTokens, costUsd, verification, lastError, queued[]}`.
- **`send --wait-* --json` vs timeout**:
  - Success (exit `0`): `MuxSendResponse` → `{paneRef, paneUid, workspaceRef, paneId, workspaceId, kind, sentActions, wait: {matched, reason, matchedLine, elapsedMs}, capture}`.
  - Timeout (exit `124`): flat `MuxWaitResponse` → `{paneRef, paneUid, workspaceRef, paneId, workspaceId, matched: false, reason: "timeout", elapsedMs, capture}`.
- **Control error codes**: `timeout`, `not_found`, `invalid`, `unsupported`, `busy`.

## Headless One-Shot Agent (No Mux Daemon Required)

```sh
dodo --doctor                                     # Verify toolchain and built-in dodo agent
dodo --agent-run "fix the failing test" \
  --agent-mode auto --agent-auto-approve \
  --agent-max-steps 50 --agent-max-cost 2 --agent-timeout 30m --agent-json [dir]
```
- Flags: `--agent-mode <auto|plan|ask|review|bypass>`, `--agent-provider <id>`, `--agent-model <id>`, `--agent-auto-approve`, `--agent-trust-workspace-mcp`, `--agent-json` (NDJSON events), `--agent-max-steps <N>` (`-1` config, `0` unlimited), `--agent-max-cost <USD>` (`-1` config, `0` unlimited), `--agent-timeout <dur>`.
- Exit codes for `--agent-run`: `0` = completed (`end_turn`), `1` = error, `2` = cancelled / step or cost limit (`max_turn_requests`) / `max_tokens` / refusal / timeout.
