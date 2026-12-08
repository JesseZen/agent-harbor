package main

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// UI tests can seed results and inspect calls without starting any process.
// This fake is intentionally independent of disk, HTTP and the production store.
type fakeApplicationService struct {
	ProfileRecords             []profile
	SelectedProfile            *profileBinding
	ContextInstance            string
	DirectoryMatches           []string
	Acknowledged               map[string]bool
	Reports                    []instanceReport
	Sessions                   []sessionView
	KnownInstances             []magpieInstance
	Models                     []catalogModel
	Route                      observedRoute
	Selection                  *codexSelection
	SelectionErr               error
	LastApproval               *sessionApproval
	Extensions                 map[profileBinding]extensionSnapshot
	SkillSearch                map[profileBinding][]skillCatalogItem
	ExecCommands               []string
	Calls                      []string
	Err                        error
	AGYAccount                 *agyAccountSnapshot
	AGYAccountErr              error
	AGYSwitch                  *agySwitchReadiness
	AGYSwitchCheck             func(context.Context) (agySwitchReadiness, error)
	AGYSwitchErr               error
	LastReconfigure            *sessionReconfigureRequest
	ReconfigureErr             error
	SavedCodexUpdate           *codexSessionUpdate
	SavedAGYOptions            *agyOptions
	ExtScopes                  []extensionScope
	ExtStatusSummary           map[string]extensionStatusSummary
	ExtSkillsV2                map[string]skillSnapshot
	ExtCodexRPCSkills          map[string][]skillEntry
	ExtSkillSearchV2           map[string][]skillCatalogItem
	ExtSkillSyncResult         *bundledSkillSyncResult
	ExtSkillInstallResult      *skillInstallResult
	ExtLastSkillInstallTarget  skillInstallTarget
	ExtSkillInstallTargets     []skillInstallTarget
	ExtHooksV2                 map[string]hooksSnapshot
	ExtHookDryRunResult        *clientHookDryRunResult
	ExtHookDryRunResults       map[string]clientHookDryRunResult
	ExtWorkspaceHookRunResult  *workspaceHookRunResult
	ExtHerdrNotifDelivery      string
	ExtHerdrNotifDelay         int
	ExtHerdrNotifSound         bool
	ExtMCPV2                   map[string]mcpSnapshot
	ExtRulesV2                 map[string]rulesSnapshot
	ExtMCPProbeResult          *mcpProbeResult
	ExtMCPProbeResults         map[string]mcpProbeResult
	ExtMCPCopyPlan             *mcpCopyPlan
	ExtPluginsV2               map[string]pluginsSnapshot
	ExtPluginCatalog           map[string]pluginCatalogResult
	ExtPluginCatalogErr        error
	ExtPluginMarketplaces      map[string][]pluginMarketplaceItem
	ExtPluginMarketplaceNotice map[string]string
	ExtPluginActionOutcome     *extensionCommandOutcome
	ExtPluginSyncPlan          *pluginSyncPlan
	ExtPluginSyncResult        *pluginSyncResult
	ExtActionErr               map[string]error
	ExtEditorCommands          []string
	Env                        *appEnvironment
	ClaudeAccounts             map[profileBinding]claudeAccountStatus
	ClaudeAccountErr           error
	ClaudeCatalogErr           error
	ClaudeRecoveryErr          error
	FirstRun                   firstRunStatus
	FreshPreview               freshRestorePreview
	FreshJob                   freshRestoreJobStatus
	Snapshots                  []backupSnapshot
}

func (f *fakeApplicationService) FirstRunStatus() (firstRunStatus, error) {
	return f.FirstRun, f.call("first run status")
}

func (f *fakeApplicationService) CompleteFirstRunFresh() error {
	if err := f.call("complete first run fresh"); err != nil {
		return err
	}
	if f.FreshJob.running() {
		return errFreshRestoreBusy
	}
	f.FirstRun.State, f.FirstRun.ShowWelcome = firstRunFresh, false
	return nil
}

func (f *fakeApplicationService) MarkFirstRunReceiptSeen() error {
	if err := f.call("mark first run receipt seen"); err != nil {
		return err
	}
	f.FirstRun.ReceiptUnseen, f.FirstRun.ShowWelcome = false, false
	return nil
}

func (f *fakeApplicationService) BackupSnapshots(context.Context, backupListOptions) ([]backupSnapshot, error) {
	return f.Snapshots, f.call("list backup snapshots")
}

func (f *fakeApplicationService) PreviewFreshRestore(freshRestoreRequest) (freshRestorePreview, error) {
	return f.FreshPreview, f.call("preview fresh restore")
}

func (f *fakeApplicationService) StartFreshRestore(freshRestoreRequest) (freshRestoreJobStatus, error) {
	if err := f.call("start fresh restore"); err != nil {
		return f.FreshJob, err
	}
	if f.FreshJob.running() {
		return f.FreshJob, errFreshRestoreBusy
	}
	if f.FirstRun.State != firstRunPending {
		return f.FreshJob, errFreshRestoreTarget
	}
	f.FreshJob = freshRestoreJobStatus{JobID: "0123456789abcdef0123456789abcdef", Phase: freshRestoreChecking}
	f.FirstRun.JobID, f.FirstRun.RestoreRunning, f.FirstRun.ShowWelcome = f.FreshJob.JobID, true, true
	return f.FreshJob, nil
}

func (f *fakeApplicationService) FreshRestoreStatus() (freshRestoreJobStatus, error) {
	return f.FreshJob, f.call("fresh restore status")
}

