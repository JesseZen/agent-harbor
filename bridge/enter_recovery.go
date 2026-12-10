package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"
)

var errRecoveryStale = errors.New("recovery changed; recheck and confirm again")

const idleRecoverySource = "herdr.enter_idle_shell"

type recoveryCandidate struct {
	Label, Title string
	Reference    herdrIdentity
	Seen         time.Time
	Selection    *codexSelection
	SelectionErr error
}

type recoveryApproval struct {
	Target      herdrIdentity
	Shell       previousPane
	Fingerprint string
}

func (harborService) RecoveryMetadata(s session) (map[string]string, string, error) {
	fingerprint, err := recoveryConnectionFingerprint(s)
	if err == nil && (s.CLI == "codex" || s.CLI == agyClient || s.CLI == claudeClient) {
		var environment profileClientEnvironment
		environment, err = sessionClientEnvironment(s)
		if err == nil && s.CLI == agyClient {
			err = checkAGYEnvironment(s, environment)
		}
		if err == nil {
			if s.CLI == claudeClient {
				err = checkClaudeRecovery(s, environment, recoveryHerdrBinary(), environment.Environment)
			} else {
				err = checkEnterRecoveryIntegration(s, environment, environment.Environment)
			}
		}
	}
	return codexNameIndex(s), fingerprint, err
}

func recoveryHerdrBinary() string {
	if herdr := os.Getenv("HERDR_BIN_PATH"); herdr != "" {
		return herdr
	}
	if cli, err := resolveManagedHerdrCLI(); err == nil {
		return cli.Binary
	}
	root, err := bridgeHome()
	if err != nil {
		return ""
	}
	managedEnv, _, err := managedEnvironment(root)
	if err != nil {
		return ""
	}
	herdr, _ := lookPathInEnv(herdrCommand(managedEnv).Path, managedEnv)
	return herdr
}

func checkEnterRecoveryIntegration(s session, environment profileClientEnvironment, env []string) error {
	return checkEnterRecoveryIntegrationWithHerdr(s, environment, env, recoveryHerdrBinary())
}

func checkEnterRecoveryIntegrationWithHerdr(s session, environment profileClientEnvironment, env []string, herdr string) error {
	if s.CLI == claudeClient {
		return checkClaudeRecoveryIntegration(s, environment, herdr, env)
	}
	if s.CLI == agyClient {
		return checkAGYRecoveryIntegration(s, environment, herdr, env)
	}
	if s.CLI != "codex" {
		return nil
	}
	if herdr == "" || s.Profile == nil || environment.Binding != *s.Profile || environment.Home == "" || environmentValue(env, "CODEX_HOME") != environment.Home {
		return errors.New("cannot check Codex recovery hooks in the recorded Profile")
	}
	enabled, err := codexHooksEnabled(environment.Home)
	if err != nil {
		return err
	}
	if enabled != nil && !*enabled {
		return errors.New("Codex recovery hooks are disabled. Enable them in the recorded Profile, then recheck.")
	}
	current, err := codexIntegrationStatus(herdr, s.WorkingDirectory, env)
	if err != nil {
		return err
	}
	if !current || enabled == nil {
		return errors.New("Prepare Herdr's Codex recovery hooks in the recorded Profile, then recheck.")
	}
	return nil
}

