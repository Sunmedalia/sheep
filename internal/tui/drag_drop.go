package tui

import (
	"math"
	"strings"

	"dodo/internal/core"
	"github.com/gdamore/tcell/v3"
)

type paneDropKind uint8

const (
	dropNone        paneDropKind = iota
	dropSwap                     // center of another pane -> SwapPanes
	dropSplitLeft                // left half of target pane -> SplitHorizontal, before=true
	dropSplitRight               // right half of target pane -> SplitHorizontal, before=false
	dropSplitTop                 // top half of target pane -> SplitVertical, before=true
	dropSplitBottom              // bottom half of target pane -> SplitVertical, before=false
	dropRootLeft                 // outer left edge of canvas -> root SplitHorizontal, before=true
	dropRootRight                // outer right edge of canvas -> root SplitHorizontal, before=false
	dropRootTop                  // outer top edge of canvas -> root SplitVertical, before=true
	dropRootBottom               // outer bottom edge of canvas -> root SplitVertical, before=false
	dropNewTab                   // top bar -> BreakPaneIn into a brand-new tab
	dropIntoTab                  // top bar inactive tab pill -> JoinPaneIn into that tab
)

type paneDropTarget struct {
	kind        paneDropKind
	paneID      int
	tabID       int
	tabLabel    string
	previewRect core.Rect
}

func (k paneDropKind) isLeafSplit() bool {
	switch k {
	case dropSplitLeft, dropSplitRight, dropSplitTop, dropSplitBottom:
		return true
	}
	return false
}

func (k paneDropKind) isRootSplit() bool {
	switch k {
	case dropRootLeft, dropRootRight, dropRootTop, dropRootBottom:
		return true
	}
	return false
}

func (k paneDropKind) isCanvasDrop() bool {
	return k == dropSwap || k.isLeafSplit() || k.isRootSplit()
}

// dropSplitParams translates a directional drop kind into BSP split arguments.
// For root splits, ratio is chosen so the newly docked outer strip occupies ~35%
// of the canvas on whichever side it lands (matching its preview rectangle).
func dropSplitParams(kind paneDropKind) (axis core.SplitAxis, before bool, ratio float64, isRoot bool, ok bool) {
	switch kind {
	case dropSplitLeft:
		return core.SplitHorizontal, true, 0.50, false, true
	case dropSplitRight:
		return core.SplitHorizontal, false, 0.50, false, true
	case dropSplitTop:
		return core.SplitVertical, true, 0.50, false, true
	case dropSplitBottom:
		return core.SplitVertical, false, 0.50, false, true
	case dropRootLeft:
		return core.SplitHorizontal, true, 0.35, true, true
	case dropRootRight:
		return core.SplitHorizontal, false, 0.65, true, true
	case dropRootTop:
		return core.SplitVertical, true, 0.35, true, true
	case dropRootBottom:
		return core.SplitVertical, false, 0.65, true, true
	default:
		return core.SplitHorizontal, false, 0.50, false, false
	}
}

func leafPreviewRect(r core.Rect, kind paneDropKind) core.Rect {
	switch kind {
	case dropSwap:
		return r
	case dropSplitLeft:
		w := max(1, min(r.W, max(2, r.W/2)))
		return core.Rect{X: r.X, Y: r.Y, W: w, H: r.H}
	case dropSplitRight:
		leftW := r.W / 2
		w := max(1, r.W-leftW)
		return core.Rect{X: r.X + leftW, Y: r.Y, W: w, H: r.H}
	case dropSplitTop:
		h := max(1, min(r.H, max(2, r.H/2)))
		return core.Rect{X: r.X, Y: r.Y, W: r.W, H: h}
	case dropSplitBottom:
		topH := r.H / 2
		h := max(1, r.H-topH)
		return core.Rect{X: r.X, Y: r.Y + topH, W: r.W, H: h}
	default:
		return core.Rect{}
	}
}

