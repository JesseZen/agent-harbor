package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

type magpieStatusRoute struct {
	ID         int64        `json:"id"`
	Time       time.Time    `json:"time"`
	Kind       string       `json:"kind,omitempty"`
	Asked      string       `json:"asked,omitempty"`
	Group      string       `json:"group,omitempty"`
	Model      string       `json:"model,omitempty"`
	Served     string       `json:"served,omitempty"`
	Done       bool         `json:"done,omitempty"`
	Status     int          `json:"status,omitempty"`
	Error      string       `json:"error,omitempty"`
	Tries      []routeAttempt `json:"tries,omitempty"`
}

type magpieQuotaSpan struct {
	Label       string  `json:"label"`
	UsedPercent float64 `json:"usedPercent"`
	Minutes     int     `json:"windowMinutes,omitempty"`
}

type magpieQuotaCard struct {
	Provider      string            `json:"provider"`
	Name          string            `json:"name"`
	Kind          string            `json:"kind"`
	Plan          string            `json:"plan,omitempty"`
	User          string            `json:"user,omitempty"`
	Alias         string            `json:"alias,omitempty"`
	Seat          string            `json:"seat,omitempty"`
	Balance       string            `json:"balance,omitempty"`
	SharedBalance string            `json:"sharedBalance,omitempty"`
	Error         string            `json:"error,omitempty"`
	ReadError     string            `json:"readError,omitempty"`
	Windows       []magpieQuotaSpan `json:"windows,omitempty"`
	LastServedAt  *time.Time        `json:"lastServedAt,omitempty"`
	Last          bool              `json:"last,omitempty"`
}

type magpieUsageRequestRow struct {
	RouteID         int64  `json:"route_id,omitempty"`
	Session         string `json:"session,omitempty"`
	NativeSession   string `json:"native_session,omitempty"`
	Provider        string `json:"provider,omitempty"`
	ProviderKeyID   string `json:"providerKeyId,omitempty"`
	ProviderKeyName string `json:"providerKeyName,omitempty"`
	ProviderAccount string `json:"providerAccount,omitempty"`
	Model           string `json:"model,omitempty"`
	Requested       string `json:"req,omitempty"`
	Status          int    `json:"status,omitempty"`
}

type magpieBillingView struct {
	Waiting        bool
	ProviderLabel  string
	BalanceText    string
	Quota5h        *float64
	Quota7d        *float64
	QuotaUpdatedAt *time.Time
	ConfirmedID    int64
}

type magpieThreadRouteState struct {
	selectedModel   string
	switched        bool
	switchAt        time.Time
	minRouteID      int64
	preSwitchID     int64
	lastMainID      int64
	lastMainTime    time.Time
	confirmed       *magpieStatusRoute
	confirmedWallet *magpieQuotaCard
}

// codexMagpieTracker queries the session's bound Magpie gateway asynchronously
// (and within tight per-call budgets) while enforcing thread, selection,
// switch, restart, auxiliary-traffic, and multi-key wallet boundaries.
type codexMagpieTracker struct {
	base   string
	client *http.Client
	now    func() time.Time

	mu           sync.Mutex
	threads      map[string]*magpieThreadRouteState
	quotas       []magpieQuotaCard
	quotasAt     time.Time
	quotasOK     bool
	requests     []magpieUsageRequestRow
	requestsAt   time.Time
	fetching     bool
	lastFetchErr time.Time
}