func (f *fakeApplicationService) call(action string) error {
	f.Calls = append(f.Calls, action)
	return f.Err
}
func (f *fakeApplicationService) List() ([]sessionView, error) {
	return append([]sessionView{}, f.Sessions...), f.call("list")
}
func (f *fakeApplicationService) Get(id string) (sessionView, error) {
	if err := f.call("get " + id); err != nil {
		return sessionView{}, err
	}
	for _, s := range f.Sessions {
		if s.ID == id {
			return s, nil
		}
	}
	return sessionView{}, errors.New("session not found")
}
func (f *fakeApplicationService) Draft(d sessionDraft) (sessionDraft, error) {
	if d.Profile != nil {
		if _, err := f.ResolveProfileClient(profileClientRequest{*d.Profile}); err != nil {
			return d, err
		}
	}
	return d, f.call("draft")
}
func (f *fakeApplicationService) Create(d sessionDraft) (session, error) {
	if d.Profile != nil {
		if _, err := f.ResolveProfileClient(profileClientRequest{*d.Profile}); err != nil {
			return session{}, err
		}
	}
	if err := f.call("create"); err != nil {
		return session{}, err
	}
	s := session{Profile: d.Profile, CLI: d.Client, ID: "0123456789abcdef0123456789abcdef", Name: d.Name, WorkingDirectory: d.Directory, Mode: d.Connection, MagpieModel: d.Model, InstanceID: d.Instance}
	f.Sessions = append(f.Sessions, sessionView{session: s, Status: "Not started", Runtime: runtimeObservation{Presence: "not_started", Activity: "unknown"}})
	return s, nil
}
func (f *fakeApplicationService) Start(a sessionApproval) error {
	return f.call("start " + a.Session.ID)
}
func (f *fakeApplicationService) Resume(a sessionApproval) error {
	return f.call("resume " + a.Session.ID)
}
func (f *fakeApplicationService) Stop(a sessionApproval) error { return f.call("stop " + a.Session.ID) }
func (f *fakeApplicationService) StopAndRemove(a sessionApproval) error {
	if err := f.Stop(a); err != nil {
		return err
	}
	return f.Remove(a)
}
func (f *fakeApplicationService) Rename(id, name string) error {
	if err := f.call("rename " + id); err != nil {
		return err
	}
	for i := range f.Sessions {
		if f.Sessions[i].ID == id {
			f.Sessions[i].Name = name
			return nil
		}
	}
	return errors.New("session not found")
}
func (f *fakeApplicationService) Remove(a sessionApproval) error {
	if err := f.call("remove " + a.Session.ID); err != nil {
		return err
	}
	for i, s := range f.Sessions {
		if s.ID == a.Session.ID {
			f.Sessions = append(f.Sessions[:i], f.Sessions[i+1:]...)
			return nil
		}
	}
	return errors.New("session not found")
}
func (f *fakeApplicationService) SetPinned(expected sessionView, pinned bool) error {
	verb := "unpin "
	if pinned {
		verb = "pin "
	}
	if err := f.call(verb + expected.ID); err != nil {
		return err
	}
	if expected.External {
		return errors.New("external sessions cannot be pinned")
	}
	for i := range f.Sessions {
		if f.Sessions[i].ID == expected.ID {
			f.Sessions[i].Pinned = pinned
			return nil
		}
	}
	return errors.New("session not found")
}
func (f *fakeApplicationService) Archive(expected sessionView) error {
	if err := f.call("archive " + expected.ID); err != nil {
		return err
	}
	if expected.External {
		return errors.New("external sessions cannot be archived")
	}
	for i := range f.Sessions {
		if f.Sessions[i].ID == expected.ID {
			if reason := archiveBlockReason(f.Sessions[i]); reason != "" {
				return errors.New(reason)
			}
			now := time.Now().UTC()
			f.Sessions[i].Archived = true
			f.Sessions[i].ArchivedAt = &now
			return nil
		}
	}
	return errors.New("session not found")
}
func (f *fakeApplicationService) Unarchive(expected sessionView) error {
	if err := f.call("unarchive " + expected.ID); err != nil {
		return err
	}
	if expected.External {
		return errors.New("external sessions cannot be unarchived")
	}
	for i := range f.Sessions {
		if f.Sessions[i].ID == expected.ID {
			if !f.Sessions[i].Archived {
				return errors.New("session is not archived")
			}
			f.Sessions[i].Archived = false
			f.Sessions[i].ArchivedAt = nil
			return nil
		}
	}
	return errors.New("session not found")
}
func (f *fakeApplicationService) DeleteHistory(a sessionApproval, name string) error {
	return f.call("delete-history " + a.Session.ID + " " + name)
}
func (f *fakeApplicationService) Focus(id string) error { return f.call("focus " + id) }
func (f *fakeApplicationService) ObservedRoute(id string) (observedRoute, error) {
	return f.Route, f.call("route " + id)
}
func (f *fakeApplicationService) Instances() ([]magpieInstance, error) {
	return append([]magpieInstance{}, f.KnownInstances...), f.call("instances")
}
func (f *fakeApplicationService) Catalog(id string) ([]catalogModel, error) {
	return append([]catalogModel{}, f.Models...), f.call("catalog " + id)
}
func (f *fakeApplicationService) ClaudeMagpieCatalog(_ context.Context, _ *profileBinding, id string) ([]catalogModel, error) {
	if err := f.call("claude-catalog " + id); err != nil {
		return nil, err
	}
	return filterClaudeMagpieModels(f.Models), f.ClaudeCatalogErr
}

func (f *fakeApplicationService) Bind(id, conversation string) error { return f.call("bind " + id) }
func (f *fakeApplicationService) Verify(s session, id, dir string) error {
	return f.call("verify " + s.ID)
}

var _ applicationService = (*fakeApplicationService)(nil)

func (f *fakeApplicationService) Environment() (appEnvironment, error) {
	if f.Env != nil {
		return *f.Env, f.call("environment")
	}
	return appEnvironment{CodexVersion: "codex-cli 0.167.0", LocalHome: "/home/test/.codex"}, f.call("environment")
}
func (f *fakeApplicationService) NativeCodexConfig() string {
	return "Codex home model test; provider fixture. Project or profile may override these; verify the actual route."
}
func (f *fakeApplicationService) CodexSelection(_ context.Context, s session) (codexSelection, error) {
	if f.SelectionErr != nil {
		return codexSelection{}, f.SelectionErr
	}
	if f.Selection != nil {
		return *f.Selection, nil
	}
	return codexSelection{ThreadID: s.CodexSessionID, Model: s.MagpieModel}, nil
}
func (f *fakeApplicationService) CompleteDirectory(path string) ([]string, error) {
	return f.DirectoryMatches, f.call("complete " + path)
}
func (f *fakeApplicationService) ValidateDirectory(path string) error {
	return f.call("validate " + path)
}
func (f *fakeApplicationService) Open(a sessionApproval) error {
	f.LastApproval = &a
	return f.call("open " + a.Session.ID)
}

func (f *fakeApplicationService) InstanceReports() ([]instanceReport, error) {
	reports := append([]instanceReport{}, f.Reports...)
	if f.Reports == nil {
		for _, i := range f.KnownInstances {
			reports = append(reports, instanceReport{magpieInstance: i, Health: "unknown"})
		}
	}
	return reports, f.call("reports")
}
func (f *fakeApplicationService) Magpie(action, id string) error {
	return f.call("magpie " + action + " " + id)
}

func (f *fakeApplicationService) AuxiliaryAcknowledged(id string) (bool, error) {
	return f.Acknowledged[id], f.call("auxiliary-check " + id)
}
func (f *fakeApplicationService) AcknowledgeAuxiliary(id string) error {
	if err := f.call("auxiliary-ack " + id); err != nil {
		return err
	}
	if f.Acknowledged == nil {
		f.Acknowledged = map[string]bool{}
	}
	f.Acknowledged[id] = true
	return nil
}

func (f *fakeApplicationService) ManagementContext() (string, error) {
	return f.ContextInstance, f.call("management-context")
}

func (f *fakeApplicationService) PreviousPane(s session) (previousPane, error) {
	return previousPane{Session: s, PaneID: s.HerdrPane, Label: s.Name}, f.call("previous-pane " + s.ID)
}
func (f *fakeApplicationService) ViewPreviousPane(p previousPane) error {
	return f.call("view-previous-pane " + p.Session.ID)
}
func (f *fakeApplicationService) ClosePreviousPane(p previousPane) error {
	return f.call("close-previous-pane " + p.Session.ID)
}

func (*fakeApplicationService) ClaudeRecoveryConnectionChanged(session) (bool, error) {
	return false, nil
}

func (f *fakeApplicationService) RecoveryMetadata(s session) (map[string]string, string, error) {
	if claudeMagpieSession(s) {
		return nil, "", f.ClaudeRecoveryErr
	}
	return nil, "", nil
}

func (f *fakeApplicationService) Reassociate(a sessionApproval, r herdrIdentity, reason string) (session, error) {
	return a.Session, f.call("reassociate")
}

func (f *fakeApplicationService) FocusObserved(v sessionView) error { return f.Focus(v.ID) }
func (f *fakeApplicationService) RenameObserved(v sessionView, name string) error {
	return f.Rename(v.ID, name)
}

func (f *fakeApplicationService) GetContext(ctx context.Context, id string) (sessionView, error) {
	return f.Get(id)
}

