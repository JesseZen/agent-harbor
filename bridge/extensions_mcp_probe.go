package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/BurntSushi/toml"
)

const (
	mcpProbeTimeout          = 6 * time.Second
	mcpProbeKillGrace        = 150 * time.Millisecond
	mcpProbeMaxTools         = 32
	mcpProbeMaxPayloadBytes  = 2 << 20 // 2 MiB
	mcpProbeMaxStderrBytes   = 4096
	mcpProbeProtocolVersion  = "2025-03-26"
	mcpProbeClientName       = "agent-harbor"
	mcpProbeClientVersion    = "0.1"
)

type mcpProbeTarget struct {
	Name       string
	Client     string
	Transport  string
	Command    string
	Args       []string
	URL        string
	ConfigPath string
	WorkDir    string
}

func mcpProbeTargetFromItem(item mcpServerItem, workDir string) mcpProbeTarget {
	return mcpProbeTarget{
		Name:       item.Name,
		Client:     item.Client,
		Transport:  item.Transport,
		Command:    item.Command,
		Args:       append([]string(nil), item.Args...),
		URL:        item.URL,
		ConfigPath: item.ConfigPath,
		WorkDir:    workDir,
	}
}

type mcpProbeLoadedSecrets struct {
	inlineEnv  map[string]string
	headers    map[string]string
	rawValues  []string
	rawURL     string
	rawArgs    []string
	hasRawArgs bool
}

type mcpJSONRPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

type mcpInitializeResult struct {
	ProtocolVersion string `json:"protocolVersion"`
	ServerInfo      *struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	} `json:"serverInfo"`
}

type mcpToolsListResult struct {
	Tools []struct {
		Name string `json:"name"`
	} `json:"tools"`
}

type mcpBoundedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
	max int
}

func (b *mcpBoundedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	rem := b.max - b.buf.Len()
	if rem > 0 {
		if len(p) > rem {
			b.buf.Write(p[:rem])
		} else {
			b.buf.Write(p)
		}
	}
	return len(p), nil
}