func recoveryConnectionFingerprint(s session) (string, error) {
	var claudeEnv profileClientEnvironment
	if s.CLI == claudeClient {
		var err error
		claudeEnv, err = sessionClientEnvironment(s)
		if err != nil {
			return "", err
		}
		if err := checkClaudeDirectories(s, claudeEnv); err != nil {
			return "", err
		}
	}
	if s.Profile == nil {
		return "", ErrProfileIdentity
	}
	p, home, err := resolveProfileRecord(*s.Profile)
	if err != nil {
		return "", err
	}
	hash := sha256.New()
	if err := json.NewEncoder(hash).Encode([]any{s.Profile, p.Kind, home}); err != nil {
		return "", err
	}
	if s.CLI == "codex" {
		e, err := sessionClientEnvironment(s)
		if err != nil {
			return "", err
		}
		codexHome := environmentValue(e.Environment, "CODEX_HOME")
		if codexHome == "" {
			codexHome = filepath.Join(environmentValue(e.Environment, "HOME"), ".codex")
		}
		paths := []string{filepath.Join(codexHome, "config.toml"), filepath.Join(codexHome, "auth.json"), "/etc/codex/config.toml", "/etc/codex/requirements.toml"}
		for dir := filepath.Clean(s.WorkingDirectory); filepath.IsAbs(dir); dir = filepath.Dir(dir) {
			paths = append(paths, filepath.Join(dir, ".codex", "config.toml"))
			if dir == filepath.Dir(dir) {
				break
			}
		}
		for _, path := range paths {
			if err := hashRecoveryFile(hash, path); err != nil {
				return "", err
			}
		}
		for _, name := range []string{"CODEX_CONFIG", "OPENAI_BASE_URL", "OPENAI_API_KEY"} {
			digest := sha256.Sum256([]byte(environmentValue(e.Environment, name)))
			hash.Write(digest[:])
		}
	}
	if s.CLI == agyClient {
		e, err := sessionClientEnvironment(s)
		if err != nil {
			return "", err
		}
		if err := hashAGYRecoveryConfig(hash, s.WorkingDirectory, e); err != nil {
			return "", err
		}
	}
	if claudeMagpieSession(s) {
		if err := json.NewEncoder(hash).Encode([]any{s.Mode, s.InstanceID, s.MagpieURL, s.MagpieModel, s.InstanceSnapshot}); err != nil {
			return "", err
		}
	} else if s.CLI == claudeClient {
		if err := hashClaudeRecoveryConfig(hash, s.WorkingDirectory, claudeEnv); err != nil {
			return "", err
		}
		current, err := currentClaudeConnection(s, claudeEnv)
		if err != nil {
			return "", err
		}
		if err := json.NewEncoder(hash).Encode([]string{current.AuthMethod, current.APIProvider}); err != nil {
			return "", err
		}
	}
	if s.Mode == "magpie" {
		r, err := loadMagpieRegistry()
		if err != nil {
			return "", err
		}
		i, _ := r.find(s.InstanceID)
		if err := json.NewEncoder(hash).Encode([]any{i.ID, i.Address, i.ConfigDir, i.Kind, i.Version, i.Executable}); err != nil {
			return "", err
		}
	}
	return fmt.Sprintf("%x", hash.Sum(nil)), nil
}

func hashRecoveryFile(digests hash.Hash, path string) error {
	const limit = 2 << 20
	digests.Write([]byte(path + "\x00"))
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		digests.Write([]byte("missing\x00"))
		return nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return errors.New("a scoped Codex configuration or login file cannot be checked")
	}
	file, err := os.Open(path)
	if err != nil {
		return errors.New("a scoped Codex configuration or login file cannot be read")
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || len(data) > limit {
		return errors.New("a scoped Codex configuration or login file cannot be read")
	}
	digest := sha256.Sum256(data)
	digests.Write(digest[:])
	return nil
}

func checkRecoveryFingerprint(s session, expected string) error {
	current, err := recoveryConnectionFingerprint(s)
	if err != nil || current != expected {
		return fmt.Errorf("%w: Profile or connection settings changed or are unavailable", errRecoveryStale)
	}
	return nil
}

func completeRecoveryReference(client string, ref herdrIdentity) bool {
	if client == claudeClient {
		return validClientReference(client, ref)
	}
	return ref.Agent == client && selectionTextValid(ref.Source, 512) && selectionTextValid(ref.Kind, 512) && selectionTextValid(ref.Value, 4096)
}

func sameConversationTarget(a, b herdrIdentity) bool {
	return a.Agent == b.Agent && a.Kind == b.Kind && a.Value == b.Value
}

func recoveryConflict(s session) bool {
	c := s.Conversation
	return len(s.CandidateIDs) > 0 || len(s.Candidates) > 0 || s.ReportedCodexID != "" && s.ReportedCodexID != s.CodexSessionID || c != nil && (c.Status == "conflict" || c.ConflictingReference != nil && !sameConversationTarget(c.Reference, *c.ConflictingReference) || c.ObservedReference != nil && !sameConversationTarget(c.Reference, *c.ObservedReference) || neutralReferenceCheck(s) != nil)
}

