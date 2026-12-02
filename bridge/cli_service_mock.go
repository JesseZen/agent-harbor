package main

import (
	"context"
	"maps"
	"slices"
	"sync"
	"time"
)

// mockCLIManagerService scripts CLI client probing, update checks, plan
// construction, custom path overrides, and background job transitions without
// mutating host binaries or spawning Herdr tabs.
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

	ProbeCalls   int
	CheckCalls   int
	ForceChecks  int
	StartCalls   []string
	FocusCalls   []string
	CancelCalls  []string
	SetPathCalls []string
	ClearCalls   []string
}

var _ cliManagerService = (*mockCLIManagerService)(nil)

func (m *mockCLIManagerService) ProbeCLIClients(context.Context) []cliStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ProbeCalls++
	return slices.Clone(m.Statuses)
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
		return slices.Clone(m.Checked), nil
	}
	return slices.Clone(m.Statuses), nil
}

func (m *mockCLIManagerService) BuildCLIUpdatePlan(st cliStatus, preferManaged bool, installSource string) (cliUpdatePlan, error) {
	if installSource == "" {
		installSource = cliInstallSourceOfficial
	}
	return buildCLIUpdatePlanWithSource(st, preferManaged, installSource)
}

func (m *mockCLIManagerService) StartCLIUpdate(_ context.Context, plan cliUpdatePlan) (cliUpdateJob, error) {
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
	if m.Jobs == nil {
		m.Jobs = map[string]cliUpdateJob{}
	}
	now := time.Now().UTC()
	job := cliUpdateJob{
		JobID:              "job-1",
		ClientID:           plan.ClientID,
		ClientName:         plan.ClientName,
		FromVersion:        plan.CurrentVersion,
		TargetVersion:      plan.TargetVersion,
		Source:             plan.Source,
		InstallSource:      plan.InstallSource,
		ExpectedCustomPath: plan.ExpectedCustomPath,
		Method:             plan.Method,
		DisplayCommand:     plan.DisplayCommand,
		Status:             cliJobStatusRunning,
		Stage:              cliStageDownloading,
		Downloaded:         42 * 1024 * 1024,
		TotalBytes:         100 * 1024 * 1024,
		Percent:            42,
		SpeedBPS:           12 * 1024 * 1024,
		TabID:              "tab-bg-1",
		LogTail:            []string{"Downloading release archive…"},
		StartedAt:          now.Add(-4 * time.Second),
		UpdatedAt:          now,
	}
	m.Jobs[plan.ClientID] = job
	return job, nil
}

func (m *mockCLIManagerService) ListCLIJobs() map[string]cliUpdateJob {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.Jobs) == 0 {
		return map[string]cliUpdateJob{}
	}
	return maps.Clone(m.Jobs)
}

func (m *mockCLIManagerService) FocusCLIJob(clientID, _ string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.FocusCalls = append(m.FocusCalls, clientID)
	return m.FocusErr
}

func (m *mockCLIManagerService) CancelCLIJob(clientID, _ string) (cliUpdateJob, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.CancelCalls = append(m.CancelCalls, clientID)
	if m.CancelErr != nil {
		return cliUpdateJob{}, m.CancelErr
	}
	job := m.Jobs[clientID]
	job.Status = cliJobStatusCancelled
	job.Stage = "cancelled"
	now := time.Now().UTC()
	job.FinishedAt = &now
	if m.Jobs == nil {
		m.Jobs = map[string]cliUpdateJob{}
	}
	m.Jobs[clientID] = job
	return job, nil
}

func (m *mockCLIManagerService) SetCLICustomPath(_ context.Context, clientID, path string) (cliStatus, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.SetPathCalls = append(m.SetPathCalls, clientID+"="+path)
	if m.SetPathErr != nil {
		return cliStatus{}, m.SetPathErr
	}
	if m.SetPathResult != nil {
		return *m.SetPathResult, nil
	}
	return cliStatus{ID: clientID, CustomPath: path, Source: cliSourceCustom, Installed: true}, nil
}

func (m *mockCLIManagerService) ClearCLICustomPath(_ context.Context, clientID string) (cliStatus, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ClearCalls = append(m.ClearCalls, clientID)
	if m.SetPathErr != nil {
		return cliStatus{}, m.SetPathErr
	}
	if m.SetPathResult != nil {
		return *m.SetPathResult, nil
	}
	return cliStatus{ID: clientID}, nil
}
