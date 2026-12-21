package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"dodo/internal/core"
	gitservice "dodo/internal/git"
	"github.com/gdamore/tcell/v3"
)

// FormFieldKind selects how one field in a FormModal behaves and renders.
type FormFieldKind uint8

const (
	FormFieldText FormFieldKind = iota
	FormFieldMultiline
	FormFieldToggle
	FormFieldSelect
)

type mlUndoEntry struct {
	text   string
	cursor int
	kind   composerEditKind
	at     time.Time
}

type formModalButton struct {
	Label  string
	Style  tcell.Style
	Action func(*FormModal)
	rect   core.Rect
}

// FormField defines a single editable control inside FormModal.
type FormField struct {
	Key         string
	Label       string
	Placeholder string
	Kind        FormFieldKind
	Required    bool

	// Text / Multiline backing state
	input          TextInput
	mlRunes        []rune
	mlCursor       int
	mlDesiredCol   int // sticky display column across visual-line Up/Down (-1 = unset)
	mlScroll       int
	mlScrollManual bool
	mlWrapW        int
	mlViewH        int
	mlHasSB        bool
	mlUndo         []mlUndoEntry
	mlRedo         []mlUndoEntry

	// Toggle backing state
	BoolVal bool

	// Select backing state
	Options   []string
	SelectIdx int
	picker    bool
	loading   bool

	rect core.Rect
}

// TextValue returns the field's string value (for text, multiline, or select).
func (f *FormField) TextValue() string {
	switch f.Kind {
	case FormFieldText:
		return f.input.Value()
	case FormFieldMultiline:
		return string(f.mlRunes)
	case FormFieldSelect:
		if f.SelectIdx >= 0 && f.SelectIdx < len(f.Options) {
			return f.Options[f.SelectIdx]
		}
		return ""
	default:
		if f.BoolVal {
			return "true"
		}
		return "false"
	}
}

func (f *FormField) mlRecordUndo(kind composerEditKind) {
	now := time.Now()
	cur := string(f.mlRunes)
	if n := len(f.mlUndo); n > 0 {
		last := f.mlUndo[n-1]
		if last.text == cur && last.cursor == f.mlCursor {
			return
		}
		if (kind == editKindInsertChar || kind == editKindDeleteChar) &&
			last.kind == kind &&
			now.Sub(last.at) <= undoCoalesceWindow {
			f.mlUndo[n-1].at = now
			f.mlRedo = nil
			return
		}
	}
	f.mlUndo = append(f.mlUndo, mlUndoEntry{
		text:   cur,
		cursor: f.mlCursor,
		kind:   kind,
		at:     now,
	})
	if len(f.mlUndo) > maxComposerUndoSteps {
		f.mlUndo = f.mlUndo[len(f.mlUndo)-maxComposerUndoSteps:]
	}
	f.mlRedo = nil
}

func (f *FormField) mlDoUndo() bool {
	if len(f.mlUndo) == 0 {
		return false
	}
	f.mlRedo = append(f.mlRedo, mlUndoEntry{
		text:   string(f.mlRunes),
		cursor: f.mlCursor,
	})
	top := f.mlUndo[len(f.mlUndo)-1]
	f.mlUndo = f.mlUndo[:len(f.mlUndo)-1]
	f.mlRunes = []rune(top.text)
	f.mlCursor = max(0, min(len(f.mlRunes), top.cursor))
	f.mlDesiredCol = -1
	f.mlScrollManual = false
	return true
}

func (f *FormField) mlDoRedo() bool {
	if len(f.mlRedo) == 0 {
		return false
	}
	f.mlUndo = append(f.mlUndo, mlUndoEntry{
		text:   string(f.mlRunes),
		cursor: f.mlCursor,
	})
	top := f.mlRedo[len(f.mlRedo)-1]
	f.mlRedo = f.mlRedo[:len(f.mlRedo)-1]
	f.mlRunes = []rune(top.text)
	f.mlCursor = max(0, min(len(f.mlRunes), top.cursor))
	f.mlDesiredCol = -1
	f.mlScrollManual = false
	return true
}

func (f *FormField) mlInsertText(raw string) bool {
	norm := normalizePasteNewlines(raw)
	if norm == "" {
		return false
	}
	f.mlClampCursor()
	f.mlRecordUndo(editKindOther)
	ins := []rune(norm)
	out := make([]rune, 0, len(f.mlRunes)+len(ins))
	out = append(out, f.mlRunes[:f.mlCursor]...)
	out = append(out, ins...)
	out = append(out, f.mlRunes[f.mlCursor:]...)
	f.mlRunes = out
	f.mlCursor += len(ins)
	f.mlDesiredCol = -1
	f.mlScrollManual = false
	return true
}

func (f *FormField) mlClampCursor() {
	if f.mlCursor < 0 {
		f.mlCursor = 0
	}
	if f.mlCursor > len(f.mlRunes) {
		f.mlCursor = len(f.mlRunes)
	}
}

func (f *FormField) mlMoveVisualLine(delta int) bool {
	if len(f.mlRunes) == 0 || delta == 0 {
		return false
	}
	f.mlClampCursor()
	if f.mlWrapW > 0 {
		vlines, curRow, curCol := wrapComposerVisualLines(f.mlRunes, f.mlCursor, f.mlWrapW)
		targetRow := max(0, min(len(vlines)-1, curRow+delta))
		if targetRow == curRow {
			return false
		}
		targetCol := f.mlDesiredCol
		if targetCol < 0 {
			targetCol = curCol
			f.mlDesiredCol = curCol
		}
		tl := vlines[targetRow]
		if len(tl.clusters) == 0 {
			f.mlCursor = tl.startRune
			f.mlScrollManual = false
			return true
		}
		bestRune := tl.endRune
		if targetRow+1 < len(vlines) && tl.endRune == vlines[targetRow+1].startRune {
			bestRune = tl.clusters[len(tl.clusters)-1].startRune
		}
		for _, cl := range tl.clusters {
			if targetCol <= cl.colStart || targetCol < cl.colStart+cl.width {
				bestRune = cl.startRune
				break
			}
		}
		f.mlCursor = snapGraphemeBoundary(f.mlRunes, bestRune)
		f.mlScrollManual = false
		return true
	}
	// Fallback before first Draw(): logical '\n' lines.
	lineStart := composerLineStart(f.mlRunes, f.mlCursor)
	col := f.mlCursor - lineStart
	if delta < 0 {
		if lineStart == 0 {
			return false
		}
		prevEnd := lineStart - 1
		prevStart := composerLineStart(f.mlRunes, prevEnd)
		f.mlCursor = snapGraphemeBoundary(f.mlRunes, min(prevEnd, prevStart+col))
		return true
	}
	lineEnd := composerLineEnd(f.mlRunes, f.mlCursor)
	if lineEnd >= len(f.mlRunes) {
		return false
	}
	nextStart := lineEnd + 1
	nextEnd := composerLineEnd(f.mlRunes, nextStart)
	f.mlCursor = snapGraphemeBoundary(f.mlRunes, min(nextEnd, nextStart+col))
	return true
}

