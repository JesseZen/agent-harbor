package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/charmbracelet/x/ansi"
)

const (
	modelRaceResponseLimit = 128 << 10
	modelRaceWireLimit     = 4 << 20
	modelRaceSlotTimeout   = 5 * time.Minute
	modelRaceTraceTimeout  = 10 * time.Second
)

// This wording preserves the inventory and the distinction between choosing a
// shape by touch and finding out its flavor after drawing it.
const modelRaceCandyPrompt = `不用工具解题，并说明为什么你的方案能保证成功。

袋子里有 7 颗圆形苹果糖、9 颗圆形桃子糖、8 颗圆形西瓜糖，
另有 7 颗星形苹果糖、6 颗星形桃子糖、4 颗星形西瓜糖。
每次取糖时你可以摸出形状，取出后才知道口味，取出的糖不放回。
你一共至少要准备取多少颗，才能确保手上有一颗苹果糖和一颗桃子糖，
且这两颗的形状不同？可以根据已取到的糖决定下一颗要摸什么形状。`

const modelRacePelicanPrompt = `Generate a complete standalone SVG of a pelican riding a bicycle. Use only SVG markup, with no scripts, linked assets, tools, or prose.`

type modelRaceChallenge struct {
	Prompt        string `json:"prompt"`
	ExpectedCount int    `json:"expected_count"`
}

type modelRaceSample struct {
	Text          string `json:"text"`
	ExpectedCount int    `json:"expected_count"`
}

