package harness

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"dodo/internal/agent/llm"
)

const (
	searchSidecarFileName   = ".search-index.json"
	searchSidecarVersion    = 1
	maxIndexedEntryChars    = 8192
	maxIndexedEntriesPerSes = 400
)

// SessionSearchOptions configures full-text search across persisted Native Agent sessions.
type SessionSearchOptions struct {
	BaseDir       string
	WorkspaceKey  string
	AllWorkspaces bool
	Query         string
	Regex         bool
	Role          string // "", "user", "assistant", "tool", "thinking"
	Since         time.Time
	Limit         int
}

// SessionSearchHit represents one matching saved session with its best snippet.
type SessionSearchHit struct {
	SessionID     string    `json:"sessionId"`
	WorkspaceHash string    `json:"workspaceHash,omitempty"`
	Title         string    `json:"title"`
	Model         string    `json:"model,omitempty"`
	Mode          string    `json:"mode,omitempty"`
	MatchedRole   string    `json:"matchedRole,omitempty"`
	MatchedTool   string    `json:"matchedTool,omitempty"`
	Snippet       string    `json:"snippet"`
	MatchCount    int       `json:"matchCount"`
	Timestamp     time.Time `json:"timestamp,omitempty"`
	UpdatedAt     time.Time `json:"updatedAt,omitempty"`
	Score         int       `json:"score"`
	Source        string    `json:"source"` // "native"
}

type indexedSearchEntry struct {
	Role      string    `json:"role"`
	Tool      string    `json:"tool,omitempty"`
	Text      string    `json:"text"`
	Timestamp time.Time `json:"timestamp,omitempty"`
}

type indexedSessionDoc struct {
	ModTimeUnixNano int64                `json:"modTimeUnixNano"`
	Size            int64                `json:"size"`
	Title           string               `json:"title,omitempty"`
	Model           string               `json:"model,omitempty"`
	Mode            string               `json:"mode,omitempty"`
	UpdatedAt       time.Time            `json:"updatedAt,omitempty"`
	Entries         []indexedSearchEntry `json:"entries,omitempty"`
}

type searchSidecarCache struct {
	Version  int                          `json:"version"`
	Sessions map[string]indexedSessionDoc `json:"sessions"`
}

type sessionMatcher struct {
	re        *regexp.Regexp
	terms     []string
	rawLower  string
	wantRole  string
	sinceTime time.Time
}

func compileSessionMatcher(opts SessionSearchOptions) (*sessionMatcher, error) {
	q := strings.TrimSpace(opts.Query)
	if q == "" {
		return nil, fmt.Errorf("search query is required")
	}
	m := &sessionMatcher{
		rawLower:  strings.ToLower(q),
		wantRole:  strings.ToLower(strings.TrimSpace(opts.Role)),
		sinceTime: opts.Since,
	}
	if opts.Regex {
		re, err := regexp.Compile(q)
		if err != nil {
			return nil, fmt.Errorf("invalid search regex: %w", err)
		}
		m.re = re
	} else {
		for _, tok := range strings.Fields(m.rawLower) {
			if tok != "" {
				m.terms = append(m.terms, tok)
			}
		}
		if len(m.terms) == 0 {
			return nil, fmt.Errorf("search query is required")
		}
	}
	return m, nil
}

func (m *sessionMatcher) matchText(text string) (matched bool, count int, firstIdx int, matchLen int) {
	if text == "" {
		return false, 0, -1, 0
	}
	if m.re != nil {
		locs := m.re.FindAllStringIndex(text, 20)
		if len(locs) == 0 {
			return false, 0, -1, 0
		}
		return true, len(locs), locs[0][0], locs[0][1] - locs[0][0]
	}
	low := strings.ToLower(text)
	// Fast exact phrase match check first.
	if idx := strings.Index(low, m.rawLower); idx >= 0 {
		return true, strings.Count(low, m.rawLower), idx, len(m.rawLower)
	}
	if len(m.terms) <= 1 {
		return false, 0, -1, 0
	}
	// Multi-term AND match within the same text entry.
	earliest := -1
	earliestLen := 0
	total := 0
	for _, term := range m.terms {
		idx := strings.Index(low, term)
		if idx < 0 {
			return false, 0, -1, 0
		}
		total += strings.Count(low, term)
		if earliest < 0 || idx < earliest {
			earliest = idx
			earliestLen = len(term)
		}
	}
	return true, total, earliest, earliestLen
}

