package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
)

type appRefreshTick struct{}
type appSessionInspected struct {
	expected, current sessionView
	recheck           bool
	nativeConfig      string
	fingerprint       string
	candidates        []recoveryCandidate
	pane              previousPane
	blocked           error
	selection         *codexSelection
	selectionErr      error
	agyStatus         *agyStatusSnapshot
	err               error

	claudeConnectionChanged bool
}

type appContextReady struct {
	id  string
	err error
}

type appLoaded struct {
	profiles       []profile
	initialProfile *profileBinding
	generation     uint64
	sessions       []sessionView
	err            error
}

type appContentLoaded struct{ snapshot *sessionContentSnapshot }

type sessionPopupOrigin struct {
	pane, socket, identity string
}

func (o sessionPopupOrigin) sessionID(sessions []sessionView) string {
	if o.identity == "" {
		return ""
	}
	for _, s := range sessions {
		if !s.Archived && s.Runtime.Presence == "observed" && s.HerdrPane == o.pane &&
			s.HerdrSocket == o.socket && s.Runtime.Instance == o.identity {
			return s.ID
		}
	}
	return ""
}

type appNewReady struct {
	generation   uint64
	environment  appEnvironment
	draftProfile *profileBinding
	profiles     []profile
	models       []catalogModel
	err          error
}
type appCreated struct {
	record session
	err    error
}
type appPreviousPane struct {
	pane previousPane
	err  error
}
type appOpened struct{ err error }
type appResult struct{ err error }
type appClaudeGatewayChecked struct {
	session session
	err     error
}

type appRoute struct {
	id     string
	route  observedRoute
	err    error
	window codexWindowObservation
}

// harborModel owns interaction only. All product effects cross the service seam.
type harborModel struct {
	facets               *facetDesk
	home                 *sessionsHomeState
	footerPulse          uiFooterPulse
	firstRun             *firstRunUIState
	preview              previewState
	previewExpanded      bool
	projectBranch        sessionBranchState
	motion               sessionMotion
	suspended            bool
	servicePending       bool
	serviceTaskID        uint64
	profileReturn        string
	profileReturnScroll  int
	profileReview        *profileReviewState
	activeProfile        *profileBinding
	profiles             []profile
	profileCursor        int
	profileDefaultCursor int
	profileInstances     []magpieInstance
	secondaryHelpScroll  int
	secondaryHelpFocus   string
	reviewOpenedAt       time.Time

	refreshContext     context.Context
	cancelRefresh      context.CancelFunc
	refreshing         bool
	pollScheduled      bool
	selectionMissing   bool
	discoveryNotice    string
	popupOrigin        sessionPopupOrigin
	contentSnapshot    *sessionContentSnapshot
	sessionSearchCache *sessionSearchCache
	contentLoading     bool
	contentQueued      bool
	contentSpinner     uiSpinner

	uiFocus                string
	uiHover                string
	rowHover               string
	closeWarned            bool
	stopRemoveNextID       string
	mousePosition          *tea.Mouse
	sessionFrameGroups     *[]sessionDisplayGroup
	sessionStructure       *sessionStructure
	hitCache               *uiHitCache
	settings               *settingsModel
	mouseListScreen        string
	mouseListStart         int
	detailScroll           int
	picker                 directoryPicker
	previousPane           previousPane
	recoveryCandidates     []recoveryCandidate
	recoveryCursor         int
	recoveryBlocked        string
	recoveryRetry          bool
	recoveryFingerprint    string
	directoryChoices       []string
	directoryCursor        int
	scroll                 int
	generation             uint64
	listGeneration         uint64
	routeSessionID         string
	codexWindow            codexWindowObservation
	service                applicationService
	grouper                sessionGrouper
	width, height          int
	sessions               []sessionView
	cursor                 int
	archivedView           bool
	archivedFilter         string
	expandedGroups         map[string]bool
	nodeCollapsed          map[string]bool
	flatSessions           bool
	keepSelectedID         string
	sessionsReturnID       string
	searchFocus            string
	filter                 string
	input                  textinput.Model
	screen                 string
	previous               string
	action                 string
	reviewed               session
	reviewedObservation    *runtimeObservation
	notice                 string
	releaseNotice          *harborReleaseNotice
	releaseNoticeCheck     tea.Cmd
	noticeID               uint64
	noticeTransient        bool
	errorReturn            string
	noticeCanStart         bool
	route                  observedRoute
	environment            appEnvironment
	nativeReview           string
	accountResult          string
	accountWaiting         *accountExec
	accountRetryInFlight   bool
	accountQuitAfter       *accountExec
	accountWaitReason      string
	accountProfile         *profileBinding
	accountSessionID       string
	accountGeneration      uint64
	accountSnapshot        *profileAccountResult
	accountCache           map[profileBinding]profileAccountResult
	accountUsagePending    bool
	accountUsageError      error
	accountSpinner         uiSpinner
	accountRow             string
	accountListScroll      int
	accountReview          accountActionReview
	accountResetReview     string
	accountResetNotice     string
	agyAccount             *agyAccountSnapshot
	agyAccountGeneration   uint64
	agySwitchPending       bool
	agySwitchWaiting       bool
	agySwitchLaunch        bool
	agySwitchGeneration    uint64
	agySwitchReady         *agySwitchReadiness
	accountResultAGY       bool
	ext                    extensionState
	cli                    cliUIState
	cliReturn              string
	remote                 remoteUIState
	raceSvc                modelRaceService
	race                   modelRaceUIState
	reviewedSelection      *codexSelection
	selectionReviewErr     error
	selectionFallback      bool
	formActive             bool
	formFocus              int
	formPane               string
	formNameEditing        bool
	formNameSaved          string
	formDrawerMode         string
	formInitialDraft       sessionDraft
	formDiscardConfirm     bool
	formDiscardClose       bool
	confirmModalFocus      int
	formOptionsField       int
	formClientsShowMissing bool
	workbenchMagpieGen     uint64
	workbenchMagpieBusy    bool
	formSaved              sessionDraft
	formCodexProfile       *profileBinding
	creationConnections    map[profileBinding]string
	codexEditor            codexOptionEditor
	agyEditor              agyOptionEditor
	claudeLaunch           claudeLaunchEditor
	agyModels              []agyModelCandidate
	agyModelsNotice        string
	agyModelsLoading       bool
	agyModelsLoaded        bool
	agyModelsCursor        int
	agyModelVariants       map[string]int
	agyModelsReq           *agyModelsRequest
	reviewedAGYStatus      *agyStatusSnapshot
	creating               bool
	draft                  sessionDraft
	reports                []instanceReport
	instanceCursor         int
	instanceID             string
	contextInstance        string
	newInstances           []instanceReport
	instanceFilter         string
	models                 []catalogModel
	modelsInstance         string
	catalogFilter          string
	catalogCursor          int
	catalogEfforts         map[string]string
	connectionCursor       int
	clientCursor           int
	referenceAccepted      bool
	newOnOpen              bool

	claudeAccount           *claudeAccountStatus
	claudeAccountRequest    profileBinding
	claudeAccountGeneration uint64

	reviewedClaudeConnectionChanged bool
	claudeEditor                    claudeModelEditor
}

func newHarborModel(s applicationService) harborModel {
	input := textinput.New()
	input.CharLimit = 1024
	ctx, cancel := context.WithCancel(context.Background())
	return harborModel{refreshContext: ctx, cancelRefresh: cancel, refreshing: true, service: s, raceSvc: newModelRace(), width: 80, height: 24, input: input, screen: "sessions", hitCache: newUIHitCache(), sessionSearchCache: &sessionSearchCache{}}
}
func newMagpieModel(s applicationService) harborModel {
	m := newHarborModel(s)
	m.enableSessionsHome()
	m.refreshing = false
	m.screen = "magpie-context-loading"
	return m
}
func (m harborModel) Init() tea.Cmd {
	return tea.Batch(m.initialLoad(), m.releaseNoticeCheck)
}

