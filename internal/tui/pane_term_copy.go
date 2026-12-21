package tui

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"unicode"

	"dodo/internal/core"
	"dodo/internal/terminal"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/gdamore/tcell/v3"
)

type termViewMode uint8

const (
	termModeLive termViewMode = iota
	termModeCopy
	termModeSearch
	termModeHint
)

type termSelMode uint8

const (
	termSelNone termSelMode = iota
	termSelChar
	termSelLine
	termSelBlock
)

type termSearchMatch struct {
	absRow   int
	startCol int
	endCol   int // exclusive
}

type termHintKind uint8

const (
	termHintURL termHintKind = iota
	termHintFile
)

type termHint struct {
	label    string
	kind     termHintKind
	target   string // URL or absolute file path
	display  string
	line     int // 1-based line for files
	col      int
	absRow   int
	startCol int
	endCol   int
}

type termPaneView struct {
	contentRect    core.Rect
	session        *terminal.Session
	feedSeq        uint64
	width          int
	height         int
	scroll         int
	palette        Palette
	sbLen          int
	cells          []termCell
	cursorHidden   bool
	cursorX        int
	cursorY        int
	cursorStyle    tcell.CursorStyle
	cursorExplicit bool
	cursorColor    tcell.Color
	mode           termViewMode
	cursorAbsRow   int
	cursorCol      int
	selMode        termSelMode
	anchorAbsRow   int
	anchorCol      int
	pendingG       bool
	searchQuery    string
	searchBackward bool
	searchRegexErr string
	matches        []termSearchMatch
	matchIdx       int
	hints          []termHint
	hintInput      string
	lastViewW      int
	lastViewH      int
	lastInnerRect  core.Rect
}

func (a *App) termView(paneID int) *termPaneView {
	if a.termViews == nil {
		a.termViews = map[int]*termPaneView{}
	}
	v, ok := a.termViews[paneID]
	if !ok {
		v = &termPaneView{matchIdx: -1}
		a.termViews[paneID] = v
	}
	return v
}

func (v *termPaneView) isActive() bool {
	return v != nil && v.mode != termModeLive
}

func (v *termPaneView) exitToLive(tab *core.TerminalTab) {
	if v == nil {
		return
	}
	v.mode = termModeLive
	v.selMode = termSelNone
	v.pendingG = false
	v.hints = nil
	v.hintInput = ""
	if tab != nil {
		tab.Scroll = 0
	}
}

func (a *App) enterTerminalCopyMode(startSearch, backward, startHints bool) {
	vs := a.currentView()
	ws := vs.WS
	if ws == nil {
		return
	}
	var p *core.Pane
	if vs.Floating != nil && vs.Floating.Visible && vs.Floating.Pane != nil {
		p = vs.Floating.Pane
	} else {
		p = vs.ActivePane
	}
	if p == nil || p.Kind != core.PaneTerminal {
		a.Toast("Focus a terminal pane to use Copy Mode")
		return
	}
	tab := p.ActiveTerminal()
	if tab == nil {
		return
	}
	v := a.termView(p.ID)
	tab.VTMu.Lock()
	if tab.Session == nil {
		tab.VTMu.Unlock()
		return
	}
	sbLen := tab.Session.VT.ScrollbackLen()
	vtH := tab.Session.VT.Height()
	vtW := tab.Session.VT.Width()
	cur := tab.Session.VT.CursorPosition()
	tab.VTMu.Unlock()

	if v.mode == termModeLive {
		topAbs := max(0, sbLen-tab.Scroll)
		if tab.Scroll == 0 {
			v.cursorAbsRow = sbLen + cur.Y
			v.cursorCol = cur.X
		} else {
			v.cursorAbsRow = topAbs + vtH/2
			v.cursorCol = 0
		}
		v.selMode = termSelNone
		v.pendingG = false
	}
	v.lastViewW = max(1, vtW)
	v.lastViewH = max(1, vtH)

	switch {
	case startHints:
		a.populateTerminalHints(ws, p, tab, v)
		if len(v.hints) == 0 {
			a.Toast("No URLs or existing file paths found in terminal viewport")
			return
		}
		v.mode = termModeHint
		v.hintInput = ""
	case startSearch:
		v.mode = termModeSearch
		v.searchBackward = backward
		v.searchQuery = ""
		v.searchRegexErr = ""
		v.matches = nil
		v.matchIdx = -1
	default:
		v.mode = termModeCopy
	}
}

func termAbsCellAtLocked(sess *terminal.Session, sbLen, absRow, col int) *uv.Cell {
	if sess == nil || sess.VT == nil || absRow < 0 || col < 0 {
		return nil
	}
	if absRow < sbLen {
		return sess.VT.ScrollbackCellAt(col, absRow)
	}
	row := absRow - sbLen
	if row < 0 || row >= sess.VT.Height() {
		return nil
	}
	return sess.VT.CellAt(col, row)
}