// Profile metadata for UI tests is in memory; no disk/process lookup is used.
func (f *fakeApplicationService) Profiles() ([]profile, error) {
	return append([]profile{}, f.ProfileRecords...), f.call("profiles")
}
func (f *fakeApplicationService) CreateProfile(req profileCreateRequest) (profile, error) {
	if err := f.call("profile-create"); err != nil {
		return profile{}, err
	}
	id, _ := opaqueProfileID()
	envID, _ := opaqueProfileID()
	client, home := req.Client, req.ExistingHome
	if client == "" {
		client = "codex"
	}
	if home == "" {
		home = "/profiles/" + id
	}
	p := profile{ID: id, WorkspaceID: "11111111111111111111111111111111", Name: req.Name, Kind: req.Kind, Clients: []profileClientHome{{ID: envID, Client: client, Home: home}}}
	if p.Kind == profileIsolated && req.Client == "" {
		addFakeClaudeHome(&p)
	}
	f.ProfileRecords = append(f.ProfileRecords, p)
	return p, nil
}
func (f *fakeApplicationService) EnsureClaudeProfileBinding() (profileBinding, error) {
	if f.SelectedProfile != nil {
		for _, p := range f.ProfileRecords {
			if p.ID != f.SelectedProfile.ProfileID {
				continue
			}
			if b, err := claudeDraftBinding(p); err == nil {
				return b, nil
			}
		}
	}
	for _, p := range f.ProfileRecords {
		if b, err := bindingOf(p, claudeClient); err == nil && (p.Kind == profileExisting || f.SelectedProfile == nil) {
			return b, nil
		}
	}
	return profileBinding{}, ErrProfileNotFound
}

func addFakeClaudeHome(p *profile) {
	id, _ := opaqueProfileID()
	base := filepath.Join("/profiles", p.ID)
	p.Clients = append(p.Clients, profileClientHome{
		ID: id, Client: claudeClient, Home: filepath.Join(base, "claude"), Runtime: filepath.Join(base, "claude-runtime"),
	})
}

func (f *fakeApplicationService) EnsureProfileClaudeBinding(id string) (profileBinding, error) {
	if f.Err != nil {
		return profileBinding{}, f.Err
	}
	for i := range f.ProfileRecords {
		p := &f.ProfileRecords[i]
		if p.ID != id {
			continue
		}
		if p.Kind != profileIsolated {
			return profileBinding{}, ErrProfileUnsupported
		}
		if b, err := bindingOf(*p, claudeClient); err == nil {
			return b, nil
		}
		if len(p.Clients) != 1 || p.Clients[0].Client != "codex" {
			return profileBinding{}, ErrProfileUnsupported
		}
		addFakeClaudeHome(p)
		return bindingOf(*p, claudeClient)
	}
	return profileBinding{}, ErrProfileNotFound
}

func (f *fakeApplicationService) InspectClaudeAccount(ctx context.Context, b profileBinding) (claudeAccountStatus, error) {
	if b.Client != claudeClient {
		return claudeAccountStatus{}, ErrProfileUnsupported
	}
	if err := ctx.Err(); err != nil {
		return claudeAccountStatus{}, err
	}
	if f.ClaudeAccountErr != nil {
		return claudeAccountStatus{}, f.ClaudeAccountErr
	}
	e, err := f.ResolveProfileClient(profileClientRequest{Binding: b})
	if err != nil {
		return claudeAccountStatus{}, err
	}
	result := f.ClaudeAccounts[b]
	result.Binding, result.ProfileName, result.Kind, result.ConfigDir = b, e.ProfileName, e.Kind, e.Home
	return result, nil
}

func (f *fakeApplicationService) EnsureProfiles() (profile, error) {
	if len(f.ProfileRecords) == 0 {
		return profile{}, ErrProfileNotReady
	}
	for _, p := range f.ProfileRecords {
		if f.SelectedProfile != nil && p.ID == f.SelectedProfile.ProfileID {
			return p, nil
		}
	}
	return f.ProfileRecords[0], nil
}
func (f *fakeApplicationService) RenameProfile(b profileBinding, name string) error {
	if err := f.call("profile-rename"); err != nil {
		return err
	}
	for i, p := range f.ProfileRecords {
		if p.ID == b.ProfileID && p.WorkspaceID == b.WorkspaceID {
			f.ProfileRecords[i].Name = name
			return nil
		}
	}
	return ErrProfileNotFound
}
func (f *fakeApplicationService) SelectProfile(b profileBinding) error {
	if _, err := f.ResolveProfileClient(profileClientRequest{b}); err != nil {
		return err
	}
	if err := f.call("profile-select"); err != nil {
		return err
	}
	copy := b
	f.SelectedProfile = &copy
	return nil
}
func (f *fakeApplicationService) ResolveProfileClient(req profileClientRequest) (profileClientEnvironment, error) {
	if f.Err != nil {
		return profileClientEnvironment{}, f.Err
	}
	for _, p := range f.ProfileRecords {
		if p.ID == req.Binding.ProfileID && p.WorkspaceID == req.Binding.WorkspaceID {
			for _, c := range p.Clients {
				if c.ID == req.Binding.EnvironmentID && (c.Client == req.Binding.Client || p.Kind == profileExisting && profileCompatibilityBinding(req.Binding.Client, c.Client)) {
					e := profileClientEnvironment{Binding: req.Binding, ProfileName: p.Name, Kind: p.Kind, Home: c.Home, SQLite: c.SQLite, Runtime: c.Runtime, Executable: true}
					if c.Client == claudeClient {
						e.Environment = []string{"CLAUDE_CONFIG_DIR=" + c.Home}
						if p.Kind == profileIsolated {
							e.Environment = append(e.Environment, "TMPDIR="+c.Runtime, "XDG_RUNTIME_DIR="+c.Runtime)
						}
					}
					return e, nil
				}
			}
		}
	}
	return profileClientEnvironment{}, ErrProfileIdentity
}
func (f *fakeApplicationService) ProfileSessions(req profileClientRequest) ([]session, error) {
	if _, err := f.ResolveProfileClient(req); err != nil {
		return nil, err
	}
	result := []session{}
	for _, v := range f.Sessions {
		if v.Profile != nil && *v.Profile == req.Binding {
			result = append(result, v.session)
		}
	}
	return result, nil
}
func (f *fakeApplicationService) WithProfileClient(_ context.Context, req profileClientRequest, _ profileClientOperation, fn func(profileClientScope) error) error {
	e, err := f.ResolveProfileClient(req)
	if err != nil {
		return err
	}
	sessions, err := f.ProfileSessions(req)
	if err != nil {
		return err
	}
	return fn(profileClientScope{Environment: e, Sessions: sessions})
}
func (f *fakeApplicationService) ValidateProfileResult(captured, visible profileBinding) error {
	if captured != visible {
		return ErrProfileIdentity
	}
	_, err := f.ResolveProfileClient(profileClientRequest{captured})
	return err
}
func (f *fakeApplicationService) ProfileEnvironment(b profileBinding) (appEnvironment, error) {
	e, err := f.ResolveProfileClient(profileClientRequest{b})
	if err != nil {
		return appEnvironment{}, err
	}
	base, err := f.Environment()
	base.Profile = &b
	base.LocalHome = e.Home
	for _, p := range f.ProfileRecords {
		if p.ID == b.ProfileID && p.WorkspaceID == b.WorkspaceID {
			for _, client := range p.Clients {
				if client.ID == b.EnvironmentID {
					base.LastMagpieInstance = client.LastMagpieInstanceID
					base.LastMagpieModel = client.LastMagpieModelID
					if b.Client == "codex" && client.LastCodexOptions != nil {
						base.CodexOptions = codexOptionsValue(client.LastCodexOptions)
					}
					if b.Client == agyClient && client.LastAGYOptions != nil {
						base.AGYOptions = agyOptionsValue(client.LastAGYOptions)
					}
				}
			}
		}
	}
	return base, err
}
func (f *fakeApplicationService) SetProfileDefaultInstance(b profileBinding, id string) error {
	if err := f.call("profile-default"); err != nil {
		return err
	}
	for i, p := range f.ProfileRecords {
		if p.ID == b.ProfileID && p.WorkspaceID == b.WorkspaceID {
			f.ProfileRecords[i].DefaultInstanceID = id
			return nil
		}
	}
	return ErrProfileIdentity
}
func (f *fakeApplicationService) RememberMagpieSelection(b profileBinding, instanceID, modelID string) error {
	if err := f.call("remember-magpie-selection"); err != nil {
		return err
	}
	for i := range f.ProfileRecords {
		if f.ProfileRecords[i].ID != b.ProfileID || f.ProfileRecords[i].WorkspaceID != b.WorkspaceID {
			continue
		}
		for j := range f.ProfileRecords[i].Clients {
			client := &f.ProfileRecords[i].Clients[j]
			if client.ID == b.EnvironmentID {
				client.LastMagpieInstanceID = instanceID
				client.LastMagpieModelID = modelID
				return nil
			}
		}
	}
	return ErrProfileIdentity
}
func (f *fakeApplicationService) ReviewSessionProfile(a sessionApproval, b profileBinding) error {
	if !a.Confirmed {
		return errors.New("review cancelled")
	}
	e, err := f.ResolveProfileClient(profileClientRequest{b})
	if err != nil {
		return err
	}
	if e.Kind != profileExisting || b.Client != a.Session.CLI {
		return ErrProfileIdentity
	}
	if a.Session.CLI == claudeClient {
		original, legacy := legacyClaudeProfile(a.Session, f.ProfileRecords)
		if !legacy {
			return ErrProfileIdentity
		}
		if err := checkClaudeProfileClaim(a.Session, original, e.Home); err != nil {
			return err
		}
	}
	for i, v := range f.Sessions {
		if v.ID == a.Session.ID && sameSession(v.session, a.Session) {
			copy := b
			f.Sessions[i].Profile = &copy
			return f.call("profile-review")
		}
	}
	return ErrProfileIdentity
}
func (f *fakeApplicationService) ProfileCatalog(b profileBinding, id string) ([]catalogModel, error) {
	if _, err := f.ResolveProfileClient(profileClientRequest{b}); err != nil {
		return nil, err
	}
	return f.Catalog(id)
}
func (f *fakeApplicationService) ProfileMagpieCatalog(_ context.Context, req profileClientRequest, id string) ([]catalogModel, error) {
	return f.ProfileCatalog(req.Binding, id)
}

