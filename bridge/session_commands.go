package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type repeatableFlag []string

func (f *repeatableFlag) String() string { return strings.Join(*f, ",") }

func (f *repeatableFlag) Set(value string) error {
	*f = append(*f, value)
	return nil
}

type newSessionOutput struct {
	OperationID            string          `json:"operation_id,omitempty"`
	SessionID              string          `json:"session_id"`
	Name                   string          `json:"name"`
	ParentSessionID        string          `json:"parent_session_id,omitempty"`
	RootSessionID          string          `json:"root_session_id,omitempty"`
	Role                   string          `json:"role,omitempty"`
	Directory              string          `json:"directory"`
	CLI                    string          `json:"cli"`
	Connection             string          `json:"connection"`
	ProfileID              string          `json:"profile_id,omitempty"`
	InstanceID             string          `json:"instance_id,omitempty"`
	Model                  string          `json:"model,omitempty"`
	ConversationID         string          `json:"conversation_id,omitempty"`
	ResponsesFormat        responsesFormat `json:"responses_format,omitempty"`
	ResponsesLite          bool            `json:"responses_lite,omitempty"`
	ReasoningEffort        string          `json:"reasoning_effort,omitempty"`
	SandboxMode            string          `json:"sandbox_mode,omitempty"`
	ApprovalPolicy         string          `json:"approval_policy,omitempty"`
	ServiceTier            string          `json:"service_tier,omitempty"`
	ContextWindow          *int64          `json:"context_window,omitempty"`
	AutoCompactTokenLimit  *int64          `json:"auto_compact_token_limit,omitempty"`
	PostTurnCompactPercent *int64          `json:"post_turn_compact_percent,omitempty"`
	WritableDirs           []string        `json:"writable_dirs,omitempty"`
	PermissionMode         string          `json:"permission_mode,omitempty"`
	SkipPermissions        bool            `json:"skip_permissions,omitempty"`
	AGYSandbox             bool            `json:"agy_sandbox,omitempty"`
	AutoCompact            string          `json:"auto_compact,omitempty"`
	AdditionalDirs         []string        `json:"additional_dirs,omitempty"`
	StatusLine             string          `json:"status_line,omitempty"`
	PaneID                 string          `json:"pane_id,omitempty"`
	TabID                  string          `json:"tab_id,omitempty"`
	HerdrBin               string          `json:"herdr_bin,omitempty"`
	Ready                  bool            `json:"ready"`
	AgentStatus            string          `json:"agent_status,omitempty"`
	InteractiveReady       bool            `json:"interactive_ready"`
	Warning                string          `json:"warning,omitempty"`
}

type stopSessionOutput struct {
	SessionID      string `json:"session_id"`
	Name           string `json:"name"`
	Stopped        bool   `json:"stopped"`
	ConversationID string `json:"conversation_id,omitempty"`
}

func sessionConversationID(s session) string {
	if s.Conversation != nil && s.Conversation.Reference.Value != "" {
		return s.Conversation.Reference.Value
	}
	return s.CodexSessionID
}

func buildSessionPaneOutput(s session, res paneLaunchResult, selection *codexSelection) newSessionOutput {
	out := newSessionOutput{
		OperationID:      res.OperationID,
		SessionID:        s.ID,
		Name:             s.Name,
		ParentSessionID:  s.ParentID,
		RootSessionID:    s.RootID,
		Role:             s.Role,
		Directory:        s.WorkingDirectory,
		CLI:              s.CLI,
		Connection:       s.Mode,
		InstanceID:       s.InstanceID,
		Model:            s.MagpieModel,
		ConversationID:   sessionConversationID(s),
		ResponsesFormat:  s.ResponsesFormat,
		ResponsesLite:    s.ResponsesLiteModel != "",
		PaneID:           res.PaneID,
		TabID:            res.TabID,
		HerdrBin:         res.HerdrBin,
		Ready:            res.Ready,
		AgentStatus:      res.AgentStatus,
		InteractiveReady: res.InteractiveReady,
		Warning:          res.Warning,
	}
	if selection != nil {
		if selection.Model != "" {
			out.Model = selection.Model
		}
		if selection.Effort != "" {
			out.ReasoningEffort = selection.Effort
		}
	}
	if s.Profile != nil {
		out.ProfileID = s.Profile.ProfileID
	}
	if s.CodexOptions != nil {
		if s.CodexOptions.ReasoningEffort != "" {
			out.ReasoningEffort = s.CodexOptions.ReasoningEffort
		}
		out.SandboxMode = s.CodexOptions.SandboxMode
		out.ApprovalPolicy = s.CodexOptions.ApprovalPolicy
		out.ServiceTier = s.CodexOptions.ServiceTier
		out.ContextWindow = s.CodexOptions.ContextWindow
		out.AutoCompactTokenLimit = s.CodexOptions.AutoCompactTokenLimit
		out.PostTurnCompactPercent = s.CodexOptions.PostTurnCompactPercent
		out.WritableDirs = s.CodexOptions.WritableDirs
		out.StatusLine = s.CodexOptions.StatusLine
	}
	if s.CLI == claudeClient && s.ClaudeOptions != nil {
		out.ReasoningEffort = s.ClaudeOptions.Effort
		out.PermissionMode = s.ClaudeOptions.PermissionMode
	}
	if s.AGYOptions != nil {
		if s.AGYOptions.Model != "" {
			out.Model = s.AGYOptions.Model
		}
		if s.AGYOptions.Effort != "" {
			out.ReasoningEffort = s.AGYOptions.Effort
		}
		out.PermissionMode = s.AGYOptions.Mode
		out.SkipPermissions = s.AGYOptions.SkipPermissions
		out.AGYSandbox = s.AGYOptions.Sandbox
		out.AutoCompact = s.AGYOptions.AutoCompact
		out.AdditionalDirs = s.AGYOptions.AdditionalDirs
		if s.AGYOptions.StatusLine != "" {
			out.StatusLine = s.AGYOptions.StatusLine
		}
	}
	return out
}

