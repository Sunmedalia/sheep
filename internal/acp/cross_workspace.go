package acp

import (
	"fmt"
	"os"
	stdpath "path"
	"path/filepath"
	"strings"
)

const maxCrossWorkspaceDepth = 4

// DetectCrossWorkspaceCommand conservatively reports whether a shell command
// executed from workspaceRoot references, navigates to, executes from, or
// redirects to any path outside workspaceRoot (or uses opaque shell execution
// whose target paths cannot be statically verified).
func DetectCrossWorkspaceCommand(command, workspaceRoot string) (bool, string) {
	return DetectCrossWorkspaceCommandInDir(command, workspaceRoot, workspaceRoot)
}

// DetectCrossWorkspaceExecInDir evaluates an argv-based direct execution
// (program + literal args) without POSIX shell comment/quote tokenization.
func DetectCrossWorkspaceExecInDir(program string, args []string, workspaceRoot, execCWD string) (bool, string) {
	roots := collectWorkspaceRoots(workspaceRoot)
	primaryRoot := primaryWorkspaceRoot(workspaceRoot)
	startDir, outsideCWD := resolveStartDir(execCWD, primaryRoot, roots)
	if outsideCWD {
		return true, "working directory outside workspace: " + strings.TrimSpace(execCWD)
	}
	segs := argvToSegments(program, args, false)
	if len(segs) == 0 {
		return false, ""
	}
	return detectCrossWorkspaceSegments(segs, startDir, roots, 0, nil)
}

func argvToSegments(program string, args []string, lower bool) []shellSegment {
	prog := strings.TrimSpace(program)
	if prog == "" {
		return nil
	}
	if lower {
		prog = strings.ToLower(prog)
	}
	tokens := make([]shellToken, 0, 1+len(args))
	tokens = append(tokens, shellToken{text: prog})
	for _, a := range args {
		if lower {
			a = strings.ToLower(a)
		}
		tokens = append(tokens, shellToken{text: a})
	}
	return []shellSegment{{tokens: tokens}}
}

// DetectCrossWorkspaceCommandInDir behaves like DetectCrossWorkspaceCommand
// while resolving relative paths and symlinks against execCWD (the actual
// working directory the command will run in).
func DetectCrossWorkspaceCommandInDir(command, workspaceRoot, execCWD string) (bool, string) {
	return detectCommandInRoots(command, workspaceRoot, execCWD, collectWorkspaceRoots(workspaceRoot))
}

func detectCommandInRoots(command, workspaceRoot, execCWD string, roots []string) (bool, string) {
	trimmed := strings.TrimSpace(command)
	if trimmed == "" {
		return false, ""
	}
	primaryRoot := primaryWorkspaceRoot(workspaceRoot)
	startDir, outsideCWD := resolveStartDir(execCWD, primaryRoot, roots)
	if outsideCWD {
		return true, "working directory outside workspace: " + strings.TrimSpace(execCWD)
	}
	return detectCrossWorkspace(trimmed, startDir, roots, 0, nil)
}

// ExtractCrossWorkspacePaths returns canonicalized external paths explicitly
// referenced by command (and execCWD if outside workspaceRoot), resolving all
// relative paths against the actual execution directory so sandbox write
// allowances match the explicit external targets.
func ExtractCrossWorkspacePaths(command, workspaceRoot, execCWD string) []string {
	roots := collectWorkspaceRoots(workspaceRoot)
	primaryRoot := primaryWorkspaceRoot(workspaceRoot)
	var raw []string
	startDir, outsideCWD := resolveStartDir(execCWD, primaryRoot, roots)
	if outsideCWD && startDir != "" {
		raw = append(raw, startDir)
	}
	trimmed := strings.TrimSpace(command)
	if trimmed != "" {
		detectCrossWorkspace(trimmed, startDir, roots, 0, &raw)
	}
	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, p := range raw {
		p = strings.TrimSpace(p)
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return out
}

func primaryWorkspaceRoot(workspaceRoot string) string {
	ws := strings.TrimSpace(workspaceRoot)
	if ws == "" {
		return ""
	}
	if abs, err := filepath.Abs(ws); err == nil {
		ws = abs
	}
	return filepath.Clean(ws)
}

func resolveStartDir(execCWD, primaryRoot string, roots []string) (startDir string, outside bool) {
	cwd := strings.TrimSpace(execCWD)
	if cwd == "" {
		return primaryRoot, false
	}
	if isAbsolutePathToken(cwd) {
		cand := canonicalBestEffortWithDangling(cwd)
		if cand == "" {
			cand = filepath.Clean(cwd)
		}
		return cand, !matchesAnyRoot(cleanCrossPath(cand), roots)
	}
	if primaryRoot == "" {
		return "", hasParentEscape(cwd, "")
	}
	cand := canonicalBestEffortWithDangling(filepath.Join(primaryRoot, filepath.FromSlash(cwd)))
	if cand == "" {
		cand = filepath.Clean(filepath.Join(primaryRoot, filepath.FromSlash(cwd)))
	}
	return cand, !matchesAnyRoot(cleanCrossPath(cand), roots)
}

func canonicalBestEffort(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if p == "~" {
				p = home
			} else {
				p = filepath.Join(home, p[2:])
			}
		}
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	p = filepath.Clean(p)
	if real, err := filepath.EvalSymlinks(p); err == nil && real != "" {
		return filepath.Clean(real)
	}
	cur := p
	var tail []string
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return p
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
		if real, err := filepath.EvalSymlinks(cur); err == nil && real != "" {
			for i := len(tail) - 1; i >= 0; i-- {
				real = filepath.Join(real, tail[i])
			}
			return filepath.Clean(real)
		}
	}
}

func collectWorkspaceRoots(workspaceRoot string) []string {
	ws := strings.TrimSpace(workspaceRoot)
	if ws == "" {
		return nil
	}
	seen := make(map[string]bool, 4)
	var roots []string
	add := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		cleaned := cleanCrossPath(p)
		if cleaned != "" && !seen[cleaned] {
			seen[cleaned] = true
			roots = append(roots, cleaned)
		}
	}
	add(ws)
	if abs, err := filepath.Abs(ws); err == nil {
		add(abs)
		if real, err := filepath.EvalSymlinks(abs); err == nil {
			add(real)
		}
	}
	if real, err := filepath.EvalSymlinks(ws); err == nil {
		add(real)
	}
	return roots
}

