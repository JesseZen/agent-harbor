package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

type remoteMachineService interface {
	ListRemoteMachines(ctx context.Context) ([]remoteMachine, error)
	CheckRemoteMachinesStatus(ctx context.Context, labelOrID string) ([]remoteMachine, error)
	ReconnectRemoteMachine(ctx context.Context, labelOrID string) (string, error)
	RemoveRemoteMachine(ctx context.Context, profileID string) error
	LoadSSHConfigHosts() []sshConfigHost
	ProbeRemoteHost(ctx context.Context, rawTarget, port, stateDir string) (remoteProbeResult, error)
	// RunRemoteSetup emits ordered updates synchronously, up to two per planned
	// step (running and terminal). Its result includes the full plan and retry
	// checkpoints on success, failure or cancellation. A nil emit is allowed.
	RunRemoteSetup(ctx context.Context, req remoteSetupRequest, emit func(remoteStep)) (remoteSetupResult, error)
	IsRemoteServerWorkspace() bool
}

func (harborService) ListRemoteMachines(ctx context.Context) ([]remoteMachine, error) {
	rows, err := listRemoteMachines(ctx)
	for i := range rows {
		rows[i] = sanitizeRemoteMachine(rows[i])
		if !rows[i].Enabled {
			rows[i].Status = "disabled"
		}
	}
	return rows, err
}
func (harborService) CheckRemoteMachinesStatus(ctx context.Context, labelOrID string) ([]remoteMachine, error) {
	return checkRemoteMachinesStatus(ctx, labelOrID)
}
func (harborService) ReconnectRemoteMachine(ctx context.Context, labelOrID string) (string, error) {
	return reconnectRemoteMachine(ctx, labelOrID)
}
func (harborService) RemoveRemoteMachine(ctx context.Context, profileID string) error {
	return removeRemoteMachine(ctx, profileID)
}
func (harborService) LoadSSHConfigHosts() []sshConfigHost {
	return loadSSHConfigHosts("")
}
func (harborService) ProbeRemoteHost(ctx context.Context, rawTarget, port, stateDir string) (remoteProbeResult, error) {
	return probeRemoteHost(ctx, rawTarget, port, stateDir)
}
func (harborService) RunRemoteSetup(ctx context.Context, req remoteSetupRequest, emit func(remoteStep)) (remoteSetupResult, error) {
	err := ctx.Err()
	if err == nil {
		err = validateRemoteSetupRequest(req)
	}
	if err != nil {
		return newRemoteSetupRun(req, emit).finish(ctx, err)
	}
	return runRemoteSetup(ctx, normalizeRemoteSetupRequest(req), emit)
}
func (harborService) IsRemoteServerWorkspace() bool {
	return isRemoteServerWorkspace()
}

func validateRemoteProbeInput(rawTarget, port, stateDir string) (parsedSSHTarget, error) {
	parsed, err := parseSSHTargetInput(rawTarget, port)
	if err != nil {
		return parsedSSHTarget{}, err
	}
	if stateDir != "" && !validRemotePath(stateDir) {
		return parsedSSHTarget{}, errors.New("remote state directory must be an absolute path")
	}
	return parsed, nil
}

type remoteSetupRequest struct {
	Name        string
	Target      string
	Port        string
	HarborMode  remoteInstallMode
	CodexMode   remoteInstallMode // legacy single-CLI caller support
	CLIs        []string          // selected CLI IDs to install (empty by default)
	CLISource   remoteInstallMode // remote (official), cn-mirror, or local
	Binary      string
	StateDir    string
	Prefix      string
	BinDir      string
	Version     string
	Native      bool
	Probe       *remoteProbeResult
	Checkpoints remoteSetupCheckpoints
}

func validateRemoteSetupRequest(req remoteSetupRequest) error {
	name := strings.TrimSpace(req.Name)
	if name == "" || strings.ContainsAny(req.Name, "\x00\r\n") || strings.HasPrefix(name, "-") {
		return errors.New("invalid machine name")
	}
	if _, err := validateRemoteProbeInput(req.Target, req.Port, req.StateDir); err != nil {
		return err
	}
	if req.Prefix != "" && !validRemotePath(req.Prefix) {
		return errors.New("install prefix must be an absolute path")
	}
	if req.BinDir != "" && !validRemotePath(req.BinDir) {
		return errors.New("bin directory must be an absolute path")
	}
	if req.Version != "" {
		if err := validateReleaseTag(req.Version); err != nil {
			return err
		}
	}
	switch req.HarborMode {
	case "", remoteInstallNone, remoteInstallRemote, remoteInstallLocalUpload, remoteInstallAuto:
	default:
		return fmt.Errorf("unsupported Harbor install mode %q", req.HarborMode)
	}
	for _, id := range req.CLIs {
		if spec, ok := findRemoteCLISpec(id); ok && spec.isManualOnly() {
			return fmt.Errorf("%s (%s) must be installed manually on the server", spec.Name, spec.ID)
		}
	}
	return nil
}

