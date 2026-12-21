package tui

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"dodo/internal/core"
	"dodo/internal/syntax"
	"github.com/gdamore/tcell/v3"
)

const filesAsyncTimeout = 10 * time.Second

type filesPaneView struct {
	tree           viewTree
	focusTree      bool
	treeIdx        int
	treeScroll     int
	followTree     bool
	filterMode     bool
	filter         string
	filterInput    TextInput
	codeLine       int // 0-based cursor line in code viewer
	codeScroll     int
	followCode     bool
	horizScroll    int
	maxHorizScroll int
	wrap           bool
	selAnchor      int // >= 0 when visual line selection is active
	searchMode     bool
	searchQuery    string
	searchInput    TextInput

	// Per-frame hit rects so mouse wheel scrolls whichever sub-panel is under the cursor.
	treeRect core.Rect
	codeRect core.Rect

	// Cached tree rows keyed by (FilesController ptr, TreeRev, filter)
	treeCacheFC        *core.FilesController
	treeCacheRev       uint64
	treeCacheFilter    string
	treeCacheValid     bool
	treeCacheRows      []core.TreeRow
	treeCacheTruncated bool

	// Async open / toggle guards & cancellation for superseded requests
	treeSeq      uint64
	openSeq      uint64
	treeCancel   context.CancelFunc
	openCancel   context.CancelFunc
	togglingPath string
	openingPath  string
	openingAt    time.Time

	// Markdown formatted preview state (active by default for .md / .markdown files).
	lastOpenPath string
	mdRawMode    bool
	mdScroll     int
	mdMatchLine  int
	mdCachePath  string
	mdCacheLines []string
	mdCacheWidth int
	mdCachePal   Palette
	mdCacheASCII bool
	mdCacheRows  []renderedLine
}

func sameStringSliceHeader(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	if len(a) == 0 {
		return true
	}
	return &a[0] == &b[0]
}

func (v *filesPaneView) syncOpenedFile(relPath string) {
	if v.lastOpenPath == relPath {
		return
	}
	v.lastOpenPath = relPath
	v.mdRawMode = false
	v.mdScroll = 0
	v.mdMatchLine = -1
	v.horizScroll = 0
}

func (v *filesPaneView) treeRowsCached(fc *core.FilesController) ([]core.TreeRow, bool) {
	if fc == nil {
		return nil, false
	}
	rev := fc.TreeRev()
	if v.treeCacheValid && v.treeCacheFC == fc && v.treeCacheRev == rev && v.treeCacheFilter == v.filter {
		return v.treeCacheRows, v.treeCacheTruncated
	}
	rows, truncated, snapRev := fc.TreeRowsWithRev(v.filter)
	v.treeCacheFC = fc
	v.treeCacheRev = snapRev
	v.treeCacheFilter = v.filter
	v.treeCacheRows = rows
	v.treeCacheTruncated = truncated
	v.treeCacheValid = true
	return rows, truncated
}

func isMarkdownFile(relPath string) bool {
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(relPath)))
	return ext == ".md" || ext == ".markdown" || ext == ".mdx"
}

func newFilesPaneView() *filesPaneView {
	return &filesPaneView{
		focusTree:   true,
		followTree:  true,
		followCode:  true,
		selAnchor:   -1,
		mdMatchLine: -1,
	}
}

func (v *filesPaneView) selectedRange() (int, int, bool) {
	if v.selAnchor < 0 {
		return 0, 0, false
	}
	lo, hi := v.selAnchor, v.codeLine
	if lo > hi {
		lo, hi = hi, lo
	}
	return lo, hi, true
}

func paneFilesCtrl(ws *core.Workspace, p *core.Pane) *core.FilesController {
	if p != nil && p.Files != nil {
		return p.Files
	}
	if ws != nil {
		return ws.Files
	}
	return nil
}

func (a *App) hasLoadingFiles() bool {
	for _, fv := range a.filesViews {
		if fv != nil && (fv.openingPath != "" || fv.togglingPath != "") {
			return true
		}
	}
	return false
}

func (a *App) toggleDirAsync(fc *core.FilesController, paneID int, path string) {
	if fc == nil || path == "" {
		return
	}
	v := a.filesView(paneID)
	if v.treeCancel != nil {
		v.treeCancel()
	}
	// Flip expanded state and allocate treeGen synchronously on the UI thread
	// before spawning so cancelled earlier workers can never mutate expanded or
	// steal a newer generation.
	gen := fc.ToggleDirState(path)
	v.treeSeq++
	seq := v.treeSeq
	v.togglingPath = path
	v.treeCacheValid = false
	baseCtx := a.bgCtx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	reqCtx, reqCancel := context.WithTimeout(baseCtx, filesAsyncTimeout)
	v.treeCancel = reqCancel
	a.spawnBG(func(bgCtx context.Context) {
		defer reqCancel()
		_ = fc.RefreshVisibleTreeWithGen(reqCtx, gen)
		if bgCtx.Err() != nil {
			return
		}
		a.Post(func() {
			if v.treeSeq == seq {
				v.togglingPath = ""
				v.treeCacheValid = false
			}
		})
	})
}

