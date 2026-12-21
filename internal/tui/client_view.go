package tui

import (
	"maps"
	"slices"
	"time"

	"dodo/internal/core"
	"dodo/internal/daemon"
	"github.com/gdamore/tcell/v3"
	"github.com/rivo/uniseg"
)

// clientFrameSurface implements renderSurface for a single attachedClient in
// grouped-session independent view mode, pushing immutable frameSnapshots into
// that client's non-blocking renderLoop (or directly to c.screen in sync tests).
type clientFrameSurface struct {
	client      *attachedClient
	viewW       int
	viewH       int
	groupCount  int
	policyLabel string

	marginStyle tcell.Style
	borderStyle tcell.Style
	mutedStyle  tcell.Style
	ascii       bool

	fillRune      rune
	fillStyle     tcell.Style
	cells         []frameCell
	cursorVisible bool
	cursorX       int
	cursorY       int
	cursorStyle   tcell.CursorStyle
	cursorColors  []tcell.Color
}

var _ renderSurface = (*clientFrameSurface)(nil)

func newClientFrameSurface(c *attachedClient) *clientFrameSurface {
	return &clientFrameSurface{
		client:      c,
		fillRune:    ' ',
		policyLabel: "independent",
		groupCount:  1,
	}
}

func (s *clientFrameSurface) configure(viewW, viewH, groupCount int, policy string, marginSt, borderSt, mutedSt tcell.Style, ascii bool) {
	s.viewW = max(1, viewW)
	s.viewH = max(1, viewH)
	s.groupCount = max(1, groupCount)
	s.policyLabel = policy
	s.marginStyle = marginSt
	s.borderStyle = borderSt
	s.mutedStyle = mutedSt
	s.ascii = ascii
	want := s.viewW * s.viewH
	if len(s.cells) != want {
		s.cells = make([]frameCell, want)
	}
}

func (s *clientFrameSurface) Size() (int, int) { return s.viewW, s.viewH }

func (s *clientFrameSurface) Fill(ch rune, style tcell.Style) {
	s.fillRune = ch
	s.fillStyle = style
	want := s.viewW * s.viewH
	if len(s.cells) != want {
		s.cells = make([]frameCell, want)
	}
	fc := frameCell{str: string(ch), style: style, width: 1}
	for i := range s.cells {
		s.cells[i] = fc
	}
}

func (s *clientFrameSurface) FillArea(x, y, w, h int, ch rune, style tcell.Style) {
	if x < 0 {
		w += x
		x = 0
	}
	if y < 0 {
		h += y
		y = 0
	}
	if x+w > s.viewW {
		w = s.viewW - x
	}
	if y+h > s.viewH {
		h = s.viewH - y
	}
	if w <= 0 || h <= 0 {
		return
	}
	fc := frameCell{str: string(ch), style: style, width: 1}
	for row := y; row < y+h; row++ {
		off := row * s.viewW
		for col := x; col < x+w; col++ {
			s.cells[off+col] = fc
		}
	}
}

func (s *clientFrameSurface) Put(x, y int, str string, style tcell.Style) (string, int) {
	if x < 0 || y < 0 || x >= s.viewW || y >= s.viewH {
		return "", 0
	}
	gw := 1
	rem := ""
	cellStr := str
	if len(str) == 0 {
		cellStr = " "
	} else if !fastSingleWidthGlyph(str) {
		g := uniseg.NewGraphemes(str)
		if g.Next() {
			cellStr = g.Str()
			gw = max(1, g.Width())
			if x+gw > s.viewW {
				return "", 0
			}
			rem = str[len(cellStr):]
		}
	}
	idx := y*s.viewW + x
	if s.cells[idx].width == 0 && x > 0 {
		s.cells[idx-1] = frameCell{str: " ", style: s.fillStyle, width: 1}
	} else if s.cells[idx].width == 2 && x+1 < s.viewW {
		s.cells[idx+1] = frameCell{str: " ", style: s.fillStyle, width: 1}
	}
	s.cells[idx] = frameCell{str: cellStr, style: style, width: uint8(min(2, gw))}
	if gw == 2 && x+1 < s.viewW {
		if s.cells[idx+1].width == 2 && x+2 < s.viewW {
			s.cells[idx+2] = frameCell{str: " ", style: s.fillStyle, width: 1}
		}
		s.cells[idx+1] = frameCell{width: 0}
	}
	return rem, gw
}

