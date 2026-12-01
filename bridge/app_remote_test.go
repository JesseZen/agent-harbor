package main

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

type fakeRemoteAppService struct {
	*fakeApplicationService
	mu               sync.Mutex
	machines         []remoteMachine
	statuses         []remoteMachine
	sshHosts         []sshConfigHost
	probeResult      remoteProbeResult
	probeErr         error
	reconnectMsg     string
	reconnectErr     error
	removeErr        error
	setupErr         error
	setupWS          remoteWorkspace
	lastSetupReq     remoteSetupRequest
	removedIDs       []string
	reconnectedIDs   []string
	setupCalls       int
	probeCalls       int
	remoteServerHost bool
}

func (f *fakeRemoteAppService) IsRemoteServerWorkspace() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.remoteServerHost
}

func (f *fakeRemoteAppService) ListRemoteMachines(ctx context.Context) ([]remoteMachine, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]remoteMachine{}, f.machines...), nil
}

func (f *fakeRemoteAppService) CheckRemoteMachinesStatus(ctx context.Context, labelOrID string) ([]remoteMachine, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]remoteMachine{}, f.statuses...), nil
}

func (f *fakeRemoteAppService) ReconnectRemoteMachine(ctx context.Context, labelOrID string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reconnectedIDs = append(f.reconnectedIDs, labelOrID)
	return f.reconnectMsg, f.reconnectErr
}

func (f *fakeRemoteAppService) RemoveRemoteMachine(ctx context.Context, profileID string) error {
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

func (f *fakeRemoteAppService) LoadSSHConfigHosts() []sshConfigHost {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]sshConfigHost{}, f.sshHosts...)
}

func (f *fakeRemoteAppService) ProbeRemoteHost(ctx context.Context, rawTarget, port, stateDir string) (remoteProbeResult, error) {
	f.mu.Lock()
	f.probeCalls++
	res, err := f.probeResult, f.probeErr
	f.mu.Unlock()
	if res.Target == "" {
		res.Target = rawTarget
	}
	return res, err
}

func (f *fakeRemoteAppService) RunRemoteSetup(ctx context.Context, req remoteSetupRequest, emit func(remoteStep)) (remoteWorkspace, error) {
	f.mu.Lock()
	f.setupCalls++
	f.lastSetupReq = req
	ws, err := f.setupWS, f.setupErr
	f.mu.Unlock()
	steps := buildRemoteSetupSteps(req)
	var rErr *remoteSetupError
	failStepID := ""
	if err != nil {
		if re, ok := err.(*remoteSetupError); ok {
			rErr = re
			failStepID = re.StepID
		}
	}
	for i, st := range steps {
		st.State = remoteStepRunning
		emit(st)
		shouldFail := false
		if err != nil {
			if failStepID != "" {
				shouldFail = st.ID == failStepID
			} else {
				shouldFail = i == 1
			}
		}
		if shouldFail {
			st.State = remoteStepFailed
			st.Detail = err.Error()
			if rErr != nil {
				st.FullLog = rErr.FullLog
				st.IsNetwork = rErr.IsNetwork
				st.ClientID = rErr.ClientID
			} else {
				st.IsNetwork = classifyRemoteNetworkError(err.Error())
			}
			emit(st)
			if strings.HasPrefix(st.ID, "install-cli:") {
				return ws, err
			}
			return remoteWorkspace{}, err
		}
		st.State = remoteStepDone
		switch st.ID {
		case "install-harbor":
			st.HarborPath = "/home/dev/.local/bin/agent-harbor"
		case "prepare-workspace":
			cp := ws
			st.Workspace = &cp
		case "save-machine":
			st.MachineSaved = true
		}
		emit(st)
	}
	if err != nil {
		return remoteWorkspace{}, err
	}
	f.mu.Lock()
	f.machines = append(f.machines, remoteMachine{
		ID:      "prof-new",
		Label:   req.Name,
		Target:  req.Target,
		Session: herdrSession,
		Enabled: true,
		Status:  "reachable",
	})
	f.mu.Unlock()
	return ws, nil
}

func newRemoteTestModel(svc *fakeRemoteAppService) harborModel {
	m := newHarborModel(svc)
	m.refreshing = false
	m.width, m.height = 100, 30
	m.screen = "magpie"
	return m
}

func drainCmd(m harborModel, cmd tea.Cmd) harborModel {
	for i := 0; i < 20 && cmd != nil; i++ {
		msg := cmd()
		if msg == nil {
			break
		}
		if batch, ok := msg.(tea.BatchMsg); ok {
			for _, sub := range batch {
				if sub != nil {
					m = drainCmd(m, sub)
				}
			}
			break
		}
		var next tea.Model
		next, cmd = m.Update(msg)
		m = next.(harborModel)
	}
	return m
}

