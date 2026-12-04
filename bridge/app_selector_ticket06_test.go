package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func selectorKey(m harborModel, k string) harborModel {
	n, c, _ := m.connectionSelectorInput(uiKey(k))
	return settleApp(n, c).(harborModel)
}

func TestNewMagpieModelStartsWithSearchOnDefaultInstance(t *testing.T) {
	m, f := formFixture()
	m.formFocus = formModel
	m.draft.Connection = "magpie"
	m.environment.DefaultInstance = "second"
	f.Reports = []instanceReport{
		{magpieInstance: magpieInstance{ID: "first"}, Health: instanceVerified},
		{magpieInstance: magpieInstance{ID: "second"}, Health: instanceVerified},
	}
	f.Models = []catalogModel{{ID: "provider/other"}, {ID: "group/one"}, {ID: "group/two"}}

	next, cmd := m.Update(uiKey("enter"))
	m = settleApp(next, cmd).(harborModel)
	if m.screen != "new-catalog" || m.uiFocus != "selector-search" || m.draft.Instance != "second" {
		t.Fatalf("expected focused model search for the default instance, got %s %s %q", m.screen, m.uiFocus, m.draft.Instance)
	}
	next, cmd = m.Update(uiKey("ctrl+o"))
	m = settleApp(next, cmd).(harborModel)
	if m.screen != "new-instance" || m.instanceRows()[m.instanceCursor].ID != "second" {
		t.Fatal("could not change instance from the focused model search")
	}
	next, cmd = m.Update(uiKey("enter"))
	m = settleApp(next, cmd).(harborModel)
	for _, key := range []string{"g", "r", "o", "u", "p", "/"} {
		next, cmd = m.Update(uiKey(key))
		m = settleApp(next, cmd).(harborModel)
	}
	rows := m.filteredModels()
	if m.catalogFilter != "group/" || len(rows) != 2 {
		t.Fatalf("typing did not filter the catalog: %q %+v", m.catalogFilter, rows)
	}
	for _, key := range []string{"down", "enter"} {
		next, cmd = m.Update(uiKey(key))
		m = settleApp(next, cmd).(harborModel)
	}
	if m.screen != "new-form" || m.draft.Model != rows[1].ID || !f.Acknowledged["second"] || len(f.Sessions) != 0 {
		t.Fatalf("search did not apply the explicitly selected model: %+v %v", m.draft, f.Calls)
	}
}

func TestNewMagpieModelAsksWhenDefaultInstanceIsUnavailable(t *testing.T) {
	m, f := formFixture()
	m.formFocus = formModel
	m.draft.Connection = "magpie"
	m.environment.DefaultInstance = "unavailable"
	f.Reports = []instanceReport{{magpieInstance: magpieInstance{ID: "other"}, Health: instanceVerified}}
	next, cmd := m.Update(uiKey("enter"))
	m = settleApp(next, cmd).(harborModel)
	if m.screen != "new-instance" || m.draft.Instance != "" || strings.Contains(strings.Join(f.Calls, "|"), "catalog") {
		t.Fatalf("unavailable default was silently substituted: %+v %v", m.draft, f.Calls)
	}
}

func TestFullAccessOptionsExplainFocusedField(t *testing.T) {
	m, _ := formFixture()
	m.width, m.height = 60, 24
	m.openCodexOptions(codexOptionEditor{returnScreen: "new-form", field: optionCompact, value: codexOptions{SandboxMode: "danger-full-access"}})
	if frame := strings.Join(strings.Fields(cleanUI(m.View().Content)), " "); !strings.Contains(frame, "Token threshold") {
		t.Fatalf("auto compact help missing with Full access selected: %s", frame)
	}
}