func newTextField(key, label, placeholder, initial string, required bool) FormField {
	f := FormField{
		Key:         key,
		Label:       label,
		Placeholder: placeholder,
		Kind:        FormFieldText,
		Required:    required,
	}
	if initial != "" {
		f.input.SetValue(initial)
	}
	return f
}

func newMultilineField(key, label, placeholder, initial string, required bool) FormField {
	norm := normalizePasteNewlines(initial)
	rs := []rune(norm)
	return FormField{
		Key:          key,
		Label:        label,
		Placeholder:  placeholder,
		Kind:         FormFieldMultiline,
		Required:     required,
		mlRunes:      rs,
		mlCursor:     len(rs),
		mlDesiredCol: -1,
	}
}

func newToggleField(key, label string, initial bool) FormField {
	return FormField{
		Key:     key,
		Label:   label,
		Kind:    FormFieldToggle,
		BoolVal: initial,
	}
}

func newSelectField(key, label string, options []string, initial int) FormField {
	if initial < 0 || initial >= len(options) {
		initial = 0
	}
	return FormField{
		Key:       key,
		Label:     label,
		Kind:      FormFieldSelect,
		Options:   options,
		SelectIdx: initial,
	}
}

// FormModal is a reusable multi-field modal dialog for Git workbench actions
// (Commit, Create PR, Merge PR, Review PR, Comment, Create Issue, Branch, Stash)
// as well as full-screen-friendly long paste editing.
type FormModal struct {
	Title        string
	Subtitle     string
	SubtitleFn   func(*FormModal) string
	SubmitLabel  string
	Hint         string
	Wide         bool
	FillHeight   bool
	ExtraButtons []formModalButton
	Fields       []FormField
	FocusIdx     int
	onChange     func(*FormField)
	firstField   int
	OnSubmit     func(values map[string]string, bools map[string]bool) error
	OnCancel     func()
	errMsg       string

	rect       core.Rect
	submitRect core.Rect
	cancelRect core.Rect
}

func (a *App) openFormModal(fm *FormModal) {
	if fm == nil {
		return
	}
	if fm.SubmitLabel == "" {
		fm.SubmitLabel = "Submit"
	}
	for i := range fm.Fields {
		if fm.Fields[i].Kind == FormFieldMultiline {
			fm.Fields[i].mlClampCursor()
			if fm.Fields[i].mlDesiredCol == 0 && len(fm.Fields[i].mlRunes) == 0 {
				fm.Fields[i].mlDesiredCol = -1
			}
		}
	}
	a.dismissAllModals()
	a.formModal = fm
}

func (a *App) closeFormModal() {
	if a.formModal != nil && a.formModal.OnCancel != nil {
		a.formModal.OnCancel()
	}
	a.formModal = nil
}

func (a *App) submitFormModal() {
	fm := a.formModal
	if fm == nil {
		return
	}
	values := make(map[string]string, len(fm.Fields))
	bools := make(map[string]bool, len(fm.Fields))
	for i := range fm.Fields {
		f := &fm.Fields[i]
		v := f.TextValue()
		if f.Required && strings.TrimSpace(v) == "" {
			fm.errMsg = f.Label + " is required"
			fm.FocusIdx = i
			return
		}
		values[f.Key] = v
		if f.Kind == FormFieldToggle {
			bools[f.Key] = f.BoolVal
		}
	}
	fm.errMsg = ""
	if fm.OnSubmit != nil {
		if err := fm.OnSubmit(values, bools); err != nil {
			fm.errMsg = err.Error()
			return
		}
	}
	a.formModal = nil
}

func (a *App) handleFormModalKey(e *tcell.EventKey, name string) {
	fm := a.formModal
	if fm == nil {
		return
	}
	switch name {
	case "escape":
		a.closeFormModal()
		return
	case "ctrl+enter", "alt+enter", "ctrl+s":
		a.submitFormModal()
		return
	case "tab":
		if len(fm.Fields) == 1 && fm.FocusIdx == 0 && fm.Fields[0].Kind == FormFieldMultiline {
			if fm.Fields[0].mlInsertText("  ") {
				fm.errMsg = ""
			}
			return
		}
		if len(fm.Fields) > 0 {
			fm.FocusIdx = (fm.FocusIdx + 1) % len(fm.Fields)
		}
		return
	case "backtab", "shift+tab":
		if len(fm.Fields) == 1 && fm.FocusIdx == 0 && fm.Fields[0].Kind == FormFieldMultiline {
			return
		}
		if len(fm.Fields) > 0 {
			fm.FocusIdx = (fm.FocusIdx - 1 + len(fm.Fields)) % len(fm.Fields)
		}
		return
	}
	if fm.FocusIdx < 0 || fm.FocusIdx >= len(fm.Fields) {
		return
	}
	f := &fm.Fields[fm.FocusIdx]
	if f.picker && (name == "enter" || name == "alt+down" || (f.Kind == FormFieldSelect && (name == "space" || name == " "))) {
		a.pickFormOption(fm, f)
		return
	}
	var before string
	if fm.onChange != nil {
		before = f.TextValue()
	}
	defer func() {
		if fm.onChange != nil && f.TextValue() != before {
			fm.onChange(f)
		}
	}()
	switch f.Kind {
	case FormFieldText:
		if len(f.Options) > 0 && (name == "up" || name == "down") {
			step := 1
			if name == "up" {
				step = -1
			}
			f.SelectIdx = (f.SelectIdx + len(f.Options) + step) % len(f.Options)
			f.input.SetValueSelected(f.Options[f.SelectIdx])
			return
		}
		if name == "enter" {
			if fm.FocusIdx == len(fm.Fields)-1 {
				a.submitFormModal()
			} else {
				fm.FocusIdx++
			}
			return
		}
		if handled, changed := f.input.HandleKey(e, name); handled {
			if changed {
				fm.errMsg = ""
			}
		}
	case FormFieldToggle:
		switch name {
		case "space", " ", "left", "right":
			f.BoolVal = !f.BoolVal
		case "enter":
			if fm.FocusIdx == len(fm.Fields)-1 {
				a.submitFormModal()
			} else {
				f.BoolVal = !f.BoolVal
			}
		}
	case FormFieldSelect:
		switch name {
		case "left", "h":
			if len(f.Options) > 0 {
				f.SelectIdx = (f.SelectIdx - 1 + len(f.Options)) % len(f.Options)
			}
		case "right", "l", "space", " ":
			if len(f.Options) > 0 {
				f.SelectIdx = (f.SelectIdx + 1) % len(f.Options)
			}
		case "enter":
			if fm.FocusIdx == len(fm.Fields)-1 {
				a.submitFormModal()
			} else {
				fm.FocusIdx++
			}
		}
	case FormFieldMultiline:
		if name == "ctrl+v" {
			a.pasteClipboardToFormField(fm, fm.FocusIdx)
			return
		}
		if handleMultilineKey(f, e, name) {
			fm.errMsg = ""
		}
	}
}