func TestConnectionsSubViewSwitchAndMainTabNavigation(t *testing.T) {
	svc := &fakeRemoteAppService{
		fakeApplicationService: &fakeApplicationService{},
		machines: []remoteMachine{
			{ID: "prof-1", Label: "Build", Target: "workbox", Session: herdrSession, Enabled: true, RemoteExecutable: "/srv/remote-herdr"},
			{ID: "prof-2", Label: "Lab", Target: "dev@10.0.0.8", Session: herdrSession, Enabled: true},
		},
		statuses: []remoteMachine{
			{ID: "prof-1", Status: "reachable"},
			{ID: "prof-2", Status: "unreachable", Error: "Connection refused"},
		},
	}
	m := newRemoteTestModel(svc)

	// Switch from Connections/Magpie to Remote machines via 'm'.
	next, cmd := m.Update(uiKey("m"))
	m = drainCmd(next.(harborModel), cmd)
	if m.screen != "remote-list" {
		t.Fatalf("expected remote-list, got %s", m.screen)
	}
	if len(m.remote.machines) != 2 || m.remote.machines[0].Status != "reachable" || m.remote.machines[1].Status != "unreachable" {
		t.Fatalf("unexpected loaded machines/status: %+v", m.remote.machines)
	}

	view := cleanUI(m.View())
	for _, want := range []string{"Magpie gateways", "Remote machines", "Build", "workbox", "Online", "Herdr's machine sidebar"} {
		if !strings.Contains(view, want) {
			t.Fatalf("missing %q in wide remote-list view:\n%s", want, view)
		}
	}

	// Main tab navigation from remote-list: left -> extensions, right -> accounts.
	leftModel, _ := m.Update(tea.KeyMsg{Type: tea.KeyLeft})
	if leftModel.(harborModel).screen != "extensions" {
		t.Fatalf("left from remote-list should go to extensions, got %s", leftModel.(harborModel).screen)
	}
	rightModel, _ := m.Update(tea.KeyMsg{Type: tea.KeyRight})
	if rightModel.(harborModel).screen != "accounts" {
		t.Fatalf("right from remote-list should go to accounts, got %s", rightModel.(harborModel).screen)
	}

	// Switch back to Magpie gateways via 'm'.
	backModel, _ := m.Update(uiKey("m"))
	if backModel.(harborModel).screen != "magpie" {
		t.Fatalf("expected magpie after 'm', got %s", backModel.(harborModel).screen)
	}
}

func TestRemoteListReconnectAndRemoveConfirmation(t *testing.T) {
	svc := &fakeRemoteAppService{
		fakeApplicationService: &fakeApplicationService{},
		machines: []remoteMachine{
			{ID: "opaque-id-1", Label: "Build", Target: "workbox", Session: herdrSession, Enabled: true},
		},
		reconnectMsg: "Machine opaque-id-1 is reachable.",
	}
	m := newRemoteTestModel(svc)
	next, cmd := m.Update(uiKey("m"))
	m = drainCmd(next.(harborModel), cmd)

	// Reconnect selected machine via Enter.
	next, cmd = m.Update(uiKey("enter"))
	m = drainCmd(next.(harborModel), cmd)
	if len(svc.reconnectedIDs) != 1 || svc.reconnectedIDs[0] != "opaque-id-1" {
		t.Fatalf("expected reconnect on opaque-id-1, got %v", svc.reconnectedIDs)
	}

	// Open Remove confirmation via 'd'; verify Esc cancels without removing.
	next, _ = m.Update(uiKey("d"))
	m = next.(harborModel)
	if m.screen != "remote-remove" {
		t.Fatalf("expected remote-remove, got %s", m.screen)
	}
	confirmView := cleanUI(m.View())
	if !strings.Contains(confirmView, "opaque-id-1") || !strings.Contains(confirmView, "keep running untouched") {
		t.Fatalf("remove confirmation missing identity or safety explanation:\n%s", confirmView)
	}
	next, _ = m.Update(uiKey("esc"))
	m = next.(harborModel)
	if m.screen != "remote-list" || len(svc.removedIDs) != 0 {
		t.Fatalf("esc should cancel removal safely: screen=%s removed=%v", m.screen, svc.removedIDs)
	}

	// Confirm removal uses opaque profile ID.
	next, _ = m.Update(uiKey("d"))
	next, cmd = next.(harborModel).Update(uiKey("enter"))
	m = drainCmd(next.(harborModel), cmd)
	if m.screen != "remote-list" || len(svc.removedIDs) != 1 || svc.removedIDs[0] != "opaque-id-1" {
		t.Fatalf("expected removal of opaque-id-1: screen=%s removed=%v", m.screen, svc.removedIDs)
	}
}

