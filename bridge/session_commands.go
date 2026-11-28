package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

type newSessionOutput struct {
	SessionID        string          `json:"session_id"`
	Name             string          `json:"name"`
	Directory        string          `json:"directory"`
	CLI              string          `json:"cli"`
	Connection       string          `json:"connection"`
	ProfileID        string          `json:"profile_id,omitempty"`
	InstanceID       string          `json:"instance_id,omitempty"`
	Model            string          `json:"model,omitempty"`
	ConversationID   string          `json:"conversation_id,omitempty"`
	ResponsesFormat  responsesFormat `json:"responses_format,omitempty"`
	ResponsesLite    bool            `json:"responses_lite,omitempty"`
	ReasoningEffort  string          `json:"reasoning_effort,omitempty"`
	SandboxMode      string          `json:"sandbox_mode,omitempty"`
	ApprovalPolicy   string          `json:"approval_policy,omitempty"`
	ServiceTier      string          `json:"service_tier,omitempty"`
	StatusLine       string          `json:"status_line,omitempty"`
	PaneID           string          `json:"pane_id,omitempty"`
	TabID            string          `json:"tab_id,omitempty"`
	HerdrBin         string          `json:"herdr_bin,omitempty"`
	Ready            bool            `json:"ready"`
	AgentStatus      string          `json:"agent_status,omitempty"`
	InteractiveReady bool            `json:"interactive_ready"`
	Warning          string          `json:"warning,omitempty"`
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
		SessionID:        s.ID,
		Name:             s.Name,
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
		out.StatusLine = s.CodexOptions.StatusLine
	}
	if s.AGYOptions != nil && s.AGYOptions.StatusLine != "" {
		out.StatusLine = s.AGYOptions.StatusLine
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

func newSessionCommand(alias string, args []string) error {
	flags := flag.NewFlagSet(alias, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	dir := flags.String("dir", "", "project directory")
	flags.StringVar(dir, "directory", "", "project directory")
	connection := flags.String("connection", "local", "connection")
	flags.StringVar(connection, "mode", "local", "connection")
	model := flags.String("model", "", "model or group ID")
	instance := flags.String("instance", "", "Magpie instance ID")
	client := flags.String("client", "codex", "canonical client kind, e.g. codex or agy")
	name := flags.String("name", "", "session name")
	profileID := flags.String("profile", "", "explicit Profile ID")
	reasoning := flags.String("reasoning", "", "Codex reasoning effort")
	sandbox := flags.String("sandbox", "", "Codex sandbox mode")
	approval := flags.String("approval", "", "Codex approval policy")
	serviceTier := flags.String("service-tier", "", "Codex service tier")
	statusLine := flags.String("status-line", "", "Codex status line (inherit|harbor)")
	responsesFmt := flags.String("responses-format", "", "Magpie Responses format")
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
		return errors.New("usage: new --dir PATH --connection local|magpie [--client CLIENT] [--instance ID --model ID] [--name NAME] [--profile ID] [--reasoning LEVEL] [--sandbox MODE] [--approval POLICY] [--service-tier TIER] [--responses-format automatic|responses|responses-lite] [--recovery-setup prepare|skip] [--pane] [--placement tab|split] [--direction right|down] [--target-pane PANE] [--no-focus] [--wait] [--wait-timeout 30s] [--yes] [--json]")
	}
	if *client == "codex" && alias == "create" && *connection == "magpie" && *instance == "" {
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
		Client:          *client,
		Directory:       *dir,
		Name:            *name,
		Connection:      *connection,
		Instance:        *instance,
		Model:           *model,
		ResponsesFormat: responsesFormat(strings.TrimSpace(*responsesFmt)),
	}
	statusLineVal := strings.ToLower(strings.TrimSpace(*statusLine))
	if statusLineVal == "inherit" {
		statusLineVal = ""
	}
	codexStatusLine := statusLineVal
	if *client == agyClient {
		codexStatusLine = ""
		agyOpts := agyOptions{StatusLine: statusLineVal}
		if !agyOpts.empty() {
			draft.AGYOptions = agyOpts.saved()
		}
	}
	codexOpts := codexOptions{
		SandboxMode:     strings.TrimSpace(*sandbox),
		ApprovalPolicy:  strings.TrimSpace(*approval),
		ReasoningEffort: strings.TrimSpace(*reasoning),
		ServiceTier:     strings.TrimSpace(*serviceTier),
		StatusLine:      codexStatusLine,
	}
	if !codexOpts.empty() {
		draft.CodexOptions = codexOpts.saved()
	}
	if *profileID != "" {
		b, err := findProfileBinding(*profileID, *client)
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
			targetClient := draft.Client
			if targetClient == "" {
				targetClient = "codex"
			}
			var p profile
			if targetClient == agyClient {
				p, err = (harborService{}).ensureAGYProfile()
			} else {
				p, err = appService.EnsureProfiles()
			}
			if err != nil {
				return err
			}
			b, err := bindingOf(p, targetClient)
			if err != nil {
				return err
			}
			draft.Profile = &b
		}
		if draft.Connection == "magpie" && draft.Instance == "" {
			resolvedInstance, err := resolveDefaultMagpieInstance(draft.Profile)
			if err != nil {
				return err
			}
			draft.Instance = resolvedInstance
		}
		validated, err := appService.Draft(draft)
		if err != nil {
			return err
		}
		if validated.Connection == "magpie" && !*yes {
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
		if err := prepareCLIRecovery(&validated, cli.Binary, strings.TrimSpace(*recoverySetup)); err != nil {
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

	if draft.Client == agyClient {
		var err error
		draft, err = prepareAGYTerminalDraft(draft, os.Stdin, os.Stdout)
		if err != nil {
			return err
		}
	}
	if draft.Connection == "magpie" && draft.Instance == "" && alias == "new" {
		if draft.Profile != nil {
			if resolvedInstance, err := resolveDefaultMagpieInstance(draft.Profile); err == nil {
				draft.Instance = resolvedInstance
			}
		} else if resolvedInstance, err := resolveDefaultMagpieInstance(nil); err == nil {
			draft.Instance = resolvedInstance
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
	if s.Mode == "magpie" && !*yes {
		fmt.Println("Magpie may send auxiliary requests containing parts of this conversation to other models or providers. Review the instance and selected model.")
		var reply string
		fmt.Print("Type yes to start: ")
		if _, err := fmt.Scanln(&reply); err != nil || reply != "yes" {
			return errors.New("start cancelled")
		}
	}
	if *client != "codex" && os.Getenv("HERDR_PLUGIN_ENTRYPOINT_ID") != "session" {
		return openSessionPane(s, newConversation)
	}
	return appService.Start(sessionApproval{Session: s, Confirmed: true})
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
		if !*yes {
			if *jsonOutput {
				return errors.New("recovery requires explicit confirmation (query verifies syntax only; external writers, login, and conversation existence are not verified); inspect 'ah show SESSION_ID' and pass --yes")
			}
			view, err := appService.Get(flags.Arg(0))
			if err != nil {
				return err
			}
			s := view.session
			sel, err := confirmRecoveryReview(s, bufio.NewReader(os.Stdin), "")
			if err != nil {
				return err
			}
			reviewedSession = &s
			reviewedSelection = sel
		}
		approved, selection, recovery, err := prepareManagedPaneResume(flags.Arg(0), cli, reviewedSession, reviewedSelection)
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
	view, err := appService.Get(flags.Arg(0))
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