// termRowRunesLocked returns a column-indexed slice of strings (width w) for absRow
// along with trimmed plain text and per-column byte offsets for regex mapping.
func termRowTextLocked(sess *terminal.Session, sbLen, absRow, w int) (text string, colOfByte []int, byteOfCol []int) {
	var b strings.Builder
	byteOfCol = make([]int, w+1)
	lastNonSpace := 0
	for col := 0; col < w; col++ {
		byteOfCol[col] = b.Len()
		cell := termAbsCellAtLocked(sess, sbLen, absRow, col)
		if cell != nil && cell.Width == 0 {
			continue
		}
		ch := " "
		if cell != nil && cell.Content != "" {
			ch = cell.Content
		}
		for range len(ch) {
			colOfByte = append(colOfByte, col)
		}
		b.WriteString(ch)
		if ch != " " {
			lastNonSpace = b.Len()
		}
	}
	byteOfCol[w] = b.Len()
	full := b.String()
	return full[:lastNonSpace], colOfByte, byteOfCol
}

func (v *termPaneView) clampAndFollow(tab *core.TerminalTab, sbLen, vtW, vtH int) {
	totalRows := sbLen + vtH
	if totalRows < 1 {
		totalRows = 1
	}
	if v.cursorAbsRow < 0 {
		v.cursorAbsRow = 0
	} else if v.cursorAbsRow >= totalRows {
		v.cursorAbsRow = totalRows - 1
	}
	if v.cursorCol < 0 {
		v.cursorCol = 0
	} else if vtW > 0 && v.cursorCol >= vtW {
		v.cursorCol = vtW - 1
	}
	topAbs := sbLen - tab.Scroll
	botAbs := topAbs + vtH - 1
	if v.cursorAbsRow < topAbs {
		tab.Scroll = sbLen - v.cursorAbsRow
	} else if v.cursorAbsRow > botAbs {
		tab.Scroll = sbLen - (v.cursorAbsRow - vtH + 1)
	}
	if tab.Scroll < 0 {
		tab.Scroll = 0
	}
	if tab.Scroll > sbLen {
		tab.Scroll = sbLen
	}
}

func (v *termPaneView) isCellSelected(absRow, col int) bool {
	if v.selMode == termSelNone {
		return false
	}
	r0, c0 := v.anchorAbsRow, v.anchorCol
	r1, c1 := v.cursorAbsRow, v.cursorCol
	if r0 > r1 || (r0 == r1 && c0 > c1) {
		r0, c0, r1, c1 = r1, c1, r0, c0
	}
	if absRow < r0 || absRow > r1 {
		return false
	}
	switch v.selMode {
	case termSelLine:
		return true
	case termSelBlock:
		lo, hi := v.anchorCol, v.cursorCol
		if lo > hi {
			lo, hi = hi, lo
		}
		return col >= lo && col <= hi
	default: // termSelChar
		if r0 == r1 {
			return col >= c0 && col <= c1
		}
		if absRow == r0 {
			return col >= c0
		}
		if absRow == r1 {
			return col <= c1
		}
		return true
	}
}

func (v *termPaneView) extractSelectionLocked(sess *terminal.Session, sbLen, w int) string {
	if v.selMode == termSelNone || sess == nil {
		return ""
	}
	r0, c0 := v.anchorAbsRow, v.anchorCol
	r1, c1 := v.cursorAbsRow, v.cursorCol
	if r0 > r1 || (r0 == r1 && c0 > c1) {
		r0, c0, r1, c1 = r1, c1, r0, c0
	}
	blo, bhi := v.anchorCol, v.cursorCol
	if blo > bhi {
		blo, bhi = bhi, blo
	}
	var lines []string
	for r := r0; r <= r1; r++ {
		startC, endC := 0, w-1
		switch v.selMode {
		case termSelLine:
			startC, endC = 0, w-1
		case termSelBlock:
			startC, endC = blo, min(bhi, w-1)
		default:
			if r == r0 {
				startC = c0
			}
			if r == r1 {
				endC = min(c1, w-1)
			}
		}
		var b strings.Builder
		for c := startC; c <= endC; c++ {
			cell := termAbsCellAtLocked(sess, sbLen, r, c)
			if cell != nil && cell.Width == 0 {
				continue
			}
			if cell == nil || cell.Content == "" {
				b.WriteByte(' ')
			} else {
				b.WriteString(cell.Content)
			}
		}
		lines = append(lines, strings.TrimRight(b.String(), " "))
	}
	return strings.Join(lines, "\n")
}

