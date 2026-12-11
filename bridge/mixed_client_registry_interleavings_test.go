package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMixedClientsStoppedPublicationInterleavings(t *testing.T) {
	for _, client := range []string{"codex", claudeClient} {
		for _, stage := range []bool{false, true} {
			cases := []string{"stable", "rename", "archive", "cancel", "delete", "new-run", "new-client", "new-socket", "new-pane", "new-tab", "new-mode", "new-profile-workspace", "new-profile-environment", "new-conversation", "new-ended-run", "new-ended-terminal", "pending-launch", "read-error"}
			if client == "codex" {
				cases = append(cases, "changed-codex-id")
			}
			for _, action := range cases {
				if stage && action != "stable" && action != "delete" && action != "new-run" && action != "cancel" {
					continue
				}
				label := action
				if stage {
					label += "/staged"
				}
				t.Run(client+"/"+label, func(t *testing.T) {
					root, v, target := mixedStoppedSQLiteFixture(t, client)
					if stage {
						dir, err := stoppedPreviewDir(root, false)
						if err != nil {
							t.Fatal(err)
						}
						old := filepath.Join(dir, v.ID+".json")
						moved := filepath.Join(dir, ".removing-"+v.ID+"-0123456789abcdef.json")
						if err := os.Rename(old, moved); err != nil {
							t.Fatal(err)
						}
					}
					ctx, cancel := context.WithCancel(context.Background())
					defer cancel()
					witness := false
					readErr := errors.New("synthetic read result unavailable")
					got, ok, err := readCurrentStoppedPreview(ctx, target, func(root string, st stoppedPreviewTarget) (previewSnapshot, bool, error) {
						frame, found, e := loadStoppedPreviewWithStaged(root, st)
						if e != nil || !found || strings.Join(frame.lines, "") != "DURABLE-"+client {
							t.Fatalf("did not reach real completed file read: %t %v", found, e)
						}
						witness = true
						switch action {
						case "stable":
							return frame, true, nil
						case "cancel":
							cancel()
							return frame, true, nil
						case "read-error":
							return frame, true, readErr
						case "pending-launch":
							lock, e := lockSession(v.ID)
							if e != nil {
								t.Fatal(e)
							}
							t.Cleanup(func() { _ = lock.Close() })
						}
						updateMixedPrimary(t, v.ID, func(s *session) bool {
							switch action {
							case "rename":
								s.Name = "safe new name"
							case "archive":
								s.Archived = true
							case "delete":
								return false
							case "new-run":
								s.RunToken = "reopened"
							case "new-client":
								s.CLI = "codex"
								if client == "codex" {
									s.CLI = claudeClient
								}
							case "new-socket":
								s.HerdrSocketIdentity = "replacement"
							case "new-pane":
								s.HerdrPane = "replacement"
							case "new-tab":
								s.HerdrTab = "replacement"
							case "new-mode":
								s.Mode = "different"
							case "new-profile-workspace":
								s.Profile.WorkspaceID = testSessionID('1')
							case "new-profile-environment":
								s.Profile.EnvironmentID = testSessionID('2')
							case "new-conversation":
								s.Conversation.Reference.Value = mixedUUID2
							case "changed-codex-id":
								s.CodexSessionID = mixedUUID2
							case "new-ended-run":
								s.Ended.RunToken = "replacement"
							case "new-ended-terminal":
								s.Ended.Terminal = "replacement"
							case "pending-launch":
								started := s.LastExitAt.Add(time.Hour)
								s.LastStartedAt = &started
								s.ProcessGroup = 0
								s.Started = true
							default:
								t.Fatalf("unhandled %q", action)
							}
							return true
						})
						return frame, true, nil
					})
					want := action == "stable" || action == "rename" || action == "archive"
					if !witness || want != ok || want != (len(got.lines) > 0) {
						t.Fatalf("action=%s staged=%t got found=%t bytes=%t, want=%t", action, stage, ok, len(got.lines) > 0, want)
					}
					var wantErr error
					if action == "cancel" {
						wantErr = context.Canceled
					}
					if action == "read-error" {
						wantErr = readErr
					}
					if !errors.Is(err, wantErr) {
						t.Fatalf("action=%s err=%v want=%v", action, err, wantErr)
					}
					other, live, readErr := lookupLiveSession(root, testSessionID('b'))
					if !live || readErr != nil || other.RunToken != "other-run" {
						t.Fatal("sibling record changed")
					}
					if legacy, e := hasLegacySessionStore(root); e != nil || legacy {
						t.Fatal("SQLite-only invariant failed")
					}
				})
			}
		}
	}
}
