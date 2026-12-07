package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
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

func TestWorkspaceS3QueueKeepsCallerCredentialsInMemory(t *testing.T) {
	_, root, cfg := backupTestWorkspaceSetup(t)
	repo, err := scopedS3Repository("s3:https://localhost/bucket/checkpoints", backupTestWorkspace)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Repository = repo
	if err := writeBackupConfig(root, cfg); err != nil {
		t.Fatal(err)
	}
	if err := writeWorkspaceState(root, func(*sql.Tx) error { return nil }); err != nil {
		t.Fatal(err)
	}
	caller := workspaceBackupSubmission{
		workspaceBackupRequest: workspaceBackupRequest{OperationID: "0123456789abcdef0123456789abcdef"},
		Environment: map[string]string{
			"AWS_ACCESS_KEY_ID": "fixture-access", "AWS_SECRET_ACCESS_KEY": "caller-fixture-secret", "AWS_DEFAULT_REGION": "us-east-1",
		},
	}
	submissionQueue := &workspaceBackupQueue{}
	job, err := submissionQueue.submit(root, caller)
	if err != nil || !job.request.NeedsCallerEnvironment {
		t.Fatalf("submit an environment-backed job: %+v, %v", job, err)
	}
	err = readWorkspaceState(root, func(tx *sql.Tx) error {
		var data string
		if err := tx.QueryRow("SELECT request FROM backup_jobs WHERE id = ?", job.OperationID).Scan(&data); err != nil {
			return err
		}
		if strings.Contains(data, "caller-fixture-secret") || strings.Contains(data, "s3_environment") {
			t.Error("stored backup request contains transient credentials")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	q := workspaceBackupQueue{environment: make(map[string]map[string]string)}
	if _, _, err := q.next(root); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("job ran without its caller credentials: %v", err)
	}
	backend := backupBackendRepositoryPrefix + repo + "\nAWS_ACCESS_KEY_ID=file-access\nAWS_SECRET_ACCESS_KEY=file-secret\nAWS_DEFAULT_REGION=us-east-1\n"
	backupTestWrite(t, backupBackendEnvPath(root), backend, 0600)
	file := workspaceBackupSubmission{
		workspaceBackupRequest: workspaceBackupRequest{OperationID: "1123456789abcdef0123456789abcdef"},
		Environment:            map[string]string{},
	}
	if job, err := submissionQueue.submit(root, file); err != nil || job.request.NeedsCallerEnvironment {
		t.Fatalf("submit a file-backed job: %+v, %v", job, err)
	}
	job, env, err := q.next(root)
	if err != nil || job.OperationID != file.OperationID || env == nil || len(env) != 0 {
		t.Fatalf("a waiting operation blocked a file-backed job: %+v, %v", job, err)
	}
	q.environment[caller.OperationID] = caller.Environment
	job, env, err = q.next(root)
	if err != nil || job.OperationID != caller.OperationID || env["AWS_SECRET_ACCESS_KEY"] != caller.Environment["AWS_SECRET_ACCESS_KEY"] {
		t.Fatalf("resupply credentials to the waiting job: %+v, %v", job, err)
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

func FuzzWorkspaceS3RetentionIgnoresIncompleteCheckpoints(f *testing.F) {
	f.Add([]byte{0, 0, 0}, uint8(1), uint8(0), uint8(0), uint8(0))
	f.Add([]byte{0, 1, 1, 2, 3, 2}, uint8(2), uint8(1), uint8(4), uint8(2))
	f.Fuzz(func(t *testing.T, tags []byte, last, hourly, daily, weekly uint8) {
		tags = tags[:min(len(tags), 96)]
		now := time.Date(2026, 1, 1, 0, 15, 0, 0, time.UTC)
		retention := backupRetention{KeepLast: int(last % 8), KeepHourly: int(hourly % 8),
			KeepDaily: int(daily % 8), KeepWeekly: int(weekly % 8)}
		published := make([]resticBackupSnapshot, 0, len(tags))
		mixed := []resticBackupSnapshot{{backupSnapshot: backupSnapshot{
			ID: "future", Time: now.Add(time.Minute), Complete: true, Tags: []string{"manual", "0"},
		}}}
		for index, tag := range tags {
			group := fmt.Sprint(tag % 4)
			point := backupSnapshot{ID: fmt.Sprintf("%064x", index+1), Time: now.Add(-time.Duration(index) * 53 * time.Minute),
				Complete: true, Tags: []string{"manual", group}}
			published = append(published, resticBackupSnapshot{backupSnapshot: point})
			pending := point
			pending.ID, pending.Complete = fmt.Sprintf("%064x", index+len(tags)+1), false
			point.Tags = []string{group, "manual", group}
			mixed = append(mixed, resticBackupSnapshot{backupSnapshot: pending}, resticBackupSnapshot{backupSnapshot: point})
		}
		mixed = append(mixed, resticBackupSnapshot{backupSnapshot: backupSnapshot{ID: "unknown-time", Complete: true}})
		want := expiredWorkspaceCheckpoints(published, retention, now)
		if got := expiredWorkspaceCheckpoints(mixed, retention, now); !slices.Equal(got, want) {
			t.Fatalf("an unpublished, future, or undated checkpoint or a reordered tag changed retention: got %v, want %v", got, want)
		}
	})
}

func TestWorkspaceS3PublicationDistinguishesConflictFromUnknownOutcome(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		want   error
	}{
		{name: "response unreadable", status: http.StatusServiceUnavailable, want: errWorkspaceS3PublicationUnconfirmed},
		{name: "ambiguous precondition", status: http.StatusNotFound, want: errWorkspaceS3PublicationUnconfirmed},
		{name: "conflicting record", status: http.StatusOK, want: errWorkspaceS3ReceiptConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPut {
					if r.Header.Get("If-None-Match") != "*" {
						t.Error("S3 publication was not conditional")
					}
					w.WriteHeader(http.StatusPreconditionFailed)
					return
				}
				w.WriteHeader(tc.status)
				if tc.status == http.StatusOK {
					_, _ = w.Write([]byte(`{"version":1,"manifest_sha256":"conflicting"}`))
				}
			}))
			defer server.Close()
			env := []string{"AWS_DEFAULT_REGION=us-east-1", "AWS_ACCESS_KEY_ID=fixture", "AWS_SECRET_ACCESS_KEY=fixture-secret"}
			r, err := openWorkspaceS3Receipts(workspaceS3Target{endpoint: server.URL, bucket: "fixture"}, env)
			if err != nil {
				t.Fatal(err)
			}
			clientOptions := r.client.Options()
			clientOptions.Retryer = aws.NopRetryer{}
			r.client = s3.New(clientOptions)
			if err := r.publish(t.Context(), workspaceS3Receipt{Version: 1, SnapshotID: restoreFixtureSnapshot}); !errors.Is(err, tc.want) {
				t.Fatalf("publication = %v, want %v", err, tc.want)
			}
		})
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
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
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

	verifyWorkspaceBackupServiceReplay(t, ctx, newRoot, b.Repository)
	verifyWorkspaceScheduleReplay(t, ctx, newRoot)
	verifyWorkspaceLifecycleBackupHooks(t, ctx, newRoot)

	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", root)
	listed, err = service.BackupSnapshots(ctx, backupListOptions{})
	if err != nil || !slices.EqualFunc(listed, []string{first.SnapshotID}, func(snapshot backupSnapshot, id string) bool { return snapshot.ID == id }) {
		t.Fatalf("destination changed source visibility: %+v, %v", listed, err)
	}
}