func (f *fakeApplicationService) InspectExtensionsLocal(_ context.Context, binding profileBinding) (extensionSnapshot, error) {
	if err := f.call("extensions-local-inspect"); err != nil {
		return extensionSnapshot{}, err
	}
	if snap, ok := f.Extensions[binding]; ok {
		return snap, nil
	}
	return extensionSnapshot{ProfileName: "Default", SkillsCLI: "path"}, nil
}

func (f *fakeApplicationService) InspectCodexSkills(_ context.Context, _ profileBinding) ([]extensionItem, error) {
	return nil, f.call("extensions-codex-skills")
}

func (f *fakeApplicationService) SearchSkills(_ context.Context, binding profileBinding, _ string) ([]skillCatalogItem, error) {
	if err := f.call("skills-search"); err != nil {
		return nil, err
	}
	return append([]skillCatalogItem(nil), f.SkillSearch[binding]...), nil
}

func (f *fakeApplicationService) ToggleExtension(_ context.Context, b profileBinding, item extensionItem, enabled bool) error {
	if err := f.call("extensions-toggle"); err != nil {
		return err
	}
	if f.Extensions != nil {
		if snap, ok := f.Extensions[b]; ok {
			snap.Skills = append([]extensionItem(nil), snap.Skills...)
			for i := range snap.Skills {
				if snap.Skills[i].ID == item.ID {
					snap.Skills[i].Enabled = enabled
				}
			}
			f.Extensions[b] = snap
		}
	}
	return nil
}

func (f *fakeApplicationService) ExtensionExecCommand(_ context.Context, _ profileBinding, action, target string) (*exec.Cmd, error) {
	f.ExecCommands = append(f.ExecCommands, action+":"+target)
	if f.Err != nil {
		return nil, f.Err
	}
	return exec.Command("true"), nil
}

func (f *fakeApplicationService) InspectAGYAccount(_ context.Context) (agyAccountSnapshot, error) {
	if f.AGYAccountErr != nil {
		return agyAccountSnapshot{}, f.AGYAccountErr
	}
	if f.AGYAccount != nil {
		copySnap := *f.AGYAccount
		copySnap.Quota = cloneAGYQuotaMap(f.AGYAccount.Quota)
		return copySnap, nil
	}
	var best *agyStatusSnapshot
	bestName := ""
	active := 0
	for _, s := range f.Sessions {
		if s.External || s.CLI != agyClient {
			continue
		}
		if s.Running {
			active++
		}
		if hasAGYAccountData(s.AGYStatus) {
			if best == nil || s.AGYStatus.UpdatedAt.After(best.UpdatedAt) {
				best = s.AGYStatus
				bestName = s.Name
			}
		}
	}
	return agyAccountFromStatusSnapshot(best, bestName, active), nil
}

func (f *fakeApplicationService) CheckAGYSwitchReadiness(ctx context.Context) (agySwitchReadiness, error) {
	if f.AGYSwitchCheck != nil {
		return f.AGYSwitchCheck(ctx)
	}
	if f.AGYSwitchErr != nil {
		return agySwitchReadiness{}, f.AGYSwitchErr
	}
	if f.AGYSwitch != nil {
		return *f.AGYSwitch, nil
	}
	snap, _ := f.InspectAGYAccount(ctx)
	return agySwitchReadiness{Snapshot: snap}, nil
}

func (f *fakeApplicationService) SaveSessionCodexUpdate(expected sessionView, update codexSessionUpdate) error {
	if err := f.call("save-codex-update " + expected.ID); err != nil {
		return err
	}
	if !canEditCodexOptions(expected) {
		return errors.New("only stopped, Profile-bound Codex sessions can change options")
	}
	cp := update
	f.SavedCodexUpdate = &cp
	for i := range f.Sessions {
		if f.Sessions[i].ID == expected.ID {
			f.Sessions[i].CodexOptions = update.Options.saved()
			if update.ModelSet {
				f.Sessions[i].MagpieModel = update.Model
				if joinedCodex(f.Sessions[i].session) {
					f.Sessions[i].MagpieModelOverride = update.Model != codexDefaultModel
				}
			}
			if update.ResponsesSet {
				f.Sessions[i].ResponsesFormat = update.ResponsesFormat
			}
			return nil
		}
	}
	return errors.New("session not found")
}

func (f *fakeApplicationService) SessionMagpieCatalog(s session) ([]catalogModel, error) {
	if claudeMagpieSession(s) {
		return f.ClaudeMagpieCatalog(context.Background(), s.Profile, s.InstanceID)
	}
	return f.Catalog(s.InstanceID)
}

