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
	"syscall"
	"time"

	"golang.org/x/sync/singleflight"
)

const workspaceSessionOperationEndpoint = "/v1/session-operation"

type workspaceSessionOperation struct {
	ID          string           `json:"operation_id"`
	SessionID   string           `json:"session_id"`
	Action      string           `json:"action"`
	Expected    *session         `json:"expected,omitempty"`
	HerdrSocket string           `json:"herdr_socket,omitempty"`
	Creation    *sessionCreation `json:"creation,omitempty"`
	Rename      *workspaceRename `json:"rename,omitempty"`
}

type workspaceSessionOperationReply struct {
	ID            string   `json:"operation_id"`
	Error         string   `json:"error,omitempty"`
	Session       *session `json:"session,omitempty"`
	LabelsPending bool     `json:"labels_pending,omitempty"`
}

func (op workspaceSessionOperation) fingerprint() (string, error) {
	if !validID(op.ID) {
		return "", errors.New("invalid session operation ID")
	}
	if op.Action == "create" {
		if op.Creation == nil || op.SessionID != "" || op.Expected != nil || op.HerdrSocket != "" {
			return "", errors.New("session creation requires a draft and no existing session")
		}
	} else if !validID(op.SessionID) || op.Creation != nil {
		return "", errors.New("session change requires an existing session ID")
	}
	switch op.Action {
	case "create":
	case "rename":
		if op.Rename == nil || op.Expected == nil || op.Expected.ID != op.SessionID {
			return "", errors.New("rename requires a name and the reviewed session")
		}
		if err := validateSessionName(op.Rename.Name); err != nil {
			return "", err
		}
	case "pin", "unpin":
		if op.Expected != nil || op.HerdrSocket != "" {
			return "", errors.New("pin changes do not take runtime evidence")
		}
	case "archive", "unarchive":
		if op.Expected == nil || op.Expected.ID != op.SessionID {
			return "", errors.New("archive changes require the reviewed session")
		}
	default:
		return "", errors.New("unknown session operation")
	}
	if op.Action != "rename" && op.Rename != nil {
		return "", errors.New("only a rename operation takes a name")
	}
	if op.Expected != nil {
		expected := sessionComparisonValue(*op.Expected)
		op.Expected = &expected
	}
	raw, err := json.Marshal(op)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:]), nil
}

func registerWorkspaceSessionOperations(mux *http.ServeMux, lifetime context.Context, root string) *workspaceSessionLabels {
	var pending singleflight.Group
	labels := &workspaceSessionLabels{wake: make(chan struct{}, 1)}
	mux.HandleFunc("POST "+workspaceSessionOperationEndpoint, func(w http.ResponseWriter, r *http.Request) {
		var op *workspaceSessionOperation
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, workspaceRequestLimit))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&op); err != nil || op == nil || dec.Decode(new(json.RawMessage)) != io.EOF {
			http.Error(w, "invalid workspace session operation", http.StatusBadRequest)
			return
		}
		reply := workspaceSessionOperationReply{ID: op.ID}
		digest, err := op.fingerprint()
		if err == nil {
			var result any
			result, err, _ = pending.Do(op.ID+":"+digest, func() (any, error) {
				ctx := context.WithValue(lifetime, workspaceSessionRuntimeKey{}, workspaceSessionRuntime{path: op.HerdrSocket})
				if op.Rename != nil {
					return nil, labels.rename(ctx, root, *op, digest)
				}
				return applyWorkspaceSessionOperation(ctx, root, *op, digest)
			})
			reply.Session, _ = result.(*session)
		}
		if err != nil {
			reply.Error = err.Error()
			reply.LabelsPending = errors.Is(err, errSessionLabelsPending)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(reply)
	})
	return labels
}

func readSessionOperation(tx *sql.Tx, op workspaceSessionOperation, digest string) (bool, *session, error) {
	var saved string
	var data []byte
	err := tx.QueryRow("SELECT request_hash, result FROM session_operations WHERE id = ?", op.ID).Scan(&saved, &data)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil, nil
	}
	if err != nil {
		return false, nil, err
	}
	if saved != digest {
		return false, nil, errors.New("session operation ID belongs to a different request")
	}
	if op.Creation == nil {
		return true, nil, nil
	}
	var result session
	if err := json.Unmarshal(data, &result); err != nil || !validID(result.ID) || result.Version != 2 {
		return false, nil, errors.New("invalid session creation receipt")
	}
	return true, &result, nil
}