func (a *App) pasteClipboardToFormField(fm *FormModal, fieldIdx int) {
	if a.activeClientIsSSH() {
		if text := a.clip.Internal(); text != "" {
			if fieldIdx >= 0 && fieldIdx < len(fm.Fields) && fm.Fields[fieldIdx].mlInsertText(text) {
				fm.errMsg = ""
			}
		} else {
			a.Toast("Clipboard is empty")
		}
		return
	}
	go func() {
		if text, _ := a.clip.Read(); text != "" {
			a.Post(func() {
				if a.formModal != fm || fieldIdx < 0 || fieldIdx >= len(fm.Fields) {
					return
				}
				if fm.Fields[fieldIdx].mlInsertText(text) {
					fm.errMsg = ""
				}
			})
			return
		}
		a.Post(func() {
			if a.formModal == fm {
				a.Toast("Clipboard is empty")
			}
		})
	}()
}

func handleMultilineKey(f *FormField, e *tcell.EventKey, name string) bool {
	f.mlClampCursor()
	switch name {
	case "ctrl+z", "ctrl+_":
		return f.mlDoUndo()
	case "ctrl+y", "ctrl+shift+z":
		return f.mlDoRedo()
	case "enter":
		f.mlRecordUndo(editKindOther)
		out := make([]rune, 0, len(f.mlRunes)+1)
		out = append(out, f.mlRunes[:f.mlCursor]...)
		out = append(out, '\n')
		out = append(out, f.mlRunes[f.mlCursor:]...)
		f.mlRunes = out
		f.mlCursor++
		f.mlDesiredCol = -1
		f.mlScrollManual = false
		return true
	case "backspace":
		if f.mlCursor > 0 {
			f.mlRecordUndo(editKindDeleteChar)
			prev := prevGraphemeBoundary(f.mlRunes, f.mlCursor)
			f.mlRunes = append(f.mlRunes[:prev], f.mlRunes[f.mlCursor:]...)
			f.mlCursor = prev
			f.mlDesiredCol = -1
			f.mlScrollManual = false
			return true
		}
		return false
	case "delete", "ctrl+d":
		if f.mlCursor < len(f.mlRunes) {
			f.mlRecordUndo(editKindDeleteChar)
			next := nextGraphemeBoundary(f.mlRunes, f.mlCursor)
			f.mlRunes = append(f.mlRunes[:f.mlCursor], f.mlRunes[next:]...)
			f.mlDesiredCol = -1
			f.mlScrollManual = false
			return true
		}
		return false
	case "ctrl+w", "alt+backspace":
		if f.mlCursor > 0 {
			target := prevWordBoundary(f.mlRunes, f.mlCursor)
			if target < f.mlCursor {
				f.mlRecordUndo(editKindOther)
				f.mlRunes = append(f.mlRunes[:target], f.mlRunes[f.mlCursor:]...)
				f.mlCursor = target
				f.mlDesiredCol = -1
				f.mlScrollManual = false
				return true
			}
		}
		return false
	case "ctrl+u":
		if f.mlCursor > 0 {
			f.mlRecordUndo(editKindOther)
			lineStart := composerLineStart(f.mlRunes, f.mlCursor)
			if f.mlCursor == lineStart {
				f.mlRunes = append([]rune(nil), f.mlRunes[f.mlCursor:]...)
				f.mlCursor = 0
			} else {
				f.mlRunes = append(f.mlRunes[:lineStart], f.mlRunes[f.mlCursor:]...)
				f.mlCursor = lineStart
			}
			f.mlDesiredCol = -1
			f.mlScrollManual = false
			return true
		}
		return false
	case "ctrl+k":
		if f.mlCursor < len(f.mlRunes) {
			f.mlRecordUndo(editKindOther)
			lineEnd := composerLineEnd(f.mlRunes, f.mlCursor)
			if f.mlCursor == lineEnd {
				f.mlRunes = append(f.mlRunes[:f.mlCursor], f.mlRunes[f.mlCursor+1:]...)
			} else {
				f.mlRunes = append(f.mlRunes[:f.mlCursor], f.mlRunes[lineEnd:]...)
			}
			f.mlDesiredCol = -1
			f.mlScrollManual = false
			return true
		}
		return false
	case "left":
		if f.mlCursor > 0 {
			f.mlCursor = prevGraphemeBoundary(f.mlRunes, f.mlCursor)
			f.mlDesiredCol = -1
			f.mlScrollManual = false
		}
		return false
	case "right":
		if f.mlCursor < len(f.mlRunes) {
			f.mlCursor = nextGraphemeBoundary(f.mlRunes, f.mlCursor)
			f.mlDesiredCol = -1
			f.mlScrollManual = false
		}
		return false
	case "ctrl+left", "alt+b":
		if f.mlCursor > 0 {
			f.mlCursor = prevWordBoundary(f.mlRunes, f.mlCursor)
			f.mlDesiredCol = -1
			f.mlScrollManual = false
		}
		return false
	case "ctrl+right", "alt+f":
		if f.mlCursor < len(f.mlRunes) {
			f.mlCursor = nextWordBoundary(f.mlRunes, f.mlCursor)
			f.mlDesiredCol = -1
			f.mlScrollManual = false
		}
		return false
	case "up":
		f.mlMoveVisualLine(-1)
		return false
	case "down":
		f.mlMoveVisualLine(1)
		return false
	case "pageup":
		step := max(3, f.mlViewH-1)
		f.mlMoveVisualLine(-step)
		return false
	case "pagedown":
		step := max(3, f.mlViewH-1)
		f.mlMoveVisualLine(step)
		return false
	case "home", "ctrl+a":
		lineStart := composerLineStart(f.mlRunes, f.mlCursor)
		if f.mlCursor == lineStart {
			f.mlCursor = 0
		} else {
			f.mlCursor = lineStart
		}
		f.mlDesiredCol = -1
		f.mlScrollManual = false
		return false
	case "end", "ctrl+e":
		lineEnd := composerLineEnd(f.mlRunes, f.mlCursor)
		if f.mlCursor == lineEnd {
			f.mlCursor = len(f.mlRunes)
		} else {
			f.mlCursor = lineEnd
		}
		f.mlDesiredCol = -1
		f.mlScrollManual = false
		return false
	default:
		if s := e.Str(); s != "" && e.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) == 0 {
			kind := editKindInsertChar
			if s == " " {
				kind = editKindOther
			}
			f.mlRecordUndo(kind)
			ins := []rune(s)
			out := make([]rune, 0, len(f.mlRunes)+len(ins))
			out = append(out, f.mlRunes[:f.mlCursor]...)
			out = append(out, ins...)
			out = append(out, f.mlRunes[f.mlCursor:]...)
			f.mlRunes = out
			f.mlCursor += len(ins)
			f.mlDesiredCol = -1
			f.mlScrollManual = false
			return true
		}
	}
	return false
}

