package tui

import (
	"bytes"
	"context"
	"image/color"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/terminal"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/gdamore/tcell/v3"
	tcellvt "github.com/gdamore/tcell/v3/vt"
)

func TestAllBuiltInThemesWCAGCompliance(t *testing.T) {
	for _, preset := range config.ThemePresets() {
		if preset.Tone() == "terminal" {
			continue
		}
		t.Run(preset.Theme.Name, func(t *testing.T) {
			p, st := buildTheme(preset.Theme)
			check := func(label string, fg, bg tcell.Color, minCR float64) {
				t.Helper()
				cr := contrastRatio(fg, bg)
				if cr < minCR {
					fr, fg2, fb := fg.RGB()
					br, bg2, bb := bg.RGB()
					t.Errorf("%s: contrast %.2f < %.1f (fg=#%02x%02x%02x bg=#%02x%02x%02x)",
						label, cr, minCR, fr, fg2, fb, br, bg2, bb)
				}
			}

			if slices.Contains([]string{"dodo", "dodo-mint", "dodo-iris", "dodo-frost"}, preset.Theme.Name) {
				check("Dodo body", p.FG, p.BG, 15)
				check("Dodo focus", p.Accent, p.BG, 8)
				check("Dodo hints", p.Muted, p.Raised, 8.4)
				check("Dodo line numbers", p.Disabled, p.Raised, 6)
				check("Dodo terminal gray", p.ANSI[8], p.BG, 9)
			}
			if slices.Contains(featuredThemes, preset.Theme.Name) {
				for _, bg := range []tcell.Color{p.BG, p.Surface, p.Raised, p.ChromeBG, p.CodeBG, p.TableHeaderBG} {
					check("body", p.FG, bg, 7)
					check("secondary", p.Muted, bg, 5.5)
					check("line numbers", p.Disabled, bg, 4.5)
				}
				check("selected", p.FG, p.Selection, 7)
				for _, c := range p.ANSI[1:] {
					check("ANSI text", c, p.BG, 4.5)
				}
				check("ANSI gray", p.ANSI[8], p.BG, 5.5)
			}

			// Primary text across all surfaces & selection: WCAG AA 4.5:1
			check("FG/BG", p.FG, p.BG, 4.5)
			check("FG/Surface", p.FG, p.Surface, 4.5)
			check("FG/Raised", p.FG, p.Raised, 4.5)
			check("FG/ChromeBG", p.FG, p.ChromeBG, 4.5)
			check("FG/CodeBG", p.FG, p.CodeBG, 4.5)
			check("FG/TableHeaderBG", p.FG, p.TableHeaderBG, 4.5)
			check("FG/Selection", p.FG, p.Selection, 4.5)

			// Muted text: WCAG AA 4.5:1 across all UI surfaces
			check("Muted/BG", p.Muted, p.BG, 4.5)
			check("Muted/Surface", p.Muted, p.Surface, 4.5)
			check("Muted/Raised", p.Muted, p.Raised, 4.5)
			check("Muted/ChromeBG", p.Muted, p.ChromeBG, 4.5)

			// Disabled / Files line numbers: >= 3.0:1
			check("Disabled/BG", p.Disabled, p.BG, 3.0)
			check("Disabled/Surface", p.Disabled, p.Surface, 3.0)
			check("Disabled/CodeBG", p.Disabled, p.CodeBG, 3.0)

			// Semantic colors & focus border
			check("Accent/BG", p.Accent, p.BG, 4.5)
			check("Success/BG", p.Success, p.BG, 4.5)
			check("Warning/BG", p.Warning, p.BG, 4.5)
			check("Danger/BG", p.Danger, p.BG, 4.5)
			check("Info/BG", p.Info, p.BG, 4.5)
			check("BorderFocus/BG", p.BorderFocus, p.BG, 3.0)

			// Filled pill text: OnAccent & OnWarning
			check("OnAccent/Accent", p.OnAccent, p.Accent, 4.5)
			check("OnWarning/Warning", p.OnWarning, p.Warning, 4.5)
			if st.AccentPill.GetForeground() != p.OnAccent || st.WarningPill.GetForeground() != p.OnWarning {
				t.Errorf("pill foreground styles not wired to OnAccent/OnWarning")
			}

			// Diff & inline code
			check("DiffAddFG/DiffAddBG", p.DiffAddFG, p.DiffAddBG, 4.5)
			check("DiffDelFG/DiffDelBG", p.DiffDelFG, p.DiffDelBG, 4.5)
			check("InlineCodeFG/InlineCodeBG", p.InlineCodeFG, p.InlineCodeBG, 4.5)

			// On light themes, ANSI yellow (3/11) and white (7/15) must never vanish on BG.
			if p.IsLight {
				check("ANSI[3]/BG (yellow)", p.ANSI[3], p.BG, 4.5)
				check("ANSI[11]/BG (bright yellow)", p.ANSI[11], p.BG, 4.5)
				check("ANSI[7]/BG (white)", p.ANSI[7], p.BG, 4.5)
				check("ANSI[15]/BG (bright white)", p.ANSI[15], p.BG, 4.5)
			}
		})
	}
}

func TestPerThemeSemanticDistinctiveness(t *testing.T) {
	names := []string{"dracula", "nord", "catppuccin-mocha", "tokyo-night", "gruvbox-dark"}
	seenSuccess := map[tcell.Color]string{}
	seenDanger := map[tcell.Color]string{}
	for _, name := range names {
		pr, ok := config.FindTheme(name)
		if !ok {
			t.Fatalf("missing preset %q", name)
		}
		p, _ := buildTheme(pr.Theme)
		if prev, dup := seenSuccess[p.Success]; dup {
			t.Fatalf("expected distinct Success color per theme, but %q matched %q (%v)", name, prev, p.Success)
		}
		seenSuccess[p.Success] = name
		if prev, dup := seenDanger[p.Danger]; dup {
			t.Fatalf("expected distinct Danger color per theme, but %q matched %q (%v)", name, prev, p.Danger)
		}
		seenDanger[p.Danger] = name
	}
}

func TestAdaptiveOnAccentAndOnWarningForExtremeColors(t *testing.T) {
	for _, hex := range []string{
		"#000000", "#1a2b6d", "#757575", "#767676", "#808080",
		"#e87a48", "#fabd2f", "#50fa7b", "#ff5555", "#ffffff",
	} {
		bg := parseHexColor(hex, tcell.ColorDefault)
		ink := bestOnColor(bg)
		if cr := contrastRatio(ink, bg); cr < 4.5 {
			t.Fatalf("bestOnColor(%s) = %v has contrast %.2f < 4.5", hex, ink, cr)
		}
	}
}

func TestTerminalDefaultReverseSelectionAndNoColorFallback(t *testing.T) {
	td, _ := config.FindTheme("terminal-default")
	p, st := buildTheme(td.Theme)
	if !st.Selection.HasReverse() {
		t.Fatal("expected terminal-default Selection style to use Reverse(true)")
	}
	if p.Selection == tcell.ColorNavy {
		t.Fatal("terminal-default must not hardcode ColorNavy for Selection")
	}
	if !p.UseTerminalPalette {
		t.Fatal("expected UseTerminalPalette=true for terminal-default")
	}
	if p.ANSI[15] != tcell.PaletteColor(15) {
		t.Fatalf("expected ANSI[15] to be PaletteColor(15), got %v", p.ANSI[15])
	}

	// NO_COLOR=1 fallback
	dodo, _ := config.FindTheme("dodo")
	np, nst := buildThemeWithOptions(dodo.Theme, themeBuildOptions{NoColor: true})
	if !np.NoColor {
		t.Fatal("expected Palette.NoColor=true")
	}
	if !nst.Selection.HasReverse() || !nst.AccentPill.HasReverse() || !nst.WarningPill.HasReverse() {
		t.Fatal("expected NO_COLOR=1 to enable Reverse(true) on Selection, AccentPill, and WarningPill")
	}
	if !nst.Muted.HasDim() || !nst.BorderFocus.HasBold() {
		t.Fatal("expected NO_COLOR=1 attribute fallbacks on Muted (Dim) and BorderFocus (Bold)")
	}
	if np.BG != tcell.ColorDefault || np.FG != tcell.ColorDefault {
		t.Fatalf("expected ColorDefault under NO_COLOR=1, got bg=%v fg=%v", np.BG, np.FG)
	}
}

