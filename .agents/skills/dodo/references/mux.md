# Dodo Mux (`dodo mux` / `dodo mx`)

Use `dodo mux` to control a running Dodo workbench daemon from any agent harness or script. Always pass `--json` when parsing results programmatically.

For companion subsystems, see [hooks.md](hooks.md) (`dodo hook`), [inbox.md](inbox.md) (`dodo inbox`), and [orchestration.md](orchestration.md) (`dodo run` / `dodo worker`).

## 1. Connect to a Daemon

- **Inside a Dodo terminal or agent pane**: `$DODO_DAEMON_SOCK`, `$DODO_DAEMON_ID`, `$DODO_WORKSPACE_REF`, `$DODO_WORKSPACE_UID`, `$DODO_TAB_REF`, `$DODO_PANE_REF`, `$DODO_PANE_UID`, and `$DODO_INBOX_FILE` are auto-injected — `dodo mux` connects with zero flags.
- **From an external harness** (Claude Code, Codex, Gemini CLI, Antigravity, scripts):
  1. Ensure a headless daemon is running (idempotent — reuses an existing daemon for that directory):
     ```sh
     dodo mux start /path/to/repo --json
     ```
  2. Target it with `--socket <path>`, `--daemon <id-prefix>`, or `--dir /path/to/repo` (if `cwd` matches a daemon root or only one daemon is running, auto-discovery works without flags; list daemons with `dodo mux ls --daemons --json`).
  3. Inspect live workspaces, tabs, panes, foreground processes, detected CLI agents, and external hook status:
     ```sh
     dodo mux ls --json
     ```

> **Never run `dodo mux attach`** from a non-interactive harness — it requires a real interactive TTY.

## 2. Choose the Right Pattern

| Need | Recommended Command |
|---|---|
| Fast one-off command (clean output + exit code) | `dodo mux exec --dir <repo> --json "<cmd>"` |
| Stateful shell command (keeps `cd`, `export`, venv) | `dodo mux exec --in-pane --create -t <pane> --json "<cmd>"` |
| Background dev server / watcher / interactive TUI | `dodo mux split -v -k terminal --title srv --cmd "<cmd>" -d` → `wait -t srv --match "<ready-re>" --timeout 30s --capture` |
| Start and wait for a hooked external CLI agent | `PANE=$(dodo mux split -x --agent pi --title pi-1 -d)` → `dodo mux wait -t "$PANE" --external-agent-ready --timeout 30s` |
| Drive a peer CLI agent inside a terminal pane | `dodo mux prompt -t "$PANE" --wait --timeout 3m "<prompt>"` (or `dodo mux send -t "$PANE" --paste --enter "<prompt>" --wait-external-state turn-end --timeout 3m --capture`) |
| Drive a Dodo Agent pane | `dodo mux send -t agent "<prompt>" --wait-idle --wait-permission --timeout 5m --capture --json` |
| Unblock an Agent waiting on permission | `dodo mux permissions --json` → `dodo mux approve --id <perm-id> --allow` (or `--always` / `--deny` / `--cancel`) |
| Parallel isolated branch work | `dodo mux new-workspace --worktree <slug> --kind terminal --json` |
| Watch or replay events without polling | `dodo mux wait` (exit `124` on timeout), `dodo mux events --since-seq <N> --json` (exit `124` on `--timeout`), or `dodo mux follow -t <pane>` |
| Bulk multi-step setup in 1 socket round-trip | `dodo mux batch --stop-on-error < ops.jsonl` or `dodo mux apply layout.json` |
| One-shot headless Dodo agent (no daemon needed) | `dodo --agent-run "<prompt>" --agent-mode auto --agent-auto-approve --agent-json` |
| Supervised worker runs, task DAGs, decision gates & workflows | Use `dodo worker` / `dodo run` / `dodo task` / `dodo gate` (see [orchestration.md](orchestration.md)) |
| `dodo mux prompt` | Send a prompt to a built-in `agent` pane or external CLI agent terminal pane with optional `--wait` (waits cleanly for turn end, blocked/trust dialog, stall, or error; ignores stale completed & mid-turn tool failures) |
| Bridge external CLI hooks or async peer handoffs | Use `dodo hook` ([hooks.md](hooks.md)) / `dodo inbox` ([inbox.md](inbox.md)) |

## 3. Target Addressing (`-t`)

