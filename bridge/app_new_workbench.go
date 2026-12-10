package main

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

const (
	formProfile  = 8
	formInstance = 9
)

type appWorkbenchMagpieLoaded struct {
	generation uint64
	instances  []instanceReport
	instanceID string
	models     []catalogModel
	err        error
}

func (m harborModel) newFormEditingText() bool {
	if m.screen != "new-form" || !m.formActive {
		return false
	}
	if m.formNameEditing {
		return true
	}
	if m.formPane == "right" && (m.formDrawerMode == "search" || m.formDrawerMode == "custom-agy-model") {
		return true
	}
	return false
}

func workbenchColumnsSpec() uiColumnsSpec {
	return uiColumnsSpec{
		MinWidth:    90,
		MinHeight:   10,
		LeftPercent: 43,
		MinLeft:     38,
		MaxLeft:     48,
		MinRight:    26,
	}
}

func (m harborModel) newFormLayoutMetrics() (layout uiColumnLayout, bodyH int, actions []uiAction, hint string, bottomNotes []string) {
	tentative := resolveUIColumnLayout(m.width, max(0, m.height-5), workbenchColumnsSpec())
	split := tentative.Split

	compute := func(wantSplit bool) (uiColumnLayout, int, []uiAction, string, []string) {
		acts, hnt := m.newFormWorkbenchFooter(wantSplit)
		barProbe := newUIPage(m.width, m.height)
		focusID := ""
		if m.formFocus == formCreate {
			focusID = "new-create"
		} else if m.formFocus == formCancel {
			focusID = "new-cancel"
		}
		barProbe.shortcuts(acts, focusID)
		barProbe.Hint = hnt
		barLines := len(barProbe.shortcutBar().Lines)

		var notes []string
		if wantSplit && m.selectedClient() == agyClient && m.height >= 16 {
			notes = append(notes, paint(fg("muted"), ansi.Truncate("Shared OS Keychain login: external account switches outside Harbor cannot be verified.", max(1, m.width-2), "…")))
		}
		claudeNotes := m.claudeDraftNoteLines(m.width)
		if wantSplit && m.formFocus != formName {
			notes = append(notes, claudeNotes...)
		} else if !wantSplit {
			notes = append(notes, claudeNotes...)
		}

		var noticeLines []string
		if m.notice != "" && m.selectedClient() == claudeClient {
			noticeLines = strings.Split(ansi.Wrap(cleanUI(m.notice), max(1, m.width-2), ""), "\n")
		} else if m.notice != "" {
			noticeLines = []string{ansi.Truncate(cleanUI(m.notice), max(1, m.width-2), "…")}
		}

		bh := m.height - 1 - barLines - len(noticeLines) - len(notes)
		lay := resolveUIColumnLayout(m.width, bh, workbenchColumnsSpec())
		if !wantSplit {
			lay.Split = false
		}
		bh = max(1, bh)
		for _, line := range noticeLines {
			notes = append(notes, paint(fg("warn"), line))
		}
		return lay, bh, acts, hnt, notes
	}

	layout, bodyH, actions, hint, bottomNotes = compute(split)
	if split && !layout.Split {
		layout, bodyH, actions, hint, bottomNotes = compute(false)
	}
	return layout, bodyH, actions, hint, bottomNotes
}

func (m harborModel) newFormColumnLayout() uiColumnLayout {
	layout, _, _, _, _ := m.newFormLayoutMetrics()
	return layout
}

func (m harborModel) newSessionIsSplit() bool {
	return m.newFormColumnLayout().Split
}

func (m harborModel) codexSelectableProfiles() []profile {
	var out []profile
	for _, p := range m.profiles {
		if _, err := bindingOf(p, "codex"); err == nil {
			out = append(out, p)
		}
	}
	return out
}

func (m harborModel) claudeSelectableProfiles() []profile {
	var out []profile
	for _, p := range m.profiles {
		if _, err := claudeDraftBinding(p); err == nil {
			out = append(out, p)
		}
	}
	return out
}

func (m harborModel) formSelectableProfiles() []profile {
	switch m.selectedClient() {
	case "codex":
		return m.codexSelectableProfiles()
	case claudeClient:
		return m.claudeSelectableProfiles()
	}
	return nil
}

func (m harborModel) workbenchFieldOrder() []int {
	fields := []int{formProject, formClient}
	if len(m.formSelectableProfiles()) > 1 {
		fields = append(fields, formProfile)
	}
	fields = append(fields, formConnection)
	if m.selectedClient() == claudeClient && m.newSessionUsesMagpie() {
		fields = append(fields, formInstance)
	}
	fields = append(fields, formModel)
	if m.formFieldVisible(formOptions) {
		fields = append(fields, formOptions)
	}
	fields = append(fields, formName)
	return fields
}

func (m harborModel) formFieldLabel(field int) string {
	if field == formProfile {
		return "Profile"
	}
	if field == formInstance {
		return "Instance"
	}
	if field >= 0 && field < len(formLabels) {
		return formLabels[field]
	}
	return ""
}

func (m harborModel) formFieldReadOnly(field int) bool {
	switch field {
	case formConnection:
		return !m.draftSupportsMagpie()
	case formModel:
		return m.selectedClient() != agyClient && !m.newSessionUsesMagpie()
	}
	return false
}

func (m harborModel) navigableFormFields() []int {
	var out []int
	for _, f := range m.workbenchFieldOrder() {
		if !m.formFieldReadOnly(f) {
			out = append(out, f)
		}
	}
	return out
}

func (m *harborModel) ensureValidFormFocus() {
	if m.formFocus == formCreate || m.formFocus == formCancel {
		return
	}
	nav := m.navigableFormFields()
	if len(nav) == 0 {
		m.formFocus = formProject
		return
	}
	if slices.Contains(nav, m.formFocus) {
		return
	}
	order := m.workbenchFieldOrder()
	curPos := slices.Index(order, m.formFocus)
	if curPos >= 0 {
		for i := curPos + 1; i < len(order); i++ {
			if slices.Contains(nav, order[i]) {
				m.formFocus = order[i]
				return
			}
		}
		for i := curPos - 1; i >= 0; i-- {
			if slices.Contains(nav, order[i]) {
				m.formFocus = order[i]
				return
			}
		}
	}
	m.formFocus = nav[0]
}

func friendlyClientLabel(c clientCapability) string {
	kind := c.clientKind()
	switch strings.ToLower(kind) {
	case "codex":
		return "Codex"
	case agyClient:
		return agyLabel
	case "claude", "claude-code":
		return "Claude Code"
	case "pi":
		return "Pi"
	case "opencode":
		return "OpenCode"
	case "gemini", "gemini-cli":
		return "Gemini CLI"
	}
	if c.Label != "" && !strings.EqualFold(c.Label, c.Target) {
		return cleanUI(c.Label)
	}
	if c.Label != "" {
		return cleanUI(c.Label)
	}
	return cleanUI(kind)
}

func (m harborModel) stepperCreationClients() []clientCapability {
	all := m.creationClients()
	current := m.selectedClient()
	var out []clientCapability
	var selectedExtra *clientCapability
	for _, c := range all {
		kind := c.clientKind()
		switch kind {
		case "codex":
			if (m.environment.CodexVersion != "" && m.environment.CodexVersion != "unknown") || current == "codex" {
				out = append(out, c)
			}
		case claudeClient:
			if m.claudeClientAvailable(c) {
				out = append(out, c)
			}
		case agyClient:
			if c.nativeExecutableReady() || m.environment.AGYVersion != "" || current == agyClient {
				out = append(out, c)
			}
		default:
			if kind == current {
				cp := c
				selectedExtra = &cp
			}
		}
	}
	if selectedExtra != nil {
		out = append(out, *selectedExtra)
	}
	if len(out) == 0 && len(all) > 0 {
		out = append(out, all[0])
	}
	return out
}

type wbClientEntry struct {
	isBand      bool
	bandTitle   string
	bandMeta    string
	isToggle    bool
	hiddenCount int
	expanded    bool
	client      clientCapability
}

func (m harborModel) workbenchClientDrawerEntries() []wbClientEntry {
	all := m.creationClients()
	var supported, experimental, missing []clientCapability
	for _, c := range all {
		kind := c.clientKind()
		switch {
		case kind == "codex" || kind == claudeClient && m.claudeClientAvailable(c):
			supported = append(supported, c)
		case kind == agyClient && (c.nativeExecutableReady() || m.environment.AGYVersion != "" || m.selectedClient() == agyClient):
			supported = append(supported, c)
		case c.nativeExecutableReady() || kind == m.selectedClient():
			experimental = append(experimental, c)
		default:
			missing = append(missing, c)
		}
	}
	var entries []wbClientEntry
	hasMultiTier := len(experimental) > 0 || len(missing) > 0
	if len(supported) > 0 {
		if hasMultiTier {
			entries = append(entries, wbClientEntry{isBand: true, bandTitle: "Supported", bandMeta: strconv.Itoa(len(supported))})
		}
		for _, c := range supported {
			entries = append(entries, wbClientEntry{client: c})
		}
	}
	if len(experimental) > 0 {
		entries = append(entries, wbClientEntry{isBand: true, bandTitle: "Installed · experimental", bandMeta: strconv.Itoa(len(experimental))})
		for _, c := range experimental {
			entries = append(entries, wbClientEntry{client: c})
		}
	}
	if len(missing) > 0 {
		entries = append(entries, wbClientEntry{
			isToggle:    true,
			hiddenCount: len(missing),
			expanded:    m.formClientsShowMissing,
		})
		if m.formClientsShowMissing {
			for _, c := range missing {
				entries = append(entries, wbClientEntry{client: c})
			}
		}
	}
	return entries
}

func (m harborModel) workbenchClientSelectableEntries() []wbClientEntry {
	var out []wbClientEntry
	for _, e := range m.workbenchClientDrawerEntries() {
		if !e.isBand {
			out = append(out, e)
		}
	}
	return out
}

func (m harborModel) formFieldSupportsRightDrawer(field int) bool {
	switch field {
	case formProject, formClient:
		return true
	case formProfile:
		return len(m.formSelectableProfiles()) > 1
	case formConnection, formInstance:
		return m.newSessionUsesMagpie()
	case formModel:
		return m.selectedClient() == agyClient || m.newSessionUsesMagpie()
	case formOptions:
		return m.selectedClient() == "codex" || m.selectedClient() == agyClient
	}
	return false
}

func (m harborModel) formHasRightDrawer(field int) bool {
	return m.newSessionIsSplit() && m.formFieldSupportsRightDrawer(field)
}

func shortenHomePath(p string) string {
	p = cleanUI(strings.TrimSpace(p))
	if p == "" {
		return ""
	}
	if home := os.Getenv("HOME"); home != "" {
		home = filepath.Clean(home)
		if p == home {
			return "~"
		}
		if strings.HasPrefix(p, home+string(filepath.Separator)) {
			return "~" + p[len(home):]
		}
	}
	return p
}

func middleTruncatePath(p string, maxW int) string {
	p = shortenHomePath(p)
	if maxW <= 0 || ansi.StringWidth(p) <= maxW {
		return p
	}
	ellipsis := "…"
	if asciiUI() {
		ellipsis = "..."
	}
	ew := ansi.StringWidth(ellipsis)
	if maxW <= ew+4 {
		return ansi.Truncate(p, maxW, ellipsis)
	}
	base := filepath.Base(p)
	bw := ansi.StringWidth(base)
	if bw+ew+2 <= maxW {
		headW := maxW - bw - ew - 1
		head := ansi.Truncate(p, headW, "")
		return head + ellipsis + "/" + base
	}
	// Preserve end of long basename when base alone exceeds column.
	runes := []rune(base)
	var tail []rune
	tw := 0
	for i := len(runes) - 1; i >= 0; i-- {
		rw := ansi.StringWidth(string(runes[i]))
		if tw+rw+ew > maxW {
			break
		}
		tail = append([]rune{runes[i]}, tail...)
		tw += rw
	}
	return ellipsis + string(tail)
}

func (m harborModel) workbenchKnownDirectories() []directoryEntry {
	var entries []directoryEntry
	seen := map[string]int{}
	add := func(path, source string) {
		if path == "" {
			return
		}
		path = filepath.Clean(path)
		if i, ok := seen[path]; ok {
			if !strings.Contains(entries[i].source, source) {
				entries[i].source += " / " + source
			}
			return
		}
		seen[path] = len(entries)
		entries = append(entries, directoryEntry{path: path, source: source})
	}
	add(m.draft.Directory, "selected")
	add(os.Getenv("HERDR_ACTIVE_PANE_CWD"), "current pane")
	add(os.Getenv("AGENT_HARBOR_BRIDGE_LAUNCH_CWD"), "launch")
	add(m.environment.Directory, "starting")
	for _, path := range m.environment.Projects {
		add(path, "recent")
	}
	return entries
}

func (m *harborModel) ensureWorkbenchPicker() tea.Cmd {
	if len(m.picker.entries) > 0 || m.picker.searching {
		return nil
	}
	m.picker.stopPreview()
	p := directoryPicker{
		saved:             m.draft.Directory,
		generation:        m.picker.generation + 1,
		root:              firstNonEmpty(m.draft.Directory, m.environment.Directory),
		scope:             "known sources",
		previewGeneration: m.picker.previewGeneration + 1,
		list:              true,
	}
	p.query = textinput.New()
	p.query.CharLimit = 4096
	p.entries = m.workbenchKnownDirectories()
	p.known = slices.Clone(p.entries)
	m.picker = p
	return m.requestDirectoryPreview()
}