func rootPreviewRect(canvas core.Rect, kind paneDropKind) core.Rect {
	switch kind {
	case dropRootLeft:
		w := max(4, int(math.Round(float64(canvas.W)*0.35)))
		w = min(canvas.W, w)
		return core.Rect{X: canvas.X, Y: canvas.Y, W: w, H: canvas.H}
	case dropRootRight:
		leftW := int(math.Round(float64(canvas.W) * 0.65))
		w := max(4, canvas.W-leftW)
		w = min(canvas.W, w)
		return core.Rect{X: canvas.X + canvas.W - w, Y: canvas.Y, W: w, H: canvas.H}
	case dropRootTop:
		h := max(3, int(math.Round(float64(canvas.H)*0.35)))
		h = min(canvas.H, h)
		return core.Rect{X: canvas.X, Y: canvas.Y, W: canvas.W, H: h}
	case dropRootBottom:
		topH := int(math.Round(float64(canvas.H) * 0.65))
		h := max(3, canvas.H-topH)
		h = min(canvas.H, h)
		return core.Rect{X: canvas.X, Y: canvas.Y + canvas.H - h, W: canvas.W, H: h}
	default:
		return core.Rect{}
	}
}

// simulateDropPreviewRect clones the current BSP layout, applies the exact
// detach + split/wrap/swap mutation, and lays it out in canvas so the drop
// preview matches the post-drop pane rectangle cell-for-cell.
func simulateDropPreviewRect(layout *core.LayoutNode, canvas core.Rect, srcPaneID, targetPaneID int, kind paneDropKind) (core.Rect, bool) {
	if layout == nil || canvas.W <= 0 || canvas.H <= 0 {
		return core.Rect{}, false
	}
	sim := layout.Clone()
	if kind == dropSwap {
		if srcPaneID <= 0 || targetPaneID <= 0 || srcPaneID == targetPaneID {
			return core.Rect{}, false
		}
		leafA := sim.FindLeaf(srcPaneID)
		leafB := sim.FindLeaf(targetPaneID)
		if leafA == nil || leafB == nil {
			return core.Rect{}, false
		}
		leafA.PaneID, leafB.PaneID = leafB.PaneID, leafA.PaneID
		rects, _ := sim.Layout(canvas, 0)
		r, ok := rects[srcPaneID]
		return r, ok
	}

	axis, before, ratio, isRoot, ok := dropSplitParams(kind)
	if !ok {
		return core.Rect{}, false
	}
	movedID := srcPaneID
	if movedID > 0 {
		next, removed := core.RemoveLeaf(sim, srcPaneID)
		if !removed || next == nil {
			return core.Rect{}, false
		}
		sim = next
	} else {
		// Sentinel ID for external tab drag (real pane IDs are always > 0).
		movedID = -1
	}

	if isRoot {
		sim = core.WrapRootWithNode(sim, axis, &core.LayoutNode{PaneID: movedID}, ratio, before)
	} else {
		if targetPaneID <= 0 || !sim.SplitLeafAt(targetPaneID, axis, movedID, ratio, before) {
			return core.Rect{}, false
		}
	}
	rects, _ := sim.Layout(canvas, 0)
	r, ok := rects[movedID]
	return r, ok
}

// classifyPaneDropZone partitions a pane rectangle into an optional center swap
// zone (inner 44% × 44%) and four normalized edge quadrants for directional
// splitting.
func classifyPaneDropZone(r core.Rect, x, y int, allowSwap bool) (paneDropKind, core.Rect) {
	if r.W <= 0 || r.H <= 0 || !r.Contains(x, y) {
		return dropNone, core.Rect{}
	}
	rx := x - r.X
	ry := y - r.Y
	dLeft := (float64(rx) + 0.5) / float64(r.W)
	dRight := (float64(r.W-1-rx) + 0.5) / float64(r.W)
	dTop := (float64(ry) + 0.5) / float64(r.H)
	dBottom := (float64(r.H-1-ry) + 0.5) / float64(r.H)

	if allowSwap && dLeft >= 0.28 && dRight >= 0.28 && dTop >= 0.28 && dBottom >= 0.28 {
		return dropSwap, r
	}

	kind := dropSplitLeft
	best := dLeft
	if dRight < best {
		best = dRight
		kind = dropSplitRight
	}
	if dTop < best {
		best = dTop
		kind = dropSplitTop
	}
	if dBottom < best {
		kind = dropSplitBottom
	}
	return kind, leafPreviewRect(r, kind)
}

