package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

// Synthetic service boundary, real production Update/View. The actual vendor
// processes and SQLite/PTY integration are separate gates, not simulated here.
type mixedLifecycleReader struct{ fakeApplicationService }

func mixedLiveMarker(v previewTarget) string {
	h := sha256.Sum256([]byte(strings.Join([]string{v.id, v.client, v.run, v.instance, v.pane, v.terminal, v.reference.Value}, "|")))
	return fmt.Sprintf("LIVE-%x", h[:6])
}
func (*mixedLifecycleReader) ReadPreview(_ context.Context, target previewTarget) (previewSnapshot, error) {
	// Deliberately completes even if cancelled: cancellation alone must not
	// authorize or prevent publication of a late reply.
	return previewSnapshot{lines: []string{mixedLiveMarker(target)}}, nil
}
func (*mixedLifecycleReader) ReadStoppedPreview(_ context.Context, target stoppedPreviewTarget) (previewSnapshot, bool, error) {
	return previewSnapshot{lines: []string{"STOPPED-" + target.client + "-" + target.run}, capturedAt: time.Unix(728, 0)}, true, nil
}
func mixedLifecycleView(client, id, run, conversation string) sessionView {
	v := previewFixture(id)
	v.Name = "same visible title"
	v.CLI = client
	v.RunToken = run
	v.Mode = "local"
	ref := herdrIdentity{Source: "herdr:" + client, Agent: client, Kind: "id", Value: conversation}
	v.Runtime.Reference = &ref
	v.Conversation = &conversationEvidence{Reference: ref, Status: "observed", RunToken: run, SocketIdentity: v.HerdrSocketIdentity, Pane: v.HerdrPane}
	return v
}

const mixedUUID1 = "9064cb9e-a894-4f26-86c0-bb20b6027f85"
const mixedUUID2 = "f96ac624-e070-4adf-819f-ae35901162eb"

func TestMixedClientsLivePreviewLifecycleProperty(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	for _, pair := range [][2]string{{"codex", claudeClient}, {claudeClient, "codex"}} {
		for _, transition := range []string{"switch", "aba", "new-run", "new-provider", "new-conversation", "reconnect", "disconnected", "narrow", "stop", "stop-reopen", "delete"} {
			t.Run(pair[0]+"/"+transition, func(t *testing.T) {
				r := &mixedLifecycleReader{}
				m := newHarborModel(r)
				defer m.cancelRefresh()
				a := mixedLifecycleView(pair[0], testSessionID('a'), "one", mixedUUID1)
				b := mixedLifecycleView(pair[1], testSessionID('b'), "two", mixedUUID2)
				m.sessions = []sessionView{a, b}
				m.expandedGroups = map[string]bool{"active": true, "stopped": true}
				step := func(event tea.Msg) tea.Cmd { n, cmd := m.Update(event); m = n.(harborModel); return cmd }
				publish := func(vs ...sessionView) { step(appLoaded{generation: m.listGeneration, sessions: slices.Clone(vs)}) }
				step(tea.WindowSizeMsg{Width: 142, Height: 42})
				old, oldCtx, oldGen := m.preview.target, m.preview.ctx, m.preview.generation
				if oldCtx == nil || old.id != a.ID || old.client != pair[0] {
					t.Fatalf("wrong initial selected owner: %#v", old)
				}
				stale := step(previewDue(oldGen))
				if stale == nil {
					t.Fatal("no initial read")
				}
				wantLive := true
				wantStopped := false
				expect := a
				switch transition {
				case "switch":
					step(uiKey("down"))
					expect = b
				case "aba":
					step(uiKey("down"))
					step(uiKey("up"))
				case "new-run":
					expect.RunToken = "reopen"
					publish(expect, b)
				case "new-provider":
					expect.CLI = pair[1]
					ref := *a.Runtime.Reference
					ref.Source = "herdr:" + expect.CLI
					ref.Agent = expect.CLI
					expect.Runtime.Reference = &ref
					ev := *a.Conversation
					ev.Reference = ref
					expect.Conversation = &ev
					publish(expect, b)
				case "new-conversation":
					ref := *expect.Runtime.Reference
					ref.Value = mixedUUID2
					expect.Runtime.Reference = &ref
					ev := *a.Conversation
					ev.Reference = ref
					expect.Conversation = &ev
					publish(expect, b)
				case "reconnect":
					expect.HerdrSocketIdentity = "replacement-socket"
					expect.Runtime.Instance = expect.HerdrSocketIdentity
					expect.Runtime.Terminal = "new-term"
					publish(expect, b)
				case "disconnected":
					expect.DiscoveryWarning = "fixture socket disconnected"
					expect.Runtime.Presence = "stale"
					publish(expect, b)
					wantLive = false
				case "narrow":
					step(tea.WindowSizeMsg{Width: 55, Height: 42})
					wantLive = false
				case "stop", "stop-reopen":
					st := a
					st.Running = false
					st.ProcessGroup = 0
					st.Runtime = runtimeObservation{Presence: "confirmed_exit"}
					st.Ended = &endedEvidence{RunToken: a.RunToken, Terminal: a.Runtime.Terminal}
					publish(st, b)
					if m.preview.stoppedTarget.id != a.ID || m.preview.target.id != "" {
						t.Fatal("confirmed process exit did not select the stopped target")
					}
					g := m.preview.generation
					stCtx := m.preview.ctx
					last, ok, err := r.ReadStoppedPreview(stCtx, m.preview.stoppedTarget)
					if !ok || err != nil {
						t.Fatal("test receipt")
					}
					if transition == "stop" {
						step(stoppedPreviewDone{generation: g, frame: last, ok: true})
						wantLive = false
						wantStopped = true
					} else {
						expect.RunToken = "fresh"
						expect.Runtime.Terminal = "fresh-term"
						publish(expect, b)
						step(stoppedPreviewDone{generation: g, frame: last, ok: true})
						if stCtx.Err() == nil || strings.Contains(m.View().Content, last.lines[0]) {
							t.Fatal("stopped read survived reopening")
						}
					}
				case "delete":
					publish(b)
					wantLive = false
				}
				if oldCtx.Err() == nil || oldGen == m.preview.generation {
					t.Fatal("old ownership epoch was not cancelled")
				}
				step(stale())
				marker := mixedLiveMarker(old)
				if strings.Contains(m.View().Content, marker) {
					t.Fatal("late live frame reached the visible UI")
				}
				switch {
				case wantLive:
					want, _ := targetForPreview(expect)
					if m.preview.target != want || m.preview.target.client != expect.CLI || m.preview.target.run != expect.RunToken {
						t.Fatalf("wrong current target after %s", transition)
					}
					cmd := step(previewDue(m.preview.generation))
					if cmd == nil {
						t.Fatal("current capture failed to resume")
					}
					step(cmd())
					if !strings.Contains(m.View().Content, mixedLiveMarker(want)) {
						t.Fatal("correct newly owned frame did not render")
					}
				case wantStopped:
					if !strings.Contains(m.View().Content, "STOPPED-"+a.CLI+"-"+a.RunToken) || !strings.Contains(m.View().Content, "Last screen") {
						t.Fatal("verified stopped screen not displayed")
					}
				default:
					if m.preview.target.id != "" || m.preview.stoppedTarget.id != "" {
						t.Fatal("ineligible/deleted selection kept an owner")
					}
				}
			})
		}
	}
}
