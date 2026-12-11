package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
)

const sessionsUsageText = `usage: sessions [flags]
  --json               output compact JSON summary array (add --full for full sessionView)
  --full               with --json, output full sessionView objects
  --all                include archived sessions (hidden by default)
  --running            only show running sessions
  --health STATUS      filter by health: ready | needs_review | not_checked
  --client KIND        filter by client kind (codex, agy, claude, ...)
  --dir PATH           filter by working directory
  --parent SESSION_ID  filter by direct parent session ID
  --query TEXT         search session metadata and conversation content
  --limit N            return at most N sessions (N > 0)
  -h, --help           show this help`

const showUsageText = `usage: show [--json] SESSION_ID
  --json       output full sessionView JSON
  -h, --help   show this help`

type sessionSummary struct {
	ID                string     `json:"id"`
	Name              string     `json:"name"`
	CLI               string     `json:"cli"`
	Mode              string     `json:"mode"`
	Profile           string     `json:"profile,omitempty"`
	ProfileID         string     `json:"profile_id,omitempty"`
	WorkingDirectory  string     `json:"working_directory"`
	ParentID          string     `json:"parent_session_id,omitempty"`
	RootID            string     `json:"root_session_id,omitempty"`
	Role              string     `json:"role,omitempty"`
	Running           bool       `json:"running"`
	External          bool       `json:"external,omitempty"`
	Archived          bool       `json:"archived,omitempty"`
	Status            string     `json:"status"`
	AgentStatus       string     `json:"agent_status,omitempty"`
	Health            string     `json:"health"`
	Reason            string     `json:"reason,omitempty"`
	DiscoveryWarning  string     `json:"discovery_warning,omitempty"`
	HerdrPane         string     `json:"herdr_pane,omitempty"`
	HerdrTab          string     `json:"herdr_tab,omitempty"`
	ConversationID    string     `json:"conversation_id,omitempty"`
	ConflictingID     string     `json:"conflicting_id,omitempty"`
	Model             string     `json:"model,omitempty"`
	QuotaExhausted    bool       `json:"quota_exhausted,omitempty"`
	Rem5h             *float64   `json:"rem_5h,omitempty"`
	CreatedAt         time.Time  `json:"created_at,omitzero"`
	LastActivityAt    *time.Time `json:"last_activity_at,omitempty"`
	MetadataUpdatedAt *time.Time `json:"metadata_updated_at,omitempty"`
}

func sessionDisplayModel(v sessionView) string {
	switch v.CLI {
	case "codex":
		if v.CodexStatus != nil && v.CodexStatus.Model != nil && v.CodexStatus.Model.ID != "" {
			return v.CodexStatus.Model.ID
		}
		return v.MagpieModel
	case agyClient:
		if v.AGYOptions != nil && v.AGYOptions.Model != "" {
			return v.AGYOptions.Model
		}
		if v.AGYStatus != nil && v.AGYStatus.Model != nil {
			if v.AGYStatus.Model.ID != "" {
				return v.AGYStatus.Model.ID
			}
			return v.AGYStatus.Model.DisplayName
		}
	case claudeClient:
		return v.MagpieModel
	}
	return v.MagpieModel
}

func sessionQuotaInfo(v sessionView) (exhausted bool, rem5h *float64) {
	if v.CLI != "codex" || v.CodexStatus == nil {
		return false, nil
	}
	exhausted = v.CodexStatus.QuotaExhausted()
	refTime := v.CodexStatus.UpdatedAt
	if v.CodexStatus.Billing.QuotaUpdatedAt != nil && !v.CodexStatus.Billing.QuotaUpdatedAt.IsZero() {
		refTime = *v.CodexStatus.Billing.QuotaUpdatedAt
	}
	if v.CodexStatus.Billing.Rem5h != nil && !refTime.IsZero() && time.Since(refTime) <= codexQuotaFreshnessWindow {
		val := *v.CodexStatus.Billing.Rem5h
		rem5h = &val
	}
	return exhausted, rem5h
}