func recoveryCandidates(s session) ([]recoveryCandidate, error) {
	if !recoveryConflict(s) {
		if s.Conversation != nil && completeRecoveryReference(s.CLI, s.Conversation.Reference) {
			ref := s.Conversation.Reference
			if queryReferenceCheck(s) == nil {
				return []recoveryCandidate{{Label: "Saved conversation", Reference: ref}}, nil
			}
			if _, err := savedReferenceForReview(s); err == nil {
				return []recoveryCandidate{{Label: "Saved conversation", Reference: ref}}, nil
			}
			return nil, errors.New("saved conversation identity needs review; check Details")
		}
		return nil, errors.New(missingConversationRecovery)
	}
	var saved, reported herdrIdentity
	if c := s.Conversation; c != nil {
		saved = c.Reference
	}
	if conflict := sessionConflictingReference(s); conflict != nil {
		reported = *conflict
	}
	if s.CLI == "codex" {
		if saved == (herdrIdentity{}) && validCodexID(s.CodexSessionID) {
			saved = herdrIdentity{Source: "herdr:codex", Agent: "codex", Kind: "id", Value: s.CodexSessionID}
		}
		if reported == (herdrIdentity{}) && validCodexID(s.ReportedCodexID) {
			reported = herdrIdentity{Source: "herdr:codex", Agent: "codex", Kind: "id", Value: s.ReportedCodexID}
		}
		if s.CodexSessionID != "" && s.CodexSessionID != saved.Value || s.ReportedCodexID != "" && s.ReportedCodexID != reported.Value {
			return nil, errors.New("saved and reported evidence disagree; check Details before associating a conversation")
		}
		if !validReassociateShortcutReference("codex", saved) || !validReassociateShortcutReference("codex", reported) {
			return nil, errors.New("original or last reported conversation is incomplete; check Details")
		}
	}
	if !completeRecoveryReference(s.CLI, saved) || !completeRecoveryReference(s.CLI, reported) || sameConversationTarget(saved, reported) {
		return nil, errors.New("original or last reported conversation is incomplete; check Details")
	}
	return []recoveryCandidate{{Label: "Originally saved", Reference: saved}, {Label: "Last reported", Reference: reported}}, nil
}

func recoveryTarget(s session, ref herdrIdentity) session {
	if queryReferenceCheck(s) == nil && !recoveryConflict(s) && s.Conversation.Reference == ref {
		return s
	}
	retired := retiredCodexIdentity(s)
	s.Version = 3
	evidence := &conversationEvidence{Reference: ref, Provenance: "reviewed-compatibility", Status: "reviewed"}
	if (s.CLI == claudeClient || retired) && s.Conversation != nil {
		evidence.History = s.Conversation.History
	}
	s.Conversation = evidence
	if s.CLI == "codex" {
		s.CodexSessionID = ref.Value
		s.ConversationIDSource = "manual"
	}
	s.Recovery = "ready"
	s.ReportedCodexID, s.IdentityWarning = "", ""
	if retired {
		s.IdentityWarning = manualReferenceWarning
	}
	s.CandidateIDs, s.Candidates = nil, nil
	return s
}

func recoveryEndMatches(s session, e *endedEvidence) bool {
	return e != nil && e.Pane == s.HerdrPane && e.RunToken == s.RunToken && reflect.DeepEqual(e.StartedAt, s.LastStartedAt)
}

func sameRecoveryPane(a, b previousPane) bool {
	return a.PaneID != "" && a.PaneID == b.PaneID && a.TabID == b.TabID && a.TerminalID == b.TerminalID && a.SocketIdentity == b.SocketIdentity && a.ShellPID == b.ShellPID
}

func inspectRecoveryEnd(v sessionView, inspect func(session) (previousPane, error)) (previousPane, error) {
	if v.DiscoveryWarning != "" {
		return previousPane{}, errors.New(v.DiscoveryWarning)
	}
	if !v.Started || v.Runtime.Presence == "historical_exit" || v.Runtime.Presence == "confirmed_exit" {
		return previousPane{}, nil
	}
	if v.Runtime.Presence == "observed" || v.Runtime.Instance == "" || v.Runtime.LaunchPending {
		return previousPane{}, errors.New("cannot confirm the previous run ended")
	}
	if v.Ended != nil && v.Ended.Source == idleRecoverySource && v.Ended.ShellPID == 0 && v.Ended.SocketIdentity == v.Runtime.Instance && recoveryEndMatches(v.session, v.Ended) {
		return previousPane{}, nil
	}
	pane, err := inspect(v.session)
	if pane.PaneID != "" && pane.SocketIdentity != v.Runtime.Instance {
		return previousPane{}, errors.New("previous pane belongs to a different workspace")
	}
	return pane, err
}

