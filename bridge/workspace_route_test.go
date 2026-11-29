package main

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func startFakeWorkspaceSocket(t *testing.T, handler func(method string, params map[string]any) (any, error)) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "ah-ws-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "herdr.sock")
	ln, err := net.Listen("unix", sock)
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
				var req struct {
					ID     string         `json:"id"`
					Method string         `json:"method"`
					Params map[string]any `json:"params"`
				}
				if json.NewDecoder(c).Decode(&req) != nil {
					return
				}
				res, rpcErr := handler(req.Method, req.Params)
				if rpcErr != nil {
					_ = json.NewEncoder(c).Encode(map[string]any{
						"id":    req.ID,
						"error": map[string]any{"message": rpcErr.Error()},
					})
					return
				}
				_ = json.NewEncoder(c).Encode(map[string]any{
					"id":     req.ID,
					"result": res,
				})
			}(conn)
		}
	}()
	return sock
}

func TestResolveSessionWorkspaceReusesTagWorktreeAndCleanPaneDir(t *testing.T) {
	root := t.TempDir()
	projA := filepath.Join(root, "proj-a")
	projB := filepath.Join(root, "proj-b")
	projC := filepath.Join(root, "proj-c")
	for _, d := range []string{projA, projB, projC} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatal(err)
		}
	}
	linkB := filepath.Join(root, "link-b")
	if err := os.Symlink(projB, linkB); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var createdCalls int
	sock := startFakeWorkspaceSocket(t, func(method string, params map[string]any) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		switch method {
		case "workspace.list":
			return map[string]any{
				"workspaces": []map[string]any{
					{"workspace_id": "w-mixed", "label": "~"},
					{"workspace_id": "w-tagged", "label": "proj-a", "tokens": map[string]string{harborWorkspaceDirToken: canonicalWorkspaceDir(projA)}},
					{"workspace_id": "w-git", "label": "proj-b", "worktree": map[string]any{"checkout_path": projB}},
					{"workspace_id": "w-clean", "label": "proj-c"},
				},
			}, nil
		case "pane.list":
			return map[string]any{
				"panes": []map[string]any{
					{"workspace_id": "w-mixed", "cwd": root},
					{"workspace_id": "w-mixed", "cwd": projC},
					{"workspace_id": "w-clean", "cwd": projC},
				},
			}, nil
		case "workspace.create":
			createdCalls++
			return map[string]any{
				"workspace": map[string]any{"workspace_id": "w-new"},
				"tab":       map[string]any{"tab_id": "w-new:t1"},
			}, nil
		default:
			return map[string]any{}, nil
		}
	})

	if ws, ph, ok := resolveOrCreateSessionWorkspace(sock, projA); !ok || ws != "w-tagged" || ph != "" {
		t.Fatalf("expected tagged reuse w-tagged, got ws=%q ph=%q ok=%v", ws, ph, ok)
	}
	if ws, ph, ok := resolveOrCreateSessionWorkspace(sock, linkB); !ok || ws != "w-git" || ph != "" {
		t.Fatalf("expected git worktree reuse w-git via symlink, got ws=%q ph=%q ok=%v", ws, ph, ok)
	}
	if ws, ph, ok := resolveOrCreateSessionWorkspace(sock, projC); !ok || ws != "w-clean" || ph != "" {
		t.Fatalf("expected clean pane-cwd reuse w-clean (not w-mixed), got ws=%q ph=%q ok=%v", ws, ph, ok)
	}
	if createdCalls != 0 {
		t.Fatalf("expected zero workspace.create calls, got %d", createdCalls)
	}
}

func TestResolveSessionWorkspaceCreatesTagsAndClosesPlaceholder(t *testing.T) {
	root := t.TempDir()
	existingDir := filepath.Join(root, "existing")
	newDir := filepath.Join(root, "desk-folio")
	for _, d := range []string{existingDir, newDir} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatal(err)
		}
	}

	var mu sync.Mutex
	var createdCWD, taggedWS, taggedDir string
	var closedTabs []string

	sock := startFakeWorkspaceSocket(t, func(method string, params map[string]any) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		switch method {
		case "workspace.list":
			return map[string]any{
				"workspaces": []map[string]any{
					{"workspace_id": "w1", "label": "~"},
				},
			}, nil
		case "pane.list":
			return map[string]any{
				"panes": []map[string]any{
					{"workspace_id": "w1", "cwd": existingDir},
					{"workspace_id": "w1", "cwd": newDir}, // mixed workspace must NOT be reused
				},
			}, nil
		case "workspace.create":
			createdCWD, _ = params["cwd"].(string)
			return map[string]any{
				"workspace": map[string]any{"workspace_id": "w2"},
				"tab":       map[string]any{"tab_id": "w2:t1"},
			}, nil
		case "workspace.report_metadata":
			taggedWS, _ = params["workspace_id"].(string)
			if tokens, ok := params["tokens"].(map[string]any); ok {
				taggedDir, _ = tokens[harborWorkspaceDirToken].(string)
			}
			return map[string]any{}, nil
		case "tab.close":
			if tid, ok := params["tab_id"].(string); ok {
				closedTabs = append(closedTabs, tid)
			}
			return map[string]any{}, nil
		default:
			return map[string]any{}, nil
		}
	})

	ws, ph, ok := resolveOrCreateSessionWorkspace(sock, newDir)
	if !ok || ws != "w2" || ph != "w2:t1" {
		t.Fatalf("expected created w2 with placeholder w2:t1, got ws=%q ph=%q ok=%v", ws, ph, ok)
	}
	if createdCWD != newDir || taggedWS != "w2" || taggedDir != workspaceDirTag(canonicalWorkspaceDir(newDir)) || len(taggedDir) != 32 {
		t.Fatalf("unexpected create/tag state: cwd=%q ws=%q dir=%q", createdCWD, taggedWS, taggedDir)
	}

	// Same tab ID should not be closed.
	closeWorkspacePlaceholderTab(sock, ph, ph)
	// Distinct opened tab ID closes the placeholder tab.
	closeWorkspacePlaceholderTab(sock, ph, "w2:t2")

	mu.Lock()
	defer mu.Unlock()
	if len(closedTabs) != 1 || closedTabs[0] != "w2:t1" {
		t.Fatalf("expected only placeholder tab w2:t1 to close, got %v", closedTabs)
	}
}

