package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/ncruces/go-sqlite3"
	"golang.org/x/sys/unix"
)

const (
	restoreProfilesPath   = "profiles"
	restoreRepoKeyPath    = "backup/repo.key"
	restoreBackendPath    = "backup/backend.env"
	restoreMagpieRecord   = "magpie/instance.json"
	restoreCLIClientsPath = "cli-clients.json"
)

var restoreStatePaths = []string{
	"sessions.json", "session_organization.json", "session_responses.json",
	"profiles.json", "magpie.json", "shortcuts.json", "workspace-hooks.json",
	restoreCLIClientsPath, "stopped-previews", "model-race", "backup/backup.json",
}
var restoreMagpiePaths = []string{"magpie/bin/data", "magpie/home", "magpie/web.key"}
var restoreAllSwapPaths = restoreStateSwapPaths(backupManifest{}, true, true, true)

func restoreStateSwapPaths(m backupManifest, savePassword, saveBackendEnv, preserveCredentials bool) []string {
	paths := append(slices.Clone(restoreStatePaths), restoreProfilesPath)
	if savePassword {
		paths = append(paths, restoreRepoKeyPath)
	}
	if saveBackendEnv {
		paths = append(paths, restoreBackendPath)
	}
	if m.ManagedMagpie != nil && m.IncludeCredentials || preserveCredentials {
		paths = append(append(paths, restoreMagpiePaths...), restoreMagpieRecord)
	}
	return append(paths, sessionSetPath)
}

func stagedRestoreSwapPaths(next string, m backupManifest, savePassword, preserveCredentials, keepCLIClients bool) ([]string, error) {
	_, err := os.Lstat(backupBackendEnvPath(next))
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	paths := restoreStateSwapPaths(m, savePassword, err == nil, preserveCredentials)
	if keepCLIClients {
		paths = slices.DeleteFunc(paths, func(path string) bool { return path == restoreCLIClientsPath })
	}
	return paths, nil
}

func stageRestoreState(ctx context.Context, payload, next string, m backupManifest, keepCLIClients bool) error {
	for _, source := range []string{"state", "state/backup", "magpie/bin"} {
		if err := restoreCheckPath(filepath.Join(payload, source)); err != nil {
			return err
		}
	}
	if m.SessionStore == sessionCheckpointFormat {
		sessions, err := readSessionCheckpoint(ctx, filepath.Join(payload, "state", sessionCheckpointPath), m.SessionsCount)
		if err != nil {
			return fmt.Errorf("read workspace session checkpoint: %w", err)
		}
		if err := writeRestoreSessions(filepath.Join(next, "sessions.json"), sessions.records, sessions.extras); err != nil {
			return err
		}
	}
	for _, rel := range restoreStatePaths {
		if m.SessionStore == sessionCheckpointFormat && isLegacySessionStatePath(rel) {
			continue
		}
		if keepCLIClients && rel == restoreCLIClientsPath {
			continue
		}
		if err := stageRestorePath(ctx, filepath.Join(payload, "state", rel), filepath.Join(next, rel)); err != nil {
			return err
		}
	}
	paths := []string{restoreProfilesPath}
	if m.ManagedMagpie != nil && m.IncludeCredentials {
		paths = append(paths, restoreMagpiePaths...)
	}
	for _, rel := range paths {
		if err := stageRestorePath(ctx, filepath.Join(payload, rel), filepath.Join(next, rel)); err != nil {
			return err
		}
	}
	return nil
}

var errBackupSpecialFile = errors.New("backup source is not a regular file")

func openBackupRegular(path string) (*os.File, error) {
	before, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, errBackupSpecialFile
	}
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ELOOP) {
		return nil, errBackupSpecialFile
	}
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	f := os.NewFile(uintptr(fd), path)
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || !os.SameFile(before, info) {
		f.Close()
		return nil, errBackupSpecialFile
	}
	return f, nil
}

type backupStager struct {
	ctx                context.Context
	root, stage        string
	cfg                backupConfig
	secrets, protected backupPaths
	sqlite             backupToolStatus
}

