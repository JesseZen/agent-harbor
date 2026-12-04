package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// M4 Tier-1 Antigravity Accounts support:
//   - Passive status and quota observation strictly from M2 sanitized statusLine
//     snapshots (<bridgeHome>/runtime/agy-statusline/<ws>/<sid>/<run>.json).
//   - Zero direct Google/CloudCode HTTP calls and zero OS Keychain / OAuth token
//     reads.
//   - Serial manual switch coordination gated on Herdr live pane activity checks
//     across all Harbor-managed Antigravity CLI panes (busy wait/cancel, unknown
//     refusal, and guided official /logout + browser OAuth re-login when idle).
//
// M4 Tier-2 (isolated file-backed multi-account profiles via the undocumented
// AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1 environment variable) is intentionally
// deferred and remains DISABLED. Harbor supports only the default shared OS
// Keychain environment for Antigravity CLI.

const (
	agyAccountStaleAfter    = 30 * time.Minute
	agyAccountRowID         = "account-agy"
	agySharedKeychainScope  = "Shared OS Keychain · external /logout or switches outside Harbor cannot be verified or intercepted."
	agyTier2DeferredMessage = "Tier-2 isolated file-backed profiles are disabled; Harbor uses the default shared OS Keychain only."
)

type agyAccountSnapshot struct {
	Observed        bool                      `json:"observed"`
	Email           string                    `json:"email,omitempty"`
	PlanTier        string                    `json:"plan_tier,omitempty"`
	Quota           map[string]agyQuotaBucket `json:"quota,omitempty"`
	UpdatedAt       time.Time                 `json:"updated_at,omitempty"`
	SessionID       string                    `json:"session_id,omitempty"`
	SessionName     string                    `json:"session_name,omitempty"`
	RunToken        string                    `json:"run_token,omitempty"`
	ClientVersion   string                    `json:"client_version,omitempty"`
	ActivePaneCount int                       `json:"active_pane_count,omitempty"`
}

type agySwitchReadiness struct {
	IdlePanes         []accountSessionOutcome
	AGYProgram        string
	LaunchBlockReason string
	Environment       []string
	WorkingDirectory  string
	Snapshot          agyAccountSnapshot
}

type agyAccountService interface {
	InspectAGYAccount(context.Context) (agyAccountSnapshot, error)
	CheckAGYSwitchReadiness(context.Context) (agySwitchReadiness, error)
}

func hasAGYAccountData(snap *agyStatusSnapshot) bool {
	if snap == nil {
		return false
	}
	return strings.TrimSpace(snap.Email) != "" ||
		strings.TrimSpace(snap.PlanTier) != "" ||
		len(snap.Quota) > 0
}

func isAGYAccountStale(updatedAt, now time.Time) bool {
	if updatedAt.IsZero() {
		return true
	}
	return now.Sub(updatedAt) >= agyAccountStaleAfter
}

func cloneAGYQuotaMap(src map[string]agyQuotaBucket) map[string]agyQuotaBucket {
	if len(src) == 0 {
		return nil
	}
	dst := make(map[string]agyQuotaBucket, len(src))
	for k, b := range src {
		copyBucket := b
		if b.RemainingFraction != nil {
			v := *b.RemainingFraction
			copyBucket.RemainingFraction = &v
		}
		if b.RemainingAmount != nil {
			v := *b.RemainingAmount
			copyBucket.RemainingAmount = &v
		}
		if b.ResetInSeconds != nil {
			v := *b.ResetInSeconds
			copyBucket.ResetInSeconds = &v
		}
		dst[k] = copyBucket
	}
	return dst
}

func agyAccountFromStatusSnapshot(snap *agyStatusSnapshot, sessionName string, activeCount int) agyAccountSnapshot {
	if !hasAGYAccountData(snap) {
		return agyAccountSnapshot{ActivePaneCount: activeCount}
	}
	return agyAccountSnapshot{
		Observed:        true,
		Email:           cleanUI(snap.Email),
		PlanTier:        cleanUI(snap.PlanTier),
		Quota:           cloneAGYQuotaMap(snap.Quota),
		UpdatedAt:       snap.UpdatedAt,
		SessionID:       snap.SessionID,
		SessionName:     cleanUI(sessionName),
		RunToken:        snap.RunToken,
		ClientVersion:   cleanUI(snap.ClientVersion),
		ActivePaneCount: activeCount,
	}
}

