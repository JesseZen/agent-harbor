package main

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

type settingsSaved struct{ err error }

const (
	settingProfiles       = shortcutCount
	settingCLIClients     = shortcutCount + 1
	settingMobileWidth    = shortcutCount + 2
	settingHerdrShortcuts = shortcutCount + 3
	settingBackup         = shortcutCount + 4
	settingSessionLayout  = shortcutCount + 5
	settingTotal          = shortcutCount + 6
)

var mobileWidthPresets = []int{0, 80, 96, 110}

func nextMobileWidthPreset(current int) int {
	for i, v := range mobileWidthPresets {
		if v == current {
			return mobileWidthPresets[(i+1)%len(mobileWidthPresets)]
		}
	}
	return 80
}

func formatMobileWidthThreshold(cols int) string {
	switch cols {
	case 0:
		return "Default (64 cols)"
	case 80:
		return "80 cols (Phone portrait)"
	case 96:
		return "96 cols (Compact)"
	default:
		return fmt.Sprintf("%d cols", cols)
	}
}

type settingsSection struct {
	id    string
	title string
	items []int
}

var settingsSections = []settingsSection{
	{
		id:    "shortcuts",
		title: "Workspace shortcuts",
		items: []int{shortcutPrefix, shortcutHarbor, shortcutMagpie, shortcutNew, shortcutSettings, settingHerdrShortcuts},
	},
	{
		id:    "environment",
		title: "Environment & Profiles",
		items: []int{settingProfiles, settingCLIClients, settingBackup, settingMobileWidth},
	}, {
		id:    "sessions",
		title: "Sessions",
		items: []int{settingSessionLayout},
	},
}

type settingsModel struct {
	sessionLayout         workbenchLayout
	layoutPicker          *workbenchLayoutPicker
	layoutSaving          bool
	details, help         bool
	scroll                int
	width, height, cursor int
	values, saved         shortcutPreferences
	input                 textinput.Model
	herdrOpen             bool
	herdrCursor           int
	herdrQuery            string
	herdrSearching        bool
	herdrScroll           int
	backupOpen            bool
	backup                backupSettingsState
	bindingsOpen          bool
	bindingCursor         int
	overviewScroll        int
	editing, busy, closed bool
	quitPopup             bool
	unsavedWarn           bool
	notice, bindingNotice string
	query                 string
	searching             bool
	hover, nav            string
	profileSummary        string
	cliSummary            string
	backupSummary         string
	hitCache              *uiHitCache
	pointer               *tea.Mouse
}

func newSettingsModel() settingsModel {
	m := settingsModel{
		width:          80,
		hitCache:       newUIHitCache(),
		height:         24,
		values:         defaultShortcuts(),
		input:          textinput.New(),
		backup:         newBackupSettingsState(newDefaultBackupUIController()),
		profileSummary: "Default",
		cliSummary:     "Inspect & update CLIs",
		backupSummary:  readLocalBackupSummary(),
		sessionLayout:  workbenchLayoutFacet,
	}
	m.input.CharLimit = 32
	root, err := bridgeHome()
	if err == nil {
		m.values, err = readShortcuts(root)
		var e error
		m.sessionLayout, e = readWorkbenchLayout(root)
		if e != nil && err == nil {
			m.notice = "Session layout: " + e.Error()
		}
	}
	if err != nil {
		m.notice = err.Error()
	}
	m.saved = m.values
	return m
}

func (m settingsModel) hasUnsaved() bool {
	return m.values != m.saved
}

func (m settingsModel) controlModified(control int) bool {
	if control == settingMobileWidth {
		return m.values.MobileWidthThreshold != m.saved.MobileWidthThreshold
	}
	if control == settingHerdrShortcuts {
		return m.values.herdrModifiedCount(m.saved) > 0
	}
	if control < 0 || control >= shortcutCount {
		return false
	}
	return !slices.Equal(m.values.bindings(control), m.saved.bindings(control))
}

func (m settingsModel) controlLabel(control int) string {
	if control == settingSessionLayout {
		return "Session layout"
	}
	if control == settingProfiles {
		return "Profiles & environments"
	}
	if control == settingCLIClients {
		return "CLI clients"
	}
	if control == settingBackup {
		return "Snapshots & backup"
	}
	if control == settingMobileWidth {
		return "Mobile width threshold"
	}
	if control == settingHerdrShortcuts {
		return "Herdr shortcuts"
	}
	if control >= 0 && control < shortcutCount {
		return settingsLabels[control]
	}
	return ""
}

