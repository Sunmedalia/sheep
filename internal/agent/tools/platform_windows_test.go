package tools

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWindowsToolActivationAndPermissions(t *testing.T) {
	r := DefaultRegistry()
	RegisterWindowsTools(r)
	if !r.IsDeferred("Exec") {
		t.Fatal("eager tool")
	}
	info, _ := r.Get("SystemInfo")
	_, ec := newFSEnv(t, nil)
	if out := run(t, info, ec, nil); out.IsError || !strings.Contains(out.Text, "Windows") {
		t.Fatal(out.Text)
	}
	for _, name := range []string{"ReadMany", "FileInfo", "PowerShell", "Exec"} {
		tool, ok := r.Get(name)
		if !ok || r.IsDeferred(name) || !json.Valid(tool.Schema()) {
			t.Fatal(name)
		}
		if !tool.ReadOnly() && AllowedInMode(tool, "plan", false) {
			t.Fatal("execution in plan mode")
		}
	}
	ec.Mode = "ask"
	if !run(t, ExecTool{}, ec, map[string]any{"program": "where.exe", "args": []string{"cmd.exe"}}).IsError {
		t.Fatal("execution in ask mode")
	}
}

func TestWindowsLiteralArgs(t *testing.T) {
	if len(os.Args) > 2 && os.Args[2] == "--" {
		data, _ := json.Marshal(os.Args[3:])
		fmt.Println(string(data))
		return
	}
	_, ec := newFSEnv(t, nil)
	ec.BypassPermissions = true // the test executable lives outside the temporary workspace
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"中文 空格", "a&b", "%TEMP%", `a"b`, "", `尾部 \\`}
	want, _ := json.Marshal(args)
	out := run(t, ExecTool{}, ec, map[string]any{"program": exe, "args": append([]string{"-test.run=^TestWindowsLiteralArgs$", "--"}, args...)})
	if out.IsError || !strings.Contains(out.Text, string(want)) {
		t.Fatal(out.Text)
	}
	out = run(t, PowerShellTool{}, ec, map[string]any{"script": "Write-Output ('中文' + (1+1))"})
	if out.IsError || !strings.Contains(out.Text, "中文2") {
		t.Fatal(out.Text)
	}
}

func TestWindowsPathAndSharingViolation(t *testing.T) {
	root, ec := newFSEnv(t, map[string]string{"目录/文件.txt": "before"})
	for _, name := range []string{`C:relative`, `\\.\NUL`, `\\?\C:\x`, `\\attacker.com\share\file`, `//attacker.com/share/file`, `file:stream`, `dir\CON.txt`, `dir\con .log`, `NUL.data`, `com1.log`, `Lpt9.bak`} {
		if _, _, err := ec.Host.PathGuard().ResolveWriteExternal(t.Context(), root, name); err == nil {
			t.Fatal(name)
		}
		if _, _, err := ec.Host.PathGuard().ResolveReadExternal(t.Context(), root, name); err == nil {
			t.Fatal("read allowed: " + name)
		}
	}
	for _, name := range []string{".env.example", "config.txt", "console.log", "COM10.txt"} {
		if _, err := ec.Host.PathGuard().ResolveWrite(t.Context(), root, name); err != nil {
			t.Fatal(err)
		}
	}
	const name = `目录\文件.txt`
	if out := run(t, ReadTool{}, ec, map[string]any{"file_path": name}); out.IsError {
		t.Fatal(out.Text)
	}
	p, err := windows.UTF16PtrFromString(filepath.Join(root, name))
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	out := run(t, EditTool{}, ec, map[string]any{"file_path": name, "old_string": "before", "new_string": "after"})
	if !out.IsError || (!strings.Contains(out.Text, "FILE_LOCKED") && !strings.Contains(out.Text, "ACCESS_DENIED")) {
		t.Fatal(out.Text)
	}
	long := strings.Repeat("长路径123456789/", 25) + "file.txt"
	if out := run(t, WriteTool{}, ec, map[string]any{"file_path": long, "content": "中文"}); out.IsError {
		t.Fatal(out.Text)
	}
}