func (b *mcpBoundedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// probeMCPServer executes a bounded (6-second hard timeout) read-only MCP
// handshake (`initialize` -> `notifications/initialized` -> `tools/list`) over
// either stdio (in an isolated process group that is always reaped) or
// Streamable HTTP. Any inline env/auth secrets needed for the handshake are
// loaded directly from cfg.ConfigPath inside this call and never stored on
// mcpServerItem or mcpProbeResult.
func probeMCPServer(ctx context.Context, cfg mcpProbeTarget, env []string) mcpProbeResult {
	start := time.Now()
	finish := func(res mcpProbeResult, secrets mcpProbeLoadedSecrets) mcpProbeResult {
		res.DurationMs = time.Since(start).Milliseconds()
		res.CheckedAt = time.Now().UTC().Format(time.RFC3339)
		if res.Error != "" {
			res.Error = mcpScrubSecretValues(cleanUI(res.Error), secrets.rawValues)
		}
		if res.ServerName != "" {
			res.ServerName = mcpScrubSecretValues(cleanUI(res.ServerName), secrets.rawValues)
		}
		return res
	}

	probeCtx, cancel := context.WithTimeout(ctx, mcpProbeTimeout)
	defer cancel()

	secrets := mcpLoadProbeSecrets(cfg, env)
	if secrets.rawURL != "" {
		cfg.URL = secrets.rawURL
	}
	if secrets.hasRawArgs {
		cfg.Args = secrets.rawArgs
	}
	secrets.rawValues = append(secrets.rawValues, mcpExtractURLSecrets(cfg.URL)...)
	secrets.rawValues = append(secrets.rawValues, mcpExtractArgSecrets(cfg.Args)...)

	transport := strings.ToLower(strings.TrimSpace(cfg.Transport))
	if transport == "" {
		transport = mcpDetectTransport(strings.TrimSpace(cfg.Command), strings.TrimSpace(cfg.URL))
	}
	switch transport {
	case mcpTransportStdio:
		return finish(probeMCPStdio(probeCtx, cfg, env, secrets), secrets)
	case mcpTransportHTTP, "streamable-http", "streamable_http":
		return finish(probeMCPHTTP(probeCtx, cfg, secrets), secrets)
	default:
		return finish(mcpProbeResult{
			Connected: false,
			Error:     "Missing or unsupported MCP transport (expected stdio or http)",
		}, secrets)
	}
}

func mcpLoadProbeSecrets(cfg mcpProbeTarget, env []string) mcpProbeLoadedSecrets {
	res := mcpProbeLoadedSecrets{
		inlineEnv: map[string]string{},
		headers:   map[string]string{},
	}
	configPath := strings.TrimSpace(cfg.ConfigPath)
	name := strings.TrimSpace(cfg.Name)
	if configPath == "" || name == "" {
		return res
	}
	raw, exists, err := mcpReadRegularFile(configPath)
	if !exists || err != nil {
		return res
	}

	client := strings.ToLower(strings.TrimSpace(cfg.Client))
	isTOML := client == "codex" || strings.HasSuffix(strings.ToLower(configPath), ".toml")
	if isTOML {
		var parsed codexMCPFileConfig
		if _, err := toml.Decode(string(raw), &parsed); err != nil {
			return res
		}
		srv, ok := parsed.MCPServers[name]
		if !ok {
			return res
		}
		if rawURL := strings.TrimSpace(srv.URL); rawURL != "" {
			res.rawURL = rawURL
		}
		if len(srv.Args) > 0 {
			res.rawArgs = append([]string(nil), srv.Args...)
			res.hasRawArgs = true
		}
		for k, v := range srv.Env {
			if strings.TrimSpace(k) != "" {
				res.inlineEnv[k] = v
				if len(v) >= 4 {
					res.rawValues = append(res.rawValues, v)
				}
			}
		}
		for k, v := range srv.HTTPHeaders {
			if strings.TrimSpace(k) != "" {
				res.headers[k] = v
				if len(v) >= 4 {
					res.rawValues = append(res.rawValues, v)
				}
			}
		}
		for headerName, envKey := range srv.EnvHTTPHeaders {
			if val := environmentValue(env, strings.TrimSpace(envKey)); val != "" {
				res.headers[headerName] = val
				if len(val) >= 4 {
					res.rawValues = append(res.rawValues, val)
				}
			}
		}
		if bearerEnv := strings.TrimSpace(srv.BearerTokenEnvVar); bearerEnv != "" {
			if tok := environmentValue(env, bearerEnv); tok != "" {
				res.headers["Authorization"] = "Bearer " + tok
				if len(tok) >= 4 {
					res.rawValues = append(res.rawValues, tok)
				}
			}
		}
		return res
	}

	raw = bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf"))
	var parsed agyMCPFileConfig
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return res
	}
	srv, ok := parsed.MCPServers[name]
	if !ok {
		return res
	}
	rawURL := strings.TrimSpace(srv.URL)
	if rawURL == "" {
		rawURL = strings.TrimSpace(srv.ServerURL)
	}
	if rawURL != "" {
		res.rawURL = rawURL
	}
	if len(srv.Args) > 0 {
		res.rawArgs = append([]string(nil), srv.Args...)
		res.hasRawArgs = true
	}
	for k, v := range srv.Env {
		if strings.TrimSpace(k) != "" {
			res.inlineEnv[k] = v
			if len(v) >= 4 {
				res.rawValues = append(res.rawValues, v)
			}
		}
	}
	for k, v := range srv.Headers {
		if strings.TrimSpace(k) != "" {
			res.headers[k] = v
			if len(v) >= 4 {
				res.rawValues = append(res.rawValues, v)
			}
		}
	}
	return res
}

func mcpScrubSecretValues(text string, values []string) string {
	if text == "" || len(values) == 0 {
		return text
	}
	out := text
	for _, v := range values {
		if len(v) >= 4 {
			out = strings.ReplaceAll(out, v, mcpSecretMask)
		}
	}
	return out
}

func mcpBuildInitializeRequest() []byte {
	payload := map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params": map[string]any{
			"protocolVersion": mcpProbeProtocolVersion,
			"capabilities":    map[string]any{},
			"clientInfo": map[string]any{
				"name":    mcpProbeClientName,
				"version": mcpProbeClientVersion,
			},
		},
	}
	b, _ := json.Marshal(payload)
	return b
}

