package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const workspaceRestoreEndpoint = "/v1/restore"
const latestWorkspaceRestoreQuery = "latest"
const workspaceRequestLimit = 4 << 20

var errWorkspaceDelivery = errors.New("workspace response was interrupted")

type workspaceRestoreSubmission struct {
	Request       freshRestoreRequest `json:"request"`
	Password      []byte              `json:"password,omitempty"`
	S3Environment map[string]string   `json:"s3_environment"`
}

type workspaceRestoreResponse struct {
	Job     freshRestoreJobStatus `json:"job"`
	Request *freshRestoreRequest  `json:"request,omitempty"`
	Error   string                `json:"error,omitempty"`
	Busy    bool                  `json:"busy,omitempty"`
	Missing bool                  `json:"missing,omitempty"`
}

func workspaceServiceSocket(root string) (string, error) {
	path := filepath.Join(filepath.Dir(workspaceStatePath(root)), "workspace.sock")
	if len(path) < 104 {
		return path, nil
	}
	namespace, err := managedSocketNamespace()
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256([]byte(root))
	return filepath.Join(namespace, fmt.Sprintf("workspace-%x.sock", digest[:16])), nil
}

type workspaceRestoreService interface {
	StartFreshRestore(freshRestoreRequest) (freshRestoreJobStatus, error)
	FreshRestoreStatus() (freshRestoreJobStatus, error)
	FreshRestoreOperationStatus(string) (freshRestoreJobStatus, error)
	LatestRestoreStatus() (freshRestoreJobStatus, error)
}

func workspaceRestoreHandler(service workspaceRestoreService) *http.ServeMux {
	mux := http.NewServeMux()
	reply := func(w http.ResponseWriter, job freshRestoreJobStatus, err error) {
		response := workspaceRestoreResponse{Job: job, Request: job.Request}
		if err != nil {
			response.Error = err.Error()
			response.Busy = errors.Is(err, errFreshRestoreBusy)
			response.Missing = errors.Is(err, errRestoreOperationNotFound)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(response)
	}
	mux.HandleFunc("GET "+workspaceRestoreEndpoint, func(w http.ResponseWriter, r *http.Request) {
		var job freshRestoreJobStatus
		var err error
		switch id := r.URL.Query().Get("operation"); id {
		case "":
			job, err = service.FreshRestoreStatus()
		case latestWorkspaceRestoreQuery:
			job, err = service.LatestRestoreStatus()
		default:
			job, err = service.FreshRestoreOperationStatus(id)
		}
		reply(w, job, err)
	})
	mux.HandleFunc("POST "+workspaceRestoreEndpoint, func(w http.ResponseWriter, r *http.Request) {
		var body workspaceRestoreSubmission
		defer func() { clear(body.Password) }()
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, workspaceRequestLimit))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&body); err != nil {
			reply(w, freshRestoreJobStatus{}, errors.New("invalid workspace restore request"))
			return
		}
		if err := dec.Decode(new(json.RawMessage)); err != io.EOF || !validID(body.Request.OperationID) {
			reply(w, freshRestoreJobStatus{}, errors.New("workspace restore requires one request with an operation ID"))
			return
		}
		body.Request.PasswordFromStdin = body.Password
		if !validWorkspaceS3Environment(body.S3Environment) {
			reply(w, freshRestoreJobStatus{}, errors.New("invalid workspace restore S3 environment"))
			return
		}
		body.Request.s3Environment = body.S3Environment
		job, err := service.StartFreshRestore(body.Request)
		reply(w, job, err)
	})
	return mux
}

func runWorkspaceService(args []string) error {
	if len(args) != 0 {
		return errors.New("invalid workspace service invocation")
	}
	root, err := bridgeHome()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	return serveWorkspace(ctx, root, harborService{})
}

