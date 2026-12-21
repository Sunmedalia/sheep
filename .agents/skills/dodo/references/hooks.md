# Dodo Hooks (`dodo hook` / `dodo mux hook`)

Use `dodo hook` to bridge external AI CLI harnesses running inside (or alongside) Dodo into the Dodo workbench daemon.

## 1. What Dodo Hooks Enable

1. **Live workbench telemetry**: updates pane status badges (`running`, `permission`, `completed`, `idle`, `error`) in the TUI, `dodo mux ls --json` (`state` and `externalAgent*` fields), `dodo mux events` (`external_agent.hook` + canonical `agent.turn_start` / `agent.permission` / `agent.turn_end` / `agent.error`, replayable with `--since-seq`), and `dodo mux wait` (`--external-state`, `--external-agent-ready`, `--permission`).
2. **Automatic Diff Review refresh**: triggers Git diff refresh on file edits (`PostEdit`, edit `PostToolUse`, `Stop`, or non-readonly `--file`).
3. **Unified policy gating**: evaluates Dodo's `agents.<id>.hooks` (and `nativeAgent.hooks` when `agents.<id>.inheritHooks: true`) with `DODO_HOOK_ACTIVE=1` recursion protection. `deny` is enforced natively on all 7 auto-hookable harnesses, whereas native `ask` confirmation is currently serialized only for `claude` and `agy` (Pi blocks unsupported approval requests, while `codex`, `gemini`, `cursor` and `opencode` continue without prompting).
4. **Shared Inbox alerts, Pi live notifications & turn-start context injection**: posts high-signal events (`permission`, `done`, top-level `error`, `notification`, and repeated 3x consecutive `PostToolUseFailure` streaks) to Dodo's shared inbox with the pane's custom instance name (`pi-1`, etc.) as `from`, automatically injects up to 5 unread direct messages (matching `@<agent>`, named pane `<agent>-*`, or pane ref/UID) at turn start for `claude`, `gemini`, `codex`, `agy`, and `pi` (recording `injectedBy` while keeping messages unread until explicitly acknowledged with `dodo inbox ack`, with 5-minute re-injection cooldown if unacked/unreplied), and surfaces UI-only live inbox notifications in Pi panes without starting a turn.

## 2. Supported Harnesses

### Auto-Installable Harnesses (`install` / `uninstall` / `test` / `config`)

| Agent ID (Aliases) | User Scope Path | Project Scope (`--project`) | Auto Inbox Injection |
|---|---|---|---|
| `claude` (`claude-code`) | `~/.claude/settings.json` | `.claude/settings.local.json` | Yes (`UserPromptSubmit`) |
| `gemini` (`gemini-cli`) | `~/.gemini/settings.json` | `.gemini/settings.json` | Yes (`BeforeAgent`) |
| `codex` (`openai-codex`) | `~/.codex/hooks.json` | `.codex/hooks.json` | Yes (`UserPromptSubmit`) |
| `cursor` (`cursor-agent`) | `~/.cursor/hooks.json` | `.cursor/hooks.json` | No |
| `agy` (`antigravity`) | `~/.gemini/config/hooks.json` | `.agents/hooks.json` | Yes (`PreInvocation`, `invocationNum==0`) |
| `pi` (`pi-coding-agent`) | `~/.pi/agent/extensions/dodo-hook.js` | `.pi/extensions/dodo-hook.js` | Yes (`before_agent_start` + live `session_start` UI toast) |
| `opencode` | `~/.config/opencode/plugins/dodo-hook.js` | `.opencode/plugins/dodo-hook.js` | No |

### Generic / Manual Harnesses
Other CLI agents (`goose`, `aider`, `qwen`, `kimi`, `cline`, `amp`, `kiro`, `copilot`, `droid`, or custom scripts) can emit events directly using `dodo hook emit --agent <name> --event <event>` (see `dodo hook config generic`).

## 3. Standard Workflows

### A. Inspect Installed Harnesses & Health
```sh
dodo hook status              # Check user-scope hooks + daemon reachability
dodo hook status --project    # Check project-local hooks in current repo
dodo hook status --project --json
```
Statuses: `hooked`, `needs repair` (prints exact fix command, including older Pi extensions missing `--for-pane` live notifications), `not installed`, `not found`. Both `status` and `emit` accept `--json` (`install`, `uninstall`, and `test` emit human-readable output).

