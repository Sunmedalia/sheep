package tui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dodo/internal/core"
	"dodo/internal/daemon"
	"github.com/gdamore/tcell/v3"
)

func TestProjectSidebarAndClientIsolation(t *testing.T) {
	a, scr, _, root := newTestApp(t, 100, 28)
	a.daemon = &daemon.Server{}
	a.mirror = newMirrorScreen()
	first := &attachedClient{id: 1, projectSwitch: true}
	second := &attachedClient{id: 2, projectSwitch: true}
	a.mirror.clients = []*attachedClient{first, second}
	a.activeClientID = 2
	a.projects.names = map[string]string{root: "dodo"}
	a.sidebarOpen = true
	a.sidebarManual = true
	a.openTopActionsDropdown(core.Rect{}, a.mgr.ActiveWorkspace(), 0, 0)
	for i, it := range a.modal.Visible {
		if it.Label == "+ Project" {
			a.activateModalItem(i)
			break
		}
	}
	if a.modal == nil || a.modal.Title != "Open Project" || a.modal.OnSubmit == nil {
		t.Fatal("Menu should open the project path prompt")
	}
	a.dismissAllModals()

	live := func(path string) daemon.Project {
		return daemon.Project{Root: path, Socket: "test", Status: daemon.WelcomeResponse{ProtocolVersion: daemon.ProtocolVersion, ProjectSwitch: true}}
	}
	beta := filepath.Join(root, "beta")
	if err := os.Mkdir(beta, 0700); err != nil {
		t.Fatal(err)
	}
	p := live(beta)
	p.Status.PendingPermissions = 2
	a.projects.rows = []daemon.Project{p, live(root), {Root: "/stopped", Recent: true}}
	a.ascii = true
	a.Draw()

	// Top bar shows the project switcher; sidebar does not render a bottom Projects list.
	header := screenRegionText(scr, 0, 0, a.sidebarRect.W, 1)
	if !strings.Contains(header, "dodo") {
		t.Fatalf("header missing project name: %q", header)
	}
	sidebarText := screenRegionText(scr, a.sidebarRect.X, a.sidebarRect.Y, a.sidebarRect.W, a.sidebarRect.H)
	for _, forbidden := range []string{"Projects ", "beta", "stopped", "+ Open project"} {
		if strings.Contains(sidebarText, forbidden) {
			t.Fatalf("sidebar should not render bottom project list (%q found): %q", forbidden, sidebarText)
		}
	}

	clickAt := func(x, y int) {
		a.HandleEvent(tcell.NewEventMouse(x, y, tcell.Button1, tcell.ModNone))
		a.HandleEvent(tcell.NewEventMouse(x, y, tcell.ButtonNone, tcell.ModNone))
	}

	// Clicking the top bar project switcher opens an anchored dropdown below the top bar.
	// With Option A (Alt+Tab style), current project is shown first and initial selection
	// lands on the first switchable other project (beta).
	projectCol := strings.Index(header, "dodo")
	clickAt(projectCol, 0)
	if a.modal == nil || !a.modal.Dropdown || a.modal.Anchor == nil || !a.modal.mouseSelect {
		t.Fatalf("expected anchored project dropdown with mouseSelect, got %+v", a.modal)
	}
	if a.modal.Items[0].Value != root || !a.modal.Items[0].Active {
		t.Fatalf("expected current project pinned at index 0, got %+v", a.modal.Items)
	}
	if a.modal.Selected != 1 || a.modal.Items[a.modal.Selected].Value != beta {
		t.Fatalf("expected Option A initial selection on beta (idx 1), got selected=%d items=%+v", a.modal.Selected, a.modal.Items)
	}
	a.Draw()
	if a.modal.rect.Y != 1 {
		t.Fatalf("expected project dropdown directly below top bar (y=1), got rect=%+v", a.modal.rect)
	}
	// Open state flips the top bar project caret to "^".
	openHeader := screenRegionText(scr, 0, 0, a.sidebarRect.W, 1)
	if !strings.Contains(openHeader, "^") {
		t.Fatalf("expected open dropdown caret '^' in header, got %q", openHeader)
	}
	dropdownText := screenRegionText(scr, a.modal.rect.X, a.modal.rect.Y, a.modal.rect.W, a.modal.rect.H)
	for _, part := range []string{"dodo", "Current", "beta", "2 pending", "stopped", "Stopped", "+ Open Project", "Ctrl+X"} {
		if !strings.Contains(dropdownText, part) {
			t.Fatalf("dropdown missing %q: %q", part, dropdownText)
		}
	}

	// Clicking outside dismisses the dropdown.
	clickAt(a.modal.rect.X+a.modal.rect.W+5, a.modal.rect.Y+a.modal.rect.H+2)
	if a.modal != nil {
		t.Fatalf("expected click outside to dismiss project dropdown, got %+v", a.modal)
	}

	// Re-open dropdown and click beta item to switch only the active client.
	clickAt(projectCol, 0)
	a.Draw()
	betaIdx := -1
	for i, it := range a.modal.Visible {
		if it.Label == "beta" {
			betaIdx = i
			break
		}
	}
	if betaIdx < 0 {
		t.Fatalf("beta item not found in dropdown: %+v", a.modal.Visible)
	}
	clickAt(a.modal.itemRect.X+1, a.modal.itemRect.Y+betaIdx-a.modal.firstItem)
	if second.switchRoot != daemon.CanonicalPath(beta) || first.switchRoot != "" || !a.detachReq {
		t.Fatalf("dropdown click wrong target or client: first=%q second=%q detach=%t", first.switchRoot, second.switchRoot, a.detachReq)
	}
	second.switchRoot = ""
	a.detachReq = false

	// Keyboard shortcut opens centered modal picker.
	if !a.executeKeyAction("project.switch") || a.modal == nil || a.modal.Dropdown || len(a.modal.Items) != 4 {
		t.Fatalf("expected centered project picker modal with 4 items, got %+v", a.modal)
	}
	if item := a.modal.Items[0]; item.Label != "dodo" || item.Value != root {
		t.Fatalf("picker lost name or path: %+v", item)
	}
	a.modal.Input = "beta"
	a.modal.refilter()
	if len(a.modal.Visible) == 0 || a.modal.Visible[0].Label != "beta" || !a.activateModalItem(0) || second.switchRoot != daemon.CanonicalPath(beta) || first.switchRoot != "" || !a.detachReq {
		t.Fatal("wrong target or client")
	}
	second.switchRoot = ""
	if !a.cycleProject(-1) || second.switchRoot != daemon.CanonicalPath(beta) {
		t.Fatal("cycle should skip stopped projects")
	}
	second.projectSwitch = false
	if a.executeKeyAction("project.switch") {
		t.Fatal("legacy client switched")
	}
	a.dismissAllModals()
	a.openProject()
	if a.modal != nil {
		t.Fatal("legacy client should not open project modal")
	}
}

