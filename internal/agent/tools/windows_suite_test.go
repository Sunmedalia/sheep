package tools

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"dodo/internal/acp"
	"dodo/internal/agent"
	"dodo/internal/workspace"
)

func TestFileFormatWorkflow(t *testing.T) {
	for _, enc := range []string{"utf8", "utf8-bom", "utf16le", "utf16be", "gbk", "gb18030"} {
		t.Run(enc, func(t *testing.T) {
			f := workspace.TextFormat{Encoding: enc, BOM: strings.HasPrefix(enc, "utf16") || enc == "utf8-bom", Newline: "crlf"}
			original, err := f.Encode("", "一\n中文\n三\n")
			if err != nil {
				t.Fatal(err)
			}
			const name = "项目 文件.txt"
			root, ec := newFSEnv(t, map[string]string{name: string(original)})
			hint := "auto"
			if strings.HasPrefix(enc, "gb") {
				hint = enc
			}
			read := run(t, ReadTool{}, ec, map[string]any{"file_path": name, "encoding": hint, "around": "中文", "context": 0})
			if read.IsError || !strings.Contains(read.Text, "2\t中文") || strings.Contains(read.Text, "1\t一") {
				t.Fatal(read.Text)
			}
			info := run(t, FileInfoTool{}, ec, map[string]any{"file_path": name, "encoding": hint})
			if !strings.Contains(info.Text, "sha256=") {
				t.Fatal(info.Text)
			}
			for _, path := range []string{name, "."} {
				grep := run(t, GrepTool{}, ec, map[string]any{"path": path, "encoding": hint, "pattern": "中文", "context": 1})
				if grep.IsError || !strings.Contains(grep.Text, ":1:一") || !strings.Contains(grep.Text, ":3:三") {
					t.Fatal(grep.Text)
				}
			}
			edit := map[string]any{"file_path": name, "old_string": "中文", "new_string": "你好", "expected_hash": "bad"}
			if !run(t, EditTool{}, ec, edit).IsError {
				t.Fatal("stale edit succeeded")
			}
			edit["expected_hash"] = strings.Split(info.Text, "sha256=")[1]
			if out := run(t, EditTool{}, ec, edit); out.IsError {
				t.Fatal(out.Text)
			}
			if enc == "gbk" {
				out := run(t, EditTool{}, ec, map[string]any{"file_path": name, "old_string": "你好", "new_string": "🚀"})
				if !out.IsError || !strings.Contains(out.Text, "ENCODING_LOSS") {
					t.Fatal(out.Text)
				}
			}
			want, _ := f.Encode("", "一\n你好\n三\n")
			got, e := os.ReadFile(filepath.Join(root, name))
			if e != nil || !bytes.Equal(got, want) {
				t.Fatalf("%v %x want %x", e, got, want)
			}
		})
	}
}

func TestMixedLineEndingsAndWriteModes(t *testing.T) {
	root, ec := newFSEnv(t, map[string]string{"a": "one\r\ntwo\nthree\r\nfour\n"})
	run(t, ReadTool{}, ec, map[string]any{"file_path": "a"})
	out := run(t, EditTool{}, ec, map[string]any{"file_path": "a", "old_string": "two", "new_string": "second\nextra"})
	if out.IsError {
		t.Fatal(out.Text)
	}
	b, _ := os.ReadFile(filepath.Join(root, "a"))
	if string(b) != "one\r\nsecond\nextra\nthree\r\nfour\n" {
		t.Fatalf("%q", b)
	}
	for _, mode := range []string{"create", "overwrite", "upsert"} {
		if !run(t, WriteTool{}, ec, map[string]any{"file_path": "a", "content": "x", "mode": mode}).IsError {
			t.Fatal(mode)
		}
	}
	args := map[string]any{"file_path": "new", "mode": "overwrite", "encoding": "utf16le", "newline": "crlf", "content": "A\n"}
	if !run(t, WriteTool{}, ec, args).IsError {
		t.Fatal("overwrite created file")
	}
	args["mode"] = "create"
	if out := run(t, WriteTool{}, ec, args); out.IsError {
		t.Fatal(out.Text)
	}
	b, _ = os.ReadFile(filepath.Join(root, "new"))
	if !bytes.Equal(b, []byte{255, 254, 65, 0, 13, 0, 10, 0}) {
		t.Fatalf("%x", b)
	}
}