func (s *clientFrameSurface) Get(x, y int) (string, tcell.Style, int) {
	if x < 0 || y < 0 || x >= s.viewW || y >= s.viewH {
		return "", tcell.StyleDefault, 0
	}
	idx := y*s.viewW + x
	if idx < 0 || idx >= len(s.cells) {
		return "", tcell.StyleDefault, 0
	}
	c := s.cells[idx]
	return c.str, c.style, int(c.width)
}

func (s *clientFrameSurface) HideCursor() { s.cursorVisible = false }

func (s *clientFrameSurface) ShowCursor(x, y int) {
	if x < 0 || y < 0 || x >= s.viewW || y >= s.viewH {
		s.cursorVisible = false
		return
	}
	s.cursorVisible = true
	s.cursorX = x
	s.cursorY = y
}

func (s *clientFrameSurface) SetCursorStyle(cs tcell.CursorStyle, color ...tcell.Color) {
	s.cursorStyle = cs
	s.cursorColors = append(s.cursorColors[:0], color...)
}

func (s *clientFrameSurface) present(forceSync bool) {
	if s.client == nil || s.viewW <= 0 || s.viewH <= 0 || len(s.cells) != s.viewW*s.viewH {
		return
	}
	cellsCopy := make([]frameCell, len(s.cells))
	copy(cellsCopy, s.cells)
	var colorsCopy []tcell.Color
	if len(s.cursorColors) > 0 {
		colorsCopy = append([]tcell.Color(nil), s.cursorColors...)
	}
	snap := &frameSnapshot{
		viewW:         s.viewW,
		viewH:         s.viewH,
		clientCount:   s.groupCount,
		policyLabel:   s.policyLabel,
		fillRune:      s.fillRune,
		fillStyle:     s.fillStyle,
		marginStyle:   s.marginStyle,
		borderStyle:   s.borderStyle,
		mutedStyle:    s.mutedStyle,
		ascii:         s.ascii,
		cells:         cellsCopy,
		cursorVisible: s.cursorVisible,
		cursorX:       s.cursorX,
		cursorY:       s.cursorY,
		cursorStyle:   s.cursorStyle,
		cursorColors:  colorsCopy,
	}
	if s.client.asyncRender {
		s.client.enqueueFrame(snap, forceSync)
		return
	}
	renderSnapshotToScreen(s.client.screen, snap, forceSync)
}

func (s *clientFrameSurface) Show() { s.present(false) }
func (s *clientFrameSurface) Sync() { s.present(true) }

// clientView stores independent per-client navigation, focus, modal, sidebar,
// geometry, and workspace/tab view selection for Zellij / tmux grouped-session
// style multi-client sessions (Client A views WS 1 while Client B views WS 2).
type clientView struct {
	sidebarExpanded    map[int]bool
	sidebarTabExpanded map[sidebarTabKey]bool

	wsID                int
	tabByWS             map[int]int
	focus               FocusTarget
	sidebarOpen         bool
	sidebarManual       bool
	sidebarWidth        int
	sidebarIdx          int
	sidebarScroll       int
	sidebarFollowCursor bool
	sidebarListRect     core.Rect
	sidebarTotalRows    int
	zen                 bool
	recentViews         [4]int
	launcher            launcherState
	sidebarMode         sidebarMode
	sidebarAnchor       sidebarSelection
	modal               *Modal
	modalStack          []*Modal
	formModal           *FormModal
	paneReturn          notificationReturn
	toast               string
	toastUntil          time.Time
	topBarRect          core.Rect
	tabStripEndX        int
	sidebarRect         core.Rect
	sidebarDivider      core.Rect
	canvasRect          core.Rect
	bottomBarRect       core.Rect
	dividers            []core.Divider
	groupRailDividers   []groupRailDividerHit
	groupViews          map[int]*groupPaneView
	clicks              []clickTarget
	rightClicks         []clickTarget
	doubleClicks        []clickTarget
	scrollbars          []scrollbarTarget
	tabHits             []tabDragHit
	paneHeaders         []paneHeaderHit
	popupClicks         []clickTarget
	paneRects           map[int]core.Rect
	paneContentRects    map[int]core.Rect
	surface             *clientFrameSurface
}

