package tools

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"dodo/internal/acp"
	"dodo/internal/agent"
	"dodo/internal/agent/llm"
	"dodo/internal/workspace"
)

const (
	defaultReadLimit  = 2000
	maxLineChars      = 2000
	readMaxBytes      = 64 * 1024
	maxReadImageBytes = 5 * 1024 * 1024
	editContextLines  = 3
	editSnippetMax    = 30
)

// ReadTracker remembers the on-disk hash of every file the model has Read (or
// written) in a session, so Edit/Write can refuse blind or stale overwrites.
// A nil tracker disables the read-before-write check.
type ReadTracker struct {
	mu    sync.Mutex
	files map[string]readVersion
}
type readVersion struct {
	hash     [32]byte
	encoding string
}

func NewReadTracker() *ReadTracker { return &ReadTracker{files: make(map[string]readVersion)} }
func (r *ReadTracker) set(path string, h [32]byte, encoding string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.files[path] = readVersion{hash: h, encoding: encoding}
	r.mu.Unlock()
}
func (r *ReadTracker) encoding(path string) string {
	if r == nil {
		return ""
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.files[path].encoding
}

// check returns a model-facing error when path was never read or changed since.
func (r *ReadTracker) check(path, rel string, disk [32]byte) string {
	if r == nil {
		return ""
	}
	r.mu.Lock()
	v, ok := r.files[path]
	r.mu.Unlock()
	if !ok {
		return fmt.Sprintf("%s has not been read yet. Read it first, then retry.", rel)
	}
	if v.hash != disk {
		return fmt.Sprintf("FILE_CHANGED: %s changed on disk since you last read it. Read it again, then retry.", rel)
	}
	return ""
}

// --- Read ---

type ReadTool struct{}

func (ReadTool) Name() string   { return "Read" }
func (ReadTool) Kind() string   { return "read" }
func (ReadTool) ReadOnly() bool { return true }
func (ReadTool) Description() string {
	return "Read a text file or workspace image (PNG, JPEG, WebP, GIF). Text output lines are prefixed with their 1-based line number and a tab. Use offset/limit or around/context to read targeted ranges of large files."
}
func (ReadTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"file_path":{"type":"string","description":"Absolute or workspace-relative path"},"encoding":{"type":"string","description":"auto, utf8, utf16le, utf16be, gbk or gb18030"},"around":{"type":"string","description":"Locate a literal string"},"context":{"type":"integer","minimum":0,"maximum":100},"offset":{"type":"integer","description":"1-based line to start from"},"limit":{"type":"integer","description":"Max lines (default 2000)"}},"required":["file_path"]}`)
}

func (ReadTool) Execute(ctx context.Context, ec *ExecContext, raw json.RawMessage) ToolOutput {
	var in readArgs
	if err := json.Unmarshal(raw, &in); err != nil || strings.TrimSpace(in.FilePath) == "" {
		return ToolOutput{IsError: true, Text: `Read requires "file_path".`}
	}
	if spill, ok := scratchSpillPath(ec.ScratchDir, in.FilePath); ok {
		return readSpillFile(ctx, in, spill)
	}
	resolved, rel, errOut := resolveForRead(ctx, ec, in.FilePath, "Read")
	if errOut != nil {
		return *errOut
	}
	if isSupportedImageExt(resolved) {
		return readImageFile(ec, resolved, rel)
	}
	return readPage(ctx, ec, in, resolved, rel)
}

func readSpillFile(ctx context.Context, in readArgs, spill string) ToolOutput {
	base := filepath.Base(spill)
	st, err := os.Stat(spill)
	if err != nil {
		return ToolOutput{IsError: true, Text: fmt.Sprintf("Read %s failed: %v", spill, err)}
	}
	if st.Size() > acp.MaxReadFileBytes {
		if in.Around != "" {
			return ToolOutput{IsError: true, Text: "FILE_TOO_LARGE: use Grep(path=<spill>) then Read with offset/limit."}
		}
		return largePage(ctx, in, spill, base, true)
	}
	data, err := os.ReadFile(spill)
	if err != nil {
		return ToolOutput{IsError: true, Text: fmt.Sprintf("Read %s failed: %v", spill, err)}
	}
	text := strings.ReplaceAll(strings.ToValidUTF8(string(data), "\uFFFD"), "\r\n", "\n")
	if in.Around != "" {
		around := strings.ReplaceAll(in.Around, "\r\n", "\n")
		count := strings.Count(text, around)
		if count != 1 {
			return ToolOutput{IsError: true, Text: fmt.Sprintf("around matched %d times (lines %s); narrow it or use Grep/offset", count, matchLines(text, around, 10))}
		}
		n := 10
		if in.Context != nil {
			n = max(0, min(100, *in.Context))
		}
		line := 1 + strings.Count(text[:strings.Index(text, around)], "\n")
		in.Offset = max(1, line-n)
		in.Limit = line + n - in.Offset + 1 + strings.Count(around, "\n")
	}
	body, _ := formatLines(text, in.Offset, in.Limit)
	return ToolOutput{Title: "Read " + base, Text: body}
}

func readPage(ctx context.Context, ec *ExecContext, in readArgs, resolved, rel string) ToolOutput {
	dt, err := agent.ReadDiskTextAs(ec.Host, resolved, in.Encoding)
	if errors.Is(err, acp.ErrFileTooLarge) && !ec.Host.IsRemote() && (in.Offset > 0 || in.Limit > 0) {
		return largePage(ctx, in, resolved, rel, false)
	}
	if err == nil && !dt.Exists {
		err = os.ErrNotExist
	}
	if err != nil {
		return fileFailure("Read "+rel, err)
	}
	if in.Around != "" {
		in.Around = strings.ReplaceAll(in.Around, "\r\n", "\n")
		count := strings.Count(dt.Text, in.Around)
		if count != 1 {
			if count == 0 {
				return ToolOutput{IsError: true, Text: "around matched 0 times; narrow it or use offset"}
			}
			return ToolOutput{IsError: true, Text: fmt.Sprintf("around matched %d times (lines %s); narrow it or use offset", count, matchLines(dt.Text, in.Around, 10))}
		}
		n := 10
		if in.Context != nil {
			n = max(0, min(100, *in.Context))
		}
		line := 1 + strings.Count(dt.Text[:strings.Index(dt.Text, in.Around)], "\n")
		in.Offset = max(1, line-n)
		in.Limit = line + n - in.Offset + 1 + strings.Count(strings.TrimSuffix(in.Around, "\n"), "\n")
	}
	ec.Reads.set(resolved, dt.Hash, dt.Format.Encoding)
	body, start := formatLines(dt.Text, in.Offset, in.Limit)
	if dt.Format.Encoding != "utf8" || dt.Format.Newline != "lf" {
		body = fmt.Sprintf("[%s | %s]\n%s", dt.Format.Encoding, dt.Format.Newline, body)
	}
	return ToolOutput{
		Title:     "Read " + rel,
		Text:      body,
		Locations: []acp.ToolCallLocation{{Path: resolved, Line: &start}},
	}
}

func isSupportedImageExt(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif":
		return true
	default:
		return false
	}
}

func readImageFile(ec *ExecContext, resolved, rel string) ToolOutput {
	raw, err := agent.ReadDiskBytes(ec.Host, resolved, maxReadImageBytes)
	if err == nil && !raw.Exists {
		err = os.ErrNotExist
	}
	if err != nil {
		if errors.Is(err, acp.ErrFileTooLarge) {
			return ToolOutput{
				IsError: true,
				Title:   "Read " + rel,
				Text:    fmt.Sprintf("Read %s failed: image exceeds %d MiB limit.", rel, maxReadImageBytes/(1024*1024)),
			}
		}
		return ToolOutput{IsError: true, Title: "Read " + rel, Text: fmt.Sprintf("Read %s failed: %v", rel, err)}
	}
	mime, ok := detectSupportedImageMIME(raw.Data)
	if !ok {
		return ToolOutput{
			IsError: true,
			Title:   "Read " + rel,
			Text:    fmt.Sprintf("Read %s failed: file does not match a valid PNG, JPEG, WebP, or GIF image signature.", rel),
		}
	}
	w, h, hasDims := decodeImageDimensions(raw.Data, mime)
	summary := fmt.Sprintf("Image %s (%s, %d bytes)", rel, mime, len(raw.Data))
	if hasDims {
		summary = fmt.Sprintf("Image %s (%s, %dx%d, %d bytes)", rel, mime, w, h, len(raw.Data))
	}
	return ToolOutput{
		Title: "Read " + rel,
		Text:  summary,
		Images: []llm.ContentPart{{
			Type:     "image",
			MimeType: mime,
			Data:     base64.StdEncoding.EncodeToString(raw.Data),
		}},
		Locations: []acp.ToolCallLocation{{Path: resolved}},
	}
}

func detectSupportedImageMIME(data []byte) (string, bool) {
	if len(data) == 0 {
		return "", false
	}
	mime := http.DetectContentType(data)
	switch mime {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return mime, true
	default:
		return "", false
	}
}

func decodeImageDimensions(data []byte, mime string) (int, int, bool) {
	if mime == "image/webp" {
		return parseWebPDimensions(data)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return 0, 0, false
	}
	return cfg.Width, cfg.Height, true
}

func parseWebPDimensions(data []byte) (int, int, bool) {
	// RIFF....WEBP<chunk-4><size-4><payload...>
	if len(data) < 30 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WEBP" {
		return 0, 0, false
	}
	chunk := string(data[12:16])
	switch chunk {
	case "VP8X":
		w := 1 + (int(data[24]) | int(data[25])<<8 | int(data[26])<<16)
		h := 1 + (int(data[27]) | int(data[28])<<8 | int(data[29])<<16)
		return w, h, w > 0 && h > 0
	case "VP8 ":
		if data[23] != 0x9d || data[24] != 0x01 || data[25] != 0x2a {
			return 0, 0, false
		}
		w := int(binary.LittleEndian.Uint16(data[26:28]) & 0x3fff)
		h := int(binary.LittleEndian.Uint16(data[28:30]) & 0x3fff)
		return w, h, w > 0 && h > 0
	case "VP8L":
		if data[20] != 0x2f {
			return 0, 0, false
		}
		bits := binary.LittleEndian.Uint32(data[21:25])
		w := int(bits&0x3fff) + 1
		h := int((bits>>14)&0x3fff) + 1
		return w, h, w > 0 && h > 0
	}
	return 0, 0, false
}

// canAccessOutsideWorkspace reports whether the current execution context is in
// bypass mode on a writable workspace, where external paths can be resolved.
func canAccessOutsideWorkspace(ec *ExecContext) bool {
	return ec != nil && ec.BypassPermissions && ec.Host != nil && !ec.Host.ReadOnly()
}

// Only policy errors halt the turn. Invalid input and ordinary filesystem
// failures remain recoverable by the model.
func pathPolicyMetadata(err error) map[string]any {
	if errors.Is(err, acp.ErrPathOutsideWorkspace) || errors.Is(err, acp.ErrProtectedPath) {
		return map[string]any{"permissionDenied": true}
	}
	return nil
}

// resolveForRead resolves path access and applies sensitive-file checks without
// reading file contents yet.
func resolveForRead(ctx context.Context, ec *ExecContext, path, verb string) (string, string, *ToolOutput) {
	resolved, err := ec.Host.PathGuard().ResolveRead(ctx, ec.Host.WorkspaceRoot(), path)
	rel := ""
	outside := false
	if err != nil && errors.Is(err, acp.ErrPathOutsideWorkspace) {
		if ec != nil && !ec.Host.IsRemote() && len(ec.AllowedReadRoots) > 0 {
			if altResolved, altRel, ok := resolveAllowedReadRoot(ec.AllowedReadRoots, path, false); ok {
				resolved = altResolved
				rel = altRel
				err = nil
			}
		}
	}
	if err != nil && errors.Is(err, acp.ErrPathOutsideWorkspace) && canAccessOutsideWorkspace(ec) {
		extResolved, isOut, extErr := ec.Host.PathGuard().ResolveReadExternal(ctx, ec.Host.WorkspaceRoot(), path)
		if extErr == nil {
			resolved = extResolved
			outside = isOut
			err = nil
		}
	}
	if err != nil {
		return "", "", &ToolOutput{IsError: true, Metadata: pathPolicyMetadata(err), Text: fmt.Sprintf("%s denied: %v", verb, err)}
	}
	if outside {
		rel = resolved
	}
	if rel == "" {
		rel = relDisplay(displayRoot(ctx, ec), resolved, ec.Host.IsRemote())
	}
	if denied := checkSensitiveRead(ctx, ec, resolved, rel); denied != nil {
		return "", "", denied
	}
	return resolved, rel, nil
}

// openForRead checks workspace access without granting read-before-write
// credit. Only Read should mark the returned disk hash as seen.
func openForRead(ctx context.Context, ec *ExecContext, path, verb string) (string, string, agent.DiskText, *ToolOutput) {
	resolved, rel, errOut := resolveForRead(ctx, ec, path, verb)
	if errOut != nil {
		return "", "", agent.DiskText{}, errOut
	}
	dt, err := agent.ReadDiskTextAs(ec.Host, resolved, ec.Reads.encoding(resolved))
	if err == nil && !dt.Exists {
		err = os.ErrNotExist
	}
	if err != nil {
		return "", "", agent.DiskText{}, &ToolOutput{IsError: true, Title: verb + " " + rel, Text: fmt.Sprintf("%s %s failed: %v", verb, rel, err)}
	}
	return resolved, rel, dt, nil
}

// formatLines renders `%6d\t<line>` for a window of text, bounded by line count
// and readMaxBytes, and appends a paging hint when the window is cut short.
func formatLines(text string, offset, limit int) (string, int) {
	if offset <= 0 {
		offset = 1
	}
	if limit <= 0 || limit > defaultReadLimit {
		limit = defaultReadLimit
	}
	if text == "" {
		return "(empty file)", offset
	}
	return renderLines(text, offset, limit, true), offset
}

// renderLines walks only as far as the requested window. Count remaining
// newlines for Read's paging hint, but skip that scan for Edit snippets.
func renderLines(text string, offset, limit int, paging bool) string {
	var sb strings.Builder
	var digits [20]byte
	end := 0
	for text != "" && end < offset-1 {
		_, text, _ = strings.Cut(text, "\n")
		end++
	}
	if text == "" {
		return fmt.Sprintf("(offset %d is past end of file; file has %d lines)", offset, end)
	}
	for text != "" && limit > 0 {
		line, rest, _ := strings.Cut(text, "\n")
		suffix := ""
		if len(line) > maxLineChars {
			line = validUTF8Prefix(line, maxLineChars)
			suffix = "…"
		}
		num := strconv.AppendInt(digits[:0], int64(end+1), 10)
		pad := max(0, 6-len(num))
		if sb.Len()+pad+len(num)+2+len(line)+len(suffix) > readMaxBytes {
			break
		}
		sb.WriteString("      "[:pad])
		sb.Write(num)
		sb.WriteByte('\t')
		sb.WriteString(line)
		sb.WriteString(suffix)
		sb.WriteByte('\n')
		text = rest
		end++
		limit--
	}
	if paging && text != "" {
		total := end + strings.Count(strings.TrimSuffix(text, "\n"), "\n") + 1
		fmt.Fprintf(&sb, "\n(showing lines %d-%d of %d; continue with offset=%d)", offset, end, total, end+1)
	}
	return sb.String()
}

// --- Edit ---

type EditTool struct{}

func (EditTool) Name() string   { return "Edit" }
func (EditTool) Kind() string   { return "edit" }
func (EditTool) ReadOnly() bool { return false }
func (EditTool) Description() string {
	return "Replace an exact string in a file. The file must have been Read first. old_string must match exactly (including indentation) and be unique unless replace_all is true."
}
func (EditTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"file_path":{"type":"string"},"expected_hash":{"type":"string"},"old_string":{"type":"string","description":"Exact text to replace"},"new_string":{"type":"string","description":"Replacement text"},"replace_all":{"type":"boolean","description":"Replace every occurrence (default false)"}},"required":["file_path","old_string","new_string"]}`)
}

