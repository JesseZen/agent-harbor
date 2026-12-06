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

	"github.com/Ikaleio/dubias/sdk/go"
	"github.com/charmbracelet/x/ansi"
)

const (
	modelRaceResponseLimit = 128 << 10
	modelRaceWireLimit     = 4 << 20
	modelRaceSlotTimeout   = 5 * time.Minute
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

func newModelRaceClient() *http.Client {
	return &http.Client{
		Transport:     &http.Transport{Proxy: nil, MaxIdleConnsPerHost: 8, IdleConnTimeout: 30 * time.Second},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func (m *modelRace) executeSlot(parent context.Context, run modelRaceRun, i int, probe modelRaceProbe, slot modelRaceSlot, bank modelRaceReference) {
	ctx, cancel := context.WithTimeout(parent, modelRaceSlotTimeout)
	defer cancel()
	start := time.Now()
	m.change(run, func(current *modelRaceRun) {
		current.Results[i].State = "running"
		current.Results[i].StartedAt = start.UTC()
	})
	err := m.sampleSlot(ctx, run, i, probe, slot, start, bank)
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

func (m *modelRace) sampleSlot(ctx context.Context, run modelRaceRun, i int, probe modelRaceProbe, slot modelRaceSlot, start time.Time, bank modelRaceReference) error {
	mode := slot.effectiveMode(run.Mode)
	challenges := run.Challenges
	switch mode {
	case modelRaceCandy:
		challenges = []lmfpd.Challenge{{Prompt: modelRaceCandyPrompt}}
	case modelRacePelican:
		challenges = []lmfpd.Challenge{{Prompt: modelRacePelicanPrompt}}
	case modelRaceCustom:
		challenges = []lmfpd.Challenge{{Prompt: slot.Prompt}}
	}
	samples := make([]lmfpd.Output, 0, len(challenges))
	var route modelRaceRoute
	var firstText time.Duration
	var mixed, unobserved bool
	for index, challenge := range challenges {
		var output string
		var published time.Time
		observation, warning, err := probe(ctx, slot, challenge, func(text string) {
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
		requestDuration := observation.finishedAt.Sub(start)
		unobserved = unobserved || (slot.Target.Kind == modelRaceMagpie && observation.Model == "")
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
			if warning != "" && !strings.Contains(result.Warning, warning) {
				result.Warning = strings.TrimSpace(result.Warning + " " + warning)
			}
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
		samples = append(samples, lmfpd.Output{Text: output, ExpectedCount: challenge.ExpectedCount})
	}
	var err error
	if mode == modelRaceFingerprint {
		var fingerprint, reference string
		if mixed {
			fingerprint = "Unknown · mixed routes"
		} else {
			fingerprint, reference, err = bank.analyze(samples)
			if err == nil && unobserved {
				reference += " · route unverified"
			}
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
	finishedAt            time.Time
}

const (
	modelRaceRouteTimeout   = 3 * time.Second
	modelRaceRouteMaxPolls  = 24
	modelRaceRoutePollDelay = 50 * time.Millisecond
)

func (m *modelRace) magpieProbe(base string) modelRaceProbe {
	return func(ctx context.Context, slot modelRaceSlot, challenge lmfpd.Challenge, update func(string)) (modelRaceRoute, string, error) {
		id := rand.Text()
		err := m.streamResponse(ctx, base, id, slot, challenge, update)
		finishedAt := time.Now()
		observation := m.observedRoute(ctx, base, id, slot.Model)
		observation.finishedAt = finishedAt
		return observation, "", err
	}
}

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
		err := m.getRouteJSON(ctx, base+"/v1/magpie/route?"+query.Encode(), &data)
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

func (m *modelRace) streamResponse(ctx context.Context, base, id string, slot modelRaceSlot, challenge lmfpd.Challenge, update func(string)) error {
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

func (m *modelRace) getRouteJSON(ctx context.Context, address string, output any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer magpie-harbor-race")
	res, err := m.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", res.StatusCode)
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
