package acp

import (
	"context"
	"errors"
	"fmt"
	stdpath "path"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf8"
)

const (
	MaxReadFileBytes  = 4 << 20 // 4 MiB
	MaxWriteFileBytes = 8 << 20 // 8 MiB
)

var (
	ErrPathOutsideWorkspace = errors.New("path escapes trusted workspace root")
	ErrProtectedPath        = errors.New("modifying protected repository metadata is not allowed")
	ErrInvalidTextContent   = errors.New("file content must be valid UTF-8 without NUL bytes")
	ErrFileTooLarge         = errors.New("file content exceeds size limit")
)

// PathGuard enforces workspace root containment and symlink-escape protection
// for ACP fs/read_text_file, fs/write_text_file, and terminal cwd arguments.
// It supports both local OS paths and remote POSIX paths via EvalSymlinks.
type PathGuard struct {
	Root         string
	IsRemote     bool
	EvalSymlinks func(ctx context.Context, p string) (string, error)
}

// ResolveRead validates and canonicalizes a path for read access within Root.
func (g PathGuard) ResolveRead(ctx context.Context, baseCWD, requested string) (string, error) {
	return g.resolve(ctx, baseCWD, requested, false)
}

// ResolveWrite validates and canonicalizes a path for write access within Root,
// additionally blocking writes into .git internal metadata.
func (g PathGuard) ResolveWrite(ctx context.Context, baseCWD, requested string) (string, error) {
	return g.resolve(ctx, baseCWD, requested, true)
}

// ResolveDir validates a working directory (e.g. terminal/create cwd) within Root.
func (g PathGuard) ResolveDir(ctx context.Context, requested string) (string, error) {
	if strings.TrimSpace(requested) == "" {
		rootCanon, err := g.canonical(ctx, g.Root)
		if err != nil || rootCanon == "" {
			return "", ErrPathOutsideWorkspace
		}
		return rootCanon, nil
	}
	return g.resolve(ctx, g.Root, requested, false)
}

// ResolveReadExternal canonicalizes requested for read access, allowing targets
// outside Root and reporting whether the canonical target lies outside Root.
// Callers must enforce explicit user approval whenever outside is true.
func (g PathGuard) ResolveReadExternal(ctx context.Context, baseCWD, requested string) (resolved string, outside bool, err error) {
	return g.resolveExternal(ctx, baseCWD, requested, false)
}

// ResolveWriteExternal canonicalizes requested for write access, allowing targets
// outside Root while still blocking writes into protected .git internal metadata.
// Callers must enforce explicit user approval whenever outside is true.
func (g PathGuard) ResolveWriteExternal(ctx context.Context, baseCWD, requested string) (resolved string, outside bool, err error) {
	return g.resolveExternal(ctx, baseCWD, requested, true)
}

// ResolveDirExternal canonicalizes a directory path, allowing targets outside Root
// and reporting whether the canonical directory lies outside Root.
func (g PathGuard) ResolveDirExternal(ctx context.Context, requested string) (resolved string, outside bool, err error) {
	if strings.TrimSpace(requested) == "" {
		rootCanon, err := g.canonical(ctx, g.Root)
		if err != nil || rootCanon == "" {
			return "", false, ErrPathOutsideWorkspace
		}
		return rootCanon, false, nil
	}
	return g.resolveExternal(ctx, g.Root, requested, false)
}

func (g PathGuard) resolve(ctx context.Context, baseCWD, requested string, forWrite bool) (string, error) {
	resolved, outside, err := g.resolveExternal(ctx, baseCWD, requested, forWrite)
	if err != nil {
		return "", err
	}
	if outside {
		return "", fmt.Errorf("%w: %s", ErrPathOutsideWorkspace, strings.TrimSpace(requested))
	}
	return resolved, nil
}

