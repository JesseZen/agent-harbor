//go:build routeguard_acceptance

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

// An independent observer: enumerate the complete top-level object (do not
// collapse duplicate keys first); decode every value using exact JSON numbers.
// In particular this does not call the production parser/model resolver.
func acceptanceRouteFields(t *testing.T, b []byte) map[string]any {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		t.Fatal("result is not a JSON object")
	}
	fields := map[string]any{}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			t.Fatal(err)
		}
		k, ok := tok.(string)
		if !ok {
			t.Fatal("non-string result key")
		}
		if _, seen := fields[k]; seen || (strings.EqualFold(k, "model") && k != "model") {
			t.Fatalf("ambiguous result key %q", k)
		}
		var v any
		if err := dec.Decode(&v); err != nil {
			t.Fatal(err)
		}
		fields[k] = v
	}
	if tok, err = dec.Token(); err != nil || tok != json.Delim('}') {
		t.Fatal("incomplete result object")
	}
	if _, err := dec.Token(); err != io.EOF {
		t.Fatal("trailing result bytes")
	}
	return fields
}

func TestRouteGuardIndependentPreservesPayload(t *testing.T) {
	const nested = `"messages":[{"role":"user","content":[{"type":"text","text":"{\u0022model\u0022:\u0022old/shared\u0022} 🚢"}]},{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"summarize","input":{"model":"old/shared","Model":"opaque","int":900719925474099312345,"float":1.234567890123456789e-7}}]}]`
	const tools = `"tools":[{"name":"summarize","input_schema":{"type":"object","properties":{"model":{"type":"string","default":"provider/shared"},"huge":{"minimum":900719925474099312345}}}}]`
	count := 0
	for _, route := range []string{"alpha/shared", "beta/shared"} {
		for _, hint := range []string{"alpha/shared", "beta/shared", "shared", "unrecognized"} {
			for _, key := range []string{`"model"`, `"m\u006fdel"`} {
				for pos := 0; pos < 5; pos++ {
					for _, stream := range []bool{false, true} {
						fields := []string{nested, tools, fmt.Sprintf(`"stream":%t`, stream), `"max_tokens":64`}
						model := key + " : " + strconv.Quote(hint)
						fields = append(fields, "")
						copy(fields[pos+1:], fields[pos:])
						fields[pos] = model
						in := []byte(" { \n" + strings.Join(fields, ",\n  ") + "\n } \n")
						original := bytes.Clone(in)
						want := acceptanceRouteFields(t, in)
						want["model"] = route
						out, err := pinClaudeRouteBody(in, route)
						if err != nil {
							t.Fatalf("valid request (position=%d): %v", pos, err)
						}
						got := acceptanceRouteFields(t, out)
						if !reflect.DeepEqual(got, want) {
							t.Fatalf("payload or precise numeric value changed (position=%d)", pos)
						}
						if !bytes.Equal(in, original) {
							t.Fatal("changed input read by a separate observer")
						}
						count++
					}
				}
			}
		}
	}
	t.Logf("verified %d independent route/hint/key/order/stream combinations", count)
}

func TestRouteGuardIndependentRefusesAmbiguousOrIncomplete(t *testing.T) {
	for name, input := range map[string]string{
		"missing":           `{"messages":[]}`,
		"wrong-type":        `{"model":{"model":"alpha/shared"},"messages":[]}`,
		"duplicate":         `{"model":"alpha/shared","model":"beta/shared","messages":[]}`,
		"escaped-duplicate": `{"model":"alpha/shared","m\u006fdel":"beta/shared"}`,
		"case-first":        `{"MODEL":"alpha/shared","model":"beta/shared"}`,
		"case-last":         `{"model":"alpha/shared","Model":"beta/shared"}`,
		"case-only":         `{"Model":"alpha/shared","messages":[]}`,
		"other-duplicate":   `{"model":"alpha/shared","messages":[],"messages":[]}`,
		"two-objects":       `{"model":"alpha/shared","messages":[]} {"model":"beta/shared"}`,
		"invalid-tail":      `{"model":"alpha/shared","messages":[]}x`,
		"incomplete":        `{"model":"alpha/shared","messages":[`,
		"array":             `[{"model":"alpha/shared"}]`,
		"null":              `null`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := pinClaudeRouteBody([]byte(input), "beta/shared"); err == nil {
				t.Fatal("invalid/ambiguous request was not refused")
			}
		})
	}
}

func receiptFixture(op int, phase string) claudeModelEvent {
	a, b := "alpha/shared", "beta/shared"
	if op%2 != 0 {
		a, b = b, a
	}
	e := modelFixtureEvent(phase, a, b)
	e.PromptID = fmt.Sprintf("60000000-1234-4111-8fff-%012x", op+1)
	return e
}

