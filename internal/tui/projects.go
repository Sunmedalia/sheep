package tui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"dodo/internal/core"
	"dodo/internal/daemon"
	gitservice "dodo/internal/git"
	"dodo/internal/workspace"
	"github.com/gdamore/tcell/v3"
)

type projectPanel struct {
	qualifiers               map[string]string
	names                    map[string]string
	rows                     []daemon.Project
	loading, again, remember bool
	lastError                string
}

// Resolve names outside the render loop, keeping paths as switch targets.
func (p *projectPanel) name(root string) string {
	if name := p.names[root]; name != "" {
		return name
	}
	return filepath.Base(root)
}

// Only duplicate names need a second line. Refresh HEAD outside the draw
// loop so branch changes show up without restarting a project.
func projectQualifiers(rows []daemon.Project, names map[string]string) map[string]string {
	counts := map[string]int{}
	for _, row := range rows {
		counts[names[row.Root]]++
	}
	result := map[string]string{}
	type key struct{ name, branch string }
	branches := map[key]int{}
	for _, row := range rows {
		name := names[row.Root]
		if counts[name] < 2 {
			continue
		}
		branch, _ := gitservice.ReadHeadBranch(row.Root)
		result[row.Root] = branch
		branches[key{name, branch}]++
	}
	for root, branch := range result {
		if branch == "" || branches[key{names[root], branch}] > 1 {
			// Detached worktrees can share a commit. Use the shortest unique
			// trailing directory path instead of showing identical labels.
			suffix := filepath.Base(root)
			for parent := filepath.Dir(root); parent != filepath.Dir(parent); parent = filepath.Dir(parent) {
				duplicate := false
				for other := range result {
					if other != root && names[other] == names[root] && strings.HasSuffix(other, string(filepath.Separator)+suffix) {
						duplicate = true
						break
					}
				}
				if !duplicate {
					break
				}
				suffix = filepath.Join(filepath.Base(parent), suffix)
			}
			result[root] = suffix
		}
	}
	return result
}

func (a *App) projectClient() *attachedClient {
	if a.daemon == nil || a.mirror == nil {
		return nil
	}
	if a.activeClientID != 0 {
		c := a.mirror.find(a.activeClientID)
		if c != nil && c.projectSwitch {
			return c
		}
		return nil
	}
	for _, c := range a.mirror.clients {
		if c.projectSwitch {
			return c
		}
	}
	return nil
}

func (a *App) toastForClient(clientID uint64, msg string) {
	if !a.isIndependentMultiClient() || a.mirror == nil {
		a.Toast(msg)
		return
	}
	if clientID != 0 {
		if c := a.mirror.find(clientID); c != nil {
			a.withClientView(c, func() {
				a.Toast(msg)
			})
		}
		return
	}
	for _, c := range a.mirror.clients {
		if c.projectSwitch {
			a.withClientView(c, func() {
				a.Toast(msg)
			})
		}
	}
}

func (a *App) projectPickerItemKey(it ModalItem) string {
	if it.Value != "" {
		return it.Value
	}
	if it.Detail != "" {
		return it.Detail
	}
	return it.Label
}

func (a *App) syncOpenProjectPickers(updateItems bool) {
	refreshModal := func(m *Modal) {
		if m == nil || m.projectMode == "" {
			return
		}
		wasLoading := m.Loading
		prevCount := len(m.Items)
		m.Loading = false
		if !updateItems {
			return
		}
		var selectedKey string
		if m.Selected >= 0 && m.Selected < len(m.Visible) {
			selectedKey = a.projectPickerItemKey(m.Visible[m.Selected])
		}
		m.Items = a.buildProjectPickerItems(m.projectMode)
		m.refilter()
		if wasLoading && m.Input == "" && prevCount <= 1 {
			m.Selected = a.initialProjectSelection(m.projectMode, m.Visible)
			return
		}
		if selectedKey != "" {
			for i, it := range m.Visible {
				if a.projectPickerItemKey(it) == selectedKey {
					m.Selected = i
					break
				}
			}
		}
	}
	refreshView := func() {
		refreshModal(a.modal)
		for _, m := range a.modalStack {
			refreshModal(m)
		}
	}
	if a.isIndependentMultiClient() && a.mirror != nil {
		for _, c := range a.mirror.clients {
			if c.view != nil && (len(c.view.modalStack) > 0 || (c.view.modal != nil && c.view.modal.projectMode != "")) {
				a.withClientView(c, refreshView)
			}
		}
		return
	}
	refreshView()
}