func (m harborModel) initialLoad() tea.Cmd {
	if m.screen == firstRunOpeningScreen {
		return m.readFirstRunStatus()
	}
	if m.screen == "magpie-context-loading" {
		return func() tea.Msg { id, err := m.service.ManagementContext(); return appContextReady{id, err} }
	}

	if m.screen == "magpie" {
		return m.loadInstances()
	}
	if m.screen == "cli-clients" {
		if svc := m.cliService(); svc != nil {
			gen := m.cli.generation
			pollGen := m.cli.pollGen
			probe := func() tea.Msg {
				return appCLIProbed{generation: gen, statuses: svc.ProbeCLIClients(context.Background())}
			}
			poll := func() tea.Msg {
				return appCLIJobsPolled{generation: pollGen, jobs: svc.ListCLIJobs()}
			}
			return tea.Batch(m.load(), probe, poll)
		}
		return m.load()
	}
	return m.load()
}
func (m harborModel) load() tea.Cmd {
	return func() tea.Msg {
		var s []sessionView
		var e error
		if h, ok := m.service.(interface {
			ListContext(context.Context) ([]sessionView, error)
		}); ok {
			parent := m.refreshContext
			if parent == nil {
				parent = context.Background()
			}
			ctx, cancel := context.WithTimeout(parent, 2500*time.Millisecond)
			defer cancel()
			s, e = h.ListContext(ctx)
		} else {
			s, e = m.service.List()
		}
		var profiles []profile
		var initial *profileBinding
		if p, err := m.service.EnsureProfiles(); err == nil {
			profiles, _ = m.service.Profiles()
			if b, err := primaryProfileBinding(p); err == nil {
				initial = &b
			}
		}
		return appLoaded{profiles: profiles, initialProfile: initial, sessions: s, err: e, generation: m.listGeneration}
	}
}
func (m harborModel) requestRefresh() (tea.Model, tea.Cmd) {
	if m.refreshing || m.refreshContext != nil && m.refreshContext.Err() != nil {
		return m, nil
	}
	m.refreshing = true
	m.listGeneration++
	return m, m.load()
}
func (m harborModel) forceRefresh() (tea.Model, tea.Cmd) {
	if m.refreshContext != nil && m.refreshContext.Err() != nil {
		return m, nil
	}
	m.refreshing = true
	m.listGeneration++
	return m, m.load()
}
func (m harborModel) refreshTimer() tea.Cmd {
	return func() tea.Msg {
		return tea.BatchMsg{tea.Tick(2*time.Second, func(time.Time) tea.Msg { return appRefreshTick{} })}
	}
}
func (m *harborModel) beginSessionContentLoad() tea.Cmd {
	reader, ok := m.service.(sessionContentReader)
	ctx := m.refreshContext
	if !ok || ctx == nil || ctx.Err() != nil {
		return nil
	}
	if m.contentLoading {
		m.contentQueued = true
		return nil
	}
	m.contentLoading, m.contentQueued = true, false
	views := append([]sessionView(nil), m.sessions...)
	previous := m.contentSnapshot
	return func() tea.Msg {
		snapshot := reader.ReadSessionContent(ctx, views, previous)
		if ctx.Err() != nil {
			return nil
		}
		return appContentLoaded{snapshot: &snapshot}
	}
}

func (m harborModel) contentSearchPending() bool {
	return m.contentLoading && m.contentSnapshot == nil && strings.TrimSpace(m.searchQuery()) != ""
}

func (m harborModel) archivedCount() int {
	if s := m.currentStructure(); s != nil {
		return s.archivedCount
	}
	count := 0
	for _, s := range m.sessions {
		if !s.External && s.Archived {
			count++
		}
	}
	return count
}
func (m harborModel) sessionDisplayGroups() []sessionDisplayGroup {
	if m.sessionFrameGroups != nil {
		return *m.sessionFrameGroups
	}
	scoped := m.sessions
	for i := range m.sessions {
		v := &m.sessions[i]
		if v.Archived != m.archivedView || (m.archivedView && v.External) {
			scoped = make([]sessionView, 0, len(m.sessions)-1)
			scoped = append(scoped, m.sessions[:i]...)
			for j := i + 1; j < len(m.sessions); j++ {
				t := &m.sessions[j]
				if t.Archived == m.archivedView && (!m.archivedView || !t.External) {
					scoped = append(scoped, *t)
				}
			}
			break
		}
	}
	query := m.filter
	if m.archivedView {
		query = m.archivedFilter
	}
	matches := m.sessionSearchMatches(scoped, query)
	scoped = m.homeFilterRows(scoped)
	if !m.archivedView && m.grouper == nil {
		return buildSessionTreeDisplayGroups(scoped, matches, m.flatSessions, m.expandedGroups, m.nodeCollapsed, m.keepSelectedID)
	}
	if m.grouper != nil && !m.archivedView {
		scoped = append([]sessionView(nil), scoped...)
	}
	return buildSessionDisplayGroups(m.grouper, scoped, matches, m.archivedView, m.expandedGroups, m.keepSelectedID)
}
func (m harborModel) visibleRows() []sessionRow {
	groups := m.sessionDisplayGroups()
	if len(groups) == 1 {
		return groups[0].Rows
	}
	count := 0
	for _, g := range groups {
		count += len(g.Rows)
	}
	out := make([]sessionRow, 0, count)
	for _, g := range groups {
		out = append(out, g.Rows...)
	}
	return out
}
func (m harborModel) visible() []sessionView {
	rows := m.visibleRows()
	out := make([]sessionView, 0, len(rows))
	for _, r := range rows {
		if r.Kind == sessionRowItem {
			out = append(out, r.View)
		}
	}
	return out
}
func sessionRowAt(groups []sessionDisplayGroup, index int) (sessionRow, bool) {
	if index < 0 {
		return sessionRow{}, false
	}
	for i := range groups {
		if index < len(groups[i].Rows) {
			return groups[i].Rows[index], true
		}
		index -= len(groups[i].Rows)
	}
	return sessionRow{}, false
}

func sessionFocusPosition(groups []sessionDisplayGroup, id string, fallback int) int {
	n := 0
	for i := range groups {
		for j := range groups[i].Rows {
			if groups[i].Rows[j].RowID() == id {
				return n + j
			}
		}
		n += len(groups[i].Rows)
	}
	return clampScroll(fallback, 0, max(0, n-1))
}
func (m harborModel) selectedRow() (sessionRow, bool) {
	if m.selectionMissing {
		return sessionRow{}, false
	}
	if s := m.currentStructure(); s != nil {
		return s.plan(m.sessions, m.cursor, 1).rowAt(clampScroll(m.cursor, 0, max(0, len(s.rows)-1)))
	}
	groups := m.sessionDisplayGroups()
	if row, ok := sessionRowAt(groups, max(0, m.cursor)); ok {
		return row, true
	}
	// Historical selection clamps a high cursor to the last selectable row.
	for i := len(groups) - 1; i >= 0; i-- {
		if n := len(groups[i].Rows); n > 0 {
			return groups[i].Rows[n-1], true
		}
	}
	return sessionRow{}, false
}
func (m harborModel) selected() (sessionView, bool) {
	row, ok := m.selectedRow()
	if !ok || row.Kind != sessionRowItem {
		return sessionView{}, false
	}
	return row.View, true
}
func (m harborModel) currentGroupExpanded() (string, bool) {
	if m.archivedView || m.filter != "" {
		return "", false
	}
	row, ok := m.selectedRow()
	if !ok || !m.expandedGroups[row.GroupID] {
		return "", false
	}
	var groups []sessionDisplayGroup
	if s := m.currentStructure(); s != nil {
		groups = s.heads
	} else {
		groups = m.sessionDisplayGroups()
	}
	for _, g := range groups {
		if g.ID == row.GroupID && g.Expanded {
			return row.GroupID, true
		}
	}
	return "", false
}
func (m *harborModel) focusSessionRowID(id string) {
	if id != "" && !strings.HasPrefix(id, "toggle:") {
		m.keepSelectedID = id
	} else {
		m.keepSelectedID = ""
	}
	if s := m.currentStructure(); s != nil {
		m.cursor = s.focus(id, m.cursor)
		return
	}
	m.cursor = sessionFocusPosition(m.sessionDisplayGroups(), id, m.cursor)
}
func (m *harborModel) moveSessionCursor(delta int) {
	rows := m.visibleRows()
	if len(rows) == 0 {
		m.cursor = 0
		m.keepSelectedID = ""
		m.route = observedRoute{}
		return
	}
	cur := min(max(0, m.cursor), len(rows)-1)
	nextIdx := min(max(0, cur+delta), len(rows)-1)
	target := rows[nextIdx]
	m.focusSessionRowID(target.RowID())
	m.selectionMissing = false
	m.route = observedRoute{}
}
func (m *harborModel) toggleSessionGroup(groupID string) {
	m.expandedGroups = maps.Clone(m.expandedGroups)
	if m.expandedGroups == nil {
		m.expandedGroups = map[string]bool{}
	}
	if m.expandedGroups[groupID] {
		delete(m.expandedGroups, groupID)
	} else {
		m.expandedGroups[groupID] = true
	}
	m.mouseListScreen = ""
	m.selectionMissing = false
	m.route = observedRoute{}
	m.focusSessionRowID("toggle:" + groupID)
}
func (m *harborModel) collapseCurrentGroup() bool {
	groupID, ok := m.currentGroupExpanded()
	if !ok {
		return false
	}
	m.expandedGroups = maps.Clone(m.expandedGroups)
	delete(m.expandedGroups, groupID)
	m.mouseListScreen = ""
	m.selectionMissing = false
	m.route = observedRoute{}
	m.focusSessionRowID("toggle:" + groupID)
	return true
}