func sessionDisplayPane(v sessionView) string {
	if v.HerdrPane != "" {
		return v.HerdrPane
	}
	if v.Conversation != nil && v.Conversation.Pane != "" {
		return v.Conversation.Pane
	}
	return ""
}

func buildSessionSummary(v sessionView) sessionSummary {
	exhausted, rem5h := sessionQuotaInfo(v)
	conflictID := ""
	if ref := sessionConflictingReference(v.session); ref != nil {
		conflictID = ref.Value
	}
	health := v.Health
	if health == "" {
		if v.External {
			if v.Reason != "" {
				health = "needs_review"
			} else {
				health = "not_checked"
			}
		} else if v.Reason != "" {
			health = "needs_review"
		} else {
			health = "ready"
		}
	}
	profileID := ""
	if v.Profile != nil {
		profileID = v.Profile.ProfileID
	}
	prof := ""
	if !v.External {
		prof = profileLabel(v.Profile)
	}
	return sessionSummary{
		ID:                v.ID,
		Name:              v.Name,
		CLI:               v.CLI,
		Mode:              v.Mode,
		Profile:           prof,
		ProfileID:         profileID,
		WorkingDirectory:  v.WorkingDirectory,
		ParentID:          v.ParentID,
		RootID:            v.RootID,
		Role:              v.Role,
		Running:           v.Running,
		External:          v.External,
		Archived:          v.Archived,
		Status:            v.Status,
		AgentStatus:       v.Runtime.Activity,
		Health:            health,
		Reason:            v.Reason,
		DiscoveryWarning:  v.DiscoveryWarning,
		HerdrPane:         sessionDisplayPane(v),
		HerdrTab:          v.HerdrTab,
		ConversationID:    sessionConversationID(v.session),
		ConflictingID:     conflictID,
		Model:             sessionDisplayModel(v),
		QuotaExhausted:    exhausted,
		Rem5h:             rem5h,
		CreatedAt:         v.CreatedAt,
		LastActivityAt:    v.LastActivityAt,
		MetadataUpdatedAt: v.MetadataUpdatedAt,
	}
}

func sessionsCommand(args []string) error {
	return runSessionsCommand(args, os.Stdout)
}