func TestProjectDetachedAgentAttention(t *testing.T) {
	a, _, _, _ := newTestApp(t, 100, 28)
	_, pane := a.mgr.CreateSharedWorkspace("test", core.PaneTerminal)
	// Already-completed pane seen for the first time while detached must not
	// false-positive as unread on subsequent ticks.
	oldDone := time.Now().Add(-time.Minute)
	pane.SetExternalAgent(&core.ExternalAgentStatus{Agent: "codex", State: "completed", UpdatedAt: oldDone})
	a.syncDetachedAttention()
	a.syncDetachedAttention()
	if a.attention.unreadDone[pane.ID] {
		t.Fatal("pre-existing completed pane must not trigger unreadDone while detached")
	}
	for _, state := range []string{"running", "permission", "error", "running", "completed", "running"} {
		pane.SetExternalAgent(&core.ExternalAgentStatus{Agent: "codex", State: state, UpdatedAt: time.Now()})
		a.syncDetachedAttention()
		if a.attention.unreadDone[pane.ID] != (state == "completed") || (a.attention.current[pane.ID] == AttentionError) != (state == "error") {
			t.Fatalf("incorrect attention for %s", state)
		}
		if state == "completed" {
			lbl, targetID, unread := a.topBarDoneNotice()
			if !unread || targetID != pane.ID || !strings.Contains(lbl, "codex") {
				t.Fatalf("detached completion lost agent metadata: label=%q id=%d unread=%t", lbl, targetID, unread)
			}
		}
		stats := a.mgr.GlobalStats()
		if (stats.PendingPermissions > 0) != (state == "permission") || (stats.RunningAgents > 0) != (state == "running") {
			t.Fatalf("%s: %+v", state, stats)
		}
	}
}

