package terminal

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ProgressState represents ConEmu / Windows Terminal / Ghostty OSC 9;4 states.
type ProgressState int

const (
	ProgressHidden        ProgressState = 0
	ProgressNormal        ProgressState = 1
	ProgressError         ProgressState = 2
	ProgressIndeterminate ProgressState = 3
	ProgressPaused        ProgressState = 4
)

// ProgressInfo describes a terminal's reported OSC 9;4 progress indicator.
type ProgressInfo struct {
	State   ProgressState
	Percent int // 0..100 when State is Normal, Error, or Paused
}

// FormatOSC9Progress encodes p as an OSC 9;4 sequence suitable for forwarding
// to modern host terminals (Ghostty, WezTerm, Windows Terminal, iTerm2).
func FormatOSC9Progress(p ProgressInfo) string {
	switch p.State {
	case ProgressHidden:
		return "\x1b]9;4;0\x1b\\"
	case ProgressIndeterminate:
		return "\x1b]9;4;3\x1b\\"
	default:
		pct := p.Percent
		if pct < 0 {
			pct = 0
		} else if pct > 100 {
			pct = 100
		}
		return fmt.Sprintf("\x1b]9;4;%d;%d\x1b\\", int(p.State), pct)
	}
}

// Notification represents a desktop notification emitted via OSC 9, OSC 99
// (Kitty), or OSC 777 (rxvt/VTE/WezTerm).
type Notification struct {
	Source  string // "osc9" | "osc99" | "osc777"
	ID      string
	Title   string
	Body    string
	Urgency int // 0=low, 1=normal, 2=critical
}

const (
	maxNotificationBytes = 8 * 1024
	maxPendingOSC99IDs   = 32
)

type osc99Pending struct {
	title   strings.Builder
	body    strings.Builder
	urgency int
}

type osc99Tracker struct {
	mu      sync.Mutex
	pending map[string]*osc99Pending
}

func (t *osc99Tracker) reset() {
	t.mu.Lock()
	clear(t.pending)
	t.mu.Unlock()
}

// ParseOSC8ID extracts the `id=<value>` parameter from an OSC 8 params string
// (colon-separated key=value pairs).
func ParseOSC8ID(params string) string {
	if params == "" {
		return ""
	}
	for _, part := range strings.Split(params, ":") {
		if strings.HasPrefix(part, "id=") {
			return part[3:]
		}
	}
	return ""
}