func (m *harborModel) prefetchWorkbenchMagpie() tea.Cmd {
	if !m.newSessionUsesMagpie() || m.service == nil {
		return nil
	}
	m.workbenchMagpieGen++
	m.workbenchMagpieBusy = true
	gen := m.workbenchMagpieGen
	service := m.service
	draft := m.draft
	if draft.Profile != nil {
		b := *draft.Profile
		draft.Profile = &b
	}
	preferred := draft.Instance
	if preferred == "" {
		preferred = m.environment.DefaultInstance
	}
	return func() tea.Msg {
		instances, err := creationInstanceReports(service, draft.Client)
		if err != nil {
			return appWorkbenchMagpieLoaded{generation: gen, err: err}
		}
		chosenID := draft.Instance
		if chosenID == "" {
			for _, inst := range instances {
				if (draft.Client == claudeClient || inst.Health == instanceVerified) && (inst.ID == preferred || (preferred == "" && len(instances) == 1)) {
					chosenID = inst.ID
					break
				}
			}
		} else {
			verified := false
			for _, inst := range instances {
				if inst.ID == chosenID && (draft.Client == claudeClient || inst.Health == instanceVerified) {
					verified = true
					break
				}
			}
			if !verified {
				chosenID = ""
			}
		}
		var models []catalogModel
		var catErr error
		if chosenID != "" {
			draft.Connection = "magpie"
			draft.Instance = chosenID
			models, catErr = catalogForDraft(service, draft, chosenID)
			if draft.Client == claudeClient {
				for i := range instances {
					if instances[i].ID == chosenID {
						if catErr == nil {
							instances[i].Health = instanceVerified
						} else {
							instances[i].Health = "blocked"
							instances[i].Detail = catErr.Error()
						}
						break
					}
				}
			}
		}
		return appWorkbenchMagpieLoaded{
			generation: gen,
			instances:  instances,
			instanceID: chosenID,
			models:     models,
			err:        catErr,
		}
	}
}

func (m harborModel) switchDraftCodexProfile(binding profileBinding) (tea.Model, tea.Cmd, bool) {
	var env appEnvironment
	var models []catalogModel
	preferredConn := m.creationConnections[binding]
	return m.serviceTask(func() error {
		var err error
		env, err = m.service.ProfileEnvironment(binding)
		if err == nil {
			conn := preferredConn
			if conn == "" {
				conn = env.LastConnection
			}
			if conn == "magpie" && env.LastMagpieInstance != "" && env.LastMagpieModel != "" {
				models, _ = catalogForDraft(m.service, sessionDraft{Profile: &binding}, env.LastMagpieInstance)
			}
		}
		return err
	}, func(n *harborModel, err error) tea.Cmd {
		if err != nil {
			n.notice = err.Error()
			return nil
		}
		b := binding
		if len(env.Clients) == 0 && len(n.environment.Clients) > 0 {
			env.Clients = n.environment.Clients
		}
		if env.AGYVersion == "" && n.environment.AGYVersion != "" {
			env.AGYVersion = n.environment.AGYVersion
		}
		if env.ClaudeVersion == "" {
			env.ClaudeVersion = n.environment.ClaudeVersion
		}
		if len(env.Projects) == 0 && len(n.environment.Projects) > 0 {
			env.Projects = n.environment.Projects
		}
		if env.Directory == "" && n.environment.Directory != "" {
			env.Directory = n.environment.Directory
		}
		n.environment = env
		n.formCodexProfile = &b
		n.setDraftProfile(&b)
		n.draft.Client = "codex"
		conn := preferredConn
		if conn == "" {
			conn = env.LastConnection
		}
		if conn != "magpie" {
			conn = "local"
		}
		n.draft.Connection = conn
		n.draft.Instance = env.LastMagpieInstance
		n.draft.Model = env.LastMagpieModel
		n.draft.ResponsesFormat, n.draft.ResponsesLiteModel = "", ""
		n.draft.CodexOptions = env.CodexOptions.saved()
		n.draft.AGYOptions = nil
		n.draft.ClaudeOptions = nil
		n.models, n.modelsInstance = models, n.draft.Instance
		n.notice = ""
		n.ensureValidFormFocus()
		if n.newSessionUsesMagpie() && len(n.models) == 0 {
			return n.prefetchWorkbenchMagpie()
		}
		return nil
	})
}

func shortCLIVersion(ver string) string {
	ver = strings.TrimSpace(cleanUI(ver))
	for _, pfx := range []string{"codex-cli ", "codex "} {
		if strings.HasPrefix(strings.ToLower(ver), pfx) {
			ver = strings.TrimSpace(ver[len(pfx):])
		}
	}
	return ver
}

func (m harborModel) newSessionReadiness() (glyph, role, headline, subline string) {
	okG, warnG, badG := "●", "!", "✗"
	if asciiUI() {
		okG, warnG, badG = "*", "!", "x"
	}
	client := m.selectedClient()
	if strings.TrimSpace(m.draft.Directory) == "" {
		return warnG, "warn", "Choose a project directory", "Select a workspace folder before creating."
	}
	if client == "codex" && (m.environment.CodexVersion == "" || m.environment.CodexVersion == "unknown") {
		return badG, "bad", "Codex CLI not installed", "Press c to install or configure Codex in CLI clients."
	}
	if client == agyClient && m.environment.AGYVersion == "" {
		return badG, "bad", "Antigravity CLI (agy) not installed", "Press c to configure CLI clients."
	}
	if client == claudeClient && m.environment.ClaudeVersion == "" {
		return badG, "bad", "Claude Code not installed", "Press c to configure Claude Code in CLI clients."
	}
	if m.newSessionUsesMagpie() {
		if client == claudeClient {
			if m.workbenchMagpieBusy {
				return warnG, "warn", "Checking Magpie gateway…", ""
			}
			for _, instance := range m.newInstances {
				if instance.ID == m.draft.Instance && instance.Health == "blocked" {
					return badG, "bad", "Magpie gateway blocked", ""
				}
			}
		}
		if m.draft.Instance == "" {
			return warnG, "warn", "Select a Magpie gateway", "Focus Connection or Model to choose an instance."
		}
		if m.draft.Model == "" {
			if client == claudeClient {
				return warnG, "warn", "Select an API model", "Open Model to choose a provider/model."
			}
			return warnG, "warn", "Select a Magpie model", "Press Enter or Tab on Model to pick a model or group."
		}
		if m.draft.ResponsesFormat == responsesLite && m.automaticResponsesFormat() != "" && m.automaticResponsesFormat() != responsesLite {
			return warnG, "warn", "Responses Lite unavailable for route", "Adjust Options or pick a Lite-capable model."
		}
	}
	var parts []string
	if client == "codex" {
		parts = append(parts, "Codex "+orUnknown(shortCLIVersion(m.environment.CodexVersion)))
		if m.draft.Connection == "magpie" {
			parts = append(parts, "Magpie ("+m.draft.Instance+")")
			if auto := m.automaticResponsesFormat(); auto == responsesLite && m.draft.ResponsesFormat != responsesStandard {
				parts = append(parts, "Lite")
			}
		} else {
			parts = append(parts, "Native")
		}
	} else if client == agyClient {
		parts = append(parts, "Antigravity "+orUnknown(m.environment.AGYVersion), "Native Keychain")
	} else if m.newSessionUsesMagpie() {
		parts = append(parts, clientLabel(client), "Magpie ("+m.draft.Instance+")")
	} else {
		parts = append(parts, clientLabel(client), "Native")
	}
	return okG, "ok", "Ready · ^S Create", strings.Join(parts, " · ")
}

func newSessionClientDisplayLabel(client string) string {
	switch strings.ToLower(client) {
	case "codex":
		return "Codex"
	case agyClient:
		return agyLabel
	case "claude", "claude-code":
		return "Claude Code"
	case "pi":
		return "Pi"
	case "opencode":
		return "OpenCode"
	case "gemini", "gemini-cli":
		return "Gemini CLI"
	}
	return clientLabel(client)
}

func (m harborModel) newSessionNamePlaceholder() string {
	if m.selectedClient() == "codex" {
		return "First Codex title (optional)"
	}
	if m.selectedClient() == agyClient {
		return "Automatic Antigravity title (optional)"
	}
	return "Project and connection (optional)"
}

func (m harborModel) newFormWorkbenchFooter(split bool) ([]uiAction, string) {
	if m.formNameEditing {
		return []uiAction{
			{ID: "new-name-inline-save", Label: "Accept name", Key: "enter", Primary: true},
			{ID: "new-name-inline-cancel", Label: "Cancel edit", Key: "esc"},
		}, "Type session name · empty = automatic"
	}
	if m.formPane == "right" {
		if m.formDrawerMode == "search" {
			return []uiAction{
				{ID: "new-drawer-done-search", Label: "List", Key: "enter", Primary: true},
				{ID: "new-drawer-esc", Label: "Clear / back", Key: "esc"},
			}, "Type to filter · ↑↓ select"
		}
		if m.formDrawerMode == "custom-agy-model" {
			return []uiAction{
				{ID: "new-agy-model-custom-save", Label: "Apply model", Key: "enter", Primary: true},
				{ID: "new-drawer-esc", Label: "Back", Key: "esc"},
			}, "Enter model ID · empty = inherited"
		}
		switch m.formFocus {
		case formProject:
			return []uiAction{
				{ID: "dir-use", Label: "Use folder", Key: "enter", Primary: true},
				{ID: "dir-toggle-scope", Label: "Browse/Known", Key: "b"},
				{ID: "new-drawer-esc", Label: "Fields", Key: "esc"},
				{ID: "new-create", Label: "Create", Key: "ctrl+s"},
			}, "↑↓/jk select · ←→ open/up · / filter · ⇥ fields"
		case formClient:
			return []uiAction{
				{ID: "new-client-select", Label: "Select client", Key: "enter", Primary: true},
				{ID: "new-manage-cli", Label: "CLI clients", Key: "c"},
				{ID: "new-drawer-esc", Label: "Fields", Key: "esc"},
			}, "↑↓/jk select · ⇥ fields"
		case formProfile:
			return []uiAction{
				{ID: "new-profile-select", Label: "Select profile", Key: "enter", Primary: true},
				{ID: "new-drawer-esc", Label: "Fields", Key: "esc"},
			}, "↑↓/jk select · ⇥ fields"
		case formConnection, formInstance:
			return []uiAction{
				{ID: "selector-select", Label: "Select gateway", Key: "enter", Primary: true},
				{ID: "new-drawer-esc", Label: "Fields", Key: "esc"},
			}, "↑↓/jk select · / filter · ⇥ fields"
		case formModel:
			if m.selectedClient() == agyClient {
				return []uiAction{
					{ID: "new-agy-model-select", Label: "Apply model", Key: "enter", Primary: true},
					{ID: "new-agy-model-refresh", Label: "Refresh", Key: "r"},
					{ID: "new-drawer-esc", Label: "Fields", Key: "esc"},
					{ID: "new-create", Label: "Create", Key: "ctrl+s"},
				}, "↑↓/jk select · ←→/hl variant · / search · ⇥ fields"
			}
			if m.draft.Instance == "" {
				return []uiAction{
					{ID: "selector-select", Label: "Select gateway", Key: "enter", Primary: true},
					{ID: "new-drawer-esc", Label: "Fields", Key: "esc"},
				}, "↑↓/jk select · ⇥ fields"
			}
			return []uiAction{
				{ID: "selector-apply", Label: "Acknowledge & apply", Key: "enter", Primary: true},
				{ID: "selector-instances", Label: "Gateway", Key: "ctrl+o"},
				{ID: "new-drawer-esc", Label: "Fields", Key: "esc"},
				{ID: "new-create", Label: "Create", Key: "ctrl+s"},
			}, m.magpiePickerHint()
		case formOptions:
			return []uiAction{
				{ID: "new-open-full-options", Label: "Full editor", Key: "enter", Primary: true},
				{ID: "new-drawer-esc", Label: "Fields", Key: "esc"},
				{ID: "new-create", Label: "Create", Key: "ctrl+s"},
			}, "↑↓/jk options · ←→/hl change · ⇥ fields"
		}
	}

	actions := []uiAction{
		{ID: "new-create", Label: "Create", Key: "ctrl+s", Primary: true},
		{ID: "new-cancel", Label: "Cancel", Key: "esc"},
	}
	if m.creating {
		actions[0].Disabled = "Creating…"
	}
	clientMissing := (m.selectedClient() == "codex" && (m.environment.CodexVersion == "" || m.environment.CodexVersion == "unknown")) ||
		(m.selectedClient() == agyClient && m.environment.AGYVersion == "") || (m.selectedClient() == claudeClient && m.environment.ClaudeVersion == "")
	if clientMissing || m.formFocus == formClient {
		actions = append(actions, uiAction{ID: "new-manage-cli", Label: "CLI clients", Key: "c"})
	}
	if m.notice != "" {
		actions = append(actions, uiAction{ID: "new-details", Label: "Details", Key: "!"})
	}

	stepperFocused := m.formFocus == formClient || m.formFocus == formProfile || (m.formFocus == formConnection && m.draftSupportsMagpie())
	hint := "↑↓/jk fields"
	if stepperFocused {
		hint += " · ←→/hl switch"
	}
	hint += " · ↵ open"
	if split && m.formFieldSupportsRightDrawer(m.formFocus) {
		hint += " · ⇥ pane"
	}
	return actions, hint
}

const (
	newFormDiscardID = "new-discard"
	newFormKeepID    = "new-keep-draft"
)

func (m harborModel) newFormConfirmModal() uiConfirmModal {
	modal := uiConfirmModal{Title: "Discard session draft?", Danger: true,
		CancelLabel: "Keep editing", CancelID: newFormKeepID, ConfirmLabel: "Discard", ConfirmID: newFormDiscardID}
	if m.formDiscardClose {
		modal.Body = "Discard the draft and close Harbor?"
	}
	return modal
}

