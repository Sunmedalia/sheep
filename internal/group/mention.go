package group

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ParseResult contains disambiguated @mentions and @file references extracted from a message.
type ParseResult struct {
	Targets         []Member
	MentionAliases  []string
	Broadcast       bool
	FileRefs        []FileRef
	UnknownMentions []string
}

// isMentionBoundary reports whether r may legally precede an '@' trigger.
// Rejects ASCII letters/digits/'_'/'-'/'.' so email addresses like foo@bar.com never match,
// while allowing CJK characters directly before '@' (e.g. "请@claude看一下").
func isMentionBoundary(r rune) bool {
	if unicode.IsSpace(r) {
		return true
	}
	if r > 0x7F {
		return true
	}
	switch r {
	case ',', '.', ';', ':', '!', '?', '(', ')', '[', ']', '{', '}', '<', '>', '"', '\'':
		return true
	default:
		return false
	}
}

func isTokenTerminator(r rune) bool {
	if unicode.IsSpace(r) {
		return true
	}
	switch r {
	case ',', ';', '!', '?', ')', ']', '}', '>', '"', '\'',
		'，', '。', '！', '？', '；', '：', '（', '）', '【', '】', '「', '」', '、', '《', '》':
		return true
	default:
		return false
	}
}

func isASCIIAliasChar(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-'
}

func parseLineRangeSuffix(tok string) (path string, startLine, endLine int, hasLines bool) {
	idx := strings.LastIndex(tok, ":L")
	if idx <= 0 {
		idx = strings.LastIndex(tok, ":l")
	}
	if idx <= 0 {
		return tok, 0, 0, false
	}
	rng := tok[idx+2:]
	if rng == "" {
		return tok, 0, 0, false
	}
	if dash := strings.IndexByte(rng, '-'); dash > 0 {
		aStr := rng[:dash]
		bStr := strings.TrimLeft(rng[dash+1:], "Ll")
		a, errA := strconv.Atoi(aStr)
		b, errB := strconv.Atoi(bStr)
		if errA == nil && errB == nil && a > 0 && b >= a {
			return tok[:idx], a, b, true
		}
		return tok, 0, 0, false
	}
	a, err := strconv.Atoi(rng)
	if err == nil && a > 0 {
		return tok[:idx], a, a, true
	}
	return tok, 0, 0, false
}

