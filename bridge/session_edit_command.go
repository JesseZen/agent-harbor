package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

type editSessionOutput struct {
	newSessionOutput
	Restarted bool `json:"restarted"`
}

func buildEditSessionOutput(s session, restarted bool, pane paneLaunchResult) editSessionOutput {
	base := buildSessionPaneOutput(s, pane, nil)
	return editSessionOutput{
		newSessionOutput: base,
		Restarted:        restarted,
	}
}

func printEditSessionOutput(s session, restarted bool, pane paneLaunchResult, jsonOutput bool) error {
	if jsonOutput {
		return json.NewEncoder(os.Stdout).Encode(buildEditSessionOutput(s, restarted, pane))
	}
	if restarted {
		fmt.Printf("Session: %s (restarted)\n", s.ID)
	} else {
		fmt.Printf("Session: %s (updated for next launch)\n", s.ID)
	}
	fmt.Printf("Directory: %q\nConnection: %s\n", s.WorkingDirectory, s.Mode)
	if id := sessionConversationID(s); id != "" {
		fmt.Printf("Conversation: %s\n", id)
	}
	if s.Mode == "magpie" {
		fmt.Printf("Instance: %s\nModel: %s\n", s.InstanceID, s.MagpieModel)
		if s.ResponsesFormat != "" {
			fmt.Printf("Responses format: %s\n", s.responsesFormatLabel())
		}
	} else if s.AGYOptions != nil && s.AGYOptions.Model != "" {
		fmt.Printf("Model: %s\n", s.AGYOptions.Model)
	}
	if s.CLI == "codex" {
		fmt.Printf("Options: %s\n", codexOptionsValue(s.CodexOptions).summary())
	} else if s.CLI == agyClient {
		fmt.Printf("Options: %s\n", agyOptionsValue(s.AGYOptions).summary())
	} else if s.CLI == claudeClient {
		fmt.Printf("Options: %s\n", claudeOptionsValue(s.ClaudeOptions).summary())
	}
	if restarted {
		fmt.Printf("Pane: %s\nTab: %s\n", pane.PaneID, pane.TabID)
		if pane.HerdrBin != "" {
			fmt.Printf("Herdr: %s\n", pane.HerdrBin)
		}
		if pane.AgentStatus != "" {
			fmt.Printf("Agent: %s\n", pane.AgentStatus)
		}
		if pane.Warning != "" {
			fmt.Printf("Warning: %s\n", pane.Warning)
		}
	}
	return nil
}

func isInheritKeyword(raw string) bool {
	return strings.EqualFold(strings.TrimSpace(raw), "inherit")
}

