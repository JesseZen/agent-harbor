package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	cliJobStatusRunning   = "running"
	cliJobStatusSucceeded = "succeeded"
	cliJobStatusFailed    = "failed"
	cliJobStatusCancelled = "cancelled"
	cliJobMaxLogLines     = 40
	cliJobIDEnvVar        = "AGENT_HARBOR_CLI_JOB_ID"

	// Shared managed-install stage names between cli_install.go, cli_jobs.go, and app_cli_ui.go.
	cliStageStarting    = "starting"
	cliStageDownloading = "downloading"
	cliStageVerifying   = "verifying"
	cliStageExtracting  = "extracting"
	cliStageActivating  = "activating"
	cliStageRunning     = "running"
	cliStageDone        = "done"
	cliStageCancelled   = "cancelled"
)

var (
	validCLIJobIDPattern   = regexp.MustCompile(`^[0-9a-f]{8,64}$`)
	cliStreamPercentRegexp = regexp.MustCompile(`(?:^|[^0-9])(100|[1-9]?[0-9])(?:\.[0-9]+)?%`)
)

func isValidCLIJobID(id string) bool {
	return validCLIJobIDPattern.MatchString(id)
}

type cliUpdateJob struct {
	JobID              string     `json:"job_id"`
	ClientID           string     `json:"client_id"`
	ClientName         string     `json:"client_name"`
	FromVersion        string     `json:"from_version,omitempty"`
	TargetVersion      string     `json:"target_version,omitempty"`
	Source             cliSource  `json:"source,omitempty"`
	InstallSource      string     `json:"install_source,omitempty"`
	ExpectedCustomPath string     `json:"expected_custom_path,omitempty"`
	Method             string     `json:"method"` // "managed" or "command"
	Command            []string   `json:"command,omitempty"`
	Env                []string   `json:"env,omitempty"`
	DisplayCommand     string     `json:"display_command"`
	Status             string     `json:"status"` // running, succeeded, failed, cancelled
	Stage              string     `json:"stage,omitempty"`
	Claimed            bool       `json:"claimed,omitempty"`
	Downloaded         int64      `json:"downloaded,omitempty"`
	TotalBytes         int64      `json:"total_bytes,omitempty"`
	Percent            int        `json:"percent,omitempty"`
	SpeedBPS           int64      `json:"speed_bps,omitempty"`
	LogTail            []string   `json:"log_tail,omitempty"`
	PID                int        `json:"pid,omitempty"`
	PGID               int        `json:"pgid,omitempty"`
	ChildPGID          int        `json:"child_pgid,omitempty"`
	TabID              string     `json:"tab_id,omitempty"`
	PaneID             string     `json:"pane_id,omitempty"`
	HerdrSocket        string     `json:"herdr_socket,omitempty"`
	InProcess          bool       `json:"in_process,omitempty"`
	StartedAt          time.Time  `json:"started_at"`
	UpdatedAt          time.Time  `json:"updated_at"`
	FinishedAt         *time.Time `json:"finished_at,omitempty"`
	Error              string     `json:"error,omitempty"`
	Message            string     `json:"message,omitempty"`
}

func cliJobsDir(root string) string { return filepath.Join(root, "cli-jobs") }

func cliJobPath(root, clientID string) (string, error) {
	norm := normalizeCLIID(clientID)
	if root == "" || !isValidCLIID(norm) {
		return "", fmt.Errorf("invalid CLI job client id %q", clientID)
	}
	dir := filepath.Clean(cliJobsDir(root))
	p := filepath.Join(dir, norm+".json")
	rel, err := filepath.Rel(dir, p)
	if err != nil || strings.HasPrefix(rel, "..") || strings.ContainsRune(rel, filepath.Separator) {
		return "", fmt.Errorf("CLI job path escapes job store: %q", clientID)
	}
	return p, nil
}

func cliJobLockPath(root, clientID string) (string, error) {
	norm := normalizeCLIID(clientID)
	if root == "" || !isValidCLIID(norm) {
		return "", fmt.Errorf("invalid CLI job client id %q", clientID)
	}
	return filepath.Join(cliJobsDir(root), norm+".lock"), nil
}

func cliJobRunningLockPath(root, clientID string) (string, error) {
	norm := normalizeCLIID(clientID)
	if root == "" || !isValidCLIID(norm) {
		return "", fmt.Errorf("invalid CLI job client id %q", clientID)
	}
	return filepath.Join(cliJobsDir(root), norm+".running.lock"), nil
}

// Acquire a shared OS flock held for the entire lifetime of a claimed runner process.
func acquireCLIJobRunningLease(root, clientID string) (*os.File, error) {
	lockPath, err := cliJobRunningLockPath(root, clientID)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(lockPath), 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_SH); err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

