package main

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

type firstRunTestService struct {
	*fakeApplicationService
	previews            []freshRestoreRequest
	starts              []freshRestoreRequest
	lists               []backupListOptions
	polls               []freshRestoreJobStatus
	previewErr, listErr error
}

const firstRunFixtureRepo = "/fixtures/" + "backup-repository-that-wraps-across-terminal-lines/backup-repository"
const firstRunFixtureSecret = "fixture-secret-in-input"

func firstRunTestSnapshot(id string, date int) backupSnapshot {
	return backupSnapshot{
		ID: id, ShortID: id[:8], Complete: true, Hostname: "source-machine", WorkspaceID: restoreFixtureWorkspace,
		Time: time.Date(2026, 12, date, 18, 30, 0, 0, time.Local),
	}
}

func newFirstRunTestService() *firstRunTestService {
	return &firstRunTestService{fakeApplicationService: &fakeApplicationService{
		FirstRun:  firstRunStatus{State: firstRunPending, ShowWelcome: true, Remote: true, WorkspaceID: "bbc9225d", Restic: backupToolStatus{Available: true}},
		Snapshots: []backupSnapshot{firstRunTestSnapshot(restoreFixturePreSnapshot, 5), firstRunTestSnapshot(restoreFixtureSnapshot, 6)},
	}}
}

func (s *firstRunTestService) BackupSnapshots(ctx context.Context, opts backupListOptions) ([]backupSnapshot, error) {
	opts.PasswordFromStdin = append([]byte(nil), opts.PasswordFromStdin...)
	s.lists = append(s.lists, opts)
	if s.listErr != nil {
		return nil, s.listErr
	}
	return s.fakeApplicationService.BackupSnapshots(ctx, opts)
}

func firstRunFixturePreview(req freshRestoreRequest) freshRestorePreview {
	sibling := "/workspace.restored-" + req.SnapshotID[:8]
	top := restoreProjectPlan{ID: "source", SourcePath: "/workspace", TargetPath: "/workspace", ExistingNonEmpty: req.SnapshotID == restoreFixtureSnapshot, TargetExists: true, FileCount: 142}
	if target := req.MapDirs["/workspace"]; target != "" {
		top.TargetPath, top.ExistingNonEmpty, top.TargetExists = target, false, false
	}
	top.WillWrite = !req.HarborOnly && (!top.ExistingNonEmpty || req.OverwriteProjects)
	return freshRestorePreview{restoreResult: restoreResult{
		Mode: restoreCrossHost, DryRun: true, Repository: req.Repository, SnapshotID: req.SnapshotID, ShortID: req.SnapshotID[:8],
		SourceHostname: "source-machine", SourceWorkspaceID: restoreFixtureWorkspace, HasSavedCredentials: true,
		RestoredSessions: 4, ReboundProfiles: 2, Projects: []restoreProjectPlan{top},
	}, SuggestedProjectTargets: map[string]string{"/workspace": sibling}}
}

func (s *firstRunTestService) PreviewFreshRestore(req freshRestoreRequest) (freshRestorePreview, error) {
	req.PasswordFromStdin = append([]byte(nil), req.PasswordFromStdin...)
	s.previews = append(s.previews, req)
	if s.previewErr != nil {
		return freshRestorePreview{}, s.previewErr
	}
	return firstRunFixturePreview(req), nil
}

func (s *firstRunTestService) StartFreshRestore(req freshRestoreRequest) (freshRestoreJobStatus, error) {
	req.PasswordFromStdin = append([]byte(nil), req.PasswordFromStdin...)
	s.starts = append(s.starts, req)
	return s.fakeApplicationService.StartFreshRestore(req)
}

func (s *firstRunTestService) FreshRestoreStatus() (freshRestoreJobStatus, error) {
	if len(s.polls) > 0 {
		s.FreshJob, s.polls = s.polls[0], s.polls[1:]
	}
	return s.fakeApplicationService.FreshRestoreStatus()
}

func firstRunTestUpdate(m harborModel, msg tea.Msg) (harborModel, tea.Cmd) {
	next, cmd := m.Update(msg)
	return next.(harborModel), cmd
}

func firstRunTestKey(m harborModel, key string) (harborModel, tea.Cmd) {
	return firstRunTestUpdate(m, uiKey(key))
}

func firstRunTestReply(t *testing.T, cmd tea.Cmd) tea.Msg {
	t.Helper()
	if cmd == nil {
		t.Fatal("expected an asynchronous action")
	}
	result := cmd()
	if batch, ok := result.(tea.BatchMsg); ok {
		return firstRunTestReply(t, batch[0])
	}
	return result
}

func firstRunTestApply(t *testing.T, m harborModel, cmd tea.Cmd) (harborModel, tea.Cmd) {
	t.Helper()
	return firstRunTestUpdate(m, firstRunTestReply(t, cmd))
}

func firstRunTestOpening(t *testing.T, s *firstRunTestService) (harborModel, tea.Cmd) {
	t.Helper()
	m := newHarborPopupModel(s, false)
	t.Cleanup(m.cancelRefresh)
	return firstRunTestApply(t, m, m.Init())
}

func firstRunTestClick(t *testing.T, m harborModel, id string) (harborModel, tea.Cmd) {
	t.Helper()
	h, ok := findPageHit(m.renderedPage(), id)
	if !ok {
		t.Fatalf("no hit %q on %s\n%s", id, m.screen, ansi.Strip(m.View().Content))
	}
	return firstRunTestUpdate(m, tea.MouseClickMsg{X: h.X, Y: h.Y, Button: tea.MouseLeft})
}

func firstRunTestText(t *testing.T, m harborModel, values ...string) {
	t.Helper()
	frame := strings.Join(strings.Fields(ansi.Strip(m.View().Content)), " ")
	for _, value := range values {
		if !strings.Contains(frame, value) {
			t.Errorf("missing %q on %s\n%s", value, m.screen, ansi.Strip(m.View().Content))
		}
	}
}

