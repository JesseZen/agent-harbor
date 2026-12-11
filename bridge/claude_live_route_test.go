package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestClaudeGuardColdBindingAndExplicitReview(t *testing.T) {
	a, b := "alpha/shared", "beta/shared"
	da, db := strings.Repeat("a", 64), strings.Repeat("b", 64)
	rows := claudeStrictCatalogRows{
		models: []catalogModel{{ID: a}, {ID: b}}, tokens: map[string]string{a: strings.Repeat("1", 64), b: strings.Repeat("2", 64)}, bindings: map[string]string{a: da, b: db},
	}
	s := session{CLI: claudeClient, Mode: "magpie", MagpieURL: "http://127.0.0.1:12345", MagpieModel: a, ClaudeEnvironment: &claudeSessionEnvironment{MagpieModel: a}}
	if wantsStrictClaude(s, "") || !wantsStrictClaude(s, "1") {
		t.Fatal("strict lane must be opt-in for a new session")
	}
	v, err := reviewedStrictBinding(s, a, rows, false)
	if err != nil || v != da {
		t.Fatal("failed original opt-in")
	}
	s.ClaudeEnvironment.StrictRouteBinding = v
	if !wantsStrictClaude(s, "") {
		t.Fatal("lost strict enrollment when the launch environment changed")
	}
	rows.tokens[a] = strings.Repeat("3", 64) // process/key changed, same reviewed destination
	if v, err := reviewedStrictBinding(s, a, rows, false); err != nil || v != da {
		t.Fatal("normal cold restart on the original endpoint was not supported")
	}
	saved := *s.ClaudeEnvironment
	rows.bindings[a] = strings.Repeat("c", 64)
	if _, err := reviewedStrictBinding(s, a, rows, false); err == nil {
		t.Fatal("silently reauthorized the old name on a new endpoint")
	}
	if err := (resolvedSessionOptions{claudeModel: b}).apply(&s); err == nil || s.MagpieModel != a || s.ClaudeEnvironment.StrictRouteBinding != saved.StrictRouteBinding {
		t.Fatal("ordinary edit removed strict enrollment")
	}
	v, err = reviewedStrictBinding(s, b, rows, true)
	if err != nil || v != db {
		t.Fatal("could not explicitly select the same model at another provider")
	}
	if err := (resolvedSessionOptions{claudeModel: b, claudeStrictBinding: v}).apply(&s); err != nil || s.MagpieModel != b || s.ClaudeEnvironment.StrictRouteBinding != db {
		t.Fatal("managed edit and hook must share one saved selection")
	}
	rows.models = append(rows.models, catalogModel{ID: b})
	if _, err := reviewedStrictBinding(s, b, rows, true); err == nil {
		t.Fatal("explicit edit accepted ambiguous duplicate full route")
	}
}

