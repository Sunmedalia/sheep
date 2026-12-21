package tui

import "strings"

// Keep the form, including cursor positions and typed values, while the
// searchable list owns input. A catalog can arrive while this list is open.
func (a *App) pickFormOption(fm *FormModal, f *FormField) {
	menu := &Modal{Title: f.Label, Filterable: f.Kind == FormFieldText || len(f.Options) > 8, Placeholder: "Search options", Hint: "Enter select   Esc back", mouseSelect: true, formOwner: fm, formFieldKey: f.Key}
	a.formModal = nil
	a.openModal(menu)
	a.fillFormOptions(menu, f)
}

func (a *App) fillFormOptions(menu *Modal, f *FormField) {
	fm := menu.formOwner
	menu.Items = nil
	menu.Selected = 0
	menu.Hint = "Enter select   Esc back"
	if f.loading {
		menu.Hint = "Loading models…   Esc back"
	}
	for i, value := range f.Options {
		label := value
		if label == "" {
			label = "CLI default"
		}
		active := f.TextValue() == value
		if active {
			menu.Selected = i
		}
		menu.Items = append(menu.Items, ModalItem{Label: label, Active: active, Action: func() {
			f.SelectIdx = i
			if f.Kind == FormFieldText {
				f.input.SetValueSelected(value)
			}
			a.formModal = fm
			if fm.onChange != nil {
				fm.onChange(f)
			}
		}})
	}
	if f.Kind == FormFieldText {
		menu.Placeholder = "Search models or enter a model ID"
		if !f.loading {
			menu.Hint = "Enter select or use unmatched ID   Esc back"
		}
		menu.OnSubmit = func(id string) {
			f.input.SetValueSelected(strings.TrimSpace(id))
			f.SelectIdx = 0
			a.formModal = fm
			if fm.onChange != nil {
				fm.onChange(f)
			}
		}
		menu.Items = append(menu.Items, ModalItem{Label: "Enter custom model ID…", Action: func() {
			if custom := strings.TrimSpace(menu.Input); custom != "" {
				f.input.SetValueSelected(custom)
				f.SelectIdx = 0
				a.formModal = fm
				if fm.onChange != nil {
					fm.onChange(f)
				}
				return
			}
			f.input.SetValueSelected(f.TextValue())
			a.formModal = fm
		}})
	}
	if menu.Input != "" {
		menu.Selected = 0
	}
	menu.refilter()
}