func TestAppFirstRunResumesInterruptedRestoreWithPassword(t *testing.T) {
	service := newFirstRunTestService()
	model := newHarborPopupModel(service, false)
	defer model.cancelRefresh()
	model.width, model.height, model.screen = 46, 15, firstRunProgressScreen
	req := freshRestoreRequest{
		OperationID: strings.Repeat("1", 32), Repository: firstRunFixtureRepo,
		SnapshotID: restoreFixtureSnapshot, OverwriteProjects: true,
	}
	model.firstRun = &firstRunUIState{
		job: freshRestoreJobStatus{JobID: req.OperationID, Phase: freshRestoreInterrupted, AwaitingCredentials: true, Request: &req},
	}
	firstRunTestText(t, model, "Resume restore")
	model, _ = firstRunTestKey(model, "r")
	if model.screen != firstRunRepoScreen || model.firstRun.form.focus != initFieldPassword {
		t.Fatal("resume did not focus the repository password")
	}
	model.firstRun.form.passwordInput.SetValue(firstRunFixtureSecret)
	firstRunTestText(t, model, "Password", "Resume restore")
	if strings.Contains(model.View().Content, firstRunFixtureSecret) {
		t.Fatal("resume displayed an unmasked password")
	}
	model, cmd := firstRunTestKey(model, "enter")
	if model.screen != firstRunProgressScreen {
		t.Fatal("did not resubmit the paused restore")
	}
	_, _ = firstRunTestApply(t, model, cmd)
	if len(service.starts) != 1 || service.starts[0].OperationID != req.OperationID ||
		service.starts[0].SnapshotID != req.SnapshotID || !service.starts[0].OverwriteProjects ||
		string(service.starts[0].PasswordFromStdin) != firstRunFixtureSecret || len(service.previews) != 0 {
		t.Fatal("resume did not submit the original approved request")
	}
}

func firstRunTestReceipt(req freshRestoreRequest) freshRestoreJobStatus {
	plan := firstRunFixturePreview(req).restoreResult
	plan.DryRun = false
	plan.Warnings = []string{"One existing login needs review."}
	plan.ManualSteps = []string{"Sign in again before using the shared client environment."}
	req.PasswordFromStdin = nil
	return freshRestoreJobStatus{Phase: freshRestoreCommitted, JobID: "first-run-fixture", Result: &plan, Request: &req}
}

func TestAppFirstRunEntryAndStartFresh(t *testing.T) {
	s := newFirstRunTestService()
	m, _ := firstRunTestOpening(t, s)
	m.width, m.height = 100, 30
	if m.screen != firstRunWelcomeScreen || !reflect.DeepEqual(s.Calls, []string{"first run status"}) {
		t.Fatalf("welcome ran normal startup early: %s %+v", m.screen, s.Calls)
	}
	firstRunTestText(t, m, "Fresh remote workspace · bbc9225d", "Start fresh", "Restore from backup")
	m, cmd := firstRunTestKey(m, "2")
	if cmd != nil || m.screen != firstRunWelcomeScreen || m.firstRun.welcome != 1 {
		t.Fatal("2 did not just select Restore from backup")
	}
	firstRunTestText(t, m, "Connect to the repository in read-only")
	m, cmd = firstRunTestKey(m, "1")
	if cmd != nil || m.screen != firstRunWelcomeScreen || m.firstRun.welcome != 0 || len(s.Calls) != 1 {
		t.Fatal("1 did not just select Start fresh")
	}
	firstRunTestText(t, m, "Open an empty Sessions list.", "Continue", "↑↓/1-2 choose")
	m, cmd = firstRunTestKey(m, "enter")
	m, cmd = firstRunTestApply(t, m, cmd)
	if m.screen != "sessions" || s.FirstRun.State != firstRunFresh || !reflect.DeepEqual(s.Calls, []string{"first run status", "complete first run fresh"}) {
		t.Fatalf("fresh completion %s %+v", m.screen, s.Calls)
	}
	if _, ok := firstRunTestReply(t, cmd).(appLoaded); !ok {
		t.Fatal("fresh completion did not load Sessions")
	}

	legacy := newFirstRunTestService()
	legacy.FirstRun = firstRunStatus{}
	m, cmd = firstRunTestOpening(t, legacy)
	if m.screen != "sessions" || !reflect.DeepEqual(legacy.Calls, []string{"first run status"}) {
		t.Fatalf("legacy startup %s %+v", m.screen, legacy.Calls)
	}
	if _, ok := firstRunTestReply(t, cmd).(appLoaded); !ok {
		t.Fatal("legacy popup did not load Sessions")
	}
	legacy.Calls = nil
	newPopup := newHarborPopupModel(legacy, true)
	t.Cleanup(newPopup.cancelRefresh)
	if _, ok := firstRunTestReply(t, newPopup.Init()).(appLoaded); !ok {
		t.Fatal("New session popup checked first-run state")
	}
	for _, call := range legacy.Calls {
		if call == "first run status" {
			t.Fatal("New session called FirstRunStatus")
		}
	}

	cancel := newFirstRunTestService()
	m, _ = firstRunTestOpening(t, cancel)
	m, _ = firstRunTestKey(m, "2")
	m, _ = firstRunTestKey(m, "enter")
	m, _ = firstRunTestKey(m, "esc")
	m, cmd = firstRunTestKey(m, "q")
	if _, ok := firstRunTestReply(t, cmd).(tea.QuitMsg); !ok || cancel.FirstRun.State != firstRunPending {
		t.Fatal("Esc/q completed pending startup")
	}
}