func (m harborModel) newFormWorkbenchPage() uiPage {
	p := newUIPage(m.width, m.height)
	headerTitle := "New session"
	if len(m.formSelectableProfiles()) <= 1 && m.draft.Profile != nil {
		headerTitle = "New session · " + m.profileDisplayLabel(m.draft.Profile)
	}
	p.title(headerTitle)
	p.PinnedTop = 1

	layout, bodyH, actions, hint, bottomNotes := m.newFormLayoutMetrics()
	focusID := ""
	if m.formFocus == formCreate {
		focusID = "new-create"
	} else if m.formFocus == formCancel {
		focusID = "new-cancel"
	}
	p.shortcuts(actions, focusID)
	p.Hint = hint

	if layout.Split {
		p.wheel.rightX = 1 + layout.LeftWidth + uiColumnDividerWidth
		left, right := layout.newPanes()
		leftActive := m.formPane != "right"
		left.Inactive = !leftActive
		right.Inactive = m.formFieldSupportsRightDrawer(m.formFocus) && leftActive
		leftFocused := m.renderNewFormLeftColumn(&left, bodyH, true)
		rightScroll := m.renderNewFormRightColumn(&right, bodyH)
		res := p.columns(left, right, uiColumnsOptions{
			Height:      bodyH,
			LeftFocus:   leftFocused,
			RightScroll: rightScroll,
		})
		if m.formFocus == formOptions {
			p.ListStart = res.RightStart
		} else {
			p.ListStart = right.ListStart
		}
	} else if m.formPane == "right" {
		narrow := layout.newSinglePane()
		scroll := m.renderNewFormRightColumn(&narrow, bodyH)
		res := p.singleColumn(narrow, uiSingleColumnOptions{Height: bodyH, Scroll: scroll, UseScroll: true})
		p.ListStart = narrow.ListStart
		if m.formFocus == formOptions {
			p.ListStart = res.Start
		}
	} else {
		narrow := layout.newSinglePane()
		leftFocused := m.renderNewFormLeftColumn(&narrow, bodyH, false)
		p.singleColumn(narrow, uiSingleColumnOptions{
			Height: bodyH,
			Focus:  leftFocused,
		})
	}

	for _, noteLine := range bottomNotes {
		p.line(noteLine)
	}
	return p.finish(0)
}

func (m harborModel) renderNewFormLeftColumn(page *uiPage, bodyH int, split bool) int {
	fields := m.workbenchFieldOrder()
	page.FieldColumn = 14
	leftActive := !split || m.formPane != "right"
	showBands := bodyH >= len(fields)+4
	showReadiness := bodyH >= len(fields)+6 || (split && bodyH >= len(fields)+3)
	focusedLine := 0

	readyClients := m.stepperCreationClients()
	clientSegs := make([]string, len(readyClients))
	clientSegIdx := -1
	valAvail := max(8, page.Width-2-page.controlColumn()-3)
	for i, c := range readyClients {
		kind := c.clientKind()
		lbl := friendlyClientLabel(c)
		if kind == agyClient {
			if valAvail < 25 {
				lbl = "AGY"
			} else if valAvail < 29 || len(readyClients) == 3 {
				lbl = "Antigravity"
			}
		} else if kind == "claude" && len(readyClients) == 3 {
			lbl = "Claude"
		}
		if len(readyClients) > 3 {
			lbl = newSessionClientDisplayLabel(kind)
		}
		clientSegs[i] = lbl
		if kind == m.selectedClient() {
			clientSegIdx = i
		}
	}

	profs := m.formSelectableProfiles()
	profSegs := make([]string, len(profs))
	profSegIdx := 0
	for i, prof := range profs {
		profSegs[i] = prof.Name
		if m.draft.Profile != nil && m.draft.Profile.ProfileID == prof.ID {
			profSegIdx = i
		}
	}

	for _, field := range fields {
		if showBands {
			switch field {
			case formProject:
				page.groupBand("Workspace", "")
			case formClient:
				page.groupBand("Runtime", "")
			}
		}
		label := m.formFieldLabel(field)
		id := "new-field:" + label
		active := m.formFocus == field
		hovered := m.rowHover == id || strings.HasPrefix(m.rowHover, id+":")

		if field == formName && m.formNameEditing {
			if active {
				focusedLine = len(page.Lines)
			}
			page.inlineInputRow(id, label, m.input, m.newSessionNamePlaceholder(), hovered)
			continue
		}

		row := uiControlRow{
			ID:         id,
			Label:      label,
			Cursor:     active,
			Selected:   active && !leftActive,
			Hovered:    hovered,
			ReadOnly:   m.formFieldReadOnly(field),
			ActivePane: leftActive,
		}

		switch field {
		case formProject:
			row.Value = middleTruncatePath(m.draft.Directory, valAvail)
			row.Applied = m.draft.Directory != ""
			row.Drill = true
		case formClient:
			row.Value = newSessionClientDisplayLabel(m.selectedClient())
			row.Applied = true
			if len(readyClients) >= 2 {
				row.Stepper = true
				row.Segments = clientSegs
				row.SegmentIdx = clientSegIdx
				row.SingleValue = len(readyClients) > 3
				if clientSegIdx >= 0 {
					row.Value = clientSegs[clientSegIdx]
				}
			} else {
				row.Drill = true
			}
		case formProfile:
			row.Value = m.profileShortLabel(m.draft.Profile)
			row.Applied = true
			row.Stepper = len(profs) > 1
			if len(profs) <= 3 {
				row.Segments = profSegs
				row.SegmentIdx = profSegIdx
			}
		case formConnection:
			if m.draftSupportsMagpie() {
				connIdx := 0
				val := "Native"
				if m.draft.Connection == "magpie" {
					connIdx = 1
					val = "Magpie"
					if m.draft.Instance != "" {
						val = "Magpie · " + m.draft.Instance
					}
				}
				row.Value = val
				row.Stepper = true
				row.Segments = []string{"Native", "Magpie"}
				row.SegmentIdx = connIdx
				row.Applied = true
			} else if m.selectedClient() == agyClient {
				row.Value = "Native · OS Keychain"
			} else {
				row.Value = "Native · " + m.selectedClient()
			}
		case formInstance:
			row.Value = firstNonEmpty(m.draft.Instance, "Choose instance")
			for _, instance := range m.newInstances {
				if instance.ID == m.draft.Instance && instance.Health == "blocked" {
					row.Value += " · blocked"
					row.Modified = true
					break
				}
			}
			row.Applied = m.draft.Instance != ""
			row.Drill = true
		case formModel:
			switch {
			case m.selectedClient() == agyClient:
				cur := ""
				if m.draft.AGYOptions != nil {
					cur = m.draft.AGYOptions.Model
				}
				row.Value = m.agyModelDisplayLabel(cur)
				row.Applied = cur != ""
				row.Drill = true
			case m.newSessionUsesMagpie():
				if m.draft.Model != "" {
					val := m.draft.Model
					if eff := codexOptionsValue(m.draft.CodexOptions).ReasoningEffort; eff != "" {
						val += " · " + eff
					}
					row.Value = val
					row.Applied = true
				} else {
					row.Value = "Choose " + m.magpieModelKind()
					row.Modified = true
				}
				row.Drill = true
			default:
				if m.selectedClient() == "codex" && m.environment.NativeConfig != "" {
					row.Value = m.environment.NativeConfig
				} else {
					if m.selectedClient() == claudeClient {
						row.Value = "Native Claude config"
					} else {
						row.Value = "Native " + m.selectedClient() + " config"
					}
				}
			}
		case formOptions:
			summary := m.newSessionOptionsSummaryForWidth(valAvail)
			row.Value = summary
			row.Applied = summary != "Inherited"
			row.Drill = true
		case formName:
			if m.draft.Name != "" {
				row.Value = m.draft.Name
				row.Applied = true
			} else {
				base := filepath.Base(filepath.Clean(m.draft.Directory))
				if base == "." || base == "/" || base == "" {
					row.Value = "Automatic"
				} else {
					row.Value = "Automatic · " + base
				}
			}
			row.Drill = true
		}
		if active {
			focusedLine = len(page.Lines)
		}
		page.controlRow(row)
	}

	if !split && m.selectedClient() == agyClient && bodyH-len(page.Lines) >= 2 {
		for _, ln := range strings.Split(ansi.Wrap("Shared OS Keychain login: external account switches outside Harbor cannot be verified.", max(1, page.Width-2), ""), "\n") {
			if len(page.Lines) < bodyH {
				page.line(paint(fg("muted"), ln))
			}
		}
	}

	if showReadiness && bodyH-len(page.Lines) >= 2 {
		if split {
			reserve := 2
			if bodyH-len(page.Lines) >= 3 {
				reserve = 3
			}
			for len(page.Lines) < bodyH-reserve {
				page.line("")
			}
			if reserve == 3 {
				div := "─"
				if asciiUI() {
					div = "-"
				}
				page.line(paint(fg("border"), strings.Repeat(div, max(1, page.Width-2))))
			}
		} else if bodyH-len(page.Lines) >= 3 {
			page.line("")
		}
		glyph, role, headline, subline := m.newSessionReadiness()
		w := max(1, page.Width-2)
		if len(page.Lines) < bodyH {
			glyphStyle := fg(role).Bold(true)
			headlineStyle := fg("text").Bold(true)
			if page.Inactive {
				glyphStyle = fg("muted")
				headlineStyle = fg("muted")
			}
			page.line(paint(glyphStyle, glyph+" ") + paint(headlineStyle, ansi.Truncate(headline, max(1, w-2), "…")))
		}
		if subline != "" && len(page.Lines) < bodyH {
			page.line(paint(fg("muted"), ansi.Truncate("  "+cleanUI(subline), w, "…")))
		}
	}
	return focusedLine
}

func appendBoundedNote(page *uiPage, bodyH int, text string) {
	w := max(1, page.Width-2)
	for _, ln := range strings.Split(ansi.Wrap(cleanUI(text), w, ""), "\n") {
		if len(page.Lines) >= bodyH {
			break
		}
		page.line(paint(fg("muted"), ln))
	}
}

func (m harborModel) renderNewFormRightColumn(page *uiPage, bodyH int) int {
	rightActive := m.formPane == "right"
	switch m.formFocus {
	case formProject:
		m.renderRightProjectDrawer(page, bodyH, rightActive)
	case formClient:
		m.renderRightClientDrawer(page, bodyH, rightActive)
	case formProfile:
		m.renderRightProfileDrawer(page, bodyH, rightActive)
	case formConnection, formInstance:
		m.renderRightConnectionDrawer(page, bodyH, rightActive)
	case formModel:
		m.renderRightModelDrawer(page, bodyH, rightActive)
	case formOptions:
		return m.renderRightOptionsDrawer(page, bodyH, rightActive)
	default:
		m.renderRightLaunchSummary(page, bodyH)
	}
	return 0
}

func (m harborModel) renderRightProjectDrawer(page *uiPage, bodyH int, active bool) {
	page.columnHeader("Project directory", active)
	d := m.picker
	entries := d.entries
	scope := d.scope
	if len(entries) == 0 && !d.searching && d.err == nil && d.filter == "" {
		entries = m.workbenchKnownDirectories()
		scope = "known sources"
	}
	var rows []directoryEntry
	if d.filter == "" {
		rows = entries
	} else {
		texts := make([]string, len(entries))
		for i, e := range entries {
			texts[i] = e.path
		}
		for _, h := range searchMatches(d.filter, texts) {
			rows = append(rows, entries[h.Index])
		}
	}

	searchFocused := active && m.formDrawerMode == "search"
	page.search(d.query.Value(), "Filter recent or type /path/…", searchFocused, d.query)
	scopeLabel := "Recent & workspace projects"
	if scope != "" && scope != "known sources" {
		scopeLabel = "Browse (" + scope + ") · " + shortenHomePath(d.root)
	}
	page.line(paint(fg("muted"), ansi.Truncate(scopeLabel, max(1, page.Width-2), "…")))
	if d.searching {
		page.line(paint(fg("title"), "Scanning directories…"))
	} else if d.err != nil {
		page.line(paint(fg("bad"), ansi.Truncate("Error: "+cleanUI(d.err.Error()), max(1, page.Width-2), "…")))
	} else if len(rows) == 0 {
		page.emptyState("No matching directories")
	}

	footerPreview := 2
	listTop := len(page.Lines)
	availRows := max(1, bodyH-listTop-footerPreview-1)
	cursor := min(max(0, d.cursor), max(0, len(rows)-1))
	start := m.listStart(cursor, availRows)
	page.ListStart = start
	page.FieldColumn = min(22, max(14, (page.Width-2)*42/100))
	for i := start; i < min(len(rows), start+availRows); i++ {
		e := rows[i]
		id := "dir-path:" + e.path
		selected := e.path == m.draft.Directory
		isCur := active && !searchFocused && i == cursor
		base := filepath.Base(e.path)
		if base == "/" || base == "." {
			base = e.path
		}
		note := shortenHomePath(e.path)
		if e.source != "" && e.source != "browse" {
			note = e.source + " · " + note
		}
		page.listRow(id, selectorMark(selected), base, note, m.rowStyle(id, isCur, selected))
	}
	page.scrollRail(listTop, len(page.Lines)-listTop, len(rows), start)

	if len(rows) > 0 && len(page.Lines)+2 <= bodyH {
		for len(page.Lines) < bodyH-2 {
			page.line("")
		}
		sel := rows[cursor]
		w := max(1, page.Width-2)
		pathRole := "value"
		if page.Inactive {
			pathRole = "muted"
		}
		page.line(paint(fg(pathRole), ansi.Truncate("Path: "+cleanUI(sel.path), w, "…")))
		if d.preview != "" && d.previewPath == sel.path {
			page.line(paint(fg("muted"), ansi.Truncate(cleanUI(d.preview), w, "…")))
		} else {
			page.line(paint(fg("muted"), "←/→ browse parent or subfolder · Enter selects"))
		}
	}
}

