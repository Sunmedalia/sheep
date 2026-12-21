package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"dodo/internal/acp"
	"dodo/internal/agent"
	"dodo/internal/search"
)

func TestLinuxSystemInfoFormattingAndExecQuoting(t *testing.T) {
	osRelease := "# comment\nNAME=\"Ubuntu\"\nVERSION_ID=\"24.04\"\nPRETTY_NAME=\"Ubuntu 24.04.1 LTS\"\n"
	if got := parseOSReleasePrettyName(osRelease); got != "Ubuntu 24.04.1 LTS" {
		t.Fatalf("parseOSReleasePrettyName = %q", got)
	}
	if got := parseOSReleasePrettyName("NAME=Alpine\nVERSION_ID=3.20\n"); got != "Alpine 3.20" {
		t.Fatalf("fallback parseOSReleasePrettyName = %q", got)
	}
	if got := detectLinuxEnvTag(true, false, "Linux version 6.6.0-microsoft-standard-WSL2"); got != "docker,wsl" {
		t.Fatalf("detectLinuxEnvTag = %q", got)
	}
	if got := detectLinuxEnvTag(false, true, "Linux version 6.8.0"); got != "container" {
		t.Fatalf("detectLinuxEnvTag = %q", got)
	}

	info := formatLinuxSystemInfo(linuxSystemInfoData{
		Distro:    "Ubuntu 24.04.1 LTS",
		Kernel:    "6.8.0-45-generic",
		Arch:      "amd64",
		CPUs:      8,
		EnvTag:    "docker",
		Shell:     "/bin/bash",
		Sandbox:   "bwrap active (/usr/bin/bwrap)",
		ToolPaths: []namedToolPath{{Name: "go", Path: "/usr/local/go/bin/go"}, {Name: "rg", Path: "/usr/bin/rg"}},
	})
	for _, want := range []string{"Ubuntu 24.04.1 LTS", "kernel 6.8.0-45-generic", "8 CPUs", "env=docker", "Shell: /bin/bash", "Sandbox: bwrap active", "go=/usr/local/go/bin/go", "Loaded schemas: ReadMany, FileInfo, Exec"} {
		if !strings.Contains(info, want) {
			t.Fatalf("missing %q in:\n%s", want, info)
		}
	}

	display := FormatExecDisplayCommand("rg", []string{"-n", "foo bar", "$HOME", "it's", ""})
	if display != `rg -n 'foo bar' '$HOME' 'it'\''s' ''` {
		t.Fatalf("FormatExecDisplayCommand = %q", display)
	}
}

func TestCollapseCarriageReturnsAndCompactCommandHeader(t *testing.T) {
	raw := "Downloading...\n  10% [##      ]\r  50% [####    ]\r 100% [########]\r\nDone!\n"
	got := collapseCarriageReturns(raw)
	want := "Downloading...\n 100% [########]\nDone!\n"
	if got != want {
		t.Fatalf("collapseCarriageReturns = %q, want %q", got, want)
	}
	if unchanged := collapseCarriageReturns("plain\noutput\n"); unchanged != "plain\noutput\n" {
		t.Fatalf("unexpected change: %q", unchanged)
	}

	short := "go test ./internal/agent"
	if compactCommandHeader(short) != short {
		t.Fatalf("short command mutated: %q", compactCommandHeader(short))
	}
	multi := "set -euo pipefail\necho step 1\necho step 2\necho step 3\n"
	if h := compactCommandHeader(multi); h != "set -euo pipefail ... (4 lines)" {
		t.Fatalf("compactCommandHeader(multi) = %q", h)
	}
	long := strings.Repeat("x", 200)
	if h := compactCommandHeader(long); len(h) > 140 || !strings.HasSuffix(h, "...") {
		t.Fatalf("compactCommandHeader(long) = %q (len %d)", h, len(h))
	}
}