func cleanCrossPath(p string) string {
	if isWindowsDrivePath(p) || strings.HasPrefix(p, `\\`) {
		p = strings.ReplaceAll(p, `\`, "/")
		return stdpath.Clean(p)
	}
	return stdpath.Clean(strings.ReplaceAll(p, `\`, "/"))
}

func isWithinAnyWorkspaceRoot(candidate string, roots []string) bool {
	if len(roots) == 0 || strings.TrimSpace(candidate) == "" {
		return false
	}
	cand := cleanCrossPath(candidate)
	// Canonicalize through any existing symlinked ancestor (and dangling leaf
	// symlinks) so both existing and not-yet-created targets under a symlink
	// pointing outside the workspace cannot bypass detection, while macOS
	// /var vs /private/var aliases resolve cleanly.
	if resolved := canonicalBestEffortWithDangling(candidate); resolved != "" {
		rc := cleanCrossPath(resolved)
		if rc != cand {
			return matchesAnyRoot(rc, roots)
		}
	}
	return matchesAnyRoot(cand, roots)
}

func canonicalBestEffortWithDangling(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	p = filepath.Clean(p)
	if real, err := filepath.EvalSymlinks(p); err == nil && real != "" {
		return filepath.Clean(real)
	}
	cur := p
	var tail []string
	for {
		if info, lerr := os.Lstat(cur); lerr == nil && info.Mode()&os.ModeSymlink != 0 {
			if linkTarget, rerr := os.Readlink(cur); rerr == nil && linkTarget != "" {
				resolvedLink := linkTarget
				if !filepath.IsAbs(resolvedLink) {
					resolvedLink = filepath.Join(filepath.Dir(cur), resolvedLink)
				}
				full := canonicalBestEffort(resolvedLink)
				for i := len(tail) - 1; i >= 0; i-- {
					full = filepath.Join(full, tail[i])
				}
				return filepath.Clean(full)
			}
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return p
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
		if real, err := filepath.EvalSymlinks(cur); err == nil && real != "" {
			for i := len(tail) - 1; i >= 0; i-- {
				real = filepath.Join(real, tail[i])
			}
			return filepath.Clean(real)
		}
	}
}

func matchesAnyRoot(cand string, roots []string) bool {
	candLower := strings.ToLower(cand)
	for _, root := range roots {
		if root == "/" {
			if strings.HasPrefix(cand, "/") {
				return true
			}
			continue
		}
		if isWindowsDrivePath(root) {
			rl := strings.ToLower(root)
			if candLower == rl || strings.HasPrefix(candLower, rl+"/") {
				return true
			}
			continue
		}
		if cand == root || strings.HasPrefix(cand, root+"/") {
			return true
		}
	}
	return false
}

func normalizeShellPreserveCase(command string) string {
	s := strings.ReplaceAll(command, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	// POSIX shell removes backslash-newline continuations completely.
	s = strings.ReplaceAll(s, "\\\n", "")
	return s
}

func detectCrossWorkspace(command, startDir string, roots []string, depth int, collect *[]string) (bool, string) {
	if depth > maxCrossWorkspaceDepth {
		return true, "deeply nested shell command"
	}
	norm := normalizeShellPreserveCase(command)
	collapsedLower := collapseShellWhitespace(strings.ToLower(norm))

	// 1. Opaque shell execution whose target paths cannot be verified statically.
	if collect == nil {
		if reason := remoteSubstitutionExecReason(collapsedLower); reason != "" {
			return true, reason
		}
		if hasRemoteScriptFetch(collapsedLower) && pipesIntoShell(collapsedLower) {
			return true, "piped remote script execution"
		}
		if reason := opaqueCrossWorkspaceReason(collapsedLower); reason != "" {
			return true, reason
		}
	}

	// 2. Recursively inspect command substitutions $(...) / `...` and process
	// substitutions <(...) / >(...) outside single quotes.
	for _, sub := range extractShellSubstitutions(norm) {
		if ok, reason := detectCrossWorkspace(sub, startDir, roots, depth+1, collect); ok && collect == nil {
			return true, "command substitution: " + reason
		}
	}

	// 3. Parse into shell segments preserving quote metadata and track actual exec dir.
	segments := tokenizeShellSegments(norm)
	return detectCrossWorkspaceSegments(segments, startDir, roots, depth, collect)
}

func detectCrossWorkspaceSegments(segments []shellSegment, startDir string, roots []string, depth int, collect *[]string) (bool, string) {
	recordPath := func(p string) {
		if collect != nil && strings.TrimSpace(p) != "" {
			*collect = append(*collect, p)
		}
	}
	hasXargs := false
	for _, s := range segments {
		for _, tok := range s.tokens {
			if normalizeRiskBinName(strings.ToLower(tok.text)) == "xargs" {
				hasXargs = true
				break
			}
		}
		if hasXargs {
			break
		}
	}
	currentDir := startDir
	var dirStack []string
	for _, seg := range segments {
		if seg.parenOpen {
			dirStack = append(dirStack, currentDir)
		}
		if seg.parenClose {
			if len(dirStack) > 0 {
				currentDir = dirStack[len(dirStack)-1]
				dirStack = dirStack[:len(dirStack)-1]
			} else {
				currentDir = startDir
			}
		} else if seg.resetCWD {
			currentDir = startDir
		}
		// Check redirection targets first (always explicit path arguments).
		for _, redir := range seg.redirects {
			if redir.target == "" {
				continue
			}
			for _, cand := range expandCrossTokenCandidates(redir.target, redir.hasUnquotedBrace) {
				if ok, reason, extPath := checkCrossWorkspaceTokenQuoted(cand, redir.singleQuoted, redir.startsQuoted, currentDir, roots, false, true); ok {
					recordPath(extPath)
					if collect == nil {
						return true, fmt.Sprintf("redirection outside workspace (%s): %s", reason, redir.target)
					}
				}
			}
		}
		if len(seg.tokens) == 0 {
			continue
		}

		// Skip leading KEY=VALUE env assignments, inspecting their values.
		idx := 0
		for idx < len(seg.tokens) && isShellEnvAssign(seg.tokens[idx].text) {
			k, v, _ := strings.Cut(seg.tokens[idx].text, "=")
			if !isBenignEnvAssign(k, v) {
				for _, cand := range expandCrossTokenCandidates(v, seg.tokens[idx].hasUnquotedBrace) {
					if ok, reason, extPath := checkCrossWorkspaceTokenQuoted(cand, seg.tokens[idx].singleQuoted, seg.tokens[idx].startsQuoted, currentDir, roots, false, false); ok {
						recordPath(extPath)
						if collect == nil {
							return true, fmt.Sprintf("env %s references path outside workspace (%s)", k, reason)
						}
					}
				}
			}
			idx++
		}
		if idx >= len(seg.tokens) {
			continue
		}

		// Unwrap transparent wrappers (env, command, exec, time, nice, nohup, timeout, etc.).
		for idx < len(seg.tokens) {
			binName := normalizeRiskBinName(strings.ToLower(seg.tokens[idx].text))
			if binName == "sudo" || binName == "doas" || binName == "su" {
				if collect == nil {
					return true, "privilege escalation operates outside workspace"
				}
				idx++
				continue
			}
			if !isTransparentWrapper(binName) {
				break
			}
			idx++
			// Skip wrapper flags and KEY=VALUE args (checking any path values).
			for idx < len(seg.tokens) {
				tok := seg.tokens[idx]
				if tok.text == "--" {
					idx++
					break
				}
				if binName == "env" && isShellEnvAssign(tok.text) {
					k, v, _ := strings.Cut(tok.text, "=")
					if !isBenignEnvAssign(k, v) {
						for _, cand := range expandCrossTokenCandidates(v, tok.hasUnquotedBrace) {
							if ok, reason, extPath := checkCrossWorkspaceTokenQuoted(cand, tok.singleQuoted, tok.startsQuoted, currentDir, roots, false, false); ok {
								recordPath(extPath)
								if collect == nil {
									return true, fmt.Sprintf("env %s references path outside workspace (%s)", k, reason)
								}
							}
						}
					}
					idx++
					continue
				}
				if strings.HasPrefix(tok.text, "-") {
					if ok, reason, extPath := checkFlagToken(tok.text, tok.singleQuoted, currentDir, roots); ok {
						recordPath(extPath)
						if collect == nil {
							return true, reason
						}
					}
					idx++
					if wrapperFlagTakesValue(binName, tok.text) && idx < len(seg.tokens) {
						valTok := seg.tokens[idx]
						for _, cand := range expandCrossTokenCandidates(valTok.text, valTok.hasUnquotedBrace) {
							if ok, reason, extPath := checkCrossWorkspaceTokenQuoted(cand, valTok.singleQuoted, valTok.startsQuoted, currentDir, roots, false, false); ok {
								recordPath(extPath)
								if collect == nil {
									return true, reason
								}
							}
						}
						idx++
					}
					continue
				}
				// timeout takes duration as first positional argument.
				if binName == "timeout" && isDurationLike(tok.text) {
					idx++
					continue
				}
				break
			}
		}
		if idx >= len(seg.tokens) {
			continue
		}

		cmdTok := seg.tokens[idx]
		args := seg.tokens[idx+1:]
		binLower := normalizeRiskBinName(strings.ToLower(cmdTok.text))
		canonBin := canonicalInterpreter(binLower)

		// Command executable itself pointing outside workspace (allow standard system
		// binaries in command position only, e.g. /usr/bin/env, /opt/homebrew/bin/go).
		for _, cand := range expandCrossTokenCandidates(cmdTok.text, cmdTok.hasUnquotedBrace) {
			if ok, reason, extPath := checkCrossWorkspaceTokenQuoted(cand, cmdTok.singleQuoted, cmdTok.startsQuoted, currentDir, roots, true, false); ok {
				recordPath(extPath)
				if collect == nil {
					return true, fmt.Sprintf("command outside workspace (%s): %s", reason, cmdTok.text)
				}
			}
		}

		// Directory-changing builtins: cd / pushd.
		if binLower == "cd" || binLower == "pushd" {
			target, hasTarget := firstCDTarget(args)
			if !hasTarget {
				if collect == nil {
					return true, binLower + " without arguments navigates to home directory"
				}
				if home, err := os.UserHomeDir(); err == nil && home != "" {
					currentDir = canonicalBestEffort(home)
				}
				continue
			}
			if target.text == "-" {
				if collect == nil {
					return true, binLower + " - navigates to previous directory (may be outside workspace)"
				}
				continue
			}
			nextDir, outside, reason, extPath := resolveVirtualCD(target.text, target.singleQuoted, target.startsQuoted, currentDir, roots)
			if outside {
				recordPath(extPath)
				if collect == nil {
					return true, fmt.Sprintf("%s outside workspace (%s): %s", binLower, reason, target.text)
				}
				if nextDir != "" {
					currentDir = nextDir
				}
				continue
			}
			currentDir = nextDir
			continue
		}

		// Nested shell (`bash -c "..."`, `sh -lc '...'`, `eval "..."`): recursively inspect.
		if innerCmd, ok := extractNestedShellCommand(binLower, canonBin, args); ok {
			if xws, reason := detectCrossWorkspace(innerCmd, currentDir, roots, depth+1, collect); xws && collect == nil {
				return true, "nested shell: " + reason
			}
		}

		// Inline interpreter code (`python3 -c "..."`, `node -e "..."`, `perl -e ...`, etc.):
		// scan inline code strings for external path references or home/chdir escapes.
		lowerArgStrs := make([]string, len(args))
		for i, a := range args {
			lowerArgStrs[i] = strings.ToLower(a.text)
		}
		if hasInlineProgram(binLower, lowerArgStrs) {
			if xws, reason := inspectInlineInterpreterArgs(args, currentDir, roots, collect); xws && collect == nil {
				return true, "inline interpreter: " + reason
			}
		}

		// Determine which argument indices are regex/filter/script literals (not file paths)
		// for common search/text tools (grep, rg, sed, awk, jq, cut, tr, go test -run, gh api)
		// to avoid false positives on patterns like `rg '/api/v1' internal/`.
		skipArgIdx := nonPathPatternArgIndices(binLower, args, hasXargs)

		for i, tok := range args {
			if skipArgIdx[i] {
				// Even when a sed/awk script is skipped as a regex/filter literal,
				// still inspect embedded file I/O targets (`sed 'r /etc/passwd'`,
				// `sed 's/a/b/w /tmp/x'`, `awk 'BEGIN{getline x < "/etc/passwd"}'`).
				if xws, reason := inspectSedAwkFileIO(binLower, tok.text, currentDir, roots, collect); xws && collect == nil {
					return true, reason
				}
				continue
			}
			if strings.HasPrefix(tok.text, "-") && tok.text != "-" {
				if ok, reason, extPath := checkFlagToken(tok.text, tok.singleQuoted, currentDir, roots); ok {
					recordPath(extPath)
					if collect == nil {
						return true, reason
					}
				}
				continue
			}
			for _, cand := range expandCrossTokenCandidates(tok.text, tok.hasUnquotedBrace) {
				if ok, reason, extPath := checkCrossWorkspaceTokenQuoted(cand, tok.singleQuoted, tok.startsQuoted, currentDir, roots, false, false); ok {
					recordPath(extPath)
					if collect == nil {
						return true, fmt.Sprintf("path outside workspace (%s): %s", reason, tok.text)
					}
				}
			}
		}
	}
	return false, ""
}

// opaqueCrossWorkspaceReason catches shell constructs whose executed program
// cannot be inspected for workspace boundaries: dynamic command names ($CMD),
// piped/redirected bare interpreters (base64 -d | sh, python3 <<EOF), and
// awk/sed shell execution (awk 'system(...)', sed 'e').
func opaqueCrossWorkspaceReason(collapsed string) string {
	return opaqueCommandReason(collapsed, false)
}

type shellToken struct {
	text             string
	singleQuoted     bool
	quoted           bool
	startsQuoted     bool
	hasUnquotedBrace bool
}

type shellRedirect struct {
	target           string
	singleQuoted     bool
	startsQuoted     bool
	hasUnquotedBrace bool
	isOutput         bool
}

type shellSegment struct {
	tokens           []shellToken
	redirects        []shellRedirect
	resetCWD         bool // true when segment follows a pipeline boundary (subshell)
	afterPipe        bool // true when segment immediately follows a single '|'
	hasInputRedirect bool // true when segment uses '<', '<<', '<<<', '<<-', or '<&'
	parenOpen        bool // true when a subshell '(' opened immediately before this segment
	parenClose       bool // true when a subshell ')' closed immediately before this segment
}

func tokenizeShellSegments(s string) []shellSegment {
	var segments []shellSegment
	var cur shellSegment
	flushSeg := func(nextReset, nextAfterPipe, nextParenOpen, nextParenClose bool) {
		if len(cur.tokens) > 0 || len(cur.redirects) > 0 || cur.parenOpen || cur.parenClose || cur.hasInputRedirect {
			segments = append(segments, cur)
		}
		cur = shellSegment{
			resetCWD:   nextReset,
			afterPipe:  nextAfterPipe,
			parenOpen:  nextParenOpen,
			parenClose: nextParenClose,
		}
	}

	n := len(s)
	i := 0
	expectRedirectTarget := false
	expectRedirectOutput := false
	skipHeredocDelim := false

	readWord := func() (shellToken, bool) {
		var b strings.Builder
		hasContent := false
		sawSingle := false
		sawNonSingle := false
		quoted := false
		startsQuoted := false
		hasUnquotedBrace := false
		for i < n {
			c := s[i]
			if c == ' ' || c == '\t' || c == '\n' || c == ';' || c == '|' || c == '&' || c == '<' || c == '>' || c == '(' || c == ')' {
				break
			}
			if !hasContent && (c == '\'' || c == '"') {
				startsQuoted = true
			}
			hasContent = true
			if c == '\'' {
				sawSingle = true
				quoted = true
				i++
				for i < n && s[i] != '\'' {
					b.WriteByte(s[i])
					i++
				}
				if i < n && s[i] == '\'' {
					i++
				}
				continue
			}
			if c == '"' {
				sawNonSingle = true
				quoted = true
				i++
				for i < n && s[i] != '"' {
					if s[i] == '\\' && i+1 < n && (s[i+1] == '"' || s[i+1] == '$' || s[i+1] == '`') {
						i++
					}
					b.WriteByte(s[i])
					i++
				}
				if i < n && s[i] == '"' {
					i++
				}
				continue
			}
			if c == '\\' && i+1 < n {
				next := s[i+1]
				// Only unescape POSIX shell metacharacters, quotes, and whitespace;
				// preserve backslashes in Windows drive, UNC, and relative paths
				// (e.g. C:\Users\..., \\server\share, ..\other).
				if next == ' ' || next == '\t' || next == '"' || next == '\'' ||
					next == ';' || next == '&' || next == '|' || next == '<' || next == '>' ||
					next == '(' || next == ')' || next == '$' || next == '`' || next == '#' ||
					next == '!' || next == '*' || next == '?' || next == '{' || next == '}' {
					sawNonSingle = true
					i++
					b.WriteByte(next)
					i++
					continue
				}
			}
			if c == '{' {
				hasUnquotedBrace = true
			}
			sawNonSingle = true
			b.WriteByte(c)
			i++
		}
		return shellToken{
			text:             b.String(),
			singleQuoted:     sawSingle && !sawNonSingle,
			quoted:           quoted,
			startsQuoted:     startsQuoted,
			hasUnquotedBrace: hasUnquotedBrace,
		}, hasContent
	}

	for i < n {
		c := s[i]
		if c == ' ' || c == '\t' {
			i++
			continue
		}
		if c == '#' && (i == 0 || s[i-1] == ' ' || s[i-1] == '\t' || s[i-1] == '\n' || s[i-1] == ';') {
			for i < n && s[i] != '\n' {
				i++
			}
			continue
		}
		if c == '(' {
			expectRedirectTarget = false
			skipHeredocDelim = false
			flushSeg(false, false, true, false)
			i++
			continue
		}
		if c == ')' {
			expectRedirectTarget = false
			skipHeredocDelim = false
			flushSeg(false, false, false, true)
			i++
			continue
		}
		if c == '\n' || c == ';' {
			expectRedirectTarget = false
			skipHeredocDelim = false
			flushSeg(false, false, false, false)
			i++
			continue
		}
		if c == '|' {
			expectRedirectTarget = false
			skipHeredocDelim = false
			if i+1 < n && s[i+1] == '|' {
				flushSeg(false, false, false, false)
				i += 2
			} else {
				flushSeg(true, true, false, false)
				i++
			}
			continue
		}
		if c == '&' {
			if i+1 < n && s[i+1] == '>' {
				// &> or &>> redirect
				i += 2
				if i < n && s[i] == '>' {
					i++
				}
				expectRedirectTarget = true
				expectRedirectOutput = true
				continue
			}
			expectRedirectTarget = false
			skipHeredocDelim = false
			if i+1 < n && s[i+1] == '&' {
				flushSeg(false, false, false, false)
				i += 2
			} else {
				flushSeg(true, false, false, false)
				i++
			}
			continue
		}
		// Numeric fd prefix before redirection (e.g. 2>, 1>>, 2>&1).
		if c >= '0' && c <= '9' && i+1 < n && (s[i+1] == '>' || s[i+1] == '<') {
			// Only if preceded by whitespace or segment start.
			if i == 0 || s[i-1] == ' ' || s[i-1] == '\t' || s[i-1] == ';' || s[i-1] == '\n' || s[i-1] == '|' || s[i-1] == '&' || s[i-1] == '(' || s[i-1] == ')' {
				i++
				c = s[i]
			}
		}
		if c == '>' || c == '<' {
			isOut := c == '>'
			if c == '<' {
				cur.hasInputRedirect = true
			}
			// Process substitution <(...) or >(...) is not a file redirection.
			if i+1 < n && s[i+1] == '(' {
				i += 2
				depth := 1
				for i < n && depth > 0 {
					if s[i] == '(' {
						depth++
					} else if s[i] == ')' {
						depth--
					}
					i++
				}
				continue
			}
			// Heredoc << / <<- / <<<
			if c == '<' && i+1 < n && s[i+1] == '<' {
				i += 2
				if i < n && (s[i] == '<' || s[i] == '-') {
					i++
				}
				skipHeredocDelim = true
				continue
			}
			// fd duplication >&2, <&0, >&-
			if i+1 < n && s[i+1] == '&' {
				i += 2
				// Consume target fd word, not a path unless it's not digits/'-'
				for i < n && (s[i] == ' ' || s[i] == '\t') {
					i++
				}
				tok, ok := readWord()
				if ok && !isFDTarget(tok.text) {
					cur.redirects = append(cur.redirects, shellRedirect{
						target:           tok.text,
						singleQuoted:     tok.singleQuoted,
						startsQuoted:     tok.startsQuoted,
						hasUnquotedBrace: tok.hasUnquotedBrace,
						isOutput:         isOut,
					})
				}
				continue
			}
			i++
			if i < n && (s[i] == '>' || s[i] == '|' || (c == '<' && s[i] == '>')) {
				if c == '<' && s[i] == '>' {
					isOut = true
				}
				i++
			}
			expectRedirectTarget = true
			expectRedirectOutput = isOut
			continue
		}

		tok, ok := readWord()
		if !ok {
			i++
			continue
		}
		if skipHeredocDelim {
			skipHeredocDelim = false
			continue
		}
		if expectRedirectTarget {
			expectRedirectTarget = false
			cur.redirects = append(cur.redirects, shellRedirect{
				target:           tok.text,
				singleQuoted:     tok.singleQuoted,
				startsQuoted:     tok.startsQuoted,
				hasUnquotedBrace: tok.hasUnquotedBrace,
				isOutput:         expectRedirectOutput,
			})
			continue
		}
		cur.tokens = append(cur.tokens, tok)
	}
	flushSeg(false, false, false, false)
	return segments
}