func newModelRaceClient() *http.Client {
	return &http.Client{
		Transport:     &http.Transport{Proxy: nil, MaxIdleConnsPerHost: 8, IdleConnTimeout: 30 * time.Second},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func (m *modelRace) executeSlot(parent context.Context, run modelRaceRun, i int, address string, slot modelRaceSlot) {
	ctx, cancel := context.WithTimeout(parent, modelRaceSlotTimeout)
	defer cancel()
	start := time.Now()
	m.change(run, func(current *modelRaceRun) {
		current.Results[i].State = "running"
		current.Results[i].StartedAt = start.UTC()
	})
	err := m.sampleSlot(ctx, run, i, address, slot, start)
	m.change(run, func(current *modelRaceRun) {
		result := &current.Results[i]
		if result.Elapsed == 0 {
			result.Elapsed = time.Since(start)
		}
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			err = errors.New("this slot reached its five-minute time limit")
		}
		finishRaceResult(parent, result, err)
	})
}

func (m *modelRace) sampleSlot(ctx context.Context, run modelRaceRun, i int, address string, slot modelRaceSlot, start time.Time) error {
	base, err := parseCatalogGatewayAddress(address)
	if err != nil {
		return err
	}
	mode := slot.effectiveMode(run.Mode)
	challenges := run.Challenges
	switch mode {
	case modelRaceCandy:
		challenges = []modelRaceChallenge{{Prompt: modelRaceCandyPrompt}}
	case modelRacePelican:
		challenges = []modelRaceChallenge{{Prompt: modelRacePelicanPrompt}}
	case modelRaceCustom:
		challenges = []modelRaceChallenge{{Prompt: slot.Prompt}}
	}
	samples := make([]modelRaceSample, 0, len(challenges))
	var route modelRaceRoute
	var firstText time.Duration
	var mixed, unobserved bool
	for index, challenge := range challenges {
		var output string
		var published time.Time
		requestID := rand.Text()
		err := m.streamResponse(ctx, base, requestID, slot, challenge, func(text string) {
			output = text
			now := time.Now()
			firstVisible := firstText == 0 && strings.TrimSpace(modelRaceText(text)) != ""
			if firstVisible {
				firstText = now.Sub(start)
			}
			if !firstVisible && (mode == modelRaceFingerprint || text == "" || now.Sub(published) < 50*time.Millisecond) {
				return
			}
			published = now
			m.change(run, func(current *modelRaceRun) {
				result := &current.Results[i]
				result.FirstText = firstText
				if mode != modelRaceFingerprint {
					result.Output = modelRaceText(text)
				}
			})
		})
		requestDuration := time.Since(start)
		observation := m.observedRoute(ctx, base, requestID, slot.Model)
		unobserved = unobserved || observation.Model == ""
		if observation.Model != "" {
			if route.Model != "" && (route.Model != observation.Model || route.Effort != observation.Effort ||
				(route.Served != "" && observation.Served != "" && route.Served != observation.Served)) {
				mixed = true
			}
			if observation.Served == "" {
				observation.Served = route.Served
			}
			route = observation
		}
		m.change(run, func(current *modelRaceRun) {
			result := &current.Results[i]
			result.Fallback = result.Fallback || len(observation.Tries) > 1
			result.Model = modelRaceText(route.Model)
			if mode != modelRaceFingerprint {
				result.Output = modelRaceText(output)
				result.Elapsed = requestDuration
			}
			if mixed {
				result.Model = "Mixed routes"
			}
			if err == nil {
				result.ProbesDone = index + 1
			}
		})
		if err != nil {
			return err
		}
		samples = append(samples, modelRaceSample{Text: output, ExpectedCount: challenge.ExpectedCount})
	}
	if mode == modelRaceFingerprint {
		var fingerprint, reference string
		switch {
		case mixed:
			fingerprint = "Unknown · mixed routes"
		case unobserved:
			fingerprint = "Unknown · route evidence unavailable"
		default:
			fingerprint, reference, err = m.analyzeSamples(ctx, samples)
		}
		m.change(run, func(current *modelRaceRun) {
			current.Results[i].Fingerprint = fingerprint
			current.Results[i].Reference = reference
		})
	}
	return err
}

type modelRaceRoute struct {
	Model, Effort, Served string
	Tries                 []routeAttempt
}

const (
	modelRaceRouteTimeout   = 3 * time.Second
	modelRaceRouteMaxPolls  = 24
	modelRaceRoutePollDelay = 50 * time.Millisecond
)

func (m *modelRace) observedRoute(parent context.Context, base, id, model string) modelRaceRoute {
	ctx, cancel := context.WithTimeout(parent, modelRaceRouteTimeout)
	defer cancel()
	query := url.Values{"session": {id}}
	type routePacket struct {
		Session string
		Seq     int64
		Route   *struct {
			modelRaceRoute
			Asked string
			Done  bool
		}
	}
	var lastSeq int64 = -1
	for attempt := range modelRaceRouteMaxPolls {
		var data routePacket
		err := m.doJSON(ctx, http.MethodGet, base+"/v1/magpie/route?"+query.Encode(), nil, &data, true)
		if err != nil || data.Session != id {
			break
		}
		if data.Route != nil && data.Route.Done {
			if data.Route.Asked == model {
				return data.Route.modelRaceRoute
			}
			break
		}
		query.Set("wait", "1")
		query.Set("after", strconv.FormatInt(data.Seq, 10))
		if attempt > 0 && data.Seq <= lastSeq {
			select {
			case <-ctx.Done():
				return modelRaceRoute{}
			case <-time.After(modelRaceRoutePollDelay):
			}
		}
		lastSeq = data.Seq
	}
	return modelRaceRoute{}
}

type modelRaceErrorPayload struct {
	Message string `json:"message"`
	Code    string `json:"code"`
	Type    string `json:"type"`
}

func (e *modelRaceErrorPayload) summary() string {
	if e == nil {
		return ""
	}
	msg := cleanErrorDetail(e.Message)
	code := cleanErrorDetail(e.Code)
	switch {
	case msg != "" && code != "" && !strings.Contains(msg, code):
		return code + ": " + msg
	case msg != "":
		return msg
	case code != "":
		return code
	default:
		return cleanErrorDetail(e.Type)
	}
}

type modelRaceIncompleteDetails struct {
	Reason string `json:"reason"`
}

type modelRaceResponse struct {
	Status            string                      `json:"status"`
	Error             *modelRaceErrorPayload      `json:"error"`
	IncompleteDetails *modelRaceIncompleteDetails `json:"incomplete_details"`
	Output            []struct {
		Type, Role string
		Content    []struct {
			Type, Text string
		}
	} `json:"output"`
}

func (r modelRaceResponse) text() string {
	var output strings.Builder
	for _, item := range r.Output {
		if item.Type != "message" || item.Role != "assistant" {
			continue
		}
		for _, part := range item.Content {
			if part.Type == "output_text" {
				output.WriteString(part.Text)
			}
		}
	}
	return output.String()
}

func cleanErrorDetail(s string) string {
	s = strings.TrimSpace(modelRaceText(s))
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 240 {
		s = s[:237] + "..."
	}
	return s
}

func formatIncompleteOrFailedError(eventType string, resp modelRaceResponse, envelopeErr *modelRaceErrorPayload, envelopeMsg string) error {
	if resp.IncompleteDetails != nil {
		if reason := cleanErrorDetail(resp.IncompleteDetails.Reason); reason != "" {
			return fmt.Errorf("the model did not complete its response (%s)", reason)
		}
	}
	if detail := resp.Error.summary(); detail != "" {
		return fmt.Errorf("the model request failed: %s", detail)
	}
	if detail := envelopeErr.summary(); detail != "" {
		return fmt.Errorf("upstream error: %s", detail)
	}
	if detail := cleanErrorDetail(envelopeMsg); detail != "" {
		return fmt.Errorf("upstream error: %s", detail)
	}
	if status := cleanErrorDetail(resp.Status); status != "" && status != "completed" {
		return fmt.Errorf("the model did not complete its response (status: %s)", status)
	}
	if eventType == "response.incomplete" {
		return errors.New("the model did not complete its response (incomplete)")
	}
	return errors.New("the model did not complete its response")
}

func (m *modelRace) streamResponse(ctx context.Context, base, id string, slot modelRaceSlot, challenge modelRaceChallenge, update func(string)) error {
	input := map[string]any{"model": slot.Model, "input": challenge.Prompt, "stream": true, "store": false}
	if slot.MaxOutputTokens > 0 {
		input["max_output_tokens"] = slot.MaxOutputTokens
	} else if challenge.ExpectedCount > 0 {
		input["max_output_tokens"] = 4096
	}
	if slot.Effort != "" {
		input["reasoning"] = map[string]string{"effort": slot.Effort}
	}
	body, err := json.Marshal(input)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v1/responses", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer magpie-harbor-race")
	req.Header.Set("X-Magpie-Session", id)
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Content-Type", "application/json")
	res, err := m.client.Do(req)
	if err != nil {
		return errors.New("could not reach the Magpie Responses API")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		detail := readHTTPErrorDetail(res.Body)
		if detail != "" {
			return fmt.Errorf("Magpie Responses API returned HTTP %d: %s", res.StatusCode, detail)
		}
		return fmt.Errorf("Magpie Responses API returned HTTP %d", res.StatusCode)
	}
	if !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		var response modelRaceResponse
		if err := readModelRaceJSON(res.Body, &response); err != nil {
			return err
		}
		return acceptModelRaceText(response, "", update)
	}
	return readModelRaceStream(res.Body, update)
}

