package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	codexUsageOrigin = "https://chatgpt.com"
	codexUsagePath   = "/backend-api/wham/usage"
	codexCreditsPath = "/backend-api/wham/rate-limit-reset-credits"
	codexNamesPath   = "/backend-api/accounts"
)

// Enabled only in the separately built loopback acceptance executable.
var codexUsageLoopbackFixture string

type codexUsageClient struct {
	*http.Client
	origin string
}

func codexUsageEnvironment(env []string, keys ...string) (string, string) {
	for _, key := range keys {
		if value := environmentValue(env, key); value != "" {
			return key, value
		}
	}
	return "", ""
}

func codexUsageProxy(ctx context.Context, env []string) (string, string, string, error) {
	name, proxy := codexUsageEnvironment(env, "HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy")
	_, noProxy := codexUsageEnvironment(env, "NO_PROXY", "no_proxy")
	if name != "" || runtime.GOOS != "darwin" {
		return name, proxy, noProxy, nil
	}
	probe, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	data, err := exec.CommandContext(probe, "/usr/sbin/scutil", "--proxy").Output()
	if err != nil {
		return "", "", "", errors.New("could not verify macOS system proxy for Codex account usage")
	}
	fields := make(map[string]string)
	var excluded []string
	inExceptions := false
	for line := range strings.SplitSeq(string(data), "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), " : ")
		if inExceptions && strings.TrimSpace(line) == "}" {
			inExceptions = false
		}
		if !ok {
			continue
		}
		switch {
		case inExceptions:
			excluded = append(excluded, value)
		case key == "ExceptionsList" && value == "<array> {":
			inExceptions = true
		default:
			fields[key] = value
		}
	}
	if fields["ProxyAutoConfigEnable"] == "1" || fields["ProxyAutoDiscoveryEnable"] == "1" ||
		bytes.Contains(data, []byte("__SCOPED__")) || bytes.Contains(data, []byte("__SUPPLEMENTAL__")) {
		return "", "", "", errors.New("Codex account usage cannot resolve automatic or per-interface macOS proxies; configure a Profile HTTPS_PROXY")
	}
	if noProxy == "" {
		noProxy = strings.Join(excluded, ",")
	}
	for _, scheme := range []struct{ key, prefix string }{{"HTTPS", "http"}, {"SOCKS", "socks5"}} {
		if fields[scheme.key+"Enable"] == "1" {
			host, port := fields[scheme.key+"Proxy"], fields[scheme.key+"Port"]
			if host == "" || port == "" {
				return "", "", "", fmt.Errorf("incomplete macOS %s proxy for Codex account usage", scheme.key)
			}
			return "macOS " + scheme.key + " proxy", scheme.prefix + "://" + net.JoinHostPort(host, port), noProxy, nil
		}
	}
	return "", "", noProxy, nil
}

func codexUsageBypassesProxy(host, port, rules string) bool {
	host = strings.ToLower(host)
	for rule := range strings.SplitSeq(strings.ToLower(rules), ",") {
		rule = strings.TrimSpace(rule)
		if rule == "*" {
			return true
		}
		if domain, rulePort, err := net.SplitHostPort(rule); err == nil {
			if rulePort != port {
				continue
			}
			rule = domain
		}
		if strings.HasPrefix(rule, "*.") {
			rule = rule[1:]
		}
		if rule != "" && (host == rule || strings.HasSuffix(host, "."+strings.TrimPrefix(rule, "."))) {
			return true
		}
	}
	return false
}

