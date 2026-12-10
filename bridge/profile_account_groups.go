package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"time"
)

// Only explicit pooled attachments can share an account refresh. PID, socket
// path, and even device/inode may be reused; never coalesce private/old records.
func groupCodexRefreshSessions(live []session) [][]session {
	type bucket struct {
		profile                         profileBinding
		pid                             int
		generation, socket, inode, home string
	}
	var groups [][]session
	index := make(map[bucket]int)
	for _, s := range live {
		if s.CodexPoolGeneration != "" && s.CodexServerPID > 1 && s.CodexServerSocketID != "" &&
			filepath.IsAbs(s.CodexServerSocket) && filepath.IsAbs(s.CodexHome) && s.Profile != nil &&
			s.Profile.Client == "codex" && s.Profile.ProfileID != "" && s.Profile.WorkspaceID != "" && s.Profile.EnvironmentID != "" {
			key := bucket{*s.Profile, s.CodexServerPID, s.CodexPoolGeneration, s.CodexServerSocket, s.CodexServerSocketID, s.CodexHome}
			if i, ok := index[key]; ok {
				groups[i] = append(groups[i], s)
				continue
			}
			index[key] = len(groups)
		}
		groups = append(groups, []session{s})
	}
	return groups
}

// A legacy/in-process window without any live account endpoint cannot issue
// our RPC or consume our leader attempt. It still gets its own explicit result.
var errNoCodexRefreshEndpoint = errors.New("no live App Server for this window; reopen the same Conversation")

func checkCodexRefreshGroup(ctx context.Context, members []session) error {
	if len(members) == 0 {
		return errors.New("missing App Server members")
	}
	s := members[0]
	if s.CodexPoolGeneration == "" && len(members) == 1 &&
		(s.CodexServerPID <= 1 || s.CodexServerSocket == "" || s.CodexServerSocketID == "" || !processGroupActive(s.ProcessGroup)) {
		return errNoCodexRefreshEndpoint
	}
	if err := checkCodexRefreshPanes(ctx, members); err != nil {
		return err
	}
	if s.CodexPoolGeneration != "" {
		if verifyCodexPoolMembers(members) {
			return nil
		}
	} else if len(members) == 1 && verifyCodexServer(s) {
		return nil
	}
	return errors.New("the App Server or its attached windows could not be verified; reopen the same Conversation")
}

// Window activity is independent of endpoint ownership. An idle window may
// allow saving a Profile change even when its server cannot confirm adoption.
func checkCodexRefreshPanes(ctx context.Context, members []session) error {
	if len(members) == 0 {
		return nil
	}
	socket, _, err := sessionDiscoverySocket(ctx)
	if err != nil || socket == "" {
		return fmt.Errorf("%s: Herdr window activity could not be verified", members[0].Name)
	}
	instance := socketIdentity(socket)
	// The initial Profile preflight already enumerated all panes. Do not
	// enumerate every pane again for every bucket when rechecking a member.
	for _, member := range members {
		if instance == "" || socket != member.HerdrSocket || instance != member.HerdrSocketIdentity {
			return fmt.Errorf("%s: the window's Herdr instance changed", member.Name)
		}
		pane, err := readPaneReadySnapshot(ctx, socket, member.HerdrPane)
		if err != nil {
			return fmt.Errorf("%s: %w", member.Name, err)
		}
		if verifiedForegroundRun(ctx, socket, instance, pane.herdrAgent, []sessionView{{session: member}}) < 0 {
			return fmt.Errorf("%s: the foreground run is no longer verified", member.Name)
		}
		if err := checkCodexRefreshPane(pane, member); err != nil {
			return fmt.Errorf("%s: %w", member.Name, err)
		}
	}
	return nil
}

// Herdr 0.9.5 only projects launch_pending in agent.list. An absent flag on
// pane.get is not proof: require B1's native idle observation for this exact
// foreground generation as well as the matching general activity state.
func checkCodexRefreshPane(pane paneReadySnapshot, member session) error {
	state, err := pane.readyStatus("codex", paneLaunchResult{PaneID: member.HerdrPane, TabID: member.HerdrTab}, member.ProcessGroup, "")
	if err != nil {
		return err
	}
	if state == "idle" && (pane.Activity == "idle" || pane.Activity == "done") && !pane.LaunchPending {
		return nil
	}
	// readyStatus intentionally withholds "working" from launch-readiness
	// callers. Here an identified busy turn should defer, not fail as unknown.
	var native codexProgramStatus
	busy := pane.Activity
	if pane.LaunchPending {
		busy = "starting"
	} else if pane.Client == "codex" && pane.Terminal != "" && pane.Revision != 0 && member.ProcessGroup > 1 &&
		json.Unmarshal(pane.Program, &native) == nil && native.Group == member.ProcessGroup &&
		(native.Status == "working" || native.Status == "blocked") {
		busy = native.Status
	}
	if busy == "working" || busy == "blocked" || busy == "starting" {
		return &accountTurnPending{name: member.Name, busy: []accountBusySession{{ID: member.ID, Name: member.Name, State: busy}}}
	}
	return errors.New("a window has no current, verified native idle observation")
}