func (v *termPaneView) runRegexSearchLocked(sess *terminal.Session, sbLen, vtW, vtH int, incremental bool) {
	v.matches = nil
	v.matchIdx = -1
	v.searchRegexErr = ""
	q := v.searchQuery
	if q == "" || sess == nil {
		return
	}
	re, err := regexp.Compile("(?i)" + q)
	if err != nil {
		v.searchRegexErr = err.Error()
		re = regexp.MustCompile("(?i)" + regexp.QuoteMeta(q))
	}
	totalRows := sbLen + vtH
	startRow, endRow := 0, totalRows
	// Keep live incremental typing responsive even with 100k-line scrollback by
	// scanning a bounded 5,000-row window around the cursor; Enter scans everything.
	const maxIncrementalRows = 5000
	if incremental && totalRows > maxIncrementalRows {
		startRow = max(0, v.cursorAbsRow-maxIncrementalRows/2)
		endRow = startRow + maxIncrementalRows
		if endRow > totalRows {
			endRow = totalRows
			startRow = max(0, endRow-maxIncrementalRows)
		}
	}
	const maxMatches = 2000
	for r := startRow; r < endRow && len(v.matches) < maxMatches; r++ {
		line, colOfByte, _ := termRowTextLocked(sess, sbLen, r, vtW)
		if line == "" {
			continue
		}
		locs := re.FindAllStringIndex(line, -1)
		for _, loc := range locs {
			if loc[0] >= len(colOfByte) || loc[1] <= loc[0] {
				continue
			}
			sc := colOfByte[loc[0]]
			ec := colOfByte[min(loc[1]-1, len(colOfByte)-1)] + 1
			v.matches = append(v.matches, termSearchMatch{
				absRow:   r,
				startCol: sc,
				endCol:   ec,
			})
			if len(v.matches) >= maxMatches {
				break
			}
		}
	}
	if len(v.matches) == 0 {
		return
	}
	// Pick nearest match relative to current cursor in requested direction.
	if v.searchBackward {
		idx := len(v.matches) - 1
		for i := len(v.matches) - 1; i >= 0; i-- {
			m := v.matches[i]
			if m.absRow < v.cursorAbsRow || (m.absRow == v.cursorAbsRow && m.startCol <= v.cursorCol) {
				idx = i
				break
			}
		}
		v.matchIdx = idx
	} else {
		idx := 0
		for i, m := range v.matches {
			if m.absRow > v.cursorAbsRow || (m.absRow == v.cursorAbsRow && m.startCol >= v.cursorCol) {
				idx = i
				break
			}
		}
		v.matchIdx = idx
	}
}

func (v *termPaneView) jumpToMatch(tab *core.TerminalTab, sbLen, vtW, vtH int) {
	if v.matchIdx < 0 || v.matchIdx >= len(v.matches) {
		return
	}
	m := v.matches[v.matchIdx]
	v.cursorAbsRow = m.absRow
	v.cursorCol = m.startCol
	v.clampAndFollow(tab, sbLen, vtW, vtH)
}