func (a *App) handleFormModalMouse(e *tcell.EventMouse, pressed bool) bool {
	fm := a.formModal
	if fm == nil {
		return false
	}
	mx, my := e.Position()
	if !pressed {
		btns := e.Buttons()
		if btns&(tcell.WheelUp|tcell.WheelDown) != 0 {
			step := 3
			if btns&tcell.WheelUp != 0 {
				step = -3
			}
			for i := range fm.Fields {
				f := &fm.Fields[i]
				if f.Kind == FormFieldMultiline && f.rect.Contains(mx, my) {
					w := f.mlWrapW
					if w < 4 {
						w = max(4, f.rect.W-2)
					}
					vlines, _, _ := wrapComposerVisualLines(f.mlRunes, f.mlCursor, w)
					maxScroll := max(0, len(vlines)-max(1, f.mlViewH))
					next := max(0, min(maxScroll, f.mlScroll+step))
					if next != f.mlScroll {
						f.mlScroll = next
						f.mlScrollManual = true
						return true
					}
					return false
				}
			}
			if len(fm.Fields) > 0 && (fm.firstField > 0 || fm.Fields[len(fm.Fields)-1].rect.H == 0) {
				if step > 0 {
					fm.FocusIdx = min(len(fm.Fields)-1, fm.FocusIdx+1)
				} else {
					fm.FocusIdx = max(0, fm.FocusIdx-1)
				}
				return true
			}
		}
		return false
	}
	if !fm.rect.Contains(mx, my) {
		a.closeFormModal()
		return true
	}
	if fm.submitRect.Contains(mx, my) {
		a.submitFormModal()
		return true
	}
	if fm.cancelRect.Contains(mx, my) {
		a.closeFormModal()
		return true
	}
	for i := range fm.ExtraButtons {
		if fm.ExtraButtons[i].rect.Contains(mx, my) {
			if fm.ExtraButtons[i].Action != nil {
				fm.ExtraButtons[i].Action(fm)
			}
			return true
		}
	}
	for i := range fm.Fields {
		f := &fm.Fields[i]
		if f.rect.Contains(mx, my) {
			fm.FocusIdx = i
			if f.picker {
				a.pickFormOption(fm, f)
				return true
			}
			switch f.Kind {
			case FormFieldToggle:
				f.BoolVal = !f.BoolVal
			case FormFieldSelect:
				if len(f.Options) > 0 {
					f.SelectIdx = (f.SelectIdx + 1) % len(f.Options)
				}
			case FormFieldMultiline:
				w := f.mlWrapW
				if w < 4 {
					w = max(4, f.rect.W-2)
				}
				vlines, _, _ := wrapComposerVisualLines(f.mlRunes, f.mlCursor, w)
				// Click on scrollbar column scrolls proportionally.
				if f.mlHasSB && mx >= f.rect.X+f.rect.W-1 && f.rect.H > 0 {
					maxScroll := max(0, len(vlines)-max(1, f.mlViewH))
					if f.rect.H == 1 {
						f.mlScroll = 0
					} else {
						rel := max(0, min(f.rect.H-1, my-f.rect.Y))
						f.mlScroll = (rel * maxScroll) / (f.rect.H - 1)
					}
					f.mlScrollManual = true
					return true
				}
				targetRow := max(0, min(len(vlines)-1, f.mlScroll+(my-f.rect.Y)))
				targetCol := max(0, mx-(f.rect.X+1))
				tl := vlines[targetRow]
				bestRune := tl.endRune
				if targetRow+1 < len(vlines) && tl.endRune == vlines[targetRow+1].startRune && len(tl.clusters) > 0 {
					bestRune = tl.clusters[len(tl.clusters)-1].startRune
				}
				for _, cl := range tl.clusters {
					if targetCol <= cl.colStart || targetCol < cl.colStart+cl.width {
						bestRune = cl.startRune
						break
					}
				}
				f.mlCursor = snapGraphemeBoundary(f.mlRunes, bestRune)
				f.mlDesiredCol = -1
			}
			return true
		}
	}
	return true
}

