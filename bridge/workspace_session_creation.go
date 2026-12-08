package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

func (h workspaceAppService) Create(d sessionDraft) (session, error) {
	creation, err := h.prepareSessionCreation(d)
	if err != nil {
		return session{}, err
	}
	creation.ProjectIdentity, err = observedDirectoryIdentity(creation.Draft.Directory)
	if err != nil {
		return session{}, err
	}
	reply, err := submitWorkspaceSessionOperation(workspaceSessionOperation{Action: "create", Creation: &creation})
	if err != nil {
		return session{}, err
	}
	if reply.Session == nil || !validID(reply.Session.ID) {
		return session{}, errors.New("workspace service did not return the created session")
	}
	return *reply.Session, nil
}

func commitWorkspaceSessionCreation(root string, op workspaceSessionOperation, digest string) (*session, error) {
	lock, err := lockSessionStore(root, syscall.LOCK_EX)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	var replayed bool
	var saved *session
	err = readWorkspaceState(root, func(tx *sql.Tx) error {
		var err error
		replayed, saved, err = readSessionOperation(tx, op, digest)
		return err
	})
	if err != nil || replayed {
		return saved, err
	}
	if err := checkSessionRestoreAccess(root); err != nil {
		return nil, err
	}
	if err := checkLiveSessionFiles(root); err != nil {
		return nil, err
	}
	c := op.Creation
	if err := c.verifyBindings(root); err != nil {
		return nil, err
	}
	s, err := c.newRecord()
	if err != nil {
		return nil, err
	}
	set, err := readSessionSet(root)
	if os.IsNotExist(err) {
		// Publish an empty set before accepting any creation. From then on
		// the row and its receipt share one transaction.
		if err := (workspaceSessionRows{}).install(root, root); err != nil {
			return nil, err
		}
		set, err = readSessionSet(root)
	}
	if err != nil {
		return nil, err
	}
	err = writeWorkspaceState(root, func(tx *sql.Tx) error {
		if err := verifyLiveSessionSet(tx, set); err != nil {
			return err
		}
		candidates, err := querySessionParentCandidates(tx, set, c.Draft, c.Origin)
		if err != nil {
			return err
		}
		s.ParentID, s.RootID, err = resolveSessionParentLocked(root, candidates, c.Draft, c.Origin)
		if err != nil {
			return err
		}
		if validWorkspaceProjectPath(root, s.WorkingDirectory) {
			s.ProjectID, err = ensureWorkspaceProjectID(tx, set, s.WorkingDirectory, true)
			if err != nil {
				return err
			}
		}
		data, err := json.Marshal(s)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`
			INSERT INTO live_sessions (session_set, id, position, created_at, record)
			VALUES (?, ?, (SELECT coalesce(max(position) + 1, 0) FROM live_sessions WHERE session_set = ?), ?, ?)
		`, set, s.ID, set, liveSessionTimestamp(s.CreatedAt), string(data)); err != nil {
			return err
		}
		_, err = tx.Exec("INSERT INTO session_operations (id, request_hash, result) VALUES (?, ?, ?)", op.ID, digest, data)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &s, nil
}

func (c sessionCreation) verifyBindings(root string) error {
	d := c.Draft
	if !filepath.IsAbs(d.Directory) {
		return errors.New("session creation requires an absolute project directory")
	}
	identity, err := observedDirectoryIdentity(d.Directory)
	if err != nil || identity != c.ProjectIdentity {
		return errors.New("working directory changed before session creation")
	}
	if d.Profile == nil || d.Profile.Client != d.Client {
		return ErrProfileIdentity
	}
	profile, home, err := resolveProfileRecord(*d.Profile)
	if err != nil {
		return err
	}
	if (d.Client == claudeClient) != (c.Claude != nil) || (d.Client == agyClient) != (c.AGY != nil) {
		return errors.New("session creation is missing matching client evidence")
	}
	if c.Claude != nil {
		config, runtime, err := claudeDirectories(profile.Kind, home.Home, home.Runtime)
		if err != nil || c.Claude.ProjectIdentity != identity || c.Claude.ConfigDir != home.Home ||
			c.Claude.ConfigIdentity != config || !directoryIdentityMatches(home.HomeIdentity, config) ||
			(home.RuntimeIdentity != "" && !directoryIdentityMatches(home.RuntimeIdentity, runtime)) {
			return ErrProfileIdentity
		}
	}
	if c.AGY != nil {
		history, err := profileDirectory(filepath.Join(home.Home, ".gemini", "antigravity-cli"), false)
		if err != nil || profile.Kind != profileExisting || c.AGY.ProjectIdentity != identity || c.AGY.HistoryIdentity != history {
			return ErrProfileIdentity
		}
	}
	if d.Connection == "magpie" {
		if c.Instance == nil || c.Instance.ID != d.Instance {
			return errors.New("session creation requires the selected Magpie instance")
		}
		registry, err := readMagpieRegistry(filepath.Join(root, "magpie.json"))
		if err != nil {
			return err
		}
		instance, ok := registry.find(d.Instance)
		if !ok || instance.Address != c.Instance.Address || instance.ConfigDir != c.Instance.ConfigDir ||
			instance.Kind != c.Instance.Kind || instance.Executable != c.Instance.Executable {
			return errors.New("Magpie instance changed before session creation")
		}
	} else if c.Instance != nil {
		return errors.New("native session creation does not take a Magpie instance")
	}
	return nil
}

func querySessionParentCandidates(tx *sql.Tx, set string, d sessionDraft, origin sessionParentOrigin) ([]session, error) {
	id := d.ParentID
	if id == "" && d.InheritParent && !d.Standalone {
		id = origin.SessionID
	}
	if id != "" {
		parent, err := queryLiveSession(tx, set, id)
		if errors.Is(err, errSessionNotFound) {
			return nil, nil
		}
		return []session{parent}, err
	}
	if d.Standalone || !d.InheritParent || origin.Pane == "" {
		return nil, nil
	}
	rows, err := tx.Query(`
		SELECT id, record FROM live_sessions
		WHERE session_set = ? AND json_extract(record, '$.herdr_pane') = ?
		  AND coalesce(json_extract(record, '$.archived'), 0) = 0
	`, set, origin.Pane)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var candidates []session
	for rows.Next() {
		var id, data string
		if err := rows.Scan(&id, &data); err != nil {
			return nil, err
		}
		s, err := decodeLiveSession(id, data)
		if err != nil {
			return nil, err
		}
		candidates = append(candidates, s)
	}
	return candidates, rows.Err()
}
