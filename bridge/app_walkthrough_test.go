package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/charmbracelet/x/term"
)

type walkthroughService struct {
	*fakeApplicationService
	refreshes atomic.Int64
	fixture   *profileAccountResult
}

func (f *walkthroughService) ProfileEnvironment(b profileBinding) (appEnvironment, error) {
	lastConnection := "local"
	if b.ProfileID == "coding" {
		lastConnection = "magpie"
	}
	return appEnvironment{
		Profile: &b, Directory: "/projects/harbor", CodexVersion: "codex-cli 0.169.0",
		DefaultInstance: managedInstanceID, LastConnection: lastConnection,
		AGYVersion: "1.5.19",
		Clients:    []clientCapability{{Target: agyIntegrationTarget, Label: agyLabel, Command: agyClient, Available: true}},
		Projects:   []string{"/projects/docs", "/projects/港口"},
	}, nil
}

func (f *walkthroughService) ProfileMagpieCatalog(_ context.Context, req profileClientRequest, id string) ([]catalogModel, error) {
	return f.ProfileCatalog(req.Binding, id)
}

func (f *walkthroughService) ProfileCodexAccounts(ctx context.Context, req codexAccountRequest, _ io.Reader, _, _ io.Writer) (profileAccountResult, error) {
	if f.fixture != nil {
		if req.Action != "inspect" && req.Action != "usage" && req.Action != "refresh-usage" {
			return profileAccountResult{}, errors.New("Preview credentials cannot be changed")
		}
		result := *f.fixture
		result.Profile = req.Profile
		return result, nil
	}
	result := walkthroughAccounts(req.Profile)
	switch req.Action {
	case "inspect":
		return result, nil
	case "usage", "refresh-usage":
		select {
		case <-ctx.Done():
			return result, ctx.Err()
		case <-time.After(4 * time.Second):
		}
		shift := float64(f.refreshes.Add(1) % 5)
		result.Accounts[0].Usage = walkthroughUsage(32+shift*5, 13+shift*5)
		result.Accounts[1].Usage = walkthroughUsage(77+shift*3, 52+shift*3)
		return result, nil
	default:
		return result, errors.New("Mock walkthrough · account changes are simulated")
	}
}

func walkthroughAccounts(b profileBinding) profileAccountResult {
	return profileAccountResult{Profile: b, ProfileName: "Coding", State: "selected", Selected: "primary",
		Accounts: []savedCodexAccount{
			{Key: "primary", Email: "work@example.test", Plan: "Pro"},
			{Key: "backup", Email: "backup@example.test", Plan: "Plus"},
		}}
}

func walkthroughUsage(short, weekly float64) *savedAccountUsage {
	usage := &savedAccountUsage{Source: "api",
		Primary:   &savedUsageWindow{UsedPercent: &short, Minutes: 300, ResetsAt: 1795017600},
		Secondary: &savedUsageWindow{UsedPercent: &weekly, Minutes: 10080, ResetsAt: 1795449600},
	}
	usage.Refresh.Status = "ok"
	return usage
}

