package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// Opt-in experiment, not an authorization for arbitrary gateway routes.
// The only listener is private to one managed launch; idle sessions without
// this opt-in allocate neither a listener nor a poller.
const claudeModelHookOptIn = "AGENT_HARBOR_EXPERIMENTAL_CLAUDE_LIVE_ROUTE"
const modelSwitchPre = "PreModelSwitch"
const modelSwitchPost = "PostModelSwitch"

var errUnverifiedModelSwitch = errors.New("Claude model change was not verified; Harbor retained its saved model")

type claudeModelPickerRow struct {
	Model string `json:"model"`
}
type claudeModelHTTPHook struct {
	Type      string `json:"type"`
	URL       string `json:"url"`
	Timeout   int    `json:"timeout"`
	OnFailure string `json:"onFailure,omitempty"`
}
type claudeModelHookGroup struct {
	Hooks []claudeModelHTTPHook `json:"hooks"`
}
type claudeModelHookSettings struct {
	apiURL, apiSecret string // Never serialized as hook/picker fields.
	ModelPicker       struct {
		Options               []claudeModelPickerRow `json:"options"`
		ReplaceBuiltInOptions bool                   `json:"replaceBuiltInOptions"`
	} `json:"modelPicker"`
	Hooks map[string][]claudeModelHookGroup `json:"hooks"`
}

type claudeModelEvent struct {
	Event     string          `json:"hook_event_name"`
	PromptID  string          `json:"prompt_id"`
	UUID      string          `json:"session_id"`
	Directory string          `json:"cwd"`
	From      string          `json:"from_model"`
	To        string          `json:"to_model"`
	Requested string          `json:"requested_model"`
	Source    string          `json:"source"`
	AgentID   json.RawMessage `json:"agent_id"`
	AgentType json.RawMessage `json:"agent_type"`
}

func safeClaudeMenuID(id string) bool {
	p, m, ok := strings.Cut(id, "/")
	if !ok || p == "" || m == "" || len(id) > 256 || strings.Contains(id, "://") {
		return false
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("-._+:/", c)) {
			return false
		}
	}
	return true
}

func claudeMenuRoutes(models []catalogModel) (rows []claudeModelPickerRow, allowed map[string]bool) {
	allowed = make(map[string]bool)
	count := make(map[string]int)
	models = filterClaudeMagpieModels(models)
	for _, m := range models {
		count[m.ID]++
	}
	for _, m := range models {
		if count[m.ID] == 1 && safeClaudeMenuID(m.ID) {
			rows = append(rows, claudeModelPickerRow{Model: m.ID})
			allowed[m.ID] = true
		}
	}
	return
}

func (e claudeModelEvent) explicit(allowed map[string]bool) bool {
	return (e.Event == modelSwitchPre || e.Event == modelSwitchPost) &&
		(e.Source == "command" || e.Source == "picker") && len(e.AgentID) == 0 && len(e.AgentType) == 0 &&
		claudeUUID.MatchString(e.UUID) && e.From != e.To && e.Requested == e.To && allowed[e.From] && allowed[e.To]
}

type claudeModelEdge struct{ uuid, from, to, source, action string }
type claudeModelEpoch struct {
	observed, metadata                     int64
	pane, tab, terminal, workspace, socket string
}

func modelEpoch(s session, p paneReadySnapshot) claudeModelEpoch {
	var metadata int64
	if s.MetadataUpdatedAt != nil {
		metadata = s.MetadataUpdatedAt.UnixNano()
	}
	return claudeModelEpoch{s.Conversation.ObservedAt.UnixNano(), metadata, p.Pane, p.Tab, p.Terminal, p.Workspace, s.HerdrSocketIdentity}
}

func (e claudeModelEvent) edge() claudeModelEdge {
	return claudeModelEdge{e.UUID, e.From, e.To, e.Source, e.PromptID}
}

// The upstream event has no sequence number. A single matching Pre/Post pair
// can advance the saved edge by CAS. Overlap, missing halves, repeated action
// nonces or exhausting the bounded journal disarm the run.
// Never guess which of two indistinguishable native notifications came last.
type claudeModelSwitchOrder struct {
	pending   *claudeModelEdge
	epoch     claudeModelEpoch
	seen      map[string]bool
	released  string
	uncertain bool
}

