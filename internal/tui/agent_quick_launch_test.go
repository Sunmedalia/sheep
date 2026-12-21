package tui

import (
	"os"
	"strings"
	"testing"
	"time"

	"dodo/internal/config"
	"dodo/internal/core"
)

func TestHookedAgentPickers(t *testing.T) {
	a, _, _, root := newTestApp(t, 120, 40)
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	a.harnessDetectFn = func(o config.HarnessDetectOptions) []config.ExternalHarnessStatus {
		if o.ProjectDir != root {
			t.Fatalf("root %q", o.ProjectDir)
		}
		return []config.ExternalHarnessStatus{
			{ID: "pi", Name: "pi", Hooked: true, BinaryPath: path},
			{ID: "codex", Name: "codex", Hooked: o.Project, BinaryPath: path},
			{ID: "other", Name: "Other", BinaryPath: path},
			{ID: "missing", Name: "Missing", Hooked: true},
		}
	}
	anchor := core.Rect{X: 20, Y: 2, W: 3, H: 1}
	for i, open := range []func(){func() { a.openNewTabDropdown(anchor) }, func() { a.openSplitDropdown(core.SplitHorizontal, anchor) }, func() { a.openSplitDropdown(core.SplitVertical, anchor) }} {
		_, before := a.mgr.WorkspaceTabs()
		open()
		items := a.modal.Items
		if len(items) != 9 || items[5].Label != "Group" || items[6].Label != "dodo" || items[7].Label != "pi" || items[8].Label != "codex" {
			t.Fatalf("picker %d: %+v", i, items)
		}
		for _, item := range items[6:] {
			if item.Badge != "" {
				t.Fatalf("picker %d: unexpected badge for %s: %q", i, item.Label, item.Badge)
			}
		}
		a.modal = nil
		items[7].Action()
		_, after := a.mgr.WorkspaceTabs()
		if (i == 0) != (len(before) != len(after)) {
			t.Fatalf("tab %d -> %d for picker %d", len(before), len(after), i)
		}
		p := a.mgr.ActiveWorkspace().ActivePane()
		if p.Kind != core.PaneTerminal || p.ActiveTerminal().Title != "pi" {
			t.Fatalf("wrong launch %v", p.Kind)
		}
	}
}

func TestCodexDetectedRunningHeader(t *testing.T) {
	a, s, _, _ := newTestApp(t, 130, 40)
	p, err := a.mgr.SplitActive(core.SplitHorizontal, core.PaneTerminal)
	if err != nil {
		t.Fatal(err)
	}
	p.SetDetectedAgent(&core.DetectedTerminalAgent{Agent: "codex", AgentName: "codex", CommandActive: true, Running: true})
	check := func(want string) {
		t.Helper()
		a.Draw()
		header := screenRegionText(s, p.Rect.X, p.Rect.Y, p.Rect.W, 1)
		if !strings.Contains(header, want) {
			t.Fatalf("want %s in %q", want, header)
		}
	}
	check("Running")
	p.SetDetectedAgent(&core.DetectedTerminalAgent{Agent: "codex", CommandActive: true, CompletedAt: time.Now()})
	check("Done")
	if state, _, _, _ := paneLiveState(p); state != "completed" {
		t.Fatalf("attention state %s", state)
	}
	p.SetExternalAgent(&core.ExternalAgentStatus{Agent: "codex", State: "permission"})
	check("Approval")
}

func TestTokenSpeedFooter(t *testing.T) {
	a, s, _, _ := newTestApp(t, 100, 30)
	p := a.mgr.ActiveWorkspace().ActivePane()
	snap := core.AgentSnapshot{IsNative: true, Mode: "auto", Model: "test", OutputTokensPerSecond: 32.25, SpeedEstimated: true}
	for _, w := range []int{46, 90} {
		for _, enabled := range []bool{false, true} {
			a.cfg.NativeAgent.UI.ShowTokenSpeed = &enabled
			s.Clear()
			footer := agentFooterHeight(w, 20)
			a.drawAgentComposer(core.Rect{Y: 12, W: w, H: 2 + footer}, p.ID, p.Agent, snap, a.agentView(p.ID), true, 0, footer)
			txt := screenText(s)
			if enabled {
				const speed = "~32.2 tok/s"
				if row := screenRegionText(s, w-1-len(speed), 12+footer+1, len(speed), 1); strings.TrimSuffix(row, "\n") != speed {
					t.Fatalf("speed at right edge = %q", row)
				}
			}
			if strings.Contains(txt, "~32.2 tok/s") != enabled || !strings.Contains(txt, "auto") {
				t.Fatal(txt)
			}
		}
	}
}
