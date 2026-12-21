package harness

import (
	"context"
	"fmt"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"dodo/internal/acp"
	"dodo/internal/agent"
	"dodo/internal/agent/llm"
	"dodo/internal/syntax"
)

var repoMapEntrypointNames = map[string]bool{
	"main.go":     true,
	"app.go":      true,
	"engine.go":   true,
	"server.go":   true,
	"cli.go":      true,
	"index.ts":    true,
	"index.tsx":   true,
	"index.js":    true,
	"app.ts":      true,
	"app.tsx":     true,
	"lib.rs":      true,
	"main.rs":     true,
	"mod.rs":      true,
	"__init__.py": true,
	"app.py":      true,
	"main.py":     true,
}

// BuildRepoMap generates a token-budgeted declaration skeleton of the workspace
// (inspired by Aider's RepoMap), ranking focus files, git-active files, and
// balanced directory entrypoints highest while keeping output deterministic for
// session-pinned prompt caching.
func BuildRepoMap(ctx context.Context, host agent.HostEnv, focusPaths []string, maxTokens int) (string, error) {
	return BuildRepoMapWithFiles(ctx, host, focusPaths, nil, maxTokens)
}

// BuildRepoMapWithFiles builds a RepoMap reusing a caller-supplied file list
// when non-nil to avoid redundant workspace directory walks.
func BuildRepoMapWithFiles(ctx context.Context, host agent.HostEnv, focusPaths []string, files []string, maxTokens int) (string, error) {
	if maxTokens <= 0 {
		maxTokens = 2400
	}
	ws := host.Backend()
	root := host.WorkspaceRoot()
	var err error
	if files == nil {
		files, err = ws.ListFiles(ctx, root)
		if err != nil {
			return "", err
		}
	}
	focusSet := make(map[string]bool, len(focusPaths))
	focusDirs := make(map[string]bool, len(focusPaths))
	for _, fp := range focusPaths {
		norm := normalizeRelPath(root, fp, host.IsRemote())
		if norm != "" {
			focusSet[norm] = true
			focusDirs[filepath.ToSlash(filepath.Dir(norm))] = true
		}
	}

	// Best-effort git recency boost with a tight timeout so non-git or slow
	// repos never delay turn startup.
	dirtyFiles, dirtyDirs, recentFiles := collectRepoMapGitSignals(ctx, host)

	type candidate struct {
		abs   string
		rel   string
		dir   string
		score int
	}
	var cands []candidate
	for _, abs := range files {
		rel := normalizeRelPath(root, abs, host.IsRemote())
		if !isCodeFileForRepoMap(rel) || acp.IsSensitiveReadPath(rel) {
			continue
		}
		dir := filepath.ToSlash(filepath.Dir(rel))
		score := 10
		if focusSet[rel] {
			score += 100
		}
		if focusDirs[dir] {
			score += 35
		}
		if dirtyFiles[rel] {
			score += 50
		} else if dirtyDirs[dir] {
			score += 15
		}
		if boost := recentFiles[rel]; boost > 0 {
			score += boost
		}
		if repoMapEntrypointNames[strings.ToLower(filepath.Base(rel))] {
			score += 12
		}
		if strings.HasSuffix(rel, "_test.go") || strings.Contains(rel, "/testdata/") {
			score -= 6
		}
		depth := strings.Count(rel, "/")
		if depth <= 2 {
			score += 12 - depth*3
		}
		cands = append(cands, candidate{abs: abs, rel: rel, dir: dir, score: score})
	}
	sortCands := func() {
		sort.Slice(cands, func(i, j int) bool {
			if cands[i].score != cands[j].score {
				return cands[i].score > cands[j].score
			}
			return cands[i].rel < cands[j].rel
		})
	}
	sortCands()

	// Directory diversity pass: apply diminishing returns after 3 files in the
	// same directory so an alphabetically early package cannot monopolize the
	// entire token budget on large repositories.
	dirCounts := make(map[string]int, 32)
	for i := range cands {
		dirCounts[cands[i].dir]++
		if n := dirCounts[cands[i].dir]; n > 3 && !focusSet[cands[i].rel] && !dirtyFiles[cands[i].rel] {
			cands[i].score -= min(24, (n-3)*6)
		}
	}
	sortCands()

	maxFiles := min(len(cands), 80)
	rendered := make([]string, maxFiles)
	if maxFiles > 0 {
		guard := host.PathGuard()
		maxWorkers := 8
		if host.IsRemote() {
			maxWorkers = 6
		}
		workers := min(max(1, runtime.GOMAXPROCS(0)), maxWorkers)
		if maxFiles < workers {
			workers = maxFiles
		}
		jobs := make(chan int, maxFiles)
		for i := 0; i < maxFiles; i++ {
			jobs <- i
		}
		close(jobs)

		var wg sync.WaitGroup
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := range jobs {
					if ctx.Err() != nil {
						return
					}
					c := cands[i]
					resolved, rerr := guard.ResolveRead(ctx, root, c.abs)
					if rerr != nil || acp.IsSensitiveReadPath(normalizeRelPath(root, resolved, host.IsRemote())) {
						continue
					}
					prev, perr := ws.ReadPreview(ctx, resolved, 48*1024)
					if perr != nil || len(prev.Data) == 0 {
						continue
					}
					syms := syntax.ScanCodeDeclarations(c.abs, prev.Data)
					var entry strings.Builder
					entry.WriteString(c.rel)
					entry.WriteString(":\n")
					written := 0
					seen := map[string]bool{}
					for _, s := range syms {
						if s.IsLocal || s.Name == "" {
							continue
						}
						label := s.Name
						if s.Owner != "" {
							label = s.Owner + "." + s.Name
						}
						if seen[label] {
							continue
						}
						seen[label] = true
						if s.Detail != "" && len(s.Detail) <= 72 {
							fmt.Fprintf(&entry, "  - %s %s\n", label, s.Detail)
						} else {
							fmt.Fprintf(&entry, "  - %s\n", label)
						}
						written++
						if written >= 18 {
							break
						}
					}
					if written > 0 {
						rendered[i] = entry.String()
					}
				}
			}()
		}
		wg.Wait()
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}

	var sb strings.Builder
	sb.WriteString("Repository Symbol Map (top files & declarations):\n")
	usedTokens := llm.EstimateTokens(sb.String())
	for _, entry := range rendered {
		if entry == "" {
			continue
		}
		tok := llm.EstimateTokens(entry)
		if usedTokens+tok > maxTokens {
			break
		}
		sb.WriteString(entry)
		usedTokens += tok
	}
	if usedTokens <= 20 {
		return "Repository Symbol Map: (no source declarations indexed)", nil
	}
	return sb.String(), nil
}