func (f *fakeApplicationService) SaveSessionClaudeModel(expected sessionView, model string) error {
	if err := f.call("save-claude-model " + expected.ID); err != nil {
		return err
	}
	for i := range f.Sessions {
		if sameSession(f.Sessions[i].session, expected.session) {
			f.Sessions[i].MagpieModel = model
			f.Sessions[i].MagpieModelOverride = true
			return nil
		}
	}
	return errors.New("session changed; review it again")
}

func (f *fakeApplicationService) ReconfigureRunningSession(req sessionReconfigureRequest) (sessionReconfigureResult, error) {
	cp := req
	f.LastReconfigure = &cp
	if err := f.call("reconfigure " + req.Expected.ID); err != nil {
		return sessionReconfigureResult{}, err
	}
	if f.ReconfigureErr != nil {
		return sessionReconfigureResult{}, f.ReconfigureErr
	}
	for i := range f.Sessions {
		if f.Sessions[i].ID == req.Expected.ID {
			if req.Codex != nil {
				f.Sessions[i].CodexOptions = req.Codex.Options.saved()
				if req.Codex.ModelSet {
					f.Sessions[i].MagpieModel = req.Codex.Model
					if joinedCodex(f.Sessions[i].session) {
						f.Sessions[i].MagpieModelOverride = req.Codex.Model != codexDefaultModel
					}
				}
				if req.Codex.ResponsesSet {
					f.Sessions[i].ResponsesFormat = req.Codex.ResponsesFormat
				}
			}
			if req.AGY != nil {
				f.Sessions[i].AGYOptions = req.AGY.saved()
			}
			if req.ClaudeModel != "" {
				f.Sessions[i].MagpieModel = req.ClaudeModel
				f.Sessions[i].MagpieModelOverride = true
			}
			return sessionReconfigureResult{
				Session:   f.Sessions[i].session,
				Restarted: true,
				Pane:      paneLaunchResult{PaneID: "pane-restarted", TabID: "tab-restarted", Ready: true, AgentStatus: "idle"},
			}, nil
		}
	}
	return sessionReconfigureResult{}, errors.New("session not found")
}

var _ extensionsV2Service = (*fakeApplicationService)(nil)

func (f *fakeApplicationService) extCall(action string) error {
	f.Calls = append(f.Calls, action)
	if f.ExtActionErr != nil {
		if err := f.ExtActionErr[action]; err != nil {
			return err
		}
	}
	return f.Err
}

func fakeScopeLookup[T any](m map[string]T, scope extensionScope) (T, string, bool) {
	var zero T
	if m == nil {
		return zero, "", false
	}
	norm := normalizeExtensionScope(scope)
	if v, ok := m[norm.scopeKey()]; ok {
		return v, norm.scopeKey(), true
	}
	if norm.Binding != nil && norm.Binding.ProfileID != "" {
		k := string(norm.EnvKind) + ":" + norm.Binding.ProfileID
		if v, ok := m[k]; ok {
			return v, k, true
		}
	}
	if v, ok := m[string(norm.EnvKind)]; ok {
		return v, string(norm.EnvKind), true
	}
	if v, ok := m["*"]; ok {
		return v, "*", true
	}
	return zero, "", false
}

func (f *fakeApplicationService) ExtensionScopes(_ context.Context) ([]extensionScope, error) {
	if err := f.extCall("ext-scopes"); err != nil {
		return nil, err
	}
	if f.ExtScopes != nil {
		return append([]extensionScope(nil), f.ExtScopes...), nil
	}
	scopes := []extensionScope{{EnvKind: extEnvShared}}
	addedAGY := false
	for _, p := range f.ProfileRecords {
		if b, err := bindingOf(p, "codex"); err == nil {
			cp := b
			scopes = append(scopes, extensionScope{EnvKind: extEnvCodex, Binding: &cp})
		}
		if !addedAGY {
			if b, err := bindingOf(p, agyClient); err == nil {
				cp := b
				scopes = append(scopes, extensionScope{EnvKind: extEnvAGY, Binding: &cp})
				addedAGY = true
			}
		}
	}
	return scopes, nil
}

func (f *fakeApplicationService) ExtensionStatusSummary(ctx context.Context, scope extensionScope) (extensionStatusSummary, error) {
	norm := normalizeExtensionScope(scope)
	if err := f.extCall("ext-status"); err != nil {
		return extensionStatusSummary{Scope: norm}, err
	}
	if s, _, ok := fakeScopeLookup(f.ExtStatusSummary, norm); ok {
		if s.Scope.EnvKind == "" {
			s.Scope = norm
		}
		return s, nil
	}
	summary := extensionStatusSummary{Scope: norm}
	if sk, _, ok := fakeScopeLookup(f.ExtSkillsV2, norm); ok {
		summary.SkillCount = len(sk.Skills)
		for _, item := range sk.Skills {
			if item.IsBuiltIn {
				summary.BuiltInSkill = item.BuiltInStatus
				break
			}
		}
		summary.Warnings = append(summary.Warnings, sk.Warnings...)
	}
	if hk, _, ok := fakeScopeLookup(f.ExtHooksV2, norm); ok {
		summary.Bridges = append([]hookBridgeItem(nil), hk.Bridges...)
		summary.HookCount = len(hk.ClientHooks) + len(hk.WorkspaceHooks)
		summary.Warnings = append(summary.Warnings, hk.Warnings...)
	}
	if mc, _, ok := fakeScopeLookup(f.ExtMCPV2, norm); ok {
		summary.MCPCount = len(mc.Servers)
		summary.Warnings = append(summary.Warnings, mc.Warnings...)
	}
	if pl, _, ok := fakeScopeLookup(f.ExtPluginsV2, norm); ok {
		summary.PluginCount = len(pl.Plugins)
		summary.Warnings = append(summary.Warnings, pl.Warnings...)
	}
	if rules, _, ok := fakeScopeLookup(f.ExtRulesV2, norm); ok {
		for _, entry := range rules.Entries {
			if entry.Exists {
				summary.RulesCount++
			}
		}
		summary.Warnings = append(summary.Warnings, rules.Warnings...)
	}
	_ = ctx
	return summary, nil
}

func (f *fakeApplicationService) InspectSkillsV2(_ context.Context, scope extensionScope) (skillSnapshot, error) {
	norm := normalizeExtensionScope(scope)
	if err := f.extCall("ext-skills-inspect"); err != nil {
		return skillSnapshot{Scope: norm}, err
	}
	if snap, _, ok := fakeScopeLookup(f.ExtSkillsV2, norm); ok {
		if snap.Scope.EnvKind == "" {
			snap.Scope = norm
		}
		snap.Skills = append([]skillEntry(nil), snap.Skills...)
		return snap, nil
	}
	return skillSnapshot{Scope: norm, SkillsCLI: "path"}, nil
}

func (f *fakeApplicationService) InspectCodexRPCSkillsV2(_ context.Context, scope extensionScope) ([]skillEntry, error) {
	norm := normalizeExtensionScope(scope)
	if err := f.extCall("ext-skills-rpc"); err != nil {
		return nil, err
	}
	if items, _, ok := fakeScopeLookup(f.ExtCodexRPCSkills, norm); ok {
		return append([]skillEntry(nil), items...), nil
	}
	return nil, nil
}

