package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"
)

const workspaceSessionStopEndpoint = "/v1/session-stop"
const workspaceSessionLaunchEndpoint = "/v1/session-launch"

const (
	stopSessionKind      = "stop"
	stopRemoveKind       = "stop-and-remove"
	stopKeepPaneKind     = "stop-keep-pane"
	reconfigureKind      = "reconfigure"
	paneLaunchKind       = "launch"
	stopQueued           = "queued"
	stopDispatching      = "dispatching"
	stopWaitingExit      = "waiting_exit"
	stopObserving        = "observing"
	stopClosing          = "closing"
	reconfigureApplying  = "applying_options"
	reconfigurePreparing = "preparing_resume"
	paneOpening          = "opening_pane"
	stopCompleted        = "completed"
	stopFailed           = "failed"
)

var errWorkspaceStopMissing = errors.New("Session operation not found")

type workspaceStopRequest struct {
	ID          string                   `json:"operation_id"`
	Session     session                  `json:"session"`
	Observation *runtimeObservation      `json:"observation,omitempty"`
	HerdrSocket string                   `json:"herdr_socket,omitempty"`
	Kind        string                   `json:"kind"`
	Reconfigure *workspaceReconfigure    `json:"reconfigure,omitempty"`
	Launch      *workspacePaneLaunch     `json:"launch,omitempty"`
	Attached    *workspaceAttachedLaunch `json:"attached,omitempty"`
}

type workspaceReconfigure struct {
	Options      sessionOptionsEdit `json:"options"`
	PaneOpts     paneLaunchOptions  `json:"pane_opts"`
	AllowWorking bool               `json:"allow_working,omitempty"`
}

type workspaceStopStatus struct {
	ID        string                    `json:"operation_id"`
	SessionID string                    `json:"session_id"`
	Kind      string                    `json:"kind"`
	Phase     string                    `json:"phase"`
	CreatedAt time.Time                 `json:"created_at"`
	Error     string                    `json:"error,omitempty"`
	Result    *sessionReconfigureResult `json:"result,omitempty"`
	Pane      *paneLaunchResult         `json:"pane,omitempty"`
	Attached  *workspaceAttachedRun     `json:"attached,omitempty"`
}

type workspaceStopJob struct {
	workspaceStopStatus
	set      string
	request  workspaceStopRequest
	deadline time.Time
	saved    *session
	pane     *paneLaunchResult
}

type workspaceStopReply struct {
	Job   workspaceStopStatus `json:"job"`
	Error string              `json:"error,omitempty"`
}

func (req workspaceStopRequest) fingerprint() (string, error) {
	if !validID(req.ID) || !validID(req.Session.ID) || req.Session.Archived {
		return "", errors.New("a Session operation requires a reviewed Session")
	}
	if req.Kind == paneLaunchKind {
		if err := req.validateLaunch(); err != nil {
			return "", err
		}
	} else if err := req.validateStop(); err != nil {
		return "", err
	}
	req.Session = sessionComparisonValue(req.Session)
	raw, err := json.Marshal(req)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:]), nil
}

func (req workspaceStopRequest) validateStop() error {
	if req.Session.RunToken == "" || req.Session.ProcessGroup <= 1 || req.Launch != nil || req.Attached != nil {
		return errors.New("a stop operation requires a reviewed active Session and run")
	}
	switch req.Kind {
	case stopSessionKind, stopRemoveKind, stopKeepPaneKind, reconfigureKind:
	default:
		return errors.New("unknown Session stop action")
	}
	if req.Kind == reconfigureKind {
		edit := req.Reconfigure
		if edit == nil || edit.Options.client() == "" || edit.Options.client() != req.Session.CLI || req.Observation == nil ||
			req.HerdrSocket != req.Session.HerdrSocket || req.Session.HerdrPane == "" {
			return errors.New("reconfiguration requires the reviewed Session, terminal and client options")
		}
		if opts, err := normalizePaneLaunchOptions(edit.PaneOpts); err != nil || opts != edit.PaneOpts {
			return errors.New("invalid reviewed reconfiguration pane options")
		}
	} else if req.Reconfigure != nil {
		return errors.New("only reconfiguration takes Session options")
	}
	if req.Kind != stopKeepPaneKind && req.Session.HerdrPane != "" &&
		(req.Observation == nil || req.Observation.Terminal == "" || req.Observation.Instance != req.Session.HerdrSocketIdentity) {
		return errors.New("review the terminal identity before authorizing its close")
	}
	return nil
}