func TestAppFirstRunSnapshotPlansAndProgress(t *testing.T) {
	s := newFirstRunTestService()
	m, _ := firstRunTestOpening(t, s)
	m, _ = firstRunTestClick(t, m, "first-run-welcome:1")
	if m.screen != firstRunWelcomeScreen || m.firstRun.welcome != 1 {
		t.Fatal("first click should only select Restore from backup")
	}
	m, _ = firstRunTestClick(t, m, "first-run-welcome:1")
	if m.screen != firstRunRepoScreen {
		t.Fatal("second click did not open the repository form")
	}
	m.width, m.height = 60, 24
	m, _ = firstRunTestUpdate(m, tea.PasteMsg{Content: firstRunFixtureRepo})
	m, _ = firstRunTestUpdate(m, tea.KeyPressMsg{Code: tea.KeyTab})
	m, _ = firstRunTestUpdate(m, tea.PasteMsg{Content: firstRunFixtureSecret})
	if m.firstRun.form.passwordInput.Value() != firstRunFixtureSecret || strings.Contains(m.View().Content, firstRunFixtureSecret) {
		t.Fatal("password field did not receive masked input")
	}
	for range 3 {
		m, _ = firstRunTestUpdate(m, tea.KeyPressMsg{Code: tea.KeyTab})
	}
	if m.firstRun.form.focus != initFieldCount-1 || m.firstRun.savePassword {
		t.Fatal("password save must default to Off")
	}
	m, _ = firstRunTestClick(t, m, "first-run-field:4:seg:1")
	if !m.firstRun.savePassword {
		t.Fatal("mouse did not turn password saving on")
	}

	m, cmd := firstRunTestKey(m, "ctrl+s")
	m, stale := firstRunTestApply(t, m, cmd)
	if m.screen != firstRunSnapshotScreen || m.firstRun.snapshots[0].ID != restoreFixtureSnapshot ||
		len(s.lists) != 1 || !s.lists[0].noLock || string(s.lists[0].PasswordFromStdin) != firstRunFixtureSecret {
		t.Fatalf("read-only repository stage %s %+v", m.screen, s.lists)
	}
	selected, ok := findPageHit(m.renderedPage(), "first-run-snapshot:0")
	if !ok {
		t.Fatal("latest snapshot row is not clickable")
	}
	m, cmd = firstRunTestUpdate(m, tea.MouseWheelMsg(tea.Mouse{X: selected.X, Y: selected.Y, Button: tea.MouseWheelDown}))
	if cmd != nil || m.firstRun.cursor != 1 || m.firstRun.selected != 0 {
		t.Fatal("wheel should browse without selecting or starting another preview")
	}
	m, cmd = firstRunTestKey(m, "enter")
	m, _ = firstRunTestApply(t, m, cmd)
	m, _ = firstRunTestApply(t, m, stale)
	if m.firstRun.plan == nil || m.firstRun.plan.SnapshotID != restoreFixturePreSnapshot || m.firstRun.conflicts() ||
		strings.Contains(m.View().Content, "Overwrite existing") {
		t.Fatal("unconflicted preview lost its generation or showed conflict controls")
	}
	firstRunTestText(t, m, "Restores 1 project to their original paths")
	direct := m
	directService := newFirstRunTestService()
	direct.service = directService
	direct, directCmd := firstRunTestKey(direct, "enter")
	direct, _ = firstRunTestApply(t, direct, directCmd)
	if direct.screen != firstRunProgressScreen || len(directService.starts) != 1 {
		t.Fatal("unconflicted preview did not go directly to restore")
	}
	directRequest := directService.starts[0]
	if directRequest.HarborOnly || directRequest.OverwriteProjects || len(directRequest.ExpectedProjectTargets) != 1 ||
		!directRequest.ExpectedProjectTargets[0].WillWrite || directRequest.ExpectedProjectTargets[0].TargetPath != "/workspace" {
		t.Fatalf("unconflicted restore did not use original paths: %+v", directRequest.ExpectedProjectTargets)
	}
	m, _ = firstRunTestKey(m, "up")
	m, cmd = firstRunTestKey(m, "space")
	m, cmd = firstRunTestApply(t, m, cmd)
	m, _ = firstRunTestApply(t, m, cmd)
	if !m.firstRun.conflicts() || !s.previews[len(s.previews)-1].HarborOnly || m.firstRun.plan.Projects[0].WillWrite {
		t.Fatal("existing CNB workspace was not kept by default")
	}
	firstRunTestText(t, m, "Restore summary", "kept untouched", "⇥ projects")
	m, _ = firstRunTestUpdate(m, tea.KeyPressMsg{Code: tea.KeyTab})
	if m.firstRun.snapshotFocus != firstRunModeFocus || m.firstRun.cursor != 0 {
		t.Fatal("Tab did not jump from the first snapshot to Mode")
	}
	m, cmd = firstRunTestClick(t, m, "first-run-snapshot:0")
	if m.firstRun.snapshotFocus != firstRunSnapshotFocus || m.firstRun.cursor != 0 || cmd != nil {
		t.Fatal("clicking the selected snapshot from Mode should only return focus")
	}
	m, _ = firstRunTestUpdate(m, tea.KeyPressMsg{Code: tea.KeyTab})
	m, _ = firstRunTestUpdate(m, tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift})
	if m.firstRun.snapshotFocus != firstRunSnapshotFocus || m.firstRun.cursor != 0 {
		t.Fatal("Shift+Tab did not return to the selected snapshot")
	}
	for _, key := range []string{"1", "2", "3", "o"} {
		m, cmd = firstRunTestKey(m, key)
		if cmd != nil || m.firstRun.strategy != firstRunKeep || m.firstRun.confirmOverwrite {
			t.Fatalf("obsolete shortcut %q still active", key)
		}
	}

	m, cmd = firstRunTestClick(t, m, firstRunModeID+":next")
	m, _ = firstRunTestApply(t, m, cmd)
	if got := m.firstRun.plan.Projects[0]; !got.WillWrite || got.TargetPath != "/workspace.restored-"+restoreFixtureSnapshot[:8] || got.ExistingNonEmpty {
		t.Fatalf("sibling preview %+v", got)
	}
	occupied := *m.firstRun.plan
	occupied.Projects = append([]restoreProjectPlan(nil), occupied.Projects...)
	occupied.Projects[0].ExistingNonEmpty, occupied.Projects[0].WillWrite = true, false
	m, _ = firstRunTestUpdate(m, firstRunPreviewMsg{gen: m.firstRun.generation, kind: firstRunProjectReview, preview: occupied})
	firstRunTestText(t, m, "Sibling target is occupied.", "(Sibling target occupied)")
	m, _ = firstRunTestKey(m, "enter")
	if len(s.starts) != 0 || m.firstRun.restoreDisabled() != "Sibling target occupied" {
		t.Fatal("occupied sibling target was submittable")
	}
	m, cmd = firstRunTestKey(m, "l")
	m, _ = firstRunTestKey(m, "j")
	m, _ = firstRunTestKey(m, "enter")
	if m.firstRun.confirmOverwrite || m.firstRun.snapshotFocus != firstRunConfirmFocus {
		t.Fatal("Enter confirmed an unfinished preview or j skipped confirmation")
	}
	m, _ = firstRunTestApply(t, m, cmd)
	firstRunTestText(t, m, "overwrites existing files", "> [ ] Confirm overwriting existing files", "Space toggle")
	m, cmd = firstRunTestClick(t, m, "first-run-snapshot:0")
	if m.firstRun.snapshotFocus != firstRunSnapshotFocus || m.firstRun.cursor != 0 ||
		m.firstRun.strategy != firstRunOverwrite || cmd != nil {
		t.Fatal("clicking the selected snapshot from Confirm should only return focus")
	}
	m, _ = firstRunTestUpdate(m, tea.KeyPressMsg{Code: tea.KeyTab})
	m, _ = firstRunTestKey(m, "down")
	m, _ = firstRunTestKey(m, "k")
	m, _ = firstRunTestKey(m, "enter")
	if len(s.starts) != 0 || m.screen != firstRunSnapshotScreen || m.firstRun.restoreDisabled() != "Confirm overwrite" {
		t.Fatal("Enter on Mode submitted unconfirmed overwrite")
	}
	m, _ = firstRunTestKey(m, "down")
	m, _ = firstRunTestClick(t, m, firstRunConfirmID)
	if !m.firstRun.confirmOverwrite {
		t.Fatal("click did not confirm overwrite")
	}
	m, _ = firstRunTestKey(m, "space")
	if m.firstRun.confirmOverwrite {
		t.Fatal("Space did not clear overwrite confirmation")
	}
	m, cmd = firstRunTestKey(m, "enter")
	if cmd != nil || !m.firstRun.confirmOverwrite || m.screen != firstRunSnapshotScreen {
		t.Fatal("first Enter on confirmation did not just check it")
	}
	req := m.firstRun.projectRequest()
	req.ExpectedProjectTargets = m.firstRun.plan.Projects
	receipt := firstRunTestReceipt(req)
	running := receipt
	running.Result, running.Phase = nil, freshRestoreExtracting
	s.polls = []freshRestoreJobStatus{running, receipt}
	m, cmd = firstRunTestKey(m, "enter")
	m, cmd = firstRunTestApply(t, m, cmd)
	if m.screen != firstRunProgressScreen || len(s.starts) != 1 || !s.starts[0].OverwriteProjects || !s.starts[0].SavePassword ||
		!reflect.DeepEqual(s.starts[0].ExpectedProjectTargets, req.ExpectedProjectTargets) {
		t.Fatalf("submission changed the reviewed request: %+v", s.starts)
	}
	m, cmd = firstRunTestApply(t, m, cmd)
	firstRunTestText(t, m, "45%", "Extract snapshot payload", "keeps running")
	m, _ = firstRunTestApply(t, m, cmd)
	if m.screen != firstRunReceiptScreen || m.firstRun.form.passwordInput.Value() != "" {
		t.Fatal("receipt did not clear the typed password")
	}
	firstRunTestText(t, m, "Workspace restored", "4 restored (stopped, ready to resume)", "1 restored to disk", "Paused (single-writer protection)")
	s.FirstRun.State, s.FirstRun.ReceiptUnseen = firstRunRestored, true
	m, cmd = firstRunTestClick(t, m, "first-run-action:enter")
	m, cmd = firstRunTestApply(t, m, cmd)
	if m.screen != "sessions" || s.FirstRun.ReceiptUnseen {
		t.Fatal("opening the workspace did not acknowledge the receipt")
	}
	if _, ok := firstRunTestReply(t, cmd).(appLoaded); !ok {
		t.Fatal("receipt did not load restored Sessions")
	}
}

