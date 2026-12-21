package tui

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/daemon"
	"github.com/gdamore/tcell/v3"
)

type badgeTone uint8

const (
	toneDefault badgeTone = iota
	toneMuted
	toneInfo
	toneSuccess
	toneWarning
	toneDanger
	toneAccent
)

type ModalItem struct {
	buttons      []modalButton
	task         *taskRow
	warning      bool
	Section      bool
	Label        string
	AgentState   string // optional semantic color for agent status badges
	Detail       string
	Badge        string
	BadgeTone    badgeTone
	Value        string
	Active       bool
	MRUBoost     int
	Action       func()
	OnRightClick func(anchor core.Rect)
}

// Modal is the single unified overlay widget powering Command Palette, Quick Open,
// New Workspace/Worktree, Agent/Model/Theme pickers, and API Key setup.
type Modal struct {
	formOwner    *FormModal
	formFieldKey string
	taskTable    *viewTable
	list         viewList
	projectMode  string
	Title        string
	Placeholder  string
	Hint         string
	Input        string
	Secret       bool
	Filterable   bool
	IsFilePath   bool
	Items        []ModalItem
	Visible      []ModalItem
	Selected     int
	OnSubmit     func(input string)
	OnHighlight  func(item ModalItem, idx int)
	OnCancel     func()

	// Confirm modals accept y/n shortcuts in addition to Enter/Esc.
	Confirm bool

	// BodyLines renders optional multi-line read-only details above Items
	// (used by confirmation dialogs and operation summaries).
	BodyLines []string
	// ScrollableBody dynamically wraps BodyLines to the modal width and enables
	// vertical scrolling with a scrollbar instead of truncating at 12 lines.
	ScrollableBody bool
	// Wide uses a larger modal footprint (up to 110 cols) for inspecting long
	// commands or multi-line details.
	Wide bool
	// OnKey optionally intercepts key events before default modal handling.
	OnKey func(e *tcell.EventKey, name string) bool
	// OnInputChange runs when text input changes, before refiltering.
	OnInputChange func(input string)

	// Dropdown renders as a compact anchored menu at Anchor instead of a centered dialog.
	Dropdown bool
	Anchor   *core.Rect
	MaxRows  int
	NoBack   bool
	Loading  bool

	rect            core.Rect
	mouseSelect     bool
	itemRect        core.Rect
	firstItem       int
	bodyScroll      int
	bodyRect        core.Rect
	bodyWrapW       int
	bodyWrapped     []string
	bodyViewH       int
	visibleMatches  [][]int
	textInput       TextInput
	lastHiliteInit  bool
	lastHiliteEmpty bool
	lastHiliteKey   string
}

func (m *Modal) notifyHighlight() {
	if m == nil || m.OnHighlight == nil {
		return
	}
	if len(m.Visible) == 0 {
		if !m.lastHiliteInit || !m.lastHiliteEmpty {
			m.lastHiliteInit = true
			m.lastHiliteEmpty = true
			m.lastHiliteKey = ""
			m.OnHighlight(ModalItem{}, -1)
		}
		return
	}
	if m.Selected < 0 {
		m.Selected = 0
	}
	if m.Selected >= len(m.Visible) {
		m.Selected = len(m.Visible) - 1
	}
	it := m.Visible[m.Selected]
	key := it.Value + "\x00" + it.Label + "\x00" + it.Detail
	if m.lastHiliteInit && !m.lastHiliteEmpty && m.lastHiliteKey == key {
		return
	}
	m.lastHiliteInit = true
	m.lastHiliteEmpty = false
	m.lastHiliteKey = key
	m.OnHighlight(it, m.Selected)
}

func (m *Modal) applyTextChange() {
	m.Input = m.textInput.Value()
	if m.OnInputChange != nil {
		m.OnInputChange(m.Input)
	}
	if m.Filterable {
		m.Selected = 0
	}
	m.refilter()
}

func (m *Modal) isSelectable(idx int) bool {
	return idx >= 0 && idx < len(m.Visible) && !m.Visible[idx].Section
}

func (m *Modal) clampSelection() {
	if len(m.Visible) == 0 {
		m.Selected = 0
		return
	}
	if m.Selected >= len(m.Visible) {
		m.Selected = len(m.Visible) - 1
	}
	if m.Selected < 0 {
		m.Selected = 0
	}
	if !m.Visible[m.Selected].Section {
		return
	}
	for i := m.Selected + 1; i < len(m.Visible); i++ {
		if !m.Visible[i].Section {
			m.Selected = i
			return
		}
	}
	for i := m.Selected - 1; i >= 0; i-- {
		if !m.Visible[i].Section {
			m.Selected = i
			return
		}
	}
	m.Selected = 0
}

func (m *Modal) stepSelection(delta int) bool {
	if len(m.Visible) == 0 || delta == 0 {
		return false
	}
	prev := m.Selected
	if delta == 1 || delta == -1 {
		for i := m.Selected + delta; i >= 0 && i < len(m.Visible); i += delta {
			if !m.Visible[i].Section {
				m.Selected = i
				if m.Selected != prev {
					m.notifyHighlight()
					return true
				}
				return false
			}
		}
		return false
	}
	target := m.Selected + delta
	if target < 0 {
		target = 0
	} else if target >= len(m.Visible) {
		target = len(m.Visible) - 1
	}
	dir := 1
	if delta < 0 {
		dir = -1
	}
	for i := target; i >= 0 && i < len(m.Visible); i += dir {
		if !m.Visible[i].Section {
			m.Selected = i
			if m.Selected != prev {
				m.notifyHighlight()
				return true
			}
			return false
		}
	}
	for i := target - dir; i >= 0 && i < len(m.Visible); i -= dir {
		if !m.Visible[i].Section {
			m.Selected = i
			if m.Selected != prev {
				m.notifyHighlight()
				return true
			}
			return false
		}
	}
	return false
}

func (m *Modal) refilter() {
	if !m.Filterable {
		m.Visible = m.Items
		m.visibleMatches = nil
		m.clampSelection()
		return
	}
	q := strings.TrimSpace(m.Input)
	if q == "" {
		hasMRU := false
		for _, it := range m.Items {
			if it.MRUBoost > 0 {
				hasMRU = true
				break
			}
		}
		if hasMRU {
			out := make([]ModalItem, len(m.Items))
			copy(out, m.Items)
			sort.SliceStable(out, func(i, j int) bool {
				return out[i].MRUBoost > out[j].MRUBoost
			})
			m.Visible = out
		} else {
			m.Visible = m.Items
		}
		m.visibleMatches = nil
	} else {
		type scoredItem struct {
			item    ModalItem
			score   int
			matches []int
		}
		query := prepareFuzzyQuery(q)
		scored := make([]scoredItem, 0, min(128, len(m.Items)))
		for _, it := range m.Items {
			if it.Section {
				continue
			}
			if !query.possible(it.Label, it.Detail, it.Badge, it.Value) {
				continue
			}
			// Prefer fuzzy match directly against Label so highlights align cleanly;
			// fall back to combined Label + Detail + Badge for multi-field queries.
			if res := query.score(it.Label, m.IsFilePath); res.matched {
				scored = append(scored, scoredItem{
					item:    it,
					score:   res.score + 20 + it.MRUBoost,
					matches: res.indices,
				})
				continue
			}
			combined := it.Label
			if it.Detail != "" {
				combined += " " + it.Detail
			}
			if it.Badge != "" {
				combined += " " + it.Badge
			}
			if it.Value != "" {
				combined += " " + it.Value
			}
			if len(combined) == len(it.Label) {
				continue
			}
			if res := query.score(combined, m.IsFilePath); res.matched {
				lblLen := len([]rune(it.Label))
				var lblIdx []int
				for _, idx := range res.indices {
					if idx < lblLen {
						lblIdx = append(lblIdx, idx)
					}
				}
				scored = append(scored, scoredItem{
					item:    it,
					score:   res.score + it.MRUBoost,
					matches: lblIdx,
				})
			}
		}
		sort.SliceStable(scored, func(i, j int) bool {
			return scored[i].score > scored[j].score
		})
		out := make([]ModalItem, len(scored))
		matches := make([][]int, len(scored))
		for i, s := range scored {
			out[i] = s.item
			matches[i] = s.matches
		}
		m.Visible = out
		m.visibleMatches = matches
	}
	m.clampSelection()
}

func (a *App) openModal(m *Modal) {
	if !a.inModalAction {
		a.dismissAllModals()
	} else if a.modal != nil && a.modal != m && a.modal.OnCancel != nil {
		a.modal.OnCancel()
	}
	m.refilter()
	m.clampSelection()
	if m.OnHighlight != nil && len(m.Visible) > 0 && m.Selected >= 0 && m.Selected < len(m.Visible) {
		it := m.Visible[m.Selected]
		m.lastHiliteInit = true
		m.lastHiliteEmpty = false
		m.lastHiliteKey = it.Value + "\x00" + it.Label + "\x00" + it.Detail
	}
	a.modal = m
}

func (a *App) closeModalOrBack() {
	if a.modal != nil && a.modal.formOwner != nil {
		a.formModal = a.modal.formOwner
		a.modal = nil
		return
	}
	if a.modal != nil && a.modal.OnCancel != nil {
		a.modal.OnCancel()
	}
	if n := len(a.modalStack); n > 0 {
		a.modal = a.modalStack[n-1]
		a.modalStack = a.modalStack[:n-1]
		return
	}
	a.modal = nil
}

func (a *App) dismissAllModals() {
	if a.formModal != nil && a.formModal.OnCancel != nil {
		a.formModal.OnCancel()
	}
	a.formModal = nil
	if a.modal != nil && a.modal.OnCancel != nil {
		a.modal.OnCancel()
	}
	for i := len(a.modalStack) - 1; i >= 0; i-- {
		if a.modalStack[i] != nil && a.modalStack[i].OnCancel != nil {
			a.modalStack[i].OnCancel()
		}
	}
	a.modal = nil
	a.modalStack = nil
}