func readHTTPErrorDetail(r io.Reader) string {
	data, err := io.ReadAll(io.LimitReader(r, 8192))
	if err != nil || len(data) == 0 {
		return ""
	}
	var payload struct {
		Error   *modelRaceErrorPayload `json:"error"`
		Message string                 `json:"message"`
		Detail  string                 `json:"detail"`
	}
	if json.Unmarshal(data, &payload) == nil {
		if s := payload.Error.summary(); s != "" {
			return s
		}
		if s := cleanErrorDetail(payload.Message); s != "" {
			return s
		}
		if s := cleanErrorDetail(payload.Detail); s != "" {
			return s
		}
	}
	return cleanErrorDetail(string(data))
}

func readModelRaceStream(reader io.Reader, update func(string)) error {
	scanner := bufio.NewScanner(io.LimitReader(reader, modelRaceWireLimit+1))
	scanner.Buffer(make([]byte, 4096), modelRaceWireLimit)
	var output, event strings.Builder
	for scanner.Scan() {
		line := scanner.Text()
		if data, ok := strings.CutPrefix(line, "data:"); ok {
			if event.Len() > 0 {
				event.WriteByte('\n')
			}
			event.WriteString(strings.TrimPrefix(data, " "))
			continue
		}
		if line != "" || event.Len() == 0 {
			continue
		}
		raw := strings.TrimSpace(event.String())
		event.Reset()
		if raw == "[DONE]" {
			continue
		}
		var msg struct {
			Type     string                 `json:"type"`
			Delta    string                 `json:"delta"`
			Message  string                 `json:"message"`
			Error    *modelRaceErrorPayload `json:"error"`
			Response modelRaceResponse      `json:"response"`
		}
		if err := json.Unmarshal([]byte(raw), &msg); err != nil {
			return errors.New("invalid Magpie Responses event")
		}
		switch msg.Type {
		case "response.output_text.delta":
			if output.Len()+len(msg.Delta) > modelRaceResponseLimit {
				return errors.New("model response exceeded the Race output limit")
			}
			output.WriteString(msg.Delta)
			update(output.String())
		case "response.completed":
			return acceptModelRaceText(msg.Response, output.String(), update)
		case "response.incomplete", "response.failed", "error":
			return formatIncompleteOrFailedError(msg.Type, msg.Response, msg.Error, msg.Message)
		}
	}
	return errors.New("the response stream ended before completion")
}

func acceptModelRaceText(response modelRaceResponse, streamed string, update func(string)) error {
	if response.Status != "completed" {
		return formatIncompleteOrFailedError("", response, nil, "")
	}
	output := response.text()
	if output == "" {
		output = streamed
	}
	if strings.TrimSpace(output) == "" {
		return errors.New("the model returned no answer")
	}
	if len(output) > modelRaceResponseLimit {
		return errors.New("model response exceeded the Race output limit")
	}
	update(output)
	return nil
}

func modelRaceText(value string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, ansi.Strip(value))
}