// Non-blocking check whether a claimed runner still holds its kernel flock lease.
func cliJobLeaseActive(root, clientID string) bool {
	lockPath, err := cliJobRunningLockPath(root, clientID)
	if err != nil {
		return false
	}
	f, err := os.OpenFile(lockPath, os.O_RDWR, 0600)
	if err != nil {
		return false
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return true // Shared lease is actively held by a live runner!
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return false
}

func withCLIJobLock(root, clientID string, fn func() error) error {
	lockPath, err := cliJobLockPath(root, clientID)
	if err != nil {
		return err
	}
	return withCLIFileLock(lockPath, fn)
}

// Track in-process fallback job cancel functions (when running outside managed Herdr).
var (
	localCLIJobsMu sync.Mutex
	localCLIJobs   = map[string]struct {
		jobID  string
		cancel context.CancelFunc
	}{}
)

func readCLIUpdateJobRaw(root, clientID string) (cliUpdateJob, bool) {
	path, err := cliJobPath(root, clientID)
	if err != nil {
		return cliUpdateJob{}, false
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return cliUpdateJob{}, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return cliUpdateJob{}, false
	}
	var job cliUpdateJob
	if err := json.Unmarshal(data, &job); err != nil || !isValidCLIJobID(job.JobID) || normalizeCLIID(job.ClientID) != normalizeCLIID(clientID) {
		return cliUpdateJob{}, false
	}
	return job, true
}

func readCLIUpdateJob(root, clientID string) (cliUpdateJob, bool) {
	var job cliUpdateJob
	var ok bool
	_ = withCLIJobLock(root, clientID, func() error {
		job, ok = readCLIUpdateJobRaw(root, clientID)
		if ok {
			job = reconcileCLIJobLivenessLocked(root, job)
		}
		return nil
	})
	return job, ok
}

func listCLIUpdateJobs(root string) map[string]cliUpdateJob {
	out := map[string]cliUpdateJob{}
	if root == "" {
		return out
	}
	entries, err := os.ReadDir(cliJobsDir(root))
	if err != nil {
		return out
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		id := strings.TrimSuffix(e.Name(), ".json")
		if !isValidCLIID(id) {
			continue
		}
		if job, ok := readCLIUpdateJob(root, id); ok {
			out[job.ClientID] = job
		}
	}
	return out
}

func writeCLIUpdateJobLocked(root string, job cliUpdateJob) error {
	if err := ensureHome(root); err != nil {
		return err
	}
	if err := os.MkdirAll(cliJobsDir(root), 0700); err != nil {
		return err
	}
	path, err := cliJobPath(root, job.ClientID)
	if err != nil {
		return err
	}
	job.UpdatedAt = time.Now().UTC()
	data, err := json.MarshalIndent(job, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return writePrivate(path, data)
}

func processGroupAlive(pgid int) bool {
	if pgid <= 1 {
		return false
	}
	err := syscall.Kill(-pgid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// Verify whether a recorded PID still belongs to the exact Harbor CLI job
// (protecting against PID reuse before liveness reconciliation or signaling).
func cliJobProcessMatches(pid int, jobID string, inProcess bool) processEvidence {
	if pid <= 1 {
		return processEvidenceGone
	}
	if inProcess {
		if pid == os.Getpid() {
			return processEvidenceMatches
		}
		return processEvidenceGone
	}
	if !processAlive(pid) {
		return processEvidenceGone
	}
	facts, err := readProcessFacts(pid)
	if err != nil {
		if errors.Is(err, errProcessGone) {
			return processEvidenceGone
		}
		return processEvidenceUnreadable
	}
	if facts.Variables[cliJobIDEnvVar] == jobID {
		return processEvidenceMatches
	}
	return processEvidenceGone
}

func reconcileCLIJobLivenessLocked(root string, job cliUpdateJob) cliUpdateJob {
	if job.Status != cliJobStatusRunning {
		return job
	}
	// If a claimed runner holds its kernel flock lease, it is 100% alive even during quiet downloads.
	if job.Claimed && cliJobLeaseActive(root, job.ClientID) {
		return job
	}
	if job.PID > 0 {
		ev := cliJobProcessMatches(job.PID, job.JobID, job.InProcess)
		if ev == processEvidenceGone && time.Since(job.UpdatedAt) > 2*time.Second {
			now := time.Now().UTC()
			job.Status = cliJobStatusFailed
			job.FinishedAt = &now
			if job.Error == "" {
				job.Error = "update process exited unexpectedly"
			}
			_ = writeCLIUpdateJobLocked(root, job)
			return job
		}
		return job
	}
	// Allow generous shell startup time (30s) before declaring an unclaimed Herdr tab dead.
	if !job.InProcess && time.Since(job.StartedAt) > 30*time.Second {
		now := time.Now().UTC()
		job.Status = cliJobStatusFailed
		job.FinishedAt = &now
		job.Error = "background update tab did not start"
		_ = writeCLIUpdateJobLocked(root, job)
	}
	return job
}

// POSIX single-quote an argument for safe submission through Herdr's shell-joined `pane run`.
func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func buildHerdrShellCommand(envPairs []string, argv []string) string {
	parts := make([]string, 0, len(envPairs)+len(argv)+1)
	if len(envPairs) > 0 {
		parts = append(parts, "env")
		for _, kv := range envPairs {
			parts = append(parts, shellSingleQuote(kv))
		}
	}
	for _, arg := range argv {
		parts = append(parts, shellSingleQuote(arg))
	}
	return strings.Join(parts, " ")
}

// Start a reviewed CLI update job. Inside a managed Herdr workspace this spawns
// a non-focused background Herdr tab running `agent-harbor cli _run-job ...` so
// closing the Harbor popup never interrupts or orphans the update. Outside Herdr,
// it runs in-process with a cancellable context and live progress updates.
func startCLIUpdateJob(ctx context.Context, expectedPlan cliUpdatePlan) (cliUpdateJob, error) {
	_, plan, err := verifyReviewedCLIUpdatePlan(ctx, expectedPlan)
	if err != nil {
		return cliUpdateJob{}, err
	}
	root, err := bridgeHome()
	if err != nil {
		return cliUpdateJob{}, err
	}
	if err := ensureHome(root); err != nil {
		return cliUpdateJob{}, err
	}

	// Check whether we are inside a managed Herdr workspace BEFORE reserving the job.
	herdrCLI, herdrErr := resolveManagedHerdrCLI()
	inManagedHerdr := herdrErr == nil

	now := time.Now().UTC()
	job := cliUpdateJob{
		JobID:              randomHexToken(8),
		ClientID:           plan.ClientID,
		ClientName:         plan.ClientName,
		FromVersion:        plan.CurrentVersion,
		TargetVersion:      plan.TargetVersion,
		Source:             plan.Source,
		InstallSource:      plan.InstallSource,
		ExpectedCustomPath: plan.ExpectedCustomPath,
		Method:             plan.Method,
		Command:            append([]string(nil), plan.Command...),
		Env:                append([]string(nil), plan.Env...),
		DisplayCommand:     plan.DisplayCommand,
		Status:             cliJobStatusRunning,
		Stage:              cliStageStarting,
		LogTail:            []string{"Starting: " + plan.DisplayCommand},
		StartedAt:          now,
		UpdatedAt:          now,
	}

	// Atomically reserve the per-client job slot under an interprocess lock.
	var alreadyRunning cliUpdateJob
	var hasAlready bool
	reserveErr := withCLIJobLock(root, plan.ClientID, func() error {
		if existing, ok := readCLIUpdateJobRaw(root, plan.ClientID); ok {
			existing = reconcileCLIJobLivenessLocked(root, existing)
			if existing.Status == cliJobStatusRunning || cliJobLeaseActive(root, plan.ClientID) {
				alreadyRunning = existing
				hasAlready = true
				return fmt.Errorf("an update for %s is already running", plan.ClientName)
			}
		}
		if !inManagedHerdr {
			job.InProcess = true
			job.PID = os.Getpid()
		}
		return writeCLIUpdateJobLocked(root, job)
	})
	if reserveErr != nil {
		if hasAlready {
			return alreadyRunning, reserveErr
		}
		return cliUpdateJob{}, reserveErr
	}

	failReservation := func(cause error) (cliUpdateJob, error) {
		_ = withCLIJobLock(root, plan.ClientID, func() error {
			if cur, ok := readCLIUpdateJobRaw(root, plan.ClientID); ok && cur.JobID == job.JobID {
				t := time.Now().UTC()
				cur.Status = cliJobStatusFailed
				cur.FinishedAt = &t
				cur.Error = cause.Error()
				_ = writeCLIUpdateJobLocked(root, cur)
			}
			return nil
		})
		return cliUpdateJob{}, cause
	}

	// Inside managed Herdr: MUST hand off to a background Herdr tab — never silently fall
	// back to an in-process goroutine that closing the popup would kill!
	if inManagedHerdr {
		binary, binErr := resolvedExecutable()
		if binErr != nil || binary == "" {
			return failReservation(fmt.Errorf("could not locate agent-harbor executable for background tab: %v", binErr))
		}
		tabID, paneID, spawnErr := openBackgroundUpdateTab(herdrCLI, "Update "+plan.ClientName)
		if spawnErr != nil {
			return failReservation(fmt.Errorf("could not create background Herdr update tab: %w", spawnErr))
		}
		job.TabID = tabID
		job.PaneID = paneID
		job.HerdrSocket = herdrCLI.Socket
		if err := withCLIJobLock(root, plan.ClientID, func() error {
			cur, ok := readCLIUpdateJobRaw(root, plan.ClientID)
			if !ok || cur.JobID != job.JobID || cur.Status != cliJobStatusRunning {
				return errors.New("update job was cancelled before launch")
			}
			cur.TabID = tabID
			cur.PaneID = paneID
			cur.HerdrSocket = herdrCLI.Socket
			job = cur
			return writeCLIUpdateJobLocked(root, cur)
		}); err != nil {
			_ = closeManagedUpdateTab(herdrCLI, tabID)
			return cliUpdateJob{}, err
		}

		// Herdr 0.9.5 joins `pane run` args with spaces and submits to the shell, so
		// pass ONE safely POSIX-quoted command string carrying AGENT_HARBOR_CLI_JOB_ID.
		quotedCmd := buildHerdrShellCommand(
			[]string{cliJobIDEnvVar + "=" + job.JobID},
			[]string{binary, "cli", "_run-job", job.ClientID, job.JobID, "--state", root},
		)
		if _, runErr := runManagedHerdr(herdrCLI, "pane", "run", paneID, quotedCmd); runErr != nil {
			_ = closeManagedUpdateTab(herdrCLI, tabID)
			return failReservation(fmt.Errorf("could not start update in background Herdr tab: %w", runErr))
		}
		return job, nil
	}

	// Fallback strictly outside managed Herdr: run in-process with real context cancellation + PGID cleanup.
	runCtx, cancel := context.WithCancel(context.Background())
	localCLIJobsMu.Lock()
	if prev, ok := localCLIJobs[job.ClientID]; ok {
		prev.cancel()
	}
	localCLIJobs[job.ClientID] = struct {
		jobID  string
		cancel context.CancelFunc
	}{jobID: job.JobID, cancel: cancel}
	localCLIJobsMu.Unlock()

	go func() {
		defer func() {
			cancel()
			localCLIJobsMu.Lock()
			if cur, ok := localCLIJobs[job.ClientID]; ok && cur.jobID == job.JobID {
				delete(localCLIJobs, job.ClientID)
			}
			localCLIJobsMu.Unlock()
		}()
		_ = runCLIUpdateJob(runCtx, root, job.ClientID, job.JobID, io.Discard, false)
	}()
	return job, nil
}

func openBackgroundUpdateTab(cli managedHerdrCLI, label string) (string, string, error) {
	out, err := runManagedHerdr(cli, "tab", "create", "--label", label, "--no-focus")
	if err != nil {
		return "", "", err
	}
	// Herdr 0.9.5 returns `result.tab_id` and `result.root_pane` (also accept nested shapes).
	var resp struct {
		Result struct {
			TabID    string `json:"tab_id"`
			RootPane string `json:"root_pane"`
			PaneID   string `json:"pane_id"`
			Tab      struct {
				TabID    string `json:"tab_id"`
				ID       string `json:"id"`
				RootPane string `json:"root_pane"`
				PaneID   string `json:"pane_id"`
			} `json:"tab"`
			Pane struct {
				PaneID string `json:"pane_id"`
				TabID  string `json:"tab_id"`
			} `json:"pane"`
		} `json:"result"`
	}
	_ = json.Unmarshal(out, &resp)
	tabID := firstNonEmpty(resp.Result.TabID, resp.Result.Tab.TabID, resp.Result.Tab.ID, resp.Result.Pane.TabID)
	paneID := firstNonEmpty(resp.Result.RootPane, resp.Result.PaneID, resp.Result.Tab.RootPane, resp.Result.Tab.PaneID, resp.Result.Pane.PaneID)

	if tabID == "" {
		return "", "", errors.New("Herdr did not return created tab_id")
	}
	// Fallback lookup strictly requires matching `p.TabID == tabID` so we NEVER target another tab's pane.
	if paneID == "" {
		var after struct {
			Panes []struct {
				PaneID string `json:"pane_id"`
				TabID  string `json:"tab_id"`
			} `json:"panes"`
		}
		if err := agentRPC(cli.Socket, "pane.list", map[string]any{}, &after); err == nil {
			for _, p := range after.Panes {
				if p.TabID == tabID && p.PaneID != "" {
					paneID = p.PaneID
					break
				}
			}
		}
	}
	if paneID == "" {
		_ = closeManagedUpdateTab(cli, tabID)
		return "", "", fmt.Errorf("Herdr did not return a pane belonging to update tab %s", tabID)
	}
	return tabID, paneID, nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func closeManagedUpdateTab(cli managedHerdrCLI, tabID string) error {
	if tabID == "" {
		return nil
	}
	_, err := runManagedHerdr(cli, "tab", "close", tabID)
	return err
}

func focusCLIUpdateJob(clientID, expectedJobID string) error {
	root, err := bridgeHome()
	if err != nil {
		return err
	}
	job, ok := readCLIUpdateJob(root, clientID)
	if !ok || job.TabID == "" {
		return errors.New("no background update tab is available for this client")
	}
	if expectedJobID != "" && job.JobID != expectedJobID {
		return errors.New("background update job has been superseded")
	}
	cli, err := resolveManagedHerdrCLI()
	if err != nil {
		return err
	}
	if job.HerdrSocket != "" && job.HerdrSocket != cli.Socket {
		return errors.New("background update tab belongs to a different workspace")
	}
	// When invoked from inside a Harbor popup (`ah ui`), defer pane focus via `_focus`
	// until after the popup process exits (`tea.Quit`) — preventing Herdr's
	// "Action rejected: popup already open" error on subsequent popup openings!
	inPopup := os.Getenv("HERDR_PLUGIN_ENTRYPOINT_ID") != "" || os.Getenv("HERDR_ACTIVE_PANE_ID") != ""
	if inPopup && job.PaneID != "" {
		var paneRes struct {
			Pane struct {
				ID       string `json:"pane_id"`
				Terminal string `json:"terminal_id"`
			} `json:"pane"`
		}
		if err := agentRPC(cli.Socket, "pane.get", map[string]any{"pane_id": job.PaneID}, &paneRes); err == nil && paneRes.Pane.ID == job.PaneID && paneRes.Pane.Terminal != "" {
			return focusPaneAfterPopup(cli.Socket, socketIdentity(cli.Socket), job.PaneID, paneRes.Pane.Terminal)
		}
	}
	if _, err := runManagedHerdr(cli, "tab", "focus", job.TabID); err != nil {
		return fmt.Errorf("could not focus update tab: %w", err)
	}
	return nil
}

func terminateProcessGroupBounded(pgid int) {
	if pgid <= 1 || pgid == syscall.Getpgrp() {
		return
	}
	_ = syscall.Kill(-pgid, syscall.SIGTERM)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && processGroupAlive(pgid) {
		time.Sleep(50 * time.Millisecond)
	}
	if processGroupAlive(pgid) {
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
	}
}

func cancelCLIUpdateJob(clientID, expectedJobID string) (cliUpdateJob, error) {
	root, err := bridgeHome()
	if err != nil {
		return cliUpdateJob{}, err
	}
	var job cliUpdateJob
	var alreadyCancelled bool
	err = withCLIJobLock(root, clientID, func() error {
		cur, ok := readCLIUpdateJobRaw(root, clientID)
		if !ok {
			return errors.New("no update job found")
		}
		cur = reconcileCLIJobLivenessLocked(root, cur)
		if expectedJobID != "" && cur.JobID != expectedJobID {
			return errors.New("update job has already been superseded")
		}
		if cur.Status == cliJobStatusCancelled {
			job = cur
			alreadyCancelled = true
			return nil
		}
		if cur.Status != cliJobStatusRunning {
			return errors.New("no running update job found")
		}
		now := time.Now().UTC()
		cur.Status = cliJobStatusCancelled
		cur.Stage = cliStageCancelled
		cur.FinishedAt = &now
		cur.Message = "Update cancelled"
		cur.LogTail = appendJobLog(cur.LogTail, "Cancelled by user.")
		if err := writeCLIUpdateJobLocked(root, cur); err != nil {
			return err
		}
		job = cur
		return nil
	})
	if err != nil || alreadyCancelled {
		return job, err
	}

	// Status is already `cancelled` (so the runner will not overwrite it with `failed`),
	// and startCLIUpdateJob checks `cliJobLeaseActive` so no retry can overlap before exit.
	localCLIJobsMu.Lock()
	localEntry, hasLocal := localCLIJobs[job.ClientID]
	localCLIJobsMu.Unlock()
	if hasLocal && localEntry.jobID == job.JobID {
		localEntry.cancel()
	}
	if !job.InProcess && job.PGID > 1 && job.PGID != syscall.Getpgrp() {
		if cliJobProcessMatches(job.PID, job.JobID, false) == processEvidenceMatches {
			terminateProcessGroupBounded(job.PGID)
		}
	}
	if job.ChildPGID > 1 && job.ChildPGID != syscall.Getpgrp() {
		if cliJobProcessMatches(job.ChildPGID, job.JobID, false) == processEvidenceMatches {
			terminateProcessGroupBounded(job.ChildPGID)
		}
	}

	if job.TabID != "" {
		if cli, err := resolveManagedHerdrCLI(); err == nil && (job.HerdrSocket == "" || job.HerdrSocket == cli.Socket) {
			_ = closeManagedUpdateTab(cli, job.TabID)
		}
	}
	return job, nil
}

func appendJobLog(tail []string, line string) []string {
	line = strings.TrimSpace(cleanUI(line))
	if line == "" {
		return tail
	}
	if len(line) > 240 {
		line = line[:240] + "…"
	}
	tail = append(tail, line)
	if len(tail) > cliJobMaxLogLines {
		tail = tail[len(tail)-cliJobMaxLogLines:]
	}
	return tail
}

// Entry point invoked inside the background Herdr tab (`agent-harbor cli _run-job ...`)
// and by the in-process fallback. Claims the job atomically (single-use), streams progress,
// auto-closes its Herdr tab on success, and leaves the tab open on failure for inspection.
func runCLIUpdateJob(ctx context.Context, root, clientID, jobID string, termOut io.Writer, autoCloseTab bool) error {
	if termOut == nil {
		termOut = os.Stdout
	}
	if !isValidCLIID(normalizeCLIID(clientID)) || !isValidCLIJobID(jobID) {
		return errors.New("invalid CLI update job identifier")
	}
	if root == "" || !filepath.IsAbs(root) {
		return errors.New("update job requires an absolute state directory")
	}

	// Cancel context cleanly when the runner receives SIGTERM/SIGINT/SIGHUP.
	sigCtx, stopSignals := signal.NotifyContext(ctx, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	defer stopSignals()
	ctx = sigCtx

	// Hold kernel shared flock lease for the entire runner lifetime so liveness
	// reconciliation never falsely marks a quiet download/install as dead.
	leaseFile, leaseErr := acquireCLIJobRunningLease(root, clientID)
	if leaseErr == nil && leaseFile != nil {
		defer func() {
			_ = syscall.Flock(int(leaseFile.Fd()), syscall.LOCK_UN)
			_ = leaseFile.Close()
		}()
	}

	// Atomically claim the job (single-use) under the per-client lock.
	var job cliUpdateJob
	claimErr := withCLIJobLock(root, clientID, func() error {
		cur, ok := readCLIUpdateJobRaw(root, clientID)
		if !ok || cur.JobID != jobID {
			return errors.New("update job not found or superseded")
		}
		if cur.Status != cliJobStatusRunning {
			return fmt.Errorf("update job is not runnable (status: %s)", cur.Status)
		}
		if cur.Claimed {
			return errors.New("update job has already been claimed")
		}
		cur.Claimed = true
		if !cur.InProcess {
			cur.PID = os.Getpid()
			cur.PGID = syscall.Getpgrp()
		}
		if err := writeCLIUpdateJobLocked(root, cur); err != nil {
			return err
		}
		job = cur
		return nil
	})
	if claimErr != nil {
		return claimErr
	}

	var mu sync.Mutex
	// Conditionally persist progress only while this exact JobID is still `running`.
	saveJob := func() bool {
		mu.Lock()
		snap := job
		mu.Unlock()
		stillActive := false
		_ = withCLIJobLock(root, clientID, func() error {
			cur, ok := readCLIUpdateJobRaw(root, clientID)
			if !ok || cur.JobID != jobID || cur.Status != cliJobStatusRunning {
				return nil
			}
			// Preserve TabID/PaneID/HerdrSocket if set externally while running.
			if snap.TabID == "" && cur.TabID != "" {
				snap.TabID = cur.TabID
				snap.PaneID = cur.PaneID
				snap.HerdrSocket = cur.HerdrSocket
			}
			if writeCLIUpdateJobLocked(root, snap) == nil {
				stillActive = true
			}
			return nil
		})
		return stillActive
	}

	fmt.Fprintf(termOut, "Agent Harbor — Updating %s\n", job.ClientName)
	fmt.Fprintf(termOut, "Action: %s\n\n", job.DisplayCommand)

	var runErr error
	var finalMsg string

	if job.Method == "managed" {
		onProgress := func(p cliDownloadProgress) {
			mu.Lock()
			if p.Stage != "" {
				job.Stage = p.Stage
			}
			if p.Downloaded > 0 || p.TotalBytes > 0 {
				job.Downloaded = p.Downloaded
				job.TotalBytes = p.TotalBytes
				job.SpeedBPS = p.SpeedBPS
				if p.TotalBytes > 0 {
					pct := int(p.Downloaded * 100 / p.TotalBytes)
					if pct > 100 {
						pct = 100
					}
					job.Percent = pct
				}
			}
			if p.LogLine != "" {
				job.LogTail = appendJobLog(job.LogTail, p.LogLine)
				fmt.Fprintf(termOut, "%s\n", p.LogLine)
			} else if p.TotalBytes > 0 {
				fmt.Fprintf(termOut, "\rDownloading %.1f / %.1f MB (%d%%) · %.1f MB/s   ",
					float64(p.Downloaded)/(1024*1024),
					float64(p.TotalBytes)/(1024*1024),
					job.Percent,
					float64(p.SpeedBPS)/(1024*1024))
			}
			mu.Unlock()
			saveJob()
		}
		updated, err := installManagedCLIForJob(ctx, job.ClientID, job.TargetVersion, job.ExpectedCustomPath, jobID, onProgress)
		if err != nil {
			runErr = err
		} else {
			finalMsg = fmt.Sprintf("Installed Harbor-managed %s %s", updated.Name, updated.Version)
		}
	} else {
		if len(job.Command) == 0 {
			runErr = errors.New("no update command configured for job")
		} else {
			// Re-verify the reviewed plan in this execution environment before running!
			reviewed := cliUpdatePlan{
				ClientID:           job.ClientID,
				ClientName:         job.ClientName,
				Source:             job.Source,
				InstallSource:      job.InstallSource,
				ExpectedCustomPath: job.ExpectedCustomPath,
				Method:             job.Method,
				Command:            job.Command,
				Env:                job.Env,
			}
			if _, _, vErr := verifyReviewedCLIUpdatePlan(ctx, reviewed); vErr != nil {
				runErr = vErr
			} else {
				runErr = streamCommandUpdateJob(ctx, &job, &mu, saveJob, termOut)
				if runErr == nil {
					stillRunning := false
					_ = withCLIJobLock(root, clientID, func() error {
						if cur, ok := readCLIUpdateJobRaw(root, clientID); ok && cur.JobID == jobID && cur.Status == cliJobStatusRunning {
							stillRunning = true
						}
						return nil
					})
					if stillRunning {
						clearCLIManagedAndCustomPreference(job.ClientID)
						updated, probeErr := probeCLIClient(context.Background(), job.ClientID, os.Environ())
						if probeErr == nil {
							finalMsg = fmt.Sprintf("Updated %s to %s via %s", updated.Name, orUnknown(updated.Version), job.DisplayCommand)
						} else {
							finalMsg = fmt.Sprintf("Completed %s", job.DisplayCommand)
						}
					}
				}
			}
		}
	}

	// Atomically finalize ONLY if this exact JobID is still `running` (managed
	// activation already finalized to `succeeded` under cliJobLock).
	var finalSnap cliUpdateJob
	var finalized bool
	_ = withCLIJobLock(root, clientID, func() error {
		cur, ok := readCLIUpdateJobRaw(root, clientID)
		if !ok || cur.JobID != jobID {
			finalSnap = cur
			return nil
		}
		if cur.Status == cliJobStatusSucceeded && runErr == nil {
			finalSnap = cur
			finalized = true
			return nil
		}
		if cur.Status != cliJobStatusRunning {
			finalSnap = cur
			return nil
		}
		now := time.Now().UTC()
		mu.Lock()
		job.FinishedAt = &now
		if job.TabID == "" && cur.TabID != "" {
			job.TabID = cur.TabID
			job.PaneID = cur.PaneID
			job.HerdrSocket = cur.HerdrSocket
		}
		if runErr != nil {
			if errors.Is(ctx.Err(), context.Canceled) {
				job.Status = cliJobStatusCancelled
				job.Message = "Update cancelled"
			} else {
				// Preserve job.Stage so the progress UI highlights the exact step that failed!
				job.Status = cliJobStatusFailed
				job.Error = runErr.Error()
				job.LogTail = appendJobLog(job.LogTail, "Error: "+runErr.Error())
			}
		} else {
			job.Status = cliJobStatusSucceeded
			job.Stage = cliStageDone
			job.Percent = 100
			job.Message = finalMsg
			job.LogTail = appendJobLog(job.LogTail, finalMsg)
		}
		finalSnap = job
		mu.Unlock()
		if writeCLIUpdateJobLocked(root, finalSnap) == nil {
			finalized = true
		}
		return nil
	})

	if finalSnap.Status == cliJobStatusCancelled {
		fmt.Fprintf(termOut, "\nUpdate cancelled.\n")
		return nil
	}
	if !finalized {
		return nil
	}
	if finalSnap.Status == cliJobStatusSucceeded {
		fmt.Fprintf(termOut, "\n✓ %s\n", finalSnap.Message)
		if autoCloseTab && finalSnap.TabID != "" {
			time.Sleep(1500 * time.Millisecond)
			if cli, err := resolveManagedHerdrCLI(); err == nil && (finalSnap.HerdrSocket == "" || finalSnap.HerdrSocket == cli.Socket) {
				_ = closeManagedUpdateTab(cli, finalSnap.TabID)
			}
		}
		return nil
	}
	if finalSnap.Status == cliJobStatusFailed {
		fmt.Fprintf(termOut, "\n✗ Update failed: %s\nThis tab stays open so you can inspect the full output.\n", finalSnap.Error)
		return runErr
	}
	return nil
}

// Stream command stdout/stderr with bounded line capture that NEVER deadlocks on arbitrarily long lines.
func streamCommandUpdateJob(ctx context.Context, job *cliUpdateJob, mu *sync.Mutex, saveJob func() bool, termOut io.Writer) error {
	runCtx, cancel := context.WithTimeout(ctx, cliDownloadTimeout)
	defer cancel()

	cmd := exec.CommandContext(runCtx, job.Command[0], job.Command[1:]...)
	cmd.Env = append(append(os.Environ(), job.Env...), cliJobIDEnvVar+"="+job.JobID)
	cmd.WaitDelay = 3 * time.Second
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process != nil && cmd.Process.Pid > 1 {
			go terminateProcessGroupBounded(cmd.Process.Pid)
		}
		return nil
	}

	pr, pw := io.Pipe()
	cmd.Stdout = io.MultiWriter(termOut, pw)
	cmd.Stderr = io.MultiWriter(termOut, pw)

	mu.Lock()
	job.Stage = cliStageRunning
	mu.Unlock()
	saveJob()

	if err := cmd.Start(); err != nil {
		_ = pw.Close()
		_ = pr.Close()
		return err
	}

	childPGID := 0
	if cmd.Process != nil {
		childPGID = cmd.Process.Pid
	}
	mu.Lock()
	if childPGID > 1 {
		job.ChildPGID = childPGID
		if job.InProcess {
			job.PGID = childPGID
		}
	}
	mu.Unlock()
	saveJob()

	doneScan := make(chan struct{})
	go func() {
		defer close(doneScan)
		defer pr.Close()
		reader := bufio.NewReaderSize(pr, 4096)
		var lineBuf []byte
		const maxCapture = 512
		lastWrite := time.Time{}

		flushLine := func() {
			if len(lineBuf) == 0 {
				return
			}
			line := strings.TrimSpace(cleanUI(string(lineBuf)))
			lineBuf = lineBuf[:0]
			if line == "" {
				return
			}
			mu.Lock()
			job.LogTail = appendJobLog(job.LogTail, line)
			if matches := cliStreamPercentRegexp.FindAllStringSubmatch(line, -1); len(matches) > 0 {
				if pct, pErr := strconv.Atoi(matches[len(matches)-1][1]); pErr == nil && pct >= job.Percent && pct <= 100 {
					job.Percent = pct
				}
			}
			mu.Unlock()
			if time.Since(lastWrite) >= 200*time.Millisecond {
				saveJob()
				lastWrite = time.Now()
			}
		}

		buf := make([]byte, 4096)
		for {
			n, readErr := reader.Read(buf)
			for i := 0; i < n; i++ {
				b := buf[i]
				if b == '\n' || b == '\r' {
					flushLine()
				} else if len(lineBuf) < maxCapture {
					lineBuf = append(lineBuf, b)
				}
			}
			if readErr != nil {
				break
			}
		}
		flushLine()
		saveJob()
	}()

	waitErr := cmd.Wait()
	// Ensure no orphaned descendants survive in the child process group after wait returns on cancel/timeout.
	if childPGID > 1 && runCtx.Err() != nil && processGroupAlive(childPGID) {
		terminateProcessGroupBounded(childPGID)
	}
	_ = pw.Close()
	<-doneScan
	if waitErr != nil {
		mu.Lock()
		lastLine := ""
		if len(job.LogTail) > 0 {
			lastLine = job.LogTail[len(job.LogTail)-1]
		}
		mu.Unlock()
		if lastLine != "" {
			return fmt.Errorf("%s failed: %w (%s)", job.DisplayCommand, waitErr, lastLine)
		}
		return fmt.Errorf("%s failed: %w", job.DisplayCommand, waitErr)
	}
	return nil
}
