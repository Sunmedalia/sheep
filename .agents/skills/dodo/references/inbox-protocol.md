# `dodo inbox` Complete CLI, Tool & Schema Reference

## CLI Commands & Flags (`dodo inbox` / `dodo mux inbox`)

Common daemon flags accepted by all subcommands: `--daemon <id>`, `--socket <path>`, `--dir <path>`, `--config <path>`, `--json`.

| Command | Aliases | Flags & Defaults |
|---|---|---|
| `dodo inbox list` | `ls`, `read`, *(default when no subcommand)* | `--unread`, `--to <recipient>`, `--direct` (with `--to`, excludes `*` broadcasts), `--include-broadcasts`, `--include-superseded` (shows messages replaced via `--supersedes`), `--from <sender>`, `--kind <kind>`, `--reader <id>` (defaults to `--to`, else `human`), `--since <id>`, `--limit <N>` (default `30`; unlimited when `--unread` unless `--limit` is explicit), `-w`/`--workspace <id>` (defaults to `$DODO_WORKSPACE_ID` or target workspace; all workspaces when unset outside Dodo), `--all` (all workspaces), `-t`/`--target <pane>`, `--inbox-file <path>` (forces offline mode). Outputs UTC RFC3339 timestamps; `*` marks unread only for messages visible to `reader`. |
| `dodo inbox unread` | — | Lists unread messages (default unlimited). Excludes `*` broadcasts by default when targeting a named non-human recipient; pass `--include-broadcasts` to include broadcasts. |
| `dodo inbox count` | `status` | Counts unread messages matching list filters before `--limit` (`--json`: `{"unread": N}`). Excludes `*` broadcasts by default for named non-human recipients unless `--include-broadcasts` is set. |
| `dodo inbox get <id>` | `show` | Fetches a single message by `msg_...` code, unambiguous prefix (≥4 hex chars), or legacy numeric ID (including superseded messages, showing `Supersedes:` / `Superseded-By:`). Accepts `--inbox-file <path>`. |
| `dodo inbox send` | `post`, `push` | `--from <agent>` (inferred from pane online, otherwise `$DODO_WORKER_ID` or `cli`), `--to <recipient\|*>` (default `*`), `-t`/`--target <pane-ref\|pn_...>` (mutually exclusive with `--to`; binds destination pane while preserving sender `paneRef`), `--kind <kind>` (default `message`), `--title <headline>` (≤160 B), `--file <path>` (existing regular file, no control/bidi chars), `--reply-to <id>`, `--supersedes <id>` (replaces an earlier message from the same sender/pane and collapses the old message from list/unread/count), `-w`/`--workspace <id>` (conflicts with mismatched `-t`/pane `--to`), `--stdin`, `--body-file <path>`, `--inbox-file <path>`, `<message...>` or `-` (body ≤4096 B, valid UTF-8). Prefer `--stdin <<'EOF'` or `--body-file` whenever body contains backticks or code. |
| `dodo inbox ack`, `unack` | `mark-read`, `mark-unread` | Require `--reader <id>` (auto-inferred from the current pane when running inside a Dodo pane) and exactly one of `<id...>`, `--up-to <id>`, or `--all`. Optional `-w`/`--workspace <id>` (`0` = all workspaces), `--all-workspaces` (overrides `$DODO_WORKSPACE_ID`), `--inbox-file <path>`. Explicit IDs ignore inherited `$DODO_WORKSPACE_ID` unless `-w` is set. Online calls send `scoped-ack`/`scoped-unack` so old daemons fail closed. |
| `dodo inbox delete <id...>` | `del`, `rm` | Deletes IDs atomically by default; `--skip-invalid` atomically deletes available IDs and reports `skipped[]`. Accepts `--inbox-file <path>`. |
| `dodo inbox watch` | `tail`, `follow` | Live daemon required. Filters: `--to <recipient>`, `--direct` (requires `--to`), `--from <sender>`, `--kind <kind>`, `-w`/`--workspace <id>`, `--for-pane` (requires `$DODO_PANE_UID` or `$DODO_PANE_REF`; matches this pane and its named instance). Streams NDJSON with `--json`. For bounded waits with `--timeout`, use `dodo mux events --types inbox.message --timeout <dur> --json`. |
| `dodo inbox clear` | — | `-w`/`--workspace <id>`, `--all`, `-t`/`--target <pane>`, `--inbox-file <path>`. Offline mode without `$DODO_WORKSPACE_ID` requires `--workspace <id>` or `--all`. |
| `dodo inbox path` | — | Accepts `-w`/`--workspace` (all workspaces share one project JSONL file). Prints the JSONL path (`--json`: `{"ok": true, "path": "..."}`). Does **not** accept `--inbox-file`; silently falls back to local path if daemon is unreachable and exits `0`. |

## Native Dodo Agent `Inbox` Tool Schema

Available directly inside Dodo's built-in Native Agent. In read-only modes (`plan`, `ask`, `review`, or read-only host), only `list` and `get` are permitted (`send`, `ack`, `unack`, `delete` return `permissionDenied`). Uses the live `WorkspaceManager` handler inside a workbench, or falls back to `$DODO_INBOX_FILE` / workspace default JSONL when running standalone (`--agent-run`).