func usableCodexSwitchGrant(auth codexAuthFile, selected string) bool {
	// Leave time for the next bounded App Server call. Opaque access tokens
	// carry no expiry proof; one server may attempt renewal, not a whole pool.
	return auth.info != nil && auth.row.Key == selected && auth.row.Expires != nil &&
		*auth.row.Expires > time.Now().Add(45*time.Second).Unix()
}

func rotatedCodexSwitchGrant(before, after codexAuthFile) bool {
	refresh := func(auth codexAuthFile) string {
		var doc struct {
			Tokens struct {
				Refresh string `json:"refresh_token"`
			}
		}
		if json.Unmarshal(auth.data, &doc) != nil {
			return ""
		}
		return doc.Tokens.Refresh
	}
	a, b := refresh(before), refresh(after)
	return before.accessToken != after.accessToken && a != "" && b != "" && a != b
}

var errCodexSwitchGeneration = errors.New("the selected credential changed or its usable lifetime could not be verified; no further App Server was refreshed")

// Caller holds the Profile launch/mutation lock. Only the first bucket may
// consume an expiring grant. Every subsequent bucket must see that exact
// on-disk generation (identity, bytes and inode), not just the same account.
// check proves all current members idle and attached, refresh calls its guard
// immediately before mutating the server, and the result is rechecked afterward.
func switchCodexRefreshGroups(live []session, path, selected string, initial codexAuthFile, check func([]session) error, refresh func(session, func() error) error) ([]accountSessionOutcome, codexAuthFile) {
	out := make([]accountSessionOutcome, len(live))
	positions := make(map[string]int, len(live))
	valid := initial.info != nil && selected != "" && initial.row.Key == selected
	for i, s := range live {
		out[i] = accountSessionOutcome{ID: s.ID, Name: s.Name, State: "not confirmed", Detail: "Window or selected login identity is ambiguous."}
		if _, duplicate := positions[s.ID]; duplicate || s.ID == "" {
			valid = false
		}
		positions[s.ID] = i
	}
	if !valid {
		return out, initial
	}
	pinned := initial
	allowRotation := !usableCodexSwitchGrant(initial, selected)
	leaderPending := true
	var stop error
	for _, members := range groupCodexRefreshSessions(live) {
		leader := leaderPending
		guard := func() error {
			if err := check(members); err != nil {
				return err
			}
			if pinned.verify(path) != nil || !leader && !usableCodexSwitchGrant(pinned, selected) {
				return errCodexSwitchGeneration
			}
			return nil
		}
		err := stop
		if err == nil {
			err = guard()
		}
		noEndpoint := errors.Is(err, errNoCodexRefreshEndpoint)
		if err == nil {
			leaderPending = false // never retry an attempted redemption on another server
			err = refresh(members[0], guard)
		}
		if err == nil {
			err = check(members)
		}
		if err == nil {
			after, readErr := readCodexAuthFile(path)
			switch {
			case readErr != nil || !usableCodexSwitchGrant(after, selected):
				err = errCodexSwitchGeneration
			case pinned.same(after):
			case leader && allowRotation && rotatedCodexSwitchGrant(initial, after):
				pinned = after
			default:
				err = errCodexSwitchGeneration
			}
		}
		for _, s := range members {
			o := &out[positions[s.ID]]
			if err != nil {
				o.Detail = err.Error()
			} else {
				o.State, o.Detail = "switched", "Selected login verified in this window's attached App Server."
			}
		}
		if leader && err != nil && !noEndpoint {
			stop = errors.New("the first App Server did not prove the selected login and credential; remaining servers were not refreshed")
		}
		if errors.Is(err, errCodexSwitchGeneration) {
			stop = err
		}
	}
	if pinned.verify(path) != nil {
		invalidateCodexAdoptions(out)
	}
	return out, pinned
}

func invalidateCodexAdoptions(out []accountSessionOutcome) {
	for i := range out {
		if out[i].State == "switched" {
			out[i].State, out[i].Detail = "not confirmed", errCodexSwitchGeneration.Error()
		}
	}
}
