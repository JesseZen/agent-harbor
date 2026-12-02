package main

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"
)

// cliManagerService isolates CLI client probing, update planning, custom path
// persistence, and background install/update job lifecycle from Bubble Tea UI.
type cliManagerService interface {
	ProbeCLIClients(ctx context.Context) []cliStatus
	CheckCLIUpdates(ctx context.Context, force bool) ([]cliStatus, error)
	BuildCLIUpdatePlan(st cliStatus, preferManaged bool, installSource string) (cliUpdatePlan, error)
	StartCLIUpdate(ctx context.Context, plan cliUpdatePlan) (cliUpdateJob, error)
	ListCLIJobs() map[string]cliUpdateJob
	FocusCLIJob(clientID, jobID string) error
	CancelCLIJob(clientID, jobID string) (cliUpdateJob, error)
	SetCLICustomPath(ctx context.Context, clientID, path string) (cliStatus, error)
	ClearCLICustomPath(ctx context.Context, clientID string) (cliStatus, error)
}

var _ cliManagerService = harborService{}

func (harborService) ProbeCLIClients(ctx context.Context) []cliStatus {
	return cloneCLIStatuses(probeAllCLIClients(ctx, os.Environ()))
}

func (harborService) CheckCLIUpdates(ctx context.Context, force bool) ([]cliStatus, error) {
	statuses, err := checkCLIUpdates(ctx, "", os.Environ(), force)
	return cloneCLIStatuses(statuses), err
}

func (harborService) BuildCLIUpdatePlan(st cliStatus, preferManaged bool, installSource string) (cliUpdatePlan, error) {
	plan, err := buildCLIUpdatePlanWithSource(st, preferManaged, installSource)
	return cloneCLIUpdatePlan(plan), err
}

func (harborService) StartCLIUpdate(ctx context.Context, plan cliUpdatePlan) (cliUpdateJob, error) {
	job, err := startCLIUpdateJob(ctx, cloneCLIUpdatePlan(plan))
	return cloneCLIJob(job), err
}

func (harborService) ListCLIJobs() map[string]cliUpdateJob {
	root, err := bridgeHome()
	if err != nil {
		return map[string]cliUpdateJob{}
	}
	return cloneCLIJobs(listCLIUpdateJobs(root))
}

func (harborService) FocusCLIJob(clientID, jobID string) error {
	return focusCLIUpdateJob(clientID, jobID)
}

func (harborService) CancelCLIJob(clientID, jobID string) (cliUpdateJob, error) {
	job, err := cancelCLIUpdateJob(clientID, jobID)
	return cloneCLIJob(job), err
}

func (service harborService) SetCLICustomPath(ctx context.Context, clientID, path string) (cliStatus, error) {
	if strings.TrimSpace(path) == "" {
		return service.ClearCLICustomPath(ctx, clientID)
	}
	status, err := setCLICustomPathWithLookup(ctx, clientID, path, findCLIAdapter)
	return cloneCLIStatus(status), err
}

func (harborService) ClearCLICustomPath(ctx context.Context, clientID string) (cliStatus, error) {
	status, err := clearCLICustomPath(ctx, clientID)
	return cloneCLIStatus(status), err
}

func cloneCLIStatus(status cliStatus) cliStatus {
	if status.Capabilities != nil {
		caps := *status.Capabilities
		status.Capabilities = &caps
	}
	if status.CheckedAt != nil {
		checkedAt := *status.CheckedAt
		status.CheckedAt = &checkedAt
	}
	return status
}

func cloneCLIStatuses(statuses []cliStatus) []cliStatus {
	out := slices.Clone(statuses)
	for i, status := range out {
		out[i] = cloneCLIStatus(status)
	}
	return out
}

func cloneCLIJob(job cliUpdateJob) cliUpdateJob {
	job.Command = slices.Clone(job.Command)
	job.Env = slices.Clone(job.Env)
	job.LogTail = slices.Clone(job.LogTail)
	if job.FinishedAt != nil {
		finishedAt := *job.FinishedAt
		job.FinishedAt = &finishedAt
	}
	return job
}

func cloneCLIJobs(jobs map[string]cliUpdateJob) map[string]cliUpdateJob {
	out := make(map[string]cliUpdateJob, len(jobs))
	for id, job := range jobs {
		out[id] = cloneCLIJob(job)
	}
	return out
}

func cloneCLIUpdatePlan(plan cliUpdatePlan) cliUpdatePlan {
	plan.Command = slices.Clone(plan.Command)
	plan.Env = slices.Clone(plan.Env)
	return plan
}

type cliManagedStageItem struct {
	Key   string
	Label string
}