type firstRunTestBackupController struct {
	*fakeBackupUIController
	reviews []backupWriterReview
}

func (f *firstRunTestBackupController) RunNow(ctx context.Context, review *backupWriterReview) (backupRunResult, error) {
	f.reviews = append(f.reviews, *review)
	return f.fakeBackupUIController.RunNow(ctx, review)
}

func TestAppFirstRunTakeoverReviewAndReconnect(t *testing.T) {
	for _, saved := range []bool{false, true} {
		t.Run(fmt.Sprint(saved), func(t *testing.T) {
			s := newFirstRunTestService()
			s.FirstRun.State, s.FirstRun.ReceiptUnseen = firstRunRestored, true
			s.FreshJob = firstRunTestReceipt(freshRestoreRequest{Repository: firstRunFixtureRepo, SnapshotID: restoreFixtureSnapshot, SavePassword: saved})
			s.FreshJob.Result.HasSavedCredentials = !saved
			ctrl := &firstRunTestBackupController{fakeBackupUIController: &fakeBackupUIController{
				overview:  backupOverview{Config: &backupConfig{Repository: firstRunFixtureRepo}, HasManagedRepoKey: saved},
				snapshots: s.Snapshots[1:], runRes: backupRunResult{SnapshotID: restoreFixtureSnapshot},
			}}
			m, cmd := firstRunTestOpening(t, s)
			m.firstRun.backup = ctrl
			m, cmd = firstRunTestApply(t, m, cmd)
			m, _ = firstRunTestApply(t, m, cmd)
			if m.screen != firstRunReceiptScreen || s.Calls[1] != "fresh restore status" {
				t.Fatal("reconnected popup did not read the receipt directly")
			}
			m, cmd = firstRunTestKey(m, "b")
			if !saved {
				firstRunTestText(t, m, "Save password or configure in Settings")
				if cmd != nil || m.screen != firstRunReceiptScreen || ctrl.listCalls != 0 {
					t.Fatal("encrypted snapshot credentials incorrectly enabled repository takeover")
				}
				return
			}
			m, _ = firstRunTestApply(t, m, cmd)
			if m.screen != firstRunTakeoverScreen {
				t.Fatal("takeover review unavailable with a saved repository password")
			}
			firstRunTestText(t, m, restoreFixtureSnapshot, "Stop backups on the old workspace before continuing.", "Schedule stays Manual")
			changed := firstRunTestSnapshot(restoreFixturePreSnapshot, 7)
			ctrl.runErr = &backupWriterReviewRequired{review: backupWriterReview{Repository: firstRunFixtureRepo, Latest: changed}}
			m, cmd = firstRunTestKey(m, "y")
			m, _ = firstRunTestApply(t, m, cmd)
			if m.screen != firstRunTakeoverScreen || ctrl.runCalls != 1 {
				t.Fatal("latest snapshot change bypassed re-confirmation")
			}
			firstRunTestText(t, m, restoreFixturePreSnapshot, "Latest backup changed. Review it again.")
			ctrl.runErr = nil
			m, cmd = firstRunTestClick(t, m, "first-run-action:y")
			m, _ = firstRunTestApply(t, m, cmd)
			if m.screen != firstRunReceiptScreen || !m.firstRun.authorized || len(ctrl.reviews) != 2 ||
				ctrl.reviews[0].Latest.ID != restoreFixtureSnapshot || ctrl.reviews[1].Latest.ID != changed.ID {
				t.Fatalf("reviewed writer transitions %+v", ctrl.reviews)
			}
			firstRunTestText(t, m, "Backup writes Authorized", "Open workspace")
		})
	}
}