func recoveryOccupied(target session, views []sessionView) error {
	for _, other := range views {
		if target.Conversation == nil {
			break
		}
		ref := target.Conversation.Reference
		if other.Runtime.Presence == "observed" && other.Runtime.Reference != nil && sameConversationTarget(*other.Runtime.Reference, ref) {
			return errConversationObserved
		}
		if other.ID != target.ID && (processGroupActive(other.ProcessGroup) || sessionLaunchPending(other.session)) && (other.Conversation != nil && sameConversationTarget(other.Conversation.Reference, ref) || ref.Agent == "codex" && ref.Kind == "id" && other.CodexSessionID == ref.Value) {
			return fmt.Errorf("%w: still running in another session", errConversationObserved)
		}
	}
	return nil
}

func checkEnterRecoveryPlan(s session, plan *resumeCommandPlan) error {
	if s.CLI == "codex" && (s.Conversation == nil || len(plan.Argv) != 3 || plan.Argv[1] != "resume" || plan.Argv[2] != s.Conversation.Reference.Value) {
		return errors.New("Herdr did not return an exact command for the confirmed Codex conversation")
	}
	if s.CLI == agyClient && (s.Conversation == nil || !validClientReference(agyClient, s.Conversation.Reference) || len(plan.Argv) != 3 || plan.Argv[0] != agyClient || plan.Argv[1] != "--conversation" || plan.Argv[2] != s.Conversation.Reference.Value) {
		return errors.New("Herdr did not return an exact command for the confirmed Antigravity conversation")
	}
	if s.CLI == claudeClient && (plan == nil || s.Conversation == nil || !validClientReference(claudeClient, s.Conversation.Reference) || len(plan.Argv) != 3 || plan.Argv[0] != claudeClient || plan.Argv[1] != "--resume" || plan.Argv[2] != s.Conversation.Reference.Value) {
		return errors.New("Herdr did not return an exact command for the confirmed Claude conversation")
	}
	return nil
}

func (h harborService) approveEnterRecovery(a sessionApproval) (session, error) {
	return h.approveEnterRecoveryContext(context.Background(), a)
}

