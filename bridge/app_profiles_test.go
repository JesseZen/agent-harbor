package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestProfilePageCreateRenameSelectAndCapturedDraft(t *testing.T) {
	f := &fakeApplicationService{}
	a, err := f.CreateProfile(profileCreateRequest{Name: "A", Kind: profileIsolated})
	if err != nil {
		t.Fatal(err)
	}
	ab := bindingFor(a)
	f.SelectedProfile = &ab
	m := newHarborModel(f)
	m.screen = "profile-list"
	result := m.loadProfiles()()
	n, _ := m.Update(result)
	m = n.(harborModel)
	if !strings.Contains(m.View().Content, "A") || m.activeProfile == nil {
		t.Fatal(m.View().Content)
	}
	m = appKey(m, "n").(harborModel)
	m.input.SetValue("B")
	n, cmd := m.Update(uiKey("enter"))
	m = n.(harborModel)
	if cmd == nil {
		t.Fatal("create did not reload profiles")
	}
	n = settleApp(m, cmd)
	m = n.(harborModel)
	if len(f.ProfileRecords) != 2 {
		t.Fatal(f.ProfileRecords)
	}
	m.profileCursor = 1
	m = appKey(m, "r").(harborModel)
	m.input.SetValue("Work B")
	n, cmd = m.Update(uiKey("enter"))
	m = n.(harborModel)
	n = settleApp(m, cmd)
	m = n.(harborModel)
	if f.ProfileRecords[1].Name != "Work B" {
		t.Fatal(f.ProfileRecords)
	}
	m.profileCursor = 1
	m = appKey(m, "enter").(harborModel)
	if m.screen != "sessions" || m.activeProfile.ProfileID != f.ProfileRecords[1].ID {
		t.Fatal("selection not applied", m)
	}
	n, cmd = m.Update(uiKey("n"))
	m = n.(harborModel)
	if cmd == nil {
		t.Fatal("no new-session load")
	}
	n = settleApp(m, cmd)
	m = n.(harborModel)
	if m.draft.Profile == nil || m.draft.Profile.ProfileID != f.ProfileRecords[1].ID {
		t.Fatal("draft did not capture B")
	}
	// Selecting another popup default cannot redirect the captured B draft.
	f.SelectProfile(ab)
	if m.draft.Profile.ProfileID != f.ProfileRecords[1].ID {
		t.Fatal("draft followed external selection")
	}
}

func TestProfilePageSharedEnvironmentSummaryFitsNarrowPopup(t *testing.T) {
	p := profile{ID: "existing", Name: "Existing environment", Kind: profileExisting}
	m := newHarborModel(&fakeApplicationService{})
	m.width, m.height, m.screen = 46, 15, "profile-list"
	m.profiles = []profile{p}
	m.activeProfile = &profileBinding{ProfileID: p.ID}
	view := ansi.Strip(m.View().Content)
	if strings.Count(view, p.Name) != 1 || !strings.Contains(view, "Current  Shared existing environment") {
		t.Fatalf("narrow Profiles repeated the name or truncated the current environment type:\n%s", view)
	}
}

func TestProfilePageMouseAndKeyboardDefault(t *testing.T) {
	f := &fakeApplicationService{KnownInstances: []magpieInstance{{ID: "shared-api", Name: "Shared API"}}}
	a, _ := f.CreateProfile(profileCreateRequest{Name: "A", Kind: profileIsolated})
	ab := bindingFor(a)
	f.SelectedProfile = &ab
	m := newHarborModel(f)
	m.screen = "profile-list"
	n, _ := m.Update(m.loadProfiles()())
	m = n.(harborModel)
	page, _ := m.profilePage()
	clicked := false
	for _, hit := range page.Hits {
		if hit.ID == "profile:n" {
			n, cmd := m.Update(tea.MouseClickMsg(tea.Mouse{X: hit.X, Y: hit.Y, Button: tea.MouseLeft}))
			if cmd != nil {
				t.Fatal("unexpected process")
			}
			m = n.(harborModel)
			clicked = true
			break
		}
	}
	if !clicked || m.screen != "profile-new" {
		t.Fatal("create mouse action inert")
	}
	m = appKey(m, "esc").(harborModel)
	m = appKey(m, "d").(harborModel)
	m = appKey(m, "down").(harborModel)
	n, cmd := m.Update(uiKey("enter"))
	m = n.(harborModel)
	if cmd == nil {
		t.Fatal("missing mutation command")
	}
	if f.ProfileRecords[0].DefaultInstanceID != "" {
		t.Fatal("mutation ran in Update")
	}
	n = settleApp(m, cmd)
	m = n.(harborModel)
	if f.ProfileRecords[0].DefaultInstanceID != "shared-api" {
		t.Fatal("keyboard default not saved")
	}
}

