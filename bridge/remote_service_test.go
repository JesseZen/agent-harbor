package main

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestRemoteSetupServiceValidationParity(t *testing.T) {
	fixture := newRemoteSetupStub(t)
	for _, tc := range []struct {
		name      string
		change    func(*remoteSetupRequest)
		wantError string
		verifySSH bool
	}{
		{name: "blank name", change: func(r *remoteSetupRequest) { r.Name = " \t " }, wantError: "invalid machine name"},
		{name: "name starts with a dash", change: func(r *remoteSetupRequest) { r.Name = " -Build" }, wantError: "invalid machine name"},
		{name: "name with a newline", change: func(r *remoteSetupRequest) { r.Name = "Build\n" }, wantError: "invalid machine name"},
		{name: "invalid target", change: func(r *remoteSetupRequest) { r.Target = "-invalid" }, wantError: "invalid SSH target"},
		{name: "relative state directory", change: func(r *remoteSetupRequest) { r.StateDir = "state" }, wantError: "remote state directory must be an absolute path"},
		{name: "relative prefix", change: func(r *remoteSetupRequest) { r.Prefix = "packages/harbor" }, wantError: "install prefix must be an absolute path"},
		{name: "relative bin directory", change: func(r *remoteSetupRequest) { r.BinDir = "bin" }, wantError: "bin directory must be an absolute path"},
		{name: "invalid release tag", change: func(r *remoteSetupRequest) { r.Version = "../latest" }, wantError: "invalid release tag"},
		{name: "unsupported Harbor mode", change: func(r *remoteSetupRequest) { r.HarborMode = remoteInstallCNMirror }, wantError: "unsupported Harbor install mode"},
		{
			name:      "missing existing binary path",
			change:    func(r *remoteSetupRequest) { r.HarborMode = remoteInstallNone },
			wantError: "remote Harbor executable path is required",
			verifySSH: true,
		},
		{
			name: "relative existing binary path",
			change: func(r *remoteSetupRequest) {
				r.HarborMode = remoteInstallNone
				r.Binary = "bin/agent-harbor"
			},
			wantError: "remote Harbor executable path is required",
			verifySSH: true,
		},
		{
			name:      "manual-only CLI",
			change:    func(r *remoteSetupRequest) { r.CLIs = []string{"codex", " AGY "} },
			wantError: "Antigravity (agy) must be installed manually on the server",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := fixture.req
			tc.change(&req)
			var transitions, calls []string
			if tc.verifySSH {
				transitions = []string{"verify-ssh running", "verify-ssh done"}
				calls = []string{"herdr-help", "herdr-list", "verify-ssh"}
			}
			start := len(fixture.calls(t))
			real := recordRemoteSetup(t.Context(), harborService{}, req, nil)
			assertRemoteSetupAttempt(t, req, real, remoteSetupFailed, transitions)
			if !strings.Contains(real.err.Error(), tc.wantError) {
				t.Fatalf("error = %v, want %q", real.err, tc.wantError)
			}
			if got := fixture.calls(t)[start:]; !slices.Equal(got, calls) {
				t.Fatalf("setup subprocess calls = %v, want %v", got, calls)
			}
			wantCheckpoints := remoteSetupCheckpoints{Key: remoteSetupCheckpointKey(req)}
			if !reflect.DeepEqual(real.result.Checkpoints, wantCheckpoints) {
				t.Fatalf("checkpoints = %+v, want %+v", real.result.Checkpoints, wantCheckpoints)
			}

			mock := recordRemoteSetup(t.Context(), &mockRemoteMachineService{}, req, nil)
			assertRemoteSetupAttempt(t, req, mock, remoteSetupFailed, transitions)
			if !reflect.DeepEqual(mock, real) {
				t.Fatalf("mock attempt = %+v, want production attempt %+v", mock, real)
			}
		})
	}
}

func TestRemoteProbeServiceValidationParity(t *testing.T) {
	fixture := newRemoteSetupStub(t)
	for _, tc := range []struct {
		name, target, port, state, wantError string
	}{
		{name: "invalid target", target: "-invalid", wantError: "invalid SSH target"},
		{name: "invalid port", target: "workbox", port: "65536", wantError: "SSH port must be between 1 and 65535"},
		{name: "relative state directory", target: "workbox", state: "state", wantError: "remote state directory must be an absolute path"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mock := &mockRemoteMachineService{probeResult: remoteProbeResult{OS: "linux"}}
			want, wantErr := (harborService{}).ProbeRemoteHost(t.Context(), tc.target, tc.port, tc.state)
			if wantErr == nil || !strings.Contains(wantErr.Error(), tc.wantError) {
				t.Fatalf("production error = %v, want %q", wantErr, tc.wantError)
			}
			got, err := mock.ProbeRemoteHost(t.Context(), tc.target, tc.port, tc.state)
			if !reflect.DeepEqual(got, want) || !reflect.DeepEqual(err, wantErr) {
				t.Fatalf("mock probe = (%+v, %v), want (%+v, %v)", got, err, want, wantErr)
			}
		})
	}
	if calls := fixture.calls(t); len(calls) != 0 {
		t.Fatalf("invalid probe started subprocesses: %v", calls)
	}
}

func TestRemoteProbeMockTargetAndScriptedError(t *testing.T) {
	mock := &mockRemoteMachineService{}
	res, err := mock.ProbeRemoteHost(t.Context(), "ssh -l dev workbox", "2222", "")
	if err != nil || res.Target != "ssh://dev@workbox:2222" {
		t.Fatalf("probe target = %q, error = %v", res.Target, err)
	}
	mock.probeResult = remoteProbeResult{Target: "workbox"}
	res, err = mock.ProbeRemoteHost(t.Context(), "ssh -l dev workbox", "2222", "")
	if err != nil || res.Target != mock.probeResult.Target {
		t.Fatalf("scripted probe target = %q, error = %v", res.Target, err)
	}
	mock.probeErr = errors.New("scripted probe failure")
	res, err = mock.ProbeRemoteHost(t.Context(), "-invalid", "", "relative")
	if err != mock.probeErr || res.Target != mock.probeResult.Target {
		t.Fatalf("scripted probe target = %q, error = %v", res.Target, err)
	}
}

func TestRemoteFilterInstallableCLIs(t *testing.T) {
	ids := []string{" Tool-B ", "PI", "Gemini-CLI", "AGY", "CLAUDE-CODE", "Codex", "claude", "tool-a", "tool-b", "gemini", ""}
	probe := &remoteProbeResult{
		CLIStatuses: []remoteCLIStatus{
			{ID: "gemini", Installed: true},
			{ID: "pi", Installed: true, Compatibility: "unsupported"},
		},
		DetectedCLIs: map[string]string{"tool-b": "/usr/bin/tool-b"},
	}
	for _, tc := range []struct {
		name  string
		probe *remoteProbeResult
		want  []string
	}{
		{name: "without probe", want: []string{"codex", "claude", "gemini", "pi", "tool-b", "tool-a"}},
		{name: "with probe", probe: probe, want: []string{"codex", "claude", "pi", "tool-a"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := filterInstallableRemoteCLIs(ids, tc.probe); !slices.Equal(got, tc.want) {
				t.Fatalf("installable CLIs = %v, want %v", got, tc.want)
			}
		})
	}
}