func TestReadManyBoundedAndLargePreview(t *testing.T) {
	_, ec := newFSEnv(t, map[string]string{"sub/a": strings.Repeat("汉字\n", 20000), "huge": strings.Repeat("xx\n", acp.MaxReadFileBytes/3+1)})
	args := []map[string]any{{"file_path": "sub/a"}, {"file_path": "missing"}, {"file_path": "huge", "offset": 123, "limit": 2}}
	got := run(t, ReadManyTool{}, ec, map[string]any{"files": args})
	if got.IsError || len(got.Text) > 32768 || !utf8.ValidString(got.Text) || !strings.Contains(got.Text, "123\txx") || !strings.Contains(got.Text, "FILE_NOT_FOUND") {
		t.Fatalf("%d %s", len(got.Text), got.Text[max(0, len(got.Text)-220):])
	}
	if !run(t, WriteTool{}, ec, map[string]any{"file_path": "huge", "content": "replace"}).IsError {
		t.Fatal("preview allowed overwrite")
	}
	out := run(t, ListDirTool{}, ec, map[string]any{"depth": 2, "type": "file"})
	if !strings.Contains(out.Text, "sub/a") || strings.Contains(out.Text, "sub/\n") {
		t.Fatal(out.Text)
	}
}

func TestBatchRespectsReadPolicies(t *testing.T) {
	_, ec := newFSEnv(t, map[string]string{".env": "never-display-secret", "a": "one\ntarget\ntwo\ntarget\nthree\n", "b": "value"})
	ec.SensitiveFilePolicy = "block"
	out := run(t, ReadManyTool{}, ec, map[string]any{"files": []map[string]any{{"file_path": ".env"}, {"file_path": "a"}, {"file_path": "../outside"}}})
	if out.IsError || strings.Contains(out.Text, "never-display-secret") || !strings.Contains(out.Text, "target") {
		t.Fatal(out.Text)
	}
	edit := map[string]any{"file_path": "a", "old_string": "target", "new_string": "changed"}
	out = run(t, EditTool{}, ec, edit)
	if !out.IsError || !strings.Contains(out.Text, "EDIT_AMBIGUOUS") || !strings.Contains(out.Text, "three") {
		t.Fatal(out.Text)
	}
	run(t, FileInfoTool{}, ec, map[string]any{"file_path": "b"})
	if !run(t, WriteTool{}, ec, map[string]any{"file_path": "b", "content": "changed"}).IsError {
		t.Fatal("metadata gave write credit")
	}
}

