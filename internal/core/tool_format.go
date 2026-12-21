package core

import (
	"encoding/json"
	"fmt"
	"net/url"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"dodo/internal/agent/tools"
)

var (
	rawDiffStatParenRe = regexp.MustCompile(`^(.*?)\s+\(\+(\d+)\s+[−-](\d+)\)\s*$`)
	rawDiffStatBareRe  = regexp.MustCompile(`^(.*?)\s+\+(\d+)\s+[−-](\d+)\s*$`)
	bashExitHeaderRe   = regexp.MustCompile(`^Exit code:\s*(-?\d+)\b`)
	grepFileHeaderRe   = regexp.MustCompile(`^---\s+.+\s+---\s*$`)
	grepMatchCountRe   = regexp.MustCompile(`^(\d+)\s+match(?:es)?\b`)
	bashLineCountRe    = regexp.MustCompile(`^\(\+(\d+)\s+more\s+lines\)$`)
)

// FormatToolTitleFromInput extracts a concise human-readable "<Verb> <Target>"
// title from a tool's raw JSON input. Workspace-internal paths are normalized
// to forward-slash relative paths.
func FormatToolTitleFromInput(toolName string, rawInput json.RawMessage, workspaceRoot string) string {
	name := strings.TrimSpace(toolName)
	if name == "" {
		return "Tool"
	}
	trimmed := strings.TrimSpace(string(rawInput))
	var obj map[string]any
	if trimmed != "" && strings.HasPrefix(trimmed, "{") {
		_ = json.Unmarshal([]byte(trimmed), &obj)
	}

	relPath := func(p string) string {
		return displayToolPath(p, workspaceRoot)
	}
	strField := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := obj[k].(string); ok {
				if s := strings.TrimSpace(v); s != "" {
					return s
				}
			}
		}
		return ""
	}
	intField := func(keys ...string) int {
		for _, k := range keys {
			switch v := obj[k].(type) {
			case float64:
				return int(v)
			case int:
				return v
			case json.Number:
				if n, err := v.Int64(); err == nil {
					return int(n)
				}
			}
		}
		return 0
	}

	switch name {
	case "Read":
		p := strField("file_path", "path")
		if p == "" {
			return "Read"
		}
		title := "Read " + relPath(p)
		offset := intField("offset")
		limit := intField("limit")
		if offset > 0 && limit > 0 {
			title += fmt.Sprintf(" L%d-L%d", offset, offset+limit-1)
		} else if offset > 0 {
			title += fmt.Sprintf(" L%d+", offset)
		}
		return title

	case "ReadMany":
		var list []string
		if files, ok := obj["files"].([]any); ok && len(files) > 0 {
			for _, it := range files {
				if m, ok := it.(map[string]any); ok {
					for _, k := range []string{"file_path", "path"} {
						if s, ok := m[k].(string); ok && strings.TrimSpace(s) != "" {
							list = append(list, relPath(strings.TrimSpace(s)))
							break
						}
					}
				}
			}
		}
		if len(list) == 0 {
			if paths, ok := obj["paths"].([]any); ok && len(paths) > 0 {
				for _, it := range paths {
					if s, ok := it.(string); ok && strings.TrimSpace(s) != "" {
						list = append(list, relPath(strings.TrimSpace(s)))
					}
				}
			}
		}
		if len(list) == 1 {
			return "Read " + list[0]
		}
		if len(list) > 1 {
			return fmt.Sprintf("Read %s (+%d)", list[0], len(list)-1)
		}
		return "Read files"

	case "Edit", "MultiEdit":
		if p := strField("file_path", "path"); p != "" {
			return "Edit " + relPath(p)
		}
		return "Edit"

	case "Write":
		if p := strField("file_path", "path"); p != "" {
			return "Write " + relPath(p)
		}
		return "Write"

	case "FileInfo":
		if p := strField("file_path", "path"); p != "" {
			return "FileInfo " + relPath(p)
		}
		return "FileInfo"

	case "Outline":
		if p := strField("file_path", "path"); p != "" {
			return "Outline " + relPath(p)
		}
		return "Outline"

	case "ListDir":
		p := strField("path", "dir", "directory")
		if p == "" {
			p = "."
		} else {
			p = relPath(p)
		}
		return "ListDir " + p

	case "Glob":
		if pat := strField("pattern"); pat != "" {
			return "Glob " + singleLineCompact(pat, 96)
		}
		return "Glob"

	case "Grep":
		pat := strField("pattern")
		if pat == "" {
			return "Grep"
		}
		title := "Grep " + singleLineCompact(pat, 72)
		if p := strField("path"); p != "" {
			title += " in " + relPath(p)
		}
		return title

	case "Bash":
		if cmd := strField("command"); cmd != "" {
			return "Bash " + singleLineCompact(cmd, 120)
		}
		return "Bash"

	case "Exec":
		prog := strField("program")
		var args []string
		if rawArgs, ok := obj["args"].([]any); ok {
			for _, a := range rawArgs {
				if s, ok := a.(string); ok {
					args = append(args, s)
				}
			}
		}
		full := strings.TrimSpace(prog + " " + strings.Join(args, " "))
		if full != "" {
			return "Exec " + singleLineCompact(full, 120)
		}
		return "Exec"

	case "PowerShell":
		if script := strField("script", "command"); script != "" {
			return "PowerShell " + singleLineCompact(script, 120)
		}
		return "PowerShell"

	case "Git":
		sub := strField("subcommand", "command", "action", "op")
		if sub == "" {
			return "Git"
		}
		title := "Git " + sub
		if p := strField("path", "file_path"); p != "" {
			title += " " + relPath(p)
		} else if rawArgs, ok := obj["args"].([]any); ok && len(rawArgs) > 0 {
			var args []string
			for _, a := range rawArgs {
				if s, ok := a.(string); ok && strings.TrimSpace(s) != "" {
					args = append(args, strings.TrimSpace(s))
				}
			}
			if len(args) > 0 {
				title += " " + singleLineCompact(strings.Join(args, " "), 72)
			}
		}
		return title

	case "web_search":
		if q := strField("query"); q != "" {
			return "WebSearch " + singleLineCompact(q, 80)
		}
		return "WebSearch"

	case "web_fetch":
		if rawURL := strField("url"); rawURL != "" {
			return "WebFetch " + compactURLTarget(rawURL)
		}
		return "WebFetch"

	case "load_skill":
		if s := strField("name"); s != "" {
			return "Skill " + s
		}
		return "Skill"

	case "mcp_tool_search":
		if q := strField("query"); q != "" {
			return "MCP Search " + singleLineCompact(q, 72)
		}
		return "MCP Search"

	case "spawn_subagent":
		role := strField("role")
		task := singleLineCompact(strField("prompt", "task", "instruction"), 72)
		switch {
		case role != "" && task != "":
			return "Agent " + role + " · " + task
		case role != "" && task == "":
			return "Agent " + role
		case task != "":
			return "Agent " + task
		default:
			return "Agent"
		}

	case "update_plan":
		return "Plan"

	case "Inbox":
		if act := strField("action"); act != "" {
			return "Inbox " + act
		}
		return "Inbox"
	}

	if strings.HasPrefix(name, "mcp__") {
		rest := strings.TrimPrefix(name, "mcp__")
		if srv, tool, ok := strings.Cut(rest, "__"); ok && srv != "" && tool != "" {
			return "MCP " + srv + "/" + tool
		}
	}

	return name
}

