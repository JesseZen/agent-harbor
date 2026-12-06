package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// Enables only controlled child tools on top of the real resolver and lock.
// This does not establish #19 native-client runtime readiness.
type controlledAccountService struct{ harborService }

func (h controlledAccountService) WithProfileClient(ctx context.Context, req profileClientRequest, op profileClientOperation, fn func(profileClientScope) error) error {
	return h.harborService.WithProfileClient(ctx, req, profileInspect, func(scope profileClientScope) error {
		scope.Environment.Executable = true
		return fn(scope)
	})
}
func (h controlledAccountService) ProfileCodexAccounts(ctx context.Context, req codexAccountRequest, in io.Reader, out, errout io.Writer) (profileAccountResult, error) {
	return profileCodexAccounts(ctx, h, req, in, out, errout)
}

func codexFixtureJWT(claims any) string {
	data, _ := json.Marshal(claims)
	return "e30." + base64.RawURLEncoding.EncodeToString(data) + ".fixture"
}

func codexFixtureCredential(user, account, token string, expires int64) []byte {
	id := codexFixtureJWT(map[string]any{
		"email": user + "@example.test",
		"https://api.openai.com/auth": map[string]string{
			"chatgpt_user_id": user, "chatgpt_account_id": account, "chatgpt_plan_type": "business",
		},
	})
	access := codexFixtureJWT(map[string]any{"exp": expires, "jti": token})
	return fmt.Appendf(nil, `{"auth_mode":"chatgpt","tokens":{"id_token":%q,"access_token":%q,"refresh_token":%q,"account_id":%q},"future_auth_field":{"retain":true}}`, id, access, token, account)
}

func writeAccountFixture(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func seedCodexAccountRegistry(t *testing.T, home, active string, credentials ...[]byte) codexAccountRegistry {
	t.Helper()
	reg, err := readCodexAccountRegistry(home)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, "seed-auth.json")
	defer os.Remove(path)
	for _, data := range credentials {
		writeAccountFixture(t, path, data)
		auth, err := readCodexAuthFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := reg.sync(home, auth); err != nil {
			t.Fatal(err)
		}
	}
	reg.setActive(active)
	if err := reg.save(home); err != nil {
		t.Fatal(err)
	}
	return reg
}