func newCodexMagpieTracker(rawBase string) *codexMagpieTracker {
	base, err := parseGatewayAddress(rawBase)
	if err != nil {
		return nil
	}
	return &codexMagpieTracker{
		base: base,
		client: &http.Client{
			Timeout:       300 * time.Millisecond,
			Transport:     &http.Transport{Proxy: nil},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		now:     time.Now,
		threads: map[string]*magpieThreadRouteState{},
	}
}

func (m *codexMagpieTracker) OnSelection(threadID, selectedModel string) {
	if m == nil || threadID == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	st, ok := m.threads[threadID]
	if !ok {
		m.threads[threadID] = &magpieThreadRouteState{selectedModel: selectedModel}
		return
	}
	if st.selectedModel != selectedModel {
		st.selectedModel = selectedModel
		st.switched = true
		st.switchAt = m.now()
		st.minRouteID = st.lastMainID
		st.preSwitchID = st.lastMainID
		st.confirmed = nil
		st.confirmedWallet = nil
	}
}

// Poll refreshes route/quotas/ledger for the displayed thread within a strict
// budget so resources/read never approaches Codex's 1-second timeout.
func (m *codexMagpieTracker) Poll(ctx context.Context, threadID, selectedModel string) magpieBillingView {
	if m == nil || threadID == "" || selectedModel == "" {
		return magpieBillingView{Waiting: true}
	}
	m.OnSelection(threadID, selectedModel)

	// Fast bounded sync read (<=150ms); if slower, background goroutine finishes
	// and updates the cache for the next 1s tick without risking Codex's 1s timeout.
	pollCtx, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
	defer cancel()

	done := make(chan struct{}, 1)
	go func() {
		m.refresh(threadID, selectedModel)
		done <- struct{}{}
	}()
	select {
	case <-done:
	case <-pollCtx.Done():
	}

	return m.Snapshot(threadID, selectedModel)
}

func (m *codexMagpieTracker) refresh(threadID, selectedModel string) {
	m.mu.Lock()
	if m.fetching {
		m.mu.Unlock()
		return
	}
	m.fetching = true
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.fetching = false
		m.mu.Unlock()
	}()

	route, routeOK := m.fetchRoute(threadID)

	prevConfirmedID := int64(0)
	m.mu.Lock()
	if st := m.threads[threadID]; st != nil && st.confirmed != nil {
		prevConfirmedID = st.confirmed.ID
	}
	m.mu.Unlock()

	if routeOK && route != nil {
		m.IngestRoute(threadID, *route)
	}

	m.mu.Lock()
	newConfirmedID := int64(0)
	if st := m.threads[threadID]; st != nil && st.confirmed != nil {
		newConfirmedID = st.confirmed.ID
	}
	routeChanged := newConfirmedID != 0 && newConfirmedID != prevConfirmedID
	needQuotas := !m.quotasOK || routeChanged || m.now().Sub(m.quotasAt) >= 4*time.Second
	m.mu.Unlock()
	if needQuotas {
		if qs, ok := m.fetchQuotas(); ok {
			m.mu.Lock()
			m.quotas = qs
			m.quotasAt = m.now()
			m.quotasOK = true
			m.mu.Unlock()
		}
	}

	// Only consult /v1/magpie/usage/requests when the confirmed provider has
	// multiple distinct wallets that need route_id -> key/account disambiguation.
	m.mu.Lock()
	st := m.threads[threadID]
	var needLedger bool
	var confirmedRouteID int64
	if st != nil && st.confirmed != nil && st.selectedModel == selectedModel {
		prov, _ := magpieRouteProvider(st.confirmed.Model)
		if prov != "" && countDistinctWallets(m.quotas, prov) > 1 {
			confirmedRouteID = st.confirmed.ID
			needLedger = !m.hasLedgerRowLocked(confirmedRouteID, threadID, prov) && (m.requestsAt.IsZero() || m.now().Sub(m.requestsAt) >= 500*time.Millisecond)
		}
	}
	m.mu.Unlock()

	if needLedger && confirmedRouteID > 0 {
		if rows, ok := m.fetchRequests(); ok {
			m.mu.Lock()
			m.requests = rows
			m.requestsAt = m.now()
			m.mu.Unlock()
		}
	}
}

func (m *codexMagpieTracker) hasLedgerRowLocked(routeID int64, threadID, provider string) bool {
	for _, row := range m.requests {
		if row.RouteID == routeID && ledgerRowMatchesThread(row, threadID) && strings.EqualFold(row.Provider, provider) {
			return true
		}
	}
	return false
}

// IngestRoute applies a fetched route observation while guarding against
// auxiliary calls, stale pre-switch routes, A->B->A reuse, and gateway restarts.
func (m *codexMagpieTracker) IngestRoute(threadID string, route magpieStatusRoute) {
	if m == nil || threadID == "" {
		return
	}
	// Auxiliary calls (title, compact, subagent, etc.) must never overwrite main billing.
	if route.Kind != "" && !strings.EqualFold(route.Kind, "main") {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	st, ok := m.threads[threadID]
	if !ok {
		st = &magpieThreadRouteState{}
		m.threads[threadID] = st
	}
	restarted := false
	if st.lastMainID > 0 && route.ID > 0 && route.ID < st.lastMainID {
		if !route.Time.IsZero() && (st.lastMainTime.IsZero() || route.Time.After(st.lastMainTime)) {
			// Magpie restarted and reset its monotonic route counter.
			restarted = true
			st.minRouteID = 0
		} else {
			// Stale out-of-order response from an earlier route ID.
			return
		}
	}
	if route.ID > st.lastMainID || restarted {
		st.lastMainID = route.ID
		if !route.Time.IsZero() {
			st.lastMainTime = route.Time
		}
	}
	if !magpieRouteMatchesSelection(route, st.selectedModel) {
		return
	}
	if st.switched {
		newerByID := route.ID > st.minRouteID && route.ID != st.preSwitchID
		newerAfterRestart := restarted && !route.Time.IsZero() && !st.switchAt.IsZero() && !route.Time.Before(st.switchAt)
		if !newerByID && !newerAfterRestart {
			return
		}
	}
	// Accept route (or updated fallback member for an in-flight/retried route).
	cp := route
	st.confirmed = &cp
}

func (m *codexMagpieTracker) SetQuotas(cards []magpieQuotaCard) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.quotas = append([]magpieQuotaCard(nil), cards...)
	m.quotasAt = m.now()
	m.quotasOK = true
}

