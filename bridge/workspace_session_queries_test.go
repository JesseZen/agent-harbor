package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestWorkspaceSessionQueriesUseOwnedServiceAndSocket(t *testing.T) {
	_, root, home := backupRestoreFixture(t)
	if err := ensureHome(root); err != nil {
		t.Fatal(err)
	}
	owned := startFakeHerdrServer(t, root)
	owned.setAgents([]herdrAgent{{Pane: "owned:p1", Tab: "owned:t1", Client: "codex", Name: "Owned agent", Activity: "idle"}})
	foreign := startFakeHerdrServer(t, filepath.Join(backupTestDir(t), "foreign"))
	foreign.setAgents([]herdrAgent{{Pane: "foreign:p1", Client: "codex", Name: "Foreign agent", Activity: "idle"}})
	t.Setenv("HERDR_SOCKET_PATH", foreign.socket)

	createTime := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	editTime := createTime.Add(time.Hour)
	record := session{
		Version: 3, ID: strings.Repeat("a", 32), Name: "Saved session", CLI: "codex",
		WorkingDirectory: home, Mode: "local", CreatedAt: createTime, MetadataUpdatedAt: &editTime,
	}
	record.Reassociations = []reassociationDecision{{Original: json.RawMessage(`{
		"working_directory": "/fixture"
	}`), At: createTime, Reason: "fixture review"}}

	if err := withSessions(func([]session) ([]session, error) { return []session{record}, nil }); err != nil {
		t.Fatal(err)
	}
	socket := startWorkspaceRestoreTestAPI(t, root, harborService{})
	ctx := t.Context()

	// An ordinary CLI with no ambient socket should see the workspace's owned
	// default, even if the service was launched with a foreign ambient socket.
	var reply workspaceSessionReply
	if err := callWorkspaceEndpoint(ctx, socket, workspaceSessionQueryEndpoint, "", workspaceSessionQuery{Interactive: true}, &reply); err != nil {
		t.Fatal(err)
	}
	if reply.Error != "" || len(reply.Views) != 2 || !reply.Views[1].External || reply.Views[1].HerdrSocket != owned.socket {
		t.Fatalf("the service did not select the correct owned runtime: %+v", reply)
	}
	foreignView, err := (workspaceAppService{}).GetContext(ctx, record.ID)
	if err != nil || foreignView.ID != record.ID || foreignView.DiscoveryWarning == "" || foreignView.Runtime.Presence == "observed" {
		t.Fatalf("foreign ambient socket was silently substituted: %+v / %v", foreignView, err)
	}

	t.Setenv("HERDR_SOCKET_PATH", owned.socket)
	workspace := workspaceAppService{}
	views, err := workspace.ListContext(ctx)
	if err != nil || len(views) != 2 || views[0].ID != record.ID || views[1].ID != reply.Views[1].ID {
		t.Fatalf("interactive list did not preserve session IDs across the socket: %+v / %v", views, err)
	}
	detail, err := workspace.GetContext(ctx, views[1].ID)
	if err != nil || !detail.External || detail.HerdrPane != "owned:p1" || detail.Runtime.Instance != socketIdentity(owned.socket) {
		t.Fatalf("interactive detail did not match the external row: %+v / %v", detail, err)
	}
	saved, err := workspace.GetContext(ctx, record.ID)
	if err != nil || !sameSession(record, saved.session) {
		t.Fatalf("the session query invalidated unchanged recovery evidence: %v", err)
	}
	saved.Reassociations[0].Original = json.RawMessage(`{"working_directory":"/changed"}`)
	if sameSession(record, saved.session) {
		t.Fatal("session equality accepted modified recovery evidence")
	}

	if _, err := workspace.GetContext(ctx, strings.Repeat("b", 32)); err == nil || !strings.Contains(err.Error(), "no longer available") {
		t.Fatalf("missing session: %v", err)
	}

	previous := appService
	appService = workspace
	t.Cleanup(func() { appService = previous })
	var out bytes.Buffer
	if err := runSessionsCommand([]string{"--json", "--full", "--dir", home, "--limit", "1"}, &out); err != nil {
		t.Fatal(err)
	}
	var filtered []sessionView
	if err := json.Unmarshal(out.Bytes(), &filtered); err != nil || len(filtered) != 1 || filtered[0].ID != record.ID ||
		filtered[0].MetadataUpdatedAt == nil || !filtered[0].MetadataUpdatedAt.Equal(editTime) {
		t.Fatalf("CLI filtering lost persisted fields: %+v / %v", filtered, err)
	}
	out.Reset()
	if err := runShowCommand([]string{"--json", record.ID}, &out); err != nil {
		t.Fatal(err)
	}
	var shown sessionView
	if err := json.Unmarshal(out.Bytes(), &shown); err != nil || shown.ID != record.ID || !shown.CreatedAt.Equal(createTime) {
		t.Fatalf("CLI detail lost saved identity: %+v / %v", shown, err)
	}
}

type workspaceObservationWait struct {
	context.Context
	waiting chan struct{}
}

func (c workspaceObservationWait) Done() <-chan struct{} {
	close(c.waiting)
	return c.Context.Done()
}

func TestWorkspaceSessionObservationSharesOnlyInflightReads(t *testing.T) {
	var requests atomic.Int32
	firstEntered := make(chan struct{})
	releaseFirst := make(chan struct{})
	release := sync.OnceFunc(func() { close(releaseFirst) })
	t.Cleanup(release)
	socket := startFakeWorkspaceSocket(t, func(method string, _ map[string]any) (any, error) {
		if method != "agent.list" {
			return nil, fmt.Errorf("unexpected Herdr method: %s", method)
		}
		request := requests.Add(1)
		if request == 1 {
			close(firstEntered)
			<-releaseFirst
		}
		return map[string]any{"agents": []herdrAgent{{Pane: "pane", Name: fmt.Sprint(request)}}}, nil
	})
	observer := &workspaceSessionObserver{lifetime: t.Context()}
	firstCtx, cancelFirst := context.WithCancel(t.Context())
	defer cancelFirst()
	first := make(chan error, 1)
	go func() {
		_, _, err := observer.snapshot(firstCtx, socket)
		first <- err
	}()
	select {
	case <-firstEntered:
	case <-time.After(time.Second):
		t.Fatal("first query did not reach Herdr")
	}
	secondCtx := workspaceObservationWait{t.Context(), make(chan struct{})}
	second := make(chan error, 1)
	go func() {
		identity, agents, err := observer.snapshot(secondCtx, socket)
		if err == nil && (identity == "" || len(agents) != 1 || agents[0].Name != "1") {
			err = errors.New("concurrent read did not share the existing observation")
		}
		second <- err
	}()
	select {
	case <-secondCtx.waiting:
	case <-time.After(time.Second):
		t.Fatal("second query did not join the observation")
	}
	cancelFirst()
	if err := <-first; !errors.Is(err, context.Canceled) {
		t.Fatalf("canceling the first query: %v", err)
	}
	release()
	if err := <-second; err != nil {
		t.Fatal(err)
	}
	_, agents, err := observer.snapshot(t.Context(), socket)
	if err != nil || requests.Load() != 2 || len(agents) != 1 || agents[0].Name != "2" {
		t.Fatalf("a later query reused old evidence: %+v / %v", agents, err)
	}
}
