package main

import (
	"context"
	"errors"
	"time"
)

type sessionOptionsEdit struct {
	Codex                 *codexSessionUpdate `json:"codex,omitempty"`
	AGY                   *agyOptions         `json:"agy,omitempty"`
	ClaudeModel           string              `json:"claude_model,omitempty"`
	ClaudeOptions         *claudeOptions      `json:"claude_options,omitempty"`
	ReviewedClaudeBinding string              `json:"reviewed_claude_binding,omitempty"`
}

type sessionOptionsEditor interface {
	SaveSessionCodexUpdate(sessionView, codexSessionUpdate) error
	SaveSessionAGYOptions(sessionView, agyOptions) error
	SaveSessionClaudeModel(sessionView, string) error
}

func (edit sessionOptionsEdit) client() string {
	// Model selection is a separate reviewed transaction.
	if edit.ClaudeModel != "" && edit.ClaudeOptions != nil {
		return ""
	}
	claude := edit.ClaudeModel != "" || edit.ClaudeOptions != nil
	switch {
	case edit.Codex != nil && edit.AGY == nil && !claude:
		return "codex"
	case edit.AGY != nil && edit.Codex == nil && !claude:
		return agyClient
	case claude && edit.Codex == nil && edit.AGY == nil:
		return claudeClient
	default:
		return ""
	}
}

type resolvedSessionOptions struct {
	codex               *resolvedCodexUpdate
	agy                 *agyOptions
	claudeOptions       *claudeOptions
	claudeModel         string
	claudeStrictBinding string
}

func (h harborService) prepareSessionOptions(ctx context.Context, expected session, edit sessionOptionsEdit) (resolvedSessionOptions, error) {
	if expected.Archived || expected.Profile == nil || expected.Profile.Client != expected.CLI || edit.client() != expected.CLI {
		return resolvedSessionOptions{}, errors.New("session options require a stopped session and its reviewed Profile and client")
	}
	switch expected.CLI {
	case "codex":
		resolved, err := h.validateCodexSessionUpdate(ctx, sessionView{session: expected}, *edit.Codex)
		return resolvedSessionOptions{codex: &resolved}, err
	case agyClient:
		return resolvedSessionOptions{agy: edit.AGY}, edit.AGY.validate(agyClient, true)
	case claudeClient:
		choice := resolvedSessionOptions{claudeModel: edit.ClaudeModel, claudeOptions: edit.ClaudeOptions}
		if err := claudeOptionsValue(edit.ClaudeOptions).validate(expected.CLI); err != nil {
			return choice, err
		}
		if o := claudeOptionsValue(edit.ClaudeOptions); o != (claudeOptions{}) {
			env, err := sessionClientEnvironment(expected)
			if err != nil {
				return choice, err
			}
			if claudeMagpieSession(expected) {
				env.Environment = claudeMagpieEnvironment(env.Environment)
			}
			binary, err := resolveNeutralCLIBinary(claudeClient, claudeClient, env.Environment)
			if err != nil {
				return choice, err
			}
			if _, err = o.launchArgs(binary, expected.WorkingDirectory, env.Environment); err != nil {
				return choice, err
			}
		}
		if edit.ClaudeModel == "" {
			if edit.ReviewedClaudeBinding != "" {
				return choice, errors.New("cannot change a route binding with launch options")
			}
			return choice, nil
		}
		if err := validateClaudeSessionModel(ctx, expected, edit.ClaudeModel); err != nil {
			return choice, err
		}
		if wantsStrictClaude(expected, "") {
			var err error
			choice.claudeStrictBinding, err = reviewManagedStrictChange(ctx, expected, edit.ClaudeModel, edit.ReviewedClaudeBinding)
			if err != nil {
				return choice, err
			}
		}
		return choice, nil
	default:
		return resolvedSessionOptions{}, ErrProfileUnsupported
	}
}

func (edit resolvedSessionOptions) updatesCodexProfile(s session) bool {
	return edit.codex != nil && edit.codex.modelChanged && s.Mode == "magpie" && !joinedCodex(s)
}

func (edit resolvedSessionOptions) apply(current *session) error {
	switch {
	case edit.codex != nil:
		r := edit.codex
		current.CodexOptions = r.options.saved()
		if r.modelChanged {
			current.MagpieModel = r.model
			if joinedCodex(*current) {
				current.MagpieModelOverride = r.model != codexDefaultModel
			}
		}
		if r.responsesChanged {
			current.ResponsesFormat = r.responsesFormat
			current.ResponsesLiteModel = r.responsesLiteModel
		}
	case edit.agy != nil:
		current.AGYOptions = edit.agy.saved()
	case edit.claudeModel != "":
		if current.ClaudeEnvironment == nil {
			return ErrProfileIdentity
		}
		evidence, err := claudeMagpieConnectionEvidence(*current)
		if err != nil {
			return err
		}
		updated := *current.ClaudeEnvironment
		if updated.StrictRouteBinding != "" && !validStrictRouteToken(edit.claudeStrictBinding) {
			return errNoStrictMagpie
		}
		updated.StrictRouteBinding = edit.claudeStrictBinding
		updated.AuthMethod, updated.BaseURL = evidence.AuthMethod, evidence.BaseURL
		updated.MagpieURL, updated.MagpieModel = evidence.MagpieURL, edit.claudeModel
		current.ClaudeEnvironment = &updated
		current.MagpieModel, current.MagpieModelOverride = edit.claudeModel, true
	}
	if edit.claudeOptions != nil {
		current.ClaudeOptions = edit.claudeOptions.saved()
	}
	return nil
}

func withStoppedSessionOptions(ctx context.Context, expected session, fn func(profileClientEnvironment) error) error {
	release, err := acquireProfileClient(ctx, *expected.Profile)
	if err != nil {
		return err
	}
	defer release()
	env, err := sessionClientEnvironment(expected)
	if err != nil {
		return err
	}
	if !env.Executable {
		return ErrProfileNotReady
	}
	lock, err := lockSession(expected.ID)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := validateStoppedSessionContext(ctx, expected); err != nil {
		return err
	}
	return fn(env)
}

func (h harborService) saveSessionOptionsDirect(expected session, draft sessionOptionsEdit) error {
	if expected.CodexProfileSync != nil {
		return errCodexProfileSyncPending
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	edit, err := h.prepareSessionOptions(ctx, expected, draft)
	if err != nil {
		return err
	}
	root, err := bridgeHome()
	if err != nil {
		return err
	}
	return withStoppedSessionOptions(ctx, expected, func(env profileClientEnvironment) error {
		if edit.updatesCodexProfile(expected) {
			if err := updateMagpieCodexProfileModel(expected.ID, edit.codex.model, edit.codex.options.ReasoningEffort, expected.Started, env.Environment); err != nil {
				return err
			}
		}
		return editSessionMetadata(root, expected.ID, func(current *session) error {
			if !sameSession(*current, expected) {
				return errors.New("session changed; review it again")
			}
			return edit.apply(current)
		})
	})
}