func printSessionPaneOutput(s session, res paneLaunchResult, selection *codexSelection, jsonOutput bool) error {
	if jsonOutput {
		return json.NewEncoder(os.Stdout).Encode(buildSessionPaneOutput(s, res, selection))
	}
	fmt.Printf("Session: %s\nDirectory: %q\nConnection: %s\n", s.ID, s.WorkingDirectory, s.Mode)
	if id := sessionConversationID(s); id != "" {
		fmt.Printf("Conversation: %s\n", id)
	}
	if s.Mode == "magpie" {
		model := s.MagpieModel
		if selection != nil && selection.Model != "" {
			model = selection.Model
		}
		fmt.Printf("Instance: %s\nModel: %s\n", s.InstanceID, model)
	} else if s.AGYOptions != nil && s.AGYOptions.Model != "" {
		fmt.Printf("Model: %s\n", s.AGYOptions.Model)
	}
	fmt.Printf("Pane: %s\nTab: %s\n", res.PaneID, res.TabID)
	if res.HerdrBin != "" {
		fmt.Printf("Herdr: %s\n", res.HerdrBin)
	}
	if res.AgentStatus != "" {
		fmt.Printf("Agent: %s\n", res.AgentStatus)
	}
	if res.Warning != "" {
		fmt.Printf("Warning: %s\n", res.Warning)
	}
	return nil
}

func parsePositiveInt64Flag(name, raw string) (*int64, error) {
	trimmed := strings.TrimSpace(raw)
	val, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil || val <= 0 {
		return nil, fmt.Errorf("invalid %s %q; enter a positive integer token count", name, raw)
	}
	return &val, nil
}

func parsePostTurnCompactFlag(raw string) (*int64, error) {
	trimmed := strings.TrimSpace(raw)
	val, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil || val < 0 || val > 100 {
		return nil, fmt.Errorf("invalid --post-turn-compact %q; enter an integer from 0 to 100", raw)
	}
	return &val, nil
}

func parseAGYSandboxFlag(raw string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "inherit":
		return false, nil
	case "on", "true":
		return true, nil
	case "off", "false":
		return false, errors.New("Antigravity CLI --sandbox supports only inherit or on (explicit off is not supported by agy)")
	default:
		return false, errors.New("invalid --sandbox for agy; choose inherit or on")
	}
}

func normalizeCodexAddDir(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsAny(trimmed, "\x00\r\n") {
		return trimmed
	}
	if !filepath.IsAbs(trimmed) {
		return trimmed
	}
	return filepath.Clean(trimmed)
}

