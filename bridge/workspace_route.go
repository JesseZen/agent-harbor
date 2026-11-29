package main

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

const (
	harborWorkspaceMetadataSource = "agent-harbor"
	harborWorkspaceDirToken       = "harbor_dir"
	herdrTabLabelMaxCols          = 22
)

// workspaceDirTag returns a fixed 32-char lowercase hex fingerprint so long
// paths never hit Herdr's 80-char metadata token truncation limit.
func workspaceDirTag(canonicalDir string) string {
	if canonicalDir == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(canonicalDir))
	return hex.EncodeToString(sum[:16])
}

func canonicalWorkspaceDir(dir string) string {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return ""
	}
	cleaned := filepath.Clean(dir)
	if resolved, err := filepath.EvalSymlinks(cleaned); err == nil && resolved != "" {
		return filepath.Clean(resolved)
	}
	return cleaned
}

type herdrWorkspaceEntry struct {
	WorkspaceID string            `json:"workspace_id"`
	Label       string            `json:"label"`
	Tokens      map[string]string `json:"tokens"`
	Worktree    *struct {
		CheckoutPath string `json:"checkout_path"`
	} `json:"worktree"`
}

// resolveOrCreateSessionWorkspace routes a Harbor tab session to the Herdr
// workspace matching its project directory, creating a dedicated workspace when
// none matches. On RPC failure (for example in minimal test stubs without a
// live Herdr socket), it returns ok=false so callers keep default placement.
func resolveOrCreateSessionWorkspace(socket, dir string) (workspaceID, placeholderTabID string, ok bool) {
	target := canonicalWorkspaceDir(dir)
	if socket == "" || target == "" {
		return "", "", false
	}
	var listed struct {
		Workspaces []herdrWorkspaceEntry `json:"workspaces"`
	}
	if err := agentRPC(socket, "workspace.list", map[string]any{}, &listed); err != nil {
		return "", "", false
	}
	targetTag := workspaceDirTag(target)
	for _, ws := range listed.Workspaces {
		if ws.WorkspaceID == "" {
			continue
		}
		if tagged := strings.TrimSpace(ws.Tokens[harborWorkspaceDirToken]); tagged != "" && (tagged == targetTag || canonicalWorkspaceDir(tagged) == target) {
			return ws.WorkspaceID, "", true
		}
	}
	for _, ws := range listed.Workspaces {
		if ws.WorkspaceID == "" || ws.Worktree == nil {
			continue
		}
		if canonicalWorkspaceDir(ws.Worktree.CheckoutPath) == target {
			return ws.WorkspaceID, "", true
		}
	}
	var panes struct {
		Panes []struct {
			WorkspaceID   string `json:"workspace_id"`
			CWD           string `json:"cwd"`
			ForegroundCWD string `json:"foreground_cwd"`
		} `json:"panes"`
	}
	if err := agentRPC(socket, "pane.list", map[string]any{}, &panes); err == nil {
		byWS := map[string][]string{}
		for _, p := range panes.Panes {
			if p.WorkspaceID == "" {
				continue
			}
			cwd := p.CWD
			if cwd == "" {
				cwd = p.ForegroundCWD
			}
			if canon := canonicalWorkspaceDir(cwd); canon != "" {
				byWS[p.WorkspaceID] = append(byWS[p.WorkspaceID], canon)
			}
		}
		for _, ws := range listed.Workspaces {
			if strings.TrimSpace(ws.Tokens[harborWorkspaceDirToken]) != "" ||
				(ws.Worktree != nil && canonicalWorkspaceDir(ws.Worktree.CheckoutPath) != "") {
				continue
			}
			dirs := byWS[ws.WorkspaceID]
			if len(dirs) == 0 {
				continue
			}
			allMatch := true
			for _, d := range dirs {
				if d != target {
					allMatch = false
					break
				}
			}
			if allMatch {
				return ws.WorkspaceID, "", true
			}
		}
	}
	var created struct {
		Workspace struct {
			WorkspaceID string `json:"workspace_id"`
		} `json:"workspace"`
		Tab struct {
			TabID string `json:"tab_id"`
		} `json:"tab"`
	}
	if err := agentRPC(socket, "workspace.create", map[string]any{"cwd": dir, "focus": false}, &created); err != nil || created.Workspace.WorkspaceID == "" {
		return "", "", false
	}
	_ = agentRPC(socket, "workspace.report_metadata", map[string]any{
		"workspace_id": created.Workspace.WorkspaceID,
		"source":       harborWorkspaceMetadataSource,
		"tokens":       map[string]string{harborWorkspaceDirToken: targetTag},
	}, &map[string]any{})
	return created.Workspace.WorkspaceID, created.Tab.TabID, true
}

func closeWorkspacePlaceholderTab(socket, placeholderTabID, openedTabID string) {
	if socket == "" || placeholderTabID == "" || openedTabID == "" || placeholderTabID == openedTabID {
		return
	}
	_ = agentRPC(socket, "tab.close", map[string]any{"tab_id": placeholderTabID}, &map[string]any{})
}

func closeCreatedWorkspaceOnFailure(socket, workspaceID, placeholderTabID string) {
	if socket == "" || workspaceID == "" || placeholderTabID == "" {
		return
	}
	var tabs struct {
		Tabs []struct {
			TabID string `json:"tab_id"`
		} `json:"tabs"`
	}
	if err := agentRPC(socket, "tab.list", map[string]any{"workspace_id": workspaceID}, &tabs); err != nil {
		return
	}
	if len(tabs.Tabs) != 1 || tabs.Tabs[0].TabID != placeholderTabID {
		return
	}
	_ = agentRPC(socket, "workspace.close", map[string]any{"workspace_id": workspaceID}, &map[string]any{})
}

func herdrTabLabel(name string) string {
	name = strings.TrimSpace(name)
	if name == "" || ansi.StringWidth(name) <= herdrTabLabelMaxCols {
		return name
	}
	prefix := strings.TrimRight(ansi.Truncate(name, herdrTabLabelMaxCols-1, ""), " \t")
	if prefix == "" {
		return ansi.Truncate(name, herdrTabLabelMaxCols, "…")
	}
	return prefix + "…"
}

func herdrTabLabelMatches(label, current, next string) bool {
	if label == "" {
		return true
	}
	return label == current || label == next || label == herdrTabLabel(current) || label == herdrTabLabel(next)
}