func TestExtractOmittedSignalLinesDualEndAndLinuxToolchains(t *testing.T) {
	var b strings.Builder
	for i := 1; i <= 25; i++ {
		b.WriteString("error[E0308]: mismatched types in item ")
		b.WriteString(strings.Repeat("a", i))
		b.WriteByte('\n')
	}
	b.WriteString("normal info line\n")
	b.WriteString("ld: undefined reference to `ssl_init'\n")
	b.WriteString("make: *** [Makefile:42: all] Error 2\n")
	b.WriteString("ModuleNotFoundError: No module named 'yaml'\n")

	out := extractOmittedSignalLines(b.String(), 100, 18, 3072)
	if !strings.Contains(out, "L100: error[E0308]: mismatched types in item a") {
		t.Fatalf("missing opening signal line:\n%s", out)
	}
	for _, want := range []string{"undefined reference", "make: ***", "ModuleNotFoundError"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing tail Linux signal %q:\n%s", want, out)
		}
	}
}

func TestGrepAndReadSpillFileWorkflow(t *testing.T) {
	_, ec := newFSEnv(t, map[string]string{"main.go": "package main\n"})
	scratch := t.TempDir()
	ec.ScratchDir = scratch

	spillPath := filepath.Join(scratch, "cmd-raw-1.txt")
	var content strings.Builder
	for i := 1; i <= 200; i++ {
		content.WriteString("ok step\n")
	}
	content.WriteString("context before failure\n")
	content.WriteString("FAIL: TestLinuxPipeline (0.04s)\n")
	content.WriteString("context after failure\n")
	if err := os.WriteFile(spillPath, []byte(content.String()), 0o600); err != nil {
		t.Fatal(err)
	}

	// Grep on spill file defaults to content mode and supports context lines.
	out := run(t, GrepTool{}, ec, map[string]any{
		"path":    spillPath,
		"pattern": "FAIL: TestLinuxPipeline",
		"context": 1,
	})
	if out.IsError || !strings.Contains(out.Text, "cmd-raw-1.txt:202:FAIL: TestLinuxPipeline") ||
		!strings.Contains(out.Text, "context before failure") || !strings.Contains(out.Text, "context after failure") {
		t.Fatalf("unexpected spill Grep output: %+v", out)
	}

	// Read on spill file supports around+context.
	readOut := run(t, ReadTool{}, ec, map[string]any{
		"file_path": spillPath,
		"around":    "FAIL: TestLinuxPipeline",
		"context":   1,
	})
	if readOut.IsError || !strings.Contains(readOut.Text, "202\tFAIL: TestLinuxPipeline") ||
		!strings.Contains(readOut.Text, "201\tcontext before failure") {
		t.Fatalf("unexpected spill Read around output: %+v", readOut)
	}

	// Large >4MiB spill file streams via largePage without error.
	bigSpill := filepath.Join(scratch, "cmd-big.txt")
	bigLine := strings.Repeat("x", 100) + "\n"
	nLines := acp.MaxReadFileBytes/len(bigLine) + 50
	if err := os.WriteFile(bigSpill, []byte(strings.Repeat(bigLine, nLines)), 0o600); err != nil {
		t.Fatal(err)
	}
	bigRead := run(t, ReadTool{}, ec, map[string]any{"file_path": bigSpill, "offset": 500, "limit": 2})
	if bigRead.IsError || !strings.Contains(bigRead.Text, "500\t") {
		t.Fatalf("expected streaming large spill read, got: %+v", bigRead)
	}

	// Path outside scratchDir is still strictly denied by Grep.
	outside := filepath.Join(t.TempDir(), "secret.txt")
	_ = os.WriteFile(outside, []byte("SECRET_OUTSIDE\n"), 0o600)
	denied := run(t, GrepTool{}, ec, map[string]any{"path": outside, "pattern": "SECRET_OUTSIDE"})
	if !denied.IsError || !strings.Contains(denied.Text, "denied") {
		t.Fatalf("expected outside non-spill file denied, got: %+v", denied)
	}
}

