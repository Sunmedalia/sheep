package core

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"dodo/internal/group"
)

type capturedNativeTurn struct {
	prompt     string
	focusPaths []string
}

type capturingGroupRunner struct {
	waitingGroupRunner
	got chan capturedNativeTurn
}

func (r *capturingGroupRunner) Send(ctx context.Context, prompt string, focusPaths []string) error {
	cp := append([]string(nil), focusPaths...)
	r.got <- capturedNativeTurn{prompt: prompt, focusPaths: cp}
	return nil
}

func TestGroupNativeDispatchForwardsSafeFocusPathsAndEnvelope(t *testing.T) {
	wsRoot := t.TempDir()
	outsideDir := t.TempDir()

	writeFile := func(dir, rel string, data []byte) string {
		t.Helper()
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, data, 0o644); err != nil {
			t.Fatal(err)
		}
		return full
	}

	writeFile(wsRoot, "src/app.go", []byte("package src\n\nfunc Hello() string {\n\treturn \"<ok> & done\"\n}\n"))
	writeFile(wsRoot, "README.md", []byte("# Hello\n"))
	writeFile(wsRoot, "my file.go", []byte("package main\nfunc Space() {}\n"))
	outsideSecret := writeFile(outsideDir, "secret.txt", []byte("TOP_SECRET_VALUE\n"))
	if err := os.Symlink(outsideSecret, filepath.Join(wsRoot, "escape_link.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(wsRoot, "src/app.go"), filepath.Join(wsRoot, "alias_app.go")); err != nil {
		t.Fatal(err)
	}

	m := newTestGroupManager(t, wsRoot)
	e, err := m.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}
	g, err := e.Store().CreateGroup("refs", "", 1, group.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	p := m.ActiveWorkspace().ActivePane()
	if p.Agent == nil {
		t.Fatal("expected native agent pane")
	}
	runner := &capturingGroupRunner{got: make(chan capturedNativeTurn, 1)}
	p.Agent.mu.Lock()
	p.Agent.runner = runner
	p.Agent.providerID = "local"
	p.Agent.model = "test"
	p.Agent.mu.Unlock()
	if _, err := m.AddGroupMember(t.Context(), group.AddMemberRequest{
		Group:  g.ID,
		Pane:   p.UID,
		Source: group.SourceAttached,
		Alias:  "alice",
	}); err != nil {
		t.Fatal(err)
	}

	body := fmt.Sprintf(
		`@alice check @src/app.go:L3-L5 @alias_app.go @README.md @"my file.go":L2 @%s @../secret.txt @escape_link.txt`,
		outsideSecret,
	)
	post, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: body})
	if err != nil {
		t.Fatal(err)
	}
	if len(post.Dispatches) != 1 {
		t.Fatalf("expected 1 dispatch, got %d", len(post.Dispatches))
	}

	select {
	case turn := <-runner.got:
		wantFocus := []string{"src/app.go", "README.md", "my file.go"}
		if !reflect.DeepEqual(turn.focusPaths, wantFocus) {
			t.Fatalf("focusPaths mismatch:\ngot:  %#v\nwant: %#v", turn.focusPaths, wantFocus)
		}
		start := strings.Index(turn.prompt, `<referenced_files untrusted="true">`)
		end := strings.Index(turn.prompt, "</referenced_files>")
		if start < 0 || end < start {
			t.Fatalf("missing <referenced_files untrusted=\"true\"> block in prompt:\n%s", turn.prompt)
		}
		refBlock := turn.prompt[start : end+len("</referenced_files>")]
		if !strings.Contains(refBlock, `<file path="src/app.go" lines="3-5">`) {
			t.Fatalf("missing src/app.go snippet header in refBlock:\n%s", refBlock)
		}
		if !strings.Contains(refBlock, "4: \treturn &#34;&lt;ok&gt; &amp; done&#34;") {
			t.Fatalf("expected HTML-escaped numbered snippet line in refBlock:\n%s", refBlock)
		}
		if !strings.Contains(refBlock, `<file path="README.md" bytes="`) {
			t.Fatalf("expected metadata-only entry for README.md:\n%s", refBlock)
		}
		if !strings.Contains(refBlock, `<file path="my file.go" lines="2">`) || !strings.Contains(refBlock, "2: func Space() {}") {
			t.Fatalf("missing quoted file single-line snippet in refBlock:\n%s", refBlock)
		}
		if strings.Contains(refBlock, "TOP_SECRET_VALUE") || strings.Contains(refBlock, "escape_link.txt") || strings.Contains(refBlock, "../secret.txt") || strings.Contains(refBlock, outsideSecret) {
			t.Fatalf("unsafe path leaked into <referenced_files>:\n%s", refBlock)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for native runner Send")
	}
}