func guardAction(i int) string { return fmt.Sprintf("00000000-0000-4000-8000-%012x", i) }
func TestClaudeGuardRepeatedEdgesRequireNewReleasedAction(t *testing.T) {
	o := claudeModelSwitchOrder{}
	epoch := claudeModelEpoch{observed: 1}
	model := "alpha/shared"
	for i := 0; i < 8; i++ {
		next := "beta/shared"
		if model == next {
			next = "alpha/shared"
		}
		e := modelFixtureEvent(modelSwitchPre, model, next)
		e.PromptID = guardAction(i)
		if write, ok := o.advance(e, model, epoch); !ok || write {
			t.Fatalf("pre %d was not accepted", i)
		}
		if !o.releasePre(e) {
			t.Fatalf("pre ack %d not accepted", i)
		}
		e.Event = modelSwitchPost
		if write, ok := o.advance(e, model, epoch); !ok || !write {
			t.Fatalf("post %d was not accepted", i)
		}
		model = next
	}
	reuse := modelFixtureEvent(modelSwitchPre, model, "gamma/shared")
	reuse.Source = "command"
	reuse.PromptID = guardAction(1)
	if _, ok := o.advance(reuse, model, epoch); ok || !o.uncertain {
		t.Fatal("replayed nonce with fresh source/target was accepted")
	}
	for _, fault := range []string{"missing-pre-release", "different-action", "duplicate-pre", "same-action-new-epoch", "invalid-nonce"} {
		o := claudeModelSwitchOrder{}
		e := modelFixtureEvent(modelSwitchPre, modelRouteA, modelRouteB)
		e.PromptID = guardAction(10)
		if _, ok := o.advance(e, modelRouteA, epoch); !ok {
			t.Fatal("pre")
		}
		switch fault {
		case "invalid-nonce":
			e.PromptID = "not-a-uuid"
			if o.releasePre(e) || !o.uncertain {
				t.Fatal("accepted a malformed action ID")
			}
			continue
		case "duplicate-pre":
			if _, ok := o.advance(e, modelRouteA, epoch); ok || !o.uncertain {
				t.Fatal("overlap accepted")
			}
			continue
		case "missing-pre-release":
		default:
			if !o.releasePre(e) {
				t.Fatal("pre release")
			}
		}
		e.Event = modelSwitchPost
		at := epoch
		if fault == "different-action" {
			e.PromptID = guardAction(11)
		}
		if fault == "same-action-new-epoch" {
			at.metadata++
		}
		if write, ok := o.advance(e, modelRouteA, at); ok || write || !o.uncertain {
			t.Fatalf("accepted %s", fault)
		}
	}
}

func TestClaudeGuardCanonicalJSONWithoutReencoding(t *testing.T) {
	raw := []byte(`{ "messages" : [{"content":{"model":"keep","n":9007199254740993}}], "model" : "alpha/shared", "stream":true }`)
	out, hint, err := pinClaudeRouteIntent(raw, "beta/shared")
	if err != nil || hint != "alpha/shared" || !bytes.Equal(out, bytes.Replace(raw, []byte(`"alpha/shared"`), []byte(`"beta/shared"`), 1)) {
		t.Fatal("changed client fields or used the wire hint as authority")
	}
	for _, b := range []string{`{"model":"A","m\u006fdel":"B"}`, `{"model":"A","MoDeL":"B"}`, `{"model":"A","provider":"X"}`, `{"model":null}`, `{"model":"A"}{}`, `{"model":"A","x":0,"x":1}`} {
		if _, err := pinClaudeRouteBody([]byte(b), "beta/shared"); err == nil {
			t.Fatal("ambiguous or routing input accepted")
		}
	}
	if got, _, err := pinClaudeRouteIntent(raw, "alpha/shared"); err != nil || !bytes.Equal(got, raw) {
		t.Fatal("ordinary route lost request fidelity")
	}
}

func TestClaudeGuardBoundedStoreObservation(t *testing.T) {
	root := filepath.Join(backupTestDir(t), "workspace")
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", root)
	target := session{ID: strings.Repeat("c", 32), Version: 3}
	if err := withSessions(func([]session) ([]session, error) { return []session{target}, nil }); err != nil {
		t.Fatal(err)
	}
	lock, err := lockSessionStore(root, syscall.LOCK_EX)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err = withClaudeRouteSet(ctx, root, syscall.LOCK_SH, func(string) error { t.Fatal("bypassed flock"); return nil })
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("unbounded or unexpected lock behavior: %v", err)
	}
}

func BenchmarkClaudeGuardBody(b *testing.B) {
	for _, size := range []int{4096, 32768, 524288} {
		for _, route := range []string{"alpha/shared", "beta/shared"} {
			b.Run(fmt.Sprintf("%d/%s", size, route), func(b *testing.B) {
				raw := []byte(`{"model":"alpha/shared","messages":[{"role":"user","content":"` + strings.Repeat("x", size) + `"}],"stream":true}`)
				b.SetBytes(int64(len(raw)))
				b.ReportAllocs()
				for b.Loop() {
					if _, err := pinClaudeRouteBody(raw, route); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}
