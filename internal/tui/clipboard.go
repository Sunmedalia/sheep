package tui

import (
	"fmt"
	"io"
	"os"
	"strings"

	"dodo/internal/clipboard"
	"github.com/gdamore/tcell/v3"
)

type osc52Support uint8

const (
	osc52Unsupported osc52Support = iota
	osc52BestEffort               // live non-legacy TTY whose DA1 omitted capability 52
	osc52Confirmed                // screen.HasClipboard() == true (e.g. DA1 52)
)

func osc52CapabilityForScreen(scr tcell.Screen, tty io.Writer, term string) osc52Support {
	if scr == nil {
		return osc52Unsupported
	}
	if scr.HasClipboard() {
		return osc52Confirmed
	}
	hasTTY := tty != nil
	if !hasTTY {
		_, hasTTY = scr.Tty()
	}
	if hasTTY && clipboard.SupportsOSC52(term) {
		return osc52BestEffort
	}
	return osc52Unsupported
}

func emitOSC52ToTarget(scr tcell.Screen, tty io.Writer, text string, support osc52Support, mux clipboard.Multiplexer) bool {
	if scr == nil || !clipboard.CanOSC52(text) || support == osc52Unsupported {
		return false
	}
	resolveTTY := func() io.Writer {
		if tty != nil {
			return tty
		}
		if rawTTY, ok := scr.Tty(); ok {
			return rawTTY
		}
		return nil
	}
	switch mux {
	case clipboard.MultiplexerTmux:
		// Emit both standard OSC 52 (for tmux `set-clipboard on`) and tmux DCS
		// passthrough (for `set-clipboard external` + `allow-passthrough on`).
		dcs := clipboard.EncodeOSC52Passthrough(text, mux)
		if support == osc52Confirmed {
			scr.SetClipboard([]byte(text))
			if w := resolveTTY(); w != nil && dcs != "" {
				_, _ = io.WriteString(w, dcs)
			}
			return true
		}
		if w := resolveTTY(); w != nil {
			_, err := io.WriteString(w, clipboard.EncodeOSC52(text)+dcs)
			return err == nil
		}
		return false

	case clipboard.MultiplexerScreen:
		// GNU screen drops raw OSC 52, so prefer chunked DCS passthrough even
		// when tcell reports HasClipboard()==true.
		if w := resolveTTY(); w != nil {
			if seq := clipboard.EncodeOSC52Passthrough(text, mux); seq != "" {
				if _, err := io.WriteString(w, seq); err == nil {
					return true
				}
			}
		}
		if support == osc52Confirmed {
			scr.SetClipboard([]byte(text))
			return true
		}
		return false

	default:
		if support == osc52Confirmed {
			scr.SetClipboard([]byte(text))
			return true
		}
		if w := resolveTTY(); w != nil {
			_, err := io.WriteString(w, clipboard.EncodeOSC52(text))
			return err == nil
		}
		return false
	}
}

func (a *App) resolveLocalTerm() string {
	if a.localTerm != "" {
		return a.localTerm
	}
	return os.Getenv("TERM")
}

func (a *App) resolveLocalMux() clipboard.Multiplexer {
	if a.localMux != clipboard.MultiplexerNone {
		return a.localMux
	}
	return clipboard.DetectMultiplexer(os.Getenv)
}

func (a *App) writeOSC52Support(text string, broadcast bool) osc52Support {
	if !clipboard.CanOSC52(text) {
		return osc52Unsupported
	}

	writeClient := func(c *attachedClient) osc52Support {
		if c == nil || c.screen == nil {
			return osc52Unsupported
		}
		var w io.Writer
		if c.colorTTY != nil {
			w = c.colorTTY
		}
		term := c.term
		if term == "" {
			term = os.Getenv("TERM")
		}
		sup := osc52CapabilityForScreen(c.screen, w, term)
		if sup == osc52Unsupported {
			return osc52Unsupported
		}
		if c.multiplexer == clipboard.MultiplexerNone && !clipboard.SupportsOSC52(term) {
			return osc52Unsupported
		}
		if emitOSC52ToTarget(c.screen, w, text, sup, c.multiplexer) {
			return sup
		}
		return osc52Unsupported
	}

	if a.mirror != nil {
		if !broadcast && a.activeClientID != 0 {
			c := a.mirror.find(a.activeClientID)
			if c == nil {
				// Originating client detached before fallback ran; do not broadcast to unrelated clients.
				return osc52Unsupported
			}
			return writeClient(c)
		}
		best := osc52Unsupported
		for _, c := range a.mirror.clients {
			if sup := writeClient(c); sup > best {
				best = sup
			}
		}
		return best
	}

	if a.rawScreen != nil {
		var w io.Writer
		if cw, ok := a.colorSource.(io.Writer); ok {
			w = cw
		}
		term := a.resolveLocalTerm()
		mux := a.resolveLocalMux()
		if mux == clipboard.MultiplexerNone && !clipboard.SupportsOSC52(term) {
			return osc52Unsupported
		}
		sup := osc52CapabilityForScreen(a.rawScreen, w, term)
		if sup == osc52Unsupported {
			return osc52Unsupported
		}
		if emitOSC52ToTarget(a.rawScreen, w, text, sup, mux) {
			return sup
		}
	}
	return osc52Unsupported
}

// writeOSC52 writes text to the host terminal clipboard via OSC 52.
func (a *App) writeOSC52(text string, broadcast bool) bool {
	return a.writeOSC52Support(text, broadcast) != osc52Unsupported
}

