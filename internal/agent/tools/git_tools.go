package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"unicode"

	"dodo/internal/acp"
	gitservice "dodo/internal/git"
)

// GitTool provides strictly read-only Git repository inspection across all modes
// (including plan and ask where Bash is disabled).
type GitTool struct{}

func (GitTool) Name() string   { return "Git" }
func (GitTool) Kind() string   { return "read" }
func (GitTool) ReadOnly() bool { return true }
func (GitTool) Description() string {
	return "Read-only Git repository inspection (status, diff, log, show, blame, branches). Safe to use in plan and ask modes without Bash."
}

func (GitTool) Schema() json.RawMessage {
	return json.RawMessage(`{
  "type": "object",
  "properties": {
    "action": {
      "type": "string",
      "enum": ["status", "diff", "log", "show", "blame", "branches"],
      "description": "Read-only Git operation to run."
    },
    "path": {
      "type": "string",
      "description": "Optional workspace-relative file or directory path (required for blame)."
    },
    "staged": {
      "type": "boolean",
      "description": "For action='diff', inspect staged (index) changes instead of unstaged working-tree changes."
    },
    "base": {
      "type": "string",
      "description": "For action='diff', optional base ref/commit (e.g. 'HEAD~1', 'main')."
    },
    "head": {
      "type": "string",
      "description": "For action='diff', optional target ref/commit when comparing against base."
    },
    "ref": {
      "type": "string",
      "description": "For action='log' or 'show', commit hash, branch, or tag (default HEAD for show)."
    },
    "stat_only": {
      "type": "boolean",
      "description": "For action='diff' or 'show', return --stat summary instead of full patch."
    },
    "limit": {
      "type": "integer",
      "description": "For action='log', maximum commits to return (default 20, max 100)."
    },
    "author": {
      "type": "string",
      "description": "For action='log', filter commits by author."
    },
    "since": {
      "type": "string",
      "description": "For action='log', filter commits since date/interval (e.g. '7 days ago', '2026-01-01')."
    },
    "start_line": {
      "type": "integer",
      "description": "For action='blame', 1-based start line."
    },
    "end_line": {
      "type": "integer",
      "description": "For action='blame', 1-based inclusive end line (max 400 lines per call)."
    }
  },
  "required": ["action"]
}`)
}