func (a *App) handleTerminalCopyModeKey(ws *core.Workspace, p *core.Pane, tab *core.TerminalTab, v *termPaneView, e *tcell.EventKey, name string) {
	switch v.mode {
	case termModeHint:
		a.handleTerminalHintKey(ws, p, tab, v, e, name)
		return
	case termModeSearch:
		a.handleTerminalSearchKey(tab, v, e, name)
		return
	}

	tab.VTMu.Lock()
	if tab.Session == nil {
		tab.VTMu.Unlock()
		return
	}
	sbLen := tab.Session.VT.ScrollbackLen()
	vtW := max(1, tab.Session.VT.Width())
	vtH := max(1, tab.Session.VT.Height())
	promptRows := tab.Session.PromptRows()

	// Preserve case for plain Vi runes (normalizeKey lowercases KeyRune without Ctrl/Alt).
	key := name
	if e.Key() == tcell.KeyRune && e.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) == 0 && e.Str() != "" {
		if e.Str() == " " {
			key = "space"
		} else {
			key = e.Str()
		}
	}

	if v.pendingG {
		v.pendingG = false
		if key == "g" {
			v.cursorAbsRow = 0
			v.cursorCol = 0
			v.clampAndFollow(tab, sbLen, vtW, vtH)
			tab.VTMu.Unlock()
			return
		}
	}

	switch key {
	case "escape", "q", "ctrl+c":
		tab.VTMu.Unlock()
		if v.selMode != termSelNone && name == "escape" {
			v.selMode = termSelNone
			return
		}
		v.exitToLive(tab)
		return
	case "h", "left":
		v.cursorCol--
	case "l", "right":
		v.cursorCol++
	case "k", "up":
		v.cursorAbsRow--
	case "j", "down":
		v.cursorAbsRow++
	case "0", "home":
		v.cursorCol = 0
	case "^":
		line, colOfByte, _ := termRowTextLocked(tab.Session, sbLen, v.cursorAbsRow, vtW)
		v.cursorCol = 0
		for i, r := range line {
			if !unicode.IsSpace(r) && i < len(colOfByte) {
				v.cursorCol = colOfByte[i]
				break
			}
		}
	case "$", "end":
		line, colOfByte, _ := termRowTextLocked(tab.Session, sbLen, v.cursorAbsRow, vtW)
		if len(line) > 0 && len(colOfByte) > 0 {
			v.cursorCol = colOfByte[len(line)-1]
		} else {
			v.cursorCol = 0
		}
	case "w":
		v.moveWordForwardLocked(tab.Session, sbLen, vtW, vtH)
	case "b":
		v.moveWordBackwardLocked(tab.Session, sbLen, vtW)
	case "e":
		v.moveWordEndLocked(tab.Session, sbLen, vtW, vtH)
	case "g":
		v.pendingG = true
		tab.VTMu.Unlock()
		return
	case "G":
		v.cursorAbsRow = sbLen + vtH - 1
	case "H":
		v.cursorAbsRow = max(0, sbLen-tab.Scroll)
	case "M":
		v.cursorAbsRow = max(0, sbLen-tab.Scroll) + vtH/2
	case "L":
		v.cursorAbsRow = max(0, sbLen-tab.Scroll) + vtH - 1
	case "ctrl+u":
		v.cursorAbsRow -= max(1, vtH/2)
	case "ctrl+d":
		v.cursorAbsRow += max(1, vtH/2)
	case "ctrl+b", "pageup", "shift+pageup":
		v.cursorAbsRow -= max(1, vtH-1)
	case "ctrl+f", "pagedown", "shift+pagedown":
		v.cursorAbsRow += max(1, vtH-1)
	case "[":
		// Jump to previous OSC 133 prompt marker.
		for i := len(promptRows) - 1; i >= 0; i-- {
			if promptRows[i] < v.cursorAbsRow {
				v.cursorAbsRow = promptRows[i]
				v.cursorCol = 0
				break
			}
		}
	case "]":
		// Jump to next OSC 133 prompt marker.
		for _, pr := range promptRows {
			if pr > v.cursorAbsRow {
				v.cursorAbsRow = pr
				v.cursorCol = 0
				break
			}
		}
	case "v", "space":
		if v.selMode == termSelChar {
			v.selMode = termSelNone
		} else {
			v.selMode = termSelChar
			v.anchorAbsRow = v.cursorAbsRow
			v.anchorCol = v.cursorCol
		}
	case "V":
		if v.selMode == termSelLine {
			v.selMode = termSelNone
		} else {
			v.selMode = termSelLine
			v.anchorAbsRow = v.cursorAbsRow
			v.anchorCol = v.cursorCol
		}
	case "ctrl+v":
		if v.selMode == termSelBlock {
			v.selMode = termSelNone
		} else {
			v.selMode = termSelBlock
			v.anchorAbsRow = v.cursorAbsRow
			v.anchorCol = v.cursorCol
		}
	case "y", "enter":
		if v.selMode == termSelNone {
			// Yank current line if no explicit selection.
			v.selMode = termSelLine
			v.anchorAbsRow = v.cursorAbsRow
			v.anchorCol = v.cursorCol
		}
		copied := v.extractSelectionLocked(tab.Session, sbLen, vtW)
		tab.VTMu.Unlock()
		if copied != "" {
			a.copyToClipboardWithOSC52(copied, fmt.Sprintf("Copied %d chars", len(copied)))
		}
		v.exitToLive(tab)
		return
	case "/":
		tab.VTMu.Unlock()
		v.mode = termModeSearch
		v.searchBackward = false
		v.searchQuery = ""
		v.searchRegexErr = ""
		return
	case "?":
		tab.VTMu.Unlock()
		v.mode = termModeSearch
		v.searchBackward = true
		v.searchQuery = ""
		v.searchRegexErr = ""
		return
	case "n":
		if len(v.matches) > 0 {
			step := 1
			if v.searchBackward {
				step = -1
			}
			v.matchIdx = (v.matchIdx + step + len(v.matches)) % len(v.matches)
			v.jumpToMatch(tab, sbLen, vtW, vtH)
		}
		tab.VTMu.Unlock()
		return
	case "N":
		if len(v.matches) > 0 {
			step := -1
			if v.searchBackward {
				step = 1
			}
			v.matchIdx = (v.matchIdx + step + len(v.matches)) % len(v.matches)
			v.jumpToMatch(tab, sbLen, vtW, vtH)
		}
		tab.VTMu.Unlock()
		return
	case "o":
		tab.VTMu.Unlock()
		a.enterTerminalCopyMode(false, false, true)
		return
	}

	v.clampAndFollow(tab, sbLen, vtW, vtH)
	tab.VTMu.Unlock()
}

func isWordChar(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-' || r == '.' || r == '/'
}