// computeCanvasDropTarget resolves a drop target inside a.canvasRect for either
// an intra-tab pane drag (srcPaneID > 0, allowSwap = true) or an external tab
// drag (srcPaneID == 0, allowSwap = false).
func (a *App) computeCanvasDropTarget(vs core.ViewSnapshot, srcPaneID, x, y int, allowSwap bool) paneDropTarget {
	if vs.WS == nil || vs.ZoomedPaneID != 0 || !a.canvasRect.Contains(x, y) {
		return paneDropTarget{}
	}
	if srcPaneID > 0 && len(vs.LeafIDs) < 2 {
		return paneDropTarget{}
	}

	// Find the pane currently under the pointer.
	hoveredID := 0
	var hoveredRect core.Rect
	for _, id := range vs.LeafIDs {
		if p := vs.WS.Panes[id]; p != nil {
			r := a.paneRect(p)
			if r.Contains(x, y) {
				hoveredID = id
				hoveredRect = r
				break
			}
		}
	}
	if hoveredID == 0 {
		return paneDropTarget{}
	}

	// Root-level outer canvas edge splits: enabled when there are >=3 panes for
	// intra-tab pane drags (for 2 panes, splitting the sibling already changes
	// the root) or >=2 panes for external tab drags. Only activate along an edge
	// when the hovered pane does not already span the full orthogonal dimension.
	allowRoot := (srcPaneID > 0 && len(vs.LeafIDs) >= 3) || (srcPaneID == 0 && len(vs.LeafIDs) >= 2)
	if allowRoot {
		c := a.canvasRect
		marginX := min(3, max(1, c.W/12))
		marginY := min(2, max(1, c.H/12))

		bestKind := dropNone
		bestScore := 2.0
		tryRoot := func(cond bool, dist, margin int, kind paneDropKind) {
			if !cond || dist < 0 || dist >= margin {
				return
			}
			score := float64(dist) / float64(max(1, margin))
			if score < bestScore {
				bestScore = score
				bestKind = kind
			}
		}
		tryRoot(hoveredRect.H < c.H, x-c.X, marginX, dropRootLeft)
		tryRoot(hoveredRect.H < c.H, c.X+c.W-1-x, marginX, dropRootRight)
		tryRoot(hoveredRect.W < c.W, y-c.Y, marginY, dropRootTop)
		tryRoot(hoveredRect.W < c.W, c.Y+c.H-1-y, marginY, dropRootBottom)
		if bestKind != dropNone {
			preview, ok := simulateDropPreviewRect(vs.Layout, c, srcPaneID, 0, bestKind)
			if !ok {
				preview = rootPreviewRect(c, bestKind)
			}
			return paneDropTarget{
				kind:        bestKind,
				previewRect: preview,
			}
		}
	}

	// Cannot split or swap a pane onto itself.
	if srcPaneID > 0 && hoveredID == srcPaneID {
		return paneDropTarget{}
	}

	kind, preview := classifyPaneDropZone(hoveredRect, x, y, allowSwap)
	if kind == dropNone {
		return paneDropTarget{}
	}
	if simRect, ok := simulateDropPreviewRect(vs.Layout, a.canvasRect, srcPaneID, hoveredID, kind); ok {
		preview = simRect
	}
	return paneDropTarget{
		kind:        kind,
		paneID:      hoveredID,
		previewRect: preview,
	}
}

// computePaneDropTarget resolves the drop target for an active pane-header drag,
// checking the top tab bar (join into inactive tab / break into new tab) as well
// as the canvas split and swap zones.
func (a *App) computePaneDropTarget(vs core.ViewSnapshot, dp *paneDragState, x, y int) paneDropTarget {
	if dp == nil || vs.WS == nil || vs.WSID != dp.wsID || vs.TabID != dp.tabID || vs.ZoomedPaneID != 0 {
		return paneDropTarget{}
	}

	if a.topBarRect.Contains(x, y) {
		for i := len(a.tabHits) - 1; i >= 0; i-- {
			h := a.tabHits[i]
			if h.wsID == dp.wsID && h.tabID != dp.tabID && h.rect.Contains(x, y) {
				return paneDropTarget{
					kind:        dropIntoTab,
					tabID:       h.tabID,
					tabLabel:    h.label,
					previewRect: h.rect,
				}
			}
		}
		if len(vs.LeafIDs) > 1 {
			px := a.tabStripEndX
			if px < a.topBarRect.X || px >= a.topBarRect.X+a.topBarRect.W {
				px = a.topBarRect.X
			}
			w := min(11, max(1, a.topBarRect.X+a.topBarRect.W-px))
			return paneDropTarget{
				kind:        dropNewTab,
				previewRect: core.Rect{X: px, Y: a.topBarRect.Y, W: w, H: 1},
			}
		}
		return paneDropTarget{}
	}

	return a.computeCanvasDropTarget(vs, dp.paneID, x, y, true)
}