func TestTransparentBackgroundAndFineGrainedOverrides(t *testing.T) {
	tn, _ := config.FindTheme("tokyo-night")
	custom := tn.Theme.Clone()
	custom.Background = "transparent"
	custom.Overrides = map[string]string{
		"accent": "#1a2b6d",
		"muted":  "#9aa5ce",
		"ansi11": "#f5c211",
	}

	p, _ := buildTheme(custom)
	if !p.TransparentBG {
		t.Fatal("expected TransparentBG=true")
	}
	if p.BG != tcell.ColorDefault || p.Surface != tcell.ColorDefault || p.Raised != tcell.ColorDefault || p.ChromeBG != tcell.ColorDefault {
		t.Fatalf("expected transparent canvas/surfaces to use ColorDefault, got bg=%v surface=%v raised=%v chrome=%v", p.BG, p.Surface, p.Raised, p.ChromeBG)
	}
	if !p.FG.IsRGB() || !p.ReferenceBG.IsRGB() {
		t.Fatalf("expected RGB FG and opaque ReferenceBG in transparent mode, got fg=%v refBG=%v", p.FG, p.ReferenceBG)
	}
	if p.Accent != tcell.NewRGBColor(0x1a, 0x2b, 0x6d) {
		t.Fatalf("expected overridden accent #1a2b6d, got %v", p.Accent)
	}
	if cr := contrastRatio(p.OnAccent, p.Accent); cr < 4.5 {
		t.Fatalf("expected OnAccent to auto-adapt to dark overridden accent, got contrast %.2f", cr)
	}
	if p.Muted != tcell.NewRGBColor(0x9a, 0xa5, 0xce) {
		t.Fatalf("expected explicit muted override #9aa5ce, got %v", p.Muted)
	}
	if p.ANSI[11] != tcell.NewRGBColor(0xf5, 0xc2, 0x11) {
		t.Fatalf("expected explicit ansi11 override #f5c211, got %v", p.ANSI[11])
	}
}

type fakePipeTty struct {
	tcell.Tty
	r   *io.PipeReader
	w   *io.PipeWriter
	out bytes.Buffer
}

func newFakePipeTty() *fakePipeTty {
	r, w := io.Pipe()
	return &fakePipeTty{r: r, w: w}
}

func (f *fakePipeTty) Read(p []byte) (int, error)  { return f.r.Read(p) }
func (f *fakePipeTty) Write(p []byte) (int, error) { return f.out.Write(p) }
func (f *fakePipeTty) Stop() error                 { return nil }
func (f *fakePipeTty) Close() error                { _ = f.w.Close(); return f.r.Close() }

func TestAutoThemeWithDEC2031AndOSC11LiveSwitch(t *testing.T) {
	t.Setenv("COLORFGBG", "")
	t.Setenv("NO_COLOR", "")
	ftty := newFakePipeTty()
	defer ftty.Close()
	ctty := terminal.NewColorTty(ftty)

	mt := tcellvt.NewMockTerm(tcellvt.MockOptSize{X: tcellvt.Col(120), Y: tcellvt.Row(36)})
	scr, err := tcell.NewTerminfoScreenFromTty(mt)
	if err != nil {
		t.Fatal(err)
	}
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	defer scr.Fini()

	cfg := config.Default()
	cfg.FilePath = filepath.Join(t.TempDir(), "config.json")
	cfg.Theme = config.Theme{
		Name:  "auto",
		Mode:  "auto",
		Dark:  "tokyo-night",
		Light: "tokyo-night-day",
	}
	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        t.TempDir(),
		Config:      cfg,
		SkipTermPTY: true,
	})
	defer mgr.Close()

	// Attach a mock terminal session to verify live ANSI 16 + BG sync.
	tp := mgr.FocusKind(core.PaneTerminal)
	tab := tp.ActiveTerminal()
	be := &dummyTermBackend{closed: make(chan struct{})}
	sess, err := terminal.StartBackendWithOptions(be, terminal.StartOptions{Width: 80, Height: 24})
	if err != nil {
		t.Fatal(err)
	}
	tab.VTMu.Lock()
	tab.Session = sess
	tab.Exited = false
	tab.VTMu.Unlock()

	app := New(AppOptions{
		Manager:  mgr,
		Config:   cfg,
		Screen:   scr,
		ColorTTY: ctty,
		Version:  "test",
	})

	// Default when unknown -> dark ("tokyo-night")
	if app.palette.ResolvedName != "tokyo-night" || app.palette.IsLight {
		t.Fatalf("expected initial auto dark tokyo-night, got resolved=%q isLight=%v", app.palette.ResolvedName, app.palette.IsLight)
	}

	// Simulate DEC Mode 2031 Light push (\x1b[?997;2n)
	go func() { _, _ = ftty.w.Write([]byte("\x1b[?997;2n")) }()
	buf := make([]byte, 32)
	if _, err := ctty.Read(buf); err != nil {
		t.Fatal(err)
	}
	// Non-blocking wakeup signals notifyCh; next Draw() refreshes palette & PTYs.
	select {
	case <-app.notifyCh:
	default:
		t.Fatal("expected ColorTty OnChange to signal app.notifyCh without blocking")
	}
	app.Draw()

	if app.palette.ResolvedName != "tokyo-night-day" || !app.palette.IsLight {
		t.Fatalf("expected DEC 2031 light push to switch to tokyo-night-day, got resolved=%q isLight=%v", app.palette.ResolvedName, app.palette.IsLight)
	}
	tab.VTMu.Lock()
	vr, vg, vb, _ := sess.VT.BackgroundColor().RGBA()
	tab.VTMu.Unlock()
	if vr>>8 != 0xe1 || vg>>8 != 0xe2 || vb>>8 != 0xe7 {
		t.Fatalf("expected embedded VT BG synced to tokyo-night-day #e1e2e7, got %#x %#x %#x", vr>>8, vg>>8, vb>>8)
	}

	// Simulate DEC Mode 2031 Dark push (\x1b[?997;1n)
	go func() { _, _ = ftty.w.Write([]byte("\x1b[?997;1n")) }()
	if _, err := ctty.Read(buf); err != nil {
		t.Fatal(err)
	}
	select {
	case <-app.notifyCh:
	default:
		t.Fatal("expected ColorTty OnChange wakeup on dark switch")
	}
	app.Draw()
	if app.palette.ResolvedName != "tokyo-night" || app.palette.IsLight {
		t.Fatalf("expected DEC 2031 dark push to switch back to tokyo-night, got resolved=%q isLight=%v", app.palette.ResolvedName, app.palette.IsLight)
	}
}