// Restore supplies its reader-only token path to the rollback safety snapshot
// for exclusion, without forwarding that credential to the backup writer.
type backupStageTokenFileKey struct{}

func stageBackup(ctx context.Context, root string, cfg backupConfig, opts backupRunOptions, m *backupManifest) (func(), error) {
	base := backupStageDir(root)
	values, _, err := readBackupBackendEnv(root, "")
	if err != nil {
		return func() {}, err
	}
	home, _ := os.UserHomeDir()
	tokenFile, _ := ctx.Value(backupStageTokenFileKey{}).(string)
	secrets := append(backupSecretPaths(root, cfg), backupBackendCredentialPaths(values, home, tokenFile)...)
	if secrets.overlaps(base) {
		return func() {}, errors.New("backup staging directory overlaps a protected path")
	}
	cleanup := func() { _ = os.RemoveAll(base) }
	if err := os.RemoveAll(base); err != nil {
		return cleanup, err
	}
	s := backupStager{ctx: ctx, root: root, stage: backupStageHarborDir(root), cfg: cfg, secrets: secrets}
	if err := os.MkdirAll(s.stage, 0700); err != nil {
		return cleanup, err
	}
	m.StageHarborPath, m.SourceBridgeHome = s.stage, root
	m.SourceHomeDir = home
	m.HarborVersion, m.GOOS, m.GOARCH = version, runtime.GOOS, runtime.GOARCH
	m.Hostname, _ = os.Hostname()
	m.Profiles = []backupProfileSummary{}

	registryPath := filepath.Join(root, "profiles.json")
	if s.secrets.contains(registryPath) {
		return cleanup, errors.New("profiles.json overlaps a protected backup path")
	}
	registryFile, err := openBackupRegular(registryPath)
	if err != nil {
		return cleanup, err
	}
	defer registryFile.Close()
	registry, err := readBackupProfileRegistry(registryFile)
	if err != nil {
		return cleanup, err
	}
	profileSyncLock, err := openCodexProfileSyncLock(root)
	if err != nil {
		return cleanup, err
	}
	defer profileSyncLock.Close()
	if err := waitProfileFlock(ctx, profileSyncLock, syscall.LOCK_SH); err != nil {
		return cleanup, err
	}
	sessions, err := s.stageSessions()
	if err != nil {
		return cleanup, err
	}
	m.SessionStore, m.SessionsCount = sessionCheckpointFormat, len(sessions.records)

	cfg, err = authorizeBackupWriter(cfg, registry.WorkspaceID, opts.AllowNewWriter)
	if err != nil {
		return cleanup, err
	}
	m.SourceWorkspaceID = registry.WorkspaceID
	// Keep the staged registry and the protected-path inventory from the same
	// read and check that the registry still matches after collecting Profiles.
	if err := writeBackupStageJSON(filepath.Join(s.stage, "state", "profiles.json"), registry.raw); err != nil {
		return cleanup, err
	}
	s.protected = slices.Clone(s.secrets)
	s.protected.add(root)
	for _, p := range registry.Profiles {
		for _, client := range p.Clients {
			for _, path := range backupClientRoots(client) {
				s.protected.add(path)
			}
		}
	}
	for _, name := range []string{"magpie.json", "shortcuts.json", "workspace-hooks.json", "cli-clients.json"} {
		if _, err := s.copyFile(filepath.Join(root, name), filepath.Join(s.stage, "state", name), false); err != nil {
			return cleanup, err
		}
	}
	if err := writeBackupStageJSON(filepath.Join(s.stage, "state", "backup", "backup.json"), cfg); err != nil {
		return cleanup, err
	}
	if _, err := s.copyTree(filepath.Join(root, "model-race"), filepath.Join(s.stage, "state", "model-race"), s.controlledPaths(), false, true); err != nil {
		return cleanup, err
	}
	if os.Getenv("AGENT_HARBOR_SQLITE3_BIN") != "" {
		s.sqlite = backupTool(root, "sqlite3", false)
	}
	if err := s.stageProfiles(registry.Profiles, m); err != nil {
		return cleanup, err
	}
	profileSyncLock.Close()
	after, err := readBackupProfiles(root)
	if err != nil {
		return cleanup, err
	}
	if !os.SameFile(registry.info, after.info) || !bytes.Equal(registry.raw, after.raw) {
		return cleanup, errors.New("workspace Profiles changed during checkpoint capture; retry the backup")
	}
	if err := s.stageMagpie(m); err != nil {
		return cleanup, err
	}
	if cfg.IncludeSharedSkills && m.SourceHomeDir != "" {
		m.SharedSkillsIncluded, err = s.copyTree(filepath.Join(m.SourceHomeDir, ".agents", "skills"),
			filepath.Join(s.stage, "shared", "skills"), s.protected, false, false)
		if err != nil {
			return cleanup, err
		}
	}

	if err := collectBackupProjects(ctx, root, cfg, s.protected, sessions, m, filepath.Join(base, "projects"), cfg.IncludeProjects || opts.forceProjects, opts.projectOverlays); err != nil {
		return cleanup, err
	}
	for i := range sessions.records {
		record := &sessions.records[i]
		if record.ProjectID == "" {
			record.ProjectID = m.ProjectBindings.projectID(record.WorkingDirectory)
		}
	}
	if err := writeSessionCheckpoint(ctx, filepath.Join(s.stage, "state", sessionCheckpointPath), sessions); err != nil {
		return cleanup, fmt.Errorf("write workspace session checkpoint: %w", err)
	}
	if err := writeBackupStageJSON(filepath.Join(s.stage, "manifest.json"), m); err != nil {
		return cleanup, err
	}
	return cleanup, nil
}

