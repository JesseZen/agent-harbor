package main

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

func workspaceBenchmarkRecords(root string, count int) []session {
	now := time.Unix(1730000000, 0).UTC()
	sessions := make([]session, count)
	for i := range sessions {
		sessions[i] = session{
			Version:          3,
			ID:               fmt.Sprintf("%032x", i+1),
			Name:             fmt.Sprintf("Codex task %d", i+1),
			WorkingDirectory: filepath.Join(root, "projects", fmt.Sprint(i%20)),
			CLI:              "codex",
			Mode:             "local",
			CodexSessionID:   fmt.Sprintf("aaaaaaaa-bbbb-4ccc-8ddd-%012x", i+1),
			CreatedAt:        now,
			Archived:         i%10 == 0,
		}
	}
	return sessions
}

// Keep the persisted Session workload fixed when comparing workspace stores.
func BenchmarkWorkspaceSessionLookup(b *testing.B) {
	for _, count := range []int{20, 200, 2000} {
		for _, store := range []string{"json", "sqlite"} {
			b.Run(fmt.Sprintf("%d/%s", count, store), func(b *testing.B) {
				base, err := filepath.EvalSymlinks(b.TempDir())
				if err != nil {
					b.Fatal(err)
				}
				root := filepath.Join(base, "workspace")
				b.Setenv("AGENT_HARBOR_BRIDGE_HOME", root)
				if err := ensureHome(root); err != nil {
					b.Fatal(err)
				}
				sessions := workspaceBenchmarkRecords(root, count)
				if store == "json" {
					err = writeRestoreSessions(filepath.Join(root, "sessions.json"), sessions, nil)
				} else {
					err = withSessions(func([]session) ([]session, error) { return sessions, nil })
				}
				if err != nil {
					b.Fatal(err)
				}
				target := sessions[len(sessions)-1].ID
				b.ReportAllocs()
				b.ResetTimer()
				for range b.N {
					got, err := getSession(target)
					if err != nil || got.ID != target {
						b.Fatalf("load session %s: %+v / %v", target, got, err)
					}
				}
			})
		}
	}
}

// This isolates the indexed row read and decode from the workspace API and
// filesystem transaction. The live Session store is measured above.
func BenchmarkCheckpointSessionIndexedLookup(b *testing.B) {
	root, err := filepath.EvalSymlinks(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	const count = 2000
	sessions := workspaceBenchmarkRecords(root, count)
	path := filepath.Join(root, sessionCheckpointPath)
	if err := writeSessionCheckpoint(b.Context(), path, workspaceSessionRows{records: sessions}); err != nil {
		b.Fatal(err)
	}
	db, err := openSessionCheckpoint(path, false)
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()
	query, err := db.PrepareContext(b.Context(), "SELECT record FROM sessions WHERE id = ?")
	if err != nil {
		b.Fatal(err)
	}
	defer query.Close()
	target := sessions[len(sessions)-1].ID
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		var data []byte
		if err := query.QueryRowContext(b.Context(), target).Scan(&data); err != nil {
			b.Fatal(err)
		}
		var record session
		if err := json.Unmarshal(data, &record); err != nil || record.ID != target {
			b.Fatalf("load indexed session %s: %+v / %v", target, record, err)
		}
	}
}