func newCodexUsageClient(ctx context.Context, env []string) (codexUsageClient, error) {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.MaxConnsPerHost = 5
	client := codexUsageClient{Client: &http.Client{
		Transport: transport, Timeout: 5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, origin: codexUsageOrigin}
	if codexUsageLoopbackFixture == "enabled" {
		if port := environmentValue(env, "AGENT_HARBOR_TEST_CODEX_USAGE_PORT"); port != "" {
			n, err := strconv.Atoi(port)
			if err != nil || n < 1 || n > 65535 {
				return codexUsageClient{}, errors.New("invalid Codex usage fixture port")
			}
			client.origin = fmt.Sprintf("http://127.0.0.1:%d", n)
			return client, nil
		}
	}
	name, proxy, noProxy, err := codexUsageProxy(ctx, env)
	if err != nil {
		return codexUsageClient{}, err
	}
	if name != "" {
		if !strings.Contains(proxy, "://") {
			proxy = "http://" + proxy
		}
		parsed, err := url.Parse(proxy)
		if err != nil || parsed.Hostname() == "" || parsed.Path != "" && parsed.Path != "/" ||
			parsed.RawQuery != "" || parsed.Fragment != "" {
			return codexUsageClient{}, fmt.Errorf("%s is not a valid proxy URL for Codex account usage", name)
		}
		switch parsed.Scheme {
		case "http", "https", "socks5", "socks5h":
		default:
			return codexUsageClient{}, fmt.Errorf("%s uses an unsupported proxy scheme for Codex account usage", name)
		}
		if !codexUsageBypassesProxy("chatgpt.com", "443", noProxy) {
			transport.Proxy = http.ProxyURL(parsed)
		}
	}
	return client, nil
}

type codexUsageError struct {
	code   string
	status int
}

func (e *codexUsageError) Error() string {
	if e.status != 0 {
		return fmt.Sprintf("Codex account request HTTP %d (%s)", e.status, e.code)
	}
	return "Codex account request: " + e.code
}

func (client codexUsageClient) request(ctx context.Context, auth codexAuthFile, method, path string, body []byte, result any) error {
	req, err := http.NewRequestWithContext(ctx, method, client.origin+path, bytes.NewReader(body))
	if err != nil {
		return &codexUsageError{code: "RequestFailed"}
	}
	req.Header.Set("Authorization", "Bearer "+auth.accessToken)
	req.Header.Set("ChatGPT-Account-Id", auth.accountID)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "agent-harbor/"+version)
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	reply, err := client.Do(req)
	if err != nil {
		var failure net.Error
		if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &failure) && failure.Timeout() {
			return &codexUsageError{code: "TimedOut"}
		}
		return &codexUsageError{code: "RequestFailed"}
	}
	defer reply.Body.Close()
	data, err := io.ReadAll(io.LimitReader(reply.Body, codexAccountFileLimit+1))
	if err != nil {
		var failure net.Error
		if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &failure) && failure.Timeout() {
			return &codexUsageError{code: "TimedOut", status: reply.StatusCode}
		}
		return &codexUsageError{code: "RequestFailed", status: reply.StatusCode}
	}
	if len(data) > codexAccountFileLimit {
		return &codexUsageError{code: "InvalidResponse", status: reply.StatusCode}
	}
	if reply.StatusCode < 200 || reply.StatusCode >= 300 {
		var dataError struct {
			Error  struct{ Code string } `json:"error"`
			Detail struct{ Code string } `json:"detail"`
		}
		_ = json.Unmarshal(data, &dataError)
		code := dataError.Error.Code
		if code == "" {
			code = dataError.Detail.Code
		}
		if code == "" || len(code) > 64 || strings.ContainsFunc(code, func(r rune) bool {
			return r != '_' && r != '-' && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9')
		}) || code == auth.accessToken || strings.Contains(auth.accessToken, code) && len(code) >= 16 {
			code = "http_error"
		}
		return &codexUsageError{code: code, status: reply.StatusCode}
	}
	if len(bytes.TrimSpace(data)) == 0 || bytes.TrimSpace(data)[0] != '{' || json.Unmarshal(data, result) != nil {
		return &codexUsageError{code: "InvalidResponse", status: reply.StatusCode}
	}
	return nil
}

type codexUsageWindow struct {
	Used    *float64 `json:"used_percent"`
	Seconds int      `json:"limit_window_seconds"`
	Reset   int64    `json:"reset_at"`
}

type codexUsageResponse struct {
	AccountID string `json:"account_id"`
	Plan      string `json:"plan_type"`
	RateLimit struct {
		Primary   *codexUsageWindow `json:"primary_window"`
		Secondary *codexUsageWindow `json:"secondary_window"`
	} `json:"rate_limit"`
	Credits *struct {
		HasCredits bool            `json:"has_credits"`
		Unlimited  bool            `json:"unlimited"`
		Balance    json.RawMessage `json:"balance"`
	} `json:"credits"`
	Reset struct {
		Available *int `json:"available_count"`
	} `json:"rate_limit_reset_credits"`
}

