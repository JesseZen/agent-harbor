package main

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	agyClient             = "agy"
	agyLabel              = "Antigravity CLI"
	agyIntegrationTarget  = "antigravity_cli"
	agyIntegrationCommand = "antigravity-cli"
	agyIdentitySource     = "herdr:" + agyIntegrationTarget
)

var agyVersionPattern = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(?:[-+][a-zA-Z0-9.+-]+)?$`)

func nativeAGYPath() (string, error) {
	path, err := exec.LookPath(agyClient)
	if err != nil || !nativeExecutable(path) {
		return "", errors.New("install the official native Antigravity CLI (agy) on PATH")
	}
	return filepath.Abs(path)
}

func agyVersion(env []string) string {
	path, err := nativeAGYPath()
	if err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "--version")
	cmd.Env = env
	out, err := cmd.Output()
	version := strings.TrimSpace(string(out))
	if err != nil || len(version) > 80 || !agyVersionPattern.MatchString(version) {
		return ""
	}
	return version
}

func clientLabel(client string) string {
	switch client {
	case agyClient:
		return agyLabel
	case claudeClient:
		return claudeLabel
	}
	return client
}

func validClientReference(client string, ref herdrIdentity) bool {
	if ref.Agent != client || ref.Source == "" || ref.Kind == "" || ref.Value == "" {
		return false
	}
	if client == claudeClient {
		return ref.Source == claudeIdentitySource && ref.Kind == "id" && claudeUUID.MatchString(ref.Value)
	}
	return client != agyClient || ref.Source == agyIdentitySource && ref.Kind == "id" && selectionTextValid(ref.Value, 256) && !strings.HasPrefix(ref.Value, "-")
}

// isBlockedAntigravityProvider reports whether a Magpie provider ID belongs to
// Google Antigravity or its CLI/plugin wrappers. Harbor prohibits routing any
// client through Magpie Antigravity providers.
func isBlockedAntigravityProvider(provider string) bool {
	v := strings.ToLower(strings.TrimSpace(provider))
	switch v {
	case "antigravity", "agy-cli", "antigravity-plugin", "@magpie-community/opencode-agy-cli-auth", "@magpie-community/opencode-antigravity-auth":
		return true
	}
	return strings.HasPrefix(v, "antigravity-") ||
		strings.HasPrefix(v, "agy-cli-") ||
		strings.Contains(v, "opencode-agy-cli-auth") ||
		strings.Contains(v, "opencode-antigravity-auth")
}

// isBlockedAntigravityModelID reports whether a Magpie model or route ID
// directly targets a blocked Antigravity provider.
func isBlockedAntigravityModelID(id string) bool {
	trimmed := strings.ToLower(strings.TrimSpace(id))
	if trimmed == "" {
		return false
	}
	if isBlockedAntigravityProvider(trimmed) {
		return true
	}
	prefix, _, ok := strings.Cut(trimmed, "/")
	return ok && isBlockedAntigravityProvider(prefix)
}

func isBlockedAntigravityCatalogModel(model catalogModel) bool {
	return isBlockedAntigravityModelID(model.ID) || isBlockedAntigravityProvider(model.OwnedBy)
}
