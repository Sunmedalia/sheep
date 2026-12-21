package git

import (
	"strconv"
	"strings"
)

// ParsedPatchLineKind classifies one line inside a unified diff hunk.
type ParsedPatchLineKind uint8

const (
	PatchLineContext ParsedPatchLineKind = iota
	PatchLineAdd
	PatchLineDel
)

// ParsedPatchLine is one line of a parsed unified diff hunk with 1-based line numbers.
type ParsedPatchLine struct {
	Kind   ParsedPatchLineKind
	OldNum int
	NewNum int
	Text   string
}

// ParsedPatchHunk is one @@ ... @@ hunk belonging to a ParsedPatchFile.
type ParsedPatchHunk struct {
	Header   string
	OldStart int
	OldCount int
	NewStart int
	NewCount int
	Lines    []ParsedPatchLine
}

// ParsedPatchFile is one file section from a multi-file unified diff (e.g. `gh pr diff`).
type ParsedPatchFile struct {
	OldPath   string
	NewPath   string
	Status    string // "M", "A", "D", "R"
	Binary    bool
	Additions int
	Deletions int
	Hunks     []ParsedPatchHunk
}

// DisplayPath returns the primary display path for a parsed patch file.
func (f ParsedPatchFile) DisplayPath() string {
	if f.NewPath != "" && f.NewPath != "/dev/null" {
		return f.NewPath
	}
	return f.OldPath
}

// ParseUnifiedDiff parses raw multi-file `git diff` / `gh pr diff` output into
// structured file entries and hunks with accurate 1-based old/new line numbers.
func ParseUnifiedDiff(patch string) []ParsedPatchFile {
	if strings.TrimSpace(patch) == "" {
		return nil
	}
	lines := strings.Split(strings.ReplaceAll(patch, "\r\n", "\n"), "\n")
	var files []ParsedPatchFile
	var curFile *ParsedPatchFile
	var curHunk *ParsedPatchHunk
	oldLine, newLine := 0, 0

	flushHunk := func() {
		if curFile != nil && curHunk != nil {
			curFile.Hunks = append(curFile.Hunks, *curHunk)
			curHunk = nil
		}
	}
	flushFile := func() {
		flushHunk()
		if curFile != nil {
			if curFile.Status == "" {
				switch {
				case curFile.OldPath == "" || curFile.OldPath == "/dev/null":
					curFile.Status = "A"
				case curFile.NewPath == "" || curFile.NewPath == "/dev/null":
					curFile.Status = "D"
				case curFile.OldPath != curFile.NewPath:
					curFile.Status = "R"
				default:
					curFile.Status = "M"
				}
			}
			files = append(files, *curFile)
			curFile = nil
		}
	}

	for _, line := range lines {
		if strings.HasPrefix(line, "diff --git ") {
			flushFile()
			oldP, newP := parseDiffGitHeader(line)
			curFile = &ParsedPatchFile{
				OldPath: oldP,
				NewPath: newP,
			}
			continue
		}
		if curFile == nil {
			// Support bare `--- a/...` patches without a leading `diff --git` line.
			if strings.HasPrefix(line, "--- ") {
				curFile = &ParsedPatchFile{OldPath: cleanPatchPath(strings.TrimPrefix(line, "--- "))}
			}
			continue
		}
		if curHunk == nil {
			switch {
			case strings.HasPrefix(line, "new file mode "):
				curFile.Status = "A"
				continue
			case strings.HasPrefix(line, "deleted file mode "):
				curFile.Status = "D"
				continue
			case strings.HasPrefix(line, "rename from "):
				curFile.Status = "R"
				curFile.OldPath = unquotePatchPath(strings.TrimPrefix(line, "rename from "))
				continue
			case strings.HasPrefix(line, "rename to "):
				curFile.Status = "R"
				curFile.NewPath = unquotePatchPath(strings.TrimPrefix(line, "rename to "))
				continue
			case strings.HasPrefix(line, "Binary files ") || line == "GIT binary patch":
				curFile.Binary = true
				continue
			case strings.HasPrefix(line, "--- "):
				p := cleanPatchPath(strings.TrimPrefix(line, "--- "))
				if p == "/dev/null" {
					curFile.Status = "A"
					curFile.OldPath = ""
				} else if p != "" {
					curFile.OldPath = p
				}
				continue
			case strings.HasPrefix(line, "+++ "):
				p := cleanPatchPath(strings.TrimPrefix(line, "+++ "))
				if p == "/dev/null" {
					curFile.Status = "D"
					curFile.NewPath = ""
				} else if p != "" {
					curFile.NewPath = p
				}
				continue
			}
		}
		if m := hunkRangeRE.FindStringSubmatch(line); m != nil {
			flushHunk()
			oldStart, _ := strconv.Atoi(m[1])
			oldCount := 1
			if m[2] != "" {
				oldCount, _ = strconv.Atoi(m[2])
			}
			newStart, _ := strconv.Atoi(m[3])
			newCount := 1
			if m[4] != "" {
				newCount, _ = strconv.Atoi(m[4])
			}
			curHunk = &ParsedPatchHunk{
				Header:   line,
				OldStart: oldStart,
				OldCount: oldCount,
				NewStart: newStart,
				NewCount: newCount,
			}
			oldLine = oldStart
			newLine = newStart
			continue
		}
		if curHunk == nil {
			continue
		}
		if line == "" {
			// Trailing empty split line after final newline.
			continue
		}
		switch line[0] {
		case ' ':
			curHunk.Lines = append(curHunk.Lines, ParsedPatchLine{
				Kind:   PatchLineContext,
				OldNum: oldLine,
				NewNum: newLine,
				Text:   line[1:],
			})
			oldLine++
			newLine++
		case '+':
			curHunk.Lines = append(curHunk.Lines, ParsedPatchLine{
				Kind:   PatchLineAdd,
				NewNum: newLine,
				Text:   line[1:],
			})
			curFile.Additions++
			newLine++
		case '-':
			curHunk.Lines = append(curHunk.Lines, ParsedPatchLine{
				Kind:   PatchLineDel,
				OldNum: oldLine,
				Text:   line[1:],
			})
			curFile.Deletions++
			oldLine++
		case '\\':
			// "\ No newline at end of file" — keep metadata out of numbered code lines.
		default:
			flushHunk()
		}
	}
	flushFile()
	return files
}

