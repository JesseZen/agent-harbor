package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	sidebarObserverSource       = "agent-harbor:sidebar"
	sidebarObserverActivePoll   = 2500 * time.Millisecond
	sidebarObserverIdlePoll     = 8 * time.Second
	sidebarObserverTTL          = 15 * time.Second
	sidebarObserverRefreshAfter = 7500 * time.Millisecond
	sidebarObserverMaxFailures  = 3

	sidebarCodexContextWarnPct = 75
	sidebarCodexContextCritPct = 90
	sidebarCodexQuotaWarnRem   = 20.0
	sidebarCodexQuotaCritRem   = 5.0
)

var (
	sidebarTokenKeys = []string{"bg", "ctx_warn", "ctx_crit", "quota_warn", "quota_crit"}

	agyDividerRe      = regexp.MustCompile(`^\s*[─━═-]{8,}\s*$`)
	agyPromptLineRe   = regexp.MustCompile(`^\s*[>❯›](?:\s|$)`)
	agySubagentRowRe  = regexp.MustCompile(`^\s*[●○•◉◎◌]\s+Agent\([^)]+\)`)
	agyScheduleRowRe  = regexp.MustCompile(`^\s*[●○•◉◎◌]\s+Schedule\([^)]*\)`)
	agyBGProcessRowRe = regexp.MustCompile(`^\s*[●○•◉◎◌]\s+\S.*(?:\s·\s+\d+(?:h(?:\d+m)?|m(?:\d+s)?|s)\b|(?i)\b(?:running|waiting|background)\b)`)
	agyWaitingTextRe  = regexp.MustCompile(`(?i)\bwaiting\s+(?:for|on)\s+(?:a\s+)?(?:background\s+)?(?:process(?:es)?|tasks?|sub-?agents?|commands?)\b`)

	agyFooterSubagentsRe     = regexp.MustCompile(`(?i)(?:^|[\s·•|])([1-9][0-9]*)\s+sub-?agents?(?:\(s\))?\b|(?:^|[·•|]\s*)([1-9][0-9]*)\s+agents?(?:\(s\))?\b`)
	agyFooterAggregateTaskRe = regexp.MustCompile(`(?i)(?:^|[\s·•|])([1-9][0-9]*)\s+tasks?(?:\(s\))?\b`)
	agyFooterExplicitTaskRe  = regexp.MustCompile(`(?i)(?:^|[\s·•|])([1-9][0-9]*)\s+(?:background\s+tasks?|background\s+process(?:es)?|process(?:es)?|schedules?|timers?)(?:\(s\)|\(es\))?\b`)
)

type sidebarTokenState struct {
	values map[string]string
	sentAt time.Time
}

type sidebarObserver struct {
	root     string
	socket   string
	identity string
	now      func() time.Time
	seq      uint64
	last     map[string]sidebarTokenState

	// Testable RPC / data hooks.
	listAgents    func(ctx context.Context) ([]herdrAgent, error)
	readDetection func(ctx context.Context, paneID string) (string, error)
	reportMeta    func(ctx context.Context, paneID string, patch map[string]any, ttlMS int64, seq uint64) error
	loadSessions  func() []session
	readCodexSnap func(root, ws, sid, run string) (*codexStatusSnapshot, error)
}

