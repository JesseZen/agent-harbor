package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

func recoveryConflictFixture(s session) session {
	s.Version, s.Started, s.Recovery = 3, true, "needs_review"
	s.CodexSessionID = "11111111-1111-4111-8111-111111111111"
	s.ReportedCodexID = "22222222-2222-4222-8222-222222222222"
	s.Conversation = &conversationEvidence{
		Reference:         herdrIdentity{Source: "herdr:codex", Agent: "codex", Kind: "id", Value: s.CodexSessionID},
		ObservedReference: &herdrIdentity{Source: "herdr:codex", Agent: "codex", Kind: "id", Value: s.ReportedCodexID},
		Status:            "conflict",
	}
	s.Candidates = []candidateEvidence{{ID: s.ReportedCodexID, LastSeen: time.Now().UTC()}}
	return s
}

func TestEnterRecoveryConflictKeyboardAndRetry(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	for _, key := range []string{"up", "down"} {
		t.Run(key, func(t *testing.T) {
			row := savedReviewFixture()
			row.session = recoveryConflictFixture(row.session)
			row.Name = "Unverified session title"
			row.CodexConnection = "caller"
			f := &fakeApplicationService{Sessions: []sessionView{row}}
			m := newHarborModel(f)
			m.width, m.height, m.sessions = 44, 12, f.Sessions
			m = appKey(m, "enter").(harborModel)
			view := m.View().Content
			for _, text := range []string{"Originally saved", "Last reported", "↑↓/jk select"} {
				if !strings.Contains(view, text) {
					t.Fatalf("missing %q at narrow width: %s", text, view)
				}
			}
			if strings.Contains(view, row.CodexSessionID) || strings.Contains(view, row.ReportedCodexID) || strings.Contains(view, row.Name) || strings.Contains(view, "\x1b[") || m.recoveryCursor != -1 {
				t.Fatal("unexpected initial recovery choice or view", view)
			}
			m = appKey(m, "enter").(harborModel)
			m = appKey(m, key).(harborModel)
			m = appKey(m, "esc").(harborModel)
			if f.LastApproval != nil || m.screen != "sessions" || m.searchSelectedID() != row.ID {
				t.Fatal("cancel saved a choice or lost the original selection")
			}
			m = appKey(m, "enter").(harborModel)
			m = appKey(m, key).(harborModel)
			f.Err = errors.New("fixture pane startup failed")
			m = appKey(m, "enter").(harborModel)
			want := row.CodexSessionID
			if key == "down" {
				want = row.ReportedCodexID
			}
			if f.LastApproval == nil || f.LastApproval.Recovery.Target.Value != want || !m.recoveryRetry || !strings.Contains(m.View().Content, "Retry recovery") {
				t.Fatal("retry lost explicit choice", m.View().Content, f.LastApproval)
			}
			m = appKey(m, "up").(harborModel)
			m = appKey(m, "down").(harborModel)
			_ = appKey(m, "enter")
			if f.LastApproval.Recovery.Target.Value != want {
				t.Fatal("retry changed the recovery target")
			}
		})
	}
}

func TestEnterRecoveryCandidateClickSelectsThenConfirms(t *testing.T) {
	row := savedReviewFixture()
	row.session = recoveryConflictFixture(row.session)
	f := &fakeApplicationService{Sessions: []sessionView{row}}
	m := newHarborModel(f)
	m.sessions = f.Sessions
	m = appKey(m, "enter").(harborModel)
	m = reviewClick(t, m, "recovery-candidate:1")
	if m.recoveryCursor != 1 || f.LastApproval != nil {
		t.Fatal("click did not select the reported conversation")
	}
	_ = reviewClick(t, m, "recovery-candidate:1")
	if f.LastApproval == nil || f.LastApproval.Recovery.Target.Value != row.ReportedCodexID {
		t.Fatal("clicking the current row did not confirm the reported conversation")
	}
}

