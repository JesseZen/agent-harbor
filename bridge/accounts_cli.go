package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"strings"
	"time"

	"github.com/charmbracelet/x/term"
)

const accountsUsageText = `usage: accounts <list|switch|remove|import-agy> [flags]
  accounts list [--profile PROFILE_ID | --session SESSION_ID] [--usage] [--json]
  accounts switch (--profile PROFILE_ID | --session SESSION_ID) ACCOUNT_KEY --yes [--json]
  accounts remove (--profile PROFILE_ID | --session SESSION_ID) ACCOUNT_KEY --yes [--json]
  accounts import-agy --file FILE [--oauth-client FILE] [--email EMAIL] --yes [--json]`

type accountCLIEntry struct {
	AccountKey        string   `json:"account_key"`
	Alias             string   `json:"alias,omitempty"`
	Email             string   `json:"email,omitempty"`
	Workspace         string   `json:"workspace,omitempty"`
	Plan              string   `json:"plan,omitempty"`
	Active            bool     `json:"active"`
	UsageAvailable    *bool    `json:"usage_available,omitempty"`
	RefreshStatus     string   `json:"refresh_status,omitempty"`
	UsageHTTPStatus   int      `json:"usage_http_status,omitempty"`
	UsageErrorCode    string   `json:"usage_error_code,omitempty"`
	ResetDetailsError string   `json:"reset_details_error,omitempty"`
	WorkspaceError    string   `json:"workspace_error,omitempty"`
	Rem5h             *float64 `json:"rem_5h,omitempty"`
	Rem7d             *float64 `json:"rem_7d,omitempty"`
	Resets5hAt        string   `json:"resets_5h_at,omitempty"`
	Resets7dAt        string   `json:"resets_7d_at,omitempty"`
	QuotaExhausted    bool     `json:"quota_exhausted,omitempty"`
}

type accountListOutput struct {
	ProfileID      string            `json:"profile_id"`
	ProfileName    string            `json:"profile_name"`
	State          string            `json:"state"`
	Selected       string            `json:"selected,omitempty"`
	UsageRequested bool              `json:"usage_requested,omitempty"`
	UsageWarning   string            `json:"usage_warning,omitempty"`
	Detail         string            `json:"detail,omitempty"`
	Accounts       []accountCLIEntry `json:"accounts"`
}

type accountSwitchSessionOutput struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	State  string `json:"state"`
	Detail string `json:"detail,omitempty"`
}

type accountSwitchOutput struct {
	Switched      bool                         `json:"switched"`
	ProfileID     string                       `json:"profile_id"`
	ProfileName   string                       `json:"profile_name,omitempty"`
	State         string                       `json:"state,omitempty"`
	Selected      string                       `json:"selected,omitempty"`
	Account       *accountCLIEntry             `json:"account,omitempty"`
	Sessions      []accountSwitchSessionOutput `json:"sessions,omitempty"`
	BlockedReason string                       `json:"blocked_reason,omitempty"`
	BusySessions  []accountBusySession         `json:"busy_sessions,omitempty"`
	Detail        string                       `json:"detail,omitempty"`
}

func accountsCommand(args []string) error {
	return runAccountsCommand(args, os.Stdout)
}

func runAccountsCommand(args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return errors.New(accountsUsageText)
	}
	switch args[0] {
	case "-h", "--help":
		fmt.Fprintln(stdout, accountsUsageText)
		return nil
	case "list":
		return runAccountsListCommand(args[1:], stdout)
	case "switch", "remove":
		return runAccountsMutationCommand(args[0], args[1:], stdout)
	case "import-agy":
		flags := args[1:]
		if len(flags) == 1 && flags[0] == "--prompt" {
			if !term.IsTerminal(os.Stdin.Fd()) {
				return errors.New("Antigravity import prompts require a terminal; use --file and --yes instead")
			}
			var err error
			flags, err = promptAGYImport(os.Stdin, stdout)
			if err != nil {
				return err
			}
		}
		return runAGYImportCommand(flags, stdout, activateAGYImport)
	default:
		return fmt.Errorf("unknown accounts subcommand %q\n%s", args[0], accountsUsageText)
	}
}

