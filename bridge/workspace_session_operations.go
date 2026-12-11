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
	ID            string                  `json:"operation_id"`
	SessionID     string                  `json:"session_id"`
	Action        string                  `json:"action"`
	Expected      *session                `json:"expected,omitempty"`
	HerdrSocket   string                  `json:"herdr_socket,omitempty"`
	Creation      *sessionCreation        `json:"creation,omitempty"`
	Rename        *workspaceRename        `json:"rename,omitempty"`
	Options       *sessionOptionsEdit     `json:"options,omitempty"`
	Reassociation *workspaceReassociation `json:"reassociation,omitempty"`
}

type workspaceSessionOperationReply struct {
	ID             string   `json:"operation_id"`
	Error          string   `json:"error,omitempty"`
	Session        *session `json:"session,omitempty"`
	LabelsPending  bool     `json:"labels_pending,omitempty"`
	OptionsPending bool     `json:"options_pending,omitempty"`
	SessionBusy    bool     `json:"session_busy,omitempty"`
	OptionField    string   `json:"option_field,omitempty"`
	OptionReason   string   `json:"option_reason,omitempty"`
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
	case "options":
		if op.Options == nil || op.Expected == nil || op.Expected.ID != op.SessionID ||
			op.Options.client() != op.Expected.CLI || op.Options.client() == "" {
			return "", errors.New("options require one client and its reviewed session")
		}
	case "reassociate":
		if op.Reassociation == nil || op.Expected == nil || op.Expected.ID != op.SessionID {
			return "", errors.New("reassociation requires the reviewed session and decision")
		}
		if err := validateReassociationIntent(op.Reassociation.approval(*op.Expected), op.Reassociation.Reference, op.Reassociation.Reason); err != nil {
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
	if op.Action != "options" && op.Options != nil {
		return "", errors.New("only an options edit takes client options")
	}
	if op.Action != "reassociate" && op.Reassociation != nil {
		return "", errors.New("only a reassociation takes a conversation decision")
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

func registerWorkspaceSessionOperations(mux *http.ServeMux, lifetime context.Context, root string) *workspaceSessionEffects {
	var pending singleflight.Group
	effects := &workspaceSessionEffects{wake: make(chan struct{}, 1)}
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
					return nil, effects.rename(ctx, root, *op, digest)
				}
				if op.Options != nil {
					return nil, effects.editOptions(ctx, root, *op, digest)
				}
				return applyWorkspaceSessionOperation(ctx, root, *op, digest)
			})
			reply.Session, _ = result.(*session)
		}
		if err != nil {
			reply.Error = err.Error()
			reply.LabelsPending = errors.Is(err, errSessionLabelsPending)
			reply.OptionsPending = errors.Is(err, errSessionOptionsSavedPending)
			reply.SessionBusy = errors.Is(err, errSessionLockBusy)
			var codex *codexOptionError
			var agy *agyOptionError
			switch {
			case errors.As(err, &codex):
				reply.OptionField, reply.OptionReason = codex.field, codex.reason
			case errors.As(err, &agy):
				reply.OptionField, reply.OptionReason = agy.field, agy.reason
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(reply)
	})
	return effects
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
	if op.Creation == nil && op.Reassociation == nil {
		return true, nil, nil
	}
	var result session
	if err := json.Unmarshal(data, &result); err != nil || !validID(result.ID) ||
		op.Creation != nil && result.Version != 2 ||
		op.Reassociation != nil && (result.ID != op.SessionID || len(result.Reassociations) == 0) {
		return false, nil, errors.New("invalid session operation receipt")
	}
	return true, &result, nil
}

func applyWorkspaceSessionOperation(ctx context.Context, root string, op workspaceSessionOperation, digest string) (*session, error) {
	if op.Creation != nil {
		return commitWorkspaceSessionCreation(root, op, digest)
	}
	if op.Reassociation != nil {
		return commitWorkspaceReassociation(ctx, root, op, digest)
	}
	replayed, err := sessionOperationCommitted(root, op, digest)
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
	return nil, commitWorkspaceSessionMetadata(root, op, digest, func(s *session) error {
		if op.Expected != nil {
			return setSessionArchived(s, *op.Expected, op.Action == "archive")
		}
		s.Pinned = op.Action == "pin"
		return nil
	}, nil)
}

func sessionOperationCommitted(root string, op workspaceSessionOperation, digest string) (bool, error) {
	var committed bool
	err := readWorkspaceState(root, func(tx *sql.Tx) error {
		var err error
		committed, _, err = readSessionOperation(tx, op, digest)
		return err
	})
	return committed, err
}

func commitWorkspaceSessionMetadata(root string, op workspaceSessionOperation, digest string, edit func(*session) error, recordEffect func(*sql.Tx, string) error) error {
	live, err := withLiveSessionSet(root, syscall.LOCK_EX, func(set string) error {
		return writeWorkspaceState(root, func(tx *sql.Tx) error {
			if committed, _, err := readSessionOperation(tx, op, digest); err != nil || committed {
				return err
			}
			if err := editLiveSessionInTx(tx, set, op.SessionID, trackSessionMetadataChange(edit)); err != nil {
				return err
			}
			if _, err := tx.Exec("INSERT INTO session_operations (id, request_hash) VALUES (?, ?)", op.ID, digest); err != nil {
				return err
			}
			if recordEffect != nil {
				return recordEffect(tx, set)
			}
			return nil
		})
	})
	if !live && err == nil {
		return errors.New("session changes require a SQLite workspace")
	}
	return err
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
			if reply.OptionsPending {
				return codexProfileSyncError(reply.Error)
			}
			if reply.SessionBusy {
				return errSessionLockBusy
			}
			if op.Options != nil && reply.OptionField != "" {
				switch op.Options.client() {
				case "codex":
					return &codexOptionError{reply.OptionField, reply.OptionReason}
				case agyClient:
					return &agyOptionError{reply.OptionField, reply.OptionReason}
				}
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
