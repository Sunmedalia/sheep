package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sort"
	"strconv"
	"strings"

	"dodo/internal/acp"
	"dodo/internal/syntax"
	"dodo/internal/workspace"
	"path"
	"path/filepath"
)

// listDirPruneDirs lists VCS, dependency, cache, and build-artifact directories
// that ListDir shows at their own level but skips expanding when depth > 1 so
// recursive listings stay fast and token-efficient.
var listDirPruneDirs = map[string]bool{
	".git":          true,
	"node_modules":  true,
	"vendor":        true,
	"target":        true,
	"__pycache__":   true,
	".venv":         true,
	".pytest_cache": true,
	".mypy_cache":   true,
	".ruff_cache":   true,
	".next":         true,
	".nuxt":         true,
	"dist":          true,
	"build":         true,
	"coverage":      true,
}

type ListDirTool struct{}

func (ListDirTool) Name() string   { return "ListDir" }
func (ListDirTool) Kind() string   { return "search" }
func (ListDirTool) ReadOnly() bool { return true }
func (ListDirTool) Description() string {
	return "List entries (depth 1-5, default 1) including hidden names in a workspace directory. Directories end in /, symlinks in @. Common dependency/build/VCS dirs (.git, node_modules, vendor, target, dist, build) are pruned when depth > 1 unless inspected directly."
}
func (ListDirTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"path":{"type":"string","description":"Defaults to workspace root"},"depth":{"type":"integer","minimum":1,"maximum":5},"type":{"type":"string","enum":["file","dir","symlink"]},"offset":{"type":"integer","description":"1-based entry index"},"limit":{"type":"integer","description":"Maximum entries, up to 200"}}}`)
}
func (ListDirTool) Execute(ctx context.Context, ec *ExecContext, raw json.RawMessage) ToolOutput {
	var in struct {
		Path                 string
		Offset, Limit, Depth int
		Type                 string
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return ToolOutput{IsError: true, Text: "ListDir expects path, offset and limit as optional arguments."}
	}
	dir, err := ec.Host.PathGuard().ResolveDir(ctx, in.Path)
	displayDir := ""
	outside := false
	if err != nil && errors.Is(err, acp.ErrPathOutsideWorkspace) && ec != nil && !ec.Host.IsRemote() && len(ec.AllowedReadRoots) > 0 {
		if altDir, altRel, ok := resolveAllowedReadRoot(ec.AllowedReadRoots, in.Path, true); ok {
			dir = altDir
			displayDir = altRel
			err = nil
		}
	}
	if err != nil && errors.Is(err, acp.ErrPathOutsideWorkspace) && canAccessOutsideWorkspace(ec) {
		extDir, isOut, extErr := ec.Host.PathGuard().ResolveDirExternal(ctx, in.Path)
		if extErr == nil {
			dir = extDir
			outside = isOut
			err = nil
		}
	}
	if err != nil {
		return ToolOutput{IsError: true, Metadata: pathPolicyMetadata(err), Text: fmt.Sprintf("ListDir denied: %v", err)}
	}
	if outside {
		displayDir = dir
	}
	entries, err := ec.Host.Backend().ReadDir(ctx, dir)
	if err != nil {
		return ToolOutput{IsError: true, Text: fmt.Sprintf("ListDir failed: %v", err)}
	}
	prunedDirs := map[string]bool{}
	if in.Depth > 1 || in.Type != "" {
		if in.Depth > 5 || in.Type != "" && in.Type != "file" && in.Type != "dir" && in.Type != "symlink" {
			return ToolOutput{IsError: true, Text: "Invalid ListDir depth or type"}
		}
		const listDirWalkCap = 10000
		guard := ec.Host.PathGuard()
		guard.Root = dir
		var flat []workspace.DirEntry
		var walk func([]workspace.DirEntry, string, int) error
		walk = func(items []workspace.DirEntry, prefix string, depth int) error {
			for _, e := range items {
				if err := ctx.Err(); err != nil {
					return err
				}
				e.Name = path.Join(prefix, e.Name)
				kind := "file"
				if e.IsSymlink {
					kind = "symlink"
				} else if e.IsDir {
					kind = "dir"
				}
				if in.Type == "" || in.Type == kind {
					flat = append(flat, e)
					if len(flat) >= listDirWalkCap {
						return nil
					}
				}
				if kind == "dir" && depth < in.Depth {
					if listDirPruneDirs[path.Base(e.Name)] {
						prunedDirs[e.Name] = true
						continue
					}
					child := path.Join(dir, e.Name)
					if !ec.Host.IsRemote() {
						child = filepath.Join(dir, e.Name)
					}
					resolved, err := guard.ResolveDir(ctx, child)
					if err != nil {
						continue
					}
					sub, err := ec.Host.Backend().ReadDir(ctx, resolved)
					if err != nil {
						if errors.Is(err, os.ErrPermission) || errors.Is(err, fs.ErrPermission) {
							continue
						}
						return err
					}
					if err = walk(sub, e.Name, depth+1); err != nil {
						return err
					}
					if len(flat) >= listDirWalkCap {
						return nil
					}
				}
			}
			return nil
		}
		if err := walk(entries, "", 1); err != nil {
			return fileFailure("ListDir", err)
		}
		entries = flat
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
	start := max(1, in.Offset) - 1
	if in.Limit <= 0 || in.Limit > 200 {
		in.Limit = 200
	}
	basePrefix := strings.Trim(filepath.ToSlash(strings.TrimSpace(in.Path)), "/")
	if basePrefix == "." {
		basePrefix = ""
	}
	var body strings.Builder
	for i := start; i < len(entries); i++ {
		e := entries[i]
		name := e.Name
		if strings.ContainsAny(name, "\r\n\t\x1b") {
			name = strconv.Quote(name)
		}
		if e.IsSymlink {
			name += "@"
		} else if e.IsDir {
			name += "/"
			if prunedDirs[e.Name] {
				hintPath := e.Name
				if basePrefix != "" {
					hintPath = path.Join(basePrefix, e.Name)
				}
				name += fmt.Sprintf(" (pruned; pass path=%q to inspect)", hintPath)
			}
		}
		if i-start >= in.Limit || body.Len()+len(name) > defaultOutputMaxBytes {
			fmt.Fprintf(&body, "(%d more; continue with offset=%d)", len(entries)-i, i+1)
			break
		}
		body.WriteString(name + "\n")
	}
	if body.Len() == 0 {
		fmt.Fprintf(&body, "(no entries at this offset; %d total)", len(entries))
	}
	if displayDir == "" {
		displayDir = relDisplay(displayRoot(ctx, ec), dir, ec.Host.IsRemote())
	}
	return ToolOutput{Title: fmt.Sprintf("ListDir %s (%d)", displayDir, len(entries)), Text: body.String()}
}

type OutlineTool struct{}

func (OutlineTool) Name() string   { return "Outline" }
func (OutlineTool) Kind() string   { return "read" }
func (OutlineTool) ReadOnly() bool { return true }
func (OutlineTool) Description() string {
	return "Show named declarations and 1-based line ranges in a source file. Use Read on relevant ranges before editing."
}
func (OutlineTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"file_path":{"type":"string"}},"required":["file_path"]}`)
}
func (OutlineTool) Execute(ctx context.Context, ec *ExecContext, raw json.RawMessage) ToolOutput {
	var in struct {
		FilePath string `json:"file_path"`
	}
	if err := json.Unmarshal(raw, &in); err != nil || strings.TrimSpace(in.FilePath) == "" {
		return ToolOutput{IsError: true, Text: "Outline requires file_path."}
	}
	path, rel, dt, errOut := openForRead(ctx, ec, in.FilePath, "Outline")
	if errOut != nil {
		return *errOut
	}
	out := ToolOutput{Title: "Outline " + rel, Locations: []acp.ToolCallLocation{{Path: path}}}
	if dt.Text == "" {
		out.Text = "(empty file)"
		return out
	}
	doc := syntax.Open(path, []byte(dt.Text))
	if doc == nil {
		return ToolOutput{IsError: true, Text: "Cannot parse " + rel + ". Use Read or Grep."}
	}
	defer doc.Close()
	symbols, truncated := doc.Outline(200)
	var body strings.Builder
	for _, s := range symbols {
		line := fmt.Sprintf("%d-%d\t%s %s\n", s.StartLine+1, s.EndLine+1, s.Kind, s.Name)
		if body.Len()+len(line) > defaultOutputMaxBytes {
			truncated = true
			break
		}
		body.WriteString(line)
	}
	if truncated {
		body.WriteString("(partial outline; use Grep or Read for more)")
	}
	if body.Len() == 0 {
		body.WriteString("No named declarations found. Use Read or Grep.")
	}
	out.Text = body.String()
	return out
}