func TestRouteGuardIndependentActionReceipts(t *testing.T) {
	var order claudeModelSwitchOrder
	active := "alpha/shared"
	for i := 0; i < 5; i++ {
		pre, post := receiptFixture(i, modelSwitchPre), receiptFixture(i, modelSwitchPost)
		ep := claudeModelEpoch{observed: 1, metadata: int64(i + 1)}
		if write, ok := order.advance(pre, active, ep); write || !ok || !order.releasePre(pre) {
			t.Fatalf("action %d not released", i)
		}
		if write, ok := order.advance(post, active, ep); !write || !ok {
			t.Fatalf("action %d not committed", i)
		}
		active = post.To
	}
	// Reuse a prior actual id while all apparent from/to, source and run
	// would otherwise match a new B->A action.
	replay := receiptFixture(5, modelSwitchPre)
	replay.Source = "command"
	replay.PromptID = receiptFixture(0, modelSwitchPre).PromptID
	if write, ok := order.advance(replay, active, claudeModelEpoch{observed: 1, metadata: 6}); write || ok || !order.uncertain {
		t.Fatal("used action ID was accepted on a different edge/source")
	}
	for _, tc := range []string{"unreleased", "different-id", "stale-generation", "overlap", "failed-flush", "no-id", "reused-source"} {
		t.Run(tc, func(t *testing.T) {
			var o claudeModelSwitchOrder
			pre, post := receiptFixture(0, modelSwitchPre), receiptFixture(0, modelSwitchPost)
			ep := claudeModelEpoch{observed: 1, metadata: 1}
			if _, ok := o.advance(pre, pre.From, ep); !ok {
				t.Fatal("pre refused")
			}
			if tc == "failed-flush" || tc == "no-id" {
				release := pre
				if tc == "failed-flush" {
					release.PromptID = receiptFixture(1, modelSwitchPre).PromptID
				} else {
					release.PromptID = ""
				}
				if o.releasePre(release) {
					t.Fatal("unrelated or unidentifiable release accepted")
				}
			} else if tc != "unreleased" && !o.releasePre(pre) {
				t.Fatal("pre release failed")
			}
			switch tc {
			case "overlap":
				o.advance(receiptFixture(1, modelSwitchPre), pre.From, ep)
			case "different-id":
				post.PromptID = receiptFixture(1, modelSwitchPost).PromptID
			case "reused-source":
				post.Source = "command"
			case "stale-generation":
				ep.metadata += 2
			}
			if write, ok := o.advance(post, pre.From, ep); write || ok || !o.uncertain {
				t.Fatal("unprovable receipt did not quarantine")
			}
		})
	}
}

func TestRouteGuardIndependentReceiptSchedules(t *testing.T) {
	const n = 4
	type evt struct {
		op  int
		pre bool
	}
	ordered, unrestricted, staleCounterexamples := 0, 0, 0
	chosen := make([]evt, 0, 2*n)
	stage := [n]uint8{}
	var generate func()
	generate = func() {
		if len(chosen) == 2*n {
			unrestricted++
			var o claudeModelSwitchOrder
			first, last, commits, from := -1, -1, 0, "alpha/shared"
			causal, bad := true, false
			for _, ev := range chosen {
				phase := modelSwitchPost
				if ev.pre {
					phase = modelSwitchPre
					if ev.op < first {
						causal = false
					}
					first = ev.op
				}
				e := receiptFixture(ev.op, phase)
				ep := claudeModelEpoch{observed: 1, metadata: int64(commits + 1)}
				w, ok := o.advance(e, from, ep)
				if ok && ev.pre {
					if !o.releasePre(e) {
						t.Fatal("failed to flush expected Pre")
					}
				}
				if w {
					if ev.op <= last {
						bad = true
					}
					last = ev.op
					from = e.To
					commits++
				}
			}
			if causal {
				ordered++
				if bad {
					t.Fatal("accepted older action under causal Pre deliveries")
				}
			}
			if !causal && bad {
				staleCounterexamples++
			}
			return
		}
		for i := 0; i < n; i++ {
			if stage[i] >= 2 {
				continue
			}
			ev := evt{i, stage[i] == 0}
			stage[i]++
			chosen = append(chosen, ev)
			generate()
			chosen = chosen[:len(chosen)-1]
			stage[i]--
		}
	}
	generate()
	if ordered == 0 || unrestricted != 2520 || staleCounterexamples == 0 {
		t.Fatalf("unexpected bounds: %d/%d/%d", ordered, unrestricted, staleCounterexamples)
	}
	t.Logf("%d causal-Pre schedules: no backward commit. Relaxing causal Pre gives %d/%d traces with backward commits: opaque IDs are not clocks.", ordered, staleCounterexamples, unrestricted)
}

func TestRouteGuardIndependentSavedPhysicalBinding(t *testing.T) {
	a, b := "alpha/shared", "beta/shared"
	x, y := strings.Repeat("a", 64), strings.Repeat("b", 64)
	s, _ := claudeReadyFixture()
	s.CLI = claudeClient
	s.Mode = "magpie"
	s.MagpieModel = a
	s.ClaudeEnvironment = &claudeSessionEnvironment{StrictRouteBinding: x}
	if !wantsStrictClaude(s, "") {
		t.Fatal("cold strict opt-in could silently downgrade")
	}
	r := claudeStrictCatalogRows{models: []catalogModel{{ID: a}, {ID: b}}, tokens: map[string]string{a: y, b: x}, bindings: map[string]string{a: x, b: y}}
	if got, err := reviewedStrictBinding(s, a, r, false); err != nil || got != x {
		t.Fatal("normal stable binding cannot resume")
	}
	r.bindings[a] = y
	if _, err := reviewedStrictBinding(s, a, r, false); err == nil {
		t.Fatal("same canonical name silently rebound on cold restore")
	}
	if got, err := reviewedStrictBinding(s, a, r, true); err != nil || got != y {
		t.Fatal("explicitly reviewed new binding could not be accepted")
	}
}