func (a *App) refreshProjects(remember bool) {
	if a.projectClient() == nil || a.daemon.ConfigPath() == "" {
		return
	}
	p := &a.projects
	p.remember = p.remember || remember
	if p.loading {
		p.again = true
		return
	}
	p.loading = true
	remember, p.remember = p.remember, false
	cfg, root := a.daemon.ConfigPath(), a.mgr.Root()
	previous := p.names // immutable snapshot, replaced on the UI thread
	a.spawnBG(func(ctx context.Context) {
		var saveErr error
		if remember {
			saveErr = daemon.UpdateRecentProject(cfg, root, false)
		}
		rows, err := daemon.Projects(cfg)
		names := make(map[string]string, len(rows))
		for _, row := range rows {
			name := previous[row.Root]
			if name == "" || remember {
				name = workspace.ProjectName(row.Root)
			}
			names[row.Root] = name
		}
		qualifiers := projectQualifiers(rows, names)
		if err == nil {
			err = saveErr
		}
		// Stable cycle order across daemons, independent of the last visited project.
		slices.SortStableFunc(rows, func(a, b daemon.Project) int {
			if a.Socket == "" && b.Socket == "" {
				return 0
			}
			if a.Socket == "" {
				return 1
			}
			if b.Socket == "" {
				return -1
			}
			return strings.Compare(a.Root, b.Root)
		})
		if ctx.Err() != nil {
			return
		}
		a.Post(func() {
			p.loading = false
			if err != nil {
				if p.lastError != err.Error() {
					a.toastForClient(0, "Projects: "+err.Error())
				}
				p.lastError = err.Error()
			} else {
				p.lastError = ""
			}
			updated := rows != nil || err == nil
			if updated {
				p.rows = rows
				p.names = names
				p.qualifiers = qualifiers
			}
			a.syncOpenProjectPickers(updated)
			if p.again {
				p.again = false
				a.refreshProjects(false)
			}
		})
	})
}

func (a *App) switchProject(root string) {
	c := a.projectClient()
	if c == nil || c.id != a.activeClientID {
		a.Toast("Project switching needs a local Dodo client")
		return
	}
	root = daemon.CanonicalPath(root)
	if root == a.mgr.Root() {
		return
	}
	// The directory may have been restored since the last registry refresh.
	st, err := os.Stat(root)
	if err != nil && !os.IsNotExist(err) {
		a.Toast(err.Error())
		return
	}
	missing := err != nil || !st.IsDir()
	for _, p := range a.projects.rows {
		if p.Root != root {
			continue
		}
		if missing && p.Recent {
			a.confirmRemoveMissingProject(p)
			return
		}
		if !p.Switchable() {
			a.Toast("Project unavailable or requires a daemon upgrade")
			return
		}
		break
	}
	if missing {
		a.Toast("Invalid directory: " + root)
		return
	}
	c.switchRoot = root
	a.detachReq = true
}

func (a *App) cycleProject(delta int) bool {
	if a.projectClient() == nil {
		return false
	}
	if len(a.projects.rows) == 0 {
		a.refreshProjects(false)
		a.Toast("Loading projects…")
		return true
	}
	var roots []string
	for _, p := range a.projects.rows {
		if p.Running() && p.Switchable() {
			roots = append(roots, p.Root)
		}
	}
	i := slices.Index(roots, a.mgr.Root())
	if i < 0 || len(roots) < 2 {
		a.Toast("No other running project")
		return true
	}
	a.switchProject(roots[(i+len(roots)+delta)%len(roots)])
	return true
}

