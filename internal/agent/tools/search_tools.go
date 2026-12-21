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
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"dodo/internal/acp"
	"dodo/internal/agent"
	"dodo/internal/search"
	"dodo/internal/workspace"
)

const (
	globMaxResults   = 200
	grepDefaultLimit = 100
	grepMaxBytes     = 24 * 1024
)

// --- Glob ---

type GlobTool struct{}

func (GlobTool) Name() string   { return "Glob" }
func (GlobTool) Kind() string   { return "search" }
func (GlobTool) ReadOnly() bool { return true }
func (GlobTool) Description() string {
	return "Find files by glob pattern (e.g. **/*.go, src/**/*.{ts,tsx}). Supports {a,b} brace expansion. A pattern without \"/\" matches file names at any depth. Respects ignore rules."
}
func (GlobTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"pattern":{"type":"string"},"path":{"type":"string","description":"Directory to search (default workspace root)"}},"required":["pattern"]}`)
}

func (GlobTool) Execute(ctx context.Context, ec *ExecContext, raw json.RawMessage) ToolOutput {
	var in struct {
		Pattern string `json:"pattern"`
		Path    string `json:"path"`
	}
	if err := json.Unmarshal(raw, &in); err != nil || strings.TrimSpace(in.Pattern) == "" {
		return ToolOutput{IsError: true, Text: `Glob requires "pattern".`}
	}
	root := displayRoot(ctx, ec)
	dir, err := ec.Host.PathGuard().ResolveDir(ctx, in.Path)
	if err != nil && errors.Is(err, acp.ErrPathOutsideWorkspace) && !ec.Host.IsRemote() && len(ec.AllowedReadRoots) > 0 && strings.TrimSpace(in.Path) != "" {
		if altDir, _, ok := resolveAllowedReadRoot(ec.AllowedReadRoots, in.Path, true); ok {
			dir = altDir
			err = nil
		}
	}
	if err != nil && errors.Is(err, acp.ErrPathOutsideWorkspace) && canAccessOutsideWorkspace(ec) {
		extDir, _, extErr := ec.Host.PathGuard().ResolveDirExternal(ctx, in.Path)
		if extErr == nil {
			dir = extDir
			err = nil
		}
	}
	if err != nil {
		return ToolOutput{IsError: true, Metadata: pathPolicyMetadata(err), Text: fmt.Sprintf("Glob denied: %v", err)}
	}
	win := ec.Host.TargetOS() == "windows" && !ec.Host.IsRemote()
	scanDir := dir
	relPrefix := ""
	if strings.TrimSpace(in.Path) == "" && !win {
		if prefix := extractStaticGlobDirPrefix(in.Pattern); prefix != "" {
			if subDir, serr := ec.Host.PathGuard().ResolveDir(ctx, prefix); serr == nil {
				if st, stErr := ec.Host.Backend().Stat(ctx, subDir); stErr == nil && st.IsDir {
					scanDir = subDir
					if subDir != filepath.Join(dir, filepath.FromSlash(prefix)) {
						relPrefix = prefix
					}
				}
			}
		}
	}
	files, err := ec.Host.Backend().ListFiles(ctx, scanDir)
	if err != nil {
		return ToolOutput{IsError: true, Text: fmt.Sprintf("Glob failed: %v", err)}
	}
	if win {
		in.Pattern = strings.ToLower(strings.ReplaceAll(in.Pattern, `\`, "/"))
	}
	patterns := expandBracesList(strings.TrimPrefix(strings.TrimSpace(in.Pattern), "./"))
	var matched []string
	for _, f := range files {
		rel := relDisplay(dir, f, ec.Host.IsRemote())
		outPath := relDisplay(root, f, ec.Host.IsRemote())
		if relPrefix != "" {
			rel = path.Join(relPrefix, relDisplay(scanDir, f, ec.Host.IsRemote()))
			outPath = rel
		}
		if win {
			rel = strings.ToLower(filepath.ToSlash(rel))
		}
		for _, pat := range patterns {
			if globMatch(pat, rel) {
				matched = append(matched, outPath)
				break
			}
		}
	}
	sort.Strings(matched)
	total := len(matched)
	if total == 0 {
		return ToolOutput{Title: "Glob " + in.Pattern, Text: "No files found."}
	}
	matched = matched[:min(total, globMaxResults)]
	text := strings.Join(matched, "\n")
	if total > globMaxResults {
		text += fmt.Sprintf("\n(%d more; narrow the pattern or path)", total-globMaxResults)
	}
	return ToolOutput{Title: fmt.Sprintf("Glob %s (%d)", in.Pattern, total), Text: text}
}

// extractStaticGlobDirPrefix returns the longest leading directory path of
// pattern that contains no glob metacharacters or brace expansions, allowing
// Glob to narrow its filesystem scan root without changing matching semantics.
func extractStaticGlobDirPrefix(pattern string) string {
	p := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(pattern)), "./")
	if p == "" || strings.HasPrefix(p, "/") || !strings.Contains(p, "/") {
		return ""
	}
	segs := strings.Split(p, "/")
	var static []string
	for i := 0; i < len(segs)-1; i++ {
		seg := segs[i]
		if seg == "" || seg == "." || seg == ".." || seg == "**" || strings.ContainsAny(seg, "*?[\\{}") {
			break
		}
		static = append(static, seg)
	}
	return strings.Join(static, "/")
}

// globMatch matches a slash-separated relative path against pattern, where
// "**" spans zero or more path segments. Patterns without "/" match the base name.
func globMatch(pattern, name string) bool {
	if !strings.Contains(pattern, "/") {
		ok, _ := path.Match(pattern, path.Base(name))
		return ok
	}
	return matchSegs(strings.Split(pattern, "/"), strings.Split(name, "/"))
}

func matchSegs(pat, segs []string) bool {
	for len(pat) > 0 {
		if pat[0] == "**" {
			for i := 0; i <= len(segs); i++ {
				if matchSegs(pat[1:], segs[i:]) {
					return true
				}
			}
			return false
		}
		if len(segs) == 0 {
			return false
		}
		if ok, _ := path.Match(pat[0], segs[0]); !ok {
			return false
		}
		pat, segs = pat[1:], segs[1:]
	}
	return len(segs) == 0
}

// --- Grep ---

type GrepTool struct{}

func (GrepTool) Name() string   { return "Grep" }
func (GrepTool) Kind() string   { return "search" }
func (GrepTool) ReadOnly() bool { return true }
func (GrepTool) Description() string {
	return "Search file contents with a regular expression (or literal via fixed_strings). Also supports searching truncated command spill files directly via path. output_mode: files_with_matches (default), content (path:line:text), or count."
}
func (GrepTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"pattern":{"type":"string","description":"Regular expression (or literal when fixed_strings=true)"},"path":{"type":"string","description":"File, directory, or command spill file to search (default workspace root)"},"glob":{"type":"string","description":"Filter files, e.g. *.go or *.{ts,tsx}"},"exclude_glob":{"type":"string","description":"Exclude matching files, e.g. *_test.go or *.lock"},"fixed_strings":{"type":"boolean","description":"Match pattern as a literal string instead of regex"},"encoding":{"type":"string","description":"Use auto for BOM-aware directory search or specify gbk, gb18030, utf16le or utf16be"},"context":{"type":"integer","minimum":0,"maximum":10},"ignore_case":{"type":"boolean"},"output_mode":{"type":"string","enum":["files_with_matches","content","count"]},"head_limit":{"type":"integer","description":"Max output entries (default 100)"}},"required":["pattern"]}`)
}

