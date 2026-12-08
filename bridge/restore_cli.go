package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

func restoreCommand(args []string) error {
	return runRestoreCommand(args, os.Stdin, os.Stdout)
}

func runRestoreCommand(args []string, stdin io.Reader, stdout io.Writer) error {
	opts := restoreOptions{MapDirs: map[string]string{}}
	flags := flag.NewFlagSet("ah restore", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.StringVar(&opts.Snapshot, "snapshot", "latest", "complete snapshot ID or latest")
	flags.StringVar(&opts.Repository, "repo", "", "backup repository URI")
	flags.StringVar(&opts.PasswordFile, "password-file", "", "private repository password file")
	passwordStdin := flags.Bool("password-stdin", false, "read the repository password from stdin")
	flags.BoolVar(&opts.SavePassword, "save-password", false, "save the supplied password in the workspace")
	flags.StringVar(&opts.RcloneConfig, "rclone-config", "", "rclone configuration file")
	backupOCITokenFileFlag(flags, func(path string) { opts.OCITokenFile = path })
	flags.BoolVar(&opts.SaveOCITokenFile, "save-oci-token-file", false, "save the supplied token file path for the restored OCI repository")
	flags.Func("map-dir", "map an old directory to a new one (OLD=NEW, repeatable)", func(value string) error {
		old, newDir, ok := strings.Cut(value, "=")
		if !ok || !cleanRestorePath(old) || !cleanRestorePath(newDir) || old == "/" || newDir == "/" {
			return errors.New("expected OLD=NEW with clean absolute paths below the filesystem root")
		}
		if _, exists := opts.MapDirs[old]; exists {
			return errors.New("source path was already mapped")
		}
		opts.MapDirs[old] = newDir
		return nil
	})
	flags.StringVar(&opts.ProjectsRoot, "projects-root", "", "restore unmapped projects below this directory")
	flags.BoolVar(&opts.HarborOnly, "harbor-only", false, "restore Harbor state and isolated Profiles only")
	flags.BoolVar(&opts.OverwriteProjects, "overwrite-projects", false, "merge into non-empty project directories with --yes")
	flags.BoolVar(&opts.OverwriteShared, "overwrite-shared", false, "merge into non-empty shared directories with --yes")
	flags.BoolVar(&opts.StopRunning, "stop-running", false, "stop verified managed sessions and Magpie before restoring")
	flags.BoolVar(&opts.SkipPreSnapshot, "skip-pre-snapshot", false, "skip the safety snapshot before same-workspace rollback")
	flags.BoolVar(&opts.DryRun, "dry-run", false, "read the manifest and preview the restore without extracting files")
	flags.BoolVar(&opts.Confirmed, "yes", false, "confirm the restore and any requested overwrites")
	operation := flags.String("operation-id", "", "Submit or rejoin an isolated S3 restore with this operation ID")
	jsonOutput := flags.Bool("json", false, "print the restore result as JSON")
	if err := flags.Parse(args); errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(stdout, "Usage: ah restore [options]")
		flags.SetOutput(stdout)
		flags.PrintDefaults()
		return nil
	} else if err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("usage: ah restore [options]; see ah restore --help")
	}
	if *operation != "" && (!validID(*operation) || opts.DryRun || !opts.Confirmed) {
		return errors.New("--operation-id requires 32 lowercase hexadecimal characters and a confirmed restore")
	}
	if *passwordStdin {
		if opts.PasswordFile != "" {
			return errors.New("choose either --password-file or --password-stdin")
		}
		raw, err := io.ReadAll(io.LimitReader(stdin, 4097))
		if err != nil {
			return fmt.Errorf("read repository password: %w", err)
		}
		defer clear(raw)
		password := bytes.TrimRight(raw, "\r\n")
		if len(raw) > 4096 || len(bytes.TrimSpace(password)) == 0 || bytes.ContainsAny(password, "\r\n\x00") {
			return errors.New("repository password must be a non-empty single line of at most 4096 bytes")
		}
		opts.PasswordFromStdin = password
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	result, err := runWorkspaceRestore(ctx, opts, *operation)
	if err != nil {
		return err
	}
	if *jsonOutput {
		return json.NewEncoder(stdout).Encode(result)
	}
	action := "Restored"
	if result.DryRun {
		action = "Would restore"
	}
	fmt.Fprintf(stdout, "%s snapshot %s to %s (%s)\n", action, result.ShortID, result.TargetBridgeHome, result.Mode)
	fmt.Fprintf(stdout, "Profiles: %d  Sessions: %d  Backup writes authorized: %t\n", result.ReboundProfiles, result.RestoredSessions, result.WriteAuthorized)
	if result.PreRollbackSnapshot != "" {
		fmt.Fprintf(stdout, "Pre-rollback snapshot: %s\n", result.PreRollbackSnapshot)
	}
	for _, p := range result.Projects {
		verb := "Map"
		if p.WillWrite {
			verb = "Restore"
		}
		fmt.Fprintf(stdout, "%s project %s → %s (%d files)\n", verb, p.SourcePath, p.TargetPath, p.FileCount)
	}
	for _, warning := range result.Warnings {
		fmt.Fprintf(stdout, "Warning: %s\n", warning)
	}
	for _, step := range result.ManualSteps {
		fmt.Fprintf(stdout, "Manual step: %s\n", step)
	}
	return nil
}

