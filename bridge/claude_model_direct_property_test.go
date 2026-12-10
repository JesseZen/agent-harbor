package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// The equality domain is a gateway-verified model, not arbitrary user input.
// Directly exercise the value update against two records sharing a Profile,
// including shared immutable snapshot pointers. Model edits are copy-on-write.
func checkClaudeDirectModelIsolation(t *testing.T, actions []byte) {
	t.Helper()
	const home = "fixture-profile"
	binding := &profileBinding{Client: claudeClient, ProfileID: home, EnvironmentID: "env"}
	environment := &claudeSessionEnvironment{MagpieModel: "p/base", ConfigDir: home}
	snapshot := &magpieInstance{ID: "g"}
	rows := [2]session{}
	expected := [2]string{"p/base", "p/base"}
	for i := range rows {
		rows[i] = session{ID: []string{"a", "b"}[i], CLI: claudeClient, Mode: "magpie", Profile: binding, InstanceID: "g", InstanceSnapshot: snapshot,
			MagpieURL: "http://127.0.0.1:11444", MagpieModel: expected[i], ClaudeEnvironment: environment, Conversation: &conversationEvidence{Reference: claudeFixtureReference([]string{claudeFixtureA, claudeFixtureB}[i])}}
	}
	for _, b := range actions[:min(len(actions), 128)] {
		i := int(b & 1)
		peerBefore, err := json.Marshal(rows[1-i])
		if err != nil {
			t.Fatal(err)
		}
		newRoute := []string{"p/base", "p/alternate", "another/alternate", "another/model/subid"}[(b>>1)&3]
		noEvidence := b&8 != 0
		r := &rows[i]
		env := r.ClaudeEnvironment
		if noEvidence {
			r.ClaudeEnvironment = nil
		}
		before, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		err = (resolvedSessionOptions{claudeModel: newRoute}).apply(r)
		if noEvidence {
			if err == nil {
				t.Fatal("update with no bound environment accepted")
			}
			after, err := json.Marshal(r)
			if err != nil || !bytes.Equal(before, after) {
				t.Fatal("rejected edit mutated the record")
			}
			r.ClaudeEnvironment = env
		} else {
			if err != nil {
				t.Fatal(err)
			}
			expected[i] = newRoute
		}
		peerAfter, err := json.Marshal(rows[1-i])
		if err != nil || !bytes.Equal(peerBefore, peerAfter) {
			t.Fatal("route edit mutated its sibling")
		}
		for j, got := range rows {
			if got.MagpieModel != expected[j] || got.ClaudeEnvironment.MagpieModel != expected[j] ||
				got.Profile != binding || got.InstanceSnapshot != snapshot || got.InstanceID != "g" || got.ClaudeEnvironment.ConfigDir != home ||
				got.Conversation.Reference != claudeFixtureReference([]string{claudeFixtureA, claudeFixtureB}[j]) {
				t.Fatal("wrong session binding, saved route, or conversation")
			}
		}
		if environment.MagpieModel != "p/base" {
			t.Fatal("edited the shared source snapshot")
		}
	}
}
func FuzzClaudeDirectModelIsolation(f *testing.F) {
	for _, trace := range [][]byte{{0, 1, 2, 3, 4, 5, 6, 7}, {2, 3, 0, 1, 4, 6, 7, 0}, {8, 9, 10, 11, 12, 13, 14, 15}} {
		f.Add(trace)
	}
	f.Fuzz(checkClaudeDirectModelIsolation)
}
func TestClaudeDirectModelIsolationFinite(t *testing.T) {
	for x := 0; x < 16; x++ {
		for y := 0; y < 16; y++ {
			for z := 0; z < 16; z++ {
				checkClaudeDirectModelIsolation(t, []byte{byte(x), byte(y), byte(z)})
			}
		}
	}
}

// Force an actual SQLite failure after the model update but before its receipt
// becomes durable. Neither the model, the other row, nor the shared settings
// may change; retrying successfully still changes only the selected record.
func TestClaudeDirectModelTransactionRollbackAndRetry(t *testing.T) {
	f := newClaudeStageFixture(t)
	_, gateway := newClaudeStage3Gateway(t, "")
	target := f.stage3ReadySession(t, gateway)
	peer := f.createSession(t)
	herdr := startFakeHerdrServer(t, f.state)
	t.Setenv("HERDR_SOCKET_PATH", herdr.socket)
	startWorkspaceRestoreTestAPI(t, f.state, harborService{})
	service := workspaceAppService{}
	view, err := service.GetContext(t.Context(), target.ID)
	if err != nil {
		t.Fatal(err)
	}
	peerBefore, err := getSession(peer.ID)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(f.config, "settings.json")
	profileBefore, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	assertControl := func() {
		t.Helper()
		p, err := getSession(peer.ID)
		if err != nil || !sameSession(peerBefore, p) {
			t.Fatalf("changed another row: %v", err)
		}
		after, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(profileBefore, after) {
			t.Fatal("changed shared Claude settings")
		}
	}
	workspaceEditSQL(t, f.state, `CREATE TRIGGER reject_claude_model_receipt BEFORE INSERT ON session_operations BEGIN SELECT RAISE(ABORT, 'fixture route receipt failed'); END`)
	if err = service.SaveSessionClaudeModel(view, claudeStage3OtherModel); err == nil || !strings.Contains(err.Error(), "fixture route receipt failed") {
		t.Fatalf("expected a rejected transaction: %v", err)
	}
	unchanged, err := getSession(target.ID)
	if err != nil || !sameSession(unchanged, view.session) {
		t.Fatalf("failed write changed session: %v", err)
	}
	assertControl()
	workspaceEditSQL(t, f.state, "DROP TRIGGER reject_claude_model_receipt")
	if err := service.SaveSessionClaudeModel(view, claudeStage3OtherModel); err != nil {
		t.Fatal(err)
	}
	saved, err := getSession(target.ID)
	if err != nil {
		t.Fatal(err)
	}
	assertClaudeStage3Edited(t, view.session, saved, claudeStage3OtherModel)
	if reflect.DeepEqual(view.ClaudeEnvironment, saved.ClaudeEnvironment) {
		t.Fatal("model change was not reflected in the recorded connection")
	}
	assertControl()
}

