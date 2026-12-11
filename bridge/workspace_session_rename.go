package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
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
	Name        string                 `json:"name"`
	Socket      string                 `json:"socket"`
	Pane        string                 `json:"pane"`
	Tab         string                 `json:"tab"`
	RunToken    string                 `json:"run_token"`
	Group       int                    `json:"process_group"`
	Observation runtimeObservation     `json:"observation"`
	Launch      *workspaceLaunchLabels `json:"launch,omitempty"`
}

type workspaceLaunchLabels struct {
	PreviousRun  string            `json:"previous_run"`
	NameRevision uint64            `json:"name_revision"`
	AutoName     bool              `json:"auto_name"`
	TabLabel     bool              `json:"tab_label"`
	Initial      *paneManualLabels `json:"initial,omitempty"`
}

var errSessionLabelsPending = errors.New("Session name saved. Herdr labels are pending.")

type sessionLabelsPendingError string

func (err sessionLabelsPendingError) Error() string { return string(err) }
func (err sessionLabelsPendingError) Is(target error) bool {
	return target == errSessionLabelsPending
}

// Herdr labels are projections of the stored name. Serialize their writes so
// a replay cannot overwrite labels already applied by a later rename.
type workspaceSessionEffects struct {
	labelLock sync.Mutex
	jobs      workspaceJobEvents
	wake      chan struct{}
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

func (labels *workspaceSessionEffects) rename(ctx context.Context, root string, op workspaceSessionOperation, digest string) error {
	labels.labelLock.Lock()
	defer labels.labelLock.Unlock()
	saved, err := sessionOperationCommitted(root, op, digest)
	if err != nil {
		return err
	}
	if !saved {
		view, err := workspaceSessionActionView(ctx, op.SessionID)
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
	if err := labels.applyLocked(ctx, root, op.ID); err != nil {
		labels.signal()
		return sessionLabelsPendingError(fmt.Sprintf("%s %v", errSessionLabelsPending, err))
	}
	return nil
}

func workspaceSessionActionView(ctx context.Context, id string) (sessionView, error) {
	ctx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	return (harborService{}).get(ctx, id, true)
}

func saveWorkspaceRename(root string, op workspaceSessionOperation, digest string, view sessionView) error {
	edit := reviewedSessionRename(*op.Expected, op.Rename.Name)
	return commitWorkspaceSessionMetadata(root, op, digest, edit, func(tx *sql.Tx, set string) error {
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
}

func (labels *workspaceSessionEffects) apply(ctx context.Context, root, operation string) error {
	labels.labelLock.Lock()
	defer labels.labelLock.Unlock()
	return labels.applyLocked(ctx, root, operation)
}

func (labels *workspaceSessionEffects) applyLocked(ctx context.Context, root, operation string) error {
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
	if target.Launch != nil {
		if err := applyWorkspaceLaunchLabels(ctx, root, set, id, target); err != nil {
			return err
		}
	} else {
		if err := applyWorkspaceReviewedLabels(ctx, root, set, id, target); err != nil {
			return err
		}
	}
	return writeWorkspaceState(root, func(tx *sql.Tx) error {
		_, err := tx.Exec("DELETE FROM session_label_updates WHERE operation_id = ?", operation)
		return err
	})
}

func applyWorkspaceReviewedLabels(ctx context.Context, root, set, id string, target workspaceLabelTarget) error {
	current, err := labelUpdateSession(root, set, id)
	if err != nil {
		return err
	}
	if target.matches(current) && managedSocket(root, target.Socket) && socketIdentity(target.Socket) == target.Observation.Instance {
		ctx := context.WithValue(ctx, workspaceSessionRuntimeKey{}, workspaceSessionRuntime{path: target.Socket})
		v, err := workspaceSessionActionView(ctx, id)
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
	return nil
}

func stageWorkspaceLaunchLabels(root string, job workspaceStopJob, pane paneLaunchResult) error {
	return writeWorkspaceState(root, func(tx *sql.Tx) error {
		return queueWorkspaceLaunchLabels(tx, job, pane)
	})
}

func queueWorkspaceLaunchLabels(tx *sql.Tx, job workspaceStopJob, pane paneLaunchResult) error {
	if job.saved == nil || pane.TerminalID == "" || (job.saved.CLI == "codex" && pane.initialLabels == nil) {
		return nil
	}
	s, err := queryLiveSession(tx, job.set, job.SessionID)
	if err != nil {
		return err
	}
	var initial *paneManualLabels
	if job.saved.CLI == "codex" {
		initial = pane.initialLabels
	}
	target := workspaceLabelTarget{
		Name: job.saved.Name, Socket: job.request.HerdrSocket, Pane: pane.PaneID, Tab: pane.TabID,
		RunToken:    workspaceLaunchRunToken(job.ID),
		Observation: runtimeObservation{Instance: job.paneLaunchIdentity(), Terminal: pane.TerminalID},
		Launch: &workspaceLaunchLabels{PreviousRun: job.saved.RunToken, NameRevision: job.saved.NameRevision,
			AutoName: job.saved.AutoNameSync, TabLabel: job.paneLaunchOptions().Placement == "tab",
			Initial: initial},
	}
	if !target.matchesLaunch(s) {
		return nil
	}
	data, err := json.Marshal(target)
	if err != nil {
		return err
	}
	// Receipt and pending projection commit together. An early success or
	// replayed runner acknowledgement cannot enqueue a second projection.
	hash := sha256.Sum256([]byte("workspace-launch-labels:" + job.ID))
	operation := hex.EncodeToString(hash[:16])
	result, err := tx.Exec("INSERT INTO session_operations(id,request_hash) VALUES (?,?) ON CONFLICT(id) DO NOTHING", operation, hex.EncodeToString(hash[:]))
	if err != nil {
		return err
	}
	if count, err := result.RowsAffected(); err != nil || count == 0 {
		return err
	}
	_, err = tx.Exec(`INSERT INTO session_label_updates(session_set,session_id,operation_id,target)
		VALUES(?,?,?,?) ON CONFLICT(session_set,session_id) DO NOTHING`, job.set, job.SessionID, operation, data)
	return err
}

func (target workspaceLabelTarget) matchesLaunch(s session) bool {
	l := target.Launch
	if s.ID == "" || s.Archived || s.StopRequested || s.Name != target.Name || s.AutoNameSync != l.AutoName ||
		s.NameRevision != l.NameRevision {
		return false
	}
	if s.ProcessGroup == 0 {
		// Before exec, the durable dispatch authorizes these labels only on
		// the terminal returned by this pane.open.
		return s.RunToken == l.PreviousRun ||
			s.RunToken == target.RunToken && sessionLaunchPending(s)
	}
	return s.RunToken == target.RunToken && s.HerdrPane == target.Pane && s.HerdrTab == target.Tab &&
		s.HerdrSocket == target.Socket && s.HerdrSocketIdentity == target.Observation.Instance
}

func applyWorkspaceLaunchLabels(ctx context.Context, root, set, id string, target workspaceLabelTarget) error {
	for _, call := range []struct {
		method, idKey, id, label string
	}{
		{"pane.rename", "pane_id", target.Pane, target.Name},
		{"tab.rename", "tab_id", target.Tab, herdrTabLabel(target.Name)},
	} {
		tab := call.method == "tab.rename"
		if tab && !target.Launch.TabLabel {
			break
		}
		keep, err := applyWorkspaceLaunchLabel(ctx, root, set, id, target, tab, call.method,
			map[string]any{call.idKey: call.id, "label": call.label})
		if err != nil || !keep {
			return err
		}
	}
	return nil
}

func applyWorkspaceLaunchLabel(ctx context.Context, root, set, id string, target workspaceLabelTarget, tab bool, method string, params map[string]any) (bool, error) {
	if socketIdentity(target.Socket) != target.Observation.Instance {
		return false, nil
	}
	pane, err := readPaneReadySnapshot(ctx, target.Socket, target.Pane)
	if errors.Is(err, errPaneNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if pane.Pane != target.Pane || pane.Tab != target.Tab || pane.Terminal != target.Observation.Terminal {
		return false, nil
	}
	s, err := labelUpdateSession(root, set, id)
	if err != nil || !target.matchesLaunch(s) || socketIdentity(target.Socket) != target.Observation.Instance {
		return false, err
	}
	if target.Launch.Initial != nil {
		paneMatches, tabMatches := target.launchLabelsMatch(pane.paneManualLabels)
		if !paneMatches || (target.Launch.TabLabel && !tabMatches) {
			return false, nil
		}
		if (!tab && pane.Label == target.Name) ||
			(tab && *pane.TabCustomLabel == herdrTabLabel(target.Name)) {
			return true, nil
		}
	} else if s.CLI == "codex" {
		return false, nil
	}
	err = agentRPCContext(ctx, target.Socket, method, params, new(map[string]any))
	return err == nil, err
}

func (target workspaceLabelTarget) launchLabelsMatch(labels paneManualLabels) (bool, bool) {
	initial := target.Launch.Initial
	pane := labels.Label == initial.Label || labels.Label == target.Name
	tab := labels.TabCustomLabel != nil && initial.TabCustomLabel != nil &&
		(*labels.TabCustomLabel == *initial.TabCustomLabel || *labels.TabCustomLabel == herdrTabLabel(target.Name))
	return pane, tab
}

// The caller holds the session store lock used to synchronize automatic and manual naming.
func pendingWorkspaceCodexLabels(s session, terminal string) (workspaceLabelTarget, error) {
	var target workspaceLabelTarget
	root, err := bridgeHome()
	if err != nil {
		return target, err
	}
	set, err := readSessionSet(root)
	if os.IsNotExist(err) {
		return target, nil
	}
	if err != nil {
		return target, err
	}
	err = readWorkspaceState(root, func(tx *sql.Tx) error {
		var data []byte
		err := tx.QueryRow("SELECT target FROM session_label_updates WHERE session_set = ? AND session_id = ?", set, s.ID).Scan(&data)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		return json.Unmarshal(data, &target)
	})
	if target.Launch == nil || target.Launch.Initial == nil || target.RunToken != s.RunToken ||
		target.Observation.Terminal != terminal || !target.matchesLaunch(s) {
		return workspaceLabelTarget{}, err
	}
	return target, err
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

func (effects *workspaceSessionEffects) signal() {
	select {
	case effects.wake <- struct{}{}:
	default:
	}
}

func (effects *workspaceSessionEffects) watch(ctx context.Context, root string) {
	for {
		labelsRetry := effects.reconcile(ctx, root)
		profileRetry := reconcileCodexProfileSync(ctx, root)
		if !labelsRetry && !profileRetry {
			select {
			case <-ctx.Done():
				return
			case <-effects.wake:
				continue
			}
		}
		timer := time.NewTimer(5 * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-effects.wake:
			timer.Stop()
		case <-timer.C:
		}
	}
}

func (labels *workspaceSessionEffects) reconcile(ctx context.Context, root string) (retry bool) {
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
