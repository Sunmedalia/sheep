package tools

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"dodo/internal/acp"
)

type editMatchResult struct {
	matched        bool
	exact          bool   // true when strings.Replace(updated, oldActual, newActual, count) should be used
	oldActual      string // used when exact == true
	newActual      string
	count          int
	startByte      int // used when exact == false (single-span byte replacement)
	endByte        int
	note           string
	ambiguousCount int
	ambiguousLines string
}

type textLineSpan struct {
	start int // byte offset of line start in text
	end   int // byte offset of '\n' (or len(text) for last line without trailing '\n')
	body  string
}

func splitLineSpans(text string) []textLineSpan {
	if text == "" {
		return nil
	}
	n := strings.Count(text, "\n") + 1
	spans := make([]textLineSpan, 0, n)
	pos := 0
	for {
		nl := strings.IndexByte(text[pos:], '\n')
		if nl < 0 {
			spans = append(spans, textLineSpan{start: pos, end: len(text), body: text[pos:]})
			break
		}
		end := pos + nl
		spans = append(spans, textLineSpan{start: pos, end: end, body: text[pos:end]})
		pos = end + 1
		if pos == len(text) {
			break
		}
	}
	return spans
}

// resolveEditMatch attempts exact matching first, then progressively falls back
// to safe unique-match strategies:
//  1. Exact substring match (supports replaceAll).
//  2. Stripping accidentally pasted Read line-number prefixes ("   123\t").
//  3. Line-based match ignoring trailing horizontal whitespace (unique match only).
//  4. Line-based match with uniform block indentation shift, preserving relative
//     indentation and shifting newS identically (unique match only).
func resolveEditMatch(text, oldS, newS string, replaceAll bool) editMatchResult {
	if count := strings.Count(text, oldS); count > 0 {
		if count == 1 || replaceAll {
			return editMatchResult{
				matched:   true,
				exact:     true,
				oldActual: oldS,
				newActual: newS,
				count:     count,
			}
		}
		return editMatchResult{
			ambiguousCount: count,
			ambiguousLines: matchLines(text, oldS, 8),
		}
	}

	// Never broaden replace_all to a substring recovered from numbered lines.
	if replaceAll {
		return editMatchResult{}
	}

	// A numeric TSV column is not evidence of a Read prefix. Only strip
	// prefixes when the supplied rows match Read output at those line numbers.
	if stripped, ok := stripReadLineNumberPrefixes(oldS); ok && stripped != "" {
		first, _, _ := strings.Cut(oldS, "\t")
		line, err := strconv.Atoi(strings.TrimSpace(first))
		pos := strings.Index(text, stripped)
		if err == nil && pos >= 0 && (pos == 0 || text[pos-1] == '\n') &&
			strings.Count(text[:pos], "\n")+1 == line && strings.Count(text, stripped) == 1 {
			rows := strings.Count(strings.TrimSuffix(oldS, "\n"), "\n") + 1
			rendered := renderLines(text, line, rows, false)
			if strings.TrimSuffix(rendered, "\n") == strings.TrimSuffix(oldS, "\n") {
				if sn, ok := stripReadLineNumberPrefixes(newS); ok {
					newFirst, _, _ := strings.Cut(newS, "\t")
					if newFirst == first {
						newS = sn
					}
				}
				return editMatchResult{
					matched: true, exact: true, oldActual: stripped, newActual: newS, count: 1,
					note: "stripped pasted Read line-number prefixes",
				}
			}
		}
	}

	trailingNL := strings.HasSuffix(oldS, "\n")
	trimmedOld := oldS
	if trailingNL {
		trimmedOld = strings.TrimSuffix(oldS, "\n")
	}
	oldLines := strings.Split(trimmedOld, "\n")
	fileLines := splitLineSpans(text)
	if len(oldLines) == 0 || len(oldLines) > len(fileLines) {
		return editMatchResult{}
	}

	buildSpan := func(w int) (int, int) {
		segStart := fileLines[w].start
		segEnd := fileLines[w+len(oldLines)-1].end
		if trailingNL && segEnd < len(text) && text[segEnd] == '\n' {
			segEnd++
		}
		return segStart, segEnd
	}
	// Strategy 3: unique match ignoring trailing horizontal whitespace.
	var wsMatches []int
	for w := 0; w <= len(fileLines)-len(oldLines); w++ {
		ok := true
		for k := range oldLines {
			if strings.TrimRight(fileLines[w+k].body, " \t") != strings.TrimRight(oldLines[k], " \t") {
				ok = false
				break
			}
		}
		if ok {
			wsMatches = append(wsMatches, w)
			if len(wsMatches) > 8 {
				break
			}
		}
	}
	if len(wsMatches) == 1 {
		segStart, segEnd := buildSpan(wsMatches[0])
		return editMatchResult{
			matched:   true,
			exact:     false,
			newActual: newS,
			startByte: segStart,
			endByte:   segEnd,
			count:     1,
			note:      "matched ignoring trailing whitespace",
		}
	}
	if len(wsMatches) > 1 {
		return editMatchResult{
			ambiguousCount: len(wsMatches),
			ambiguousLines: formatWindowLines(wsMatches),
		}
	}

	// Strategy 4: unique match with uniform block indentation shift.
	oldIndent, hasNonEmpty := commonLeadingIndent(oldLines)
	if !hasNonEmpty {
		return editMatchResult{}
	}
	oldRel := make([]string, len(oldLines))
	for i, l := range oldLines {
		if strings.TrimSpace(l) == "" {
			oldRel[i] = ""
		} else {
			oldRel[i] = strings.TrimRight(strings.TrimPrefix(l, oldIndent), " \t")
		}
	}
	var indentMatches []struct {
		win        int
		fileIndent string
	}
	// A uniform indentation change preserves the first non-blank line's body.
	// Reject unrelated windows before constructing and scanning their full contents.
	anchor := 0
	for oldRel[anchor] == "" {
		anchor++
	}
	anchorText := strings.TrimLeft(oldRel[anchor], " \t")
	windowBodies := make([]string, len(oldLines))
	for w := 0; w <= len(fileLines)-len(oldLines); w++ {
		if strings.Trim(fileLines[w+anchor].body, " \t") != anchorText {
			continue
		}
		for k := range oldLines {
			windowBodies[k] = fileLines[w+k].body
		}
		fileIndent, okNonEmpty := commonLeadingIndent(windowBodies)
		if !okNonEmpty {
			continue
		}
		ok := true
		for k := range oldLines {
			if oldRel[k] == "" {
				if strings.TrimSpace(windowBodies[k]) != "" {
					ok = false
					break
				}
				continue
			}
			if strings.TrimSpace(windowBodies[k]) == "" {
				ok = false
				break
			}
			rel := strings.TrimRight(strings.TrimPrefix(windowBodies[k], fileIndent), " \t")
			if rel != oldRel[k] {
				ok = false
				break
			}
		}
		if ok {
			indentMatches = append(indentMatches, struct {
				win        int
				fileIndent string
			}{win: w, fileIndent: fileIndent})
			if len(indentMatches) > 8 {
				break
			}
		}
	}
	if len(indentMatches) == 1 {
		m := indentMatches[0]
		reindented, ok := reindentReplacement(newS, oldIndent, m.fileIndent)
		if ok {
			segStart, segEnd := buildSpan(m.win)
			return editMatchResult{
				matched:   true,
				exact:     false,
				newActual: reindented,
				startByte: segStart,
				endByte:   segEnd,
				count:     1,
				note:      "matched with uniform indentation adjustment",
			}
		}
	}
	if len(indentMatches) > 1 {
		wins := make([]int, len(indentMatches))
		for i, m := range indentMatches {
			wins[i] = m.win
		}
		return editMatchResult{
			ambiguousCount: len(indentMatches),
			ambiguousLines: formatWindowLines(wins),
		}
	}

	return editMatchResult{}
}

