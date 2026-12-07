package main

import (
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
)

// Directory bindings are scoped to a Session set so an archived workspace
// can recover the project identities that belonged to its Sessions.
type workspaceProjectBindings map[string]string

func (projects workspaceProjectBindings) projectID(directory string) string {
	for path := directory; ; {
		if id := projects[path]; id != "" {
			return id
		}
		parent := filepath.Dir(path)
		if parent == path {
			return ""
		}
		path = parent
	}
}

func loadWorkspaceProjectBindings(root, set string) (workspaceProjectBindings, error) {
	projects := make(workspaceProjectBindings)
	err := readWorkspaceState(root, func(tx *sql.Tx) error {
		version, err := workspaceStateVersion(tx)
		if err != nil || version < 5 {
			return err
		}
		rows, err := tx.Query("SELECT directory, project_id FROM project_bindings WHERE session_set = ?", set)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var directory, id string
			if err := rows.Scan(&directory, &id); err != nil {
				return err
			}
			if !cleanRestorePath(directory) || directory == "/" || !validID(id) {
				return errors.New("invalid stored workspace project binding")
			}
			projects[directory] = id
		}
		return rows.Err()
	})
	return projects, err
}

func saveWorkspaceProjectBindings(tx *sql.Tx, set string, projects workspaceProjectBindings) error {
	for directory, id := range projects {
		if _, err := tx.Exec("INSERT INTO project_bindings (session_set, directory, project_id) VALUES (?, ?, ?)", set, directory, id); err != nil {
			return err
		}
	}
	return nil
}

func restoreWorkspaceProjectBindings(m backupManifest, plans []restoreProjectPlan, explicit map[string]string) (workspaceProjectBindings, error) {
	source := m.ProjectBindings
	if source == nil {
		source = make(workspaceProjectBindings, len(m.Projects))
		for _, project := range m.Projects {
			if validID(project.ID) {
				source[project.OriginalPath] = project.ID
			}
		}
	}
	mappings := restoreSessionMappings(plans, explicit)
	projects := make(workspaceProjectBindings, len(source))
	destinations := make(workspaceProjectBindings, len(source))
	identities := make(map[string]bool, len(source))
	for path, id := range source {
		directory := restoreMappedPath(path, mappings)
		if err := restoreCheckPath(directory); err != nil {
			return nil, err
		}
		key := directory
		if runtime.GOOS == "darwin" {
			key = strings.ToLower(key)
		}
		if directory == "/" || destinations[key] != "" || identities[id] {
			return nil, fmt.Errorf("invalid or duplicate workspace project destination: %s", directory)
		}
		destinations[key], identities[id] = id, true
		projects[directory] = id
	}
	for directory := range destinations {
		if destinations.projectID(filepath.Dir(directory)) != "" {
			return nil, fmt.Errorf("workspace project destination overlaps another project: %s", directory)
		}
	}
	return projects, nil
}

func validateWorkspaceProjectBindings(m backupManifest) error {
	ids := make(map[string]bool, len(m.ProjectBindings))
	for directory, id := range m.ProjectBindings {
		if !cleanRestorePath(directory) || directory == "/" || restoreOverlaps(directory, m.SourceBridgeHome) || !validID(id) || ids[id] {
			return errors.New("invalid or duplicate checkpoint project binding")
		}
		ids[id] = true
	}
	if m.ProjectBindings != nil {
		for _, p := range m.Projects {
			if m.ProjectBindings[p.OriginalPath] != p.ID {
				return errors.New("checkpoint project files do not match their project binding")
			}
		}
	}
	return nil
}