func TestAutoThemeOSC11FallbackAndNoColorEnv(t *testing.T) {
	t.Setenv("COLORFGBG", "")
	t.Setenv("NO_COLOR", "")
	// 1. OSC 11 light background reply switches default "auto" to "github-light" when DEC 2031 is unavailable.
	ftty := newFakePipeTty()
	defer ftty.Close()
	ctty := terminal.NewColorTty(ftty)

	mt := tcellvt.NewMockTerm(tcellvt.MockOptSize{X: tcellvt.Col(100), Y: tcellvt.Row(30)})
	scr, err := tcell.NewTerminfoScreenFromTty(mt)
	if err != nil {
		t.Fatal(err)
	}
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	defer scr.Fini()

	cfg := config.Default()
	cfg.FilePath = filepath.Join(t.TempDir(), "config.json")
	cfg.Theme, _ = func() (config.Theme, bool) {
		pr, ok := config.FindTheme("auto")
		return pr.Theme, ok
	}()
	mgr := core.NewWorkspaceManager(core.ManagerOptions{Root: t.TempDir(), Config: cfg, SkipTermPTY: true})
	defer mgr.Close()

	app := New(AppOptions{Manager: mgr, Config: cfg, Screen: scr, ColorTTY: ctty, Version: "test"})
	if app.palette.ResolvedName != "dodo" {
		t.Fatalf("expected initial auto dark fallback to dodo, got %q", app.palette.ResolvedName)
	}

	go func() { _, _ = ftty.w.Write([]byte("\x1b]11;rgb:f7f7/f3f3/ecec\x07")) }()
	buf := make([]byte, 64)
	if _, err := ctty.Read(buf); err != nil {
		t.Fatal(err)
	}
	select {
	case <-app.notifyCh:
	default:
		t.Fatal("expected OSC 11 reply to signal app.notifyCh")
	}
	app.Draw()
	if app.palette.ResolvedName != "github-light" || !app.palette.IsLight {
		t.Fatalf("expected OSC 11 light reply to switch auto theme to github-light, got resolved=%q isLight=%v", app.palette.ResolvedName, app.palette.IsLight)
	}

	// 2. NO_COLOR=1 environment enables Reverse(true) visual fallbacks end-to-end on App.
	t.Setenv("NO_COLOR", "1")
	appNoColor, _, _, _ := newTestApp(t, 100, 30)
	if !appNoColor.palette.NoColor || !appNoColor.styles.Selection.HasReverse() || !appNoColor.styles.AccentPill.HasReverse() {
		t.Fatalf("expected NO_COLOR=1 to activate Reverse(true) styles on App: palette.NoColor=%v selRev=%v pillRev=%v",
			appNoColor.palette.NoColor, appNoColor.styles.Selection.HasReverse(), appNoColor.styles.AccentPill.HasReverse())
	}
}

func TestEmbeddedPTYANSI16PaletteResolution(t *testing.T) {
	t.Setenv("COLORFGBG", "")
	t.Setenv("NO_COLOR", "")
	app, _, _, _ := newTestApp(t, 120, 36)
	app.cfg.FilePath = filepath.Join(t.TempDir(), "config.json")
	tp := app.mgr.FocusKind(core.PaneTerminal)
	tab := tp.ActiveTerminal()
	be := &dummyTermBackend{closed: make(chan struct{})}
	sess, err := terminal.StartBackendWithOptions(be, terminal.StartOptions{Width: 80, Height: 24})
	if err != nil {
		t.Fatal(err)
	}
	tab.VTMu.Lock()
	tab.Session = sess
	tab.Exited = false
	tab.VTMu.Unlock()

	// Check ANSI text and a mixed-width status line in the embedded terminal.
	sess.Feed([]byte("\x1b[97mW\x1b[33mY\x1b[38;5;15mI\x1b[90m完成 OK\x1b[0m"))

	for _, themeName := range append(slices.Clone(featuredThemes), "dodo-paper") {
		app.SetTheme(themeName, false)
		gray := sess.VT.CellAt(3, 0)
		if gray == nil || gray.Content != "完" || gray.Width != 2 {
			t.Fatalf("%s: missing CJK status text", themeName)
		}
		st := app.uvCellStyleForSession(gray.Style, sess)
		if st.GetForeground() != app.palette.ANSI[8] || st.HasDim() {
			t.Fatalf("%s: ANSI gray changed in terminal", themeName)
		}
		cellW := sess.VT.CellAt(0, 0)
		cellY := sess.VT.CellAt(1, 0)
		cellI := sess.VT.CellAt(2, 0)
		stW := app.uvCellStyleForSession(cellW.Style, sess)
		stY := app.uvCellStyleForSession(cellY.Style, sess)
		stI := app.uvCellStyleForSession(cellI.Style, sess)

		if stW.GetForeground() != app.palette.ANSI[15] {
			t.Fatalf("%s: expected ANSI 97 -> palette.ANSI[15] (%v), got %v", themeName, app.palette.ANSI[15], stW.GetForeground())
		}
		if stY.GetForeground() != app.palette.ANSI[3] {
			t.Fatalf("%s: expected ANSI 33 -> palette.ANSI[3] (%v), got %v", themeName, app.palette.ANSI[3], stY.GetForeground())
		}
		if stI.GetForeground() != app.palette.ANSI[15] {
			t.Fatalf("%s: expected 38;5;15 -> palette.ANSI[15] (%v), got %v", themeName, app.palette.ANSI[15], stI.GetForeground())
		}
		if cr := contrastRatio(stW.GetForeground(), app.palette.BG); cr < 4.5 {
			t.Fatalf("%s: ANSI bright white contrast %.2f < 4.5", themeName, cr)
		}
		if cr := contrastRatio(stY.GetForeground(), app.palette.BG); cr < 4.5 {
			t.Fatalf("%s: ANSI yellow contrast %.2f < 4.5", themeName, cr)
		}
	}

	// 2. Under terminal-default, ANSI 0..15 must pass through as tcell.PaletteColor(i).
	app.SetTheme("terminal-default", false)
	stW := app.uvCellStyleForSession(uv.Style{Fg: ansi.BrightWhite}, sess)
	stY := app.uvCellStyleForSession(uv.Style{Fg: ansi.Yellow}, sess)
	stIdx := app.uvCellStyleForSession(uv.Style{Fg: ansi.IndexedColor(15)}, sess)
	if stW.GetForeground() != tcell.PaletteColor(15) {
		t.Fatalf("terminal-default: expected PaletteColor(15) for BrightWhite, got %v", stW.GetForeground())
	}
	if stY.GetForeground() != tcell.PaletteColor(3) {
		t.Fatalf("terminal-default: expected PaletteColor(3) for Yellow, got %v", stY.GetForeground())
	}
	if stIdx.GetForeground() != tcell.PaletteColor(15) {
		t.Fatalf("terminal-default: expected PaletteColor(15) for IndexedColor(15), got %v", stIdx.GetForeground())
	}
}

func TestThemeModalOnHighlightLivePreviewEscRestoreAndActiveMarker(t *testing.T) {
	t.Setenv("COLORFGBG", "")
	t.Setenv("NO_COLOR", "")
	app, _, _, _ := newTestApp(t, 120, 36)
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	app.cfg.FilePath = cfgPath
	app.SetTheme("catppuccin-mocha", true)
	origBG := app.palette.BG

	// 1. Command Palette shows current theme badge on "Switch Theme".
	app.openCommandPalette()
	foundSwitch := false
	for _, it := range app.modal.Items {
		if it.Label == "Switch Theme" {
			foundSwitch = true
			if it.Badge != "catppuccin-mocha" {
				t.Fatalf("expected Switch Theme badge 'catppuccin-mocha', got %q", it.Badge)
			}
		}
	}
	if !foundSwitch {
		t.Fatal("missing Switch Theme item in Command Palette")
	}
	app.dismissAllModals()

	// 2. /theme picker pre-selects and marks active theme, previews live on Down, restores on Esc.
	app.openThemePickerModal()
	if app.modal == nil {
		t.Fatal("expected theme modal open")
	}
	selItem := app.modal.Visible[app.modal.Selected]
	if !selItem.Active || !strings.HasPrefix(selItem.Label, "* ") || selItem.Badge != "active" || selItem.Value != "catppuccin-mocha" {
		t.Fatalf("expected active theme pre-selected & marked, got %+v", selItem)
	}

	// Move down -> live preview switches palette immediately without touching cfg.Theme or config.json.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyDown, "", tcell.ModNone))
	if app.palette.BG == origBG {
		t.Fatal("expected Down key in /theme modal to live-preview next theme")
	}
	if app.cfg.Theme.Name != "catppuccin-mocha" {
		t.Fatalf("live preview must not mutate saved cfg.Theme, got %q", app.cfg.Theme.Name)
	}

	// Press Esc -> restores catppuccin-mocha immediately.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone))
	if app.modal != nil {
		t.Fatal("expected Esc to close /theme modal")
	}
	if app.palette.BG != origBG {
		t.Fatalf("expected Esc to restore original theme BG=%v, got %v", origBG, app.palette.BG)
	}

	// 3. Reopen, filter for "tokyo-night" (previews Tokyo Night live), press Enter -> persists Tokyo Night to config.json.
	app.openThemePickerModal()
	for _, ch := range "tokyo-night" {
		app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, string(ch), tcell.ModNone))
	}
	tokyoPreset, _ := config.FindTheme("tokyo-night")
	tokyoBG := parseHexColor(tokyoPreset.Theme.Background, tcell.ColorDefault)
	if app.palette.BG != tokyoBG {
		t.Fatalf("expected typing 'tokyo-night' to live-preview Tokyo Night BG=%v, got %v", tokyoBG, app.palette.BG)
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if app.cfg.Theme.Name != "tokyo-night" || app.palette.BG != tokyoBG {
		t.Fatalf("expected Enter to commit tokyo-night theme, got name=%q bg=%v", app.cfg.Theme.Name, app.palette.BG)
	}
	reloaded, err := config.Load(cfgPath)
	if err != nil || reloaded.Theme.Name != "tokyo-night" {
		t.Fatalf("expected tokyo-night persisted to config.json, got %+v err=%v", reloaded.Theme, err)
	}
}

