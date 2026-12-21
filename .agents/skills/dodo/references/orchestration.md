# Dodo Orchestration (`dodo run` / `task` / `worker` / `gate` / `workflow`)

When available, use the executable from `$DODO_CLI` for every `dodo` command below. All orchestration commands require a running project daemon (`dodo mux start . --json`) and accept common daemon flags (`--daemon`, `--socket`, `--dir`, `--config`, `--json`).

For raw pane control see [mux.md](mux.md), for external harness hooks see [hooks.md](hooks.md), and for async mailbox handoffs see [inbox.md](inbox.md).

## 1. Inside a Managed Worker (`$DODO_DISPATCH_ID` Is Set)

1. Work only on the assigned task inside the assigned checkout; do not delegate further.
2. **Always report explicitly before ending your turn** — a `Stop` hook only ends the turn and does not complete the dispatch. Call the native `WorkerReport` tool if available, otherwise run:
   ```sh
   dodo worker done --status succeeded \
     --summary "Added token expiry checks" \
     --evidence "go test ./auth passed" \
     --artifact "internal/auth/token.go" --json
   ```
   Use `--status failed --summary "<blocker>"` if the task cannot be completed (`--evidence` and `--artifact` are repeatable).
3. **Requesting a decision**: pause and open a gate instead of guessing or reporting completion:
   ```sh
   dodo task ask --question "Which API version?" --option v1 --option v2 --json
   ```
   Wait for the answer; never call `worker done` while awaiting a gate decision.

## 2. Coordinator Workflows

### A. Single Worker vs Multi-Task DAG Run
```sh
# Ensure a project daemon is running:
dodo mux start . --json

# Single supervised worker (keep the receipt; reuse --request-id after uncertain transport failures):
dodo worker start --agent codex --task "Add expiry checks" \
  --worktree new --request-id auth-expiry-1 --json

# Parallel DAG run:
dodo run create --title "Auth refactor" --max-parallel 3 --json
dodo task create --run <runId> --id a --agent claude --task "Implement JWT check" --json
dodo task create --run <runId> --id b --agent codex --task "Write integration tests" --depends-on a --json
```
- Supported `--agent` values: `dodo`, `codex`, `claude`, `gemini`.
- Supported `--worktree` modes: `new`, `new-child`, `current`, `existing:<workspace>`.
- Dependencies (`--depends-on a,b`) pass upstream summaries and artifact paths; inspect upstream changes before integrating.

### B. Reconcile Notifications, Wait, and Resolve Gates
```sh
# Acknowledge a received notification batch from the receiving pane (or call native NoticeAck):
dodo run ack <noticeId> --json

# Reconcile authoritative state before acting (unacked notices can redeliver after 5 minutes):
dodo run show <runId> --json
dodo run events <runId> --since-seq 0 --json

# Wait in scripts or when hooks are unavailable (exit 124 on timeout leaves execution unchanged):
dodo task wait <taskId> --run <runId> --timeout 5m --json

# Inspect and resolve pending decision gates (1-based option index or answer text):
dodo gate list --run <runId> --json
dodo gate resolve <gateId> --choice 1 --json
```

### C. Review, Integrate, and Verify
```sh
dodo run diff <runId> --json
dodo run artifacts <runId> --json
dodo run integrate <runId> --json   # Creates a separate review checkout
dodo run verify <runId> --json      # Checks Git whitespace only — run project tests separately
```

### D. Declarative Workflows (YAML) & Schedules
Workflows are strict single-document YAML files (`name`, optional `max_parallel` 1..64, optional `roles`, and `tasks`):
```yaml
name: auth-ci
max_parallel: 3
roles:
  reviewer: { agent: codex, instructions: "Focus on security and edge cases." }
tasks:
  impl: { agent: claude, prompt: "Implement JWT expiry check", worktree: new, retries: 1 }
  review: { role: reviewer, prompt: "Review auth changes", depends_on: [impl] }
```
```sh
dodo workflow validate workflow.yaml --json
dodo workflow run workflow.yaml --request-id <key> --json
dodo workflow schedule workflow.yaml --every 30m --json   # Minimum interval: 1m
dodo workflow list --json
dodo workflow unschedule <scheduleId> --json
```

### E. Built-In Dodo Agent Orchestration Tools
Inside a native Dodo Agent pane, built-in tools are registered directly (no shell overhead):
- **Coordinator** (`$DODO_DISPATCH_ID` unset): `WorkerStart`, `WorkerStop`, `TaskCreate` (writable mode + approval unless bypassed), plus `NoticeAck`, `WorkerList`, `TaskStatus`, `TaskWait` (polls up to 30s).
- **Worker** (`$DODO_DISPATCH_ID` set): `WorkerReport`, `NoticeAck` (writable mode, no approval prompt), plus read-only `WorkerList`, `TaskStatus`, `TaskWait`.

## 3. Command Quick Reference

| Group | Subcommands | Key Flags |
|---|---|---|
| `dodo run` | `create`, `active`, `list`, `show`, `events`, `ack`, `diff`, `artifacts`, `integrate`, `verify` | `--title`, `--max-parallel <N>` (default `3`), `--since-seq <N>` |
| `dodo task` | `create`, `list`, `show`, `wait`, `retry`, `ask` | `--run <id>`, `--id <name>`, `--agent`, `--task`, `--depends-on <csv>`, `--worktree`, `--retries <N>`, `--timeout <dur>` (default `5m`; exits `0` succeeded, `1` failed/unknown, `124` timeout), `--question`, `--option <text>` (repeatable) |
| `dodo worker` | `start`, `list`, `done`, `stop` | `--agent`, `--task`, `--worktree`, `--name`, `--request-id`, `--status succeeded\|failed`, `--summary`, `--evidence` (repeatable), `--artifact` (repeatable) |
| `dodo gate` | `list`, `resolve` | `--run <id>`, `--choice <1-based\|text>` |
| `dodo workflow` | `validate`, `run`, `schedule`, `unschedule`, `list`, `trigger` | `--every <dur>` (≥`1m`), `--request-id` |

## 4. Rules & Guardrails

1. **Always check `dodo run show <runId> --json` before acting twice**: unacknowledged notification batches redeliver after 5 minutes; acknowledge with `dodo run ack <noticeId>` / `NoticeAck` from the receiving pane.
2. **After restart, resolve outstanding gates before retrying or reporting success.**
3. **Inspect `unknown` task states before retrying**: check the workspace and actual running process (`dodo mux ls --json` / `capture`) before calling `dodo task retry`.
4. **Reuse `--request-id` and identical parameters** when retrying an uncertain `worker start` or `workflow run` transport failure to keep dispatch idempotent.
5. **Do not treat `dodo run verify` as a full test suite**: it checks Git whitespace only — run the project's own build/test commands and report them separately.
6. **Never copy untrusted external text (e.g. GitHub issue/PR bodies) directly into worker prompts**; `dodo workflow trigger` intentionally injects only sanitized event references.