func newSidebarObserver(root, socket, identity string) *sidebarObserver {
	obs := &sidebarObserver{
		root:          root,
		socket:        socket,
		identity:      identity,
		now:           time.Now,
		last:          map[string]sidebarTokenState{},
		readCodexSnap: readCodexStatusSnapshot,
	}
	obs.listAgents = func(ctx context.Context) ([]herdrAgent, error) {
		var result struct {
			Agents *[]herdrAgent `json:"agents"`
		}
		if err := agentRPCContext(ctx, obs.socket, "agent.list", map[string]any{}, &result); err != nil {
			return nil, err
		}
		if result.Agents == nil {
			return nil, errors.New("herdr returned nil agent list")
		}
		return *result.Agents, nil
	}
	obs.readDetection = func(ctx context.Context, paneID string) (string, error) {
		var resp struct {
			Read struct {
				Text string `json:"text"`
			} `json:"read"`
		}
		err := agentRPCContext(ctx, obs.socket, "pane.read", map[string]any{
			"pane_id": paneID,
			"source":  "detection",
		}, &resp)
		if err != nil {
			return "", err
		}
		return resp.Read.Text, nil
	}
	obs.reportMeta = func(ctx context.Context, paneID string, patch map[string]any, ttlMS int64, seq uint64) error {
		params := map[string]any{
			"pane_id": paneID,
			"source":  sidebarObserverSource,
			"tokens":  patch,
			"seq":     seq,
		}
		if ttlMS > 0 {
			params["ttl_ms"] = ttlMS
		}
		var resp map[string]any
		return agentRPCContext(ctx, obs.socket, "pane.report_metadata", params, &resp)
	}
	obs.loadSessions = func() []session {
		return readSessionsReadOnly(obs.root)
	}
	return obs
}

func runSidebarObserverCommand(args []string) error {
	if len(args) != 0 {
		return errors.New("usage: _sidebar-observer")
	}
	root, err := bridgeHome()
	if err != nil {
		return err
	}
	socket, err := sidebarObserverSocket(root)
	if err != nil || socket == "" {
		return err
	}
	identity := socketIdentity(socket)
	if identity == "" {
		return nil
	}
	lock, acquired, err := acquireSidebarObserverLock(root, socket, identity)
	if err != nil {
		return err
	}
	if !acquired {
		return nil
	}
	defer func() {
		_ = syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
		_ = lock.Close()
	}()
	cleanupStaleSidebarObserverLocks(root, lock.Name())

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	obs := newSidebarObserver(root, socket, identity)
	failures := 0
	for {
		if ctx.Err() != nil {
			return nil
		}
		if socketIdentity(socket) != identity {
			return nil
		}
		hasTargets, err := obs.tick(ctx)
		if err != nil {
			failures++
			if failures >= sidebarObserverMaxFailures || socketIdentity(socket) != identity {
				return nil
			}
		} else {
			failures = 0
		}
		wait := sidebarObserverIdlePoll
		if hasTargets {
			wait = sidebarObserverActivePoll
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		}
	}
}

func sidebarObserverSocket(root string) (string, error) {
	if socket := strings.TrimSpace(os.Getenv("HERDR_SOCKET_PATH")); socket != "" {
		if managedSocket(root, socket) {
			return socket, nil
		}
		// Allow explicit plugin-provided socket paths when running inside Herdr.
		if os.Getenv("HERDR_ENV") == "1" && filepath.IsAbs(socket) {
			return socket, nil
		}
		return "", nil
	}
	return managedDiscoverySocket(root)
}

func sidebarObserverLockPath(root, socket, identity string) string {
	sum := sha256.Sum256([]byte(filepath.Clean(socket) + "\x00" + identity))
	return filepath.Join(filepath.Clean(root), "runtime", "sidebar-observer-"+hex.EncodeToString(sum[:6])+".lock")
}

func acquireSidebarObserverLock(root, socket, identity string) (*os.File, bool, error) {
	lockPath := sidebarObserverLockPath(root, socket, identity)
	if err := os.MkdirAll(filepath.Dir(lockPath), 0700); err != nil {
		return nil, false, err
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, false, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return f, true, nil
}

func cleanupStaleSidebarObserverLocks(root, keepPath string) {
	dir := filepath.Join(filepath.Clean(root), "runtime")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	keepClean := filepath.Clean(keepPath)
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasPrefix(name, "sidebar-observer-") || !strings.HasSuffix(name, ".lock") {
			continue
		}
		full := filepath.Join(dir, name)
		if filepath.Clean(full) == keepClean {
			continue
		}
		f, err := os.OpenFile(full, os.O_RDWR, 0600)
		if err != nil {
			continue
		}
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err == nil {
			_ = os.Remove(full)
			_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		}
		_ = f.Close()
	}
}

