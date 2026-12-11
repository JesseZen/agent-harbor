package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"
)

type runtimeObservation struct {
	Reference          *herdrIdentity `json:"observed_reference,omitempty"`
	SnapshotAt         time.Time      `json:"snapshot_at"`
	Instance           string         `json:"instance,omitempty"`
	Activity           string         `json:"activity"`
	Presence           string         `json:"presence"`
	Source             string         `json:"source"`
	ObservedAt         time.Time      `json:"observed_at"`
	Workspace          string         `json:"workspace_id,omitempty"`
	Terminal           string         `json:"terminal_id,omitempty"`
	LaunchPending      bool           `json:"launch_pending"`
	InteractiveReady   bool           `json:"interactive_ready"`
	Associated         bool           `json:"associated"`
	RunVerified        bool           `json:"run_verified,omitempty"`
	BackgroundActivity string         `json:"background_activity,omitempty"`
}

type herdrAgent struct {
	Terminal         string            `json:"terminal_id"`
	Workspace        string            `json:"workspace_id"`
	Activity         string            `json:"agent_status"`
	LaunchPending    bool              `json:"launch_pending"`
	InteractiveReady bool              `json:"interactive_ready"`
	Reference        *herdrIdentity    `json:"agent_session"`
	Pane             string            `json:"pane_id"`
	Tab              string            `json:"tab_id"`
	Client           string            `json:"agent"`
	Name             string            `json:"name"`
	Directory        string            `json:"cwd"`
	Tokens           map[string]string `json:"tokens,omitempty"`
}

const agentDiscoveryWarning = "Herdr agent discovery unavailable; recorded sessions are preserved. Reopen the managed workspace and refresh."

var errPaneNotFound = errors.New("pane not found")

func managedDiscoverySocket(root string) (string, error) {
	config := filepath.Join(root, "herdr", "config")
	if _, err := os.Stat(config); os.IsNotExist(err) {
		return "", nil
	}
	config, err := managedConfigContext(root)
	if err != nil {
		return "", errors.New(agentDiscoveryWarning)
	}
	for _, app := range []string{"herdr", "herdr-dev"} {
		socket := filepath.Join(config, app, "sessions", herdrSession, "herdr.sock")
		if managedSocket(root, socket) {
			return socket, nil
		}
	}
	return "", errors.New(agentDiscoveryWarning)
}

// The ambient socket is accepted only within Harbor's managed namespace.
// Outside the popup, inspect only the two supported managed socket locations.
func agentDiscoverySocket() (string, error) {
	root, err := bridgeHome()
	if err != nil {
		return "", err
	}
	if socket := os.Getenv("HERDR_SOCKET_PATH"); socket != "" {
		if !managedSocket(root, socket) {
			return "", errors.New(agentDiscoveryWarning)
		}
		return socket, nil
	}
	return managedDiscoverySocket(root)
}

func agentRPC(socket, method string, params map[string]any, result any) error {
	return agentRPCContext(context.Background(), socket, method, params, result)
}
func agentRPCContext(ctx context.Context, socket, method string, params map[string]any, result any) error {
	return callHerdrRPC(ctx, socket, method, params, result, false)
}

var errHerdrRPCUnavailable = errors.New(agentDiscoveryWarning)