func TestProjectToastAndPickerRefreshIndependent(t *testing.T) {
	a, _, _, root := newTestApp(t, 120, 35)
	a.cfg.MultiClientMode = "independent"
	a.daemon = &daemon.Server{}
	a.mirror = newMirrorScreen()
	first := &attachedClient{id: 1, projectSwitch: true, width: 120, height: 35}
	second := &attachedClient{id: 2, projectSwitch: true, width: 120, height: 35}
	a.mirror.clients = []*attachedClient{first, second}
	a.ensureClientView(first)
	a.ensureClientView(second)

	a.toastForClient(first.id, "Project switch failed: nope")
	if first.view.toast != "Project switch failed: nope" || second.view.toast != "" {
		t.Fatalf("targeted toast leaked or missed: first=%q second=%q", first.view.toast, second.view.toast)
	}

	a.withClientView(first, func() {
		a.openProjectDropdown(core.Rect{X: 5, Y: 0, W: 16, H: 1})
		a.modal.Input = "gamma"
		a.modal.refilter()
	})
	if first.view.modal == nil || !first.view.modal.Dropdown || len(first.view.modal.Visible) != 0 {
		t.Fatalf("expected empty filtered dropdown before refresh: %+v", first.view.modal)
	}
	gamma := filepath.Join(root, "gamma")
	a.projects.rows = []daemon.Project{
		{Root: root, Socket: "s1", Status: daemon.WelcomeResponse{ProtocolVersion: daemon.ProtocolVersion, ProjectSwitch: true}},
		{Root: gamma, Socket: "s2", Status: daemon.WelcomeResponse{ProtocolVersion: daemon.ProtocolVersion, ProjectSwitch: true}},
	}
	a.projects.names = map[string]string{root: "dodo", gamma: "gamma"}
	first.view.modal.Loading = true
	a.syncOpenProjectPickers(false)
	if first.view.modal.Loading {
		t.Fatal("failed refresh must clear picker loading state")
	}
	a.syncOpenProjectPickers(true)
	if len(first.view.modal.Visible) != 1 || first.view.modal.Visible[0].Label != "gamma" {
		t.Fatalf("open dropdown did not live-refresh: %+v", first.view.modal.Visible)
	}
	// Selection stays on the same project when new rows are inserted before it.
	a.withClientView(first, func() {
		a.modal.Input = ""
		a.modal.refilter()
		a.modal.Selected = 1 // gamma
	})
	alpha := filepath.Join(root, "alpha")
	a.projects.rows = []daemon.Project{
		{Root: alpha, Socket: "s0", Status: daemon.WelcomeResponse{ProtocolVersion: daemon.ProtocolVersion, ProjectSwitch: true}},
		{Root: root, Socket: "s1", Status: daemon.WelcomeResponse{ProtocolVersion: daemon.ProtocolVersion, ProjectSwitch: true}},
		{Root: gamma, Socket: "s2", Status: daemon.WelcomeResponse{ProtocolVersion: daemon.ProtocolVersion, ProjectSwitch: true}},
	}
	a.projects.names[alpha] = "alpha"
	a.withClientView(first, func() {
		a.handleModalKey(nil, "ctrl+x")
	})
	a.syncOpenProjectPickers(true)
	a.withClientView(first, func() {
		a.closeModalOrBack()
	})
	if len(first.view.modal.Visible) != 4 {
		t.Errorf("picker behind stop confirmation missed refresh")
	}
	if first.view.modal.Visible[first.view.modal.Selected].Value != gamma {
		t.Fatalf("picker selection drifted on refresh: got %+v", first.view.modal.Visible[first.view.modal.Selected])
	}
	// Initial loading -> loaded transition with empty input selects the first switchable other project (Option A).
	a.projects.rows = nil
	a.projects.loading = true
	a.withClientView(second, func() {
		a.openProjectDropdown(core.Rect{X: 5, Y: 0, W: 16, H: 1})
	})
	if second.view.modal == nil || !second.view.modal.Loading || len(second.view.modal.Items) != 1 {
		t.Fatalf("expected loading dropdown with only + Open Project…, got %+v", second.view.modal)
	}
	a.projects.loading = false
	a.projects.rows = []daemon.Project{
		{Root: alpha, Socket: "s0", Status: daemon.WelcomeResponse{ProtocolVersion: daemon.ProtocolVersion, ProjectSwitch: true}},
		{Root: root, Socket: "s1", Status: daemon.WelcomeResponse{ProtocolVersion: daemon.ProtocolVersion, ProjectSwitch: true}},
		{Root: gamma, Socket: "s2", Status: daemon.WelcomeResponse{ProtocolVersion: daemon.ProtocolVersion, ProjectSwitch: true}},
	}
	a.syncOpenProjectPickers(true)
	if got := second.view.modal.Visible[second.view.modal.Selected]; got.Active || got.Value != alpha {
		t.Fatalf("loading transition should select first other switchable project (alpha), got %+v", got)
	}
}

func TestProjectViewRoundTripAndIsolation(t *testing.T) {
	a, _, _, _ := newTestApp(t, 120, 35)
	a.cfg.MultiClientMode = "independent"
	a.mirror = newMirrorScreen()
	first, other := &attachedClient{id: 1, width: 120, height: 35}, &attachedClient{id: 2, width: 120, height: 35}
	a.mirror.clients = []*attachedClient{first, other}
	ws1, tab1 := a.mgr.ActiveViewContext()
	_, tab2 := a.mgr.NewWorkspaceTabIn(ws1, core.PaneTerminal, false)
	ws2, _ := a.mgr.CreateSharedWorkspace("second", core.PaneTerminal)
	cv := a.ensureClientView(first)
	cv.wsID = ws1
	cv.tabByWS[ws1] = tab2
	cv.tabByWS[ws2.ID] = ws2.WorkspaceTab.ID
	key := sidebarTabKey{ws1, tab2}
	a.withClientView(first, func() {
		a.sidebarOpen = true
		a.sidebarManual = true
		a.sidebarWidth = 33
		a.sidebarMode = sidebarGroups
		a.sidebarExpanded[ws1] = true
		a.sidebarTabExpanded[key] = true
		a.focus = FocusSidebar
	})
	a.withClientView(other, func() {
		if a.sidebarExpanded[ws1] || a.sidebarTabExpanded[key] || a.sidebarMode != sidebarSpaces {
			t.Fatal("sidebar state leaked to another client")
		}
	})
	state := cv.projectView()
	state.Tabs[999999] = tab1
	raw, err := json.Marshal(daemon.DetachPayload{ViewWorkspace: ws1, ViewTab: tab2, ProjectView: state})
	if err != nil {
		t.Fatal(err)
	}
	var notice daemon.DetachPayload
	if err := json.Unmarshal(raw, &notice); err != nil {
		t.Fatal(err)
	}
	restored := &attachedClient{id: 3, width: 120, height: 35}
	a.restoreProjectView(restored, daemon.AttachConnection{ViewWorkspace: notice.ViewWorkspace, ViewTab: notice.ViewTab, ProjectView: notice.ProjectView})
	got := restored.view
	if got.wsID != ws1 || got.tabByWS[ws1] != tab2 || got.tabByWS[ws2.ID] != ws2.WorkspaceTab.ID || got.tabByWS[999999] != 0 {
		t.Fatalf("incorrect tab restore: %v", got.tabByWS)
	}
	if got.focus != FocusSidebar || !got.sidebarOpen || !got.sidebarManual || got.sidebarWidth != 33 || got.sidebarMode != sidebarGroups || !got.sidebarExpanded[ws1] || !got.sidebarTabExpanded[key] {
		t.Fatal("independent navigation state lost")
	}
}