func ensureModalBodyWrapped(m *Modal, width int) []string {
	if width < 4 {
		width = 4
	}
	if m.bodyWrapW == width && m.bodyWrapped != nil {
		return m.bodyWrapped
	}
	out := make([]string, 0, len(m.BodyLines))
	for _, raw := range m.BodyLines {
		if raw == "" {
			out = append(out, "")
			continue
		}
		out = append(out, wrapText(raw, width)...)
	}
	m.bodyWrapW = width
	m.bodyWrapped = out
	return out
}

func (a *App) drawModal(screenW, screenH int) {
	m := a.modal
	if m == nil {
		return
	}
	if m.Dropdown && m.Anchor != nil {
		a.drawDropdown(screenW, screenH, m)
		return
	}
	w := min(78, screenW-2, max(36, screenW-8))
	if m.Wide {
		w = min(110, screenW-2, max(44, screenW-4))
	}
	listH := min(14, max(0, len(m.Visible)))
	if (len(m.Items) > 0 || m.Loading) && listH == 0 {
		listH = 1 // show "No matches" or loading spinner
	}
	showInput := m.Filterable || m.OnSubmit != nil
	bodyH := 0
	var wrappedBody []string
	bodyHasSB := false
	bodyTextW := max(4, w-4)
	var h, y int
	if m.ScrollableBody && len(m.BodyLines) > 0 {
		maxH := max(8, screenH-4)
		if screenH < 14 {
			maxH = max(6, screenH-2)
		}
		fixedH := 4
		if listH == 0 {
			fixedH = 3
		}
		if showInput {
			fixedH += 2
		}
		if listH > 0 {
			listH = min(listH, 10, max(1, maxH-fixedH-2))
		}
		availBodyH := max(2, maxH-fixedH-listH)
		if m.bodyWrapW == max(4, w-5) && w-2 > 12 && m.bodyWrapped != nil && len(m.bodyWrapped) > availBodyH {
			bodyHasSB = true
			bodyTextW = max(4, w-5)
			wrappedBody = m.bodyWrapped
			bodyH = availBodyH
		} else {
			wrappedBody = ensureModalBodyWrapped(m, bodyTextW)
			bodyH = min(len(wrappedBody), availBodyH)
			if len(wrappedBody) > bodyH && w-2 > 12 {
				bodyHasSB = true
				bodyTextW = max(4, w-5)
				wrappedBody = ensureModalBodyWrapped(m, bodyTextW)
				bodyH = min(len(wrappedBody), availBodyH)
			}
		}
		h = min(maxH, fixedH+bodyH+listH)
		y = max(1, (screenH-h)/2)
		maxScroll := max(0, len(wrappedBody)-bodyH)
		if m.bodyScroll > maxScroll {
			m.bodyScroll = maxScroll
		}
		if m.bodyScroll < 0 {
			m.bodyScroll = 0
		}
	} else {
		if len(m.BodyLines) > 0 {
			bodyH = min(12, len(m.BodyLines))
		}
		if showInput {
			h = 5 + listH
			if bodyH > 0 {
				h += bodyH + 1
			}
		} else {
			h = 4 + bodyH + listH
		}
		if h > screenH-4 {
			h = max(6, screenH-4)
			if !showInput {
				avail := max(2, h-4)
				if listH > avail-1 {
					listH = max(1, avail/2)
				}
				bodyH = max(1, min(len(m.BodyLines), avail-listH))
			} else {
				listH = max(1, h-5)
				bodyH = 0
			}
		}
		y = max(1, (screenH-h)/3)
	}
	x := (screenW - w) / 2
	m.rect = core.Rect{X: x, Y: y, W: w, H: h}
	m.itemRect = core.Rect{}
	m.bodyRect = core.Rect{}
	m.bodyViewH = 0

	a.fill(m.rect, a.styles.Raised)
	escBadge := "Esc"
	if len(a.modalStack) > 0 {
		escBadge = "Esc back"
	}
	headerBadge := escBadge
	headerBadgeSt := a.styles.Muted
	switch {
	case m.Loading:
		headerBadge = spinnerGlyph(a.animFrame, a.ascii) + " loading"
		headerBadgeSt = a.styles.Accent.Bold(true)
	case m.ScrollableBody && len(wrappedBody) > bodyH && bodyH > 0:
		headerBadge = fmt.Sprintf("L%d-%d/%d", m.bodyScroll+1, min(len(wrappedBody), m.bodyScroll+bodyH), len(wrappedBody)) + a.dotSep() + escBadge
	case len(m.Items) > 0:
		visN := len(m.Visible)
		totN := len(m.Items)
		var countBadge string
		if visN == 0 {
			countBadge = fmt.Sprintf("0/%d", totN)
		} else if visN != totN {
			countBadge = fmt.Sprintf("%d/%d (%d)", m.Selected+1, visN, totN)
		} else {
			countBadge = fmt.Sprintf("%d/%d", m.Selected+1, totN)
		}
		headerBadge = countBadge + a.dotSep() + escBadge
	}
	inner := a.drawPaneFrame(m.rect, m.Title, headerBadge, headerBadgeSt, true, 0)

	curY := inner.Y
	if showInput {
		// Input field row with horizontal cursor-following panning
		inR := core.Rect{X: inner.X + 1, Y: curY, W: max(0, inner.W-2), H: 1}
		a.fill(inR, a.styles.Surface)
		m.textInput.SyncFrom(m.Input)
		cx := m.textInput.Render(
			a,
			inR.X+1, inR.Y, max(0, inR.W-2),
			a.styles.Surface.Foreground(a.palette.FG),
			a.styles.Surface.Foreground(a.palette.Muted),
			a.cleanASCII(m.Placeholder),
			m.Secret,
		)
		if a.screen != nil {
			a.screen.ShowCursor(cx, inR.Y)
		}
		curY += 2
	}

	if bodyH > 0 {
		if m.ScrollableBody && len(wrappedBody) > 0 {
			m.bodyRect = core.Rect{X: inner.X + 1, Y: curY, W: bodyTextW, H: bodyH}
			m.bodyViewH = bodyH
			for i := 0; i < bodyH && m.bodyScroll+i < len(wrappedBody); i++ {
				line := wrappedBody[m.bodyScroll+i]
				st := a.styles.Raised.Foreground(a.palette.FG)
				trim := strings.TrimSpace(line)
				switch {
				case strings.HasPrefix(trim, "Risk:"):
					if strings.Contains(strings.ToUpper(trim), "HIGH") {
						st = a.styles.Raised.Foreground(a.palette.Danger).Bold(true)
					} else {
						st = a.styles.Raised.Foreground(a.palette.Warning).Bold(true)
					}
				case strings.HasPrefix(trim, "CWD:"), strings.HasPrefix(trim, "Tool:"), strings.HasPrefix(trim, "Title:"), strings.HasPrefix(trim, "Command:"), strings.HasPrefix(trim, "Payload:"):
					st = a.styles.Raised.Foreground(a.palette.Info).Bold(true)
				}
				a.put(inner.X+1, curY+i, bodyTextW, a.cleanASCII(line), st)
			}
			if bodyHasSB {
				a.drawScrollbar(inner.X+inner.W-1, curY, bodyH, len(wrappedBody), m.bodyScroll, bodyH)
			}
		} else {
			bodyW := max(0, inner.W-2)
			for i := 0; i < bodyH; i++ {
				line := m.BodyLines[i]
				if i == bodyH-1 && bodyH < len(m.BodyLines) {
					line = fmt.Sprintf("%s (+%d more)", a.ellipsis(), len(m.BodyLines)-bodyH+1)
				}
				st := a.styles.Raised.Foreground(a.palette.FG)
				trim := strings.TrimSpace(line)
				switch {
				case strings.HasPrefix(trim, "[OK]"):
					st = a.styles.Raised.Foreground(a.palette.Success)
				case strings.HasPrefix(trim, "[FAIL]"), strings.HasPrefix(trim, "!"):
					st = a.styles.Raised.Foreground(a.palette.Warning)
				case strings.HasPrefix(trim, "("), strings.HasPrefix(trim, "Note:"):
					st = a.styles.Raised.Foreground(a.palette.Muted)
				}
				a.put(inner.X+1, curY+i, bodyW, a.fit(a.cleanASCII(line), bodyW), st)
			}
		}
		curY += bodyH + 1
	}

	// Items list with scrollbar
	listY := curY
	if m.Loading && len(m.Items) == 0 {
		a.put(inner.X+2, listY, max(0, inner.W-4), spinnerGlyph(a.animFrame, a.ascii)+" Loading"+a.ellipsis(), a.styles.Accent)
	} else if len(m.Items) > 0 {
		if len(m.Visible) == 0 {
			a.put(inner.X+2, listY, max(0, inner.W-4), "No matching items", a.styles.Muted)
		} else {
			start := 0
			if m.Selected >= listH {
				start = m.Selected - listH + 1
			}
			rows := min(listH, len(m.Visible)-start)
			hasSB := len(m.Visible) > listH && inner.W > 12
			itemW := max(0, inner.W-2)
			if hasSB {
				itemW = max(0, itemW-1)
			}
			m.itemRect = core.Rect{X: inner.X + 1, Y: listY, W: itemW, H: rows}
			m.firstItem = start
			if m.taskTable != nil {
				a.drawTaskTable(m)
			} else {
				a.drawModalList(m)
			}
			if hasSB {
				a.drawScrollbar(inner.X+inner.W-1, listY, listH, len(m.Visible), start, listH)
			}
		}
	}

	// Footer hint
	if m.Hint != "" && inner.H >= 3 {
		a.put(inner.X+1, inner.Y+inner.H-1, max(0, inner.W-2), a.fit(a.cleanASCII(m.Hint), max(0, inner.W-2)), a.styles.Muted)
	}
}

