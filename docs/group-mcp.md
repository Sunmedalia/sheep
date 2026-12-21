# Dodo Group MCP Server (`dodo mcp group`)

Dodo provides a lightweight, zero-external-dependency local stdio MCP (Model Context Protocol, JSON-RPC 2.0) bridge so external CLI agents (Claude Code, Codex, Gemini CLI, OpenCode, Cursor, AGY, etc.) can interact directly with Dodo Agent Groups using standard MCP tools instead of shell heredocs (`dodo group reply --stdin`) or AGY text-marker envelopes.

## Why Use Group MCP

- **No shell approval friction**: external CLIs invoke structured MCP tools directly instead of running shell commands with heredocs.
- **Full handoff support for AGY & external CLIs**: `group_reply` natively supports `handoff_to`, overcoming the text-marker fallback limitation.
- **Strict identity & safety boundary**:
  - The bridge automatically reads `$DODO_PANE_UID`, `$DODO_PANE_REF`, and `$DODO_GROUP_ID` from the launching environment and attaches them server-side to every RPC call.
  - Tool arguments cannot override caller identity.
  - MCP callers are strictly unprivileged and fail closed: without a valid member `$DODO_PANE_UID` / `$DODO_PANE_REF`, all tools return `unauthorized`.
  - Member panes are authorized strictly to the group(s) they belong to — cross-group reads and replies are rejected by the daemon (`group.ErrUnauthorized`).
  - During blind `independent` review or anonymous `critique` dispatches, read tools (`group_read`, `group_members`, `group_round`, `group_search`) are disabled to preserve blind isolation.
  - Operator-privileged operations (create/delete group, policy changes, sending as `human`, `continue`, `summarize`, `critique`, `council`, `decision`, `stop`, `clear`, `export`) are never exposed.

## Exposed MCP Tools

| Tool | Underlying RPC | Parameters | Description |
| --- | --- | --- | --- |
| `group_reply` | `group.reply` | `dispatch` (required), `body` (required), `group` (optional), `reply_to` (optional), `handoff_to` (optional `string[]`) | Submit an explicit Markdown reply to an active dispatch (`gdsp_...`) with optional explicit peer handoffs. |
| `group_read` | `group.history` | `group` (optional), `since_seq` (optional), `before_seq` (optional), `limit` (optional, default 30, max 200) | Read recent, incremental (`since_seq`), or paginated (`before_seq`) messages. `since_seq` and `before_seq` are mutually exclusive. |
| `group_members` | `group.show` | `group` (optional) | List group members (`alias`, `agentId`, `displayName`, `role`, `status`, `tool`, `effectiveModel`, `effectiveEffort`, `source`, `worktreeMode`, `hidden`, tokens, `hooked`, `paneRef`, etc.). |
| `group_decisions` | `group.decisions` | `group` (optional), `round` (optional), `limit` (optional, default 20, max 200) | List pinned human decisions, optionally scoped to a discussion round. |
| `group_round` | `group.round` | `group` (optional), `round` (optional, default latest) | Inspect a discussion round and its dispatch outcomes. |
| `group_search` | `group.search` | `query` (required), `group` (optional), `limit` (optional, default 20, max 200) | Search group message history by text, `@alias`, or message code. |

When `group` is omitted, the server falls back to `$DODO_GROUP_ID`. Read tools require either an explicit `group` or `$DODO_GROUP_ID`; `group_reply` can also resolve the group from the active `dispatch` ID when `$DODO_GROUP_ID` is unset (e.g., attached panes).

## CLI Usage

Start the stdio bridge manually (normally launched automatically by your MCP client):

```sh
dodo mcp group [--socket <path>] [--daemon <id>] [--dir <path>] [--config <path>]
```

Generate a ready-to-use configuration snippet pointing at the current `dodo` executable's absolute path:

```sh
dodo mcp print-config --client generic   # standard mcpServers JSON
dodo mcp print-config --client claude    # claude mcp add command (--json for .mcp.json)
dodo mcp print-config --client codex     # ~/.codex/config.toml snippet (--json for JSON)
dodo mcp print-config --client gemini    # ~/.gemini/settings.json mcpServers snippet
dodo mcp print-config --client opencode  # opencode.json mcp.dodo-group snippet
dodo mcp print-config --client cursor    # ~/.cursor/mcp.json mcpServers snippet
```

Pass `--dir /path/to/project` when registering globally outside a Dodo pane so the bridge connects to that project's daemon. When launched inside a Dodo pane, omit `--dir` so it automatically uses `$DODO_DAEMON_SOCK`, `$DODO_PANE_UID`, `$DODO_PANE_REF`, and `$DODO_GROUP_ID`.

## Client Setup Examples

### Claude Code

```sh
# Print and run the registration command:
dodo mcp print-config --client claude

# Or emit .mcp.json format:
dodo mcp print-config --client claude --json
```

### Codex

Add the output of `dodo mcp print-config --client codex` to `~/.codex/config.toml`:

```toml
[mcp_servers.dodo-group]
command = "/absolute/path/to/dodo"
args = ["mcp", "group"]
env_vars = ["DODO_DAEMON_SOCK", "DODO_DAEMON_ID", "DODO_PANE_UID", "DODO_PANE_REF", "DODO_GROUP_ID"]
```

### Gemini CLI

Merge the output of `dodo mcp print-config --client gemini` into `~/.gemini/settings.json` (or workspace `.gemini/settings.json`):

```json
{
  "mcpServers": {
    "dodo-group": {
      "command": "/absolute/path/to/dodo",
      "args": ["mcp", "group"]
    }
  }
}
```

### OpenCode

Merge the output of `dodo mcp print-config --client opencode` into `opencode.json`:

```json
{
  "mcp": {
    "dodo-group": {
      "type": "local",
      "command": ["/absolute/path/to/dodo", "mcp", "group"],
      "enabled": true
    }
  }
}
```

### Cursor & Generic MCP Clients

Merge the output of `dodo mcp print-config --client cursor` (or `generic`) into `~/.cursor/mcp.json` or `.mcp.json`:

```json
{
  "mcpServers": {
    "dodo-group": {
      "command": "/absolute/path/to/dodo",
      "args": ["mcp", "group"]
    }
  }
}
```

### AGY (Antigravity)

Configure AGY's MCP settings with the standard `mcpServers` entry printed by `dodo mcp print-config --client generic`. When AGY runs inside a Dodo group pane with `dodo-group` MCP enabled, it can call `group_reply` directly with `dispatch`, `reply_to`, Markdown `body`, and `handoff_to` — avoiding both shell approval prompts and text-marker reply fallbacks.

## Protocol Notes

- Transport: newline-delimited JSON-RPC 2.0 over stdio.
- Frame size limit: 4 MiB per JSON-RPC line (`group_reply` message body limit is 32 KiB per engine policy).
- Supported protocol versions: `2024-11-05` and `2025-03-26`.
- Methods: `initialize`, `notifications/initialized`, `ping`, `tools/list`, `tools/call`.
- Logging: all diagnostics are written strictly to `stderr`; `stdout` carries only valid JSON-RPC frames.
- Clean shutdown on stdin `EOF`, `SIGINT`, or `SIGTERM`.
