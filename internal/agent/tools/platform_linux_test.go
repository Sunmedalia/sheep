//go:build linux

package tools

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
)

func TestLinuxToolActivationAndPermissions(t *testing.T) {
	r := DefaultRegistry()
	RegisterLinuxTools(r)
	if !r.IsDeferred("Exec") || !r.IsDeferred("ReadMany") || !r.IsDeferred("FileInfo") {
		t.Fatal("expected ReadMany, FileInfo, Exec to be deferred before SystemInfo")
	}
	before := r.StableSpecs(true)
	info, ok := r.Get("SystemInfo")
	if !ok {
		t.Fatal("missing SystemInfo")
	}
	_, ec := newFSEnv(t, nil)
	if out := run(t, info, ec, nil); out.IsError || !strings.Contains(out.Text, "Shell:") || !strings.Contains(out.Text, "Sandbox:") {
		t.Fatal(out.Text)
	}
	for _, name := range []string{"ReadMany", "FileInfo", "Exec"} {
		tool, ok := r.Get(name)
		if !ok || r.IsDeferred(name) || !json.Valid(tool.Schema()) {
			t.Fatalf("tool %s not properly activated", name)
		}
		if !tool.ReadOnly() && AllowedInMode(tool, "plan", false) {
			t.Fatalf("mutating tool %s allowed in plan mode", name)
		}
	}
	after := r.StableSpecs(true)
	if len(after) != len(before)+3 {
		t.Fatalf("expected 3 deferred schemas appended, before=%d after=%d", len(before), len(after))
	}
	for i := range before {
		if after[i].Name != before[i].Name {
			t.Fatalf("StableSpecs prefix shifted at %d: %s -> %s", i, before[i].Name, after[i].Name)
		}
	}
	ec.Mode = "ask"
	if !run(t, ExecTool{}, ec, map[string]any{"program": "uname", "args": []string{"-a"}}).IsError {
		t.Fatal("Exec allowed in ask mode")
	}
}

func TestLinuxExecLiteralArgs(t *testing.T) {
	if len(os.Args) > 2 && os.Args[2] == "--" {
		data, _ := json.Marshal(os.Args[3:])
		fmt.Println(string(data))
		return
	}
	_, ec := newFSEnv(t, nil)
	ec.BypassPermissions = true // test binary lives outside temp workspace
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"中文 空格", "$HOME", "a;b|c", `a"b`, "it's", "", `tail\\`}
	want, _ := json.Marshal(args)
	out := run(t, ExecTool{}, ec, map[string]any{
		"program": exe,
		"args":    append([]string{"-test.run=^TestLinuxExecLiteralArgs$", "--"}, args...),
	})
	if out.IsError || !strings.Contains(out.Text, string(want)) {
		t.Fatal(out.Text)
	}
}
