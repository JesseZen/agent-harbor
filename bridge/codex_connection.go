package main

import (
	"context"
	"errors"
	"strconv"
	"strings"
)

func (h harborService) ProfileCodexConnection(ctx context.Context, req profileClientRequest) (string, error) {
	result, err := h.ProfileCodexAccounts(ctx, codexAccountRequest{Profile: req.Binding, Action: "prepare-login"}, nil, nil, nil)
	if err != nil {
		return "", err
	}
	switch result.State {
	case "signed-out":
		return "api", nil
	case "selected":
		return "caller", nil
	default:
		return "", errors.New("login is expired, unavailable or unconfirmed; repair it or explicitly select Not signed in")
	}
}

// The Profile's selected login affects new connections only. Recovery consumes
// the persisted form; it never calls ProfileCodexConnection again.
func (h harborService) ProfileMagpieCatalog(ctx context.Context, req profileClientRequest, instanceID string) ([]catalogModel, error) {
	form, err := h.ProfileCodexConnection(ctx, req)
	if err != nil {
		return nil, err
	}
	env, err := h.ResolveProfileClient(req)
	if err != nil {
		return nil, err
	}
	registry, err := loadMagpieRegistry()
	if err != nil {
		return nil, err
	}
	instance, ok := registry.find(instanceID)
	if !ok {
		return nil, errors.New("Magpie instance not found")
	}
	if instance.Kind == "managed" {
		if err := requireManagedAntigravityIsolation(instance.Address); err != nil {
			return nil, err
		}
	}
	if env.Kind == profileIsolated {
		if err := requireProfileSafeGateway(instance.Address); err != nil {
			return nil, err
		}
	}
	var official func() []catalogModel
	if form == "caller" {
		if err := requireCallerOnlyGateway(instance.Address); err != nil {
			return nil, err
		}
		official = func() []catalogModel { return cachedCodexModelsIn(env.Home) }
	}
	models, err := fetchCatalogWithOfficial(instance.Address, official)
	if err != nil {
		return nil, err
	}
	enrichCatalogEfforts(instance.Address, models)
	return models, nil
}

func enrichCatalogEfforts(address string, models []catalogModel) {
	enrichCatalogEffortsContext(context.Background(), address, models)
}

func enrichCatalogEffortsContext(ctx context.Context, address string, models []catalogModel) {
	if len(models) == 0 {
		return
	}
	_, codexModels, err := fetchMagpieCodexCatalogContext(ctx, address, false)
	if err != nil || len(codexModels) == 0 {
		return
	}
	type meta struct {
		description   string
		defaultEffort string
		efforts       []string
		effortDescs   map[string]string
	}
	bySlug := make(map[string]meta, len(codexModels))
	for _, cm := range codexModels {
		if cm.Slug == "" {
			continue
		}
		var efforts []string
		var effortDescs map[string]string
		for _, level := range cm.Levels {
			before := len(efforts)
			efforts = appendCodexEffort(efforts, level.Effort)
			if len(efforts) > before && strings.TrimSpace(level.Description) != "" {
				if effortDescs == nil {
					effortDescs = map[string]string{}
				}
				effortDescs[level.Effort] = strings.TrimSpace(level.Description)
			}
		}
		bySlug[cm.Slug] = meta{
			description:   strings.TrimSpace(cm.Description),
			defaultEffort: strings.TrimSpace(cm.DefaultEffort),
			efforts:       efforts,
			effortDescs:   effortDescs,
		}
	}
	for i := range models {
		info, ok := bySlug[models[i].ID]
		if !ok {
			continue
		}
		if models[i].Description == "" && info.description != "" {
			models[i].Description = info.description
		}
		if models[i].DefaultEffort == "" && info.defaultEffort != "" {
			models[i].DefaultEffort = info.defaultEffort
		}
		if len(models[i].SupportedEfforts) == 0 && len(info.efforts) > 0 {
			models[i].SupportedEfforts = info.efforts
		}
		if len(models[i].EffortDescriptions) == 0 && len(info.effortDescs) > 0 {
			models[i].EffortDescriptions = info.effortDescs
		}
	}
}

// A separate upstream-supported provider uses the gateway credential, never an
// OpenAI key or ChatGPT token. Keep model_provider pinned to agent_harbor_magpie
// on resume so signed-out Codex does not fall back to the default openai provider
// and block on login; do not reapply the initial model on resume.
func apiOnlyCodexArgs(s session, kind launchKind) []string {
	base := strings.TrimSuffix(strings.TrimRight(s.MagpieURL, "/"), "/v1") + "/v1"
	settings := []string{
		`model_providers.agent_harbor_magpie.name="Magpie"`,
		"model_providers.agent_harbor_magpie.base_url=" + strconv.Quote(base),
		`model_providers.agent_harbor_magpie.wire_api="responses"`,
		`model_providers.agent_harbor_magpie.env_key="AGENT_HARBOR_MAGPIE_KEY"`,
		"model_providers.agent_harbor_magpie.requires_openai_auth=false",
		"model_providers.agent_harbor_magpie.supports_websockets=false",
		`model_provider="agent_harbor_magpie"`,
	}
	if kind == newConversation {
		settings = append(settings, "model="+strconv.Quote(s.MagpieModel))
	}
	args := []string{}
	for _, setting := range settings {
		args = append(args, "-c", setting)
	}
	return args
}

func catalogForDraft(service applicationService, draft sessionDraft, id string) ([]catalogModel, error) {
	if draft.Client == claudeClient {
		binding := draft.Profile
		if binding != nil && binding.EnvironmentID == "" {
			// The isolated Claude environment is provisioned only on submission.
			binding = nil
		}
		return service.ClaudeMagpieCatalog(context.Background(), binding, id)
	}
	if draft.Profile == nil {
		return service.Catalog(id)
	}
	scoped, ok := service.(interface {
		ProfileMagpieCatalog(context.Context, profileClientRequest, string) ([]catalogModel, error)
	})
	if !ok {
		return nil, ErrProfileNotReady
	}
	return scoped.ProfileMagpieCatalog(context.Background(), profileClientRequest{Binding: *draft.Profile}, id)
}