func writeBackupStageJSON(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	return writeStateFile(path, append(data, '\n'))
}

func readBackupStageJSON(path string, value any) error {
	f, err := openBackupRegular(path)
	if err != nil {
		return err
	}
	defer f.Close()
	decoder := json.NewDecoder(f)
	if err := decoder.Decode(value); err != nil {
		return err
	}
	if err := decoder.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		return fmt.Errorf("invalid data after %s", filepath.Base(path))
	}
	return nil
}

type backupProfileRegistry struct {
	profileRegistry
	raw  json.RawMessage
	info os.FileInfo
}

func readBackupProfiles(root string) (backupProfileRegistry, error) {
	f, err := openBackupRegular(filepath.Join(root, "profiles.json"))
	if err != nil {
		return backupProfileRegistry{}, err
	}
	defer f.Close()
	return readBackupProfileRegistry(f)
}

func readBackupProfileRegistry(f *os.File) (backupProfileRegistry, error) {
	var r backupProfileRegistry
	var err error
	r.info, err = f.Stat()
	if err != nil {
		return r, err
	}
	r.raw, err = io.ReadAll(f)
	if err != nil {
		return r, err
	}
	if json.Unmarshal(r.raw, &r.profileRegistry) != nil || r.Version != 1 || !validID(r.WorkspaceID) {
		return r, errors.New("invalid backup workspace Profile registry")
	}
	return r, nil
}

func isLegacySessionStatePath(name string) bool {
	switch name {
	case "sessions.json", "session_organization.json", "session_responses.json":
		return true
	default:
		return false
	}
}

func (s backupStager) stageSessions() (workspaceSessionRows, error) {
	lock, err := os.OpenFile(filepath.Join(s.root, "sessions.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return workspaceSessionRows{}, err
	}
	defer lock.Close()
	if err := waitBackupLock(s.ctx, func() error {
		err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return errBackupBusy
		}
		return err
	}); err != nil {
		return workspaceSessionRows{}, err
	}
	if err := checkSessionRestoreAccess(s.root); err != nil {
		return workspaceSessionRows{}, err
	}
	set, err := readSessionSet(s.root)
	if err == nil {
		if err := checkLiveSessionFiles(s.root); err != nil {
			return workspaceSessionRows{}, err
		}
		if s.secrets.contains(workspaceStatePath(s.root)) || s.secrets.contains(filepath.Join(s.root, sessionSetPath)) {
			return workspaceSessionRows{}, errors.New("session state overlaps a protected backup path")
		}
		sessions, err := exportLiveSessions(s.root, set)
		if err != nil {
			return workspaceSessionRows{}, err
		}
		return sessions, s.stageSessionPreviews()
	}
	if !os.IsNotExist(err) {
		return workspaceSessionRows{}, err
	}
	sessions, err := s.captureSessionRows()
	if err != nil {
		return workspaceSessionRows{}, err
	}
	return sessions, s.stageSessionPreviews()
}

