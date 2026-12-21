package terminal

import (
	"io"
	"strings"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/vt"
)

func TestOSC133PromptClearsStaleOSC9Progress(t *testing.T) {
	s := &Session{
		VT:     vt.NewEmulator(80, 24),
		Width:  80,
		Height: 24,
	}
	s.registerHandlers()
	// Simulate Claude Code setting indeterminate OSC 9;4;3 progress.
	s.Feed([]byte("\x1b]9;4;3\x07"))
	if got := s.ProgressState().State; got != ProgressIndeterminate {
		t.Fatalf("expected ProgressIndeterminate, got %v", got)
	}
	// Returning to shell prompt via OSC 133;A must clear stale progress.
	s.Feed([]byte("\x1b]133;A\x07"))
	if got := s.ProgressState().State; got != ProgressHidden {
		t.Fatalf("expected OSC 133;A to clear stale progress, got %v", got)
	}
	// Same for OSC 133;D command finished.
	s.Feed([]byte("\x1b]9;4;3\x07"))
	s.Feed([]byte("\x1b]133;D;130\x07"))
	if got := s.ProgressState().State; got != ProgressHidden {
		t.Fatalf("expected OSC 133;D to clear stale progress, got %v", got)
	}
	if s.IsCommandRunning() {
		t.Fatal("expected IsCommandRunning=false after OSC 133;D")
	}
}

func TestBashShellIntegrationWrapsPromptCommand(t *testing.T) {
	script, err := ShellInitScript("bash")
	if err != nil {
		t.Fatalf("ShellInitScript(bash): %v", err)
	}
	if !strings.Contains(script, `PROMPT_COMMAND=$'__dodo_precmd_start\n'"${PROMPT_COMMAND}"$'\n__dodo_precmd_end'`) || !strings.Contains(script, `return "$ec"`) {
		t.Fatalf("expected bash integration to newline-bracket existing PROMPT_COMMAND and preserve exit code:\n%s", script)
	}
}

func TestAutonomousOutputIgnoresInteractionRedrawsAndTracksSubmit(t *testing.T) {
	s := NewPipeSession(io.Discard, 80, 24, nil)
	defer s.Close()
	s.FocusReporting = true
	s.MouseReporting = true

	// Pure control sequences (cursor blink, title refresh) must not count.
	s.Feed([]byte("\x1b[?25l\x1b[?25h\x1b]0;Antigravity\x07"))
	if !s.LastAutonomousOutputAt().IsZero() {
		t.Fatal("expected pure control sequences not to trigger autonomous output")
	}

	// Clicking / focusing / blurring / resizing / typing in an idle agent prompt
	// causes immediate TUI redraws that must be suppressed.
	s.Focus()
	s.Feed([]byte("╭─ Antigravity prompt focused ─╮ " + strings.Repeat("x", 150)))
	if !s.LastAutonomousOutputAt().IsZero() {
		t.Fatal("expected focus redraw not to trigger autonomous output")
	}

	s.Mouse(uv.MouseClickEvent{X: 10, Y: 5, Button: uv.MouseLeft})
	s.Feed([]byte("clicked prompt redraw " + strings.Repeat("y", 150)))
	if !s.LastAutonomousOutputAt().IsZero() {
		t.Fatal("expected mouse click redraw not to trigger autonomous output")
	}

	s.Blur()
	s.Feed([]byte("unfocused border redraw " + strings.Repeat("z", 150)))
	if !s.LastAutonomousOutputAt().IsZero() {
		t.Fatal("expected blur redraw not to trigger autonomous output")
	}

	_ = s.Resize(90, 28)
	s.Feed([]byte("SIGWINCH layout redraw " + strings.Repeat("r", 150)))
	if !s.LastAutonomousOutputAt().IsZero() {
		t.Fatal("expected resize redraw not to trigger autonomous output")
	}

	s.Key(uv.Key{Code: 'h', Text: "h"})
	s.Paste("ello world")
	s.Feed([]byte("hello world " + strings.Repeat("e", 150)))
	if !s.LastAutonomousOutputAt().IsZero() {
		t.Fatal("expected non-submit typing/paste echo not to trigger autonomous output")
	}

	// Submitting via Enter followed by visible agent output MUST mark autonomous output.
	s.Key(uv.Key{Code: uv.KeyEnter})
	s.Feed([]byte("Thinking..."))
	if s.LastAutonomousOutputAt().IsZero() {
		t.Fatal("expected visible output after Enter submit to trigger autonomous output")
	}

	s.ResetAutonomousOutput()
	if !s.LastAutonomousOutputAt().IsZero() {
		t.Fatal("expected ResetAutonomousOutput to clear timestamp")
	}

	// UTF-8 CJK characters containing continuation byte 0x9B (国/回/因/图/四/▛)
	// must NOT be mistaken for 8-bit CSI and swallowed.
	var st uint8
	if got := countVisibleOutputBytes(&st, []byte("中国回因图四▛")); got != 7 {
		t.Fatalf("expected 7 visible CJK/block glyphs containing 0x9B, got %d", got)
	}
	// Escape sequences split across chunks must still be skipped cleanly.
	st = 0
	if got := countVisibleOutputBytes(&st, []byte("\x1b[38;2;255;")); got != 0 {
		t.Fatalf("expected 0 visible bytes for partial CSI chunk 1, got %d", got)
	}
	if got := countVisibleOutputBytes(&st, []byte("128;0m")); got != 0 {
		t.Fatalf("expected 0 visible bytes for partial CSI chunk 2, got %d", got)
	}

	// Ctrl+C must clear pending submit state and suppress immediate "Interrupted" redraw.
	s.Key(uv.Key{Code: uv.KeyEnter})
	s.Key(uv.Key{Code: 'c', Mod: uv.ModCtrl})
	s.Feed([]byte("Interrupted. Prompt>"))
	if !s.LastAutonomousOutputAt().IsZero() {
		t.Fatal("expected Ctrl+C interrupt redraw not to re-trigger autonomous output")
	}

	// Blur without FocusReporting must NOT cancel a recent Enter submit.
	s.FocusReporting = false
	s.Key(uv.Key{Code: uv.KeyEnter})
	s.Blur()
	s.Feed([]byte("中国回因图四"))
	if s.LastAutonomousOutputAt().IsZero() {
		t.Fatal("expected CJK output after Enter + non-reporting Blur to mark autonomous output")
	}
}