func TestAppFirstRunShowsIsolatedBackupDestination(t *testing.T) {
	const destination = "s3:https://fixture.local/bucket/isolated-destination"
	s := newFirstRunTestService()
	s.FirstRun.State, s.FirstRun.ReceiptUnseen = firstRunRestored, true
	s.FreshJob = firstRunTestReceipt(freshRestoreRequest{Repository: firstRunFixtureRepo, SnapshotID: restoreFixtureSnapshot, SavePassword: true})
	s.FreshJob.Result.BackupRepository = destination
	ctrl := &firstRunTestBackupController{fakeBackupUIController: &fakeBackupUIController{
		overview: backupOverview{Config: &backupConfig{Repository: destination}, HasManagedRepoKey: true},
		runRes:   backupRunResult{SnapshotID: restoreFixturePreSnapshot},
	}}
	m, cmd := firstRunTestOpening(t, s)
	m.firstRun.backup = ctrl
	m, cmd = firstRunTestApply(t, m, cmd)
	m, _ = firstRunTestApply(t, m, cmd)
	firstRunTestText(t, m, "Workspace restored", "First backup pending", "Start first backup")
	m, cmd = firstRunTestKey(m, "b")
	m, _ = firstRunTestApply(t, m, cmd)
	firstRunTestText(t, m, "First backup for this workspace", destination, "Start first backup")
	if frame := ansi.Strip(m.View().Content); strings.Contains(frame, "Stop backups on the old workspace") || strings.Contains(frame, "wraps-across-terminal-lines") {
		t.Fatalf("isolated destination review showed shared-repository details:\n%s", frame)
	}
	m, cmd = firstRunTestKey(m, "y")
	m, _ = firstRunTestApply(t, m, cmd)
	if len(ctrl.reviews) != 1 || ctrl.reviews[0].Repository != destination || m.screen != firstRunReceiptScreen {
		t.Fatalf("first backup did not use the destination: %+v, screen %s", ctrl.reviews, m.screen)
	}
}

func TestAppFirstRunResumesFirstBackupFromRestoreReceipt(t *testing.T) {
	const destination = "s3:https://fixture.local/bucket/isolated-destination"
	const operation = "0123456789abcdef0123456789abcdef"
	s := newFirstRunTestService()
	s.FirstRun.State, s.FirstRun.ReceiptUnseen = firstRunRestored, true
	s.FreshJob = firstRunTestReceipt(freshRestoreRequest{Repository: firstRunFixtureRepo, SnapshotID: restoreFixtureSnapshot, SavePassword: true})
	s.FreshJob.Result.BackupRepository = destination
	ctrl := &fakeBackupUIController{
		overview: backupOverview{
			Config: &backupConfig{Repository: destination}, HasManagedRepoKey: true,
			ActiveBackup: &workspaceBackupJob{OperationID: operation, Repository: destination, Phase: "running", AwaitingCredentials: true},
		},
		runRes: backupRunResult{SnapshotID: restoreFixturePreSnapshot},
	}
	m, cmd := firstRunTestOpening(t, s)
	m.firstRun.backup = ctrl
	m, cmd = firstRunTestApply(t, m, cmd)
	m, _ = firstRunTestApply(t, m, cmd)
	firstRunTestText(t, m, "Workspace restored", "Backup needs credentials", "Open workspace", "Resume backup")
	m, cmd = firstRunTestKey(m, "b")
	firstRunTestText(t, m, "Workspace restored", "Open workspace")
	m, _ = firstRunTestApply(t, m, cmd)
	if len(ctrl.resumeBackupIDs) != 1 || ctrl.resumeBackupIDs[0] != operation || ctrl.runCalls != 0 ||
		m.screen != firstRunReceiptScreen || !m.firstRun.authorized {
		t.Fatalf("restored receipt lost the first backup operation: %v, screen %s", ctrl.resumeBackupIDs, m.screen)
	}
}

func TestAppFirstRunOpensRestoredWorkspaceAfterBackupLock(t *testing.T) {
	s := newFirstRunTestService()
	s.FirstRun.State, s.FirstRun.ReceiptUnseen = firstRunRestored, true
	s.FreshJob = firstRunTestReceipt(freshRestoreRequest{Repository: firstRunFixtureRepo, SnapshotID: restoreFixtureSnapshot, SavePassword: true})
	ctrl := &fakeBackupUIController{
		overview:     backupOverview{Config: &backupConfig{Repository: firstRunFixtureRepo}, HasManagedRepoKey: true},
		snapshotsErr: backupResticError{operation: "snapshots", code: 11},
	}
	m, cmd := firstRunTestOpening(t, s)
	m.firstRun.backup = ctrl
	m, cmd = firstRunTestApply(t, m, cmd)
	m, _ = firstRunTestApply(t, m, cmd)
	m, cmd = firstRunTestKey(m, "b")
	m, _ = firstRunTestApply(t, m, cmd)
	firstRunTestText(t, m, "Workspace restored", "restic repository is locked (exit 11)", "Open workspace")
	m, cmd = firstRunTestKey(m, "enter")
	m, _ = firstRunTestApply(t, m, cmd)
	if m.screen != "sessions" || s.FirstRun.ReceiptUnseen || ctrl.runCalls != 0 {
		t.Fatal("repository lock kept the restored workspace closed")
	}
}

func TestAppFirstRunRestoresSelectedWorkspaceHistoryRepository(t *testing.T) {
	seed, err := scopedS3Repository("s3:https://fixture.local/bucket", restoreFixtureWorkspace)
	if err != nil {
		t.Fatal(err)
	}
	target, _, err := parseWorkspaceS3(seed)
	if err != nil {
		t.Fatal(err)
	}
	target.instanceID = strings.Repeat("e", 32)
	source := target.repository()
	s := newFirstRunTestService()
	snapshot := s.Snapshots[0]
	snapshot.Repository = source
	s.Snapshots = []backupSnapshot{snapshot}
	m, _ := firstRunTestOpening(t, s)
	m, _ = m.enterFirstRunRepo()
	m.firstRun.form.repoInput.SetValue(seed)
	m.firstRun.form.passwordInput.SetValue(firstRunFixtureSecret)
	m, cmd := m.connectFirstRunRepo()
	m, cmd = firstRunTestApply(t, m, cmd)
	m, _ = firstRunTestApply(t, m, cmd)
	if len(s.lists) != 1 || !s.lists[0].WorkspaceHistory || s.lists[0].Repository != seed {
		t.Fatalf("did not request workspace history from entry repository: %+v", s.lists)
	}
	if len(s.previews) != 1 || s.previews[0].Repository != source || s.previews[0].SnapshotID != snapshot.ID {
		t.Fatalf("preview used the wrong source: %+v", s.previews)
	}
	m, cmd = m.startFirstRunRestore()
	_ = firstRunTestReply(t, cmd)
	if len(s.starts) != 1 || s.starts[0].Repository != source || s.starts[0].SnapshotID != snapshot.ID {
		t.Fatalf("restore used the wrong source: %+v", s.starts)
	}
}

