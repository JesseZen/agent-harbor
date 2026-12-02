package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

// mockCLIManagerService scripts CLI client probing, update checks, plan
// construction, custom path overrides, and background job transitions without
// mutating host binaries or spawning Herdr tabs. Configure fixtures before
// calling the service and inspect its recorded fields after calls complete.
type mockCLIManagerService struct {
	mu            sync.Mutex
	Statuses      []cliStatus
	Checked       []cliStatus
	CheckErr      error
	Jobs          map[string]cliUpdateJob
	StartJobErr   error
	FocusErr      error
	CancelErr     error
	SetPathResult *cliStatus
	SetPathErr    error
	// BeforeStart runs without the mutex after an update has been validated.
	BeforeStart func(context.Context, cliUpdatePlan) error
	// JobTemplate optionally supplies the initial job state and presentation.
	JobTemplate *cliUpdateJob

	ProbeCalls   int
	CheckCalls   int
	ForceChecks  int
	StartCalls   []string
	FocusCalls   []string
	CancelCalls  []string
	SetPathCalls []string
	ClearCalls   []string

	nextJobID      uint64
	nonCustomPaths map[string]cliStatus
}

var _ cliManagerService = (*mockCLIManagerService)(nil)

func (m *mockCLIManagerService) ProbeCLIClients(context.Context) []cliStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ProbeCalls++
	return cloneCLIStatuses(m.Statuses)
}

func (m *mockCLIManagerService) CheckCLIUpdates(_ context.Context, force bool) ([]cliStatus, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.CheckCalls++
	if force {
		m.ForceChecks++
	}
	if m.CheckErr != nil {
		return nil, m.CheckErr
	}
	if len(m.Checked) > 0 {
		return cloneCLIStatuses(m.Checked), nil
	}
	now := time.Now().UTC()
	for i, status := range m.Statuses {
		if force || status.CheckedAt == nil || now.Sub(*status.CheckedAt) >= cliUpdateCacheTTL || status.CheckError != "" {
			checkedAt := now
			m.Statuses[i].CheckedAt = &checkedAt
		}
	}
	return cloneCLIStatuses(m.Statuses), nil
}

func (m *mockCLIManagerService) BuildCLIUpdatePlan(st cliStatus, preferManaged bool, installSource string) (cliUpdatePlan, error) {
	return (harborService{}).BuildCLIUpdatePlan(st, preferManaged, installSource)
}

