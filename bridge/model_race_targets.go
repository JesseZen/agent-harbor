package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
)

const (
	modelRaceMagpie = "magpie"
	modelRaceNative = "native"
)

type modelRaceTargetRef struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Client   string `json:"client,omitempty"`
	Label    string `json:"label"`
	Identity string `json:"identity"`
}

type modelRaceNativeTarget struct {
	ref    modelRaceTargetRef
	env    profileClientEnvironment
	binary string
}

func readRaceMagpieRegistry() (magpieRegistry, error) {
	root, err := bridgeHome()
	if err != nil {
		return magpieRegistry{}, err
	}
	// Registry updates replace the file atomically. Race discovery only reads it.
	return readMagpieRegistry(filepath.Join(root, "magpie.json"))
}

func raceMagpieRef(id, name, identity string) modelRaceTargetRef {
	if name == "" {
		name = id
	}
	return modelRaceTargetRef{ID: "magpie:" + id, Kind: modelRaceMagpie, Label: name, Identity: identity}
}

func raceNativeRef(b profileBinding, name string, directories ...string) modelRaceTargetRef {
	hash := func(parts ...string) string {
		return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(parts, "\x00"))))
	}
	label := map[string]string{"codex": "Codex", claudeClient: "Claude", agyClient: "AGY"}[b.Client]
	return modelRaceTargetRef{
		ID:   "native:" + b.Client + ":" + hash(b.WorkspaceID, b.ProfileID, b.Client, b.EnvironmentID),
		Kind: modelRaceNative, Client: b.Client, Label: label + " · " + name,
		Identity: hash(directories...),
	}
}

func raceNativeBinary(env profileClientEnvironment) (string, error) {
	switch env.Binding.Client {
	case "codex":
		return resolveCodexBinary(env.Environment)
	case claudeClient:
		return resolveNeutralCLIBinary(claudeClient, claudeClient, env.Environment)
	case agyClient:
		return nativeAGYPath()
	}
	return "", ErrProfileUnsupported
}

func (m *modelRace) nativeTargets(ctx context.Context, id string) ([]modelRaceNativeTarget, error) {
	service := harborService{}
	profiles, err := service.Profiles()
	if err != nil {
		return nil, err
	}
	var targets []modelRaceNativeTarget
	add := func(ref modelRaceTargetRef, env profileClientEnvironment) {
		if ctx.Err() == nil && env.Executable {
			if binary, err := m.nativeBinary(env); err == nil {
				targets = append(targets, modelRaceNativeTarget{ref: ref, env: env, binary: binary})
			}
		}
	}
	for _, p := range profiles {
		for _, home := range p.Clients {
			switch home.Client {
			case "codex", claudeClient, agyClient:
			default:
				continue
			}
			b := profileBinding{WorkspaceID: p.WorkspaceID, ProfileID: p.ID, Client: home.Client, EnvironmentID: home.ID}
			ref := raceNativeRef(b, p.Name, home.Home, home.HomeIdentity, home.SQLite, home.SQLiteIdentity, home.Runtime, home.RuntimeIdentity)
			if id != "" && ref.ID != id {
				continue
			}
			if env, err := service.ResolveProfileClient(profileClientRequest{Binding: b}); err == nil {
				add(ref, env)
			}
		}
	}

	// The shared directory has no registry binding. Scope its synthetic ID
	// to the state directory so it is stable before and after registry creation.
	root, _ := bridgeHome()
	shared := profileBinding{WorkspaceID: root, Client: claudeClient, ProfileID: "shared-default"}
	sharedID := raceNativeRef(shared, "").ID
	if ctx.Err() == nil && (id == "" || id == sharedID) {
		if env, err := userEnvironment(); err == nil {
			config := claudeConfigRoot(env)
			if identity, err := profileDirectory(config, false); err == nil &&
				checkProfileAliases(profiles, "", profileClientHome{Client: claudeClient, Home: config}) == nil {
				add(raceNativeRef(shared, "Default (shared)", config, identity), profileClientEnvironment{
					Binding: shared, Home: config, Environment: env, Executable: true, Kind: profileExisting,
				})
			}
		}
	}
	return targets, ctx.Err()
}

func (m *modelRace) resolveNativeTarget(ctx context.Context, id string) (modelRaceNativeTarget, error) {
	targets, err := m.nativeTargets(ctx, id)
	if err != nil {
		return modelRaceNativeTarget{}, err
	}
	if len(targets) == 0 {
		return modelRaceNativeTarget{}, errors.New("Native Profile or CLI is unavailable; refresh and choose a target")
	}
	return targets[0], nil
}

var raceClaudeEfforts = []string{"low", "medium", "high", "xhigh", "max"}

func (t modelRaceNativeTarget) catalog(ctx context.Context) ([]catalogModel, error) {
	switch t.ref.Client {
	case "codex":
		return slices.DeleteFunc(cachedCodexModelsIn(t.env.Home), func(m catalogModel) bool { return m.ID == codexDefaultModel }), nil
	case claudeClient:
		return []catalogModel{
			{ID: "sonnet", DisplayName: "Sonnet", SupportedEfforts: raceClaudeEfforts},
			{ID: "opus", DisplayName: "Opus", SupportedEfforts: raceClaudeEfforts},
			{ID: "haiku", DisplayName: "Haiku", SupportedEfforts: raceClaudeEfforts},
		}, nil
	case agyClient:
		return t.agyCatalog(ctx)
	}
	return nil, ErrProfileUnsupported
}

func (run modelRaceRun) slotTarget(slot modelRaceSlot) modelRaceTargetRef {
	if slot.Target != nil {
		return *slot.Target
	}
	return raceMagpieRef(run.InstanceID, "", run.InstanceIdentity)
}