func collectRepoMapGitSignals(ctx context.Context, host agent.HostEnv) (dirtyFiles map[string]bool, dirtyDirs map[string]bool, recentFiles map[string]int) {
	dirtyFiles = map[string]bool{}
	dirtyDirs = map[string]bool{}
	recentFiles = map[string]int{}
	ws := host.Backend()
	if ws == nil || ctx.Err() != nil {
		return
	}
	root := host.WorkspaceRoot()
	gitCtx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
	defer cancel()

	if st, err := ws.GitReadStatus(gitCtx, root); err == nil {
		for _, f := range st.Files {
			rel := normalizeRelPath(root, f.Path, host.IsRemote())
			if rel == "" {
				continue
			}
			dirtyFiles[rel] = true
			dirtyDirs[filepath.ToSlash(filepath.Dir(rel))] = true
		}
	}
	if host.IsRemote() || gitCtx.Err() != nil {
		return
	}
	if revs, err := ws.GitLog(gitCtx, root, "", 4); err == nil {
		for idx, rev := range revs {
			if gitCtx.Err() != nil || rev.Hash == "" {
				break
			}
			boost := 24 - idx*4
			if boost <= 0 {
				break
			}
			if cfiles, err := ws.GitCommitFiles(gitCtx, root, rev.Hash); err == nil {
				for _, cf := range cfiles {
					rel := normalizeRelPath(root, cf.Path, false)
					if rel != "" && boost > recentFiles[rel] {
						recentFiles[rel] = boost
					}
				}
			}
		}
	}
	return
}

func isCodeFileForRepoMap(rel string) bool {
	ext := strings.ToLower(filepath.Ext(rel))
	switch ext {
	case ".go", ".py", ".pyi", ".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs", ".rs", ".c", ".cc", ".cpp", ".h", ".hpp", ".java", ".kt", ".rb", ".swift", ".cs", ".php", ".sh", ".bash", ".zsh":
		return true
	}
	return false
}

func normalizeRelPath(root, p string, isRemote bool) string {
	if isRemote {
		trimmed := strings.TrimPrefix(p, strings.TrimSuffix(root, "/")+"/")
		return strings.TrimPrefix(trimmed, "/")
	}
	if rel, err := filepath.Rel(root, p); err == nil && rel != "" && !strings.HasPrefix(rel, "..") {
		return filepath.ToSlash(rel)
	}
	return filepath.ToSlash(p)
}