func (s backupStager) captureSessionRows() (workspaceSessionRows, error) {
	sessions := workspaceSessionRows{}
	path := filepath.Join(s.root, "sessions.json")
	if s.secrets.contains(path) {
		return sessions, errors.New("session state overlaps a protected backup path")
	}
	f, err := openBackupRegular(path)
	if os.IsNotExist(err) {
		return sessions, nil
	}
	if err != nil {
		return sessions, err
	}
	defer f.Close()
	data, err := io.ReadAll(backupContextReader{ctx: s.ctx, Reader: f})
	if err != nil {
		return sessions, err
	}
	if err := json.Unmarshal(data, &sessions.records); err != nil || sessions.records == nil {
		return sessions, errors.New("invalid session state in workspace checkpoint")
	}
	sessions.extras = extractUnknownSessionFields(data, sessions.records)
	orgPath := filepath.Join(s.root, "session_organization.json")
	if !s.secrets.contains(orgPath) {
		var org sessionOrgFile
		if err := readBackupStageJSON(orgPath, &org); err != nil && !os.IsNotExist(err) {
			return sessions, err
		}
		applySessionOrg(sessions.records, org)
	}
	formatsPath := filepath.Join(s.root, "session_responses.json")
	if !s.secrets.contains(formatsPath) {
		var formats sessionResponsesFormats
		if err := readBackupStageJSON(formatsPath, &formats); err != nil && !os.IsNotExist(err) {
			return sessions, err
		}
		formats.restore(sessions.records)
	}
	return sessions, nil
}

func (s backupStager) stageSessionPreviews() error {
	previews := filepath.Join(s.root, "stopped-previews")
	if s.secrets.contains(previews) {
		return nil
	}
	info, err := os.Lstat(previews)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("stopped-previews must be a directory")
	}
	entries, err := os.ReadDir(previews)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Type().IsRegular() && !strings.HasPrefix(entry.Name(), ".") && strings.HasSuffix(entry.Name(), ".json") {
			if _, err := s.copyFile(filepath.Join(previews, entry.Name()), filepath.Join(s.stage, "state", "stopped-previews", entry.Name()), false); err != nil {
				return err
			}
		}
	}
	return nil
}

// An explicit state collector may open its own source inside the bridge home
// or a registered client root. All other registered roots and secrets stay
// excluded during the walk.
func (s backupStager) controlledPaths(allowed ...string) backupPaths {
	var permits backupPaths
	permits.add(s.root)
	for _, path := range allowed {
		permits.add(path)
	}
	paths := slices.Clone(s.secrets)
	for _, path := range s.protected {
		if !slices.Contains(permits, path) && !slices.Contains(paths, path) {
			paths = append(paths, path)
		}
	}
	return paths
}

func (s backupStager) stageProfiles(profiles []profile, m *backupManifest) error {
	for _, p := range profiles {
		if !validID(p.ID) {
			return errors.New("invalid Profile ID in backup workspace")
		}
		summary := backupProfileSummary{ID: p.ID, Name: p.Name, Kind: p.Kind, Clients: []string{}}
		for _, client := range p.Clients {
			summary.Clients = append(summary.Clients, client.Client)
		}
		m.Profiles = append(m.Profiles, summary)
		if err := s.stageConsistentProfile(p, m); err != nil {
			return err
		}
	}
	return nil
}