func sanitizeNotificationText(s string, maxLen int) string {
	var b strings.Builder
	b.Grow(min(len(s), maxLen))
	for _, r := range s {
		if b.Len() >= maxLen {
			break
		}
		if r == '\n' || r == '\r' || r == '\t' {
			b.WriteByte(' ')
			continue
		}
		if r < 0x20 || r == 0x7f {
			continue
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

// handleOSC9 handles both ConEmu/WT progress (OSC 9;4;<state>[;<pct>]) and
// iTerm2 desktop notifications (OSC 9;<body>).
func (s *Session) handleOSC9(data []byte) bool {
	// vt passes full payload starting with "9;..."
	body := data
	if bytes.HasPrefix(body, []byte("9;")) {
		body = body[2:]
	} else {
		return true
	}
	if bytes.HasPrefix(body, []byte("4;")) {
		parts := strings.Split(string(body[2:]), ";")
		if len(parts) == 0 {
			return true
		}
		st, err := strconv.Atoi(strings.TrimSpace(parts[0]))
		if err != nil || st < 0 || st > 4 {
			return true
		}
		pct := 0
		if len(parts) >= 2 && strings.TrimSpace(parts[1]) != "" {
			if v, perr := strconv.Atoi(strings.TrimSpace(parts[1])); perr == nil {
				if v < 0 {
					v = 0
				} else if v > 100 {
					v = 100
				}
				pct = v
			}
		}
		info := ProgressInfo{State: ProgressState(st), Percent: pct}
		s.stateMu.Lock()
		s.progress = info
		s.stateMu.Unlock()
		s.progressUpdatedUnixNano.Store(time.Now().UnixNano())
		if s.onProgress != nil {
			s.onProgress(info)
		}
		return true
	}

	msg := sanitizeNotificationText(string(body), maxNotificationBytes)
	if msg != "" && s.onNotification != nil {
		s.onNotification(Notification{
			Source:  "osc9",
			Body:    msg,
			Urgency: 1,
		})
	}
	return true
}

// handleOSC777 handles rxvt/VTE/WezTerm notifications: OSC 777;notify;<title>;<body>
func (s *Session) handleOSC777(data []byte) bool {
	parts := bytes.SplitN(data, []byte{';'}, 4)
	if len(parts) < 3 || string(parts[0]) != "777" || !strings.EqualFold(string(parts[1]), "notify") {
		return true
	}
	title := sanitizeNotificationText(string(parts[2]), 512)
	body := ""
	if len(parts) >= 4 {
		body = sanitizeNotificationText(string(parts[3]), maxNotificationBytes)
	}
	if (title != "" || body != "") && s.onNotification != nil {
		s.onNotification(Notification{
			Source:  "osc777",
			Title:   title,
			Body:    body,
			Urgency: 1,
		})
	}
	return true
}

// handleOSC99 implements Kitty's desktop notification protocol:
// OSC 99 ; <meta k=v:...> ; <payload> ST
func (s *Session) handleOSC99(data []byte) bool {
	parts := bytes.SplitN(data, []byte{';'}, 3)
	if len(parts) < 3 || string(parts[0]) != "99" {
		return true
	}
	meta := string(parts[1])
	rawPayload := parts[2]

	id := ""
	partKind := "title"
	done := true
	encoded := false
	urgency := 1
	hasUrgency := false

	if meta != "" {
		for _, kv := range strings.Split(meta, ":") {
			k, v, ok := strings.Cut(kv, "=")
			if !ok {
				continue
			}
			switch k {
			case "i":
				id = v
			case "p":
				if v != "" {
					partKind = v
				}
			case "d":
				done = v != "0"
			case "e":
				encoded = v == "1"
			case "u":
				if u, err := strconv.Atoi(v); err == nil && u >= 0 && u <= 2 {
					urgency = u
					hasUrgency = true
				}
			}
		}
	}

	payloadStr := string(rawPayload)
	if encoded {
		if dec, err := base64.StdEncoding.DecodeString(strings.TrimSpace(payloadStr)); err == nil {
			payloadStr = string(dec)
		} else if dec, err := base64.RawStdEncoding.DecodeString(strings.TrimSpace(payloadStr)); err == nil {
			payloadStr = string(dec)
		}
	}
	payloadStr = sanitizeNotificationText(payloadStr, maxNotificationBytes)

	s.osc99.mu.Lock()
	if s.osc99.pending == nil {
		s.osc99.pending = map[string]*osc99Pending{}
	}
	acc, exists := s.osc99.pending[id]
	if !exists {
		if len(s.osc99.pending) >= maxPendingOSC99IDs {
			clear(s.osc99.pending)
		}
		acc = &osc99Pending{urgency: urgency}
		s.osc99.pending[id] = acc
	}
	if hasUrgency {
		acc.urgency = urgency
	}
	switch partKind {
	case "body":
		if acc.body.Len() < maxNotificationBytes {
			acc.body.WriteString(payloadStr)
		}
	case "", "title":
		if acc.title.Len() < 512 {
			acc.title.WriteString(payloadStr)
		}
	case "close":
		// Notification dismissal control packet: clean up any pending state and do not emit.
		delete(s.osc99.pending, id)
		s.osc99.mu.Unlock()
		return true
	default:
		// Ignore unsupported Kitty OSC 99 metadata parts (e.g. icon, query '?'),
		// while still flushing any accumulated title/body when d=1 arrives on the final part.
		if !exists && !done {
			delete(s.osc99.pending, id)
			s.osc99.mu.Unlock()
			return true
		}
	}
	var emit *Notification
	if done {
		n := Notification{
			Source:  "osc99",
			ID:      id,
			Title:   strings.TrimSpace(acc.title.String()),
			Body:    strings.TrimSpace(acc.body.String()),
			Urgency: acc.urgency,
		}
		delete(s.osc99.pending, id)
		if n.Title != "" || n.Body != "" {
			emit = &n
		}
	}
	s.osc99.mu.Unlock()

	if emit != nil && s.onNotification != nil {
		s.onNotification(*emit)
	}
	return true
}
