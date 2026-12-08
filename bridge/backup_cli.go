package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"
)

var backupDaemonSubcommand = func([]string) error { return errors.New("backup daemon unavailable") }

const backupUsage = `Usage: ah backup <command> [options]

  init        Initialize or connect to an encrypted restic repository
  status      Show configuration, repository readiness and the last backup
  config      Show or change backup settings
  now, run    Create a snapshot
  snapshots   List completed snapshots
  prune       Apply this workspace's retention policy
  replace-rollback Restore a saved pre-replacement workspace archive
  daemon      Manage scheduled backups

Run ah backup <command> --help for its options.
`

type backupStringFlags []string

func (values *backupStringFlags) String() string { return strings.Join(*values, ", ") }
func (values *backupStringFlags) Set(value string) error {
	*values = append(*values, value)
	return nil
}

type backupCLIRepository struct {
	repo, passwordFile, rcloneConfig string
	passwordStdin                    bool
}

func backupOCITokenFileFlag(flags *flag.FlagSet, set func(string)) {
	flags.Func("oci-token-file", "Absolute path to a private OCI token file", func(path string) error {
		if err := validateBackupOCITokenFile(path); err != nil {
			return err
		}
		set(path)
		return nil
	})
}

func (changes *backupBackendEnvChanges) flags(flags *flag.FlagSet) {
	flags.Func("set-backend-env", "Set a backend environment variable (KEY=VALUE, repeatable)", func(assignment string) error {
		key, value, ok := strings.Cut(assignment, "=")
		if !ok {
			return errors.New("expected KEY=VALUE")
		}
		if err := validateBackupBackendFile(key, value); err != nil {
			return err
		}
		*changes = append(*changes, backupBackendEnvChange{key: key, value: value})
		return nil
	})
	flags.Func("unset-backend-env", "Unset a backend environment variable (KEY, repeatable)", func(key string) error {
		*changes = append(*changes, backupBackendEnvChange{key: key, unset: true})
		return nil
	})
	backupOCITokenFileFlag(flags, func(path string) {
		*changes = append(*changes, backupBackendEnvChange{key: "OCI_TOKEN_FILE", value: path, ociTokenFlag: true})
	})
}

func (repo *backupCLIRepository) flags(flags *flag.FlagSet) {
	flags.StringVar(&repo.repo, "repo", "", "Restic repository locator")
	flags.StringVar(&repo.passwordFile, "password-file", "", "Absolute path to a private repository password file")
	flags.BoolVar(&repo.passwordStdin, "password-stdin", false, "Read the repository password from stdin")
	flags.StringVar(&repo.rcloneConfig, "rclone-config", "", "Absolute path to a private rclone config file")
}

func (repo backupCLIRepository) password() ([]byte, error) {
	if !repo.passwordStdin {
		return nil, nil
	}
	if repo.passwordFile != "" {
		return nil, errors.New("choose either --password-file or --password-stdin")
	}
	password, err := io.ReadAll(io.LimitReader(os.Stdin, 4097))
	if err != nil || len(password) > 4096 {
		return nil, errors.New("could not read a repository password of at most 4096 bytes from stdin")
	}
	return password, nil
}