func runWorkspaceRestore(ctx context.Context, opts restoreOptions, operation string) (restoreResult, error) {
	service := harborService{}
	if opts.DryRun || !opts.Confirmed {
		return service.RestoreWorkspace(ctx, opts)
	}
	root, err := bridgeHome()
	if err != nil {
		return restoreResult{}, err
	}
	if err := restoreCheckPath(root); err != nil {
		return restoreResult{}, err
	}
	req := freshRestoreRequest{
		OperationID: operation, SnapshotSelector: strings.ToLower(opts.Snapshot), Repository: opts.Repository,
		PasswordFile: opts.PasswordFile, PasswordFromStdin: opts.PasswordFromStdin, SavePassword: opts.SavePassword,
		RcloneConfig: opts.RcloneConfig, OCITokenFile: opts.OCITokenFile, SaveOCITokenFile: opts.SaveOCITokenFile,
		MapDirs: opts.MapDirs, ProjectsRoot: opts.ProjectsRoot, HarborOnly: opts.HarborOnly,
		OverwriteProjects: opts.OverwriteProjects, OverwriteShared: opts.OverwriteShared, StopRunning: opts.StopRunning,
		SkipPreSnapshot: opts.SkipPreSnapshot, ConfiguredRepository: opts.Repository == "",
	}
	if operation != "" {
		// A replay must use the persisted snapshot and plan, even if the
		// repository is unavailable or "latest" now points elsewhere.
		if _, err := os.Lstat(workspaceStatePath(root)); err == nil {
			job, err := requestWorkspaceRestoreContext(ctx, operation, nil)
			if err == nil {
				if job.JobID != operation || job.Request == nil {
					return restoreResult{}, errors.New("workspace restore returned a different operation")
				}
				req.SnapshotID, req.ExpectedProjectTargets = job.Request.SnapshotID, job.Request.ExpectedProjectTargets
				req.ExpectedWorkspaceID = job.Request.ExpectedWorkspaceID
				req.Mode, req.RollbackBackupRepository = job.Request.Mode, job.Request.RollbackBackupRepository
				if req.ConfiguredRepository {
					req.Repository = job.Request.Repository
				}
				if req.PasswordFile == "" && len(req.PasswordFromStdin) == 0 {
					req.PasswordFile = job.Request.PasswordFile
				}
				if err := matchFreshRestoreRequest(*job.Request, req); err != nil {
					return restoreResult{}, err
				}
				return waitWorkspaceRestore(ctx, job, req)
			}
			if !errors.Is(err, errRestoreOperationNotFound) {
				return restoreResult{}, err
			}
		} else if !os.IsNotExist(err) {
			return restoreResult{}, err
		}
	}
	cfg, _, err := readBackupConfig(root)
	if err != nil {
		return restoreResult{}, err
	}
	if req.ConfiguredRepository {
		req.Repository = cfg.Repository
	}
	if _, isolated, err := parseWorkspaceS3(req.Repository); err != nil || !isolated {
		if err != nil {
			return restoreResult{}, err
		}
		if operation != "" {
			return restoreResult{}, errors.New("--operation-id requires an isolated S3 repository")
		}
		return service.RestoreWorkspace(ctx, opts)
	}
	if req.PasswordFile == "" && len(req.PasswordFromStdin) == 0 {
		selected := selectBackupReadConfig(cfg, backupListOptions{Repository: req.Repository})
		req.PasswordFile = backupPasswordPath(root, selected.PasswordFile)
	}
	if err := recoverRollbackStageIfPresent(ctx, root); err != nil {
		return restoreResult{}, err
	}
	previewOpts := opts
	previewOpts.Repository = req.Repository
	previewOpts.DryRun = true
	preview, err := service.RestoreWorkspace(ctx, previewOpts)
	if err != nil {
		return restoreResult{}, err
	}
	if preview.Mode == restoreRollback {
		req.Mode = restoreRollback
		req.RollbackBackupRepository = cfg.Repository
	}
	if operation == "" {
		req.OperationID, err = opaqueProfileID()
		if err != nil {
			return restoreResult{}, err
		}
	}
	req.SnapshotID = preview.SnapshotID
	req.ExpectedProjectTargets = append([]restoreProjectPlan{}, preview.Projects...)
	req.ExpectedWorkspaceID = &preview.TargetWorkspaceID
	if req.Mode == "" {
		if err := ensureHomeForOpen(root, true); err != nil {
			return restoreResult{}, err
		}
	}
	job, err := submitWorkspaceRestore(ctx, req)
	if err != nil {
		return restoreResult{}, fmt.Errorf("restore operation %s: %w", req.OperationID, err)
	}
	return waitWorkspaceRestore(ctx, job, req)
}