func stripOuterQuotes(s string) string {
	if len(s) >= 2 {
		if (s[0] == '\'' && s[len(s)-1] == '\'') || (s[0] == '"' && s[len(s)-1] == '"') {
			return s[1 : len(s)-1]
		}
	}
	return s
}

func resolveProjectInputPath(raw, baseRoot string) (string, error) {
	s := stripOuterQuotes(strings.TrimSpace(raw))
	if s == "" {
		return "", fmt.Errorf("empty directory path")
	}
	if s == "~" || strings.HasPrefix(filepath.ToSlash(s), "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		s = filepath.Join(home, s[1:])
	}
	if !filepath.IsAbs(s) {
		s = filepath.Join(baseRoot, s)
	}
	return filepath.Clean(s), nil
}

func longestCommonPrefix(strs []string) string {
	if len(strs) == 0 {
		return ""
	}
	prefix := []rune(strs[0])
	for _, s := range strs[1:] {
		rs := []rune(s)
		n := min(len(prefix), len(rs))
		i := 0
		for i < n && prefix[i] == rs[i] {
			i++
		}
		prefix = prefix[:i]
		if len(prefix) == 0 {
			return ""
		}
	}
	return string(prefix)
}

func (a *App) projectDirSuggestions(raw, baseRoot string, rows []daemon.Project) ([]ModalItem, string) {
	byRoot := make(map[string]daemon.Project, len(rows))
	for _, p := range rows {
		byRoot[p.Root] = p
	}
	trimmed := stripOuterQuotes(strings.TrimSpace(raw))
	var scanDir, prefix string
	if trimmed == "" {
		scanDir = filepath.Dir(baseRoot)
	} else {
		hasTrailingSep := strings.HasSuffix(trimmed, "/") || strings.HasSuffix(trimmed, string(filepath.Separator))
		resolved, err := resolveProjectInputPath(trimmed, baseRoot)
		if err != nil {
			return nil, ""
		}
		if hasTrailingSep {
			scanDir = resolved
			prefix = ""
		} else {
			scanDir = filepath.Dir(resolved)
			prefix = filepath.Base(resolved)
		}
	}
	entries, err := os.ReadDir(scanDir)
	if err != nil {
		return nil, ""
	}
	prefixLower := strings.ToLower(prefix)
	showHidden := strings.HasPrefix(prefix, ".")
	cleanBase := filepath.Clean(baseRoot)
	var canonBase string
	if trimmed == "" {
		canonBase = daemon.CanonicalPath(baseRoot)
	}
	var names []string
	for _, ent := range entries {
		name := ent.Name()
		if !showHidden && strings.HasPrefix(name, ".") {
			continue
		}
		if prefix != "" && !strings.HasPrefix(strings.ToLower(name), prefixLower) {
			continue
		}
		isSymlink := ent.Type()&os.ModeSymlink != 0
		full := filepath.Join(scanDir, name)
		if !ent.IsDir() {
			if !isSymlink {
				continue
			}
			st, statErr := os.Stat(full)
			if statErr != nil || !st.IsDir() {
				continue
			}
		}
		if trimmed == "" {
			cleanFull := filepath.Clean(full)
			if cleanFull == cleanBase {
				continue
			}
			if (isSymlink || canonBase != cleanBase) && daemon.CanonicalPath(full) == canonBase {
				continue
			}
		}
		names = append(names, name)
	}
	// os.ReadDir sorts by name. The first and last matches determine the
	// common prefix even when only the first 50 rows are displayed.
	var common string
	if len(names) > 1 {
		common = longestCommonPrefix([]string{
			filepath.Join(scanDir, names[0]),
			filepath.Join(scanDir, names[len(names)-1]),
		})
	}
	if len(names) > 50 {
		names = names[:50]
	}
	items := make([]ModalItem, 0, len(names))
	for _, name := range names {
		full := filepath.Join(scanDir, name)
		canon := daemon.CanonicalPath(full)
		badge := "dir"
		tone := toneMuted
		if p, ok := byRoot[canon]; ok {
			badge, tone = a.projectBadge(p)
		}
		target := full
		items = append(items, ModalItem{
			Label:     name + "/",
			Detail:    shortenHomePath(full),
			Value:     full,
			Badge:     badge,
			BadgeTone: tone,
			Action:    func() { a.switchProject(target) },
		})
	}
	return items, common
}