func (m harborModel) renderRightClientDrawer(page *uiPage, bodyH int, active bool) {
	page.columnHeader("AI CLI clients", active)
	allEntries := m.workbenchClientDrawerEntries()
	selectables := m.workbenchClientSelectableEntries()
	selCursor := min(max(0, m.clientCursor), max(0, len(selectables)-1))
	if !active {
		for i, s := range selectables {
			if !s.isToggle && s.client.clientKind() == m.selectedClient() {
				selCursor = i
				break
			}
		}
	}

	// Map selCursor to display index in allEntries so groupBand stays visible above the first item in a group.
	cursorItemIdx := 0
	selIdx := 0
	for i, e := range allEntries {
		if e.isBand {
			continue
		}
		if selIdx == selCursor {
			cursorItemIdx = i
			break
		}
		selIdx++
	}

	listTop := len(page.Lines)
	capRows := min(len(allEntries), max(3, bodyH-8))
	start := m.listStart(cursorItemIdx, capRows)
	if start > 0 && start < len(allEntries) && !allEntries[start].isBand && allEntries[start-1].isBand && cursorItemIdx-(start-1) < capRows {
		start--
	}
	page.ListStart = start

	page.FieldColumn = min(22, max(16, (page.Width-2)*40/100))
	curSel := 0
	for i := 0; i < start; i++ {
		if !allEntries[i].isBand {
			curSel++
		}
	}
	for i := start; i < min(len(allEntries), start+capRows); i++ {
		e := allEntries[i]
		if e.isBand {
			page.groupBand(e.bandTitle, e.bandMeta)
			continue
		}
		isCur := active && curSel == selCursor
		curSel++
		if e.isToggle {
			id := "new-client-toggle:missing"
			glyph := "▸"
			if e.expanded {
				glyph = "▾"
			}
			if asciiUI() {
				glyph = ">"
				if e.expanded {
					glyph = "v"
				}
			}
			label := fmt.Sprintf("%s Not installed / hook only (%d)", glyph, e.hiddenCount)
			rowSt := m.rowStyle(id, isCur, false)
			y := len(page.Lines)
			lineW := max(1, page.Width-2)
			role := "muted"
			if isCur {
				role = "brand"
			}
			page.line(rowSt.line(rowSt.marker()+label, role, lineW))
			page.hit(id, 1, y, lineW, 1)
			continue
		}
		c := e.client
		kind := c.clientKind()
		label := friendlyClientLabel(c)
		status := "Hook only · unverified"
		disabled := false
		if kind == "codex" {
			ver := shortCLIVersion(m.environment.CodexVersion)
			if ver != "" && ver != "unknown" {
				status = "Native + Magpie · " + ver
			} else {
				status = "Not installed · press c to install"
			}
		} else if kind == claudeClient && m.claudeClientAvailable(c) {
			status = "Native + Magpie · " + orUnknown(m.environment.ClaudeVersion)
		} else if kind == agyClient && (c.nativeExecutableReady() || m.environment.AGYVersion != "") {
			status = "Native only · " + orUnknown(shortCLIVersion(m.environment.AGYVersion))
		} else if c.nativeExecutableReady() {
			status = "Native executable · recovery unverified"
		} else {
			disabled = true
		}
		id := "new-client:" + c.Target
		selected := kind == m.selectedClient()
		rowSt := m.rowStyle(id, isCur, selected)
		rowSt.disabled = disabled
		page.listRow(id, selectorMark(selected), label, status, rowSt)
	}
	page.scrollRail(listTop, len(page.Lines)-listTop, len(allEntries), start)

	if len(selectables) > 0 && len(page.Lines)+3 <= bodyH {
		page.line("")
		focused := selectables[selCursor]
		w := max(1, page.Width-2)
		wrapMuted := func(s string) {
			for _, ln := range strings.Split(ansi.Wrap(cleanUI(s), w, ""), "\n") {
				if len(page.Lines) < bodyH-1 {
					page.line(paint(fg("muted"), ln))
				}
			}
		}
		if focused.isToggle {
			if focused.expanded {
				wrapMuted("Press Enter to collapse unverified hook-only targets.")
			} else {
				wrapMuted("Press Enter to inspect unverified Herdr hook targets that are not installed on PATH.")
			}
		} else {
			switch focused.client.clientKind() {
			case "codex":
				wrapMuted("Supports isolated Profiles, Native sign-in, Magpie routing, and Harbor status line.")
			case claudeClient:
				wrapMuted(claudeClientProfileNote)
			case agyClient:
				wrapMuted("Uses Google / Gemini Enterprise sign-in directly.")
			default:
				wrapMuted("Experimental native binary: identity and recovery depend on upstream Herdr hook reporting. Magpie routing is unavailable.")
			}
		}
		if len(page.Lines) < bodyH {
			id := "new-manage-cli"
			st := fg("brand")
			if page.Inactive {
				st = fg("muted")
			}
			if m.rowHover == id {
				st = st.Underline(true)
			}
			label := "Manage versions, updates & custom paths (c) ›"
			if asciiUI() {
				label = "Manage versions, updates & custom paths (c) >"
			}
			y := len(page.Lines)
			page.line(paint(st, ansi.Truncate(label, w, "…")))
			page.hit(id, 1, y, w, 1)
		}
	}
}

func (m harborModel) renderRightProfileDrawer(page *uiPage, bodyH int, active bool) {
	title := "Codex Profiles"
	if m.selectedClient() == claudeClient {
		title = "Claude Profiles"
	}
	page.columnHeader(title, active)
	profs := m.formSelectableProfiles()
	curIdx := 0
	for i, prof := range profs {
		if m.draft.Profile != nil && m.draft.Profile.ProfileID == prof.ID {
			curIdx = i
			break
		}
	}
	cursor := curIdx
	if active && m.profileCursor >= 0 && m.profileCursor < len(profs) {
		cursor = m.profileCursor
	}
	page.FieldColumn = min(24, max(16, (page.Width-2)*45/100))
	listTop := len(page.Lines)
	capRows := min(len(profs), max(2, bodyH-5))
	start := m.listStart(cursor, capRows)
	page.ListStart = start
	for i := start; i < min(len(profs), start+capRows); i++ {
		prof := profs[i]
		id := "new-profile:" + prof.ID
		selected := m.draft.Profile != nil && m.draft.Profile.ProfileID == prof.ID
		page.listRow(id, selectorMark(selected), prof.Name, string(prof.Kind), m.rowStyle(id, active && i == cursor, selected))
	}
	page.scrollRail(listTop, len(page.Lines)-listTop, len(profs), start)
	if m.selectedClient() == "codex" && len(page.Lines)+2 <= bodyH {
		page.line("")
		appendBoundedNote(page, bodyH, "Each isolated Profile keeps its own CODEX_HOME, login, history, and remembered launch options.")
	}
}

func (m harborModel) renderRightConnectionDrawer(page *uiPage, bodyH int, active bool) {
	if m.selectedClient() == agyClient {
		page.columnHeader("Native sign-in", false)
		page.line("")
		appendBoundedNote(page, bodyH, "Antigravity CLI uses Google / Gemini Enterprise sign-in directly.")
		if len(page.Lines)+1 < bodyH {
			page.line("")
			appendBoundedNote(page, bodyH, "External /logout or account switches outside Harbor cannot be intercepted. Magpie gateway routing is disabled for Antigravity sessions.")
		}
		return
	}
	if m.draft.Connection != "magpie" {
		page.columnHeader("Native connection", false)
		w := max(1, page.Width-2)
		page.line("")
		if m.environment.LocalHome != "" && len(page.Lines) < bodyH {
			page.line(kvw("Client home", ansi.Truncate(shortenHomePath(m.environment.LocalHome), max(1, w-16), "…"), 15))
		}
		if m.environment.NativeConfig != "" && len(page.Lines) < bodyH {
			page.line(kvw("Configuration", ansi.Truncate(cleanUI(m.environment.NativeConfig), max(1, w-16), "…"), 15))
		}
		if len(page.Lines)+1 < bodyH {
			page.line("")
			appendBoundedNote(page, bodyH, "Uses this Profile's native settings and login directly. Switch Connection with ←/→ to route via Magpie.")
		}
		return
	}

	page.columnHeader("Magpie gateways", active)
	if m.workbenchMagpieBusy && len(m.newInstances) == 0 {
		page.emptyState("Loading Magpie gateways…")
		return
	}
	searchFocused := active && m.formDrawerMode == "search"
	if len(m.newInstances) > 2 || m.instanceFilter != "" || searchFocused {
		page.search(m.instanceFilter, "Filter gateways", searchFocused, m.input)
	}
	rows := m.instanceRows()
	if len(rows) == 0 {
		page.emptyState("No Magpie gateways registered — open Connections to start or bind one.")
		return
	}
	cursor := min(max(0, m.instanceCursor), len(rows)-1)
	if !active && m.draft.Instance != "" {
		for i, r := range rows {
			if r.ID == m.draft.Instance {
				cursor = i
				break
			}
		}
	}
	listTop := len(page.Lines)
	capRows := min(len(rows), max(2, bodyH-listTop-6))
	start := m.listStart(cursor, capRows)
	page.ListStart = start
	page.FieldColumn = min(24, max(16, (page.Width-2)*45/100))
	for i := start; i < min(len(rows), start+capRows); i++ {
		r := rows[i]
		id := "selector-instance:" + r.ID
		selected := m.draft.Instance == r.ID
		page.listRow(id, selectorMark(selected), r.Name, r.ID+" · "+r.Health, m.rowStyle(id, active && !searchFocused && i == cursor, selected))
	}
	page.scrollRail(listTop, len(page.Lines)-listTop, len(rows), start)

	if len(page.Lines)+3 <= bodyH {
		page.line("")
		focused := rows[cursor]
		w := max(1, page.Width-2)
		addDetailKV := func(label, val string) {
			if page.Inactive {
				page.line(paint(fg("muted"), label+strings.Repeat(" ", max(2, 13-ansi.StringWidth(label)))+val))
				return
			}
			page.line(kvw(label, val, 13))
		}
		if len(page.Lines) < bodyH {
			addDetailKV("Address", ansi.Truncate(orUnknown(focused.Address), max(1, w-14), "…"))
		}
		if focused.ConfigDir != "" && len(page.Lines) < bodyH {
			addDetailKV("Config", ansi.Truncate(shortenHomePath(focused.ConfigDir), max(1, w-14), "…"))
		}
		if m.selectedClient() == claudeClient && focused.Detail != "" && m.notice == "" {
			appendBoundedNote(page, bodyH, focused.Detail)
		}
		for _, warning := range focused.Warnings {
			appendBoundedNote(page, bodyH, warning)
		}
	}
}

func (m harborModel) renderRightModelDrawer(page *uiPage, bodyH int, active bool) {
	if m.selectedClient() == agyClient {
		m.renderRightAGYModelDrawer(page, bodyH, active)
		return
	}
	if !m.newSessionUsesMagpie() {
		page.columnHeader("Native model configuration", false)
		page.line("")
		if m.environment.NativeConfig != "" {
			appendBoundedNote(page, bodyH, m.environment.NativeConfig)
		} else {
			appendBoundedNote(page, bodyH, "Native sessions use the model configured inside the CLI.")
		}
		return
	}
	if m.draft.Instance == "" {
		m.renderRightConnectionDrawer(page, bodyH, active)
		return
	}

	page.columnHeader("Model · "+m.draft.Instance, active)
	if m.workbenchMagpieBusy && (len(m.models) == 0 || m.modelsInstance != m.draft.Instance) {
		page.emptyState("Loading models from Magpie…")
		return
	}
	searchFocused := active && m.formDrawerMode == "search"
	page.search(m.catalogFilter, m.magpieFilterLabel(), searchFocused, m.input)

	if m.selectedClient() == claudeClient && m.modelsInstance != m.draft.Instance && m.notice != "" {
		return
	}
	rows := m.filteredModels()
	cursor := min(max(0, m.catalogCursor), max(0, len(rows)-1))
	if !active && m.draft.Model != "" {
		for i, r := range rows {
			if r.ID == m.draft.Model {
				cursor = i
				break
			}
		}
	}
	var focusedEfforts []string
	var focusedEffort string
	var focusedUnsupported bool
	var focusedModel catalogModel
	if len(rows) > 0 {
		focusedModel = rows[cursor]
		focusedEfforts = m.catalogModelEfforts(focusedModel)
		if len(focusedEfforts) > 0 {
			focusedEffort, focusedUnsupported = m.catalogSelectedEffort(focusedModel)
		}
	}

	showGroups := false
	if strings.TrimSpace(m.catalogFilter) == "" && len(rows) > 0 {
		distinct := map[string]bool{}
		hasNamed := false
		for _, r := range rows {
			gk, _ := catalogModelGroup(r)
			distinct[gk] = true
			if gk != "other" {
				hasNamed = true
			}
		}
		showGroups = len(distinct) >= 2 || (hasNamed && len(rows) >= 3)
	}

	footerReserve := 2 // divider + disclosure
	if len(focusedEfforts) > 0 {
		footerReserve += 2
	}
	listTop := len(page.Lines)
	capRows := max(1, bodyH-listTop-footerReserve)

	listItems := make([]uiListItem, len(rows))
	for i, r := range rows {
		gk, gtitle := catalogModelGroup(r)
		id := "selector-model:" + r.ID
		selected := m.draft.Instance != "" && m.draft.Model == r.ID
		listItems[i] = uiListItem{
			ID:         id,
			Icon:       selectorListIcon(selected),
			Label:      r.ID,
			Value:      catalogModelRowNote(r, showGroups),
			GroupKey:   gk,
			GroupTitle: gtitle,
			Row:        m.rowStyle(id, active && i == cursor, selected),
		}
	}
	page.list(uiListSpec{
		Items:         listItems,
		Height:        capRows,
		Cursor:        cursor,
		ShowGroups:    showGroups,
		Query:         m.catalogFilter,
		EmptyText:     m.magpieModelEmptyState(),
		WindowStartFn: m.listWindowStart,
	})

	w := max(1, page.Width-2)
	if len(page.Lines) < bodyH {
		div := "─"
		if asciiUI() {
			div = "-"
		}
		page.line(paint(fg("border"), strings.Repeat(div, w)))
	}
	if len(focusedEfforts) > 0 && len(page.Lines) < bodyH {
		draftEffort := codexOptionsValue(m.draft.CodexOptions).ReasoningEffort
		bar := buildCodexReasoningInlineBar("wb-codex-effort", focusedModel, focusedEfforts, focusedEffort, draftEffort, focusedUnsupported, w)
		bar.ShowDetail = uiBoolPtr(len(page.Lines)+2 < bodyH)
		page.inlineChoiceBar(bar)
	}
	if len(page.Lines) < bodyH {
		disc := "Auxiliary calls may use other providers; group members can change."
		if m.selectedClient() == claudeClient {
			disc = "Auxiliary calls may use other providers."
		} else if m.draftInstanceExternal() {
			disc = "External Magpie: group members cannot be verified; auxiliary calls may route elsewhere."
		}
		page.line(paint(fg("muted"), ansi.Truncate(disc, w, "…")))
	}
}

