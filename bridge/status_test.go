package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStatusShowsCompactDefaultDirectShortcut(t *testing.T) {
	b := newTestBridge(t)
	b.sessions()
	out, err := b.command("_status")
	if err != nil {
		t.Fatal(out, err)
	}
	if strings.TrimSpace(out) != "⚓ F2" {
		t.Fatalf("expected compact '⚓ F2', got %q", strings.TrimSpace(out))
	}
}

func TestStatusReflectsCustomShortcutsWithoutNetworkProbes(t *testing.T) {
	cases := []struct {
		name      string
		shortcuts shortcutPreferences
		want      string
	}{
		{
			name:      "prefix only",
			shortcuts: shortcutPreferences{Harbor: "prefix+a", Settings: "prefix+,", Magpie: "prefix+m"},
			want:      "⚓ ^B a",
		},
		{
			name:      "direct ctrl key preferred over prefix",
			shortcuts: shortcutPreferences{Harbor: "prefix+a ctrl+g", Settings: "prefix+,", Magpie: "prefix+m"},
			want:      "⚓ ^G",
		},
		{
			name:      "alt key formatted cleanly",
			shortcuts: shortcutPreferences{Harbor: "alt+a", Settings: "prefix+,", Magpie: "prefix+m"},
			want:      "⚓ Alt+A",
		},
		{
			name:      "custom prefix",
			shortcuts: shortcutPreferences{Harbor: "prefix+t", Settings: "prefix+,", Magpie: "prefix+m", Prefix: "ctrl+a"},
			want:      "⚓ ^A t",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("AGENT_HARBOR_BRIDGE_HOME", root)
			data, err := json.Marshal(tc.shortcuts)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, "shortcuts.json"), data, 0600); err != nil {
				t.Fatal(err)
			}
			if got := harborStatus(); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestStatusFallsBackToIconOnInvalidShortcuts(t *testing.T) {
	root := t.TempDir()
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", root)
	if err := os.WriteFile(filepath.Join(root, "shortcuts.json"), []byte(`{invalid`), 0600); err != nil {
		t.Fatal(err)
	}
	if got := harborStatus(); got != "⚓" {
		t.Fatalf("expected '⚓' fallback, got %q", got)
	}
}
