# Sheep Desktop

Sheep Desktop is a standalone native GUI workbench for multi-agent coding, built with **Wails v3**, **React + TypeScript + Vite**, and an embedded Go engine (`sheep-engine`).

## Architecture

- **`cmd/sheep-engine`** — Lightweight desktop backend process launched by the native shell in direct (`--desktop-engine`) mode. It also exposes `sheep-engine hook emit` for external CLI lifecycle hooks.
- **`internal/guiserver`** — Loopback HTTP/WebSocket RPC server, PTY streaming bridge, SSE/WS event push, and loopback hook delivery endpoint.
- **`internal/core`** — Workspaces, tabs, BSP pane layouts, terminal panes, native/ACP agent sessions, groups/council, inbox, diff review, and orchestration.
- **`internal/agent` & `internal/acp`** — Native agent loop, tool runtime, MCP/skills, and security guards (`cmdrisk`, `pathguard`, `cross_workspace`).
- **`internal/terminal` & `internal/daemon`** — Server-side VT screen emulation, OSC parsing, ANSI stripping, and shared GUI DTO/path helpers.
- **`desktop/`** — Wails v3 native shell (`main.go`, `native_darwin.go`, `bundle_macos.sh`) and React frontend (`desktop/frontend/`).

## Quick Start

### Prerequisites

- Go (see `go.mod`)
- Node.js 22+ and `pnpm`
- macOS Xcode Command Line Tools (for `make build-desktop`)
- `ripgrep` (`rg`) recommended for workspace search

### Common Commands

```bash
# Build engine binary only
make build-engine

# Build frontend assets
make build-frontend

# Build macOS app bundle (build/bin/Sheep.app)
make build-desktop

# Launch Sheep.app
make run-desktop

# Run Go & Frontend tests
make test

# Full check (race tests, vet, typecheck, frontend build, desktop vet)
make check
```

## Configuration Compatibility

To preserve seamless upgrades from existing installations, Sheep Desktop continues reading and writing:

- Global config: `~/.config/dodo/config.json` (macOS/Linux) or `%AppData%\dodo\config.json` (Windows)
- macOS support files: `~/Library/Application Support/dodo/`
- Project-local overrides: `.dodo/`
- Example config: [config.example.json](config.example.json)

## External CLI Hooks

Sheep Desktop supports lifecycle hooks for Claude Code, Codex, Gemini CLI, Cursor, OpenCode, Pi, and Antigravity (`Settings → External Hooks`):

1. Each running `sheep-engine` starts a loopback HTTP hook bridge authenticated by a per-instance token.
2. Managed terminal panes receive `DODO_HOOK_URL`, `DODO_HOOK_TOKEN`, and `DODO_CLI` automatically.
3. For shared-daemon harnesses outside managed pane env, `sheep-engine` maintains a `0600` runtime discovery file under `<configDir>/runtime/sheep-engine-<pid>.json` so `sheep-engine hook emit` can locate and forward events to the live desktop engine.

## Security Notes

- API keys are stored separately in `0600` secrets files and never echoed back to the UI.
- Desktop bridge endpoints (`/__dodo_desktop/*`) enforce `POST`, bounded request bodies (`64 KiB`), and validate external URLs.
- The Go engine binds strictly to loopback (`127.0.0.1`) with an ephemeral session token.