func (client codexUsageClient) credits(ctx context.Context, auth codexAuthFile) ([]savedResetCredit, error) {
	var response struct {
		Credits []savedResetCredit `json:"credits"`
	}
	err := client.request(ctx, auth, http.MethodGet, codexCreditsPath, nil, &response)
	if err == nil && response.Credits == nil {
		err = &codexUsageError{code: "InvalidResponse"}
	}
	return response.Credits, err
}

func (client codexUsageClient) usage(ctx context.Context, auth codexAuthFile) (*savedAccountUsage, string) {
	now := time.Now()
	usage := &savedAccountUsage{Source: "api", CheckedAt: now, UpdatedAt: now.Unix(), Refresh: savedUsageRefresh{Status: "ok"}}
	var response codexUsageResponse
	err := client.request(ctx, auth, http.MethodGet, codexUsagePath, nil, &response)
	if err == nil && response.AccountID != "" && response.AccountID != auth.accountID {
		err = &codexUsageError{code: "IdentityMismatch"}
	}
	if err != nil {
		var failure *codexUsageError
		errors.As(err, &failure)
		usage.Refresh = savedUsageRefresh{Status: "error", HTTPStatus: failure.status, ErrorCode: failure.code}
		return usage, ""
	}
	for i, w := range []*codexUsageWindow{response.RateLimit.Primary, response.RateLimit.Secondary} {
		if w == nil || w.Used == nil || w.Seconds <= 0 {
			continue
		}
		minutes := 1 + (w.Seconds-1)/60
		window := &savedUsageWindow{UsedPercent: w.Used, Minutes: minutes, ResetsAt: w.Reset}
		switch {
		case minutes == 300:
			usage.Primary = window
		case minutes == 10080:
			usage.Secondary = window
		case i == 0 && usage.Primary == nil:
			usage.Primary = window
		case i == 1 && usage.Secondary == nil:
			usage.Secondary = window
		}
	}
	usage.ResetCount = response.Reset.Available
	if response.Credits != nil {
		usage.Credits, _ = json.Marshal(response.Credits)
	}
	if usage.ResetCount != nil && *usage.ResetCount > 0 {
		usage.ResetCredits, err = client.credits(ctx, auth)
		if err != nil {
			usage.ResetError = err.Error()
		}
	}
	if usage.Primary == nil && usage.Secondary == nil && usage.ResetCount == nil && usage.Credits == nil {
		usage.Refresh.Status = "no_data"
	}
	return usage, normalizeCodexWirePlan(response.Plan)
}

func (client codexUsageClient) workspaceNames(ctx context.Context, auth codexAuthFile) (map[string]string, error) {
	var response struct {
		Items []struct{ ID, Name string } `json:"items"`
	}
	if err := client.request(ctx, auth, http.MethodGet, codexNamesPath, nil, &response); err != nil {
		return nil, err
	}
	names := make(map[string]string, len(response.Items))
	for _, workspace := range response.Items {
		names[workspace.ID] = cleanCodexDisplay(workspace.Name)
	}
	return names, nil
}

type codexUsageInput struct {
	auth codexAuthFile
	path string
	err  error
}

func captureCodexUsage(home string, auth codexAuthFile, rows []savedCodexAccount) []codexUsageInput {
	inputs := make([]codexUsageInput, len(rows))
	for i, row := range rows {
		if strings.HasPrefix(row.Key, "apikey::") {
			continue
		}
		input := &inputs[i]
		if row.Key == auth.row.Key {
			input.path, input.auth = filepath.Join(home, "auth.json"), auth
			continue
		}
		input.path = codexSnapshotPath(home, row.Key)
		input.auth, input.err = readCodexSavedAuthFile(input.path, row.Key)
		if input.err == nil && !input.auth.matches(row.Key) {
			input.err = errors.New("missing snapshot or mismatched saved credential")
		}
	}
	return inputs
}

