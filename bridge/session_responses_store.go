package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
)

// Older running panes rewrite sessions.json using their original schema. Keep
// the launch format under the same store lock in a file they do not write.
type sessionResponsesFormats map[string]savedResponsesFormat

type savedResponsesFormat struct {
	Format    responsesFormat `json:"format,omitempty"`
	LiteModel string          `json:"lite_model,omitempty"`
}

func readSessionResponses(path string) (sessionResponsesFormats, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var formats sessionResponsesFormats
	if err := json.Unmarshal(data, &formats); err != nil {
		return nil, fmt.Errorf("invalid session Responses formats: %w", err)
	}
	return formats, nil
}

func (formats sessionResponsesFormats) restore(sessions []session) {
	for i := range sessions {
		s := &sessions[i]
		if saved, ok := formats[s.ID]; ok && s.CLI == "codex" && s.Mode == "magpie" && s.ResponsesFormat == "" && s.ResponsesLiteModel == "" {
			s.ResponsesFormat, s.ResponsesLiteModel = saved.Format, saved.LiteModel
		}
	}
}

func (formats sessionResponsesFormats) save(path string, sessions []session) error {
	next := make(sessionResponsesFormats)
	for _, s := range sessions {
		if s.ResponsesFormat != "" || s.ResponsesLiteModel != "" {
			next[s.ID] = savedResponsesFormat{Format: s.ResponsesFormat, LiteModel: s.ResponsesLiteModel}
		}
	}
	if maps.Equal(formats, next) {
		return nil
	}
	data, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return err
	}
	return writeStateFile(path, append(data, '\n'))
}