func (a *App) ensureClientView(c *attachedClient) *clientView {
	if c == nil {
		return nil
	}
	if c.view == nil {
		wsID, tabID := a.mgr.ActiveViewContext()
		c.view = &clientView{
			wsID:                wsID,
			tabByWS:             map[int]int{wsID: tabID},
			focus:               a.focus,
			sidebarOpen:         a.sidebarOpen,
			sidebarWidth:        a.sidebarWidth,
			sidebarFollowCursor: true,
			surface:             newClientFrameSurface(c),
		}
	}
	if c.view.groupViews == nil {
		c.view.groupViews = make(map[int]*groupPaneView)
	}
	if c.view.sidebarExpanded == nil {
		c.view.sidebarExpanded = map[int]bool{}
	}
	if c.view.sidebarTabExpanded == nil {
		c.view.sidebarTabExpanded = map[sidebarTabKey]bool{}
	}
	if c.view.tabByWS == nil {
		c.view.tabByWS = map[int]int{}
	}
	if c.view.surface == nil {
		c.view.surface = newClientFrameSurface(c)
	}
	return c.view
}

func (cv *clientView) projectView() *daemon.ProjectView {
	state := &daemon.ProjectView{
		Tabs:          maps.Clone(cv.tabByWS),
		Focus:         uint8(cv.focus),
		SidebarOpen:   cv.sidebarOpen,
		SidebarManual: cv.sidebarManual,
		SidebarWidth:  cv.sidebarWidth,
		SidebarIndex:  cv.sidebarIdx,
		Agents:        cv.sidebarMode == sidebarAgents, Groups: cv.sidebarMode == sidebarGroups,
		Expanded:     maps.Clone(cv.sidebarExpanded),
		ExpandedTabs: map[int][]int{},
		Zen:          cv.zen,
	}
	for key, open := range cv.sidebarTabExpanded {
		if open {
			state.ExpandedTabs[key.wsID] = append(state.ExpandedTabs[key.wsID], key.tabID)
		}
	}
	return state
}

// Ignore closed tabs and workspaces. A different client may have changed the
// layout while this client was attached to another project.
func (a *App) restoreProjectView(c *attachedClient, conn daemon.AttachConnection) {
	cv := a.ensureClientView(c)
	state := conn.ProjectView
	if state != nil {
		cv.sidebarOpen, cv.sidebarManual = state.SidebarOpen, state.SidebarManual
		cv.sidebarWidth = min(sidebarMaxWidth, max(0, state.SidebarWidth))
		cv.sidebarIdx = max(0, state.SidebarIndex)
		cv.zen = state.Zen
		cv.sidebarMode = sidebarSpaces
		if state.Groups {
			cv.sidebarMode = sidebarGroups
		} else if state.Agents {
			cv.sidebarMode = sidebarAgents
		}
		for _, ws := range a.mgr.WorkspaceStatuses() {
			id := ws.WorkspaceID
			if state.Expanded[id] {
				cv.sidebarExpanded[id] = true
			}
			for _, tab := range ws.Tabs {
				if state.Tabs[id] == tab.ID {
					cv.tabByWS[id] = tab.ID
				}
				if slices.Contains(state.ExpandedTabs[id], tab.ID) {
					cv.sidebarTabExpanded[sidebarTabKey{id, tab.ID}] = true
				}
			}
		}
	}
	if conn.ViewWorkspace <= 0 || conn.ViewTab <= 0 {
		return
	}
	vs := a.mgr.ViewSnapshotFor(conn.ViewWorkspace, conn.ViewTab)
	if vs.WSID != conn.ViewWorkspace || vs.TabID != conn.ViewTab {
		return
	}
	cv.wsID = vs.WSID
	cv.tabByWS[vs.WSID] = vs.TabID
	if state != nil && FocusTarget(state.Focus) <= FocusSidebar {
		cv.focus = FocusTarget(state.Focus)
	}
}

func (a *App) isIndependentMultiClient() bool {
	return a.mirror != nil && a.cfg.MultiClientMode == "independent"
}