// Run only in an isolated terminal environment. The model is shared with
// Harbor, while the service and all fixture data stay in the test binary.
func TestTUIWalkthrough(t *testing.T) {
	mode := os.Getenv("HARBOR_TUI_WALKTHROUGH")
	if mode == "" {
		t.Skip("opt-in interactive walkthrough")
	}
	if !term.IsTerminal(os.Stdin.Fd()) || !term.IsTerminal(os.Stdout.Fd()) {
		t.Fatal("run the compiled test binary directly from a terminal")
	}
	switch mode {
	case "empty":
		runWalkthrough(t, newHarborModel(&fakeApplicationService{Env: &appEnvironment{}}))
		return
	case "mock":
		data, err := os.ReadFile("mock.json")
		if err != nil {
			t.Fatal(err)
		}
		service, err := walkthroughMock(data)
		if err != nil {
			t.Fatal(err)
		}
		runWalkthrough(t, newHarborModel(service))
		return
	case "1":
	default:
		t.Fatalf("unknown walkthrough mode %q", mode)
	}
	p := profile{ID: "coding", Name: "Coding", WorkspaceID: "mock", Kind: profileIsolated,
		Clients: []profileClientHome{{ID: "coding-codex", Client: "codex", Home: "/profiles/coding/codex"}}}
	b, err := bindingOf(p, "codex")
	if err != nil {
		t.Fatal(err)
	}
	f := &walkthroughService{fakeApplicationService: &fakeApplicationService{
		ProfileRecords: []profile{p, {ID: "review", Name: "Review", WorkspaceID: "mock", Kind: profileIsolated,
			Clients: []profileClientHome{{ID: "review-codex", Client: "codex", Home: "/profiles/review/codex"}}}},
		SelectedProfile: &b,
		Reports: []instanceReport{
			{magpieInstance: magpieInstance{ID: managedInstanceID, Name: "Harbor-managed Magpie", Kind: "managed", Address: "http://127.0.0.1:3435"}, Health: instanceVerified},
			{magpieInstance: magpieInstance{ID: "review-gateway", Name: "Review gateway", Kind: "external", Address: "http://127.0.0.1:4444"}, Health: instanceVerified},
		},
		Models:       []catalogModel{{ID: "demo/fast", DisplayName: "Fast"}, {ID: "group/review", DisplayName: "Review"}},
		Acknowledged: map[string]bool{managedInstanceID: true, "review-gateway": true},
		Sessions: []sessionView{
			{session: session{ID: "s1", Name: "Harbor API", Profile: &b, WorkingDirectory: "/projects/harbor", CLI: "codex", Mode: "magpie", MagpieModel: "demo/fast", InstanceID: managedInstanceID}, Runtime: runtimeObservation{Presence: "not_started"}, Status: "Not started"},
			{session: session{ID: "s2", Name: "港口 Docs", Profile: &b, WorkingDirectory: "/projects/docs", CLI: "codex", Mode: "local"}, Runtime: runtimeObservation{Presence: "not_started"}, Status: "Not started"},
		},
	}}
	m := newHarborModel(f)
	m.activeProfile, m.accountProfile = &b, &b
	m.profiles = f.ProfileRecords
	cached := walkthroughAccounts(b)
	cached.Accounts[0].Usage = walkthroughUsage(32, 13)
	cached.Accounts[1].Usage = walkthroughUsage(77, 52)
	m.cacheAccountSnapshot(cached)
	runWalkthrough(t, m)
}

func runWalkthrough(t *testing.T, m harborModel) {
	t.Helper()
	defer m.cancelRefresh()
	m.raceSvc = nil
	program, closeCoalescer := newCoalescedTeaProgram(m)
	defer closeCoalescer()
	if _, err := program.Run(); err != nil {
		t.Fatal(err)
	}
}

func walkthroughMock(data []byte) (*walkthroughService, error) {
	var input struct {
		Sessions []struct {
			Name   string `json:"name"`
			Client string `json:"client"`
			Status string `json:"status"`
		} `json:"sessions"`
		CodexAccounts []struct {
			Email      string `json:"email"`
			Plan       string `json:"plan"`
			HTTPStatus int    `json:"http_status"`
		} `json:"codex_accounts"`
	}
	if err := json.Unmarshal(data, &input); err != nil {
		return nil, err
	}
	p := profile{ID: "preview", Name: "Preview", WorkspaceID: "mock", Kind: profileIsolated,
		Clients: []profileClientHome{{ID: "preview-codex", Client: "codex", Home: "/profiles/preview/codex"}}}
	binding, err := bindingOf(p, "codex")
	if err != nil {
		return nil, err
	}
	service := &fakeApplicationService{ProfileRecords: []profile{p}, SelectedProfile: &binding}
	for i, seed := range input.Sessions {
		client := seed.Client
		switch client {
		case "":
			client = "codex"
		case "codex", claudeClient, agyClient:
		default:
			return nil, fmt.Errorf("sessions[%d]: unsupported client %q", i, client)
		}
		if strings.TrimSpace(seed.Name) == "" {
			return nil, fmt.Errorf("sessions[%d]: name is required", i)
		}
		status := seed.Status
		if status == "" {
			status = "Not started"
		}
		var sessionProfile *profileBinding
		if client == "codex" {
			sessionProfile = &binding
		}
		service.Sessions = append(service.Sessions, sessionView{
			session: session{ID: fmt.Sprintf("preview-%d", i+1), Name: seed.Name, Profile: sessionProfile,
				WorkingDirectory: "/projects/preview", CLI: client, Mode: "local"},
			Runtime: runtimeObservation{Presence: "not_started"}, Status: status,
		})
	}
	accounts := profileAccountResult{Profile: binding, ProfileName: p.Name, State: "signed-out"}
	for i, seed := range input.CodexAccounts {
		if strings.TrimSpace(seed.Email) == "" {
			return nil, fmt.Errorf("codex_accounts[%d]: email is required", i)
		}
		account := savedCodexAccount{Key: fmt.Sprintf("mock-account-%d", i+1), Email: seed.Email, Plan: seed.Plan}
		if seed.HTTPStatus != 0 {
			account.Usage = &savedAccountUsage{Refresh: savedUsageRefresh{Status: "http_error", HTTPStatus: seed.HTTPStatus}}
		}
		accounts.Accounts = append(accounts.Accounts, account)
	}
	return &walkthroughService{fakeApplicationService: service, fixture: &accounts}, nil
}