// NormalizeToolTitle cleans up raw tool titles for human-facing transcript display,
// falling back to FormatToolTitleFromInput when the title is empty or just the bare tool name.
func NormalizeToolTitle(toolName, rawTitle string, rawInput json.RawMessage, workspaceRoot string, isError bool) string {
	title := strings.TrimSpace(rawTitle)
	name := strings.TrimSpace(toolName)
	if title == "" || strings.EqualFold(title, name) || (name == "Bash" && title == "Run") {
		fromInput := FormatToolTitleFromInput(name, rawInput, workspaceRoot)
		if fromInput != "" {
			title = fromInput
		} else if title == "" {
			title = name
		}
	}

	switch {
	case strings.HasPrefix(title, "Run (bg): "):
		title = "Bash (bg) " + strings.TrimSpace(strings.TrimPrefix(title, "Run (bg): "))
	case strings.HasPrefix(title, "Run: "):
		title = "Bash " + strings.TrimSpace(strings.TrimPrefix(title, "Run: "))
	case strings.HasPrefix(title, "load_skill "):
		title = "Skill " + strings.TrimSpace(strings.TrimPrefix(title, "load_skill "))
	case title == "load_skill":
		title = "Skill"
	case strings.HasPrefix(title, "mcp_tool_search "):
		title = "MCP Search " + strings.TrimSpace(strings.TrimPrefix(title, "mcp_tool_search "))
	case title == "mcp_tool_search":
		title = "MCP Search"
	case strings.HasPrefix(title, "Subagent["):
		if end := strings.IndexByte(title, ']'); end > len("Subagent[") {
			role := title[len("Subagent["):end]
			rest := strings.TrimSpace(title[end+1:])
			if rest != "" {
				title = "Agent " + role + " · " + rest
			} else {
				title = "Agent " + role
			}
		}
	}

	if !isError && (name == "Bash" || name == "Exec" || name == "PowerShell" || strings.HasPrefix(title, "Bash ") || strings.HasPrefix(title, "Exec ") || strings.HasPrefix(title, "PowerShell ")) {
		title = strings.TrimSuffix(title, " (exit 0)")
	}

	// Normalize diff stat suffix "(+A -R)" or "+A -R" -> "  +A −R" (unicode minus)
	// only for file-editing tools so commands like `Bash echo +1 -2` stay untouched.
	isFileEdit := name == "Edit" || name == "MultiEdit" || name == "Write" ||
		strings.HasPrefix(title, "Edit ") || strings.HasPrefix(title, "MultiEdit ") || strings.HasPrefix(title, "Write ")
	if isFileEdit {
		if m := rawDiffStatParenRe.FindStringSubmatch(title); len(m) == 4 {
			title = fmt.Sprintf("%s  +%s −%s", strings.TrimSpace(m[1]), m[2], m[3])
		} else if m := rawDiffStatBareRe.FindStringSubmatch(title); len(m) == 4 {
			title = fmt.Sprintf("%s  +%s −%s", strings.TrimSpace(m[1]), m[2], m[3])
		}
	}

	return title
}

