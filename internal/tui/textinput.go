package tui

import (
	"unicode"

	"github.com/gdamore/tcell/v3"
	"github.com/rivo/uniseg"
)

// TextInput is a reusable single-line, grapheme-cluster-safe text input widget
// backed by rivo/uniseg. It supports full cursor navigation, word deletion,
// safe paste insertion, secret masking, and cursor-following horizontal scroll.
type TextInput struct {
	runes       []rune
	cursor      int
	scrollX     int // display-column offset of the leftmost visible grapheme
	selectedAll bool
}

func (ti *TextInput) Value() string {
	return string(ti.runes)
}

func (ti *TextInput) Empty() bool {
	return len(ti.runes) == 0
}

func (ti *TextInput) Cursor() int {
	return ti.cursor
}

func (ti *TextInput) SetValue(s string) {
	ti.runes = []rune(s)
	ti.cursor = len(ti.runes)
	ti.scrollX = 0
	ti.selectedAll = false
}

// SetValueSelected pre-fills the input with s selected so typing replaces it
// immediately while arrow/navigation keys deselect to allow editing in place.
func (ti *TextInput) SetValueSelected(s string) {
	ti.runes = []rune(s)
	ti.cursor = len(ti.runes)
	ti.scrollX = 0
	ti.selectedAll = len(ti.runes) > 0
}

// SyncFrom keeps TextInput aligned when external code or tests directly
// mutate a legacy mirrored string field.
func (ti *TextInput) SyncFrom(s string) {
	if string(ti.runes) != s {
		ti.SetValue(s)
	} else if ti.cursor > len(ti.runes) {
		ti.cursor = len(ti.runes)
	} else if ti.cursor < 0 {
		ti.cursor = 0
	}
}

func (ti *TextInput) Clear() bool {
	if len(ti.runes) == 0 {
		ti.selectedAll = false
		return false
	}
	ti.runes = nil
	ti.cursor = 0
	ti.scrollX = 0
	ti.selectedAll = false
	return true
}

func (ti *TextInput) Insert(s string) bool {
	clean := sanitizeSingleLinePaste(s)
	if clean == "" {
		return false
	}
	if ti.selectedAll {
		ti.runes = nil
		ti.cursor = 0
		ti.scrollX = 0
		ti.selectedAll = false
	}
	ins := []rune(clean)
	out := make([]rune, 0, len(ti.runes)+len(ins))
	out = append(out, ti.runes[:ti.cursor]...)
	out = append(out, ins...)
	out = append(out, ti.runes[ti.cursor:]...)
	ti.runes = out
	ti.cursor += len(ins)
	return true
}

func (ti *TextInput) Backspace() bool {
	if ti.selectedAll {
		return ti.Clear()
	}
	if ti.cursor <= 0 || len(ti.runes) == 0 {
		return false
	}
	prev := prevGraphemeBoundary(ti.runes, ti.cursor)
	ti.runes = append(ti.runes[:prev], ti.runes[ti.cursor:]...)
	ti.cursor = prev
	return true
}

func (ti *TextInput) Delete() bool {
	if ti.selectedAll {
		return ti.Clear()
	}
	if ti.cursor >= len(ti.runes) {
		return false
	}
	next := nextGraphemeBoundary(ti.runes, ti.cursor)
	ti.runes = append(ti.runes[:ti.cursor], ti.runes[next:]...)
	return true
}

func (ti *TextInput) KillToStart() bool {
	ti.selectedAll = false
	if ti.cursor <= 0 {
		return false
	}
	ti.runes = append([]rune(nil), ti.runes[ti.cursor:]...)
	ti.cursor = 0
	ti.scrollX = 0
	return true
}

func (ti *TextInput) KillToEnd() bool {
	ti.selectedAll = false
	if ti.cursor >= len(ti.runes) {
		return false
	}
	ti.runes = append([]rune(nil), ti.runes[:ti.cursor]...)
	return true
}

func (ti *TextInput) DeleteWordBackward() bool {
	ti.selectedAll = false
	if ti.cursor <= 0 {
		return false
	}
	target := prevWordBoundary(ti.runes, ti.cursor)
	if target >= ti.cursor {
		return false
	}
	ti.runes = append(ti.runes[:target], ti.runes[ti.cursor:]...)
	ti.cursor = target
	return true
}

func (ti *TextInput) MoveLeft() bool {
	ti.selectedAll = false
	if ti.cursor <= 0 {
		return false
	}
	ti.cursor = prevGraphemeBoundary(ti.runes, ti.cursor)
	return true
}

func (ti *TextInput) MoveRight() bool {
	ti.selectedAll = false
	if ti.cursor >= len(ti.runes) {
		return false
	}
	ti.cursor = nextGraphemeBoundary(ti.runes, ti.cursor)
	return true
}

func (ti *TextInput) MoveWordLeft() bool {
	ti.selectedAll = false
	if ti.cursor <= 0 {
		return false
	}
	ti.cursor = prevWordBoundary(ti.runes, ti.cursor)
	return true
}

func (ti *TextInput) MoveWordRight() bool {
	ti.selectedAll = false
	if ti.cursor >= len(ti.runes) {
		return false
	}
	ti.cursor = nextWordBoundary(ti.runes, ti.cursor)
	return true
}

func (ti *TextInput) MoveHome() bool {
	ti.selectedAll = false
	if ti.cursor == 0 {
		return false
	}
	ti.cursor = 0
	return true
}

func (ti *TextInput) MoveEnd() bool {
	ti.selectedAll = false
	if ti.cursor == len(ti.runes) {
		return false
	}
	ti.cursor = len(ti.runes)
	return true
}