func TestProfilesPageKeysMoveByVisibleRows(t *testing.T) {
	m := newHarborModel(&fakeApplicationService{})
	m.screen = "profile-list"
	m.width, m.height = 60, 24
	for i := range 20 {
		name := fmt.Sprintf("Profile %02d", i)
		m.profiles = append(m.profiles, profile{ID: fmt.Sprint(i), Name: name, Kind: profileIsolated})
	}
	visible := func(m harborModel) []string {
		page, _ := m.profilePage()
		var rows []string
		for _, hit := range page.Hits {
			if strings.HasPrefix(hit.ID, "profile-row:") {
				rows = append(rows, hit.ID)
			}
		}
		return rows
	}
	initial := visible(m)
	if len(initial) < 2 || len(initial) >= len(m.profiles) {
		t.Fatalf("expected a partially visible profile list, got %v", initial)
	}
	next, _ := m.Update(uiKey("pgdown"))
	m = next.(harborModel)
	want := len(initial)
	if m.profileCursor != want || !slices.Contains(visible(m), fmt.Sprintf("profile-row:%d", want)) {
		t.Fatalf("PgDn cursor=%d want=%d, visible %v", m.profileCursor, want, visible(m))
	}
	next, _ = m.Update(uiKey("pgup"))
	m = next.(harborModel)
	if m.profileCursor != 0 || !slices.Equal(visible(m), initial) {
		t.Fatalf("PgUp cursor=%d, visible %v", m.profileCursor, visible(m))
	}
}

func TestProfileLegacyBindingRequiresReviewAndExplicitChoice(t *testing.T) {
	f := &fakeApplicationService{}
	p, _ := f.CreateProfile(profileCreateRequest{Name: "Original", Kind: profileExisting})
	f.Sessions = []sessionView{{session: session{ID: "0123456789abcdef0123456789abcdef", Name: "Old Conversation", CLI: "codex"}}}
	m := newHarborModel(f)
	m.screen = "profile-list"
	m.sessions = f.Sessions
	n, _ := m.Update(m.loadProfiles()())
	m = n.(harborModel)
	m = appKey(m, "b").(harborModel)
	if m.screen != "profile-bind" || !strings.Contains(m.View().Content, "independently verify") || !strings.Contains(m.View().Content, p.Clients[0].Home) {
		t.Fatal(m.View().Content)
	}
	if f.Sessions[0].Profile != nil {
		t.Fatal("opening review bound the session")
	}
	// The default Enter cancels; it never accepts an unknown original home.
	n, _ = m.Update(uiKey("enter"))
	m = n.(harborModel)
	if m.screen != "profile-list" || f.Sessions[0].Profile != nil {
		t.Fatal("review default accepted binding")
	}
	m = appKey(m, "b").(harborModel)
	n, cmd := m.Update(uiKey("ctrl+y"))
	m = n.(harborModel)
	if cmd == nil {
		t.Fatal("missing binding command")
	}
	m = settleApp(m, cmd).(harborModel)
	if f.Sessions[0].Profile == nil || f.Sessions[0].Profile.ProfileID != p.ID {
		t.Fatal("explicit review did not bind original environment")
	}
}

func TestAccountPageUsesGlobalProfileSelection(t *testing.T) {
	f := &fakeApplicationService{}
	a, _ := f.CreateProfile(profileCreateRequest{Name: "A", Kind: profileIsolated})
	b, _ := f.CreateProfile(profileCreateRequest{Name: "B", Kind: profileIsolated})
	ab, bb := bindingFor(a), bindingFor(b)
	m := newHarborModel(f)
	m.activeProfile = &ab
	m.draft.Profile = &bb
	n, _ := m.Update(uiKey("a"))
	m = n.(harborModel)
	if m.accountProfile == nil || *m.accountProfile != ab {
		t.Fatal("inactive draft redirected account page")
	}
	n, _ = m.Update(uiKey("p"))
	m = n.(harborModel)
	if m.screen != "profile-list" {
		t.Fatal("account page did not use global selector")
	}
	m.profiles = f.ProfileRecords
	m.profileCursor = 1
	m.uiFocus = ""
	m = appKey(m, "enter").(harborModel)
	if m.activeProfile == nil || *m.activeProfile != bb || m.accountProfile == nil || *m.accountProfile != bb {
		t.Fatal("Profile/account selections diverged")
	}
}

