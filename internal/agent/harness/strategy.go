package harness

import (
	"context"
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"

	"dodo/internal/acp"
	"dodo/internal/agent/llm"
	"dodo/internal/syntax"
)

const PromptVersion = "v2"

var taskWords = regexp.MustCompile(`[a-z0-9_]+`)

func taskGuide(mode, prompt string) string {
	lower := strings.ToLower(prompt)
	words := map[string]bool{}
	for _, word := range taskWords.FindAllString(lower, -1) {
		words[word] = true
	}
	for _, rule := range []struct{ terms, guide string }{
		{"review|审查|评审", "Review changed behavior and cite concrete findings with file and line evidence."},
		{"debug|diagnose|排查|调试", "State a falsifiable hypothesis, inspect diagnostics and test it."},
		{"refactor|重构", "Establish a behavior baseline and compare it after the refactor."},
		{"fix|bug|修复", "Reproduce the issue, isolate its cause and verify a minimal fix with a regression check."},
		{"implement|feature|实现|新增", "Check acceptance criteria, reuse existing interfaces and verify the user-facing path."},
		{"explore|explain|探索|解释", "Batch independent reads and cite the implementation behind each conclusion."},
	} {
		for _, term := range strings.Split(rule.terms, "|") {
			if words[term] || (term[0] >= utf8.RuneSelf && strings.Contains(lower, term)) {
				return "[Dodo " + PromptVersion + " guidance within the current mode] " + rule.guide
			}
		}
	}
	return ""
}

type symbolFile struct {
	hash        [32]byte
	size, mtime int64
	path        string
	names       []string
	refs        map[string]bool
	lastUsed    uint64
}

const maxCachedSymbolFiles = 2048

// symbolLRUCache retains parsed file declarations/identifiers across turns
// without wiping entries that fell outside a single turn's candidate window.
// scanCursor rotates through uncached files across turns so repositories with
// >256 files are progressively indexed instead of permanently missing files
// past alphabetical index 256.
type symbolLRUCache struct {
	mu         sync.Mutex
	clock      uint64
	scanCursor int
	entries    map[string]symbolFile
}

func (c *symbolLRUCache) has(rel string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		return false
	}
	_, ok := c.entries[rel]
	return ok
}

func (c *symbolLRUCache) takeScanCursor(total, advance int) int {
	if total <= 0 {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	start := c.scanCursor % total
	if advance > 0 {
		c.scanCursor = (start + advance) % total
	}
	return start
}

func (c *symbolLRUCache) get(rel string) (symbolFile, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		return symbolFile{}, false
	}
	e, ok := c.entries[rel]
	if ok {
		c.clock++
		e.lastUsed = c.clock
		c.entries[rel] = e
	}
	return e, ok
}

func (c *symbolLRUCache) namesFor(rel string) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		return nil
	}
	return c.entries[rel].names
}

func (c *symbolLRUCache) putBatch(updates map[string]symbolFile, liveFiles map[string]struct{}) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[string]symbolFile, len(updates))
	}
	if len(liveFiles) > 0 {
		for k := range c.entries {
			if _, alive := liveFiles[k]; !alive {
				delete(c.entries, k)
			}
		}
	}
	for rel, e := range updates {
		c.clock++
		e.lastUsed = c.clock
		c.entries[rel] = e
	}
	if len(c.entries) <= maxCachedSymbolFiles {
		return
	}
	type aged struct {
		key      string
		lastUsed uint64
	}
	all := make([]aged, 0, len(c.entries))
	for k, v := range c.entries {
		all = append(all, aged{key: k, lastUsed: v.lastUsed})
	}
	sort.Slice(all, func(i, j int) bool { return all[i].lastUsed < all[j].lastUsed })
	toEvict := len(c.entries) - maxCachedSymbolFiles
	for i := 0; i < toEvict; i++ {
		delete(c.entries, all[i].key)
	}
}