// The SQLite phase is the versioned snapshot. Notifications invalidate it
// after commit and carry no state across reconnects.
type workspaceJobEvents struct {
	mu     sync.Mutex
	change chan struct{}
}

func (e *workspaceJobEvents) subscribe() <-chan struct{} {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.change == nil {
		e.change = make(chan struct{})
	}
	return e.change
}

func (e *workspaceJobEvents) signal() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.change != nil {
		close(e.change)
		e.change = nil
	}
}

func registerWorkspaceStops(mux *http.ServeMux, root string, wake chan struct{}, effects *workspaceSessionEffects, lifetime context.Context) {
	events := &effects.jobs
	submit := func(w http.ResponseWriter, r *http.Request) {
		var req workspaceStopRequest
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, workspaceRequestLimit))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil || dec.Decode(new(json.RawMessage)) != io.EOF {
			http.Error(w, "invalid Session stop request", http.StatusBadRequest)
			return
		}
		if (r.URL.Path == workspaceSessionLaunchEndpoint) != (req.Kind == paneLaunchKind) {
			http.Error(w, "incorrect endpoint for this Session operation", http.StatusBadRequest)
			return
		}
		job, err := enqueueWorkspaceStop(root, req)
		if err == nil {
			select {
			case wake <- struct{}{}:
			default:
			}
		}
		writeWorkspaceStopReply(w, job, err)
	}
	status := func(launch, wait bool) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			id := r.URL.Query().Get("operation")
			if (wait || id != "") && !validID(id) {
				http.Error(w, "invalid Session operation ID", http.StatusBadRequest)
				return
			}
			deadline := time.NewTimer(10 * time.Second)
			defer deadline.Stop()
			for {
				changed := events.subscribe()
				job, err := readWorkspaceSessionJob(root, id, &launch)
				if !wait || err != nil || job.Phase == stopCompleted || job.Phase == stopFailed {
					writeWorkspaceStopReply(w, job.workspaceStopStatus, err)
					return
				}
				select {
				case <-changed:
				case <-r.Context().Done():
					return
				case <-lifetime.Done():
					return
				case <-deadline.C:
					writeWorkspaceStopReply(w, job.workspaceStopStatus, nil)
					return
				}
			}
		}
	}
	mux.HandleFunc("POST "+workspaceSessionLaunchEndpoint+"/changed", func(w http.ResponseWriter, r *http.Request) {
		events.signal()
		effects.signal()
		writeWorkspaceStopReply(w, workspaceStopStatus{}, nil)
	})
	for _, route := range []string{workspaceSessionStopEndpoint, workspaceSessionLaunchEndpoint} {
		launch := route == workspaceSessionLaunchEndpoint
		mux.HandleFunc("POST "+route, submit)
		mux.HandleFunc("GET "+route, status(launch, false))
		mux.HandleFunc("GET "+route+"/wait", status(launch, true))
	}
}