func isFDTarget(s string) bool {
	if s == "-" || s == "" {
		return true
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func extractShellSubstitutions(s string) []string {
	var out []string
	n := len(s)
	inSingle := false
	inDouble := false
	for i := 0; i < n; i++ {
		c := s[i]
		if c == '\\' && !inSingle && i+1 < n {
			i++
			continue
		}
		if c == '\'' && !inDouble {
			inSingle = !inSingle
			continue
		}
		if c == '"' && !inSingle {
			inDouble = !inDouble
			continue
		}
		if inSingle {
			continue
		}
		if (c == '$' || c == '<' || c == '>') && i+1 < n && s[i+1] == '(' {
			// Skip arithmetic $(( ... ))
			if c == '$' && i+2 < n && s[i+2] == '(' {
				continue
			}
			start := i + 2
			depth := 1
			j := start
			sq, dq := false, false
			for j < n && depth > 0 {
				ch := s[j]
				if ch == '\\' && !sq && j+1 < n {
					j += 2
					continue
				}
				if ch == '\'' && !dq {
					sq = !sq
				} else if ch == '"' && !sq {
					dq = !dq
				} else if !sq && !dq {
					if ch == '(' {
						depth++
					} else if ch == ')' {
						depth--
					}
				}
				j++
			}
			if depth == 0 && j-1 > start {
				out = append(out, s[start:j-1])
				i = j - 1
			}
			continue
		}
		if c == '`' {
			start := i + 1
			j := start
			for j < n && s[j] != '`' {
				if s[j] == '\\' && j+1 < n {
					j += 2
					continue
				}
				j++
			}
			if j < n && j > start {
				out = append(out, s[start:j])
				i = j
			}
		}
	}
	return out
}

func isShellEnvAssign(tok string) bool {
	eq := strings.IndexByte(tok, '=')
	if eq <= 0 {
		return false
	}
	name := tok[:eq]
	for i := 0; i < len(name); i++ {
		c := name[i]
		if i == 0 && !(c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
			return false
		}
		if !(c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')) {
			return false
		}
	}
	return true
}

func isBenignToolchainEnvVar(name string) bool {
	switch strings.ToUpper(name) {
	case "PATH", "LD_LIBRARY_PATH", "DYLD_LIBRARY_PATH", "PKG_CONFIG_PATH", "MANPATH", "CGO_CFLAGS", "CGO_LDFLAGS":
		return true
	}
	return false
}

func isBenignEnvAssign(name, val string) bool {
	if isBenignToolchainEnvVar(name) {
		return true
	}
	switch strings.ToUpper(name) {
	case "CC", "CXX", "AR", "LD", "AS", "NM", "RANLIB", "STRIP", "PYTHON", "NODE", "RUSTC", "CARGO", "GO":
		return isStandardSystemBinaryPath(val)
	}
	return false
}

func isTransparentWrapper(bin string) bool {
	switch bin {
	case "env", "command", "exec", "time", "nice", "nohup", "timeout", "stdbuf", "builtin", "caffeinate", "ionice":
		return true
	}
	return false
}

func wrapperFlagTakesValue(bin, flag string) bool {
	if strings.Contains(flag, "=") {
		return false
	}
	switch bin {
	case "env":
		return flag == "-u" || flag == "-C" || flag == "--chdir" || flag == "--unset"
	case "nice":
		return flag == "-n" || flag == "--adjustment"
	case "timeout":
		return flag == "-k" || flag == "-s" || flag == "--signal" || flag == "--kill-after"
	case "stdbuf":
		return flag == "-i" || flag == "-o" || flag == "-e"
	}
	return false
}

func isDurationLike(s string) bool {
	if s == "" {
		return false
	}
	trimmed := strings.TrimRight(s, "smhdSMHD")
	if trimmed == "" {
		return false
	}
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		if !((c >= '0' && c <= '9') || c == '.') {
			return false
		}
	}
	return true
}

func firstCDTarget(args []shellToken) (shellToken, bool) {
	afterDoubleDash := false
	for _, a := range args {
		if !afterDoubleDash {
			if a.text == "--" {
				afterDoubleDash = true
				continue
			}
			if a.text == "-L" || a.text == "-P" || a.text == "-e" || a.text == "-@" {
				continue
			}
		}
		return a, true
	}
	return shellToken{}, false
}

func resolveVirtualCD(target string, singleQuoted, startsQuoted bool, currentDir string, roots []string) (nextDir string, outside bool, reason string, extPath string) {
	if target == "" {
		return "", true, "empty cd target", ""
	}
	if ok, r := checkHomeOrEnvEscapeQuoted(target, singleQuoted, startsQuoted); ok {
		resolved := canonicalBestEffort(target)
		return resolved, true, r, resolved
	}
	if isAbsolutePathToken(target) {
		resolved := canonicalBestEffortWithDangling(target)
		if isWithinAnyWorkspaceRoot(target, roots) {
			return resolved, false, "", ""
		}
		return resolved, true, "absolute path outside workspace", resolved
	}
	if currentDir == "" {
		if hasParentEscape(target, "") {
			return "", true, "parent directory traversal", ""
		}
		return "", false, "", ""
	}
	candidate := filepath.Clean(filepath.Join(currentDir, filepath.FromSlash(target)))
	resolved := canonicalBestEffortWithDangling(candidate)
	if !matchesAnyRoot(cleanCrossPath(resolved), roots) {
		why := "symlink escapes workspace"
		if !matchesAnyRoot(cleanCrossPath(candidate), roots) {
			why = "parent directory traversal"
		}
		return resolved, true, why, resolved
	}
	return resolved, false, "", ""
}

func relToAnyRoot(target string, roots []string) string {
	cand := cleanCrossPath(target)
	for _, r := range roots {
		if cand == r {
			return ""
		}
		if strings.HasPrefix(cand, r+"/") {
			return strings.TrimPrefix(cand, r+"/")
		}
	}
	return ""
}

func extractNestedShellCommand(binLower, canonBin string, args []shellToken) (string, bool) {
	if binLower == "eval" {
		if len(args) == 0 {
			return "", false
		}
		parts := make([]string, len(args))
		for i, a := range args {
			parts[i] = a.text
		}
		return strings.Join(parts, " "), true
	}
	if shellInterpreters[canonBin] {
		for i, a := range args {
			if a.text == "--" {
				break
			}
			if strings.HasPrefix(a.text, "-") && !strings.HasPrefix(a.text, "--") && strings.Contains(a.text, "c") {
				if i+1 < len(args) {
					return args[i+1].text, true
				}
			}
		}
	}
	if canonBin == "pwsh" {
		for i, a := range args {
			low := strings.ToLower(a.text)
			if low == "--" {
				break
			}
			if (strings.HasPrefix(low, "-") && !strings.HasPrefix(low, "--")) || strings.HasPrefix(low, "/") {
				flag := low[1:]
				if flag != "" && (strings.HasPrefix("command", flag) || strings.HasPrefix("commandwithargs", flag) || flag == "cwa") {
					if i+1 < len(args) {
						parts := make([]string, 0, len(args)-(i+1))
						for _, x := range args[i+1:] {
							parts = append(parts, x.text)
						}
						return strings.Join(parts, " "), true
					}
				}
			}
		}
	}
	if binLower == "cmd" || binLower == "cmd.exe" {
		for i, a := range args {
			low := strings.ToLower(a.text)
			if low == "/c" || low == "/k" || low == "/r" {
				if i+1 < len(args) {
					parts := make([]string, 0, len(args)-(i+1))
					for _, x := range args[i+1:] {
						parts = append(parts, x.text)
					}
					return strings.Join(parts, " "), true
				}
			}
		}
	}
	return "", false
}

func inspectInlineInterpreterArgs(args []shellToken, currentDir string, roots []string, collect *[]string) (bool, string) {
	for _, a := range args {
		text := a.text
		lower := strings.ToLower(text)
		// Dynamic home/chdir helpers in Python/Node/Ruby/Perl/etc.
		if collect == nil {
			for _, marker := range []struct{ needle, reason string }{
				{"expanduser", "home directory expansion"},
				{"path.home(", "home directory access"},
				{".homedir(", "home directory access"},
				{"process.env.home", "home directory env access"},
				{"environ['home'", "home directory env access"},
				{`environ["home"`, "home directory env access"},
				{"os.chdir(", "directory change in inline script"},
				{"process.chdir(", "directory change in inline script"},
			} {
				if strings.Contains(lower, marker.needle) {
					return true, marker.reason
				}
			}
		}
		// Scan quoted substrings and whitespace-separated fragments for external paths.
		for _, q := range quotedStrings(text) {
			if ok, reason, extPath := checkCrossWorkspaceToken(q, false, currentDir, roots, false, false); ok {
				if collect != nil && extPath != "" {
					*collect = append(*collect, extPath)
				} else if collect == nil {
					return true, fmt.Sprintf("%s (%s)", reason, q)
				}
			}
		}
		for _, field := range strings.FieldsFunc(text, func(r rune) bool {
			return r == ' ' || r == '\t' || r == '\n' || r == ';' || r == ',' || r == '(' || r == ')' || r == '\'' || r == '"'
		}) {
			if ok, reason, extPath := checkCrossWorkspaceToken(field, false, currentDir, roots, false, false); ok {
				if collect != nil && extPath != "" {
					*collect = append(*collect, extPath)
				} else if collect == nil {
					return true, fmt.Sprintf("%s (%s)", reason, field)
				}
			}
		}
	}
	return false, ""
}

func nonPathPatternArgIndices(bin string, args []shellToken, hasXargs bool) map[int]bool {
	skip := map[int]bool{}
	switch bin {
	case "tr":
		// tr operates strictly on stdin/stdout; all positional args are character sets.
		for i := range args {
			skip[i] = true
		}
		return skip
	case "echo", "printf":
		// echo/printf print literal text and do not read/write file arguments;
		// keep checking when piped to xargs (e.g. `echo /etc/passwd | xargs cat`).
		if !hasXargs {
			for i := range args {
				skip[i] = true
			}
			return skip
		}
	case "cut", "paste":
		for i := 0; i < len(args); i++ {
			t := args[i].text
			if t == "--" {
				break
			}
			if (t == "-d" || t == "--delimiter" || t == "--delimiters") && i+1 < len(args) {
				skip[i+1] = true
				i++
				continue
			}
			if strings.HasPrefix(t, "-d") && len(t) > 2 || strings.HasPrefix(t, "--delimiter=") || strings.HasPrefix(t, "--delimiters=") {
				skip[i] = true
			}
		}
	case "sort", "join":
		for i := 0; i < len(args); i++ {
			t := args[i].text
			if t == "--" {
				break
			}
			if (t == "-t" || t == "--field-separator") && i+1 < len(args) {
				skip[i+1] = true
				i++
				continue
			}
			if strings.HasPrefix(t, "-t") && len(t) > 2 || strings.HasPrefix(t, "--field-separator=") {
				skip[i] = true
			}
		}
	case "go":
		if len(args) > 0 && args[0].text == "test" {
			for i := 1; i < len(args); i++ {
				t := args[i].text
				if t == "--" {
					break
				}
				switch t {
				case "-run", "-bench", "-skip", "-fuzz", "--run", "--bench", "--skip", "--fuzz":
					if i+1 < len(args) {
						skip[i+1] = true
						i++
					}
				default:
					for _, pre := range []string{"-run=", "-bench=", "-skip=", "-fuzz=", "--run=", "--bench=", "--skip=", "--fuzz="} {
						if strings.HasPrefix(t, pre) {
							skip[i] = true
							break
						}
					}
				}
			}
		}
	case "gh":
		if len(args) > 0 && args[0].text == "api" {
			// Skip the REST/GraphQL endpoint positional argument (e.g. `/repos/o/r`)
			// while still inspecting file flags like `--input /etc/passwd` or `-F x=@/etc/passwd`.
			for i := 1; i < len(args); i++ {
				t := args[i].text
				if t == "--" {
					if i+1 < len(args) {
						skip[i+1] = true
					}
					break
				}
				if strings.HasPrefix(t, "-") {
					switch t {
					case "-X", "--method", "-H", "--header", "-q", "--jq", "-t", "--template", "-f", "--raw-field", "-F", "--field", "--input", "--hostname", "--cache", "-p", "--preview":
						i++ // skip flag value when searching for the endpoint positional
					}
					continue
				}
				skip[i] = true
				break
			}
		}
	case "grep", "egrep", "fgrep", "rg", "ripgrep", "ag", "ack":
		hasExplicitPattern := false
		for i := 0; i < len(args); i++ {
			t := args[i].text
			if t == "--" {
				if !hasExplicitPattern && i+1 < len(args) {
					skip[i+1] = true
				}
				return skip
			}
			if t == "-e" || t == "--regexp" {
				hasExplicitPattern = true
				if i+1 < len(args) {
					skip[i+1] = true
					i++
				}
				continue
			}
			if strings.HasPrefix(t, "--regexp=") || strings.HasPrefix(t, "-e") && len(t) > 2 {
				hasExplicitPattern = true
				skip[i] = true
				continue
			}
			if t == "-f" || t == "--file" {
				hasExplicitPattern = true
				i++ // keep file argument checked!
				continue
			}
			if strings.HasPrefix(t, "-") {
				if grepFlagTakesNonPathValue(t) && i+1 < len(args) {
					skip[i+1] = true
					i++
				}
				continue
			}
			if !hasExplicitPattern {
				skip[i] = true
				hasExplicitPattern = true
			}
		}
	case "sed", "gsed":
		hasScript := false
		for i := 0; i < len(args); i++ {
			t := args[i].text
			if t == "--" {
				if !hasScript && i+1 < len(args) {
					skip[i+1] = true
				}
				return skip
			}
			if t == "-e" || t == "--expression" {
				hasScript = true
				if i+1 < len(args) {
					skip[i+1] = true
					i++
				}
				continue
			}
			if t == "-f" || t == "--file" {
				hasScript = true
				i++ // keep script file checked!
				continue
			}
			if t == "-i" && i+1 < len(args) && (args[i+1].text == "" || strings.HasPrefix(args[i+1].text, ".")) {
				skip[i+1] = true
				i++
				continue
			}
			if strings.HasPrefix(t, "-") {
				continue
			}
			if !hasScript {
				skip[i] = true
				hasScript = true
			}
		}
	case "awk", "gawk", "mawk", "nawk", "jq":
		hasProg := false
		for i := 0; i < len(args); i++ {
			t := args[i].text
			if t == "--" {
				if !hasProg && i+1 < len(args) {
					skip[i+1] = true
				}
				return skip
			}
			if t == "-f" || t == "--from-file" {
				hasProg = true
				i++ // keep file checked!
				continue
			}
			if strings.HasPrefix(t, "-F") && len(t) > 2 {
				skip[i] = true
				continue
			}
			if (t == "-F" || t == "-v" || t == "--arg" || t == "--argjson") && i+1 < len(args) {
				skip[i+1] = true
				i++
				continue
			}
			if strings.HasPrefix(t, "-") {
				continue
			}
			if !hasProg {
				skip[i] = true
				hasProg = true
			}
		}
	}
	return skip
}

// inspectSedAwkFileIO inspects sed r/w/R/W/s///w targets and awk < / > file
// redirections inside skipped script arguments so file reads/writes outside
// the workspace cannot bypass cross-workspace detection.
func inspectSedAwkFileIO(bin, script, currentDir string, roots []string, collect *[]string) (bool, string) {
	switch bin {
	case "sed", "gsed":
		for _, target := range extractSedFileIOTargets(script) {
			if ok, reason, extPath := checkCrossWorkspaceToken(target, false, currentDir, roots, false, true); ok {
				if collect != nil && extPath != "" {
					*collect = append(*collect, extPath)
				} else if collect == nil {
					return true, fmt.Sprintf("sed file I/O outside workspace (%s): %s", reason, target)
				}
			}
		}
	case "awk", "gawk", "mawk", "nawk":
		for _, target := range extractAwkFileIOTargets(script) {
			if ok, reason, extPath := checkCrossWorkspaceToken(target, false, currentDir, roots, false, true); ok {
				if collect != nil && extPath != "" {
					*collect = append(*collect, extPath)
				} else if collect == nil {
					return true, fmt.Sprintf("awk file I/O outside workspace (%s): %s", reason, target)
				}
			}
		}
	}
	return false, ""
}

func extractSedFileIOTargets(script string) []string {
	var out []string
	for _, stmt := range strings.FieldsFunc(script, func(r rune) bool { return r == ';' || r == '\n' }) {
		s := strings.TrimSpace(stripSedAddress(strings.TrimSpace(stmt)))
		if s == "" {
			continue
		}
		// r/R/w/W <file>
		if (s[0] == 'r' || s[0] == 'R' || s[0] == 'w' || s[0] == 'W') && len(s) > 1 && (s[1] == ' ' || s[1] == '\t') {
			if target := strings.TrimSpace(s[2:]); target != "" {
				out = append(out, target)
			}
			continue
		}
		// s/pat/rep/flags with w <file>
		if flags, ok := sedSubstituteFlags(s); ok {
			for idx := 0; idx < len(flags); idx++ {
				if flags[idx] == 'w' {
					if target := strings.TrimSpace(flags[idx+1:]); target != "" {
						out = append(out, target)
					}
					break
				}
			}
		}
	}
	return out
}

func extractAwkFileIOTargets(script string) []string {
	var out []string
	n := len(script)
	for i := 0; i < n; i++ {
		if script[i] != '<' && script[i] != '>' {
			continue
		}
		j := i + 1
		if j < n && script[j] == '>' {
			j++
		}
		for j < n && (script[j] == ' ' || script[j] == '\t') {
			j++
		}
		if j < n && script[j] == '"' {
			start := j + 1
			k := start
			for k < n && script[k] != '"' {
				if script[k] == '\\' && k+1 < n {
					k += 2
					continue
				}
				k++
			}
			if k < n && k > start {
				out = append(out, script[start:k])
				i = k
			}
		}
	}
	return out
}

// expandCrossTokenCandidates expands unquoted shell brace lists such as
// `{/etc/passwd,}` or `/etc/{passwd,shadow}` (capped to 32 candidates) so
// brace expansion cannot mask external or sensitive paths.
func expandCrossTokenCandidates(tok string, hasUnquotedBrace bool) []string {
	if !hasUnquotedBrace || !strings.Contains(tok, "{") || !strings.Contains(tok, "}") {
		return []string{tok}
	}
	expanded := expandBracesBounded(tok, 32)
	if len(expanded) == 0 {
		return []string{tok}
	}
	return expanded
}

func expandBracesBounded(s string, limit int) []string {
	open := -1
	closeIdx := -1
	depth := 0
	hasComma := false
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '{':
			if depth == 0 {
				open = i
				hasComma = false
			}
			depth++
		case ',':
			if depth == 1 {
				hasComma = true
			}
		case '}':
			if depth > 0 {
				depth--
				if depth == 0 && open >= 0 {
					if hasComma {
						closeIdx = i
						break
					}
					open = -1
				}
			}
		}
		if closeIdx >= 0 {
			break
		}
	}
	if open < 0 || closeIdx < 0 {
		return []string{s}
	}
	prefix := s[:open]
	body := s[open+1 : closeIdx]
	suffix := s[closeIdx+1:]
	var parts []string
	partStart := 0
	depth = 0
	for i := 0; i < len(body); i++ {
		switch body[i] {
		case '{':
			depth++
		case '}':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				parts = append(parts, body[partStart:i])
				partStart = i + 1
			}
		}
	}
	parts = append(parts, body[partStart:])

	var out []string
	for _, p := range parts {
		sub := expandBracesBounded(prefix+p+suffix, limit-len(out))
		for _, cand := range sub {
			out = append(out, cand)
			if len(out) >= limit {
				return out
			}
		}
	}
	return out
}