func (a *App) openFileAsync(fc *core.FilesController, paneID int, path string, onDone func()) {
	if fc == nil || path == "" {
		return
	}
	v := a.filesView(paneID)
	if v.openCancel != nil {
		v.openCancel()
	}
	// Allocate openGen synchronously on the UI thread before spawning so a late
	// cancelled worker can never steal a higher generation and drop a newer click.
	gen := fc.NextOpenGen()
	v.openSeq++
	seq := v.openSeq
	v.openingAt = time.Now()
	v.openingPath = path
	baseCtx := a.bgCtx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	reqCtx, reqCancel := context.WithTimeout(baseCtx, filesAsyncTimeout)
	v.openCancel = reqCancel
	a.spawnBG(func(bgCtx context.Context) {
		defer reqCancel()
		err := fc.OpenFileWithGen(reqCtx, path, gen)
		if bgCtx.Err() != nil {
			return
		}
		a.Post(func() {
			if v.openSeq != seq {
				return
			}
			v.openingPath = ""
			if err != nil {
				a.Toast("Open failed: " + err.Error())
			}
			if onDone != nil {
				onDone()
			}
		})
	})
}

func (a *App) drawFilesPane(ws *core.Workspace, p *core.Pane, r core.Rect, focused bool) {
	fc := paneFilesCtrl(ws, p)
	if ws == nil || p == nil || fc == nil {
		return
	}
	v := a.filesView(p.ID)
	snap := fc.Snapshot()

	fileMark := "◇"
	if a.ascii {
		fileMark = "#"
	}
	title := fileMark + " Files"
	if snap.RelPath != "" {
		title = fileMark + " " + snap.RelPath
	}
	badge, badgeSt := "", a.styles.Muted
	switch {
	case (v.openingPath != "" && time.Since(v.openingAt) >= 150*time.Millisecond) || v.togglingPath != "":
		badge = spinnerGlyph(a.animFrame, a.ascii) + " loading"
		badgeSt = a.styles.Accent.Bold(true)
	case v.selAnchor >= 0:
		lo, hi, _ := v.selectedRange()
		badge = fmt.Sprintf("L%d-L%d%sEnter%s@Agent", lo+1, hi+1, a.dotSep(), a.arrowRight())
		badgeSt = a.styles.Accent.Bold(true)
	case snap.Truncated:
		badge = "TRUNCATED 1 MiB"
		badgeSt = a.styles.Warning.Bold(true)
	}

	inner := a.drawWorkbenchPaneFrame(r, title, badge, badgeSt, focused, true, p.ID)
	if inner.W < 6 || inner.H < 2 {
		return
	}

	narrow := inner.W < 44
	v.treeRect = core.Rect{}
	v.codeRect = core.Rect{}
	if narrow {
		if v.focusTree || snap.RelPath == "" {
			v.focusTree = true
			a.drawFilesTree(inner, p.ID, fc, v, focused)
			return
		}
		a.drawFilesCode(inner, ws, p, fc, snap, v, focused, true)
		return
	}

	treeW := min(26, inner.W/3)
	treeR := core.Rect{X: inner.X, Y: inner.Y, W: treeW, H: inner.H}
	a.drawFilesTree(treeR, p.ID, fc, v, focused && v.focusTree)
	g := a.glyphs()
	for y := inner.Y; y < inner.Y+inner.H; y++ {
		a.put(inner.X+treeW, y, 1, g.v, a.styles.Border)
	}
	codeR := core.Rect{X: inner.X + treeW + 1, Y: inner.Y, W: inner.W - treeW - 1, H: inner.H}
	a.drawFilesCode(codeR, ws, p, fc, snap, v, focused && !v.focusTree, false)
}

func (a *App) drawFilesTree(r core.Rect, paneID int, fc *core.FilesController, v *filesPaneView, focused bool) {
	v.treeRect = r
	a.fill(r, a.styles.Surface)
	y := r.Y
	if v.filterMode || v.filter != "" {
		a.fill(core.Rect{X: r.X, Y: y, W: r.W, H: 1}, a.styles.Raised)
		a.put(r.X+1, y, 1, "/", a.styles.Raised.Foreground(a.palette.Accent).Bold(true))
		v.filterInput.SyncFrom(v.filter)
		cx := v.filterInput.Render(
			a,
			r.X+2, y, max(0, r.W-3),
			a.styles.Raised.Foreground(a.palette.Accent),
			a.styles.Raised.Foreground(a.palette.Muted),
			"filter"+a.ellipsis(),
			false,
		)
		if focused && v.filterMode && a.screen != nil && a.modal == nil {
			a.screen.ShowCursor(cx, y)
		}
		y++
	} else {
		hdrSt := a.styles.Surface.Foreground(a.palette.Muted).Bold(true)
		if focused {
			hdrSt = a.styles.Surface.Foreground(a.palette.Accent).Bold(true)
		}
		a.put(r.X+1, y, max(0, r.W-2), a.fit("FILES (/ filter)", max(0, r.W-2)), hdrSt)
		y++
	}

	entries, treeTruncated := v.treeRowsCached(fc)
	if v.treeIdx >= len(entries) {
		v.treeIdx = max(0, len(entries)-1)
	}
	listH := max(0, r.Y+r.H-y)
	if treeTruncated && listH > 2 {
		listH--
	}
	if v.followTree {
		if v.treeIdx < v.treeScroll {
			v.treeScroll = v.treeIdx
		}
		if listH > 0 && v.treeIdx >= v.treeScroll+listH {
			v.treeScroll = v.treeIdx - listH + 1
		}
		v.followTree = false
	}
	maxTreeScroll := max(0, len(entries)-listH)
	if v.treeScroll > maxTreeScroll {
		v.treeScroll = maxTreeScroll
	}
	if v.treeScroll < 0 {
		v.treeScroll = 0
	}

	hasSB := len(entries) > listH && r.W >= 8
	contentW := r.W
	if hasSB {
		contentW--
	}
	rows := entries[v.treeScroll:min(len(entries), v.treeScroll+listH)]
	area := core.Rect{X: r.X, Y: y, W: contentW, H: len(rows)}
	a.drawTreeRows(&v.tree, area, rows, v.treeIdx-v.treeScroll, v.filter != "")
	for row, ent := range rows {
		idx := v.treeScroll + row
		rowR := core.Rect{X: r.X, Y: y + row, W: contentW, H: 1}
		captured := ent
		capturedIdx := idx
		a.registerClick(rowR, func() {
			v.treeIdx = capturedIdx
			if captured.Dir {
				a.toggleDirAsync(fc, paneID, captured.Path)
			} else {
				if ws := a.mgr.ActiveWorkspace(); ws != nil {
					a.recordMRUFile(ws.Root, captured.Path)
				}
				a.openFileAsync(fc, paneID, captured.Path, func() {
					v.codeLine = 0
					v.codeScroll = 0
					v.horizScroll = 0
					v.mdScroll = 0
					v.mdRawMode = false
					v.mdMatchLine = -1
					v.selAnchor = -1
					v.focusTree = false
				})
			}
		})
	}
	if hasSB {
		a.drawScrollbar(r.X+r.W-1, y, listH, len(entries), v.treeScroll, listH)
	}
	if treeTruncated && r.Y+r.H-1 >= y+listH {
		notice := a.ellipsis() + " 2000+ entries (/ filter)"
		a.put(r.X+1, r.Y+r.H-1, max(0, r.W-2), a.fit(notice, max(0, r.W-2)), a.styles.Surface.Foreground(a.palette.Warning))
	}
}

