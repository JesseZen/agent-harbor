package main

import (
	"os"
	"path/filepath"
	"testing"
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
