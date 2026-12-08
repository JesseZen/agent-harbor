package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// The selector participates in the same filesystem switch as the Profile
// registry. Session rows and operation history share the workspace database.
const sessionSetPath = "session-set"
const sessionSwitchPending = "session-switch-pending"

func readSessionSet(root string) (string, error) {
	f, err := openPrivateRegularReadOnly(filepath.Join(root, sessionSetPath), 33)
	if err != nil {
		return "", err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 34))
	if err != nil {
		return "", err
	}
	id, ok := strings.CutSuffix(string(data), "\n")
	if !ok || !validID(id) {
		return "", errors.New("invalid workspace session set")
	}
	return id, nil
}

// The commit lock excludes an in-progress switch. A journal can survive a
// killed worker, so readers must also honor it before interpreting the selector.
func checkSessionRestoreAccess(root string) error {
	for _, stage := range restoreStageDirs(root) {
		var journal restoreReplaceJournal
		err := readRestoreJSON(restoreReplaceJournalFile(stage), &journal)
		if os.IsNotExist(err) {
			for _, pending := range []string{sessionSwitchPending, filepath.Join("prev", sessionSetPath)} {
				if _, err := os.Lstat(filepath.Join(stage, pending)); !os.IsNotExist(err) {
					return errors.New("workspace session switch needs restore recovery")
				}
			}
			continue
		}
		if err != nil {
			return err
		}
		if journal.Phase == "switching" {
			return errors.New("workspace session switch needs restore recovery")
		}
		if journal.FreshResult != nil {
			record, err := readFirstRun(root)
			if err != nil {
				return err
			}
			if record.State != firstRunRestored || record.JobID != journal.JobID {
				return errors.New("restored workspace is still being published")
			}
		}
	}
	return nil
}

func lookupLiveSession(root, id string) (session, bool, error) {
	var result session
	live, err := withLiveSessionSet(root, syscall.LOCK_SH, func(set string) error {
		var err error
		result, err = getLiveSession(root, set, id)
		return err
	})
	return result, live, err
}

func readLiveSessionList(root string, recent bool) ([]session, bool, error) {
	var records []session
	lock := syscall.LOCK_SH
	if recent {
		lock = syscall.LOCK_EX
	}
	live, err := withLiveSessionSet(root, lock, func(set string) error {
		var err error
		records, _, err = loadLiveSessions(root, set, recent)
		if err == nil && recent {
			reconcileStagedStoppedPreviews(root, records)
		}
		return err
	})
	return records, live, err
}

func withLiveSessionSet(root string, mode int, read func(string) error) (bool, error) {
	if _, err := os.Lstat(filepath.Join(root, sessionSetPath)); err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	if err := checkRestoreOwnershipMarker(root); err != nil {
		return true, err
	}
	lock, err := lockSessionStore(root, mode)
	if err != nil {
		return true, err
	}
	defer lock.Close()
	if err := checkSessionRestoreAccess(root); err != nil {
		return true, err
	}
	set, err := readSessionSet(root)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return true, err
	}
	if err := checkLiveSessionFiles(root); err != nil {
		return true, err
	}
	return true, read(set)
}

func checkLiveSessionFiles(root string) error {
	legacy, err := hasLegacySessionStore(root)
	if err == nil && legacy {
		err = errors.New("legacy Session files conflict with this SQLite workspace")
	}
	return err
}

type liveSessionRow struct {
	position int
	record   string
}

func verifyLiveSessionSet(tx *sql.Tx, set string) error {
	var found string
	err := tx.QueryRow("SELECT id FROM session_sets WHERE id = ?", set).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return errors.New("selected workspace session set is missing from the database")
	}
	return err
}