func (GrepTool) Execute(ctx context.Context, ec *ExecContext, raw json.RawMessage) ToolOutput {
	var in struct {
		Pattern      string `json:"pattern"`
		Path         string `json:"path"`
		Glob         string `json:"glob"`
		ExcludeGlob  string `json:"exclude_glob"`
		FixedStrings bool   `json:"fixed_strings"`
		Encoding     string
		Context      int
		IgnoreCase   bool   `json:"ignore_case"`
		OutputMode   string `json:"output_mode"`
		HeadLimit    int    `json:"head_limit"`
	}
	if err := json.Unmarshal(raw, &in); err != nil || in.Pattern == "" {
		return ToolOutput{IsError: true, Text: `Grep requires "pattern".`}
	}
	limit := in.HeadLimit
	if limit <= 0 {
		limit = grepDefaultLimit
	}
	root := ec.Host.WorkspaceRoot()
	disp := displayRoot(ctx, ec)
	isRemote := ec.Host.IsRemote()

	// path may name a directory (search root), a single workspace file, or a
	// session-owned scratch spill file (from truncated command output).
	searchRoot, onlyFile, isSpill := root, "", false
	if strings.TrimSpace(in.Path) != "" {
		if spill, ok := scratchSpillPath(ec.ScratchDir, in.Path); ok {
			onlyFile = spill
			isSpill = true
		}
		if !isSpill {
			target, err := ec.Host.PathGuard().ResolveRead(ctx, root, in.Path)
			if err != nil && errors.Is(err, acp.ErrPathOutsideWorkspace) && !isRemote && len(ec.AllowedReadRoots) > 0 {
				if altTarget, _, ok := resolveAllowedReadRoot(ec.AllowedReadRoots, in.Path, false); ok {
					target = altTarget
					err = nil
				} else if altDir, _, ok := resolveAllowedReadRoot(ec.AllowedReadRoots, in.Path, true); ok {
					target = altDir
					err = nil
				}
			}
			if err != nil && errors.Is(err, acp.ErrPathOutsideWorkspace) && canAccessOutsideWorkspace(ec) {
				extTarget, _, extErr := ec.Host.PathGuard().ResolveReadExternal(ctx, root, in.Path)
				if extErr == nil {
					target = extTarget
					err = nil
				}
			}
			if err != nil {
				return ToolOutput{IsError: true, Metadata: pathPolicyMetadata(err), Text: fmt.Sprintf("Grep denied: %v", err)}
			}
			if info, serr := ec.Host.Backend().Stat(ctx, target); serr == nil && !info.IsDir {
				onlyFile = target
			} else {
				searchRoot = target
			}
		}
	}
	if ec.Host.TargetOS() == "windows" && !isRemote {
		in.Glob = strings.ReplaceAll(in.Glob, `\`, "/")
		in.ExcludeGlob = strings.ReplaceAll(in.ExcludeGlob, `\`, "/")
	}
	if in.Context > 0 && in.OutputMode == "" {
		in.OutputMode = "content"
	}
	if isSpill && in.OutputMode == "" {
		in.OutputMode = "content"
	}
	opts := search.Options{
		Regex:      !in.FixedStrings,
		Case:       !in.IgnoreCase,
		IgnoreCase: in.IgnoreCase,
		Include:    expandBraces(in.Glob),
		Exclude:    expandBraces(in.ExcludeGlob),
	}
	if onlyFile == "" && in.Encoding == "" {
		switch in.OutputMode {
		case "", "files_with_matches":
			opts.FilesOnly = true
		case "count":
			opts.CountOnly = true
		}
	}
	var (
		hits      []search.Hit
		truncated bool
		err       error
	)
	if onlyFile != "" {
		rel := relDisplay(root, onlyFile, isRemote)
		if isSpill {
			rel = filepath.Base(onlyFile)
		} else if rel == onlyFile {
			rel = relDisplay(disp, onlyFile, isRemote)
		}
		if !isSpill && ec.SensitiveFilePolicy != "allow" && acp.IsSensitiveReadPath(rel) {
			return ToolOutput{Title: "Grep " + in.Pattern, Text: "No matches found." + withheldNote(1)}
		}
		if !matchesAnyGlob(opts.Include, rel, onlyFile) || (opts.Exclude != "" && matchesExcludeGlob(opts.Exclude, rel, onlyFile)) {
			return ToolOutput{Title: "Grep " + in.Pattern, Text: "No matches found."}
		}
		maxHits := 1
		switch in.OutputMode {
		case "content":
			maxHits = limit
		case "count":
			maxHits = search.Limit
		}
		if in.Encoding != "" && !isSpill {
			hits, truncated, err = grepEncoded(ctx, ec, []string{onlyFile}, searchRoot, in.Pattern, in.Encoding, opts, maxHits, 0, true)
		} else {
			hits, truncated, err = grepSingleFile(ctx, ec.Host, onlyFile, in.Pattern, opts, maxHits, isSpill)
		}
		// In single-file files_with_matches mode, maxHits=1 stops as soon as the
		// file is confirmed to match — the file list is complete, not truncated.
		if in.OutputMode != "count" {
			truncated = false
		}
	} else if in.Encoding != "" {
		var files []string
		files, err = ec.Host.Backend().ListFiles(ctx, searchRoot)
		if err == nil {
			perFileLimit := 0
			if in.OutputMode != "content" && in.OutputMode != "count" {
				perFileLimit = 1
			}
			hits, truncated, err = grepEncoded(ctx, ec, files, searchRoot, in.Pattern, in.Encoding, opts, search.Limit, perFileLimit, false)
		}
	} else {
		hits, truncated, err = ec.Host.Backend().Search(ctx, searchRoot, in.Pattern, opts, nil)
	}
	if err != nil {
		return ToolOutput{IsError: true, Title: "Grep " + in.Pattern, Text: fmt.Sprintf("Grep failed: %v", err)}
	}

	// Group hits per file, dropping files Read would block or gate.
	var order []string
	byFile := map[string][]search.Hit{}
	withheld := 0
	for _, h := range hits {
		if onlyFile != "" && h.Path != onlyFile {
			continue
		}
		rel := relDisplay(root, h.Path, isRemote)
		if isSpill {
			rel = filepath.Base(h.Path)
		} else if rel == h.Path {
			rel = relDisplay(disp, h.Path, isRemote)
		}
		if !isSpill && ec.SensitiveFilePolicy != "allow" && acp.IsSensitiveReadPath(rel) {
			if _, seen := byFile[rel]; !seen {
				withheld++
				byFile[rel] = nil
			}
			continue
		}
		if _, seen := byFile[rel]; !seen {
			order = append(order, rel)
		}
		byFile[rel] = append(byFile[rel], h)
	}
	if len(order) == 0 {
		return ToolOutput{Title: "Grep " + in.Pattern, Text: "No matches found." + withheldNote(withheld)}
	}

	var sb strings.Builder
	n := 0
	switch in.OutputMode {
	case "content":
		for _, rel := range order {
			seenLines := make(map[int]bool, len(byFile[rel]))
			var contextLines []string
			if in.Context > 0 && n < limit && sb.Len() < grepMaxBytes {
				if isSpill {
					if st, serr := os.Stat(onlyFile); serr == nil && st.Size() <= acp.MaxReadFileBytes {
						if rawBytes, rerr := os.ReadFile(onlyFile); rerr == nil {
							norm := strings.ReplaceAll(strings.ToValidUTF8(string(rawBytes), "\uFFFD"), "\r\n", "\n")
							contextLines = strings.Split(strings.TrimSuffix(norm, "\n"), "\n")
						}
					}
				} else if dt, e := agent.ReadDiskTextAs(ec.Host, byFile[rel][0].Path, in.Encoding); e == nil {
					contextLines = strings.Split(strings.TrimSuffix(dt.Text, "\n"), "\n")
				}
			}
			for _, h := range byFile[rel] {
				if n >= limit {
					break
				}
				needle := strings.TrimSuffix(strings.TrimRight(h.Text, "\r\n"), "…")
				if h.Line >= 0 && len(contextLines) > h.Line && strings.HasPrefix(contextLines[h.Line], needle) && sb.Len() < grepMaxBytes {
					radius := min(10, in.Context)
					for j := max(0, h.Line-radius); j <= min(len(contextLines)-1, h.Line+radius); j++ {
						if !seenLines[j] {
							fmt.Fprintf(&sb, "%s:%d:%s\n", rel, j+1, validUTF8Prefix(contextLines[j], maxLineChars))
							seenLines[j] = true
						}
					}
					n++
					continue
				}
				if seenLines[h.Line] {
					continue
				}
				seenLines[h.Line] = true
				line := strings.ReplaceAll(strings.ToValidUTF8(strings.TrimRight(h.Text, "\r\n"), "\uFFFD"), "\x00", "\uFFFD")
				if len(line) > maxLineChars {
					line = validUTF8Prefix(line, maxLineChars) + "…"
				}
				fmt.Fprintf(&sb, "%s:%d:%s\n", rel, h.Line+1, line)
				n++
			}
		}
	case "count":
		for _, rel := range order[:min(len(order), limit)] {
			total := 0
			for _, h := range byFile[rel] {
				if h.Count > 0 {
					total += h.Count
				} else {
					total++
				}
			}
			fmt.Fprintf(&sb, "%s:%d\n", rel, total)
			n++
		}
	default:
		for _, rel := range order[:min(len(order), limit)] {
			sb.WriteString(rel)
			sb.WriteByte('\n')
			n++
		}
	}
	if n >= limit {
		fmt.Fprintf(&sb, "(results capped at head_limit=%d)\n", limit)
	} else if truncated {
		fmt.Fprintf(&sb, "(search truncated at %d total matches; narrow pattern, path, or glob to see all results)\n", search.Limit)
	}
	sb.WriteString(withheldNote(withheld))
	body, spill := ShapeOutput(strings.TrimRight(sb.String(), "\n"), ec.ScratchDir, "grep", grepMaxBytes)
	return ToolOutput{
		Title:     fmt.Sprintf("Grep %s (%d files)", in.Pattern, len(order)),
		Text:      body,
		SpillPath: spill,
	}
}

func grepSingleFile(ctx context.Context, host agent.HostEnv, target, pattern string, opts search.Options, maxHits int, localOnly bool) ([]search.Hit, bool, error) {
	re, err := search.CompilePattern(pattern, opts)
	if err != nil {
		return nil, false, err
	}
	if maxHits <= 0 {
		maxHits = search.Limit
	}
	if localOnly || !host.IsRemote() {
		f, err := os.Open(target)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil, false, nil
			}
			return nil, false, err
		}
		defer f.Close()
		var sniff [8192]byte
		n, rerr := f.Read(sniff[:])
		if rerr != nil && !errors.Is(rerr, io.EOF) {
			return nil, false, rerr
		}
		if _, bom := workspace.DetectEncoding(sniff[:n], ""); bom == 2 {
			rd, e := workspace.TextReader(io.MultiReader(bytes.NewReader(sniff[:n]), f), "auto")
			if e != nil {
				return nil, false, e
			}
			return grepReader(ctx, rd, target, re, maxHits)
		}
		if !localOnly && bytes.IndexByte(sniff[:n], 0) >= 0 {
			return nil, false, nil
		}
		var r io.Reader = bytes.NewReader(sniff[:n])
		if !errors.Is(rerr, io.EOF) {
			r = io.MultiReader(r, f)
		}
		return grepReader(ctx, r, target, re, maxHits)
	}
	_, data, exists, _, err := workspace.OpenDataBounded(host.Backend().FileStore(), target, acp.MaxReadFileBytes)
	if errors.Is(err, workspace.ErrFileTooLarge) {
		err = acp.ErrFileTooLarge
	}
	if err != nil || !exists {
		return nil, false, err
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return nil, false, nil
	}
	return grepReader(ctx, bytes.NewReader(data), target, re, maxHits)
}

func grepReader(ctx context.Context, r io.Reader, target string, re *regexp.Regexp, maxHits int) ([]search.Hit, bool, error) {
	br := bufio.NewReaderSize(r, 64*1024)
	var hits []search.Hit
	truncated := false
	for lineIdx := 0; ; lineIdx++ {
		if lineIdx&255 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, false, err
			}
		}
		rawLine, err := br.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, false, err
		}
		if rawLine == "" && errors.Is(err, io.EOF) {
			break
		}
		line := strings.TrimSuffix(rawLine, "\n")
		line = strings.TrimSuffix(line, "\r")
		if lineIdx == 0 {
			line = strings.TrimPrefix(line, "\xef\xbb\xbf")
		}
		if re.MatchString(line) {
			if len(hits) >= maxHits {
				truncated = true
				break
			}
			stored := line
			if len(stored) > maxLineChars {
				stored = validUTF8Prefix(stored, maxLineChars) + "…"
			}
			hits = append(hits, search.Hit{
				Path: target,
				Line: lineIdx,
				Text: stored,
			})
		}
		if errors.Is(err, io.EOF) {
			break
		}
	}
	return hits, truncated, nil
}

func matchesExcludeGlob(exclude, rel, abs string) bool {
	exclude = strings.TrimSpace(exclude)
	if exclude == "" {
		return false
	}
	slashRel := strings.TrimPrefix(filepath.ToSlash(rel), "./")
	base := path.Base(filepath.ToSlash(abs))
	for _, raw := range strings.Split(exclude, ",") {
		pat := strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(raw), "./"), "/")
		if pat == "" {
			continue
		}
		if globMatch(pat, slashRel) || globMatch(pat, base) || strings.HasPrefix(slashRel, pat+"/") || globMatch(pat+"/**", slashRel) {
			return true
		}
		if !strings.Contains(pat, "/") {
			for _, seg := range strings.Split(path.Dir(slashRel), "/") {
				if seg != "." && globMatch(pat, seg) {
					return true
				}
			}
		}
	}
	return false
}

func matchesAnyGlob(include, rel, abs string) bool {
	include = strings.TrimSpace(include)
	if include == "" {
		return true
	}
	slashRel := filepath.ToSlash(rel)
	base := path.Base(filepath.ToSlash(abs))
	for _, raw := range strings.Split(include, ",") {
		pat := strings.TrimSpace(raw)
		if pat == "" {
			continue
		}
		if globMatch(pat, slashRel) || globMatch(pat, base) {
			return true
		}
	}
	return false
}

func withheldNote(n int) string {
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("\n(matches in %d sensitive file(s) withheld by policy)", n)
}

const maxBraceExpansions = 64

// expandBraces turns patterns like "{src,pkg}/*.{ts,tsx}" into the
// comma-separated include list understood by search.Options.Include.
func expandBraces(glob string) string {
	glob = strings.TrimSpace(glob)
	if glob == "" {
		return ""
	}
	return strings.Join(expandBracesList(glob), ",")
}

// expandBracesList recursively expands one or more {a,b} brace groups (including
// nested groups), bounded by maxBraceExpansions to avoid combinatorial blowup.
func expandBracesList(pattern string) []string {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		return nil
	}
	open, closeIdx, alts, ok := findExpandableBrace(pattern)
	if !ok {
		return []string{pattern}
	}
	prefix := pattern[:open]
	suffix := pattern[closeIdx+1:]
	out := make([]string, 0, len(alts))
	seen := make(map[string]struct{}, len(alts))
	for _, alt := range alts {
		if len(out) >= maxBraceExpansions {
			break
		}
		expanded := expandBracesList(prefix + alt + suffix)
		for _, item := range expanded {
			if _, dup := seen[item]; dup {
				continue
			}
			seen[item] = struct{}{}
			out = append(out, item)
			if len(out) >= maxBraceExpansions {
				break
			}
		}
	}
	return out
}

// findExpandableBrace finds the first balanced `{a,b,...}` containing at least
// one top-level comma (handling nested braces cleanly).
func findExpandableBrace(s string) (open, closeIdx int, alts []string, ok bool) {
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			continue
		}
		if s[i] != '{' {
			continue
		}
		depth := 0
		var parts []string
		segStart := i + 1
		foundClose := -1
		for j := i; j < len(s); j++ {
			if s[j] == '\\' && j+1 < len(s) {
				j++
				continue
			}
			switch s[j] {
			case '{':
				depth++
			case '}':
				depth--
				if depth == 0 {
					parts = append(parts, s[segStart:j])
					foundClose = j
				}
			case ',':
				if depth == 1 {
					parts = append(parts, s[segStart:j])
					segStart = j + 1
				}
			}
			if foundClose >= 0 {
				break
			}
		}
		if foundClose < 0 {
			return -1, -1, nil, false
		}
		if len(parts) >= 2 {
			return i, foundClose, parts, true
		}
		i = foundClose
	}
	return -1, -1, nil, false
}

// Explicitly encoded searches bypass byte-oriented binary detection and prefilters.
func grepEncoded(ctx context.Context, ec *ExecContext, files []string, root, pattern, hint string, opts search.Options, limit, perFileLimit int, single bool) ([]search.Hit, bool, error) {
	re, err := search.CompilePattern(pattern, opts)
	if err != nil {
		return nil, false, err
	}
	if _, _, e := workspace.DecodeFile(nil, hint); e != nil {
		return nil, false, e
	}
	// The caller has authorized this search directory, which can be an
	// allowed read root or a bypass-mode directory outside the workspace.
	// Recheck each candidate against that directory after resolving links.
	guard := ec.Host.PathGuard()
	guard.Root = root
	var hits []search.Hit
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		if !single {
			resolved, e := guard.ResolveRead(ctx, root, file)
			if e != nil {
				continue
			}
			file = resolved
			rel := relDisplay(root, file, ec.Host.IsRemote())
			if !matchesAnyGlob(opts.Include, rel, file) || (opts.Exclude != "" && matchesExcludeGlob(opts.Exclude, rel, file)) || ec.SensitiveFilePolicy != "allow" && acp.IsSensitiveReadPath(rel) {
				continue
			}
		}
		dt, e := agent.ReadDiskTextAs(ec.Host, file, hint)
		if e != nil {
			if single || errors.Is(e, os.ErrPermission) {
				return nil, false, e
			}
			continue
		}
		maxForFile := limit - len(hits)
		if perFileLimit > 0 && perFileLimit < maxForFile {
			maxForFile = perFileLimit
		}
		found, more, e := grepReader(ctx, strings.NewReader(dt.Text), file, re, maxForFile)
		if e != nil {
			return nil, false, e
		}
		hits = append(hits, found...)
		if (perFileLimit <= 0 && more) || len(hits) >= limit {
			return hits, true, nil
		}
	}
	return hits, false, nil
}