func backupCommand(args []string) error {
	if len(args) == 0 || len(args) == 1 && (args[0] == "-h" || args[0] == "--help" || args[0] == "help") {
		_, err := fmt.Print(backupUsage)
		return err
	}
	command := args[0]
	if command == "daemon" {
		return backupDaemonSubcommand(args[1:])
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	service := harborService{}
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	jsonOutput := flags.Bool("json", false, "Print machine-readable JSON")
	run := func() (any, string, error) { return nil, "", nil }
	switch command {
	case "init":
		var repository backupCLIRepository
		repository.flags(flags)
		var changes backupBackendEnvChanges
		changes.flags(flags)
		schedule := flags.Int("schedule", 0, "Backup interval in minutes (0 or 5–1440)")
		credentials := flags.Bool("include-credentials", false, "Include file-backed credentials")
		projects := flags.Bool("include-projects", true, "Include filtered project files")
		allow := flags.Bool("allow-new-writer", false, "Authorize this workspace to write to the repository")
		isolated := flags.Bool("isolated-s3", false, "Use a dedicated S3 prefix for this workspace instance")
		run = func() (any, string, error) {
			if repository.repo == "" {
				return nil, "", errors.New("--repo is required")
			}
			password, err := repository.password()
			if err != nil {
				return nil, "", err
			}
			req := backupInitRequest{
				Repository: repository.repo, PasswordFile: repository.passwordFile, IsolatedS3: *isolated,
				PasswordFromStdin: password, RcloneConfig: repository.rcloneConfig,
				ScheduleMinutes: *schedule, IncludeCredentials: *credentials, AllowNewWriter: *allow,
				backendEnv: changes,
			}
			flags.Visit(func(f *flag.Flag) {
				if f.Name == "include-projects" {
					req.IncludeProjects = projects
				}
			})
			cfg, err := service.BackupInit(ctx, req)
			if err == nil {
				warnBackupDaemonCLI(cfg)
			}
			return cfg, "Backup repository ready at " + cfg.Repository + "\n", err
		}
	case "status":
		run = func() (any, string, error) {
			overview, err := service.BackupOverview(ctx)
			return overview, formatBackupOverview(overview), err
		}
	case "config":
		run = backupConfigCLI(service, flags)
	case "now", "run":
		var tags backupStringFlags
		flags.Var(&tags, "tag", "Add a snapshot tag (repeatable)")
		prune := flags.Bool("prune", false, "Apply retention after the snapshot completes")
		allow := flags.Bool("allow-new-writer", false, "Authorize this workspace to write to the repository")
		operation := flags.String("operation-id", "", "Run or rejoin a durable isolated S3 backup operation")
		detach := flags.Bool("detach", false, "Return the durable operation without waiting for the backup")
		run = func() (any, string, error) {
			result, job, err := runManualWorkspaceBackup(ctx, backupRunOptions{
				Trigger: backupTriggerManual, ExtraTags: tags, Prune: *prune, AllowNewWriter: *allow,
			}, *operation, *detach)
			if *detach {
				if err != nil {
					return nil, "", err
				}
				return job, fmt.Sprintf("Backup operation %s (%s)\n", job.OperationID, job.Phase), nil
			}
			if *allow && result.SnapshotID != "" {
				if root, rootErr := bridgeHome(); rootErr == nil {
					if cfg, cfgErr := backupConfigRequired(root); cfgErr == nil {
						warnBackupDaemonCLI(cfg)
					}
				}
			}
			var output strings.Builder
			if result.Skipped {
				fmt.Fprintf(&output, "Backup skipped (%s)\n", result.SkipReason)
			} else if result.SnapshotID != "" {
				fmt.Fprintf(&output, "Snapshot %s completed (%d files, %d bytes added)\n", result.ShortID, result.FilesTotal, result.BytesAdded)
			}
			for _, warning := range result.Warnings {
				fmt.Fprintln(&output, warning)
			}
			if *prune && err == nil {
				fmt.Fprintf(&output, "Removed %d snapshots\n", result.PrunedCount)
			}
			return result, output.String(), err
		}
	case "snapshots":
		var repository backupCLIRepository
		repository.flags(flags)
		var tokenFile string
		backupOCITokenFileFlag(flags, func(path string) { tokenFile = path })
		limit := flags.Int("limit", 0, "Maximum number of snapshots (0 lists all)")
		raw := flags.Bool("all-raw", false, "Include incomplete and non-Harbor snapshots")
		history := flags.Bool("workspace-history", false, "List completed checkpoints across instances of an isolated S3 workspace")
		run = func() (any, string, error) {
			password, err := repository.password()
			if err != nil {
				return nil, "", err
			}
			snapshots, err := service.BackupSnapshots(ctx, backupListOptions{
				Repository: repository.repo, PasswordFile: repository.passwordFile, PasswordFromStdin: password,
				RcloneConfig: repository.rcloneConfig, Limit: *limit, IncludeIncomplete: *raw, WorkspaceHistory: *history,
				OCITokenFile: tokenFile,
			})
			var out strings.Builder
			for _, snapshot := range snapshots {
				state := "complete"
				if !snapshot.Complete {
					state = "incomplete"
				}
				fmt.Fprintf(&out, "%s  %s  %s  %s", snapshot.ShortID, snapshot.Time.Local().Format(time.RFC3339), state, snapshot.Trigger)
				if snapshot.Repository != "" {
					fmt.Fprintf(&out, "  %s", snapshot.Repository)
				}
				out.WriteByte('\n')
			}
			if len(snapshots) == 0 {
				out.WriteString("No snapshots found.\n")
			}
			return snapshots, out.String(), err
		}
	case "prune":
		dry := flags.Bool("dry-run", false, "Preview snapshot removal without writing")
		allow := flags.Bool("allow-new-writer", false, "Authorize this workspace to write to the repository")
		run = func() (any, string, error) {
			result, err := service.BackupPrune(ctx, backupPruneOptions{DryRun: *dry, AllowNewWriter: *allow})
			action := "Removed"
			if *dry {
				action = "Would remove"
			}
			return result, fmt.Sprintf("%s %d snapshots\n", action, result.RemovedCount), err
		}
	case "replace-rollback":
		jobID := flags.String("job-id", "", "Completed replacement job ID whose prior-state archive should be restored")
		yes := flags.Bool("yes", false, "Confirm stopping reviewed sessions and restoring the archive")
		operation := flags.String("operation-id", "", "Submit or rejoin the archive restore with this operation ID")
		run = func() (any, string, error) {
			if *jobID == "" {
				return nil, "", errors.New("--job-id is required")
			}
			if *operation != "" {
				if !*yes || !validID(*operation) {
					return nil, "", errors.New("--operation-id requires 32 lowercase hexadecimal characters and --yes")
				}
				root, err := bridgeHome()
				if err != nil {
					return nil, "", err
				}
				existing, err := readBackupReplaceJob(root, *operation)
				if err == nil {
					if existing.Request.RollbackArchiveJobID != *jobID {
						return nil, "", errors.New("restore operation ID already belongs to a different request")
					}
					job, err := workspaceReplacementStatus(ctx, *operation)
					return job, fmt.Sprintf("Workspace rollback job %s is %s.\n", *operation, job.Status), err
				}
				if !errors.Is(err, errRestoreOperationNotFound) {
					return nil, "", err
				}
			}
			plan, err := service.RestoreReplacementArchive(ctx, *jobID, "", "", nil, false, false)
			if err != nil {
				return nil, "", err
			}
			if !*yes {
				return plan, formatReplacementRollbackPreview(plan) + "Pass --yes to start this server-side rollback.\n", nil
			}
			request := backupReplaceRequest{JobID: *operation, RollbackArchiveJobID: *jobID, SnapshotID: plan.SnapshotID,
				Repository:        plan.Repository,
				TargetWorkspaceID: plan.TargetWorkspaceID, ExpectedStopSessionIDs: restoreSessionIDs(plan.StopSessions),
				StopManagedMagpie: plan.StopManagedMagpie}
			rollbackJob, err := submitBackupReplacement(ctx, request)
			if err != nil {
				return rollbackJob, "", err
			}
			return rollbackJob, fmt.Sprintf("Workspace rollback job %s started on the server. Reopen Snapshots & backup to check its result.\n", rollbackJob.Request.JobID), nil
		}
	default:
		return errors.New("unknown backup command; see 'ah backup --help'")
	}
	if err := flags.Parse(args[1:]); errors.Is(err, flag.ErrHelp) {
		flags.SetOutput(os.Stdout)
		fmt.Fprintf(os.Stdout, "Usage: ah backup %s [options]\n\n", command)
		flags.PrintDefaults()
		return nil
	} else if err != nil {
		// The flag parser includes the exact supplied value in some errors.
		return fmt.Errorf("invalid backup options; see 'ah backup %s --help'", command)
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected positional argument; see 'ah backup %s --help'", command)
	}
	result, output, err := run()
	if err != nil {
		return err
	}
	if *jsonOutput {
		return json.NewEncoder(os.Stdout).Encode(result)
	}
	_, err = fmt.Print(output)
	return err
}

func backupConfigCLI(service harborService, flags *flag.FlagSet) func() (any, string, error) {
	input := defaultBackupConfig()
	var changes backupBackendEnvChanges
	changes.flags(flags)
	flags.IntVar(&input.ScheduleMinutes, "schedule", 0, "Backup interval in minutes (0 or 5–1440)")
	flags.BoolVar(&input.AutoOnStop, "auto-on-stop", input.AutoOnStop, "Back up at session or workspace stop")
	flags.BoolVar(&input.AutoPreUpdate, "auto-pre-update", input.AutoPreUpdate, "Back up before a script-install update")
	flags.BoolVar(&input.IncludeCredentials, "include-credentials", input.IncludeCredentials, "Include file-backed credentials")
	flags.BoolVar(&input.IncludeProjects, "include-projects", input.IncludeProjects, "Include filtered project files")
	flags.BoolVar(&input.IncludeSharedSkills, "include-shared-skills", input.IncludeSharedSkills, "Include shared skills")
	flags.BoolVar(&input.IncludeExistingClients, "include-existing-clients", input.IncludeExistingClients, "Include registered existing client roots")
	flags.BoolVar(&input.RespectGitignore, "respect-gitignore", input.RespectGitignore, "Apply .gitignore rules to projects")
	flags.IntVar(&input.MaxFileSizeMB, "max-file-size-mb", input.MaxFileSizeMB, "Project file size limit in MiB (0 is unlimited)")
	flags.IntVar(&input.Retention.KeepLast, "keep-last", input.Retention.KeepLast, "Keep the latest N snapshots per tag group")
	flags.IntVar(&input.Retention.KeepHourly, "keep-hourly", input.Retention.KeepHourly, "Keep one snapshot for each of the last N hours with snapshots")
	flags.IntVar(&input.Retention.KeepDaily, "keep-daily", input.Retention.KeepDaily, "Keep one snapshot for each of the last N days with snapshots")
	flags.IntVar(&input.Retention.KeepWeekly, "keep-weekly", input.Retention.KeepWeekly, "Keep one snapshot for each of the last N weeks with snapshots")
	var add, remove, exclude, unexclude backupStringFlags
	flags.Var(&add, "add-project", "Add an absolute project path (repeatable)")
	flags.Var(&remove, "remove-project", "Remove an extra project path (repeatable)")
	flags.Var(&exclude, "exclude-project", "Exclude an absolute project path (repeatable)")
	flags.Var(&unexclude, "unexclude-project", "Remove a project exclusion (repeatable)")

	return func() (any, string, error) {
		changed := false
		flags.Visit(func(f *flag.Flag) { changed = changed || f.Name != "json" })
		var cfg backupConfig
		var err error
		if changed {
			cfg, err = service.backupUpdateConfig(func(cfg *backupConfig) error {
				flags.Visit(func(f *flag.Flag) {
					switch f.Name {
					case "schedule":
						cfg.ScheduleMinutes = input.ScheduleMinutes
					case "auto-on-stop":
						cfg.AutoOnStop = input.AutoOnStop
					case "auto-pre-update":
						cfg.AutoPreUpdate = input.AutoPreUpdate
					case "include-credentials":
						cfg.IncludeCredentials = input.IncludeCredentials
					case "include-projects":
						cfg.IncludeProjects = input.IncludeProjects
					case "include-shared-skills":
						cfg.IncludeSharedSkills = input.IncludeSharedSkills
					case "include-existing-clients":
						cfg.IncludeExistingClients = input.IncludeExistingClients
					case "respect-gitignore":
						cfg.RespectGitignore = input.RespectGitignore
					case "max-file-size-mb":
						cfg.MaxFileSizeMB = input.MaxFileSizeMB
					case "keep-last":
						cfg.Retention.KeepLast = input.Retention.KeepLast
					case "keep-hourly":
						cfg.Retention.KeepHourly = input.Retention.KeepHourly
					case "keep-daily":
						cfg.Retention.KeepDaily = input.Retention.KeepDaily
					case "keep-weekly":
						cfg.Retention.KeepWeekly = input.Retention.KeepWeekly
					}
				})
				cfg.ExtraProjectDirs = updateBackupProjectPaths(cfg.ExtraProjectDirs, add, remove)
				cfg.ExcludedProjectDirs = updateBackupProjectPaths(cfg.ExcludedProjectDirs, exclude, unexclude)
				return nil
			}, changes)
			if err == nil {
				warnBackupDaemonCLI(cfg)
			}
		} else if root, rootErr := bridgeHome(); rootErr == nil {
			cfg, err = backupConfigRequired(root)
		} else {
			err = rootErr
		}
		return cfg, formatBackupConfig(cfg), err
	}
}

func warnBackupDaemonCLI(cfg backupConfig) {
	if err := syncBackupDaemonForConfig(cfg); err != nil {
		fmt.Fprintln(os.Stderr, "Warning:", err)
	}
}

func updateBackupProjectPaths(paths []string, add, remove backupStringFlags) []string {
	for _, path := range add {
		if !slices.Contains(paths, path) {
			paths = append(paths, path)
		}
	}
	return slices.DeleteFunc(paths, func(path string) bool { return slices.Contains(remove, path) })
}

func formatBackupConfig(cfg backupConfig) string {
	var out strings.Builder
	fmt.Fprintf(&out, "Repository          %s\n", cfg.Repository)
	fmt.Fprintf(&out, "Write authorized    %t\n", cfg.WriteAuthorized)
	fmt.Fprintf(&out, "Schedule (minutes)  %d\n", cfg.ScheduleMinutes)
	fmt.Fprintf(&out, "Back up on stop     %t\n", cfg.AutoOnStop)
	fmt.Fprintf(&out, "Back up before update  %t\n", cfg.AutoPreUpdate)
	fmt.Fprintf(&out, "Include credentials %t\n", cfg.IncludeCredentials)
	fmt.Fprintf(&out, "Include projects    %t\n", cfg.IncludeProjects)
	fmt.Fprintf(&out, "Include shared skills  %t\n", cfg.IncludeSharedSkills)
	fmt.Fprintf(&out, "Include existing clients  %t\n", cfg.IncludeExistingClients)
	fmt.Fprintf(&out, "Respect .gitignore  %t\n", cfg.RespectGitignore)
	fmt.Fprintf(&out, "Max file size (MiB) %d\n", cfg.MaxFileSizeMB)
	fmt.Fprintf(&out, "Retention          %d last, %d hourly, %d daily, %d weekly\n",
		cfg.Retention.KeepLast, cfg.Retention.KeepHourly, cfg.Retention.KeepDaily, cfg.Retention.KeepWeekly)
	for _, path := range cfg.ExtraProjectDirs {
		fmt.Fprintln(&out, "Extra project      "+path)
	}
	for _, path := range cfg.ExcludedProjectDirs {
		fmt.Fprintln(&out, "Excluded project   "+path)
	}
	return out.String()
}

func formatBackupOverview(overview backupOverview) string {
	var out strings.Builder
	if !overview.Configured {
		fmt.Fprintln(&out, overview.RepositoryNotice)
	} else {
		out.WriteString(formatBackupConfig(*overview.Config))
		if overview.RepositoryReady {
			fmt.Fprintln(&out, "Repository ready")
		} else {
			fmt.Fprintln(&out, overview.RepositoryNotice)
		}
	}
	if overview.Status.LastState != "" {
		fmt.Fprintf(&out, "Last backup         %s (%s)\n", overview.Status.LastState, overview.Status.LastTrigger)
	}
	if overview.Status.LastSnapshotID != "" {
		fmt.Fprintln(&out, "Last snapshot      ", overview.Status.LastSnapshotID)
	}
	if overview.Status.LastError != "" {
		fmt.Fprintln(&out, overview.Status.LastError)
	}
	for _, warning := range overview.Status.LastWarnings {
		fmt.Fprintln(&out, warning)
	}
	if overview.Daemon.Running {
		fmt.Fprintf(&out, "Backup daemon       running (PID %d)\n", overview.Daemon.PID)
	}
	if len(overview.BackendEnvKeys) > 0 {
		fmt.Fprintln(&out, "Backend variables  ", strings.Join(overview.BackendEnvKeys, ", "))
	}
	for _, tool := range overview.Tools {
		if tool.Available {
			fmt.Fprintf(&out, "%-20s%s\n", tool.Name, tool.Path)
		} else {
			fmt.Fprintln(&out, tool.Error)
		}
	}
	return out.String()
}