func runSessionsCommand(args []string, stdout io.Writer) error {
	var (
		jsonOutput bool
		fullOutput bool
		filter     sessionListFilter
	)
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "-h" || arg == "--help":
			fmt.Fprintln(stdout, sessionsUsageText)
			return nil
		case arg == "--json":
			jsonOutput = true
		case arg == "--full":
			fullOutput = true
		case arg == "--all":
			filter.IncludeArchived = true
		case arg == "--running":
			filter.RunningOnly = true
		case arg == "--health":
			if i+1 >= len(args) {
				return errors.New("--health requires a value (ready | needs_review | not_checked)")
			}
			i++
			filter.Health = args[i]
		case strings.HasPrefix(arg, "--health="):
			filter.Health = strings.TrimPrefix(arg, "--health=")
		case arg == "--client":
			if i+1 >= len(args) {
				return errors.New("--client requires a value")
			}
			i++
			filter.Client = args[i]
		case strings.HasPrefix(arg, "--client="):
			filter.Client = strings.TrimPrefix(arg, "--client=")
		case arg == "--dir":
			if i+1 >= len(args) {
				return errors.New("--dir requires a value")
			}
			i++
			filter.Directory = args[i]
		case strings.HasPrefix(arg, "--dir="):
			filter.Directory = strings.TrimPrefix(arg, "--dir=")
		case arg == "--parent":
			if i+1 >= len(args) {
				return errors.New("--parent requires a session ID")
			}
			i++
			filter.ParentID = args[i]
		case strings.HasPrefix(arg, "--parent="):
			filter.ParentID = strings.TrimPrefix(arg, "--parent=")
		case arg == "--query":
			if i+1 >= len(args) || strings.HasPrefix(args[i+1], "--") || args[i+1] == "-h" {
				return errors.New("--query requires a value")
			}
			i++
			filter.Query = args[i]
		case strings.HasPrefix(arg, "--query="):
			filter.Query = strings.TrimPrefix(arg, "--query=")
		case arg == "--limit":
			if i+1 >= len(args) {
				return errors.New("--limit requires a positive integer")
			}
			i++
			n, err := strconv.Atoi(args[i])
			if err != nil || n <= 0 {
				return errors.New("--limit must be a positive integer")
			}
			filter.Limit = n
		case strings.HasPrefix(arg, "--limit="):
			n, err := strconv.Atoi(strings.TrimPrefix(arg, "--limit="))
			if err != nil || n <= 0 {
				return errors.New("--limit must be a positive integer")
			}
			filter.Limit = n
		default:
			return fmt.Errorf("unknown argument %q\n%s", arg, sessionsUsageText)
		}
	}
	if fullOutput && !jsonOutput {
		return errors.New("--full requires --json")
	}
	if filter.Health != "" {
		switch strings.ToLower(strings.TrimSpace(filter.Health)) {
		case "ready", "needs_review", "not_checked":
			filter.Health = strings.ToLower(strings.TrimSpace(filter.Health))
		default:
			return fmt.Errorf("invalid --health %q (expected ready, needs_review, or not_checked)", filter.Health)
		}
	}
	if filter.ParentID != "" && !validID(filter.ParentID) {
		return errors.New("invalid --parent session ID")
	}

	var (
		sessions []sessionView
		err      error
	)
	if real, ok := appService.(interface {
		listFiltered(context.Context, sessionListFilter) ([]sessionView, error)
	}); ok {
		sessions, err = real.listFiltered(context.Background(), filter)
	} else {
		sessions, err = listFilteredFallback(filter)
	}
	if err != nil {
		return err
	}
	for i := range sessions {
		sessions[i] = presentSessionIdentity(sessions[i])
	}
	if jsonOutput {
		if fullOutput {
			if sessions == nil {
				sessions = []sessionView{}
			}
			return json.NewEncoder(stdout).Encode(sessions)
		}
		summaries := make([]sessionSummary, 0, len(sessions))
		for _, s := range sessions {
			summaries = append(summaries, buildSessionSummary(s))
		}
		return json.NewEncoder(stdout).Encode(summaries)
	}
	if len(sessions) == 0 {
		fmt.Fprintln(stdout, "No matching sessions.")
		return nil
	}
	for _, s := range sessions {
		fmt.Fprintf(stdout, "Session  %q\n  Name       %q\n", s.ID, s.Name)
		if s.Role != "" {
			fmt.Fprintf(stdout, "  Role       %q\n", "@"+s.Role)
		}
		if s.ParentID != "" {
			fmt.Fprintf(stdout, "  Parent     %q\n", s.ParentID)
		}
		fmt.Fprintf(stdout, "  Directory  %q\n  CLI        %q\n  Connection %q\n  Status     %q\n", s.WorkingDirectory, s.CLI, s.Mode, s.Status)
		fmt.Fprintf(stdout, "  Profile    %q\n", profileLabel(s.Profile))
		if pane := sessionDisplayPane(s); pane != "" {
			fmt.Fprintf(stdout, "  Pane       %s\n", pane)
		}
		if s.DiscoveryWarning != "" {
			fmt.Fprintln(stdout, "  Warning    "+s.DiscoveryWarning)
		}
		if s.Reason != "" {
			fmt.Fprintf(stdout, "  Health     %q\n  Reason     %q\n", "Needs attention", s.Reason)
		}
		if s.Mode == "magpie" {
			fmt.Fprintf(stdout, "  Instance   %q\n  Address    %q\n  Model      %q\n", s.InstanceID, s.MagpieURL, s.MagpieModel)
		} else if model := sessionDisplayModel(s); model != "" {
			fmt.Fprintf(stdout, "  Model      %q\n", model)
		}
		savedID := sessionConversationID(s.session)
		conflict := sessionConflictingReference(s.session)
		if conflict != nil {
			if savedID != "" {
				fmt.Fprintf(stdout, "  Saved ID    %s\n", savedID)
			}
			fmt.Fprintf(stdout, "  Conflict ID %s\n", conflict.Value)
		} else if savedID != "" {
			fmt.Fprintf(stdout, "  Conversation %s\n", savedID)
		}
		if exhausted, _ := sessionQuotaInfo(s); exhausted {
			fmt.Fprintln(stdout, "  Quota      exhausted (5h/7d limit reached)")
		}
		fmt.Fprintln(stdout)
	}
	return nil
}