func writeWorkspaceStopReply(w http.ResponseWriter, job workspaceStopStatus, err error) {
	reply := workspaceStopReply{Job: job}
	if err != nil {
		reply.Error = err.Error()
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(reply)
}

func enqueueWorkspaceStop(root string, req workspaceStopRequest) (workspaceStopStatus, error) {
	digest, err := req.fingerprint()
	if err != nil {
		return workspaceStopStatus{}, err
	}
	var status workspaceStopStatus
	check := func(tx *sql.Tx) (bool, error) {
		var saved string
		err := tx.QueryRow("SELECT request_hash FROM session_stop_jobs WHERE id = ?", req.ID).Scan(&saved)
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if saved != digest {
			return false, errors.New("stop operation ID belongs to a different request")
		}
		job, err := queryWorkspaceStop(tx, req.ID)
		status = job.workspaceStopStatus
		return err == nil, err
	}
	var found bool
	err = readWorkspaceState(root, func(tx *sql.Tx) error {
		var err error
		found, err = check(tx)
		return err
	})
	if err != nil || found {
		return status, err
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return status, err
	}
	live, err := withLiveSessionSet(root, syscall.LOCK_EX, func(set string) error {
		return writeWorkspaceState(root, func(tx *sql.Tx) error {
			if found, err := check(tx); err != nil || found {
				return err
			}
			var active string
			err := tx.QueryRow(`SELECT id FROM session_stop_jobs
				WHERE session_id = ? AND phase NOT IN ('completed', 'failed')`, req.Session.ID).Scan(&active)
			if err == nil {
				return fmt.Errorf("this Session already has active operation %s", active)
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			current, err := queryLiveSession(tx, set, req.Session.ID)
			if err != nil {
				return err
			}
			if !sameSession(current, req.Session) {
				return errors.New("Session changed. Review the operation again")
			}
			now := time.Now().UTC().Truncate(time.Millisecond)
			var deadline int64
			if req.Attached != nil {
				deadline = now.Add(attachedLaunchTimeout).UnixMilli()
			}
			_, err = tx.Exec(`INSERT INTO session_stop_jobs (id, session_set, session_id, request, request_hash, phase, created_ms, deadline_ms)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, req.ID, set, req.Session.ID, raw, digest, stopQueued, now.UnixMilli(), deadline)
			if err == nil {
				status = workspaceStopStatus{ID: req.ID, SessionID: req.Session.ID, Kind: req.Kind, Phase: stopQueued, CreatedAt: now}
			}
			return err
		})
	})
	if err == nil && !live {
		err = errors.New("Session operations require a SQLite workspace")
	}
	return status, err
}

func readWorkspaceStop(root, id string) (workspaceStopJob, error) {
	return readWorkspaceSessionJob(root, id, nil)
}

func readWorkspaceSessionJob(root, id string, launch *bool) (workspaceStopJob, error) {
	var job workspaceStopJob
	err := readWorkspaceState(root, func(tx *sql.Tx) error {
		var err error
		job, err = queryWorkspaceSessionJob(tx, id, launch)
		return err
	})
	return job, err
}

func queryWorkspaceStop(tx *sql.Tx, id string) (workspaceStopJob, error) {
	return queryWorkspaceSessionJob(tx, id, nil)
}

func queryWorkspaceSessionJob(tx *sql.Tx, id string, launch *bool) (workspaceStopJob, error) {
	query := "SELECT id, session_set, session_id, request, phase, deadline_ms, created_ms, error, saved_session, launched_pane FROM session_stop_jobs"
	var row *sql.Row
	if id == "" {
		if launch == nil {
			row = tx.QueryRow(query + " ORDER BY created_ms DESC, rowid DESC LIMIT 1")
		} else {
			row = tx.QueryRow(query+` WHERE (json_extract(CAST(request AS TEXT), '$.kind') = 'launch') = ?
				ORDER BY created_ms DESC, rowid DESC LIMIT 1`, *launch)
		}
	} else {
		row = tx.QueryRow(query+" WHERE id = ?", id)
	}
	var job workspaceStopJob
	var data, saved, pane []byte
	var deadline, created int64
	err := row.Scan(&job.ID, &job.set, &job.SessionID, &data, &job.Phase, &deadline, &created, &job.Error, &saved, &pane)
	if errors.Is(err, sql.ErrNoRows) {
		return job, errWorkspaceStopMissing
	}
	if err != nil {
		return job, err
	}
	if err := json.Unmarshal(data, &job.request); err != nil || job.request.ID != job.ID || job.request.Session.ID != job.SessionID {
		return job, errors.New("invalid stored Session stop request")
	}
	job.Kind = job.request.Kind
	if launch != nil && *launch != (job.Kind == paneLaunchKind) {
		return workspaceStopJob{}, errWorkspaceStopMissing
	}
	if job.Kind == paneLaunchKind && (job.request.Launch == nil) == (job.request.Attached == nil) {
		return job, errors.New("launch is missing its reviewed options")
	}
	if job.Kind == reconfigureKind && job.request.Reconfigure == nil {
		return job, errors.New("reconfiguration is missing its reviewed options")
	}
	if len(saved) != 0 {
		if err := json.Unmarshal(saved, &job.saved); err != nil || job.saved == nil || job.saved.ID != job.SessionID {
			return job, errors.New("invalid stored reconfiguration Session")
		}
	}
	if len(pane) != 0 {
		if err := json.Unmarshal(pane, &job.pane); err != nil || job.pane == nil || job.pane.PaneID == "" || job.pane.TabID == "" {
			return job, errors.New("invalid stored reconfiguration pane")
		}
	}
	if (job.Phase == reconfigurePreparing || job.Phase == paneOpening) && job.saved == nil {
		return job, errors.New("reconfiguration is missing its saved Session")
	}
	if job.Kind == reconfigureKind && job.Phase == stopCompleted {
		if job.saved == nil || job.pane == nil {
			return job, errors.New("reconfiguration completion is missing its Session or pane")
		}
		job.Result = &sessionReconfigureResult{Session: *job.saved, Restarted: true, Pane: *job.pane}
	}
	if job.Kind == paneLaunchKind && job.Phase == stopCompleted {
		switch {
		case job.request.Attached != nil:
			if job.saved == nil || job.saved.ProcessGroup <= 1 || job.saved.RunnerPID != job.request.Attached.RunnerPID ||
				job.saved.RunToken != workspaceLaunchRunToken(job.ID) {
				return job, errors.New("attached launch completion is missing its run")
			}
			job.Attached = &workspaceAttachedRun{RunnerPID: job.saved.RunnerPID, ProcessGroup: job.saved.ProcessGroup}
		case job.pane == nil:
			return job, errors.New("launch completion is missing its pane")
		default:
			job.Pane = job.pane
		}
	}
	job.CreatedAt = time.UnixMilli(created).UTC()
	if deadline != 0 {
		job.deadline = time.UnixMilli(deadline).UTC()
	}
	return job, nil
}

func requestWorkspaceStop(ctx context.Context, id string, req *workspaceStopRequest) (workspaceStopStatus, error) {
	return requestWorkspaceSessionJob(ctx, workspaceSessionStopEndpoint, id, req)
}

func requestWorkspaceSessionJob(ctx context.Context, endpoint, id string, req *workspaceStopRequest) (workspaceStopStatus, error) {
	root, err := bridgeHome()
	if err != nil {
		return workspaceStopStatus{}, err
	}
	connect, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	socket, err := connectWorkspaceService(connect, root)
	if err != nil {
		return workspaceStopStatus{}, err
	}
	var payload any
	if req != nil {
		payload = req
	}
	timeout := 5 * time.Second
	if strings.HasSuffix(endpoint, "/wait") {
		timeout = 12 * time.Second
	}
	call, cancelCall := context.WithTimeout(ctx, timeout)
	defer cancelCall()
	var reply workspaceStopReply
	if err := callWorkspaceEndpoint(call, socket, endpoint, id, payload, &reply); err != nil {
		return workspaceStopStatus{}, err
	}
	if reply.Error != "" {
		return workspaceStopStatus{}, errors.New(reply.Error)
	}
	if !validID(reply.Job.ID) || id != "" && reply.Job.ID != id {
		return workspaceStopStatus{}, errors.New("workspace service returned a different Session operation")
	}
	return reply.Job, nil
}

func (workspaceAppService) Stop(approval sessionApproval) error {
	if err := submitWorkspaceStop(approval, stopSessionKind); err != nil {
		return err
	}
	maybeRunStopBackupHook()
	return nil
}

func (workspaceAppService) StopAndRemove(approval sessionApproval) error {
	return submitWorkspaceStop(approval, stopRemoveKind)
}

func submitWorkspaceStop(approval sessionApproval, kind string) error {
	if !approval.Confirmed {
		return errors.New("stop cancelled; the conversation stays resumable")
	}
	id, err := opaqueProfileID()
	if err != nil {
		return err
	}
	req := workspaceStopRequest{ID: id, Kind: kind, Session: approval.Session, Observation: approval.Observation,
		HerdrSocket: os.Getenv("HERDR_SOCKET_PATH")}
	_, err = waitForWorkspaceSessionJob(req, 50*time.Second)
	return err
}

func waitForWorkspaceSessionJob(req workspaceStopRequest, timeout time.Duration) (workspaceStopStatus, error) {
	id := req.ID
	endpoint, statusCommand := workspaceSessionStopEndpoint, "stop-status"
	if req.Kind == paneLaunchKind {
		endpoint, statusCommand = workspaceSessionLaunchEndpoint, "launch-status"
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	job, err := requestWorkspaceSessionJob(ctx, endpoint, id, &req)
	if errors.Is(err, errWorkspaceDelivery) && ctx.Err() == nil {
		job, err = requestWorkspaceSessionJob(ctx, endpoint, id, &req)
	}
	for err == nil {
		switch job.Phase {
		case stopCompleted:
			return job, nil
		case stopFailed:
			return job, fmt.Errorf("%s (operation %s)", job.Error, id)
		}
		job, err = requestWorkspaceSessionJob(ctx, endpoint+"/wait", id, nil)
		if errors.Is(err, errWorkspaceDelivery) && ctx.Err() == nil {
			job, err = requestWorkspaceSessionJob(ctx, endpoint+"/wait", id, nil)
		}
	}
	if err == nil {
		err = ctx.Err()
	}
	return job, fmt.Errorf("Session operation %s. Check with ah workspace %s %s. %w", id, statusCommand, id, err)
}
