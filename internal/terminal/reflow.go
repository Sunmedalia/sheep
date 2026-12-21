package terminal

import (
	"fmt"

	uv "github.com/charmbracelet/ultraviolet"
)

type vtGroundState uint8

const (
	vtGround vtGroundState = iota
	vtEsc
	vtCSI
	vtOSC
	vtOSCEsc
	vtDCS
	vtDCSEsc
)

// vtGroundTracker tracks whether the VT ANSI/UTF-8 byte stream is currently at
// a clean ground boundary so reflowPrimaryScreen never injects a CSI cursor
// positioning sequence in the middle of a split escape or UTF-8 sequence.
type vtGroundTracker struct {
	state   vtGroundState
	utf8Rem int
}

func (t *vtGroundTracker) inGround() bool {
	return t.state == vtGround && t.utf8Rem == 0
}

func (t *vtGroundTracker) advance(p []byte) {
	for i := 0; i < len(p); i++ {
		b := p[i]
		// Match x/ansi's string parser across PTY reads. In particular,
		// 0x9c inside a UTF-8 character (e.g. ✳ in a title) is not ST.
		if t.utf8Rem > 0 {
			if b&0xC0 == 0x80 {
				t.utf8Rem--
				continue
			}
			t.utf8Rem = 0
		}
		if b >= 0xC0 && (t.state == vtGround || t.state == vtOSC || t.state == vtDCS) {
			switch {
			case b < 0xE0:
				t.utf8Rem = 1
			case b < 0xF0:
				t.utf8Rem = 2
			case b < 0xF8:
				t.utf8Rem = 3
			}
			continue
		}
		switch t.state {
		case vtGround:
			switch {
			case b == 0x1b:
				t.state = vtEsc
			case b == 0x9b:
				t.state = vtCSI
			case b == 0x9d:
				t.state = vtOSC
			case b == 0x90 || b == 0x98 || b == 0x9e || b == 0x9f:
				t.state = vtDCS
			}
		case vtEsc:
			switch {
			case b == '[':
				t.state = vtCSI
			case b == ']':
				t.state = vtOSC
			case b == 'P' || b == 'X' || b == '^' || b == '_':
				t.state = vtDCS
			case b >= 0x20 && b <= 0x2F:
				// intermediate bytes (e.g. ESC ( B)
			case b == 0x1b:
				// stay in ESC
			default:
				t.state = vtGround
			}
		case vtCSI:
			switch {
			case b == 0x1b:
				t.state = vtEsc
			case b == 0x18 || b == 0x1a || (b >= 0x40 && b <= 0x7E):
				t.state = vtGround
			}
		case vtOSC:
			switch b {
			case 0x07, 0x9c, 0x18, 0x1a:
				t.state = vtGround
			case 0x1b:
				t.state = vtOSCEsc
			}
		case vtOSCEsc:
			if b == '\\' {
				t.state = vtGround
			} else if b != 0x1b {
				t.state = vtEsc
				i--
			}
		case vtDCS:
			switch b {
			case 0x9c, 0x18, 0x1a:
				t.state = vtGround
			case 0x1b:
				t.state = vtDCSEsc
			}
		case vtDCSEsc:
			if b == '\\' {
				t.state = vtGround
			} else if b != 0x1b {
				t.state = vtDCS
			}
		}
	}
}

// findSafeDrainCut trims maxBytes back by up to 64 bytes if cutting at maxBytes
// would split a trailing multi-byte UTF-8 rune or short ESC/CSI sequence.
func findSafeDrainCut(buf []byte, maxBytes int) int {
	if maxBytes <= 0 || maxBytes >= len(buf) {
		return maxBytes
	}
	cut := maxBytes
	// 1. Avoid splitting a multi-byte UTF-8 character across chunk boundaries.
	back := 0
	for cut-1-back >= 0 && back < 4 && buf[cut-1-back]&0xC0 == 0x80 {
		back++
	}
	if cut-1-back >= 0 {
		lead := buf[cut-1-back]
		need := 0
		switch {
		case lead >= 0xC0 && lead <= 0xDF:
			need = 2
		case lead >= 0xE0 && lead <= 0xEF:
			need = 3
		case lead >= 0xF0 && lead <= 0xF7:
			need = 4
		}
		if need > 0 && back+1 < need {
			candidate := cut - 1 - back
			if candidate > 0 {
				cut = candidate
			}
		}
	}
	// 2. Avoid splitting a trailing incomplete ESC/CSI sequence within the last 64 bytes.
	scanStart := max(0, cut-64)
	for i := cut - 1; i >= scanStart; i-- {
		if buf[i] == 0x1b {
			var tr vtGroundTracker
			tr.advance(buf[i:cut])
			if !tr.inGround() && i > 0 {
				cut = i
			}
			break
		}
	}
	return cut
}

