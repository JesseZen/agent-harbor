package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

func (h workspaceAppService) SaveSessionCodexOptions(expected sessionView, options codexOptions) error {
	return h.SaveSessionCodexUpdate(expected, codexSessionUpdate{Options: options})
}

func (workspaceAppService) SaveSessionCodexUpdate(expected sessionView, update codexSessionUpdate) error {
	if !canEditCodexOptions(expected) {
		return errors.New("only stopped, Profile-bound Codex sessions can change options")
	}
	return submitSessionOptions(expected, sessionOptionsEdit{Codex: &update})
}

func (workspaceAppService) SaveSessionAGYOptions(expected sessionView, options agyOptions) error {
	if !canEditAGYOptions(expected) {
		return errors.New("only stopped, Profile-bound Antigravity sessions can change options")
	}
	return submitSessionOptions(expected, sessionOptionsEdit{AGY: &options})
}

func (workspaceAppService) SaveSessionClaudeModel(expected sessionView, model string) error {
	if expected.External || expected.Archived || isSessionObservedRunning(expected) {
		return errors.New("only stopped Harbor Claude Magpie sessions can change model")
	}
	edit := sessionOptionsEdit{ClaudeModel: strings.TrimSpace(model)}
	if wantsStrictClaude(expected.session, "") {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var err error
		edit.ReviewedClaudeBinding, err = reviewManagedStrictChange(ctx, expected.session, edit.ClaudeModel, "")
		if err != nil {
			return err
		}
	}
	return submitSessionOptions(expected, edit)
}

func submitSessionOptions(expected sessionView, edit sessionOptionsEdit) error {
	_, err := submitWorkspaceSessionOperation(workspaceSessionOperation{
		SessionID: expected.ID, Action: "options", Expected: &expected.session,
		HerdrSocket: os.Getenv("HERDR_SOCKET_PATH"), Options: &edit,
	})
	return err
}

func (effects *workspaceSessionEffects) editOptions(ctx context.Context, root string, op workspaceSessionOperation, digest string) error {
	return effects.editOptionsAndRecord(ctx, root, op, digest, nil)
}

func (effects *workspaceSessionEffects) editOptionsAndRecord(ctx context.Context, root string, op workspaceSessionOperation, digest string, record func(*sql.Tx, string) error) error {
	committed, err := sessionOperationCommitted(root, op, digest)
	if err != nil {
		return err
	}
	if committed {
		return effects.optionsSyncResult(retryCodexProfileSync(ctx, root, op.SessionID, op.ID))
	}
	ctx, cancel := context.WithTimeout(ctx, 14*time.Second)
	defer cancel()
	edit, err := (harborService{}).prepareSessionOptions(ctx, *op.Expected, *op.Options)
	if err != nil {
		return err
	}
	if op.Expected.CodexProfileSync != nil && !edit.updatesCodexProfile(*op.Expected) {
		return errors.New("Codex Session profile sync is pending. Choose a model to replace the pending edit, or wait for sync.")
	}
	return withStoppedSessionOptions(ctx, *op.Expected, func(env profileClientEnvironment) error {
		pending, err := prepareCodexProfileSync(op.ID, *op.Expected, edit, env)
		if err != nil {
			return err
		}
		if err := commitWorkspaceSessionOptions(root, op, digest, edit, pending, record); err != nil || pending == nil {
			return err
		}
		return effects.optionsSyncResult(applyCodexProfileSync(root, op.SessionID, op.ID, env))
	})
}

func (effects *workspaceSessionEffects) optionsSyncResult(err error) error {
	if err == nil {
		return nil
	}
	effects.signal()
	return codexProfileSyncError(fmt.Sprintf("%s %v", errSessionOptionsSavedPending, err))
}

func commitWorkspaceSessionOptions(root string, op workspaceSessionOperation, digest string, edit resolvedSessionOptions, pending *codexProfileSync, record func(*sql.Tx, string) error) error {
	return commitWorkspaceSessionMetadata(root, op, digest, func(current *session) error {
		if !sameSession(*current, *op.Expected) {
			return errors.New("session changed; review it again")
		}
		if err := edit.apply(current); err != nil {
			return err
		}
		current.CodexProfileSync = pending
		return nil
	}, record)
}