func (s backupStager) stageProfilePayload(p profile, m *backupManifest) error {
	if p.Kind == profileIsolated {
		var allowed []string
		for _, client := range p.Clients {
			allowed = append(allowed, client.Home, client.SQLite)
		}
		source := filepath.Join(s.root, "profiles", p.ID)
		paths := s.controlledPaths(allowed...)
		if !s.cfg.IncludeCredentials {
			paths.add(filepath.Join(source, "codex", "accounts"))
		}
		ok, err := s.copyTree(source, filepath.Join(s.stage, "profiles", p.ID), paths, true, false)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("isolated Profile %s directory is unavailable", p.ID)
		}
	}
	if p.Kind == profileExisting && s.cfg.IncludeExistingClients {
		for _, client := range p.Clients {
			if err := s.stageExistingClient(p.ID, client, m); err != nil {
				return err
			}
		}
	}
	return nil
}

func backupClientRoots(client profileClientHome) []string {
	if client.Client == agyClient {
		if client.Home == "" {
			return nil
		}
		return []string{filepath.Join(client.Home, ".gemini", "antigravity-cli"), agyConfigDirectory(client.Home)}
	}
	return []string{client.Home, client.SQLite, client.Runtime}
}

func (s backupStager) stageExistingClient(profileID string, client profileClientHome, m *backupManifest) error {
	if !validID(client.ID) {
		return errors.New("invalid client environment ID in backup workspace")
	}
	rel := filepath.Join("shared", "existing", profileID, client.ID)
	dest := filepath.Join(s.stage, rel)
	roots := backupClientRoots(client)
	allowed := roots
	if client.Client != agyClient {
		allowed = []string{client.Home, client.SQLite}
	}
	paths := s.controlledPaths(allowed...)
	if client.Client == "codex" && client.Home != "" && !s.cfg.IncludeCredentials {
		paths.add(filepath.Join(client.Home, "accounts"))
	}

	sources := map[string]string{"home": client.Home, "sqlite": client.SQLite}
	identities := map[string]string{"home": client.HomeIdentity, "sqlite": client.SQLiteIdentity}
	if client.Client == agyClient {
		sources = map[string]string{}
		for _, source := range roots {
			sources[filepath.Join("home", ".gemini", filepath.Base(source))] = source
		}
	}
	entry := backupExistingClientManifest{
		ProfileID: profileID, EnvironmentID: client.ID, Client: client.Client,
		OriginalHome: client.Home, OriginalSQL: client.SQLite, StageRelPath: rel,
	}
	skip := func(source string) {
		entry.Incomplete = true
		paths.add(source)
		m.Warnings = append(m.Warnings, "Existing client backup path changed, unavailable, or protected: "+source)
	}
	matches := func(path, recorded string) bool {
		current, err := profileDirectory(path, false)
		return err == nil && directoryIdentityMatches(recorded, current)
	}

	// Check all identities before walking either root. A rejected SQLite
	// directory can also be nested inside an otherwise verified home.
	if client.Client == agyClient && !matches(client.Home, client.HomeIdentity) {
		skip(client.Home)
		sources = nil
	}
	for _, name := range slices.Sorted(maps.Keys(sources)) {
		source := sources[name]
		if source == "" {
			continue
		}
		if client.Client == agyClient {
			// AGY records the user home's identity. Its two child roots
			// must be real directories within that verified home.
			_, err := profileDirectory(source, false)
			if err != nil {
				delete(sources, name)
				if _, statErr := os.Lstat(source); source != agyConfigDirectory(client.Home) || !os.IsNotExist(statErr) {
					skip(source)
				}
			}
		} else if !matches(source, identities[name]) {
			skip(source)
			delete(sources, name)
		}
	}

	var included bool
	for _, name := range slices.Sorted(maps.Keys(sources)) {
		source := sources[name]
		if source == "" {
			continue
		}
		ok, err := s.copyTreeWithIdentity(source, filepath.Join(dest, name), paths, true, false, identities[name])
		if err != nil {
			return err
		}
		included = included || ok
		if !ok {
			skip(source)
			if name == "sqlite" && source != client.Home && restoreContains(client.Home, source) {
				rel, err := filepath.Rel(client.Home, source)
				if err != nil {
					return err
				}
				if err := os.RemoveAll(filepath.Join(dest, "home", rel)); err != nil {
					return err
				}
			}
		}
	}
	if included || entry.Incomplete {
		m.ExistingClients = append(m.ExistingClients, entry)
	}
	return nil
}