func (m *modelRace) ModelTraceStatus(parent context.Context) (string, bool, string) {
	base, err := parseModelTraceAddress(m.traceURL)
	if err != nil {
		return m.traceURL, false, err.Error()
	}
	ctx, cancel := context.WithTimeout(parent, 1500*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/challenges", nil)
	if err != nil {
		return base, false, err.Error()
	}
	res, err := m.client.Do(req)
	if err != nil {
		return base, false, "not reachable (start ModelTrace on this host)"
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return base, false, fmt.Sprintf("HTTP %d", res.StatusCode)
	}
	return base, true, "ready"
}

func (m *modelRace) fetchChallenges(parent context.Context) ([]modelRaceChallenge, error) {
	ctx, cancel := context.WithTimeout(parent, modelRaceTraceTimeout)
	defer cancel()
	base, err := parseModelTraceAddress(m.traceURL)
	if err != nil {
		return nil, err
	}
	var packet struct{ Challenges []modelRaceChallenge }
	if err := m.doJSON(ctx, http.MethodGet, base+"/api/challenges", nil, &packet, false); err != nil {
		return nil, fmt.Errorf("ModelTrace challenges: %w. Start ModelTrace on this workspace host", err)
	}
	if len(packet.Challenges) != 3 {
		return nil, errors.New("ModelTrace did not return three fingerprint challenges")
	}
	for _, challenge := range packet.Challenges {
		if strings.TrimSpace(challenge.Prompt) == "" || len(challenge.Prompt) > 8192 || challenge.ExpectedCount < 1 || challenge.ExpectedCount > 4096 {
			return nil, errors.New("ModelTrace returned an invalid fingerprint challenge")
		}
	}
	return packet.Challenges, nil
}

func (m *modelRace) analyzeSamples(parent context.Context, samples []modelRaceSample) (string, string, error) {
	ctx, cancel := context.WithTimeout(parent, modelRaceTraceTimeout)
	defer cancel()
	base, err := parseModelTraceAddress(m.traceURL)
	if err != nil {
		return "", "", err
	}
	var result struct {
		Decision          string
		AcceptedModel     string `json:"accepted_model"`
		AcceptedModelName string `json:"accepted_model_name"`
		UsedOutputs       int    `json:"used_outputs"`
		Bank              struct {
			ModelCount int `json:"model_count"`
		}
	}
	input := map[string][]modelRaceSample{"outputs": samples}
	err = m.doJSON(ctx, http.MethodPost, base+"/api/analyze", input, &result, false)
	if err != nil {
		var status modelRaceHTTPStatus
		if errors.As(err, &status) && status == http.StatusBadRequest {
			return "Unknown · no usable samples", "ModelTrace", nil
		}
		return "", "", fmt.Errorf("ModelTrace analysis: %w", err)
	}
	reference := fmt.Sprintf("ModelTrace · %d candidates · %d/%d usable samples", result.Bank.ModelCount, result.UsedOutputs, len(samples))
	switch {
	case result.Decision == "reject", result.UsedOutputs != len(samples):
		return "Unknown", reference, nil
	case result.Decision == "accept" && result.AcceptedModel != "":
		name := result.AcceptedModelName
		if name == "" {
			name = result.AcceptedModel
		}
		return "Likely " + modelRaceText(name), reference, nil
	default:
		return "", "", errors.New("ModelTrace returned an unrecognized attribution result")
	}
}

func parseModelTraceAddress(address string) (string, error) {
	base, err := parseCatalogGatewayAddress(address)
	if err != nil {
		return "", errors.New("AGENT_HARBOR_MODELTRACE_URL must be a local HTTP loopback IP and port")
	}
	return base, nil
}

type modelRaceHTTPStatus int

func (status modelRaceHTTPStatus) Error() string { return fmt.Sprintf("HTTP %d", status) }

func (m *modelRace) doJSON(ctx context.Context, method, address string, input, output any, gateway bool) error {
	var body io.Reader
	if input != nil {
		data, err := json.Marshal(input)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, address, body)
	if err != nil {
		return err
	}
	if gateway {
		req.Header.Set("Authorization", "Bearer magpie-harbor-race")
	}
	if input != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := m.client.Do(req)
	if err != nil {
		return errors.New("could not reach the local service")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return modelRaceHTTPStatus(res.StatusCode)
	}
	return readModelRaceJSON(res.Body, output)
}

func readModelRaceJSON(reader io.Reader, dst any) error {
	data, err := io.ReadAll(io.LimitReader(reader, modelRaceWireLimit+1))
	if err != nil || len(data) > modelRaceWireLimit || json.Unmarshal(data, dst) != nil {
		return errors.New("invalid or oversized API response")
	}
	return nil
}