func (spec remoteCLIInstallSpec) isManualOnly() bool {
	return !spec.CanOfficial && !spec.CanCNMirror && !spec.CanLocalUpload
}

// filterInstallableRemoteCLIs keeps catalog order followed by custom IDs in input order.
func filterInstallableRemoteCLIs(ids []string, probe *remoteProbeResult) []string {
	selected := make(map[string]bool, len(ids))
	var custom []string
	for _, raw := range ids {
		id := normalizeCLIID(raw)
		if id == "" || selected[id] || (probe != nil && probe.cliIsInstalled(id)) {
			continue
		}
		selected[id] = true
		if _, known := findRemoteCLISpec(id); !known {
			custom = append(custom, id)
		}
	}

	var ordered []string
	for _, spec := range remoteWizardCLICatalog() {
		if selected[spec.ID] && !spec.isManualOnly() {
			ordered = append(ordered, spec.ID)
		}
	}
	return append(ordered, custom...)
}

func verifiedRemoteSetupProbe(req remoteSetupRequest) *remoteProbeResult {
	if req.Probe == nil || req.Probe.OS == "" || req.Probe.Arch == "" {
		return nil
	}
	parsed, err := parseSSHTargetInput(req.Target, req.Port)
	if err != nil || req.Probe.Target != parsed.Target {
		return nil
	}
	return req.Probe
}

func normalizeRemoteSetupRequest(req remoteSetupRequest) remoteSetupRequest {
	if len(req.CLIs) == 0 {
		return req
	}
	probe := verifiedRemoteSetupProbe(req)
	seen := make(map[string]bool, len(req.CLIs))
	filtered := make([]string, 0, len(req.CLIs))
	for _, raw := range req.CLIs {
		id := normalizeCLIID(raw)
		if id == "" || seen[id] {
			continue
		}
		if spec, ok := findRemoteCLISpec(id); ok && spec.isManualOnly() {
			continue
		}
		if probe != nil && probe.cliIsInstalled(id) {
			continue
		}
		seen[id] = true
		filtered = append(filtered, id)
	}
	req.CLIs = filtered
	return req
}

func resolveRemoteSetupHarborMode(req remoteSetupRequest, checkpoints remoteSetupCheckpoints, probe remoteProbeResult) (remoteInstallMode, string, error) {
	binary := remoteSetupBinary(req, checkpoints, probe)
	mode := req.HarborMode
	if mode == remoteInstallAuto {
		mode = remoteInstallRemote
		if binary != "" {
			mode = remoteInstallNone
		}
	}
	switch mode {
	case remoteInstallRemote, remoteInstallLocalUpload:
		return mode, binary, nil
	case remoteInstallNone, "":
		if !validRemotePath(binary) {
			return mode, binary, errors.New("remote Harbor executable path is required")
		}
		return mode, binary, nil
	default:
		return mode, binary, fmt.Errorf("unsupported Harbor install mode %q", mode)
	}
}

type remoteStepState string

const (
	remoteStepPending   remoteStepState = "pending"
	remoteStepRunning   remoteStepState = "running"
	remoteStepDone      remoteStepState = "done"
	remoteStepFailed    remoteStepState = "failed"
	remoteStepSkipped   remoteStepState = "skipped"
	remoteStepCancelled remoteStepState = "cancelled"
)

type remoteStep struct {
	ID           string           `json:"id"`
	Label        string           `json:"label"`
	State        remoteStepState  `json:"state"`
	Detail       string           `json:"detail,omitempty"`
	ClientID     string           `json:"client_id,omitempty"`
	FullLog      string           `json:"full_log,omitempty"`
	IsNetwork    bool             `json:"is_network,omitempty"`
	HarborPath   string           `json:"harbor_path,omitempty"`
	Workspace    *remoteWorkspace `json:"workspace,omitempty"`
	MachineSaved bool             `json:"machine_saved,omitempty"`
}