func TestResolveGroupAttachmentPathSecurity(t *testing.T) {
	wsRoot := t.TempDir()
	outsideDir := t.TempDir()

	if err := os.MkdirAll(filepath.Join(wsRoot, "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsRoot, "pkg", "ok.go"), []byte("package pkg\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	outsideFile := filepath.Join(outsideDir, "outside.txt")
	if err := os.WriteFile(outsideFile, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideFile, filepath.Join(wsRoot, "symlink_out.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outsideDir, "missing_out.txt"), filepath.Join(wsRoot, "broken_out.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideDir, filepath.Join(wsRoot, "dir_out")); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name   string
		path   string
		wantOK bool
		want   string
	}{
		{"valid relative", "pkg/ok.go", true, "pkg/ok.go"},
		{"valid dot prefix", "./pkg/ok.go", true, "pkg/ok.go"},
		{"absolute path", outsideFile, false, ""},
		{"parent traversal", "../outside.txt", false, ""},
		{"nested traversal", "pkg/../../outside.txt", false, ""},
		{"symlink outside", "symlink_out.txt", false, ""},
		{"broken symlink outside", "broken_out.txt", false, ""},
		{"dir symlink outside", "dir_out/outside.txt", false, ""},
		{"nul byte", "pkg/ok.go\x00.txt", false, ""},
		{"empty", "   ", false, ""},
		{"dot", ".", false, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, rel, ok := resolveGroupAttachmentPath(wsRoot, tc.path)
			if ok != tc.wantOK || rel != tc.want {
				t.Fatalf("resolveGroupAttachmentPath(%q) = (rel=%q, ok=%v), want (rel=%q, ok=%v)", tc.path, rel, ok, tc.want, tc.wantOK)
			}
		})
	}
}

func TestRenderGroupReferencedFilesFilteringAndBudget(t *testing.T) {
	wsRoot := t.TempDir()

	// Binary file (NUL byte).
	if err := os.WriteFile(filepath.Join(wsRoot, "image.bin"), []byte{0x89, 'P', 'N', 'G', 0x00, 0x01}, 0o644); err != nil {
		t.Fatal(err)
	}
	// Invalid UTF-8 file.
	if err := os.WriteFile(filepath.Join(wsRoot, "badutf8.txt"), []byte{0xff, 0xfe, 'a', 'b'}, 0o644); err != nil {
		t.Fatal(err)
	}
	// Oversized file (> groupMaxRefFileBytes).
	big := strings.Repeat("x", groupMaxRefFileBytes+16)
	if err := os.WriteFile(filepath.Join(wsRoot, "huge.txt"), []byte(big), 0o644); err != nil {
		t.Fatal(err)
	}
	// Sensitive file (.env).
	if err := os.WriteFile(filepath.Join(wsRoot, ".env"), []byte("API_KEY=supersecret\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Large CJK text file whose UTF-8 char straddles the 8192-byte sniff boundary.
	cjk := strings.Repeat("中", 3000) // 9000 bytes (3 bytes per rune; 8192 mod 3 == 2)
	if err := os.WriteFile(filepath.Join(wsRoot, "cjk.md"), []byte(cjk), 0o644); err != nil {
		t.Fatal(err)
	}
	// Multi-line file with HTML special chars and CJK for budget truncation.
	var sb strings.Builder
	for i := 1; i <= 150; i++ {
		fmt.Fprintf(&sb, "line %d <tag attr=\"v&%d\"> 中文内容测试数据\n", i, i)
	}
	if err := os.WriteFile(filepath.Join(wsRoot, "long.go"), []byte(sb.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	// Only skipped files -> empty output (no empty wrapper tag).
	onlySkipped := renderGroupReferencedFiles(wsRoot, []group.FileRef{
		{Path: "image.bin", StartLine: 1, EndLine: 2},
		{Path: "badutf8.txt", StartLine: 1, EndLine: 2},
		{Path: "huge.txt", StartLine: 1, EndLine: 2},
		{Path: "missing.go", StartLine: 1, EndLine: 2},
	}, 12288)
	if onlySkipped != "" {
		t.Fatalf("expected empty output when all refs skipped, got:\n%s", onlySkipped)
	}

	// Mixed refs with full 12 KiB context -> capped at groupMaxRefBytes (3072).
	rendered := renderGroupReferencedFiles(wsRoot, []group.FileRef{
		{Path: "image.bin", StartLine: 1, EndLine: 2},
		{Path: ".env", StartLine: 1, EndLine: 1},
		{Path: "cjk.md"},
		{Path: "long.go", StartLine: 1, EndLine: 150},
		{Path: "long.go", StartLine: 1, EndLine: 150}, // duplicate
	}, 12288)
	if len(rendered) > groupMaxRefBytes {
		t.Fatalf("rendered length %d exceeded groupMaxRefBytes %d", len(rendered), groupMaxRefBytes)
	}
	if !strings.Contains(rendered, `<file path=".env" omitted="sensitive" />`) || strings.Contains(rendered, "supersecret") {
		t.Fatalf("sensitive file handling failed:\n%s", rendered)
	}
	if !strings.Contains(rendered, `<file path="cjk.md" bytes="9000" />`) {
		t.Fatalf("valid CJK file falsely skipped as binary:\n%s", rendered)
	}
	if strings.Contains(rendered, "image.bin") {
		t.Fatalf("binary file should be skipped:\n%s", rendered)
	}
	if !strings.Contains(rendered, "(truncated)") {
		t.Fatalf("expected truncated marker for long.go:\n%s", rendered)
	}
	if strings.Count(rendered, `<file path="long.go"`) != 1 {
		t.Fatalf("expected duplicate ref to be deduplicated:\n%s", rendered)
	}

	// Small remaining context -> capped at remaining/3.
	smallRemaining := 900
	small := renderGroupReferencedFiles(wsRoot, []group.FileRef{
		{Path: "long.go", StartLine: 1, EndLine: 80},
	}, smallRemaining)
	if len(small) > smallRemaining/3 {
		t.Fatalf("rendered length %d exceeded remaining/3 (%d):\n%s", len(small), smallRemaining/3, small)
	}
}

func TestGroupFocusPathsSkipsSensitiveFiles(t *testing.T) {
	wsRoot := t.TempDir()
	for name, content := range map[string]string{
		"main.go": "package main\n",
		".env":    "SECRET=topsecret\n",
	} {
		if err := os.WriteFile(filepath.Join(wsRoot, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got := groupFocusPaths(wsRoot, []group.FileRef{
		{Path: ".env", StartLine: 1, EndLine: 1},
		{Path: "main.go", StartLine: 1, EndLine: 1},
		{Path: "main.go"},
	})
	if len(got) != 1 || got[0] != "main.go" {
		t.Fatalf("expected only [main.go] with sensitive .env excluded, got %v", got)
	}
}

func TestBuildContextEnvelopePinnedDecisionsAndReferencedFiles(t *testing.T) {
	m, e, g := groupFixture(t)
	wsRoot := m.Root()
	realPane := m.ActiveWorkspace().ActivePane()
	if _, err := e.Store().UpdateMember(g.ID, "alice", func(mem *group.Member) error {
		mem.PaneUID = realPane.UID
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsRoot, "file.go"), []byte("package main\n\nfunc hello() {}\nfunc extra() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Tighten ContextMaxBytes so both pinned decisions and referenced files share a constrained budget.
	g.Policy.ContextMaxBytes = 2048
	g, err := e.Store().UpdateGroupPolicy(g.ID, g.Policy)
	if err != nil {
		t.Fatal(err)
	}
	root, err := e.PostMessage(group.PostInput{
		GroupRef:   g.ID,
		SenderType: group.SenderHuman,
		Body:       "kickoff discussion",
	})
	if err != nil {
		t.Fatal(err)
	}
	dec, err := e.PostMessage(group.PostInput{
		GroupRef:   g.ID,
		SenderType: group.SenderHuman,
		ReplyToRef: root.Message.Code,
		Intent:     "decision",
		Body:       "PHASE1_SHARED_DECISION keep strict path guards",
	})
	if err != nil {
		t.Fatal(err)
	}
	trig, err := e.PostMessage(group.PostInput{
		GroupRef:   g.ID,
		SenderType: group.SenderHuman,
		ReplyToRef: root.Message.Code,
		Body:       "@alice review @file.go:L1-L3",
	})
	if err != nil {
		t.Fatal(err)
	}
	members, err := e.Store().ListMembers(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	var alice group.Member
	for _, mem := range members {
		if mem.Alias == "alice" {
			alice = mem
		}
	}
	env := m.groups.dispatcher.buildContextEnvelope(g, members, alice, trig.Message, trig.Dispatches[0], false)
	if !strings.Contains(env, "<group_decisions>") || !strings.Contains(env, `<referenced_files untrusted="true">`) {
		t.Fatalf("expected both <group_decisions> and <referenced_files untrusted=\"true\"> in envelope:\n%s", env)
	}
	if strings.Count(env, "PHASE1_SHARED_DECISION") != 1 {
		t.Fatalf("expected pinned decision (%s) injected exactly once (no duplicate in Discussion context):\n%s", dec.Message.Code, env)
	}
	if !strings.Contains(env, "1: package main") || !strings.Contains(env, "3: func hello() {}") {
		t.Fatalf("expected referenced file snippet in envelope:\n%s", env)
	}
	if len(env) > g.Policy.ContextMaxBytes+1024 {
		t.Fatalf("envelope grew unexpectedly large (%d bytes) for ContextMaxBytes=%d:\n%s", len(env), g.Policy.ContextMaxBytes, env)
	}
}

func TestGroupFocusPathsBlocksParserDifferentialAndBrokenIntermediateSymlink(t *testing.T) {
	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, ".env"), []byte("SECRET=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, ".env:L1"), []byte("decoy"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "ok.go"), []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "missing_dir")
	_ = os.Symlink(outside, filepath.Join(ws, "broken_dir"))

	refs := []group.FileRef{
		{Path: ".env:L1-L300", StartLine: 1, EndLine: 1},
		{Path: ".env:L1", StartLine: 1, EndLine: 1},
		{Path: "missing.go"},
		{Path: "broken_dir/file.txt"},
		{Path: "ok.go", StartLine: 1, EndLine: 1},
	}
	got := groupFocusPaths(ws, refs)
	if len(got) != 1 || got[0] != "ok.go" {
		t.Fatalf("expected only [ok.go] from groupFocusPaths, got %v", got)
	}
}