func (m settingsModel) controlValue(control int) string {
	if control == settingSessionLayout {
		return workbenchLayoutLabel(m.sessionLayout) + " ›"
	}
	if control == settingProfiles {
		if m.profileSummary != "" {
			return m.profileSummary
		}
		return "Default"
	}
	if control == settingCLIClients {
		if m.cliSummary != "" {
			return m.cliSummary
		}
		return "Inspect & update CLIs"
	}
	if control == settingBackup {
		if m.backup.loaded {
			return formatBackupOverviewSummary(m.backup.overview)
		}
		if m.backupSummary != "" {
			return m.backupSummary
		}
		return "Not configured"
	}
	if control == settingMobileWidth {
		return formatMobileWidthThreshold(m.values.MobileWidthThreshold)
	}
	if control == settingHerdrShortcuts {
		if mod := m.values.herdrModifiedCount(m.saved); mod > 0 {
			return fmt.Sprintf("%d modified ›", mod)
		}
		if n := m.values.herdrOverrideCount(); n > 0 {
			return fmt.Sprintf("%d custom ›", n)
		}
		return fmt.Sprintf("%d common bindings ›", len(herdrKeySpecs))
	}
	if control >= 0 && control < shortcutCount {
		value := strings.Join(m.values.bindings(control), " · ")
		if value == "" {
			return "Unbound"
		}
		return value
	}
	return ""
}

func (m settingsModel) controlDescription(control int) string {
	switch control {
	case shortcutPrefix:
		return "Herdr prefix key(s) used before prefix+<key> workspace actions."
	case shortcutHarbor:
		return "Open the Agent Harbor popup from any pane in this workspace."
	case shortcutMagpie:
		return "Open the Magpie gateway management popup for this workspace."
	case shortcutNew:
		return "Directly open Harbor's New session form from any pane."
	case shortcutSettings:
		return "Open Harbor workspace settings from any pane."
	case settingHerdrShortcuts:
		return "Customize common Herdr navigation, tab, split, and sidebar shortcuts."
	case settingProfiles:
		return "Manage isolated Profiles, default Magpie instances, and Codex defaults."
	case settingCLIClients:
		return "Check installed AI CLI versions, compatibility, updates, and custom paths."
	case settingBackup:
		return "Encrypted incremental snapshots, cloud/local backup repository, and workspace rollback."
	case settingSessionLayout:
		return "Choose how the Sessions workbench looks. Filters, marks and organization stay the same."
	case settingMobileWidth:
		return "Hide Herdr's desktop sidebar and switch to mobile header below this column width (80 cols fits iPhone Termius portrait)."
	default:
		return shortcutScope
	}
}

func (m settingsModel) activeSectionID() string {
	for _, sec := range settingsSections {
		if slices.Contains(sec.items, m.cursor) {
			return sec.id
		}
	}
	if len(settingsSections) > 0 {
		return settingsSections[0].id
	}
	return ""
}

func (m settingsModel) Init() tea.Cmd { return nil }

func (m settingsModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if e, ok := msg.(workbenchLayoutSaved); ok {
		m.layoutSaving = false
		if e.err != nil {
			m.notice = "Could not save session layout: " + e.err.Error()
		} else {
			m.sessionLayout = e.layout
			m.notice = "Session layout saved: " + workbenchLayoutLabel(e.layout)
			m.layoutPicker = nil
		}
		m.hitCache.invalidate()
		return m, nil
	}
	if m.layoutPicker != nil {
		return m.updateWorkbenchLayout(msg)
	}
	if before, ok := msg.(mouseBeforeMsg); ok {
		next, wheelCmd := m.Update(before.wheel)
		next, cmd := next.Update(before.next)
		return next, tea.Batch(wheelCmd, cmd)
	}
	if key, ok := msg.(tea.KeyPressMsg); ok {
		switch key.String() {
		case "ctrl+z":
			return m, tea.Suspend
		case "tab", "shift+tab":
			if !m.backupCapturesTab() {
				return m, nil
			}
		}
		if !m.searching && !m.herdrSearching && !m.editing && !m.backupCapturesKeys() {
			msg = navigationKey(key)
		}
	}
	if m.hitCache == nil {
		m.hitCache = newUIHitCache()
	}
	if mouse, steps, wheel := wheelDelta(msg); wheel {
		pos := mouse.Mouse()
		if burst, ok := msg.(wheelBurstMsg); ok && burst.pointer != nil {
			pos = *burst.pointer
		}
		state := m.mousePageState()
		hover := state.target(pos.X, pos.Y)
		scroll := clampScroll(m.scroll, steps, state.MaxScroll)
		if m.scroll == scroll {
			if m.hover == hover {
				m.hitCache.reuseView()
			}
			m.hover = hover
			return m, nil
		}
		m.scroll = scroll
		if m.help || m.details || m.backupOpen || m.bindingsOpen {
			m.hover = state.targetAfterScroll(pos.X, pos.Y, scroll)
		} else {
			m.hover, m.pointer = hover, &pos
		}
		page := m.layout()
		m.pointer = nil
		m.hover = page.target(pos.X, pos.Y)
		m.hitCache.publish("settings", m.width, m.height, page.uiPageState, uiFrame{view: page.view(), rowHover: m.hover, ready: true})
		return m, nil
	}
	if motion, ok := msg.(tea.MouseMotionMsg); ok {
		target := m.mousePageState().target(motion.X, motion.Y)
		if m.hover == target {
			m.hitCache.reuseView()
		}
		m.hover = target
		return m, nil
	}
	m.hitCache.discardReadyView()
	n, cmd := m.update(msg)
	n.hitCache.invalidate()
	if !n.hasUnsaved() {
		n.unsavedWarn = false
	}
	if n.scroll != 0 {
		n.scroll = clampScroll(n.scroll, 0, n.layout().MaxScroll)
	}
	_, resized := msg.(tea.WindowSizeMsg)
	if !n.help && !n.details && !n.searching && !n.herdrSearching && !n.editing &&
		(resized || m.cursor != n.cursor || m.herdrCursor != n.herdrCursor || m.bindingCursor != n.bindingCursor ||
			m.bindingsOpen != n.bindingsOpen || m.herdrOpen != n.herdrOpen || m.backupOpen != n.backupOpen ||
			m.backup.selectionChanged(n.backup) ||
			m.editing || m.help || m.details || m.searching && !n.searching || m.herdrSearching && !n.herdrSearching) {
		n.revealSelection()
	}
	return n, cmd
}

