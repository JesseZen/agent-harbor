package main

import (
	"fmt"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
)

type profileReviewState struct {
	Session     session
	Environment profileClientEnvironment
}

type appProfilesLoaded struct {
	profiles []profile
	selected profile
	err      error
}

func (m harborModel) loadProfiles() tea.Cmd {
	return func() tea.Msg {
		p, err := m.service.EnsureProfiles()
		if err != nil {
			return appProfilesLoaded{err: err}
		}
		all, err := m.service.Profiles()
		return appProfilesLoaded{profiles: all, selected: p, err: err}
	}
}
func (m harborModel) activeProfileLabel() string {
	if m.activeProfile == nil {
		return "Choose Profile"
	}
	return m.profileDisplayLabel(m.activeProfile)
}
func (m harborModel) canReviewProfile(s session) bool {
	if s.CLI == claudeClient {
		_, legacy := legacyClaudeProfile(s, m.profiles)
		return legacy
	}
	return s.Profile == nil
}

func (m harborModel) profilePage() (uiPage, bool) {
	if !strings.HasPrefix(m.screen, "profile-") {
		return uiPage{}, false
	}
	if m.screen == "profile-bind" && m.profileReview != nil {
		r := m.profileReview
		original := r.Session.CodexHome
		originalLabel, homeLabel := "Recorded original client home", "Client home"
		if r.Session.CLI == claudeClient {
			originalLabel, homeLabel = "Recorded original Claude config", "Selected Claude config"
			if r.Session.ClaudeEnvironment != nil {
				original = r.Session.ClaudeEnvironment.ConfigDir
			} else if p, ok := legacyClaudeProfile(r.Session, m.profiles); ok {
				original = claudeConfigRoot(replaceEnvironment(nil, p.OriginalPaths))
			}
		}
		if original == "" {
			original = "Unknown — independently verify the original environment before binding"
		}
		body := fmt.Sprintf("Session: %s\n%s: %s\n\nSelected existing environment: %s\n%s: %s", r.Session.Name, originalLabel, original, r.Environment.ProfileName, homeLabel, r.Environment.Home)
		if r.Environment.SQLite != "" {
			body += "\nSQLite: " + r.Environment.SQLite
		}
		body += "\n\nConfirm this is the Conversation's original environment. Binding preserves history and credentials in their current location. External clients may share this environment.\n" + m.notice
		return secondaryDocument(m.width, m.height, "Review original environment", body, []uiAction{{ID: "profile:confirm-bind", Label: "Bind original environment", Key: "ctrl+y"}, {ID: "profile:esc", Label: "Cancel", Key: "esc"}}, m.uiFocus, m.scroll), true
	}
	if m.screen == "profile-new" || m.screen == "profile-rename" {
		title := "Create isolated Profile"
		if m.screen == "profile-rename" {
			title = "Rename Profile"
		}
		return secondaryDocument(m.width, m.height, title, textEntry(m.input, m.width, "Profile name")+"\n"+m.notice, []uiAction{{ID: "profile:enter", Label: "Save", Key: "enter", Primary: true}, {ID: "profile:esc", Label: "Cancel", Key: "esc"}}, m.uiFocus, m.scroll), true
	}
	if m.screen == "profile-default" {
		p := newUIPage(m.width, m.height)
		p.title("Profile Magpie default")
		p.PinnedTop = 1
		uiWrapRoleLines(&p, "For future sessions only; existing sessions keep their instance.", "muted")
		if m.height >= 12 {
			uiNarrowGroupBand(&p, "Magpie default", strconv.Itoa(len(m.profileInstances)+1))
		}
		footer := newUIPage(m.width, m.height)
		footer.shortcuts([]uiAction{
			{ID: "profile:enter", Label: "Save default", Key: "enter", Primary: true},
			{ID: "profile:esc", Label: "Cancel", Key: "esc"},
		}, m.uiFocus)
		footer.Hint = "↑↓/jk choose"
		barLines := len(footer.shortcutBar().Lines)
		noticePage := newUIPage(m.width, m.height)
		if m.notice != "" {
			uiWrapRoleLines(&noticePage, m.notice, "warn")
		}
		available := max(1, m.height-barLines)
		maxNotice := max(0, available-len(p.Lines)-1)
		if len(noticePage.Lines) > maxNotice {
			noticePage.Lines = noticePage.Lines[:maxNotice]
		}
		count := max(1, available-len(p.Lines)-len(noticePage.Lines))
		items := make([]uiListItem, len(m.profileInstances)+1)
		for i := range items {
			id, label := "", "Shared workspace default"
			if i > 0 {
				id, label = m.profileInstances[i-1].ID, m.profileInstances[i-1].Name+" · "+m.profileInstances[i-1].ID
			}
			selected := m.profileCursor < len(m.profiles) && id == m.profiles[m.profileCursor].DefaultInstanceID
			target := "profile-instance:" + id
			items[i] = uiListItem{
				ID:    target,
				Icon:  selectorMark(selected),
				Label: cleanUI(label),
				Row:   m.rowStyle(target, m.profileDefaultCursor == i, selected),
			}
		}
		p.list(uiListSpec{
			Items:         items,
			Height:        count,
			Cursor:        m.profileDefaultCursor,
			WindowStartFn: m.listWindowStart,
		})
		for _, ln := range noticePage.Lines {
			p.line(ln)
		}
		return p.dockFooter(footer.shortcutBar(), m.height, 0), true
	}

	p := newUIPage(m.width, m.height)
	p.line(paint(fg("brand"), "Harbor · Profiles"))
	p.PinnedTop = 1
	p.tabs("profiles", m.uiHover, m.uiFocus)
	current := "Choose Profile"
	if active, ok := m.profileForBinding(m.activeProfile); ok {
		current = "Isolated"
		if active.Kind == profileExisting {
			current = "Shared existing environment"
		}
	}
	uiReadOnlyKV(&p, "Current", current, 9)
	uiNarrowGroupBand(&p, "Profiles", strconv.Itoa(len(m.profiles)))
	actions := []uiAction{{ID: "profile:enter", Label: "Select", Key: "enter", Primary: true}, {ID: "profile:n", Label: "Create", Key: "n"}, {ID: "profile:r", Label: "Rename", Key: "r"}}
	if m.profileCursor < len(m.profiles) {
		if _, err := bindingOf(m.profiles[m.profileCursor], "codex"); err == nil {
			actions = append(actions, uiAction{ID: "profile:d", Label: "Magpie default", Key: "d"}, uiAction{ID: "profile:c", Label: "Codex defaults", Key: "c"})
		}
	}
	actions = append(actions, uiAction{ID: "profile:esc", Label: "Back", Key: "esc"})
	if s, ok := m.selected(); ok && !s.External && m.canReviewProfile(s.session) {
		actions = append(actions, uiAction{ID: "profile:b", Label: "Bind reviewed original environment", Key: "b"})
	}
	footer := newUIPage(m.width, m.height)
	footer.shortcuts(actions, m.uiFocus)
	footer.Hint = "↑↓/jk choose · " + tabHint
	barLines := len(footer.shortcutBar().Lines)
	noticePage := newUIPage(m.width, m.height)
	if m.notice != "" {
		uiWrapRoleLines(&noticePage, m.notice, "warn")
	}
	available := max(1, m.height-barLines)
	maxNotice := max(0, available-len(p.Lines)-1)
	if len(noticePage.Lines) > maxNotice {
		noticePage.Lines = noticePage.Lines[:maxNotice]
	}
	count := max(1, available-len(p.Lines)-len(noticePage.Lines))
	items := make([]uiListItem, len(m.profiles))
	for i, row := range m.profiles {
		label := row.Name
		if row.Kind == profileIsolated {
			label += " · isolated"
		} else if row.Name != "Existing environment" {
			label += " · existing"
		}
		id := "profile-row:" + row.ID
		selected := m.activeProfile != nil && row.ID == m.activeProfile.ProfileID
		items[i] = uiListItem{
			ID:    id,
			Icon:  selectorMark(selected),
			Label: cleanUI(label),
			Row:   m.rowStyle(id, i == m.profileCursor && !strings.HasPrefix(m.uiFocus, "nav:"), selected),
		}
	}
	p.list(uiListSpec{
		Items:         items,
		Height:        count,
		Cursor:        m.profileCursor,
		EmptyText:     "No Profiles recorded.",
		WindowStartFn: m.listWindowStart,
	})
	for _, ln := range noticePage.Lines {
		p.line(ln)
	}
	page := p.dockFooter(footer.shortcutBar(), m.height, 0)
	page.MaxScroll = p.MaxScroll
	return page, true
}
func (m harborModel) profilePageInput(msg tea.Msg) (tea.Model, tea.Cmd, bool) {
	if result, ok := msg.(appProfilesLoaded); ok {
		if result.err != nil {
			m.notice = result.err.Error()
			return m, nil, true
		}
		m.profiles = result.profiles
		if m.activeProfile == nil {
			b, err := primaryProfileBinding(result.selected)
			if err == nil {
				m.activeProfile = &b
				if b.Client == "codex" {
					m.accountProfile = &b
					m.accountSnapshot = nil
					if m.screen == "accounts" {
						cmd := m.beginAccountInspect()
						return m, cmd, true
					}
					m.accountGeneration++
				}
			}
		}
		if m.screen == "accounts" {
			cmd := m.syncClaudeAccountBinding()
			return m, cmd, true
		}
		return m, nil, true
	}
	if !strings.HasPrefix(m.screen, "profile-") {
		return m, nil, false
	}
	if _, ok := msg.(tea.WindowSizeMsg); ok {
		return m, nil, false
	}
	key, iskey := msg.(tea.KeyPressMsg)
	k := key.String()
	if mouse, ok := msg.(tea.MouseMsg); ok {
		event := toUIMouseEvent(mouse)
		if event.Kind == uiMouseWheel && (event.Button == tea.MouseWheelDown || event.Button == tea.MouseWheelUp) {
			delta := 1
			if event.Button == tea.MouseWheelUp {
				delta = -1
			}
			switch m.screen {
			case "profile-list":
				m.uiFocus = ""
				m.profileCursor = max(0, min(max(0, len(m.profiles)-1), m.profileCursor+delta))
				return m, nil, true
			case "profile-default":
				m.uiFocus = ""
				m.profileDefaultCursor = max(0, min(len(m.profileInstances), m.profileDefaultCursor+delta))
				return m, nil, true
			case "profile-bind", "profile-new", "profile-rename":
				page, _ := m.profilePage()
				m.scroll = clampScroll(m.scroll, delta, page.MaxScroll)
				return m, nil, true
			}
		}
		if event.Kind == uiMouseMotion {
			page, _ := m.profilePage()
			m.uiHover = strings.TrimPrefix(page.target(event.X, event.Y), "nav:")
			return m, nil, true
		}
		if event.Kind == uiMouseClick && event.Button == tea.MouseLeft {
			page, _ := m.profilePage()
			id := page.target(event.X, event.Y)
			if strings.HasPrefix(id, "nav:") {
				n, c := m.activateSessions(id)
				return n, c, true
			}
			if strings.HasPrefix(id, "profile-row:") {
				m.uiFocus = ""
				for i, p := range m.profiles {
					if p.ID == strings.TrimPrefix(id, "profile-row:") {
						if m.profileCursor == i {
							return m.profilePageInput(uiKey("enter"))
						}
						m.pinList(page.ListStart)
						m.profileCursor = i
						break
					}
				}
				return m, nil, true
			}
			if strings.HasPrefix(id, "profile-instance:") {
				if m.profileCursor >= len(m.profiles) {
					return m, nil, true
				}
				index := 0
				for i, instance := range m.profileInstances {
					if id == "profile-instance:"+instance.ID {
						index = i + 1
						break
					}
				}
				if m.profileDefaultCursor == index {
					return m.profilePageInput(uiKey("enter"))
				}
				m.pinList(page.ListStart)
				m.profileDefaultCursor = index
				return m, nil, true
			}
			k = strings.TrimPrefix(id, "profile:")
			iskey = true
		}
	}
	if !iskey {
		return m, nil, false
	}
	if k == "esc" || (m.screen == "profile-bind" && k == "enter") {
		m.profileReview = nil
		m.uiFocus = ""
		if m.screen == "profile-list" {
			m.screen = "sessions"
			if m.profileReturn == "settings" {
				m.profileReturn = ""
				settings := m.openSettingsModel()
				m.settings = &settings
				return m, nil, true
			}
			if m.profileReturn != "" {
				m.screen, m.scroll, m.uiFocus = m.profileReturn, m.profileReturnScroll, ""
				m.profileReturn = ""
				if m.screen == "accounts" {
					cmd := m.syncClaudeAccountBinding()
					return m, cmd, true
				}
			}
		} else {
			m.screen = "profile-list"
		}
		return m, nil, true
	}
	if m.screen == "profile-bind" {
		if (k == "confirm-bind" || k == "ctrl+y") && m.profileReview != nil {
			r := *m.profileReview
			return m.serviceTask(func() error {
				return m.service.ReviewSessionProfile(sessionApproval{Session: r.Session, Confirmed: true}, r.Environment.Binding)
			}, func(n *harborModel, err error) tea.Cmd {
				if err != nil {
					n.notice = err.Error()
					return nil
				}
				n.profileReview = nil
				n.uiFocus = ""
				n.screen = "profile-list"
				n.notice = "Original environment binding recorded; conversation and connection unchanged."
				return n.load()
			})
		}
		return m, nil, true
	}
	if m.screen == "profile-new" || m.screen == "profile-rename" {
		if k == "enter" {
			name, screen := m.input.Value(), m.screen
			var b profileBinding
			if screen == "profile-rename" {
				if m.profileCursor >= len(m.profiles) {
					return m, nil, true
				}
				var err error
				b, err = primaryProfileBinding(m.profiles[m.profileCursor])
				if err != nil {
					m.notice = err.Error()
					return m, nil, true
				}
			}
			return m.serviceTask(func() error {
				if screen == "profile-new" {
					_, err := m.service.CreateProfile(profileCreateRequest{Name: name, Kind: profileIsolated})
					return err
				}
				return m.service.RenameProfile(b, name)
			}, func(n *harborModel, err error) tea.Cmd {
				if err != nil {
					n.notice = err.Error()
					return nil
				}
				n.screen = "profile-list"
				n.notice = "Profile saved"
				return n.loadProfiles()
			})
		}
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(msg)
		return m, cmd, true
	}
	if m.screen == "profile-default" {
		if k == "up" || k == "k" {
			m.uiFocus = ""
			m.profileDefaultCursor = max(0, m.profileDefaultCursor-1)
		}
		if k == "down" || k == "j" {
			m.uiFocus = ""
			m.profileDefaultCursor = min(len(m.profileInstances), m.profileDefaultCursor+1)
		}
		if k == "enter" && m.profileCursor < len(m.profiles) {
			b, err := bindingOf(m.profiles[m.profileCursor], "codex")
			id := ""
			if m.profileDefaultCursor > 0 {
				id = m.profileInstances[m.profileDefaultCursor-1].ID
			}
			if err != nil {
				m.notice = err.Error()
				return m, nil, true
			}
			return m.saveProfileDefault(b, id)
		}
		return m, nil, true
	}
	switch k {
	case "up", "k":
		m.uiFocus = ""
		m.profileCursor = max(0, m.profileCursor-1)
	case "down", "j":
		m.uiFocus = ""
		m.profileCursor = min(max(0, len(m.profiles)-1), m.profileCursor+1)
	case "pgup", "pgdown":
		page, _ := m.profilePage()
		count := len(m.profiles)
		list := uiListState{Cursor: m.profileCursor}
		list.HandleKey(key, count, count-page.MaxScroll, nil)
		m.profileCursor = list.Cursor
		m.uiFocus = ""
		m.mouseListScreen = ""
	case "n":
		m.screen = "profile-new"
		m.uiFocus = ""
		m.notice = ""
		m.input.SetValue("")
		m.input.Focus()
	case "r":
		if m.profileCursor < len(m.profiles) {
			m.screen = "profile-rename"
			m.uiFocus = ""
			m.input.SetValue(m.profiles[m.profileCursor].Name)
			m.input.Focus()
		}
	case "enter":
		if m.profileCursor < len(m.profiles) {
			b, err := primaryProfileBinding(m.profiles[m.profileCursor])
			if err != nil {
				m.notice = err.Error()
				return m, nil, true
			}
			return m.serviceTask(func() error { return m.service.SelectProfile(b) }, func(n *harborModel, err error) tea.Cmd {
				if err != nil {
					n.notice = err.Error()
					return nil
				}
				n.activeProfile = &b
				n.claudeAccountGeneration++
				n.claudeAccountRequest = profileBinding{}
				n.claudeAccount = nil
				if b.Client == "codex" {
					n.accountProfile = &b
					n.accountSnapshot = nil
					n.accountRow = ""
					n.accountGeneration++
				} else {
					n.accountProfile = nil
					n.accountSnapshot = nil
				}
				n.syncExtensionsScopeToProfile(b)
				n.generation++
				n.screen = "sessions"
				n.uiFocus = "list"
				n.notice = "Profile selected: " + n.activeProfileLabel()
				if n.profileReturn == "settings" {
					n.profileReturn = ""
					settings := n.openSettingsModel()
					n.settings = &settings
					return nil
				}
				if n.profileReturn == "extensions" {
					n.screen, n.scroll, n.uiFocus = "extensions", n.profileReturnScroll, ""
					n.profileReturn = ""
					return n.beginExtensionsInspect()
				}
				if n.profileReturn != "" {
					n.screen, n.scroll, n.uiFocus = n.profileReturn, n.profileReturnScroll, ""
					n.profileReturn = ""
					return n.beginAccountInspect()
				}
				return n.load()
			})
		}
	case "d":
		if m.profileCursor >= len(m.profiles) {
			return m, nil, true
		}
		if _, err := bindingOf(m.profiles[m.profileCursor], "codex"); err != nil {
			return m, nil, true
		}
		var instances []magpieInstance
		return m.serviceTask(func() error { var err error; instances, err = m.service.Instances(); return err }, func(n *harborModel, err error) tea.Cmd {
			if err != nil {
				n.notice = err.Error()
				return nil
			}
			n.profileInstances = instances
			n.uiFocus = ""
			n.profileDefaultCursor = 0
			if n.profileCursor < len(n.profiles) {
				for i, instance := range instances {
					if instance.ID == n.profiles[n.profileCursor].DefaultInstanceID {
						n.profileDefaultCursor = i + 1
					}
				}
			}
			n.screen = "profile-default"
			return nil
		})
	case "c":
		if m.profileCursor < len(m.profiles) {
			binding, err := bindingOf(m.profiles[m.profileCursor], "codex")
			if err != nil {
				m.notice = err.Error()
				return m, nil, true
			}
			return m.loadCodexDefaults(binding, "", false)
		}
	case "b":
		if s, ok := m.selected(); ok && !s.External && m.canReviewProfile(s.session) && m.profileCursor < len(m.profiles) {
			b, err := bindingOf(m.profiles[m.profileCursor], s.CLI)
			if err != nil {
				m.notice = err.Error()
				return m, nil, true
			}
			var e profileClientEnvironment
			return m.serviceTask(func() error {
				var err error
				e, err = m.service.ResolveProfileClient(profileClientRequest{Binding: b})
				return err
			}, func(n *harborModel, err error) tea.Cmd {
				if err != nil {
					n.notice = err.Error()
				} else if e.Kind != profileExisting {
					n.notice = "Choose the original existing environment; moving a Conversation into an isolated Profile is unsupported."
				} else {
					n.profileReview = &profileReviewState{Session: s.session, Environment: e}
					n.screen = "profile-bind"
					n.uiFocus = "profile:esc"
					n.notice = ""
				}
				return nil
			})
		}
	}
	return m, nil, true
}