func TestEncodedGrepExternalRoot(t *testing.T) {
	_, ec := newFSEnv(t, nil)
	ext, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"match.txt", ".env"} {
		if err := os.WriteFile(filepath.Join(ext, name), []byte("needle"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	args := map[string]any{"pattern": "needle", "path": ext, "encoding": "auto"}
	if out := run(t, GrepTool{}, ec, args); !out.IsError {
		t.Fatal("unapproved directory was accepted")
	}
	ec.SensitiveFilePolicy = "block"
	for _, bypass := range []bool{true, false} {
		ec.BypassPermissions = bypass
		if !bypass {
			ec.AllowedReadRoots = []string{ext}
		}
		out := run(t, GrepTool{}, ec, args)
		if out.IsError || !strings.Contains(out.Text, "match.txt") || strings.Contains(out.Text, ".env") {
			t.Fatalf("bypass=%t: %s", bypass, out.Text)
		}
	}
}

func TestMixedEndingsFollowActualMatches(t *testing.T) {
	for _, tc := range []struct {
		name, before, want string
		edits              []map[string]any
	}{
		{"delete first duplicate", "start\nsame\r\nsame\nend\n", "start\nsame\nend\n", []map[string]any{{"old_string": "start\nsame\n", "new_string": "start\n"}}},
		{"delete second duplicate", "start\nsame\r\nsame\nend\n", "start\nsame\r\nend\n", []map[string]any{{"old_string": "same\nend\n", "new_string": "end\n"}}},
		{"preserve trailing crlf on suffix anchor", "start\nsame\r\nsame\nend\r\n", "start\nsame\r\nend\r\n", []map[string]any{{"old_string": "same\nend\n", "new_string": "end\n"}}},
		{"batch with replace all", "one\r\ndrop\ntwo\ndrop\r\nend\r\n", "one\r\ntwo\nextra\nend\r\n", []map[string]any{{"old_string": "drop\n", "new_string": "", "replace_all": true}, {"old_string": "two", "new_string": "two\nextra"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, ec := newFSEnv(t, map[string]string{"a": tc.before})
			run(t, ReadTool{}, ec, map[string]any{"file_path": "a"})
			out := run(t, MultiEditTool{}, ec, map[string]any{"file_path": "a", "edits": tc.edits})
			if out.IsError {
				t.Fatal(out.Text)
			}
			got, err := os.ReadFile(filepath.Join(root, "a"))
			if err != nil || string(got) != tc.want {
				t.Fatalf("%q want %q (%v)", got, tc.want, err)
			}
		})
	}
}

func TestWindowsReviewFixesGrepListDirReadAndEncoding(t *testing.T) {
	// Explicit GBK starting with EF BB BF must not be hijacked as UTF-8 BOM.
	gbkEFBBBF := []byte{0xef, 0xbb, 0xbf, 0xd6, 0xd0}
	if enc, n := workspace.DetectEncoding(gbkEFBBBF, "gbk"); enc != "gbk" || n != 0 {
		t.Fatalf("DetectEncoding(gbk) = (%q, %d)", enc, n)
	}

	// Read around=0 match & trailing newline window.
	_, ec := newFSEnv(t, map[string]string{"lines.txt": "l1\nl2\nl3\n"})
	if out := run(t, ReadTool{}, ec, map[string]any{"file_path": "lines.txt", "around": "absent"}); !out.IsError || strings.Contains(out.Text, "(lines )") {
		t.Fatalf("unexpected 0-match around output: %s", out.Text)
	}
	if out := run(t, ReadTool{}, ec, map[string]any{"file_path": "lines.txt", "around": "l2\n", "context": 0}); out.IsError || strings.Contains(out.Text, "l3") {
		t.Fatalf("trailing newline inflated context window: %s", out.Text)
	}

	// Encoded Grep skips escaping symlinks and respects files_with_matches per-file cap.
	root, ec := newFSEnv(t, nil)
	ext := t.TempDir()
	extTarget := filepath.Join(ext, "secret.txt")
	if err := os.WriteFile(extTarget, []byte("needle\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(extTarget, filepath.Join(root, "escape.txt")); err == nil {
		if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte(strings.Repeat("needle\n", 5)), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "b.txt"), []byte("needle\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		out := run(t, GrepTool{}, ec, map[string]any{"pattern": "needle", "encoding": "auto"})
		if out.IsError || !strings.Contains(out.Text, "a.txt") || !strings.Contains(out.Text, "b.txt") {
			t.Fatalf("encoded grep failed with escaping symlink: %s", out.Text)
		}
	}

	// Grep context must not emit phantom trailing empty line and must keep context on CRLF/long lines.
	longLine := "prefix-" + strings.Repeat("x", 260) + "-needle"
	_, ec2 := newFSEnv(t, map[string]string{"ctx.txt": "alpha\r\n" + longLine + "\r\n"})
	out := run(t, GrepTool{}, ec2, map[string]any{"pattern": "needle", "output_mode": "content", "context": 1})
	if out.IsError || !strings.Contains(out.Text, "ctx.txt:1:alpha") || strings.Contains(out.Text, "ctx.txt:3:") {
		t.Fatalf("unexpected context output: %s", out.Text)
	}

	// ListDir(depth>1) works inside AllowedReadRoots.
	skillRoot := t.TempDir()
	if err := os.MkdirAll(filepath.Join(skillRoot, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillRoot, "sub", "SKILL.md"), []byte("hi"), 0o600); err != nil {
		t.Fatal(err)
	}
	ec.AllowedReadRoots = []string{skillRoot}
	ldOut := run(t, ListDirTool{}, ec, map[string]any{"path": skillRoot, "depth": 2})
	if ldOut.IsError || !strings.Contains(ldOut.Text, "sub/SKILL.md") {
		t.Fatalf("ListDir depth=2 on AllowedReadRoots failed: %s", ldOut.Text)
	}

	// Non-bypass PowerShell/Exec review rejects # bypass and does not treat bare pwsh as cross-workspace.
	var permTitle string
	var permRaw []byte
	host := agent.NewLocalHostEnv(root, false, false)
	host.PermissionFn = func(_ context.Context, req acp.RequestPermissionParams) (acp.RequestPermissionResult, error) {
		permTitle = req.ToolCall.Title
		permRaw = req.ToolCall.RawInput
		return acp.SelectedPermissionResult("reject_once"), nil
	}
	ecRev := &ExecContext{Host: host, Mode: "auto", SensitiveFilePolicy: "block"}
	denied := reviewBashCommand(t.Context(), ecRev, commandInput{
		Command: "findstr.exe /V # .env",
		program: "findstr.exe",
		args:    []string{"/V", "#", ".env"},
	}, root)
	if denied == nil || !strings.Contains(denied.Text, ".env") {
		t.Fatalf("expected Exec sensitive-file block across #, got %+v", denied)
	}
	psDenied := reviewBashCommand(t.Context(), ecRev, commandInput{
		Command:   "pwsh.exe -NoProfile -NonInteractive -Command Write-Output 1",
		program:   `C:\Program Files\PowerShell\7\pwsh.exe`,
		script:    true,
		rawScript: "Write-Output 1",
	}, root)
	if psDenied == nil || strings.Contains(permTitle, "Cross-workspace") || bytes.Contains(permRaw, []byte(`"cross_workspace":true`)) {
		t.Fatalf("PowerShell falsely marked cross-workspace: title=%q raw=%s", permTitle, permRaw)
	}
}
