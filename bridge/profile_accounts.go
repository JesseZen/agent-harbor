package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type codexAccountRequest struct {
	Profile    profileBinding
	sessionID  string
	Action     string // inspect, prepare-login, usage, refresh-usage, reset, login, switch, signed-out, remove
	Selected   string
	login      *stagedCodexLogin
	commit     func() error
	cacheUsage bool
}
type savedCodexAccount struct {
	Key         string             `json:"account_key"`
	Email       string             `json:"email"`
	Plan        string             `json:"plan"`
	Alias       string             `json:"alias"`
	Workspace   string             `json:"account_name"`
	Active      bool               `json:"active"`
	Expires     *int64             `json:"access_token_expires_at"`
	PlanExpires *int64             `json:"plan_expires_at"`
	Usage       *savedAccountUsage `json:"usage"`
}

type savedAccountUsage struct {
	Source         string             `json:"source"`
	UpdatedAt      int64              `json:"updated_at"`
	CheckedAt      time.Time          `json:"-"`
	Primary        *savedUsageWindow  `json:"primary"`
	Secondary      *savedUsageWindow  `json:"secondary"`
	ResetCount     *int               `json:"reset_credits"`
	ResetCredits   []savedResetCredit `json:"reset_credit"`
	Credits        json.RawMessage    `json:"credits,omitempty"`
	ResetError     string             `json:"reset_error,omitempty"`
	WorkspaceError string             `json:"workspace_error,omitempty"`
	Refresh        savedUsageRefresh  `json:"refresh"`
}

type savedUsageRefresh struct {
	Status     string `json:"status"`
	HTTPStatus int    `json:"http_status"`
	ErrorCode  string `json:"error_code"`
}

type savedResetCredit struct {
	ID        string `json:"id,omitempty"`
	Title     string `json:"title,omitempty"`
	Status    string `json:"status"`
	ExpiresAt string `json:"expires_at"`
}

func (c savedResetCredit) expiration() time.Time {
	at, _ := time.Parse(time.RFC3339, c.ExpiresAt)
	return at
}

type savedUsageWindow struct {
	UsedPercent *float64 `json:"used_percent"`
	Minutes     int      `json:"window_minutes"`
	ResetsAt    int64    `json:"resets_at"`
}

// A failed usage request can include old quota and cards.
func (u *savedAccountUsage) current() bool {
	return u != nil && u.Source == "api" && u.Refresh.Status == "ok"
}

func (u *savedAccountUsage) unauthorized() bool {
	return u != nil && u.Refresh.HTTPStatus == 401
}

func (u *savedAccountUsage) timedOut() bool {
	return u.lookupFailed() && u.Refresh.ErrorCode == "TimedOut"
}

func (u *savedAccountUsage) lookupFailed() bool {
	return u != nil && u.Refresh.Status == "error"
}

func (u *savedAccountUsage) hasResetCard() bool {
	if !u.current() || u.ResetError != "" || u.ResetCount == nil || *u.ResetCount <= 0 {
		return false
	}
	now := time.Now()
	for _, card := range u.ResetCredits {
		expiry := card.expiration()
		if card.Status == "available" && (card.ExpiresAt == "" || expiry.After(now)) {
			return true
		}
	}
	return false
}

type profileAccountResult struct {
	Profile                            profileBinding
	ProfileName, Home, State, Selected string
	Accounts                           []savedCodexAccount
	Sessions                           []accountSessionOutcome
	Detail                             string
	RenewalWarning                     string
	UsageCacheWarning                  string
	Removal                            *codexAccountRemoval
	ResetOutcome                       string
	login                              *stagedCodexLogin
}
type accountSessionOutcome struct{ ID, Name, State, Detail string }

type stagedCodexLogin struct {
	profile profileBinding
	home    string
	key     string
}

func (login *stagedCodexLogin) close() {
	if login != nil {
		_ = os.RemoveAll(login.home)
	}
}

type accountBusySession struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	State string `json:"state"`
}