// drawDropdown renders a compact menu anchored directly below (or above) m.Anchor
// so clicking controls like branch, split, mode, effort, and model stays contextual.
func (a *App) drawDropdown(screenW, screenH int, m *Modal) {
	anchor := *m.Anchor

	maxDropdownRows := 12
	if m.MaxRows > 0 {
		maxDropdownRows = m.MaxRows
	}
	spaceBelow := max(0, screenH-1-(anchor.Y+anchor.H))
	spaceAbove := max(0, anchor.Y-1)
	maxSideH := min(screenH-2, max(spaceBelow, spaceAbove))
	maxRowsNoFilter := min(maxDropdownRows, max(1, maxSideH-2))

	maxRowW := displayWidth(m.Title) + 6
	maxLabelW := 0
	maxBadgeW := 0
	for _, it := range m.Items {
		lw := displayWidth(a.cleanASCII(it.Label))
		if it.Section {
			if lw+4 > maxRowW {
				maxRowW = lw + 4
			}
			continue
		}
		bw := displayWidth(a.cleanASCII(it.Badge))
		if lw > maxLabelW {
			maxLabelW = lw
		}
		if bw > maxBadgeW {
			maxBadgeW = bw
		}
		rw := lw
		if it.Detail != "" {
			rw += 5 + min(30, displayWidth(a.cleanASCII(it.Detail)))
		}
		if bw > 0 {
			rw += bw + 3
		}
		if rw > maxRowW {
			maxRowW = rw
		}
	}
	tableW := maxLabelW + maxBadgeW + 2
	if maxBadgeW > 0 {
		tableW = max(tableW, 2*maxBadgeW)
	}
	if len(m.Items) > maxRowsNoFilter {
		tableW++
	}
	if tableW > maxRowW {
		maxRowW = tableW
	}
	if m.Filterable && m.Placeholder != "" {
		if pw := displayWidth(m.Placeholder) + 4; pw > maxRowW {
			maxRowW = pw
		}
	}
	w := max(16, min(64, screenW-2, maxRowW+4))

	filterRows := 0
	if m.Filterable && (m.Input != "" || len(m.Items) > maxRowsNoFilter) {
		filterRows = 1
	}
	visibleCount := len(m.Visible)
	wantRows := max(1, min(maxDropdownRows, visibleCount))
	wantH := wantRows + 2 + filterRows

	openBelow := spaceBelow >= wantH || (spaceAbove < wantH && spaceBelow >= spaceAbove)

	var availH int
	if openBelow {
		availH = max(3+filterRows, spaceBelow)
	} else {
		availH = max(3+filterRows, spaceAbove)
	}
	h := min(wantH, availH)
	if h > screenH-2 {
		h = max(3, screenH-2)
	}
	if h < 4 {
		filterRows = 0
	}
	listH := max(1, h-2-filterRows)

	var y int
	if openBelow {
		y = anchor.Y + anchor.H
		if y+h > screenH-1 {
			y = max(1, screenH-1-h)
		}
	} else {
		y = anchor.Y - h
		if y < 1 {
			y = 1
		}
	}

	x := anchor.X
	if x+w > screenW-1 {
		x = anchor.X + anchor.W - w
	}
	if x+w > screenW {
		x = screenW - w
	}
	if x < 0 {
		x = 0
	}

	m.rect = core.Rect{X: x, Y: y, W: w, H: h}
	m.itemRect = core.Rect{}

	a.fill(m.rect, a.styles.Raised)
	badge := ""
	badgeSt := a.styles.Muted
	switch {
	case m.Loading:
		badge = spinnerGlyph(a.animFrame, a.ascii) + " loading"
		badgeSt = a.styles.Accent.Bold(true)
	case visibleCount != len(m.Items) && len(m.Items) > 0:
		if visibleCount == 0 {
			badge = fmt.Sprintf("0/%d", len(m.Items))
		} else {
			badge = fmt.Sprintf("%d/%d (%d)", m.Selected+1, visibleCount, len(m.Items))
		}
	case visibleCount > listH:
		badge = fmt.Sprintf("%d/%d", m.Selected+1, visibleCount)
	case m.Filterable && m.Input == "" && filterRows == 0:
		badge = "type to filter"
	}
	inner := a.drawPaneFrame(m.rect, m.Title, badge, badgeSt, true, 0)
	if m.Hint != "" && m.rect.W >= 18 {
		avail := m.rect.W - 6
		hint := a.cleanASCII(m.Hint)
		for displayWidth(hint) > avail {
			idx := max(strings.LastIndex(hint, " · "), strings.LastIndex(hint, " | "))
			if idx < 0 {
				hint = ""
				break
			}
			hint = hint[:idx]
		}
		if hint != "" {
			padded := " " + hint + " "
			a.put(m.rect.X+2, m.rect.Y+m.rect.H-1, displayWidth(padded), padded, a.styles.Raised.Foreground(a.palette.Muted))
		}
	}
	if inner.W <= 0 || inner.H <= 0 {
		return
	}

	listY := inner.Y
	if filterRows == 1 {
		inR := core.Rect{X: inner.X, Y: inner.Y, W: inner.W, H: 1}
		a.fill(inR, a.styles.Surface)
		prefix := "⌕ "
		if a.ascii {
			prefix = "/ "
		}
		prefixW := a.put(inR.X+1, inR.Y, max(0, inR.W-2), prefix, a.styles.Surface.Foreground(a.palette.Accent))
		textX := inR.X + 1 + prefixW
		textAvail := max(0, inR.X+inR.W-1-textX)
		ph := m.Placeholder
		if ph == "" {
			ph = "Search" + a.ellipsis()
		}
		m.textInput.SyncFrom(m.Input)
		cx := m.textInput.Render(
			a,
			textX, inR.Y, textAvail,
			a.styles.Surface.Foreground(a.palette.FG),
			a.styles.Surface.Foreground(a.palette.Muted),
			a.cleanASCII(ph),
			m.Secret,
		)
		if a.screen != nil {
			a.screen.ShowCursor(cx, inR.Y)
		}
		listY++
	}

	if m.Loading && len(m.Items) == 0 {
		a.put(inner.X+1, listY, max(0, inner.W-2), spinnerGlyph(a.animFrame, a.ascii)+" Loading"+a.ellipsis(), a.styles.Accent)
		return
	}
	if visibleCount == 0 {
		a.put(inner.X+1, listY, max(0, inner.W-2), "No matches", a.styles.Muted)
		return
	}
	start := 0
	if m.Selected >= listH {
		start = m.Selected - listH + 1
	}
	if listH > 1 && start > 0 && start == m.Selected && m.Visible[start-1].Section {
		start--
	}
	rows := min(listH, visibleCount-start)
	hasSB := visibleCount > listH && inner.W > 12
	contentW := inner.W
	if hasSB {
		contentW--
	}
	m.itemRect = core.Rect{X: inner.X, Y: listY, W: contentW, H: rows}
	m.firstItem = start
	a.drawModalList(m)
	if hasSB {
		a.drawScrollbar(inner.X+inner.W-1, listY, listH, visibleCount, start, listH)
	}
}

func (a *App) activateModalItem(idx int) bool {
	prev := a.modal
	if prev == nil || !prev.isSelectable(idx) || prev.Visible[idx].Action == nil {
		return false
	}
	return a.activateModalAction(prev.Visible[idx].Action)
}

func (a *App) activateModalAction(action func()) bool {
	prev := a.modal
	a.modal = nil
	a.inModalAction = true
	action()
	a.inModalAction = false
	if a.modal != nil && a.modal != prev && !a.modal.NoBack && !prev.Confirm && a.modal.Title != prev.Title {
		a.modalStack = append(a.modalStack, prev)
	} else if a.modal == nil {
		a.modalStack = nil
	}
	return true
}

func (a *App) handleModalKey(e *tcell.EventKey, name string) {
	m := a.modal
	if m == nil {
		return
	}
	if m.OnKey != nil && m.OnKey(e, name) {
		return
	}
	if m.ScrollableBody {
		maxScroll := max(0, len(m.bodyWrapped)-max(1, m.bodyViewH))
		switch name {
		case "tab":
			if len(m.Visible) > 0 {
				m.Selected = (m.Selected + 1) % len(m.Visible)
				m.notifyHighlight()
			}
			return
		case "backtab", "shift+tab":
			if len(m.Visible) > 0 {
				m.Selected = (m.Selected - 1 + len(m.Visible)) % len(m.Visible)
				m.notifyHighlight()
			}
			return
		case "pageup":
			m.bodyScroll = max(0, m.bodyScroll-max(1, m.bodyViewH-2))
			return
		case "pagedown":
			m.bodyScroll = min(maxScroll, m.bodyScroll+max(1, m.bodyViewH-2))
			return
		case "home":
			m.bodyScroll = 0
			return
		case "end":
			m.bodyScroll = maxScroll
			return
		case "up", "ctrl+p", "k":
			if maxScroll > 0 {
				m.bodyScroll = max(0, m.bodyScroll-1)
				return
			}
		case "down", "ctrl+n", "j":
			if maxScroll > 0 {
				m.bodyScroll = min(maxScroll, m.bodyScroll+1)
				return
			}
		}
		if e.Str() == "g" {
			m.bodyScroll = 0
			return
		}
		if e.Str() == "G" {
			m.bodyScroll = maxScroll
			return
		}
	}
	if m.Confirm {
		switch name {
		case "y":
			a.activateModalItem(0)
			return
		case "n":
			a.closeModalOrBack()
			return
		}
	}
	switch name {
	case "escape":
		if m.Dropdown && m.Filterable && m.Input != "" {
			m.textInput.Clear()
			m.Input = ""
			m.Selected = 0
			m.refilter()
			m.notifyHighlight()
			return
		}
		a.closeModalOrBack()
	case "up", "ctrl+p":
		m.stepSelection(-1)
	case "down", "ctrl+n":
		m.stepSelection(1)
	case "pageup":
		m.stepSelection(-8)
	case "pagedown":
		m.stepSelection(8)
	case "enter":
		if m.Confirm {
			a.activateModalItem(m.Selected)
			return
		}
		if a.activateModalItem(m.Selected) {
			return
		}
		if m.OnSubmit != nil {
			prev := m
			inp := m.Input
			cb := m.OnSubmit
			a.modal = nil
			a.inModalAction = true
			cb(inp)
			a.inModalAction = false
			if a.modal != nil && a.modal != prev && !a.modal.NoBack && a.modal.Title != prev.Title {
				a.modalStack = append(a.modalStack, prev)
			} else if a.modal == nil {
				a.modalStack = nil
			}
		}
	default:
		editable := !m.Confirm && (m.Filterable || m.OnSubmit != nil)
		if !editable && !m.Confirm {
			switch name {
			case "j":
				m.stepSelection(1)
				return
			case "k":
				m.stepSelection(-1)
				return
			}
		}
		if editable {
			m.textInput.SyncFrom(m.Input)
			if handled, changed := m.textInput.HandleKey(e, name); handled {
				if changed {
					m.applyTextChange()
					m.notifyHighlight()
				}
			}
		}
	}
}