func (m *settingsModel) revealSelection() {
	if m.backupOpen {
		m.revealBackupSelection()
		return
	}
	if m.herdrOpen && !m.bindingsOpen {
		m.revealHerdrSelection()
		return
	}
	if !m.bindingsOpen {
		// Overview layout keeps the focused row visible via virtual scroll directly.
		return
	}
	id := "binding:" + strconv.Itoa(m.bindingCursor)
	page := m.shortcutContent()
	available := max(1, page.Height-len(page.shortcutBar().Lines))
	for _, hit := range page.Hits {
		if hit.ID == id {
			top := max(0, hit.Y-page.PinnedTop)
			bodyAvail := max(1, available-page.PinnedTop)
			m.scroll = max(top+hit.H-bodyAvail, min(m.scroll, top))
			return
		}
	}
}

func (m settingsModel) update(msg tea.Msg) (settingsModel, tea.Cmd) {
	if isBackupAsyncMsg(msg) {
		return m.handleBackupMsg(msg)
	}
	switch v := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = v.Width, v.Height
	case settingsSaved:
		m.busy = false
		if v.err != nil {
			m.notice = v.err.Error()
			if hint := errorRecoveryHint(v.err); hint != defaultRecoveryHint {
				m.notice += " " + hint
			}
		} else {
			m.notice = "Saved for this workspace and restart."
			m.saved = m.values
			m.unsavedWarn = false
		}
	case tea.MouseMsg:
		return m.updateMouse(v)
	case tea.PasteMsg:
		if m.busy || m.backup.busy || m.details || m.help {
			return m, nil
		}
		if m.backupOpen && m.backup.mode == backupModeInit {
			return m.updateBackupInitKey(v)
		}
		if m.backupOpen && m.backup.mode == backupModeRollbackTask {
			return m.updateRollbackTask(v)
		}
		if m.bindingsOpen && m.editing {
			return m.updateBindings(v)
		}
		switch {
		case m.backupOpen || m.bindingsOpen:
			return m, nil
		case m.herdrOpen && m.herdrSearching:
			m.herdrQuery += cleanUI(v.Content)
			m.scroll = 0
		case !m.herdrOpen && m.searching:
			m.query += cleanUI(v.Content)
			m.scroll = 0
		}
	case tea.KeyPressMsg:
		if m.busy || m.backup.busy {
			return m, nil
		}
		key := v.String()
		if key == "ctrl+c" {
			m.backup.rollbackTask.password.SetValue("")
			m.closed = true
			return m, tea.Quit
		}
		if m.details || m.help {
			switch key {
			case "esc", "i", "?":
				m.details, m.help = false, false
				m.scroll = 0
			case "pgdown":
				m.scroll += max(1, m.height/2)
			case "pgup":
				m.scroll -= max(1, m.height/2)
			case "down":
				m.scroll++
			case "up":
				m.scroll--
			}
			return m, nil
		}
		if m.backupOpen {
			return m.updateBackupSubpage(v)
		}
		if m.bindingsOpen {
			return m.updateBindings(v)
		}
		if m.herdrOpen {
			return m.updateHerdrSubpage(v)
		}
		if m.searching {
			switch key {
			case "esc":
				if m.query != "" {
					m.query = ""
				} else {
					m.searching = false
				}
			case "enter", "up", "down":
				m.searching = false
				rows := m.filtered()
				m.cursor = -1
				if len(rows) > 0 {
					m.cursor = rows[0]
				}
			case "backspace":
				if r := []rune(m.query); len(r) > 0 {
					m.query = string(r[:len(r)-1])
				}
			default:
				m.query += v.Text
			}
			m.scroll = 0
			return m, nil
		}
		switch key {
		case "?":
			m.help = true
			m.scroll = 0
		case "/":
			m.searching = true
			m.scroll = 0
		case "i":
			m.details = true
			m.scroll = 0
		case "p":
			n, cmd := m.navigate("profiles")
			return n.(settingsModel), cmd
		case "esc", "q":
			if m.hasUnsaved() && !m.unsavedWarn {
				m.unsavedWarn = true
				m.notice = "Unsaved changes — press ^S to save, or Esc again to discard."
				return m, nil
			}
			m.closed = true
			return m, tea.Quit
		case "left", "right":
			if tab := adjacentTab("settings", key); tab != "" {
				n, cmd := m.navigate(tab)
				return n.(settingsModel), cmd
			}
		case "down", "up":
			delta := 1
			if key == "up" {
				delta = -1
			}
			m.cursor = m.nextControl(delta)
			m.unsavedWarn = false
		case "ctrl+r":
			m.values = defaultShortcuts()
			m.unsavedWarn = false
			m.notice = "Defaults restored in draft. Save to apply."
		case "ctrl+s":
			if err := validateShortcuts(m.values); err != nil {
				m.notice = err.Error()
				return m, nil
			}
			m.busy = true
			m.unsavedWarn = false
			p, expected := m.values, m.saved
			return m, func() tea.Msg { return settingsSaved{saveShortcuts(p, expected)} }
		case "enter":
			if slices.Contains(m.filtered(), m.cursor) {
				if m.cursor == settingSessionLayout {
					picker := newWorkbenchLayoutPicker(m.sessionLayout)
					m.layoutPicker = &picker
					m.notice = ""
					return m, nil
				}
				if m.cursor == settingProfiles {
					n, cmd := m.navigate("profiles")
					return n.(settingsModel), cmd
				}
				if m.cursor == settingCLIClients {
					n, cmd := m.navigate("cli-clients")
					return n.(settingsModel), cmd
				}
				if m.cursor == settingBackup {
					return m.openBackupSubpage()
				}
				if m.cursor == settingMobileWidth {
					m.values.MobileWidthThreshold = nextMobileWidthPreset(m.values.MobileWidthThreshold)
					m.unsavedWarn = false
					m.notice = "Mobile width threshold set to " + formatMobileWidthThreshold(m.values.MobileWidthThreshold) + ". Save (^S) to apply."
					return m, nil
				}
				if m.cursor == settingHerdrShortcuts {
					m.herdrOpen = true
					m.herdrSearching = false
					m.herdrQuery = ""
					if m.herdrCursor < 0 || m.herdrCursor >= len(herdrKeySpecs) {
						m.herdrCursor = 0
					}
					m.overviewScroll, m.scroll = m.scroll, 0
					m.unsavedWarn = false
					return m, nil
				}
				m.bindingsOpen = true
				m.bindingCursor = 0
				m.overviewScroll, m.scroll = m.scroll, 0
				m.bindingNotice = ""
				m.unsavedWarn = false
			}
		}
	}
	return m, nil
}