func TestCodexContextOptionsAreIndependent(t *testing.T) {
	model, _ := formFixture()
	model.width, model.height = 60, 24
	model.openCodexOptions(codexOptionEditor{returnScreen: "new-form", field: optionWindow, value: codexOptions{PostTurnCompactPercent: optionNumber(80)}})
	press := func(keys ...string) {
		for _, key := range keys {
			next, _ := model.Update(uiKey(key))
			model = next.(harborModel)
		}
	}
	check := func(window, compact string) {
		t.Helper()
		value := model.codexEditor.value
		if contextTokens(value.ContextWindow) != window || contextTokens(value.AutoCompactTokenLimit) != compact || *value.PostTurnCompactPercent != 80 {
			t.Fatalf("expected %s and %s, got %+v", window, compact, value)
		}
	}
	press("right")
	check("300K", "Inherited")
	press("enter", "down", "esc")
	check("300K", "Inherited")
	press("j")
	press("enter")
	frame := cleanUI(model.View().Content)
	for _, text := range []string{"Auto compact", "272K", "Recommended", "450K", "Above", "Custom"} {
		if !strings.Contains(frame, text) {
			t.Fatalf("picker missing %q: %s", text, frame)
		}
	}
	press("down", "enter")
	check("300K", "272K")
	press("right")
	check("300K", "450K")
	press("k", "l", "h")
	check("300K", "450K")
	press("enter", "down", "down", "enter")
	model.input.SetValue("420k")
	press("enter")
	check("420K", "450K")
	press("left")
	check("300K", "450K")
	press("right")
	check("500K", "450K")
	press("down", "enter", "down", "enter")
	model.input.SetValue("")
	press("enter")
	check("500K", "Inherited")
}

func TestCodexOptionsSplitFocusAndQuickChoices(t *testing.T) {
	model, fake := formFixture()
	model.service = &optionUIService{fakeApplicationService: fake}
	model.width, model.height = 104, 33
	model.openCodexOptions(codexOptionEditor{returnScreen: "new-form"})
	press := func(keys ...string) {
		for _, key := range keys {
			next, cmd := model.Update(uiKey(key))
			model = settleApp(next, cmd).(harborModel)
		}
	}
	frame := func(parts ...string) {
		t.Helper()
		view := cleanUI(model.View().Content)
		for _, part := range parts {
			if !strings.Contains(view, part) {
				t.Fatalf("missing %q: %s", part, view)
			}
		}
	}
	frame("Execution", "Context", "Advanced", "Workspace write", "Full access")
	press("l", "down", "right", "down")
	frame("Model: fixture", "low", "high")
	press("right", "right")
	if got := model.codexEditor.value; got.SandboxMode != "read-only" || got.ApprovalPolicy != "on-request" || got.ReasoningEffort != "high" {
		t.Fatalf("unexpected quick choices: %+v", got)
	}
	press("enter", "up")
	frame("Execution", "Advanced", "Select", "high")
	if model.codexEditor.field != optionReasoning || model.codexEditor.value.ReasoningEffort != "high" {
		t.Fatal("moving the right-hand cursor changed the draft or field")
	}
	press("enter")
	if model.codexEditor.mode != "" || model.codexEditor.field != optionReasoning || model.codexEditor.value.ReasoningEffort != "low" {
		t.Fatal("confirm did not return to the original field")
	}
	press("down", "right")
	if model.codexEditor.field != optionServiceTier || model.codexEditor.value.ServiceTier != "fast" {
		t.Fatalf("service tier quick choice failed: %+v", model.codexEditor.value)
	}
	press("down", "right", "enter", "down")
	next, _ := model.Update(tea.WindowSizeMsg{Width: 60, Height: 24})
	model = next.(harborModel)
	view := cleanUI(model.View().Content)
	if strings.Contains(view, "Execution") || !strings.Contains(view, "500K") {
		t.Fatalf("narrow editor did not replace the summary: %s", view)
	}
	press("esc")
	if model.codexEditor.field != optionWindow || model.codexEditor.mode != "" || *model.codexEditor.value.ContextWindow != 300000 {
		t.Fatal("cancel after resize did not restore overview and preserve value")
	}
}