func (m harborModel) renderRightAGYModelDrawer(page *uiPage, bodyH int, active bool) {
	page.columnHeader("Antigravity model", active)
	w := max(1, page.Width-2)
	if active && m.formDrawerMode == "custom-agy-model" {
		page.line(paint(fg("muted"), "Enter a custom model ID (--model), or leave empty to inherit:"))
		for _, ln := range strings.Split(textEntry(m.input, page.Width, "e.g. gemini-4-neon-high · empty = inherited"), "\n") {
			if len(page.Lines) < bodyH {
				page.line(ln)
			}
		}
		return
	}

	searchFocused := active && m.formDrawerMode == "search"
	page.search(m.input.Value(), "Filter models", searchFocused, m.input)

	rows := m.visibleAGYModelRows()
	current := ""
	if m.draft.AGYOptions != nil {
		current = m.draft.AGYOptions.Model
	}
	matchedCurrent := current == ""
	for _, cand := range m.agyModels {
		if cand.ID == current {
			matchedCurrent = true
			break
		}
	}
	appliedValue := current
	if !matchedCurrent {
		appliedValue = customAGYOption
	}
	cursor := min(max(0, m.agyModelsCursor), max(0, len(rows)-1))
	var focusedFamily *agyModelFamily
	focusedVariantIdx := 0
	if len(rows) > 0 && rows[cursor].Family != nil && len(rows[cursor].Family.Variants) > 1 {
		focusedFamily = rows[cursor].Family
		focusedVariantIdx = m.agyModelVariantIndex(*focusedFamily, current, strings.ToLower(strings.TrimSpace(m.input.Value())))
	}
	statusNote := ""
	if m.agyModelsLoading {
		if len(m.agyModels) > 0 {
			statusNote = "Refreshing models in background…"
		} else {
			statusNote = "Loading models from agy models… (~20s cold start)"
		}
	} else if m.agyModelsNotice != "" {
		statusNote = cleanUI(m.agyModelsNotice)
	}

	reserve := 0
	showVariantDetail := m.width >= 90
	if focusedFamily != nil {
		reserve++
		if showVariantDetail {
			reserve++
		}
	}
	if statusNote != "" {
		reserve++
	}
	listTop := len(page.Lines)
	capRows := max(1, bodyH-listTop-reserve)

	listItems := make([]uiListItem, len(rows))
	for i, row := range rows {
		id := "new-agy-model:" + row.Key
		applied := row.Value == appliedValue
		if !applied && row.Family != nil && current != "" {
			for _, v := range row.Family.Variants {
				if v.ID == current {
					applied = true
					break
				}
			}
		}
		listItems[i] = uiListItem{
			ID:    id,
			Icon:  selectorListIcon(applied),
			Label: row.Title,
			Value: row.Note,
			Row:   m.rowStyle(id, active && !searchFocused && i == cursor, applied),
		}
	}
	page.list(uiListSpec{
		Items:         listItems,
		Height:        capRows,
		Cursor:        cursor,
		Query:         m.input.Value(),
		EmptyText:     "No matching models.",
		WindowStartFn: m.listWindowStart,
	})

	if focusedFamily != nil && len(page.Lines) < bodyH {
		bar := buildAGYVariantInlineBar("wb-agy-variant", *focusedFamily, focusedVariantIdx, w)
		bar.ShowDetail = uiBoolPtr(showVariantDetail && len(page.Lines)+1 < bodyH)
		page.inlineChoiceBar(bar)
	}
	if statusNote != "" && len(page.Lines) < bodyH {
		appendBoundedNote(page, bodyH, statusNote)
	}
}

func (m harborModel) buildDraftCodexEditor() codexOptionEditor {
	ed := codexOptionEditor{
		returnScreen: "new-form",
		value:        codexOptionsValue(m.draft.CodexOptions),
	}
	if m.newSessionUsesMagpie() {
		ed.responsesFormat = m.draft.ResponsesFormat
		if ed.responsesFormat == "" {
			ed.responsesFormat = responsesAutomatic
		}
		ed.automaticResponses = m.automaticResponsesFormat()
		switch {
		case m.draft.Model == "":
			ed.responsesLiteUnavailable = "Choose a Magpie model to check Lite support."
		case ed.automaticResponses == "":
			ed.responsesLiteUnavailable = "Lite support could not be checked."
		case ed.automaticResponses == responsesStandard:
			ed.responsesLiteUnavailable = "This route does not advertise Responses Lite."
		}
	}
	fields := ed.fields()
	idx := min(max(0, m.formOptionsField), max(0, len(fields)-1))
	if len(fields) > 0 {
		ed.field = fields[idx]
	}
	return ed
}

func (m harborModel) buildDraftAGYEditor() agyOptionEditor {
	ed := agyOptionEditor{
		returnScreen: "new-form",
		value:        agyOptionsValue(m.draft.AGYOptions),
		binding:      m.draft.Profile,
		project:      m.draft.Directory,
	}
	if m.agyModelsLoaded && len(m.agyModels) > 0 {
		ed.models = &agyModelsLoaded{choices: agyModelChoices{Models: m.agyModels, Notice: m.agyModelsNotice}}
	}
	fields := ed.fields()
	idx := min(max(0, m.formOptionsField), max(0, len(fields)-1))
	if len(fields) > 0 {
		ed.field = fields[idx]
	}
	return ed
}

func (m harborModel) optionsDrawerScroll(page *uiPage, bodyH, rightFocused int, bandBody map[int]bool) int {
	pinned := min(1, len(page.Lines))
	bodyAvail := max(1, bodyH-pinned)
	bodyTotal := max(0, len(page.Lines)-pinned)
	maxScroll := max(0, bodyTotal-bodyAvail)
	focusBody := max(0, rightFocused-pinned)

	var start int
	pinnedByMouse := m.mouseListScreen == m.screen
	if pinnedByMouse {
		start = clampScroll(m.mouseListStart, 0, maxScroll)
		if focusBody < start {
			start = focusBody
			pinnedByMouse = false
		} else if focusBody >= start+bodyAvail {
			start = clampScroll(focusBody-bodyAvail+1, 0, maxScroll)
			pinnedByMouse = false
		}
	} else {
		start = clampScroll(focusBody-bodyAvail+1, 0, maxScroll)
	}
	if !pinnedByMouse && start > 0 && bandBody[start-1] && focusBody-(start-1) < bodyAvail {
		start--
	}
	page.ListStart = start
	return start
}

func (m harborModel) renderRightOptionsDrawer(page *uiPage, bodyH int, active bool) int {
	page.PinnedTop = 1
	if m.selectedClient() == claudeClient {
		page.columnHeader("Claude launch options", active)
		o := claudeOptionsValue(m.draft.ClaudeOptions)
		for i := 0; i < 2; i++ {
			label, v, _ := claudeOptionData(o, i)
			uiReadOnlyKV(page, label, claudeOptionLabel(v), 16)
		}
		page.line("")
		uiWrapRoleLines(page, "Enter to edit this session’s launch options.", "muted")
		return 0
	}
	rightFocused := 0
	bandBody := map[int]bool{}
	markBand := func(title string) {
		bandBody[max(0, len(page.Lines)-1)] = true
		page.groupBand(title, "")
	}
	if m.selectedClient() == agyClient {
		page.columnHeader("Antigravity launch options", active)
		ed := m.buildDraftAGYEditor()
		fields := ed.fields()
		cursorIdx := min(max(0, m.formOptionsField), max(0, len(fields)-1))
		for _, f := range fields {
			page.FieldColumn = max(page.FieldColumn, 4+ansi.StringWidth(agyOptionLabels[f]))
		}
		for idx, f := range fields {
			if idx == 0 {
				markBand("Execution")
			} else if f == agyOptionAutoCompact {
				markBand("Context")
			} else if f == agyOptionAdditionalDirs {
				markBand("Workspace")
			}
			id := fmt.Sprintf("wb-agy-opt:%d", idx)
			stepper := len(ed.quickChoicesFor(f)) > 1
			hovered := m.rowHover == id || strings.HasPrefix(m.rowHover, id+":")
			if idx == cursorIdx {
				rightFocused = len(page.Lines)
			}
			page.controlRow(uiControlRow{
				ID:         id,
				Label:      agyOptionLabels[f],
				Value:      ed.displayField(f),
				Cursor:     idx == cursorIdx,
				Hovered:    hovered,
				Applied:    ed.fieldApplied(f),
				ActivePane: active,
				Stepper:    stepper,
				Drill:      !stepper,
			})
		}
		page.line("")
		addCodexOptionNote(page, ed.choiceDescription(ed.currentChoice()))
		return m.optionsDrawerScroll(page, bodyH, rightFocused, bandBody)
	}

	page.columnHeader("Codex launch options", active)
	ed := m.buildDraftCodexEditor()
	fields := ed.fields()
	cursorIdx := min(max(0, m.formOptionsField), max(0, len(fields)-1))
	for _, f := range fields {
		page.FieldColumn = max(page.FieldColumn, 4+ansi.StringWidth(codexOptionLabels[f]))
	}
	for idx, f := range fields {
		switch f {
		case optionSandbox:
			markBand("Execution")
		case optionWindow:
			markBand("Context")
		case optionPostTurn:
			markBand("Advanced")
		}
		val := ed.value.displayField(f)
		if f == optionResponsesFormat {
			val = ed.responsesFormat.label()
		} else if isContextOption(f) {
			numEd := ed
			numEd.field = f
			val = contextTokens(*numEd.number())
		}
		id := fmt.Sprintf("wb-codex-opt:%d", idx)
		stepper := len(ed.quickChoicesFor(f)) > 1
		hovered := m.rowHover == id || strings.HasPrefix(m.rowHover, id+":")
		if idx == cursorIdx {
			rightFocused = len(page.Lines)
		}
		page.controlRow(uiControlRow{
			ID:         id,
			Label:      codexOptionLabels[f],
			Value:      val,
			Cursor:     idx == cursorIdx,
			Hovered:    hovered,
			Applied:    ed.fieldApplied(f),
			ActivePane: active,
			Stepper:    stepper,
			Drill:      !stepper,
		})
	}
	page.line("")
	addCodexOptionNote(page, ed.choiceDescription(ed.currentChoice()))
	return m.optionsDrawerScroll(page, bodyH, rightFocused, bandBody)
}

func (m harborModel) renderRightLaunchSummary(page *uiPage, bodyH int) {
	page.columnHeader("Launch summary", false)
	w := max(1, page.Width-2)
	addRow := func(label, val string) {
		if val == "" || len(page.Lines) >= bodyH {
			return
		}
		page.line(kvw(label, ansi.Truncate(cleanUI(val), max(1, w-16), "…"), 15))
	}
	page.line("")
	addRow("Project", shortenHomePath(m.draft.Directory))
	name := m.draft.Name
	if name == "" {
		name = "Automatic (" + m.newSessionNamePlaceholder() + ")"
	}
	addRow("Session name", name)
	client := m.selectedClient()
	ver := ""
	if client == "codex" {
		ver = shortCLIVersion(m.environment.CodexVersion)
	} else if client == agyClient {
		ver = shortCLIVersion(m.environment.AGYVersion)
	} else if client == claudeClient {
		ver = shortCLIVersion(m.environment.ClaudeVersion)
	}
	addRow("Client", strings.TrimSpace(newSessionClientDisplayLabel(client)+" "+ver))
	if m.draft.Profile != nil {
		addRow("Profile", m.profileDisplayLabel(m.draft.Profile))
	}
	if m.newSessionUsesMagpie() {
		addRow("Connection", "Magpie · "+firstNonEmpty(m.draft.Instance, "choose gateway"))
		addRow("Model", firstNonEmpty(m.draft.Model, "choose model"))
	} else {
		addRow("Connection", "Native")
		if client == claudeClient {
			addRow("Model", "Native Claude config")
		}
		if client == agyClient {
			cur := ""
			if m.draft.AGYOptions != nil {
				cur = m.draft.AGYOptions.Model
			}
			addRow("Model", m.agyModelDisplayLabel(cur))
		}
	}
	if m.formFieldVisible(formOptions) {
		addRow("Options", m.newSessionOptionsSummaryForWidth(max(12, w-16)))
	}
	if client == claudeClient && m.formFocus == formName {
		for _, line := range m.claudeDraftNoteLines(page.Width) {
			if len(page.Lines) < bodyH {
				page.line(line)
			}
		}
	} else if m.newSessionUsesMagpie() && len(page.Lines)+2 <= bodyH {
		page.line("")
		appendBoundedNote(page, bodyH, "Opens a focused Herdr tab. Auxiliary calls may route to other providers.")
	}
}

func (m harborModel) cycleDraftOptionInline(delta int) (tea.Model, tea.Cmd, bool) {
	if m.selectedClient() == agyClient {
		ed := m.buildDraftAGYEditor()
		if len(ed.quickChoices()) <= 1 {
			return m, nil, true
		}
		ed.cycleChoice(delta)
		m.draft.AGYOptions = ed.value.saved()
		m.environment.AGYOptions = agyOptionsValue(ed.value.remembered())
		m.draft.RecoveryChoice = ""
		if service, ok := m.service.(agyOptionService); ok && m.draft.Profile != nil {
			binding := *m.draft.Profile
			rem := agyOptionsValue(ed.value.remembered())
			return m, func() tea.Msg {
				_ = service.RememberAGYOptions(binding, rem)
				return nil
			}, true
		}
		return m, nil, true
	}
	ed := m.buildDraftCodexEditor()
	if len(ed.quickChoices()) <= 1 {
		return m, nil, true
	}
	ed.cycleChoice(delta)
	return m.saveDraftCodexEditor(ed)
}

func (m harborModel) cycleFormClient(delta int) (tea.Model, tea.Cmd, bool) {
	ready := m.stepperCreationClients()
	if len(ready) <= 1 {
		return m, nil, true
	}
	idx := 0
	for i, c := range ready {
		if c.clientKind() == m.selectedClient() {
			idx = i
			break
		}
	}
	next := ready[(idx+len(ready)+delta)%len(ready)]
	return activateClient(m, next)
}