func (a *App) executePaneDrop(vs core.ViewSnapshot, dp *paneDragState, drop paneDropTarget) {
	if dp == nil || drop.kind == dropNone || vs.WS == nil || vs.WSID != dp.wsID || vs.TabID != dp.tabID || vs.ZoomedPaneID != 0 {
		return
	}
	srcInView := false
	for _, id := range vs.LeafIDs {
		if id == dp.paneID {
			srcInView = true
			break
		}
	}
	if !srcInView {
		return
	}

	switch drop.kind {
	case dropSwap:
		if drop.paneID != 0 && drop.paneID != dp.paneID {
			if err := a.mgr.SwapPanes(dp.paneID, drop.paneID); err == nil {
				a.focusPane(dp.paneID)
				a.SyncFocusWithActivePane()
			}
		}
	case dropSplitLeft, dropSplitRight, dropSplitTop, dropSplitBottom:
		if drop.paneID != 0 && drop.paneID != dp.paneID {
			axis, before, ratio, _, ok := dropSplitParams(drop.kind)
			if ok {
				if err := a.joinPane(dp.paneID, drop.paneID, axis, ratio, before); err == nil {
					a.SyncFocusWithActivePane()
				}
			}
		}
	case dropRootLeft, dropRootRight, dropRootTop, dropRootBottom:
		axis, before, ratio, _, ok := dropSplitParams(drop.kind)
		if ok {
			if err := a.movePaneToRootSplit(dp.paneID, vs.WSID, vs.TabID, axis, ratio, before); err == nil {
				a.SyncFocusWithActivePane()
			}
		}
	case dropNewTab:
		if len(vs.LeafIDs) > 1 {
			if _, err := a.breakPane(dp.paneID, ""); err == nil {
				a.SyncFocusWithActivePane()
			}
		}
	case dropIntoTab:
		if drop.tabID > 0 && drop.tabID != dp.tabID {
			dstVS := a.mgr.ViewSnapshotFor(dp.wsID, drop.tabID)
			if dstVS.WS == nil || dstVS.WSID != dp.wsID || dstVS.TabID != drop.tabID {
				return
			}
			dstPaneID := dstVS.ActivePaneID
			if dstPaneID == 0 && len(dstVS.LeafIDs) > 0 {
				dstPaneID = dstVS.LeafIDs[0]
			}
			if dstPaneID > 0 && dstPaneID != dp.paneID {
				if err := a.joinPane(dp.paneID, dstPaneID, core.SplitHorizontal, 0.50, false); err == nil {
					a.SyncFocusWithActivePane()
				}
			}
		}
	}
}

// cancelTabDrag clears active tab drag state and rolls back any live tab
// reorder performed during the cancelled drag.
func (a *App) cancelTabDrag() {
	dt := a.dragTab
	a.dragTab = nil
	if dt != nil && dt.reordered && a.mgr != nil {
		a.mgr.MoveWorkspaceTab(dt.wsID, dt.tabID, dt.origIndex)
	}
}

func (a *App) executeTabDrop(vs core.ViewSnapshot, dt *tabDragState, drop paneDropTarget) {
	if dt == nil || drop.kind == dropNone || vs.WS == nil || vs.WSID != dt.wsID || vs.TabID == dt.tabID || vs.ZoomedPaneID != 0 {
		return
	}
	axis, before, ratio, isRoot, ok := dropSplitParams(drop.kind)
	if !ok {
		return
	}
	dstPaneID := drop.paneID
	if isRoot {
		dstPaneID = 0
	} else if dstPaneID <= 0 {
		return
	}
	if err := a.mergeTabIntoPane(dt.wsID, dt.tabID, vs.TabID, dstPaneID, axis, ratio, before); err == nil {
		a.SyncFocusWithActivePane()
	}
}

