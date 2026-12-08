package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"syscall"
)

func updateSessionIdentity(id string, ref *herdrIdentity, priorReports []herdrIdentity, update func(*session, []session)) error {
	root, err := bridgeHome()
	if err != nil {
		return err
	}
	live, err := withLiveSessionSet(root, syscall.LOCK_EX, func(set string) error {
		var target session
		var owners []session
		err := readWorkspaceState(root, func(tx *sql.Tx) error {
			var err error
			target, err = queryLiveSession(tx, set, id)
			if err != nil {
				return err
			}
			owners, err = liveConversationClaimants(tx, set, target, ref, priorReports)
			return err
		})
		if errors.Is(err, errSessionNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		before, err := json.Marshal(target)
		if err != nil {
			return err
		}
		update(&target, owners)
		after, err := json.Marshal(target)
		if err != nil || bytes.Equal(before, after) {
			return err
		}
		return editLiveSessionRecord(root, set, id, func(s *session) error {
			*s = target
			return nil
		})
	})
	if live || err != nil {
		return err
	}
	return withSessions(func(all []session) ([]session, error) {
		for i := range all {
			if all[i].ID == id {
				before, err := json.Marshal(all[i])
				if err != nil {
					return nil, err
				}
				update(&all[i], all)
				after, err := json.Marshal(all[i])
				if err != nil || bytes.Equal(before, after) {
					return nil, err
				}
				return all, nil
			}
		}
		return nil, nil
	})
}

// The indexes narrow by client and reference value. The state machine still
// checks the complete reference, Profile and live process ownership in Go.
func liveConversationClaimants(tx *sql.Tx, set string, target session, ref *herdrIdentity, priorReports []herdrIdentity) ([]session, error) {
	values := make([]string, 0, len(priorReports)+1)
	if ref != nil {
		values = append(values, ref.Value)
	}
	for _, report := range priorReports {
		values = append(values, report.Value)
	}
	if len(values) == 0 {
		return nil, nil
	}
	encoded, err := json.Marshal(values)
	if err != nil {
		return nil, err
	}
	rows, err := tx.Query(liveConversationClaimQuery, set, target.CLI, string(encoded), target.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []session
	for rows.Next() {
		var id, raw string
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		s, err := decodeLiveSession(id, raw)
		if err != nil {
			return nil, err
		}
		result = append(result, s)
	}
	return result, rows.Err()
}

// Keep the short list of reference values outermost. Letting SQLite reorder
// either join can make it scan the selected Session set before filtering.
const liveConversationClaimQuery = `
	WITH wanted AS (SELECT value FROM json_each(?3)), claims AS (
		SELECT id FROM wanted CROSS JOIN live_sessions
		WHERE session_set = ?1 AND json_extract(record, '$.cli') = ?2
		  AND json_extract(record, '$.conversation.reference.value') = wanted.value
		UNION
		SELECT id FROM wanted CROSS JOIN live_sessions
		WHERE ?2 = 'claude' AND session_set = ?1 AND json_extract(record, '$.cli') = ?2
		  AND json_extract(record, '$.conversation.live_reference.value') = wanted.value
		UNION
		SELECT id FROM wanted CROSS JOIN live_sessions
		WHERE ?2 = 'claude' AND session_set = ?1 AND json_extract(record, '$.cli') = ?2
		  AND json_extract(record, '$.conversation.observed_reference.value') = wanted.value
		UNION
		SELECT id FROM wanted CROSS JOIN live_sessions
		WHERE ?2 = 'codex' AND session_set = ?1 AND json_extract(record, '$.cli') = ?2
		  AND json_extract(record, '$.codex_session_id') = wanted.value
	)
	SELECT s.id, s.record FROM claims
	CROSS JOIN live_sessions AS s ON s.session_set = ?1 AND s.id = claims.id
	WHERE s.id <> ?4
`