type replacement struct {
	OldString  string  `json:"old_string"`
	NewString  *string `json:"new_string"`
	ReplaceAll bool    `json:"replace_all"`
}

func (EditTool) Execute(ctx context.Context, ec *ExecContext, raw json.RawMessage) ToolOutput {
	var in struct {
		FilePath     string `json:"file_path"`
		ExpectedHash string `json:"expected_hash"`
		replacement
	}
	if err := json.Unmarshal(raw, &in); err != nil || strings.TrimSpace(in.FilePath) == "" || in.OldString == "" || in.NewString == nil {
		return ToolOutput{IsError: true, Text: `Edit requires "file_path", non-empty "old_string" and "new_string".`}
	}
	return applyEdits(ctx, ec, "Edit", in.FilePath, in.ExpectedHash, []replacement{in.replacement})
}

type MultiEditTool struct{}

func (MultiEditTool) Name() string   { return "MultiEdit" }
func (MultiEditTool) Kind() string   { return "edit" }
func (MultiEditTool) ReadOnly() bool { return false }
func (MultiEditTool) Description() string {
	return "Apply up to 32 exact Edits to one previously Read file in order. Each sees earlier changes. A failed match cancels the whole batch. Saves once."
}
func (MultiEditTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"file_path":{"type":"string"},"expected_hash":{"type":"string"},"edits":{"type":"array","minItems":1,"maxItems":32,"items":{"type":"object","properties":{"old_string":{"type":"string"},"new_string":{"type":"string"},"replace_all":{"type":"boolean"}},"required":["old_string","new_string"]}}},"required":["file_path","edits"]}`)
}
func (MultiEditTool) Execute(ctx context.Context, ec *ExecContext, raw json.RawMessage) ToolOutput {
	var in struct {
		FilePath     string        `json:"file_path"`
		ExpectedHash string        `json:"expected_hash"`
		Edits        []replacement `json:"edits"`
	}
	if err := json.Unmarshal(raw, &in); err != nil || strings.TrimSpace(in.FilePath) == "" || len(in.Edits) < 1 || len(in.Edits) > 32 {
		return ToolOutput{IsError: true, Text: "MultiEdit requires file_path and 1-32 edits."}
	}
	return applyEdits(ctx, ec, "MultiEdit", in.FilePath, in.ExpectedHash, in.Edits)
}

func applyEdits(ctx context.Context, ec *ExecContext, verb, path, expectedHash string, edits []replacement) ToolOutput {
	resolved, rel, dt, outside, errOut := openForWrite(ctx, ec, path, verb)
	if errOut != nil {
		return *errOut
	}
	fail := func(msg string) ToolOutput { return ToolOutput{IsError: true, Title: verb + " " + rel, Text: msg} }
	if !dt.Exists {
		return fail(fmt.Sprintf("FILE_NOT_FOUND: %s does not exist; use Write to create it.", rel))
	}
	if msg := ec.Reads.check(resolved, rel, dt.Hash); msg != "" {
		return fail(msg)
	}
	if expectedHash != "" && !strings.EqualFold(expectedHash, fmt.Sprintf("%x", dt.Hash)) {
		return fail("FILE_CHANGED: expected_hash mismatch; Read again.")
	}
	format := dt.Format
	updated := dt.Text
	var (
		total  int
		ranges []editLineRange
		notes  []string
	)
	for i, e := range edits {
		if err := ctx.Err(); err != nil {
			return fail(err.Error())
		}
		if e.OldString == "" || e.NewString == nil {
			return fail(fmt.Sprintf("Edit %d requires non-empty old_string and explicit new_string.", i+1))
		}
		oldS := strings.ReplaceAll(e.OldString, "\r\n", "\n")
		newS := strings.ReplaceAll(*e.NewString, "\r\n", "\n")
		if oldS == newS {
			return fail(fmt.Sprintf("Edit %d: old_string and new_string are identical.", i+1))
		}
		m := resolveEditMatch(updated, oldS, newS, e.ReplaceAll)
		if !m.matched {
			if m.ambiguousCount > 1 {
				return fail(fmt.Sprintf("EDIT_AMBIGUOUS: Edit %d: old_string matches %d times in %s (lines %s). Add surrounding context to make it unique, or set replace_all=true.", i+1, m.ambiguousCount, rel, m.ambiguousLines) + candidateContext(updated, m.ambiguousLines))
			}
			msg := fmt.Sprintf("EDIT_NOT_FOUND: Edit %d: old_string not found in %s. Read the file and copy the exact text.", i+1, rel)
			if diag := findClosestMatchDiagnostic(updated, oldS); diag != "" {
				msg += "\n\n" + diag
			}
			return fail(msg)
		}
		if m.exact {
			// Check expansion before allocating a potentially huge replace_all result.
			if growth := len(m.newActual) - len(m.oldActual); growth > 0 && m.count > (acp.MaxWriteFileBytes-len(updated))/growth {
				return fail(fmt.Sprintf("Edit %d would exceed the file size limit.", i+1))
			}
			pos := strings.Index(updated, m.oldActual)
			format = format.AfterReplacement(updated, pos, m.oldActual, m.newActual, m.count)
			if m.count == 1 {
				ranges = recordEditRange(ranges, updated, pos, m.oldActual, m.newActual)
				updated = updated[:pos] + m.newActual + updated[pos+len(m.oldActual):]
			} else {
				var sb strings.Builder
				sb.Grow(max(0, len(updated)+m.count*(len(m.newActual)-len(m.oldActual))))
				oldNL := strings.Count(m.oldActual, "\n")
				newNL := strings.Count(m.newActual, "\n")
				searchFrom := 0
				curLine := 1
				for k := 0; k < m.count; k++ {
					relIdx := strings.Index(updated[searchFrom:], m.oldActual)
					if relIdx < 0 {
						break
					}
					absIdx := searchFrom + relIdx
					seg := updated[searchFrom:absIdx]
					curLine += strings.Count(seg, "\n")
					sb.WriteString(seg)
					ranges = recordEditRangeAt(ranges, curLine, oldNL, newNL, k < 8)
					sb.WriteString(m.newActual)
					curLine += newNL
					searchFrom = absIdx + len(m.oldActual)
				}
				sb.WriteString(updated[searchFrom:])
				updated = sb.String()
			}
		} else {
			oldSpan := updated[m.startByte:m.endByte]
			if growth := len(m.newActual) - len(oldSpan); growth > 0 && len(updated)+growth > acp.MaxWriteFileBytes {
				return fail(fmt.Sprintf("Edit %d would exceed the file size limit.", i+1))
			}
			format = format.AfterReplacement(updated, m.startByte, oldSpan, m.newActual, 1)
			ranges = recordEditRange(ranges, updated, m.startByte, oldSpan, m.newActual)
			updated = updated[:m.startByte] + m.newActual + updated[m.endByte:]
		}
		if m.note != "" {
			notes = append(notes, fmt.Sprintf("Edit %d: %s", i+1, m.note))
		}
		total += m.count
	}
	if updated == dt.Text {
		return ToolOutput{Title: verb + " " + rel + " (no change)", Text: "Edits cancel out. No changes written."}
	}
	if err := acp.ValidateTextPayload(updated, acp.MaxWriteFileBytes); err != nil {
		return fail(err.Error())
	}
	if err := ctx.Err(); err != nil {
		return fail(err.Error())
	}
	out, ok := commitWrite(ctx, ec, resolved, rel, updated, dt, verb, outside, format)
	if !ok {
		return out
	}
	out.Text = fmt.Sprintf("Edited %s (%d replacement(s), +%d -%d).%s", rel, total, out.Diffs[0].Added, out.Diffs[0].Removed, out.Text)
	if len(notes) > 0 {
		out.Text += "\nNote: " + strings.Join(notes, "; ") + "."
	}
	if sn := formatEditedSnippets(updated, ranges); sn != "" {
		out.Text += "\n\n" + sn
	}
	return out
}

// Show bounded local context for the first three candidate locations.
func candidateContext(text, locations string) string {
	var b strings.Builder
	for i, part := range strings.SplitN(locations, ", ", 4) {
		if i == 3 {
			break
		}
		line, e := strconv.Atoi(part)
		if e != nil || line < 1 {
			continue
		}
		b.WriteString("\n")
		b.WriteString(validUTF8Prefix(renderLines(text, max(1, line-1), 3, false), 480))
	}
	return b.String()
}

func matchLines(text, needle string, max int) string {
	var locs []string
	for off := 0; len(locs) < max; {
		i := strings.Index(text[off:], needle)
		if i < 0 {
			break
		}
		locs = append(locs, fmt.Sprint(strings.Count(text[:off+i], "\n")+1))
		off += i + len(needle)
	}
	return strings.Join(locs, ", ")
}

// --- Write ---

type WriteTool struct{}

func (WriteTool) Name() string   { return "Write" }
func (WriteTool) Kind() string   { return "edit" }
func (WriteTool) ReadOnly() bool { return false }
func (WriteTool) Description() string {
	return "Create a file or fully overwrite one. Overwriting an existing file requires reading it first. Prefer Edit for changes to existing files."
}
func (WriteTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"file_path":{"type":"string"},"content":{"type":"string"},"mode":{"type":"string","enum":["create","overwrite","upsert"]},"encoding":{"type":"string","enum":["preserve","utf8","utf8-bom","utf16le","utf16be","gbk","gb18030"]},"newline":{"type":"string","enum":["preserve","lf","crlf"]}},"required":["file_path","content"]}`)
}