func TestRemoteAddThreeStepWizardProbeSwitchModeAndComplete(t *testing.T) {
	svc := &fakeRemoteAppService{
		fakeApplicationService: &fakeApplicationService{},
		sshHosts: []sshConfigHost{
			{Alias: "workbox", HostName: "10.0.0.10", User: "dev", Port: "2222", IdentityFile: "~/.ssh/id_ed25519"},
			{Alias: "gpu-lab", HostName: "10.0.0.20", User: "ml"},
		},
		probeResult: remoteProbeResult{
			Target:          "workbox",
			OS:              "linux",
			Arch:            "amd64",
			Home:            "/home/dev",
			HarborPath:      "",
			HasCurl:         true,
			HasTar:          true,
			HasSHA256:       true,
			DefaultStateDir: "/home/dev/.local/state/agent-harbor",
		},
		setupErr: errors.New("curl timed out fetching GitHub"),
		setupWS:  remoteWorkspace{Version: 1, ID: strings.Repeat("a", 32), State: "/home/dev/.local/state/agent-harbor"},
	}
	m := newRemoteTestModel(svc)
	next, cmd := m.Update(uiKey("m"))
	m = drainCmd(next.(harborModel), cmd)

	// Open Add wizard -> Step 1 Target.
	next, _ = m.Update(uiKey("a"))
	m = next.(harborModel)
	if m.screen != "remote-add-target" {
		t.Fatalf("expected remote-add-target, got %s", m.screen)
	}
	step1View := cleanUI(m.View())
	for _, want := range []string{"1 Target", "workbox", "10.0.0.10", "no passwords"} {
		if !strings.Contains(step1View, want) {
			t.Fatalf("missing %q in Step 1:\n%s", want, step1View)
		}
	}

	// Press Enter on first ~/.ssh/config host ("workbox") -> triggers Step 2 probe.
	next, cmd = m.Update(uiKey("enter"))
	m = drainCmd(next.(harborModel), cmd)
	if m.screen != "remote-add-check" || m.remote.wizard.probe == nil {
		t.Fatalf("expected probed Step 2, got screen=%s probe=%v err=%s", m.screen, m.remote.wizard.probe, m.remote.wizard.probeErr)
	}
	if m.remote.wizard.harborMode != remoteInstallRemote {
		t.Fatalf("expected default harborMode=remote when HasCurl=true, got %s", m.remote.wizard.harborMode)
	}
	if len(m.remote.wizard.selectedCLIList()) != 0 {
		t.Fatalf("expected all AI CLIs unchecked by default, got %v", m.remote.wizard.selectedCLIList())
	}
	step2View := cleanUI(m.View())
	for _, want := range []string{"2 Check & setup", "linux/amd64", "Method", "Server download", "AI CLIs", "Source", "Codex", "Claude Code", "Antigravity", "Server native (--native)"} {
		if !strings.Contains(step2View, want) {
			t.Fatalf("missing %q in Step 2:\n%s", want, step2View)
		}
	}

	// Toggle Advanced ('a') and ensure advanced fields appear.
	next, _ = m.Update(uiKey("a"))
	m = next.(harborModel)
	if !m.remote.wizard.advancedOpen || !strings.Contains(cleanUI(m.View()), "State directory") {
		t.Fatalf("expected Advanced fields when toggled open")
	}

	// Start Step 3 -> fails on simulated remote Harbor download error.
	next, cmd = m.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	m = drainCmd(next.(harborModel), cmd)
	if m.screen != "remote-add-progress" || !strings.Contains(m.remote.wizard.setupErr, "curl timed out") {
		t.Fatalf("expected Step 3 failure, got screen=%s err=%q", m.screen, m.remote.wizard.setupErr)
	}
	failView := cleanUI(m.View())
	if !strings.Contains(failView, "Switch to local upload") || !strings.Contains(failView, "Network issue") {
		t.Fatalf("expected network tip and 1-key switch to local upload on remote download failure:\n%s", failView)
	}

	// Clear error and press 's' to switch to local upload & retry -> succeeds!
	svc.setupErr = nil
	next, cmd = m.Update(uiKey("s"))
	m = drainCmd(next.(harborModel), cmd)
	if !m.remote.wizard.setupDone || svc.lastSetupReq.HarborMode != remoteInstallLocalUpload || len(svc.lastSetupReq.CLIs) != 0 {
		t.Fatalf("expected local-upload retry to succeed: done=%v req=%+v err=%q", m.remote.wizard.setupDone, svc.lastSetupReq, m.remote.wizard.setupErr)
	}

	// Press Enter on Done -> returns to remote-list with new machine visible.
	next, cmd = m.Update(uiKey("enter"))
	m = drainCmd(next.(harborModel), cmd)
	if m.screen != "remote-list" || len(m.remote.machines) != 1 || m.remote.machines[0].Label != "workbox" {
		t.Fatalf("expected return to remote-list with saved machine: screen=%s machines=%+v", m.screen, m.remote.machines)
	}
}