// stripReadLineNumberPrefixes removes Read's "%6d\t" line-number prefixes when
// every non-empty line in s carries such a prefix.
func stripReadLineNumberPrefixes(s string) (string, bool) {
	if s == "" {
		return s, false
	}
	trailingNL := strings.HasSuffix(s, "\n")
	body := s
	if trailingNL {
		body = strings.TrimSuffix(s, "\n")
	}
	lines := strings.Split(body, "\n")
	out := make([]string, len(lines))
	matchedLines := 0
	for i, line := range lines {
		if strings.TrimSpace(line) == "" {
			out[i] = line
			continue
		}
		rest, ok := cutReadLinePrefix(line)
		if !ok {
			return s, false
		}
		out[i] = rest
		matchedLines++
	}
	if matchedLines == 0 {
		return s, false
	}
	res := strings.Join(out, "\n")
	if trailingNL {
		res += "\n"
	}
	return res, true
}

func cutReadLinePrefix(line string) (string, bool) {
	i := 0
	for i < len(line) && line[i] == ' ' {
		i++
	}
	digitStart := i
	for i < len(line) && line[i] >= '0' && line[i] <= '9' {
		i++
	}
	if i == digitStart || i >= len(line) || line[i] != '\t' {
		return "", false
	}
	// Read right-aligns a positive decimal number in a six-character field.
	if i != max(6, i-digitStart) || line[digitStart] == '0' {
		return "", false
	}
	return line[i+1:], true
}

