package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
)

type restoreCleanupError struct{ error }

func (e restoreCleanupError) Unwrap() error { return e.error }

func rollbackStageDir(root string) string {
	return filepath.Join(backupRootDir(root), "rollback-stage")
}

func restoreStageDirs(root string) [4]string {
	return [4]string{backupRestoreStageDir(root), freshRestoreStageDir(root), rollbackStageDir(root), replacementOperationStageDir(root)}
}

func recoverRollbackStageIfPresent(ctx context.Context, root string) error {
	return recoverWorkspaceRestoreStage(ctx, root, rollbackStageDir(root))
}

func recoverWorkspaceRestoreStage(ctx context.Context, root, stage string) error {
	if _, err := os.Lstat(stage); os.IsNotExist(err) {
		if _, err := os.Lstat(stage + ".discard"); os.IsNotExist(err) {
			return nil
		} else if err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	tx := restoreTransaction{root: root, stage: stage, prev: filepath.Join(stage, "prev")}
	if err := tx.lockRecovery(); err != nil {
		return err
	}
	defer tx.closeParent()
	defer tx.release()
	if err := restoreCheckPath(tx.prev); err != nil {
		return err
	}
	if _, err := os.Lstat(stage); os.IsNotExist(err) {
		if err := cleanRetiredRestoreStage(stage); err != nil {
			return restoreCleanupError{err}
		}
		return nil
	} else if err != nil {
		return err
	}
	if err := cleanRetiredRestoreStage(stage); err != nil {
		return err
	}
	var journal restoreReplaceJournal
	err := readRestoreJSON(restoreReplaceJournalFile(stage), &journal)
	if os.IsNotExist(err) {
		return discardUnswitchedRestoreStage(stage, tx.prev)
	}
	if err != nil {
		return err
	}
	var committed bool
	if stage == replacementOperationStageDir(root) {
		var archive string
		archive, err = tx.recoverReplaceJournal(ctx, journal, true)
		committed = archive != ""
		if committed {
			if pruneErr := pruneReplaceArchives(root, archive); pruneErr != nil {
				log.Printf("warning: prune replacement archives: %v", pruneErr)
			}
		}
	} else {
		committed, err = tx.recoverRollbackJournal(ctx, journal)
	}
	if committed && err != nil {
		return restoreCleanupError{err}
	}
	return err
}

func (t *restoreTransaction) finishRollback(ctx context.Context, result *restoreResult, runErr *error) {
	var journal restoreReplaceJournal
	err := readRestoreJSON(restoreReplaceJournalFile(t.stage), &journal)
	if err == nil {
		t.committed, err = t.recoverRollbackJournal(ctx, journal)
	}
	if t.committed {
		*runErr = nil
		if err != nil {
			result.Warnings = append(result.Warnings, fmt.Sprintf("rollback staging cleanup at %s: %v", t.stage, err))
		}
	} else if err != nil {
		*runErr = errors.Join(*runErr, fmt.Errorf("rollback recovery data remains at %s: %w", t.stage, err))
	}
}

func (t *restoreTransaction) recoverRollbackJournal(ctx context.Context, journal restoreReplaceJournal) (bool, error) {
	if !journal.Rollback || t.rollbackID != "" && t.rollbackID != journal.JobID {
		return false, errors.New("unexpected restore journal in same-host rollback staging")
	}
	if err := validateReplaceRestoreJournal(journal); err != nil {
		return false, err
	}
	if journal.Phase == "committed" {
		// A journal rename may have succeeded even if its directory sync failed.
		if err := syncRestoreDirectory(t.stage); err != nil {
			return false, err
		}
		if journal.RollbackResult != nil {
			if err := publishRollbackRestoreReceipt(t.root, journal.JobID, journal.RollbackResult); err != nil {
				return false, err
			}
		}
		dirs := map[string]bool{}
		if err := cleanupReplaceProjectScratch(journal, dirs); err != nil {
			return true, err
		}
		if err := syncRestoreDirectories(dirs, true); err != nil {
			return true, err
		}
		return true, discardRestoreStage(t.stage)
	}
	if err := t.lockPreimageReplay(ctx, t.prev, journal.TargetWorkspaceID); err != nil {
		return false, err
	}
	if err := recoverRestorePreimages(ctx, t.root, t.prev, t.stage, journal); err != nil {
		return false, err
	}
	return false, discardRestoreStage(t.stage)
}
