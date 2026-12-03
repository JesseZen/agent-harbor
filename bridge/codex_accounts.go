package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

func codexAuthProgram() (string, error) {
	return findCodexAuth(os.Getenv("AGENT_HARBOR_CODEX_AUTH_BIN"))
}

var errCodexLoginNotRenewed = errors.New("Codex could not renew the saved login. Retry when its windows are idle or reauthorize that account in Accounts.")

// Codex permits 45 seconds for the OAuth exchange itself. Allow time to
// initialize the App Server and persist its response before ending the probe.
const codexLoginRenewalTimeout = 55 * time.Second

// Let Codex refresh its own active credential in its bound home. Never copy an
// inactive credential into a second home or redeem its refresh token here.
func renewProfileCodexLogin(ctx context.Context, tool string, scope profileClientScope, result *profileAccountResult, force bool) error {
	selected := result.Selected
	if selected == "" || (result.State != "selected" && result.State != "expired") {
		return ErrProfileIdentity
	}
	live, err := checkManagedSessionsIdle(ctx, scope.Sessions, "retry login renewal when its windows are idle")
	if err != nil {
		return err
	}
	env := scope.Environment
	params := map[string]bool{"refreshToken": force}
	var reply struct {
		Account *struct{ Type string }
	}
	var readErr error
	if len(live) == 0 {
		binary, err := profileAccountCodex(env)
		if err != nil {
			return err
		}
		readErr = withCodexAppServerPipe(ctx, binary, env, env.Home, nil, codexLoginRenewalTimeout, func(rpc *codexConfigPipe) error {
			return rpc.call("account/read", params, &reply)
		})
	} else {
		renewCtx, cancel := context.WithTimeout(ctx, codexLoginRenewalTimeout)
		defer cancel()
		readErr = errCodexLoginNotRenewed
		for _, s := range live {
			if !verifyCodexServer(s) {
				continue
			}
			rpc, err := connectCodexRPC(renewCtx, s.CodexServerSocket)
			if err != nil {
				continue
			}
			defer rpc.conn.CloseNow()
			if err := confirmCodexAccount(renewCtx, rpc, selected); err != nil {
				continue
			}
			if _, err := checkManagedSessionsIdle(renewCtx, scope.Sessions, "retry login renewal when its windows are idle"); err != nil {
				return err
			}
			readErr = rpc.call(renewCtx, "account/read", params, &reply)
			break
		}
	}
	if err := readProfileAccounts(ctx, tool, env, result); err != nil {
		return err
	}
	if result.Selected != selected || result.State != "selected" ||
		(force && (readErr != nil || reply.Account == nil || reply.Account.Type != "chatgpt")) {
		return errCodexLoginNotRenewed
	}
	return nil
}

func refreshProfileCodexUsage(ctx context.Context, tool string, scope profileClientScope, result *profileAccountResult) error {
	env := scope.Environment
	if err := readProfileAccounts(ctx, tool, env, result); err != nil {
		return err
	}
	wasExpired := result.State == "expired"
	if wasExpired {
		// A failed renewal still leaves the other accounts' usage available.
		if err := renewProfileCodexLogin(ctx, tool, scope, result, false); err != nil {
			result.RenewalWarning = err.Error()
		}
	}
	list, err := listProfileAccounts(ctx, tool, env, "--api")
	if err != nil {
		return err
	}
	if !wasExpired && result.State == "selected" && list.Active == result.Selected {
		for _, a := range list.Accounts {
			if a.Key == result.Selected && a.Usage.unauthorized() && a.Usage.Refresh.ErrorCode == "token_expired" {
				if err := renewProfileCodexLogin(ctx, tool, scope, result, true); err != nil {
					result.RenewalWarning = err.Error()
				} else if retried, err := listProfileAccounts(ctx, tool, env, "--api"); err == nil {
					list = retried
				}
				break
			}
		}
	}
	if result.Selected != "" && list.Active != result.Selected {
		return errors.New("The selected login changed during the usage lookup. Refresh Accounts again.")
	}
	result.Accounts = list.Accounts
	if result.State == "signed-out" {
		for i := range result.Accounts {
			result.Accounts[i].Active = false
		}
	}
	return nil
}

