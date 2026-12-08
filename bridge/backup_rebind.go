package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/BurntSushi/toml"
)

func restoreCaseOverlap(a, b string) bool {
	return runtime.GOOS == "darwin" && restoreOverlaps(strings.ToLower(a), strings.ToLower(b))
}

// State collectors write regular files only. Use fresh private directories and
// files even if the extraction tool preserved other permission bits.
func stageRestorePath(ctx context.Context, source, target string) error {
	return copyRestoreTree(ctx, source, target, false)
}

func copyRestoreTree(ctx context.Context, source, target string, local bool) error {
	dir, err := os.OpenRoot(filepath.Dir(source))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer dir.Close()
	return copyRestoreRootTree(ctx, dir, filepath.Base(source), target, local)
}

func copyRestoreRootTree(ctx context.Context, dir *os.Root, source, target string, local bool) error {
	info, err := dir.Lstat(source)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	copyEntry := func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		dest := filepath.Join(target, rel)
		if entry.IsDir() {
			return os.MkdirAll(dest, 0700)
		}
		if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
			return err
		}
		if local && entry.Type()&os.ModeSymlink != 0 {
			link, err := dir.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(link, dest)
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("unexpected special file in restore source: %s", filepath.Join(dir.Name(), path))
		}
		out, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		return writeRestoreFile(ctx, path, out, dir)
	}
	if !info.IsDir() {
		return copyEntry(source, fs.FileInfoToDirEntry(info), nil)
	}
	return fs.WalkDir(dir.FS(), source, copyEntry)
}

func preserveRestoreCredentials(ctx context.Context, root, next string, restored profileRegistry, result *restoreResult) error {
	live, err := readRestoreRegistry(root)
	if err != nil {
		return err
	}
	clients := map[string]profileClientHome{}
	for _, p := range live.Profiles {
		if p.Kind == profileIsolated {
			for _, c := range p.Clients {
				clients[restoreClientKey(p.ID, c.ID)] = c
			}
		}
	}
	type credentialDirectory struct{ name, identity string }
	for _, p := range restored.Profiles {
		if p.Kind != profileIsolated {
			continue
		}
		for _, c := range p.Clients {
			current := clients[restoreClientKey(p.ID, c.ID)]
			if current.Client != c.Client {
				continue
			}
			var dirs []credentialDirectory
			switch c.Client {
			case "codex":
				dirs = []credentialDirectory{{"codex", current.HomeIdentity}, {"sqlite", current.SQLiteIdentity}}
			case claudeClient:
				dirs = []credentialDirectory{{"claude", current.HomeIdentity}}
			}
			for _, dir := range dirs {
				rel := filepath.Join("profiles", p.ID, dir.name)
				source := filepath.Join(root, rel)
				verified, err := preserveProfileCredentials(ctx, source, filepath.Join(next, rel), dir.identity, dir.name == "codex")
				if err != nil {
					return err
				}
				if !verified {
					result.Warnings = append(result.Warnings, fmt.Sprintf("Skipped preserving credentials from %s: live Profile directory identity could not be verified", source))
				}
			}
		}
	}
	layout := managedLayoutFor(filepath.Join(root, "magpie"))
	for _, rel := range restoreMagpiePaths {
		source := filepath.Join(root, rel)
		if err := restoreCheckPath(filepath.Dir(source)); err != nil {
			return err
		}
		if err := copyRestoreTree(ctx, source, filepath.Join(next, rel), true); err != nil {
			return err
		}
	}
	var record managedRecord
	if err := readRestoreJSON(layout.Record, &record); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	return writeManagedRecord(managedLayoutFor(filepath.Join(next, "magpie")), managedRecord{
		Address: record.Address, WebAddress: record.WebAddress, ConfigDir: layout.DataDir, CodexCallerOnly: record.CodexCallerOnly,
	})
}

