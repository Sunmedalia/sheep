package tools

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unicode/utf8"

	"dodo/internal/acp"
	"dodo/internal/agent"
	"dodo/internal/workspace"
)

type readArgs struct {
	FilePath         string `json:"file_path"`
	Encoding, Around string
	Offset, Limit    int
	Context          *int
}

func fileFailure(title string, err error) ToolOutput {
	code := ""
	switch {
	case errors.Is(err, os.ErrNotExist):
		code = "FILE_NOT_FOUND: "
	case runtime.GOOS == "windows" && (errors.Is(err, syscall.Errno(32)) || errors.Is(err, syscall.Errno(33))):
		code = "FILE_LOCKED: "
	case errors.Is(err, os.ErrPermission) || err.Error() == "file is read-only":
		code = "ACCESS_DENIED: "
	case errors.Is(err, acp.ErrFileTooLarge):
		code = "FILE_TOO_LARGE: specify offset/limit for a local Read preview. "
	}
	return ToolOutput{Title: title, IsError: true, Text: fmt.Sprintf("%s%s failed: %v", code, title, err)}
}

func largePage(ctx context.Context, in readArgs, path, rel string, sanitize bool) ToolOutput {
	if in.Around != "" {
		return ToolOutput{IsError: true, Text: "FILE_TOO_LARGE: use Grep then Read with offset/limit."}
	}
	f, err := os.Open(path)
	if err != nil {
		return fileFailure(rel, err)
	}
	defer f.Close()
	rd, err := workspace.TextReader(f, in.Encoding)
	if err != nil {
		return fileFailure(rel, err)
	}
	br := bufio.NewReaderSize(rd, 64<<10)
	start := max(1, in.Offset)
	limit := in.Limit
	if limit <= 0 || limit > defaultReadLimit {
		limit = defaultReadLimit
	}
	var b strings.Builder
	b.WriteString("[large file preview only; no write credit]\n")
	for line := 1; ; line++ {
		if err := ctx.Err(); err != nil {
			return fileFailure(rel, err)
		}
		data, more, err := br.ReadLine()
		if err == io.EOF {
			if line <= start {
				fmt.Fprintf(&b, "offset beyond EOF (%d lines)", line-1)
			}
			break
		}
		if err != nil {
			return fileFailure(rel, err)
		}
		if line-start >= limit || b.Len()+maxLineChars+32 > readMaxBytes {
			fmt.Fprintf(&b, "continue with offset=%d", line)
			break
		}
		if line >= start {
			var text string
			if sanitize {
				text = strings.ReplaceAll(strings.ToValidUTF8(string(data), "\uFFFD"), "\x00", "\uFFFD")
			} else {
				if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) && (!more || !utf8.Valid([]byte(validUTF8Prefix(string(data), maxLineChars)))) {
					return fileFailure(rel, acp.ErrInvalidTextContent)
				}
				text = string(data)
			}
			if more || len(text) > maxLineChars {
				text = validUTF8Prefix(text, maxLineChars) + "…"
			}
			fmt.Fprintf(&b, "%6d\t%s\n", line, text)
		} else if !sanitize {
			if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) && (!more || !utf8.Valid([]byte(validUTF8Prefix(string(data), maxLineChars)))) {
				return fileFailure(rel, acp.ErrInvalidTextContent)
			}
		}
		for more {
			if err := ctx.Err(); err != nil {
				return fileFailure(rel, err)
			}
			_, more, err = br.ReadLine()
			if err != nil && err != io.EOF {
				return fileFailure(rel, err)
			}
		}
	}
	return ToolOutput{Title: "Read " + rel, Text: b.String(), Locations: []acp.ToolCallLocation{{Path: path, Line: &start}}}
}

type FileInfoTool struct{}