func (WriteTool) Execute(ctx context.Context, ec *ExecContext, raw json.RawMessage) ToolOutput {
	var in struct {
		FilePath                string `json:"file_path"`
		Mode, Encoding, Newline string
		Content                 *string `json:"content"`
	}
	if err := json.Unmarshal(raw, &in); err != nil || strings.TrimSpace(in.FilePath) == "" || in.Content == nil {
		return ToolOutput{IsError: true, Text: `Write requires "file_path" and "content".`}
	}
	content := strings.ReplaceAll(*in.Content, "\r\n", "\n")
	resolved, rel, dt, outside, errOut := openForWrite(ctx, ec, in.FilePath, "Write")
	if errOut != nil {
		return *errOut
	}
	switch in.Mode {
	case "create":
		if dt.Exists {
			return ToolOutput{IsError: true, Text: "FILE_EXISTS: create requires a new path"}
		}
	case "overwrite":
		if !dt.Exists {
			return fileFailure("Write "+rel, os.ErrNotExist)
		}
	case "", "upsert":
	default:
		return ToolOutput{IsError: true, Text: "Invalid Write mode"}
	}
	format := dt.Format
	if !dt.Exists {
		format.Encoding = "utf8"
		format.Newline = "lf"
	}
	if in.Encoding != "" && in.Encoding != "preserve" {
		format.Encoding = in.Encoding
		format.BOM = in.Encoding == "utf8-bom" || strings.HasPrefix(in.Encoding, "utf16")
	}
	if in.Newline != "" && in.Newline != "preserve" {
		if in.Newline != "lf" && in.Newline != "crlf" {
			return ToolOutput{IsError: true, Text: "Invalid newline: use preserve, lf or crlf"}
		}
		format.Newline = in.Newline
	}
	if format.Newline == "mixed" {
		return ToolOutput{IsError: true, Text: "Mixed line endings: specify newline lf or crlf, or use Edit."}
	}
	if dt.Exists {
		if msg := ec.Reads.check(resolved, rel, dt.Hash); msg != "" {
			return ToolOutput{IsError: true, Title: "Write " + rel, Text: msg}
		}
		if dt.Text == content && format.Encoding == dt.Format.Encoding && format.Newline == dt.Format.Newline && format.BOM == dt.Format.BOM {
			return ToolOutput{Title: "Write " + rel + " (no change)", Text: fmt.Sprintf("%s already has this content.", rel)}
		}
	}
	out, ok := commitWrite(ctx, ec, resolved, rel, content, dt, "Write", outside, format)
	if !ok {
		return out
	}
	action := "Created"
	if dt.Exists {
		action = "Overwrote"
	}
	lines := 0
	if content != "" {
		lines = strings.Count(strings.TrimSuffix(content, "\n"), "\n") + 1
	}
	out.Text = fmt.Sprintf("%s %s (%d lines).%s", action, rel, lines, out.Text)
	return out
}

