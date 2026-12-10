package main

import (
	tea "charm.land/bubbletea/v2"
	"errors"
	"fmt"
	"strings"
)

const (
	formProject = iota
	formClient
	formConnection
	formModel
	formOptions
	formName
	formCreate
	formCancel
)

var formLabels = []string{"Project", "Client", "Connection", "Model", "Options", "Name"}

type appFormCreated struct {
	generation uint64
	result     appCreated
}

func (m harborModel) updateForm(msg tea.Msg) (tea.Model, tea.Cmd) {
	k, _ := textInputKey(msg)
	back := func() (tea.Model, tea.Cmd) {
		m.screen = "new-form"
		m.ensureValidFormFocus()
		m.scroll = 0
		m.uiFocus = ""
		m.input.Blur()
		return m, nil
	}
	if k == "esc" {
		m.generation++
		if m.screen == "new-form" {
			m.formActive = false
			m.screen = "sessions"
			return m, nil
		}
		if m.screen == "new-agy-model-custom" {
			m.screen = "new-agy-model"
			m.uiFocus = ""
			m.input.SetValue("")
			m.input.Blur()
			m.notice = ""
			return m, nil
		}
		if m.screen != "new-name" && m.screen != "new-cli" && m.screen != "new-agy-model" && m.screen != "new-notice" {
			m.draft = m.formSaved
			m.catalogEfforts = nil
		}
		return back()
	}
	switch m.screen {
	case "new-form":
		switch k {
		case "down", "up", "j", "k":
			step := 1
			if k == "up" || k == "k" {
				step = -1
			}
			for {
				m.formFocus = (m.formFocus + len(formLabels) + step) % len(formLabels)
				if m.formFieldVisible(m.formFocus) {
					break
				}
			}
		case "enter":
			m.notice = ""
			if m.formFocus != formCreate && m.formFocus != formCancel {
				m.draft.RecoveryChoice = ""
			}
			m.formSaved = m.draft
			switch m.formFocus {
			case formProject:
				m.input.SetValue(m.draft.Directory)
				cmd := m.openDirectoryPicker()
				return m, cmd
			case formClient:
				m.screen = "new-cli"
				m.input.SetValue("")
				m.uiFocus = ""
				m.clientCursor = 0
			case formConnection:
				if m.selectedClient() == agyClient {
					m.notice = "Antigravity CLI uses Native sign-in only; Magpie routing is disabled."
					return m, nil
				}
				m.chooseConnection()
			case formInstance:
				cmd := m.formInstances(true)
				return m, cmd
			case formModel:
				if m.selectedClient() == agyClient {
					m.screen = "new-agy-model"
					m.uiFocus = ""
					m.notice = ""
					m.input.SetValue("")
					m.input.Blur()
					m.agyModelVariants = nil
					m.syncAGYModelPickerCursor()
					cmd := m.prefetchAGYModels(false)
					return m, cmd
				}
				if m.draft.Connection != "magpie" {
					m.notice = "Native " + m.selectedClient() + " uses its own model configuration and login; choose the model in that client."
					return m, nil
				}
				if m.draft.Instance != "" {
					cmd := m.formCatalog(m.draft.Instance)
					return m, cmd
				}
				cmd := m.formInstances(false)
				return m, cmd
			case formOptions:
				if m.selectedClient() == claudeClient {
					m.openClaudeOptions(nil, "new-form")
					return m, nil
				}
				if m.selectedClient() == "codex" {
					m.openCodexOptions(codexOptionEditor{returnScreen: "new-form", value: codexOptionsValue(m.draft.CodexOptions)})
				} else if m.selectedClient() == agyClient {
					cmd := m.openAGYOptions(agyOptionEditor{returnScreen: "new-form", value: agyOptionsValue(m.draft.AGYOptions), binding: m.draft.Profile, project: m.draft.Directory})
					return m, cmd
				}
			case formName:
				m.screen = "new-name"
				m.uiFocus = ""
				m.input.SetValue(m.draft.Name)
				m.input.CursorEnd()
				m.input.Focus()
			case formCreate:
				if m.creating {
					return m, nil
				}
				m.creating = true
				m.screen = "busy"
				g, d, client, version, agyVer := m.generation, m.draft, m.selectedClient(), m.environment.CodexVersion, m.environment.AGYVersion
				return m, func() tea.Msg {
					reject := func(focus int, page string, err error) tea.Msg { return appFormRejected{g, focus, page, err} }
					if err := m.service.ValidateDirectory(d.Directory); err != nil {
						return reject(formProject, "new-form", err)
					}
					if client == "codex" && (version == "" || version == "unknown") {
						return reject(formClient, "new-form", fmt.Errorf("Install the supported native Codex CLI and retry."))
					}
					if client == agyClient && agyVer == "" {
						return reject(formClient, "new-form", fmt.Errorf("Install the official native Antigravity CLI (agy) and retry."))
					}
					if d.Connection == "magpie" {
						if d.Instance == "" || d.Model == "" {
							return reject(formModel, "new-form", errors.New("Choose a Magpie instance and model."))
						}
						ack, err := m.service.AuxiliaryAcknowledged(d.Instance)
						if err != nil {
							return reject(formConnection, "new-form", err)
						}
						if !ack {
							return reject(formCreate, "new-notice", nil)
						}
					}
					if d.Name != "" {
						if err := validateSessionName(d.Name); err != nil {
							return reject(formName, "new-form", err)
						}
					}
					d, err := m.service.Draft(d)
					if err != nil {
						focus := formCreate
						if d.Connection == "magpie" {
							focus = formModel
						}
						if errors.Is(err, errMagpieResponsesLiteUnavailable) {
							focus = formOptions
						}
						var option *codexOptionError
						if errors.As(err, &option) {
							focus = formOptions
						}
						var agyOption *agyOptionError
						if errors.As(err, &agyOption) {
							focus = formOptions
						}
						return reject(focus, "new-form", err)
					}
					if preparer, ok := m.service.(interface{ PrepareRecovery(sessionDraft) error }); ok {
						if err := preparer.PrepareRecovery(d); err != nil {
							return appPreparedDraft{g, d, appCreated{err: err}}
						}
					}
					s, err := m.service.Create(d)
					return appPreparedDraft{g, d, appCreated{s, err}}
				}
			case formCancel:
				m.formActive = false
				m.screen = "sessions"
			}
		}
	case "new-name":
		if k == "enter" {
			m.draft.Name = m.input.Value()
			return back()
		}
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(msg)
		return m, cmd
	case "new-agy-model-custom":
		if k == "enter" {
			value := strings.TrimSpace(m.input.Value())
			if err := (agyOptions{Model: value}).validate(agyClient, false); err != nil {
				m.notice = err.Error()
				return m, nil
			}
			return m.applyDraftAGYModel(value)
		}
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(msg)
		return m, cmd
	case "new-cli":
		if k == "down" || k == "j" {
			m.clientCursor = min(len(m.environment.Clients), m.clientCursor+1)
		}
		if k == "up" || k == "k" {
			m.clientCursor = max(0, m.clientCursor-1)
		}
		if k == "enter" {
			if m.clientCursor > 0 {
				c := m.environment.Clients[m.clientCursor-1]
				if c.nativeExecutableReady() {
					if m.draft.Connection == "magpie" {
						m.notice = "Additional client Magpie isolation unproven; explicitly choose native configuration before changing client."
						return m, nil
					}
					m.setDraftClient(c.Target)
					return back()
				}
				m.notice = "Native startup has no upstream capability/kind contract; inspect upstream support or choose the supported Codex path."
				return m, nil
			}
			m.setDraftClient("codex")
			return back()
		}
	case "new-notice":
		if k == "enter" {
			instance := m.draft.Instance
			n, c, _ := m.serviceTask(func() error { return m.service.AcknowledgeAuxiliary(instance) }, func(n *harborModel, err error) tea.Cmd {
				if err != nil {
					n.notice = err.Error()
					return nil
				}
				n.screen = "new-form"
				n.scroll = 0
				return nil
			})
			return n, c
		}
	case "new-connection":
		if (k == "up" || k == "down") && m.draftSupportsMagpie() {
			m.connectionCursor = 1 - m.connectionCursor
		}
		if k == "enter" {
			if m.connectionCursor == 1 && !m.draftSupportsMagpie() {
				if m.selectedClient() == agyClient {
					m.notice = "Antigravity CLI sessions support Native connection only; Magpie routing is disabled."
				} else {
					m.notice = "Additional client Magpie isolation unproven; choose native configuration."
				}
				return m, nil
			}
			if m.connectionCursor == 0 {
				n, cmd, _ := m.setFormConnectionMode("local")
				m = n.(harborModel)
				m.screen, m.scroll, m.uiFocus = "new-form", 0, ""
				return m, cmd
			}
			cmd := m.formInstances(false)
			return m, cmd
		}
	case "new-instance":
		rows := m.instanceRows()
		if k == "up" || k == "k" {
			m.instanceCursor = max(0, m.instanceCursor-1)
		}
		if k == "down" || k == "j" {
			m.instanceCursor = min(max(0, len(rows)-1), m.instanceCursor+1)
		}
		if k == "enter" && len(rows) > 0 {
			cmd := m.formCatalog(rows[m.instanceCursor].ID)
			return m, cmd
		}
	case "new-catalog":
		rows := m.filteredModels()
		if k == "up" || k == "k" {
			m.catalogCursor = max(0, m.catalogCursor-1)
		}
		if k == "down" || k == "j" {
			m.catalogCursor = min(max(0, len(rows)-1), m.catalogCursor+1)
		}
		if k == "enter" && len(rows) > 0 {
			m.setDraftModel(rows[m.catalogCursor].ID)
			instance := m.draft.Instance
			ack := false
			n, c, _ := m.serviceTask(func() error { var err error; ack, err = m.service.AuxiliaryAcknowledged(instance); return err }, func(n *harborModel, err error) tea.Cmd {
				if err != nil {
					n.notice = err.Error()
					return nil
				}
				n.screen = "new-form"
				if !ack {
					n.screen = "new-notice"
				}
				n.scroll = 0
				return nil
			})
			return n, c
		}
	}
	return m, nil
}