type reflowPhysicalRow struct {
	cells         []uv.Cell // logical non-zero-width cells in display order
	colLen        int       // display column span up to last non-blank cell (preserves styled bars)
	printedColLen int       // display column span up to last printed non-space glyph (for soft-wrap inference)
	wrapped       bool      // true when this physical row soft-wrapped into the next row
}

type reflowLogicalLine struct {
	cells        []uv.Cell
	oldRows      []int // old physical row indices belonging to this logical line
	oldRowStarts []int // starting cell index within cells for each old row
}

func isBlankCell(c *uv.Cell) bool {
	if c == nil {
		return true
	}
	if c.Width == 0 {
		return false
	}
	return (c.Content == "" || c.Content == " ") && c.Style.IsZero() && c.Link.URL == ""
}

func isPrintedCell(c *uv.Cell) bool {
	if c == nil || c.Width == 0 {
		return false
	}
	return c.Content != "" && c.Content != " "
}

func extractPhysicalRowFromSlice(line uv.Line, maxCols int) reflowPhysicalRow {
	limit := min(len(line), maxCols)
	lastNonBlankCol := 0
	lastPrintedCol := 0
	for col := 0; col < limit; {
		c := line[col]
		if c.Width == 0 {
			col++
			continue
		}
		w := max(1, c.Width)
		if !isBlankCell(&c) {
			lastNonBlankCol = col + w
		}
		if isPrintedCell(&c) {
			lastPrintedCol = col + w
		}
		col += w
	}
	if lastNonBlankCol == 0 {
		return reflowPhysicalRow{}
	}
	cells := make([]uv.Cell, 0, lastNonBlankCol)
	for col := 0; col < lastNonBlankCol && col < limit; {
		c := line[col]
		if c.Width == 0 {
			col++
			continue
		}
		w := max(1, c.Width)
		cellCopy := c
		if cellCopy.Content == "" {
			cellCopy.Content = " "
		}
		cellCopy.Width = w
		cells = append(cells, cellCopy)
		col += w
	}
	return reflowPhysicalRow{cells: cells, colLen: lastNonBlankCol, printedColLen: lastPrintedCol}
}

func extractPhysicalRowFromScreen(s *Session, row, oldW int) reflowPhysicalRow {
	lastNonBlankCol := 0
	lastPrintedCol := 0
	for col := 0; col < oldW; {
		c := s.VT.CellAt(col, row)
		if c == nil || c.Width == 0 {
			col++
			continue
		}
		w := max(1, c.Width)
		if !isBlankCell(c) {
			lastNonBlankCol = col + w
		}
		if isPrintedCell(c) {
			lastPrintedCol = col + w
		}
		col += w
	}
	if lastNonBlankCol == 0 {
		return reflowPhysicalRow{}
	}
	cells := make([]uv.Cell, 0, lastNonBlankCol)
	for col := 0; col < lastNonBlankCol; {
		c := s.VT.CellAt(col, row)
		if c == nil {
			cells = append(cells, uv.Cell{Content: " ", Width: 1})
			col++
			continue
		}
		if c.Width == 0 {
			col++
			continue
		}
		w := max(1, c.Width)
		cellCopy := *c
		if cellCopy.Content == "" {
			cellCopy.Content = " "
		}
		cellCopy.Width = w
		cells = append(cells, cellCopy)
		col += w
	}
	return reflowPhysicalRow{cells: cells, colLen: lastNonBlankCol, printedColLen: lastPrintedCol}
}

