package ociplugin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

const registryTimeout = 5 * time.Minute

var errRegistryTransport = errors.New("OCI HTTP request failed")

type registry struct {
	target
	client *http.Client

	authOnce sync.Once
	creds    credential
	authErr  error

	tokenMu sync.Mutex
	token   *string
}

func newRegistry(t target) *registry {
	r := &registry{target: t}
	transport := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: time.Second,
		DisableCompression:    true,
		ResponseHeaderTimeout: 30 * time.Second,
	}
	r.client = &http.Client{
		Transport: transport, Timeout: registryTimeout, CheckRedirect: r.checkRedirect,
	}
	return r
}

func (r *registry) checkRedirect(req *http.Request, via []*http.Request) error {
	previous := via[len(via)-1]
	if len(via) >= 10 || !r.allowURL(req.URL, previous.URL) || req.Method != previous.Method {
		return errors.New("unsafe OCI redirect")
	}
	// Go may copy the first request's headers again on subsequent redirects.
	for _, prior := range via {
		if !sameOrigin(req.URL, prior.URL) {
			req.Header.Del("Authorization")
			req.Header.Del("Cookie")
			break
		}
	}
	req.Header.Del("Referer")
	return nil
}

func (r *registry) request(ctx context.Context, method string, u *url.URL, h http.Header, body requestBody) (*http.Response, error) {
	origin := sameOrigin(u, &r.origin)
	var token *string
	if origin {
		r.authOnce.Do(func() {
			r.creds, r.authErr = resolveCredentials(ctx, r.target)
		})
		if r.authErr != nil {
			return nil, r.authErr
		}
		r.tokenMu.Lock()
		token = r.token
		r.tokenMu.Unlock()
	}
	resp, err := r.send(ctx, method, u, h, body, origin, token)
	if err != nil || resp.StatusCode != http.StatusUnauthorized || !origin ||
		!sameOrigin(resp.Request.URL, &r.origin) {
		return resp, err
	}
	params := bearerChallenge(resp.Header.Values("WWW-Authenticate"))
	if params == nil {
		return resp, nil
	}
	resp.Body.Close()
	token, err = r.bearerToken(ctx, params, token)
	if err != nil {
		return nil, err
	}
	return r.send(ctx, method, u, h, body, true, token)
}

func (r *registry) send(ctx context.Context, method string, u *url.URL, h http.Header, body requestBody, origin bool, token *string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, u.String(), nil)
	if err != nil {
		return nil, errors.New("invalid OCI HTTP request")
	}
	if h != nil {
		req.Header = h.Clone()
	}
	if body.open != nil && body.size > 0 {
		req.Body, err = body.open()
		if err != nil {
			return nil, errors.New("cannot open staged OCI upload")
		}
		req.GetBody, req.ContentLength = body.open, body.size
	}
	if !origin {
		req.Header.Del("Authorization")
		req.Header.Del("Cookie")
	} else if token != nil {
		req.Header.Set("Authorization", "Bearer "+*token)
	} else if r.creds.valid() {
		req.SetBasicAuth(r.creds.user, r.creds.secret)
	}
	resp, err := r.client.Do(req)
	if err != nil {
		// net/http errors contain URLs, and remote errors can echo credentials.
		return nil, fmt.Errorf("%s: %w", method, errRegistryTransport)
	}
	return resp, nil
}

// Auth challenges are comma-separated except inside quoted parameter values.
func bearerChallenge(headers []string) map[string]string {
	for _, header := range headers {
		var params map[string]string
		quoted, escaped := false, false
		start := 0
		for i := 0; i <= len(header); i++ {
			if i < len(header) {
				b := header[i]
				switch {
				case escaped:
					escaped = false
				case quoted && b == '\\':
					escaped = true
				case b == '"':
					quoted = !quoted
				}
				if b != ',' || quoted {
					continue
				}
			}
			field := strings.TrimSpace(header[start:i])
			start = i + 1
			if scheme, rest, ok := strings.Cut(field, " "); ok && strings.EqualFold(scheme, "Bearer") {
				params = make(map[string]string)
				field = strings.TrimSpace(rest)
			}
			if params == nil {
				continue
			}
			key, val, ok := strings.Cut(field, "=")
			key = strings.ToLower(strings.TrimSpace(key))
			if !ok || strings.ContainsAny(key, " \t") {
				break
			}
			val = strings.TrimSpace(val)
			if strings.HasPrefix(val, "\"") {
				var err error
				val, err = strconv.Unquote(val)
				if err != nil {
					return nil
				}
			}
			params[key] = val
		}
		if params["realm"] != "" {
			return params
		}
	}
	return nil
}

