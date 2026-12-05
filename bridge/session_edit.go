package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"time"
)

type codexSessionUpdate struct {
	Options         codexOptions    `json:"options"`
	Model           string          `json:"model,omitempty"`
	ModelSet        bool            `json:"model_set,omitempty"`
	ResponsesFormat responsesFormat `json:"responses_format,omitempty"`
	ResponsesSet    bool            `json:"responses_set,omitempty"`
}

type resolvedCodexUpdate struct {
	options            codexOptions
	model              string
	modelChanged       bool
	responsesFormat    responsesFormat
	responsesLiteModel string
	responsesChanged   bool
}

type sessionReconfigureRequest struct {
	Expected     sessionView         `json:"expected"`
	Codex        *codexSessionUpdate `json:"codex,omitempty"`
	AGY          *agyOptions         `json:"agy,omitempty"`
	ClaudeModel  string              `json:"claude_model,omitempty"`
	AllowWorking bool                `json:"allow_working,omitempty"`
	PaneOpts     paneLaunchOptions   `json:"pane_opts"`
}

type sessionReconfigureResult struct {
	Session   session          `json:"session"`
	Restarted bool             `json:"restarted"`
	Pane      paneLaunchResult `json:"pane,omitempty"`
}

type codexSessionUpdateService interface {
	SaveSessionCodexUpdate(sessionView, codexSessionUpdate) error
}

type codexSessionReasoningModelService interface {
	SessionCodexReasoningChoicesForModel(session, string) (codexReasoningChoices, error)
}

type codexSessionCatalogService interface {
	SessionMagpieCatalog(session) ([]catalogModel, error)
}

type sessionReconfigureService interface {
	ReconfigureRunningSession(sessionReconfigureRequest) (sessionReconfigureResult, error)
}

func isSessionObservedRunning(v sessionView) bool {
	return v.Running || v.Runtime.Presence == "observed"
}

type claudeSessionModelService interface {
	SessionMagpieCatalog(session) ([]catalogModel, error)
	SaveSessionClaudeModel(sessionView, string) error
}

func canOpenSessionOptions(v sessionView) bool {
	if v.External || v.Archived || v.Profile == nil {
		return false
	}
	if claudeMagpieSession(v.session) {
		return v.Profile.Client == claudeClient
	}
	if v.CLI != "codex" && v.CLI != agyClient {
		return false
	}
	return canEditCodexOptions(v) || canEditAGYOptions(v) || isSessionObservedRunning(v)
}

func runningRestartBlockReason(v sessionView) string {
	if v.External {
		return "external sessions cannot be reconfigured by Harbor"
	}
	if v.Archived {
		return "session is archived; unarchive it before editing"
	}
	if v.Profile == nil {
		return "legacy session requires Profile review before editing options"
	}
	if v.CLI != "codex" && v.CLI != agyClient && !claudeMagpieSession(v.session) {
		return fmt.Sprintf("editing session options is not supported for %s", v.CLI)
	}
	if v.Runtime.Activity == "blocked" {
		return "session is waiting for interactive approval in its pane; inspect or stop it before restarting"
	}
	if !v.Started {
		return "session has not finished starting; wait or stop it before restarting"
	}
	if recoveryConflict(v.session) {
		return "session has a conversation conflict; stop it and review recovery interactively in Harbor"
	}
	candidates, err := recoveryCandidates(v.session)
	if err != nil {
		return "conversation identity is not ready for automatic recovery; stop the session to review and edit options"
	}
	if len(candidates) != 1 {
		return "session requires interactive recovery target selection; stop the session to edit options"
	}
	if err := queryReferenceCheck(v.session); err != nil {
		return "conversation identity is not ready for automatic recovery; stop the session to review and edit options"
	}
	return ""
}

func (h harborService) SessionMagpieCatalog(s session) ([]catalogModel, error) {
	return h.sessionMagpieCatalog(s)
}