// DetectSensitiveFileCommand returns the first sensitive file path (per
// IsSensitiveReadPath) referenced by a shell command's arguments, redirections,
// nested shells, or substitutions. Non-path pattern arguments (e.g. `rg '.env' src/`)
// are skipped to avoid false positives on code searches.
func DetectSensitiveFileCommand(command string) (string, bool) {
	return detectSensitiveCommandDepth(command, 0)
}

// DetectSensitiveFileExec evaluates an argv-based direct execution
// (program + literal args) without POSIX shell comment/quote tokenization.
func DetectSensitiveFileExec(program string, args []string) (string, bool) {
	segs := argvToSegments(program, args, false)
	if len(segs) == 0 {
		return "", false
	}
	return detectSensitiveSegmentsDepth(segs, 0)
}

func detectSensitiveCommandDepth(command string, depth int) (string, bool) {
	if depth > maxCrossWorkspaceDepth {
		return "", false
	}
	norm := normalizeShellPreserveCase(strings.TrimSpace(command))
	if norm == "" {
		return "", false
	}
	for _, sub := range extractShellSubstitutions(norm) {
		if p, ok := detectSensitiveCommandDepth(sub, depth+1); ok {
			return p, true
		}
	}
	return detectSensitiveSegmentsDepth(tokenizeShellSegments(norm), depth)
}