func (o *claudeModelSwitchOrder) advance(e claudeModelEvent, current string, epoch claudeModelEpoch) (write bool, ok bool) {
	if o.uncertain {
		return false, false
	}
	if o.seen == nil {
		o.seen = make(map[string]bool)
	}
	edge := e.edge()
	if !validClaudeSwitchNonce(e.PromptID) || e.From != current || o.seen[e.PromptID] || len(o.seen) >= 128 {
		o.uncertain = true
		return false, false
	}
	switch e.Event {
	case modelSwitchPre:
		if o.pending == nil {
			o.pending = &edge
			o.released = ""
			o.epoch = epoch
			return false, true
		}
	case modelSwitchPost:
		if o.pending != nil && *o.pending == edge && o.epoch == epoch && e.PromptID == o.released {
			o.seen[e.PromptID] = true
			o.pending = nil
			return true, true
		}
	}
	o.uncertain = true
	return false, false
}

// Native prompt_id is an action nonce, not a timestamp. Only an actually
// released, synchronous Pre callback can authorize its matching Post. Replay
// of any used nonce fails even with different endpoints or a different source.
func validClaudeSwitchNonce(id string) bool {
	return claudeUUID.MatchString(id) && strings.ToLower(id) == id && id[14] == '4' && strings.ContainsRune("89ab", rune(id[19]))
}

func (o *claudeModelSwitchOrder) releasePre(e claudeModelEvent) bool {
	if !validClaudeSwitchNonce(e.PromptID) || o.uncertain || o.pending == nil || *o.pending != e.edge() || e.Event != modelSwitchPre || o.released != "" {
		o.uncertain = true
		return false
	}
	o.released = e.PromptID
	return true
}

type claudeModelHook struct {
	root, set, run, executable, path, address, gatewayKey string
	port                                                  int
	base                                                  session
	env                                                   profileClientEnvironment
	evidence                                              claudeSessionEnvironment
	routes                                                map[string]bool
	tokens, bindings, countTokens                         map[string]string
	pid                                                   atomic.Int64
	mu                                                    sync.Mutex
	order                                                 claudeModelSwitchOrder
	apiSecret, active                                     string
	routeEpoch, nextFlight                                uint64
	flights                                               map[uint64]context.CancelFunc
	slots, countQueue, countParallel                      chan struct{}
	epochChanged                                          chan struct{}
	transport                                             *http.Transport
	server                                                *http.Server
	done                                                  chan struct{}
}

func startClaudeModelHook(s session, env profileClientEnvironment, ce claudeSessionEnvironment, run, key string) (*claudeModelHook, *claudeModelHookSettings, error) {
	if runtime.GOOS != "linux" {
		return nil, nil, errors.New("experimental Claude native model persistence requires Linux socket ownership evidence; use Harbor model editing instead")
	}
	sv := parseSemver(ce.Version)
	if !sv.valid || sv.String() != ce.Version || compareSemver(sv, parsedSemver{major: 2, minor: 1, patch: 295, valid: true}) < 0 {
		return nil, nil, errors.New("experimental Claude native model persistence requires Claude Code 2.1.295 or newer (blocking HTTP hooks)")
	}
	if s.Profile == nil || s.RecoverySetupSkipped || s.InstanceSnapshot == nil || !claudeMagpieSession(s) {
		return nil, nil, errors.New("experimental Claude native model persistence requires a Profile-bound Magpie run with Herdr identity observation")
	}
	root, err := bridgeHome()
	if err != nil {
		return nil, nil, err
	}
	set, err := readSessionSet(root)
	if err != nil {
		return nil, nil, errors.New("experimental Claude native model persistence requires an active workspace session set")
	}
	executable, err := filepath.EvalSymlinks(ce.Executable)
	if err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	catalog, err := strictClaudeCatalog(ctx, s, key)
	if err != nil {
		return nil, nil, err
	}
	if _, err := reviewedStrictBinding(s, s.MagpieModel, catalog, false); err != nil {
		return nil, nil, err
	}
	rows, allowed := claudeMenuRoutes(catalog.models)
	if !allowed[s.MagpieModel] || len(rows) > 1024 {
		return nil, nil, errors.New("native model picker requires an unambiguous, bounded catalog containing the recorded route")
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, nil, err
	}
	h := &claudeModelHook{root: root, set: set, base: s, env: env, evidence: ce, run: run, executable: executable, routes: allowed, tokens: catalog.tokens, bindings: catalog.bindings, countTokens: catalog.countTokens, gatewayKey: claudeMagpieGatewayToken(key),
		apiSecret: randomHexToken(32), active: s.MagpieModel, slots: make(chan struct{}, 4), countQueue: make(chan struct{}, 64), countParallel: make(chan struct{}, 3), flights: make(map[uint64]context.CancelFunc), transport: claudeGuardTransport(),
		path: "/harbor/model/" + randomHexToken(16), address: listener.Addr().String(), port: listener.Addr().(*net.TCPAddr).Port, done: make(chan struct{})}
	h.server = &http.Server{Handler: http.HandlerFunc(h.serve), ReadHeaderTimeout: 2 * time.Second, ReadTimeout: 45 * time.Second, IdleTimeout: 2 * time.Second, MaxHeaderBytes: 16 << 10, ErrorLog: log.New(io.Discard, "", 0)}
	h.server.SetKeepAlivesEnabled(false)
	go func() { defer close(h.done); _ = h.server.Serve(listener) }()
	ui := &claudeModelHookSettings{apiURL: "http://" + h.address, apiSecret: h.apiSecret}
	ui.ModelPicker.Options = rows
	ui.ModelPicker.ReplaceBuiltInOptions = true
	ui.Hooks = make(map[string][]claudeModelHookGroup)
	for _, event := range []string{modelSwitchPre, modelSwitchPost} {
		onFailure := ""
		if event == modelSwitchPre {
			onFailure = "block"
		}
		ui.Hooks[event] = []claudeModelHookGroup{
			{[]claudeModelHTTPHook{{Type: "http", URL: "http://" + h.address + h.path, Timeout: 6, OnFailure: onFailure}}},
		}
	}
	return h, ui, nil
}