func (a *App) drawFormModal(screenW, screenH int) {
	fm := a.formModal
	if fm == nil || screenW < 20 || screenH < 10 {
		return
	}
	for i := range fm.Fields {
		fm.Fields[i].rect = core.Rect{}
	}
	for i := range fm.ExtraButtons {
		fm.ExtraButtons[i].rect = core.Rect{}
	}
	fm.submitRect = core.Rect{}
	fm.cancelRect = core.Rect{}
	w := min(78, max(40, screenW-10))
	if fm.Wide {
		w = min(108, max(44, screenW-4))
	}
	if w > screenW-2 {
		w = max(18, screenW-2)
	}
	if w > screenW {
		w = screenW
	}
	subtitle := fm.Subtitle
	if fm.SubtitleFn != nil {
		subtitle = fm.SubtitleFn(fm)
	}
	// Calculate height from fixed fields first, then allocate rows to multiline fields
	// so trailing controls (e.g. Draft / Amend toggles) are never clipped on small screens.
	fixedH := 0
	if subtitle != "" {
		fixedH++
	}
	multiCount := 0
	for _, f := range fm.Fields {
		if f.Kind == FormFieldMultiline {
			multiCount++
			fixedH += 2 // label + spacing row
		} else {
			fixedH += 2
		}
	}
	if fm.errMsg != "" {
		fixedH++
	}
	multiRows := 5
	if multiCount > 0 {
		availForMulti := screenH - 2 - (fixedH + 5)
		if fm.FillHeight {
			if screenH >= 12 {
				availForMulti = screenH - 6 - (fixedH + 5)
			}
			multiRows = max(5, availForMulti/multiCount)
		} else if per := availForMulti / multiCount; per < multiRows {
			multiRows = max(2, per)
		}
	}
	bodyH := fixedH + multiCount*multiRows
	h := min(screenH-2, max(10, bodyH+5))
	x := max(0, (screenW-w)/2)
	y := max(0, (screenH-h)/3)
	if fm.FillHeight {
		y = max(1, (screenH-h)/2)
	}
	r := core.Rect{X: x, Y: y, W: w, H: h}
	fm.rect = r

	a.fill(r, a.styles.Raised)
	inner := a.drawPaneFrame(r, fm.Title, "Ctrl+S · Esc", a.styles.Muted, true, 0)

	iy := inner.Y
	ix := inner.X + 1
	iw := max(4, inner.W-2)
	maxY := inner.Y + inner.H - 2

	if subtitle != "" && iy < maxY {
		a.put(ix, iy, iw, a.fit(subtitle, iw), a.styles.Surface.Foreground(a.palette.Muted))
		iy++
	}

	curX, curY := -1, -1
	if multiCount == 0 {
		count := max(1, (maxY-iy)/2)
		fm.firstField = max(0, min(fm.firstField, len(fm.Fields)-count))
		fm.firstField = max(0, min(fm.FocusIdx, max(fm.firstField, fm.FocusIdx-count+1)))
	}
	for i := fm.firstField; i < len(fm.Fields); i++ {
		if iy >= maxY {
			break
		}
		f := &fm.Fields[i]
		focused := i == fm.FocusIdx
		lblSt := a.styles.Surface.Foreground(a.palette.Muted)
		if focused {
			lblSt = a.styles.Surface.Foreground(a.palette.Accent).Bold(true)
		}
		lbl := f.Label
		if f.Required {
			lbl += " *"
		}

		if f.picker {
			if f.loading {
				lbl += " (loading…)"
			} else if f.Kind == FormFieldText && len(f.Options) <= 1 {
				lbl += " (enter ID or use default)"
			}
			a.put(ix, iy, iw, a.fit(a.cleanASCII(lbl), iw), lblSt)
			if iy+1 >= maxY {
				break
			}
			f.rect = core.Rect{X: ix, Y: iy, W: iw, H: 2}
			iy++
			st := a.styles.Base
			if focused {
				st = a.styles.Selection
			}
			a.fill(core.Rect{X: ix, Y: iy, W: iw, H: 1}, st)
			if f.Kind == FormFieldText {
				cx := f.input.Render(a, ix+1, iy, max(1, iw-5), st, st.Foreground(a.palette.Muted), f.Placeholder, false)
				if focused {
					curX, curY = cx, iy
				}
			} else {
				a.put(ix+1, iy, iw-4, a.fit(f.TextValue(), iw-4), st)
			}
			a.put(ix+iw-2, iy, 1, a.caretDown(), st.Foreground(a.palette.Accent))
			iy++
			continue
		}
		switch f.Kind {
		case FormFieldText:
			a.put(ix, iy, iw, a.fit(lbl, iw), lblSt)
			iy++
			if iy >= maxY {
				break
			}
			fieldR := core.Rect{X: ix, Y: iy, W: iw, H: 1}
			f.rect = fieldR
			boxSt := a.styles.Base
			if focused {
				boxSt = a.styles.Raised
			}
			a.fill(fieldR, boxSt)
			cx := f.input.Render(a, ix+1, iy, max(1, iw-2), boxSt, boxSt.Foreground(a.palette.Disabled), f.Placeholder, false)
			if focused {
				curX, curY = cx, iy
			}
			iy++
		case FormFieldMultiline:
			hdr := lbl + " (Enter newline · Ctrl+S submit)"
			if fm.FillHeight && len(fm.Fields) == 1 {
				hdr = lbl + " (Enter newline · Tab indent · Ctrl+S save)"
			}
			a.put(ix, iy, iw, a.fit(hdr, iw), lblSt)
			iy++
			avail := min(multiRows, maxY-iy)
			if avail < 1 {
				break
			}
			fieldR := core.Rect{X: ix, Y: iy, W: iw, H: avail}
			f.rect = fieldR
			f.mlViewH = avail
			boxSt := a.styles.Base
			if focused {
				boxSt = a.styles.Raised
			}
			a.fill(fieldR, boxSt)
			bodyW := max(4, iw-2)
			vlines, curRow, curCol := wrapComposerVisualLines(f.mlRunes, f.mlCursor, bodyW)
			hasSB := len(vlines) > avail && iw > 10
			if hasSB {
				bodyW = max(4, iw-3)
				vlines, curRow, curCol = wrapComposerVisualLines(f.mlRunes, f.mlCursor, bodyW)
			}
			f.mlWrapW = bodyW
			f.mlHasSB = hasSB
			maxScroll := max(0, len(vlines)-avail)
			if !f.mlScrollManual {
				f.mlScroll = max(curRow-avail+1, min(f.mlScroll, curRow))
			}
			f.mlScroll = max(0, min(maxScroll, f.mlScroll))
			if len(f.mlRunes) == 0 && f.Placeholder != "" {
				a.put(ix+1, iy, bodyW, a.fit(f.Placeholder, bodyW), boxSt.Foreground(a.palette.Disabled))
				if focused {
					curX, curY = ix+1, iy
				}
			} else {
				for row := 0; row < avail && f.mlScroll+row < len(vlines); row++ {
					li := f.mlScroll + row
					a.put(ix+1, iy+row, bodyW, vlines[li].text, boxSt)
				}
				if focused && curRow >= f.mlScroll && curRow < f.mlScroll+avail {
					curX = min(ix+iw-1, ix+1+min(bodyW, curCol))
					curY = iy + curRow - f.mlScroll
				}
			}
			if hasSB {
				a.drawScrollbar(ix+iw-1, iy, avail, len(vlines), f.mlScroll, avail)
			}
			iy += avail + 1
		case FormFieldToggle:
			box := "[ ]"
			if f.BoolVal {
				box = "[x]"
			}
			rowR := core.Rect{X: ix, Y: iy, W: iw, H: 1}
			f.rect = rowR
			st := a.styles.Surface
			if focused {
				st = a.styles.Selection.Bold(true)
				a.fill(rowR, st)
			}
			a.put(ix+1, iy, max(1, iw-2), a.fit(box+" "+f.Label, max(1, iw-2)), st)
			iy += 2
		case FormFieldSelect:
			a.put(ix, iy, iw, a.fit(lbl, iw), lblSt)
			iy++
			if iy >= maxY {
				break
			}
			rowR := core.Rect{X: ix, Y: iy, W: iw, H: 1}
			f.rect = rowR
			a.fill(rowR, a.styles.Base)
			px := ix + 1
			// Long model IDs and effort lists must keep the selection visible.
			total := 0
			for _, opt := range f.Options {
				total += displayWidth(opt) + 3
			}
			if total > iw && f.SelectIdx >= 0 && f.SelectIdx < len(f.Options) {
				selected := fmt.Sprintf("< %s  %d/%d >", a.fit(f.Options[f.SelectIdx], max(1, iw-13)), f.SelectIdx+1, len(f.Options))
				a.put(px, iy, iw-1, a.fit(selected, iw-1), a.styles.Selection.Bold(focused))
				iy++
				continue
			}
			for oi, opt := range f.Options {
				st := a.styles.Base.Foreground(a.palette.Muted)
				if oi == f.SelectIdx {
					if focused {
						st = a.styles.AccentPill
					} else {
						st = a.styles.Selection.Bold(true)
					}
				}
				olbl := " " + opt + " "
				if px+displayWidth(olbl) > ix+iw {
					break
				}
				px += a.drawPill(px, iy, olbl, st) + 1
			}
			iy++
		}
	}

	if fm.errMsg != "" && r.Y+r.H-3 > r.Y {
		a.put(ix, r.Y+r.H-3, iw, a.fit(a.warnGlyph()+" "+fm.errMsg, iw), a.styles.Danger)
	}

	// Footer row with clickable Submit / Cancel buttons and shortcut hint
	btnY := r.Y + r.H - 2
	maxBtnX := r.X + r.W - 2
	subLbl := " " + fm.SubmitLabel + " (Ctrl+S) "
	if ix+displayWidth(subLbl) > maxBtnX {
		subLbl = " " + fm.SubmitLabel + " "
	}
	subLbl = a.fit(subLbl, max(1, maxBtnX-ix))
	sw := a.drawPill(ix, btnY, subLbl, a.styles.AccentPill)
	fm.submitRect = core.Rect{X: ix, Y: btnY, W: sw, H: 1}
	btnX := ix + sw + 2
	for i := range fm.ExtraButtons {
		eb := &fm.ExtraButtons[i]
		ebLbl := a.fit(eb.Label, max(1, maxBtnX-btnX))
		if btnX >= maxBtnX || displayWidth(ebLbl) <= 0 {
			continue
		}
		ew := a.drawPill(btnX, btnY, ebLbl, eb.Style)
		eb.rect = core.Rect{X: btnX, Y: btnY, W: ew, H: 1}
		btnX += ew + 1
	}
	cxBtn := btnX
	if len(fm.ExtraButtons) > 0 {
		cxBtn = btnX + 1
	}
	canLbl := " Cancel (Esc) "
	if cxBtn+displayWidth(canLbl) > maxBtnX {
		canLbl = " Cancel "
	}
	cw := 0
	if cxBtn < maxBtnX {
		canLbl = a.fit(canLbl, maxBtnX-cxBtn)
		cw = a.drawPill(cxBtn, btnY, canLbl, a.styles.Raised.Foreground(a.palette.Muted))
		fm.cancelRect = core.Rect{X: cxBtn, Y: btnY, W: cw, H: 1}
	}
	if hintX := cxBtn + cw + 2; hintX < maxBtnX {
		hintText := fm.Hint
		if hintText == "" {
			hintText = "Tab next · Shift+Tab prev · Ctrl+S submit"
		}
		hint := a.cleanASCII(hintText)
		if displayWidth(hint) > maxBtnX-hintX {
			if fm.Hint == "" {
				hint = a.cleanASCII("Tab next · Shift+Tab prev")
			} else {
				hint = a.fit(hint, maxBtnX-hintX)
			}
		}
		if displayWidth(hint) <= maxBtnX-hintX {
			a.put(hintX, btnY, maxBtnX-hintX, hint, a.styles.Surface.Foreground(a.palette.Disabled))
		}
	}

	if curX >= 0 && curY >= 0 && a.screen != nil {
		a.screen.ShowCursor(curX, curY)
	}
}

