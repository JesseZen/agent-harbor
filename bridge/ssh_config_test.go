package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoadSSHConfigHostsParsesIncludesWildcardsAndMatch(t *testing.T) {
	home := t.TempDir()
	sshDir := filepath.Join(home, ".ssh")
	confD := filepath.Join(sshDir, "config.d")
	if err := os.MkdirAll(confD, 0700); err != nil {
		t.Fatal(err)
	}
	mainCfg := `
# Global defaults
Include config.d/*.conf

Host workbox build-* !build-bad
  HostName 10.0.0.10
  User dev
  Port 2222
  IdentityFile ~/.ssh/id_ed25519 # inline comment

Match host workbox exec "true"
  User ignored-match-user

Host lab
  HostName=10.0.0.20

Host *
  User fallback-user
  Port 2200
`
	incCfg := `
Host gpu-box
  HostName 192.168.1.50
  User ml
  ProxyJump bastion
`
	if err := os.WriteFile(filepath.Join(sshDir, "config"), []byte(mainCfg), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(confD, "10-gpu.conf"), []byte(incCfg), 0600); err != nil {
		t.Fatal(err)
	}

	hosts := loadSSHConfigHosts(home)
	if len(hosts) != 3 {
		t.Fatalf("expected 3 concrete hosts, got %d: %+v", len(hosts), hosts)
	}
	if hosts[0].Alias != "gpu-box" || hosts[0].HostName != "192.168.1.50" || hosts[0].User != "ml" || hosts[0].Port != "2200" || hosts[0].ProxyJump != "bastion" {
		t.Fatalf("unexpected gpu-box: %+v", hosts[0])
	}
	if hosts[1].Alias != "workbox" || hosts[1].HostName != "10.0.0.10" || hosts[1].User != "dev" || hosts[1].Port != "2222" || hosts[1].IdentityFile != "~/.ssh/id_ed25519" {
		t.Fatalf("unexpected workbox: %+v", hosts[1])
	}
	if hosts[2].Alias != "lab" || hosts[2].HostName != "10.0.0.20" || hosts[2].User != "fallback-user" || hosts[2].Port != "2200" {
		t.Fatalf("unexpected lab: %+v", hosts[2])
	}
}

func TestParseSSHTargetInputNormalizationAndSafety(t *testing.T) {
	cases := []struct {
		raw      string
		port     string
		want     string
		wantName string
		wantErr  bool
	}{
		{raw: "workbox", want: "workbox", wantName: "workbox"},
		{raw: "dev@10.0.0.5", want: "dev@10.0.0.5", wantName: "10.0.0.5"},
		{raw: "dev@10.0.0.5:2222", want: "ssh://dev@10.0.0.5:2222", wantName: "10.0.0.5"},
		{raw: "dev@10.0.0.5", port: "2222", want: "ssh://dev@10.0.0.5:2222", wantName: "10.0.0.5"},
		{raw: "workbox", port: "2200", want: "ssh://workbox:2200", wantName: "workbox"},
		{raw: "ssh -p 2222 -v dev@build.internal", want: "ssh://dev@build.internal:2222", wantName: "build.internal"},
		{raw: "ssh -l alice -p2200 10.0.0.8", want: "ssh://alice@10.0.0.8:2200", wantName: "10.0.0.8"},
		{raw: "::1", want: "::1", wantName: "::1"},
		{raw: "dev@::1", want: "dev@::1", wantName: "::1"},
		{raw: "dev@10.0.0.5:2222", port: "2222", want: "ssh://dev@10.0.0.5:2222", wantName: "10.0.0.5"},
		// Unsafe / unpreserved / ambiguous flags and invalid inputs must fail closed.
		{raw: "ssh -i ~/.ssh/id_ed25519 dev@build.internal", wantErr: true},
		{raw: "ssh -F /tmp/other_ssh_config workbox", wantErr: true},
		{raw: "ssh -J bastion workbox", wantErr: true},
		{raw: "ssh -o HostName=10.0.0.99 workbox", wantErr: true},
		{raw: "ssh -4 dev@host", wantErr: true},
		{raw: "ssh -p 2222 -p 2200 dev@host", wantErr: true},
		{raw: "ssh -l alice bob@host", wantErr: true},
		{raw: "ssh://dev@[::1]:2222", wantErr: true},
		{raw: "dev@::1", port: "2222", wantErr: true},
		{raw: "", wantErr: true},
		{raw: "-oProxyCommand=evil", wantErr: true},
		{raw: "user:secret@host", wantErr: true},
		{raw: "ssh://user:secret@host:22", wantErr: true},
		{raw: "dev@host:2222", port: "2200", wantErr: true},
		{raw: "dev@host:99999", wantErr: true},
		{raw: "dev@host\nwhoami", wantErr: true},
		{raw: "ssh dev@host ls -la", wantErr: true},
	}

	for _, tc := range cases {
		got, err := parseSSHTargetInput(tc.raw, tc.port)
		if tc.wantErr {
			if err == nil {
				t.Fatalf("parseSSHTargetInput(%q, %q) succeeded unexpectedly: %+v", tc.raw, tc.port, got)
			}
			continue
		}
		if err != nil {
			t.Fatalf("parseSSHTargetInput(%q, %q) failed: %v", tc.raw, tc.port, err)
		}
		if got.Target != tc.want || got.DefaultName != tc.wantName {
			t.Fatalf("parseSSHTargetInput(%q, %q) = (%q, name=%q), want (%q, name=%q)", tc.raw, tc.port, got.Target, got.DefaultName, tc.want, tc.wantName)
		}
	}
}