func (a *App) drawFilesCode(r core.Rect, ws *core.Workspace, p *core.Pane, _ *core.FilesController, snap core.FilePreviewSnapshot, v *filesPaneView, focused bool, narrow bool) {
	v.codeRect = r
	v.syncOpenedFile(snap.RelPath)
	if r.W < 6 || r.H < 2 {
		return
	}

	y := r.Y
	h := r.H

	// Always draw a crisp 1-row action/navigation bar when a file is open so users
	// can ALWAYS click [← Files] (especially on narrow panes!) or [@Agent].
	if snap.RelPath != "" && h >= 2 {
		barR := core.Rect{X: r.X, Y: y, W: r.W, H: 1}
		a.fill(barR, a.styles.Raised)
		bx := r.X + 1
		backLbl := a.arrowLeft() + " Files"
		bw := a.drawPill(bx, y, " "+backLbl+" ", a.styles.Surface.Foreground(a.palette.Accent).Bold(true))
		a.registerClick(core.Rect{X: bx, Y: y, W: bw, H: 1}, func() {
			v.focusTree = true
			v.selAnchor = -1
		})
		bx += bw + 1

		// Markdown Preview / Raw mode toggle pill for .md / .markdown files
		if isMarkdownFile(snap.RelPath) {
			modeLbl := " Preview ⇄ "
			modeSt := a.styles.Surface.Foreground(a.palette.Success).Bold(true)
			if a.ascii {
				modeLbl = " MD:Preview "
			}
			if v.mdRawMode {
				modeLbl = " Raw ⇄ "
				modeSt = a.styles.Surface.Foreground(a.palette.Muted).Bold(true)
				if a.ascii {
					modeLbl = " MD:Raw "
				}
			}
			if bx+displayWidth(modeLbl) < r.X+r.W-10 {
				mw := a.drawPill(bx, y, modeLbl, modeSt)
				a.registerClick(core.Rect{X: bx, Y: y, W: mw, H: 1}, func() {
					v.mdRawMode = !v.mdRawMode
					v.selAnchor = -1
					v.mdMatchLine = -1
					if v.mdRawMode {
						a.Toast("Markdown: Raw source")
					} else {
						a.Toast("Markdown: Formatted preview")
					}
				})
				bx += mw + 1
			}
		}

		// Right-aligned [@Agent] pill
		refLbl := " @Agent "
		rw := displayWidth(refLbl)
		rightLimit := r.X + r.W - 1
		if rightLimit-rw > bx+4 {
			rx := rightLimit - rw
			a.drawPill(rx, y, refLbl, a.styles.Surface.Foreground(a.palette.Info))
			rel := snap.RelPath
			a.registerClick(core.Rect{X: rx, Y: y, W: rw, H: 1}, func() {
				ref := mentionPath(rel)
				if lo, hi, ok := v.selectedRange(); ok {
					ref = fmt.Sprintf("%s:L%d-L%d", ref, lo+1, hi+1)
					v.selAnchor = -1
				}
				a.sendRefToAgent(ws, ref)
			})
			rightLimit = rx - 1
		}
		if snap.Truncated {
			truncLbl := " " + a.warnGlyph() + " 1 MiB cap "
			tw := displayWidth(truncLbl)
			if rightLimit-tw > bx+4 {
				tx := rightLimit - tw
				a.drawPill(tx, y, truncLbl, a.styles.WarningPill)
				rightLimit = tx - 1
			}
		}
		if avail := rightLimit - bx; avail > 2 {
			pathLbl := snap.RelPath
			if narrow {
				pathLbl = filepath.Base(snap.RelPath)
			}
			if !isMarkdownFile(snap.RelPath) || v.mdRawMode {
				if v.wrap {
					pathLbl += a.dotSep() + "Wrap"
				} else if v.horizScroll > 0 {
					pathLbl += fmt.Sprintf("%s+%d", a.dotSep(), v.horizScroll)
				}
			}
			a.put(bx, y, avail, a.fitFilePath(pathLbl, avail), a.styles.Raised.Foreground(a.palette.Muted))
		}
		y++
		h--
	}

	if v.openingPath != "" && snap.RelPath == "" {
		if time.Since(v.openingAt) < 150*time.Millisecond {
			return
		}
		a.put(r.X+2, y+1, max(0, r.W-4), spinnerGlyph(a.animFrame, a.ascii)+" Opening "+filepath.Base(v.openingPath)+a.ellipsis(), a.styles.Muted)
		return
	}
	if snap.LoadErr != "" {
		a.put(r.X+2, y+1, max(0, r.W-4), a.fit("Error: "+snap.LoadErr, max(0, r.W-4)), a.styles.Danger)
		return
	}
	if snap.Binary {
		a.put(r.X+2, y+1, max(0, r.W-4), "Binary file preview not supported.", a.styles.Muted)
		return
	}
	if len(snap.Lines) == 0 {
		a.put(r.X+2, y+1, max(0, r.W-4), "Select a file on the left, or press Ctrl+P to Quick Open.", a.styles.Muted)
		a.put(r.X+2, y+2, max(0, r.W-4), "Tip: Press v to select lines, then Enter or @ to reference in Agent.", a.styles.Info)
		return
	}

	if v.searchMode || v.searchQuery != "" {
		a.fill(core.Rect{X: r.X, Y: y, W: r.W, H: 1}, a.styles.Surface)
		pw := a.put(r.X+1, y, max(0, r.W-2), "Find: ", a.styles.Surface.Foreground(a.palette.Accent).Bold(true))
		v.searchInput.SyncFrom(v.searchQuery)
		cx := v.searchInput.Render(
			a,
			r.X+1+pw, y, max(0, r.W-2-pw),
			a.styles.Surface.Foreground(a.palette.Accent),
			a.styles.Surface.Foreground(a.palette.Muted),
			"search"+a.ellipsis(),
			false,
		)
		if focused && v.searchMode && a.screen != nil && a.modal == nil {
			a.screen.ShowCursor(cx, y)
		}
		y++
		h--
	}
	if h <= 0 {
		return
	}

	if isMarkdownFile(snap.RelPath) && !v.mdRawMode {
		a.drawFilesMarkdownPreview(core.Rect{X: r.X, Y: y, W: r.W, H: h}, snap, v, p.ID)
		return
	}

	total := len(snap.Lines)
	if v.codeLine >= total {
		v.codeLine = total - 1
	}
	if v.codeLine < 0 {
		v.codeLine = 0
	}

	// Reserve a bottom warning row when preview was truncated at 1 MiB.
	viewH := h
	showTruncFooter := snap.Truncated && h >= 4
	if showTruncFooter {
		viewH--
	}

	// Dynamic line-number gutter width so >=10,000 and >=100,000 lines never clip or collide.
	digits := len(strconv.Itoa(max(1, total)))
	gutterW := max(4, digits+1)
	if r.W < gutterW+6 {
		gutterW = max(3, r.W/3)
	}
	codeW := max(1, r.W-gutterW-1)
	selLo, selHi, hasSel := v.selectedRange()

	if v.wrap {
		a.drawFilesCodeWrapped(core.Rect{X: r.X, Y: y, W: r.W, H: viewH}, p.ID, snap, v, focused, gutterW, codeW, selLo, selHi, hasSel)
	} else {
		if v.followCode {
			if v.codeLine < v.codeScroll {
				v.codeScroll = v.codeLine
			}
			if v.codeLine >= v.codeScroll+viewH {
				v.codeScroll = v.codeLine - viewH + 1
			}
			v.followCode = false
		}
		maxCodeScroll := max(0, total-viewH)
		if v.codeScroll > maxCodeScroll {
			v.codeScroll = maxCodeScroll
		}
		if v.codeScroll < 0 {
			v.codeScroll = 0
		}

		maxVisOver := 0
		visCount := min(viewH, total-v.codeScroll)
		for row := 0; row < visCount; row++ {
			lw := displayWidth(expandTabs(snap.Lines[v.codeScroll+row], 2))
			if over := lw - codeW; over > maxVisOver {
				maxVisOver = over
			}
		}
		v.maxHorizScroll = maxVisOver
		if v.horizScroll > v.maxHorizScroll {
			v.horizScroll = v.maxHorizScroll
		}
		if v.horizScroll < 0 {
			v.horizScroll = 0
		}

		for row := 0; row < visCount; row++ {
			lineIdx := v.codeScroll + row
			lineY := y + row
			bg := a.palette.BG
			if hasSel && lineIdx >= selLo && lineIdx <= selHi {
				bg = a.palette.Selection
			} else if focused && lineIdx == v.codeLine {
				bg = a.palette.Raised
			}
			if bg != a.palette.BG {
				a.fill(core.Rect{X: r.X, Y: lineY, W: r.W - 1, H: 1}, tcell.StyleDefault.Background(bg))
			}
			numSt := tcell.StyleDefault.Background(bg).Foreground(a.palette.Disabled)
			if focused && lineIdx == v.codeLine {
				numSt = tcell.StyleDefault.Background(bg).Foreground(a.palette.Accent).Bold(true)
			}
			numFmt := fmt.Sprintf("%*d ", gutterW-1, lineIdx+1)
			a.put(r.X, lineY, gutterW, numFmt, numSt)

			var spans []syntax.Span
			if lineIdx < len(snap.LineSpans) {
				spans = snap.LineSpans[lineIdx]
			}
			baseSt := tcell.StyleDefault.Background(bg).Foreground(a.palette.FG)
			if v.horizScroll == 0 {
				a.drawStyledHighlightedLine(r.X+gutterW, lineY, codeW, snap.Lines[lineIdx], spans, baseSt)
			} else {
				runs := a.highlightedLineRuns(snap.Lines[lineIdx], spans, baseSt)
				a.drawStyledRunsSlice(r.X+gutterW, lineY, codeW, v.horizScroll, runs, baseSt.Foreground(a.palette.Muted))
			}
			clickedLine := lineIdx
			paneID := p.ID
			a.registerClick(core.Rect{X: r.X, Y: lineY, W: max(0, r.W-1), H: 1}, func() {
				a.mgr.FocusPane(paneID)
				a.focus = FocusFiles
				v.focusTree = false
				v.codeLine = clickedLine
			})
		}
		a.drawScrollbar(r.X+r.W-1, y, viewH, total, v.codeScroll, viewH)
	}

	if showTruncFooter {
		fy := y + viewH
		a.fill(core.Rect{X: r.X, Y: fy, W: r.W, H: 1}, a.styles.Surface)
		msg := fmt.Sprintf(" %s File truncated at 1 MiB preview limit (%d lines shown)", a.warnGlyph(), total)
		a.put(r.X, fy, r.W, a.fit(msg, r.W), a.styles.Surface.Foreground(a.palette.Warning).Bold(true))
	}
}