func (m *harborModel) setDraftProfile(binding *profileBinding) {
	if !sameProfileBinding(m.draft.Profile, binding) {
		m.draft.RecoveryChoice = ""
	}
	m.draft.Profile = binding
}

func (m *harborModel) setDraftClient(client string) {
	if m.selectedClient() != client {
		m.draft.RecoveryChoice = ""
		m.workbenchMagpieGen++
		m.workbenchMagpieBusy = false
		m.draft.CodexOptions = nil
		m.draft.ClaudeOptions = nil
		m.draft.AGYOptions = nil
		if client == "codex" {
			m.draft.CodexOptions = m.environment.CodexOptions.saved()
		} else if client == agyClient {
			m.draft.AGYOptions = m.environment.AGYOptions.saved()
		}
	}
	m.draft.Client = client
}
func (m *harborModel) chooseConnection() {
	m.screen = "new-connection"
	m.connectionCursor = 0
	if m.draft.Connection == "magpie" {
		m.connectionCursor = 1
	}
}

func (m *harborModel) rememberConnection() {
	if m.draft.Profile == nil {
		return
	}
	if m.creationConnections == nil {
		m.creationConnections = make(map[profileBinding]string)
	}
	m.creationConnections[*m.draft.Profile] = m.draft.Connection
}

