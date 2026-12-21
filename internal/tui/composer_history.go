package tui

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"dodo/internal/clipboard"
	"dodo/internal/core"
)

const (
	maxPersistedHistory   = 500
	maxComposerUndoSteps  = 100
	maxComposerImages     = 4
	maxAttachmentImgBytes = 10 * 1024 * 1024 // 10 MiB
	undoCoalesceWindow    = 600 * time.Millisecond
)

type historyEntry struct {
	Text      string `json:"text"`
	Workspace string `json:"workspace,omitempty"`
	Timestamp int64  `json:"ts,omitempty"`
}

type composerHistoryStore struct {
	mu      sync.Mutex
	path    string
	entries []historyEntry
	writer  serializedFileWriter
}

func loadComposerHistoryStore(cfgPath string) *composerHistoryStore {
	s := &composerHistoryStore{}
	if strings.TrimSpace(cfgPath) == "" {
		return s
	}
	s.path = filepath.Join(filepath.Dir(cfgPath), "history.jsonl")
	f, err := os.Open(s.path)
	if err != nil {
		return s
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var e historyEntry
		if json.Unmarshal([]byte(line), &e) == nil && strings.TrimSpace(e.Text) != "" {
			s.entries = append(s.entries, e)
		}
	}
	if len(s.entries) > maxPersistedHistory {
		s.entries = s.entries[len(s.entries)-maxPersistedHistory:]
	}
	return s
}

func (s *composerHistoryStore) Append(wsRoot, text string) {
	s.append(wsRoot, text, false)
}

func (s *composerHistoryStore) append(wsRoot, text string, async bool) {
	if s == nil {
		return
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	wsRoot = filepath.Clean(strings.TrimSpace(wsRoot))

	s.mu.Lock()
	if n := len(s.entries); n > 0 && s.entries[n-1].Text == text && s.entries[n-1].Workspace == wsRoot {
		s.mu.Unlock()
		return
	}
	s.entries = append(s.entries, historyEntry{
		Text:      text,
		Workspace: wsRoot,
		Timestamp: time.Now().Unix(),
	})
	if len(s.entries) > maxPersistedHistory {
		s.entries = s.entries[len(s.entries)-maxPersistedHistory:]
	}
	path := s.path
	var buf strings.Builder
	if path != "" {
		for _, e := range s.entries {
			if raw, err := json.Marshal(e); err == nil {
				buf.Write(raw)
				buf.WriteByte('\n')
			}
		}
	}
	payload := []byte(buf.String())
	if async && path != "" && len(payload) > 0 {
		s.writer.Write(path, payload, 0o600, true)
	}
	s.mu.Unlock()

	if !async && path != "" && len(payload) > 0 {
		s.writer.Write(path, payload, 0o600, false)
	}
}

func (s *composerHistoryStore) TextsForWorkspace(wsRoot string) []string {
	if s == nil {
		return nil
	}
	wsRoot = filepath.Clean(strings.TrimSpace(wsRoot))
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.entries))
	for _, e := range s.entries {
		if wsRoot == "" || e.Workspace == "" || e.Workspace == wsRoot {
			out = append(out, e.Text)
		}
	}
	return out
}

func historyDisplayLine(text string) string {
	return strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\n", " ↵ ")
}

type histSearchHit struct {
	text    string
	matches []int
	score   int
}