// SummarizeToolResult separates the LLM-facing ToolOutput text into a concise
// 1-line human summary (for collapsed tool rows) and a boilerplate-stripped detail body.
func SummarizeToolResult(toolName, rawText, termTail string, diffs []tools.FileDiff, isError bool) (summary string, cleanDetail string) {
	normRaw := strings.ReplaceAll(rawText, "\r\n", "\n")
	trimmedRaw := strings.TrimSpace(normRaw)

	switch toolName {
	case "Bash", "Exec", "PowerShell":
		return summarizeCommandResult(normRaw, termTail, isError)

	case "Read", "ReadMany":
		if isError {
			return firstMeaningfulLine(trimmedRaw, 100), trimmedRaw
		}
		if strings.HasPrefix(trimmedRaw, "Image ") {
			first := firstMeaningfulLine(trimmedRaw, 100)
			return first, trimmedRaw
		}
		if trimmedRaw == "" {
			return "Empty file", ""
		}
		lines := strings.Split(trimmedRaw, "\n")
		count := 0
		for _, ln := range lines {
			t := strings.TrimSpace(ln)
			if t == "" {
				continue
			}
			if strings.HasPrefix(t, "[") && strings.Contains(t, " | ") && strings.HasSuffix(t, "]") {
				continue
			}
			if strings.HasPrefix(t, "… truncated") || strings.HasPrefix(t, "... (") || strings.HasPrefix(t, "Showing lines ") {
				continue
			}
			count++
		}
		if count == 0 {
			return "Empty file", trimmedRaw
		}
		if count == 1 {
			return "Read 1 line", trimmedRaw
		}
		return fmt.Sprintf("Read %d lines", count), trimmedRaw

	case "Grep":
		if isError {
			return firstMeaningfulLine(trimmedRaw, 100), trimmedRaw
		}
		if strings.HasPrefix(trimmedRaw, "No matches found") {
			return "No matches", trimmedRaw
		}
		if trimmedRaw == "" {
			return "No matches", ""
		}
		fileSet := make(map[string]struct{})
		matchLines := 0
		sawFileHeaders := false
		sawCountMode := false
		countTotal := 0
		countFiles := 0
		plainFileLines := 0
		nonSkipLines := 0
		for _, ln := range strings.Split(trimmedRaw, "\n") {
			t := strings.TrimSpace(ln)
			if t == "" {
				continue
			}
			if grepFileHeaderRe.MatchString(t) {
				sawFileHeaders = true
				fileSet[t] = struct{}{}
				continue
			}
			if strings.HasPrefix(t, "...") || strings.HasPrefix(t, "…") || strings.HasPrefix(t, "(") {
				continue
			}
			if m := grepMatchCountRe.FindStringSubmatch(t); len(m) == 2 {
				continue
			}
			nonSkipLines++
			if !sawFileHeaders {
				colonIdx := grepSplitColon(t)
				if colonIdx < 0 {
					plainFileLines++
					continue
				}
				if colonIdx > 0 && !strings.ContainsAny(t[:colonIdx], " \t") {
					prefix := t[:colonIdx]
					rest := t[colonIdx+1:]
					if _, err := strconv.Atoi(prefix); err != nil {
						if !strings.ContainsRune(rest, ':') {
							if c, cErr := strconv.Atoi(rest); cErr == nil && c >= 0 {
								sawCountMode = true
								countTotal += c
								countFiles++
								continue
							}
						}
						fileSet[prefix] = struct{}{}
					}
				}
			}
			matchLines++
		}
		// files_with_matches (default Grep output): plain filename list without colons.
		if !sawFileHeaders && nonSkipLines > 0 && plainFileLines == nonSkipLines {
			if plainFileLines == 1 {
				return "1 file matched", trimmedRaw
			}
			return fmt.Sprintf("%d files matched", plainFileLines), trimmedRaw
		}
		// count mode: every line is "path:count".
		if !sawFileHeaders && sawCountMode && matchLines == 0 && plainFileLines == 0 {
			switch {
			case countTotal == 1 && countFiles == 1:
				return "1 match in 1 file", trimmedRaw
			case countFiles == 1:
				return fmt.Sprintf("%d matches in 1 file", countTotal), trimmedRaw
			default:
				return fmt.Sprintf("%d matches in %d files", countTotal, countFiles), trimmedRaw
			}
		}
		nFiles := len(fileSet)
		switch {
		case matchLines > 0 && nFiles > 1:
			return fmt.Sprintf("%d matches in %d files", matchLines, nFiles), trimmedRaw
		case matchLines > 0 && nFiles == 1:
			if matchLines == 1 {
				return "1 match in 1 file", trimmedRaw
			}
			return fmt.Sprintf("%d matches in 1 file", matchLines), trimmedRaw
		case nFiles > 0:
			if nFiles == 1 {
				return "1 file matched", trimmedRaw
			}
			return fmt.Sprintf("%d files matched", nFiles), trimmedRaw
		default:
			return firstMeaningfulLine(trimmedRaw, 100), trimmedRaw
		}

	case "Glob":
		if isError {
			return firstMeaningfulLine(trimmedRaw, 100), trimmedRaw
		}
		if strings.HasPrefix(trimmedRaw, "No files found") || trimmedRaw == "" {
			return "No files", trimmedRaw
		}
		n := countNonEmptyEntries(trimmedRaw)
		if n == 1 {
			return "1 file", trimmedRaw
		}
		return fmt.Sprintf("%d files", n), trimmedRaw

	case "ListDir":
		if isError {
			return firstMeaningfulLine(trimmedRaw, 100), trimmedRaw
		}
		if trimmedRaw == "" || strings.HasPrefix(strings.ToLower(trimmedRaw), "(empty") {
			return "Empty directory", trimmedRaw
		}
		n := countNonEmptyEntries(trimmedRaw)
		if n == 1 {
			return "1 entry", trimmedRaw
		}
		return fmt.Sprintf("%d entries", n), trimmedRaw

	case "Outline":
		if isError {
			return firstMeaningfulLine(trimmedRaw, 100), trimmedRaw
		}
		if trimmedRaw == "" {
			return "No symbols", ""
		}
		n := countNonEmptyEntries(trimmedRaw)
		if n == 1 {
			return "1 symbol", trimmedRaw
		}
		return fmt.Sprintf("%d symbols", n), trimmedRaw

	case "Edit", "MultiEdit", "Write":
		if len(diffs) > 0 && !isError {
			totalAdd, totalRem := 0, 0
			for _, d := range diffs {
				totalAdd += d.Added
				totalRem += d.Removed
			}
			return fmt.Sprintf("Updated +%d −%d", totalAdd, totalRem), trimmedRaw
		}
		if strings.Contains(trimmedRaw, "No changes written") || strings.Contains(trimmedRaw, "already has this content") {
			return "No changes", trimmedRaw
		}
		if isError {
			return firstMeaningfulLine(trimmedRaw, 100), trimmedRaw
		}
		return firstMeaningfulLine(trimmedRaw, 100), trimmedRaw

	default:
		if trimmedRaw == "" {
			if strings.TrimSpace(termTail) != "" {
				tail := strings.TrimSpace(strings.ReplaceAll(termTail, "\r\n", "\n"))
				return lastMeaningfulLine(tail, 100), tail
			}
			return "", ""
		}
		return firstMeaningfulLine(trimmedRaw, 100), trimmedRaw
	}
}

