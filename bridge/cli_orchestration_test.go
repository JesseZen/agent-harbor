package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

type fakeAccountsAppService struct {
	applicationService
	profiles       []profile
	sessions       []sessionView
	inspectRes     profileAccountResult
	inspectErr     error
	usageRes       profileAccountResult
	usageErr       error
	switchRes      profileAccountResult
	switchErr      error
	lastSwitchReq  codexAccountRequest
	lastInspectReq codexAccountRequest
	removeRequests []codexAccountRequest
	removeErr      error
	removeRes      profileAccountResult
	usageCalled    bool
}

func (f *fakeAccountsAppService) Profiles() ([]profile, error) { return f.profiles, nil }
func (f *fakeAccountsAppService) EnsureProfiles() (profile, error) {
	if len(f.profiles) == 0 {
		return profile{}, ErrProfileNotFound
	}
	return f.profiles[0], nil
}
func (f *fakeAccountsAppService) List() ([]sessionView, error) { return f.sessions, nil }
func (f *fakeAccountsAppService) Get(id string) (sessionView, error) {
	for _, s := range f.sessions {
		if s.ID == id {
			return s, nil
		}
	}
	return sessionView{}, errors.New("session no longer available; refresh")
}
func (f *fakeAccountsAppService) ProfileCodexAccounts(_ context.Context, req codexAccountRequest, _ io.Reader, _, _ io.Writer) (profileAccountResult, error) {
	switch req.Action {
	case "inspect":
		f.lastInspectReq = req
		return f.inspectRes, f.inspectErr
	case "usage":
		f.usageCalled = true
		return f.usageRes, f.usageErr
	case "remove":
		f.removeRequests = append(f.removeRequests, req)
		return f.removeRes, f.removeErr
	case "switch":
		f.lastSwitchReq = req
		return f.switchRes, f.switchErr
	default:
		return profileAccountResult{}, errors.New("unexpected action")
	}
}

func TestConflictEvidenceHelpersAndLegacyCompatibility(t *testing.T) {
	refA := herdrIdentity{Source: "herdr:agy", Agent: agyClient, Kind: "id", Value: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"}
	refB := herdrIdentity{Source: "herdr:agy", Agent: agyClient, Kind: "id", Value: "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"}
	refC := herdrIdentity{Source: "herdr:agy", Agent: agyClient, Kind: "id", Value: "cccccccc-cccc-4ccc-8ccc-cccccccccccc"}

	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	t1 := t0.Add(5 * time.Minute)
	t2 := t0.Add(10 * time.Minute)

	ev := &conversationEvidence{Reference: refA, ObservedAt: t0, Status: "observed"}
	recordConflictEvidence(ev, refB, t1)
	if ev.Status != "conflict" || ev.ConflictingReference == nil || *ev.ConflictingReference != refB {
		t.Fatalf("expected conflicting_reference refB, got %+v", ev)
	}
	if ev.ObservedReference == nil || *ev.ObservedReference != refB {
		t.Fatalf("expected legacy observed_reference compat refB, got %+v", ev)
	}
	if ev.ConflictAt == nil || !ev.ConflictAt.Equal(t1) {
		t.Fatalf("expected conflict_at %v, got %v", t1, ev.ConflictAt)
	}
	// Repeated poll for same conflict must not overwrite original ConflictAt.
	recordConflictEvidence(ev, refB, t2)
	if !ev.ConflictAt.Equal(t1) {
		t.Fatalf("repeated same conflict overwrote ConflictAt: got %v want %v", ev.ConflictAt, t1)
	}
	// New conflicting reference updates ConflictAt.
	recordConflictEvidence(ev, refC, t2)
	if *ev.ConflictingReference != refC || !ev.ConflictAt.Equal(t2) {
		t.Fatalf("new conflict did not update reference/ConflictAt: %+v", ev)
	}
	// Legacy record without ConflictingReference still resolves via ObservedReference.
	legacy := session{
		CLI:          agyClient,
		Conversation: &conversationEvidence{Reference: refA, ObservedReference: &refB, Status: "conflict"},
	}
	got := sessionConflictingReference(legacy)
	if got == nil || *got != refB {
		t.Fatalf("legacy observed_reference fallback failed: %+v", got)
	}
	clearConflictEvidence(ev)
	if ev.ConflictingReference != nil || ev.ConflictAt != nil {
		t.Fatalf("clearConflictEvidence left fields set: %+v", ev)
	}
}

func TestCodexQuotaExhaustedFreshnessAndRouteScoping(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	zero := 0.0
	pos := 25.0

	cases := []struct {
		name string
		snap *codexStatusSnapshot
		want bool
	}{
		{
			name: "nil snapshot is unknown",
			snap: nil,
			want: false,
		},
		{
			name: "fresh official 5h zero is exhausted",
			snap: &codexStatusSnapshot{
				UpdatedAt: now.Add(-2 * time.Minute),
				Billing:   codexStatusBillingSnapshot{Kind: "official", Rem5h: &zero, Rem7d: &pos},
			},
			want: true,
		},
		{
			name: "fresh magpie_quota 7d zero is exhausted",
			snap: &codexStatusSnapshot{
				UpdatedAt: now.Add(-1 * time.Minute),
				Billing:   codexStatusBillingSnapshot{Kind: "magpie_quota", Rem5h: &pos, Rem7d: &zero},
			},
			want: true,
		},
		{
			name: "stale official snapshot (>10m) is unknown",
			snap: &codexStatusSnapshot{
				UpdatedAt: now.Add(-15 * time.Minute),
				Billing:   codexStatusBillingSnapshot{Kind: "official", Rem5h: &zero},
			},
			want: false,
		},
		{
			name: "hot-switched magpie_balance never false-triggers exhausted",
			snap: &codexStatusSnapshot{
				UpdatedAt: now.Add(-1 * time.Minute),
				Billing:   codexStatusBillingSnapshot{Kind: "magpie_balance", Rem5h: &zero},
			},
			want: false,
		},
		{
			name: "fresh official positive remaining is not exhausted",
			snap: &codexStatusSnapshot{
				UpdatedAt: now.Add(-1 * time.Minute),
				Billing:   codexStatusBillingSnapshot{Kind: "official", Rem5h: &pos, Rem7d: &pos},
			},
			want: false,
		},
	}
	for _, tc := range cases {
		if got := tc.snap.QuotaExhaustedAt(now); got != tc.want {
			t.Fatalf("%s: got %v want %v", tc.name, got, tc.want)
		}
	}
}

func TestSessionsCLIFilteringSummaryFullAndTextOutput(t *testing.T) {
	now := time.Now().UTC()
	zero := 0.0
	parentID := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	childID := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	archivedID := "cccccccccccccccccccccccccccccccc"
	extID := "external:1234567890abcdef"
	refSaved := herdrIdentity{Source: "herdr:agy", Agent: agyClient, Kind: "id", Value: "11111111-1111-4111-8111-111111111111"}
	refConflict := herdrIdentity{Source: "herdr:agy", Agent: agyClient, Kind: "id", Value: "22222222-2222-4222-8222-222222222222"}
	conflictAt := now.Add(-2 * time.Minute)
	createdAt := now.Add(-time.Hour)
	lastActivity := now.Add(-10 * time.Minute)

	views := []sessionView{
		{
			session: session{
				ID:                parentID,
				CreatedAt:         createdAt,
				LastActivityAt:    &lastActivity,
				MetadataUpdatedAt: &now,
				Name:              "codex-main",
				CLI:               "codex",
				Mode:              "local",
				WorkingDirectory:  "/tmp/proj-a",
				HerdrPane:         "w1:p1",
				CodexSessionID:    "33333333-3333-4333-8333-333333333333",
			},
			Running: true,
			Status:  "Done",
			Runtime: runtimeObservation{Activity: "done", Presence: "observed"},
			CodexStatus: &codexStatusSnapshot{
				UpdatedAt: now.Add(-1 * time.Minute),
				Model:     &codexStatusModelSnapshot{ID: "gpt-6.2-sol"},
				Billing:   codexStatusBillingSnapshot{Kind: "official", Rem5h: &zero},
			},
		},
		{
			session: session{
				ID:               childID,
				Name:             "agy-child",
				CLI:              agyClient,
				Mode:             "local",
				WorkingDirectory: "/tmp/proj-b",
				ParentID:         parentID,
				RootID:           parentID,
				Role:             "review",
				HerdrPane:        "w1:p2",
				Conversation: &conversationEvidence{
					Reference:            refSaved,
					ConflictingReference: &refConflict,
					ConflictAt:           &conflictAt,
					ObservedAt:           now.Add(-10 * time.Minute),
					Status:               "conflict",
				},
			},
			Running: false,
			Status:  "Stopped",
			Reason:  "Conversation identity conflicts with the saved record.",
		},
		{
			session: session{
				ID:               archivedID,
				Name:             "old-claude",
				CLI:              claudeClient,
				Mode:             "local",
				WorkingDirectory: "/tmp/proj-a",
				Archived:         true,
			},
			Running: false,
			Status:  "Stopped",
		},
		{
			session: session{
				ID:               extID,
				Name:             "manual-codex",
				CLI:              "codex",
				Mode:             "unknown",
				WorkingDirectory: "/tmp/proj-a",
				HerdrPane:        "w1:p9",
			},
			External: true,
			Running:  true,
			Status:   "Idle",
			Runtime:  runtimeObservation{Activity: "idle", Presence: "observed"},
		},
	}

	orig := appService
	appService = &fakeAccountsAppService{sessions: views}
	defer func() { appService = orig }()

	// 1. Default --json hides archived and emits compact summaries.
	var out bytes.Buffer
	if err := runSessionsCommand([]string{"--json"}, &out); err != nil {
		t.Fatalf("sessions --json failed: %v", err)
	}
	var summaries []sessionSummary
	if err := json.Unmarshal(out.Bytes(), &summaries); err != nil {
		t.Fatalf("decode summary JSON failed: %v\n%s", err, out.String())
	}
	if len(summaries) != 3 {
		t.Fatalf("expected 3 non-archived summaries, got %d: %+v", len(summaries), summaries)
	}
	if !summaries[0].QuotaExhausted || summaries[0].Model != "gpt-6.2-sol" || summaries[0].Health != "ready" {
		t.Fatalf("unexpected codex summary: %+v", summaries[0])
	}
	if !summaries[0].CreatedAt.Equal(createdAt) || summaries[0].LastActivityAt == nil ||
		!summaries[0].LastActivityAt.Equal(lastActivity) || summaries[0].MetadataUpdatedAt == nil ||
		!summaries[0].MetadataUpdatedAt.Equal(now) || !summaries[2].CreatedAt.IsZero() ||
		summaries[2].MetadataUpdatedAt != nil {
		t.Fatal("compact summaries did not preserve recorded and unknown timestamps")
	}
	if summaries[1].ConflictingID != refConflict.Value || summaries[1].ConversationID != refSaved.Value || summaries[1].Role != "review" || summaries[1].Health != "needs_review" {
		t.Fatalf("unexpected conflict child summary: %+v", summaries[1])
	}
	if !summaries[2].External || summaries[2].Health != "not_checked" {
		t.Fatalf("external row must have health=not_checked, got %+v", summaries[2])
	}

	// 2. --health ready must exclude external not_checked rows and conflict rows.
	out.Reset()
	if err := runSessionsCommand([]string{"--json", "--health", "ready"}, &out); err != nil {
		t.Fatalf("sessions --health ready failed: %v", err)
	}
	summaries = nil
	if err := json.Unmarshal(out.Bytes(), &summaries); err != nil {
		t.Fatal(err)
	}
	if len(summaries) != 1 || summaries[0].ID != parentID {
		t.Fatalf("expected only parentID for --health ready, got %+v", summaries)
	}

	// 3. --all --full --json includes archived and full sessionView fields.
	out.Reset()
	if err := runSessionsCommand([]string{"--json", "--full", "--all"}, &out); err != nil {
		t.Fatalf("sessions --json --full --all failed: %v", err)
	}
	var fullViews []sessionView
	if err := json.Unmarshal(out.Bytes(), &fullViews); err != nil {
		t.Fatal(err)
	}
	if len(fullViews) != 4 {
		t.Fatalf("expected 4 full views with --all, got %d", len(fullViews))
	}

	// 4. --parent and --limit filters, plus empty array is [] not null.
	out.Reset()
	if err := runSessionsCommand([]string{"--json", "--parent", parentID, "--limit", "1"}, &out); err != nil {
		t.Fatalf("sessions --parent --limit failed: %v", err)
	}
	summaries = nil
	if err := json.Unmarshal(out.Bytes(), &summaries); err != nil {
		t.Fatal(err)
	}
	if len(summaries) != 1 || summaries[0].ID != childID {
		t.Fatalf("expected childID, got %+v", summaries)
	}
	out.Reset()
	if err := runSessionsCommand([]string{"--json", "--client", "pi"}, &out); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out.String()) != "[]" {
		t.Fatalf("expected [] for empty result, got %q", out.String())
	}

	// 5. Validation errors & --help.
	if err := runSessionsCommand([]string{"--full"}, &out); err == nil {
		t.Fatal("expected error for --full without --json")
	}
	if err := runSessionsCommand([]string{"--health", "bogus"}, &out); err == nil {
		t.Fatal("expected error for invalid --health")
	}
	out.Reset()
	if err := runSessionsCommand([]string{"--help"}, &out); err != nil || !strings.Contains(out.String(), "--running") {
		t.Fatalf("sessions --help failed: %v %s", err, out.String())
	}

	// 6. Text output includes Pane, Saved ID, Conflict ID, Role, and Quota exhausted.
	out.Reset()
	if err := runSessionsCommand(nil, &out); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	for _, want := range []string{"Pane       w1:p2", "Saved ID    " + refSaved.Value, "Conflict ID " + refConflict.Value, "Role       \"@review\"", "Quota      exhausted"} {
		if !strings.Contains(text, want) {
			t.Fatalf("text output missing %q:\n%s", want, text)
		}
	}
}

