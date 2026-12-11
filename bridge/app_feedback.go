package main

import (
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
)

type appNoticeExpired struct{ id uint64 }

func textInputKey(msg tea.Msg) (string, bool) {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		return msg.String(), true
	case tea.PasteMsg:
		return "", true
	default:
		return "", false
	}
}

// Text fields own printable input, including the details shortcut.
func (m harborModel) editingText() bool {
	if m.onSessionsHome() && (m.facets.editor != "" || m.home.tagBar != nil) {
		return true
	}
	if m.codexEditorText() || m.agyEditorText() || m.remoteEditingText() || m.newFormEditingText() || m.modelRaceEditingText() {
		return true
	}
	if m.screen == "new-directory" {
		return !m.picker.list
	}
	if m.uiFocus == "new-client-search" || m.uiFocus == "new-agy-model-search" || m.uiFocus == "selector-search" {
		return true
	}
	if m.searchFocus == m.screen {
		return true
	}
	if m.extensionsEditingText() {
		return true
	}
	switch m.screen {
	case "profile-new", "profile-rename", "cli-set-path", "filter", "rename", "magpie-bind", "magpie-filter", "new-project", "new-name", "new-agy-model-custom", "new-instance-filter", "new-catalog-filter":
		return true
	}
	return false
}

// Normalize page boundaries even when a specialized input handler returns early.
func (m harborModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if ended, ok := msg.(uiFooterPulseEnded); ok {
		if uint64(ended) == m.footerPulse.generation && m.footerPulse.id != "" {
			m.clearFooterPulse()
			m.hitCache.discardReadyView()
		}
		return m, nil
	}
	if pointer, ok := msg.(facetFinderBeforeRelease); ok {
		if !m.facetFinderActive() {
			return m.Update(pointer.release)
		}
		next, cmd := m.Update(pointer.motion)
		next, release := next.Update(pointer.release)
		return next, tea.Batch(cmd, release)
	}
	if before, ok := msg.(mouseBeforeMsg); ok {
		next, wheelCmd := m.Update(before.wheel)
		next, cmd := next.Update(before.next)
		return next, tea.Batch(wheelCmd, cmd)
	}
	if !isMouseMotionMsg(msg) && !isMouseWheelMsg(msg) {
		m.hitCache.discardReadyView()
	}
	if tick, ok := msg.(motionTick); ok {
		return m.motionFrame(tick)
	}
	if notice, ok := msg.(appReleaseNotice); ok {
		m.releaseNotice = notice.notice
		return m, nil
	}
	if m.inFirstRun() {
		next, cmd := m.updateFirstRun(msg)
		n := next.(harborModel)
		return n, tea.Batch(cmd, n.beginSessionsHome())
	}
	if tick, ok := msg.(uiSpinnerTick); ok {
		cmd := tea.Batch(m.accountSpinner.update(tick), m.contentSpinner.update(tick))
		return m, cmd
	}
	source := m.footerSurface()
	action := ""
	if source.kind != "" {
		switch msg.(type) {
		case tea.KeyPressMsg, tea.MouseClickMsg:
			// Never rebuild the page to paint feedback. A missing frame is not
			// permission to infer an active button or postpone the actual action.
			if page, ok := m.hitCache.lookupPage(m.screen, m.width, m.height); ok {
				action = page.footerActivation(msg)
			}
		}
	}
	var next tea.Model = m
	var cmd tea.Cmd
	switch msg.(type) {
	case previewDue, previewDone, stoppedPreviewDone, sessionBranchResult:
	default:
		next, cmd = m.updatePage(msg)
	}
	model := next.(harborModel)
	feedback := model.syncFooterPulse(source, action)
	if model.facetFinderActive() {
		_, changed := msg.(appLoaded)
		_, reloaded := msg.(facetResult)
		_, content := msg.(appContentLoaded)
		if (model.screen != "facet-desk" && !model.onSessionsHome()) || model.settings != nil || model.onSessionsHome() && model.homeBlocking() {
			model.facets.discardFinder("Drag canceled · focus changed")
		} else if changed || reloaded || content {
			rows := model.workbenchVisibleRecords()
			if !model.facetFinderProjectionCurrent(model.facets.batch.finder, rows) {
				model.facets.discardFinder("Drag canceled · view changed")
			}
		}
	}
	if model.screen == "sessions" && model.facets != nil && model.facets.batch.singleReturn {
		model.facets.batch.singleReturn = false
		model.screen = "facet-desk"
		if model.notice != "" {
			model.facets.note = model.notice
			model.notice = ""
		}
	}
	homeInit := model.beginSessionsHome()
	if model.onSessionsHome() {
		if _, ok := msg.(facetResult); ok {
			model.home.revision++
		}
		if model.screen != m.screen {
			model.home.peek, model.facets.pane = "", 1
		}
		if model.home.peek == "" && model.facets.pane != 1 && !isMouseMotionMsg(msg) {
			if !model.homePanelFocusAvailable(model.sessionGeometry(), model.facets.pane) {
				model.facets.pane = 1
			}
		}
		model.syncHomeFocus()
	}
	if model.screen == "sessions" && model.settings == nil && !model.servicePending && !model.suspended {
		model.prepareStructure()
	} else {
		model.sessionStructure = nil
	}
	if isMouseMotionMsg(msg) || (isMouseWheelMsg(msg) && (model.screen == "sessions" || model.screen == "extensions")) {
		// Mouse motion and viewport wheel scrolling never change selection,
		// activity state, working directory, or preview target; skip heavy
		// Sessions header/footer/tree syncs.
		return model, cmd
	}
	visible := model.screen == "sessions" && model.settings == nil && !model.servicePending && !model.suspended && model.refreshContext != nil && model.refreshContext.Err() == nil
	preview, motion, branch := model.syncSessionEffects(msg, visible)
	accountVisible := model.screen == "accounts" && model.settings == nil && !model.suspended
	accountSpin := model.accountSpinner.sync(accountVisible && model.accountUsagePending)
	contentSpin := model.contentSpinner.sync(visible && model.contentSearchPending() && len(model.visibleRows()) == 0)
	return model, tea.Batch(cmd, feedback, homeInit, preview, motion, branch, accountSpin, contentSpin)
}