func (m *codexMagpieTracker) SetRequests(rows []magpieUsageRequestRow) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.requests = append([]magpieUsageRequestRow(nil), rows...)
	m.requestsAt = m.now()
}

func (m *codexMagpieTracker) Snapshot(threadID, selectedModel string) magpieBillingView {
	if m == nil || threadID == "" || selectedModel == "" {
		return magpieBillingView{Waiting: true}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.threads[threadID]
	if st == nil || st.selectedModel != selectedModel || st.confirmed == nil {
		return magpieBillingView{Waiting: true}
	}
	providerID, _ := magpieRouteProvider(st.confirmed.Model)
	if providerID == "" {
		return magpieBillingView{Waiting: true}
	}
	view := resolveMagpieBillingView(providerID, st.confirmed.ID, threadID, m.quotas, m.requests)
	if (view.Quota5h != nil || view.Quota7d != nil) && !m.quotasAt.IsZero() {
		ts := m.quotasAt.UTC()
		view.QuotaUpdatedAt = &ts
	}
	return view
}

func magpieRouteProvider(model string) (string, string) {
	p, rest, ok := strings.Cut(strings.TrimSpace(model), "/")
	if !ok || strings.TrimSpace(p) == "" {
		return "", strings.TrimSpace(model)
	}
	return strings.TrimSpace(p), strings.TrimSpace(rest)
}

func magpieRouteMatchesSelection(route magpieStatusRoute, selectedModel string) bool {
	sel := strings.TrimSpace(selectedModel)
	if sel == "" {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(route.Asked), sel) {
		return true
	}
	if route.Group != "" {
		if strings.EqualFold(route.Group, sel) || strings.EqualFold("group/"+route.Group, sel) {
			return true
		}
	}
	if strings.EqualFold(strings.TrimSpace(route.Model), sel) {
		return true
	}
	return false
}

func resolveMagpieBillingView(providerID string, routeID int64, threadID string, quotas []magpieQuotaCard, requests []magpieUsageRequestRow) magpieBillingView {
	providerLabel := formatMagpieProviderName(providerID, quotas)
	view := magpieBillingView{
		Waiting:       false,
		ProviderLabel: providerLabel,
		ConfirmedID:   routeID,
	}
	candidates := usableProviderQuotas(quotas, providerID)
	if len(candidates) == 0 {
		return view
	}
	distinct := deduplicateSharedWallets(candidates)
	var chosen *magpieQuotaCard
	if len(distinct) == 1 {
		chosen = &distinct[0]
	} else {
		// Multiple distinct wallets for this provider: require explicit ledger attribution.
		chosen = matchWalletFromLedger(routeID, threadID, providerID, distinct, requests)
	}
	if chosen == nil {
		return view
	}
	if strings.TrimSpace(chosen.Balance) != "" {
		view.BalanceText = strings.TrimSpace(chosen.Balance)
		return view
	}
	if len(chosen.Windows) > 0 {
		q5, q7 := extractMagpieQuotaWindows(chosen.Windows)
		view.Quota5h = q5
		view.Quota7d = q7
	}
	return view
}

func usableProviderQuotas(quotas []magpieQuotaCard, providerID string) []magpieQuotaCard {
	var out []magpieQuotaCard
	for _, q := range quotas {
		if !strings.EqualFold(strings.TrimSpace(q.Provider), providerID) {
			continue
		}
		if strings.TrimSpace(q.Error) != "" && strings.TrimSpace(q.Balance) == "" && len(q.Windows) == 0 {
			continue
		}
		if strings.TrimSpace(q.Balance) == "" && len(q.Windows) == 0 {
			continue
		}
		out = append(out, q)
	}
	return out
}

func walletCanonicalKey(q magpieQuotaCard) string {
	if s := strings.TrimSpace(q.SharedBalance); s != "" {
		return "shared:" + strings.ToLower(s)
	}
	if n := strings.TrimSpace(q.Name); n != "" {
		return "name:" + strings.ToLower(n)
	}
	if a := strings.TrimSpace(q.Alias); a != "" {
		return "alias:" + strings.ToLower(a)
	}
	if u := strings.TrimSpace(q.User); u != "" {
		return "user:" + strings.ToLower(u)
	}
	return "card:" + strings.ToLower(strings.TrimSpace(q.Balance))
}

func deduplicateSharedWallets(cards []magpieQuotaCard) []magpieQuotaCard {
	seen := map[string]bool{}
	var out []magpieQuotaCard
	// Also map a card whose SharedBalance points to another card's Name onto the same wallet.
	byName := map[string]magpieQuotaCard{}
	for _, c := range cards {
		if n := strings.ToLower(strings.TrimSpace(c.Name)); n != "" {
			byName[n] = c
		}
	}
	for _, c := range cards {
		key := walletCanonicalKey(c)
		if s := strings.ToLower(strings.TrimSpace(c.SharedBalance)); s != "" {
			if _, exists := byName[s]; exists {
				key = "name:" + s
			}
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, c)
	}
	return out
}

func countDistinctWallets(quotas []magpieQuotaCard, providerID string) int {
	return len(deduplicateSharedWallets(usableProviderQuotas(quotas, providerID)))
}

func ledgerRowMatchesThread(row magpieUsageRequestRow, threadID string) bool {
	if threadID == "" {
		return true
	}
	return row.Session == threadID || row.NativeSession == threadID
}

func matchWalletFromLedger(routeID int64, threadID, providerID string, wallets []magpieQuotaCard, requests []magpieUsageRequestRow) *magpieQuotaCard {
	if routeID <= 0 {
		return nil
	}
	var matchedRow *magpieUsageRequestRow
	for i := range requests {
		row := &requests[i]
		if row.RouteID != routeID || !ledgerRowMatchesThread(*row, threadID) || !strings.EqualFold(row.Provider, providerID) {
			continue
		}
		matchedRow = row
		break
	}
	if matchedRow == nil {
		return nil
	}
	identities := []string{}
	for _, id := range []string{matchedRow.ProviderKeyName, matchedRow.ProviderAccount, matchedRow.ProviderKeyID} {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			identities = append(identities, trimmed)
		}
	}
	if len(identities) == 0 {
		return nil
	}
	var hits []magpieQuotaCard
	for _, w := range wallets {
		matched := false
		for _, id := range identities {
			for _, field := range []string{w.Name, w.Alias, w.Seat, w.User, w.SharedBalance} {
				if field != "" && strings.EqualFold(strings.TrimSpace(field), id) {
					matched = true
					break
				}
			}
			if matched {
				break
			}
		}
		if matched {
			hits = append(hits, w)
		}
	}
	if len(hits) == 1 {
		return &hits[0]
	}
	return nil
}