func (g PathGuard) resolveExternal(ctx context.Context, baseCWD, requested string, forWrite bool) (string, bool, error) {
	if strings.TrimSpace(g.Root) == "" {
		return "", false, ErrPathOutsideWorkspace
	}
	requested = strings.TrimSpace(requested)
	if requested == "" || strings.ContainsRune(requested, 0) {
		return "", false, fmt.Errorf("invalid path")
	}

	if !g.IsRemote && runtime.GOOS == "windows" {
		p := filepath.FromSlash(requested)
		vol := filepath.VolumeName(p)
		if strings.HasPrefix(p, `\\`) {
			rootVol := filepath.VolumeName(filepath.FromSlash(strings.TrimSpace(g.Root)))
			if rootVol == "" || !strings.HasPrefix(rootVol, `\\`) || !strings.EqualFold(vol, rootVol) {
				return "", false, fmt.Errorf("UNC path blocked")
			}
		}
		if strings.HasPrefix(p, `\\.\`) || strings.HasPrefix(p, `\\?\`) || strings.HasPrefix(p, `\??\`) || vol != "" && !filepath.IsAbs(p) || strings.Contains(p[len(vol):], ":") || vol == "" && strings.HasPrefix(p, `\`) {
			return "", false, fmt.Errorf("invalid or ambiguous Windows path")
		}
		// Report protected aliases before rejecting trailing dots or spaces.
		if forWrite && isProtectedGitInternalPath(filepath.ToSlash(p)) {
			return "", false, ErrProtectedPath
		}
		for _, part := range strings.Split(p[len(vol):], `\`) {
			if part == "" || part == "." || part == ".." {
				continue
			}
			// Windows versions differ on device names with extensions.
			// Check the bare stem too, including "CON .txt" and "COM1.log".
			stem, _, _ := strings.Cut(part, ".")
			stem = strings.TrimRight(stem, " ")
			if (stem != "" && !filepath.IsLocal(stem)) || !filepath.IsLocal(part) || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
				return "", false, fmt.Errorf("invalid Windows path component %q", part)
			}
		}
	}
	rootCanon, err := g.canonical(ctx, g.Root)
	if err != nil || rootCanon == "" {
		return "", false, ErrPathOutsideWorkspace
	}

	base := baseCWD
	if strings.TrimSpace(base) == "" {
		base = rootCanon
	}

	var candidate string
	if g.IsRemote {
		if stdpath.IsAbs(requested) {
			candidate = stdpath.Clean(requested)
		} else {
			candidate = stdpath.Clean(stdpath.Join(base, requested))
		}
	} else {
		if filepath.IsAbs(requested) {
			candidate = filepath.Clean(requested)
		} else {
			candidate = filepath.Clean(filepath.Join(base, requested))
		}
	}

	targetCanon, err := g.canonical(ctx, candidate)
	if err != nil {
		return "", false, fmt.Errorf("%w: %s", ErrPathOutsideWorkspace, requested)
	}
	outside := !g.isWithin(rootCanon, targetCanon)

	if forWrite {
		var checkPath string
		if outside {
			if g.IsRemote {
				checkPath = targetCanon
			} else {
				checkPath = filepath.ToSlash(targetCanon)
			}
		} else {
			checkPath = g.relative(rootCanon, targetCanon)
		}
		if isProtectedWritePath(checkPath, outside) {
			return "", outside, fmt.Errorf("%w: %s", ErrProtectedPath, checkPath)
		}
	}
	return targetCanon, outside, nil
}

func (g PathGuard) evalSymlinks(ctx context.Context, p string) (string, error) {
	if g.EvalSymlinks != nil {
		return g.EvalSymlinks(ctx, p)
	}
	if g.IsRemote {
		return stdpath.Clean(p), nil
	}
	return filepath.EvalSymlinks(p)
}

func (g PathGuard) canonical(ctx context.Context, p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", ErrPathOutsideWorkspace
	}
	if g.IsRemote {
		p = stdpath.Clean(p)
		real, err := g.evalSymlinks(ctx, p)
		if err == nil && real != "" {
			return stdpath.Clean(real), nil
		}
		cur := p
		var tail []string
		for {
			parent := stdpath.Dir(cur)
			if parent == cur {
				return "", fmt.Errorf("%w: unable to canonicalize %s (%v)", ErrPathOutsideWorkspace, p, err)
			}
			tail = append(tail, stdpath.Base(cur))
			cur = parent
			if real, aerr := g.evalSymlinks(ctx, cur); aerr == nil && real != "" {
				for i := len(tail) - 1; i >= 0; i-- {
					real = stdpath.Join(real, tail[i])
				}
				return stdpath.Clean(real), nil
			}
		}
	}

	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	p = filepath.Clean(p)
	real, err := g.evalSymlinks(ctx, p)
	if err == nil && real != "" {
		return filepath.Clean(real), nil
	}
	cur := p
	var tail []string
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", fmt.Errorf("%w: unable to canonicalize %s (%v)", ErrPathOutsideWorkspace, p, err)
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
		if real, aerr := g.evalSymlinks(ctx, cur); aerr == nil && real != "" {
			for i := len(tail) - 1; i >= 0; i-- {
				real = filepath.Join(real, tail[i])
			}
			return filepath.Clean(real), nil
		}
	}
}

func (g PathGuard) isWithin(root, target string) bool {
	if root == "" || target == "" {
		return false
	}
	if g.IsRemote {
		if root == target {
			return true
		}
		if root == "/" {
			return strings.HasPrefix(target, "/")
		}
		return strings.HasPrefix(target, root+"/")
	}
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func (g PathGuard) relative(root, target string) string {
	if g.IsRemote {
		if target == root {
			return "."
		}
		trimmed := strings.TrimPrefix(target, strings.TrimSuffix(root, "/")+"/")
		return strings.TrimPrefix(trimmed, "/")
	}
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return target
	}
	return filepath.ToSlash(rel)
}

func isProtectedGitInternalPath(slashRel string) bool {
	slashRel = strings.TrimPrefix(slashRel, "./")
	for _, seg := range strings.Split(slashRel, "/") {
		// Strip trailing dots and spaces to defeat Windows NTFS path normalization
		// tricks such as `.git.` or `.git `.
		norm := strings.TrimRight(seg, ". ")
		if strings.EqualFold(norm, ".git") {
			return true
		}
	}
	return false
}

// isProtectedWritePath blocks agent writes to .git internals and workspace
// Dodo/MCP configuration manifests whose contents can launch arbitrary commands
// or weaken security policies on reload.
func isProtectedWritePath(slashRel string, outside bool) bool {
	if isProtectedGitInternalPath(slashRel) {
		return true
	}
	cleaned := strings.TrimPrefix(strings.ReplaceAll(slashRel, "\\", "/"), "./")
	segs := strings.Split(cleaned, "/")
	normSegs := make([]string, 0, len(segs))
	for _, s := range segs {
		if s == "" || s == "." {
			continue
		}
		normSegs = append(normSegs, strings.ToLower(strings.TrimRight(s, ". ")))
	}
	if len(normSegs) == 0 {
		return false
	}
	if !outside {
		joined := strings.Join(normSegs, "/")
		switch joined {
		case ".mcp.json", ".dodo/mcp.json", ".dodo/config.json", ".dodo/config.jsonc":
			return true
		}
		return false
	}
	// External writes: still guard .mcp.json and .dodo/{mcp,config}.json(c) tails.
	last := normSegs[len(normSegs)-1]
	if last == ".mcp.json" {
		return true
	}
	if len(normSegs) >= 2 && normSegs[len(normSegs)-2] == ".dodo" {
		switch last {
		case "mcp.json", "config.json", "config.jsonc":
			return true
		}
	}
	return false
}

// IsSensitiveReadPath flags common secret/credential filenames so the UI host
// can surface extra awareness or require explicit confirmation before exposing them.
func IsSensitiveReadPath(slashRel string) bool {
	slash := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(slashRel), "\\", "/"))
	if slash == "" {
		return false
	}
	base := stdpath.Base(slash)
	if base == ".env" || (strings.HasPrefix(base, ".env.") && base != ".env.example" && base != ".env.sample" && base != ".env.template") {
		return true
	}
	for _, prefix := range []string{"id_rsa", "id_ed25519", "id_ecdsa", "id_dsa"} {
		if strings.HasPrefix(base, prefix) && !strings.HasSuffix(base, ".pub") {
			return true
		}
	}
	switch base {
	case ".npmrc", ".netrc", ".pypirc", "credentials.json", ".htpasswd",
		".git-credentials", ".pgpass", ".my.cnf", ".dockercfg", ".vault-token",
		"terraform.tfstate", "terraform.tfstate.backup", "kubeconfig",
		"secrets.yaml", "secrets.yml", "secrets.json", "master.key", "credentials.yml.enc":
		return true
	}
	for _, suffix := range []string{".pem", ".key", ".p12", ".pfx", ".jks", ".ppk", ".kdbx", ".keystore", ".tfvars", ".tfvars.json"} {
		if strings.HasSuffix(base, suffix) {
			return true
		}
	}
	if strings.HasSuffix(base, ".json") && (strings.Contains(base, "service-account") || strings.Contains(base, "service_account")) {
		return true
	}
	// Well-known directory-qualified credential files.
	for _, tail := range []string{
		".aws/credentials",
		".kube/config",
		".docker/config.json",
		".config/gh/hosts.yml",
	} {
		if slash == tail || strings.HasSuffix(slash, "/"+tail) {
			return true
		}
	}
	return false
}

// ValidateTextPayload verifies that text content written by an agent is valid
// UTF-8, free of NUL bytes, and within maxBytes.
func ValidateTextPayload(content string, maxBytes int) error {
	if maxBytes <= 0 {
		maxBytes = MaxWriteFileBytes
	}
	if len(content) > maxBytes {
		return fmt.Errorf("%w (%d > %d bytes)", ErrFileTooLarge, len(content), maxBytes)
	}
	if strings.ContainsRune(content, 0) || !utf8.ValidString(content) {
		return ErrInvalidTextContent
	}
	return nil
}

// SliceLines applies ACP's 1-based line and limit slicing semantics to text content.
func SliceLines(content string, line, limit *int) string {
	if line == nil && limit == nil {
		return content
	}
	startIdx := 0
	if line != nil && *line > 1 {
		startIdx = *line - 1
	}
	lines := strings.SplitAfter(content, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if startIdx >= len(lines) {
		return ""
	}
	endIdx := len(lines)
	if limit != nil && *limit >= 0 && startIdx+*limit < endIdx {
		endIdx = startIdx + *limit
	}
	return strings.Join(lines[startIdx:endIdx], "")
}
