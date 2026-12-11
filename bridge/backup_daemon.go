package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// The hook owns repository locking and persists the backup attempt's status.
// Wire it to the scheduled trigger with cancellation or nonblocking locking.
var daemonScheduledBackupHook = func(ctx context.Context) (backupRunResult, error) {
	return backupRunResult{}, errors.New("scheduled backup runner is unavailable")
}

const backupDaemonLockFD = 3

var errBackupScheduleDisabled = errors.New("backup schedule is disabled; set an interval of at least five minutes")

type backupDaemonRecord struct {
	backupDaemonStatus
	Executable string `json:"executable"`
	Token      string `json:"token"`
}

func backupDaemonConfig(root string) (backupConfig, error) {
	if err := restoreCheckPath(backupRootDir(root)); err != nil {
		return backupConfig{}, err
	}
	cfg, ok, err := readBackupConfig(root)
	if err != nil {
		return cfg, err
	}
	if !ok {
		return cfg, errBackupNotConfigured
	}
	if !cfg.WriteAuthorized {
		return cfg, errBackupWriteNotAllowed
	}
	if cfg.ScheduleMinutes < 5 {
		return cfg, errBackupScheduleDisabled
	}
	return cfg, nil
}

func ensureBackupDaemonRunning(bridgeRoot string) {
	// Finish launching the detached worker before the caller can exit.
	_ = startBackupDaemon(bridgeRoot)
}

func startBackupDaemon(root string) error {
	cfg, err := backupDaemonConfig(root)
	if err != nil {
		return err
	}
	_, scoped, err := parseWorkspaceS3(cfg.Repository)
	if err != nil {
		return err
	}
	if scoped {
		if err := stopLegacyBackupDaemon(root); err != nil {
			return err
		}
		_, err := callWorkspaceSchedule(root, &workspaceScheduleControl{Start: true, Environment: readWorkspaceS3Environment()})
		return err
	}
	if err := stopWorkspaceBackupSchedule(root); err != nil {
		return err
	}
	// Use the actual executable so the workers remain tied to this install.
	bin, err := os.Executable()
	if err != nil {
		return err
	}
	bin, err = filepath.EvalSymlinks(bin)
	if err != nil {
		return err
	}
	return launchBackupDaemon(root, bin, "_backup-daemon")
}

func launchBackupDaemon(root, bin string, args ...string) error {
	if _, err := backupDaemonConfig(root); err != nil {
		return err
	}
	registry, err := readRestoreRegistry(root)
	if err != nil {
		return err
	}
	if _, err := ensureBackupDir(root); err != nil {
		return err
	}
	lock, err := openRestoreLock(backupDaemonLockPath(root), true)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); errors.Is(err, syscall.EWOULDBLOCK) {
		return waitForBackupDaemon(root, 0, nil)
	} else if err != nil {
		return err
	}
	if err := os.Remove(backupDaemonStatePath(root)); err != nil && !os.IsNotExist(err) {
		return err
	}
	nonce, err := opaqueProfileID()
	if err != nil {
		return err
	}
	token := "backup-daemon:" + registry.WorkspaceID + ":" + nonce
	cmd := exec.Command(bin, args...)
	cmd.Env = replaceEnvironment(os.Environ(), map[string]*string{
		"AGENT_HARBOR_BRIDGE_HOME": &root,
		processStartedAtVariable:   &token,
	})
	cmd.ExtraFiles = []*os.File{lock}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = lock.Close() // The worker now owns the same locked file description.
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	if err := waitForBackupDaemon(root, cmd.Process.Pid, done); err != nil {
		_ = cmd.Process.Kill()
		return err
	}
	return nil
}

func waitForBackupDaemon(root string, pid int, done <-chan error) error {
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case err := <-done:
			if err == nil {
				return errors.New("backup daemon exited before becoming ready")
			}
			return fmt.Errorf("backup daemon exited before becoming ready: %w", err)
		case <-timer.C:
			return errors.New("backup daemon did not publish verifiable ownership")
		case <-tick.C:
			if status := readLegacyBackupDaemonStatus(root); status.Running && (pid == 0 || status.PID == pid) {
				return nil
			}
		}
	}
}

