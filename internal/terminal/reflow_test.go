package terminal

import (
	"strings"
	"testing"
)

func TestResizeReflowNarrowWidenHardNewlinesWideCharsAndAltScreen(t *testing.T) {
	// 1. Primary screen narrowing & widening preserves full long line without truncation.
	s := newTestVTOnlySession(40, 10)
	longLine := "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ" // 62 chars
	s.Feed([]byte("header\r\n" + longLine))

	// Starts at width 40: header (row 0), 40 chars (row 1), 22 chars (row 2)
	if err := s.Resize(20, 10); err != nil {
		t.Fatal(err)
	}
	narrowCap := s.CaptureScreen(CaptureOptions{ScrollbackLines: 100, JoinWrapped: true})
	if !strings.Contains(narrowCap.Text, longLine) {
		t.Fatalf("narrowing to 20 cols truncated line; captured=%q", narrowCap.Text)
	}
	if !strings.Contains(narrowCap.Text, "header\n") {
		t.Fatalf("hard newline after 'header' must not merge on narrow; captured=%q", narrowCap.Text)
	}

	// Widen to 80 cols -> longLine must unwrap back onto a single physical row!
	if err := s.Resize(80, 10); err != nil {
		t.Fatal(err)
	}
	wideCap := s.CaptureScreen(CaptureOptions{ScrollbackLines: 100, JoinWrapped: false})
	lines := strings.Split(wideCap.Text, "\n")
	if len(lines) < 2 || lines[0] != "header" || lines[1] != longLine {
		t.Fatalf("expected unwrapped single physical row at width 80:\nwant row0='header', row1=%q\ngot lines=%q", longLine, lines)
	}
	// Cursor must follow end of unwrapped longLine at col 62, row 1!
	pos := s.VT.CursorPosition()
	if pos.Y != 1 || pos.X != len(longLine) {
		t.Fatalf("expected reflowed cursor at (62, 1), got (%d, %d)", pos.X, pos.Y)
	}

	// 2. Wide CJK characters never split across narrow odd width boundary.
	s2 := newTestVTOnlySession(20, 6)
	cjk := "中文测试宽字符回流"
	s2.Feed([]byte(cjk))
	if err := s2.Resize(9, 6); err != nil {
		t.Fatal(err)
	}
	if err := s2.Resize(30, 6); err != nil {
		t.Fatal(err)
	}
	cjkCap := s2.CaptureScreen(CaptureOptions{ScrollbackLines: 50})
	if strings.TrimSpace(cjkCap.Text) != cjk {
		t.Fatalf("wide CJK reflow corrupted content: got %q, want %q", strings.TrimSpace(cjkCap.Text), cjk)
	}

	// 3. Alternate screen must NOT reflow (delegate directly to VT.Resize).
	s3 := newTestVTOnlySession(40, 10)
	s3.Feed([]byte("\x1b[?1049h" + strings.Repeat("X", 40) + "Y"))
	if !s3.AltScreenActive() {
		t.Fatal("expected alt screen active")
	}
	if err := s3.Resize(20, 10); err != nil {
		t.Fatal(err)
	}
	if s3.VT.Width() != 20 || s3.VT.Height() != 10 {
		t.Fatalf("expected alt screen resized to 20x10, got %dx%d", s3.VT.Width(), s3.VT.Height())
	}
}