// All three effects observe the same post-dispatch rows. Share grouping only
// for this synchronous read phase; never retain its session/identity evidence
// across an Update or use it to suppress polling.
func (m *harborModel) syncSessionEffects(msg tea.Msg, visible bool) (tea.Cmd, tea.Cmd, tea.Cmd) {
	if visible && m.grouper == nil && m.sessionFrameGroups == nil && m.currentStructure() == nil {
		_, live := m.service.(previewReader)
		_, stopped := m.service.(stoppedPreviewReader)
		_, branch := m.service.(sessionBranchReader)
		if live || stopped || branch {
			groups := m.sessionDisplayGroups()
			m.sessionFrameGroups = &groups
			defer func() { m.sessionFrameGroups = nil }()
		}
	}
	return m.syncPreview(msg, visible), m.syncMotion(visible), m.syncSessionBranch(msg, visible)
}

func isMouseMotionMsg(msg tea.Msg) bool {
	_, ok := msg.(tea.MouseMotionMsg)
	return ok
}

func isMouseWheelMsg(msg tea.Msg) bool {
	_, _, ok := wheelDelta(msg)
	return ok
}

func (m harborModel) updatePage(msg tea.Msg) (tea.Model, tea.Cmd) {
	if m.sessionsHome() {
		switch v := msg.(type) {
		case sessionsHomePrefsLoaded:
			m.home.prefsReady = true
			m.home.prefs = v.prefs
			if v.err != nil {
				m.home.loadingLabel = v.err.Error()
				m.facets.note = m.home.loadingLabel
			}
			return m, nil
		case sessionsHomePrefsSaved:
			if e := m.home.settings; e != nil && e.saving {
				e.saving = false
				if v.err != nil {
					e.err = v.err.Error()
					return m, nil
				}
				m.home.prefs, m.home.settings, m.home.loadingLabel = v.prefs, nil, ""
				m.facets.note = "Sessions layout saved"
				m.mouseListScreen = ""
				m.invalidateHitCache()
			}
			return m, nil
		}
	}
	if n, cmd, handled := m.homeSurfaceInput(msg); handled {
		next := n.(harborModel)
		if !isMouseMotionMsg(msg) {
			next.invalidateHitCache()
		}
		return next, cmd
	}
	// The workbench owns focus and printable label/query text (including j/k).
	if m.settings == nil && m.screen == "facet-desk" && m.facets != nil {
		switch k := msg.(type) {
		case tea.KeyPressMsg:
			if m.facetFinderActive() {
				m.facets.discardFinder("Drag canceled · selection unchanged")
				switch k.String() {
				case "esc", "x", "t", "T", "enter", " ", "space":
					return m, nil
				}
			}
			if k.String() == "ctrl+c" {
				return m.closePopup()
			}
			return m.facetKey(k)
		case tea.PasteMsg:
			if m.facets.editor != "" {
				m.facets.appendInput(k.Content)
			}
			return m, nil
		case tea.MouseWheelMsg:
			return m.facetWheel(k)
		case tea.MouseClickMsg:
			return m.facetClick(k)
		case tea.MouseReleaseMsg:
			if m.facets.isBatchLayout() {
				return m.facetFinderRelease(k)
			}
		case facetFinderTick:
			return m.facetFinderScroll(k)
		case tea.BlurMsg:
			m.facets.discardFinder("Drag canceled · terminal focus lost")
			m.facets.batch.hoverID = ""
			return m, nil
		case tea.WindowSizeMsg:
			if m.facetFinderActive() && (k.Width != m.width || k.Height != m.height) {
				m.facets.discardFinder("Drag canceled · window resized")
			}
		case tea.MouseMotionMsg:
			if m.facets.isBatchLayout() {
				return m.facetHover(k)
			}
		}
	}

	if !isMouseMotionMsg(msg) {
		if action, handled := m.confirmModalInput(msg); handled {
			next, cmd := m.finishNewFormExit(action)
			n := next.(harborModel)
			n.invalidateHitCache()
			n.updateRowHover(m.screen, msg)
			return n, cmd
		}
	}
	if key, ok := msg.(tea.KeyPressMsg); ok {
		m.closeWarned = false
		switch key.String() {
		case "ctrl+z":
			m.suspended = true
			return m, tea.Suspend
		case "tab", "shift+tab":
			if m.screen != "new-form" && m.screen != codexOptionsScreen && m.screen != agyOptionsScreen && m.screen != "new-directory" && m.screen != "extensions" && !strings.HasPrefix(m.screen, "extensions-") && m.screen != "cli-clients" && !isConnectionsList(m.screen) {
				return m, nil
			}
		}
		if m.settings == nil && !m.editingText() {
			msg = navigationKey(key)
		}
	}
	if _, ok := msg.(tea.ResumeMsg); ok {
		m.suspended = false
		return m.requestRefresh()
	}

	if done, ok := msg.(appServiceDone); ok {
		if !m.servicePending || done.id != m.serviceTaskID {
			return m, nil
		}
		previousScreen := m.screen
		m.servicePending = false
		cmd := done.apply(&m, done.err)
		m.noticeID++
		m.noticeTransient = ordinaryNotice(m.notice)
		if m.noticeTransient {
			id := m.noticeID
			cmd = tea.Batch(cmd, tea.Tick(3*time.Second, func(time.Time) tea.Msg { return appNoticeExpired{id} }))
		}
		if m.screen == "sessions" {
			m.uiFocus = "list"
			m.scroll = 0
		}
		m.invalidateHitCache()
		m.updateRowHover(previousScreen, msg)
		return m, cmd
	}
	if m.settings == nil && isMouseMotionMsg(msg) {
		m.updateMouseFrame(msg, false, false)
		return m, nil
	}
	if m.servicePending {
		if _, ok := msg.(tea.PasteMsg); ok {
			return m, nil
		}
		if key, ok := msg.(tea.KeyPressMsg); ok && key.String() != "ctrl+c" {
			return m, nil
		}
		if _, ok := msg.(tea.MouseMsg); ok {
			if next, cmd, handled := m.handleWindowControlMouse(msg); handled {
				n := next.(harborModel)
				n.updateRowHover(m.screen, msg)
				return n, cmd
			}
			return m, nil
		}
	}

	if key, ok := msg.(tea.KeyPressMsg); ok && key.String() == "?" && m.settings == nil && !m.editingText() && m.screen != "help" && m.screen != "busy" && m.screen != "magpie-busy" && m.screen != "accounts-busy" && m.screen != "accounts-resetting" && m.screen != "cli-updating" {
		m.secondaryHelpScroll = m.scroll
		m.secondaryHelpFocus = m.uiFocus
		m.previous = m.screen
		m.screen = "help"
		m.scroll = 0
		m.updateRowHover(m.previous, msg)
		return m, nil
	}
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		if msg.Code == tea.KeyUp || msg.Code == tea.KeyDown {
			m.mouseListScreen = ""
		}
	case tea.WindowSizeMsg:
		m.mouseListScreen = ""
	}
	next, cmd := m.updateFrame(msg)
	n := next.(harborModel)
	if n.screen != m.screen {
		n.mouseListScreen = ""
		if n.screen == "sessions" {
			n.uiFocus = "list"
			n.scroll = 0
			if n.action == stopAndRemoveAction {
				if m.screen == "error" {
					n.restoreSearchSelection(n.reviewed.ID)
				}
				n.action = ""
				n.stopRemoveNextID = ""
			}
		}
		if strings.HasPrefix(n.screen, "cli-") {
			if pollCmd := n.scheduleCLIJobPoll(); pollCmd != nil {
				cmd = tea.Batch(cmd, pollCmd)
			}
		}
		if n.notice == m.notice && (m.noticeTransient || ordinaryNotice(m.notice) || !feedbackDocumentTransition(m.screen, n.screen)) {
			n.notice = ""
			n.noticeTransient = false
			n.noticeID++
		}
	}
	if n.notice != m.notice && n.noticeID == m.noticeID {
		n.noticeID = m.noticeID + 1
		n.noticeTransient = ordinaryNotice(n.notice)
		if n.noticeTransient {
			id := n.noticeID
			cmd = tea.Batch(cmd, tea.Tick(3*time.Second, func(time.Time) tea.Msg { return appNoticeExpired{id} }))
		}
	}
	if n.settings != nil {
		if m.settings == nil {
			n.invalidateHitCache()
		}
		return n, cmd
	}
	if isMouseWheelMsg(msg) && n.screen == m.screen && m.settings == nil {
		n.updateMouseFrame(msg, n.wheelChanged(m), n.scroll != m.scroll)
		return n, cmd
	}
	if n.scroll != 0 {
		if page, ok := n.additionalPage(); ok {
			n.scroll = clampScroll(n.scroll, 0, page.MaxScroll)
		} else if n.screen == "confirm" || n.screen == "confirm-evidence" {
			n.scroll = clampScroll(n.scroll, 0, n.reviewLayout().MaxScroll)
		}
	}
	n.invalidateHitCache()
	n.updateRowHover(m.screen, msg)
	return n, cmd
}
func (m harborModel) updateFrame(msg tea.Msg) (tea.Model, tea.Cmd) {
	// These background events cannot move an unfiltered Sessions selection.
	// Still run the real refresh/content handler, outer effects and fresh View:
	// timer scheduling, content ownership and clock-dependent labels stay live.
	if m.screen == "sessions" && m.settings == nil {
		switch msg.(type) {
		case appRefreshTick:
			return m.update(msg)
		case appContentLoaded:
			if strings.TrimSpace(m.searchQuery()) == "" {
				return m.update(msg)
			}
		}
	}
	switch msg.(type) {
	case appAccountStatus, appAccountRead, appAccountDone, appAccountRetry:
		next, cmd, _ := m.accountsPageInput(msg)
		return next, cmd
	case extAsyncMsg:
		next, cmd, _ := m.extensionsPageInput(msg)
		return next, cmd
	case appCLIProbed, appCLIChecked, appCLIJobStarted, appCLIJobsPolled, appCLIJobTick, appCLIJobCancelled, appCLIJobFocused, appCLIPathSaved:
		next, cmd, _ := m.cliPageInput(msg)
		return next, cmd
	case appRemoteMachinesLoaded, appRemoteStatusLoaded, appRemoteActionDone, appRemoteProbeDone, appRemoteSetupEvent:
		next, cmd, _ := m.remotePageInput(msg)
		return next, cmd
	case appWorkbenchMagpieLoaded:
		next, cmd, _ := m.newSessionPageInput(msg)
		return next, cmd
	case appRaceCatalogLoaded, appRaceWebOpened:
		next, cmd, _ := m.modelRacePageInput(msg)
		return next, cmd
	}
	if m.settings != nil && !isRuntimeRefresh(msg) {
		return m.update(msg)
	}
	if _, ok := msg.(tea.PasteMsg); ok {
		if !m.editingText() {
			return m, nil
		}
		m.closeWarned = false
	}
	if next, cmd, handled := m.handleWindowControlMouse(msg); handled {
		return next, cmd
	}
	if key, ok := msg.(tea.KeyPressMsg); ok && (key.String() == "ctrl+c" || key.String() == "ctrl+g") {
		if key.String() == "ctrl+c" && m.screen == "new-form" && m.formActive {
			next, cmd, _ := m.requestNewFormExit(true)
			return next, cmd
		}
		return m.update(msg)
	}
	if key, ok := msg.(tea.KeyPressMsg); ok && isConnectionsList(m.screen) && !m.editingText() {
		target := ""
		switch key.String() {
		case "1":
			target = "magpie"
		case "2":
			target = "remote-list"
		case "tab", "shift+tab":
			target = "magpie"
			if m.screen == "magpie" {
				target = "remote-list"
			}
		}
		if target != "" {
			cmd := m.selectConnectionsSection(target)
			return m, cmd
		}
	}
	if key, ok := msg.(tea.KeyPressMsg); ok && !m.editingText() && !m.archivedView {
		tab := m.screen
		if tab == "remote-list" {
			tab = "magpie"
		}
		if next := adjacentTab(tab, key.String()); next != "" {
			return m.activateSessions("nav:" + next)
		}
	}
	if next, cmd, handled := m.additionalPageInput(msg); handled {
		return next, cmd
	}
	if next, cmd, handled := m.updateReviewUI(msg); handled {
		return next, cmd
	}
	if next, cmd, handled := m.updateSessionsUI(msg); handled {
		return next, cmd
	}
	if _, ok := msg.(tea.MouseMsg); ok {
		return m, nil
	}
	deferReset := func(next tea.Model, cmd tea.Cmd) (tea.Model, tea.Cmd) {
		n := next.(harborModel)
		if n.screen == "confirm" && m.screen != "confirm" {
			n.reviewOpenedAt = time.Now()
			n.uiFocus = "review:esc"
			if n.action == "query-resume" || n.action == "resume" {
				n.uiFocus = "review:enter"
			}
		}
		if n.screen == "sessions" && n.searchSelectedID() != m.searchSelectedID() {
			n.detailScroll = 0
		}
		if n.screen != m.screen || n.searchQuery() != m.searchQuery() {
			n.mouseListScreen = ""
		}
		return n, cmd
	}

	if expired, ok := msg.(appNoticeExpired); ok {
		if expired.id == m.noticeID && m.noticeTransient {
			m.notice = ""
			m.noticeTransient = false
		}
		return deferReset(m, nil)
	}
	if next, cmd, handled := m.updateSearch(msg); handled {
		return deferReset(next, cmd)
	}
	if key, ok := msg.(tea.KeyPressMsg); ok && (key.String() == "up" || key.String() == "down" || key.String() == "j" || key.String() == "k" || key.String() == "/") {
		m.selectionMissing = false
	}
	oldID := m.searchSelectedID()
	next, cmd := m.update(msg)
	n := next.(harborModel)
	switch msg := msg.(type) {
	case appContentLoaded:
		if m.screen != "magpie" && m.screen != "new-instance" && m.screen != "new-catalog" &&
			strings.TrimSpace(m.searchQuery()) != "" {
			if oldID == "" && !m.selectionMissing {
				n.selectBestSessionSearch()
			} else if !m.selectionMissing && !n.guardMissingSessionSelection(oldID, n.hasVisibleRowID(oldID)) {
				n.restoreSearchSelection(oldID)
			}
		}
	case appLoaded:
		if msg.generation != m.listGeneration {
			break
		}
		n.popupOrigin = sessionPopupOrigin{}
		if msg.err == nil && oldID == "" && m.screen == "sessions" && m.settings == nil &&
			!m.archivedView && m.filter == "" && m.searchFocus == "" {
			if id := m.popupOrigin.sessionID(n.sessions); id != "" {
				n.focusSessionRowID(id)
				break
			}
		}
		if oldID != "" && !strings.HasPrefix(oldID, "toggle:") && !strings.HasPrefix(m.screen, "magpie") && m.screen != "new-instance" && m.screen != "new-catalog" {
			found := false
			for _, v := range n.sessions {
				if v.ID == oldID && v.Archived == n.archivedView {
					found = true
					break
				}
			}
			if found && strings.TrimSpace(m.searchQuery()) != "" {
				found = n.hasVisibleRowID(oldID)
			}
			n.guardMissingSessionSelection(oldID, found)
		}
		n.restoreSearchSelection(oldID)
	case appInstances:
		if m.contextInstance == "" {
			n.restoreSearchSelection(oldID)
		}
	}
	if n.screen == "sessions" && n.searchSelectedID() != oldID {
		n.detailScroll = 0
	}
	if n.screen != m.screen {
		n.searchFocus = ""
	}
	renew := false
	switch v := msg.(type) {
	case appResult:
		renew = v.err == nil
	case appMagpieDone:
		renew = v.err == nil
	case appDirectoryValidated:
		renew = v.err == nil && m.screen == "new-project" && v.generation == m.generation && v.path == m.input.Value()
	}
	if n.notice != m.notice || n.noticeID != m.noticeID || renew {
		n.noticeID = m.noticeID + 1
		if !strings.HasPrefix(n.notice, "Cannot open management.") {
			n.noticeCanStart = false
		}
		n.noticeTransient = ordinaryNotice(n.notice)
		if n.noticeTransient {
			id := n.noticeID
			cmd = tea.Batch(cmd, tea.Tick(3*time.Second, func(time.Time) tea.Msg { return appNoticeExpired{id} }))
		}
	}
	if n.screen == "error" && m.screen != "error" {
		n.errorReturn = m.screen
		if n.errorReturn == "busy" {
			n.errorReturn = "sessions"
		}
	}
	return deferReset(n, cmd)
}