func newestAGYSnapshotFromSessions(stateRoot string, sessions []session) agyAccountSnapshot {
	activeCount := 0
	var best *agyStatusSnapshot
	bestSessionName := ""

	consider := func(s session, snap *agyStatusSnapshot) {
		if !hasAGYAccountData(snap) {
			return
		}
		if best == nil ||
			snap.UpdatedAt.After(best.UpdatedAt) ||
			(snap.UpdatedAt.Equal(best.UpdatedAt) && (snap.SessionID < best.SessionID || (snap.SessionID == best.SessionID && snap.RunToken < best.RunToken))) {
			best = snap
			bestSessionName = s.Name
		}
	}

	for _, s := range sessions {
		if s.CLI != agyClient {
			continue
		}
		if processGroupActive(s.ProcessGroup) {
			activeCount++
		}
		if stateRoot == "" || s.ID == "" {
			continue
		}
		ws := sessionWorkspaceID(s)
		if !validAGYSnapshotSegment(ws) || !validAGYSnapshotSegment(s.ID) {
			continue
		}
		seenRun := map[string]bool{}
		if s.RunToken != "" {
			seenRun[s.RunToken] = true
			if snap, err := readAGYStatusSnapshot(stateRoot, ws, s.ID, s.RunToken); err == nil {
				consider(s, snap)
			}
		}
		dir := filepath.Join(filepath.Clean(stateRoot), "runtime", "agy-statusline", ws, s.ID)
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() || !strings.HasSuffix(name, ".json") {
				continue
			}
			runToken := strings.TrimSuffix(name, ".json")
			if runToken == "" || seenRun[runToken] {
				continue
			}
			seenRun[runToken] = true
			if snap, err := readAGYStatusSnapshot(stateRoot, ws, s.ID, runToken); err == nil {
				consider(s, snap)
			}
		}
	}

	return agyAccountFromStatusSnapshot(best, bestSessionName, activeCount)
}

func (harborService) InspectAGYAccount(ctx context.Context) (agyAccountSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return agyAccountSnapshot{}, err
	}
	var sessions []session
	if err := withSessions(func(all []session) ([]session, error) {
		sessions = append([]session(nil), all...)
		return nil, nil
	}); err != nil {
		return agyAccountSnapshot{}, err
	}
	root, err := bridgeHome()
	if err != nil {
		return agyAccountSnapshot{}, err
	}
	return newestAGYSnapshotFromSessions(root, sessions), nil
}

func agyIdleSessions(ctx context.Context, sessions []session) ([]session, error) {
	var agySessions []session
	for _, s := range sessions {
		if s.CLI == agyClient {
			agySessions = append(agySessions, s)
		}
	}
	live, err := checkManagedSessionsIdle(ctx, agySessions, "Antigravity account switch was not started")
	var pending *accountTurnPending
	if errors.As(err, &pending) && pending.detail != "" {
		return nil, errors.New(pending.detail)
	}
	return live, err
}

func (h harborService) CheckAGYSwitchReadiness(ctx context.Context) (agySwitchReadiness, error) {
	if err := ctx.Err(); err != nil {
		return agySwitchReadiness{}, err
	}
	var sessions []session
	if err := withSessions(func(all []session) ([]session, error) {
		sessions = append([]session(nil), all...)
		return nil, nil
	}); err != nil {
		return agySwitchReadiness{}, err
	}
	live, err := agyIdleSessions(ctx, sessions)
	if err != nil {
		return agySwitchReadiness{}, err
	}
	readiness := agySwitchReadiness{}
	for _, s := range live {
		readiness.IdlePanes = append(readiness.IdlePanes, accountSessionOutcome{
			ID:     s.ID,
			Name:   s.Name,
			State:  "idle",
			Detail: "Confirmed idle via Herdr.",
		})
	}
	if root, rootErr := bridgeHome(); rootErr == nil {
		readiness.Snapshot = newestAGYSnapshotFromSessions(root, sessions)
	}
	program, pathErr := nativeAGYPath()
	if pathErr != nil {
		readiness.LaunchBlockReason = pathErr.Error()
		return readiness, nil
	}
	env, envErr := userEnvironment()
	if envErr != nil {
		readiness.LaunchBlockReason = envErr.Error()
		return readiness, nil
	}
	cwd := environmentValue(env, "HOME")
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	if cwd != "" {
		if resolved, dirErr := checkDirectory(cwd); dirErr == nil {
			cwd = resolved
		}
	}
	if err := checkAGYDirectConnection(cwd, env); err != nil {
		readiness.LaunchBlockReason = err.Error()
		return readiness, nil
	}
	readiness.AGYProgram = program
	readiness.Environment = env
	readiness.WorkingDirectory = cwd
	return readiness, nil
}

type agySwitchExec struct {
	program string
	dir     string
	env     []string
	input   io.Reader
	output  io.Writer
	errors  io.Writer
}

func (e *agySwitchExec) Run() error {
	if e.program == "" {
		return fmt.Errorf("official Antigravity CLI (agy) is unavailable")
	}
	cmd := exec.Command(e.program)
	if e.dir != "" {
		cmd.Dir = e.dir
	}
	if len(e.env) > 0 {
		cmd.Env = e.env
	}
	cmd.Stdin = e.input
	cmd.Stdout = e.output
	cmd.Stderr = e.errors
	return cmd.Run()
}

func (e *agySwitchExec) SetStdin(r io.Reader)  { e.input = terminalCommandInput(r) }
func (e *agySwitchExec) SetStdout(w io.Writer) { e.output = w }
func (e *agySwitchExec) SetStderr(w io.Writer) { e.errors = w }
