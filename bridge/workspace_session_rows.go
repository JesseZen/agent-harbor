package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
)

const sessionCheckpointFormat = "sqlite-v1"
const sessionCheckpointPath = "workspace.sqlite"

func validSessionCheckpointManifest(m backupManifest) bool {
	return m.SessionsCount >= 0 && (m.SessionStore == "" || m.SessionStore == sessionCheckpointFormat)
}

const workspaceSessionTable = `
	CREATE TABLE sessions (
		id TEXT PRIMARY KEY NOT NULL,
		position INTEGER NOT NULL UNIQUE CHECK (position >= 0),
		record TEXT NOT NULL CHECK (json_valid(record) AND json_type(record) = 'object')
	) STRICT;
`

type workspaceSessionRows struct {
	records  []session
	extras   map[string]map[string]json.RawMessage
	set      string
	projects workspaceProjectBindings
}

func openSessionCheckpoint(path string, writable bool) (*sql.DB, error) {
	mode := "ro&immutable=1"
	if writable {
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return nil, err
		}
		if err := f.Close(); err != nil {
			return nil, err
		}
		mode = "rw"
	}
	file, err := openBackupRegular(path)
	if err != nil {
		return nil, err
	}
	if err := file.Close(); err != nil {
		return nil, err
	}
	dsn := url.URL{Scheme: "file", Path: path, RawQuery: "mode=" + mode + "&_pragma=trusted_schema(OFF)"}
	return sql.Open("sqlite3", dsn.String())
}

func writeSessionCheckpoint(ctx context.Context, path string, sessions workspaceSessionRows) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	db, err := openSessionCheckpoint(path, true)
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, workspaceSessionTable); err != nil {
		return err
	}
	if err := insertWorkspaceSessionRows(ctx, tx, sessions); err != nil {
		return err
	}
	return tx.Commit()
}

func insertWorkspaceSessionRows(ctx context.Context, tx *sql.Tx, sessions workspaceSessionRows) error {
	stmt, err := tx.PrepareContext(ctx, "INSERT INTO sessions (id, position, record) VALUES (?, ?, ?)")
	if err != nil {
		return err
	}
	defer stmt.Close()
	for pos, record := range sessions.records {
		if !validID(record.ID) {
			return errors.New("workspace checkpoint contains an invalid session ID")
		}
		data, err := marshalSessionRecord(record, sessions.extras[record.ID])
		if err != nil {
			return err
		}
		if _, err := stmt.ExecContext(ctx, record.ID, pos, string(data)); err != nil {
			return fmt.Errorf("write workspace session row: %w", err)
		}
	}
	return nil
}

func readSessionCheckpoint(ctx context.Context, path string, expected int) (workspaceSessionRows, error) {
	db, err := openSessionCheckpoint(path, false)
	if err != nil {
		return workspaceSessionRows{}, err
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, "SELECT id, position, record FROM sessions ORDER BY position")
	if err != nil {
		return workspaceSessionRows{}, err
	}
	defer rows.Close()
	sessions := workspaceSessionRows{records: []session{}}
	for rows.Next() {
		var id string
		var pos int
		var raw []byte
		if err := rows.Scan(&id, &pos, &raw); err != nil {
			return workspaceSessionRows{}, err
		}
		if pos != len(sessions.records) || pos >= expected || !validID(id) {
			return workspaceSessionRows{}, errors.New("invalid workspace session row identity or position")
		}
		var record session
		if err := json.Unmarshal(raw, &record); err != nil || record.ID != id {
			return workspaceSessionRows{}, errors.New("workspace session row does not match its session ID")
		}
		if err := checkSessionRecordVersion(record.Version); err != nil {
			return workspaceSessionRows{}, fmt.Errorf("session %s: %w", id, err)
		}
		sessions.records = append(sessions.records, record)
		fields, err := decodeSessionExtras(raw)
		if err != nil {
			return workspaceSessionRows{}, err
		}
		if len(fields) != 0 {
			if sessions.extras == nil {
				sessions.extras = make(map[string]map[string]json.RawMessage)
			}
			sessions.extras[id] = fields
		}
	}
	if err := rows.Err(); err != nil {
		return workspaceSessionRows{}, err
	}
	if len(sessions.records) != expected {
		return workspaceSessionRows{}, errors.New("session count differs from the snapshot manifest")
	}
	return sessions, nil
}

func decodeSessionExtras(raw []byte) (map[string]json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	for name := range fields {
		if knownSessionJSONKeys[name] {
			delete(fields, name)
		}
	}
	return fields, nil
}