func (h harborService) sessionMagpieCatalog(s session) ([]catalogModel, error) {
	if claudeMagpieSession(s) {
		if err := validateProfileLaunch(s); err != nil {
			return nil, err
		}
		return claudeSessionMagpieCatalog(context.Background(), s, "")
	}
	if s.Profile == nil || s.InstanceID == "" {
		return nil, errors.New("session has no recorded Profile or Magpie instance")
	}
	env, err := h.ResolveProfileClient(profileClientRequest{Binding: *s.Profile})
	if err != nil {
		return nil, err
	}
	registry, err := loadMagpieRegistry()
	if err != nil {
		return nil, err
	}
	instance, ok := registry.find(s.InstanceID)
	if !ok {
		return nil, errors.New("Magpie instance not found")
	}
	if instance.Kind == "managed" {
		if err := requireManagedAntigravityIsolation(instance.Address); err != nil {
			return nil, err
		}
	}
	if env.Kind == profileIsolated {
		if err := requireProfileSafeGateway(instance.Address); err != nil {
			return nil, err
		}
	}
	var official func() []catalogModel
	if joinedCodex(s) {
		if err := requireCallerOnlyGateway(instance.Address); err != nil {
			return nil, err
		}
		official = func() []catalogModel { return cachedCodexModelsIn(env.Home) }
	}
	models, err := fetchCatalogWithOfficial(instance.Address, official)
	if err != nil {
		return nil, err
	}
	enrichCatalogEfforts(instance.Address, models)
	return models, nil
}

func (h harborService) validateCodexSessionUpdate(ctx context.Context, expected sessionView, update codexSessionUpdate) (resolvedCodexUpdate, error) {
	if expected.CLI != "codex" || expected.Profile == nil {
		return resolvedCodexUpdate{}, errors.New("only Profile-bound Codex sessions can change Codex options")
	}
	if err := update.Options.validate("codex", true); err != nil {
		return resolvedCodexUpdate{}, err
	}
	if update.Options.StatusLine == "harbor" {
		env, err := h.ResolveProfileClient(profileClientRequest{Binding: *expected.Profile})
		if err != nil {
			return resolvedCodexUpdate{}, err
		}
		if _, err := checkCodexStatusLine(ctx, "", env.Environment); err != nil {
			return resolvedCodexUpdate{}, err
		}
	}
	targetModel := expected.MagpieModel
	if update.ModelSet {
		if expected.Mode != "magpie" {
			return resolvedCodexUpdate{}, errors.New("--model is only supported for Codex with Magpie connection (or Antigravity CLI)")
		}
		targetModel = strings.TrimSpace(update.Model)
		if targetModel == "" {
			return resolvedCodexUpdate{}, errors.New("model cannot be empty")
		}
		if isBlockedAntigravityModelID(targetModel) {
			return resolvedCodexUpdate{}, errors.New("Magpie Antigravity routes (antigravity, agy-cli, antigravity-plugin) are disabled in Harbor; choose another provider or run Antigravity CLI natively")
		}
	}
	targetFormat := expected.ResponsesFormat
	if update.ResponsesSet {
		if expected.Mode != "magpie" {
			return resolvedCodexUpdate{}, errors.New("--responses-format is only supported with Magpie connection")
		}
		targetFormat = update.ResponsesFormat
		if targetFormat == "" {
			targetFormat = responsesAutomatic
		}
	}
	resolved := resolvedCodexUpdate{
		options:            update.Options,
		model:              targetModel,
		modelChanged:       update.ModelSet,
		responsesFormat:    expected.ResponsesFormat,
		responsesLiteModel: expected.ResponsesLiteModel,
	}
	if expected.Mode == "magpie" && (update.ModelSet || update.ResponsesSet) {
		if expected.InstanceID == "" {
			return resolvedCodexUpdate{}, errors.New("session has no recorded Magpie instance")
		}
		models, err := h.sessionMagpieCatalog(expected.session)
		if err != nil {
			return resolvedCodexUpdate{}, err
		}
		var matched *catalogModel
		for i := range models {
			if models[i].ID == targetModel {
				matched = &models[i]
				break
			}
		}
		if matched == nil {
			return resolvedCodexUpdate{}, fmt.Errorf("selected Magpie model or routing group %q is unavailable in instance %s", targetModel, expected.InstanceID)
		}
		if update.Options.ReasoningEffort != "" && len(matched.SupportedEfforts) > 0 && !slices.Contains(matched.SupportedEfforts, update.Options.ReasoningEffort) {
			return resolvedCodexUpdate{}, &codexOptionError{"Reasoning", fmt.Sprintf("%s is not advertised for %s; choose Inherited or a supported effort", update.Options.ReasoningEffort, targetModel)}
		}
		draft := sessionDraft{
			Model:           targetModel,
			ResponsesFormat: targetFormat,
		}
		if err := draft.resolveResponsesFormat(matched.SupportsResponsesLite); err != nil {
			return resolvedCodexUpdate{}, err
		}
		if draft.ResponsesLiteModel != "" {
			address := expected.MagpieURL
			if registry, regErr := loadMagpieRegistry(); regErr == nil {
				if inst, ok := registry.find(expected.InstanceID); ok && inst.Address != "" {
					address = inst.Address
				}
			}
			if err := requireMagpieResponsesLite(address, draft.ResponsesLiteModel); err != nil {
				return resolvedCodexUpdate{}, err
			}
		}
		resolved.responsesFormat = draft.ResponsesFormat
		if resolved.responsesFormat == "" {
			resolved.responsesFormat = responsesAutomatic
		}
		resolved.responsesLiteModel = draft.ResponsesLiteModel
		resolved.responsesChanged = true
	}
	return resolved, nil
}