type gitToolInput struct {
	Action    string `json:"action"`
	Path      string `json:"path"`
	Staged    bool   `json:"staged"`
	Base      string `json:"base"`
	Head      string `json:"head"`
	Ref       string `json:"ref"`
	StatOnly  bool   `json:"stat_only"`
	Limit     int    `json:"limit"`
	Author    string `json:"author"`
	Since     string `json:"since"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
}

func (GitTool) Execute(ctx context.Context, ec *ExecContext, raw json.RawMessage) ToolOutput {
	if ec == nil || ec.Host == nil {
		return ToolOutput{IsError: true, Title: "Git", Text: "Git tool requires a valid host environment."}
	}
	var in gitToolInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return ToolOutput{IsError: true, Title: "Git", Text: "invalid Git arguments: " + err.Error()}
	}
	action := strings.ToLower(strings.TrimSpace(in.Action))
	root := ec.Host.WorkspaceRoot()

	resolveOptionalPath := func(checkSensitive bool) (string, *ToolOutput) {
		if strings.TrimSpace(in.Path) == "" {
			return "", nil
		}
		resolved, err := ec.Host.PathGuard().ResolveRead(ctx, root, in.Path)
		if err != nil {
			return "", &ToolOutput{IsError: true, Metadata: pathPolicyMetadata(err), Title: "Git " + action, Text: fmt.Sprintf("Git %s path denied: %v", action, err)}
		}
		rel := relDisplay(displayRoot(ctx, ec), resolved, ec.Host.IsRemote())
		if checkSensitive {
			if denied := checkSensitiveRead(ctx, ec, resolved, rel); denied != nil {
				return "", denied
			}
		}
		return filepath.ToSlash(rel), nil
	}

	switch action {
	case "status":
		st, err := ec.Host.Backend().GitReadStatus(ctx, root)
		if err != nil {
			return ToolOutput{IsError: true, Title: "Git status", Text: fmt.Sprintf("git status failed: %v", err)}
		}
		var sb strings.Builder
		branch := st.Branch
		if branch == "" {
			branch = "(no commits)"
		}
		if st.Detached {
			fmt.Fprintf(&sb, "HEAD detached at %s\n", branch)
		} else {
			fmt.Fprintf(&sb, "Branch: %s", branch)
			if st.Upstream != "" {
				fmt.Fprintf(&sb, " (tracking %s, ahead %d, behind %d)", st.Upstream, st.Ahead, st.Behind)
			}
			sb.WriteByte('\n')
		}
		if len(st.Files) == 0 {
			sb.WriteString("Working tree clean.\n")
		} else {
			fmt.Fprintf(&sb, "Changed files (%d):\n", len(st.Files))
			for _, f := range st.Files {
				code := f.Index + f.Worktree
				if strings.TrimSpace(code) == "" {
					code = "??"
				}
				if f.OldPath != "" {
					fmt.Fprintf(&sb, "  %s %s -> %s\n", code, f.OldPath, f.Path)
				} else {
					fmt.Fprintf(&sb, "  %s %s\n", code, f.Path)
				}
			}
		}
		shaped, spill := ShapeOutput(sb.String(), ec.ScratchDir, "git-status", 16*1024)
		return ToolOutput{Title: "Git status", Text: shaped, SpillPath: spill}

	case "branches":
		branches, err := ec.Host.Backend().GitBranches(ctx, root)
		if err != nil {
			return ToolOutput{IsError: true, Title: "Git branches", Text: fmt.Sprintf("git branches failed: %v", err)}
		}
		var sb strings.Builder
		if len(branches) == 0 {
			sb.WriteString("(no branches found)\n")
		}
		for _, b := range branches {
			mark := " "
			if b.Current {
				mark = "*"
			}
			scope := "local"
			if b.Remote {
				scope = "remote"
			}
			fmt.Fprintf(&sb, "%s [%s] %s (%s)", mark, scope, b.Name, b.Hash)
			if b.Upstream != "" {
				fmt.Fprintf(&sb, " -> %s", b.Upstream)
			}
			if b.Subject != "" {
				fmt.Fprintf(&sb, " — %s", b.Subject)
			}
			sb.WriteByte('\n')
		}
		shaped, spill := ShapeOutput(sb.String(), ec.ScratchDir, "git-branches", 16*1024)
		return ToolOutput{Title: fmt.Sprintf("Git branches (%d)", len(branches)), Text: shaped, SpillPath: spill}

	case "diff":
		relPath, errOut := resolveOptionalPath(true)
		if errOut != nil {
			return *errOut
		}
		if ec.Host.IsRemote() {
			if relPath == "" {
				return ToolOutput{IsError: true, Title: "Git diff", Text: "Remote Git diff requires a specific file path."}
			}
			out, err := ec.Host.Backend().GitDiff(ctx, root, gitservice.File{Path: relPath}, in.Staged)
			if err != nil {
				return ToolOutput{IsError: true, Title: "Git diff " + relPath, Text: fmt.Sprintf("git diff failed: %v", err)}
			}
			out = redactSensitiveDiffHunks(out, ec)
			if strings.TrimSpace(out) == "" {
				out = "(no diff)"
			}
			shaped, spill := ShapeOutput(out, ec.ScratchDir, "git-diff", 16*1024)
			return ToolOutput{Title: "Git diff " + relPath, Text: shaped, SpillPath: spill}
		}
		args := []string{
			"-c", "core.quotepath=false",
			"-c", "diff.noprefix=false",
			"-c", "diff.mnemonicPrefix=false",
			"diff", "--no-color", "--no-ext-diff", "--no-textconv",
		}
		if in.StatOnly {
			args = append(args, "--stat")
		}
		if in.Staged {
			args = append(args, "--cached")
		}
		base := strings.TrimSpace(in.Base)
		head := strings.TrimSpace(in.Head)
		if base != "" {
			resolvedBase, err := resolveGitCommitRef(ctx, root, base)
			if err != nil {
				return ToolOutput{IsError: true, Title: "Git diff", Text: "invalid base ref: " + err.Error()}
			}
			if head != "" {
				resolvedHead, err := resolveGitCommitRef(ctx, root, head)
				if err != nil {
					return ToolOutput{IsError: true, Title: "Git diff", Text: "invalid head ref: " + err.Error()}
				}
				args = append(args, resolvedBase+"..."+resolvedHead)
			} else {
				args = append(args, resolvedBase)
			}
		} else if head != "" {
			resolvedHead, err := resolveGitCommitRef(ctx, root, head)
			if err != nil {
				return ToolOutput{IsError: true, Title: "Git diff", Text: "invalid head ref: " + err.Error()}
			}
			args = append(args, resolvedHead)
		}
		args = append(args, "--")
		if relPath != "" {
			args = append(args, relPath)
		}
		out, err := gitservice.Run(ctx, root, args...)
		if err != nil {
			return ToolOutput{IsError: true, Title: "Git diff", Text: fmt.Sprintf("git diff failed: %v", err)}
		}
		if !in.StatOnly {
			out = redactSensitiveDiffHunks(out, ec)
		}
		if strings.TrimSpace(out) == "" {
			out = "(no diff)"
		}
		shaped, spill := ShapeOutput(out, ec.ScratchDir, "git-diff", 16*1024)
		title := "Git diff"
		if relPath != "" {
			title += " " + relPath
		} else if in.Staged {
			title += " --staged"
		}
		return ToolOutput{Title: title, Text: shaped, SpillPath: spill}

	case "log":
		if ec.Host.IsRemote() {
			return ToolOutput{IsError: true, Title: "Git log", Text: "Git log is currently supported only on local workspaces."}
		}
		relPath, errOut := resolveOptionalPath(false)
		if errOut != nil {
			return *errOut
		}
		limit := in.Limit
		if limit <= 0 {
			limit = 20
		}
		if limit > 100 {
			limit = 100
		}
		args := []string{"log", fmt.Sprintf("-n%d", limit), "--date=short", "--format=%h %ad %an — %s"}
		if author := strings.TrimSpace(in.Author); author != "" {
			if strings.ContainsAny(author, "\x00\r\n") {
				return ToolOutput{IsError: true, Title: "Git log", Text: "invalid author filter"}
			}
			args = append(args, "--author="+author)
		}
		if since := strings.TrimSpace(in.Since); since != "" {
			if strings.ContainsAny(since, "\x00\r\n") {
				return ToolOutput{IsError: true, Title: "Git log", Text: "invalid since filter"}
			}
			args = append(args, "--since="+since)
		}
		if ref := strings.TrimSpace(in.Ref); ref != "" {
			resolvedRef, err := resolveGitCommitRef(ctx, root, ref)
			if err != nil {
				return ToolOutput{IsError: true, Title: "Git log", Text: "invalid ref: " + err.Error()}
			}
			args = append(args, resolvedRef)
		}
		args = append(args, "--")
		if relPath != "" {
			args = append(args, relPath)
		}
		out, err := gitservice.Run(ctx, root, args...)
		if err != nil {
			return ToolOutput{IsError: true, Title: "Git log", Text: fmt.Sprintf("git log failed: %v", err)}
		}
		if strings.TrimSpace(out) == "" {
			out = "(no commits found)"
		}
		shaped, spill := ShapeOutput(out, ec.ScratchDir, "git-log", 16*1024)
		return ToolOutput{Title: "Git log", Text: shaped, SpillPath: spill}

	case "show":
		if ec.Host.IsRemote() {
			return ToolOutput{IsError: true, Title: "Git show", Text: "Git show is currently supported only on local workspaces."}
		}
		relPath, errOut := resolveOptionalPath(true)
		if errOut != nil {
			return *errOut
		}
		ref := strings.TrimSpace(in.Ref)
		if ref == "" {
			ref = "HEAD"
		}
		resolvedRef, err := resolveGitCommitRef(ctx, root, ref)
		if err != nil {
			return ToolOutput{IsError: true, Title: "Git show", Text: "invalid ref: " + err.Error()}
		}
		args := []string{
			"-c", "core.quotepath=false",
			"-c", "diff.noprefix=false",
			"-c", "diff.mnemonicPrefix=false",
			"show", "--no-color", "--no-ext-diff", "--no-textconv",
		}
		if in.StatOnly {
			args = append(args, "--stat")
		}
		args = append(args, resolvedRef, "--")
		if relPath != "" {
			args = append(args, relPath)
		}
		out, err := gitservice.Run(ctx, root, args...)
		if err != nil {
			return ToolOutput{IsError: true, Title: "Git show " + ref, Text: fmt.Sprintf("git show failed: %v", err)}
		}
		if !in.StatOnly {
			out = redactSensitiveDiffHunks(out, ec)
		}
		shaped, spill := ShapeOutput(out, ec.ScratchDir, "git-show", 16*1024)
		return ToolOutput{Title: "Git show " + ref, Text: shaped, SpillPath: spill}

	case "blame":
		if ec.Host.IsRemote() {
			return ToolOutput{IsError: true, Title: "Git blame", Text: "Git blame is currently supported only on local workspaces."}
		}
		if strings.TrimSpace(in.Path) == "" {
			return ToolOutput{IsError: true, Title: "Git blame", Text: `Git action "blame" requires "path".`}
		}
		relPath, errOut := resolveOptionalPath(true)
		if errOut != nil {
			return *errOut
		}
		args := []string{"blame", "--date=short"}
		if in.StartLine > 0 {
			end := in.EndLine
			if end < in.StartLine {
				end = in.StartLine + 199
			}
			if end-in.StartLine >= 400 {
				end = in.StartLine + 399
			}
			args = append(args, fmt.Sprintf("-L%d,%d", in.StartLine, end))
		}
		args = append(args, "--", relPath)
		out, err := gitservice.Run(ctx, root, args...)
		if err != nil {
			return ToolOutput{IsError: true, Title: "Git blame " + relPath, Text: fmt.Sprintf("git blame failed: %v", err)}
		}
		shaped, spill := ShapeOutput(out, ec.ScratchDir, "git-blame", 16*1024)
		return ToolOutput{Title: "Git blame " + relPath, Text: shaped, SpillPath: spill}

	default:
		return ToolOutput{
			IsError: true,
			Title:   "Git",
			Text:    fmt.Sprintf("unsupported Git action %q (expected status, diff, log, show, blame, or branches)", in.Action),
		}
	}
}

func validateGitReadRef(ref string) error {
	if ref == "" || strings.HasPrefix(ref, "-") {
		return fmt.Errorf("ref must not be empty or start with '-'")
	}
	if strings.Contains(ref, ":") {
		return fmt.Errorf("blob/tree syntax (':') is not allowed; pass a commit ref and use the path argument")
	}
	if strings.IndexFunc(ref, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) >= 0 {
		return fmt.Errorf("ref contains invalid whitespace or control characters")
	}
	return nil
}

// resolveGitCommitRef validates ref and verifies via git rev-parse that it
// resolves strictly to a commit object (blocking raw blob/tree reads like HEAD:.env).
func resolveGitCommitRef(ctx context.Context, root, ref string) (string, error) {
	if err := validateGitReadRef(ref); err != nil {
		return "", err
	}
	out, err := gitservice.Run(ctx, root, "rev-parse", "--verify", "--end-of-options", ref+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("ref %q does not resolve to a commit: %w", ref, err)
	}
	sha := strings.TrimSpace(out)
	if sha == "" {
		return "", fmt.Errorf("ref %q resolved to empty commit hash", ref)
	}
	return sha, nil
}

func cleanDiffPathToken(p string) string {
	p = strings.TrimSpace(p)
	p = strings.Trim(p, `"`)
	for _, pref := range []string{"a/", "b/", "i/", "w/", "c/", "o/"} {
		if strings.HasPrefix(p, pref) {
			p = strings.TrimPrefix(p, pref)
			break
		}
	}
	return filepath.ToSlash(p)
}

