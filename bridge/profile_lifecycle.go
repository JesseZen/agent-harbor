package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

func bindingOf(p profile, client string) (profileBinding, error) {
	for _, c := range p.Clients {
		if c.Client == client {
			return profileBinding{WorkspaceID: p.WorkspaceID, ProfileID: p.ID, Client: client, EnvironmentID: c.ID}, nil
		}
	}
	if p.Kind == profileExisting && len(p.Clients) > 0 && client != "" && profileCompatibilityBinding(client, p.Clients[0].Client) {
		c := p.Clients[0]
		return profileBinding{WorkspaceID: p.WorkspaceID, ProfileID: p.ID, Client: client, EnvironmentID: c.ID}, nil
	}
	return profileBinding{}, ErrProfileUnsupported
}

func claudeDraftBinding(p profile) (profileBinding, error) {
	b, err := bindingOf(p, claudeClient)
	if err != nil && p.Kind == profileIsolated && len(p.Clients) == 1 && p.Clients[0].Client == "codex" {
		return profileBinding{WorkspaceID: p.WorkspaceID, ProfileID: p.ID, Client: claudeClient}, nil
	}
	return b, err
}

func primaryProfileBinding(p profile) (profileBinding, error) {
	if b, err := bindingOf(p, "codex"); err == nil {
		return b, nil
	}
	if b, err := bindingOf(p, agyClient); err == nil {
		return b, nil
	}
	return bindingOf(p, claudeClient)
}

func initialProfileSessions() ([]session, error) {
	var records []session
	err := withSessions(func(all []session) ([]session, error) {
		records = all
		return nil, nil
	})
	return records, err
}

func profileDirectoryHasData(path string) bool {
	entries, err := os.ReadDir(path)
	return len(entries) > 0 || err != nil && !os.IsNotExist(err)
}

func hasClaudeProfileData(env []string, records []session) bool {
	for _, record := range records {
		if record.CLI == claudeClient {
			return true
		}
	}
	return profileDirectoryHasData(claudeConfigRoot(env))
}

func (h harborService) createInitialCodexProfile(selectCreated bool) (profile, error) {
	env, err := userEnvironment()
	if err != nil {
		return profile{}, err
	}
	home := environmentValue(env, "CODEX_HOME")
	if home == "" {
		base := environmentValue(env, "HOME")
		if !filepath.IsAbs(base) {
			return profile{}, ErrProfileHome
		}
		home = filepath.Join(base, ".codex")
	}
	sqlite := environmentValue(env, "CODEX_SQLITE_HOME")
	if sqlite == "" {
		sqlite = home
	}
	records, err := initialProfileSessions()
	if err != nil {
		return profile{}, err
	}
	hasCodexData := profileDirectoryHasData(home) || sqlite != home && profileDirectoryHasData(sqlite)
	for _, r := range records {
		if r.CLI != agyClient {
			hasCodexData = true
			break
		}
	}
	req := profileCreateRequest{Name: "Default", Kind: profileIsolated}
	if hasCodexData {
		req = profileCreateRequest{Name: "Existing environment", Kind: profileExisting, ExistingHome: home, ExistingSQLite: sqlite}
	}
	p, err := h.CreateProfile(req)
	if err != nil {
		return profile{}, err
	}
	if selectCreated {
		b, err := bindingOf(p, "codex")
		if err != nil {
			return profile{}, err
		}
		if err = h.SelectProfile(b); err != nil {
			return profile{}, err
		}
	}
	return p, nil
}

func (h harborService) ensureNativeClientBinding(client string) (profileBinding, error) {
	switch client {
	case claudeClient:
		return h.EnsureClaudeProfileBinding()
	case agyClient:
		return h.EnsureAGYProfileBinding()
	default:
		return profileBinding{}, ErrProfileUnsupported
	}
}

// EnsureProfileClaudeBinding provisions a legacy isolated Profile on explicit
// Profile selection or session creation.
func (harborService) EnsureProfileClaudeBinding(profileID string) (profileBinding, error) {
	if !validID(profileID) {
		return profileBinding{}, ErrProfileIdentity
	}
	unlock, err := lockProfileInitialization()
	if err != nil {
		return profileBinding{}, err
	}
	defer unlock()
	p, err := ensureIsolatedClaudeProfile(profileID)
	if err != nil {
		return profileBinding{}, err
	}
	return bindingOf(p, claudeClient)
}

