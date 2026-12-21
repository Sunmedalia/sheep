package daemon

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestRecentProjects(t *testing.T) {
	root := CanonicalPath(t.TempDir())
	cfg := filepath.Join(root, "config.json")
	alias := filepath.Join(root, "linked")
	if err := os.Symlink(root, alias); err != nil {
		t.Skip(err)
	}
	other := filepath.Join(root, "other")
	for _, p := range []string{root, other, alias} {
		if err := UpdateRecentProject(cfg, p, false); err != nil {
			t.Fatal(err)
		}
	}
	roots, err := readProjects(cfg)
	if err != nil || !slices.Equal(roots, []string{root, other}) {
		t.Fatalf("recent %v %v", roots, err)
	}
	if err := UpdateRecentProject(cfg, root, true); err != nil {
		t.Fatal(err)
	}
	roots, err = readProjects(cfg)
	if err != nil || !slices.Equal(roots, []string{other}) {
		t.Fatalf("remove %v %v", roots, err)
	}
	if err := os.WriteFile(projectFile(cfg), []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := UpdateRecentProject(cfg, root, false); err == nil {
		t.Fatal("malformed history overwritten")
	}
}

func TestProjectsLiveAndUnavailable(t *testing.T) {
	if !Supported() {
		t.Skip("daemon unsupported")
	}
	root := CanonicalPath(t.TempDir())
	cfg := filepath.Join(root, "config.json")
	t.Setenv("DODO_DAEMON_DIR", "")
	dir, err := RuntimeDir(cfg)
	if err != nil {
		t.Fatal(err)
	}

	id := "abc12345"
	sock := DaemonEndpoint(dir, cfg, id)
	meta := filepath.Join(dir, id+".json")
	defer os.Remove(meta)
	if err := UpdateRecentProject(cfg, root, false); err != nil {
		t.Fatal(err)
	}
	if err := WriteMetadata(meta, Metadata{ConfigPath: cfg, Root: root, ID: id, SocketPath: sock, PID: os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	rows, err := Projects(cfg)
	if err != nil || len(rows) != 1 || !rows[0].Unavailable || rows[0].Switchable() {
		t.Fatalf("unreachable: %+v %v", rows, err)
	}
	s, err := NewServer(id, sock, meta, cfg, "test", root)
	if err != nil {
		t.Fatal(err)
	}
	s.Start(0)
	defer s.Close()
	s.UpdateState(StateSnapshot{Root: root, PendingPermissions: 2, RunningLanes: 3, AgentErrors: 4, UnreadDone: 5})
	rows, err = Projects(cfg)
	if err != nil || len(rows) != 1 || !rows[0].Running() || !rows[0].Recent || !rows[0].Switchable() {
		t.Fatalf("live: %+v %v", rows, err)
	}
	st := rows[0].Status
	if st.PendingPermissions != 2 || st.RunningLanes != 3 || st.AgentErrors != 4 || st.UnreadDone != 5 {
		t.Fatalf("status %+v", st)
	}
	if err := UpdateRecentProject(cfg, root, true); err != nil {
		t.Fatal(err)
	}
	rows, err = Projects(cfg)
	if err != nil || len(rows) != 1 || !rows[0].Running() || rows[0].Recent {
		t.Fatalf("removed live: %+v %v", rows, err)
	}
}

func TestRecentProjectRemovalAfterSymlinkRetarget(t *testing.T) {
	dir := CanonicalPath(t.TempDir())
	cfg := filepath.Join(dir, "config.json")
	old, target := filepath.Join(dir, "old"), filepath.Join(dir, "target")
	for _, path := range []string{old, target} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
		if err := UpdateRecentProject(cfg, path, false); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(old); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, old); err != nil {
		t.Skip(err)
	}
	if err := UpdateRecentProject(cfg, old, true); err != nil {
		t.Fatal(err)
	}
	if err := UpdateRecentProject(cfg, old, true); err != nil {
		t.Fatal(err)
	}
	roots, err := readProjects(cfg)
	if err != nil || !slices.Equal(roots, []string{target}) {
		t.Fatalf("removing former path changed target: %v %v", roots, err)
	}
}

func TestRecentProjectsSymlinkedConfigPath(t *testing.T) {
	dir := CanonicalPath(t.TempDir())
	realCfg := filepath.Join(dir, "real-config.json")
	if err := os.WriteFile(realCfg, []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	linkCfg := filepath.Join(dir, "linked-config.json")
	if err := os.Symlink(realCfg, linkCfg); err != nil {
		t.Skip(err)
	}
	proj := filepath.Join(dir, "proj")
	if err := os.Mkdir(proj, 0700); err != nil {
		t.Fatal(err)
	}
	if err := UpdateRecentProject(linkCfg, proj, false); err != nil {
		t.Fatal(err)
	}
	rows, err := Projects(linkCfg)
	if err != nil || len(rows) != 1 || rows[0].Root != proj || !rows[0].Recent {
		t.Fatalf("symlinked config mismatch: %+v %v", rows, err)
	}
}

func TestProjectForRootMatchesOnlyTarget(t *testing.T) {
	if !Supported() {
		t.Skip("daemon unsupported")
	}
	root := CanonicalPath(t.TempDir())
	cfg := filepath.Join(root, "config.json")
	t.Setenv("DODO_DAEMON_DIR", "")
	dir, err := RuntimeDir(cfg)
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(root, "target")
	unrelated := filepath.Join(root, "unrelated")
	for _, p := range []string{target, unrelated} {
		if err := os.Mkdir(p, 0700); err != nil {
			t.Fatal(err)
		}
	}
	// An unreachable unrelated daemon must not affect ProjectForRoot(target).
	badMeta := filepath.Join(dir, "bad99999.json")
	defer os.Remove(badMeta)
	badSock := DaemonEndpoint(dir, cfg, "bad99999")
	if err := WriteMetadata(badMeta, Metadata{ConfigPath: cfg, Root: unrelated, ID: "bad99999", SocketPath: badSock, PID: os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	if _, found, err := ProjectForRoot(cfg, target); err != nil || found {
		t.Fatalf("expected no match for target before server starts: found=%t err=%v", found, err)
	}
	id := "good1234"
	sock := DaemonEndpoint(dir, cfg, id)
	meta := filepath.Join(dir, id+".json")
	defer os.Remove(meta)
	s, err := NewServer(id, sock, meta, cfg, "test", target)
	if err != nil {
		t.Fatal(err)
	}
	s.Start(0)
	defer s.Close()
	p, found, err := ProjectForRoot(cfg, target)
	if err != nil || !found || !p.Running() || !p.Switchable() || p.Socket != sock || p.RecentIndex != -1 {
		t.Fatalf("expected live target project with RecentIndex -1: %+v found=%t err=%v", p, found, err)
	}
}

func TestProjectsRecentIndexAndMissing(t *testing.T) {
	root := CanonicalPath(t.TempDir())
	cfg := filepath.Join(root, "config.json")
	older := filepath.Join(root, "older")
	newer := filepath.Join(root, "newer")
	gone := filepath.Join(root, "gone")
	for _, dir := range []string{older, newer, gone} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := UpdateRecentProject(cfg, dir, false); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.RemoveAll(gone); err != nil {
		t.Fatal(err)
	}
	rows, err := Projects(cfg)
	if err != nil {
		t.Fatal(err)
	}
	byRoot := map[string]Project{}
	for _, p := range rows {
		byRoot[p.Root] = p
	}
	if got := byRoot[gone]; !got.Recent || got.RecentIndex != 0 || !got.Missing {
		t.Fatalf("expected gone to be most recent and missing: %+v", got)
	}
	if got := byRoot[newer]; !got.Recent || got.RecentIndex != 1 || got.Missing {
		t.Fatalf("expected newer at RecentIndex 1 and present: %+v", got)
	}
	if got := byRoot[older]; !got.Recent || got.RecentIndex != 2 || got.Missing {
		t.Fatalf("expected older at RecentIndex 2 and present: %+v", got)
	}
}