// reflowPrimaryScreen performs bidirectional soft-wrap reflow across scrollback
// and the active primary screen when terminal width changes, preserving cell
// styles, OSC 8 hyperlinks, wide CJK graphemes, cursor position, and OSC 133
// prompt row markers. Height-only resizes and alternate screen buffers bypass
// reflow in O(1).
func (s *Session) reflowPrimaryScreen(oldW, oldH, newW, newH int) {
	if s == nil || s.VT == nil || oldW <= 0 || oldH <= 0 || newW <= 0 || newH <= 0 {
		return
	}
	if s.AltScreenActive() || oldW == newW {
		s.VT.Resize(newW, newH)
		return
	}

	curPos := s.VT.CursorPosition()
	curX := max(0, min(curPos.X, oldW-1))
	curY := max(0, min(curPos.Y, oldH-1))

	// 1. Collect scrollback + active rows up to max(cursorRow, lastNonEmptyRow).
	sb := s.VT.Scrollback()
	sbRaw := sb.Lines()
	sbLen := len(sbRaw)

	activeRows := make([]reflowPhysicalRow, oldH)
	lastActiveUsed := curY
	for y := 0; y < oldH; y++ {
		activeRows[y] = extractPhysicalRowFromScreen(s, y, oldW)
		if activeRows[y].colLen > 0 && y > lastActiveUsed {
			lastActiveUsed = y
		}
	}

	totalPhys := sbLen + lastActiveUsed + 1
	phys := make([]reflowPhysicalRow, 0, totalPhys)
	for i := 0; i < sbLen; i++ {
		phys = append(phys, extractPhysicalRowFromSlice(sbRaw[i], oldW))
	}
	for y := 0; y <= lastActiveUsed; y++ {
		phys = append(phys, activeRows[y])
	}
	curAbsRow := sbLen + curY

	// 2. Infer soft-wrap boundaries: a row soft-wrapped into row+1 only when
	// actual printed text (not merely trailing background-styled spaces like
	// Powerline bars) filled oldW (or oldW-1 before a leading wide char) AND
	// row+1 is not an explicit OSC 133;A prompt start boundary.
	promptRowSet := make(map[int]bool)
	for _, pr := range s.PromptRows() {
		promptRowSet[pr] = true
	}
	for i := 0; i+1 < len(phys); i++ {
		if promptRowSet[i+1] {
			continue
		}
		next := phys[i+1]
		if next.printedColLen == 0 {
			continue
		}
		if phys[i].printedColLen >= oldW {
			phys[i].wrapped = true
		} else if phys[i].printedColLen == oldW-1 && len(next.cells) > 0 && next.cells[0].Width == 2 {
			phys[i].wrapped = true
		}
	}

	// 3. Merge soft-wrapped physical rows into logical lines while tracking cursor
	//    and old-row -> logical-offset mappings for OSC 133 prompt row remapping.
	var logical []reflowLogicalLine
	curLogLine := 0
	curLogCellIdx := 0
	curFound := false

	for i := 0; i < len(phys); {
		var merged []uv.Cell
		var oldRows []int
		var oldStarts []int
		logIdx := len(logical)
		for {
			row := phys[i]
			baseCellIdx := len(merged)
			oldRows = append(oldRows, i)
			oldStarts = append(oldStarts, baseCellIdx)
			if i == curAbsRow && !curFound {
				col := 0
				cellOff := 0
				for _, c := range row.cells {
					if col >= curX {
						break
					}
					col += max(1, c.Width)
					cellOff++
				}
				curLogLine = logIdx
				curLogCellIdx = baseCellIdx + cellOff
				curFound = true
			}
			merged = append(merged, row.cells...)
			wrapped := row.wrapped
			i++
			if !wrapped || i >= len(phys) {
				break
			}
		}
		logical = append(logical, reflowLogicalLine{
			cells:        merged,
			oldRows:      oldRows,
			oldRowStarts: oldStarts,
		})
	}
	if !curFound {
		curLogLine = max(0, len(logical)-1)
		if len(logical) > 0 {
			curLogCellIdx = len(logical[curLogLine].cells)
		}
	}

	// 4. Re-wrap every logical line to newW, tracking new cursor and old->new row map.
	var reflowed []uv.Line
	oldToNewRow := make([]int, len(phys))
	newCurAbsRow := 0
	newCurCol := 0
	curMapped := false

	for li, ll := range logical {
		if len(ll.cells) == 0 {
			for _, oldR := range ll.oldRows {
				oldToNewRow[oldR] = len(reflowed)
			}
			if li == curLogLine && !curMapped {
				newCurAbsRow = len(reflowed)
				newCurCol = 0
				curMapped = true
			}
			reflowed = append(reflowed, nil)
			continue
		}
		curLine := make(uv.Line, 0, min(len(ll.cells), newW))
		col := 0
		nextOldIdx := 0
		for ci, cell := range ll.cells {
			cw := max(1, cell.Width)
			if cw > newW {
				cw = 1
				cell.Width = 1
			}
			if col > 0 && col+cw > newW {
				reflowed = append(reflowed, curLine)
				curLine = make(uv.Line, 0, min(len(ll.cells)-ci, newW))
				col = 0
			}
			for nextOldIdx < len(ll.oldRowStarts) && ll.oldRowStarts[nextOldIdx] <= ci {
				oldToNewRow[ll.oldRows[nextOldIdx]] = len(reflowed)
				nextOldIdx++
			}
			if li == curLogLine && ci == curLogCellIdx && !curMapped {
				newCurAbsRow = len(reflowed)
				newCurCol = col
				curMapped = true
			}
			curLine = append(curLine, cell)
			if cw == 2 {
				curLine = append(curLine, uv.Cell{Width: 0})
			}
			col += cw
		}
		for nextOldIdx < len(ll.oldRows) {
			oldToNewRow[ll.oldRows[nextOldIdx]] = len(reflowed)
			nextOldIdx++
		}
		if li == curLogLine && !curMapped {
			if col >= newW {
				reflowed = append(reflowed, curLine)
				curLine = nil
				col = 0
			}
			newCurAbsRow = len(reflowed)
			newCurCol = col
			curMapped = true
		}
		reflowed = append(reflowed, curLine)
	}

	// 5. Partition reflowed rows into scrollback (top) and visible primary screen (bottom).
	visibleStart := 0
	if len(reflowed) > newH {
		visibleStart = len(reflowed) - newH
	}
	if newCurAbsRow < visibleStart {
		visibleStart = newCurAbsRow
	}
	sbStart := 0
	if s.scrollbackSize > 0 && visibleStart > s.scrollbackSize {
		sbStart = visibleStart - s.scrollbackSize
	} else if s.scrollbackSize <= 0 {
		sbStart = visibleStart
	}

	// 6. Resize VT and rebuild scrollback + active screen cleanly in one pass.
	s.VT.Resize(newW, newH)
	s.VT.Scrollback().Clear()
	for i := sbStart; i < visibleStart; i++ {
		s.VT.Scrollback().Push(reflowed[i])
	}

	blank := uv.Cell{Content: " ", Width: 1}
	for y := 0; y < newH; y++ {
		srcIdx := visibleStart + y
		var line uv.Line
		if srcIdx < len(reflowed) {
			line = reflowed[srcIdx]
		}
		for x := 0; x < newW; x++ {
			if x < len(line) {
				if line[x].Width == 0 {
					continue
				}
				c := line[x]
				s.VT.SetCell(x, y, &c)
				if c.Width == 2 {
					x++
				}
			} else {
				s.VT.SetCell(x, y, &blank)
			}
		}
	}

	// 7. Remap OSC 133 prompt row markers & command start row to post-reflow indices.
	s.osc133.remapRows(oldToNewRow, sbStart)

	// 8. Only inject CSI cursor positioning when the VT parser is in ground state
	//    so a mid-sequence chunk boundary is never corrupted.
	if s.vtParserState.inGround() {
		newCurY := max(0, min(newCurAbsRow-visibleStart, newH-1))
		newCurX := max(0, min(newCurCol, newW-1))
		_, _ = s.VT.Write([]byte(fmt.Sprintf("\x1b[%d;%dH", newCurY+1, newCurX+1)))
	}
}