func (a *App) activeClientIsSSH() bool {
	if a.mirror != nil {
		if a.activeClientID != 0 {
			if c := a.mirror.find(a.activeClientID); c != nil {
				return c.isSSH
			}
		}
		return a.allClientsSSH()
	}
	return clipboard.IsSSHSession()
}

func (a *App) allClientsSSH() bool {
	if a.mirror != nil {
		if len(a.mirror.clients) == 0 {
			return clipboard.IsSSHSession()
		}
		for _, c := range a.mirror.clients {
			if !c.isSSH {
				return false
			}
		}
		return true
	}
	return clipboard.IsSSHSession()
}

func (a *App) activeClientPrefersOSC52() bool {
	if a.mirror != nil {
		if a.activeClientID != 0 {
			if c := a.mirror.find(a.activeClientID); c != nil {
				return c.isSSH || c.multiplexer != clipboard.MultiplexerNone
			}
			return false
		}
		for _, c := range a.mirror.clients {
			if c.isSSH || c.multiplexer != clipboard.MultiplexerNone {
				return true
			}
		}
		return false
	}
	return clipboard.PreferOSC52() || a.resolveLocalMux() != clipboard.MultiplexerNone
}

func formatCopySize(text string) string {
	lines := strings.Count(text, "\n") + 1
	if lines > 1 {
		return fmt.Sprintf("%d lines", lines)
	}
	return fmt.Sprintf("%d chars", len([]rune(text)))
}

func (a *App) toastCopyResult(label, sizeDesc string, osOK bool, oscSent osc52Support) {
	if label == "" {
		return
	}
	switch {
	case osOK:
		a.ToastSuccess(fmt.Sprintf("Copied %s (%s)", label, sizeDesc))
	case oscSent == osc52Confirmed:
		a.ToastSuccess(fmt.Sprintf("Copied %s (%s%sterminal clipboard)", label, sizeDesc, a.dotSep()))
	case oscSent == osc52BestEffort:
		a.ToastSuccess(fmt.Sprintf("Copied %s (%s%sterminal clipboard unconfirmed)", label, sizeDesc, a.dotSep()))
	default:
		a.ToastWarn(fmt.Sprintf("Copy to system clipboard failed %s saved %s internally (%s)", a.emDash(), label, sizeDesc))
	}
}

func (a *App) osClipboardWriter() func(string) bool {
	if a.clipWriteFn != nil {
		return a.clipWriteFn
	}
	return a.clip.WritePlatformOnly
}

// copyToClipboard saves text to the internal clipboard, attempts native OS
// clipboard (asynchronously when the UI loop is running so helper timeouts never
// stall input/rendering) + OSC 52, and always reports an honest Toast.
func (a *App) copyToClipboard(text, label string) {
	a.writeClipboard(text, label)
}

// writeClipboard records text in the in-process clipboard, emits terminal OSC 52
// (including tmux/GNU screen DCS passthrough when applicable), writes to the host
// platform clipboard when running locally, and optionally shows a toast notice.
func (a *App) writeClipboard(text, label string) {
	if text == "" {
		return
	}
	a.clip.SetInternal(text)
	sizeDesc := formatCopySize(text)

	isSSH := a.activeClientIsSSH()
	preferOSC := a.activeClientPrefersOSC52()

	if isSSH {
		oscSent := a.writeOSC52Support(text, false)
		a.toastCopyResult(label, sizeDesc, false, oscSent)
		return
	}

	oscSent := osc52Unsupported
	if preferOSC {
		oscSent = a.writeOSC52Support(text, false)
	}

	writeFn := a.osClipboardWriter()
	if a.loopRunning.Load() {
		seq := a.clipSeq.Add(1)
		clientID := a.activeClientID
		go func() {
			a.clipWriteMu.Lock()
			if a.clipSeq.Load() != seq {
				a.clipWriteMu.Unlock()
				return
			}
			osOK := writeFn(text)
			a.clipWriteMu.Unlock()
			a.Post(func() {
				if seq != a.clipSeq.Load() {
					return
				}
				oscOK := oscSent
				if !osOK && oscOK == osc52Unsupported {
					prevID := a.activeClientID
					a.activeClientID = clientID
					oscOK = a.writeOSC52Support(text, false)
					a.activeClientID = prevID
				}
				a.toastCopyResult(label, sizeDesc, osOK, oscOK)
			})
		}()
		return
	}

	osOK := writeFn(text)
	if !osOK && oscSent == osc52Unsupported {
		oscSent = a.writeOSC52Support(text, false)
	}
	a.toastCopyResult(label, sizeDesc, osOK, oscSent)
}

// HandleTerminalClipboard syncs OSC 52 writes emitted by child PTY applications
// (e.g. vim, tmux, claude, pi with PI_CLIPBOARD_OSC52=1) to attached host
// terminals and asynchronously to the local OS clipboard when a local client is attached.
func (a *App) HandleTerminalClipboard(text string) {
	if text == "" {
		return
	}
	a.clip.SetInternal(text)
	_ = a.writeOSC52Support(text, true)
	if !a.allClientsSSH() {
		writeFn := a.osClipboardWriter()
		if a.loopRunning.Load() {
			seq := a.clipSeq.Add(1)
			go func() {
				a.clipWriteMu.Lock()
				if a.clipSeq.Load() == seq {
					_ = writeFn(text)
				}
				a.clipWriteMu.Unlock()
			}()
		} else {
			_ = writeFn(text)
		}
	}
}