// --- Built-in Modals ---

func (a *App) openCommandPalette() {
	items := []ModalItem{
		{Label: "Toggle Terminal", Detail: "Open / focus / hide (kept alive) the terminal pane", Badge: a.shortcutBadge("pane.terminal", ""), Action: func() {
			a.togglePane(core.PaneTerminal)
		}},
		{Label: "Toggle Terminal Lock (Passthrough)", Detail: "Lock / unlock terminal passthrough so all keys go straight to PTY", Badge: a.shortcutBadge("workbench.toggle_lock", "Ctrl+Space g"), Action: a.toggleTerminalLock},
		{Label: "Toggle Diff Review", Detail: "Open / focus / hide multi-file Agent & Git diff review", Badge: a.shortcutBadge("pane.diff", ""), Action: func() {
			a.togglePane(core.PaneDiff)
		}},
		{Label: "Toggle Files (Read-Only)", Detail: "Open / focus / hide read-only file browser & viewer", Badge: a.shortcutBadge("pane.files", ""), Action: func() {
			a.togglePane(core.PaneFiles)
		}},
		{Label: "Git: Local Branches…", Detail: "List local branches and switch this workspace's checkout", Badge: a.shortcutBadge("git.branches", ""), Action: a.openBranchModal},
		{Label: "Git: History & Branches", Detail: "Browse commits, commit diffs, branches, and stashes", Badge: a.shortcutBadge("git.history", ""), Action: a.openHistoryView},
		{Label: "Git: Pull Requests", Detail: "Browse Open/Merged/Closed PRs, PR diffs, reviews, and actions (gh)", Badge: a.shortcutBadge("git.pr", ""), Action: a.openPRView},
		{Label: "Git: Issues", Detail: "Browse Open/Closed GitHub issues, comments, and send to Agent (gh)", Badge: a.shortcutBadge("git.issues", ""), Action: a.openIssuesView},
		{Label: "Git: Commit Staged Changes…", Detail: "Commit staged changes (with optional amend)", Badge: a.shortcutBadge("git.commit", ""), Action: func() { a.openCommitModal(a.currentWorkspace()) }},
		{Label: "Git: Fetch", Detail: "Fetch latest refs from remote (`git fetch --prune`)", Badge: a.shortcutBadge("git.fetch", ""), Action: func() { a.runGitSyncOp(a.currentWorkspace(), "fetch") }},
		{Label: "Git: Pull", Detail: "Fast-forward pull from upstream (`git pull --ff-only`)", Badge: a.shortcutBadge("git.pull", ""), Action: func() { a.runGitSyncOp(a.currentWorkspace(), "pull") }},
		{Label: "Git: Push", Detail: "Push current branch to remote", Badge: a.shortcutBadge("git.push", ""), Action: func() { a.runGitSyncOp(a.currentWorkspace(), "push") }},
		{Label: "Git: Stash Changes…", Detail: "Save tracked local changes onto the stash stack", Badge: a.shortcutBadge("git.stash", ""), Action: func() { a.openStashPushModal(a.currentWorkspace()) }},
		{Label: "Git: Create Pull Request…", Detail: "Open a new pull request from the current branch (gh)", Badge: a.shortcutBadge("git.pr_create", ""), Action: func() { a.openCreatePRModal(a.currentWorkspace()) }},
		{Label: "Git: Create Issue…", Detail: "Open a new GitHub issue in this repository (gh)", Badge: a.shortcutBadge("git.issue_create", ""), Action: func() { a.openCreateIssueModal(a.currentWorkspace()) }},
		{Label: "Hide Pane", Detail: "Hide the focused pane but keep it running", Badge: a.shortcutBadge("pane.hide", ""), Action: a.hideActivePane},
		{Label: "Restore Hidden Pane…", Detail: "Bring back a hidden pane of this tab", Action: a.openHiddenPanesModal},
		{Label: "Close Pane", warning: true, Detail: "Destroy the focused pane (stops its shell / agent)", Badge: a.shortcutBadge("pane.close", ""), Action: a.closeActivePane},
		{Label: "Quick Open File", Detail: "Fuzzy open a file into Read-Only preview", Badge: a.shortcutBadge("app.quickOpen", ""), Action: func() {
			a.openQuickOpenModal()
		}},
		{Label: "Run Project Script…", Detail: "Run a configured (.dodo/config.jsonc) or discovered (package.json / Makefile) project script", Action: a.openProjectScriptsModal},
		{Label: "Workspaces & Worktrees Overview…", Detail: "Cross-worktree dashboard: Git status, Agent/blocked state, Diffs & listening ports", Action: a.openWorktreeDashboardModal},
		{Label: "New Tab (Choose Pane…)", Detail: "Open a new tab with Terminal / Files / Diff / Agent / Settings", Badge: a.shortcutBadge("tab.new", ""), Action: a.openNewTabPickerModal},
		{Label: "Next Tab", Detail: "Switch to the next tab of this workspace", Badge: a.shortcutBadge("tab.next", ""), Action: func() { a.cycleWorkspaceTab(1) }},
		{Label: "Previous Tab", Detail: "Switch to the previous tab of this workspace", Badge: a.shortcutBadge("tab.prev", ""), Action: func() { a.cycleWorkspaceTab(-1) }},
		{Label: "Switch Tab…", Detail: "Choose a tab in this workspace", Action: a.openWorkspaceTabsModal},
		{Label: "Jump to Agent…", Detail: "Find a running, blocked, or completed agent across workspaces", Action: func() { a.openAgentSwitcher("") }},
		{Label: "Jump to Pane…", Detail: "Locate & focus any pane by title or ref (e.g. w1:t1:p2)", Action: a.openJumpPaneModal},
		{Label: "Rename Tab", Detail: "Name the current tab (empty restores auto name)", Action: a.openRenameTabModal},
		{Label: "Rename Pane", Detail: "Name the focused pane (empty restores auto name)", Action: func() {
			if p := a.currentPane(); p != nil {
				a.openRenamePaneModal(p.ID)
			}
		}},
		{Label: "Close Tab", warning: true, Detail: "Close the current tab and all of its panes", Badge: a.shortcutBadge("tab.close", ""), Action: a.closeActiveTab},
		{Label: "New Workspace", Detail: "Start an isolated workspace in a shared root or Git worktree", Badge: a.shortcutBadge("workspace.new", ""), Action: func() {
			a.openNewWorkspaceModal()
		}},
		{Label: "Rename Workspace", Detail: "Name the current workspace (empty restores auto name)", Action: func() {
			if ws := a.currentWorkspace(); ws != nil {
				a.openRenameWorkspaceModal(ws.ID)
			}
		}},
		{Label: "Close Workspace", warning: true, Detail: "Close the current workspace and all of its tabs", Action: func() {
			if ws := a.currentWorkspace(); ws != nil {
				a.closeWorkspace(ws.ID)
			}
		}},
		{Label: "New Terminal Session", Detail: "Add a shell session inside the terminal pane", Action: func() {
			a.addTerminalTab()
			a.SyncFocusWithActivePane()
		}},
		{Label: "Settings…", Detail: "Open unified Settings (general, model, mode, safety, hooks, MCP, skills & theme)", Badge: a.shortcutBadge("app.settings", "/settings"), Action: a.openConfigPane},
		{Label: "Settings: Hooks…", Detail: "Detect installed harnesses (Claude/Gemini/codex/Cursor/OpenCode/pi/agy) & manage hooks", Badge: a.shortcutBadge("app.hooks", "/hooks"), Action: a.openHooksConfigPane},
		{Label: "Open Agent Inbox…", Detail: "Open shared hook alerts & cross-harness messages in a tab", Badge: a.shortcutBadge("pane.inbox", ""), Action: a.openInboxPane},
		{Label: "Open Agent Group…", Detail: "Multi-agent @mention chat room (attach panes or launch CLIs)", Badge: a.shortcutBadge("pane.group", "Alt+G"), Action: a.openGroupPane},
		{Label: "New Agent Group…", Detail: "Create a new multi-agent chat channel", Action: func() { a.openGroupCreateModal(0) }},
		{Label: "Send Message to Agent Inbox…", Detail: "Post a broadcast or direct @agent message to all harnesses", Badge: "/inbox", Action: a.openSendInboxModal},
		{Label: "Notification & Toast History…", Detail: "Review recent status, warning, and error toasts", Action: a.openToastHistoryModal},
		{Label: "Switch Model", Detail: "Switch active configured LLM model (saved to config.json)", Badge: "/model", Action: func() {
			a.openModelPickerModal()
		}},
		{Label: "Add LLM Provider…", Detail: "Set protocol, endpoint and credentials", Action: a.openNewProviderConfigPane},
		{Label: "Add LLM Model…", Detail: "Bind a model to a configured provider (live /models, or custom ID)", Action: func() {
			a.openAddModelConfigPane("")
		}},
		{Label: "Set Reasoning Effort…", Detail: "Configure off / low / medium / high / max reasoning budget", Badge: "/effort", Action: a.openEffortPickerModal},
		{Label: "Set Thinking Display…", Detail: "stream_collapse / expanded / collapsed / hidden", Badge: "/thinking", Action: a.openThinkingDisplayModal},
		{Label: "Toggle Latest Thinking Block", Detail: "Expand or collapse the most recent thinking chain", Badge: a.shortcutBadge("agent.toggleThinking", "Ctrl+O"), Action: func() {
			if ag := a.activeAgent(); ag != nil {
				ag.ToggleLatestThinking()
			}
		}},
		{Label: "Set Provider API Key", Detail: "Save or clear API key in 0600 .agent-secrets.json", Action: func() {
			a.openAPIKeyModal()
		}},
		{Label: "Resume Saved Session…", Detail: "Continue a previous Native Agent conversation in this workspace", Badge: "/resume", Action: a.openSessionsModal},
		{Label: "Search Agent Sessions (Full-Text)…", Detail: "Full-text search across saved Agent session transcripts & tool outputs", Action: a.openSessionSearchModal},
		{Label: "Reload Config", Detail: "Reload config.json & secrets and hot-apply to live sessions", Badge: a.shortcutBadge("app.reloadConfig", ""), Action: func() {
			a.reloadConfig(true)
		}},
		{Label: "Switch Theme", Detail: "Preview colors · Auto · Terminal Default", Badge: a.activeThemeBadge(), Action: func() {
			a.openThemePickerModal()
		}},
	}
	items = append(items, a.paletteScriptItems()...)
	items = append(items, a.paletteSettingItems()...)
	items = append(items,
		ModalItem{Label: "Jump to Pending Permission", Detail: "Focus the agent waiting for approval", Badge: a.shortcutBadge("agent.jumpPermission", ""), Action: func() {
			a.jumpToPermission()
		}},
		ModalItem{Label: "Split Right (Choose Pane…)", Detail: "Split horizontally with Terminal / Files / Diff / Agent / Settings", Badge: a.shortcutBadge("pane.splitRight", ""), Action: func() {
			a.openSplitPickerModal(core.SplitHorizontal)
		}},
		ModalItem{Label: "Split Down (Choose Pane…)", Detail: "Split vertically with Terminal / Files / Diff / Agent / Settings", Badge: a.shortcutBadge("pane.splitDown", ""), Action: func() {
			a.openSplitPickerModal(core.SplitVertical)
		}},
		ModalItem{Label: "Tasks", Detail: "Inspect runs, workers and decisions", Action: a.openTasks},
		ModalItem{Label: "Toggle Zen Mode", Detail: "Show only the focused pane in this client", Action: func() { a.zen = !a.zen; a.SyncFocusWithActivePane() }},
		ModalItem{Label: "Toggle Pane Fullscreen", Detail: "Fullscreen (zoom) or restore active pane", Badge: a.shortcutBadge("view.toggleZoom", ""), Action: a.toggleZoom},
		ModalItem{Label: "Toggle Workspace Sidebar", Detail: "Show or hide the left workspace list", Badge: a.shortcutBadge("view.toggleSidebar", ""), Action: a.toggleSidebar},
	)
	if ag := a.activeAgent(); ag != nil {
		items = append(items,
			ModalItem{Label: "Agent: Session Details", Detail: "Context, cache, tokens, cost and reasoning effort", Action: func() { a.openUsage(ag.Snapshot()) }},
			ModalItem{Label: "Agent: Clear Conversation", Detail: "Reset current Agent session", Action: func() {
				if err := ag.Clear(); err != nil {
					a.Toast(err.Error())
					return
				}
				a.Toast("Conversation cleared")
			}},
			ModalItem{Label: "Agent: Rewind Turn / Checkpoint…", Detail: "Select a turn or checkpoint to restore conversation & files", Badge: "Esc Esc · /rewind", Action: func() {
				a.openRewindModal(ag)
			}},
		)
	}
	items = append(items,
		ModalItem{Label: "Layout: Presets (Main-Left / Even-H / Even-V / Grid)", Detail: "Rearrange visible panes with built-in layout presets", Badge: "Ctrl+Space M", Action: func() {
			a.openLayoutPresetsModal()
		}},
		ModalItem{Label: "Layout: Balance Split Ratios", Detail: "Equalize current split ratios without altering topology", Badge: "Ctrl+Space =", Action: func() {
			wsID, tabID := a.viewScope()
			if a.mgr.BalanceLayoutIn(wsID, tabID) {
				a.Toast("Balanced split ratios")
			}
		}},
		ModalItem{Label: "Pane: Swap with Next Pane", Detail: "Swap active pane with next visible pane", Badge: "Ctrl+Space }", Action: func() {
			wsID, tabID := a.viewScope()
			if a.mgr.SwapActivePaneCycleIn(wsID, tabID, 1) {
				a.Toast("Swapped pane with next")
			}
		}},
		ModalItem{Label: "Pane: Swap with Previous Pane", Detail: "Swap active pane with previous visible pane", Badge: "Ctrl+Space {", Action: func() {
			wsID, tabID := a.viewScope()
			if a.mgr.SwapActivePaneCycleIn(wsID, tabID, -1) {
				a.Toast("Swapped pane with previous")
			}
		}},
		ModalItem{Label: "Pane: Break Pane to New Tab", Detail: "Move active pane into its own tab (keep-alive)", Badge: "Ctrl+Space !", Action: func() {
			if p := a.currentPane(); p != nil {
				if _, err := a.breakPane(p.ID, ""); err != nil {
					a.Toast(err.Error())
				} else {
					a.SyncFocusWithActivePane()
					a.Toast("Moved pane to new tab")
				}
			}
		}},
		ModalItem{Label: "Pane: Join Pane into Another Tab/Pane…", Detail: "Move active pane into another pane's split", Action: func() {
			a.openJoinPaneModal()
		}},
		ModalItem{Label: "Terminal: Toggle Synchronize Panes (Broadcast)", Detail: "Broadcast keyboard input to all visible terminals in tab", Badge: "Ctrl+Space S", Action: func() {
			wsID, tabID := a.viewScope()
			if a.mgr.ToggleSyncInputIn(wsID, tabID) {
				a.Toast("Synchronize-panes ON")
			} else {
				a.Toast("Synchronize-panes OFF")
			}
		}},
		ModalItem{Label: "Popup: Toggle Floating Scratchpad Terminal", Detail: "Overlay terminal without disturbing BSP splits", Badge: "Alt+Space", Action: func() {
			a.toggleFloatingPopup()
		}},
		ModalItem{Label: "Popup: Run Command in Floating Window…", Detail: "Launch lazygit/htop/command in temporary popup", Action: func() {
			a.openRunPopupPrompt()
		}},
		ModalItem{Label: "Multi-Client: Toggle Window Size Policy", Detail: fmt.Sprintf("Switch smallest / latest (current: %s)", a.cfg.WindowSizePolicy), Action: func() {
			a.toggleWindowSizePolicy()
		}},
		ModalItem{Label: "Multi-Client: Toggle Independent Views (Grouped Session)", Detail: fmt.Sprintf("Switch mirror / independent per-client workspaces (current: %s)", a.cfg.MultiClientMode), Action: func() {
			a.toggleMultiClientMode()
		}},
		ModalItem{Label: "Terminal: Enter Copy Mode", Detail: "Vi scrollback navigation, visual selection & copy", Badge: "Ctrl+Space [", Action: func() {
			a.enterTerminalCopyMode(false, false, false)
		}},
		ModalItem{Label: "Terminal: Search Scrollback (Regex)", Detail: "Regex search across full terminal scrollback", Badge: "Ctrl+Space /", Action: func() {
			a.enterTerminalCopyMode(true, false, false)
		}},
		ModalItem{Label: "Terminal: Quick-Hint URLs & Files", Detail: "Jump to file:line in Files pane or open URL", Badge: "Ctrl+Space u", Action: func() {
			a.enterTerminalCopyMode(false, false, true)
		}},
		ModalItem{Label: "Session: Save Workbench Snapshot", Detail: "Persist workspaces, tabs, hidden panes, CWDs & Agent sessions", Action: func() {
			a.saveSessionSnapshotNow()
		}},
		ModalItem{Label: "Session: Restore Last Snapshot", Detail: "Reconstruct saved workspaces, tabs & Agent sessions", Action: func() {
			a.restoreSessionSnapshotNow()
		}},
	)
	if a.sessionSaver != nil && a.sessionSaver.IsPaused() {
		items = append(items, ModalItem{
			Label:  "Session: Resume Auto-Save (Discard Saved Snapshot)",
			Detail: "Start auto-saving the current workspace instead of keeping the un-restored snapshot",
			Action: func() {
				a.pauseSessionAutoSave = false
				a.sessionSaver.SetPaused(false)
				a.sessionSaver.MarkDirty()
				a.Toast("Session auto-save resumed")
			},
		})
	}
	if a.projectClient() != nil {
		items = append(items,
			ModalItem{Label: switchProjects, Detail: "Search running and recent projects", Badge: a.shortcutBadge("project.switch", ""), Action: func() { a.projectPicker(switchProjects) }},
			ModalItem{Label: "Open Project…", Detail: "Open a directory in this terminal", Action: a.openProject},
			ModalItem{Label: stopProjects, Detail: "Stop a project and its terminals", Action: func() { a.projectPicker(stopProjects) }},
			ModalItem{Label: forgetProjects, Detail: "Forget a project without stopping it", Action: func() { a.projectPicker(forgetProjects) }},
		)
	}
	if a.daemon != nil {
		items = append(items,
			ModalItem{Label: "Detach from Daemon", Detail: "Leave workspaces running in background", Badge: a.shortcutBadge("app.quit", ""), Action: func() {
				a.detachReq = true
			}},
			ModalItem{Label: "Shutdown Daemon", Detail: "Stop background daemon and all panes", Action: func() {
				a.RequestQuit()
			}},
		)
	} else {
		items = append(items, ModalItem{Label: "Quit dodo", Detail: "Exit workbench", Badge: a.shortcutBadge("app.quit", ""), Action: func() {
			a.RequestQuit()
		}})
	}

	a.openModal(&Modal{
		Title:       "Command Palette",
		Placeholder: "Type a command…",
		Hint:        "↑/↓ navigate · Enter run · Esc close",
		Filterable:  true,
		mouseSelect: true,
		Items:       items,
	})
}