func TestSessionsCLIQueryServiceAndFallback(t *testing.T) {
	root := visibilityTestRoot(t)
	t.Setenv(originalEnvKey, "")
	if err := os.Unsetenv(originalEnvKey); err != nil {
		t.Fatal(err)
	}
	h := harborService{}
	body, home := contentTestCodex(t, h, strings.Repeat("b", 32))
	body.Name, body.WorkingDirectory = "session with notes", root
	body.ParentID, body.RootID = strings.Repeat("a", 32), strings.Repeat("a", 32)
	body.CreatedAt = time.Now().Add(-time.Hour)
	body.Version = 3
	body.Conversation = &conversationEvidence{Status: "observed", Reference: herdrIdentity{
		Source: "herdr:codex", Agent: "codex", Kind: "id", Value: contentTestConversation,
	}}
	miss := body.session
	miss.ID, miss.Name, miss.CreatedAt = body.ParentID, "newest", time.Now()
	miss.ParentID, miss.RootID, miss.CodexSessionID, miss.Conversation = "", "", "", nil
	archived := miss
	archived.ID, archived.Name, archived.Archived = strings.Repeat("c", 32), "Needle in title", true
	archived.CreatedAt = body.CreatedAt.Add(-time.Hour)
	contentTestWrite(t, filepath.Join(home.Home, "history.jsonl"),
		`{"session_id":"`+contentTestConversation+`","text":"needle within PRIVATE_FIXTURE_BODY"}`+"\n")

	if err := os.Mkdir(filepath.Join(root, "herdr"), 0700); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(root, "herdr", "h.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	t.Setenv("HERDR_SOCKET_PATH", socket)
	body.HerdrSocket, body.HerdrSocketIdentity = socket, socketIdentity(socket)
	body.HerdrPane, body.HerdrTab = "w1:p1", "w1:t1"
	body.RunToken, body.ProcessGroup = "query-fixture", syscall.Getpgrp()
	body.Conversation.RunToken, body.Conversation.Pane, body.Conversation.SocketIdentity = body.RunToken, body.HerdrPane, body.HerdrSocketIdentity
	agent := herdrAgent{Pane: body.HerdrPane, Tab: body.HerdrTab, Reference: &body.Conversation.Reference,
		Activity: "idle", Workspace: "w1", Terminal: "term1", Client: "codex"}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			var request json.RawMessage
			if json.NewDecoder(conn).Decode(&request) == nil {
				_ = json.NewEncoder(conn).Encode(map[string]any{"result": map[string]any{"agents": []herdrAgent{agent}}})
			}
			conn.Close()
		}
	}()
	if err := withSessions(func([]session) ([]session, error) {
		return []session{miss, body.session, archived}, nil
	}); err != nil {
		t.Fatal(err)
	}
	rollouts := filepath.Join(home.Home, "sessions")
	if err := os.Mkdir(rollouts, 0700); err != nil {
		t.Fatal(err)
	}
	const rolloutModel = "rollout-fixture-model"
	contentTestWrite(t, filepath.Join(rollouts, "rollout-"+contentTestConversation+".jsonl"),
		`{"type":"turn_context","payload":{"model":"`+rolloutModel+`"}}`+"\n")
	views, err := h.List()
	if err != nil || len(views) != 3 || !views[1].Running {
		t.Fatalf("query service fixture has no observed running session: %d views, %v", len(views), err)
	}
	original := appService
	t.Cleanup(func() { appService = original })
	for _, path := range []struct {
		name    string
		service applicationService
	}{{"service", h}, {"fallback", &fakeAccountsAppService{sessions: views}}} {
		t.Run(path.name, func(t *testing.T) {
			appService = path.service
			for _, tc := range []struct {
				name string
				args []string
				ids  []string
			}{
				{"limit after content query", []string{"--query", "ＮＥＥＤＬＥ", "--limit", "1"}, []string{body.ID}},
				{"metadata first", []string{"--query=needle", "--all", "--full"}, []string{archived.ID, body.ID}},
				{"combined filters", []string{"--query=needle", "--all", "--running", "--client=codex", "--dir", root, "--parent=" + body.ParentID, "--health=ready", "--limit=1"}, []string{body.ID}},
				{"running excludes archived", []string{"--query=needle", "--all", "--running"}, []string{body.ID}},
				{"wrong client", []string{"--query=needle", "--all", "--client=claude"}, nil},
				{"wrong directory", []string{"--query=needle", "--dir", home.Home}, nil},
				{"wrong parent", []string{"--query=needle", "--parent=" + archived.ID}, nil},
				{"wrong health", []string{"--query=needle", "--health=needs_review", "--full"}, nil},
				{"blank", []string{"--query", " \t\u3000", "--limit=1"}, []string{miss.ID}},
				{"empty equals", []string{"--query=", "--limit=1"}, []string{miss.ID}},
			} {
				t.Run(tc.name, func(t *testing.T) {
					var out bytes.Buffer
					if err := runSessionsCommand(append([]string{"--json"}, tc.args...), &out); err != nil {
						t.Fatal(err)
					}
					var rows []map[string]json.RawMessage
					if err := json.Unmarshal(out.Bytes(), &rows); err != nil || rows == nil {
						t.Fatalf("expected JSON array: %q (%v)", out.String(), err)
					}
					var ids []string
					for _, row := range rows {
						var id string
						if err := json.Unmarshal(row["id"], &id); err != nil {
							t.Fatal(err)
						}
						ids = append(ids, id)
						if id == body.ID {
							key := "model"
							if slices.Contains(tc.args, "--full") {
								key = "codex_status"
							}
							if !bytes.Contains(row[key], []byte(rolloutModel)) {
								t.Errorf("query omitted model from %s: %s", key, row[key])
							}
						}
						for _, key := range []string{"text", "content", "score", "rank", "match_kind", "sources"} {
							if _, ok := row[key]; ok {
								t.Errorf("search added private output field %q", key)
							}
						}
					}
					if !slices.Equal(ids, tc.ids) || strings.Contains(strings.ToLower(out.String()), "private_fixture_body") {
						t.Errorf("got IDs %v, want %v, private text present = %v", ids, tc.ids,
							strings.Contains(strings.ToLower(out.String()), "private_fixture_body"))
					}
				})
			}
		})
	}
	appService = h
	var status bytes.Buffer
	if err := runSessionsCommand([]string{"--json", "--running", "--query=  "}, &status); err != nil || !strings.Contains(status.String(), rolloutModel) {
		t.Fatalf("blank query lost existing rollout status: %v", err)
	}
	const snapshotModel = "saved-fixture-model"
	if err := writeCodexStatusSnapshot(root, codexStatusSnapshot{
		SchemaVersion: codexStatusSnapshotSchemaVersion, WorkspaceID: sessionWorkspaceID(body.session),
		SessionID: body.ID, RunToken: body.RunToken, ThreadID: contentTestConversation,
		Model: &codexStatusModelSnapshot{ID: snapshotModel},
	}); err != nil {
		t.Fatal(err)
	}
	status.Reset()
	if err := runSessionsCommand([]string{"--json", "--running", "--query=needle"}, &status); err != nil || !strings.Contains(status.String(), snapshotModel) {
		t.Fatalf("query omitted existing status snapshot: %v", err)
	}
	for _, args := range [][]string{{"--query"}, {"--query", "--json"}, {"--query", "-h"}} {
		if err := runSessionsCommand(args, io.Discard); err == nil || err.Error() != "--query requires a value" {
			t.Errorf("expected missing query error for %v, got %v", args, err)
		}
	}
	var help bytes.Buffer
	if err := runSessionsCommand([]string{"--help"}, &help); err != nil || !strings.Contains(help.String(), "--query TEXT") {
		t.Fatalf("query help missing: %v", err)
	}
}

