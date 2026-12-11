package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCodexUserActivityRequiresMatchingRootRollout(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "sessions", "rollout-fixture.jsonl")
	if err := os.Mkdir(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	started := time.Unix(1770000000, 0)
	for _, tc := range []struct {
		header string
		accept bool
	}{
		{`{"id":"different"}`, false},
		{`{"id":"expected","forked_from_id":"older"}`, false},
		{`{"id":"expected","parent_thread_id":"parent"}`, false},
		{`{"id":"expected"}`, true},
	} {
		meta := `{"type":"session_meta","payload":` + tc.header + `}` + "\n"
		event := `{"type":"event_msg","timestamp":"` + started.UTC().Format(time.RFC3339) + `","payload":{"type":"user_message"}}` + "\n"
		if err := os.WriteFile(path, []byte(meta+event), 0600); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		got := latestCodexUserActivity(home, path, "expected", info, started, started.Add(time.Minute))
		if !tc.accept && !got.IsZero() || tc.accept && !got.Equal(started) {
			t.Fatalf("incorrect activity for %q header: %s", tc.header, got)
		}
	}
}

func FuzzCodexUserActivityRequiresCompleteCurrentRunInput(f *testing.F) {
	f.Add(int8(1), int8(2), uint8(0), uint8(1), true)
	f.Add(int8(0), int8(-1), uint8(0), uint8(0), false)
	f.Add(int8(4), int8(2), uint8(0), uint8(0), true)
	f.Fuzz(func(t *testing.T, a, b int8, typesA, typesB uint8, terminated bool) {
		start := time.Unix(1770000000, 0)
		now := start.Add(3 * time.Second)
		var wanted time.Time
		record := func(seconds int8, kind uint8, complete bool) []byte {
			eventType := []string{"event_msg", "event_msg", "response_item"}[kind%3]
			payloadType := "user_message"
			if kind%3 == 1 {
				payloadType = "agent_message"
			}
			ts := start.Add(time.Duration(seconds) * time.Second)
			if kind%3 == 0 && complete && seconds >= 0 && seconds <= 3 && ts.After(wanted) {
				wanted = ts
			}
			raw, err := json.Marshal(map[string]any{
				"type": eventType, "timestamp": ts,
				"payload": map[string]string{"type": payloadType},
			})
			if err != nil {
				t.Fatal(err)
			}
			if complete {
				raw = append(raw, '\n')
			}
			return raw
		}
		input := append(record(a, typesA, true), record(b, typesB, terminated)...)
		if got := latestCodexUserEvent(input, start, now); !got.Equal(wanted) {
			t.Fatalf("activity %s, want %s", got, wanted)
		}
	})
}
