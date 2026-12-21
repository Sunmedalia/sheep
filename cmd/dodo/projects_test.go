package main

import (
	"os"
	"path/filepath"
	"testing"

	"dodo/internal/daemon"
)

func TestProjectSocketNestedDirectory(t *testing.T) {
	if !daemon.Supported() {
		t.Skip("daemon unsupported")
	}
	t.Setenv("DODO_DAEMON_DIR", "")
	root := daemon.CanonicalPath(t.TempDir())
	cfg := filepath.Join(root, "config.json")
	dir, err := daemon.RuntimeDir(cfg)
	if err != nil {
		t.Fatal(err)
	}
	parent := daemon.DaemonEndpoint(dir, cfg, "parent")
	server, err := daemon.NewServer("parent", parent, filepath.Join(dir, "parent.json"), cfg, version, root)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	server.Start(0)
	child := filepath.Join(root, "nested")
	if err := os.Mkdir(child, 0700); err != nil {
		t.Fatal(err)
	}
	if sock, reused, _, err := projectSocket(cfg, child, false, "", false); err != nil || sock != parent || !reused {
		t.Fatalf("normal launch: %q %t %v", sock, reused, err)
	}
	meta := filepath.Join(dir, "child.json")
	defer os.Remove(meta)
	nested := daemon.DaemonEndpoint(dir, cfg, "child")
	if err := daemon.WriteMetadata(meta, daemon.Metadata{ID: "child", Root: child, PID: os.Getpid(), ConfigPath: cfg, SocketPath: nested}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := projectSocket(cfg, child, false, "", true); err == nil {
		t.Fatal("explicit project must not select parent or duplicate an unreachable live daemon")
	}
	s, err := daemon.NewServer("child", nested, meta, cfg, version, child)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.Start(0)
	if sock, reused, _, err := projectSocket(cfg, child, false, "", true); err != nil || sock != nested || !reused {
		t.Fatalf("explicit selection: %q %t %v", sock, reused, err)
	}

	alias := filepath.Join(root, "old-project")
	if err := os.Symlink(child, alias); err != nil {
		t.Skip(err)
	}
	if sock, reused, _, err := projectSocket(cfg, alias, false, "", true); err != nil || sock != nested || !reused {
		t.Fatalf("alias selection: %q %t %v", sock, reused, err)
	}
}
