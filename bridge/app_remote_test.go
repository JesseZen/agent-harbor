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
	for i, st := range steps {
		st.State = remoteStepRunning
		emit(st)
		if err != nil && i == 1 {
			st.State = remoteStepFailed
			st.Detail = err.Error()
			emit(st)
			return remoteWorkspace{}, err
		}
		st.State = remoteStepDone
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
	step2View := cleanUI(m.View())
	for _, want := range []string{"2 Check & setup", "linux/amd64", "Download on server", "Download locally & upload", "Server native (--native)"} {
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

	// Start Step 3 -> fails on simulated remote download error.
	next, cmd = m.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	m = drainCmd(next.(harborModel), cmd)
	if m.screen != "remote-add-progress" || !strings.Contains(m.remote.wizard.setupErr, "curl timed out") {
		t.Fatalf("expected Step 3 failure, got screen=%s err=%q", m.screen, m.remote.wizard.setupErr)
	}
	failView := cleanUI(m.View())
	if !strings.Contains(failView, "Switch to local upload") {
		t.Fatalf("expected 1-key switch to local upload on remote download failure:\n%s", failView)
	}

	// Clear error and press 's' to switch to local upload & retry -> succeeds!
	svc.setupErr = nil
	next, cmd = m.Update(uiKey("s"))
	m = drainCmd(next.(harborModel), cmd)
	if !m.remote.wizard.setupDone || svc.lastSetupReq.HarborMode != remoteInstallLocalUpload || svc.lastSetupReq.CodexMode != remoteInstallLocalUpload {
		t.Fatalf("expected local-upload retry to succeed: done=%v req=%+v err=%q", m.remote.wizard.setupDone, svc.lastSetupReq, m.remote.wizard.setupErr)
	}

	// Press Enter on Done -> returns to remote-list with new machine visible.
	next, cmd = m.Update(uiKey("enter"))
	m = drainCmd(next.(harborModel), cmd)
	if m.screen != "remote-list" || len(m.remote.machines) != 1 || m.remote.machines[0].Label != "workbox" {
		t.Fatalf("expected return to remote-list with saved machine: screen=%s machines=%+v", m.screen, m.remote.machines)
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
