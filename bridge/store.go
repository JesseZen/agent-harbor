package main

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

type sessionOverride struct {
	At     time.Time `json:"at"`
	Reason string    `json:"reason"`
}

type candidateEvidence struct {
	ID        string    `json:"id"`
	Directory string    `json:"directory"`
	LastSeen  time.Time `json:"last_seen"`
}

type endedEvidence struct {
	Source         string         `json:"source"`
	At             time.Time      `json:"at"`
	StartedAt      *time.Time     `json:"started_at,omitempty"`
	Reference      *herdrIdentity `json:"reference,omitempty"`
	RunToken       string         `json:"run_token,omitempty"`
	SocketIdentity string         `json:"socket_identity"`
	Pane           string         `json:"pane"`
	Terminal       string         `json:"terminal,omitempty"`
	ShellPID       int            `json:"shell_pid,omitempty"`
}

type session struct {
	ClaudeEnvironment    *claudeSessionEnvironment `json:"claude_environment,omitempty"`
	AGYEnvironment       *agySessionEnvironment    `json:"agy_environment,omitempty"`
	RecoverySetupSkipped bool                      `json:"recovery_setup_skipped,omitempty"`
	Profile              *profileBinding           `json:"profile,omitempty"`
	RunnerPID            int                       `json:"runner_pid,omitempty"`
	Ended                *endedEvidence            `json:"ended_evidence,omitempty"`

	Reassociations          []reassociationDecision  `json:"reassociations,omitempty"`
	Conversation            *conversationEvidence    `json:"conversation,omitempty"`
	ClaudeTranscriptProject *claudeTranscriptProject `json:"claude_transcript_project,omitempty"`

	HerdrAgentName       string              `json:"herdr_agent_name,omitempty"`
	Candidates           []candidateEvidence `json:"candidate_evidence,omitempty"`
	CLIVersion           string              `json:"cli_version,omitempty"`
	HerdrSocket          string              `json:"herdr_socket,omitempty"`
	HerdrSocketIdentity  string              `json:"herdr_socket_identity,omitempty"`
	RunToken             string              `json:"run_token,omitempty"`
	StopRequested        bool                `json:"stop_requested,omitempty"`
	CodexHome            string              `json:"codex_home,omitempty"`
	CodexPoolGeneration  string              `json:"codex_pool_generation,omitempty"`
	CodexPoolDirectory   string              `json:"codex_pool_directory,omitempty"`
	CodexPoolProbe       string              `json:"codex_pool_probe,omitempty"`
	CodexServerPID       int                 `json:"codex_server_pid,omitempty"`
	CodexServerSocket    string              `json:"codex_server_socket,omitempty"`
	CodexServerSocketID  string              `json:"codex_server_socket_identity,omitempty"`
	IdentityWarning      string              `json:"identity_warning,omitempty"`
	NotifyWarning        string              `json:"notify_warning,omitempty"`
	LastActivityAt       *time.Time          `json:"last_activity_at,omitempty"`
	MetadataUpdatedAt    *time.Time          `json:"metadata_updated_at,omitempty"`
	Version              int                 `json:"version"` // Session record format, independent of the database schema.
	Name                 string              `json:"name"`
	NameRevision         uint64              `json:"name_revision,omitempty"`
	AutoNamePending      bool                `json:"auto_name_pending,omitempty"`
	AutoNameSync         bool                `json:"auto_name_sync,omitempty"`
	InstanceID           string              `json:"instance_id,omitempty"`
	InstanceSnapshot     *magpieInstance     `json:"instance_snapshot,omitempty"`
	ConversationIDSource string              `json:"conversation_id_source,omitempty"`
	CandidateIDs         []string            `json:"candidate_ids,omitempty"`
	HerdrPane            string              `json:"herdr_pane,omitempty"`
	HerdrTab             string              `json:"herdr_tab,omitempty"`
	LastStartedAt        *time.Time          `json:"last_started_at,omitempty"`
	LastExitAt           *time.Time          `json:"last_exit_at,omitempty"`
	LastExitCode         *int                `json:"last_exit_code,omitempty"`
	Overrides            []sessionOverride   `json:"overrides,omitempty"`
	ID                   string              `json:"id"`
	ProjectID            string              `json:"project_id,omitempty"`
	WorkingDirectory     string              `json:"working_directory"`
	CLI                  string              `json:"cli"`
	Mode                 string              `json:"mode"`
	CodexConnection      string              `json:"codex_connection,omitempty"`
	CodexOptions         *codexOptions       `json:"codex_options,omitempty"`
	AGYOptions           *agyOptions         `json:"agy_options,omitempty"`
	ClaudeOptions        *claudeOptions      `json:"claude_options,omitempty"`
	MagpieURL            string              `json:"magpie_url,omitempty"`
	ResponsesFormat      responsesFormat     `json:"responses_format,omitempty"`
	ResponsesLiteModel   string              `json:"responses_lite_model,omitempty"`
	MagpieModel          string              `json:"magpie_model,omitempty"`
	MagpieModelOverride  bool                `json:"magpie_model_override,omitempty"`
	CodexProfileSync     *codexProfileSync   `json:"codex_profile_sync,omitempty"`
	CodexSessionID       string              `json:"codex_session_id,omitempty"`
	ReportedCodexID      string              `json:"reported_codex_session_id,omitempty"`
	Recovery             string              `json:"recovery"`
	Started              bool                `json:"started"`
	Pinned               bool                `json:"pinned,omitempty"`
	Archived             bool                `json:"archived,omitempty"`
	ArchivedAt           *time.Time          `json:"archived_at,omitempty"`
	ParentID             string              `json:"parent_session_id,omitempty"`
	RootID               string              `json:"root_session_id,omitempty"`
	Role                 string              `json:"role,omitempty"`
	ProcessGroup         int                 `json:"process_group,omitempty"`
	CreatedAt            time.Time           `json:"created_at"`
}

