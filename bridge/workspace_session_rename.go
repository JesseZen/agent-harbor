package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"
)

type workspaceRename struct {
	Name        string             `json:"name"`
	Observation runtimeObservation `json:"observation"`
}

type workspaceLabelTarget struct {
	Name        string             `json:"name"`
	Socket      string             `json:"socket"`
	Pane        string             `json:"pane"`
	Tab         string             `json:"tab"`
	RunToken    string             `json:"run_token"`
	Group       int                `json:"process_group"`
	Observation runtimeObservation `json:"observation"`
}

var errSessionLabelsPending = errors.New("Session name saved. Herdr labels are pending.")

type sessionLabelsPendingError string

func (err sessionLabelsPendingError) Error() string { return string(err) }
func (err sessionLabelsPendingError) Is(target error) bool {
	return target == errSessionLabelsPending
}

// Herdr labels are projections of the stored name. Serialize their writes so
// a replay cannot overwrite labels already applied by a later rename.
type workspaceSessionLabels struct {
	sync.Mutex
	wake chan struct{}
}

func (h workspaceAppService) Rename(id, name string) error {
	if err := validateSessionName(name); err != nil {
		return err
	}
	view, err := h.GetContext(context.Background(), id)
	if err != nil {
		return err
	}
	return h.RenameObserved(view, name)
}

func (workspaceAppService) RenameObserved(expected sessionView, name string) error {
	if expected.External {
		return errors.New("unmanaged agent is read-only")
	}
	_, err := submitWorkspaceSessionOperation(workspaceSessionOperation{
		SessionID: expected.ID, Action: "rename", Expected: &expected.session,
		HerdrSocket: os.Getenv("HERDR_SOCKET_PATH"),
		Rename:      &workspaceRename{Name: strings.TrimSpace(name), Observation: expected.Runtime},
	})
	return err
}

func (labels *workspaceSessionLabels) rename(ctx context.Context, root string, op workspaceSessionOperation, digest string) error {
	var saved bool
	err := readWorkspaceState(root, func(tx *sql.Tx) error {
		var err error
		saved, _, err = readSessionOperation(tx, op, digest)
		return err
	})
	if err != nil {
		return err
	}
	if !saved {
		view, err := sessionRenameView(ctx, op.SessionID)
		if err != nil {
			return err
		}
		if err := checkApprovalRuntimeView(sessionApproval{Session: *op.Expected, Observation: &op.Rename.Observation}, view); err != nil {
			return err
		}
		if err := saveWorkspaceRename(root, op, digest, view); err != nil {
			return err
		}
	}
	if err := labels.apply(ctx, root, op.ID); err != nil {
		select {
		case labels.wake <- struct{}{}:
		default:
		}
		return sessionLabelsPendingError(fmt.Sprintf("%s %v", errSessionLabelsPending, err))
	}
	return nil
}

func sessionRenameView(ctx context.Context, id string) (sessionView, error) {
	ctx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	return (harborService{}).get(ctx, id, true)
}

func saveWorkspaceRename(root string, op workspaceSessionOperation, digest string, view sessionView) error {
	live, err := withLiveSessionSet(root, syscall.LOCK_EX, func(set string) error {
		return writeWorkspaceState(root, func(tx *sql.Tx) error {
			if saved, _, err := readSessionOperation(tx, op, digest); err != nil || saved {
				return err
			}
			edit := trackSessionMetadataChange(reviewedSessionRename(*op.Expected, op.Rename.Name))
			if err := editLiveSessionInTx(tx, set, op.SessionID, edit); err != nil {
				return err
			}
			if _, err := tx.Exec("INSERT INTO session_operations (id, request_hash) VALUES (?, ?)", op.ID, digest); err != nil {
				return err
			}
			if !hasRenameLabelTarget(view) {
				_, err := tx.Exec("DELETE FROM session_label_updates WHERE session_set = ? AND session_id = ?", set, op.SessionID)
				return err
			}
			target, err := json.Marshal(workspaceLabelTarget{
				Name: strings.TrimSpace(op.Rename.Name), Socket: view.HerdrSocket, Pane: view.HerdrPane, Tab: view.HerdrTab,
				RunToken: view.RunToken, Group: view.ProcessGroup, Observation: view.Runtime,
			})
			if err != nil {
				return err
			}
			_, err = tx.Exec(`
				INSERT INTO session_label_updates (session_set, session_id, operation_id, target)
				VALUES (?, ?, ?, ?)
				ON CONFLICT (session_set, session_id) DO UPDATE
				SET operation_id = excluded.operation_id, target = excluded.target
			`, set, op.SessionID, op.ID, target)
			return err
		})
	})
	if !live && err == nil {
		return errors.New("session rename requires a SQLite workspace")
	}
	return err
}

