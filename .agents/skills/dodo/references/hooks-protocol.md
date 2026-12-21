# `dodo hook` Complete Harness & Protocol Reference

## CLI Commands & Flags

| Command | Aliases | Flags |
|---|---|---|
| `dodo hook status` | — | `--project`, `--json` |
| `dodo hook config <agent>` | `snippet`, `print` | `--binary <cmd>`. Agents: `claude\|gemini\|codex\|cursor\|agy\|pi\|opencode\|generic`. |
| `dodo hook install <agent>` | — | `--project`, `--config-file <path>`, `--binary <cmd>`, `--dry-run`. |
| `dodo hook uninstall <agent>` | `remove` | `--project`, `--config-file <path>`, `--dry-run`, `-y`/`--yes`. |
| `dodo hook test <agent>` | `verify`, `check` | `--project`, `--config-file <path>`, `--socket`, `--daemon`, `--dir`, `--config`. |
| `dodo hook emit [flags] [payload]` | `send`, `report` | `--agent`, `--event`, `--tool`, `--message`, `--file`, `--session`, `--cwd`, `-t`/`--target`, `--socket`, `--daemon`, `--dir`, `--config`, `--strict`, `--inbox`, `--no-inbox`, `--json`. |

All subcommands also work under `dodo mux hook <cmd>`.

## Per-Harness Hook Matrix

| Agent | Installed Events | Wire Protocol (`deny` / `ask` / `additionalContext` / `feedback`) |
|---|---|---|
| `claude` | `SessionStart`, `UserPromptSubmit`, `PreToolUse`, `PostToolUse`, `PostToolUseFailure`, `PermissionRequest`, `Notification`, `Stop`, `SessionEnd` | `deny`/`ask`: exit `0` + `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny\|ask","permissionDecisionReason":"..."}}`. Context: exit `0` + `hookSpecificOutput` (`UserPromptSubmit`, `additionalContext`). Feedback on `PostToolUse`/`PostEdit`: `hookSpecificOutput` (`PostToolUse`, `additionalContext`). |
| `gemini` | `BeforeAgent`, `BeforeTool` (`matcher: "*"`), `AfterTool` (`matcher: "*"`), `AfterAgent`, `SessionEnd` | `deny`: exit `2` + `{"decision":"deny","reason":"..."}`. Context: exit `0` + `{"hookSpecificOutput":{"hookEventName":"BeforeAgent","additionalContext":"..."}}`. |
| `codex` | `SessionStart` (`matcher: ".*"`), `UserPromptSubmit`, `PreToolUse` (`matcher: ".*"`), `PostToolUse` (`matcher: ".*"`), `Stop` (default `hooks.json`; legacy `config.toml` also supported via `--config-file`) | `deny`: exit `2` + stderr reason + stdout `{"decision":"block","reason":"..."}`. Context: exit `0` + `hookSpecificOutput` (`UserPromptSubmit`, `additionalContext`). |
| `cursor` | `beforeShellExecution` (`PreToolUse`/`Bash`), `afterFileEdit` (`PostEdit`/`Edit`), `stop` (`Stop`) | `deny`: exit `2` + `{"decision":"deny","reason":"..."}`. |
| `agy` | `SessionStart`, `PreInvocation`, `PreToolUse` (`matcher: "*"`), `PostToolUse` (`matcher: "*"`), `Stop` (nested under `"dodo"` key in `hooks.json`) | Always prints valid JSON (`{}` fallback). `deny`/`ask`: exit `0` + `{"decision":"deny\|ask","reason":"..."}`. Context (on `PreInvocation` when `invocationNum == 0`): exit `0` + `{"injectSteps":[{"systemMessage":{"systemMessage":"..."}}]}`. |
| `pi` | Managed JS extension: `session_start`, `before_agent_start`, `tool_call`, `tool_execution_end`, `ui_prompt_start`, `agent_settled`, `session_shutdown` | Uses one asynchronous `dodo hook emit --agent pi --stream --strict` process per session. Every forwarded event gets a fresh decision. After a denial or failed tool check, further tool calls are blocked until the next prompt. See Pi transport and privacy below. On `session_start` inside a Dodo pane (`DODO_PANE_UID` or `DODO_PANE_REF`), emits `SessionStart` and (when `ctx.hasUI`) spawns `dodo inbox watch --json --to pi --for-pane` to call `ctx.ui.notify(...)` without submitting terminal input, starting a turn, or acking; cleaned up on `session_shutdown` and `process.once("exit")`. Pi pauses on both `deny` and unsupported `ask` decisions. `additionalContext` on `before_agent_start` returns `{message: {customType: "dodo-inbox", content, display: true}}`. |
| `opencode` | Managed JS plugin: `tool.execute.before`, `tool.execute.after`, `session.idle`, `session.error`, `permission.asked`/`updated`, `file.edited`, `session.deleted` | Calls `dodo hook emit --agent opencode --json` (`spawnSync` 5s timeout, fail-open on timeout/error). Only `deny` on `tool.execute.before` is enforced (throws `new Error(reason)`; `ask` is ignored). |