func (a *App) openProject() {
	if a.projectClient() == nil {
		a.Toast("Project switching needs a local Dodo client")
		return
	}
	root := a.mgr.Root()
	userNavigated := false
	var common string
	openTarget := func(target string) {
		a.modal = nil
		a.modalStack = nil
		a.switchProject(target)
	}
	m := &Modal{
		Title:       "Open Project",
		Placeholder: "Directory path (Tab completes)…",
		Hint:        "Tab complete · ↑/↓ pick · Enter open · Esc cancel",
		mouseSelect: true,
		OnHighlight: func(_ ModalItem, idx int) {
			if idx > 0 {
				userNavigated = true
			}
		},
		OnSubmit: func(s string) {
			s = strings.TrimSpace(s)
			if s == "" {
				return
			}
			target, err := resolveProjectInputPath(s, root)
			if err != nil {
				a.Toast(err.Error())
				return
			}
			a.switchProject(target)
		},
	}
	m.OnInputChange = func(input string) {
		userNavigated = false
		m.Items, common = a.projectDirSuggestions(input, root, a.projects.rows)
		m.Visible = m.Items
		m.Selected = 0
	}
	m.OnInputChange("")
	m.OnKey = func(_ *tcell.EventKey, name string) bool {
		switch name {
		case "up", "down", "pageup", "pagedown", "ctrl+p", "ctrl+n":
			userNavigated = true
			return false
		case "tab":
			if len(m.Visible) == 0 {
				return true
			}
			var nextInput string
			if len(m.Visible) == 1 {
				nextInput = shortenHomePath(m.Visible[0].Value) + string(filepath.Separator)
			} else {
				sep := string(filepath.Separator)
				trimmed := stripOuterQuotes(strings.TrimSpace(m.Input))
				var compareBase string
				if trimmed == "" {
					compareBase = filepath.Dir(root)
					if compareBase != "" && !strings.HasSuffix(compareBase, sep) {
						compareBase += sep
					}
				} else {
					compareBase, _ = resolveProjectInputPath(m.Input, root)
					hasTrailingSep := strings.HasSuffix(trimmed, "/") || strings.HasSuffix(trimmed, sep)
					if hasTrailingSep && compareBase != "" && !strings.HasSuffix(compareBase, sep) {
						compareBase += sep
					}
				}
				if len(common) > len(compareBase) && strings.HasPrefix(common, compareBase) {
					nextInput = shortenHomePath(common)
				} else {
					idx := m.Selected
					if idx < 0 || idx >= len(m.Visible) {
						idx = 0
					}
					nextInput = shortenHomePath(m.Visible[idx].Value) + sep
				}
			}
			m.Input = nextInput
			m.textInput.SetValue(nextInput)
			m.OnInputChange(m.Input)
			return true
		case "enter":
			if userNavigated && m.Selected >= 0 && m.Selected < len(m.Visible) {
				openTarget(m.Visible[m.Selected].Value)
				return true
			}
			if strings.TrimSpace(m.Input) == "" {
				if m.Selected >= 0 && m.Selected < len(m.Visible) {
					openTarget(m.Visible[m.Selected].Value)
				}
				return true
			}
			target, err := resolveProjectInputPath(m.Input, root)
			if err != nil {
				a.Toast(err.Error())
				return true
			}
			if st, statErr := os.Stat(target); statErr != nil || !st.IsDir() {
				a.Toast("Invalid directory: " + shortenHomePath(target))
				return true
			}
			openTarget(target)
			return true
		}
		return false
	}
	a.openModal(m)
}

