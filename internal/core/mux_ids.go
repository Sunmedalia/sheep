package core

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
)

const (
	UIDPrefixWorkspace = "ws_"
	UIDPrefixTab       = "tb_"
	UIDPrefixPane      = "pn_"
)

// NewEntityUID generates a short, opaque, URL-safe unique identifier with a
// typed prefix (e.g. "ws_9f2a8c1b", "tb_3d7e10a4", "pn_7c1e4a09").
func NewEntityUID(prefix string) string {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		// crypto/rand should never fail on supported OSes; deterministic fallback keeps format valid.
		return prefix + "00000000"
	}
	return prefix + hex.EncodeToString(b[:])
}

// ValidEntityUID reports whether s is a well-formed opaque UID for prefix.
func ValidEntityUID(s, prefix string) bool {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, prefix) {
		return false
	}
	rest := s[len(prefix):]
	if len(rest) < 6 || len(rest) > 32 {
		return false
	}
	for i := 0; i < len(rest); i++ {
		c := rest[i]
		isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
		if !isHex {
			return false
		}
	}
	return true
}

// WorkspaceRef formats the canonical scoped workspace handle (e.g. "w1").
func WorkspaceRef(wsID int) string {
	if wsID <= 0 {
		return ""
	}
	return fmt.Sprintf("w%d", wsID)
}

// TabRef formats the canonical scoped tab handle (e.g. "w1:t2").
func TabRef(wsID, tabID int) string {
	if wsID <= 0 || tabID <= 0 {
		return ""
	}
	return fmt.Sprintf("w%d:t%d", wsID, tabID)
}

// PaneRef formats the canonical scoped pane handle (e.g. "w1:t2:p5").
func PaneRef(wsID, tabID, paneID int) string {
	if wsID <= 0 || tabID <= 0 || paneID <= 0 {
		return ""
	}
	return fmt.Sprintf("w%d:t%d:p%d", wsID, tabID, paneID)
}

// ScopedRefKind identifies the granularity of a parsed canonical ref.
type ScopedRefKind string

const (
	ScopedRefWorkspace ScopedRefKind = "workspace"
	ScopedRefTab       ScopedRefKind = "tab"
	ScopedRefPane      ScopedRefKind = "pane"
)

// ScopedRef represents a parsed canonical handle such as "w1", "w1:t2", or "w1:t2:p5".
type ScopedRef struct {
	Kind        ScopedRefKind
	WorkspaceID int
	TabID       int
	PaneID      int
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func parsePrefixedPositiveInt(s string, prefix byte) (int, bool) {
	if len(s) < 2 {
		return 0, false
	}
	c := s[0]
	if c != prefix && c != prefix-('a'-'A') {
		return 0, false
	}
	if !isAllDigits(s[1:]) {
		return 0, false
	}
	n, err := strconv.Atoi(s[1:])
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}

// ParseScopedRef parses canonical scoped handles:
//   - "w<N>"               -> workspace
//   - "w<N>:t<M>"          -> tab
//   - "w<N>:t<M>:p<K>"     -> pane
func ParseScopedRef(raw string) (ScopedRef, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ScopedRef{}, false
	}
	parts := strings.Split(s, ":")
	switch len(parts) {
	case 1:
		wsID, ok := parsePrefixedPositiveInt(parts[0], 'w')
		if !ok {
			return ScopedRef{}, false
		}
		return ScopedRef{Kind: ScopedRefWorkspace, WorkspaceID: wsID}, true
	case 2:
		wsID, ok1 := parsePrefixedPositiveInt(parts[0], 'w')
		tabID, ok2 := parsePrefixedPositiveInt(parts[1], 't')
		if !ok1 || !ok2 {
			return ScopedRef{}, false
		}
		return ScopedRef{Kind: ScopedRefTab, WorkspaceID: wsID, TabID: tabID}, true
	case 3:
		wsID, ok1 := parsePrefixedPositiveInt(parts[0], 'w')
		tabID, ok2 := parsePrefixedPositiveInt(parts[1], 't')
		paneID, ok3 := parsePrefixedPositiveInt(parts[2], 'p')
		if !ok1 || !ok2 || !ok3 {
			return ScopedRef{}, false
		}
		return ScopedRef{Kind: ScopedRefPane, WorkspaceID: wsID, TabID: tabID, PaneID: paneID}, true
	default:
		return ScopedRef{}, false
	}
}
