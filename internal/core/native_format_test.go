package core

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dodo/internal/agent"
	"dodo/internal/agent/tools"
	"dodo/internal/workspace"
)

func TestNativeReviewRejectLegacyText(t *testing.T) {
	for _, tc := range []struct {
		name  string
		steps []string
	}{
		{"edit", []string{`{"file_path":"legacy.txt","old_string":"原始","new_string":"修改"}`}},
		{"encoding only", []string{`{"file_path":"legacy.txt","content":"原始\n文本\n","encoding":"utf8","newline":"lf"}`}},
		{"conversion then edit", []string{`{"file_path":"legacy.txt","content":"修改\n文本\n","encoding":"utf8","newline":"lf"}`, `{"file_path":"legacy.txt","old_string":"修改","new_string":"再次修改"}`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(root, "legacy.txt")
			f := workspace.TextFormat{Encoding: "gbk", Newline: "crlf"}
			before, err := f.Encode("", "原始\n文本\n")
			if err != nil {
				t.Fatal(err)
			}
			if err = os.WriteFile(path, before, 0600); err != nil {
				t.Fatal(err)
			}
			local := agent.NewLocalHostEnv(root, false, true)
			rc := NewReviewController(root, local.Backend(), nil)
			host := &nativeHostBridge{LocalHostEnv: local, ctrl: &AgentController{review: rc}}
			ec := &tools.ExecContext{Host: host, Mode: "auto", Reads: tools.NewReadTracker(), BypassPermissions: true}
			if out := (tools.ReadTool{}).Execute(t.Context(), ec, []byte(`{"file_path":"legacy.txt","encoding":"gbk"}`)); out.IsError {
				t.Fatal(out.Text)
			}
			for _, step := range tc.steps {
				var tool tools.Tool = tools.EditTool{}
				if strings.Contains(step, `"content"`) {
					tool = tools.WriteTool{}
				}
				if out := tool.Execute(t.Context(), ec, []byte(step)); out.IsError {
					t.Fatal(out.Text)
				}
			}
			if rc.Summary().PendingFiles != 1 {
				t.Fatal("missing pending change")
			}
			if err = rc.RejectFileByPath(path, 0); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(got, before) {
				t.Fatalf("reject: %x %v", got, err)
			}
			if rc.Summary().PendingFiles != 0 {
				t.Fatal("rejection left pending change")
			}
			if w := rc.readWorking(path); w.err != nil || w.text != "原始\n文本\n" {
				t.Fatalf("encoding after rejection: %+v", w)
			}
		})
	}
}

func TestNativeReviewDoubleCRLFAndSymlinkedGBKAndRevertClearsFormatOnly(t *testing.T) {
	realParent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	realRoot := filepath.Join(realParent, "real")
	if err := os.MkdirAll(realRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	symRoot := filepath.Join(realParent, "sym")
	if err := os.Symlink(realRoot, symRoot); err != nil {
		t.Skip(err)
	}

	// 1. \r\r\n Reject works without ErrFileChanged when \r\n survives inside the file.
	doublePath := filepath.Join(realRoot, "double.txt")
	doubleOrig := []byte("foo\r\r\nbar\r\n")
	if err := os.WriteFile(doublePath, doubleOrig, 0o600); err != nil {
		t.Fatal(err)
	}
	local := agent.NewLocalHostEnv(symRoot, false, true)
	rc := NewReviewController(symRoot, local.Backend(), nil)
	host := &nativeHostBridge{LocalHostEnv: local, ctrl: &AgentController{review: rc}}
	ec := &tools.ExecContext{Host: host, Mode: "auto", Reads: tools.NewReadTracker(), BypassPermissions: true}
	if out := (tools.ReadTool{}).Execute(t.Context(), ec, []byte(`{"file_path":"double.txt"}`)); out.IsError {
		t.Fatal(out.Text)
	}
	if out := (tools.EditTool{}).Execute(t.Context(), ec, []byte(`{"file_path":"double.txt","old_string":"bar","new_string":"baz"}`)); out.IsError {
		t.Fatal(out.Text)
	}
	if err := rc.RejectFileByPath(doublePath, 0); err != nil {
		t.Fatalf("reject double CRLF failed: %v", err)
	}
	if got, err := os.ReadFile(doublePath); err != nil || !bytes.Equal(got, doubleOrig) {
		t.Fatalf("got %q want %q (%v)", got, doubleOrig, err)
	}

	// 2. Symlinked root encoding hint matches + external revert clears formatOnly.
	gbkPath := filepath.Join(realRoot, "gbk.txt")
	gbkOrig, err := (workspace.TextFormat{Encoding: "gbk", Newline: "crlf"}).Encode("", "中文\n")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(gbkPath, gbkOrig, 0o600); err != nil {
		t.Fatal(err)
	}
	if out := (tools.ReadTool{}).Execute(t.Context(), ec, []byte(`{"file_path":"gbk.txt","encoding":"gbk"}`)); out.IsError {
		t.Fatal(out.Text)
	}
	if out := (tools.WriteTool{}).Execute(t.Context(), ec, []byte(`{"file_path":"gbk.txt","content":"中文\n","encoding":"gbk","newline":"lf"}`)); out.IsError {
		t.Fatal(out.Text)
	}
	if rc.Summary().PendingFiles != 1 {
		t.Fatalf("expected formatOnly pending file, got %+v", rc.Summary())
	}
	if w := rc.readWorking(filepath.Join(symRoot, "gbk.txt")); w.err != nil || w.text != "中文\n" {
		t.Fatalf("symlinked readWorking failed: %+v", w)
	}
	if err := os.WriteFile(gbkPath, gbkOrig, 0o600); err != nil {
		t.Fatal(err)
	}
	f := rc.session.FileByPath(gbkPath)
	if f == nil {
		t.Fatal("missing review file")
	}
	rc.mu.Lock()
	w := rc.readWorking(gbkPath)
	f.Recompute(w.text, w.exists)
	f.SyncWorkingHash(w.hash)
	rc.session.PruneClean()
	rc.mu.Unlock()
	if rc.Summary().PendingFiles != 0 {
		t.Fatalf("expected external revert to clear formatOnly, got %+v", rc.Summary())
	}

	// 3. Cached "utf8" hint falls back to UTF-16 BOM, and rebuild=true ignores stale r.encodings.
	utf16Path := filepath.Join(realRoot, "switch.txt")
	utf16Bytes, err := (workspace.TextFormat{Encoding: "utf16le", BOM: true, Newline: "lf"}).Encode("", "hello\n")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(utf16Path, utf16Bytes, 0o600); err != nil {
		t.Fatal(err)
	}
	rc.encodings.Store(encKey(utf16Path), "utf8")
	if w := rc.readWorking(utf16Path); w.err != nil || w.text != "hello\n" {
		t.Fatalf("expected UTF-16 BOM fallback when hint was utf8, got %+v", w)
	}
	if w := rc.readWorkingWithHint(gbkPath, false); w.err == nil {
		t.Fatalf("expected rebuild=true (useHint=false) to ignore stale GBK hint, got %+v", w)
	}
}
