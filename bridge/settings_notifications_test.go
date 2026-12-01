package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
)

type parsedHerdrNotificationConfig struct {
	UI struct {
		MobileWidthThreshold int `toml:"mobile_width_threshold"`
		Toast                *struct {
			Delivery     string `toml:"delivery"`
			DelaySeconds int    `toml:"delay_seconds"`
		} `toml:"toast"`
		Sound *struct {
			Enabled bool `toml:"enabled"`
		} `toml:"sound"`
	} `toml:"ui"`
	Keys struct {
		ToggleSidebar string `toml:"toggle_sidebar"`
		Command       []struct {
			Type        string `toml:"type"`
			Command     string `toml:"command"`
			Description string `toml:"description"`
		} `toml:"command"`
	} `toml:"keys"`
}

func TestHerdrNotificationsDefaultBackwardCompatible(t *testing.T) {
	bin := "/tmp/agent-harbor"
	wantDefault := `onboarding = false

[update]
version_check = false
manifest_check = false

[session]
resume_agents_on_restore = false

[ui]
agent_panel_sort = "spaces"
tab_bar_right = []

[ui.sidebar.agents]
row_gap = 0
rows = [
  ["state_icon", { token = "pane", fg = "#cdd6f4", bold = true, dim = false }, { token = "agent", fg = "#89b4fa", bold = false, rules = [{ equals = "claude", fg = "#fab387" }, { equals = "pi", fg = "#94e2d5" }] }],
  [{ token = "$bg", fg = "#f9e2af" }, { token = "$ctx_warn", fg = "#f9e2af" }, { token = "$ctx_crit", fg = "#f38ba8" }, { token = "$quota_warn", fg = "#f9e2af" }, { token = "$quota_crit", fg = "#f38ba8" }],
]

[[keys.command]]
key = ["prefix+a", "f2"]
type = "popup"
command = "'/tmp/agent-harbor' _app"
description = "Agent Harbor sessions"
width = "80%"
height = "80%"

[[keys.command]]
key = "prefix+m"
type = "popup"
command = "'/tmp/agent-harbor' _magpie"
description = "Manage Magpie connections"
width = "80%"
height = "80%"

[[keys.command]]
key = "prefix+,"
type = "popup"
command = "'/tmp/agent-harbor' _settings"
description = "Agent Harbor settings"
width = "80%"
height = "80%"
`

	def := defaultShortcuts()
	gotDefault := configWithShortcuts(bin, def)
	if gotDefault != wantDefault {
		t.Fatalf("default herdr.toml drifted:\n--- got ---\n%s\n--- want ---\n%s", gotDefault, wantDefault)
	}
	if !recognizedHerdrConfig(gotDefault, bin, def) {
		t.Fatal("recognizedHerdrConfig rejected default config")
	}
	if got := generatedConfigExecutable(gotDefault, def); got != bin {
		t.Fatalf("generatedConfigExecutable(default) = %q, want %q", got, bin)
	}
	if def.effectiveToastDelivery() != "off" {
		t.Fatalf("effectiveToastDelivery() = %q, want off", def.effectiveToastDelivery())
	}

	// Explicit "off" with 0 delay and sound disabled must produce the exact same bytes.
	off := defaultShortcuts()
	off.ToastDelivery = "off"
	gotOff := configWithShortcuts(bin, off)
	if gotOff != wantDefault {
		t.Fatalf("explicit off herdr.toml drifted:\n--- got ---\n%s\n--- want ---\n%s", gotOff, wantDefault)
	}
	if !recognizedHerdrConfig(gotOff, bin, off) || !recognizedHerdrConfig(gotOff, bin, def) {
		t.Fatal("recognizedHerdrConfig rejected explicit off config")
	}

	// Legacy templates must still be recognized for defaultShortcuts().
	for name, cfg := range map[string]string{
		"previousCompact": previousCompactConfigWithShortcuts(bin, def),
		"previous":        previousConfigWithShortcuts(bin, def),
		"legacyDefault":   configWithShortcuts(bin, legacyDefaultShortcuts()),
		"legacyHerdr":     legacyHerdrConfig(bin),
	} {
		if !recognizedHerdrConfig(cfg, bin, def) {
			t.Fatalf("recognizedHerdrConfig rejected %s", name)
		}
		if got := generatedConfigExecutable(cfg, def); got != bin {
			t.Fatalf("generatedConfigExecutable(%s) = %q, want %q", name, got, bin)
		}
	}

	// Default shortcuts JSON must omit all notification fields.
	raw, err := json.Marshal(def)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"toast_delivery", "toast_delay_seconds", "sound_enabled"} {
		if strings.Contains(string(raw), key) {
			t.Fatalf("default shortcuts.json should omit %q: %s", key, raw)
		}
	}
}

