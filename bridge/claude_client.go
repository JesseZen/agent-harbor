package main

import (
	"context"
	"errors"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

const (
	claudeClient         = "claude"
	claudeLabel          = "Claude Code"
	claudeIdentitySource = "herdr:claude"
)

var claudeUUID = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func claudeVersion(env []string) string {
	binary, err := resolveNeutralCLIBinary(claudeClient, claudeClient, env)
	if err != nil {
		return ""
	}
	return claudeVersionForBinary(binary, env)
}

func claudeVersionForBinary(binary string, env []string) string {
	out, err := claudeProbe(binary, "", env, "--version")
	version := strings.TrimSuffix(strings.TrimSpace(string(out)), " (Claude Code)")
	if err != nil || len(version) > 80 || !agyVersionPattern.MatchString(version) {
		return ""
	}
	return version
}

func claudeProbe(binary, dir string, env []string, args ...string) ([]byte, error) {
	out, _, err := claudeProbeWithStderr(binary, dir, env, args...)
	return out, err
}

func claudeProbeWithStderr(binary, dir string, env []string, args ...string) ([]byte, []byte, error) {
	return claudeProbeContext(context.Background(), binary, dir, env, args...)
}

func claudeProbeContext(ctx context.Context, binary, dir string, env []string, args ...string) ([]byte, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Dir, cmd.Env = dir, env
	cmd.WaitDelay = 100 * time.Millisecond
	out := &limitedBuffer{limit: 1 << 20}
	stderr := &limitedBuffer{limit: 16 << 10}
	cmd.Stdout, cmd.Stderr = out, stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		return out.data, stderr.data, ctx.Err()
	}
	if len(out.data) >= out.limit {
		return nil, nil, errors.New("Claude Code probe exceeded its output limit")
	}
	return out.data, stderr.data, err
}