func leadingWhitespace(s string) string {
	i := 0
	for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
		i++
	}
	return s[:i]
}

// commonLeadingIndent returns the longest shared leading-whitespace prefix across
// all non-empty lines, plus whether at least one non-empty line existed.
func commonLeadingIndent(lines []string) (string, bool) {
	found := false
	prefix := ""
	for _, l := range lines {
		if strings.TrimSpace(l) == "" {
			continue
		}
		ws := leadingWhitespace(l)
		if !found {
			prefix = ws
			found = true
			continue
		}
		n := min(len(prefix), len(ws))
		k := 0
		for k < n && prefix[k] == ws[k] {
			k++
		}
		prefix = prefix[:k]
	}
	return prefix, found
}

// reindentReplacement shifts every non-empty line of newS from oldIndent to
// fileIndent. Returns false if any non-empty line in newS is outdented below
// oldIndent so we never corrupt indentation.
func reindentReplacement(newS, oldIndent, fileIndent string) (string, bool) {
	if len(newS) > acp.MaxWriteFileBytes {
		return "", false
	}
	if oldIndent == fileIndent {
		return newS, true
	}
	// Account for expansion before allocating any indented copies.
	size := len(newS)
	for line := range strings.SplitSeq(newS, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if !strings.HasPrefix(line, oldIndent) {
			return "", false
		}
		size += len(fileIndent) - len(oldIndent)
		if size > acp.MaxWriteFileBytes {
			return "", false
		}
	}
	var out strings.Builder
	out.Grow(size)
	for line := range strings.SplitAfterSeq(newS, "\n") {
		if strings.TrimSpace(line) != "" {
			out.WriteString(fileIndent)
			line = strings.TrimPrefix(line, oldIndent)
		}
		out.WriteString(line)
	}
	return out.String(), true
}

func formatWindowLines(wins []int) string {
	parts := make([]string, len(wins))
	for i, w := range wins {
		parts[i] = strconv.Itoa(w + 1)
	}
	return strings.Join(parts, ", ")
}