func preserveProfileCredentials(ctx context.Context, source, target, identity string, codex bool) (bool, error) {
	verified, stat, info, err := openVerifiedDirectory(source, false)
	if os.IsNotExist(err) {
		return true, nil
	}
	if err != nil {
		return false, nil
	}
	defer verified.Close()
	observed, err := directoryIdentityFromFD(int(verified.Fd()), stat)
	if err != nil || !directoryIdentityMatches(identity, observed) {
		return false, nil
	}
	dir, err := os.OpenRoot(source)
	if err != nil {
		return false, nil
	}
	defer dir.Close()
	current, err := dir.Stat(".")
	if err != nil || !os.SameFile(info, current) {
		return false, nil
	}
	return true, fs.WalkDir(dir.FS(), ".", func(rel string, entry fs.DirEntry, err error) error {
		if err != nil || rel == "." {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if omitBackupTreeEntry(entry.Name(), true, true) {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !backupCredentialName(entry.Name()) && !(codex && strings.EqualFold(rel, "accounts")) {
			return nil
		}
		dest := filepath.Join(target, rel)
		if err := os.RemoveAll(dest); err != nil {
			return err
		}
		if err := copyRestoreRootTree(ctx, dir, rel, dest, true); err != nil {
			return err
		}
		if entry.IsDir() {
			return filepath.SkipDir
		}
		return nil
	})
}

type restoreContextReader struct {
	context.Context
	io.Reader
}

func (r restoreContextReader) Read(buf []byte) (int, error) {
	if err := r.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(buf)
}

func writeRestoreFile(ctx context.Context, path string, out *os.File, root *os.Root) (err error) {
	defer func() { err = errors.Join(err, out.Close()) }()
	// Refuse unexpected links or special files even if the entry changed
	// between the walk and open.
	const flags = os.O_RDONLY | syscall.O_NOFOLLOW | syscall.O_NONBLOCK
	var in *os.File
	var before os.FileInfo
	if root == nil {
		in, err = os.OpenFile(path, flags, 0)
	} else {
		// Root confines link resolution but can follow the final component.
		before, err = root.Lstat(path)
		if err != nil {
			return err
		}
		if !before.Mode().IsRegular() {
			return errors.New("snapshot payload must be a regular file")
		}
		in, err = root.OpenFile(path, flags, 0)
	}
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || before != nil && !os.SameFile(before, info) {
		return errors.New("snapshot payload must be a regular file")
	}
	if _, err := io.Copy(out, restoreContextReader{ctx, in}); err != nil {
		return err
	}
	return out.Sync()
}

type restoreRebind struct {
	manifest backupManifest
	registry profileRegistry
	sessions []session
	extras   map[string]map[string]json.RawMessage
	existing map[string]restoredClientPath
}

type restoredClientPath struct {
	home, sqlite string
	sourceHome   string
}

func readRestoreRebind(next string, m backupManifest) (restoreRebind, error) {
	r := restoreRebind{manifest: m, sessions: []session{}, existing: map[string]restoredClientPath{}}
	var err error
	r.registry, err = readRestoreRegistry(next)
	if err != nil {
		return r, err
	}
	if r.registry.WorkspaceID != m.SourceWorkspaceID || r.registry.Profiles == nil {
		return r, ErrProfileIdentity
	}
	profiles := map[string]bool{}
	for _, p := range r.registry.Profiles {
		if !validID(p.ID) || p.WorkspaceID != r.registry.WorkspaceID || profiles[p.ID] ||
			(p.Kind != profileIsolated && p.Kind != profileExisting) {
			return r, ErrProfileIdentity
		}
		profiles[p.ID] = true
		clients := map[string]bool{}
		for _, c := range p.Clients {
			if !validID(c.ID) || clients[c.ID] || !cleanRestorePath(c.Home) || c.Home == "/" ||
				(c.SQLite != "" && (!cleanRestorePath(c.SQLite) || c.SQLite == "/")) ||
				(c.Runtime != "" && (!cleanRestorePath(c.Runtime) || c.Runtime == "/")) {
				return r, ErrProfileIdentity
			}
			clients[c.ID] = true
		}
	}
	if r.registry.SelectedID != "" && !profiles[r.registry.SelectedID] {
		return r, ErrProfileIdentity
	}
	path := filepath.Join(next, "sessions.json")
	data, err := os.ReadFile(path)
	if err == nil {
		if err := json.Unmarshal(data, &r.sessions); err != nil || r.sessions == nil {
			return r, errors.New("invalid sessions.json in snapshot")
		}
		r.extras = extractUnknownSessionFields(data, r.sessions)
	} else if !os.IsNotExist(err) {
		return r, err
	}
	if len(r.sessions) != m.SessionsCount {
		return r, errors.New("session count differs from the snapshot manifest")
	}
	return r, nil
}

func restoreClientKey(profileID, environmentID string) string {
	return profileID + "/" + environmentID
}

func (r *restoreRebind) write(root, next string, opts restoreOptions, result *restoreResult, projects workspaceProjectBindings, now time.Time) error {
	r.registry.WorkspaceID = result.TargetWorkspaceID
	clients := map[string]profileClientHome{}
	isolated := map[string]bool{}
	incomplete := map[string]bool{}
	for _, c := range r.manifest.ExistingClients {
		incomplete[restoreClientKey(c.ProfileID, c.EnvironmentID)] = c.Incomplete
	}
	for i := range r.registry.Profiles {
		p := &r.registry.Profiles[i]
		p.WorkspaceID = result.TargetWorkspaceID
		isolated[p.ID] = p.Kind == profileIsolated
		for j := range p.Clients {
			c := &p.Clients[j]
			key := restoreClientKey(p.ID, c.ID)
			if p.Kind == profileIsolated {
				if err := rebindIsolatedClient(root, next, p.ID, c, result); err != nil {
					return err
				}
				if result.Mode != restoreRollback && !restoredProfileCredentialsPresent(next, p.ID, *c) {
					result.ManualSteps = append(result.ManualSteps, fmt.Sprintf("No file-backed credentials were restored for %s Profile %s; review the environment or sign in before resuming.", c.Client, p.ID))
				}
			} else {
				path, restored := r.existing[key]
				if restored {
					oldHome := c.Home
					c.Home, c.SQLite = path.home, path.sqlite
					if err := refreshExistingClient(c); err != nil {
						return fmt.Errorf("verify restored Profile %s: %w", p.ID, err)
					}
					if c.Client == "codex" && c.SQLite != "" && oldHome != "" && oldHome != c.Home {
						rebindCodexSQLiteRolloutPaths(root, c.SQLite, oldHome, c.Home, result)
					}
				} else if result.Mode == restoreCrossHost || result.Mode == restoreReplace || incomplete[key] || !restoredClientVerified(*c, false) {
					c.HomeIdentity, c.SQLiteIdentity, c.RuntimeIdentity = "", "", ""
					result.ManualSteps = append(result.ManualSteps, fmt.Sprintf("Review existing %s environment for Profile %s before launch.", c.Client, p.ID))
				}
			}
			clients[key] = *c
		}
	}
	configDir, err := rebindManagedMagpie(root, next, r.manifest, result)
	if err != nil {
		return err
	}
	mappings := restoreSessionMappings(result.Projects, opts.MapDirs)
	sourceProjects := r.manifest.ProjectBindings.rootsByID()
	targetProjects := projects.rootsByID()
	seen := map[string]bool{}
	for i := range r.sessions {
		s := &r.sessions[i]
		if !validID(s.ID) || seen[s.ID] {
			return errors.New("snapshot has an invalid or duplicate session ID")
		}
		seen[s.ID] = true
		if s.ProjectID != "" {
			parent := sourceProjects[s.ProjectID]
			if parent == "" || !restoreContains(parent, s.WorkingDirectory) {
				return fmt.Errorf("snapshot session %s has an invalid project binding", s.ID)
			}
		}
		var c profileClientHome
		var private bool
		if s.Profile != nil {
			if s.Profile.WorkspaceID != r.manifest.SourceWorkspaceID {
				return fmt.Errorf("session %s belongs to a different workspace", s.ID)
			}
			s.Profile.WorkspaceID = result.TargetWorkspaceID
			c = clients[restoreClientKey(s.Profile.ProfileID, s.Profile.EnvironmentID)]
			private = isolated[s.Profile.ProfileID]
		}
		oldDirectory := s.WorkingDirectory
		if err := rebindRestoredSession(s, c, private, configDir, mappings, now, result); err != nil {
			return fmt.Errorf("rebind session %s: %w", s.ID, err)
		}
		if s.CLI == claudeClient && s.ClaudeEnvironment != nil && oldDirectory != s.WorkingDirectory {
			var historyHome string
			if c.Client == claudeClient && c.HomeIdentity != "" {
				if private {
					historyHome = filepath.Join(next, "profiles", s.Profile.ProfileID, "claude")
				} else {
					historyHome = r.existing[restoreClientKey(s.Profile.ProfileID, s.Profile.EnvironmentID)].sourceHome
				}
			}
			if err := restoreClaudeTranscriptProject(s, oldDirectory, historyHome); err != nil {
				result.ManualSteps = append(result.ManualSteps, fmt.Sprintf("Claude session %s moved to %s. Review the original transcript before resuming: %v", s.ID, s.WorkingDirectory, err))
			}
		}
		if s.ProjectID != "" {
			parent := targetProjects[s.ProjectID]
			if parent == "" || !restoreContains(parent, s.WorkingDirectory) {
				return fmt.Errorf("restored session %s is outside its mapped project", s.ID)
			}
		}
	}
	result.ReboundProfiles, result.RestoredSessions = len(r.registry.Profiles), len(r.sessions)
	if err := writeRestoreJSON(filepath.Join(next, "profiles.json"), r.registry); err != nil {
		return err
	}
	return writeRestoreSessions(filepath.Join(next, "sessions.json"), r.sessions, r.extras)
}

func writeRestoreSessions(path string, sessions []session, extras map[string]map[string]json.RawMessage) error {
	data, err := marshalSessionsPreservingUnknown(sessions, extras)
	if err != nil {
		return err
	}
	return writeStateFile(path, append(data, '\n'))
}

func rebindArchivedProfiles(root, next string, registry profileRegistry, result *restoreResult) error {
	path := filepath.Join(next, "sessions.json")
	var rows workspaceSessionRows
	set, err := readSessionSet(next)
	if err == nil {
		rows, err = exportLiveSessions(root, set)
		if err != nil {
			return err
		}
	} else if os.IsNotExist(err) {
		rows, err = (backupStager{ctx: context.Background(), root: next}).captureSessionRows()
		if err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	sessions := rows.records
	result.ReboundProfiles, result.RestoredSessions = len(registry.Profiles), len(sessions)
	type clientRebind struct{ before, after profileClientHome }
	clients := map[string]clientRebind{}
	for _, profile := range registry.Profiles {
		if profile.Kind != profileIsolated {
			continue
		}
		if !validID(profile.ID) || profile.WorkspaceID != registry.WorkspaceID {
			return ErrProfileIdentity
		}
		for i := range profile.Clients {
			client := &profile.Clients[i]
			before := *client
			if err := rebindIsolatedClient(root, next, profile.ID, client, result); err != nil {
				return err
			}
			clients[restoreClientKey(profile.ID, client.ID)] = clientRebind{before, *client}
		}
	}
	if len(clients) == 0 {
		if set != "" {
			return rows.install(root, next)
		}
		return nil
	}
	if err := writeRestoreJSON(filepath.Join(next, "profiles.json"), registry); err != nil {
		return err
	}
	changed := false
	for i := range sessions {
		s := &sessions[i]
		if s.Profile == nil || s.Profile.WorkspaceID != registry.WorkspaceID {
			continue
		}
		client := clients[restoreClientKey(s.Profile.ProfileID, s.Profile.EnvironmentID)]
		if s.Profile.Client != client.after.Client {
			continue
		}
		switch {
		case s.CLI == "codex" && client.after.Client == "codex":
			changed = changed || s.CodexHome != client.after.Home
			s.CodexHome = client.after.Home
		case s.ClaudeEnvironment != nil && client.after.Client == claudeClient:
			e := s.ClaudeEnvironment
			if e.ConfigDir == client.before.Home && e.ConfigIdentity == client.before.HomeIdentity && e.ConfigIdentity != "" {
				e.ConfigDir, e.ConfigIdentity = client.after.Home, client.after.HomeIdentity
				changed = true
			}
		}
	}
	if set != "" {
		return rows.install(root, next)
	}
	if !changed {
		return nil
	}
	return writeRestoreSessions(path, sessions, rows.extras)
}

func restoredProfileCredentialsPresent(next, profileID string, client profileClientHome) bool {
	root := filepath.Join(next, "profiles", profileID, clientNameSubdir(client.Client))
	switch client.Client {
	case "codex":
		for _, path := range []string{filepath.Join(root, "auth.json"), filepath.Join(root, "accounts")} {
			if _, err := os.Lstat(path); err == nil {
				return true
			}
		}
	case claudeClient:
		entries, err := os.ReadDir(root)
		if err == nil {
			for _, entry := range entries {
				if strings.HasPrefix(strings.ToLower(entry.Name()), ".credentials") {
					return true
				}
			}
		}
	}
	return false
}

func clientNameSubdir(client string) string {
	if client == "codex" || client == claudeClient {
		return client
	}
	return ""
}

func rebindIsolatedClient(root, next, profileID string, c *profileClientHome, result *restoreResult) error {
	oldHome := c.Home
	var subhome, sqlite, run string
	switch c.Client {
	case "codex":
		subhome, sqlite, run = "codex", "sqlite", "runtime"
	case claudeClient:
		subhome, run = "claude", "claude-runtime"
	default:
		return fmt.Errorf("unsupported isolated client in Profile %s", profileID)
	}
	base := filepath.Join("profiles", profileID)
	// Never publish runtime content supplied by the snapshot.
	if err := os.RemoveAll(filepath.Join(next, base, run)); err != nil {
		return err
	}
	for _, item := range []struct {
		name           string
		path, identity *string
	}{{subhome, &c.Home, &c.HomeIdentity}, {sqlite, &c.SQLite, &c.SQLiteIdentity}, {run, &c.Runtime, &c.RuntimeIdentity}} {
		if item.name == "" {
			*item.path, *item.identity = "", ""
			continue
		}
		dir := filepath.Join(next, base, item.name)
		if item.name == run {
			if err := os.Mkdir(dir, 0700); err != nil {
				return err
			}
		}
		// A same-volume rename preserves the identity obtained in next.
		id, err := profileDirectory(dir, true)
		if err != nil {
			return fmt.Errorf("verify restored Profile %s %s directory: %w", profileID, item.name, err)
		}
		*item.path, *item.identity = filepath.Join(root, base, item.name), id
	}
	if c.Client == "codex" {
		if oldHome != "" && oldHome != c.Home {
			rebindCodexSQLiteRolloutPaths(root, filepath.Join(next, base, sqlite), oldHome, c.Home, result)
		}
		checkRestoredCodexPaths(filepath.Join(next, base, subhome, "config.toml"), *c, profileID, result)
	}
	return nil
}

// rebindCodexSQLiteRolloutPaths updates Codex's SQLite threads.rollout_path index
// when CODEX_HOME relocates to a new path on cross-host restore so `codex resume <UUID>`
// locates the restored rollout JSONL files under the rebound Profile root.
func rebindCodexSQLiteRolloutPaths(bridgeRoot, sqliteDir, oldCodexHome, newCodexHome string, result *restoreResult) {
	oldClean := filepath.Clean(oldCodexHome)
	newClean := filepath.Clean(newCodexHome)
	if oldClean == "" || newClean == "" || oldClean == newClean {
		return
	}
	entries, err := os.ReadDir(sqliteDir)
	if err != nil {
		return
	}
	var dbPaths []string
	for _, entry := range entries {
		if !entry.Type().IsRegular() {
			continue
		}
		full := filepath.Join(sqliteDir, entry.Name())
		switch strings.ToLower(filepath.Ext(entry.Name())) {
		case ".sqlite", ".sqlite3", ".db":
			dbPaths = append(dbPaths, full)
			continue
		}
		if f, err := os.Open(full); err == nil {
			var hdr [16]byte
			n, _ := f.Read(hdr[:])
			_ = f.Close()
			if n == 16 && string(hdr[:]) == "SQLite format 3\x00" {
				dbPaths = append(dbPaths, full)
			}
		}
	}
	if len(dbPaths) == 0 {
		return
	}
	tool := backupTool(bridgeRoot, "sqlite3", false)
	if !tool.Available {
		result.Warnings = append(result.Warnings, fmt.Sprintf("sqlite3 is unavailable to update Codex rollout paths in %s; install sqlite3 if Codex resume reports missing rollouts.", sqliteDir))
		return
	}
	oldPrefix := strings.TrimRight(oldClean, "/") + "/"
	newPrefix := strings.TrimRight(newClean, "/") + "/"
	oldRunes := utf8.RuneCountInString(oldPrefix)
	escOld := strings.ReplaceAll(oldPrefix, "'", "''")
	escNew := strings.ReplaceAll(newPrefix, "'", "''")
	for _, dbPath := range dbPaths {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		checkCmd := exec.CommandContext(ctx, tool.Path, dbPath, "SELECT 1 FROM pragma_table_info('threads') WHERE name='rollout_path' LIMIT 1;")
		out, checkErr := checkCmd.Output()
		cancel()
		if checkErr != nil || strings.TrimSpace(string(out)) != "1" {
			continue
		}
		sqlStmt := fmt.Sprintf(
			"PRAGMA busy_timeout=5000; UPDATE threads SET rollout_path = '%s' || substr(rollout_path, %d) WHERE substr(rollout_path, 1, %d) = '%s';",
			escNew, oldRunes+1, oldRunes, escOld,
		)
		ctxUpd, cancelUpd := context.WithTimeout(context.Background(), 15*time.Second)
		updCmd := exec.CommandContext(ctxUpd, tool.Path, dbPath, sqlStmt)
		if updOut, updErr := updCmd.CombinedOutput(); updErr != nil {
			result.Warnings = append(result.Warnings, fmt.Sprintf("Could not update Codex SQLite rollout paths in %s: %s", filepath.Base(dbPath), strings.TrimSpace(string(updOut))))
		}
		cancelUpd()
	}
}

func checkRestoredCodexPaths(path string, c profileClientHome, profileID string, result *restoreResult) {
	var cfg struct {
		SQLite string `toml:"sqlite_home"`
		Log    string `toml:"log_dir"`
	}
	f, err := openPrivateRegularReadOnly(path, 1<<20)
	if os.IsNotExist(err) {
		return
	}
	if err == nil {
		_, err = toml.NewDecoder(f).Decode(&cfg)
		_ = f.Close()
	}
	if err != nil {
		result.Warnings = append(result.Warnings, fmt.Sprintf("Could not inspect Codex config.toml for Profile %s.", profileID))
		return
	}
	if cfg.SQLite != "" && cfg.SQLite != c.SQLite {
		result.Warnings = append(result.Warnings, fmt.Sprintf("Review sqlite_home in restored Codex Profile %s.", profileID))
	}
	if cfg.Log != "" && cfg.Log != filepath.Join(c.Home, "log") {
		result.Warnings = append(result.Warnings, fmt.Sprintf("Review log_dir in restored Codex Profile %s.", profileID))
	}
}

func refreshExistingClient(c *profileClientHome) error {
	var err error
	if c.HomeIdentity, err = profileDirectory(c.Home, false); err != nil {
		return err
	}
	c.SQLiteIdentity = ""
	if c.SQLite != "" {
		c.SQLiteIdentity, err = profileDirectory(c.SQLite, false)
		if err != nil {
			return err
		}
	}
	// A remembered external runtime was never part of the payload.
	c.Runtime, c.RuntimeIdentity = "", ""
	return nil
}

func rebindManagedMagpie(root, next string, m backupManifest, result *restoreResult) (string, error) {
	if m.ManagedMagpie == nil {
		return "", nil
	}
	if !m.IncludeCredentials {
		if result.Mode == restoreRollback || result.Mode == restoreReplace {
			staged := managedLayoutFor(filepath.Join(next, "magpie"))
			if _, err := os.Lstat(staged.Record); err == nil {
				return managedLayoutFor(filepath.Join(root, "magpie")).DataDir, nil
			} else if !os.IsNotExist(err) {
				return "", err
			}
		}
		result.ManualSteps = append(result.ManualSteps, "Configure and start managed Magpie before resuming its sessions. This snapshot excluded gateway credentials.")
		return "", nil
	}
	managed := m.ManagedMagpie
	if _, err := parseGatewayAddress(managed.Address); err != nil {
		return "", fmt.Errorf("invalid managed Magpie address in snapshot: %w", err)
	}
	if managed.WebAddress != "" {
		if _, err := parseGatewayAddress(managed.WebAddress); err != nil {
			return "", fmt.Errorf("invalid managed Magpie web address in snapshot: %w", err)
		}
	}
	layout := managedLayoutFor(filepath.Join(root, "magpie"))
	staged := managedLayoutFor(filepath.Join(next, "magpie"))
	if err := writeManagedRecord(staged, managedRecord{
		Address: managed.Address, WebAddress: managed.WebAddress, ConfigDir: layout.DataDir,
		CodexCallerOnly: managed.CodexCallerOnly,
	}); err != nil {
		return "", err
	}
	path := filepath.Join(next, "magpie.json")
	var registry magpieRegistry
	if err := readRestoreJSON(path, &registry); err != nil && !os.IsNotExist(err) {
		return "", err
	}
	for i := range registry.Instances {
		if registry.Instances[i].Kind == "managed" {
			registry.Instances[i].ConfigDir = layout.DataDir
		}
	}
	if registry.Instances != nil {
		if err := writeRestoreJSON(path, registry); err != nil {
			return "", err
		}
	}
	if !managed.DataIncluded {
		result.ManualSteps = append(result.ManualSteps, "Review managed Magpie configuration before resuming its sessions. The snapshot has no gateway data.")
	}
	return layout.DataDir, nil
}

func restoreSessionMappings(projects []restoreProjectPlan, explicit map[string]string) map[string]string {
	mappings := make(map[string]string, len(explicit)+len(projects))
	for _, project := range projects {
		mappings[project.SourcePath] = project.TargetPath
	}
	for old, newDir := range explicit {
		mappings[old] = newDir
	}
	return mappings
}

func restoreMappedDirectory(path string, mappings map[string]string) (string, error) {
	if !cleanRestorePath(path) {
		return "", fmt.Errorf("invalid recorded directory: %q", path)
	}
	next := restoreMappedPath(path, mappings)
	return next, restoreCheckPath(next)
}

func restoreMappedDirectories(paths []string, mappings map[string]string) ([]string, error) {
	var result []string
	seen := map[string]bool{}
	for _, path := range paths {
		next, err := restoreMappedDirectory(path, mappings)
		if err != nil {
			return nil, err
		}
		if !seen[next] {
			seen[next] = true
			result = append(result, next)
		}
	}
	return result, nil
}

func rebindRestoredSession(s *session, c profileClientHome, private bool, magpieConfig string, mappings map[string]string, now time.Time, result *restoreResult) error {
	old := s.WorkingDirectory
	var err error
	s.WorkingDirectory, err = restoreMappedDirectory(old, mappings)
	if err != nil {
		return err
	}
	seen := map[[2]string]bool{}
	candidates := s.Candidates[:0]
	for _, candidate := range s.Candidates {
		if candidate.Directory != "" {
			candidate.Directory, err = restoreMappedDirectory(candidate.Directory, mappings)
			if err != nil {
				return err
			}
		}
		key := [2]string{candidate.ID, candidate.Directory}
		if !seen[key] {
			seen[key] = true
			candidates = append(candidates, candidate)
		}
	}
	s.Candidates = candidates
	if s.CodexOptions != nil {
		s.CodexOptions.WritableDirs, err = restoreMappedDirectories(s.CodexOptions.WritableDirs, mappings)
		if err != nil {
			return err
		}
	}
	if s.AGYOptions != nil {
		s.AGYOptions.AdditionalDirs, err = restoreMappedDirectories(s.AGYOptions.AdditionalDirs, mappings)
		if err != nil {
			return err
		}
	}
	if s.CLI == "codex" && c.Client == "codex" && c.HomeIdentity != "" {
		s.CodexHome = c.Home
	}
	s.RunnerPID, s.ProcessGroup, s.CodexServerPID = 0, 0, 0
	s.HerdrSocket, s.HerdrAgentName, s.CodexServerSocket, s.CodexServerSocketID = "", "", "", ""
	s.StopRequested, s.Ended = false, nil
	if s.Started && (s.LastExitAt == nil || s.LastStartedAt != nil && s.LastExitAt.Before(*s.LastStartedAt)) {
		exit := now
		if s.LastStartedAt != nil && exit.Before(*s.LastStartedAt) {
			exit = *s.LastStartedAt
		}
		s.LastExitAt = &exit
	}
	if s.InstanceSnapshot != nil && s.InstanceSnapshot.Kind == "managed" && magpieConfig != "" {
		s.InstanceSnapshot.ConfigDir = magpieConfig
	}
	if s.ClaudeEnvironment != nil {
		s.ClaudeEnvironment.ConfigIdentity, s.ClaudeEnvironment.ProjectIdentity = "", ""
		if c.Client == claudeClient {
			s.ClaudeEnvironment.ConfigDir = c.Home
			projectID, projectErr := observedDirectoryIdentity(s.WorkingDirectory)
			if projectErr == nil && restoredClientVerified(c, private) {
				s.ClaudeEnvironment.ConfigIdentity, s.ClaudeEnvironment.ProjectIdentity = c.HomeIdentity, projectID
			}
		}
	}
	if s.AGYEnvironment != nil {
		s.AGYEnvironment.ProjectIdentity, s.AGYEnvironment.HistoryIdentity = "", ""
		if c.Client == agyClient && restoredClientVerified(c, false) {
			projectID, projectErr := observedDirectoryIdentity(s.WorkingDirectory)
			historyID, historyErr := profileDirectory(filepath.Join(c.Home, ".gemini", "antigravity-cli"), false)
			if projectErr == nil && historyErr == nil {
				s.AGYEnvironment.ProjectIdentity, s.AGYEnvironment.HistoryIdentity = projectID, historyID
			}
		}
	}
	s.Overrides = append(s.Overrides, sessionOverride{At: now, Reason: "restored Harbor snapshot " + result.ShortID})
	return nil
}

func restoreClaudeTranscriptProject(s *session, oldDirectory, historyHome string) error {
	if historyHome == "" || s.Conversation == nil || !validClientReference(claudeClient, s.Conversation.Reference) {
		return errors.New("the snapshot did not supply the original Profile transcript and Conversation ID")
	}
	id := s.Conversation.Reference.Value
	previous := s.claudeTranscriptPreviousProjects(oldDirectory, id)
	if err := checkClaudeTranscript(historyHome, oldDirectory, id, previous...); err != nil {
		return err
	}
	previous = slices.DeleteFunc(slices.Clone(previous), func(path string) bool { return path == s.WorkingDirectory })
	s.ClaudeTranscriptProject = &claudeTranscriptProject{ConversationID: id, Directory: s.WorkingDirectory, Previous: append(previous, oldDirectory)}
	return nil
}

func restoredClientVerified(c profileClientHome, staged bool) bool {
	if staged {
		return c.HomeIdentity != ""
	}
	for _, pair := range [][2]string{{c.Home, c.HomeIdentity}, {c.SQLite, c.SQLiteIdentity}, {c.Runtime, c.RuntimeIdentity}} {
		if pair[0] == "" && pair[1] == "" {
			continue
		}
		current, err := profileDirectory(pair[0], false)
		if err != nil || !directoryIdentityMatches(pair[1], current) {
			return false
		}
	}
	return c.HomeIdentity != ""
}

func refreshReboundProjectIdentities(next string) error {
	path := filepath.Join(next, "sessions.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var sessions []session
	if err := json.Unmarshal(data, &sessions); err != nil {
		return err
	}
	extras := extractUnknownSessionFields(data, sessions)
	registry, err := readRestoreRegistry(next)
	if err != nil {
		return err
	}
	clients := map[string]profileClientHome{}
	isolated := map[string]bool{}
	for _, profile := range registry.Profiles {
		isolated[profile.ID] = profile.Kind == profileIsolated
		for _, client := range profile.Clients {
			clients[restoreClientKey(profile.ID, client.ID)] = client
		}
	}
	for i := range sessions {
		session := &sessions[i]
		if session.Profile == nil || !isolated[session.Profile.ProfileID] {
			continue
		}
		client := clients[restoreClientKey(session.Profile.ProfileID, session.Profile.EnvironmentID)]
		projectID, err := observedDirectoryIdentity(session.WorkingDirectory)
		if err != nil {
			continue
		}
		switch {
		case session.ClaudeEnvironment != nil && client.Client == claudeClient:
			session.ClaudeEnvironment.ConfigDir = client.Home
			session.ClaudeEnvironment.ConfigIdentity = client.HomeIdentity
			session.ClaudeEnvironment.ProjectIdentity = projectID
		case session.AGYEnvironment != nil && client.Client == agyClient:
			historyID, err := profileDirectory(filepath.Join(client.Home, ".gemini", "antigravity-cli"), false)
			if err == nil {
				session.AGYEnvironment.ProjectIdentity = projectID
				session.AGYEnvironment.HistoryIdentity = historyID
			}
		}
	}
	return writeRestoreSessions(path, sessions, extras)
}

func (r restoreRebind) installHooks(ctx context.Context, root string, result *restoreResult) {
	env, err := userEnvironment()
	if err != nil {
		result.Warnings = append(result.Warnings, "Could not resolve the environment for Herdr hook installation.")
		return
	}
	program := herdrCommand(env)
	if remote, err := readRemoteWorkspace(root); err == nil {
		program = exec.Command(remote.Herdr)
	}
	if program.Err != nil {
		return
	}
	versionCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	version := exec.CommandContext(versionCtx, program.Path, "--version")
	version.Env = env
	out, err := version.Output()
	cancel()
	if err != nil || strings.TrimSpace(string(out)) != "herdr 0.9.5" {
		return
	}
	for _, p := range r.registry.Profiles {
		if p.Kind != profileIsolated {
			continue
		}
		for _, c := range p.Clients {
			if err := installRestoredClientHooks(ctx, program.Path, root, env, c); err != nil {
				result.Warnings = append(result.Warnings, fmt.Sprintf("Could not refresh Herdr %s hooks for Profile %s: %v", c.Client, p.ID, err))
			}
		}
	}
}

func installRestoredClientHooks(ctx context.Context, program, root string, env []string, c profileClientHome) error {
	updates := map[string]*string{"TMPDIR": &c.Runtime, "XDG_RUNTIME_DIR": &c.Runtime}
	for _, pair := range env {
		key, _, _ := strings.Cut(pair, "=")
		if strings.HasPrefix(key, "CODEX_") || strings.HasPrefix(key, "OPENAI_") ||
			strings.HasPrefix(key, "CHATGPT_") || isolatedClaudeVariable(key) {
			updates[key] = nil
		}
	}
	if c.Client == "codex" {
		enabled, err := codexHooksEnabled(c.Home)
		if err != nil || enabled != nil && !*enabled {
			return err
		}
		updates["CODEX_HOME"], updates["CODEX_SQLITE_HOME"] = &c.Home, &c.SQLite
	} else {
		for _, path := range claudeSettingsPaths("", c.Home) {
			var settings struct{ DisableAllHooks bool }
			if err := readClaudeSettings(path, &settings); err != nil {
				return err
			}
			if settings.DisableAllHooks {
				return nil
			}
		}
		updates["CLAUDE_CONFIG_DIR"] = &c.Home
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, "integration", "install", c.Client)
	cmd.Dir, cmd.Env = root, replaceEnvironment(env, updates)
	return cmd.Run()
}

type restoreOverlayEntry struct {
	rel, source, link string
	mode              os.FileMode
}

type restoreOverlay struct {
	target        string
	entries       []restoreOverlayEntry
	allowNonempty bool
	beforeBackup  map[string]os.FileInfo
}

func (o *restoreOverlay) captureDestinationFiles(ctx context.Context) error {
	o.beforeBackup = make(map[string]os.FileInfo)
	for _, item := range o.entries {
		if item.mode.IsDir() {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		path := filepath.Join(o.target, item.rel)
		if err := restoreCheckPath(filepath.Dir(path)); err != nil {
			return err
		}
		info, err := os.Lstat(path)
		if err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("inspect project destination before pre-rollback backup: %w", err)
		}
		o.beforeBackup[item.rel] = info
	}
	return nil
}

func sameRestoreFile(before, current os.FileInfo) bool {
	if before == nil || current == nil {
		return before == nil && current == nil
	}
	return os.SameFile(before, current) && before.Size() == current.Size() && before.ModTime().Equal(current.ModTime())
}

func newRestoreOverlay(source, target string, emptyDirs []string, allowLinks, allowNonempty bool) (restoreOverlay, int, error) {
	overlay := restoreOverlay{target: target, allowNonempty: allowNonempty}
	if err := restoreCheckPath(source); err != nil {
		return overlay, 0, err
	}
	items := map[string]restoreOverlayEntry{}
	files := 0
	if _, err := os.Lstat(source); err == nil {
		err = filepath.WalkDir(source, func(path string, d fs.DirEntry, err error) error {
			if err != nil || path == source {
				return err
			}
			rel, err := filepath.Rel(source, path)
			if err != nil || !filepath.IsLocal(rel) {
				return errors.New("invalid snapshot directory entry")
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			item := restoreOverlayEntry{rel: rel, source: path, mode: info.Mode()}
			switch {
			case d.IsDir():
			case info.Mode().IsRegular():
				files++
			case allowLinks && info.Mode()&os.ModeSymlink != 0:
				link, err := os.Readlink(path)
				if err != nil || link == "" || filepath.IsAbs(link) ||
					!filepath.IsLocal(filepath.Join(filepath.Dir(rel), link)) {
					return fmt.Errorf("snapshot contains an escaping link: %s", rel)
				}
				item.link = link
				files++
			default:
				return fmt.Errorf("snapshot contains an unsupported entry: %s", rel)
			}
			items[rel] = item
			return nil
		})
		if err != nil {
			return overlay, 0, err
		}
	} else if !os.IsNotExist(err) {
		return overlay, 0, err
	}
	for _, rel := range emptyDirs {
		if rel == "." || !filepath.IsLocal(rel) || filepath.Clean(rel) != rel {
			return overlay, 0, fmt.Errorf("invalid empty directory in project manifest: %q", rel)
		}
		for rel != "." {
			if old, ok := items[rel]; ok {
				if !old.mode.IsDir() {
					return overlay, 0, fmt.Errorf("project directory conflicts with snapshot file: %s", rel)
				}
				break
			}
			items[rel] = restoreOverlayEntry{rel: rel, mode: os.ModeDir | 0700}
			rel = filepath.Dir(rel)
		}
	}
	for _, item := range items {
		overlay.entries = append(overlay.entries, item)
	}
	sort.Slice(overlay.entries, func(i, j int) bool { return overlay.entries[i].rel < overlay.entries[j].rel })
	return overlay, files, overlay.preflight()
}

func (o restoreOverlay) preflight() error {
	if err := restoreCheckPath(o.target); err != nil {
		return err
	}
	nonempty, err := restoreNonemptyDirectory(o.target)
	if err != nil {
		return err
	}
	if nonempty && !o.allowNonempty {
		return fmt.Errorf("restore destination %s became non-empty or requires overwrite confirmation", o.target)
	}
	spellings := map[string]string{}
	for _, item := range o.entries {
		if runtime.GOOS == "darwin" {
			folded := strings.ToLower(item.rel)
			if spelling, exists := spellings[folded]; exists && spelling != item.rel {
				return fmt.Errorf("snapshot paths %s and %s conflict on the destination", spelling, item.rel)
			}
			spellings[folded] = item.rel
		}
		path := filepath.Join(o.target, item.rel)
		if err := restoreCheckPath(filepath.Dir(path)); err != nil {
			return err
		}
		info, err := os.Lstat(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if item.mode.IsDir() != info.IsDir() || !info.IsDir() && !info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0 {
			return fmt.Errorf("restore entry conflicts with %s", path)
		}
	}
	return nil
}

func planRestoreOverlays(extract, payload, home string, opts restoreOptions, local backupConfig, result *restoreResult, r *restoreRebind) ([]restoreOverlay, error) {
	var overlays []restoreOverlay
	projects := filepath.Join(filepath.Dir(payload), "projects")
	_, statErr := os.Lstat(projects)
	if statErr != nil && !os.IsNotExist(statErr) {
		return nil, statErr
	}
	for i, project := range result.Manifest.Projects {
		plan := result.Projects[i]
		if !plan.WillWrite {
			continue
		}
		source := restoreExtractedPath(extract, project.OriginalPath)
		if statErr == nil {
			if !filepath.IsLocal(project.ID) || project.ID == "." || filepath.Base(project.ID) != project.ID {
				return nil, errors.New("invalid staged project ID")
			}
			source = filepath.Join(projects, project.ID)
		}
		overwrite := opts.OverwriteProjects && opts.Confirmed && (!opts.RequireCrossHost || plan.ExistingNonEmpty)
		o, count, err := newRestoreOverlay(source, plan.TargetPath, project.EmptyDirs, true, overwrite)
		if err != nil {
			return nil, err
		}
		if count != project.FileCount {
			return nil, fmt.Errorf("extracted project %s has %d files; manifest records %d", project.OriginalPath, count, project.FileCount)
		}
		overlays = append(overlays, o)
		if project.LinkedGitWorktree {
			result.ManualSteps = append(result.ManualSteps, fmt.Sprintf("Reconnect the linked Git worktree at %s to its original repository.", plan.TargetPath))
		}
	}
	if opts.HarborOnly || opts.ReplaceCurrentWorkspace {
		return overlays, nil
	}
	protected := restoreStoragePaths(result.TargetBridgeHome, local, opts)
	for _, o := range overlays {
		protected = append(protected, o.target)
	}
	allow := opts.OverwriteShared && opts.Confirmed
	shared := func(source, target string) (restoreOverlay, bool, error) {
		if target == "/" || target == home {
			return restoreOverlay{}, false, fmt.Errorf("refuse broad shared restore destination: %s", target)
		}
		if err := restoreCheckOverlap(target, protected); err != nil {
			return restoreOverlay{}, false, err
		}
		if err := restoreCheckPath(source); err != nil {
			return restoreOverlay{}, false, err
		}
		if _, err := os.Lstat(source); err != nil {
			return restoreOverlay{}, false, err
		}
		if err := restoreCheckPath(target); err != nil {
			return restoreOverlay{}, false, err
		}
		nonempty, err := restoreNonemptyDirectory(target)
		if err != nil {
			return restoreOverlay{}, false, err
		}
		if nonempty && !allow {
			result.ManualSteps = append(result.ManualSteps, fmt.Sprintf("Review shared directory %s. Use --overwrite-shared --yes to merge its snapshot files.", target))
			return restoreOverlay{}, false, nil
		}
		o, _, err := newRestoreOverlay(source, target, nil, false, allow)
		return o, err == nil, err
	}
	if result.Manifest.SharedSkillsIncluded {
		if !cleanRestorePath(home) || home == "/" {
			return nil, errors.New("restore shared skills requires a clean absolute HOME")
		}
		o, ok, err := shared(filepath.Join(payload, "shared", "skills"), filepath.Join(home, ".agents", "skills"))
		if err != nil {
			return nil, err
		}
		if ok {
			overlays = append(overlays, o)
			protected = append(protected, o.target)
		}
	}
	for _, entry := range result.Manifest.ExistingClients {
		sourceRel := filepath.Join("shared", "existing", entry.ProfileID, entry.EnvironmentID)
		if !result.Manifest.IncludeExistingClients || !validID(entry.ProfileID) || !validID(entry.EnvironmentID) ||
			entry.StageRelPath != sourceRel {
			return nil, errors.New("invalid existing client manifest entry")
		}
		var match *profileClientHome
		for _, p := range r.registry.Profiles {
			if p.ID == entry.ProfileID && p.Kind == profileExisting {
				for i := range p.Clients {
					c := &p.Clients[i]
					if c.ID == entry.EnvironmentID && c.Client == entry.Client && c.Home == entry.OriginalHome && c.SQLite == entry.OriginalSQL {
						match = c
					}
				}
			}
		}
		if match == nil {
			return nil, errors.New("existing client manifest does not match the Profile registry")
		}
		if entry.Incomplete {
			continue
		}
		key := restoreClientKey(entry.ProfileID, entry.EnvironmentID)
		dest := restoredClientPath{home: restoreMappedPath(match.Home, opts.MapDirs), sourceHome: filepath.Join(payload, sourceRel, "home")}
		if match.SQLite != "" {
			dest.sqlite = restoreMappedPath(match.SQLite, opts.MapDirs)
		}
		dirs := [][2]string{{"home", dest.home}}
		if dest.sqlite != "" {
			dirs = append(dirs, [2]string{"sqlite", dest.sqlite})
		}
		if entry.Client == agyClient {
			dirs = nil
			for _, child := range []string{filepath.Join(".gemini", "antigravity-cli"), filepath.Join(".gemini", "config")} {
				dirs = append(dirs, [2]string{filepath.Join("home", child), filepath.Join(dest.home, child)})
			}
		}
		var clientOverlays []restoreOverlay
		complete := true
		for _, pair := range dirs {
			src := filepath.Join(payload, sourceRel, pair[0])
			o, ok, err := shared(src, pair[1])
			if os.IsNotExist(err) {
				// AGY configuration may be absent. The history tree still
				// needs to exist before authorizing the rebound client.
				complete = complete && entry.Client == agyClient && len(clientOverlays) > 0
				continue
			}
			if err != nil {
				return nil, err
			}
			complete = complete && ok
			if ok {
				clientOverlays = append(clientOverlays, o)
			}
		}
		if !complete || len(clientOverlays) == 0 {
			result.ManualSteps = append(result.ManualSteps, fmt.Sprintf("Existing %s environment for Profile %s was only partially available or approved.", entry.Client, entry.ProfileID))
			continue
		}
		var clientPaths []string
		for _, o := range clientOverlays {
			if err := restoreCheckOverlap(o.target, clientPaths); err != nil {
				// Codex commonly registers the same or nested directories
				// for its config and SQLite paths; both were included in home.
				if o.target == dest.sqlite && restoreContains(dest.home, dest.sqlite) &&
					restoreContains(match.Home, match.SQLite) &&
					sameRestoreClientSubpath(match.Home, match.SQLite, dest.home, dest.sqlite) {
					continue
				}
				return nil, err
			}
			clientPaths = append(clientPaths, o.target)
			overlays = append(overlays, o)
		}
		protected = append(protected, clientPaths...)
		r.existing[key] = dest
	}
	return overlays, nil
}

func sameRestoreClientSubpath(oldHome, oldSQLite, newHome, newSQLite string) bool {
	rel, err := filepath.Rel(oldHome, oldSQLite)
	return err == nil && filepath.Join(newHome, rel) == newSQLite
}

type restoreOverlayMove struct {
	rel, previous string
}

type restoreOverlayChange struct {
	root         *os.Root
	dir, journal string
	directories  []string
	files        []restoreOverlayMove
}

func (o restoreOverlay) apply(ctx context.Context, journal string) (change restoreOverlayChange, err error) {
	if err := ctx.Err(); err != nil {
		return change, err
	}
	if err := o.preflight(); err != nil {
		return change, err
	}
	change.dir = o.target
	if err := makeRestoreDirectories(o.target, &change.directories); err != nil {
		return change, err
	}
	change.root, err = os.OpenRoot(o.target)
	if err != nil {
		return change, err
	}
	for i, item := range o.entries {
		if err := ctx.Err(); err != nil {
			return change, err
		}
		if err := restoreCheckPath(filepath.Dir(filepath.Join(o.target, item.rel))); err != nil {
			return change, err
		}
		if item.mode.IsDir() {
			info, err := change.root.Lstat(item.rel)
			if os.IsNotExist(err) {
				if err := change.root.Mkdir(item.rel, 0700); err != nil {
					return change, err
				}
				change.files = append(change.files, restoreOverlayMove{rel: item.rel})
			} else if err != nil {
				return change, err
			} else if !info.IsDir() {
				return change, fmt.Errorf("restore directory changed: %s", item.rel)
			}
			continue
		}
		if change.journal == "" {
			if journal == "" {
				nonce, err := opaqueProfileID()
				if err != nil {
					return change, err
				}
				journal = ".harbor-restore-" + nonce
			}
			if err := change.root.Mkdir(journal, 0700); err != nil {
				return change, err
			}
			change.journal = journal
		}
		staged := filepath.Join(journal, "next")
		if item.link != "" {
			if err := change.root.Symlink(item.link, staged); err != nil {
				return change, err
			}
		} else {
			f, err := change.root.OpenFile(staged, os.O_CREATE|os.O_EXCL|os.O_WRONLY, item.mode.Perm())
			if err != nil {
				return change, err
			}
			if err := writeRestoreFile(ctx, item.source, f, nil); err != nil {
				return change, err
			}
		}
		if err := restoreCheckPath(filepath.Dir(filepath.Join(o.target, item.rel))); err != nil {
			return change, err
		}
		info, err := change.root.Lstat(item.rel)
		missing := os.IsNotExist(err)
		if err != nil && !missing {
			return change, err
		}
		if before, guarded := o.beforeBackup[item.rel]; guarded && !sameRestoreFile(before, info) {
			return change, fmt.Errorf("project destination changed since the pre-rollback backup started: %s", filepath.Join(o.target, item.rel))
		}
		move := restoreOverlayMove{rel: item.rel}
		if !missing {
			if !o.allowNonempty || !info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0 {
				return change, fmt.Errorf("restore file changed: %s", item.rel)
			}
			move.previous = filepath.Join(journal, fmt.Sprintf("prev-%d", i))
			if err := change.root.Rename(item.rel, move.previous); err != nil {
				return change, err
			}
		}
		change.files = append(change.files, move)
		if err := change.root.Rename(staged, item.rel); err != nil {
			return change, err
		}
	}
	for _, item := range o.entries {
		if item.link != "" {
			if _, err := change.root.Stat(item.rel); err != nil && !os.IsNotExist(err) {
				return change, fmt.Errorf("invalid restored link %s: %w", item.rel, err)
			}
		}
	}
	return change, nil
}

func makeRestoreDirectories(path string, created *[]string) error {
	if err := restoreCheckPath(path); err != nil {
		return err
	}
	if _, err := os.Lstat(path); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := makeRestoreDirectories(filepath.Dir(path), created); err != nil {
		return err
	}
	if err := os.Mkdir(path, 0700); err != nil {
		return err
	}
	*created = append(*created, path)
	return nil
}

func recordCreatedRestoreDirs(dirs map[string]bool, created []string) {
	for _, dir := range created {
		dirs[dir], dirs[filepath.Dir(dir)] = true, true
	}
}

func makeRestoreProjectDirs(path string, dirs map[string]bool) error {
	var created []string
	err := makeRestoreDirectories(path, &created)
	recordCreatedRestoreDirs(dirs, created)
	return err
}

func (c restoreOverlayChange) recordDirectories(dirs map[string]bool) {
	recordCreatedRestoreDirs(dirs, c.directories)
	if c.journal != "" {
		dirs[c.dir], dirs[filepath.Join(c.dir, c.journal)] = true, true
	}
	for _, move := range c.files {
		dirs[filepath.Dir(filepath.Join(c.dir, move.rel))] = true
	}
}

func (c restoreOverlayChange) finish(committed bool) error {
	var err error
	if c.root != nil {
		if !committed {
			for i := len(c.files) - 1; i >= 0; i-- {
				move := c.files[i]
				if move.previous != "" {
					err = errors.Join(err, c.root.Rename(move.previous, move.rel))
				} else if e := c.root.Remove(move.rel); !os.IsNotExist(e) {
					err = errors.Join(err, e)
				}
			}
		}
		if err == nil && c.journal != "" {
			err = c.root.RemoveAll(c.journal)
		}
		_ = c.root.Close()
	}
	if !committed && err == nil {
		for i := len(c.directories) - 1; i >= 0; i-- {
			err = errors.Join(err, os.Remove(c.directories[i]))
		}
	}
	if err != nil {
		return fmt.Errorf("restore file cleanup for %s (journal %s): %w", c.dir, c.journal, err)
	}
	return nil
}
