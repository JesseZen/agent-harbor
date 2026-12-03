package main

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

func reviewClick(t *testing.T, m harborModel, id string) harborModel {
	t.Helper()
	m.reviewOpenedAt = time.Time{}
	for _, r := range m.reviewLayout().Hits {
		if r.ID == id {
			n, cmd := m.Update(tea.MouseMsg{X: r.X, Y: r.Y, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
			for cmd != nil {
				n, cmd = n.Update(cmd())
			}
			return n.(harborModel)
		}
	}
	t.Fatal("missing", id)
	return m
}
func TestReviewSavedMouseDoesNotLaunchAndCanRetry(t *testing.T) {
	row := savedReviewFixture()
	f := &savedReviewService{fakeApplicationService: &fakeApplicationService{Sessions: []sessionView{row}}}
	m := newHarborModel(f)
	m.sessions = []sessionView{row}
	m = appKey(m, "v").(harborModel)
	m = reviewClick(t, m, "review:a")
	f.Err = errors.New("synthetic save failure")
	m = reviewClick(t, m, "review:enter")
	if m.screen != "confirm" || !strings.Contains(m.notice, "synthetic save failure") {
		t.Fatal("lost retryable review", m.screen, m.notice)
	}
	f.Err = nil
	m = reviewClick(t, m, "review:enter")
	if len(f.reviews) != 2 || strings.Contains(strings.Join(f.Calls, "|"), "open ") {
		t.Fatal("review launched or did not retry")
	}
}
func TestReviewRejectsClickAndKeyThroughNewPanel(t *testing.T) {
	f := &fakeApplicationService{}
	m := newHarborModel(f)
	m.screen = "confirm"
	m.action = "stop"
	m.reviewed = session{ID: "target", Name: "Target"}
	m.reviewOpenedAt = time.Now()
	for _, r := range m.reviewLayout().Hits {
		if r.ID == "review:enter" {
			n, cmd := m.Update(tea.MouseMsg{X: r.X, Y: r.Y, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
			if cmd != nil || n.(harborModel).screen != "confirm" {
				t.Fatal("click penetrated")
			}
		}
	}
	_, cmd := m.Update(uiKey("enter"))
	if cmd != nil || len(f.Calls) != 0 {
		t.Fatal("repeated Enter penetrated")
	}
}
func TestReviewOldAsyncResultCannotAffectNewTarget(t *testing.T) {
	m := newHarborModel(&fakeApplicationService{})
	m.screen = "busy"
	m.generation = 8
	m.reviewed = session{ID: "new"}
	n, cmd := m.Update(appReviewedResult{generation: 7, target: "old", result: appResult{err: errors.New("old failure")}})
	if cmd != nil || n.(harborModel).screen != "busy" || n.(harborModel).notice != "" {
		t.Fatal("stale result applied")
	}
}
func TestReviewActionsReachableAtPopupSizes(t *testing.T) {
	for _, sz := range [][2]int{{44, 12}, {58, 21}, {104, 32}} {
		m := newHarborModel(&fakeApplicationService{})
		m.width, m.height = sz[0], sz[1]
		m.screen = "confirm"
		m.action = "query-resume"
		m.reviewed = savedReviewFixture().session
		m.reviewed.CodexConnection = "caller"
		for _, id := range []string{"review:enter", "evidence", "review:esc"} {
			found := false
			for _, r := range m.reviewLayout().Hits {
				if r.ID == id {
					found = true
				}
			}
			if !found {
				t.Fatal(sz, id, "clipped")
			}
		}
	}
}

func TestInspectionRejectsChangedOrDisappearedRecord(t *testing.T) {
	for _, missing := range []bool{false, true} {
		row := sessionView{session: session{ID: "target", Name: "Before", Mode: "local"}, Runtime: runtimeObservation{Presence: "not_started"}}
		f := &fakeApplicationService{Sessions: []sessionView{row}}
		m := newHarborModel(f)
		m.sessions = []sessionView{row}
		next, cmd := m.Update(uiKey("enter"))
		m = next.(harborModel)
		if cmd == nil {
			t.Fatal("inspection not scheduled")
		}
		result := cmd()
		if missing {
			m.sessions = nil
		} else {
			m.sessions[0].Name = "After"
		}
		next, _ = m.Update(result)
		m = next.(harborModel)
		if m.screen != "sessions" || !strings.Contains(m.notice, "inspection") || strings.Contains(strings.Join(f.Calls, "|"), "open ") {
			t.Fatal("stale inspection offered recovery", m.screen, m.notice)
		}
	}
}

func TestReviewConfirmationReadOnlyKVModesSizesScrollRailAndGates(t *testing.T) {
	prevProfile := lipgloss.ColorProfile()
	t.Cleanup(func() { lipgloss.SetColorProfile(prevProfile) })

	modes := []struct {
		name    string
		noColor bool
		ascii   bool
	}{
		{name: "truecolor"},
		{name: "no_color", noColor: true},
		{name: "ascii", noColor: true, ascii: true},
	}
	sizes := [][2]int{{105, 33}, {100, 30}, {80, 24}, {60, 24}, {57, 21}, {46, 15}, {41, 16}, {44, 12}}

	for _, mode := range modes {
		t.Run(mode.name, func(t *testing.T) {
			if mode.noColor {
				t.Setenv("NO_COLOR", "1")
				lipgloss.SetColorProfile(termenv.Ascii)
			} else {
				_ = os.Unsetenv("NO_COLOR")
				lipgloss.SetColorProfile(termenv.TrueColor)
			}
			if mode.ascii {
				t.Setenv("AGENT_HARBOR_ASCII", "1")
			} else {
				_ = os.Unsetenv("AGENT_HARBOR_ASCII")
			}

			sawNarrowRail := false
			for _, sz := range sizes {
				w, h := sz[0], sz[1]

				// 1. Conflict recovery target selection: command stays hidden before 1/2 choice,
				// Session groupBand adapts to height >= 16, and narrow scroll rail keeps a 1-cell gap.
				refA := herdrIdentity{Source: "herdr:claude", Agent: claudeClient, Kind: "id", Value: "11111111-1111-4111-8111-111111111111"}
				refB := herdrIdentity{Source: "herdr:claude", Agent: claudeClient, Kind: "id", Value: "22222222-2222-4222-8222-222222222222"}
				cm := newHarborModel(&fakeApplicationService{})
				cm.width, cm.height = w, h
				cm.screen = "confirm"
				cm.action = "query-resume"
				cm.reviewed = session{
					ID:               "claude-conflict",
					Name:             "Claude conflict session with a very long descriptive title for truncation",
					CLI:              claudeClient,
					Mode:             "local",
					Started:          true,
					WorkingDirectory: "/Users/example/workspace/deeply/nested/project/repository",
					Profile:          &profileBinding{ProfileID: "prof-1", Client: claudeClient},
					ClaudeEnvironment: &claudeSessionEnvironment{
						ConfigDir: "/Users/example/.local/state/agent-harbor/profiles/prof-1/claude",
					},
					Conversation: &conversationEvidence{Reference: refA, Status: "conflict"},
				}
				cm.reviewedClaudeConnectionChanged = true
				cm.recoveryCandidates = []recoveryCandidate{
					{Label: "Originally saved", Reference: refA, Title: "Long saved topic description that fills narrow rows"},
					{Label: "Last reported", Reference: refB, Title: "Long reported topic description that fills narrow rows"},
				}
				cm.recoveryCursor = -1

				rawBefore := cm.reviewLayout().view()
				plainBefore := ansi.Strip(rawBefore)
				if mode.noColor && strings.Contains(rawBefore, "\x1b[") {
					t.Fatalf("%s %v emitted ANSI under NO_COLOR", mode.name, sz)
				}
				if hasLegacyFieldCursor(plainBefore) {
					t.Fatalf("%s %v still rendered legacy p.field cursor:\n%s", mode.name, sz, plainBefore)
				}
				for _, emoji := range []string{"📂", "🤖", "🔌", "🧠", "💬"} {
					if strings.Contains(plainBefore, emoji) {
						t.Fatalf("%s %v retained decorative emoji %q:\n%s", mode.name, sz, emoji, plainBefore)
					}
				}
				if strings.Contains(plainBefore, "claude --resume") {
					t.Fatalf("%s %v leaked recovery command before target selection:\n%s", mode.name, sz, plainBefore)
				}
				if w < 90 && assertScrollRailGapInView(t, mode.name+" conflict-before", w, plainBefore) {
					sawNarrowRail = true
				}

				// Select candidate 1 -> recovery command becomes eligible and visible (when scrolled into view).
				cm.reviewOpenedAt = time.Time{}
				next, _ := cm.Update(uiKey("1"))
				cm1 := next.(harborModel)
				if !cm1.showRecoveryCommand() {
					t.Fatalf("%s %v expected showRecoveryCommand after choosing 1", mode.name, sz)
				}
				var allAfter1 []string
				maxScr := cm1.reviewLayout().MaxScroll
				for sc := 0; sc <= maxScr; sc++ {
					cm1.scroll = sc
					v := ansi.Strip(cm1.reviewLayout().view())
					if w < 90 && assertScrollRailGapInView(t, mode.name+" conflict-after", w, v) {
						sawNarrowRail = true
					}
					for _, row := range strings.Split(v, "\n") {
						allAfter1 = append(allAfter1, strings.TrimRight(row, " █│#|"))
					}
				}
				joinedAfter1 := strings.Join(allAfter1, "\n")
				normalizedAfter1 := strings.Join(strings.Fields(joinedAfter1), " ")
				for _, want := range []string{"Command", "claude --resume", "Config dir", claudeConnectionChangedNotice} {
					if !strings.Contains(normalizedAfter1, want) {
						t.Fatalf("%s %v missing %q across scrolled confirm view:\n%s", mode.name, sz, want, joinedAfter1)
					}
				}
				if h >= 16 && !strings.Contains(joinedAfter1, "Session") {
					t.Fatalf("%s %v expected Session band at height >= 16:\n%s", mode.name, sz, joinedAfter1)
				}
				if h < 16 && (strings.Contains(joinedAfter1, "── Session") || strings.Contains(joinedAfter1, "-- Session")) {
					t.Fatalf("%s %v expected Session band omitted at height < 16:\n%s", mode.name, sz, joinedAfter1)
				}

				// 2. Stop-and-remove confirmation: Status KV, no legacy emoji, working vs idle impact role.
				sm := newHarborModel(&fakeApplicationService{})
				sm.width, sm.height = w, h
				sm.screen = "confirm"
				sm.action = stopAndRemoveAction
				sm.reviewed = session{
					ID:                "work-1",
					Name:              "Active worker",
					CLI:               "codex",
					Mode:              "magpie",
					InstanceID:        "managed",
					MagpieModel:       "gpt-6.2-sol",
					ResponsesFormat:   responsesLite,
					WorkingDirectory:  "/Users/example/project",
					CodexSessionID:    "abcdef12-3456-4789-8000-111111111111",
				}
				obs := runtimeObservation{Presence: "observed", Activity: "working"}
				sm.reviewedObservation = &obs
				stopPlain := ansi.Strip(sm.reviewLayout().view())
				if hasLegacyFieldCursor(stopPlain) {
					t.Fatalf("%s %v stop-and-remove rendered legacy cursor:\n%s", mode.name, sz, stopPlain)
				}
				for _, emoji := range []string{"📂", "🤖", "🔌", "🧠", "💬"} {
					if strings.Contains(stopPlain, emoji) {
						t.Fatalf("%s %v stop-and-remove retained emoji %q:\n%s", mode.name, sz, emoji, stopPlain)
					}
				}
				if w < 90 && assertScrollRailGapInView(t, mode.name+" stop-and-remove", w, stopPlain) {
					sawNarrowRail = true
				}
			}
			if !sawNarrowRail {
				t.Fatalf("%s never exercised narrow (< 90 col) scroll rail gap check", mode.name)
			}
		})
	}
}

func TestReviewClampScrollAndDetailsRoundTrip(t *testing.T) {
	m := newHarborModel(&fakeApplicationService{})
	m.width, m.height = 46, 12
	m.screen = "confirm"
	m.action = "query-resume"
	m.reviewed = savedReviewFixture().session
	m.reviewed.ResponsesFormat = responsesLite
	m.notice = "Long warning notice that forces confirm body to overflow vertically on a compact 46x12 popup window so scrolling is active."
	m.reviewOpenedAt = time.Time{}

	maxConfirm := m.reviewLayout().MaxScroll
	if maxConfirm <= 0 {
		t.Fatalf("expected confirm view to overflow at 46x12, got MaxScroll=%d", maxConfirm)
	}

	// Scrolling past bottom via j, pgdown, and mouse wheel clamps cleanly at MaxScroll.
	for i := 0; i < maxConfirm+8; i++ {
		next, _ := m.Update(uiKey("j"))
		m = next.(harborModel)
	}
	if m.scroll != maxConfirm {
		t.Fatalf("expected j scroll clamped to %d, got %d", maxConfirm, m.scroll)
	}
	next, _ := m.Update(uiKey("pgdown"))
	m = next.(harborModel)
	if m.scroll != maxConfirm {
		t.Fatalf("expected pgdown clamped to %d, got %d", maxConfirm, m.scroll)
	}
	next, _ = m.Update(tea.MouseMsg{Button: tea.MouseButtonWheelDown})
	m = next.(harborModel)
	if m.scroll != maxConfirm {
		t.Fatalf("expected wheel down clamped to %d, got %d", maxConfirm, m.scroll)
	}

	// Simulate window growing taller while scroll was high: pressing k must clamp phantom offset immediately.
	m.scroll = maxConfirm + 25
	next, _ = m.Update(uiKey("k"))
	m = next.(harborModel)
	if m.scroll != max(0, maxConfirm-1) {
		t.Fatalf("expected phantom scroll clamped to %d on k, got %d", max(0, maxConfirm-1), m.scroll)
	}

	// Round-trip into Details (confirm-evidence) and back preserves action/reviewed and clamps scroll.
	next, _ = m.Update(uiKey("i"))
	m = next.(harborModel)
	if m.screen != "confirm-evidence" || m.scroll != 0 {
		t.Fatalf("expected confirm-evidence at scroll 0, got screen=%q scroll=%d", m.screen, m.scroll)
	}
	maxEvidence := m.reviewLayout().MaxScroll
	if maxEvidence > 0 {
		m.scroll = maxEvidence + 20
		next, _ = m.Update(uiKey("up"))
		m = next.(harborModel)
		if m.scroll != maxEvidence-1 {
			t.Fatalf("expected confirm-evidence phantom scroll clamped to %d, got %d", maxEvidence-1, m.scroll)
		}
	}
	next, _ = m.Update(uiKey("esc"))
	m = next.(harborModel)
	if m.screen != "confirm" || m.uiFocus != "evidence" || m.scroll != 0 {
		t.Fatalf("expected return to confirm with focus on evidence, got screen=%q focus=%q scroll=%d", m.screen, m.uiFocus, m.scroll)
	}
	// Returning from Details must re-arm reviewOpenedAt so an immediate repeated Enter cannot confirm.
	if time.Since(m.reviewOpenedAt) >= 200*time.Millisecond {
		t.Fatalf("expected reviewOpenedAt re-armed on return from Details")
	}
	next, cmd := m.Update(uiKey("enter"))
	if cmd != nil || next.(harborModel).screen != "confirm" {
		t.Fatalf("immediate Enter after returning from Details penetrated guard")
	}
}

func TestReviewBlockedConflictHidesCommandAndCandidateHitsStayStable(t *testing.T) {
	refA := herdrIdentity{Source: "herdr:claude", Agent: claudeClient, Kind: "id", Value: "aaaaaaaa-1111-4111-8111-111111111111"}
	refB := herdrIdentity{Source: "herdr:claude", Agent: claudeClient, Kind: "id", Value: "bbbbbbbb-2222-4222-8222-222222222222"}

	// 1. Blocked Claude Magpie recovery with 2 candidates must NOT display claude --resume before target choice.
	bm := newHarborModel(&fakeApplicationService{})
	bm.width, bm.height = 80, 24
	bm.screen = "confirm"
	bm.action = "query-resume"
	bm.reviewed = session{
		ID:          "cm-conflict",
		Name:        "Claude Magpie conflict",
		CLI:         claudeClient,
		Mode:        "magpie",
		InstanceID:  "gateway-a",
		MagpieURL:   "http://127.0.0.1:3500",
		MagpieModel: "api/alpha",
		Started:     true,
		Profile:     &profileBinding{ProfileID: "prof-cm", Client: claudeClient},
		ClaudeEnvironment: &claudeSessionEnvironment{
			ConfigDir:  "/fixture/claude",
			AuthMethod: "magpie",
			MagpieURL:  "http://127.0.0.1:3500",
		},
		Conversation: &conversationEvidence{Reference: refA, ObservedReference: &refB, Status: "conflict"},
	}
	bm.recoveryCandidates = []recoveryCandidate{
		{Label: "Originally saved", Reference: refA},
		{Label: "Last reported", Reference: refB},
	}
	bm.recoveryCursor = -1
	bm.recoveryBlocked = "Magpie instance offline"
	if bm.showRecoveryCommand() {
		t.Fatal("showRecoveryCommand must be false for blocked conflicted session before candidate choice")
	}
	blockedPlain := ansi.Strip(bm.reviewLayout().view())
	if strings.Contains(blockedPlain, "claude --resume") {
		t.Fatalf("blocked conflicted Claude Magpie leaked recovery command:\n%s", blockedPlain)
	}

	// 2. Candidate hit rectangles (X, Y, W, H) stay identical before and after 1/2 selection,
	// including when scrolled to offset 1 (where both candidates remain visible) and when overflow appears.
	cm := bm
	cm.width, cm.height = 46, 13
	cm.recoveryBlocked = ""
	cm.reviewOpenedAt = time.Time{}

	findHit := func(p uiPage, id string) uiRect {
		for _, h := range p.Hits {
			if h.ID == id {
				return h
			}
		}
		t.Fatalf("missing hit %q", id)
		return uiRect{}
	}

	before := cm.reviewLayout()
	h0Before := findHit(before, "recovery-candidate:0")
	h1Before := findHit(before, "recovery-candidate:1")

	next, _ := cm.Update(uiKey("1"))
	cm1 := next.(harborModel)
	after1 := cm1.reviewLayout()
	if got := findHit(after1, "recovery-candidate:0"); got != h0Before {
		t.Fatalf("candidate 0 hit rect changed after key 1: before=%+v after=%+v", h0Before, got)
	}
	if got := findHit(after1, "recovery-candidate:1"); got != h1Before {
		t.Fatalf("candidate 1 hit rect changed after key 1: before=%+v after=%+v", h1Before, got)
	}

	// At scroll=1 both candidates remain visible right below PinnedTop; pressing 2 keeps scroll=1 without jumping.
	if after1.MaxScroll >= 1 {
		cm1.scroll = 1
		h0Scroll1 := findHit(cm1.reviewLayout(), "recovery-candidate:0")
		next, _ = cm1.Update(uiKey("2"))
		cm2 := next.(harborModel)
		if cm2.scroll != 1 {
			t.Fatalf("expected scroll=1 preserved when candidates visible, got %d", cm2.scroll)
		}
		if got := findHit(cm2.reviewLayout(), "recovery-candidate:0"); got != h0Scroll1 {
			t.Fatalf("candidate 0 hit rect jumped at scroll=1: before=%+v after=%+v", h0Scroll1, got)
		}
	}
}