func TestRemoteWizardMultiCLISelectionChinaMirrorAndSkipRecovery(t *testing.T) {
	ws := remoteWorkspace{Version: 1, ID: strings.Repeat("c", 32), State: "/root/.local/state/agent-harbor"}
	svc := &fakeRemoteAppService{
		fakeApplicationService: &fakeApplicationService{},
		sshHosts:               []sshConfigHost{{Alias: "cnb", HostName: "cnb.space", User: "root"}},
		probeResult: remoteProbeResult{
			Target:          "cnb",
			OS:              "linux",
			Arch:            "amd64",
			Home:            "/root",
			HasCurl:         true,
			HasTar:          true,
			HasSHA256:       true,
			HasNPM:          true,
			DefaultStateDir: "/root/.local/state/agent-harbor",
		},
		setupWS: ws,
		setupErr: &remoteSetupError{
			StepID:    "install-cli:codex",
			ClientID:  "codex",
			Summary:   "remote Codex install failed: dial tcp releases.openai.com:443: i/o timeout",
			FullLog:   "Error: dial tcp releases.openai.com:443: i/o timeout\nCheck network connectivity.",
			IsNetwork: true,
		},
	}
	m := newRemoteTestModel(svc)
	m.openRemoteAddWizard()
	m.remote.wizard.targetParsed = parsedSSHTarget{Target: "cnb", Host: "cnb", DefaultName: "cnb"}
	m.remote.wizard.machineName = "cnb"
	m.applyProbeDefaults(svc.probeResult)
	m.screen = "remote-add-check"

	// Explicitly tick Codex (row index 2: 0=Install Harbor, 1=Install source, 2=Codex, 3=Claude Code).
	next, _ := m.Update(uiKey("j"))
	next, _ = next.(harborModel).Update(uiKey("j"))
	next, _ = next.(harborModel).Update(uiKey(" "))
	next, _ = next.(harborModel).Update(uiKey("j"))
	next, _ = next.(harborModel).Update(uiKey(" "))
	m = next.(harborModel)
	if got := strings.Join(m.remote.wizard.selectedCLIList(), ","); got != "codex,claude" {
		t.Fatalf("expected codex,claude selected, got %q", got)
	}

	// Start Step 3 -> Harbor + Prepare + Save succeed, then Codex official install hits network timeout.
	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	m = drainCmd(next.(harborModel), cmd)
	failView := cleanUI(m.View())
	for _, want := range []string{"China mirror", "Local upload", "Skip CLI & done", "Full log", "npmmirror"} {
		if !strings.Contains(failView, want) {
			t.Fatalf("missing %q in CLI failure recovery view:\n%s", want, failView)
		}
	}
	if !m.remote.wizard.completedMachineSaved || m.remote.wizard.completedHarborPath == "" {
		t.Fatalf("expected checkpoints recorded before CLI failure: saved=%v harbor=%q", m.remote.wizard.completedMachineSaved, m.remote.wizard.completedHarborPath)
	}

	// Toggle full diagnostic log with 'i'.
	next, _ = m.Update(uiKey("i"))
	m = next.(harborModel)
	if !strings.Contains(cleanUI(m.View()), "Diagnostic log") || !strings.Contains(cleanUI(m.View()), "Check network connectivity") {
		t.Fatalf("expected diagnostic log expanded after 'i':\n%s", cleanUI(m.View()))
	}

	// Press 'm' -> switches ONLY CLI source to China mirror and retries reusing Harbor + Save checkpoints!
	svc.setupErr = nil
	next, cmd = m.Update(uiKey("m"))
	m = drainCmd(next.(harborModel), cmd)
	if !m.remote.wizard.setupDone {
		t.Fatalf("expected China mirror retry to complete: err=%q", m.remote.wizard.setupErr)
	}
	if svc.lastSetupReq.CLISource != remoteInstallCNMirror || svc.lastSetupReq.HarborMode != remoteInstallRemote || !svc.lastSetupReq.ResumeMachineSaved || svc.lastSetupReq.ResumeHarborPath == "" {
		t.Fatalf("expected China mirror retry to preserve Harbor mode and reuse checkpoints: %+v", svc.lastSetupReq)
	}

	// Verify P0 regression: pressing Esc ("Back to setup") after CLI failure, changing CLI source,
	// and pressing Ctrl+S preserves completedMachineSaved/completedHarborPath checkpoints.
	svc.setupErr = &remoteSetupError{
		StepID:    "install-cli:claude",
		ClientID:  "claude",
		Summary:   "remote Claude Code install failed: ETIMEDOUT",
		IsNetwork: true,
	}
	m.screen = "remote-add-check"
	m.remote.wizard.cliSource = remoteInstallRemote
	next, cmd = m.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	m = drainCmd(next.(harborModel), cmd)
	if m.remote.wizard.setupDone || !m.remote.wizard.canSkipFailedCLIs() {
		t.Fatalf("expected skippable CLI failure state: screen=%s done=%v err=%q step=%q saved=%v", m.screen, m.remote.wizard.setupDone, m.remote.wizard.setupErr, m.remote.wizard.setupErrStepID, m.remote.wizard.completedMachineSaved)
	}
	// Back to setup via Esc -> change CLI source to China mirror -> Ctrl+S must keep checkpoints!
	next, _ = m.Update(uiKey("esc"))
	m = next.(harborModel)
	if m.screen != "remote-add-check" {
		t.Fatalf("expected esc from failed progress to return to remote-add-check, got %s", m.screen)
	}
	m.remote.wizard.cliSource = remoteInstallCNMirror
	next, cmd = m.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	m = drainCmd(next.(harborModel), cmd)
	if !svc.lastSetupReq.ResumeMachineSaved || svc.lastSetupReq.ResumeHarborPath == "" {
		t.Fatalf("Back to setup + Ctrl+S must preserve saved machine/Harbor checkpoints: %+v", svc.lastSetupReq)
	}
	// Verify 'd' skips failed CLI and marks done.
	next, _ = m.Update(uiKey("d"))
	m = next.(harborModel)
	if !m.remote.wizard.setupDone || !m.remote.wizard.setupSkippedCLIs {
		t.Fatalf("expected 'd' to skip failed CLI and finish saving machine")
	}
	if !strings.Contains(cleanUI(m.View()), "skipped remaining CLI installs") {
		t.Fatalf("expected skipped CLI completion message:\n%s", cleanUI(m.View()))
	}

	// Verify P1 regression: prepare-workspace failure after install-harbor succeeded does NOT offer Harbor local upload.
	svc.setupErr = &remoteSetupError{
		StepID:    "prepare-workspace",
		Summary:   "remote preparation failed: disk full",
		IsNetwork: false,
	}
	m.openRemoteAddWizard()
	m.remote.wizard.targetParsed = parsedSSHTarget{Target: "cnb", Host: "cnb", DefaultName: "cnb"}
	m.remote.wizard.machineName = "cnb"
	m.applyProbeDefaults(svc.probeResult)
	m.screen = "remote-add-check"
	next, cmd = m.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	m = drainCmd(next.(harborModel), cmd)
	if m.remote.wizard.canRetryWithLocalUpload() || strings.Contains(cleanUI(m.View()), "Switch to local upload") {
		t.Fatalf("prepare-workspace failure after Harbor install must not offer Harbor local upload:\n%s", cleanUI(m.View()))
	}
}