func (a *App) openWorkspaceTabsModal() {
	a.openWorkspaceTabsPicker(nil)
}

func (a *App) openWorkspaceTabsDropdown(anchor core.Rect) {
	a.openWorkspaceTabsPicker(&anchor)
}

func (a *App) openWorkspaceTabsPicker(anchor *core.Rect) {
	wsID, tabs := a.currentWorkspaceTabs()
	items := make([]ModalItem, 0, len(tabs))
	selected := 0
	for i, tab := range tabs {
		tabID := tab.ID
		label := tab.Label()
		badge := ""
		if tab.Active {
			selected = i
			label = "* " + label
			badge = "active"
		}
		detail := ""
		if tab.Hidden > 0 {
			detail = fmt.Sprintf("%d hidden", tab.Hidden)
		}
		items = append(items, ModalItem{
			Label:  label,
			Detail: detail,
			Badge:  badge,
			Action: func() {
				a.switchWorkspaceTab(wsID, tabID)
			},
		})
	}
	var anchorCopy *core.Rect
	if anchor != nil {
		c := *anchor
		anchorCopy = &c
	}
	title := "Switch Tab"
	if anchorCopy != nil {
		title = "Tabs"
	}
	a.openModal(&Modal{
		Title:       title,
		Placeholder: "Filter tabs…",
		Hint:        "Click or Enter to switch · Alt+, / Alt+. cycle · Esc cancels",
		Filterable:  true,
		Dropdown:    anchorCopy != nil,
		Anchor:      anchorCopy,
		Items:       items,
		Selected:    selected,
		mouseSelect: true,
	})
}