func backupDaemonLockHeld(root string) (bool, error) {
	if err := restoreCheckPath(backupRootDir(root)); err != nil {
		return false, err
	}
	return restoreFileLockHeld(backupDaemonLockPath(root))
}

func restoreFileLockHeld(path string) (bool, error) {
	lock, err := openRestoreLock(path, false)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer lock.Close()
	err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return true, nil
	}
	return false, err
}

func backupDaemonTokenMatches(token, workspaceID string) bool {
	nonce, ok := strings.CutPrefix(token, "backup-daemon:"+workspaceID+":")
	return ok && validID(workspaceID) && validID(nonce)
}

func ownedBackupDaemon(root string) (backupDaemonRecord, bool, error) {
	var record backupDaemonRecord
	held, err := backupDaemonLockHeld(root)
	if err != nil || !held {
		return record, false, err
	}
	if err := readRestoreJSON(backupDaemonStatePath(root), &record); err != nil {
		return record, true, err
	}
	if !record.Running || record.PID <= 1 || record.StartedAt == nil ||
		!cleanRestorePath(record.Executable) || !backupDaemonTokenMatches(record.Token, record.WorkspaceID) {
		return record, true, errors.New("invalid backup daemon ownership record")
	}
	facts, err := readProcessFacts(record.PID)
	if err != nil {
		return record, true, err
	}
	if facts.Executable != record.Executable || facts.Variables[processStartedAtVariable] != record.Token {
		return record, true, errors.New("backup daemon process ownership does not match")
	}
	return record, true, nil
}

func readBackupDaemonStatus(bridgeRoot string) backupDaemonStatus {
	status, _ := backupScheduleStatus(bridgeRoot)
	return status
}

func backupScheduleStatus(root string) (backupDaemonStatus, error) {
	if _, err := readWorkspaceSchedule(root); err == nil {
		return callWorkspaceSchedule(root, nil)
	} else if !errors.Is(err, sql.ErrNoRows) && !os.IsNotExist(err) {
		return backupDaemonStatus{}, err
	}
	return readLegacyBackupDaemonStatus(root), nil
}

func readLegacyBackupDaemonStatus(bridgeRoot string) backupDaemonStatus {
	record, _, err := ownedBackupDaemon(bridgeRoot)
	if err != nil {
		return backupDaemonStatus{}
	}
	return record.backupDaemonStatus
}

func stopBackupDaemon(bridgeRoot string) error {
	if err := stopWorkspaceBackupSchedule(bridgeRoot); err != nil {
		return err
	}
	return stopLegacyBackupDaemon(bridgeRoot)
}

func stopLegacyBackupDaemon(bridgeRoot string) error {
	record, held, err := ownedBackupDaemon(bridgeRoot)
	if err != nil {
		if held {
			return fmt.Errorf("cannot verify backup daemon ownership: %w", err)
		}
		return err
	}
	if !held {
		return nil
	}
	// Obtain a process handle before rechecking ownership. On Linux it
	// can retain the specific process even if its PID is later recycled.
	process, err := os.FindProcess(record.PID)
	if errors.Is(err, os.ErrProcessDone) {
		return nil
	}
	if err != nil {
		return err
	}
	defer process.Release()
	current, held, err := ownedBackupDaemon(bridgeRoot)
	if err != nil || !held {
		return err
	}
	if current.PID != record.PID || current.Token != record.Token {
		return errors.New("backup daemon changed while stopping; run status and retry")
	}
	if err := process.Signal(syscall.SIGTERM); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return err
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		held, err := backupDaemonLockHeld(bridgeRoot)
		if err != nil || !held {
			return err
		}
		// The old lock may have been handed to a subsequent start.
		if current := readLegacyBackupDaemonStatus(bridgeRoot); current.Running && current.PID != record.PID {
			return nil
		}
		time.Sleep(25 * time.Millisecond)
	}
	return errors.New("backup daemon is still stopping")
}