func mcpBuildInitializedNotification() []byte {
	payload := map[string]any{
		"jsonrpc": "2.0",
		"method":  "notifications/initialized",
	}
	b, _ := json.Marshal(payload)
	return b
}

func mcpBuildToolsListRequest() []byte {
	payload := map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/list",
		"params":  map[string]any{},
	}
	b, _ := json.Marshal(payload)
	return b
}

func probeMCPStdio(ctx context.Context, cfg mcpProbeTarget, env []string, secrets mcpProbeLoadedSecrets) mcpProbeResult {
	childEnv := append([]string(nil), env...)
	if childEnv == nil {
		childEnv = os.Environ()
	}
	if len(secrets.inlineEnv) > 0 {
		keys := make([]string, 0, len(secrets.inlineEnv))
		for k := range secrets.inlineEnv {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			childEnv = mcpSetEnvVar(childEnv, k, secrets.inlineEnv[k])
		}
	}

	resolvedCmd, found := mcpResolveCommand(cfg.Command, "", childEnv)
	if !found {
		return mcpProbeResult{
			Connected: false,
			Error:     fmt.Sprintf("Command not found: %s", strings.TrimSpace(cfg.Command)),
		}
	}

	cmd := exec.Command(resolvedCmd, cfg.Args...)
	cmd.Env = childEnv
	if strings.TrimSpace(cfg.WorkDir) != "" {
		cmd.Dir = filepath.Clean(cfg.WorkDir)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return mcpProbeResult{Connected: false, Error: fmt.Sprintf("Failed to create stdin pipe: %v", err)}
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return mcpProbeResult{Connected: false, Error: fmt.Sprintf("Failed to create stdout pipe: %v", err)}
	}
	stderrBuf := &mcpBoundedBuffer{max: mcpProbeMaxStderrBytes}
	cmd.Stderr = stderrBuf

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return mcpProbeResult{Connected: false, Error: fmt.Sprintf("Failed to start MCP server: %v", err)}
	}

	pgid := cmd.Process.Pid
	waitCh := make(chan struct{})
	var waitErr error
	go func() {
		waitErr = cmd.Wait()
		close(waitCh)
	}()

	var killOnce sync.Once
	terminateGroup := func() {
		killOnce.Do(func() {
			_ = stdin.Close()

			leaderReaped := func() bool {
				select {
				case <-waitCh:
					return true
				default:
					return false
				}
			}

			if leaderReaped() && !mcpProcessGroupAlive(pgid) {
				return
			}

			_ = syscall.Kill(-pgid, syscall.SIGTERM)

			timer := time.NewTimer(mcpProbeKillGrace)
			defer timer.Stop()
			poll := time.NewTicker(10 * time.Millisecond)
			defer poll.Stop()

			reaped := leaderReaped()
			for {
				if reaped && !mcpProcessGroupAlive(pgid) {
					return
				}
				if !reaped {
					select {
					case <-waitCh:
						reaped = true
						if !mcpProcessGroupAlive(pgid) {
							return
						}
					case <-poll.C:
					case <-timer.C:
						_ = syscall.Kill(-pgid, syscall.SIGKILL)
						<-waitCh
						return
					}
				} else {
					select {
					case <-poll.C:
					case <-timer.C:
						if mcpProcessGroupAlive(pgid) {
							_ = syscall.Kill(-pgid, syscall.SIGKILL)
						}
						return
					}
				}
			}
		})
	}

	stopWatch := make(chan struct{})
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		select {
		case <-ctx.Done():
			terminateGroup()
		case <-stopWatch:
		}
	}()

	defer func() {
		close(stopWatch)
		<-watchDone
		terminateGroup()
		<-waitCh
		_ = waitErr
	}()

	reader := bufio.NewReaderSize(stdout, 64*1024)
	writeMessage := func(msg []byte) error {
		line := make([]byte, len(msg)+1)
		copy(line, msg)
		line[len(msg)] = '\n'
		_, err := stdin.Write(line)
		return err
	}

	if err := writeMessage(mcpBuildInitializeRequest()); err != nil {
		return mcpStdioFailure(ctx, "Failed to send initialize request", err, stderrBuf.String(), secrets.rawValues)
	}

	initResp, err := mcpReadStdioResponse(reader, 1)
	if err != nil {
		return mcpStdioFailure(ctx, "MCP initialize handshake failed", err, stderrBuf.String(), secrets.rawValues)
	}
	if initResp.Error != nil {
		return mcpProbeResult{
			Connected: false,
			Error:     fmt.Sprintf("MCP initialize error (%d): %s", initResp.Error.Code, initResp.Error.Message),
		}
	}

	var initResult mcpInitializeResult
	_ = json.Unmarshal(initResp.Result, &initResult)
	serverName := ""
	if initResult.ServerInfo != nil {
		serverName = strings.TrimSpace(initResult.ServerInfo.Name)
	}

	if err := writeMessage(mcpBuildInitializedNotification()); err != nil {
		return mcpStdioFailure(ctx, "Failed to send notifications/initialized", err, stderrBuf.String(), secrets.rawValues)
	}
	if err := writeMessage(mcpBuildToolsListRequest()); err != nil {
		return mcpStdioFailure(ctx, "Failed to send tools/list request", err, stderrBuf.String(), secrets.rawValues)
	}

	toolsResp, err := mcpReadStdioResponse(reader, 2)
	if err != nil {
		return mcpStdioFailure(ctx, "MCP tools/list failed", err, stderrBuf.String(), secrets.rawValues)
	}

	res := mcpProbeResult{
		Connected:  true,
		ServerName: serverName,
	}
	if toolsResp.Error != nil {
		// Method not found (-32601) indicates a server without tools capability
		// that still completed initialization cleanly.
		if toolsResp.Error.Code == -32601 {
			return res
		}
		return mcpProbeResult{
			Connected:  false,
			ServerName: serverName,
			Error:      fmt.Sprintf("MCP tools/list error (%d): %s", toolsResp.Error.Code, toolsResp.Error.Message),
		}
	}

	tools, count := mcpParseToolsList(toolsResp.Result)
	res.Tools = tools
	res.ToolCount = count
	return res
}