func serveWorkspace(ctx context.Context, root string, service workspaceRestoreService) error {
	if err := checkRestoreOwnershipMarker(root); err != nil {
		return err
	}
	if err := workspaceRuntimeDir(root, true); err != nil {
		return err
	}
	lease, err := lockDetachedRestoreWorker(filepath.Join(filepath.Dir(workspaceStatePath(root)), "workspace-service.lock"))
	if errors.Is(err, errBackupBusy) {
		return nil
	}
	if err != nil {
		return err
	}
	defer lease.Close()
	if err := writeWorkspaceState(root, func(*sql.Tx) error { return nil }); err != nil {
		return err
	}
	path, err := workspaceServiceSocket(root)
	if err != nil {
		return err
	}
	if old, err := os.Lstat(path); err == nil {
		if old.Mode()&os.ModeSocket == 0 {
			return errors.New("workspace service socket path is occupied by another file")
		}
		if err := os.Remove(path); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	defer listener.Close()
	if err := os.Chmod(path, 0600); err != nil {
		return err
	}
	mux := workspaceRestoreHandler(service)
	effects := registerWorkspaceSessionOperations(mux, ctx, root)
	registerWorkspaceSessionQueries(mux, ctx, effects.signal)
	wake := make(chan struct{}, 1)
	stopWake := make(chan struct{}, 1)
	scheduleChanged := make(chan struct{}, 1)
	registerWorkspaceStops(mux, root, stopWake, effects, ctx)
	backups := workspaceBackupQueue{environment: make(map[string]map[string]string)}
	backups.register(mux, root, wake)
	backups.registerSchedule(mux, root, scheduleChanged, wake)
	workerContext, cancelWorker := context.WithCancel(ctx)
	workerDone := make(chan struct{})
	restoreDone := make(chan struct{})
	scheduleDone := make(chan struct{})
	labelsDone := make(chan struct{})
	stopsDone := make(chan struct{})
	go func() {
		defer close(restoreDone)
		for {
			err := recoverRollbackStageIfPresent(workerContext, root)
			if err == nil {
				err = recoverWorkspaceReplacementStage(workerContext, root)
			}
			if !errors.Is(err, errBackupBusy) {
				if err != nil && workerContext.Err() == nil {
					log.Printf("recover workspace restore: %v", err)
				}
				break
			}
			select {
			case <-workerContext.Done():
				return
			case <-time.After(200 * time.Millisecond):
			}
		}
		active, err := latestWorkspaceRestore(root, "", true)
		if err == nil && active.JobID != "" {
			_, err = resumeWorkspaceRestore(root, active.JobID, freshRestoreWorkerInput{})
		}
		if err != nil && !errors.Is(err, errFreshRestoreBusy) && workerContext.Err() == nil {
			log.Printf("resume workspace restore: %v", err)
		}
		resumeOrphanedFreshRestore(workerContext, root)
	}()
	go func() {
		defer close(labelsDone)
		select {
		case <-workerContext.Done():
		case <-restoreDone:
			effects.watch(workerContext, root)
		}
	}()
	go func() {
		defer close(stopsDone)
		select {
		case <-workerContext.Done():
		case <-restoreDone:
			watchWorkspaceStops(workerContext, root, stopWake, effects)
		}
	}()
	go func() {
		defer close(workerDone)
		backups.drain(workerContext, root, wake)
	}()
	go func() {
		defer close(scheduleDone)
		watchWorkspaceSchedule(workerContext, root, scheduleChanged, wake)
	}()
	defer func() {
		cancelWorker()
		<-workerDone
		<-restoreDone
		<-scheduleDone
		<-labelsDone
		<-stopsDone
	}()
	server := &http.Server{
		Handler:           mux,
		ReadTimeout:       10 * time.Second,
		ReadHeaderTimeout: 3 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       30 * time.Second,
	}
	stop := context.AfterFunc(ctx, func() { _ = listener.Close() })
	defer stop()
	err = server.Serve(listener)
	// Finish accepted submissions before releasing ownership of the socket.
	if ctx.Err() != nil && errors.Is(err, net.ErrClosed) {
		err = nil
	}
	return errors.Join(err, server.Shutdown(context.Background()))
}

func connectWorkspaceService(ctx context.Context, root string) (string, error) {
	if err := checkRestoreOwnershipMarker(root); err != nil {
		return "", err
	}
	if err := workspaceRuntimeDir(root, true); err != nil {
		return "", err
	}
	path, err := workspaceServiceSocket(root)
	if err != nil {
		return "", err
	}
	dialer := &net.Dialer{}
	probe := func() error {
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSocket == 0 {
			return errors.New("workspace service socket path is occupied by another file")
		}
		conn, err := dialer.DialContext(ctx, "unix", path)
		if err != nil {
			return err
		}
		return conn.Close()
	}
	if err := probe(); err == nil {
		return path, nil
	} else if !errors.Is(err, syscall.ENOENT) && !errors.Is(err, syscall.ECONNREFUSED) {
		return "", err
	}
	bin, err := resolvedExecutable()
	if err != nil {
		return "", err
	}
	cmd := exec.Command(bin, "_workspace-service")
	cmd.Env = replaceEnvironment(os.Environ(), map[string]*string{"AGENT_HARBOR_BRIDGE_HOME": &root})
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return "", err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
		if err := probe(); err == nil {
			return path, nil
		} else if !errors.Is(err, syscall.ENOENT) && !errors.Is(err, syscall.ECONNREFUSED) {
			return "", err
		}
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("workspace service did not become ready: %w", ctx.Err())
		case err := <-done:
			if err != nil {
				return "", fmt.Errorf("start workspace service: %w", err)
			}
		case <-tick.C:
		}
	}
}

