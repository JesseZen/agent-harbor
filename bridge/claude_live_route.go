package main

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

// This protocol is deliberately NOT the ordinary gateway route: if the
// verified gateway is replaced by an older one, it cannot silently fall back.
const (
	claudeStrictMessages = "/harbor/strict/v1/messages"
	claudeStrictCount    = "/harbor/strict/v1/messages/count_tokens"
	claudeStrictModels   = "/harbor/strict/v1/models"
	claudeRouteBodyMax   = 32 << 20
)

var errClaudeRouteBody = errors.New("invalid or ambiguous Claude Messages request")
var errNoStrictMagpie = errors.New("experimental Claude live routes require a verified Magpie with strict Messages v1 and eligible native Anthropic API models; use Harbor Edit otherwise")

type claudeStrictCatalogRows struct {
	models                        []catalogModel
	tokens, bindings, countTokens map[string]string
}

func validStrictRouteToken(s string) bool {
	if len(s) != 64 || strings.ToLower(s) != s {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func strictClaudeCatalog(ctx context.Context, s session, key string) (claudeStrictCatalogRows, error) {
	ordinary, err := claudeSessionMagpieCatalog(ctx, s, key)
	if err != nil {
		return claudeStrictCatalogRows{}, err
	}
	base, err := parseGatewayAddress(s.MagpieURL)
	if err != nil {
		return claudeStrictCatalogRows{}, err
	}
	tr := &http.Transport{Proxy: nil}
	defer tr.CloseIdleConnections()
	read := func(path string, limit int64, dst any) bool {
		r, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
		if err != nil {
			return false
		}
		if path != "/api/hello" {
			r.Header.Set("Authorization", "Bearer "+claudeMagpieGatewayToken(key))
		}
		rsp, err := tr.RoundTrip(r)
		if err != nil {
			return false
		}
		defer rsp.Body.Close()
		if rsp.StatusCode != http.StatusOK {
			return false
		}
		b, err := io.ReadAll(io.LimitReader(rsp.Body, limit+1))
		return err == nil && int64(len(b)) <= limit && utf8.Valid(b) && json.Unmarshal(b, dst) == nil
	}
	var hello struct {
		Name        string
		Strict      bool `json:"harbor_strict_messages_v1"`
		StrictCount bool `json:"harbor_strict_count_v1"`
		Isolated    bool `json:"antigravity_isolation"`
		NoAccounts  bool `json:"no_account_discovery"`
	}
	var catalog struct {
		Data []struct {
			catalogModel
			Token      string `json:"harbor_route_token"`
			Binding    string `json:"harbor_route_binding"`
			CountToken string `json:"harbor_count_token"`
		} `json:"data"`
	}
	if !read("/api/hello", 4096, &hello) || hello.Name != "magpie" || !hello.Strict || !hello.Isolated || !hello.NoAccounts ||
		!read(claudeStrictModels, 2<<20, &catalog) || catalog.Data == nil || len(catalog.Data) > 1024 {
		return claudeStrictCatalogRows{}, errNoStrictMagpie
	}
	strict := make([]catalogModel, 0, len(catalog.Data))
	tokens := make(map[string]string, len(catalog.Data))
	bindings := make(map[string]string, len(catalog.Data))
	counts := make(map[string]string)
	for _, m := range catalog.Data {
		if !validStrictRouteToken(m.Token) || !validStrictRouteToken(m.Binding) {
			return claudeStrictCatalogRows{}, errNoStrictMagpie
		}
		strict = append(strict, m.catalogModel)
		tokens[m.ID] = m.Token
		bindings[m.ID] = m.Binding
		if hello.StrictCount && validStrictRouteToken(m.CountToken) && m.CountToken != m.Token {
			counts[m.ID] = m.CountToken
		}
	}
	_, eligible := claudeMenuRoutes(strict)
	out := make([]catalogModel, 0, len(eligible))
	// Preserve normal catalog order and duplicate detection on both sides.
	for _, m := range ordinary {
		if eligible[m.ID] {
			out = append(out, m)
		}
	}
	return claudeStrictCatalogRows{models: out, tokens: tokens, bindings: bindings, countTokens: counts}, nil
}

// A verified enrollment is sticky across process and gateway restarts. An
// explicit managed edit can re-review/rebind; losing an environment variable
// does not let a previously strict session fall back to the ordinary endpoint.
func wantsStrictClaude(s session, opt string) bool {
	return claudeMagpieSession(s) && (opt == "1" || s.ClaudeEnvironment != nil && s.ClaudeEnvironment.StrictRouteBinding != "")
}

func reviewedStrictBinding(s session, selected string, rows claudeStrictCatalogRows, reauthorize bool) (string, error) {
	_, allowed := claudeMenuRoutes(rows.models)
	binding := rows.bindings[selected]
	if !allowed[selected] || !validStrictRouteToken(rows.tokens[selected]) || !validStrictRouteToken(binding) {
		return "", errNoStrictMagpie
	}
	if !reauthorize && s.ClaudeEnvironment != nil && s.ClaudeEnvironment.StrictRouteBinding != "" &&
		s.ClaudeEnvironment.StrictRouteBinding != binding {
		return "", errors.New("the saved Claude provider destination changed; review the provider in Magpie and explicitly select its model again with Harbor Edit")
	}
	return binding, nil
}

// Bind the explicit Harbor choice to the registry at submission. Queued
// restarts revalidate the same nonsecret destination before stopping and again
// before the write; an equal qualified name is not proof of an unchanged URL.
func reviewManagedStrictChange(ctx context.Context, s session, model, expected string) (string, error) {
	if !wantsStrictClaude(s, "") {
		return "", nil
	}
	rows, err := strictClaudeCatalog(ctx, s, "")
	if err != nil {
		return "", err
	}
	got, err := reviewedStrictBinding(s, model, rows, true)
	if err != nil {
		return "", err
	}
	if expected != "" && expected != got {
		return "", errors.New("the reviewed Claude route changed before the edit; select it again")
	}
	return got, nil
}

// Preserve every byte of the caller's fields (including nested model keys,
// tools, media and numeric precision) except the single top-level model value.
// The caller's model is not a route authority. No lossy map[string]any
// round trip; duplicate, case-confusable and trailing inputs fail closed.
func pinClaudeRouteBody(body []byte, route string) ([]byte, error) {
	out, _, err := pinClaudeRouteIntent(body, route)
	return out, err
}

type claudeSkipJSON struct{}

func (*claudeSkipJSON) UnmarshalJSON([]byte) error { return nil }

func pinClaudeRouteIntent(body []byte, route string) ([]byte, string, error) {
	var requested string
	if len(body) > claudeRouteBodyMax || !utf8.Valid(body) || !safeClaudeMenuID(route) {
		return nil, "", errClaudeRouteBody
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	first, err := dec.Token()
	if err != nil || first != json.Delim('{') {
		return nil, "", errClaudeRouteBody
	}
	start, end := -1, -1
	seen := map[string]bool{}
	for dec.More() {
		k, err := dec.Token()
		key, ok := k.(string)
		if err != nil || !ok || len(key) > 128 || len(seen) >= 256 || seen[key] || (strings.EqualFold(key, "model") && key != "model") {
			return nil, "", errClaudeRouteBody
		}
		seen[key] = true
		// These are not Anthropic Messages fields. Refuse rather than relay
		// caller-supplied instructions for other routing/credential layers.
		switch strings.ToLower(key) {
		case "provider", "provider_options", "routing", "fallback", "fallbacks", "models", "base_url", "api_base", "api_key":
			return nil, "", errClaudeRouteBody
		}
		if key != "model" {
			if err = dec.Decode(&claudeSkipJSON{}); err != nil {
				return nil, "", errClaudeRouteBody
			}
			continue
		}
		var value json.RawMessage
		if err = dec.Decode(&value); err != nil {
			return nil, "", errClaudeRouteBody
		}
		if key == "model" {
			var model string
			if json.Unmarshal(value, &model) != nil || model == "" || len(model) > 256 {
				return nil, "", errClaudeRouteBody
			}
			requested = model
			end = int(dec.InputOffset())
			start = end - len(value)
		}
	}
	last, err := dec.Token()
	if err != nil || last != json.Delim('}') || start < 0 {
		return nil, "", errClaudeRouteBody
	}
	if _, err = dec.Token(); err != io.EOF {
		return nil, "", errClaudeRouteBody
	}
	if requested == route {
		return body, requested, nil
	}
	name, _ := json.Marshal(route)
	out := make([]byte, 0, len(body)-(end-start)+len(name))
	out = append(out, body[:start]...)
	out = append(out, name...)
	out = append(out, body[end:]...)
	return out, requested, nil
}

func claudeGuardTransport() *http.Transport {
	return &http.Transport{Proxy: nil, DialContext: (&net.Dialer{Timeout: 3 * time.Second}).DialContext, DisableCompression: true,
		MaxConnsPerHost: 4, MaxIdleConnsPerHost: 2, IdleConnTimeout: 15 * time.Second, ResponseHeaderTimeout: 2 * time.Minute, MaxResponseHeaderBytes: 32 << 10}
}

func claudeGuardError(w http.ResponseWriter, status int) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, `{"type":"error","error":{"type":"invalid_request_error","message":"Harbor did not forward this request. Check the active session route or use Harbor Edit."}}`)
}

// Wait only for transient store contention. A failed observation must
// not strand the HTTP Pre indefinitely or block all future ingress on flock.
func withClaudeRouteSet(ctx context.Context, root string, mode int, read func(string) error) (bool, error) {
	for {
		live, err := withLiveSessionSet(root, mode|syscall.LOCK_NB, read)
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return live, err
		}
		select {
		case <-ctx.Done():
			return live, ctx.Err()
		case <-time.After(5 * time.Millisecond):
		}
	}
}