func parseDiffGitHeader(line string) (oldPath, newPath string) {
	rest := strings.TrimPrefix(line, "diff --git ")
	// Handle quoted paths ("a/..." "b/...") as well as standard unquoted a/... b/...
	if strings.HasPrefix(rest, "\"") {
		a, rem, ok := cutQuotedPath(rest)
		if ok {
			b, _, ok2 := cutQuotedPath(strings.TrimLeft(rem, " "))
			if ok2 {
				return stripABPrefix(a, "a/"), stripABPrefix(b, "b/")
			}
		}
	}
	if idx := strings.Index(rest, " b/"); idx > 0 {
		a := rest[:idx]
		b := rest[idx+1:]
		return stripABPrefix(a, "a/"), stripABPrefix(b, "b/")
	}
	fields := strings.Fields(rest)
	if len(fields) >= 2 {
		return stripABPrefix(fields[0], "a/"), stripABPrefix(fields[1], "b/")
	}
	return "", ""
}

func cutQuotedPath(s string) (val, rest string, ok bool) {
	if !strings.HasPrefix(s, "\"") {
		return "", s, false
	}
	escaped := false
	for i := 1; i < len(s); i++ {
		if escaped {
			escaped = false
			continue
		}
		if s[i] == '\\' {
			escaped = true
			continue
		}
		if s[i] == '"' {
			raw := s[:i+1]
			unq, err := strconv.Unquote(raw)
			if err != nil {
				unq = s[1:i]
			}
			return unq, s[i+1:], true
		}
	}
	return "", s, false
}

func cleanPatchPath(s string) string {
	// Strip optional trailing timestamp after tab.
	if idx := strings.IndexByte(s, '\t'); idx >= 0 {
		s = s[:idx]
	}
	s = strings.TrimSpace(s)
	if s == "/dev/null" {
		return s
	}
	s = unquotePatchPath(s)
	if strings.HasPrefix(s, "a/") {
		return s[2:]
	}
	if strings.HasPrefix(s, "b/") {
		return s[2:]
	}
	return s
}

func unquotePatchPath(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "\"") && strings.HasSuffix(s, "\"") && len(s) >= 2 {
		if unq, err := strconv.Unquote(s); err == nil {
			return unq
		}
	}
	return s
}

func stripABPrefix(s, prefix string) string {
	return strings.TrimPrefix(unquotePatchPath(s), prefix)
}