func callWorkspaceEndpoint(ctx context.Context, socket, path, operationID string, submission, result any) error {
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}
	defer transport.CloseIdleConnections()
	method := http.MethodGet
	var body io.Reader
	if submission != nil {
		data, err := json.Marshal(submission)
		if err != nil {
			return err
		}
		defer clear(data)
		method, body = http.MethodPost, bytes.NewReader(data)
	}
	endpoint := url.URL{Scheme: "http", Host: "workspace", Path: path}
	if operationID != "" {
		endpoint.RawQuery = url.Values{"operation": {operationID}}.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint.String(), body)
	if err != nil {
		return err
	}
	resp, err := transport.RoundTrip(req)
	if err != nil {
		return errors.Join(errWorkspaceDelivery, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("workspace service returned HTTP %d", resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(result); err != nil {
		return errors.Join(errWorkspaceDelivery, err)
	}
	return nil
}

func callWorkspaceRestore(ctx context.Context, socket, operationID string, submission *workspaceRestoreSubmission) (freshRestoreJobStatus, error) {
	var payload any
	if submission != nil {
		payload = submission
	}
	var result workspaceRestoreResponse
	if err := callWorkspaceEndpoint(ctx, socket, workspaceRestoreEndpoint, operationID, payload, &result); err != nil {
		return freshRestoreJobStatus{}, err
	}
	result.Job.Request = result.Request
	if result.Busy {
		return result.Job, errFreshRestoreBusy
	}
	if result.Missing {
		return result.Job, errRestoreOperationNotFound
	}
	if result.Error != "" {
		return result.Job, errors.New(result.Error)
	}
	return result.Job, nil
}

type workspaceAppService struct{ harborService }

func (workspaceAppService) StartFreshRestore(req freshRestoreRequest) (freshRestoreJobStatus, error) {
	return submitWorkspaceRestore(context.Background(), req)
}

func (workspaceAppService) FreshRestoreStatus() (freshRestoreJobStatus, error) {
	return requestWorkspaceRestore("", nil)
}

func requestWorkspaceRestore(operationID string, submission *workspaceRestoreSubmission) (freshRestoreJobStatus, error) {
	return requestWorkspaceRestoreContext(context.Background(), operationID, submission)
}

func submitWorkspaceRestore(ctx context.Context, req freshRestoreRequest) (freshRestoreJobStatus, error) {
	submission := workspaceRestoreSubmission{Request: req, Password: req.PasswordFromStdin}
	archive := req.Replacement != nil && req.Replacement.RollbackArchiveJobID != ""
	if strings.HasPrefix(req.Repository, "s3:") && !archive {
		submission.S3Environment = readWorkspaceS3Environment()
	}
	job, err := requestWorkspaceRestoreContext(ctx, "", &submission)
	if errors.Is(err, errWorkspaceDelivery) && ctx.Err() == nil {
		return requestWorkspaceRestoreContext(ctx, "", &submission)
	}
	return job, err
}

func requestWorkspaceRestoreContext(ctx context.Context, operationID string, submission *workspaceRestoreSubmission) (freshRestoreJobStatus, error) {
	root, err := bridgeHome()
	if err != nil {
		return freshRestoreJobStatus{}, err
	}
	start, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	socket, err := connectWorkspaceService(start, root)
	if err != nil {
		return freshRestoreJobStatus{}, err
	}
	request, cancelRequest := context.WithTimeout(ctx, 15*time.Second)
	defer cancelRequest()
	return callWorkspaceRestore(request, socket, operationID, submission)
}

func workspaceCommand(args []string, output io.Writer) error {
	const usage = "usage: workspace restore-status|backup-status|stop-status|launch-status [OPERATION_ID]"
	if len(args) < 1 || args[0] != "restore-status" && args[0] != "backup-status" && args[0] != "stop-status" && args[0] != "launch-status" || len(args) > 2 {
		return errors.New(usage)
	}
	var id string
	if len(args) == 2 {
		id = args[1]
		if !validID(id) {
			return errors.New("invalid workspace operation ID")
		}
	}
	if args[0] == "stop-status" || args[0] == "launch-status" {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		endpoint := workspaceSessionStopEndpoint
		if args[0] == "launch-status" {
			endpoint = workspaceSessionLaunchEndpoint
		}
		job, err := requestWorkspaceSessionJob(ctx, endpoint, id, nil)
		if err != nil {
			return err
		}
		return json.NewEncoder(output).Encode(job)
	}
	if args[0] == "backup-status" {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		job, err := requestWorkspaceBackup(ctx, id, nil)
		if err != nil {
			return err
		}
		return json.NewEncoder(output).Encode(job)
	}
	if id == "" {
		id = latestWorkspaceRestoreQuery
	}
	job, err := requestWorkspaceRestore(id, nil)
	if err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(job)
}