func TestEnterRecoverySavesConflictChoiceAndRejectsStaleApproval(t *testing.T) {
	b := newTestBridge(t)
	for _, pair := range b.env {
		if key, value, ok := strings.Cut(pair, "="); ok {
			t.Setenv(key, value)
		}
	}
	h := harborService{}
	base, err := h.Create(sessionDraft{Directory: b.project, Connection: "local"})
	if err != nil {
		t.Fatal(err)
	}
	socket := queryTestSocket(t, b)
	t.Setenv("HERDR_SOCKET_PATH", socket)
	herdr := filepath.Join(b.root, "bin", "failed-query")
	if err := os.WriteFile(herdr, []byte("#!/bin/sh\ncat >/dev/null\nprintf bad-response\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_HARBOR_HERDR_BIN", herdr)
	base.HerdrSocket, base.HerdrSocketIdentity = socket, socketIdentity(socket)
	now := time.Now().UTC()
	base.RunToken, base.LastStartedAt, base.LastExitAt = "original-run", &now, &now
	for _, index := range []int{0, 1} {
		s := recoveryConflictFixture(base)
		if err := withSessions(func([]session) ([]session, error) { return []session{s}, nil }); err != nil {
			t.Fatal(err)
		}
		v, err := h.Get(s.ID)
		if err != nil {
			t.Fatal(err)
		}
		candidates, err := recoveryCandidates(s)
		if err != nil || len(candidates) != 2 {
			t.Fatal(candidates, err)
		}
		target := candidates[index].Reference
		fingerprint, err := recoveryConnectionFingerprint(v.session)
		if err != nil {
			t.Fatal(err)
		}
		a := sessionApproval{Session: v.session, Observation: &v.Runtime, Confirmed: true, DevelopmentQuery: true, QueryUncertaintyAccepted: true, Recovery: &recoveryApproval{Target: target, Fingerprint: fingerprint}}
		projectConfig := filepath.Join(s.WorkingDirectory, ".codex", "config.toml")
		if err := os.MkdirAll(filepath.Dir(projectConfig), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(projectConfig, []byte(`openai_base_url = "http://127.0.0.1:51000/v1"`), 0600); err != nil {
			t.Fatal(err)
		}
		if err := h.Open(a); !errors.Is(err, errRecoveryStale) {
			t.Fatal("connection change accepted", err)
		}
		unchanged, _ := getSession(s.ID)
		if !sameSession(unchanged, v.session) {
			t.Fatal("stale approval wrote a choice", unchanged)
		}
		if err := os.Remove(projectConfig); err != nil {
			t.Fatal(err)
		}
		var retry *recoveryOpenError
		if err := h.Open(a); !errors.As(err, &retry) || !strings.Contains(err.Error(), "incompatible Herdr query") {
			t.Fatal("failed query lost its recovery approval", err)
		}
		saved, _ := getSession(s.ID)
		if !sameSession(saved, retry.approval.Session) || saved.CodexSessionID != target.Value || !sameProfileBinding(saved.Profile, s.Profile) || saved.Mode != s.Mode || saved.RunToken != s.RunToken {
			t.Fatal("confirmed choice, Profile, connection or old-run evidence changed", saved)
		}
		var original session
		if len(saved.Reassociations) != 1 || json.Unmarshal(saved.Reassociations[0].Original, &original) != nil || !sameSession(original, s) {
			t.Fatal("original conflict evidence was lost", saved.Reassociations)
		}
		if err := h.Open(retry.approval); !errors.As(err, &retry) || retry.approval.Recovery.Target != target {
			t.Fatal("retry did not retain the selected reference", err)
		}
	}
}

func TestEnterRecoveryRejectsOccupiedTargetRegardlessOfEvidenceSource(t *testing.T) {
	s := recoveryConflictFixture(session{CLI: "codex"})
	ref := *s.Conversation.ObservedReference
	selected := recoveryTarget(s, ref)
	ref.Source = "another source"
	if err := recoveryOccupied(selected, []sessionView{{Runtime: runtimeObservation{Presence: "observed", Reference: &ref}}}); !errors.Is(err, errConversationObserved) {
		t.Fatal("occupied target was accepted", err)
	}
	s.Conversation.ObservedReference, s.ReportedCodexID = nil, ""
	if candidates, err := recoveryCandidates(s); err == nil || len(candidates) != 0 {
		t.Fatal("incomplete report became a recovery option", candidates, err)
	}
}

func TestChoiceRowControlStatesColorNoColorAndASCII(t *testing.T) {
	t.Run("no_color_disabled_cjk_and_rail_hit_boundary", func(t *testing.T) {
		t.Setenv("NO_COLOR", "1")
		p := newUIPage(44, 10)
		p.choiceRow(uiChoiceRow{ID: "choice:0", Key: "1", Label: "Originally saved", Meta: "11111111…1111", Row: uiRowStyle{}})
		p.choiceRow(uiChoiceRow{ID: "choice:1", Key: "2", Label: "Last reported", Meta: "调研会话恢复标题超长测试", Row: uiRowStyle{cursor: true}})
		p.choiceRow(uiChoiceRow{ID: "choice:2", Key: "3", Label: "Old target", Row: uiRowStyle{disabled: true}})
		out := p.view()
		if strings.Contains(out, "\x1b[") {
			t.Fatalf("NO_COLOR choiceRow emitted ANSI escapes:\n%q", out)
		}
		if !strings.Contains(out, "  ○ [1] Originally saved · 11111111…1111") {
			t.Fatalf("missing unselected radio row:\n%s", out)
		}
		if !strings.Contains(out, "> ● [2] Last reported · 调研会话") {
			t.Fatalf("missing CJK metadata visible at truncation boundary:\n%s", out)
		}
		if !strings.Contains(out, "  × Old target · unavailable") || strings.Contains(out, "[3]") {
			t.Fatalf("disabled row must suppress [3] and mark unavailable explicitly:\n%s", out)
		}
		for _, line := range strings.Split(out, "\n") {
			if ansi.StringWidth(line) != 44 {
				t.Fatalf("unexpected rendered width %d != 44: %q", ansi.StringWidth(line), line)
			}
		}
		if len(p.Hits) != 2 || p.Hits[0].ID != "choice:0" || p.Hits[1].ID != "choice:1" {
			t.Fatalf("unexpected choiceRow hits (disabled must not register): %+v", p.Hits)
		}
		// Right-edge scroll rail sits at column Width-1 (43); hit region must stop before it.
		for _, hit := range p.Hits {
			if hit.contains(p.Width-1, hit.Y) || hit.X+hit.W != p.Width-1 {
				t.Fatalf("choiceRow hit overlapped right scroll rail column %d: %+v", p.Width-1, hit)
			}
		}
	})

	t.Run("ascii_fallback_and_narrow_stub_suppression", func(t *testing.T) {
		t.Setenv("NO_COLOR", "1")
		t.Setenv("AGENT_HARBOR_ASCII", "1")
		p := newUIPage(30, 6)
		p.choiceRow(uiChoiceRow{ID: "choice:0", Key: "1", Label: "Originally saved", Meta: "11111111…1111", Row: uiRowStyle{}})
		p.choiceRow(uiChoiceRow{ID: "choice:1", Key: "2", Label: "Last reported", Meta: "22222222…2222", Row: uiRowStyle{cursor: true}})
		p.choiceRow(uiChoiceRow{ID: "choice:2", Key: "3", Label: "Old target", Row: uiRowStyle{disabled: true}})
		out := p.view()
		lines := strings.Split(out, "\n")
		if strings.TrimRight(lines[0], " ") != "   ( ) [1] Originally saved" {
			t.Fatalf("narrow ASCII row should omit metadata stub cleanly, got %q", lines[0])
		}
		if !strings.Contains(lines[1], "> (*) [2] Last reported") {
			t.Fatalf("missing ASCII selected radio marker:\n%s", out)
		}
		if !strings.Contains(lines[2], "  (x) Old target") || strings.Contains(out, "[3]") {
			t.Fatalf("missing ASCII disabled cue or leaked shortcut badge:\n%s", out)
		}
		for _, line := range lines {
			if ansi.StringWidth(line) != 30 {
				t.Fatalf("unexpected ASCII width %d != 30: %q", ansi.StringWidth(line), line)
			}
		}
	})

	t.Run("truecolor_hover_selBg", func(t *testing.T) {
		prev := lipgloss.Writer.Profile
		lipgloss.Writer.Profile = colorprofile.TrueColor
		defer func() { lipgloss.Writer.Profile = prev }()
		t.Setenv("NO_COLOR", "")
		_ = os.Unsetenv("NO_COLOR")
		t.Setenv("TERM", "xterm-256color")

		p := newUIPage(50, 4)
		p.choiceRow(uiChoiceRow{ID: "choice:0", Key: "1", Label: "Originally saved", Meta: "11111111…1111", Row: uiRowStyle{hovered: true}})
		out := p.view()
		// harborPalette["selBg"] = #3A4050 -> RGB 58, 64, 80.
		if !strings.Contains(out, "48;2;58;64;80") {
			t.Fatalf("hovered choiceRow missing TrueColor selBg sequence:\n%q", out)
		}
	})

	t.Run("shortConversationID_unicode_grapheme_safe", func(t *testing.T) {
		got := shortConversationID("会话一二三四五六七八九十甲乙丙丁")
		if got != "会话一二三四五六…甲乙丙丁" {
			t.Fatalf("shortConversationID corrupted Unicode: got %q", got)
		}
		combined := shortConversationID("a\u0301b\u0301c\u0301d\u0301e\u0301f\u0301g\u0301h\u0301i\u0301j\u0301k\u0301l\u0301m\u0301n\u0301")
		if !strings.Contains(combined, "…") || strings.HasPrefix(combined, "\u0301") {
			t.Fatalf("shortConversationID split combining mark: got %q", combined)
		}
	})
}

func TestEnterRecoveryChoiceUINoLayoutJumpMetadataAndSizes(t *testing.T) {
	savedAt := time.Date(2026, 12, 1, 12, 10, 0, 0, time.UTC)
	reportedAt := time.Date(2026, 12, 1, 12, 25, 0, 0, time.UTC)

	makeModel := func(w, h int) harborModel {
		row := savedReviewFixture()
		row.session = recoveryConflictFixture(row.session)
		row.Conversation.ObservedAt = savedAt
		row.Candidates = []candidateEvidence{{ID: row.ReportedCodexID, LastSeen: reportedAt}}
		row.Name = "Unverified session title"
		row.CodexConnection = "caller"
		f := &fakeApplicationService{Sessions: []sessionView{row}}
		m := newHarborModel(f)
		m.width, m.height, m.sessions = w, h, f.Sessions
		return appKey(m, "enter").(harborModel)
	}

	hitY := func(p uiPage, id string) int {
		for _, r := range p.Hits {
			if r.ID == id {
				return r.Y
			}
		}
		return -1
	}

	for _, mode := range []struct {
		name  string
		noCol bool
		ascii bool
	}{
		{name: "color"},
		{name: "no_color", noCol: true},
		{name: "ascii", noCol: true, ascii: true},
	} {
		t.Run(mode.name, func(t *testing.T) {
			if mode.noCol {
				t.Setenv("NO_COLOR", "1")
			}
			if mode.ascii {
				t.Setenv("AGENT_HARBOR_ASCII", "1")
			}
			for _, sz := range [][2]int{{44, 12}, {41, 16}, {46, 15}, {57, 21}, {105, 33}} {
				m := makeModel(sz[0], sz[1])
				beforePage := m.renderedPage()
				beforeView := beforePage.view()
				for _, line := range strings.Split(beforeView, "\n") {
					if ansi.StringWidth(line) != sz[0] {
						t.Fatalf("%s %v line width %d != %d: %q", mode.name, sz, ansi.StringWidth(line), sz[0], line)
					}
				}
				if mode.noCol && strings.Contains(beforeView, "\x1b[") {
					t.Fatalf("%s %v emitted ANSI under NO_COLOR", mode.name, sz)
				}
				plainBefore := cleanUI(beforeView)
				for _, want := range []string{"Originally saved", "Last reported", "[1]", "[2]", "11111111", "22222222"} {
					if !strings.Contains(plainBefore, want) {
						t.Fatalf("%s %v missing %q:\n%s", mode.name, sz, want, plainBefore)
					}
				}
				if strings.Contains(plainBefore, "11111111-1111-4111-8111-111111111111") ||
					strings.Contains(plainBefore, "22222222-2222-4222-8222-222222222222") ||
					strings.Contains(plainBefore, "Unverified session title") {
					t.Fatalf("%s %v leaked full UUID or unverified session name:\n%s", mode.name, sz, plainBefore)
				}
				if sz[1] >= 16 && !strings.Contains(plainBefore, "Session") {
					t.Fatalf("%s %v missing Session groupBand:\n%s", mode.name, sz, plainBefore)
				}
				if sz[1] < 16 && strings.Contains(plainBefore, "── Session") {
					t.Fatalf("%s %v should omit Session groupBand at tight height:\n%s", mode.name, sz, plainBefore)
				}

				y0Before := hitY(beforePage, "recovery-candidate:0")
				y1Before := hitY(beforePage, "recovery-candidate:1")
				first, ok := findPageHit(beforePage, "recovery-candidate:0")
				if !ok || y1Before != y0Before+first.H {
					t.Fatalf("%s %v missing/misaligned candidate hits: y0=%d y1=%d", mode.name, sz, y0Before, y1Before)
				}
				if hitY(beforePage, "evidence") < 0 || hitY(beforePage, "review:esc") < 0 {
					t.Fatalf("%s %v missing footer hits", mode.name, sz)
				}
				if hitY(beforePage, "review:enter") >= 0 {
					t.Fatalf("%s %v review:enter must stay disabled before choice", mode.name, sz)
				}
				foundDisabled := false
				for _, a := range m.reviewActions() {
					if a.ID == "review:enter" && a.Disabled == "Pick 1 or 2 first" {
						foundDisabled = true
					}
				}
				if !foundDisabled {
					t.Fatalf("expected review:enter disabled reason 'Pick 1 or 2 first', got %+v", m.reviewActions())
				}

				// Selecting 1 or 2 must NOT shift row Y positions (zero layout jump) and must enable review:enter.
				m1 := appKey(m, "1").(harborModel)
				after1Page := m1.renderedPage()
				if hitY(after1Page, "recovery-candidate:0") != y0Before || hitY(after1Page, "recovery-candidate:1") != y1Before {
					t.Fatalf("%s %v layout jumped after key 1: before=(%d,%d) after=(%d,%d)",
						mode.name, sz, y0Before, y1Before, hitY(after1Page, "recovery-candidate:0"), hitY(after1Page, "recovery-candidate:1"))
				}
				if hitY(after1Page, "review:enter") < 0 {
					t.Fatalf("%s %v review:enter not enabled after selecting candidate 1", mode.name, sz)
				}
				plainAfter1 := cleanUI(after1Page.view())
				for _, want := range []string{savedAt.Local().Format("Jan 2 15:04"), "herdr:"} {
					if !strings.Contains(plainAfter1, want) {
						t.Fatalf("%s %v missing candidate evidence %q:\n%s", mode.name, sz, want, plainAfter1)
					}
				}

				m2 := appKey(m1, "2").(harborModel)
				if m2.recoveryCursor != 1 {
					t.Fatalf("%s %v key 2 did not switch cursor to 1: got %d", mode.name, sz, m2.recoveryCursor)
				}
				after2Page := m2.renderedPage()
				if hitY(after2Page, "recovery-candidate:0") != y0Before || hitY(after2Page, "recovery-candidate:1") != y1Before {
					t.Fatalf("%s %v layout jumped after key 2", mode.name, sz)
				}
				// Hovering row 0 moves rowHover without changing recoveryCursor.
				next, _ := m2.Update(tea.MouseMotionMsg(tea.Mouse{X: 2, Y: y0Before}))
				hovered := next.(harborModel)
				if hovered.rowHover != "recovery-candidate:0" || hovered.recoveryCursor != 1 {
					t.Fatalf("%s %v hover failed: rowHover=%q cursor=%d", mode.name, sz, hovered.rowHover, hovered.recoveryCursor)
				}
			}
		})
	}
}

func TestEnterRecoveryEnrichesAGYAnnotationTitlesAndConflictObservedAt(t *testing.T) {
	b := newTestBridge(t)
	for _, pair := range b.env {
		if key, value, ok := strings.Cut(pair, "="); ok {
			t.Setenv(key, value)
		}
	}
	userHome := os.Getenv("HOME")
	historyDir := filepath.Join(userHome, ".gemini", "antigravity-cli")
	annDir := filepath.Join(historyDir, "annotations")
	if err := os.MkdirAll(annDir, 0700); err != nil {
		t.Fatal(err)
	}
	savedID := "aaaaaaaa-1111-4111-8111-111111111111"
	reportedID := "bbbbbbbb-2222-4222-8222-222222222222"
	if err := os.WriteFile(filepath.Join(annDir, savedID+".pbtxt"), []byte("title: \"Fix login flow "+strings.ToUpper(savedID)+"\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(annDir, reportedID+".pbtxt"), []byte("title: \"Refactor billing\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	histID, err := profileDirectory(historyDir, false)
	if err != nil {
		t.Fatal(err)
	}
	h := harborService{}
	profRec, err := h.ensureAGYProfile()
	if err != nil {
		t.Fatalf("ensureAGYProfile: %v", err)
	}
	binding, err := bindingOf(profRec, agyClient)
	if err != nil {
		t.Fatalf("bindingOf: %v", err)
	}

	savedAt := time.Date(2026, 12, 1, 9, 15, 0, 0, time.UTC)
	reportedAt := time.Date(2026, 12, 1, 10, 45, 0, 0, time.UTC)
	row := sessionView{
		session: session{
			ID:               "agy-conflict-1",
			Name:             "Unverified AGY title",
			CLI:              agyClient,
			Mode:             "local",
			WorkingDirectory: b.project,
			Profile:          &binding,
			AGYEnvironment:   &agySessionEnvironment{HistoryIdentity: histID},
			Version:          3,
			Started:          true,
			Recovery:         "needs_review",
			Conversation: &conversationEvidence{
				Reference:         herdrIdentity{Source: "herdr:antigravity_cli", Agent: agyClient, Kind: "id", Value: savedID},
				ObservedReference: &herdrIdentity{Source: "herdr:antigravity_cli", Agent: agyClient, Kind: "id", Value: reportedID},
				ObservedAt:        savedAt,
				Status:            "conflict",
			},
		},
		AGYStatus: &agyStatusSnapshot{
			ConversationID: reportedID,
			UpdatedAt:      reportedAt,
		},
		Runtime: runtimeObservation{Presence: "historical_exit", Activity: "unknown"},
	}

	f := &fakeApplicationService{Sessions: []sessionView{row}}
	m := newHarborModel(f)
	m.width, m.height, m.sessions = 105, 33, f.Sessions
	m = appKey(m, "enter").(harborModel)
	if len(m.recoveryCandidates) != 2 {
		t.Fatalf("expected 2 AGY recovery candidates, got %d (blocked=%q)", len(m.recoveryCandidates), m.recoveryBlocked)
	}
	if m.recoveryCandidates[0].Title != "Fix login flow aaaaaaaa…1111" || !m.recoveryCandidates[0].Seen.Equal(savedAt) {
		t.Fatalf("candidate 0 missing AGY annotation title/case-insensitive UUID redaction or ObservedAt: %+v", m.recoveryCandidates[0])
	}
	if m.recoveryCandidates[1].Title != "Refactor billing" || !m.recoveryCandidates[1].Seen.Equal(reportedAt) {
		t.Fatalf("candidate 1 missing AGY annotation title or AGYStatus UpdatedAt: %+v", m.recoveryCandidates[1])
	}
	view := cleanUI(m.View().Content)
	for _, want := range []string{"[1] Originally saved", "aaaaaaaa…1111", "Fix login flow", "[2] Last reported", "bbbbbbbb…2222", "Refactor billing"} {
		if !strings.Contains(view, want) {
			t.Fatalf("AGY choice view missing %q:\n%s", want, view)
		}
	}
	if strings.Contains(strings.ToLower(view), savedID) || strings.Contains(strings.ToLower(view), reportedID) || strings.Contains(view, "agy --conversation") {
		t.Fatalf("AGY choice view leaked full UUID or command before pick:\n%s", view)
	}
}

func TestSessionsPreviewStoppedConflictActionableHint(t *testing.T) {
	const wantHint = "Press Enter to choose which conversation to resume."

	base := savedReviewFixture()
	base.session = recoveryConflictFixture(base.session)
	base.Reason = "Conversation identity conflicts with the saved record."
	base.Running = false
	base.Runtime = runtimeObservation{Presence: "historical_exit", Activity: "unknown"}

	m := newHarborModel(&fakeApplicationService{Sessions: []sessionView{base}})
	m.width, m.height = 105, 33

	// Stopped 2-candidate conflict shows actionable hint cleanly even at min split right width (54).
	for _, expanded := range []bool{false, true} {
		header := cleanUI(strings.Join(m.previewHeaderContext(base, 54, expanded), "\n"))
		if !strings.Contains(header, "Conversation identity conflicts with the saved record.") {
			t.Fatalf("expanded=%v missing conflict diagnosis:\n%s", expanded, header)
		}
		if !strings.Contains(header, wantHint) {
			t.Fatalf("expanded=%v missing actionable Enter hint:\n%s", expanded, header)
		}
	}
	if details := cleanUI(m.details(base)); !strings.Contains(details, "Press Enter from Sessions to choose which conversation to resume.") {
		t.Fatalf("details missing conflict recovery hint:\n%s", details)
	}

	// While search input owns Enter, hide the "Press Enter" hint so it does not mislead.
	searching := m
	searching.searchFocus = "sessions"
	if header := cleanUI(strings.Join(searching.previewHeaderContext(base, 70, false), "\n")); strings.Contains(header, wantHint) {
		t.Fatalf("search-focused preview should not claim Enter opens chooser:\n%s", header)
	}

	// Running/observed conflict must NOT suggest Enter chooses a conversation (Enter focuses terminal).
	running := base
	running.Running = true
	running.Runtime = runtimeObservation{Presence: "observed", Activity: "idle", RunVerified: true}
	if header := cleanUI(strings.Join(m.previewHeaderContext(running, 70, false), "\n")); strings.Contains(header, wantHint) {
		t.Fatalf("running session should not show stopped conflict choice hint:\n%s", header)
	}

	// Archived conflict must NOT suggest Enter chooses a conversation (Enter opens Details).
	archived := base
	archived.Archived = true
	if header := cleanUI(strings.Join(m.previewHeaderContext(archived, 70, false), "\n")); strings.Contains(header, wantHint) {
		t.Fatalf("archived session should not show conflict choice hint:\n%s", header)
	}

	// Incomplete conflict (cannot form 2 valid candidates) must NOT promise a choice.
	incomplete := base
	incomplete.Conversation = &conversationEvidence{
		Reference: base.Conversation.Reference,
		Status:    "conflict",
	}
	incomplete.ReportedCodexID = ""
	if header := cleanUI(strings.Join(m.previewHeaderContext(incomplete, 70, false), "\n")); strings.Contains(header, wantHint) {
		t.Fatalf("incomplete conflict should not promise target choice:\n%s", header)
	}

	// Missing Profile binding or unverified prior run must NOT promise a choice in preview, Details, or footer.
	missingProfile := base
	missingProfile.Profile = nil
	unverifiedRun := base
	unverifiedRun.Runtime = runtimeObservation{Presence: "not_observed", Activity: "unknown"}

	for _, tc := range []struct {
		name      string
		row       sessionView
		wantPick  bool
		wideLabel string
		thinLabel string
	}{
		{name: "recoverable_stopped_conflict", row: base, wantPick: true, wideLabel: "Choose recovery target", thinLabel: "Choose target"},
		{name: "missing_profile", row: missingProfile, wantPick: false, wideLabel: "Check recovery", thinLabel: "Recovery"},
		{name: "unverified_prior_run", row: unverifiedRun, wantPick: false, wideLabel: "Check recovery", thinLabel: "Recovery"},
		{name: "incomplete_candidates", row: incomplete, wantPick: false, wideLabel: "Check recovery", thinLabel: "Recovery"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sm := newHarborModel(&fakeApplicationService{Sessions: []sessionView{tc.row}})
			sm.sessions = []sessionView{tc.row}
			sm.width, sm.height = 105, 33
			wideView := cleanUI(sm.View().Content)
			if strings.Contains(wideView, wantHint) != tc.wantPick {
				t.Fatalf("split preview hint mismatch (want %v):\n%s", tc.wantPick, wideView)
			}
			if !strings.Contains(wideView, tc.wideLabel) {
				t.Fatalf("split footer missing %q:\n%s", tc.wideLabel, wideView)
			}
			if strings.Contains(cleanUI(sm.details(tc.row)), "Press Enter from Sessions to choose") != tc.wantPick {
				t.Fatalf("details hint mismatch (want %v)", tc.wantPick)
			}
			sm.width, sm.height = 44, 15
			narrowView := cleanUI(sm.View().Content)
			if !strings.Contains(narrowView, tc.thinLabel) {
				t.Fatalf("narrow footer missing %q:\n%s", tc.thinLabel, narrowView)
			}
		})
	}
}

func TestEnterRecoveryMagpieMissingProfileFallbackKeepsFooterActionsReachable(t *testing.T) {
	for _, sz := range [][2]int{{41, 16}, {44, 12}, {46, 15}, {57, 21}, {105, 33}} {
		row := savedReviewFixture()
		row.session = recoveryConflictFixture(row.session)
		row.CodexConnection = ""
		f := &fakeApplicationService{Sessions: []sessionView{row}, SelectionErr: errCodexProfileMissing}
		m := newHarborModel(f)
		m.width, m.height, m.sessions = sz[0], sz[1], f.Sessions
		m = appKey(m, "enter").(harborModel)
		m = appKey(m, "1").(harborModel)
		page := m.renderedPage()
		for _, id := range []string{"review:b", "evidence", "review:esc"} {
			found := false
			for _, hit := range page.Hits {
				if hit.ID == id {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("size %v missing clickable footer action %q:\n%s", sz, id, cleanUI(page.view()))
			}
		}
	}
}

func TestEnterRecoveryAGYDetailsHidesCommandBeforePickAndSanitizesTitleUUIDs(t *testing.T) {
	savedID := "aaaaaaaa-1111-4111-8111-111111111111"
	reportedID := "bbbbbbbb-2222-4222-8222-222222222222"
	savedAt := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	reportedAt := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

	prof := &profileBinding{ProfileID: "agy-shared", Client: agyClient, EnvironmentID: "env-1"}
	row := sessionView{
		session: session{
			ID:               "agy-status-fallback",
			Name:             "Unverified AGY",
			CLI:              agyClient,
			Mode:             "local",
			WorkingDirectory: "/projects/agy",
			Profile:          prof,
			Version:          3,
			Started:          true,
			Recovery:         "needs_review",
			Conversation: &conversationEvidence{
				Reference:         herdrIdentity{Source: "herdr:antigravity_cli", Agent: agyClient, Kind: "id", Value: savedID},
				ObservedReference: &herdrIdentity{Source: "herdr:antigravity_cli", Agent: agyClient, Kind: "id", Value: reportedID},
				ObservedAt:        savedAt,
				Status:            "conflict",
			},
		},
		AGYStatus: &agyStatusSnapshot{
			ConversationID:    reportedID,
			ConversationTitle: "Investigate " + reportedID + " vs " + savedID,
			UpdatedAt:         reportedAt,
		},
		Runtime: runtimeObservation{Presence: "historical_exit", Activity: "unknown"},
	}

	f := &fakeApplicationService{Sessions: []sessionView{row}}
	m := newHarborModel(f)
	m.width, m.height, m.sessions = 105, 33, f.Sessions
	m = appKey(m, "enter").(harborModel)

	// Matching AGYStatus fallback populates candidate 1 and abbreviates embedded UUIDs;
	// mismatching ConversationID does NOT bleed onto candidate 0.
	if m.recoveryCandidates[0].Title != "" {
		t.Fatalf("mismatching AGYStatus title bled onto candidate 0: %+v", m.recoveryCandidates[0])
	}
	if !strings.Contains(m.recoveryCandidates[1].Title, "bbbbbbbb…2222") || strings.Contains(m.recoveryCandidates[1].Title, reportedID) || strings.Contains(m.recoveryCandidates[1].Title, savedID) {
		t.Fatalf("candidate 1 title did not abbreviate UUIDs cleanly: %q", m.recoveryCandidates[1].Title)
	}
	summary := cleanUI(m.View().Content)
	if strings.Contains(summary, savedID) || strings.Contains(summary, reportedID) || strings.Contains(summary, "agy --conversation") {
		t.Fatalf("summary leaked full UUID or command before pick:\n%s", summary)
	}

	// Pressing i (Details) before choosing MUST NOT render `agy --conversation`.
	detailsBefore := appKey(m, "i").(harborModel)
	if strings.Contains(cleanUI(detailsBefore.View().Content), "agy --conversation") {
		t.Fatalf("Details showed agy --conversation before candidate selection:\n%s", cleanUI(detailsBefore.View().Content))
	}

	// After picking candidate 1 or 2, Details renders that candidate's exact command.
	for idx, wantID := range []string{savedID, reportedID} {
		picked := appKey(m, string(rune('1'+idx))).(harborModel)
		detailsAfter := appKey(picked, "i").(harborModel)
		wantCmd := "agy --conversation " + wantID
		if !strings.Contains(strings.Join(strings.Fields(cleanUI(detailsAfter.View().Content)), " "), wantCmd) {
			t.Fatalf("Details after picking %d missing %q:\n%s", idx+1, wantCmd, cleanUI(detailsAfter.View().Content))
		}
	}
}

func TestEnterRecoverySingleCandidateAlignedKVWithoutEmoji(t *testing.T) {
	seen := time.Date(2026, 11, 29, 9, 55, 0, 0, time.UTC)
	for _, asciiMode := range []bool{false, true} {
		if asciiMode {
			t.Setenv("NO_COLOR", "1")
			t.Setenv("AGENT_HARBOR_ASCII", "1")
		} else {
			t.Setenv("NO_COLOR", "")
			t.Setenv("AGENT_HARBOR_ASCII", "")
		}
		row := savedReviewFixture()
		row.CodexConnection = "caller"
		row.Name = "Saved conversation"

		f := &fakeApplicationService{Sessions: []sessionView{row}}
		m := newHarborModel(f)
		m.width, m.height, m.sessions = 39, 16, f.Sessions
		m = appKey(m, "enter").(harborModel)
		if len(m.recoveryCandidates) != 1 || m.recoveryCursor != 0 {
			t.Fatalf("expected single auto-selected candidate, got len=%d cursor=%d blocked=%q", len(m.recoveryCandidates), m.recoveryCursor, m.recoveryBlocked)
		}
		m.recoveryCandidates[0].Seen = seen
		p := newUIPage(m.width, m.height)
		m.recoveryBody(&p)
		rendered := strings.Join(p.Lines, "\n")
		plain := ansi.Strip(rendered)
		if strings.Contains(plain, "💬") || strings.Contains(plain, "› ") {
			t.Fatalf("single-candidate recoveryBody leaked legacy field emoji or cursor:\n%s", plain)
		}
		if !strings.Contains(plain, "Conversation") || !strings.Contains(plain, "1111") {
			t.Fatalf("single-candidate recoveryBody missing Conversation KV:\n%s", plain)
		}
		view := ansi.Strip(m.View().Content)
		if strings.Count(view, "Saved conversation") != 1 ||
			!strings.Contains(view, chromeText("herdr:codex · "+seen.Local().Format("Jan 2 15:04"))) {
			t.Fatalf("single-candidate review repeated the name or split the source and time:\n%s", view)
		}
		for i, line := range strings.Split(plain, "\n") {
			if w := ansi.StringWidth(line); w > uiNarrowSafeWidth(m.width) {
				t.Fatalf("line %d exceeded narrow safe width %d > %d: %q", i, w, uiNarrowSafeWidth(m.width), line)
			}
		}
	}
}