// computeGroupViewport computes c's effective viewport in independent-view mode.
// If c is the only client viewing (wsID, tabID), it renders at its full native
// terminal size with zero conflict. If multiple clients view the same tab,
// windowSizePolicy (smallest | latest) negotiates a shared tab viewport so the
// underlying PTYs never thrash SIGWINCH across frames.
func (a *App) computeGroupViewport(target *attachedClient) (viewW, viewH, groupCount int) {
	if target == nil {
		return 80, 24, 1
	}
	if !target.asyncRender && target.screen != nil {
		w, h := target.screen.Size()
		target.width, target.height = max(1, w), max(1, h)
	}
	tv := a.ensureClientView(target)
	targetWS := tv.wsID
	targetTab := tv.tabByWS[targetWS]

	var peers []*attachedClient
	for _, c := range a.mirror.clients {
		if c == nil {
			continue
		}
		if !c.asyncRender && c.screen != nil {
			w, h := c.screen.Size()
			c.width, c.height = max(1, w), max(1, h)
		}
		cv := a.ensureClientView(c)
		if cv.wsID == targetWS && cv.tabByWS[cv.wsID] == targetTab {
			peers = append(peers, c)
		}
	}
	if len(peers) <= 1 {
		return max(1, target.width), max(1, target.height), 1
	}
	if a.cfg.WindowSizePolicy == "latest" {
		for _, p := range peers {
			if p.id == a.mirror.lastActiveID {
				return max(1, p.width), max(1, p.height), len(peers)
			}
		}
		last := peers[len(peers)-1]
		return max(1, last.width), max(1, last.height), len(peers)
	}
	minW, minH := peers[0].width, peers[0].height
	for _, p := range peers[1:] {
		if p.width < minW {
			minW = p.width
		}
		if p.height < minH {
			minH = p.height
		}
	}
	return max(1, minW), max(1, minH), len(peers)
}

// currentView resolves the active (workspace, tab) context read-only without
// mutating shared WorkspaceManager state.
func (a *App) currentView() core.ViewSnapshot {
	if a.inDrawFrame && a.curView.WS != nil {
		return a.curView
	}
	if a.mgr == nil {
		return core.ViewSnapshot{}
	}
	if a.viewOverride {
		return a.mgr.ViewSnapshotFor(a.viewWSID, a.viewTabID)
	}
	return a.mgr.ViewSnapshotFor(0, 0)
}

func (a *App) currentWorkspace() *core.Workspace {
	return a.currentView().WS
}

func (a *App) currentPane() *core.Pane {
	return a.currentView().ActivePane
}

func (a *App) currentWorkspaceTabs() (int, []core.WorkspaceTabStatus) {
	if a.mgr == nil {
		return 0, nil
	}
	if a.viewOverride {
		return a.mgr.WorkspaceTabsFor(a.viewWSID, a.viewTabID)
	}
	return a.mgr.WorkspaceTabs()
}

func (a *App) viewScope() (wsID, tabID int) {
	if a.viewOverride {
		return a.viewWSID, a.viewTabID
	}
	return 0, 0
}

// paneRect returns the rendered outer rect for pane p in the current client's view.
// In independent multi-client mode, per-client paneRects prevent concurrent clients
// viewing different tabs or viewport sizes from clobbering each other's hitboxes.
func (a *App) paneRect(p *core.Pane) core.Rect {
	if p == nil {
		return core.Rect{}
	}
	if a.viewOverride && a.paneRects != nil {
		return a.paneRects[p.ID]
	}
	return p.Rect
}

func (a *App) focusPane(paneID int) bool {
	if a.viewOverride {
		return a.mgr.FocusPaneInTab(paneID)
	}
	return a.mgr.FocusPane(paneID)
}

func (a *App) restorePane(paneID int) bool {
	if a.viewOverride {
		return a.mgr.RestorePaneInTab(paneID)
	}
	return a.mgr.RestorePane(paneID)
}

func (a *App) focusKind(kind core.PaneKind) *core.Pane {
	wsID, tabID := a.viewScope()
	return a.mgr.FocusKindIn(wsID, tabID, kind, a.compactCompanion())
}

func (a *App) paneState(kind core.PaneKind) core.PaneVisibility {
	wsID, tabID := a.viewScope()
	return a.mgr.PaneStateFor(wsID, tabID, kind)
}

func (a *App) hiddenPanes() []core.HiddenPane {
	wsID, tabID := a.viewScope()
	return a.mgr.HiddenPanesFor(wsID, tabID)
}

func (a *App) addTerminalTab() *core.TerminalTab {
	wsID, tabID := a.viewScope()
	return a.mgr.AddTerminalTabIn(wsID, tabID)
}