func diffSectionPaths(headerLine string) []string {
	switch {
	case strings.HasPrefix(headerLine, "diff --git "):
		rest := strings.TrimPrefix(headerLine, "diff --git ")
		if idx := strings.Index(rest, " b/"); idx >= 0 {
			return []string{cleanDiffPathToken(rest[:idx]), cleanDiffPathToken(rest[idx+1:])}
		}
		if idx := strings.Index(rest, ` "b/`); idx >= 0 {
			return []string{cleanDiffPathToken(rest[:idx]), cleanDiffPathToken(rest[idx+1:])}
		}
		fields := strings.Fields(rest)
		out := make([]string, 0, len(fields))
		for _, f := range fields {
			out = append(out, cleanDiffPathToken(f))
		}
		return out
	case strings.HasPrefix(headerLine, "diff --cc "):
		return []string{cleanDiffPathToken(strings.TrimPrefix(headerLine, "diff --cc "))}
	case strings.HasPrefix(headerLine, "diff --combined "):
		return []string{cleanDiffPathToken(strings.TrimPrefix(headerLine, "diff --combined "))}
	}
	return nil
}

func isSensitiveDiffPaths(paths []string) bool {
	for _, p := range paths {
		if p != "" && p != "/dev/null" && acp.IsSensitiveReadPath(p) {
			return true
		}
	}
	return false
}

