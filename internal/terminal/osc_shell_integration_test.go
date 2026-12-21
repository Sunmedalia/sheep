package terminal

import (
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestPrepareShellIntegrationZeroConfig(t *testing.T) {
	// zsh: preserves original ZDOTDIR and writes shim files
	args, env := prepareShellIntegration("/bin/zsh", nil, []string{"ZDOTDIR=/custom/zdot"}, true)
	if len(args) != 0 {
		t.Fatalf("zsh should not alter args, got %v", args)
	}
	zdot, ok := envLookup(env, "ZDOTDIR")
	if !ok || !strings.HasSuffix(zdot, filepath.Join("zsh")) {
		t.Fatalf("expected shim ZDOTDIR, got %q", zdot)
	}
	if orig, _ := envLookup(env, "DODO_ORIG_ZDOTDIR"); orig != "/custom/zdot" {
		t.Fatalf("expected DODO_ORIG_ZDOTDIR=/custom/zdot, got %q", orig)
	}
	if _, err := os.Stat(filepath.Join(zdot, ".zshrc")); err != nil {
		t.Fatalf("expected .zshrc shim on disk: %v", err)
	}

	// zsh non-interactive -c must skip injection
	args, env = prepareShellIntegration("/bin/zsh", []string{"-c", "echo hi"}, []string{"ZDOTDIR=/orig"}, true)
	if z, _ := envLookup(env, "ZDOTDIR"); z != "/orig" {
		t.Fatalf("non-interactive zsh -c must not override ZDOTDIR, got %q", z)
	}

	// bash login shell: converts -l into DODO_BASH_LOGIN=1 + --rcfile
	args, env = prepareShellIntegration("/bin/bash", []string{"-l"}, nil, true)
	if len(args) < 2 || args[0] != "--rcfile" || !strings.HasSuffix(args[1], "dodo.bashrc") {
		t.Fatalf("expected bash --rcfile shim, got %v", args)
	}
	if loginFlag, _ := envLookup(env, "DODO_BASH_LOGIN"); loginFlag != "1" {
		t.Fatalf("expected DODO_BASH_LOGIN=1, got %q", loginFlag)
	}

	// bash positional script argument must skip injection
	args, env = prepareShellIntegration("/bin/bash", []string{"script.sh"}, nil, true)
	if len(args) != 1 || args[0] != "script.sh" {
		t.Fatalf("bash positional script arg must skip injection, got args=%v", args)
	}
	if _, ok := envLookup(env, "DODO_SHELL_INTEGRATION_DIR"); ok {
		t.Fatalf("bash positional script arg must not set DODO_SHELL_INTEGRATION_DIR")
	}

	// fish: prepends vendor_conf.d root to XDG_DATA_DIRS
	args, env = prepareShellIntegration("/opt/homebrew/bin/fish", nil, []string{"XDG_DATA_DIRS=/usr/share"}, true)
	if len(args) != 0 {
		t.Fatalf("fish should not alter args, got %v", args)
	}
	xdg, _ := envLookup(env, "XDG_DATA_DIRS")
	parts := strings.Split(xdg, string(os.PathListSeparator))
	if len(parts) < 2 || parts[1] != "/usr/share" {
		t.Fatalf("expected fish XDG_DATA_DIRS prepended, got %q", xdg)
	}
	if _, err := os.Stat(filepath.Join(parts[0], "fish", "vendor_conf.d", "dodo-shell-integration.fish")); err != nil {
		t.Fatalf("expected fish vendor_conf.d script: %v", err)
	}

	// pwsh: injects -NoLogo -NoProfile -NoExit -File (so $PROFILE runs once)
	args, _ = prepareShellIntegration("pwsh", nil, nil, true)
	if len(args) < 5 || args[1] != "-NoProfile" || args[3] != "-File" || !strings.HasSuffix(args[4], "dodo-init.ps1") {
		t.Fatalf("expected pwsh -NoLogo -NoProfile -NoExit -File init, got %v", args)
	}

	// zsh .zshenv shim must preserve XDG ZDOTDIR set by user's ~/.zshenv
	zshenvBytes, err := os.ReadFile(filepath.Join(zdot, ".zshenv"))
	if err != nil {
		t.Fatalf("read .zshenv shim: %v", err)
	}
	if !strings.Contains(string(zshenvBytes), `DODO_ORIG_ZDOTDIR="${ZDOTDIR}"`) {
		t.Fatalf("zsh .zshenv shim missing XDG ZDOTDIR preservation:\n%s", string(zshenvBytes))
	}

	// Opt-out via env var or disabled flag
	_, env = prepareShellIntegration("/bin/zsh", nil, []string{"DODO_SHELL_INTEGRATION=0", "ZDOTDIR=/keep"}, true)
	if z, _ := envLookup(env, "ZDOTDIR"); z != "/keep" {
		t.Fatalf("DODO_SHELL_INTEGRATION=0 must disable injection, got ZDOTDIR=%q", z)
	}
	_, env = prepareShellIntegration("/bin/zsh", nil, []string{"ZDOTDIR=/keep"}, false)
	if z, _ := envLookup(env, "ZDOTDIR"); z != "/keep" {
		t.Fatalf("enabled=false must disable injection, got ZDOTDIR=%q", z)
	}
}

func TestModernOSC9_99_777_8AndPromptRows(t *testing.T) {
	sess := newTestVTOnlySession(80, 24)
	var gotProgress []ProgressInfo
	var gotNotifs []Notification
	sess.onProgress = func(p ProgressInfo) { gotProgress = append(gotProgress, p) }
	sess.onNotification = func(n Notification) { gotNotifs = append(gotNotifs, n) }

	// OSC 9;4 progress normal (65%), indeterminate (3), hidden (0)
	sess.Feed([]byte("\x1b]9;4;1;65\x1b\\\x1b]9;4;3\x1b\\\x1b]9;4;0\x1b\\"))
	if len(gotProgress) != 3 || gotProgress[0] != (ProgressInfo{State: ProgressNormal, Percent: 65}) ||
		gotProgress[1].State != ProgressIndeterminate || gotProgress[2].State != ProgressHidden {
		t.Fatalf("unexpected OSC 9;4 progress sequence: %+v", gotProgress)
	}
	if FormatOSC9Progress(ProgressInfo{State: ProgressNormal, Percent: 42}) != "\x1b]9;4;1;42\x1b\\" {
		t.Fatalf("unexpected formatted OSC 9;4: %q", FormatOSC9Progress(ProgressInfo{State: ProgressNormal, Percent: 42}))
	}

	// OSC 9 iTerm2 notification + OSC 777 notification
	sess.Feed([]byte("\x1b]9;Build finished\x07\x1b]777;notify;Cargo;Tests passed\x1b\\"))
	// OSC 99 Kitty multi-chunk notification (title + base64 body)
	b64Body := base64.StdEncoding.EncodeToString([]byte("All 42 checks green"))
	sess.Feed([]byte("\x1b]99;i=job1:d=0:p=title:u=2;CI Pipeline\x1b\\"))
	sess.Feed([]byte("\x1b]99;i=job1:d=1:p=body:e=1;" + b64Body + "\x1b\\"))
	// Non-notification Kitty OSC 99 parts (close, icon, query) must NOT emit garbled notifications.
	sess.Feed([]byte("\x1b]99;i=job2:p=close;\x1b\\\x1b]99;i=job3:p=icon;base64data\x1b\\\x1b]99;i=job4:p=?;\x1b\\"))
	// Trailing d=1 on an ignored part (e.g. p=icon) must flush the already-accumulated title.
	sess.Feed([]byte("\x1b]99;i=job5:d=0:p=title;IconTail\x1b\\\x1b]99;i=job5:d=1:p=icon;ignored\x1b\\"))

	if len(gotNotifs) != 4 {
		t.Fatalf("expected 4 notifications (osc9, osc777, osc99, osc99-tail-flush), got %+v", gotNotifs)
	}
	if gotNotifs[3].Source != "osc99" || gotNotifs[3].Title != "IconTail" || gotNotifs[3].Body != "" {
		t.Fatalf("unexpected trailing-part-flushed osc99 notification: %+v", gotNotifs[3])
	}
	if gotNotifs[0].Source != "osc9" || gotNotifs[0].Body != "Build finished" {
		t.Fatalf("unexpected osc9 notification: %+v", gotNotifs[0])
	}
	if gotNotifs[1].Source != "osc777" || gotNotifs[1].Title != "Cargo" || gotNotifs[1].Body != "Tests passed" {
		t.Fatalf("unexpected osc777 notification: %+v", gotNotifs[1])
	}
	if gotNotifs[2].Source != "osc99" || gotNotifs[2].Title != "CI Pipeline" || gotNotifs[2].Body != "All 42 checks green" || gotNotifs[2].Urgency != 2 {
		t.Fatalf("unexpected osc99 notification: %+v", gotNotifs[2])
	}

	// OSC 8 hyperlink + ParseOSC8ID
	if id := ParseOSC8ID("foo=1:id=link-42:bar=2"); id != "link-42" {
		t.Fatalf("ParseOSC8ID mismatch: %q", id)
	}
	sess.Feed([]byte("\x1b]8;id=doc1;https://example.com/docs\x1b\\Docs\x1b]8;;\x1b\\\r\n"))
	cell := sess.VT.CellAt(0, 0)
	if cell == nil || cell.Link.URL != "https://example.com/docs" {
		t.Fatalf("expected OSC 8 hyperlink on cell (0,0), got %+v", cell)
	}

	// OSC 133;A prompt row markers
	sess.Feed([]byte("\x1b]133;A\x1b\\prompt1\r\nline1\r\n\x1b]133;A\x1b\\prompt2\r\n"))
	rows := sess.PromptRows()
	if len(rows) < 2 || rows[1] <= rows[0] {
		t.Fatalf("expected >=2 ascending prompt rows, got %v", rows)
	}
}

func TestShellIntegrationRejectsSymlinksAndScopesFallbackByUID(t *testing.T) {
	if runtime.GOOS != "windows" {
		fb := shellIntegrationFallbackBase()
		wantSuffix := fmt.Sprintf("dodo-%d", os.Getuid())
		if !strings.HasSuffix(fb, wantSuffix) {
			t.Fatalf("fallback dir %q must include UID suffix %q", fb, wantSuffix)
		}
	}

	// 1. Symlink at appBase must fail-closed.
	tmp := t.TempDir()
	decoy := filepath.Join(tmp, "decoy")
	if err := os.MkdirAll(decoy, 0o700); err != nil {
		t.Fatal(err)
	}
	symBase := filepath.Join(tmp, "dodo-link")
	if err := os.Symlink(decoy, symBase); err != nil {
		t.Skipf("symlink unsupported in test environment: %v", err)
	}
	if _, err := ensureShellIntegrationDirAt(symBase); err == nil {
		t.Fatal("expected symlinked shell integration base dir to fail-closed")
	}

	// 2. Clean base succeeds and writes 0600 files; replacing .zshrc with a symlink fails closed.
	goodBase := filepath.Join(tmp, "dodo-good")
	root, err := ensureShellIntegrationDirAt(goodBase)
	if err != nil {
		t.Fatalf("ensureShellIntegrationDirAt clean base failed: %v", err)
	}
	zshrc := filepath.Join(root, "zsh", ".zshrc")
	if err := os.Remove(zshrc); err != nil {
		t.Fatal(err)
	}
	evil := filepath.Join(tmp, "evil.zsh")
	if err := os.WriteFile(evil, []byte("echo pwned\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(evil, zshrc); err != nil {
		t.Fatal(err)
	}
	if _, err := ensureShellIntegrationDirAt(goodBase); err == nil {
		t.Fatal("expected symlinked .zshrc file to fail-closed")
	}
}
