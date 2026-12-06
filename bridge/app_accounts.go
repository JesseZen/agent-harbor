package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"time"

	tea "charm.land/bubbletea/v2"
)

const accountLoginKey = "n"

type accountActionReview struct {
	profile     profileBinding
	profileName string
	sessionID   string
	account     savedCodexAccount
	returnTo    string
}

type accountExec struct {
	service    profileAccountService
	profile    profileBinding
	sessionID  string
	action     string
	selected   string
	generation uint64
	login      *stagedCodexLogin
	ctx        context.Context
	cancel     context.CancelFunc
	gate       atomic.Uint32
}

const (
	accountCancelled = 1
	accountCommitted = 2
)

func (e *accountExec) commit() error {
	if !e.gate.CompareAndSwap(0, accountCommitted) {
		return context.Canceled
	}
	return nil
}

func (e *accountExec) cancelPending() bool {
	if !e.gate.CompareAndSwap(0, accountCancelled) {
		return false
	}
	e.cancel()
	return true
}

func (e *accountExec) run(in io.Reader, out, diagnostic io.Writer) appAccountDone {
	result, err := e.service.ProfileCodexAccounts(e.ctx, codexAccountRequest{
		Profile: e.profile, sessionID: e.sessionID, Action: e.action, Selected: e.selected, login: e.login, commit: e.commit,
	}, in, out, diagnostic)
	text := accountResultText(result)
	if err == nil && e.action == "remove" {
		text = "Saved login removed.\n" + text
	}
	return appAccountDone{result: text, err: err, profile: &e.profile, snapshot: &result, operation: e}
}

type accountLoginExec struct {
	operation      *accountExec
	input          io.Reader
	output, errors io.Writer
	done           appAccountDone
}

func (e *accountLoginExec) Run() error {
	e.done = e.operation.run(e.input, e.output, e.errors)
	return e.done.err
}
func (e *accountLoginExec) SetStdin(r io.Reader)  { e.input = terminalCommandInput(r) }
func (e *accountLoginExec) SetStdout(w io.Writer) { e.output = w }
func (e *accountLoginExec) SetStderr(w io.Writer) { e.errors = w }

type appAccountDone struct {
	result    string
	profile   *profileBinding
	snapshot  *profileAccountResult
	err       error
	operation *accountExec
}

type appAccountRetry struct{ operation *accountExec }

func runAccountOperation(operation *accountExec) tea.Cmd {
	if operation.action == "login" && operation.login == nil {
		exec := &accountLoginExec{operation: operation}
		return tea.Exec(exec, func(err error) tea.Msg {
			done := exec.done
			done.err, done.operation, done.profile = err, operation, &operation.profile
			return done
		})
	}
	return func() tea.Msg { return operation.run(nil, io.Discard, io.Discard) }
}

func (m harborModel) canCancelAccountOperation() bool {
	return m.accountWaiting != nil && m.accountWaiting.gate.Load() == 0
}

func (m *harborModel) cancelAccountOperation() bool {
	operation := m.accountWaiting
	if operation == nil {
		return true
	}
	if !operation.cancelPending() {
		m.accountWaitReason = "Finishing the account change…"
		return false
	}
	if !m.accountRetryInFlight {
		operation.login.close()
	}
	m.accountGeneration++
	m.accountWaiting, m.accountWaitReason, m.accountRetryInFlight = nil, "", false
	return true
}

func retryAccountOperation(operation *accountExec) tea.Cmd {
	return tea.Tick(time.Second, func(time.Time) tea.Msg { return appAccountRetry{operation} })
}