func (h *claudeModelHook) gateEpoch() (uint64, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.routeEpoch, h.pid.Load() > 1 && !h.order.uncertain && h.order.pending == nil
}

func (h *claudeModelHook) payloadTicket() (uint64, <-chan struct{}, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.epochChanged == nil {
		h.epochChanged = make(chan struct{})
	}
	return h.routeEpoch, h.epochChanged, h.pid.Load() > 1 && !h.order.uncertain && h.order.pending == nil
}

func (h *claudeModelHook) breakFlightsLocked() {
	h.routeEpoch++
	if h.epochChanged != nil {
		close(h.epochChanged)
		h.epochChanged = nil
	}
	for _, cancel := range h.flights {
		cancel()
	}
}

// Admission happens only after freezing the whole body. A body read straddling
// a selection is rejected. The only durable choice is the same session row the
// managed edit path uses. A stale runner or a managed edit invalidates its gate.
func (h *claudeModelHook) admit(ctx context.Context, pid int, remote string, epoch uint64) (string, context.Context, func(), bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if ctx.Err() != nil || int(h.pid.Load()) != pid || epoch != h.routeEpoch || h.order.uncertain || h.order.pending != nil ||
		!claudeHookSocketOwned(pid, remote, h.port) {
		return "", nil, nil, false
	}
	var cur session
	obs, finish := context.WithTimeout(ctx, 150*time.Millisecond)
	defer finish()
	live, err := withClaudeRouteSet(obs, h.root, syscall.LOCK_SH, func(set string) error {
		if set != h.set {
			return errUnverifiedModelSwitch
		}
		var err error
		cur, err = getLiveSession(h.root, set, h.base.ID)
		return err
	})
	if err != nil || !live || !cur.Started || cur.StopRequested || cur.Archived || cur.RunToken != h.run || cur.RunnerPID != os.Getpid() ||
		cur.ProcessGroup != pid || !claudeMagpieSession(cur) || cur.ID != h.base.ID || cur.Profile == nil || h.base.Profile == nil || *cur.Profile != *h.base.Profile ||
		cur.WorkingDirectory != h.base.WorkingDirectory || !sameClaudeModelInstance(cur.InstanceSnapshot, h.base.InstanceSnapshot) ||
		cur.MagpieURL != h.base.MagpieURL || cur.InstanceID != h.base.InstanceID || cur.MagpieModel != h.active || !h.routes[cur.MagpieModel] ||
		cur.ClaudeEnvironment == nil || cur.ClaudeEnvironment.MagpieURL != cur.MagpieURL || cur.ClaudeEnvironment.MagpieModel != cur.MagpieModel || cur.ClaudeEnvironment.StrictRouteBinding != h.bindings[cur.MagpieModel] ||
		ctx.Err() != nil {
		return "", nil, nil, false
	}
	child, cancel := context.WithCancel(ctx)
	h.nextFlight++
	id := h.nextFlight
	h.flights[id] = cancel
	return cur.MagpieModel, child, func() { cancel(); h.mu.Lock(); delete(h.flights, id); h.mu.Unlock() }, true
}