func (m *mockCLIManagerService) StartCLIUpdate(ctx context.Context, plan cliUpdatePlan) (cliUpdateJob, error) {
	plan = cloneCLIUpdatePlan(plan)
	m.mu.Lock()
	defer m.mu.Unlock()
	mode := plan.Method
	if mode == "command" {
		mode = "system"
	}
	m.StartCalls = append(m.StartCalls, plan.ClientID+":"+mode)
	if m.StartJobErr != nil {
		return cliUpdateJob{}, m.StartJobErr
	}
	reviewed, active, err := m.reviewStart(plan)
	if err != nil {
		return active, err
	}
	if beforeStart := m.BeforeStart; beforeStart != nil {
		m.mu.Unlock()
		err := func() error {
			defer m.mu.Lock()
			return beforeStart(ctx, cloneCLIUpdatePlan(reviewed))
		}()
		if err != nil {
			return cliUpdateJob{}, err
		}
		reviewed, active, err = m.reviewStart(plan)
		if err != nil {
			return active, err
		}
	}
	if err := ctx.Err(); err != nil {
		return cliUpdateJob{}, err
	}
	if m.Jobs == nil {
		m.Jobs = map[string]cliUpdateJob{}
	}
	now := time.Now().UTC()
	job := cliUpdateJob{
		Status:    cliJobStatusRunning,
		Stage:     cliStageStarting,
		TabID:     "tab-bg-1",
		LogTail:   []string{"Starting: " + reviewed.DisplayCommand},
		StartedAt: now,
		UpdatedAt: now,
	}
	if reviewed.Method == "managed" {
		job.Stage = cliStageDownloading
		job.Downloaded = 42 * 1024 * 1024
		job.TotalBytes = 100 * 1024 * 1024
		job.Percent = 42
		job.SpeedBPS = 12 * 1024 * 1024
		job.LogTail = []string{"Downloading release archive…"}
		job.StartedAt = now.Add(-4 * time.Second)
	}
	if m.JobTemplate != nil {
		job = cloneCLIJob(*m.JobTemplate)
		job.Status = firstNonEmpty(job.Status, cliJobStatusRunning)
		job.Stage = firstNonEmpty(job.Stage, cliStageStarting)
		if job.StartedAt.IsZero() {
			job.StartedAt = now
		}
		if job.UpdatedAt.IsZero() {
			job.UpdatedAt = now
		}
	}
	if job.JobID == "" {
		m.nextJobID++
		job.JobID = fmt.Sprintf("job-%d", m.nextJobID)
		if job.JobID == m.Jobs[reviewed.ClientID].JobID {
			m.nextJobID++
			job.JobID = fmt.Sprintf("job-%d", m.nextJobID)
		}
	}
	job.ClientID = reviewed.ClientID
	job.ClientName = reviewed.ClientName
	job.FromVersion = reviewed.CurrentVersion
	job.TargetVersion = reviewed.TargetVersion
	job.Source = reviewed.Source
	job.InstallSource = reviewed.InstallSource
	job.ExpectedCustomPath = reviewed.ExpectedCustomPath
	job.Method = reviewed.Method
	job.Command = slices.Clone(reviewed.Command)
	job.Env = slices.Clone(reviewed.Env)
	job.DisplayCommand = reviewed.DisplayCommand
	m.Jobs[job.ClientID] = job
	return cloneCLIJob(job), nil
}

// reviewStart requires m.mu to be held.
func (m *mockCLIManagerService) reviewStart(plan cliUpdatePlan) (cliUpdatePlan, cliUpdateJob, error) {
	i := m.statusIndex(plan.ClientID)
	if i < 0 {
		return cliUpdatePlan{}, cliUpdateJob{}, fmt.Errorf("invalid CLI client %q", plan.ClientID)
	}
	reviewed, err := rebuildReviewedCLIUpdatePlan(m.Statuses[i], plan)
	if err != nil {
		return cliUpdatePlan{}, cliUpdateJob{}, err
	}
	if job := m.Jobs[reviewed.ClientID]; job.Status == cliJobStatusRunning {
		return cliUpdatePlan{}, cloneCLIJob(job), fmt.Errorf("an update for %s is already running", reviewed.ClientName)
	}
	return reviewed, cliUpdateJob{}, nil
}

func (m *mockCLIManagerService) ListCLIJobs() map[string]cliUpdateJob {
	m.mu.Lock()
	defer m.mu.Unlock()
	return cloneCLIJobs(m.Jobs)
}

func (m *mockCLIManagerService) FocusCLIJob(clientID, jobID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.FocusCalls = append(m.FocusCalls, clientID)
	if m.FocusErr != nil {
		return m.FocusErr
	}
	id := normalizeCLIID(clientID)
	job, ok := m.Jobs[id]
	if !ok || job.TabID == "" {
		return errors.New("no background update tab is available for this client")
	}
	if jobID != "" && job.JobID != jobID {
		return errors.New("background update job has been superseded")
	}
	return nil
}

func (m *mockCLIManagerService) CancelCLIJob(clientID, jobID string) (cliUpdateJob, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.CancelCalls = append(m.CancelCalls, clientID)
	if m.CancelErr != nil {
		return cliUpdateJob{}, m.CancelErr
	}
	id := normalizeCLIID(clientID)
	job, ok := m.Jobs[id]
	if !ok {
		return cliUpdateJob{}, errors.New("no update job found")
	}
	if jobID != "" && job.JobID != jobID {
		return cliUpdateJob{}, errors.New("update job has already been superseded")
	}
	if job.Status == cliJobStatusCancelled {
		return cloneCLIJob(job), nil
	}
	if job.Status != cliJobStatusRunning {
		return cliUpdateJob{}, errors.New("no running update job found")
	}
	job = cloneCLIJob(job)
	job.Status = cliJobStatusCancelled
	job.Stage = cliStageCancelled
	now := time.Now().UTC()
	job.FinishedAt = &now
	job.UpdatedAt = now
	job.Message = "Update cancelled"
	job.LogTail = appendJobLog(job.LogTail, "Cancelled by user.")
	m.Jobs[id] = job
	return cloneCLIJob(job), nil
}

