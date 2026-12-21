package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v3"
	"github.com/gdamore/tcell/v3/vt"

	"dodo/internal/agent/harness"
	"dodo/internal/agent/llm"
	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/daemon"
	"dodo/internal/group"
	"dodo/internal/inbox"
	"dodo/internal/terminal"
)

func colorHex(c tcell.Color, fallback tcell.Color) string {
	if c == tcell.ColorDefault {
		c = fallback
	}
	r, g, b := c.RGB()
	return fmt.Sprintf("#%02x%02x%02x", r, g, b)
}

func svgEscapeText(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case ' ':
			b.WriteString("&#160;")
		default:
			b.WriteString(html.EscapeString(string(r)))
		}
	}
	return b.String()
}

func exportScreenToSVG(scr tcell.Screen, defaultBG, defaultFG tcell.Color) string {
	w, h := scr.Size()
	const (
		pad   = 12
		cellW = 9
		cellH = 20
	)
	svgW := pad*2 + w*cellW
	svgH := pad*2 + h*cellH
	baseBG := colorHex(defaultBG, tcell.NewRGBColor(0x17, 0x19, 0x1c))

	var b strings.Builder
	fmt.Fprintf(&b, "<svg xmlns='http://www.w3.org/2000/svg' width='%d' height='%d' viewBox='0 0 %d %d'>", svgW, svgH, svgW, svgH)
	fmt.Fprintf(&b, "<rect width='100%%' height='100%%' fill='%s'/>", baseBG)

	type cell struct {
		str   string
		fg    string
		bg    string
		bold  bool
		width int
	}
	grid := make([][]cell, h)
	for y := 0; y < h; y++ {
		row := make([]cell, w)
		for x := 0; x < w; x++ {
			str, st, width := scr.Get(x, y)
			fgC := st.GetForeground()
			bgC := st.GetBackground()
			if st.HasReverse() {
				fgC, bgC = bgC, fgC
			}
			row[x] = cell{
				str:   str,
				fg:    colorHex(fgC, defaultFG),
				bg:    colorHex(bgC, defaultBG),
				bold:  st.HasBold(),
				width: width,
			}
		}
		grid[y] = row
	}

	// Horizontally merged background rects per row (skip default base BG).
	for y := 0; y < h; y++ {
		x := 0
		for x < w {
			bg := grid[y][x].bg
			if bg == baseBG {
				x++
				continue
			}
			start := x
			x++
			for x < w && grid[y][x].bg == bg {
				x++
			}
			fmt.Fprintf(&b, "<rect x='%d' y='%d' width='%d' height='%d' fill='%s'/>",
				pad+start*cellW, pad+y*cellH, (x-start)*cellW, cellH, bg)
		}
	}

	b.WriteString("<g xml:space='preserve' font-family='Menlo,monospace' font-size='14.95'>")
	for y := 0; y < h; y++ {
		baseline := pad + y*cellH + 15
		x := 0
		for x < w {
			c := grid[y][x]
			cw := c.width
			if cw <= 0 {
				x++
				continue
			}
			ch := c.str
			if ch == "" {
				ch = " "
			}
			// Skip pure space runs (already handled by background rects).
			if ch == " " {
				x += cw
				continue
			}
			startX := x
			fg := c.fg
			bold := c.bold
			var run strings.Builder
			run.WriteString(ch)
			span := cw
			x += cw
			for x < w {
				nc := grid[y][x]
				nw := nc.width
				if nw <= 0 {
					break
				}
				nch := nc.str
				if nch == "" {
					nch = " "
				}
				if nc.fg != fg || nc.bold != bold {
					break
				}
				// Merge a single intervening space inside a styled run, otherwise stop.
				if nch == " " {
					// Peek next cell to avoid trailing spaces inflating SVG.
					if x+nw < w {
						next := grid[y][x+nw]
						if next.width > 0 && next.str != "" && next.str != " " && next.fg == fg && next.bold == bold {
							run.WriteString(nch)
							span += nw
							x += nw
							continue
						}
					}
					break
				}
				run.WriteString(nch)
				span += nw
				x += nw
			}
			weight := "400"
			if bold {
				weight = "700"
			}
			fmt.Fprintf(&b, "<text x='%d' y='%d' font-weight='%s' fill='%s' data-width='%d'>%s</text>",
				pad+startX*cellW, baseline, weight, fg, span*cellW, svgEscapeText(run.String()))
		}
	}
	b.WriteString("</g></svg>")
	return b.String()
}