// ---------------------------------------------------------------------------
// Shared Git Workbench Async Operations & Form Modal Factories
// ---------------------------------------------------------------------------

// runCheckoutOpAsync runs an operation that may change HEAD or the working tree
// inside BeginCheckoutOp, refreshes the review & invalidates PR/history caches.
func (a *App) runCheckoutOpAsync(ws *core.Workspace, fallbackBranch, label string, op func(ctx context.Context) error, onDone func(error)) {
	if ws == nil {
		return
	}
	root := ws.Root
	finish, err := a.mgr.BeginCheckoutOp(root)
	if err != nil {
		a.Toast(err.Error())
		return
	}
	a.Toast(label + "…")
	a.spawnBG(func(bgCtx context.Context) {
		ctx, cancel := context.WithTimeout(bgCtx, 30*time.Second)
		defer cancel()
		opErr := finish(ctx, fallbackBranch, op)
		// If a checkout/merge/stash operation failed after mutating the worktree
		// (e.g. merge conflicts while HEAD did not move), refresh the diff view
		// so conflicted files appear immediately.
		if opErr != nil && ws.Review != nil {
			_ = ws.Review.RefreshFromGit(ctx)
		}
		if bgCtx.Err() != nil {
			return
		}
		a.Post(func() {
			a.invalidatePRDetails(root)
			a.invalidateHistoryState(root)
			if onDone != nil {
				onDone(opErr)
			}
		})
	})
}

func (a *App) openCommitModal(ws *core.Workspace) {
	if ws == nil {
		return
	}
	st := ws.Review.GitStatus()
	stagedCount := 0
	for _, f := range st.Files {
		if f.Staged() {
			stagedCount++
		}
	}
	sub := fmt.Sprintf("Branch: %s · %d staged file(s)", fallback(a.mgr.WorkspaceBranch(ws), "detached"), stagedCount)
	a.openFormModal(&FormModal{
		Title:       "Git Commit",
		Subtitle:    sub,
		SubmitLabel: "Commit",
		Fields: []FormField{
			newTextField("subject", "Commit Summary", "feat: describe your change…", "", true),
			newMultilineField("body", "Extended Description (optional)", "Optional detailed commit body…", "", false),
			newToggleField("amend", "Amend previous commit", false),
		},
		OnSubmit: func(vals map[string]string, bools map[string]bool) error {
			msg := strings.TrimSpace(vals["subject"])
			if body := strings.TrimSpace(vals["body"]); body != "" {
				msg += "\n\n" + body
			}
			amend := bools["amend"]
			root := ws.Root
			backend := a.mgr.Backend()
			a.runCheckoutOpAsync(ws, "", "Committing", func(ctx context.Context) error {
				return backend.GitCommit(ctx, root, msg, amend)
			}, func(err error) {
				if err != nil {
					a.ToastError("Commit failed: " + err.Error())
					return
				}
				if amend {
					a.ToastSuccess("Amended commit")
				} else {
					a.ToastSuccess("Committed staged changes")
				}
			})
			return nil
		},
	})
}

func (a *App) runGitSyncOp(ws *core.Workspace, kind string) {
	if ws == nil {
		return
	}
	root := ws.Root
	backend := a.mgr.Backend()
	switch kind {
	case "fetch":
		a.Toast("Fetching from remote…")
		a.spawnBG(func(bgCtx context.Context) {
			ctx, cancel := context.WithTimeout(bgCtx, 30*time.Second)
			defer cancel()
			_, err := backend.GitFetch(ctx, root)
			if err == nil {
				_ = ws.Review.RefreshFromGit(ctx)
			}
			if bgCtx.Err() != nil {
				return
			}
			a.Post(func() {
				a.invalidateHistoryState(root)
				if err != nil {
					a.ToastError("Fetch failed: " + err.Error())
				} else {
					a.ToastSuccess("Fetched remote refs")
				}
			})
		})
	case "pull":
		a.runCheckoutOpAsync(ws, "", "Pulling (--ff-only)", func(ctx context.Context) error {
			_, err := backend.GitPull(ctx, root)
			return err
		}, func(err error) {
			if err != nil {
				a.ToastError("Pull failed: " + err.Error())
			} else {
				a.ToastSuccess("Pulled latest changes")
			}
		})
	case "push":
		if ws.Review.Reloading() {
			a.Toast("Branch switch in progress — wait before pushing")
			return
		}
		if a.gitPushing != nil && a.gitPushing[root] {
			a.Toast("A git push is already running for this checkout")
			return
		}
		st := ws.Review.GitStatus()
		setUpstream := st.Upstream == ""
		target := fallback(st.Upstream, "remote (set upstream)")
		detail := fmt.Sprintf("Run `git push` to %s for branch %s", target, fallback(a.mgr.WorkspaceBranch(ws), "HEAD"))
		if setUpstream {
			detail = fmt.Sprintf("Run `git push -u <remote> HEAD` for branch %s", fallback(a.mgr.WorkspaceBranch(ws), "HEAD"))
		}
		a.openConfirmModal("Push to Remote?", detail, "Push now", func() {
			if a.gitPushing != nil && a.gitPushing[root] {
				a.Toast("A git push is already running for this checkout")
				return
			}
			if a.gitPushing == nil {
				a.gitPushing = map[string]bool{}
			}
			a.gitPushing[root] = true
			a.Toast("Pushing to remote…")
			a.spawnBG(func(bgCtx context.Context) {
				ctx, cancel := context.WithTimeout(bgCtx, 30*time.Second)
				defer cancel()
				_, err := backend.GitPush(ctx, root, setUpstream)
				if err == nil {
					_ = ws.Review.RefreshFromGit(ctx)
				}
				if bgCtx.Err() != nil {
					return
				}
				a.Post(func() {
					delete(a.gitPushing, root)
					a.invalidateHistoryState(root)
					if err != nil {
						a.ToastError("Push failed: " + err.Error())
					} else if setUpstream {
						a.ToastSuccess("Pushed & set upstream tracking")
					} else {
						a.ToastSuccess("Pushed to " + fallback(st.Upstream, "remote"))
					}
				})
			})
		})
	}
}