func (a *App) confirmStopProject(p daemon.Project) {
	name := a.projects.name(p.Root)
	lines := []string{
		shortenHomePath(p.Root),
		"All terminals and agents in this project will stop.",
		fmt.Sprintf("%d attached client(s) · %d running · %d pending", p.Status.AttachedClients, p.Status.RunningLanes, p.Status.PendingPermissions),
	}
	if p.Root == a.mgr.Root() {
		lines = append([]string{"This is the current project. Stopping it will detach this terminal."}, lines...)
	}
	a.openConfirmDetailsModal("Stop Project · "+name, lines, "Stop", func() { a.projectAction(p, false) })
}

func (a *App) confirmRemoveMissingProject(p daemon.Project) {
	a.openConfirmDetailsModal(
		"Directory Not Found",
		[]string{shortenHomePath(p.Root), "This directory no longer exists on disk."},
		"Remove",
		func() { a.projectAction(p, true) },
	)
}

func (a *App) projectAction(p daemon.Project, remove bool) {
	cfg := a.daemon.ConfigPath()
	clientID := a.activeClientID
	name := a.projects.name(p.Root)
	isCurrent := p.Root == a.mgr.Root()
	a.spawnBG(func(ctx context.Context) {
		var err error
		stopped := false
		if remove {
			err = daemon.UpdateRecentProject(cfg, p.Root, true)
		} else {
			err = daemon.RequestShutdownWithOptions(p.Socket, daemon.ShutdownOptions{KeepSession: true, Timeout: 3 * time.Second})
			if err == nil && !isCurrent && p.Socket != "" {
				for i := 0; i < 10; i++ {
					if ctx.Err() != nil {
						return
					}
					if _, pingErr := daemon.Ping(p.Socket, 100*time.Millisecond); pingErr != nil {
						stopped = true
						break
					}
					select {
					case <-ctx.Done():
						return
					case <-time.After(100 * time.Millisecond):
					}
				}
			}
		}
		if ctx.Err() != nil {
			return
		}
		a.Post(func() {
			if err != nil {
				a.toastForClient(clientID, err.Error())
			} else if remove {
				a.toastForClient(clientID, "Removed "+name+" from recent")
			} else if stopped {
				a.toastForClient(clientID, "Stopped "+name)
			} else {
				a.toastForClient(clientID, "Stopping "+name)
			}
			a.refreshProjects(false)
		})
	})
}

const (
	switchProjects = "Switch Project"
	stopProjects   = "Stop Project"
	forgetProjects = "Remove from Recent"
)

func projectActionPriority(p daemon.Project) int {
	switch {
	case p.Status.PendingPermissions > 0:
		return 0
	case p.Status.AgentErrors > 0:
		return 1
	case p.Status.RunningLanes > 0:
		return 2
	case p.Status.UnreadDone > 0:
		return 3
	default:
		return 4
	}
}

func sortedProjectsForPicker(rows []daemon.Project, currentRoot string) []daemon.Project {
	sorted := slices.Clone(rows)
	rank := func(p daemon.Project) int {
		switch {
		case p.Root == currentRoot:
			return 0
		case p.Running():
			return 1
		case !p.Missing:
			return 2
		default:
			return 3
		}
	}
	recentRank := func(p daemon.Project) int {
		if p.Recent && p.RecentIndex >= 0 {
			return p.RecentIndex
		}
		return 1 << 30
	}
	slices.SortStableFunc(sorted, func(x, y daemon.Project) int {
		if rx, ry := rank(x), rank(y); rx != ry {
			return rx - ry
		}
		if rank(x) == 1 {
			if px, py := projectActionPriority(x), projectActionPriority(y); px != py {
				return px - py
			}
		}
		if mx, my := recentRank(x), recentRank(y); mx != my {
			return mx - my
		}
		return strings.Compare(x.Root, y.Root)
	})
	return sorted
}

