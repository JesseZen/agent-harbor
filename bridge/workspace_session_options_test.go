package main

import (
	"bytes"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/BurntSushi/toml"
)

func TestWorkspaceSessionOptionsCommitsBeforeTouchingCodexProfile(t *testing.T) {
	root, s, path := workspaceCodexEditFixture(t)
	socket, stop := startWorkspaceTestAPIWithStop(t, root, harborService{})
	op := workspaceCodexEditOperation(s)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	workspaceEditSQL(t, root, `CREATE TRIGGER fail_option_receipt BEFORE INSERT ON session_operations
		BEGIN SELECT RAISE(ABORT, 'fixture receipt failure'); END`)
	reply := postWorkspaceSessionOperation(t, socket, op)
	if reply.OptionsPending || !strings.Contains(reply.Error, "fixture receipt failure") {
		t.Fatalf("failed option transaction reported a committed edit: %+v", reply)
	}
	if actual, err := os.ReadFile(path); err != nil || string(actual) != string(before) {
		t.Fatalf("failed option transaction changed the profile: %v", err)
	}
	if got, err := getSession(s.ID); err != nil || !sameSession(got, s) {
		t.Fatalf("failed option transaction changed the Session: %v", err)
	}
	workspaceEditSQL(t, root, "DROP TRIGGER fail_option_receipt")
	workspaceEditSQL(t, root, `CREATE TRIGGER stop_after_profile_write BEFORE UPDATE ON live_sessions
		WHEN json_type(OLD.record, '$.codex_profile_sync') IS NOT NULL AND json_type(NEW.record, '$.codex_profile_sync') IS NULL
		BEGIN SELECT RAISE(ABORT, 'fixture stopped before clearing projection'); END`)
	reply = postWorkspaceSessionOperation(t, socket, op)
	if !reply.OptionsPending || !strings.Contains(reply.Error, "fixture stopped before clearing projection") {
		t.Fatalf("expected a committed edit with pending profile sync: %+v", reply)
	}
	pending := requireWorkspaceOptionsSaved(t, s, path)
	if pending.CodexProfileSync == nil || pending.CodexProfileSync.OperationID != op.ID {
		t.Fatal("persisted Session lost the synchronization intent")
	}
	if _, err := readCodexSelection(t.Context(), pending); !errors.Is(err, errCodexProfileSyncPending) {
		t.Fatalf("recovery accepted a pending Codex profile: %v", err)
	}
	stop()
	workspaceEditSQL(t, root, "DROP TRIGGER stop_after_profile_write")
	socket = startWorkspaceRestoreTestAPI(t, root, harborService{})
	for deadline := time.Now().Add(4 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		got, err := getSession(s.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.CodexProfileSync == nil {
			if !got.MetadataUpdatedAt.Equal(*pending.MetadataUpdatedAt) {
				t.Fatal("reconciling the profile changed the edit timestamp")
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("startup did not reconcile the pending profile")
		}
	}
	if reply := postWorkspaceSessionOperation(t, socket, op); reply.Error != "" {
		t.Fatalf("retry of committed edit attempted to revalidate old state: %+v", reply)
	}
	op.Options.Codex.Model = "aihub/gpt-6.2-sol"
	if reply := postWorkspaceSessionOperation(t, socket, op); !strings.Contains(reply.Error, "different request") {
		t.Fatalf("operation ID accepted new options: %+v", reply)
	}
}

func TestWorkspaceSessionOptionsReconcilesBeforeProfileWrite(t *testing.T) {
	root, s, path := workspaceCodexEditFixture(t)
	op := workspaceCodexEditOperation(s)
	guard, err := openCodexProfileSyncLock(root)
	if err != nil {
		t.Fatal(err)
	}
	defer guard.Close()
	if err := syscall.Flock(int(guard.Fd()), syscall.LOCK_SH); err != nil {
		t.Fatal(err)
	}
	socket := startWorkspaceRestoreTestAPI(t, root, harborService{})
	reply := postWorkspaceSessionOperation(t, socket, op)
	if !reply.OptionsPending || !strings.Contains(reply.Error, "checkpoint is capturing") {
		t.Fatalf("save did not preserve the pending edit during profile capture: %+v", reply)
	}
	original, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(original), s.MagpieModel) {
		t.Fatalf("profile changed while checkpoint held its lock: %v", err)
	}
	checkpoint := filepath.Join(t.TempDir(), sessionCheckpointPath)
	captured, err := (backupStager{root: root, ctx: t.Context()}).stageSessions()
	if err != nil {
		t.Fatal(err)
	}
	if err := writeSessionCheckpoint(t.Context(), checkpoint, captured); err != nil {
		t.Fatal(err)
	}
	portable, err := readSessionCheckpoint(t.Context(), checkpoint, 1)
	if err != nil || portable.records[0].CodexProfileSync == nil || portable.records[0].CodexProfileSync.OperationID != op.ID {
		t.Fatalf("checkpoint dropped the pending projection: %v", err)
	}
	// A competing explicit model change must not be silently overwritten.
	competing := strings.Replace(string(original), s.MagpieModel, "user/independent-model", 1)
	if err := writeStateFile(path, []byte(competing)); err != nil {
		t.Fatal(err)
	}
	if err := guard.Close(); err != nil {
		t.Fatal(err)
	}
	reply = postWorkspaceSessionOperation(t, socket, op)
	if !reply.OptionsPending || !strings.Contains(reply.Error, "reasoning effort in the Codex Session profile changed") {
		t.Fatalf("competing model was not surfaced: %+v", reply)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != competing {
		t.Fatalf("profile reconciliation overwrote a competing file change: %v", err)
	}
	// A fresh explicit model edit can supersede the blocked update. The
	// unrelated settings still come from the currently owned profile.
	compatible := strings.Replace(competing, `flag = "before"`, `flag = "kept edit"`, 1)
	if err := writeStateFile(path, []byte(compatible)); err != nil {
		t.Fatal(err)
	}
	service := workspaceAppService{}
	view, err := service.GetContext(t.Context(), s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := service.SaveSessionCodexUpdate(view, *op.Options.Codex); err != nil {
		t.Fatalf("a new edit could not replace the conflicted projection: %v", err)
	}
	if requireWorkspaceOptionsSaved(t, s, path).CodexProfileSync != nil {
		t.Fatal("new edit did not finish synchronization")
	}
	if reply := postWorkspaceSessionOperation(t, socket, op); reply.Error != "" {
		t.Fatalf("replay of the superseded edit did not retain its receipt: %+v", reply)
	}
	if got, err := os.ReadFile(path); err != nil || !strings.Contains(string(got), `flag = "kept edit"`) {
		t.Fatalf("reconciliation lost an unrelated profile change: %v", err)
	}
}

func TestWorkspaceSessionOptionsSavesClaudeModelInSameInstance(t *testing.T) {
	f := newClaudeStageFixture(t)
	_, instance := newClaudeStage3Gateway(t, "")
	s := f.stage3ReadySession(t, instance)
	herdr := startFakeHerdrServer(t, f.state)
	t.Setenv("HERDR_SOCKET_PATH", herdr.socket)
	startWorkspaceRestoreTestAPI(t, f.state, harborService{})
	service := workspaceAppService{}
	view, err := service.GetContext(t.Context(), s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := service.SaveSessionClaudeModel(view, claudeStage3OtherModel); err != nil {
		t.Fatal(err)
	}
	got, err := getSession(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	assertClaudeStage3Edited(t, s, got, claudeStage3OtherModel)
	if err := service.SaveSessionClaudeModel(view, claudeStage3FirstModel); err == nil || !strings.Contains(err.Error(), "session changed") {
		t.Fatalf("stale review could overwrite the Claude model: %v", err)
	}
}

func FuzzSessionProfileProjectionPreservesOwnedSettings(f *testing.F) {
	f.Add("with spaces")
	f.Add("中文\nmodel = \"another\"\t#comment")
	f.Fuzz(func(t *testing.T, value string) {
		if !utf8.ValidString(value) || len(value) > 2048 {
			t.Skip()
		}
		const marker = "# Agent Harbor session fixture"
		var before bytes.Buffer
		before.WriteString(marker + "\n")
		fields := map[string]any{"model": "prior/model", "nested": map[string]string{"model": value}}
		if err := toml.NewEncoder(&before).Encode(fields); err != nil {
			t.Skip()
		}
		target := codexProfileModel{Model: "selected/model", Effort: "medium"}
		first, err := renderSessionProfileUpdate(before.Bytes(), marker, target)
		if err != nil {
			t.Fatal(err)
		}
		var after struct {
			Nested struct{ Model string }
		}
		if _, err := toml.Decode(string(first), &after); err != nil || after.Nested.Model != value {
			t.Fatalf("projection changed a nested setting: %v", err)
		}
		second, err := renderSessionProfileUpdate(first, marker, target)
		if err != nil || !bytes.Equal(first, second) {
			t.Fatalf("reapplying the profile edit changed its output: %v", err)
		}
	})
}

func workspaceCodexEditFixture(t *testing.T) (string, session, string) {
	t.Helper()
	gateway := newMockMagpieEditServer(t)
	t.Cleanup(gateway.Close)
	root, project, binding := setupIsolatedEditEnv(t)
	registerTestMagpieInstance(t, "mp-1", gateway.URL)
	const thread = "01912345-6789-7abc-8def-0123456789ab"
	ended := time.Now().UTC()
	s := session{
		Version: 3, ID: strings.Repeat("c", 32), Name: "Fixture", WorkingDirectory: project, CLI: "codex",
		Mode: "magpie", CodexConnection: "api", InstanceID: "mp-1", MagpieURL: gateway.URL, MagpieModel: "aihub/gpt-6.2-sol",
		Profile: &binding, Started: true, LastExitAt: &ended, Recovery: "ready", CodexSessionID: thread,
		Conversation: &conversationEvidence{Reference: herdrIdentity{Agent: "codex", Kind: "id", Value: thread}, Status: "observed"},
	}
	if err := withSessions(func([]session) ([]session, error) { return []session{s}, nil }); err != nil {
		t.Fatal(err)
	}
	env, err := sessionClientEnvironment(s)
	if err != nil {
		t.Fatal(err)
	}
	_, path, marker, err := magpieCodexProfilePath(s.ID, env.Environment)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeStateFile(path, []byte(marker+"\nmodel = \""+s.MagpieModel+"\"\nmodel_reasoning_effort = \"high\"\n[extra]\nflag = \"before\"\n")); err != nil {
		t.Fatal(err)
	}
	return root, s, path
}

func workspaceCodexEditOperation(s session) workspaceSessionOperation {
	return workspaceSessionOperation{ID: strings.Repeat("9", 32), SessionID: s.ID, Action: "options",
		Expected: &s, HerdrSocket: os.Getenv("HERDR_SOCKET_PATH"),
		Options: &sessionOptionsEdit{Codex: &codexSessionUpdate{
			Model: "relay/alt-model", ModelSet: true,
			Options: codexOptions{ReasoningEffort: "medium"},
		}}}
}

func requireWorkspaceOptionsSaved(t *testing.T, original session, path string) session {
	t.Helper()
	s, err := getSession(original.ID)
	if err != nil || s.MagpieModel != "relay/alt-model" || s.CodexOptions == nil ||
		s.CodexOptions.ReasoningEffort != "medium" || s.MetadataUpdatedAt == nil ||
		s.Conversation == nil || s.Conversation.Reference != original.Conversation.Reference ||
		!sameProfileBinding(original.Profile, s.Profile) || s.InstanceID != original.InstanceID {
		t.Fatalf("edit did not retain the Session identity and connection: %+v / %v", s, err)
	}
	data, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(data), `model = "relay/alt-model"`) ||
		!strings.Contains(string(data), `model_reasoning_effort = "medium"`) ||
		!strings.Contains(string(data), "[extra]") {
		t.Fatalf("profile was not synchronized or lost unrelated settings: %v", err)
	}
	return s
}

func workspaceEditSQL(t *testing.T, root, query string) {
	t.Helper()
	if err := writeWorkspaceState(root, func(tx *sql.Tx) error {
		_, err := tx.Exec(query)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}