func (v *termPaneView) moveWordForwardLocked(sess *terminal.Session, sbLen, vtW, vtH int) {
	line, colOfByte, byteOfCol := termRowTextLocked(sess, sbLen, v.cursorAbsRow, vtW)
	pos := 0
	if v.cursorCol < len(byteOfCol) {
		pos = byteOfCol[v.cursorCol]
	}
	runes := []rune(line)
	rIdx := len([]rune(line[:min(pos, len(line))]))
	if rIdx < len(runes) {
		inWord := isWordChar(runes[rIdx])
		for rIdx < len(runes) && isWordChar(runes[rIdx]) == inWord && !unicode.IsSpace(runes[rIdx]) {
			rIdx++
		}
		for rIdx < len(runes) && unicode.IsSpace(runes[rIdx]) {
			rIdx++
		}
		if rIdx < len(runes) {
			bOff := len(string(runes[:rIdx]))
			if bOff < len(colOfByte) {
				v.cursorCol = colOfByte[bOff]
				return
			}
		}
	}
	if v.cursorAbsRow+1 < sbLen+vtH {
		v.cursorAbsRow++
		v.cursorCol = 0
	}
}

func (v *termPaneView) moveWordBackwardLocked(sess *terminal.Session, sbLen, vtW int) {
	line, colOfByte, byteOfCol := termRowTextLocked(sess, sbLen, v.cursorAbsRow, vtW)
	pos := 0
	if v.cursorCol < len(byteOfCol) {
		pos = byteOfCol[v.cursorCol]
	}
	runes := []rune(line)
	rIdx := len([]rune(line[:min(pos, len(line))]))
	if rIdx > 0 {
		rIdx--
		for rIdx > 0 && unicode.IsSpace(runes[rIdx]) {
			rIdx--
		}
		inWord := isWordChar(runes[rIdx])
		for rIdx > 0 && isWordChar(runes[rIdx-1]) == inWord && !unicode.IsSpace(runes[rIdx-1]) {
			rIdx--
		}
		bOff := len(string(runes[:rIdx]))
		if bOff < len(colOfByte) {
			v.cursorCol = colOfByte[bOff]
			return
		}
	}
	if v.cursorAbsRow > 0 {
		v.cursorAbsRow--
		prevLine, prevCol, _ := termRowTextLocked(sess, sbLen, v.cursorAbsRow, vtW)
		if len(prevLine) > 0 && len(prevCol) > 0 {
			v.cursorCol = prevCol[len(prevLine)-1]
		} else {
			v.cursorCol = 0
		}
	}
}

func (v *termPaneView) moveWordEndLocked(sess *terminal.Session, sbLen, vtW, vtH int) {
	line, colOfByte, byteOfCol := termRowTextLocked(sess, sbLen, v.cursorAbsRow, vtW)
	pos := 0
	if v.cursorCol < len(byteOfCol) {
		pos = byteOfCol[v.cursorCol]
	}
	runes := []rune(line)
	rIdx := len([]rune(line[:min(pos, len(line))]))
	if rIdx+1 < len(runes) {
		rIdx++
		for rIdx < len(runes) && unicode.IsSpace(runes[rIdx]) {
			rIdx++
		}
		if rIdx < len(runes) {
			inWord := isWordChar(runes[rIdx])
			for rIdx+1 < len(runes) && isWordChar(runes[rIdx+1]) == inWord && !unicode.IsSpace(runes[rIdx+1]) {
				rIdx++
			}
			bOff := len(string(runes[:rIdx]))
			if bOff < len(colOfByte) {
				v.cursorCol = colOfByte[bOff]
				return
			}
		}
	}
	if v.cursorAbsRow+1 < sbLen+vtH {
		v.cursorAbsRow++
		v.cursorCol = 0
	}
}

func (a *App) handleTerminalSearchKey(tab *core.TerminalTab, v *termPaneView, e *tcell.EventKey, name string) {
	switch name {
	case "escape":
		v.mode = termModeCopy
		return
	case "enter":
		tab.VTMu.Lock()
		sbLen := tab.Session.VT.ScrollbackLen()
		vtW := max(1, tab.Session.VT.Width())
		vtH := max(1, tab.Session.VT.Height())
		v.runRegexSearchLocked(tab.Session, sbLen, vtW, vtH, false)
		v.jumpToMatch(tab, sbLen, vtW, vtH)
		tab.VTMu.Unlock()
		v.mode = termModeCopy
		if len(v.matches) == 0 && v.searchQuery != "" {
			a.Toast("Pattern not found: " + v.searchQuery)
		}
		return
	case "backspace":
		runes := []rune(v.searchQuery)
		if len(runes) > 0 {
			v.searchQuery = string(runes[:len(runes)-1])
		}
	default:
		if e.Key() == tcell.KeyRune && e.Str() != "" {
			v.searchQuery += e.Str()
		} else {
			return
		}
	}
	// Live incremental search update (bounded window for instant feedback).
	tab.VTMu.Lock()
	if tab.Session == nil {
		tab.VTMu.Unlock()
		return
	}
	sbLen := tab.Session.VT.ScrollbackLen()
	vtW := max(1, tab.Session.VT.Width())
	vtH := max(1, tab.Session.VT.Height())
	v.runRegexSearchLocked(tab.Session, sbLen, vtW, vtH, true)
	v.jumpToMatch(tab, sbLen, vtW, vtH)
	tab.VTMu.Unlock()
}