// HandleKey processes standard single-line text editing keys.
// Returns handled=true if the key belonged to text editing, and changed=true
// if the underlying text content was mutated.
func (ti *TextInput) HandleKey(e *tcell.EventKey, name string) (handled bool, changed bool) {
	switch name {
	case "backspace":
		return true, ti.Backspace()
	case "delete", "ctrl+d":
		return true, ti.Delete()
	case "ctrl+w", "alt+backspace":
		return true, ti.DeleteWordBackward()
	case "ctrl+u":
		return true, ti.KillToStart()
	case "ctrl+k":
		return true, ti.KillToEnd()
	case "left":
		ti.MoveLeft()
		return true, false
	case "right":
		ti.MoveRight()
		return true, false
	case "ctrl+left", "alt+b":
		ti.MoveWordLeft()
		return true, false
	case "ctrl+right":
		ti.MoveWordRight()
		return true, false
	case "home", "ctrl+a":
		ti.MoveHome()
		return true, false
	case "end", "ctrl+e":
		ti.MoveEnd()
		return true, false
	default:
		if s := e.Str(); s != "" && e.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) == 0 {
			return true, ti.Insert(s)
		}
	}
	return false, false
}

// Render draws the single-line input inside [x, x+width) on row y, scrolling
// horizontally to keep the cursor visible, and returns the screen X coordinate
// where the terminal cursor should be placed.
func (ti *TextInput) Render(a *App, x, y, width int, style, placeholderSt tcell.Style, placeholder string, secret bool) int {
	if width <= 0 {
		return x
	}
	if len(ti.runes) == 0 {
		ti.scrollX = 0
		if placeholder != "" {
			a.put(x, y, width, a.fit(a.cleanASCII(placeholder), width), placeholderSt)
		}
		return x
	}

	type cluster struct {
		str       string
		startRune int
		endRune   int
		width     int
		colStart  int
	}
	var clusters []cluster
	g := uniseg.NewGraphemes(string(ti.runes))
	runePos := 0
	colPos := 0
	cursorCol := 0
	cursorWidth := 1
	cursorFound := false
	for g.Next() {
		gr := g.Str()
		rc := len([]rune(gr))
		disp := gr
		gw := max(1, g.Width())
		if secret {
			disp = a.secretMask()
			gw = max(1, displayWidth(disp))
		}
		if !cursorFound && ti.cursor <= runePos {
			cursorCol = colPos
			cursorWidth = gw
			cursorFound = true
		}
		clusters = append(clusters, cluster{
			str:       disp,
			startRune: runePos,
			endRune:   runePos + rc,
			width:     gw,
			colStart:  colPos,
		})
		runePos += rc
		colPos += gw
	}
	if !cursorFound {
		cursorCol = colPos
		cursorWidth = 1
	}

	// Keep cursor (and any 2-cell wide grapheme under it) inside [scrollX, scrollX + width).
	visibleSpan := max(1, width-1)
	if cursorCol < ti.scrollX {
		ti.scrollX = cursorCol
	} else if cursorCol+cursorWidth > ti.scrollX+width {
		ti.scrollX = cursorCol + cursorWidth - width
	} else if cursorCol > ti.scrollX+visibleSpan {
		ti.scrollX = cursorCol - visibleSpan
	}
	if ti.scrollX < 0 {
		ti.scrollX = 0
	}

	drawSt := style
	if ti.selectedAll {
		drawSt = a.styles.Selection
	}
	for _, c := range clusters {
		if c.colStart+c.width <= ti.scrollX {
			continue
		}
		if c.colStart < ti.scrollX {
			// Wide grapheme partially clipped on the left edge: draw space padding.
			continue
		}
		dx := c.colStart - ti.scrollX
		if dx+c.width > width {
			break
		}
		if a.screen != nil {
			a.screen.Put(x+dx, y, c.str, drawSt)
		}
	}

	cx := x + cursorCol - ti.scrollX
	if cx < x {
		cx = x
	}
	if cx >= x+width {
		cx = x + width - 1
	}
	return cx
}

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

func prevWordBoundary(runes []rune, cursor int) int {
	if cursor <= 0 {
		return 0
	}
	if cursor > len(runes) {
		cursor = len(runes)
	}
	i := cursor
	clusterLead := func(end int) (int, rune) {
		prev := prevGraphemeBoundary(runes, end)
		return prev, runes[prev]
	}
	// Skip whitespace/newlines before the cursor, classifying each grapheme
	// cluster by its leading base rune so combining accents stay part of words.
	for i > 0 {
		prev, lead := clusterLead(i)
		if !unicode.IsSpace(lead) {
			break
		}
		i = prev
	}
	if i == 0 {
		return 0
	}
	prev, lead := clusterLead(i)
	if isWordRune(lead) {
		i = prev
		for i > 0 {
			p, r := clusterLead(i)
			if !isWordRune(r) {
				break
			}
			i = p
		}
	} else {
		i = prev
		for i > 0 {
			p, r := clusterLead(i)
			if unicode.IsSpace(r) || isWordRune(r) {
				break
			}
			i = p
		}
	}
	return i
}

func nextWordBoundary(runes []rune, cursor int) int {
	n := len(runes)
	if cursor >= n {
		return n
	}
	if cursor < 0 {
		cursor = 0
	}
	i := cursor
	if isWordRune(runes[i]) {
		for i < n && isWordRune(runes[i]) {
			i = nextGraphemeBoundary(runes, i)
		}
	} else if !unicode.IsSpace(runes[i]) {
		for i < n && !unicode.IsSpace(runes[i]) && !isWordRune(runes[i]) {
			i = nextGraphemeBoundary(runes, i)
		}
	}
	for i < n && unicode.IsSpace(runes[i]) {
		i = nextGraphemeBoundary(runes, i)
	}
	return i
}