func TestSettingsThemePageOnHighlightLivePreviewEscRestoreAndConfirm(t *testing.T) {
	t.Setenv("COLORFGBG", "")
	t.Setenv("NO_COLOR", "")
	app, _, _, _ := newTestApp(t, 120, 36)
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	app.cfg.FilePath = cfgPath
	app.SetTheme("dodo", true)
	origBG := app.palette.BG

	app.openConfigPane()
	ws := app.mgr.ActiveWorkspace()
	p := ws.ActivePane()
	v := app.configView(p.ID)
	app.enterThemeConfigPage(v, configPageTheme, app.activeThemeName())
	app.Draw()

	if v.current().kind != configPageTheme || v.current().selected != 0 {
		t.Fatalf("expected configPageTheme pre-selected at index 0 (dodo), got kind=%v sel=%d", v.current().kind, v.current().selected)
	}

	// Move down -> live previews Dodo Mint without modifying config.json.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "j", tcell.ModNone))
	mintPreset, _ := config.FindTheme("dodo-mint")
	mintBG := parseHexColor(mintPreset.Theme.Background, tcell.ColorDefault)
	if app.palette.BG != mintBG {
		t.Fatalf("expected j in Settings Theme to live-preview Dodo Mint (%v), got %v", mintBG, app.palette.BG)
	}
	if app.cfg.Theme.Name != "dodo" {
		t.Fatalf("preview must not mutate cfg.Theme, got %q", app.cfg.Theme.Name)
	}

	// Esc pops back to Settings root AND restores dodo.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone))
	if v.current().kind != configPageRoot {
		t.Fatalf("expected Esc to return to configPageRoot, got %v", v.current().kind)
	}
	if app.palette.BG != origBG {
		t.Fatalf("expected Esc to restore original dodo BG=%v, got %v", origBG, app.palette.BG)
	}

	// Re-enter Theme page, move to Dodo Mint, Enter to confirm, move to Dodo Dark, Esc -> restores Dodo Mint!
	app.enterThemeConfigPage(v, configPageTheme, app.activeThemeName())
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "j", tcell.ModNone))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if app.cfg.Theme.Name != "dodo-mint" {
		t.Fatalf("expected Enter to save dodo-mint, got %q", app.cfg.Theme.Name)
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "k", tcell.ModNone))
	darkPreset, _ := config.FindTheme("dodo")
	if app.palette.BG != parseHexColor(darkPreset.Theme.Background, tcell.ColorDefault) {
		t.Fatal("expected k to live-preview Dodo Dark")
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone))
	if app.palette.BG != mintBG {
		t.Fatalf("expected Esc after confirming dodo-mint to restore dodo-mint (%v), got %v", mintBG, app.palette.BG)
	}
	data, _ := os.ReadFile(cfgPath)
	if !strings.Contains(string(data), `"dodo-mint"`) {
		t.Fatalf("expected dodo-mint persisted in config.json:\n%s", string(data))
	}
}

type recordingTermBackend struct {
	dummyTermBackend
	mu      sync.Mutex
	written bytes.Buffer
	notify  chan struct{}
}

func newRecordingTermBackend() *recordingTermBackend {
	return &recordingTermBackend{
		dummyTermBackend: dummyTermBackend{closed: make(chan struct{})},
		notify:           make(chan struct{}, 8),
	}
}

func (b *recordingTermBackend) Write(p []byte) (int, error) {
	b.mu.Lock()
	b.written.Write(p)
	b.mu.Unlock()
	select {
	case b.notify <- struct{}{}:
	default:
	}
	return len(p), nil
}

func (b *recordingTermBackend) takeWritten() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := b.written.String()
	b.written.Reset()
	return s
}

func TestPreviewDoesNotPolluteLivePTYAndRespectsOSC4(t *testing.T) {
	t.Setenv("COLORFGBG", "")
	t.Setenv("NO_COLOR", "")
	app, _, _, _ := newTestApp(t, 120, 36)
	app.cfg.FilePath = filepath.Join(t.TempDir(), "config.json")
	app.SetTheme("dodo", false)

	tp := app.mgr.FocusKind(core.PaneTerminal)
	tab := tp.ActiveTerminal()
	be := newRecordingTermBackend()
	sess, err := terminal.StartBackendWithOptions(be, terminal.StartOptions{Width: 80, Height: 24})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	tab.VTMu.Lock()
	tab.Session = sess
	tab.Exited = false
	tab.VTMu.Unlock()

	app.syncTerminalThemeColors()

	// Subscribe child PTY to DEC Mode 2031 and apply explicit child OSC 4 override on slot 3.
	sess.Feed([]byte("\x1b[?2031h\x1b]4;3;rgb:1212/3434/5656\x07\x1b[33mY\x1b[97mW\x1b[0m"))
	time.Sleep(40 * time.Millisecond)
	_ = be.takeWritten()

	paper, _ := config.FindTheme("dodo-paper")
	origVTBG := sess.VT.BackgroundColor()

	// Hover-preview light theme -> must NOT mutate VT BG, must NOT emit DEC 2031, must NOT clobber OSC 4 slot 3.
	app.previewThemePreset(paper)
	time.Sleep(50 * time.Millisecond)
	if got := be.takeWritten(); strings.Contains(got, "\x1b[?997;") {
		t.Fatalf("preview must not emit DEC 2031 to live PTY, got %q", got)
	}
	if sess.VT.BackgroundColor() != origVTBG {
		t.Fatalf("preview must not mutate live PTY VT background: before=%v after=%v", origVTBG, sess.VT.BackgroundColor())
	}
	if !sess.HasOSC4Override(3) {
		t.Fatal("expected OSC 4 override on slot 3 to remain intact during preview")
	}
	// Side-by-side preview still renders non-OSC4 ANSI 15 using preview palette, while preserving OSC 4 slot 3!
	stY := app.uvCellStyleForSession(sess.VT.CellAt(0, 0).Style, sess)
	stW := app.uvCellStyleForSession(sess.VT.CellAt(1, 0).Style, sess)
	if stY.GetForeground() != tcell.NewRGBColor(0x12, 0x34, 0x56) {
		t.Fatalf("expected child OSC 4 slot 3 (#123456) preserved during preview, got %v", stY.GetForeground())
	}
	if stW.GetForeground() != app.palette.ANSI[15] {
		t.Fatalf("expected non-overridden ANSI 15 to preview live (%v), got %v", app.palette.ANSI[15], stW.GetForeground())
	}

	// Commit light theme via SetTheme -> single DEC 2031 push (no double flicker), OSC 4 slot 3 still preserved.
	app.SetTheme("dodo-paper", false)
	select {
	case <-be.notify:
	case <-time.After(1 * time.Second):
		t.Fatal("timed out waiting for DEC 2031 push on SetTheme")
	}
	time.Sleep(50 * time.Millisecond)
	pushed := be.takeWritten()
	if count := strings.Count(pushed, "\x1b[?997;2n"); count != 1 {
		t.Fatalf("expected exactly 1 DEC 2031 light push on SetTheme, got %d in %q", count, pushed)
	}
	if !sess.HasOSC4Override(3) {
		t.Fatal("expected SetThemeColors to preserve child OSC 4 override on slot 3")
	}
	r, g, b, _ := sess.VT.IndexedColor(3).RGBA()
	if r>>8 != 0x12 || g>>8 != 0x34 || b>>8 != 0x56 {
		t.Fatalf("expected VT.IndexedColor(3) to stay #123456 after SetTheme, got %#x %#x %#x", r>>8, g>>8, b>>8)
	}

	// Child sends OSC 104;3 -> clears override and restores dodo-paper ANSI[3].
	sess.Feed([]byte("\x1b]104;3\x07"))
	if sess.HasOSC4Override(3) {
		t.Fatal("expected OSC 104;3 to clear OSC 4 override")
	}
	stYAfter := app.uvCellStyleForSession(sess.VT.CellAt(0, 0).Style, sess)
	if stYAfter.GetForeground() != app.palette.ANSI[3] {
		t.Fatalf("expected slot 3 after OSC 104 to match dodo-paper ANSI[3] (%v), got %v", app.palette.ANSI[3], stYAfter.GetForeground())
	}
}