func resolveCodexAccountBinding(profileID, sessionID string, allowDefault bool) (profileBinding, string, error) {
	profileID = strings.TrimSpace(profileID)
	sessionID = strings.TrimSpace(sessionID)
	if profileID != "" && sessionID != "" {
		return profileBinding{}, "", errors.New("--profile and --session cannot be used together")
	}
	if profileID != "" {
		b, err := findProfileBinding(profileID, "codex")
		if err != nil {
			return profileBinding{}, "", fmt.Errorf("Codex Profile %q not available: %w", profileID, err)
		}
		return b, "", nil
	}
	if sessionID != "" {
		if !validID(sessionID) {
			return profileBinding{}, "", errors.New("invalid --session ID")
		}
		v, err := appService.Get(sessionID)
		if err != nil {
			return profileBinding{}, "", err
		}
		if v.CLI != "codex" {
			return profileBinding{}, "", fmt.Errorf("session %s uses client %q; accounts CLI supports Codex Profiles only", sessionID, v.CLI)
		}
		if v.Profile == nil || v.Profile.Client != "codex" {
			return profileBinding{}, "", fmt.Errorf("session %s has no bound Codex Profile", sessionID)
		}
		return *v.Profile, sessionID, nil
	}
	if !allowDefault {
		return profileBinding{}, "", errors.New("explicit --profile PROFILE_ID or --session SESSION_ID is required")
	}
	// 1. Prefer the calling Harbor session's bound Codex Profile when inside a Codex session.
	// If the current session is an unbound legacy Codex session, refuse rather than silently querying another Profile.
	if curID, err := resolveCurrentHarborSessionID(); err == nil && validID(curID) {
		if v, err := appService.Get(curID); err == nil && v.CLI == "codex" {
			if v.Profile == nil || v.Profile.Client != "codex" {
				return profileBinding{}, "", fmt.Errorf("current Codex session %s has no bound Codex Profile; pass --profile PROFILE_ID", curID)
			}
			return *v.Profile, curID, nil
		}
	}
	// 2. Read-only lookup of the workspace's selected/existing Codex Profile (never provision via EnsureProfiles).
	if _, isReal := appService.(harborService); isReal {
		var resolved *profileBinding
		_ = withProfiles(false, func(r *profileRegistry) (bool, error) {
			if r.SelectedID != "" {
				for _, p := range r.Profiles {
					if p.ID == r.SelectedID {
						if b, err := bindingOf(p, "codex"); err == nil {
							resolved = &b
							return false, nil
						}
					}
				}
			}
			for _, p := range r.Profiles {
				if b, err := bindingOf(p, "codex"); err == nil {
					resolved = &b
					return false, nil
				}
			}
			return false, nil
		})
		if resolved != nil {
			return *resolved, "", nil
		}
		return profileBinding{}, "", errors.New("no existing Codex Profile found; pass --profile PROFILE_ID or --session SESSION_ID")
	}
	if all, err := appService.Profiles(); err == nil {
		for _, p := range all {
			if b, err := bindingOf(p, "codex"); err == nil {
				return b, "", nil
			}
		}
	}
	return profileBinding{}, "", errors.New("no Codex Profile available; pass --profile PROFILE_ID or --session SESSION_ID")
}

func remainingPercentFromUsed(w *savedUsageWindow) (rounded *float64, rawRemaining *float64, reset string) {
	if w == nil || w.UsedPercent == nil {
		return nil, nil, ""
	}
	raw := 100.0 - *w.UsedPercent
	if raw < 0 {
		raw = 0
	}
	if raw > 100 {
		raw = 100
	}
	r := math.Round(raw*10) / 10
	if w.ResetsAt > 0 {
		reset = time.Unix(w.ResetsAt, 0).UTC().Format(time.RFC3339)
	}
	return &r, &raw, reset
}