func (m harborModel) cycleFormProfile(delta int) (tea.Model, tea.Cmd, bool) {
	profs := m.formSelectableProfiles()
	if len(profs) <= 1 {
		return m, nil, true
	}
	idx := 0
	for i, p := range profs {
		if m.draft.Profile != nil && m.draft.Profile.ProfileID == p.ID {
			idx = i
			break
		}
	}
	return m.selectDraftProfile(profs[(idx+len(profs)+delta)%len(profs)])
}

func (m harborModel) selectDraftProfile(p profile) (tea.Model, tea.Cmd, bool) {
	if m.selectedClient() == claudeClient {
		return m.switchDraftClaudeProfile(&p)
	}
	binding, err := bindingOf(p, "codex")
	if err != nil {
		return m, nil, true
	}
	return m.switchDraftCodexProfile(binding)
}

func (m harborModel) setFormConnectionMode(mode string) (tea.Model, tea.Cmd, bool) {
	if !m.draftSupportsMagpie() {
		m.notice = "Antigravity CLI uses Native sign-in only; Magpie routing is disabled."
		return m, nil, true
	}
	if mode == m.draft.Connection {
		return m, nil, true
	}
	m.notice = ""
	m.draft.RecoveryChoice = ""
	m.draft.Connection = mode
	if mode == "local" {
		m.workbenchMagpieGen++
		m.workbenchMagpieBusy = false
		if m.selectedClient() == claudeClient {
			m.draft.Instance, m.draft.Model = "", ""
			m.models, m.modelsInstance = nil, ""
		}
		m.draft.ResponsesFormat, m.draft.ResponsesLiteModel = "", ""
		m.rememberConnection()
		m.ensureValidFormFocus()
		return m, nil, true
	}
	m.rememberConnection()
	cmd := m.prefetchWorkbenchMagpie()
	return m, cmd, true
}

func (m harborModel) openCLIFromNewForm() (tea.Model, tea.Cmd, bool) {
	m.cliReturn = "new-form"
	m.screen = "cli-clients"
	m.scroll = 0
	m.notice = ""
	return m, m.beginCLIInspect(), true
}

func (m *harborModel) enterWorkbenchRightPane() tea.Cmd {
	m.formPane = "right"
	m.formDrawerMode = ""
	m.notice = ""
	switch m.formFocus {
	case formProject:
		return m.ensureWorkbenchPicker()
	case formClient:
		for i, e := range m.workbenchClientSelectableEntries() {
			if !e.isToggle && e.client.clientKind() == m.selectedClient() {
				m.clientCursor = i
				break
			}
		}
	case formProfile:
		for i, p := range m.formSelectableProfiles() {
			if m.draft.Profile != nil && m.draft.Profile.ProfileID == p.ID {
				m.profileCursor = i
				break
			}
		}
	case formConnection, formInstance:
		if m.newSessionUsesMagpie() && len(m.newInstances) == 0 {
			return m.prefetchWorkbenchMagpie()
		}
	case formModel:
		if m.selectedClient() == agyClient {
			m.input.SetValue("")
			m.input.Blur()
			m.syncAGYModelPickerCursor()
			return m.prefetchAGYModels(false)
		}
		if m.newSessionUsesMagpie() {
			if m.draft.Instance != "" {
				for i, r := range m.filteredModels() {
					if r.ID == m.draft.Model {
						m.catalogCursor = i
						break
					}
				}
			}
			if len(m.newInstances) == 0 || (m.draft.Instance != "" && len(m.models) == 0) {
				return m.prefetchWorkbenchMagpie()
			}
		}
	}
	return nil
}

func (m harborModel) applyRightMagpieModel() (tea.Model, tea.Cmd, bool) {
	if m.selectedClient() == claudeClient && (m.workbenchMagpieBusy || m.modelsInstance != m.draft.Instance) {
		return m, nil, true
	}
	rows := m.filteredModels()
	if len(rows) == 0 {
		return m, nil, true
	}
	cursor := min(max(0, m.catalogCursor), len(rows)-1)
	row := rows[cursor]
	modelID, instance := row.ID, m.draft.Instance
	nextOpts := codexOptionsValue(m.draft.CodexOptions)
	updateEffort := len(m.catalogModelEfforts(row)) > 0
	effortChanged := false
	if updateEffort {
		chosenEffort, _ := m.catalogSelectedEffort(row)
		if chosenEffort != nextOpts.ReasoningEffort {
			nextOpts.ReasoningEffort = chosenEffort
			effortChanged = true
		}
	} else if nextOpts.ReasoningEffort != "" {
		nextOpts.ReasoningEffort = ""
		effortChanged = true
	}
	var rememberErr error
	var binding *profileBinding
	if m.draft.Profile != nil && m.draft.Profile.EnvironmentID != "" {
		cp := *m.draft.Profile
		binding = &cp
	}
	return m.serviceTask(func() error {
		ack, err := m.service.AuxiliaryAcknowledged(instance)
		if err == nil && !ack {
			err = m.service.AcknowledgeAuxiliary(instance)
		}
		if err == nil && binding != nil {
			rememberErr = m.service.RememberMagpieSelection(*binding, instance, modelID)
			if rememberErr == nil && effortChanged {
				if optSvc, ok := m.service.(codexOptionService); ok {
					rememberErr = optSvc.RememberCodexOptions(*binding, nextOpts)
				}
			}
		}
		return err
	}, func(n *harborModel, err error) tea.Cmd {
		if err != nil {
			n.notice = err.Error()
			return nil
		}
		n.setDraftModel(modelID)
		n.draft.CodexOptions = nextOpts.saved()
		n.environment.CodexOptions = nextOpts
		n.catalogEfforts = nil
		n.catalogFilter = ""
		n.rememberConnection()
		n.formPane = "left"
		n.formDrawerMode = ""
		n.input.SetValue("")
		n.input.Blur()
		n.notice = ""
		if rememberErr != nil {
			n.notice = "Model applied but its selection could not be remembered: " + rememberErr.Error()
		}
		return nil
	})
}

func (m harborModel) newFormWorkbenchInput(msg tea.Msg) (tea.Model, tea.Cmd, bool) {
	if loaded, ok := msg.(appWorkbenchMagpieLoaded); ok {
		if loaded.generation != m.workbenchMagpieGen || !m.formActive || !m.newSessionUsesMagpie() {
			return m, nil, true
		}
		m.workbenchMagpieBusy = false
		if loaded.err != nil {
			if len(loaded.instances) > 0 {
				m.newInstances = loaded.instances
			}
			if m.selectedClient() == claudeClient {
				m.draft.Instance = firstNonEmpty(loaded.instanceID, m.draft.Instance)
				m.models, m.modelsInstance = nil, ""
			}
			m.notice = loaded.err.Error()
			return m, nil, true
		}
		m.newInstances = loaded.instances
		if loaded.instanceID != "" {
			unchanged := reflect.DeepEqual(m.draft, m.formInitialDraft)
			if m.selectedClient() == claudeClient && m.draft.Model != "" && !slices.ContainsFunc(loaded.models, func(model catalogModel) bool { return model.ID == m.draft.Model }) {
				m.notice = requireClaudeMagpieModel(loaded.models, m.draft.Model).Error()
				m.setDraftModel("")
			}
			m.draft.Instance = loaded.instanceID
			if unchanged {
				m.formInitialDraft = m.draft
			}
			m.models = loaded.models
			m.modelsInstance = loaded.instanceID
			if m.draft.Model != "" {
				for i, r := range m.filteredModels() {
					if r.ID == m.draft.Model {
						m.catalogCursor = i
						break
					}
				}
			}
		}
		return m, nil, true
	}

	if m.screen != "new-form" || !m.formActive {
		return m, nil, false
	}

	if mouse, ok := msg.(tea.MouseMsg); ok {
		return m.newFormWorkbenchMouse(toUIMouseEvent(mouse), m.mousePageState())
	}
	split := m.newFormColumnLayout().Split
	k, ok := textInputKey(msg)
	if !ok {
		return m, nil, false
	}

	if k == "ctrl+s" {
		if m.formNameEditing {
			val := m.input.Value()
			if val != "" {
				if err := validateSessionName(val); err != nil {
					m.notice = err.Error()
					return m, nil, true
				}
			}
			m.draft.Name = val
			m.formNameEditing = false
			m.input.Blur()
		}
		m.formPane = "left"
		m.formDrawerMode = ""
		m.formFocus = formCreate
		n, c := m.updateForm(uiKey("enter"))
		return n, c, true
	}

	if m.formNameEditing {
		switch k {
		case "esc":
			m.draft.Name = m.formNameSaved
			m.formNameEditing = false
			m.notice = ""
			m.input.Blur()
			return m, nil, true
		case "enter":
			val := m.input.Value()
			if val != "" {
				if err := validateSessionName(val); err != nil {
					m.notice = err.Error()
					return m, nil, true
				}
			}
			m.draft.Name = val
			m.formNameEditing = false
			m.notice = ""
			m.input.Blur()
			return m, nil, true
		default:
			var cmd tea.Cmd
			m.input, cmd = m.input.Update(msg)
			return m, cmd, true
		}
	}

	if k == "tab" || k == "shift+tab" {
		if m.formPane == "right" {
			m.formPane = "left"
			m.formDrawerMode = ""
			m.catalogEfforts = nil
			m.input.Blur()
			return m, nil, true
		}
		if split && m.formHasRightDrawer(m.formFocus) {
			cmd := m.enterWorkbenchRightPane()
			return m, cmd, true
		}
		return m, nil, true
	}

	if m.formPane == "right" {
		return m.newFormRightPaneKey(msg)
	}

	if k == "?" || k == "!" {
		n, c := m.update(msg)
		return n, c, true
	}

	switch k {
	case "esc":
		return m.cancelNewForm()
	case "c":
		clientMissing := (m.selectedClient() == "codex" && (m.environment.CodexVersion == "" || m.environment.CodexVersion == "unknown")) ||
			(m.selectedClient() == agyClient && m.environment.AGYVersion == "") || (m.selectedClient() == claudeClient && m.environment.ClaudeVersion == "")
		if m.formFocus == formClient || clientMissing {
			return m.openCLIFromNewForm()
		}
	case "up", "k", "down", "j":
		nav := m.navigableFormFields()
		if len(nav) == 0 {
			return m, nil, true
		}
		step := 1
		if k == "up" || k == "k" {
			step = -1
		}
		idx := slices.Index(nav, m.formFocus)
		if idx >= 0 {
			m.formFocus = nav[(idx+len(nav)+step)%len(nav)]
		} else {
			order := m.workbenchFieldOrder()
			orderIdx := slices.Index(order, m.formFocus)
			if orderIdx >= 0 {
				for i := 1; i <= len(order); i++ {
					cand := order[(orderIdx+len(order)+step*i)%len(order)]
					if !m.formFieldReadOnly(cand) {
						m.formFocus = cand
						break
					}
				}
			} else if step < 0 {
				m.formFocus = nav[len(nav)-1]
			} else {
				m.formFocus = nav[0]
			}
		}
		m.mouseListScreen = ""
		var cmd tea.Cmd
		if split {
			switch m.formFocus {
			case formProject:
				cmd = m.ensureWorkbenchPicker()
			case formModel:
				if m.selectedClient() == agyClient {
					cmd = m.prefetchAGYModels(false)
				} else if m.newSessionUsesMagpie() && len(m.models) == 0 && !m.workbenchMagpieBusy {
					cmd = m.prefetchWorkbenchMagpie()
				}
			}
		}
		return m, cmd, true
	case "left", "h", "right", "l":
		delta := 1
		if k == "left" || k == "h" {
			delta = -1
		}
		switch m.formFocus {
		case formClient:
			return m.cycleFormClient(delta)
		case formProfile:
			return m.cycleFormProfile(delta)
		case formConnection:
			if m.draftSupportsMagpie() {
				target := "magpie"
				if m.draft.Connection == "magpie" {
					target = "local"
				}
				return m.setFormConnectionMode(target)
			}
		case formProject, formInstance, formModel, formOptions:
			if delta > 0 && split && m.formHasRightDrawer(m.formFocus) {
				cmd := m.enterWorkbenchRightPane()
				return m, cmd, true
			}
		}
		return m, nil, true
	case "enter":
		return m.activateNewFormField(split)
	}
	return m, nil, true
}

func (m harborModel) cancelNewForm() (tea.Model, tea.Cmd, bool) {
	return m.requestNewFormExit(false)
}

func (m harborModel) requestNewFormExit(closePopup bool) (tea.Model, tea.Cmd, bool) {
	if !reflect.DeepEqual(m.draft, m.formInitialDraft) || m.formNameEditing && m.input.Value() != m.formNameSaved {
		m.formDiscardConfirm, m.formDiscardClose, m.confirmModalFocus = true, closePopup, 0
		return m, nil, true
	}
	if closePopup {
		next, cmd := m.closePopup()
		return next, cmd, true
	}
	return m.leaveNewForm()
}

func (m harborModel) finishNewFormExit(action string) (tea.Model, tea.Cmd) {
	switch action {
	case newFormKeepID:
		m.formDiscardConfirm, m.formDiscardClose = false, false
	case newFormDiscardID:
		if m.formDiscardClose {
			m.formDiscardConfirm, m.formDiscardClose = false, false
			return m.closePopup()
		}
		next, cmd, _ := m.leaveNewForm()
		return next, cmd
	}
	return m, nil
}

func (m harborModel) leaveNewForm() (tea.Model, tea.Cmd, bool) {
	m.generation++
	m.formActive, m.formDiscardConfirm, m.formDiscardClose = false, false, false
	if m.formNameEditing {
		m.formNameEditing = false
		m.input.Blur()
	}
	m.formPane, m.formDrawerMode = "left", ""
	m.notice = ""
	m.screen = "sessions"
	return m, nil, true
}

