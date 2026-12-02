package main

import (
	"context"
	"slices"
	"sync"
)

// mockRemoteMachineService scripts remote setup without running SSH or Herdr.
// Configure it before a call and inspect its recorded fields after the call returns.
type mockRemoteMachineService struct {
	mu             sync.Mutex
	machines       []remoteMachine
	statuses       []remoteMachine
	sshHosts       []sshConfigHost
	probeResult    remoteProbeResult
	probeErr       error
	reconnectMsg   string
	reconnectErr   error
	removeErr      error
	SetupError     *remoteSetupError
	SetupWorkspace remoteWorkspace
	// BeforeStep runs after the running update for each step that executes.
	// A blocking hook can select on ctx.Done() to test mid-step cancellation.
	BeforeStep       func(ctx context.Context, step remoteStep) error
	LastSetupReq     remoteSetupRequest
	removedIDs       []string
	reconnectedIDs   []string
	SetupCalls       int
	probeCalls       int
	remoteServerHost bool
}

func (f *mockRemoteMachineService) IsRemoteServerWorkspace() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.remoteServerHost
}

func (f *mockRemoteMachineService) ListRemoteMachines(ctx context.Context) ([]remoteMachine, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]remoteMachine{}, f.machines...), nil
}

func (f *mockRemoteMachineService) CheckRemoteMachinesStatus(ctx context.Context, labelOrID string) ([]remoteMachine, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]remoteMachine{}, f.statuses...), nil
}

func (f *mockRemoteMachineService) ReconnectRemoteMachine(ctx context.Context, labelOrID string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reconnectedIDs = append(f.reconnectedIDs, labelOrID)
	return f.reconnectMsg, f.reconnectErr
}

func (f *mockRemoteMachineService) RemoveRemoteMachine(ctx context.Context, profileID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removedIDs = append(f.removedIDs, profileID)
	if f.removeErr != nil {
		return f.removeErr
	}
	next := make([]remoteMachine, 0, len(f.machines))
	for _, rm := range f.machines {
		if rm.ID != profileID {
			next = append(next, rm)
		}
	}
	f.machines = next
	return nil
}

func (f *mockRemoteMachineService) LoadSSHConfigHosts() []sshConfigHost {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]sshConfigHost{}, f.sshHosts...)
}

func (f *mockRemoteMachineService) ProbeRemoteHost(ctx context.Context, rawTarget, port, stateDir string) (remoteProbeResult, error) {
	f.mu.Lock()
	f.probeCalls++
	res, scriptedErr := f.probeResult, f.probeErr
	f.mu.Unlock()
	parsed, err := validateRemoteProbeInput(rawTarget, port, stateDir)
	if err != nil {
		return remoteProbeResult{}, err
	}
	if scriptedErr != nil {
		return res, scriptedErr
	}
	if res.Target == "" {
		res.Target = parsed.Target
	}
	return res, nil
}

var _ remoteMachineService = (*mockRemoteMachineService)(nil)

func (f *mockRemoteMachineService) RunRemoteSetup(ctx context.Context, req remoteSetupRequest, emit func(remoteStep)) (remoteSetupResult, error) {
	run := newRemoteSetupRun(req, emit)
	f.mu.Lock()
	f.SetupCalls++
	f.LastSetupReq = req
	f.LastSetupReq.CLIs = slices.Clone(req.CLIs)
	workspace, failure, beforeStep, probe := f.SetupWorkspace, f.SetupError, f.BeforeStep, f.probeResult
	f.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return run.finish(ctx, err)
	}
	if err := validateRemoteSetupRequest(req); err != nil {
		return run.finish(ctx, err)
	}
	req = normalizeRemoteSetupRequest(req)
	if probe.Target == "" {
		if parsed, err := parseSSHTargetInput(req.Target, req.Port); err == nil {
			probe.Target = parsed.Target
		}
	}
	if probe.OS == "" {
		probe.OS = "linux"
	}
	if probe.Arch == "" {
		probe.Arch = "amd64"
	}
	if vp := verifiedRemoteSetupProbe(req); vp != nil {
		probe = *vp
	}
	if workspace.ID == "" {
		workspace = remoteWorkspace{
			Version:    1,
			ID:         "00000000000000000000000000000001",
			State:      req.StateDir,
			Executable: "/srv/harbor/herdr/bin/remote-herdr",
			Session:    herdrSession,
		}
	}
	if workspace.State == "" {
		workspace.State = "/srv/harbor"
	}

	checkpoints := run.result.Checkpoints
	var resolvedMode remoteInstallMode
	var binary string
	for _, step := range run.result.Steps {
		if err := ctx.Err(); err != nil {
			return run.finish(ctx, err)
		}
		reuse := false
		switch step.ID {
		case "verify-ssh":
			step.Detail = probe.OS + "/" + probe.Arch
		case "install-harbor":
			if req.HarborMode == remoteInstallAuto && binary != "" {
				step.State = remoteStepSkipped
				step.Detail = binary
				step.HarborPath = binary
				run.update(step)
				continue
			}
			step.HarborPath = checkpoints.HarborPath
			reuse = step.HarborPath != ""
			if step.HarborPath == "" {
				step.HarborPath = "/home/dev/.local/bin/agent-harbor"
			}
			step.Detail = step.HarborPath
		case "prepare-workspace":
			if resolvedMode == remoteInstallNone || resolvedMode == "" {
				run.result.Checkpoints.HarborPath = binary
			}
			step.Workspace = &workspace
			if checkpoints.Workspace != nil && checkpoints.Workspace.ID != "" {
				step.Workspace = checkpoints.Workspace
				reuse = true
			}
			step.Detail = step.Workspace.State
		case "save-machine":
			step.MachineSaved = true
			step.Detail = req.Name
			reuse = checkpoints.MachineSaved
		default:
			step.Detail = "installed"
			reuse = checkpoints.CompletedCLIs[step.ClientID]
		}

		if !reuse {
			if err := run.start(ctx, step.ID); err != nil {
				return run.finish(ctx, err)
			}
			if beforeStep != nil {
				running := remoteStep{ID: step.ID, Label: step.Label, ClientID: step.ClientID, State: remoteStepRunning}
				if err := beforeStep(ctx, running); err != nil {
					return run.finish(ctx, err)
				}
			}
			if err := ctx.Err(); err != nil {
				return run.finish(ctx, err)
			}
			if failure != nil && failure.StepID == step.ID {
				return run.finish(ctx, failure)
			}
			if step.MachineSaved {
				f.mu.Lock()
				f.machines = append(f.machines, remoteMachine{
					ID: "prof-new", Label: req.Name, Target: req.Target, Session: herdrSession,
					Enabled: true, Status: "reachable", RemoteExecutable: run.result.Workspace.Executable,
				})
				f.mu.Unlock()
			}
		}
		step.State = remoteStepDone
		run.update(step)
		if step.ID == "verify-ssh" {
			var err error
			resolvedMode, binary, err = resolveRemoteSetupHarborMode(req, checkpoints, probe)
			if err != nil {
				return run.finish(ctx, err)
			}
		}
	}
	return run.finish(ctx, nil)
}