func (r *registry) bearerToken(ctx context.Context, params map[string]string, used *string) (*string, error) {
	r.tokenMu.Lock()
	defer r.tokenMu.Unlock()
	if r.token != nil && r.token != used {
		return r.token, nil
	}
	realm, err := url.Parse(params["realm"])
	if err != nil || !r.allowURL(realm, &r.origin) || realm.Fragment != "" {
		return nil, errors.New("unsafe OCI Bearer realm")
	}
	q := realm.Query()
	q.Set("scope", "repository:"+r.repo+":pull,push")
	if service := params["service"]; service != "" {
		q.Set("service", service)
	}
	realm.RawQuery = q.Encode()
	// Only a challenge from the configured origin can authorize this exchange.
	resp, err := r.send(ctx, http.MethodGet, realm, nil, requestBody{}, true, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, statusError("fetch OCI Bearer token", resp)
	}
	b, err := readLimited(resp.Body, authConfigLimit)
	var token struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if err != nil || json.Unmarshal(b, &token) != nil {
		return nil, errors.New("invalid OCI Bearer token response")
	}
	if token.Token == "" {
		token.Token = token.AccessToken
	}
	if token.Token == "" || strings.ContainsFunc(token.Token, func(r rune) bool {
		return unicode.IsControl(r) || unicode.IsSpace(r)
	}) {
		return nil, errors.New("invalid OCI Bearer token")
	}
	r.token = &token.Token
	return r.token, nil
}

func statusError(action string, resp *http.Response) error {
	return fmt.Errorf("%s returned HTTP %d", action, resp.StatusCode)
}

type requestBody struct {
	size int64
	open func() (io.ReadCloser, error)
}

func byteBody(b []byte) requestBody {
	return requestBody{int64(len(b)), func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(b)), nil
	}}
}

func fileBody(path string, size int64) requestBody {
	return requestBody{size, func() (io.ReadCloser, error) { return os.Open(path) }}
}

func (r *registry) blob(ctx context.Context, method, digest, byteRange string) (*http.Response, error) {
	h := make(http.Header)
	if byteRange != "" {
		h.Set("Range", byteRange)
	}
	return r.request(ctx, method, r.endpoint("blobs/"+digest), h, requestBody{})
}

func (r *registry) ensureBlob(ctx context.Context, digest string, body requestBody) error {
	resp, err := r.blob(ctx, http.MethodHead, digest, "")
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		return checkBlobHeaders(resp, digest, body.size)
	}
	if resp.StatusCode != http.StatusNotFound {
		return statusError("check OCI blob", resp)
	}

	location, err := r.startUpload(ctx)
	if err != nil {
		return err
	}
	resp, err = r.finishUpload(ctx, location, digest, body)
	if err != nil {
		return err
	}
	resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusCreated:
		return checkDigestHeader(resp, digest)
	case http.StatusAccepted, http.StatusBadRequest, http.StatusNotFound, http.StatusMethodNotAllowed,
		http.StatusLengthRequired, http.StatusUnsupportedMediaType, http.StatusRequestedRangeNotSatisfiable,
		http.StatusUnprocessableEntity, http.StatusNotImplemented:
		if body.size > 0 {
			return r.chunkedUpload(ctx, digest, body)
		}
	}
	return statusError("upload OCI blob", resp)
}

func (r *registry) startUpload(ctx context.Context) (*url.URL, error) {
	resp, err := r.request(ctx, http.MethodPost, r.endpoint("blobs/uploads/"), nil, requestBody{})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		return nil, statusError("start OCI blob upload", resp)
	}
	return r.uploadLocation(resp)
}

func (r *registry) uploadLocation(resp *http.Response) (*url.URL, error) {
	location, err := resp.Location()
	if err != nil || !r.allowURL(location, resp.Request.URL) || location.Fragment != "" {
		return nil, errors.New("invalid OCI upload Location")
	}
	return location, nil
}