func TestRemotePagesResponsiveSizesNoColorAndASCII(t *testing.T) {
	svc := &fakeRemoteAppService{
		fakeApplicationService: &fakeApplicationService{},
		machines: []remoteMachine{
			{ID: "p1", Label: "Build-Box", Target: "dev@10.0.0.10", Session: herdrSession, Enabled: true, Status: "reachable", RemoteExecutable: "/home/dev/.local/state/agent-harbor/herdr/bin/remote-herdr-abc"},
		},
		sshHosts: []sshConfigHost{
			{Alias: "workbox", HostName: "10.0.0.10", User: "dev"},
		},
		probeResult: remoteProbeResult{
			Target:        "workbox",
			OS:            "linux",
			Arch:          "amd64",
			HarborPath:    "/home/dev/.local/bin/agent-harbor",
			HarborVersion: "v0.1.0-dev.15",
			CodexStatus:   &remoteCodexStatus{Compatibility: "compatible", Version: "0.172.0"},
		},
	}

	sizes := [][2]int{{160, 45}, {100, 30}, {80, 24}, {60, 24}}
	for _, asciiMode := range []bool{false, true} {
		if asciiMode {
			t.Setenv("AGENT_HARBOR_ASCII", "1")
			t.Setenv("NO_COLOR", "1")
		} else {
			t.Setenv("AGENT_HARBOR_ASCII", "")
			t.Setenv("NO_COLOR", "")
		}
		for _, sz := range sizes {
			m := newRemoteTestModel(svc)
			m.width, m.height = sz[0], sz[1]
			next, cmd := m.Update(uiKey("m"))
			m = drainCmd(next.(harborModel), cmd)

			screens := []struct {
				name  string
				setup func(harborModel) harborModel
			}{
				{"remote-list", func(x harborModel) harborModel { return x }},
				{"remote-detail", func(x harborModel) harborModel { x.screen = "remote-detail"; return x }},
				{"remote-add-target", func(x harborModel) harborModel { x.openRemoteAddWizard(); return x }},
				{"remote-add-check", func(x harborModel) harborModel {
					x.openRemoteAddWizard()
					x.remote.wizard.targetParsed = parsedSSHTarget{Target: "workbox", Host: "workbox", DefaultName: "workbox"}
					x.remote.wizard.machineName = "workbox"
					x.applyProbeDefaults(svc.probeResult)
					x.screen = "remote-add-check"
					return x
				}},
				{"remote-add-progress-fail", func(x harborModel) harborModel {
					x.openRemoteAddWizard()
					x.remote.wizard.targetParsed = parsedSSHTarget{Target: "workbox", Host: "workbox", DefaultName: "workbox"}
					x.remote.wizard.machineName = "workbox"
					p := svc.probeResult
					p.HasNPM = true
					x.applyProbeDefaults(p)
					x.remote.wizard.steps = []remoteStep{
						{ID: "verify-ssh", Label: "Verify SSH access", State: remoteStepDone, Detail: "linux/amd64"},
						{ID: "install-harbor", Label: "Download & install Harbor on server", State: remoteStepDone, Detail: "/root/.local/bin/agent-harbor"},
						{ID: "prepare-workspace", Label: "Prepare isolated remote workspace", State: remoteStepDone, Detail: "/root/.local/state/agent-harbor"},
						{ID: "save-machine", Label: "Save machine in Herdr", State: remoteStepDone, Detail: "workbox", MachineSaved: true},
						{ID: "install-cli:codex", Label: "Install Codex (official)", State: remoteStepFailed, Detail: "dial tcp releases.openai.com:443: i/o timeout", ClientID: "codex", IsNetwork: true},
					}
					x.remote.wizard.completedMachineSaved = true
					x.remote.wizard.setupErr = "remote Codex install failed: dial tcp releases.openai.com:443: i/o timeout"
					x.remote.wizard.setupErrStepID = "install-cli:codex"
					x.remote.wizard.setupErrClientID = "codex"
					x.remote.wizard.setupErrIsNetwork = true
					x.remote.wizard.setupErrLog = "Error: dial tcp releases.openai.com:443: i/o timeout"
					x.screen = "remote-add-progress"
					return x
				}},
			}
			for _, sc := range screens {
				cur := sc.setup(m)
				view := cur.View()
				lines := strings.Split(view, "\n")
				if len(lines) != sz[1] {
					t.Fatalf("screen=%s size=%dx%d ascii=%v: got %d lines, want %d", sc.name, sz[0], sz[1], asciiMode, len(lines), sz[1])
				}
				for i, line := range lines {
					if w := ansi.StringWidth(line); w > sz[0] {
						t.Fatalf("screen=%s size=%dx%d ascii=%v line %d overflowed: width %d > %d (%q)", sc.name, sz[0], sz[1], asciiMode, i, w, sz[0], ansi.Strip(line))
					}
				}
			}
		}
	}
}