func callHerdrRPC(ctx context.Context, socket, method string, params map[string]any, result any, requireReplyID bool) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	c, err := (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "unix", socket)
	if err != nil {
		return errHerdrRPCUnavailable
	}
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	if deadline, ok := ctx.Deadline(); ok {
		c.SetDeadline(deadline)
	} else {
		c.SetDeadline(time.Now().Add(2 * time.Second))
	}
	if json.NewEncoder(c).Encode(map[string]any{"id": "harbor-agents", "method": method, "params": params}) != nil {
		return errHerdrRPCUnavailable
	}
	var response struct {
		ID     string          `json:"id"`
		Result json.RawMessage `json:"result"`
		Error  json.RawMessage `json:"error"`
	}
	if method == "pane.read" {
		body, readErr := bufio.NewReader(io.LimitReader(c, 65537)).ReadBytes('\n')
		if len(body) > 65536 {
			return errPreviewLarge
		}
		if readErr != nil && readErr != io.EOF || json.Unmarshal(body, &response) != nil || response.ID != "harbor-agents" {
			return errPreviewRead
		}
		var failure struct {
			Code string `json:"code"`
		}
		if json.Unmarshal(response.Error, &failure) == nil {
			switch failure.Code {
			case "method_not_found", "unknown_method", "unsupported_method", "invalid_request":
				return errPreviewUnsupported
			case "pane_not_found":
				return errPreviewTarget
			}
		}
	} else {
		var body json.RawMessage
		if json.NewDecoder(io.LimitReader(c, 65537)).Decode(&body) != nil || len(body) > 65536 || json.Unmarshal(body, &response) != nil {
			return errHerdrRPCUnavailable
		}
		if method == "pane.get" && len(response.Error) > 0 && string(response.Error) != "null" {
			var failure struct {
				Code string `json:"code"`
			}
			if json.Unmarshal(response.Error, &failure) == nil && failure.Code == "pane_not_found" {
				return errPaneNotFound
			}
		}
	}
	if requireReplyID && response.ID != "harbor-agents" {
		return errHerdrRPCUnavailable
	}
	if len(response.Result) == 0 || string(response.Result) == "null" || len(response.Error) > 0 && string(response.Error) != "null" {
		return errHerdrRPCUnavailable
	}
	if json.Unmarshal(response.Result, result) != nil {
		return errHerdrRPCUnavailable
	}
	return nil
}

func unknownRuntime(s session) runtimeObservation {
	r := runtimeObservation{Activity: "unknown", Presence: "not_observed", Source: "none"}
	if !s.Started && s.RunToken == "" {
		r.Presence = "not_started"
	}
	if s.LastExitAt != nil && s.ProcessGroup == 0 && (s.LastStartedAt == nil || !s.LastExitAt.Before(*s.LastStartedAt)) {
		r.Presence = "historical_exit"
		r.Source = "harbor.runner.history"
		r.ObservedAt = *s.LastExitAt
	}
	var ref *herdrIdentity
	if s.Conversation != nil {
		ref = &s.Conversation.Reference
	}
	if e := s.Ended; e != nil && e.Source == "herdr.reviewed_idle_shell" && reflect.DeepEqual(e.StartedAt, s.LastStartedAt) && reflect.DeepEqual(e.Reference, ref) && (s.LastStartedAt != nil || e.RunToken == s.RunToken) && !processGroupActive(s.ProcessGroup) && r.Presence != "historical_exit" {
		r.Presence = "confirmed_exit"
		r.Source = e.Source
		r.ObservedAt = e.At
	}
	return r
}

func agentObservation(a herdrAgent, at time.Time, associated bool) runtimeObservation {
	activity := a.Activity
	switch activity {
	case "idle", "working", "blocked", "done", "unknown":
	default:
		activity = "unknown"
	}
	bg := ""
	if (activity == "idle" || activity == "done") && len(a.Tokens) > 0 {
		bg = strings.TrimSpace(cleanUI(a.Tokens["bg"]))
	}
	return runtimeObservation{Reference: a.Reference, Activity: activity, Presence: "observed", Source: "herdr.agent.list", ObservedAt: at, Workspace: a.Workspace, Terminal: a.Terminal, LaunchPending: a.LaunchPending, InteractiveReady: a.InteractiveReady, Associated: associated, BackgroundActivity: bg}
}

func conversationAssociationWarning(s session, ref *herdrIdentity) string {
	return conversationAssociationWarningWithAGYStatus(s, ref, nil)
}

func conversationAssociationWarningWithAGYStatus(s session, ref *herdrIdentity, agySnap *agyStatusSnapshot) string {
	if ref != nil && (s.Conversation != nil && s.Conversation.Reference != *ref || s.CodexSessionID != "" && (ref.Kind != "id" || ref.Value != s.CodexSessionID)) {
		if !agySubagentReferenceSuppressed(s, ref, agySnap) {
			return "Current conversation differs from the saved one."
		}
	}
	if s.Conversation != nil {
		switch s.Conversation.Status {
		case "conflict":
			return "Conversation identity conflicts with the saved record."
		case "invalid_report":
			return "Conversation identity report is invalid."
		}
	}
	return ""
}