func (r *registry) finishUpload(ctx context.Context, location *url.URL, digest string, body requestBody) (*http.Response, error) {
	u := *location
	if u.RawQuery != "" && !strings.HasSuffix(u.RawQuery, "&") {
		u.RawQuery += "&"
	}
	u.RawQuery += "digest=" + digest
	return r.request(ctx, http.MethodPut, &u, contentType("application/octet-stream"), body)
}

func (r *registry) chunkedUpload(ctx context.Context, digest string, body requestBody) error {
	// Start afresh because the rejected monolithic PUT may have consumed bytes.
	location, err := r.startUpload(ctx)
	if err != nil {
		return err
	}
	h := contentType("application/octet-stream")
	h.Set("Content-Range", fmt.Sprintf("0-%d", body.size-1))
	resp, err := r.request(ctx, http.MethodPatch, location, h, body)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		return statusError("write OCI blob chunk", resp)
	}
	location, err = r.uploadLocation(resp)
	if err != nil {
		return err
	}
	resp, err = r.finishUpload(ctx, location, digest, requestBody{})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		return statusError("finish OCI blob upload", resp)
	}
	return checkDigestHeader(resp, digest)
}

func contentType(value string) http.Header {
	return http.Header{"Content-Type": {value}}
}

func checkDigestHeader(resp *http.Response, expected string) error {
	if got := resp.Header.Get("Docker-Content-Digest"); got != "" && got != expected {
		return errors.New("OCI content digest mismatch")
	}
	return nil
}

func checkBlobHeaders(resp *http.Response, digest string, size int64) error {
	if resp.ContentLength >= 0 && resp.ContentLength != size {
		return errors.New("OCI blob size mismatch")
	}
	return checkDigestHeader(resp, digest)
}

func (r *registry) manifestResponse(ctx context.Context, method, ref string) (*http.Response, error) {
	h := http.Header{
		"Accept":        {imageManifest + ", " + imageIndex},
		"Cache-Control": {"no-cache"},
	}
	endpoint := r.endpoint("manifests/" + ref)
	resp, err := r.request(ctx, method, endpoint, h, requestBody{})
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusNotFound && sameOrigin(resp.Request.URL, endpoint) &&
		resp.Request.URL.EscapedPath() == endpoint.EscapedPath() && resp.Request.URL.RawQuery == "" {
		resp.Body.Close()
		return nil, errNotFound
	}
	return resp, nil
}

func (r *registry) headManifestDigest(ctx context.Context, ref string) (string, error) {
	resp, err := r.manifestResponse(ctx, http.MethodHead, ref)
	if err != nil {
		return "", err
	}
	resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
		if digest := resp.Header.Get("Docker-Content-Digest"); validDigest(digest) {
			return digest, nil
		}
	case http.StatusMethodNotAllowed, http.StatusNotImplemented:
	default:
		return "", statusError("check OCI manifest", resp)
	}
	// Registries without a usable HEAD digest can still supply exact bytes.
	_, d, err := r.getManifest(ctx, ref)
	return d.Digest, err
}

func (r *registry) getManifest(ctx context.Context, ref string) ([]byte, descriptor, error) {
	resp, err := r.manifestResponse(ctx, http.MethodGet, ref)
	if err != nil {
		return nil, descriptor{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, descriptor{}, statusError("read OCI manifest", resp)
	}
	b, err := readLimited(resp.Body, maxManifestSize)
	if err != nil {
		return nil, descriptor{}, err
	}
	media, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	d := describe(b, media)
	if err := checkBlobHeaders(resp, d.Digest, d.Size); err != nil {
		return nil, descriptor{}, err
	}
	return b, d, nil
}

func (r *registry) putManifest(ctx context.Context, ref string, d descriptor, body []byte) error {
	resp, err := r.request(ctx, http.MethodPut, r.endpoint("manifests/"+ref), contentType(d.MediaType), byteBody(body))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusCreated:
		if checkDigestHeader(resp, d.Digest) == nil {
			return nil
		}
	case resp.StatusCode == http.StatusRequestTimeout || resp.StatusCode >= 500:
	default:
		return statusError("publish OCI manifest", resp)
	}
	return errRegistryTransport
}