func (m harborModel) activateNewFormField(split bool) (tea.Model, tea.Cmd, bool) {
	if m.formFocus == formCancel {
		return m.cancelNewForm()
	}
	if m.formFocus == formCreate {
		n, c := m.updateForm(uiKey("enter"))
		return n, c, true
	}
	if m.formFocus == formName {
		m.formNameEditing = true
		m.formNameSaved = m.draft.Name
		m.notice = ""
		m.input.SetValue(m.draft.Name)
		m.input.CursorEnd()
		return m, m.input.Focus(), true
	}
	if m.formFocus == formOptions {
		// Enter opens full Options editor (supports custom numbers, directories, ^R reset).
		n, c := m.updateForm(uiKey("enter"))
		return n, c, true
	}
	if split && m.formHasRightDrawer(m.formFocus) {
		if m.formFocus == formConnection && m.draft.Connection == "local" && m.draftSupportsMagpie() {
			return m.setFormConnectionMode("magpie")
		}
		cmd := m.enterWorkbenchRightPane()
		return m, cmd, true
	}
	// Narrow fallback: delegate to clean standalone sub-screens.
	if m.formFocus == formProfile {
		return m.cycleFormProfile(1)
	}
	n, c := m.updateForm(uiKey("enter"))
	return n, c, true
}

func (m harborModel) newFormRightPaneKey(msg tea.Msg) (tea.Model, tea.Cmd, bool) {
	k, _ := textInputKey(msg)

	switch m.formFocus {
	case formProject:
		d := &m.picker
		if m.formDrawerMode == "search" {
			switch k {
			case "esc":
				if d.query.Value() != "" {
					d.query.SetValue("")
					d.filter = ""
					d.cursor = 0
					if d.scope != "known sources" {
						d.entries = slices.Clone(d.known)
						d.scope = "known sources"
					}
					return m, m.requestDirectoryPreview(), true
				}
				m.formDrawerMode = ""
				d.list = true
				d.query.Blur()
				return m, nil, true
			case "enter", "down":
				m.formDrawerMode = ""
				d.list = true
				d.query.Blur()
				return m, nil, true
			default:
				d.list = false
				n, cmd := m.updateDirectory(msg)
				nm := n.(harborModel)
				nm.screen = "new-form"
				return nm, cmd, true
			}
		}
		rows := d.matches()
		switch k {
		case "esc":
			m.formPane = "left"
			m.formDrawerMode = ""
			return m, nil, true
		case "/":
			m.formDrawerMode = "search"
			d.list = false
			return m, d.query.Focus(), true
		case "b":
			if d.scope == "known sources" {
				root := firstNonEmpty(m.draft.Directory, d.root, m.environment.Directory)
				return m, m.browseDirectory(root, false), true
			}
			if d.cancel != nil {
				d.cancel()
			}
			d.searching = false
			d.err = nil
			d.scope = "known sources"
			d.entries = slices.Clone(d.known)
			d.filter = ""
			d.query.SetValue("")
			d.cursor = 0
			return m, m.requestDirectoryPreview(), true
		case "up", "k":
			d.cursor = max(0, d.cursor-1)
			return m, m.requestDirectoryPreview(), true
		case "down", "j":
			d.cursor = min(max(0, len(rows)-1), d.cursor+1)
			return m, m.requestDirectoryPreview(), true
		case "right", "l":
			if len(rows) > 0 {
				target := rows[min(d.cursor, len(rows)-1)].path
				d.filter = ""
				d.query.SetValue("")
				return m, m.browseDirectory(target, false), true
			}
		case "left", "h":
			parent := filepath.Dir(firstNonEmpty(d.root, m.draft.Directory))
			d.filter = ""
			d.query.SetValue("")
			return m, m.browseDirectory(parent, false), true
		case "enter":
			if len(rows) == 0 || d.searching {
				return m, nil, true
			}
			chosen := rows[min(d.cursor, len(rows)-1)].path
			return m.serviceTask(func() error { return m.service.ValidateDirectory(chosen) }, func(n *harborModel, err error) tea.Cmd {
				if err != nil {
					n.picker.err = err
					return nil
				}
				n.draft.Directory = chosen
				n.formPane = "left"
				n.formDrawerMode = ""
				n.notice = ""
				return nil
			})
		}
		return m, nil, true

	case formClient:
		rows := m.workbenchClientSelectableEntries()
		switch k {
		case "esc", "left", "h":
			m.formPane = "left"
			return m, nil, true
		case "c":
			return m.openCLIFromNewForm()
		case "up", "k":
			m.clientCursor = max(0, m.clientCursor-1)
		case "down", "j":
			m.clientCursor = min(max(0, len(rows)-1), m.clientCursor+1)
		case "enter", " ":
			if m.clientCursor >= 0 && m.clientCursor < len(rows) {
				entry := rows[m.clientCursor]
				if entry.isToggle {
					m.formClientsShowMissing = !m.formClientsShowMissing
					newRows := m.workbenchClientSelectableEntries()
					m.clientCursor = min(m.clientCursor, max(0, len(newRows)-1))
					return m, nil, true
				}
				if k == "enter" {
					next, cmd, _ := activateClient(m, entry.client)
					nm := next.(harborModel)
					nm.formPane = "left"
					return nm, cmd, true
				}
			}
		}
		return m, nil, true

	case formProfile:
		profs := m.formSelectableProfiles()
		switch k {
		case "esc", "left", "h":
			m.formPane = "left"
			return m, nil, true
		case "up", "k":
			m.profileCursor = max(0, m.profileCursor-1)
		case "down", "j":
			m.profileCursor = min(max(0, len(profs)-1), m.profileCursor+1)
		case "enter":
			if m.profileCursor >= 0 && m.profileCursor < len(profs) {
				m.formPane = "left"
				return m.selectDraftProfile(profs[m.profileCursor])
			}
		}
		return m, nil, true

	case formConnection, formInstance:
		return m.newFormGatewayDrawerKey(msg, false)

	case formModel:
		if m.selectedClient() == agyClient {
			return m.newFormAGYModelDrawerKey(msg)
		}
		if m.draft.Instance == "" {
			return m.newFormGatewayDrawerKey(msg, true)
		}
		return m.newFormMagpieModelDrawerKey(msg)

	case formOptions:
		var count int
		if m.selectedClient() == agyClient {
			count = len(m.buildDraftAGYEditor().fields())
		} else {
			count = len(m.buildDraftCodexEditor().fields())
		}
		switch k {
		case "esc":
			m.formPane = "left"
			return m, nil, true
		case "up", "k":
			if count > 0 {
				m.formOptionsField = (m.formOptionsField + count - 1) % count
			}
		case "down", "j":
			if count > 0 {
				m.formOptionsField = (m.formOptionsField + 1) % count
			}
		case "left", "h":
			return m.cycleDraftOptionInline(-1)
		case "right", "l":
			return m.cycleDraftOptionInline(1)
		case "enter":
			if m.selectedClient() == "codex" {
				ed := m.buildDraftCodexEditor()
				m.formPane = "left"
				m.openCodexOptions(ed)
				return m, m.requestCodexReasoning(), true
			}
			ed := m.buildDraftAGYEditor()
			m.formPane = "left"
			cmd := m.openAGYOptions(ed)
			return m, cmd, true
		}
		return m, nil, true
	}

	if k == "esc" {
		m.formPane = "left"
		m.formDrawerMode = ""
	}
	return m, nil, true
}

func (m harborModel) newFormGatewayDrawerKey(msg tea.Msg, stayInModel bool) (tea.Model, tea.Cmd, bool) {
	k, _ := textInputKey(msg)
	if m.formDrawerMode == "search" {
		switch k {
		case "esc":
			if m.input.Value() != "" {
				m.input.SetValue("")
				m.instanceFilter = ""
				m.instanceCursor = 0
				return m, nil, true
			}
			m.formDrawerMode = ""
			m.input.Blur()
			return m, nil, true
		case "enter", "down":
			m.formDrawerMode = ""
			m.input.Blur()
			return m, nil, true
		default:
			var cmd tea.Cmd
			m.input, cmd = m.input.Update(msg)
			m.instanceFilter = m.input.Value()
			m.instanceCursor = 0
			return m, cmd, true
		}
	}
	rows := m.instanceRows()
	switch k {
	case "esc":
		m.formPane = "left"
		m.formDrawerMode = ""
		return m, nil, true
	case "/":
		m.formDrawerMode = "search"
		m.input.SetValue(m.instanceFilter)
		m.input.CursorEnd()
		return m, m.input.Focus(), true
	case "up", "k":
		m.instanceCursor = max(0, m.instanceCursor-1)
	case "down", "j":
		m.instanceCursor = min(max(0, len(rows)-1), m.instanceCursor+1)
	case "enter":
		if len(rows) > 0 {
			chosen := rows[min(max(0, m.instanceCursor), len(rows)-1)]
			if m.draft.Instance != chosen.ID {
				m.setDraftModel("")
			}
			m.draft.Connection = "magpie"
			m.draft.Instance = chosen.ID
			m.rememberConnection()
			cmd := m.prefetchWorkbenchMagpie()
			if stayInModel {
				m.formFocus = formModel
				m.formPane = "right"
			} else {
				m.formFocus = formModel
				m.formPane = "left"
			}
			return m, cmd, true
		}
	}
	return m, nil, true
}

func (m harborModel) newFormMagpieModelDrawerKey(msg tea.Msg) (tea.Model, tea.Cmd, bool) {
	k, _ := textInputKey(msg)
	rows := m.filteredModels()
	switch k {
	case "ctrl+o":
		m.draft.Instance = ""
		m.formDrawerMode = ""
		m.input.Blur()
		return m, m.prefetchWorkbenchMagpie(), true
	}
	if m.formDrawerMode == "search" {
		switch k {
		case "esc":
			if m.input.Value() != "" {
				m.input.SetValue("")
				m.catalogFilter = ""
				m.catalogCursor = 0
				return m, nil, true
			}
			m.formDrawerMode = ""
			m.input.Blur()
			return m, nil, true
		case "up":
			m.catalogCursor = max(0, m.catalogCursor-1)
			return m, nil, true
		case "down":
			m.catalogCursor = min(max(0, len(rows)-1), m.catalogCursor+1)
			return m, nil, true
		case "left":
			m.cycleFocusedCatalogEffort(-1)
			return m, nil, true
		case "right":
			m.cycleFocusedCatalogEffort(1)
			return m, nil, true
		case "enter":
			return m.applyRightMagpieModel()
		default:
			var cmd tea.Cmd
			m.input, cmd = m.input.Update(msg)
			m.catalogFilter = m.input.Value()
			m.catalogCursor = 0
			return m, cmd, true
		}
	}
	switch k {
	case "esc":
		m.catalogEfforts = nil
		m.catalogFilter = ""
		m.input.SetValue("")
		m.formPane = "left"
		m.formDrawerMode = ""
		return m, nil, true
	case "/":
		m.formDrawerMode = "search"
		m.input.SetValue(m.catalogFilter)
		m.input.CursorEnd()
		return m, m.input.Focus(), true
	case "up", "k":
		m.catalogCursor = max(0, m.catalogCursor-1)
	case "down", "j":
		m.catalogCursor = min(max(0, len(rows)-1), m.catalogCursor+1)
	case "left", "h":
		m.cycleFocusedCatalogEffort(-1)
	case "right", "l":
		m.cycleFocusedCatalogEffort(1)
	case "enter":
		return m.applyRightMagpieModel()
	}
	return m, nil, true
}

func (m harborModel) newFormAGYModelDrawerKey(msg tea.Msg) (tea.Model, tea.Cmd, bool) {
	k, _ := textInputKey(msg)
	if m.formDrawerMode == "custom-agy-model" {
		switch k {
		case "esc":
			m.formDrawerMode = ""
			m.input.SetValue("")
			m.input.Blur()
			m.notice = ""
			return m, nil, true
		case "enter":
			val := strings.TrimSpace(m.input.Value())
			if err := (agyOptions{Model: val}).validate(agyClient, false); err != nil {
				m.notice = err.Error()
				return m, nil, true
			}
			m.formDrawerMode = ""
			m.formPane = "left"
			next, cmd := m.applyDraftAGYModel(val)
			return next, cmd, true
		default:
			var cmd tea.Cmd
			m.input, cmd = m.input.Update(msg)
			return m, cmd, true
		}
	}
	if m.formDrawerMode == "search" {
		switch k {
		case "esc":
			if m.input.Value() != "" {
				m.input.SetValue("")
				m.agyModelsCursor = 0
				return m, nil, true
			}
			m.formDrawerMode = ""
			m.input.Blur()
			return m, nil, true
		case "enter", "down":
			m.formDrawerMode = ""
			m.input.Blur()
			return m, nil, true
		default:
			var cmd tea.Cmd
			m.input, cmd = m.input.Update(msg)
			m.agyModelsCursor = 0
			return m, cmd, true
		}
	}

	rows := m.visibleAGYModelRows()
	switch k {
	case "esc":
		m.formPane = "left"
		m.formDrawerMode = ""
		m.input.SetValue("")
		m.input.Blur()
		return m, nil, true
	case "/":
		m.formDrawerMode = "search"
		return m, m.input.Focus(), true
	case "r":
		return m, m.prefetchAGYModels(true), true
	case "up", "k":
		m.agyModelsCursor = max(0, m.agyModelsCursor-1)
	case "down", "j":
		m.agyModelsCursor = min(max(0, len(rows)-1), m.agyModelsCursor+1)
	case "left", "h":
		m.cycleFocusedAGYModelVariant(-1)
	case "right", "l":
		m.cycleFocusedAGYModelVariant(1)
	case "enter":
		if m.agyModelsCursor >= 0 && m.agyModelsCursor < len(rows) {
			row := rows[m.agyModelsCursor]
			if row.Value == customAGYOption {
				m.formDrawerMode = "custom-agy-model"
				cur := ""
				if m.draft.AGYOptions != nil {
					cur = m.draft.AGYOptions.Model
				}
				m.input.SetValue(cur)
				m.input.CursorEnd()
				return m, m.input.Focus(), true
			}
			m.formPane = "left"
			m.formDrawerMode = ""
			next, cmd := m.applyDraftAGYModel(row.Value)
			return next, cmd, true
		}
	}
	return m, nil, true
}

