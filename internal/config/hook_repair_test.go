package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestRepairExternalHookBinaries(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX executable fixture")
	}
	home, root := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", home)
	exe := filepath.Join(home, "dodo")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if bin, ok := ResolveDodoBinary(""); !ok || bin != "dodo" {
		t.Fatalf("default = %q, %v", bin, ok)
	}
	if bin, ok := ResolveDodoBinary(exe); !ok || bin != exe {
		t.Fatalf("explicit = %q, %v", bin, ok)
	}
	old := filepath.Join(home, "old version", "dodo")
	paths := map[string]string{}
	for _, project := range []bool{false, true} {
		for _, agent := range HookableHarnessIDs() {
			path, err := ExternalHookSettingsPath(agent, project, root, home)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := InstallExternalHook(agent, path, old, false); err != nil {
				t.Fatal(err)
			}
			paths[path] = agent
		}
	}
	if err := RepairExternalHookBinaries(root); err != nil {
		t.Fatal(err)
	}
	for path, agent := range paths {
		insp := InspectExternalHook(agent, path)
		if !insp.Installed || insp.NeedsRepair || len(insp.Commands) == 0 {
			t.Fatalf("%s: %+v", path, insp)
		}
		data, err := os.ReadFile(path)
		if err != nil || strings.Contains(string(data), "old version") {
			t.Fatalf("stale path in %s: %v", path, err)
		}
		next, err := repairHookData(path, agent, "dodo", data)
		if err != nil || next != nil {
			t.Fatalf("second repair changed %s: %v", path, err)
		}
	}
}

func TestRepairHookOnlyReplacesBrokenStandaloneCommands(t *testing.T) {
	old := filepath.Join(t.TempDir(), "old dodo")
	live, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	broken := DodoHookCommand(old, "claude")
	keep := []string{broken + " && echo custom", DodoHookCommand(live, "claude"), DodoHookCommand(old, "gemini"), "wrapper hook emit --agent claude"}
	items := []any{map[string]any{"command": broken + " --no-inbox"}}
	for _, cmd := range keep {
		items = append(items, map[string]any{"command": cmd})
	}
	data, err := marshalHookJSON(map[string]any{"other": true, "hooks": map[string]any{"Stop": items}})
	if err != nil {
		t.Fatal(err)
	}
	next, err := repairHookData("settings.json", "claude", "dodo", data)
	if err != nil {
		t.Fatal(err)
	}
	root, err := unmarshalHookJSONObject("settings.json", next)
	if err != nil {
		t.Fatal(err)
	}
	events := root["hooks"].(map[string]any)
	got := events["Stop"].([]any)
	if root["other"] != true || len(events) != 1 || len(got) != len(items) {
		t.Fatalf("unexpected settings: %s", next)
	}
	for i, want := range append([]string{"dodo hook emit --agent claude --no-inbox"}, keep...) {
		if got[i].(map[string]any)["command"] != want {
			t.Errorf("command %d = %v, want %q", i, got[i], want)
		}
	}
}

func TestRepairPreservesHookCommentsAndUnrelatedCommands(t *testing.T) {
	old := DodoHookCommand(filepath.Join(t.TempDir(), "missing"), "claude")
	quoted, _ := json.Marshal(old)
	data := `{"hooks":{"Stop":[/* keep */{"hooks":[{"command":` + string(quoted) + `,},null,]},]}, "other":{"command":` + string(quoted) + `}}`
	got, err := repairHookData("settings.json", "claude", "dodo", []byte(data))
	want := strings.Replace(data, string(quoted), `"dodo hook emit --agent claude"`, 1)
	if err != nil || string(got) != want {
		t.Fatalf("repair = %s, %v; want %s", got, err, want)
	}
}