func (m settingsModel) updateMouse(v tea.MouseMsg) (settingsModel, tea.Cmd) {
	event := toUIMouseEvent(v)
	if event.Kind != uiMouseClick || event.Button != tea.MouseLeft || m.busy || m.backup.busy {
		return m, nil
	}
	target := m.mousePageState().target(event.X, event.Y)
	switch target {
	case winBackID:
		return m.update(uiKey("esc"))
	case winCloseID:
		return m.closeFromHeader()
	}
	if m.backupOpen && !m.help && !m.details {
		return m.updateBackupMouse(target)
	}
	switch target {
	case "search":
		if m.herdrOpen {
			m.herdrSearching = true
		} else {
			m.searching = true
		}
		m.scroll = 0
	case "details":
		m.searching = false
		m.herdrSearching = false
		return m.update(uiKey("i"))
	case "back":
		return m.update(uiKey("esc"))
	case "accept":
		return m.update(uiKey("enter"))
	case "save":
		return m.update(uiKey("ctrl+s"))
	case "restore":
		return m.update(uiKey("ctrl+r"))
	case "remove":
		return m.update(uiKey("delete"))
	}
	kind, suffix, _ := strings.Cut(target, ":")
	switch kind {
	case "nav":
		n, cmd := m.navigate(suffix)
		return n.(settingsModel), cmd
	case "section":
		filtered := m.filtered()
		for _, sec := range settingsSections {
			if sec.id == suffix {
				for _, item := range sec.items {
					if slices.Contains(filtered, item) {
						m.cursor = item
						m.searching = false
						m.unsavedWarn = false
						return m, nil
					}
				}
			}
		}
	case "binding":
		index, _ := strconv.Atoi(suffix)
		if m.bindingCursor == index {
			return m.update(uiKey("enter"))
		}
		m.bindingCursor = index
		m.bindingNotice = ""
	case "herdr":
		index, _ := strconv.Atoi(suffix)
		if m.herdrCursor == index && !m.herdrSearching {
			return m.update(uiKey("enter"))
		}
		m.herdrCursor = index
		m.herdrSearching = false
	case "control":
		index, _ := strconv.Atoi(suffix)
		if m.cursor == index && !m.searching {
			return m.update(uiKey("enter"))
		}
		m.cursor = index
		m.searching = false
		m.unsavedWarn = false
	}
	return m, nil
}