func (m harborModel) newFormWorkbenchMouse(mouse uiMouseEvent, page uiPageState) (tea.Model, tea.Cmd, bool) {
	split := page.wheel.rightX != 0
	if mouse.Kind == uiMouseWheel && (mouse.Button == tea.MouseWheelUp || mouse.Button == tea.MouseWheelDown) {
		delta := 1
		if mouse.Button == tea.MouseWheelUp {
			delta = -1
		}
		if page.wheel.region(mouse.X, mouse.Y) == wheelDetail || (!split && m.formPane == "right") {
			// Scroll/move inside the right drawer under pointer.
			switch m.formFocus {
			case formProject:
				_ = m.ensureWorkbenchPicker()
				rows := m.picker.matches()
				m.picker.cursor = min(max(0, len(rows)-1), max(0, m.picker.cursor+delta))
				return m, m.requestDirectoryPreview(), true
			case formModel:
				if m.selectedClient() == agyClient {
					rows := m.visibleAGYModelRows()
					m.agyModelsCursor = min(max(0, len(rows)-1), max(0, m.agyModelsCursor+delta))
				} else if m.draft.Instance != "" {
					rows := m.filteredModels()
					m.catalogCursor = min(max(0, len(rows)-1), max(0, m.catalogCursor+delta))
				}
				return m, nil, true
			case formOptions:
				var count int
				if m.selectedClient() == agyClient {
					count = len(m.buildDraftAGYEditor().fields())
				} else {
					count = len(m.buildDraftCodexEditor().fields())
				}
				if count > 0 {
					m.pinList(page.ListStart)
					m.formOptionsField = min(count-1, max(0, m.formOptionsField+delta))
				}
				return m, nil, true
			}
			return m, nil, true
		}
		k := "down"
		if delta < 0 {
			k = "up"
		}
		return m.newFormWorkbenchInput(uiKey(k))
	}

	if mouse.Kind != uiMouseClick || mouse.Button != tea.MouseLeft {
		return m, nil, true
	}
	target := page.target(mouse.X, mouse.Y)
	if target == "" {
		return m, nil, true
	}

	// Commit inline Name edit before processing clicks outside the Name row.
	if m.formNameEditing && target != "new-field:Name" && target != "new-name-inline-cancel" && target != "new-cancel" {
		val := m.input.Value()
		if val == "" || validateSessionName(val) == nil {
			m.draft.Name = val
			m.formNameEditing = false
			m.input.Blur()
		}
	}

	switch target {
	case "new-create":
		m.formPane = "left"
		m.formFocus = formCreate
		n, c := m.updateForm(uiKey("enter"))
		return n, c, true
	case "new-cancel":
		return m.cancelNewForm()
	case "new-name-inline-save":
		return m.newFormWorkbenchInput(uiKey("enter"))
	case "new-name-inline-cancel":
		return m.newFormWorkbenchInput(uiKey("esc"))
	case "new-details":
		n, c := m.update(uiKey("!"))
		return n, c, true
	case "new-manage-cli":
		return m.openCLIFromNewForm()
	case "new-drawer-esc":
		return m.newFormWorkbenchInput(uiKey("esc"))
	case "new-drawer-done-search":
		m.formDrawerMode = ""
		m.input.Blur()
		m.picker.query.Blur()
		m.picker.list = true
		return m, nil, true
	case "dir-use", "new-client-select", "new-profile-select", "selector-select", "selector-apply", "new-agy-model-select", "new-open-full-options":
		m.formPane = "right"
		return m.newFormRightPaneKey(uiKey("enter"))
	case "dir-toggle-scope":
		m.formPane = "right"
		return m.newFormRightPaneKey(uiKey("b"))
	case "selector-instances":
		m.formPane = "right"
		return m.newFormRightPaneKey(tea.KeyPressMsg{Code: 'o', Mod: tea.ModCtrl})
	case "new-agy-model-refresh":
		return m, m.prefetchAGYModels(true), true
	case "new-agy-model-custom-save":
		m.formPane = "right"
		return m.newFormAGYModelDrawerKey(uiKey("enter"))
	case "search":
		m.formPane = "right"
		m.formDrawerMode = "search"
		if m.formFocus == formProject {
			_ = m.ensureWorkbenchPicker()
			m.picker.list = false
			return m, m.picker.query.Focus(), true
		}
		if m.formFocus == formConnection || m.formFocus == formInstance || (m.formFocus == formModel && m.newSessionUsesMagpie() && m.draft.Instance == "") {
			m.input.SetValue(m.instanceFilter)
		} else if m.formFocus == formModel && m.newSessionUsesMagpie() {
			m.input.SetValue(m.catalogFilter)
		}
		m.input.CursorEnd()
		return m, m.input.Focus(), true
	}

	// Left-column field & stepper clicks.
	if strings.HasPrefix(target, "new-field:") {
		rest := strings.TrimPrefix(target, "new-field:")
		labelPart, actionPart, hasAction := strings.Cut(rest, ":")
		clickedField := -1
		for _, f := range m.workbenchFieldOrder() {
			if m.formFieldLabel(f) == labelPart {
				clickedField = f
				break
			}
		}
		if clickedField < 0 {
			return m, nil, true
		}
		if m.formFieldReadOnly(clickedField) {
			switch clickedField {
			case formConnection:
				if m.selectedClient() == agyClient {
					m.notice = "Antigravity CLI uses Native sign-in only; Magpie routing is disabled."
				} else {
					m.notice = m.selectedClient() + " uses Native configuration only; Magpie isolation is unverified."
				}
			case formModel:
				m.notice = "Native " + m.selectedClient() + " uses its own model configuration and login; choose the model in that client."
			}
			return m, nil, true
		}
		m.formPane = "left"
		m.formDrawerMode = ""
		if hasAction {
			if m.formFocus != clickedField {
				m.mouseListScreen = ""
			}
			m.formFocus = clickedField
			if actionPart == "prev" || actionPart == "next" {
				delta := 1
				if actionPart == "prev" {
					delta = -1
				}
				switch clickedField {
				case formClient:
					return m.cycleFormClient(delta)
				case formProfile:
					return m.cycleFormProfile(delta)
				case formConnection:
					mode := "magpie"
					if m.draft.Connection == "magpie" {
						mode = "local"
					}
					return m.setFormConnectionMode(mode)
				}
				return m, nil, true
			}
			if strings.HasPrefix(actionPart, "seg:") {
				segIdx, _ := strconv.Atoi(strings.TrimPrefix(actionPart, "seg:"))
				switch clickedField {
				case formClient:
					ready := m.stepperCreationClients()
					if segIdx >= 0 && segIdx < len(ready) {
						return activateClient(m, ready[segIdx])
					}
				case formProfile:
					profs := m.formSelectableProfiles()
					if segIdx >= 0 && segIdx < len(profs) {
						return m.selectDraftProfile(profs[segIdx])
					}
				case formConnection:
					if segIdx == 0 {
						return m.setFormConnectionMode("local")
					}
					return m.setFormConnectionMode("magpie")
				}
				return m, nil, true
			}
		}
		if m.formFocus != clickedField {
			m.mouseListScreen = ""
			m.formFocus = clickedField
			if split && clickedField == formModel && m.selectedClient() == agyClient {
				return m, m.prefetchAGYModels(false), true
			}
			if split && clickedField == formModel && m.newSessionUsesMagpie() && len(m.models) == 0 {
				return m, m.prefetchWorkbenchMagpie(), true
			}
			return m, nil, true
		}
		return m.activateNewFormField(split)
	}

	// Right-column item clicks.
	switch {
	case strings.HasPrefix(target, "dir-path:"):
		_ = m.ensureWorkbenchPicker()
		path := strings.TrimPrefix(target, "dir-path:")
		for i, e := range m.picker.matches() {
			if e.path == path {
				if m.formPane == "right" && m.formDrawerMode != "search" && m.picker.cursor == i {
					return m.newFormRightPaneKey(uiKey("enter"))
				}
				m.pinList(page.ListStart)
				m.formPane = "right"
				m.formDrawerMode = ""
				m.picker.list = true
				m.picker.query.Blur()
				m.picker.cursor = i
				return m, m.requestDirectoryPreview(), true
			}
		}
	case target == "new-client-toggle:missing":
		for i, e := range m.workbenchClientSelectableEntries() {
			if e.isToggle {
				if m.formPane == "right" && m.clientCursor == i {
					m.formClientsShowMissing = !m.formClientsShowMissing
					newRows := m.workbenchClientSelectableEntries()
					m.clientCursor = min(m.clientCursor, max(0, len(newRows)-1))
					return m, nil, true
				}
				m.pinList(page.ListStart)
				m.formPane = "right"
				m.clientCursor = i
				return m, nil, true
			}
		}
	case strings.HasPrefix(target, "new-client:"):
		tgt := strings.TrimPrefix(target, "new-client:")
		for i, e := range m.workbenchClientSelectableEntries() {
			if !e.isToggle && e.client.Target == tgt {
				if m.formPane == "right" && m.clientCursor == i {
					return m.newFormRightPaneKey(uiKey("enter"))
				}
				m.pinList(page.ListStart)
				m.formPane = "right"
				m.clientCursor = i
				return m, nil, true
			}
		}
	case strings.HasPrefix(target, "new-profile:"):
		pid := strings.TrimPrefix(target, "new-profile:")
		for i, p := range m.formSelectableProfiles() {
			if p.ID == pid {
				if m.formPane == "right" && m.profileCursor == i {
					return m.newFormRightPaneKey(uiKey("enter"))
				}
				m.pinList(page.ListStart)
				m.formPane = "right"
				m.profileCursor = i
				return m, nil, true
			}
		}
	case strings.HasPrefix(target, "selector-instance:"):
		iid := strings.TrimPrefix(target, "selector-instance:")
		for i, r := range m.instanceRows() {
			if r.ID == iid {
				if m.formPane == "right" && m.formDrawerMode != "search" && m.instanceCursor == i {
					return m.newFormRightPaneKey(uiKey("enter"))
				}
				m.pinList(page.ListStart)
				m.formPane = "right"
				m.formDrawerMode = ""
				m.input.Blur()
				m.instanceCursor = i
				return m, nil, true
			}
		}
	case strings.HasPrefix(target, "selector-model:"):
		mid := strings.TrimPrefix(target, "selector-model:")
		for i, r := range m.filteredModels() {
			if r.ID == mid {
				if m.formPane == "right" && m.formDrawerMode != "search" && m.catalogCursor == i {
					return m.applyRightMagpieModel()
				}
				m.pinList(page.ListStart)
				m.formPane = "right"
				m.formDrawerMode = ""
				m.input.Blur()
				m.catalogCursor = i
				return m, nil, true
			}
		}
	case strings.HasPrefix(target, "new-agy-model:"):
		key := strings.TrimPrefix(target, "new-agy-model:")
		for i, r := range m.visibleAGYModelRows() {
			if r.Key == key {
				if m.formPane == "right" && m.formDrawerMode != "search" && m.agyModelsCursor == i {
					return m.newFormAGYModelDrawerKey(uiKey("enter"))
				}
				m.pinList(page.ListStart)
				m.formPane = "right"
				m.formDrawerMode = ""
				m.input.Blur()
				m.agyModelsCursor = i
				return m, nil, true
			}
		}
	case strings.HasPrefix(target, "wb-codex-effort:"):
		rows := m.filteredModels()
		if len(rows) > 0 {
			if m.formPane != "right" && m.draft.Model != "" {
				for i, r := range rows {
					if r.ID == m.draft.Model {
						m.catalogCursor = i
						break
					}
				}
			}
			m.formPane = "right"
			m.formDrawerMode = ""
			m.input.Blur()
			m.catalogCursor = min(max(0, m.catalogCursor), len(rows)-1)
			action := strings.TrimPrefix(target, "wb-codex-effort:")
			switch {
			case action == "prev":
				m.cycleFocusedCatalogEffort(-1)
			case action == "next":
				m.cycleFocusedCatalogEffort(1)
			case strings.HasPrefix(action, "seg:"):
				if segIdx, err := strconv.Atoi(strings.TrimPrefix(action, "seg:")); err == nil {
					focusedModel := rows[m.catalogCursor]
					efforts := m.catalogModelEfforts(focusedModel)
					values := append([]string{""}, efforts...)
					if segIdx >= 0 && segIdx < len(values) {
						if m.catalogEfforts == nil {
							m.catalogEfforts = map[string]string{}
						}
						m.catalogEfforts[focusedModel.ID] = values[segIdx]
					}
				}
			}
		}
		return m, nil, true
	case strings.HasPrefix(target, "wb-agy-variant:"):
		rows := m.visibleAGYModelRows()
		if len(rows) > 0 {
			m.formPane = "right"
			m.formDrawerMode = ""
			m.input.Blur()
			m.agyModelsCursor = min(max(0, m.agyModelsCursor), len(rows)-1)
			action := strings.TrimPrefix(target, "wb-agy-variant:")
			switch {
			case action == "prev":
				m.cycleFocusedAGYModelVariant(-1)
			case action == "next":
				m.cycleFocusedAGYModelVariant(1)
			case strings.HasPrefix(action, "seg:"):
				if segIdx, err := strconv.Atoi(strings.TrimPrefix(action, "seg:")); err == nil {
					row := rows[m.agyModelsCursor]
					if row.Family != nil && segIdx >= 0 && segIdx < len(row.Family.Variants) {
						if m.agyModelVariants == nil {
							m.agyModelVariants = map[string]int{}
						}
						m.agyModelVariants[row.Family.Key] = segIdx
					}
				}
			}
		}
		return m, nil, true
	case strings.HasPrefix(target, "wb-codex-opt:") || strings.HasPrefix(target, "wb-agy-opt:"):
		rest := strings.TrimPrefix(strings.TrimPrefix(target, "wb-codex-opt:"), "wb-agy-opt:")
		idxStr, subAct, hasSub := strings.Cut(rest, ":")
		idx, _ := strconv.Atoi(idxStr)
		m.pinList(page.ListStart)
		m.formPane = "right"
		m.formOptionsField = idx
		if hasSub && (subAct == "prev" || subAct == "next") {
			delta := 1
			if subAct == "prev" {
				delta = -1
			}
			return m.cycleDraftOptionInline(delta)
		}
		return m, nil, true
	}
	return m, nil, true
}
