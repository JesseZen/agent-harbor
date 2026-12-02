package main

import (
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestCLIManagerServiceContractParity(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(base, "home")
	root := filepath.Join(base, "harbor")
	bin := filepath.Join(home, ".codex", "packages", "standalone", "bin")
	systemBin := filepath.Join(home, "bin")
	customPath := filepath.Join(home, "custom", "claude")
	t.Setenv("HOME", home)
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", root)
	for _, name := range []string{"CONFIG", "DATA", "STATE", "CACHE"} {
		t.Setenv("XDG_"+name+"_HOME", filepath.Join(base, strings.ToLower(name)))
	}
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(base, "runtime"))
	t.Setenv("HERDR_SOCKET_PATH", filepath.Join(base, "unavailable.sock"))
	t.Setenv("AGENT_HARBOR_HERDR_BIN", filepath.Join(base, "unavailable-herdr"))
	buildNativeStub(t, filepath.Join(bin, "codex"), "codex-cli 1.2.0", "--remote --no-daemon", "--listen")
	const claudeScript = "#!/bin/sh\n[ \"$1\" = --version ] && printf '2.1.1 (Claude Code)\\n'\n"
	writeExecScript(t, filepath.Join(systemBin, "claude"), claudeScript)
	writeExecScript(t, customPath, claudeScript)
	t.Setenv("PATH", strings.Join([]string{bin, systemBin}, string(os.PathListSeparator)))

	var releaseHits atomic.Int32
	downloadStarted := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "codex-package_SHA256SUMS"):
			select {
			case downloadStarted <- struct{}{}:
			default:
			}
			<-r.Context().Done()
		case strings.HasSuffix(r.URL.Path, "/latest"):
			releaseHits.Add(1)
			_, _ = io.WriteString(w, `{"version":"3.0.0"}`)
		default:
			t.Errorf("unexpected release request %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	t.Setenv("AGENT_HARBOR_CODEX_RELEASE_BASE", server.URL+"/codex")
	t.Setenv("AGENT_HARBOR_CLAUDE_CDN_BASE", server.URL+"/claude")
	t.Setenv("AGENT_HARBOR_PI_RELEASE_BASE", server.URL+"/pi")
	t.Setenv("AGENT_HARBOR_NPM_REGISTRY_BASE", server.URL+"/npm")
	t.Setenv("AGENT_HARBOR_CN_NPM_REGISTRY", server.URL+"/mirror")

	real := harborService{}
	probed := real.ProbeCLIClients(t.Context())
	if len(probed) != 1+len(builtinCLIClientSpecs) || releaseHits.Load() != 0 {
		t.Fatalf("initial probe had %d clients and %d release requests", len(probed), releaseHits.Load())
	}
	codex := cliServiceStatus(t, probed, "codex")
	claude := cliServiceStatus(t, probed, "claude")
	if !codex.Installed || codex.Source != cliSourceStandalone || codex.Version != "1.2.0" ||
		codex.Capabilities == nil || *codex.Capabilities != (cliCapabilities{AppServer: true, RemoteSocket: true, NoDaemon: true}) ||
		codex.CheckedAt != nil || !claude.Installed || claude.Source != cliSourceSystem {
		t.Fatalf("unexpected initial probe: Codex %+v, Claude %+v", codex, claude)
	}
	mock := &mockCLIManagerService{Statuses: cloneCLIStatuses(probed)}
	if got := mock.ProbeCLIClients(t.Context()); !reflect.DeepEqual(got, probed) {
		t.Fatalf("mock probe = %+v, real probe = %+v", got, probed)
	}
	for i := range mock.Statuses {
		mock.Statuses[i].LatestVersion = "3.0.0"
		mock.Statuses[i].UpdateAvailable = mock.Statuses[i].Installed
	}

	t.Run("cached and forced release checks", func(t *testing.T) {
		checks := []struct {
			name  string
			force bool
			hits  int32
		}{
			{"cold cache", false, int32(len(probed))},
			{"warm cache", false, int32(len(probed))},
			{"force refresh", true, 2 * int32(len(probed))},
		}
		for _, service := range []cliManagerService{real, mock} {
			var previous []cliStatus
			for i, check := range checks {
				got, err := service.CheckCLIUpdates(t.Context(), check.force)
				if err != nil || len(got) != len(probed) {
					t.Fatalf("%T %s = %+v, %v", service, check.name, got, err)
				}
				for j, st := range got {
					if st.ID != probed[j].ID || st.CheckedAt == nil || st.LatestVersion != "3.0.0" ||
						st.UpdateAvailable != probed[j].Installed || st.CheckError != "" {
						t.Fatalf("%T %s returned unexpected status %+v", service, check.name, st)
					}
					if i > 0 {
						old := *previous[j].CheckedAt
						if (check.force && !st.CheckedAt.After(old)) || (!check.force && !st.CheckedAt.Equal(old)) {
							t.Fatalf("%T %s timestamp = %v, previous %v", service, check.name, st.CheckedAt, old)
						}
					}
				}
				if _, isReal := service.(harborService); isReal && releaseHits.Load() != check.hits {
					t.Fatalf("%s made %d total release requests, want %d", check.name, releaseHits.Load(), check.hits)
				}
				if captured := service.ProbeCLIClients(t.Context()); !reflect.DeepEqual(captured, got) {
					t.Fatalf("%T %s was not visible to probe", service, check.name)
				}
				previous = got
			}
		}
		if mock.CheckCalls != 3 || mock.ForceChecks != 1 || releaseHits.Load() != checks[2].hits {
			t.Fatalf("checks = %d, forced = %d, release hits = %d", mock.CheckCalls, mock.ForceChecks, releaseHits.Load())
		}
	})

	t.Run("reviewed plans", func(t *testing.T) {
		custom, managed := codex, codex
		custom.Source, custom.CustomPath = cliSourceCustom, customPath
		managed.Source = cliSourceManaged
		codex.LatestVersion, custom.LatestVersion, managed.LatestVersion = "3.0.0", "3.0.0", "3.0.0"
		mirrorCommand := []string{"npm", "install", "--global", "@openai/codex@latest"}
		mirrorEnv := []string{"npm_config_registry=" + server.URL + "/mirror"}
		for _, tc := range []struct {
			name, source, method, warning   string
			status                          cliStatus
			preferManaged                   bool
			command, env                    []string
			switchToManaged, switchToSystem bool
		}{
			{name: "default official", status: codex, method: "command", command: []string{"codex", "update"}, switchToManaged: true},
			{name: "prefer managed", status: codex, source: cliInstallSourceOfficial, method: "managed", preferManaged: true, switchToSystem: true},
			{name: "China mirror", status: codex, source: cliInstallSourceCNMirror, method: "command", command: mirrorCommand, env: mirrorEnv, switchToManaged: true},
			{name: "replace custom path with managed", status: custom, method: "managed", warning: "replace the active custom path"},
			{name: "clear custom path with mirror", status: custom, source: cliInstallSourceCNMirror, method: "command", command: mirrorCommand, env: mirrorEnv, warning: "clear the active custom path", switchToManaged: true},
			{name: "switch managed to mirror", status: managed, source: cliInstallSourceCNMirror, method: "command", command: mirrorCommand, env: mirrorEnv, warning: "from Harbor-managed to the global npm installation", switchToManaged: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				reviewed, err := real.BuildCLIUpdatePlan(tc.status, tc.preferManaged, tc.source)
				source := firstNonEmpty(tc.source, cliInstallSourceOfficial)
				if err != nil || reviewed.Method != tc.method || reviewed.InstallSource != source ||
					reviewed.ClientID != tc.status.ID || reviewed.Source != tc.status.Source ||
					reviewed.ExpectedCustomPath != tc.status.CustomPath || reviewed.TargetVersion != "3.0.0" ||
					reviewed.DisplayCommand == "" || reviewed.Note == "" || !reviewed.CanToggleSource ||
					reviewed.CanSwitchToManaged != tc.switchToManaged || reviewed.CanSwitchToSystem != tc.switchToSystem ||
					!slices.Equal(reviewed.Command, tc.command) || !slices.Equal(reviewed.Env, tc.env) ||
					(tc.warning == "" && reviewed.Warning != "") || !strings.Contains(reviewed.Warning, tc.warning) {
					t.Fatalf("unexpected reviewed plan %+v, %v", reviewed, err)
				}
				if got, err := mock.BuildCLIUpdatePlan(tc.status, tc.preferManaged, tc.source); err != nil || !reflect.DeepEqual(got, reviewed) {
					t.Fatalf("mock plan = %+v, %v, real plan = %+v", got, err, reviewed)
				}
			})
		}
	})

	t.Run("custom path override and clear", func(t *testing.T) {
		for _, service := range []cliManagerService{real, mock} {
			before := cliServiceStatus(t, service.ProbeCLIClients(t.Context()), "claude")
			if _, err := service.SetCLICustomPath(t.Context(), "claude", "relative/claude"); err == nil || !strings.Contains(err.Error(), "absolute path") {
				t.Fatalf("%T accepted a relative path: %v", service, err)
			}
			for _, id := range []string{"../unknown", "unknown"} {
				if _, err := service.SetCLICustomPath(t.Context(), id, customPath); err == nil || !strings.Contains(err.Error(), "invalid CLI client name") {
					t.Fatalf("%T set path for unknown client %q = %v", service, id, err)
				}
			}
			if _, err := service.ClearCLICustomPath(t.Context(), "unknown"); err == nil || !strings.Contains(err.Error(), "unknown CLI client") {
				t.Fatalf("%T clear unknown client = %v", service, err)
			}
			for _, clear := range []func() (cliStatus, error){
				func() (cliStatus, error) { return service.SetCLICustomPath(t.Context(), "claude-code", " \t ") },
				func() (cliStatus, error) { return service.ClearCLICustomPath(t.Context(), "claude") },
			} {
				custom, err := service.SetCLICustomPath(t.Context(), "claude-code", "  ~/custom/claude  ")
				if err != nil || custom.ID != "claude" || custom.Source != cliSourceCustom || custom.SourceDetail != "Custom path" ||
					custom.CustomPath != customPath || custom.Path != customPath || custom.ResolvedPath != customPath ||
					!custom.Installed || custom.Compatibility != cliCompatCompatible {
					t.Fatalf("%T custom path = %+v, %v", service, custom, err)
				}
				if persisted := cliServiceStatus(t, service.ProbeCLIClients(t.Context()), "claude"); !reflect.DeepEqual(persisted, custom) {
					t.Fatalf("%T custom override was not visible to probe: %+v", service, persisted)
				}
				restored, err := clear()
				if err != nil || !reflect.DeepEqual(restored, before) {
					t.Fatalf("%T restored path = %+v, %v, original = %+v", service, restored, err, before)
				}
				if persisted := cliServiceStatus(t, service.ProbeCLIClients(t.Context()), "claude"); !reflect.DeepEqual(persisted, before) {
					t.Fatalf("%T cleared override was not visible to probe: %+v", service, persisted)
				}
			}
		}
		if !slices.Equal(mock.ClearCalls, []string{"unknown", "claude-code", "claude"}) {
			t.Fatalf("empty path did not delegate to clear: %+v", mock.ClearCalls)
		}
	})

	t.Run("background job lifecycle", func(t *testing.T) {
		for _, service := range []cliManagerService{real, mock} {
			if _, err := service.CancelCLIJob("codex", ""); err == nil || !strings.Contains(err.Error(), "no update job") {
				t.Fatalf("%T missing cancellation = %v", service, err)
			}
			status := cliServiceStatus(t, service.ProbeCLIClients(t.Context()), "codex")
			plan, err := service.BuildCLIUpdatePlan(status, true, cliInstallSourceOfficial)
			if err != nil {
				t.Fatal(err)
			}
			invalid := plan
			invalid.Command = []string{"unexpected-command"}
			if job, err := service.StartCLIUpdate(t.Context(), invalid); err == nil || !strings.Contains(err.Error(), "review update again") || job.JobID != "" {
				t.Fatalf("%T accepted mismatched plan: %+v, %v", service, job, err)
			}
			job, err := service.StartCLIUpdate(t.Context(), plan)
			if err != nil || job.JobID == "" || job.ClientID != "codex" || job.Status != cliJobStatusRunning ||
				job.Method != plan.Method || job.TargetVersion != plan.TargetVersion {
				t.Fatalf("%T start = %+v, %v", service, job, err)
			}
			if _, isReal := service.(harborService); isReal {
				t.Cleanup(func() {
					_, _ = service.CancelCLIJob(job.ClientID, job.JobID)
					waitForCLIServiceRunnerExit(t, job)
				})
				select {
				case <-downloadStarted:
				case <-time.After(5 * time.Second):
					t.Fatalf("managed runner missed its fixture endpoint: %+v", service.ListCLIJobs())
				}
			}
			running := service.ListCLIJobs()
			if listed := running["codex"]; listed.JobID != job.JobID || listed.Status != cliJobStatusRunning {
				t.Fatalf("%T did not list active job: %+v", service, running)
			}
			if progress := summarizeCLIJobProgress(running["codex"]); progress.Role != "brand" || progress.Fraction < 0 || progress.Fraction >= 1 {
				t.Fatalf("%T running progress = %+v", service, progress)
			}
			if overlap, err := service.StartCLIUpdate(t.Context(), plan); err == nil || !strings.Contains(err.Error(), "already running") ||
				overlap.JobID != job.JobID || overlap.Status != cliJobStatusRunning {
				t.Fatalf("%T overlap = %+v, %v", service, overlap, err)
			}
			if _, err := service.CancelCLIJob("codex", "old-job"); err == nil || !strings.Contains(err.Error(), "superseded") ||
				service.ListCLIJobs()["codex"].Status != cliJobStatusRunning {
				t.Fatalf("%T stale cancellation = %v", service, err)
			}
			cancelled, err := service.CancelCLIJob("codex", job.JobID)
			if err != nil || cancelled.JobID != job.JobID || cancelled.Status != cliJobStatusCancelled ||
				cancelled.Stage != "cancelled" || cancelled.FinishedAt == nil || cancelled.FinishedAt.IsZero() {
				t.Fatalf("%T cancel = %+v, %v", service, cancelled, err)
			}
			polled := service.ListCLIJobs()
			want := cliJobsPollDiff{Reprobe: true, Notice: "Cancelled update for Codex"}
			if diff := reconcileCLIJobsPoll(running, polled); diff != want {
				t.Fatalf("%T poll diff = %+v, want %+v", service, diff, want)
			}
			if progress := summarizeCLIJobProgress(polled["codex"]); progress.Role != "warn" || progress.Fraction < 0 || progress.Fraction >= 1 {
				t.Fatalf("%T cancelled progress = %+v", service, progress)
			}
			if repeat, err := service.CancelCLIJob("codex", job.JobID); err != nil || repeat.JobID != job.JobID || repeat.Status != cliJobStatusCancelled {
				t.Fatalf("%T idempotent repeat cancellation = %+v, %v", service, repeat, err)
			}
			if err := service.FocusCLIJob("claude", ""); err == nil || !strings.Contains(err.Error(), "no background update tab") {
				t.Fatalf("%T focus without job/tab = %v", service, err)
			}
		}
	})
}