func TestReflowPowerlineSpacesOSC133RemapAndSplitEscapeSafety(t *testing.T) {
	// 1. Trailing styled spaces (Powerline bar) must NOT be misclassified as soft-wrap.
	s := newTestVTOnlySession(20, 8)
	// Row 0: "prompt" + 14 blue-background spaces filling width 20, then hard newline + "nextline".
	s.Feed([]byte("prompt\x1b[44m" + strings.Repeat(" ", 14) + "\x1b[0m\r\nnextline"))
	if err := s.Resize(40, 8); err != nil {
		t.Fatal(err)
	}
	cap1 := s.CaptureScreen(CaptureOptions{JoinWrapped: false})
	lines := strings.Split(cap1.Text, "\n")
	if len(lines) < 2 || strings.TrimSpace(lines[0]) != "prompt" || strings.TrimSpace(lines[1]) != "nextline" {
		t.Fatalf("Powerline trailing spaces falsely merged nextline onto prompt: lines=%q", lines)
	}

	// 2. OSC 133;A PromptRows remap accurately across narrow and widen resizes.
	s2 := newTestVTOnlySession(40, 12)
	longOut := strings.Repeat("A", 60)
	s2.Feed([]byte("\x1b]133;A\x1b\\p1\r\n" + longOut + "\r\n\x1b]133;A\x1b\\p2\r\n"))
	origRows := s2.PromptRows()
	if len(origRows) != 2 || origRows[0] != 0 || origRows[1] != 3 {
		t.Fatalf("unexpected initial prompt rows: %v", origRows)
	}
	// Narrow to width 20 -> 60-char line takes 3 physical rows (rows 1,2,3), so p2 moves to row 4!
	if err := s2.Resize(20, 12); err != nil {
		t.Fatal(err)
	}
	narrowRows := s2.PromptRows()
	if len(narrowRows) != 2 || narrowRows[0] != 0 || narrowRows[1] != 4 {
		t.Fatalf("expected prompt rows remapped to [0 4] at width 20, got %v", narrowRows)
	}
	// Widen to width 80 -> 60-char line unwraps to 1 row (row 1), so p2 moves to row 2!
	if err := s2.Resize(80, 12); err != nil {
		t.Fatal(err)
	}
	wideRows := s2.PromptRows()
	if len(wideRows) != 2 || wideRows[0] != 0 || wideRows[1] != 2 {
		t.Fatalf("expected prompt rows remapped to [0 2] at width 80, got %v", wideRows)
	}

	// 3. Resize during an incomplete CSI sequence must NOT inject \x1b[y;xH mid-sequence.
	s3 := newTestVTOnlySession(40, 10)
	s3.Feed([]byte("hello \x1b[38;5;"))
	if s3.vtParserState.inGround() {
		t.Fatal("expected vtParserState not in ground during incomplete CSI")
	}
	if err := s3.Resize(30, 10); err != nil {
		t.Fatal(err)
	}
	s3.Feed([]byte("196mRED\x1b[0m"))
	if !s3.vtParserState.inGround() {
		t.Fatal("expected vtParserState back in ground after CSI completion")
	}
	cap3 := s3.CaptureScreen(CaptureOptions{})
	if !strings.Contains(cap3.Text, "RED") || strings.Contains(cap3.Text, "196m") {
		t.Fatalf("split CSI sequence was corrupted by reflow cursor injection: %q", cap3.Text)
	}

	// 4. findSafeDrainCut avoids cutting mid-UTF-8 or mid-CSI.
	utf8Buf := []byte("abcd中文efgh") // '中' starts at index 4 (3 bytes: 4,5,6)
	if cut := findSafeDrainCut(utf8Buf, 5); cut != 4 {
		t.Fatalf("findSafeDrainCut split UTF-8 rune: got %d want 4", cut)
	}
	csiBuf := []byte("hello\x1b[38;5;196mworld")
	if cut := findSafeDrainCut(csiBuf, 10); cut != 5 {
		t.Fatalf("findSafeDrainCut split CSI sequence: got %d want 5", cut)
	}

	// 5. vtOSCEsc followed by '[' transitions to vtCSI (not vtGround).
	var tr vtGroundTracker
	tr.advance([]byte("\x1b]0;title\x1b[31"))
	if tr.inGround() || tr.state != vtCSI {
		t.Fatalf("expected ESC [ after OSC to enter vtCSI, got state=%d", tr.state)
	}
	tr.advance([]byte("m"))
	if !tr.inGround() {
		t.Fatalf("expected 'm' to finish CSI back to ground, got state=%d", tr.state)
	}
}