func (s *composerHistoryStore) Search(wsRoot, query string, sessionHistory []string) []histSearchHit {
	wsRoot = filepath.Clean(strings.TrimSpace(wsRoot))
	type cand struct {
		text    string
		recency int
		sameWS  bool
	}
	seen := map[string]int{}
	var all []cand
	add := func(text string, sameWS bool) {
		text = strings.TrimSpace(text)
		if text == "" {
			return
		}
		if idx, ok := seen[text]; ok {
			// Keep the newest recency & workspace match.
			all[idx].recency = len(all)
			if sameWS {
				all[idx].sameWS = true
			}
			return
		}
		seen[text] = len(all)
		all = append(all, cand{text: text, recency: len(all), sameWS: sameWS})
	}
	if s != nil {
		s.mu.Lock()
		for _, e := range s.entries {
			add(e.Text, wsRoot != "" && e.Workspace == wsRoot)
		}
		s.mu.Unlock()
	}
	for _, t := range sessionHistory {
		add(t, true)
	}

	q := strings.TrimSpace(query)
	var hits []histSearchHit
	for i := len(all) - 1; i >= 0; i-- {
		c := all[i]
		wsBonus := 0
		if c.sameWS {
			wsBonus = 25
		}
		if q == "" {
			hits = append(hits, histSearchHit{
				text:  c.text,
				score: c.recency*2 + wsBonus,
			})
			continue
		}
		singleLine := historyDisplayLine(c.text)
		if res := fuzzyScore(q, singleLine, false); res.matched {
			hits = append(hits, histSearchHit{
				text:    c.text,
				matches: res.indices,
				score:   res.score + wsBonus + min(30, c.recency/4),
			})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool {
		return hits[i].score > hits[j].score
	})
	if len(hits) > 50 {
		hits = hits[:50]
	}
	return hits
}

// --- Composer Undo/Redo ---

type composerEditKind uint8

const (
	editKindOther composerEditKind = iota
	editKindInsertChar
	editKindDeleteChar
)

type composerUndoEntry struct {
	text         string
	cursor       int
	pastedChunks []pastedTextChunk
	kind         composerEditKind
	at           time.Time
}

func (v *composerBuffer) recordUndo(kind composerEditKind) {
	now := time.Now()
	curText := string(v.input)
	if n := len(v.undoStack); n > 0 {
		last := v.undoStack[n-1]
		if last.text == curText && last.cursor == v.cursor && slices.Equal(last.pastedChunks, v.pastedChunks) {
			return
		}
		// Coalesce rapid single-character typing/backspacing into one undo step.
		if (kind == editKindInsertChar || kind == editKindDeleteChar) &&
			last.kind == kind &&
			now.Sub(last.at) <= undoCoalesceWindow {
			v.undoStack[n-1].at = now
			v.redoStack = nil
			return
		}
	}
	v.undoStack = append(v.undoStack, composerUndoEntry{
		text:         curText,
		cursor:       v.cursor,
		pastedChunks: clonePastedChunks(v.pastedChunks),
		kind:         kind,
		at:           now,
	})
	if len(v.undoStack) > maxComposerUndoSteps {
		v.undoStack = v.undoStack[len(v.undoStack)-maxComposerUndoSteps:]
	}
	v.redoStack = nil
}

func (v *composerBuffer) undo() bool {
	if len(v.undoStack) == 0 {
		return false
	}
	v.redoStack = append(v.redoStack, composerUndoEntry{
		text:         string(v.input),
		cursor:       v.cursor,
		pastedChunks: clonePastedChunks(v.pastedChunks),
	})
	top := v.undoStack[len(v.undoStack)-1]
	v.undoStack = v.undoStack[:len(v.undoStack)-1]
	v.input = []rune(top.text)
	v.cursor = min(len(v.input), max(0, top.cursor))
	v.pastedChunks = clonePastedChunks(top.pastedChunks)
	for _, ch := range v.pastedChunks {
		if ch.ID >= v.nextPasteID {
			v.nextPasteID = ch.ID + 1
		}
	}
	v.pruneOrphanedPastedChunks()
	v.histIdx = -1
	v.desiredCol = -1
	return true
}

func (v *composerBuffer) redo() bool {
	if len(v.redoStack) == 0 {
		return false
	}
	v.undoStack = append(v.undoStack, composerUndoEntry{
		text:         string(v.input),
		cursor:       v.cursor,
		pastedChunks: clonePastedChunks(v.pastedChunks),
	})
	top := v.redoStack[len(v.redoStack)-1]
	v.redoStack = v.redoStack[:len(v.redoStack)-1]
	v.input = []rune(top.text)
	v.cursor = min(len(v.input), max(0, top.cursor))
	v.pastedChunks = clonePastedChunks(top.pastedChunks)
	for _, ch := range v.pastedChunks {
		if ch.ID >= v.nextPasteID {
			v.nextPasteID = ch.ID + 1
		}
	}
	v.pruneOrphanedPastedChunks()
	v.histIdx = -1
	v.desiredCol = -1
	return true
}

// --- Dragged File / Image Path Attachments ---

type composerAttachment struct {
	Path     string
	Label    string
	MimeType string
	Data     string // base64 for image attachments
	Size     int
	IsImage  bool
	TempFile bool
}

func imageMIMEForPath(p string) string {
	switch strings.ToLower(filepath.Ext(p)) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	default:
		return ""
	}
}

