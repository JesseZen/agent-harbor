package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"syscall"
	"time"
)

var errStopRunChanged = errors.New("the workspace or Session run changed while stopping")

func watchWorkspaceStops(ctx context.Context, root string, wake <-chan struct{}, effects *workspaceSessionEffects) {
	const workers = 4
	active := make(map[string]bool)
	finished := make(chan string)
	var running sync.WaitGroup
	defer running.Wait()
	for ctx.Err() == nil {
		var ids []string
		err := readWorkspaceState(root, func(tx *sql.Tx) error {
			rows, err := tx.Query(`SELECT id FROM session_stop_jobs
				WHERE phase NOT IN ('completed', 'failed') ORDER BY created_ms, rowid`)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var id string
				if err := rows.Scan(&id); err != nil {
					return err
				}
				ids = append(ids, id)
			}
			return rows.Err()
		})
		if err != nil {
			if !waitWorkspaceStop(ctx, 500*time.Millisecond) {
				return
			}
			continue
		}
		for _, id := range ids {
			if len(active) >= workers {
				break
			}
			if active[id] {
				continue
			}
			active[id] = true
			running.Go(func() {
				err := processWorkspaceStop(ctx, root, id, effects)
				effects.jobs.signal()
				if err != nil {
					_ = waitWorkspaceStop(ctx, 500*time.Millisecond)
				}
				select {
				case finished <- id:
				case <-ctx.Done():
				}
			})
		}
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case id := <-finished:
			delete(active, id)
		}
	}
}

func processWorkspaceStop(ctx context.Context, root, id string, effects *workspaceSessionEffects) error {
	for ctx.Err() == nil {
		job, err := readWorkspaceStop(root, id)
		if err != nil {
			return err
		}
		switch job.Phase {
		case stopCompleted, stopFailed:
			return nil
		case stopQueued:
			if job.request.Attached != nil {
				if err := reconcileWorkspaceAttachedLaunch(ctx, root, job); err != nil {
					return err
				}
				continue
			}
			var err error
			if job.Kind == paneLaunchKind {
				err = prepareWorkspacePaneLaunch(ctx, root, job, effects)
			} else {
				err = dispatchWorkspaceStop(ctx, root, job)
			}
			if err != nil && ctx.Err() == nil {
				// Once dispatching is durable, only observation may finish
				// the stop. An interrupted dispatch must never be sent again.
				now, readErr := readWorkspaceStop(root, job.ID)
				if readErr != nil {
					return readErr
				}
				if now.Phase == stopQueued {
					return failWorkspaceStop(root, now, err)
				}
			}
		case stopDispatching, stopWaitingExit, stopObserving:
			advanced, err := observeWorkspaceStop(root, job)
			if err != nil {
				return err
			}
			if !advanced && !waitWorkspaceStop(ctx, 50*time.Millisecond) {
				return ctx.Err()
			}
		case stopClosing:
			if err := finishWorkspaceStop(root, job); err != nil {
				if errors.Is(err, errSessionLockBusy) && time.Now().Before(job.deadline) {
					if !waitWorkspaceStop(ctx, 50*time.Millisecond) {
						return ctx.Err()
					}
					continue
				}
				return failWorkspaceStop(root, job, fmt.Errorf("client stopped. %w", err))
			}
		case reconfigureApplying, reconfigurePreparing:
			if err := advanceWorkspaceReconfigure(ctx, root, job, effects); err != nil {
				return err
			}
		case paneOpening:
			if err := reconcileWorkspacePaneLaunch(ctx, root, job, effects); err != nil {
				return err
			}
		default:
			return errors.New("invalid Session stop phase")
		}
	}
	return ctx.Err()
}

