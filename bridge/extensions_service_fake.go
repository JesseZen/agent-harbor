package main

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
)

func (f *fakeApplicationService) HookTemplatesV2(_ context.Context, scope extensionScope) ([]hookTemplate, error) {
	norm := normalizeExtensionScope(scope)
	if err := f.extCall("ext-hook-templates:" + string(norm.EnvKind)); err != nil {
		return nil, err
	}
	client := agyClient
	if norm.EnvKind == extEnvCodex {
		client = "codex"
	}
	return append([]hookTemplate(nil), hookTemplatesForClient(client)...), nil
}

func (f *fakeApplicationService) InspectRulesV2(_ context.Context, scope extensionScope) (rulesSnapshot, error) {
	norm := normalizeExtensionScope(scope)
	snap, _, _ := fakeScopeLookup(f.ExtRulesV2, norm)
	snap.Scope = norm
	if snap.Entries == nil {
		snap.Entries = []rulesEntry{}
	}
	return snap, f.extCall("ext-rules-inspect:" + norm.scopeKey())
}

func (f *fakeApplicationService) CreateRulesV2(_ context.Context, scope extensionScope, target rulesCreateTarget, name string) (string, error) {
	file, err := target.file(name)
	if err != nil {
		return "", err
	}
	path := filepath.Join(target.location.root, file)
	return path, f.extCall("ext-rules-create:" + scope.scopeKey() + ":" + path)
}

func (f *fakeApplicationService) ResolveExtensionConfigPathV2(_ context.Context, scope extensionScope, category extensionCategory, itemConfigPath string) (string, error) {
	norm := normalizeExtensionScope(scope)
	if err := f.extCall("ext-resolve-config:" + string(category)); err != nil {
		return "", err
	}
	if trimmed := strings.TrimSpace(itemConfigPath); trimmed != "" {
		return trimmed, nil
	}
	switch category {
	case extCatHooks:
		return "/tmp/harbor-fake/" + workspaceHooksFileName, nil

	case extCatMCP:
		switch norm.EnvKind {
		case extEnvCodex:
			if norm.Binding == nil || norm.Binding.Client != "codex" {
				return "", errors.New("Codex scope requires a valid Codex Profile binding")
			}
			if resolved, err := f.ResolveProfileClient(profileClientRequest{Binding: *norm.Binding}); err == nil && strings.TrimSpace(resolved.Home) != "" {
				return filepath.Join(filepath.Clean(resolved.Home), "config.toml"), nil
			}
			return "/profiles/codex/config.toml", nil

		case extEnvAGY:
			return "/home/test/.gemini/config/mcp_config.json", nil

		default:
			if proj := norm.normalizedProjectDir(); proj != "" {
				return filepath.Join(proj, ".codex", "config.toml"), nil
			}
			return "", errors.New("select a Codex Profile or Antigravity environment to edit MCP configuration")
		}

	default:
		return "", errors.New("No editable configuration file path for the selected item.")
	}
}
