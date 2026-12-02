package ociplugin

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

const (
	registryPath = "/v2/test/backup/"
	fixtureTag   = "snapshots"
	restSecret   = "fixture-loopback-secret"
)

type fixtureManifest struct {
	body []byte
	desc descriptor
}

type fixtureRegistry struct {
	mu        sync.Mutex
	blobs     map[string][]byte
	manifests map[string]fixtureManifest
	puts      map[string]int
	pending   map[string][]byte
	next      int
	rootFault string
	uncertain bool

	intercept func(http.ResponseWriter, *http.Request) bool
}

func newFixture(t *testing.T) (*fixtureRegistry, string) {
	t.Helper()
	t.Setenv("OCI_TOKEN_FILE", "")
	t.Setenv("OCI_TOKEN", "fixture-registry-secret")
	t.Setenv("OCI_USERNAME", "fixture-registry-user")
	f := &fixtureRegistry{
		blobs: make(map[string][]byte), manifests: make(map[string]fixtureManifest),
		puts: make(map[string]int), pending: make(map[string][]byte),
	}
	server := httptest.NewServer(f)
	t.Cleanup(server.Close)
	return f, "oci://" + strings.TrimPrefix(server.URL, "http://") + "/test/backup:" + fixtureTag
}

func (f *fixtureRegistry) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path, ok := strings.CutPrefix(r.URL.Path, registryPath)
	if !ok {
		http.NotFound(w, r)
		return
	}
	f.mu.Lock()
	intercept := f.intercept
	f.mu.Unlock()
	if intercept != nil && intercept(w, r) {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()

	switch {
	case strings.HasPrefix(path, "manifests/"):
		ref := strings.TrimPrefix(path, "manifests/")
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			if ref == fixtureTag && f.uncertain {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			m, ok := f.manifests[ref]
			if !ok {
				http.NotFound(w, r)
				return
			}
			if accept := r.Header.Get("Accept"); !strings.Contains(accept, m.desc.MediaType) {
				w.WriteHeader(http.StatusNotAcceptable)
				return
			}
			w.Header().Set("Content-Type", m.desc.MediaType)
			w.Header().Set("Docker-Content-Digest", m.desc.Digest)
			w.Header().Set("Content-Length", strconv.Itoa(len(m.body)))
			if r.Method == http.MethodGet {
				w.Write(m.body)
			}
			return
		}
		if r.Method == http.MethodPut {
			body, err := io.ReadAll(r.Body)
			d := describe(body, r.Header.Get("Content-Type"))
			img, decodeErr := decodeImage(body, d)
			if err != nil || decodeErr != nil || (ref != fixtureTag && ref != d.Digest) {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			for _, blob := range img.Layers {
				if _, ok := f.blobs[blob.Digest]; !ok {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
			}
			if img.Config != nil && !bytes.Equal(f.blobs[img.Config.Digest], []byte("{}")) {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			for _, child := range img.Manifests {
				if m, ok := f.manifests[child.Digest]; !ok || !child.matches(m.desc) {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
			}
			f.puts[ref]++
			fault := ""
			if ref == fixtureTag {
				fault, f.rootFault = f.rootFault, ""
			}
			switch fault {
			case "reject":
				w.WriteHeader(http.StatusBadRequest)
				return
			case "timeout before publish":
				w.WriteHeader(http.StatusGatewayTimeout)
				return
			case "bad gateway before publish":
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			f.manifests[ref] = fixtureManifest{body, d}
			switch fault {
			case "lost":
				conn, _, err := http.NewResponseController(w).Hijack()
				if err == nil {
					conn.Close()
					return
				}
				w.WriteHeader(http.StatusGatewayTimeout)
			case "uncertain":
				f.uncertain = true
				w.WriteHeader(http.StatusGatewayTimeout)
			default:
				w.Header().Set("Docker-Content-Digest", d.Digest)
				w.WriteHeader(http.StatusCreated)
			}
			return
		}
	case path == "blobs/uploads/" && r.Method == http.MethodPost:
		f.next++
		w.Header().Set("Location", registryPath+"uploads/"+strconv.Itoa(f.next))
		w.WriteHeader(http.StatusAccepted)
		return
	case strings.HasPrefix(path, "uploads/"):
		data, err := io.ReadAll(r.Body)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if r.Method == http.MethodPatch {
			f.pending[path] = data
			w.Header().Set("Location", r.URL.RequestURI())
			w.WriteHeader(http.StatusAccepted)
			return
		}
		digest := r.URL.Query().Get("digest")
		if r.Method == http.MethodPut {
			data = append(f.pending[path], data...)
			if digest == describe(data, "").Digest {
				f.blobs[digest] = data
				delete(f.pending, path)
				w.WriteHeader(http.StatusCreated)
				return
			}
			w.WriteHeader(http.StatusBadRequest)
			return
		}
	case strings.HasPrefix(path, "blobs/"):
		digest := strings.TrimPrefix(path, "blobs/")
		if data, ok := f.blobs[digest]; ok {
			w.Header().Set("Docker-Content-Digest", digest)
			http.ServeContent(w, r, "blob", time.Time{}, bytes.NewReader(data))
			return
		}
	}
	http.NotFound(w, r)
}

func (f *fixtureRegistry) setIntercept(fn func(http.ResponseWriter, *http.Request) bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.intercept = fn
}

func (f *fixtureRegistry) root(t *testing.T) (fixtureManifest, image) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	m := f.manifests[fixtureTag]
	img, err := decodeImage(m.body, m.desc)
	if err != nil {
		t.Fatal(err)
	}
	return m, img
}

func (f *fixtureRegistry) seedSingle(t *testing.T, files map[string]string) (*committedState, image) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	cat := catalog{Version: 1, Revision: 1, Files: make(map[string]fileRecord)}
	for key, value := range files {
		b := []byte(value)
		d := describe(b, blobMedia)
		f.blobs[d.Digest] = b
		cat.Files[key] = fileRecord{d.Digest, d.Size}
	}
	layers, err := activeLayers(cat.Files)
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(cat)
	if err != nil {
		t.Fatal(err)
	}
	d := describe(body, catalogMedia)
	f.blobs[d.Digest], f.blobs[emptyConfig.Digest] = body, []byte("{}")
	img := manifest(indexArtifact, append([]descriptor{d}, layers...))
	b, d, err := encodeImage(img)
	if err != nil {
		t.Fatal(err)
	}
	f.manifests[fixtureTag] = fixtureManifest{b, d}
	return &committedState{catalog: cat, root: d.Digest}, img
}

func registryFor(t *testing.T, locator string) *registry {
	t.Helper()
	target, err := ParseTarget(locator)
	if err != nil {
		t.Fatal(err)
	}
	r := newRegistry(target)
	t.Cleanup(r.client.CloseIdleConnections)
	return r
}

func restFor(t *testing.T, locator string) restServer {
	t.Helper()
	s := newStore(registryFor(t, locator))
	t.Cleanup(func() {
		if err := s.close(); err != nil {
			t.Error(err)
		}
	})
	return restServer{store: s, secret: restSecret}
}

func restRequest(method, path, body string) *http.Request {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.SetBasicAuth("harbor", restSecret)
	r.Header.Set("Accept", restV2)
	return r
}

func restCall(t *testing.T, s restServer, method, path, body string, code int) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	s.ServeHTTP(w, restRequest(method, path, body))
	if w.Code != code {
		t.Fatalf("%s %s = %d, want %d. Body %q", method, path, w.Code, code, w.Body.String())
	}
	return w
}

func fileName(n int) string { return fmt.Sprintf("%064x", n) }

func TestTargetAndCredentialChain(t *testing.T) {
	t.Setenv("OCI_INSECURE_HTTP", "1")
	for _, tc := range []struct {
		raw, scheme, host, tag string
	}{
		{"plugin:oci://Example.COM:443/ns/repo:Tag_1", "https", "example.com:443", "Tag_1"},
		{"oci://127.0.0.1/a/b", "http", "127.0.0.1", "latest"},
		{"oci://localhost/a/b", "http", "localhost", "latest"},
		{"oci://[::1]:8080/a/b/c", "http", "[::1]:8080", "latest"},
		{"oci://127.0.0.2/a/b", "https", "127.0.0.2", "latest"},
	} {
		got, err := ParseTarget(tc.raw)
		if err != nil || got.origin.Scheme != tc.scheme || got.origin.Host != tc.host || got.tag != tc.tag {
			t.Errorf("target %q = %+v, %v", tc.raw, got, err)
		}
	}
	for _, raw := range []string{
		"https://example.org/a/b", "oci://user:secret@example.org/a/b", "oci://example.org/a",
		"oci://example.org/a/b?", "oci://example.org/a/b#hidden", "oci://example.org/a//b",
		"oci://example.org/a/../b", "oci://example.org/a/b:", "oci://example.org/a/b:..",
		"oci://example.org/a/b%2fc", "oci://example.org:99999/a/b", "oci://example.org/a/b\nc",
	} {
		if _, err := ParseTarget(raw); err == nil {
			t.Errorf("accepted invalid target %q", raw)
		}
	}

	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", dir)
	t.Setenv("PATH", dir)
	t.Setenv("DOCKER_CONFIG", dir)
	t.Setenv("OCI_USERNAME", "")
	t.Setenv("OCI_TOKEN", "environment")
	t.Setenv("OCI_PASSWORD", "")
	t.Setenv("CNB_TOKEN", "cnb-env")
	t.Setenv("CNB_TOKEN_USER_NAME", "custom-cnb")
	file := filepath.Join(dir, "token")
	writeFixtureFile(t, file, "file-secret\n", 0600)
	t.Setenv("OCI_TOKEN_FILE", file)
	cnb, _ := ParseTarget("oci://oci.cnb.cool/a/b")
	other, _ := ParseTarget("oci://registry.example.test/a/b")
	assertCredential(t, cnb, credential{"cnb", "file-secret"})
	assertCredential(t, other, credential{"token", "file-secret"})
	t.Setenv("OCI_USERNAME", "configured")
	assertCredential(t, cnb, credential{"configured", "file-secret"})

	link := filepath.Join(dir, "link")
	if err := os.Symlink(file, link); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(dir, "fifo")
	if err := syscall.Mkfifo(fifo, 0600); err != nil {
		t.Fatal(err)
	}
	public := filepath.Join(dir, "public")
	writeFixtureFile(t, public, "public", 0644)
	tooBig := filepath.Join(dir, "big")
	writeFixtureFile(t, tooBig, strings.Repeat("x", tokenFileLimit+1), 0600)
	executable := filepath.Join(dir, "executable")
	writeFixtureFile(t, executable, "fixture", 0700)
	for _, path := range []string{link, fifo, public, tooBig, executable, "token", dir + "/../" + filepath.Base(dir) + "/token"} {
		t.Setenv("OCI_TOKEN_FILE", path)
		if _, err := resolveCredentials(t.Context(), other); err == nil || strings.Contains(err.Error(), path) {
			t.Errorf("expected safe token file error for %s, got %v", filepath.Base(path), err)
		}
	}

	t.Setenv("OCI_TOKEN_FILE", "")
	t.Setenv("OCI_USERNAME", "")
	assertCredential(t, cnb, credential{"cnb", "environment"})
	t.Setenv("OCI_TOKEN", "")
	t.Setenv("OCI_PASSWORD", "password")
	assertCredential(t, other, credential{"token", "password"})
	t.Setenv("OCI_PASSWORD", "")
	assertCredential(t, cnb, credential{"custom-cnb", "cnb-env"})
	assertCredential(t, other, credential{})
	t.Setenv("CNB_TOKEN", "")

	writeFixtureFile(t, filepath.Join(dir, "git"), `#!/bin/sh
[ "$GIT_TERMINAL_PROMPT" = 0 ] || exit 1
[ "$1 $2 $3 $4" = "-c core.askPass= credential fill" ] || exit 1
read -r protocol
read -r host
[ "$protocol" = "protocol=https" ] || exit 1
[ "$host" = "host=cnb.cool" ] || exit 1
printf 'protocol=https\nhost=cnb.cool\nusername=parent\npassword=git-secret\n'
`, 0700)
	writeFixtureFile(t, filepath.Join(dir, "config.json"), `{"auths":{"oci.cnb.cool":{"auth":"ZG9ja2VyOnNlY3JldA=="},"unrelated.test":{"auth":"bm90OnVzZWQ="}}}`, 0600)
	assertCredential(t, cnb, credential{"parent", "git-secret"})
	assertCredential(t, other, credential{})
	if err := os.Remove(filepath.Join(dir, "git")); err != nil {
		t.Fatal(err)
	}
	assertCredential(t, cnb, credential{"docker", "secret"})

	cnbDir := filepath.Join(dir, ".cnb")
	if err := os.Mkdir(cnbDir, 0700); err != nil {
		t.Fatal(err)
	}
	cnbToken := filepath.Join(cnbDir, "token")
	writeFixtureFile(t, cnbToken, fmt.Sprintf(`{"auths":{"cnb.cool":{"username":"cnb","token":"expiring","expires_at":%q}}}`,
		time.Now().Add(time.Minute).Format(time.RFC3339)), 0600)
	if err := os.Remove(filepath.Join(dir, "config.json")); err != nil {
		t.Fatal(err)
	}
	writeFixtureFile(t, filepath.Join(dir, "cnb"), `#!/bin/sh
[ "$*" = "status --host cnb.cool" ] || exit 1
printf '%s\n' '{"auths":{"cnb.cool":{"auth":"Y25iOnJlZnJlc2hlZA=="}}}' > "$HOME/.cnb/token"
`, 0700)
	assertCredential(t, other, credential{})
	assertCredential(t, cnb, credential{"cnb", "refreshed"})
}

func writeFixtureFile(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

func assertCredential(t *testing.T, target target, want credential) {
	t.Helper()
	if got, err := resolveCredentials(t.Context(), target); got != want || err != nil {
		t.Fatalf("credential for %s = %+v, %v, want %+v", target.origin.Host, got, err, want)
	}
}

func TestBearerAuthRefreshAndScope(t *testing.T) {
	t.Setenv("OCI_TOKEN_FILE", "")
	t.Setenv("OCI_TOKEN", "registry-secret")
	t.Setenv("OCI_USERNAME", "registry-user")
	var calls, generation atomic.Int64
	generation.Store(1)
	realm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		user, password, _ := r.BasicAuth()
		if user != "registry-user" || password != "registry-secret" ||
			r.URL.Query().Get("scope") != "repository:test/backup:pull,push" ||
			r.URL.Query().Get("service") != "test,service" || r.URL.Query().Get("keep") != "yes" {
			t.Error("Bearer token request lost its scope, service, query or Basic credentials")
		}
		fmt.Fprintf(w, `{"access_token":"bearer-%d"}`, generation.Load())
	}))
	defer realm.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == fmt.Sprintf("Bearer bearer-%d", generation.Load()) {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Basic realm="x,y", Bearer realm="%s?keep=yes",service="test,service"`, realm.URL))
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer origin.Close()
	r := registryFor(t, "oci://"+strings.TrimPrefix(origin.URL, "http://")+"/test/backup")
	check := func() {
		t.Helper()
		if _, _, err := r.getManifest(t.Context(), fixtureTag); !errors.Is(err, errNotFound) {
			t.Errorf("registry request = %v", err)
		}
	}
	check()
	check()
	if got := calls.Load(); got != 1 {
		t.Fatalf("token exchange repeated %d times", got)
	}
	generation.Store(2)
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(check)
	}
	wg.Wait()
	if got := calls.Load(); got != 2 {
		t.Fatalf("concurrent 401 caused %d total token exchanges, want 2", got)
	}

	secure, err := ParseTarget("oci://registry.example.test/test/backup")
	if err != nil {
		t.Fatal(err)
	}
	reg := newRegistry(secure)
	if _, err := reg.bearerToken(t.Context(), map[string]string{"realm": realm.URL + "?private=secret"}, nil); err == nil ||
		strings.Contains(err.Error(), "private") || calls.Load() != 2 {
		t.Fatalf("insecure Bearer realm was reached or leaked: %v", err)
	}
}

func TestPresignedRedirectAndFileReplay(t *testing.T) {
	t.Setenv("OCI_TOKEN_FILE", "")
	t.Setenv("OCI_TOKEN", "registry-secret")
	t.Setenv("OCI_INSECURE_HTTP", "1")
	const signed = "sig=%2f%2B+&empty=&ordered=z"
	data := strings.Repeat("encrypted pack\n", 1024)
	d := describe([]byte(data), blobMedia)
	file := filepath.Join(t.TempDir(), "pack")
	writeFixtureFile(t, file, data, 0600)
	var puts atomic.Int64
	var breakDownload atomic.Bool
	cos := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, h := range []string{"Authorization", "Cookie", "Referer"} {
			if r.Header.Get(h) != "" {
				t.Errorf("%s leaked on object-store request", h)
			}
		}
		switch r.Method {
		case http.MethodPut:
			puts.Add(1)
			b, err := io.ReadAll(r.Body)
			if err != nil || string(b) != data || r.ContentLength != d.Size || r.URL.RawQuery != signed+"&digest="+d.Digest {
				t.Error("redirected PUT lost file contents, length or opaque query")
			}
			if r.URL.Path == "/cross-location" {
				w.Header().Set("Location", "/final?"+r.URL.RawQuery)
				w.WriteHeader(http.StatusTemporaryRedirect)
				return
			}
			w.WriteHeader(http.StatusCreated)
		case http.MethodGet:
			if r.URL.RawQuery != signed || r.Header.Get("Range") != "bytes=1-3" {
				t.Error("redirected GET lost opaque query or requested range")
			}
			if breakDownload.Load() {
				w.Header().Set("Location", "ftp://example.test/download?"+signed)
				w.WriteHeader(http.StatusTemporaryRedirect)
				return
			}
			w.Header().Set("Content-Range", fmt.Sprintf("bytes 1-3/%d", d.Size))
			w.WriteHeader(http.StatusPartialContent)
			fmt.Fprint(w, data[1:4])
		default:
			t.Errorf("unexpected object-store method %s", r.Method)
		}
	}))
	defer cos.Close()
	var crossLocation atomic.Bool
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" {
			t.Error("origin did not get registry credentials")
		}
		switch r.Method {
		case http.MethodHead:
			w.WriteHeader(http.StatusNotFound)
		case http.MethodPost:
			location := "/upload?" + signed
			if crossLocation.Load() {
				location = cos.URL + "/cross-location?" + signed
			}
			w.Header().Set("Location", location)
			w.WriteHeader(http.StatusAccepted)
		case http.MethodPut:
			b, err := io.ReadAll(r.Body)
			if err != nil || string(b) != data || r.URL.RawQuery != signed+"&digest="+d.Digest {
				t.Error("registry PUT lost file contents or opaque query")
			}
			w.Header().Set("Location", cos.URL+"/final?"+r.URL.RawQuery)
			w.WriteHeader(http.StatusTemporaryRedirect)
		case http.MethodGet:
			w.Header().Set("Location", cos.URL+"/download?"+signed)
			w.WriteHeader(http.StatusFound)
		}
	}))
	defer origin.Close()
	r := registryFor(t, "oci://"+strings.TrimPrefix(origin.URL, "http://")+"/test/backup")
	for _, cross := range []bool{false, true} {
		crossLocation.Store(cross)
		if err := r.ensureBlob(t.Context(), d.Digest, fileBody(file, d.Size)); err != nil {
			t.Fatal(err)
		}
	}
	if got := puts.Load(); got != 3 {
		t.Fatalf("object store received %d writes, want three", got)
	}
	headers := http.Header{"Cookie": {"session=private"}, "Range": {"bytes=1-3"}}
	resp, err := r.request(t.Context(), http.MethodGet, r.endpoint("blobs/"+d.Digest), headers, requestBody{})
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || string(got) != data[1:4] || resp.StatusCode != http.StatusPartialContent {
		t.Fatalf("unexpected signed blob response: HTTP %d, %q, %v", resp.StatusCode, got, err)
	}
	breakDownload.Store(true)
	if _, err := r.request(t.Context(), http.MethodGet, r.endpoint("blobs/"+d.Digest), headers, requestBody{}); err == nil ||
		strings.Contains(err.Error(), "sig=") || strings.Contains(err.Error(), "%2B") {
		t.Fatalf("signed query was exposed or unsafe redirect was followed: %v", err)
	}

	secure, _ := url.Parse("https://registry.example.test/blobs")
	insecure, _ := url.Parse(cos.URL + "/upload?" + signed)
	if r.allowURL(insecure, secure) {
		t.Error("HTTPS to HTTP downgrade was permitted")
	}
	bad, _ := url.Parse("http://example.org/upload")
	if r.allowURL(bad, &r.origin) {
		t.Error("public HTTP URL was permitted")
	}
}

func TestChunkedUploadFallback(t *testing.T) {
	f, locator := newFixture(t)
	data := []byte("fallback pack contents")
	d := describe(data, blobMedia)
	var rejects, patches, closes atomic.Int32
	f.setIntercept(func(w http.ResponseWriter, r *http.Request) bool {
		if !strings.HasPrefix(r.URL.Path, registryPath+"uploads/") {
			return false
		}
		switch r.Method {
		case http.MethodPut:
			if r.ContentLength != 0 {
				rejects.Add(1)
				w.WriteHeader(http.StatusMethodNotAllowed)
				return true
			}
			closes.Add(1)
		case http.MethodPatch:
			patches.Add(1)
			if got := r.Header.Get("Content-Range"); got != fmt.Sprintf("0-%d", len(data)-1) {
				t.Errorf("PATCH Content-Range = %q", got)
			}
		}
		return false
	})
	r := registryFor(t, locator)
	file := filepath.Join(t.TempDir(), "pack")
	writeFixtureFile(t, file, string(data), 0600)
	if err := r.ensureBlob(t.Context(), d.Digest, fileBody(file, d.Size)); err != nil {
		t.Fatal(err)
	}
	if rejects.Load() != 1 || patches.Load() != 1 || closes.Load() != 1 {
		t.Fatal("expected monolithic PUT, PATCH, and empty closing PUT")
	}
}

func TestRESTInitializationAndCorruption(t *testing.T) {
	f, locator := newFixture(t)
	s := restFor(t, locator)
	unauthorized := restRequest(http.MethodHead, "/config", "")
	unauthorized.SetBasicAuth("harbor", "wrong")
	w := httptest.NewRecorder()
	s.ServeHTTP(w, unauthorized)
	if w.Code != http.StatusUnauthorized || w.Header().Get("WWW-Authenticate") == "" {
		t.Fatal("missing loopback authentication challenge")
	}
	restCall(t, s, http.MethodHead, "/config", "", 404)
	t.Run("redirected root 404", func(t *testing.T) {
		f, locator := newFixture(t)
		f.setIntercept(func(w http.ResponseWriter, r *http.Request) bool {
			if r.URL.Path == registryPath+"manifests/"+fixtureTag {
				http.Redirect(w, r, registryPath+"missing", http.StatusFound)
				return true
			}
			return false
		})
		restCall(t, restFor(t, locator), http.MethodHead, "/config", "", 500)
	})
	for _, path := range []string{"/data", "/data/../config", "/data/a", "/data//", "/data/" + strings.Repeat("Z", 64), "/%63onfig", "/config?x=1", "/other/"} {
		restCall(t, s, http.MethodGet, path, "", 404)
	}
	restCall(t, s, http.MethodPost, "/?create=true", "", 200)
	restCall(t, s, http.MethodPost, "/?create=true", "", 200)
	key := "/keys/" + fileName(1)
	restCall(t, s, http.MethodPost, key, "abandoned key", 200)
	restCall(t, s, http.MethodHead, key, "", 200)
	restCall(t, s, http.MethodHead, "/config", "", 404)
	if _, _, err := s.store.registry.getManifest(t.Context(), fixtureTag); !errors.Is(err, errNotFound) {
		t.Fatalf("provisional create published a root: %v", err)
	}
	// A fresh invocation can retry init and sees only the keys saved by it.
	s = restFor(t, locator)
	restCall(t, s, http.MethodHead, "/config", "", 404)
	restCall(t, s, http.MethodHead, key, "", 404)
	restCall(t, s, http.MethodPost, "/?create=true", "", 200)
	restCall(t, s, http.MethodPost, key, "retry key", 200)
	w = restCall(t, s, http.MethodGet, "/data/", "", 200)
	if w.Header().Get("Content-Type") != restV2 || w.Body.String() != "[]\n" {
		t.Fatalf("empty v2 list: %s %s", w.Header().Get("Content-Type"), w.Body.String())
	}
	restCall(t, s, http.MethodPost, "/config", "config blob", 200)
	state, err := s.store.snapshot()
	root, img := f.root(t)
	if err != nil || state.catalog.Revision != 1 || state.root != root.desc.Digest || len(img.Layers) != 3 {
		t.Fatalf("first published root did not include config and key: %+v, %v", state, err)
	}
	reopened := restFor(t, locator)
	if got := restCall(t, reopened, http.MethodGet, key, "", 200).Body.String(); got != "retry key" {
		t.Fatalf("committed key = %q", got)
	}
	w = restCall(t, s, http.MethodHead, "/config", "", 200)
	if w.Header().Get("Content-Length") != "11" {
		t.Fatal("config HEAD did not report its size")
	}
	tooLarge := restRequest(http.MethodPost, "/index/"+fileName(1), "")
	tooLarge.ContentLength = maxUpload + 1
	w = httptest.NewRecorder()
	s.ServeHTTP(w, tooLarge)
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversize upload code = %d", w.Code)
	}

	for _, fault := range []string{"root bytes", "bad root digest", "catalog missing", "catalog bytes", "catalog size", "config missing", "config bytes", "config record missing", "empty root"} {
		t.Run(fault, func(t *testing.T) {
			f, locator := newFixture(t)
			files := map[string]string{"config": "config", "data/" + fileName(1): "pack"}
			if fault == "config record missing" {
				delete(files, "config")
			}
			if fault == "empty root" {
				clear(files)
			}
			state, img := f.seedSingle(t, files)
			f.mu.Lock()
			m := f.manifests[fixtureTag]
			switch fault {
			case "root bytes":
				m.body = []byte("broken root")
				m.desc = describe(m.body, imageManifest)
			case "bad root digest":
				m.desc.Digest = describe([]byte("alias"), "").Digest
			case "catalog missing":
				delete(f.blobs, img.Layers[0].Digest)
			case "catalog bytes":
				f.blobs[img.Layers[0].Digest] = bytes.Repeat([]byte("x"), int(img.Layers[0].Size))
			case "catalog size":
				img.Layers[0].Size++
				m.body, m.desc, _ = encodeImage(img)
			case "config missing":
				delete(f.blobs, state.catalog.Files["config"].Digest)
			case "config bytes":
				f.blobs[state.catalog.Files["config"].Digest] = []byte("xxxxxx")
			}
			f.manifests[fixtureTag] = m
			f.mu.Unlock()

			s := restFor(t, locator)
			restCall(t, s, http.MethodHead, "/config", "", 500)
			restCall(t, s, http.MethodPost, "/?create=true", "", 500)
			restCall(t, s, http.MethodPost, "/config", "replace", 500)
		})
	}
}

func TestShardUpgradeCacheAndShrink(t *testing.T) {
	f, locator := newFixture(t)
	files := map[string]string{"config": "config blob"}
	for i := range 499 {
		files["data/"+fileName(i)] = fmt.Sprintf("pack-%d", i)
	}
	f.seedSingle(t, files)
	s := restFor(t, locator)
	restCall(t, s, http.MethodHead, "/config", "", 200)
	key := "/data/" + fileName(501)
	restCall(t, s, http.MethodPost, key, "threshold pack", 200)
	m, img := f.root(t)
	if m.desc.MediaType != imageIndex || img.ArtifactType != rootArtifact || len(img.Manifests) != 3 {
		t.Fatalf("sharded root: %+v", img)
	}
	f.mu.Lock()
	children := make([]fixtureManifest, 0, 3)
	for _, child := range img.Manifests {
		children = append(children, f.manifests[child.Digest])
	}
	f.mu.Unlock()
	counts := []int{1, 500, 1}
	var active []string
	for i, child := range children {
		sub, err := decodeImage(child.body, child.desc)
		if err != nil || !img.Manifests[i].matches(describe(child.body, imageManifest)) || len(sub.Layers) != counts[i] {
			t.Fatalf("unexpected child %d: %v", i, err)
		}
		if i == 0 {
			if sub.ArtifactType != catalogMedia || sub.Layers[0].MediaType != catalogMedia {
				t.Fatal("invalid catalog manifest")
			}
			continue
		}
		if sub.ArtifactType != shardArtifact {
			t.Fatal("invalid shard artifact")
		}
		for _, blob := range sub.Layers {
			active = append(active, blob.Digest)
		}
	}
	if !slices.IsSorted(active) || len(slices.Compact(slices.Clone(active))) != 501 {
		t.Fatal("shards did not contain 501 sorted unique active blobs")
	}

	loaded := restFor(t, locator)
	restCall(t, loaded, http.MethodHead, "/config", "", 200)
	alias := "/index/" + fileName(1)
	restCall(t, loaded, http.MethodPost, alias, "threshold pack", 200)
	_, next := f.root(t)
	f.mu.Lock()
	cached := next.Manifests[1] == img.Manifests[1] && next.Manifests[2] == img.Manifests[2] &&
		f.puts[next.Manifests[1].Digest] == 1 && f.puts[next.Manifests[2].Digest] == 1
	f.mu.Unlock()
	if !cached || next.Manifests[0] == img.Manifests[0] {
		t.Fatal("catalog change did not reuse the unchanged shards")
	}
	restCall(t, loaded, http.MethodDelete, key, "", 200)
	_, stillSharded := f.root(t)
	if stillSharded.MediaType != imageIndex {
		t.Fatal("deleting one alias discarded a still-active blob")
	}
	restCall(t, loaded, http.MethodDelete, alias, "", 200)
	_, shrunk := f.root(t)
	if shrunk.MediaType != imageManifest || shrunk.ArtifactType != indexArtifact || len(shrunk.Layers) != 501 {
		t.Fatalf("shrunken root had media %s and %d layers", shrunk.MediaType, len(shrunk.Layers))
	}
	restCall(t, restFor(t, locator), http.MethodHead, "/config", "", 200)

	for _, corrupt := range []string{"child digest", "child size", "child missing"} {
		t.Run(corrupt, func(t *testing.T) {
			f.mu.Lock()
			corruptIndex := img
			corruptIndex.Manifests = slices.Clone(img.Manifests)
			child := &corruptIndex.Manifests[1]
			switch corrupt {
			case "child digest":
				f.manifests[child.Digest] = children[2]
			case "child size":
				child.Size++
			case "child missing":
				delete(f.manifests, child.Digest)
			}
			body, d, err := encodeImage(corruptIndex)
			f.manifests[fixtureTag] = fixtureManifest{body, d}
			f.mu.Unlock()
			if err != nil {
				t.Fatal(err)
			}
			restCall(t, restFor(t, locator), http.MethodHead, "/config", "", 500)
			f.mu.Lock()
			f.manifests[img.Manifests[1].Digest] = children[1]
			f.mu.Unlock()
		})
	}
}

func TestGroupCommitRollbackLostResponseAndConflict(t *testing.T) {
	f, locator := newFixture(t)
	deleted := "locks/" + fileName(1)
	failed := "data/" + fileName(2)
	seed, _ := f.seedSingle(t, map[string]string{"config": "config", deleted: "restic lock"})
	s := restFor(t, locator)
	restCall(t, s, http.MethodHead, "/config", "", 200)

	rejectedPack := []byte("orphan after failed commit")
	d := describe(rejectedPack, blobMedia)
	f.mu.Lock()
	f.blobs[d.Digest] = rejectedPack
	f.rootFault = "reject"
	f.mu.Unlock()
	remove := mutation{key: deleted, remove: true, result: make(chan error, 1)}
	add := mutation{key: failed, file: fileRecord{d.Digest, d.Size}, result: make(chan error, 1)}
	s.store.writes <- remove
	s.store.writes <- add
	for _, result := range []chan error{remove.result, add.result} {
		if err := <-result; err == nil || !strings.Contains(err.Error(), "HTTP 400") {
			t.Fatalf("failed batch result = %v", err)
		}
	}
	f.mu.Lock()
	puts := f.puts[fixtureTag]
	f.rootFault = "lost"
	f.mu.Unlock()
	if puts != 1 {
		t.Fatalf("two mutations attempted %d root writes, want one", puts)
	}
	if got := s.store.state.Load(); got.root != seed.root || got.catalog.Revision != 1 {
		t.Fatalf("failed commit changed local state: %+v", got)
	}
	restCall(t, s, http.MethodHead, "/"+deleted, "", 200)
	restCall(t, s, http.MethodHead, "/"+failed, "", 404)
	good := "/data/" + fileName(3)
	restCall(t, s, http.MethodPost, good, "a committed pack", 200)
	remote, _ := f.root(t)
	state, _ := s.store.snapshot()
	if state.root != remote.desc.Digest || state.catalog.Revision != 2 || len(state.catalog.Files) != 3 {
		t.Fatalf("lost PUT was not recovered by digest: %+v", state)
	}
	restCall(t, s, http.MethodHead, "/"+deleted, "", 200)
	restCall(t, s, http.MethodHead, "/"+failed, "", 404)
	restCall(t, s, http.MethodHead, good, "", 200)

	writer := restFor(t, locator)
	restCall(t, writer, http.MethodDelete, "/"+deleted, "", 200)
	advanced, _ := f.root(t)
	restCall(t, s, http.MethodPost, "/index/"+fileName(9), "stale write", 409)
	restCall(t, s, http.MethodDelete, "/"+deleted, "", 409)
	after, _ := f.root(t)
	if after.desc.Digest != advanced.desc.Digest {
		t.Fatal("stale process overwrote the other writer's root")
	}
}

func TestUnresolvedRootBlocksLaterWrites(t *testing.T) {
	for _, fault := range []string{"timeout before publish", "bad gateway before publish"} {
		t.Run(fault, func(t *testing.T) {
			f, locator := newFixture(t)
			seed, _ := f.seedSingle(t, map[string]string{"config": "config"})
			f.mu.Lock()
			f.rootFault = fault
			f.mu.Unlock()
			s := newStore(registryFor(t, locator))
			t.Cleanup(func() {
				if err := s.close(); !errors.Is(err, errUncertain) {
					t.Errorf("shutdown error = %v, want unresolved write", err)
				}
			})
			rest := restServer{store: s, secret: restSecret}
			first, later := "/data/"+fileName(1), "/data/"+fileName(2)
			restCall(t, rest, http.MethodPost, first, "pending pack", 500)
			if !s.unresolved.Load() {
				t.Error("store did not mark the root write unresolved")
			}
			restCall(t, rest, http.MethodPost, later, "later pack", 500)
			restCall(t, rest, http.MethodDelete, first, "", 500)
			restCall(t, rest, http.MethodHead, first, "", 404)
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.puts[fixtureTag] != 1 || f.manifests[fixtureTag].desc.Digest != seed.root {
				t.Fatal("a subsequent mutation reached the root tag after an ambiguous PUT")
			}
			if _, uploaded := f.blobs[describe([]byte("later pack"), blobMedia).Digest]; uploaded {
				t.Fatal("a subsequent upload reached the registry after an ambiguous PUT")
			}
		})
	}
}

func TestRangesAndListV2(t *testing.T) {
	f, locator := newFixture(t)
	name := fileName(1)
	const pack = "0123456789abcdef"
	digest := describe([]byte(pack), blobMedia).Digest
	f.seedSingle(t, map[string]string{"config": "config", "data/" + name: pack})
	var ignore, malformed atomic.Bool
	wantRange := atomic.Value{}
	wantRange.Store("bytes=3-7")
	f.setIntercept(func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method != http.MethodGet || r.URL.Path != registryPath+"blobs/"+digest {
			return false
		}
		if got := r.Header.Get("Range"); got != wantRange.Load().(string) {
			t.Errorf("OCI Range = %q, want %q", got, wantRange.Load())
		}
		if malformed.Load() {
			w.Header().Set("Content-Range", "bytes 0-4/16")
			w.WriteHeader(http.StatusPartialContent)
			fmt.Fprint(w, "01234")
			return true
		}
		if ignore.Load() {
			fmt.Fprint(w, pack)
			return true
		}
		return false
	})
	s := restFor(t, locator)
	path := "/data/" + name
	w := restCall(t, s, http.MethodGet, "/data/", "", 200)
	var entries []listEntry
	if w.Header().Get("Content-Type") != restV2 || json.Unmarshal(w.Body.Bytes(), &entries) != nil ||
		!slices.Equal(entries, []listEntry{{name, int64(len(pack))}}) {
		t.Fatalf("unexpected v2 list: %s", w.Body.String())
	}
	v1 := restRequest(http.MethodGet, "/data/", "")
	v1.Header.Del("Accept")
	w = httptest.NewRecorder()
	s.ServeHTTP(w, v1)
	if w.Header().Get("Content-Type") != restV1 || w.Body.String() != fmt.Sprintf("[%q]\n", name) {
		t.Fatalf("unexpected default list: %s", w.Body.String())
	}
	check := func(header, contentRange, body string, code int) {
		t.Helper()
		req := restRequest(http.MethodGet, path, "")
		req.Header.Set("Range", header)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, req)
		if w.Code != code || w.Header().Get("Content-Range") != contentRange {
			t.Fatalf("Range %q returned %d %q: %q", header, w.Code, w.Header().Get("Content-Range"), w.Body.String())
		}
		if code == 206 && (w.Body.String() != body || w.Header().Get("Content-Length") != strconv.Itoa(len(body))) {
			t.Fatalf("wrong slice or length: %q %s", w.Body.String(), w.Header().Get("Content-Length"))
		}
	}
	check("bytes=3-7", "bytes 3-7/16", "34567", 206)
	ignore.Store(true)
	check("bytes=3-7", "bytes 3-7/16", "34567", 206)
	wantRange.Store("bytes=8-")
	check("bytes=8-", "bytes 8-15/16", "89abcdef", 206)
	wantRange.Store("bytes=-3")
	check("bytes=-3", "bytes 13-15/16", "def", 206)
	check("bytes=16-20", "bytes */16", "", 416)
	check("bytes=0-1,3-4", "bytes */16", "", 416)
	malformed.Store(true)
	wantRange.Store("bytes=3-7")
	check("bytes=3-7", "", "", 500)
}

type runningCLI struct {
	url    *url.URL
	stdin  *io.PipeWriter
	exited chan struct{}
	code   int
	stderr bytes.Buffer
}

func startCLI(t *testing.T, locator string) *runningCLI {
	t.Helper()
	stdin, inWrite := io.Pipe()
	outRead, stdout := io.Pipe()
	c := &runningCLI{stdin: inWrite, exited: make(chan struct{})}
	go func() {
		defer close(c.exited)
		defer stdin.Close()
		defer stdout.Close()
		c.code = RunCLI([]string{"serve", "--target", locator}, stdin, stdout, &c.stderr)
	}()
	t.Cleanup(func() {
		inWrite.Close()
		outRead.Close()
		select {
		case <-c.exited:
		case <-time.After(5 * time.Second):
			t.Error("plugin did not exit after stdin EOF")
		}
	})
	scanner := bufio.NewReader(outRead)
	line, err := scanner.ReadBytes('\n')
	if err != nil {
		t.Fatalf("handshake: %v", err)
	}
	var handshake struct {
		Version int    `json:"version"`
		URL     string `json:"rest_url"`
	}
	if err := json.Unmarshal(line, &handshake); err != nil || handshake.Version != 1 {
		t.Fatalf("invalid OCI handshake: %v", err)
	}
	c.url, err = url.Parse(handshake.URL)
	if err != nil || c.url.Scheme != "http" || c.url.Hostname() != "127.0.0.1" || c.url.User.Username() != "harbor" ||
		c.url.Port() == "" || c.url.Port() == "0" || c.url.Path != "/" {
		t.Fatal("invalid handshake address")
	}
	if password, _ := c.url.User.Password(); !hexID.MatchString(password) {
		t.Fatal("handshake password is not 32 bytes encoded as hex")
	}
	go func() {
		if n, _ := io.Copy(io.Discard, scanner); n != 0 {
			t.Error("plugin wrote beyond the handshake on stdout")
		}
	}()
	return c
}

func (c *runningCLI) wait(t *testing.T, code int) {
	t.Helper()
	select {
	case <-c.exited:
		if c.code != code {
			t.Fatalf("plugin exited with code %d, want %d: %s", c.code, code, c.stderr.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("plugin did not complete graceful shutdown")
	}
}

func (c *runningCLI) call(ctx context.Context, method, path, body string) (int, error) {
	u := c.url.ResolveReference(&url.URL{Path: path})
	req, err := http.NewRequestWithContext(ctx, method, u.String(), strings.NewReader(body))
	if err != nil {
		return 0, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	_, err = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode, err
}

func TestCLIGracefulShutdown(t *testing.T) {
	for _, uncertain := range []bool{false, true} {
		t.Run(fmt.Sprintf("uncertain_commit=%v", uncertain), func(t *testing.T) {
			f, locator := newFixture(t)
			f.seedSingle(t, map[string]string{"config": "config"})
			if uncertain {
				f.mu.Lock()
				f.rootFault = "uncertain"
				f.mu.Unlock()
			}
			entered, release := make(chan struct{}), make(chan struct{})
			var releaseOnce sync.Once
			resume := func() { releaseOnce.Do(func() { close(release) }) }
			f.setIntercept(func(_ http.ResponseWriter, r *http.Request) bool {
				if r.Method == http.MethodPut && r.URL.Path == registryPath+"manifests/"+fixtureTag {
					close(entered)
					<-release
				}
				return false
			})
			tmpDir := t.TempDir()
			t.Setenv("TMPDIR", tmpDir)
			c := startCLI(t, "plugin:"+locator)
			defer resume()

			requestDone := make(chan error, 1)
			go func() {
				got, err := c.call(t.Context(), http.MethodPost, "/data/"+fileName(1), "pack")
				want := http.StatusOK
				if uncertain {
					want = http.StatusInternalServerError
				}
				if err == nil && got != want {
					err = fmt.Errorf("in-flight request returned %d, want %d", got, want)
				}
				requestDone <- err
			}()
			select {
			case <-entered:
			case err := <-requestDone:
				t.Fatalf("request exited before root PUT: %v", err)
			case <-time.After(5 * time.Second):
				t.Fatal("did not reach root PUT")
			}
			staged, err := os.ReadDir(tmpDir)
			if err != nil || len(staged) != 1 {
				t.Fatalf("expected a staged upload, found %d, %v", len(staged), err)
			}
			info, err := staged[0].Info()
			if err != nil || info.Mode().Perm() != 0600 || info.Size() != 4 {
				t.Fatal("upload did not use a private staged file")
			}
			c.stdin.Close()
			select {
			case err := <-requestDone:
				t.Fatalf("restic got an early result while the root write was blocked: %v", err)
			case <-c.exited:
				t.Fatal("plugin exited while a root write was in flight")
			case <-time.After(35 * time.Millisecond):
			}
			resume()
			if err := <-requestDone; err != nil {
				t.Fatal(err)
			}
			if uncertain {
				c.wait(t, 1)
				if !strings.Contains(c.stderr.String(), errUncertain.Error()) {
					t.Fatal("plugin did not report the unresolved root write")
				}
			} else {
				c.wait(t, 0)
			}
			staged, err = os.ReadDir(tmpDir)
			if err != nil || len(staged) != 0 {
				t.Fatal("staged upload was not cleaned up")
			}
		})
	}
}

func TestRealResticSmoke(t *testing.T) {
	restic, err := exec.LookPath("restic")
	if err != nil {
		t.Skip("restic is not on PATH")
	}
	f, locator := newFixture(t)
	dir := t.TempDir()
	source := filepath.Join(dir, "source")
	if err := os.Mkdir(source, 0700); err != nil {
		t.Fatal(err)
	}
	payload := strings.Repeat("restic over OCI\n", 8192)
	writeFixtureFile(t, filepath.Join(source, "message.txt"), payload, 0600)
	password := filepath.Join(dir, "password")
	writeFixtureFile(t, password, "fixture-only repository password\n", 0600)
	repoFile := filepath.Join(dir, "repository")
	for _, args := range [][]string{
		{"init"},
		{"backup", source},
		{"backup", source},
		{"forget", "--dry-run", "--prune", "--no-lock", "--keep-last", "1"},
		{"check", "--read-data"},
		{"--no-lock", "restore", "latest", "--target", filepath.Join(dir, "restored")},
	} {
		f.mu.Lock()
		rootWrites := f.puts[fixtureTag]
		f.mu.Unlock()
		c := startCLI(t, locator)
		writeFixtureFile(t, repoFile, "rest:"+c.url.String()+"\n", 0600)
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		cmd := exec.CommandContext(ctx, restic, args...)
		cmd.Dir = dir
		for _, env := range os.Environ() {
			if !strings.HasPrefix(env, "RESTIC_") {
				cmd.Env = append(cmd.Env, env)
			}
		}
		cmd.Env = append(cmd.Env, "RESTIC_PASSWORD_FILE="+password, "RESTIC_REPOSITORY_FILE="+repoFile,
			"RESTIC_CACHE_DIR="+filepath.Join(dir, "cache"))
		out, err := cmd.CombinedOutput()
		cancel()
		c.stdin.Close()
		c.wait(t, 0)
		if err != nil {
			secret, _ := c.url.User.Password()
			t.Fatalf("restic %v: %v\n%s", args, err, strings.ReplaceAll(string(out), secret, "[redacted]"))
		}
		if args[0] == "forget" {
			f.mu.Lock()
			changed := f.puts[fixtureTag] != rootWrites
			f.mu.Unlock()
			if changed {
				t.Fatal("restic dry-run forget wrote to the repository")
			}
		}
	}
	restored := filepath.Join(dir, "restored", source, "message.txt")
	data, err := os.ReadFile(restored)
	if err != nil || string(data) != payload {
		t.Fatalf("restic restore did not reproduce the input: %v", err)
	}
}
