package main

import (
	"context"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

type fakeBackupUIController struct {
	mu sync.Mutex

	overview    backupOverview
	overviewErr error

	snapshots    []backupSnapshot
	snapshotsErr error

	initErr error
	initCfg *backupConfig

	saveErr error

	runRes backupRunResult
	runErr error

	previewRes        restoreResult
	previewErr        error
	replacePreviewRes restoreResult
	replacePreviewErr error

	rollbackRes       restoreResult
	rollbackErr       error
	rollbackStatus    *freshRestoreJobStatus
	resumedRollbackID string
	resumedPassword   string

	overviewCalls   int
	listCalls       int
	initReqs        []backupInitRequest
	savedConfigs    []backupConfig
	runCalls        int
	resumeBackupIDs []string
	previewCalls    []struct {
		snapshotID        string
		overwriteProjects bool
	}
	rollbackCalls []struct {
		snapshotID        string
		overwriteProjects bool
		stopRunning       bool
	}
	replacePreviewCalls []struct {
		snapshotID, targetWorkspaceID      string
		restoreProjects, overwriteProjects bool
	}
	replaceRequests []backupReplaceRequest
	replaceJob      backupReplaceJob
	replaceJobErr   error
}

func (f *fakeBackupUIController) Overview(_ context.Context) (backupOverview, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.overviewCalls++
	return f.overview, f.overviewErr
}

func (f *fakeBackupUIController) Init(_ context.Context, req backupInitRequest) (backupConfig, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	reqCopy := req
	if req.PasswordFromStdin != nil {
		reqCopy.PasswordFromStdin = append([]byte(nil), req.PasswordFromStdin...)
	}
	f.initReqs = append(f.initReqs, reqCopy)
	if f.initErr != nil {
		return backupConfig{}, f.initErr
	}
	cfg := defaultBackupConfig()
	if f.initCfg != nil {
		cfg = *f.initCfg
	}
	cfg.Repository = req.Repository
	cfg.PasswordFile = req.PasswordFile
	cfg.RcloneConfig = req.RcloneConfig
	cfg.IncludeCredentials = req.IncludeCredentials
	if req.IncludeProjects != nil {
		cfg.IncludeProjects = *req.IncludeProjects
	}
	if req.ScheduleMinutes > 0 {
		cfg.ScheduleMinutes = req.ScheduleMinutes
	}
	cfgCopy := cfg
	f.overview.Configured = true
	f.overview.Config = &cfgCopy
	f.overview.RepositoryReady = true
	return cfg, nil
}

func (f *fakeBackupUIController) SaveConfig(cfg backupConfig) (backupConfig, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.savedConfigs = append(f.savedConfigs, cfg)
	if f.saveErr != nil {
		return backupConfig{}, f.saveErr
	}
	cfgCopy := cfg
	f.overview.Configured = true
	f.overview.Config = &cfgCopy
	return cfg, nil
}

func (f *fakeBackupUIController) RunNow(_ context.Context, _ *backupWriterReview) (backupRunResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.runCalls++
	if f.runErr != nil {
		return backupRunResult{}, f.runErr
	}
	res := f.runRes
	if !res.Skipped && res.SnapshotID != "" {
		f.snapshots = append([]backupSnapshot{{
			ID:          res.SnapshotID,
			ShortID:     res.ShortID,
			Time:        res.CreatedAt,
			Hostname:    "devbox",
			WorkspaceID: "ws1234567890",
			Trigger:     backupTriggerManual,
			Complete:    true,
		}}, f.snapshots...)
		t := res.CreatedAt
		f.overview.Status.LastSuccessAt = &t
		f.overview.Status.LastState = "ok"
		f.overview.Status.LastSnapshotID = res.SnapshotID
	}
	return res, nil
}

func (f *fakeBackupUIController) BackupTask(_ context.Context, _ string) (workspaceBackupJob, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if job := f.overview.ActiveBackup; job != nil {
		return *job, nil
	}
	return workspaceBackupJob{Phase: "completed"}, nil
}

func (f *fakeBackupUIController) ResumeBackup(_ context.Context, id string) (backupRunResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resumeBackupIDs = append(f.resumeBackupIDs, id)
	return f.runRes, f.runErr
}

func (f *fakeBackupUIController) ListSnapshots(_ context.Context, _ backupListOptions) ([]backupSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.listCalls++
	if f.snapshotsErr != nil {
		return nil, f.snapshotsErr
	}
	return append([]backupSnapshot(nil), f.snapshots...), nil
}

func (f *fakeBackupUIController) PreviewRestore(_ context.Context, snapshotID string, overwriteProjects bool) (restoreResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.previewCalls = append(f.previewCalls, struct {
		snapshotID        string
		overwriteProjects bool
	}{snapshotID, overwriteProjects})
	if f.previewErr != nil {
		return restoreResult{}, f.previewErr
	}
	res := f.previewRes
	res.DryRun = true
	res.SnapshotID = snapshotID
	res.Projects = append([]restoreProjectPlan(nil), res.Projects...)
	for i := range res.Projects {
		res.Projects[i].WillWrite = overwriteProjects
	}
	return res, nil
}

func (f *fakeBackupUIController) ExecuteRollback(_ context.Context, review restoreResult, overwriteProjects, stopRunning bool) (freshRestoreJobStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rollbackCalls = append(f.rollbackCalls, struct {
		snapshotID        string
		overwriteProjects bool
		stopRunning       bool
	}{review.SnapshotID, overwriteProjects, stopRunning})
	if f.rollbackErr != nil {
		return freshRestoreJobStatus{}, f.rollbackErr
	}
	if f.rollbackStatus != nil {
		return *f.rollbackStatus, nil
	}
	res := f.rollbackRes
	if res.SnapshotID == "" {
		res.SnapshotID = review.SnapshotID
	}
	return freshRestoreJobStatus{Mode: restoreRollback, Phase: freshRestoreCommitted, Result: &res}, nil
}

func (f *fakeBackupUIController) RollbackTask(_ context.Context, _ string) (freshRestoreJobStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.rollbackStatus != nil {
		return *f.rollbackStatus, nil
	}
	return freshRestoreJobStatus{}, errRestoreOperationNotFound
}

func (f *fakeBackupUIController) ResumeRollback(_ context.Context, id string, password []byte) (freshRestoreJobStatus, error) {
	f.mu.Lock()
	f.resumedRollbackID, f.resumedPassword = id, string(password)
	f.mu.Unlock()
	return f.RollbackTask(context.Background(), id)
}

func (f *fakeBackupUIController) PreviewReplace(_ context.Context, snapshotID, targetWorkspaceID string, restoreProjects, overwriteProjects bool) (restoreResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.replacePreviewCalls = append(f.replacePreviewCalls, struct {
		snapshotID, targetWorkspaceID      string
		restoreProjects, overwriteProjects bool
	}{snapshotID, targetWorkspaceID, restoreProjects, overwriteProjects})
	if f.replacePreviewErr != nil {
		return restoreResult{}, f.replacePreviewErr
	}
	res := f.replacePreviewRes
	res.DryRun, res.SnapshotID, res.TargetWorkspaceID = true, snapshotID, targetWorkspaceID
	for i := range res.Projects {
		res.Projects[i].WillWrite = restoreProjects || overwriteProjects
		if restoreProjects {
			res.Projects[i].TargetPath = res.Projects[i].SourcePath + ".restored-" + shortBackupID("", snapshotID)
		} else {
			res.Projects[i].TargetPath = res.Projects[i].SourcePath
		}
		if overwriteProjects {
			res.Projects[i].ExistingNonEmpty = true
		}
	}
	return res, nil
}

func (f *fakeBackupUIController) StartReplace(_ context.Context, request backupReplaceRequest) (backupReplaceJob, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	request.ExpectedStopSessionIDs = append([]string{}, request.ExpectedStopSessionIDs...)
	f.replaceRequests = append(f.replaceRequests, request)
	if f.replaceJobErr != nil {
		return backupReplaceJob{}, f.replaceJobErr
	}
	job := f.replaceJob
	if job.Request.JobID == "" {
		job.Request = request
		job.Request.JobID = "fixture-replace-job"
	}
	if job.Status == "" {
		job.Status = backupReplaceJobSucceeded
		job.Result = &restoreResult{SnapshotID: request.SnapshotID, TargetWorkspaceID: request.TargetWorkspaceID,
			OldStateArchive: "/tmp/harbor/backup/replace-archives/test"}
	}
	return job, nil
}

func (f *fakeBackupUIController) ReplaceJob(_ context.Context, jobID string) (backupReplaceJob, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.replaceJobErr != nil {
		return backupReplaceJob{}, f.replaceJobErr
	}
	job := f.replaceJob
	job.Request.JobID = jobID
	return job, nil
}

func settleSettings(m settingsModel, cmd tea.Cmd) settingsModel {
	queue := []tea.Cmd{}
	if cmd != nil {
		queue = append(queue, cmd)
	}
	for steps := 0; len(queue) > 0 && steps < 32; steps++ {
		c := queue[0]
		queue = queue[1:]
		msg := c()
		if msg == nil {
			continue
		}
		if batch, ok := msg.(tea.BatchMsg); ok {
			for _, sub := range batch {
				if sub != nil {
					queue = append(queue, sub)
				}
			}
			continue
		}
		next, nextCmd := m.Update(msg)
		m = next.(settingsModel)
		if nextCmd != nil {
			queue = append(queue, nextCmd)
		}
	}
	return m
}

func configuredFakeBackupController() *fakeBackupUIController {
	lastOK := time.Date(2026, 12, 2, 14, 20, 0, 0, time.Local)
	cfg := defaultBackupConfig()
	cfg.Repository = "rclone:onedrive:agent-harbor"
	cfg.ScheduleMinutes = 15
	cfg.WriteAuthorized = true
	return &fakeBackupUIController{
		overview: backupOverview{
			Configured:        true,
			BridgeHome:        "/tmp/harbor",
			WorkspaceID:       "ws9988776655",
			Config:            &cfg,
			HasManagedRepoKey: true,
			RepositoryReady:   true,
			Status: backupStatus{
				LastSuccessAt:  &lastOK,
				LastSnapshotID: "a1b2c3d4e5f60001",
				LastTrigger:    backupTriggerSchedule,
				LastState:      "ok",
			},
			Tools: []backupToolStatus{
				{Name: "restic", Available: true, Required: true, Version: "0.18.0"},
				{Name: "rclone", Available: true, Required: true, Version: "1.69.0"},
			},
		},
		snapshots: []backupSnapshot{
			{
				ID:          "a1b2c3d4e5f60001",
				ShortID:     "a1b2c3d4",
				Time:        lastOK,
				Hostname:    "macbook-pro",
				WorkspaceID: "ws9988776655",
				Trigger:     backupTriggerSchedule,
				Complete:    true,
			},
			{
				ID:          "b2c3d4e5f6000002",
				ShortID:     "b2c3d4e5",
				Time:        lastOK.Add(-45 * time.Minute),
				Hostname:    "macbook-pro",
				WorkspaceID: "ws9988776655",
				Trigger:     backupTriggerPreUpdate,
				Complete:    true,
			},
		},
		runRes: backupRunResult{
			SnapshotID: "c3d4e5f600000003",
			ShortID:    "c3d4e5f6",
			Trigger:    backupTriggerManual,
			CreatedAt:  lastOK.Add(5 * time.Minute),
			FilesTotal: 42,
			BytesAdded: 128000,
		},
		previewRes: restoreResult{
			Mode:             "rollback",
			ReboundProfiles:  2,
			RestoredSessions: 5,
			Projects: []restoreProjectPlan{
				{
					ID:               "proj-1",
					SourcePath:       "/Users/dev/workspace/app",
					TargetPath:       "/Users/dev/workspace/app",
					FileCount:        18,
					ExistingNonEmpty: true,
				},
			},
			Manifest: &backupManifest{
				IncludeCredentials: true,
				SessionsCount:      5,
				Profiles:           []backupProfileSummary{{ID: "p1", Name: "Work"}, {ID: "p2", Name: "Personal"}},
			},
		},
		rollbackRes: restoreResult{
			Mode:                "rollback",
			SnapshotID:          "a1b2c3d4e5f60001",
			ShortID:             "a1b2c3d4",
			PreRollbackSnapshot: "f9e8d7c6b5a4",
			ReboundProfiles:     2,
			RestoredSessions:    5,
		},
	}
}

func withFakeBackupController(t *testing.T, ctrl backupUIController) {
	t.Helper()
	prev := defaultBackupUIControllerFactory
	defaultBackupUIControllerFactory = func() backupUIController { return ctrl }
	t.Cleanup(func() { defaultBackupUIControllerFactory = prev })
}

func clickSettingsHit(t *testing.T, m settingsModel, id string) (settingsModel, tea.Cmd) {
	t.Helper()
	p := m.layout()
	r, ok := findPageHit(p, id)
	if !ok {
		t.Fatalf("missing hit %q in view:\n%s", id, ansi.Strip(p.view()))
	}
	next, cmd := m.Update(tea.MouseClickMsg{X: r.X, Y: r.Y, Button: tea.MouseLeft})
	return next.(settingsModel), cmd
}

func TestBackupTUISummaryStringsAndSettingsEntry(t *testing.T) {
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", t.TempDir())

	t1420 := time.Date(2026, 12, 2, 14, 20, 0, 0, time.Local)
	cfgManual := defaultBackupConfig()
	cfgManual.Repository = "/Volumes/SSD/harbor"
	cfgManual.WriteAuthorized = true

	cfgAuthPending := cfgManual
	cfgAuthPending.WriteAuthorized = false

	cfgSched := cfgManual
	cfgSched.ScheduleMinutes = 15

	cases := []struct {
		name string
		ov   backupOverview
		want string
	}{
		{name: "not configured", ov: backupOverview{}, want: "Not configured"},
		{name: "auth pending", ov: backupOverview{Configured: true, Config: &cfgAuthPending, RepositoryReady: true}, want: "Auth pending · Manual"},
		{name: "scheduled with last", ov: backupOverview{Configured: true, Config: &cfgSched, RepositoryReady: true, Status: backupStatus{LastSuccessAt: &t1420, LastState: "ok"}}, want: "Every 15m · Last 14:20"},
		{name: "manual ready", ov: backupOverview{Configured: true, Config: &cfgManual, RepositoryReady: true}, want: "Manual · Ready"},
		{name: "drive unmounted", ov: backupOverview{Configured: true, Config: &cfgManual, RepositoryReady: false, Status: backupStatus{LastState: "skipped_unmounted"}}, want: "Drive unmounted"},
		{name: "last failed", ov: backupOverview{Configured: true, Config: &cfgManual, RepositoryReady: true, Status: backupStatus{LastState: "error", LastError: "disk full"}}, want: "Last backup failed"},
	}
	for _, tc := range cases {
		if got := formatBackupOverviewSummary(tc.ov); got != tc.want {
			t.Fatalf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}

	// Verify local read-only fallback controller reads backup.json + status.json and errors cleanly on mutations.
	prevFactory := defaultBackupUIControllerFactory
	defaultBackupUIControllerFactory = nil
	t.Cleanup(func() { defaultBackupUIControllerFactory = prevFactory })

	root := filepath.Join(t.TempDir(), "harbor")
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", root)
	if err := writeBackupConfig(root, cfgSched); err != nil {
		t.Fatal(err)
	}
	if err := writeBackupStatus(root, backupStatus{LastSuccessAt: &t1420, LastState: "ok"}); err != nil {
		t.Fatal(err)
	}
	roCtrl := newDefaultBackupUIController()
	ov, err := roCtrl.Overview(context.Background())
	if err != nil || !ov.Configured || formatBackupOverviewSummary(ov) != "Every 15m · Last 14:20" {
		t.Fatalf("read-only fallback overview mismatch: ov=%+v err=%v", ov, err)
	}
	if _, err := roCtrl.SaveConfig(cfgSched); err == nil {
		t.Fatal("expected clear error from read-only SaveConfig")
	}
	if _, err := roCtrl.RunNow(context.Background(), nil); err == nil {
		t.Fatal("expected clear error from read-only RunNow")
	}
	if _, err := roCtrl.Init(context.Background(), backupInitRequest{}); err == nil {
		t.Fatal("expected clear error from read-only Init")
	}

	// Settings overview shows "Snapshots & backup" under Environment & Profiles and opens subpage via Enter or mouse.
	fake := configuredFakeBackupController()
	withFakeBackupController(t, fake)

	m := newSettingsModel()
	m.width, m.height = 105, 33
	view := ansi.Strip(m.View().Content)
	if !strings.Contains(view, "Snapshots & backup") || !strings.Contains(view, "Every 15m · Last 14:20") {
		t.Fatalf("Settings overview missing Snapshots & backup entry or summary:\n%s", view)
	}

	// Clicking unfocused row focuses it; clicking again opens subpage and triggers async Overview + ListSnapshots.
	backupControlID := "control:" + strconv.Itoa(settingBackup)
	m, cmd := clickSettingsHit(t, m, backupControlID)
	if m.backupOpen || m.cursor != settingBackup || cmd != nil {
		t.Fatalf("first click should only focus settingBackup: cursor=%d open=%v", m.cursor, m.backupOpen)
	}
	m, cmd = clickSettingsHit(t, m, backupControlID)
	if !m.backupOpen || cmd == nil {
		t.Fatalf("second click should open backup subpage with async load cmd: open=%v cmd=%v", m.backupOpen, cmd)
	}
	m = settleSettings(m, cmd)
	if fake.overviewCalls != 1 || fake.listCalls != 1 {
		t.Fatalf("expected 1 Overview and 1 ListSnapshots call, got %d and %d", fake.overviewCalls, fake.listCalls)
	}
	subView := ansi.Strip(m.View().Content)
	for _, want := range []string{"Snapshots & backup", "Configuration", "Recent snapshots", "a1b2c3d4", "b2c3d4e5", "schedule", "pre-update"} {
		if !strings.Contains(subView, want) {
			t.Fatalf("subpage missing %q:\n%s", want, subView)
		}
	}
}

func TestBackupTUIKeyboardNavigationSteppersAndUnsavedGuard(t *testing.T) {
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", t.TempDir())
	prevProfile := lipgloss.Writer.Profile
	lipgloss.Writer.Profile = colorprofile.TrueColor
	t.Cleanup(func() { lipgloss.Writer.Profile = prevProfile })

	fake := configuredFakeBackupController()
	withFakeBackupController(t, fake)

	m := newSettingsModel()
	m.width, m.height = 105, 33
	m.cursor = settingBackup
	next, cmd := m.Update(uiKey("enter"))
	m = settleSettings(next.(settingsModel), cmd)

	// Navigate down through Schedule, On workspace/session stop, Before ah update, Include projects, Include credentials, and snapshots.
	stepKey := func(k tea.Msg) tea.Cmd {
		n, c := m.Update(k)
		m = n.(settingsModel)
		return c
	}

	stepKey(uiKey("j")) // Schedule (currently 15m)
	if m.backup.cursor != backupRowSchedule {
		t.Fatalf("expected cursor on Schedule, got %d", m.backup.cursor)
	}
	stepKey(uiKey("l")) // 15m -> 30m
	if m.backup.draftCfg.ScheduleMinutes != 30 || !m.backup.hasUnsaved() {
		t.Fatalf("expected Schedule 30m and unsaved, got %d unsaved=%v", m.backup.draftCfg.ScheduleMinutes, m.backup.hasUnsaved())
	}
	stepKey(uiKey("right")) // 30m -> 60m
	stepKey(uiKey("right")) // 60m -> Manual (0)
	if m.backup.draftCfg.ScheduleMinutes != 0 {
		t.Fatalf("expected wrap to Manual (0), got %d", m.backup.draftCfg.ScheduleMinutes)
	}
	stepKey(uiKey("left")) // Manual -> 60m
	if m.backup.draftCfg.ScheduleMinutes != 60 {
		t.Fatalf("expected reverse wrap to 60m, got %d", m.backup.draftCfg.ScheduleMinutes)
	}

	// Navigate to Include credentials and toggle On via Space; verify disclosure line & warn yellow styling.
	for m.backup.cursor != backupRowCredentials {
		stepKey(uiKey("down"))
	}
	stepKey(uiKey("space"))
	if !m.backup.draftCfg.IncludeCredentials {
		t.Fatal("Space did not toggle Include credentials to On")
	}
	rawView := m.View().Content
	plainView := ansi.Strip(rawView)
	if !strings.Contains(plainView, "Profile logins") || !strings.Contains(plainView, "Magpie") {
		t.Fatalf("missing credentials disclosure line when Include credentials=On:\n%s", plainView)
	}
	if !strings.Contains(plainView, "Save") || !strings.Contains(plainView, "Unsaved changes") {
		t.Fatalf("missing ^S Save action or Unsaved changes band meta:\n%s", plainView)
	}
	// Warn yellow (#DAB77E -> 218;183;126) must appear in TrueColor view for modified rows.
	if !strings.Contains(rawView, "218;183;126") {
		t.Fatalf("expected warn yellow ANSI highlight on modified backup rows")
	}

	// Mouse click on segmented stepper jumps directly to Manual (segment 0).
	m, _ = clickSettingsHit(t, m, "backup:cfg:1:seg:0")
	if m.backup.draftCfg.ScheduleMinutes != 0 {
		t.Fatalf("clicking Manual segment failed: got %d", m.backup.draftCfg.ScheduleMinutes)
	}
	// Mouse click on :next steps Manual -> 5m.
	m, _ = clickSettingsHit(t, m, "backup:cfg:1:next")
	if m.backup.draftCfg.ScheduleMinutes != 5 {
		t.Fatalf("clicking :next arrow failed: got %d", m.backup.draftCfg.ScheduleMinutes)
	}

	// Unsaved guard on win:back (←) warns once, does not discard.
	m, _ = clickSettingsHit(t, m, winBackID)
	if !m.backupOpen || !m.backup.unsavedWarn {
		t.Fatalf("first win:back should warn without leaving: open=%v warn=%v", m.backupOpen, m.backup.unsavedWarn)
	}
	if !strings.Contains(ansi.Strip(m.View().Content), "Unsaved backup changes") {
		t.Fatalf("missing unsaved backup changes warning:\n%s", ansi.Strip(m.View().Content))
	}

	// Reset unsavedWarn by moving cursor, then test win:close (✕) warns once without quitting popup.
	stepKey(uiKey("down"))
	m, cmd = clickSettingsHit(t, m, winCloseID)
	if cmd != nil || !m.backupOpen || !m.backup.unsavedWarn {
		t.Fatalf("first win:close with unsaved backup edits should warn: open=%v warn=%v cmd=%v", m.backupOpen, m.backup.unsavedWarn, cmd)
	}

	// Ctrl+S saves modified config via SaveConfig.
	cmd = stepKey(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	if cmd == nil {
		t.Fatal("Ctrl+S did not return SaveConfig cmd")
	}
	m = settleSettings(m, cmd)
	if len(fake.savedConfigs) != 1 || fake.savedConfigs[0].ScheduleMinutes != 5 || !fake.savedConfigs[0].IncludeCredentials {
		t.Fatalf("unexpected SaveConfig call: %+v", fake.savedConfigs)
	}
	if m.backup.hasUnsaved() {
		t.Fatal("expected clean state after SaveConfig")
	}

	// Modify again and verify double-Esc discards changes and returns to Settings overview.
	stepKey(uiKey("l")) // toggle On workspace/session stop
	if !m.backup.hasUnsaved() {
		t.Fatal("expected unsaved toggle")
	}
	stepKey(uiKey("esc"))
	if !m.backupOpen || !m.backup.unsavedWarn {
		t.Fatal("first Esc should warn")
	}
	stepKey(uiKey("esc"))
	if m.backupOpen {
		t.Fatal("second Esc should discard and return to Settings overview")
	}
	if m.backup.hasUnsaved() {
		t.Fatal("discarded draft should be reset to saved config")
	}
}

func TestBackupTUIRepoInitDialog(t *testing.T) {
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", t.TempDir())
	fake := &fakeBackupUIController{
		overview: backupOverview{Configured: false},
	}
	withFakeBackupController(t, fake)

	m := newSettingsModel()
	m.width, m.height = 105, 33
	m.cursor = settingBackup
	next, cmd := m.Update(uiKey("enter"))
	m = settleSettings(next.(settingsModel), cmd)

	stepKey := func(k tea.Msg) tea.Cmd {
		n, c := m.Update(k)
		m = n.(settingsModel)
		return c
	}

	// Press 'c' to open repo init dialog.
	stepKey(uiKey("c"))
	if m.backup.mode != backupModeInit {
		t.Fatalf("expected backupModeInit, got %q", m.backup.mode)
	}

	// Type repository URI containing navigation/shortcut letters (h, j, k, l, q, b, c, r) to prove input owns keys.
	repoURI := "rclone:backblaze_hq:harbor-jkl"
	for _, r := range repoURI {
		stepKey(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	if m.backup.initForm.repoInput.Value() != repoURI {
		t.Fatalf("repo input lost characters: got %q, want %q", m.backup.initForm.repoInput.Value(), repoURI)
	}

	// Tab to Password field and type secret; verify secret is NEVER rendered in plain view.
	stepKey(tea.KeyPressMsg{Code: tea.KeyTab})
	secret := "SuperSecretPassphrase99"
	for _, r := range secret {
		stepKey(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	if strings.Contains(ansi.Strip(m.View().Content), secret) {
		t.Fatal("raw password leaked into rendered init dialog view")
	}

	// Tab twice to Rclone config, paste a clean path, then toggle Include credentials.
	stepKey(tea.KeyPressMsg{Code: tea.KeyTab}) // Password file path (leave empty)
	stepKey(tea.KeyPressMsg{Code: tea.KeyTab}) // Rclone config
	rclonePath := "/etc/harbor/rclone.conf"
	stepKey(tea.PasteMsg{Content: rclonePath})
	stepKey(tea.KeyPressMsg{Code: tea.KeyTab}) // Include credentials
	stepKey(uiKey("space"))
	if !m.backup.initForm.includeCredentials {
		t.Fatal("failed to toggle Include credentials in init dialog")
	}

	// Press Enter to submit Init.
	cmd = stepKey(uiKey("enter"))
	if cmd == nil {
		t.Fatal("Enter in init dialog did not run Init")
	}
	m = settleSettings(m, cmd)
	if len(fake.initReqs) != 1 {
		t.Fatalf("expected 1 Init request, got %d", len(fake.initReqs))
	}
	req := fake.initReqs[0]
	if req.Repository != repoURI || string(req.PasswordFromStdin) != secret || req.RcloneConfig != rclonePath || !req.IncludeCredentials {
		t.Fatalf("unexpected Init request: %+v", req)
	}
	if m.backup.mode != backupModeMain || !m.backup.hasConfig {
		t.Fatalf("expected return to main configured mode after Init, got mode=%q hasConfig=%v", m.backup.mode, m.backup.hasConfig)
	}
	if m.backup.initForm.passwordInput.Value() != "" {
		t.Fatal("password input was not cleared after Init")
	}

	// Re-open with Enter on Repository row, reject credential-bearing URL, and cancel with win:back.
	m.backup.cursor = backupRowRepo
	stepKey(uiKey("enter"))
	m.backup.initForm.repoInput.SetValue("rest:https://user:secret@host/repo")
	stepKey(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	if m.backup.busy || len(fake.initReqs) != 1 || !strings.Contains(m.backup.initForm.errMsg, "must not embed a password") {
		t.Fatalf("expected inline validation rejection for URL password, got err=%q busy=%v reqs=%d", m.backup.initForm.errMsg, m.backup.busy, len(fake.initReqs))
	}
	m, _ = clickSettingsHit(t, m, winBackID)
	if m.backup.mode != backupModeMain {
		t.Fatalf("win:back from init dialog did not return to main view: mode=%q", m.backup.mode)
	}
}

func TestBackupTUISnapshotListDoesNotLockLocalRepo(t *testing.T) {
	dir, root, cfg := backupTestWorkspaceSetup(t)
	backupTestWrite(t, filepath.Join(cfg.Repository, "config"), "{}", 0600)
	if err := writeBackupConfig(root, cfg); err != nil {
		t.Fatal(err)
	}
	restic, trace := filepath.Join(dir, "restic"), filepath.Join(dir, "restic-args")
	t.Setenv("AGENT_HARBOR_RESTIC_BIN", restic)
	t.Setenv("BACKUP_TRACE", trace)
	backupTestWrite(t, restic, `#!/bin/sh
printf '%s\n' "$@" > "$BACKUP_TRACE"
printf '[]\n'
`, 0700)

	ctx := context.Background()
	if _, err := (harborBackupUIController{}).ListSnapshots(ctx, backupListOptions{Limit: 1}); err != nil {
		t.Fatal(err)
	}
	if args := string(backupTestRead(t, trace)); !strings.Contains(args, "\n--no-lock\n") {
		t.Fatalf("popup read can leave a restic lock when closed: %s", args)
	}
	if _, err := (harborService{}).BackupSnapshots(ctx, backupListOptions{}); err != nil {
		t.Fatal(err)
	}
	if args := string(backupTestRead(t, trace)); strings.Contains(args, "\n--no-lock\n") {
		t.Fatalf("local CLI snapshot listing should use the normal restic lock: %s", args)
	}
}

func TestBackupTUIBackupNowReviewsWriterWhenAuthorizationChanged(t *testing.T) {
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", t.TempDir())
	fake := configuredFakeBackupController()
	fake.runErr = errBackupWriteNotAllowed
	withFakeBackupController(t, fake)
	m := newSettingsModel()
	m.width, m.height, m.cursor = 105, 33, settingBackup
	next, cmd := m.Update(uiKey("enter"))
	m = settleSettings(next.(settingsModel), cmd)
	if m.backup.writerPending() {
		t.Fatal("overview must still show an authorized writer")
	}

	next, cmd = m.Update(uiKey("b"))
	m = settleSettings(next.(settingsModel), cmd)
	review := m.backup.writer.review
	if m.backup.mode != backupModeWriter || review == nil || review.Latest.ID != fake.snapshots[0].ID || m.backup.busy {
		t.Fatalf("authorization failure did not open a ready writer review: %+v", m.backup.writer)
	}
	next, cmd = m.Update(uiKey("enter"))
	m = next.(settingsModel)
	if cmd != nil || fake.runCalls != 1 {
		t.Fatal("Enter must leave takeover unconfirmed")
	}
	next, _ = m.Update(uiKey("esc"))
	if next.(settingsModel).backup.mode != backupModeMain {
		t.Fatal("cancelling review must return to the backup page")
	}
}

func TestBackupTUIBackupNowAndSnapshotRollbackConfirm(t *testing.T) {
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", t.TempDir())
	fake := configuredFakeBackupController()
	withFakeBackupController(t, fake)

	m := newSettingsModel()
	m.width, m.height = 105, 33
	m.cursor = settingBackup
	next, cmd := m.Update(uiKey("enter"))
	m = settleSettings(next.(settingsModel), cmd)

	// Trigger Backup now ('b') and verify snapshot is created and list refreshes.
	next, cmd = m.Update(uiKey("b"))
	m = settleSettings(next.(settingsModel), cmd)
	if fake.runCalls != 1 {
		t.Fatalf("expected 1 RunNow call, got %d", fake.runCalls)
	}
	view := ansi.Strip(m.View().Content)
	if !strings.Contains(view, "c3d4e5f6") {
		t.Fatalf("new snapshot c3d4e5f6 not visible after Backup now:\n%s", view)
	}

	// Move cursor down to first snapshot row (c3d4e5f6) and press Enter -> opens Rollback confirm & calls PreviewRestore.
	for m.backup.cursor < backupConfigRowCount {
		next, _ = m.Update(uiKey("down"))
		m = next.(settingsModel)
	}
	if !strings.Contains(ansi.Strip(m.View().Content), "Inspect / Restore") {
		t.Fatalf("footer should show Inspect / Restore when snapshot is focused:\n%s", ansi.Strip(m.View().Content))
	}
	next, cmd = m.Update(uiKey("enter"))
	m = settleSettings(next.(settingsModel), cmd)
	if m.backup.mode != backupModeRollback {
		t.Fatalf("expected backupModeRollback, got %q", m.backup.mode)
	}
	if len(fake.previewCalls) != 1 || fake.previewCalls[0].snapshotID != "c3d4e5f600000003" || fake.previewCalls[0].overwriteProjects {
		t.Fatalf("unexpected initial PreviewRestore call: %+v", fake.previewCalls)
	}
	rbView := ansi.Strip(m.View().Content)
	for _, want := range []string{
		"Restore Harbor state & Profiles only",
		"Overwrite project files and restore Harbor state & Profiles",
		"Stop running sessions",
		"2 profiles",
		"5 sessions",
	} {
		if !strings.Contains(rbView, want) {
			t.Fatalf("rollback view missing %q:\n%s", want, rbView)
		}
	}

	// Press '2' to select overwrite projects (re-triggers PreviewRestore with overwrite=true) and 'x' to toggle Stop running.
	next, cmd = m.Update(uiKey("2"))
	m = settleSettings(next.(settingsModel), cmd)
	if !m.backup.rollback.overwriteProjects || len(fake.previewCalls) != 2 || !fake.previewCalls[1].overwriteProjects {
		t.Fatalf("selecting [2] did not update overwriteProjects & preview: %+v", fake.previewCalls)
	}
	next, _ = m.Update(uiKey("x"))
	m = next.(settingsModel)
	if !m.backup.rollback.stopRunning || !strings.Contains(ansi.Strip(m.View().Content), "[x] Stop running sessions") {
		t.Fatalf("pressing x did not toggle stopRunning:\n%s", ansi.Strip(m.View().Content))
	}

	// Press Enter -> executes ExecuteRollback(ctx, snapID, true, true) and returns to main view.
	next, cmd = m.Update(uiKey("enter"))
	m = settleSettings(next.(settingsModel), cmd)
	if len(fake.rollbackCalls) != 1 {
		t.Fatalf("expected 1 ExecuteRollback call, got %d", len(fake.rollbackCalls))
	}
	rc := fake.rollbackCalls[0]
	if rc.snapshotID != "c3d4e5f600000003" || !rc.overwriteProjects || !rc.stopRunning {
		t.Fatalf("unexpected ExecuteRollback args: %+v", rc)
	}
	if m.backup.mode != backupModeMain || !strings.Contains(ansi.Strip(m.View().Content), "Restored snapshot") {
		t.Fatalf("expected return to main view with restore notice:\n%s", ansi.Strip(m.View().Content))
	}

	// Open rollback again, verify Esc returns cleanly without executing rollback.
	next, cmd = m.Update(uiKey("enter"))
	m = settleSettings(next.(settingsModel), cmd)
	next, _ = m.Update(uiKey("esc"))
	m = next.(settingsModel)
	if m.backup.mode != backupModeMain || len(fake.rollbackCalls) != 1 {
		t.Fatalf("Esc should return without rollback: mode=%q calls=%d", m.backup.mode, len(fake.rollbackCalls))
	}

	// Preview error blocks Enter rollback cleanly.
	fake.previewErr = errors.New("repository unreachable")
	next, cmd = m.Update(uiKey("enter"))
	m = settleSettings(next.(settingsModel), cmd)
	next, cmd = m.Update(uiKey("enter"))
	m = next.(settingsModel)
	if cmd != nil || len(fake.rollbackCalls) != 1 || !strings.Contains(ansi.Strip(m.View().Content), "Preview failed") {
		t.Fatalf("preview error should block ExecuteRollback: cmd=%v calls=%d view:\n%s", cmd, len(fake.rollbackCalls), ansi.Strip(m.View().Content))
	}
}

func TestBackupTUIPreviewGenerationAndBusyClose(t *testing.T) {
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", t.TempDir())
	fake := configuredFakeBackupController()
	withFakeBackupController(t, fake)
	m := newSettingsModel()
	m.width, m.height, m.backupOpen = 57, 16, true
	snapshot := fake.snapshots[0]
	m, first := m.openBackupRollbackView(snapshot)
	stale := first()
	update := func(msg tea.Msg) tea.Cmd {
		next, cmd := m.Update(msg)
		m = next.(settingsModel)
		return cmd
	}
	if cmd := update(uiKey("down")); cmd != nil || m.backup.rollback.cursor != 1 || m.backup.rollback.overwriteProjects {
		t.Fatal("arrow navigation changed the restore mode or started a preview")
	}
	current := update(uiKey("2"))
	if current == nil {
		t.Fatal("changing the restore mode did not request a preview")
	}
	update(stale)
	if cmd := update(uiKey("enter")); cmd != nil || m.backup.busy {
		t.Fatal("rollback executed using a stale preview")
	}
	update(current())
	if _, visible := findPageHit(m.layout(), "backup:rb:opt:1"); !visible {
		t.Fatal("focused row scrolled out of view when preview rows arrived")
	}
	retry := update(uiKey("r"))
	if cmd := update(uiKey("enter")); cmd != nil || m.backup.busy {
		t.Fatal("rollback executed while refreshing a successful preview")
	}
	update(retry())
	execute := update(uiKey("enter"))
	if execute == nil || !m.backup.busy {
		t.Fatal("the matching preview did not enable rollback")
	}
	if cmd := update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}); cmd != nil || m.closed {
		t.Fatal("Ctrl+C closed settings during rollback")
	}
	m, closeCmd := clickSettingsHit(t, m, winCloseID)
	if closeCmd != nil || m.closed || !m.backup.busy {
		t.Fatal("header close interrupted rollback")
	}
	update(execute())
	if m.backup.busy || len(fake.rollbackCalls) != 1 || !fake.rollbackCalls[0].overwriteProjects {
		t.Fatalf("rollback did not use the reviewed overwrite mode: %+v", fake.rollbackCalls)
	}
}

func TestBackupTUIReplaceForeignWorkspaceAndCancel(t *testing.T) {
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", t.TempDir())
	fake := configuredFakeBackupController()
	fake.snapshots[0].WorkspaceID = strings.Repeat("a", 32)
	fake.overview.WorkspaceID = strings.Repeat("b", 32)
	stopSessions := make([]restoreStopSession, 12)
	for i := range stopSessions {
		id := strconv.FormatInt(int64(i+1), 16)
		stopSessions[i] = restoreStopSession{ID: strings.Repeat(id, 32), Name: "active task " + strconv.Itoa(i+1), Client: "codex", State: "Working"}
	}
	fake.replacePreviewRes = restoreResult{
		Mode: restoreReplace, SourceWorkspaceID: fake.snapshots[0].WorkspaceID,
		StopSessions: stopSessions,
		Projects:     []restoreProjectPlan{{SourcePath: "/old/project", TargetPath: "/old/project.restored", FileCount: 4, WillWrite: true}},
	}
	withFakeBackupController(t, fake)
	m := newSettingsModel()
	m.width, m.height, m.backupOpen = 105, 33, true
	m.backup.overview = fake.overview
	m.backup.snapshots = append([]backupSnapshot(nil), fake.snapshots...)
	m.backup.cursor = backupConfigRowCount
	page := ansi.Strip(m.View().Content)
	if !strings.Contains(page, "w Replace workspace") {
		t.Fatalf("foreign snapshot is missing the separate replace action:\n%s", page)
	}
	if m.backupCanReplace(backupSnapshot{WorkspaceID: fake.overview.WorkspaceID}) || m.backupCanReplace(backupSnapshot{}) {
		t.Fatal("same-workspace or unknown-workspace snapshots exposed replacement")
	}

	next, cmd := m.Update(uiKey("w"))
	m = settleSettings(next.(settingsModel), cmd)
	if m.backup.mode != backupModeReplace || len(fake.replacePreviewCalls) != 1 {
		t.Fatalf("replace action did not open its independent preview: mode=%q previews=%+v", m.backup.mode, fake.replacePreviewCalls)
	}
	view := ansi.Strip(m.View().Content)
	for _, want := range []string{"Snapshot workspace:", "Current workspace:", "Will replace Harbor state", "Sessions to stop: 12", "active task 1", "Restore into new sibling directories", "project.restored", "PgUp/PgDn scroll"} {
		if !strings.Contains(view, want) {
			t.Fatalf("replace confirmation missing %q:\n%s", want, view)
		}
	}
	fullPage := strings.Join(m.backupContent().Lines, "\n")
	if !strings.Contains(fullPage, "active task 12") || strings.Contains(fullPage, "+9 more") {
		t.Fatalf("replacement confirmation did not retain the complete stop list:\n%s", fullPage)
	}
	m.width, m.height = 60, 24
	next, _ = m.Update(tea.WindowSizeMsg{Width: m.width, Height: m.height})
	m = next.(settingsModel)
	for i := 0; i < 5; i++ {
		next, _ = m.Update(uiKey("pgdown"))
		m = next.(settingsModel)
	}
	view = ansi.Strip(m.View().Content)
	if !strings.Contains(view, "active task 12") || !strings.Contains(view, "Replace workspace") {
		t.Fatalf("replacement stop list could not be scrolled to its end with the fixed footer intact:\n%s", view)
	}
	if !strings.Contains(m.View().Content, "backup:replace:execute") && !strings.Contains(view, "Replace workspace") {
		t.Fatalf("replace action footer missing:\n%s", view)
	}
	next, _ = m.Update(uiKey("esc"))
	m = next.(settingsModel)
	if m.backup.mode != backupModeMain || len(fake.replaceRequests) != 0 {
		t.Fatal("cancelling replacement changed workspace or launched a job")
	}
}

func TestBackupTUIReplaceUsesReviewedPreviewAndServerJob(t *testing.T) {
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", t.TempDir())
	fake := configuredFakeBackupController()
	fake.snapshots[0].WorkspaceID = strings.Repeat("a", 32)
	fake.overview.WorkspaceID = strings.Repeat("b", 32)
	fake.replacePreviewRes = restoreResult{
		Mode: restoreReplace, SourceWorkspaceID: fake.snapshots[0].WorkspaceID,
		StopSessions: []restoreStopSession{{ID: strings.Repeat("1", 32), Name: "active task"}},
		Projects:     []restoreProjectPlan{{SourcePath: "/old/project", TargetPath: "/old/project.restored", FileCount: 4, WillWrite: true}},
	}
	withFakeBackupController(t, fake)
	m := newSettingsModel()
	m.width, m.height, m.backupOpen = 105, 33, true
	m.backup.overview, m.backup.snapshots, m.backup.cursor = fake.overview, append([]backupSnapshot(nil), fake.snapshots...), backupConfigRowCount
	next, cmd := m.Update(uiKey("w"))
	m = settleSettings(next.(settingsModel), cmd)
	next, cmd = m.Update(uiKey("3"))
	m = settleSettings(next.(settingsModel), cmd)
	if len(fake.replacePreviewCalls) != 2 || fake.replacePreviewCalls[1].restoreProjects || !fake.replacePreviewCalls[1].overwriteProjects {
		t.Fatalf("overwrite choice did not refresh the bound preview: %+v", fake.replacePreviewCalls)
	}
	next, _ = m.Update(uiKey("o"))
	m = next.(settingsModel)
	next, cmd = m.Update(uiKey("enter"))
	m = settleSettings(next.(settingsModel), cmd)
	if len(fake.replaceRequests) != 1 {
		t.Fatalf("expected one server-side job, got %+v", fake.replaceRequests)
	}
	request := fake.replaceRequests[0]
	if request.SnapshotID != fake.snapshots[0].ID || request.TargetWorkspaceID != fake.overview.WorkspaceID ||
		request.RestoreProjects || !request.OverwriteProjects || request.StopManagedMagpie ||
		len(request.ExpectedStopSessionIDs) != 1 || request.ExpectedStopSessionIDs[0] != strings.Repeat("1", 32) {
		t.Fatalf("replacement job did not preserve reviewed choices: %+v", request)
	}
	if request.ProjectTargets["/old/project"] != "/old/project" {
		t.Fatalf("overwrite target was not bound to its preview: %+v", request.ProjectTargets)
	}
	if m.backup.mode != backupModeMain || m.backup.busy || !strings.Contains(m.backup.notice, "Workspace replaced") {
		t.Fatalf("completed server-side job was not surfaced after reconnect: %+v", m.backup)
	}
}

func TestBackupTUIReconnectShowsReplacementResultAndReviewSteps(t *testing.T) {
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", t.TempDir())
	fake := configuredFakeBackupController()
	fake.overview.LatestReplacement = &backupReplaceJob{
		Request: backupReplaceRequest{JobID: "restored-job", SnapshotID: fake.snapshots[0].ID},
		Status:  backupReplaceJobSucceeded,
		Result: &restoreResult{SnapshotID: fake.snapshots[0].ID, OldStateArchive: "/private/old-state",
			ManualSteps: []string{"Review Codex login before resuming."}},
	}
	withFakeBackupController(t, fake)
	m := newSettingsModel()
	m.width, m.height, m.cursor = 105, 33, settingBackup
	next, cmd := m.Update(uiKey("enter"))
	m = settleSettings(next.(settingsModel), cmd)
	if !strings.Contains(m.backup.notice, "Workspace replaced") || !strings.Contains(m.backup.notice, "Review 1 client") {
		t.Fatalf("reconnect did not show replacement completion and review status: %q", m.backup.notice)
	}
	details := m.backupDetailsText()
	for _, want := range []string{"restored-job", "/private/old-state", "Review Codex login before resuming."} {
		if !strings.Contains(details, want) {
			t.Fatalf("replacement details missing %q:\n%s", want, details)
		}
	}
}

func TestBackupTUIReconnectUsesExistingBackupOperation(t *testing.T) {
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", t.TempDir())
	fake := configuredFakeBackupController()
	const operation = "0123456789abcdef0123456789abcdef"
	fake.overview.ActiveBackup = &workspaceBackupJob{OperationID: operation, Phase: "running", AwaitingCredentials: true}
	fake.overview.Config.WriteAuthorized = false
	withFakeBackupController(t, fake)
	m := newSettingsModel()
	m.width, m.height, m.cursor = 105, 33, settingBackup
	next, _ := m.Update(uiKey("enter"))
	m = next.(settingsModel)
	next, poll := m.Update(backupOverviewLoadedMsg{gen: m.backup.gen, overview: fake.overview})
	m = next.(settingsModel)
	if poll == nil {
		t.Fatal("reopening settings did not watch the active backup")
	}
	for _, width := range []int{105, 46} {
		m.width = width
		view := ansi.Strip(m.View().Content)
		if !strings.Contains(view, "Resume backup") || !strings.Contains(view, "Backup needs credentials") {
			t.Fatalf("%d-column status and resume action missing:\n%s", width, view)
		}
	}
	next, cmd := m.Update(uiKey("b"))
	m = next.(settingsModel)
	if cmd == nil || !m.backup.busy {
		t.Fatal("resume did not attach to the backup")
	}
	done := cmd().(backupRunDoneMsg)
	if done.err != nil || len(fake.resumeBackupIDs) != 1 || fake.resumeBackupIDs[0] != operation || fake.runCalls != 0 {
		t.Fatalf("resume started a new backup or returned an error: %v, %v", fake.resumeBackupIDs, done.err)
	}
	fake.overview.ActiveBackup = nil
	m = settleSettings(m, func() tea.Msg { return done })
	if m.backup.overview.ActiveBackup != nil || m.backup.busy || !strings.Contains(m.backup.notice, "Snapshot") {
		t.Fatalf("existing backup result was not shown: %+v", m.backup)
	}
}

func TestBackupTUIReconnectUsesExistingRollbackOperation(t *testing.T) {
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", t.TempDir())
	const operation = "0123456789abcdef0123456789abcdef"
	const password = "fixture-password"
	fake := configuredFakeBackupController()
	waiting := freshRestoreJobStatus{
		JobID: operation, Mode: restoreRollback, Attempt: 1,
		Phase: freshRestoreInterrupted, AwaitingCredentials: true,
		Request: &freshRestoreRequest{SnapshotID: restoreFixtureSnapshot},
	}
	fake.rollbackStatus = &waiting
	fake.overview.LatestRollback = &waiting
	withFakeBackupController(t, fake)
	m := newSettingsModel()
	m.width, m.height, m.cursor = 105, 33, settingBackup
	next, _ := m.Update(uiKey("enter"))
	m = next.(settingsModel)
	next, poll := m.Update(backupOverviewLoadedMsg{gen: m.backup.gen, overview: fake.overview})
	m = next.(settingsModel)
	if poll == nil || !strings.Contains(ansi.Strip(m.View().Content), "Rollback status") {
		t.Fatal("reopened Settings did not expose the pending rollback")
	}
	key := func(key string) tea.Cmd {
		next, cmd := m.Update(uiKey(key))
		m = next.(settingsModel)
		return cmd
	}
	key("u")
	key("enter")
	if m.backup.rollbackTask.err == "" {
		t.Fatal("accepted a missing password")
	}
	next, _ = m.Update(tea.PasteMsg{Content: password})
	m = next.(settingsModel)
	for _, size := range [][2]int{{105, 33}, {57, 21}, {41, 16}, {46, 15}} {
		m.width, m.height = size[0], size[1]
		view := ansi.Strip(m.View().Content)
		if strings.Contains(view, password) || !strings.Contains(view, "••") ||
			!strings.Contains(view, "Resume rollback") || !strings.Contains(view, "Rollback needs credentials") {
			t.Fatalf("%dx%d missing rollback status or masked password", size[0], size[1])
		}
	}
	key("esc")
	if m.backup.mode != backupModeMain || m.backup.rollbackTask.password.Value() != "" {
		t.Fatal("leaving task view retained its password")
	}
	key("u")
	next, _ = m.Update(tea.PasteMsg{Content: password})
	m = next.(settingsModel)
	running := waiting
	running.Attempt, running.Phase, running.AwaitingCredentials = 2, freshRestoreRestoringProjects, false
	fake.rollbackStatus = &running
	resume := key("enter")
	if resume == nil || !m.backup.rollbackTask.resuming || m.backup.rollbackTask.password.Value() != "" {
		t.Fatal("password remained in the task after submission")
	}
	reply := resume().(backupRollbackTaskMsg)
	if reply.err != nil || fake.resumedRollbackID != operation || fake.resumedPassword != password ||
		len(fake.rollbackCalls) != 0 || len(fake.previewCalls) != 0 {
		t.Fatal("resume did not use the existing rollback and supplied password")
	}
	next, _ = m.Update(reply)
	m = next.(settingsModel)
	if got := ansi.Strip(m.View().Content); !strings.Contains(got, "Restoring project files") {
		t.Fatalf("new attempt did not show project progress: %s", got)
	}
	next, _ = m.Update(backupRollbackTaskMsg{gen: m.backup.gen, id: operation, job: waiting})
	m = next.(settingsModel)
	if m.backup.rollbackTask.job.Attempt != 2 {
		t.Fatal("late poll from the first attempt overwrote the resumed task")
	}
	finished := running
	finished.Phase, finished.Result = freshRestoreCommitted, &restoreResult{SnapshotID: restoreFixtureSnapshot}
	gen := m.backup.gen
	next, _ = m.Update(backupRollbackTaskMsg{gen: gen, id: operation, job: finished})
	m = next.(settingsModel)
	next, _ = m.Update(backupRollbackTaskMsg{gen: gen, id: operation, job: running})
	m = next.(settingsModel)
	next, _ = m.Update(backupRollbackTaskMsg{gen: m.backup.gen, id: operation, err: errors.New("late poll")})
	m = next.(settingsModel)
	key("esc")
	key("u")
	view := ansi.Strip(m.View().Content)
	if !strings.Contains(view, "Restored snapshot") || strings.Contains(view, "late poll") ||
		strings.Contains(view, "Resume rollback") || strings.Contains(view, password) {
		t.Fatalf("reopened task lost its successful receipt: %s", view)
	}
}

func TestBackupTUIAllFourViewportsNoColorAndASCII(t *testing.T) {
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", t.TempDir())

	// Both outer terminal dimensions and actual Herdr inner popup dimensions for all 4 gates.
	viewports := [][2]int{
		{160, 45}, {105, 33},
		{100, 30}, {57, 21},
		{80, 24}, {41, 16},
		{60, 24}, {46, 15},
	}

	renderModes := []struct {
		name    string
		noColor bool
		ascii   bool
	}{
		{name: "color"},
		{name: "no_color", noColor: true},
		{name: "ascii", noColor: true, ascii: true},
	}

	for _, rm := range renderModes {
		t.Run(rm.name, func(t *testing.T) {
			if rm.noColor {
				t.Setenv("NO_COLOR", "1")
			}
			if rm.ascii {
				t.Setenv("AGENT_HARBOR_ASCII", "1")
			}

			fake := configuredFakeBackupController()
			fake.overview.WorkspaceID = strings.Repeat("b", 32)
			for i := range fake.snapshots {
				fake.snapshots[i].WorkspaceID = strings.Repeat("a", 32)
			}
			fake.replacePreviewRes = restoreResult{Mode: restoreReplace, SourceWorkspaceID: strings.Repeat("a", 32),
				StopSessions: []restoreStopSession{{ID: strings.Repeat("1", 32), Name: "long-running session", Client: "codex", State: "Working"}},
				Projects:     []restoreProjectPlan{{SourcePath: "/long/source/project", TargetPath: "/long/source/project.restored", FileCount: 24, WillWrite: true}}}
			// Add enough snapshots to exercise scrolling and scrollRail at compact heights.
			for i := 0; i < 6; i++ {
				fake.snapshots = append(fake.snapshots, backupSnapshot{
					ID:          "d4e5f600000000" + string(rune('a'+i)),
					ShortID:     "d4e5f60" + string(rune('a'+i)),
					Time:        time.Date(2026, 12, 1, 10+i, 0, 0, 0, time.Local),
					Hostname:    "workstation-long-hostname",
					WorkspaceID: strings.Repeat("a", 32),
					Trigger:     backupTriggerStop,
					Complete:    true,
				})
			}
			withFakeBackupController(t, fake)

			for _, sz := range viewports {
				w, h := sz[0], sz[1]
				m := newSettingsModel()
				m.width, m.height = w, h
				m.cursor = settingBackup
				next, cmd := m.Update(uiKey("enter"))
				m = settleSettings(next.(settingsModel), cmd)
				// Enable credentials disclosure and mark one unsaved change so all UI elements render.
				m.backup.draftCfg.IncludeCredentials = true

				checkPage := func(label string, model settingsModel) {
					t.Helper()
					p := model.layout()
					view := p.view()
					lines := strings.Split(view, "\n")
					if len(lines) != h {
						t.Fatalf("%s %dx%d: line count %d != height %d", label, w, h, len(lines), h)
					}
					for i, line := range lines {
						if lw := ansi.StringWidth(line); lw > w {
							t.Fatalf("%s %dx%d line %d width %d > %d: %q", label, w, h, i, lw, w, ansi.Strip(line))
						}
						if rm.noColor && strings.Contains(line, "\x1b[") {
							t.Fatalf("%s %dx%d line %d emitted ANSI under NO_COLOR: %q", label, w, h, i, line)
						}
						if rm.ascii {
							for _, r := range ansi.Strip(line) {
								if r > unicode.MaxASCII {
									t.Fatalf("%s %dx%d line %d emitted non-ASCII rune %q in %q", label, w, h, i, r, ansi.Strip(line))
								}
							}
						}
					}
					// Top-right window controls must be present on row 0 and flush with right edge.
					backHit, hasBack := findPageHit(p, winBackID)
					closeHit, hasClose := findPageHit(p, winCloseID)
					if !hasBack || !hasClose {
						t.Fatalf("%s %dx%d missing header controls: back=%v close=%v", label, w, h, hasBack, hasClose)
					}
					if closeHit.Y != 0 || closeHit.X+closeHit.W-1 != w-1 || backHit.X+backHit.W != closeHit.X {
						t.Fatalf("%s %dx%d header control geometry broken: back=%+v close=%+v", label, w, h, backHit, closeHit)
					}
					// Footer stays on bottom row.
					if strings.TrimSpace(ansi.Strip(lines[len(lines)-1])) == "" {
						t.Fatalf("%s %dx%d footer missing on bottom row", label, w, h)
					}
				}

				// 1. Main view (top and scrolled down to snapshots).
				checkPage("main-top", m)
				credentials := m
				credentials.backup.cursor = backupRowCredentials
				credentials.revealBackupSelection()
				if !strings.Contains(ansi.Strip(credentials.View().Content), "Include credentials") {
					t.Fatalf("main %dx%d truncated Include credentials: %s", w, h, credentials.View().Content)
				}
				for i := 0; i < backupConfigRowCount+2; i++ {
					n, _ := m.Update(uiKey("down"))
					m = n.(settingsModel)
				}
				checkPage("main-scrolled", m)
				if _, ok := findPageHit(m.layout(), "backup:snap:2"); !ok {
					t.Fatalf("main-scrolled %dx%d missing clickable hit for focused scrolled snapshot", w, h)
				}

				// 2. Rollback inspect & confirm view.
				n, rbCmd := m.Update(uiKey("enter"))
				rbModel := settleSettings(n.(settingsModel), rbCmd)
				checkPage("rollback", rbModel)
				for id, want := range map[string]string{
					"backup:rb:opt:0": "Restore Harbor state & Profiles only",
					"backup:rb:opt:1": "Overwrite project files and restore Harbor state & Profiles",
				} {
					page := rbModel.layout()
					hit, ok := findPageHit(page, id)
					if !ok || !strings.Contains(strings.Join(strings.Fields(ansi.Strip(strings.Join(page.Lines[hit.Y:hit.Y+hit.H], " "))), " "), want) {
						t.Fatalf("rollback %dx%d choice %s missing full impact %q:\n%s", w, h, id, want, page.view())
					}
					if page.target(hit.X, hit.Y+hit.H-1) != id {
						t.Fatalf("rollback %dx%d choice continuation not clickable: %+v", w, h, hit)
					}
				}
				n, replaceCmd := m.Update(uiKey("w"))
				replaceModel := settleSettings(n.(settingsModel), replaceCmd)
				checkPage("replace", replaceModel)
				if replaceModel.backup.mode != backupModeReplace || !strings.Contains(ansi.Strip(replaceModel.View().Content), "Replace workspace") {
					t.Fatalf("replace %dx%d confirmation page did not render:\n%s", w, h, replaceModel.View().Content)
				}
				if _, ok := findPageHit(replaceModel.layout(), "backup:replace:project:1"); !ok {
					t.Fatalf("replace %dx%d missing project choice interaction:\n%s", w, h, replaceModel.View().Content)
				}

				// 3. Repo init dialog (top and scrolled to bottom toggle).
				n, _ = m.Update(uiKey("c"))
				initModel := n.(settingsModel)
				initModel.backup.initForm.passwordInput.SetValue("secret123")
				initModel.backup.initForm.includeCredentials = true
				checkPage("init-top", initModel)
				if strings.Contains(ansi.Strip(initModel.View().Content), "secret123") {
					t.Fatalf("init %dx%d leaked plaintext password", w, h)
				}
				review := backupWriterReview{
					Repository: "oci://registry.example/team/harbor-backups/container-2026/devbox:main",
					Latest:     fake.snapshots[0],
				}
				writerModel := initModel.showBackupWriterReview(review)
				checkPage("writer-review", writerModel)
				page := writerModel.layout()
				view := ansi.Strip(page.view())
				for _, want := range []string{"devbox:main", review.Latest.ShortID, "Stop backups on the old workspace", "Take over writes"} {
					if !strings.Contains(view, want) {
						t.Fatalf("writer-review %dx%d missing %q:\n%s", w, h, want, view)
					}
				}
				if strings.Contains(view, "secret123") {
					t.Fatal("writer review displayed the repository password")
				}
				confirm, ok := findPageHit(page, "backup:writer:confirm")
				if !ok || confirm.Y < h-2 || page.target(confirm.X, confirm.Y) != confirm.ID {
					t.Fatalf("writer-review %dx%d confirm action missing from fixed footer: %+v", w, h, confirm)
				}
				if w == 41 {
					review.Repository += "/" + strings.Repeat("nested/", 100) + "snapshot"
					longReview := initModel.showBackupWriterReview(review)
					review.Latest = fake.snapshots[1]
					page := longReview.showBackupWriterReview(review).layout()
					view := ansi.Strip(page.view())
					if page.MaxScroll == 0 || !strings.Contains(view, review.Latest.ShortID) ||
						!strings.Contains(view, "Stop backups on the old workspace") ||
						!strings.Contains(view, "Latest backup changed.") {
						t.Fatalf("writer-review %dx%d hid review details behind a long repository URI:\n%s", w, h, view)
					}
				}
				for i := 0; i < initFieldIncludeCreds; i++ {
					n, _ = initModel.Update(tea.KeyPressMsg{Code: tea.KeyTab})
					initModel = n.(settingsModel)
				}
				checkPage("init-bottom", initModel)
				if _, ok := findPageHit(initModel.layout(), "backup:init:4"); !ok || !strings.Contains(ansi.Strip(initModel.View().Content), "Include credentials") {
					t.Fatalf("init-bottom %dx%d missing Include credentials: %s", w, h, initModel.View().Content)
				}
			}
		})
	}
}
