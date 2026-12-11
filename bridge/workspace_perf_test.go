package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

func BenchmarkRestoreMappedPath(b *testing.B) {
	const projects = 2000
	mappings := make(map[string]string, projects)
	paths := make([]string, projects)
	for index := range paths {
		source := fmt.Sprintf("/source/project-%d", index)
		mappings[source] = fmt.Sprintf("/target/project-%d", index)
		paths[index] = filepath.Join(source, "nested", "work")
	}
	for _, implementation := range []struct {
		name    string
		mapPath func(string, map[string]string) (string, bool)
	}{{"scan", scanRestorePathMapping}, {"ancestors", resolveRestorePathMapping}} {
		b.Run(implementation.name, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; b.Loop(); i++ {
				implementation.mapPath(paths[i%len(paths)], mappings)
			}
		})
	}
}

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

func BenchmarkWorkspaceSessionRename(b *testing.B) {
	for _, indexed := range []bool{false, true} {
		store := "whole-set"
		if indexed {
			store = "indexed-row"
		}
		b.Run(store, func(b *testing.B) {
			base, err := filepath.EvalSymlinks(b.TempDir())
			if err != nil {
				b.Fatal(err)
			}
			root := filepath.Join(base, "workspace")
			b.Setenv("AGENT_HARBOR_BRIDGE_HOME", root)
			records := workspaceBenchmarkRecords(root, 2000)
			if err := withSessions(func([]session) ([]session, error) { return records, nil }); err != nil {
				b.Fatal(err)
			}
			id := records[len(records)-1].ID
			rename := renameSession
			if !indexed {
				rename = func(id, name string) error {
					if err := validateSessionName(name); err != nil {
						return err
					}
					return withSessions(func(all []session) ([]session, error) {
						for i := range all {
							if all[i].ID == id {
								setSessionName(&all[i], name)
								return all, nil
							}
						}
						return nil, errSessionNotFound
					})
				}
			}
			names := [...]string{"Rename A", "Rename B"}
			b.ReportAllocs()
			b.ResetTimer()
			for i := range b.N {
				if err := rename(id, names[i%len(names)]); err != nil {
					b.Fatal(err)
				}
			}
		})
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

func BenchmarkWorkspaceIdentitySample(b *testing.B) {
	for _, indexed := range []bool{false, true} {
		for _, changed := range []bool{false, true} {
			name := "full-scan"
			if indexed {
				name = "indexed"
			}
			outcome := "unchanged"
			if changed {
				outcome = "changed"
			}
			b.Run(outcome+"/"+name, func(b *testing.B) {
				base, err := filepath.EvalSymlinks(b.TempDir())
				if err != nil {
					b.Fatal(err)
				}
				root := filepath.Join(base, "workspace")
				b.Setenv("AGENT_HARBOR_BRIDGE_HOME", root)
				records := workspaceBenchmarkRecords(root, 2000)
				target := records[len(records)-1]
				ref := herdrIdentity{Source: "herdr:codex", Agent: "codex", Kind: "id", Value: target.CodexSessionID}
				records[0].CodexSessionID, records[0].ProcessGroup = ref.Value, 1
				if err := withSessions(func([]session) ([]session, error) { return records, nil }); err != nil {
					b.Fatal(err)
				}
				update := func(s *session, owners []session) {
					if !activeDuplicateConversation(owners, *s, ref) {
						b.Fatal("fixture lost the duplicate owner")
					}
					if changed {
						if s.NotifyWarning == "" {
							s.NotifyWarning = "fixture changed"
						} else {
							s.NotifyWarning = ""
						}
					}
				}
				fullScan := func() error {
					return withSessions(func(all []session) ([]session, error) {
						for i := range all {
							if all[i].ID != target.ID {
								continue
							}
							before, err := json.Marshal(all[i])
							if err != nil {
								return nil, err
							}
							update(&all[i], all)
							after, err := json.Marshal(all[i])
							if err != nil || bytes.Equal(before, after) {
								return nil, err
							}
							return all, nil
						}
						return nil, errSessionNotFound
					})
				}
				sample := fullScan
				if indexed {
					sample = func() error { return updateSessionIdentity(target.ID, &ref, nil, update) }
				}
				if err := sample(); err != nil {
					b.Fatal(err)
				}
				b.ReportAllocs()
				for b.Loop() {
					if err := sample(); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}
