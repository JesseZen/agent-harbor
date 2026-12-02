package main

import (
	"context"
	"fmt"
	"os"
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

func (harborService) ProbeCLIClients(ctx context.Context) []cliStatus {
	return probeAllCLIClients(ctx, os.Environ())
}

func (harborService) CheckCLIUpdates(ctx context.Context, force bool) ([]cliStatus, error) {
	return checkCLIUpdates(ctx, "", os.Environ(), force)
}

func (harborService) BuildCLIUpdatePlan(st cliStatus, preferManaged bool, installSource string) (cliUpdatePlan, error) {
	if installSource == "" {
		installSource = cliInstallSourceOfficial
	}
	return buildCLIUpdatePlanWithSource(st, preferManaged, installSource)
}

func (harborService) StartCLIUpdate(ctx context.Context, plan cliUpdatePlan) (cliUpdateJob, error) {
	return startCLIUpdateJob(ctx, plan)
}

func (harborService) ListCLIJobs() map[string]cliUpdateJob {
	root, err := bridgeHome()
	if err != nil {
		return map[string]cliUpdateJob{}
	}
	return listCLIUpdateJobs(root)
}

func (harborService) FocusCLIJob(clientID, jobID string) error {
	return focusCLIUpdateJob(clientID, jobID)
}

func (harborService) CancelCLIJob(clientID, jobID string) (cliUpdateJob, error) {
	return cancelCLIUpdateJob(clientID, jobID)
}

func (harborService) SetCLICustomPath(ctx context.Context, clientID, path string) (cliStatus, error) {
	return setCLICustomPath(ctx, clientID, path)
}

func (harborService) ClearCLICustomPath(ctx context.Context, clientID string) (cliStatus, error) {
	return clearCLICustomPath(ctx, clientID)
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

	var frac float64
	switch {
	case job.Status == cliJobStatusSucceeded:
		frac = 1.0
	case job.Percent > 0:
		frac = float64(min(100, max(0, job.Percent))) / 100.0
	case job.Method == "managed" && len(cliManagedStages) > 0:
		frac = float64(min(len(cliManagedStages), max(0, stageIdx))) / float64(len(cliManagedStages))
	}

	var meta string
	if job.TotalBytes > 0 {
		meta = fmt.Sprintf("%.1f / %.1f MB", float64(job.Downloaded)/(1024*1024), float64(job.TotalBytes)/(1024*1024))
		if job.SpeedBPS > 0 && job.Status == cliJobStatusRunning {
			meta += fmt.Sprintf(" · %.1f MB/s", float64(job.SpeedBPS)/(1024*1024))
		}
	} else if job.Method == "managed" {
		done := min(len(cliManagedStages), max(0, stageIdx))
		meta = fmt.Sprintf("%d/%d", done, len(cliManagedStages))
	} else if job.Status == cliJobStatusRunning && job.Percent == 0 {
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
		return 4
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
		if !hadOld || old.Status != cliJobStatusRunning || job.Status == cliJobStatusRunning {
			continue
		}
		out.Reprobe = true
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
		}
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