func (m settingsModel) updateBindings(msg tea.Msg) (settingsModel, tea.Cmd) {
	keys := m.activeBindings()
	key, _ := textInputKey(msg)
	if m.editing {
		switch key {
		case "esc":
			m.editing = false
			m.bindingNotice = ""
		case "enter":
			key := strings.ToLower(strings.TrimSpace(m.input.Value()))
			if err := m.validateActiveBindingKey(key); err != nil {
				m.bindingNotice = err.Error()
				return m, nil
			}
			if conflict := m.checkBindingCollision(key); conflict != "" {
				m.bindingNotice = conflict
				return m, nil
			}
			for i, existing := range keys {
				if i != m.bindingCursor && existing == key {
					m.bindingNotice = fmt.Sprintf("%s already uses %s", m.activeBindingTitle(), key)
					return m, nil
				}
			}
			updated := append([]string(nil), keys...)
			if m.bindingCursor == len(updated) {
				updated = append(updated, key)
			} else {
				updated[m.bindingCursor] = key
			}
			draft := m.values
			m.setActiveBindings(&draft, updated)
			if err := validateShortcuts(draft); err != nil {
				m.bindingNotice = err.Error()
				return m, nil
			}
			m.values = draft
			m.editing = false
			m.bindingNotice = ""
		default:
			var cmd tea.Cmd
			m.input, cmd = m.input.Update(msg)
			return m, cmd
		}
		return m, nil
	}
	switch key {
	case "esc":
		m.bindingsOpen = false
		if m.herdrOpen {
			m.scroll = m.herdrScroll
			if filtered := m.filteredHerdr(); len(filtered) > 0 && !slices.Contains(filtered, m.herdrCursor) {
				m.herdrCursor = filtered[0]
			} else if len(filtered) == 0 {
				m.herdrCursor = -1
			}
		} else {
			m.scroll = m.overviewScroll
		}
	case "up":
		m.bindingCursor = max(0, m.bindingCursor-1)
		m.bindingNotice = ""
	case "down":
		m.bindingCursor = min(len(keys), m.bindingCursor+1)
		m.bindingNotice = ""
	case "pgup":
		m.bindingCursor = max(0, m.bindingCursor-max(1, m.height-4))
	case "pgdown":
		m.bindingCursor = min(len(keys), m.bindingCursor+max(1, m.height-4))
	case "ctrl+r":
		if m.herdrOpen && m.herdrCursor >= 0 && m.herdrCursor < len(herdrKeySpecs) {
			draft := m.values
			herdrKeySpecs[m.herdrCursor].Set(&draft.HerdrKeys, "")
			if err := validateShortcuts(draft); err != nil {
				m.bindingNotice = err.Error()
				return m, nil
			}
			m.values = draft
			m.bindingCursor = min(m.bindingCursor, len(m.activeBindings()))
			m.bindingNotice = "Restored Herdr default in draft."
		}
	case "enter":
		value := ""
		if m.bindingCursor < len(keys) {
			value = keys[m.bindingCursor]
		}
		m.input.SetValue(value)
		m.input.CursorEnd()
		m.editing = true
		m.bindingNotice = ""
		m.scroll = 0
		return m, m.input.Focus()
	case "delete":
		if m.bindingCursor == len(keys) {
			return m, nil
		}
		if len(keys) == 1 && !m.activeBindingOptional() {
			m.bindingNotice = fmt.Sprintf("%s needs at least one shortcut", m.activeBindingTitle())
			return m, nil
		}
		updated := slices.Delete(append([]string(nil), keys...), m.bindingCursor, m.bindingCursor+1)
		draft := m.values
		m.setActiveBindings(&draft, updated)
		if err := validateShortcuts(draft); err != nil {
			m.bindingNotice = err.Error()
			return m, nil
		}
		m.values = draft
		m.bindingCursor = min(m.bindingCursor, len(m.activeBindings()))
		m.bindingNotice = ""
	}
	return m, nil
}

func (m settingsModel) navigate(nav string) (tea.Model, tea.Cmd) {
	if nav == "settings" {
		return m, nil
	}
	if m.hasUnsaved() {
		m.unsavedWarn = true
		m.notice = "Unsaved changes — Save changes (^S) or cancel this draft before changing pages."
		return m, nil
	}
	m.nav = nav
	m.closed = true
	return m, tea.Quit
}

func (m settingsModel) filtered() []int {
	var rows []int
	q := strings.ToLower(m.query)
	for _, sec := range settingsSections {
		for _, item := range sec.items {
			text := sec.title + " " + m.controlLabel(item) + " " + m.controlValue(item)
			if q == "" || strings.Contains(strings.ToLower(text), q) {
				rows = append(rows, item)
			}
		}
	}
	return rows
}

func (m settingsModel) nextControl(delta int) int {
	rows := m.filtered()
	if len(rows) == 0 {
		return -1
	}
	at := slices.Index(rows, m.cursor)
	if at == -1 {
		return rows[0]
	}
	return rows[(at+delta+len(rows))%len(rows)]
}

const shortcutScope = "Shortcuts affect only this Harbor workspace. Direct keys take priority over the focused terminal. A prefix binding works with every configured Herdr prefix."