func wrappedVisualRowCount(line string, codeW int) int {
	if codeW <= 0 || line == "" {
		return 1
	}
	w := displayWidth(expandTabs(line, 2))
	if w <= codeW {
		return 1
	}
	return (w + codeW - 1) / codeW
}

func (a *App) drawFilesCodeWrapped(r core.Rect, paneID int, snap core.FilePreviewSnapshot, v *filesPaneView, focused bool, gutterW, codeW, selLo, selHi int, hasSel bool) {
	total := len(snap.Lines)
	if v.followCode {
		if v.codeLine < v.codeScroll {
			v.codeScroll = v.codeLine
		} else if v.codeLine < total && r.H > 0 {
			// Walk backwards from v.codeLine so the cursor always stays inside
			// the r.H visual row viewport even when preceding lines wrap deeply.
			used := wrappedVisualRowCount(snap.Lines[v.codeLine], codeW)
			firstVisible := v.codeLine
			for i := v.codeLine - 1; i >= v.codeScroll; i-- {
				h := wrappedVisualRowCount(snap.Lines[i], codeW)
				if used+h > r.H {
					break
				}
				used += h
				firstVisible = i
			}
			if firstVisible > v.codeScroll {
				v.codeScroll = firstVisible
			}
		}
		v.followCode = false
	}
	if v.codeScroll >= total {
		v.codeScroll = max(0, total-1)
	}
	if v.codeScroll < 0 {
		v.codeScroll = 0
	}

	blankGutter := strings.Repeat(" ", gutterW)
	screenRow := 0
	for lineIdx := v.codeScroll; lineIdx < total && screenRow < r.H; lineIdx++ {
		bg := a.palette.BG
		isSel := hasSel && lineIdx >= selLo && lineIdx <= selHi
		revSel := isSel && a.styles.Selection.HasReverse()
		if isSel {
			bg = a.palette.Selection
		} else if focused && lineIdx == v.codeLine {
			bg = a.palette.Raised
		}
		numSt := tcell.StyleDefault.Background(bg).Foreground(a.palette.Disabled)
		if focused && lineIdx == v.codeLine {
			numSt = tcell.StyleDefault.Background(bg).Foreground(a.palette.Accent).Bold(true)
		}
		if revSel {
			numSt = a.styles.Selection
		}
		baseSt := tcell.StyleDefault.Background(bg).Foreground(a.palette.FG)
		if revSel {
			baseSt = a.styles.Selection
		}
		var spans []syntax.Span
		if !revSel && lineIdx < len(snap.LineSpans) {
			spans = snap.LineSpans[lineIdx]
		}
		runs := a.highlightedLineRuns(snap.Lines[lineIdx], spans, baseSt)
		wrapped := [][]styledRun{{}}
		if len(runs) > 0 {
			wrapped = wrapStyledRunsPreserveSpace(runs, codeW, codeW)
		}
		for wi, wRuns := range wrapped {
			if screenRow >= r.H {
				break
			}
			lineY := r.Y + screenRow
			if revSel {
				a.fill(core.Rect{X: r.X, Y: lineY, W: r.W - 1, H: 1}, a.styles.Selection)
			} else if bg != a.palette.BG {
				a.fill(core.Rect{X: r.X, Y: lineY, W: r.W - 1, H: 1}, tcell.StyleDefault.Background(bg))
			}
			if wi == 0 {
				a.put(r.X, lineY, gutterW, fmt.Sprintf("%*d ", gutterW-1, lineIdx+1), numSt)
			} else {
				a.put(r.X, lineY, gutterW, blankGutter, numSt)
			}
			a.drawRenderedLine(r.X+gutterW, lineY, codeW, renderedLine{runs: wRuns, style: baseSt})
			clickedLine := lineIdx
			a.registerClick(core.Rect{X: r.X, Y: lineY, W: max(0, r.W-1), H: 1}, func() {
				a.focusPane(paneID)
				a.focus = FocusFiles
				v.focusTree = false
				v.codeLine = clickedLine
			})
			screenRow++
		}
	}
	a.drawScrollbar(r.X+r.W-1, r.Y, r.H, total, v.codeScroll, r.H)
}