func (f *fakeApplicationService) SearchSkillsCatalog(_ context.Context, scope extensionScope, query string) ([]skillCatalogItem, error) {
	norm := normalizeExtensionScope(scope)
	if err := f.extCall("ext-skills-search:" + strings.TrimSpace(query)); err != nil {
		return nil, err
	}
	if items, _, ok := fakeScopeLookup(f.ExtSkillSearchV2, norm); ok {
		return append([]skillCatalogItem(nil), items...), nil
	}
	if norm.Binding != nil && f.SkillSearch != nil {
		if items, ok := f.SkillSearch[*norm.Binding]; ok {
			return append([]skillCatalogItem(nil), items...), nil
		}
	}
	return nil, nil
}

func (f *fakeApplicationService) ToggleSkillV2(_ context.Context, scope extensionScope, item skillEntry, enabled bool) error {
	norm := normalizeExtensionScope(scope)
	if err := f.extCall("ext-skill-toggle:" + item.ID); err != nil {
		return err
	}
	if snap, key, ok := fakeScopeLookup(f.ExtSkillsV2, norm); ok {
		snap.Skills = append([]skillEntry(nil), snap.Skills...)
		for i := range snap.Skills {
			if snap.Skills[i].ID == item.ID {
				snap.Skills[i].Enabled = enabled
			}
		}
		f.ExtSkillsV2[key] = snap
	}
	return nil
}

func (f *fakeApplicationService) SyncBundledSkill(_ context.Context, _ extensionScope, target string) (bundledSkillSyncResult, error) {
	if err := f.extCall("ext-skill-sync:" + target); err != nil {
		return bundledSkillSyncResult{}, err
	}
	if f.ExtSkillSyncResult != nil {
		return *f.ExtSkillSyncResult, nil
	}
	return bundledSkillSyncResult{
		Status:    "updated",
		TargetDir: "/home/test/.agents/skills/agent-harbor",
		Files:     []string{"SKILL.md"},
	}, nil
}

func (f *fakeApplicationService) ShareSkillV2(_ context.Context, scope extensionScope, item skillEntry) error {
	norm := normalizeExtensionScope(scope)
	if err := f.extCall("ext-skill-share:" + item.ID); err != nil {
		return err
	}
	if snap, key, ok := fakeScopeLookup(f.ExtSkillsV2, norm); ok {
		snap.Skills = append([]skillEntry(nil), snap.Skills...)
		for i := range snap.Skills {
			if snap.Skills[i].ID == item.ID {
				snap.Skills[i].Shareable = false
				snap.Skills[i].Scope = "shared"
			}
		}
		f.ExtSkillsV2[key] = snap
	}
	return nil
}

func (f *fakeApplicationService) InstallSkillV2(_ context.Context, scope extensionScope, spec string, target skillInstallTarget) (skillInstallResult, error) {
	if target == "" {
		target = skillInstallSharedGlobal
	}
	f.ExtLastSkillInstallTarget = target
	f.ExtSkillInstallTargets = append(f.ExtSkillInstallTargets, target)
	if err := f.extCall("ext-skill-install:" + string(target) + ":" + spec); err != nil {
		return skillInstallResult{}, err
	}
	if f.ExtSkillInstallResult != nil {
		return *f.ExtSkillInstallResult, nil
	}
	dir := "/home/test/.agents/skills/" + spec
	switch target {
	case skillInstallEnvOnly:
		if scope.EnvKind == extEnvAGY {
			dir = "/home/test/.gemini/config/skills/" + spec
		} else {
			dir = "/profiles/codex/skills/" + spec
		}
	case skillInstallProject:
		if proj := scope.normalizedProjectDir(); proj != "" {
			dir = filepath.Join(proj, ".agents", "skills", spec)
		} else {
			dir = "/project/.agents/skills/" + spec
		}
	}
	return skillInstallResult{
		Name:   spec,
		Dir:    dir,
		Action: "installed",
	}, nil
}

func (f *fakeApplicationService) UpdateSkillV2(_ context.Context, _ extensionScope, item skillEntry) (skillInstallResult, error) {
	if err := f.extCall("ext-skill-update:" + item.ID); err != nil {
		return skillInstallResult{}, err
	}
	if f.ExtSkillInstallResult != nil {
		return *f.ExtSkillInstallResult, nil
	}
	return skillInstallResult{
		Name:   item.Name,
		Dir:    item.Dir,
		Action: "updated",
	}, nil
}

func (f *fakeApplicationService) RemoveSkillV2(_ context.Context, scope extensionScope, item skillEntry) error {
	norm := normalizeExtensionScope(scope)
	if err := f.extCall("ext-skill-remove:" + item.ID); err != nil {
		return err
	}
	if snap, key, ok := fakeScopeLookup(f.ExtSkillsV2, norm); ok {
		next := make([]skillEntry, 0, len(snap.Skills))
		for _, s := range snap.Skills {
			if s.ID != item.ID {
				next = append(next, s)
			}
		}
		snap.Skills = next
		f.ExtSkillsV2[key] = snap
	}
	return nil
}

func (f *fakeApplicationService) InspectHooksV2(_ context.Context, scope extensionScope) (hooksSnapshot, error) {
	norm := normalizeExtensionScope(scope)
	if err := f.extCall("ext-hooks-inspect"); err != nil {
		return hooksSnapshot{Scope: norm}, err
	}
	if snap, _, ok := fakeScopeLookup(f.ExtHooksV2, norm); ok {
		if snap.Scope.EnvKind == "" {
			snap.Scope = norm
		}
		snap.Bridges = append([]hookBridgeItem(nil), snap.Bridges...)
		snap.ClientHooks = append([]clientHookItem(nil), snap.ClientHooks...)
		snap.WorkspaceHooks = append([]workspaceHookEntry(nil), snap.WorkspaceHooks...)
		return snap, nil
	}
	return hooksSnapshot{Scope: norm}, nil
}

func (f *fakeApplicationService) RepairHookBridgeV2(_ context.Context, scope extensionScope, bridgeID string) error {
	norm := normalizeExtensionScope(scope)
	if err := f.extCall("ext-hook-repair:" + bridgeID); err != nil {
		return err
	}
	if snap, key, ok := fakeScopeLookup(f.ExtHooksV2, norm); ok {
		snap.Bridges = append([]hookBridgeItem(nil), snap.Bridges...)
		for i := range snap.Bridges {
			if snap.Bridges[i].ID == bridgeID {
				snap.Bridges[i].Status = "ready"
				snap.Bridges[i].Fixable = false
			}
		}
		f.ExtHooksV2[key] = snap
	}
	return nil
}

func (f *fakeApplicationService) UpdateHerdrNotificationsV2(_ context.Context, delivery string, delaySeconds int, soundEnabled bool) error {
	if err := f.extCall("ext-herdr-notifications:" + delivery); err != nil {
		return err
	}
	f.ExtHerdrNotifDelivery = delivery
	f.ExtHerdrNotifDelay = delaySeconds
	f.ExtHerdrNotifSound = soundEnabled
	return nil
}

func (f *fakeApplicationService) ToggleClientHookV2(_ context.Context, scope extensionScope, item clientHookItem, enabled bool) error {
	norm := normalizeExtensionScope(scope)
	if err := f.extCall("ext-client-hook-toggle:" + item.ID); err != nil {
		return err
	}
	if snap, key, ok := fakeScopeLookup(f.ExtHooksV2, norm); ok {
		snap.ClientHooks = append([]clientHookItem(nil), snap.ClientHooks...)
		for i := range snap.ClientHooks {
			if snap.ClientHooks[i].ID == item.ID {
				snap.ClientHooks[i].Enabled = enabled
			}
		}
		f.ExtHooksV2[key] = snap
	}
	return nil
}

