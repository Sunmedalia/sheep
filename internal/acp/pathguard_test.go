package acp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPathGuardSecurity(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "sub", "ok.go"), []byte("package sub\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Symlink inside workspace pointing outside workspace.
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		t.Fatal(err)
	}

	guard := PathGuard{Root: root}
	ctx := context.Background()

	// Valid existing file.
	got, err := guard.ResolveRead(ctx, root, "sub/ok.go")
	if err != nil {
		t.Fatalf("expected valid read, got %v", err)
	}
	if !strings.HasSuffix(got, filepath.Join("sub", "ok.go")) {
		t.Fatalf("unexpected resolved path %q", got)
	}

	// Valid not-yet-existing nested file inside workspace.
	if _, err := guard.ResolveWrite(ctx, root, "sub/newdir/new.go"); err != nil {
		t.Fatalf("expected valid nested write, got %v", err)
	}

	// Traversal outside workspace.
	if _, err := guard.ResolveRead(ctx, root, "../outside.txt"); !errors.Is(err, ErrPathOutsideWorkspace) {
		t.Fatalf("expected ErrPathOutsideWorkspace for traversal, got %v", err)
	}

	// Symlink escape on read & write (including non-existent child inside symlinked dir).
	if _, err := guard.ResolveRead(ctx, root, "escape/secret.txt"); !errors.Is(err, ErrPathOutsideWorkspace) {
		t.Fatalf("expected ErrPathOutsideWorkspace for symlink read, got %v", err)
	}
	if _, err := guard.ResolveWrite(ctx, root, "escape/newfile.txt"); !errors.Is(err, ErrPathOutsideWorkspace) {
		t.Fatalf("expected ErrPathOutsideWorkspace for symlink write, got %v", err)
	}

	// Protected .git internal writes blocked (including case-insensitive .GIT).
	if _, err := guard.ResolveWrite(ctx, root, ".git/hooks/pre-commit"); !errors.Is(err, ErrProtectedPath) {
		t.Fatalf("expected ErrProtectedPath for .git hook write, got %v", err)
	}
	if _, err := guard.ResolveWrite(ctx, root, ".GIT/hooks/pre-commit"); !errors.Is(err, ErrProtectedPath) {
		t.Fatalf("expected ErrProtectedPath for .GIT hook write, got %v", err)
	}
	if _, err := guard.ResolveWrite(ctx, root, ".git/config"); !errors.Is(err, ErrProtectedPath) {
		t.Fatalf("expected ErrProtectedPath for .git/config write, got %v", err)
	}

	// Sensitive read classifier.
	if !IsSensitiveReadPath(".env.local") || !IsSensitiveReadPath("certs/server.key") || !IsSensitiveReadPath("keys/id_rsa_work") {
		t.Fatalf("expected secret files flagged as sensitive")
	}
	if IsSensitiveReadPath(".env.example") || IsSensitiveReadPath("keys/id_rsa.pub") || IsSensitiveReadPath("main.go") {
		t.Fatalf("expected non-secret files not flagged")
	}

	// Remote POSIX mode.
	remoteGuard := PathGuard{
		Root:     "/srv/repo",
		IsRemote: true,
		EvalSymlinks: func(_ context.Context, p string) (string, error) {
			if strings.HasPrefix(p, "/srv/repo/link") {
				return "/etc/passwd", nil
			}
			return p, nil
		},
	}
	if _, err := remoteGuard.ResolveRead(ctx, "/srv/repo", "src/a.go"); err != nil {
		t.Fatalf("expected remote valid read, got %v", err)
	}
	if _, err := remoteGuard.ResolveRead(ctx, "/srv/repo", "link"); !errors.Is(err, ErrPathOutsideWorkspace) {
		t.Fatalf("expected remote symlink escape blocked, got %v", err)
	}
}

func TestSliceLinesAndValidatePayload(t *testing.T) {
	content := "l1\nl2\nl3\nl4\n"
	line2, lim2 := 2, 2
	if got := SliceLines(content, &line2, &lim2); got != "l2\nl3\n" {
		t.Fatalf("SliceLines got %q, want %q", got, "l2\nl3\n")
	}
	if err := ValidateTextPayload("hello\x00world", 1024); !errors.Is(err, ErrInvalidTextContent) {
		t.Fatalf("expected NUL rejection, got %v", err)
	}
	if err := ValidateTextPayload("toolong", 4); !errors.Is(err, ErrFileTooLarge) {
		t.Fatalf("expected size rejection, got %v", err)
	}
}