func TestCodexOptionsAdvancedEditsStayInDraft(t *testing.T) {
	model, _ := formFixture()
	model.width, model.height = 104, 33
	model.openCodexOptions(codexOptionEditor{returnScreen: "new-form", field: optionPostTurn, value: codexOptions{
		PostTurnCompactPercent: optionNumber(90), WritableDirs: []string{"/original"},
	}})
	press := func(keys ...string) {
		for _, key := range keys {
			next, cmd := model.Update(uiKey(key))
			model = settleApp(next, cmd).(harborModel)
		}
	}
	press("right", "enter", "enter")
	model.input.SetValue("85")
	press("esc")
	if model.codexEditor.mode != "" || *model.codexEditor.value.PostTurnCompactPercent != 90 {
		t.Fatal("custom percent changed on cancel or was changed by a quick key")
	}
	press("enter", "up", "enter", "down", "enter", "d", "n")
	model.input.SetValue("/draft")
	press("enter", "esc")
	if got := model.codexEditor.value.WritableDirs; len(got) != 1 || got[0] != "/original" {
		t.Fatalf("directory cancel changed the draft: %v", got)
	}
	press("enter", "d", "n")
	model.input.SetValue("/accepted")
	press("enter", "enter")
	value := model.codexEditor.value
	if model.codexEditor.mode != "" || model.codexEditor.field != optionDirectories || *value.PostTurnCompactPercent != 0 ||
		len(value.WritableDirs) != 1 || value.WritableDirs[0] != "/accepted" || model.draft.CodexOptions != nil {
		t.Fatalf("advanced edits were not staged independently: %+v", value)
	}
}

func TestCodexOptionsIgnoresPriorReasoningLookup(t *testing.T) {
	model, fake := formFixture()
	model.service = &optionUIService{fakeApplicationService: fake}
	model.openCodexOptions(codexOptionEditor{returnScreen: "new-form", field: optionApproval})
	waiting, command := model.Update(uiKey("down"))
	if command == nil || waiting.(harborModel).servicePending {
		t.Fatal("reasoning lookup did not start asynchronously")
	}
	result := command()
	cancelled, _ := waiting.Update(uiKey("esc"))
	model = cancelled.(harborModel)
	model.openCodexOptions(codexOptionEditor{returnScreen: "new-form", field: optionWindow})
	next, _ := model.Update(result)
	model = next.(harborModel)
	if model.codexEditor.reasoning != nil || model.codexEditor.field != optionWindow {
		t.Fatal("an older editor's reasoning choices reached the new editor")
	}
}

func TestTicket06CancelAndStaleCatalog(t *testing.T) {
	m, _ := formFixture()
	m.width = 100
	m.height = 30
	m.draft.Name = "keep"
	m.formSaved = m.draft
	m.screen = "new-catalog"
	m.draft.Connection = "magpie"
	m.draft.Instance = "other"
	m.draft.Model = "group"
	m.generation = 9
	m = selectorKey(m, "esc")
	if m.draft != m.formSaved || m.screen != "new-form" {
		t.Fatal(m.draft)
	}
	next, _ := m.Update(appCatalog{generation: 9, instance: "other", models: []catalogModel{{ID: "stale"}}})
	m = next.(harborModel)
	if len(m.models) != 0 || m.screen != "new-form" {
		t.Fatal("stale result applied")
	}
}
func TestTicket06ExplicitApplyAndCreate(t *testing.T) {
	m, f := formFixture()
	binding := profileBinding{WorkspaceID: "workspace", ProfileID: "profile", Client: "codex", EnvironmentID: "codex-home"}
	f.ProfileRecords = []profile{{ID: binding.ProfileID, WorkspaceID: binding.WorkspaceID, Kind: profileExisting, Clients: []profileClientHome{{ID: binding.EnvironmentID, Client: binding.Client, Home: "/fixture/codex"}}}}
	m.width = 100
	m.height = 30
	m.draft.Profile = &binding
	m.formSaved = m.draft
	m.screen = "new-catalog"
	m.draft.Connection = "magpie"
	m.draft.Instance = "fixture"
	m.models = []catalogModel{{ID: "provider-model", OwnedBy: "synthetic"}, {ID: "routing-group", MagpieLabel: "Group"}}
	m = creationClick(t, m, "selector-model:routing-group")
	if m.draft.Model != "" {
		t.Fatal("row click committed")
	}
	m = creationClick(t, m, "selector-apply")
	if m.screen != "new-form" || m.draft.Model != "routing-group" || !f.Acknowledged["fixture"] {
		t.Fatal(m.draft, f.Calls)
	}
	if saved := f.ProfileRecords[0].Clients[0]; saved.LastMagpieInstanceID != "fixture" || saved.LastMagpieModelID != "routing-group" {
		t.Fatalf("applied model was not remembered: %+v", saved)
	}
	if strings.Contains(strings.Join(f.Calls, "|"), "create") {
		t.Fatal("selector launched")
	}
	m.formFocus = formCreate
	n, c := m.Update(uiKey("enter"))
	if n.(harborModel).screen != "busy" || c == nil {
		t.Fatal("Create not immediate", n.(harborModel).notice)
	}
	c()
	if len(f.Sessions) != 1 {
		t.Fatal(f.Calls)
	}
}
func TestTicket06SearchAndAppliedMarker(t *testing.T) {
	m, _ := formFixture()
	m.width = 100
	m.height = 30
	m.formSaved = sessionDraft{Connection: "magpie", Instance: "one", Model: "model"}
	m.draft = m.formSaved
	m.screen = "new-catalog"
	m.models = []catalogModel{{ID: "model"}, {ID: "group"}}
	m.catalogCursor = 1
	p, _ := m.connectionSelectorPage()
	_ = p
	m = selectorKey(m, "/")
	m = selectorKey(m, "g")
	if len(m.filteredModels()) != 1 || m.filteredModels()[0].ID != "group" {
		t.Fatal(m.catalogFilter)
	}
	m = selectorKey(m, "esc")
	m = selectorKey(m, "esc")
	m = selectorKey(m, "esc")
	if m.draft != m.formSaved {
		t.Fatal(m.draft)
	}
}