type shotTermBackend struct {
	*nopTermBackend
	agent string
	name  string
	pgid  int
}

func (b *shotTermBackend) Inspect(_, _ string) (terminal.Inspection, bool) {
	if b.agent == "" {
		return terminal.Inspection{}, false
	}
	return terminal.Inspection{
		Agent:          b.agent,
		AgentName:      b.name,
		ForegroundPGID: b.pgid,
	}, true
}

func seedDemoTerminal(t *testing.T, p *core.Pane, title string, cols, rows int, content string) *terminal.Session {
	t.Helper()
	var be terminal.Backend = newNopTermBackend()
	switch title {
	case "claude":
		be = &shotTermBackend{nopTermBackend: newNopTermBackend(), agent: "claude", name: "Claude Code", pgid: 4242}
	case "codex":
		be = &shotTermBackend{nopTermBackend: newNopTermBackend(), agent: "codex", name: "Codex", pgid: 4343}
	}
	sess, err := terminal.StartBackendWithOptions(be, terminal.StartOptions{
		Width:  cols,
		Height: rows,
	})
	if err != nil {
		t.Fatalf("StartBackendWithOptions: %v", err)
	}
	t.Cleanup(func() { sess.Close() })
	_, _ = sess.VT.Write([]byte(content))
	p.Terms = []*core.TerminalTab{{Title: title, Session: sess}}
	p.ActiveTab = 0
	p.CustomTitle = title
	return sess
}

