package main

import (
	"path/filepath"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// Client rows carry upstream target IDs rather than indices into a changing list.
func (m harborModel) creationClients() []clientCapability {
	out := []clientCapability{{Target: "codex", Label: "Codex", Available: true}}
	seen := map[string]bool{"codex": true}
	for _, c := range m.environment.Clients {
		if c.Target != "" && !seen[c.Target] {
			out = append(out, c)
			seen[c.Target] = true
		}
	}
	return out
}
func (m harborModel) visibleCreationClients() []clientCapability {
	rows := m.creationClients()
	out := []clientCapability{}
	query := strings.ToLower(m.input.Value())
	for _, c := range rows {
		if strings.Contains(strings.ToLower(c.Target+" "+c.clientKind()+" "+c.Label), query) {
			out = append(out, c)
		}
	}
	return out
}
func (m harborModel) newSessionPage() (uiPage, bool) {
	if !m.formActive {
		return uiPage{}, false
	}
	if p, ok := m.connectionSelectorPage(); ok {
		return p, true
	}
	p := newUIPage(m.width, m.height)
	switch m.screen {
	case "new-recovery":
		setup := "Recovery needs Herdr’s Codex identity hooks in this Profile. Prepare enables hooks; Codex will ask you to trust them."
		if m.selectedClient() == agyClient {
			setup = "Prepare installs Herdr's hook in shared Antigravity settings, also used outside Harbor. The hook needs Python 3."
		}
		return secondaryDocument(m.width, m.height, "Conversation recovery", "Profile: "+m.profileDisplayLabel(m.draft.Profile)+"\n\n"+setup+"\n\nSkip opens without automatic recovery. No conversation identity will be inferred.\n\nCancel returns to the form without creating a record or terminal.", []uiAction{{ID: "recovery:yes", Label: "Prepare and create", Key: "y"}, {ID: "recovery:skip", Label: "Skip and create", Key: "s"}, {ID: "recovery:esc", Label: "Cancel", Key: "esc"}, {ID: "recovery:?", Label: "Help", Key: "?"}}, m.uiFocus, m.scroll), true
	case "new-directory":
		return m.directoryPage(), true
	case "new-form":
		p.title("New session · Profile: " + m.profileDisplayLabel(m.draft.Profile))
		model := "Native " + m.selectedClient() + " configuration (read-only)"
		connection := "Native · " + m.selectedClient() + " settings and login"
		if m.selectedClient() == agyClient {
			model = "Native Antigravity configuration (read-only)"
			if m.draft.AGYOptions != nil && m.draft.AGYOptions.Model != "" {
				model = "Override in Options · " + cleanUI(m.draft.AGYOptions.Model)
			}
			connection = "Native · official Google / Gemini Enterprise sign-in"
		}
		if m.selectedClient() == "codex" && m.environment.NativeConfig != "" {
			model = m.environment.NativeConfig
		}
		if m.draft.Connection == "magpie" {
			connection = "Magpie · choose instance and model"
			model = "Choose a model or routing group"
			if m.draft.Instance != "" {
				connection = "Magpie · " + m.draft.Instance
			}
			if m.draft.Model != "" {
				model = m.draft.Model
			}
		}
		if m.draft.Connection != "local" && m.draft.Connection != "magpie" {
			connection = "Unknown · choose explicitly"
		}
		name := m.draft.Name
		if name == "" {
			name = "Automatic · " + filepath.Base(m.draft.Directory)
		}
		values := []string{m.draft.Directory, clientLabel(m.selectedClient()), connection, model, m.newSessionOptionsSummary(), name}
		icons := []string{"📂", "🤖", "🔌", "🧠", "🎛️", "💬"}
		for i := range values {
			if !m.formFieldVisible(i) {
				continue
			}
			p.field("new-field:"+formLabels[i], icons[i], formLabels[i], values[i], m.formFocus == i, i != formModel || m.draft.Connection == "magpie")
		}
		if m.selectedClient() == agyClient {
			for _, line := range strings.Split(ansi.Wrap("Shared OS Keychain login: external account switches outside Harbor cannot be verified.", max(1, p.Width-2), ""), "\n") {
				p.line(paint(fg("muted"), line))
			}
		}
		actions := []uiAction{{ID: "new-create", Label: "Create", Key: "ctrl+s", Primary: true}, {ID: "new-cancel", Label: "Cancel", Key: "esc"}}
		if m.creating {
			actions[0].Disabled = "Creating…"
		}
		focus := ""
		if m.formFocus == formCreate {
			focus = "new-create"
		}
		if m.formFocus == formCancel {
			focus = "new-cancel"
		}
		p.shortcuts(actions, focus)
		p.Hint = "↑↓/jk fields · Enter open"
		if m.notice != "" {
			p.line(cleanUI(m.notice))
			p.shortcut(uiAction{ID: "new-details", Label: "Details", Key: "!"}, false)
		}
	case "new-cli":
		p.title("Choose client")
		query := m.input.Value()
		p.search(query, "Filter clients", m.uiFocus == "new-client-search", m.input)
		rows := m.visibleCreationClients()
		if len(rows) == 0 {
			p.emptyState("No matching clients")
		}
		listTop := len(p.Lines)
		count := max(1, p.Height-12)
		start := m.listStart(m.clientCursor, count)
		p.ListStart = start
		for i := start; i < min(len(rows), start+count); i++ {
			c := rows[i]
			kind := c.clientKind()
			label := c.Label
			if label == "" {
				label = clientLabel(kind)
			}
			status := "Native start: unknown · hook only"
			if kind == "codex" {
				status = "Native + Magpie · " + orUnknown(m.environment.CodexVersion)
			} else if kind == agyClient && c.nativeExecutableReady() {
				status = "Native only · " + orUnknown(m.environment.AGYVersion)
			} else if c.nativeExecutableReady() {
				status = "Native executable · recovery unverified"
			}
			id := "new-client:" + c.Target
			p.listRow(id, "🤖", label, status, m.rowStyle(id, i == m.clientCursor && m.uiFocus != "new-client-search", kind == m.selectedClient()))
		}
		p.scrollRail(listTop, len(p.Lines)-listTop, len(rows), start)
		p.Hint = "↑↓/jk select · / search"
		if m.uiFocus == "new-client-search" {
			p.Hint = "Type to search · ⎋ clear / leave search"
		}
		rows = m.visibleCreationClients()
		if len(rows) > 0 {
			c := rows[min(max(0, m.clientCursor), len(rows)-1)]
			if c.clientKind() == agyClient {
				p.line("Native Google / Gemini Enterprise sign-in · shared OS Keychain")
				p.line("Magpie: disabled for Antigravity sessions")
			} else if c.Target != "codex" {
				p.line("Identity: unknown · Recovery: unknown")
				p.line("Magpie: unavailable · isolation unproven")
			}
		}
		selectAction := uiAction{ID: "new-client-select", Label: "Select", Key: "enter", Primary: true}
		if len(rows) == 0 {
			selectAction.Disabled = "No matching clients; Esc clears search"
		}
		p.shortcuts([]uiAction{selectAction, {ID: "new-back", Label: "Cancel", Key: "esc"}}, m.uiFocus)
		if m.notice != "" {
			p.line(cleanUI(m.notice))
		}
	case "new-name":
		p.title("Session name")
		placeholder := "Project and connection (optional)"
		if m.selectedClient() == "codex" {
			placeholder = "First Codex title (optional)"
		}
		for _, line := range strings.Split(textEntry(m.input, m.width, placeholder), "\n") {
			p.line(documentLine(line))
		}
		p.shortcuts([]uiAction{{ID: "new-name-save", Label: "Apply", Key: "enter", Primary: true}, {ID: "new-back", Label: "Cancel", Key: "esc"}}, m.uiFocus)
	case "new-connection":
		p.title("Connection")
		native := m.formSaved.Connection == "local"
		magpie := m.formSaved.Connection == "magpie"
		if m.selectedClient() == agyClient {
			p.listRow("new-native", selectorMark(native), "Native", "Official Google / Gemini Enterprise sign-in", m.rowStyle("new-native", true, native))
			p.line(paint(fg("muted"), "Magpie routing is disabled for Antigravity CLI sessions."))
			p.Hint = "Enter select Native · Esc back"
		} else {
			p.listRow("new-native", selectorMark(native), "Native", m.selectedClient()+" settings and login", m.rowStyle("new-native", m.connectionCursor == 0, native))
			p.listRow("new-magpie", selectorMark(magpie), "Magpie", "Choose instance and model", m.rowStyle("new-magpie", m.connectionCursor == 1, magpie))
			p.Hint = "↑↓/jk select"
		}
		p.shortcuts([]uiAction{{ID: "new-connection-select", Label: "Select", Key: "enter", Primary: true}, {ID: "new-back", Label: "Cancel", Key: "esc"}}, m.uiFocus)
		if m.notice != "" {
			p.line(cleanUI(m.notice))
		}
	default:
		return uiPage{}, false
	}
	return p.finish(0), true
}
func (m harborModel) newSessionPageInput(msg tea.Msg) (tea.Model, tea.Cmd, bool) {
	if m.formActive && m.screen == "new-recovery" {
		key := ""
		switch v := msg.(type) {
		case tea.KeyMsg:
			key = v.String()
		case tea.MouseMsg:
			if v.Action == tea.MouseActionPress && v.Button == tea.MouseButtonLeft {
				p, _ := m.newSessionPage()
				key = strings.TrimPrefix(p.target(v.X, v.Y), "recovery:")
			}
		default:
			return m, nil, false
		}
		if key == "tab" || key == "shift+tab" {
			return m, nil, true
		}
		if key == "enter" {
			key = "esc"
		}
		if key == "up" || key == "down" {
			if key == "up" {
				m.scroll = max(0, m.scroll-1)
			} else {
				m.scroll++
			}
			return m, nil, true
		}
		if key == "?" {
			n, c := m.Update(uiKey("?"))
			return n, c, true
		}
		if key == "esc" {
			m.screen = "new-form"
			m.formFocus = 0
			m.uiFocus = ""
			m.draft.RecoveryChoice = ""
			return m, nil, true
		}
		if key == "y" || key == "yes" || key == "s" || key == "skip" {
			m.draft.RecoveryChoice = "yes"
			if key == "s" || key == "skip" {
				m.draft.RecoveryChoice = "skip"
			}
			m.screen = "new-form"
			m.formFocus = formCreate
			m.uiFocus = ""
			n, c := m.updateForm(uiKey("enter"))
			return n, c, true
		}
		if key == "pgdown" {
			m.scroll += max(1, m.height/2)
		}
		if key == "pgup" {
			m.scroll = max(0, m.scroll-max(1, m.height/2))
		}
		return m, nil, true
	}

	if m.formActive {
		if n, c, ok := m.connectionSelectorInput(msg); ok {
			return n, c, true
		}
	}
	if m.screen == "new-directory" {
		return m.directoryPageInput(msg)
	}
	p, ok := m.newSessionPage()
	if !ok {
		return m, nil, false
	}
	activate := func(id string) (tea.Model, tea.Cmd, bool) {
		switch {
		case strings.HasPrefix(id, "new-field:"):
			for i, label := range formLabels {
				if id == "new-field:"+label && m.formFocus != i {
					m.formFocus = i
					return m, nil, true
				}
			}
			next, cmd := m.updateForm(uiKey("enter"))
			n := next.(harborModel)
			if n.screen == "new-cli" {
				n.uiFocus = ""
				n.clientCursor = 0
				n.input.SetValue("")
			}
			return n, cmd, true
		case strings.HasPrefix(id, "new-client:"):
			for i, c := range m.visibleCreationClients() {
				if id == "new-client:"+c.Target {
					if m.clientCursor == i && m.uiFocus != "new-client-search" {
						return activateClient(m, c)
					}
					m.pinList(p.ListStart)
					m.clientCursor = i
					m.uiFocus = ""
					m.input.Blur()
					break
				}
			}
			return m, nil, true
		case id == "search":
			m.uiFocus = "new-client-search"
			m.input.Focus()
			return m, nil, true
		case id == "new-client-select":
			rows := m.visibleCreationClients()
			if m.clientCursor < 0 || m.clientCursor >= len(rows) {
				m.notice = ""
				return m, nil, true
			}
			return activateClient(m, rows[m.clientCursor])
		case id == "new-native" || id == "new-magpie":
			index := 0
			if id == "new-magpie" {
				index = 1
			}
			if m.connectionCursor != index {
				m.connectionCursor = index
				return m, nil, true
			}
		case id == "new-details":
			n, c := m.update(uiKey("!"))
			return n, c, true
		case id == "new-create":
			m.formFocus = formCreate
		case id == "new-cancel":
			m.formFocus = formCancel
		case id == "new-back":
			n, c := m.updateForm(uiKey("esc"))
			return n, c, true
		case id == "new-name-save" || id == "new-connection-select":
		default:
			return m, nil, true
		}
		n, c := m.updateForm(uiKey("enter"))
		return n, c, true
	}
	if mouse, ok := msg.(tea.MouseMsg); ok {
		if mouse.Action == tea.MouseActionPress && mouse.Button == tea.MouseButtonLeft {
			return activate(p.target(mouse.X, mouse.Y))
		}
		return m, nil, true
	}
	key, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil, false
	}
	if m.screen == "new-form" && key.String() == "ctrl+s" {
		return activate("new-create")
	}
	if m.screen == "new-cli" {
		k := key.String()
		if m.uiFocus == "new-client-search" {
			if k == "esc" && m.input.Value() != "" {
				m.input.SetValue("")
				m.clientCursor = 0
				return m, nil, true
			}
			if k == "esc" || k == "enter" {
				m.uiFocus = ""
				m.clientCursor = 0
				return m, nil, true
			}
			var c tea.Cmd
			m.input, c = m.input.Update(key)
			m.clientCursor = 0
			return m, c, true
		}
		switch k {
		case "/":
			return activate("search")
		case "down", "j":
			m.clientCursor = min(max(0, len(m.visibleCreationClients())-1), m.clientCursor+1)
		case "up", "k":
			m.clientCursor = max(0, m.clientCursor-1)
		case "enter":
			return activate("new-client-select")
		case "esc":
			return activate("new-back")
		}
		return m, nil, true
	}
	if (key.String() == "?" || key.String() == "!") && m.screen != "new-name" {
		n, c := m.update(key)
		return n, c, true
	}
	n, c := m.updateForm(key)
	return n, c, true
}

