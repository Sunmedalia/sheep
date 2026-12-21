# Contributing to Sheep Desktop

Thank you for contributing to Sheep Desktop.

## Repository Layout

- `cmd/sheep-engine/` — Engine entrypoint (`--desktop-engine`, `--watch-stdin`, `hook emit`, `--version`).
- `internal/` — Go backend packages (core workbench, agent runtime, guiserver, terminal emulation, orchestration, config, review, search).
- `desktop/` — Wails v3 native desktop shell (`desktop/go.mod`) and macOS bundling script.
- `desktop/frontend/` — React 19, TypeScript, Zustand, Tailwind CSS, xterm.js, and Vitest test suite.

## Development Workflow

1. Run `gofmt -l cmd internal desktop` to ensure Go formatting is clean.
2. Keep configuration decoding backward-compatible (do not reject unknown keys from older configs).
3. Put regression tests next to the package or in `desktop/frontend/src/__tests__/`.
4. Always build `desktop/frontend/dist` before running `cd desktop && go vet ./...` or bundling, since `desktop/embed.go` embeds `all:frontend/dist`.

## Verification Checklist

```bash
go mod verify
go test -race -count=1 ./...
go vet ./...
cd desktop/frontend && pnpm typecheck && pnpm test && pnpm build
cd desktop && go vet ./...
make build-desktop
```
