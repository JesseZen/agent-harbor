package main

import (
	"errors"

	"github.com/charmbracelet/x/ansi"
)

type responsesFormat string

const (
	responsesAutomatic responsesFormat = "automatic"
	responsesStandard  responsesFormat = "responses"
	responsesLite      responsesFormat = "responses-lite"
)

var errMagpieResponsesLiteUnavailable = errors.New("Responses Lite is unavailable for the saved Magpie route; restore Lite support in Magpie")

func (f responsesFormat) label() string {
	switch f {
	case responsesStandard:
		return "Responses"
	case responsesLite:
		return "Responses Lite"
	default:
		return "Automatic"
	}
}

func (d *sessionDraft) resolveResponsesFormat(supportsLite bool) error {
	if d.ResponsesLiteModel != "" && !supportsLite {
		return errMagpieResponsesLiteUnavailable
	}
	d.ResponsesLiteModel = ""
	switch d.ResponsesFormat {
	case "", responsesAutomatic:
		if supportsLite {
			d.ResponsesFormat = responsesAutomatic
			d.ResponsesLiteModel = d.Model
		}
	case responsesStandard:
	case responsesLite:
		if !supportsLite {
			return errMagpieResponsesLiteUnavailable
		}
		d.ResponsesLiteModel = d.Model
	default:
		return errors.New("invalid Responses format; choose Automatic, Responses or Responses Lite")
	}
	return nil
}

func (s session) responsesFormatLabel() string {
	if s.ResponsesFormat == responsesAutomatic {
		if s.ResponsesLiteModel != "" {
			return "Automatic · Responses Lite"
		}
		return "Automatic · Responses"
	}
	return s.ResponsesFormat.label()
}

func (m harborModel) draftSupportsMagpie() bool {
	return m.selectedClient() == "codex" || m.selectedClient() == claudeClient
}

func (m harborModel) newSessionUsesMagpie() bool {
	return m.draftSupportsMagpie() && m.draft.Connection == "magpie"
}

func (m harborModel) automaticResponsesFormat() responsesFormat {
	if m.draft.Model != "" && m.draft.Instance == m.modelsInstance {
		for _, model := range m.models {
			if model.ID == m.draft.Model {
				if model.SupportsResponsesLite {
					return responsesLite
				}
				return responsesStandard
			}
		}
	}
	return ""
}

func (m harborModel) newSessionOptionsSummary() string {
	valueWidth := m.width - newUIPage(m.width, m.height).controlColumn() - 4
	return m.newSessionOptionsSummaryForWidth(valueWidth)
}

func (m harborModel) newSessionOptionsSummaryForWidth(valueWidth int) string {
	if m.selectedClient() == claudeClient {
		return claudeOptionsValue(m.draft.ClaudeOptions).summary()
	}
	if m.selectedClient() == agyClient {
		return agyOptionsValue(m.draft.AGYOptions).summaryWithoutModel()
	}
	summary := codexOptionsValue(m.draft.CodexOptions).summary()
	if !m.newSessionUsesMagpie() || m.draft.Model == "" {
		return summary
	}
	summary = codexOptionsValue(m.draft.CodexOptions).summaryWithoutReasoning()
	automatic := m.automaticResponsesFormat()
	var format string
	switch m.draft.ResponsesFormat {
	case responsesStandard:
		format = "Responses"
	case responsesLite:
		format = responsesLite.label()
		if automatic != responsesLite {
			format = "Lite unavailable"
		}
	default:
		format = "Format unverified"
		if automatic != "" {
			format = automatic.label()
		}
	}
	const separator = " · "
	remaining := valueWidth - ansi.StringWidth(separator+format)
	if remaining < 8 {
		return format
	}
	return ansi.Truncate(summary, remaining, "…") + separator + format
}