func TestProfileAccountsScopeAndSignedOut(t *testing.T) {
	h, root := profileFixture(t)
	bin := filepath.Join(root, "tools")
	if err := os.Mkdir(bin, 0700); err != nil {
		t.Fatal(err)
	}
	if err := writeNativeClientFixture(filepath.Join(bin, "codex"), []byte(`#!/bin/sh
while [ "$1" = -c ]; do shift 2; done
printf '%s\n' "$*" >> "$HOME/codex-invocations"
case "$*" in
  "login status")
    if [ -e "$CODEX_HOME/status-fails-after-clear" ]; then echo 'Unavailable'; exit 1; fi
    if [ -e "$CODEX_HOME/auth.json" ]; then echo 'Logged in using ChatGPT'; exit 0; fi
    echo 'Not logged in'; exit 1;;
  login)
    [ -f "$HOME/fixture-login.json" ] || exit 1
    cp "$HOME/fixture-login.json" "$CODEX_HOME/auth.json";;
  *) exit 88;;
esac
`), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	existing := filepath.Join(root, "existing")
	if err := os.Mkdir(existing, 0700); err != nil {
		t.Fatal(err)
	}
	a, err := h.CreateProfile(profileCreateRequest{Name: "A", Kind: profileExisting, ExistingHome: existing, ExistingSQLite: existing})
	if err != nil {
		t.Fatal(err)
	}
	b := mustProfile(t, h, "B")
	aHome, bHome := a.Clients[0].Home, b.Clients[0].Home
	aPath, bPath := filepath.Join(aHome, "auth.json"), filepath.Join(bHome, "auth.json")
	config, log := filepath.Join(aHome, "config.toml"), filepath.Join(os.Getenv("HOME"), "codex-invocations")
	key, sibling := "synthetic::account", "synthetic::backup"
	credential := codexFixtureCredential("synthetic", "account", "fixture-a", 4102444800)
	expired := codexFixtureCredential("synthetic", "backup", "fixture-b", 1)
	seedCodexAccountRegistry(t, aHome, key, credential, expired)
	writeAccountFixture(t, aPath, expired)
	writeAccountFixture(t, bPath, credential)
	action := func(name, selected string) (profileAccountResult, error) {
		return h.ProfileCodexAccounts(t.Context(), codexAccountRequest{Profile: bindingFor(a), Action: name, Selected: selected}, nil, io.Discard, io.Discard)
	}
	for _, backend := range []string{`""`, `"keyring"`, `"auto"`, `"ephemeral"`, `"future"`, "42", "["} {
		writeAccountFixture(t, config, []byte("cli_auth_credentials_store = "+backend))
		for _, op := range []string{"inspect", "remove", "signed-out", "switch"} {
			if _, err := action(op, key); err == nil || !strings.Contains(err.Error(), config) {
				t.Fatalf("%s accepted backend %s: %v", op, backend, err)
			}
		}
		if _, err := os.Lstat(filepath.Join(aHome, "auth.lock")); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("invalid backend reached the credential lock", err)
		}
	}
	isolatedConfig := filepath.Join(bHome, "config.toml")
	writeAccountFixture(t, isolatedConfig, []byte(`cli_auth_credentials_store = "keyring"`))
	if _, err := h.ProfileCodexAccounts(t.Context(), codexAccountRequest{Profile: bindingFor(b), Action: "inspect"}, nil, nil, nil); err == nil ||
		!strings.Contains(err.Error(), isolatedConfig) || !strings.Contains(err.Error(), "keyring") {
		t.Fatalf("isolated backend error did not identify its source: %v", err)
	}
	if err := os.Remove(isolatedConfig); err != nil {
		t.Fatal(err)
	}
	writeAccountFixture(t, config, []byte(`model = "gpt-5.5"`))
	before, err := readCodexAuthFile(aPath)
	if err != nil {
		t.Fatal(err)
	}
	if r, err := action("inspect", ""); err != nil || r.State != "expired" || r.Selected != sibling {
		t.Fatalf("offline inspect: %+v %v", r, err)
	}
	if _, err := action("remove", sibling); err == nil || !strings.Contains(err.Error(), "log out locally or switch") {
		t.Fatalf("active remove: %v", err)
	}
	backups := filepath.Join(aHome, "accounts", "backups")
	if err := os.Mkdir(backups, 0700); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{"auth.json.bak.a": credential, "auth.json.bak.b": expired, "another.json": credential} {
		writeAccountFixture(t, filepath.Join(backups, name), data)
	}
	result, err := action("remove", key)
	if err != nil || result.Selected != sibling || result.Removal == nil || *result.Removal.InRegistry ||
		*result.Removal.SnapshotPresent || !result.Removal.RegistryActiveVerified || *result.Removal.NewActive != sibling {
		t.Fatalf("offline remove: %+v %v", result, err)
	}
	if err := before.verify(aPath); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(log); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("inspect/remove invoked Codex", err)
	}
	if _, err := os.Lstat(filepath.Join(backups, "auth.json.bak.a")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("target backup retained", err)
	}
	for _, name := range []string{"auth.json.bak.b", "another.json"} {
		if _, err := os.Lstat(filepath.Join(backups, name)); err != nil {
			t.Fatal("unrelated backup removed", err)
		}
	}
	if _, err := action("signed-out", key); err == nil || !strings.Contains(err.Error(), "login changed") {
		t.Fatal("stale workspace confirmation accepted", err)
	}
	for _, invalid := range [][]byte{[]byte("not-json"), bytes.ReplaceAll(expired, []byte(`"account_id":"backup"`), []byte(`"account_id":"account"`))} {
		writeAccountFixture(t, aPath, invalid)
		if _, err := action("signed-out", sibling); err == nil {
			t.Fatal("invalid auth.json accepted")
		}
		if data, err := os.ReadFile(aPath); err != nil || !bytes.Equal(data, invalid) {
			t.Fatal("invalid auth.json changed", err)
		}
	}
	if err := os.Remove(aPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(bPath, aPath); err != nil {
		t.Fatal(err)
	}
	if _, err := action("signed-out", sibling); err == nil {
		t.Fatal("symlink auth.json accepted")
	}
	if err := os.Remove(aPath); err != nil {
		t.Fatal(err)
	}
	writeAccountFixture(t, aPath, expired)
	marker := filepath.Join(aHome, "status-fails-after-clear")
	writeAccountFixture(t, marker, nil)
	if r, err := action("signed-out", sibling); err == nil || r.State != "unconfirmed" || !strings.Contains(err.Error(), "could not verify local sign-out") {
		t.Fatalf("unconfirmed readback: %+v %v", r, err)
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	writeAccountFixture(t, aPath, expired)
	if r, err := action("signed-out", sibling); err != nil || r.State != "signed-out" || r.Selected != "" ||
		len(r.Accounts) != 1 || r.Accounts[0].Active {
		t.Fatalf("local sign-out: %+v %v", r, err)
	}
	if data, err := os.ReadFile(log); err != nil || string(data) != "login status\nlogin status\n" {
		t.Fatalf("unexpected official commands: %q %v", data, err)
	}

	// A signed-out Profile can retain an obsolete registry pointer from an older writer.
	seedCodexAccountRegistry(t, aHome, sibling)
	snapshot := codexSnapshotPath(aHome, sibling)
	if err := os.Remove(snapshot); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(snapshot, 0700); err != nil {
		t.Fatal(err)
	}
	writeAccountFixture(t, filepath.Join(snapshot, "untouched"), nil)
	r, err := action("remove", sibling)
	if err == nil || !strings.Contains(err.Error(), "unlink") || r.Removal == nil || r.Removal.ErrorCode != "state_uncertain" ||
		*r.Removal.InRegistry || !*r.Removal.SnapshotPresent || !r.Removal.RegistryActiveVerified ||
		r.Removal.NewActive != nil || r.State != "signed-out" || len(r.Accounts) != 0 {
		t.Fatalf("partial remove: %+v %v", r, err)
	}
	if _, err := os.Stat(filepath.Join(snapshot, "untouched")); err != nil {
		t.Fatal("remove recursed into a snapshot directory", err)
	}
	reg, err := readCodexAccountRegistry(aHome)
	if err != nil || reg.Active != nil || reg.Previous != nil || reg.ActivatedAt != nil {
		t.Fatal("stale registry markers", reg, err)
	}
	if err := os.Remove(filepath.Join(snapshot, "untouched")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(snapshot); err != nil {
		t.Fatal(err)
	}
	writeAccountFixture(t, snapshot, expired)
	if r, err := action("remove", sibling); err != nil || *r.Removal.SnapshotPresent {
		t.Fatalf("retry exact orphan: %+v %v", r, err)
	}
	if data, err := os.ReadFile(bPath); err != nil || !bytes.Equal(data, credential) {
		t.Fatal("another Profile changed", err)
	}

	if r, err := action("login", ""); err == nil || r.login != nil {
		t.Fatal("failed login claimed success", err)
	}
	writeAccountFixture(t, filepath.Join(os.Getenv("HOME"), "fixture-login.json"), credential)
	staged, err := action("login", "")
	if err != nil || staged.login == nil || staged.login.key != key {
		t.Fatal("authorization did not return a staged login", err)
	}
	defer staged.login.close()
	if _, err := os.Stat(aPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("authorization changed the Profile login", err)
	}
	for _, check := range []struct {
		profile profileBinding
		want    error
	}{{bindingFor(b), ErrProfileIdentity}, {bindingFor(a), nil}} {
		result, err := h.ProfileCodexAccounts(t.Context(), codexAccountRequest{Profile: check.profile, Action: "login", login: staged.login}, nil, nil, nil)
		if !errors.Is(err, check.want) || err == nil && result.Selected != key {
			t.Fatalf("staged commit: %+v %v", result, err)
		}
	}
	if data, err := os.ReadFile(codexSnapshotPath(aHome, key)); err != nil || !bytes.Equal(data, credential) {
		t.Fatal("staged credential was not preserved byte-for-byte", err)
	}
}

func TestProfileCodexAccountRenewal(t *testing.T) {
	h, root := profileFixture(t)
	t.Setenv("HARBOR_FIXTURE_APP_SERVER", "1")
	bin := filepath.Join(root, "tools")
	if err := os.Mkdir(bin, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	if err := writeNativeClientFixture(filepath.Join(bin, "codex"), []byte(`#!/bin/sh
if [ "$1" = app-server ]; then
  while IFS= read -r request; do
    case "$request" in
      *'"method":"initialize"'*) printf '{"id":1,"result":{"codexHome":"%s"}}\n' "$CODEX_HOME";;
      *'"method":"account/read"'*)
        printf '%s\n' "$request" >> "$CODEX_HOME/renewals"
        account=
        case "$(cat "$CODEX_HOME/auth.json")" in
          *'"refresh_token":"a-local"'*) account=a;;
          *'"refresh_token":"a-server"'*) case "$request" in *'"refreshToken":true'*) account=a;; esac;;
          *'"refresh_token":"b-local"'*) account=b;;
        esac
        if [ -n "$account" ]; then
          cp "$CODEX_HOME/fresh-$account.json" "$CODEX_HOME/auth.json"
          echo '{"id":2,"result":{"account":{"type":"chatgpt"}}}'
        else
          echo '{"id":2,"result":{"account":null}}'
        fi;;
    esac
  done
fi
`), 0700); err != nil {
		t.Fatal(err)
	}
	p := mustProfile(t, h, "Renewal")
	binding, home := bindingFor(p), p.Clients[0].Home
	labels := make(map[string][]byte)
	for _, label := range []string{"a-local", "a-fresh", "a-denied", "a-server", "a-unknown", "b-local", "b-fresh"} {
		expires := int64(4102444800)
		if label == "a-local" || label == "b-local" || label == "a-denied" {
			expires = 1
		}
		labels[label] = codexFixtureCredential("user", label[:1], label, expires)
	}
	for _, a := range []string{"a", "b"} {
		writeAccountFixture(t, filepath.Join(home, "fresh-"+a+".json"), labels[a+"-fresh"])
	}
	tokens := make(map[string]string)
	for label, data := range labels {
		path := filepath.Join(home, "fixture-auth.json")
		writeAccountFixture(t, path, data)
		auth, err := readCodexAuthFile(path)
		if err != nil {
			t.Fatal(err)
		}
		tokens[auth.accessToken] = label
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == codexNamesPath && r.Method == http.MethodGet {
			io.WriteString(w, `{"items":[{"id":"a","name":"Workspace A"},{"id":"b","name":"Workspace B"}]}`)
			return
		}
		if r.URL.Path != codexUsagePath || r.Method != http.MethodGet {
			t.Errorf("unexpected account request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		switch tokens[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")] {
		case "a-fresh", "b-fresh":
			io.WriteString(w, `{"rate_limit":{"primary_window":{"used_percent":15,"limit_window_seconds":18000}}}`)
		case "a-unknown":
			w.WriteHeader(http.StatusUnauthorized)
			io.WriteString(w, `{}`)
		default:
			w.WriteHeader(http.StatusUnauthorized)
			io.WriteString(w, `{"error":{"code":"token_expired"}}`)
		}
	}))
	defer server.Close()
	prev := codexUsageLoopbackFixture
	codexUsageLoopbackFixture = "enabled"
	t.Cleanup(func() { codexUsageLoopbackFixture = prev })
	t.Setenv("AGENT_HARBOR_TEST_CODEX_USAGE_PORT", strings.TrimPrefix(server.URL, "http://127.0.0.1:"))
	for _, tc := range []struct {
		name, credential, action, want string
		renewals                       int
	}{
		{"passive usage", "a-local", "usage", "a-local", 0},
		{"active recent", "a-fresh", "refresh-usage", "a-fresh", 0},
		{"active JWT expired", "a-local", "refresh-usage", "a-fresh", 1},
		{"active renewal rejected", "a-denied", "refresh-usage", "a-denied", 1},
		{"active backend expired", "a-server", "refresh-usage", "a-fresh", 1},
		{"active unexplained 401", "a-unknown", "refresh-usage", "a-unknown", 0},
		{"new Magpie", "a-local", "prepare-login", "a-fresh", 1},
		{"new Magpie renewal rejected", "a-denied", "prepare-login", "a-denied", 1},
		{"select expired saved login", "a-fresh", "switch", "b-fresh", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			seedCodexAccountRegistry(t, home, "user::a", labels[tc.credential], labels["b-local"])
			credentialFile, renewalFile := filepath.Join(home, "auth.json"), filepath.Join(home, "renewals")
			writeAccountFixture(t, credentialFile, labels[tc.credential])
			writeAccountFixture(t, renewalFile, nil)
			if tc.action == "prepare-login" {
				form, err := h.ProfileCodexConnection(t.Context(), profileClientRequest{Binding: binding})
				if tc.credential == "a-denied" {
					if form != "" || !errors.Is(err, errCodexLoginNotRenewed) {
						t.Fatalf("rejected login changed connection intent: %q, %v", form, err)
					}
				} else if err != nil || form != "caller" {
					t.Fatalf("renewable login blocked Magpie: %q, %v", form, err)
				}
			} else {
				result, err := h.ProfileCodexAccounts(t.Context(), codexAccountRequest{Profile: binding, Action: tc.action, Selected: "user::b"}, nil, io.Discard, io.Discard)
				if err != nil {
					t.Fatal(err)
				}
				if tc.action == "refresh-usage" && (result.Selected != "user::a" || !result.Accounts[1].Usage.unauthorized() ||
					result.Accounts[0].Usage.current() != (tc.want == "a-fresh") ||
					(result.RenewalWarning != "") != (tc.credential == "a-denied")) {
					t.Fatalf("incorrect per-account result: %+v", result)
				}
			}
			data, err := os.ReadFile(credentialFile)
			if err != nil || !bytes.Equal(data, labels[tc.want]) {
				t.Fatalf("active credential was not %s: %v", tc.want, err)
			}
			calls, err := os.ReadFile(renewalFile)
			if err != nil || strings.Count(string(calls), "account/read") != tc.renewals {
				t.Fatalf("unexpected renewal count: %q, %v", calls, err)
			}
		})
	}
}