// findClosestMatchDiagnostic locates the highest-similarity line window in text
// when oldS fails to match, returning a bounded Read-numbered snippet so the
// model can self-correct without re-reading the entire file.
func findClosestMatchDiagnostic(text, oldS string) string {
	fileLines := splitLineSpans(text)
	if len(fileLines) == 0 {
		return ""
	}
	queryRaw := oldS
	if stripped, ok := stripReadLineNumberPrefixes(oldS); ok && stripped != "" {
		queryRaw = stripped
	}
	queryLines := strings.Split(strings.TrimSuffix(queryRaw, "\n"), "\n")
	normQuery := make([]string, len(queryLines))
	queryTokens := make([]map[string]struct{}, len(queryLines))
	nonEmptyCount := 0
	longestAnchorIdx := -1
	longestAnchorLen := 0
	for i, l := range queryLines {
		nl := normalizeDiagLine(l)
		normQuery[i] = nl
		if nl != "" {
			nonEmptyCount++
			queryTokens[i] = tokenizeDiagLine(nl)
			if len(nl) > longestAnchorLen {
				longestAnchorLen = len(nl)
				longestAnchorIdx = i
			}
		}
	}
	if nonEmptyCount == 0 {
		return ""
	}

	winLen := len(queryLines)
	if winLen > len(fileLines) {
		winLen = len(fileLines)
	}
	if winLen <= 0 {
		return ""
	}

	// Build candidate start indices. Scan every window for typical files; for huge
	// files (> 2500 lines), anchor on lines sharing at least one token with the
	// longest non-empty query line to stay fast.
	var candidates []int
	maxStart := len(fileLines) - winLen
	if len(fileLines) <= 2500 {
		candidates = make([]int, maxStart+1)
		for i := 0; i <= maxStart; i++ {
			candidates[i] = i
		}
	} else {
		seen := make(map[int]struct{})
		anchorToks := queryTokens[longestAnchorIdx]
		for fl := 0; fl < len(fileLines); fl++ {
			nl := normalizeDiagLine(fileLines[fl].body)
			if nl == "" {
				continue
			}
			hit := false
			for tok := range anchorToks {
				if len(tok) >= 3 && strings.Contains(nl, tok) {
					hit = true
					break
				}
			}
			if !hit {
				continue
			}
			start := max(0, min(maxStart, fl-longestAnchorIdx))
			if _, ok := seen[start]; !ok {
				seen[start] = struct{}{}
				candidates = append(candidates, start)
			}
		}
	}
	if len(candidates) == 0 {
		return ""
	}

	normFile := make([]string, len(fileLines))
	for i, s := range fileLines {
		normFile[i] = normalizeDiagLine(s.body)
	}

	bestStart := -1
	bestScore := 0.0
	for _, start := range candidates {
		score := 0.0
		for k := 0; k < winLen; k++ {
			q := normQuery[k]
			if q == "" {
				continue
			}
			f := normFile[start+k]
			if f == "" {
				continue
			}
			switch {
			case q == f:
				score += 1.0
			case strings.Contains(f, q) || strings.Contains(q, f):
				shorter := min(len(q), len(f))
				longer := max(len(q), len(f))
				score += 0.5 + 0.4*(float64(shorter)/float64(longer))
			default:
				score += 0.9 * tokenDice(queryTokens[k], tokenizeDiagLine(f))
			}
		}
		avg := score / float64(nonEmptyCount)
		if avg > bestScore {
			bestScore = avg
			bestStart = start
		}
	}
	if bestStart < 0 || bestScore < 0.25 {
		return ""
	}
	from := max(1, bestStart+1-1)
	to := min(len(fileLines), bestStart+winLen+1)
	if to-from+1 > 14 {
		to = from + 13
	}
	body := strings.TrimRight(renderLines(text, from, to-from+1, false), "\n")
	if body == "" {
		return ""
	}
	return fmt.Sprintf("Closest match around lines %d-%d:\n%s", from, to, body)
}