// --- shared write path ---

// openForWrite resolves a write target and loads its current disk state.
// A binary/oversized existing file is reported as an error.
func openForWrite(ctx context.Context, ec *ExecContext, path, verb string) (string, string, agent.DiskText, bool, *ToolOutput) {
	if ec != nil {
		mode := strings.ToLower(strings.TrimSpace(ec.Mode))
		if mode == "plan" || mode == "ask" || mode == "review" {
			if mode == "review" {
				mode = "ask"
			}
			return "", "", agent.DiskText{}, false, &ToolOutput{
				Metadata: map[string]any{"permissionDenied": true},
				IsError:  true,
				Title:    verb + " denied",
				Text:     fmt.Sprintf("%s is disabled in %s mode (read-only). Switch to auto mode via /auto to modify files.", verb, mode),
			}
		}
	}
	outside := false
	resolved, err := ec.Host.PathGuard().ResolveWrite(ctx, ec.Host.WorkspaceRoot(), path)
	if err != nil && errors.Is(err, acp.ErrPathOutsideWorkspace) && canAccessOutsideWorkspace(ec) {
		extResolved, isOut, extErr := ec.Host.PathGuard().ResolveWriteExternal(ctx, ec.Host.WorkspaceRoot(), path)
		if extErr == nil {
			resolved = extResolved
			outside = isOut
			err = nil
		} else {
			err = extErr
		}
	}
	if err != nil {
		return "", "", agent.DiskText{}, false, &ToolOutput{IsError: true, Metadata: pathPolicyMetadata(err), Text: fmt.Sprintf("%s denied: %v", verb, err)}
	}
	rel := resolved
	if !outside {
		rel = relDisplay(displayRoot(ctx, ec), resolved, ec.Host.IsRemote())
	}
	dt, err := agent.ReadDiskTextAs(ec.Host, resolved, ec.Reads.encoding(resolved))
	if err != nil {
		out := fileFailure(verb+" "+rel, err)
		return "", "", agent.DiskText{}, outside, &out
	}
	return resolved, rel, dt, outside, nil
}