func TestTicket06CompactDisclosureAndPinnedActions(t *testing.T) {
	for _, size := range [][2]int{{46, 12}, {57, 21}, {105, 33}} {
		m, _ := formFixture()
		m.width, m.height = size[0], size[1]
		m.screen = "new-catalog"
		m.draft.Instance = "fixture"
		m.models = []catalogModel{{ID: "group/test"}}
		var document strings.Builder
		for scroll := 0; scroll < 20; scroll++ {
			m.scroll = scroll
			p, _ := m.connectionSelectorPage()
			for _, line := range p.Lines {
				// The rightmost cell is viewport chrome, not part of the disclosure text.
				line = strings.TrimSuffix(strings.TrimSuffix(cleanUI(line), "█"), "│")
				document.WriteString(line + "\n")
			}
			document.WriteByte('\n')
			for _, id := range []string{"selector-apply", "selector-cancel"} {
				found := false
				for _, r := range p.Hits {
					if r.ID == id && r.Y+r.H <= m.height {
						found = true
					}
				}
				if !found {
					t.Fatalf("%v scroll%d: %s hidden", size, scroll, id)
				}
			}
		}
		text := strings.Join(strings.Fields(cleanUI(document.String())), " ")
		for _, want := range []string{"Auxiliary requests may send conversation parts to other providers.", "Groups may switch members; an ID does not prove the destination."} {
			if !strings.Contains(text, want) {
				t.Fatalf("%v disclosure truncated: %s", size, text)
			}
		}
	}
}
func TestTicket06SwitchInstanceRequiresOwnAcknowledgement(t *testing.T) {
	m, f := formFixture()
	m.width = 100
	m.height = 30
	m.formSaved = m.draft
	m.screen = "new-catalog"
	m.draft.Connection = "magpie"
	m.draft.Instance = "second"
	m.models = []catalogModel{{ID: "group/fixture"}}
	f.Acknowledged = map[string]bool{"first": true}
	m = selectorKey(m, "enter")
	if !f.Acknowledged["second"] || m.screen != "new-form" {
		t.Fatal(f.Calls)
	}
}