func bridgeHome() (string, error) {
	root := os.Getenv("AGENT_HARBOR_BRIDGE_HOME")
	if root == "" {
		state := os.Getenv("XDG_STATE_HOME")
		if state == "" {
			home, err := os.UserHomeDir()
			if err != nil || home == "" {
				return "", errors.New("HOME is required to find bridge state")
			}
			state = filepath.Join(home, ".local", "state")
		}
		root = filepath.Join(state, "agent-harbor-bridge")
	}
	if !filepath.IsAbs(root) {
		return "", errors.New("bridge state directory must be absolute")
	}
	return filepath.Clean(root), nil
}

func ensureHome(root string) error {
	return ensureHomeForOpen(root, false)
}

func ensureHomeForOpen(root string, firstRun bool) error {
	if err := os.MkdirAll(root, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(root)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("bridge state path is not a directory")
	}
	if info.Mode().Perm() != 0700 {
		return errors.New("bridge state directory must be private (mode 0700); choose a dedicated directory")
	}
	dir, err := os.Open(root)
	if err != nil {
		return err
	}
	defer dir.Close()
	if err := syscall.Flock(int(dir.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer syscall.Flock(int(dir.Fd()), syscall.LOCK_UN)
	const markerContent = "agent-harbor-bridge-state-v1\n"
	marker := filepath.Join(root, ".agent-harbor-bridge")
	markerInfo, err := os.Lstat(marker)
	if os.IsNotExist(err) {
		entries, readErr := os.ReadDir(root)
		if readErr != nil {
			return readErr
		}
		if len(entries) != 0 {
			return errors.New("bridge state directory is not empty and has no ownership marker; choose a dedicated directory")
		}
		f, createErr := os.OpenFile(marker, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if createErr == nil {
			_, createErr = f.WriteString(markerContent)
			if closeErr := f.Close(); createErr == nil {
				createErr = closeErr
			}
			if createErr == nil && firstRun {
				return writeFirstRun(root, firstRunRecord{State: firstRunPending})
			}
			return createErr
		}
		if !os.IsExist(createErr) {
			return createErr
		}
		markerInfo, err = os.Lstat(marker)
	}
	if err != nil {
		return err
	}
	if !markerInfo.Mode().IsRegular() || markerInfo.Mode().Perm() != 0600 {
		return errors.New("invalid bridge state ownership marker")
	}
	data, err := os.ReadFile(marker)
	if err != nil {
		return err
	}
	if string(data) != markerContent {
		return errors.New("invalid bridge state ownership marker")
	}
	return nil
}

func lockSessionStore(root string, mode int) (*os.File, error) {
	lock, err := openRestoreLock(filepath.Join(root, "sessions.lock"), true)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(lock.Fd()), mode); err != nil {
		lock.Close()
		return nil, err
	}
	return lock, nil
}

// withSessions coordinates Session mutations with restore and the preview
// files. SQLite makes the row changes durable in one transaction.
func withSessions(update func([]session) ([]session, error)) error {
	root, err := bridgeHome()
	if err != nil {
		return err
	}
	if err := ensureHome(root); err != nil {
		return err
	}
	lock, err := lockSessionStore(root, syscall.LOCK_EX)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := checkSessionRestoreAccess(root); err != nil {
		return err
	}

	set, err := readSessionSet(root)
	if err == nil {
		return updateLiveSessions(root, set, update)
	}
	if !os.IsNotExist(err) {
		return err
	}
	// Existing JSON workspaces may still have writers from earlier releases.
	// A completed restore can switch them under the workspace maintenance lock.
	legacy, err := hasLegacySessionStore(root)
	if err != nil {
		return err
	}
	if legacy {
		return updateLegacySessions(root, update)
	}
	next, err := update([]session{})
	if err != nil || len(next) == 0 {
		return err
	}
	return (workspaceSessionRows{records: next}).install(root, root)
}

func hasLegacySessionStore(root string) (bool, error) {
	for _, rel := range []string{"sessions.json", "session_organization.json", "session_responses.json"} {
		if _, err := os.Lstat(filepath.Join(root, rel)); !os.IsNotExist(err) {
			return err == nil, err
		}
	}
	return false, nil
}

func updateLegacySessions(root string, update func([]session) ([]session, error)) error {
	path := filepath.Join(root, "sessions.json")
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	sessions := []session{}
	var unknownFields map[string]map[string]json.RawMessage
	if err == nil {
		if err := json.Unmarshal(data, &sessions); err != nil {
			return fmt.Errorf("invalid session state: %w", err)
		}
		if sessions == nil {
			return errors.New("invalid session state: expected an array")
		}
	}
	org, err := readSessionOrg(root)
	if err != nil {
		return err
	}
	applySessionOrg(sessions, org)
	formatsPath := filepath.Join(root, "session_responses.json")
	formats, err := readSessionResponses(formatsPath)
	if err != nil {
		return err
	}
	formats.restore(sessions)
	migrated := false
	for i := range sessions {
		version := sessions[i].Version
		if err := normalizeSessionVersion(&sessions[i]); err != nil {
			return err
		}
		migrated = migrated || version != sessions[i].Version
	}
	// Persist migrations while holding the same lock, including read-only calls.
	if migrated {
		unknownFields = extractUnknownSessionFields(data, sessions)
		encoded, err := marshalSessionsPreservingUnknown(sessions, unknownFields)
		if err != nil {
			return err
		}
		if err := writeStateFile(path, append(encoded, '\n')); err != nil {
			return err
		}
	}
	before := append([]session(nil), sessions...)
	reconcileStagedStoppedPreviews(root, before)
	next, err := update(sessions)
	if err != nil {
		return err
	}
	if next == nil {
		return formats.save(formatsPath, before)
	}
	if !migrated {
		// The raw fields only matter when publishing a replacement record. Use
		// the original order and IDs, even when the callback reordered its slice.
		unknownFields = extractUnknownSessionFields(data, before)
	}
	data, err = marshalSessionsPreservingUnknown(next, unknownFields)
	if err != nil {
		return err
	}
	// Protect the format before publishing a new record. Keep formats for removed
	// records until the next access, when their removal is already durable.
	if err := formats.save(formatsPath, append(before, next...)); err != nil {
		return err
	}
	stagedPreviews, err := stageRemovedStoppedPreviews(root, before, next)
	if err != nil {
		return err
	}
	if err := writeStateFile(path, append(data, '\n')); err != nil {
		stagedPreviews.rollback()
		return err
	}
	if err := stagedPreviews.commit(); err != nil {
		return err
	}
	return pruneRemovedSessionOrg(root, before, next)
}

const newestSessionRecordVersion = 3

func checkSessionRecordVersion(version int) error {
	if version > newestSessionRecordVersion {
		return fmt.Errorf("session state version is newer than this Harbor (found %d, supports up to %d)", version, newestSessionRecordVersion)
	}
	return nil
}

func normalizeSessionVersion(s *session) error {
	if err := checkSessionRecordVersion(s.Version); err != nil {
		return err
	}
	if s.Version >= 2 {
		return nil
	}
	s.Version = 2
	s.Name = filepath.Base(s.WorkingDirectory) + " · " + s.Mode
	if s.CodexSessionID != "" {
		s.ConversationIDSource = "legacy-unverified"
	}
	if s.ReportedCodexID != "" && s.ReportedCodexID != s.CodexSessionID {
		s.CandidateIDs = []string{s.ReportedCodexID}
	}
	return nil
}

// writeStateFile replaces path atomically and durably so an interrupted
// write leaves the previous state intact.
func writeStateFile(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".state-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return err
	}
	return syncStateDirectory(filepath.Dir(path))
}

func syncStateDirectory(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func getSession(id string) (session, error) {
	if !validID(id) {
		return session{}, errors.New("invalid bridge session ID")
	}
	root, err := bridgeHome()
	if err != nil {
		return session{}, err
	}
	s, live, err := lookupLiveSession(root, id)
	if live || err != nil {
		return s, err
	}
	var found session
	err = withSessions(func(all []session) ([]session, error) {
		for _, s := range all {
			if s.ID == id {
				found = s
				return nil, nil
			}
		}
		return nil, errSessionNotFound
	})
	return found, err
}

func bindSession(id, codexID string) error {
	if !validID(id) {
		return errors.New("invalid bridge session ID")
	}
	if !validCodexID(codexID) {
		return errors.New("Codex session ID must be a UUID")
	}
	return withSessions(func(all []session) ([]session, error) {
		for i := range all {
			if all[i].ID == id {
				if all[i].CodexSessionID != "" && all[i].CodexSessionID != codexID {
					return nil, errors.New("session already has a different Codex session ID")
				}
				all[i].CodexSessionID, all[i].Recovery = codexID, "ready"
				all[i].ConversationIDSource = "manual"
				if processGroupActive(all[i].ProcessGroup) {
					all[i].Recovery = "needs_review"
				}
				return all, nil
			}
		}
		return nil, errors.New("session not found")
	})
}

func validID(id string) bool {
	if len(id) != 32 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil && strings.ToLower(id) == id
}

func validCodexID(id string) bool {
	if len(id) != 36 || id[8] != '-' || id[13] != '-' || id[18] != '-' || id[23] != '-' {
		return false
	}
	_, err := hex.DecodeString(id[:8] + id[9:13] + id[14:18] + id[19:23] + id[24:])
	return err == nil
}