// SearchSessions performs fast, pure-Go full-text search across saved Native
// Agent JSONL sessions, maintaining an incremental per-workspace mtime sidecar
// index to keep repeated queries responsive without CGO.
func SearchSessions(opts SessionSearchOptions) ([]SessionSearchHit, error) {
	matcher, err := compileSessionMatcher(opts)
	if err != nil {
		return nil, err
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = 30
	}
	baseDir := defaultSessionBaseDir(opts.BaseDir)

	var wsDirs []struct {
		hash string
		dir  string
	}
	if opts.AllWorkspaces || strings.TrimSpace(opts.WorkspaceKey) == "" {
		entries, err := os.ReadDir(baseDir)
		if os.IsNotExist(err) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			if e.IsDir() {
				wsDirs = append(wsDirs, struct {
					hash string
					dir  string
				}{hash: e.Name(), dir: filepath.Join(baseDir, e.Name())})
			}
		}
	} else {
		h := hashShort(opts.WorkspaceKey)
		wsDirs = append(wsDirs, struct {
			hash string
			dir  string
		}{hash: h, dir: filepath.Join(baseDir, h)})
	}

	var hits []SessionSearchHit
	for _, wd := range wsDirs {
		wsHits, err := searchWorkspaceSessionDir(wd.dir, wd.hash, matcher)
		if err != nil {
			continue
		}
		hits = append(hits, wsHits...)
	}

	sort.Slice(hits, func(i, j int) bool {
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		return hits[i].UpdatedAt.After(hits[j].UpdatedAt)
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	return hits, nil
}

func searchWorkspaceSessionDir(dir, wsHash string, matcher *sessionMatcher) ([]SessionSearchHit, error) {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	cachePath := filepath.Join(dir, searchSidecarFileName)
	cache := loadSearchSidecar(cachePath)
	dirty := false
	present := make(map[string]bool, len(entries))

	var hits []SessionSearchHit
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		sid := strings.TrimSuffix(e.Name(), ".jsonl")
		if !ValidSessionID(sid) {
			continue
		}
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		present[e.Name()] = true

		doc, ok := cache.Sessions[e.Name()]
		if !ok || doc.ModTimeUnixNano != info.ModTime().UnixNano() || doc.Size != info.Size() {
			parsed, perr := parseSessionForSearch(filepath.Join(dir, e.Name()), sid, info)
			if perr != nil {
				continue
			}
			doc = parsed
			cache.Sessions[e.Name()] = doc
			dirty = true
		}

		if !matcher.sinceTime.IsZero() && !doc.UpdatedAt.IsZero() && doc.UpdatedAt.Before(matcher.sinceTime) {
			continue
		}

		if hit, matched := scoreIndexedSessionDoc(sid, wsHash, doc, matcher); matched {
			hits = append(hits, hit)
		}
	}

	for name := range cache.Sessions {
		if !present[name] {
			delete(cache.Sessions, name)
			dirty = true
		}
	}
	if dirty {
		saveSearchSidecar(cachePath, cache)
	}
	return hits, nil
}