func (a *App) highlightedLineRuns(line string, spans []syntax.Span, baseSt tcell.Style) []styledRun {
	if line == "" {
		return nil
	}
	if len(spans) == 0 {
		return []styledRun{{text: expandTabs(line, 2), style: baseSt}}
	}
	bg := baseSt.GetBackground()
	runs := make([]styledRun, 0, len(spans)*2+1)
	byteIdx := 0
	for _, sp := range spans {
		if sp.Start > len(line) {
			break
		}
		s := max(byteIdx, sp.Start)
		e := min(len(line), sp.End)
		if s > byteIdx {
			runs = append(runs, styledRun{text: expandTabs(line[byteIdx:s], 2), style: baseSt})
		}
		if e > s {
			spSt := a.palette.syntaxStyle(sp.Token, bg)
			if baseSt.HasBold() {
				spSt = spSt.Bold(true)
			}
			if baseSt.HasItalic() {
				spSt = spSt.Italic(true)
			}
			runs = append(runs, styledRun{text: expandTabs(line[s:e], 2), style: spSt})
			byteIdx = e
		}
	}
	if byteIdx < len(line) {
		runs = append(runs, styledRun{text: expandTabs(line[byteIdx:], 2), style: baseSt})
	}
	return runs
}

func (a *App) drawHighlightedLine(x, y, maxW int, line string, spans []syntax.Span, bg tcell.Color) {
	a.drawStyledHighlightedLine(x, y, maxW, line, spans, tcell.StyleDefault.Background(bg).Foreground(a.palette.FG))
}