func TestAppFirstRunFailureAndResumableProgress(t *testing.T) {
	s := newFirstRunTestService()
	s.FirstRun.RestoreRunning = true
	withFile := freshRestoreRequest{Repository: firstRunFixtureRepo, PasswordFile: "/fixtures/password", SnapshotID: restoreFixtureSnapshot, HarborOnly: true}
	s.FreshJob = freshRestoreJobStatus{Phase: freshRestoreSwitching, Request: &withFile}
	m, cmd := firstRunTestOpening(t, s)
	m, _ = firstRunTestApply(t, m, cmd)
	if m.screen != firstRunProgressScreen {
		t.Fatal("running job did not reopen progress")
	}
	firstRunTestText(t, m, "90%", "Keep existing project files")
	m, cmd = firstRunTestKey(m, "ctrl+c")
	if _, ok := firstRunTestReply(t, cmd).(tea.QuitMsg); !ok || s.FreshJob.Phase != freshRestoreSwitching {
		t.Fatal("closing progress cancelled the worker")
	}
	m, cmd = firstRunTestOpening(t, s)
	s.FirstRun.RestoreRunning = false
	s.FreshJob.Phase, s.FreshJob.Error = freshRestoreFailed, "Project targets changed after preview."
	m, _ = firstRunTestApply(t, m, cmd)
	firstRunTestText(t, m, "Restore failed", "Project targets changed after preview.", "Workspace is clean and ready to retry.")
	m, cmd = firstRunTestKey(m, "r")
	m, cmd = firstRunTestApply(t, m, cmd)
	m, cmd = firstRunTestApply(t, m, cmd)
	m, _ = firstRunTestApply(t, m, cmd)
	if m.screen != firstRunSnapshotScreen || m.firstRun.plan == nil || !s.previews[len(s.previews)-1].HarborOnly ||
		s.lists[0].PasswordFile != withFile.PasswordFile {
		t.Fatal("retry did not obtain a fresh review with the saved password file")
	}
	m, _ = firstRunTestKey(m, "esc")
	s.listErr = errors.New("restic rejected the repository password")
	m, cmd = firstRunTestKey(m, "ctrl+s")
	m, _ = firstRunTestApply(t, m, cmd)
	firstRunTestText(t, m, "restic rejected the repository password")
	s.listErr, s.Snapshots = nil, nil
	m, cmd = firstRunTestKey(m, "ctrl+s")
	m, _ = firstRunTestApply(t, m, cmd)
	firstRunTestText(t, m, "No completed Harbor snapshots")
}

func TestAppFirstRunRenderedFrames(t *testing.T) {
	snap := firstRunTestSnapshot(restoreFixtureSnapshot, 6)
	req := freshRestoreRequest{Repository: firstRunFixtureRepo, SnapshotID: snap.ID, OverwriteProjects: true}
	receipt := firstRunTestReceipt(req)
	receipt.Result.Projects = append(receipt.Result.Projects, restoreProjectPlan{TargetPath: "/kept", ExistingNonEmpty: true})
	for i := range 55 {
		receipt.Result.ManualSteps = append(receipt.Result.ManualSteps, fmt.Sprintf("Reattach client environment %d before resuming sessions on this machine.", i))
	}
	for _, size := range [][2]int{{160, 45}, {100, 30}, {80, 24}, {60, 24}, {45, 15}} {
		for _, mode := range []struct {
			name           string
			noColor, ascii bool
		}{{"color", false, false}, {"no-color", true, false}, {"ascii", false, true}, {"plain-ascii", true, true}} {
			t.Run(fmt.Sprintf("%dx%d/%s", size[0], size[1], mode.name), func(t *testing.T) {
				setTestColorProfile(t, mode.noColor, mode.ascii)
				s := newFirstRunTestService()
				m := newHarborPopupModel(s, false)
				defer m.cancelRefresh()
				m.width, m.height = size[0], size[1]
				ready := firstRunFixturePreview(req)
				m.firstRun = &firstRunUIState{
					status: s.FirstRun, welcome: 1, form: newBackupInitForm(), snapshots: []backupSnapshot{snap},
					base: &ready, plan: &ready, strategy: firstRunOverwrite,
					job: receipt, writer: &backupWriterReview{Repository: firstRunFixtureRepo, Latest: snap},
				}
				m.firstRun.form.passwordInput.SetValue(firstRunFixtureSecret)
				for _, screen := range []string{firstRunWelcomeScreen, firstRunRepoScreen, firstRunSnapshotScreen, firstRunProgressScreen, firstRunReceiptScreen, firstRunTakeoverScreen} {
					m.screen, m.scroll = screen, 0
					m.firstRun.job.Phase = freshRestoreCommitted
					if screen == firstRunProgressScreen {
						m.firstRun.job.Phase = freshRestoreRestoringProjects
					}
					p := m.renderedPage()
					view := p.view()
					assertExtViewBoundsAndASCII(t, view, m.width, m.height, mode.ascii, screen)
					if mode.noColor && view != ansi.Strip(view) {
						t.Fatalf("NO_COLOR escape on %s", screen)
					}
					if strings.Contains(view, firstRunFixtureSecret) {
						t.Fatalf("password visible on %s", screen)
					}
					if (p.wheel.rightX > 0) != (m.width >= 90 && screen != firstRunProgressScreen) {
						t.Fatalf("columns %s at width %d", screen, m.width)
					}
					top := 2
					if screen == firstRunWelcomeScreen {
						top = 1
					} else if screen == firstRunSnapshotScreen && size[0] < 90 {
						top = 8
					}
					if p.PinnedTop != top {
						t.Fatalf("wrong pinned header count %d on %s", p.PinnedTop, screen)
					}
					if rows := len(m.firstRunFooter().shortcutBar().Lines); rows > 2 {
						t.Fatalf("footer rows %d on %s", rows, screen)
					}
					if screen == firstRunReceiptScreen {
						if p.MaxScroll == 0 {
							t.Fatal("long receipt has no scroll rail")
						}
						m.scroll = p.MaxScroll
						firstRunTestText(t, m, "Reattach client environment 54", "Open workspace")
					}
					if screen == firstRunTakeoverScreen && m.width < 90 {
						m.scroll = p.MaxScroll
						frame := strings.Join(strings.Fields(ansi.Strip(m.View().Content)), "")
						if !strings.Contains(frame, firstRunFixtureRepo) || !strings.Contains(frame, restoreFixtureSnapshot) {
							t.Fatalf("repository or full latest ID lost when wrapped: %s", frame)
						}
					}
				}
				m.screen, m.scroll = firstRunSnapshotScreen, 0
				for _, focus := range []int{firstRunSnapshotFocus, firstRunModeFocus, firstRunConfirmFocus} {
					m.firstRun.snapshotFocus = focus
					m.revealFirstRunFocus()
					p := m.firstRunPage()
					cursors := 0
					for _, line := range p.Lines {
						left, _, _ := strings.Cut(ansi.Strip(line), "│")
						if strings.HasPrefix(left, "> ") {
							cursors++
						}
					}
					if cursors != 1 || !strings.Contains(ansi.Strip(p.view()), snap.ShortID+chromeText(" ✓")) {
						t.Fatalf("focus %d lost its single cursor or selected snapshot:\n%s", focus, p.view())
					}
					for _, hit := range p.Hits {
						if p.wheel.rightX > 0 && hit.Y >= p.PinnedTop && hit.Y < p.PinnedTop+p.wheel.body.H && hit.X >= p.wheel.rightX {
							t.Fatalf("read-only summary has a mouse target: %+v", hit)
						}
					}
				}
				m.firstRun.snapshotFocus = firstRunSnapshotFocus
				empty := ready
				empty.Projects = nil
				m.firstRun.base, m.firstRun.plan = &empty, &empty
				m.scroll = m.firstRunPage().MaxScroll
				firstRunTestText(t, m, "No project directories in this snapshot")
			})
		}
	}
}

