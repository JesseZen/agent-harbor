package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func TestHerdrShortcutsConfigGenerationValidationAndReassignment(t *testing.T) {
	p := defaultShortcuts()
	// By default, toggle_sidebar uses prefix+b so Harbor cannot claim it.
	p.Harbor = "prefix+b"
	if err := validateShortcuts(p); err == nil || !strings.Contains(err.Error(), "already uses prefix+b") {
		t.Fatalf("expected collision with default Toggle sidebar, got %v", err)
	}

	// Reassigning toggle_sidebar frees prefix+b for Harbor.
	p.HerdrKeys.ToggleSidebar = "alt+b"
	p.HerdrKeys.NextAgent = "alt+j"
	p.HerdrKeys.PreviousAgent = "alt+k"
	p.HerdrKeys.Zoom = herdrKeyUnbound
	p.HerdrKeys.SplitHorizontal = "prefix+minus"
	p.HerdrKeys.CopyMode = "prefix+["
	p.HerdrKeys.Help = "prefix+?"
	if err := validateShortcuts(p); err != nil {
		t.Fatalf("reassigned prefix+b should validate cleanly: %v", err)
	}

	// Duplicate across two Herdr actions is rejected.
	dup := p
	dup.HerdrKeys.NextWorkspace = "alt+j"
	if err := validateShortcuts(dup); err == nil || !strings.Contains(err.Error(), "already uses alt+j") {
		t.Fatalf("expected duplicate error across Herdr actions, got %v", err)
	}

	// Static reserved Herdr keys (prefix+s, prefix+tab, prefix+shift+r) remain blocked.
	for _, reserved := range []string{"prefix+s", "prefix+tab", "prefix+shift+r"} {
		res := defaultShortcuts()
		res.HerdrKeys.NextAgent = reserved
		if err := validateShortcuts(res); err == nil || !strings.Contains(err.Error(), "reserved by Herdr") {
			t.Fatalf("expected reserved error for %s, got %v", reserved, err)
		}
	}

	bin := "/tmp/agent-harbor"
	cfg := configWithShortcuts(bin, p)
	for _, want := range []string{
		"[keys]\n",
		`toggle_sidebar = "alt+b"`,
		`next_agent = "alt+j"`,
		`previous_agent = "alt+k"`,
		`zoom = []`,
		`split_horizontal = "prefix+minus"`,
		`copy_mode = "prefix+["`,
		`help = "prefix+?"`,
	} {
		if !strings.Contains(cfg, want) {
			t.Fatalf("missing %q in generated herdr.toml:\n%s", want, cfg)
		}
	}
	if got := generatedConfigExecutable(cfg, p); got != bin {
		t.Fatalf("generatedConfigExecutable failed for config with HerdrKeys: got %q, want %q", got, bin)
	}

	// Verify shortcuts.json omits herdr_keys when default and round-trips when customized.
	defaultJSON, err := json.Marshal(defaultShortcuts())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(defaultJSON), "herdr_keys") {
		t.Fatalf("default shortcuts JSON should omit empty herdr_keys: %s", defaultJSON)
	}
	root := t.TempDir()
	customJSON, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "shortcuts.json"), customJSON, 0600); err != nil {
		t.Fatal(err)
	}
	loaded, err := readShortcuts(root)
	if err != nil || loaded != p {
		t.Fatalf("round-trip mismatch: got %+v err %v, want %+v", loaded, err, p)
	}

	// If native Herdr binary is available, verify herdr config check accepts it.
	if herdrBin, err := exec.LookPath("/opt/homebrew/opt/agent-harbor/libexec/herdr"); err == nil {
		cfgPath := filepath.Join(t.TempDir(), "herdr.toml")
		if err := os.WriteFile(cfgPath, []byte(cfg), 0600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(herdrBin, "config", "check")
		cmd.Env = append(os.Environ(), "HERDR_CONFIG_PATH="+cfgPath)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("real herdr config check rejected generated config: %v\n%s\n%s", err, out, cfg)
		}
	}
}