func TestProfileAccountStaleUIResult(t *testing.T) {
	m := newHarborModel(&fakeApplicationService{})
	a := profileBinding{ProfileID: "A"}
	b := profileBinding{ProfileID: "B"}
	m.accountProfile = &b
	m.screen = "accounts-busy"
	n, _, handled := m.accountsPageInput(appAccountDone{profile: &a, result: "A done"})
	if !handled || n.(harborModel).accountResult != "" || n.(harborModel).screen != "accounts-busy" {
		t.Fatal("A result displayed in B")
	}
}

func TestBlockedProfileAccountSwitchKeepsRoster(t *testing.T) {
	visibilityTestRoot(t)
	h := harborService{}
	p := mustProfile(t, h, "Coding")
	binding := bindingFor(p)
	home := p.Clients[0].Home
	seedCodexAccountRegistry(t, home, "", codexFixtureCredential("user", "backup", "fixture", 4102444800))
	child := exec.Command("sleep", "30")
	child.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = child.Process.Kill(); _ = child.Wait() })
	running := session{Version: 2, ID: strings.Repeat("a", 32), Name: "Running Codex", CLI: "codex", Profile: &binding, ProcessGroup: child.Process.Pid}
	if err := withSessions(func([]session) ([]session, error) { return []session{running}, nil }); err != nil {
		t.Fatal(err)
	}
	m := newHarborModel(h)
	defer m.cancelRefresh()
	m.screen, m.accountProfile = "accounts", &binding
	initial := walkthroughAccounts(binding)
	initial.Accounts[0].Usage = walkthroughUsage(18, 100)
	m.cacheAccountSnapshot(initial)
	m.reconcileAccountRow()
	m.accountRow = "backup"
	next, cmd := m.Update(uiKey("s"))
	m = next.(harborModel)
	if cmd == nil || m.screen != "accounts-busy" {
		t.Fatal("Switch did not start an action")
	}
	next, _ = m.Update(cmd())
	if _, err := os.Stat(filepath.Join(home, "auth.lock")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("blocked login reached credential commit", err)
	}
	result := next.(harborModel)
	next, _ = result.Update(uiKey("esc"))
	m = next.(harborModel)
	if m.screen != "accounts" || !m.currentAccount("primary") || len(m.accountSnapshot.Accounts) != 2 || !strings.Contains(m.View().Content, "82%") {
		t.Fatal("blocked login cleared the existing account or quota")
	}
	if !strings.Contains(result.accountResult, running.Name+": Herdr") || strings.Contains(result.accountResult, "Login: unconfirmed") {
		t.Fatalf("blocked result misreported the login state: %s", result.accountResult)
	}
}