// commitWrite checkpoints and CAS-writes content (expecting the disk state in
// prev), updates the read tracker, and returns a ToolOutput carrying the diff.
// out.Text holds only an optional checkpoint warning for the caller to embed.
func commitWrite(ctx context.Context, ec *ExecContext, resolved, rel, content string, prev agent.DiskText, verb string, outside bool, format workspace.TextFormat) (ToolOutput, bool) {
	var warn string
	if !outside {
		warn = recordCheckpoint(ec, resolved, rel, prev)
	}
	outcome, err := ec.Host.WriteWorkspaceText(ctx, resolved, content, ec.AgentName, agent.WriteCondition{
		Format:                &format,
		SourceEncoding:        prev.Format.Encoding,
		RequireOldState:       true,
		ExpectedOldExist:      prev.Exists,
		ExpectedOldHash:       prev.Hash,
		HasExpectedHash:       prev.Exists,
		AllowOutsideWorkspace: outside,
	})
	if err != nil {
		if errors.Is(err, agent.ErrWriteConflict) {
			return ToolOutput{IsError: true, Title: verb + " " + rel + " (conflict)", Text: fmt.Sprintf("FILE_CHANGED: %s changed on disk while writing. Read it again, then retry.", rel)}, false
		}
		if errors.Is(err, acp.ErrFileTooLarge) {
			return ToolOutput{IsError: true, Title: verb + " " + rel, Text: fmt.Sprintf("FILE_TOO_LARGE: %s failed: %v", verb+" "+rel, err)}, false
		}
		return fileFailure(verb+" "+rel, err), false
	}
	prev.AfterEncoding = format.Encoding
	if !outside && ec.RecordWritten != nil {
		if err := ec.RecordWritten(resolved, prev, outcome.NewHash); err != nil {
			warn += fmt.Sprintf(" Checkpoint unavailable for %s: %v", rel, err)
		}
	}
	ec.Reads.set(resolved, outcome.NewHash, format.Encoding)
	return ToolOutput{
		Title:     fmt.Sprintf("%s %s (+%d -%d)", verb, rel, outcome.Added, outcome.Removed),
		Text:      warn,
		Locations: []acp.ToolCallLocation{{Path: resolved}},
		Diffs: []FileDiff{{
			Path:      resolved,
			OldText:   outcome.OldText,
			OldExists: outcome.OldExists,
			NewText:   outcome.NewText,
			Added:     outcome.Added,
			Removed:   outcome.Removed,
		}},
	}, true
}