func summarizeCommandResult(normRaw, termTail string, isError bool) (summary string, cleanDetail string) {
	exitCode := 0
	hasExit := false
	var diagnostics []string
	outBody := normRaw

	// Strip the LLM-facing command_tool.go boilerplate:
	//   Command: ...
	//   Exit code: N (elapsed: ...)
	//   [Warning: ...]
	//   [Full raw output saved to ...]
	//   [Note: raw spill file ...]
	//
	//   Output:
	//   <body>
	if strings.HasPrefix(normRaw, "Command: ") {
		lines := strings.Split(normRaw, "\n")
		i := 1 // skip "Command: ..."
		if i < len(lines) {
			if m := bashExitHeaderRe.FindStringSubmatch(lines[i]); len(m) == 2 {
				if code, err := strconv.Atoi(m[1]); err == nil {
					exitCode = code
					hasExit = true
				}
				if strings.Contains(lines[i], "TIMED OUT") {
					diagnostics = append(diagnostics, "TIMED OUT")
				}
				if sigIdx := strings.Index(lines[i], "terminated by signal: "); sigIdx >= 0 {
					sigPart := lines[i][sigIdx:]
					if comma := strings.IndexAny(sigPart, ",)"); comma >= 0 {
						sigPart = sigPart[:comma]
					}
					diagnostics = append(diagnostics, strings.TrimSpace(sigPart))
				}
				i++
			}
		}
		for i < len(lines) {
			t := strings.TrimSpace(lines[i])
			if t == "" {
				i++
				continue
			}
			if t == "Output:" {
				i++
				break
			}
			if t == "(no output)" {
				i = len(lines)
				break
			}
			if strings.HasPrefix(t, "Warning:") ||
				strings.HasPrefix(t, "Full raw output saved to ") ||
				strings.HasPrefix(t, "Note: raw spill file ") {
				diagnostics = append(diagnostics, t)
				i++
				continue
			}
			break
		}
		if i < len(lines) {
			outBody = strings.Join(lines[i:], "\n")
		} else {
			outBody = ""
		}
	}

	outBody = strings.TrimSpace(outBody)
	if outBody == "(no output)" {
		outBody = ""
	}

	var detailParts []string
	if len(diagnostics) > 0 {
		detailParts = append(detailParts, strings.Join(diagnostics, "\n"))
	}
	if outBody != "" {
		detailParts = append(detailParts, outBody)
	} else if strings.TrimSpace(termTail) != "" && isError {
		detailParts = append(detailParts, strings.TrimSpace(strings.ReplaceAll(termTail, "\r\n", "\n")))
	}
	cleanDetail = strings.Join(detailParts, "\n")

	var nonEmpty []string
	sourceForSummary := outBody
	if sourceForSummary == "" && strings.TrimSpace(termTail) != "" {
		sourceForSummary = strings.ReplaceAll(termTail, "\r\n", "\n")
	}
	for _, ln := range strings.Split(sourceForSummary, "\n") {
		if t := strings.TrimSpace(ln); t != "" {
			if bashLineCountRe.MatchString(t) {
				continue
			}
			nonEmpty = append(nonEmpty, t)
		}
	}

	if isError {
		var errLine string
		if len(nonEmpty) > 0 {
			errLine = compactOneLine(nonEmpty[len(nonEmpty)-1], 88)
			if len(nonEmpty) == 1 && strings.HasPrefix(nonEmpty[0], "Command failed to start:") {
				errLine = compactOneLine(nonEmpty[0], 100)
			}
		} else if len(diagnostics) > 0 {
			errLine = compactOneLine(diagnostics[0], 88)
		}
		switch {
		case hasExit && exitCode != 0 && errLine != "":
			summary = fmt.Sprintf("exit %d · %s", exitCode, errLine)
		case hasExit && exitCode != 0:
			summary = fmt.Sprintf("exit %d", exitCode)
		case errLine != "":
			summary = errLine
		default:
			summary = "failed"
		}
		return summary, cleanDetail
	}

	if len(nonEmpty) == 0 {
		if len(diagnostics) > 0 {
			return compactOneLine(diagnostics[0], 100), cleanDetail
		}
		return "", cleanDetail
	}
	if len(nonEmpty) == 1 {
		return compactOneLine(nonEmpty[0], 100), cleanDetail
	}
	return fmt.Sprintf("%s (+%d lines)", compactOneLine(nonEmpty[len(nonEmpty)-1], 84), len(nonEmpty)-1), cleanDetail
}