func TestRemoteReviewRegressions(t *testing.T) {
	// 1. Cancelled probe cannot overwrite a reopened wizard (monotonic probeGen).
	svc := &fakeRemoteAppService{
		fakeApplicationService: &fakeApplicationService{},
		sshHosts:               []sshConfigHost{{Alias: "workbox"}},
	}
	m := newRemoteTestModel(svc)
	next, cmd := m.Update(uiKey("m"))
	m = drainCmd(next.(harborModel), cmd)
	next, _ = m.Update(uiKey("a"))
	m = next.(harborModel)
	next, _ = m.Update(uiKey("enter")) // starts probe #1
	m = next.(harborModel)
	staleGen := m.remote.probeGen
	// Esc cancels probe #1, return to list, reopen wizard and start probe #2.
	next, _ = m.Update(uiKey("esc"))
	m = next.(harborModel)
	next, _ = m.Update(uiKey("esc"))
	m = next.(harborModel)
	next, _ = m.Update(uiKey("a"))
	m = next.(harborModel)
	next, _ = m.Update(uiKey("enter"))
	m = next.(harborModel)
	if m.remote.probeGen <= staleGen {
		t.Fatalf("probeGen must stay monotonic across reopen: old=%d new=%d", staleGen, m.remote.probeGen)
	}
	next, _ = m.Update(appRemoteProbeDone{generation: staleGen, result: remoteProbeResult{Target: "stale-host", OS: "linux", Arch: "amd64"}})
	m = next.(harborModel)
	if m.remote.wizard.probe != nil {
		t.Fatalf("stale probe overwrote reopened wizard: %+v", m.remote.wizard.probe)
	}

	// 2. Refresh during pending action does not wedge busyAction, and remove completion does not pull user out of Magpie.
	m.screen = "remote-list"
	m.remote.machines = []remoteMachine{{ID: "p1", Label: "Build", Target: "workbox", Enabled: true}}
	m.remote.actionGen = 5
	m.remote.busyAction = "Removing Build…"
	_ = m.loadRemoteMachinesCmd() // increments listGen only
	m.screen = "magpie"           // user switched back to Magpie before removal completed
	next, _ = m.Update(appRemoteActionDone{generation: 5, action: "remove", targetID: "p1", message: "Removed"})
	m = next.(harborModel)
	if m.remote.busyAction != "" {
		t.Fatalf("busyAction remained wedged after refresh: %q", m.remote.busyAction)
	}
	if m.screen != "magpie" {
		t.Fatalf("remove completion yanked user out of magpie to %s", m.screen)
	}

	// 3. Narrow 45x15 popup keeps active inline editor visible and strips ANSI control sequences from remote probe strings.
	m.width, m.height = 45, 15
	m.openRemoteAddWizard()
	m.remote.wizard.targetParsed = parsedSSHTarget{Target: "workbox", Host: "workbox", DefaultName: "workbox"}
	m.remote.wizard.machineName = "workbox"
	m.applyProbeDefaults(remoteProbeResult{
		Target:        "workbox",
		OS:            "linux\x1b[31m",
		Arch:          "amd64",
		HarborPath:    "/usr/bin/agent-harbor",
		HarborVersion: "v1\x1b]0;pwn\x07",
		CodexStatus:   &remoteCodexStatus{Compatibility: "compatible", Version: "0.175.0\x1b[2J"},
	})
	m.screen = "remote-add-check"
	sanitizedView := m.View()
	if strings.Contains(sanitizedView, "\x1b]0;pwn") || strings.Contains(sanitizedView, "\x1b[2J") {
		t.Fatalf("remote control sequences leaked into rendered view")
	}
	next, _ = m.Update(uiKey("n")) // edit Machine name in 45x15 popup
	m = next.(harborModel)
	editorView := cleanUI(m.View())
	if !strings.Contains(editorView, "Edit name") || !strings.Contains(editorView, "workbox") {
		t.Fatalf("inline editor was clipped in 45x15 popup:\n%s", editorView)
	}

	// 4. Remote server workspace disables 'a' Add cleanly and 'auth required' renders with warning label.
	svc.remoteServerHost = true
	svc.machines = []remoteMachine{{ID: "p1", Label: "Build", Target: "workbox", Enabled: true, Status: "auth required"}}
	m = newRemoteTestModel(svc)
	next, cmd = m.Update(uiKey("m"))
	m = drainCmd(next.(harborModel), cmd)
	next, _ = m.Update(uiKey("a"))
	m = next.(harborModel)
	if m.screen != "remote-list" || !strings.Contains(m.remote.notice, "local Harbor workspace") {
		t.Fatalf("remote server workspace should gate Add: screen=%s notice=%q", m.screen, m.remote.notice)
	}
	if !strings.Contains(cleanUI(m.View()), "Auth required") {
		t.Fatalf("expected Auth required status label in view:\n%s", cleanUI(m.View()))
	}

	// 5. Invalid relative state path stays in editor and preserves existing probe.
	svc.remoteServerHost = false
	m = newRemoteTestModel(svc)
	m.openRemoteAddWizard()
	m.remote.wizard.targetParsed = parsedSSHTarget{Target: "workbox", Host: "workbox", DefaultName: "workbox"}
	m.applyProbeDefaults(remoteProbeResult{Target: "workbox", OS: "linux", Arch: "amd64", HarborPath: "/usr/bin/agent-harbor"})
	m.screen = "remote-add-check"
	m.startRemoteFieldEdit(remoteFieldState)
	m.remote.wizard.editInput.SetValue("relative/state")
	next, _ = m.Update(uiKey("enter"))
	m = next.(harborModel)
	if m.remote.wizard.editingField != remoteFieldState || m.remote.wizard.probe == nil || m.remote.wizard.stateDir != "" {
		t.Fatalf("invalid state path should stay in editor without wiping probe: field=%q probe=%v state=%q", m.remote.wizard.editingField, m.remote.wizard.probe, m.remote.wizard.stateDir)
	}

	// 6. Short 45x15 popup preserves clickable mouse hits on visible remote rows.
	m = newRemoteTestModel(svc)
	m.width, m.height = 45, 15
	m.screen = "remote-list"
	m.remote.machines = []remoteMachine{
		{ID: "p1", Label: "Build", Target: "workbox", Enabled: true, Status: "reachable"},
		{ID: "p2", Label: "Lab", Target: "lab", Enabled: true, Status: "reachable"},
	}
	page, _ := m.remotePage()
	foundRowHit := false
	for _, h := range page.Hits {
		if h.ID == "remote-row:p2" {
			foundRowHit = true
		}
	}
	if !foundRowHit {
		t.Fatalf("expected clickable hit target for remote-row:p2 at 45x15, got hits: %+v", page.Hits)
	}
}