func TestHerdrNotificationsConfigGenerationAndRoundTrip(t *testing.T) {
	bin := "/tmp/agent-harbor"
	cases := []struct {
		name             string
		mutate           func(*shortcutPreferences)
		wantToast        bool
		wantDelivery     string
		wantDelay        int
		wantSound        bool
		wantSoundEnabled bool
	}{
		{
			name: "herdr_only",
			mutate: func(p *shortcutPreferences) {
				p.ToastDelivery = "herdr"
			},
			wantToast:    true,
			wantDelivery: "herdr",
		},
		{
			name: "terminal_with_delay",
			mutate: func(p *shortcutPreferences) {
				p.ToastDelivery = "terminal"
				p.ToastDelaySeconds = 3
			},
			wantToast:    true,
			wantDelivery: "terminal",
			wantDelay:    3,
		},
		{
			name: "system_with_delay_and_sound",
			mutate: func(p *shortcutPreferences) {
				p.ToastDelivery = "system"
				p.ToastDelaySeconds = 10
				p.SoundEnabled = true
			},
			wantToast:        true,
			wantDelivery:     "system",
			wantDelay:        10,
			wantSound:        true,
			wantSoundEnabled: true,
		},
		{
			name: "delay_only_default_delivery",
			mutate: func(p *shortcutPreferences) {
				p.ToastDelaySeconds = 5
			},
			wantToast: true,
			wantDelay: 5,
		},
		{
			name: "off_with_delay_and_sound",
			mutate: func(p *shortcutPreferences) {
				p.ToastDelivery = "off"
				p.ToastDelaySeconds = 15
				p.SoundEnabled = true
			},
			wantToast:        true,
			wantDelivery:     "",
			wantDelay:        15,
			wantSound:        true,
			wantSoundEnabled: true,
		},
		{
			name: "sound_only",
			mutate: func(p *shortcutPreferences) {
				p.SoundEnabled = true
			},
			wantToast:        false,
			wantSound:        true,
			wantSoundEnabled: true,
		},
		{
			name: "combined_with_mobile_width_and_herdr_keys",
			mutate: func(p *shortcutPreferences) {
				p.MobileWidthThreshold = 80
				p.HerdrKeys.ToggleSidebar = "alt+b"
				p.New = "ctrl+n"
				p.ToastDelivery = "system"
				p.ToastDelaySeconds = 60
				p.SoundEnabled = true
			},
			wantToast:        true,
			wantDelivery:     "system",
			wantDelay:        60,
			wantSound:        true,
			wantSoundEnabled: true,
		},
	}

	herdrBin := findRealHerdr095()

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := defaultShortcuts()
			tc.mutate(&p)

			if err := validateShortcuts(p); err != nil {
				t.Fatalf("validateShortcuts failed: %v", err)
			}

			// Round-trip through shortcuts.json.
			root := t.TempDir()
			raw, err := json.Marshal(p)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, "shortcuts.json"), raw, 0600); err != nil {
				t.Fatal(err)
			}
			loaded, err := readShortcuts(root)
			if err != nil {
				t.Fatalf("readShortcuts failed: %v", err)
			}
			if loaded != p {
				t.Fatalf("shortcuts.json round-trip mismatch: got %+v, want %+v", loaded, p)
			}

			// Render herdr.toml and parse with BurntSushi/toml.
			cfg := configWithShortcuts(bin, p)
			var parsed parsedHerdrNotificationConfig
			if _, err := toml.Decode(cfg, &parsed); err != nil {
				t.Fatalf("BurntSushi/toml failed to parse generated herdr.toml: %v\n%s", err, cfg)
			}
			if tc.wantToast {
				if parsed.UI.Toast == nil {
					t.Fatalf("expected [ui.toast] block in:\n%s", cfg)
				}
				if parsed.UI.Toast.Delivery != tc.wantDelivery {
					t.Fatalf("toast.delivery = %q, want %q", parsed.UI.Toast.Delivery, tc.wantDelivery)
				}
				if parsed.UI.Toast.DelaySeconds != tc.wantDelay {
					t.Fatalf("toast.delay_seconds = %d, want %d", parsed.UI.Toast.DelaySeconds, tc.wantDelay)
				}
			} else if parsed.UI.Toast != nil {
				t.Fatalf("unexpected [ui.toast] block in:\n%s", cfg)
			}
			if tc.wantSound {
				if parsed.UI.Sound == nil || parsed.UI.Sound.Enabled != tc.wantSoundEnabled {
					t.Fatalf("expected [ui.sound] enabled=%v in:\n%s", tc.wantSoundEnabled, cfg)
				}
			} else if parsed.UI.Sound != nil {
				t.Fatalf("unexpected [ui.sound] block in:\n%s", cfg)
			}
			if parsed.UI.MobileWidthThreshold != p.MobileWidthThreshold {
				t.Fatalf("mobile_width_threshold = %d, want %d", parsed.UI.MobileWidthThreshold, p.MobileWidthThreshold)
			}
			if parsed.Keys.ToggleSidebar != p.HerdrKeys.ToggleSidebar {
				t.Fatalf("keys.toggle_sidebar = %q, want %q", parsed.Keys.ToggleSidebar, p.HerdrKeys.ToggleSidebar)
			}
			if len(parsed.Keys.Command) < 3 {
				t.Fatalf("expected >= 3 [[keys.command]] entries, got %d", len(parsed.Keys.Command))
			}

			// Recognition & popup_upgrade compatibility.
			if !recognizedHerdrConfig(cfg, bin, p) {
				t.Fatalf("recognizedHerdrConfig returned false for:\n%s", cfg)
			}
			if got := generatedConfigExecutable(cfg, p); got != bin {
				t.Fatalf("generatedConfigExecutable = %q, want %q", got, bin)
			}
			// Previous templates with the same preferences are also recognized.
			if prev := previousCompactConfigWithShortcuts(bin, p); !recognizedHerdrConfig(prev, bin, p) {
				t.Fatalf("recognizedHerdrConfig rejected previousCompact with notifications")
			}

			// If a real Herdr 0.9.5 binary is installed on this host, verify `herdr config check`.
			if herdrBin != "" {
				cfgPath := filepath.Join(t.TempDir(), "herdr.toml")
				if err := os.WriteFile(cfgPath, []byte(cfg), 0600); err != nil {
					t.Fatal(err)
				}
				cmd := exec.Command(herdrBin, "config", "check")
				cmd.Env = append(os.Environ(), "HERDR_CONFIG_PATH="+cfgPath)
				if out, err := cmd.CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != "config: ok" {
					t.Fatalf("real herdr config check failed: err=%v out=%q\n%s", err, string(out), cfg)
				}
			}
		})
	}
}

