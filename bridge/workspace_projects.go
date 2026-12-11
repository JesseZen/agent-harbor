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
	return projects[projects.projectRoot(directory)]
}

func (projects workspaceProjectBindings) projectRoot(directory string) string {
	for path := directory; ; path = filepath.Dir(path) {
		if id := projects[path]; id != "" {
			return path
		}
		if filepath.Dir(path) == path {
			return ""
		}
	}
}

func (projects workspaceProjectBindings) rootsByID() map[string]string {
	roots := make(map[string]string, len(projects))
	for path, id := range projects {
		roots[id] = path
	}
	return roots
}

func ensureWorkspaceProjectID(tx *sql.Tx, set, directory string, inherit bool) (string, error) {
	for path := directory; path != "/"; path = filepath.Dir(path) {
		var id string
		err := tx.QueryRow("SELECT project_id FROM project_bindings WHERE session_set = ? AND directory = ?", set, path).Scan(&id)
		if !errors.Is(err, sql.ErrNoRows) {
			return id, err
		}
		if !inherit {
			break
		}
	}
	id, err := opaqueProfileID()
	if err != nil {
		return "", err
	}
	_, err = tx.Exec("INSERT INTO project_bindings (session_set, directory, project_id) VALUES (?, ?, ?)", set, directory, id)
	return id, err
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
	destinationSources := make(workspaceProjectBindings, len(source))
	moved := make(map[string]string, len(source))
	identities := make(map[string]bool, len(source))
	for path, id := range source {
		directory := restoreMappedPath(path, mappings)
		if err := restoreCheckPath(directory); err != nil {
			return nil, err
		}
		key := workspaceProjectPathKey(directory)
		if directory == "/" || destinationSources[key] != "" || identities[id] {
			return nil, fmt.Errorf("invalid or duplicate workspace project destination: %s", directory)
		}
		destinationSources[key], identities[id] = path, true
		moved[path] = key
		projects[directory] = id
	}
	for path, directory := range moved {
		parent := source.projectRoot(filepath.Dir(path))
		targetParent := destinationSources[destinationSources.projectRoot(filepath.Dir(directory))]
		// If a parent carries the only copy of the files, a separate mapping
		// of its child could put the session somewhere those files won't land.
		if targetParent != parent || parent != "" && directory != filepath.Join(moved[parent], workspaceProjectPathKey(strings.TrimPrefix(path, parent+"/"))) {
			return nil, fmt.Errorf("workspace project destination changes project nesting: %s", directory)
		}
	}
	return projects, nil
}

func workspaceProjectPathKey(path string) string {
	if runtime.GOOS == "darwin" {
		return strings.ToLower(path)
	}
	return path
}

func validWorkspaceProjectPath(root, path string) bool {
	return cleanRestorePath(path) && path != "/" && !restoreOverlaps(path, root) && !restoreCaseOverlap(path, root)
}

func validateWorkspaceProjectBindings(m backupManifest) error {
	ids := make(map[string]bool, len(m.ProjectBindings))
	for directory, id := range m.ProjectBindings {
		if !validWorkspaceProjectPath(m.SourceBridgeHome, directory) || !validID(id) || ids[id] {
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