func formatMagpieProviderName(providerID string, quotas []magpieQuotaCard) string {
	for _, q := range quotas {
		if strings.EqualFold(strings.TrimSpace(q.Provider), providerID) && strings.TrimSpace(q.Provider) != "" {
			// Preserve Magpie's casing unless it is strictly lowercase known display casing.
			if q.Provider != strings.ToLower(q.Provider) {
				return q.Provider
			}
		}
	}
	return providerID
}

func extractMagpieQuotaWindows(windows []magpieQuotaSpan) (q5, q7 *float64) {
	for _, w := range windows {
		rem := clampQuotaRemaining(100.0 - w.UsedPercent)
		label := strings.ToLower(strings.TrimSpace(w.Label))
		switch {
		case w.Minutes == 300 || label == "5h" || strings.Contains(label, "5h") || strings.Contains(label, "5 hour"):
			v := rem
			q5 = &v
		case w.Minutes == 10080 || label == "7d" || strings.Contains(label, "7d") || strings.Contains(label, "week"):
			v := rem
			q7 = &v
		}
	}
	return q5, q7
}

func (m *codexMagpieTracker) fetchRoute(threadID string) (*magpieStatusRoute, bool) {
	u := m.base + "/v1/magpie/route?session=" + url.QueryEscape(threadID)
	var resp struct {
		Session string             `json:"session"`
		Route   *magpieStatusRoute `json:"route"`
	}
	if !m.getJSON(u, 64<<10, &resp) {
		return nil, false
	}
	if resp.Session != "" && resp.Session != threadID {
		return nil, false
	}
	return resp.Route, true
}

func (m *codexMagpieTracker) fetchQuotas() ([]magpieQuotaCard, bool) {
	u := m.base + "/v1/magpie/quotas?kept=1"
	var resp struct {
		Data []magpieQuotaCard `json:"data"`
	}
	if !m.getJSON(u, 512<<10, &resp) {
		return nil, false
	}
	return resp.Data, true
}

func (m *codexMagpieTracker) fetchRequests() ([]magpieUsageRequestRow, bool) {
	u := m.base + "/v1/magpie/usage/requests?period=today&limit=50"
	var resp struct {
		Rows []magpieUsageRequestRow `json:"rows"`
	}
	if !m.getJSON(u, 512<<10, &resp) {
		return nil, false
	}
	return resp.Rows, true
}

func (m *codexMagpieTracker) getJSON(endpoint string, maxBytes int64, dst any) bool {
	resp, err := m.client.Get(endpoint)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	return json.NewDecoder(io.LimitReader(resp.Body, maxBytes)).Decode(dst) == nil
}