func strictClaudeOperation(messages, countReceipt string, count, beta bool) (string, string, bool) {
	if !validStrictRouteToken(messages) {
		return "", "", false
	}
	if !count {
		return claudeStrictMessages, messages, true
	}
	if !validStrictRouteToken(countReceipt) || messages == countReceipt {
		return "", "", false
	}
	path := claudeStrictCount
	if beta {
		path += "?beta=true"
	}
	return path, countReceipt, true
}

// Project only the selected provider's verified integer result. No
// estimate, cross-provider fallback, error text, or unbounded response body.
type claudeCountProjection struct {
	Input   int64           `json:"input_tokens"`
	Context json.RawMessage `json:"context_management,omitempty"`
}

func strictCountFields(body []byte, limit int) (map[string]json.RawMessage, bool) {
	dec := json.NewDecoder(bytes.NewReader(body))
	first, err := dec.Token()
	if err != nil || first != json.Delim('{') {
		return nil, false
	}
	fields := make(map[string]json.RawMessage, limit)
	for dec.More() {
		token, err := dec.Token()
		k, ok := token.(string)
		if err != nil || !ok || len(fields) >= limit || fields[k] != nil {
			return nil, false
		}
		var raw json.RawMessage
		if dec.Decode(&raw) != nil {
			return nil, false
		}
		fields[k] = raw
	}
	last, err := dec.Token()
	if err != nil || last != json.Delim('}') {
		return nil, false
	}
	_, err = dec.Token()
	return fields, err == io.EOF
}