func (labels *workspaceSessionLabels) apply(ctx context.Context, root, operation string) error {
	labels.Lock()
	defer labels.Unlock()
	var set, id string
	var data []byte
	err := readWorkspaceState(root, func(tx *sql.Tx) error {
		return tx.QueryRow("SELECT session_set, session_id, target FROM session_label_updates WHERE operation_id = ?", operation).
			Scan(&set, &id, &data)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var target workspaceLabelTarget
	if err := json.Unmarshal(data, &target); err != nil {
		return err
	}
	current, err := labelUpdateSession(root, set, id)
	if err != nil {
		return err
	}
	if target.matches(current) && managedSocket(root, target.Socket) && socketIdentity(target.Socket) == target.Observation.Instance {
		ctx := context.WithValue(ctx, workspaceSessionRuntimeKey{}, workspaceSessionRuntime{path: target.Socket})
		v, err := sessionRenameView(ctx, id)
		if err != nil {
			return err
		}
		if v.DiscoveryWarning != "" {
			return errors.New(v.DiscoveryWarning)
		}
		if target.matches(v.session) && v.Runtime.Presence == "not_observed" && processGroupActive(v.ProcessGroup) {
			return errors.New("Herdr has not confirmed the current terminal")
		}
		if target.matches(v.session) && hasRenameLabelTarget(v) && sameRuntimeTargetForView(v, target.Observation, v.Runtime) {
			if err := updateSessionHerdrLabels(ctx, v, target.Name); err != nil {
				return err
			}
		}
	}
	return writeWorkspaceState(root, func(tx *sql.Tx) error {
		_, err := tx.Exec("DELETE FROM session_label_updates WHERE operation_id = ?", operation)
		return err
	})
}

func (target workspaceLabelTarget) matches(s session) bool {
	return s.ID != "" && s.Name == target.Name && !s.AutoNameSync && !s.Archived &&
		s.HerdrSocket == target.Socket && s.HerdrSocketIdentity == target.Observation.Instance &&
		s.HerdrPane == target.Pane && s.HerdrTab == target.Tab && s.RunToken == target.RunToken && s.ProcessGroup == target.Group
}

// The Session can end or be replaced while Herdr is unavailable. A receipt
// from a previous Session set cannot authorize writes against the new one.
func labelUpdateSession(root, set, id string) (session, error) {
	lock, err := lockSessionStore(root, syscall.LOCK_SH)
	if err != nil {
		return session{}, err
	}
	defer lock.Close()
	if err := checkSessionRestoreAccess(root); err != nil {
		return session{}, err
	}
	active, err := readSessionSet(root)
	if os.IsNotExist(err) || (err == nil && active != set) {
		return session{}, nil
	}
	if err != nil {
		return session{}, err
	}
	s, err := getLiveSession(root, set, id)
	if errors.Is(err, errSessionNotFound) {
		return session{}, nil
	}
	return s, err
}

func (labels *workspaceSessionLabels) watch(ctx context.Context, root string) {
	for {
		if !labels.reconcile(ctx, root) {
			select {
			case <-ctx.Done():
				return
			case <-labels.wake:
			}
		}
		timer := time.NewTimer(5 * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func (labels *workspaceSessionLabels) reconcile(ctx context.Context, root string) (retry bool) {
	var operations []string
	if err := readWorkspaceState(root, func(tx *sql.Tx) error {
		rows, err := tx.Query("SELECT operation_id FROM session_label_updates")
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			operations = append(operations, id)
		}
		return rows.Err()
	}); err != nil {
		return true
	}
	for _, operation := range operations {
		if ctx.Err() != nil {
			return false
		}
		if labels.apply(ctx, root, operation) != nil {
			retry = true
		}
	}
	return retry
}
