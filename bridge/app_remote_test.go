package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

type fakeRemoteAppService struct {
	*fakeApplicationService
	mockRemoteMachineService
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
		mockRemoteMachineService: mockRemoteMachineService{
			machines: []remoteMachine{
				{ID: "prof-1", Label: "Build", Target: "workbox", Session: herdrSession, Enabled: true, RemoteExecutable: "/srv/remote-herdr"},
				{ID: "prof-2", Label: "Lab", Target: "dev@10.0.0.8", Session: herdrSession, Enabled: true},
			},
			statuses: []remoteMachine{
				{ID: "prof-1", Status: "reachable"},
				{ID: "prof-2", Status: "unreachable", Error: "Connection refused"},
			},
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

	view := cleanUI(m.View().Content)
	for _, want := range []string{"Magpie gateways", "Remote machines", "Build", "workbox", "Online", "Herdr's machine sidebar"} {
		if !strings.Contains(view, want) {
			t.Fatalf("missing %q in wide remote-list view:\n%s", want, view)
		}
	}

	// Main tab navigation from remote-list: left -> extensions, right -> accounts.
	leftModel, _ := m.Update(uiKey("left"))
	if leftModel.(harborModel).screen != "extensions" {
		t.Fatalf("left from remote-list should go to extensions, got %s", leftModel.(harborModel).screen)
	}
	rightModel, _ := m.Update(uiKey("right"))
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
		mockRemoteMachineService: mockRemoteMachineService{
			machines: []remoteMachine{
				{ID: "opaque-id-1", Label: "Build", Target: "workbox", Session: herdrSession, Enabled: true},
			},
			reconnectMsg: "Machine opaque-id-1 is reachable.",
		},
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
	confirmView := cleanUI(m.View().Content)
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

func splitRightColumnJoined(rawView string) string {
	var parts []string
	for _, line := range strings.Split(ansi.Strip(rawView), "\n") {
		if _, right, ok := strings.Cut(line, " │ "); ok {
			if s := strings.TrimSpace(cleanUI(right)); s != "" {
				parts = append(parts, s)
			}
		} else if _, right, ok := strings.Cut(line, " | "); ok {
			if s := strings.TrimSpace(cleanUI(right)); s != "" {
				parts = append(parts, s)
			}
		}
	}
	return strings.Join(parts, " ")
}

func TestRemoteAddThreeStepWizardProbeSwitchModeAndComplete(t *testing.T) {
	svc := &fakeRemoteAppService{
		fakeApplicationService: &fakeApplicationService{},
		mockRemoteMachineService: mockRemoteMachineService{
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
			SetupError: &remoteSetupError{
				StepID: "install-harbor", Summary: "curl timed out fetching GitHub", IsNetwork: true,
			},
			SetupWorkspace: remoteWorkspace{Version: 1, ID: strings.Repeat("a", 32), State: "/home/dev/.local/state/agent-harbor"},
		},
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
	step1View := cleanUI(m.View().Content)
	step1Right := splitRightColumnJoined(m.View().Content)
	for _, want := range []string{"1 Target", "workbox", "10.0.0.10"} {
		if !strings.Contains(step1View, want) {
			t.Fatalf("missing %q in Step 1:\n%s", want, step1View)
		}
	}
	if !strings.Contains(step1Right, "no passwords") {
		t.Fatalf("missing \"no passwords\" in Step 1 right preview:\n%s", step1View)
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
	step2View := cleanUI(m.View().Content)
	for _, want := range []string{"2 Check & setup", "linux/amd64", "Method", "Server download", "AI CLIs", "Source", "Codex", "Claude Code", "Antigravity", "Server native (--native)"} {
		if !strings.Contains(step2View, want) {
			t.Fatalf("missing %q in Step 2:\n%s", want, step2View)
		}
	}

	// Toggle Advanced ('a') and ensure advanced fields appear.
	next, _ = m.Update(uiKey("a"))
	m = next.(harborModel)
	if !m.remote.wizard.advancedOpen || !strings.Contains(cleanUI(m.View().Content), "State directory") {
		t.Fatalf("expected Advanced fields when toggled open")
	}

	// Start Step 3 -> fails on simulated remote Harbor download error.
	next, cmd = m.Update(uiKey("ctrl+s"))
	m = drainCmd(next.(harborModel), cmd)
	if m.screen != "remote-add-progress" || !strings.Contains(m.remote.wizard.setupErr, "curl timed out") {
		t.Fatalf("expected Step 3 failure, got screen=%s err=%q", m.screen, m.remote.wizard.setupErr)
	}
	failView := cleanUI(m.View().Content)
	if !strings.Contains(failView, "Switch to local upload") || !strings.Contains(failView, "Network issue") {
		t.Fatalf("expected network tip and 1-key switch to local upload on remote download failure:\n%s", failView)
	}

	// Clear error and press 's' to switch to local upload & retry -> succeeds!
	svc.SetupError = nil
	next, cmd = m.Update(uiKey("s"))
	m = drainCmd(next.(harborModel), cmd)
	if !m.remote.wizard.setupDone || svc.LastSetupReq.HarborMode != remoteInstallLocalUpload || len(svc.LastSetupReq.CLIs) != 0 {
		t.Fatalf("expected local-upload retry to succeed: done=%v req=%+v err=%q", m.remote.wizard.setupDone, svc.LastSetupReq, m.remote.wizard.setupErr)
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
		mockRemoteMachineService: mockRemoteMachineService{
			sshHosts: []sshConfigHost{{Alias: "cnb", HostName: "cnb.space", User: "root"}},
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
			SetupWorkspace: ws,
			SetupError: &remoteSetupError{
				StepID:    "install-cli:codex",
				ClientID:  "codex",
				Summary:   "remote Codex install failed: dial tcp releases.openai.com:443: i/o timeout",
				FullLog:   "Error: dial tcp releases.openai.com:443: i/o timeout\nCheck network connectivity.",
				IsNetwork: true,
			},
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
	next, _ = next.(harborModel).Update(uiKey("space"))
	next, _ = next.(harborModel).Update(uiKey("j"))
	next, _ = next.(harborModel).Update(uiKey("space"))
	m = next.(harborModel)
	if got := strings.Join(m.remote.wizard.selectedCLIList(), ","); got != "codex,claude" {
		t.Fatalf("expected codex,claude selected, got %q", got)
	}

	// Start Step 3 -> Harbor + Prepare + Save succeed, then Codex official install hits network timeout.
	next, cmd := m.Update(uiKey("ctrl+s"))
	m = drainCmd(next.(harborModel), cmd)
	failView := cleanUI(m.View().Content)
	for _, want := range []string{"China mirror", "Local upload", "Skip CLI & done", "Full log", "npmmirror"} {
		if !strings.Contains(failView, want) {
			t.Fatalf("missing %q in CLI failure recovery view:\n%s", want, failView)
		}
	}
	if !m.remote.wizard.checkpoints.MachineSaved || m.remote.wizard.completedHarborPath == "" {
		t.Fatalf("expected checkpoints recorded before CLI failure: saved=%v harbor=%q", m.remote.wizard.checkpoints.MachineSaved, m.remote.wizard.completedHarborPath)
	}

	// Toggle full diagnostic log with 'i'.
	next, _ = m.Update(uiKey("i"))
	m = next.(harborModel)
	if !strings.Contains(cleanUI(m.View().Content), "Diagnostic log") || !strings.Contains(cleanUI(m.View().Content), "Check network connectivity") {
		t.Fatalf("expected diagnostic log expanded after 'i':\n%s", cleanUI(m.View().Content))
	}

	// Press 'm' -> switches ONLY CLI source to China mirror and retries reusing Harbor + Save checkpoints!
	svc.SetupError = nil
	next, cmd = m.Update(uiKey("m"))
	m = drainCmd(next.(harborModel), cmd)
	if !m.remote.wizard.setupDone {
		t.Fatalf("expected China mirror retry to complete: err=%q", m.remote.wizard.setupErr)
	}
	if svc.LastSetupReq.CLISource != remoteInstallCNMirror || svc.LastSetupReq.HarborMode != remoteInstallRemote || !svc.LastSetupReq.Checkpoints.MachineSaved || svc.LastSetupReq.Checkpoints.HarborPath == "" {
		t.Fatalf("expected China mirror retry to preserve Harbor mode and reuse checkpoints: %+v", svc.LastSetupReq)
	}

	// Use a fresh setup to fail Claude, then verify Back to setup preserves the checkpoints.
	svc.SetupError = &remoteSetupError{
		StepID:    "install-cli:claude",
		ClientID:  "claude",
		Summary:   "remote Claude Code install failed: ETIMEDOUT",
		IsNetwork: true,
	}
	m.screen = "remote-add-check"
	m.remote.wizard.machineName = "cnb-retry"
	m.remote.wizard.cliSource = remoteInstallRemote
	next, cmd = m.Update(uiKey("ctrl+s"))
	m = drainCmd(next.(harborModel), cmd)
	if m.remote.wizard.setupDone || !m.remote.wizard.canSkipFailedCLIs() {
		t.Fatalf("expected skippable CLI failure state: screen=%s done=%v err=%q step=%q saved=%v", m.screen, m.remote.wizard.setupDone, m.remote.wizard.setupErr, m.remote.wizard.setupErrStepID, m.remote.wizard.checkpoints.MachineSaved)
	}
	// Back to setup via Esc -> change CLI source to China mirror -> Ctrl+S must keep checkpoints!
	next, _ = m.Update(uiKey("esc"))
	m = next.(harborModel)
	if m.screen != "remote-add-check" {
		t.Fatalf("expected esc from failed progress to return to remote-add-check, got %s", m.screen)
	}
	m.remote.wizard.cliSource = remoteInstallCNMirror
	next, cmd = m.Update(uiKey("ctrl+s"))
	m = drainCmd(next.(harborModel), cmd)
	if !svc.LastSetupReq.Checkpoints.MachineSaved || svc.LastSetupReq.Checkpoints.HarborPath == "" {
		t.Fatalf("Back to setup + Ctrl+S must preserve saved machine/Harbor checkpoints: %+v", svc.LastSetupReq)
	}
	// Verify 'd' skips failed CLI and marks done.
	next, _ = m.Update(uiKey("d"))
	m = next.(harborModel)
	if !m.remote.wizard.setupDone || !m.remote.wizard.setupSkippedCLIs {
		t.Fatalf("expected 'd' to skip failed CLI and finish saving machine")
	}
	if !strings.Contains(cleanUI(m.View().Content), "skipped remaining CLI installs") {
		t.Fatalf("expected skipped CLI completion message:\n%s", cleanUI(m.View().Content))
	}

	// Verify P1 regression: prepare-workspace failure after install-harbor succeeded does NOT offer Harbor local upload.
	svc.SetupError = &remoteSetupError{
		StepID:    "prepare-workspace",
		Summary:   "remote preparation failed: disk full",
		IsNetwork: false,
	}
	m.openRemoteAddWizard()
	m.remote.wizard.targetParsed = parsedSSHTarget{Target: "cnb", Host: "cnb", DefaultName: "cnb"}
	m.remote.wizard.machineName = "cnb"
	m.applyProbeDefaults(svc.probeResult)
	m.screen = "remote-add-check"
	next, cmd = m.Update(uiKey("ctrl+s"))
	m = drainCmd(next.(harborModel), cmd)
	if m.remote.wizard.canRetryWithLocalUpload() || strings.Contains(cleanUI(m.View().Content), "Switch to local upload") {
		t.Fatalf("prepare-workspace failure after Harbor install must not offer Harbor local upload:\n%s", cleanUI(m.View().Content))
	}
}

func TestRemoteWizardCancellationUsesServiceResult(t *testing.T) {
	for _, tc := range []struct {
		stepID       string
		machineSaved bool
	}{
		{stepID: "save-machine"},
		{stepID: "install-cli:codex", machineSaved: true},
	} {
		t.Run(tc.stepID, func(t *testing.T) {
			svc := &fakeRemoteAppService{fakeApplicationService: &fakeApplicationService{}}
			svc.BeforeStep = func(ctx context.Context, step remoteStep) error {
				if step.ID == tc.stepID {
					<-ctx.Done()
					return ctx.Err()
				}
				return nil
			}
			m := newRemoteTestModel(svc)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			m.refreshContext = ctx
			m.remote.wizard.targetParsed = parsedSSHTarget{Target: "workbox", DefaultName: "workbox"}
			m.remote.wizard.harborMode = remoteInstallRemote
			m.remote.wizard.selectedCLIs = map[string]bool{"codex": true, "claude": true}
			cmd := m.beginWizardSetup()
			for cmd != nil {
				next, wait := m.Update(cmd())
				m, cmd = next.(harborModel), wait
				active := summarizeRemoteSetupProgress(m.remote.wizard.steps).ActiveStep
				if active != nil && active.ID == tc.stepID {
					break
				}
			}
			if cmd == nil {
				t.Fatalf("never saw %s running", tc.stepID)
			}

			// Verify in-flight running state renders progress bar, active glyph and Cancel.
			if !m.remote.wizard.running || m.remote.wizard.cancelling || m.remote.wizard.setupOutcome != "" {
				t.Fatalf("expected clean running state before Esc: running=%v cancelling=%v outcome=%q", m.remote.wizard.running, m.remote.wizard.cancelling, m.remote.wizard.setupOutcome)
			}
			runningView := cleanUI(m.View().Content)
			for _, want := range []string{"Working over SSH", "Cancel", "%", "/6"} {
				if !strings.Contains(runningView, want) {
					t.Fatalf("missing %q in running progress view:\n%s", want, runningView)
				}
			}
			for _, noisy := range []string{"[●]", "[✓]", "[ ]", "[!]", "[-]"} {
				if strings.Contains(runningView, noisy) {
					t.Fatalf("unexpected noisy bracket badge %q in running view:\n%s", noisy, runningView)
				}
			}

			// Esc immediately transitions to Cancelling state with disabled Cancel footer.
			next, _ := m.Update(uiKey("esc"))
			m = next.(harborModel)
			if !m.remote.wizard.running || !m.remote.wizard.cancelling {
				t.Fatalf("expected immediate cancelling state on Esc: running=%v cancelling=%v", m.remote.wizard.running, m.remote.wizard.cancelling)
			}
			cancellingView := cleanUI(m.View().Content)
			if !strings.Contains(cancellingView, "Cancelling setup") || !strings.Contains(cancellingView, "Cancel (unavailable)") {
				t.Fatalf("expected Cancelling setup banner and disabled Cancel in footer:\n%s", cancellingView)
			}

			var terminal remoteSetupEvent
			for cmd != nil {
				msg := cmd()
				if update, ok := msg.(appRemoteSetupEvent); ok && update.event.done {
					terminal = update.event
				}
				next, cmd = m.Update(msg)
				m = next.(harborModel)
			}

			var failure *remoteSetupError
			if terminal.result.Outcome != remoteSetupCancelled || !errors.Is(terminal.err, context.Canceled) ||
				!errors.As(terminal.err, &failure) || !failure.Cancelled || failure.IsNetwork || failure.StepID != tc.stepID {
				t.Fatalf("unexpected terminal event: %+v, error: %#v", terminal.result, terminal.err)
			}
			w := m.remote.wizard
			if w.running || w.cancelling || w.setupDone || w.setupOutcome != remoteSetupCancelled || w.setupErr != "" || w.checkpoints.MachineSaved != tc.machineSaved {
				t.Fatalf("unexpected wizard after cancellation: running=%v cancelling=%v done=%v outcome=%q saved=%v err=%q", w.running, w.cancelling, w.setupDone, w.setupOutcome, w.checkpoints.MachineSaved, w.setupErr)
			}
			cancelled := false
			for _, step := range w.steps {
				if step.ID == tc.stepID {
					cancelled = step.State == remoteStepCancelled && step.Detail == "cancelled by user"
					if !cancelled {
						t.Fatalf("unexpected interrupted step: %+v", step)
					}
				} else if step.State == remoteStepRunning || step.State == remoteStepFailed || (cancelled && step.State != remoteStepPending) {
					t.Fatalf("unexpected terminal step state: %+v", step)
				}
			}
			if !cancelled || svc.SetupCalls != 1 || svc.LastSetupReq.Target != "workbox" {
				t.Fatalf("unexpected cancelled setup: steps=%+v calls=%d req=%+v", w.steps, svc.SetupCalls, svc.LastSetupReq)
			}

			cancelledView := cleanUI(m.View().Content)
			if strings.Contains(cancelledView, "Failed:") {
				t.Fatalf("cancelled view must never render red Failed banner:\n%s", cancelledView)
			}
			if tc.machineSaved {
				if !strings.Contains(cancelledView, `Setup cancelled during CLI install. Saved "workbox" in Herdr.`) || !strings.Contains(cancelledView, "Skip CLI & done") {
					t.Fatalf("cancelled-after-save view missing truthful saved notice or Skip CLI action:\n%s", cancelledView)
				}
				// Verify 'd' skips remaining CLIs and transitions to setupDone.
				skipModel, _ := m.Update(uiKey("d"))
				sm := skipModel.(harborModel)
				if !sm.remote.wizard.setupDone || sm.remote.wizard.setupOutcome != remoteSetupSucceeded || !sm.remote.wizard.setupSkippedCLIs {
					t.Fatalf("expected 'd' from cancelled-after-save to finish: done=%v outcome=%q skipped=%v", sm.remote.wizard.setupDone, sm.remote.wizard.setupOutcome, sm.remote.wizard.setupSkippedCLIs)
				}
				for _, step := range sm.remote.wizard.steps {
					if strings.HasPrefix(step.ID, "install-cli:") && step.State != remoteStepSkipped {
						t.Fatalf("expected remaining CLI step skipped after 'd': %+v", step)
					}
				}
				if !strings.Contains(cleanUI(sm.View().Content), "100%") {
					t.Fatalf("expected 100%% progress bar after skipping remaining CLIs:\n%s", cleanUI(sm.View().Content))
				}
			} else {
				if !strings.Contains(cancelledView, "Setup cancelled. No machine was saved.") || strings.Contains(cancelledView, "Skip CLI & done") {
					t.Fatalf("cancelled-before-save view unexpected:\n%s", cancelledView)
				}
				// Pressing 'd' before MachineSaved must be a no-op.
				noopModel, _ := m.Update(uiKey("d"))
				if noopModel.(harborModel).remote.wizard.setupDone {
					t.Fatalf("'d' must not finish setup when machine was not saved")
				}
			}

			// Verify 'r' Retry from cancelled state reuses checkpoints and succeeds.
			svc.BeforeStep = nil
			next, retryCmd := m.Update(uiKey("r"))
			m = drainCmd(next.(harborModel), retryCmd)
			if !m.remote.wizard.setupDone || m.remote.wizard.setupOutcome != remoteSetupSucceeded {
				t.Fatalf("expected Retry from cancelled state to succeed: done=%v outcome=%q err=%q", m.remote.wizard.setupDone, m.remote.wizard.setupOutcome, m.remote.wizard.setupErr)
			}
			if svc.SetupCalls != 2 || svc.LastSetupReq.Checkpoints.HarborPath == "" || svc.LastSetupReq.Checkpoints.Workspace == nil || svc.LastSetupReq.Checkpoints.MachineSaved != tc.machineSaved {
				t.Fatalf("expected Retry from cancelled state to reuse checkpoints: calls=%d checkpoints=%+v", svc.SetupCalls, svc.LastSetupReq.Checkpoints)
			}
		})
	}
}

func TestRemotePagesResponsiveSizesNoColorAndASCII(t *testing.T) {
	svc := &fakeRemoteAppService{
		fakeApplicationService: &fakeApplicationService{},
		mockRemoteMachineService: mockRemoteMachineService{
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
					x.remote.wizard.checkpoints.MachineSaved = true
					x.remote.wizard.setupOutcome = remoteSetupFailed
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
				view := cur.View().Content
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
		mockRemoteMachineService: mockRemoteMachineService{
			sshHosts: []sshConfigHost{{Alias: "workbox"}},
		},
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
	sanitizedView := m.View().Content
	if strings.Contains(sanitizedView, "\x1b]0;pwn") || strings.Contains(sanitizedView, "\x1b[2J") {
		t.Fatalf("remote control sequences leaked into rendered view")
	}
	next, _ = m.Update(uiKey("n")) // edit Machine name in 45x15 popup
	m = next.(harborModel)
	editorView := cleanUI(m.View().Content)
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
	if !strings.Contains(cleanUI(m.View().Content), "Auth required") {
		t.Fatalf("expected Auth required status label in view:\n%s", cleanUI(m.View().Content))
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
		mockRemoteMachineService: mockRemoteMachineService{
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
		},
	}

	// 1. Remote machines detail pane shows both the error and host-key recovery hint.
	m := newRemoteTestModel(svc)
	next, cmd := m.Update(uiKey("m"))
	m = drainCmd(next.(harborModel), cmd)
	detailView := cleanUI(m.View().Content)
	detailRight := splitRightColumnJoined(m.View().Content)
	for _, want := range []string{"Host key verification failed", "UserKnownHostsFile /dev/null", "ssh cnb"} {
		if !strings.Contains(detailRight, want) {
			t.Fatalf("expected %q in remote detail preview:\n%s", want, detailView)
		}
	}

	// 2. Step 1 wizard preview warns about UserKnownHostsFile /dev/null and StrictHostKeyChecking=no.
	next, _ = m.Update(uiKey("a"))
	m = next.(harborModel)
	previewNull := splitRightColumnJoined(m.View().Content)
	if !strings.Contains(previewNull, "UserKnownHostsFile /dev/null") {
		t.Fatalf("expected Step 1 preview warning for /dev/null:\n%s", cleanUI(m.View().Content))
	}
	next, _ = m.Update(uiKey("down"))
	m = next.(harborModel)
	previewNo := splitRightColumnJoined(m.View().Content)
	if !strings.Contains(previewNo, "StrictHostKeyChecking=no is overridden") {
		t.Fatalf("expected Step 1 preview warning for StrictHostKeyChecking=no:\n%s", cleanUI(m.View().Content))
	}

	// 3. Step 2 probe error renders dedicated host-key guidance without duplicating generic Tip.
	m.remote.wizard.targetParsed = parsedSSHTarget{Target: "cnb", Host: "cnb", DefaultName: "cnb"}
	m.remote.wizard.probeErr = "SSH host key check failed for cnb: Host key verification failed.\nRemove UserKnownHostsFile /dev/null and run `ssh cnb` once."
	m.screen = "remote-add-check"
	checkView := cleanUI(m.View().Content)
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
	scrolledView := cleanUI(m.View().Content)
	if !strings.Contains(scrolledView, "ssh cnb") {
		t.Fatalf("expected scrolled 45x15 Step 2 error view to reveal `ssh cnb`:\n%s", scrolledView)
	}
}

type burstRemoteAppService struct {
	*fakeRemoteAppService
	runSetup func(ctx context.Context, req remoteSetupRequest, emit func(remoteStep)) (remoteSetupResult, error)
}

func (b *burstRemoteAppService) RunRemoteSetup(ctx context.Context, req remoteSetupRequest, emit func(remoteStep)) (remoteSetupResult, error) {
	if b.runSetup != nil {
		return b.runSetup(ctx, req, emit)
	}
	return b.fakeRemoteAppService.RunRemoteSetup(ctx, req, emit)
}

func TestRemoteSetupProgressBackpressureAndStaleGen(t *testing.T) {
	t.Run("burst-150-emits-and-cancel-never-deadlocks-or-drops-done", func(t *testing.T) {
		burstDone := make(chan struct{})
		postCancelDone := make(chan struct{})
		svc := &burstRemoteAppService{
			fakeRemoteAppService: &fakeRemoteAppService{fakeApplicationService: &fakeApplicationService{}},
		}
		svc.runSetup = func(ctx context.Context, req remoteSetupRequest, emit func(remoteStep)) (remoteSetupResult, error) {
			run := newRemoteSetupRun(req, emit)
			_ = run.start(ctx, "verify-ssh")
			// Flood 150 rapid progress updates without any UI reader draining yet.
			for i := 0; i < 150; i++ {
				emit(remoteStep{ID: "verify-ssh", Label: "Verify SSH access", State: remoteStepRunning, Detail: fmt.Sprintf("packet %d", i)})
			}
			close(burstDone)
			<-ctx.Done()
			// Emit 50 more updates after cancel to verify emit stays non-blocking.
			for i := 0; i < 50; i++ {
				emit(remoteStep{ID: "verify-ssh", Label: "Verify SSH access", State: remoteStepRunning, Detail: fmt.Sprintf("post-cancel %d", i)})
			}
			close(postCancelDone)
			return run.finish(ctx, ctx.Err())
		}

		m := newRemoteTestModel(svc.fakeRemoteAppService)
		m.service = svc
		m.refreshContext = t.Context()
		m.remote.wizard.targetParsed = parsedSSHTarget{Target: "workbox", DefaultName: "workbox"}
		m.remote.wizard.harborMode = remoteInstallRemote
		cmd := m.beginWizardSetup()
		if cmd == nil {
			t.Fatalf("expected wait command from beginWizardSetup")
		}

		select {
		case <-burstDone:
		case <-time.After(2 * time.Second):
			t.Fatalf("150 rapid emits deadlocked under backpressure")
		}

		// Cancel while buffer is full; worker must finish and deliver final done event.
		next, _ := m.Update(uiKey("esc"))
		m = next.(harborModel)
		select {
		case <-postCancelDone:
		case <-time.After(2 * time.Second):
			t.Fatalf("post-cancel emits deadlocked")
		}

		finished := make(chan harborModel, 1)
		go func(cur harborModel, curCmd tea.Cmd) {
			for i := 0; i < 256 && curCmd != nil; i++ {
				msg := curCmd()
				if msg == nil {
					break
				}
				var nxt tea.Model
				nxt, curCmd = cur.Update(msg)
				cur = nxt.(harborModel)
			}
			finished <- cur
		}(m, cmd)

		select {
		case m = <-finished:
		case <-time.After(2 * time.Second):
			t.Fatalf("draining cancelled setup timed out (final done dropped or blocked)")
		}
		if m.remote.wizard.running || m.remote.wizard.cancelling || m.remote.wizard.setupOutcome != remoteSetupCancelled {
			t.Fatalf("expected final cancelled outcome after backpressure: running=%v cancelling=%v outcome=%q", m.remote.wizard.running, m.remote.wizard.cancelling, m.remote.wizard.setupOutcome)
		}
	})

	t.Run("burst-150-emits-succeeds-without-dropping-done", func(t *testing.T) {
		workerExited := make(chan struct{})
		svc := &burstRemoteAppService{
			fakeRemoteAppService: &fakeRemoteAppService{fakeApplicationService: &fakeApplicationService{}},
		}
		svc.runSetup = func(ctx context.Context, req remoteSetupRequest, emit func(remoteStep)) (remoteSetupResult, error) {
			defer close(workerExited)
			run := newRemoteSetupRun(req, emit)
			for i := 0; i < 150; i++ {
				emit(remoteStep{ID: "verify-ssh", Label: "Verify SSH access", State: remoteStepRunning, Detail: fmt.Sprintf("tick %d", i)})
			}
			for _, st := range run.result.Steps {
				st.State = remoteStepDone
				st.Detail = "ok"
				if st.ID == "save-machine" {
					st.MachineSaved = true
				}
				run.update(st)
			}
			return run.finish(ctx, nil)
		}

		m := newRemoteTestModel(svc.fakeRemoteAppService)
		m.service = svc
		m.refreshContext = t.Context()
		m.remote.wizard.targetParsed = parsedSSHTarget{Target: "workbox", DefaultName: "workbox"}
		cmd := m.beginWizardSetup()

		select {
		case <-workerExited:
		case <-time.After(2 * time.Second):
			t.Fatalf("worker goroutine blocked instead of exiting cleanly under backpressure")
		}

		for i := 0; i < 256 && cmd != nil; i++ {
			msg := cmd()
			if msg == nil {
				break
			}
			var nxt tea.Model
			nxt, cmd = m.Update(msg)
			m = nxt.(harborModel)
		}
		if m.remote.wizard.running || !m.remote.wizard.setupDone || m.remote.wizard.setupOutcome != remoteSetupSucceeded {
			t.Fatalf("expected succeeded outcome after 150-emit burst: running=%v done=%v outcome=%q", m.remote.wizard.running, m.remote.wizard.setupDone, m.remote.wizard.setupOutcome)
		}
	})

	t.Run("stale-setupGen-events-are-ignored", func(t *testing.T) {
		releaseRun1 := make(chan struct{})
		svc := &fakeRemoteAppService{fakeApplicationService: &fakeApplicationService{}}
		svc.BeforeStep = func(ctx context.Context, step remoteStep) error {
			if step.ID == "verify-ssh" {
				select {
				case <-releaseRun1:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			return nil
		}

		m := newRemoteTestModel(svc)
		m.refreshContext = t.Context()
		m.remote.wizard.targetParsed = parsedSSHTarget{Target: "workbox", DefaultName: "workbox"}
		_ = m.beginWizardSetup()
		staleGen := m.remote.setupGen

		// Restart setup to advance setupGen monotonically.
		_ = m.beginWizardSetup()
		activeGen := m.remote.setupGen
		if activeGen <= staleGen {
			t.Fatalf("expected monotonic setupGen: stale=%d active=%d", staleGen, activeGen)
		}

		// Deliver a stale terminal failure from staleGen; active run must remain untouched.
		staleMsg := appRemoteSetupEvent{
			generation: staleGen,
			event: remoteSetupEvent{
				done:   true,
				result: remoteSetupResult{Outcome: remoteSetupFailed},
				err:    errors.New("stale failure from older run"),
			},
		}
		next, _ := m.Update(staleMsg)
		m = next.(harborModel)
		if !m.remote.wizard.running || m.remote.wizard.setupOutcome != "" || m.remote.wizard.setupErr != "" {
			t.Fatalf("stale setupGen event corrupted active run: running=%v outcome=%q err=%q", m.remote.wizard.running, m.remote.wizard.setupOutcome, m.remote.wizard.setupErr)
		}
		close(releaseRun1)
		m.cancelRemoteTasks()
	})
}

func TestRemoteProgressDiagnosticLogScrollClamping(t *testing.T) {
	svc := &fakeRemoteAppService{fakeApplicationService: &fakeApplicationService{}}
	m := newRemoteTestModel(svc)
	m.width, m.height = 41, 16
	m.openRemoteAddWizard()
	m.remote.wizard.targetParsed = parsedSSHTarget{Target: "workbox", DefaultName: "workbox"}
	m.remote.wizard.machineName = "workbox"
	m.remote.wizard.steps = []remoteStep{
		{ID: "verify-ssh", Label: "Verify SSH access", State: remoteStepDone, Detail: "linux/amd64"},
		{ID: "install-harbor", Label: "Download & install Harbor on server", State: remoteStepDone, Detail: "/usr/local/bin/agent-harbor"},
		{ID: "prepare-workspace", Label: "Prepare isolated remote workspace", State: remoteStepDone, Detail: "/srv/harbor"},
		{ID: "save-machine", Label: "Save machine in Herdr", State: remoteStepDone, Detail: "workbox", MachineSaved: true},
		{ID: "install-cli:codex", Label: "Install Codex (official)", State: remoteStepFailed, Detail: "timeout", ClientID: "codex", IsNetwork: true},
	}
	var logBuilder strings.Builder
	for i := 1; i <= 25; i++ {
		fmt.Fprintf(&logBuilder, "log-line-%02d: diagnostic output detail\n", i)
	}
	m.remote.wizard.checkpoints.MachineSaved = true
	m.remote.wizard.setupOutcome = remoteSetupFailed
	m.remote.wizard.setupErr = "remote Codex install failed: timeout"
	m.remote.wizard.setupErrStepID = "install-cli:codex"
	m.remote.wizard.setupErrClientID = "codex"
	m.remote.wizard.setupErrIsNetwork = true
	m.remote.wizard.setupErrLog = logBuilder.String()
	m.screen = "remote-add-progress"

	if strings.Contains(cleanUI(m.View().Content), "Diagnostic log") {
		t.Fatalf("diagnostic log should be collapsed initially")
	}

	// Expand diagnostic log via 'i'.
	next, _ := m.Update(uiKey("i"))
	m = next.(harborModel)
	if !m.remote.wizard.setupLog {
		t.Fatalf("expected setupLog=true after 'i'")
	}
	maxScroll := m.remoteScrollLimit()
	if maxScroll <= 2 {
		t.Fatalf("expected scrollable diagnostic log on 41x16 popup, got MaxScroll=%d", maxScroll)
	}

	// Press 'j' 40 times past bottom: scroll must clamp cleanly to maxScroll.
	for i := 0; i < maxScroll+40; i++ {
		next, _ = m.Update(uiKey("j"))
		m = next.(harborModel)
	}
	if m.scroll != maxScroll {
		t.Fatalf("scroll accumulated phantom offset: got %d, want clamped %d", m.scroll, maxScroll)
	}
	if !strings.Contains(cleanUI(m.View().Content), "log-line-25") {
		t.Fatalf("expected last diagnostic log line visible at bottom:\n%s", cleanUI(m.View().Content))
	}

	// Pressing 'k' ONCE must immediately scroll up by 1 line.
	next, _ = m.Update(uiKey("k"))
	m = next.(harborModel)
	if m.scroll != maxScroll-1 {
		t.Fatalf("single 'k' after hitting bottom did not scroll up immediately: got %d, want %d", m.scroll, maxScroll-1)
	}

	// Verify pgdown and mouse wheel down also clamp to maxScroll and wheel up scrolls immediately.
	for i := 0; i < 10; i++ {
		next, _ = m.Update(uiKey("pgdown"))
		m = next.(harborModel)
	}
	for i := 0; i < 10; i++ {
		next, _ = m.Update(tea.MouseWheelMsg(tea.Mouse{Button: tea.MouseWheelDown}))
		m = next.(harborModel)
	}
	if m.scroll != maxScroll {
		t.Fatalf("pgdown/wheel down exceeded maxScroll: got %d, want %d", m.scroll, maxScroll)
	}
	next, _ = m.Update(tea.MouseWheelMsg(tea.Mouse{Button: tea.MouseWheelUp}))
	m = next.(harborModel)
	if m.scroll != maxScroll-1 {
		t.Fatalf("wheel up after bottom did not scroll up immediately: got %d, want %d", m.scroll, maxScroll-1)
	}

	// Collapse diagnostic log via 'i': scroll offset must re-clamp to the new shorter body.
	next, _ = m.Update(uiKey("i"))
	m = next.(harborModel)
	if m.remote.wizard.setupLog {
		t.Fatalf("expected setupLog=false after second 'i'")
	}
	if collapsedMax := m.remoteScrollLimit(); m.scroll > collapsedMax {
		t.Fatalf("scroll not clamped after collapsing log: scroll=%d > max=%d", m.scroll, collapsedMax)
	}
}

func clickRemoteHit(t *testing.T, m harborModel, targetID string) (harborModel, tea.Cmd) {
	t.Helper()
	p := m.renderedPage()
	for _, r := range p.Hits {
		if r.ID == targetID {
			next, cmd := m.Update(tea.MouseClickMsg(tea.Mouse{X: r.X, Y: r.Y, Button: tea.MouseLeft}))
			return next.(harborModel), cmd
		}
	}
	t.Fatalf("hit target %q not found on screen %s (hits=%+v)", targetID, m.screen, p.Hits)
	return m, nil
}

func TestRemoteProgressFooterMouseActivation(t *testing.T) {
	// 1. Running: clicking footer Cancel and top-right Back both cancel cleanly; disabled Cancel has no hit.
	for _, targetID := range []string{"remote-act:esc", winBackID} {
		t.Run("cancel-via-"+targetID, func(t *testing.T) {
			svc := &fakeRemoteAppService{fakeApplicationService: &fakeApplicationService{}}
			svc.BeforeStep = func(ctx context.Context, step remoteStep) error {
				if step.ID == "verify-ssh" {
					<-ctx.Done()
					return ctx.Err()
				}
				return nil
			}
			m := newRemoteTestModel(svc)
			m.refreshContext = t.Context()
			m.remote.wizard.targetParsed = parsedSSHTarget{Target: "workbox", DefaultName: "workbox"}
			cmd := m.beginWizardSetup()
			// Wait until verify-ssh is running.
			for cmd != nil {
				next, wait := m.Update(cmd())
				m, cmd = next.(harborModel), wait
				if active := summarizeRemoteSetupProgress(m.remote.wizard.steps).ActiveStep; active != nil && active.ID == "verify-ssh" {
					break
				}
			}
			m, _ = clickRemoteHit(t, m, targetID)
			if !m.remote.wizard.cancelling {
				t.Fatalf("clicking %q while running should enter cancelling state", targetID)
			}
			// Disabled Cancel button must not register a clickable footer hit.
			for _, h := range m.renderedPage().Hits {
				if h.ID == "remote-act:esc" {
					t.Fatalf("disabled Cancel action should not have an active hit rect: %+v", h)
				}
			}
			m = drainCmd(m, cmd)
			if m.remote.wizard.setupOutcome != remoteSetupCancelled {
				t.Fatalf("expected cancelled outcome after mouse cancel, got %q", m.remote.wizard.setupOutcome)
			}
		})
	}

	// 2. Failed CLI step: click Full log, China mirror, Local upload, Retry, Skip CLI & done, Done.
	ws := remoteWorkspace{Version: 1, ID: strings.Repeat("d", 32), State: "/srv/harbor"}
	svc := &fakeRemoteAppService{
		fakeApplicationService: &fakeApplicationService{},
		mockRemoteMachineService: mockRemoteMachineService{
			probeResult: remoteProbeResult{
				Target:          "cnb",
				OS:              "linux",
				Arch:            "amd64",
				HasCurl:         true,
				HasNPM:          true,
				DefaultStateDir: "/srv/harbor",
			},
			SetupWorkspace: ws,
			SetupError: &remoteSetupError{
				StepID:    "install-cli:codex",
				ClientID:  "codex",
				Summary:   "dial tcp releases.openai.com:443: i/o timeout",
				FullLog:   "detailed stderr line 1\ndetailed stderr line 2",
				IsNetwork: true,
			},
		},
	}
	m := newRemoteTestModel(svc)
	m.width, m.height = 105, 33
	m.openRemoteAddWizard()
	m.remote.wizard.targetParsed = parsedSSHTarget{Target: "cnb", DefaultName: "cnb"}
	m.remote.wizard.machineName = "cnb"
	m.applyProbeDefaults(svc.probeResult)
	m.remote.wizard.selectedCLIs = map[string]bool{"codex": true}
	cmd := m.beginWizardSetup()
	m = drainCmd(m, cmd)

	// Click Full log -> expands diagnostic log.
	m, _ = clickRemoteHit(t, m, "remote-act:i")
	if !m.remote.wizard.setupLog {
		t.Fatalf("clicking Full log should expand setupLog")
	}

	// Click China mirror -> switches CLISource and retries.
	m, cmd = clickRemoteHit(t, m, "remote-act:m")
	m = drainCmd(m, cmd)
	if svc.LastSetupReq.CLISource != remoteInstallCNMirror {
		t.Fatalf("clicking China mirror should retry with cn-mirror, got %q", svc.LastSetupReq.CLISource)
	}

	// Click Local upload -> switches CLISource and retries.
	m, cmd = clickRemoteHit(t, m, "remote-act:s")
	m = drainCmd(m, cmd)
	if svc.LastSetupReq.CLISource != remoteInstallLocalUpload {
		t.Fatalf("clicking Local upload should retry with local upload, got %q", svc.LastSetupReq.CLISource)
	}

	// Click Retry -> triggers another setup attempt.
	prevCalls := svc.SetupCalls
	m, cmd = clickRemoteHit(t, m, "remote-act:r")
	m = drainCmd(m, cmd)
	if svc.SetupCalls != prevCalls+1 {
		t.Fatalf("clicking Retry should increment SetupCalls: got %d want %d", svc.SetupCalls, prevCalls+1)
	}

	// Click Skip CLI & done -> marks setupDone.
	m, _ = clickRemoteHit(t, m, "remote-act:d")
	if !m.remote.wizard.setupDone || !m.remote.wizard.setupSkippedCLIs {
		t.Fatalf("clicking Skip CLI & done should finish wizard: done=%v skipped=%v", m.remote.wizard.setupDone, m.remote.wizard.setupSkippedCLIs)
	}

	// Click Done -> returns to remote-list.
	m, cmd = clickRemoteHit(t, m, "remote-act:enter")
	m = drainCmd(m, cmd)
	if m.screen != "remote-list" {
		t.Fatalf("clicking Done should return to remote-list, got %s", m.screen)
	}
}

func TestRemoteProgressResponsiveAllStatesAndModes(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	prevProfile := lipgloss.Writer.Profile
	t.Cleanup(func() { lipgloss.Writer.Profile = prevProfile })

	svc := &fakeRemoteAppService{
		fakeApplicationService: &fakeApplicationService{},
		mockRemoteMachineService: mockRemoteMachineService{
			probeResult: remoteProbeResult{
				Target:          "workbox",
				OS:              "linux",
				Arch:            "amd64",
				HasCurl:         true,
				HasNPM:          true,
				DefaultStateDir: "/home/dev/.local/state/agent-harbor",
			},
		},
	}

	// Outer terminal sizes AND actual Herdr popup interior dimensions.
	sizes := [][2]int{
		{160, 45}, {100, 30}, {80, 24}, {60, 24},
		{105, 33}, {57, 21}, {41, 16}, {46, 15},
	}

	modes := []struct {
		name    string
		noColor bool
		ascii   bool
	}{
		{name: "truecolor", noColor: false, ascii: false},
		{name: "no-color", noColor: true, ascii: false},
		{name: "ascii", noColor: true, ascii: true},
	}

	baseSteps := func() []remoteStep {
		return []remoteStep{
			{ID: "verify-ssh", Label: "Verify SSH access", State: remoteStepDone, Detail: "linux/amd64"},
			{ID: "install-harbor", Label: "Download & install Harbor on server", State: remoteStepDone, Detail: "/home/dev/.local/bin/agent-harbor"},
			{ID: "prepare-workspace", Label: "Prepare isolated remote workspace", State: remoteStepDone, Detail: "/home/dev/.local/state/agent-harbor"},
			{ID: "save-machine", Label: "Save machine in Herdr", State: remoteStepDone, Detail: "workbox", MachineSaved: true},
			{ID: "install-cli:codex", Label: "Install Codex (official)", State: remoteStepPending, ClientID: "codex"},
			{ID: "install-cli:claude", Label: "Install Claude Code (official)", State: remoteStepPending, ClientID: "claude"},
		}
	}

	states := []struct {
		name  string
		setup func(*harborModel)
	}{
		{
			name: "running",
			setup: func(m *harborModel) {
				steps := baseSteps()
				steps[3].State = remoteStepRunning
				steps[3].Detail = ""
				m.remote.wizard.running = true
				m.remote.wizard.steps = steps
			},
		},
		{
			name: "cancelling",
			setup: func(m *harborModel) {
				steps := baseSteps()
				steps[3].State = remoteStepRunning
				steps[3].Detail = ""
				m.remote.wizard.running = true
				m.remote.wizard.cancelling = true
				m.remote.wizard.steps = steps
			},
		},
		{
			name: "cancelled-before-save",
			setup: func(m *harborModel) {
				steps := baseSteps()
				steps[3].State = remoteStepCancelled
				steps[3].Detail = "cancelled by user"
				m.remote.wizard.setupOutcome = remoteSetupCancelled
				m.remote.wizard.checkpoints.HarborPath = "/home/dev/.local/bin/agent-harbor"
				m.remote.wizard.steps = steps
			},
		},
		{
			name: "cancelled-after-save",
			setup: func(m *harborModel) {
				steps := baseSteps()
				steps[4].State = remoteStepCancelled
				steps[4].Detail = "cancelled by user"
				m.remote.wizard.setupOutcome = remoteSetupCancelled
				m.remote.wizard.checkpoints.MachineSaved = true
				m.remote.wizard.steps = steps
			},
		},
		{
			name: "failed-with-log",
			setup: func(m *harborModel) {
				steps := baseSteps()
				steps[4].State = remoteStepFailed
				steps[4].Detail = "dial tcp releases.openai.com:443: i/o timeout"
				steps[4].IsNetwork = true
				m.remote.wizard.checkpoints.MachineSaved = true
				m.remote.wizard.setupOutcome = remoteSetupFailed
				m.remote.wizard.setupErr = "remote Codex install failed: dial tcp releases.openai.com:443: i/o timeout"
				m.remote.wizard.setupErrStepID = "install-cli:codex"
				m.remote.wizard.setupErrClientID = "codex"
				m.remote.wizard.setupErrIsNetwork = true
				m.remote.wizard.setupErrLog = "npm ERR! code ETIMEDOUT\nnpm ERR! network request to https://registry.npmjs.org failed\nCheck server network or use China mirror."
				m.remote.wizard.setupLog = true
				m.remote.wizard.steps = steps
			},
		},
		{
			name: "succeeded",
			setup: func(m *harborModel) {
				steps := baseSteps()
				steps[4].State = remoteStepDone
				steps[4].Detail = "installed"
				steps[5].State = remoteStepSkipped
				steps[5].Detail = "skipped"
				m.remote.wizard.checkpoints.MachineSaved = true
				m.remote.wizard.setupOutcome = remoteSetupSucceeded
				m.remote.wizard.setupDone = true
				m.remote.wizard.setupSkippedCLIs = true
				m.remote.wizard.steps = steps
			},
		},
	}

	for _, mode := range modes {
		t.Run(mode.name, func(t *testing.T) {
			if mode.noColor {
				t.Setenv("NO_COLOR", "1")
				lipgloss.Writer.Profile = colorprofile.Ascii
			} else {
				t.Setenv("NO_COLOR", "")
				_ = os.Unsetenv("NO_COLOR")
				lipgloss.Writer.Profile = colorprofile.TrueColor
			}
			if mode.ascii {
				t.Setenv("AGENT_HARBOR_ASCII", "1")
			} else {
				t.Setenv("AGENT_HARBOR_ASCII", "")
				_ = os.Unsetenv("AGENT_HARBOR_ASCII")
			}

			for _, sz := range sizes {
				for _, st := range states {
					m := newRemoteTestModel(svc)
					m.width, m.height = sz[0], sz[1]
					m.openRemoteAddWizard()
					m.remote.wizard.targetParsed = parsedSSHTarget{Target: "workbox", Host: "workbox", DefaultName: "workbox"}
					m.remote.wizard.machineName = "workbox"
					m.applyProbeDefaults(svc.probeResult)
					m.screen = "remote-add-progress"
					st.setup(&m)

					view := m.View().Content
					lines := strings.Split(view, "\n")
					if len(lines) != sz[1] {
						t.Fatalf("mode=%s state=%s size=%dx%d: got %d lines, want %d", mode.name, st.name, sz[0], sz[1], len(lines), sz[1])
					}
					for i, line := range lines {
						if w := ansi.StringWidth(line); w > sz[0] {
							t.Fatalf("mode=%s state=%s size=%dx%d line %d overflowed: width %d > %d (%q)", mode.name, st.name, sz[0], sz[1], i, w, sz[0], ansi.Strip(line))
						}
					}
					if mode.noColor && strings.Contains(view, "\x1b[") {
						t.Fatalf("mode=%s state=%s size=%dx%d emitted ANSI escapes under NO_COLOR=1:\n%q", mode.name, st.name, sz[0], sz[1], view)
					}
					plain := ansi.Strip(view)
					if !strings.Contains(plain, "%") {
						t.Fatalf("mode=%s state=%s size=%dx%d missing progress percentage:\n%s", mode.name, st.name, sz[0], sz[1], plain)
					}
					for _, noisy := range []string{"[ ]", "[●]", "[✓]", "[!]", "[-]"} {
						if strings.Contains(plain, noisy) {
							t.Fatalf("mode=%s state=%s size=%dx%d retained noisy bracket badge %q:\n%s", mode.name, st.name, sz[0], sz[1], noisy, plain)
						}
					}
					if mode.ascii {
						for _, uni := range []string{"▆", "─", "✓", "●", "○", "×"} {
							if strings.Contains(plain, uni) {
								t.Fatalf("mode=%s state=%s size=%dx%d leaked Unicode glyph %q in ASCII mode:\n%s", mode.name, st.name, sz[0], sz[1], uni, plain)
							}
						}
					}
					if sz[0] < 90 {
						assertNarrowScrollRailGap(t, plain, sz[0], mode.name, st.name)
					}
				}
			}
		})
	}
}

// assertNarrowScrollRailGap verifies that on narrow (<90 col) popups with an
// active right-edge scroll rail, progress-bar and step rows keep a 1-column
// space gap before the rail glyph instead of touching it (e.g. "80%█" or "…█").
func assertNarrowScrollRailGap(t *testing.T, plainView string, width int, modeName, stateName string) {
	t.Helper()
	lines := strings.Split(plainView, "\n")
	if len(lines) <= 4 {
		return
	}
	for i := 2; i < len(lines)-2; i++ {
		ln := lines[i]
		if strings.Contains(ln, "Diagnostic log") || ansi.StringWidth(ln) < width {
			continue
		}
		runes := []rune(ln)
		if len(runes) < 2 {
			continue
		}
		last := runes[len(runes)-1]
		if last != '█' && last != '│' && last != '#' && last != '|' {
			continue
		}
		isProgressOrStep := strings.HasPrefix(ln, "   ") || strings.Contains(ln, "%")
		if isProgressOrStep && runes[len(runes)-2] != ' ' {
			t.Fatalf("mode=%s state=%s width=%d row=%d touched scroll rail without 1-cell gap: %q", modeName, stateName, width, i, ln)
		}
	}
}

func drainSetupEventsWithTimeout(t *testing.T, m harborModel, cmd tea.Cmd, stopWhen func(harborModel) bool) (harborModel, tea.Cmd) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for cmd != nil {
		if time.Now().After(deadline) {
			t.Fatalf("timed out draining remote setup events: running=%v cancelling=%v outcome=%q steps=%+v", m.remote.wizard.running, m.remote.wizard.cancelling, m.remote.wizard.setupOutcome, m.remote.wizard.steps)
		}
		ch := make(chan tea.Msg, 1)
		go func(c tea.Cmd) { ch <- c() }(cmd)
		var msg tea.Msg
		select {
		case msg = <-ch:
		case <-time.After(time.Until(deadline)):
			t.Fatalf("timed out waiting for setup cmd message")
		}
		if msg == nil {
			return m, nil
		}
		var next tea.Model
		next, cmd = m.Update(msg)
		m = next.(harborModel)
		if stopWhen != nil && stopWhen(m) {
			return m, cmd
		}
	}
	return m, nil
}

func waitForStubCall(t *testing.T, fixture remoteSetupStub, start int, wantCmd string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, call := range fixture.calls(t)[start:] {
			cmdName, _, _ := strings.Cut(call, " ")
			if cmdName == wantCmd {
				return
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for stub subprocess %q (calls=%v)", wantCmd, fixture.calls(t)[start:])
}

func TestRemoteWizardProgressWithRealHarborService(t *testing.T) {
	t.Run("cancel-retry-fail-mirror-checkpoints", func(t *testing.T) {
		fixture := newRemoteSetupStub(t)
		m := newHarborModel(harborService{})
		m.refreshing = false
		m.width, m.height = 100, 30
		m.refreshContext = t.Context()
		m.remote.wizard.targetParsed = parsedSSHTarget{Target: fixture.req.Target, Host: fixture.req.Target, DefaultName: fixture.req.Name}
		m.remote.wizard.machineName = fixture.req.Name
		m.remote.wizard.stateDir = fixture.req.StateDir
		m.remote.wizard.harborMode = remoteInstallRemote
		m.remote.wizard.cliSource = remoteInstallRemote
		m.remote.wizard.selectedCLIs = map[string]bool{"codex": true, "claude": true}
		m.remote.wizard.probe = &remoteProbeResult{
			Target:          fixture.req.Target,
			OS:              "linux",
			Arch:            "amd64",
			HasCurl:         true,
			HasNPM:          true,
			DefaultStateDir: fixture.req.StateDir,
		}

		// (a) Esc cancel mid-install-harbor -> Cancelling setup -> Setup cancelled. No machine was saved.
		t.Setenv("AH_SETUP_TEST_BLOCK", "install-harbor")
		startA := len(fixture.calls(t))
		cmd := m.beginWizardSetup()
		m, cmd = drainSetupEventsWithTimeout(t, m, cmd, func(cur harborModel) bool {
			active := summarizeRemoteSetupProgress(cur.remote.wizard.steps).ActiveStep
			return active != nil && active.ID == "install-harbor"
		})
		waitForStubCall(t, fixture, startA, "install-harbor")

		next, _ := m.Update(uiKey("esc"))
		m = next.(harborModel)
		if !m.remote.wizard.running || !m.remote.wizard.cancelling {
			t.Fatalf("expected immediate cancelling state mid-install-harbor: running=%v cancelling=%v", m.remote.wizard.running, m.remote.wizard.cancelling)
		}
		if cancellingView := cleanUI(m.View().Content); !strings.Contains(cancellingView, "Cancelling setup") {
			t.Fatalf("expected Cancelling setup banner mid-install-harbor:\n%s", cancellingView)
		}
		m, _ = drainSetupEventsWithTimeout(t, m, cmd, nil)
		if m.remote.wizard.running || m.remote.wizard.cancelling || m.remote.wizard.setupDone || m.remote.wizard.setupOutcome != remoteSetupCancelled || m.remote.wizard.checkpoints.MachineSaved {
			t.Fatalf("unexpected state after mid-install-harbor cancel: running=%v cancelling=%v done=%v outcome=%q saved=%v err=%q",
				m.remote.wizard.running, m.remote.wizard.cancelling, m.remote.wizard.setupDone, m.remote.wizard.setupOutcome, m.remote.wizard.checkpoints.MachineSaved, m.remote.wizard.setupErr)
		}
		viewA := cleanUI(m.View().Content)
		if !strings.Contains(viewA, "Setup cancelled. No machine was saved.") || strings.Contains(viewA, "Failed:") || strings.Contains(viewA, "Skip CLI & done") {
			t.Fatalf("unexpected cancelled-before-save view:\n%s", viewA)
		}

		// (b) 'r' Retry past save-machine, then Esc cancel mid-install-cli:codex -> MachineSaved == true.
		t.Setenv("AH_SETUP_TEST_BLOCK", "install-cli:codex")
		startB := len(fixture.calls(t))
		next, cmd = m.Update(uiKey("r"))
		m = next.(harborModel)
		m, cmd = drainSetupEventsWithTimeout(t, m, cmd, func(cur harborModel) bool {
			active := summarizeRemoteSetupProgress(cur.remote.wizard.steps).ActiveStep
			return active != nil && active.ID == "install-cli:codex"
		})
		waitForStubCall(t, fixture, startB, "install-cli:codex")

		next, _ = m.Update(uiKey("esc"))
		m = next.(harborModel)
		if !m.remote.wizard.running || !m.remote.wizard.cancelling {
			t.Fatalf("expected immediate cancelling state mid-install-cli:codex")
		}
		m, _ = drainSetupEventsWithTimeout(t, m, cmd, nil)
		if m.remote.wizard.running || m.remote.wizard.setupDone || m.remote.wizard.setupOutcome != remoteSetupCancelled || !m.remote.wizard.checkpoints.MachineSaved {
			t.Fatalf("unexpected state after mid-CLI cancel: running=%v done=%v outcome=%q saved=%v",
				m.remote.wizard.running, m.remote.wizard.setupDone, m.remote.wizard.setupOutcome, m.remote.wizard.checkpoints.MachineSaved)
		}
		viewB := cleanUI(m.View().Content)
		if !strings.Contains(viewB, `Setup cancelled during CLI install. Saved "Build" in Herdr.`) || !strings.Contains(viewB, "Skip CLI & done") || strings.Contains(viewB, "Failed:") {
			t.Fatalf("unexpected cancelled-after-save view:\n%s", viewB)
		}

		// (c) 'r' Retry where codex succeeds and claude fails on official timeout -> Failed + Tip + 'i' Diagnostic log.
		t.Setenv("AH_SETUP_TEST_BLOCK", "")
		t.Setenv("AH_SETUP_TEST_FAIL_OFFICIAL", "claude")
		startC := len(fixture.calls(t))
		next, cmd = m.Update(uiKey("r"))
		m = next.(harborModel)
		m, _ = drainSetupEventsWithTimeout(t, m, cmd, nil)
		if m.remote.wizard.running || m.remote.wizard.setupDone || m.remote.wizard.setupOutcome != remoteSetupFailed ||
			m.remote.wizard.setupErrStepID != "install-cli:claude" || m.remote.wizard.setupErrClientID != "claude" || !m.remote.wizard.setupErrIsNetwork {
			t.Fatalf("unexpected state after claude official timeout: running=%v done=%v outcome=%q step=%q client=%q net=%v err=%q",
				m.remote.wizard.running, m.remote.wizard.setupDone, m.remote.wizard.setupOutcome, m.remote.wizard.setupErrStepID, m.remote.wizard.setupErrClientID, m.remote.wizard.setupErrIsNetwork, m.remote.wizard.setupErr)
		}
		callsC := fixture.calls(t)[startC:]
		if !slices.Equal(callsC, []string{"install-cli:codex official", "install-cli:claude official"}) {
			t.Fatalf("retry after save-machine should reuse probe/Harbor/workspace/save checkpoints, got calls=%v", callsC)
		}
		viewC := cleanUI(m.View().Content)
		for _, want := range []string{"Failed:", "Tip:", "China mirror", "Full log"} {
			if !strings.Contains(viewC, want) {
				t.Fatalf("missing %q in real-service failure view:\n%s", want, viewC)
			}
		}
		next, _ = m.Update(uiKey("i"))
		m = next.(harborModel)
		logView := cleanUI(m.View().Content)
		if !m.remote.wizard.setupLog || !strings.Contains(logView, "Diagnostic log") || !strings.Contains(logView, "i/o timeout") {
			t.Fatalf("expected expanded Diagnostic log with stderr timeout:\n%s", logView)
		}

		// (d) 'm' China mirror retry -> must NOT re-run Harbor, workspace, save-machine, or codex; claude cn succeeds.
		startD := len(fixture.calls(t))
		next, cmd = m.Update(uiKey("m"))
		m = next.(harborModel)
		m, _ = drainSetupEventsWithTimeout(t, m, cmd, nil)
		if m.remote.wizard.running || !m.remote.wizard.setupDone || m.remote.wizard.setupOutcome != remoteSetupSucceeded {
			t.Fatalf("expected China mirror retry to succeed: running=%v done=%v outcome=%q err=%q",
				m.remote.wizard.running, m.remote.wizard.setupDone, m.remote.wizard.setupOutcome, m.remote.wizard.setupErr)
		}
		callsD := fixture.calls(t)[startD:]
		if !slices.Equal(callsD, []string{"install-cli:claude cn"}) {
			t.Fatalf("China mirror retry must skip Harbor, workspace, save-machine, and codex; got calls=%v", callsD)
		}
		viewD := cleanUI(m.View().Content)
		if !strings.Contains(viewD, "100%") || !strings.Contains(viewD, `Saved "Build".`) {
			t.Fatalf("expected 100%% and Saved \"Build\". in final real-service view:\n%s", viewD)
		}
	})

	t.Run("preflight-duplicate-name-and-auto-skip", func(t *testing.T) {
		fixture := newRemoteSetupStub(t)
		t.Setenv("AH_SETUP_TEST_MACHINES", `[{"label":"Build"}]`)

		m := newHarborModel(harborService{})
		m.refreshing = false
		m.width, m.height = 100, 30
		m.refreshContext = t.Context()
		m.remote.wizard.targetParsed = parsedSSHTarget{Target: fixture.req.Target, Host: fixture.req.Target, DefaultName: fixture.req.Name}
		m.remote.wizard.machineName = fixture.req.Name
		m.remote.wizard.stateDir = fixture.req.StateDir
		m.remote.wizard.harborMode = remoteInstallRemote

		cmd := m.beginWizardSetup()
		m, _ = drainSetupEventsWithTimeout(t, m, cmd, nil)
		if m.remote.wizard.setupOutcome != remoteSetupFailed || m.remote.wizard.setupErrStepID != "" {
			t.Fatalf("expected preflight failure before steps start: outcome=%q step=%q err=%q", m.remote.wizard.setupOutcome, m.remote.wizard.setupErrStepID, m.remote.wizard.setupErr)
		}
		if m.remote.wizard.canRetryWithLocalUpload() || strings.Contains(cleanUI(m.View().Content), "Switch to local upload") {
			t.Fatalf("preflight duplicate-name failure must not offer Harbor local upload:\n%s", cleanUI(m.View().Content))
		}

		// Auto mode with discovered Harbor skips install-harbor cleanly and completes to 100%.
		t.Setenv("AH_SETUP_TEST_MACHINES", "[]")
		t.Setenv("AH_SETUP_TEST_EXISTING_HARBOR", remoteSetupStubHarborPath)
		m.remote.wizard.harborMode = remoteInstallAuto
		m.remote.wizard.resetSetupCheckpoints()
		cmd = m.beginWizardSetup()
		m, _ = drainSetupEventsWithTimeout(t, m, cmd, nil)
		if !m.remote.wizard.setupDone || m.remote.wizard.setupOutcome != remoteSetupSucceeded || m.remote.wizard.checkpoints.HarborPath != remoteSetupStubHarborPath {
			t.Fatalf("expected auto-skip setup to succeed: done=%v outcome=%q cp=%+v err=%q", m.remote.wizard.setupDone, m.remote.wizard.setupOutcome, m.remote.wizard.checkpoints, m.remote.wizard.setupErr)
		}
		if len(m.remote.wizard.steps) < 2 || m.remote.wizard.steps[1].State != remoteStepSkipped {
			t.Fatalf("expected install-harbor skipped in auto mode: %+v", m.remote.wizard.steps)
		}
		if view := cleanUI(m.View().Content); !strings.Contains(view, "100%") || !strings.Contains(view, `Saved "Build".`) {
			t.Fatalf("expected 100%% and Saved in auto-skip view:\n%s", view)
		}
	})
}

func TestRemoteWizardStep2MultiSelectPersistenceMouseAndNarrowRail(t *testing.T) {
	newStep2Model := func(probe remoteProbeResult, w, h int) harborModel {
		svc := &fakeRemoteAppService{
			fakeApplicationService: &fakeApplicationService{},
			mockRemoteMachineService: mockRemoteMachineService{
				probeResult: probe,
			},
		}
		m := newRemoteTestModel(svc)
		m.width, m.height = w, h
		m.openRemoteAddWizard()
		m.remote.wizard.targetParsed = parsedSSHTarget{Target: "workbox", Host: "workbox", DefaultName: "workbox"}
		m.remote.wizard.machineName = "workbox"
		m.applyProbeDefaults(probe)
		m.screen = "remote-add-check"
		return m
	}

	t.Run("space-enter-toggle-more-clis-collapse-persistence-and-a-advanced", func(t *testing.T) {
		probe := remoteProbeResult{
			Target:          "workbox",
			OS:              "linux",
			Arch:            "amd64",
			HasCurl:         true,
			HasNPM:          true,
			DefaultStateDir: "/home/dev/.local/state/agent-harbor",
		}
		m := newStep2Model(probe, 100, 30)

		// Verify option indices stay intact: 0=Method, 1=Source, 2=Codex, 3=Claude Code, 4=Antigravity, 5=More CLIs (3).
		opts := m.wizardCheckOptions()
		wantIDs := []string{"harbor:mode", "cli:source", "cli:toggle:codex", "cli:toggle:claude", "cli:toggle:agy", "cli:more"}
		if len(opts) != len(wantIDs) {
			t.Fatalf("unexpected Step 2 option count: got %d, want %d (%+v)", len(opts), len(wantIDs), opts)
		}
		for i, want := range wantIDs {
			if opts[i].ID != want {
				t.Fatalf("option[%d].ID = %q, want %q", i, opts[i].ID, want)
			}
		}

		// Move to Codex (index 2) and toggle with Space, then Claude Code (index 3) and toggle with Enter.
		next, _ := m.Update(uiKey("j"))
		next, _ = next.(harborModel).Update(uiKey("j"))
		next, _ = next.(harborModel).Update(uiKey("space"))
		next, _ = next.(harborModel).Update(uiKey("j"))
		next, _ = next.(harborModel).Update(uiKey("enter"))
		m = next.(harborModel)
		if !slices.Equal(m.remote.wizard.selectedCLIList(), []string{"codex", "claude"}) {
			t.Fatalf("expected [codex claude], got %v", m.remote.wizard.selectedCLIList())
		}
		if view := cleanUI(m.View().Content); !strings.Contains(view, "2 selected") {
			t.Fatalf("expected '2 selected' in AI CLIs groupBand:\n%s", view)
		}

		// Toggle Claude back off with Space.
		next, _ = m.Update(uiKey("space"))
		m = next.(harborModel)
		if !slices.Equal(m.remote.wizard.selectedCLIList(), []string{"codex"}) {
			t.Fatalf("expected [codex] after unchecking claude, got %v", m.remote.wizard.selectedCLIList())
		}

		// Move past Antigravity (index 4) to More CLIs (index 5), expand, check Gemini CLI (index 6), then collapse.
		next, _ = m.Update(uiKey("j"))                  // 4: Antigravity
		next, _ = next.(harborModel).Update(uiKey("j")) // 5: More CLIs
		next, _ = next.(harborModel).Update(uiKey("enter"))
		m = next.(harborModel)
		if !m.remote.wizard.moreCLIsOpen {
			t.Fatalf("expected More CLIs expanded")
		}
		next, _ = m.Update(uiKey("j")) // 6: Gemini CLI
		next, _ = next.(harborModel).Update(uiKey("space"))
		m = next.(harborModel)
		if !slices.Equal(m.remote.wizard.selectedCLIList(), []string{"codex", "gemini"}) {
			t.Fatalf("expected [codex gemini] after checking Gemini CLI, got %v", m.remote.wizard.selectedCLIList())
		}

		// Collapse More CLIs: gemini must stay checked in uiMultiSelect, selectedCLIList, selectedCLINames, and UI summary.
		next, _ = m.Update(uiKey("k")) // 5: Hide more CLIs
		next, _ = next.(harborModel).Update(uiKey("enter"))
		m = next.(harborModel)
		if m.remote.wizard.moreCLIsOpen {
			t.Fatalf("expected More CLIs collapsed")
		}
		if !slices.Equal(m.remote.wizard.selectedCLIList(), []string{"codex", "gemini"}) {
			t.Fatalf("collapsing More CLIs dropped gemini: %v", m.remote.wizard.selectedCLIList())
		}
		if !slices.Equal(m.remote.wizard.selectedCLINames(), []string{"Codex", "Gemini CLI"}) {
			t.Fatalf("selectedCLINames mismatch after collapse: %v", m.remote.wizard.selectedCLINames())
		}
		if m.remote.wizard.resolvedCLISelect().Count() != 2 {
			t.Fatalf("uiMultiSelect.Count() = %d, want 2", m.remote.wizard.resolvedCLISelect().Count())
		}
		collapsedOpts := m.wizardCheckOptions()
		if len(collapsedOpts) != 6 || collapsedOpts[5].Value != "1 selected · Gemini CLI, OpenCode, Pi" {
			t.Fatalf("collapsed More CLIs option mismatch: %+v", collapsedOpts)
		}
		collapsedView := cleanUI(m.View().Content)
		for _, want := range []string{"2 selected", "More CLIs (3)", "1 selected · Gemini CLI"} {
			if !strings.Contains(collapsedView, want) {
				t.Fatalf("collapsed More CLIs view missing %q:\n%s", want, collapsedView)
			}
		}

		// Pressing 'a' toggles Advanced cleanly and does NOT select all CLIs.
		next, _ = m.Update(uiKey("a"))
		m = next.(harborModel)
		if !m.remote.wizard.advancedOpen {
			t.Fatalf("'a' should open Advanced")
		}
		if !slices.Equal(m.remote.wizard.selectedCLIList(), []string{"codex", "gemini"}) {
			t.Fatalf("'a' Advanced collided with multi-select selection: %v", m.remote.wizard.selectedCLIList())
		}
	})

	t.Run("installed-and-readonly-notices-and-two-step-mouse-clicks", func(t *testing.T) {
		probe := remoteProbeResult{
			Target:          "workbox",
			OS:              "linux",
			Arch:            "amd64",
			HasCurl:         true,
			HasNPM:          true,
			DefaultStateDir: "/home/dev/.local/state/agent-harbor",
			CodexStatus:     &remoteCodexStatus{Installed: true, Compatibility: "compatible", Version: "0.172.0"},
		}
		m := newStep2Model(probe, 100, 30)

		// First click on Codex (Installed) moves cursor without setting notice; second click shows installed notice.
		m, _ = clickRemoteHit(t, m, "remote-opt:cli:toggle:codex")
		if m.remote.wizard.checkCursor != 2 || m.remote.notice != "" {
			t.Fatalf("first click on Installed row should only focus: cursor=%d notice=%q", m.remote.wizard.checkCursor, m.remote.notice)
		}
		m, _ = clickRemoteHit(t, m, "remote-opt:cli:toggle:codex")
		if m.remote.notice != "Codex is already installed on this server." || len(m.remote.wizard.selectedCLIList()) != 0 {
			t.Fatalf("second click on Installed row should show notice without selecting: notice=%q selected=%v", m.remote.notice, m.remote.wizard.selectedCLIList())
		}
		// Space and Enter on Installed row also preserve the notice and never check it.
		m.remote.notice = ""
		next, _ := m.Update(uiKey("space"))
		m = next.(harborModel)
		if m.remote.notice != "Codex is already installed on this server." || len(m.remote.wizard.selectedCLIList()) != 0 {
			t.Fatalf("Space on Installed row should show notice without selecting: notice=%q selected=%v", m.remote.notice, m.remote.wizard.selectedCLIList())
		}

		// First click on Antigravity (ReadOnly) moves cursor; second click shows manual-install notice.
		m, _ = clickRemoteHit(t, m, "remote-opt:cli:toggle:agy")
		if m.remote.wizard.checkCursor != 4 {
			t.Fatalf("first click on Antigravity should focus index 4, got %d", m.remote.wizard.checkCursor)
		}
		m, _ = clickRemoteHit(t, m, "remote-opt:cli:toggle:agy")
		if m.remote.notice != "Antigravity must be installed manually on the server." || len(m.remote.wizard.selectedCLIList()) != 0 {
			t.Fatalf("second click on ReadOnly row should show notice without selecting: notice=%q selected=%v", m.remote.notice, m.remote.wizard.selectedCLIList())
		}
		// Enter on ReadOnly row also preserves the notice without selecting.
		m.remote.notice = ""
		next, _ = m.Update(uiKey("enter"))
		m = next.(harborModel)
		if m.remote.notice != "Antigravity must be installed manually on the server." || len(m.remote.wizard.selectedCLIList()) != 0 {
			t.Fatalf("Enter on ReadOnly row should show notice without selecting: notice=%q selected=%v", m.remote.notice, m.remote.wizard.selectedCLIList())
		}

		// Two-step click on selectable Claude Code row focuses first, toggles second.
		m, _ = clickRemoteHit(t, m, "remote-opt:cli:toggle:claude")
		if m.remote.wizard.checkCursor != 3 || len(m.remote.wizard.selectedCLIList()) != 0 {
			t.Fatalf("first click on Claude should focus without toggling: cursor=%d selected=%v", m.remote.wizard.checkCursor, m.remote.wizard.selectedCLIList())
		}
		m, _ = clickRemoteHit(t, m, "remote-opt:cli:toggle:claude")
		if !slices.Equal(m.remote.wizard.selectedCLIList(), []string{"claude"}) || m.remote.notice != "" {
			t.Fatalf("second click on Claude should check it and clear notice: selected=%v notice=%q", m.remote.wizard.selectedCLIList(), m.remote.notice)
		}

		// Two-step click on More CLIs focuses first, expands second.
		m, _ = clickRemoteHit(t, m, "remote-opt:cli:more")
		if m.remote.wizard.moreCLIsOpen {
			t.Fatalf("first click on More CLIs should focus without expanding")
		}
		// Verify focused More CLIs paints "> " cursor in brand (#80D8CF -> 128;216;207) and label in section (#BEB7F2 -> 190;183;242).
		prevProf := lipgloss.Writer.Profile
		lipgloss.Writer.Profile = colorprofile.TrueColor
		focusedMoreANSI := m.View().Content
		lipgloss.Writer.Profile = prevProf
		if !strings.Contains(focusedMoreANSI, "38;2;128;216;207") || !strings.Contains(focusedMoreANSI, "38;2;190;183;242") {
			t.Fatalf("expected focused More CLIs row to separate brand cursor and section label colors")
		}

		// Verify exact clickable boundary in 100x30 split layout (leftW == 54: X=54 clickable, X=55 non-clickable).
		splitPage := m.renderedPage()
		for _, wantID := range []string{"remote-opt:cli:toggle:codex", "remote-opt:cli:more"} {
			var found *uiRect
			for i := range splitPage.Hits {
				if splitPage.Hits[i].ID == wantID {
					found = &splitPage.Hits[i]
					break
				}
			}
			if found == nil {
				t.Fatalf("missing hit %q in 100x30 split page", wantID)
			}
			if got := splitPage.target(54, found.Y); got != wantID {
				t.Fatalf("100x30 split last cell X=54 for %q resolved %q", wantID, got)
			}
			if got := splitPage.target(55, found.Y); got != "" {
				t.Fatalf("100x30 split divider cell X=55 for %q should be non-clickable, got %q", wantID, got)
			}
		}

		m, _ = clickRemoteHit(t, m, "remote-opt:cli:more")
		if !m.remote.wizard.moreCLIsOpen {
			t.Fatalf("second click on More CLIs should expand secondary CLIs")
		}

		// Verify exact clickable boundary in 46x15 narrow scroll-rail layout (leftW == 43: X=43 clickable, X=44 gap & X=45 rail non-clickable).
		narrow := newStep2Model(probe, 46, 15)
		narrow.remote.wizard.moreCLIsOpen = true
		narrow.remote.wizard.advancedOpen = true
		narrow.remote.wizard.checkCursor = 5
		narrowPage := narrow.renderedPage()
		for _, wantID := range []string{"remote-opt:cli:toggle:codex", "remote-opt:cli:more"} {
			var found *uiRect
			for i := range narrowPage.Hits {
				if narrowPage.Hits[i].ID == wantID {
					found = &narrowPage.Hits[i]
					break
				}
			}
			if found == nil {
				t.Fatalf("missing hit %q in 46x15 narrow page", wantID)
			}
			if got := narrowPage.target(43, found.Y); got != wantID {
				t.Fatalf("46x15 narrow last cell X=43 for %q resolved %q", wantID, got)
			}
			if got := narrowPage.target(44, found.Y); got != "" {
				t.Fatalf("46x15 narrow rail-gap cell X=44 for %q should be non-clickable, got %q", wantID, got)
			}
		}
	})

	t.Run("narrow-scroll-rail-gap-and-modes", func(t *testing.T) {
		prevProfile := lipgloss.Writer.Profile
		t.Cleanup(func() { lipgloss.Writer.Profile = prevProfile })

		probe := remoteProbeResult{
			Target:          "workbox",
			OS:              "linux",
			Arch:            "amd64",
			HarborPath:      "/home/dev/.local/bin/agent-harbor",
			HarborVersion:   "v0.1.0-dev.15",
			HasCurl:         true,
			HasNPM:          true,
			DefaultStateDir: "/home/dev/.local/state/agent-harbor",
			CodexStatus:     &remoteCodexStatus{Installed: true, Compatibility: "compatible", Version: "0.172.0"},
		}

		modes := []struct {
			name    string
			noColor bool
			ascii   bool
		}{
			{name: "truecolor", noColor: false, ascii: false},
			{name: "no-color", noColor: true, ascii: false},
			{name: "ascii", noColor: true, ascii: true},
		}

		for _, mode := range modes {
			t.Run(mode.name, func(t *testing.T) {
				if mode.noColor {
					t.Setenv("NO_COLOR", "1")
					lipgloss.Writer.Profile = colorprofile.Ascii
				} else {
					t.Setenv("NO_COLOR", "")
					_ = os.Unsetenv("NO_COLOR")
					lipgloss.Writer.Profile = colorprofile.TrueColor
				}
				if mode.ascii {
					t.Setenv("AGENT_HARBOR_ASCII", "1")
				} else {
					t.Setenv("AGENT_HARBOR_ASCII", "")
					_ = os.Unsetenv("AGENT_HARBOR_ASCII")
				}

				for _, sz := range [][2]int{{46, 15}, {60, 18}, {80, 16}} {
					m := newStep2Model(probe, sz[0], sz[1])
					m.remote.wizard.moreCLIsOpen = true
					m.remote.wizard.advancedOpen = true
					m.remote.wizard.cliSelect = m.remote.wizard.resolvedCLISelect().WithChecked([]string{"claude", "gemini"})
					m.remote.wizard.syncSelectedCLIsFromSelect()
					m.remote.wizard.checkCursor = 3

					view := m.View().Content
					if mode.noColor && strings.Contains(view, "\x1b[") {
						t.Fatalf("mode=%s size=%dx%d emitted ANSI escapes under NO_COLOR=1", mode.name, sz[0], sz[1])
					}
					plain := ansi.Strip(view)
					lines := strings.Split(plain, "\n")
					if len(lines) != sz[1] {
						t.Fatalf("mode=%s size=%dx%d got %d lines, want %d", mode.name, sz[0], sz[1], len(lines), sz[1])
					}
					sawRail := false
					for i := 2; i < len(lines)-2; i++ {
						ln := lines[i]
						if w := ansi.StringWidth(ln); w > sz[0] {
							t.Fatalf("mode=%s size=%dx%d row %d overflowed: %d > %d (%q)", mode.name, sz[0], sz[1], i, w, sz[0], ln)
						}
						runes := []rune(ln)
						if len(runes) < 2 {
							continue
						}
						last := runes[len(runes)-1]
						if last == '█' || last == '│' || last == '#' || last == '|' {
							sawRail = true
							if runes[len(runes)-2] != ' ' {
								t.Fatalf("mode=%s size=%dx%d row %d touched scroll rail without 1-cell gap: %q", mode.name, sz[0], sz[1], i, ln)
							}
						}
					}
					if !sawRail {
						t.Fatalf("mode=%s size=%dx%d expected active scroll rail on overflowing Step 2:\n%s", mode.name, sz[0], sz[1], plain)
					}
					if mode.ascii {
						for _, uni := range []string{"✓", "·", "…", "▸", "▾", "◀", "▶"} {
							if strings.Contains(plain, uni) {
								t.Fatalf("mode=%s size=%dx%d leaked Unicode glyph %q:\n%s", mode.name, sz[0], sz[1], uni, plain)
							}
						}
					}
				}
			})
		}
	})
}

func TestRemoteListAndStep1SharedColumnsNarrowRailAndASCII(t *testing.T) {
	prevProfile := lipgloss.Writer.Profile
	t.Cleanup(func() { lipgloss.Writer.Profile = prevProfile })

	machines := make([]remoteMachine, 14)
	hosts := make([]sshConfigHost, 14)
	for i := 0; i < 14; i++ {
		machines[i] = remoteMachine{
			ID:      fmt.Sprintf("prof-%02d", i),
			Label:   fmt.Sprintf("node-%02d", i),
			Target:  fmt.Sprintf("dev@10.0.0.%d", 10+i),
			Session: herdrSession,
			Enabled: true,
			Status:  "reachable",
		}
		hosts[i] = sshConfigHost{
			Alias:    fmt.Sprintf("host-%02d", i),
			HostName: fmt.Sprintf("10.0.1.%d", 10+i),
			User:     "dev",
		}
	}
	svc := &fakeRemoteAppService{
		fakeApplicationService: &fakeApplicationService{},
		mockRemoteMachineService: mockRemoteMachineService{
			machines: machines,
			sshHosts: hosts,
		},
	}

	for _, asciiMode := range []bool{false, true} {
		if asciiMode {
			t.Setenv("NO_COLOR", "1")
			t.Setenv("AGENT_HARBOR_ASCII", "1")
			lipgloss.Writer.Profile = colorprofile.Ascii
		} else {
			t.Setenv("NO_COLOR", "")
			_ = os.Unsetenv("NO_COLOR")
			t.Setenv("AGENT_HARBOR_ASCII", "")
			_ = os.Unsetenv("AGENT_HARBOR_ASCII")
			lipgloss.Writer.Profile = colorprofile.TrueColor
		}
		for _, sz := range [][2]int{{100, 30}, {100, 20}, {80, 20}, {60, 20}, {46, 15}} {
			m := newRemoteTestModel(svc)
			m.width, m.height = sz[0], sz[1]
			m.screen = "remote-list"
			m.remote.machines = machines
			m.remote.cursor = 10

			listPage, _ := m.remotePage()
			listPlain := ansi.Strip(listPage.view())
			div := " │ "
			if asciiMode {
				div = " | "
			}
			if sz[0] >= 90 {
				if !strings.Contains(listPlain, div) {
					t.Fatalf("remote-list %v ascii=%v missing shared column divider:\n%s", sz, asciiMode, listPlain)
				}
				if sz[1] <= 20 {
					sawLeftRail := false
					for _, ln := range strings.Split(listPlain, "\n") {
						leftPart, _, ok := strings.Cut(ln, div)
						if !ok {
							continue
						}
						r := []rune(leftPart)
						if len(r) >= 2 && (r[len(r)-1] == '█' || r[len(r)-1] == '│' || r[len(r)-1] == ':' || r[len(r)-1] == '|') {
							sawLeftRail = true
							if r[len(r)-2] != ' ' {
								t.Fatalf("remote-list %v ascii=%v left rail lacked 1-cell gap: %q", sz, asciiMode, leftPart)
							}
						}
					}
					if !sawLeftRail {
						t.Fatalf("remote-list %v ascii=%v expected left scroll rail on overflowing split list:\n%s", sz, asciiMode, listPlain)
					}
					for _, hit := range listPage.Hits {
						if strings.HasPrefix(hit.ID, "remote-row:") && hit.X+hit.W > 43 {
							t.Fatalf("remote-list %v hit %+v overlapped left rail", sz, hit)
						}
					}
				}
			}
			if sz[0] < 90 {
				if !strings.Contains(listPlain, "Remote machines") {
					t.Fatalf("remote-list %v missing pinned header:\n%s", sz, listPlain)
				}
				sawRail := false
				for _, ln := range strings.Split(listPlain, "\n") {
					r := []rune(ln)
					if len(r) >= 2 && (r[len(r)-1] == '█' || r[len(r)-1] == '│' || r[len(r)-1] == ':' || r[len(r)-1] == '|') {
						sawRail = true
						if r[len(r)-2] != ' ' {
							t.Fatalf("remote-list %v ascii=%v touched rail without gap: %q", sz, asciiMode, ln)
						}
					}
				}
				if !sawRail {
					t.Fatalf("remote-list %v ascii=%v expected scroll rail on 14 machines:\n%s", sz, asciiMode, listPlain)
				}
			}

			m.openRemoteAddWizard()
			m.remote.wizard.hostCursor = 10
			step1Page, _ := m.remotePage()
			step1Plain := ansi.Strip(step1Page.view())
			if sz[0] >= 90 {
				if !strings.Contains(step1Plain, div) {
					t.Fatalf("remote-add-target %v ascii=%v missing shared column divider:\n%s", sz, asciiMode, step1Plain)
				}
				if sz[1] <= 20 {
					sawLeftRail := false
					for _, ln := range strings.Split(step1Plain, "\n") {
						leftPart, _, ok := strings.Cut(ln, div)
						if !ok {
							continue
						}
						r := []rune(leftPart)
						if len(r) >= 2 && (r[len(r)-1] == '█' || r[len(r)-1] == '│' || r[len(r)-1] == ':' || r[len(r)-1] == '|') {
							sawLeftRail = true
							if r[len(r)-2] != ' ' {
								t.Fatalf("remote-add-target %v ascii=%v left rail lacked 1-cell gap: %q", sz, asciiMode, leftPart)
							}
						}
					}
					if !sawLeftRail {
						t.Fatalf("remote-add-target %v ascii=%v expected left scroll rail on overflowing split Step 1:\n%s", sz, asciiMode, step1Plain)
					}
				}
			}
			if sz[0] < 90 {
				if !strings.Contains(step1Plain, "SSH hosts") {
					t.Fatalf("remote-add-target %v missing pinned SSH hosts header:\n%s", sz, step1Plain)
				}
				sawRail := false
				for _, ln := range strings.Split(step1Plain, "\n") {
					r := []rune(ln)
					if len(r) >= 2 && (r[len(r)-1] == '█' || r[len(r)-1] == '│' || r[len(r)-1] == ':' || r[len(r)-1] == '|') {
						sawRail = true
						if r[len(r)-2] != ' ' {
							t.Fatalf("remote-add-target %v ascii=%v touched rail without gap: %q", sz, asciiMode, ln)
						}
					}
				}
				if !sawRail {
					t.Fatalf("remote-add-target %v ascii=%v expected scroll rail on 14 hosts:\n%s", sz, asciiMode, step1Plain)
				}
			}
		}
	}
}