func (a *App) otherProjectsAttention() (string, badgeTone) {
	var pending, errs, done, running int
	current := a.mgr.Root()
	for _, p := range a.projects.rows {
		if p.Root == current || !p.Running() {
			continue
		}
		pending += p.Status.PendingPermissions
		errs += p.Status.AgentErrors
		done += p.Status.UnreadDone
		running += p.Status.RunningLanes
	}
	pick := func(u, v string) string {
		if a.ascii {
			return v
		}
		return u
	}
	switch {
	case pending > 0:
		return fmt.Sprintf("!%d", pending), toneWarning
	case errs > 0:
		return fmt.Sprintf("%s%d", pick("×", "x"), errs), toneDanger
	case done > 0:
		return fmt.Sprintf("%s%d", pick("✓", "+"), done), toneSuccess
	case running > 0:
		return fmt.Sprintf("%s%d", pick("●", "*"), running), toneInfo
	default:
		return "", toneDefault
	}
}

func (a *App) projectDropdownOpenAt(x, y int) bool {
	return a.modal != nil && a.modal.Dropdown && a.modal.projectMode == switchProjects && a.modal.Anchor != nil && a.modal.Anchor.X == x && a.modal.Anchor.Y == y
}

func (a *App) drawTopBarProjectButton(x, y, maxW int) int {
	if maxW < 4 {
		return 0
	}
	open := a.projectDropdownOpenAt(x, y)
	arrow := " ▾"
	if open {
		arrow = " ▴"
	}
	if a.ascii {
		if open {
			arrow = " ^"
		} else {
			arrow = " v"
		}
	}
	arrowW := displayWidth(arrow)

	attnText, attnTone := a.otherProjectsAttention()
	badgeW := 0
	if attnText != "" && maxW >= displayWidth(attnText)+arrowW+5 {
		badgeW = 1 + displayWidth(attnText)
	} else {
		attnText = ""
	}
	nameAvail := max(2, maxW-badgeW-arrowW)
	name := a.fit(a.projects.name(a.mgr.Root()), nameAvail)
	nameW := displayWidth(name)
	rectW := maxW
	rect := core.Rect{X: x, Y: y, W: rectW, H: 1}
	baseSt := a.styles.Chrome.Foreground(a.palette.Accent).Bold(true)
	if open {
		baseSt = a.styles.Raised.Foreground(a.palette.Accent).Bold(true)
		a.fill(rect, baseSt)
	}
	cx := x
	cx += a.put(cx, y, nameW, name, baseSt)
	if attnText != "" {
		cx += a.put(cx, y, 1, " ", baseSt)
		cx += a.put(cx, y, displayWidth(attnText), attnText, a.badgeToneStyle(baseSt, attnTone))
	}
	a.put(cx, y, arrowW, arrow, baseSt)
	a.registerClick(rect, func() { a.openProjectDropdown(rect) })
	a.registerRightClick(rect, func() { a.openCurrentProjectContextMenu(rect) })
	return rectW
}

