package main

import tea "charm.land/bubbletea/v2"

type workbenchLayoutSaved struct {
	layout workbenchLayout
	err    error
}

func (m settingsModel) updateWorkbenchLayout(msg tea.Msg) (tea.Model, tea.Cmd) {
	if v, ok := msg.(tea.WindowSizeMsg); ok {
		m.width, m.height = v.Width, v.Height
		return m, nil
	}
	if m.layoutSaving {
		return m, nil
	}
	// Copy the picker because settingsModel is updated by value.
	p := *m.layoutPicker
	var layout workbenchLayout
	var accepted, closed bool
	switch v := msg.(type) {
	case tea.KeyPressMsg:
		layout, accepted, closed = p.key(v.String())
	case tea.MouseMotionMsg:
		p.hover = p.page(m.width, m.height).uiPageState.target(v.X, v.Y)
	case tea.MouseClickMsg:
		if v.Button == tea.MouseLeft {
			id := p.page(m.width, m.height).uiPageState.target(v.X, v.Y)
			if workbenchLayoutTarget(id) {
				layout, accepted, closed = p.click(id)
			}
		}
	}
	m.layoutPicker = &p
	if closed && !accepted {
		m.layoutPicker = nil
		return m, nil
	}
	if !accepted {
		return m, nil
	}
	m.layoutSaving = true
	m.notice = ""
	return m, func() tea.Msg {
		root, e := bridgeHome()
		if e == nil {
			e = writeWorkbenchLayout(root, layout)
		}
		return workbenchLayoutSaved{layout, e}
	}
}
