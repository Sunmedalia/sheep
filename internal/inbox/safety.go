package inbox

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var identityPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_.:-]{0,63}$`)
var panePattern = regexp.MustCompile(`^(pn_[a-z0-9]+|w[0-9]+:t[0-9]+:p[0-9]+)$`)
var harnessPattern = regexp.MustCompile(`^(pi|dodo|claude|codex|gemini|opencode|agy|cursor|amp|goose|omp|aider|qwen|cline|kiro|kimi|copilot|kilo|droid|grok)(-[0-9]+)?$`)

func IsPaneAddress(raw string) bool { return panePattern.MatchString(NormalizeRecipient(raw)) }

func ValidIdentity(raw string) bool {
	return !strings.ContainsFunc(raw, unicode.IsControl) && identityPattern.MatchString(NormalizeRecipient(raw))
}

// Allow custom readers once addressed, without letting arbitrary keys accumulate on broadcasts.
func (s *Store) knownReaderLocked(r string) bool {
	if r == "human" || r == "cli" || harnessPattern.MatchString(r) {
		return true
	}
	for _, m := range s.msgs {
		if m.IsDirectTo(r) || NormalizeRecipient(m.From) == r {
			return true
		}
	}
	return false
}

func isUnsafeRune(r rune) bool {
	return unicode.IsControl(r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) || (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069)
}

func HasUnsafeText(s string) bool {
	return strings.ContainsFunc(s, isUnsafeRune)
}

func cleanText(s string, multiline bool) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			if multiline {
				return r
			}
			return ' '
		}
		if isUnsafeRune(r) {
			return -1
		}
		return r
	}, s)
}

// Sanitize also protects clients reading old JSONL files and older daemons.
func (m *Message) Sanitize() {
	for _, p := range []*string{&m.Code, &m.ReplyToCode, &m.From, &m.To, &m.Title, &m.Event, &m.Kind, &m.PaneRef, &m.PaneTag, &m.Workspace, &m.FilePath, &m.RecipientName, &m.RecipientRef, &m.ExpiredReason} {
		*p = cleanText(*p, false)
	}
	m.Body = cleanText(m.Body, true)
}

// ValidateContent rejects oversized user input before the bounded hook store can clip it.
func ValidateContent(title, body string) error {
	if len(title) > maxTitleBytes {
		return fmt.Errorf("inbox title exceeds %d bytes", maxTitleBytes)
	}
	if len(body) > maxBodyBytes {
		return fmt.Errorf("inbox body exceeds %d bytes; use --file to reference a file", maxBodyBytes)
	}
	if !utf8.ValidString(title) || !utf8.ValidString(body) {
		return fmt.Errorf("inbox text must be valid UTF-8")
	}
	return nil
}

// Pane-bound clients must match the actual destination, not a sibling
// with the same harness name.
func (m Message) matchesAlias(alias string) bool {
	if IsPaneAddress(m.To) {
		return NormalizeRecipient(alias) == NormalizeRecipient(m.To)
	}
	return m.IsDirectTo(alias)
}

func (m Message) visibleTo(reader string, aliases []string) bool {
	if reader == "human" || m.IsBroadcast() || (len(aliases) == 0 && m.MatchesRecipient(reader)) || m.matchesAlias(reader) {
		return true
	}
	for _, a := range aliases {
		if m.matchesAlias(a) {
			return true
		}
	}
	return false
}