func scoreIndexedSessionDoc(sid, wsHash string, doc indexedSessionDoc, matcher *sessionMatcher) (SessionSearchHit, bool) {
	totalMatches := 0
	score := 0
	bestSnippet := ""
	bestRole := ""
	bestTool := ""
	var bestTS time.Time

	// Title match (when no role filter restricts strictly to tool/thinking).
	if matcher.wantRole == "" && doc.Title != "" {
		if ok, cnt, idx, mlen := matcher.matchText(doc.Title); ok {
			totalMatches += cnt
			score += 60 + cnt*10
			bestSnippet = buildCenteredSnippet(doc.Title, idx, mlen, 140)
			bestRole = "title"
			bestTS = doc.UpdatedAt
		}
	}

	for _, ent := range doc.Entries {
		if matcher.wantRole != "" && !strings.EqualFold(ent.Role, matcher.wantRole) {
			continue
		}
		if ok, cnt, idx, mlen := matcher.matchText(ent.Text); ok {
			totalMatches += cnt
			score += 20 + min(cnt, 10)*5
			if bestSnippet == "" || bestRole == "title" {
				bestSnippet = buildCenteredSnippet(ent.Text, idx, mlen, 160)
				bestRole = ent.Role
				bestTool = ent.Tool
				bestTS = ent.Timestamp
			}
		}
	}

	if totalMatches == 0 {
		return SessionSearchHit{}, false
	}

	// Mild recency boost (up to +30 for sessions updated within the last 30 days).
	if !doc.UpdatedAt.IsZero() {
		ageDays := int(time.Since(doc.UpdatedAt).Hours() / 24)
		if ageDays < 0 {
			ageDays = 0
		}
		if ageDays < 30 {
			score += 30 - ageDays
		}
	}
	title := doc.Title
	if title == "" {
		title = sid
	}
	return SessionSearchHit{
		SessionID:     sid,
		WorkspaceHash: wsHash,
		Title:         title,
		Model:         doc.Model,
		Mode:          doc.Mode,
		MatchedRole:   bestRole,
		MatchedTool:   bestTool,
		Snippet:       bestSnippet,
		MatchCount:    totalMatches,
		Timestamp:     bestTS,
		UpdatedAt:     doc.UpdatedAt,
		Score:         score,
		Source:        "native",
	}, true
}

func parseSessionForSearch(path, sid string, info os.FileInfo) (indexedSessionDoc, error) {
	f, err := os.Open(path)
	if err != nil {
		return indexedSessionDoc{}, err
	}
	defer f.Close()

	doc := indexedSessionDoc{
		ModTimeUnixNano: info.ModTime().UnixNano(),
		Size:            info.Size(),
		UpdatedAt:       info.ModTime(),
	}

	var firstUserText string
	var customTitle string
	reader := bufio.NewReaderSize(f, 64*1024)
	for {
		line, rerr := reader.ReadBytes('\n')
		if len(line) > 0 {
			var n SessionNode
			if json.Unmarshal(line, &n) == nil && n.ID != "" {
				if !n.Timestamp.IsZero() && n.Timestamp.After(doc.UpdatedAt) {
					doc.UpdatedAt = n.Timestamp
				}
				if n.Model != "" {
					doc.Model = n.Model
				}
				if n.Mode != "" {
					doc.Mode = n.Mode
				}
				if n.Kind == NodeMeta && n.MetaKind == "title" && strings.TrimSpace(n.Label) != "" {
					customTitle = strings.TrimSpace(n.Label)
				}
				if n.Kind == NodeCompaction && strings.TrimSpace(n.Summary) != "" && len(doc.Entries) < maxIndexedEntriesPerSes {
					doc.Entries = append(doc.Entries, indexedSearchEntry{
						Role:      "assistant",
						Text:      truncateSearchText(n.Summary, maxIndexedEntryChars),
						Timestamp: n.Timestamp,
					})
				}
				if n.Kind == NodeMessage && n.Message != nil {
					extractMessageSearchEntries(n.Message, n.Timestamp, &firstUserText, &doc.Entries)
				}
			}
		}
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			return doc, rerr
		}
	}

	if customTitle != "" {
		doc.Title = customTitle
	} else if firstUserText != "" {
		doc.Title = firstLineTrunc(firstUserText, 80)
	} else {
		doc.Title = sid
	}
	return doc, nil
}