func grepSplitColon(s string) int {
	offset := 0
	// Skip a Windows drive-letter colon such as "C:/tmp/a.go" or "C:\tmp\a.go".
	if len(s) >= 3 && ((s[0] >= 'a' && s[0] <= 'z') || (s[0] >= 'A' && s[0] <= 'Z')) && s[1] == ':' && (s[2] == '/' || s[2] == '\\') {
		offset = 2
	}
	if idx := strings.IndexByte(s[offset:], ':'); idx >= 0 {
		return offset + idx
	}
	return -1
}

func displayToolPath(p, workspaceRoot string) string {
	s := strings.TrimSpace(p)
	if s == "" {
		return ""
	}
	// Handle POSIX absolute paths directly so Windows hosts and Remote-SSH Linux
	// workspaces normalize identically.
	if workspaceRoot != "" && strings.HasPrefix(workspaceRoot, "/") && strings.HasPrefix(s, "/") {
		rootClean := path.Clean(workspaceRoot)
		sClean := path.Clean(s)
		if sClean == rootClean {
			return "."
		}
		if rootClean == "/" {
			return strings.TrimPrefix(sClean, "/")
		}
		if strings.HasPrefix(sClean, rootClean+"/") {
			return strings.TrimPrefix(sClean, rootClean+"/")
		}
	}
	if workspaceRoot != "" && filepath.IsAbs(s) {
		if rel, err := filepath.Rel(workspaceRoot, s); err == nil && rel != "" {
			relSlash := filepath.ToSlash(rel)
			if relSlash != ".." && !strings.HasPrefix(relSlash, "../") {
				return relSlash
			}
		}
	}
	s = filepath.ToSlash(s)
	s = strings.TrimPrefix(s, "./")
	if s == "" {
		return "."
	}
	return s
}

