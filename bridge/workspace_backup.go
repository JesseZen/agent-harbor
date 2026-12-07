package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"time"
)

const workspaceBackupEndpoint = "/v1/backup"

type workspaceBackupRequest struct {
	OperationID    string   `json:"operation_id"`
	Tags           []string `json:"tags,omitempty"`
	AllowNewWriter bool     `json:"allow_new_writer,omitempty"`
	Prune          bool     `json:"prune,omitempty"`
}

type workspaceBackupJob struct {
	OperationID string           `json:"operation_id"`
	Phase       string           `json:"phase"`
	Repository  string           `json:"repository"`
	Result      *backupRunResult `json:"result,omitempty"`
	Error       string           `json:"error,omitempty"`
	request     workspaceBackupRequest
	candidate   *backupRunResult
}

const workspaceBackupJobColumns = "id, phase, repository, request, result, error"

func scanWorkspaceBackupJob(row *sql.Row) (workspaceBackupJob, error) {
	var job workspaceBackupJob
	var request, result []byte
	err := row.Scan(&job.OperationID, &job.Phase, &job.Repository, &request, &result, &job.Error)
	if err != nil {
		return job, err
	}
	if err := json.Unmarshal(request, &job.request); err != nil || job.request.OperationID != job.OperationID {
		return workspaceBackupJob{}, errors.New("invalid stored backup request")
	}
	if len(result) != 0 {
		var saved backupRunResult
		if err := json.Unmarshal(result, &saved); err != nil {
			return workspaceBackupJob{}, errors.New("invalid stored backup result")
		}
		if job.Phase == "running" {
			job.candidate = &saved
		} else {
			job.Result = &saved
		}
	}
	return job, nil
}

func readWorkspaceBackupJob(root, id string) (workspaceBackupJob, error) {
	var job workspaceBackupJob
	err := readWorkspaceState(root, func(tx *sql.Tx) error {
		var err error
		if id == "" {
			job, err = scanWorkspaceBackupJob(tx.QueryRow("SELECT " + workspaceBackupJobColumns + " FROM backup_jobs ORDER BY rowid DESC LIMIT 1"))
		} else {
			job, err = scanWorkspaceBackupJob(tx.QueryRow("SELECT "+workspaceBackupJobColumns+" FROM backup_jobs WHERE id = ?", id))
		}
		return err
	})
	return job, err
}

func submitWorkspaceBackup(root string, request workspaceBackupRequest) (workspaceBackupJob, error) {
	if !validID(request.OperationID) {
		return workspaceBackupJob{}, errors.New("workspace backup requires a valid operation ID")
	}
	encoded, err := json.Marshal(request)
	if err != nil {
		return workspaceBackupJob{}, err
	}
	checkRequest := func(job workspaceBackupJob) (workspaceBackupJob, error) {
		previous, err := json.Marshal(job.request)
		if err != nil || !bytes.Equal(encoded, previous) {
			return workspaceBackupJob{}, errors.New("backup operation ID is already bound to another request")
		}
		return job, nil
	}
	job, err := readWorkspaceBackupJob(root, request.OperationID)
	if err == nil {
		return checkRequest(job)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return workspaceBackupJob{}, err
	}
	cfg, err := backupConfigRequired(root)
	if err != nil {
		return workspaceBackupJob{}, err
	}
	if _, scoped, err := parseWorkspaceS3(cfg.Repository); err != nil {
		return workspaceBackupJob{}, err
	} else if !scoped {
		return workspaceBackupJob{}, errors.New("workspace backup jobs require an isolated S3 repository")
	}
	err = writeWorkspaceState(root, func(tx *sql.Tx) error {
		if _, err := tx.Exec("INSERT INTO backup_jobs (id, phase, repository, request) VALUES (?, 'queued', ?, ?) ON CONFLICT(id) DO NOTHING", request.OperationID, cfg.Repository, encoded); err != nil {
			return err
		}
		job, err = scanWorkspaceBackupJob(tx.QueryRow("SELECT "+workspaceBackupJobColumns+" FROM backup_jobs WHERE id = ?", request.OperationID))
		return err
	})
	if err != nil {
		return workspaceBackupJob{}, err
	}
	return checkRequest(job)
}