func TestGrepFixedStringsExcludeGlobAndCountFastPath(t *testing.T) {
	_, ec := newFSEnv(t, map[string]string{
		"src/app.go":      "func run() { x := items[0].call(a+b) }\n// items[0].call(a+b)\n",
		"src/app_test.go": "func TestRun() { _ = items[0].call(a+b) }\n",
		"src/other.go":    "package src\n",
	})

	// fixed_strings avoids regex syntax errors/escaping for literal brackets and '+'.
	out := run(t, GrepTool{}, ec, map[string]any{
		"pattern":       "items[0].call(a+b)",
		"fixed_strings": true,
		"exclude_glob":  "*_test.go",
		"output_mode":   "content",
	})
	if out.IsError || !strings.Contains(out.Text, "src/app.go:1:") || strings.Contains(out.Text, "app_test.go") {
		t.Fatalf("unexpected fixed_strings/exclude_glob output: %+v", out)
	}

	// count mode accurately aggregates per-file matches.
	cnt := run(t, GrepTool{}, ec, map[string]any{
		"pattern":       "items[0].call(a+b)",
		"fixed_strings": true,
		"output_mode":   "count",
	})
	if cnt.IsError || !strings.Contains(cnt.Text, "src/app.go:2") || !strings.Contains(cnt.Text, "src/app_test.go:1") {
		t.Fatalf("unexpected count output: %+v", cnt)
	}
}

func TestGlobStaticPrefixNarrowingSemantics(t *testing.T) {
	_, ec := newFSEnv(t, map[string]string{
		"internal/agent/a.go":        "package agent\n",
		"internal/agent/nested/b.go": "package nested\n",
		"other/c.go":                 "package other\n",
	})
	if got := extractStaticGlobDirPrefix("internal/agent/**/*.go"); got != "internal/agent" {
		t.Fatalf("extractStaticGlobDirPrefix = %q", got)
	}
	if got := extractStaticGlobDirPrefix("*.go"); got != "" {
		t.Fatalf("expected empty prefix for *.go, got %q", got)
	}
	if got := extractStaticGlobDirPrefix("{src,pkg}/*.go"); got != "" {
		t.Fatalf("expected empty prefix for brace start, got %q", got)
	}

	// Direct-child pattern must NOT match nested subdirectory even after scanDir narrowing.
	direct := run(t, GlobTool{}, ec, map[string]any{"pattern": "internal/agent/*.go"})
	if direct.IsError || direct.Text != "internal/agent/a.go" {
		t.Fatalf("direct glob = %+v", direct)
	}
	recursive := run(t, GlobTool{}, ec, map[string]any{"pattern": "internal/agent/**/*.go"})
	if recursive.IsError || !strings.Contains(recursive.Text, "internal/agent/a.go") || !strings.Contains(recursive.Text, "internal/agent/nested/b.go") || strings.Contains(recursive.Text, "other/c.go") {
		t.Fatalf("recursive glob = %+v", recursive)
	}
}

func TestListDirPrunesNoiseDirsAtDepthGreaterThanOne(t *testing.T) {
	_, ec := newFSEnv(t, map[string]string{
		"src/main.go":                  "package main\n",
		"node_modules/pkg/index.js":    "module.exports = {}\n",
		"apps/web/node_modules/pkg.js": "module.exports = {}\n",
		".git/objects/ab/123456":       "blob",
		"vendor/lib/lib.go":            "package lib\n",
		"__pycache__/mod.pyc":          "pyc",
	})

	out := run(t, ListDirTool{}, ec, map[string]any{"depth": 3})
	if out.IsError {
		t.Fatalf("ListDir failed: %+v", out)
	}
	// Top-level entries remain visible with pruned annotations, while noise directories are NOT expanded.
	for _, want := range []string{"src/\n", "src/main.go\n", "node_modules/ (pruned;", ".git/ (pruned;", "vendor/ (pruned;"} {
		if !strings.Contains(out.Text, want) {
			t.Fatalf("expected %q in ListDir output:\n%s", want, out.Text)
		}
	}
	for _, unwanted := range []string{"node_modules/pkg", ".git/objects", "vendor/lib", "__pycache__/mod.pyc"} {
		if strings.Contains(out.Text, unwanted) {
			t.Fatalf("expected pruned entry %q omitted from ListDir(depth=3):\n%s", unwanted, out.Text)
		}
	}
	subOut := run(t, ListDirTool{}, ec, map[string]any{"path": "apps/web", "depth": 3})
	if subOut.IsError || !strings.Contains(subOut.Text, `path="apps/web/node_modules"`) {
		t.Fatalf("expected prefixed pruned hint in subdir ListDir, got: %+v", subOut)
	}
}

func TestUnixFileInfoModeExecAndSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix file mode/symlink test")
	}
	root, ec := newFSEnv(t, map[string]string{"run.sh": "#!/bin/sh\necho hi\n"})
	scriptPath := filepath.Join(root, "run.sh")
	if err := os.Chmod(scriptPath, 0o755); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(root, "run-link.sh")
	if err := os.Symlink("run.sh", linkPath); err != nil {
		t.Fatal(err)
	}

	info := run(t, FileInfoTool{}, ec, map[string]any{"file_path": "run.sh"})
	if info.IsError || !strings.Contains(info.Text, "mode=0755") || !strings.Contains(info.Text, "exec=true") || !strings.Contains(info.Text, "sha256=") {
		t.Fatalf("unexpected FileInfo for executable: %+v", info)
	}

	linkInfo := run(t, FileInfoTool{}, ec, map[string]any{"file_path": "run-link.sh"})
	if linkInfo.IsError || !strings.Contains(linkInfo.Text, "symlink->run.sh") {
		t.Fatalf("unexpected FileInfo for symlink: %+v", linkInfo)
	}

	// Still must NOT grant edit/write credit.
	if out := run(t, WriteTool{}, ec, map[string]any{"file_path": "run.sh", "content": "x"}); !out.IsError {
		t.Fatal("FileInfo unexpectedly granted write credit")
	}
}

func TestGrepSchemaValidJSON(t *testing.T) {
	if !json.Valid((GrepTool{}).Schema()) {
		t.Fatal("Grep schema is invalid JSON")
	}
}

func TestGlobSymlinkPrefixExcludeDirAndLargeSpillSanitize(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix symlink test")
	}
	root, ec := newFSEnv(t, map[string]string{
		"real/pkg/hit.go":   "package pkg\n",
		"vendor/dep/dep.go": "package dep\n",
		"src/keep.go":       "package src\n",
	})
	if err := os.Symlink(filepath.Join(root, "real"), filepath.Join(root, "linked")); err != nil {
		t.Fatal(err)
	}
	globOut := run(t, GlobTool{}, ec, map[string]any{"pattern": "linked/pkg/*.go"})
	if globOut.IsError || !strings.Contains(globOut.Text, "hit.go") {
		t.Fatalf("symlinked glob prefix failed: %+v", globOut)
	}

	if !matchesExcludeGlob("vendor/", "vendor/dep/dep.go", filepath.Join(root, "vendor/dep/dep.go")) {
		t.Fatal("exclude_glob with trailing slash should match nested files")
	}
	if !matchesExcludeGlob("src/*/gen/", "src/foo/gen/a.go", filepath.Join(root, "src/foo/gen/a.go")) {
		t.Fatal("exclude_glob with wildcard directory and trailing slash should match nested files")
	}

	// Large >4 MiB spill file with invalid UTF-8 and NUL must page cleanly via Read and Grep (including remote hosts).
	scratch := t.TempDir()
	ec.ScratchDir = scratch
	spillPath := filepath.Join(scratch, "huge-spill.log")
	payload := append(bytes.Repeat([]byte("ok line\n"), (acp.MaxReadFileBytes/8)+16), []byte("bad\xff\x00tail\n")...)
	if err := os.WriteFile(spillPath, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	totalLines := bytes.Count(payload, []byte("\n"))
	readOut := run(t, ReadTool{}, ec, map[string]any{"file_path": spillPath, "offset": totalLines, "limit": 5})
	if readOut.IsError || !strings.Contains(readOut.Text, "bad\uFFFD\uFFFDtail") {
		t.Fatalf("large spill read failed: %+v", readOut)
	}
	grepOut := run(t, GrepTool{}, ec, map[string]any{"pattern": "bad", "path": spillPath})
	if grepOut.IsError || !strings.Contains(grepOut.Text, "bad\uFFFD\uFFFDtail") {
		t.Fatalf("spill grep failed or did not sanitize NUL/UTF-8: %+v", grepOut)
	}
	hits, _, err := grepSingleFile(context.Background(), remoteFlagHost{ec.Host}, spillPath, "bad", search.Options{}, 10, true)
	if err != nil || len(hits) != 1 {
		t.Fatalf("remote-host local spill grep = (%v, %v)", hits, err)
	}
}

type remoteFlagHost struct{ agent.HostEnv }

func (remoteFlagHost) IsRemote() bool { return true }