func (h harborService) SaveSessionCodexUpdate(expected sessionView, update codexSessionUpdate) error {
	if !canEditCodexOptions(expected) {
		return errors.New("only stopped, Profile-bound Codex sessions can change options")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	resolved, err := h.validateCodexSessionUpdate(ctx, expected, update)
	if err != nil {
		return err
	}
	return h.WithProfileClient(ctx, profileClientRequest{*expected.Profile}, profileConfig, func(scope profileClientScope) error {
		lock, err := lockSession(expected.ID)
		if err != nil {
			return err
		}
		defer lock.Close()
		if err := validateLaunchState(expected.session); err != nil {
			return err
		}
		// Verify record freshness before mutating any session-owned Codex profile file.
		current, err := getSession(expected.ID)
		if err != nil {
			return err
		}
		if !sameSession(current, expected.session) {
			return errors.New("session changed; review it again")
		}
		if resolved.modelChanged && expected.Mode == "magpie" && !joinedCodex(expected.session) {
			if err := updateMagpieCodexProfileModel(expected.ID, resolved.model, resolved.options.ReasoningEffort, expected.Started, scope.Environment.Environment); err != nil {
				return err
			}
		}
		return withSessions(func(records []session) ([]session, error) {
			for index := range records {
				if records[index].ID == expected.ID && sameSession(records[index], expected.session) {
					records[index].CodexOptions = resolved.options.saved()
					if resolved.modelChanged {
						records[index].MagpieModel = resolved.model
						if joinedCodex(records[index]) {
							records[index].MagpieModelOverride = resolved.model != codexDefaultModel
						}
					}
					if resolved.responsesChanged {
						records[index].ResponsesFormat = resolved.responsesFormat
						records[index].ResponsesLiteModel = resolved.responsesLiteModel
					}
					return records, nil
				}
			}
			return nil, errors.New("session changed; review it again")
		})
	})
}

func validateClaudeSessionModel(ctx context.Context, s session, model string) error {
	if !claudeMagpieSession(s) {
		return errors.New("Claude model editing requires a Magpie session")
	}
	if model == "" || isInheritKeyword(model) {
		return errors.New("Claude Magpie requires an explicit provider/model")
	}
	if err := validateProfileLaunch(s); err != nil {
		return err
	}
	models, err := claudeSessionMagpieCatalog(ctx, s, "")
	if err != nil {
		return err
	}
	return requireClaudeMagpieModel(models, model)
}

func (h harborService) SaveSessionClaudeModel(expected sessionView, model string) error {
	if expected.External || expected.Archived || isSessionObservedRunning(expected) {
		return errors.New("only stopped Harbor Claude Magpie sessions can change model")
	}
	model = strings.TrimSpace(model)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := validateClaudeSessionModel(ctx, expected.session, model); err != nil {
		return err
	}
	release, err := acquireProfileClient(ctx, *expected.Profile)
	if err != nil {
		return err
	}
	defer release()
	lock, err := lockSession(expected.ID)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := validateLaunchState(expected.session); err != nil {
		return err
	}
	return changeSessionRecordLocked(expected.ID, func(current session) (*session, error) {
		if !sameSession(current, expected.session) {
			return nil, errors.New("session changed; review it again")
		}
		evidence, err := claudeMagpieConnectionEvidence(current)
		if err != nil {
			return nil, err
		}
		updatedEvidence := *current.ClaudeEnvironment
		updatedEvidence.AuthMethod = evidence.AuthMethod
		updatedEvidence.BaseURL = evidence.BaseURL
		updatedEvidence.MagpieURL = evidence.MagpieURL
		updatedEvidence.MagpieModel = model
		current.ClaudeEnvironment = &updatedEvidence
		current.MagpieModel = model
		current.MagpieModelOverride = true
		return &current, nil
	})
}

func (h harborService) preflightRunningReconfigure(req sessionReconfigureRequest) error {
	v := req.Expected
	if !isSessionObservedRunning(v) {
		return errors.New("session is not running; edit it directly without --restart")
	}
	if reason := runningRestartBlockReason(v); reason != "" {
		return errors.New(reason)
	}
	if !req.AllowWorking && v.Runtime.Activity == "working" {
		if v.HerdrPane != "" {
			return fmt.Errorf("session is currently working in pane %s; wait until it is idle/done, or interrupt it (e.g. herdr agent send-keys %s esc) and stop it first", v.HerdrPane, v.HerdrPane)
		}
		return errors.New("session is currently working; wait until it is idle/done or stop it first")
	}
	if err := verifyStopProcess(v.session); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	switch v.CLI {
	case "codex":
		if req.Codex == nil {
			return errors.New("Codex update is required")
		}
		if _, err := h.validateCodexSessionUpdate(ctx, v, *req.Codex); err != nil {
			return err
		}
	case agyClient:
		if req.AGY == nil {
			return errors.New("Antigravity update is required")
		}
		if err := req.AGY.validate(agyClient, true); err != nil {
			return err
		}
	case claudeClient:
		if err := validateClaudeSessionModel(ctx, v.session, req.ClaudeModel); err != nil {
			return err
		}
		current, _, err := currentRuntime(v.ID)
		if err != nil {
			return err
		}
		if !sameSession(current.session, v.session) || !sameRuntimeTarget(current.Runtime, v.Runtime) {
			return errors.New("Claude runtime changed; review the session before restarting")
		}
		workingConfirmed := req.AllowWorking && v.Runtime.Activity == "working" && current.Runtime.Activity == "working"
		if current.Runtime.Activity != "idle" && current.Runtime.Activity != "done" && !workingConfirmed {
			return errors.New("wait until the Claude session is idle/done before restarting")
		}
	default:
		return fmt.Errorf("reconfiguring session options is not supported for %s", v.CLI)
	}
	if _, err := resolveManagedHerdrCLI(); err != nil {
		return err
	}
	return nil
}

func (h harborService) ReconfigureRunningSession(req sessionReconfigureRequest) (sessionReconfigureResult, error) {
	opts, err := normalizePaneLaunchOptions(req.PaneOpts)
	if err != nil {
		return sessionReconfigureResult{}, err
	}
	req.PaneOpts = opts
	if err := h.preflightRunningReconfigure(req); err != nil {
		return sessionReconfigureResult{}, err
	}
	executable, err := os.Executable()
	if err != nil {
		return sessionReconfigureResult{}, err
	}
	input, err := json.Marshal(req)
	if err != nil {
		return sessionReconfigureResult{}, err
	}
	worker := exec.Command(executable, "_reconfigure-session")
	worker.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	worker.Stdin = bytes.NewReader(input)
	var stdout, stderr bytes.Buffer
	worker.Stdout = &stdout
	worker.Stderr = &stderr
	if err := worker.Run(); err != nil {
		if message := strings.TrimSpace(stderr.String()); message != "" {
			return sessionReconfigureResult{}, errors.New(message)
		}
		return sessionReconfigureResult{}, fmt.Errorf("reconfigure worker: %w", err)
	}
	var result sessionReconfigureResult
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		return sessionReconfigureResult{}, fmt.Errorf("invalid reconfigure result: %w", err)
	}
	return result, nil
}