func verifyWorkspaceLifecycleBackupHooks(t *testing.T, ctx context.Context, root string) {
	t.Helper()
	var originals []workspaceBackupJob
	if !t.Run("lifecycle backups", func(t *testing.T) {
		startWorkspaceRestoreTestService(t, root)
		maybeRunStopBackupHook()
		stop, err := readWorkspaceBackupJob(root, "")
		if err != nil || stop.Phase != "completed" || stop.Result == nil || stop.Result.Trigger != backupTriggerStop ||
			stop.request.StopDeadlineMS == 0 || stop.Result.Manifest == nil || stop.Result.Manifest.BackupOperationID != stop.OperationID {
			t.Fatalf("stop hook did not publish a durable checkpoint: %+v / %v", stop, err)
		}
		if err := maybeRunPreUpdateBackup(); err != nil {
			t.Fatal(err)
		}
		update, err := readWorkspaceBackupJob(root, "")
		if err != nil || update.Phase != "completed" || update.Result == nil || update.Result.Trigger != backupTriggerPreUpdate ||
			update.OperationID == stop.OperationID || update.Result.Manifest == nil || update.Result.Manifest.BackupOperationID != update.OperationID {
			t.Fatalf("pre-update hook did not wait for its own checkpoint: %+v / %v", update, err)
		}
		originals = []workspaceBackupJob{stop, update}
	}) {
		t.FailNow()
	}
	r, err := backupReader(backupListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	before, err := r.snapshots(ctx, backupListOptions{IncludeIncomplete: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, original := range originals {
		if original.request.Trigger == backupTriggerStop {
			// Simulate loss after the local publication grant but before a
			// receipt reached S3. The test repository belongs to this fixture.
			if _, err := r.s3Receipts.client.DeleteObject(ctx, &s3.DeleteObjectInput{
				Bucket: aws.String(r.s3Receipts.target.bucket), Key: aws.String(r.s3Receipts.receiptKey(original.Result.SnapshotID)),
			}); err != nil {
				t.Fatal(err)
			}
		}
		if err := writeWorkspaceState(root, func(tx *sql.Tx) error {
			if original.request.Trigger == backupTriggerStop {
				_, err := tx.Exec(`UPDATE backup_jobs SET phase = 'running',
					request = CAST(json_set(CAST(request AS TEXT), '$.stop_deadline_ms', ?) AS BLOB) WHERE id = ?`,
					time.Now().Add(-time.Second).UnixMilli(), original.OperationID)
				return err
			}
			_, err := tx.Exec("UPDATE backup_jobs SET phase = 'running' WHERE id = ?", original.OperationID)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		t.Run(original.request.Trigger+" replays publication after service restart", func(t *testing.T) {
			startWorkspaceRestoreTestService(t, root)
			result, err := (harborBackupUIController{}).ResumeBackup(ctx, original.OperationID)
			if err != nil || result.SnapshotID != original.Result.SnapshotID || result.Trigger != original.Result.Trigger {
				t.Fatalf("service restart changed lifecycle checkpoint: %+v / %v", result, err)
			}
		})
	}
	after, err := r.snapshots(ctx, backupListOptions{IncludeIncomplete: true})
	if err != nil || len(after) != len(before) {
		t.Fatalf("lifecycle replay uploaded another snapshot: %+v / %v", after, err)
	}
}

func verifyWorkspaceScheduleReplay(t *testing.T, ctx context.Context, root string) {
	t.Helper()
	if _, err := (harborService{}).BackupUpdateConfig(func(cfg *backupConfig) error {
		cfg.ScheduleMinutes = 5
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	r, err := backupReader(backupListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var job workspaceBackupJob
	if !t.Run("scheduled backup", func(t *testing.T) {
		startWorkspaceRestoreTestService(t, root)
		if err := startBackupDaemon(root); err != nil {
			t.Fatal(err)
		}
		schedule, err := readWorkspaceSchedule(root)
		if err != nil {
			t.Fatal(err)
		}
		if err := enqueueWorkspaceSchedule(root, schedule, time.Unix(0, schedule.nextAt)); err != nil {
			t.Fatal(err)
		}
		if err := startBackupDaemon(root); err != nil {
			t.Fatal(err)
		}
		job, err = readWorkspaceBackupJob(root, "")
		if err != nil || job.request.ScheduleEpoch != schedule.epoch {
			t.Fatalf("scheduled submission: %+v / %v", job, err)
		}
		job, err = waitWorkspaceBackup(ctx, job)
		if err != nil || job.Phase != "completed" || job.Result == nil || job.Result.Manifest == nil ||
			job.Result.Trigger != backupTriggerSchedule || job.Result.Manifest.BackupOperationID != job.OperationID {
			t.Fatalf("scheduled result: %+v / %v", job, err)
		}
	}) {
		t.FailNow()
	}
	before, err := r.snapshots(ctx, backupListOptions{IncludeIncomplete: true})
	if err != nil {
		t.Fatal(err)
	}
	// Recreate the durable boundary immediately after granting publication,
	// with the real restic upload still present in this isolated repository.
	if _, err := r.s3Receipts.client.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket: aws.String(r.s3Receipts.target.bucket), Key: aws.String(r.s3Receipts.receiptKey(job.Result.SnapshotID)),
	}); err != nil {
		t.Fatal(err)
	}
	if err := writeWorkspaceState(root, func(tx *sql.Tx) error {
		_, err := tx.Exec("UPDATE backup_jobs SET phase = 'running' WHERE id = ?", job.OperationID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := stopBackupDaemon(root); err != nil {
		t.Fatal(err)
	}
	t.Run("replay granted publication after stopping the schedule", func(t *testing.T) {
		startWorkspaceRestoreTestService(t, root)
		if status := readBackupDaemonStatus(root); status.Running {
			t.Fatalf("workspace restart restarted disabled schedule: %+v", status)
		}
		result, err := (harborBackupUIController{}).ResumeBackup(ctx, job.OperationID)
		if err != nil || result.SnapshotID != job.Result.SnapshotID || result.Trigger != backupTriggerSchedule {
			t.Fatalf("stopped schedule did not reconcile its exact upload: %+v / %v", result, err)
		}
		after, err := r.snapshots(ctx, backupListOptions{IncludeIncomplete: true})
		if err != nil || len(after) != len(before) {
			t.Fatalf("replay uploaded another snapshot: %+v / %v", after, err)
		}
	})
}

func verifyWorkspaceBackupServiceReplay(t *testing.T, ctx context.Context, root, repository string) {
	t.Helper()
	r, err := backupReader(backupListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	beforeReview, err := r.snapshots(ctx, backupListOptions{})
	if err != nil || len(beforeReview) == 0 {
		t.Fatalf("writer review needs a current checkpoint: %+v, %v", beforeReview, err)
	}
	request := workspaceBackupRequest{
		OperationID: "0123456789abcdef0123456789abcdef", Tags: []string{"replay-fixture"}, AllowNewWriter: true,
	}
	var original backupRunResult
	if !t.Run("durable backup", func(t *testing.T) {
		startWorkspaceRestoreTestService(t, root)
		_, err := (harborBackupUIController{}).RunNow(ctx, &backupWriterReview{Repository: repository})
		var stale *backupWriterReviewRequired
		if !errors.As(err, &stale) || stale.review.Latest.ID != beforeReview[0].ID {
			t.Fatalf("service lost the updated writer review: %v", err)
		}
		request.WriterReview = &stale.review
		job, err := requestWorkspaceBackup(ctx, "", &request)
		if err != nil || job.OperationID != request.OperationID || job.Repository != repository {
			t.Fatalf("submit durable backup: %+v, %v", job, err)
		}
		job, err = waitWorkspaceBackup(ctx, job)
		if err != nil || job.Phase != "completed" || job.Result == nil || job.Result.Manifest == nil ||
			!validRestoreSnapshotID(job.Result.SnapshotID) || job.Result.Manifest.BackupOperationID != request.OperationID {
			t.Fatalf("completed durable backup: %+v, %v", job, err)
		}
		original = *job.Result
	}) {
		t.FailNow()
	}
	before, err := r.snapshots(ctx, backupListOptions{IncludeIncomplete: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, completed := range []bool{false, true} {
		name := "restart before publication"
		if completed {
			name = "restart after publication"
		} else if _, err := r.s3Receipts.client.DeleteObject(ctx, &s3.DeleteObjectInput{
			Bucket: aws.String(r.s3Receipts.target.bucket), Key: aws.String(r.s3Receipts.receiptKey(original.SnapshotID)),
		}); err != nil {
			t.Fatal(err)
		}
		// Restore the persisted pre-publication row, as if the service exited
		// before committing its terminal task state.
		if err := writeWorkspaceState(root, func(tx *sql.Tx) error {
			_, err := tx.Exec("UPDATE backup_jobs SET phase = 'running' WHERE id = ?", request.OperationID)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		t.Run(name, func(t *testing.T) {
			startWorkspaceRestoreTestService(t, root)
			controller := harborBackupUIController{}
			overview, err := controller.Overview(ctx)
			if err != nil || overview.ActiveBackup == nil || overview.ActiveBackup.OperationID != request.OperationID ||
				overview.ActiveBackup.Phase != "running" || !overview.ActiveBackup.AwaitingCredentials {
				t.Fatalf("persisted job did not wait for fresh credentials: %+v, %v", overview.ActiveBackup, err)
			}
			result, err := controller.ResumeBackup(ctx, request.OperationID)
			if err != nil || result.SnapshotID != original.SnapshotID ||
				result.FilesTotal != original.FilesTotal || result.BytesAdded != original.BytesAdded {
				t.Fatalf("restarted operation lost its original upload/result: %+v, %v", result, err)
			}
			conflict := request
			conflict.Tags = []string{"different"}
			if _, err := requestWorkspaceBackup(ctx, "", &conflict); err == nil || !strings.Contains(err.Error(), "already bound") {
				t.Fatalf("conflicting submission: %v", err)
			}
			after, err := r.snapshots(ctx, backupListOptions{IncludeIncomplete: true})
			if err != nil || len(after) != len(before) {
				t.Fatalf("replayed operation uploaded again: %+v, %v", after, err)
			}
		})
	}
}