func mcpStdioFailure(ctx context.Context, prefix string, err error, stderr string, secrets []string) mcpProbeResult {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return mcpProbeResult{
			Connected: false,
			Error:     fmt.Sprintf("MCP probe timed out after %ds", int(mcpProbeTimeout.Seconds())),
		}
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		return mcpProbeResult{
			Connected: false,
			Error:     "MCP probe canceled",
		}
	}
	stderr = strings.TrimSpace(mcpScrubSecretValues(stderr, secrets))
	if stderr != "" {
		if len(stderr) > 240 {
			stderr = stderr[:240] + "…"
		}
		return mcpProbeResult{
			Connected: false,
			Error:     fmt.Sprintf("%s: %v (stderr: %s)", prefix, err, stderr),
		}
	}
	return mcpProbeResult{
		Connected: false,
		Error:     fmt.Sprintf("%s: %v", prefix, err),
	}
}

func mcpReadStdioResponse(r *bufio.Reader, wantID int) (mcpJSONRPCResponse, error) {
	for {
		line, err := mcpReadLineLimited(r, mcpProbeMaxPayloadBytes)
		if err != nil {
			return mcpJSONRPCResponse{}, err
		}
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 || trimmed[0] != '{' {
			continue
		}
		var resp mcpJSONRPCResponse
		if uerr := json.Unmarshal(trimmed, &resp); uerr != nil {
			continue
		}
		if !mcpJSONRPCIDMatches(resp.ID, wantID) {
			continue
		}
		return resp, nil
	}
}

func mcpReadLineLimited(r *bufio.Reader, maxBytes int) ([]byte, error) {
	var buf []byte
	for {
		chunk, isPrefix, err := r.ReadLine()
		if len(chunk) > 0 {
			if len(buf)+len(chunk) > maxBytes {
				return nil, errors.New("MCP response line exceeds size limit")
			}
			buf = append(buf, chunk...)
		}
		if err != nil {
			if errors.Is(err, io.EOF) && len(buf) > 0 {
				return buf, nil
			}
			return nil, err
		}
		if !isPrefix {
			return buf, nil
		}
	}
}