func strictCountResult(body []byte) (claudeCountProjection, bool) {
	bad := claudeCountProjection{}
	if len(body) > 16<<10 || !utf8.Valid(body) {
		return bad, false
	}
	fields, ok := strictCountFields(body, 2)
	if !ok {
		return bad, false
	}
	num, err := strconv.ParseInt(string(fields["input_tokens"]), 10, 64)
	if err != nil || num < 0 {
		return bad, false
	}
	out := claudeCountProjection{Input: num}
	if raw := fields["context_management"]; raw != nil {
		if bytes.Equal(raw, []byte("null")) {
			out.Context = []byte("null")
		} else {
			meta, ok := strictCountFields(raw, 1)
			if !ok {
				return bad, false
			}
			before, err := strconv.ParseInt(string(meta["original_input_tokens"]), 10, 64)
			if err != nil || before < 0 {
				return bad, false
			}
			out.Context, _ = json.Marshal(map[string]int64{"original_input_tokens": before})
		}
	} else if len(fields) != 1 {
		return bad, false
	}
	return out, true
}

// Queue authenticated headers, never a waiting request body. An ordinary
// /context fan-out must not steal the last foreground Messages slot. Changing
// the selection wakes all old waiters even while upstream responses are held.
func (h *claudeModelHook) reservePayload(ctx context.Context, count bool, changed <-chan struct{}) (func(), int) {
	if ctx.Err() != nil {
		return nil, http.StatusRequestTimeout
	}
	if !count {
		select {
		case h.slots <- struct{}{}:
			return func() { <-h.slots }, 0
		default:
			return nil, http.StatusTooManyRequests
		}
	}
	select {
	case h.countQueue <- struct{}{}:
	default:
		return nil, http.StatusTooManyRequests
	}
	t := time.NewTimer(5 * time.Second)
	defer t.Stop()
	wait := func(slots chan struct{}) int {
		select {
		case slots <- struct{}{}:
			return 0
		case <-changed:
			return http.StatusConflict
		case <-ctx.Done():
			return http.StatusRequestTimeout
		case <-t.C:
			return http.StatusTooManyRequests
		}
	}
	if code := wait(h.countParallel); code != 0 {
		<-h.countQueue
		return nil, code
	}
	if code := wait(h.slots); code != 0 {
		<-h.countParallel
		<-h.countQueue
		return nil, code
	}
	return func() { <-h.slots; <-h.countParallel; <-h.countQueue }, 0
}

func strictCountFailure(w http.ResponseWriter, status int) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, `{"type":"error","error":{"type":"api_error","message":"Token count unavailable from this session's selected provider. Harbor did not estimate or try another route."}}`)
}

