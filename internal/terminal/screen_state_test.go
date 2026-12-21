package terminal

import (
	"testing"
	"time"
)

func TestClassifyScreenStateApprovalDialogs(t *testing.T) {
	t.Run("claude code boxed permission menu", func(t *testing.T) {
		lines := []string{
			"╭──────────────────────────────────────────╮",
			"│ Bash command                             │",
			"│   rm -rf ./dist                          │",
			"│                                          │",
			"│ Do you want to proceed?                  │",
			"│ ❯ 1. Yes                                 │",
			"│   2. Yes, and don't ask again            │",
			"│   3. No                                  │",
			"│ Esc to cancel                            │",
			"╰──────────────────────────────────────────╯",
		}
		got := ClassifyScreenState(lines, ScreenClassifyOptions{
			Agent:         "claude",
			QuietFor:      800 * time.Millisecond,
			CommandActive: true,
		})
		if got.State != "blocked" || got.Kind != "permission" || got.Source != "screen" || got.Confidence < 0.90 {
			t.Fatalf("expected high-confidence blocked permission, got %+v", got)
		}
		if got.PromptLine == "" {
			t.Fatal("expected non-empty PromptLine summary")
		}
	})

	t.Run("codex / generic approval bar", func(t *testing.T) {
		lines := []string{
			"Command requires approval",
			"Approve execution of `git push origin main`?",
			"[a] Allow once   [r] Reject",
			"Enter to confirm · Esc to cancel",
		}
		got := ClassifyScreenState(lines, ScreenClassifyOptions{
			Agent:         "codex",
			QuietFor:      600 * time.Millisecond,
			CommandActive: true,
		})
		if got.State != "blocked" || got.Kind != "permission" {
			t.Fatalf("expected blocked permission, got %+v", got)
		}
	})

	t.Run("aider / generic anchored y/N prompt", func(t *testing.T) {
		lines := []string{
			"Applied edit to internal/core/main.go",
			"Run shell command `go test ./...`? (Y)es/(N)o [y/N]",
		}
		got := ClassifyScreenState(lines, ScreenClassifyOptions{
			Agent:         "aider",
			QuietFor:      700 * time.Millisecond,
			CommandActive: true,
		})
		if got.State != "blocked" || got.Kind != "permission" {
			t.Fatalf("expected blocked permission for aider y/N, got %+v", got)
		}
	})

	t.Run("generic non-agent confirmation prompt", func(t *testing.T) {
		lines := []string{
			"About to delete 3 files.",
			"Proceed? [y/N]",
		}
		got := ClassifyScreenState(lines, ScreenClassifyOptions{
			QuietFor:      600 * time.Millisecond,
			CommandActive: true,
		})
		if got.State != "blocked" || got.Kind != "confirm" {
			t.Fatalf("expected blocked confirm, got %+v", got)
		}
	})

	t.Run("sudo password prompt", func(t *testing.T) {
		lines := []string{
			"[sudo] password for alice:",
		}
		got := ClassifyScreenState(lines, ScreenClassifyOptions{
			QuietFor:      600 * time.Millisecond,
			CommandActive: true,
		})
		if got.State != "blocked" || got.Kind != "input" {
			t.Fatalf("expected blocked input for password prompt, got %+v", got)
		}
	})

	t.Run("codex folder trust dialog", func(t *testing.T) {
		lines := []string{
			"Do you trust the contents of this directory?",
			"› 1. Yes, continue",
			"  2. No, quit",
			"Press enter to continue",
		}
		got := ClassifyScreenState(lines, ScreenClassifyOptions{
			Agent:         "codex",
			QuietFor:      600 * time.Millisecond,
			CommandActive: true,
		})
		if got.State != "blocked" || got.Kind != "permission" {
			t.Fatalf("expected blocked permission for codex trust dialog, got %+v", got)
		}
	})

	t.Run("agy project trust dialog", func(t *testing.T) {
		lines := []string{
			"Do you trust the contents of this project?",
			"❯ Yes, I trust this folder",
			"  No, exit",
		}
		got := ClassifyScreenState(lines, ScreenClassifyOptions{
			Agent:         "agy",
			QuietFor:      600 * time.Millisecond,
			CommandActive: true,
		})
		if got.State != "blocked" || got.Kind != "permission" {
			t.Fatalf("expected blocked permission for agy trust dialog, got %+v", got)
		}
	})
}

func TestClassifyScreenStateAntiFalsePositives(t *testing.T) {
	t.Run("debounce blocks active streaming", func(t *testing.T) {
		lines := []string{
			"Do you want to proceed?",
			"❯ 1. Yes",
			"  2. No",
		}
		got := ClassifyScreenState(lines, ScreenClassifyOptions{
			Agent:         "claude",
			QuietFor:      100 * time.Millisecond,
			CommandActive: true,
		})
		if got.State != "unknown" {
			t.Fatalf("expected unknown during quiet debounce, got %+v", got)
		}
	})

	t.Run("idle shell never triggers", func(t *testing.T) {
		lines := []string{
			"Proceed? [y/N]",
		}
		got := ClassifyScreenState(lines, ScreenClassifyOptions{
			QuietFor:      2 * time.Second,
			CommandActive: false,
		})
		if got.State != "unknown" {
			t.Fatalf("expected unknown when CommandActive=false, got %+v", got)
		}
	})

	t.Run("fenced markdown code quoting approval box", func(t *testing.T) {
		lines := []string{
			"Here is an example of the prompt format:",
			"```text",
			"Do you want to proceed?",
			"1. Yes",
			"2. No",
			"Proceed? [y/N]",
			"```",
			"Let me know if you want me to change the wording.",
		}
		got := ClassifyScreenState(lines, ScreenClassifyOptions{
			Agent:         "claude",
			QuietFor:      2 * time.Second,
			CommandActive: true,
		})
		if got.State != "unknown" {
			t.Fatalf("fenced code block should not trigger blocked, got %+v", got)
		}
	})

	t.Run("source code and logs mentioning allow/deny", func(t *testing.T) {
		lines := []string{
			`2026-12-14 19:00:01 INFO checking policy`,
			`func checkPolicy() {`,
			`  fmt.Println("Allow once? [y/n]")`,
			`  return allow || deny`,
			`}`,
		}
		got := ClassifyScreenState(lines, ScreenClassifyOptions{
			Agent:         "claude",
			QuietFor:      2 * time.Second,
			CommandActive: true,
		})
		if got.State != "unknown" {
			t.Fatalf("code/log lines should not trigger blocked, got %+v", got)
		}
	})

	t.Run("ordinary prose mentioning allow and reject", func(t *testing.T) {
		lines := []string{
			"The middleware will allow authenticated requests and reject malformed tokens with HTTP 401.",
			"All unit tests passed successfully.",
		}
		got := ClassifyScreenState(lines, ScreenClassifyOptions{
			Agent:         "codex",
			QuietFor:      2 * time.Second,
			CommandActive: true,
		})
		if got.State != "unknown" {
			t.Fatalf("ordinary prose should not trigger blocked, got %+v", got)
		}
	})
}