func (s backupStager) stageMagpie(m *backupManifest) error {
	layout := managedLayoutFor(filepath.Join(s.root, "magpie"))
	paths := s.controlledPaths()
	if paths.contains(layout.Root) || paths.contains(layout.Record) {
		return nil
	}
	dir, _, _, err := openVerifiedDirectory(layout.Root, false)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("verify managed Magpie directory: %w", err)
	}
	dir.Close()
	if s.cfg.IncludeCredentials {
		unlock, err := lockBackupMagpie(s.ctx, layout)
		if err != nil {
			return err
		}
		defer unlock()
	}

	var record backupManagedMagpie
	if err := readBackupStageJSON(layout.Record, &record); err == nil {
		record.DataIncluded = false
		m.ManagedMagpie = &record
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("read managed Magpie preferences: %w", err)
	}
	if !s.cfg.IncludeCredentials {
		return nil
	}
	dest := filepath.Join(s.stage, "magpie")
	data, err := s.copyTree(layout.DataDir, filepath.Join(dest, "bin", "data"), paths, true, false)
	if err != nil {
		return err
	}
	home, err := s.copyTree(layout.Home, filepath.Join(dest, "home"), paths, true, false)
	if err != nil {
		return err
	}
	key := false
	if !paths.contains(layout.WebKey) {
		key, err = s.copyFile(layout.WebKey, filepath.Join(dest, "web.key"), false)
	}
	if m.ManagedMagpie != nil {
		m.ManagedMagpie.DataIncluded = data || home || key
	}
	return err
}

// lockManagedLifecycle is blocking. If the bounded stop hook gives up, release
// the lock once the in-flight acquisition returns.
func lockBackupMagpie(ctx context.Context, layout managedLayout) (func(), error) {
	type acquisition struct {
		unlock func()
		err    error
	}
	result := make(chan acquisition)
	go func() {
		unlock, err := lockManagedLifecycle(layout)
		select {
		case result <- acquisition{unlock, err}:
		case <-ctx.Done():
			if unlock != nil {
				unlock()
			}
		}
	}()
	select {
	case r := <-result:
		return r.unlock, r.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func omitBackupTreeEntry(name string, credentials, sqlite bool) bool {
	lower := strings.ToLower(name)
	return lower == "runtime" || lower == "claude-runtime" || strings.HasSuffix(lower, ".lock") ||
		strings.HasSuffix(lower, ".sock") || strings.HasSuffix(lower, ".pid") ||
		strings.HasPrefix(lower, "magpie-settings-") && strings.HasSuffix(lower, ".json") ||
		sqlite && (strings.HasSuffix(lower, "-wal") || strings.HasSuffix(lower, "-shm") || strings.HasSuffix(lower, "-journal")) ||
		!credentials && backupCredentialName(lower)
}

func backupCredentialName(name string) bool {
	lower := strings.ToLower(name)
	return lower == "auth.json" || strings.HasPrefix(lower, ".credentials") || strings.Contains(lower, "oauth")
}

func (s backupStager) copyTree(source, dest string, paths backupPaths, sqlite, jsonOnly bool) (bool, error) {
	return s.copyTreeWithIdentity(source, dest, paths, sqlite, jsonOnly, "")
}

func (s backupStager) copyTreeWithIdentity(source, dest string, paths backupPaths, sqlite, jsonOnly bool, identity string) (bool, error) {
	if paths.contains(source) {
		return false, nil
	}
	dir, stat, info, err := openVerifiedDirectory(source, false)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		if identity != "" {
			return false, nil
		}
		return false, fmt.Errorf("verify backup source directory: %w", err)
	}
	defer dir.Close()
	if identity != "" {
		observed, err := directoryIdentityFromFD(int(dir.Fd()), stat)
		if err != nil || !directoryIdentityMatches(identity, observed) {
			return false, nil
		}
	}
	err = filepath.WalkDir(source, func(path string, entry fs.DirEntry, walkErr error) error {
		if err := s.ctx.Err(); err != nil {
			return err
		}
		if walkErr != nil {
			return walkErr
		}
		if path != source && (paths.contains(path) || omitBackupTreeEntry(entry.Name(), s.cfg.IncludeCredentials, sqlite)) {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dest, rel)
		if entry.IsDir() {
			return os.MkdirAll(target, 0700)
		}
		if entry.Type().IsRegular() && (!jsonOnly || strings.HasSuffix(entry.Name(), ".json")) {
			_, err = s.copyFile(path, target, sqlite)
		}
		return err
	})
	if identity != "" && s.ctx.Err() == nil {
		current, statErr := os.Lstat(source)
		if statErr != nil || !os.SameFile(info, current) {
			return false, os.RemoveAll(dest)
		}
	}
	return err == nil, err
}

func (s backupStager) copyFile(source, dest string, checkSQLite bool) (bool, error) {
	if err := s.ctx.Err(); err != nil {
		return false, err
	}
	if s.secrets.contains(source) {
		return false, nil
	}
	f, err := openBackupRegular(source)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer f.Close()
	if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
		return false, err
	}
	if checkSQLite {
		var header [16]byte
		n, err := f.ReadAt(header[:], 0)
		if err != nil && !errors.Is(err, io.EOF) {
			return false, err
		}
		switch strings.ToLower(filepath.Ext(source)) {
		case ".sqlite", ".sqlite3", ".db":
			return true, s.copySQLite(source, dest)
		}
		if n == len(header) && string(header[:]) == "SQLite format 3\x00" {
			return true, s.copySQLite(source, dest)
		}
	}
	out, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return false, err
	}
	_, err = io.Copy(out, backupContextReader{ctx: s.ctx, Reader: f})
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	return err == nil, err
}

