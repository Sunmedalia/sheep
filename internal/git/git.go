// Package git wraps Git without passing paths or commit messages through a shell.
package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"dodo/internal/toolpath"
)

type File struct{ Path, OldPath, Index, Worktree string }

func (f File) Conflicted() bool {
	switch f.Index + f.Worktree {
	case "DD", "AU", "UD", "UA", "DU", "AA", "UU":
		return true
	}
	return false
}
func (f File) Staged() bool {
	return !f.Conflicted() && f.Index != "" && f.Index != " " && f.Index != "?"
}
func (f File) Untracked() bool { return f.Index == "?" }
func (f File) Changed() bool {
	return f.Conflicted() || f.Untracked() || f.Worktree != "" && f.Worktree != " "
}

type Status struct {
	Root, Branch         string
	Head                 string
	Upstream             string
	Ahead, Behind        int
	Detached, HasCommits bool
	Files                []File
}

type Revision struct {
	Hash, Author, Age, Date, Refs, Subject string
	Files                                  []CommitFile
}

// Equal matches reflect.DeepEqual, including nil versus empty file lists,
// without reflection on every periodic refresh. TestEqualCoversEveryField
// fails when a new field is not compared here.
func (s Status) Equal(o Status) bool {
	return s.Root == o.Root && s.Branch == o.Branch && s.Head == o.Head && s.Upstream == o.Upstream &&
		s.Ahead == o.Ahead && s.Behind == o.Behind && s.Detached == o.Detached && s.HasCommits == o.HasCommits &&
		sameSlice(s.Files, o.Files)
}

// Equal matches reflect.DeepEqual for revisions.
func (r Revision) Equal(o Revision) bool {
	return r.Hash == o.Hash && r.Author == o.Author && r.Age == o.Age && r.Date == o.Date && r.Refs == o.Refs && r.Subject == o.Subject && sameSlice(r.Files, o.Files)
}

func sameSlice[T comparable](a, b []T) bool {
	return (a == nil) == (b == nil) && slices.Equal(a, b)
}