func seedDemoAgentSession(t *testing.T, a *App, root string) {
	t.Helper()
	const sessionID = "demo-shot"
	store, err := harness.OpenSessionStore("", root, sessionID)
	if err != nil {
		t.Fatalf("OpenSessionStore: %v", err)
	}
	t.Cleanup(func() { _ = harness.DeleteSession("", root, sessionID, "") })

	uMsg := llm.Message{
		Role: llm.RoleUser,
		Parts: []llm.ContentPart{
			{Type: "text", Text: "Refine the sidebar layout with unified views and a grouped Menu."},
		},
	}
	aMsg1 := llm.Message{
		Role: llm.RoleAssistant,
		Parts: []llm.ContentPart{
			{Type: "tool_use", ToolCallID: "tc1", ToolName: "Read", Input: json.RawMessage(`{"file_path":"internal/tui/chrome.go"}`)},
		},
	}
	tMsg1 := llm.Message{
		Role: llm.RoleTool,
		Parts: []llm.ContentPart{
			{Type: "tool_result", ToolCallID: "tc1", ToolName: "Read", Text: "795\tfunc (a *App) drawSidebar() {\n796\t    // ...\n797\t}"},
		},
	}
	replyText := "The sidebar now unifies Spaces, Agents, and Groups with live badges and a grouped bottom Menu.\n\n" +
		"### What changed\n\n" +
		"- Added three-view tab header with attention badges.\n" +
		"- Grouped Menu into Panes, Create, and Workbench.\n" +
		"- Kept scroll position anchored on mouse wheel.\n\n" +
		"```go\nif compact {\n    drawHeaderMenu(r)\n}\n```\n\n" +
		"Resize from **136 cols** to **90 cols** to test narrow mode."
	aMsg2 := llm.Message{
		Role: llm.RoleAssistant,
		Parts: []llm.ContentPart{
			{Type: "text", Text: replyText},
		},
	}
	usage := &llm.Usage{
		InputTokens:     31200,
		CacheReadTokens: 31000,
		OutputTokens:    640,
	}
	now := time.Date(2026, 4, 20, 14, 30, 0, 0, time.Local)
	n1, err := store.Append(harness.SessionNode{Kind: harness.NodeMessage, Timestamp: now, Message: &uMsg})
	if err != nil {
		t.Fatal(err)
	}
	n2, err := store.Append(harness.SessionNode{Kind: harness.NodeMessage, ParentID: n1.ID, Timestamp: now.Add(2 * time.Second), Message: &aMsg1})
	if err != nil {
		t.Fatal(err)
	}
	n3, err := store.Append(harness.SessionNode{Kind: harness.NodeMessage, ParentID: n2.ID, Timestamp: now.Add(4 * time.Second), Message: &tMsg1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Append(harness.SessionNode{
		Kind:      harness.NodeMessage,
		ParentID:  n3.ID,
		Timestamp: now.Add(9 * time.Second),
		Provider:  "anthropic",
		Model:     "claude-sonnet-4-5",
		Message:   &aMsg2,
		Usage:     usage,
	}); err != nil {
		t.Fatal(err)
	}

	ap := a.mgr.FocusKind(core.PaneAgent)
	if ap == nil {
		t.Fatal("expected agent pane")
	}
	ctrl := ap.Agent
	if ctrl == nil {
		t.Fatal("expected agent controller")
	}
	if err := ctrl.ResumeSession(sessionID); err != nil {
		t.Fatalf("ResumeSession: %v", err)
	}
}

func attachDemoProjects(a *App, root string) {
	a.daemon = &daemon.Server{}
	a.mirror = newMirrorScreen()
	a.mirror.clients = []*attachedClient{{id: 1, projectSwitch: true}}
	a.activeClientID = 1
	a.projects.rows = []daemon.Project{
		{
			Root:   filepath.Join(filepath.Dir(root), "dodo"),
			Socket: "cur",
			Status: daemon.WelcomeResponse{ProtocolVersion: daemon.ProtocolVersion, ProjectSwitch: true},
		},
		{
			Root:   filepath.Join(filepath.Dir(root), "api-gateway"),
			Socket: "api",
			Status: daemon.WelcomeResponse{ProtocolVersion: daemon.ProtocolVersion, ProjectSwitch: true, PendingPermissions: 1, ActiveAgents: 1},
		},
	}
}

func sendHook(t *testing.T, mgr *core.WorkspaceManager, req daemon.MuxHookRequest) {
	t.Helper()
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.HandleControlRPC(context.Background(), daemon.ActionMuxHook, raw); err != nil {
		t.Fatalf("ActionMuxHook(%s): %v", req.Event, err)
	}
}

func newShotApp(t *testing.T) (*App, tcell.Screen, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("APPDATA", home)
	t.Setenv("DODO_SHOT_FAKE_KEY", "sk-demo-shot")

	root := filepath.Join(t.TempDir(), "dodo")
	if err := os.MkdirAll(root, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n\nfunc main() {\n\tprintln(\"hi\")\n}\n"), 0644); err != nil {
		t.Fatal(err)
	}

	mt := vt.NewMockTerm(vt.MockOptSize{X: 136, Y: 32})
	scr, err := tcell.NewTerminfoScreenFromTty(mt)
	if err != nil {
		t.Fatal(err)
	}
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { scr.Fini() })

	cfg := config.Default()
	cfg.NativeAgent.Providers = map[string]config.LLMProviderConfig{
		"anthropic": {
			Kind:          "anthropic",
			Name:          "Anthropic",
			BaseURL:       "https://api.anthropic.com",
			APIKeyEnv:     "DODO_SHOT_FAKE_KEY",
			ContextWindow: 200000,
			Models: []config.ModelConfig{
				{ID: "claude-sonnet-4-5", Name: "claude-sonnet-4-5", ContextWindow: 200000},
			},
		},
	}
	cfg.NativeAgent.DefaultProvider = "anthropic"
	cfg.NativeAgent.DefaultModel = "claude-sonnet-4-5"

	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        root,
		Config:      cfg,
		SkipTermPTY: true,
	})
	t.Cleanup(func() { mgr.Close() })

	a := New(AppOptions{
		Manager: mgr,
		Config:  cfg,
		Screen:  scr,
		Version: "0.1.11",
	})
	t.Cleanup(func() { a.Close() })
	a.ascii = false
	a.SetTheme("dodo-dark", false)
	a.Draw()
	return a, scr, root
}