func (m harborModel) hasSessionHierarchy() bool {
	if s := m.currentStructure(); s != nil {
		return s.hierarchy
	}
	if m.archivedView {
		return false
	}
	parented := false
	for i := range m.sessions {
		if m.sessions[i].ParentID != "" && !m.sessions[i].Archived && !m.sessions[i].External {
			parented = true
			break
		}
	}
	if !parented {
		return false
	}
	ids := make(map[string]bool, len(m.sessions))
	for _, s := range m.sessions {
		if !s.Archived && !s.External {
			ids[s.ID] = true
		}
	}
	for _, s := range m.sessions {
		if !s.Archived && !s.External && s.ParentID != "" && s.ParentID != s.ID && ids[s.ParentID] {
			return true
		}
	}
	return false
}

func visibleRowIsDescendant(rows []sessionRow, ancestorID, targetID string) bool {
	if ancestorID == "" || targetID == "" || ancestorID == targetID {
		return false
	}
	parentOf := make(map[string]string, len(rows))
	for _, r := range rows {
		if r.Kind == sessionRowItem {
			parentOf[r.View.ID] = r.Tree.VisibleParentID
		}
	}
	seen := map[string]bool{}
	cur := parentOf[targetID]
	for cur != "" && !seen[cur] {
		if cur == ancestorID {
			return true
		}
		seen[cur] = true
		cur = parentOf[cur]
	}
	return false
}

func visibleRowRootID(rows []sessionRow, targetID string) string {
	parentOf := make(map[string]string, len(rows))
	for _, r := range rows {
		if r.Kind == sessionRowItem {
			parentOf[r.View.ID] = r.Tree.VisibleParentID
		}
	}
	seen := map[string]bool{}
	cur := targetID
	for cur != "" && !seen[cur] {
		seen[cur] = true
		p := parentOf[cur]
		if p == "" {
			return cur
		}
		cur = p
	}
	return targetID
}

func (m *harborModel) toggleNodeFold(sessionID string) bool {
	if m.archivedView || m.flatSessions || sessionID == "" {
		return false
	}
	rows := m.visibleRows()
	var target *sessionRow
	for i := range rows {
		if rows[i].Kind == sessionRowItem && rows[i].View.ID == sessionID {
			target = &rows[i]
			break
		}
	}
	if target == nil || !target.Tree.HasChildren {
		return false
	}
	if m.filter != "" {
		m.notice = "Clear search to fold matching subagents."
		return true
	}
	nextCollapsed := !target.Tree.Collapsed
	m.nodeCollapsed = maps.Clone(m.nodeCollapsed)
	if m.nodeCollapsed == nil {
		m.nodeCollapsed = map[string]bool{}
	}
	focusID := ""
	if !m.selectionMissing {
		focusID = m.searchSelectedID()
		if nextCollapsed && visibleRowIsDescendant(rows, sessionID, focusID) {
			focusID = sessionID
		}
	}
	m.nodeCollapsed[sessionID] = nextCollapsed
	m.mouseListScreen = ""
	m.route = observedRoute{}
	if !m.selectionMissing && focusID != "" {
		m.focusSessionRowID(focusID)
	}
	return true
}

func (m *harborModel) collapseCurrentSubtree() bool {
	if m.archivedView || m.flatSessions {
		return false
	}
	row, ok := m.selectedRow()
	if !ok || row.Kind != sessionRowItem {
		return false
	}
	if row.Tree.HasChildren && !row.Tree.Collapsed {
		return m.toggleNodeFold(row.View.ID)
	}
	if row.Tree.VisibleParentID != "" {
		return m.toggleNodeFold(row.Tree.VisibleParentID)
	}
	return false
}

func (m *harborModel) toggleAllNodeFolds() bool {
	if m.archivedView || m.flatSessions {
		return false
	}
	if m.filter != "" {
		m.notice = "Clear search to fold matching subagents."
		return true
	}
	var managed []sessionView
	for _, s := range m.sessions {
		if !s.Archived && !s.External {
			managed = append(managed, s)
		}
	}
	roots := buildManagedForest(managed)
	parentIDs := []string{}
	var collect func(n *sessionTreeNode)
	collect = func(n *sessionTreeNode) {
		if len(n.Children) > 0 {
			parentIDs = append(parentIDs, n.View.ID)
			for _, c := range n.Children {
				collect(c)
			}
		}
	}
	for _, r := range roots {
		collect(r)
	}
	if len(parentIDs) == 0 {
		return false
	}
	rows := m.visibleRows()
	anyExpanded := false
	for _, r := range rows {
		if r.Kind == sessionRowItem && r.Tree.HasChildren && !r.Tree.Collapsed {
			anyExpanded = true
			break
		}
	}
	m.nodeCollapsed = maps.Clone(m.nodeCollapsed)
	if m.nodeCollapsed == nil {
		m.nodeCollapsed = map[string]bool{}
	}
	focusID := ""
	if !m.selectionMissing {
		focusID = m.searchSelectedID()
		if anyExpanded && focusID != "" && !strings.HasPrefix(focusID, "toggle:") {
			focusID = visibleRowRootID(rows, focusID)
		}
	}
	for _, pid := range parentIDs {
		m.nodeCollapsed[pid] = anyExpanded
	}
	m.mouseListScreen = ""
	m.route = observedRoute{}
	if !m.selectionMissing && focusID != "" {
		m.focusSessionRowID(focusID)
	}
	return true
}

func (m *harborModel) toggleFlatSessions() {
	if m.archivedView {
		return
	}
	curID := ""
	if !m.selectionMissing {
		curID = m.searchSelectedID()
	}
	m.flatSessions = !m.flatSessions
	m.mouseListScreen = ""
	m.route = observedRoute{}
	if !m.selectionMissing && curID != "" {
		m.focusSessionRowID(curID)
	}
	if !m.selectionMissing {
		if m.flatSessions {
			m.notice = "Sessions: flat view"
		} else {
			m.notice = "Sessions: tree view"
		}
	}
}
func (m harborModel) hasVisibleRowID(targetID string) bool {
	if targetID == "" {
		return false
	}
	for _, r := range m.visibleRows() {
		if r.RowID() == targetID {
			return true
		}
	}
	return false
}
func (m harborModel) neighborRowIDAfterRemoval(targetID string) string {
	rows := m.visibleRows()
	for i, r := range rows {
		if r.RowID() == targetID {
			if i+1 < len(rows) {
				return rows[i+1].RowID()
			}
			if i-1 >= 0 {
				return rows[i-1].RowID()
			}
			return ""
		}
	}
	return ""
}
func (m harborModel) openSettingsModel() settingsModel {
	settings := newSettingsModel()
	settings.width, settings.height = m.width, m.height
	switch len(m.profiles) {
	case 0:
		settings.profileSummary = "Default"
	case 1:
		settings.profileSummary = m.profiles[0].Name
	default:
		active := m.profileShortLabel(m.activeProfile)
		settings.profileSummary = fmt.Sprintf("%d profiles · %s", len(m.profiles), active)
	}
	if len(m.cli.statuses) > 0 {
		settings.cliSummary = cliClientsSummaryText(m.cli.statuses)
	}
	return settings
}