func gitCommand(ctx context.Context, args ...string) *exec.Cmd {
	resolver := toolpath.FromContext(ctx)
	bin := "git"
	var envPATH string
	if res, err := resolver.Resolve(toolpath.ResolveRequest{
		ToolID:            "git",
		Primary:           toolpath.Candidate{Command: "git"},
		AllowProjectLocal: false,
		DisallowBatch:     true,
	}); err == nil {
		bin = res.Path
		envPATH = res.EnvPATH
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	if envPATH != "" || len(resolver.ClientEnv()) > 0 {
		cmd.Env = toolpath.ApplyEnv(os.Environ(), envPATH, resolver.ClientEnv(), nil)
	}
	return cmd
}

func Run(ctx context.Context, dir string, args ...string) (string, error) {
	prefix := []string{"--literal-pathspecs", "-c", "core.fsmonitor=false", "-c", "core.pager=cat", "-C", dir}
	cmd := gitCommand(ctx, append(prefix, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git: %s (%w)", strings.TrimSpace(string(out)), err)
	}
	return string(out), nil
}

// The repository containing a workspace rarely changes, so periodic status
// refreshes reuse it instead of starting rev-parse every time.
var toplevels struct {
	sync.Mutex
	byDir map[string]toplevelEntry
}

type toplevelEntry struct{ root, resolved string }

// toplevel returns the work tree root containing dir. A cached answer is
// reused only while root still has a .git entry and no directory between
// dir and root has gained one, which a nested repository would add.
func toplevel(ctx context.Context, dir string) (string, error) {
	toplevels.Lock()
	entry, ok := toplevels.byDir[dir]
	toplevels.Unlock()
	if ok && entry.stillValid() {
		return entry.root, nil
	}
	out, err := Run(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		forgetToplevel(dir)
		return "", err
	}
	root := strings.TrimSpace(out)
	if resolved, e := filepath.EvalSymlinks(dir); e == nil {
		toplevels.Lock()
		if toplevels.byDir == nil || len(toplevels.byDir) >= 64 {
			toplevels.byDir = map[string]toplevelEntry{}
		}
		toplevels.byDir[dir] = toplevelEntry{root, resolved}
		toplevels.Unlock()
	}
	return root, nil
}
func (e toplevelEntry) stillValid() bool {
	root := filepath.Clean(filepath.FromSlash(e.root))
	if _, err := os.Lstat(filepath.Join(root, ".git")); err != nil {
		return false
	}
	for d := e.resolved; d != root; {
		if _, err := os.Lstat(filepath.Join(d, ".git")); err == nil {
			return false
		}
		parent := filepath.Dir(d)
		if parent == d {
			return false // root is not an ancestor in this form; don't cache
		}
		d = parent
	}
	return true
}
func forgetToplevel(dir string) {
	toplevels.Lock()
	delete(toplevels.byDir, dir)
	toplevels.Unlock()
}

// slowRepos remembers repository roots where a full `--untracked-files=all`
// status crawl exceeded slowStatusThreshold so UI background polling/debouncing
// can back off without collapsing untracked directories in ReadStatus (which
// must keep file-level paths for open, Compare/Diff, and single-file Stage) or
// disabling the `core.fsmonitor=false` security guard.
const (
	slowStatusThreshold    = 600 * time.Millisecond
	slowStatusFastRecovery = 2
)

type slowRepoState struct {
	slow       bool
	fastStreak int
}

var slowRepos struct {
	sync.Mutex
	byRoot map[string]slowRepoState
}

// IsSlowRepo reports whether recent full status checks for root exceeded
// slowStatusThreshold.
func IsSlowRepo(root string) bool {
	slowRepos.Lock()
	defer slowRepos.Unlock()
	return slowRepos.byRoot[root].slow
}

func isSlowRepo(root string) bool { return IsSlowRepo(root) }

func markRepoSpeed(root string, elapsed time.Duration) {
	recordRepoSpeed(root, elapsed, true)
}

func recordRepoSpeed(root string, elapsed time.Duration, full bool) {
	slowRepos.Lock()
	defer slowRepos.Unlock()
	if slowRepos.byRoot == nil {
		slowRepos.byRoot = make(map[string]slowRepoState)
	}
	st := slowRepos.byRoot[root]
	if elapsed >= slowStatusThreshold {
		st.slow = true
		st.fastStreak = 0
		slowRepos.byRoot[root] = st
		return
	}
	// Only full (--untracked-files=all) runs may clear slow status, and only
	// after consecutive fast runs so borderline or non-full queries never flap.
	if !full || !st.slow {
		return
	}
	if elapsed < slowStatusThreshold/3 {
		st.fastStreak++
		if st.fastStreak >= slowStatusFastRecovery {
			delete(slowRepos.byRoot, root)
			return
		}
	} else {
		st.fastStreak = 0
	}
	slowRepos.byRoot[root] = st
}

// One porcelain v2 status reports the branch, upstream counts and files, so
// periodic refreshes start one Git process (two when the root is not cached).
func ReadStatus(ctx context.Context, dir string) (Status, error) {
	root, err := toplevel(ctx, dir)
	if err != nil {
		return Status{}, err
	}
	s := Status{Root: root}
	started := time.Now()
	raw, err := Run(ctx, s.Root, "--no-optional-locks", "status", "--porcelain=v2", "--branch", "--ahead-behind", "-z", "--untracked-files=all")
	if err != nil {
		forgetToplevel(dir)
		return s, err
	}
	markRepoSpeed(s.Root, time.Since(started))
	upstream := ""
	parts := strings.Split(raw, "\x00")
	for i := 0; i < len(parts); i++ {
		p := parts[i]
		if header, ok := strings.CutPrefix(p, "# "); ok {
			key, value, _ := strings.Cut(header, " ")
			switch key {
			case "branch.oid":
				if value != "(initial)" {
					s.Head, s.HasCommits = value, true
				}
			case "branch.head":
				s.Branch, s.Detached = value, value == "(detached)"
			case "branch.upstream":
				upstream = value
			case "branch.ab":
				// Git omits counts when the configured upstream ref is gone.
				s.Upstream = upstream
				if fields := strings.Fields(value); len(fields) == 2 {
					s.Ahead, _ = strconv.Atoi(strings.TrimPrefix(fields[0], "+"))
					s.Behind, _ = strconv.Atoi(strings.TrimPrefix(fields[1], "-"))
				}
			}
			continue
		}
		var f File
		switch {
		case strings.HasPrefix(p, "? "):
			f = File{Index: "?", Worktree: "?", Path: p[2:]}
		case strings.HasPrefix(p, "1 "):
			fields := strings.SplitN(p, " ", 9)
			if len(fields) != 9 {
				continue
			}
			f = statusFile(fields[1], fields[8])
		case strings.HasPrefix(p, "2 "):
			fields := strings.SplitN(p, " ", 10)
			if len(fields) != 10 {
				continue
			}
			f = statusFile(fields[1], fields[9])
			if i+1 < len(parts) {
				i++
				f.OldPath = parts[i]
			}
		case strings.HasPrefix(p, "u "):
			fields := strings.SplitN(p, " ", 11)
			if len(fields) != 11 {
				continue
			}
			f = statusFile(fields[1], fields[10])
		default:
			continue
		}
		s.Files = append(s.Files, f)
	}
	// v2 lists conflicts after ordinary changes; keep v1's single path order.
	sort.SliceStable(s.Files, func(i, j int) bool {
		a, b := s.Files[i], s.Files[j]
		if a.Untracked() != b.Untracked() {
			return b.Untracked()
		}
		return !a.Untracked() && a.Path < b.Path
	})
	if s.Detached {
		s.Branch = ""
		if short, e := Run(ctx, s.Root, "rev-parse", "--short", "HEAD"); e == nil {
			s.Branch = strings.TrimSpace(short)
		}
	}
	return s, nil
}

// Porcelain v2 marks an unchanged side with "." where v1 used a space.
func statusFile(xy, path string) File {
	if len(xy) != 2 {
		xy = "  "
	}
	side := func(c byte) string {
		if c == '.' {
			return " "
		}
		return string(c)
	}
	return File{Index: side(xy[0]), Worktree: side(xy[1]), Path: path}
}
func Stage(ctx context.Context, root, path string) error {
	_, e := Run(ctx, root, "add", "--", path)
	return e
}
func StageFile(ctx context.Context, root string, f File) error {
	return StageFiles(ctx, root, []File{f})
}
func StageFiles(ctx context.Context, root string, files []File) error {
	args := []string{"add", "-A", "--"}
	seen := map[string]bool{}
	for _, f := range files {
		paths := []string{f.Path}
		if f.OldPath != "" && f.Worktree == "R" {
			paths = append(paths, f.OldPath)
		}
		for _, path := range paths {
			if !seen[path] {
				args = append(args, path)
				seen[path] = true
			}
		}
	}
	if len(args) == 3 {
		return nil
	}
	_, e := Run(ctx, root, args...)
	return e
}
func StageAll(ctx context.Context, root string) error {
	_, e := Run(ctx, root, "add", "-A", "--", ".")
	return e
}
func UnstageAll(ctx context.Context, root string) error {
	if _, e := Run(ctx, root, "rev-parse", "--verify", "HEAD"); e != nil {
		_, e = Run(ctx, root, "rm", "-r", "--cached", "--", ".")
		return e
	}
	_, e := Run(ctx, root, "restore", "--staged", "--", ".")
	return e
}
func UnstageFile(ctx context.Context, root string, f File) error {
	if f.OldPath == "" {
		return Unstage(ctx, root, f.Path)
	}
	_, e := Run(ctx, root, "restore", "--staged", "--", f.Path, f.OldPath)
	return e
}
func Unstage(ctx context.Context, root, path string) error {
	if _, e := Run(ctx, root, "rev-parse", "--verify", "HEAD"); e != nil {
		_, e = Run(ctx, root, "rm", "--cached", "--", path)
		return e
	}
	_, e := Run(ctx, root, "restore", "--staged", "--", path)
	return e
}
func Diff(ctx context.Context, root string, f File, staged bool) (string, error) {
	if f.Index == "?" {
		out, err := gitCommand(ctx, "--literal-pathspecs", "-C", root, "diff", "--no-index", "--no-ext-diff", "--no-color", "--", "/dev/null", f.Path).CombinedOutput()
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 1 {
			return string(out), nil
		}
		return string(out), err
	}
	args := []string{"diff", "--no-ext-diff", "--no-color"}
	if staged {
		args = append(args, "--cached")
	}
	args = append(args, "--", f.Path)
	if f.OldPath != "" {
		args = append(args, f.OldPath)
	}
	return Run(ctx, root, args...)
}

// Read the history and every commit's changed files with one git log. File
// history first lists the followed commits, since --follow would otherwise
// limit each file list to the followed path.
func Log(ctx context.Context, root, path string) ([]Revision, error) {
	return LogLimit(ctx, root, path, 40)
}

// LogLimit returns up to limit commits (default 40) with refs, date, and changed files.
func LogLimit(ctx context.Context, root, path string, limit int) ([]Revision, error) {
	if limit <= 0 {
		limit = 40
	}
	limArg := "-" + strconv.Itoa(limit)
	args := []string{"log", "--format=%H%x00%an%x00%ar%x00%ci%x00%D%x00%s", "-z", "--name-status", "--root", "--find-renames", "--no-ext-diff", "--no-textconv", "--diff-merges=first-parent"}
	if path == "" {
		args = append(args, limArg, "--")
	} else {
		hashes, e := Run(ctx, root, "log", limArg, "--format=%H", "--follow", "--", path)
		if e != nil {
			return nil, e
		}
		if strings.TrimSpace(hashes) == "" {
			return nil, nil
		}
		args = append(append(args, "--no-walk=unsorted"), strings.Fields(hashes)...)
		args = append(args, "--")
	}
	out, e := Run(ctx, root, args...)
	if e != nil {
		return nil, e
	}
	parts := strings.Split(out, "\x00")
	var result []Revision
	for i := 0; i < len(parts); {
		if strings.TrimLeft(parts[i], "\n") == "" {
			i++
			continue
		}
		if i+6 > len(parts) {
			return nil, errors.New("invalid git log output")
		}
		revision := Revision{
			Hash:    strings.TrimLeft(parts[i], "\n"),
			Author:  parts[i+1],
			Age:     parts[i+2],
			Date:    parts[i+3],
			Refs:    parts[i+4],
			Subject: parts[i+5],
		}
		files, next, err := parseNameStatus(parts, i+6, revision.Hash)
		if err != nil {
			return nil, err
		}
		revision.Files, i = files, next
		result = append(result, revision)
	}
	return result, nil
}
func Show(ctx context.Context, root, hash, path string) (string, error) {
	args := []string{"show", "--format=medium", "--stat", "--patch", "--no-ext-diff", "--no-color", hash, "--"}
	if path != "" {
		args = append(args, path)
	}
	return Run(ctx, root, args...)
}
func Commit(ctx context.Context, root, message string) error {
	return CommitWithOptions(ctx, root, message, false)
}
func CommitWithOptions(ctx context.Context, root, message string, amend bool) error {
	if strings.TrimSpace(message) == "" {
		return errors.New("commit message is empty")
	}
	if !amend {
		out, e := Run(ctx, root, "diff", "--cached", "--name-only", "-z")
		if e != nil {
			return e
		}
		if out == "" {
			return errors.New("nothing staged to commit")
		}
		_, e = Run(ctx, root, "commit", "-m", message)
		return e
	}
	_, e := Run(ctx, root, "commit", "--amend", "-m", message)
	return e
}

// DiscardFile discards unstaged working-tree changes for f. For untracked files
// it removes the file after verifying both lexical and symlink-resolved parent
// paths stay strictly inside root.
func DiscardFile(ctx context.Context, root string, f File) error {
	if f.Path == "" {
		return errors.New("empty file path")
	}
	if f.Untracked() {
		cleanRoot, err := filepath.Abs(root)
		if err != nil {
			return err
		}
		realRoot, err := filepath.EvalSymlinks(cleanRoot)
		if err != nil {
			realRoot = cleanRoot
		}
		target := filepath.Join(cleanRoot, filepath.FromSlash(f.Path))
		rel, err := filepath.Rel(cleanRoot, target)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
			return errors.New("path escapes repository root")
		}
		// Resolve symlinks on the parent directory (not target itself, so a
		// symlink leaf inside the repo removes the symlink without following it).
		parentDir := filepath.Dir(target)
		realParent, err := filepath.EvalSymlinks(parentDir)
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		parentRel, err := filepath.Rel(realRoot, realParent)
		if err != nil || parentRel == ".." || strings.HasPrefix(parentRel, ".."+string(os.PathSeparator)) {
			return errors.New("path escapes repository root via symlink")
		}
		safeTarget := filepath.Join(realParent, filepath.Base(target))
		if err := os.Remove(safeTarget); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	_, err := Run(ctx, root, "restore", "--worktree", "--", f.Path)
	return err
}

func runNonInteractive(ctx context.Context, dir string, args ...string) (string, error) {
	prefix := []string{"--literal-pathspecs", "-c", "core.fsmonitor=false", "-c", "core.pager=cat", "-C", dir}
	cmd := gitCommand(ctx, append(prefix, args...)...)
	if cmd.Env == nil {
		cmd.Env = os.Environ()
	}
	cmd.Env = append(cmd.Env, "GIT_TERMINAL_PROMPT=0", "GCM_INTERACTIVE=never")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git: %s (%w)", strings.TrimSpace(string(out)), err)
	}
	return string(out), nil
}

func defaultPushRemote(ctx context.Context, root string) (string, error) {
	out, err := Run(ctx, root, "remote")
	if err != nil {
		return "", err
	}
	var first string
	for _, line := range strings.Split(out, "\n") {
		r := strings.TrimSpace(line)
		if r == "" {
			continue
		}
		if r == "origin" {
			return "origin", nil
		}
		if first == "" {
			first = r
		}
	}
	if first == "" {
		return "", errors.New("no git remote configured")
	}
	return first, nil
}

// ReadHeadBranch reads the current branch name (or 7-char detached HEAD SHA)
// directly from .git/HEAD without spawning a git subprocess. It supports normal
// repositories, subdirectories, and linked worktrees (where .git is a file
// pointing to `gitdir: ...`). Returns ("", false) when dir is not inside a git
// checkout or HEAD cannot be parsed.
func ReadHeadBranch(dir string) (string, bool) {
	branch, _, ok := ReadHeadRef(dir)
	return branch, ok
}

// ReadHeadRef reads .git/HEAD directly without spawning git. When HEAD is
// detached at a commit OID, branch is the 7-char short SHA and detachedOID is
// the full hex OID so callers can compare against longer abbreviated SHAs
// produced by `git rev-parse --short` without oscillating.
func ReadHeadRef(dir string) (branch string, detachedOID string, ok bool) {
	if strings.TrimSpace(dir) == "" {
		return "", "", false
	}
	cur, err := filepath.Abs(dir)
	if err != nil {
		return "", "", false
	}
	var gitDir string
	for {
		dotGit := filepath.Join(cur, ".git")
		info, statErr := os.Stat(dotGit)
		if statErr == nil {
			if info.IsDir() {
				gitDir = dotGit
				break
			}
			// Linked worktree / submodule: .git is a text file `gitdir: <path>`.
			raw, readErr := os.ReadFile(dotGit)
			if readErr != nil {
				return "", "", false
			}
			firstLine, _, _ := strings.Cut(string(raw), "\n")
			firstLine = strings.TrimSpace(firstLine)
			gd, ok := strings.CutPrefix(firstLine, "gitdir:")
			if !ok {
				return "", "", false
			}
			gd = strings.TrimSpace(gd)
			if gd == "" {
				return "", "", false
			}
			if !filepath.IsAbs(gd) {
				gd = filepath.Join(cur, gd)
			}
			gitDir = filepath.Clean(gd)
			break
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", "", false
		}
		cur = parent
	}
	rawHead, err := os.ReadFile(filepath.Join(gitDir, "HEAD"))
	if err != nil {
		return "", "", false
	}
	line, _, _ := strings.Cut(string(rawHead), "\n")
	line = strings.TrimSpace(line)
	if line == "" {
		return "", "", false
	}
	if ref, ok := strings.CutPrefix(line, "ref:"); ok {
		ref = strings.TrimSpace(ref)
		if branch, ok := strings.CutPrefix(ref, "refs/heads/"); ok && branch != "" {
			return branch, "", true
		}
		if ref != "" {
			return ref, "", true
		}
		return "", "", false
	}
	// Detached HEAD commit hash (SHA-1 40 hex or SHA-256 64 hex).
	if len(line) >= 7 && isHexString(line) {
		return line[:7], strings.ToLower(line), true
	}
	return "", "", false
}

func isHexString(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return len(s) > 0
}

// Fetch runs `git fetch --prune` non-interactively.
func Fetch(ctx context.Context, root string) (string, error) {
	return runNonInteractive(ctx, root, "fetch", "--prune")
}

// Pull runs `git pull --ff-only` non-interactively so unexpected merge conflicts
// do not silently dirty the worktree or hang on credential prompts.
func Pull(ctx context.Context, root string) (string, error) {
	return runNonInteractive(ctx, root, "pull", "--ff-only")
}

// Push runs `git push` non-interactively (setting upstream to origin or the first
// configured remote when setUpstream is true).
func Push(ctx context.Context, root string, setUpstream bool) (string, error) {
	if setUpstream {
		remote, err := defaultPushRemote(ctx, root)
		if err != nil {
			return "", err
		}
		if strings.HasPrefix(remote, "-") {
			return "", fmt.Errorf("invalid git remote name %q", remote)
		}
		return runNonInteractive(ctx, root, "push", "-u", "--", remote, "HEAD")
	}
	return runNonInteractive(ctx, root, "push")
}