func TestSessionsCLIQueryHydrationOrder(t *testing.T) {
	views := []sessionView{
		{session: session{ID: "miss", Name: "unrelated", CLI: "codex"}},
		{session: session{ID: "lower-score", Name: "zz needle with extra text", CLI: "codex"}},
		{session: session{ID: "top-score", Name: "needle", CLI: "codex"}},
		{session: session{ID: "other-client", Name: "needle", CLI: "agy"}},
	}
	for _, tc := range []struct {
		name, health, want string
		hydrated           []string
	}{
		{"rank and limit before hydration", "", "top-score", []string{"top-score"}},
		{"health before rank and limit", "ready", "lower-score", []string{"miss", "lower-score", "top-score"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var hydrated []string
			got := filterSessionViews(context.Background(), views, sessionListFilter{Query: "needle", Client: "codex", Health: tc.health, Limit: 1},
				func(v sessionView) sessionView {
					hydrated = append(hydrated, v.ID)
					v.Health = "ready"
					if v.ID == "top-score" {
						v.Health = "needs_review"
					}
					v.CodexStatus = &codexStatusSnapshot{Model: &codexStatusModelSnapshot{ID: "hydrated-model"}}
					return v
				})
			if !slices.Equal(hydrated, tc.hydrated) {
				t.Errorf("hydrated %v, want %v", hydrated, tc.hydrated)
			}
			if len(got) != 1 || got[0].ID != tc.want || sessionDisplayModel(got[0]) != "hydrated-model" {
				t.Fatalf("expected hydrated result %q, got %v", tc.want, got)
			}
		})
	}
}

func TestShowCLISummaryJSONAndHelp(t *testing.T) {
	now := time.Now().UTC()
	id := "dddddddddddddddddddddddddddddddd"
	saved := herdrIdentity{Source: "herdr:agy", Agent: agyClient, Kind: "id", Value: "11111111-1111-4111-8111-111111111111"}
	conflict := herdrIdentity{Source: "herdr:agy", Agent: agyClient, Kind: "id", Value: "22222222-2222-4222-8222-222222222222"}
	live := saved
	conflictAt := now.Add(-3 * time.Minute)

	orig := appService
	appService = &fakeAccountsAppService{
		sessions: []sessionView{{
			session: session{
				ID:               id,
				Name:             "agy-main",
				CLI:              agyClient,
				Mode:             "local",
				WorkingDirectory: "/tmp/work",
				HerdrPane:        "w2:p1",
				Conversation: &conversationEvidence{
					Reference:            saved,
					ConflictingReference: &conflict,
					ObservedAt:           now.Add(-20 * time.Minute),
					ConflictAt:           &conflictAt,
					Status:               "conflict",
					Provenance:           "herdr-pane-observation",
				},
			},
			Running: true,
			Status:  "Idle",
			Health:  "needs_review",
			Reason:  "Conversation identity conflicts with the saved record.",
			Runtime: runtimeObservation{Presence: "observed", Activity: "idle", Reference: &live},
		}},
	}
	defer func() { appService = orig }()

	// --help exits cleanly without calling appService.Get("--help").
	var out bytes.Buffer
	if err := runShowCommand([]string{"--help"}, &out); err != nil || !strings.Contains(out.String(), "usage: show") {
		t.Fatalf("show --help failed: %v %q", err, out.String())
	}

	// Default output is structured human-readable text.
	out.Reset()
	if err := runShowCommand([]string{id}, &out); err != nil {
		t.Fatalf("show text failed: %v", err)
	}
	txt := out.String()
	for _, want := range []string{"Runtime (Live)", "Live ID      " + live.Value, "Saved ID     " + saved.Value, "Conflict ID  " + conflict.Value, "Conflict At  " + conflictAt.UTC().Format(time.RFC3339), "Action Hint"} {
		if !strings.Contains(txt, want) {
			t.Fatalf("show summary missing %q:\n%s", want, txt)
		}
	}

	// Both flag orders work for --json.
	for _, args := range [][]string{{"--json", id}, {id, "--json"}} {
		out.Reset()
		if err := runShowCommand(args, &out); err != nil {
			t.Fatalf("show %v failed: %v", args, err)
		}
		var view sessionView
		if err := json.Unmarshal(out.Bytes(), &view); err != nil {
			t.Fatalf("show %v did not emit valid JSON: %v\n%s", args, err, out.String())
		}
		if view.ID != id || view.Conversation.ConflictingReference == nil || view.Conversation.ConflictingReference.Value != conflict.Value {
			t.Fatalf("unexpected show --json payload: %+v", view)
		}
	}
}