func TestProjectWorktreeQualifiers(t *testing.T) {
	a, scr, _, root := newTestApp(t, 120, 35)
	a.daemon = &daemon.Server{}
	a.mirror = newMirrorScreen()
	a.mirror.clients = []*attachedClient{{id: 1, projectSwitch: true}}
	other := filepath.Join(root, "wt")
	writeHead := func(dir, branch string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(dir, ".git"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, ".git", "HEAD"), []byte("ref: refs/heads/"+branch+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeHead(root, "main")
	writeHead(other, "fix-auth")
	a.projects.names = map[string]string{root: "dodo", other: "dodo"}
	a.projects.rows = []daemon.Project{{Root: root}, {Root: other}}
	a.projects.qualifiers = projectQualifiers(a.projects.rows, a.projects.names)
	a.openProjectDropdown(core.Rect{X: 5, Y: 0, W: 16, H: 1})
	a.Draw()
	text := screenRegionText(scr, a.modal.rect.X, a.modal.rect.Y, a.modal.rect.W, a.modal.rect.H)
	if strings.Count(text, "dodo") != 2 || !strings.Contains(text, "main") || !strings.Contains(text, "fix-auth") {
		t.Fatalf("same project names need branches: %q", text)
	}
	writeHead(other, "main")
	labels := projectQualifiers(a.projects.rows, a.projects.names)
	if labels[root] == labels[other] || labels[other] != "wt" {
		t.Fatalf("identical branch fallback: %v", labels)
	}
}

func TestProjectCollapsedSidebarTopBarAndAttentionBadge(t *testing.T) {
	a, scr, _, root := newTestApp(t, 100, 28)
	a.daemon = &daemon.Server{}
	a.mirror = newMirrorScreen()
	a.mirror.clients = []*attachedClient{{id: 1, projectSwitch: true}}
	a.activeClientID = 1
	a.sidebarOpen = false
	a.sidebarManual = true
	a.ascii = true
	a.projects.names = map[string]string{root: "dodo"}

	live := func(path string, st daemon.WelcomeResponse) daemon.Project {
		st.ProtocolVersion = daemon.ProtocolVersion
		st.ProjectSwitch = true
		return daemon.Project{Root: path, Socket: "s-" + filepath.Base(path), Status: st}
	}

	// Single project or idle siblings show no extra badge.
	a.projects.rows = []daemon.Project{live(root, daemon.WelcomeResponse{}), live("/idle", daemon.WelcomeResponse{})}
	if text, tone := a.otherProjectsAttention(); text != "" || tone != toneDefault {
		t.Fatalf("expected empty attention for idle projects, got %q %v", text, tone)
	}
	a.Draw()
	header := screenRegionText(scr, 0, 0, 40, 1)
	// When collapsed, there is no project switcher button ("dodo v") between [|] and the tab strip.
	if strings.Contains(header, "dodo v") || strings.Contains(header, "dodo ^") {
		t.Fatalf("collapsed sidebar top bar should hide project button: %q", header)
	}
	if !strings.HasPrefix(strings.TrimLeft(header, " "), "[|]   1 ") {
		t.Fatalf("expected tab strip immediately after sidebar toggle when collapsed, got %q", header)
	}

	// Priority: pending > errors > done > running.
	a.projects.rows = []daemon.Project{
		live(root, daemon.WelcomeResponse{PendingPermissions: 9}), // current project ignored
		live("/run", daemon.WelcomeResponse{RunningLanes: 2}),
	}
	if text, tone := a.otherProjectsAttention(); text != "*2" || tone != toneInfo {
		t.Fatalf("expected running badge, got %q %v", text, tone)
	}
	a.projects.rows = append(a.projects.rows, live("/done", daemon.WelcomeResponse{UnreadDone: 3}))
	if text, tone := a.otherProjectsAttention(); text != "+3" || tone != toneSuccess {
		t.Fatalf("expected done badge, got %q %v", text, tone)
	}
	a.projects.rows = append(a.projects.rows, live("/err", daemon.WelcomeResponse{AgentErrors: 1}))
	if text, tone := a.otherProjectsAttention(); text != "x1" || tone != toneDanger {
		t.Fatalf("expected error badge, got %q %v", text, tone)
	}
	a.projects.rows = append(a.projects.rows, live("/perm", daemon.WelcomeResponse{PendingPermissions: 2}))
	if text, tone := a.otherProjectsAttention(); text != "!2" || tone != toneWarning {
		t.Fatalf("expected pending badge, got %q %v", text, tone)
	}

	// Collapsed sidebar keeps top-left project button and badge hidden.
	a.Draw()
	header = screenRegionText(scr, 0, 0, 40, 1)
	if strings.Contains(header, "dodo v") || strings.Contains(header, "dodo ^") || strings.Contains(header, "!2") {
		t.Fatalf("collapsed sidebar top bar should hide project button and badge: %q", header)
	}
	a.HandleEvent(tcell.NewEventMouse(7, 0, tcell.Button1, tcell.ModNone))
	a.HandleEvent(tcell.NewEventMouse(7, 0, tcell.ButtonNone, tcell.ModNone))
	if a.modal != nil && a.modal.Dropdown && a.modal.projectMode == switchProjects {
		t.Fatalf("clicking collapsed top bar where project button sat should not open project dropdown: %+v", a.modal)
	}
	a.dismissAllModals()

	// Expanding the sidebar restores the project button and cross-project badge.
	a.toggleSidebar()
	a.Draw()
	header = screenRegionText(scr, 0, 0, a.sidebarRect.W, 1)
	if !strings.Contains(header, "dodo") || !strings.Contains(header, "!2") {
		t.Fatalf("expected 'dodo' and '!2' in expanded top bar, got %q", header)
	}
	col := strings.Index(header, "dodo")
	// Left click opens dropdown.
	a.HandleEvent(tcell.NewEventMouse(col, 0, tcell.Button1, tcell.ModNone))
	a.HandleEvent(tcell.NewEventMouse(col, 0, tcell.ButtonNone, tcell.ModNone))
	if a.modal == nil || !a.modal.Dropdown {
		t.Fatalf("expected clicking expanded top bar trigger to open dropdown, got %+v", a.modal)
	}
	// Collapsing the sidebar dismisses the anchored project dropdown and hides the button again.
	a.toggleSidebar()
	if a.modal != nil {
		t.Fatalf("expected collapsing sidebar to dismiss project dropdown, got %+v", a.modal)
	}
	a.Draw()
	header = screenRegionText(scr, 0, 0, 40, 1)
	if strings.Contains(header, "dodo v") || strings.Contains(header, "dodo ^") || strings.Contains(header, "!2") {
		t.Fatalf("re-collapsed sidebar top bar should hide project button and badge: %q", header)
	}

	// Expand again to verify right-click context menu.
	a.toggleSidebar()
	a.Draw()
	header = screenRegionText(scr, 0, 0, a.sidebarRect.W, 1)
	col = strings.Index(header, "dodo")
	a.HandleEvent(tcell.NewEventMouse(col, 0, tcell.ButtonSecondary, tcell.ModNone))
	a.HandleEvent(tcell.NewEventMouse(col, 0, tcell.ButtonNone, tcell.ModNone))
	if a.modal == nil || !a.modal.Dropdown || a.modal.Title != "dodo" {
		t.Fatalf("expected current project context menu on right-click, got %+v", a.modal)
	}
	hasStop := false
	for _, it := range a.modal.Items {
		if it.Label == "Stop Current Project" {
			hasStop = true
		}
	}
	if !hasStop {
		t.Fatalf("expected Stop Current Project in context menu: %+v", a.modal.Items)
	}
}

func TestProjectOrderingBadgesAndInlineActions(t *testing.T) {
	a, _, _, root := newTestApp(t, 120, 35)
	a.daemon = &daemon.Server{}
	a.mirror = newMirrorScreen()
	a.mirror.clients = []*attachedClient{{id: 1, projectSwitch: true}}
	a.activeClientID = 1
	a.ascii = true

	live := func(path string, recentIdx int, st daemon.WelcomeResponse) daemon.Project {
		st.ProtocolVersion = daemon.ProtocolVersion
		st.ProjectSwitch = true
		return daemon.Project{
			Root:        path,
			Socket:      "sock-" + filepath.Base(path),
			Recent:      recentIdx >= 0,
			RecentIndex: recentIdx,
			Status:      st,
		}
	}
	cur := live(root, 5, daemon.WelcomeResponse{PendingPermissions: 1})
	errProj := live("/err", 4, daemon.WelcomeResponse{AgentErrors: 1})
	mruIdle := live("/mru-idle", 1, daemon.WelcomeResponse{})
	oldIdle := live("/old-idle", 3, daemon.WelcomeResponse{})
	stopped := daemon.Project{Root: "/stopped", Recent: true, RecentIndex: 0}
	missingRoot := daemon.CanonicalPath(filepath.Join(root, "missing"))
	missing := daemon.Project{Root: missingRoot, Recent: true, RecentIndex: 2, Missing: true}
	a.projects.rows = []daemon.Project{missing, oldIdle, stopped, mruIdle, errProj, cur}
	a.projects.names = map[string]string{
		root:        "cur",
		"/err":      "err",
		"/mru-idle": "mru-idle",
		"/old-idle": "old-idle",
		"/stopped":  "stopped",
		missingRoot: "missing",
	}

	items := a.buildProjectPickerItems(switchProjects)
	wantOrder := []string{root, "/err", "/mru-idle", "/old-idle", "/stopped", missingRoot, ""}
	if len(items) != len(wantOrder) {
		t.Fatalf("got %d items, want %d: %+v", len(items), len(wantOrder), items)
	}
	for i, want := range wantOrder {
		if items[i].Value != want {
			t.Fatalf("item %d: got %q, want %q", i, items[i].Value, want)
		}
	}
	// Active project with pending permissions retains warning tone.
	if items[0].BadgeTone != toneWarning || !strings.Contains(items[0].Badge, "Current") {
		t.Fatalf("current pending project lost warning tone: %+v", items[0])
	}
	// Singular "1 error" grammar and danger tone.
	if !strings.Contains(items[1].Badge, "1 error") || strings.Contains(items[1].Badge, "1 errors") || items[1].BadgeTone != toneDanger {
		t.Fatalf("unexpected error badge: %+v", items[1])
	}
	if items[5].BadgeTone != toneWarning || !strings.Contains(items[5].Badge, "Missing") {
		t.Fatalf("unexpected missing badge: %+v", items[5])
	}

	// Ctrl+X on running current project opens Stop Project confirmation with detach warning.
	a.openProjectDropdown(core.Rect{X: 5, Y: 0, W: 16, H: 1})
	a.modal.Selected = 0
	a.HandleEvent(tcell.NewEventKey(tcell.KeyCtrlX, "", tcell.ModNone))
	if a.modal == nil || !a.modal.Confirm || !strings.HasPrefix(a.modal.Title, "Stop Project") {
		t.Fatalf("expected Stop Project confirm on Ctrl+X, got %+v", a.modal)
	}
	if len(a.modal.BodyLines) == 0 || !strings.Contains(a.modal.BodyLines[0], "detach") {
		t.Fatalf("expected detach warning for current project, got %+v", a.modal.BodyLines)
	}
	// Esc returns to the project dropdown.
	a.HandleEvent(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone))
	if a.modal == nil || !a.modal.Dropdown {
		t.Fatalf("expected Esc from Stop confirm to return to project dropdown, got %+v", a.modal)
	}

	// Right-click on a dropdown row opens Project Actions submenu, and Esc returns to the project dropdown.
	a.Draw()
	errIdx := 1
	a.HandleEvent(tcell.NewEventMouse(a.modal.itemRect.X+1, a.modal.itemRect.Y+errIdx-a.modal.firstItem, tcell.ButtonSecondary, tcell.ModNone))
	a.HandleEvent(tcell.NewEventMouse(a.modal.itemRect.X+1, a.modal.itemRect.Y+errIdx-a.modal.firstItem, tcell.ButtonNone, tcell.ModNone))
	if a.modal == nil || !a.modal.Dropdown || a.modal.Title != "err" {
		t.Fatalf("expected Project Actions context menu on right-click, got %+v", a.modal)
	}
	a.HandleEvent(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone))
	if a.modal == nil || !a.modal.Dropdown || a.modal.projectMode != switchProjects {
		t.Fatalf("expected Esc from row context menu to return to project dropdown, got %+v", a.modal)
	}

	// Single current project selects "+ Open Project…" initially.
	onlyCurrent := []ModalItem{{Label: "cur", Value: root, Active: true}, {Label: "+ Open Project…", Value: ""}}
	if idx := a.initialProjectSelection(switchProjects, onlyCurrent); idx != 1 {
		t.Fatalf("expected initialProjectSelection on + Open Project… (idx 1), got %d", idx)
	}

	// Ctrl+X on a stopped recent project removes it from recent history.
	if daemon.Supported() {
		tmpCfgDir := t.TempDir()
		cfgPath := filepath.Join(tmpCfgDir, "config.json")
		stoppedDir := filepath.Join(tmpCfgDir, "stopped")
		if err := os.Mkdir(stoppedDir, 0700); err != nil {
			t.Fatal(err)
		}
		stoppedDir = daemon.CanonicalPath(stoppedDir)
		if err := daemon.UpdateRecentProject(cfgPath, stoppedDir, false); err != nil {
			t.Fatal(err)
		}
		dir, err := daemon.RuntimeDir(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		sockPath := daemon.DaemonEndpoint(dir, cfgPath, "tstctrlx")
		metaPath := filepath.Join(dir, "tstctrlx.json")
		t.Cleanup(func() { os.Remove(metaPath) })
		srv, err := daemon.NewServer("tstctrlx", sockPath, metaPath, cfgPath, "test", root)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { srv.Close() })
		prevDaemon := a.daemon
		a.daemon = srv
		a.projects.rows = append(a.projects.rows, daemon.Project{Root: stoppedDir, Recent: true, RecentIndex: 0})
		a.openProjectDropdown(core.Rect{X: 5, Y: 0, W: 16, H: 1})
		for i, it := range a.modal.Visible {
			if it.Value == stoppedDir {
				a.modal.Selected = i
				break
			}
		}
		a.HandleEvent(tcell.NewEventKey(tcell.KeyCtrlX, "", tcell.ModNone))
		deadline := time.Now().Add(2 * time.Second)
		removed := false
		var lastRows []daemon.Project
		for time.Now().Before(deadline) {
			rows, listErr := daemon.Projects(cfgPath)
			lastRows = rows
			if listErr == nil {
				found := false
				for _, p := range rows {
					if p.Root == stoppedDir {
						found = true
						break
					}
				}
				if !found {
					removed = true
					break
				}
			}
			time.Sleep(10 * time.Millisecond)
		}
		a.daemon = prevDaemon
		if !removed {
			t.Fatalf("expected Ctrl+X on stopped recent project to remove %q from recent history, got %+v", stoppedDir, lastRows)
		}
	}

	// Activating a Missing project opens Directory Not Found confirm modal.
	a.openProjectDropdown(core.Rect{X: 5, Y: 0, W: 16, H: 1})
	for i, it := range a.modal.Visible {
		if it.Value == missingRoot {
			a.activateModalItem(i)
			break
		}
	}
	if a.modal == nil || !a.modal.Confirm || a.modal.Title != "Directory Not Found" {
		t.Fatalf("expected Directory Not Found confirm modal, got %+v", a.modal)
	}
}