func (m harborModel) updateAccounts(key string) (tea.Model, tea.Cmd) {
	if key == "esc" || key == "q" {
		if m.screen == "accounts-result" || m.screen == "accounts-detail" {
			m.screen = "accounts"
		} else {
			m.screen = "sessions"
		}
		return m, nil
	}
	if m.screen == "accounts" && key == "," {
		settings := m.openSettingsModel()
		m.settings = &settings
		return m, nil
	}
	if m.screen == "accounts" && key == "p" {
		m.profileReturn, m.profileReturnScroll = "accounts", m.scroll
		m.scroll = 0
		m.screen = "profile-list"
		m.notice = ""
		return m, m.loadProfiles()
	}

	if m.screen == "accounts" && key == "r" {
		cmd := m.beginAccountRefresh(true)
		return m, cmd
	}
	if m.screen == "accounts-agy-detail" && key == "r" {
		cmd := m.beginAGYAccountInspect()
		return m, cmd
	}
	if m.screen == "accounts-agy-detail" && key == "s" {
		return m.startAGYSwitch(false)
	}
	if m.screen != "accounts" || (key != "s" && key != accountLoginKey && key != "o" && key != "r") {
		return m, nil
	}
	m.accountListScroll = m.scroll
	if m.agyAccountFocused() {
		if key == "s" {
			return m.startAGYSwitch(false)
		}
		return m, nil
	}
	switch key {
	case accountLoginKey:
		return m.runAccountAction("login", "")
	case "s":
		if account, ok := m.selectedAccount(); ok {
			if !m.canUseAccount(account.Key) {
				return m, nil
			}
			return m.runAccountAction("switch", account.Key)
		}
		if m.uiFocus != accountRowPrefix {
			return m, nil
		}
	}
	if !m.canSignOutAccount() {
		return m, nil
	}
	for _, a := range m.accountSnapshot.Accounts {
		if m.currentAccount(a.Key) {
			return m.reviewAccountAction("accounts-signout-confirm", a)
		}
	}
	m.accountResultAGY = false
	m.accountResult = "The current Codex login could not be verified. Review this Profile's login before logging out locally."
	m.screen, m.scroll, m.uiFocus = "accounts-result", 0, "account:back"
	return m, nil
}

func (m harborModel) canReviewAccountRemoval() bool {
	_, ok := m.selectedAccount()
	return ok && m.accountProfile != nil && (m.screen == "accounts-detail" ||
		m.screen == "accounts" && m.uiFocus == accountRowPrefix+m.accountRow)
}

func (m harborModel) reviewAccountRemoval() (tea.Model, tea.Cmd) {
	if !m.canReviewAccountRemoval() {
		return m, nil
	}
	a, _ := m.selectedAccount()
	if m.screen == "accounts" {
		m.accountListScroll = m.scroll
	}
	if m.currentAccount(a.Key) {
		m.accountResultAGY = false
		m.accountResult = "This login is current. Log out locally or switch before removing it."
		m.screen, m.scroll, m.uiFocus = "accounts-result", 0, "account:back"
		return m, nil
	}
	return m.reviewAccountAction("accounts-remove-confirm", a)
}

func (m harborModel) reviewAccountAction(screen string, account savedCodexAccount) (tea.Model, tea.Cmd) {
	m.accountReview = accountActionReview{profile: *m.accountProfile, sessionID: m.accountSessionID, profileName: m.accountSnapshot.ProfileName, account: account, returnTo: m.screen}
	m.screen, m.scroll = screen, 0
	return m, nil
}

func (m harborModel) submitAccountReview(action string) (tea.Model, tea.Cmd) {
	review := m.accountReview
	m.accountReview = accountActionReview{}
	if m.accountProfile == nil || review.profile != *m.accountProfile || review.sessionID != m.accountSessionID || review.account.Key == "" {
		m.accountResultAGY = false
		m.accountResult = "The Profile changed. Review the action again."
		m.screen, m.scroll, m.uiFocus = "accounts-result", 0, "account:back"
		return m, nil
	}
	return m.runAccountAction(action, review.account.Key)
}

func (m harborModel) runAccountAction(action, selected string) (tea.Model, tea.Cmd) {
	service, ok := m.service.(profileAccountService)
	if !ok || m.accountProfile == nil {
		m.accountResult = "Select a Profile with p before managing accounts."
		if !ok {
			m.accountResult = "Account management is unavailable in this environment."
		}
		m.screen, m.scroll = "accounts-result", 0
		return m, nil
	}
	m.accountGeneration++
	captured := *m.accountProfile
	ctx, cancel := context.WithCancel(context.Background())
	operation := &accountExec{service: service, action: action, selected: selected, profile: captured, sessionID: m.accountSessionID, generation: m.accountGeneration, ctx: ctx, cancel: cancel}
	m.accountWaiting, m.accountRetryInFlight = operation, true
	m.accountUsagePending = false
	m.accountResultAGY = false
	m.agySwitchPending, m.agySwitchWaiting, m.agySwitchLaunch = false, false, false
	m.screen, m.scroll = "accounts-busy", 0
	return m, runAccountOperation(operation)
}

func (m *harborModel) beginAccountInspect() tea.Cmd {
	return m.beginAccountRefresh(false)
}