func listFilteredFallback(filter sessionListFilter) ([]sessionView, error) {
	all, err := appService.List()
	if err != nil {
		return nil, err
	}
	return filterSessionViews(context.Background(), all, filter, classifyCLIViewHealth), nil
}

func showCommand(args []string) error {
	return runShowCommand(args, os.Stdout)
}

func runShowCommand(args []string, stdout io.Writer) error {
	var (
		jsonOutput bool
		positional []string
	)
	for _, arg := range args {
		switch arg {
		case "-h", "--help":
			fmt.Fprintln(stdout, showUsageText)
			return nil
		case "--json":
			jsonOutput = true
		default:
			if strings.HasPrefix(arg, "-") {
				return fmt.Errorf("unknown flag %q\n%s", arg, showUsageText)
			}
			positional = append(positional, arg)
		}
	}
	if len(positional) != 1 {
		return errors.New(showUsageText)
	}
	id := strings.TrimSpace(positional[0])
	if !validID(id) && !strings.HasPrefix(id, "external:") {
		return errors.New("invalid session ID")
	}
	read := appService.Get
	if workspace, ok := appService.(workspaceAppService); ok {
		read = workspace.sessionForShow
	}
	view, err := read(id)
	if err != nil {
		return err
	}
	view = presentSessionIdentity(view)
	if !view.External && view.Reason == "" && (view.Health == "" || view.Health == "not_checked") {
		view.Health = "ready"
	}
	if jsonOutput {
		return json.NewEncoder(stdout).Encode(view)
	}
	return writeSessionShowText(stdout, view)
}

// Project verification for CLI output without changing user history. The
// workspace service and the TUI still use the original record for approvals.
func presentSessionIdentity(view sessionView) sessionView {
	if !retiredCodexIdentity(view.session) {
		return view
	}
	view.Health, view.Recovery, view.Reason = "needs_review", "needs_review", retiredCodexIdentityWarning
	view.Runtime.Associated = false
	if view.Conversation != nil {
		c := *view.Conversation
		c.Provenance = "retired-experiment"
		if c.Status == "observed" {
			c.Status = "initial_unverified"
		}
		view.Conversation = &c
	}
	return view
}

