package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func writeAGYSystemCredential(ctx context.Context, env []string, payload []byte) error {
	busAddress, err := agyLocalSecretServiceAddress(environmentValue(env, "DBUS_SESSION_BUS_ADDRESS"), environmentValue(env, "XDG_RUNTIME_DIR"))
	if err != nil {
		return err
	}
	tool, err := exec.LookPath("secret-tool")
	if err != nil {
		return errors.New("install secret-tool and unlock the current user's Secret Service before importing Antigravity credentials")
	}
	cmd := exec.CommandContext(ctx, tool, "store", "--label=gemini", "service", "gemini", "username", "antigravity")
	cmd.Env = replaceEnvironment(env, map[string]*string{"DBUS_SESSION_BUS_ADDRESS": &busAddress})
	cmd.Stdin = bytes.NewReader(payload)
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return errors.New("Linux Secret Service update could not be confirmed before cancellation; check the shared login before retrying")
		}
		return errors.New("could not update the Antigravity login in Linux Secret Service; check that the keyring is available and unlocked")
	}
	return nil
}

func agyLocalSecretServiceAddress(address, runtimeDir string) (string, error) {
	if address == "" {
		if runtimeDir == "" {
			runtimeDir = fmt.Sprintf("/run/user/%d", os.Getuid())
		}
		if !filepath.IsAbs(runtimeDir) {
			return "", errors.New("XDG_RUNTIME_DIR must be absolute to locate the local Linux Secret Service")
		}
		socket := filepath.Join(runtimeDir, "bus")
		if info, err := os.Stat(socket); err != nil || info.Mode()&os.ModeSocket == 0 {
			return "", errors.New("local D-Bus session socket not found; start the Linux Secret Service")
		}
		return "unix:path=" + strings.ReplaceAll(url.QueryEscape(socket), "+", "%20"), nil
	}
	for _, entry := range strings.Split(address, ";") {
		options, ok := strings.CutPrefix(entry, "unix:")
		if !ok || !agyUnixBusEndpoint(options) {
			return "", errors.New("Antigravity import requires a local Unix D-Bus session address")
		}
	}
	return address, nil
}

func agyUnixBusEndpoint(options string) bool {
	endpoint := false
	for _, option := range strings.Split(options, ",") {
		key, raw, ok := strings.Cut(option, "=")
		value, err := url.PathUnescape(raw)
		if !ok || err != nil || value == "" || strings.ContainsRune(value, 0) {
			return false
		}
		switch key {
		case "guid":
			continue
		case "path":
			if !filepath.IsAbs(value) {
				return false
			}
		case "abstract":
		default:
			return false
		}
		if endpoint {
			return false
		}
		endpoint = true
	}
	return endpoint
}