func editSessionCommand(args []string) error {
	flags := flag.NewFlagSet("edit", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	model := flags.String("model", "", "model ID (Codex or Claude Magpie, or AGY; use 'inherit' to clear AGY model)")
	clearModel := flags.Bool("clear-model", false, "clear AGY model override (inherit default)")
	responsesFmt := flags.String("responses-format", "", "Magpie Responses format (automatic|responses|responses-lite)")
	reasoning := flags.String("reasoning", "", "reasoning/effort level (Codex, AGY, or Claude; 'inherit' to clear)")
	effort := flags.String("effort", "", "reasoning/effort level alias (Codex, AGY, or Claude; 'inherit' to clear)")
	sandbox := flags.String("sandbox", "", "sandbox mode (Codex: read-only|workspace-write|danger-full-access|inherit; AGY: inherit|on)")
	approval := flags.String("approval", "", "Codex approval policy (on-request|never|inherit)")
	serviceTier := flags.String("service-tier", "", "Codex service tier (fast|flex|ultrafast|inherit)")
	contextWindow := flags.String("context-window", "", "Codex context window token count (or 'inherit' to clear)")
	autoCompact := flags.String("auto-compact", "", "auto compact limit (Codex: token count or 'inherit'; AGY: token count, K/M, 1%-100%, or 'inherit')")
	postTurnCompact := flags.String("post-turn-compact", "", "Codex post-turn compact threshold percent (0-100 or 'inherit')")
	var addDirs repeatableFlag
	flags.Var(&addDirs, "add-dir", "replace additional writable/context directories (repeatable)")
	clearAddDirs := flags.Bool("clear-add-dirs", false, "clear additional writable/context directories")
	permissionMode := flags.String("permission-mode", "", "permission mode (Claude: manual|plan|inherit; AGY: accept-edits|auto|plan|inherit)")
	skipPermissions := flags.Bool("dangerously-skip-permissions", false, "AGY enable skip permission approvals")
	skipPermissionsAlias := flags.Bool("skip-permissions", false, "alias for --dangerously-skip-permissions")
	clearSkipPermissions := flags.Bool("clear-skip-permissions", false, "AGY disable skip permission approvals")
	statusLine := flags.String("status-line", "", "Harbor status line (inherit|harbor; Codex or AGY)")
	reset := flags.Bool("reset", false, "reset all saved options to inherited before applying other flags")
	restart := flags.Bool("restart", false, "stop an idle running session, save changes, and resume the same conversation in a managed Herdr pane")
	placement := flags.String("placement", "", "Herdr pane placement for --restart (tab|split)")
	direction := flags.String("direction", "", "Herdr split direction for --restart (right|down)")
	targetPane := flags.String("target-pane", "", "Herdr target pane ID for --restart split")
	noFocus := flags.Bool("no-focus", false, "do not focus the reopened Herdr pane with --restart")
	waitReady := flags.Bool("wait", false, "wait until the restarted agent pane is ready (requires --restart)")
	waitTimeout := flags.Duration("wait-timeout", 30*time.Second, "timeout for --wait")
	yes := flags.Bool("yes", false, "confirm --restart non-interactively")
	jsonOutput := flags.Bool("json", false, "JSON output")
	if err := flags.Parse(args); err != nil || flags.NArg() != 1 {
		return errors.New("usage: edit [--model ID|--clear-model] [--responses-format automatic|responses|responses-lite] [--reasoning|--effort LEVEL|inherit] [--sandbox MODE|inherit] [--approval on-request|never|inherit] [--service-tier TIER|inherit] [--context-window TOKENS|inherit] [--auto-compact LIMIT|inherit] [--post-turn-compact 0-100|inherit] [--add-dir PATH... | --clear-add-dirs] [--permission-mode MODE|inherit] [--dangerously-skip-permissions | --clear-skip-permissions] [--status-line inherit|harbor] [--reset] [--restart] [--placement tab|split] [--direction right|down] [--target-pane PANE] [--no-focus] [--wait] [--wait-timeout 30s] [--yes] [--json] SESSION_ID")
	}
	setFlags := map[string]bool{}
	flags.Visit(func(f *flag.Flag) { setFlags[f.Name] = true })

	hasEditFlag := *reset ||
		setFlags["model"] || *clearModel ||
		setFlags["responses-format"] ||
		setFlags["reasoning"] || setFlags["effort"] ||
		setFlags["sandbox"] || setFlags["approval"] ||
		setFlags["service-tier"] || setFlags["context-window"] ||
		setFlags["auto-compact"] || setFlags["post-turn-compact"] ||
		setFlags["add-dir"] || *clearAddDirs ||
		setFlags["permission-mode"] || *skipPermissions || *skipPermissionsAlias || *clearSkipPermissions ||
		setFlags["status-line"]
	if !hasEditFlag {
		return errors.New("no changes specified; pass at least one option flag or --reset")
	}
	if !*restart && (*placement != "" || *direction != "" || *targetPane != "" || *noFocus || *waitReady || setFlags["wait-timeout"]) {
		return errors.New("--placement, --direction, --target-pane, --no-focus, --wait, and --wait-timeout require --restart")
	}
	if setFlags["model"] && *clearModel {
		return errors.New("--model and --clear-model cannot be used together")
	}
	if setFlags["add-dir"] && *clearAddDirs {
		return errors.New("--add-dir and --clear-add-dirs cannot be used together")
	}
	if (*skipPermissions || *skipPermissionsAlias) && *clearSkipPermissions {
		return errors.New("--dangerously-skip-permissions and --clear-skip-permissions cannot be used together")
	}
	if setFlags["reasoning"] && setFlags["effort"] && strings.TrimSpace(*reasoning) != strings.TrimSpace(*effort) {
		return errors.New("conflicting --reasoning and --effort values; pass only one or matching values")
	}

	var paneOpts paneLaunchOptions
	if *restart {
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

	sessionID := flags.Arg(0)
	view, err := appService.GetContext(context.Background(), sessionID)
	if err != nil {
		return err
	}
	if view.External {
		return errors.New("external sessions cannot be edited by Harbor")
	}
	if view.Archived {
		return errors.New("session is archived; unarchive it before editing")
	}
	if view.Profile == nil {
		return errors.New("legacy session requires Profile review before editing options")
	}
	if view.CLI != "codex" && view.CLI != agyClient && view.CLI != claudeClient {
		return fmt.Errorf("editing session options is not supported for --client %s", view.CLI)
	}

	effortSet := setFlags["reasoning"] || setFlags["effort"]
	effortRaw := strings.TrimSpace(*reasoning)
	if !setFlags["reasoning"] {
		effortRaw = strings.TrimSpace(*effort)
	}

	var codexUpdate *codexSessionUpdate
	var agyUpdate *agyOptions
	var claudeModel string

	switch view.CLI {
	case claudeClient:
		for _, option := range []string{"clear-model", "responses-format", "sandbox", "approval",
			"service-tier", "context-window", "auto-compact", "post-turn-compact", "add-dir", "clear-add-dirs",
			"dangerously-skip-permissions", "skip-permissions", "clear-skip-permissions", "status-line"} {
			if setFlags[option] {
				return fmt.Errorf("--%s is not supported for Claude Code", option)
			}
		}
		if effortSet || setFlags["permission-mode"] || setFlags["reset"] {
			if setFlags["model"] {
				return errors.New("edit Claude launch options and Magpie model separately")
			}
			if *restart || !canEditClaudeOptions(view) {
				return errors.New("stop the Claude session before changing launch options; automatic restart is not supported for these options")
			}
			o := claudeOptionsValue(view.ClaudeOptions)
			if *reset {
				o = claudeOptions{}
			}
			if effortSet {
				o.Effort = claudeOptionFromFlag(effortRaw)
			}
			if setFlags["permission-mode"] {
				o.PermissionMode = claudeOptionFromFlag(*permissionMode)
			}
			if err := o.validate(claudeClient); err != nil {
				return err
			}
			svc, ok := appService.(claudeLaunchOptionsService)
			if !ok {
				return errors.New("Claude launch options unavailable")
			}
			if err := svc.SaveSessionClaudeOptions(view, o); err != nil {
				return err
			}
			s, err := appService.GetContext(context.Background(), view.ID)
			if err != nil {
				return err
			}
			return printEditSessionOutput(s.session, false, paneLaunchResult{}, *jsonOutput)
		}
		if !claudeMagpieSession(view.session) {
			return errors.New("--model requires a Claude Magpie session; native Claude owns its model")
		}
		claudeModel = strings.TrimSpace(*model)
		if claudeModel == "" || isInheritKeyword(claudeModel) {
			return errors.New("Claude Magpie requires --model PROVIDER/MODEL")
		}
	case "codex":
		if setFlags["permission-mode"] {
			return errors.New("--permission-mode is only supported for Claude Code or Antigravity")
		}
		if *skipPermissions || *skipPermissionsAlias || *clearSkipPermissions {
			return errors.New("--dangerously-skip-permissions and --clear-skip-permissions are only supported for --client agy")
		}
		if *clearModel {
			return errors.New("--clear-model is only supported for --client agy (for caller-only Codex Magpie use --model @codex-default)")
		}
		opts := codexOptionsValue(view.CodexOptions)
		if *reset {
			opts = codexOptions{}
		}
		update := codexSessionUpdate{}
		if setFlags["model"] {
			if view.Mode != "magpie" {
				return errors.New("--model is only supported for Codex with Magpie connection (or for --client agy)")
			}
			update.Model = strings.TrimSpace(*model)
			update.ModelSet = true
		}
		if setFlags["responses-format"] {
			if view.Mode != "magpie" {
				return errors.New("--responses-format is only supported with Magpie connection")
			}
			update.ResponsesFormat = responsesFormat(strings.TrimSpace(*responsesFmt))
			update.ResponsesSet = true
		} else if *reset && view.Mode == "magpie" && view.ResponsesFormat != "" && view.ResponsesFormat != responsesAutomatic {
			update.ResponsesFormat = responsesAutomatic
			update.ResponsesSet = true
		}
		if effortSet {
			if isInheritKeyword(effortRaw) || effortRaw == "" {
				opts.ReasoningEffort = ""
			} else {
				opts.ReasoningEffort = effortRaw
			}
		}
		if setFlags["sandbox"] {
			val := strings.TrimSpace(*sandbox)
			if isInheritKeyword(val) || val == "" {
				opts.SandboxMode = ""
			} else {
				opts.SandboxMode = val
			}
		}
		if setFlags["approval"] {
			val := strings.TrimSpace(*approval)
			if isInheritKeyword(val) || val == "" {
				opts.ApprovalPolicy = ""
			} else {
				opts.ApprovalPolicy = val
			}
		}
		if setFlags["service-tier"] {
			val := strings.TrimSpace(*serviceTier)
			if isInheritKeyword(val) || val == "" {
				opts.ServiceTier = ""
			} else {
				opts.ServiceTier = val
			}
		}
		if setFlags["context-window"] {
			val := strings.TrimSpace(*contextWindow)
			if isInheritKeyword(val) || val == "" {
				opts.ContextWindow = nil
			} else {
				parsed, err := parsePositiveInt64Flag("--context-window", val)
				if err != nil {
					return err
				}
				opts.ContextWindow = parsed
			}
		}
		if setFlags["auto-compact"] {
			val := strings.TrimSpace(*autoCompact)
			if isInheritKeyword(val) || val == "" {
				opts.AutoCompactTokenLimit = nil
			} else {
				parsed, err := parsePositiveInt64Flag("--auto-compact", val)
				if err != nil {
					return err
				}
				opts.AutoCompactTokenLimit = parsed
			}
		}
		if setFlags["post-turn-compact"] {
			val := strings.TrimSpace(*postTurnCompact)
			if isInheritKeyword(val) || val == "" {
				opts.PostTurnCompactPercent = nil
			} else {
				parsed, err := parsePostTurnCompactFlag(val)
				if err != nil {
					return err
				}
				opts.PostTurnCompactPercent = parsed
			}
		}
		if *clearAddDirs {
			opts.WritableDirs = nil
		} else if setFlags["add-dir"] {
			dirs := make([]string, 0, len(addDirs))
			for _, raw := range addDirs {
				dirs = append(dirs, normalizeCodexAddDir(raw))
			}
			opts.WritableDirs = dirs
		}
		if setFlags["status-line"] {
			val := strings.ToLower(strings.TrimSpace(*statusLine))
			if val == "inherit" {
				val = ""
			}
			opts.StatusLine = val
		}
		update.Options = opts
		codexUpdate = &update

	case agyClient:
		if setFlags["responses-format"] {
			return errors.New("--responses-format is only supported for Codex with Magpie connection")
		}
		if setFlags["approval"] {
			return errors.New("--approval is only supported for --client codex")
		}
		if setFlags["service-tier"] {
			return errors.New("--service-tier is only supported for --client codex")
		}
		if setFlags["context-window"] {
			return errors.New("--context-window is only supported for --client codex")
		}
		if setFlags["post-turn-compact"] {
			return errors.New("--post-turn-compact is only supported for --client codex")
		}
		opts := agyOptionsValue(view.AGYOptions)
		if *reset {
			opts = agyOptions{}
		}
		if *clearModel {
			opts.Model = ""
		} else if setFlags["model"] {
			val := strings.TrimSpace(*model)
			if isInheritKeyword(val) || val == "" {
				opts.Model = ""
			} else {
				opts.Model = val
				if _, embedded := agyModelEmbeddedEffort(val); embedded != "" && !effortSet {
					// Avoid stale separate --effort conflicting with a newly selected embedded-effort model.
					opts.Effort = ""
				}
			}
		}
		if effortSet {
			if isInheritKeyword(effortRaw) || effortRaw == "" {
				opts.Effort = ""
			} else {
				opts.Effort = effortRaw
			}
		}
		if setFlags["permission-mode"] {
			val := strings.TrimSpace(*permissionMode)
			if isInheritKeyword(val) || val == "" {
				opts.Mode = ""
			} else {
				opts.Mode = val
			}
		}
		if *clearSkipPermissions {
			opts.SkipPermissions = false
		} else if *skipPermissions || *skipPermissionsAlias {
			opts.SkipPermissions = true
		}
		if setFlags["sandbox"] {
			parsed, err := parseAGYSandboxFlag(*sandbox)
			if err != nil {
				return err
			}
			opts.Sandbox = parsed
		}
		if setFlags["auto-compact"] {
			val := strings.TrimSpace(*autoCompact)
			if isInheritKeyword(val) || val == "" {
				opts.AutoCompact = ""
			} else {
				opts.AutoCompact = normalizeAGYAutoCompact(val)
			}
		}
		if *clearAddDirs {
			opts.AdditionalDirs = nil
		} else if setFlags["add-dir"] {
			dirs := make([]string, 0, len(addDirs))
			for _, raw := range addDirs {
				dirs = append(dirs, normalizeAGYAdditionalDir(raw))
			}
			opts.AdditionalDirs = dirs
		}
		if setFlags["status-line"] {
			val := strings.ToLower(strings.TrimSpace(*statusLine))
			if val == "inherit" {
				val = ""
			}
			opts.StatusLine = val
		}
		agyUpdate = &opts
	}

	running := isSessionObservedRunning(view)
	if running {
		if !*restart {
			return fmt.Errorf("session %s is currently running; stop it first with 'ah stop-session --yes %s' or pass --restart to stop, apply changes, and resume", view.ID, view.ID)
		}
		req := sessionReconfigureRequest{
			Expected:     view,
			Codex:        codexUpdate,
			AGY:          agyUpdate,
			ClaudeModel:  claudeModel,
			AllowWorking: false,
			PaneOpts:     paneOpts,
		}
		if err := (harborService{}).preflightRunningReconfigure(req); err != nil {
			return err
		}
		if !*yes {
			if *jsonOutput {
				return errors.New("restarting a running session requires explicit confirmation (stops the process and accepts recovery query uncertainty); inspect 'ah show SESSION_ID' and pass --yes")
			}
			fmt.Printf("Stop %q, save the updated options, and resume the same conversation? Type yes: ", view.Name)
			var reply string
			if _, err := fmt.Scanln(&reply); err != nil || reply != "yes" {
				return errors.New("restart cancelled")
			}
		}
		res, err := (workspaceAppService{}).ReconfigureRunningSession(req)
		if err != nil {
			return err
		}
		return printEditSessionOutput(res.Session, true, res.Pane, *jsonOutput)
	}

	service, ok := appService.(sessionOptionsEditor)
	if !ok {
		return errors.New("session options are unavailable")
	}
	switch view.CLI {
	case "codex":
		err = service.SaveSessionCodexUpdate(view, *codexUpdate)
	case agyClient:
		err = service.SaveSessionAGYOptions(view, *agyUpdate)
	case claudeClient:
		err = service.SaveSessionClaudeModel(view, claudeModel)
	}
	if err != nil {
		return err
	}
	updated, err := appService.GetContext(context.Background(), view.ID)
	if err != nil {
		return err
	}
	if !*restart {
		return printEditSessionOutput(updated.session, false, paneLaunchResult{}, *jsonOutput)
	}
	if !updated.Started {
		return errors.New("options were saved, but the session has not been started yet; start it from Harbor instead of --restart")
	}
	if !*yes {
		if *jsonOutput {
			return errors.New("options were saved, but resuming requires explicit confirmation; pass --yes with --restart")
		}
		fmt.Printf("Options saved for %q. Resume the conversation now? Type yes: ", updated.Name)
		var reply string
		if _, err := fmt.Scanln(&reply); err != nil || reply != "yes" {
			return printEditSessionOutput(updated.session, false, paneLaunchResult{}, false)
		}
	}
	cli, err := resolveManagedHerdrCLI()
	if err != nil {
		return err
	}
	approved, selection, recovery, err := prepareManagedPaneResume(updated.ID, cli, nil, nil, "")
	if err != nil {
		return fmt.Errorf("options were saved, but resuming failed: %w", err)
	}
	paneRes, err := openManagedSessionPaneWithAction(approved, cli, paneOpts, launchKind("query"), "", selection, recovery)
	if err != nil {
		return fmt.Errorf("options were saved, but opening the resumed pane failed: %w", err)
	}
	return printEditSessionOutput(approved, true, paneRes, *jsonOutput)
}
