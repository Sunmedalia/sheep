package harness

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"dodo/internal/agent"
	"dodo/internal/agent/tools"
)

func TestEncodedCheckpointRestart(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	host := agent.NewLocalHostEnv(root, false, true)
	path := filepath.Join(root, "中文.txt")
	original := []byte{255, 254, 65, 0, 13, 0, 10, 0, 66, 0, 10, 0}
	if err = os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	c, err := NewCheckpointStore(dir, root, "session")
	if err != nil {
		t.Fatal(err)
	}
	c.BeginTurn("turn", "edit", "parent")
	ec := &tools.ExecContext{Host: host, Mode: "auto", Reads: tools.NewReadTracker(), RecordWritten: c.RecordWritten}
	if out := (tools.ReadTool{}).Execute(t.Context(), ec, []byte(`{"file_path":"中文.txt"}`)); out.IsError {
		t.Fatal(out.Text)
	}
	if out := (tools.WriteTool{}).Execute(t.Context(), ec, []byte(`{"file_path":"中文.txt","content":"中文","encoding":"gbk","newline":"lf"}`)); out.IsError {
		t.Fatal(out.Text)
	}
	cp, err := c.CommitTurn()
	if err != nil {
		t.Fatal(err)
	}
	c, err = NewCheckpointStore(dir, root, "session")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = c.Rewind(t.Context(), host, cp.ID, "test", nil); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, original) {
		t.Fatalf("%x %v", got, err)
	}
}

func TestRewindDoubleCRLFFileAndSubagentDeniesSystemInfo(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	host := agent.NewLocalHostEnv(root, false, true)
	path := filepath.Join(root, "double.txt")
	original := []byte("foo\r\r\nbar\r\n")
	if err = os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := NewCheckpointStore(dir, root, "session")
	if err != nil {
		t.Fatal(err)
	}
	c.BeginTurn("turn", "edit", "parent")
	ec := &tools.ExecContext{Host: host, Mode: "auto", Reads: tools.NewReadTracker(), RecordWritten: c.RecordWritten}
	if out := (tools.ReadTool{}).Execute(t.Context(), ec, []byte(`{"file_path":"double.txt"}`)); out.IsError {
		t.Fatal(out.Text)
	}
	if out := (tools.WriteTool{}).Execute(t.Context(), ec, []byte(`{"file_path":"double.txt","content":"updated\n"}`)); out.IsError {
		t.Fatal(out.Text)
	}
	cp, err := c.CommitTurn()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = c.Rewind(t.Context(), host, cp.ID, "test", nil); err != nil {
		t.Fatalf("rewind double CRLF failed: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, original) {
		t.Fatalf("got %q want %q (%v)", got, original, err)
	}

	if !subagentDeniedTools["SystemInfo"] {
		t.Fatal("SystemInfo must be denied in subagents")
	}
}