func (h *claudeModelHook) serveAPI(w http.ResponseWriter, r *http.Request) {
	// Count requests can carry the whole conversation; they use the same
	// cutover fence, not an ordinary /v1 route or a local estimator.
	path := r.URL.EscapedPath()
	count := path == "/v1/messages/count_tokens"
	if r.Method != http.MethodPost || r.Host != h.address || r.URL.IsAbs() || (path != "/v1/messages" && !(count && len(h.countTokens) > 0)) ||
		(r.URL.RawQuery != "" && r.URL.RawQuery != "beta=true") || r.Header.Get("Content-Encoding") != "" {
		claudeGuardError(w, http.StatusNotFound)
		return
	}
	pid := int(h.pid.Load())
	auth := r.Header.Values("Authorization")
	key := r.Header.Values("X-Api-Key")
	authorized := (len(auth) == 1 && subtle.ConstantTimeCompare([]byte(auth[0]), []byte("Bearer "+h.apiSecret)) == 1) ||
		(len(key) == 1 && subtle.ConstantTimeCompare([]byte(key[0]), []byte(h.apiSecret)) == 1)
	if !authorized || !claudeHookSocketOwned(pid, r.RemoteAddr, h.port) {
		claudeGuardError(w, http.StatusForbidden)
		return
	}
	mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mt != "application/json" {
		claudeGuardError(w, http.StatusUnsupportedMediaType)
		return
	}
	epoch, changed, ok := h.payloadTicket()
	if !ok {
		claudeGuardError(w, http.StatusConflict)
		return
	}
	release, status := h.reservePayload(r.Context(), count, changed)
	if status != 0 {
		claudeGuardError(w, status)
		return
	}
	defer release()
	if fresh, ok := h.gateEpoch(); !ok || fresh != epoch {
		claudeGuardError(w, http.StatusConflict)
		return
	}
	if r.ContentLength > claudeRouteBodyMax {
		claudeGuardError(w, http.StatusRequestEntityTooLarge)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, claudeRouteBodyMax))
	if err != nil {
		claudeGuardError(w, http.StatusRequestEntityTooLarge)
		return
	}
	route, ctx, done, ok := h.admit(r.Context(), pid, r.RemoteAddr, epoch)
	if !ok {
		claudeGuardError(w, http.StatusConflict)
		return
	}
	defer done()
	payload, requested, err := pinClaudeRouteIntent(body, route)
	if err != nil {
		claudeGuardError(w, http.StatusBadRequest)
		return
	}
	// The launch route was configured in the CLI's static helper-model
	// slots. A stale helper request from an already acknowledged switch may
	// follow the new route. Never silently retarget an unknown/hidden choice.
	if requested != route && (requested != h.base.MagpieModel || route == h.base.MagpieModel) {
		h.mu.Lock()
		if epoch == h.routeEpoch {
			h.order.uncertain = true
			h.breakFlightsLocked()
		}
		h.mu.Unlock()
		claudeGuardError(w, http.StatusConflict)
		return
	}
	target, receipt, eligible := strictClaudeOperation(h.tokens[route], h.countTokens[route], count, r.URL.RawQuery == "beta=true")
	if !eligible {
		strictCountFailure(w, http.StatusNotImplemented)
		return
	}
	up, err := http.NewRequestWithContext(ctx, http.MethodPost, h.base.MagpieURL+target, bytes.NewReader(payload))
	if err != nil {
		claudeGuardError(w, http.StatusBadGateway)
		return
	}
	up.GetBody = nil // No replay, even if an upstream connection goes away.
	up.Header.Set("Authorization", "Bearer "+h.gatewayKey)
	up.Header.Set("Content-Type", "application/json")
	up.Header.Set("X-Harbor-Strict-Route", receipt)
	for _, name := range []string{"Accept", "Anthropic-Version", "Anthropic-Beta"} {
		if v := r.Header.Get(name); v != "" {
			up.Header.Set(name, v)
		}
	}
	res, err := h.transport.RoundTrip(up)
	if err != nil {
		claudeGuardError(w, http.StatusBadGateway)
		return
	}
	defer res.Body.Close()
	if count {
		if res.StatusCode != http.StatusOK {
			code := res.StatusCode
			if code < 400 || code > 599 {
				code = http.StatusBadGateway
			}
			strictCountFailure(w, code)
			return
		}
		b, err := io.ReadAll(io.LimitReader(res.Body, (16<<10)+1))
		if err != nil {
			strictCountFailure(w, http.StatusBadGateway)
			return
		}
		n, ok := strictCountResult(b)
		if !ok {
			strictCountFailure(w, http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(n)
		return
	}
	if res.StatusCode >= 300 && res.StatusCode < 400 {
		claudeGuardError(w, http.StatusBadGateway)
		return
	}
	for _, name := range []string{"Content-Type", "Retry-After", "Request-Id"} {
		if v := res.Header.Get(name); v != "" {
			w.Header().Set(name, v)
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(res.StatusCode)
	ctrl := http.NewResponseController(w)
	buf := make([]byte, 16<<10)
	for {
		n, readErr := res.Body.Read(buf)
		if n > 0 {
			_ = ctrl.SetWriteDeadline(time.Now().Add(30 * time.Second))
			if _, err := w.Write(buf[:n]); err != nil {
				return
			}
			if ctrl.Flush() != nil {
				return
			}
			_ = ctrl.SetWriteDeadline(time.Time{})
		}
		if readErr != nil {
			return
		}
	}
}