func TestOpenProjectSmartBrowserAndTabCompletion(t *testing.T) {
	a, _, _, root := newTestApp(t, 120, 35)
	a.daemon = &daemon.Server{}
	a.mirror = newMirrorScreen()
	a.mirror.clients = []*attachedClient{{id: 1, projectSwitch: true}}
	a.activeClientID = 1

	parent := filepath.Dir(root)
	sibA := filepath.Join(parent, "proj-alpha")
	sibB := filepath.Join(parent, "proj-beta")
	hidden := filepath.Join(parent, ".hidden-dir")
	nested := filepath.Join(sibA, "sub")
	for _, dir := range []string{sibA, sibB, hidden, nested} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}

	// Symlink to a directory should be included in suggestions.
	symTarget := filepath.Join(t.TempDir(), "real-target")
	if err := os.MkdirAll(symTarget, 0700); err != nil {
		t.Fatal(err)
	}
	symLink := filepath.Join(parent, "proj-link")
	if err := os.Symlink(symTarget, symLink); err != nil {
		t.Skip(err)
	}

	// Separate directory with unrelated sibling names to test trailing-slash Tab completion.
	mixed := filepath.Join(parent, "mixed")
	for _, sub := range []string{"alpha", "beta"} {
		if err := os.MkdirAll(filepath.Join(mixed, sub), 0700); err != nil {
			t.Fatal(err)
		}
	}

	a.openProject()
	if a.modal == nil || a.modal.Title != "Open Project" {
		t.Fatalf("expected Open Project modal, got %+v", a.modal)
	}
	// Empty input lists sibling directories and symlinks to dirs, excluding hidden dirs and current root.
	var labels []string
	for _, it := range a.modal.Visible {
		labels = append(labels, it.Label)
	}
	joined := strings.Join(labels, ",")
	if !strings.Contains(joined, "proj-alpha/") || !strings.Contains(joined, "proj-beta/") || !strings.Contains(joined, "proj-link/") {
		t.Fatalf("expected sibling dirs and symlink dir, got %v", labels)
	}
	if strings.Contains(joined, ".hidden-dir/") {
		t.Fatalf("hidden directory should not be listed on empty input: %v", labels)
	}

	// Tab on trailing slash with unrelated sibling names advances to the highlighted subdir (alpha/).
	mixedWithSep := mixed + string(filepath.Separator)
	a.modal.Input = mixedWithSep
	a.modal.textInput.SetValue(mixedWithSep)
	a.modal.OnInputChange(mixedWithSep)
	a.HandleEvent(tcell.NewEventKey(tcell.KeyTab, "", tcell.ModNone))
	wantAlpha := filepath.Join(mixed, "alpha") + string(filepath.Separator)
	if a.modal.Input != wantAlpha {
		t.Fatalf("Tab on trailing slash with unrelated siblings stuck: got %q, want %q", a.modal.Input, wantAlpha)
	}

	// Mouse wheel scrolling selects a subdir and Enter opens it instead of the typed parent dir.
	a.modal.Input = mixedWithSep
	a.modal.textInput.SetValue(mixedWithSep)
	a.modal.OnInputChange(mixedWithSep)
	a.Draw()
	a.HandleEvent(tcell.NewEventMouse(a.modal.itemRect.X+1, a.modal.itemRect.Y, tcell.WheelDown, tcell.ModNone))
	a.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if a.mirror.clients[0].switchRoot != daemon.CanonicalPath(filepath.Join(mixed, "beta")) {
		t.Fatalf("expected wheel-selected beta/ to open on Enter, got %q", a.mirror.clients[0].switchRoot)
	}
	a.mirror.clients[0].switchRoot = ""
	a.detachReq = false

	// Re-open for quoted prefix, Tab completion, and invalid path checks.
	a.openProject()
	a.modal.Input = `"` + filepath.Join(parent, "proj-") + `"`
	a.modal.OnInputChange(a.modal.Input)
	if len(a.modal.Visible) != 3 {
		t.Fatalf("expected 3 filtered siblings (alpha, beta, link) for quoted prefix, got %+v", a.modal.Visible)
	}

	// Tab completes unique directory with trailing separator and reveals subdirectories.
	a.modal.Input = filepath.Join(parent, "proj-a")
	a.modal.textInput.SetValue(a.modal.Input)
	a.modal.OnInputChange(a.modal.Input)
	a.HandleEvent(tcell.NewEventKey(tcell.KeyTab, "", tcell.ModNone))
	wantCompleted := sibA + string(filepath.Separator)
	if a.modal.Input != wantCompleted {
		t.Fatalf("Tab completion got %q, want %q", a.modal.Input, wantCompleted)
	}
	if len(a.modal.Visible) != 1 || a.modal.Visible[0].Label != "sub/" {
		t.Fatalf("expected nested subdir suggestion after Tab, got %+v", a.modal.Visible)
	}

	// Invalid path keeps modal open and preserves input text.
	bad := filepath.Join(parent, "does-not-exist")
	a.modal.Input = bad
	a.modal.textInput.SetValue(bad)
	a.modal.OnInputChange(bad)
	a.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if a.modal == nil || a.modal.Input != bad {
		t.Fatalf("expected invalid path to keep modal open and preserve input %q, got %+v", bad, a.modal)
	}
	if !strings.Contains(a.toast, "Invalid directory") {
		t.Fatalf("expected invalid directory toast, got %q", a.toast)
	}
}

