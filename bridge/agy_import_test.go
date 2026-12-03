package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

const agyImportAccountFixture = `[
  {"email":"first@example.test","refresh_token":"synthetic-first-refresh"},
  {"email":"second@example.test","refresh_token":"synthetic-second-refresh"}
]`

func writeAGYImportFixture(t *testing.T, path, content string) string {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestAGYImportCLISelectionAndConfirmation(t *testing.T) {
	root := t.TempDir()
	file := writeAGYImportFixture(t, filepath.Join(root, "accounts.json"), agyImportAccountFixture)
	oauth := writeAGYImportFixture(t, filepath.Join(root, "client.json"), `{"installed":{"client_id":"fixture-client","client_secret":"synthetic-client-secret"}}`)
	args := []string{"--file", file, "--oauth-client", oauth, "--json"}
	var stdout bytes.Buffer
	calls := 0
	activate := func(_ context.Context, client agyOAuthClient, account agyImportAccount) error {
		calls++
		if account.Email != "second@example.test" || account.RefreshToken != "synthetic-second-refresh" || client.ID != "fixture-client" || client.Secret != "synthetic-client-secret" {
			t.Fatal("wrong account or OAuth client selected")
		}
		return nil
	}
	for _, tc := range []struct {
		flags []string
		error string
	}{
		{nil, "--yes"},
		{[]string{"--yes"}, "--email"},
		{[]string{"--yes", "--email", "absent@example.test"}, "missing"},
	} {
		err := runAGYImportCommand(append(args[:len(args):len(args)], tc.flags...), &stdout, activate)
		if err == nil || !strings.Contains(err.Error(), tc.error) || calls != 0 || stdout.Len() != 0 {
			t.Fatalf("unexpected refusal for %v: calls=%d, err=%v", tc.flags, calls, err)
		}
	}
	if err := runAGYImportCommand(append(args, "--yes", "--email", "SECOND@example.test"), &stdout, activate); err != nil {
		t.Fatal(err)
	}
	if calls != 1 || stdout.String() != "{\"email\":\"second@example.test\",\"state\":\"credentials_applied\"}\n" {
		t.Fatalf("unexpected result: calls=%d, stdout=%q", calls, stdout.String())
	}
	stdout.Reset()
	if err := runAccountsCommand([]string{"import-agy", "--help"}, &stdout); err != nil || !strings.Contains(stdout.String(), "authorize replacing the shared") {
		t.Fatalf("accounts import-agy help: %v, %q", err, stdout.String())
	}
}

func TestAGYImportFileValidation(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "accounts.json")
	for _, tc := range []struct {
		name, content, selection, wantError string
	}{
		{"single", `[{"email":"first@example.test","refresh_token":"synthetic-token"}]`, "", ""},
		{"duplicates", `[{"email":"first@example.test","refresh_token":"synthetic-one"},{"email":"FIRST@example.test","refresh_token":"synthetic-two"}]`, "first@example.test", "more than once"},
		{"empty", `[]`, "", "nonempty array"},
		{"missing token", `[{"email":"first@example.test"}]`, "", "missing its refresh_token"},
		{"invalid email", `[{"email":"Other Name <first@example.test>","refresh_token":"synthetic-token"}]`, "", "plain email"},
		{"malformed", `[{"email":"first@example.test","refresh_token":synthetic-token`, "", "invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writeAGYImportFixture(t, path, tc.content)
			account, err := readAGYImportAccount(path, tc.selection)
			if tc.wantError == "" {
				if err != nil || account.Email != "first@example.test" || account.RefreshToken == "" {
					t.Fatalf("single account was not selected: %v", err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.wantError) || strings.Contains(err.Error(), "synthetic-") {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
	fifo := filepath.Join(root, "pipe")
	if err := syscall.Mkfifo(fifo, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := readAGYImportAccount(fifo, ""); err == nil || !strings.Contains(err.Error(), "regular file") {
		t.Fatalf("expected a named pipe refusal, got %v", err)
	}
}

type agyImportRoundTripper func(*http.Request) (*http.Response, error)

func (rt agyImportRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) { return rt(req) }

func agyImportFixtureClient(t *testing.T, tokenStatus int, identity string, calls *int) *http.Client {
	t.Helper()
	return &http.Client{Transport: agyImportRoundTripper(func(request *http.Request) (*http.Response, error) {
		*calls++
		var body string
		status := http.StatusOK
		switch request.URL.String() {
		case agyOAuthTokenURL:
			if request.Method != http.MethodPost || request.ParseForm() != nil || request.PostForm.Get("grant_type") != "refresh_token" || request.PostForm.Get("refresh_token") != "synthetic-first-refresh" || request.PostForm.Get("client_id") != "fixture-client" || request.PostForm.Get("client_secret") != "synthetic-client-secret" {
				t.Fatal("OAuth refresh request does not match the selected grant")
			}
			status = tokenStatus
			body = `{"access_token":"synthetic-access","expires_in":3600,"token_type":"Bearer","id_token":"synthetic-id","refresh_token":"synthetic-rotated"}`
		case agyOAuthUserURL:
			if request.Method != http.MethodGet || request.Header.Get("Authorization") != "Bearer synthetic-access" {
				t.Fatal("identity check does not use the refreshed access token")
			}
			body = identity
		default:
			t.Fatalf("unexpected outbound endpoint: %s", request.URL.Host)
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
}

func TestAGYImportAppliesVerifiedCredential(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const expectedIdentity = `{"email":"first@example.test","verified_email":true}`
	for _, tc := range []struct {
		name, identity, wantError string
		status, wantCalls         int
		failSystem                bool
	}{
		{"valid", expectedIdentity, "", 200, 2, false},
		{"rejected token", "", "HTTP 400", 400, 1, false},
		{"different account", `{"email":"another@example.test","verified_email":true}`, "did not verify", 200, 2, false},
		{"unverified account", `{"email":"first@example.test","verified_email":false}`, "did not verify", 200, 2, false},
		{"keyring unavailable", expectedIdentity, "fixture system write failed", 200, 2, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gemini := filepath.Join(root, tc.name)
			cli := filepath.Join(gemini, "antigravity-cli")
			if err := os.MkdirAll(cli, 0700); err != nil {
				t.Fatal(err)
			}
			paths := []string{filepath.Join(gemini, "jetski-standalone-oauth-token"), filepath.Join(cli, "antigravity-oauth-token")}
			for _, path := range paths {
				writeAGYImportFixture(t, path, "synthetic-previous-credential")
			}
			calls := 0
			client := agyImportFixtureClient(t, tc.status, tc.identity, &calls)
			var system []byte
			err := applyAGYImport(context.Background(), client, agyOAuthClient{ID: "fixture-client", Secret: "synthetic-client-secret"}, agyImportAccount{Email: "first@example.test", RefreshToken: "synthetic-first-refresh"}, gemini, func(_ context.Context, payload []byte) error {
				if tc.failSystem {
					return errors.New("fixture system write failed")
				}
				system = payload
				return nil
			})
			if calls != tc.wantCalls {
				t.Fatalf("got %d HTTP calls, expected %d", calls, tc.wantCalls)
			}
			if tc.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantError) || strings.Contains(err.Error(), "synthetic-") || system != nil {
					t.Fatalf("unexpected failure result: %v", err)
				}
				system = []byte("synthetic-previous-credential")
			} else {
				if err != nil {
					t.Fatal(err)
				}
				var credential agyConsumerCredential
				if json.Unmarshal(system, &credential) != nil || credential.AuthMethod != "consumer" || credential.Token.RefreshToken != "synthetic-rotated" || credential.IDToken != "synthetic-id" {
					t.Fatal("OS keyring received a credential with the wrong shape")
				}
				if expiry, err := time.Parse(time.RFC3339Nano, credential.Token.Expiry); err != nil || time.Until(expiry) <= 59*time.Minute {
					t.Fatal("the credential expiration does not match the exchange")
				}
			}
			for _, path := range paths {
				content, err := os.ReadFile(path)
				if err != nil || !bytes.Equal(content, system) {
					t.Fatalf("unexpected data in %s: %v", filepath.Base(path), err)
				}
				if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0600 {
					t.Fatalf("credential file is not private: %v", err)
				}
				staged, err := filepath.Glob(filepath.Join(filepath.Dir(path), ".harbor-agy-credential-*"))
				if err != nil || len(staged) != 0 {
					t.Fatal("credential import left a staged token file")
				}
			}
		})
	}
}

func TestAGYImportDirectTransportAndLiveSession(t *testing.T) {
	client := newAGYImportHTTPClient()
	if client.Transport.(*http.Transport).Proxy != nil || client.CheckRedirect(nil, nil) != http.ErrUseLastResponse {
		t.Fatal("OAuth transport permits a proxy or redirect")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", filepath.Join(root, "state"))
	if err := withSessions(func(_ []session) ([]session, error) {
		return []session{{ID: strings.Repeat("a", 32), CLI: agyClient, Mode: "local", ProcessGroup: syscall.Getpgrp()}}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := checkAGYImportSessions(); err == nil || !strings.Contains(err.Error(), "close running") {
		t.Fatalf("live shared login was not protected: %v", err)
	}
}

func TestAGYImportReportsPartialFallbackUpdate(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	client := agyImportFixtureClient(t, http.StatusOK, `{"email":"first@example.test","verified_email":true}`, &calls)
	oauth := agyOAuthClient{ID: "fixture-client", Secret: "synthetic-client-secret"}
	account := agyImportAccount{Email: "first@example.test", RefreshToken: "synthetic-first-refresh"}
	var system []byte
	err = applyAGYImport(context.Background(), client, oauth, account, root, func(_ context.Context, payload []byte) error {
		system = payload
		// Simulate the desktop fallback becoming unwritable after staging.
		return os.Mkdir(filepath.Join(root, "jetski-standalone-oauth-token"), 0700)
	})
	if err == nil || !strings.Contains(err.Error(), "system credential was updated but fallback synchronization failed") || len(system) == 0 {
		t.Fatalf("partial update was not reported: %v", err)
	}
	cli := filepath.Join(root, "antigravity-cli", "antigravity-oauth-token")
	if data, err := os.ReadFile(cli); err != nil || !bytes.Equal(data, system) {
		t.Fatalf("CLI fallback was not updated: %v", err)
	}
}

func TestAGYImportSingleFilePrompt(t *testing.T) {
	root := t.TempDir()
	file := writeAGYImportFixture(t, filepath.Join(root, "accounts.json"),
		`[{"email":"first@example.test","refresh_token":"synthetic-first-refresh"}]`)
	var stdout bytes.Buffer
	args, err := promptAGYImport(strings.NewReader(file+"\ny\n"), &stdout)
	if err != nil || !slices.Equal(args, []string{"--file", file, "--email", "first@example.test", "--yes"}) {
		t.Fatalf("single-file prompt args=%v, err=%v", args, err)
	}
	if strings.Contains(stdout.String(), "OAuth client JSON path") || strings.Contains(stdout.String(), "Account email:") {
		t.Fatal("single-file import asked for an extra input")
	}
	applied := false
	err = runAGYImportCommand(args, &stdout, func(_ context.Context, config agyOAuthClient, account agyImportAccount) error {
		applied = true
		if config.ID != "" || config.Secret != "" || account.Email != "first@example.test" {
			t.Fatal("single-file import did not select native OAuth defaults")
		}
		return nil
	})
	if err != nil || !applied {
		t.Fatalf("single-file command did not reach activation: %v", err)
	}

	writeAGYImportFixture(t, file, agyImportAccountFixture)
	stdout.Reset()
	args, err = promptAGYImport(strings.NewReader(file+"\nsecond@example.test\ny\n"), &stdout)
	if err != nil || !slices.Equal(args, []string{"--file", file, "--email", "second@example.test", "--yes"}) || !strings.Contains(stdout.String(), "Account email:") {
		t.Fatalf("multi-account prompt args=%v, err=%v", args, err)
	}
}

func TestAGYImportRecognizesOnlyTheNativeOAuthPair(t *testing.T) {
	const id = "fixture-client.apps.example.test"
	const secret = "fixture-secret-auth"
	value := func(marker, sample string) agyEmbeddedOAuthValue {
		digest := sha256.Sum256([]byte(sample))
		return agyEmbeddedOAuthValue{[]byte(marker), strings.Index(sample, marker), len(sample), hex.EncodeToString(digest[:])}
	}
	pair := [2]agyEmbeddedOAuthValue{value(".apps.example.test", id), value("fixture-secret-", secret)}
	padding := strings.Repeat("x", (1<<20)+len(id)-4)
	binary := padding + id + "\x00fixture-secret-wrong\x00" + secret
	found, err := findAGYEmbeddedOAuthClient(strings.NewReader(binary), pair)
	if err != nil || found.ID != id || found.Secret != secret {
		t.Fatalf("native OAuth pair was not recognized: %v", err)
	}
	if _, err := findAGYEmbeddedOAuthClient(strings.NewReader(strings.TrimSuffix(binary, secret)), pair); err == nil {
		t.Fatal("an unrecognized OAuth client secret was accepted")
	}
}