func (a *App) drawStyledHighlightedLine(x, y, maxW int, line string, spans []syntax.Span, baseSt tcell.Style) {
	if len(spans) == 0 {
		a.put(x, y, maxW, strings.ReplaceAll(line, "\t", "  "), baseSt)
		return
	}
	bg := baseSt.GetBackground()
	pos := 0
	byteIdx := 0
	writeSeg := func(seg string, st tcell.Style) {
		if pos >= maxW || seg == "" {
			return
		}
		seg = strings.ReplaceAll(seg, "\t", "  ")
		pos += a.put(x+pos, y, maxW-pos, seg, st)
	}
	for _, sp := range spans {
		if sp.Start > len(line) {
			break
		}
		s := max(byteIdx, sp.Start)
		e := min(len(line), sp.End)
		if s > byteIdx {
			writeSeg(line[byteIdx:s], baseSt)
		}
		if e > s {
			spSt := a.palette.syntaxStyle(sp.Token, bg)
			if baseSt.HasBold() {
				spSt = spSt.Bold(true)
			}
			if baseSt.HasItalic() {
				spSt = spSt.Italic(true)
			}
			writeSeg(line[s:e], spSt)
			byteIdx = e
		}
	}
	if byteIdx < len(line) {
		writeSeg(line[byteIdx:], baseSt)
	}
}