func writeSessionShowText(w io.Writer, v sessionView) error {
	fmt.Fprintln(w, "Session")
	fmt.Fprintf(w, "  ID           %s\n", v.ID)
	fmt.Fprintf(w, "  Name         %s\n", v.Name)
	fmt.Fprintf(w, "  CLI          %s\n", v.CLI)
	fmt.Fprintf(w, "  Connection   %s\n", v.Mode)
	if !v.External {
		fmt.Fprintf(w, "  Profile      %s\n", profileLabel(v.Profile))
	}
	fmt.Fprintf(w, "  Directory    %s\n", v.WorkingDirectory)
	fmt.Fprintf(w, "  Status       %s\n", v.Status)
	fmt.Fprintf(w, "  Health       %s\n", v.Health)
	if v.Reason != "" {
		fmt.Fprintf(w, "  Reason       %s\n", v.Reason)
	}
	if v.Role != "" {
		fmt.Fprintf(w, "  Role         @%s\n", v.Role)
	}
	if v.ParentID != "" {
		fmt.Fprintf(w, "  Parent       %s\n", v.ParentID)
	}
	if v.RootID != "" {
		fmt.Fprintf(w, "  Root         %s\n", v.RootID)
	}
	if v.Archived {
		fmt.Fprintln(w, "  Archived     true")
	}
	if model := sessionDisplayModel(v); model != "" {
		fmt.Fprintf(w, "  Model        %s\n", model)
	}
	if v.Mode == "magpie" && v.InstanceID != "" {
		fmt.Fprintf(w, "  Instance     %s (%s)\n", v.InstanceID, v.MagpieURL)
	}
	exhausted, rem5h := sessionQuotaInfo(v)
	if exhausted {
		fmt.Fprintln(w, "  Quota        exhausted (5h/7d limit reached)")
	} else if rem5h != nil {
		fmt.Fprintf(w, "  Quota 5h     %.0f%% remaining\n", *rem5h)
	}

	fmt.Fprintln(w, "\nRuntime (Live)")
	pane := sessionDisplayPane(v)
	if pane == "" {
		pane = "(none)"
	}
	fmt.Fprintf(w, "  Pane         %s\n", pane)
	fmt.Fprintf(w, "  Presence     %s\n", v.Runtime.Presence)
	if v.Runtime.Activity != "" {
		fmt.Fprintf(w, "  Activity     %s\n", v.Runtime.Activity)
	}
	if v.Runtime.Reference != nil && v.Runtime.Reference.Value != "" {
		label := "Live ID"
		if retiredCodexIdentity(v.session) && !v.Runtime.Associated {
			label = "Reported ID"
		}
		fmt.Fprintf(w, "  %-12s %s\n", label, v.Runtime.Reference.Value)
	}
	if v.DiscoveryWarning != "" {
		fmt.Fprintf(w, "  Warning      %s\n", v.DiscoveryWarning)
	}

	fmt.Fprintln(w, "\nConversation (Saved & Conflict)")
	savedID := sessionConversationID(v.session)
	if savedID != "" {
		fmt.Fprintf(w, "  Saved ID     %s\n", savedID)
	} else {
		fmt.Fprintln(w, "  Saved ID     (none)")
	}
	if v.Conversation != nil {
		if !v.Conversation.ObservedAt.IsZero() {
			fmt.Fprintf(w, "  Saved At     %s\n", v.Conversation.ObservedAt.UTC().Format(time.RFC3339))
		}
		if v.Conversation.Status != "" {
			fmt.Fprintf(w, "  Status       %s\n", v.Conversation.Status)
		}
		if v.Conversation.Provenance != "" {
			fmt.Fprintf(w, "  Provenance   %s\n", v.Conversation.Provenance)
		}
	}
	conflict := sessionConflictingReference(v.session)
	if conflict != nil || (v.Conversation != nil && v.Conversation.Status == "conflict") {
		if conflict != nil {
			fmt.Fprintf(w, "  Conflict ID  %s\n", conflict.Value)
		}
		if v.Conversation != nil && v.Conversation.ConflictAt != nil && !v.Conversation.ConflictAt.IsZero() {
			fmt.Fprintf(w, "  Conflict At  %s\n", v.Conversation.ConflictAt.UTC().Format(time.RFC3339))
		} else {
			fmt.Fprintln(w, "  Conflict At  unknown (legacy record)")
		}
	}
	if v.IdentityWarning != "" {
		fmt.Fprintf(w, "  Warning      %s\n", v.IdentityWarning)
	}

	if recoveryConflict(v.session) {
		fmt.Fprintln(w, "\nAction Hint")
		if v.Running {
			fmt.Fprintln(w, "  Running: verify the active conversation in the pane first; stop the session before using Harbor TUI (Enter) or 'ah reassociate'.")
		} else {
			fmt.Fprintf(w, "  Stopped with conflict: press Enter in Harbor Sessions to pick a target, or run 'ah reassociate --keep-saved|--accept-observed --reason \"...\" %s'.\n", v.ID)
		}
	}
	return nil
}