// A conversation reference may not exist before the client's first turn.
// Herdr's foreground process group and the runner's token can independently
// establish which live terminal contains this run, without establishing the
// conversation identity. Never use this evidence as recovery authority.
func verifiedForegroundRun(ctx context.Context, socket, identity string, agent herdrAgent, views []sessionView) int {
	if agent.Terminal == "" || agent.Workspace == "" {
		return -1
	}
	candidates := []int{}
	for i := range views {
		s := views[i].session
		if s.Archived || s.HerdrSocket != socket || s.HerdrSocketIdentity != identity || s.HerdrPane != agent.Pane || s.HerdrTab == "" || s.HerdrTab != agent.Tab || s.CLI != agent.Client || s.RunToken == "" || s.ProcessGroup <= 1 {
			continue
		}
		candidates = append(candidates, i)
	}
	if len(candidates) == 0 {
		return -1
	}
	var response struct {
		Process struct {
			Pane  string `json:"pane_id"`
			Group int    `json:"foreground_process_group_id"`
		} `json:"process_info"`
	}
	if agentRPCContext(ctx, socket, "pane.process_info", map[string]any{"pane_id": agent.Pane}, &response) != nil || response.Process.Pane != agent.Pane || response.Process.Group <= 1 || socketIdentity(socket) != identity {
		return -1
	}
	match := -1
	for _, i := range candidates {
		s := views[i].session
		if s.ProcessGroup != response.Process.Group || !processGroupActive(s.ProcessGroup) {
			continue
		}
		facts, err := readProcessFacts(s.ProcessGroup)
		if err != nil || facts.Variables["AH_SESSION_RUN_TOKEN"] != s.RunToken || !profileProcessMatches(s, facts) {
			continue
		}
		if match != -1 {
			return -1 // Ambiguous records must not silently claim the terminal.
		}
		match = i
	}
	return match
}

func herdrAgentSnapshot(ctx context.Context) (string, string, []herdrAgent, error) {
	socket, observer, err := sessionDiscoverySocket(ctx)
	if err != nil || socket == "" {
		return "", "", nil, err
	}
	snapshot := herdrAgentSnapshotOnSocket
	if observer != nil {
		snapshot = observer.snapshot
	}
	identity, agents, err := snapshot(ctx, socket)
	if err != nil {
		return "", "", nil, err
	}
	return socket, identity, agents, nil
}

func herdrAgentSnapshotOnSocket(ctx context.Context, socket string) (identity string, agents []herdrAgent, err error) {
	identity = socketIdentity(socket)
	var result struct {
		Agents *[]herdrAgent `json:"agents"`
	}
	if err := agentRPCContext(ctx, socket, "agent.list", map[string]any{}, &result); err != nil {
		return "", nil, err
	}
	if result.Agents == nil || identity == "" || socketIdentity(socket) != identity {
		return "", nil, errors.New(agentDiscoveryWarning)
	}
	unique := map[string]bool{}
	for _, agent := range *result.Agents {
		if agent.Pane == "" || unique[agent.Pane] {
			return "", nil, errors.New(agentDiscoveryWarning)
		}
		unique[agent.Pane] = true
	}
	return identity, *result.Agents, nil
}

func unobservedStatus(r runtimeObservation) string {
	switch r.Presence {
	case "historical_exit", "confirmed_exit":
		return "Stopped"
	case "not_started":
		return "Not started"
	}
	return "Unknown"
}

func mergeHerdrAgents(ctx context.Context, views []sessionView) ([]sessionView, error) {
	for i := range views {
		views[i].Runtime = unknownRuntime(views[i].session)
		views[i].Running = false
		views[i].Status = unobservedStatus(views[i].Runtime)
	}
	socket, identity, agents, err := herdrAgentSnapshot(ctx)
	if err != nil || socket == "" {
		return views, err
	}
	return mergeHerdrAgentsWithSnapshot(ctx, views, socket, identity, agents), nil
}

