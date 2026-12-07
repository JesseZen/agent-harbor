package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPublishedHarborNotice(t *testing.T) {
	const tag = "v0.1.0-dev.34"
	for _, tc := range []struct {
		name string
		body string
		want string
		fail bool
	}{
		{"required", `{"schema":1,"notices":{"v0.1.0-dev.34":{"level":"required","message":"Installation bug","upgrade_to":"v0.1.0-dev.35"}}}`, "Upgrade to v0.1.0-dev.35 or newer with ah update.", false},
		{"advisory", `{"schema":1,"notices":{"v0.1.0-dev.34":{"level":"advisory","message":"Report slow launches"}}}`, "Version notice", false},
		{"different release", `{"schema":1,"notices":{"v0.1.0-dev.3":{"level":"advisory","message":"Report slow launches"}}}`, "", false},
		{"empty", `{"schema":1,"notices":{}}`, "", false},
		{"invalid upgrade target", `{"schema":1,"notices":{"v0.1.0-dev.34":{"level":"required","message":"Installation bug","upgrade_to":"v0.1.0-dev.33"}}}`, "", true},
		{"invalid level", `{"schema":1,"notices":{"v0.1.0-dev.34":{"level":"blocking","message":"Installation bug"}}}`, "", true},
		{"invalid schema", `{"schema":2,"notices":{}}`, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprint(w, tc.body)
			}))
			defer server.Close()
			t.Setenv("AGENT_HARBOR_NOTICES_URL", server.URL)
			notice, err := publishedHarborNotice(context.Background(), tag)
			if (err != nil) != tc.fail {
				t.Fatalf("notice error = %v", err)
			}
			if tc.want == "" {
				if notice != nil {
					t.Fatalf("unexpected notice: %+v", notice)
				}
			} else if notice == nil || !strings.Contains(notice.details(tag), tc.want) {
				t.Fatalf("notice = %+v, want %q", notice, tc.want)
			}
		})
	}
}

func TestSessionsShowsAndDismissesReleaseNotice(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"schema":1,"notices":{"v0.1.0-dev.34":{"level":"required","message":"Installation bug","upgrade_to":"v0.1.0-dev.35"}}}`)
	}))
	defer server.Close()
	t.Setenv("AGENT_HARBOR_NOTICES_URL", server.URL)
	for _, width := range []int{60, 80} {
		m := newHarborModel(&fakeApplicationService{})
		t.Cleanup(m.cancelRefresh)
		m.width = width
		msg := checkPopupReleaseNotice(m.refreshContext, "v0.1.0-dev.34")()
		updated, _ := m.Update(msg)
		m = updated.(harborModel)
		if view := cleanUI(m.View().Content); !strings.Contains(view, "Upgrade required") {
			t.Fatalf("missing release notice at %d columns:\n%s", width, view)
		}
		m = appKey(m, "!").(harborModel)
		if !strings.Contains(cleanUI(m.View().Content), "Installation bug") {
			t.Fatal("version notice details were not shown")
		}
		m = appKey(m, "ctrl+g").(harborModel)
		if m.releaseNotice != nil || strings.Contains(cleanUI(m.View().Content), "Upgrade required") {
			t.Fatal("the version notice remained active after dismissal")
		}
	}
}