func (a *App) openCurrentProjectContextMenu(anchor core.Rect) {
	anchorCopy := anchor
	root := a.mgr.Root()
	items := []ModalItem{
		{
			Label:  "Open Project…",
			Detail: "Browse or enter another directory",
			Action: a.openProject,
		},
		{
			Label:  "Switch Project…",
			Detail: "Search running and recent projects",
			Badge:  a.shortcutBadge("project.switch", ""),
			Action: func() { a.projectPicker(switchProjects) },
		},
		{
			Label:  "Copy Project Path",
			Detail: shortenHomePath(root),
			Action: func() { a.copyToClipboard(root, "project path") },
		},
		{
			Label:   "Stop Current Project",
			warning: true,
			Detail:  "Stop daemon and detach this terminal",
			Action: func() {
				for _, p := range a.projects.rows {
					if p.Root == root && p.Running() {
						a.confirmStopProject(p)
						return
					}
				}
				a.RequestQuit()
			},
		},
	}
	a.openModal(&Modal{
		Title:       a.projects.name(root),
		Dropdown:    true,
		Anchor:      &anchorCopy,
		mouseSelect: true,
		Items:       items,
	})
}

func (a *App) openProjectItemContextMenu(anchor core.Rect, p daemon.Project) {
	anchorCopy := anchor
	current := p.Root == a.mgr.Root()
	var items []ModalItem
	if !current && !p.Missing {
		items = append(items, ModalItem{
			Label:  "Switch to Project",
			Detail: shortenHomePath(p.Root),
			Action: func() { a.switchProject(p.Root) },
		})
	}
	if p.Running() {
		items = append(items, ModalItem{
			Label:   "Stop Project…",
			warning: true,
			Detail:  "Stop daemon, terminals, and agents",
			Action:  func() { a.confirmStopProject(p) },
		})
	}
	if p.Recent {
		items = append(items, ModalItem{
			Label:  "Remove from Recent",
			Detail: "Forget this entry from history",
			Action: func() { a.projectAction(p, true) },
		})
	}
	items = append(items, ModalItem{
		Label:  "Copy Path",
		Detail: shortenHomePath(p.Root),
		Action: func() { a.copyToClipboard(p.Root, "project path") },
	})
	a.openModal(&Modal{
		Title:       a.projects.name(p.Root),
		Dropdown:    true,
		Anchor:      &anchorCopy,
		mouseSelect: true,
		Items:       items,
	})
}

func (a *App) initialProjectSelection(mode string, items []ModalItem) int {
	if mode != switchProjects || len(items) == 0 {
		return 0
	}
	byRoot := make(map[string]daemon.Project, len(a.projects.rows))
	for _, p := range a.projects.rows {
		byRoot[p.Root] = p
	}
	for i, it := range items {
		if it.Active || it.Value == "" {
			continue
		}
		if p, ok := byRoot[it.Value]; ok && !p.Missing && p.Switchable() {
			return i
		}
	}
	for i, it := range items {
		if it.Value == "" {
			return i
		}
	}
	return 0
}

func (a *App) buildProjectPickerItems(mode string) []ModalItem {
	rows := sortedProjectsForPicker(a.projects.rows, a.mgr.Root())
	var items []ModalItem
	for _, p := range rows {
		if mode == stopProjects && !p.Running() || mode == forgetProjects && !p.Recent {
			continue
		}
		current := p.Root == a.mgr.Root()
		badge, tone := a.projectBadge(p)
		if current {
			switch tone {
			case toneWarning, toneDanger:
				badge = "Current · " + badge
			case toneMuted:
				badge = "Current"
				tone = toneSuccess
			default:
				badge = "Current · " + badge
			}
		}
		label := a.projects.name(p.Root)
		if q := a.projects.qualifiers[p.Root]; q != "" {
			label += a.dotSep() + q
		}
		proj := p
		var onRightClick func(core.Rect)
		if mode == switchProjects {
			onRightClick = func(anchor core.Rect) {
				a.openProjectItemContextMenu(anchor, proj)
			}
		}
		items = append(items, ModalItem{
			Label:        label,
			Detail:       shortenHomePath(proj.Root),
			Value:        proj.Root,
			Badge:        badge,
			BadgeTone:    tone,
			Active:       current,
			OnRightClick: onRightClick,
			Action: func() {
				switch mode {
				case stopProjects:
					a.confirmStopProject(proj)
				case forgetProjects:
					a.projectAction(proj, true)
				default:
					a.switchProject(proj.Root)
				}
			},
		})
	}
	if mode == switchProjects {
		items = append(items, ModalItem{Label: "+ Open Project…", BadgeTone: toneAccent, Action: a.openProject})
	}
	return items
}

