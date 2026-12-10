package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Caller-side validation captures the live client environment without sending
// environment variables or credentials to the workspace service.
type sessionCreation struct {
	Draft           sessionDraft              `json:"draft"`
	Origin          sessionParentOrigin       `json:"origin"`
	ProjectIdentity string                    `json:"project_identity"`
	Instance        *magpieInstance           `json:"instance,omitempty"`
	Claude          *claudeSessionEnvironment `json:"claude,omitempty"`
	AGY             *agySessionEnvironment    `json:"agy,omitempty"`
}

func prepareSessionIntent(d sessionDraft, selected *magpieInstance) (sessionCreation, error) {
	c := sessionCreation{Draft: d, Origin: currentSessionParentOrigin(d), Instance: selected}
	if err := codexOptionsValue(d.CodexOptions).validate(d.Client, true); err != nil {
		return c, err
	}
	if err := agyOptionsValue(d.AGYOptions).validate(d.Client, true); err != nil {
		return c, err
	}
	if err := claudeOptionsValue(d.ClaudeOptions).validate(d.Client); err != nil {
		return c, err
	}
	var environment profileClientEnvironment
	if d.Profile != nil {
		if d.Client != d.Profile.Client {
			return c, ErrProfileIdentity
		}
		binding := *d.Profile
		c.Draft.Profile = &binding
		var err error
		environment, err = (harborService{}).ResolveProfileClient(profileClientRequest{Binding: binding})
		if err != nil {
			return c, err
		}
	}
	switch d.Client {
	case agyClient:
		if d.Profile == nil || d.Connection != "local" || environment.Kind != profileExisting {
			return c, ErrProfileIdentity
		}
		if err := checkAGYDirectConnection(d.Directory, environment.Environment); err != nil {
			return c, err
		}
		if err := os.MkdirAll(environment.Home, 0700); err != nil {
			return c, err
		}
		evidence, err := agyEnvironmentEvidence(d.Directory, environment)
		if err != nil {
			return c, err
		}
		c.AGY = &evidence
	case claudeClient:
		if d.Profile == nil || (d.Connection != "local" && d.Connection != "magpie") {
			return c, ErrProfileIdentity
		}
		s := session{CLI: d.Client, Mode: d.Connection, WorkingDirectory: d.Directory, MagpieModel: d.Model}
		if claudeMagpieSession(s) {
			if selected == nil {
				return c, errors.New("Claude Magpie requires a verified instance")
			}
			s.MagpieURL = selected.Address
		}
		evidence, err := claudeEnvironmentEvidence(s, environment)
		if err != nil {
			return c, err
		}
		optionEnv := environment.Environment
		if claudeMagpieSession(s) {
			optionEnv = claudeMagpieEnvironment(optionEnv)
		}
		if _, err := claudeOptionsValue(d.ClaudeOptions).launchArgs(evidence.Executable, d.Directory, optionEnv); err != nil {
			return c, err
		}
		c.Claude = &evidence
	}
	return c, nil
}

func (c sessionCreation) newRecord() (session, error) {
	d := c.Draft
	if d.Connection != "local" && d.Connection != "magpie" {
		return session{}, errors.New("choose local or magpie")
	}
	if d.Connection == "magpie" && (c.Instance == nil || (d.Client != "codex" && d.Client != claudeClient)) {
		return session{}, errors.New("Magpie creation requires a verified instance and a supported client")
	}
	if d.Name != "" {
		if err := validateSessionName(d.Name); err != nil {
			return session{}, err
		}
	}
	role, err := normalizeSessionRole(d.Role)
	if err != nil {
		return session{}, err
	}
	options := codexOptionsValue(d.CodexOptions)
	if err := options.validate(d.Client, true); err != nil {
		return session{}, err
	}
	agyOpts := agyOptionsValue(d.AGYOptions)
	if err := agyOpts.validate(d.Client, true); err != nil {
		return session{}, err
	}
	claudeOpts := claudeOptionsValue(d.ClaudeOptions)
	if err := claudeOpts.validate(d.Client); err != nil {
		return session{}, err
	}
	id, err := opaqueProfileID()
	if err != nil {
		return session{}, err
	}
	name := d.Name
	autoName := strings.TrimSpace(name) == "" && (d.Client == "codex" || d.Client == agyClient)
	if name == "" {
		name = filepath.Base(d.Directory) + " · " + d.Connection
	}
	s := session{
		ID: id, Version: 2, Name: name, WorkingDirectory: d.Directory, CreatedAt: time.Now().UTC(),
		CLI: d.Client, Profile: d.Profile, Mode: d.Connection, MagpieModel: d.Model, Role: role,
		Recovery: "needs_id", RecoverySetupSkipped: d.RecoveryChoice == "skip",
		AutoNamePending: autoName, AutoNameSync: autoName, HerdrAgentName: agentName(name, id),
		CodexOptions: options.saved(), AGYOptions: agyOpts.saved(), ClaudeOptions: claudeOpts.saved(),
		ClaudeEnvironment: c.Claude, AGYEnvironment: c.AGY,
	}
	if c.Instance != nil {
		s.InstanceID, s.InstanceSnapshot, s.MagpieURL = c.Instance.ID, c.Instance, c.Instance.Address
	}
	if d.Connection == "magpie" && d.Client == "codex" {
		s.ResponsesFormat, s.ResponsesLiteModel = d.ResponsesFormat, d.ResponsesLiteModel
		s.CodexConnection = d.CodexConnection
		if s.CodexConnection == "" {
			s.CodexConnection = "caller"
		}
	}
	return s, nil
}

func saveSessionCreationDirect(c sessionCreation) (session, error) {
	s, err := c.newRecord()
	if err != nil {
		return session{}, err
	}
	root, err := bridgeHome()
	if err != nil {
		return session{}, err
	}
	err = withSessions(func(all []session) ([]session, error) {
		parent, ancestor, err := resolveSessionParentLocked(root, all, c.Draft, c.Origin)
		if err != nil {
			return nil, err
		}
		s.ParentID, s.RootID = parent, ancestor
		return append(all, s), nil
	})
	return s, err
}
