package tui

import (
	"sort"
	"strings"
	"unicode"

	"github.com/gdamore/tcell/v3"
	"github.com/rivo/uniseg"
)

type fuzzyResult struct {
	matched bool
	score   int
	indices []int // sorted unique matched rune indices within target
}

// fuzzyScore performs Helix/fzf-style multi-token subsequence matching on target.
// Tokens separated by whitespace must each match as a subsequence; scores reward
// consecutive runs, word/path/CamelCase boundaries, and basename hits when isPath.
func fuzzyScore(query, target string, isPath bool) fuzzyResult {
	return prepareFuzzyQuery(query).score(target, isPath)
}

type fuzzyToken struct{ raw, lower []rune }

// A query is local to a single filtering pass. Reuse DP workspace across
// candidates, keeping the returned highlight indices independent.
type fuzzyQuery struct {
	tokens  []fuzzyToken
	storage []int
	rows    [][]int
}

func prepareFuzzyQuery(query string) *fuzzyQuery {
	fields := strings.Fields(query)
	tokens := make([]fuzzyToken, len(fields))
	for i, field := range fields {
		tokens[i] = fuzzyToken{[]rune(field), []rune(strings.ToLower(field))}
	}
	return &fuzzyQuery{tokens: tokens}
}

// Reject a missing subsequence before allocating rune buffers or computing
// scores for earlier tokens. Query tokens never contain whitespace.
func (q *fuzzyQuery) possible(fields ...string) bool {
	for _, tok := range q.tokens {
		pos := 0
		for _, field := range fields {
			for _, r := range field {
				if unicode.ToLower(r) == tok.lower[pos] {
					pos++
					if pos == len(tok.lower) {
						break
					}
				}
			}
			if pos == len(tok.lower) {
				break
			}
		}
		if pos < len(tok.lower) {
			return false
		}
	}
	return true
}

func (q *fuzzyQuery) score(target string, isPath bool) fuzzyResult {
	tokens := q.tokens
	if len(tokens) == 0 {
		return fuzzyResult{matched: true}
	}
	tRunes := []rune(target)
	if len(tRunes) == 0 {
		return fuzzyResult{}
	}
	tLower := make([]rune, len(tRunes))
	for i, r := range tRunes {
		tLower[i] = unicode.ToLower(r)
	}

	baseStart := 0
	if isPath {
		for i := len(tRunes) - 1; i >= 0; i-- {
			if tRunes[i] == '/' || tRunes[i] == '\\' {
				baseStart = i + 1
				break
			}
		}
	}

	totalScore := 0
	var allIdx []int
	seenIdx := map[int]bool{}

	for _, tok := range tokens {
		res := q.fuzzyMatchToken(tok.raw, tok.lower, tRunes, tLower, baseStart, isPath)
		if !res.matched {
			return fuzzyResult{}
		}
		if len(tokens) == 1 {
			res.score -= min(40, len(tRunes)/3)
			return res
		}
		totalScore += res.score
		for _, idx := range res.indices {
			if !seenIdx[idx] {
				seenIdx[idx] = true
				allIdx = append(allIdx, idx)
			}
		}
	}
	sort.Ints(allIdx)

	// Mild length preference so shorter targets outrank noisy long paths on ties.
	totalScore -= min(40, len(tRunes)/3)
	return fuzzyResult{
		matched: true,
		score:   totalScore,
		indices: allIdx,
	}
}

func isFuzzyBoundary(tRunes []rune, i int) bool {
	if i <= 0 {
		return true
	}
	prev := tRunes[i-1]
	switch prev {
	case '/', '\\', '_', '-', '.', ' ', ':':
		return true
	}
	if unicode.IsLower(prev) && unicode.IsUpper(tRunes[i]) {
		return true
	}
	return false
}