| Format | Meaning |
|---|---|
| `""` / `active` / `.` | Active pane (or `$DODO_PANE_REF` / `$DODO_PANE_UID` when inside the same Dodo daemon) |
| `w1:t2:p5` / `pn_<hex>` | Canonical scoped pane ref (also `w1:t2`, `w1`) or persistent opaque UID (`pn_…`, `tb_…`, `ws_…`) — preferred in scripts |
| `last` / `next` / `prev` | Previously focused pane, or next/prev visible pane (`{last}`/`{next}`/`{prev}` also accepted) |
| `left` / `right` / `up` / `down` | Directional neighbor in current tab |
| `term` / `agent` / `diff` / `files` / `inbox` / `config` | First matching kind (active tab visible → hidden keep-alive → other tabs → other workspaces); aliases: `shell`/`sh`, `ai`/`chat`, `review`, `file`/`code`/`viewer`, `messages`/`mail`, `settings` |
| `ws:pane` / `ws:t<N>:p<M>` | Scoped by workspace (`wN`, `ws_<hex>`, title, or branch) and optional tab (`tN`, `tb_<hex>`, or title), e.g. `fix-auth:term`, `w1:t2:p5`, `fix-auth:t2.term` |
| `uid:X` / `ref:X` / `title:X` / `cwd:X` / `agent:X` / `kind:X` | Predicate selectors (`agent:claude` matches both Agent panes and terminal-hosted CLI agents) |
| `state:busy\|idle\|perm\|hidden\|exited` | State predicate selector (`running` aliases `busy`; `permission`/`blocked` alias `perm`) |

## 4. Standard Workflows

### A. Spawn a Terminal, Run Tests, Capture Clean Output
```sh
PANE=$(dodo mux split -v -k terminal -c ./api --title tests -d)
dodo mux send -t "$PANE" "go test ./..." Enter --wait-idle --timeout 2m --capture -J
```
- Use `-J` (`--join-wrapped`) so long URLs, stack traces, or JSON lines do not wrap across rows.
- If the shell loaded `eval "$(dodo mux shell-init zsh)"` (or `bash`/`fish`), add `--last-cmd` to capture **only** the last command's output cleanly, and inspect `lastExitCode` in `--json`.
- For repeated checks, pass `--since-seq <feedSeq>` or `--since-hash <hash>` so unchanged screens return empty text (`changed: false`).

### B. Supervise a Dodo Agent Pane (with Permission Loop)
```sh
dodo mux send -t agent "Fix the failing unit test in auth.go" \
  --wait-idle --wait-permission --timeout 5m --capture --json
```
Inspect the exit code and JSON shape:
- **Exit `0`**: returns `MuxSendResponse` — inspect `.wait.reason`:
  - `"idle"` → turn finished; read `.capture.agent.lastAssistantText`, `.capture.agent.toolCalls`, `.capture.agent.verification`.
  - `"permission"` → agent blocked on approval; inspect `dodo mux permissions --json`, evaluate safety, run `dodo mux approve --id <id> --allow` (or `--deny`), then resume with `dodo mux wait -t agent --idle --permission --capture --json` (which returns flat `MuxWaitResponse` with `.reason` and `.capture`).
- **Exit `124` (timeout)**: stdout emits flat `MuxWaitResponse` (`{.matched: false, .reason: "timeout", .capture: {...}}`, **not** nested under `.wait`); inspect `.capture` or interrupt with `dodo mux agent -t agent cancel`.

### C. Supervise Hooked External CLI Agents in Terminal Panes
Use `dodo mux new-tab --agent pi --json` for a new tab, or `dodo mux split -x --agent pi --json` for a right split (`-v` for down). Reuse the returned `pane.ref`. The daemon resolves the executable and checks user and workspace hooks. Use `dodo hook status --json` and `dodo hook status --project --json` for discovery. Use `--cmd` separately when you need custom arguments.

When Claude Code, Codex, Gemini CLI, AGY, Pi, or OpenCode runs inside a terminal pane with Dodo hooks installed (see [hooks.md](hooks.md)):
- `dodo mux ls --json` exposes `state` (unified state: `idle|completed|running|blocked|error|busy|exited`), `externalAgent`, `externalAgentState` (`running|permission|completed|idle|error`), `externalAgentMessage`, and top-level `eventSeq` (current daemon event cursor). Note: `idle` on a terminal pane reflects shell PTY idle (which stays `false` while an interactive CLI holds the foreground), so inspect `state` or `externalAgentState` instead.
- **Launch + deterministic ready wait** (no `sleep` guessing):
  ```sh
  PANE=$(dodo mux split -x --agent pi --title pi-1 -d)
  dodo mux wait -t "$PANE" --external-agent-ready --timeout 30s --json
  ```