func TestReassociateShortcutsAcceptObservedAndOccupancyGuard(t *testing.T) {
	b := newTestBridge(t)
	for _, e := range b.env {
		if k, v, ok := strings.Cut(e, "="); ok {
			t.Setenv(k, v)
		}
	}
	h := harborService{}
	s1, err := h.Create(sessionDraft{Directory: b.project, Connection: "local", Name: "conflict-codex"})
	if err != nil {
		t.Fatal(err)
	}
	savedRef := herdrIdentity{Source: "herdr:codex", Agent: "codex", Kind: "id", Value: "11111111-1111-4111-8111-111111111111"}
	observedRef := herdrIdentity{Source: "herdr:codex", Agent: "codex", Kind: "id", Value: "22222222-2222-4222-8222-222222222222"}
	now := time.Now().UTC()
	s1.Started = true
	s1.Version = 3
	s1.CodexSessionID = savedRef.Value
	s1.ReportedCodexID = observedRef.Value
	s1.Recovery = "needs_review"
	s1.Conversation = &conversationEvidence{
		Reference:            savedRef,
		ObservedReference:    &observedRef,
		ConflictingReference: &observedRef,
		ObservedAt:           now.Add(-5 * time.Minute),
		ConflictAt:           &now,
		Provenance:           "herdr-pane-observation",
		Status:               "conflict",
	}

	// Second active session currently owns observedRef -> --accept-observed MUST be refused!
	s2, err := h.Create(sessionDraft{Directory: b.project, Connection: "local", Name: "active-owner"})
	if err != nil {
		t.Fatal(err)
	}
	s2.Started = true
	s2.Version = 3
	s2.ProcessGroup = syscall.Getpgrp()
	s2.CodexSessionID = observedRef.Value
	s2.Conversation = &conversationEvidence{Reference: observedRef, Status: "observed", Provenance: "herdr-pane-observation", ObservedAt: now}

	if err := withSessions(func(all []session) ([]session, error) {
		for i := range all {
			switch all[i].ID {
			case s1.ID:
				all[i] = s1
			case s2.ID:
				all[i] = s2
			}
		}
		return all, nil
	}); err != nil {
		t.Fatal(err)
	}

	// Active owner blocks accepting observedRef.
	if err := reassociateCommand([]string{"--accept-observed", "--reason", "try switch while busy", "--yes", s1.ID}); err == nil {
		t.Fatal("expected refusal when observed conversation is active in another session")
	}

	// Clear active owner's ProcessGroup -> --accept-observed succeeds and updates target + audit trail.
	if err := withSessions(func(all []session) ([]session, error) {
		for i := range all {
			if all[i].ID == s2.ID {
				all[i].ProcessGroup = 0
			}
		}
		return all, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := reassociateCommand([]string{"--accept-observed", "--reason", "verified newer thread", "--yes", s1.ID}); err != nil {
		t.Fatalf("expected --accept-observed to succeed: %v", err)
	}
	updated, err := getSession(s1.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Conversation == nil || updated.Conversation.Reference != observedRef || updated.CodexSessionID != observedRef.Value || updated.Recovery != "ready" {
		t.Fatalf("unexpected record after --accept-observed: %+v", updated)
	}
	if updated.Conversation.ConflictingReference != nil || updated.Conversation.ConflictAt != nil || updated.ReportedCodexID != "" {
		t.Fatalf("conflict fields were not cleared: %+v", updated.Conversation)
	}
	if strings.Contains(updated.IdentityWarning, "--development-query") {
		t.Fatalf("obsolete --development-query still present in warning: %q", updated.IdentityWarning)
	}
	if len(updated.Reassociations) != 1 || !updated.Reassociations[0].Accepted {
		t.Fatalf("missing audit trail: %+v", updated.Reassociations)
	}

	// Once conflict is resolved, --accept-observed must fail.
	if err := reassociateCommand([]string{"--accept-observed", "--reason", "no conflict anymore", "--yes", s1.ID}); err == nil {
		t.Fatal("expected --accept-observed to fail when session has no conflict")
	}
	// --keep-saved still works cleanly on non-conflicting saved record.
	if err := reassociateCommand([]string{"--keep-saved", "--reason", "reconfirm saved", "--yes", s1.ID}); err != nil {
		t.Fatalf("expected --keep-saved to succeed: %v", err)
	}
}

func TestAccountsCLIListUsageMergeAndSwitchGuards(t *testing.T) {
	pID := "11111111111111111111111111111111"
	cID := "22222222222222222222222222222222"
	sID := "33333333333333333333333333333333"
	binding := profileBinding{ProfileID: pID, Client: "codex", EnvironmentID: cID}
	used100 := 100.0
	used30 := 30.0
	used10 := 10.0

	fake := &fakeAccountsAppService{
		profiles: []profile{{
			ID:      pID,
			Name:    "coding",
			Kind:    profileIsolated,
			Clients: []profileClientHome{{ID: cID, Client: "codex", Home: "/tmp/codex"}},
		}},
		sessions: []sessionView{{
			session: session{ID: sID, Name: "worker-1", CLI: "codex", Profile: &binding},
		}},
		inspectRes: profileAccountResult{
			Profile:     binding,
			ProfileName: "coding",
			State:       "selected",
			Selected:    "acct-a",
			Accounts: []savedCodexAccount{
				{Key: "acct-a", Alias: "main", Email: "a@example.com", Plan: "pro", Active: true},
				{Key: "acct-b", Alias: "backup", Email: "b@example.com", Plan: "pro", Active: false},
				{Key: "acct-c", Alias: "stale", Email: "c@example.com", Plan: "plus", Active: false},
			},
		},
		usageRes: profileAccountResult{
			Accounts: []savedCodexAccount{
				{
					Key: "acct-a",
					Usage: &savedAccountUsage{
						Source:  "api",
						Primary: &savedUsageWindow{UsedPercent: &used100, Minutes: 300, ResetsAt: 1796170000},
						Refresh: savedUsageRefresh{Status: "ok", HTTPStatus: 200},
					},
				},
				{
					Key: "acct-b",
					Usage: &savedAccountUsage{
						Source:    "api",
						Primary:   &savedUsageWindow{UsedPercent: &used30, Minutes: 300},
						Secondary: &savedUsageWindow{UsedPercent: &used10, Minutes: 10080},
						Refresh:   savedUsageRefresh{Status: "ok", HTTPStatus: 200},
					},
				},
				{
					Key: "acct-c",
					Usage: &savedAccountUsage{
						Source:  "cache",
						Primary: &savedUsageWindow{UsedPercent: &used10, Minutes: 300},
						Refresh: savedUsageRefresh{Status: "http_401", HTTPStatus: 401},
					},
				},
			},
		},
	}

	orig := appService
	appService = fake
	defer func() { appService = orig }()

	// 1. accounts list --session <ID> --usage --json merges by key and honors usage.current().
	var out bytes.Buffer
	if err := runAccountsCommand([]string{"list", "--session", sID, "--usage", "--json"}, &out); err != nil {
		t.Fatalf("accounts list --usage failed: %v", err)
	}
	if !fake.usageCalled || fake.lastInspectReq.sessionID != sID {
		t.Fatal("expected inspection and usage for the selected session")
	}
	var listOut accountListOutput
	if err := json.Unmarshal(out.Bytes(), &listOut); err != nil {
		t.Fatalf("invalid accounts list JSON: %v\n%s", err, out.String())
	}
	if len(listOut.Accounts) != 3 {
		t.Fatalf("expected 3 accounts, got %+v", listOut.Accounts)
	}
	if !*listOut.Accounts[0].UsageAvailable || !listOut.Accounts[0].QuotaExhausted || listOut.Accounts[0].Rem5h == nil || *listOut.Accounts[0].Rem5h != 0 {
		t.Fatalf("acct-a should be fresh & exhausted: %+v", listOut.Accounts[0])
	}
	if !*listOut.Accounts[1].UsageAvailable || listOut.Accounts[1].QuotaExhausted || listOut.Accounts[1].Rem5h == nil || *listOut.Accounts[1].Rem5h != 70 {
		t.Fatalf("acct-b should be fresh with 70%% remaining: %+v", listOut.Accounts[1])
	}
	if listOut.Accounts[2].UsageAvailable == nil || *listOut.Accounts[2].UsageAvailable || listOut.Accounts[2].Rem5h != nil || listOut.Accounts[2].RefreshStatus != "http_401" || listOut.Accounts[2].UsageHTTPStatus != 401 {
		t.Fatalf("acct-c failed refresh must emit explicit usage_available=false: %+v", listOut.Accounts[2])
	}
	// Verify raw JSON explicitly includes `"usage_available":false` on failed refresh.
	if !strings.Contains(out.String(), `"usage_available":false`) {
		t.Fatalf("expected explicit usage_available:false in serialized JSON:\n%s", out.String())
	}
	// Tiny positive remaining (99.96% used -> 0.04% remaining) must NOT round to exhausted=true.
	used9996 := 99.96
	tinyEntry := buildAccountCLIEntry(savedCodexAccount{
		Key: "acct-tiny",
		Usage: &savedAccountUsage{
			Source:  "api",
			Primary: &savedUsageWindow{UsedPercent: &used9996, Minutes: 300},
			Refresh: savedUsageRefresh{Status: "ok", HTTPStatus: 200},
		},
	}, true)
	if tinyEntry.QuotaExhausted {
		t.Fatalf("positive remainder 0.04%% must not be marked quota_exhausted: %+v", tinyEntry)
	}
	tinyRaw, _ := json.Marshal(tinyEntry)
	if strings.Contains(string(tinyRaw), `"quota_exhausted":true`) {
		t.Fatalf("unexpected quota_exhausted in serialized JSON: %s", tinyRaw)
	}

	// Unbound current Codex session must fail explicitly instead of silently falling through.
	unboundID := "99999999999999999999999999999999"
	fake.sessions = append(fake.sessions, sessionView{session: session{ID: unboundID, Name: "legacy-unbound", CLI: "codex"}})
	t.Setenv("AGENT_HARBOR_SESSION_ID", unboundID)
	if _, _, err := resolveCodexAccountBinding("", "", true); err == nil || !strings.Contains(err.Error(), "no bound Codex Profile") {
		t.Fatalf("expected explicit refusal for unbound current Codex session, got: %v", err)
	}
	t.Setenv("AGENT_HARBOR_SESSION_ID", "")

	// 2. accounts switch requires explicit --profile/--session and --yes.
	if err := runAccountsCommand([]string{"switch", "acct-b", "--yes"}, &out); err == nil {
		t.Fatal("expected switch without --profile/--session to fail")
	}
	if err := runAccountsCommand([]string{"switch", "--profile", pID, "acct-b"}, &out); err == nil {
		t.Fatal("expected switch without --yes to fail")
	}

	// 3. Busy sessions block switch and emit structured JSON with all busy sessions.
	fake.switchErr = &accountTurnPending{
		name: "worker-1",
		busy: []accountBusySession{
			{ID: sID, Name: "worker-1", State: "working"},
			{ID: "44444444444444444444444444444444", Name: "worker-2", State: "blocked"},
		},
	}
	out.Reset()
	err := runAccountsCommand([]string{"switch", "--session", sID, "acct-b", "--yes", "--json"}, &out)
	if err == nil {
		t.Fatal("expected busy sessions error on switch")
	}
	var blockedOut accountSwitchOutput
	if jsonErr := json.Unmarshal(out.Bytes(), &blockedOut); jsonErr != nil {
		t.Fatalf("expected structured blocked JSON, got %v: %q", jsonErr, out.String())
	}
	if blockedOut.Switched || len(blockedOut.BusySessions) != 2 {
		t.Fatalf("unexpected blocked switch JSON: %+v", blockedOut)
	}

	// 4. Clean switch emits per-pane outcomes including switched vs not confirmed.
	fake.switchErr = nil
	fake.switchRes = profileAccountResult{
		Profile:     binding,
		ProfileName: "coding",
		State:       "selected",
		Selected:    "acct-b",
		Accounts:    []savedCodexAccount{{Key: "acct-b", Alias: "backup", Active: true, Plan: "pro"}},
		Sessions: []accountSessionOutcome{
			{ID: sID, Name: "worker-1", State: "switched", Detail: "Selected login verified in this window."},
			{ID: "55555555555555555555555555555555", Name: "worker-2", State: "not confirmed", Detail: "No reachable owned App Server."},
		},
	}
	out.Reset()
	if err := runAccountsCommand([]string{"switch", "--session", sID, "acct-b", "--yes", "--json"}, &out); err != nil {
		t.Fatalf("expected switch to succeed: %v", err)
	}
	var okOut accountSwitchOutput
	if err := json.Unmarshal(out.Bytes(), &okOut); err != nil {
		t.Fatal(err)
	}
	if !okOut.Switched || okOut.Selected != "acct-b" || len(okOut.Sessions) != 2 || okOut.Sessions[0].State != "switched" || okOut.Sessions[1].State != "not confirmed" {
		t.Fatalf("unexpected switch output: %+v", okOut)
	}
}

func TestCloseStoppedPaneBoundedTeardownRaceAndTerminalReuseGuard(t *testing.T) {
	b := newTestBridge(t)
	for _, e := range b.env {
		if k, v, ok := strings.Cut(e, "="); ok {
			t.Setenv(k, v)
		}
	}
	origTimeout, origPoll := stopPaneTeardownTimeout, stopPaneTeardownPoll
	stopPaneTeardownTimeout = 180 * time.Millisecond
	stopPaneTeardownPoll = 25 * time.Millisecond
	defer func() {
		stopPaneTeardownTimeout = origTimeout
		stopPaneTeardownPoll = origPoll
	}()

	var sockSeq atomic.Int32
	startFakeSocket := func(t *testing.T, handler func(method string, call int) (any, *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	})) string {
		t.Helper()
		// Keep unix socket path short (< 104 bytes on macOS).
		shortRoot, err := os.MkdirTemp("/tmp", "ahsp-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(shortRoot) })
		t.Setenv("AGENT_HARBOR_BRIDGE_HOME", shortRoot)
		sockDir := filepath.Join(shortRoot, "herdr")
		if err := os.MkdirAll(sockDir, 0700); err != nil {
			t.Fatal(err)
		}
		sockPath := filepath.Join(sockDir, "s"+string(rune('0'+sockSeq.Add(1)))+".sock")
		ln, err := net.Listen("unix", sockPath)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { ln.Close() })
		var calls atomic.Int32
		go func() {
			for {
				conn, err := ln.Accept()
				if err != nil {
					return
				}
				go func(c net.Conn) {
					defer c.Close()
					sc := bufio.NewScanner(c)
					if !sc.Scan() {
						return
					}
					var req struct {
						ID     string `json:"id"`
						Method string `json:"method"`
					}
					_ = json.Unmarshal(sc.Bytes(), &req)
					n := int(calls.Add(1))
					res, rpcErr := handler(req.Method, n)
					resp := map[string]any{"id": req.ID}
					if rpcErr != nil {
						resp["error"] = rpcErr
					} else {
						resp["result"] = res
					}
					data, _ := json.Marshal(resp)
					_, _ = c.Write(append(data, '\n'))
				}(conn)
			}
		}()
		return sockPath
	}

	notFoundErr := &struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}{Code: "pane_not_found", Message: "pane not found"}

	t.Run("disappears within 250ms returns nil", func(t *testing.T) {
		sock := startFakeSocket(t, func(method string, call int) (any, *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}) {
			if method == "pane.get" && call >= 2 {
				return nil, notFoundErr
			}
			return map[string]any{"pane": map[string]any{"pane_id": "w1:p2", "terminal_id": "term_orig"}}, nil
		})
		s := session{
			ID:                  "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			HerdrSocket:         sock,
			HerdrSocketIdentity: socketIdentity(sock),
			HerdrPane:           "w1:p2",
			HerdrTab:            "w1:t2",
		}
		obs := &runtimeObservation{Terminal: "term_orig"}
		if err := (harborService{}).closeStoppedPane(s, obs, true); err != nil {
			t.Fatalf("expected nil when pane disappears within teardown window, got %v", err)
		}
	})

	t.Run("reused terminal fails immediately", func(t *testing.T) {
		sock := startFakeSocket(t, func(method string, call int) (any, *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}) {
			return map[string]any{"pane": map[string]any{"pane_id": "w1:p2", "terminal_id": "term_NEW"}}, nil
		})
		s := session{
			ID:                  "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
			HerdrSocket:         sock,
			HerdrSocketIdentity: socketIdentity(sock),
			HerdrPane:           "w1:p2",
			HerdrTab:            "w1:t2",
		}
		obs := &runtimeObservation{Terminal: "term_orig"}
		start := time.Now()
		err := (harborService{}).closeStoppedPane(s, obs, true)
		if err == nil {
			t.Fatal("expected error when pane terminal_id changed")
		}
		if time.Since(start) > 150*time.Millisecond {
			t.Fatalf("reused terminal should fail immediately, took %v", time.Since(start))
		}
	})

	t.Run("still alive past deadline fails within bounded time", func(t *testing.T) {
		sock := startFakeSocket(t, func(method string, call int) (any, *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}) {
			return map[string]any{"pane": map[string]any{"pane_id": "w1:p2", "terminal_id": "term_orig"}}, nil
		})
		s := session{
			ID:                  "cccccccccccccccccccccccccccccccc",
			HerdrSocket:         sock,
			HerdrSocketIdentity: socketIdentity(sock),
			HerdrPane:           "w1:p2",
			HerdrTab:            "w1:t2",
		}
		obs := &runtimeObservation{Terminal: "term_orig"}
		start := time.Now()
		err := (harborService{}).closeStoppedPane(s, obs, true)
		if err == nil {
			t.Fatal("expected error when pane stays alive past deadline")
		}
		if elapsed := time.Since(start); elapsed > 600*time.Millisecond {
			t.Fatalf("retry exceeded bounded deadline: took %v", elapsed)
		}
	})
}