func TestSettingsHerdrShortcutsSubpageFlowSearchUnbindAndRestore(t *testing.T) {
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", t.TempDir())
	m := newSettingsModel()
	m.width, m.height = 100, 30
	step := func(msg tea.Msg) {
		n, _ := m.Update(msg)
		m = n.(settingsModel)
	}

	// Overview displays the Herdr shortcuts drill entry under Workspace shortcuts.
	if view := cleanUI(m.View()); !strings.Contains(view, "Herdr shortcuts") || !strings.Contains(view, "common bindings") {
		t.Fatalf("overview missing Herdr shortcuts row:\n%s", view)
	}

	// Select Herdr shortcuts and press Enter to open the subpage.
	m.cursor = settingHerdrShortcuts
	step(tea.KeyMsg{Type: tea.KeyEnter})
	if !m.herdrOpen || m.bindingsOpen {
		t.Fatalf("Enter did not open Herdr shortcuts subpage: herdrOpen=%v bindingsOpen=%v", m.herdrOpen, m.bindingsOpen)
	}
	subView := cleanUI(m.View())
	for _, want := range []string{"Herdr shortcuts", "Navigation", "Toggle sidebar", "Tabs & Panes"} {
		if !strings.Contains(subView, want) {
			t.Fatalf("subpage missing %q:\n%s", want, subView)
		}
	}

	// Filter with '/' using real tea.KeySpace for "next agent" and open its binding list.
	step(uiKey("/"))
	for _, r := range "next" {
		step(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	step(tea.KeyMsg{Type: tea.KeySpace})
	for _, r := range "agent" {
		step(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	if m.herdrQuery != "next agent" {
		t.Fatalf("real KeySpace was not appended to search query: %q", m.herdrQuery)
	}
	step(tea.KeyMsg{Type: tea.KeyEnter})
	if m.herdrSearching || m.herdrCursor < 0 || herdrKeySpecs[m.herdrCursor].Key != "next_agent" {
		t.Fatalf("search did not focus next_agent: searching=%v cursor=%d", m.herdrSearching, m.herdrCursor)
	}

	// Open binding list for next_agent (default Unbound), add alt+j.
	step(tea.KeyMsg{Type: tea.KeyEnter})
	if !m.bindingsOpen || m.editing {
		t.Fatalf("Enter did not open binding list for next_agent")
	}
	step(tea.KeyMsg{Type: tea.KeyEnter})
	if !m.editing {
		t.Fatal("Enter on Add shortcut did not enter edit mode")
	}
	m.input.SetValue("ALT+J")
	step(tea.KeyMsg{Type: tea.KeyEnter})
	if m.editing || m.values.HerdrKeys.NextAgent != "alt+j" {
		t.Fatalf("adding alt+j failed: editing=%v val=%q notice=%q", m.editing, m.values.HerdrKeys.NextAgent, m.bindingNotice)
	}

	// Return to Herdr shortcuts subpage, clear search, and unbind Toggle sidebar (index 0).
	step(tea.KeyMsg{Type: tea.KeyEsc})
	if m.bindingsOpen || !m.herdrOpen {
		t.Fatal("Esc from binding list did not return to Herdr shortcuts subpage")
	}
	m.herdrQuery = ""
	m.herdrCursor = 0 // toggle_sidebar (default prefix+b)
	step(tea.KeyMsg{Type: tea.KeyEnter})
	step(tea.KeyMsg{Type: tea.KeyDelete})
	if m.values.HerdrKeys.ToggleSidebar != herdrKeyUnbound {
		t.Fatalf("expected ToggleSidebar to be unbound (%q), got %q", herdrKeyUnbound, m.values.HerdrKeys.ToggleSidebar)
	}
	// Ctrl+R inside Herdr binding list restores just that shortcut's default.
	step(tea.KeyMsg{Type: tea.KeyCtrlR})
	if m.values.HerdrKeys.ToggleSidebar != "" {
		t.Fatalf("Ctrl+R did not restore ToggleSidebar default: %q", m.values.HerdrKeys.ToggleSidebar)
	}

	// Esc back to subpage, Esc back to overview; overview shows 1 modified ›.
	step(tea.KeyMsg{Type: tea.KeyEsc})
	step(tea.KeyMsg{Type: tea.KeyEsc})
	if m.herdrOpen {
		t.Fatal("Esc did not return to Settings overview")
	}
	if got := m.controlValue(settingHerdrShortcuts); got != "1 modified ›" || !m.controlModified(settingHerdrShortcuts) {
		t.Fatalf("unexpected overview summary after edit: val=%q mod=%v", got, m.controlModified(settingHerdrShortcuts))
	}

	// Editing a filtered shortcut out of its match re-anchors focus cleanly on return.
	m.herdrOpen = true
	m.herdrQuery = "prefix+b"
	m.herdrCursor = 0
	step(tea.KeyMsg{Type: tea.KeyEnter}) // open bindings for toggle_sidebar
	step(tea.KeyMsg{Type: tea.KeyEnter}) // edit prefix+b
	m.input.SetValue("alt+b")
	step(tea.KeyMsg{Type: tea.KeyEnter}) // apply alt+b (no longer matches "prefix+b")
	step(tea.KeyMsg{Type: tea.KeyEsc})   // return to filtered subpage
	if m.herdrCursor != -1 {
		t.Fatalf("expected cursor=-1 when filter has no remaining matches, got %d", m.herdrCursor)
	}
	if strings.Contains(cleanUI(m.View()), "Edit bindings") {
		t.Fatalf("footer should hide Edit bindings when no filtered shortcut is focused:\n%s", cleanUI(m.View()))
	}

	// Bulk Ctrl+R refuses restore when Harbor already uses a freed Herdr default.
	m.herdrQuery = ""
	m.values.Harbor = "prefix+b f2"
	step(tea.KeyMsg{Type: tea.KeyCtrlR})
	if m.values.HerdrKeys.ToggleSidebar != "alt+b" || !strings.Contains(m.notice, "already uses prefix+b") {
		t.Fatalf("bulk Ctrl+R should reject conflicting restore: val=%q notice=%q", m.values.HerdrKeys.ToggleSidebar, m.notice)
	}
	m.values = defaultShortcuts()
	m.herdrCursor = 0

	// Mouse wheel scrolling advances the viewport in narrow windows without snapping back to cursor.
	m.width, m.height = 60, 20
	m.scroll = 0
	before := cleanUI(m.View())
	for range 12 {
		step(tea.MouseMsg{Button: tea.MouseButtonWheelDown})
	}
	after := cleanUI(m.View())
	if m.scroll == 0 || before == after || !strings.Contains(after, "Detach client") {
		t.Fatalf("wheel scroll did not reveal lower Herdr shortcuts (scroll=%d):\n%s", m.scroll, after)
	}

	// Practical viewport widths render cleanly with zero line overflow.
	m.herdrOpen = true
	m.scroll = 0
	for _, sz := range [][2]int{{160, 45}, {100, 30}, {80, 24}, {60, 20}} {
		m.width, m.height = sz[0], sz[1]
		view := m.View()
		lines := strings.Split(view, "\n")
		if len(lines) > sz[1] {
			t.Fatalf("height overflow at %dx%d: %d lines", sz[0], sz[1], len(lines))
		}
		for i, line := range lines {
			if w := ansi.StringWidth(line); w > sz[0] {
				t.Fatalf("width overflow at %dx%d line %d: %d > %d", sz[0], sz[1], i, w, sz[0])
			}
		}
	}
}