func TestAccountActivityUsesVerifiedHerdrRunNotConversationOrAppServer(t *testing.T) {
	root := visibilityTestRoot(t)
	socket := filepath.Join(root, "herdr", "accounts.sock")
	if err := os.MkdirAll(filepath.Dir(socket), 0700); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	t.Setenv("HERDR_SOCKET_PATH", socket)
	profile := profileBinding{WorkspaceID: "workspace", ProfileID: "profile", EnvironmentID: "environment", Client: "codex"}
	s := session{Name: "Retained window", CLI: "codex", Mode: "magpie", CodexConnection: "caller", Profile: &profile,
		HerdrPane: "pane", HerdrTab: "tab", HerdrSocket: socket, HerdrSocketIdentity: socketIdentity(socket),
		RunToken: "account-test", CodexHome: filepath.Join(root, "codex"), Conversation: &conversationEvidence{Status: "conflict"}}
	s.ProcessGroup = startSessionProcessGroupFixture(t, root, map[string]string{
		"AH_SESSION_RUN_TOKEN": s.RunToken, "CODEX_HOME": s.CodexHome,
		"AH_PROFILE_WORKSPACE": profile.WorkspaceID, "AH_PROFILE_ID": profile.ProfileID, "AH_PROFILE_ENVIRONMENT": profile.EnvironmentID,
	})
	var activity atomic.Value
	activity.Store("working")
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			var request struct{ Method string }
			if json.NewDecoder(conn).Decode(&request) == nil {
				var result any
				if request.Method == "agent.list" {
					result = map[string]any{"agents": []herdrAgent{{Pane: s.HerdrPane, Tab: s.HerdrTab, Terminal: "terminal", Workspace: "workspace", Client: s.CLI, Activity: activity.Load().(string)}}}
				} else if request.Method == "pane.process_info" {
					result = map[string]any{"process_info": map[string]any{"pane_id": s.HerdrPane, "foreground_process_group_id": s.ProcessGroup}}
				}
				_ = json.NewEncoder(conn).Encode(map[string]any{"result": result})
			}
			_ = conn.Close()
		}
	}()
	for _, status := range []string{"working", "blocked", "unknown", "idle", "done"} {
		activity.Store(status)
		live, err := accountIdleSessions(context.Background(), []session{s})
		var pending *accountTurnPending
		switch status {
		case "working", "blocked":
			if !errors.As(err, &pending) || pending.name != s.Name {
				t.Fatalf("%s did not defer: %v", status, err)
			}
		case "unknown":
			if err == nil || errors.As(err, &pending) || !strings.Contains(err.Error(), s.Name) {
				t.Fatalf("unknown treated as safe or transient: %v", err)
			}
		default:
			if err != nil || len(live) != 1 {
				t.Fatalf("verified %s window without an App Server blocked login: %v", status, err)
			}
			if got := applyRunningCodexLogin(context.Background(), live[0], profileAccountResult{State: "selected"}); got.State != "not confirmed" {
				t.Fatalf("old window claimed login adoption: %+v", got)
			}
		}
	}
	wrong := s
	wrong.RunToken = "another-run"
	if _, err := accountIdleSessions(context.Background(), []session{wrong}); err == nil {
		t.Fatal("wrong foreground launch token was accepted")
	}
	if _, err := accountIdleSessions(context.Background(), []session{s, s}); err == nil {
		t.Fatal("ambiguous run was accepted")
	}
	apiOnly := s
	apiOnly.CodexConnection = "api"
	activity.Store("working")
	if live, err := accountIdleSessions(context.Background(), []session{apiOnly}); err != nil || len(live) != 0 {
		t.Fatal("API-only window participated in login change", err)
	}
}

// Optional native evidence for an actually empty home. This deliberately does
// not bypass the production readiness gate or authorize a real login.
func TestProfileAccountsRealSignedOut(t *testing.T) {
	source := os.Getenv("HARBOR_TEST_CODEX_BIN")
	if source == "" {
		t.Skip("native Codex not supplied")
	}
	root := visibilityTestRoot(t)
	os.Unsetenv(originalEnvKey)
	t.Setenv("OPENAI_API_KEY", "")
	bin := filepath.Join(root, "native")
	if err := os.Mkdir(bin, 0700); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(bin, "codex"), data, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	h := controlledAccountService{}
	p, err := h.CreateProfile(profileCreateRequest{Name: "Signed out native", Kind: profileIsolated})
	if err != nil {
		t.Fatal(err)
	}
	b := profileBinding{WorkspaceID: p.WorkspaceID, ProfileID: p.ID, Client: "codex", EnvironmentID: p.Clients[0].ID}
	result, err := h.ProfileCodexAccounts(context.Background(), codexAccountRequest{Profile: b, Action: "inspect"}, nil, nil, nil)
	if err != nil || result.State != "signed-out" || len(result.Accounts) != 0 {
		t.Fatal(result.State, err)
	}
	if _, err = os.Stat(filepath.Join(p.Clients[0].Home, "auth.json")); !os.IsNotExist(err) {
		t.Fatal("native empty-home check created login", err)
	}
}