func (m settingsModel) closeFromHeader() (settingsModel, tea.Cmd) {
	if m.backup.busy {
		return m, nil
	}
	m.backup.rollbackTask.password.SetValue("")
	if m.backupOpen && m.backup.hasUnsaved() && !m.backup.unsavedWarn {
		m.details, m.help = false, false
		m.backup.mode = backupModeMain
		m.backup.unsavedWarn = true
		m.backup.notice = "Unsaved backup changes — press ^S to save, or close again to discard."
		m.backup.noticeErr = false
		m.scroll = 0
		return m, nil
	}
	if m.hasUnsaved() && !m.unsavedWarn {
		m.details, m.help, m.bindingsOpen, m.herdrOpen, m.backupOpen, m.editing, m.searching, m.herdrSearching = false, false, false, false, false, false, false, false
		m.scroll = 0
		m.unsavedWarn = true
		m.notice = "Unsaved changes — press ^S to save, or Esc again to discard."
		return m, nil
	}
	m.closed = true
	m.quitPopup = true
	return m, tea.Quit
}

func (m settingsModel) layout() uiPage {
	var p uiPage
	switch {
	case m.help:
		p = secondaryDocument(m.width, m.height, "Settings help", renderHelp(m.width, settingsHelp()), []uiAction{{ID: "back", Key: "Esc", Label: "Back"}}, "back", m.scroll)
	case m.details:
		if m.backupOpen {
			p = secondaryDocument(m.width, m.height, "Snapshots & backup · Details", m.backupDetailsText(), []uiAction{{ID: "back", Key: "Esc", Label: "Back"}}, "back", m.scroll)
		} else {
			text := m.notice
			if text == "" {
				text = shortcutScope
			}
			p = secondaryDocument(m.width, m.height, "Settings details", text, []uiAction{{ID: "back", Key: "Esc", Label: "Back"}}, "back", m.scroll)
		}
	case m.backupOpen:
		p = m.backupLayout()
	case m.bindingsOpen:
		p = m.bindingContent().finish(m.scroll)
	case m.herdrOpen:
		p = m.herdrShortcutsLayout()
	default:
		p = m.overviewLayout()
	}
	return stampWindowControls(p, m.help || m.details || m.bindingsOpen || m.herdrOpen || m.backupOpen, m.hover)
}

func (m settingsModel) shortcutContent() uiPage {
	if m.bindingsOpen {
		return m.bindingContent()
	}
	return m.overviewLayout()
}

func (m settingsModel) overviewFooter() uiPage {
	f := newUIPage(m.width, m.height)
	if m.searching {
		f.Hint = "Type search · Enter fields · Esc clear/back"
		return f
	}
	if m.busy {
		return f
	}
	rows := m.filtered()
	if len(rows) > 0 {
		label := "Edit bindings"
		if m.cursor == settingProfiles {
			label = "Open Profiles"
		} else if m.cursor == settingCLIClients {
			label = "Manage CLI clients"
		} else if m.cursor == settingBackup {
			label = "Open Snapshots & backup"
		} else if m.cursor == settingMobileWidth {
			label = "Cycle width"
		} else if m.cursor == settingHerdrShortcuts {
			label = "Open Herdr shortcuts"
		}
		f.shortcut(uiAction{ID: "accept", Key: "Enter", Label: label}, false)
	}
	f.shortcuts([]uiAction{
		{ID: "save", Key: "Ctrl+S", Label: "Save changes", Primary: true},
		{ID: "back", Key: "Esc", Label: "Back"},
		{ID: "restore", Key: "Ctrl+R", Label: "Restore defaults"},
		{ID: "details", Key: "i", Label: "Details"},
	}, "")
	f.Hint = "↑↓/jk fields · " + tabHint + " · / search · ? help"
	return f
}

// renderSettingsRow renders one option row using Harbor's shared cursor/hover
// interaction model plus omp-style active-section brightness and yellow unsaved
// indicators.
func (m settingsModel) renderSettingsRow(control, width int, activeSection bool) string {
	id := "control:" + strconv.Itoa(control)
	cursor := m.cursor == control && !m.searching
	hovered := m.hover == id
	modified := m.controlModified(control)
	marker := "  "
	if cursor {
		marker = "> "
	}
	labelRole := "muted"
	valueRole := "muted"
	if activeSection {
		labelRole = "text"
		valueRole = "value"
	}
	if cursor {
		labelRole = "brand"
	}
	if modified {
		// Unsaved modifications always show in yellow, matching Accounts'
		// persistent selection foreground rule even under cursor/hover.
		labelRole = "warn"
		valueRole = "warn"
	}
	styleFor := func(role string) lipgloss.Style {
		st := fg(role)
		if hovered {
			st = st.Background(lipgloss.Color(harborPalette["selBg"]))
		}
		return st
	}
	label := marker + cleanUI(m.controlLabel(control))
	val := cleanUI(m.controlValue(control))
	col := min(28, max(18, width/2))
	if col > width-8 {
		col = max(10, width/2)
	}
	labelText := ansi.Truncate(label, max(1, col-1), "…")
	pad := strings.Repeat(" ", max(1, col-ansi.StringWidth(labelText)))
	valAvail := max(1, width-ansi.StringWidth(labelText)-ansi.StringWidth(pad))
	valText := ansi.Truncate(val, valAvail, "…")
	trailing := strings.Repeat(" ", max(0, width-ansi.StringWidth(labelText)-ansi.StringWidth(pad)-ansi.StringWidth(valText)))
	return paint(styleFor(labelRole), labelText+pad) + paint(styleFor(valueRole), valText+trailing)
}

