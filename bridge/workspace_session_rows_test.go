package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBackupWorkspaceSessionCheckpoint(t *testing.T) {
	base, root, _ := backupRestoreFixture(t)
	if err := ensureHome(root); err != nil {
		t.Fatal(err)
	}
	id := strings.Repeat("1", 32)
	extra := json.RawMessage(`{"retained":true}`)
	metadataAt := time.Unix(1760001000, 0).UTC()
	saved := session{
		ID: id, Version: 3, Name: "follow up", CLI: "codex", Mode: "magpie",
		CodexSessionID:    "a1d31338-0829-4fa5-a384-847e7b0dcb72",
		CreatedAt:         time.Unix(1760000000, 0).UTC(),
		MetadataUpdatedAt: &metadataAt,
	}
	if err := writeRestoreSessions(filepath.Join(root, "sessions.json"), []session{saved},
		map[string]map[string]json.RawMessage{id: {"future_field": extra}}); err != nil {
		t.Fatal(err)
	}
	backupFixtureJSON(t, filepath.Join(root, "session_organization.json"), sessionOrgFile{
		Version: 1, Entries: map[string]sessionOrgState{id: {Pinned: true, Archived: true}},
	})
	backupFixtureJSON(t, filepath.Join(root, "session_responses.json"), sessionResponsesFormats{
		id: {Format: responsesFormat("json"), LiteModel: "fixture-model"},
	})
	state := filepath.Join(base, "payload", "state")
	stager := backupStager{ctx: context.Background(), root: root, stage: filepath.Dir(state)}
	rows, err := stager.stageSessions()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(state, sessionCheckpointPath)
	if err := writeSessionCheckpoint(context.Background(), path, rows); err != nil {
		t.Fatal(err)
	}
	onDisk, err := os.Stat(path)
	if err != nil || onDisk.Mode().Perm() != 0600 {
		t.Fatalf("checkpoint mode: %v / %v", onDisk, err)
	}
	if _, err := readSessionCheckpoint(context.Background(), path, 0); err == nil {
		t.Fatal("checkpoint reader accepted an incorrect manifest count")
	}

	// A v1 SQLite checkpoint is authoritative even if a stale JSON artifact
	// or sidecar was included by the source.
	backupFixtureWrite(t, filepath.Join(state, "sessions.json"), "ignored stale JSON")
	backupFixtureWrite(t, filepath.Join(state, "session_organization.json"), "ignored stale sidecar")
	backupFixtureWrite(t, filepath.Join(state, "session_responses.json"), "ignored stale sidecar")
	backupFixtureJSON(t, filepath.Join(state, "profiles.json"), profileRegistry{
		Version: 1, WorkspaceID: backupTestWorkspace, Profiles: []profile{},
	})
	next := filepath.Join(base, "next")
	if err := os.Mkdir(next, 0700); err != nil {
		t.Fatal(err)
	}
	manifest := backupManifest{SourceWorkspaceID: backupTestWorkspace, SessionStore: sessionCheckpointFormat, SessionsCount: 1}
	payload := filepath.Dir(state)
	if err := stageRestoreState(t.Context(), payload, next, manifest, false); err != nil {
		t.Fatal(err)
	}
	freshTestAbsent(t, filepath.Join(next, "sessions.json"))
	rebind, err := readRestoreRebind(t.Context(), payload, next, manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := stageRestoreSessionSet(root, next, rebind.rows); err != nil {
		t.Fatal(err)
	}
	set, err := readSessionSet(next)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := exportLiveSessions(root, set)
	if err != nil || len(restored.records) != 1 {
		t.Fatalf("invalid staged restore sessions: %v / %v", restored.records, err)
	}
	got := restored.records[0]
	if got.ID != id || got.CodexSessionID != saved.CodexSessionID || !got.Pinned || !got.Archived ||
		!got.CreatedAt.Equal(saved.CreatedAt) ||
		got.MetadataUpdatedAt == nil || !got.MetadataUpdatedAt.Equal(metadataAt) ||
		got.ResponsesFormat != "json" || got.ResponsesLiteModel != "fixture-model" ||
		string(restored.extras[id]["future_field"]) != string(extra) {
		t.Fatalf("workspace checkpoint omitted saved session data: %+v", got)
	}
	freshTestAbsent(t, filepath.Join(next, "sessions.json"), filepath.Join(next, "session_organization.json"), filepath.Join(next, "session_responses.json"))
}

func FuzzBackupRestoreReplaceSQLiteCheckpointPreflightsSessionVersion(f *testing.F) {
	f.Add(0)
	f.Add(3)
	f.Add(4)
	f.Fuzz(func(t *testing.T, version int) {
		testBackupRestoreReplaceSQLiteCheckpoint(t, version)
	})
}

func testBackupRestoreReplaceSQLiteCheckpoint(t *testing.T, version int) {
	t.Helper()
	base, root, _ := backupRestoreFixture(t)
	manifest, repo, target, profiles, saved := backupReplaceFixture(t, base, root)
	manifest.SessionStore = sessionCheckpointFormat
	saved.Version = version
	backupFixtureHooks(t, manifest, func(_, payload string) {
		backupFixtureStage(t, payload, repo, profiles, nil)
		backupFixtureWrite(t, filepath.Join(payload, "profiles", profiles[0].ID, "codex", "history"), "saved history")
		backupFixtureWrite(t, filepath.Join(payload, "profiles", profiles[0].ID, "sqlite", "index"), "saved index")
		rows := workspaceSessionRows{records: []session{saved}}
		if err := writeSessionCheckpoint(t.Context(), filepath.Join(payload, "state", sessionCheckpointPath), rows); err != nil {
			t.Fatal(err)
		}
		backupFixtureWrite(t, filepath.Join(payload, "state", "sessions.json"), "ignored legacy Session state")
	})
	stopSessions, stopReviewed := restoreStopSessionsHook, restoreStopReviewedHook
	t.Cleanup(func() { restoreStopSessionsHook, restoreStopReviewedHook = stopSessions, stopReviewed })
	reviewed := false
	restoreStopSessionsHook = func(harborService, context.Context, string) ([]restoreStopSession, error) {
		return []restoreStopSession{{ID: saved.ID, Name: "current session", Client: "codex", State: "Working"}}, nil
	}
	restoreStopReviewedHook = func(_ harborService, _ context.Context, _ string, ids []string, _ bool) error {
		if len(ids) != 1 || ids[0] != saved.ID {
			t.Fatalf("unexpected stop request: %v", ids)
		}
		next := filepath.Join(backupRestoreStageDir(root), "next")
		freshTestAbsent(t, filepath.Join(next, "sessions.json"), filepath.Join(root, sessionSetPath))
		registry, err := readRestoreRegistry(next)
		if err != nil || registry.WorkspaceID != target {
			t.Fatalf("replacement stopped before staging its Profile registry: %q / %v", registry.WorkspaceID, err)
		}
		reviewed = true
		return nil
	}
	result, err := (harborService{}).RestoreWorkspace(t.Context(), restoreOptions{
		Snapshot: restoreFixtureSnapshot, Confirmed: true, ReplaceCurrentWorkspace: true, ExpectedTargetWorkspaceID: target,
		StopRunning: true, ExpectedStopSessionIDs: []string{saved.ID}, SkipPreSnapshot: true,
	})
	if version > 3 {
		if err == nil || !strings.Contains(err.Error(), "session state version is newer than this Harbor") || reviewed {
			t.Fatalf("replacement stopped current Sessions for an unsupported record: stopped=%v / %v", reviewed, err)
		}
		freshTestAbsent(t, filepath.Join(root, sessionSetPath))
		if backupFixtureMustRead(t, filepath.Join(root, "sessions.json")) != "[]\n" {
			t.Fatal("replacement changed the current Sessions after rejecting the checkpoint")
		}
		return
	}
	if err != nil || !reviewed || result.Mode != restoreReplace || result.RestoredSessions != 1 {
		t.Fatalf("replace from the SQLite checkpoint: %+v / %v", result, err)
	}
	restored, err := getSession(saved.ID)
	if err != nil || restored.Profile == nil || restored.Profile.WorkspaceID != target ||
		restored.CodexSessionID != saved.CodexSessionID || restored.RunnerPID != 0 || restored.ProcessGroup != 0 {
		t.Fatalf("replacement lost Session bindings or published its old process: %+v / %v", restored, err)
	}
	freshTestAbsent(t, filepath.Join(root, "sessions.json"))
}

func TestBackupWorkspaceProjectIdentitySurvivesMetadataOnlyRestore(t *testing.T) {
	base, source, _ := backupRestoreFixture(t)
	if err := ensureHome(source); err != nil {
		t.Fatal(err)
	}
	backupTestRegistry(t, source, []profile{})
	original, moved := filepath.Join(base, "old-project"), filepath.Join(base, "moved-project")
	child := filepath.Join(original, "nested")
	backupFixtureWrite(t, filepath.Join(child, "work.txt"), "project files were excluded")
	sessionID := strings.Repeat("a", 32)
	if err := withSessions(func([]session) ([]session, error) {
		return []session{{ID: sessionID, Version: 3, WorkingDirectory: child, CLI: "codex", Mode: "local"}}, nil
	}); err != nil {
		t.Fatal(err)
	}

	cfg := defaultBackupConfig()
	cfg.Repository, cfg.ExtraProjectDirs, cfg.IncludeProjects = filepath.Join(base, "repo"), []string{original}, false
	cfg.WriterWorkspaceID = backupTestWorkspace
	manifest := backupManifest{Version: backupManifestVersion}
	cleanup, err := stageBackup(t.Context(), source, cfg, backupRunOptions{}, &manifest)
	defer cleanup()
	if err != nil {
		t.Fatal(err)
	}
	projectID := manifest.ProjectBindings[original]
	if !validID(projectID) || len(manifest.ProjectBindings) != 1 || len(manifest.Projects) != 0 {
		t.Fatalf("checkpoint should only include the project binding: %+v", manifest)
	}
	backupFixtureHooks(t, manifest, func(_, payload string) {
		for _, relative := range []string{"profiles.json", "backup/backup.json", sessionCheckpointPath} {
			path := filepath.Join("state", relative)
			backupFixtureWrite(t, filepath.Join(payload, path), backupFixtureMustRead(t, filepath.Join(manifest.StageHarborPath, path)))
		}
	})
	target := filepath.Join(base, "restored")
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", target)
	result, err := (harborService{}).RestoreWorkspace(t.Context(), restoreOptions{
		Confirmed: true, Snapshot: restoreFixtureSnapshot, Repository: cfg.Repository,
		MapDirs: map[string]string{original: moved},
	})
	if err != nil || len(result.Projects) != 0 {
		t.Fatalf("restore of metadata-only project: %+v / %v", result, err)
	}
	freshTestAbsent(t, moved)
	got, err := getSession(sessionID)
	if err != nil || got.ProjectID != projectID || got.WorkingDirectory != filepath.Join(moved, "nested") {
		t.Fatalf("restored Session lost its project: %+v / %v", got, err)
	}

	backupFixtureWrite(t, filepath.Join(moved, "nested", "next.txt"), "current")
	targetConfig, err := backupConfigRequired(target)
	if err != nil {
		t.Fatal(err)
	}
	targetConfig.ExtraProjectDirs = append(targetConfig.ExtraProjectDirs, original)
	targetConfig.IncludeProjects = true
	next := backupManifest{Version: backupManifestVersion, IncludeProjects: true}
	cleanNext, err := stageBackup(t.Context(), target, targetConfig, backupRunOptions{AllowNewWriter: true}, &next)
	defer cleanNext()
	if err != nil {
		t.Fatal(err)
	}
	if len(next.Projects) != 2 || next.ProjectBindings[moved] != projectID ||
		!validID(next.ProjectBindings[original]) || next.ProjectBindings[original] == projectID {
		t.Fatalf("next backup changed the moved project's ID or reused it at the old path: %+v", next)
	}
}

func TestBackupWorkspaceProjectBindingsRejectIdentityCollisions(t *testing.T) {
	first, second := strings.Repeat("a", 32), strings.Repeat("b", 32)
	manifest := backupManifest{SourceBridgeHome: "/state", ProjectBindings: workspaceProjectBindings{"/one": first, "/two": first}}
	if err := validateWorkspaceProjectBindings(manifest); err == nil {
		t.Fatal("accepted the same project ID at two source paths")
	}
	manifest.ProjectBindings["/two"] = second
	manifest.Projects = []backupProjectManifest{{ID: second, OriginalPath: "/one"}}
	if err := validateWorkspaceProjectBindings(manifest); err == nil {
		t.Fatal("accepted project files for a different project ID")
	}
	if _, err := restoreWorkspaceProjectBindings(manifest, nil, map[string]string{"/one": "/common", "/two": "/common"}); err == nil {
		t.Fatal("accepted two projects at the same destination")
	}
	if _, err := restoreWorkspaceProjectBindings(manifest, nil, map[string]string{"/one": "/common", "/two": "/common/nested"}); err == nil {
		t.Fatal("accepted overlapping project destinations that would collapse in the next backup")
	}
}

func TestBackupWorkspaceProjectIdentityFromCreation(t *testing.T) {
	base, source, _ := backupRestoreFixture(t)
	base, err := filepath.EvalSymlinks(base)
	if err != nil {
		t.Fatal(err)
	}
	project, moved := filepath.Join(base, "project"), filepath.Join(base, "moved")
	child := filepath.Join(project, "nested")
	backupFixtureWrite(t, filepath.Join(child, "work.txt"), "working copy")
	service := workspaceAppService{}
	binding := bindingFor(mustProfile(t, service.harborService, "Project identity"))
	startWorkspaceRestoreTestAPI(t, source, harborService{})
	draft := sessionDraft{Directory: child, Client: "codex", Connection: "local", Profile: &binding}
	inner, err := service.Create(draft)
	if err != nil {
		t.Fatal(err)
	}
	draft.Directory = project
	outer, err := service.Create(draft)
	if err != nil {
		t.Fatal(err)
	}
	if !validID(inner.ProjectID) || !validID(outer.ProjectID) || inner.ProjectID == outer.ProjectID {
		t.Fatalf("invalid project IDs from creation: %q / %q", inner.ProjectID, outer.ProjectID)
	}
	cfg := defaultBackupConfig()
	cfg.Repository, cfg.WriterWorkspaceID = filepath.Join(base, "repo"), binding.WorkspaceID
	manifest := backupManifest{Version: backupManifestVersion, IncludeProjects: true}
	cleanup, err := stageBackup(t.Context(), source, cfg, backupRunOptions{}, &manifest)
	defer cleanup()
	if err != nil {
		t.Fatal(err)
	}
	if len(manifest.ProjectBindings) != 2 || manifest.ProjectBindings[child] != inner.ProjectID ||
		manifest.ProjectBindings[project] != outer.ProjectID || len(manifest.Projects) != 1 || manifest.Projects[0].ID != outer.ProjectID {
		t.Fatalf("checkpoint changed identity or duplicated nested files: %+v / %+v", manifest.ProjectBindings, manifest.Projects)
	}
	if _, err := restoreWorkspaceProjectBindings(manifest, nil, map[string]string{project: moved, child: filepath.Join(base, "detached")}); err == nil {
		t.Fatal("restore accepted a binding split from the directory containing its files")
	}
	backupFixtureHooks(t, manifest, func(_, payload string) {
		if err := os.CopyFS(filepath.Dir(payload), os.DirFS(filepath.Dir(manifest.StageHarborPath))); err != nil {
			t.Fatal(err)
		}
	})
	target := filepath.Join(base, "target")
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", target)
	if _, err := (harborService{}).RestoreWorkspace(t.Context(), restoreOptions{
		Confirmed: true, Snapshot: restoreFixtureSnapshot, Repository: cfg.Repository, MapDirs: map[string]string{project: moved},
	}); err != nil {
		t.Fatal(err)
	}
	for _, original := range []session{inner, outer} {
		got, err := getSession(original.ID)
		directory := restoreMappedPath(original.WorkingDirectory, map[string]string{project: moved})
		if err != nil || got.ProjectID != original.ProjectID || got.WorkingDirectory != directory {
			t.Fatalf("restore changed the session's project: %+v / %v", got, err)
		}
	}
	if contents := backupFixtureMustRead(t, filepath.Join(moved, "nested", "work.txt")); contents != "working copy" {
		t.Fatalf("restored wrong project contents: %q", contents)
	}
}

func FuzzWorkspaceProjectBindingsSurviveRemap(f *testing.F) {
	f.Add(uint32(0), uint32(1), uint8(1))
	f.Add(uint32(2), uint32(2), uint8(3))
	f.Add(uint32(2), uint32(2), uint8(128))
	f.Add(uint32(2), uint32(3), uint8(129))
	base, err := filepath.EvalSymlinks(f.TempDir())
	if err != nil {
		f.Fatal(err)
	}
	oldRoot := filepath.Join(base, "source")
	one := filepath.Join(oldRoot, "one")
	first, second := strings.Repeat("a", 32), strings.Repeat("b", 32)
	f.Fuzz(func(t *testing.T, firstDestination, secondDestination uint32, nested uint8) {
		two := filepath.Join(oldRoot, "two")
		newOne := filepath.Join(base, fmt.Sprint(firstDestination))
		newTwo := filepath.Join(base, fmt.Sprint(secondDestination))
		invalid := newOne == newTwo
		if nested >= 128 {
			two = filepath.Join(one, "two")
			newTwo = filepath.Join(newTwo, "two")
			invalid = firstDestination != secondDestination
		}
		manifest := backupManifest{ProjectBindings: workspaceProjectBindings{one: first, two: second}}
		projectRoots := map[string]string{one: newOne, two: newTwo}
		bindings, err := restoreWorkspaceProjectBindings(manifest, nil, projectRoots)
		if invalid {
			if err == nil {
				t.Fatal("remapping merged or detached project bindings")
			}
			return
		}
		if err != nil || len(bindings) != 2 {
			t.Fatalf("remapping projects: %v / %v", bindings, err)
		}
		for _, example := range []struct{ old, next, id string }{{one, newOne, first}, {two, newTwo, second}} {
			subdir := strings.Repeat("child/", int(nested%8))
			oldDirectory := filepath.Join(example.old, subdir)
			got := restoreMappedPath(oldDirectory, projectRoots)
			if got != filepath.Join(example.next, subdir) || bindings.projectID(got) != example.id {
				t.Fatalf("directory %q moved to %q with binding %q", oldDirectory, got, bindings.projectID(got))
			}
		}
	})
}