func detectSensitiveSegmentsDepth(segments []shellSegment, depth int) (string, bool) {
	if depth > maxCrossWorkspaceDepth {
		return "", false
	}
	hasXargs := false
	for _, s := range segments {
		for _, tok := range s.tokens {
			if normalizeRiskBinName(strings.ToLower(tok.text)) == "xargs" {
				hasXargs = true
				break
			}
		}
		if hasXargs {
			break
		}
	}
	checkCand := func(tok string, hasBrace bool) (string, bool) {
		for _, cand := range expandCrossTokenCandidates(tok, hasBrace) {
			c := strings.TrimSpace(cand)
			if c == "" {
				continue
			}
			if IsSensitiveReadPath(c) {
				return c, true
			}
			// Handle key=value args like `dd if=.env` or `-f=.env` or `@.env` (curl -d @.env).
			if strings.HasPrefix(c, "@") && IsSensitiveReadPath(c[1:]) {
				return c[1:], true
			}
			if eq := strings.IndexByte(c, '='); eq > 0 && eq+1 < len(c) {
				val := strings.TrimPrefix(c[eq+1:], "@")
				if IsSensitiveReadPath(val) {
					return val, true
				}
			}
		}
		return "", false
	}
	for _, seg := range segments {
		for _, redir := range seg.redirects {
			if p, ok := checkCand(redir.target, redir.hasUnquotedBrace); ok {
				return p, true
			}
		}
		if len(seg.tokens) == 0 {
			continue
		}
		idx := 0
		for idx < len(seg.tokens) && isShellEnvAssign(seg.tokens[idx].text) {
			idx++
		}
		for idx < len(seg.tokens) {
			binName := normalizeRiskBinName(strings.ToLower(seg.tokens[idx].text))
			if !isTransparentWrapper(binName) && binName != "sudo" && binName != "doas" {
				break
			}
			idx++
			for idx < len(seg.tokens) {
				tok := seg.tokens[idx]
				if tok.text == "--" {
					idx++
					break
				}
				if binName == "env" && isShellEnvAssign(tok.text) {
					idx++
					continue
				}
				if strings.HasPrefix(tok.text, "-") {
					idx++
					if wrapperFlagTakesValue(binName, tok.text) && idx < len(seg.tokens) {
						idx++
					}
					continue
				}
				if binName == "timeout" && isDurationLike(tok.text) {
					idx++
					continue
				}
				break
			}
		}
		if idx >= len(seg.tokens) {
			continue
		}
		cmdTok := seg.tokens[idx]
		args := seg.tokens[idx+1:]
		binLower := normalizeRiskBinName(strings.ToLower(cmdTok.text))
		canonBin := canonicalInterpreter(binLower)
		if innerCmd, ok := extractNestedShellCommand(binLower, canonBin, args); ok {
			if p, found := detectSensitiveCommandDepth(innerCmd, depth+1); found {
				return p, true
			}
		}
		skipArgIdx := nonPathPatternArgIndices(binLower, args, hasXargs)
		for i, tok := range args {
			if skipArgIdx[i] {
				if binLower == "sed" || binLower == "gsed" {
					for _, t := range extractSedFileIOTargets(tok.text) {
						if IsSensitiveReadPath(t) {
							return t, true
						}
					}
				} else if binLower == "awk" || binLower == "gawk" || binLower == "mawk" || binLower == "nawk" {
					for _, t := range extractAwkFileIOTargets(tok.text) {
						if IsSensitiveReadPath(t) {
							return t, true
						}
					}
				}
				continue
			}
			if p, ok := checkCand(tok.text, tok.hasUnquotedBrace); ok {
				return p, true
			}
		}
	}
	return "", false
}