func (a *App) openRenameTabModal() {
	vs := a.currentView()
	a.openRenameTabModalFor(vs.WSID, vs.TabID)
}

func (a *App) openRenameTabModalFor(wsID, tabID int) {
	current := ""
	_, tabs := a.mgr.WorkspaceTabsFor(wsID, tabID)
	for _, t := range tabs {
		if t.ID == tabID || (tabID == 0 && t.Active) {
			if t.CustomTitle {
				current = t.RawTitle
			} else {
				current = t.Title
			}
			if tabID == 0 {
				tabID = t.ID
			}
			break
		}
	}
	m := &Modal{
		Title:       "Rename Tab",
		Input:       current,
		Placeholder: "Tab name (empty = auto)…",
		Hint:        "Enter saves · ←/→ edit existing · Esc cancels",
		OnSubmit: func(title string) {
			a.mgr.RenameWorkspaceTabIn(wsID, tabID, title)
		},
	}
	m.textInput.SetValueSelected(current)
	a.openModal(m)
}

// openRenamePaneModal renames a pane; an empty name restores its automatic title.
func (a *App) openRenamePaneModal(paneID int) {
	if paneID <= 0 {
		return
	}
	current := a.mgr.PaneCustomTitle(paneID)
	if current == "" {
		current = a.mgr.PaneDisplayTitle(paneID)
	}
	m := &Modal{
		Title:       "Rename Pane",
		Input:       current,
		Placeholder: "Pane name (empty = auto)…",
		Hint:        "Enter saves · ←/→ edit existing · Esc cancels",
		OnSubmit: func(title string) {
			if a.mgr.RenamePane(paneID, title) {
				if strings.TrimSpace(title) == "" {
					a.Toast("Restored auto pane title")
				} else {
					a.Toast("Renamed pane to " + strings.TrimSpace(title))
				}
			}
		},
	}
	m.textInput.SetValueSelected(current)
	a.openModal(m)
}

// openRenameWorkspaceModal renames a workspace; an empty name restores the auto name.
func (a *App) openRenameWorkspaceModal(wsID int) {
	current := ""
	for _, ws := range a.mgr.Workspaces() {
		if ws.ID == wsID {
			current = ws.DisplayTitle()
			break
		}
	}
	m := &Modal{
		Title:       "Rename Workspace",
		Input:       current,
		Placeholder: "Workspace name (empty = branch / folder name)…",
		Hint:        "Enter saves · ←/→ edit existing · Esc cancels",
		OnSubmit: func(name string) {
			a.mgr.RenameWorkspace(wsID, name)
		},
	}
	m.textInput.SetValueSelected(current)
	a.openModal(m)
}

func (a *App) openTabContextMenu(anchor core.Rect, wsID, tabID int) {
	anchorCopy := anchor
	items := []ModalItem{
		{
			Label:  "Rename Tab…",
			Detail: "Edit custom title for this tab",
			Action: func() { a.openRenameTabModalFor(wsID, tabID) },
		},
		{
			Label:  "New Tab…",
			Detail: "Open a new tab in this workspace",
			Action: func() {
				a.switchWorkspaceByID(wsID)
				a.openNewTabPickerModal()
			},
		},
	}
	if a.mgr.CanCloseWorkspaceTab(wsID, tabID) {
		items = append(items, ModalItem{
			Label: "Close Tab", warning: true,
			Detail: "Close this tab (prompts only if running)",
			Action: func() { a.closeWorkspaceTab(wsID, tabID) },
		})
	}
	a.openModal(&Modal{
		Title:       "Tab Actions",
		Dropdown:    true,
		Anchor:      &anchorCopy,
		Items:       items,
		mouseSelect: true,
	})
}

func (a *App) openWorkspaceContextMenu(anchor core.Rect, wsID int) {
	anchorCopy := anchor
	items := []ModalItem{
		{
			Label:  "Rename Workspace…",
			Detail: "Edit custom name for this workspace",
			Action: func() { a.openRenameWorkspaceModal(wsID) },
		},
		{
			Label:  "New Tab…",
			Detail: "Open a new tab in this workspace",
			Action: func() {
				a.switchWorkspaceByID(wsID)
				a.openNewTabPickerModal()
			},
		},
		{
			Label: "Close Workspace", warning: true,
			Detail: "Close this workspace and its tabs",
			Action: func() { a.closeWorkspace(wsID) },
		},
	}
	a.openModal(&Modal{
		Title:       "Workspace Actions",
		Dropdown:    true,
		Anchor:      &anchorCopy,
		Items:       items,
		mouseSelect: true,
	})
}

func (a *App) openPaneContextMenu(anchor core.Rect, wsID, tabID, paneID int, hidden bool) {
	anchorCopy := anchor
	var items []ModalItem
	if hidden {
		items = append(items, ModalItem{
			Label:  "Restore Pane",
			Detail: "Bring this hidden pane back into layout",
			Action: func() {
				a.switchWorkspaceTab(wsID, tabID)
				a.restorePane(paneID)
				a.SyncFocusWithActivePane()
			},
		})
	} else {
		items = append(items, ModalItem{
			Label:  "Focus Pane",
			Detail: "Switch focus to this pane",
			Action: func() {
				a.switchWorkspaceTab(wsID, tabID)
				a.focusPane(paneID)
				a.SyncFocusWithActivePane()
			},
		})
		if a.mgr.CanHidePane(paneID) {
			items = append(items, ModalItem{
				Label:  "Hide Pane",
				Detail: "Keep running out of view (Menu / Ctrl+K restores)",
				Action: func() {
					if err := a.mgr.HidePane(paneID); err != nil {
						a.Toast(err.Error())
					}
					a.reconcileThemePreview()
					a.SyncFocusWithActivePane()
				},
			})
		}
	}
	items = append(items, ModalItem{
		Label:  "Rename Pane…",
		Detail: "Set or clear a custom title for this pane",
		Action: func() { a.openRenamePaneModal(paneID) },
	})
	if a.mgr.CanClosePane(paneID) {
		items = append(items, ModalItem{
			Label: "Close Pane", warning: true,
			Detail: "Close this pane (prompts only if running)",
			Action: func() { a.closePane(paneID) },
		})
	}
	a.openModal(&Modal{
		Title:       "Pane Actions",
		Dropdown:    true,
		Anchor:      &anchorCopy,
		Items:       items,
		mouseSelect: true,
	})
}

func (a *App) openJumpPaneModal() {
	if a.mgr == nil {
		return
	}
	statuses := a.mgr.WorkspaceStatuses()
	var items []ModalItem
	for _, ws := range statuses {
		for _, tab := range ws.Tabs {
			for _, ps := range tab.Panes {
				ref := ps.Ref
				if ref == "" {
					ref = core.PaneRef(ws.WorkspaceID, tab.ID, ps.ID)
				}
				name := ps.Title
				if !ps.CustomTitle && ps.AgentName != "" {
					name = ps.AgentName
				}
				state := ps.State
				if ps.Hidden {
					state = "hidden"
				}
				detail := fmt.Sprintf("%s · %s", ws.Title, tab.Label())
				if state != "" {
					detail += " · " + state
				}
				wsID, tabID, paneID, hidden := ws.WorkspaceID, tab.ID, ps.ID, ps.Hidden
				items = append(items, ModalItem{
					Label:  name,
					Detail: detail,
					Badge:  ref,
					Action: func() {
						a.switchWorkspaceTab(wsID, tabID)
						if hidden {
							a.restorePane(paneID)
						} else {
							a.focusPane(paneID)
						}
						a.SyncFocusWithActivePane()
					},
				})
			}
		}
	}
	if len(items) == 0 {
		a.Toast("No panes available")
		return
	}
	a.openModal(&Modal{
		Title:       "Jump to Pane",
		Placeholder: "Type pane ref (e.g. w1:t1:p2) or name…",
		Filterable:  true,
		Items:       items,
	})
}

func (a *App) openHiddenPanesModal() {
	hidden := a.hiddenPanes()
	if len(hidden) == 0 {
		a.Toast("No hidden panes in this tab")
		return
	}
	items := make([]ModalItem, 0, len(hidden))
	for i := len(hidden) - 1; i >= 0; i-- {
		h := hidden[i]
		pRef := a.mgr.PaneRefByID(h.PaneID)
		if pRef == "" {
			pRef = fmt.Sprintf("p%d", h.PaneID)
		}
		items = append(items, ModalItem{
			Label:  paneKindLabel(h.Kind),
			Detail: fmt.Sprintf("%s · kept alive", pRef),
			Action: func() {
				a.restorePane(h.PaneID)
				a.SyncFocusWithActivePane()
			},
		})
	}
	a.openModal(&Modal{
		Title:       "Restore Hidden Pane",
		Placeholder: "Filter…",
		Hint:        "Enter restores to its previous slot · Esc cancels",
		Filterable:  true,
		Items:       items,
		mouseSelect: true,
	})
}