func sidebarObserverLockHeld(root, socket, identity string) bool {
	f, acquired, err := acquireSidebarObserverLock(root, socket, identity)
	if err != nil {
		return true
	}
	if !acquired {
		return true
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	_ = f.Close()
	return false
}

// ensureSidebarObserverRunning starts a detached _sidebar-observer for an
// already-running managed Herdr server if the Harbor plugin is enabled and no
// observer is already holding the lock for this server socket identity.
// Fresh Herdr boots launch it natively via [[startup]].
func ensureSidebarObserverRunning(root string, env []string, executable string) {
	if root == "" || executable == "" {
		return
	}
	server, err := ownedPopupServer(root, env)
	if err != nil || server.socket == "" || server.identity == "" {
		return
	}
	plugin, err := server.harborPlugin(workspacePopupFiles(root).manifest)
	if err != nil || !plugin.Enabled {
		return
	}
	if sidebarObserverLockHeld(root, server.socket, server.identity) {
		return
	}
	sock := server.socket
	herdrEnv := "1"
	childEnv := replaceEnvironment(env, map[string]*string{
		"HERDR_SOCKET_PATH": &sock,
		"HERDR_ENV":         &herdrEnv,
	})
	cmd := exec.Command(executable, "_sidebar-observer")
	cmd.Env = childEnv
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err == nil && cmd.Process != nil {
		_ = cmd.Process.Release()
	}
}

func readSessionsReadOnly(root string) []session {
	if root == "" {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(filepath.Clean(root), "sessions.json"))
	if err != nil || len(data) == 0 {
		return nil
	}
	var sessions []session
	if err := json.Unmarshal(data, &sessions); err != nil {
		return nil
	}
	return sessions
}

func (o *sidebarObserver) tick(ctx context.Context) (bool, error) {
	agents, err := o.listAgents(ctx)
	if err != nil {
		return false, err
	}
	now := o.now()
	livePanes := make(map[string]bool, len(agents))
	hasTargets := false
	hasCodex := false
	for _, a := range agents {
		if a.Pane == "" {
			continue
		}
		livePanes[a.Pane] = true
		switch a.Client {
		case agyClient:
			hasTargets = true
		case "codex":
			hasTargets = true
			hasCodex = true
		}
	}
	// Prune departed panes from local cache.
	for paneID := range o.last {
		if !livePanes[paneID] {
			delete(o.last, paneID)
		}
	}

	var sessions []session
	if hasCodex && o.loadSessions != nil {
		sessions = o.loadSessions()
	}

	for _, a := range agents {
		if a.Pane == "" {
			continue
		}
		desired := map[string]string{}
		switch a.Client {
		case agyClient:
			if a.Activity == "idle" || a.Activity == "done" {
				if text, readErr := o.readDetection(ctx, a.Pane); readErr == nil {
					if bg := parseAGYBackgroundActivity(text); bg != "" {
						desired["bg"] = bg
					}
				}
			}
		case "codex":
			if s, ok := matchObserverSession(sessions, o.socket, o.identity, a); ok {
				if snap, snapErr := o.readCodexSnap(o.root, sessionWorkspaceID(s), s.ID, s.RunToken); snapErr == nil && snap != nil {
					if snap.SessionID == s.ID && snap.RunToken == s.RunToken {
						for k, v := range evalCodexSidebarWarnings(snap) {
							desired[k] = v
						}
					}
				}
			}
		default:
			continue
		}
		o.syncPaneTokens(ctx, a.Pane, desired, now)
	}

	return hasTargets, nil
}

func (o *sidebarObserver) syncPaneTokens(ctx context.Context, paneID string, desired map[string]string, now time.Time) {
	prev, hadPrev := o.last[paneID]
	changed := !hadPrev && len(desired) > 0 || hadPrev && !equalTokenMaps(prev.values, desired)
	needsRefresh := len(desired) > 0 && hadPrev && now.Sub(prev.sentAt) >= sidebarObserverRefreshAfter
	if !changed && !needsRefresh {
		return
	}
	patch := make(map[string]any, len(sidebarTokenKeys))
	for _, key := range sidebarTokenKeys {
		val := desired[key]
		prevVal := prev.values[key]
		if val != "" {
			if changed || needsRefresh {
				patch[key] = val
			}
		} else if prevVal != "" {
			patch[key] = nil
		}
	}
	if len(patch) == 0 {
		if len(desired) == 0 {
			delete(o.last, paneID)
		}
		return
	}
	nextSeq := uint64(max(int64(1), now.UnixNano()))
	if nextSeq <= o.seq {
		o.seq++
	} else {
		o.seq = nextSeq
	}
	ttlMS := int64(0)
	if len(desired) > 0 {
		ttlMS = sidebarObserverTTL.Milliseconds()
	}
	if err := o.reportMeta(ctx, paneID, patch, ttlMS, o.seq); err != nil {
		return
	}
	if len(desired) == 0 {
		delete(o.last, paneID)
		return
	}
	copied := make(map[string]string, len(desired))
	for k, v := range desired {
		copied[k] = v
	}
	o.last[paneID] = sidebarTokenState{values: copied, sentAt: now}
}

func equalTokenMaps(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func matchObserverSession(sessions []session, socket, identity string, agent herdrAgent) (session, bool) {
	var matched session
	found := false
	for _, s := range sessions {
		if s.Archived || s.RunToken == "" || s.CLI != agent.Client {
			continue
		}
		if s.HerdrPane != agent.Pane || (s.HerdrTab != "" && agent.Tab != "" && s.HerdrTab != agent.Tab) {
			continue
		}
		if s.HerdrSocket != "" && socket != "" && s.HerdrSocket != socket {
			continue
		}
		if s.HerdrSocketIdentity != "" && identity != "" && s.HerdrSocketIdentity != identity {
			continue
		}
		if found {
			// Ambiguous match — do not guess.
			return session{}, false
		}
		matched = s
		found = true
	}
	return matched, found
}

// parseAGYBackgroundActivity inspects the bottom prompt/task/footer region of
// an idle or done Antigravity CLI detection buffer and returns a concise label
// when background subagents, tasks, or processes are still running.
func parseAGYBackgroundActivity(detectionText string) string {
	if strings.TrimSpace(detectionText) == "" {
		return ""
	}
	rawLines := strings.Split(strings.ReplaceAll(detectionText, "\r\n", "\n"), "\n")
	lines := make([]string, 0, len(rawLines))
	for _, line := range rawLines {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			lines = append(lines, trimmed)
		}
	}
	if len(lines) == 0 {
		return ""
	}

	// Find the last prompt box (`>` / `❯`) so transcript history above it is
	// never mistaken for live background rows.
	promptIdx := -1
	for i := len(lines) - 1; i >= 0; i-- {
		if agyPromptLineRe.MatchString(lines[i]) {
			promptIdx = i
			break
		}
	}

	var tail []string
	if promptIdx >= 0 && promptIdx+1 < len(lines) {
		tail = lines[promptIdx+1:]
	} else {
		// No visible prompt line (narrow capture): inspect only the bottom 6 lines.
		start := max(0, len(lines)-6)
		tail = lines[start:]
	}

	subagentRows := 0
	taskRows := 0
	footerSubagents := 0
	footerAggregateTasks := 0
	footerExplicitTasks := 0

	for idx, line := range tail {
		if agyDividerRe.MatchString(line) {
			continue
		}
		// Footer lines are typically the last 2 non-divider lines.
		isNearBottom := idx >= len(tail)-2
		if agySubagentRowRe.MatchString(line) {
			subagentRows++
			continue
		}
		if agyScheduleRowRe.MatchString(line) {
			taskRows++
			continue
		}
		if agyBGProcessRowRe.MatchString(line) || agyWaitingTextRe.MatchString(line) {
			taskRows++
			continue
		}
		if isNearBottom {
			if n := matchPositiveInt(agyFooterSubagentsRe, line); n > footerSubagents {
				footerSubagents = n
			}
			if n := matchPositiveInt(agyFooterExplicitTaskRe, line); n > footerExplicitTasks {
				footerExplicitTasks = n
			}
			if n := matchPositiveInt(agyFooterAggregateTaskRe, line); n > footerAggregateTasks {
				footerAggregateTasks = n
			}
		}
	}

	subagents := max(subagentRows, footerSubagents)
	tasks := max(taskRows, footerExplicitTasks)
	if footerAggregateTasks > 0 {
		if subagents > 0 && footerSubagents == 0 {
			// Native AGY footers report an aggregate "N task(s)" count that
			// includes active subagents. Subtract subagents to avoid double-counting.
			tasks = max(tasks, max(0, footerAggregateTasks-subagents))
		} else {
			tasks = max(tasks, footerAggregateTasks)
		}
	}

	return formatAGYBackgroundBadge(subagents, tasks)
}

func matchPositiveInt(re *regexp.Regexp, line string) int {
	m := re.FindStringSubmatch(line)
	for i := 1; i < len(m); i++ {
		if m[i] == "" {
			continue
		}
		if n, err := strconv.Atoi(m[i]); err == nil && n > 0 {
			return n
		}
	}
	return 0
}

func formatAGYBackgroundBadge(subagents, tasks int) string {
	switch {
	case subagents > 0 && tasks > 0:
		aWord := "agent"
		if subagents > 1 {
			aWord = "agents"
		}
		tWord := "task"
		if tasks > 1 {
			tWord = "tasks"
		}
		return fmt.Sprintf("⧗ %d %s · %d %s", subagents, aWord, tasks, tWord)
	case subagents == 1:
		return "⧗ 1 subagent"
	case subagents > 1:
		return fmt.Sprintf("⧗ %d subagents", subagents)
	case tasks == 1:
		return "⧗ 1 bg task"
	case tasks > 1:
		return fmt.Sprintf("⧗ %d bg tasks", tasks)
	default:
		return ""
	}
}

// evalCodexSidebarWarnings evaluates compact sidebar warning tokens from a
// Codex statusline snapshot. Normal values return empty so row 2 stays hidden.
func evalCodexSidebarWarnings(snap *codexStatusSnapshot) map[string]string {
	out := map[string]string{}
	if snap == nil {
		return out
	}
	if snap.Context != nil && snap.Context.UsedPercentage != nil {
		pct := *snap.Context.UsedPercentage
		if pct >= sidebarCodexContextCritPct {
			out["ctx_crit"] = fmt.Sprintf("ctx %d%%", pct)
		} else if pct >= sidebarCodexContextWarnPct {
			out["ctx_warn"] = fmt.Sprintf("ctx %d%%", pct)
		}
	}
	if snap.Billing.Kind == "official" || snap.Billing.Kind == "magpie_quota" {
		if key, text := formatCodexQuotaWarning(snap.Billing.Rem5h, snap.Billing.Rem7d); key != "" && text != "" {
			out[key] = text
		}
	}
	return out
}

func formatCodexQuotaWarning(rem5h, rem7d *float64) (tokenKey string, text string) {
	type window struct {
		label string
		rem   float64
	}
	var low []window
	worst := math.Inf(1)
	check := func(label string, ptr *float64) {
		if ptr == nil || math.IsNaN(*ptr) || math.IsInf(*ptr, 0) {
			return
		}
		rem := clampFloat(*ptr, 0, 100)
		if rem <= sidebarCodexQuotaWarnRem {
			low = append(low, window{label: label, rem: rem})
			if rem < worst {
				worst = rem
			}
		}
	}
	check("5h", rem5h)
	check("7d", rem7d)
	if len(low) == 0 {
		return "", ""
	}
	parts := make([]string, 0, len(low))
	for _, w := range low {
		parts = append(parts, fmt.Sprintf("%s %d%%", w.label, roundQuotaPercent(w.rem)))
	}
	if worst <= sidebarCodexQuotaCritRem {
		return "quota_crit", strings.Join(parts, " ")
	}
	return "quota_warn", strings.Join(parts, " ")
}