func loadLiveSessions(root, set string, recent bool) ([]session, map[string]liveSessionRow, error) {
	records := []session{}
	rowsByID := make(map[string]liveSessionRow)
	err := readWorkspaceState(root, func(tx *sql.Tx) error {
		if err := verifyLiveSessionSet(tx, set); err != nil {
			return err
		}
		order := "position"
		if recent {
			order = "coalesce(last_activity_at, created_at) DESC, position"
		}
		rows, err := tx.Query("SELECT id, position, record FROM live_sessions WHERE session_set = ? ORDER BY "+order, set)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			var row liveSessionRow
			if err := rows.Scan(&id, &row.position, &row.record); err != nil {
				return err
			}
			s, err := decodeLiveSession(id, row.record)
			if err != nil {
				return err
			}
			records = append(records, s)
			rowsByID[id] = row
		}
		return rows.Err()
	})
	if err != nil {
		return nil, nil, fmt.Errorf("read selected workspace session set: %w", err)
	}
	return records, rowsByID, nil
}

func decodeLiveSession(id, data string) (session, error) {
	var s session
	if err := json.Unmarshal([]byte(data), &s); err != nil || s.ID != id || !validID(id) {
		return session{}, errors.New("invalid workspace session row")
	}
	if s.Version < 2 || s.Version > 3 {
		return session{}, errors.New("unsupported workspace session record version")
	}
	return s, nil
}

func exportLiveSessions(root, set string) (workspaceSessionRows, error) {
	records, raw, err := loadLiveSessions(root, set, false)
	if err != nil {
		return workspaceSessionRows{}, err
	}
	projects, err := loadWorkspaceProjectBindings(root, set)
	if err != nil {
		return workspaceSessionRows{}, err
	}
	sessions := workspaceSessionRows{records: records, extras: make(map[string]map[string]json.RawMessage), set: set, projects: projects}
	for id, row := range raw {
		fields, err := decodeSessionExtras([]byte(row.record))
		if err != nil {
			return workspaceSessionRows{}, err
		}
		if len(fields) != 0 {
			sessions.extras[id] = fields
		}
	}
	return sessions, nil
}