func TestProfilePagesSharedListNarrowRailNoColorAndASCII(t *testing.T) {
	f := &fakeApplicationService{}
	var first profileBinding
	for i := 0; i < 16; i++ {
		p, err := f.CreateProfile(profileCreateRequest{Name: fmt.Sprintf("Profile-%02d", i), Kind: profileIsolated})
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = bindingFor(p)
		}
		f.KnownInstances = append(f.KnownInstances, magpieInstance{ID: fmt.Sprintf("mp-%02d", i), Name: fmt.Sprintf("Gateway %02d", i)})
	}
	f.SelectedProfile = &first

	for _, asciiMode := range []bool{false, true} {
		if asciiMode {
			t.Setenv("NO_COLOR", "1")
			t.Setenv("AGENT_HARBOR_ASCII", "1")
		} else {
			t.Setenv("NO_COLOR", "")
			t.Setenv("AGENT_HARBOR_ASCII", "")
		}
		for _, sz := range [][2]int{{105, 33}, {80, 20}, {60, 18}, {46, 14}} {
			m := newHarborModel(f)
			m.width, m.height = sz[0], sz[1]
			m.screen = "profile-list"
			n, _ := m.Update(m.loadProfiles()())
			m = n.(harborModel)
			m.profileCursor = 8

			raw := m.View().Content
			if asciiMode && strings.Contains(raw, "\x1b[") {
				t.Fatalf("profile-list %v emitted ANSI under NO_COLOR", sz)
			}
			plain := ansi.Strip(raw)
			if hasLegacyFieldCursor(plain) {
				t.Fatalf("profile-list %v leaked legacy p.field cursor:\n%s", sz, plain)
			}
			wantTitle := "Harbor · Profiles"
			if asciiMode {
				wantTitle = "Harbor . Profiles"
			}
			for _, want := range []string{wantTitle, "Current", "Profiles", "Profile-08"} {
				if !strings.Contains(plain, want) {
					t.Fatalf("profile-list %v ascii=%v missing %q:\n%s", sz, asciiMode, want, plain)
				}
			}
			sawRail := assertScrollRailGapInView(t, fmt.Sprintf("profile-list/%v/ascii=%v", sz, asciiMode), sz[0], plain)
			if sz[1] <= 20 && !sawRail {
				t.Fatalf("profile-list %v expected scroll rail on 12 profiles:\n%s", sz, plain)
			}

			// Open profile-default via 'd' and verify shared list + narrow rail gap.
			n, cmd := m.Update(uiKey("d"))
			m = settleApp(n, cmd).(harborModel)
			m.profileDefaultCursor = 9
			defPlain := ansi.Strip(m.View().Content)
			if hasLegacyFieldCursor(defPlain) {
				t.Fatalf("profile-default %v leaked legacy cursor:\n%s", sz, defPlain)
			}
			defRail := assertScrollRailGapInView(t, fmt.Sprintf("profile-default/%v/ascii=%v", sz, asciiMode), sz[0], defPlain)
			if sz[1] <= 18 && !defRail {
				t.Fatalf("profile-default %v expected scroll rail on 13 choices:\n%s", sz, defPlain)
			}

			// Multi-line wrapped notice on narrow overflowing Profile pages must remain fully visible
			// and keep a single clean scroll rail without clipping the final notice line.
			for _, scr := range []string{"profile-list", "profile-default"} {
				m.screen = scr
				m.notice = "Profile warning notice with tail marker ZZZ_TAIL_OK that wraps onto multiple lines on narrow screens."
				noticePlain := ansi.Strip(m.View().Content)
				normalized := strings.Join(strings.Fields(noticePlain), " ")
				if sz[1] >= 14 && !strings.Contains(normalized, "ZZZ_TAIL_OK") {
					t.Fatalf("%s %v clipped wrapped notice tail:\n%s", scr, sz, noticePlain)
				}
				assertScrollRailGapInView(t, fmt.Sprintf("%s-notice/%v/ascii=%v", scr, sz, asciiMode), sz[0], noticePlain)
			}
		}
	}
}