func (m harborModel) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if r, ok := msg.(facetResult); ok {
		return m.facetApplyResult(r)
	}
	if saved, ok := msg.(workbenchLayoutSaved); ok && saved.err == nil && m.facets != nil {
		m.facets.layout = saved.layout
		m.facets.prefEpoch++
		m.facets.previewOverride = nil
		m.facets.previewOpen = false
	}

	if m.settings != nil && !isRuntimeRefresh(msg) {
		if size, ok := msg.(tea.WindowSizeMsg); ok {
			m.width, m.height = max(20, size.Width), max(10, size.Height)
		}
		next, cmd := m.settings.Update(msg)
		settings := next.(settingsModel)
		if settings.closed {
			m.settings = nil
			if settings.quitPopup {
				return m.closePopup()
			}
			if settings.nav != "" {
				if settings.nav == "accounts" {
					m.screen = "sessions"
					return m.updatePage(uiKey("a"))
				}
				if settings.nav == "extensions" {
					m.screen = "extensions"
					m.scroll = 0
					return m, m.beginExtensionsInspect()
				}
				m.screen = settings.nav
				if m.screen == "profiles" {
					m.profileReturn = "settings"
					m.screen = "profile-list"
					return m, m.loadProfiles()
				}
				if m.screen == "cli-clients" {
					m.cliReturn = "settings"
					m.scroll = 0
					return m, m.beginCLIInspect()
				}
				if m.screen == "magpie" {
					return m, m.loadInstances()
				}
			}
			return m, nil
		}
		m.settings = &settings
		return m, cmd
	}
	if k, ok := msg.(tea.KeyPressMsg); ok && m.settings == nil && m.screen == "sessions" && m.searchFocus == "" && !m.sessionsHome() && !m.editingText() && k.String() == "b" {
		return m.openFacetDesk()
	}
	// Help overlays the underlying model; async responses still advance it.
	if m.screen == "help" {
		_, key := msg.(tea.KeyPressMsg)
		_, resize := msg.(tea.WindowSizeMsg)
		if !key && !resize {
			overlayScroll := m.scroll
			m.screen = m.previous
			m.scroll = m.secondaryHelpScroll
			m.uiFocus = m.secondaryHelpFocus
			next, cmd := m.updatePage(msg)
			underlying := next.(harborModel)
			underlying.previous = underlying.screen
			underlying.secondaryHelpScroll = underlying.scroll
			underlying.scroll = overlayScroll
			underlying.screen = "help"
			return underlying, cmd
		}
	}
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = max(20, msg.Width)
		m.height = max(10, msg.Height)
		return m, nil
	case directoryPreviewResult:
		p := &m.picker
		inDir := m.screen == "new-directory" || m.screen == "new-form" || (m.screen == "help" && (m.previous == "new-directory" || m.previous == "new-form"))
		if !inDir || msg.generation != p.previewGeneration || msg.path != p.previewPath {
			return m, nil
		}
		rows := p.matches()
		if len(rows) == 0 || rows[min(p.cursor, len(rows)-1)].path != msg.path {
			return m, nil
		}
		p.preview = msg.text
		return m, nil
	case directoryResult:
		inDir := m.screen == "new-directory" || m.screen == "new-form" || (m.screen == "help" && (m.previous == "new-directory" || m.previous == "new-form"))
		if !inDir || msg.generation != m.picker.generation {
			return m, nil
		}
		m.picker.entries = msg.entries
		m.picker.searching = false
		m.picker.err = msg.err
		m.picker.truncated = msg.truncated
		return m, m.requestDirectoryPreview()
	case appDirectoryValidated:
		if m.screen != "new-project" || msg.generation != m.generation || msg.path != m.input.Value() {
			return m, nil
		}
		m.notice = "Directory ready. Enter continues."
		if msg.err != nil {
			m.notice = msg.err.Error()
		}
		return m, nil
	case appContextReady:
		if m.screen != "magpie-context-loading" {
			return m, nil
		}
		m.screen = "magpie"
		m.contextInstance = msg.id
		if msg.err != nil {
			m.screen = "magpie-context"
			m.notice = msg.err.Error() + ". Enter to list instances; Esc returns."
			return m, nil
		}
		return m, m.loadInstances()
	case appRefreshTick:
		if m.refreshContext != nil && m.refreshContext.Err() != nil {
			return m, nil
		}
		next, cmd := m.requestRefresh()
		n := next.(harborModel)
		n.pollScheduled = true
		return n, tea.Batch(cmd, n.refreshTimer())
	case appContentLoaded:
		m.contentLoading = false
		m.contentSnapshot = msg.snapshot.forViews(m.sessions).reuseEqual(m.contentSnapshot)
		if m.contentQueued {
			cmd := m.beginSessionContentLoad()
			return m, cmd
		}
		return m, nil
	case appLoaded:
		if msg.generation != m.listGeneration {
			return m, nil
		}
		if msg.profiles != nil {
			m.profiles = msg.profiles
		}
		if m.activeProfile == nil && msg.initialProfile != nil {
			m.activeProfile = msg.initialProfile
		}
		var accounts tea.Cmd
		if m.screen == "accounts" {
			if m.accountProfile == nil && m.activeProfile != nil && m.activeProfile.Client == "codex" {
				m.accountProfile = m.activeProfile
				accounts = m.beginAccountInspect()
			} else {
				if m.agyAccount == nil {
					accounts = m.beginAGYAccountInspect()
				}
				accounts = tea.Batch(accounts, m.syncClaudeAccountBinding())
			}
		}
		var extensions tea.Cmd
		if m.screen == "extensions" && !m.ext.initialized {
			m.ensureExtensionsScope()
			extensions = m.beginExtensionsInspect()
		}
		m.refreshing = false
		var content tea.Cmd
		previousDiscovery := m.discoveryNotice
		m.discoveryNotice = ""
		if msg.err != nil {
			m.discoveryNotice = msg.err.Error()
			m.detachStructureViews()
			for i := range m.sessions {
				v := &m.sessions[i]
				v.Running = false
				v.Status = "Unknown"
				v.Runtime.Activity = "unknown"
				v.Runtime.Presence = "stale"
				v.DiscoveryWarning = msg.err.Error()
			}
		} else {
			m.ownStructureViews(msg.sessions)
			m.contentSnapshot = m.contentSnapshot.forViews(m.sessions)
			content = m.beginSessionContentLoad()
			for _, s := range msg.sessions {
				if s.DiscoveryWarning != "" {
					m.discoveryNotice = s.DiscoveryWarning
					break
				}
			}
			m.cursor = min(m.cursor, max(0, len(m.visibleRows())-1))
		}
		if !m.showingStopAndRemoveError() {
			if m.discoveryNotice != "" {
				m.notice = m.discoveryNotice
			} else if m.notice == previousDiscovery {
				m.notice = ""
			}
		}
		var newSession tea.Cmd
		if m.newOnOpen {
			m.newOnOpen = false
			if m.screen == "new-project-loading" {
				newSession = m.prepareNewSession()
			}
		}
		if !m.pollScheduled {
			m.pollScheduled = true
			return m, tea.Batch(m.refreshTimer(), accounts, extensions, newSession, content)
		}
		return m, tea.Batch(accounts, extensions, newSession, content)
	case appSessionInspected:
		if m.refreshContext.Err() != nil || m.screen != "busy" || m.reviewed.ID != msg.expected.ID {
			return m, nil
		}
		return m.finishEnterInspection(msg)
	case appReviewedResult:
		if m.screen != "busy" || msg.generation != m.generation || msg.target != m.reviewed.ID {
			return m, nil
		}
		var err error
		switch v := msg.result.(type) {
		case appOpened:
			err = v.err
		case appResult:
			err = v.err
		}
		if err != nil && m.action != stopAndRemoveAction {
			m.screen = "confirm"
			var recoveryErr *recoveryOpenError
			if errors.As(err, &recoveryErr) {
				m.reviewed = recoveryErr.approval.Session
				m.reviewedObservation = recoveryErr.approval.Observation
			}
			if m.action == "query-resume" && len(m.recoveryCandidates) > 0 {
				if errors.Is(err, errRecoveryStale) {
					m.recoveryBlocked = err.Error()
				} else {
					m.recoveryRetry = true
				}
				m.scroll = 0
			}
			m.notice = err.Error()
			m.reviewOpenedAt = time.Now()
			return m, nil
		}
		return m.update(msg.result)
	case appResult:
		savedStopNextID := m.stopRemoveNextID
		m.stopRemoveNextID = ""
		m.screen = "sessions"
		m.notice = "Action completed"
		if msg.err != nil {
			m.notice = msg.err.Error()
			if !errors.Is(msg.err, errSessionLabelsPending) {
				m.screen = "error"
			}
		} else if m.action == "remove" || m.action == stopAndRemoveAction {
			if m.action == stopAndRemoveAction {
				m.notice = "Stopped and removed " + m.reviewed.Name + "."
			}
			fallbackID := m.neighborRowIDAfterRemoval(m.reviewed.ID)
			for i := range m.sessions {
				if m.sessions[i].ID == m.reviewed.ID {
					m.detachStructureViews()
					m.sessions = append(m.sessions[:i], m.sessions[i+1:]...)
					break
				}
			}
			nextID := fallbackID
			if m.action == stopAndRemoveAction && m.hasVisibleRowID(savedStopNextID) {
				nextID = savedStopNextID
			}
			m.selectionMissing = false
			m.focusSessionRowID(nextID)
		}
		return m.forceRefresh()
	case appNewInstances:
		if msg.generation != m.generation || m.screen != "new-instance-loading" {
			return m, nil
		}
		if msg.err != nil {
			m.notice = msg.err.Error()
			m.screen = "new-connection"
			if m.formActive {
				m.draft = m.formSaved
				m.screen = "new-form"
			}
			return m, nil
		}
		m.newInstances = msg.instances
		m.instanceFilter = ""
		m.instanceCursor = 0
		preferred := m.environment.DefaultInstance
		if m.formActive && m.draft.Instance != "" {
			preferred = m.draft.Instance
		}
		for i, r := range m.newInstances {
			if r.ID == preferred {
				m.instanceCursor = i
				break
			}
		}
		if m.formActive && !msg.chooseInstance && len(m.newInstances) > 0 {
			candidate := m.newInstances[m.instanceCursor]
			if (m.selectedClient() == claudeClient || candidate.Health == instanceVerified) && (candidate.ID == preferred || preferred == "" && len(m.newInstances) == 1) {
				cmd := m.formCatalog(candidate.ID)
				return m, cmd
			}
		}
		m.screen = "new-instance"
		return m, nil
	case appCatalog:
		if m.screen == claudeModelScreen && msg.generation == m.generation && msg.instance == m.claudeEditor.session.InstanceID {
			m.notice = ""
			if msg.err != nil {
				m.notice = msg.err.Error()
			} else {
				m.models = msg.models
				for i, model := range m.filteredModels() {
					if model.ID == m.claudeEditor.session.MagpieModel {
						m.catalogCursor = i
						break
					}
				}
			}
			return m, nil
		}
		if msg.generation != m.generation || msg.instance != m.draft.Instance || m.screen != "new-catalog-loading" {
			return m, nil
		}
		if m.selectedClient() == claudeClient {
			for i := range m.newInstances {
				if m.newInstances[i].ID == msg.instance {
					m.newInstances[i].Health = instanceVerified
					if msg.err != nil {
						m.newInstances[i].Health = "blocked"
					}
					break
				}
			}
		}
		if msg.err != nil {
			m.notice = msg.err.Error()
			if m.formActive {
				m.draft = m.formSaved
				if len(m.newInstances) == 0 {
					cmd := m.formInstances(true)
					return m, cmd
				}
				m.screen = "new-instance"
				return m, nil
			}
			m.screen = "new-instance"
			return m, nil
		}
		m.models, m.modelsInstance = msg.models, msg.instance
		m.catalogCursor = 0
		m.catalogFilter = ""
		m.catalogEfforts = nil
		m.screen = "new-catalog"
		if m.formActive {
			for i, model := range m.filteredModels() {
				if model.ID == m.draft.Model {
					m.catalogCursor = i
					break
				}
			}
			m.uiFocus = "selector-search"
			m.input.SetValue("")
			cmd := m.input.Focus()
			return m, cmd
		}
		return m, nil
	case appPreviousPane:
		if m.screen != "busy" {
			return m, nil
		}
		if msg.err != nil {
			m.screen = "error"
			m.notice = msg.err.Error()
			return m, nil
		}
		m.previousPane = msg.pane
		m.reviewed = msg.pane.Session
		m.action = "close-previous"
		m.scroll = 0
		m.screen = "confirm"
		return m, nil
	case appOpened:
		if msg.err == nil {
			if m.cancelRefresh != nil {
				m.cancelRefresh()
			}
			m.cancelRemoteTasks()
			return m, tea.Quit
		}
		m.notice = msg.err.Error()
		m.screen = "error"
		return m.requestRefresh()
	case appInstances:
		if msg.generation != m.generation || m.screen != "magpie" {
			return m, nil
		}
		if msg.err != nil {
			m.notice = msg.err.Error()
		} else {
			m.reports = msg.reports
			if m.contextInstance != "" {
				id := m.contextInstance
				m.contextInstance = ""
				found := false
				for i, r := range m.reports {
					if r.ID == id {
						m.instanceCursor = i
						found = true
						break
					}
				}
				if !found {
					m.notice = "Session instance " + id + " is no longer registered. Enter to choose another instance for management; Esc returns. The session connection stays unchanged."
					m.screen = "magpie-context"
					return m, nil
				}
			}
			m.instanceCursor = min(m.instanceCursor, max(0, len(m.instanceRows())-1))
		}
		m.screen = "magpie"
		return m, nil
	case appMagpieDone:
		m.screen = "magpie"
		m.generation++
		if msg.err != nil {
			m.notice = msg.err.Error()
		} else {
			m.notice = "Magpie action completed"
		}
		return m, m.loadInstances()
	case appNewReady:
		if msg.generation != m.generation || m.screen != "new-project-loading" {
			return m, nil
		}
		if msg.err != nil {
			m.notice = msg.err.Error()
			m.screen = "sessions"
			return m, nil
		}
		m.environment = msg.environment
		if len(msg.profiles) > 0 {
			m.profiles = msg.profiles
		}
		if m.activeProfile == nil {
			m.activeProfile = msg.environment.Profile
		}
		connection := msg.environment.LastConnection
		if msg.environment.Profile != nil {
			if choice := m.creationConnections[*msg.environment.Profile]; choice != "" {
				connection = choice
			}
		}
		if connection != "magpie" {
			connection = "local"
		}
		m.formCodexProfile = nil
		if msg.environment.Profile != nil && msg.environment.Profile.Client == "codex" {
			b := *msg.environment.Profile
			m.formCodexProfile = &b
		}
		m.draft = sessionDraft{
			Profile: msg.environment.Profile, Connection: connection, Directory: msg.environment.Directory,
			Instance: msg.environment.LastMagpieInstance, Model: msg.environment.LastMagpieModel,
			CodexOptions: msg.environment.CodexOptions.saved(),
		}
		if msg.draftProfile != nil {
			m.draft.Profile = msg.draftProfile
		}
		if msg.environment.Profile != nil && msg.environment.Profile.Client == agyClient {
			m.draft.Client = agyClient
			m.draft.Connection = "local"
			m.draft.Instance, m.draft.Model = "", ""
			m.draft.CodexOptions = nil
			m.draft.AGYOptions = msg.environment.AGYOptions.saved()
		}
		if m.draft.Profile != nil && m.draft.Profile.Client == claudeClient {
			m.draft.Client, m.draft.Connection = claudeClient, "local"
			m.draft.Instance, m.draft.Model, m.draft.CodexOptions = "", "", nil
			m.draft.AGYOptions = nil
		}
		m.workbenchMagpieGen++
		m.workbenchMagpieBusy = false
		m.models, m.modelsInstance = msg.models, m.draft.Instance
		m.newInstances = nil
		m.formActive = true
		m.formFocus = 0
		m.formPane = "left"
		m.formNameEditing = false
		m.formDrawerMode = ""
		m.formInitialDraft = m.draft
		m.formDiscardConfirm = false
		m.formOptionsField = 0
		m.formClientsShowMissing = false
		m.creating = false
		m.screen = "new-form"
		m.input.SetValue("")
		m.input.Blur()
		var cmds []tea.Cmd
		if dirCmd := m.ensureWorkbenchPicker(); dirCmd != nil {
			cmds = append(cmds, dirCmd)
		}
		if m.selectedClient() == agyClient {
			if agyCmd := m.prefetchAGYModels(false); agyCmd != nil {
				cmds = append(cmds, agyCmd)
			}
		} else if m.newSessionUsesMagpie() && (len(m.newInstances) == 0 || (m.draft.Instance != "" && len(m.models) == 0)) {
			if mgCmd := m.prefetchWorkbenchMagpie(); mgCmd != nil {
				cmds = append(cmds, mgCmd)
			}
		}
		return m, tea.Batch(cmds...)
	case appFormRejected:
		if !m.formActive || !m.creating || msg.generation != m.generation || m.screen != "busy" {
			return m, nil
		}
		m.creating = false
		m.formFocus = msg.focus
		m.ensureValidFormFocus()
		m.screen = msg.page
		m.notice = ""
		if msg.err != nil {
			m.draft.RecoveryChoice = ""
			m.notice = msg.err.Error()
		}
		return m, nil
	case appPreparedDraft:
		if !m.formActive || !m.creating || msg.generation != m.generation || m.screen != "busy" {
			return m, nil
		}
		m.draft = msg.draft
		return m.update(appFormCreated{msg.generation, msg.result})
	case appFormCreated:
		if !m.formActive || !m.creating || msg.generation != m.generation || m.screen != "busy" {
			return m, nil
		}
		return m.update(msg.result)
	case appCreated:
		if m.formActive {
			if !m.creating || m.screen != "busy" {
				return m, nil
			}
			m.creating = false
			if errors.Is(msg.err, errRecoveryChoice) {
				m.screen = "new-recovery"
				m.uiFocus = "recovery:esc"
				m.scroll = 0
				return m, nil
			}
			if msg.err != nil {
				m.draft.RecoveryChoice = ""
				m.screen = "new-form"
				m.formFocus = 0
				m.notice = msg.err.Error()
				return m, nil
			}
		}
		if msg.err != nil {
			m.notice = msg.err.Error()
			m.screen = "sessions"
			return m.requestRefresh()
		}
		m.reviewed = msg.record
		return m, func() tea.Msg {
			return appOpened{m.service.Open(sessionApproval{Session: msg.record, Confirmed: true})}
		}
	case appClaudeGatewayChecked:
		if s, ok := m.selected(); m.screen == "detail" && ok && sameSession(s.session, msg.session) {
			m.routeSessionID, m.route = s.ID, observedRoute{}
			if msg.err != nil {
				m.route.Reason = msg.err.Error()
			}
		}
		return m, nil
	case appRoute:
		s, ok := m.selected()
		if ok && s.ID == msg.id {
			m.routeSessionID = msg.id
			m.route = msg.route
			m.codexWindow = msg.window
			if msg.err != nil {
				m.route = observedRoute{Reason: msg.err.Error()}
			}
		}
		return m, nil
	case tea.PasteMsg:
		switch m.screen {
		case "new-project", "new-name", "new-catalog-filter":
			return m.updateNew(msg)
		case "new-instance-filter":
			var cmd tea.Cmd
			m.input, cmd = m.input.Update(msg)
			return m, cmd
		}
	case tea.KeyPressMsg:
		key := msg.String()
		if key == "ctrl+c" {
			return m.closePopup()
		}
		if m.screen == "busy" || m.screen == "magpie-busy" || m.screen == "accounts-busy" {
			return m, nil
		}
		if (m.screen == "accounts" || m.screen == "accounts-result") && key != "?" {
			return m.updateAccounts(key)
		}
		if key == "ctrl+g" {
			if m.releaseNotice != nil && (m.notice == "" || m.notice == m.releaseNotice.details(version)) {
				m.releaseNotice = nil
			}
			m.notice = ""
			m.noticeID++
			if m.screen == "error" {
				m.screen = m.errorReturn
				if m.screen == "" {
					m.screen = "sessions"
				}
				m.scroll = 0
			}
			return m, nil
		}
		if !m.editingText() && key == "!" && m.screen == "sessions" && m.notice == "" && m.releaseNotice != nil {
			m.notice = m.releaseNotice.details(version)
		}
		if !m.editingText() && key == "!" && m.notice != "" && m.screen != "error" {
			m.errorReturn = m.screen
			m.screen = "error"
			m.scroll = 0
			return m, nil
		}
		if m.screen == "error" || m.screen == "detail" || m.screen == "magpie-detail" || m.screen == "new-instance-detail" {
			if key == "esc" {
				switch m.screen {
				case "error":
					m.screen = m.errorReturn
					if m.screen == "" {
						m.screen = "sessions"
					}
				case "magpie-detail":
					m.screen = "magpie"
				case "new-instance-detail":
					m.screen = "new-instance"
				default:
					m.screen = "sessions"
				}
				m.scroll = 0
				return m, nil
			}
			if m.screen == "error" && key == "r" {
				m.screen = m.errorReturn
				m.notice = ""
				if strings.HasPrefix(m.screen, "magpie") {
					m.screen = "magpie"
					m.generation++
					return m, m.loadInstances()
				}
				m.screen = "sessions"
				return m.requestRefresh()
			}
			if m.screen == "error" && key == "s" && m.errorReturn == "magpie" && m.noticeCanStart {
				m.screen = "magpie"
				return m.updateMagpie(uiKey("s"))
			}
			if key == "j" || key == "down" {
				m.scroll = min(m.scroll+1, m.scrollLimit())
				return m, nil
			}
			if key == "k" || key == "up" {
				m.scroll = max(0, min(m.scroll, m.scrollLimit())-1)
				return m, nil
			}
			if key != "?" && key != "q" {
				return m, nil
			}
		}
		if m.screen == "help" {
			if key == "down" || key == "j" {
				m.scroll = min(m.scroll+1, m.scrollLimit())
				return m, nil
			}
			if key == "up" || key == "k" {
				m.scroll = max(0, min(m.scroll, m.scrollLimit())-1)
				return m, nil
			}
			if key == "esc" || key == "?" {
				m.screen = m.previous
				m.scroll = m.secondaryHelpScroll
				m.uiFocus = m.secondaryHelpFocus
			}
			if key == "q" {
				if m.cancelRefresh != nil {
					m.cancelRefresh()
				}
				m.cancelRemoteTasks()
				return m, tea.Quit
			}
			return m, nil
		}
		if m.formActive && (key != "?" || m.screen == "new-name" || m.screen == "new-agy-model-custom") && (m.screen == "new-form" || m.screen == "new-name" || m.screen == "new-cli" || m.screen == "new-agy-model" || m.screen == "new-agy-model-custom" || m.screen == "new-connection" || m.screen == "new-notice") {
			return m.updateNew(msg)
		}
		if m.screen == "new-directory" {
			return m.updateDirectory(msg)
		}
		if key == "?" {
			m.secondaryHelpScroll = m.scroll
			m.secondaryHelpFocus = m.uiFocus
			m.scroll = 0
			m.previous = m.screen
			m.screen = "help"
			return m, nil
		}
		if key == "q" && m.screen != "magpie-bind" && m.screen != "magpie-filter" && (!strings.HasPrefix(m.screen, "new-") || (m.screen != "new-project" && m.screen != "new-name" && m.screen != "new-agy-model-custom" && m.screen != "new-instance-filter" && m.screen != "new-catalog-filter")) && m.uiFocus != "new-agy-model-search" && m.screen != "filter" && m.screen != "rename" && m.screen != "delete-history" {
			if m.cancelRefresh != nil {
				m.cancelRefresh()
			}
			m.cancelRemoteTasks()
			return m, tea.Quit
		}
		if m.screen == "magpie-confirm" || m.screen == "confirm" || m.screen == "new-review" || m.screen == "new-notice" {
			if key == "down" || key == "j" {
				m.scroll = min(m.scroll+1, m.scrollLimit())
				return m, nil
			}
			if key == "up" || key == "k" {
				m.scroll = max(0, min(m.scroll, m.scrollLimit())-1)
				return m, nil
			}
		}
		if m.screen == "magpie-filter" || m.screen == "new-instance-filter" {
			if key == "esc" || key == "enter" {
				if key == "enter" {
					m.instanceFilter = m.input.Value()
					m.instanceCursor = 0
				}
				if m.screen == "magpie-filter" {
					m.screen = "magpie"
				} else {
					m.screen = "new-instance"
				}
				return m, nil
			}
			var cmd tea.Cmd
			m.input, cmd = m.input.Update(msg)
			return m, cmd
		}
		if m.screen == "magpie" || m.screen == "new-instance" {
			if key == "/" {
				m.screen += "-filter"
				m.input.SetValue(m.instanceFilter)
				m.input.Focus()
				return m, nil
			}
			if key == "i" && len(m.instanceRows()) > 0 {
				m.screen += "-detail"
				m.scroll = 0
				return m, nil
			}
		}
		if strings.HasPrefix(m.screen, "magpie") {
			return m.updateMagpie(msg)
		}
		if strings.HasPrefix(m.screen, "new-") {
			return m.updateNew(msg)
		}
		if m.screen == "delete-history" {
			if key == "esc" || key == "enter" {
				m.screen = "sessions"
			}
			return m, nil
		}
		if m.screen == "filter" || m.screen == "rename" {
			if key == "esc" {
				m.screen = "sessions"
				return m, nil
			}
			if key == "enter" {
				if m.screen == "filter" {
					m.filter = m.input.Value()
					m.cursor = 0
					m.screen = "sessions"
					return m, nil
				}
				name := m.input.Value()
				reviewed := sessionView{session: m.reviewed}
				if m.reviewedObservation != nil {
					reviewed.Runtime = *m.reviewedObservation
				}
				return m, func() tea.Msg { return appResult{m.service.RenameObserved(reviewed, name)} }
			}
			var cmd tea.Cmd
			m.input, cmd = m.input.Update(msg)
			return m, cmd
		}
		if key == "q" {
			if m.cancelRefresh != nil {
				m.cancelRefresh()
			}
			m.cancelRemoteTasks()
			return m, tea.Quit
		}
		if key == "esc" {
			if m.screen == "sessions" && m.archivedView {
				m.archivedView = false
				m.archivedFilter = ""
				m.selectionMissing = false
				m.mouseListScreen = ""
				m.restoreSearchSelection(m.sessionsReturnID)
				m.notice = ""
				return m, nil
			}
			m.screen = "sessions"
			if m.isEnterRecovery() || m.action == stopAndRemoveAction {
				m.restoreSearchSelection(m.reviewed.ID)
			}
			m.notice = ""
			return m, nil
		}
		if m.screen == "confirm" {
			if m.isEnterRecovery() {
				switch key {
				case "r":
					if m.recoveryBlocked != "" {
						return m.inspectEnter(sessionView{session: m.reviewed}, true)
					}
				case "o":
					if m.recoveryBlocked != "" && m.previousPane.PaneID != "" {
						pane := m.previousPane
						return m, func() tea.Msg { return appOpened{m.service.ViewPreviousPane(pane)} }
					}
				case "enter":
					if m.recoveryBlocked != "" || m.recoveryCursor < 0 || m.recoveryCursor >= len(m.recoveryCandidates) {
						return m, nil
					}
				}
			}
			if (m.action == "query-resume" || m.action == "resume") && m.reviewed.Mode == "magpie" && m.reviewed.CLI == "codex" && m.selectionReviewErr != nil && key == "b" {
				if !errors.Is(m.selectionReviewErr, errCodexProfileMissing) {
					m.notice = "Session profile is unavailable or conflicts; resolve it before recovery."
					return m, nil
				}
				id, err := codexReference(m.selectedRecoveryTarget())
				if err != nil {
					m.notice = err.Error()
					return m, nil
				}
				m.reviewedSelection = &codexSelection{ThreadID: id, Model: m.reviewed.MagpieModel, Fallback: true}
				m.selectionFallback = true
				return m, nil
			}
			if m.action == "review-reference" && key == "a" {
				m.referenceAccepted = true
				return m, nil
			}
			if m.action == "review-reference" && key == "enter" && !m.referenceAccepted {
				m.notice = "Press a to explicitly accept the saved identity review, or Esc to cancel."
				return m, nil
			}
			if (m.action == "query-resume" || m.action == "resume") && key == "enter" && m.reviewed.Mode == "magpie" && m.reviewed.CLI == "codex" && !joinedCodex(m.reviewed) && m.reviewedSelection == nil {
				m.notice = "Session model unavailable; review the uncertainty and choose the recorded model explicitly, or cancel."
				return m, nil
			}
			if key != "enter" {
				return m, nil
			}
			if !m.isEnterRecovery() && (m.action == "query-resume" || m.action == "resume") && m.reviewed.Conversation == nil {
				m.notice = missingConversationRecovery
				return m, nil
			}
			a := sessionApproval{Session: m.reviewed, MagpieSelection: m.reviewedSelection, Observation: m.reviewedObservation, Confirmed: true, DevelopmentQuery: m.action == "query-resume", QueryUncertaintyAccepted: m.action == "query-resume", SavedReferenceAccepted: m.action == "query-resume"}
			if m.isEnterRecovery() {
				a.Recovery = &recoveryApproval{Target: m.recoveryCandidates[m.recoveryCursor].Reference, Shell: m.previousPane, Fingerprint: m.recoveryFingerprint}
				a.SavedReferenceAccepted = false
			}
			action := m.action
			m.generation++
			generation := m.generation
			target := m.reviewed.ID
			m.screen = "busy"
			if action == stopAndRemoveAction {
				m.scroll = 0
			}
			return m, func() tea.Msg {
				var e error
				switch action {
				case "stop":
					e = m.service.Stop(a)
				case "remove":
					e = m.service.Remove(a)
				case stopAndRemoveAction:
					e = m.service.StopAndRemove(a)
				case "close-previous":
					e = m.service.ClosePreviousPane(m.previousPane)
				case "review-reference":
					ref, err := savedReferenceForReview(a.Session)
					if err != nil {
						e = err
					} else {
						_, e = m.service.Reassociate(a, ref, "Explicitly reviewed the saved conversation reference and connection in Harbor")
					}
				case "resume", "start", "query-resume":
					e = m.service.Open(a)
				}
				if action == "resume" || action == "start" || action == "query-resume" {
					return appReviewedResult{generation, target, appOpened{e}}
				}
				return appReviewedResult{generation, target, appResult{e}}
			}
		}
		if m.screen == "busy" {
			return m, nil
		}
		switch key {
		case "j", "down":
			m.moveSessionCursor(1)
		case "k", "up":
			m.moveSessionCursor(-1)
		case "/":
			m.screen = "filter"
			m.input.SetValue(m.searchQuery())
			m.input.Focus()
		case ",":
			if m.archivedView {
				return m, nil
			}
			settings := newSettingsModel()
			settings.width = m.width
			settings.height = m.height
			m.settings = &settings
			return m, nil
		case "m":
			if m.archivedView {
				return m, nil
			}
			m.contextInstance = ""
			if s, ok := m.selected(); ok && s.Mode == "magpie" {
				m.contextInstance = s.InstanceID
			}
			m.generation++
			m.instanceFilter = ""
			m.instanceCursor = 0
			m.screen = "magpie"
			return m, m.loadInstances()
		case "p":
			if m.archivedView {
				return m, nil
			}
			m.screen = "profile-list"
			m.notice = ""
			return m, m.loadProfiles()
		case "a":
			if m.archivedView {
				return m, nil
			}
			m.screen = "accounts"
			m.accountRow = ""
			m.scroll = 0
			if m.activeProfile != nil && m.activeProfile.Client == "codex" {
				b := *m.activeProfile
				m.accountProfile = &b
				m.accountSnapshot = nil
			}
			if m.formActive && m.draft.Profile != nil && m.draft.Profile.Client == "codex" {
				b := *m.draft.Profile
				m.accountProfile = &b
				m.accountSnapshot = nil
			}
			m.accountSessionID = ""
			if !m.formActive && m.accountProfile != nil {
				if selected, ok := m.selected(); ok && selected.CLI == "codex" && sameProfileBinding(selected.Profile, m.accountProfile) {
					m.accountSessionID = selected.ID
				}
			}
			cmd := m.beginAccountInspect()
			if m.accountProfile == nil {
				m.reconcileAccountRow()
			}
			return m, cmd
		case "n":
			if m.archivedView {
				return m, nil
			}
			cmd := m.prepareNewSession()
			return m, cmd
		case "r":
			return m.requestRefresh()
		case "enter", "s", "x", "e", "O", "i", "c", "d", "v":
			if key == "enter" {
				row, ok := m.selectedRow()
				if !ok {
					return m, nil
				}
				if row.Kind == sessionRowToggle {
					m.toggleSessionGroup(row.GroupID)
					return m, nil
				}
				if m.archivedView {
					key = "i"
				}
			}
			if m.archivedView && key != "i" && key != "x" {
				return m, nil
			}
			s, ok := m.selected()
			if !ok {
				if key == "c" && !m.archivedView && len(m.visibleRows()) == 0 && !m.selectionMissing {
					m.cliReturn = "sessions"
					m.screen = "cli-clients"
					m.scroll = 0
					m.notice = ""
					return m, m.beginCLIInspect()
				}
				return m, nil
			}
			if s.External && key != "enter" && key != "i" {
				m.notice = "External / unmanaged agent: manage it in its terminal. Harbor has no recorded connection intent."
				return m, nil
			}
			if s.External && key == "i" {
				m.screen = "detail"
				return m, nil
			}
			switch key {
			case "v":
				if s.DiscoveryWarning != "" {
					m.notice = s.DiscoveryWarning
					return m, nil
				}
				if s.Runtime.Presence == "observed" || s.Running || processGroupActive(s.ProcessGroup) || sessionLaunchPending(s.session) {
					m.notice = "Stop the live session or wait for launch before reviewing its saved identity."
					return m, nil
				}
				if _, err := savedReferenceForReview(s.session); err != nil {
					m.notice = err.Error()
					return m, nil
				}
				m.reviewed = s.session
				m.reviewedAGYStatus = s.AGYStatus
				observation := s.Runtime
				m.reviewedObservation = &observation
				m.nativeReview = ""
				var summary string
				n, c, _ := m.serviceTask(func() error {
					if s.Mode == "local" && s.CLI == "codex" {
						summary = m.sessionNativeSummary(s.session)
					}
					return nil
				}, func(n *harborModel, err error) tea.Cmd {
					n.nativeReview = summary
					n.action, n.screen = "review-reference", "confirm"
					n.referenceAccepted, n.scroll, n.notice = false, 0, ""
					n.uiFocus = "review:esc"
					n.reviewOpenedAt = time.Now()
					return nil
				})
				return n, c
			case "d":
				m.reviewed = s.session
				m.reviewedAGYStatus = s.AGYStatus
				observation := s.Runtime
				m.reviewedObservation = &observation
				m.screen = "delete-history"
				m.scroll = 0
				m.notice = ""
				m.input.SetValue("")
				m.input.Focus()
				return m, nil
			case "c":
				m.screen = "busy"
				return m, func() tea.Msg { pane, err := m.service.PreviousPane(s.session); return appPreviousPane{pane, err} }
			case "i":
				m.screen = "detail"
				if claudeMagpieSession(s.session) {
					m.routeSessionID = ""
					return m, m.checkClaudeDetailsGateway(s)
				}
				return m, func() tea.Msg {
					route, err := m.service.ObservedRoute(s.ID)
					var window codexWindowObservation
					if reader, ok := m.service.(interface {
						ObservedCodexWindow(session) codexWindowObservation
					}); ok && !s.External {
						window = reader.ObservedCodexWindow(s.session)
					}
					return appRoute{s.ID, route, err, window}
				}
			case "L":
				if canEditClaudeOptions(s) {
					m.openClaudeOptions(&s, "sessions")
					return m, nil
				}
			case "O":
				if canOpenSessionOptions(s) {
					cmd := m.openSessionOptions(s, "sessions")
					return m, cmd
				}
			case "e":
				m.reviewed = s.session
				m.reviewedAGYStatus = s.AGYStatus
				observation := s.Runtime
				m.reviewedObservation = &observation
				m.screen = "rename"
				m.input.SetValue(s.Name)
				m.input.CursorEnd()
				m.input.Focus()
			case "s", "x":
				m.reviewed = s.session
				m.reviewedAGYStatus = s.AGYStatus
				observation := s.Runtime
				m.reviewedObservation = &observation
				m.action = "stop"
				m.stopRemoveNextID = ""
				if key == "x" {
					m.action = "remove"
					if !s.Archived && (s.Running || s.Runtime.Presence == "observed") {
						m.action = stopAndRemoveAction
						m.stopRemoveNextID = m.neighborRowIDAfterRemoval(s.ID)
					}
				}
				m.scroll = 0
				m.screen = "confirm"
			case "enter":
				return m.inspectEnter(s, false)

			}
		}
	}
	return m, nil
}
func newHarborPopupModel(service applicationService, newSession bool) harborModel {
	m := newHarborModel(service)
	m.enableSessionsHome()
	if newSession {
		m.newOnOpen = true
		m.screen = "new-project-loading"
	} else {
		m.screen, m.refreshing = firstRunOpeningScreen, false
		m.firstRun = &firstRunUIState{}
		if pane, socket := os.Getenv("HERDR_ACTIVE_PANE_ID"), os.Getenv("HERDR_SOCKET_PATH"); pane != "" && socket != "" {
			m.popupOrigin = sessionPopupOrigin{pane: pane, socket: socket, identity: socketIdentity(socket)}
		}
	}
	return m
}

func runHarborApp(newSession bool) error {
	service := appService
	if harbor, ok := service.(harborService); ok {
		service = workspaceAppService{harbor}
	}
	m := newHarborPopupModel(service, newSession)
	m.releaseNoticeCheck = checkPopupReleaseNotice(m.refreshContext, version)
	defer m.cancelRefresh()
	prog, closeCoalescer := newCoalescedTeaProgram(m)
	defer closeCoalescer()
	_, err := prog.Run()
	return err
}

func runMagpieApp() error {
	m := newMagpieModel(appService)
	defer m.cancelRefresh()
	prog, closeCoalescer := newCoalescedTeaProgram(m)
	defer closeCoalescer()
	_, err := prog.Run()
	return err
}