func (m harborModel) sessionNativeSummary(s session) string {
	if s.Profile == nil {
		return m.service.NativeCodexConfig()
	}
	e, err := m.service.ResolveProfileClient(profileClientRequest{Binding: *s.Profile})
	if err != nil {
		return err.Error()
	}
	return nativeCodexConfigSummary(e.Environment)
}

func (m harborModel) profileDisplayLabel(b *profileBinding) string {
	if b == nil {
		return "Existing environment · review required"
	}
	if p, ok := m.profileForBinding(b); ok {
		label := p.Name
		if _, legacy := legacyClaudeProfile(session{CLI: b.Client, Profile: b}, []profile{p}); legacy {
			return label + " · Claude environment review required"
		}
		if p.Kind == profileExisting {
			label += " · shared existing environment"
		}
		return label
	}
	return "Profile " + b.ProfileID
}

func (m harborModel) profileForBinding(b *profileBinding) (profile, bool) {
	if b != nil {
		for _, p := range m.profiles {
			if p.ID == b.ProfileID && p.WorkspaceID == b.WorkspaceID {
				return p, true
			}
		}
	}
	return profile{}, false
}

// existingClaudeBinding prefers the supplied Profile, even when it was
// selected through Codex. A Profile without a Claude binding is skipped.
func existingClaudeBinding(profiles []profile, preferred *profileBinding) profileBinding {
	var first profileBinding
	for _, p := range profiles {
		b, err := bindingOf(p, claudeClient)
		if err != nil {
			continue
		}
		if preferred != nil && p.ID == preferred.ProfileID && p.WorkspaceID == preferred.WorkspaceID {
			return b
		}
		if first.ProfileID == "" {
			first = b
		}
	}
	return first
}

func (m harborModel) profileShortLabel(b *profileBinding) string {
	if b == nil {
		return "Unbound"
	}
	if p, ok := m.profileForBinding(b); ok {
		return p.Name
	}
	return "Profile " + b.ProfileID
}

func (m harborModel) saveProfileDefault(b profileBinding, id string) (tea.Model, tea.Cmd, bool) {
	return m.serviceTask(func() error { return m.service.SetProfileDefaultInstance(b, id) }, func(n *harborModel, err error) tea.Cmd {
		if err != nil {
			n.notice = err.Error()
			return nil
		}
		n.screen = "profile-list"
		n.notice = "Default saved; existing sessions keep their recorded instance."
		return n.loadProfiles()
	})
}
