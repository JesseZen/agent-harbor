package main

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
)

type nativeHistoryInventory map[string]os.FileInfo

func (inventory nativeHistoryInventory) equal(other nativeHistoryInventory) bool {
	return maps.EqualFunc(inventory, other, func(a, b os.FileInfo) bool {
		return os.SameFile(a, b) && a.Size() == b.Size() && a.Mode() == b.Mode() && a.ModTime().Equal(b.ModTime())
	})
}

func (s backupStager) nativeHistoryInventory(p profile) (nativeHistoryInventory, error) {
	inventory := nativeHistoryInventory{}
	if p.Kind == profileExisting && !s.cfg.IncludeExistingClients {
		return inventory, nil
	}
	for _, client := range p.Clients {
		var paths []string
		switch client.Client {
		case "codex":
			if s.checkpointClientDirectory(p, client.Home, client.HomeIdentity) {
				paths = append(paths, filepath.Join(client.Home, "sessions"), filepath.Join(client.Home, "archived_sessions"),
					filepath.Join(client.Home, "session_index.jsonl"), filepath.Join(client.Home, "history.jsonl"))
			}
			if s.checkpointClientDirectory(p, client.SQLite, client.SQLiteIdentity) {
				for _, database := range []string{"state_5.sqlite", "thread_history_1.sqlite"} {
					for _, suffix := range []string{"", "-wal", "-journal"} {
						paths = append(paths, filepath.Join(client.SQLite, database+suffix))
					}
				}
			}
		case claudeClient:
			if s.checkpointClientDirectory(p, client.Home, client.HomeIdentity) {
				paths = append(paths, filepath.Join(client.Home, "projects"), filepath.Join(client.Home, "history.jsonl"))
			}
		}
		protected := s.controlledPaths(client.Home, client.SQLite)
		for _, root := range paths {
			err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
				if err != nil {
					if path == root && errors.Is(err, fs.ErrNotExist) {
						return nil
					}
					return err
				}
				if err := s.ctx.Err(); err != nil {
					return err
				}
				if protected.contains(path) || path != root && omitBackupTreeEntry(d.Name(), s.cfg.IncludeCredentials, true) {
					if d.IsDir() {
						return filepath.SkipDir
					}
					return nil
				}
				if d.Type().IsRegular() || d.IsDir() {
					info, err := d.Info()
					if err != nil {
						return err
					}
					inventory[path] = info
				}
				return nil
			})
			if err != nil {
				return nil, err
			}
		}
	}
	return inventory, nil
}

func (s backupStager) checkpointClientDirectory(p profile, path, identity string) bool {
	if path == "" || p.Kind == profileIsolated && !restoreContains(filepath.Join(s.root, "profiles", p.ID), path) {
		return false
	}
	current, err := profileDirectory(path, p.Kind == profileIsolated)
	return err == nil && (p.Kind == profileIsolated && identity == "" || directoryIdentityMatches(identity, current))
}

// A native SQL backup is internally consistent. The inventory also checks
// that its JSONL logs, indexes and WAL belong to the same capture interval.
func (s backupStager) stageConsistentProfile(p profile, m *backupManifest) error {
	warnings, clients := len(m.Warnings), len(m.ExistingClients)
	for attempt := range 2 {
		before, err := s.nativeHistoryInventory(p)
		if err != nil {
			return err
		}
		if err := s.stageProfilePayload(p, m); err != nil {
			return err
		}
		after, err := s.nativeHistoryInventory(p)
		if err != nil {
			return err
		}
		if before.equal(after) {
			return nil
		}
		if attempt == 0 {
			for _, path := range []string{filepath.Join(s.stage, "profiles", p.ID), filepath.Join(s.stage, "shared", "existing", p.ID)} {
				if err := os.RemoveAll(path); err != nil {
					return err
				}
			}
			m.Warnings, m.ExistingClients = m.Warnings[:warnings], m.ExistingClients[:clients]
		}
	}
	return fmt.Errorf("native conversation history changed during checkpoint capture for Profile %s; retry the backup", p.ID)
}