func (a *App) breakPane(paneID int, title string) (*core.WorkspaceTab, error) {
	tab, err := a.mgr.BreakPaneIn(paneID, title, !a.viewOverride)
	if err != nil {
		return nil, err
	}
	if a.viewOverride && tab != nil {
		a.viewTabID = tab.ID
	}
	return tab, nil
}

func (a *App) joinPane(srcID, dstID int, axis core.SplitAxis, ratio float64, before bool) error {
	dstTabID, err := a.mgr.JoinPaneIn(srcID, dstID, axis, ratio, before, !a.viewOverride)
	if err != nil {
		return err
	}
	if a.viewOverride && dstTabID > 0 {
		a.viewTabID = dstTabID
	}
	return nil
}

func (a *App) movePaneToRootSplit(srcID, dstWSID, dstTabID int, axis core.SplitAxis, ratio float64, before bool) error {
	resTabID, err := a.mgr.MovePaneToRootSplitIn(srcID, dstWSID, dstTabID, axis, ratio, before, !a.viewOverride)
	if err != nil {
		return err
	}
	if a.viewOverride && resTabID > 0 {
		a.viewTabID = resTabID
	}
	return nil
}

func (a *App) mergeTabIntoPane(wsID, srcTabID, dstTabID, dstPaneID int, axis core.SplitAxis, ratio float64, before bool) error {
	resTabID, err := a.mgr.MergeTabIntoPaneIn(wsID, srcTabID, dstTabID, dstPaneID, axis, ratio, before, !a.viewOverride)
	if err != nil {
		return err
	}
	if a.viewOverride && resTabID > 0 {
		a.viewTabID = resTabID
	}
	return nil
}

func (a *App) switchWorkspaceByID(wsID int) {
	if a.viewOverride {
		vs := a.mgr.ViewSnapshotFor(wsID, 0)
		if vs.WS != nil {
			a.viewWSID = vs.WSID
			a.viewTabID = vs.TabID
			a.SyncFocusWithActivePane()
		}
		return
	}
	if a.mgr.SwitchWorkspaceByID(wsID) {
		a.SyncFocusWithActivePane()
	}
}

func (a *App) switchWorkspaceByIndex(slot int) bool {
	if a.viewOverride {
		wsID := a.mgr.WorkspaceIDAtSlot(slot)
		if wsID == 0 {
			return false
		}
		a.switchWorkspaceByID(wsID)
		return true
	}
	if a.mgr.SwitchWorkspaceByIndex(slot) {
		a.SyncFocusWithActivePane()
		return true
	}
	return false
}