func TestSSHConfigHostKeyDirectivesAndRecoveryHints(t *testing.T) {
	home := t.TempDir()
	sshDir := filepath.Join(home, ".ssh")
	if err := os.MkdirAll(sshDir, 0700); err != nil {
		t.Fatal(err)
	}
	cfgText := `
Host cnb
  HostName cnb.space
  StrictHostKeyChecking no
  UserKnownHostsFile /dev/null

Host strictbox
  HostName 10.0.0.10
  StrictHostKeyChecking accept-new
`
	if err := os.WriteFile(filepath.Join(sshDir, "config"), []byte(cfgText), 0600); err != nil {
		t.Fatal(err)
	}
	hosts := loadSSHConfigHosts(home)
	cnb, ok := matchSSHConfigHost("cnb", hosts)
	if !ok {
		t.Fatalf("expected cnb host in %+v", hosts)
	}
	if !sshStrictHostKeyDisabled(cnb.StrictHostKeyChecking) || !sshKnownHostsDisabled(cnb.UserKnownHostsFile) {
		t.Fatalf("expected disabled host-key directives on cnb, got: %+v", cnb)
	}
	strict, ok := matchSSHConfigHost("strictbox", hosts)
	if !ok {
		t.Fatalf("expected strictbox host in %+v", hosts)
	}
	if sshStrictHostKeyDisabled(strict.StrictHostKeyChecking) || sshKnownHostsDisabled(strict.UserKnownHostsFile) {
		t.Fatalf("accept-new must not be flagged as disabled: %+v", strict)
	}
	if sshKnownHostsDisabled("/dev/null ~/.ssh/known_hosts") {
		t.Fatal("mixed known_hosts paths should not count as disabled")
	}
	if !sshKnownHostsDisabled(`"/dev/null" none`) {
		t.Fatal("all-null known_hosts paths should count as disabled")
	}

	resolved := parseSSHConfigResolveOutput("user secret-token\nhostname cnb.space\nport 2222\nstricthostkeychecking false\nuserknownhostsfile /dev/null\n")
	if resolved.HostName != "cnb.space" || resolved.Port != "2222" || !sshStrictHostKeyDisabled(resolved.StrictHostKeyChecking) || !sshKnownHostsDisabled(resolved.UserKnownHostsFile) {
		t.Fatalf("unexpected resolved host-key config: %+v", resolved)
	}

	errUnknown := "No RSA host key is known for cnb.space and you have requested strict checking. Host key verification failed."
	if !isSSHHostKeyError(errUnknown) || sshHostKeyChangedError(errUnknown) {
		t.Fatalf("unexpected classification for unknown host key error")
	}
	hintNull := sshHostKeyRecoveryHint("cnb", errUnknown, resolved)
	for _, want := range []string{"UserKnownHostsFile /dev/null", "StrictHostKeyChecking no", "ssh cnb"} {
		if !strings.Contains(hintNull, want) {
			t.Fatalf("expected %q in recovery hint: %s", want, hintNull)
		}
	}

	errChanged := "WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED! Host key verification failed."
	if !isSSHHostKeyError(errChanged) || !sshHostKeyChangedError(errChanged) {
		t.Fatalf("unexpected classification for changed host key error")
	}
	defaultResolved := parseSSHConfigResolveOutput("hostname cnb.space\nport 2222\nstricthostkeychecking ask\nuserknownhostsfile ~/.ssh/known_hosts\n")
	hintChanged := sshHostKeyRecoveryHint("cnb", errChanged, defaultResolved)
	if !strings.Contains(hintChanged, "ssh-keygen -R '[cnb.space]:2222'") || !strings.Contains(hintChanged, "ssh cnb") {
		t.Fatalf("unexpected changed-key hint: %s", hintChanged)
	}

	// HostKeyAlias + custom UserKnownHostsFile + StrictHostKeyChecking=yes/BatchMode=yes.
	customCfg := parseSSHConfigResolveOutput("hostname 10.0.0.5\nhostkeyalias prod-alias\nport 2222\nbatchmode yes\nstricthostkeychecking yes\nuserknownhostsfile /tmp/custom_known_hosts\n")
	hintCustomChanged := sshHostKeyRecoveryHint("prod", errChanged, customCfg)
	if !strings.Contains(hintCustomChanged, "ssh-keygen -f /tmp/custom_known_hosts -R prod-alias") || !strings.Contains(hintCustomChanged, "ssh -o BatchMode=no -o StrictHostKeyChecking=ask prod") {
		t.Fatalf("expected HostKeyAlias, -f custom known_hosts, and interactive ssh override: %s", hintCustomChanged)
	}
	hintStrictUnknown := sshHostKeyRecoveryHint("prod", errUnknown, customCfg)
	if !strings.Contains(hintStrictUnknown, "ssh -o BatchMode=no -o StrictHostKeyChecking=ask prod") {
		t.Fatalf("expected interactive ssh override for BatchMode/StrictHostKeyChecking=yes: %s", hintStrictUnknown)
	}
	hintEmptyTarget := sshHostKeyRecoveryHint("", errChanged, sshHostKeyConfig{})
	if strings.Contains(hintEmptyTarget, "ssh-keygen -R ''") {
		t.Fatalf("empty target must not emit empty ssh-keygen argument: %s", hintEmptyTarget)
	}

	// Offending file path with spaces from OpenSSH diagnostic + ControlPath + accept-new + mixed /dev/null first entry.
	errOffending := "WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED!\nOffending RSA key in /tmp/my ssh/known_hosts2:14\nHost key verification failed."
	muxCfg := parseSSHConfigResolveOutput("hostname cnb.space\nport 22\ncontrolpath /tmp/ctl\nstricthostkeychecking accept-new\nuserknownhostsfile /dev/null /tmp/work_hosts\n")
	hintOffending := sshHostKeyRecoveryHint("cnb", errOffending, muxCfg)
	if !strings.Contains(hintOffending, "ssh-keygen -f '/tmp/my ssh/known_hosts2' -R cnb.space") {
		t.Fatalf("expected offending known_hosts file with spaces to be quoted: %s", hintOffending)
	}
	if !strings.Contains(hintOffending, "ssh -o ControlMaster=no -o ControlPath=none -o BatchMode=no -o StrictHostKeyChecking=ask cnb") {
		t.Fatalf("expected ControlPath and accept-new overrides in trust command: %s", hintOffending)
	}
	hintMixedFirstNull := sshHostKeyRecoveryHint("cnb", errUnknown, muxCfg)
	if !strings.Contains(hintMixedFirstNull, "Remove UserKnownHostsFile /dev/null /tmp/work_hosts") {
		t.Fatalf("expected mixed /dev/null-first UserKnownHostsFile warning: %s", hintMixedFirstNull)
	}
}

func TestResolveSSHHostKeyConfigDoesNotHangOnLingeringChild(t *testing.T) {
	dir := t.TempDir()
	sshStub := `#!/bin/sh
if [ "$1" = "-G" ]; then
  sleep 30 &
  exec sleep 30
fi
exit 1
`
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte(sshStub), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	cfg := resolveSSHHostKeyConfig(ctx, "cnb")
	elapsed := time.Since(start)
	if cfg.HostName != "" {
		t.Fatalf("expected empty config on timed-out ssh -G, got: %+v", cfg)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("resolveSSHHostKeyConfig hung on lingering child: %v", elapsed)
	}
}