func TestCodexCatalogInlineReasoningBarSearchSyncAndSizes(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("AGENT_HARBOR_ASCII", "")
	m, fake := formFixture()
	optSvc := &optionUIService{fakeApplicationService: fake}
	m.service = optSvc
	binding := profileBinding{WorkspaceID: "workspace", ProfileID: "profile", Client: "codex", EnvironmentID: "codex-home"}
	fake.ProfileRecords = []profile{{ID: binding.ProfileID, WorkspaceID: binding.WorkspaceID, Kind: profileExisting, Clients: []profileClientHome{{ID: binding.EnvironmentID, Client: binding.Client, Home: "/fixture/codex"}}}}
	m.width, m.height = 104, 33
	m.draft.Profile = &binding
	m.draft.Connection = "magpie"
	m.draft.Instance = "managed"
	m.draft.CodexOptions = (&codexOptions{SandboxMode: "read-only", ReasoningEffort: "xhigh"}).saved()
	m.formSaved = m.draft
	m.models = []catalogModel{
		{ID: "@codex-default", DisplayName: "Codex default (choose a model in Codex)"},
		{
			ID:                 "gpt-6.2-sol",
			DisplayName:        "GPT-6.2-Sol · Codex (cached)",
			Description:        "Fast, go-to model for coding and everyday work.",
			DefaultEffort:      "low",
			SupportedEfforts:   []string{"low", "medium", "high", "xhigh", "max", "ultra"},
			EffortDescriptions: map[string]string{"high": "Greater reasoning depth for complex problems", "max": "Maximum reasoning depth for the hardest problems", "ultra": "Maximum reasoning with automatic task delegation"},
		},
		{ID: "auto/gpt-6.2-sol", MagpieLabel: "GPT-6.2 Sol · routing group", OwnedBy: "aihub", SupportedEfforts: []string{"low", "high"}},
		{
			ID:                    "aihub/gpt-6.2-sol",
			MagpieLabel:           "GPT-6.2 Sol · aihub",
			OwnedBy:               "aihub",
			Description:           "GPT-6.2 Sol · aihub via magpie",
			SupportsResponsesLite: true,
			DefaultEffort:         "low",
			SupportedEfforts:      []string{"low", "medium", "high", "xhigh", "max", "ultra"},
			EffortDescriptions:    map[string]string{"high": "Greater reasoning depth for complex problems", "max": "Maximum reasoning depth for the hardest problems", "ultra": "Maximum reasoning with automatic task delegation"},
		},
		{
			ID:               "shuaiapi/codex-auto-review",
			MagpieLabel:      "codex-auto-review · shuaiapi",
			OwnedBy:          "shuaiapi",
			Description:      "codex-auto-review · shuaiapi (text only: Accepts images is in its provider's Model settings in magpie) via magpie",
			SupportedEfforts: []string{"low", "high"},
		},
	}
	m.modelsInstance = "managed"
	m.screen = "new-catalog"
	m.uiFocus = "selector-search"
	m.input.SetValue("")
	m.input.Focus()
	// Grouped order: [0]=@codex-default, [1]=gpt-6.2-sol, [2]=auto/gpt-6.2-sol, [3]=aihub/gpt-6.2-sol, [4]=shuaiapi/codex-auto-review
	m.catalogCursor = 3

	// Focused on aihub/gpt-6.2-sol: inherits current compatible effort "xhigh";
	// list shows clean groups, model descriptions, NO "Reasoning:" row spam, and NO duplicate provider names.
	view := cleanUI(m.View().Content)
	for _, want := range []string{"Codex", "Routing groups", "aihub", "shuaiapi", "Fast, go-to model for coding and everyday work.", "text only: Accepts images", "Lite", "Reasoning", "[xhigh]", "←→ reasoning"} {
		if !strings.Contains(view, want) {
			t.Fatalf("expected catalog view containing %q:\n%s", want, view)
		}
	}
	for _, unwanted := range []string{"Reasoning: xhigh", "aihub · aihub", "shuaiapi · shuaiapi", "via magpie"} {
		if strings.Contains(view, unwanted) {
			t.Fatalf("unexpected redundant text %q in catalog view:\n%s", unwanted, view)
		}
	}

	// Arrow right cycles xhigh -> max -> ultra, showing the model's REAL Codex effort descriptions.
	m = selectorKey(m, "right")
	if eff, _ := m.catalogSelectedEffort(m.filteredModels()[3]); eff != "max" {
		t.Fatalf("expected right arrow to cycle to max, got %q", eff)
	}
	if !strings.Contains(cleanUI(m.View().Content), "Maximum reasoning depth for the hardest problems") {
		t.Fatalf("expected real Codex max description:\n%s", cleanUI(m.View().Content))
	}
	m = selectorKey(m, "right")
	if !strings.Contains(cleanUI(m.View().Content), "Maximum reasoning with automatic task delegation") {
		t.Fatalf("expected real Codex ultra description:\n%s", cleanUI(m.View().Content))
	}
	// Cycle back to high (ultra -> Inherited -> low -> medium -> high).
	m = selectorKey(m, "right") // Inherited
	if !strings.Contains(cleanUI(m.View().Content), "model default: low") {
		t.Fatalf("expected Inherited to mention model default low:\n%s", cleanUI(m.View().Content))
	}
	m = selectorKey(m, "left") // ultra
	m = selectorKey(m, "left") // max
	m = selectorKey(m, "left") // xhigh
	m = selectorKey(m, "left") // high
	if eff, _ := m.catalogSelectedEffort(m.filteredModels()[3]); eff != "high" {
		t.Fatalf("expected effort high, got %q", eff)
	}
	if !strings.Contains(cleanUI(m.View().Content), "Greater reasoning depth for complex problems") {
		t.Fatalf("expected real Codex high description:\n%s", cleanUI(m.View().Content))
	}

	// Typing "h" while in search focus must filter models, NOT cycle reasoning.
	m = selectorKey(m, "h")
	if m.catalogFilter != "h" {
		t.Fatalf("expected 'h' to filter while search focused, got %q", m.catalogFilter)
	}
	// Clear filter with Esc; stays on new-catalog.
	m = selectorKey(m, "esc")
	if m.screen != "new-catalog" || m.catalogFilter != "" {
		t.Fatalf("expected Esc to clear filter only: screen=%s filter=%q", m.screen, m.catalogFilter)
	}

	// Move to shuaiapi/codex-auto-review (does not support draft's xhigh) -> Inherited + unsupported note.
	m.catalogCursor = 4
	if eff, unsupported := m.catalogSelectedEffort(m.filteredModels()[4]); eff != "" || !unsupported {
		t.Fatalf("expected unsupported draft effort fallback to Inherited, got eff=%q unsupported=%v", eff, unsupported)
	}
	if v := cleanUI(m.View().Content); !strings.Contains(v, "[Inherited]") || !strings.Contains(v, "current xhigh is not supported") {
		t.Fatalf("expected unsupported effort hint on model:\n%s", v)
	}

	// Move back to aihub/gpt-6.2-sol (still remembers staged "high") and test multi-size + ASCII zero overflow.
	m.catalogCursor = 3
	for _, ascii := range []bool{false, true} {
		if ascii {
			t.Setenv("AGENT_HARBOR_ASCII", "1")
		} else {
			t.Setenv("AGENT_HARBOR_ASCII", "")
		}
		for _, size := range [][2]int{{160, 45}, {100, 30}, {80, 24}, {60, 24}, {46, 12}} {
			m.width, m.height = size[0], size[1]
			frame := m.View().Content
			if !strings.Contains(cleanUI(frame), "Reasoning") || !strings.Contains(cleanUI(frame), "[high]") {
				t.Fatalf("size %v ascii=%v missing inline reasoning bar:\n%s", size, ascii, cleanUI(frame))
			}
			for _, line := range strings.Split(frame, "\n") {
				if ansi.StringWidth(line) > size[0] {
					t.Fatalf("size %v ascii=%v line overflow (%d > %d): %q", size, ascii, ansi.StringWidth(line), size[0], line)
				}
			}
		}
	}
	t.Setenv("AGENT_HARBOR_ASCII", "")
	m.width, m.height = 104, 33

	// Esc cancels without mutating draft or saved options.
	m = selectorKey(m, "esc")
	if m.screen != "new-form" || m.draft.Model != "" || codexOptionsValue(m.draft.CodexOptions).ReasoningEffort != "xhigh" {
		t.Fatalf("Esc mutated draft: screen=%s draft=%+v opts=%+v", m.screen, m.draft, m.draft.CodexOptions)
	}

	// Re-enter new-catalog, leave search, use h/l, and apply "high".
	m.formSaved = m.draft
	m.screen = "new-catalog"
	m.uiFocus = ""
	m.input.Blur()
	m.catalogCursor = 3
	m = selectorKey(m, "h") // xhigh -> high
	m = selectorKey(m, "enter")
	if m.screen != "new-form" || m.draft.Model != "aihub/gpt-6.2-sol" {
		t.Fatalf("apply failed: screen=%s model=%q", m.screen, m.draft.Model)
	}
	if got := codexOptionsValue(m.draft.CodexOptions); got.ReasoningEffort != "high" || got.SandboxMode != "read-only" {
		t.Fatalf("applied options wrong: %+v", got)
	}
	if optSvc.saved.ReasoningEffort != "high" || optSvc.saved.SandboxMode != "read-only" {
		t.Fatalf("RememberCodexOptions not updated: %+v", optSvc.saved)
	}

	// Main form shows "aihub/gpt-6.2-sol · high" on Model row and does NOT duplicate "high" in Options summary.
	formView := cleanUI(m.View().Content)
	if !strings.Contains(formView, "aihub/gpt-6.2-sol · high") {
		t.Fatalf("Model row missing reasoning suffix:\n%s", formView)
	}
	if summary := m.newSessionOptionsSummary(); strings.Contains(summary, "high") || !strings.Contains(summary, "Read only") || !strings.Contains(summary, "Responses Lite") {
		t.Fatalf("Options summary should deduplicate reasoning for Magpie model, got %q", summary)
	}

	// Switching to a model that does not support "high" and applying resets incompatible effort to Inherited.
	m.models = append(m.models, catalogModel{ID: "aihub/low-only", OwnedBy: "aihub", SupportedEfforts: []string{"low"}})
	m.formSaved = m.draft
	m.screen = "new-catalog"
	m.uiFocus = ""
	for i, r := range m.filteredModels() {
		if r.ID == "aihub/low-only" {
			m.catalogCursor = i
			break
		}
	}
	m = selectorKey(m, "enter")
	if m.screen != "new-form" || m.draft.Model != "aihub/low-only" || codexOptionsValue(m.draft.CodexOptions).ReasoningEffort != "" {
		t.Fatalf("incompatible effort was not reset to Inherited: model=%q opts=%+v", m.draft.Model, m.draft.CodexOptions)
	}
}