// displayRoot returns the workspace root with symlinks resolved, so paths that
// PathGuard / ListFiles / Search return (already resolved) render relative.
func displayRoot(ctx context.Context, ec *ExecContext) string {
	root := ec.Host.WorkspaceRoot()
	if real, err := ec.Host.Backend().EvalSymlinks(ctx, root); err == nil && real != "" {
		return real
	}
	return root
}

// checkSensitiveRead applies SensitiveFilePolicy (block / confirm / allow).
func checkSensitiveRead(ctx context.Context, ec *ExecContext, resolved, rel string) *ToolOutput {
	if !acp.IsSensitiveReadPath(rel) || ec.BypassPermissions {
		return nil
	}
	switch ec.SensitiveFilePolicy {
	case "allow":
		return nil
	case "block":
		return &ToolOutput{IsError: true, Metadata: map[string]any{"permissionDenied": true}, Title: "Read blocked: " + rel, Text: fmt.Sprintf("reading sensitive file %s is blocked by policy", rel)}
	}
	rawIn, _ := json.Marshal(map[string]any{"file_path": rel})
	perm, err := ec.Host.RequestPermission(ctx, acp.RequestPermissionParams{
		ToolCall: acp.ToolCallSummary{
			ToolCallID: "native-read-" + sanitizeTag(rel),
			Title:      "Read sensitive file: " + rel,
			Kind:       "read",
			Locations:  []acp.ToolCallLocation{{Path: resolved}},
			RawInput:   rawIn,
		},
		Options: []acp.PermissionOption{
			{OptionID: "allow_once", Name: "Allow once", Kind: acp.PermissionAllowOnce},
			{OptionID: "allow_always", Name: "Allow always (this file)", Kind: acp.PermissionAllowAlways},
			{OptionID: "reject_once", Name: "Reject", Kind: acp.PermissionRejectOnce},
		},
	})
	if err != nil || perm.Outcome.Outcome != acp.OutcomeSelected || strings.HasPrefix(perm.Outcome.OptionID, "reject") {
		return &ToolOutput{IsError: true, Metadata: map[string]any{"permissionDenied": true}, Title: "Read rejected: " + rel, Text: fmt.Sprintf("user rejected reading sensitive file %s", rel)}
	}
	return nil
}