func grepFlagTakesNonPathValue(flag string) bool {
	switch flag {
	case "-A", "-B", "-C", "-m", "-g", "--glob", "--iglob", "-t", "--type", "-T", "--type-not", "--max-count", "--color":
		return true
	}
	return false
}

func checkFlagToken(tok string, singleQuoted bool, currentDir string, roots []string) (bool, string, string) {
	// --flag=value or -o=value
	if eq := strings.IndexByte(tok, '='); eq > 0 && eq+1 < len(tok) {
		val := tok[eq+1:]
		if ok, reason, extPath := checkCrossWorkspaceToken(val, singleQuoted, currentDir, roots, false, false); ok {
			return true, fmt.Sprintf("flag %s references path outside workspace (%s)", tok[:eq], reason), extPath
		}
		return false, "", ""
	}
	// Attached short path flags like -C/other/repo, -I/other/inc, -f../file, -o/tmp/out, or -Cescape_link.
	if len(tok) > 2 && tok[0] == '-' && tok[1] != '-' {
		rest := tok[2:]
		if isAbsolutePathToken(rest) || strings.HasPrefix(rest, "~") || strings.HasPrefix(rest, "..") || strings.HasPrefix(rest, "$HOME") || strings.HasPrefix(rest, "${HOME}") {
			if ok, reason, extPath := checkCrossWorkspaceToken(rest, singleQuoted, currentDir, roots, false, false); ok {
				return true, fmt.Sprintf("flag %s references path outside workspace (%s)", tok[:2], reason), extPath
			}
		} else if extPath, escaped := checkRelativeLocalEscape(rest, currentDir, roots, false); escaped {
			return true, fmt.Sprintf("flag %s references path outside workspace", tok[:2]), extPath
		}
	}
	return false, "", ""
}