func (FileInfoTool) Name() string   { return "FileInfo" }
func (FileInfoTool) Kind() string   { return "read" }
func (FileInfoTool) ReadOnly() bool { return true }
func (FileInfoTool) Description() string {
	return "Inspect size, read-only mode, format and SHA-256 without granting edit access."
}
func (FileInfoTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"file_path":{"type":"string"},"encoding":{"type":"string"}},"required":["file_path"]}`)
}
func (FileInfoTool) Execute(ctx context.Context, ec *ExecContext, raw json.RawMessage) ToolOutput {
	var in readArgs
	if json.Unmarshal(raw, &in) != nil || in.FilePath == "" {
		return ToolOutput{IsError: true, Text: "FileInfo requires file_path"}
	}
	p, rel, denied := resolveForRead(ctx, ec, in.FilePath, "FileInfo")
	if denied != nil {
		return *denied
	}
	st, err := ec.Host.Backend().Stat(ctx, p)
	if err != nil {
		return fileFailure(rel, err)
	}
	text := fmt.Sprintf("%s | %d bytes | readonly=%t", rel, st.Size, st.Mode.Perm()&0222 == 0)
	if ec.Host.TargetOS() != "windows" {
		perm := st.Mode.Perm()
		text += fmt.Sprintf(" | mode=%04o", perm)
		if st.IsRegular && perm&0o111 != 0 {
			text += " | exec=true"
		}
		if !ec.Host.IsRemote() {
			cand := in.FilePath
			if !filepath.IsAbs(cand) {
				cand = filepath.Join(ec.Host.WorkspaceRoot(), cand)
			}
			cand = filepath.Clean(cand)
			if lst, lerr := ec.Host.Backend().Lstat(ctx, cand); lerr == nil && lst.IsSymlink {
				if target, rerr := os.Readlink(cand); rerr == nil && target != "" {
					text += " | symlink->" + validUTF8Prefix(target, 160)
				}
			}
		}
	}
	if st.IsRegular && st.Size <= acp.MaxReadFileBytes {
		dt, e := agent.ReadDiskTextAs(ec.Host, p, in.Encoding)
		if e != nil {
			text += " | " + e.Error()
		} else {
			text += fmt.Sprintf(" | %s BOM=%t %s | sha256=%x", dt.Format.Encoding, dt.Format.BOM, dt.Format.Newline, dt.Hash)
		}
	}
	return ToolOutput{Title: "FileInfo " + rel, Text: text}
}

type ReadManyTool struct{}

func (ReadManyTool) Name() string   { return "ReadMany" }
func (ReadManyTool) Kind() string   { return "read" }
func (ReadManyTool) ReadOnly() bool { return true }
func (ReadManyTool) Description() string {
	return "Read 1-10 text files in order within 32 KiB. Each item accepts Read arguments."
}
func (ReadManyTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"files":{"type":"array","minItems":1,"maxItems":10,"items":` + string(ReadTool{}.Schema()) + `}},"required":["files"]}`)
}
func (ReadManyTool) Execute(ctx context.Context, ec *ExecContext, raw json.RawMessage) ToolOutput {
	var in struct{ Files []readArgs }
	if json.Unmarshal(raw, &in) != nil || len(in.Files) < 1 || len(in.Files) > 10 {
		return ToolOutput{IsError: true, Text: "ReadMany requires 1-10 files"}
	}
	results := make([]ToolOutput, len(in.Files))
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	seen := map[string]bool{}
	for i, item := range in.Files {
		if item.FilePath == "" || isSupportedImageExt(item.FilePath) {
			results[i] = ToolOutput{IsError: true, Text: "Expected a text file path"}
			continue
		}
		p, rel, denied := resolveForRead(ctx, ec, item.FilePath, "ReadMany")
		if denied != nil {
			results[i] = *denied
			continue
		}
		if seen[p] {
			results[i] = ToolOutput{IsError: true, Text: "Duplicate file; use Read for additional pages"}
			continue
		}
		seen[p] = true
		sem <- struct{}{}
		wg.Go(func() { defer func() { <-sem }(); results[i] = readPage(ctx, ec, item, p, rel) })
	}
	wg.Wait()
	out := ToolOutput{Title: "ReadMany", IsError: true}
	var b strings.Builder
	for i, r := range results {
		if r.Metadata["permissionDenied"] == true && out.Metadata == nil {
			// Preserve independent successful pages, but surface the denial
			// separately so the harness never quotes file contents in a notice.
			out.Metadata = map[string]any{"permissionDenied": true, "denialReason": r.Text}
		}
		if !r.IsError {
			out.IsError = false
		}
		out.Locations = append(out.Locations, r.Locations...)
		chunk := fmt.Sprintf("--- %s ---\n%s", validUTF8Prefix(in.Files[i].FilePath, 256), r.Text)
		budget := (32768 - b.Len()) / (len(results) - i)
		if len(chunk) >= budget {
			chunk = validUTF8Prefix(chunk, budget-32) + "\n[truncated; use Read]"
		}
		b.WriteString(chunk)
		b.WriteByte('\n')
	}
	out.Text = b.String()
	return out
}