func looksLikeFileRef(tok string) bool {
	if tok == "" {
		return false
	}
	if strings.ContainsAny(tok, `/\`) {
		return true
	}
	if strings.Contains(tok, ".") {
		return true
	}
	if _, _, _, ok := parseLineRangeSuffix(tok); ok {
		return true
	}
	return false
}

// ParseMentions parses @alias, @all/@everyone, and @file[:L1-L2] references from body.
// It skips fenced code blocks (```...```), inline code (`...`), and email addresses.
// Self-mentions are ignored and targets are deduplicated in first-appearance order.
func ParseMentions(body string, members []Member, senderAlias string) ParseResult {
	var res ParseResult
	if body == "" {
		return res
	}
	normSender := NormalizeAlias(senderAlias)
	byAlias := make(map[string]Member, len(members))
	for _, m := range members {
		byAlias[NormalizeAlias(m.Alias)] = m
	}

	seenTarget := make(map[string]bool)
	seenFile := make(map[string]bool)
	seenUnknown := make(map[string]bool)
	addTarget := func(m Member) {
		key := NormalizeAlias(m.Alias)
		if key == "" || key == normSender || seenTarget[key] {
			return
		}
		seenTarget[key] = true
		res.Targets = append(res.Targets, m)
		res.MentionAliases = append(res.MentionAliases, m.Alias)
	}

	runes := []rune(body)
	n := len(runes)
	inFence := false
	inInline := false
	fenceTicks := 0

	countRun := func(pos int, ch rune) int {
		c := 0
		for pos+c < n && runes[pos+c] == ch {
			c++
		}
		return c
	}

	for i := 0; i < n; i++ {
		r := runes[i]
		if r == '`' {
			ticks := countRun(i, '`')
			if !inInline && ticks >= 3 {
				if !inFence {
					inFence = true
					fenceTicks = ticks
				} else if ticks >= fenceTicks {
					inFence = false
					fenceTicks = 0
				}
				i += ticks - 1
				continue
			}
			if !inFence {
				inInline = !inInline
				i += ticks - 1
				continue
			}
			i += ticks - 1
			continue
		}
		if inFence || inInline || r != '@' {
			continue
		}
		if i > 0 && !isMentionBoundary(runes[i-1]) {
			continue
		}
		if i+1 >= n {
			continue
		}

		// Handle quoted file mention: @"my file.go":L1-L2
		if runes[i+1] == '"' {
			endQ := -1
			for j := i + 2; j < n; j++ {
				if runes[j] == '\n' {
					break
				}
				if runes[j] == '"' {
					endQ = j
					break
				}
			}
			if endQ > i+2 {
				tok := string(runes[i+2 : endQ])
				j := endQ + 1
				suffixStart := j
				for j < n && !isTokenTerminator(runes[j]) {
					j++
				}
				rawFull := tok + string(runes[suffixStart:j])
				path, sl, el, hasLines := parseLineRangeSuffix(rawFull)
				if !hasLines {
					path = tok
				}
				if path != "" && !seenFile[rawFull] {
					seenFile[rawFull] = true
					res.FileRefs = append(res.FileRefs, FileRef{Path: path, StartLine: sl, EndLine: el})
				}
				i = j - 1
				continue
			}
		}

		tokStart := i + 1
		j := tokStart
		for j < n && !isTokenTerminator(runes[j]) {
			j++
		}
		rawTok := string(runes[tokStart:j])
		// Trim trailing ASCII colon/period unless part of a path or line range.
		tok := strings.TrimRight(rawTok, ":.")
		if tok == "" {
			i = j - 1
			continue
		}
		i = j - 1

		low := strings.ToLower(tok)
		if low == "all" || low == "everyone" {
			res.Broadcast = true
			for _, m := range members {
				addTarget(m)
			}
			continue
		}

		if m, ok := byAlias[low]; ok {
			addTarget(m)
			continue
		}

		// Handle ASCII @alias immediately followed by CJK/non-ASCII text (e.g. "@claude看一下").
		prefixEnd := tokStart
		for prefixEnd < j && isASCIIAliasChar(runes[prefixEnd]) {
			prefixEnd++
		}
		if prefixEnd > tokStart && prefixEnd < j && runes[prefixEnd] > 0x7F {
			prefix := strings.ToLower(string(runes[tokStart:prefixEnd]))
			if prefix == "all" || prefix == "everyone" {
				res.Broadcast = true
				for _, m := range members {
					addTarget(m)
				}
				continue
			}
			if m, ok := byAlias[prefix]; ok {
				addTarget(m)
				continue
			}
		}

		// Handle trailing punctuation attached to alias, e.g. "@claude-2" vs "@claude."
		trimmedForFile := strings.TrimRight(rawTok, ".,:;")
		if looksLikeFileRef(trimmedForFile) {
			path, sl, el, _ := parseLineRangeSuffix(trimmedForFile)
			if path != "" && !seenFile[trimmedForFile] {
				seenFile[trimmedForFile] = true
				res.FileRefs = append(res.FileRefs, FileRef{Path: path, StartLine: sl, EndLine: el})
			}
			continue
		}

		// Ignore bare single-punctuation or non-ASCII non-alias tokens cleanly.
		first, _ := utf8.DecodeRuneInString(tok)
		if !((first >= 'a' && first <= 'z') || (first >= 'A' && first <= 'Z') || (first >= '0' && first <= '9')) {
			continue
		}
		if aliasRe.MatchString(low) && !reservedAliases[low] && !seenUnknown[low] {
			seenUnknown[low] = true
			res.UnknownMentions = append(res.UnknownMentions, tok)
		}
	}

	return res
}