func TestReassociateShortcutsRejectMalformedCodexObservedAndConflictingKeepSaved(t *testing.T) {
	b := newTestBridge(t)
	for _, e := range b.env {
		if k, v, ok := strings.Cut(e, "="); ok {
			t.Setenv(k, v)
		}
	}
	h := harborService{}
	s, err := h.Create(sessionDraft{Directory: b.project, Connection: "local", Name: "malformed-codex"})
	if err != nil {
		t.Fatal(err)
	}
	savedRef := herdrIdentity{Source: "herdr:codex", Agent: "codex", Kind: "id", Value: "11111111-1111-4111-8111-111111111111"}
	badObserved := herdrIdentity{Source: "herdr:codex", Agent: "codex", Kind: "id", Value: "not-a-valid-uuid"}
	now := time.Now().UTC()
	s.Started = true
	s.Version = 3
	s.CodexSessionID = savedRef.Value
	s.Recovery = "needs_review"
	s.Conversation = &conversationEvidence{
		Reference:            savedRef,
		ObservedReference:    &badObserved,
		ConflictingReference: &badObserved,
		ObservedAt:           now.Add(-5 * time.Minute),
		ConflictAt:           &now,
		Provenance:           "herdr-pane-observation",
		Status:               "conflict",
	}
	if err := withSessions(func(all []session) ([]session, error) {
		all[0] = s
		return all, nil
	}); err != nil {
		t.Fatal(err)
	}

	// Malformed observed Codex ID must be rejected by --accept-observed AND at write boundary.
	if err := reassociateCommand([]string{"--accept-observed", "--reason", "bad id", "--yes", s.ID}); err == nil {
		t.Fatal("expected --accept-observed to reject non-UUID Codex reference")
	}
	if _, err := reassociateRecord(sessionApproval{Session: s, AcceptObservedConflict: true, Confirmed: true}, badObserved, "bad id"); err == nil {
		t.Fatal("expected reassociateRecord write boundary to reject non-UUID Codex reference")
	}

	// Disagreeing Codex conflict evidence (CodexSessionID != Conversation.Reference) must propagate recoveryCandidates error in --keep-saved.
	disagree := s
	disagree.ReportedCodexID = "22222222-2222-4222-8222-222222222222"
	disagree.Conversation = &conversationEvidence{
		Reference:            savedRef,
		ObservedReference:    &herdrIdentity{Source: "herdr:codex", Agent: "codex", Kind: "id", Value: "33333333-3333-4333-8333-333333333333"},
		ConflictingReference: &herdrIdentity{Source: "herdr:codex", Agent: "codex", Kind: "id", Value: "33333333-3333-4333-8333-333333333333"},
		Status:               "conflict",
	}
	if _, err := resolveReassociateShortcutRef(disagree, true, false); err == nil {
		t.Fatal("expected --keep-saved to propagate recoveryCandidates disagreement error")
	}
}