func cliServiceStatus(t *testing.T, statuses []cliStatus, clientID string) cliStatus {
	t.Helper()
	index := slices.IndexFunc(statuses, func(status cliStatus) bool { return status.ID == clientID })
	if index < 0 {
		t.Fatalf("%s missing from probe: %+v", clientID, statuses)
	}
	return statuses[index]
}

func waitForCLIServiceRunnerExit(t *testing.T, job cliUpdateJob) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		localCLIJobsMu.Lock()
		active := localCLIJobs[job.ClientID].jobID == job.JobID
		localCLIJobsMu.Unlock()
		if !active {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Errorf("fixture runner %s did not exit", job.JobID)
}

func TestSummarizeCLIJobProgress(t *testing.T) {
	const mb = 1024 * 1024
	for _, tc := range []struct {
		name string
		job  cliUpdateJob
		want cliJobProgress
	}{
		{"managed download", cliUpdateJob{Method: "managed", Status: cliJobStatusRunning, Stage: cliStageDownloading, Percent: 25, Downloaded: mb, TotalBytes: 4 * mb, SpeedBPS: mb}, cliJobProgress{Fraction: .25, Role: "brand", Meta: "1.0 / 4.0 MB · 1.0 MB/s"}},
		{"bytes without percent", cliUpdateJob{Method: "managed", Status: cliJobStatusRunning, Downloaded: mb, TotalBytes: 4 * mb}, cliJobProgress{Fraction: .25, Role: "brand", Meta: "1.0 / 4.0 MB"}},
		{"bytes exceed total", cliUpdateJob{Method: "managed", Status: cliJobStatusRunning, Downloaded: math.MaxInt64, TotalBytes: mb}, cliJobProgress{Fraction: 1, Role: "brand", Meta: "1.0 / 1.0 MB"}},
		{"negative bytes", cliUpdateJob{Method: "managed", Status: cliJobStatusRunning, Downloaded: -mb, TotalBytes: mb}, cliJobProgress{Role: "brand", Meta: "0.0 / 1.0 MB"}},
		{"negative percent falls back to stage", cliUpdateJob{Method: "managed", Status: cliJobStatusRunning, Stage: cliStageVerifying, Percent: -7}, cliJobProgress{Fraction: .25, Role: "brand", Meta: "1/4", StageIndex: 1}},
		{"failed managed stage", cliUpdateJob{Method: "managed", Status: cliJobStatusFailed, Stage: cliStageExtracting}, cliJobProgress{Fraction: .5, Role: "bad", Meta: "2/4", StageIndex: 2}},
		{"managed activation", cliUpdateJob{Method: "managed", Status: cliJobStatusRunning, Stage: cliStageActivating}, cliJobProgress{Fraction: .75, Role: "brand", Meta: "3/4", StageIndex: 3}},
		{"managed success", cliUpdateJob{Method: "managed", Status: cliJobStatusSucceeded}, cliJobProgress{Fraction: 1, Role: "ok", Meta: "4/4", StageIndex: 4}},
		{"managed cancellation suppresses speed", cliUpdateJob{Method: "managed", Status: cliJobStatusCancelled, Downloaded: mb, TotalBytes: 4 * mb, SpeedBPS: mb}, cliJobProgress{Fraction: .25, Role: "warn", Meta: "1.0 / 4.0 MB"}},
		{"indeterminate command", cliUpdateJob{Method: "command", Status: cliJobStatusRunning, Stage: cliStageStarting, Percent: -20}, cliJobProgress{Role: "brand", Meta: cliStageStarting}},
		{"command percent", cliUpdateJob{Method: "command", Status: cliJobStatusRunning, Percent: 63}, cliJobProgress{Fraction: .63, Role: "brand"}},
		{"command percent exceeds total", cliUpdateJob{Method: "command", Status: cliJobStatusRunning, Percent: math.MaxInt}, cliJobProgress{Fraction: 1, Role: "brand"}},
		{"command success", cliUpdateJob{Method: "command", Status: cliJobStatusSucceeded, Percent: 25}, cliJobProgress{Fraction: 1, Role: "ok", StageIndex: 4}},
		{"command failure", cliUpdateJob{Method: "command", Status: cliJobStatusFailed, Percent: 63}, cliJobProgress{Fraction: .63, Role: "bad"}},
		{"command cancellation", cliUpdateJob{Method: "command", Status: cliJobStatusCancelled, Percent: 63}, cliJobProgress{Fraction: .63, Role: "warn"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := summarizeCLIJobProgress(tc.job)
			if got != tc.want || math.IsNaN(got.Fraction) || got.Fraction < 0 || got.Fraction > 1 {
				t.Fatalf("progress = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestReconcileCLIJobsPoll(t *testing.T) {
	job := func(id, status string) cliUpdateJob {
		return cliUpdateJob{ClientID: "codex", ClientName: "Codex", JobID: id, Status: status}
	}
	running := job("first", cliJobStatusRunning)
	success := job("first", cliJobStatusSucceeded)
	completed := success
	completed.Message = "Installed Codex 3.0.0"
	failed := job("first", cliJobStatusFailed)
	failed.Error = "checksum mismatch"
	cancelled := job("first", cliJobStatusCancelled)
	for _, tc := range []struct {
		name      string
		old, next cliUpdateJob
		want      cliJobsPollDiff
	}{
		{"still running", running, running, cliJobsPollDiff{}},
		{"success notice", running, completed, cliJobsPollDiff{Reprobe: true, Notice: completed.Message}},
		{"fallback success notice", running, success, cliJobsPollDiff{Reprobe: true, Notice: "Updated Codex"}},
		{"failure", running, failed, cliJobsPollDiff{Reprobe: true, Notice: "Codex update failed: checksum mismatch", NoticeIsErr: true}},
		{"cancelled", running, cancelled, cliJobsPollDiff{Reprobe: true, Notice: "Cancelled update for Codex"}},
		{"already terminal", failed, failed, cliJobsPollDiff{}},
		{"first poll already terminal", cliUpdateJob{}, failed, cliJobsPollDiff{}},
		{"disappeared", running, cliUpdateJob{}, cliJobsPollDiff{}},
		{"superseded", running, job("second", cliJobStatusFailed), cliJobsPollDiff{}},
		{"unknown status", running, job("first", "unknown"), cliJobsPollDiff{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prev, next := make(map[string]cliUpdateJob), make(map[string]cliUpdateJob)
			if tc.old.JobID != "" {
				prev["codex"] = tc.old
			}
			if tc.next.JobID != "" {
				next["codex"] = tc.next
			}
			if got := reconcileCLIJobsPoll(prev, next); got != tc.want {
				t.Fatalf("poll diff = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestNeedsCachedCLIUpdateCheckAndOutcomeSummary(t *testing.T) {
	now := time.Now().UTC()
	fresh, boundary := now.Add(-time.Minute), now.Add(-cliUpdateCacheTTL)
	for _, tc := range []struct {
		name     string
		statuses []cliStatus
		want     bool
	}{
		{"empty", nil, false},
		{"fresh", []cliStatus{{CheckedAt: &fresh}}, false},
		{"missing check", []cliStatus{{CheckedAt: &fresh}, {}}, true},
		{"TTL boundary", []cliStatus{{CheckedAt: &boundary}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := needsCachedCLIUpdateCheck(tc.statuses, now); got != tc.want {
				t.Fatalf("needs cached update check = %t, want %t", got, tc.want)
			}
		})
	}
	for _, tc := range []struct {
		name     string
		statuses []cliStatus
		notice   string
		isErr    bool
	}{
		{"up to date", []cliStatus{{Installed: true}}, "All installed CLI clients are up to date", false},
		{"updates", []cliStatus{{UpdateAvailable: true}}, "Update check complete", false},
		{"partial failure", []cliStatus{{UpdateAvailable: true}, {CheckError: "offline"}}, "Update check complete (some clients failed to check)", false},
		{"failure", []cliStatus{{CheckError: "offline"}}, "Update check failed for one or more clients", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, isErr := summarizeCLICheckOutcome(tc.statuses); got != tc.notice || isErr != tc.isErr {
				t.Fatalf("check outcome = %q, %t, want %q, %t", got, isErr, tc.notice, tc.isErr)
			}
		})
	}
}

func TestMockCLIManagerServiceDeepCloneIsolation(t *testing.T) {
	ctx := t.Context()
	now := time.Now().UTC()
	checkedAt, finishedAt := now, now
	status := cliStatus{
		ID: "codex", Name: "Codex", Installed: true, Source: cliSourceStandalone,
		Path: "/system/codex", ResolvedPath: "/system/codex",
		Capabilities: &cliCapabilities{AppServer: true}, CheckedAt: &checkedAt,
	}
	template := cliUpdateJob{Stage: cliStageRunning, LogTail: []string{"fixture output"}, FinishedAt: &finishedAt}
	mock := &mockCLIManagerService{Statuses: []cliStatus{status}, Checked: []cliStatus{status}, JobTemplate: &template}
	mutateStatus := func(st cliStatus) {
		st.Capabilities.AppServer = false
		*st.CheckedAt = time.Time{}
	}
	assertStatus := func(st cliStatus) {
		t.Helper()
		if st.Capabilities == nil || !st.Capabilities.AppServer || st.CheckedAt == nil || !st.CheckedAt.Equal(now) {
			t.Fatalf("status exposed shared fields: %+v", st)
		}
	}

	probed := mock.ProbeCLIClients(ctx)
	mutateStatus(probed[0])
	probed[0].ID = "changed"
	checked, err := mock.CheckCLIUpdates(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	mutateStatus(checked[0])
	mock.SetPathResult = &status
	set, err := mock.SetCLICustomPath(ctx, "codex", "/custom/codex")
	if err != nil {
		t.Fatal(err)
	}
	mutateStatus(set)
	cleared, err := mock.ClearCLICustomPath(ctx, "codex")
	if err != nil {
		t.Fatal(err)
	}
	mutateStatus(cleared)
	assertStatus(status)
	assertStatus(mock.Checked[0])
	assertStatus(mock.Statuses[0])
	if mock.Statuses[0].ID != "codex" {
		t.Fatal("probe exposed the status slice")
	}
	mock.SetPathResult = nil
	mock.Checked = nil
	set, err = mock.SetCLICustomPath(ctx, "codex", "/custom/codex")
	if err != nil {
		t.Fatal(err)
	}
	mutateStatus(set)
	cleared, err = mock.ClearCLICustomPath(ctx, "codex")
	if err != nil {
		t.Fatal(err)
	}
	mutateStatus(cleared)
	assertStatus(mock.Statuses[0])

	plan, err := mock.BuildCLIUpdatePlan(status, false, cliInstallSourceCNMirror)
	if err != nil {
		t.Fatal(err)
	}
	wantCommand, wantEnv := slices.Clone(plan.Command), slices.Clone(plan.Env)
	hookErr := errors.New("start fixture blocked")
	mock.BeforeStart = func(context.Context, cliUpdatePlan) error { return hookErr }
	if _, err := mock.StartCLIUpdate(ctx, plan); !errors.Is(err, hookErr) || len(mock.ListCLIJobs()) != 0 {
		t.Fatalf("failed hook reserved a job: %v", err)
	}
	mock.BeforeStart = func(_ context.Context, reviewed cliUpdatePlan) error {
		if len(mock.ListCLIJobs()) != 0 {
			t.Fatal("job was reserved before the start hook completed")
		}
		reviewed.Command[0] = "hook mutation"
		reviewed.Env[0] = "hook mutation"
		return nil
	}
	started, err := mock.StartCLIUpdate(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	mock.BeforeStart = nil
	overlap, err := mock.StartCLIUpdate(ctx, plan)
	if err == nil || overlap.JobID != started.JobID {
		t.Fatalf("overlap = %+v, %v", overlap, err)
	}
	mutateJob := func(job cliUpdateJob) {
		job.Command[0] = "changed"
		job.Env[0] = "changed"
		job.LogTail[0] = "changed"
		*job.FinishedAt = time.Time{}
	}
	assertJob := func(job cliUpdateJob) {
		t.Helper()
		if !slices.Equal(job.Command, wantCommand) || !slices.Equal(job.Env, wantEnv) ||
			len(job.LogTail) == 0 || job.LogTail[0] != "fixture output" || job.FinishedAt == nil || job.FinishedAt.IsZero() {
			t.Fatalf("job exposed shared fields: %+v", job)
		}
	}
	mutateJob(started)
	mutateJob(overlap)
	if !slices.Equal(plan.Command, wantCommand) || !slices.Equal(plan.Env, wantEnv) {
		t.Fatalf("start mutated caller's plan: %+v", plan)
	}
	plan.Command[0], plan.Env[0] = "caller mutation", "caller mutation"
	template.LogTail[0], *template.FinishedAt = "template mutation", time.Time{}
	listed := mock.ListCLIJobs()
	assertJob(listed["codex"])
	mutateJob(listed["codex"])
	delete(listed, "codex")
	cancelled, err := mock.CancelCLIJob("codex", "")
	if err != nil {
		t.Fatal(err)
	}
	assertJob(cancelled)
	mutateJob(cancelled)
	assertJob(mock.ListCLIJobs()["codex"])

	// Repeated CancelCLIJob on an already-cancelled job is idempotent (matches real cancelCLIUpdateJob).
	cancelledAgain, err := mock.CancelCLIJob("codex", cancelled.JobID)
	if err != nil || cancelledAgain.Status != cliJobStatusCancelled {
		t.Fatalf("expected idempotent repeat CancelCLIJob, got %+v, %v", cancelledAgain, err)
	}

	// FocusCLIJob rejects missing TabID and superseded jobIDs (matching focusCLIUpdateJob).
	if err := mock.FocusCLIJob("unknown-cli", ""); err == nil {
		t.Fatal("expected FocusCLIJob error when no job/tab exists")
	}
	withTab := cancelled
	withTab.TabID = "w1:t9"
	mock.Jobs["codex"] = withTab
	if err := mock.FocusCLIJob("codex", "stale-job-id"); err == nil {
		t.Fatal("expected FocusCLIJob error on superseded job ID")
	}
	if err := mock.FocusCLIJob("codex", withTab.JobID); err != nil {
		t.Fatalf("expected FocusCLIJob success for matching job with TabID, got %v", err)
	}
}