var identifier = regexp.MustCompile(`[[:alpha:]_][[:alnum:]_]{2,}`)

// relatedStopWords filters high-frequency English prose words and generic
// programming keywords so relatedFiles does not award false-positive symbol
// matches or create noisy cross-file reference edges.
var relatedStopWords = map[string]bool{
	"the": true, "and": true, "for": true, "with": true, "this": true, "that": true,
	"from": true, "have": true, "been": true, "will": true, "into": true, "only": true,
	"just": true, "make": true, "more": true, "some": true, "what": true, "when": true,
	"where": true, "which": true, "there": true, "their": true, "about": true, "would": true,
	"could": true, "should": true, "please": true, "help": true, "check": true, "look": true,
	"show": true, "tell": true, "need": true, "want": true, "change": true, "update": true,
	"new": true, "get": true, "set": true, "err": true, "ctx": true, "len": true, "nil": true,
	"var": true, "func": true, "return": true, "string": true, "int": true, "bool": true,
	"error": true, "true": true, "false": true, "run": true, "add": true, "fix": true,
	"use": true, "all": true, "not": true, "can": true, "are": true, "was": true, "but": true,
	"you": true, "your": true, "code": true, "file": true, "files": true, "test": true,
	"tests": true, "type": true, "struct": true, "interface": true, "package": true,
	"import": true, "const": true, "case": true, "switch": true, "break": true,
	"continue": true, "defer": true, "range": true, "select": true, "chan": true,
	"map": true, "byte": true, "bytes": true, "any": true, "void": true, "null": true,
	"none": true, "self": true, "class": true, "def": true, "let": true, "export": true,
	"default": true, "async": true, "await": true, "try": true, "catch": true, "else": true,
	"then": true, "also": true, "explain": true, "review": true, "debug": true,
	"refactor": true, "implement": true, "explore": true, "bug": true, "issue": true,
	"commit": true, "push": true, "yes": true, "okay": true, "sure": true, "thanks": true,
	"dodo": true, "optimize": true,
}

func extractRelatedTerms(prompt string) map[string]int {
	terms := map[string]int{}
	for _, raw := range identifier.FindAllString(prompt, 120) {
		lower := strings.ToLower(raw)
		if relatedStopWords[lower] {
			continue
		}
		weight := 1
		// CamelCase, snake_case, or longer domain tokens are strong code locators.
		hasUpperAfterFirst := false
		for i := 1; i < len(raw); i++ {
			if raw[i] >= 'A' && raw[i] <= 'Z' {
				hasUpperAfterFirst = true
				break
			}
		}
		if hasUpperAfterFirst || strings.Contains(raw, "_") || len(raw) >= 7 {
			weight = 2
		}
		if weight > terms[lower] {
			terms[lower] = weight
		}
	}
	return terms
}

func shouldRunRelatedFiles(prompt string, focus []string) bool {
	return len(focus) > 0 || len(extractRelatedTerms(prompt)) > 0
}

// relatedFiles ranks a bounded local working set. The session's static
// repository map remains stable across turns for prefix caching.
func (s *Session) relatedFiles(ctx context.Context, prompt string, focus []string) string {
	return s.relatedFilesWithFiles(ctx, prompt, focus, nil)
}