func extractMessageSearchEntries(msg *llm.Message, ts time.Time, firstUserText *string, out *[]indexedSearchEntry) {
	if msg == nil || len(*out) >= maxIndexedEntriesPerSes {
		return
	}
	role := strings.ToLower(strings.TrimSpace(string(msg.Role)))
	for _, part := range msg.Parts {
		if len(*out) >= maxIndexedEntriesPerSes {
			return
		}
		switch part.Type {
		case "image", "redacted_thinking":
			// Skip binary / encrypted blobs.
			continue
		case "thinking":
			t := strings.TrimSpace(part.Text)
			if t != "" {
				*out = append(*out, indexedSearchEntry{
					Role:      "thinking",
					Text:      truncateSearchText(t, maxIndexedEntryChars),
					Timestamp: ts,
				})
			}
		case "tool_use":
			var b strings.Builder
			if part.ToolName != "" {
				b.WriteString(part.ToolName)
				b.WriteByte(' ')
			}
			if len(part.Input) > 0 {
				b.Write(part.Input)
			}
			t := strings.TrimSpace(b.String())
			if t != "" {
				*out = append(*out, indexedSearchEntry{
					Role:      "tool",
					Tool:      part.ToolName,
					Text:      truncateSearchText(t, maxIndexedEntryChars),
					Timestamp: ts,
				})
			}
		case "tool_result":
			t := strings.TrimSpace(part.Text)
			if t != "" {
				*out = append(*out, indexedSearchEntry{
					Role:      "tool",
					Tool:      part.ToolName,
					Text:      truncateSearchText(t, maxIndexedEntryChars),
					Timestamp: ts,
				})
			}
		default: // "text" or empty
			t := strings.TrimSpace(part.Text)
			if t == "" {
				continue
			}
			if role == "user" && *firstUserText == "" {
				*firstUserText = t
			}
			entryRole := role
			if entryRole == "" {
				entryRole = "assistant"
			}
			*out = append(*out, indexedSearchEntry{
				Role:      entryRole,
				Text:      truncateSearchText(t, maxIndexedEntryChars),
				Timestamp: ts,
			})
		}
	}
}

func truncateSearchText(s string, maxChars int) string {
	s = strings.TrimSpace(s)
	if len(s) <= maxChars {
		return s
	}
	return strings.ToValidUTF8(s[:maxChars], "")
}

func firstLineTrunc(s string, maxChars int) string {
	s = strings.TrimSpace(s)
	if nl := strings.IndexByte(s, '\n'); nl >= 0 {
		s = strings.TrimSpace(s[:nl])
	}
	if len(s) > maxChars {
		return strings.ToValidUTF8(s[:maxChars], "") + "…"
	}
	return s
}

func flattenAndMapOffset(text string, rawIdx int) (string, int) {
	if rawIdx < 0 {
		rawIdx = 0
	}
	var b strings.Builder
	b.Grow(len(text))
	flatIdx := -1
	inSpace := true
	for i, r := range text {
		if flatIdx < 0 && i >= rawIdx {
			flatIdx = b.Len()
		}
		if unicode.IsSpace(r) {
			if !inSpace {
				b.WriteByte(' ')
				inSpace = true
			}
			continue
		}
		inSpace = false
		b.WriteRune(r)
	}
	flat := strings.TrimRight(b.String(), " ")
	if flatIdx < 0 || flatIdx > len(flat) {
		flatIdx = len(flat)
	}
	return flat, flatIdx
}

func buildCenteredSnippet(text string, idx, matchLen, maxLen int) string {
	flat, flatIdx := flattenAndMapOffset(text, idx)
	if len(flat) <= maxLen {
		return flat
	}
	if matchLen <= 0 {
		matchLen = 1
	}
	half := (maxLen - matchLen) / 2
	if half < 20 {
		half = 20
	}
	start := flatIdx - half
	if start < 0 {
		start = 0
	}
	end := start + maxLen
	if end > len(flat) {
		end = len(flat)
		start = max(0, end-maxLen)
	}
	snippet := strings.ToValidUTF8(flat[start:end], "")
	if start > 0 {
		snippet = "…" + strings.TrimSpace(snippet)
	}
	if end < len(flat) {
		snippet = strings.TrimSpace(snippet) + "…"
	}
	return snippet
}

func loadSearchSidecar(path string) searchSidecarCache {
	empty := searchSidecarCache{
		Version:  searchSidecarVersion,
		Sessions: map[string]indexedSessionDoc{},
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return empty
	}
	var c searchSidecarCache
	if err := json.Unmarshal(data, &c); err != nil || c.Version != searchSidecarVersion || c.Sessions == nil {
		return empty
	}
	return c
}

func saveSearchSidecar(path string, cache searchSidecarCache) {
	data, err := json.Marshal(cache)
	if err != nil {
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".search-index-*.tmp")
	if err != nil {
		return
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return
	}
	_ = tmp.Chmod(0o600)
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
	}
}