func compactURLTarget(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Host == "" {
		return singleLineCompact(rawURL, 72)
	}
	out := u.Host + u.Path
	return singleLineCompact(strings.TrimSuffix(out, "/"), 72)
}

func singleLineCompact(s string, maxRunes int) string {
	s = strings.Join(strings.Fields(s), " ")
	return truncateRunes(s, maxRunes)
}

func compactOneLine(s string, maxRunes int) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\t", " "))
	return truncateRunes(s, maxRunes)
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	if maxRunes == 1 {
		return "…"
	}
	var b strings.Builder
	count := 0
	for _, r := range s {
		if count >= maxRunes-1 {
			break
		}
		b.WriteRune(r)
		count++
	}
	b.WriteRune('…')
	return b.String()
}

func firstMeaningfulLine(text string, maxRunes int) string {
	for _, ln := range strings.Split(text, "\n") {
		t := strings.TrimSpace(ln)
		if t == "" {
			continue
		}
		lower := strings.ToLower(t)
		if strings.Contains(lower, "results (untrusted snippets") {
			continue
		}
		return compactOneLine(t, maxRunes)
	}
	return ""
}

func lastMeaningfulLine(text string, maxRunes int) string {
	lines := strings.Split(text, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if t := strings.TrimSpace(lines[i]); t != "" {
			return compactOneLine(t, maxRunes)
		}
	}
	return ""
}

func countNonEmptyEntries(text string) int {
	n := 0
	for _, ln := range strings.Split(text, "\n") {
		t := strings.TrimSpace(ln)
		if t == "" {
			continue
		}
		if strings.HasPrefix(t, "... (") || strings.HasPrefix(t, "… truncated") {
			continue
		}
		n++
	}
	return n
}