func nextWorkspaceBackup(root string) (workspaceBackupJob, error) {
	var job workspaceBackupJob
	err := writeWorkspaceState(root, func(tx *sql.Tx) error {
		var err error
		job, err = scanWorkspaceBackupJob(tx.QueryRow("SELECT " + workspaceBackupJobColumns +
			" FROM backup_jobs WHERE phase IN ('queued', 'running') ORDER BY rowid LIMIT 1"))
		if err != nil {
			return err
		}
		_, err = tx.Exec("UPDATE backup_jobs SET phase = 'running' WHERE id = ?", job.OperationID)
		return err
	})
	return job, err
}

func saveWorkspaceBackupCandidate(root, operation string, candidate backupRunResult) error {
	data, err := json.Marshal(candidate)
	if err != nil {
		return err
	}
	return writeWorkspaceState(root, func(tx *sql.Tx) error {
		updated, err := tx.Exec("UPDATE backup_jobs SET result = ? WHERE id = ? AND phase = 'running' AND result IS NULL", data, operation)
		if err != nil {
			return err
		}
		count, err := updated.RowsAffected()
		if err == nil && count != 1 {
			return errors.New("backup operation could not record its upload")
		}
		return err
	})
}

func runWorkspaceBackup(ctx context.Context, root string, job workspaceBackupJob) error {
	unlock, err := lockBackupContext(ctx, root, false)
	if err != nil {
		return err
	}
	defer unlock()
	result, runErr := backupRunLocked(ctx, root, backupRunOptions{
		Trigger: backupTriggerManual, ExtraTags: job.request.Tags, AllowNewWriter: job.request.AllowNewWriter,
		Prune: job.request.Prune, operationID: job.OperationID, operationRepo: job.Repository, operationCandidate: job.candidate,
	})
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(runErr, errWorkspaceS3PublicationUnconfirmed) {
		// Keep the verified upload while its publication outcome is unknown.
		// Another attempt reconciles the same conditional S3 object.
		err := writeWorkspaceState(root, func(tx *sql.Tx) error {
			_, err := tx.Exec("UPDATE backup_jobs SET error = ? WHERE id = ? AND phase = 'running'", runErr.Error(), job.OperationID)
			return err
		})
		return errors.Join(runErr, err)
	}
	phase, detail := "completed", ""
	if runErr != nil {
		phase, detail = "failed", runErr.Error()
	}
	data, err := json.Marshal(result)
	if err != nil {
		return err
	}
	return writeWorkspaceState(root, func(tx *sql.Tx) error {
		_, err := tx.Exec("UPDATE backup_jobs SET phase = ?, result = ?, error = ? WHERE id = ? AND phase = 'running'", phase, data, detail, job.OperationID)
		return err
	})
}

func drainWorkspaceBackups(ctx context.Context, root string, wake <-chan struct{}) {
	for ctx.Err() == nil {
		job, err := nextWorkspaceBackup(root)
		if err == nil {
			err = runWorkspaceBackup(ctx, root, job)
			if err == nil {
				continue
			}
		}
		var retry <-chan time.Time
		if errors.Is(err, errWorkspaceS3PublicationUnconfirmed) {
			retry = time.After(10 * time.Second)
		} else if !errors.Is(err, sql.ErrNoRows) {
			retry = time.After(time.Second)
		}
		select {
		case <-ctx.Done():
		case <-wake:
		case <-retry:
		}
	}
}

type workspaceBackupResponse struct {
	Job   workspaceBackupJob `json:"job"`
	Error string             `json:"error,omitempty"`
}