type remoteSetupError struct {
	StepID    string
	ClientID  string
	Summary   string
	FullLog   string
	IsNetwork bool
	Cancelled bool
	Cause     error
}

func (e *remoteSetupError) Error() string {
	if strings.TrimSpace(e.Summary) != "" {
		return e.Summary
	}
	if e.Cause != nil {
		return e.Cause.Error()
	}
	return "remote setup failed"
}

func (e *remoteSetupError) Unwrap() error { return e.Cause }

// Build the ordered setup steps shown in Step 3 of the Add wizard.
// Machine preparation and saving always run BEFORE optional CLI installs so a
// CLI download/network failure never blocks saving a reachable Harbor host.
func buildRemoteSetupSteps(req remoteSetupRequest) []remoteStep {
	req = normalizeRemoteSetupRequest(req)
	steps := []remoteStep{
		{ID: "verify-ssh", Label: "Verify SSH access", State: remoteStepPending},
	}
	if req.HarborMode == remoteInstallRemote || req.HarborMode == remoteInstallAuto {
		steps = append(steps, remoteStep{ID: "install-harbor", Label: "Download & install Harbor on server", State: remoteStepPending})
	} else if req.HarborMode == remoteInstallLocalUpload {
		steps = append(steps, remoteStep{ID: "install-harbor", Label: "Download Harbor locally & upload over SSH", State: remoteStepPending})
	}
	steps = append(steps,
		remoteStep{ID: "prepare-workspace", Label: "Prepare isolated remote workspace", State: remoteStepPending},
		remoteStep{ID: "save-machine", Label: "Save machine in Herdr", State: remoteStepPending},
	)
	for _, item := range effectiveRemoteCLIPlan(req) {
		steps = append(steps, remoteStep{
			ID:       "install-cli:" + item.ID,
			Label:    item.Label,
			State:    remoteStepPending,
			ClientID: item.ID,
		})
	}
	return steps
}

type remoteSetupCheckpoints struct {
	Key           string
	HarborPath    string
	Workspace     *remoteWorkspace
	MachineSaved  bool
	CompletedCLIs map[string]bool
}

type remoteSetupOutcome string

const (
	remoteSetupSucceeded remoteSetupOutcome = "succeeded"
	remoteSetupFailed    remoteSetupOutcome = "failed"
	remoteSetupCancelled remoteSetupOutcome = "cancelled"
)

type remoteSetupResult struct {
	Outcome     remoteSetupOutcome
	Workspace   remoteWorkspace
	Steps       []remoteStep
	Checkpoints remoteSetupCheckpoints
}

type remoteSetupProgress struct {
	Completed  int
	Total      int
	ActiveStep *remoteStep
	Fraction   float64
}

// Done and skipped steps resolve work in the plan. ActiveStep is the first running step.
func summarizeRemoteSetupProgress(steps []remoteStep) remoteSetupProgress {
	progress := remoteSetupProgress{Total: len(steps)}
	for _, step := range steps {
		switch step.State {
		case remoteStepDone, remoteStepSkipped:
			progress.Completed++
		case remoteStepRunning:
			if progress.ActiveStep == nil {
				progress.ActiveStep = &step
			}
		}
	}
	if progress.Total != 0 {
		progress.Fraction = float64(progress.Completed) / float64(progress.Total)
	}
	return progress
}

func remoteSetupCheckpointKey(req remoteSetupRequest) string {
	// CLI selection and source can change independently of the saved workspace.
	return fmt.Sprintf("%q", []string{
		req.Target, req.Port, strings.TrimSpace(req.Name), req.StateDir,
		string(req.HarborMode), strings.TrimSpace(req.Binary), req.Version,
		req.Prefix, req.BinDir, strconv.FormatBool(req.Native),
	})
}

// withRemoteSetupCheckpoints takes a snapshot for req, discarding checkpoints
// whenever an input to Harbor installation, workspace preparation or machine saving changes.
func withRemoteSetupCheckpoints(req remoteSetupRequest, checkpoints remoteSetupCheckpoints) remoteSetupRequest {
	key := remoteSetupCheckpointKey(req)
	if checkpoints.Key == key {
		checkpoints.Workspace = cloneRemoteSetupWorkspace(checkpoints.Workspace)
		checkpoints.CompletedCLIs = maps.Clone(checkpoints.CompletedCLIs)
		req.Checkpoints = checkpoints
	} else {
		req.Checkpoints = remoteSetupCheckpoints{Key: key}
	}
	return req
}

