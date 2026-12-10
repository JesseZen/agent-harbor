package main

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"sync"

	_ "github.com/ncruces/go-sqlite3/driver"
)

const workspaceStateSchemaVersion = 13

func workspaceStatePath(root string) string {
	return filepath.Join(root, "runtime", "workspace.sqlite")
}

func workspaceRuntimeDir(root string, create bool) error {
	dir := filepath.Dir(workspaceStatePath(root))
	if err := restoreCheckPath(dir); err != nil {
		return err
	}
	if create {
		if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
			return err
		}
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode().Perm() != 0700 {
		return errors.New("workspace runtime directory must be private (mode 0700)")
	}
	return nil
}

func verifyWorkspaceStateFile(root string, create bool) (os.FileInfo, error) {
	path := workspaceStatePath(root)
	if err := workspaceRuntimeDir(root, create); err != nil {
		return nil, err
	}
	if create {
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err == nil {
			if err := file.Close(); err != nil {
				return nil, err
			}
		} else if !os.IsExist(err) {
			return nil, err
		}
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
		return nil, errors.New("workspace database must be a private regular file (mode 0600)")
	}
	return info, nil
}

func openWorkspaceState(root string) (*sql.DB, error) {
	dsn := url.URL{Scheme: "file", Path: workspaceStatePath(root), RawQuery: "mode=rw&_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)"}
	return sql.Open("sqlite3", dsn.String())
}

type workspaceReadPool struct {
	root    string
	info    os.FileInfo
	db      *sql.DB
	readers int
}

var workspaceReadPools struct {
	sync.Mutex
	current *workspaceReadPool
}

// Keep one workspace's read connections warm per process and revalidate the
// database on every checkout. Readers which straddle a root change retain
// their pool until their own transaction ends.
func acquireWorkspaceReadPool(root string) (*workspaceReadPool, error) {
	info, err := os.Lstat(workspaceStatePath(root))
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
		return nil, errors.New("workspace database must be a private regular file (mode 0600)")
	}
	workspaceReadPools.Lock()
	defer workspaceReadPools.Unlock()
	pool := workspaceReadPools.current
	if pool != nil && pool.root == root && os.SameFile(pool.info, info) {
		dir, err := os.Lstat(filepath.Dir(workspaceStatePath(root)))
		if err != nil {
			return nil, err
		}
		if !dir.IsDir() || dir.Mode().Perm() != 0700 {
			return nil, errors.New("workspace runtime directory must be private (mode 0700)")
		}
		pool.readers++
		return pool, nil
	}
	info, err = verifyWorkspaceStateFile(root, false)
	if err != nil {
		return nil, err
	}
	db, err := openWorkspaceState(root)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(2)
	if pool != nil && pool.readers == 0 {
		_ = pool.db.Close()
	}
	pool = &workspaceReadPool{root: root, info: info, db: db, readers: 1}
	workspaceReadPools.current = pool
	return pool, nil
}

func (pool *workspaceReadPool) release() {
	workspaceReadPools.Lock()
	defer workspaceReadPools.Unlock()
	pool.readers--
	if pool.readers == 0 && workspaceReadPools.current != pool {
		_ = pool.db.Close()
	}
}

const workspaceStateSchema = `
	CREATE TABLE IF NOT EXISTS restore_jobs (
		id TEXT PRIMARY KEY,
		phase TEXT NOT NULL,
		request BLOB NOT NULL,
		result BLOB,
		error TEXT NOT NULL DEFAULT ''
	) STRICT;
	CREATE TABLE IF NOT EXISTS first_run (
		singleton INTEGER PRIMARY KEY CHECK (singleton = 1),
		state TEXT NOT NULL CHECK (state IN ('pending', 'fresh', 'restored')),
		receipt_seen INTEGER NOT NULL CHECK (receipt_seen IN (0, 1)),
		job_id TEXT NOT NULL
	) STRICT;
`

const workspaceBackupJobSchema = `
	CREATE TABLE backup_jobs (
		id TEXT PRIMARY KEY,
		phase TEXT NOT NULL CHECK (phase IN ('queued', 'running', 'completed', 'failed')),
		repository TEXT NOT NULL,
		request BLOB NOT NULL,
		result BLOB,
		error TEXT NOT NULL DEFAULT ''
	) STRICT;
	CREATE INDEX backup_jobs_phase ON backup_jobs(phase);
	PRAGMA user_version = 2;
`

const workspaceLiveSessionSchema = `
	CREATE TABLE session_sets (
		id TEXT PRIMARY KEY NOT NULL
	) STRICT;
	CREATE TABLE live_sessions (
		session_set TEXT NOT NULL REFERENCES session_sets(id) ON DELETE CASCADE,
		id TEXT NOT NULL,
		position INTEGER NOT NULL CHECK (position >= 0),
		created_at INTEGER,
		last_activity_at INTEGER,
		record TEXT NOT NULL CHECK (json_valid(record) AND json_type(record) = 'object'),
		PRIMARY KEY (session_set, id),
		UNIQUE (session_set, position)
	) STRICT;
	CREATE INDEX live_sessions_recent ON live_sessions(
		session_set, coalesce(last_activity_at, created_at) DESC, position
	);
	CREATE INDEX live_sessions_pane ON live_sessions(
		session_set, json_extract(record, '$.herdr_pane')
	) WHERE json_extract(record, '$.herdr_pane') IS NOT NULL;
	PRAGMA user_version = 3;
`

