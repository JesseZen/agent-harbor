package main

import (
	"context"
)

func canEditCodexOptions(v sessionView) bool {
	return !v.External && !v.Archived && v.CLI == "codex" && v.Profile != nil && !v.Running && (v.Runtime.Presence == "not_started" || v.Runtime.Presence == "confirmed_exit" || v.Runtime.Presence == "historical_exit")
}

func (h harborService) SaveSessionCodexOptions(expected sessionView, options codexOptions) error {
	return h.SaveSessionCodexUpdate(expected, codexSessionUpdate{Options: options})
}

func (rpc *codexConfigPipe) savedCodexModel(s session) (string, string, error) {
	if s.Conversation == nil || s.Conversation.Reference.Agent != "codex" || s.Conversation.Reference.Kind != "id" || !validCodexID(s.Conversation.Reference.Value) {
		return "", "", &codexOptionError{"Reasoning", "the saved conversation's model cannot be verified"}
	}
	id := s.Conversation.Reference.Value
	var reply struct {
		Thread struct{ ID, Model, ModelProvider string }
	}
	if err := rpc.call("thread/read", map[string]string{"threadId": id}, &reply); err != nil || reply.Thread.ID != id || !selectionTextValid(reply.Thread.Model, 512) {
		return "", "", &codexOptionError{"Reasoning", "the saved conversation's model is unavailable; clear the reasoning override to resume"}
	}
	return reply.Thread.Model, reply.Thread.ModelProvider, nil
}

func (h harborService) SessionCodexReasoningChoices(s session) (codexReasoningChoices, error) {
	return h.SessionCodexReasoningChoicesForModel(s, "")
}

func (h harborService) SessionCodexReasoningChoicesForModel(s session, overrideModel string) (codexReasoningChoices, error) {
	if s.Profile == nil || s.Profile.Client != "codex" || s.CLI != "codex" {
		return codexReasoningChoices{}, ErrProfileUnsupported
	}
	kind := newConversation
	if s.Started {
		kind = resumeConversation
	}
	var arguments []string
	if joinedCodex(s) {
		if err := requireCallerOnlyGateway(s.MagpieURL); err != nil {
			return codexReasoningChoices{}, err
		}
		arguments = joinedCodexArgs(s, kind)
	} else if s.Mode == "magpie" {
		arguments = apiOnlyCodexArgs(s, kind)
	}
	var choices codexReasoningChoices
	err := h.withCodexDraftClient(s, func(ctx context.Context, env profileClientEnvironment) error {
		return withCodexConfigPipe(ctx, "", env, s.WorkingDirectory, arguments, func(rpc *codexConfigPipe) error {
			read, err := rpc.config(s.WorkingDirectory)
			if err != nil {
				return err
			}
			model := initialCodexOptionModel(s, read)
			provider := configValue[string](read.Config, "model_provider")
			if overrideModel != "" && s.Mode == "magpie" {
				if overrideModel == codexDefaultModel {
					model = configValue[string](read.Config, "model")
				} else {
					model = overrideModel
				}
			} else if kind == resumeConversation {
				if s.Mode == "magpie" && s.MagpieModelOverride && s.MagpieModel != "" && s.MagpieModel != codexDefaultModel {
					model = s.MagpieModel
				} else {
					model, provider, err = rpc.savedCodexModel(s)
					if err != nil {
						return err
					}
				}
			}
			choices, err = sessionCodexReasoning(rpc, s, model, provider)
			return err
		})
	})
	return choices, err
}