func checkCrossWorkspaceToken(tok string, singleQuoted bool, currentDir string, roots []string, isCmdPos, isExplicitPath bool) (bool, string, string) {
	return checkCrossWorkspaceTokenQuoted(tok, singleQuoted, singleQuoted, currentDir, roots, isCmdPos, isExplicitPath)
}

func checkCrossWorkspaceTokenQuoted(tok string, singleQuoted, startsQuoted bool, currentDir string, roots []string, isCmdPos, isExplicitPath bool) (bool, string, string) {
	tok = strings.TrimSpace(tok)
	if tok == "" {
		return false, "", ""
	}
	// Harmless devices like /dev/null, /dev/stdout, /dev/stderr, /dev/tty, /dev/fd/N.
	lower := strings.ToLower(tok)
	if isHarmlessSink(lower) || lower == "/dev/stdin" {
		return false, "", ""
	}
	// Network URLs are not local filesystem paths; file:// URLs ARE local paths.
	if strings.HasPrefix(lower, "file://") {
		localPath := strings.TrimPrefix(tok[len("file://"):], "localhost")
		if localPath != "" && !isWithinAnyWorkspaceRoot(localPath, roots) {
			return true, "file URL outside workspace", canonicalBestEffort(localPath)
		}
		return false, "", ""
	}
	for _, scheme := range []string{"http://", "https://", "ftp://", "ssh://", "ws://", "wss://", "git://"} {
		if strings.HasPrefix(lower, scheme) {
			return false, "", ""
		}
	}
	// Handle key=value arguments like dd of=/tmp/x or make DIR=../other.
	if !isCmdPos && isShellEnvAssign(tok) {
		k, v, _ := strings.Cut(tok, "=")
		if !isBenignEnvAssign(k, v) {
			return checkCrossWorkspaceTokenQuoted(v, singleQuoted, startsQuoted, currentDir, roots, false, isExplicitPath)
		}
		return false, "", ""
	}
	// Handle curl/CLI file-read prefixes like `-d @/etc/passwd` or `-F file=@~/.ssh/id_rsa`.
	if !isCmdPos && strings.HasPrefix(tok, "@") && len(tok) > 1 {
		rest := tok[1:]
		if isAbsolutePathToken(rest) || strings.HasPrefix(rest, "~") || containsDotDotSegment(rest) ||
			strings.HasPrefix(strings.ToLower(rest), "$home") || strings.HasPrefix(strings.ToLower(rest), "${home}") {
			return checkCrossWorkspaceTokenQuoted(rest, singleQuoted, false, currentDir, roots, false, true)
		}
		if extPath, escaped := checkRelativeLocalEscape(rest, currentDir, roots, true); escaped {
			return true, "symlink escapes workspace", extPath
		}
	}

	// Home / user-profile directory references.
	if ok, reason := checkHomeOrEnvEscapeQuoted(tok, singleQuoted, startsQuoted); ok {
		return true, reason, canonicalBestEffort(tok)
	}

	// Absolute Unix or Windows/UNC paths.
	if isAbsolutePathToken(tok) {
		if isCmdPos && isStandardSystemBinaryPath(tok) {
			return false, "", ""
		}
		if isWithinAnyWorkspaceRoot(tok, roots) {
			return false, "", ""
		}
		return true, "absolute path outside workspace", canonicalBestEffortWithDangling(tok)
	}

	// Relative parent directory traversal (e.g. "..", "../foo", "a/../../b").
	// Note: git revision ranges like "HEAD~1..HEAD" or "main...HEAD" have no
	// path separator around ".." and are NOT parent traversal.
	if containsDotDotSegment(tok) {
		if currentDir != "" {
			resolved := canonicalBestEffortWithDangling(filepath.Join(currentDir, filepath.FromSlash(tok)))
			if !matchesAnyRoot(cleanCrossPath(resolved), roots) {
				return true, "parent directory traversal", resolved
			}
			return false, "", ""
		}
		if hasParentEscape(tok, "") {
			return true, "parent directory traversal", ""
		}
	}

	// Relative path resolved against currentDir (actual execution directory):
	// catches symlinks escaping workspace, as well as relative path targets when
	// currentDir itself is already outside workspaceRoot. In command position,
	// only path-qualified invocations (e.g. ./run.sh, sub/run.sh) resolve locally;
	// bare command names resolve via $PATH.
	if !isCmdPos || strings.ContainsAny(tok, `/\`) {
		if extPath, escaped := checkRelativeLocalEscape(tok, currentDir, roots, isExplicitPath); escaped {
			reason := "symlink escapes workspace"
			if currentDir != "" && !matchesAnyRoot(cleanCrossPath(currentDir), roots) {
				reason = "relative path in external working directory"
			}
			return true, reason, extPath
		}
	}

	return false, "", ""
}

// checkRelativeLocalEscape checks whether a relative path token resolved from
// currentDir escapes workspaceRoot (via symlink when currentDir is inside the
// workspace, or as an explicit/path-qualified/existing target when currentDir
// is already outside the workspace).
func checkRelativeLocalEscape(tok, currentDir string, roots []string, isExplicitPath bool) (string, bool) {
	if currentDir == "" || len(roots) == 0 || tok == "" || tok == "." {
		return "", false
	}
	if strings.ContainsRune(tok, 0) {
		return "", false
	}
	candidate := filepath.Clean(filepath.Join(currentDir, filepath.FromSlash(tok)))
	curInside := matchesAnyRoot(cleanCrossPath(currentDir), roots)

	if !curInside {
		// Already executing outside the workspace: resolve explicit paths
		// (redirections), path-qualified tokens (e.g. sub/out.txt), or existing
		// filesystem entries/symlinks relative to currentDir.
		if !isExplicitPath && !strings.ContainsAny(tok, `/\`) {
			if _, err := os.Lstat(candidate); err != nil {
				return "", false
			}
		}
		resolved := canonicalBestEffortWithDangling(candidate)
		if !matchesAnyRoot(cleanCrossPath(resolved), roots) {
			return resolved, true
		}
		return "", false
	}

	if !matchesAnyRoot(cleanCrossPath(candidate), roots) {
		return canonicalBestEffortWithDangling(candidate), true
	}

	// Fast path: target exists (or resolves through existing symlinks).
	if real, err := filepath.EvalSymlinks(candidate); err == nil && real != "" {
		if !matchesAnyRoot(cleanCrossPath(real), roots) {
			return filepath.Clean(real), true
		}
		return "", false
	}

	// Target does not exist or is a dangling symlink. Walk up from candidate
	// toward the workspace boundary to check dangling symlinks and symlinked parent dirs.
	cur := candidate
	var tail []string
	for cur != "" && matchesAnyRoot(cleanCrossPath(cur), roots) {
		if info, lerr := os.Lstat(cur); lerr == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				if linkTarget, rerr := os.Readlink(cur); rerr == nil && linkTarget != "" {
					resolvedLink := linkTarget
					if !filepath.IsAbs(resolvedLink) {
						resolvedLink = filepath.Join(filepath.Dir(cur), resolvedLink)
					}
					full := canonicalBestEffort(resolvedLink)
					for i := len(tail) - 1; i >= 0; i-- {
						full = filepath.Join(full, tail[i])
					}
					if !matchesAnyRoot(cleanCrossPath(full), roots) {
						return filepath.Clean(full), true
					}
				}
			}
			if real, serr := filepath.EvalSymlinks(cur); serr == nil && real != "" {
				full := filepath.Clean(real)
				for i := len(tail) - 1; i >= 0; i-- {
					full = filepath.Join(full, tail[i])
				}
				if !matchesAnyRoot(cleanCrossPath(full), roots) {
					return full, true
				}
				return "", false
			}
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
	return "", false
}

func containsDotDotSegment(tok string) bool {
	slash := strings.ReplaceAll(tok, `\`, "/")
	for _, seg := range strings.Split(slash, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

func checkHomeOrEnvEscape(tok string, singleQuoted bool) (bool, string) {
	return checkHomeOrEnvEscapeQuoted(tok, singleQuoted, singleQuoted)
}

func checkHomeOrEnvEscapeQuoted(tok string, singleQuoted, startsQuoted bool) (bool, string) {
	if tok == "" {
		return false, ""
	}
	// POSIX shell only performs tilde expansion when the leading '~' is unquoted;
	// double-quoted "~" or "~/foo" is a literal string.
	if !singleQuoted && !startsQuoted {
		if tok == "~" || strings.HasPrefix(tok, "~/") || strings.HasPrefix(tok, `~\`) {
			return true, "home directory reference"
		}
		// ~username or ~username/...
		if tok[0] == '~' && len(tok) > 1 && isIdentChar(tok[1]) {
			return true, "home directory reference"
		}
	}
	if !singleQuoted {
		lower := strings.ToLower(tok)
		if strings.Contains(lower, "$home") || strings.Contains(lower, "${home}") ||
			strings.Contains(lower, "$userprofile") || strings.Contains(lower, "${userprofile}") ||
			strings.Contains(lower, "%userprofile%") {
			return true, "home environment variable reference"
		}
	}
	return false, ""
}

func isIdentChar(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_' || b == '-'
}

func isAbsolutePathToken(tok string) bool {
	if tok == "" {
		return false
	}
	if tok[0] == '/' {
		return true
	}
	if strings.HasPrefix(tok, `\\`) {
		return true
	}
	return isWindowsDrivePath(tok)
}

func isWindowsDrivePath(p string) bool {
	return len(p) >= 3 && ((p[0] >= 'a' && p[0] <= 'z') || (p[0] >= 'A' && p[0] <= 'Z')) && p[1] == ':' && (p[2] == '\\' || p[2] == '/')
}

func hasParentEscape(tok, cwdRel string) bool {
	slash := strings.ReplaceAll(tok, `\`, "/")
	// Quick check: must contain ".." as an actual path segment.
	hasDotDotSeg := false
	for _, seg := range strings.Split(slash, "/") {
		if seg == ".." {
			hasDotDotSeg = true
			break
		}
	}
	if !hasDotDotSeg {
		return false
	}
	// Resolve relative to cwdRel inside the workspace root.
	cleaned := stdpath.Clean(stdpath.Join(cwdRel, slash))
	return cleaned == ".." || strings.HasPrefix(cleaned, "../")
}

var standardSystemBinPrefixes = []string{
	"/bin/",
	"/usr/bin/",
	"/usr/local/bin/",
	"/opt/homebrew/bin/",
	"/sbin/",
	"/usr/sbin/",
}

func isStandardSystemBinaryPath(tok string) bool {
	if strings.Contains(tok, "..") {
		return false
	}
	cleaned := stdpath.Clean(strings.ReplaceAll(tok, `\`, "/"))
	for _, pre := range standardSystemBinPrefixes {
		if strings.HasPrefix(cleaned, pre) {
			return true
		}
	}
	lower := strings.ToLower(cleaned)
	if len(lower) >= 3 && lower[0] >= 'a' && lower[0] <= 'z' && lower[1] == ':' && lower[2] == '/' {
		rest := lower[3:]
		for _, pre := range []string{
			"windows/system32/",
			"windows/syswow64/",
			"program files/powershell/",
			"program files (x86)/powershell/",
		} {
			if strings.HasPrefix(rest, pre) {
				return true
			}
		}
	}
	return false
}
