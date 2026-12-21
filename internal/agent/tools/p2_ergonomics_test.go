package tools

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"dodo/internal/agent"
)

func makeTinyPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	img.Set(0, 0, color.RGBA{R: 255, G: 0, B: 0, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestReadToolWorkspaceImageAndOversizedText(t *testing.T) {
	root := t.TempDir()
	pngBytes := makeTinyPNG(t, 12, 8)
	if err := os.WriteFile(filepath.Join(root, "shot.png"), pngBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "fake.png"), []byte("not really a png"), 0o600); err != nil {
		t.Fatal(err)
	}
	bigFile := filepath.Join(root, "huge.log")
	f, err := os.Create(bigFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(16 * 1024 * 1024); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	_ = f.Close()

	ec := &ExecContext{Host: agent.NewLocalHostEnv(root, false, true), Mode: "auto", Reads: NewReadTracker()}

	out := run(t, ReadTool{}, ec, map[string]any{"file_path": "shot.png"})
	if out.IsError {
		t.Fatalf("expected PNG Read to succeed: %s", out.Text)
	}
	if !strings.Contains(out.Text, "image/png") || !strings.Contains(out.Text, "12x8") {
		t.Fatalf("expected MIME and dimensions in Read summary, got: %s", out.Text)
	}
	if len(out.Images) != 1 || out.Images[0].Type != "image" || out.Images[0].MimeType != "image/png" {
		t.Fatalf("expected 1 PNG image attachment, got: %+v", out.Images)
	}
	decoded, err := base64.StdEncoding.DecodeString(out.Images[0].Data)
	if err != nil || !bytes.Equal(decoded, pngBytes) {
		t.Fatalf("decoded image bytes mismatch: err=%v len=%d", err, len(decoded))
	}

	fake := run(t, ReadTool{}, ec, map[string]any{"file_path": "fake.png"})
	if !fake.IsError || !strings.Contains(fake.Text, "signature") {
		t.Fatalf("expected spoofed PNG to fail signature check, got: %+v", fake)
	}

	huge := run(t, ReadTool{}, ec, map[string]any{"file_path": "huge.log"})
	if !huge.IsError || !strings.Contains(strings.ToLower(huge.Text), "too large") && !strings.Contains(strings.ToLower(huge.Text), "limit") {
		t.Fatalf("expected huge text file to fail size guard, got: %+v", huge)
	}
}

func TestEditProgressiveMatchingAndClosestLineDiagnostics(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "app.go")
	initial := strings.Join([]string{
		"package main",
		"",
		"func greet(name string) string {",
		"\tif name == \"\" {  ",
		"\t\treturn \"hello\"",
		"\t}",
		"\treturn \"hi \" + name",
		"}",
		"",
		"func dup() {",
		"\tx := 1",
		"\tx := 1",
		"}",
		"",
	}, "\n")
	if err := os.WriteFile(path, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}
	ec := &ExecContext{Host: agent.NewLocalHostEnv(root, false, true), Mode: "auto", Reads: NewReadTracker()}
	_ = run(t, ReadTool{}, ec, map[string]any{"file_path": "app.go"})

	// 1. Pasted Read line-number prefixes should be stripped automatically.
	out := run(t, EditTool{}, ec, map[string]any{
		"file_path":  "app.go",
		"old_string": "     7\t\treturn \"hi \" + name",
		"new_string": "\treturn \"welcome \" + name",
	})
	if out.IsError || !strings.Contains(out.Text, "line-number") {
		t.Fatalf("expected Read line-number fallback to succeed with note, got err=%v text=%s", out.IsError, out.Text)
	}

	// 2. Trailing horizontal whitespace tolerance (unique match).
	out = run(t, EditTool{}, ec, map[string]any{
		"file_path":  "app.go",
		"old_string": "\tif name == \"\" {\n\t\treturn \"hello\"",
		"new_string": "\tif name == \"\" {\n\t\treturn \"hello world\"",
	})
	if out.IsError || !strings.Contains(out.Text, "trailing whitespace") {
		t.Fatalf("expected trailing-whitespace fallback to succeed, got err=%v text=%s", out.IsError, out.Text)
	}

	// 3. Uniform indentation shift tolerance (spaces instead of tab) must reindent new_string.
	out = run(t, EditTool{}, ec, map[string]any{
		"file_path":  "app.go",
		"old_string": "    if name == \"\" {\n        return \"hello world\"\n    }",
		"new_string": "    if name == \"\" {\n        return \"hey\"\n    }",
	})
	if out.IsError {
		// Note relative indent between "    " and "        " is 4 spaces whereas file uses "\t" -> "\t\t" (1 tab relative).
		// Test same relative indent with different common block prefix (e.g. 0 indent vs 1 tab).
		out = run(t, EditTool{}, ec, map[string]any{
			"file_path":  "app.go",
			"old_string": "if name == \"\" {\n\treturn \"hello world\"\n}",
			"new_string": "if name == \"\" {\n\treturn \"hey\"\n}",
		})
	}
	if out.IsError || !strings.Contains(out.Text, "indentation") {
		t.Fatalf("expected uniform indentation fallback to succeed, got err=%v text=%s", out.IsError, out.Text)
	}
	gotBytes, _ := os.ReadFile(path)
	if !strings.Contains(string(gotBytes), "\tif name == \"\" {\n\t\treturn \"hey\"\n\t}") {
		t.Fatalf("expected re-indented replacement to preserve tab indent, got:\n%s", string(gotBytes))
	}

	// 4. Ambiguous indentation match must fail safely without mutating the file.
	amb := run(t, EditTool{}, ec, map[string]any{
		"file_path":  "app.go",
		"old_string": "x := 1",
		"new_string": "x := 2",
	})
	if !amb.IsError || !strings.Contains(amb.Text, "matches 2 times") {
		t.Fatalf("expected ambiguous match rejection, got: %+v", amb)
	}

	// 5. Completely unmatched edit must report closest matching lines with line numbers.
	miss := run(t, EditTool{}, ec, map[string]any{
		"file_path":  "app.go",
		"old_string": "func greet(user string) string {\n\treturn \"welcome \" + user",
		"new_string": "func greet(user string) string {\n\treturn user",
	})
	if !miss.IsError || !strings.Contains(miss.Text, "Closest match around lines") || !strings.Contains(miss.Text, "func greet(name string)") {
		t.Fatalf("expected closest-match diagnostic with actual file lines, got:\n%s", miss.Text)
	}
}

func TestMultiEditReturnsEditedLineNumberSnippets(t *testing.T) {
	root := t.TempDir()
	lines := make([]string, 30)
	for i := range lines {
		lines[i] = "line"
	}
	lines[2] = "alpha := 1"
	lines[24] = "omega := 9"
	if err := os.WriteFile(filepath.Join(root, "multi.go"), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ec := &ExecContext{Host: agent.NewLocalHostEnv(root, false, true), Mode: "auto", Reads: NewReadTracker()}
	_ = run(t, ReadTool{}, ec, map[string]any{"file_path": "multi.go"})

	out := run(t, MultiEditTool{}, ec, map[string]any{
		"file_path": "multi.go",
		"edits": []map[string]any{
			{"old_string": "alpha := 1", "new_string": "alpha := 100"},
			{"old_string": "omega := 9", "new_string": "omega := 900"},
		},
	})
	if out.IsError {
		t.Fatalf("MultiEdit failed: %s", out.Text)
	}
	if !strings.Contains(out.Text, "3\talpha := 100") || !strings.Contains(out.Text, "25\tomega := 900") {
		t.Fatalf("expected MultiEdit output to echo line-numbered snippets for both edits, got:\n%s", out.Text)
	}
}

func TestGlobBraceExpansionAndAllowedReadRoots(t *testing.T) {
	ws := t.TempDir()
	extSkill := t.TempDir()
	outsideDenied := t.TempDir()

	for _, rel := range []string{"internal/a.go", "internal/b.md", "cmd/c.go", "cmd/d.txt"} {
		full := filepath.Join(ws, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("needle_in_ws\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	skillScript := filepath.Join(extSkill, "scripts", "helper.sh")
	if err := os.MkdirAll(filepath.Dir(skillScript), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(skillScript, []byte("#!/bin/sh\necho skill_marker_42\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outsideDenied, "secret.txt"), []byte("skill_marker_42\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	ec := &ExecContext{
		Host:             agent.NewLocalHostEnv(ws, false, true),
		Mode:             "auto",
		AllowedReadRoots: []string{extSkill},
	}

	// Multi-group brace expansion in Glob.
	out := run(t, GlobTool{}, ec, map[string]any{"pattern": "{internal,cmd}/*.{go,md}"})
	if out.IsError {
		t.Fatalf("Glob brace expansion failed: %s", out.Text)
	}
	for _, want := range []string{"internal/a.go", "internal/b.md", "cmd/c.go"} {
		if !strings.Contains(out.Text, want) {
			t.Fatalf("Glob missing %q in:\n%s", want, out.Text)
		}
	}
	if strings.Contains(out.Text, "cmd/d.txt") {
		t.Fatalf("Glob should not match cmd/d.txt:\n%s", out.Text)
	}

	// Glob inside AllowedReadRoots succeeds.
	extGlob := run(t, GlobTool{}, ec, map[string]any{"pattern": "**/*.sh", "path": extSkill})
	if extGlob.IsError || !strings.Contains(extGlob.Text, "helper.sh") {
		t.Fatalf("expected Glob in AllowedReadRoots to succeed, got err=%v text=%s", extGlob.IsError, extGlob.Text)
	}
	// Glob outside AllowedReadRoots is still denied.
	deniedGlob := run(t, GlobTool{}, ec, map[string]any{"pattern": "*", "path": outsideDenied})
	if !deniedGlob.IsError {
		t.Fatalf("expected Glob outside AllowedReadRoots to be denied, got: %s", deniedGlob.Text)
	}

	// Grep inside AllowedReadRoots (directory and single file) succeeds.
	extGrepDir := run(t, GrepTool{}, ec, map[string]any{"pattern": "skill_marker_42", "path": extSkill})
	if extGrepDir.IsError || !strings.Contains(extGrepDir.Text, "helper.sh") {
		t.Fatalf("expected Grep dir in AllowedReadRoots to succeed, got err=%v text=%s", extGrepDir.IsError, extGrepDir.Text)
	}
	extGrepFile := run(t, GrepTool{}, ec, map[string]any{"pattern": "skill_marker_42", "path": skillScript, "output_mode": "content"})
	if extGrepFile.IsError || !strings.Contains(extGrepFile.Text, "skill_marker_42") {
		t.Fatalf("expected Grep file in AllowedReadRoots to succeed, got err=%v text=%s", extGrepFile.IsError, extGrepFile.Text)
	}
	deniedGrep := run(t, GrepTool{}, ec, map[string]any{"pattern": "skill_marker_42", "path": outsideDenied})
	if !deniedGrep.IsError {
		t.Fatalf("expected Grep outside AllowedReadRoots to be denied, got: %s", deniedGrep.Text)
	}
}

func TestBashErgonomicsAndBackgroundProcessTools(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix bashisms test")
	}
	root := t.TempDir()
	scratch := t.TempDir()
	host := agent.NewLocalHostEnv(root, false, true)
	bg := agent.NewBackgroundProcessManager(host, scratch)
	defer bg.CloseAll()

	ec := &ExecContext{
		Host:       host,
		Mode:       "auto",
		ScratchDir: scratch,
		BgProcs:    bg,
	}

	// Bash supports [[ ]], pipefail, and non-interactive defaults.
	bashOut := run(t, BashTool{}, ec, map[string]any{
		"command": `set -o pipefail && if [[ "bash" == "bash" ]]; then printenv GIT_TERMINAL_PROMPT && printenv PAGER && printenv CI; fi`,
	})
	if bashOut.IsError || !strings.Contains(bashOut.Text, "0\ncat\ntrue") {
		t.Fatalf("expected bash with non-interactive env to succeed, got err=%v text=%s", bashOut.IsError, bashOut.Text)
	}

	// Start a background process, inspect list/status/logs, then stop it.
	rawStart, _ := json.Marshal(map[string]any{
		"command":    `echo BG_STARTED; sleep 30`,
		"background": true,
	})
	startOut := BashTool{}.Execute(context.Background(), ec, rawStart)
	if startOut.IsError {
		t.Fatalf("background Bash failed: %s", startOut.Text)
	}
	procID, _ := startOut.Metadata["processId"].(string)
	if procID == "" {
		t.Fatalf("expected processId in metadata, got %+v", startOut.Metadata)
	}
	if !strings.Contains(startOut.Text, "BG_STARTED") {
		// Check via logs in case startup output flushed right after probe window.
		logsOut := run(t, BashProcessTool{}, ec, map[string]any{"action": "logs", "process_id": procID})
		if logsOut.IsError || !strings.Contains(logsOut.Text, "BG_STARTED") {
			t.Fatalf("expected BG_STARTED in background logs, got: %s", logsOut.Text)
		}
	}

	listOut := run(t, BashProcessTool{}, ec, map[string]any{"action": "list"})
	if listOut.IsError || !strings.Contains(listOut.Text, procID) {
		t.Fatalf("expected %s in list output: %s", procID, listOut.Text)
	}

	stopOut := run(t, BashProcessTool{}, ec, map[string]any{"action": "stop", "process_id": procID})
	if stopOut.IsError {
		t.Fatalf("BashProcess stop failed: %s", stopOut.Text)
	}
	if running, _ := stopOut.Metadata["running"].(bool); running {
		t.Fatalf("expected stopped process running=false, got metadata=%+v", stopOut.Metadata)
	}
}

func TestEditFallbackPreservesTabularDataAndDeletion(t *testing.T) {
	for _, old := range []string{"12\tready", "123456\tready", "     2\tready"} {
		for _, all := range []bool{false, true} {
			if m := resolveEditMatch("3\tready\n", old, "12\tdone", all); m.matched {
				t.Errorf("unexpected rewrite of different row with %q: %+v", old, m)
			}
		}
	}
	if m := resolveEditMatch("one  \ntwo\n", "one\n", "", false); !m.matched || m.newActual != "" || m.endByte != 6 {
		t.Errorf("deletion left a blank line: %+v", m)
	}
	if m := resolveEditMatch("one  \ntwo\n", "one\n", "prefix ", false); !m.matched || m.newActual != "prefix " {
		t.Errorf("replacement gained an unwanted newline: %+v", m)
	}
}

func TestEditReindentRejectsOversizedExpansion(t *testing.T) {
	if _, ok := reindentReplacement(strings.Repeat("x\n", 2048), "", strings.Repeat(" ", 4096)); ok {
		t.Fatal("reindented replacement exceeds file limit")
	}
}