func (h harborService) approveEnterRecoveryContext(ctx context.Context, a sessionApproval) (session, error) {
	s := a.Session
	v, all, err := currentRuntimeContext(ctx, s.ID)
	if err != nil {
		return s, err
	}
	if v.External || !sameSession(v.session, s) || a.Observation == nil || !sameRuntimeTarget(v.Runtime, *a.Observation) {
		return s, errRecoveryStale
	}
	pane, err := inspectRecoveryEnd(v, h.PreviousPane)
	if err != nil {
		return s, fmt.Errorf("%w: %v", errRecoveryStale, err)
	}
	if pane.PaneID != "" || a.Recovery.Shell.PaneID != "" {
		if !sameRecoveryPane(pane, a.Recovery.Shell) || pane.ShellPID < 2 {
			return s, fmt.Errorf("%w: previous shell changed", errRecoveryStale)
		}
	}
	candidates, err := recoveryCandidates(s)
	if err != nil {
		return s, err
	}
	matched := false
	for _, candidate := range candidates {
		matched = matched || candidate.Reference == a.Recovery.Target
	}
	if !matched {
		return s, errRecoveryStale
	}
	updated := recoveryTarget(s, a.Recovery.Target)
	if err := recoveryOccupied(updated, all); err != nil {
		return s, err
	}
	if err := checkRecoveryFingerprint(s, a.Recovery.Fingerprint); err != nil {
		return s, err
	}
	if s.CLI == claudeClient && (claudeMagpieSession(s) || recoveryConflict(s)) {
		e, err := sessionClientEnvironment(updated)
		if err != nil {
			return s, err
		}
		if err := checkClaudeRecovery(updated, e, recoveryHerdrBinary(), e.Environment); err != nil {
			return s, err
		}
	}
	if err := verifyCodexSelection(context.Background(), updated, a.MagpieSelection); err != nil {
		return s, fmt.Errorf("%w: %v", errRecoveryStale, err)
	}
	if !sameSession(s, updated) {
		original, err := reviewBaseline(s)
		if err != nil {
			return s, err
		}
		updated.Reassociations = append(updated.Reassociations, reassociationDecision{Original: original, At: time.Now().UTC(), Reference: a.Recovery.Target, Reason: "Confirmed recovery target in Sessions", Accepted: true, Previous: s.Conversation})
	}
	if directory, err := checkDirectory(s.WorkingDirectory); err != nil || directory != s.WorkingDirectory {
		return s, fmt.Errorf("%w: working directory is unavailable or changed", errRecoveryStale)
	}
	if s.Mode == "magpie" && !claudeMagpieSession(s) {
		if isBlockedAntigravityModelID(s.MagpieModel) {
			return s, errors.New("Magpie Antigravity routes (antigravity, agy-cli, antigravity-plugin) are disabled in Harbor; choose another provider or run Antigravity CLI natively")
		}
		if isManagedSessionInstance(s) {
			if err := requireManagedAntigravityIsolation(s.MagpieURL); err != nil {
				return s, fmt.Errorf("%w: %v", errRecoveryStale, err)
			}
		}
	}
	if s.Mode == "magpie" && !claudeMagpieSession(s) && s.InstanceSnapshot != nil {
		probe := probeGateway(s.MagpieURL)
		if health := s.InstanceSnapshot.health(probe); health.State == instanceChanged || health.State == instanceNotMagpie {
			return s, fmt.Errorf("%w: Magpie instance %s", errRecoveryStale, health.State)
		}
	}
	if pane.PaneID != "" && (!recoveryEndMatches(s, s.Ended) || s.Ended.Source != idleRecoverySource || s.Ended.SocketIdentity != pane.SocketIdentity || s.Ended.Terminal != pane.TerminalID || s.Ended.ShellPID != pane.ShellPID) {
		updated.Ended = &endedEvidence{Source: idleRecoverySource, At: time.Now().UTC(), StartedAt: s.LastStartedAt, RunToken: s.RunToken, SocketIdentity: pane.SocketIdentity, Pane: pane.PaneID, Terminal: pane.TerminalID, ShellPID: pane.ShellPID}
	} else if v.Runtime.Presence == "confirmed_exit" && !sameSession(s, updated) && recoveryEndMatches(s, s.Ended) {
		ended := *s.Ended
		ended.Source, ended.Reference = idleRecoverySource, nil
		updated.Ended = &ended
	}
	if sameSession(s, updated) {
		return s, nil
	}
	if err := changeSessionRecord(s.ID, func(current session) (*session, error) {
		if !sameSession(current, s) || processGroupActive(current.ProcessGroup) {
			return nil, errRecoveryStale
		}
		return &updated, nil
	}); err != nil {
		return s, err
	}
	return updated, nil
}

func recoveryHandshakePath() string {
	return launchHandshakePath("AGENT_HARBOR_BRIDGE_RECOVERY_RESULT", "recovery-result-")
}

const (
	paneLaunchConfirmationTimeout = 20 * time.Second
	paneLaunchDeadlineEnv         = "AGENT_HARBOR_BRIDGE_START_DEADLINE"
)

var errPaneStartupExpired = errors.New("the client did not confirm startup before the pane request expired or was canceled")

func launchHandshakePath(variable, prefix string) string {
	path := os.Getenv(variable)
	if path == "" {
		return ""
	}
	entry := path
	if filepath.Base(path) == "result.json" && os.Getenv(paneLaunchDeadlineEnv) != "" {
		entry = filepath.Dir(path)
	}
	root, err := bridgeHome()
	if err != nil || filepath.Dir(entry) != root || !strings.HasPrefix(filepath.Base(entry), prefix) {
		return ""
	}
	return path
}

type recoveryLaunchResult struct {
	Error  string
	Stale  bool
	PaneID string `json:",omitempty"`
	TabID  string `json:",omitempty"`
}