func TestResolveSessionWorkspaceFallbackOnUnavailableSocket(t *testing.T) {
	if ws, ph, ok := resolveOrCreateSessionWorkspace("/tmp/nonexistent-herdr-sock-test", "/tmp"); ok || ws != "" || ph != "" {
		t.Fatalf("expected graceful fallback, got ws=%q ph=%q ok=%v", ws, ph, ok)
	}
}

func TestResolveSessionWorkspaceFallbackSkipsOtherTaggedOrWorktreeWorkspace(t *testing.T) {
	root := t.TempDir()
	projA := filepath.Join(root, "proj-a")
	projB := filepath.Join(root, "proj-b")
	for _, d := range []string{projA, projB} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatal(err)
		}
	}
	var closedWS []string
	var tabsForNew []map[string]any
	sock := startFakeWorkspaceSocket(t, func(method string, params map[string]any) (any, error) {
		switch method {
		case "workspace.list":
			return map[string]any{
				"workspaces": []map[string]any{
					{"workspace_id": "w-a-tag", "label": "proj-a", "tokens": map[string]string{harborWorkspaceDirToken: workspaceDirTag(canonicalWorkspaceDir(projA))}},
					{"workspace_id": "w-a-git", "label": "proj-a", "worktree": map[string]any{"checkout_path": projA}},
				},
			}, nil
		case "pane.list":
			return map[string]any{
				"panes": []map[string]any{
					// Even if both workspaces currently only have panes in projB, they belong to projA.
					{"workspace_id": "w-a-tag", "cwd": projB},
					{"workspace_id": "w-a-git", "cwd": projB},
				},
			}, nil
		case "workspace.create":
			return map[string]any{
				"workspace": map[string]any{"workspace_id": "w-b-new"},
				"tab":       map[string]any{"tab_id": "w-b-new:t1"},
			}, nil
		case "tab.list":
			return map[string]any{"tabs": tabsForNew}, nil
		case "workspace.close":
			if wid, ok := params["workspace_id"].(string); ok {
				closedWS = append(closedWS, wid)
			}
			return map[string]any{}, nil
		default:
			return map[string]any{}, nil
		}
	})

	ws, ph, ok := resolveOrCreateSessionWorkspace(sock, projB)
	if !ok || ws != "w-b-new" || ph != "w-b-new:t1" {
		t.Fatalf("expected new workspace w-b-new instead of hijacking projA workspaces, got ws=%q ph=%q ok=%v", ws, ph, ok)
	}
	// If another session opened concurrently in the workspace, failure cleanup must NOT close it.
	tabsForNew = []map[string]any{{"tab_id": "w-b-new:t1"}, {"tab_id": "w-b-new:t2"}}
	closeCreatedWorkspaceOnFailure(sock, ws, ph)
	if len(closedWS) != 0 {
		t.Fatalf("closed non-empty workspace with concurrent tab: %v", closedWS)
	}
	// When only the untouched placeholder tab remains, cleanup closes the workspace.
	tabsForNew = []map[string]any{{"tab_id": "w-b-new:t1"}}
	closeCreatedWorkspaceOnFailure(sock, "w-a-tag", "")
	closeCreatedWorkspaceOnFailure(sock, ws, ph)
	if len(closedWS) != 1 || closedWS[0] != "w-b-new" {
		t.Fatalf("expected only newly created empty workspace w-b-new to close on failure, got %v", closedWS)
	}
}

func TestHerdrTabLabelTruncationAndMatch(t *testing.T) {
	if got := herdrTabLabel("Later title"); got != "Later title" {
		t.Fatalf("short title changed: %q", got)
	}
	longASCII := "SSH Agent Harbor Session Management"
	got := herdrTabLabel(longASCII)
	if ansi.StringWidth(got) > herdrTabLabelMaxCols || !stringsHasSuffix(got, "…") {
		t.Fatalf("unexpected truncated ASCII tab label: %q (width %d)", got, ansi.StringWidth(got))
	}
	if stringsHasSuffix(got, " …") {
		t.Fatalf("truncated label has trailing space before ellipsis: %q", got)
	}
	longCJK := "调研会话状态栏与远端工作区对齐实现方案"
	gotCJK := herdrTabLabel(longCJK)
	if ansi.StringWidth(gotCJK) > herdrTabLabelMaxCols || !stringsHasSuffix(gotCJK, "…") {
		t.Fatalf("unexpected truncated CJK tab label: %q (width %d)", gotCJK, ansi.StringWidth(gotCJK))
	}
	if !herdrTabLabelMatches(got, longASCII, "Next") || !herdrTabLabelMatches(longASCII, longASCII, "Next") {
		t.Fatal("herdrTabLabelMatches rejected generated or legacy label")
	}
	if herdrTabLabelMatches("Manual Tab", longASCII, "Next") {
		t.Fatal("herdrTabLabelMatches accepted unrelated manual Herdr tab label")
	}
}

func stringsHasSuffix(s, suffix string) bool {
	return len(s) >= len(suffix) && s[len(s)-len(suffix):] == suffix
}