func TestCloseStoppedPaneReusedTerminalNeverClosedWhenPreviousPaneSucceeds(t *testing.T) {
	shortRoot, err := os.MkdirTemp("/tmp", "ahreuse-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(shortRoot) })
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", shortRoot)
	if err := withSessions(func(all []session) ([]session, error) { return all, nil }); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(shortRoot, "herdr"), 0700); err != nil {
		t.Fatal(err)
	}
	// Write a fake herdr CLI whose PreviousPane commands succeed on a REUSED terminal_id
	// and log if `pane close` is ever called.
	closeLog := filepath.Join(shortRoot, "close-called.txt")
	fakeHerdr := filepath.Join(shortRoot, "fake-herdr")
	script := `#!/bin/sh
case "$*" in
  *"pane get"*)
    echo '{"result":{"pane":{"pane_id":"w1:p2","terminal_id":"term_NEW","tab_id":"w1:t2","agent":null}}}'
    ;;
  *"tab list"*)
    echo '{"result":{"tabs":[{"tab_id":"w1:t2","label":"my-sess"}]}}'
    ;;
  *"pane process-info"*)
    echo '{"result":{"process_info":{"pane_id":"w1:p2","shell_pid":1234,"foreground_processes":[{"pid":1234,"name":"zsh"}]}}}'
    ;;
  *"pane close"*)
    echo "CLOSED" > "` + closeLog + `"
    echo '{"result":{"ok":true}}'
    ;;
  *)
    exit 1
    ;;
esac
`
	if err := os.WriteFile(fakeHerdr, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_HARBOR_HERDR_BIN", fakeHerdr)

	sockPath := filepath.Join(shortRoot, "herdr", "s.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				sc := bufio.NewScanner(c)
				if !sc.Scan() {
					return
				}
				var req struct {
					ID string `json:"id"`
				}
				_ = json.Unmarshal(sc.Bytes(), &req)
				resp, _ := json.Marshal(map[string]any{
					"id":     req.ID,
					"result": map[string]any{"pane": map[string]any{"pane_id": "w1:p2", "terminal_id": "term_NEW"}},
				})
				_, _ = c.Write(append(resp, '\n'))
			}(conn)
		}
	}()

	s := session{
		ID:                  "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		Name:                "my-sess",
		CLI:                 "codex",
		Mode:                "local",
		WorkingDirectory:    shortRoot,
		HerdrSocket:         sockPath,
		HerdrSocketIdentity: socketIdentity(sockPath),
		HerdrPane:           "w1:p2",
		HerdrTab:            "w1:t2",
	}
	if err := withSessions(func(all []session) ([]session, error) {
		return []session{s}, nil
	}); err != nil {
		t.Fatal(err)
	}
	s, err = getSession(s.ID)
	if err != nil {
		t.Fatal(err)
	}

	err = (harborService{}).closeStoppedPane(s, &runtimeObservation{Terminal: "term_orig"}, true)
	if err == nil || !strings.Contains(err.Error(), "previous pane changed while stopping") {
		t.Fatalf("expected reused terminal refusal, got: %v", err)
	}
	if _, statErr := os.Stat(closeLog); !os.IsNotExist(statErr) {
		t.Fatal("pane close was called on a reused replacement terminal!")
	}
}

