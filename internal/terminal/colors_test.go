package terminal

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/gdamore/tcell/v3"
)

type colorTestTTY struct {
	tcell.Tty
	input  io.Reader
	output bytes.Buffer
}

func (t *colorTestTTY) Read(p []byte) (int, error)  { return t.input.Read(p) }
func (t *colorTestTTY) Write(p []byte) (int, error) { return t.output.Write(p) }

func TestTerminalColorsObserveFragmentedRepliesWithoutChangingInput(t *testing.T) {
	input := "\x1b[Aa\x1b]10;rgb:aaaa/bbbb/cccc\x1b\\\x1b]11;rgb:f/0/8\a\x03\x1b"
	underlying := &colorTestTTY{input: strings.NewReader(input)}
	tty := NewColorTty(underlying)
	var forwarded bytes.Buffer
	buf := make([]byte, 1) // Split every escape, payload and terminator across reads.
	for {
		n, err := tty.Read(buf)
		forwarded.Write(buf[:n])
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if forwarded.String() != input {
		t.Fatal("color detection consumed or changed keyboard/control input")
	}
	if colors := tty.DefaultColors(); colors.Foreground != tcell.GetColor("#aabbcc") || colors.Background != tcell.GetColor("#ff0088") {
		t.Fatal("incorrect terminal colors", colors)
	}
	tty.RequestColors()
	if underlying.output.String() != "\x1b]10;?\a\x1b]11;?\a" {
		t.Fatal("unexpected terminal color request", underlying.output.String())
	}
}

func TestTerminalColorsIgnoreInvalidUnrelatedAndOversizedReplies(t *testing.T) {
	tty := NewColorTty(nil)
	tty.observe([]byte("\x1b]11;#123456\a"))
	want := tty.DefaultColors()
	for _, input := range []string{
		"\x1b]10;?\a", "\x1b]11;rgb:zz/00/00\a", "\x1b]11;rgb:/0/0\a",
		"\x1b]11;rgb:00000/0/0\a", "\x1b]52;c;data\x1b\\",
		"\x1b]11;" + strings.Repeat("f", 4096) + "\x1b\\",
	} {
		tty.observe([]byte(input))
		if tty.DefaultColors() != want {
			t.Fatal("invalid response changed colors", input[:min(40, len(input))])
		}
	}
	tty.observe([]byte("\x1b]10;rgb:0000/0000/0000\a"))
	if tty.DefaultColors().Foreground != tcell.GetColor("#000000") {
		t.Fatal("parser did not recover after oversized response")
	}
}

func TestTerminalColorEnvironmentFallback(t *testing.T) {
	for _, tc := range []struct {
		value  string
		fg, bg tcell.Color
	}{
		{"0;15", tcell.ColorBlack.TrueColor(), tcell.ColorWhite.TrueColor()},
		{"15;default;0", tcell.ColorWhite.TrueColor(), tcell.ColorBlack.TrueColor()},
		{"", tcell.ColorDefault, tcell.ColorDefault},
		{"999;-1", tcell.ColorDefault, tcell.ColorDefault},
	} {
		t.Setenv("COLORFGBG", tc.value)
		if got := ColorsFromEnv(); got.Foreground != tc.fg || got.Background != tc.bg {
			t.Fatal("incorrect COLORFGBG fallback", tc.value, got)
		}
	}
}

func TestColorTtyDEC2031NotificationsAndOnChange(t *testing.T) {
	input := "a\x1b[?997;2nb\x1b[?997;1nc\x1b[?6nc\x1b[?997;2n"
	underlying := &colorTestTTY{input: strings.NewReader(input)}
	tty := NewColorTty(underlying)

	var schemes []ColorScheme
	tty.SetOnChange(func() {
		schemes = append(schemes, tty.ColorScheme())
	})

	tty.EnableColorSchemeNotifications()
	if got := underlying.output.String(); got != "\x1b[?2031h\x1b[?996n" {
		t.Fatalf("EnableColorSchemeNotifications wrote %q, want %q", got, "\x1b[?2031h\x1b[?996n")
	}

	var forwarded bytes.Buffer
	buf := make([]byte, 1) // Fragment every single byte across reads.
	for {
		n, err := tty.Read(buf)
		forwarded.Write(buf[:n])
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if forwarded.String() != input {
		t.Fatalf("DEC 2031 observer mutated input stream: got %q want %q", forwarded.String(), input)
	}
	if got := tty.ColorScheme(); got != ColorSchemeLight {
		t.Fatalf("expected final ColorSchemeLight, got %v", got)
	}
	if len(schemes) != 3 || schemes[0] != ColorSchemeLight || schemes[1] != ColorSchemeDark || schemes[2] != ColorSchemeLight {
		t.Fatalf("unexpected onChange scheme sequence: %+v", schemes)
	}

	// DisableColorSchemeNotifications writes reset exactly once.
	underlying.output.Reset()
	tty.DisableColorSchemeNotifications()
	tty.DisableColorSchemeNotifications()
	if got := underlying.output.String(); got != "\x1b[?2031l" {
		t.Fatalf("DisableColorSchemeNotifications wrote %q, want %q", got, "\x1b[?2031l")
	}
}

func TestDetectedLightModePrecedence(t *testing.T) {
	darkRGB := tcell.NewRGBColor(0x12, 0x11, 0x10)
	lightRGB := tcell.NewRGBColor(0xf7, 0xf3, 0xec)

	// 1. DEC 2031 overrides OSC 11 and COLORFGBG.
	if light, known := DetectedLightMode(ColorSchemeLight, DefaultColors{Background: darkRGB}, DefaultColors{Background: darkRGB}); !known || !light {
		t.Fatalf("expected DEC 2031 Light to take precedence, got light=%v known=%v", light, known)
	}
	if light, known := DetectedLightMode(ColorSchemeDark, DefaultColors{Background: lightRGB}, DefaultColors{Background: lightRGB}); !known || light {
		t.Fatalf("expected DEC 2031 Dark to take precedence, got light=%v known=%v", light, known)
	}
	// 2. OSC 11 overrides COLORFGBG when DEC 2031 is unknown.
	if light, known := DetectedLightMode(ColorSchemeUnknown, DefaultColors{Background: lightRGB}, DefaultColors{Background: darkRGB}); !known || !light {
		t.Fatalf("expected OSC 11 Light to override COLORFGBG, got light=%v known=%v", light, known)
	}
	// 3. COLORFGBG fallback when both DEC 2031 and OSC 11 are unknown.
	if light, known := DetectedLightMode(ColorSchemeUnknown, DefaultColors{}, ColorsFromEnvValue("0;15")); !known || !light {
		t.Fatalf("expected COLORFGBG light fallback, got light=%v known=%v", light, known)
	}
	if light, known := DetectedLightMode(ColorSchemeUnknown, DefaultColors{}, ColorsFromEnvValue("15;0")); !known || light {
		t.Fatalf("expected COLORFGBG dark fallback, got light=%v known=%v", light, known)
	}
	// 4. Unknown when none are available.
	if light, known := DetectedLightMode(ColorSchemeUnknown, DefaultColors{}, DefaultColors{}); known || light {
		t.Fatalf("expected unknown=false when no signal available, got light=%v known=%v", light, known)
	}
}

func TestColorTtyOnChangeNotifiesWithoutDeadlock(t *testing.T) {
	tty := NewColorTty(nil)
	calls := 0
	var last DefaultColors
	tty.SetOnChange(func() {
		calls++
		// Must be safe to call DefaultColors() re-entrantly inside callback.
		last = tty.DefaultColors()
	})

	tty.observe([]byte("\x1b]11;rgb:ffff/ffff/ffff\a"))
	if calls != 1 || last.Background != tcell.GetColor("#ffffff") {
		t.Fatalf("expected 1 callback with white bg, got calls=%d last=%+v", calls, last)
	}
	// Identical reply must not fire a redundant callback.
	tty.observe([]byte("\x1b]11;rgb:ffff/ffff/ffff\a"))
	if calls != 1 {
		t.Fatalf("expected duplicate reply not to re-fire callback, got calls=%d", calls)
	}
	// Invalid reply must not fire callback.
	tty.observe([]byte("\x1b]10;rgb:zz/00/00\a"))
	if calls != 1 {
		t.Fatalf("expected invalid reply not to fire callback, got calls=%d", calls)
	}
	// Valid FG reply updates and fires again.
	tty.observe([]byte("\x1b]10;rgb:1111/2222/3333\x1b\\"))
	if calls != 2 || last.Foreground != tcell.GetColor("#112233") {
		t.Fatalf("expected 2nd callback with #112233 fg, got calls=%d last=%+v", calls, last)
	}
}
