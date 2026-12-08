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
	ID          string   `json:"operation_id"`
	SessionID   string   `json:"session_id"`
	Action      string   `json:"action"`
	Expected    *session `json:"expected,omitempty"`
	HerdrSocket string   `json:"herdr_socket,omitempty"`
}

type workspaceSessionOperationReply struct {
	ID    string `json:"operation_id"`
	Error string `json:"error,omitempty"`
}

func (op workspaceSessionOperation) fingerprint() (string, error) {
	if !validID(op.ID) || !validID(op.SessionID) {
		return "", errors.New("invalid session or operation ID")
	}
	switch op.Action {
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

func registerWorkspaceSessionOperations(mux *http.ServeMux, lifetime context.Context, root string) {
	var pending singleflight.Group
	mux.HandleFunc("POST "+workspaceSessionOperationEndpoint, func(w http.ResponseWriter, r *http.Request) {
		var op *workspaceSessionOperation
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, workspaceRequestLimit))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&op); err != nil || op == nil || dec.Decode(new(json.RawMessage)) != io.EOF {
			http.Error(w, "invalid workspace session operation", http.StatusBadRequest)
			return
		}
		digest, err := op.fingerprint()
		if err == nil {
			_, err, _ = pending.Do(op.ID+":"+digest, func() (any, error) {
				ctx := context.WithValue(lifetime, workspaceSessionRuntimeKey{}, workspaceSessionRuntime{path: op.HerdrSocket})
				return nil, applyWorkspaceSessionOperation(ctx, root, *op, digest)
			})
		}
		reply := workspaceSessionOperationReply{ID: op.ID}
		if err != nil {
			reply.Error = err.Error()
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(reply)
	})
}

func readSessionOperation(tx *sql.Tx, id, digest string) (bool, error) {
	var saved string
	err := tx.QueryRow("SELECT request_hash FROM session_operations WHERE id = ?", id).Scan(&saved)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err == nil && saved != digest {
		err = errors.New("session operation ID belongs to a different request")
	}
	return err == nil, err
}

func applyWorkspaceSessionOperation(ctx context.Context, root string, op workspaceSessionOperation, digest string) error {
	var replayed bool
	err := readWorkspaceState(root, func(tx *sql.Tx) error {
		var err error
		replayed, err = readSessionOperation(tx, op.ID, digest)
		return err
	})
	if err != nil || replayed {
		return err
	}
	if op.Expected != nil {
		lock, err := lockSession(op.SessionID)
		if err != nil {
			return err
		}
		defer lock.Close()
		if op.Action == "archive" {
			if err := reviewSessionArchive(ctx, *op.Expected); err != nil {
				return err
			}
		}
	}
	live, err := withLiveSessionSet(root, syscall.LOCK_EX, func(set string) error {
		return writeWorkspaceState(root, func(tx *sql.Tx) error {
			if replayed, err := readSessionOperation(tx, op.ID, digest); err != nil || replayed {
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
		return errors.New("session organization requires a SQLite workspace")
	}
	return err
}

func submitWorkspaceSessionOperation(op workspaceSessionOperation) error {
	var err error
	op.ID, err = opaqueProfileID()
	if err != nil {
		return err
	}
	root, err := bridgeHome()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	call := func() error {
		start, cancelStart := context.WithTimeout(ctx, 5*time.Second)
		defer cancelStart()
		socket, err := connectWorkspaceService(start, root)
		if err != nil {
			return err
		}
		var reply workspaceSessionOperationReply
		if err := callWorkspaceEndpoint(ctx, socket, workspaceSessionOperationEndpoint, "", op, &reply); err != nil {
			return err
		}
		if reply.ID != op.ID {
			return errors.New("workspace service returned a different session operation")
		}
		if reply.Error != "" {
			return errors.New(reply.Error)
		}
		return nil
	}
	err = call()
	if errors.Is(err, errWorkspaceDelivery) && ctx.Err() == nil {
		err = call()
	}
	if errors.Is(err, errWorkspaceDelivery) {
		return fmt.Errorf("session operation %s: %w", op.ID, err)
	}
	return err
}

func (workspaceAppService) SetPinned(expected sessionView, pinned bool) error {
	if expected.External {
		return errors.New("external sessions cannot be pinned")
	}
	action := "unpin"
	if pinned {
		action = "pin"
	}
	return submitWorkspaceSessionOperation(workspaceSessionOperation{SessionID: expected.ID, Action: action})
}

func (workspaceAppService) Archive(expected sessionView) error {
	if expected.External {
		return errors.New("external sessions cannot be archived")
	}
	return submitWorkspaceSessionOperation(workspaceSessionOperation{
		SessionID: expected.ID, Action: "archive", Expected: &expected.session, HerdrSocket: os.Getenv("HERDR_SOCKET_PATH"),
	})
}

func (workspaceAppService) Unarchive(expected sessionView) error {
	if expected.External {
		return errors.New("external sessions cannot be unarchived")
	}
	return submitWorkspaceSessionOperation(workspaceSessionOperation{SessionID: expected.ID, Action: "unarchive", Expected: &expected.session})
}