// openConfirmModal asks before a destructive action. Extra items offer alternative actions.
func (a *App) openConfirmModal(title, detail, yesLabel string, onYes func(), extra ...ModalItem) {
	items := []ModalItem{{Label: yesLabel, Detail: detail, Badge: "y", Action: onYes}}
	items = append(items, extra...)
	items = append(items, ModalItem{Label: "Cancel", Badge: "n", Action: func() {}})
	a.openModal(&Modal{
		Title:       title,
		Placeholder: detail,
		Hint:        "y / Enter confirm · n / Esc cancel",
		Items:       items,
		Confirm:     true,
		mouseSelect: true,
	})
}

// openConfirmDetailsModal asks before a destructive action while showing a
// multi-line breakdown of the affected files/items above the confirm buttons.
func (a *App) openConfirmDetailsModal(title string, bodyLines []string, yesLabel string, onYes func(), extra ...ModalItem) {
	items := []ModalItem{{Label: yesLabel, Badge: "y", Action: onYes}}
	items = append(items, extra...)
	items = append(items, ModalItem{Label: "Cancel", Badge: "n", Action: func() {}})
	a.openModal(&Modal{
		Title:       title,
		BodyLines:   bodyLines,
		Hint:        "y / Enter confirm · n / Esc cancel",
		Items:       items,
		Confirm:     true,
		NoBack:      true,
		mouseSelect: true,
	})
}

// openInfoModal displays a multi-line operation summary or diagnostic report
// that can be dismissed with Enter, Esc, y, or n.
func (a *App) openInfoModal(title string, bodyLines []string) {
	a.openModal(&Modal{
		Title:     title,
		BodyLines: bodyLines,
		Hint:      "Enter / Esc close",
		Items: []ModalItem{
			{Label: "OK", Badge: "Enter", Action: func() {}},
		},
		Confirm:     true,
		NoBack:      true,
		mouseSelect: true,
	})
}

func paneKindLabel(kind core.PaneKind) string {
	switch kind {
	case core.PaneAgent:
		return config.NativeAgentID
	case core.PaneTerminal:
		return "Terminal"
	case core.PaneDiff:
		return "Diff Review"
	case core.PaneFiles:
		return "Files"
	case core.PaneConfig:
		return "Settings"
	case core.PaneInbox:
		return "Inbox"
	}
	return string(kind)
}

func (a *App) openQuickOpenModal() {
	ws := a.currentWorkspace()
	if ws == nil || ws.Files == nil {
		return
	}
	files := ws.Files.AllFiles()
	wsRoot := ws.Root
	items := make([]ModalItem, 0, len(files))
	for _, rel := range files {
		r := rel
		boost := a.fileMRUBoost(wsRoot, r)
		badge := ""
		if boost > 0 {
			badge = "recent"
		}
		items = append(items, ModalItem{
			Label:    r,
			Badge:    badge,
			MRUBoost: boost,
			Action: func() {
				a.recordMRUFile(wsRoot, r)
				fp := a.focusKind(core.PaneFiles)
				if fp == nil {
					return
				}
				fc := paneFilesCtrl(ws, fp)
				fv := a.filesView(fp.ID)
				a.focus = FocusFiles
				a.openFileAsync(fc, fp.ID, r, func() {
					fv.focusTree = false
					fv.codeLine = 0
					fv.codeScroll = 0
					fv.horizScroll = 0
					fv.selAnchor = -1
				})
			},
		})
	}
	a.openModal(&Modal{
		Title:       "Quick Open File (Read-Only)",
		Placeholder: "Fuzzy filter workspace files" + a.ellipsis(),
		Hint:        "Click or Enter opens file in Read-Only preview" + a.dotSep() + "Esc cancels",
		Filterable:  true,
		IsFilePath:  true,
		mouseSelect: true,
		Items:       items,
	})
}

func (a *App) paneTypePickerItems(onPick func(core.PaneKind), onLaunch func(launchTool), hooked []launchTool) []ModalItem {
	choices := []struct {
		label string
		kind  core.PaneKind
	}{
		{"Terminal", core.PaneTerminal},
		{"Files", core.PaneFiles},
		{"Diff", core.PaneDiff},
		{"Settings", core.PaneConfig},
		{"Inbox", core.PaneInbox},
		{"Group", core.PaneGroup},
		{config.NativeAgentID, core.PaneAgent},
	}
	items := make([]ModalItem, 0, len(choices)+len(hooked))
	for _, ch := range choices {
		kind := ch.kind
		items = append(items, ModalItem{
			Label: ch.label,
			Action: func() {
				onPick(kind)
			},
		})
	}
	for _, tool := range hooked {
		t := tool
		items = append(items, ModalItem{Label: t.label, Action: func() { onLaunch(t) }})
	}
	return items
}

func (a *App) openPaneTypePicker(m *Modal, onPick func(core.PaneKind), onLaunch func(launchTool)) {
	root := a.activeWorkspaceRoot()
	extra := append([]string(nil), a.cfg.ExtraPaths...)
	resolver := a.toolResolver()
	detect := a.harnessDetectFn
	if !a.loopRunning.Load() {
		hooked := probeHookedLaunchTools(root, extra, resolver, detect)
		a.hookedRoot = root
		a.hookedTools = hooked
		m.Items = a.paneTypePickerItems(onPick, onLaunch, hooked)
		a.openModal(m)
		return
	}
	var cached []launchTool
	if a.hookedRoot == root {
		cached = a.hookedTools
	}
	m.Items = a.paneTypePickerItems(onPick, onLaunch, cached)
	a.openModal(m)
	a.spawnBG(func(ctx context.Context) {
		hooked := probeHookedLaunchTools(root, extra, resolver, detect)
		if ctx.Err() != nil {
			return
		}
		a.Post(func() {
			if a.activeWorkspaceRoot() != root {
				return
			}
			a.hookedRoot = root
			a.hookedTools = hooked
			if a.modal != m {
				return
			}
			var selLabel string
			if m.Selected >= 0 && m.Selected < len(m.Visible) {
				selLabel = m.Visible[m.Selected].Label
			}
			m.Items = a.paneTypePickerItems(onPick, onLaunch, hooked)
			m.refilter()
			if selLabel != "" {
				for i, it := range m.Visible {
					if it.Label == selLabel {
						m.Selected = i
						break
					}
				}
			}
		})
	})
}

func (a *App) openNewTabPickerModal() {
	a.openNewTabPicker(nil)
}

func (a *App) openNewTabDropdown(anchor core.Rect) {
	a.openNewTabPicker(&anchor)
}

func (a *App) openNewTabPicker(anchor *core.Rect) {
	var anchorCopy *core.Rect
	if anchor != nil {
		c := *anchor
		anchorCopy = &c
	}
	title := "New Tab"
	if anchorCopy == nil {
		title = "New Tab — Choose Pane Type"
	}
	a.openPaneTypePicker(&Modal{
		Title:       title,
		Placeholder: "Select pane type…",
		Hint:        "Click or Enter to open tab · Esc cancels",
		Filterable:  anchorCopy == nil,
		Dropdown:    anchorCopy != nil,
		Anchor:      anchorCopy,
		mouseSelect: true,
	}, func(kind core.PaneKind) {
		a.newWorkspaceTabWithKind(kind)
	}, func(tool launchTool) { a.activateLaunch(tool, "") })
}

func (a *App) openSplitPickerModal(axis core.SplitAxis) {
	a.openSplitPicker(axis, nil)
}

func (a *App) openSplitDropdown(axis core.SplitAxis, anchor core.Rect) {
	a.openSplitPicker(axis, &anchor)
}

// splitPickerTitlePrefix starts every split picker title; the pane header
// uses it to recognize an open split dropdown and render its pressed button.
const splitPickerTitlePrefix = "Split "

func (a *App) openSplitPicker(axis core.SplitAxis, anchor *core.Rect) {
	dirLbl := "Right"
	if axis == core.SplitVertical {
		dirLbl = "Down"
	}
	title := splitPickerTitlePrefix + dirLbl
	if anchor == nil {
		title = splitPickerTitlePrefix + dirLbl + " — Choose Pane Type"
	}
	a.openPaneTypePicker(&Modal{
		Title:       title,
		Placeholder: "Select pane type…",
		Hint:        "Click or Enter to split · Esc cancels",
		Filterable:  anchor == nil,
		Dropdown:    anchor != nil,
		Anchor:      anchor,
		mouseSelect: true,
	}, func(kind core.PaneKind) {
		wsID, tabID := a.viewScope()
		p, _ := a.mgr.SplitActiveIn(wsID, tabID, axis, kind)
		a.initConfigPane(p)
		a.SyncFocusWithActivePane()
	}, func(tool launchTool) {
		wsID, tabID := a.viewScope()
		if _, err := a.mgr.SplitProgramIn(wsID, tabID, axis, tool.path, tool.label); err != nil {
			a.Toast("Could not open " + tool.label + ": " + err.Error())
			return
		}
		a.SyncFocusWithActivePane()
	})
}