func (q *fuzzyQuery) fuzzyMatchToken(qRunes, qLower, tRunes, tLower []rune, baseStart int, isPath bool) fuzzyResult {
	qn, tn := len(qLower), len(tLower)
	if qn == 0 {
		return fuzzyResult{matched: true}
	}
	if qn > tn {
		return fuzzyResult{}
	}

	// Fast O(tn) subsequence existence check.
	qi := 0
	for ti := 0; ti < tn && qi < qn; ti++ {
		if tLower[ti] == qLower[qi] {
			qi++
		}
	}
	if qi < qn {
		return fuzzyResult{}
	}

	// For reasonable string lengths, use exact subsequence DP so boundary & consecutive
	// hits (e.g. matching "tui" in "internal/tui/input.go" at the basename/segment) win.
	const maxDP = 256
	if qn*tn <= maxDP*32 && tn <= maxDP {
		return q.fuzzyMatchTokenDP(qRunes, qLower, tRunes, tLower, baseStart, isPath)
	}

	// Greedy fallback for unusually long strings.
	indices := make([]int, 0, qn)
	score := 0
	prev := -2
	streak := 0
	qi = 0
	for ti := 0; ti < tn && qi < qn; ti++ {
		if tLower[ti] == qLower[qi] {
			indices = append(indices, ti)
			score += 10
			if tRunes[ti] == qRunes[qi] {
				score += 2
			}
			if isFuzzyBoundary(tRunes, ti) {
				score += 16
			}
			if isPath && ti >= baseStart {
				score += 10
			}
			if ti == prev+1 {
				streak++
				score += 12 + 4*min(streak, 4)
			} else {
				streak = 0
			}
			prev = ti
			qi++
		}
	}
	return fuzzyResult{matched: true, score: score, indices: indices}
}