func waitWorkspaceRestore(ctx context.Context, job freshRestoreJobStatus, req freshRestoreRequest) (restoreResult, error) {
	ticker := time.NewTicker(350 * time.Millisecond)
	defer ticker.Stop()
	for job.pending() {
		if job.AwaitingCredentials {
			if req.PasswordFile == "" && len(req.PasswordFromStdin) == 0 {
				return restoreResult{}, fmt.Errorf("restore operation %s needs repository credentials to resume", job.JobID)
			}
			next, err := submitWorkspaceRestore(ctx, req)
			if err != nil {
				return restoreResult{}, fmt.Errorf("resuming restore operation %s: %w", job.JobID, err)
			}
			job = next
			if !job.pending() {
				break
			}
		}
		select {
		case <-ctx.Done():
			return restoreResult{}, fmt.Errorf("waiting for restore operation %s: %w", job.JobID, ctx.Err())
		case <-ticker.C:
		}
		next, err := requestWorkspaceRestoreContext(ctx, job.JobID, nil)
		if errors.Is(err, errWorkspaceDelivery) && ctx.Err() == nil {
			continue
		}
		if err != nil {
			return restoreResult{}, fmt.Errorf("reading restore operation %s: %w", job.JobID, err)
		}
		job = next
	}
	if job.Phase == freshRestoreCommitted && job.Result != nil {
		return *job.Result, nil
	}
	if job.Error != "" {
		return restoreResult{}, fmt.Errorf("restore operation %s: %s", job.JobID, job.Error)
	}
	return restoreResult{}, errors.New("workspace restore finished without a receipt")
}

func backupDaemonCommand(args []string) error {
	return runBackupDaemonCommand(args, os.Stdout)
}

func runBackupDaemonCommand(args []string, stdout io.Writer) error {
	const usage = "Usage: ah backup daemon <start|stop|status> [--json]"
	if len(args) == 1 && (args[0] == "-h" || args[0] == "--help") {
		fmt.Fprintln(stdout, usage)
		return nil
	}
	if len(args) == 0 {
		return errors.New(usage)
	}
	switch args[0] {
	case "start", "stop", "status":
	default:
		return errors.New(usage)
	}
	flags := flag.NewFlagSet("ah backup daemon "+args[0], flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	jsonOutput := flags.Bool("json", false, "print daemon status as JSON")
	if err := flags.Parse(args[1:]); errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(stdout, usage)
		return nil
	} else if err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New(usage)
	}
	root, err := bridgeHome()
	if err != nil {
		return err
	}
	switch args[0] {
	case "start":
		err = startBackupDaemon(root)
	case "stop":
		err = stopBackupDaemon(root)
	}
	if err != nil {
		return err
	}
	status, err := backupScheduleStatus(root)
	if err != nil {
		return err
	}
	if *jsonOutput {
		return json.NewEncoder(stdout).Encode(status)
	}
	if status.Running {
		_, err = fmt.Fprintf(stdout, "Backup daemon running (PID %d, every %d minutes).\n", status.PID, status.IntervalMinutes)
		if err == nil && status.AwaitingCredentials {
			_, err = fmt.Fprintln(stdout, "Scheduled backups are waiting for S3 credentials. Run 'ah backup daemon start' with credentials to resume.")
		}
	} else {
		_, err = fmt.Fprintln(stdout, "Backup daemon stopped.")
	}
	return err
}