func (m *harborModel) formInstances(chooseInstance bool) tea.Cmd {
	m.generation++
	g, service := m.generation, m.service
	m.screen, m.uiFocus, m.scroll = "new-instance-loading", "", 0
	m.input.Blur()
	client := m.selectedClient()
	return func() tea.Msg {
		reports, err := creationInstanceReports(service, client)
		return appNewInstances{generation: g, instances: reports, err: err, chooseInstance: chooseInstance}
	}
}

func creationInstanceReports(service applicationService, client string) ([]instanceReport, error) {
	if client != claudeClient {
		return service.InstanceReports()
	}
	// The Claude catalog checks isolation before probing the serving process.
	instances, err := service.Instances()
	reports := make([]instanceReport, 0, len(instances))
	for _, instance := range instances {
		reports = append(reports, instanceReport{magpieInstance: instance, Health: "registered"})
	}
	return reports, err
}

func (m *harborModel) formCatalog(id string) tea.Cmd {
	m.workbenchMagpieGen++
	m.workbenchMagpieBusy = false
	m.notice = ""
	if m.draft.Instance != id {
		m.setDraftModel("")
	}
	m.draft.Connection, m.draft.Instance = "magpie", id
	m.generation++
	g := m.generation
	draft := m.draft
	if draft.Profile != nil {
		b := *draft.Profile
		draft.Profile = &b
	}
	m.screen, m.uiFocus, m.scroll = "new-catalog-loading", "", 0
	m.input.Blur()
	return func() tea.Msg {
		c, e := catalogForDraft(m.service, draft, id)
		return appCatalog{generation: g, instance: id, models: c, err: e}
	}
}

type appFormRejected struct {
	generation uint64
	focus      int
	page       string
	err        error
}
type appPreparedDraft struct {
	generation uint64
	draft      sessionDraft
	result     appCreated
}

func (m *harborModel) setDraftModel(id string) {
	if m.draft.Model != id {
		m.draft.ResponsesFormat, m.draft.ResponsesLiteModel = "", ""
	}
	m.draft.Model = id
}

func (m harborModel) formFieldVisible(field int) bool {
	return field != formOptions || m.selectedClient() == "codex" || m.selectedClient() == agyClient || m.selectedClient() == claudeClient
}