func TestAppFirstRunEmptyJobAndUnpublishedReceipt(t *testing.T) {
	for _, state := range []string{firstRunFresh, firstRunPending} {
		t.Run(state, func(t *testing.T) {
			s := newFirstRunTestService()
			m, _ := firstRunTestOpening(t, s)
			s.FreshJob = freshRestoreJobStatus{JobID: restoreFixtureWorkspace, Phase: freshRestoreChecking}
			m, cmd := firstRunTestKey(m, "enter")
			m, cmd = firstRunTestApply(t, m, cmd)
			if m.screen != firstRunProgressScreen {
				t.Fatalf("busy fresh completion did not check the running restore: %s", m.screen)
			}
			s.FreshJob = freshRestoreJobStatus{}
			s.FirstRun.State, s.FirstRun.ShowWelcome = state, state == firstRunPending
			m, _ = firstRunTestApply(t, m, cmd)
			want := firstRunWelcomeScreen
			if state == firstRunFresh {
				want = "sessions"
			}
			if m.screen != want {
				t.Fatalf("empty job with %s: got %s, want %s", state, m.screen, want)
			}
		})
	}
	s := newFirstRunTestService()
	s.FirstRun.RestoreRunning = true
	m, _ := firstRunTestOpening(t, s)
	job := firstRunTestReceipt(freshRestoreRequest{Repository: firstRunFixtureRepo, SnapshotID: restoreFixtureSnapshot})
	m, _ = firstRunTestUpdate(m, firstRunJobMsg{job: job, err: errors.New("receipt could not be published")})
	if m.screen != firstRunProgressScreen || m.firstRun.message == "" {
		t.Fatalf("opened receipt despite publication error: %s", m.screen)
	}
}

func TestAppFirstRunProjectListAndFormLayout(t *testing.T) {
	s := newFirstRunTestService()
	m, _ := firstRunTestOpening(t, s)
	m.width, m.height = 60, 24
	welcome := strings.Split(ansi.Strip(m.View().Content), "\n")
	for i, line := range welcome {
		if strings.Contains(line, "Restore from backup") {
			if strings.TrimSpace(welcome[i-1]) != "" || !strings.HasPrefix(welcome[i+1], "     Bring back") ||
				!strings.HasPrefix(welcome[i+2], "     ") {
				t.Fatal("welcome descriptions lost spacing or continuation indent")
			}
			break
		}
	}
	m, _ = firstRunTestKey(m, "2")
	m, _ = firstRunTestKey(m, "enter")
	m.width, m.height = 100, 30
	row := func(label string) int {
		for i, line := range strings.Split(ansi.Strip(m.View().Content), "\n") {
			if strings.Contains(line, label) {
				return i
			}
		}
		t.Fatalf("missing %s", label)
		return -1
	}
	repoRow := row("Repository URI")
	m.firstRun.form.repoInput.SetValue(firstRunFixtureRepo)
	m.firstRun.form.passwordInput.SetValue(firstRunFixtureSecret)
	m, _ = firstRunTestKey(m, "ctrl+s")
	if row("Repository URI") != repoRow || row("Connecting to repository") <= row("Save password (repo.key)") {
		t.Fatal("connecting moved the form or placed the spinner above its controls")
	}
	m, _ = firstRunTestUpdate(m, firstRunSnapshotsMsg{gen: m.firstRun.generation, err: errors.New("Repository unavailable")})
	if row("Repository unavailable") <= row("Save password (repo.key)") {
		t.Fatal("repository error rendered above the save control")
	}

	req := freshRestoreRequest{Repository: firstRunFixtureRepo, SnapshotID: restoreFixtureSnapshot, OverwriteProjects: true}
	preview := firstRunFixturePreview(req)
	for i := range 20 {
		preview.Projects = append(preview.Projects, restoreProjectPlan{TargetPath: fmt.Sprintf("/other/project-%02d", i), WillWrite: true})
	}
	m.screen, m.scroll = firstRunSnapshotScreen, 0
	m.firstRun.base, m.firstRun.plan, m.firstRun.strategy = &preview, &preview, firstRunOverwrite
	m.firstRun.snapshots = []backupSnapshot{firstRunTestSnapshot(restoreFixtureSnapshot, 6)}
	firstRunTestText(t, m, "Enabled in snapshot (encrypted)")
	for _, width := range []int{100, 60} {
		m.width, m.scroll = width, 0
		m.scroll = m.firstRunPage().MaxScroll
		firstRunTestText(t, m, "/other/project-19")
	}

	m.screen, m.width, m.scroll = firstRunReceiptScreen, 100, 0
	m.firstRun.job = firstRunTestReceipt(req)
	r := m.firstRun.job.Result
	r.Projects, r.ManualSteps, r.Warnings = nil, nil, nil
	if m.firstRunPage().wheel.rightX != 0 {
		t.Fatal("empty receipt rendered an empty right column")
	}
}

func TestAppFirstRunRemoteCompletionCopy(t *testing.T) {
	for _, skipped := range []bool{false, true} {
		m := newHarborModel(&fakeApplicationService{})
		defer m.cancelRefresh()
		m.width, m.height = 100, 30
		m.screen = "remote-add-progress"
		m.remote.wizard.setupDone, m.remote.wizard.setupSkippedCLIs = true, skipped
		m.remote.wizard.machineName = "cnb"
		firstRunTestText(t, m, `Select "cnb" in Herdr's machine sidebar. On first open, Harbor lets you start fresh or restore from a backup.`)
	}
}

