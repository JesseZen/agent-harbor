package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkspaceReplacementRetainsArchiveUntilReceiptCommits(t *testing.T) {
	base, root, _ := backupRestoreFixture(t)
	if err := ensureHome(root); err != nil {
		t.Fatal(err)
	}
	cfg := defaultBackupConfig()
	cfg.Repository = filepath.Join(base, "repo")
	if err := writeBackupConfig(root, cfg); err != nil {
		t.Fatal(err)
	}
	id := strings.Repeat("c", 32)
	request := backupReplaceRequest{JobID: id, SnapshotID: restoreFixtureSnapshot,
		TargetWorkspaceID: restoreFixtureWorkspace, Repository: cfg.Repository}
	if err := saveBackupReplaceFixture(root, backupReplaceJob{Request: request, Status: backupReplaceJobRunning}); err != nil {
		t.Fatal(err)
	}
	tx := restoreTransaction{root: root, replacementID: id}
	if err := tx.createStage(); err != nil {
		t.Fatal(err)
	}
	for dir, saved := range map[string]string{root: "previous state", tx.next: "replacement state"} {
		backupFixtureJSON(t, filepath.Join(dir, "profiles.json"), profileRegistry{
			Version: 1, WorkspaceID: request.TargetWorkspaceID, Profiles: []profile{},
		})
		backupFixtureWrite(t, filepath.Join(dir, "shortcuts.json"), saved)
	}
	result := restoreResult{Mode: restoreReplace, SnapshotID: request.SnapshotID, TargetWorkspaceID: request.TargetWorkspaceID,
		SourceWorkspaceID: strings.Repeat("d", 32), Repository: request.Repository, ManualSteps: []string{"Review the connection"}}
	if err := tx.prepareSwitch(result, id, []string{"profiles.json", "shortcuts.json"}); err != nil {
		t.Fatal(err)
	}
	if err := tx.archiveReplaceProjectOverlays(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	tx.journal.ReplacementResult = replacementReceipt(result)
	if err := tx.switchState(); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := recoverWorkspaceReplacementStage(ctx, root); err == nil ||
		!strings.Contains(err.Error(), "before switching workspace state") {
		t.Fatalf("accepted a receipt before the SQLite job reached switching: %v", err)
	}
	var journal restoreReplaceJournal
	if err := readRestoreJSON(restoreReplaceJournalFile(tx.stage), &journal); err != nil || journal.Phase != "archived" {
		t.Fatalf("receipt failure lost the archive recovery journal: %+v / %v", journal, err)
	}
	if err := advanceFreshRestoreJob(root, id, freshRestoreExtracting); err != nil {
		t.Fatal(err)
	}
	if err := advanceFreshRestoreJob(root, id, freshRestoreSwitching); err != nil {
		t.Fatal(err)
	}
	if err := recoverWorkspaceReplacementStage(ctx, root); err != nil {
		t.Fatal(err)
	}
	saved, err := readBackupReplaceJob(root, id)
	if err != nil || saved.Status != backupReplaceJobSucceeded || saved.FinishedAt == nil || saved.Result == nil ||
		saved.Result.OldStateArchive != filepath.Join(root, tx.journal.ArchiveRel) ||
		len(saved.Result.ManualSteps) != 1 || saved.Result.TargetWorkspaceID != request.TargetWorkspaceID {
		t.Fatalf("recovered job lost its exact replacement result: %+v / %v", saved, err)
	}
	if got := backupFixtureMustRead(t, filepath.Join(saved.Result.OldStateArchive, "state", "shortcuts.json")); got != "previous state" {
		t.Fatalf("replacement archive lost the old state: %q", got)
	}
	if got := backupFixtureMustRead(t, filepath.Join(root, "shortcuts.json")); got != "replacement state" {
		t.Fatalf("recovery did not retain the committed workspace: %q", got)
	}
	if _, err := os.Stat(tx.stage); !os.IsNotExist(err) {
		t.Fatalf("completed replacement staging remains: %v", err)
	}
}