// dragVisibleForDraw reports whether a drag owned by dragClientID should be
// rendered during the current Draw() pass. In independent multi-client mode,
// withClientView sets a.activeClientID to the client being rendered so another
// client's drag overlay never leaks across screens. In foreground mode and
// daemon mirror mode, a.activeClientID is 0 during Draw() and the shared
// viewport should render the active drag.
func (a *App) dragVisibleForDraw(dragClientID uint64) bool {
	return a.activeClientID == 0 || dragClientID == a.activeClientID
}

func (a *App) paneHeaderDropBadge(paneID int) (string, bool) {
	if a.dragPane != nil && a.dragPane.dragging && a.dragVisibleForDraw(a.dragPane.clientID) {
		if a.dragPane.drop.kind == dropNone {
			// Legacy / test compatibility: targetPaneID set without explicit drop kind defaults to swap.
			if a.dragPane.targetPaneID == paneID && a.dragPane.paneID != paneID {
				if a.ascii {
					return "<> swap", true
				}
				return "⇄ swap", true
			}
			return "", false
		}
		if a.dragPane.drop.paneID == paneID && a.dragPane.paneID != paneID {
			return dropHeaderBadge(a.dragPane.drop.kind, a.ascii), true
		}
	}
	if a.dragTab != nil && a.dragTab.dragging && a.dragVisibleForDraw(a.dragTab.clientID) {
		if a.dragTab.drop.paneID == paneID && a.dragTab.drop.kind.isLeafSplit() {
			return dropHeaderBadge(a.dragTab.drop.kind, a.ascii), true
		}
	}
	return "", false
}

func dropHeaderBadge(kind paneDropKind, ascii bool) string {
	switch kind {
	case dropSwap:
		if ascii {
			return "<> swap"
		}
		return "⇄ swap"
	case dropSplitLeft:
		if ascii {
			return "|<- split"
		}
		return "◧ split left"
	case dropSplitRight:
		if ascii {
			return "->| split"
		}
		return "◨ split right"
	case dropSplitTop:
		if ascii {
			return "^ split"
		}
		return "⬒ split top"
	case dropSplitBottom:
		if ascii {
			return "v split"
		}
		return "⬓ split bottom"
	default:
		return ""
	}
}

func dropActionBadge(kind paneDropKind, ascii bool) string {
	switch kind {
	case dropSwap:
		if ascii {
			return " <> Swap "
		}
		return " ⇄ Swap "
	case dropSplitLeft:
		if ascii {
			return " |<- Split Left "
		}
		return " ◧ Split Left "
	case dropSplitRight:
		if ascii {
			return " ->| Split Right "
		}
		return " ◨ Split Right "
	case dropSplitTop:
		if ascii {
			return " ^ Split Top "
		}
		return " ⬒ Split Top "
	case dropSplitBottom:
		if ascii {
			return " v Split Bottom "
		}
		return " ⬓ Split Bottom "
	case dropRootLeft:
		if ascii {
			return " |<- Canvas Left "
		}
		return " ◧ Canvas Left "
	case dropRootRight:
		if ascii {
			return " ->| Canvas Right "
		}
		return " ◨ Canvas Right "
	case dropRootTop:
		if ascii {
			return " ^ Canvas Top "
		}
		return " ⬒ Canvas Top "
	case dropRootBottom:
		if ascii {
			return " v Canvas Bottom "
		}
		return " ⬓ Canvas Bottom "
	default:
		return ""
	}
}

func (a *App) currentWorkspaceTabCount() int {
	if a.mgr == nil {
		return 0
	}
	_, tabs := a.currentWorkspaceTabs()
	return len(tabs)
}

func rectsOverlap(a, b core.Rect) bool {
	if a.W <= 0 || a.H <= 0 || b.W <= 0 || b.H <= 0 {
		return false
	}
	return a.X < b.X+b.W && a.X+a.W > b.X && a.Y < b.Y+b.H && a.Y+a.H > b.Y
}

