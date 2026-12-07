package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

func TestWorkspaceS3RejectsUnscopedAlias(t *testing.T) {
	base := "s3:https://localhost/bucket/checkpoints"
	repo, err := scopedS3Repository(base, backupTestWorkspace)
	if err != nil {
		t.Fatal(err)
	}
	alias := strings.Replace(repo, workspaceS3Marker, "%2eharbor-workspaces", 1)
	if _, scoped, err := parseWorkspaceS3(alias); !scoped || err == nil {
		t.Fatalf("encoded alias escaped the isolated repository checks: scoped=%v err=%v", scoped, err)
	}
}

func TestWorkspaceS3RetentionUsesPublishedPeriods(t *testing.T) {
	now := time.Date(2026, 1, 12, 12, 30, 0, 0, time.UTC)
	snapshots := []resticBackupSnapshot{}
	add := func(id string, hoursAgo time.Duration, tag string, complete bool) {
		snapshots = append(snapshots, resticBackupSnapshot{backupSnapshot: backupSnapshot{
			ID: id, Time: now.Add(-hoursAgo), Complete: complete, Tags: []string{tag},
		}})
	}
	add("future", -time.Hour, "manual", true)
	add("pending", 0, "manual", false)
	add("new", time.Minute, "manual", true)
	add("same-period", 2*time.Minute, "manual", true)
	add("other-tag", 3*time.Minute, "schedule", true)
	add("previous-hour", time.Hour, "manual", true)
	add("previous-day", 25*time.Hour, "manual", true)
	add("expired", 50*time.Hour, "manual", true)
	retention := backupRetention{KeepLast: 1, KeepHourly: 2, KeepDaily: 2, KeepWeekly: 1}
	if got := expiredWorkspaceCheckpoints(snapshots, retention, now); !slices.Equal(got, []string{"same-period", "expired"}) {
		t.Fatalf("unexpected expiration plan: %v", got)
	}
}