// A new stopped edit can win between restart intent admission and the eventual
// read that constructs the CAS row. A later CAS against the already-changed row
// alone cannot detect that interleaving.
func TestClaudeDirectModelRejectsSupersededRestart(t *testing.T) {
	f := newClaudeStageFixture(t)
	_, instance := newClaudeStage3Gateway(t, "")
	original := f.stage3ReadySession(t, instance)
	// A -> C -> A must invalidate an earlier intent even with identical
	// override bits and a stored timestamp ahead of the local wall clock.
	future := time.Now().UTC().Add(24 * time.Hour)
	original.MagpieModelOverride, original.MetadataUpdatedAt = true, &future
	if err := changeSessionRecord(original.ID, func(session) (*session, error) { return &original, nil }); err != nil {
		t.Fatal(err)
	}
	herdr := startFakeHerdrServer(t, f.state)
	t.Setenv("HERDR_SOCKET_PATH", herdr.socket)
	startWorkspaceRestoreTestAPI(t, f.state, harborService{})
	service := workspaceAppService{}
	originalView, err := service.GetContext(t.Context(), original.ID)
	if err != nil {
		t.Fatal(err)
	}
	original = originalView.session
	if err := checkReconfigureEditBase(original, original); err != nil {
		t.Fatalf("unchanged approved route rejected: %v", err)
	}
	if err := service.SaveSessionClaudeModel(originalView, claudeStage3OtherModel); err != nil {
		t.Fatal(err)
	}
	edited, err := service.GetContext(t.Context(), original.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := checkReconfigureEditBase(original, edited.session); err == nil {
		t.Fatal("a later committed route became the baseline for an older restart")
	}
	if err := service.SaveSessionClaudeModel(edited, original.MagpieModel); err != nil {
		t.Fatal(err)
	}
	again, err := getSession(original.ID)
	if err != nil {
		t.Fatal(err)
	}
	if original.MagpieModel != again.MagpieModel || original.MagpieModelOverride != again.MagpieModelOverride ||
		again.MetadataUpdatedAt == nil || !again.MetadataUpdatedAt.After(future) {
		t.Fatal("fixture did not make an actual A -> C -> A change")
	}
	if err := checkReconfigureEditBase(original, again); err == nil {
		t.Fatal("ABA changed the restart target without fresh review")
	}
	// The client quitting and its last-exit bookkeeping must remain legitimate.
	closed := original
	later := time.Now().UTC().Add(time.Second)
	closed.LastExitAt = &later
	closed.ProcessGroup = 0
	if err := checkReconfigureEditBase(original, closed); err != nil {
		t.Fatalf("ordinary exit should not stale the user's edit: %v", err)
	}
}

// In both transactions the later ordinary stopped edit goes through the
// production SQLite writer. A stale job neither overrides it nor dispatches
// a pane from a row superseded after the job's own commit.
func TestClaudeDirectModelRestartEditInterleavings(t *testing.T) {
	for _, after := range []bool{false, true} {
		phase := "before_job_write"
		if after {
			phase = "after_job_write"
		}
		t.Run(phase, func(t *testing.T) {
			root, job, original := workspaceReconfigureStoppedFixture(t)
			effects := &workspaceSessionEffects{wake: make(chan struct{}, 1)}
			model := claudeStage3OtherModel
			if after {
				if err := applyWorkspaceReconfigureOptions(t.Context(), root, job, effects); err != nil {
					t.Fatal(err)
				}
				model = original.MagpieModel
				var err error
				job, err = readWorkspaceStop(root, job.ID)
				if err != nil || job.Phase != reconfigurePreparing || job.saved == nil || job.saved.MagpieModel != claudeStage3OtherModel {
					t.Fatalf("job did not durably save its own route: %v", err)
				}
			}
			s, err := getSession(original.ID)
			if err != nil {
				t.Fatal(err)
			}
			op := workspaceSessionOperation{ID: strings.Repeat("e", 32), SessionID: s.ID, Action: "options",
				HerdrSocket: job.request.HerdrSocket, Expected: &s, Options: &sessionOptionsEdit{ClaudeModel: model}}
			digest, err := op.fingerprint()
			if err != nil {
				t.Fatal(err)
			}
			if err := effects.editOptions(t.Context(), root, op, digest); err != nil {
				t.Fatal(err)
			}
			later, err := getSession(s.ID)
			if err != nil || later.MagpieModel != model || later.MetadataUpdatedAt == nil {
				t.Fatalf("later independent edit did not commit: %v", err)
			}
			if after {
				err = prepareWorkspaceReconfigureLaunch(t.Context(), root, job, effects)
				if err == nil || !strings.Contains(err.Error(), "saved Session changed") {
					t.Fatalf("pre-launch missed/stopped for wrong reason after later change: %v", err)
				}
			} else {
				err = applyWorkspaceReconfigureOptions(t.Context(), root, job, effects)
				if err == nil || !strings.Contains(err.Error(), "changed during stop") {
					t.Fatalf("pre-apply missed/stopped for wrong reason after later change: %v", err)
				}
			}
			got, err := getSession(s.ID)
			if err != nil || !sameSession(got, later) {
				t.Fatalf("stale job changed the later writer's row: %v", err)
			}
		})
	}
}