func buildAccountCLIEntry(a savedCodexAccount, usageRequested bool) accountCLIEntry {
	entry := accountCLIEntry{
		AccountKey: a.Key,
		Alias:      a.Alias,
		Email:      a.Email,
		Workspace:  a.Workspace,
		Plan:       a.Plan,
		Active:     a.Active,
	}
	if usageRequested {
		avail := false
		entry.UsageAvailable = &avail
	}
	if a.Usage == nil {
		if usageRequested {
			entry.RefreshStatus = "unavailable"
		}
		return entry
	}
	entry.RefreshStatus = a.Usage.Refresh.Status
	entry.UsageHTTPStatus = a.Usage.Refresh.HTTPStatus
	entry.UsageErrorCode = a.Usage.Refresh.ErrorCode
	entry.ResetDetailsError = a.Usage.ResetError
	entry.WorkspaceError = a.Usage.WorkspaceError
	if a.Usage.current() {
		avail := true
		entry.UsageAvailable = &avail
		var raw5h, raw7d *float64
		// Map windows by window_minutes (matching Accounts TUI: 300=5h, 10080=7d)
		// so weekly-only accounts with 10080 in Primary are not mislabeled as 5h.
		for idx, w := range []*savedUsageWindow{a.Usage.Primary, a.Usage.Secondary} {
			if w == nil || w.UsedPercent == nil {
				continue
			}
			rem, raw, reset := remainingPercentFromUsed(w)
			switch w.Minutes {
			case 300:
				entry.Rem5h, raw5h, entry.Resets5hAt = rem, raw, reset
			case 10080:
				entry.Rem7d, raw7d, entry.Resets7dAt = rem, raw, reset
			case 0:
				if idx == 0 && entry.Rem5h == nil {
					entry.Rem5h, raw5h, entry.Resets5hAt = rem, raw, reset
				} else if idx == 1 && entry.Rem7d == nil {
					entry.Rem7d, raw7d, entry.Resets7dAt = rem, raw, reset
				}
			}
		}
		// Compute exhaustion from the unrounded remainder so tiny positive values (e.g. 0.04%) do not round to 0%.
		if (raw5h != nil && *raw5h <= 0) || (raw7d != nil && *raw7d <= 0) {
			entry.QuotaExhausted = true
		}
	} else if usageRequested && entry.RefreshStatus == "" {
		entry.RefreshStatus = "stale"
	}
	return entry
}