var cliManagedStages = []cliManagedStageItem{
	{Key: cliStageDownloading, Label: "Download release archive"},
	{Key: cliStageVerifying, Label: "Verify SHA-256 checksum"},
	{Key: cliStageExtracting, Label: "Extract & probe executable"},
	{Key: cliStageActivating, Label: "Activate Harbor-managed binary"},
}

type cliJobProgress struct {
	Fraction   float64
	Role       string
	Meta       string
	StageIndex int
}

// summarizeCLIJobProgress derives normalized [0, 1] progress, palette role, and
// metadata text for uiProgressBar from a cliUpdateJob snapshot.
func summarizeCLIJobProgress(job cliUpdateJob) cliJobProgress {
	stageIdx := cliManagedStageOrdinal(job.Stage, job.Status)
	role := "brand"
	switch job.Status {
	case cliJobStatusSucceeded:
		role = "ok"
	case cliJobStatusFailed:
		role = "bad"
	case cliJobStatusCancelled:
		role = "warn"
	}

	// Percent is an integer in persisted jobs. Zero or negative values can
	// fall back to byte counts or a managed stage.
	downloaded := max(0, job.Downloaded)
	if job.TotalBytes > 0 {
		downloaded = min(downloaded, job.TotalBytes)
	}
	done := min(len(cliManagedStages), max(0, stageIdx))
	var frac float64
	switch {
	case job.Status == cliJobStatusSucceeded:
		frac = 1.0
	case job.Percent > 0:
		frac = float64(min(100, job.Percent)) / 100
	case downloaded > 0 && job.TotalBytes > 0:
		frac = float64(downloaded) / float64(job.TotalBytes)
	case job.Method == "managed" && len(cliManagedStages) > 0:
		frac = float64(done) / float64(len(cliManagedStages))
	}

	var meta string
	if job.TotalBytes > 0 {
		meta = fmt.Sprintf("%.1f / %.1f MB", float64(downloaded)/(1024*1024), float64(job.TotalBytes)/(1024*1024))
		if job.SpeedBPS > 0 && job.Status == cliJobStatusRunning {
			meta += fmt.Sprintf(" · %.1f MB/s", float64(job.SpeedBPS)/(1024*1024))
		}
	} else if job.Method == "managed" {
		meta = fmt.Sprintf("%d/%d", done, len(cliManagedStages))
	} else if job.Status == cliJobStatusRunning && job.Percent <= 0 {
		meta = firstNonEmpty(job.Stage, "running")
	}

	return cliJobProgress{
		Fraction:   frac,
		Role:       role,
		Meta:       meta,
		StageIndex: stageIdx,
	}
}

func cliManagedStageOrdinal(stage, status string) int {
	if status == cliJobStatusSucceeded || stage == cliStageDone {
		return len(cliManagedStages)
	}
	switch stage {
	case cliStageActivating:
		return 3
	case cliStageExtracting:
		return 2
	case cliStageVerifying:
		return 1
	default:
		return 0
	}
}

type cliJobsPollDiff struct {
	Reprobe     bool
	Notice      string
	NoticeIsErr bool
}

// reconcileCLIJobsPoll compares previous and freshly polled CLI jobs to detect
// running -> terminal transitions that require re-probing installed binaries.
func reconcileCLIJobsPoll(prev, next map[string]cliUpdateJob) cliJobsPollDiff {
	var out cliJobsPollDiff
	for id, job := range next {
		old, hadOld := prev[id]
		if !hadOld || old.JobID != job.JobID || old.Status != cliJobStatusRunning {
			continue
		}
		switch job.Status {
		case cliJobStatusSucceeded:
			if job.Message != "" {
				out.Notice = job.Message
			} else {
				out.Notice = "Updated " + job.ClientName
			}
			out.NoticeIsErr = false
		case cliJobStatusFailed:
			out.Notice = job.ClientName + " update failed: " + job.Error
			out.NoticeIsErr = true
		case cliJobStatusCancelled:
			out.Notice = "Cancelled update for " + job.ClientName
			out.NoticeIsErr = false
		default:
			continue
		}
		out.Reprobe = true
	}
	return out
}

func needsCachedCLIUpdateCheck(statuses []cliStatus, now time.Time) bool {
	for _, st := range statuses {
		if st.CheckedAt == nil || now.Sub(*st.CheckedAt) >= cliUpdateCacheTTL {
			return true
		}
	}
	return false
}

func summarizeCLICheckOutcome(statuses []cliStatus) (string, bool) {
	updates, failed := 0, 0
	for _, st := range statuses {
		if st.UpdateAvailable {
			updates++
		}
		if st.CheckError != "" {
			failed++
		}
	}
	switch {
	case updates > 0 && failed > 0:
		return "Update check complete (some clients failed to check)", false
	case updates > 0:
		return "Update check complete", false
	case failed > 0:
		return "Update check failed for one or more clients", true
	default:
		return "All installed CLI clients are up to date", false
	}
}