type accountTurnPending struct {
	name   string
	busy   []accountBusySession
	detail string
}

func (pending *accountTurnPending) Error() string {
	base := "Waiting for " + pending.name + " to finish…"
	if len(pending.busy) > 1 {
		names := make([]string, 0, len(pending.busy))
		for _, b := range pending.busy {
			if b.State != "" {
				names = append(names, fmt.Sprintf("%s (%s)", b.Name, b.State))
			} else {
				names = append(names, b.Name)
			}
		}
		base = "Waiting for busy sessions to finish: " + strings.Join(names, ", ")
	}
	if pending.detail != "" {
		return base + "; " + pending.detail
	}
	return base
}

type profileAccountService interface {
	ProfileCodexAccounts(context.Context, codexAccountRequest, io.Reader, io.Writer, io.Writer) (profileAccountResult, error)
}

func (h harborService) ProfileCodexAccounts(ctx context.Context, req codexAccountRequest, in io.Reader, out, diagnostic io.Writer) (profileAccountResult, error) {
	return profileCodexAccounts(ctx, h, req, in, out, diagnostic)
}

func (req codexAccountRequest) beginCommit(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if req.commit != nil {
		return req.commit()
	}
	return nil
}

func profileCodexAccounts(ctx context.Context, service applicationService, req codexAccountRequest, in io.Reader, out, diagnostic io.Writer) (profileAccountResult, error) {
	result := profileAccountResult{Profile: req.Profile}
	if req.Profile.Client != "codex" {
		return result, ErrProfileUnsupported
	}
	operation := profileAccountMutation
	switch req.Action {
	case "inspect", "usage", "reset":
		operation = profileInspect
	case "prepare-login", "refresh-usage", "login", "switch", "signed-out", "remove":
	default:
		return result, errors.New("unknown account action")
	}
	var projectDir string
	withProfile := func(ctx context.Context, operation profileClientOperation, fn func(profileClientScope) error) error {
		return service.WithProfileClient(ctx, profileClientRequest{Binding: req.Profile}, operation, func(scope profileClientScope) error {
			env := scope.Environment
			result.ProfileName, result.Home = env.ProfileName, env.Home
			if env.Kind == profileExisting && result.Detail == "" {
				result.Detail = "Existing environment: external Codex clients may share this login; Harbor cannot inspect or control them."
			}
			if env.Binding != req.Profile || environmentValue(env.Environment, "CODEX_HOME") != env.Home {
				return ErrProfileIdentity
			}
			projectDir = ""
			for _, s := range scope.Sessions {
				if s.Profile == nil || *s.Profile != req.Profile || s.CLI != "codex" {
					return ErrProfileIdentity
				}
				if s.ID == req.sessionID {
					projectDir = s.WorkingDirectory
				}
			}
			if req.sessionID != "" && projectDir == "" {
				return fmt.Errorf("cannot verify the project directory for Codex session %s", req.sessionID)
			}
			if err := requireCodexFileBackend(ctx, env, req.Action, projectDir); err != nil {
				result.State = "unavailable"
				return err
			}
			return fn(scope)
		})
	}
	var scope profileClientScope
	var inputs []codexUsageInput
	renewalAttempted := false
	var loginEnv profileClientEnvironment
	capture := func(ctx context.Context, current profileClientScope) error {
		scope = current
		auth, err := readProfileAccounts(current.Environment, &result)
		if err != nil {
			return err
		}
		if req.Action == "refresh-usage" && result.State == "expired" && !renewalAttempted {
			renewalAttempted = true
			if err := renewProfileCodexLogin(ctx, current, &result, false, projectDir); err != nil {
				result.RenewalWarning = err.Error()
			}
			auth, err = readProfileAccounts(current.Environment, &result)
			if err != nil {
				return err
			}
		}
		inputs = captureCodexUsage(current.Environment.Home, auth, result.Accounts)
		return nil
	}
	err := withProfile(ctx, operation, func(current profileClientScope) error {
		env := current.Environment
		switch req.Action {
		case "inspect":
			_, err := readProfileAccounts(env, &result)
			return err
		case "prepare-login":
			if _, err := readProfileAccounts(env, &result); err != nil || result.State != "expired" {
				return err
			}
			return renewProfileCodexLogin(ctx, current, &result, false, projectDir)
		case "usage", "refresh-usage", "reset":
			return capture(ctx, current)
		case "remove":
			return removeProfileSavedLogin(ctx, env, req, &result, projectDir)
		case "signed-out":
			return logOutProfileLocally(ctx, current, req, &result, projectDir)
		case "login":
			if req.login == nil {
				loginEnv = env
				return nil
			}
		}
		return switchProfileCodexLogin(ctx, current, req, &result, projectDir)
	})
	if err != nil {
		return result, err
	}
	if loginEnv.Home != "" {
		result.login, err = authorizeCodexLogin(ctx, loginEnv, req.Profile, in, out, diagnostic)
		return result, err
	}
	if req.Action != "usage" && req.Action != "refresh-usage" && req.Action != "reset" {
		return result, nil
	}
	client, err := newCodexUsageClient(ctx, scope.Environment.Environment)
	if err != nil {
		return result, err
	}
	defer client.CloseIdleConnections()
	if req.Action == "reset" {
		for i, row := range result.Accounts {
			if row.Key == req.Selected && inputs[i].err == nil && inputs[i].auth.accessToken != "" {
				input := inputs[i]
				result.ResetOutcome, err = redeemCodexResetCredit(ctx, client, input.auth, func() error {
					return withProfile(ctx, profileInspect, func(latest profileClientScope) error {
						reg, err := readCodexAccountRegistry(latest.Environment.Home)
						if err != nil {
							return err
						}
						if input.path != filepath.Join(latest.Environment.Home, "auth.json") && reg.index(req.Selected) < 0 {
							return errors.New("the saved login is no longer in this Profile")
						}
						return input.auth.verify(input.path)
					})
				})
				return result, err
			}
		}
		return result, errors.New("the selected login has no verified ChatGPT credential")
	}
	fetchCodexAccountUsage(ctx, client, inputs, result.Accounts)
	if req.Action == "refresh-usage" && !renewalAttempted && result.State == "selected" {
		for _, row := range result.Accounts {
			if row.Key != result.Selected || !row.Usage.unauthorized() || row.Usage.Refresh.ErrorCode != "token_expired" {
				continue
			}
			selected := result.Selected
			before := result
			err := withProfile(ctx, profileAccountMutation, func(latest profileClientScope) error {
				if _, err := readProfileAccounts(latest.Environment, &result); err != nil {
					return err
				}
				if result.Selected != selected {
					return errors.New("the current Codex login changed during the usage lookup")
				}
				if err := renewProfileCodexLogin(ctx, latest, &result, true, projectDir); err != nil {
					return err
				}
				return capture(ctx, latest)
			})
			if err != nil {
				result = before
				result.RenewalWarning = err.Error()
			} else {
				fetchCodexAccountUsage(ctx, client, inputs, result.Accounts)
			}
			break
		}
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if req.cacheUsage {
		err = withProfile(ctx, profileAccountMutation, func(latest profileClientScope) error {
			return cacheCodexUsage(ctx, latest.Environment.Home, inputs, result.Accounts)
		})
		if err != nil {
			result.UsageCacheWarning = "Could not save the quota cache: " + err.Error()
		}
	}
	return result, nil
}

func readProfileAccounts(env profileClientEnvironment, result *profileAccountResult) (codexAuthFile, error) {
	reg, err := readCodexAccountRegistry(env.Home)
	if err != nil {
		result.State, result.Selected = "unavailable", ""
		return codexAuthFile{}, err
	}
	auth, err := readCodexAuthFile(filepath.Join(env.Home, "auth.json"))
	if err != nil {
		result.State, result.Selected = "unconfirmed", ""
		return auth, err
	}
	reg.project(auth, result)
	if selected := profileCodexExternalAuth(env); selected != "" {
		result.State, result.Selected = "unconfirmed", ""
		for i := range result.Accounts {
			result.Accounts[i].Active = false
		}
		result.Detail = "The Profile supplies " + selected + ". Review it before choosing Magpie."
	}
	return auth, nil
}

func profileCodexExternalAuth(env profileClientEnvironment) string {
	for _, name := range []string{"CODEX_API_KEY", "CODEX_ACCESS_TOKEN"} {
		if strings.TrimSpace(environmentValue(env.Environment, name)) != "" {
			return name
		}
	}
	for _, name := range []string{"OPENAI_FEDERATION_RULE_ID", "OPENAI_IDENTITY_TOKEN_FILE", "OPENAI_IDENTITY_TOKEN_SOURCE", "OPENAI_SPIFFE_AUDIENCE", "OPENAI_SPIFFE_ID"} {
		for _, entry := range env.Environment {
			if strings.HasPrefix(entry, name+"=") {
				return name
			}
		}
	}
	return ""
}

func removeProfileSavedLogin(ctx context.Context, env profileClientEnvironment, req codexAccountRequest, result *profileAccountResult, projectDir string) error {
	if !validSavedAccountKey(req.Selected) {
		return errors.New("Remove saved login requires one complete account_key")
	}
	if selector := profileCodexExternalAuth(env); selector != "" {
		return fmt.Errorf("cannot verify the current login before removal: this Profile supplies %s", selector)
	}
	unlock, err := lockCodexAuthCommit(ctx, env.Home)
	if err != nil {
		return err
	}
	defer unlock()
	if err := requireCodexFileBackend(ctx, env, req.Action, projectDir); err != nil {
		return err
	}
	reg, err := readCodexAccountRegistry(env.Home)
	if err != nil {
		return err
	}
	auth, err := readCodexAuthFile(filepath.Join(env.Home, "auth.json"))
	if err != nil {
		return err
	}
	if auth.info != nil && auth.row.Key == "" && auth.apiKeyHash == "" {
		return errors.New("the current Codex credential has an unconfirmed identity")
	}
	reg.project(auth, result)
	return removeCodexSavedLogin(ctx, env.Home, req, reg, auth, result)
}

func logOutProfileLocally(ctx context.Context, scope profileClientScope, req codexAccountRequest, result *profileAccountResult, projectDir string) error {
	env := scope.Environment
	if selector := profileCodexExternalAuth(env); selector != "" {
		return fmt.Errorf("local logout requires file-backed authentication; this Profile supplies %s", selector)
	}
	before, err := readProfileAccounts(env, result)
	if err != nil {
		return err
	}
	if req.Selected == "" || req.Selected != before.row.Key {
		return errors.New("the current Codex login changed; review Log out locally again")
	}
	codex, err := profileAccountCodex(env)
	if err != nil {
		return err
	}
	live, err := accountIdleSessions(ctx, scope.Sessions)
	if err != nil {
		return err
	}
	mask, finish, err := prepareStatusLineAccountChange(live)
	if err != nil {
		return fmt.Errorf("prepare the Harbor status line account counters: %w", err)
	}
	cleared, unchanged, err := commitCodexLocalLogout(ctx, env, req.guardPooledCommit(ctx, live), result, mask, projectDir)
	defer func() { finish(result.Sessions, unchanged) }()
	if err != nil {
		_, readErr := readProfileAccounts(env, result)
		if cleared && result.State == "signed-out" {
			result.State = "unconfirmed"
		}
		return errors.Join(err, readErr)
	}
	if current, err := readProfileAccounts(env, result); err != nil || current.info != nil {
		return errors.Join(errors.New("auth.json was cleared, then the current Codex credential changed"), err)
	}

	verifyCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(verifyCtx, codex, append(profilePolicyArguments(env), "login", "status")...)
	cmd.Env, cmd.Dir = env.Environment, env.Home
	status, statusErr := cmd.CombinedOutput()
	if _, err := readProfileAccounts(env, result); err != nil {
		return fmt.Errorf("auth.json was cleared but local sign-out could not be verified: %w", err)
	}
	if result.Selected != "" {
		return errors.New("auth.json was cleared, then the current Codex login changed; the new credential was retained")
	}
	var exit *exec.ExitError
	if result.State != "signed-out" || !errors.As(statusErr, &exit) || exit.ExitCode() != 1 ||
		!slices.Contains(strings.Split(strings.TrimSpace(string(status)), "\n"), "Not logged in") {
		result.State = "unconfirmed"
		return errors.New("auth.json was cleared, but official Codex login status could not verify local sign-out")
	}
	for _, s := range live {
		result.Sessions = append(result.Sessions, applyRunningCodexLogin(verifyCtx, s, *result))
	}
	return nil
}

func switchProfileCodexLogin(ctx context.Context, scope profileClientScope, req codexAccountRequest, result *profileAccountResult, projectDir string) error {
	env := scope.Environment
	if selector := profileCodexExternalAuth(env); selector != "" {
		return fmt.Errorf("account switching requires file-backed authentication; this Profile supplies %s", selector)
	}
	if req.login != nil && (req.login.profile != req.Profile || req.login.key == "") {
		return ErrProfileIdentity
	}
	live, err := accountIdleSessions(ctx, scope.Sessions)
	if err != nil {
		return err
	}
	mask, finish, err := prepareStatusLineAccountChange(live)
	if err != nil {
		return fmt.Errorf("prepare the Harbor status line account counters: %w", err)
	}
	unchanged := false
	defer func() { finish(result.Sessions, unchanged) }()
	selected := req.Selected
	if req.login != nil {
		selected = req.login.key
	}
	if !validSavedAccountKey(selected) {
		return errors.New("switch requires one complete account_key")
	}
	unchanged, err = commitCodexAccountSwitch(ctx, env, req.guardPooledCommit(ctx, live), selected, mask, projectDir)
	initial, readErr := readProfileAccounts(env, result)
	if err != nil || readErr != nil {
		return errors.Join(err, readErr)
	}
	if result.Selected != selected {
		return errors.New("Codex did not confirm the selected login")
	}
	ctx = context.WithoutCancel(ctx)
	if result.State == "expired" && len(live) == 0 {
		return renewProfileCodexLogin(ctx, scope, result, false, projectDir)
	}
	if len(live) == 0 {
		return nil
	}
	var pinned *codexAuthFile
	if slices.ContainsFunc(live, func(s session) bool { return s.CodexPoolGeneration != "" }) {
		var after codexAuthFile
		result.Sessions, after = switchCodexRefreshGroups(live, filepath.Join(env.Home, "auth.json"), selected, initial,
			func(group []session) error { return checkCodexRefreshGroup(ctx, group) },
			func(s session, guard func() error) error {
				return reloadCodexAccount(ctx, s.CodexServerSocket, s.WorkingDirectory, selected, guard, nil)
			})
		pinned = &after
	} else {
		for _, s := range live {
			result.Sessions = append(result.Sessions, applyRunningCodexLogin(ctx, s, *result))
		}
	}
	if err := syncVerifiedCodexLogin(ctx, env, selected, result, projectDir, pinned); err != nil {
		if pinned != nil {
			invalidateCodexAdoptions(result.Sessions)
		}
		return err
	}
	if result.State != "selected" {
		invalidateCodexAdoptions(result.Sessions)
		return errCodexLoginNotRenewed
	}
	return nil
}

func authorizeCodexLogin(ctx context.Context, env profileClientEnvironment, binding profileBinding, in io.Reader, out, diagnostic io.Writer) (*stagedCodexLogin, error) {
	if selector := profileCodexExternalAuth(env); selector != "" {
		return nil, fmt.Errorf("account authorization requires file-backed authentication; this Profile supplies %s", selector)
	}
	codex, err := profileAccountCodex(env)
	if err != nil {
		return nil, err
	}
	home, err := os.MkdirTemp(env.Runtime, "account-login-")
	if err != nil {
		return nil, fmt.Errorf("prepare a private Codex login directory: %w", err)
	}
	login := &stagedCodexLogin{profile: binding, home: home}
	defer func() {
		if login.key == "" {
			login.close()
		}
	}()
	args := append(profilePolicyArguments(env), "-c", `cli_auth_credentials_store="file"`, "login")
	cmd := exec.CommandContext(ctx, codex, args...)
	cmd.Env, cmd.Dir = replaceEnvironment(env.Environment, map[string]*string{"CODEX_HOME": &home}), home
	cmd.Stdin, cmd.Stdout, cmd.Stderr = in, out, diagnostic
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("Codex login cancelled or failed: %w", err)
	}
	auth, err := readCodexAuthFile(filepath.Join(home, "auth.json"))
	if err != nil {
		return nil, err
	}
	if auth.row.Key == "" || (auth.row.Expires != nil && *auth.row.Expires <= time.Now().Unix()) {
		return nil, errors.New("Codex did not confirm a fresh ChatGPT login in the staged home")
	}
	login.key = auth.row.Key
	return login, nil
}