func runAccountsListCommand(args []string, stdout io.Writer) error {
	var (
		profileID  string
		sessionID  string
		fetchUsage bool
		jsonOutput bool
	)
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "-h" || arg == "--help":
			fmt.Fprintln(stdout, accountsUsageText)
			return nil
		case arg == "--usage":
			fetchUsage = true
		case arg == "--json":
			jsonOutput = true
		case arg == "--profile":
			if i+1 >= len(args) {
				return errors.New("--profile requires a Profile ID")
			}
			i++
			profileID = args[i]
		case strings.HasPrefix(arg, "--profile="):
			profileID = strings.TrimPrefix(arg, "--profile=")
		case arg == "--session":
			if i+1 >= len(args) {
				return errors.New("--session requires a session ID")
			}
			i++
			sessionID = args[i]
		case strings.HasPrefix(arg, "--session="):
			sessionID = strings.TrimPrefix(arg, "--session=")
		default:
			return fmt.Errorf("unknown argument %q\n%s", arg, accountsUsageText)
		}
	}
	binding, scopedSession, err := resolveCodexAccountBinding(profileID, sessionID, true)
	if err != nil {
		return err
	}
	accountSvc, ok := appService.(profileAccountService)
	if !ok {
		return errors.New("account service unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	inspected, err := accountSvc.ProfileCodexAccounts(ctx, codexAccountRequest{Profile: binding, sessionID: scopedSession, Action: "inspect"}, nil, io.Discard, io.Discard)
	if err != nil {
		return err
	}
	usageByKey := map[string]savedCodexAccount{}
	usageWarning := ""
	if fetchUsage {
		usageRes, usageErr := accountSvc.ProfileCodexAccounts(ctx, codexAccountRequest{Profile: binding, sessionID: scopedSession, Action: "usage"}, nil, io.Discard, io.Discard)
		if usageErr != nil {
			usageWarning = "live usage refresh failed: " + usageErr.Error()
		} else {
			for _, ua := range usageRes.Accounts {
				if ua.Key != "" {
					usageByKey[ua.Key] = ua
				}
			}
		}
	}
	entries := make([]accountCLIEntry, 0, len(inspected.Accounts))
	for _, a := range inspected.Accounts {
		if fetchUsage {
			batch := usageByKey[a.Key]
			a.Usage = batch.Usage
			if batch.Plan != "" {
				a.Plan = batch.Plan
			}
			if batch.Workspace != "" {
				a.Workspace = batch.Workspace
			}
		}
		entries = append(entries, buildAccountCLIEntry(a, fetchUsage))
	}
	out := accountListOutput{
		ProfileID:      binding.ProfileID,
		ProfileName:    inspected.ProfileName,
		State:          inspected.State,
		Selected:       inspected.Selected,
		UsageRequested: fetchUsage,
		UsageWarning:   usageWarning,
		Detail:         inspected.Detail,
		Accounts:       entries,
	}
	if jsonOutput {
		return json.NewEncoder(stdout).Encode(out)
	}
	fmt.Fprintf(stdout, "Profile  %s (%s)\nState    %s\n", out.ProfileName, out.ProfileID, out.State)
	if out.Selected != "" {
		fmt.Fprintf(stdout, "Selected %s\n", out.Selected)
	}
	if out.Detail != "" {
		fmt.Fprintf(stdout, "Note     %s\n", out.Detail)
	}
	if out.UsageWarning != "" {
		fmt.Fprintf(stdout, "Warning  %s\n", out.UsageWarning)
	}
	if len(out.Accounts) == 0 {
		fmt.Fprintln(stdout, "No saved Codex accounts in this Profile.")
		return nil
	}
	fmt.Fprintln(stdout)
	for _, a := range out.Accounts {
		mark := " "
		if a.Active {
			mark = "*"
		}
		label := a.Alias
		if label == "" {
			label = a.Email
		}
		if label == "" {
			label = a.AccountKey
		}
		fmt.Fprintf(stdout, "%s %s  key=%s", mark, label, a.AccountKey)
		if a.Plan != "" {
			fmt.Fprintf(stdout, "  plan=%s", a.Plan)
		}
		if fetchUsage {
			if a.UsageAvailable != nil && *a.UsageAvailable {
				if a.Rem5h != nil {
					fmt.Fprintf(stdout, "  5h=%.0f%%", *a.Rem5h)
				}
				if a.Rem7d != nil {
					fmt.Fprintf(stdout, "  7d=%.0f%%", *a.Rem7d)
				}
				if a.QuotaExhausted {
					fmt.Fprint(stdout, "  [EXHAUSTED]")
				}
			} else if a.UsageHTTPStatus != 0 {
				fmt.Fprintf(stdout, "  usage=unavailable(HTTP %d)", a.UsageHTTPStatus)
			} else {
				fmt.Fprintf(stdout, "  usage=unavailable(%s)", a.RefreshStatus)
			}
		}
		fmt.Fprintln(stdout)
	}
	return nil
}

func runAccountsMutationCommand(action string, args []string, stdout io.Writer) error {
	var (
		profileID  string
		sessionID  string
		yes        bool
		jsonOutput bool
		positional []string
	)
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "-h" || arg == "--help":
			fmt.Fprintln(stdout, accountsUsageText)
			return nil
		case arg == "--yes":
			yes = true
		case arg == "--json":
			jsonOutput = true
		case arg == "--profile":
			if i+1 >= len(args) {
				return errors.New("--profile requires a Profile ID")
			}
			i++
			profileID = args[i]
		case strings.HasPrefix(arg, "--profile="):
			profileID = strings.TrimPrefix(arg, "--profile=")
		case arg == "--session":
			if i+1 >= len(args) {
				return errors.New("--session requires a session ID")
			}
			i++
			sessionID = args[i]
		case strings.HasPrefix(arg, "--session="):
			sessionID = strings.TrimPrefix(arg, "--session=")
		case strings.HasPrefix(arg, "-"):
			return fmt.Errorf("unknown flag %q\n%s", arg, accountsUsageText)
		default:
			positional = append(positional, arg)
		}
	}
	if len(positional) != 1 || strings.TrimSpace(positional[0]) == "" {
		return errors.New(accountsUsageText)
	}
	if !yes {
		if action == "remove" {
			return errors.New("removing a saved Codex login requires explicit confirmation; pass --yes")
		}
		return errors.New("switching a Profile's Codex account requires explicit confirmation; pass --yes")
	}
	selectedKey := positional[0]
	if action == "remove" && !validSavedAccountKey(selectedKey) {
		return errors.New("accounts remove requires one complete account_key from accounts list")
	}
	binding, scopedSession, err := resolveCodexAccountBinding(profileID, sessionID, false)
	if err != nil {
		return err
	}
	accountSvc, ok := appService.(profileAccountService)
	if !ok {
		return errors.New("account service unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), codexLoginRenewalTimeout+30*time.Second)
	defer cancel()
	selectedKey = strings.TrimSpace(selectedKey)
	res, err := accountSvc.ProfileCodexAccounts(ctx, codexAccountRequest{Profile: binding, sessionID: scopedSession, Action: action, Selected: selectedKey}, nil, io.Discard, io.Discard)
	if action == "remove" {
		if jsonOutput {
			output := struct {
				Removed      bool   `json:"removed"`
				AccountKey   string `json:"account_key"`
				ProfileID    string `json:"profile_id"`
				ProfileName  string `json:"profile_name,omitempty"`
				State        string `json:"state,omitempty"`
				Selected     string `json:"selected,omitempty"`
				Error        string `json:"error,omitempty"`
				ErrorMessage string `json:"error_message,omitempty"`
				codexAccountRemoval
			}{Removed: err == nil, AccountKey: selectedKey, ProfileID: binding.ProfileID,
				ProfileName: res.ProfileName, State: res.State, Selected: res.Selected}
			if res.Removal != nil {
				output.codexAccountRemoval = *res.Removal
			}
			if err != nil {
				output.Error = err.Error()
				output.ErrorMessage = err.Error()
			}
			return errors.Join(err, json.NewEncoder(stdout).Encode(output))
		}
		if err == nil {
			fmt.Fprintf(stdout, "Removed saved login %s from Profile %s (%s)\n", selectedKey, res.ProfileName, binding.ProfileID)
		}
		return err
	}
	if err != nil {
		if jsonOutput {
			var busy []accountBusySession
			var pending *accountTurnPending
			if errors.As(err, &pending) {
				busy = pending.busy
				if len(busy) == 0 && pending.name != "" {
					busy = []accountBusySession{{Name: pending.name, State: "busy"}}
				}
			}
			_ = json.NewEncoder(stdout).Encode(accountSwitchOutput{
				Switched:      false,
				ProfileID:     binding.ProfileID,
				ProfileName:   res.ProfileName,
				Selected:      selectedKey,
				BlockedReason: err.Error(),
				BusySessions:  busy,
			})
		}
		return err
	}
	var selectedEntry *accountCLIEntry
	for _, a := range res.Accounts {
		if a.Key == res.Selected || a.Active {
			e := buildAccountCLIEntry(a, false)
			selectedEntry = &e
			break
		}
	}
	sessionOuts := make([]accountSwitchSessionOutput, 0, len(res.Sessions))
	for _, s := range res.Sessions {
		sessionOuts = append(sessionOuts, accountSwitchSessionOutput{
			ID:     s.ID,
			Name:   s.Name,
			State:  s.State,
			Detail: s.Detail,
		})
	}
	out := accountSwitchOutput{
		Switched:    true,
		ProfileID:   binding.ProfileID,
		ProfileName: res.ProfileName,
		State:       res.State,
		Selected:    res.Selected,
		Account:     selectedEntry,
		Sessions:    sessionOuts,
		Detail:      res.Detail,
	}
	if jsonOutput {
		return json.NewEncoder(stdout).Encode(out)
	}
	fmt.Fprintf(stdout, "Switched Profile %s (%s) to %s\n", out.ProfileName, out.ProfileID, out.Selected)
	for _, s := range out.Sessions {
		fmt.Fprintf(stdout, "  Session %s (%s): %s — %s\n", s.Name, s.ID, s.State, s.Detail)
	}
	return nil
}
