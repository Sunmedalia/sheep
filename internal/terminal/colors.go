package terminal

import (
	"math"
	"os"
	"strconv"
	"strings"
	"sync"

	"github.com/charmbracelet/x/ansi"
	"github.com/gdamore/tcell/v3"
)

// ColorScheme represents the outer terminal's reported dark/light preference
// (e.g. via DEC Mode 2031 / CSI ? 997 ; 1/2 n).
type ColorScheme uint8

const (
	ColorSchemeUnknown ColorScheme = iota
	ColorSchemeDark
	ColorSchemeLight
)

func (s ColorScheme) String() string {
	switch s {
	case ColorSchemeDark:
		return "dark"
	case ColorSchemeLight:
		return "light"
	default:
		return "unknown"
	}
}

type DefaultColors struct {
	Foreground, Background tcell.Color
}

// ColorTty observes OSC 10/11 replies and DEC Mode 2031 color scheme reports
// (CSI ? 997 ; 1/2 n) without consuming or delaying input.
// tcell's own parser discards these replies, including fragmented responses.
// All writes share a lock so color requests cannot split screen escape codes.
type ColorTty struct {
	tcell.Tty
	writeMu      sync.Mutex
	mu           sync.Mutex
	colors       DefaultColors
	scheme       ColorScheme
	schemeNotify bool
	onChange     func()
	state        int
	osc          []byte
	csi          []byte
	csiTrunc     bool
}

func NewColorTty(tty tcell.Tty) *ColorTty { return &ColorTty{Tty: tty} }

func (t *ColorTty) Write(p []byte) (int, error) {
	t.writeMu.Lock()
	defer t.writeMu.Unlock()
	return t.Tty.Write(p)
}

func (t *ColorTty) RequestColors() {
	_, _ = t.Write([]byte(ansi.RequestForegroundColor + ansi.RequestBackgroundColor))
}

// EnableColorSchemeNotifications subscribes to DEC Mode 2031 live dark/light
// push updates and requests the current color scheme via CSI ? 996 n.
func (t *ColorTty) EnableColorSchemeNotifications() {
	t.mu.Lock()
	t.schemeNotify = true
	t.mu.Unlock()
	_, _ = t.Write([]byte(ansi.SetModeLightDark + ansi.RequestLightDarkReport))
}

// DisableColorSchemeNotifications turns off DEC Mode 2031 push notifications
// if they were enabled so the outer terminal returns cleanly to shell state.
func (t *ColorTty) DisableColorSchemeNotifications() {
	t.mu.Lock()
	wasEnabled := t.schemeNotify
	t.schemeNotify = false
	t.mu.Unlock()
	if wasEnabled && t.Tty != nil {
		_, _ = t.Write([]byte(ansi.ResetModeLightDark))
	}
}

func (t *ColorTty) Stop() error {
	t.DisableColorSchemeNotifications()
	if t.Tty == nil {
		return nil
	}
	return t.Tty.Stop()
}

func (t *ColorTty) Close() error {
	t.DisableColorSchemeNotifications()
	if t.Tty == nil {
		return nil
	}
	return t.Tty.Close()
}

// SetOnChange registers a callback invoked whenever OSC 10/11 colors or DEC 2031
// color scheme state changes.
func (t *ColorTty) SetOnChange(fn func()) {
	t.mu.Lock()
	t.onChange = fn
	t.mu.Unlock()
}

func (t *ColorTty) DefaultColors() DefaultColors {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.colors
}

func (t *ColorTty) ColorScheme() ColorScheme {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.scheme
}

func (t *ColorTty) Read(p []byte) (int, error) {
	n, err := t.Tty.Read(p)
	t.observe(p[:n])
	return n, err
}

func (t *ColorTty) observe(p []byte) {
	changed := false
	for _, b := range p {
		switch t.state {
		case 0:
			if b == '\x1b' {
				t.state = 1
			}
		case 1:
			t.state = 0
			switch b {
			case ']':
				t.state, t.osc = 2, t.osc[:0]
			case '[':
				t.state, t.csi, t.csiTrunc = 6, t.csi[:0], false
			case '\x1b':
				t.state = 1
			}
		case 2:
			switch b {
			case '\a':
				if t.acceptColor() {
					changed = true
				}
				t.state = 0
			case '\x1b':
				t.state = 3
			default:
				// Only color replies are short. Never retain clipboard payloads.
				if len(t.osc) < 128 {
					t.osc = append(t.osc, b)
				} else {
					t.state = 4
				}
			}
		case 3:
			switch b {
			case '\\':
				if t.acceptColor() {
					changed = true
				}
				t.state = 0
			case '\a':
				t.state = 0
			case '\x1b':
				t.state = 3
			default:
				t.state = 4
			}
		case 4: // Ignore oversized or malformed OSC strings through their terminator.
			if b == '\a' {
				t.state = 0
			} else if b == '\x1b' {
				t.state = 5
			}
		case 5:
			if b == '\\' || b == '\a' {
				t.state = 0
			} else if b == '\x1b' {
				t.state = 5
			} else {
				t.state = 4
			}
		case 6: // CSI sequence (observe DEC Mode 2031: CSI ? 997 ; 1/2 n)
			if b >= 0x20 && b <= 0x3f {
				if len(t.csi) < 32 {
					t.csi = append(t.csi, b)
				} else {
					t.csiTrunc = true
				}
			} else if b >= 0x40 && b <= 0x7e {
				if b == 'n' && !t.csiTrunc && t.acceptCSIReport() {
					changed = true
				}
				t.state = 0
			} else if b == '\x1b' {
				t.state = 1
			} else {
				t.state = 0
			}
		}
	}
	if changed {
		t.mu.Lock()
		cb := t.onChange
		t.mu.Unlock()
		if cb != nil {
			cb()
		}
	}
}