// Recheck pooled windows *under* the credential locks, before even the first
// roster/snapshot write. General activity can lag the foreground Codex turn.
// The original callback marks the point after which UI cancellation is too late.
func (req codexAccountRequest) guardPooledCommit(ctx context.Context, live []session) codexAccountRequest {
	if !slices.ContainsFunc(live, func(s session) bool { return s.CodexPoolGeneration != "" }) {
		return req
	}
	guarded := req
	guarded.commit = func() error {
		// A private sibling shares this Profile's auth.json too. Only native
		// evidence is pool-specific; recheck general activity for all.
		current, err := accountIdleSessions(ctx, live) // fresh agent.list includes launch_pending
		if err != nil {
			return err
		}
		current = slices.DeleteFunc(current, func(s session) bool { return s.CodexPoolGeneration == "" })
		err = checkCodexRefreshPanes(ctx, current)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return err
		}
		return req.beginCommit(ctx) // cancellation still wins during the probe
	}
	return guarded
}

func accountIdleSessions(ctx context.Context, sessions []session) ([]session, error) {
	return checkManagedSessionsIdle(ctx, sessions, "the Profile login was not changed")
}

func checkManagedSessionsIdle(ctx context.Context, sessions []session, refusalSuffix string) ([]session, error) {
	var views []sessionView
	var starting []accountBusySession
	for _, s := range sessions {
		if s.Mode == "magpie" && !joinedCodex(s) {
			continue
		}
		if sessionLaunchPending(s) {
			starting = append(starting, accountBusySession{ID: s.ID, Name: s.Name, State: "starting"})
			continue
		}
		if processGroupActive(s.ProcessGroup) {
			views = append(views, sessionView{session: s})
		}
	}
	if len(views) == 0 {
		if len(starting) > 0 {
			return nil, &accountTurnPending{name: starting[0].Name + " starting", busy: starting}
		}
		return nil, ctx.Err()
	}
	socket, identity, agents, err := herdrAgentSnapshot(ctx)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		if len(starting) > 0 {
			return nil, &accountTurnPending{name: starting[0].Name + " starting", busy: starting}
		}
		return nil, fmt.Errorf("%s: Herdr activity is unavailable; %s", views[0].Name, refusalSuffix)
	}
	observed := make(map[int]herdrAgent)
	byPane := make(map[string]int, len(views))
	for i, v := range views {
		if _, duplicate := byPane[v.HerdrPane]; duplicate {
			byPane[v.HerdrPane] = -1
		} else {
			byPane[v.HerdrPane] = i
		}
	}
	for _, agent := range agents {
		i, ok := byPane[agent.Pane]
		if !ok {
			continue
		}
		if i == -1 {
			i = verifiedForegroundRun(ctx, socket, identity, agent, views) // retain ambiguous-record rejection
		} else if verifiedForegroundRun(ctx, socket, identity, agent, views[i:i+1]) != 0 {
			continue
		}
		if i >= 0 {
			observed[i] = agent
		}
	}
	var live []session
	var unverifiedErr error
	busy := append([]accountBusySession(nil), starting...)
	firstName := ""
	if len(starting) > 0 {
		firstName = starting[0].Name + " starting"
	}
	for index, view := range views {
		if !processGroupActive(view.ProcessGroup) {
			continue
		}
		agent, ok := observed[index]
		if !ok || !agent.LaunchPending && agent.Activity != "idle" && agent.Activity != "done" && agent.Activity != "working" && agent.Activity != "blocked" {
			if unverifiedErr == nil {
				unverifiedErr = fmt.Errorf("%s: Herdr could not verify window activity; %s", view.Name, refusalSuffix)
			}
			continue
		}
		if agent.LaunchPending || agent.Activity == "working" || agent.Activity == "blocked" {
			state := agent.Activity
			if agent.LaunchPending {
				state = "starting"
			}
			busy = append(busy, accountBusySession{ID: view.ID, Name: view.Name, State: state})
			if firstName == "" {
				firstName = view.Name
			}
		}
		live = append(live, view.session)
	}
	if len(busy) > 0 {
		detail := ""
		if unverifiedErr != nil {
			detail = unverifiedErr.Error()
		}
		return nil, &accountTurnPending{name: firstName, busy: busy, detail: detail}
	}
	if unverifiedErr != nil {
		return nil, unverifiedErr
	}
	return live, ctx.Err()
}