func newSessionCommand(alias string, args []string) error {
	flags := flag.NewFlagSet(alias, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	dir := flags.String("dir", "", "project directory")
	flags.StringVar(dir, "directory", "", "project directory")
	connection := flags.String("connection", "local", "connection")
	flags.StringVar(connection, "mode", "local", "connection")
	model := flags.String("model", "", "model ID (Codex or Claude Magpie, or AGY)")
	instance := flags.String("instance", "", "Magpie instance ID")
	client := flags.String("client", "codex", "canonical client kind, e.g. codex or agy")
	name := flags.String("name", "", "session name")
	role := flags.String("role", "", "short subagent role label (e.g. api, audit, review)")
	parentID := flags.String("parent", "", "explicit parent session ID")
	standalone := flags.Bool("standalone", false, "create a top-level standalone session without inheriting parent")
	profileID := flags.String("profile", "", "explicit Profile ID")
	reasoning := flags.String("reasoning", "", "reasoning/effort level (Codex, AGY, or Claude)")
	effort := flags.String("effort", "", "reasoning/effort level alias (Codex, AGY, or Claude)")
	sandbox := flags.String("sandbox", "", "sandbox mode (Codex: read-only|workspace-write|danger-full-access; AGY: inherit|on)")
	approval := flags.String("approval", "", "Codex approval policy (on-request|never)")
	serviceTier := flags.String("service-tier", "", "Codex service tier (fast|flex|ultrafast)")
	contextWindow := flags.String("context-window", "", "Codex context window token count")
	autoCompact := flags.String("auto-compact", "", "auto compact limit (Codex: token count; AGY: token count, K/M, or 1%-100%)")
	postTurnCompact := flags.String("post-turn-compact", "", "Codex post-turn compact threshold percent (0-100)")
	var addDirs repeatableFlag
	flags.Var(&addDirs, "add-dir", "additional directory (repeatable; Codex writable dirs or AGY additional dirs)")
	permissionMode := flags.String("permission-mode", "", "permission mode (Claude: manual|plan|inherit; AGY: accept-edits|auto|plan)")
	skipPermissions := flags.Bool("dangerously-skip-permissions", false, "AGY skip permission approvals (persisted for resume)")
	skipPermissionsAlias := flags.Bool("skip-permissions", false, "alias for --dangerously-skip-permissions")
	statusLine := flags.String("status-line", "", "Harbor status line (inherit|harbor; Codex or AGY)")
	responsesFmt := flags.String("responses-format", "", "Magpie Responses format (automatic|responses|responses-lite)")
	recoverySetup := flags.String("recovery-setup", "", "non-interactive recovery hook choice (prepare|skip)")
	pane := flags.Bool("pane", false, "open in managed Herdr pane")
	placement := flags.String("placement", "", "Herdr pane placement (tab|split)")
	direction := flags.String("direction", "", "Herdr split direction (right|down)")
	targetPane := flags.String("target-pane", "", "Herdr target pane ID for split")
	noFocus := flags.Bool("no-focus", false, "do not focus the opened Herdr pane")
	waitReady := flags.Bool("wait", false, "wait until the agent in the opened pane is ready")
	waitTimeout := flags.Duration("wait-timeout", 30*time.Second, "timeout for --wait")
	yes := flags.Bool("yes", false, "confirm Magpie auxiliary-routing disclosure non-interactively")
	jsonOutput := flags.Bool("json", false, "JSON output")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 {
		return errors.New("usage: new --dir PATH [--client codex|agy|claude|...] [--connection local|magpie] [--instance ID] [--model ID] [--name NAME] [--role ROLE] [--parent SESSION_ID | --standalone] [--profile ID] [--reasoning|--effort LEVEL] [--sandbox MODE] [--approval on-request|never] [--service-tier TIER] [--context-window TOKENS] [--auto-compact LIMIT] [--post-turn-compact 0-100] [--add-dir PATH]... [--permission-mode MODE] [--dangerously-skip-permissions] [--status-line inherit|harbor] [--responses-format automatic|responses|responses-lite] [--recovery-setup prepare|skip] [--pane] [--placement tab|split] [--direction right|down] [--target-pane PANE] [--no-focus] [--wait] [--wait-timeout 30s] [--yes] [--json]")
	}
	setFlags := map[string]bool{}
	flags.Visit(func(f *flag.Flag) { setFlags[f.Name] = true })

	clientVal := strings.TrimSpace(*client)
	if clientVal == "" {
		clientVal = "codex"
	}
	if clientVal == agyIntegrationTarget {
		return errors.New("use canonical client kind \"agy\" instead of \"antigravity_cli\"")
	}
	connVal := strings.TrimSpace(*connection)
	if connVal != "local" && connVal != "magpie" {
		return errors.New("choose local or magpie")
	}
	instVal := strings.TrimSpace(*instance)
	modelVal := strings.TrimSpace(*model)
	responsesVal := strings.TrimSpace(*responsesFmt)
	reasoningVal := strings.TrimSpace(*reasoning)
	effortVal := strings.TrimSpace(*effort)
	sandboxVal := strings.TrimSpace(*sandbox)
	approvalVal := strings.TrimSpace(*approval)
	serviceTierVal := strings.TrimSpace(*serviceTier)
	contextWindowVal := strings.TrimSpace(*contextWindow)
	autoCompactVal := strings.TrimSpace(*autoCompact)
	postTurnCompactVal := strings.TrimSpace(*postTurnCompact)
	permissionModeVal := strings.TrimSpace(*permissionMode)
	skipPermsVal := *skipPermissions || *skipPermissionsAlias
	statusLineVal := strings.ToLower(strings.TrimSpace(*statusLine))
	if statusLineVal == "inherit" {
		statusLineVal = ""
	}
	recoveryVal := strings.TrimSpace(*recoverySetup)

	if reasoningVal != "" && effortVal != "" && reasoningVal != effortVal {
		return errors.New("conflicting --reasoning and --effort values; pass only one or matching values")
	}
	combinedEffort := reasoningVal
	if combinedEffort == "" {
		combinedEffort = effortVal
	}

	if clientVal != "codex" && clientVal != claudeClient && connVal == "magpie" {
		if clientVal == agyClient {
			return errors.New("Antigravity CLI sessions support Native connection only; Magpie routing is disabled")
		}
		return errors.New("additional client Magpie isolation unproven; choose native configuration")
	}
	if connVal != "magpie" {
		if instVal != "" {
			return errors.New("--instance is only supported with --connection magpie")
		}
		if responsesVal != "" {
			return errors.New("--responses-format is only supported with --connection magpie")
		}
	}

	if clientVal == "codex" && alias == "create" && connVal == "magpie" && instVal == "" {
		return errors.New("choose Magpie and its model in the managed Herdr session menu, or use new --instance ID --model ID")
	}
	paneMode := *pane || *placement != "" || *direction != "" || *targetPane != "" || *noFocus || *waitReady
	if *jsonOutput && !paneMode {
		return errors.New("--json is only supported when opening a managed Herdr pane (--pane)")
	}
	var paneOpts paneLaunchOptions
	if paneMode {
		var err error
		paneOpts, err = normalizePaneLaunchOptions(paneLaunchOptions{
			Placement:   *placement,
			Direction:   *direction,
			TargetPane:  *targetPane,
			NoFocus:     *noFocus,
			Wait:        *waitReady,
			WaitTimeout: *waitTimeout,
		})
		if err != nil {
			return err
		}
	}

	draft := sessionDraft{
		Client:          clientVal,
		Directory:       *dir,
		Name:            *name,
		Connection:      connVal,
		Instance:        instVal,
		ResponsesFormat: responsesFormat(responsesVal),
		ParentID:        strings.TrimSpace(*parentID),
		Role:            strings.TrimSpace(*role),
		Standalone:      *standalone,
		InheritParent:   true,
	}

	switch clientVal {
	case "codex":
		if connVal == "local" && modelVal != "" {
			return errors.New("--model is only supported for Codex with --connection magpie (or for --client agy)")
		}
		if permissionModeVal != "" {
			return errors.New("--permission-mode is only supported for Claude Code or Antigravity")
		}
		if skipPermsVal {
			return errors.New("--dangerously-skip-permissions is only supported for --client agy")
		}
		draft.Model = modelVal
		codexOpts := codexOptions{
			SandboxMode:     sandboxVal,
			ApprovalPolicy:  approvalVal,
			ReasoningEffort: combinedEffort,
			ServiceTier:     serviceTierVal,
			StatusLine:      statusLineVal,
		}
		if setFlags["context-window"] || contextWindowVal != "" {
			val, err := parsePositiveInt64Flag("--context-window", contextWindowVal)
			if err != nil {
				return err
			}
			codexOpts.ContextWindow = val
		}
		if setFlags["auto-compact"] || autoCompactVal != "" {
			val, err := parsePositiveInt64Flag("--auto-compact", autoCompactVal)
			if err != nil {
				return err
			}
			codexOpts.AutoCompactTokenLimit = val
		}
		if setFlags["post-turn-compact"] || postTurnCompactVal != "" {
			val, err := parsePostTurnCompactFlag(postTurnCompactVal)
			if err != nil {
				return err
			}
			codexOpts.PostTurnCompactPercent = val
		}
		if len(addDirs) > 0 {
			dirs := make([]string, 0, len(addDirs))
			for _, raw := range addDirs {
				dirs = append(dirs, normalizeCodexAddDir(raw))
			}
			codexOpts.WritableDirs = dirs
		}
		if !codexOpts.empty() {
			draft.CodexOptions = codexOpts.saved()
		}
	case agyClient:
		if approvalVal != "" {
			return errors.New("--approval is only supported for --client codex")
		}
		if serviceTierVal != "" {
			return errors.New("--service-tier is only supported for --client codex")
		}
		if setFlags["context-window"] || contextWindowVal != "" {
			return errors.New("--context-window is only supported for --client codex")
		}
		if setFlags["post-turn-compact"] || postTurnCompactVal != "" {
			return errors.New("--post-turn-compact is only supported for --client codex")
		}
		agySandbox, err := parseAGYSandboxFlag(sandboxVal)
		if err != nil {
			return err
		}
		agyOpts := agyOptions{
			Model:           modelVal,
			Effort:          combinedEffort,
			Mode:            permissionModeVal,
			SkipPermissions: skipPermsVal,
			Sandbox:         agySandbox,
			AutoCompact:     normalizeAGYAutoCompact(autoCompactVal),
			StatusLine:      statusLineVal,
		}
		if len(addDirs) > 0 {
			dirs := make([]string, 0, len(addDirs))
			for _, raw := range addDirs {
				dirs = append(dirs, normalizeAGYAdditionalDir(raw))
			}
			agyOpts.AdditionalDirs = dirs
		}
		if !agyOpts.empty() {
			draft.AGYOptions = agyOpts.saved()
		}
	case claudeClient:
		for _, option := range []string{"responses-format", "sandbox", "approval", "service-tier",
			"context-window", "auto-compact", "post-turn-compact", "add-dir",
			"dangerously-skip-permissions", "skip-permissions", "status-line"} {
			if setFlags[option] {
				return fmt.Errorf("--%s is not supported for --client claude", option)
			}
		}
		co := claudeOptions{Effort: claudeOptionFromFlag(combinedEffort), PermissionMode: claudeOptionFromFlag(permissionModeVal)}
		if err := co.validate(claudeClient); err != nil {
			return err
		}
		draft.ClaudeOptions = co.saved()
		if recoveryVal != "" && recoveryVal != "prepare" && recoveryVal != "skip" {
			return errors.New("invalid --recovery-setup; choose prepare or skip")
		}
		if connVal == "magpie" {
			if modelVal == "" {
				return errors.New("--model PROVIDER/MODEL is required for Claude Magpie")
			}
			draft.Model = modelVal
		} else if setFlags["model"] {
			return errors.New("--model is not supported for --client claude with Native connection")
		}
	default:
		if modelVal != "" {
			return fmt.Errorf("--model is not supported for --client %s", clientVal)
		}
		if combinedEffort != "" {
			return fmt.Errorf("--reasoning/--effort is not supported for --client %s", clientVal)
		}
		if sandboxVal != "" {
			return fmt.Errorf("--sandbox is not supported for --client %s", clientVal)
		}
		if approvalVal != "" {
			return fmt.Errorf("--approval is not supported for --client %s", clientVal)
		}
		if serviceTierVal != "" {
			return fmt.Errorf("--service-tier is not supported for --client %s", clientVal)
		}
		if setFlags["context-window"] || contextWindowVal != "" {
			return fmt.Errorf("--context-window is not supported for --client %s", clientVal)
		}
		if setFlags["auto-compact"] || autoCompactVal != "" {
			return fmt.Errorf("--auto-compact is not supported for --client %s", clientVal)
		}
		if setFlags["post-turn-compact"] || postTurnCompactVal != "" {
			return fmt.Errorf("--post-turn-compact is not supported for --client %s", clientVal)
		}
		if len(addDirs) > 0 {
			return fmt.Errorf("--add-dir is not supported for --client %s", clientVal)
		}
		if permissionModeVal != "" {
			return fmt.Errorf("--permission-mode is not supported for --client %s", clientVal)
		}
		if skipPermsVal {
			return fmt.Errorf("--dangerously-skip-permissions is not supported for --client %s", clientVal)
		}
		if setFlags["status-line"] || statusLineVal != "" {
			return fmt.Errorf("--status-line is not supported for --client %s", clientVal)
		}
		if recoveryVal != "" {
			return errors.New("--recovery-setup is only supported for codex, agy and claude")
		}
	}

	if *profileID != "" {
		p, err := findProfile(*profileID)
		if err != nil {
			return err
		}
		var b profileBinding
		if clientVal == claudeClient {
			b, err = claudeDraftBinding(p)
		} else {
			b, err = bindingOf(p, clientVal)
		}
		if err != nil {
			return err
		}
		draft.Profile = &b
	}
	if paneMode {
		cli, err := resolveManagedHerdrCLI()
		if err != nil {
			return err
		}
		if draft.Profile == nil {
			b, err := defaultNewCLIProfile(clientVal)
			if err != nil {
				return err
			}
			draft.Profile = &b
		}
		if draft.Connection == "magpie" && draft.Instance == "" && draft.Client != claudeClient {
			resolvedInstance, err := resolveDefaultMagpieInstance(draft.Profile, draft.Client)
			if err != nil {
				return err
			}
			draft.Instance = resolvedInstance
		}
		validated, err := appService.Draft(draft)
		if err != nil {
			return err
		}
		if validated.Connection == "magpie" && validated.Client == claudeClient {
			if err := confirmClaudeMagpieAuxiliary(validated.Instance, *yes, *jsonOutput, os.Stdin, os.Stdout); err != nil {
				return err
			}
		} else if validated.Connection == "magpie" && !*yes {
			if *jsonOutput {
				return errors.New("Magpie may send auxiliary requests containing parts of this conversation to other models or providers; review the instance and model, then pass --yes to confirm")
			}
			fmt.Println("Magpie may send auxiliary requests containing parts of this conversation to other models or providers. Review the instance and selected model.")
			var reply string
			fmt.Print("Type yes to start: ")
			if _, err := fmt.Scanln(&reply); err != nil || reply != "yes" {
				return errors.New("start cancelled")
			}
		}
		if err := prepareCLIRecovery(&validated, cli.Binary, recoveryVal, *jsonOutput); err != nil {
			return err
		}
		s, err := appService.Create(validated)
		if err != nil {
			return err
		}
		res, err := openManagedSessionPane(s, cli, paneOpts)
		if err != nil {
			return err
		}
		return printSessionPaneOutput(s, res, nil, *jsonOutput)
	}

	if draft.Client == agyClient || draft.Client == claudeClient {
		var err error
		draft, err = prepareNativeTerminalDraft(draft, recoveryVal, *yes, os.Stdin, os.Stdout)
		if err != nil {
			return err
		}
	} else if draft.Client != "codex" {
		if os.Getenv("HERDR_PLUGIN_ENTRYPOINT_ID") != "session" {
			root, err := bridgeHome()
			if err != nil {
				return err
			}
			if os.Getenv("HERDR_BIN_PATH") == "" || !managedSocket(root, os.Getenv("HERDR_SOCKET_PATH")) {
				return errors.New("create a native session from the managed Herdr workspace or pass --pane")
			}
		}
		if draft.Profile == nil {
			b, err := defaultNewCLIProfile(clientVal)
			if err != nil {
				return err
			}
			draft.Profile = &b
		}
	}
	if draft.Connection == "magpie" && draft.Instance == "" && alias == "new" {
		if draft.Profile != nil {
			if resolvedInstance, err := resolveDefaultMagpieInstance(draft.Profile, draft.Client); err == nil {
				draft.Instance = resolvedInstance
			}
		} else if resolvedInstance, err := resolveDefaultMagpieInstance(nil, draft.Client); err == nil {
			draft.Instance = resolvedInstance
		}
	}
	if draft.Client == "codex" && recoveryVal != "" {
		switch recoveryVal {
		case "prepare":
			draft.RecoveryChoice = "yes"
			if draft.Profile == nil {
				p, err := appService.EnsureProfiles()
				if err != nil {
					return err
				}
				b, err := bindingOf(p, "codex")
				if err != nil {
					if codexProf, ensureErr := (harborService{}).ensureCodexProfile(false); ensureErr == nil {
						b, err = bindingOf(codexProf, "codex")
					} else {
						err = ensureErr
					}
				}
				if err != nil {
					return err
				}
				draft.Profile = &b
			}
			validated, err := appService.Draft(draft)
			if err != nil {
				return err
			}
			herdrBin := os.Getenv("HERDR_BIN_PATH")
			if herdrBin == "" {
				if cli, err := resolveManagedHerdrCLI(); err == nil {
					herdrBin = cli.Binary
				}
			}
			if herdrBin == "" {
				return errors.New("preparing recovery hooks requires managed Herdr; open Harbor first or pass --recovery-setup skip")
			}
			if err := prepareCLIRecovery(&validated, herdrBin, recoveryVal, *jsonOutput); err != nil {
				return err
			}
			draft = validated
		case "skip":
			draft.RecoveryChoice = "skip"
		default:
			return errors.New("invalid --recovery-setup; choose prepare or skip")
		}
	}
	s, err := appService.Create(draft)
	if err != nil {
		return err
	}
	fmt.Printf("Session: %s\nDirectory: %q\nConnection: %s\n", s.ID, s.WorkingDirectory, s.Mode)
	if s.Mode == "local" && s.CLI == "codex" {
		if s.Profile != nil {
			e, err := appService.ResolveProfileClient(profileClientRequest{*s.Profile})
			if err != nil {
				return err
			}
			fmt.Println(nativeCodexConfigSummary(e.Environment))
		} else {
			fmt.Println(appService.NativeCodexConfig())
		}
	}
	if s.Mode == "magpie" && s.CLI != claudeClient && !*yes {
		fmt.Println("Magpie may send auxiliary requests containing parts of this conversation to other models or providers. Review the instance and selected model.")
		var reply string
		fmt.Print("Type yes to start: ")
		if _, err := fmt.Scanln(&reply); err != nil || reply != "yes" {
			return errors.New("start cancelled")
		}
	}
	if clientVal != "codex" && os.Getenv("HERDR_PLUGIN_ENTRYPOINT_ID") != "session" {
		return openSessionPane(s, newConversation)
	}
	return appService.Start(sessionApproval{Session: s, Confirmed: true})
}

func defaultNewCLIProfile(client string) (profileBinding, error) {
	if client == claudeClient {
		return appService.EnsureClaudeProfileBinding()
	}
	if client == agyClient {
		p, err := (harborService{}).ensureAGYProfile()
		if err != nil {
			return profileBinding{}, err
		}
		return bindingOf(p, client)
	}
	p, err := appService.EnsureProfiles()
	if err != nil {
		return profileBinding{}, err
	}
	if b, err := bindingOf(p, client); err == nil {
		return b, nil
	}
	if client != "codex" {
		profiles, err := appService.Profiles()
		if err != nil {
			return profileBinding{}, err
		}
		for _, candidate := range profiles {
			if candidate.Kind == profileExisting {
				if b, err := bindingOf(candidate, client); err == nil {
					return b, nil
				}
			}
		}
	}
	p, err = (harborService{}).ensureCodexProfile(false)
	if err != nil {
		return profileBinding{}, err
	}
	b, err := bindingOf(p, client)
	if err != nil && client != "codex" {
		return b, fmt.Errorf("register or select a compatible Existing environment for %s: %w", clientLabel(client), err)
	}
	return b, err
}

func resumeCommand(args []string) error {
	flags := flag.NewFlagSet("resume", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	query := flags.Bool("development-query", false, "local query candidate")
	override := flags.String("override-instance", "", "reason for explicitly accepting changed or unknown instance")
	pane := flags.Bool("pane", false, "open in managed Herdr pane")
	placement := flags.String("placement", "", "Herdr pane placement (tab|split)")
	direction := flags.String("direction", "", "Herdr split direction (right|down)")
	targetPane := flags.String("target-pane", "", "Herdr target pane ID for split")
	noFocus := flags.Bool("no-focus", false, "do not focus the opened Herdr pane")
	waitReady := flags.Bool("wait", false, "wait until the agent in the opened pane is ready")
	waitTimeout := flags.Duration("wait-timeout", 30*time.Second, "timeout for --wait")
	yes := flags.Bool("yes", false, "confirm unambiguous recovery and accept query uncertainty (external writers, login, and conversation existence are not verified)")
	jsonOutput := flags.Bool("json", false, "JSON output")
	if err := flags.Parse(args); err != nil || flags.NArg() != 1 {
		return errors.New("usage: resume [--development-query] [--override-instance REASON] [--pane] [--placement tab|split] [--direction right|down] [--target-pane PANE] [--no-focus] [--wait] [--wait-timeout 30s] [--yes] [--json] SESSION_ID")
	}
	paneMode := *pane || *placement != "" || *direction != "" || *targetPane != "" || *noFocus || *waitReady
	if *jsonOutput && !paneMode {
		return errors.New("--json is only supported when opening a managed Herdr pane (--pane)")
	}
	if paneMode {
		if *override != "" {
			return errors.New("--override-instance is not supported with --pane; review changed Magpie instances interactively")
		}
		paneOpts, err := normalizePaneLaunchOptions(paneLaunchOptions{
			Placement:   *placement,
			Direction:   *direction,
			TargetPane:  *targetPane,
			NoFocus:     *noFocus,
			Wait:        *waitReady,
			WaitTimeout: *waitTimeout,
		})
		if err != nil {
			return err
		}
		cli, err := resolveManagedHerdrCLI()
		if err != nil {
			return err
		}
		var reviewedSession *session
		var reviewedSelection *codexSelection
		var claudeFingerprint string
		if !*yes {
			if *jsonOutput {
				return errors.New("recovery requires explicit confirmation (query verifies syntax only; external writers, login, and conversation existence are not verified); inspect 'ah show SESSION_ID' and pass --yes")
			}
			view, err := appService.Get(flags.Arg(0))
			if err != nil {
				return err
			}
			s := view.session
			if s.CLI == claudeClient {
				claudeFingerprint, err = recoveryConnectionFingerprint(s)
				if err != nil {
					return err
				}
			}
			sel, err := confirmRecoveryReview(s, bufio.NewReader(os.Stdin), "")
			if err != nil {
				return err
			}
			reviewedSession = &s
			reviewedSelection = sel
		}
		approved, selection, recovery, err := prepareManagedPaneResume(flags.Arg(0), cli, reviewedSession, reviewedSelection, claudeFingerprint)
		if err != nil {
			return err
		}
		res, err := openManagedSessionPaneWithAction(approved, cli, paneOpts, launchKind("query"), "", selection, recovery)
		if err != nil {
			return err
		}
		return printSessionPaneOutput(approved, res, selection, *jsonOutput)
	}
	view, err := appService.Get(flags.Arg(0))
	if err != nil {
		return err
	}
	s := view.session
	if s.CLI == claudeClient {
		cli, err := resolveManagedHerdrCLI()
		if err != nil {
			return err
		}
		if *override != "" {
			return errors.New("--override-instance is only supported for Magpie recovery")
		}
		var fingerprint string
		if !*yes {
			fingerprint, err = recoveryConnectionFingerprint(s)
			if err != nil {
				return err
			}
			if _, err := confirmRecoveryReview(s, bufio.NewReader(os.Stdin), ""); err != nil {
				return err
			}
		}
		approved, selection, recovery, err := prepareManagedPaneResume(s.ID, cli, &s, nil, fingerprint)
		if err != nil {
			return err
		}
		opts, err := normalizePaneLaunchOptions(paneLaunchOptions{})
		if err != nil {
			return err
		}
		result, err := openManagedSessionPaneWithAction(approved, cli, opts, launchKind("query"), "", selection, recovery)
		if err != nil {
			return err
		}
		return printSessionPaneOutput(approved, result, selection, false)
	}
	if processGroupActive(s.ProcessGroup) || sessionLaunchPending(s) {
		return errors.New("a previous session process is still running or closing")
	}
	if *query {
		if err := queryReferenceCheck(s); err != nil {
			return err
		}
		if !*yes {
			fmt.Println("Development candidate. Query proves syntax only. Existence, login and external writers cannot be verified. Type accept to attempt recovery:")
			var answer string
			fmt.Scanln(&answer)
			if answer != "accept" {
				return errors.New("query uncertainty not accepted")
			}
		}
	}
	if *override != "" {
		fmt.Printf("Explicit instance override: %q\n", *override)
	}
	selection, err := confirmRecoveryReview(s, bufio.NewReader(os.Stdin), *override)
	if err != nil {
		return err
	}
	approval := sessionApproval{Session: s, MagpieSelection: selection, Observation: &view.Runtime, Confirmed: true, OverrideReason: *override, DevelopmentQuery: *query, QueryUncertaintyAccepted: *query}
	if *query && os.Getenv("HERDR_PLUGIN_ENTRYPOINT_ID") != "codex" && os.Getenv("HERDR_PLUGIN_ENTRYPOINT_ID") != "session" {
		return appService.Open(approval)
	}
	return appService.Resume(approval)
}
func stopSessionCommand(args []string) error {
	flags := flag.NewFlagSet("stop-session", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	yes := flags.Bool("yes", false, "confirm stopping the session non-interactively")
	jsonOutput := flags.Bool("json", false, "JSON output")
	if err := flags.Parse(args); err != nil || flags.NArg() != 1 {
		return errors.New("usage: stop-session [--yes] [--json] SESSION_ID")
	}
	if *jsonOutput && !*yes {
		return errors.New("stopping a session requires explicit confirmation; pass --yes")
	}
	view, err := appService.GetContext(context.Background(), flags.Arg(0))
	if err != nil {
		return err
	}
	if !*yes {
		fmt.Printf("Stop %q? The conversation stays resumable. Type yes: ", view.Name)
		var reply string
		if _, err := fmt.Scanln(&reply); err != nil || reply != "yes" {
			return errors.New("stop cancelled")
		}
	}
	if err := appService.Stop(sessionApproval{Session: view.session, Observation: &view.Runtime, Confirmed: true}); err != nil {
		return err
	}
	if *jsonOutput {
		return json.NewEncoder(os.Stdout).Encode(stopSessionOutput{
			SessionID:      view.ID,
			Name:           view.Name,
			Stopped:        true,
			ConversationID: sessionConversationID(view.session),
		})
	}
	return nil
}