func stageRestoreSessionSet(ctx context.Context, root, next string, projects workspaceProjectBindings) error {
	sessions, err := (backupStager{ctx: ctx, root: next}).captureSessionRows()
	if err != nil {
		return err
	}
	if err := pruneUnreferencedSessionSets(root); err != nil {
		return err
	}
	sessions.projects = projects
	if err := sessions.install(root, next); err != nil {
		return err
	}
	for _, rel := range []string{"sessions.json", "session_organization.json", "session_responses.json"} {
		if err := os.Remove(filepath.Join(next, rel)); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

// Called with the backup and Session locks held. A set may be referenced by
// the published workspace, an interrupted switch, or an archive preimage.
func pruneUnreferencedSessionSets(root string) error {
	if _, err := os.Lstat(workspaceStatePath(root)); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	directories := []string{root}
	for _, stage := range restoreStageDirs(root) {
		directories = append(directories, filepath.Join(stage, "next"), filepath.Join(stage, "prev"))
	}
	archiveRoot := filepath.Join(root, replaceArchivesRel)
	if err := restoreCheckPath(archiveRoot); err != nil {
		return err
	}
	archives, err := os.ReadDir(archiveRoot)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	for _, archive := range archives {
		if validID(archive.Name()) {
			directories = append(directories, filepath.Join(archiveRoot, archive.Name(), "state"))
		}
	}
	keep := []string{}
	for _, directory := range directories {
		if err := restoreCheckPath(directory); err != nil {
			return err
		}
		set, err := readSessionSet(directory)
		if err == nil {
			keep = append(keep, set)
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	data, err := json.Marshal(keep)
	if err != nil {
		return err
	}
	return writeWorkspaceState(root, func(tx *sql.Tx) error {
		_, err := tx.Exec("DELETE FROM session_sets WHERE id NOT IN (SELECT value FROM json_each(?))", string(data))
		return err
	})
}

// Used by restore while it already holds the commit lock, including reads of
// the previous selector in a staged or archived state directory.
func readRestoreSessionRecords(root, directory string) ([]session, error) {
	set, err := readSessionSet(directory)
	if err == nil {
		records, _, err := loadLiveSessions(root, set, false)
		return records, err
	}
	if !os.IsNotExist(err) {
		return nil, err
	}
	var records []session
	err = readRestoreJSON(filepath.Join(directory, "sessions.json"), &records)
	if os.IsNotExist(err) {
		err = nil
	}
	return records, err
}

var errSessionNotFound = errors.New("session not found")

func getLiveSession(root, set, id string) (session, error) {
	pool, err := acquireWorkspaceReadPool(root)
	if err != nil {
		return session{}, err
	}
	defer pool.release()
	var data sql.NullString
	var version int
	err = pool.db.QueryRow(`
		SELECT s.record, (SELECT user_version FROM pragma_user_version)
		FROM session_sets AS g LEFT JOIN live_sessions AS s
		  ON s.session_set = g.id AND s.id = ?
		WHERE g.id = ?
	`, id, set).Scan(&data, &version)
	if errors.Is(err, sql.ErrNoRows) {
		return session{}, errors.New("selected workspace session set is missing from the database")
	}
	if err != nil {
		return session{}, err
	}
	if version < 3 || version > workspaceStateSchemaVersion {
		return session{}, errors.New("unsupported workspace session database schema version")
	}
	if !data.Valid {
		return session{}, errSessionNotFound
	}
	return decodeLiveSession(id, data.String)
}

func queryLiveSession(tx *sql.Tx, set, id string) (session, error) {
	data, err := queryLiveSessionRecord(tx, set, id)
	if err != nil {
		return session{}, err
	}
	return decodeLiveSession(id, data)
}

func queryLiveSessionRecord(tx *sql.Tx, set, id string) (string, error) {
	var data string
	err := tx.QueryRow("SELECT record FROM live_sessions WHERE session_set = ? AND id = ?", set, id).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		if err := verifyLiveSessionSet(tx, set); err != nil {
			return "", err
		}
		return "", errSessionNotFound
	}
	return data, err
}

// Detail views need the requested Session and any other live claim on its
// pane. Read both under the same database snapshot.
func readLiveSessionPaneScope(root, id string) ([]session, bool, error) {
	var records []session
	live, err := withLiveSessionSet(root, syscall.LOCK_SH, func(set string) error {
		return readWorkspaceState(root, func(tx *sql.Tx) error {
			target, err := queryLiveSession(tx, set, id)
			if err != nil {
				return err
			}
			records = append(records, target)
			if target.HerdrPane == "" {
				return nil
			}
			rows, err := tx.Query(`
				SELECT id, record FROM live_sessions
				WHERE session_set = ? AND json_extract(record, '$.herdr_pane') = ?
					AND id <> ? AND coalesce(json_extract(record, '$.archived'), 0) = 0
				ORDER BY position
			`, set, target.HerdrPane, id)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var otherID, data string
				if err := rows.Scan(&otherID, &data); err != nil {
					return err
				}
				other, err := decodeLiveSession(otherID, data)
				if err != nil {
					return err
				}
				records = append(records, other)
			}
			return rows.Err()
		})
	})
	return records, live, err
}

func liveSessionTimestamp(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.UnixMicro()
}

func liveSessionActivityTimestamp(s session) any {
	if s.LastActivityAt != nil {
		return liveSessionTimestamp(*s.LastActivityAt)
	}
	return nil
}

func editLiveSessionRecord(root, set, id string, edit func(*session) error) error {
	return writeWorkspaceState(root, func(tx *sql.Tx) error {
		return editLiveSessionInTx(tx, set, id, edit)
	})
}

func editLiveSessionInTx(tx *sql.Tx, set, id string, edit func(*session) error) error {
	record, err := queryLiveSessionRecord(tx, set, id)
	if err != nil {
		return err
	}
	s, err := decodeLiveSession(id, record)
	if err != nil {
		return err
	}
	if err := edit(&s); err != nil {
		return err
	}
	if s.ID != id {
		return errors.New("session edits cannot change the session ID")
	}
	if err := normalizeSessionVersion(&s); err != nil {
		return err
	}
	fields, err := decodeSessionExtras([]byte(record))
	if err != nil {
		return err
	}
	data, err := marshalSessionRecord(s, fields)
	if err != nil || string(data) == record {
		return err
	}
	_, err = tx.Exec("UPDATE live_sessions SET created_at = ?, last_activity_at = ?, record = ? WHERE session_set = ? AND id = ?",
		liveSessionTimestamp(s.CreatedAt), liveSessionActivityTimestamp(s), string(data), set, id)
	return err
}

func applyLiveSessionRows(tx *sql.Tx, set string, records []session, extras map[string]map[string]json.RawMessage, old map[string]liveSessionRow) error {
	positions := make(map[string]int, len(records))
	for pos := range records {
		s := &records[pos]
		if !validID(s.ID) {
			return errors.New("invalid workspace session ID")
		}
		if _, exists := positions[s.ID]; exists {
			return errors.New("duplicate workspace session ID")
		}
		if err := normalizeSessionVersion(s); err != nil {
			return err
		}
		positions[s.ID] = pos
	}
	for id, row := range old {
		if pos, keep := positions[id]; !keep || pos != row.position {
			if _, err := tx.Exec("DELETE FROM live_sessions WHERE session_set = ? AND id = ?", set, id); err != nil {
				return err
			}
		}
	}
	stmt, err := tx.Prepare(`
		INSERT INTO live_sessions (session_set, id, position, created_at, last_activity_at, record)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(session_set, id) DO UPDATE SET
		    created_at = excluded.created_at, last_activity_at = excluded.last_activity_at, record = excluded.record
	`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for pos, s := range records {
		row, existed := old[s.ID]
		data, err := marshalSessionRecord(s, extras[s.ID])
		if err != nil {
			return err
		}
		if existed && row.record != string(data) {
			fields, err := decodeSessionExtras([]byte(row.record))
			if err != nil {
				return err
			}
			data, err = marshalSessionRecord(s, fields)
			if err != nil {
				return err
			}
		}
		if existed && row.position == pos && row.record == string(data) {
			continue
		}
		if _, err := stmt.Exec(set, s.ID, pos, liveSessionTimestamp(s.CreatedAt), liveSessionActivityTimestamp(s), string(data)); err != nil {
			return err
		}
	}
	return nil
}

func (s workspaceSessionRows) install(root, selectorDir string) error {
	set, err := opaqueProfileID()
	if err != nil {
		return err
	}
	if err := writeWorkspaceState(root, func(tx *sql.Tx) error {
		if _, err := tx.Exec("INSERT INTO session_sets(id) VALUES (?)", set); err != nil {
			return err
		}
		if err := applyLiveSessionRows(tx, set, s.records, s.extras, nil); err != nil {
			return err
		}
		return saveWorkspaceProjectBindings(tx, set, s.projects)
	}); err != nil {
		return err
	}
	return writeStateFile(filepath.Join(selectorDir, sessionSetPath), []byte(set+"\n"))
}

func updateLiveSessions(root, set string, update func([]session) ([]session, error)) error {
	if err := checkLiveSessionFiles(root); err != nil {
		return err
	}
	records, old, err := loadLiveSessions(root, set, false)
	if err != nil {
		return err
	}
	before := append([]session(nil), records...)
	reconcileStagedStoppedPreviews(root, before)
	next, err := update(records)
	if err != nil || next == nil {
		return err
	}
	previews, err := stageRemovedStoppedPreviews(root, before, next)
	if err != nil {
		return err
	}
	if err := writeWorkspaceState(root, func(tx *sql.Tx) error {
		return applyLiveSessionRows(tx, set, next, nil, old)
	}); err != nil {
		previews.rollback()
		return err
	}
	return previews.commit()
}