// Called with the initialization lock held.
func ensureIsolatedClaudeProfile(profileID string) (profile, error) {
	var selected profile
	var created profileDirectories
	err := withProfileRegistry(false, &created, func(r *profileRegistry) (bool, error) {
		for i := range r.Profiles {
			p := &r.Profiles[i]
			if p.ID != profileID {
				continue
			}
			if !validID(p.ID) || p.WorkspaceID != r.WorkspaceID {
				return false, ErrProfileIdentity
			}
			if p.Kind != profileIsolated {
				return false, ErrProfileUnsupported
			}
			if _, err := bindingOf(*p, claudeClient); err == nil {
				selected = *p
				return false, nil
			}
			if len(p.Clients) != 1 || p.Clients[0].Client != "codex" {
				return false, ErrProfileUnsupported
			}
			root, err := bridgeHome()
			if err != nil {
				return false, err
			}
			base := filepath.Join(root, "profiles", p.ID)
			if err := addIsolatedClaudeHome(r.Profiles, p, base, &created); err != nil {
				return false, err
			}
			selected = *p
			return true, nil
		}
		return false, ErrProfileNotFound
	})
	return selected, err
}

func lockProfileInitialization() (func(), error) {
	root, err := bridgeHome()
	if err != nil {
		return nil, err
	}
	if err := ensureHome(root); err != nil {
		return nil, err
	}
	initLock, err := os.OpenFile(filepath.Join(root, "profiles-init.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(initLock.Fd()), syscall.LOCK_EX); err != nil {
		_ = initLock.Close()
		return nil, err
	}
	return func() {
		_ = syscall.Flock(int(initLock.Fd()), syscall.LOCK_UN)
		_ = initLock.Close()
	}, nil
}

// ensureCodexProfile returns an existing Codex-capable Profile, or initializes
// the first Codex Profile using the same existing-CODEX_HOME vs isolated logic
// as EnsureProfiles (important when an AGY Profile was initialized first).
func (h harborService) ensureCodexProfile(selectIfCreated bool) (profile, error) {
	unlock, err := lockProfileInitialization()
	if err != nil {
		return profile{}, err
	}
	defer unlock()

	profiles, err := h.Profiles()
	if err != nil && !errors.Is(err, ErrProfileHome) {
		return profile{}, err
	}
	var selectedID string
	_ = withProfiles(false, func(r *profileRegistry) (bool, error) {
		selectedID = r.SelectedID
		return false, nil
	})
	for _, p := range profiles {
		if p.ID == selectedID {
			if _, bindErr := bindingOf(p, "codex"); bindErr == nil {
				return p, nil
			}
		}
	}
	for _, p := range profiles {
		if _, bindErr := bindingOf(p, "codex"); bindErr == nil {
			return p, nil
		}
	}
	return h.createInitialCodexProfile(selectIfCreated)
}

// Default initialization is an explicit application effect, never a side effect
// of ResolveProfileClient or recovery. An upgrade keeps its original data.
func (h harborService) EnsureProfiles() (profile, error) {
	unlock, err := lockProfileInitialization()
	if err != nil {
		return profile{}, err
	}
	defer unlock()

	profiles, err := h.Profiles()
	if err != nil && !errors.Is(err, ErrProfileHome) {
		return profile{}, err
	}
	if len(profiles) == 0 {
		env, err := userEnvironment()
		if err != nil {
			return profile{}, err
		}
		if codexVersion(env) == "unknown" && agyVersion(env) == "" && claudeVersion(env) != "" {
			records, err := initialProfileSessions()
			if err != nil {
				return profile{}, err
			}
			if hasClaudeProfileData(env, records) {
				p, err := ensureExistingClaudeProfile()
				if err != nil {
					return profile{}, err
				}
				b, err := bindingOf(p, claudeClient)
				if err != nil {
					return profile{}, err
				}
				return p, h.SelectProfile(b)
			}
		}
		p, err := h.createInitialCodexProfile(true)
		if err != nil {
			return profile{}, err
		}
		codexInstalled := codexVersion(env)
		if codexInstalled != "" && codexInstalled != "unknown" && claudeVersion(env) != "" {
			records, err := initialProfileSessions()
			if err != nil {
				return profile{}, err
			}
			if hasClaudeProfileData(env, records) {
				if _, err := ensureExistingClaudeProfile(); err != nil {
					return profile{}, err
				}
			}
		}
		return p, nil
	}
	selected := profiles[0]
	err = withProfiles(false, func(r *profileRegistry) (bool, error) {
		if r.SelectedID == "" {
			return false, nil
		}
		for _, p := range r.Profiles {
			if p.ID == r.SelectedID {
				selected = p
				return false, nil
			}
		}
		return false, ErrProfileIdentity
	})
	return selected, err
}

func (harborService) SelectProfile(b profileBinding) error {
	if _, _, err := resolveProfileRecord(b); err != nil {
		return err
	}
	return withProfiles(false, func(r *profileRegistry) (bool, error) {
		if r.WorkspaceID != b.WorkspaceID {
			return false, ErrProfileIdentity
		}
		for _, p := range r.Profiles {
			if p.ID == b.ProfileID {
				r.SelectedID = p.ID
				return true, nil
			}
		}
		return false, ErrProfileNotFound
	})
}

func (harborService) SetProfileDefaultInstance(b profileBinding, id string) error {
	if _, _, err := resolveProfileRecord(b); err != nil {
		return err
	}
	if id != "" {
		registry, err := loadMagpieRegistry()
		if err != nil {
			return err
		}
		instance, ok := registry.find(id)
		if !ok {
			return errors.New("Magpie instance is not registered")
		}
		probe := probeGateway(instance.Address)
		if probe.State != gatewayVerified || instance.health(probe).needsAttention() {
			return errors.New("verify the selected Magpie instance before using it as a Profile default")
		}
	}
	return withProfiles(false, func(r *profileRegistry) (bool, error) {
		if r.WorkspaceID != b.WorkspaceID {
			return false, ErrProfileIdentity
		}
		for i := range r.Profiles {
			if r.Profiles[i].ID == b.ProfileID {
				r.Profiles[i].DefaultInstanceID = id
				return true, nil
			}
		}
		return false, ErrProfileNotFound
	})
}

func (harborService) RememberMagpieSelection(b profileBinding, instanceID, modelID string) error {
	if !selectionTextValid(instanceID, 512) || !selectionTextValid(modelID, 512) {
		return errors.New("invalid Magpie selection")
	}
	if _, _, err := resolveProfileRecord(b); err != nil {
		return err
	}
	return withProfiles(false, func(r *profileRegistry) (bool, error) {
		if r.WorkspaceID != b.WorkspaceID {
			return false, ErrProfileIdentity
		}
		for i := range r.Profiles {
			if r.Profiles[i].ID != b.ProfileID {
				continue
			}
			for j := range r.Profiles[i].Clients {
				client := &r.Profiles[i].Clients[j]
				if client.ID == b.EnvironmentID && (client.Client == b.Client || r.Profiles[i].Kind == profileExisting) {
					client.LastMagpieInstanceID = instanceID
					client.LastMagpieModelID = modelID
					return true, nil
				}
			}
			return false, ErrProfileIdentity
		}
		return false, ErrProfileNotFound
	})
}

// Explicit adoption records the user's reviewed original environment. It never
// moves client data or changes a Conversation/connection. Running records stay put.
func (h harborService) ReviewSessionProfile(a sessionApproval, b profileBinding) error {
	if !a.Confirmed {
		return errors.New("Profile review cancelled")
	}
	e, err := h.ResolveProfileClient(profileClientRequest{Binding: b})
	if err != nil {
		return err
	}
	if e.Kind != profileExisting || b.Client != a.Session.CLI {
		return ErrProfileIdentity
	}
	if a.Session.CLI == claudeClient {
		return h.reviewClaudeSessionProfile(a.Session, b)
	}
	if a.Session.Profile != nil {
		return errors.New("session already has a Profile; moving Conversations is unsupported")
	}
	if a.Session.CodexHome != "" && a.Session.CodexHome != e.Home {
		return errors.New("selected environment differs from the recorded original client home")
	}
	return withProfileClientLock(context.Background(), b, func() error {
		return withSessions(func(all []session) ([]session, error) {
			for i := range all {
				if all[i].ID == a.Session.ID {
					if !sameSession(all[i], a.Session) {
						return nil, errors.New("session changed; review its original environment again")
					}
					if processGroupActive(all[i].ProcessGroup) || sessionLaunchPending(all[i]) {
						return nil, errors.New("stop the owned session before reviewing its Profile binding")
					}
					copy := b
					all[i].Profile = &copy
					return all, nil
				}
			}
			return nil, errors.New("session not found")
		})
	})
}