// recordCheckpoint snapshots a file before an agent write. A failure does not
// block the edit, but the model is told /rewind can't restore this file.
func recordCheckpoint(ec *ExecContext, resolved, rel string, prev agent.DiskText) string {
	if ec.RecordBeforeWrite == nil {
		return ""
	}
	if err := ec.RecordBeforeWrite(resolved, prev); err != nil {
		return fmt.Sprintf("\nWarning: checkpoint for %s failed (%v); /rewind will not be able to restore this file.", rel, err)
	}
	return ""
}

// scratchSpillPath reports whether requested names a file inside the local
// scratch directory where truncated tool output is spilled, so the model can
// page through "full output saved to ..." files that live outside the workspace.
func scratchSpillPath(scratchDir, requested string) (string, bool) {
	if strings.TrimSpace(scratchDir) == "" || !filepath.IsAbs(requested) || strings.HasPrefix(filepath.FromSlash(requested), `\\`) {
		return "", false
	}
	base, err := filepath.EvalSymlinks(scratchDir)
	if err != nil {
		return "", false
	}
	target, err := filepath.EvalSymlinks(filepath.Clean(requested))
	if err != nil {
		return "", false
	}
	rel, err := filepath.Rel(base, target)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", false
	}
	if info, err := os.Lstat(target); err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	return target, true
}