func (a *App) openCreateBranchModal(ws *core.Workspace, fromRef string) {
	if ws == nil {
		return
	}
	sub := "From HEAD"
	if fromRef != "" {
		sub = "From " + fromRef
	}
	a.openFormModal(&FormModal{
		Title:       "Create Branch",
		Subtitle:    sub,
		SubmitLabel: "Create",
		Fields: []FormField{
			newTextField("name", "Branch Name", "feat/my-branch…", "", true),
			newToggleField("switch", "Switch to new branch immediately", true),
		},
		OnSubmit: func(vals map[string]string, bools map[string]bool) error {
			name := strings.TrimSpace(vals["name"])
			switchTo := bools["switch"]
			root := ws.Root
			backend := a.mgr.Backend()
			track := switchTo && strings.HasPrefix(fromRef, "refs/remotes/")
			if switchTo {
				a.runCheckoutOpAsync(ws, name, "Creating & switching to "+name, func(ctx context.Context) error {
					return backend.GitCreateBranch(ctx, root, name, fromRef, true, track)
				}, func(err error) {
					if err != nil {
						a.ToastError("Create branch failed: " + err.Error())
					} else {
						a.ToastSuccess("Switched to new branch " + name)
					}
				})
				return nil
			}
			a.spawnBG(func(bgCtx context.Context) {
				ctx, cancel := context.WithTimeout(bgCtx, 15*time.Second)
				defer cancel()
				err := backend.GitCreateBranch(ctx, root, name, fromRef, false, false)
				if bgCtx.Err() != nil {
					return
				}
				a.Post(func() {
					a.invalidateHistoryState(root)
					if err != nil {
						a.ToastError("Create branch failed: " + err.Error())
					} else {
						a.ToastSuccess("Created branch " + name)
					}
				})
			})
			return nil
		},
	})
}

func (a *App) openRenameBranchModal(ws *core.Workspace, oldName string) {
	if ws == nil || oldName == "" {
		return
	}
	a.openFormModal(&FormModal{
		Title:       "Rename Branch",
		Subtitle:    "Current name: " + oldName,
		SubmitLabel: "Rename",
		Fields: []FormField{
			newTextField("name", "New Branch Name", oldName, oldName, true),
		},
		OnSubmit: func(vals map[string]string, _ map[string]bool) error {
			newName := strings.TrimSpace(vals["name"])
			if newName == oldName {
				return nil
			}
			root := ws.Root
			backend := a.mgr.Backend()
			a.runCheckoutOpAsync(ws, "", "Renaming branch", func(ctx context.Context) error {
				return backend.GitRenameBranch(ctx, root, oldName, newName)
			}, func(err error) {
				if err != nil {
					a.ToastError("Rename failed: " + err.Error())
				} else {
					a.ToastSuccess("Renamed " + oldName + " -> " + newName)
				}
			})
			return nil
		},
	})
}

func (a *App) openStashPushModal(ws *core.Workspace) {
	if ws == nil {
		return
	}
	a.openFormModal(&FormModal{
		Title:       "Git Stash Push",
		Subtitle:    "Save tracked local changes onto the stash stack",
		SubmitLabel: "Stash",
		Fields: []FormField{
			newTextField("message", "Message (optional)", "WIP description…", "", false),
		},
		OnSubmit: func(vals map[string]string, _ map[string]bool) error {
			msg := strings.TrimSpace(vals["message"])
			root := ws.Root
			backend := a.mgr.Backend()
			a.runCheckoutOpAsync(ws, "", "Stashing changes", func(ctx context.Context) error {
				return backend.GitStashPush(ctx, root, msg)
			}, func(err error) {
				if err != nil {
					a.ToastError("Stash failed: " + err.Error())
				} else {
					a.ToastSuccess("Saved changes to stash")
				}
			})
			return nil
		},
	})
}

func (a *App) openCreatePRModal(ws *core.Workspace) {
	if ws == nil {
		return
	}
	branch := fallback(a.mgr.WorkspaceBranch(ws), "current branch")
	a.openFormModal(&FormModal{
		Title:       "Create Pull Request",
		Subtitle:    "Head branch: " + branch,
		SubmitLabel: "Create PR",
		Fields: []FormField{
			newTextField("title", "Title", "feat: summarize changes…", "", true),
			newTextField("base", "Base Branch (optional)", "default repository branch (e.g. main)", "", false),
			newMultilineField("body", "Description", "Explain what changed and why…", "", false),
			newToggleField("draft", "Create as Draft PR", false),
		},
		OnSubmit: func(vals map[string]string, bools map[string]bool) error {
			opts := gitservice.CreatePROptions{
				Title: strings.TrimSpace(vals["title"]),
				Base:  strings.TrimSpace(vals["base"]),
				Body:  vals["body"],
				Draft: bools["draft"],
			}
			root := ws.Root
			backend := a.mgr.Backend()
			a.Toast("Creating pull request…")
			a.spawnBG(func(bgCtx context.Context) {
				ctx, cancel := context.WithTimeout(bgCtx, ghTimeout)
				defer cancel()
				out, err := backend.GitCreatePullRequest(ctx, root, opts)
				if bgCtx.Err() != nil {
					return
				}
				a.Post(func() {
					if err != nil {
						a.ToastError("Create PR failed: " + err.Error())
						return
					}
					a.invalidateAllPRState(root)
					if out != "" {
						a.ToastSuccess("Created PR: " + out)
					} else {
						a.ToastSuccess("Created pull request")
					}
				})
			})
			return nil
		},
	})
}

func (a *App) openMergePRModal(ws *core.Workspace, pr *gitservice.PullRequest) {
	if ws == nil || pr == nil {
		return
	}
	if !strings.EqualFold(pr.State, "OPEN") {
		a.Toast("Only open pull requests can be merged")
		return
	}
	a.openFormModal(&FormModal{
		Title:       fmt.Sprintf("Merge Pull Request #%d", pr.Number),
		Subtitle:    fmt.Sprintf("%s (%s -> %s)", pr.Title, pr.HeadRef, pr.BaseRef),
		SubmitLabel: "Merge PR",
		Fields: []FormField{
			newSelectField("method", "Merge Strategy", []string{"squash", "merge", "rebase"}, 0),
			newToggleField("delete", "Delete branch after merge (remote & local if checked out)", false),
		},
		OnSubmit: func(vals map[string]string, bools map[string]bool) error {
			method := gitservice.PRMergeMethod(vals["method"])
			delBranch := bools["delete"]
			num := pr.Number
			root := ws.Root
			backend := a.mgr.Backend()
			if delBranch {
				a.runCheckoutOpAsync(ws, "", fmt.Sprintf("Merging PR #%d (%s)", num, method), func(ctx context.Context) error {
					return backend.GitMergePullRequest(ctx, root, num, method, true)
				}, func(err error) {
					if err != nil {
						a.ToastError("Merge PR failed: " + err.Error())
						return
					}
					a.invalidateAllPRState(root)
					a.ToastSuccess(fmt.Sprintf("Merged PR #%d", num))
				})
				return nil
			}
			a.Toast(fmt.Sprintf("Merging PR #%d (%s)…", num, method))
			a.spawnBG(func(bgCtx context.Context) {
				ctx, cancel := context.WithTimeout(bgCtx, ghTimeout)
				defer cancel()
				err := backend.GitMergePullRequest(ctx, root, num, method, false)
				if bgCtx.Err() != nil {
					return
				}
				a.Post(func() {
					if err != nil {
						a.ToastError("Merge PR failed: " + err.Error())
						return
					}
					a.invalidateAllPRState(root)
					a.invalidateHistoryState(root)
					a.ToastSuccess(fmt.Sprintf("Merged PR #%d", num))
				})
			})
			return nil
		},
	})
}