func activateClient(m harborModel, c clientCapability) (tea.Model, tea.Cmd, bool) {
	kind := c.clientKind()
	if kind != "codex" && !c.nativeExecutableReady() {
		m.notice = "Hook integration only; upstream native startup is unverified."
		return m, nil, true
	}
	if kind == agyClient {
		var prevNonAGY *profileBinding
		if m.draft.Profile != nil && m.draft.Profile.Client != agyClient {
			copyBinding := *m.draft.Profile
			prevNonAGY = &copyBinding
		}
		var binding profileBinding
		var refreshedProfiles []profile
		var agyEnv appEnvironment
		var hasAGYEnv bool
		return m.serviceTask(func() error {
			if ensurer, ok := m.service.(interface {
				EnsureAGYProfileBinding() (profileBinding, error)
			}); ok {
				var err error
				binding, err = ensurer.EnsureAGYProfileBinding()
				if err == nil {
					refreshedProfiles, _ = m.service.Profiles()
					if env, envErr := m.service.ProfileEnvironment(binding); envErr == nil {
						agyEnv = env
						hasAGYEnv = true
					}
				}
				return err
			}
			if m.draft.Profile != nil {
				binding = *m.draft.Profile
				binding.Client = agyClient
				return nil
			}
			return ErrProfileUnsupported
		}, func(n *harborModel, err error) tea.Cmd {
			if err != nil {
				n.notice = err.Error()
				return nil
			}
			if prevNonAGY != nil {
				n.formCodexProfile = prevNonAGY
			}
			if len(refreshedProfiles) > 0 {
				n.profiles = refreshedProfiles
			}
			if hasAGYEnv {
				n.environment.AGYOptions = agyEnv.AGYOptions
				if agyEnv.AGYVersion != "" {
					n.environment.AGYVersion = agyEnv.AGYVersion
				}
			}
			n.draft.Profile = &binding
			n.draft.Connection = "local"
			n.draft.Instance, n.draft.Model = "", ""
			n.draft.ResponsesFormat, n.draft.ResponsesLiteModel = "", ""
			n.setDraftClient(agyClient)
			n.draft.AGYOptions = n.environment.AGYOptions.saved()
			n.screen = "new-form"
			n.uiFocus = ""
			n.notice = ""
			return nil
		})
	}
	if kind != "codex" && m.draft.Connection == "magpie" {
		m.notice = "Choose Native before selecting this client; Magpie isolation is unverified."
		return m, nil, true
	}
	if m.draft.Profile != nil {
		binding := *m.draft.Profile
		fromAGY := binding.Client == agyClient
		needCodexProfile := false
		if kind == "codex" && fromAGY {
			switch {
			case m.formCodexProfile != nil && m.formCodexProfile.Client == "codex":
				binding = *m.formCodexProfile
			case m.activeProfile != nil && m.activeProfile.Client == "codex":
				binding = *m.activeProfile
			default:
				foundCodex := false
				for _, p := range m.profiles {
					if codexBinding, err := bindingOf(p, "codex"); err == nil {
						binding = codexBinding
						foundCodex = true
						break
					}
				}
				if !foundCodex {
					needCodexProfile = true
				}
			}
		}
		var environment profileClientEnvironment
		var profileEnv appEnvironment
		var hasProfileEnv bool
		var refreshedProfiles []profile
		return m.serviceTask(func() error {
			var err error
			if needCodexProfile {
				ensurer, ok := m.service.(interface {
					EnsureCodexProfileBinding() (profileBinding, error)
				})
				if !ok {
					return ErrProfileUnsupported
				}
				binding, err = ensurer.EnsureCodexProfileBinding()
				if err != nil {
					return err
				}
				if list, listErr := m.service.Profiles(); listErr == nil {
					refreshedProfiles = list
				}
			}
			if kind == "codex" && binding.Client == agyClient {
				return ErrProfileUnsupported
			}
			environment, err = m.service.ResolveProfileClient(profileClientRequest{Binding: binding})
			if err != nil {
				return err
			}
			if kind == "codex" && fromAGY {
				if env, envErr := m.service.ProfileEnvironment(binding); envErr == nil {
					profileEnv = env
					hasProfileEnv = true
				}
			}
			return nil
		}, func(n *harborModel, err error) tea.Cmd {
			if err != nil {
				n.notice = err.Error()
				return nil
			}
			if environment.Kind == profileIsolated && kind != "codex" {
				n.notice = "This client requires an explicitly selected existing environment; isolated support is available for Codex."
				return nil
			}
			if len(refreshedProfiles) > 0 {
				n.profiles = refreshedProfiles
			}
			binding.Client = kind
			if hasProfileEnv {
				n.environment = profileEnv
			}
			if kind != agyClient {
				savedBinding := binding
				n.formCodexProfile = &savedBinding
			}
			n.draft.Profile = &binding
			n.setDraftClient(kind)
			if kind == "codex" && fromAGY {
				n.draft.CodexOptions = n.environment.CodexOptions.saved()
				if n.draft.Connection != "magpie" {
					n.draft.Instance, n.draft.Model = n.environment.LastMagpieInstance, n.environment.LastMagpieModel
				}
			}
			n.screen = "new-form"
			n.uiFocus = ""
			n.notice = ""
			return nil
		})
	}
	m.setDraftClient(kind)
	m.screen = "new-form"
	m.formFocus = 0
	m.uiFocus = ""
	m.notice = ""
	return m, nil, true
}
