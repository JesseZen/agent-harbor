package main

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
)

func TestMagpieResponsesFormatResolution(t *testing.T) {
	for _, test := range []struct {
		choice       responsesFormat
		supportsLite bool
		wantLite     bool
		wantError    bool
	}{
		{"", false, false, false},
		{"", true, true, false},
		{responsesAutomatic, true, true, false},
		{responsesStandard, true, false, false},
		{responsesLite, true, true, false},
		{responsesLite, false, false, true},
		{"unknown", true, false, true},
	} {
		d := sessionDraft{ResponsesFormat: test.choice, Model: "aihub/gpt-6.2-sol"}
		err := d.resolveResponsesFormat(test.supportsLite)
		if (d.ResponsesLiteModel != "") != test.wantLite || (err != nil) != test.wantError {
			t.Errorf("%q with Lite=%v: got Lite=%v, error=%v", test.choice, test.supportsLite, d.ResponsesLiteModel != "", err)
		}
	}
}

func TestMagpieResponsesFormatUsesDeclaredCatalogAndRequiresSavedLiteRoute(t *testing.T) {
	const model = "aihub/gpt-6.2-sol"
	var liteAvailable atomic.Bool
	liteAvailable.Store(true)
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/hello":
			fmt.Fprint(w, `{"name":"magpie","codex_responses_lite":true}`)
		case "/v1/models":
			fmt.Fprint(w, `{"data":[{"id":"aihub/gpt-6.2-sol","magpie_codex_responses_lite":true},{"id":"group"}]}`)
		case "/v1/codex/models":
			if r.URL.Query().Get("responses_format") == "lite" && liteAvailable.Load() {
				fmt.Fprint(w, `{"magpie_responses_format":"lite","models":[{"slug":"aihub/gpt-6.2-sol","use_responses_lite":true}]}`)
				return
			}
			fmt.Fprint(w, `{"models":[{"slug":"aihub/gpt-6.2-sol","use_responses_lite":false}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer gateway.Close()

	models, err := fetchCatalogWithOfficial(gateway.URL+"/v1", nil)
	if err != nil || len(models) != 2 || !models[0].SupportsResponsesLite || models[1].SupportsResponsesLite {
		t.Fatalf("unexpected catalog: %+v, %v", models, err)
	}
	dir := t.TempDir()
	for _, savedRoute := range []string{"", model} {
		file, err := magpieCodexCatalog(gateway.URL, dir, model, "", savedRoute)
		if err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(file)
		if err != nil || strings.Contains(string(data), `"use_responses_lite":true`) != (savedRoute != "") {
			t.Fatalf("wrong session catalog: %s, %v", data, err)
		}
	}
	liteAvailable.Store(false)
	_, err = magpieCodexCatalog(gateway.URL, dir, model, "", model)
	if !errors.Is(err, errMagpieResponsesLiteUnavailable) {
		t.Fatalf("saved Lite route silently changed: %v", err)
	}
}

func TestMagpieResponsesFormatPickerAtNarrowAndWideSizes(t *testing.T) {
	const model = "aihub/gpt-6.2-sol"
	for _, width := range []int{45, 80, 104} {
		m, fake := formFixture()
		m.service = &optionUIService{fakeApplicationService: fake}
		m.width, m.height = width, 16
		m.formActive, m.screen, m.formFocus = true, "new-form", formOptions
		m.draft = sessionDraft{Connection: "magpie", Instance: "managed", Model: model}
		m.draft.Profile = &profileBinding{Client: "codex"}
		m.modelsInstance = m.draft.Instance
		m.models = []catalogModel{{ID: model, SupportsResponsesLite: true}}
		press := func(keys ...string) {
			for _, key := range keys {
				next, cmd := m.Update(uiKey(key))
				m = settleApp(next, cmd).(harborModel)
			}
		}
		if !strings.Contains(m.View().Content, "Responses Lite") || width > 45 && !strings.Contains(m.View().Content, "Inherited") {
			t.Fatalf("format summary missing at width %d: %s", width, m.View().Content)
		}
		press("enter", "down", "down", "down", "down", "enter")
		if !strings.Contains(m.View().Content, "Responses Lite") {
			t.Fatalf("picker is missing Lite at width %d", width)
		}
		press("down", "enter", "esc")
		if m.draft.ResponsesFormat != "" {
			t.Fatal("cancelling Options applied the selected format")
		}
		press("enter", "down", "down", "down", "down", "enter", "down", "enter", "ctrl+s")
		if m.screen != "new-form" || m.formFocus != formOptions || m.draft.ResponsesFormat != responsesStandard {
			t.Fatal("applying Options did not preserve the format and focus")
		}
		m.models = append(m.models, catalogModel{ID: "other"})
		m.setDraftModel("other")
		if m.draft.ResponsesFormat != "" {
			t.Fatal("format choice leaked to a different route")
		}
		press("enter", "down", "down", "down", "down", "enter", "down", "down", "enter")
		if m.codexEditor.mode != "choose" || m.codexEditor.responsesFormat != responsesAutomatic || !strings.Contains(m.View().Content, "Unavailable") {
			t.Fatalf("unsupported route did not expose a disabled Lite choice: %s", m.View().Content)
		}
		press("esc", "esc")
		m.modelsInstance = "different-instance"
		if !strings.Contains(m.View().Content, "Format unverified") {
			t.Fatalf("stale catalog reported an effective format: %s", m.View().Content)
		}
	}
}