func (a *App) projectPicker(mode string) {
	a.openProjectPicker(mode, nil)
}

func (a *App) openProjectDropdown(anchor core.Rect) {
	a.openProjectPicker(switchProjects, &anchor)
}

func (a *App) openProjectPicker(mode string, anchor *core.Rect) {
	if a.projectClient() == nil {
		return
	}
	a.refreshProjects(false)
	items := a.buildProjectPickerItems(mode)
	if len(items) == 0 && !a.projects.loading {
		a.Toast("No matching projects")
		return
	}
	selected := a.initialProjectSelection(mode, items)
	var anchorCopy *core.Rect
	if anchor != nil {
		c := *anchor
		anchorCopy = &c
	}
	hint := "↑/↓ navigate · Enter select · Esc cancel"
	var onKey func(*tcell.EventKey, string) bool
	if mode == switchProjects {
		if anchorCopy != nil {
			hint = "Enter switch · Ctrl+X stop/remove · Esc close"
		} else {
			hint = "↑/↓ navigate · Enter switch · Ctrl+X stop/remove · Esc cancel"
		}
		onKey = func(_ *tcell.EventKey, name string) bool {
			if name != "ctrl+x" || a.modal == nil {
				return false
			}
			m := a.modal
			if m.Selected < 0 || m.Selected >= len(m.Visible) {
				return true
			}
			root := m.Visible[m.Selected].Value
			if root == "" {
				return true
			}
			for _, p := range a.projects.rows {
				if p.Root != root {
					continue
				}
				if p.Running() {
					a.inModalAction = true
					a.confirmStopProject(p)
					a.inModalAction = false
					if a.modal != nil && a.modal != m {
						a.modalStack = append(a.modalStack, m)
					}
				} else if p.Recent {
					a.projectAction(p, true)
				}
				return true
			}
			return true
		}
	}
	a.openModal(&Modal{
		projectMode: mode,
		Title:       mode,
		Filterable:  true,
		Loading:     len(a.projects.rows) == 0 && a.projects.loading,
		Placeholder: "Search projects…",
		Hint:        hint,
		Dropdown:    anchorCopy != nil,
		Anchor:      anchorCopy,
		mouseSelect: true,
		Selected:    selected,
		OnKey:       onKey,
		Items:       items,
	})
}

func (a *App) projectBadge(p daemon.Project) (string, badgeTone) {
	s := p.Status
	pick := func(u, v string) string {
		if a.ascii {
			return v
		}
		return u
	}
	switch {
	case p.Missing:
		return "? Missing", toneWarning
	case p.Unavailable:
		return "? Unavailable", toneWarning
	case !p.Running():
		return pick("○", "-") + " Stopped", toneMuted
	case !p.Switchable():
		return "? Upgrade", toneWarning
	case s.PendingPermissions > 0:
		return fmt.Sprintf("!%d pending", s.PendingPermissions), toneWarning
	case s.AgentErrors > 0:
		unit := "errors"
		if s.AgentErrors == 1 {
			unit = "error"
		}
		return fmt.Sprintf("%s%d %s", pick("×", "x"), s.AgentErrors, unit), toneDanger
	case s.RunningLanes > 0:
		return fmt.Sprintf("%s%d active", pick("●", "*"), s.RunningLanes), toneInfo
	case s.UnreadDone > 0:
		return fmt.Sprintf("%s%d done", pick("✓", "+"), s.UnreadDone), toneSuccess
	default:
		return pick("●", "*") + " Idle", toneMuted
	}
}