func applyRunningCodexLogin(ctx context.Context, s session, result profileAccountResult) accountSessionOutcome {
	outcome := accountSessionOutcome{ID: s.ID, Name: s.Name, State: "not confirmed"}
	switch {
	case !processGroupActive(s.ProcessGroup):
		outcome.State, outcome.Detail = "closed", "The window is no longer running."
	case result.State == "signed-out":
		outcome.Detail = "Live sign-out was not verified."
	case !verifyCodexServer(s):
		outcome.Detail = "No reachable owned App Server. Reopen the same Conversation to use the saved login."
	default:
		check := func() error {
			live, err := accountIdleSessions(ctx, []session{s})
			if err != nil || len(live) != 1 || !verifyCodexServer(s) {
				return errors.New("window is no longer verified idle")
			}
			return nil
		}
		if err := check(); err != nil {
			outcome.Detail = err.Error()
		} else if _, err := refreshCodexAccountWithCheck(ctx, s.CodexServerSocket, s.WorkingDirectory, result.Selected, check); err != nil {
			outcome.Detail = err.Error()
		} else {
			outcome.State, outcome.Detail = "switched", "Selected login verified in this window."
		}
	}
	return outcome
}

func hasSavedAccount(accounts []savedCodexAccount, key string) bool {
	return key != "" && slices.ContainsFunc(accounts, func(account savedCodexAccount) bool { return account.Key == key })
}

func (result *profileAccountResult) selectSavedAccount(key string) bool {
	for _, a := range result.Accounts {
		if a.Active && a.Key == key && a.Key != "" {
			result.Selected = a.Key
			result.State = "selected"
			if a.Expires != nil && *a.Expires <= time.Now().Unix() {
				result.State = "expired"
			}
			return true
		}
	}
	return false
}

// Resolve the native client from the captured environment (honoring Harbor custom/managed overrides).
func profileAccountCodex(env profileClientEnvironment) (string, error) {
	if resolved, err := resolveCodexBinary(env.Environment); err == nil {
		return resolved, nil
	}
	return "", errors.New("native Codex is unavailable in this Profile's tool environment")
}