func fetchCodexAccountUsage(ctx context.Context, client codexUsageClient, inputs []codexUsageInput, rows []savedCodexAccount) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	type credential struct{ token, account string }
	jobs := make(map[credential][]int)
	users := make(map[string]int)
	names := make(map[string][]int)
	for i, input := range inputs {
		if input.err != nil {
			setCodexUsageError(&rows[i], "MissingAuth")
		}
		if input.auth.accessToken != "" && input.err == nil {
			key := credential{input.auth.accessToken, input.auth.accountID}
			jobs[key] = append(jobs[key], i)
			users[input.auth.userID]++
			if rows[i].Workspace == "" && codexWorkspacePlan(firstNonEmpty(rows[i].Plan, input.auth.row.Plan)) {
				names[input.auth.userID] = append(names[input.auth.userID], i)
			}
		}
	}
	queue := make(chan func(), len(jobs)+len(names))
	for _, indexes := range jobs {
		queue <- func() {
			usage, plan := client.usage(ctx, inputs[indexes[0]].auth)
			for _, i := range indexes {
				row := &rows[i]
				copy := *usage
				if usage.lookupFailed() && row.Usage != nil {
					copy = *row.Usage
					copy.Refresh, copy.CheckedAt = usage.Refresh, usage.CheckedAt
				}
				row.Usage = &copy
				if plan != "" {
					row.Plan = plan
				}
			}
		}
	}
	// Keep name results separate until the workers finish updating quota rows.
	nameResults := make([]string, len(rows))
	nameErrors := make([]string, len(rows))
	for user, indexes := range names {
		if users[user] < 2 {
			continue
		}
		queue <- func() {
			found, err := client.workspaceNames(ctx, inputs[indexes[0]].auth)
			for _, i := range indexes {
				if err != nil {
					nameErrors[i] = err.Error()
				} else {
					nameResults[i] = found[inputs[i].auth.accountID]
				}
			}
		}
	}
	close(queue)
	var workers sync.WaitGroup
	for range min(5, len(queue)) {
		workers.Go(func() {
			for job := range queue {
				job()
			}
		})
	}
	workers.Wait()
	for i, name := range nameResults {
		if name != "" {
			rows[i].Workspace = name
		}
		if nameErrors[i] != "" && rows[i].Usage != nil {
			rows[i].Usage.WorkspaceError = nameErrors[i]
		}
	}
}

func codexWorkspacePlan(plan string) bool {
	switch plan {
	case "team", "business", "enterprise", "edu", "education":
		return true
	default:
		return false
	}
}

func setCodexUsageError(row *savedCodexAccount, code string) {
	if row.Usage == nil {
		row.Usage = &savedAccountUsage{}
	}
	row.Usage.Refresh = savedUsageRefresh{Status: "error", ErrorCode: code}
}

func redeemCodexResetCredit(ctx context.Context, client codexUsageClient, auth codexAuthFile, commit func() error) (string, error) {
	cards, err := client.credits(ctx, auth)
	if err != nil {
		return "", err
	}
	var selected savedResetCredit
	now := time.Now()
	for _, card := range cards {
		expiry := card.expiration()
		if card.ID == "" || card.Status != "available" || card.ExpiresAt != "" && !expiry.After(now) {
			continue
		}
		if selected.ID == "" || !expiry.IsZero() && (selected.expiration().IsZero() || expiry.Before(selected.expiration())) {
			selected = card
		}
	}
	if selected.ID == "" {
		return "no_credit", nil
	}
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return "", err
	}
	id[6], id[8] = id[6]&0x0f|0x40, id[8]&0x3f|0x80
	requestID := fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:])
	body, _ := json.Marshal(map[string]string{"credit_id": selected.ID, "redeem_request_id": requestID})
	if err := commit(); err != nil {
		return "", err
	}
	var result struct {
		Code string `json:"code"`
	}
	if err := client.request(ctx, auth, http.MethodPost, codexCreditsPath+"/consume", body, &result); err != nil {
		_, refreshErr := client.credits(ctx, auth)
		return "", errors.Join(fmt.Errorf("could not confirm reset-credit redemption: %w", err), refreshErr)
	}
	switch result.Code {
	case "reset", "already_redeemed", "nothing_to_reset", "no_credit":
		return result.Code, nil
	default:
		_, refreshErr := client.credits(ctx, auth)
		return "", errors.Join(errors.New("unknown reset-credit redemption outcome"), refreshErr)
	}
}