func (h *claudeModelHook) close() {
	h.pid.Store(0)
	h.mu.Lock()
	h.breakFlightsLocked()
	h.mu.Unlock()
	h.transport.CloseIdleConnections()
	_ = h.server.Close()
	<-h.done
	h.mu.Lock()
	h.mu.Unlock()
}

func (h *claudeModelHook) serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.EscapedPath() != h.path {
		h.serveAPI(w, r)
		return
	}
	pid := int(h.pid.Load())
	if r.Method != "POST" || r.Host != h.address || r.URL.IsAbs() || r.URL.Path != h.path || r.URL.RawQuery != "" || !claudeHookSocketOwned(pid, r.RemoteAddr, h.port) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 32<<10))
	var e claudeModelEvent
	if err != nil || json.Unmarshal(data, &e) != nil {
		h.mu.Lock()
		h.order.uncertain = true
		h.breakFlightsLocked()
		h.mu.Unlock()
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	h.mu.Lock()
	defer h.mu.Unlock()
	explicit := len(e.AgentID) == 0 && len(e.AgentType) == 0 && (e.Source == "picker" || e.Source == "command")
	ok := !explicit || validClaudeSwitchNonce(e.PromptID)
	if ok {
		ok = h.ownedEventLocked(e, func() error { return h.apply(ctx, e, pid, r.RemoteAddr) })
	} else {
		h.order.uncertain = true
		h.breakFlightsLocked()
	}
	if !ok {
		// No event-provided model/path/prompt/secret is reflected or recorded.
		if e.Event == modelSwitchPre {
			_, _ = io.WriteString(w, `{"decision":"block","reason":"Harbor did not verify the route. Messages are paused; use Harbor Edit and restart."}`)
		} else {
			_, _ = io.WriteString(w, `{"systemMessage":"Harbor could not verify this model selection. Messages are paused. Use Harbor Edit and restart this session."}`)
		}
		return
	}
	if explicit && e.Event == modelSwitchPre {
		w.Header().Set("Content-Length", "2")
		_, writeErr := io.WriteString(w, "{}")
		if writeErr != nil || http.NewResponseController(w).Flush() != nil || ctx.Err() != nil || !h.order.releasePre(e) {
			h.order.uncertain = true
			h.breakFlightsLocked()
		}
		return
	}
	if e.Event == modelSwitchPost && e.explicit(h.routes) {
		_ = json.NewEncoder(w).Encode(map[string]string{"systemMessage": "Harbor session route: " + e.To})
		return
	}
	_, _ = io.WriteString(w, "{}")
}