func (t *ColorTty) acceptCSIReport() bool {
	var next ColorScheme
	switch string(t.csi) {
	case "?997;1":
		next = ColorSchemeDark
	case "?997;2":
		next = ColorSchemeLight
	default:
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.scheme == next {
		return false
	}
	t.scheme = next
	return true
}

func (t *ColorTty) acceptColor() bool {
	kind, value, ok := strings.Cut(string(t.osc), ";")
	if !ok || (kind != "10" && kind != "11") {
		return false
	}
	color, valid := parseTerminalColor(value)
	if !valid {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if kind == "10" {
		if t.colors.Foreground == color {
			return false
		}
		t.colors.Foreground = color
		return true
	}
	if t.colors.Background == color {
		return false
	}
	t.colors.Background = color
	return true
}

func parseTerminalColor(s string) (tcell.Color, bool) {
	var parts []string
	if value, ok := strings.CutPrefix(s, "rgb:"); ok {
		parts = strings.Split(value, "/")
	} else if value, ok := strings.CutPrefix(s, "#"); ok && (len(value) == 3 || len(value) == 6 || len(value) == 12) {
		width := len(value) / 3
		parts = []string{value[:width], value[width : 2*width], value[2*width:]}
	}
	if len(parts) != 3 {
		return tcell.ColorDefault, false
	}
	var rgb [3]int32
	for i, part := range parts {
		if len(part) < 1 || len(part) > 4 {
			return tcell.ColorDefault, false
		}
		n, err := strconv.ParseUint(part, 16, 16)
		if err != nil {
			return tcell.ColorDefault, false
		}
		maximum := uint64(1)<<(4*len(part)) - 1
		rgb[i] = int32((n*255 + maximum/2) / maximum)
	}
	return tcell.NewRGBColor(rgb[0], rgb[1], rgb[2]), true
}

// COLORFGBG is a fallback for terminals that do not answer OSC queries.
func ColorsFromEnv() DefaultColors {
	return ColorsFromEnvValue(os.Getenv("COLORFGBG"))
}

// ColorsFromEnvValue parses a COLORFGBG value (e.g. "15;0" or "0;15") into DefaultColors.
func ColorsFromEnvValue(val string) DefaultColors {
	parts := strings.Split(strings.TrimSpace(val), ";")
	if len(parts) < 2 {
		return DefaultColors{}
	}
	parse := func(s string) tcell.Color {
		n, err := strconv.Atoi(strings.TrimSpace(s))
		if err != nil || n < 0 || n > 255 {
			return tcell.ColorDefault
		}
		return tcell.PaletteColor(n).TrueColor()
	}
	return DefaultColors{Foreground: parse(parts[0]), Background: parse(parts[len(parts)-1])}
}

// ColorIsLight reports whether c is perceptually light using WCAG 2.1 relative
// luminance (threshold 0.179 where contrast with white equals contrast with black).
func ColorIsLight(c tcell.Color) bool {
	if !c.Valid() {
		return false
	}
	r, g, b := c.RGB()
	lin := func(v int32) float64 {
		x := float64(v) / 255.0
		if x <= 0.04045 {
			return x / 12.92
		}
		return math.Pow((x+0.055)/1.055, 2.4)
	}
	lum := 0.2126*lin(r) + 0.7152*lin(g) + 0.0722*lin(b)
	return lum > 0.179
}

// DetectedLightMode resolves terminal dark/light polarity with precedence:
// DEC Mode 2031 report > OSC 11 background luminance > COLORFGBG env fallback.
func DetectedLightMode(scheme ColorScheme, colors DefaultColors, envFallback DefaultColors) (isLight bool, known bool) {
	switch scheme {
	case ColorSchemeLight:
		return true, true
	case ColorSchemeDark:
		return false, true
	}
	if colors.Background.Valid() {
		return ColorIsLight(colors.Background), true
	}
	if envFallback.Background.Valid() {
		return ColorIsLight(envFallback.Background), true
	}
	return false, false
}
