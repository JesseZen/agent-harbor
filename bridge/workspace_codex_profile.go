package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"syscall"
	"time"

	"github.com/BurntSushi/toml"
)

var errCodexProfileSyncPending = errors.New("Codex Session profile sync is pending. Wait for sync before resuming.")
var errSessionOptionsSavedPending = errors.New("Options saved. Codex Session profile sync is pending.")

type codexProfileSyncError string

func (e codexProfileSyncError) Error() string { return string(e) }
func (e codexProfileSyncError) Is(target error) bool {
	return target == errSessionOptionsSavedPending
}

type codexProfileModel struct {
	Model  string `json:"model" toml:"model"`
	Effort string `json:"effort,omitempty" toml:"model_reasoning_effort"`
}

// Keep the intent in the Session so a checkpoint can carry an interrupted
// edit along with the before or after version of the owned profile.
type codexProfileSync struct {
	OperationID string             `json:"operation_id"`
	Previous    *codexProfileModel `json:"previous,omitempty"`
}

func ownedSessionModel(s session, env profileClientEnvironment) (string, string, []byte, *codexProfileModel, error) {
	home, path, marker, err := magpieCodexProfilePath(s.ID, env.Environment)
	if err != nil {
		return "", "", nil, nil, err
	}
	if s.CodexHome != "" && filepath.Clean(s.CodexHome) != filepath.Clean(home) {
		return "", "", nil, nil, errors.New("the Codex Session has a different saved profile directory")
	}
	data, err := readOwnedCodexProfile(path, marker)
	if errors.Is(err, os.ErrNotExist) {
		return path, marker, nil, nil, nil
	}
	if err != nil {
		return "", "", nil, nil, err
	}
	model, err := decodeCodexProfileModel(data)
	if err != nil {
		return "", "", nil, nil, fmt.Errorf("invalid TOML in the Codex Session profile: %w", err)
	}
	return path, marker, data, &model, nil
}

func prepareCodexProfileSync(op string, expected session, edit resolvedSessionOptions, env profileClientEnvironment) (*codexProfileSync, error) {
	if !edit.updatesCodexProfile(expected) {
		return nil, nil
	}
	_, marker, data, previous, err := ownedSessionModel(expected, env)
	if err != nil {
		return nil, err
	}
	r := edit.codex
	target := codexProfileModel{Model: r.model, Effort: r.options.ReasoningEffort}
	if previous == nil && !expected.Started || previous != nil && *previous == target {
		return nil, nil
	}
	if _, err := renderSessionProfileUpdate(data, marker, target); err != nil {
		return nil, err
	}
	return &codexProfileSync{OperationID: op, Previous: previous}, nil
}

// The checkpoint reads Session metadata before copying its Profile files.
// A pending row can be captured with either file version, so only the
// projection needs to wait for the capture to finish.
func openCodexProfileSyncLock(root string) (*os.File, error) {
	if err := workspaceRuntimeDir(root, true); err != nil {
		return nil, err
	}
	return openRestoreLock(filepath.Join(root, "runtime", "codex-profile-sync.lock"), true)
}

