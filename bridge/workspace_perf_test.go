package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Keep the persisted Session workload fixed when comparing workspace stores.
func BenchmarkWorkspaceSessionLookup(b *testing.B) {
	for _, count := range []int{20, 200, 2000} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			root, err := filepath.EvalSymlinks(b.TempDir())
			if err != nil {
				b.Fatal(err)
			}
			if err := os.Chmod(root, 0700); err != nil {
				b.Fatal(err)
			}
			b.Setenv("AGENT_HARBOR_BRIDGE_HOME", root)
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
			if err := withSessions(func([]session) ([]session, error) { return sessions, nil }); err != nil {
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