### B. Preview, Install (or Repair), and Verify End-to-End
```sh
# 1. Preview exact diff/file without writing to disk:
dodo hook install claude --dry-run

# 2. Install or repair (preserves existing user settings & custom hooks):
dodo hook install claude              # user scope
dodo hook install claude --project    # repo-local scope

# Pin explicit binary if `dodo` is not on PATH:
dodo hook install claude --binary /abs/path/to/dodo

# 3. Validate config schema, binary path, daemon reachability, and E2E delivery:
dodo hook test claude
```
`dodo hook install` is idempotent: re-running repairs broken binary paths, missing events, or outdated managed JS extensions (reload Pi or restart the session after updating `pi`). For project-local hooks:
- **Pi** (`dodo hook install pi --project`): start Pi with `pi --approve` so Pi trusts and loads `.pi/extensions/dodo-hook.js` (or install user-scope with `dodo hook install pi`).
- **Codex** (`dodo hook install codex --project`): Codex only loads `.codex/hooks.json` in trusted projects (or with `--dangerously-bypass-hook-trust`); trust the folder or install user-scope with `dodo hook install codex`.

### C. Uninstall Safely (Especially from Non-Interactive Harnesses)
```sh
# Always preview what will be removed first:
dodo hook uninstall claude --dry-run

# Execute removal non-interactively (REQUIRED in scripts/agent harnesses):
dodo hook uninstall claude --yes
```
Other user settings, custom hooks, and combined shell hooks are preserved untouched.

### D. Emit Custom Hook Events
```sh
# Flag-driven:
dodo hook emit --agent my-agent --event PreToolUse --tool Bash --message "go test ./..."
dodo hook emit --agent my-agent --event PostEdit --file internal/auth.go
dodo hook emit --agent my-agent --event PermissionRequest --message "Approve deploy"
dodo hook emit --agent my-agent --event Stop

# Stdin JSON payload + strict JSON response (for testing/integration):
echo '{"hook_event_name":"Stop","cwd":"/path/to/repo","message":"done"}' \
  | dodo hook emit --agent claude --strict --no-inbox --json
```
- **Daemon & worktree routing**: resolves `--socket` / `$DODO_DAEMON_SOCK` / `--daemon` / `--dir`, and automatically falls back to matching `--cwd` against every running daemon's open workspaces and Git worktrees via `mux.list`.
- **Inbox override**: `--inbox` forces inbox delivery even for low-signal events; `--no-inbox` suppresses inbox posting (useful for self-tests).

## 4. Rules & Guardrails for Harnesses

1. **Always preview with `--dry-run` before modifying user-level settings** (`~/.claude/settings.json`, `~/.gemini/config/hooks.json`, etc.), and prefer `--project` when the user only wants hooks enabled for the current repository.
2. **Always pass `--yes` (`-y`) on `dodo hook uninstall`** when running non-interactively — without `--yes`, `uninstall` blocks waiting for `Confirm uninstall? [y/N]:`.
3. **Run `dodo hook test <agent>` after install/repair or moving the `dodo` binary** to confirm the embedded binary path resolves and an end-to-end `emit --strict --no-inbox` succeeds.
4. **For single-event callbacks, omit `--strict`**: default non-strict mode exits `0` silently when no Dodo daemon is running so the host agent never breaks outside Dodo.
5. **Know external policy hook execution and timeout boundaries**:
   - External `mux.hook` evaluates user-configured `agents.<id>.hooks` directly via `exec.CommandContext` (no shell) in the resolved workspace directory (`wsRoot`) with `DODO_HOOK_ACTIVE=1` — it does **not** currently gate on workspace trust, read-only, or remote flags.
   - HookRunner denies a PreToolUse request on nonzero exit, timeout or an unrecognized decision. The CLI RPC deadline is 20s. Keep serial policy checks below the adapter deadline. Pi uses a persistent asynchronous bridge and blocks tools on a 900ms timeout. OpenCode uses a 5s synchronous timeout and fails open. Pi requires explicit approval from the daemon. Matching policies block incomplete input unless the withheld fields are authorized through `DODO_PI_POLICY_FIELDS`. Review [Pi transport and privacy](hooks-protocol.md#pi-transport-and-privacy) before upgrading policies that inspect command text.
   - Only configure `ask` decisions for `claude` or `agy`; use `deny` when blocking must take effect across all harnesses.

For exact per-harness event lists, wire protocols, stdin payload field mappings, event classification rules, tool-name normalization, and `config.json` hook schemas, read [hooks-protocol.md](hooks-protocol.md).