// drawDragDropOverlay renders the live translucent drop-zone preview, top-bar
// break/join indicator, and compact floating drag pill for the active client.
func (a *App) drawDragDropOverlay() {
	if a.screen == nil {
		return
	}
	var drop paneDropTarget
	var dragLabel string
	var curX, curY int
	isTabDrag := false

	switch {
	case a.dragPane != nil && a.dragPane.dragging && a.dragVisibleForDraw(a.dragPane.clientID):
		drop = a.dragPane.drop
		dragLabel = a.dragPane.label
		curX, curY = a.dragPane.curX, a.dragPane.curY
	case a.dragTab != nil && a.dragTab.dragging && a.dragVisibleForDraw(a.dragTab.clientID):
		drop = a.dragTab.drop
		dragLabel = a.dragTab.label
		curX, curY = a.dragTab.curX, a.dragTab.curY
		isTabDrag = true
	default:
		return
	}

	var badgeRect core.Rect
	switch {
	case drop.kind.isCanvasDrop():
		badgeRect = a.drawCanvasDropPreview(drop)
	case drop.kind == dropNewTab:
		a.drawTopBarNewTabDrop(drop.previewRect)
	case drop.kind == dropIntoTab:
		a.drawTopBarIntoTabDrop(drop)
	}

	// Render a compact floating drag pill while dragging inside the canvas so
	// users can see which pane/tab is attached to the pointer.
	if dragLabel != "" && curY >= a.canvasRect.Y && a.canvasRect.W > 6 && a.canvasRect.H > 2 {
		a.drawDragGhostPill(dragLabel, isTabDrag, curX, curY, badgeRect)
	}
}

func (a *App) drawCanvasDropPreview(drop paneDropTarget) core.Rect {
	pr := clipRect(drop.previewRect, a.canvasRect)
	if pr.W <= 0 || pr.H <= 0 {
		return core.Rect{}
	}

	useTint := a.palette.DropZoneBG.Valid() && a.palette.DropZoneBG != tcell.ColorDefault && !a.palette.NoColor
	for y := pr.Y; y < pr.Y+pr.H; y++ {
		x := alignWideStart(a.screen, pr.X, pr.X, y)
		for x < pr.X+pr.W {
			str, st, w := a.screen.Get(x, y)
			if w <= 0 {
				w = 1
			}
			if str == "" {
				str = " "
			}
			var tinted tcell.Style
			if useTint {
				tinted = st.Background(a.palette.DropZoneBG)
			} else {
				tinted = st.Reverse(true)
			}
			a.screen.Put(x, y, str, tinted)
			x += w
		}
	}

	// Draw an inset accent frame strictly within pr so adjacent pane borders and
	// T-junction corners outside pr are never disturbed.
	if pr.W >= 4 && pr.H >= 3 {
		g := a.glyphs()
		frameSt := a.styles.BorderFocus.Bold(true)
		if useTint {
			frameSt = frameSt.Background(a.palette.DropZoneBG)
		} else {
			frameSt = a.styles.Selection.Bold(true)
		}
		a.put(pr.X, pr.Y, 1, g.tl, frameSt)
		a.put(pr.X+pr.W-1, pr.Y, 1, g.tr, frameSt)
		a.put(pr.X, pr.Y+pr.H-1, 1, g.bl, frameSt)
		a.put(pr.X+pr.W-1, pr.Y+pr.H-1, 1, g.br, frameSt)
		if pr.W > 2 {
			a.putRepeat(pr.X+1, pr.Y, pr.W-2, g.h, frameSt)
			a.putRepeat(pr.X+1, pr.Y+pr.H-1, pr.W-2, g.h, frameSt)
		}
		for y := pr.Y + 1; y < pr.Y+pr.H-1; y++ {
			a.put(pr.X, y, 1, g.v, frameSt)
			a.put(pr.X+pr.W-1, y, 1, g.v, frameSt)
		}
	}

	label := dropActionBadge(drop.kind, a.ascii)
	if label == "" || pr.W < 4 || pr.H < 2 {
		return core.Rect{}
	}
	maxW := pr.W - 2
	if pr.W >= 6 {
		maxW = pr.W - 4
	}
	fitted := a.fit(strings.TrimSpace(label), max(1, maxW-2))
	pillText := " " + fitted + " "
	pillW := displayWidth(pillText)
	if pillW > pr.W-2 {
		pillText = a.fit(fitted, max(1, pr.W-2))
		pillW = displayWidth(pillText)
	}
	var bx, by int
	if pr.H >= 4 && pr.W >= 6 {
		// Bottom-left inset badge inside the split preview (matching desktop split UX).
		bx = pr.X + 2
		by = pr.Y + pr.H - 2
	} else {
		bx = pr.X + max(1, (pr.W-pillW)/2)
		by = pr.Y + pr.H/2
	}
	w := a.drawPill(bx, by, pillText, a.styles.AccentPill)
	return core.Rect{X: bx, Y: by, W: w, H: 1}
}