- **Wait for turn completion (returns immediately if already in target state)**:
  ```sh
  # Single-call send + wait (handles send->running->completed transition atomically):
  dodo mux send -t "$PANE" --paste --enter --delay 80ms "<prompt>" \
    --wait-external-state turn-end --wait-permission --timeout 5m --capture --json

  # Or wait independently (returns immediately if already idle/completed, like --permission):
  dodo mux wait -t "$PANE" --external-state turn-end --permission --timeout 5m --json
  ```
- **Cross-process / cursor-based event replay** (safe across separate tool calls):
  ```sh
  # Grab eventSeq from `dodo mux ls --json` or `dodo mux send --json`, then replay later without losing events:
  SEQ=$(dodo mux send -t "$PANE" --paste --enter --delay 80ms "<prompt>" --json | jq -r '.eventSeq')
  dodo mux events -t "$PANE" --since-seq "$SEQ" --types agent.turn_end,agent.permission,agent.error --limit 1 --timeout 5m --json
  ```
- **Safe cleanup without `-f`**: `dodo mux kill-pane -t "$PANE"` allows closing terminal panes whose hooked external agent is `idle` or `completed` while still refusing (`code: "busy"`) when a turn is `running` or waiting on `permission`.

### D. Parallel Git Worktree Execution
```sh
WS_JSON=$(dodo mux new-workspace --worktree fix-auth --kind terminal --json)
dodo mux exec -t fix-auth:term --in-pane --json "git status -s && go test ./..."
# Clean up when finished (--remove-worktree safely deletes a clean worktree dir):
dodo mux kill-workspace fix-auth --remove-worktree
```

### E. Event-Driven Observation (Avoid Sleep/Poll Loops)
```sh
# Wait for server readiness or process exit:
dodo mux wait -t srv --match "listening on :8080" --exit --timeout 30s --capture

# Stream or replay workbench events as NDJSON (exits 124 on --timeout):
dodo mux events --since-seq 42 --types pane.exited,pane.cmd_done,agent.turn_end,agent.permission,external_agent.hook,inbox.message --timeout 60s --json
dodo mux events --replay --no-follow --types agent.turn_end --json

# Tail live output deltas from a pane:
dodo mux follow -t srv --no-snapshot --timeout 30s
```

### F. Keep-Alive Hide/Restore & Declarative Layouts
- Hide a pane without killing its process: `dodo mux hide -t srv`; restore later with `dodo mux show -t srv` (or `dodo mux toggle terminal`).
- Snapshot and recreate multi-tab/split environments:
  ```sh
  dodo mux dump-layout > .dodo-layout.json
  dodo mux apply --new-workspace .dodo-layout.json
  ```

## 5. Rules & Guardrails for Harnesses

1. **Always pin the scoped ref (`w1:t1:p2`) or opaque UID (`pn_...`)** returned by `split` / `ls --json` for subsequent `send` / `wait` / `capture` / `kill-pane` calls so focus changes never hijack your target.
2. **Put `dodo mux exec` flags BEFORE `<cmd>`**: unlike other subcommands, `exec` stops parsing flags at the first positional argument so command flags (`ls -la`, `go test -v`) pass through verbatim.
3. **Know `send` differences by pane kind and `--stdin` behavior**:
   - Terminal panes: use `--paste --enter` (or `--stdin --paste --enter`) for multi-line text/prompts so embedded newlines never prematurely submit; tmux key names (`Enter`, `C-c`, `Esc`, `Up`, `Tab`) work when neither `-l`/`--literal` nor `--paste` is set.
   - With `--stdin` (without `--paste`), `send` automatically enables `--literal` — always pass `--enter` (`-E`) rather than a positional `Enter` token.
   - Dodo `agent` panes: positional args are joined verbatim as the prompt — do **not** append a literal `Enter` token.
4. **Respect busy protection**: `kill-pane`, `kill-workspace`, `kill-tab`, `respawn-pane`, and `apply` refuse to destroy busy agents, active external-agent turns (`running`/`permission`), or running foreground commands (`code: "busy"`). Hooked external agents in `idle` or `completed` state are treated as idle and can be closed safely without `-f`. Inspect with `capture` first; only pass `-f`/`--force` when intentionally terminating active work.
5. **Always bound waits with `--timeout`** and handle exit code `124` explicitly (`wait`, `exec`, `events`, and `follow` all exit `124` on timeout; `wait --json` emits flat `MuxWaitResponse`).
6. **Prefer `exec` over `send`** for non-interactive commands unless you need persistent shell state (`exec --in-pane`) or an interactive PTY (`send` + `wait`).

For the full list of subcommands, flags, tmux key specs, batch JSONL format, JSON schemas, and headless `--agent-run` options, read [mux-commands.md](mux-commands.md).