type accountQuota struct {
	AccountID  string `json:"accountId"`
	RateLimits struct {
		Primary   *accountWindow `json:"primary"`
		Secondary *accountWindow `json:"secondary"`
	} `json:"rateLimits"`
}
type accountWindow struct {
	UsedPercent float64 `json:"usedPercent"`
	Minutes     int     `json:"windowDurationMins"`
	ResetsAt    int64   `json:"resetsAt"`
}

func quotaSummary(q accountQuota, selected string) string {
	if q.AccountID != "" && !strings.HasSuffix(selected, "::"+q.AccountID) {
		return "Quota unavailable: the returned account does not match the selection."
	}
	var windows []string
	for _, window := range []*accountWindow{q.RateLimits.Primary, q.RateLimits.Secondary} {
		if window == nil {
			continue
		}
		duration := fmt.Sprintf("%d min", window.Minutes)
		switch window.Minutes {
		case 300:
			duration = "5 hours"
		case 10080:
			duration = "weekly"
		case 0:
			duration = "unknown period"
		}
		reset := "unknown"
		if window.ResetsAt > 0 {
			reset = time.Unix(window.ResetsAt, 0).Local().Format("Jan 02 15:04")
		}
		windows = append(windows, fmt.Sprintf("%s: %.0f%% used, resets %s", duration, window.UsedPercent, reset))
	}
	if len(windows) == 0 {
		return "Official quota is currently unavailable."
	}
	if q.AccountID == "" {
		windows = append(windows, "Quota response did not identify its account.")
	}
	return "Official quota: " + strings.Join(windows, "; ")
}

func refreshCodexAccount(s session, selected string) (string, error) {
	if !verifyCodexServer(s) {
		return "", errors.New("the running Codex server could not be verified")
	}
	return refreshCodexAccountSocket(s.CodexServerSocket, s.WorkingDirectory, selected)
}

func refreshCodexAccountSocket(socket, directory, selected string) (string, error) {
	return refreshCodexAccountWithCheck(context.Background(), socket, directory, selected, nil)
}

func refreshCodexAccountWithCheck(ctx context.Context, socket, directory, selected string, check func() error) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	rpc, err := connectCodexRPC(ctx, socket)
	if err != nil {
		return "", err
	}
	defer rpc.conn.CloseNow()
	var started struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
	}
	if err := rpc.call(ctx, "thread/start", map[string]any{"cwd": directory, "ephemeral": true, "config": map[string]any{"features": map[string]bool{"apps": false}}}, &started); err != nil || started.Thread.ID == "" {
		return "", errors.New("could not prepare the Codex account refresh")
	}
	if check != nil {
		if err := check(); err != nil {
			return "", err
		}
	}
	// Codex 0.169 reloads its own auth during this request. This is not an
	// upstream guarantee; verify the resulting identity before reporting it.
	if err := rpc.call(ctx, "app/list", map[string]any{"forceRefetch": true, "threadId": started.Thread.ID}, nil); err != nil {
		return "", err
	}
	if err := confirmCodexAccount(ctx, rpc, selected); err != nil {
		return "", err
	}
	var quota accountQuota
	quotaCtx, quotaCancel := context.WithTimeout(ctx, 5*time.Second)
	defer quotaCancel()
	if err := rpc.call(quotaCtx, "account/rateLimits/read", map[string]bool{"excludeResetCreditDetails": true}, &quota); err != nil {
		return "Official quota is currently unavailable.", nil
	}
	return quotaSummary(quota, selected), nil
}

func confirmCodexAccount(ctx context.Context, rpc *codexRPC, selected string) error {
	var state struct {
		Sessions []struct {
			UserID      string `json:"userId"`
			WorkspaceID string `json:"selectedWorkspaceAccountId"`
			Active      bool   `json:"isActive"`
		} `json:"sessions"`
	}
	if err := rpc.call(ctx, "accountSession/list", map[string]bool{"refreshWorkspaceMetadata": false}, &state); err != nil {
		return err
	}
	for _, account := range state.Sessions {
		if account.Active && account.UserID+"::"+account.WorkspaceID == selected {
			return nil
		}
	}
	return errors.New("Codex did not confirm the selected account")
}

// Kept for source compatibility; mutations require an explicit Profile binding.
func (harborService) CodexAccountAction(action string, stdin io.Reader, stdout, stderr io.Writer) (string, error) {
	return "", errors.New("select a Profile and use its scoped account action; ambient account changes are disabled")
}