func (a *App) handleFilesKey(e *tcell.EventKey, name string) {
	vs := a.currentView()
	ws := vs.WS
	if ws == nil {
		return
	}
	p := vs.ActivePane
	fc := paneFilesCtrl(ws, p)
	if p == nil || fc == nil {
		return
	}
	v := a.filesView(p.ID)

	// Active filter typing inside file tree
	if v.filterMode {
		switch name {
		case "escape":
			v.filterMode = false
			v.filter = ""
			v.filterInput.Clear()
			v.treeCacheValid = false
		case "enter":
			v.filterMode = false
		default:
			v.filterInput.SyncFrom(v.filter)
			if handled, changed := v.filterInput.HandleKey(e, name); handled && changed {
				v.filter = v.filterInput.Value()
				v.treeIdx = 0
				v.followTree = true
				v.treeCacheValid = false
			}
		}
		return
	}

	// Active search typing inside code preview
	if v.searchMode {
		switch name {
		case "escape":
			v.searchMode = false
			v.searchQuery = ""
			v.searchInput.Clear()
		case "enter":
			v.searchMode = false
			snap := fc.Snapshot()
			v.syncOpenedFile(snap.RelPath)
			if isMarkdownFile(snap.RelPath) && !v.mdRawMode {
				a.findNextInMarkdownPreview(snap, v)
			} else {
				a.findNextInFile(snap, v, true)
			}
		default:
			v.searchInput.SyncFrom(v.searchQuery)
			if handled, changed := v.searchInput.HandleKey(e, name); handled && changed {
				v.searchQuery = v.searchInput.Value()
			}
		}
		return
	}

	if name == "tab" {
		if fc.Snapshot().RelPath != "" {
			v.focusTree = !v.focusTree
		}
		return
	}

	if v.focusTree {
		entries, _ := v.treeRowsCached(fc)
		switch name {
		case "escape":
			if v.filter != "" {
				v.filter = ""
				v.filterInput.Clear()
				v.treeIdx = 0
				v.treeCacheValid = false
				return
			}
			a.focusKind(core.PaneAgent)
			a.focus = FocusAgentInput
		case "/":
			v.filterMode = true
			v.filterInput.SyncFrom(v.filter)
		case "j", "down":
			if v.treeIdx+1 < len(entries) {
				v.treeIdx++
				v.followTree = true
			}
		case "k", "up":
			if v.treeIdx > 0 {
				v.treeIdx--
				v.followTree = true
			}
		case "h", "left", "backspace":
			// Collapse expanded dir, or jump back up to parent directory!
			if v.treeIdx >= 0 && v.treeIdx < len(entries) {
				ent := entries[v.treeIdx]
				if ent.Dir && ent.Expanded {
					a.toggleDirAsync(fc, p.ID, ent.Path)
					return
				}
				if ent.Depth > 0 {
					parentDir := filepath.Dir(ent.Path)
					for i := v.treeIdx - 1; i >= 0; i-- {
						if entries[i].Dir && entries[i].Path == parentDir {
							v.treeIdx = i
							v.followTree = true
							return
						}
					}
				}
			}
		case "enter", "l", "right":
			if v.treeIdx >= 0 && v.treeIdx < len(entries) {
				ent := entries[v.treeIdx]
				if ent.Dir {
					a.toggleDirAsync(fc, p.ID, ent.Path)
				} else {
					a.recordMRUFile(ws.Root, ent.Path)
					a.openFileAsync(fc, p.ID, ent.Path, func() {
						v.codeLine = 0
						v.codeScroll = 0
						v.horizScroll = 0
						v.mdScroll = 0
						v.mdRawMode = false
						v.mdMatchLine = -1
						v.selAnchor = -1
						v.focusTree = false
					})
				}
			}
		}
		return
	}

	// Code viewer / Markdown preview navigation & back-to-tree controls
	snap := fc.Snapshot()
	v.syncOpenedFile(snap.RelPath)
	inMDPreview := isMarkdownFile(snap.RelPath) && !v.mdRawMode
	switch name {
	case "m":
		if isMarkdownFile(snap.RelPath) {
			v.mdRawMode = !v.mdRawMode
			v.selAnchor = -1
			v.mdMatchLine = -1
			if v.mdRawMode {
				a.Toast("Markdown: Raw source")
			} else {
				a.Toast("Markdown: Formatted preview")
			}
		}
	case "w":
		if !inMDPreview {
			v.wrap = !v.wrap
			v.horizScroll = 0
			if v.wrap {
				a.Toast("Files: Soft wrap on")
			} else {
				a.Toast("Files: Soft wrap off")
			}
		}
	case "0":
		if !inMDPreview {
			v.horizScroll = 0
		}
	case "y":
		if len(snap.Lines) > 0 {
			lbl := filepath.Base(snap.RelPath)
			if snap.Truncated {
				lbl += " (first 1 MiB, truncated)"
			}
			a.copyToClipboard(strings.Join(snap.Lines, "\n"), lbl)
		}
	case "escape":
		if v.selAnchor >= 0 {
			v.selAnchor = -1
			return
		}
		if v.searchQuery != "" {
			v.searchQuery = ""
			v.searchInput.SetValue("")
			v.mdMatchLine = -1
			return
		}
		// Always step back to the file tree first (critical on narrow panes!).
		v.focusTree = true
	case "backspace":
		v.selAnchor = -1
		v.focusTree = true
	case "h", "left":
		if !inMDPreview && !v.wrap && v.horizScroll > 0 {
			v.horizScroll = max(0, v.horizScroll-4)
			return
		}
		v.selAnchor = -1
		v.focusTree = true
	case "l", "right":
		if !inMDPreview && !v.wrap {
			v.horizScroll = min(v.maxHorizScroll, v.horizScroll+4)
		}
	case "shift+left":
		if !inMDPreview && !v.wrap {
			v.horizScroll = max(0, v.horizScroll-12)
		}
	case "shift+right":
		if !inMDPreview && !v.wrap {
			v.horizScroll = min(v.maxHorizScroll, v.horizScroll+12)
		}
	case "/":
		v.searchMode = true
		v.searchQuery = ""
		v.searchInput.SetValue("")
		v.mdMatchLine = -1
	case "j", "down":
		if inMDPreview {
			v.mdScroll++
		} else if v.codeLine+1 < len(snap.Lines) {
			v.codeLine++
			v.followCode = true
		}
	case "k", "up":
		if inMDPreview {
			v.mdScroll = max(0, v.mdScroll-1)
		} else if v.codeLine > 0 {
			v.codeLine--
			v.followCode = true
		}
	case "pagedown", "ctrl+d":
		if inMDPreview {
			v.mdScroll += 15
		} else {
			v.codeLine = min(max(0, len(snap.Lines)-1), v.codeLine+15)
			v.followCode = true
		}
	case "pageup", "ctrl+u":
		if inMDPreview {
			v.mdScroll = max(0, v.mdScroll-15)
		} else {
			v.codeLine = max(0, v.codeLine-15)
			v.followCode = true
		}
	case "g":
		if inMDPreview {
			if e.Str() == "G" {
				v.mdScroll = max(0, len(v.mdCacheRows)-1)
			} else {
				v.mdScroll = 0
			}
		} else {
			if e.Str() == "G" {
				v.codeLine = max(0, len(snap.Lines)-1)
			} else {
				v.codeLine = 0
			}
			v.followCode = true
		}
	case "shift+g":
		if inMDPreview {
			v.mdScroll = max(0, len(v.mdCacheRows)-1)
		} else {
			v.codeLine = max(0, len(snap.Lines)-1)
			v.followCode = true
		}
	case "n":
		if inMDPreview {
			a.findNextInMarkdownPreview(snap, v)
		} else {
			a.findNextInFile(snap, v, true)
		}
	case "v":
		if inMDPreview {
			a.Toast("Press m to switch to Raw source for line selection")
			return
		}
		if v.selAnchor >= 0 {
			v.selAnchor = -1
		} else {
			v.selAnchor = v.codeLine
		}
	case "enter", "@":
		if snap.RelPath != "" {
			ref := mentionPath(snap.RelPath)
			if !inMDPreview {
				if lo, hi, ok := v.selectedRange(); ok {
					ref = fmt.Sprintf("%s:L%d-L%d", ref, lo+1, hi+1)
					v.selAnchor = -1
				} else if len(snap.Lines) > 0 && name == "@" {
					ref = fmt.Sprintf("%s:L%d", ref, v.codeLine+1)
				}
			}
			a.sendRefToAgent(ws, ref)
		}
	default:
		if !inMDPreview && !v.wrap {
			switch e.Str() {
			case "H":
				v.horizScroll = max(0, v.horizScroll-12)
			case "L":
				v.horizScroll = min(v.maxHorizScroll, v.horizScroll+12)
			}
		}
	}
}