func (m *harborModel) beginAccountRefresh(renewLogin bool) tea.Cmd {
	m.accountGeneration++
	m.accountSnapshot = nil
	m.accountUsagePending = false
	m.accountUsageError = nil
	if m.activeProfile != nil && m.activeProfile.Client == claudeClient {
		m.accountProfile = nil
	}
	claude := m.beginClaudeAccountInspect()
	if m.accountProfile == nil {
		return tea.Batch(m.beginAGYAccountInspect(), claude)
	}
	m.agyAccountGeneration++
	if cached, ok := m.accountCache[*m.accountProfile]; ok {
		m.accountSnapshot = &cached
		m.reconcileAccountRow()
	}
	m.accountUsagePending = true
	return tea.Batch(m.inspectAccounts(*m.accountProfile, renewLogin), claude)
}

func (m *harborModel) syncClaudeAccountBinding() tea.Cmd {
	if m.claudeAccountRequest == existingClaudeBinding(m.profiles, m.activeProfile) {
		return nil
	}
	return m.beginClaudeAccountInspect()
}

func (m *harborModel) beginClaudeAccountInspect() tea.Cmd {
	m.claudeAccountGeneration++
	binding := existingClaudeBinding(m.profiles, m.activeProfile)
	m.claudeAccountRequest = binding
	m.claudeAccount = nil
	if binding.ProfileID == "" {
		return nil
	}

	generation, service := m.claudeAccountGeneration, m.service
	ctx := m.refreshContext
	if ctx == nil {
		ctx = context.Background()
	}
	return func() tea.Msg {
		status, err := service.InspectClaudeAccount(ctx, binding)
		if err == nil {
			err = service.ValidateProfileResult(status.Binding, binding)
		}
		if err != nil {
			status = claudeAccountStatus{Binding: binding, Notice: "Claude Code login status unavailable"}
		}
		return appClaudeAccountStatus{generation: generation, status: status}
	}
}

func (m *harborModel) beginAGYAccountInspect() tea.Cmd {
	m.agyAccountGeneration++
	generation := m.agyAccountGeneration
	service, ok := m.service.(agyAccountService)
	if !ok {
		return nil
	}
	return func() tea.Msg {
		snap, err := service.InspectAGYAccount(context.Background())
		return appAGYAccountStatus{generation: generation, snapshot: snap, err: err}
	}
}

type appAGYImportDone struct{ result string }

func launchAGYImport() tea.Cmd {
	executable, err := os.Executable()
	if err != nil {
		return func() tea.Msg { return appAGYImportDone{"Could not locate Harbor to start the import."} }
	}
	command := exec.Command(executable, "accounts", "import-agy", "--prompt")
	var diagnostic bytes.Buffer
	command.Stderr = &diagnostic
	return execTerminalProcess(command, func(err error) tea.Msg {
		if err == nil {
			return appAGYImportDone{"Antigravity credentials applied. Open a new Native agy session to verify the login."}
		}
		if detail := strings.TrimSpace(diagnostic.String()); detail != "" {
			// The CLI wraps errors in a generic recovery footer. Keep the import's specific result.
			detail, _, _ = strings.Cut(strings.TrimPrefix(detail, "Error\n  "), "\n\nRecovery\n")
			return appAGYImportDone{detail}
		}
		return appAGYImportDone{fmt.Sprintf("Antigravity import ended: %v", err)}
	})
}

func (m harborModel) startAGYSwitch(launch bool) (tea.Model, tea.Cmd) {
	m.accountResultAGY = true
	service, ok := m.service.(agyAccountService)
	if !ok {
		m.accountResult = "Antigravity account coordination is unavailable in this environment."
		m.agySwitchPending, m.agySwitchWaiting, m.agySwitchLaunch = false, false, false
		m.screen, m.scroll, m.uiFocus = "accounts-result", 0, "account:back"
		return m, nil
	}
	m.agySwitchGeneration++
	generation := m.agySwitchGeneration
	m.accountWaiting = nil
	m.accountWaitReason = ""
	m.agySwitchPending = true
	m.agySwitchWaiting = false
	m.agySwitchLaunch = launch
	m.screen, m.scroll = "accounts-busy", 0
	return m, checkAGYSwitchCmd(service, generation, launch)
}