func TestHerdrNotificationsValidation(t *testing.T) {
	for _, delivery := range []string{"", "off", "herdr", "terminal", "system"} {
		for _, delay := range []int{0, 1, 5, 60} {
			p := defaultShortcuts()
			p.ToastDelivery = delivery
			p.ToastDelaySeconds = delay
			if err := validateShortcuts(p); err != nil {
				t.Fatalf("expected valid (%q, %d), got %v", delivery, delay, err)
			}
		}
	}

	for _, badDelivery := range []string{"desktop", "macos", "none", "System", "SYSTEM", " system", "herdr ", "bell"} {
		p := defaultShortcuts()
		p.ToastDelivery = badDelivery
		if err := validateShortcuts(p); err == nil {
			t.Fatalf("expected error for invalid ToastDelivery %q", badDelivery)
		}
		if err := updateHerdrNotificationPreferences(t.TempDir(), badDelivery, 0, false); err == nil {
			t.Fatalf("expected updateHerdrNotificationPreferences error for invalid delivery %q", badDelivery)
		}
	}

	for _, badDelay := range []int{-10, -1, 61, 120} {
		p := defaultShortcuts()
		p.ToastDelaySeconds = badDelay
		if err := validateShortcuts(p); err == nil {
			t.Fatalf("expected error for invalid ToastDelaySeconds %d", badDelay)
		}
		if err := updateHerdrNotificationPreferences(t.TempDir(), "system", badDelay, false); err == nil {
			t.Fatalf("expected updateHerdrNotificationPreferences error for invalid delay %d", badDelay)
		}
	}

	// readShortcuts rejects persisted invalid notification settings.
	root := t.TempDir()
	for _, raw := range []string{
		`{"harbor":"prefix+a","settings":"prefix+,","magpie":"prefix+m","toast_delivery":"invalid"}`,
		`{"harbor":"prefix+a","settings":"prefix+,","magpie":"prefix+m","toast_delay_seconds":-1}`,
		`{"harbor":"prefix+a","settings":"prefix+,","magpie":"prefix+m","toast_delay_seconds":61}`,
	} {
		if err := os.WriteFile(filepath.Join(root, "shortcuts.json"), []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := readShortcuts(root); err == nil {
			t.Fatalf("readShortcuts accepted invalid notification JSON: %s", raw)
		}
	}
}

func TestUpdateHerdrNotificationPreferencesPreservesShortcutsAndReloads(t *testing.T) {
	setupWorkspace := func(t *testing.T, running bool, checkFail, reloadFail bool, initial shortcutPreferences) (string, string, string) {
		t.Helper()
		root := t.TempDir()
		if err := os.Chmod(root, 0700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("AGENT_HARBOR_BRIDGE_HOME", root)
		t.Setenv(originalEnvKey, "")
		if err := ensureHome(root); err != nil {
			t.Fatal(err)
		}
		reloadMarker := filepath.Join(root, "reload-count")
		stub := filepath.Join(root, "herdr-stub")
		runningJSON := "false"
		if running {
			runningJSON = "true"
		}
		checkCmd := "echo 'config: ok'"
		if checkFail {
			checkCmd = "exit 1"
		}
		reloadCmd := `echo reloaded >> "` + reloadMarker + `"; echo '{"result":{"type":"config_reload","status":"applied","diagnostics":[]}}'`
		if reloadFail {
			reloadCmd = `echo reloaded >> "` + reloadMarker + `"; exit 1`
		}
		script := "#!/bin/sh\ncase \"$*\" in\n" +
			" *'--version'*) echo 'herdr 0.9.5' ;;\n" +
			" *'session list --json'*) echo '{\"sessions\":[{\"name\":\"agent-harbor\",\"running\":" + runningJSON + "}]}' ;;\n" +
			" *'config check'*) " + checkCmd + " ;;\n" +
			" *'server reload-config'*) " + reloadCmd + " ;;\n" +
			"esac\n"
		if err := os.WriteFile(stub, []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("AGENT_HARBOR_HERDR_BIN", stub)

		_, snapshot, err := managedEnvironment(root)
		if err != nil {
			t.Fatal(err)
		}
		bin, err := resolvedExecutable()
		if err != nil {
			t.Fatal(err)
		}
		if err := writePrivate(filepath.Join(root, "herdr", "config", "herdr.toml"), []byte(configWithShortcuts(bin, initial))); err != nil {
			t.Fatal(err)
		}
		prefsData, err := json.Marshal(initial)
		if err != nil {
			t.Fatal(err)
		}
		if err := writePrivate(filepath.Join(root, "shortcuts.json"), prefsData); err != nil {
			t.Fatal(err)
		}
		if running {
			digest := sha256.Sum256([]byte(snapshot))
			if err := writePrivate(filepath.Join(root, "herdr", "environment.sha256"), []byte(hex.EncodeToString(digest[:]))); err != nil {
				t.Fatal(err)
			}
		}
		return root, bin, reloadMarker
	}

	initial := shortcutPreferences{
		Harbor:               "prefix+t f2",
		Settings:             "prefix+.",
		Magpie:               "prefix+f",
		Prefix:               "ctrl+a",
		New:                  "ctrl+n",
		MobileWidthThreshold: 96,
		HerdrKeys: herdrKeyOverrides{
			ToggleSidebar: "alt+b",
			NextAgent:     "alt+j",
		},
	}

	t.Run("running_update_and_disable_preserves_existing_settings", func(t *testing.T) {
		root, bin, reloadMarker := setupWorkspace(t, true, false, false, initial)

		if err := updateHerdrNotificationPreferences(root, "system", 5, true); err != nil {
			t.Fatalf("updateHerdrNotificationPreferences failed: %v", err)
		}

		got, err := readShortcuts(root)
		if err != nil {
			t.Fatal(err)
		}
		want := initial
		want.ToastDelivery = "system"
		want.ToastDelaySeconds = 5
		want.SoundEnabled = true
		if got != want {
			t.Fatalf("updated preferences mismatch:\n got: %+v\nwant: %+v", got, want)
		}

		cfgBytes, err := os.ReadFile(filepath.Join(root, "herdr", "config", "herdr.toml"))
		if err != nil {
			t.Fatal(err)
		}
		if string(cfgBytes) != configWithShortcuts(bin, want) {
			t.Fatalf("herdr.toml mismatch:\n%s", cfgBytes)
		}
		if execPath := generatedConfigExecutable(string(cfgBytes), got); execPath != bin {
			t.Fatalf("generatedConfigExecutable = %q, want %q", execPath, bin)
		}
		if reloads, err := os.ReadFile(reloadMarker); err != nil || strings.Count(string(reloads), "reloaded") != 1 {
			t.Fatalf("expected 1 hot-reload, got %q (err=%v)", string(reloads), err)
		}
		if _, err := os.Stat(filepath.Join(root, "shortcuts.pending")); !os.IsNotExist(err) {
			t.Fatalf("expected shortcuts.pending journal to be removed, err=%v", err)
		}

		// Disable notifications back to off/0/false: normalizes ToastDelivery to "" and restores clean herdr.toml.
		if err := updateHerdrNotificationPreferences(root, "off", 0, false); err != nil {
			t.Fatalf("disabling notifications failed: %v", err)
		}
		gotOff, err := readShortcuts(root)
		if err != nil {
			t.Fatal(err)
		}
		if gotOff != initial {
			t.Fatalf("disabling notifications did not restore initial preferences:\n got: %+v\nwant: %+v", gotOff, initial)
		}
		rawPrefs, err := os.ReadFile(filepath.Join(root, "shortcuts.json"))
		if err != nil {
			t.Fatal(err)
		}
		for _, field := range []string{"toast_delivery", "toast_delay_seconds", "sound_enabled"} {
			if strings.Contains(string(rawPrefs), field) {
				t.Fatalf("disabled notifications should omit %q from shortcuts.json: %s", field, rawPrefs)
			}
		}
		cfgOff, err := os.ReadFile(filepath.Join(root, "herdr", "config", "herdr.toml"))
		if err != nil {
			t.Fatal(err)
		}
		if string(cfgOff) != configWithShortcuts(bin, initial) {
			t.Fatalf("herdr.toml after disabling notifications drifted:\n%s", cfgOff)
		}
		if reloads, err := os.ReadFile(reloadMarker); err != nil || strings.Count(string(reloads), "reloaded") != 2 {
			t.Fatalf("expected 2 hot-reloads, got %q (err=%v)", string(reloads), err)
		}
	})

	t.Run("stopped_workspace_updates_without_reload", func(t *testing.T) {
		root, bin, reloadMarker := setupWorkspace(t, false, false, false, initial)

		if err := updateHerdrNotificationPreferences(root, "herdr", 3, false); err != nil {
			t.Fatalf("stopped workspace update failed: %v", err)
		}
		got, err := readShortcuts(root)
		if err != nil {
			t.Fatal(err)
		}
		if got.ToastDelivery != "herdr" || got.ToastDelaySeconds != 3 || got.SoundEnabled || got.MobileWidthThreshold != 96 || got.Harbor != initial.Harbor {
			t.Fatalf("unexpected stopped preferences: %+v", got)
		}
		cfgBytes, err := os.ReadFile(filepath.Join(root, "herdr", "config", "herdr.toml"))
		if err != nil {
			t.Fatal(err)
		}
		if string(cfgBytes) != configWithShortcuts(bin, got) {
			t.Fatalf("herdr.toml mismatch for stopped workspace")
		}
		if _, err := os.Stat(reloadMarker); !os.IsNotExist(err) {
			t.Fatalf("stopped workspace should not invoke reload-config")
		}
	})

	t.Run("check_failure_retains_old_settings", func(t *testing.T) {
		root, bin, _ := setupWorkspace(t, true, true, false, initial)
		if err := updateHerdrNotificationPreferences(root, "system", 5, true); err == nil {
			t.Fatal("expected checkHerdrConfig failure")
		}
		got, err := readShortcuts(root)
		if err != nil || got != initial {
			t.Fatalf("preferences changed after config check failure: got %+v err %v", got, err)
		}
		cfgBytes, err := os.ReadFile(filepath.Join(root, "herdr", "config", "herdr.toml"))
		if err != nil {
			t.Fatal(err)
		}
		if string(cfgBytes) != configWithShortcuts(bin, initial) {
			t.Fatalf("herdr.toml changed after config check failure")
		}
	})
}

func findRealHerdr095() string {
	candidates := []string{
		"/opt/homebrew/opt/agent-harbor/libexec/herdr",
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		candidates = append(candidates, filepath.Join(home, ".local", "state", "agent-harbor-bridge", "herdr", "bin", "herdr"))
	}
	for _, candidate := range candidates {
		if _, err := os.Stat(candidate); err != nil {
			continue
		}
		out, err := exec.Command(candidate, "--version").Output()
		if err == nil && strings.TrimSpace(string(out)) == "herdr 0.9.5" {
			return candidate
		}
	}
	return ""
}