func mergeHerdrAgentsOnSocket(ctx context.Context, socket string, views []sessionView) ([]sessionView, error) {
	for i := range views {
		views[i].Runtime = unknownRuntime(views[i].session)
		views[i].Running = false
		views[i].Status = unobservedStatus(views[i].Runtime)
	}
	if socket == "" {
		return views, errors.New(agentDiscoveryWarning)
	}
	identity, agents, err := herdrAgentSnapshotOnSocket(ctx, socket)
	if err != nil {
		return views, err
	}
	return mergeHerdrAgentsWithSnapshot(ctx, views, socket, identity, agents), nil
}

func mergeHerdrAgentsWithSnapshot(ctx context.Context, views []sessionView, socket, identity string, agents []herdrAgent) []sessionView {
	at := time.Now().UTC()
	for i := range views {
		views[i].Runtime.SnapshotAt = at
		views[i].Runtime.Instance = identity
	}
	seen := map[string]bool{}
	for _, agent := range agents {
		if agent.Pane == "" || seen[agent.Pane] {
			continue
		}
		seen[agent.Pane] = true
		owned := false
		for i := range views {
			v := &views[i]
			if v.Archived {
				continue
			}
			// A pane number alone can be reused. Fresh official conversation evidence
			// must agree with this run before attaching its connection intent.
			c := v.Conversation
			if v.HerdrSocket == socket && v.HerdrSocketIdentity == identity && v.HerdrPane == agent.Pane && v.HerdrTab == agent.Tab && v.CLI == agent.Client && v.RunToken != "" && c != nil && c.Status == "observed" && !retiredCodexIdentity(v.session) && c.RunToken == v.RunToken && c.SocketIdentity == identity && c.Pane == agent.Pane && agent.Reference != nil && c.Reference == *agent.Reference && agent.Terminal != "" && agent.Workspace != "" && processGroupActive(v.ProcessGroup) {
				v.Runtime = agentObservation(agent, at, true)
				v.Runtime.SnapshotAt = at
				v.Runtime.Instance = identity
				v.Running = true
				v.Status = runtimeLabel(v.Runtime)
				owned = true
				break
			}
		}
		if owned {
			continue
		}
		if i := verifiedForegroundRun(ctx, socket, identity, agent, views); i >= 0 {
			v := &views[i]
			v.Runtime = agentObservation(agent, at, false)
			v.Runtime.SnapshotAt, v.Runtime.Instance, v.Runtime.RunVerified = at, identity, true
			v.Running = true
			v.Status = runtimeLabel(v.Runtime)
			if warning := conversationAssociationWarning(v.session, agent.Reference); warning != "" {
				v.Reason, v.Health = warning, "needs_review"
			}
			continue
		}
		name := agent.Name
		if name == "" {
			name = agent.Client
		}
		if name == "" {
			name = "Herdr agent"
		}
		ref, _ := json.Marshal(agent.Reference)
		digest := sha256.Sum256([]byte(socket + "\x00" + identity + "\x00" + agent.Workspace + "\x00" + agent.Terminal + "\x00" + agent.Pane + "\x00" + string(ref)))
		r := agentObservation(agent, at, false)
		r.SnapshotAt = at
		r.Instance = identity
		views = append(views, sessionView{session: session{ID: fmt.Sprintf("external:%x", digest[:16]), Name: name, CLI: agent.Client, Mode: "unknown", WorkingDirectory: agent.Directory, HerdrPane: agent.Pane, HerdrTab: agent.Tab, HerdrSocket: socket, HerdrSocketIdentity: identity}, External: true, Running: true, Runtime: r, Status: runtimeLabel(r)})
	}
	return views
}

func runtimeLabel(r runtimeObservation) string {
	if r.LaunchPending {
		return "Starting"
	}
	switch r.Activity {
	case "idle":
		return "Idle"
	case "working":
		return "Working"
	case "blocked":
		return "Blocked"
	case "done":
		return "Done"
	}
	return "Unknown"
}