func (m settingsModel) overviewLayout() uiPage {
	p := newUIPage(m.width, m.height)
	p.line(paint(fg("brand"), "⚓ Harbor · Settings"))
	if p.Height >= 13 {
		p.tabs("settings", strings.TrimPrefix(m.hover, "nav:"), "")
	}
	p.search(m.query, "Search settings", m.searching)

	footer := m.overviewFooter()
	bar := footer.shortcutBar()

	// Bottom info zone: optional prominent red Unsaved changes warning above a
	// muted gray description of the focused option (just like omp settings).
	var bottomLines []string
	if m.busy {
		bottomLines = append(bottomLines, paint(fg("value"), "Saving and reloading workspace…"))
	} else if m.unsavedWarn && m.hasUnsaved() {
		msg := m.notice
		if msg == "" {
			msg = "Unsaved changes — press ^S to save or Esc again to discard."
		}
		bottomLines = append(bottomLines, paint(fg("bad").Bold(true), "⚠ "+cleanUI(msg)))
	} else if m.notice != "" {
		bottomLines = append(bottomLines, paint(fg("value"), cleanUI(m.notice)))
	}
	// Reserve gray description line when there is room for all core rows.
	if m.height >= 16 {
		desc := m.controlDescription(m.cursor)
		bottomLines = append(bottomLines, paint(fg("muted"), ansi.Truncate(cleanUI(desc), max(1, p.Width-2), "…")))
	}

	top := len(p.Lines)
	bodyH := max(1, m.height-top-len(bottomLines)-len(bar.Lines))

	filtered := m.filtered()
	activeSec := m.activeSectionID()
	split := p.Width >= 76
	leftW := 0
	dividerW := 0
	rightW := max(1, p.Width-2)
	if split {
		leftW = min(24, max(18, p.Width/4))
		dividerW = 3 // " │ "
		rightW = max(16, p.Width-2-leftW-dividerW)
	}

	// Section headings replace the sidebar in single-column view.
	type rightLine struct {
		text     string
		hitID    string
		isCursor bool
		item     int
		active   bool
	}
	var rLines []rightLine
	showSectionHeaders := !split && m.height >= 16
	for _, sec := range settingsSections {
		secItems := []int{}
		for _, item := range sec.items {
			if slices.Contains(filtered, item) {
				secItems = append(secItems, item)
			}
		}
		if len(secItems) == 0 {
			continue
		}
		isActive := sec.id == activeSec
		if showSectionHeaders {
			headRole := "muted"
			if isActive {
				headRole = "text"
			}
			headStyle := fg(headRole).Underline(true)
			rLines = append(rLines, rightLine{text: "  " + paint(headStyle, cleanUI(sec.title))})
		}
		for _, item := range secItems {
			rLines = append(rLines, rightLine{
				item: item, active: isActive,
				hitID:    "control:" + strconv.Itoa(item),
				isCursor: item == m.cursor && !m.searching,
			})
		}
	}
	if len(rLines) == 0 {
		rLines = append(rLines, rightLine{text: paint(fg("muted"), "No matching settings")})
	}

	// Keep the cursor row inside the visible viewport.
	scrollTop := max(0, min(m.scroll, max(0, len(rLines)-bodyH)))
	for idx, rl := range rLines {
		if rl.isCursor {
			if idx < scrollTop {
				scrollTop = idx
				if idx > 0 && rLines[idx-1].hitID == "" {
					scrollTop = idx - 1
				}
			} else if idx >= scrollTop+bodyH {
				scrollTop = idx - bodyH + 1
			}
			break
		}
	}
	scrollTop = max(0, min(scrollTop, max(0, len(rLines)-bodyH)))

	// Build left-column clickable section list (wide mode only).
	type leftLine struct {
		text  string
		hitID string
	}
	var lLines []leftLine
	if split {
		for _, sec := range settingsSections {
			hasMatch := false
			for _, item := range sec.items {
				if slices.Contains(filtered, item) {
					hasMatch = true
					break
				}
			}
			if !hasMatch {
				continue
			}
			id := "section:" + sec.id
			isActive := sec.id == activeSec
			st := fg("muted")
			if isActive {
				st = fg("brand").Bold(true)
			}
			if m.hover == id {
				st = st.Background(lipgloss.Color(harborPalette["selBg"]))
			}
			label := ansi.Truncate(cleanUI(sec.title), max(1, leftW-1), "…")
			label += strings.Repeat(" ", max(0, leftW-ansi.StringWidth(label)))
			lLines = append(lLines, leftLine{text: paint(st, label), hitID: id})
		}
	}

	divider := paint(fg("border"), " │ ")
	for i := 0; i < bodyH; i++ {
		y := len(p.Lines)
		var line string
		if split {
			if i < len(lLines) {
				line = lLines[i].text
				p.hit(lLines[i].hitID, 1, y, leftW, 1)
			} else {
				line = strings.Repeat(" ", leftW)
			}
			line += divider
		}
		rIdx := scrollTop + i
		if rIdx < len(rLines) {
			row := rLines[rIdx]
			if row.hitID == "" {
				line += row.text
			} else {
				hitX := 1 + leftW + dividerW
				hit := uiRect{ID: row.hitID, X: hitX, Y: y, W: rightW, H: 1}
				copy := m
				if m.pointer != nil {
					copy.hover = ""
					if hit.contains(m.pointer.X, m.pointer.Y) {
						copy.hover = hit.ID
					}
				}
				line += copy.renderSettingsRow(row.item, rightW, row.active)
				p.hit(hit.ID, hit.X, hit.Y, hit.W, hit.H)
			}
		}
		p.line(line)
	}
	p.scrollRail(top, bodyH, len(rLines), scrollTop)
	for _, bl := range bottomLines {
		p.line(bl)
	}
	p.Actions = footer.Actions
	p.Hint = footer.Hint
	out := p.finish(0)
	out.MaxScroll = max(0, len(rLines)-bodyH)
	return out
}