func (s *Session) relatedFilesWithFiles(ctx context.Context, prompt string, focus []string, files []string) string {
	if s.host.IsRemote() {
		return ""
	}
	root := s.host.WorkspaceRoot()
	ws := s.host.Backend()
	terms := extractRelatedTerms(prompt)
	if len(terms) == 0 && len(focus) == 0 {
		return ""
	}
	paths := map[string]bool{}
	for _, f := range focus {
		if m := referenceRange.FindStringSubmatch(f); m != nil {
			f = m[1]
		}
		paths[normalizeRelPath(root, f, false)] = true
	}
	for i, cp := range s.Checkpoints() {
		if i >= 3 {
			break
		}
		for f := range cp.Files {
			paths[normalizeRelPath(root, f, false)] = true
		}
	}
	if len(terms) == 0 && len(paths) == 0 {
		return ""
	}
	var err error
	if files == nil {
		files, err = ws.ListFiles(ctx, root)
		if err != nil {
			return ""
		}
	}
	type candidate struct {
		rel, abs string
		score    int
	}
	liveFiles := make(map[string]struct{}, len(files))
	var candidates []candidate
	for _, f := range files {
		rel := normalizeRelPath(root, f, false)
		liveFiles[rel] = struct{}{}
		if !isCodeFileForRepoMap(rel) || acp.IsSensitiveReadPath(rel) {
			continue
		}
		score := 0
		if paths[rel] {
			score += 120
		}
		for path := range paths {
			if filepath.Dir(path) == filepath.Dir(rel) {
				score += 10
				break
			}
		}
		base := strings.TrimSuffix(filepath.Base(rel), filepath.Ext(rel))
		if w := terms[strings.ToLower(base)]; w > 0 {
			score += 35 * w
		}
		// Match path directory segments so files in subdirectories matching a
		// domain term are prioritized before scanning.
		if dir := filepath.ToSlash(filepath.Dir(rel)); dir != "." {
			for _, seg := range strings.Split(dir, "/") {
				if w := terms[strings.ToLower(seg)]; w > 0 {
					score += 18 * w
					break
				}
			}
		}
		for _, name := range s.symbols.namesFor(rel) {
			if w := terms[strings.ToLower(name)]; w > 0 {
				score += 20 * w
				break
			}
		}
		candidates = append(candidates, candidate{rel, f, score})
	}
	rank := func(i, j int) bool {
		if candidates[i].score != candidates[j].score {
			return candidates[i].score > candidates[j].score
		}
		return candidates[i].rel < candidates[j].rel
	}
	sort.Slice(candidates, rank)
	maxScanPerTurn := 256
	hasStrongLocator := len(focus) > 0
	if !hasStrongLocator {
		for _, w := range terms {
			if w >= 2 {
				hasStrongLocator = true
				break
			}
		}
	}
	if !hasStrongLocator {
		maxScanPerTurn = 48
	}
	if len(candidates) > maxScanPerTurn {
		// Keep all pre-scored hits first, then rotate through uncached zero-score
		// files using scanCursor so repos with >256 files get full symbol coverage
		// across turns rather than repeatedly scanning alphabetical [0..255].
		scoredEnd := 0
		for scoredEnd < len(candidates) && candidates[scoredEnd].score > 0 {
			scoredEnd++
		}
		if scoredEnd >= maxScanPerTurn {
			candidates = candidates[:maxScanPerTurn]
		} else {
			selected := make([]candidate, 0, maxScanPerTurn)
			selected = append(selected, candidates[:scoredEnd]...)
			zeros := candidates[scoredEnd:]
			rem := maxScanPerTurn - len(selected)
			start := s.symbols.takeScanCursor(len(zeros), rem)
			var uncached, cached []candidate
			for off := 0; off < len(zeros); off++ {
				c := zeros[(start+off)%len(zeros)]
				if !s.symbols.has(c.rel) {
					uncached = append(uncached, c)
					if len(uncached) >= rem {
						break
					}
				} else if len(cached) < rem {
					cached = append(cached, c)
				}
			}
			selected = append(selected, uncached...)
			if need := maxScanPerTurn - len(selected); need > 0 && len(cached) > 0 {
				selected = append(selected, cached[:min(need, len(cached))]...)
			}
			candidates = selected
		}
	}

	type scanResult struct {
		ok    bool
		entry symbolFile
	}
	scanned := make([]scanResult, len(candidates))
	guard := s.host.PathGuard()
	workers := min(max(1, runtime.GOMAXPROCS(0)), 8)
	if len(candidates) < workers {
		workers = max(1, len(candidates))
	}
	jobs := make(chan int, len(candidates))
	for i := range candidates {
		jobs <- i
	}
	close(jobs)

	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				if ctx.Err() != nil {
					return
				}
				c := candidates[idx]
				path, err := guard.ResolveRead(ctx, root, c.abs)
				if err != nil || acp.IsSensitiveReadPath(normalizeRelPath(root, path, false)) {
					continue
				}
				stat, err := ws.Stat(ctx, path)
				if err != nil || !stat.IsRegular {
					continue
				}
				entry, ok := s.symbols.get(c.rel)
				if !ok || entry.path != path || entry.size != stat.Size || entry.mtime != stat.ModTimeUnixNano || stat.ModTimeUnixNano == 0 {
					data, err := ws.ReadPreview(ctx, path, 48*1024)
					if err != nil {
						continue
					}
					sum := sha256.Sum256(data.Data)
					if !ok || entry.hash != sum {
						entry = parseSymbolFile(path, data.Data, sum)
					}
					entry.size, entry.mtime, entry.path = stat.Size, stat.ModTimeUnixNano, path
				}
				scanned[idx] = scanResult{ok: true, entry: entry}
			}
		}()
	}
	wg.Wait()
	if ctx.Err() != nil {
		return ""
	}

	updates := make(map[string]symbolFile, len(candidates))
	var seeds []symbolFile
	for i, c := range candidates {
		if !scanned[i].ok {
			continue
		}
		entry := scanned[i].entry
		updates[c.rel] = entry
		for _, name := range entry.names {
			if w := terms[strings.ToLower(name)]; w > 0 {
				candidates[i].score += 60 * w
				break
			}
		}
		if candidates[i].score >= 35 && len(seeds) < 12 {
			seeds = append(seeds, entry)
		}
	}
	s.symbols.putBatch(updates, liveFiles)

	for i, c := range candidates {
		entry, ok := updates[c.rel]
		if !ok {
			continue
		}
		for _, seed := range seeds {
			for _, name := range entry.names {
				if seed.refs[strings.ToLower(name)] {
					candidates[i].score += 15
					break
				}
			}
			for _, name := range seed.names {
				if entry.refs[strings.ToLower(name)] {
					candidates[i].score += 8
					break
				}
			}
		}
	}
	sort.Slice(candidates, rank)
	var lines []string
	budget := 480
	for _, c := range candidates {
		if c.score < 15 || len(lines) >= 8 {
			break
		}
		entry, ok := updates[c.rel]
		if !ok {
			continue
		}
		line := fmt.Sprintf("%s: %s", c.rel, strings.Join(entry.names[:min(6, len(entry.names))], ", "))
		if n := llm.EstimateTokens(line); n <= budget {
			lines = append(lines, line)
			budget -= n
		}
	}
	if len(lines) == 0 {
		return ""
	}
	return "[Potentially related files, verify with Read]\n" + strings.Join(lines, "\n")
}

func parseSymbolFile(path string, data []byte, sum [32]byte) symbolFile {
	entry := symbolFile{hash: sum, refs: map[string]bool{}}
	seenNames := map[string]bool{}
	addName := func(n string) {
		if len(n) <= 2 || seenNames[n] {
			return
		}
		seenNames[n] = true
		entry.names = append(entry.names, n)
	}
	for _, decl := range syntax.ScanCodeDeclarations(path, data) {
		if decl.IsLocal {
			continue
		}
		if decl.Owner != "" {
			addName(decl.Owner)
		}
		name, _, _ := strings.Cut(decl.Name, "(")
		addName(name)
	}
	for _, word := range identifier.FindAllString(string(data), 1500) {
		lower := strings.ToLower(word)
		if relatedStopWords[lower] {
			continue
		}
		entry.refs[lower] = true
	}
	for _, name := range entry.names {
		delete(entry.refs, strings.ToLower(name))
	}
	return entry
}