func TestRemoteTUIHostKeyWarningsAndRecoveryHints(t *testing.T) {
	svc := &fakeRemoteAppService{
		fakeApplicationService: &fakeApplicationService{},
		sshHosts: []sshConfigHost{
			{Alias: "cnb", HostName: "cnb.space", StrictHostKeyChecking: "no", UserKnownHostsFile: "/dev/null"},
			{Alias: "lab", HostName: "10.0.0.9", StrictHostKeyChecking: "no"},
		},
		machines: []remoteMachine{
			{ID: "p1", Label: "cnb", Target: "cnb", Session: herdrSession, Enabled: true},
		},
		statuses: []remoteMachine{
			{
				ID:     "p1",
				Status: "unreachable",
				Error:  "remote platform detection failed: No RSA host key is known for cnb.space and you have requested strict checking. Host key verification failed.",
				Hint:   "~/.ssh/config disables known_hosts (UserKnownHostsFile /dev/null); remove it and run `ssh cnb` once.",
			},
		},
	}

	// 1. Remote machines detail pane shows both the error and host-key recovery hint.
	m := newRemoteTestModel(svc)
	next, cmd := m.Update(uiKey("m"))
	m = drainCmd(next.(harborModel), cmd)
	detailView := cleanUI(m.View())
	for _, want := range []string{"Host key verification failed", "UserKnownHostsFile /dev/null", "ssh cnb"} {
		if !strings.Contains(detailView, want) {
			t.Fatalf("expected %q in remote detail view:\n%s", want, detailView)
		}
	}

	// 2. Step 1 wizard preview warns about UserKnownHostsFile /dev/null and StrictHostKeyChecking=no.
	next, _ = m.Update(uiKey("a"))
	m = next.(harborModel)
	previewNull := cleanUI(m.View())
	if !strings.Contains(previewNull, "UserKnownHostsFile /dev/null") {
		t.Fatalf("expected Step 1 preview warning for /dev/null:\n%s", previewNull)
	}
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m = next.(harborModel)
	previewNo := cleanUI(m.View())
	if !strings.Contains(previewNo, "StrictHostKeyChecking=no is overridden") {
		t.Fatalf("expected Step 1 preview warning for StrictHostKeyChecking=no:\n%s", previewNo)
	}

	// 3. Step 2 probe error renders dedicated host-key guidance without duplicating generic Tip.
	m.remote.wizard.targetParsed = parsedSSHTarget{Target: "cnb", Host: "cnb", DefaultName: "cnb"}
	m.remote.wizard.probeErr = "SSH host key check failed for cnb: Host key verification failed.\nRemove UserKnownHostsFile /dev/null and run `ssh cnb` once."
	m.screen = "remote-add-check"
	checkView := cleanUI(m.View())
	if !strings.Contains(checkView, "Remove UserKnownHostsFile /dev/null") {
		t.Fatalf("expected dedicated host-key guidance in Step 2 error view:\n%s", checkView)
	}
	if strings.Contains(checkView, "Tip: run `ssh cnb` once in a terminal to verify host key trust and SSH key auth.") {
		t.Fatalf("Step 2 should not duplicate generic Tip when dedicated host-key guidance is present:\n%s", checkView)
	}

	// 4. Short 45x15 popup allows scrolling Step 2 probe error view to reveal the recovery command.
	m.width, m.height = 45, 15
	m.scroll = 0
	m.remote.wizard.probeErr = "SSH host key check failed for cnb: No RSA host key is known for cnb.space and you have requested strict checking. Host key verification failed.\n" +
		sshHostKeyRecoveryHint("cnb", "Host key verification failed.", sshHostKeyConfig{
			HostName:              "cnb.space",
			Port:                  "22",
			StrictHostKeyChecking: "false",
			UserKnownHostsFile:    "/dev/null",
		})
	for i := 0; i < 12; i++ {
		next, _ = m.Update(uiKey("j"))
		m = next.(harborModel)
	}
	scrolledView := cleanUI(m.View())
	if !strings.Contains(scrolledView, "ssh cnb") {
		t.Fatalf("expected scrolled 45x15 Step 2 error view to reveal `ssh cnb`:\n%s", scrolledView)
	}
}