func (a *App) drawTopBarNewTabDrop(pr core.Rect) {
	if a.topBarRect.W <= 0 || a.topBarRect.H <= 0 {
		return
	}
	label := " + New Tab "
	if a.ascii {
		label = " + New Tab "
	}
	w := displayWidth(label)
	x := pr.X
	maxX := a.topBarRect.X + a.topBarRect.W - w
	if x > maxX {
		x = max(a.topBarRect.X, maxX)
	}
	avail := a.topBarRect.X + a.topBarRect.W - x
	if avail < 3 {
		return
	}
	if w > avail {
		label = a.fit(label, avail)
	}
	a.drawPill(x, a.topBarRect.Y, label, a.styles.AccentPill)
}

func (a *App) drawTopBarIntoTabDrop(drop paneDropTarget) {
	r := drop.previewRect
	if r.W <= 0 || r.H <= 0 {
		return
	}
	prefix := " ◨ "
	if a.ascii {
		prefix = " + "
	}
	body := strings.TrimSpace(drop.tabLabel)
	label := prefix + a.fit(body, max(1, r.W-displayWidth(prefix)-1)) + " "
	if displayWidth(label) > r.W {
		label = a.fit(strings.TrimSpace(label), r.W)
	}
	a.fill(r, a.styles.AccentPill)
	a.put(r.X, r.Y, r.W, label, a.styles.AccentPill)
}

func (a *App) drawDragGhostPill(label string, isTab bool, curX, curY int, avoid core.Rect) {
	prefix := " ⇅ "
	if isTab {
		prefix = " ◨ "
	}
	if a.ascii {
		if isTab {
			prefix = " [] "
		} else {
			prefix = " <> "
		}
	}
	clean := strings.TrimSpace(a.cleanASCII(label))
	if clean == "" {
		return
	}
	text := prefix + a.fit(clean, 22) + " "
	w := displayWidth(text)
	c := a.canvasRect
	if w > c.W-2 {
		text = a.fit(text, max(2, c.W-2))
		w = displayWidth(text)
	}
	px := curX + 2
	if px+w > c.X+c.W {
		px = curX - w - 1
	}
	px = max(c.X, min(c.X+c.W-w, px))
	py := max(c.Y, min(c.Y+c.H-1, curY))

	pillRect := core.Rect{X: px, Y: py, W: w, H: 1}
	if rectsOverlap(pillRect, avoid) {
		if py-2 >= c.Y {
			py -= 2
		} else if py+2 < c.Y+c.H {
			py += 2
		}
	}
	st := a.styles.Raised.Foreground(a.palette.FG).Bold(true)
	if a.palette.NoColor || a.palette.UseTerminalPalette {
		st = a.styles.AccentPill
	}
	a.drawPill(px, py, text, st)
}

func clipRect(r, bounds core.Rect) core.Rect {
	if r.W <= 0 || r.H <= 0 || bounds.W <= 0 || bounds.H <= 0 {
		return core.Rect{}
	}
	x0 := max(r.X, bounds.X)
	y0 := max(r.Y, bounds.Y)
	x1 := min(r.X+r.W, bounds.X+bounds.W)
	y1 := min(r.Y+r.H, bounds.Y+bounds.H)
	if x1 <= x0 || y1 <= y0 {
		return core.Rect{}
	}
	return core.Rect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
}