func TestColorTtyOnChangeNonBlockingAndRunClosesQuitCh(t *testing.T) {
	t.Setenv("COLORFGBG", "")
	t.Setenv("NO_COLOR", "")
	ftty := newFakePipeTty()
	defer ftty.Close()
	ctty := terminal.NewColorTty(ftty)

	mt := tcellvt.NewMockTerm(tcellvt.MockOptSize{X: tcellvt.Col(100), Y: tcellvt.Row(30)})
	scr, err := tcell.NewTerminfoScreenFromTty(mt)
	if err != nil {
		t.Fatal(err)
	}
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	defer scr.Fini()

	cfg := config.Default()
	cfg.FilePath = filepath.Join(t.TempDir(), "config.json")
	mgr := core.NewWorkspaceManager(core.ManagerOptions{Root: t.TempDir(), Config: cfg, SkipTermPTY: true})
	defer mgr.Close()

	app := New(AppOptions{Manager: mgr, Config: cfg, Screen: scr, ColorTTY: ctty, Version: "test"})

	// Fill postCh completely to prove ColorTty.Read's OnChange cannot deadlock even if postCh is saturated.
	for i := 0; i < cap(app.postCh); i++ {
		app.postCh <- func() {}
	}
	go func() { _, _ = ftty.w.Write([]byte("\x1b[?997;2n")) }()
	done := make(chan error, 1)
	go func() {
		buf := make([]byte, 32)
		_, err := ctty.Read(buf)
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("ctty.Read failed: %v", err)
		}
	case <-time.After(1 * time.Second):
		t.Fatal("ColorTty.Read blocked when app.postCh was full")
	}

	// Verify Run closes quitCh on context cancellation.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := app.Run(ctx); err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	select {
	case <-app.quitCh:
	default:
		t.Fatal("expected App.Run to close quitCh on return via defer RequestQuit()")
	}
}

func TestThemePreviewReconcilesOnHideCloseModalReplaceAndReload(t *testing.T) {
	t.Setenv("COLORFGBG", "")
	t.Setenv("NO_COLOR", "")
	app, _, _, _ := newTestApp(t, 120, 36)
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	app.cfg.FilePath = cfgPath
	app.SetTheme("dodo", true)
	dodoBG := app.palette.BG

	// 1. Preview in Settings -> hideActivePane() restores immediately.
	app.openConfigPane()
	ws := app.mgr.ActiveWorkspace()
	p := ws.ActivePane()
	v := app.configView(p.ID)
	app.enterThemeConfigPage(v, configPageTheme, app.activeThemeName())
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "j", tcell.ModNone))
	if !app.themePreviewing || app.palette.BG == dodoBG {
		t.Fatal("expected Settings theme preview active")
	}
	app.hideActivePane()
	if app.themePreviewing || app.palette.BG != dodoBG {
		t.Fatalf("expected hideActivePane to cancel theme preview, previewing=%v bg=%v want=%v", app.themePreviewing, app.palette.BG, dodoBG)
	}

	// 2. Preview in /theme modal -> another openModal() triggers previous OnCancel and restores theme.
	app.openThemePickerModal()
	app.HandleEvent(tcell.NewEventKey(tcell.KeyDown, "", tcell.ModNone))
	if !app.themePreviewing || app.palette.BG == dodoBG {
		t.Fatal("expected /theme modal preview active")
	}
	app.openCommandPalette()
	if app.themePreviewing || app.palette.BG != dodoBG {
		t.Fatalf("expected replacing /theme modal with command palette to restore theme, previewing=%v bg=%v", app.themePreviewing, app.palette.BG)
	}
	app.dismissAllModals()

	// 3. Preview in /theme modal -> concurrent reloadConfig after disk change to "nord" -> Esc must NOT roll back to stale "dodo".
	app.openThemePickerModal()
	app.HandleEvent(tcell.NewEventKey(tcell.KeyDown, "", tcell.ModNone))
	if err := config.SaveTheme(cfgPath, "nord"); err != nil {
		t.Fatal(err)
	}
	app.reloadConfig(false)
	nordPreset, _ := config.FindTheme("nord")
	nordBG := parseHexColor(nordPreset.Theme.Background, tcell.ColorDefault)
	if app.palette.BG != nordBG || app.themePreviewing {
		t.Fatalf("expected reloadConfig to apply nord (%v) and clear previewing, got bg=%v previewing=%v", nordBG, app.palette.BG, app.themePreviewing)
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone))
	if app.palette.BG != nordBG {
		t.Fatalf("expected Esc after concurrent reloadConfig to stay on nord (%v), got %v", nordBG, app.palette.BG)
	}

	// 4. Preview in Settings on a second tab -> closing tab reconciles preview back to nord.
	p2 := app.mgr.NewWorkspaceTabWithKind(core.PaneConfig)
	app.initConfigPane(p2)
	app.SyncFocusWithActivePane()
	v2 := app.configView(p2.ID)
	app.enterThemeConfigPage(v2, configPageTheme, app.activeThemeName())
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "j", tcell.ModNone))
	if !app.themePreviewing {
		t.Fatal("expected second-tab Settings preview active")
	}
	app.closeActiveTab()
	if app.themePreviewing || app.palette.BG != nordBG {
		t.Fatalf("expected closeActiveTab to cancel preview and restore nord (%v), previewing=%v bg=%v", nordBG, app.themePreviewing, app.palette.BG)
	}
}

