package main

import (
	"context"
	"errors"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fakeOnboardingService struct {
	report onboardingReport
	err    error
}

func (f *fakeOnboardingService) Onboarding() (onboardingReport, error) { return f.report, f.err }
func TestDependencyChecksShowOnlyTheActualFailure(t *testing.T) {
	m := onboardingModel{service: &fakeOnboardingService{}, width: 80, height: 24, report: onboardingReport{Herdr: "herdr 0.9.5", Codex: "missing or unsupported executable; install native Codex", Magpie: "magpie fixture"}}
	next := appKey(m, "enter")
	view := next.View()
	for _, unwanted := range []string{"Choose how", "Local Codex only", "Create Harbor-managed", "Install the required Herdr"} {
		if strings.Contains(view, unwanted) {
			t.Fatal(view)
		}
	}
	if !strings.Contains(view, "Codex: missing") || !strings.Contains(view, "Herdr: herdr 0.9.5") {
		t.Fatal(view)
	}
}

func TestFirstRunWithoutTerminalDoesNotStartWorkspace(t *testing.T) {
	b := newTestBridge(t)
	b.env = append(b.env, "BRIDGE_TEST_ONBOARDING=1")
	out, err := b.command("open")
	if err == nil || !strings.Contains(out, "interactive terminal") || !strings.Contains(out, "Herdr:") {
		t.Fatal(out, err)
	}
}

func TestOnboardingFitsPracticalSizes(t *testing.T) {
	for _, size := range [][2]int{{60, 20}, {100, 30}, {160, 45}} {
		var model tea.Model = onboardingModel{service: &fakeOnboardingService{}, report: onboardingReport{Ready: true, Herdr: "herdr 0.9.5", Codex: "codex-cli 0.167.0"}}
		model, _ = model.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		view := model.View()
		if len(strings.Split(view, "\n")) > size[1] {
			t.Fatal("height overflow", size)
		}
		for _, line := range strings.Split(view, "\n") {
			if lipgloss.Width(line) > size[0] {
				t.Fatal("width overflow", size)
			}
		}
	}
}

func TestDependencyRefreshOpensWorkspaceWhenReady(t *testing.T) {
	f := &fakeOnboardingService{report: onboardingReport{Ready: true}}
	var model tea.Model = onboardingModel{service: f, report: onboardingReport{Herdr: "herdr 0.9.5", Codex: "missing"}}
	model = appKey(model, "?")
	model = appKey(model, "esc")
	model = appKey(model, "r")
	if !model.(onboardingModel).done {
		t.Fatal("refresh did not continue without connection setup")
	}
}

func TestOnboardingAllowsColdNativeVersionProbe(t *testing.T) {
	b := newTestBridge(t)
	for _, pair := range b.env {
		key, value, _ := strings.Cut(pair, "=")
		t.Setenv(key, value)
	}
	// Missing Herdr deliberately prevents gateway discovery in this fixture.
	t.Setenv("AGENT_HARBOR_HERDR_BIN", filepath.Join(b.root, "missing-herdr"))
	t.Setenv("BRIDGE_STUB_VERSION", "1")
	t.Setenv("BRIDGE_STUB_VERSION_DELAY", "1")
	native, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(b.root, "bin", "codex"), native, 0700); err != nil {
		t.Fatal(err)
	}
	r, err := (harborService{}).Onboarding()
	if err != nil {
		t.Fatal(err)
	}
	if r.Codex != "codex-cli 0.167.0" {
		t.Fatal("cold native probe treated as missing", r.Codex)
	}
}

func TestOnboardingVersionTimeoutOffersRetryWithoutClaimingMissingMagpie(t *testing.T) {
	b := newTestBridge(t)
	path := filepath.Join(b.root, "bin", "magpie")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nsleep 4\nprintf 'magpie 0.1.3528\\n'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	b.env = append(b.env, "BRIDGE_TEST_ONBOARDING=1", "AGENT_HARBOR_MAGPIE_BIN="+path)
	out, _ := b.command("open")
	if !strings.Contains(out, "version check timed out") || !strings.Contains(out, "retry") {
		t.Fatal(out)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\nprintf 'magpie 0.1.3528\\n'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	out, _ = b.command("open")
	if !strings.Contains(out, "Magpie: magpie 0.1.3528") {
		t.Fatal(out)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\nprintf 'magpie 0.1.3528-harbor-dev\\n'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	out, _ = b.command("open")
	if !strings.Contains(out, "Magpie: magpie 0.1.3528-harbor-dev") {
		t.Fatal(out)
	}
}

type fakeOnboardingInstaller struct {
	fakeOnboardingService
	installCalls []string
	installErr   error
	installSt    cliStatus
}

func (f *fakeOnboardingInstaller) InstallCodex(_ context.Context, source string) (cliStatus, error) {
	f.installCalls = append(f.installCalls, source)
	if f.installErr != nil {
		return cliStatus{}, f.installErr
	}
	return f.installSt, nil
}

func TestOnboardingToggleSourceAndInstallCodex(t *testing.T) {
	inst := &fakeOnboardingInstaller{
		fakeOnboardingService: fakeOnboardingService{
			report: onboardingReport{Ready: true, Herdr: "herdr 0.9.5", Codex: "codex-cli 0.172.0"},
		},
		installErr: errors.New("failed to fetch Codex SHA256SUMS: HTTP 403 from https://releases.openai.com/codex"),
	}
	var m tea.Model = onboardingModel{
		service: inst,
		width:   80,
		height:  24,
		report: onboardingReport{
			Herdr:       "herdr 0.9.5",
			Codex:       "missing or unsupported executable; install native Codex",
			Antigravity: "not found; install native Antigravity CLI (agy)",
			Magpie:      "magpie 0.1.4786-harbor-dev",
		},
	}

	// Official install hits 403 -> suggests switching to China mirror with 's'.
	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'i'}})
	if cmd == nil {
		t.Fatal("expected install command")
	}
	m, _ = m.Update(cmd())
	om := m.(onboardingModel)
	if om.done || !strings.Contains(om.notice, "China mirror") {
		t.Fatalf("expected China mirror retry hint on 403, got done=%v notice=%q", om.done, om.notice)
	}

	// Toggle source with 's' -> switches to cn-mirror.
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}})
	om = m.(onboardingModel)
	if om.effectiveInstallSource() != cliInstallSourceCNMirror {
		t.Fatalf("expected cn-mirror after pressing s, got %q", om.effectiveInstallSource())
	}
	if !strings.Contains(om.View(), "npmmirror") {
		t.Fatalf("expected npmmirror in onboarding view:\n%s", om.View())
	}

	// Retry install with cn-mirror -> succeeds and marks onboarding done.
	inst.installErr = nil
	inst.installSt = cliStatus{ID: "codex", Name: "Codex", Installed: true, Version: "0.172.0"}
	m, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'i'}})
	if cmd == nil {
		t.Fatal("expected retry install command")
	}
	m, _ = m.Update(cmd())
	om = m.(onboardingModel)
	if !om.done {
		t.Fatalf("expected onboarding done after Codex install, notice=%q", om.notice)
	}
	if len(inst.installCalls) != 2 || inst.installCalls[0] != cliInstallSourceOfficial || inst.installCalls[1] != cliInstallSourceCNMirror {
		t.Fatalf("unexpected installCalls: %#v", inst.installCalls)
	}
}