func (m *harborModel) guardMissingSessionSelection(id string, present bool) bool {
	if present || id == "" || strings.HasPrefix(id, "toggle:") {
		return false
	}
	m.selectionMissing = true
	if m.screen == "sessions-more" {
		m.screen = "sessions"
	}
	if !m.showingStopAndRemoveError() {
		m.notice = "Selected session disappeared or changed; refresh and select a target."
	}
	return true
}

func (m harborModel) feedbackLine() string {
	if m.notice == "" || m.screen == "error" {
		return ""
	}
	if m.noticeTransient {
		return m.notice + " · ctrl+g dismiss"
	}
	hint := "! details · ctrl+g dismiss · ⚠ "
	if m.editingText() {
		hint = "ctrl+g dismiss · ⚠ "
	}
	return hint + strings.TrimSpace(m.notice)
}

func ordinaryNotice(s string) bool {
	if strings.HasPrefix(s, "Stopped and removed ") {
		return true
	}
	if s == "Opening Model Race in browser…" || strings.HasPrefix(s, "Opened Model Race in browser") {
		return true
	}
	return s == "Directory selected" || s == "Directory selected. Enter continues." || strings.HasPrefix(s, "Original environment binding recorded;") || s == "Action completed" || s == "Magpie action completed" || s == "Directory ready. Enter continues." || s == "Profile saved" || strings.HasPrefix(s, "Profile selected:") || strings.HasPrefix(s, "Default saved;") || s == codexOptionsSaved || s == agyOptionsSaved || strings.HasPrefix(s, "Pinned ") || strings.HasPrefix(s, "Unpinned ") || strings.HasPrefix(s, "Archived ") || strings.HasPrefix(s, "Unarchived ") || strings.HasPrefix(s, "Sessions: ")
}

// Evidence belongs to the action that produced it. Documents are temporary
// views of that action; cancelling or opening another task ends its feedback.
func feedbackDocumentTransition(from, to string) bool {
	isDocument := func(screen string) bool {
		switch screen {
		case "help", "error", "detail", "confirm-evidence", "magpie-detail", "new-instance-detail", "magpie-context", "cli-detail":
			return true
		}
		return false
	}
	return isDocument(from) || isDocument(to)
}