func runBackupDaemonWorker(args []string) error {
	if len(args) != 0 {
		return errors.New("usage: agent-harbor _backup-daemon")
	}
	root, err := bridgeHome()
	if err != nil {
		return err
	}
	cfg, err := backupDaemonConfig(root)
	if err != nil {
		return err
	}
	if _, scoped, err := parseWorkspaceS3(cfg.Repository); err != nil || scoped {
		return errors.New("isolated S3 scheduling must run in the workspace service")
	}
	registry, err := readRestoreRegistry(root)
	if err != nil {
		return err
	}
	token := os.Getenv(processStartedAtVariable)
	if !backupDaemonTokenMatches(token, registry.WorkspaceID) {
		return errors.New("backup daemon must be launched by 'ah backup daemon start'")
	}
	// The lock was inherited from the launcher. Check that the descriptor
	// names that exact regular file, then prevent inheritance by restic.
	lock := os.NewFile(backupDaemonLockFD, backupDaemonLockPath(root))
	defer lock.Close()
	info, err := lock.Stat()
	pathInfo, pathErr := os.Lstat(backupDaemonLockPath(root))
	if err != nil || pathErr != nil || !info.Mode().IsRegular() || !os.SameFile(info, pathInfo) {
		return errors.New("backup daemon did not inherit the workspace lock")
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return err
	}
	syscall.CloseOnExec(backupDaemonLockFD)

	bin, err := os.Executable()
	if err != nil {
		return err
	}
	bin, err = filepath.EvalSymlinks(bin)
	if err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	start := time.Now().UTC()
	record := backupDaemonRecord{
		backupDaemonStatus: backupDaemonStatus{Running: true, PID: os.Getpid(), StartedAt: &start,
			WorkspaceID: registry.WorkspaceID, IntervalMinutes: cfg.ScheduleMinutes},
		Executable: bin, Token: token,
	}
	state := backupDaemonStatePath(root)
	if err := writeRestoreJSON(state, record); err != nil {
		return err
	}
	defer os.Remove(state)

	poll := time.NewTicker(time.Second)
	defer poll.Stop()
	return backupDaemonSchedule(ctx, start, poll.C, func() (int, error) {
		current, err := backupDaemonConfig(root)
		if err != nil {
			// A rollback can briefly move backup.json out of place.
			if held, _ := restoreFileLockHeld(backupLockPath(root)); held {
				return record.IntervalMinutes, nil
			}
			return 0, err
		}
		if _, scoped, err := parseWorkspaceS3(current.Repository); err != nil || scoped {
			return 0, err
		}
		if current.ScheduleMinutes != record.IntervalMinutes {
			record.IntervalMinutes = current.ScheduleMinutes
			if err := writeRestoreJSON(state, record); err != nil {
				return 0, err
			}
		}
		return current.ScheduleMinutes, nil
	})
}

func backupDaemonSchedule(ctx context.Context, last time.Time, ticks <-chan time.Time, configuredInterval func() (int, error)) error {
	for {
		select {
		case <-ctx.Done():
			return nil
		case now, ok := <-ticks:
			if !ok || ctx.Err() != nil {
				return nil
			}
			interval, err := configuredInterval()
			if err != nil {
				if errors.Is(err, errBackupNotConfigured) || errors.Is(err, errBackupWriteNotAllowed) || errors.Is(err, errBackupScheduleDisabled) {
					return nil
				}
				return err
			}
			if interval < 5 {
				return nil
			}
			if now.Sub(last) >= time.Duration(interval)*time.Minute {
				// The Stage 1 runner records failures and skips in status.json.
				// Each attempt completes before the next one may begin.
				_, _ = daemonScheduledBackupHook(ctx)
				last = now
			}
		}
	}
}