// redactSensitiveDiffHunks omits patch bodies for sensitive files (such as .env
// or private keys) across standard, renamed, and merge-commit diffs unless
// sensitiveFilePolicy explicitly allows them.
func redactSensitiveDiffHunks(diffText string, ec *ExecContext) string {
	if diffText == "" || ec == nil || ec.BypassPermissions || ec.SensitiveFilePolicy == "allow" {
		return diffText
	}
	lines := strings.Split(diffText, "\n")
	var out []string
	var section []string
	sectionHeader := ""
	sectionSensitive := false
	inDiff := false
	inHunk := false

	flushSection := func() {
		if !inDiff {
			return
		}
		if sectionSensitive {
			out = append(out, sectionHeader, "[diff omitted: sensitive file protected by sensitiveFilePolicy]")
		} else {
			out = append(out, section...)
		}
		section = nil
		sectionHeader = ""
		sectionSensitive = false
		inHunk = false
	}

	for _, line := range lines {
		if strings.HasPrefix(line, "diff --git ") || strings.HasPrefix(line, "diff --cc ") || strings.HasPrefix(line, "diff --combined ") {
			flushSection()
			inDiff = true
			inHunk = false
			sectionHeader = line
			sectionSensitive = isSensitiveDiffPaths(diffSectionPaths(line))
			section = append(section, line)
			continue
		}
		if !inDiff {
			out = append(out, line)
			continue
		}
		if !inHunk && strings.HasPrefix(line, "@@") {
			inHunk = true
		}
		if !sectionSensitive && !inHunk {
			// Defense-in-depth: inspect file headers (--- / +++ / rename / copy)
			// strictly BEFORE the first @@ hunk header so deleted source lines
			// such as `-- path/.env` (rendered as `--- path/.env`) never trigger
			// false redaction on non-sensitive files.
			switch {
			case strings.HasPrefix(line, "--- "):
				if isSensitiveDiffPaths([]string{cleanDiffPathToken(strings.TrimPrefix(line, "--- "))}) {
					sectionSensitive = true
				}
			case strings.HasPrefix(line, "+++ "):
				if isSensitiveDiffPaths([]string{cleanDiffPathToken(strings.TrimPrefix(line, "+++ "))}) {
					sectionSensitive = true
				}
			case strings.HasPrefix(line, "rename from "):
				if isSensitiveDiffPaths([]string{cleanDiffPathToken(strings.TrimPrefix(line, "rename from "))}) {
					sectionSensitive = true
				}
			case strings.HasPrefix(line, "rename to "):
				if isSensitiveDiffPaths([]string{cleanDiffPathToken(strings.TrimPrefix(line, "rename to "))}) {
					sectionSensitive = true
				}
			case strings.HasPrefix(line, "copy from "):
				if isSensitiveDiffPaths([]string{cleanDiffPathToken(strings.TrimPrefix(line, "copy from "))}) {
					sectionSensitive = true
				}
			case strings.HasPrefix(line, "copy to "):
				if isSensitiveDiffPaths([]string{cleanDiffPathToken(strings.TrimPrefix(line, "copy to "))}) {
					sectionSensitive = true
				}
			}
		}
		if !sectionSensitive {
			section = append(section, line)
		}
	}
	flushSection()
	return strings.Join(out, "\n")
}