func setupWorkbenchScene(t *testing.T) (*App, tcell.Screen, string, *core.Workspace, *core.Pane) {
	t.Helper()
	a, scr, root := newShotApp(t)
	ws1 := a.mgr.ActiveWorkspace()
	ws1.Branch = "main"
	a.mgr.RenameWorkspaceTab("Development")
	tab1ID := ws1.WorkspaceTab.ID

	seedDemoAgentSession(t, a, root)

	// Split horizontally and add a codex terminal pane running tests.
	tp, err := a.mgr.SplitActive(core.SplitHorizontal, core.PaneTerminal)
	if err != nil {
		t.Fatalf("SplitActive: %v", err)
	}
	codexOut := "\x1b[1mCodex\x1b[0m   ~/dodo\r\n\r\n" +
		"\x1b[36m›\x1b[0m Verify sidebar layout & menu tests.\r\n\r\n" +
		"I'll run the sidebar and menu suites.\r\n\r\n" +
		"\x1b[33m$\x1b[0m go test ./internal/tui -run TestSidebar\r\n" +
		"\x1b[32mok\x1b[0m  dodo/internal/tui   1.14s\r\n\r\n" +
		"\x1b[33m$\x1b[0m go test -race ./internal/tui -run TestUnifiedMenu\r\n" +
		"\x1b[32mok\x1b[0m  dodo/internal/tui   0.92s\r\n\r\n" +
		"\x1b[33m$\x1b[0m go vet ./...\r\n" +
		"\x1b[36m●\x1b[0m Running static checks…\r\n"
	seedDemoTerminal(t, tp, "codex", 54, 26, codexOut)
	sendHook(t, a.mgr, daemon.MuxHookRequest{
		Target:  tp.ScopeRef(ws1.ID),
		Agent:   "codex",
		Event:   "PreToolUse",
		Tool:    "Test",
		Message: "go vet ./...",
	})

	// Second tab: Review (Diff pane so Agents view has no duplicate idle dodo card)
	a.newWorkspaceTabWithKind(core.PaneDiff)
	a.mgr.RenameWorkspaceTab("Review")
	a.mgr.SwitchWorkspaceTab(ws1.ID, tab1ID)

	// Second workspace: fix-auth
	ws2, _ := a.mgr.CreateSharedWorkspace("fix-auth", core.PaneTerminal)
	ws2.Branch = "fix-auth"
	a.mgr.SwitchWorkspaceByID(ws1.ID)
	a.mgr.FocusKind(core.PaneAgent)

	// Expand ws1 and Tab 1 in Spaces tree.
	a.sidebarOpen = true
	a.sidebarManual = true
	a.sidebarWidth = 28
	a.sidebarMode = sidebarSpaces
	a.sidebarExpanded[ws1.ID] = true
	a.sidebarTabExpanded[sidebarTabKey{wsID: ws1.ID, tabID: tab1ID}] = true
	attachDemoProjects(a, root)
	// Align project row root with current workspace root so it resolves as current.
	a.projects.rows[0].Root = root
	a.Draw()
	return a, scr, root, ws1, tp
}

