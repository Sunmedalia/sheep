package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dodo/internal/group"
)

func TestGroupTimelineRendersAttachmentChipsAndOverflow(t *testing.T) {
	a, scr, _, dir := newTestApp(t, 96, 22)
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.openGroupPane()
	p := a.mgr.ActiveWorkspace().ActivePane()
	v := a.groupView(p.ID)
	e, err := a.mgr.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}

	if _, err := e.PostMessage(group.PostInput{
		GroupRef: v.groupID,
		Body:     "look at @main.go:L1-L2 and @README.md:L5",
	}); err != nil {
		t.Fatal(err)
	}
	a.Draw()
	txt := screenText(scr)
	if !strings.Contains(txt, "@main.go:L1-L2") {
		t.Fatalf("expected @main.go:L1-L2 attachment chip in timeline:\n%s", txt)
	}
	if !strings.Contains(txt, "@README.md:L5") {
		t.Fatalf("expected @README.md:L5 attachment chip in timeline:\n%s", txt)
	}
}

func TestGroupTimelineAttachmentClickOpensPreviewAtStartLine(t *testing.T) {
	a, scr, _, dir := newTestApp(t, 100, 24)
	var sb strings.Builder
	for i := 1; i <= 40; i++ {
		fmt.Fprintf(&sb, "line %d content\n", i)
	}
	if err := os.WriteFile(filepath.Join(dir, "sample.go"), []byte(sb.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	a.openGroupPane()
	p := a.mgr.ActiveWorkspace().ActivePane()
	v := a.groupView(p.ID)
	e, err := a.mgr.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}

	if _, err := e.PostMessage(group.PostInput{
		GroupRef: v.groupID,
		Body:     "review @sample.go:L12-L18",
	}); err != nil {
		t.Fatal(err)
	}
	a.Draw()

	// Find the attachment chip row (the row below the message body containing only the chip).
	lines := strings.Split(screenText(scr), "\n")
	chipY := -1
	for y, line := range lines {
		if strings.Contains(line, "@sample.go:L12-L18") && !strings.Contains(line, "review") {
			chipY = y
			break
		}
	}
	if chipY < 0 {
		t.Fatalf("missing attachment chip row:\n%s", screenText(scr))
	}

	clickText(t, a, scr, chipY, "@sample.go:L12-L18")
	if a.focus != FocusFiles {
		t.Fatalf("expected focus to switch to FocusFiles, got %v (toast=%q)", a.focus, a.toast)
	}

	// Wait briefly for openFileAsync to finish and drain UI posts.
	deadline := time.Now().Add(3 * time.Second)
	var fv *filesPaneView
	fp := a.mgr.ActiveWorkspace().ActivePane()
	for time.Now().Before(deadline) {
		for draining := true; draining; {
			select {
			case fn := <-a.postCh:
				fn()
			default:
				draining = false
			}
		}
		if fp != nil {
			fv = a.filesView(fp.ID)
			if fv.openingPath == "" && fv.codeLine == 11 {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if fv == nil {
		t.Fatal("missing filesPaneView")
	}
	if fv.codeLine != 11 {
		t.Fatalf("expected codeLine=11 (0-based for L12), got %d (openingPath=%q toast=%q)", fv.codeLine, fv.openingPath, a.toast)
	}
	if fv.codeScroll != 8 {
		t.Fatalf("expected codeScroll=8 (targetLine-3), got %d", fv.codeScroll)
	}
	fc := paneFilesCtrl(a.mgr.ActiveWorkspace(), fp)
	if snap := fc.Snapshot(); snap.RelPath != "sample.go" || snap.LoadErr != "" {
		t.Fatalf("unexpected files snapshot: %+v", snap)
	}
}

func TestGroupTimelineAttachmentClickMissingAndUnsafeToast(t *testing.T) {
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}

	a, scr, _, dir := newTestApp(t, 110, 24)
	if err := os.Symlink(outsideFile, filepath.Join(dir, "esc.txt")); err != nil {
		t.Fatal(err)
	}
	a.openGroupPane()
	p := a.mgr.ActiveWorkspace().ActivePane()
	v := a.groupView(p.ID)
	e, err := a.mgr.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}

	if _, err := e.PostMessage(group.PostInput{
		GroupRef: v.groupID,
		Body:     "check @missing.go:L3 @../secret.txt @esc.txt",
	}); err != nil {
		t.Fatal(err)
	}
	a.Draw()

	lines := strings.Split(screenText(scr), "\n")
	chipY := -1
	for y, line := range lines {
		if strings.Contains(line, "@missing.go:L3") && !strings.Contains(line, "check") {
			chipY = y
			break
		}
	}
	if chipY < 0 {
		t.Fatalf("missing attachment chip row:\n%s", screenText(scr))
	}

	clickText(t, a, scr, chipY, "@missing.go:L3")
	if !strings.Contains(a.toast, "File not found") {
		t.Fatalf("expected File not found toast, got %q", a.toast)
	}
	if a.focus == FocusFiles {
		t.Fatal("missing file click must not switch to FocusFiles")
	}

	clickText(t, a, scr, chipY, "@../secret.txt")
	if !strings.Contains(a.toast, "Invalid file reference") {
		t.Fatalf("expected Invalid file reference toast for traversal, got %q", a.toast)
	}
	if a.focus == FocusFiles {
		t.Fatal("traversal click must not switch to FocusFiles")
	}

	clickText(t, a, scr, chipY, "@esc.txt")
	if !strings.Contains(a.toast, "Invalid file reference") {
		t.Fatalf("expected Invalid file reference toast for symlink escape, got %q", a.toast)
	}
	if a.focus == FocusFiles {
		t.Fatal("symlink escape click must not switch to FocusFiles")
	}
}
