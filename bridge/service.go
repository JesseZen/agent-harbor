package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
)

type sessionView struct {
	Runtime          runtimeObservation   `json:"runtime"`
	Health           string               `json:"health"`
	External         bool                 `json:"external,omitempty"`
	DiscoveryWarning string               `json:"discovery_warning,omitempty"`
	AGYStatus        *agyStatusSnapshot   `json:"agy_status,omitempty"`
	CodexStatus      *codexStatusSnapshot `json:"codex_status,omitempty"`
	session
	Running         bool   `json:"running"`
	WriterLockCheck string `json:"writer_lock_check"`
	Status          string `json:"status"`
	Reason          string `json:"reason,omitempty"`
}
type sessionDraft struct {
	Directory, Name, Connection, Instance, Model, Client string
	Profile                                              *profileBinding
	RecoveryChoice                                       string
	CodexConnection                                      string
	CodexOptions                                         *codexOptions
	AGYOptions                                           *agyOptions
	ClaudeOptions                                        *claudeOptions
	ResponsesFormat                                      responsesFormat
	ResponsesLiteModel                                   string
	ParentID                                             string
	Role                                                 string
	Standalone                                           bool
	InheritParent                                        bool
}
type sessionApproval struct {
	Recovery                 *recoveryApproval
	Observation              *runtimeObservation
	Session                  session
	MagpieSelection          *codexSelection
	DevelopmentQuery         bool
	QueryUncertaintyAccepted bool
	SavedReferenceAccepted   bool
	KeepSavedShortcut        bool
	AcceptObservedConflict   bool
	Confirmed                bool
	OverrideReason           string
	claudeGatewayKey         string
}
type observedRoute struct {
	Observed  bool   `json:"observed"`
	Main      any    `json:"main,omitempty"`
	Auxiliary []any  `json:"auxiliary,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

type firstRunService interface {
	FirstRunStatus() (firstRunStatus, error)
	CompleteFirstRunFresh() error
	MarkFirstRunReceiptSeen() error
	BackupSnapshots(context.Context, backupListOptions) ([]backupSnapshot, error)
	PreviewFreshRestore(freshRestoreRequest) (freshRestorePreview, error)
	StartFreshRestore(freshRestoreRequest) (freshRestoreJobStatus, error)
	FreshRestoreStatus() (freshRestoreJobStatus, error)
}

// The CLI and Harbor app share this boundary. Approval carries the exact record
// reviewed by the user; changes invalidate it at the atomic launch boundary.
type applicationService interface {
	firstRunService
	EnsureProfiles() (profile, error)
	EnsureClaudeProfileBinding() (profileBinding, error)
	EnsureProfileClaudeBinding(string) (profileBinding, error)
	InspectClaudeAccount(context.Context, profileBinding) (claudeAccountStatus, error)
	SelectProfile(profileBinding) error
	SetProfileDefaultInstance(profileBinding, string) error
	RememberMagpieSelection(profileBinding, string, string) error
	ReviewSessionProfile(sessionApproval, profileBinding) error
	ProfileEnvironment(profileBinding) (appEnvironment, error)
	ProfileCatalog(profileBinding, string) ([]catalogModel, error)
	Profiles() ([]profile, error)
	CreateProfile(profileCreateRequest) (profile, error)
	RenameProfile(profileBinding, string) error
	ResolveProfileClient(profileClientRequest) (profileClientEnvironment, error)
	ProfileSessions(profileClientRequest) ([]session, error)
	WithProfileClient(context.Context, profileClientRequest, profileClientOperation, func(profileClientScope) error) error
	ValidateProfileResult(profileBinding, profileBinding) error
	Reassociate(sessionApproval, herdrIdentity, string) (session, error)
	PreviousPane(session) (previousPane, error)
	ViewPreviousPane(previousPane) error
	ClosePreviousPane(previousPane) error
	RecoveryMetadata(session) (map[string]string, string, error)
	ClaudeRecoveryConnectionChanged(session) (bool, error)
	ManagementContext() (string, error)
	AuxiliaryAcknowledged(string) (bool, error)
	AcknowledgeAuxiliary(string) error
	InstanceReports() ([]instanceReport, error)
	Magpie(string, string) error
	Environment() (appEnvironment, error)
	NativeCodexConfig() string
	CodexSelection(context.Context, session) (codexSelection, error)
	CompleteDirectory(string) ([]string, error)
	ValidateDirectory(string) error
	Open(sessionApproval) error
	List() ([]sessionView, error)
	Get(string) (sessionView, error)
	GetContext(context.Context, string) (sessionView, error)
	Draft(sessionDraft) (sessionDraft, error)
	Create(sessionDraft) (session, error)
	Start(sessionApproval) error
	Resume(sessionApproval) error
	Stop(sessionApproval) error
	StopAndRemove(sessionApproval) error
	Rename(string, string) error
	Remove(sessionApproval) error
	SetPinned(sessionView, bool) error
	Archive(sessionView) error
	Unarchive(sessionView) error
	DeleteHistory(sessionApproval, string) error
	Focus(string) error
	FocusObserved(sessionView) error
	RenameObserved(sessionView, string) error
	ObservedRoute(string) (observedRoute, error)
	Instances() ([]magpieInstance, error)
	Catalog(string) ([]catalogModel, error)
	ClaudeMagpieCatalog(context.Context, *profileBinding, string) ([]catalogModel, error)
	Bind(string, string) error
	Verify(session, string, string) error
}

type harborService struct{}

var appService applicationService = harborService{}

func hasHarborBackend(service applicationService) bool {
	switch service.(type) {
	case harborService, workspaceAppService:
		return true
	default:
		return false
	}
}

func deriveSession(s session) sessionView {
	v := sessionView{session: s, WriterLockCheck: "not inspected; explicitly review external writer uncertainty"}
	if retiredCodexIdentity(s) {
		v.Reason = retiredCodexIdentityWarning
		return v
	}
	if s.CLI == claudeClient {
		profiles, _ := (harborService{}).Profiles()
		if _, legacy := legacyClaudeProfile(s, profiles); legacy {
			v.Reason = errClaudeProfileReview.Error()
			return v
		}
	}
	if s.Conversation == nil && (s.Started || s.CodexSessionID != "" || len(s.Reassociations) > 0) {
		if s.CodexSessionID == "" && s.RunToken != "" && processGroupActive(s.ProcessGroup) {
			v.Reason = "Conversation identity pending; approve the client identity hook if prompted."
		} else {
			v.Reason = missingConversationRecovery
		}
		return v
	}
	inspect := s
	inspect.ProcessGroup = 0
	kind := newConversation
	if s.Started {
		kind = resumeConversation
	}
	if s.Started && s.Mode == "magpie" && s.CLI == "codex" && !joinedCodex(s) {
		if selection, err := readCodexSelection(context.Background(), s); err == nil {
			inspect.MagpieModel = selection.Model
		}
	}
	if err := checkSession(inspect, kind, ""); err != nil {
		v.Reason = err.Error()
	}
	if v.Reason == "" && s.Started && s.Recovery != "ready" {
		v.Reason = "session identity and directory need verification"
	}
	return v
}

func (h harborService) List() ([]sessionView, error) { return h.list(context.Background(), false) }
func (h harborService) ListContext(ctx context.Context) ([]sessionView, error) {
	return h.list(ctx, true)
}
func (harborService) list(ctx context.Context, backgroundHealth bool) ([]sessionView, error) {
	all, err := listSavedSessions()
	if err != nil {
		return nil, err
	}
	views := make([]sessionView, 0, len(all))
	for _, s := range all {
		v := sessionView{session: s}
		if backgroundHealth {
			v = cachedSessionHealth(s)
		} else {
			v = deriveSession(s)
		}
		if !backgroundHealth {
			v.Health = "not_checked"
		}
		if s.CLI == agyClient && s.RunToken != "" {
			v.AGYStatus = loadSessionAGYStatus(s)
		} else if s.CLI == "codex" && s.RunToken != "" {
			v.CodexStatus = loadSessionCodexStatus(s)
		}
		if v.Reason != "" {
			v.Health = "needs_review"
		}
		views = append(views, v)
	}
	views, discoveryErr := mergeHerdrAgents(ctx, views)
	if discoveryErr != nil {
		if len(views) == 0 {
			return views, discoveryErr
		}
		for i := range views {
			views[i].DiscoveryWarning = discoveryErr.Error()
		}
	}
	return views, nil
}

type sessionListFilter struct {
	IncludeArchived bool
	RunningOnly     bool
	Health          string
	Client          string
	Directory       string
	ParentID        string
	Query           string
	Limit           int
}

func normalizeFilterDirectory(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return filepath.Clean(path)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return filepath.Clean(resolved)
	}
	return filepath.Clean(abs)
}

func listSavedSessions() ([]session, error) {
	root, err := bridgeHome()
	if err != nil {
		return nil, err
	}
	all, live, err := readLiveSessionList(root, true)
	if live || err != nil {
		return all, err
	}
	err = withSessions(func(records []session) ([]session, error) { all = records; return nil, nil })
	if err != nil {
		return nil, err
	}
	sort.SliceStable(all, func(i, j int) bool {
		a, b := all[i].CreatedAt, all[j].CreatedAt
		if all[i].LastActivityAt != nil {
			a = *all[i].LastActivityAt
		}
		if all[j].LastActivityAt != nil {
			b = *all[j].LastActivityAt
		}
		return a.After(b)
	})
	return all, nil
}

func (harborService) listFiltered(ctx context.Context, filter sessionListFilter) ([]sessionView, error) {
	all, err := listSavedSessions()
	if err != nil {
		return nil, err
	}
	stubs := make([]sessionView, 0, len(all))
	for _, s := range all {
		stubs = append(stubs, sessionView{session: s})
	}
	merged, discoveryErr := mergeHerdrAgents(ctx, stubs)
	if discoveryErr != nil {
		if len(merged) == 0 {
			return merged, discoveryErr
		}
		for i := range merged {
			merged[i].DiscoveryWarning = discoveryErr.Error()
		}
	}
	return filterSessionViews(ctx, merged, filter, hydrateCLIViewHealthAndStatus), nil
}

func filterSessionViews(ctx context.Context, views []sessionView, filter sessionListFilter, hydrate func(sessionView) sessionView) []sessionView {
	wantDir := normalizeFilterDirectory(filter.Directory)
	wantClient := strings.ToLower(strings.TrimSpace(filter.Client))
	wantHealth := strings.ToLower(strings.TrimSpace(filter.Health))
	query := strings.TrimSpace(filter.Query)
	capacity := len(views)
	if query == "" && filter.Limit > 0 {
		capacity = min(capacity, filter.Limit)
	}
	out := make([]sessionView, 0, capacity)
	for _, v := range views {
		if !filter.IncludeArchived && v.Archived {
			continue
		}
		if filter.RunningOnly && !v.Running {
			continue
		}
		if wantClient != "" && strings.ToLower(v.CLI) != wantClient {
			continue
		}
		if wantDir != "" && normalizeFilterDirectory(v.WorkingDirectory) != wantDir {
			continue
		}
		if filter.ParentID != "" && v.ParentID != filter.ParentID {
			continue
		}
		if wantHealth != "" {
			v = hydrate(v)
			if strings.ToLower(v.Health) != wantHealth {
				continue
			}
		}
		out = append(out, v)
		if query == "" && filter.Limit > 0 && len(out) == filter.Limit {
			break
		}
	}
	if query != "" && len(out) > 0 {
		snapshot := loadSessionContent(ctx, out, nil)
		hits := rankSessionSearch(out, query, snapshot.Entries)
		if filter.Limit > 0 && len(hits) > filter.Limit {
			hits = hits[:filter.Limit]
		}
		matched := make([]sessionView, 0, len(hits))
		for _, hit := range hits {
			matched = append(matched, out[hit.Index])
		}
		out = matched
	}
	if wantHealth == "" {
		for i := range out {
			out[i] = hydrate(out[i])
		}
	}
	return out
}

func classifyCLIViewHealth(v sessionView) sessionView {
	switch {
	case v.Reason != "":
		v.Health = "needs_review"
	case v.External:
		v.Health = "not_checked"
	default:
		v.Health = "ready"
	}
	return v
}

func hydrateCLIViewHealthAndStatus(v sessionView) sessionView {
	if v.External {
		return classifyCLIViewHealth(v)
	}
	liveReason := v.Reason
	derived := deriveSession(v.session)
	v.WriterLockCheck = derived.WriterLockCheck
	if liveReason != "" {
		v.Reason = liveReason
	} else {
		v.Reason = derived.Reason
	}
	if v.CLI == agyClient && v.RunToken != "" {
		v.AGYStatus = loadSessionAGYStatus(v.session)
	} else if v.CLI == "codex" && v.RunToken != "" {
		v.CodexStatus = loadSessionCodexStatus(v.session)
	}
	return classifyCLIViewHealth(v)
}

func (h harborService) Get(id string) (sessionView, error) {
	return h.get(context.Background(), id, false)
}
func (h harborService) GetContext(ctx context.Context, id string) (sessionView, error) {
	return h.get(ctx, id, true)
}
func (h harborService) get(ctx context.Context, id string, cached bool) (sessionView, error) {
	var all []session
	isExternal := strings.HasPrefix(id, "external:")
	var live bool
	if !isExternal {
		root, err := bridgeHome()
		if err != nil {
			return sessionView{}, err
		}
		all, live, err = readLiveSessionPaneScope(root, id)
		if errors.Is(err, errSessionNotFound) {
			return sessionView{}, errors.New("session no longer available; refresh")
		}
		if err != nil {
			return sessionView{}, err
		}
	}
	if !live {
		if err := withSessions(func(records []session) ([]session, error) { all = records; return nil, nil }); err != nil {
			return sessionView{}, err
		}
	}
	if !isExternal {
		var target *session
		for i := range all {
			if all[i].ID == id {
				s := all[i]
				target = &s
				break
			}
		}
		if target == nil {
			return sessionView{}, errors.New("session no longer available; refresh")
		}
		// Restrict runtime matching to the target pane and any competing non-archived
		// records claiming that exact pane, avoiding 2s pane.process_info calls on unrelated panes.
		scoped := make([]sessionView, 0, 2)
		scoped = append(scoped, sessionView{session: *target})
		if target.HerdrPane != "" {
			for _, s := range all {
				if s.ID == target.ID || s.Archived || s.HerdrPane != target.HerdrPane {
					continue
				}
				scoped = append(scoped, sessionView{session: s})
			}
		}
		for i := range scoped {
			scoped[i].Runtime = unknownRuntime(scoped[i].session)
			scoped[i].Running = false
			scoped[i].Status = unobservedStatus(scoped[i].Runtime)
		}
		socket, identity, agents, discoveryErr := herdrAgentSnapshot(ctx)
		if discoveryErr == nil && socket != "" {
			var matchingAgents []herdrAgent
			if target.HerdrPane != "" {
				for _, agent := range agents {
					if agent.Pane == target.HerdrPane {
						matchingAgents = append(matchingAgents, agent)
					}
				}
			}
			scoped = mergeHerdrAgentsWithSnapshot(ctx, scoped, socket, identity, matchingAgents)
		}
		v := scoped[0]
		if discoveryErr != nil {
			v.DiscoveryWarning = discoveryErr.Error()
		}
		liveReason := v.Reason
		var derived sessionView
		if cached {
			derived = cachedSessionHealth(v.session)
		} else {
			derived = deriveSession(v.session)
		}
		v.WriterLockCheck = derived.WriterLockCheck
		if liveReason != "" {
			v.Reason = liveReason
		} else {
			v.Reason = derived.Reason
		}
		if cached {
			v.Health = derived.Health
		} else {
			v.Health = "not_checked"
		}
		if v.Reason != "" {
			v.Health = "needs_review"
		}
		if v.CLI == agyClient && v.RunToken != "" {
			v.AGYStatus = loadSessionAGYStatus(v.session)
		} else if v.CLI == "codex" && v.RunToken != "" {
			v.CodexStatus = loadSessionCodexStatus(v.session)
		}
		return v, nil
	}
	stubs := make([]sessionView, 0, len(all))
	for _, s := range all {
		stubs = append(stubs, sessionView{session: s})
	}
	merged, discoveryErr := mergeHerdrAgents(ctx, stubs)
	if discoveryErr != nil && len(merged) == 0 {
		return sessionView{}, discoveryErr
	}
	for _, v := range merged {
		if v.ID != id {
			continue
		}
		if discoveryErr != nil {
			v.DiscoveryWarning = discoveryErr.Error()
		}
		if v.Reason != "" {
			v.Health = "needs_review"
		} else {
			v.Health = "not_checked"
		}
		return v, nil
	}
	return sessionView{}, errors.New("session no longer available; refresh")
}
func (h harborService) Draft(d sessionDraft) (sessionDraft, error) {
	var environment profileClientEnvironment
	pendingClaude := isPendingClaudeBinding(d.Profile)
	if d.Client == agyIntegrationTarget || (d.Profile != nil && d.Profile.Client == agyIntegrationTarget) {
		return d, errors.New("use canonical client kind \"agy\" instead of \"antigravity_cli\"")
	}
	if d.Profile != nil {
		if d.Client == "" {
			d.Client = d.Profile.Client
		}
		if d.Client != d.Profile.Client {
			return d, ErrProfileIdentity
		}
		if !pendingClaude {
			var err error
			environment, err = h.ResolveProfileClient(profileClientRequest{Binding: *d.Profile})
			if err != nil {
				return d, err
			}
		}
		if d.Connection == "magpie" && d.Client != claudeClient {
			form, err := h.ProfileCodexConnection(context.Background(), profileClientRequest{Binding: *d.Profile})
			if err != nil {
				return d, err
			}
			d.CodexConnection = form
		}
	}
	if d.Client == "" {
		d.Client = "codex"
	}
	if d.Client != "codex" {
		if d.Connection != "local" && !(d.Client == claudeClient && d.Connection == "magpie") {
			if d.Client == agyClient {
				return d, errors.New("Antigravity CLI sessions support Native connection only; Magpie routing is disabled")
			}
			return d, errors.New("additional client Magpie isolation unproven; choose native configuration")
		}
		if d.Client == claudeClient {
			env := environment.Environment
			if d.Profile == nil || pendingClaude {
				var err error
				env, err = userEnvironment()
				if err != nil {
					return d, err
				}
			}
			if _, err := resolveNeutralCLIBinary(claudeClient, claudeClient, env); err != nil {
				return d, err
			}
		} else if _, err := nativeClientProgram(d.Client); err != nil {
			return d, err
		}
		if d.Client == agyClient {
			if _, err := nativeAGYPath(); err != nil {
				return d, err
			}
		}
	}
	if d.Name != "" {
		if err := validateSessionName(d.Name); err != nil {
			return d, err
		}
	}
	if d.Standalone && strings.TrimSpace(d.ParentID) != "" {
		return d, errors.New("--parent and --standalone cannot be used together")
	}
	if explicitParent := strings.TrimSpace(d.ParentID); explicitParent != "" {
		if !validID(explicitParent) {
			return d, errors.New("invalid parent session ID")
		}
		d.ParentID = explicitParent
	}
	role, err := normalizeSessionRole(d.Role)
	if err != nil {
		return d, err
	}
	d.Role = role
	dir, err := checkDirectory(d.Directory)
	if err != nil {
		return d, err
	}
	d.Directory = dir
	if d.Client == agyClient {
		env, envErr := userEnvironment()
		if d.Profile != nil {
			resolved, resolveErr := h.ResolveProfileClient(profileClientRequest{Binding: *d.Profile})
			if resolveErr != nil {
				return d, resolveErr
			}
			env, envErr = resolved.Environment, nil
		}
		if envErr != nil {
			return d, envErr
		}
		if err := checkAGYDirectConnection(dir, env); err != nil {
			return d, err
		}
	}
	if d.Connection != "local" && d.Connection != "magpie" {
		return d, errors.New("choose local or magpie")
	}
	if d.Client == claudeClient {
		if d.ResponsesFormat != "" || d.ResponsesLiteModel != "" || d.CodexConnection != "" {
			return d, errors.New("Codex connection options are unavailable for Claude Code")
		}
		if d.Connection == "local" && (d.Model != "" || d.Instance != "") {
			return d, errors.New("Claude Code uses the model and connection from its native configuration")
		}
	}
	if d.Client == claudeClient && d.Connection == "magpie" {
		d.Model = strings.TrimSpace(d.Model)
		if d.Model == "" {
			return d, errors.New("choose a provider/model for Claude Magpie")
		}
		if pendingClaude {
			d, err = h.provisionClaudeDraft(d)
			if err != nil {
				return d, err
			}
			pendingClaude = false
		}
		if d.Instance == "" {
			d.Instance, err = resolveDefaultMagpieInstance(d.Profile, d.Client)
			if err != nil {
				return d, err
			}
		}
		instance, err := recordedClaudeMagpieInstance(d.Instance)
		if err != nil {
			return d, err
		}
		models, err := claudeMagpieCatalogForInstance(context.Background(), instance, "")
		if err != nil {
			return d, err
		}
		if err := requireClaudeMagpieModel(models, d.Model); err != nil {
			return d, err
		}
	} else if d.Connection == "magpie" {
		if isBlockedAntigravityModelID(d.Model) {
			return d, errors.New("Magpie Antigravity routes (antigravity, agy-cli, antigravity-plugin) are disabled in Harbor; choose another provider or run Antigravity CLI natively")
		}
		if d.Instance == "" && d.Profile != nil {
			p, _, err := resolveProfileRecord(*d.Profile)
			if err != nil {
				return d, err
			}
			d.Instance = p.DefaultInstanceID
			if d.Instance == "" {
				r, err := loadMagpieRegistry()
				if err != nil {
					return d, err
				}
				d.Instance = r.Default
			}
		}
		var models []catalogModel
		var err error
		if d.Profile != nil {
			models, err = h.ProfileMagpieCatalog(context.Background(), profileClientRequest{Binding: *d.Profile}, d.Instance)
		} else {
			models, err = h.Catalog(d.Instance)
		}
		if err != nil {
			return d, err
		}
		found := false
		for _, m := range models {
			if m.ID == d.Model {
				found = true
				if err := d.resolveResponsesFormat(m.SupportsResponsesLite); err != nil {
					return d, err
				}
				break
			}
		}
		if !found {
			return d, errors.New("selected Magpie model or routing group is unavailable")
		}
	}
	if d.Connection != "magpie" {
		d.ResponsesFormat, d.ResponsesLiteModel = "", ""
	}
	if err := claudeOptionsValue(d.ClaudeOptions).validate(d.Client); err != nil {
		return d, err
	}
	if err := h.validateDraftCodexOptions(d); err != nil {
		return d, err
	}
	if d.Client == "codex" && d.CodexOptions != nil && d.CodexOptions.StatusLine == "harbor" {
		if d.Profile == nil {
			return d, ErrProfileUnsupported
		}
		if _, err := checkCodexStatusLine(context.Background(), "", environment.Environment); err != nil {
			return d, err
		}
	}
	if err := agyOptionsValue(d.AGYOptions).validate(d.Client, true); err != nil {
		return d, err
	}
	if pendingClaude {
		return h.provisionClaudeDraft(d)
	}
	return d, nil
}

func isPendingClaudeBinding(b *profileBinding) bool {
	return b != nil && b.Client == claudeClient && b.EnvironmentID == ""
}

func (h harborService) provisionClaudeDraft(d sessionDraft) (sessionDraft, error) {
	profiles, err := h.Profiles()
	if err != nil {
		return d, err
	}
	for _, p := range profiles {
		if p.ID != d.Profile.ProfileID || p.WorkspaceID != d.Profile.WorkspaceID || p.Kind != profileIsolated {
			continue
		}
		binding, err := h.EnsureProfileClaudeBinding(p.ID)
		if err != nil {
			return d, err
		}
		if _, err := h.ResolveProfileClient(profileClientRequest{Binding: binding}); err != nil {
			return d, err
		}
		d.Profile = &binding
		return d, nil
	}
	return d, ErrProfileIdentity
}
func (h harborService) Create(d sessionDraft) (session, error) {
	creation, err := h.prepareSessionCreation(d)
	if err != nil {
		return session{}, err
	}
	return saveSessionCreationDirect(creation)
}

func (h harborService) prepareSessionCreation(d sessionDraft) (sessionCreation, error) {
	if d.Client == agyIntegrationTarget {
		return sessionCreation{}, errors.New("use canonical client kind \"agy\" instead of \"antigravity_cli\"")
	}
	if d.Client != "" && d.Client != "codex" && d.Client != claudeClient && d.Connection == "magpie" {
		if d.Client == agyClient {
			return sessionCreation{}, errors.New("Antigravity CLI sessions support Native connection only; Magpie routing is disabled")
		}
		return sessionCreation{}, errors.New("additional client Magpie isolation unproven; choose native configuration")
	}
	if d.Profile == nil {
		if d.Client == agyClient || d.Client == claudeClient {
			b, err := h.ensureNativeClientBinding(d.Client)
			if err != nil {
				return sessionCreation{}, err
			}
			d.Profile = &b
		} else {
			client := d.Client
			if client == "" {
				client = "codex"
			}
			p, err := h.EnsureProfiles()
			if err != nil {
				return sessionCreation{}, err
			}
			b, err := bindingOf(p, client)
			if err != nil && client == "codex" {
				if codexProf, ensureErr := h.ensureCodexProfile(false); ensureErr == nil {
					b, err = bindingOf(codexProf, "codex")
				} else {
					err = ensureErr
				}
			}
			if err != nil {
				return sessionCreation{}, err
			}
			d.Profile = &b
		}
	}
	d, err := h.Draft(d)
	if err != nil {
		return sessionCreation{}, err
	}
	var selected *magpieInstance
	if d.Connection == "magpie" {
		registry, err := loadMagpieRegistry()
		if err != nil {
			return sessionCreation{}, err
		}
		instance, ok := registry.find(d.Instance)
		if !ok {
			return sessionCreation{}, errors.New("Magpie instance not found")
		}
		if d.ResponsesLiteModel != "" {
			if err := requireMagpieResponsesLite(instance.Address, d.ResponsesLiteModel); err != nil {
				return sessionCreation{}, err
			}
		}
		selected = &instance
	}
	return prepareSessionIntent(d, selected)
}
func (h harborService) Start(a sessionApproval) error {
	return h.start(a, false)
}
func (h workspaceAppService) Start(a sessionApproval) error {
	return h.start(a, true)
}
func (harborService) start(a sessionApproval, workspace bool) error {
	if !a.Confirmed {
		return errors.New("start cancelled")
	}
	if a.Session.Archived {
		return errors.New("session is archived; unarchive it before starting or resuming")
	}
	if err := validateApprovalRuntime(a); err != nil {
		return err
	}
	if a.Session.CodexSessionID != "" || a.Session.Conversation != nil || len(a.Session.Reassociations) > 0 {
		return errors.New("existing conversation intent; use reassociate to review legacy identity, then resume")
	}
	return launchSession(a.Session, newConversation, a.OverrideReason, nil, nil, a.claudeGatewayKey, workspace)
}
func (h harborService) Resume(a sessionApproval) error {
	return h.resume(a, false)
}
func (h workspaceAppService) Resume(a sessionApproval) error {
	return h.resume(a, true)
}
func (harborService) resume(a sessionApproval, workspace bool) error {
	if !a.Confirmed {
		return errors.New("recovery cancelled")
	}
	if a.Session.Archived {
		return errors.New("session is archived; unarchive it before starting or resuming")
	}
	if err := validateApprovalRuntime(a); err != nil {
		return err
	}
	if a.DevelopmentQuery || a.Session.Conversation != nil && a.Session.Conversation.Provenance == "reviewed-compatibility" {
		return launchQuery(a, workspace)
	}
	return launchSession(a.Session, resumeConversation, a.OverrideReason, nil, nil, a.claudeGatewayKey, workspace)
}
func (h harborService) Rename(id, name string) error {
	v, _, err := currentRuntime(id)
	if err != nil {
		return err
	}
	return h.RenameObserved(v, name)
}
func (h harborService) RenameObserved(expected sessionView, name string) error {
	current, err := validateApprovalRuntimeWithView(sessionApproval{Session: expected.session, Observation: &expected.Runtime})
	if err != nil {
		return err
	}
	if err := renameSessionReviewed(expected.session, name); err != nil {
		return err
	}
	if !hasRenameLabelTarget(current) {
		return nil
	}
	return updateSessionHerdrLabels(context.Background(), current, strings.TrimSpace(name))
}

func hasRenameLabelTarget(current sessionView) bool {
	return current.Runtime.Presence == "observed" && (current.Runtime.Associated || current.Runtime.RunVerified) &&
		(!current.Runtime.RunVerified || conversationAssociationWarningWithAGYStatus(current.session, current.Runtime.Reference, current.AGYStatus) == "")
}

func updateSessionHerdrLabels(ctx context.Context, current sessionView, name string) error {
	for _, call := range []struct {
		method string
		params map[string]any
	}{
		{"agent.rename", map[string]any{"target": current.HerdrPane, "name": agentName(name, current.ID)}},
		{"pane.rename", map[string]any{"pane_id": current.HerdrPane, "label": name}},
		{"tab.rename", map[string]any{"tab_id": current.HerdrTab, "label": herdrTabLabel(name)}},
	} {
		if current.Runtime.Instance == "" || socketIdentity(current.HerdrSocket) != current.Runtime.Instance {
			return errors.New("Herdr workspace changed during label update")
		}
		var result map[string]any
		if err := agentRPCContext(ctx, current.HerdrSocket, call.method, call.params, &result); err != nil {
			return fmt.Errorf("%s failed: %w", call.method, err)
		}
	}
	return nil
}

func (harborService) Remove(a sessionApproval) error {
	if !a.Confirmed {
		return errors.New("removal cancelled")
	}
	if err := validateApprovalRuntime(a); err != nil {
		return err
	}
	return removeSession(a.Session)
}
func (harborService) Bind(id, conversation string) error     { return bindSession(id, conversation) }
func (harborService) Verify(s session, id, dir string) error { return verifySession(s, id, dir) }
func (harborService) Instances() ([]magpieInstance, error) {
	r, err := loadMagpieRegistry()
	return r.Instances, err
}
func (harborService) Catalog(id string) ([]catalogModel, error) {
	if strings.HasPrefix(id, "http://") {
		if normalized, err := parseCatalogGatewayAddress(id); err == nil {
			managedMatch := false
			if r, regErr := loadMagpieRegistry(); regErr == nil {
				for _, inst := range r.Instances {
					if inst.Kind == "managed" {
						if instAddr, addrErr := parseCatalogGatewayAddress(inst.Address); addrErr == nil && instAddr == normalized {
							managedMatch = true
							break
						}
					}
				}
			}
			if !managedMatch {
				if root, rootErr := bridgeHome(); rootErr == nil {
					if rec, recErr := readManagedRecord(managedLayoutFor(filepath.Join(root, "magpie"))); recErr == nil && rec != nil {
						if recAddr, addrErr := parseCatalogGatewayAddress(rec.Address); addrErr == nil && recAddr == normalized {
							managedMatch = true
						}
					}
				}
			}
			if managedMatch {
				if err := requireManagedAntigravityIsolation(normalized); err != nil {
					return nil, err
				}
			}
		}
		return fetchCatalog(id)
	}
	r, err := loadMagpieRegistry()
	if err != nil {
		return nil, err
	}
	instance, ok := r.find(id)
	if !ok {
		return nil, errors.New("Magpie instance not found")
	}
	if instance.Kind == "managed" {
		if err := requireManagedAntigravityIsolation(instance.Address); err != nil {
			return nil, err
		}
	}
	return fetchCatalog(instance.Address)
}
func verifyStopTarget(expected session) (session, error) {
	s, err := getSession(expected.ID)
	if err != nil {
		return session{}, err
	}
	if !sameSession(s, expected) {
		return session{}, errors.New("session changed; review it again")
	}
	return s, verifyStopProcess(s)
}

func verifyStopProcess(s session) error {
	if s.ProcessGroup <= 1 || !processGroupActive(s.ProcessGroup) {
		return errors.New("session is not running")
	}
	facts, err := readProcessFacts(s.ProcessGroup)
	if err != nil {
		return errors.New("session process evidence unavailable; nothing was stopped")
	}
	if s.RunToken == "" {
		return errors.New("session has no start token; nothing was stopped")
	}
	if facts.Variables["AH_SESSION_RUN_TOKEN"] == "" {
		return errors.New("session process has no start token; nothing was stopped")
	}
	if facts.Variables["AH_SESSION_RUN_TOKEN"] != s.RunToken || !profileProcessMatches(s, facts) {
		return errors.New("cannot verify ownership of the session process group; nothing was stopped")
	}
	return nil
}

func (h harborService) Stop(a sessionApproval) error {
	if err := h.stop(a, true); err != nil {
		return err
	}
	maybeRunStopBackupHook()
	return nil
}

func (h harborService) stop(a sessionApproval, closePane bool) error {
	if !a.Confirmed {
		return errors.New("stop cancelled; the conversation stays resumable")
	}
	if err := validateApprovalRuntime(a); err != nil {
		return err
	}
	s, err := verifyStopTarget(a.Session)
	if err != nil {
		return err
	}
	captureStoppedPreviewForSession(context.Background(), s)
	// Re-verify session record and foreground process-group ownership right before
	// signalling in case the process exited and its PGID was reused during capture.
	if err := withSessions(func(all []session) ([]session, error) {
		for index := range all {
			if all[index].ID == s.ID && sameSession(all[index], s) {
				if err := verifyStopProcess(s); err != nil {
					return nil, err
				}
				if err := syscall.Kill(-s.ProcessGroup, syscall.SIGTERM); err != nil {
					return nil, err
				}
				all[index].StopRequested = true
				return all, nil
			}
		}
		return nil, errors.New("session changed before stop; review it again")
	}); err != nil {
		return err
	}
	deadline := time.Now().Add(5 * time.Second)
	for processGroupActive(s.ProcessGroup) && time.Now().Before(deadline) {
		time.Sleep(25 * time.Millisecond)
	}
	if processGroupActive(s.ProcessGroup) {
		_ = withSessions(func(all []session) ([]session, error) {
			for index := range all {
				if all[index].ID == s.ID && all[index].RunToken == s.RunToken && all[index].ProcessGroup == s.ProcessGroup {
					all[index].StopRequested = false
					return all, nil
				}
			}
			return nil, nil
		})
		return errors.New("session is still closing; no unrelated process was signalled")
	}
	if s.HerdrPane != "" {
		// The runner still owns final identity observation after the client exits.
		// Closing its terminal here would kill that owner before it records exit.
		deadline := time.Now().Add(12 * time.Second)
		var current session
		for {
			current, err = getSession(s.ID)
			if err != nil {
				return err
			}
			if current.RunToken != s.RunToken {
				return errors.New("session changed while stopping; review the pane before closing it")
			}
			if current.ProcessGroup == 0 {
				break
			}
			if time.Now().After(deadline) {
				return errors.New("client exited but final session observation is pending; inspect the session before closing its pane")
			}
			time.Sleep(25 * time.Millisecond)
		}
		if !closePane {
			return nil
		}
		return h.closeStoppedPane(current, a.Observation, true)
	}
	return nil
}
func (h harborService) finishStopAndRemove(a sessionApproval) error {
	if err := h.stop(a, false); err != nil {
		return fmt.Errorf("could not finish stopping the session: %w", err)
	}

	// The runner updates the record on exit. Accept that update for the same
	// run, then recheck it under the launch lock before closing or removing.
	stopped, err := getSession(a.Session.ID)
	if err != nil {
		return fmt.Errorf("process stopped, but record lookup failed: %w", err)
	}
	if stopped.RunToken != a.Session.RunToken {
		return errors.New("session started another run while stopping; review it again")
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		lock, err := lockSession(stopped.ID)
		if err == nil {
			defer lock.Close()
			break
		}
		if !errors.Is(err, errSessionLockBusy) {
			return fmt.Errorf("process stopped, but removal failed: %w", err)
		}
		if !time.Now().Before(deadline) {
			return errors.New("process stopped, but the session record is still in use")
		}
		time.Sleep(25 * time.Millisecond)
	}
	current, err := getSession(stopped.ID)
	if err != nil || !sameSession(current, stopped) || current.ProcessGroup != 0 || current.LastExitAt == nil {
		return errors.New("session changed after stop; review it before removing")
	}
	if current.HerdrPane != "" {
		if err := h.closeStoppedPane(current, a.Observation, false); err != nil {
			return err
		}
	}
	return removeSessionLocked(current)
}

func (h harborService) Focus(id string) error {
	v, _, err := currentRuntime(id)
	if err != nil {
		return err
	}
	return h.FocusObserved(v)
}

// Commands require the managed workspace paths, never an arbitrary ambient
// HERDR_SOCKET_PATH that may identify the user's separate workspace.
func sessionHerdr(s session, args ...string) error {
	root, err := bridgeHome()
	if err != nil {
		return err
	}
	if !managedSocket(root, s.HerdrSocket) || s.HerdrSocketIdentity == "" || socketIdentity(s.HerdrSocket) != s.HerdrSocketIdentity {
		return errors.New("Herdr workspace identity changed; no tab or pane was targeted")
	}
	if err != nil {
		return err
	}
	if err := ensureHome(root); err != nil {
		return err
	}
	env, _, err := managedEnvironment(root)
	if err != nil {
		return err
	}
	running, err := herdrRunning(env)
	if err != nil {
		return err
	}
	if !running {
		return errors.New("managed Herdr workspace is not running")
	}
	cmd := herdrCommand(env, append([]string{"--session", herdrSession}, args...)...)
	if err := cmd.Run(); err != nil {
		return errors.New("managed Herdr command failed; check the pane and retry")
	}
	return nil
}

func socketIdentity(path string) string {
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSocket == 0 {
		return ""
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return ""
	}
	return fmt.Sprintf("%d:%d", stat.Dev, stat.Ino)
}