func (f *fakeApplicationService) DryRunClientHookV2(_ context.Context, _ extensionScope, item clientHookItem) (clientHookDryRunResult, error) {
	if err := f.extCall("ext-client-hook-dryrun:" + item.ID); err != nil {
		return clientHookDryRunResult{}, err
	}
	if f.ExtHookDryRunResults != nil {
		if r, ok := f.ExtHookDryRunResults[item.ID]; ok {
			return r, nil
		}
		if r, ok := f.ExtHookDryRunResults[item.Name]; ok {
			return r, nil
		}
	}
	if f.ExtHookDryRunResult != nil {
		return *f.ExtHookDryRunResult, nil
	}
	return clientHookDryRunResult{
		HookName:     item.Name,
		Client:       item.Client,
		Event:        item.Event,
		Command:      item.Command,
		ExitCode:     0,
		DurationMs:   12,
		Stdout:       "{}\n",
		ValidJSON:    true,
		ContractNote: "valid JSON object ({})",
	}, nil
}

func (f *fakeApplicationService) InstallHookTemplateV2(_ context.Context, _ extensionScope, tmpl hookTemplate, toProject bool) error {
	dest := "global"
	if toProject {
		dest = "project"
	}
	return f.extCall("ext-hook-template-install:" + dest + ":" + tmpl.ID)
}

func (f *fakeApplicationService) RemoveClientHookV2(_ context.Context, scope extensionScope, item clientHookItem) error {
	norm := normalizeExtensionScope(scope)
	if err := f.extCall("ext-client-hook-remove:" + item.ID); err != nil {
		return err
	}
	if snap, key, ok := fakeScopeLookup(f.ExtHooksV2, norm); ok {
		next := make([]clientHookItem, 0, len(snap.ClientHooks))
		for _, h := range snap.ClientHooks {
			if h.ID != item.ID {
				next = append(next, h)
			}
		}
		snap.ClientHooks = next
		f.ExtHooksV2[key] = snap
	}
	return nil
}

func (f *fakeApplicationService) UpsertWorkspaceHookV2(_ context.Context, hook workspaceEventHook) error {
	if err := f.extCall("ext-ws-hook-upsert:" + hook.ID); err != nil {
		return err
	}
	entry := workspaceHookEntry{
		ID:                 hook.ID,
		Name:               hook.Name,
		Enabled:            hook.Enabled,
		Events:             append([]string(nil), hook.Events...),
		MinDurationSeconds: hook.MinDurationSeconds,
		OnlyUnfocused:      hook.OnlyUnfocused,
		Clients:            append([]string(nil), hook.Clients...),
		Command:            hook.Command,
		TimeoutSeconds:     hook.TimeoutSeconds,
	}
	for key, snap := range f.ExtHooksV2 {
		updated := false
		hooks := append([]workspaceHookEntry(nil), snap.WorkspaceHooks...)
		for i := range hooks {
			if hooks[i].ID == hook.ID {
				hooks[i] = entry
				updated = true
				break
			}
		}
		if !updated {
			hooks = append(hooks, entry)
		}
		snap.WorkspaceHooks = hooks
		f.ExtHooksV2[key] = snap
	}
	return nil
}

func (f *fakeApplicationService) ToggleWorkspaceHookV2(_ context.Context, id string, enabled bool) error {
	if err := f.extCall("ext-ws-hook-toggle:" + id); err != nil {
		return err
	}
	for key, snap := range f.ExtHooksV2 {
		hooks := append([]workspaceHookEntry(nil), snap.WorkspaceHooks...)
		for i := range hooks {
			if hooks[i].ID == id {
				hooks[i].Enabled = enabled
			}
		}
		snap.WorkspaceHooks = hooks
		f.ExtHooksV2[key] = snap
	}
	return nil
}

func (f *fakeApplicationService) RemoveWorkspaceHookV2(_ context.Context, id string) error {
	if err := f.extCall("ext-ws-hook-remove:" + id); err != nil {
		return err
	}
	for key, snap := range f.ExtHooksV2 {
		next := make([]workspaceHookEntry, 0, len(snap.WorkspaceHooks))
		for _, h := range snap.WorkspaceHooks {
			if h.ID != id {
				next = append(next, h)
			}
		}
		snap.WorkspaceHooks = next
		f.ExtHooksV2[key] = snap
	}
	return nil
}

func (f *fakeApplicationService) TestWorkspaceHookV2(_ context.Context, hook workspaceEventHook) (workspaceHookRunResult, error) {
	if err := f.extCall("ext-ws-hook-test:" + hook.ID); err != nil {
		return workspaceHookRunResult{}, err
	}
	if f.ExtWorkspaceHookRunResult != nil {
		return *f.ExtWorkspaceHookRunResult, nil
	}
	return workspaceHookRunResult{
		HookID:     hook.ID,
		HookName:   hook.Name,
		Event:      workspaceHookEventIdle,
		Command:    hook.Command,
		ExitCode:   0,
		DurationMs: 15,
		Stdout:     "ok\n",
	}, nil
}

func (f *fakeApplicationService) InspectMCPV2(_ context.Context, scope extensionScope) (mcpSnapshot, error) {
	norm := normalizeExtensionScope(scope)
	if err := f.extCall("ext-mcp-inspect"); err != nil {
		return mcpSnapshot{Scope: norm}, err
	}
	if snap, _, ok := fakeScopeLookup(f.ExtMCPV2, norm); ok {
		if snap.Scope.EnvKind == "" {
			snap.Scope = norm
		}
		snap.Servers = append([]mcpServerItem(nil), snap.Servers...)
		return snap, nil
	}
	return mcpSnapshot{Scope: norm}, nil
}

func (f *fakeApplicationService) ToggleMCPV2(_ context.Context, scope extensionScope, item mcpServerItem, enabled bool) error {
	norm := normalizeExtensionScope(scope)
	if err := f.extCall("ext-mcp-toggle:" + item.Name); err != nil {
		return err
	}
	if snap, key, ok := fakeScopeLookup(f.ExtMCPV2, norm); ok {
		snap.Servers = append([]mcpServerItem(nil), snap.Servers...)
		for i := range snap.Servers {
			if snap.Servers[i].ID == item.ID || snap.Servers[i].Name == item.Name {
				snap.Servers[i].Enabled = enabled
			}
		}
		f.ExtMCPV2[key] = snap
	}
	return nil
}

func (f *fakeApplicationService) AddMCPV2(_ context.Context, scope extensionScope, req mcpAddRequest) error {
	norm := normalizeExtensionScope(scope)
	if req.Preset == mcpPresetChrome {
		req = chromeDevToolsMCP(req.AttachChrome)
	}
	if err := f.extCall("ext-mcp-add:" + req.Name); err != nil {
		return err
	}
	if snap, key, ok := fakeScopeLookup(f.ExtMCPV2, norm); ok {
		client := string(norm.EnvKind)
		transport := req.Transport
		if transport == "" {
			transport = mcpDetectTransport(req.Command, req.URL)
		}
		snap.Servers = append(append([]mcpServerItem(nil), snap.Servers...), mcpServerItem{
			ID:         client + ":global:" + req.Name,
			Name:       req.Name,
			Client:     client,
			Transport:  transport,
			Command:    req.Command,
			Args:       append([]string(nil), req.Args...),
			URL:        req.URL,
			Enabled:    req.Enabled == nil || *req.Enabled,
			Toggleable: true,
		})
		f.ExtMCPV2[key] = snap
	}
	return nil
}