func TestEnrichCatalogEffortsAndCachedCodexEfforts(t *testing.T) {
	home := t.TempDir()
	cacheBody := `{"models":[{"slug":"gpt-6.2-sol","display_name":"GPT-6.2-Sol","description":"Fast, go-to model for coding and everyday work.","default_reasoning_level":"low","visibility":"list","supported_reasoning_levels":[{"effort":"low","description":"Fast responses with lighter reasoning"},{"effort":"high","description":"Greater reasoning depth for complex problems"}]}]}`
	if err := os.WriteFile(filepath.Join(home, "models_cache.json"), []byte(cacheBody), 0600); err != nil {
		t.Fatal(err)
	}
	cached := cachedCodexModelsIn(home)
	if len(cached) != 2 ||
		cached[1].Description != "Fast, go-to model for coding and everyday work." ||
		cached[1].DefaultEffort != "low" ||
		!reflect.DeepEqual(cached[1].SupportedEfforts, []string{"low", "high"}) ||
		cached[1].EffortDescriptions["high"] != "Greater reasoning depth for complex problems" {
		t.Fatalf("cachedCodexModelsIn did not preserve metadata: %+v", cached)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/codex/models" {
			fmt.Fprint(w, `{"models":[{"slug":"aihub/gpt-6.2-sol","description":"GPT-6.2 Sol · aihub via magpie","default_reasoning_level":"medium","supported_reasoning_levels":[{"effort":"low","description":"Fast responses"},{"effort":"high","description":"Deep thinking"},{"effort":"bogus"}]}]}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	models := []catalogModel{
		{ID: "gpt-6.2-sol", SupportedEfforts: []string{"medium"}},
		{ID: "aihub/gpt-6.2-sol"},
		{ID: "group/no-levels"},
	}
	enrichCatalogEfforts(srv.URL, models)
	if !reflect.DeepEqual(models[0].SupportedEfforts, []string{"medium"}) {
		t.Fatalf("existing efforts overwritten: %+v", models[0].SupportedEfforts)
	}
	if !reflect.DeepEqual(models[1].SupportedEfforts, []string{"low", "high"}) ||
		models[1].DefaultEffort != "medium" ||
		models[1].Description != "GPT-6.2 Sol · aihub via magpie" ||
		models[1].EffortDescriptions["high"] != "Deep thinking" {
		t.Fatalf("Magpie metadata not enriched/filtered: %+v", models[1])
	}
	if len(models[2].SupportedEfforts) != 0 {
		t.Fatalf("unexpected efforts for unadvertised model: %+v", models[2].SupportedEfforts)
	}
}
