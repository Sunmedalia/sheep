package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExternalHooksPreservesSymlinkHandlesJSONCNullAndNoHTMLEscape(t *testing.T) {
	dir := t.TempDir()
	realPath := filepath.Join(dir, "real-settings.json")
	linkPath := filepath.Join(dir, "settings.json")

	// Start with a JSONC file containing comments, trailing comma, and a user command with &&.
	initial := `{
  // user comment
  "customCmd": "echo a && echo b",
  "hooks": {
    "Stop": [
      { "hooks": [{ "type": "command", "command": "echo done && true" }] },
    ],
  },
}
`
	if err := os.WriteFile(realPath, []byte(initial), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realPath, linkPath); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}

	res, err := InstallExternalHook("claude", linkPath, "/usr/local/bin/dodo", false)
	if err != nil {
		t.Fatalf("InstallExternalHook on JSONC symlink failed: %v", err)
	}
	if res.Added == 0 {
		t.Fatalf("expected hooks added, got %+v", res)
	}

	// Symlink must still be a symlink!
	info, err := os.Lstat(linkPath)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("InstallExternalHook clobbered symlink: mode=%v err=%v", info.Mode(), err)
	}

	// && must NOT be HTML-escaped to \u0026\u0026.
	data, err := os.ReadFile(realPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), `\u0026`) {
		t.Fatalf("JSON marshaling HTML-escaped && in hook file:\n%s", string(data))
	}
	if !strings.Contains(string(data), "echo a && echo b") {
		t.Fatalf("expected user command preserved:\n%s", string(data))
	}

	// Test JSON "null" file does not panic with nil map assignment.
	nullPath := filepath.Join(dir, "null-hooks.json")
	if err := os.WriteFile(nullPath, []byte("null\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := InstallExternalHook("claude", nullPath, "/usr/local/bin/dodo", false); err != nil {
		t.Fatalf("InstallExternalHook on null JSON failed: %v", err)
	}
	if _, err := InstallExternalHook("cursor", filepath.Join(dir, "cursor-null.json"), "/usr/local/bin/dodo", false); err != nil {
		t.Fatalf("cursor InstallExternalHook failed: %v", err)
	}
	agyNull := filepath.Join(dir, "agy-null.json")
	_ = os.WriteFile(agyNull, []byte("null\n"), 0o600)
	if _, err := InstallExternalHook("agy", agyNull, "/usr/local/bin/dodo", false); err != nil {
		t.Fatalf("agy InstallExternalHook on null JSON failed: %v", err)
	}
}