type backupContextReader struct {
	ctx context.Context
	io.Reader
}

func (r backupContextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(p)
}

func (s backupStager) copySQLite(source, dest string) error {
	if s.sqlite.Name != "" && !s.sqlite.Available {
		return errors.New(s.sqlite.Error + " to back up SQLite databases")
	}
	// Keep the checkpoint private from the moment it is created.
	f, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if s.sqlite.Name == "" {
		if err := copySQLiteOnline(s.ctx, source, dest); err != nil {
			if s.ctx.Err() != nil {
				return s.ctx.Err()
			}
			return fmt.Errorf("SQLite online backup failed for %s: %w", source, err)
		}
		return nil
	}

	// SQLite dot commands parse quoted tokens themselves.
	target := "'" + dest + "'"
	if strings.ContainsRune(dest, '\'') {
		target = "\"" + strings.NewReplacer("\\", "\\\\", "\"", "\\\"", "\n", "\\n", "\r", "\\r", "\t", "\\t").Replace(dest) + "\""
	}
	cmd := backupChildCommand(s.ctx, s.sqlite.Path, source, "-batch", "-readonly", "-init", os.DevNull, ".timeout 5000", ".backup "+target)
	if err := cmd.Run(); err != nil {
		if s.ctx.Err() != nil {
			return s.ctx.Err()
		}
		return fmt.Errorf("sqlite3 online backup failed for %s", source)
	}
	return nil
}

func copySQLiteOnline(ctx context.Context, source, dest string) (err error) {
	db, err := sqlite3.OpenFlags(source, sqlite3.OPEN_READONLY|sqlite3.OPEN_NOFOLLOW)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	db.SetInterrupt(ctx)
	if err := db.BusyTimeout(5 * time.Second); err != nil {
		return err
	}
	target := url.URL{Scheme: "file", Path: dest, RawQuery: "mode=rw"}
	backup, err := db.BackupInit("main", target.String())
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, backup.Close()) }()
	for {
		done, err := backup.Step(256)
		if done || err != nil {
			return err
		}
	}
}