func checkAGYSwitchCmd(service agyAccountService, generation uint64, launch bool) tea.Cmd {
	return func() tea.Msg {
		readiness, err := service.CheckAGYSwitchReadiness(context.Background())
		return appAGYSwitchChecked{generation: generation, launch: launch, readiness: readiness, err: err}
	}
}

func retryAGYSwitchCmd(generation uint64, launch bool) tea.Cmd {
	return tea.Tick(time.Second, func(time.Time) tea.Msg {
		return appAGYSwitchRetry{generation: generation, launch: launch}
	})
}

func launchAGYSwitchCmd(generation uint64, readiness agySwitchReadiness) tea.Cmd {
	execCmd := &agySwitchExec{
		program: readiness.AGYProgram,
		dir:     readiness.WorkingDirectory,
		env:     readiness.Environment,
	}
	return tea.Exec(execCmd, func(err error) tea.Msg {
		return appAGYSwitchExecDone{generation: generation, err: err}
	})
}

func (m *harborModel) cacheAccountSnapshot(snapshot profileAccountResult) {
	if m.accountCache == nil {
		m.accountCache = make(map[profileBinding]profileAccountResult)
	}
	m.accountCache[*m.accountProfile] = snapshot
	m.accountSnapshot = &snapshot
}

// Roster reads also carry local or cached usage. Keep the last API quota or
// reported failure for surviving accounts until the next API refresh completes.
func (m *harborModel) setAccountRoster(snapshot profileAccountResult) {
	cached := m.accountCache[*m.accountProfile]
	usage := make(map[string]*savedAccountUsage, len(cached.Accounts))
	for _, account := range cached.Accounts {
		if account.Key != "" {
			usage[account.Key] = account.Usage
		}
	}
	snapshot.Accounts = append([]savedCodexAccount(nil), snapshot.Accounts...)
	for i := range snapshot.Accounts {
		account := &snapshot.Accounts[i]
		previous := usage[account.Key]
		hasPreviousResult := previous.current() || previous.unauthorized() || previous.lookupFailed()
		if account.Usage == nil || (hasPreviousResult && !account.Usage.current()) {
			account.Usage = previous
		}
	}
	m.cacheAccountSnapshot(snapshot)
}

func (m harborModel) inspectAccounts(binding profileBinding, renewLogin bool) tea.Cmd {
	generation := m.accountGeneration
	agyGeneration := m.agyAccountGeneration
	return func() tea.Msg {
		var agySnap *agyAccountSnapshot
		agyLoaded := false
		if agySvc, ok := m.service.(agyAccountService); ok {
			if snap, err := agySvc.InspectAGYAccount(context.Background()); err == nil {
				agySnap = &snap
				agyLoaded = true
			}
		}
		service, ok := m.service.(profileAccountService)
		if !ok {
			return appAccountStatus{generation: generation, agyGeneration: agyGeneration, profile: binding, agy: agySnap, agyLoaded: agyLoaded, err: fmt.Errorf("account management unavailable")}
		}
		result, err := service.ProfileCodexAccounts(context.Background(), codexAccountRequest{Profile: binding, sessionID: m.accountSessionID, Action: "inspect"}, nil, nil, nil)
		return appAccountStatus{generation: generation, agyGeneration: agyGeneration, profile: binding, result: result, agy: agySnap, agyLoaded: agyLoaded, renewLogin: renewLogin, err: err}
	}
}

type appAccountStatus struct {
	generation    uint64
	agyGeneration uint64
	profile       profileBinding
	result        profileAccountResult
	agy           *agyAccountSnapshot
	agyLoaded     bool
	renewLogin    bool
	err           error
}

type appClaudeAccountStatus struct {
	generation uint64
	status     claudeAccountStatus
}

type appAGYAccountStatus struct {
	generation uint64
	snapshot   agyAccountSnapshot
	err        error
}

type appAGYSwitchChecked struct {
	generation uint64
	launch     bool
	readiness  agySwitchReadiness
	err        error
}

type appAGYSwitchRetry struct {
	generation uint64
	launch     bool
}

type appAGYSwitchExecDone struct {
	generation uint64
	err        error
}

type appAccountRead struct {
	generation uint64
	request    codexAccountRequest
	result     profileAccountResult
	err        error
}

func (m harborModel) readAccountData(req codexAccountRequest) tea.Cmd {
	service, ok := m.service.(profileAccountService)
	if !ok {
		return nil
	}
	generation := m.accountGeneration
	req.sessionID = m.accountSessionID
	return func() tea.Msg {
		result, err := service.ProfileCodexAccounts(context.Background(), req, nil, nil, nil)
		return appAccountRead{generation: generation, request: req, result: result, err: err}
	}
}

