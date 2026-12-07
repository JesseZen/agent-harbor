package main

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"

	_ "github.com/ncruces/go-sqlite3/driver"
)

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

func openWorkspaceState(root string, create bool) (*sql.DB, error) {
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
	dsn := url.URL{Scheme: "file", Path: path, RawQuery: "mode=rw&_pragma=busy_timeout(5000)"}
	return sql.Open("sqlite3", dsn.String())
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

func workspaceStateVersion(tx *sql.Tx) (int, error) {
	var version int
	err := tx.QueryRow("PRAGMA user_version").Scan(&version)
	if err == nil && (version < 0 || version > 2) {
		err = errors.New("unsupported workspace database schema version")
	}
	return version, err
}

func writeWorkspaceState(root string, apply func(*sql.Tx) error) error {
	db, err := openWorkspaceState(root, true)
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.BeginTx(context.Background(), nil)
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
	if err := apply(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func readWorkspaceState(root string, read func(*sql.Tx) error) error {
	db, err := openWorkspaceState(root, false)
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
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