// resolveAllowedReadRoot checks whether requested resolves inside any read-only
// allowed root (such as user-level, compat, extra, or symlinked skill directories)
// after canonicalizing symlinks on both the root and target.
func resolveAllowedReadRoot(roots []string, requested string, wantDir bool) (string, string, bool) {
	req := strings.TrimSpace(requested)
	if req == "" || !filepath.IsAbs(req) {
		return "", "", false
	}
	target, err := filepath.EvalSymlinks(filepath.Clean(req))
	if err != nil {
		return "", "", false
	}
	info, err := os.Stat(target)
	if err != nil {
		return "", "", false
	}
	if wantDir && !info.IsDir() {
		return "", "", false
	}
	if !wantDir && !info.Mode().IsRegular() {
		return "", "", false
	}
	for _, root := range roots {
		root = strings.TrimSpace(root)
		if root == "" {
			continue
		}
		base, err := filepath.EvalSymlinks(filepath.Clean(root))
		if err != nil {
			continue
		}
		rel, err := filepath.Rel(base, target)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			continue
		}
		if !wantDir && rel == "." {
			continue
		}
		display := filepath.Base(base)
		if rel != "." {
			display = filepath.ToSlash(filepath.Join(display, rel))
		}
		return target, display, true
	}
	return "", "", false
}