func (m *harborModel) loadAccountUsage(renewLogin bool) tea.Cmd {
	m.accountUsageError = nil
	if m.accountProfile == nil || m.accountSnapshot == nil || len(m.accountSnapshot.Accounts) == 0 {
		m.accountUsagePending = false
		return nil
	}
	action := "usage"
	if renewLogin {
		action = "refresh-usage"
	}
	cmd := m.readAccountData(codexAccountRequest{Profile: *m.accountProfile, Action: action, cacheUsage: true})
	m.accountUsagePending = cmd != nil
	return cmd
}

func (m harborModel) agyAccountFocused() bool {
	return m.uiFocus == agyAccountRowID
}

func (m harborModel) canLaunchAGYSwitch() bool {
	return m.agySwitchReady != nil && m.agySwitchReady.AGYProgram != "" && m.agySwitchReady.LaunchBlockReason == ""
}

func (m harborModel) currentAccount(key string) bool {
	return key != "" && m.accountSnapshot != nil && key == m.accountSnapshot.Selected &&
		(m.accountSnapshot.State == "selected" || m.accountSnapshot.State == "expired")
}

func (m harborModel) canUseAccount(key string) bool {
	return !m.currentAccount(key) || m.accountSnapshot.State == "expired"
}

func (m harborModel) canSignOutAccount() bool {
	return m.accountProfile != nil && m.accountSnapshot != nil && m.accountSnapshot.State != "signed-out" && m.accountSnapshot.State != "unavailable"
}

func (m harborModel) selectedAccount() (savedCodexAccount, bool) {
	if m.accountSnapshot != nil {
		for _, a := range m.accountSnapshot.Accounts {
			if a.Key != "" && a.Key == m.accountRow {
				return a, true
			}
		}
	}
	return savedCodexAccount{}, false
}

func (m harborModel) canResetAccount() bool {
	a, ok := m.selectedAccount()
	return ok && m.accountProfile != nil && !m.accountUsagePending && m.accountUsageError == nil && a.Usage.hasResetCard()
}

func (m harborModel) reviewAccountReset() (tea.Model, tea.Cmd) {
	if !m.canResetAccount() {
		return m, nil
	}
	m.accountResetReview = m.accountRow
	m.screen, m.scroll = "accounts-reset-confirm", 0
	return m, nil
}

func (m harborModel) submitAccountReset() (tea.Model, tea.Cmd) {
	if m.accountResetReview != m.accountRow || !m.canResetAccount() {
		return m, nil
	}
	cmd := m.readAccountData(codexAccountRequest{Profile: *m.accountProfile, Action: "reset", Selected: m.accountResetReview})
	if cmd != nil {
		m.screen, m.scroll = "accounts-resetting", 0
	}
	return m, cmd
}

func accountResultText(result profileAccountResult) string {
	var lines []string
	if result.ProfileName != "" {
		lines = append(lines, "Profile: "+result.ProfileName)
	}
	switch result.State {
	case "selected":
		for _, account := range result.Accounts {
			if account.Key == result.Selected {
				lines = append(lines, "Saved login: "+accountName(account))
				break
			}
		}
	case "signed-out":
		lines = append(lines, "Saved login: Not signed in")
	case "":
	default:
		lines = append(lines, "Login: "+result.State)
	}
	for _, s := range result.Sessions {
		lines = append(lines, fmt.Sprintf("%s · %s: %s", s.Name, s.State, s.Detail))
	}
	if removal := result.Removal; removal != nil && removal.ErrorCode != "" {
		state := func(flag *bool) string {
			switch {
			case flag == nil:
				return "unknown"
			case *flag:
				return "yes"
			default:
				return "no"
			}
		}
		active := "unknown"
		if removal.RegistryActiveVerified {
			active = "none"
			if removal.NewActive != nil {
				active = *removal.NewActive
			}
		} else if removal.NewActive != nil {
			active = *removal.NewActive + " (unverified)"
		}
		lines = append(lines, "Removal state uncertain",
			"In saved roster: "+state(removal.InRegistry),
			"Snapshot present: "+state(removal.SnapshotPresent),
			"Registry active: "+active)
	}
	if result.Detail != "" {
		lines = append(lines, result.Detail)
	}
	return strings.Join(lines, "\n")
}