// withClientView swaps App's single-threaded per-client view context to c's
// independent view for the duration of fn WITHOUT mutating shared
// WorkspaceManager activeWSID or ws.WorkspaceTab, then saves navigation/modal
// updates back onto c.view.
func (a *App) withClientView(c *attachedClient, fn func()) {
	if c == nil {
		fn()
		return
	}
	cv := a.ensureClientView(c)
	vw, vh, groupCount := a.computeGroupViewport(c)
	policy := a.cfg.WindowSizePolicy
	if groupCount <= 1 {
		policy = "independent"
	}
	cv.surface.configure(vw, vh, groupCount, policy, a.styles.Surface, a.styles.Border, a.styles.Surface.Foreground(a.palette.Muted), c.ascii)

	// Save App global view fields.
	savedActiveClientID := a.activeClientID
	savedViewOverride := a.viewOverride
	savedViewWSID := a.viewWSID
	savedViewTabID := a.viewTabID
	savedCurView := a.curView
	savedScreen := a.screen
	savedASCII := a.ascii
	savedFocus := a.focus
	savedSideOpen := a.sidebarOpen
	savedSideManual := a.sidebarManual
	savedSideW := a.sidebarWidth
	savedExpanded, savedTabs := a.sidebarExpanded, a.sidebarTabExpanded
	savedSideIdx, savedMode := a.sidebarIdx, a.sidebarMode
	savedSideScroll, savedFollowCursor := a.sidebarScroll, a.sidebarFollowCursor
	savedSideListRect, savedSideTotal := a.sidebarListRect, a.sidebarTotalRows
	savedRecent, savedLauncher := a.recentViews, a.launcher
	savedZen, savedAnchor := a.zen, a.sidebarAnchor
	savedModal := a.modal
	savedModalStack := a.modalStack
	savedFormModal := a.formModal
	savedReturn := a.paneReturn
	savedToast := a.toast
	savedToastUntil := a.toastUntil
	savedTop := a.topBarRect
	savedTabStripEndX := a.tabStripEndX
	savedSideRect := a.sidebarRect
	savedSideDiv := a.sidebarDivider
	savedCanvas := a.canvasRect
	savedBot := a.bottomBarRect
	savedDivs := a.dividers
	savedGroupViews := a.groupViews
	savedGroupRailDivs := a.groupRailDividers
	savedClicks := a.clicks
	savedRightClicks := a.rightClicks
	savedDoubleClicks := a.doubleClicks
	savedScrollbars := a.scrollbars
	savedTabHits := a.tabHits
	savedPaneHeaders := a.paneHeaders
	savedPopupClicks := a.popupClicks
	savedPaneRects := a.paneRects
	savedPaneContentRects := a.paneContentRects

	// Load client's independent read-only view selector (zero manager mutation).
	a.activeClientID = c.id
	a.viewOverride = true
	a.viewWSID = cv.wsID
	a.viewTabID = cv.tabByWS[cv.wsID]
	a.screen = cv.surface
	a.ascii = c.ascii
	a.focus = cv.focus
	a.sidebarOpen = cv.sidebarOpen
	a.sidebarManual = cv.sidebarManual
	a.sidebarWidth = cv.sidebarWidth
	a.sidebarExpanded, a.sidebarTabExpanded = cv.sidebarExpanded, cv.sidebarTabExpanded
	a.sidebarIdx, a.sidebarMode = cv.sidebarIdx, cv.sidebarMode
	a.sidebarScroll, a.sidebarFollowCursor = cv.sidebarScroll, cv.sidebarFollowCursor
	a.sidebarListRect, a.sidebarTotalRows = cv.sidebarListRect, cv.sidebarTotalRows
	a.recentViews, a.launcher = cv.recentViews, cv.launcher
	a.zen, a.sidebarAnchor = cv.zen, cv.sidebarAnchor
	a.modal = cv.modal
	a.modalStack = cv.modalStack
	a.formModal = cv.formModal
	a.paneReturn = cv.paneReturn
	a.toast = cv.toast
	a.toastUntil = cv.toastUntil
	a.topBarRect = cv.topBarRect
	a.tabStripEndX = cv.tabStripEndX
	a.sidebarRect = cv.sidebarRect
	a.sidebarDivider = cv.sidebarDivider
	a.canvasRect = cv.canvasRect
	a.bottomBarRect = cv.bottomBarRect
	a.dividers = cv.dividers
	a.groupViews = cv.groupViews
	a.groupRailDividers = cv.groupRailDividers
	a.clicks = cv.clicks
	a.rightClicks = cv.rightClicks
	a.doubleClicks = cv.doubleClicks
	a.scrollbars = cv.scrollbars
	a.tabHits = cv.tabHits
	a.paneHeaders = cv.paneHeaders
	a.popupClicks = cv.popupClicks
	a.paneRects = cv.paneRects
	a.paneContentRects = cv.paneContentRects

	fn()

	// Persist client's updated view context back to cv (read-only resolution).
	resolved := a.mgr.ViewSnapshotFor(a.viewWSID, a.viewTabID)
	if resolved.WS != nil {
		cv.wsID = resolved.WSID
		cv.tabByWS[resolved.WSID] = resolved.TabID
	}
	cv.focus = a.focus
	cv.sidebarOpen = a.sidebarOpen
	cv.sidebarManual = a.sidebarManual
	cv.sidebarWidth = a.sidebarWidth
	cv.sidebarExpanded, cv.sidebarTabExpanded = a.sidebarExpanded, a.sidebarTabExpanded
	cv.sidebarIdx, cv.sidebarMode = a.sidebarIdx, a.sidebarMode
	cv.sidebarScroll, cv.sidebarFollowCursor = a.sidebarScroll, a.sidebarFollowCursor
	cv.sidebarListRect, cv.sidebarTotalRows = a.sidebarListRect, a.sidebarTotalRows
	cv.recentViews, cv.launcher = a.recentViews, a.launcher
	cv.zen, cv.sidebarAnchor = a.zen, a.sidebarAnchor
	cv.modal = a.modal
	cv.modalStack = a.modalStack
	cv.formModal = a.formModal
	cv.paneReturn = a.paneReturn
	cv.toast = a.toast
	cv.toastUntil = a.toastUntil
	cv.topBarRect = a.topBarRect
	cv.tabStripEndX = a.tabStripEndX
	cv.sidebarRect = a.sidebarRect
	cv.sidebarDivider = a.sidebarDivider
	cv.canvasRect = a.canvasRect
	cv.bottomBarRect = a.bottomBarRect
	cv.dividers = a.dividers
	cv.groupRailDividers = a.groupRailDividers
	cv.clicks = a.clicks
	cv.rightClicks = a.rightClicks
	cv.doubleClicks = a.doubleClicks
	cv.scrollbars = a.scrollbars
	cv.tabHits = a.tabHits
	cv.paneHeaders = a.paneHeaders
	cv.popupClicks = a.popupClicks
	cv.paneRects = a.paneRects
	cv.paneContentRects = a.paneContentRects

	// Restore App fields.
	a.activeClientID = savedActiveClientID
	a.viewOverride = savedViewOverride
	a.viewWSID = savedViewWSID
	a.viewTabID = savedViewTabID
	a.curView = savedCurView
	a.screen = savedScreen
	a.ascii = savedASCII
	a.focus = savedFocus
	a.sidebarOpen = savedSideOpen
	a.sidebarManual = savedSideManual
	a.sidebarWidth = savedSideW
	a.sidebarExpanded, a.sidebarTabExpanded = savedExpanded, savedTabs
	a.sidebarIdx, a.sidebarMode = savedSideIdx, savedMode
	a.sidebarScroll, a.sidebarFollowCursor = savedSideScroll, savedFollowCursor
	a.sidebarListRect, a.sidebarTotalRows = savedSideListRect, savedSideTotal
	a.recentViews, a.launcher = savedRecent, savedLauncher
	a.zen, a.sidebarAnchor = savedZen, savedAnchor
	a.modal = savedModal
	a.modalStack = savedModalStack
	a.formModal = savedFormModal
	a.paneReturn = savedReturn
	a.toast = savedToast
	a.toastUntil = savedToastUntil
	a.topBarRect = savedTop
	a.tabStripEndX = savedTabStripEndX
	a.sidebarRect = savedSideRect
	a.sidebarDivider = savedSideDiv
	a.canvasRect = savedCanvas
	a.bottomBarRect = savedBot
	a.dividers = savedDivs
	a.groupViews = savedGroupViews
	a.groupRailDividers = savedGroupRailDivs
	a.clicks = savedClicks
	a.rightClicks = savedRightClicks
	a.doubleClicks = savedDoubleClicks
	a.scrollbars = savedScrollbars
	a.tabHits = savedTabHits
	a.paneHeaders = savedPaneHeaders
	a.popupClicks = savedPopupClicks
	a.paneRects = savedPaneRects
	a.paneContentRects = savedPaneContentRects
}