func TestCodexAccountRegistrySchemaAndPrivateFiles(t *testing.T) {
	home := t.TempDir()
	a := codexFixtureCredential("user", "a", "original", 4102444800)
	seedCodexAccountRegistry(t, home, "user::a", a)
	path := filepath.Join(home, "accounts", "registry.json")
	base := `"active_account_key":"user::a","future_top":{"retain":9},"accounts":[{"account_key":"user::a","chatgpt_user_id":"user","chatgpt_account_id":"a","email":"user@example.test","alias":"Alias","plan":"team","last_usage":{"plan_type":"business","future_usage":true},"future_record":{"retain":true}}]`
	for _, data := range []string{
		`{"schema_version":2,` + base + "}",
		`{"schema_version":5,` + base + "}",
		`{"schema_version":4,"accounts":[],"accounts":[]}`,
		`{"schema_version":4,"accounts":null}`,
		`{"schema_version":4,` + strings.Replace(base, `"chatgpt_user_id":"user"`, `"chatgpt_user_id":"another"`, 1) + "}",
		`{"schema_version":4,` + strings.Replace(base, `"alias":"Alias",`, "", 1) + "}",
	} {
		writeAccountFixture(t, path, []byte(data))
		if _, err := readCodexAccountRegistry(home); err == nil || !strings.Contains(err.Error(), path) {
			t.Fatalf("invalid registry accepted: %s (%v)", data, err)
		}
	}
	for _, header := range []string{`"version":3`, `"schema_version":3`} {
		writeAccountFixture(t, path, []byte("{"+header+","+base+"}"))
		reg, err := readCodexAccountRegistry(home)
		if err != nil || reg.Accounts[0].Plan != "business" {
			t.Fatal(reg, err)
		}
		if err := reg.save(home); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(path)
		for _, fragment := range []string{`"schema_version":4`, `"future_top":{"retain":9}`, `"future_record":{"retain":true}`, `"alias":"Alias"`, `"plan_type":"enterprise"`, `"future_usage":true`} {
			if err != nil || !bytes.Contains(data, []byte(fragment)) {
				t.Fatalf("migration lost %s: %s %v", fragment, data, err)
			}
		}
	}
	snapshot := codexSnapshotPath(home, "user::a")
	link := filepath.Join(home, "extra-link")
	if err := os.Link(snapshot, link); err != nil {
		t.Fatal(err)
	}
	if _, err := readCodexAuthFile(snapshot); err == nil {
		t.Fatal("accepted hard-linked credential")
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(snapshot, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := readCodexAuthFile(snapshot); err == nil {
		t.Fatal("accepted broad credential permissions")
	}
	fifo := filepath.Join(home, "fifo")
	if err := syscall.Mkfifo(fifo, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := readCodexAuthFile(fifo); err == nil {
		t.Fatal("accepted a credential FIFO")
	}
}

func TestCodexAccountManagedPreferencesWhenPresent(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("plutil is macOS-specific")
	}
	path := filepath.Join(t.TempDir(), "com.openai.codex.plist")
	if err := checkCodexManagedPreferences(t.Context(), []string{path}, nil); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		key, toml string
		reject    bool
	}{
		{"config_toml_base64", `cli_auth_credentials_store="file"`, false},
		{"config_toml_base64", `cli_auth_credentials_store="keyring"`, true},
		{"requirements_toml_base64", `cli_auth_credentials_store=""`, true},
		{"requirements_toml_base64", "[config_server]\nbase_url='https://example.invalid'", true},
	} {
		raw := fmt.Sprintf(`<?xml version="1.0"?><plist version="1.0"><dict><key>%s</key><string>%s</string></dict></plist>`,
			tc.key, base64.StdEncoding.EncodeToString([]byte(tc.toml)))
		writeAccountFixture(t, path, []byte(raw))
		err := checkCodexManagedPreferences(t.Context(), []string{path}, nil)
		if tc.reject != (err != nil) || err != nil && !strings.Contains(err.Error(), path+" "+tc.key) {
			t.Fatalf("%s: %v", tc.toml, err)
		}
	}
	writeAccountFixture(t, path, []byte("bad plist"))
	if err := checkCodexManagedPreferences(t.Context(), []string{path}, nil); err == nil {
		t.Fatal("accepted unreadable managed preferences")
	}
}

func TestProfileCodexAccountLogoutRejectsReplacementUnderCommitLock(t *testing.T) {
	h, root := profileFixture(t)
	bin := filepath.Join(root, "tools")
	if err := os.Mkdir(bin, 0700); err != nil {
		t.Fatal(err)
	}
	if err := writeNativeClientFixture(filepath.Join(bin, "codex"),
		[]byte("#!/bin/sh\ntouch \"$CODEX_HOME/status-was-called\"\nexit 99\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	for _, lock := range []string{"auth.lock", "auth.json.lock"} {
		t.Run(lock, func(t *testing.T) {
			p := mustProfile(t, h, lock)
			home := p.Clients[0].Home
			a := codexFixtureCredential("user", "a", "a", 4102444800)
			b := codexFixtureCredential("user", "b", "b", 4102444800)
			path := filepath.Join(home, "auth.json")
			writeAccountFixture(t, path, a)
			mode := os.FileMode(0600)
			if lock == "auth.lock" {
				mode = 0644 // Codex 0.174's outer lock with umask 022.
			}
			held, err := os.OpenFile(filepath.Join(home, lock), os.O_CREATE|os.O_RDWR, mode)
			if err != nil {
				t.Fatal(err)
			}
			defer held.Close()
			if err := syscall.Flock(int(held.Fd()), syscall.LOCK_EX); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			outcome := make(chan error, 1)
			go func() {
				_, err := h.ProfileCodexAccounts(ctx, codexAccountRequest{Profile: bindingFor(p), Action: "signed-out", Selected: "user::a"}, nil, io.Discard, io.Discard)
				outcome <- err
			}()
			if lock == "auth.json.lock" {
				// Harbor must acquire the outer lock before waiting for this lock.
				for {
					outer, err := os.OpenFile(filepath.Join(home, "auth.lock"), os.O_RDWR, 0)
					if err == nil {
						err = syscall.Flock(int(outer.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
						outer.Close()
						if errors.Is(err, syscall.EWOULDBLOCK) {
							break
						}
					}
					select {
					case <-ctx.Done():
						t.Fatal("logout did not acquire the outer lock")
					case <-time.After(5 * time.Millisecond):
					}
				}
			} else {
				select {
				case err := <-outcome:
					t.Fatalf("logout proceeded with the outer lock held: %v", err)
				case <-time.After(50 * time.Millisecond):
				}
			}
			if err := writePrivate(path, b); err != nil {
				t.Fatal(err)
			}
			before, err := readCodexAuthFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := held.Close(); err != nil {
				t.Fatal(err)
			}
			if err := <-outcome; err == nil || !strings.Contains(err.Error(), "login changed") {
				t.Fatalf("replacement was not rejected: %v", err)
			}
			if err := before.verify(path); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"status-was-called", "accounts"} {
				if _, err := os.Stat(filepath.Join(home, name)); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("logout performed %s before commit: %v", name, err)
				}
			}
		})
	}
}

func TestCodexAccountUsageProtocol(t *testing.T) {
	var inFlight, busiest, quotaCalls, namesCalls, consumeCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		current := inFlight.Add(1)
		defer inFlight.Add(-1)
		for old := busiest.Load(); current > old && !busiest.CompareAndSwap(old, current); old = busiest.Load() {
		}
		id := r.Header.Get("ChatGPT-Account-Id")
		if r.Header.Get("Authorization") != "Bearer fixture-"+id || r.Header.Get("Accept") != "application/json" ||
			!strings.HasPrefix(r.Header.Get("User-Agent"), "agent-harbor/") {
			t.Error("incorrect account request headers")
		}
		switch r.URL.Path {
		case codexUsagePath:
			quotaCalls.Add(1)
			time.Sleep(15 * time.Millisecond)
			switch id {
			case "0":
				io.WriteString(w, `{"plan_type":"business","rate_limit":{"primary_window":{"used_percent":20,"limit_window_seconds":604799}},"rate_limit_reset_credits":{"available_count":2}}`)
			case "1":
				w.WriteHeader(http.StatusUnauthorized)
				io.WriteString(w, `{"detail":{"code":"token_expired"}}`)
			case "2":
				io.WriteString(w, strings.Repeat("x", codexAccountFileLimit+1))
			case "3":
				http.Redirect(w, r, "/oauth/token", http.StatusTemporaryRedirect)
			case "4":
				io.WriteString(w, `{}`)
			default:
				io.WriteString(w, `{"rate_limit":{"primary_window":{"used_percent":15,"limit_window_seconds":18000}}}`)
			}
		case codexNamesPath:
			namesCalls.Add(1)
			io.WriteString(w, `{"items":[{"id":"0","name":"Work\u001bspace A"},{"id":"1","name":"Workspace B"},{"id":"not-a-member","name":"Unrelated"}]}`)
		case codexCreditsPath:
			io.WriteString(w, `{"credits":[{"id":"late","status":"available","expires_at":"2100-02-01T00:00:00Z"},{"id":"early","status":"available","expires_at":"2100-01-01T00:00:00Z"},{"id":"expired","status":"available","expires_at":"2000-01-01T00:00:00Z"}]}`)
		case codexCreditsPath + "/consume":
			consumeCalls.Add(1)
			var payload struct {
				Credit    string `json:"credit_id"`
				RequestID string `json:"redeem_request_id"`
			}
			if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" ||
				json.NewDecoder(r.Body).Decode(&payload) != nil || payload.Credit != "early" || len(payload.RequestID) != 36 ||
				payload.RequestID[14] != '4' || !strings.ContainsRune("89ab", rune(payload.RequestID[19])) {
				t.Error("incorrect reset credit POST")
			}
			io.WriteString(w, `{"code":"reset"}`)
		default:
			t.Errorf("unexpected request path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client := codexUsageClient{Client: server.Client(), origin: server.URL}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	var inputs []codexUsageInput
	var rows []savedCodexAccount
	for i := range 9 {
		id := fmt.Sprint(i)
		user := "single-" + id
		if i < 2 || i == 8 {
			user = "shared"
		}
		if i == 8 {
			id = "0" // Duplicate credential and workspace, with a separate result row.
		}
		inputs = append(inputs, codexUsageInput{auth: codexAuthFile{userID: user, accountID: id, accessToken: "fixture-" + id}})
		rows = append(rows, savedCodexAccount{Key: user + "::" + id, Plan: "business"})
	}
	fetchCodexAccountUsage(t.Context(), client, inputs, rows)
	if quotaCalls.Load() != 8 || namesCalls.Load() != 1 || busiest.Load() != 5 {
		t.Fatalf("batch scheduling: quota=%d names=%d concurrency=%d", quotaCalls.Load(), namesCalls.Load(), busiest.Load())
	}
	if rows[0].Workspace != "Workspace A" || rows[1].Workspace != "Workspace B" || rows[8].Workspace != "Workspace A" ||
		rows[0].Usage.Primary != nil || rows[0].Usage.Secondary.Minutes != 10080 ||
		!rows[0].Usage.hasResetCard() || !rows[8].Usage.current() || !rows[7].Usage.current() ||
		rows[1].Usage.Refresh.ErrorCode != "token_expired" || !rows[1].Usage.unauthorized() ||
		rows[2].Usage.Refresh.ErrorCode != "InvalidResponse" || rows[3].Usage.Refresh.HTTPStatus != http.StatusTemporaryRedirect ||
		rows[4].Usage.Refresh.Status != "no_data" {
		t.Fatalf("unexpected quota results: %+v", rows)
	}
	if _, err := redeemCodexResetCredit(t.Context(), client, inputs[0].auth, func() error { return context.Canceled }); !errors.Is(err, context.Canceled) {
		t.Fatalf("reset commit gate was ignored: %v", err)
	}
	if outcome, err := redeemCodexResetCredit(t.Context(), client, inputs[0].auth, func() error { return nil }); err != nil || outcome != "reset" || consumeCalls.Load() != 1 {
		t.Fatalf("reset outcome %q, calls %d, error %v", outcome, consumeCalls.Load(), err)
	}
}

func TestCodexAccountUsageProxyAndDeadline(t *testing.T) {
	if _, err := newCodexUsageClient(t.Context(), []string{"HTTPS_PROXY=socks4://private:secret@localhost:8080", "NO_PROXY=*"}); err == nil ||
		!strings.Contains(err.Error(), "HTTPS_PROXY") || strings.Contains(err.Error(), "secret") {
		t.Fatalf("unsupported proxy must fail without exposing its credentials: %v", err)
	}
	for _, test := range []struct {
		rules  string
		bypass bool
	}{
		{"", false}, {"example.test,chatgpt.com:444", false}, {"chatgpt.com:443", true}, {"*", true},
	} {
		client, err := newCodexUsageClient(t.Context(), []string{"all_proxy=socks5://localhost:8080", "no_proxy=" + test.rules})
		if err != nil {
			t.Fatal(err)
		}
		proxy := client.Transport.(*http.Transport).Proxy
		if (proxy == nil) != test.bypass || client.Timeout != 5*time.Second || client.origin != codexUsageOrigin {
			t.Fatalf("proxy decision for NO_PROXY=%q, timeout %s", test.rules, client.Timeout)
		}
	}
	client, err := newCodexUsageClient(t.Context(), []string{"HTTPS_PROXY=http://127.0.0.1:1", "NO_PROXY=*.chatgpt.com"})
	if err != nil {
		t.Fatal(err)
	}
	proxy := client.Transport.(*http.Transport).Proxy
	if proxy == nil || !codexUsageBypassesProxy("api.chatgpt.com", "443", "*.chatgpt.com") {
		t.Fatal("wildcard NO_PROXY bypassed the root domain or missed its subdomain")
	}
	req, _ := http.NewRequest(http.MethodGet, codexUsageOrigin, nil)
	if url, err := proxy(req); err != nil || url == nil || url.Host != "127.0.0.1:1" {
		t.Fatalf("root domain did not use the configured proxy: %v %v", url, err)
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer server.Close()
	client = codexUsageClient{Client: server.Client(), origin: server.URL}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	usage, _ := client.usage(ctx, codexAuthFile{accessToken: "fixture"})
	if !usage.timedOut() {
		t.Fatalf("deadline mapped to %+v", usage.Refresh)
	}
}

func TestAccountsCLISessionProjectBackend(t *testing.T) {
	h, root := profileFixture(t)
	p := mustProfile(t, h, "Coding")
	binding := bindingFor(p)
	home := p.Clients[0].Home
	project := filepath.Join(root, "project")
	cwd := filepath.Join(project, "nested")
	for _, dir := range []string{cwd, filepath.Join(project, ".git"), filepath.Join(project, ".codex"), filepath.Join(cwd, ".codex")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	writeAccountFixture(t, filepath.Join(project, ".git", "HEAD"), []byte("ref: refs/heads/main"))
	sessionID := strings.Repeat("b", 32)
	if err := withSessions(func([]session) ([]session, error) {
		return []session{{Version: 2, ID: sessionID, Name: "project session", WorkingDirectory: cwd, Profile: &binding, CLI: "codex", Mode: "local"}}, nil
	}); err != nil {
		t.Fatal(err)
	}
	key := "user::workspace"
	seedCodexAccountRegistry(t, home, "", codexFixtureCredential("user", "workspace", "fixture", 4102444800))
	previous := appService
	appService = h
	t.Cleanup(func() { appService = previous })

	config := filepath.Join(project, ".codex", "config.toml")
	nested := filepath.Join(cwd, ".codex", "config.toml")
	writeAccountFixture(t, nested, []byte(`cli_auth_credentials_store="file"`))
	for _, value := range []string{`"keyring"`, `""`, "["} {
		writeAccountFixture(t, config, []byte("cli_auth_credentials_store="+value))
		for _, args := range [][]string{
			{"list", "--session", sessionID, "--json"},
			{"remove", "--session", sessionID, key, "--yes", "--json"},
		} {
			if err := runAccountsCommand(args, io.Discard); err == nil || !strings.Contains(err.Error(), config) {
				t.Fatalf("%v missed project configuration %s: %v", args, value, err)
			}
		}
	}
	if err := runAccountsCommand([]string{"list", "--profile", p.ID, "--json"}, io.Discard); err != nil {
		t.Fatalf("Profile command used an unbound project layer: %v", err)
	}
	writeAccountFixture(t, config, []byte(`cli_auth_credentials_store="keyring"`))
	homeConfig := filepath.Join(home, "config.toml")
	writeAccountFixture(t, homeConfig, []byte(`project_root_markers=[".custom"]`))
	writeAccountFixture(t, filepath.Join(cwd, ".custom"), nil)
	if err := runAccountsCommand([]string{"list", "--session", sessionID, "--json"}, io.Discard); err != nil {
		t.Fatalf("the custom root included a parent outside the project: %v", err)
	}
	writeAccountFixture(t, homeConfig, []byte(`project_root_markers=["../external-marker"]`))
	if err := runAccountsCommand([]string{"list", "--session", sessionID, "--json"}, io.Discard); err == nil || !strings.Contains(err.Error(), "project_root_markers") {
		t.Fatalf("uncertain project discovery was not refused: %v", err)
	}
	writeAccountFixture(t, config, []byte(`cli_auth_credentials_store="file"`))
	writeAccountFixture(t, homeConfig, []byte(`project_root_markers=[".git"]`))
	if err := runAccountsCommand([]string{"remove", "--session", sessionID, key, "--yes", "--json"}, io.Discard); err != nil {
		t.Fatalf("file-backed project was refused: %v", err)
	}
}

func TestCodexAccountAccessJWTIdentity(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "auth.json")
	accessAuth := "https://api.openai.com/auth"
	for _, tc := range []struct {
		name   string
		claims map[string]any
		fail   bool
	}{
		{"omitted", map[string]any{"exp": 4102444800, "sub": "auth0|fixture"}, false},
		{"namespaced matched", map[string]any{accessAuth: map[string]string{"chatgpt_user_id": "user-a", "chatgpt_account_id": "a"}}, false},
		{"namespaced workspace differs", map[string]any{accessAuth: map[string]string{"chatgpt_account_id": "b"}}, true},
		{"legacy user differs", map[string]any{accessAuth: map[string]string{"user_id": "user-b"}}, true},
		{"flat workspace differs", map[string]any{"account_id": "b"}, true},
		{"user subject differs", map[string]any{"sub": "user-b"}, true},
		{"present empty", map[string]any{"chatgpt_user_id": ""}, true},
		{"malformed claim", map[string]any{"chatgpt_account_id": 123}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := codexFixtureCredential("user-a", "a", "fixture", 4102444800)
			var doc, tokens codexAccountFields
			if err := json.Unmarshal(data, &doc); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(doc["tokens"], &tokens); err != nil {
				t.Fatal(err)
			}
			tokens.put("access_token", codexFixtureJWT(tc.claims))
			doc.put("tokens", tokens)
			raw, err := json.Marshal(doc)
			if err != nil {
				t.Fatal(err)
			}
			writeAccountFixture(t, path, raw)
			auth, err := readCodexAuthFile(path)
			if tc.fail {
				if err == nil || !strings.Contains(err.Error(), "access JWT") {
					t.Fatalf("JWT conflict accepted: %v", err)
				}
			} else if err != nil || auth.row.Key != "user-a::a" {
				t.Fatalf("valid access JWT refused: %v", err)
			}
		})
	}
}

func TestCodexAccountLegacySnapshotOrganization(t *testing.T) {
	home := t.TempDir()
	const key = "user::b"
	seedCodexAccountRegistry(t, home, "", codexFixtureCredential("user", "b", "fixture", 4102444800))
	path := codexSnapshotPath(home, key)
	id := codexFixtureJWT(map[string]any{
		"email": "user@example.test",
		"https://api.openai.com/auth": map[string]any{
			"chatgpt_user_id": "user",
			"organizations":   []map[string]string{{"id": "b"}, {"id": "a"}},
		},
	})
	data := fmt.Appendf(nil, `{"auth_mode":"chatgpt","tokens":{"id_token":%q,"access_token":"opaque-token","refresh_token":"opaque-refresh","future_token":123}}`, id)
	writeAccountFixture(t, path, data)
	if _, err := readCodexAuthFile(path); err == nil {
		t.Fatal("the same ambiguous credential was accepted without a saved identity")
	}
	for _, other := range []string{"another::b", "user::unlisted"} {
		if _, err := readCodexSavedAuthFile(path, other); err == nil {
			t.Fatalf("accepted mismatched snapshot key %q", other)
		}
	}
	saved, err := readCodexSavedAuthFile(path, key)
	if err != nil || saved.row.Key != key || saved.verify(path) != nil {
		t.Fatalf("legacy snapshot could not be verified: %v", err)
	}
	env := profileClientEnvironment{Home: home}
	if _, err := commitCodexAccountSwitch(t.Context(), env, codexAccountRequest{Action: "switch"}, key, func() {}, ""); err != nil {
		t.Fatal(err)
	}
	active, err := readCodexAuthFile(filepath.Join(home, "auth.json"))
	if err != nil || active.row.Key != key || !bytes.Contains(active.data, []byte(`"future_token":123`)) {
		t.Fatalf("activation did not persist its workspace: %v", err)
	}
	if err := saved.verify(path); err != nil {
		t.Fatal("activation changed the legacy snapshot", err)
	}
}

func TestCodexAccountLegacyPlanAndTimestamps(t *testing.T) {
	home := t.TempDir()
	seedCodexAccountRegistry(t, home, "", codexFixtureCredential("user", "a", "fixture", 4102444800))
	path := filepath.Join(home, "accounts", "registry.json")
	writeAccountFixture(t, path, []byte(`{"schema_version":3,"active_account_key":"user::a","active_account_activated_at_ms":"broken","accounts":[
		{"account_key":"user::a","chatgpt_user_id":"user","chatgpt_account_id":"a","email":"a@fixture.test","alias":"",
		"plan":"SELF_SERVE_BUSINESS_USAGE_BASED","access_token_expires_at":"1700000000","plan_expires_at":1700000000.75,
		"last_usage_at":1700000001.5,"last_used_at":"retain this","last_usage":{"plan_type":"education","primary":{"used_percent":7,"window_minutes":300,"resets_at":"1700000002"}}},
		{"account_key":"user::b","chatgpt_user_id":"user","chatgpt_account_id":"b","email":"b@fixture.test","alias":"",
		"plan":"hc","access_token_expires_at":"broken","last_usage_at":"also broken","last_usage":{"plan_type":"team","secondary":{"used_percent":19,"resets_at":"broken"}}}
	]}`))
	reg, err := readCodexAccountRegistry(home)
	if err != nil {
		t.Fatal(err)
	}
	a, b := reg.Accounts[0], reg.Accounts[1]
	if reg.ActivatedAt != nil || a.Plan != "business" || a.Expires == nil || *a.Expires != 1700000000 ||
		a.PlanExpires == nil || *a.PlanExpires != 1700000000 || a.Usage.UpdatedAt != 1700000001 || a.Usage.Primary.ResetsAt != 1700000002 ||
		b.Plan != "enterprise" || b.Expires != nil || b.Usage.UpdatedAt != 0 || b.Usage.Secondary.ResetsAt != 0 {
		t.Fatal("incorrect normalizations for schema 3 optional fields")
	}
	if err := reg.save(home); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	for _, fragment := range []string{`"schema_version":4`, `"plan_type":"edu"`, `"plan_type":"business"`, `"active_account_activated_at_ms":"broken"`, `"last_used_at":"retain this"`, `"last_usage_at":"also broken"`, `"access_token_expires_at":"broken"`} {
		if err != nil || !bytes.Contains(data, []byte(fragment)) {
			t.Fatalf("migrated registry lost %s: %v", fragment, err)
		}
	}
	newAuthPath := filepath.Join(home, "auth.json")
	writeAccountFixture(t, newAuthPath, codexFixtureCredential("user", "new", "fixture", 4102444800))
	auth, err := readCodexAuthFile(newAuthPath)
	if err != nil || auth.row.Plan != "enterprise" {
		t.Fatalf("new JWT wire plan was not canonicalized: %v", err)
	}
}

func TestCodexAccountOuterLockPermissions(t *testing.T) {
	for _, mode := range []os.FileMode{0600, 0640, 0644, 0620, 0646, 0400} {
		t.Run(fmt.Sprintf("%04o", mode), func(t *testing.T) {
			home := t.TempDir()
			path := filepath.Join(home, "auth.lock")
			writeAccountFixture(t, path, nil)
			if err := os.Chmod(path, mode); err != nil {
				t.Fatal(err)
			}
			release, err := lockCodexAuthCommit(t.Context(), home)
			if release != nil {
				release()
			}
			want := mode&0600 == 0600 && mode&0022 == 0
			if (err == nil) != want {
				t.Fatalf("outer lock permission check for %04o: %v", mode, err)
			}
			if want && mode != 0600 {
				commitPath := filepath.Join(home, "auth.json.lock")
				if err := os.Chmod(commitPath, mode); err != nil {
					t.Fatal(err)
				}
				release, err := lockCodexAuthCommit(t.Context(), home)
				if release != nil {
					release()
				}
				if err == nil {
					t.Fatalf("commit lock accepted broad mode %04o", mode)
				}
			}
		})
	}
}

func TestCodexAccountQuotaCacheMergesWindowsAndKeepsFailedCards(t *testing.T) {
	home := t.TempDir()
	const key = "user::a"
	reg := seedCodexAccountRegistry(t, home, "", codexFixtureCredential("user", "a", "fixture", 4102444800))
	var prior codexAccountFields
	raw := []byte(`{"primary":{"used_percent":80,"window_minutes":300,"resets_at":20,"future_primary":{"retained":true}},
		"secondary":{"used_percent":90,"window_minutes":10080,"resets_at":30,"future_secondary":99},
		"reset_credit":[{"id":"kept","status":"available","future_card":true}],"future_usage":123}`)
	if err := json.Unmarshal(raw, &prior); err != nil {
		t.Fatal(err)
	}
	reg.Accounts[0].Raw.put("last_usage", prior)
	if err := reg.save(home); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case codexUsagePath:
			io.WriteString(w, `{"plan_type":"self_serve_business_usage_based","rate_limit":{"primary_window":{"used_percent":30,"limit_window_seconds":18000,"reset_at":500}},"rate_limit_reset_credits":{"available_count":1}}`)
		case codexCreditsPath:
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client := codexUsageClient{Client: server.Client(), origin: server.URL}
	var result profileAccountResult
	reg.project(codexAuthFile{}, &result)
	inputs := captureCodexUsage(home, codexAuthFile{}, result.Accounts)
	fetchCodexAccountUsage(t.Context(), client, inputs, result.Accounts)
	row := result.Accounts[0]
	if row.Plan != "business" || !row.Usage.current() || row.Usage.ResetError == "" || row.Usage.hasResetCard() {
		t.Fatal("credit detail failure lost the live quota or did not disable redemption")
	}
	if err := cacheCodexUsage(t.Context(), home, inputs, result.Accounts); err != nil {
		t.Fatal(err)
	}
	reread, err := readCodexAccountRegistry(home)
	if err != nil {
		t.Fatal(err)
	}
	got := reread.Accounts[0]
	if got.Key != key || got.Usage.Primary == nil || *got.Usage.Primary.UsedPercent != 30 || got.Usage.Secondary != nil {
		t.Fatal("refreshed quota cache has stale windows")
	}
	for _, fragment := range []string{`"future_primary":{"retained":true}`, `"future_secondary":99`, `"reset_credit":[{"id":"kept","status":"available","future_card":true}]`, `"future_usage":123`, `"plan_type":"business"`} {
		if !bytes.Contains(got.Raw["last_usage"], []byte(fragment)) {
			t.Fatalf("refreshed cache lost %s: %s", fragment, got.Raw["last_usage"])
		}
	}
}