func TestMultiClientCoherentThemeAndZeroClientDetachPreservation(t *testing.T) {
	t.Setenv("COLORFGBG", "")
	t.Setenv("NO_COLOR", "")
	cfg := config.Default()
	cfg.FilePath = filepath.Join(t.TempDir(), "config.json")
	cfg.Theme = config.Theme{
		Name:  "auto",
		Mode:  "auto",
		Dark:  "tokyo-night",
		Light: "tokyo-night-day",
	}
	mgr := core.NewWorkspaceManager(core.ManagerOptions{Root: t.TempDir(), Config: cfg, SkipTermPTY: true})
	defer mgr.Close()

	app := New(AppOptions{Manager: mgr, Config: cfg, Version: "test"})
	app.mirror = newMirrorScreen()

	// Client 1: dark terminal; Client 2: light terminal.
	ftty1 := newFakePipeTty()
	defer ftty1.Close()
	ctty1 := terminal.NewColorTty(ftty1)
	go func() { _, _ = ftty1.w.Write([]byte("\x1b[?997;1n\x1b]11;rgb:1212/1111/1010\x07")) }()
	buf := make([]byte, 64)
	_, _ = ctty1.Read(buf)

	ftty2 := newFakePipeTty()
	defer ftty2.Close()
	ctty2 := terminal.NewColorTty(ftty2)
	go func() { _, _ = ftty2.w.Write([]byte("\x1b[?997;2n\x1b]11;rgb:f7f7/f3f3/ecec\x07")) }()
	_, _ = ctty2.Read(buf)

	mt1 := tcellvt.NewMockTerm(tcellvt.MockOptSize{X: 100, Y: 30})
	scr1, _ := tcell.NewTerminfoScreenFromTty(mt1)
	_ = scr1.Init()
	defer scr1.Fini()

	mt2 := tcellvt.NewMockTerm(tcellvt.MockOptSize{X: 100, Y: 30})
	scr2, _ := tcell.NewTerminfoScreenFromTty(mt2)
	_ = scr2.Init()
	defer scr2.Fini()

	app.mirror.add(&attachedClient{id: 1, screen: scr1, colorTTY: ctty1, width: 100, height: 30})
	app.mirror.add(&attachedClient{id: 2, screen: scr2, colorTTY: ctty2, width: 100, height: 30})

	// Active client 2 -> coherent light theme + light OSC 11 BG (never mixed with client 1).
	app.lastActiveClientID = 2
	app.refreshTerminalTheme()
	if app.palette.ResolvedName != "tokyo-night-day" || !app.palette.IsLight {
		t.Fatalf("expected coherent light theme from client 2, got resolved=%q isLight=%v", app.palette.ResolvedName, app.palette.IsLight)
	}
	if !colorIsLightWCAG(app.terminalColors.Background) {
		t.Fatalf("expected client 2 light background preserved coherently, got %v", app.terminalColors.Background)
	}

	// Active client 1 -> coherent dark theme + dark OSC 11 BG.
	app.lastActiveClientID = 1
	app.refreshTerminalTheme()
	if app.palette.ResolvedName != "tokyo-night" || app.palette.IsLight {
		t.Fatalf("expected coherent dark theme from client 1, got resolved=%q isLight=%v", app.palette.ResolvedName, app.palette.IsLight)
	}

	// Switch back to client 2 (light), then detach ALL clients -> 0 clients must NOT reset to dark.
	app.lastActiveClientID = 2
	app.refreshTerminalTheme()
	app.mirror.remove(1)
	app.mirror.remove(2)
	app.lastActiveClientID = 0
	app.refreshTerminalTheme()
	if app.palette.ResolvedName != "tokyo-night-day" || !app.palette.IsLight {
		t.Fatalf("expected 0-client detach to preserve last light theme, got resolved=%q isLight=%v", app.palette.ResolvedName, app.palette.IsLight)
	}
}

func TestSetThemeDiskFailureRollbackAndCrossPolarityOverrideContrast(t *testing.T) {
	t.Setenv("COLORFGBG", "")
	t.Setenv("NO_COLOR", "")
	app, _, _, _ := newTestApp(t, 120, 36)
	app.SetTheme("dracula", false)
	origBG := app.palette.BG

	// Point FilePath at a directory so SaveTheme fails on disk write.
	app.cfg.FilePath = t.TempDir()
	app.SetTheme("nord", true)
	if app.cfg.Theme.Name != "dracula" || app.palette.BG != origBG {
		t.Fatalf("SetTheme must not mutate memory when disk persist fails: name=%q bg=%v", app.cfg.Theme.Name, app.palette.BG)
	}

	// Cross-polarity legacy top-level background override ("dodo-paper" with dark "#101010" background)
	// must never produce unreadable dark-on-dark foreground or ANSI text.
	paper, _ := config.FindTheme("dodo-paper")
	mixed := paper.Theme.Clone()
	mixed.Background = "#101010"
	p, _ := buildTheme(mixed)
	if cr := contrastRatio(p.FG, p.BG); cr < 4.5 {
		t.Fatalf("expected cross-polarity background override to maintain FG/BG >= 4.5, got %.2f", cr)
	}
	if cr := contrastRatio(p.Muted, p.BG); cr < 4.5 {
		t.Fatalf("expected cross-polarity Muted/BG >= 4.5, got %.2f", cr)
	}
	if cr := contrastRatio(p.ANSI[15], p.BG); cr < 4.5 {
		t.Fatalf("expected cross-polarity ANSI[15]/BG >= 4.5, got %.2f", cr)
	}
}

func TestNoColorEmptyTerminalColorsAndLowColorReverseFallback(t *testing.T) {
	t.Setenv("COLORFGBG", "")
	t.Setenv("NO_COLOR", "1")
	app, _, _, _ := newTestApp(t, 100, 30)
	app.cfg.FilePath = filepath.Join(t.TempDir(), "config.json")
	app.SetTheme("dodo-paper", false)

	tc := app.paletteToTerminalColors()
	if tc.FG != nil || tc.BG != nil || tc.Palette != nil || tc.IsLight {
		t.Fatalf("expected empty TerminalThemeColors under NO_COLOR=1, got %+v", tc)
	}

	// Low-color (8/16-color) terminal fallback uses Reverse(true) for Selection/Pills
	// and terminal-default stays strictly on ANSI palette colors (no hardcoded RGB).
	dodo, _ := config.FindTheme("dodo")
	_, lowSt := buildThemeWithOptions(dodo.Theme, themeBuildOptions{LowColor: true})
	if !lowSt.Selection.HasReverse() || !lowSt.AccentPill.HasReverse() || !lowSt.WarningPill.HasReverse() {
		t.Fatal("expected LowColor=true to use Reverse(true) for Selection, AccentPill, and WarningPill")
	}

	td, _ := config.FindTheme("terminal-default")
	tdP, tdSt := buildThemeWithOptions(td.Theme, themeBuildOptions{LowColor: true})
	if tdP.Accent.IsRGB() {
		t.Fatalf("expected built-in terminal-default Accent to be ANSI palette, got RGB %v", tdP.Accent)
	}
	if tdP.Border.IsRGB() || tdP.Disabled.IsRGB() || tdP.QuoteBar.IsRGB() {
		t.Fatalf("expected terminal-default Border/Disabled/QuoteBar to avoid RGB DarkGray, got border=%v disabled=%v quote=%v", tdP.Border, tdP.Disabled, tdP.QuoteBar)
	}
	if !tdSt.Muted.HasDim() || !tdSt.Border.HasDim() {
		t.Fatal("expected LowColor terminal-default Muted/Border to use Dim(true)")
	}
}

func TestThemeModeExplicitDarkLightAndTransparentReverseCursorGuard(t *testing.T) {
	t.Setenv("COLORFGBG", "")
	t.Setenv("NO_COLOR", "")
	app, _, _, _ := newTestApp(t, 100, 30)
	app.cfg.FilePath = filepath.Join(t.TempDir(), "config.json")

	// Explicit mode:"light" overrides name:"dracula" consistently in both resolveEffectiveTheme and activeThemeName.
	app.cfg.Theme = config.Theme{Name: "dracula", Mode: "light", Light: "dodo-paper"}
	app.palette, app.styles = buildThemeWithOptions(app.cfg.Theme, app.themeBuildOpts())
	if app.activeThemeName() != "dodo-paper" || app.palette.ResolvedName != "dodo-paper" {
		t.Fatalf("expected mode=light to report dodo-paper everywhere, active=%q resolved=%q", app.activeThemeName(), app.palette.ResolvedName)
	}

	// Transparent light theme + white reverse-video cursor must stay high-contrast using ReferenceBG.
	paper, _ := config.FindTheme("dodo-paper")
	glass := paper.Theme.Clone()
	glass.Background = "transparent"
	app.palette, app.styles = buildThemeWithOptions(glass, app.themeBuildOpts())
	st := app.uvCellStyleForSession(uv.Style{
		Fg:    color.RGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff},
		Attrs: uv.AttrReverse,
	}, nil)
	if cr := contrastRatio(st.GetForeground(), st.GetBackground()); cr < 4.5 {
		t.Fatalf("expected transparent-mode reverse cursor guard contrast >= 4.5, got %.2f (fg=%v bg=%v)", cr, st.GetForeground(), st.GetBackground())
	}
}