func cloneRemoteSetupWorkspace(workspace *remoteWorkspace) *remoteWorkspace {
	if workspace == nil {
		return nil
	}
	copy := *workspace
	copy.Environment = slices.Clone(workspace.Environment)
	return &copy
}

type remoteSetupRun struct {
	result remoteSetupResult
	emit   func(remoteStep)
}

func newRemoteSetupRun(req remoteSetupRequest, emit func(remoteStep)) *remoteSetupRun {
	req = withRemoteSetupCheckpoints(req, req.Checkpoints)
	run := &remoteSetupRun{
		result: remoteSetupResult{
			Steps:       buildRemoteSetupSteps(req),
			Checkpoints: req.Checkpoints,
		},
		emit: emit,
	}
	if req.Checkpoints.Workspace != nil {
		run.result.Workspace = *cloneRemoteSetupWorkspace(req.Checkpoints.Workspace)
	}
	return run
}

func (r *remoteSetupRun) update(step remoteStep) {
	for i, planned := range r.result.Steps {
		if planned.ID != step.ID {
			continue
		}
		step.Label = planned.Label
		step.ClientID = planned.ClientID
		r.result.Steps[i] = step
		break
	}

	checkpoints := &r.result.Checkpoints
	if step.HarborPath != "" && (step.State == remoteStepDone || step.State == remoteStepSkipped) {
		checkpoints.HarborPath = step.HarborPath
	}
	if step.State == remoteStepDone {
		if step.Workspace != nil {
			checkpoints.Workspace = cloneRemoteSetupWorkspace(step.Workspace)
			r.result.Workspace = *cloneRemoteSetupWorkspace(step.Workspace)
		}
		if step.MachineSaved {
			checkpoints.MachineSaved = true
		}
		if step.ClientID != "" {
			if checkpoints.CompletedCLIs == nil {
				checkpoints.CompletedCLIs = make(map[string]bool)
			}
			checkpoints.CompletedCLIs[step.ClientID] = true
		}
	}

	if r.emit != nil {
		step.Workspace = cloneRemoteSetupWorkspace(step.Workspace)
		r.emit(step)
	}
}

func (r *remoteSetupRun) start(ctx context.Context, stepID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.update(remoteStep{ID: stepID, State: remoteStepRunning})
	return ctx.Err()
}

const remoteSetupCancelledDetail = "cancelled by user"

func (r *remoteSetupRun) finish(ctx context.Context, err error) (remoteSetupResult, error) {
	if err == nil {
		r.result.Outcome = remoteSetupSucceeded
		return r.result, nil
	}

	active := summarizeRemoteSetupProgress(r.result.Steps).ActiveStep
	if errors.Is(ctx.Err(), context.Canceled) || errors.Is(err, context.Canceled) {
		r.result.Outcome = remoteSetupCancelled
		cause := err
		if !errors.Is(cause, context.Canceled) {
			cause = context.Canceled
		}
		cancelled := &remoteSetupError{Cancelled: true, Summary: remoteSetupCancelledDetail, Cause: cause}
		if active != nil {
			cancelled.StepID = active.ID
			cancelled.ClientID = active.ClientID
			active.State = remoteStepCancelled
			active.Detail = remoteSetupCancelledDetail
			r.update(*active)
		}
		return r.result, cancelled
	}

	r.result.Outcome = remoteSetupFailed
	if active != nil {
		var failure *remoteSetupError
		if errors.As(err, &failure) {
			copy := *failure
			failure = &copy
		} else {
			failure = remoteSetupFailure(err, "")
		}
		failure.StepID = active.ID
		failure.ClientID = active.ClientID
		active.State = remoteStepFailed
		active.Detail = failure.Error()
		active.FullLog = failure.FullLog
		active.IsNetwork = failure.IsNetwork
		r.update(*active)
		err = failure
	}
	return r.result, err
}

func remoteSetupFailure(err error, fullLog string) *remoteSetupError {
	if fullLog == "" {
		fullLog = err.Error()
	}
	return &remoteSetupError{
		Summary:   err.Error(),
		FullLog:   fullLog,
		IsNetwork: classifyRemoteNetworkError(err.Error() + "\n" + fullLog),
		Cause:     err,
	}
}