func (a *App) openReviewPRModal(ws *core.Workspace, pr *gitservice.PullRequest) {
	if ws == nil || pr == nil {
		return
	}
	a.openFormModal(&FormModal{
		Title:       fmt.Sprintf("Review PR #%d", pr.Number),
		Subtitle:    pr.Title,
		SubmitLabel: "Submit Review",
		Fields: []FormField{
			newSelectField("action", "Decision", []string{"approve", "comment", "request-changes"}, 0),
			newMultilineField("body", "Review Comment (required for comment / request-changes)", "Write your review feedback…", "", false),
		},
		OnSubmit: func(vals map[string]string, _ map[string]bool) error {
			action := gitservice.PRReviewAction(vals["action"])
			body := vals["body"]
			if (action == gitservice.PRReviewComment || action == gitservice.PRReviewRequestChanges) && strings.TrimSpace(body) == "" {
				return fmt.Errorf("%s requires a review comment", action)
			}
			num := pr.Number
			root := ws.Root
			backend := a.mgr.Backend()
			a.Toast(fmt.Sprintf("Submitting review on PR #%d…", num))
			a.spawnBG(func(bgCtx context.Context) {
				ctx, cancel := context.WithTimeout(bgCtx, ghTimeout)
				defer cancel()
				err := backend.GitReviewPullRequest(ctx, root, num, action, body)
				if bgCtx.Err() != nil {
					return
				}
				a.Post(func() {
					if err != nil {
						a.ToastError("Review failed: " + err.Error())
						return
					}
					a.invalidatePRDetails(root)
					a.ToastSuccess(fmt.Sprintf("Submitted %s review on PR #%d", action, num))
				})
			})
			return nil
		},
	})
}

func (a *App) openCommentPRModal(ws *core.Workspace, pr *gitservice.PullRequest) {
	if ws == nil || pr == nil {
		return
	}
	a.openFormModal(&FormModal{
		Title:       fmt.Sprintf("Comment on PR #%d", pr.Number),
		Subtitle:    pr.Title,
		SubmitLabel: "Post Comment",
		Fields: []FormField{
			newMultilineField("body", "Comment", "Write a comment (Markdown supported)…", "", true),
		},
		OnSubmit: func(vals map[string]string, _ map[string]bool) error {
			body := vals["body"]
			num := pr.Number
			root := ws.Root
			backend := a.mgr.Backend()
			a.Toast(fmt.Sprintf("Posting comment on PR #%d…", num))
			a.spawnBG(func(bgCtx context.Context) {
				ctx, cancel := context.WithTimeout(bgCtx, ghTimeout)
				defer cancel()
				err := backend.GitCommentPullRequest(ctx, root, num, body)
				if bgCtx.Err() != nil {
					return
				}
				a.Post(func() {
					if err != nil {
						a.ToastError("Comment failed: " + err.Error())
						return
					}
					a.invalidatePRDetails(root)
					a.ToastSuccess(fmt.Sprintf("Commented on PR #%d", num))
				})
			})
			return nil
		},
	})
}

func (a *App) openCreateIssueModal(ws *core.Workspace) {
	if ws == nil {
		return
	}
	a.openFormModal(&FormModal{
		Title:       "Create Issue",
		Subtitle:    ws.Root,
		SubmitLabel: "Create Issue",
		Fields: []FormField{
			newTextField("title", "Title", "Short summary of the bug or feature…", "", true),
			newTextField("labels", "Labels (comma-separated, optional)", "bug, enhancement", "", false),
			newMultilineField("body", "Description", "Steps to reproduce or expected behavior…", "", false),
		},
		OnSubmit: func(vals map[string]string, _ map[string]bool) error {
			var labels []string
			for _, raw := range strings.Split(vals["labels"], ",") {
				if l := strings.TrimSpace(raw); l != "" {
					labels = append(labels, l)
				}
			}
			opts := gitservice.CreateIssueOptions{
				Title:  strings.TrimSpace(vals["title"]),
				Body:   vals["body"],
				Labels: labels,
			}
			root := ws.Root
			backend := a.mgr.Backend()
			a.Toast("Creating issue…")
			a.spawnBG(func(bgCtx context.Context) {
				ctx, cancel := context.WithTimeout(bgCtx, ghTimeout)
				defer cancel()
				out, err := backend.GitCreateIssue(ctx, root, opts)
				if bgCtx.Err() != nil {
					return
				}
				a.Post(func() {
					if err != nil {
						a.ToastError("Create issue failed: " + err.Error())
						return
					}
					a.invalidateAllIssueState(root)
					if out != "" {
						a.ToastSuccess("Created issue: " + out)
					} else {
						a.ToastSuccess("Created issue")
					}
				})
			})
			return nil
		},
	})
}

func (a *App) openCommentIssueModal(ws *core.Workspace, issue *gitservice.Issue) {
	if ws == nil || issue == nil {
		return
	}
	a.openFormModal(&FormModal{
		Title:       fmt.Sprintf("Comment on Issue #%d", issue.Number),
		Subtitle:    issue.Title,
		SubmitLabel: "Post Comment",
		Fields: []FormField{
			newMultilineField("body", "Comment", "Write a comment (Markdown supported)…", "", true),
		},
		OnSubmit: func(vals map[string]string, _ map[string]bool) error {
			body := vals["body"]
			num := issue.Number
			root := ws.Root
			backend := a.mgr.Backend()
			a.Toast(fmt.Sprintf("Posting comment on issue #%d…", num))
			a.spawnBG(func(bgCtx context.Context) {
				ctx, cancel := context.WithTimeout(bgCtx, ghTimeout)
				defer cancel()
				err := backend.GitCommentIssue(ctx, root, num, body)
				if bgCtx.Err() != nil {
					return
				}
				a.Post(func() {
					if err != nil {
						a.ToastError("Comment failed: " + err.Error())
						return
					}
					a.invalidateIssueDetails(root)
					a.ToastSuccess(fmt.Sprintf("Commented on issue #%d", num))
				})
			})
			return nil
		},
	})
}

// prefillAgentComposer focuses the workspace's Agent pane and populates its
// composer input so the user can review/edit and press Enter to dispatch.
func (a *App) prefillAgentComposer(text, toastMsg string) {
	p := a.focusKind(core.PaneAgent)
	if p == nil {
		a.Toast("No Agent pane available in this workspace")
		return
	}
	av := a.agentView(p.ID)
	av.recordUndo(editKindOther)
	av.input = []rune(text)
	av.cursor = len(av.input)
	av.desiredCol = -1
	av.inputScrollManual = false
	a.focus = FocusAgentInput
	if toastMsg != "" {
		a.ToastSuccess(toastMsg)
	}
}