func writeSVG(t *testing.T, outDir, name string, a *App, scr tcell.Screen) {
	t.Helper()
	svg := exportScreenToSVG(scr, a.palette.BG, a.palette.FG)
	path := filepath.Join(outDir, name)
	if err := os.WriteFile(path, []byte(svg), 0644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	t.Logf("wrote %s (%d bytes)", path, len(svg))
}

func TestGenerateREADMEScreenshots(t *testing.T) {
	if os.Getenv("DODO_GEN_SCREENSHOTS") != "1" {
		t.Skip("set DODO_GEN_SCREENSHOTS=1 to regenerate README product screenshots")
	}
	outDir := filepath.Join("..", "..", "docs", "images")
	if err := os.MkdirAll(outDir, 0755); err != nil {
		t.Fatal(err)
	}

	// 1. workbench-v2.svg (Spaces tree + 2-pane split + new top/bottom bars)
	{
		a, scr, _, _, _ := setupWorkbenchScene(t)
		a.Draw()
		writeSVG(t, outDir, "workbench-v2.svg", a, scr)
	}

	// 2. sidebar-agents.svg (Agents view with permission/running/idle sorted cards)
	{
		a, scr, _, _, _ := setupWorkbenchScene(t)
		// Give ws2 a claude CLI pane waiting on permission approval.
		var ws2 *core.Workspace
		for _, ws := range a.mgr.Workspaces() {
			if ws.DisplayTitle() == "fix-auth" {
				ws2 = ws
				break
			}
		}
		if ws2 == nil {
			t.Fatal("ws2 fix-auth not found")
		}
		a.mgr.SwitchWorkspaceByID(ws2.ID)
		cp := a.mgr.FocusKind(core.PaneTerminal)
		if cp == nil {
			t.Fatal("expected terminal pane in ws2")
		}
		seedDemoTerminal(t, cp, "claude", 54, 26, "\x1b[1mClaude Code\x1b[0m\r\nWaiting for approval: git push origin main\r\n")
		sendHook(t, a.mgr, daemon.MuxHookRequest{
			Target:  cp.ScopeRef(ws2.ID),
			Agent:   "claude",
			Event:   "PermissionRequest",
			Tool:    "Approval",
			Message: "Allow running git push?",
		})
		a.mgr.SwitchWorkspaceByID(1)
		a.mgr.FocusKind(core.PaneAgent)
		a.setSidebarMode(sidebarAgents)
		a.Draw()
		writeSVG(t, outDir, "sidebar-agents.svg", a, scr)
	}

	// 3. menu-unified.svg (Grouped Panes / Create / Workbench Menu dropdown)
	{
		a, scr, _, ws1, _ := setupWorkbenchScene(t)
		// Seed 1 unread inbox message so Inbox badge shows.
		a.mgr.PostInbox(inbox.Message{
			From: "codex",
			To:   "dodo",
			Kind: "reply",
			Body: "Sidebar regression tests are green.",
		})
		// Create and hide a Diff pane so Restore Hidden shows dynamically.
		a.mgr.FocusKind(core.PaneDiff)
		a.hideActivePane()
		a.toast = ""
		a.toastUntil = time.Time{}
		a.mgr.FocusKind(core.PaneAgent)
		a.Draw()

		menuRect := core.Rect{X: 0, Y: 31, W: 8, H: 1}
		a.openTopActionsDropdown(menuRect, ws1, 3, 1)
		a.Draw()
		writeSVG(t, outDir, "menu-unified.svg", a, scr)
	}

	// 4. group-chat.svg (Agent Groups sidebar + #arch-review chat + Members rail)
	{
		a, scr, root := newShotApp(t)
		ws1 := a.mgr.ActiveWorkspace()
		ws1.Branch = "main"
		a.mgr.RenameWorkspaceTab("Groups")
		attachDemoProjects(a, root)
		a.projects.rows[0].Root = root

		// Create live member panes in Tab 1 so the Members rail shows online status.
		dodoPane := a.mgr.FocusKind(core.PaneAgent)
		if dodoPane == nil {
			t.Fatal("expected dodo agent pane")
		}
		claudePane, err := a.mgr.SplitActive(core.SplitHorizontal, core.PaneTerminal)
		if err != nil {
			t.Fatalf("SplitActive claude: %v", err)
		}
		seedDemoTerminal(t, claudePane, "claude", 54, 24, "\x1b[1mClaude Code\x1b[0m\r\nReady.\r\n")
		sendHook(t, a.mgr, daemon.MuxHookRequest{
			Target: claudePane.ScopeRef(ws1.ID),
			Agent:  "claude",
			Event:  "Stop",
		})
		codexPane, err := a.mgr.SplitActive(core.SplitVertical, core.PaneTerminal)
		if err != nil {
			t.Fatalf("SplitActive codex: %v", err)
		}
		seedDemoTerminal(t, codexPane, "codex", 54, 24, "\x1b[1mCodex\x1b[0m\r\nReady.\r\n")
		sendHook(t, a.mgr, daemon.MuxHookRequest{
			Target: codexPane.ScopeRef(ws1.ID),
			Agent:  "codex",
			Event:  "Stop",
		})

		eng, err := a.mgr.GroupEngine()
		if err != nil {
			t.Fatalf("GroupEngine: %v", err)
		}
		g1, err := eng.Store().CreateGroup("arch-review", "Review sidebar layout", ws1.ID, group.DefaultPolicy())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := eng.Store().AddMember(group.Member{
			GroupID:         g1.ID,
			Alias:           "dodo",
			AgentID:         "dodo",
			DisplayName:     "dodo",
			Role:            "lead",
			Source:          "spawned",
			PaneUID:         dodoPane.UID,
			ModelOverride:   "claude-sonnet-4-5",
			ReasoningEffort: "high",
		}, false); err != nil {
			t.Fatal(err)
		}
		if ext := claudePane.ExternalAgentStatus(); ext != nil {
			cp := *ext
			cp.Model = "claude-opus-4-5"
			cp.ReasoningEffort = "max"
			claudePane.SetExternalAgent(&cp)
		}
		if ext := codexPane.ExternalAgentStatus(); ext != nil {
			cp := *ext
			cp.Model = "gpt-5.4"
			cp.ReasoningEffort = "medium"
			codexPane.SetExternalAgent(&cp)
		}
		if _, err := a.mgr.AddGroupMember(context.Background(), group.AddMemberRequest{
			Group:  g1.ID,
			Pane:   claudePane.ScopeRef(ws1.ID),
			Alias:  "claude",
			Role:   "reviewer",
			Source: group.SourceAttached,
		}); err != nil {
			t.Fatalf("AddGroupMember claude: %v", err)
		}
		if _, err := a.mgr.AddGroupMember(context.Background(), group.AddMemberRequest{
			Group:  g1.ID,
			Pane:   codexPane.ScopeRef(ws1.ID),
			Alias:  "codex",
			Role:   "tests",
			Source: group.SourceAttached,
		}); err != nil {
			t.Fatalf("AddGroupMember codex: %v", err)
		}

		g2, err := eng.Store().CreateGroup("release", "Prepare v0.1.11", ws1.ID, group.DefaultPolicy())
		if err != nil {
			t.Fatal(err)
		}
		_, _ = eng.Store().AddMember(group.Member{GroupID: g2.ID, Alias: "dodo", AgentID: "dodo", DisplayName: "dodo", Source: "spawned"}, false)
		_, _ = eng.Store().AddMember(group.Member{GroupID: g2.ID, Alias: "codex", AgentID: "codex", DisplayName: "Codex", Source: "spawned"}, false)

		// Use a nil-runtime engine so dispatches are settled synchronously without async offline failures.
		seedEng := group.NewEngine(eng.Store(), nil)
		r1, err := seedEng.PostMessage(group.PostInput{
			GroupRef:   g1.ID,
			SenderType: group.SenderHuman,
			Body:       "@claude @codex Please review @internal/tui/chrome.go:L795-L835 for the new sidebar header and grouped Menu.",
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(r1.Dispatches) != 2 {
			t.Fatalf("expected 2 dispatches for @claude @codex, got %d", len(r1.Dispatches))
		}
		replies := map[string]string{
			"claude": "Header badges stay aligned at 136 cols. Suggest keeping section headers non-selectable when list height is 1 row.",
			"codex":  "Added regression tests for wheel scroll, Shift+G jump, and left-margin click hitboxes. All TUI tests pass.",
		}
		for _, d := range r1.Dispatches {
			body, ok := replies[d.MemberAlias]
			if !ok {
				t.Fatalf("unexpected dispatch alias %q", d.MemberAlias)
			}
			if _, _, _, err := seedEng.SettleReply(group.SettleInput{
				DispatchID: d.ID,
				MemberID:   d.MemberID,
				PaneUID:    d.PaneUID,
				Body:       body,
			}); err != nil {
				t.Fatalf("SettleReply(%s): %v", d.MemberAlias, err)
			}
		}
		if _, err := seedEng.PostMessage(group.PostInput{
			GroupRef:   g1.ID,
			SenderType: group.SenderHuman,
			ReplyToRef: r1.Message.Code,
			Intent:     "decision",
			Body:       "Ship unified Spaces/Agents/Groups sidebar and grouped Menu in v0.1.11.",
		}); err != nil {
			t.Fatal(err)
		}

		a.sidebarOpen = true
		a.sidebarManual = true
		a.sidebarWidth = 28
		a.setSidebarMode(sidebarGroups)
		a.groupList = sidebarGroupList{}
		a.openGroupPaneWithID(g1.ID)
		if ws := a.mgr.ActiveWorkspace(); ws != nil {
			if gp := ws.ActivePane(); gp != nil {
				v := a.groupView(gp.ID)
				v.railOpen = true
				v.railManual = true
			}
		}
		a.Draw()
		writeSVG(t, outDir, "group-chat.svg", a, scr)
	}
}