func (h harborService) finishReconfigureSession(req sessionReconfigureRequest) (sessionReconfigureResult, error) {
	opts, err := normalizePaneLaunchOptions(req.PaneOpts)
	if err != nil {
		return sessionReconfigureResult{}, err
	}
	req.PaneOpts = opts
	if err := h.preflightRunningReconfigure(req); err != nil {
		return sessionReconfigureResult{}, err
	}
	cli, err := resolveManagedHerdrCLI()
	if err != nil {
		return sessionReconfigureResult{}, err
	}
	approval := sessionApproval{
		Session:     req.Expected.session,
		Observation: &req.Expected.Runtime,
		Confirmed:   true,
	}
	// Stop the running client without closing its pane yet so we save options
	// first (avoiding losing edits if closing the pane terminates the caller).
	if err := h.stop(approval, false); err != nil {
		return sessionReconfigureResult{}, fmt.Errorf("could not stop session before applying options: %w", err)
	}
	deadline := time.Now().Add(launchStateRetryWindow)
	var stoppedView sessionView
	for {
		v, getErr := h.Get(req.Expected.ID)
		if getErr != nil {
			return sessionReconfigureResult{}, fmt.Errorf("session stopped, but record lookup failed: %w", getErr)
		}
		if v.RunToken != req.Expected.RunToken {
			return sessionReconfigureResult{}, errors.New("session started another run while stopping; review it again")
		}
		if !v.Running && v.Runtime.Presence != "observed" && !processGroupActive(v.ProcessGroup) && !sessionLaunchPending(v.session) {
			stoppedView = v
			break
		}
		if !time.Now().Before(deadline) {
			return sessionReconfigureResult{}, errors.New("session stopped, but final exit state is still settling; edit and resume manually")
		}
		time.Sleep(50 * time.Millisecond)
	}
	switch stoppedView.CLI {
	case "codex":
		if err := h.SaveSessionCodexUpdate(stoppedView, *req.Codex); err != nil {
			return sessionReconfigureResult{}, fmt.Errorf("session stopped, but saving options failed: %w", err)
		}
	case agyClient:
		if err := h.SaveSessionAGYOptions(stoppedView, *req.AGY); err != nil {
			return sessionReconfigureResult{}, fmt.Errorf("session stopped, but saving options failed: %w", err)
		}
	case claudeClient:
		if stoppedView.Conversation == nil || stoppedView.Conversation.Reference != req.Expected.Conversation.Reference ||
			recoveryConflict(stoppedView.session) || queryReferenceCheck(stoppedView.session) != nil {
			return sessionReconfigureResult{}, errors.New("Claude conversation changed while stopping; review its recovery target")
		}
		for {
			err := h.SaveSessionClaudeModel(stoppedView, req.ClaudeModel)
			if err == nil {
				break
			}
			if !errors.Is(err, errSessionLockBusy) || !time.Now().Before(deadline) {
				return sessionReconfigureResult{}, fmt.Errorf("session stopped, but saving the model failed: %w", err)
			}
			time.Sleep(50 * time.Millisecond)
		}
	default:
		return sessionReconfigureResult{}, fmt.Errorf("unsupported client %q", stoppedView.CLI)
	}
	// Close the old stopped pane (best-effort if already closed by Herdr on exit)
	// before opening the resumed pane.
	if updatedRecord, recErr := getSession(req.Expected.ID); recErr == nil && updatedRecord.HerdrPane != "" {
		_ = h.closeStoppedPane(updatedRecord, &req.Expected.Runtime, true)
	}
	approved, selection, recovery, err := prepareManagedPaneResume(req.Expected.ID, cli, nil, nil, "")
	if err != nil {
		return sessionReconfigureResult{}, fmt.Errorf("options saved and session stopped, but resuming failed: %w; resume manually in Harbor", err)
	}
	paneRes, err := openManagedSessionPaneWithAction(approved, cli, req.PaneOpts, launchKind("query"), "", selection, recovery)
	if err != nil {
		return sessionReconfigureResult{}, fmt.Errorf("options saved and session stopped, but opening the resumed pane failed: %w; resume manually in Harbor", err)
	}
	return sessionReconfigureResult{
		Session:   approved,
		Restarted: true,
		Pane:      paneRes,
	}, nil
}