func TestWorkspaceS3NativeCheckpointHandoff(t *testing.T) {
	endpoint := os.Getenv("AGENT_HARBOR_TEST_S3_ENDPOINT")
	restic := os.Getenv("AGENT_HARBOR_TEST_RESTIC_BIN")
	if endpoint == "" || restic == "" {
		t.Skip("set isolated S3 endpoint and native restic to run this gate")
	}
	dir, root, cfg := backupTestWorkspaceSetup(t)
	t.Setenv("AGENT_HARBOR_RESTIC_BIN", restic)
	t.Setenv("AWS_ACCESS_KEY_ID", "harbor-fixture")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "harbor-fixture-secret")
	t.Setenv("AWS_SESSION_TOKEN", "")
	t.Setenv("AWS_DEFAULT_REGION", "us-east-1")
	t.Setenv("HERDR_SOCKET_PATH", "")
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	id, err := opaqueProfileID()
	if err != nil {
		t.Fatal(err)
	}
	bucket := "harbor-" + id
	base := "s3:" + endpoint + "/" + bucket + "/checkpoints"
	target, err := parseNativeS3Location(base)
	if err != nil {
		t.Fatal(err)
	}
	receipts, err := openWorkspaceS3Receipts(target, os.Environ())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := receipts.client.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket)}); err != nil {
		t.Fatal(err)
	}

	service := harborService{}
	a, err := service.BackupInit(ctx, backupInitRequest{Repository: base, IsolatedS3: true, PasswordFile: cfg.PasswordFile})
	if err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(dir, "project")
	backupTestWrite(t, filepath.Join(project, "source.txt"), "published", 0600)
	if _, err := service.BackupUpdateConfig(func(config *backupConfig) error {
		config.ExtraProjectDirs = []string{project}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	first, err := service.BackupRun(ctx, backupRunOptions{})
	if err != nil || !validRestoreSnapshotID(first.SnapshotID) || first.Manifest.LogicalWorkspaceID != backupTestWorkspace {
		t.Fatalf("source checkpoint: %+v, %v", first, err)
	}
	r, err := backupReader(backupListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	manifest, _, err := service.BackupReadManifest(ctx, first.SnapshotID, backupListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	manifestJSON, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	receipt := r.s3Receipts.receipt(first.SnapshotID, manifest, manifestJSON)
	if err := r.s3Receipts.publish(ctx, receipt); err != nil {
		t.Fatalf("matching publication retry failed: %v", err)
	}
	conflict := r.s3Receipts.receipt(first.SnapshotID, manifest, []byte(`{}`))
	if err := r.s3Receipts.publish(ctx, conflict); err == nil {
		t.Fatal("conflicting publication succeeded")
	}
	if err := r.s3Receipts.verify(ctx, receipt); err != nil {
		t.Fatalf("conflicting publication changed the original record: %v", err)
	}
	// An upload that never reaches publication must remain invisible to restore.
	backupTestWrite(t, filepath.Join(project, "source.txt"), "unpublished", 0600)
	if err := r.run(ctx, nil, "backup", "--tag", backupTagNamespace, "--tag", "ws:"+backupTestWorkspace, project); err != nil {
		t.Fatal(err)
	}
	listed, err := service.BackupSnapshots(ctx, backupListOptions{})
	if err != nil || len(listed) != 1 || listed[0].ID != first.SnapshotID {
		t.Fatalf("unpublished backup was offered: %+v, %v", listed, err)
	}
	raw, err := service.BackupSnapshots(ctx, backupListOptions{IncludeIncomplete: true})
	if err != nil || len(raw) != 2 {
		t.Fatalf("raw listing omitted the unpublished checkpoint: %+v, %v", raw, err)
	}

	newRoot := filepath.Join(dir, "restored")
	newProject := filepath.Join(dir, "restored-project")
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", newRoot)
	restored, err := service.RestoreWorkspace(ctx, restoreOptions{
		Repository: a.Repository, Snapshot: first.SnapshotID, PasswordFile: cfg.PasswordFile,
		SavePassword: true, Confirmed: true, MapDirs: map[string]string{project: newProject},
	})
	if err != nil {
		t.Fatal(err)
	}
	b, configured, err := readBackupConfig(newRoot)
	if err != nil || !configured || b.Repository == a.Repository || restored.BackupRepository != b.Repository ||
		b.WriteAuthorized || !b.S3NeedsInit || b.ParentCheckpoint == nil || b.ParentCheckpoint.SnapshotID != first.SnapshotID {
		t.Fatalf("unexpected destination: %+v, %+v, %v", b, restored, err)
	}
	if got := string(backupTestRead(t, filepath.Join(newProject, "source.txt"))); got != "published" {
		t.Fatalf("restored unpublished data: %q", got)
	}
	if _, err := service.BackupInit(ctx, backupInitRequest{Repository: a.Repository, PasswordFile: cfg.PasswordFile, AllowNewWriter: true}); err == nil ||
		!strings.Contains(err.Error(), "another workspace instance") {
		t.Fatalf("foreign instance initialization: %v", err)
	}
	next, err := service.BackupRun(ctx, backupRunOptions{AllowNewWriter: true})
	if err != nil || !validRestoreSnapshotID(next.SnapshotID) || next.Manifest.LogicalWorkspaceID != first.Manifest.LogicalWorkspaceID ||
		next.Manifest.SourceWorkspaceID == first.Manifest.SourceWorkspaceID ||
		next.Manifest.ParentCheckpoint == nil || next.Manifest.ParentCheckpoint.SnapshotID != first.SnapshotID {
		t.Fatalf("destination checkpoint: %+v, %v", next, err)
	}
	history, err := service.BackupSnapshots(ctx, backupListOptions{WorkspaceHistory: true})
	if err != nil || len(history) != 2 || history[0].ID != next.SnapshotID || history[0].Repository != b.Repository ||
		history[1].ID != first.SnapshotID || history[1].Repository != a.Repository {
		t.Fatalf("workspace history: %+v, %v", history, err)
	}

	if _, err := service.BackupUpdateConfig(func(config *backupConfig) error {
		config.Retention = backupRetention{KeepLast: 1}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	latest, err := service.BackupRun(ctx, backupRunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, dry := range []bool{true, false} {
		pruned, err := service.BackupPrune(ctx, backupPruneOptions{DryRun: dry})
		if err != nil || !slices.Equal(pruned.RemovedIDs, []string{next.SnapshotID}) {
			t.Fatalf("destination retention (dry=%v): %+v, %v", dry, pruned, err)
		}
	}
	history, err = service.BackupSnapshots(ctx, backupListOptions{WorkspaceHistory: true})
	if err != nil || len(history) != 2 || history[0].ID != latest.SnapshotID || history[1].ID != first.SnapshotID {
		t.Fatalf("workspace history after retention: %+v, %v", history, err)
	}

	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", root)
	listed, err = service.BackupSnapshots(ctx, backupListOptions{})
	if err != nil || !slices.EqualFunc(listed, []string{first.SnapshotID}, func(snapshot backupSnapshot, id string) bool { return snapshot.ID == id }) {
		t.Fatalf("destination changed source visibility: %+v, %v", listed, err)
	}
}