func TestCheckManagedSessionsIdleReportsBusyRosterAlongsideUnverifiedWindow(t *testing.T) {
	shortRoot, err := os.MkdirTemp("/tmp", "ahidle-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(shortRoot) })
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", shortRoot)
	if err := withSessions(func(all []session) ([]session, error) { return all, nil }); err != nil {
		t.Fatal(err)
	}
	sockDir := filepath.Join(shortRoot, "herdr")
	if err := os.MkdirAll(sockDir, 0700); err != nil {
		t.Fatal(err)
	}
	sockPath := filepath.Join(sockDir, "herdr.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				sc := bufio.NewScanner(c)
				if !sc.Scan() {
					return
				}
				var req struct {
					ID     string `json:"id"`
					Method string `json:"method"`
				}
				_ = json.Unmarshal(sc.Bytes(), &req)
				resp, _ := json.Marshal(map[string]any{
					"id":     req.ID,
					"result": map[string]any{"agents": []any{}},
				})
				_, _ = c.Write(append(resp, '\n'))
			}(conn)
		}
	}()
	t.Setenv("HERDR_SOCKET_PATH", sockPath)

	// Session 1: active ProcessGroup with no matching Herdr agent (unverified window).
	// Session 2: launch lock held (sessionLaunchPending == true -> starting).
	s1 := session{
		ID:           "11111111111111111111111111111111",
		Name:         "Unverified Pane",
		CLI:          "codex",
		Mode:         "local",
		ProcessGroup: syscall.Getpgrp(),
	}
	now := time.Now().UTC()
	s2 := session{
		ID:            "22222222222222222222222222222222",
		Name:          "Starting Pane",
		CLI:           "codex",
		Mode:          "local",
		Started:       true,
		LastStartedAt: &now,
	}
	lock, err := lockSession(s2.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()

	_, err = checkManagedSessionsIdle(context.Background(), []session{s1, s2}, "the Profile login was not changed")
	var pending *accountTurnPending
	if !errors.As(err, &pending) {
		t.Fatalf("expected *accountTurnPending preserving busy roster alongside unverified window, got: %v", err)
	}
	if len(pending.busy) != 1 || pending.busy[0].ID != s2.ID || pending.busy[0].State != "starting" {
		t.Fatalf("missing busy starting session in pending.busy: %+v", pending.busy)
	}
	if !strings.Contains(pending.Error(), "Herdr could not verify window activity") {
		t.Fatalf("expected unverified window detail alongside busy session, got: %q", pending.Error())
	}
}

func TestGetPopulatesRuntimeInstanceForNeverStartedSessionWithLiveHerdr(t *testing.T) {
	shortRoot, err := os.MkdirTemp("/tmp", "ahget-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(shortRoot) })
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", shortRoot)
	if err := withSessions(func(all []session) ([]session, error) { return all, nil }); err != nil {
		t.Fatal(err)
	}
	sockDir := filepath.Join(shortRoot, "herdr")
	if err := os.MkdirAll(sockDir, 0700); err != nil {
		t.Fatal(err)
	}
	sockPath := filepath.Join(sockDir, "herdr.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				sc := bufio.NewScanner(c)
				if !sc.Scan() {
					return
				}
				var req struct {
					ID string `json:"id"`
				}
				_ = json.Unmarshal(sc.Bytes(), &req)
				resp, _ := json.Marshal(map[string]any{
					"id":     req.ID,
					"result": map[string]any{"agents": []any{}},
				})
				_, _ = c.Write(append(resp, '\n'))
			}(conn)
		}
	}()
	t.Setenv("HERDR_SOCKET_PATH", sockPath)

	s := session{
		ID:               "1234567890abcdef1234567890abcdef",
		Name:             "never-started",
		CLI:              "codex",
		Mode:             "local",
		WorkingDirectory: shortRoot,
		Started:          false,
	}
	if err := withSessions(func(all []session) ([]session, error) {
		return []session{s}, nil
	}); err != nil {
		t.Fatal(err)
	}

	view, err := (harborService{}).Get(s.ID)
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	wantInstance := socketIdentity(sockPath)
	if view.Runtime.Instance != wantInstance || view.Runtime.SnapshotAt.IsZero() {
		t.Fatalf("Get missed live Herdr instance for never-started session: got %+v want instance %q", view.Runtime, wantInstance)
	}
	if err := validateApprovalRuntime(sessionApproval{Session: view.session, Observation: &view.Runtime, Confirmed: true}); err != nil {
		t.Fatalf("validateApprovalRuntime rejected never-started session from Get as stale: %v", err)
	}
}

func TestRecoveryCandidatesRejectsMalformedLegacyReportedCodexID(t *testing.T) {
	s := session{
		ID:              "abcdefabcdefabcdefabcdefabcdefab",
		CLI:             "codex",
		CodexSessionID:  "11111111-1111-4111-8111-111111111111",
		ReportedCodexID: "not-a-uuid",
		Recovery:        "needs_review",
	}
	if ref := sessionConflictingReference(s); ref != nil {
		t.Fatalf("malformed ReportedCodexID should not produce conflict reference: %+v", ref)
	}
	if _, err := recoveryCandidates(s); err == nil {
		t.Fatal("expected recoveryCandidates to reject malformed legacy ReportedCodexID")
	}
}

func TestCloseStoppedPaneReplacementThenDisappearanceAndStalledRPC(t *testing.T) {
	origTimeout, origPoll := stopPaneTeardownTimeout, stopPaneTeardownPoll
	stopPaneTeardownTimeout = 150 * time.Millisecond
	stopPaneTeardownPoll = 25 * time.Millisecond
	defer func() {
		stopPaneTeardownTimeout = origTimeout
		stopPaneTeardownPoll = origPoll
	}()

	t.Run("replacement terminal observed in failed PreviousPane then disappears still fails", func(t *testing.T) {
		shortRoot, err := os.MkdirTemp("/tmp", "ahrepdis-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(shortRoot) })
		t.Setenv("AGENT_HARBOR_BRIDGE_HOME", shortRoot)
		if err := withSessions(func(all []session) ([]session, error) { return all, nil }); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(shortRoot, "herdr"), 0700); err != nil {
			t.Fatal(err)
		}
		// Fake herdr CLI: PreviousPane captures term_NEW, then fails foreground check (has other foreground work).
		fakeHerdr := filepath.Join(shortRoot, "fake-herdr")
		script := `#!/bin/sh
case "$*" in
  *"pane get"*)
    echo '{"result":{"pane":{"pane_id":"w1:p2","terminal_id":"term_NEW","tab_id":"w1:t2","agent":null}}}'
    ;;
  *"tab list"*)
    echo '{"result":{"tabs":[{"tab_id":"w1:t2","label":"my-sess"}]}}'
    ;;
  *"pane process-info"*)
    echo '{"result":{"process_info":{"pane_id":"w1:p2","shell_pid":1234,"foreground_processes":[{"pid":5678,"name":"vim"}]}}}'
    ;;
  *)
    exit 1
    ;;
esac
`
		if err := os.WriteFile(fakeHerdr, []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("AGENT_HARBOR_HERDR_BIN", fakeHerdr)

		// Socket returns pane_not_found right after (replacement terminal vanished).
		sockPath := filepath.Join(shortRoot, "herdr", "s.sock")
		ln, err := net.Listen("unix", sockPath)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { ln.Close() })
		go func() {
			for {
				conn, err := ln.Accept()
				if err != nil {
					return
				}
				go func(c net.Conn) {
					defer c.Close()
					sc := bufio.NewScanner(c)
					if !sc.Scan() {
						return
					}
					var req struct {
						ID string `json:"id"`
					}
					_ = json.Unmarshal(sc.Bytes(), &req)
					resp, _ := json.Marshal(map[string]any{
						"id":    req.ID,
						"error": map[string]any{"code": "pane_not_found", "message": "pane not found"},
					})
					_, _ = c.Write(append(resp, '\n'))
				}(conn)
			}
		}()

		s := session{
			ID:                  "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			Name:                "my-sess",
			CLI:                 "codex",
			Mode:                "local",
			WorkingDirectory:    shortRoot,
			HerdrSocket:         sockPath,
			HerdrSocketIdentity: socketIdentity(sockPath),
			HerdrPane:           "w1:p2",
			HerdrTab:            "w1:t2",
		}
		if err := withSessions(func(all []session) ([]session, error) { return []session{s}, nil }); err != nil {
			t.Fatal(err)
		}
		s, err = getSession(s.ID)
		if err != nil {
			t.Fatal(err)
		}
		err = (harborService{}).closeStoppedPane(s, &runtimeObservation{Terminal: "term_orig"}, true)
		if err == nil || !strings.Contains(err.Error(), "previous pane changed while stopping") {
			t.Fatalf("expected reuse refusal even after disappearance, got: %v", err)
		}
	})

	t.Run("stalled pane.get RPC is bounded by shared deadline", func(t *testing.T) {
		shortRoot, err := os.MkdirTemp("/tmp", "ahstall-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(shortRoot) })
		t.Setenv("AGENT_HARBOR_BRIDGE_HOME", shortRoot)
		if err := withSessions(func(all []session) ([]session, error) { return all, nil }); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(shortRoot, "herdr"), 0700); err != nil {
			t.Fatal(err)
		}
		// Force PreviousPane CLI failure fast, then stall the socket RPC for 1.5s.
		t.Setenv("AGENT_HARBOR_HERDR_BIN", "/nonexistent-herdr-bin")
		sockPath := filepath.Join(shortRoot, "herdr", "s.sock")
		ln, err := net.Listen("unix", sockPath)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { ln.Close() })
		go func() {
			for {
				conn, err := ln.Accept()
				if err != nil {
					return
				}
				go func(c net.Conn) {
					defer c.Close()
					time.Sleep(1500 * time.Millisecond)
				}(conn)
			}
		}()

		s := session{
			ID:                  "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
			Name:                "stalled",
			CLI:                 "codex",
			Mode:                "local",
			WorkingDirectory:    shortRoot,
			HerdrSocket:         sockPath,
			HerdrSocketIdentity: socketIdentity(sockPath),
			HerdrPane:           "w1:p2",
			HerdrTab:            "w1:t2",
		}
		if err := withSessions(func(all []session) ([]session, error) { return []session{s}, nil }); err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		err = (harborService{}).closeStoppedPane(s, &runtimeObservation{Terminal: "term_orig"}, true)
		if err == nil {
			t.Fatal("expected error on stalled RPC")
		}
		if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
			t.Fatalf("stalled RPC escaped shared deadline: took %v", elapsed)
		}
	})
}