func mcpProcessGroupAlive(pgid int) bool {
	if pgid <= 0 {
		return false
	}
	err := syscall.Kill(-pgid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func mcpURLOrigin(u *url.URL) (scheme, host, port string) {
	if u == nil {
		return "", "", ""
	}
	scheme = strings.ToLower(strings.TrimSpace(u.Scheme))
	host = strings.ToLower(strings.TrimSpace(u.Hostname()))
	port = strings.TrimSpace(u.Port())
	if port == "" {
		switch scheme {
		case "https":
			port = "443"
		case "http":
			port = "80"
		}
	}
	return scheme, host, port
}

func mcpProbeCheckRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	if len(via) == 0 || via[0] == nil || via[0].URL == nil || req == nil || req.URL == nil {
		return errors.New("refused invalid redirect during MCP probe")
	}
	origScheme, origHost, origPort := mcpURLOrigin(via[0].URL)
	nextScheme, nextHost, nextPort := mcpURLOrigin(req.URL)
	if origScheme == "https" && nextScheme == "http" {
		return errors.New("refused insecure HTTPS-to-HTTP redirect during MCP probe")
	}
	if origScheme != nextScheme || origHost != nextHost || origPort != nextPort {
		return errors.New("refused cross-origin redirect during MCP probe")
	}
	return nil
}

func probeMCPHTTP(ctx context.Context, cfg mcpProbeTarget, secrets mcpProbeLoadedSecrets) mcpProbeResult {
	targetURL := strings.TrimSpace(cfg.URL)
	if err := mcpValidateHTTPURL(targetURL); err != nil {
		return mcpProbeResult{Connected: false, Error: err.Error()}
	}

	httpClient := &http.Client{
		Timeout:       mcpProbeTimeout,
		CheckRedirect: mcpProbeCheckRedirect,
	}

	postRPC := func(body []byte, sessionID string) (status int, nextSessionID string, contentType string, respBody []byte, err error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(body))
		if err != nil {
			return 0, "", "", nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		if sessionID != "" {
			req.Header.Set("Mcp-Session-Id", sessionID)
		}
		for k, v := range secrets.headers {
			req.Header.Set(k, v)
		}

		resp, err := httpClient.Do(req)
		if err != nil {
			return 0, "", "", nil, err
		}
		defer resp.Body.Close()

		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, mcpProbeMaxPayloadBytes+1))
		if readErr != nil {
			return resp.StatusCode, resp.Header.Get("Mcp-Session-Id"), resp.Header.Get("Content-Type"), nil, readErr
		}
		if len(raw) > mcpProbeMaxPayloadBytes {
			return resp.StatusCode, resp.Header.Get("Mcp-Session-Id"), resp.Header.Get("Content-Type"), nil, errors.New("HTTP MCP response exceeds size limit")
		}
		return resp.StatusCode, strings.TrimSpace(resp.Header.Get("Mcp-Session-Id")), resp.Header.Get("Content-Type"), raw, nil
	}

	status, sessionID, contentType, rawBody, err := postRPC(mcpBuildInitializeRequest(), "")
	if err != nil {
		return mcpHTTPTransportError(ctx, err)
	}
	if status >= 400 {
		return mcpProbeResult{
			Connected: false,
			Error:     mcpFormatHTTPStatusHint(status, cfg.Client, contentType, rawBody, secrets.rawValues),
		}
	}

	initResp, isLegacySSE, err := mcpParseHTTPJSONRPCResponse(contentType, rawBody, 1)
	if err != nil {
		if isLegacySSE {
			return mcpProbeResult{
				Connected: false,
				Error:     "Endpoint appears to be a legacy SSE MCP server rather than Streamable HTTP",
			}
		}
		return mcpProbeResult{
			Connected: false,
			Error:     fmt.Sprintf("Invalid MCP initialize HTTP response: %v", err),
		}
	}
	if initResp.Error != nil {
		return mcpProbeResult{
			Connected: false,
			Error:     fmt.Sprintf("MCP initialize error (%d): %s", initResp.Error.Code, initResp.Error.Message),
		}
	}

	var initResult mcpInitializeResult
	_ = json.Unmarshal(initResp.Result, &initResult)
	serverName := ""
	if initResult.ServerInfo != nil {
		serverName = strings.TrimSpace(initResult.ServerInfo.Name)
	}

	// Send notifications/initialized (200, 202, 204 are all valid).
	notifStatus, notifSessionID, notifCT, notifBody, err := postRPC(mcpBuildInitializedNotification(), sessionID)
	if err != nil {
		return mcpHTTPTransportError(ctx, err)
	}
	if notifStatus >= 400 {
		return mcpProbeResult{
			Connected:  false,
			ServerName: serverName,
			Error:      mcpFormatHTTPStatusHint(notifStatus, cfg.Client, notifCT, notifBody, secrets.rawValues),
		}
	}
	if sessionID == "" && notifSessionID != "" {
		sessionID = notifSessionID
	}

	toolsStatus, _, toolsCT, toolsBody, err := postRPC(mcpBuildToolsListRequest(), sessionID)
	if err != nil {
		return mcpHTTPTransportError(ctx, err)
	}
	if toolsStatus >= 400 {
		return mcpProbeResult{
			Connected:  false,
			ServerName: serverName,
			Error:      mcpFormatHTTPStatusHint(toolsStatus, cfg.Client, toolsCT, toolsBody, secrets.rawValues),
		}
	}

	toolsResp, _, err := mcpParseHTTPJSONRPCResponse(toolsCT, toolsBody, 2)
	if err != nil {
		return mcpProbeResult{
			Connected:  false,
			ServerName: serverName,
			Error:      fmt.Sprintf("Invalid MCP tools/list HTTP response: %v", err),
		}
	}

	res := mcpProbeResult{
		Connected:  true,
		ServerName: serverName,
	}
	if toolsResp.Error != nil {
		if toolsResp.Error.Code == -32601 {
			return res
		}
		return mcpProbeResult{
			Connected:  false,
			ServerName: serverName,
			Error:      fmt.Sprintf("MCP tools/list error (%d): %s", toolsResp.Error.Code, toolsResp.Error.Message),
		}
	}

	tools, count := mcpParseToolsList(toolsResp.Result)
	res.Tools = tools
	res.ToolCount = count
	return res
}