// Called only after verifying the remote TCP socket belongs to the main CLI.
// A fully authenticated but unprovable intervening event breaks any pending
// pair, even if the event fails a cheap gate before reaching the CAS.
func (h *claudeModelHook) ownedEvent(e claudeModelEvent, dispatch func() error) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.ownedEventLocked(e, dispatch)
}
func (h *claudeModelHook) ownedEventLocked(e claudeModelEvent, dispatch func() error) bool {
	if len(e.AgentID) != 0 || len(e.AgentType) != 0 {
		return true
	}
	if e.Source != "picker" && e.Source != "command" {
		if h.order.pending != nil {
			h.order.uncertain = true
			h.breakFlightsLocked()
		}
		return true
	}
	if !e.explicit(h.routes) || e.Directory != h.base.WorkingDirectory || dispatch() != nil {
		h.order.uncertain = true
		h.breakFlightsLocked()
		return false
	}
	// A successful Post is already committed to SQLite inside dispatch().
	// No competing admission can observe the database/cache gap.
	h.breakFlightsLocked()
	if e.Event == modelSwitchPost {
		h.active = e.To
	}
	return true
}

func sameClaudeModelInstance(a, b *magpieInstance) bool {
	return a != nil && b != nil && a.ID != "" && a.ID == b.ID && a.Kind == b.Kind && a.Address == b.Address && a.ConfigDir != "" && a.ConfigDir == b.ConfigDir
}

func (h *claudeModelHook) matches(s session, pane paneReadySnapshot, e claudeModelEvent, pid int) bool {
	c := s.Conversation
	return pid > 1 && s.Started && s.ReportedCodexID == "" && s.ProcessGroup == pid && s.RunnerPID == os.Getpid() && s.RunToken == h.run && s.ID == h.base.ID && claudeMagpieSession(s) && !s.RecoverySetupSkipped &&
		s.Profile != nil && h.base.Profile != nil && *s.Profile == *h.base.Profile && s.WorkingDirectory == h.base.WorkingDirectory && e.Directory == s.WorkingDirectory &&
		s.InstanceID == h.base.InstanceID && s.MagpieURL == h.base.MagpieURL && sameClaudeModelInstance(h.base.InstanceSnapshot, s.InstanceSnapshot) &&
		s.ClaudeEnvironment != nil && s.ClaudeEnvironment.ConfigDir == h.evidence.ConfigDir && s.ClaudeEnvironment.ConfigIdentity == h.evidence.ConfigIdentity &&
		s.ClaudeEnvironment.ProjectIdentity == h.evidence.ProjectIdentity && s.ClaudeEnvironment.Executable == h.evidence.Executable && s.ClaudeEnvironment.Version == h.evidence.Version &&
		s.ClaudeEnvironment.MagpieURL == s.MagpieURL && s.ClaudeEnvironment.MagpieModel == s.MagpieModel && s.ClaudeEnvironment.StrictRouteBinding == h.bindings[s.MagpieModel] &&
		s.HerdrSocket != "" && pane.Reference != nil && c != nil && c.Provenance == "herdr-pane-observation" && !c.ObservedAt.IsZero() && c.ObservedReference != nil && *c.ObservedReference == *pane.Reference && c.ConflictingReference == nil && c.LiveReference != nil && *c.LiveReference == *pane.Reference &&
		claudeResumeObserved(s, pane, e.UUID)
}