> **Native `ask` support**: `dodo hook emit` only serializes `decision: "ask"` into a host confirmation response for `claude` and `agy`. The managed Pi extension blocks unsupported `ask` decisions. On `codex`, `gemini`, `cursor`, and `opencode`, `ask` falls through without pausing for confirmation — use `deny` when a cross-harness block is required.

## Stdin JSON Payload Extraction (`emit`)

When a JSON object is passed via stdin (non-TTY) or as a positional argument, missing flags are filled from:
- **Event**: `hook_event_name`, `hookEventName`, `event`, `type`
- **Agent**: `agent`, `agent_name`
- **Tool**: `tool_name`, `toolName`, `tool`, `toolCall.name`
- **Session ID**: `session_id`, `sessionId`, `conversationId`, `thread-id`, `thread_id`
- **CWD**: `cwd`, `workspace`, `working_directory`
- **File path**: `file_path`, `filePath`, `path`, `tool_input.{file_path,path,target_file,notebook_path}`, `toolCall.args.{Path,TargetFile,AbsolutePath,file_path,path}`
- **Message**: `message`, `last_assistant_message`, `last-assistant-message`, `error`, `reason`, `prompt`, `lastUserInput`, `title`, `notification_type`, `terminationReason`, `tool_input.{command,description,file_path,path,pattern}`, `toolCall.args.{CommandLine,command,Query,Path,TargetFile,file_path,path}`

## Event Classification & Side Effects

| Raw Event Patterns (case-insensitive, `-` normalized to `_`) | State | Dodo Policy Event | Side Effects |
|---|---|---|---|
| `clear`, `reset`, `session_end`, `sessionend` | `clear` | — | Clears pane external-agent badge; publishes `agent.session_end` |
| `pretooluse`, `pre_tool_use`, `pre_tool`, `beforetool`, `before_tool` | `running` | `PreToolUse` | Publishes `agent.turn_start` |
| `postedit`, `post_edit` | `running` | `PostEdit` | Triggers Diff Review refresh |
| `posttooluse`, `post_tool_use`, `post_tool`, `aftertool`, `after_tool` | `running` | `PostToolUse` (+ `PostEdit` if edit tool) | Diff refresh on edit tools (`edit`, `write`, `multiedit`, `notebookedit`, `write_file`, `replace`, `patch`, `apply_patch`, `edit_file`, `write_to_file`, `replace_file_content`, `multi_replace_file_content`); if `payload.error` non-empty, stays `running` mid-turn and counts toward 3x consecutive tool failure aggregation |
| `posttoolusefailure`, `tool_error` | `running` | — | Mid-turn tool failure: keeps pane `running` (does not terminate `mux prompt --wait` / `mux wait --error`), emits `external_agent.hook`, and posts one aggregated `error` alert to Inbox every 3 consecutive failures (override with `--inbox`) |
| `error`, `failed`, `failure` | `error` | — | Posts `error` to Inbox (using pane instance name as `from` when set); publishes `agent.error` |
| `permissionrequest`, `permission`, `ask`, `waiting_permission`, `approval` | `permission` | — | Sets `pendingPermissions: 1`; posts `permission` to Inbox; publishes `agent.permission` |
| `notification`, `notify` | Derived from `notification_type`/`type`/`message` (`permission` / `idle` / `error` / `completed`) | — | Posts to Inbox (`permission` / `hook` / `error`) |
| `stop`, `subagentstop`, `afteragent`, `agent_turn_complete`, `turn_complete`, `complete`, `completed`, `done` | `completed` | `Stop` | Diff refresh; posts `done` to Inbox; publishes `agent.turn_end` |
| `userpromptsubmit`, `beforeagent` | `running` | — | Injects up to 5 unread direct inbox messages matching the harness, named pane (`<agent>-*`), or pane ref/UID (framed as untrusted data) and marks `injectedBy` only (stays unread until explicit `ack`; eligible for re-injection after 5m if unacked and unreplied) |
| `preinvocation` | `running` | — | Injects unread direct inbox messages only when `invocationNum == 0` |
| `idle`, `ready`, `waiting_input`, `sessionstart`, `session_start` | `idle` | — | Publishes `agent.ready` (does not emit `agent.turn_end`) |

In addition, any non-`PreToolUse` event carrying a non-empty `--file` / `filePath` whose tool is not read-only (`read`, `read_file`, `view_file`, `glob`, `list_dir`, `find_by_name`, `grep`, `search`, `grep_search`, `outline`) also triggers Diff Review refresh.