// The caller holds the Profile and per-Session launch locks. Herdr and
// filesystem work stay outside the database writer transaction.
func applyCodexProfileSync(root, id, operation string, env profileClientEnvironment) error {
	s, live, err := lookupLiveSession(root, id)
	if err != nil || !live || s.CodexProfileSync == nil || s.CodexProfileSync.OperationID != operation {
		return err
	}
	if !sameProfileBinding(s.Profile, &env.Binding) || s.CLI != "codex" || s.Mode != "magpie" || joinedCodex(s) {
		return ErrProfileIdentity
	}
	if processGroupActive(s.ProcessGroup) {
		return errors.New("the Codex Session is still active")
	}
	guard, err := openCodexProfileSyncLock(root)
	if err != nil {
		return err
	}
	defer guard.Close()
	if err := syscall.Flock(int(guard.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return errors.New("a checkpoint is capturing the Codex profile")
		}
		return err
	}
	path, marker, data, current, err := ownedSessionModel(s, env)
	if err != nil {
		return err
	}
	target := codexProfileModel{Model: s.MagpieModel, Effort: codexOptionsValue(s.CodexOptions).ReasoningEffort}
	if current == nil || *current != target {
		if !reflect.DeepEqual(current, s.CodexProfileSync.Previous) {
			return errors.New("the model or reasoning effort in the Codex Session profile changed while the edit was pending")
		}
		updated, err := renderSessionProfileUpdate(data, marker, target)
		if err != nil {
			return err
		}
		if err := writeStateFile(path, updated); err != nil {
			return err
		}
	} else if err := syncStateDirectory(filepath.Dir(path)); err != nil {
		return err
	}
	_, err = withLiveSessionSet(root, syscall.LOCK_EX, func(set string) error {
		return editLiveSessionRecord(root, set, id, func(current *session) error {
			if reflect.DeepEqual(current.CodexProfileSync, s.CodexProfileSync) {
				current.CodexProfileSync = nil
			}
			return nil
		})
	})
	return err
}

func renderSessionProfileUpdate(data []byte, marker string, target codexProfileModel) ([]byte, error) {
	updated := renderCodexProfileModel(data, marker, target.Model, target.Effort)
	if model, err := decodeCodexProfileModel(updated); err != nil || model != target {
		return nil, errors.New("the current Codex Session profile cannot be updated without changing unrelated settings")
	}
	before, after := map[string]any{}, map[string]any{}
	if _, err := toml.Decode(string(data), &before); err != nil {
		return nil, err
	}
	if _, err := toml.Decode(string(updated), &after); err != nil {
		return nil, err
	}
	for _, fields := range []map[string]any{before, after} {
		delete(fields, "model")
		delete(fields, "model_reasoning_effort")
	}
	if !reflect.DeepEqual(before, after) {
		return nil, errors.New("the current Codex Session profile cannot be updated without changing unrelated settings")
	}
	return updated, nil
}

func retryCodexProfileSync(ctx context.Context, root, id, operation string) error {
	s, live, err := lookupLiveSession(root, id)
	if errors.Is(err, errSessionNotFound) {
		return nil
	}
	if err != nil || !live || s.CodexProfileSync == nil || s.CodexProfileSync.OperationID != operation {
		return err
	}
	if s.Profile == nil {
		return ErrProfileIdentity
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	release, err := acquireProfileClient(ctx, *s.Profile)
	if err != nil {
		return err
	}
	defer release()
	env, err := sessionClientEnvironment(s)
	if err != nil {
		return err
	}
	lock, err := lockSession(id)
	if err != nil {
		return err
	}
	defer lock.Close()
	return applyCodexProfileSync(root, id, operation, env)
}

func reconcileCodexProfileSync(ctx context.Context, root string) (retry bool) {
	type pendingEdit struct{ session, operation string }
	var edits []pendingEdit
	if _, err := withLiveSessionSet(root, syscall.LOCK_SH, func(set string) error {
		return readWorkspaceState(root, func(tx *sql.Tx) error {
			rows, err := tx.Query(`
				SELECT id, json_extract(record, '$.codex_profile_sync.operation_id')
				FROM live_sessions WHERE session_set = ?
				AND json_extract(record, '$.codex_profile_sync.operation_id') IS NOT NULL
			`, set)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var edit pendingEdit
				if err := rows.Scan(&edit.session, &edit.operation); err != nil {
					return err
				}
				edits = append(edits, edit)
			}
			return rows.Err()
		})
	}); err != nil {
		return true
	}
	for _, edit := range edits {
		if ctx.Err() != nil {
			return false
		}
		if err := retryCodexProfileSync(ctx, root, edit.session, edit.operation); err != nil {
			retry = true
		}
	}
	return retry
}