func (a *App) syncVisibleViewsToManager() {
	if !a.isIndependentMultiClient() || a.mirror == nil || len(a.mirror.clients) == 0 {
		a.mgr.SetVisibleViews(nil)
		return
	}
	views := make([]core.TabViewRef, 0, len(a.mirror.clients))
	for _, c := range a.mirror.clients {
		cv := a.ensureClientView(c)
		views = append(views, core.TabViewRef{
			WorkspaceID: cv.wsID,
			TabID:       cv.tabByWS[cv.wsID],
		})
	}
	a.mgr.SetVisibleViews(views)
}

func (a *App) drawIndependentClients() {
	if a.mirror == nil || len(a.mirror.clients) == 0 {
		return
	}
	a.syncVisibleViewsToManager()
	anyMore := false
	for _, c := range a.mirror.clients {
		a.withClientView(c, func() {
			a.Draw()
			if a.moreTermOutput {
				anyMore = true
			}
		})
	}
	a.moreTermOutput = anyMore
}

func (a *App) toggleMultiClientMode() {
	if a.cfg.MultiClientMode == "independent" {
		a.cfg.MultiClientMode = "mirror"
		a.bumpConfigRevision()
		a.mgr.SetVisibleViews(nil)
		a.Toast("Multi-client mode: mirror (synchronized view)")
	} else {
		a.cfg.MultiClientMode = "independent"
		a.bumpConfigRevision()
		if a.mirror != nil {
			for _, c := range a.mirror.clients {
				a.ensureClientView(c)
			}
			a.syncVisibleViewsToManager()
		}
		a.Toast("Multi-client mode: independent (grouped-session views)")
	}
}