```json
{
  "action": "list | get | send | ack | unack | delete",
  "to": "claude | codex | gemini | dodo | human | w1:t1:p2 | pn_7c1e4a09 | *",
  "unread_only": false,
  "include_broadcasts": false,
  "include_superseded": false,
  "all_workspaces": false,
  "since_id": "msg_a7f3c91e4b2d",
  "message_id": "msg_a7f3c91e4b2d",
  "reply_to": "msg_a7f3c91e4b2d",
  "supersedes": "msg_a7f3c91e4b2d",
  "limit": 20,
  "kind": "message | hook | permission | error | done | alert",
  "title": "Optional short headline (<= 160 bytes)",
  "message": "Message body (<= 4096 bytes)",
  "ids": ["msg_a7f3c91e4b2d"],
  "up_to_id": "msg_a7f3c91e4b2d"
}
```
- **Default `list` scope for native `dodo`**: omitting `to` lists all workspace conversations (including peer-to-peer messages); set `unread_only: true` to restrict to messages unread and acknowledgeable by `dodo`. For non-`dodo` callers, omitting `to` scopes to the caller's own aliases + broadcasts.
- **Untrusted framing**: `list` and `get` responses include an explicit untrusted-data header reminding the model that sender labels are unverified.
- **Scoped read mutations**: `ack` and `unack` call `SetRead` scoped to the calling agent's aliases and workspace (`up_to_id` omitted/`"0"` with empty `ids` acks all visible messages in the workspace; `unack` requires `ids` or `message_id`).

## Message Schema (`inbox.Message`)

Each line in `<UserConfigDir>/dodo/inbox/<sha256(abs(root))[:16]>.jsonl` (and entries in `--json` responses):
```json
{
  "id": 14,
  "code": "msg_a7f3c91e4b2d",
  "timestamp": "2026-12-15T13:30:00Z",
  "workspaceId": 1,
  "workspace": "main",
  "paneId": 3,
  "paneRef": "w1:t1:p3",
  "replyTo": 11,
  "replyToCode": "msg_9c10fe4a2b81",
  "from": "pi-1",
  "to": "pn_7c1e4a09",
  "recipientName": "pi-2",
  "recipientRef": "w1:t2:p5",
  "kind": "message",
  "event": "",
  "title": "Auth middleware ready for tests",
  "body": "Refactored token validation; please add unit tests for expired JWTs.",
  "filePath": "internal/auth/middleware.go",
  "injectedBy": {
    "pi-2": 1797139850000
  },
  "repliedBy": {
    "pi-2": 1797139870000
  },
  "readBy": {
    "pi-1": 1797139800000,
    "pi-2": 1797139850000
  }
}
```
- **Allowed `kind` values**: `message`, `hook`, `permission`, `error`, `done`, `alert`, plus orchestration kinds (`status`, `question`, `reply`, `dispatch`, `handoff`, `blocked`, `merge_ready`, `worker_done`, `worker_failed`).
- **Auto-read for sender**: posting records `from` in `readBy` unless the message is pane-addressed to an unnamed pane or to the sender's own name (preventing same-harness sibling suppression).
- **Sanitization & integrity**: C0/C1 control characters, line/paragraph separators, and Unicode bidi overrides/isolates are stripped on write and read (`\n` and `\t` allowed in `body`); `Open` rejects `id == 0` or duplicate sequence IDs.
- **Limits & persistence**: bounded to latest 300 messages (`DefaultMaxMessages`); user `send` rejects titles > 160 bytes or bodies > 4096 bytes; monotonic IDs tracked in sibling `.seq` file; protected by cross-process file locks and atomic temp-file renames (`0600`, with transient-error retry backoff on Windows).

## Batch RPC & Live Events

### `mux.inbox` in `dodo mux batch`
- **Actions**: `list`, `get`, `send`, `ack` / `scoped-ack`, `unack` / `scoped-unack`, `delete`, `clear`, `path`, `identity`.
- **Request (`MuxInboxRequest`)**: `{action, target, senderPane, workspaceId, allWorkspaces, allMessages, skipInvalid, from, to, directOnly, includeSuperseded, kind, event, title, body, filePath, reader, unreadOnly, sinceId, sinceRef, upToId, upToRef, messageId, messageRef, messageRefs[], replyTo, replyToRef, supersedes, supersedesRef, ids[], limit}`.
- **Response (`MuxInboxResponse`)**: `{ok, path, identity, message, messages[], total, truncated, unread, affected, skipped[]}`.

### Live `inbox.message` Event (`dodo inbox watch --json` / `dodo mux events --types inbox.message --json`)
```json
{
  "seq": 88,
  "type": "inbox.message",
  "timestampMs": 1797139800000,
  "workspaceId": 1,
  "workspaceRef": "w1",
  "paneId": 3,
  "paneRef": "w1:t1:p3",
  "inboxId": "msg_a7f3c91e4b2d",
  "inboxFrom": "pi-1",
  "inboxTo": "pn_7c1e4a09",
  "inboxRecipient": "pi-2",
  "inboxRef": "w1:t2:p5",
  "inboxKind": "message",
  "detail": "pi-1->pn_7c1e4a09:message",
  "text": "Auth middleware ready for tests"
}
```

### TUI Integration (`PaneInbox`)
- Open/focus via TUI Menu or `dodo mux new-tab -k inbox` / `dodo mux toggle inbox`.
- Snapshot unread count and recent messages via `dodo mux capture -t inbox`.