func (a *App) openNewWorkspaceModal() {
	a.openModal(&Modal{
		Title:       "New Workspace",
		Placeholder: "Choose isolation mode" + a.ellipsis(),
		Hint:        "Git Worktree isolates branch, files, terminal cwd & diff review",
		Filterable:  true,
		mouseSelect: true,
		Items: []ModalItem{
			{
				Label:  "New Git Worktree Workspace",
				Detail: "Create an isolated branch & directory under .worktrees/",
				Badge:  "Recommended",
				Action: func() {
					a.openModal(&Modal{
						Title:       "Create Git Worktree",
						Placeholder: "Branch / workspace name (e.g. fix-auth)…",
						Hint:        "Enter creates worktree & opens Agent · Esc cancels",
						OnSubmit: func(name string) {
							name = strings.TrimSpace(name)
							if name == "" {
								return
							}
							originClientID := a.activeClientID
							independent := a.viewOverride || a.isIndependentMultiClient()
							a.spawnBG(func(bgCtx context.Context) {
								ws, _, err := a.mgr.CreateWorktreeWorkspaceIn(bgCtx, name, "", core.PaneAgent, !independent)
								if bgCtx.Err() != nil {
									return
								}
								a.Post(func() {
									apply := func() {
										if err != nil {
											a.Toast("Worktree error: " + err.Error())
											return
										}
										if a.viewOverride && ws != nil {
											a.switchWorkspaceByID(ws.ID)
										} else {
											a.SyncFocusWithActivePane()
										}
										toastMsg := "Created worktree: " + ws.Branch
										if st := ws.SetupStatus(); st != nil && st.Message != "" {
											toastMsg += " · " + st.Message
										}
										a.Toast(toastMsg)
									}
									if independent && a.mirror != nil && originClientID != 0 {
										if c := a.mirror.find(originClientID); c != nil {
											a.withClientView(c, apply)
											a.syncVisibleViewsToManager()
											return
										}
									}
									apply()
								})
							})
						},
					})
				},
			},
			{
				Label:  "New Shared Workspace",
				Detail: "Share the current repository root with a fresh Agent & Terminal",
				Action: func() {
					ws, _ := a.mgr.CreateSharedWorkspaceIn("", core.PaneAgent, !a.viewOverride)
					if a.viewOverride && ws != nil {
						a.switchWorkspaceByID(ws.ID)
					} else {
						a.SyncFocusWithActivePane()
					}
					a.Toast("Created workspace: " + ws.DisplayTitle())
				},
			},
		},
	})
}

func (a *App) openModelPickerModal() {
	a.openModelPicker(nil)
}

func (a *App) openModelDropdown(anchor core.Rect) {
	a.openModelPicker(&anchor)
}

func (a *App) openModelPicker(anchor *core.Rect) {
	if len(a.cfg.NativeAgent.Providers) == 0 {
		a.openNewProviderConfigPane()
		return
	}
	ag := a.activeAgent()
	choices, selected, activePID := a.buildModelChoices(ag)
	items := make([]ModalItem, 0, len(choices)+3)
	for _, c := range choices {
		items = append(items, c.toModalItem())
	}
	var anchorCopy *core.Rect
	if anchor != nil {
		c := *anchor
		anchorCopy = &c
	}
	enabledProviders := a.enabledProviderIDs()
	if len(enabledProviders) > 0 {
		targetPID := activePID
		if targetPID == "" {
			targetPID = enabledProviders[0]
		}
		items = append(items, ModalItem{
			Label:  "+ Add Model…",
			Detail: "Fetch /models or enter an ID",
			Badge:  "Add",
			Action: func() {
				if len(enabledProviders) == 1 {
					a.openAddModelConfigPane(enabledProviders[0])
					return
				}
				a.openAddModelProviderPicker(targetPID)
			},
		})
	}
	items = append(items,
		ModalItem{
			Label:  "+ Add Provider…",
			Detail: "Set protocol, endpoint and credentials",
			Badge:  "New",
			Action: a.openNewProviderConfigPane,
		},
		ModalItem{
			Label:  "Manage Models & Providers…",
			Detail: "Open Settings → Providers",
			Badge:  "Settings",
			Action: a.openModelsConfigPane,
		},
	)
	title := "Select Model"
	if anchorCopy != nil {
		title = "Model"
	}
	hint := "* Current model · Enter switches & saves to config.json"
	if len(choices) == 0 {
		hint = "No models configured yet · Add a Provider and Model to start"
	}
	a.openModal(&Modal{
		Title:       title,
		Placeholder: "Search models…",
		Hint:        hint,
		Filterable:  true,
		Dropdown:    anchorCopy != nil,
		Anchor:      anchorCopy,
		mouseSelect: true,
		Selected:    selected,
		Items:       items,
	})
}

func (a *App) openAPIKeyModal() {
	infos := a.collectAPIKeyChoices()
	items := make([]ModalItem, 0, len(infos)+1)
	for _, info := range infos {
		pID := info.providerID
		items = append(items, ModalItem{
			Label:  pID,
			Detail: info.detail,
			Badge:  info.badge,
			Action: func() {
				a.openModal(&Modal{
					Title:       "Set API Key for " + pID,
					Placeholder: "Paste API key (empty clears saved key)…",
					Hint:        "Saved securely to 0600 secret store & hot-applied · Esc cancels",
					Secret:      true,
					OnSubmit: func(key string) {
						key = strings.TrimSpace(key)
						if err := a.persistAgentSecrets(func(secrets map[string]string) error {
							if key == "" {
								delete(secrets, pID)
							} else {
								secrets[pID] = key
							}
							return nil
						}); err != nil {
							a.Toast("Save key failed: " + err.Error())
							return
						}
						if key == "" {
							a.Toast("Cleared saved API key for " + pID)
						} else {
							a.Toast("Saved API key for " + pID + " (applied live)")
						}
					},
				})
			},
		})
	}
	items = append(items, ModalItem{
		Label:  "+ Add Provider…",
		Detail: "Set protocol, endpoint and credentials",
		Badge:  "New",
		Action: a.openNewProviderConfigPane,
	})
	a.openModal(&Modal{
		Title:       "Configure Provider API Key",
		Placeholder: "Select provider…",
		Filterable:  true,
		mouseSelect: true,
		Items:       items,
	})
}

func (a *App) openThemePickerModal() {
	active := a.activeThemeName()
	presets := config.AllThemePresets(a.cfg.FilePath)
	choices := selectableThemes(presets, active)
	committed := false
	selected := 0
	byKey := make(map[string]config.ThemePreset, len(choices))
	items := make([]ModalItem, 0, len(choices))
	for i, p := range choices {
		name := p.Theme.Name
		byKey[strings.ToLower(name)] = p
		c := a.themeChoice(p, active)
		if c.active {
			selected = i
		}
		item := c.toModalItem()
		item.Active, item.Value = c.active, name
		item.Action = func() { committed = true; c.action() }
		items = append(items, item)
	}
	a.openModal(&Modal{
		Title:       "Switch Theme",
		Placeholder: "Search themes and modes…",
		Hint:        "↑/↓ live preview · * active · Enter save · Esc restore",
		Filterable:  true,
		mouseSelect: true,
		Selected:    selected,
		Items:       items,
		OnHighlight: func(it ModalItem, idx int) {
			if idx < 0 || it.Value == "" {
				a.restoreThemePreview()
				return
			}
			if pr, ok := byKey[strings.ToLower(it.Value)]; ok {
				a.previewThemePresetWithPresets(pr, presets)
			}
		},
		OnCancel: func() {
			if !committed {
				a.restoreThemePreview()
			}
		},
	})
}

func (a *App) paletteScriptItems() []ModalItem {
	ws := a.currentWorkspace()
	if ws == nil {
		return nil
	}
	res, err := a.mgr.ListProjectScripts(ws.ScopeRef(), false)
	if err != nil || len(res.Scripts) == 0 {
		return nil
	}
	out := make([]ModalItem, 0, len(res.Scripts))
	for _, sc := range res.Scripts {
		sc := sc
		detail := sc.Cmd
		if sc.Description != "" && sc.Description != sc.Cmd {
			detail = sc.Description + " · " + sc.Cmd
		}
		out = append(out, ModalItem{
			Label:  "Script: " + sc.Name,
			Detail: detail,
			Badge:  sc.Mode,
			Value:  "script:" + sc.Name,
			Action: func() {
				a.runProjectScriptInTUI(ws.ScopeRef(), sc, false)
			},
		})
	}
	return out
}

func (a *App) openProjectScriptsModal() {
	ws := a.currentWorkspace()
	if ws == nil {
		a.Toast("No active workspace")
		return
	}
	wsRef := ws.ScopeRef()
	res, err := a.mgr.ListProjectScripts(wsRef, true)
	if err != nil {
		a.Toast("Scripts error: " + err.Error())
		return
	}
	if len(res.Scripts) == 0 {
		a.Toast("No project scripts found (define \"scripts\" in .dodo/config.jsonc or add package.json / Makefile)")
		return
	}
	items := make([]ModalItem, 0, len(res.Scripts))
	for _, sc := range res.Scripts {
		sc := sc
		detail := sc.Cmd
		if sc.CWD != "" {
			detail += " (cwd: " + sc.CWD + ")"
		}
		badge := sc.Source
		if sc.Mode != "" {
			badge = sc.Source + " · " + sc.Mode
		}
		if !sc.Trusted {
			badge += " · untrusted"
		}
		items = append(items, ModalItem{
			Label:  sc.Name,
			Detail: detail,
			Badge:  badge,
			Value:  sc.Name,
			Action: func() {
				if !sc.Trusted {
					a.openConfirmModal(
						fmt.Sprintf("Run script %q?", sc.Name),
						fmt.Sprintf("Workspace is not trusted. Run %q (%s)?", sc.Cmd, sc.Source),
						"Run once",
						func() { a.runProjectScriptInTUI(wsRef, sc, true) },
					)
					return
				}
				a.runProjectScriptInTUI(wsRef, sc, false)
			},
		})
	}
	a.openModal(&Modal{
		Title:       "Project Scripts",
		Placeholder: "Filter scripts…",
		Hint:        "Enter runs in managed terminal / popup · config scripts override discovered scripts",
		Filterable:  true,
		mouseSelect: true,
		Items:       items,
	})
}

func (a *App) runProjectScriptInTUI(wsRef string, sc daemon.MuxScriptInfo, allowUntrusted bool) {
	allowDisc := true
	resp, err := a.mgr.RunProjectScript(context.Background(), daemon.MuxRunScriptRequest{
		Workspace:         wsRef,
		Name:              sc.Name,
		InPane:            true,
		AllowDiscovered:   &allowDisc,
		AllowUntrustedRun: allowUntrusted,
	})
	if err != nil {
		a.Toast("Script error: " + err.Error())
		return
	}
	a.SyncFocusWithActivePane()
	if resp.Popup {
		a.Toast("Running script " + sc.Name + " in popup")
	} else if resp.Reused && sc.Mode == config.ScriptModeService {
		a.Toast("Focused service script " + sc.Name + " (" + resp.PaneRef + ")")
	} else {
		a.Toast("Running script " + sc.Name + " in " + resp.PaneRef)
	}
}