const workspaceRestoreBindingSchema = `
	ALTER TABLE restore_jobs ADD COLUMN target_workspace_id TEXT NOT NULL DEFAULT '';
	ALTER TABLE restore_jobs ADD COLUMN prepared_workspace_id TEXT NOT NULL DEFAULT '';
	ALTER TABLE restore_jobs ADD COLUMN attempts INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE restore_jobs ADD COLUMN needs_caller_s3_environment INTEGER NOT NULL DEFAULT 0;
	PRAGMA user_version = 4;
`

const workspaceProjectBindingSchema = `
	CREATE TABLE project_bindings (
		session_set TEXT NOT NULL REFERENCES session_sets(id) ON DELETE CASCADE,
		directory TEXT NOT NULL,
		project_id TEXT NOT NULL CHECK (length(project_id) = 32 AND project_id NOT GLOB '*[^0-9a-f]*'),
		PRIMARY KEY (session_set, directory),
		UNIQUE (session_set, project_id)
	) STRICT;
	PRAGMA user_version = 5;
`

const workspaceBackupScheduleSchema = `
	CREATE TABLE backup_schedule (
		singleton INTEGER PRIMARY KEY CHECK (singleton = 1),
		epoch TEXT NOT NULL,
		repository TEXT NOT NULL,
		started_at INTEGER NOT NULL,
		next_at INTEGER NOT NULL,
		interval_minutes INTEGER NOT NULL CHECK (interval_minutes BETWEEN 5 AND 1440),
		needs_caller_environment INTEGER NOT NULL CHECK (needs_caller_environment IN (0, 1))
	) STRICT;
	PRAGMA user_version = 6;
`

const workspaceRestoreTimingSchema = `
	ALTER TABLE restore_jobs ADD COLUMN started_at_ms INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE restore_jobs ADD COLUMN finished_at_ms INTEGER NOT NULL DEFAULT 0;
	PRAGMA user_version = 7;
`

const workspaceSessionOperationSchema = `
	CREATE TABLE session_operations (
		id TEXT PRIMARY KEY NOT NULL,
		request_hash TEXT NOT NULL
	) STRICT;
	PRAGMA user_version = 8;
`

const workspaceConversationClaimSchema = `
	CREATE INDEX live_sessions_conversation ON live_sessions(
		session_set, json_extract(record, '$.cli'), json_extract(record, '$.conversation.reference.value')
	);
	CREATE INDEX live_sessions_foreground_conversation ON live_sessions(
		session_set, json_extract(record, '$.cli'), json_extract(record, '$.conversation.live_reference.value')
	) WHERE json_extract(record, '$.conversation.live_reference.value') IS NOT NULL;
	CREATE INDEX live_sessions_observed_conversation ON live_sessions(
		session_set, json_extract(record, '$.cli'), json_extract(record, '$.conversation.observed_reference.value')
	) WHERE json_extract(record, '$.conversation.observed_reference.value') IS NOT NULL;
	CREATE INDEX live_sessions_codex_conversation ON live_sessions(
		session_set, json_extract(record, '$.cli'), json_extract(record, '$.codex_session_id')
	) WHERE json_extract(record, '$.codex_session_id') IS NOT NULL;
	PRAGMA user_version = 9;
`

const workspaceSessionCreationSchema = `
	ALTER TABLE session_operations ADD COLUMN result BLOB;
	PRAGMA user_version = 10;
`

const workspaceSessionLabelsSchema = `
	CREATE TABLE session_label_updates (
		session_set TEXT NOT NULL REFERENCES session_sets(id) ON DELETE CASCADE,
		session_id TEXT NOT NULL,
		operation_id TEXT NOT NULL UNIQUE REFERENCES session_operations(id) ON DELETE CASCADE,
		target BLOB NOT NULL,
		PRIMARY KEY (session_set, session_id)
	) STRICT;
	PRAGMA user_version = 11;
`

const workspaceSessionStopSchema = `
	CREATE TABLE session_stop_jobs (
		id TEXT PRIMARY KEY NOT NULL,
		session_set TEXT NOT NULL,
		session_id TEXT NOT NULL,
		request BLOB NOT NULL,
		request_hash TEXT NOT NULL,
		phase TEXT NOT NULL CHECK (phase IN ('queued', 'dispatching', 'waiting_exit', 'observing', 'closing', 'completed', 'failed')),
		deadline_ms INTEGER NOT NULL DEFAULT 0,
		created_ms INTEGER NOT NULL,
		error TEXT NOT NULL DEFAULT ''
	) STRICT;
	CREATE UNIQUE INDEX one_active_session_stop ON session_stop_jobs(session_id) WHERE phase NOT IN ('completed', 'failed');
	PRAGMA user_version = 12;
`