func registerWorkspaceBackupRoute(mux *http.ServeMux, root string, wake chan<- struct{}) {
	reply := func(w http.ResponseWriter, job workspaceBackupJob, err error) {
		response := workspaceBackupResponse{Job: job}
		if err != nil {
			response.Error = err.Error()
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(response)
	}
	mux.HandleFunc("GET "+workspaceBackupEndpoint, func(w http.ResponseWriter, r *http.Request) {
		id := r.URL.Query().Get("operation")
		if id != "" && !validID(id) {
			reply(w, workspaceBackupJob{}, errors.New("invalid backup operation ID"))
			return
		}
		job, err := readWorkspaceBackupJob(root, id)
		if errors.Is(err, sql.ErrNoRows) || errors.Is(err, os.ErrNotExist) {
			err = errors.New("backup operation was not found")
		}
		reply(w, job, err)
	})
	mux.HandleFunc("POST "+workspaceBackupEndpoint, func(w http.ResponseWriter, r *http.Request) {
		var request workspaceBackupRequest
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, workspaceRequestLimit))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&request); err != nil || dec.Decode(new(json.RawMessage)) != io.EOF {
			reply(w, workspaceBackupJob{}, errors.New("invalid workspace backup request"))
			return
		}
		job, err := submitWorkspaceBackup(root, request)
		if err == nil {
			select {
			case wake <- struct{}{}:
			default:
			}
		}
		reply(w, job, err)
	})
}

func requestWorkspaceBackup(ctx context.Context, operation string, submitted *workspaceBackupRequest) (workspaceBackupJob, error) {
	root, err := bridgeHome()
	if err != nil {
		return workspaceBackupJob{}, err
	}
	connect, cancelConnect := context.WithTimeout(ctx, 5*time.Second)
	defer cancelConnect()
	socket, err := connectWorkspaceService(connect, root)
	if err != nil {
		return workspaceBackupJob{}, err
	}
	var payload any
	if submitted != nil {
		payload = submitted
	}
	request, cancelRequest := context.WithTimeout(ctx, 15*time.Second)
	defer cancelRequest()
	var result workspaceBackupResponse
	if err := callWorkspaceEndpoint(request, socket, workspaceBackupEndpoint, operation, payload, &result); err != nil {
		return workspaceBackupJob{}, err
	}
	if result.Error != "" {
		return result.Job, errors.New(result.Error)
	}
	return result.Job, nil
}

func waitWorkspaceBackup(ctx context.Context, job workspaceBackupJob) (workspaceBackupJob, error) {
	ticker := time.NewTicker(350 * time.Millisecond)
	defer ticker.Stop()
	for job.Phase == "queued" || job.Phase == "running" {
		select {
		case <-ctx.Done():
			return job, ctx.Err()
		case <-ticker.C:
		}
		updated, err := requestWorkspaceBackup(ctx, job.OperationID, nil)
		if err != nil {
			return job, err
		}
		job = updated
	}
	if job.Error != "" {
		return job, errors.New(job.Error)
	}
	return job, nil
}

func (r backupRestic) publishWorkspaceBackupCandidate(ctx context.Context, operation string, candidate backupRunResult) error {
	manifest := candidate.Manifest
	if r.s3Receipts == nil || manifest == nil || manifest.BackupOperationID != operation || !validRestoreSnapshotID(candidate.SnapshotID) ||
		manifest.LogicalWorkspaceID != r.s3Receipts.target.logicalID || manifest.SourceWorkspaceID != r.s3Receipts.target.instanceID {
		return errors.New("recorded checkpoint does not match the backup operation")
	}
	data, err := json.Marshal(manifest)
	if err != nil {
		return err
	}
	receipt := r.s3Receipts.receipt(candidate.SnapshotID, *manifest, data)
	if err := r.s3Receipts.verify(ctx, receipt); err == nil {
		return nil
	} else if !errors.Is(err, errWorkspaceS3ReceiptMissing) {
		return err
	}
	path, err := r.snapshotContents(ctx, candidate.SnapshotID, manifest)
	if err != nil {
		return err
	}
	stored, err := r.dumpManifest(ctx, candidate.SnapshotID, path, manifest.SourceWorkspaceID)
	if err != nil {
		return err
	}
	if _, err := verifiedBackupManifestJSON(*manifest, stored); err != nil {
		return err
	}
	return r.s3Receipts.publish(ctx, receipt)
}