func TestMenuDropdownNoTruncationForProjectAndShortcut(t *testing.T) {
	for _, ascii := range []bool{false, true} {
		a, scr, _, _ := newTestApp(t, 120, 35)
		a.daemon = &daemon.Server{}
		a.mirror = newMirrorScreen()
		a.mirror.clients = []*attachedClient{{id: 1, projectSwitch: true}}
		a.activeClientID = 1
		a.ascii = ascii
		anchor := core.Rect{X: 0, Y: 34, W: 8, H: 1}
		a.openTopActionsDropdown(anchor, a.mgr.ActiveWorkspace(), 0, 0)
		a.Draw()
		text := screenRegionText(scr, a.modal.rect.X, a.modal.rect.Y, a.modal.rect.W, a.modal.rect.H)
		if !strings.Contains(text, "+ Project") {
			t.Fatalf("ascii=%t: Menu dropdown truncated '+ Project':\n%s", ascii, text)
		}
		if !strings.Contains(text, "Alt+Shift+N") {
			t.Fatalf("ascii=%t: Menu dropdown truncated 'Alt+Shift+N':\n%s", ascii, text)
		}
		bottomBorder := screenRegionText(scr, a.modal.rect.X, a.modal.rect.Y+a.modal.rect.H-1, a.modal.rect.W, 1)
		if strings.Contains(bottomBorder, "…") || strings.Contains(bottomBorder, "...") {
			t.Fatalf("ascii=%t: Menu dropdown bottom border truncated with ellipsis: %q", ascii, bottomBorder)
		}
	}
}

