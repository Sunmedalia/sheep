package tui

import (
	"dodo/internal/core"
)

// composerBuffer holds the shared editing, wrapping, undo/redo, collapsed
// paste-token, and reverse history search state used by both the native Dodo
// Agent composer and the Group chat composer.
type composerBuffer struct {
	input                 []rune
	cursor                int
	composerWidth         int
	desiredCol            int // sticky display column across consecutive visual-line Up/Down (-1 = unset)
	inputScroll           int // top visible visual line of composer input
	inputScrollManual     bool
	composerRect          core.Rect
	inputAreaRect         core.Rect
	history               []string
	histIdx               int
	histDraft             string
	histDraftPastedChunks []pastedTextChunk
	histDraftSaved        bool
	undoStack             []composerUndoEntry
	redoStack             []composerUndoEntry

	// Collapsible long pasted text tokens `[Pasted text #N +M lines]` & upward preview popover
	pastedChunks            []pastedTextChunk
	nextPasteID             int
	pastePreviewID          int
	pastePreviewHoverID     int
	pastePreviewDismissedID int
	pastePreviewScroll      int
	pastePreviewRect        core.Rect
	pasteTokenHitboxes      []pasteTokenHit

	// Inline reverse history search state (Ctrl+R)
	histSearchActive      bool
	histSearchInput       TextInput
	histSearchHits        []histSearchHit
	histSearchIdx         int
	histSearchDraft       string
	histSearchDraftCursor int
	histSearchRect        core.Rect
}

func newComposerBuffer() composerBuffer {
	return composerBuffer{histIdx: -1, desiredCol: -1}
}

func (b *composerBuffer) visibleInputRows() int {
	if b.inputAreaRect.H >= 3 {
		return max(1, b.inputAreaRect.H-2)
	}
	return max(1, b.inputAreaRect.H)
}

func (b *composerBuffer) insertText(s string) {
	ins := []rune(s)
	out := make([]rune, 0, len(b.input)+len(ins))
	out = append(out, b.input[:b.cursor]...)
	out = append(out, ins...)
	out = append(out, b.input[b.cursor:]...)
	b.input = out
	b.cursor += len(ins)
	b.inputScrollManual = false
}

func (b *composerBuffer) clearDraft() {
	b.input = nil
	b.cursor = 0
	b.pastedChunks = nil
	b.pastePreviewID = 0
	b.pastePreviewHoverID = 0
	b.pastePreviewDismissedID = 0
	b.pastePreviewRect = core.Rect{}
	b.pastePreviewScroll = 0
	b.histIdx = -1
	b.histDraftSaved = false
	b.histDraftPastedChunks = nil
	b.desiredCol = -1
	b.inputScroll = 0
	b.inputScrollManual = false
}

func (b *composerBuffer) resetAfterSubmit() {
	b.clearDraft()
	b.undoStack = nil
	b.redoStack = nil
	b.nextPasteID = 0
}

func (b *composerBuffer) clearTransientPopovers() {
	b.histSearchActive = false
	b.histSearchHits = nil
	b.histSearchRect = core.Rect{}
	b.pastePreviewID = 0
	b.pastePreviewHoverID = 0
	b.pastePreviewDismissedID = 0
	b.pastePreviewRect = core.Rect{}
	b.pastePreviewScroll = 0
	b.pasteTokenHitboxes = nil
}

// moveCursorLine moves the cursor up (delta=-1) or down (delta=+1) across
// soft-wrapped visual lines when composerWidth > 0 (or logical '\n' lines when
// unrendered). Returns false on the boundary row so Up/Down falls through to history.
func (b *composerBuffer) moveCursorLine(delta int) bool {
	if len(b.input) == 0 {
		return false
	}
	if b.composerWidth > 0 {
		vlines, curRow, curCol := wrapComposerVisualLines(b.input, b.cursor, b.composerWidth)
		if len(vlines) <= 1 {
			return false
		}
		targetRow := curRow + delta
		if targetRow < 0 || targetRow >= len(vlines) {
			return false
		}
		targetCol := b.desiredCol
		if targetCol < 0 {
			targetCol = curCol
			b.desiredCol = curCol
		}
		tl := vlines[targetRow]
		if len(tl.clusters) == 0 {
			b.cursor = tl.startRune
			return true
		}
		bestRune := tl.endRune
		// On a soft-wrapped visual row (no '\n' before next row), tl.endRune equals
		// the next row's startRune; keep the cursor on targetRow at its last cluster.
		if targetRow+1 < len(vlines) && tl.endRune == vlines[targetRow+1].startRune {
			bestRune = tl.clusters[len(tl.clusters)-1].startRune
		}
		for _, cl := range tl.clusters {
			if targetCol <= cl.colStart {
				bestRune = cl.startRune
				break
			}
			if targetCol < cl.colStart+cl.width {
				bestRune = cl.startRune
				break
			}
		}
		b.cursor = snapGraphemeBoundary(b.input, bestRune)
		return true
	}

	// Fallback before first Draw() (composerWidth == 0): logical '\n' lines.
	starts := []int{0}
	for i, r := range b.input {
		if r == '\n' {
			starts = append(starts, i+1)
		}
	}
	if len(starts) <= 1 {
		return false
	}
	lineIdx := 0
	for i, st := range starts {
		if st <= b.cursor {
			lineIdx = i
		} else {
			break
		}
	}
	target := lineIdx + delta
	if target < 0 || target >= len(starts) {
		return false
	}
	col := b.cursor - starts[lineIdx]
	nextStart := starts[target]
	nextEnd := len(b.input)
	if target+1 < len(starts) {
		nextEnd = starts[target+1] - 1 // exclude '\n'
	}
	b.cursor = snapGraphemeBoundary(b.input, min(nextEnd, nextStart+col))
	return true
}