var (
	termHintURLRe  = regexp.MustCompile(`https?://[^\s<>"'\)\]\},;]+`)
	termHintPathRe = regexp.MustCompile(`(?:(?:~|\.\.?|/|\\|[A-Za-z]:\\)?[A-Za-z0-9_.\-]+(?:[/\\][A-Za-z0-9_.\-]+)+(?::(\d+)(?::(\d+))?)?|\b[A-Za-z0-9_\-]+\.[A-Za-z0-9]{1,10}:(\d+)(?::(\d+))?)`)
)

func generateHintLabels(n int) []string {
	alphabet := []byte("asdfjklghqweruiopzxcvbnm")
	if n <= 0 {
		return nil
	}
	if n <= len(alphabet) {
		out := make([]string, n)
		for i := 0; i < n; i++ {
			out[i] = string(alphabet[i])
		}
		return out
	}
	out := make([]string, 0, n)
	for i := 0; i < len(alphabet) && len(out) < n; i++ {
		for j := 0; j < len(alphabet) && len(out) < n; j++ {
			out = append(out, string([]byte{alphabet[i], alphabet[j]}))
		}
	}
	return out
}

func (a *App) populateTerminalHints(ws *core.Workspace, p *core.Pane, tab *core.TerminalTab, v *termPaneView) {
	v.hints = nil
	if tab == nil {
		return
	}
	sess := tab.ActiveSession()
	if sess == nil {
		return
	}
	cwd := sess.EffectiveCWD()
	if cwd == "" {
		cwd = tab.Dir
	}
	if cwd == "" && ws != nil {
		cwd = ws.Root
	}
	wsRoot := ""
	if ws != nil {
		wsRoot = ws.Root
	}

	type snapRow struct {
		absRow    int
		line      string
		colOfByte []int
		osc8      []termHint
	}

	// Snapshot visible rows and OSC 8 hyperlinks under VTMu, then release VTMu
	// BEFORE running regex scans and os.Stat file path resolution.
	tab.VTMu.Lock()
	if tab.Session == nil {
		tab.VTMu.Unlock()
		return
	}
	sbLen := tab.Session.VT.ScrollbackLen()
	vtW := max(1, tab.Session.VT.Width())
	vtH := max(1, tab.Session.VT.Height())
	topAbs := max(0, sbLen-tab.Scroll)

	rows := make([]snapRow, 0, vtH)
	for row := 0; row < vtH; row++ {
		absRow := topAbs + row
		var osc8 []termHint
		for col := 0; col < vtW; {
			cell := termAbsCellAtLocked(tab.Session, sbLen, absRow, col)
			if cell != nil && cell.Link.URL != "" {
				linkURL := cell.Link.URL
				sc := col
				for col < vtW {
					c2 := termAbsCellAtLocked(tab.Session, sbLen, absRow, col)
					if c2 == nil || c2.Link.URL != linkURL {
						break
					}
					col++
				}
				osc8 = append(osc8, termHint{
					kind:     termHintURL,
					target:   linkURL,
					display:  linkURL,
					absRow:   absRow,
					startCol: sc,
					endCol:   col,
				})
				continue
			}
			col++
		}
		line, colOfByte, _ := termRowTextLocked(tab.Session, sbLen, absRow, vtW)
		rows = append(rows, snapRow{
			absRow:    absRow,
			line:      line,
			colOfByte: colOfByte,
			osc8:      osc8,
		})
	}
	tab.VTMu.Unlock()

	seenSpan := map[string]bool{}
	var found []termHint

	for _, sr := range rows {
		absRow := sr.absRow
		for _, link := range sr.osc8 {
			key := fmt.Sprintf("%d:%d:%s", absRow, link.startCol, link.target)
			if !seenSpan[key] {
				seenSpan[key] = true
				found = append(found, link)
			}
		}
		line := sr.line
		colOfByte := sr.colOfByte
		if line == "" {
			continue
		}
		for _, loc := range termHintURLRe.FindAllStringIndex(line, -1) {
			rawURL := strings.TrimRight(line[loc[0]:loc[1]], ".,;:!?)")
			if rawURL == "" || loc[0] >= len(colOfByte) {
				continue
			}
			sc := colOfByte[loc[0]]
			ec := colOfByte[min(loc[0]+len(rawURL)-1, len(colOfByte)-1)] + 1
			key := fmt.Sprintf("%d:%d:%s", absRow, sc, rawURL)
			if seenSpan[key] {
				continue
			}
			seenSpan[key] = true
			found = append(found, termHint{
				kind:     termHintURL,
				target:   rawURL,
				display:  rawURL,
				absRow:   absRow,
				startCol: sc,
				endCol:   ec,
			})
		}
		for _, sub := range termHintPathRe.FindAllStringSubmatchIndex(line, -1) {
			full := line[sub[0]:sub[1]]
			if strings.HasPrefix(full, "http://") || strings.HasPrefix(full, "https://") {
				continue
			}
			if sub[0] >= 3 && strings.Contains(line[max(0, sub[0]-8):sub[0]], "://") {
				continue
			}
			pathPart := full
			lineNum, colNum := 0, 0
			// Alternative 1 capture groups: sub[2..3] = line, sub[4..5] = col.
			// Alternative 2 (root file:line) capture groups: sub[6..7] = line, sub[8..9] = col.
			if sub[2] >= 0 && sub[3] > sub[2] {
				pathPart = full[:sub[2]-sub[0]-1]
				lineNum, _ = strconv.Atoi(line[sub[2]:sub[3]])
				if sub[4] >= 0 && sub[5] > sub[4] {
					colNum, _ = strconv.Atoi(line[sub[4]:sub[5]])
				}
			} else if len(sub) >= 8 && sub[6] >= 0 && sub[7] > sub[6] {
				pathPart = full[:sub[6]-sub[0]-1]
				lineNum, _ = strconv.Atoi(line[sub[6]:sub[7]])
				if len(sub) >= 10 && sub[8] >= 0 && sub[9] > sub[8] {
					colNum, _ = strconv.Atoi(line[sub[8]:sub[9]])
				}
			}
			resolved := resolveHintFilePath(pathPart, cwd, wsRoot)
			if resolved == "" || sub[0] >= len(colOfByte) {
				continue
			}
			sc := colOfByte[sub[0]]
			ec := colOfByte[min(sub[1]-1, len(colOfByte)-1)] + 1
			key := fmt.Sprintf("%d:%d:%s:%d", absRow, sc, resolved, lineNum)
			if seenSpan[key] {
				continue
			}
			seenSpan[key] = true
			found = append(found, termHint{
				kind:     termHintFile,
				target:   resolved,
				display:  full,
				line:     lineNum,
				col:      colNum,
				absRow:   absRow,
				startCol: sc,
				endCol:   ec,
			})
		}
	}

	labels := generateHintLabels(len(found))
	for i := range found {
		if i < len(labels) {
			found[i].label = labels[i]
		}
	}
	v.hints = found
}