func mcpHTTPTransportError(ctx context.Context, err error) mcpProbeResult {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return mcpProbeResult{
			Connected: false,
			Error:     fmt.Sprintf("MCP HTTP probe timed out after %ds", int(mcpProbeTimeout.Seconds())),
		}
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		return mcpProbeResult{
			Connected: false,
			Error:     "MCP HTTP probe canceled",
		}
	}
	return mcpProbeResult{
		Connected: false,
		Error:     fmt.Sprintf("HTTP request failed: %v", err),
	}
}

func mcpFormatHTTPStatusHint(status int, client, contentType string, body []byte, secrets []string) string {
	lowerClient := strings.ToLower(strings.TrimSpace(client))
	switch status {
	case http.StatusUnauthorized:
		if lowerClient == "codex" {
			return "HTTP 401 Unauthorized — authentication required (try `codex mcp login` or configure bearer_token_env_var)"
		}
		return "HTTP 401 Unauthorized — authentication or bearer token required"
	case http.StatusForbidden:
		if lowerClient == "codex" {
			return "HTTP 403 Forbidden — access denied (check credentials or run `codex mcp login`)"
		}
		return "HTTP 403 Forbidden — access denied by MCP server"
	case http.StatusMethodNotAllowed:
		return "HTTP 405 Method Not Allowed — endpoint may be a legacy SSE-only MCP server rather than Streamable HTTP"
	}
	snippet := strings.TrimSpace(mcpScrubSecretValues(string(body), secrets))
	if strings.Contains(strings.ToLower(snippet), "sse") || strings.Contains(strings.ToLower(contentType), "text/event-stream") {
		return fmt.Sprintf("HTTP %d %s — endpoint may expect legacy SSE transport instead of Streamable HTTP", status, http.StatusText(status))
	}
	if len(snippet) > 160 {
		snippet = snippet[:160] + "…"
	}
	if snippet != "" {
		return fmt.Sprintf("HTTP %d %s: %s", status, http.StatusText(status), snippet)
	}
	return fmt.Sprintf("HTTP %d %s", status, http.StatusText(status))
}

