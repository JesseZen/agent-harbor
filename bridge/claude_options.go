package main

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Claude launch choices are per session. Empty means inherit; never copy Profile
// defaults into this value or write the user's Claude settings. Options are
// distinct from Magpie selection (which has its own reviewed routing contract).
type claudeOptions struct {
	Effort         string `json:"effort,omitempty"`
	PermissionMode string `json:"permission_mode,omitempty"`
}

var claudeEfforts = []string{"", "low", "medium", "high", "xhigh", "max"}
var claudeModes = []string{"", "manual", "plan"}

func claudeOptionFromFlag(raw string) string {
	v := strings.TrimSpace(raw)
	if isInheritKeyword(v) {
		return ""
	}
	return v
}

func claudeOptionsValue(p *claudeOptions) claudeOptions {
	if p == nil {
		return claudeOptions{}
	}
	return *p
}

func (o claudeOptions) saved() *claudeOptions {
	if o == (claudeOptions{}) {
		return nil
	}
	return &o
}

func (o claudeOptions) validate(client string) error {
	if o == (claudeOptions{}) {
		return nil
	}
	if client != claudeClient {
		return errors.New("Claude launch options require Claude Code")
	}
	if !slices.Contains(claudeEfforts, o.Effort) {
		return errors.New("Claude effort must be inherited, low, medium, high, xhigh, or max")
	}
	if !slices.Contains(claudeModes, o.PermissionMode) {
		return errors.New("Claude permission mode must be inherited, manual, or plan")
	}
	return nil
}

func (o claudeOptions) summary() string {
	var values []string
	if o.Effort != "" {
		values = append(values, "Effort: "+cleanUI(o.Effort))
	}
	if o.PermissionMode != "" {
		values = append(values, "Mode: "+cleanUI(o.PermissionMode))
	}
	if len(values) == 0 {
		return "Inherited"
	}
	return strings.Join(values, " · ")
}

// Use the selected binary's own help, including its published choices. A
// version comparison alone cannot identify vendor builds with different flags.
// Consider only the relevant option's text; another option mentioning a value
// must not accidentally grant support. Inherited settings do no probe at all.
func claudeFlagBlock(help, flag string) string {
	var block []string
	for _, line := range strings.Split(help, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "-") {
			if len(block) > 0 {
				break
			}
			fields := strings.Fields(line)
			if len(fields) > 0 && fields[0] == flag {
				block = append(block, line)
			}
		} else if len(block) > 0 {
			if line == "" {
				break
			}
			block = append(block, line)
		}
	}
	return strings.Join(block, " ")
}

var claudeHelpChoices = regexp.MustCompile(`\((?:choices:\s*)?([^()]*)\)`)

func claudeFlagAllows(help, flag, value string) bool {
	for _, group := range claudeHelpChoices.FindAllStringSubmatch(claudeFlagBlock(help, flag), -1) {
		for _, choice := range strings.Split(group[1], ",") {
			if strings.Trim(strings.TrimSpace(choice), "\"'") == value {
				return true
			}
		}
	}
	return false
}

func (o claudeOptions) launchArgs(binary, dir string, env []string) ([]string, error) {
	if err := o.validate(claudeClient); err != nil {
		return nil, err
	}
	if o == (claudeOptions{}) {
		return nil, nil
	}
	out, err := claudeProbe(binary, dir, env, "--help")
	if err != nil {
		return nil, fmt.Errorf("cannot verify selected Claude launch options: %w", err)
	}
	var argv []string
	for _, setting := range [][2]string{{"--effort", o.Effort}, {"--permission-mode", o.PermissionMode}} {
		if setting[1] == "" {
			continue
		}
		if !claudeFlagAllows(string(out), setting[0], setting[1]) {
			return nil, fmt.Errorf("this Claude Code binary does not advertise %s %s; update Claude Code or reset this option to Inherited", setting[0], setting[1])
		}
		argv = append(argv, setting[0], setting[1])
	}
	return argv, nil
}

type claudeLaunchOptionsService interface {
	SaveSessionClaudeOptions(sessionView, claudeOptions) error
}

func canEditClaudeOptions(v sessionView) bool {
	return !v.External && !v.Archived && !v.Running && v.CLI == claudeClient && v.Profile != nil && v.Profile.Client == claudeClient &&
		(v.Runtime.Presence == "not_started" || v.Runtime.Presence == "confirmed_exit" || v.Runtime.Presence == "historical_exit")
}
func (workspaceAppService) SaveSessionClaudeOptions(s sessionView, o claudeOptions) error {
	if !canEditClaudeOptions(s) {
		return errors.New("only confirmed stopped, Profile-bound Claude sessions can change launch options")
	}
	return submitSessionOptions(s, sessionOptionsEdit{ClaudeOptions: &o})
}
func (h harborService) SaveSessionClaudeOptions(s sessionView, o claudeOptions) error {
	if !canEditClaudeOptions(s) {
		return errors.New("only confirmed stopped, Profile-bound Claude sessions can change launch options")
	}
	return h.saveSessionOptionsDirect(s.session, sessionOptionsEdit{ClaudeOptions: &o})
}