func dispatchWorkspaceStop(ctx context.Context, root string, job workspaceStopJob) error {
	expected := job.request.Session
	ctx = context.WithValue(ctx, workspaceSessionRuntimeKey{}, workspaceSessionRuntime{path: job.request.HerdrSocket})
	approval := sessionApproval{Session: expected, Observation: job.request.Observation}
	view, err := workspaceSessionActionView(ctx, expected.ID)
	if err != nil {
		return err
	}
	if err := checkApprovalRuntimeView(approval, view); err != nil {
		return err
	}
	if job.Kind == reconfigureKind {
		edit := job.request.Reconfigure
		if err := reviewWorkspaceReconfigureActivity(job, view); err != nil {
			return err
		}
		if err := (harborService{}).preflightReconfigure(ctx, sessionReconfigureRequest{
			Expected: view, Codex: edit.Options.Codex, AGY: edit.Options.AGY,
			ClaudeModel: edit.Options.ClaudeModel, ReviewedClaudeBinding: edit.Options.ReviewedClaudeBinding, AllowWorking: edit.AllowWorking, PaneOpts: edit.PaneOpts,
		}); err != nil {
			return err
		}
	}
	if err := verifyStopProcess(view.session); err != nil {
		return err
	}
	captureStoppedPreviewForSession(ctx, view.session)
	if job.Kind == reconfigureKind {
		fresh, err := workspaceSessionActionView(ctx, expected.ID)
		if err != nil {
			return err
		}
		if err := checkApprovalRuntimeView(approval, fresh); err != nil {
			return err
		}
		if err := reviewWorkspaceReconfigureActivity(job, fresh); err != nil {
			return err
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	live, err := withLiveSessionSet(root, syscall.LOCK_EX, func(set string) error {
		if set != job.set {
			return errStopRunChanged
		}
		if err := writeWorkspaceState(root, func(tx *sql.Tx) error {
			if err := editLiveSessionInTx(tx, set, job.SessionID, func(s *session) error {
				if !sameSession(*s, expected) {
					return errStopRunChanged
				}
				s.StopRequested = true
				return nil
			}); err != nil {
				return err
			}
			return transitionWorkspaceStop(tx, job, stopDispatching, time.Now().Add(5*time.Second), "")
		}); err != nil {
			return err
		}
		// Retain the Session-store lock across the dispatch so its runner
		// cannot publish an exit or a replacement run between these steps.
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := verifyStopProcess(expected); err != nil {
			return err
		}
		if err := syscall.Kill(-expected.ProcessGroup, syscall.SIGTERM); err != nil {
			return err
		}
		job.Phase = stopDispatching
		return setWorkspaceStopPhase(root, job, stopWaitingExit, time.Now().Add(5*time.Second))
	})
	if !live && err == nil {
		return errStopRunChanged
	}
	return err
}

func observeWorkspaceStop(root string, job workspaceStopJob) (bool, error) {
	current, err := readWorkspaceStopSession(root, job)
	if errors.Is(err, errStopRunChanged) {
		return true, failWorkspaceStop(root, job, err)
	}
	if err != nil {
		return false, err
	}
	if stopExitRecorded(current) {
		return true, setWorkspaceStopPhase(root, job, stopClosing, time.Now().Add(5*time.Second))
	}
	if job.Phase != stopObserving && !processGroupActive(job.request.Session.ProcessGroup) {
		return true, setWorkspaceStopPhase(root, job, stopObserving, time.Now().Add(12*time.Second))
	}
	if time.Now().Before(job.deadline) {
		return false, nil
	}
	if job.Phase == stopDispatching {
		err = errors.New("Stop signal outcome is unknown. Review the current run before trying again.")
	} else if job.Phase == stopWaitingExit {
		err = errors.New("Session is still closing. Review it before trying again.")
	} else {
		err = errors.New("Final Session exit observation is still pending. Review the Session before closing its pane.")
	}
	return true, failWorkspaceStop(root, job, err)
}

func stopExitRecorded(s session) bool {
	return s.ProcessGroup == 0 && s.LastExitAt != nil && (s.LastStartedAt == nil || !s.LastExitAt.Before(*s.LastStartedAt))
}

func sameWorkspaceStopRun(s, expected session) bool {
	return s.RunToken == expected.RunToken && s.HerdrSocket == expected.HerdrSocket &&
		s.HerdrSocketIdentity == expected.HerdrSocketIdentity && s.HerdrPane == expected.HerdrPane &&
		s.HerdrTab == expected.HerdrTab && sameProfileBinding(s.Profile, expected.Profile) &&
		(s.ProcessGroup == expected.ProcessGroup || s.ProcessGroup == 0)
}

func readWorkspaceStopSession(root string, job workspaceStopJob) (session, error) {
	var current session
	live, err := withLiveSessionSet(root, syscall.LOCK_SH, func(set string) error {
		if set != job.set {
			return errStopRunChanged
		}
		s, err := getLiveSession(root, set, job.SessionID)
		if errors.Is(err, errSessionNotFound) || err == nil && !sameWorkspaceStopRun(s, job.request.Session) {
			return errStopRunChanged
		}
		current = s
		return err
	})
	if err == nil && !live {
		err = errStopRunChanged
	}
	return current, err
}

func finishWorkspaceStop(root string, job workspaceStopJob) error {
	lock, err := lockSession(job.SessionID)
	if err != nil {
		return err
	}
	defer lock.Close()
	s, err := readWorkspaceStopSession(root, job)
	if err != nil {
		return err
	}
	if !stopExitRecorded(s) {
		return errors.New("final Session exit changed before closing the terminal")
	}
	if job.Kind == reconfigureKind {
		return setWorkspaceStopPhase(root, job, reconfigureApplying, time.Now().Add(25*time.Second))
	}
	if s.HerdrPane != "" && job.Kind != stopKeepPaneKind {
		if err := (harborService{}).closeStoppedPane(s, job.request.Observation, job.Kind == stopSessionKind); err != nil {
			return err
		}
	}
	if job.Kind == stopRemoveKind {
		return completeWorkspaceStopRemoval(root, job, s)
	}
	return setWorkspaceStopPhase(root, job, stopCompleted, time.Time{})
}

func completeWorkspaceStopRemoval(root string, job workspaceStopJob, reviewed session) error {
	live, err := withLiveSessionSet(root, syscall.LOCK_EX, func(set string) error {
		if set != job.set {
			return errStopRunChanged
		}
		staged, err := stageRemovedStoppedPreviews(root, []session{reviewed}, nil)
		if err != nil {
			return err
		}
		if err := writeWorkspaceState(root, func(tx *sql.Tx) error {
			s, err := queryLiveSession(tx, set, job.SessionID)
			if err != nil {
				return err
			}
			if !sameSession(s, reviewed) || !stopExitRecorded(s) {
				return errStopRunChanged
			}
			if _, err := tx.Exec("DELETE FROM live_sessions WHERE session_set = ? AND id = ?", set, s.ID); err != nil {
				return err
			}
			return transitionWorkspaceStop(tx, job, stopCompleted, time.Time{}, "")
		}); err != nil {
			staged.rollback()
			return err
		}
		_ = staged.commit()
		cleanupSessionAGYSnapshots(reviewed)
		cleanupSessionCodexSnapshots(reviewed)
		cleanupSessionContextNotices(reviewed)
		return nil
	})
	if err == nil && !live {
		return errStopRunChanged
	}
	return err
}

func failWorkspaceStop(root string, job workspaceStopJob, cause error) error {
	status := func(tx *sql.Tx) error {
		return transitionWorkspaceStop(tx, job, stopFailed, time.Time{}, cause.Error())
	}
	switch job.Phase {
	case stopDispatching, stopWaitingExit, stopObserving:
		live, err := withLiveSessionSet(root, syscall.LOCK_EX, func(set string) error {
			return writeWorkspaceState(root, func(tx *sql.Tx) error {
				if set == job.set {
					err := editLiveSessionInTx(tx, set, job.SessionID, func(s *session) error {
						if sameWorkspaceStopRun(*s, job.request.Session) && s.ProcessGroup != 0 {
							s.StopRequested = false
						}
						return nil
					})
					if err != nil && !errors.Is(err, errSessionNotFound) {
						return err
					}
				}
				return status(tx)
			})
		})
		if live || err != nil {
			return err
		}
	}
	return writeWorkspaceState(root, status)
}

func setWorkspaceStopPhase(root string, job workspaceStopJob, phase string, deadline time.Time) error {
	return writeWorkspaceState(root, func(tx *sql.Tx) error {
		return transitionWorkspaceStop(tx, job, phase, deadline, "")
	})
}

func transitionWorkspaceStop(tx *sql.Tx, job workspaceStopJob, phase string, deadline time.Time, message string) error {
	var deadlineMS int64
	if !deadline.IsZero() {
		deadlineMS = deadline.UnixMilli()
	}
	result, err := tx.Exec(`UPDATE session_stop_jobs SET phase = ?, deadline_ms = ?, error = ?
		WHERE id = ? AND phase = ?`, phase, deadlineMS, message, job.ID, job.Phase)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return errors.New("Session stop phase changed while applying the operation")
	}
	return nil
}

func waitWorkspaceStop(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