func normalizeDiagLine(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

func tokenizeDiagLine(norm string) map[string]struct{} {
	out := map[string]struct{}{}
	start := -1
	for i, r := range norm {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
			if start < 0 {
				start = i
			}
		} else if start >= 0 {
			out[norm[start:i]] = struct{}{}
			start = -1
		}
	}
	if start >= 0 {
		out[norm[start:]] = struct{}{}
	}
	return out
}

func tokenDice(a, b map[string]struct{}) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	overlap := 0
	for k := range a {
		if _, ok := b[k]; ok {
			overlap++
		}
	}
	return 2.0 * float64(overlap) / float64(len(a)+len(b))
}

type editLineRange struct {
	start int // 1-based inclusive
	end   int // 1-based inclusive
}

// recordEditRange shifts previously recorded ranges for a replacement at
// bytePos (replacing oldChunk with newChunk) and appends the new range.
func recordEditRange(ranges []editLineRange, textBefore string, bytePos int, oldChunk, newChunk string) []editLineRange {
	startLn := strings.Count(textBefore[:bytePos], "\n") + 1
	return recordEditRangeAt(ranges, startLn, strings.Count(oldChunk, "\n"), strings.Count(newChunk, "\n"), true)
}

// recordEditRangeAt updates existing ranges for a replacement starting at
// 1-based startLn and optionally appends the new range.
func recordEditRangeAt(ranges []editLineRange, startLn, oldNL, newNL int, appendNew bool) []editLineRange {
	oldEndLn := startLn + oldNL
	newEndLn := startLn + newNL
	delta := newNL - oldNL

	for i := range ranges {
		r := &ranges[i]
		if r.start > oldEndLn {
			r.start += delta
			r.end += delta
		} else if r.end >= startLn {
			if startLn < r.start {
				r.start = startLn
			}
			shiftedEnd := r.end + delta
			if newEndLn > shiftedEnd {
				r.end = newEndLn
			} else {
				r.end = shiftedEnd
			}
			if r.end < r.start {
				r.end = r.start
			}
		}
	}
	if appendNew {
		ranges = append(ranges, editLineRange{start: startLn, end: newEndLn})
	}
	return ranges
}

// formatEditedSnippets merges edited line ranges with surrounding context and
// renders up to 3 bounded numbered snippets sharing the editSnippetMax budget.
func formatEditedSnippets(text string, ranges []editLineRange) string {
	if text == "" {
		return "(empty file)"
	}
	if len(ranges) == 0 {
		return ""
	}
	totalLines := strings.Count(strings.TrimSuffix(text, "\n"), "\n") + 1
	expanded := make([]editLineRange, 0, len(ranges))
	for _, r := range ranges {
		from := max(1, r.start-editContextLines)
		to := min(totalLines, r.end+editContextLines)
		if to < from {
			to = from
		}
		expanded = append(expanded, editLineRange{start: from, end: to})
	}
	sort.Slice(expanded, func(i, j int) bool {
		if expanded[i].start != expanded[j].start {
			return expanded[i].start < expanded[j].start
		}
		return expanded[i].end < expanded[j].end
	})
	merged := make([]editLineRange, 0, len(expanded))
	for _, r := range expanded {
		if len(merged) == 0 || r.start > merged[len(merged)-1].end+1 {
			merged = append(merged, r)
		} else if r.end > merged[len(merged)-1].end {
			merged[len(merged)-1].end = r.end
		}
	}

	const maxWindows = 3
	budget := editSnippetMax
	var sections []string
	shown := 0
	for _, w := range merged {
		if shown >= maxWindows || budget <= 0 {
			break
		}
		want := w.end - w.start + 1
		if want > budget {
			want = budget
		}
		body := strings.TrimRight(renderLines(text, w.start, want, false), "\n")
		if body != "" {
			sections = append(sections, body)
			budget -= want
			shown++
		}
	}
	if len(merged) > shown {
		sections = append(sections, fmt.Sprintf("... (%d more edited section(s) omitted)", len(merged)-shown))
	}
	return strings.Join(sections, "\n...\n")
}
