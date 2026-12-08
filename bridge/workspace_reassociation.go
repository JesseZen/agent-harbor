package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"syscall"
)

type workspaceReassociation struct {
	Reference              herdrIdentity       `json:"reference"`
	Reason                 string              `json:"reason"`
	Observation            *runtimeObservation `json:"observation,omitempty"`
	KeepSavedShortcut      bool                `json:"keep_saved,omitempty"`
	AcceptObservedConflict bool                `json:"accept_observed,omitempty"`
	Confirmed              bool                `json:"confirmed"`
}

func (r workspaceReassociation) approval(s session) sessionApproval {
	return sessionApproval{Session: s, Observation: r.Observation, KeepSavedShortcut: r.KeepSavedShortcut,
		AcceptObservedConflict: r.AcceptObservedConflict, Confirmed: r.Confirmed}
}

func (h workspaceAppService) Open(a sessionApproval) error {
	return h.open(a, h.Reassociate)
}

func (workspaceAppService) Reassociate(a sessionApproval, ref herdrIdentity, reason string) (session, error) {
	reply, err := submitWorkspaceSessionOperation(workspaceSessionOperation{
		SessionID: a.Session.ID, Action: "reassociate", Expected: &a.Session, HerdrSocket: os.Getenv("HERDR_SOCKET_PATH"),
		Reassociation: &workspaceReassociation{
			Reference: ref, Reason: reason, Observation: a.Observation, KeepSavedShortcut: a.KeepSavedShortcut,
			AcceptObservedConflict: a.AcceptObservedConflict, Confirmed: a.Confirmed,
		},
	})
	if err != nil {
		return session{}, err
	}
	if reply.Session == nil || reply.Session.ID != a.Session.ID {
		return session{}, errors.New("workspace service did not return the reviewed Session")
	}
	return *reply.Session, nil
}

func commitWorkspaceReassociation(ctx context.Context, root string, op workspaceSessionOperation, digest string) (*session, error) {
	var result *session
	replay := func(tx *sql.Tx) error {
		var err error
		_, result, err = readSessionOperation(tx, op, digest)
		return err
	}
	if err := readWorkspaceState(root, replay); err != nil || result != nil {
		return result, err
	}
	set, err := readSessionSet(root)
	if err != nil {
		return nil, err
	}
	r := op.Reassociation
	a := r.approval(*op.Expected)
	if err := reviewReassociation(ctx, a, r.Reference); err != nil {
		return nil, err
	}
	lock, err := lockSession(op.SessionID)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	live, err := withLiveSessionSet(root, syscall.LOCK_EX, func(currentSet string) error {
		if set != currentSet {
			return errors.New("workspace changed during reassociation. Review the Session again")
		}
		return writeWorkspaceState(root, func(tx *sql.Tx) error {
			if err := replay(tx); err != nil || result != nil {
				return err
			}
			var claimants []session
			if a.Confirmed {
				var err error
				claimants, err = liveConversationClaimants(tx, set, a.Session, &r.Reference, nil)
				if err != nil {
					return err
				}
			}
			edit := trackSessionMetadataChange(func(s *session) error {
				return applyReassociation(s, a, r.Reference, r.Reason, claimants)
			})
			if err := editLiveSessionInTx(tx, set, op.SessionID, edit); err != nil {
				return err
			}
			reviewed, err := queryLiveSession(tx, set, op.SessionID)
			if err != nil {
				return err
			}
			data, err := json.Marshal(reviewed)
			if err != nil {
				return err
			}
			if _, err := tx.Exec("INSERT INTO session_operations (id, request_hash, result) VALUES (?, ?, ?)", op.ID, digest, data); err != nil {
				return err
			}
			result = &reviewed
			return nil
		})
	})
	if err != nil {
		return nil, err
	}
	if !live {
		return nil, errors.New("Session reassociation requires a SQLite workspace")
	}
	return result, nil
}