func (f *fakeApplicationService) RemoveMCPV2(_ context.Context, scope extensionScope, item mcpServerItem) error {
	norm := normalizeExtensionScope(scope)
	if err := f.extCall("ext-mcp-remove:" + item.Name); err != nil {
		return err
	}
	if snap, key, ok := fakeScopeLookup(f.ExtMCPV2, norm); ok {
		next := make([]mcpServerItem, 0, len(snap.Servers))
		for _, s := range snap.Servers {
			if s.ID != item.ID && s.Name != item.Name {
				next = append(next, s)
			}
		}
		snap.Servers = next
		f.ExtMCPV2[key] = snap
	}
	return nil
}

func (f *fakeApplicationService) ProbeMCPV2(_ context.Context, _ extensionScope, item mcpServerItem) (mcpProbeResult, error) {
	if err := f.extCall("ext-mcp-probe:" + item.Name); err != nil {
		return mcpProbeResult{}, err
	}
	if f.ExtMCPProbeResults != nil {
		if r, ok := f.ExtMCPProbeResults[item.ID]; ok {
			return r, nil
		}
		if r, ok := f.ExtMCPProbeResults[item.Name]; ok {
			return r, nil
		}
	}
	if f.ExtMCPProbeResult != nil {
		return *f.ExtMCPProbeResult, nil
	}
	return mcpProbeResult{
		Connected:  true,
		DurationMs: 42,
		ServerName: item.Name,
		Tools:      []string{"ping"},
		ToolCount:  1,
	}, nil
}

func (f *fakeApplicationService) PlanMCPCopyV2(_ context.Context, item mcpServerItem, targetScope extensionScope) (mcpCopyPlan, error) {
	norm := normalizeExtensionScope(targetScope)
	if err := f.extCall("ext-mcp-copy-plan:" + item.Name); err != nil {
		return mcpCopyPlan{}, err
	}
	if f.ExtMCPCopyPlan != nil {
		return *f.ExtMCPCopyPlan, nil
	}
	return buildMCPCopyPlan(item, string(norm.EnvKind)), nil
}

func (f *fakeApplicationService) ExecuteMCPCopyV2(_ context.Context, plan mcpCopyPlan, _ extensionScope) error {
	return f.extCall("ext-mcp-copy-exec:" + plan.ServerName)
}

func (f *fakeApplicationService) InspectPluginsV2(_ context.Context, scope extensionScope) (pluginsSnapshot, error) {
	norm := normalizeExtensionScope(scope)
	if err := f.extCall("ext-plugins-inspect"); err != nil {
		return pluginsSnapshot{Scope: norm}, err
	}
	if snap, _, ok := fakeScopeLookup(f.ExtPluginsV2, norm); ok {
		if snap.Scope.EnvKind == "" {
			snap.Scope = norm
		}
		snap.Plugins = append([]pluginEntry(nil), snap.Plugins...)
		snap.Marketplaces = append([]pluginMarketplaceItem(nil), snap.Marketplaces...)
		return snap, nil
	}
	return pluginsSnapshot{Scope: norm}, nil
}

func (f *fakeApplicationService) InspectPluginsCatalogV2(_ context.Context, scope extensionScope) (pluginCatalogResult, error) {
	norm := normalizeExtensionScope(scope)
	if err := f.extCall("ext-plugins-catalog"); err != nil {
		return pluginCatalogResult{State: pluginCatalogError, Error: err.Error()}, err
	}
	if f.ExtPluginCatalogErr != nil {
		return pluginCatalogResult{State: pluginCatalogError, Error: f.ExtPluginCatalogErr.Error()}, f.ExtPluginCatalogErr
	}
	if res, _, ok := fakeScopeLookup(f.ExtPluginCatalog, norm); ok {
		return res, nil
	}
	return pluginCatalogResult{State: pluginCatalogEmpty}, nil
}

func (f *fakeApplicationService) ListMarketplacesV2(_ context.Context, scope extensionScope) ([]pluginMarketplaceItem, string, error) {
	norm := normalizeExtensionScope(scope)
	if err := f.extCall("ext-plugins-marketplaces"); err != nil {
		return nil, "", err
	}
	items, _, _ := fakeScopeLookup(f.ExtPluginMarketplaces, norm)
	notice, _, _ := fakeScopeLookup(f.ExtPluginMarketplaceNotice, norm)
	return append([]pluginMarketplaceItem(nil), items...), notice, nil
}

func (f *fakeApplicationService) TogglePluginV2(_ context.Context, scope extensionScope, entry pluginEntry, enabled bool) (extensionCommandOutcome, error) {
	norm := normalizeExtensionScope(scope)
	if err := f.extCall("ext-plugin-toggle:" + entry.ID); err != nil {
		return extensionCommandOutcome{ExitCode: -1, Err: err, ErrorText: err.Error()}, err
	}
	if snap, key, ok := fakeScopeLookup(f.ExtPluginsV2, norm); ok {
		snap.Plugins = append([]pluginEntry(nil), snap.Plugins...)
		for i := range snap.Plugins {
			if snap.Plugins[i].ID == entry.ID {
				snap.Plugins[i].Enabled = enabled
			}
		}
		f.ExtPluginsV2[key] = snap
	}
	if f.ExtPluginActionOutcome != nil {
		return *f.ExtPluginActionOutcome, f.ExtPluginActionOutcome.Err
	}
	return extensionCommandOutcome{ExitCode: 0}, nil
}

func (f *fakeApplicationService) RunPluginActionV2(_ context.Context, _ extensionScope, action, target string) (extensionCommandOutcome, error) {
	if err := f.extCall("ext-plugin-action:" + action + ":" + target); err != nil {
		return extensionCommandOutcome{ExitCode: -1, Err: err, ErrorText: err.Error()}, err
	}
	if f.ExtPluginActionOutcome != nil {
		return *f.ExtPluginActionOutcome, f.ExtPluginActionOutcome.Err
	}
	return extensionCommandOutcome{ExitCode: 0}, nil
}

func (f *fakeApplicationService) PlanPluginSyncV2(_ context.Context, src, dst profileBinding) (pluginSyncPlan, error) {
	if err := f.extCall("ext-plugin-sync-plan"); err != nil {
		return pluginSyncPlan{}, err
	}
	if f.ExtPluginSyncPlan != nil {
		return *f.ExtPluginSyncPlan, nil
	}
	return pluginSyncPlan{
		SourceProfile: src,
		TargetProfile: dst,
		SourceName:    "Source",
		TargetName:    "Target",
	}, nil
}

func (f *fakeApplicationService) ExecutePluginSyncV2(_ context.Context, plan pluginSyncPlan) (pluginSyncResult, error) {
	if err := f.extCall("ext-plugin-sync-exec"); err != nil {
		return pluginSyncResult{Plan: plan}, err
	}
	if f.ExtPluginSyncResult != nil {
		return *f.ExtPluginSyncResult, nil
	}
	return pluginSyncResult{
		Plan:      plan,
		Succeeded: len(plan.MarketplacesToAdd) + len(plan.PluginsToInstall),
		Skipped:   len(plan.AlreadyInstalled),
	}, nil
}

func (f *fakeApplicationService) ExtensionEditorCommand(_ context.Context, configPath string) (*exec.Cmd, error) {
	f.ExtEditorCommands = append(f.ExtEditorCommands, configPath)
	if err := f.extCall("ext-editor:" + configPath); err != nil {
		return nil, err
	}
	return exec.Command("true"), nil
}