func TestOpenProjectPasteAndRestoredDirectory(t *testing.T) {
	a, _, _, root := newTestApp(t, 120, 35)
	a.daemon = &daemon.Server{}
	a.mirror = newMirrorScreen()
	client := &attachedClient{id: 1, projectSwitch: true}
	a.mirror.clients = []*attachedClient{client}
	a.activeClientID = client.id
	dir := filepath.Join(root, "恢复 project")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	target := daemon.CanonicalPath(dir)
	a.projects.rows = []daemon.Project{{Root: target, Recent: true, Missing: true}}
	a.openProject()
	sendPasteSequence(a, `"恢复 pro"`)
	if got := a.modal.Visible; len(got) != 1 || got[0].Label != "恢复 project/" {
		t.Fatalf("stale suggestions after paste: %+v", got)
	}
	a.HandleEvent(tcell.NewEventKey(tcell.KeyTab, "", tcell.ModNone))
	a.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if client.switchRoot != target || !a.detachReq {
		t.Fatalf("restored project did not open: %q", client.switchRoot)
	}
}

func TestOpenProjectCompletionUsesAllMatches(t *testing.T) {
	a, _, _, root := newTestApp(t, 120, 35)
	a.daemon = &daemon.Server{}
	a.mirror = newMirrorScreen()
	a.mirror.clients = []*attachedClient{{id: 1, projectSwitch: true}}
	a.activeClientID = 1
	for range 50 {
		if _, err := os.MkdirTemp(root, "project-alpha"); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(root, "project-beta"), 0700); err != nil {
		t.Fatal(err)
	}
	a.openProject()
	sendPasteSequence(a, "proj")
	a.HandleEvent(tcell.NewEventKey(tcell.KeyTab, "", tcell.ModNone))
	if got, want := a.modal.Input, shortenHomePath(filepath.Join(root, "project-")); got != want {
		t.Fatalf("Tab ignored matches beyond the display limit: got %q, want %q", got, want)
	}
}

func TestProjectHomePathRoundTrip(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	want := filepath.Join(home, "project")
	got, err := resolveProjectInputPath(shortenHomePath(want), filepath.Join(home, "other"))
	if err != nil || got != want {
		t.Fatalf("resolved home path = %q, %v, want %q", got, err, want)
	}
}