func mcpParseHTTPJSONRPCResponse(contentType string, body []byte, wantID int) (mcpJSONRPCResponse, bool, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return mcpJSONRPCResponse{}, false, errors.New("empty response body")
	}

	isSSE := strings.Contains(strings.ToLower(contentType), "text/event-stream")
	if !isSSE && (bytes.HasPrefix(trimmed, []byte("event:")) || bytes.HasPrefix(trimmed, []byte("data:"))) {
		isSSE = true
	}
	if isSSE {
		return mcpParseSSEJSONRPCResponse(body, wantID)
	}

	if trimmed[0] == '[' {
		var batch []mcpJSONRPCResponse
		if err := json.Unmarshal(trimmed, &batch); err != nil {
			return mcpJSONRPCResponse{}, false, err
		}
		for _, item := range batch {
			if mcpJSONRPCIDMatches(item.ID, wantID) {
				return item, false, nil
			}
		}
		return mcpJSONRPCResponse{}, false, fmt.Errorf("no JSON-RPC response matching id %d", wantID)
	}

	var resp mcpJSONRPCResponse
	if err := json.Unmarshal(trimmed, &resp); err != nil {
		return mcpJSONRPCResponse{}, false, err
	}
	if !mcpJSONRPCIDMatches(resp.ID, wantID) {
		return mcpJSONRPCResponse{}, false, fmt.Errorf("unexpected JSON-RPC response id (expected %d)", wantID)
	}
	return resp, false, nil
}

func mcpParseSSEJSONRPCResponse(body []byte, wantID int) (mcpJSONRPCResponse, bool, error) {
	scanner := bufio.NewScanner(bytes.NewReader(body))
	scanner.Buffer(make([]byte, 0, 64*1024), mcpProbeMaxPayloadBytes)

	var eventName string
	var dataLines []string
	sawLegacyEndpoint := false

	flushEvent := func() (mcpJSONRPCResponse, bool) {
		defer func() {
			eventName = ""
			dataLines = nil
		}()
		if strings.EqualFold(strings.TrimSpace(eventName), "endpoint") {
			sawLegacyEndpoint = true
			return mcpJSONRPCResponse{}, false
		}
		if len(dataLines) == 0 {
			return mcpJSONRPCResponse{}, false
		}
		payload := strings.TrimSpace(strings.Join(dataLines, "\n"))
		if payload == "" || payload == "[DONE]" {
			return mcpJSONRPCResponse{}, false
		}
		var resp mcpJSONRPCResponse
		if err := json.Unmarshal([]byte(payload), &resp); err == nil && mcpJSONRPCIDMatches(resp.ID, wantID) {
			return resp, true
		}
		return mcpJSONRPCResponse{}, false
	}

	for scanner.Scan() {
		line := strings.TrimRight(scanner.Text(), "\r")
		if line == "" {
			if resp, ok := flushEvent(); ok {
				return resp, false, nil
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		if val, ok := strings.CutPrefix(line, "event:"); ok {
			eventName = strings.TrimSpace(val)
			continue
		}
		if val, ok := strings.CutPrefix(line, "data:"); ok {
			dataLines = append(dataLines, strings.TrimPrefix(val, " "))
		}
	}
	if resp, ok := flushEvent(); ok {
		return resp, false, nil
	}
	if sawLegacyEndpoint {
		return mcpJSONRPCResponse{}, true, errors.New("received legacy SSE endpoint event")
	}
	return mcpJSONRPCResponse{}, false, fmt.Errorf("no SSE JSON-RPC response matching id %d", wantID)
}

func mcpJSONRPCIDMatches(raw json.RawMessage, want int) bool {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return false
	}
	if n, err := strconv.Atoi(trimmed); err == nil {
		return n == want
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s == strconv.Itoa(want)
	}
	return false
}

func mcpParseToolsList(raw json.RawMessage) ([]string, int) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, 0
	}
	var list mcpToolsListResult
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, 0
	}
	total := len(list.Tools)
	if total == 0 {
		return nil, 0
	}
	limit := total
	if limit > mcpProbeMaxTools {
		limit = mcpProbeMaxTools
	}
	names := make([]string, 0, limit)
	for i := 0; i < limit; i++ {
		name := strings.TrimSpace(list.Tools[i].Name)
		if name != "" {
			names = append(names, name)
		}
	}
	return names, total
}