func (h *claudeModelHook) apply(ctx context.Context, e claudeModelEvent, pid int, remote string) error {
	if h.order.uncertain || int(h.pid.Load()) != pid {
		return errUnverifiedModelSwitch
	}
	var cur session
	live, err := withClaudeRouteSet(ctx, h.root, syscall.LOCK_SH, func(set string) error {
		if set != h.set {
			return errUnverifiedModelSwitch
		}
		var er error
		cur, er = getLiveSession(h.root, set, h.base.ID)
		return er
	})
	if err != nil || !live || cur.ProcessGroup != pid || !managedSocket(h.root, cur.HerdrSocket) || socketIdentity(cur.HerdrSocket) != cur.HerdrSocketIdentity {
		return errUnverifiedModelSwitch
	}
	pane, err := readPaneReadySnapshot(ctx, cur.HerdrSocket, cur.HerdrPane)
	if err != nil || !h.matches(cur, pane, e, pid) || verifiedForegroundRun(ctx, cur.HerdrSocket, cur.HerdrSocketIdentity, pane.herdrAgent, []sessionView{{session: cur}}) != 0 {
		return errUnverifiedModelSwitch
	}
	facts, err := readProcessFacts(pid)
	if err != nil || facts.Executable != h.executable || facts.Variables["AGENT_HARBOR_SESSION_ID"] != cur.ID || facts.Variables["HERDR_PANE_ID"] != cur.HerdrPane || facts.Variables["HERDR_SOCKET_PATH"] != cur.HerdrSocket || !profileProcessMatches(cur, facts) || checkClaudeDirectories(cur, h.env) != nil {
		return errUnverifiedModelSwitch
	}
	// Attribution is established separately from the saved model. Even if
	// there is no pending edge, a real B->C arriving while saved=A makes a
	// later-arriving A->B pair ambiguous: never rewind the session to B.
	write, ok := h.order.advance(e, cur.MagpieModel, modelEpoch(cur, pane))
	if !ok {
		return errUnverifiedModelSwitch
	}
	if !write {
		return nil
	}
	// Invalidate until the full post commits. A partial/error/late operation
	// can never be promoted on a retry by itself.
	h.order.uncertain = true
	catalog, err := strictClaudeCatalog(ctx, cur, h.gatewayKey)
	_, nowAllowed := claudeMenuRoutes(catalog.models)
	if err != nil || !nowAllowed[e.To] || !nowAllowed[e.From] || h.bindings[e.To] != catalog.bindings[e.To] || h.bindings[e.From] != catalog.bindings[e.From] || h.tokens[e.To] != catalog.tokens[e.To] || h.tokens[e.From] != catalog.tokens[e.From] || !claudeHookSocketOwned(pid, remote, h.port) {
		return errUnverifiedModelSwitch
	}
	live, err = withClaudeRouteSet(ctx, h.root, syscall.LOCK_EX, func(set string) error {
		if set != h.set || ctx.Err() != nil || int(h.pid.Load()) != pid || socketIdentity(cur.HerdrSocket) != cur.HerdrSocketIdentity {
			return errUnverifiedModelSwitch
		}
		return writeWorkspaceStateContext(ctx, h.root, func(tx *sql.Tx) error {
			return editLiveSessionInTx(tx, set, cur.ID, func(s *session) error {
				if s.MagpieModel != e.From || !h.matches(*s, pane, e, pid) || s.HerdrSocket != cur.HerdrSocket || s.HerdrSocketIdentity != cur.HerdrSocketIdentity || s.HerdrPane != cur.HerdrPane {
					return errUnverifiedModelSwitch
				}
				owners, er := liveConversationClaimants(tx, set, *s, pane.Reference, nil)
				var competing bool
				if er == nil {
					er = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM live_sessions WHERE session_set=? AND id<>? AND
					coalesce(json_extract(record,'$.archived'),0)=0 AND json_extract(record,'$.process_group')=?
					AND json_extract(record,'$.herdr_socket_identity')=? AND json_extract(record,'$.herdr_pane')=?)`,
						set, s.ID, pid, s.HerdrSocketIdentity, s.HerdrPane).Scan(&competing)
				}
				if er != nil || competing || activeDuplicateConversation(owners, *s, *pane.Reference) || h.order.epoch != modelEpoch(*s, pane) ||
					!h.finalObservation(ctx, *s, e, pid, remote) {
					return errUnverifiedModelSwitch
				}
				return trackSessionMetadataChange((resolvedSessionOptions{claudeModel: e.To, claudeStrictBinding: h.bindings[e.To]}).apply)(s)
			})
		})
	})
	if !live || err != nil {
		return errUnverifiedModelSwitch
	}
	h.order.uncertain = false
	return nil
}

// This is deliberately sampled evidence, not continuous tracking or an upstream
// commit protocol. Refresh it after the SQLite writer is ours. Only bounded,
// local Herdr queries are made with the writer held; no gateway/network catalog.
func (h *claudeModelHook) finalObservation(ctx context.Context, s session, e claudeModelEvent, pid int, remote string) bool {
	if ctx.Err() != nil || int(h.pid.Load()) != pid || socketIdentity(s.HerdrSocket) != s.HerdrSocketIdentity {
		return false
	}
	local, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()
	p, err := readPaneReadySnapshot(local, s.HerdrSocket, s.HerdrPane)
	return err == nil && h.matches(s, p, e, pid) && modelEpoch(s, p) == h.order.epoch &&
		verifiedForegroundRun(local, s.HerdrSocket, s.HerdrSocketIdentity, p.herdrAgent, []sessionView{{session: s}}) == 0 &&
		claudeHookSocketOwned(pid, remote, h.port) && int(h.pid.Load()) == pid && local.Err() == nil
}