func (q *fuzzyQuery) fuzzyMatchTokenDP(qRunes, qLower, tRunes, tLower []rune, baseStart int, isPath bool) fuzzyResult {
	qn, tn := len(qLower), len(tLower)
	const negInf = -1 << 28

	// matchScore[i][j]: best score matching q[0..i] ending at t[j].
	// bestUpTo[i][j]: best score matching q[0..i] ending at some k <= j.
	if cap(q.rows) < 4*qn {
		q.rows = make([][]int, 4*qn)
	}
	matchScore, bestUpTo := q.rows[:qn], q.rows[qn:2*qn]
	bestPos, prevIdx := q.rows[2*qn:3*qn], q.rows[3*qn:4*qn]
	if len(q.storage) < 4*qn*tn {
		q.storage = make([]int, 4*qn*tn)
	}
	for i := 0; i < qn; i++ {
		row := q.storage[i*4*tn:]
		matchScore[i], bestUpTo[i] = row[:tn], row[tn:2*tn]
		bestPos[i], prevIdx[i] = row[2*tn:3*tn], row[3*tn:4*tn]
		for j := 0; j < tn; j++ {
			matchScore[i][j] = negInf
			bestUpTo[i][j] = negInf
			bestPos[i][j] = -1
			prevIdx[i][j] = -1
		}
	}

	charBonus := func(i, j int) int {
		b := 10
		if tRunes[j] == qRunes[i] {
			b += 2
		}
		if isFuzzyBoundary(tRunes, j) {
			b += 16
		}
		if isPath && j >= baseStart {
			b += 10
		}
		return b
	}

	for j := 0; j < tn; j++ {
		if tLower[j] == qLower[0] {
			s := charBonus(0, j)
			if j == 0 {
				s += 20
			} else if isPath && j == baseStart {
				s += 24
			} else {
				s -= min(12, j)
			}
			matchScore[0][j] = s
		}
		if j == 0 || matchScore[0][j] >= bestUpTo[0][j-1] {
			if matchScore[0][j] > negInf {
				bestUpTo[0][j] = matchScore[0][j]
				bestPos[0][j] = j
			} else if j > 0 {
				bestUpTo[0][j] = bestUpTo[0][j-1]
				bestPos[0][j] = bestPos[0][j-1]
			}
		} else {
			bestUpTo[0][j] = bestUpTo[0][j-1]
			bestPos[0][j] = bestPos[0][j-1]
		}
	}

	for i := 1; i < qn; i++ {
		for j := i; j < tn; j++ {
			if tLower[j] == qLower[i] {
				cb := charBonus(i, j)
				best := negInf
				from := -1
				// Option 1: consecutive match from j-1.
				if matchScore[i-1][j-1] > negInf {
					cand := matchScore[i-1][j-1] + cb + 28
					if cand > best {
						best = cand
						from = j - 1
					}
				}
				// Option 2: best earlier match up to j-1 with gap penalty.
				if bestUpTo[i-1][j-1] > negInf {
					prev := bestPos[i-1][j-1]
					gap := j - prev - 1
					cand := bestUpTo[i-1][j-1] + cb - min(12, gap)
					if cand > best {
						best = cand
						from = prev
					}
				}
				matchScore[i][j] = best
				prevIdx[i][j] = from
			}
			if matchScore[i][j] > bestUpTo[i][j-1] {
				bestUpTo[i][j] = matchScore[i][j]
				bestPos[i][j] = j
			} else {
				bestUpTo[i][j] = bestUpTo[i][j-1]
				bestPos[i][j] = bestPos[i][j-1]
			}
		}
	}

	endPos := bestPos[qn-1][tn-1]
	if endPos < 0 || bestUpTo[qn-1][tn-1] <= negInf {
		return fuzzyResult{}
	}
	indices := make([]int, qn)
	cur := endPos
	for i := qn - 1; i >= 0; i-- {
		indices[i] = cur
		cur = prevIdx[i][cur]
	}

	score := bestUpTo[qn-1][tn-1]
	// Exact / prefix / basename-prefix bonuses.
	if qn == tn && indices[0] == 0 && indices[qn-1] == tn-1 {
		score += 80
	} else if indices[0] == 0 && indices[qn-1] == qn-1 {
		score += 35
	} else if isPath && indices[0] == baseStart && indices[qn-1] == baseStart+qn-1 {
		score += 45
	}
	return fuzzyResult{
		matched: true,
		score:   score,
		indices: indices,
	}
}

// putHighlighted renders text at (x, y) within maxW columns, highlighting rune
// positions listed in matchIndices (sorted ascending) with hiSt while truncating
// overflow cleanly with an ellipsis.
func (a *App) putHighlighted(x, y, maxW int, text string, matchIndices []int, baseSt, hiSt tcell.Style) int {
	if a.screen == nil || maxW <= 0 || text == "" {
		return 0
	}
	if len(matchIndices) == 0 {
		return a.put(x, y, maxW, fitLabel(text, maxW), baseSt)
	}
	ell := "…"
	if a.ascii {
		ell = "."
	}
	needTrunc := displayWidth(text) > maxW
	limitW := maxW
	if needTrunc {
		limitW = max(0, maxW-displayWidth(ell))
	}

	pos := 0
	runePos := 0
	mi := 0
	g := uniseg.NewGraphemes(text)
	for g.Next() {
		gr := g.Str()
		gw := max(1, g.Width())
		if pos+gw > limitW {
			break
		}
		grRunes := len([]rune(gr))
		hit := false
		for mi < len(matchIndices) && matchIndices[mi] < runePos {
			mi++
		}
		if mi < len(matchIndices) && matchIndices[mi] >= runePos && matchIndices[mi] < runePos+grRunes {
			hit = true
		}
		st := baseSt
		if hit {
			st = hiSt
		}
		a.screen.Put(x+pos, y, gr, st)
		pos += gw
		runePos += grRunes
	}
	if needTrunc && pos < maxW {
		a.screen.Put(x+pos, y, ell, baseSt)
		pos += displayWidth(ell)
	}
	return pos
}