func (m *mockCLIManagerService) SetCLICustomPath(ctx context.Context, clientID, path string) (cliStatus, error) {
	m.mu.Lock()
	m.SetPathCalls = append(m.SetPathCalls, clientID+"="+path)
	path = strings.TrimSpace(path)
	if path == "" {
		m.mu.Unlock()
		return m.ClearCLICustomPath(ctx, clientID)
	}
	defer m.mu.Unlock()
	if m.SetPathErr != nil {
		return cliStatus{}, m.SetPathErr
	}
	if m.SetPathResult != nil {
		return cloneCLIStatus(*m.SetPathResult), nil
	}
	i := m.statusIndex(clientID)
	if i < 0 {
		return cliStatus{}, fmt.Errorf("invalid CLI client name %q", clientID)
	}
	path, err := resolveCLIAbsoluteCustomPath(path)
	if err != nil {
		return cliStatus{}, err
	}
	status := m.Statuses[i]
	if status.Source != cliSourceCustom && status.CustomPath == "" {
		if m.nonCustomPaths == nil {
			m.nonCustomPaths = make(map[string]cliStatus)
		}
		m.nonCustomPaths[status.ID] = cloneCLIStatus(status)
	}
	status.CustomPath = path
	status.Path = path
	status.ResolvedPath = path
	status.Source = cliSourceCustom
	status.SourceDetail = "Custom path"
	status.Installed = true
	status.Compatibility = cliCompatCompatible
	status.UpdateCommand = ""
	status.UpdateAvailable = isNewerVersion(status.Version, status.LatestVersion)
	status.Error = ""
	status.Warning = ""
	m.Statuses[i] = status
	return cloneCLIStatus(status), nil
}

func (m *mockCLIManagerService) ClearCLICustomPath(_ context.Context, clientID string) (cliStatus, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ClearCalls = append(m.ClearCalls, clientID)
	if m.SetPathErr != nil {
		return cliStatus{}, m.SetPathErr
	}
	if m.SetPathResult != nil {
		return cloneCLIStatus(*m.SetPathResult), nil
	}
	i := m.statusIndex(clientID)
	if i < 0 {
		return cliStatus{}, fmt.Errorf("unknown CLI client %q", clientID)
	}
	status := m.Statuses[i]
	if status.Source == cliSourceCustom || status.CustomPath != "" {
		fallback, ok := m.nonCustomPaths[status.ID]
		if !ok {
			fallback = cliStatus{
				ID: status.ID, Name: status.Name, BinaryName: status.BinaryName,
				Source: cliSourceNone, Compatibility: cliCompatMissing,
				ManagedInstalled: status.ManagedInstalled, CanManageInstall: status.CanManageInstall,
				LaunchEnvNotes: status.LaunchEnvNotes,
			}
		}
		fallback.LatestVersion = status.LatestVersion
		fallback.CheckedAt = status.CheckedAt
		fallback.CheckError = status.CheckError
		fallback.UpdateAvailable = fallback.Installed && isNewerVersion(fallback.Version, fallback.LatestVersion)
		m.Statuses[i] = fallback
		delete(m.nonCustomPaths, status.ID)
		status = fallback
	}
	return cloneCLIStatus(status), nil
}

// statusIndex requires m.mu to be held.
func (m *mockCLIManagerService) statusIndex(clientID string) int {
	id := normalizeCLIID(clientID)
	if !isValidCLIID(id) {
		return -1
	}
	return slices.IndexFunc(m.Statuses, func(status cliStatus) bool {
		return status.ID == id
	})
}