func TestAccountsCLIWeeklyOnlyPrimaryMapsTo7d(t *testing.T) {
	used := 42.0
	entry := buildAccountCLIEntry(savedCodexAccount{
		Key: "acct-weekly-only",
		Usage: &savedAccountUsage{
			Source:  "api",
			Primary: &savedUsageWindow{UsedPercent: &used, Minutes: 10080, ResetsAt: 1796200000},
			Refresh: savedUsageRefresh{Status: "ok", HTTPStatus: 200},
		},
	}, true)
	if entry.Rem5h != nil || entry.Resets5hAt != "" {
		t.Fatalf("weekly-only primary window must NOT populate 5h fields: %+v", entry)
	}
	if entry.Rem7d == nil || *entry.Rem7d != 58 || entry.Resets7dAt == "" {
		t.Fatalf("weekly-only primary window should populate 7d fields (58%%): %+v", entry)
	}
}

func TestCodexMagpieCachedQuotaExpiresAcrossRepeatedRendersDuringOutage(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	tracker := newCodexMagpieTracker("http://127.0.0.1:3437")
	tracker.now = func() time.Time { return now }
	tracker.selectModel(statusLineSelection{thread: "thread-1", model: "prov/model-x"}, time.Time{})
	tracker.IngestRoute("thread-1", magpieStatusRoute{
		ID:    1,
		Kind:  "main",
		Asked: "prov/model-x",
		Model: "prov/model-x",
		Time:  now,
	})
	tracker.SetQuotas([]magpieQuotaCard{{
		Provider: "prov",
		Windows: []magpieQuotaSpan{
			{Label: "5h", UsedPercent: 100, Minutes: 300},
		},
	}})

	// At t0: fresh quota shows exhausted.
	view0 := tracker.Snapshot("thread-1", "prov/model-x")
	snap0 := codexStatusSnapshot{
		UpdatedAt: now,
		Billing:   codexStatusBillingSnapshot{Kind: "magpie_quota", Rem5h: view0.Quota5h, QuotaUpdatedAt: view0.QuotaUpdatedAt},
	}
	if !snap0.QuotaExhaustedAt(now) {
		t.Fatalf("expected fresh 0%% Magpie quota to be exhausted: %+v", snap0.Billing)
	}

	// Simulate a 15-minute refresh outage: no new SetQuotas, but status line re-renders with new UpdatedAt.
	later := now.Add(15 * time.Minute)
	viewLater := tracker.Snapshot("thread-1", "prov/model-x")
	snapLater := codexStatusSnapshot{
		UpdatedAt: later,
		Billing:   codexStatusBillingSnapshot{Kind: "magpie_quota", Rem5h: viewLater.Quota5h, QuotaUpdatedAt: viewLater.QuotaUpdatedAt},
	}
	if snapLater.QuotaExhaustedAt(later) {
		t.Fatalf("stale cached Magpie quota must expire even when status-line UpdatedAt advances: %+v", snapLater.Billing)
	}
}

func TestAccountsCLIRemoveScopeAndJSON(t *testing.T) {
	profileID := strings.Repeat("a", 32)
	sessionID := strings.Repeat("b", 32)
	environmentID := strings.Repeat("c", 32)
	binding := profileBinding{ProfileID: profileID, Client: "codex", EnvironmentID: environmentID}
	key := "user::workspace-b"
	fake := &fakeAccountsAppService{
		profiles: []profile{{ID: profileID, Name: "Coding", Kind: profileIsolated, Clients: []profileClientHome{
			{ID: environmentID, Client: "codex"},
		}}},
		sessions:  []sessionView{{session: session{ID: sessionID, CLI: "codex", Profile: &binding}}},
		removeRes: profileAccountResult{Profile: binding, ProfileName: "Coding", State: "selected", Selected: "user::workspace-a"},
	}
	original := appService
	appService = fake
	t.Cleanup(func() { appService = original })
	var out bytes.Buffer
	for _, args := range [][]string{
		{key, "--yes"},
		{"--profile", profileID, key},
		{"--profile", profileID, "--session", sessionID, key, "--yes"},
		{"--profile", profileID, "--all", "--yes"},
		{"--profile", profileID, "name@example.test", "--yes"},
		{"--profile", profileID, "alias", "--yes"},
		{"--profile", profileID, "1", "--yes"},
		{"--profile", profileID, key, "user::workspace-c", "--yes"},
	} {
		if err := runAccountsCommand(append([]string{"remove"}, args...), &out); err == nil {
			t.Fatalf("invalid removal accepted: %v", args)
		}
	}
	if len(fake.removeRequests) != 0 {
		t.Fatal("invalid removal reached the service")
	}
	for _, scope := range [][]string{{"--profile", profileID}, {"--session", sessionID}} {
		out.Reset()
		args := append(append([]string{"remove"}, scope...), key, "--yes", "--json")
		if err := runAccountsCommand(args, &out); err != nil {
			t.Fatal(err)
		}
		var result map[string]any
		if err := json.Unmarshal(out.Bytes(), &result); err != nil || result["removed"] != true ||
			result["account_key"] != key || result["profile_id"] != profileID ||
			result["state"] != "selected" || result["selected"] != "user::workspace-a" {
			t.Fatalf("unexpected JSON %q: %v", out.String(), err)
		}
	}
	fake.removeRes.Removal = &codexAccountRemoval{
		InRegistry: new(false), SnapshotPresent: new(true), NewActive: new("user::workspace-a"),
		RegistryActiveVerified: true, ErrorCode: "state_uncertain",
	}
	fake.removeErr = errors.New("unlink snapshot: is a directory")
	out.Reset()
	err := runAccountsCommand([]string{"remove", "--session", sessionID, key, "--yes", "--json"}, &out)
	var result map[string]any
	if !errors.Is(err, fake.removeErr) || json.Unmarshal(out.Bytes(), &result) != nil ||
		result["removed"] != false || result["account_key"] != key || result["error"] != fake.removeErr.Error() ||
		result["error_code"] != "state_uncertain" || result["error_message"] != fake.removeErr.Error() ||
		result["in_registry"] != false || result["snapshot_present"] != true ||
		result["new_active_account_key"] != "user::workspace-a" || result["registry_active_verified"] != true {
		t.Fatalf("failure %v returned %q", err, out.String())
	}
	if len(fake.removeRequests) != 3 {
		t.Fatalf("remove retried: %+v", fake.removeRequests)
	}
	for i, req := range fake.removeRequests {
		wantSession := sessionID
		if i == 0 {
			wantSession = ""
		}
		if req.Profile != binding || req.Selected != key || req.Action != "remove" || req.sessionID != wantSession {
			t.Fatalf("wrong scoped request: %+v", req)
		}
	}
}