func (a *App) ensureMarkdownPreviewCache(snap core.FilePreviewSnapshot, v *filesPaneView, w int) []renderedLine {
	if w < 3 {
		w = 3
	}
	if v.mdCachePath != snap.RelPath || !sameStringSliceHeader(v.mdCacheLines, snap.Lines) || v.mdCacheWidth != w || v.mdCachePal != a.palette || v.mdCacheASCII != a.ascii {
		v.mdCachePath = snap.RelPath
		v.mdCacheLines = snap.Lines
		v.mdCacheWidth = w
		v.mdCachePal = a.palette
		v.mdCacheASCII = a.ascii
		v.mdCacheRows = a.renderMarkdown(strings.Join(snap.Lines, "\n"), w, mdRenderOpts{
			AllowFrontmatter: true,
			ShowCodeLineNums: true,
		})
	}
	return v.mdCacheRows
}

func (a *App) drawFilesMarkdownPreview(r core.Rect, snap core.FilePreviewSnapshot, v *filesPaneView, paneID int) {
	if r.W < 4 || r.H <= 0 {
		return
	}
	w := max(3, r.W-3)
	rows := a.ensureMarkdownPreviewCache(snap, v, w)
	total := len(rows)
	maxScroll := max(0, total-r.H)
	if v.mdScroll > maxScroll {
		v.mdScroll = maxScroll
	}
	if v.mdScroll < 0 {
		v.mdScroll = 0
	}

	for i := 0; i < min(r.H, total-v.mdScroll); i++ {
		rowIdx := v.mdScroll + i
		line := rows[rowIdx]
		y := r.Y + i
		isMatch := v.searchQuery != "" && rowIdx == v.mdMatchLine
		if isMatch {
			a.fill(core.Rect{X: r.X, Y: y, W: r.W - 1, H: 1}, a.styles.Selection)
			a.put(r.X+1, y, w, line.text, a.styles.Selection.Bold(true))
		} else {
			bg := line.style.GetBackground()
			if line.fill || bg == a.palette.Raised || bg == a.palette.Selection || bg == a.palette.Surface || bg == a.palette.CodeBG || bg == a.palette.DiffAddBG || bg == a.palette.DiffDelBG {
				if bg != a.palette.BG {
					a.fill(core.Rect{X: r.X, Y: y, W: r.W - 1, H: 1}, line.style)
				}
			}
			a.drawRenderedLine(r.X+1, y, w, line)
		}
		a.registerClick(core.Rect{X: r.X, Y: y, W: max(0, r.W-1), H: 1}, func() {
			a.focusPane(paneID)
			a.focus = FocusFiles
			v.focusTree = false
		})
	}
	a.drawScrollbar(r.X+r.W-1, r.Y, r.H, total, v.mdScroll, r.H)
}

func (a *App) findNextInMarkdownPreview(snap core.FilePreviewSnapshot, v *filesPaneView) {
	q := strings.ToLower(strings.TrimSpace(v.searchQuery))
	if q == "" {
		return
	}
	w := v.mdCacheWidth
	if v.codeRect.W >= 6 {
		w = max(3, v.codeRect.W-3)
	}
	if w < 3 {
		w = 80
	}
	rows := a.ensureMarkdownPreviewCache(snap, v, w)
	if len(rows) == 0 {
		return
	}
	n := len(rows)
	start := v.mdMatchLine
	if start < 0 || start >= n {
		start = v.mdScroll - 1
	}
	for i := 1; i <= n; i++ {
		idx := (start + i) % n
		if strings.Contains(strings.ToLower(rows[idx].text), q) {
			v.mdMatchLine = idx
			v.mdScroll = max(0, idx-2)
			return
		}
	}
	v.mdMatchLine = -1
	a.Toast("No match for " + v.searchQuery)
}

func (a *App) findNextInFile(snap core.FilePreviewSnapshot, v *filesPaneView, forward bool) {
	q := strings.ToLower(strings.TrimSpace(v.searchQuery))
	if q == "" || len(snap.Lines) == 0 {
		return
	}
	n := len(snap.Lines)
	step := 1
	if !forward {
		step = -1
	}
	for i := 1; i <= n; i++ {
		idx := (v.codeLine + i*step + n) % n
		if strings.Contains(strings.ToLower(snap.Lines[idx]), q) {
			v.codeLine = idx
			v.followCode = true
			return
		}
	}
	a.Toast("No match for " + v.searchQuery)
}

// sendRefToAgent inserts @path or @path:L1-L2 directly into the active Agent composer and focuses it.
func (a *App) sendRefToAgent(ws *core.Workspace, ref string) {
	ap := a.focusKind(core.PaneAgent)
	if ap == nil {
		return
	}
	av := a.agentView(ap.ID)
	if len(av.input) > 0 && av.input[len(av.input)-1] != ' ' {
		av.insertText(" ")
	}
	av.insertText(ref + " ")
	a.focus = FocusAgentInput
	a.Toast("Inserted " + ref + " into Agent")
}

// Show the basename before spending columns on its parents.
func (a *App) fitFilePath(path string, width int) string {
	if displayWidth(path) <= width {
		return path
	}
	parts := strings.FieldsFunc(path, func(r rune) bool { return r == '/' || r == '\\' })
	if len(parts) < 2 {
		return a.fit(path, width)
	}
	tail := parts[len(parts)-1]
	for i := len(parts) - 2; i > 0; i-- {
		next := parts[i] + "/" + tail
		if displayWidth(a.ellipsis()+"/"+next) > width {
			break
		}
		tail = next
	}
	if displayWidth(a.ellipsis()+"/"+tail) <= width {
		return a.ellipsis() + "/" + tail
	}
	return a.fit(tail, width)
}
