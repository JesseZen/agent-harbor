package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAPIOnlyCatalogAndResume(t *testing.T) {
	visibilityTestRoot(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/hello" {
			w.Write([]byte(`{"name":"magpie","codex_caller_only":true}`))
			return
		}
		w.Write([]byte(`{"data":[{"id":"relay/api","display_name":"API"}]}`))
	}))
	defer server.Close()
	models, err := fetchCatalogWithOfficial(server.URL, nil)
	if err != nil || len(models) != 1 || models[0].ID != "relay/api" {
		t.Fatal(models, err)
	}
	s := session{CLI: "codex", Mode: "magpie", CodexConnection: "api", MagpieURL: server.URL, MagpieModel: "relay/api"}
	start := strings.Join(apiOnlyCodexArgs(s, newConversation), " ")
	resume := strings.Join(apiOnlyCodexArgs(s, resumeConversation), " ")
	if !strings.Contains(start, `requires_openai_auth=false`) ||
		!strings.Contains(start, `model_provider="agent_harbor_magpie"`) ||
		!strings.Contains(start, `model="relay/api"`) ||
		!strings.Contains(resume, `requires_openai_auth=false`) ||
		!strings.Contains(resume, `model_provider="agent_harbor_magpie"`) ||
		strings.Contains(resume, `model=`) ||
		strings.Contains(resume, `model_reasoning_effort=`) {
		t.Fatal(start, resume)
	}
	if joinedCodex(s) {
		t.Fatal("API connection became joined")
	}
}