### Tool-Name Normalization for Dodo Policy Hooks
- `bash`, `shell`, `run_shell_command`, `run_command`, `terminal`, `command` → `Command`
- `read`, `read_file`, `view_file` → `Read`
- `write`, `write_file`, `write_to_file` → `Write`
- `edit`, `edit_file`, `replace`, `replace_file_content`, `apply_patch` → `Edit`
- `multiedit`, `multi_replace_file_content` → `MultiEdit` (also matches `matchTool: "Edit"`)
- `glob`, `list_dir`, `find_by_name` → `Glob`
- `grep`, `search`, `grep_search` → `Grep`

## Dodo `config.json` Policy Hook Schema

Configure per-external-agent policy hooks in `<UserConfigDir>/dodo/config.json` (or via Dodo Settings → Agent Hooks):
```json
{
  "agents": {
    "claude": {
      "inheritHooks": true,
      "hooks": [
        {
          "event": "PreToolUse",
          "matchTool": "Command",
          "command": "/path/to/guard.sh",
          "args": ["--strict"],
          "timeoutSec": 10,
          "disabled": false
        }
      ]
    }
  }
}
```
- **Execution scope (`mux.hook`)**: runs user-configured commands directly (`exec.CommandContext`, no shell) with `wsRoot` as working directory and `DODO_HOOK_ACTIVE=1` (recursion guard). Unlike built-in native-agent sessions, external `mux.hook` invokes `NewHookRunner(wsRoot, false, false, hooks)` without checking workspace trust, read-only, or remote attributes.
- **Events**: `PreToolUse`, `PostToolUse`, `PostEdit`, `Stop`.
- **Two-layer timeouts & fail-closed vs end-to-end behavior**:
  - Per-command `HookRunner` limit: `timeoutSec` defaults to `15` (clamped `1..120`). Inside `HookRunner`, a non-zero exit, command timeout, or unrecognized decision on `PreToolUse` fails closed to `deny`.
  - The CLI RPC deadline is 20s. OpenCode has a 5s synchronous adapter deadline and fails open on timeout. Pi blocks the tool if its 900ms deadline expires.
- **Stdin to hook command**: `{"event": "...", "tool": "...", "workspace": "...", "payload": {...}}`.
- **Stdout JSON decision**: `{"decision": "allow"|"deny"|"ask", "reason": "...", "feedback": "..."}` (`ask` is natively enforced only on `claude` and `agy`).

## RPC Schema (`mux.hook` in `dodo mux batch` / `emit --json`)

- **Request (`MuxHookRequest`)**: `{target, targetFromEnv, agent, event, tool, message, filePath, sessionId, cwd, deliverInbox, acceptContext, fromHook, payload}`
- **Response (`MuxHookResponse`)**: `{ok, workspaceId, paneId, agent, state, decision, reason, feedback, inboxId, additionalContext}`

## Pi transport and privacy

Upgrade the CLI and restart the daemon, then run `dodo hook install pi` and reload Pi. The extension uses a pinned `--binary /path/to/dodo` if supplied. Otherwise it uses the managed pane's `DODO_CLI`, then `DODO_BIN`, then `dodo` on PATH. Use a trusted executable and environment.

- The bridge runs when a pane UID, pane ref or daemon socket is present. It sends one JSON object per line (up to 512 KiB) over stdin to the local CLI, which forwards it over the daemon socket. Replies arrive in order. The bridge never reuses decisions or retries lost events.
- The 900ms tool deadline includes queue time. Other events have 5s. Tools require an explicit allow decision with `ok` and `piPolicyChecked` both true. A missing daemon, old protocol, invalid response, timeout or unsupported approval request stops tool calls until the next prompt. Outside Dodo the extension does nothing.
- For `PreToolUse`, telemetry receives only string fields `path`, `file_path`, `target_file` and `notebook_path`. The filter excludes URL schemes containing `://`, ASCII control characters, query or fragment delimiters and values over 4096 characters.
- If a matching policy exists and any input was withheld, the daemon blocks the call before running the policy. Command policies also require a nonempty command. Tools without matching policies can run with redacted telemetry.
- To authorize additional fields for trusted local policies, set a comma-separated list of exact top-level names in the Pi environment, for example `DODO_PI_POLICY_FIELDS=command,timeout`. The default list is empty. Each selected value, including nested data or secrets, travels via the CLI and daemon to matching policy hooks in `payload.raw.tool_input`. Command text is also available in the hook's `payload.message`. These additional fields are excluded from ordinary telemetry and inbox messages. Review all matching and inherited hooks before granting access.
- Tool names, paths and working directories can still disclose information. Other lifecycle events can include prompts, permission titles and assistant replies. Keep secrets out of these fields and restrict access to the socket and hook configuration.
- Set `DODO_HOOK_DEBUG=1` for a diagnostic if reading the session branch fails. The diagnostic omits the exception and conversation content.