func isWindowsDrivePrefix(s string) bool {
	return len(s) >= 3 &&
		((s[0] >= 'a' && s[0] <= 'z') || (s[0] >= 'A' && s[0] <= 'Z')) &&
		s[1] == ':' &&
		(s[2] == '\\' || s[2] == '/')
}

func looksLikeWindowsPath(s string) bool {
	return isWindowsDrivePrefix(s) || strings.HasPrefix(s, `\\`)
}

func parseFileURIToPathForOS(raw string, goos string) (string, bool) {
	if !strings.HasPrefix(strings.ToLower(raw), "file://") {
		return raw, true
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", false
	}
	p := u.Path
	if goos == "windows" {
		if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
			// UNC file://server/share/path -> \\server\share\path
			return `\\` + u.Host + strings.ReplaceAll(p, "/", `\`), true
		}
		// file:///C:/Users/... -> C:\Users\...
		if len(p) >= 3 && p[0] == '/' && isWindowsDrivePrefix(p[1:]) {
			p = p[1:]
		}
		return strings.ReplaceAll(p, "/", `\`), true
	}
	if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
		return "", false
	}
	if p == "" {
		return "", false
	}
	return p, true
}

func stripMatchingOuterQuotes(s string) string {
	if len(s) >= 2 {
		if (s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'') {
			return s[1 : len(s)-1]
		}
	}
	return s
}

func resolveExistingDraggedFile(tok string) (string, bool) {
	p, ok := parseFileURIToPathForOS(tok, runtime.GOOS)
	if !ok || p == "" {
		return "", false
	}
	if strings.HasPrefix(p, "~/") || (runtime.GOOS == "windows" && strings.HasPrefix(p, `~\`)) {
		if home, err := os.UserHomeDir(); err == nil {
			p = filepath.Join(home, p[2:])
		}
	}
	if !filepath.IsAbs(p) {
		return "", false
	}
	st, err := os.Stat(p)
	if err != nil || st.IsDir() || !st.Mode().IsRegular() {
		return "", false
	}
	return filepath.Clean(p), true
}

// parseDraggedPaths parses shell-escaped, quoted, unquoted Windows, or file://
// paths dropped onto the terminal via bracketed paste. Returns nil unless EVERY
// token maps to an existing regular file on disk.
func parseDraggedPaths(raw string) []string {
	s := strings.TrimSpace(raw)
	if s == "" || strings.ContainsRune(s, '\n') {
		return nil
	}
	// Fast path: handle a single unquoted or outer-quoted path directly (natively
	// supports unquoted Windows paths with spaces like C:\Users\Alice\screen shot.png).
	if p, ok := resolveExistingDraggedFile(stripMatchingOuterQuotes(s)); ok {
		return []string{p}
	}

	tokens := splitShellPathTokensForOS(s, runtime.GOOS)
	if len(tokens) == 0 || len(tokens) > 8 {
		return nil
	}
	paths := make([]string, 0, len(tokens))
	for _, tok := range tokens {
		p, ok := resolveExistingDraggedFile(tok)
		if !ok {
			return nil
		}
		paths = append(paths, p)
	}
	return paths
}

func splitShellPathTokens(s string) []string {
	return splitShellPathTokensForOS(s, runtime.GOOS)
}

func splitShellPathTokensForOS(s string, goos string) []string {
	var out []string
	var cur strings.Builder
	inSingle := false
	inDouble := false
	escaped := false

	windowsBackslash := goos == "windows"
	tokenIsWin := func(rest string) bool {
		if windowsBackslash {
			return true
		}
		if cur.Len() > 0 && looksLikeWindowsPath(cur.String()) {
			return true
		}
		return looksLikeWindowsPath(rest)
	}

	flush := func() {
		if cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
		}
	}
	for i, r := range s {
		if escaped {
			cur.WriteRune(r)
			escaped = false
			continue
		}
		if inSingle {
			if r == '\'' {
				inSingle = false
			} else {
				cur.WriteRune(r)
			}
			continue
		}
		if inDouble {
			if r == '"' {
				inDouble = false
			} else if r == '\\' && !tokenIsWin(s[i:]) {
				escaped = true
			} else {
				cur.WriteRune(r)
			}
			continue
		}
		switch r {
		case '\\':
			if tokenIsWin(s[i:]) {
				cur.WriteRune(r)
			} else {
				escaped = true
			}
		case '\'':
			inSingle = true
		case '"':
			inDouble = true
		case ' ', '\t':
			flush()
		default:
			cur.WriteRune(r)
		}
	}
	if inSingle || inDouble || escaped {
		return nil
	}
	flush()
	return out
}

func (a *App) tryAttachDraggedPaths(ws *core.Workspace, v *agentPaneView, raw string) bool {
	paths := parseDraggedPaths(raw)
	if len(paths) == 0 {
		return false
	}
	wsRoot := ""
	if ws != nil {
		wsRoot = filepath.Clean(ws.Root)
	}
	v.recordUndo(editKindOther)
	attachedImages := 0
	attachedFiles := 0

	for _, abs := range paths {
		if mime := imageMIMEForPath(abs); mime != "" {
			if err := v.attachImageFile(abs, mime, false); err != nil {
				a.Toast(err.Error())
			} else {
				attachedImages++
			}
			continue
		}
		// Text/code file inside workspace -> insert clean @relpath reference.
		if wsRoot != "" {
			if rel, err := filepath.Rel(wsRoot, abs); err == nil && rel != "" && !strings.HasPrefix(rel, "..") && !filepath.IsAbs(rel) {
				rel = filepath.ToSlash(rel)
				if v.cursor > 0 && v.input[v.cursor-1] != ' ' && v.input[v.cursor-1] != '\n' {
					v.insertText(" ")
				}
				v.insertText(mentionPath(rel) + " ")
				a.recordMRUFile(wsRoot, rel)
				attachedFiles++
				continue
			}
		}
		// External non-image file -> attach as a removable file chip.
		v.attachments = append(v.attachments, composerAttachment{
			Path:  abs,
			Label: filepath.Base(abs),
		})
		attachedFiles++
	}

	if attachedImages > 0 && attachedFiles > 0 {
		a.Toast(fmt.Sprintf("Attached %d image(s) and %d file(s)", attachedImages, attachedFiles))
	} else if attachedImages > 0 {
		a.Toast(fmt.Sprintf("Attached %d image(s)", attachedImages))
	} else if attachedFiles > 0 {
		a.Toast(fmt.Sprintf("Attached %d file path(s)", attachedFiles))
	}
	return true
}

func (v *agentPaneView) attachImageFile(path, mime string, tempFile bool) error {
	imgCount := 0
	for _, att := range v.attachments {
		if att.IsImage {
			imgCount++
		}
	}
	if imgCount >= maxComposerImages {
		return fmt.Errorf("max %d images per message", maxComposerImages)
	}
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("read image failed: %w", err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return fmt.Errorf("stat image failed: %w", err)
	}
	if st.Size() <= 0 {
		return fmt.Errorf("empty image file")
	}
	if st.Size() > maxAttachmentImgBytes {
		return fmt.Errorf("image exceeds 10 MiB limit")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxAttachmentImgBytes+1))
	if err != nil {
		return fmt.Errorf("read image failed: %w", err)
	}
	if len(data) == 0 {
		return fmt.Errorf("empty image file")
	}
	if len(data) > maxAttachmentImgBytes {
		return fmt.Errorf("image exceeds 10 MiB limit")
	}
	detected := clipboard.DetectImageMIME(data)
	if detected == "" {
		return fmt.Errorf("unsupported or invalid image file")
	}
	v.attachments = append(v.attachments, composerAttachment{
		Path:     path,
		Label:    filepath.Base(path),
		MimeType: detected,
		Data:     base64.StdEncoding.EncodeToString(data),
		Size:     len(data),
		IsImage:  true,
		TempFile: tempFile,
	})
	return nil
}

func (v *agentPaneView) attachImageBytes(data []byte, mime string) error {
	imgCount := 0
	for _, att := range v.attachments {
		if att.IsImage {
			imgCount++
		}
	}
	if imgCount >= maxComposerImages {
		return fmt.Errorf("max %d images per message", maxComposerImages)
	}
	if len(data) == 0 || len(data) > maxAttachmentImgBytes {
		return fmt.Errorf("clipboard image empty or exceeds 10 MiB")
	}
	detected := clipboard.DetectImageMIME(data)
	if detected == "" {
		return fmt.Errorf("unsupported or invalid clipboard image")
	}
	ext := ".png"
	switch detected {
	case "image/jpeg":
		ext = ".jpg"
	case "image/gif":
		ext = ".gif"
	case "image/webp":
		ext = ".webp"
	}
	label := fmt.Sprintf("image-%d%s", imgCount+1, ext)
	v.attachments = append(v.attachments, composerAttachment{
		Label:    label,
		MimeType: detected,
		Data:     base64.StdEncoding.EncodeToString(data),
		Size:     len(data),
		IsImage:  true,
	})
	return nil
}

func (v *agentPaneView) clearAttachments() {
	for _, att := range v.attachments {
		if att.TempFile && att.Path != "" {
			_ = os.Remove(att.Path)
		}
	}
	v.attachments = nil
}

func (v *agentPaneView) removeAttachment(idx int) {
	if idx < 0 || idx >= len(v.attachments) {
		return
	}
	att := v.attachments[idx]
	if att.TempFile && att.Path != "" {
		_ = os.Remove(att.Path)
	}
	v.attachments = append(v.attachments[:idx], v.attachments[idx+1:]...)
}

func (v *agentPaneView) takeCoreImageAttachments() ([]core.ImageAttachment, []string) {
	var images []core.ImageAttachment
	var extraFiles []string
	for _, att := range v.attachments {
		if att.IsImage {
			images = append(images, core.ImageAttachment{
				Path:     att.Path,
				Label:    att.Label,
				MimeType: att.MimeType,
				Data:     att.Data,
			})
		} else if att.Path != "" {
			extraFiles = append(extraFiles, att.Path)
		}
	}
	v.attachments = nil
	return images, extraFiles
}

func (a *App) liveAgentView(paneID int) (*core.Workspace, *agentPaneView) {
	if a.mgr == nil {
		return nil, nil
	}
	curWS := a.mgr.ActiveWorkspace()
	if curWS == nil {
		return nil, nil
	}
	curPane := curWS.Panes[paneID]
	if curPane == nil || curPane.Kind != core.PaneAgent {
		return nil, nil
	}
	return curWS, a.agentView(paneID)
}

func (a *App) applyClipboardPasteText(paneID int, text string) {
	curWS, av := a.liveAgentView(paneID)
	if curWS == nil || av == nil {
		return
	}
	if !a.tryAttachDraggedPaths(curWS, av, text) {
		av.recordUndo(editKindOther)
		av.insertPastedText(text)
		av.histIdx = -1
		av.desiredCol = -1
		a.refreshAgentAutocomplete(curWS, av)
	}
}

func (a *App) applyClipboardPasteImage(paneID int, data []byte, mime string) {
	curWS, av := a.liveAgentView(paneID)
	if curWS == nil || av == nil {
		return
	}
	if err := av.attachImageBytes(data, mime); err != nil {
		a.Toast(err.Error())
		return
	}
	a.Toast(fmt.Sprintf("Attached clipboard image (%d KB)", max(1, len(data)/1024)))
}

func (a *App) pasteClipboardToComposer(ws *core.Workspace, p *core.Pane, v *agentPaneView) {
	paneID := p.ID
	if a.activeClientIsSSH() {
		if text := a.clip.Internal(); text != "" {
			a.applyClipboardPasteText(paneID, text)
		} else {
			a.Toast("Clipboard is empty")
		}
		return
	}
	go func() {
		if data, mime, ok := clipboard.ReadImage(); ok {
			a.Post(func() {
				a.applyClipboardPasteImage(paneID, data, mime)
			})
			return
		}
		if text, _ := a.clip.Read(); text != "" {
			a.Post(func() {
				a.applyClipboardPasteText(paneID, text)
			})
			return
		}
		a.Post(func() {
			a.Toast("Clipboard is empty")
		})
	}()
}

func (a *App) applyGroupClipboardPasteText(paneID int, text string) {
	if a.mgr == nil {
		return
	}
	curWS := a.mgr.ActiveWorkspace()
	if curWS == nil {
		return
	}
	curPane := curWS.Panes[paneID]
	if curPane == nil || curPane.Kind != core.PaneGroup {
		return
	}
	gv := a.groupView(paneID)
	if gv.histSearchActive {
		if gv.histSearchInput.Insert(text) {
			gv.histSearchIdx = 0
			a.refreshHistorySearchFor(curWS, &gv.composerBuffer)
		}
		return
	}
	gv.recordUndo(editKindOther)
	gv.insertPastedText(text)
	gv.histIdx = -1
	gv.desiredCol = -1
	a.updateGroupAutocomplete(curWS, curPane, gv)
}

func (a *App) pasteClipboardToGroupComposer(ws *core.Workspace, p *core.Pane, v *groupPaneView) {
	paneID := p.ID
	if a.activeClientIsSSH() {
		if text := a.clip.Internal(); text != "" {
			a.applyGroupClipboardPasteText(paneID, text)
		} else {
			a.Toast("Clipboard is empty")
		}
		return
	}
	go func() {
		if text, _ := a.clip.Read(); text != "" {
			a.Post(func() {
				a.applyGroupClipboardPasteText(paneID, text)
			})
			return
		}
		a.Post(func() {
			a.Toast("Clipboard is empty")
		})
	}()
}

// --- Reverse History Search (Ctrl+R) ---

func (a *App) startHistorySearchFor(ws *core.Workspace, v *composerBuffer) {
	v.histSearchActive = true
	v.histSearchDraft = string(v.input)
	v.histSearchDraftCursor = v.cursor
	v.histSearchInput.Clear()
	v.histSearchIdx = 0
	a.refreshHistorySearchFor(ws, v)
}

func (a *App) startHistorySearch(ws *core.Workspace, v *agentPaneView) {
	v.acMode = ""
	v.acItems = nil
	a.startHistorySearchFor(ws, &v.composerBuffer)
}

func (a *App) refreshHistorySearchFor(ws *core.Workspace, v *composerBuffer) {
	wsRoot := ""
	if ws != nil {
		wsRoot = ws.Root
	}
	v.histSearchHits = a.compHistory.Search(wsRoot, v.histSearchInput.Value(), v.history)
	if v.histSearchIdx >= len(v.histSearchHits) {
		v.histSearchIdx = max(0, len(v.histSearchHits)-1)
	}
}

func (a *App) refreshHistorySearch(ws *core.Workspace, v *agentPaneView) {
	a.refreshHistorySearchFor(ws, &v.composerBuffer)
}

func (a *App) acceptHistorySearchFor(v *composerBuffer, after func()) {
	if v.histSearchIdx >= 0 && v.histSearchIdx < len(v.histSearchHits) {
		v.recordUndo(editKindOther)
		v.input = []rune(v.histSearchHits[v.histSearchIdx].text)
		v.pastedChunks = nil
		v.pruneOrphanedPastedChunks()
		v.cursor = len(v.input)
		v.histIdx = -1
		v.desiredCol = -1
	}
	v.histSearchActive = false
	v.histSearchHits = nil
	v.histSearchRect = core.Rect{}
	if after != nil {
		after()
	}
}

func (a *App) acceptHistorySearch(ws *core.Workspace, v *agentPaneView) {
	a.acceptHistorySearchFor(&v.composerBuffer, func() {
		a.refreshAgentAutocomplete(ws, v)
	})
}

func (a *App) cancelHistorySearchFor(v *composerBuffer) {
	v.input = []rune(v.histSearchDraft)
	v.cursor = min(len(v.input), max(0, v.histSearchDraftCursor))
	v.histSearchActive = false
	v.histSearchHits = nil
	v.histSearchRect = core.Rect{}
}

func (a *App) cancelHistorySearch(v *agentPaneView) {
	a.cancelHistorySearchFor(&v.composerBuffer)
}

func (a *App) drawAgentHistorySearch(compRect core.Rect, ws *core.Workspace, v *agentPaneView) {
	a.drawComposerHistorySearch(1, compRect, &v.composerBuffer, func() {
		a.acceptHistorySearch(ws, v)
	})
}

func (a *App) drawComposerHistorySearch(minY int, compRect core.Rect, v *composerBuffer, onAccept func()) {
	v.histSearchRect = core.Rect{}
	topBound := max(1, minY)
	maxRows := min(5, compRect.Y-topBound-3)
	if maxRows <= 0 {
		return
	}
	rows := min(maxRows, max(1, len(v.histSearchHits)))
	popW := min(compRect.W-2, 72)
	popH := rows + 3 // frame(2) + search input(1) + hits(rows)
	popY := max(topBound, compRect.Y-popH)
	popR := core.Rect{X: compRect.X + 1, Y: popY, W: popW, H: popH}
	v.histSearchRect = popR

	a.fill(popR, a.styles.Raised)
	badge := "Enter insert · Esc cancel"
	if len(v.histSearchHits) > 0 {
		badge = fmt.Sprintf("%d/%d · Enter insert", v.histSearchIdx+1, len(v.histSearchHits))
	}
	inner := a.drawPaneFrame(popR, "History Search (Ctrl+R)", badge, a.styles.Muted, true, 0)
	if inner.W <= 2 || inner.H < 2 {
		return
	}

	// Search input line
	inR := core.Rect{X: inner.X, Y: inner.Y, W: inner.W, H: 1}
	a.fill(inR, a.styles.Surface)
	pw := a.put(inR.X+1, inR.Y, max(0, inR.W-2), "r> ", a.styles.Surface.Foreground(a.palette.Accent).Bold(true))
	cx := v.histSearchInput.Render(
		a,
		inR.X+1+pw, inR.Y, max(0, inR.W-2-pw),
		a.styles.Surface.Foreground(a.palette.FG),
		a.styles.Surface.Foreground(a.palette.Muted),
		"Type to fuzzy-search past prompts…",
		false,
	)
	if a.screen != nil && a.modal == nil {
		a.screen.ShowCursor(cx, inR.Y)
	}

	if len(v.histSearchHits) == 0 {
		a.put(inner.X+1, inner.Y+1, max(0, inner.W-2), "No matching history", a.styles.Muted)
		return
	}
	start := max(0, v.histSearchIdx-rows+1)
	for i := 0; i < rows && start+i < len(v.histSearchHits); i++ {
		idx := start + i
		hit := v.histSearchHits[idx]
		st := a.styles.Raised
		if idx == v.histSearchIdx {
			st = a.styles.Selection.Bold(true)
			a.fill(core.Rect{X: inner.X, Y: inner.Y + 1 + i, W: inner.W, H: 1}, st)
		}
		singleLine := historyDisplayLine(hit.text)
		hiSt := st.Foreground(a.palette.Accent).Bold(true)
		a.putHighlighted(inner.X+1, inner.Y+1+i, max(0, inner.W-2), singleLine, hit.matches, st, hiSt)
		itemIdx := idx
		a.registerClick(core.Rect{X: inner.X, Y: inner.Y + 1 + i, W: inner.W, H: 1}, func() {
			v.histSearchIdx = itemIdx
			if onAccept != nil {
				onAccept()
			}
		})
	}
}