func TestSettingsThemePreviewWorksAfterReloadAndHideRestore(t *testing.T) {
	t.Setenv("COLORFGBG", "")
	t.Setenv("NO_COLOR", "")
	app, _, _, _ := newTestApp(t, 120, 36)
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	app.cfg.FilePath = cfgPath
	app.SetTheme("dodo", true)
	dodoBG := app.palette.BG

	app.openConfigPane()
	ws := app.mgr.ActiveWorkspace()
	p := ws.ActivePane()
	v := app.configView(p.ID)
	app.enterThemeConfigPage(v, configPageTheme, app.activeThemeName())
	app.Draw()

	// Preview Dodo Mint, then reloadConfig clears preview while staying on Theme page.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "j", tcell.ModNone))
	app.Draw()
	if !app.themePreviewing || app.palette.BG == dodoBG {
		t.Fatal("expected initial Settings preview active after Draw")
	}
	app.reloadConfig(false)
	app.Draw()
	if app.themePreviewing || app.palette.BG != dodoBG {
		t.Fatalf("expected reloadConfig to reset preview, previewing=%v bg=%v", app.themePreviewing, app.palette.BG)
	}

	// Moving cursor again MUST re-arm v.themePreviewActive so Draw() keeps preview alive.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "k", tcell.ModNone))
	darkPreset, _ := config.FindTheme("dodo")
	darkBG := parseHexColor(darkPreset.Theme.Background, tcell.ColorDefault)
	app.Draw()
	if !app.themePreviewing || !v.themePreviewActive || app.palette.BG != darkBG {
		t.Fatalf("expected preview after reloadConfig to survive Draw(): previewing=%v vActive=%v bg=%v want=%v",
			app.themePreviewing, v.themePreviewActive, app.palette.BG, darkBG)
	}

	// Hide Settings -> preview clears; restore Settings -> moving cursor re-arms preview and survives Draw().
	app.hideActivePane()
	app.Draw()
	if app.themePreviewing || app.palette.BG != dodoBG {
		t.Fatalf("expected hideActivePane to clear preview, previewing=%v bg=%v", app.themePreviewing, app.palette.BG)
	}
	app.togglePane(core.PaneConfig)
	app.Draw()
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "j", tcell.ModNone))
	mintPreset, _ := config.FindTheme("dodo-mint")
	mintBG := parseHexColor(mintPreset.Theme.Background, tcell.ColorDefault)
	app.Draw()
	if !app.themePreviewing || !v.themePreviewActive || app.palette.BG != mintBG {
		t.Fatalf("expected preview after hide/restore to survive Draw(): previewing=%v vActive=%v bg=%v want=%v",
			app.themePreviewing, v.themePreviewActive, app.palette.BG, mintBG)
	}
}

func TestNonThemeUpdateConfigPreservesCustomTerminalThemeAndNoColor(t *testing.T) {
	// 1. Under NO_COLOR=1 with a light theme, unrelated UpdateConfig must NOT push RGB BG to live PTYs.
	t.Run("no_color_preserved", func(t *testing.T) {
		t.Setenv("COLORFGBG", "")
		t.Setenv("NO_COLOR", "1")
		app, _, _, _ := newTestApp(t, 120, 36)
		app.cfg.FilePath = filepath.Join(t.TempDir(), "config.json")

		tp := app.mgr.FocusKind(core.PaneTerminal)
		tab := tp.ActiveTerminal()
		be := &dummyTermBackend{closed: make(chan struct{})}
		sess, err := terminal.StartBackendWithOptions(be, terminal.StartOptions{Width: 80, Height: 24})
		if err != nil {
			t.Fatal(err)
		}
		defer sess.Close()
		tab.VTMu.Lock()
		tab.Session = sess
		tab.Exited = false
		tab.VTMu.Unlock()

		origVTBG := sess.VT.BackgroundColor()
		app.SetTheme("dodo-paper", false)
		if tc := app.paletteToTerminalColors(); tc.IsLightKnown || tc.BG != nil || tc.FG != nil {
			t.Fatalf("expected empty TerminalThemeColors under NO_COLOR=1, got %+v", tc)
		}
		if sess.VT.BackgroundColor() != origVTBG {
			t.Fatalf("expected built-in default VT BG (%v) under NO_COLOR=1, got %v", origVTBG, sess.VT.BackgroundColor())
		}
		seqBefore := sess.CurrentFeedSeq()
		if err := app.persistMouseCapture(false); err != nil {
			t.Fatalf("persistMouseCapture: %v", err)
		}
		if sess.VT.BackgroundColor() != origVTBG {
			t.Fatalf("unrelated UpdateConfig clobbered NO_COLOR PTY BG: before=%v after=%v", origVTBG, sess.VT.BackgroundColor())
		}
		if sess.CurrentFeedSeq() != seqBefore {
			t.Fatalf("unrelated UpdateConfig spuriously re-pushed SetThemeColors (FeedSeq %d -> %d)", seqBefore, sess.CurrentFeedSeq())
		}
	})

	// 2. With theme.mode:"light" overriding theme.name:"dodo", unrelated UpdateConfig must preserve light PTY BG.
	t.Run("theme_mode_preserved", func(t *testing.T) {
		t.Setenv("COLORFGBG", "")
		t.Setenv("NO_COLOR", "")
		app, _, _, _ := newTestApp(t, 120, 36)
		app.cfg.FilePath = filepath.Join(t.TempDir(), "config.json")

		tp := app.mgr.FocusKind(core.PaneTerminal)
		tab := tp.ActiveTerminal()
		be := &dummyTermBackend{closed: make(chan struct{})}
		sess, err := terminal.StartBackendWithOptions(be, terminal.StartOptions{Width: 80, Height: 24})
		if err != nil {
			t.Fatal(err)
		}
		defer sess.Close()
		tab.VTMu.Lock()
		tab.Session = sess
		tab.Exited = false
		tab.VTMu.Unlock()

		app.cfg.Theme = config.Theme{Name: "dodo", Mode: "light", Light: "dodo-paper", Background: "#121110"}
		app.palette, app.styles = buildThemeWithOptions(app.cfg.Theme, app.themeBuildOpts())
		app.mgr.UpdateConfigWithTerminalColors(app.cfg, app.paletteToTerminalColors())

		r0, g0, b0, _ := sess.VT.BackgroundColor().RGBA()
		if r0>>8 != 0xf7 || g0>>8 != 0xf3 || b0>>8 != 0xec {
			t.Fatalf("expected dodo-paper VT BG #f7f3ec, got %#x %#x %#x", r0>>8, g0>>8, b0>>8)
		}
		if err := app.persistActivityIcons("ascii"); err != nil {
			t.Fatalf("persistActivityIcons: %v", err)
		}
		r1, g1, b1, _ := sess.VT.BackgroundColor().RGBA()
		if r1>>8 != 0xf7 || g1>>8 != 0xf3 || b1>>8 != 0xec {
			t.Fatalf("unrelated UpdateConfig clobbered mode=light VT BG to %#x %#x %#x", r1>>8, g1>>8, b1>>8)
		}
	})
}