func (m settingsModel) bindingContent() uiPage {
	p := newUIPage(m.width, m.height)
	p.line(paint(fg("brand"), "⚓ Settings · "+m.activeBindingTitle()))
	p.PinnedTop = 1
	keys := m.activeBindings()
	if m.editing {
		title, placeholder := "Edit shortcut", "e.g. prefix+a or ctrl+g"
		if m.bindingCursor == len(keys) {
			title = "Add shortcut"
		}
		if !m.herdrOpen && m.cursor == shortcutPrefix {
			placeholder = "e.g. ctrl+b or f12"
		} else if m.herdrOpen {
			placeholder = "e.g. prefix+b, alt+j or f3"
		}
		p.line(paint(fg("section"), title))
		for _, line := range strings.Split(textEntry(m.input, p.Width, placeholder), "\n") {
			p.line(line)
		}
		p.shortcuts([]uiAction{{ID: "accept", Key: "Enter", Label: "Apply to draft", Primary: true}, {ID: "back", Key: "Esc", Label: "Cancel edit"}}, "")
	} else {

		height := p.Height
		p.Height = max(height, len(keys)+2)
		for i := 0; i <= len(keys); i++ {
			label := "Add shortcut"
			if i < len(keys) {
				label = keys[i]
			}
			id := "binding:" + strconv.Itoa(i)
			p.listRow(id, "", label, "", uiRowStyle{cursor: m.bindingCursor == i, hovered: m.hover == id})
		}
		p.Height = height
		label := "Add"
		if m.bindingCursor < len(keys) {
			label = "Edit"
		}
		p.shortcuts([]uiAction{{ID: "accept", Key: "Enter", Label: label, Primary: true}, {ID: "back", Key: "Esc", Label: "Back"}}, "")
		if m.bindingCursor < len(keys) && (len(keys) > 1 || m.activeBindingOptional()) {
			p.shortcut(uiAction{ID: "remove", Key: "Delete", Label: "Remove"}, false)
		}
		if m.herdrOpen {
			p.shortcut(uiAction{ID: "restore", Key: "Ctrl+R", Label: "Restore default"}, false)
		}
		p.Hint = "↑↓/jk select"
	}
	if m.bindingNotice != "" {
		p.line(paint(fg("value"), cleanUI(m.bindingNotice)))
	}
	return p
}

func (m settingsModel) mousePageState() uiPageState {
	if p, ok := m.hitCache.lookupPage("settings", m.width, m.height); ok {
		return p
	}
	p := m.layout()
	m.hitCache.publish("settings", m.width, m.height, p.uiPageState, uiFrame{})
	return p.uiPageState
}

func (m settingsModel) View() tea.View {
	if m.layoutPicker != nil {
		p := m.layoutPicker.page(m.width, m.height)
		if m.layoutSaving {
			p.line(paint(fg("label"), "Saving layout…"))
		} else if m.notice != "" {
			p.line(paint(fg("warn"), cleanUI(m.notice)))
		}
		return mouseView(p.view())
	}
	if m.hitCache == nil {
		return mouseView(m.layout().view())
	}
	out, ok := m.hitCache.takeView("settings", m.width, m.height, m.hover, "")
	if !ok {
		page := m.layout()
		out = page.view()
		m.hitCache.publish("settings", m.width, m.height, page.uiPageState, uiFrame{view: out, rowHover: m.hover})
	}
	return mouseView(out)
}

func runSettingsApp() error {
	prog, closeCoalescer := newCoalescedTeaProgram(newSettingsModel())
	result, err := prog.Run()
	closeCoalescer()
	if err != nil {
		return err
	}
	settings := result.(settingsModel)
	if settings.nav != "" {
		m := newHarborModel(appService)
		m.enableSessionsHome()
		defer m.cancelRefresh()
		m.screen = settings.nav
		if m.screen == "profiles" {
			m.screen = "profile-list"
			m.profileReturn = "settings"
		}
		if m.screen == "cli-clients" {
			m.cliReturn = "settings"
		}
		prog2, closeCoalescer2 := newCoalescedTeaProgram(m)
		defer closeCoalescer2()
		_, err = prog2.Run()
	}
	return err
}