func launchReceipt(err error) recoveryLaunchResult {
	if err == nil {
		return recoveryLaunchResult{}
	}
	return recoveryLaunchResult{Error: err.Error(), Stale: errors.Is(err, errRecoveryStale)}
}

func (r recoveryLaunchResult) err() error {
	if r.Stale {
		return fmt.Errorf("%w%s", errRecoveryStale, strings.TrimPrefix(r.Error, errRecoveryStale.Error()))
	}
	if r.Error != "" {
		return errors.New(r.Error)
	}
	return nil
}

type paneLaunchConfirmation struct {
	path     string
	deadline time.Time
}

func paneLaunchConfirmationFromEnv() (paneLaunchConfirmation, error) {
	value := os.Getenv(paneLaunchDeadlineEnv)
	if value == "" {
		return paneLaunchConfirmation{}, nil
	}
	deadline, err := time.Parse(time.RFC3339Nano, value)
	path := recoveryHandshakePath()
	if path == "" {
		path = launchHandshakePath("AGENT_HARBOR_BRIDGE_START_RESULT", "pane-start-result-")
	}
	if err != nil || filepath.Base(path) != "result.json" {
		return paneLaunchConfirmation{}, errors.New("invalid Harbor pane startup confirmation")
	}
	return paneLaunchConfirmation{path: path, deadline: deadline}, nil
}

func (c paneLaunchConfirmation) check() error {
	if c.path == "" {
		return nil
	}
	if !time.Now().Before(c.deadline) {
		return errPaneStartupExpired
	}
	info, err := os.Stat(filepath.Dir(c.path))
	if err != nil || !info.IsDir() {
		return errPaneStartupExpired
	}
	return nil
}

func (c paneLaunchConfirmation) report(startErr error) error {
	if err := c.check(); err != nil {
		return err
	}
	receipt := launchReceipt(startErr)
	if startErr == nil {
		receipt.PaneID = os.Getenv("HERDR_PANE_ID")
		receipt.TabID = os.Getenv("HERDR_TAB_ID")
	}
	data, err := json.Marshal(receipt)
	if err != nil {
		return err
	}
	// Prepare outside the request directory. Publishing the receipt and
	// canceling an empty request directory then race in one filesystem step.
	f, err := os.CreateTemp(filepath.Dir(filepath.Dir(c.path)), ".pane-receipt-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err := c.check(); err != nil {
		return err
	}
	return os.Link(f.Name(), c.path)
}

func reportRecoveryLaunch(path string, err error) error {
	data, encodeErr := json.Marshal(launchReceipt(err))
	if encodeErr != nil {
		return encodeErr
	}
	if info, err := os.Stat(path); err != nil || info.Size() != 0 {
		return errors.New("recovery confirmation expired while the pane was opening")
	}
	return writeStateFile(path, data)
}

func awaitRecoveryLaunch(path string) error {
	return awaitPaneLaunch(context.Background(), path)
}

func awaitPaneLaunch(ctx context.Context, path string) error {
	receipt, err := awaitPaneLaunchReceipt(ctx, path)
	if err != nil {
		return err
	}
	return receipt.err()
}

func awaitPaneLaunchReceipt(ctx context.Context, path string) (recoveryLaunchResult, error) {
	var receipt recoveryLaunchResult
	_, harbor := ctx.Deadline()
	if !harbor {
		var cancel func()
		ctx, cancel = context.WithTimeout(ctx, paneLaunchConfirmationTimeout)
		defer cancel()
	}
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		cancelled := ctx.Err() != nil
		if cancelled {
			if !harbor {
				return receipt, fmt.Errorf("%w: the client did not report startup", errRecoveryStale)
			}
			err := os.Remove(filepath.Dir(path))
			if err == nil || os.IsNotExist(err) {
				return receipt, errPaneStartupExpired
			}
			// A committed receipt made the directory nonempty. Read it below.
		}
		data, err := os.ReadFile(path)
		if err != nil {
			if cancelled {
				return receipt, errors.Join(errPaneStartupExpired, err)
			}
			if !harbor || !os.IsNotExist(err) {
				return receipt, err
			}
		}
		if len(data) > 0 {
			err := json.Unmarshal(data, &receipt)
			return receipt, err
		}
		if cancelled {
			return receipt, errPaneStartupExpired
		}
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
}