func applyWorkspaceSessionOperation(ctx context.Context, root string, op workspaceSessionOperation, digest string) (*session, error) {
	if op.Creation != nil {
		return commitWorkspaceSessionCreation(root, op, digest)
	}
	var replayed bool
	err := readWorkspaceState(root, func(tx *sql.Tx) error {
		var err error
		replayed, _, err = readSessionOperation(tx, op, digest)
		return err
	})
	if err != nil || replayed {
		return nil, err
	}
	if op.Expected != nil {
		lock, err := lockSession(op.SessionID)
		if err != nil {
			return nil, err
		}
		defer lock.Close()
		if op.Action == "archive" {
			if err := reviewSessionArchive(ctx, *op.Expected); err != nil {
				return nil, err
			}
		}
	}
	live, err := withLiveSessionSet(root, syscall.LOCK_EX, func(set string) error {
		return writeWorkspaceState(root, func(tx *sql.Tx) error {
			if replayed, _, err := readSessionOperation(tx, op, digest); err != nil || replayed {
				return err
			}
			edit := trackSessionMetadataChange(func(s *session) error {
				if op.Expected != nil {
					return setSessionArchived(s, *op.Expected, op.Action == "archive")
				}
				s.Pinned = op.Action == "pin"
				return nil
			})
			if err := editLiveSessionInTx(tx, set, op.SessionID, edit); err != nil {
				return err
			}
			_, err := tx.Exec("INSERT INTO session_operations (id, request_hash) VALUES (?, ?)", op.ID, digest)
			return err
		})
	})
	if !live && err == nil {
		return nil, errors.New("session organization requires a SQLite workspace")
	}
	return nil, err
}

func submitWorkspaceSessionOperation(op workspaceSessionOperation) (workspaceSessionOperationReply, error) {
	var reply workspaceSessionOperationReply
	var err error
	op.ID, err = opaqueProfileID()
	if err != nil {
		return reply, err
	}
	root, err := bridgeHome()
	if err != nil {
		return reply, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	call := func() error {
		reply = workspaceSessionOperationReply{}
		start, cancelStart := context.WithTimeout(ctx, 5*time.Second)
		defer cancelStart()
		socket, err := connectWorkspaceService(start, root)
		if err != nil {
			return err
		}
		attempt, cancelAttempt := context.WithTimeout(ctx, 7*time.Second)
		defer cancelAttempt()
		if err := callWorkspaceEndpoint(attempt, socket, workspaceSessionOperationEndpoint, "", op, &reply); err != nil {
			return err
		}
		if reply.ID != op.ID {
			reply = workspaceSessionOperationReply{}
			return errors.Join(errWorkspaceDelivery, errors.New("workspace service returned a different session operation"))
		}
		if reply.Error != "" {
			if reply.LabelsPending {
				return sessionLabelsPendingError(reply.Error)
			}
			return errors.New(reply.Error)
		}
		return nil
	}
	err = call()
	if !errors.Is(err, errWorkspaceDelivery) {
		return reply, err
	}
	if ctx.Err() == nil {
		retryErr := call()
		if retryErr == nil || (reply.ID == op.ID && !errors.Is(retryErr, errWorkspaceDelivery)) {
			return reply, retryErr
		}
		err = errors.Join(err, retryErr)
	}
	return reply, fmt.Errorf("session operation %s: %w", op.ID, err)
}

func (workspaceAppService) SetPinned(expected sessionView, pinned bool) error {
	if expected.External {
		return errors.New("external sessions cannot be pinned")
	}
	action := "unpin"
	if pinned {
		action = "pin"
	}
	_, err := submitWorkspaceSessionOperation(workspaceSessionOperation{SessionID: expected.ID, Action: action})
	return err
}

func (workspaceAppService) Archive(expected sessionView) error {
	if expected.External {
		return errors.New("external sessions cannot be archived")
	}
	_, err := submitWorkspaceSessionOperation(workspaceSessionOperation{
		SessionID: expected.ID, Action: "archive", Expected: &expected.session, HerdrSocket: os.Getenv("HERDR_SOCKET_PATH"),
	})
	return err
}

func (workspaceAppService) Unarchive(expected sessionView) error {
	if expected.External {
		return errors.New("external sessions cannot be unarchived")
	}
	_, err := submitWorkspaceSessionOperation(workspaceSessionOperation{SessionID: expected.ID, Action: "unarchive", Expected: &expected.session})
	return err
}