func resolveHintFilePath(raw, cwd, wsRoot string) string {
	p := strings.TrimSpace(raw)
	if p == "" {
		return ""
	}
	// Normalize Windows backslashes on POSIX or vice versa for relative paths.
	if runtime.GOOS != "windows" && strings.Contains(p, `\`) {
		p = strings.ReplaceAll(p, `\`, "/")
	}
	if strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			p = filepath.Join(home, p[2:])
		}
	}
	candidates := []string{}
	if filepath.IsAbs(p) {
		candidates = append(candidates, filepath.Clean(p))
	} else {
		if cwd != "" {
			candidates = append(candidates, filepath.Clean(filepath.Join(cwd, p)))
		}
		if wsRoot != "" && wsRoot != cwd {
			candidates = append(candidates, filepath.Clean(filepath.Join(wsRoot, p)))
		}
	}
	for _, cand := range candidates {
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			return cand
		}
	}
	return ""
}

func (a *App) handleTerminalHintKey(ws *core.Workspace, p *core.Pane, tab *core.TerminalTab, v *termPaneView, e *tcell.EventKey, name string) {
	switch name {
	case "escape", "ctrl+c":
		v.exitToLive(tab)
		return
	case "backspace":
		if len(v.hintInput) > 0 {
			v.hintInput = v.hintInput[:len(v.hintInput)-1]
		}
		return
	}
	if e.Key() != tcell.KeyRune || e.Str() == "" {
		return
	}
	rawStr := e.Str()
	sendToAgent := e.Modifiers()&tcell.ModShift != 0 || (len(rawStr) == 1 && rawStr[0] >= 'A' && rawStr[0] <= 'Z')
	ch := strings.ToLower(rawStr)
	v.hintInput += ch

	var exact *termHint
	prefixCount := 0
	for i := range v.hints {
		h := &v.hints[i]
		if h.label == v.hintInput {
			exact = h
			break
		}
		if strings.HasPrefix(h.label, v.hintInput) {
			prefixCount++
		}
	}
	if exact == nil {
		if prefixCount == 0 {
			v.exitToLive(tab)
		}
		return
	}

	picked := *exact
	v.exitToLive(tab)

	switch picked.kind {
	case termHintFile:
		if sendToAgent {
			ref := picked.target
			if ws != nil {
				if rel, err := filepath.Rel(ws.Root, picked.target); err == nil && !strings.HasPrefix(rel, "..") {
					ref = rel
				}
			}
			if picked.line > 0 {
				ref = fmt.Sprintf("%s:%d", ref, picked.line)
			}
			a.sendRefToAgent(ws, ref)
			return
		}
		a.openFileAtLine(ws, picked.target, picked.line)
	case termHintURL:
		if sendToAgent {
			a.copyToClipboardWithOSC52(picked.target, "Copied URL")
			return
		}
		a.openTerminalURL(picked.target)
	}
}

// openFileAtLine opens path inside the workspace Files pane and jumps directly
// to line (1-based) when line > 0.
func (a *App) openFileAtLine(ws *core.Workspace, path string, line int) {
	if ws == nil || strings.TrimSpace(path) == "" {
		return
	}
	fp := a.focusKind(core.PaneFiles)
	if fp == nil {
		a.Toast("Could not open Files pane")
		return
	}
	fc := paneFilesCtrl(ws, fp)
	if fc == nil {
		return
	}
	if err := fc.OpenFile(context.Background(), path); err != nil {
		a.Toast("Open file failed: " + err.Error())
		return
	}
	snap := fc.Snapshot()
	fv := a.filesView(fp.ID)
	fv.syncOpenedFile(snap.RelPath)
	fv.focusTree = false
	fv.selAnchor = -1
	if line > 0 {
		fv.codeLine = line - 1
		fv.followCode = true
		if isMarkdownFile(snap.RelPath) {
			fv.mdRawMode = true
		}
	}
	a.focus = FocusFiles
	if line > 0 {
		a.Toast(fmt.Sprintf("Opened %s:%d", snap.RelPath, line))
	} else {
		a.Toast("Opened " + snap.RelPath)
	}
}

func (a *App) activeClientEnv(key string) string {
	if a.mirror != nil {
		if a.activeClientID != 0 {
			if c := a.mirror.find(a.activeClientID); c != nil {
				return c.clientEnv[key]
			}
		}
		if len(a.mirror.clients) > 0 {
			last := a.mirror.clients[len(a.mirror.clients)-1]
			if last != nil {
				return last.clientEnv[key]
			}
		}
		return ""
	}
	return os.Getenv(key)
}

func (a *App) openTerminalURL(rawURL string) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Scheme == "" {
		a.Toast("Invalid URL")
		return
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" && scheme != "mailto" {
		a.Toast("Blocked unsupported URL scheme: " + scheme)
		return
	}
	cleanURL := u.String()
	if a.activeClientEnv("SSH_TTY") != "" || a.activeClientEnv("SSH_CONNECTION") != "" {
		a.copyToClipboardWithOSC52(cleanURL, "SSH session — copied URL to clipboard")
		return
	}
	if err := launchExternalURL(cleanURL); err != nil {
		a.copyToClipboardWithOSC52(cleanURL, "Copied URL (open failed)")
		return
	}
	a.Toast("Opened " + fitLabel(cleanURL, 48))
}

func launchExternalURL(rawURL string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", rawURL)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", rawURL)
	default:
		cmd = exec.Command("xdg-open", rawURL)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

// copyToClipboardWithOSC52 writes text to the local OS clipboard AND forwards
// OSC 52 to standalone / all attached daemon clients.
func (a *App) copyToClipboardWithOSC52(text, label string) {
	if text == "" {
		return
	}
	a.copyToClipboard(text, label)
	a.forwardOSC52ToClients(text)
}

func (a *App) forwardOSC52ToClients(text string) {
	if text == "" {
		return
	}
	if a.mirror != nil {
		a.mirror.setClipboard([]byte(text))
		return
	}
	if a.rawScreen != nil {
		a.rawScreen.SetClipboard([]byte(text))
	}
}

// HandleTermClipboard is wired to ManagerOptions.OnTermClipboard for OSC 52
// clipboard writes emitted by programs running inside embedded PTYs.
func (a *App) HandleTermClipboard(text string) {
	if text == "" {
		return
	}
	a.Post(func() {
		a.copyToClipboardWithOSC52(text, "Synced terminal clipboard (OSC 52)")
	})
}

// HandleTermNotification forwards OSC 9/99/777 terminal notifications to the
// outer host terminal and displays a concise bottom-bar toast.
func (a *App) HandleTermNotification(title, body string) {
	a.Post(func() {
		if a.mirror != nil {
			a.mirror.showNotification(title, body)
		} else if a.rawScreen != nil {
			a.rawScreen.ShowNotification(title, body)
		}
		msg := title
		if body != "" {
			if msg != "" {
				msg += ": " + body
			} else {
				msg = body
			}
		}
		if msg != "" {
			a.Toast(fitLabel(msg, 72))
		}
	})
}

// HandleTermProgress forwards OSC 9;4 progress updates to modern host terminals.
func (a *App) HandleTermProgress(info terminal.ProgressInfo) {
	seq := []byte(terminal.FormatOSC9Progress(info))
	a.Post(func() {
		if a.mirror != nil {
			a.mirror.writeRawOSC(seq)
		} else if a.rawScreen != nil {
			if tty, ok := a.rawScreen.Tty(); ok && tty != nil {
				_, _ = tty.Write(seq)
			}
		}
	})
}