func TestAppFirstRunSnapshotCursorAndSelection(t *testing.T) {
	setTestColorProfile(t, false, false)
	s := newFirstRunTestService()
	m, _ := firstRunTestOpening(t, s)
	m.screen, m.width, m.height = firstRunSnapshotScreen, 100, 30
	w := m.firstRun
	w.form.repoInput.SetValue(firstRunFixtureRepo)
	w.snapshots = []backupSnapshot{firstRunTestSnapshot(restoreFixtureSnapshot, 6), firstRunTestSnapshot(restoreFixturePreSnapshot, 5)}
	preview := firstRunFixturePreview(freshRestoreRequest{SnapshotID: restoreFixtureSnapshot})
	w.base, w.plan = &preview, &preview
	m, cmd := firstRunTestKey(m, "j")
	if cmd != nil || m.firstRun.cursor != 1 || m.firstRun.selected != 0 || m.firstRun.plan != &preview {
		t.Fatal("keyboard browsing changed the applied snapshot or its preview")
	}
	firstRunTestText(t, m, "↵ Select snapshot", "^S Restore workspace")
	p := m.renderedPage()
	old, _ := findPageHit(p, "first-run-snapshot:0")
	cursor, _ := findPageHit(p, "first-run-snapshot:1")
	m, _ = firstRunTestUpdate(m, tea.MouseMotionMsg{X: old.X, Y: old.Y})
	p = m.renderedPage()
	for _, row := range []struct {
		hit                  uiRect
		prefix, role, suffix string
	}{
		{old, "  ", "section", w.snapshots[0].ShortID + " ✓"},
		{cursor, "> ", "brand", w.snapshots[1].ShortID},
	} {
		line, _, _ := strings.Cut(p.Lines[row.hit.Y], "│")
		plain := strings.TrimRight(ansi.Strip(line), " ")
		if !strings.HasPrefix(plain, row.prefix) || !strings.HasSuffix(plain, row.suffix) ||
			!strings.Contains(line, terminalColorSequence(harborPalette[row.role], false)) {
			t.Fatalf("snapshot row %q lacks expected marker or %s color", line, row.role)
		}
	}
	if !strings.Contains(p.Lines[old.Y], terminalColorSequence(harborPalette["selBg"], true)) {
		t.Fatal("hover did not highlight the selected snapshot")
	}

	direct, cmd := firstRunTestKey(m, "ctrl+s")
	if direct.screen != firstRunProgressScreen {
		t.Fatal("Ctrl+S did not start restore while browsing")
	}
	_ = firstRunTestReply(t, cmd)
	if len(s.starts) != 1 || s.starts[0].SnapshotID != restoreFixtureSnapshot {
		t.Fatal("Ctrl+S did not use the applied snapshot")
	}

	m, _ = firstRunTestUpdate(m, tea.KeyPressMsg{Code: tea.KeyTab})
	m, _ = firstRunTestUpdate(m, tea.KeyPressMsg{Code: tea.KeyTab})
	if m.firstRun.cursor != 0 || m.firstRun.snapshotFocus != firstRunSnapshotFocus {
		t.Fatal("Tab did not return to the applied snapshot")
	}
	m, cmd = firstRunTestClick(t, m, "first-run-snapshot:1")
	if cmd != nil || !m.firstRun.browsingSnapshot() {
		t.Fatal("first click should only focus the unselected row")
	}
	m, cmd = firstRunTestClick(t, m, "first-run-snapshot:1")
	m, _ = firstRunTestApply(t, m, cmd)
	if m.firstRun.selected != 1 || m.firstRun.plan.SnapshotID != restoreFixturePreSnapshot {
		t.Fatal("second click did not apply and preview the snapshot")
	}
	m, cmd = firstRunTestClick(t, m, "first-run-snapshot:1")
	if cmd != nil || m.screen != firstRunSnapshotScreen {
		t.Fatal("clicking the applied snapshot began a restore")
	}
}

func TestAppFirstRunUnsavedExitModal(t *testing.T) {
	for _, screen := range []string{firstRunRepoScreen, firstRunSnapshotScreen} {
		for _, target := range []string{winBackID, winCloseID} {
			t.Run(screen+"/"+target, func(t *testing.T) {
				m, _ := firstRunTestOpening(t, newFirstRunTestService())
				m, _ = m.enterFirstRunRepo()
				w := m.firstRun
				w.form.passwordInput.SetValue(firstRunFixtureSecret)
				w.form.focusField(initFieldPassword)
				if screen == firstRunSnapshotScreen {
					m.screen = screen
					w.snapshots = []backupSnapshot{firstRunTestSnapshot(restoreFixtureSnapshot, 6)}
					preview := firstRunFixturePreview(freshRestoreRequest{SnapshotID: restoreFixtureSnapshot})
					w.base, w.plan = &preview, &preview
					w.strategy, w.confirmOverwrite, w.snapshotFocus = firstRunOverwrite, true, firstRunConfirmFocus
				}
				base := m.renderedPage()
				m, _ = firstRunTestClick(t, m, target)
				firstRunTestText(t, m, "Unsaved changes", "> [ Keep editing ]")
				for _, id := range []string{winBackID, winCloseID} {
					hit, _ := findPageHit(base, id)
					m, _ = firstRunTestUpdate(m, tea.MouseMotionMsg{X: hit.X, Y: hit.Y})
					m, _ = firstRunTestUpdate(m, tea.MouseClickMsg{X: hit.X, Y: hit.Y, Button: tea.MouseLeft})
					if m.firstRun.exitConfirm != target || m.rowHover != "" {
						t.Fatal("underlying window control received hover or click")
					}
				}
				m, _ = firstRunTestUpdate(m, tea.PasteMsg{Content: "blocked"})
				m, _ = firstRunTestKey(m, "ctrl+s")
				m, _ = firstRunTestKey(m, "enter")
				if m.screen != screen || m.firstRun.exitConfirm != "" || m.firstRun.snapshotFocus != w.snapshotFocus ||
					m.firstRun.form.focus != w.form.focus || m.firstRun.form.passwordInput.Value() != firstRunFixtureSecret ||
					m.firstRun.strategy != w.strategy || m.firstRun.confirmOverwrite != w.confirmOverwrite {
					t.Fatal("safe dismissal lost setup input or focus")
				}
				key := "esc"
				if target == winCloseID {
					key = "ctrl+c"
				}
				m, _ = firstRunTestKey(m, key)
				m, _ = firstRunTestKey(m, "right")
				m, cmd := firstRunTestKey(m, "enter")
				switch {
				case target == winCloseID:
					if !isQuitCmd(cmd) || m.firstRun.form.passwordInput.Value() != "" {
						t.Fatal("confirmed exit did not clear the password and close")
					}
				case screen == firstRunRepoScreen:
					if m.screen != firstRunWelcomeScreen || m.firstRun.form.passwordInput.Value() != "" {
						t.Fatal("confirmed back did not discard repository inputs")
					}
				default:
					if m.screen != firstRunRepoScreen || m.firstRun.strategy != firstRunKeep || m.firstRun.confirmOverwrite {
						t.Fatal("confirmed back did not discard project settings")
					}
				}
			})
		}
	}
}