func TestUnprobedNewlyAttachedClientDoesNotFlashDark(t *testing.T) {
	t.Setenv("COLORFGBG", "")
	t.Setenv("NO_COLOR", "")
	cfg := config.Default()
	cfg.FilePath = filepath.Join(t.TempDir(), "config.json")
	cfg.Theme = config.Theme{
		Name:  "auto",
		Mode:  "auto",
		Dark:  "tokyo-night",
		Light: "tokyo-night-day",
	}
	mgr := core.NewWorkspaceManager(core.ManagerOptions{Root: t.TempDir(), Config: cfg, SkipTermPTY: true})
	defer mgr.Close()

	tp := mgr.FocusKind(core.PaneTerminal)
	tab := tp.ActiveTerminal()
	be := newRecordingTermBackend()
	sess, err := terminal.StartBackendWithOptions(be, terminal.StartOptions{Width: 80, Height: 24})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	tab.VTMu.Lock()
	tab.Session = sess
	tab.Exited = false
	tab.VTMu.Unlock()

	app := New(AppOptions{Manager: mgr, Config: cfg, Version: "test"})
	app.mirror = newMirrorScreen()

	// Client 1: already probed as Light.
	ftty1 := newFakePipeTty()
	defer ftty1.Close()
	ctty1 := terminal.NewColorTty(ftty1)
	go func() { _, _ = ftty1.w.Write([]byte("\x1b[?997;2n\x1b]11;rgb:f7f7/f3f3/ecec\x07")) }()
	buf := make([]byte, 64)
	_, _ = ctty1.Read(buf)

	mt1 := tcellvt.NewMockTerm(tcellvt.MockOptSize{X: 100, Y: 30})
	scr1, _ := tcell.NewTerminfoScreenFromTty(mt1)
	_ = scr1.Init()
	defer scr1.Fini()

	app.mirror.add(&attachedClient{id: 1, screen: scr1, colorTTY: ctty1, width: 100, height: 30})
	app.lastActiveClientID = 1
	app.refreshTerminalTheme()
	if app.palette.ResolvedName != "tokyo-night-day" || !app.palette.IsLight {
		t.Fatalf("expected initial light theme from client 1, got %q isLight=%v", app.palette.ResolvedName, app.palette.IsLight)
	}

	// Subscribe child PTY to DEC 2031 and drain previous output.
	sess.Feed([]byte("\x1b[?2031h"))
	time.Sleep(40 * time.Millisecond)
	_ = be.takeWritten()

	// Attach Client 2 whose DEC 2031 / OSC 11 probe has NOT arrived yet.
	ftty2 := newFakePipeTty()
	defer ftty2.Close()
	ctty2 := terminal.NewColorTty(ftty2)
	mt2 := tcellvt.NewMockTerm(tcellvt.MockOptSize{X: 100, Y: 30})
	scr2, _ := tcell.NewTerminfoScreenFromTty(mt2)
	_ = scr2.Init()
	defer scr2.Fini()

	app.mirror.add(&attachedClient{id: 2, screen: scr2, colorTTY: ctty2, width: 100, height: 30})
	app.lastActiveClientID = 2
	app.refreshTerminalTheme()

	if app.palette.ResolvedName != "tokyo-night-day" || !app.palette.IsLight {
		t.Fatalf("unprobed newly attached client 2 flashed theme to %q (isLight=%v)", app.palette.ResolvedName, app.palette.IsLight)
	}
	time.Sleep(40 * time.Millisecond)
	if pushed := be.takeWritten(); strings.Contains(pushed, "\x1b[?997;1n") {
		t.Fatalf("unprobed client 2 emitted spurious DEC 2031 dark flip: %q", pushed)
	}

	// Once Client 2 replies with DEC 2031 Dark, it cleanly takes over as primary.
	go func() { _, _ = ftty2.w.Write([]byte("\x1b[?997;1n")) }()
	_, _ = ctty2.Read(buf)
	app.refreshTerminalTheme()
	if app.palette.ResolvedName != "tokyo-night" || app.palette.IsLight {
		t.Fatalf("expected probed client 2 dark reply to switch to tokyo-night, got %q isLight=%v", app.palette.ResolvedName, app.palette.IsLight)
	}
}

func TestThemePreviewModalPageDownAndCacheHit(t *testing.T) {
	t.Setenv("COLORFGBG", "")
	t.Setenv("NO_COLOR", "")
	app, _, _, _ := newTestApp(t, 120, 34)
	app.openThemePickerModal()
	if app.modal == nil {
		t.Fatal("expected theme modal open")
	}
	if got := len(config.ThemePresets()); got < 43 {
		t.Fatalf("expected >= 43 built-in themes, got %d", got)
	}
	initialPal := app.palette

	// PageDown must advance selection AND live-preview immediately.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyPgDn, "", tcell.ModNone))
	if app.modal.Selected == 0 {
		t.Fatal("expected PageDown to advance selection")
	}
	pgdnPal := app.palette
	if pgdnPal == initialPal {
		t.Fatal("expected PageDown in theme modal to update live preview palette")
	}

	// PageUp back to 0 restores first preset via theme cache.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyPgUp, "", tcell.ModNone))
	if app.modal.Selected != 0 || app.palette != initialPal {
		t.Fatalf("expected PageUp back to index 0 to restore initial palette")
	}
	if len(app.themeCache) < 2 {
		t.Fatalf("expected themeBuildCache to retain previewed themes, got %d entries", len(app.themeCache))
	}

	// Esc restores original config theme.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone))
	if app.modal != nil || app.themePreviewing {
		t.Fatal("expected Esc to close modal and stop previewing")
	}
}

func TestSelectableThemesAndLegacyConfig(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	a, _, _, _ := newTestApp(t, 120, 36)
	a.cfg.FilePath = filepath.Join(t.TempDir(), "config.json")
	a.SetTheme("dodo", true)
	a.openThemePickerModal()
	m := a.modal
	want := []string{"dodo", "dodo-mint", "dodo-iris", "dodo-frost", "tokyo-night", "catppuccin-mocha", "github-light", "auto", "terminal-default"}
	if len(m.Visible) != len(want) {
		t.Fatalf("default theme count %d", len(m.Visible))
	}
	for i, name := range want {
		if m.Visible[i].Value != name {
			t.Fatalf("theme %d: %s", i, m.Visible[i].Value)
		}
	}
	a.dismissAllModals()
	a.SetTheme("nightfox", true)
	a.openThemePickerModal()
	m = a.modal
	if len(m.Visible) != len(want)+1 || m.Visible[m.Selected].Value != "nightfox" || !m.Visible[m.Selected].Active {
		t.Fatal("expected only the active legacy theme alongside the shortlist")
	}
	m.Input = "nord"
	m.refilter()
	for _, it := range m.Visible {
		if it.Value == "nord" {
			t.Fatal("legacy theme leaked into search")
		}
	}
	a.dismissAllModals()
	if a.cfg.Theme.Name != "nightfox" || a.palette.ResolvedName != "nightfox" {
		t.Fatal("lost legacy theme")
	}
	v := newConfigPaneView()
	a.enterThemeConfigPage(v, configPageTheme, "nightfox")
	v.current().filter = "nord"
	for _, item := range a.visibleConfigItems(v, a.currentPane().ID) {
		if item.id == "theme.preset.nord" {
			t.Fatal("legacy theme leaked into settings")
		}
	}
	presets := append(config.ThemePresets(), config.ThemePreset{Custom: true, Theme: config.Theme{Name: "ocean"}})
	choices := selectableThemes(presets, "ocean")
	if len(choices) != len(want)+1 || choices[len(featuredThemes)].Theme.Name != "ocean" {
		t.Fatal("missing custom theme")
	}
}

func TestSettingsLegacyThemeSelection(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	a, path, _ := newSettingsTestApp(t, `{"theme":{"name":"nightfox","dark":"nord","light":"dodo-paper"}}`)
	a.openConfigPane()
	id := a.currentPane().ID
	v := a.configView(id)
	a.enterThemeConfigPage(v, configPageTheme, a.activeThemeName())
	check := func(want string) {
		t.Helper()
		items := a.visibleConfigItems(v, id)
		if got := items[v.current().selected]; got.id != want || got.badge != "active" {
			t.Fatalf("selected %s (%s), want %s", got.id, got.badge, want)
		}
	}
	check("theme.preset.nightfox")
	for _, tc := range []struct {
		kind configPageKind
		name string
	}{{configPageThemeAutoLight, "dodo-paper"}, {configPageThemeAutoDark, "nord"}} {
		a.enterThemeConfigPage(v, tc.kind, tc.name)
		check("theme.autoPair." + tc.name)
		a.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	}
	cfg, err := config.Load(path)
	if err != nil || cfg.Theme.Name != "nightfox" || cfg.Theme.Light != "dodo-paper" || cfg.Theme.Dark != "nord" {
		t.Fatalf("legacy choices changed: %+v, %v", cfg.Theme, err)
	}
	a.SetTheme("dodo", false)
	for _, p := range selectableThemes(config.ThemePresets(), a.activeThemeName()) {
		if p.Theme.Name == "nightfox" {
			t.Fatal("inactive legacy theme still visible")
		}
	}
}