const workspaceSessionReconfigureSchema = `
	ALTER TABLE session_stop_jobs RENAME TO previous_session_stop_jobs;
	DROP INDEX one_active_session_stop;
	CREATE TABLE session_stop_jobs (
		id TEXT PRIMARY KEY NOT NULL,
		session_set TEXT NOT NULL,
		session_id TEXT NOT NULL,
		request BLOB NOT NULL,
		request_hash TEXT NOT NULL,
		phase TEXT NOT NULL CHECK (phase IN ('queued', 'dispatching', 'waiting_exit', 'observing', 'closing', 'applying_options', 'preparing_resume', 'opening_pane', 'completed', 'failed')),
		deadline_ms INTEGER NOT NULL DEFAULT 0,
		created_ms INTEGER NOT NULL,
		error TEXT NOT NULL DEFAULT '',
		saved_session BLOB,
		launched_pane BLOB
	) STRICT;
	INSERT INTO session_stop_jobs (id, session_set, session_id, request, request_hash, phase, deadline_ms, created_ms, error)
		SELECT id, session_set, session_id, request, request_hash, phase, deadline_ms, created_ms, error FROM previous_session_stop_jobs;
	DROP TABLE previous_session_stop_jobs;
	CREATE UNIQUE INDEX one_active_session_stop ON session_stop_jobs(session_id) WHERE phase NOT IN ('completed', 'failed');
	PRAGMA user_version = 13;
`

func workspaceStateVersion(tx *sql.Tx) (int, error) {
	var version int
	err := tx.QueryRow("PRAGMA user_version").Scan(&version)
	if err == nil && (version < 0 || version > workspaceStateSchemaVersion) {
		err = errors.New("unsupported workspace database schema version")
	}
	return version, err
}

func writeWorkspaceState(root string, apply func(*sql.Tx) error) error {
	return writeWorkspaceStateContext(context.Background(), root, apply)
}

// A callback's revoked/cancelled request must not commit after waiting for
// another SQLite writer. Ordinary background services retain the old contract.
func writeWorkspaceStateContext(ctx context.Context, root string, apply func(*sql.Tx) error) error {
	if _, err := verifyWorkspaceStateFile(root, true); err != nil {
		return err
	}
	db, err := openWorkspaceState(root)
	if err != nil {
		return err
	}
	defer db.Close()
	// Reserve the SQLite writer before reading the schema or a record.
	// A deferred transaction can fail immediately when it upgrades a read
	// while the backup worker or a Session writer is committing.
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	version, err := workspaceStateVersion(tx)
	if err != nil {
		return err
	}
	if version == 0 {
		if _, err := tx.Exec(workspaceStateSchema); err != nil {
			return err
		}
	}
	if version < 2 {
		if _, err := tx.Exec(workspaceBackupJobSchema); err != nil {
			return err
		}
	}
	if version < 3 {
		if _, err := tx.Exec(workspaceLiveSessionSchema); err != nil {
			return err
		}
	}
	if version < 4 {
		if _, err := tx.Exec(workspaceRestoreBindingSchema); err != nil {
			return err
		}
	}
	if version < 5 {
		if _, err := tx.Exec(workspaceProjectBindingSchema); err != nil {
			return err
		}
	}
	if version < 6 {
		if _, err := tx.Exec(workspaceBackupScheduleSchema); err != nil {
			return err
		}
	}
	if version < 7 {
		if _, err := tx.Exec(workspaceRestoreTimingSchema); err != nil {
			return err
		}
	}
	if version < 8 {
		if _, err := tx.Exec(workspaceSessionOperationSchema); err != nil {
			return err
		}
	}
	if version < 9 {
		if _, err := tx.Exec(workspaceConversationClaimSchema); err != nil {
			return err
		}
	}
	if version < 10 {
		if _, err := tx.Exec(workspaceSessionCreationSchema); err != nil {
			return err
		}
	}
	if version < 11 {
		if _, err := tx.Exec(workspaceSessionLabelsSchema); err != nil {
			return err
		}
	}
	if version < 12 {
		if _, err := tx.Exec(workspaceSessionStopSchema); err != nil {
			return err
		}
	}
	if version < 13 {
		if _, err := tx.Exec(workspaceSessionReconfigureSchema); err != nil {
			return err
		}
	}
	if err := apply(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func readWorkspaceState(root string, read func(*sql.Tx) error) error {
	pool, err := acquireWorkspaceReadPool(root)
	if err != nil {
		return err
	}
	defer pool.release()
	tx, err := pool.db.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	version, err := workspaceStateVersion(tx)
	if err == nil && version == 0 {
		return os.ErrNotExist
	}
	if err != nil {
		return err
	}
	return read(tx)
}
