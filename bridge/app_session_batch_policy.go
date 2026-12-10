package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"sync"
)

// sessionBatchReview is an owned snapshot of the exact visible, marked records.
// Serializing the targets also detaches nested client evidence and runtime
// references from live polling and from UI paths that render Rows.
type sessionBatchReview struct {
	targets []json.RawMessage
	hidden  int
}

func (r sessionBatchReview) HiddenCount() int { return r.hidden }
func (r sessionBatchReview) Rows() []sessionView {
	rows := make([]sessionView, len(r.targets))
	for i, target := range r.targets {
		if err := json.Unmarshal(target, &rows[i]); err != nil {
			return nil
		}
	}
	return rows
}

// sessionBatchIdentityBlock is the lifecycle-independent part of the policy:
// a verified running record may be organized, but may not be removed.
// Persisted Recovery=ready is not proof, especially for retired receipts.
func sessionBatchIdentityBlock(v sessionView) string {
	switch {
	case v.External:
		return "External session is read-only"
	case !validID(v.ID):
		return "Record identity is not verified"
	case v.DiscoveryWarning != "":
		return "Workspace discovery unavailable"
	case v.IdentityWarning != "" || v.Reason != "" || v.Health == "needs_review" ||
		v.Recovery == "needs_review" || retiredCodexIdentity(v.session) ||
		recoveryConflict(v.session) || agyStatusConversationMismatch(v) != "":
		return "Session identity is unverified"
	}
	if v.Started || v.Conversation != nil || v.CodexSessionID != "" {
		if v.Conversation == nil || (v.Started && v.Recovery != "ready") {
			return "Session identity is unverified"
		}
		ref := v.Conversation.Reference
		if !completeRecoveryReference(v.CLI, ref) || !validClientReference(v.CLI, ref) ||
			(v.CLI == "codex" && (ref.Kind != "id" || !validCodexID(ref.Value))) ||
			queryReferenceCheck(v.session) != nil {
			return "Session identity is unverified"
		}
	}
	return ""
}

func sessionBatchRemoveBlock(v sessionView) string {
	if why := sessionBatchIdentityBlock(v); why != "" {
		return why
	}
	if v.Running || v.StopRequested || v.Runtime.Presence == "observed" ||
		v.Runtime.LaunchPending || v.Runtime.InteractiveReady ||
		processGroupActive(v.ProcessGroup) || sessionLaunchPending(v.session) {
		return "Active, launching, or stopping; protected"
	}
	switch v.Runtime.Presence {
	case "not_started":
		if v.Started || v.RunToken != "" {
			return "Exit is not verified"
		}
	case "historical_exit", "confirmed_exit":
	default:
		return "Exit is not verified"
	}
	return ""
}

func newSessionBatchReview(visible []sessionView, marked map[string]bool) (sessionBatchReview, error) {
	var plan sessionBatchReview
	total := 0
	for _, checked := range marked {
		if checked {
			total++
		}
	}
	seen := make(map[string]bool, total)
	for _, v := range visible {
		if !marked[v.ID] {
			continue
		}
		if seen[v.ID] {
			return sessionBatchReview{}, errors.New("duplicate record identity; refresh and review again")
		}
		seen[v.ID] = true
		if why := sessionBatchRemoveBlock(v); why != "" {
			return sessionBatchReview{}, fmt.Errorf("%s: %s", v.ID, why)
		}
		data, err := json.Marshal(v)
		if err != nil {
			return sessionBatchReview{}, fmt.Errorf("%s: cannot freeze record: %w", v.ID, err)
		}
		plan.targets = append(plan.targets, data)
	}
	plan.hidden = total - len(plan.targets)
	if len(plan.targets) == 0 {
		return plan, errors.New("no visible marked records; adjust filters or mark a visible record")
	}
	return plan, nil
}

type sessionBatchResult struct {
	Removed  []string
	Warnings []string
	FailedID string // first target that could not be removed
	Err      error
}

// A gate can recheck the layout's current filter/label metadata under its own
// lock and call remove once, synchronously. The order is sidecar then Harbor
// session lease. The return values are advisory about side effects, never
// authoritative about whether Harbor already committed a removal.
type sessionBatchGate func(row sessionView, remove func() error) (warning string, err error)

func executeSessionBatchRemove(svc applicationService, review sessionBatchReview, gates ...sessionBatchGate) sessionBatchResult {
	var result sessionBatchResult
	if svc == nil || len(gates) > 1 {
		result.Err = errors.New("invalid batch executor")
		return result
	}
	rows := review.Rows()
	if len(rows) == 0 {
		result.Err = errors.New("no confirmed review")
		return result
	}
	// Preflight every approved target before writing anything. A later native
	// race still can halt midway; the receipt then reports exactly the prefix
	// already committed. Never replace a changed row or silently skip it.
	seen := make(map[string]bool, len(rows))
	for _, want := range rows {
		if seen[want.ID] {
			result.FailedID, result.Err = want.ID, errors.New("duplicate review target")
			return result
		}
		seen[want.ID] = true
		if _, err := freshSessionBatchTarget(svc, want); err != nil {
			result.FailedID, result.Err = want.ID, err
			return result
		}
	}
	for i, want := range rows {
		proceed := func() error { return removeSessionBatchTarget(svc, want) }
		if len(gates) == 0 || gates[0] == nil {
			if err := proceed(); err != nil {
				result.FailedID, result.Err = want.ID, err
				return result
			}
			result.Removed = append(result.Removed, want.ID)
			continue
		}
		// Do not give the controller a mutable alias into the authorization.
		var gateRow sessionView
		if err := json.Unmarshal(review.targets[i], &gateRow); err != nil {
			result.FailedID, result.Err = want.ID, err
			return result
		}
		removed, warning, err := runSessionBatchGate(gates[0], gateRow, proceed)
		if warning != "" {
			result.Warnings = append(result.Warnings, fmt.Sprintf("%s: %s", want.ID, warning))
		}
		if !removed {
			result.FailedID, result.Err = want.ID, err
			return result
		}
		result.Removed = append(result.Removed, want.ID)
		if err != nil {
			result.Warnings = append(result.Warnings, fmt.Sprintf("%s: removal committed; metadata follow-up failed: %v", want.ID, err))
		}
	}
	return result
}

func runSessionBatchGate(gate sessionBatchGate, row sessionView, proceed func() error) (bool, string, error) {
	var mu sync.Mutex
	var called, closed bool
	var removeErr error
	warning, gateErr := gate(row, func() error {
		mu.Lock()
		defer mu.Unlock()
		if called || closed {
			return errors.New("reviewed removal can be invoked only once during its gate")
		}
		called = true
		removeErr = proceed()
		return removeErr
	})
	mu.Lock()
	defer mu.Unlock()
	closed = true
	if !called {
		if gateErr == nil {
			gateErr = errors.New("metadata gate did not authorize removal")
		}
		return false, warning, gateErr
	}
	if removeErr != nil {
		return false, warning, removeErr
	}
	return true, warning, gateErr
}

func sameSessionBatchRecord(want, got session) bool {
	// Standard single-session approval ignores automatic title churn.
	// A batch enumerates those printed titles; a title edit invalidates it.
	return want.Name == got.Name && want.NameRevision == got.NameRevision &&
		want.AutoNamePending == got.AutoNamePending && sameSession(want, got)
}

func freshSessionBatchTarget(svc applicationService, want sessionView) (sessionView, error) {
	if why := sessionBatchRemoveBlock(want); why != "" {
		return sessionView{}, errors.New(why)
	}
	got, err := svc.Get(want.ID)
	if err != nil {
		return sessionView{}, err
	}
	if why := sessionBatchRemoveBlock(got); why != "" {
		return sessionView{}, errors.New(why)
	}
	if !sameSessionBatchRecord(want.session, got.session) {
		return sessionView{}, errors.New("record or title changed; review again")
	}
	if !sameRuntimeTargetForView(got, want.Runtime, got.Runtime) ||
		want.Runtime.Source != got.Runtime.Source || want.Runtime.Activity != got.Runtime.Activity {
		return sessionView{}, errors.New("lifecycle observation changed; review again")
	}
	return got, nil
}

func removeSessionBatchTarget(svc applicationService, want sessionView) error {
	if hasHarborBackend(svc) {
		// Native Harbor launch/stop/record removal use this same lease.
		// Keep runtime inspection and the deletion in its ownership interval;
		// verify the title again against the actual SQLite mutation.
		lock, err := lockSession(want.ID)
		if err != nil {
			return err
		}
		defer lock.Close()
		got, err := freshSessionBatchTarget(svc, want)
		if err != nil {
			return err
		}
		return removeSessionLockedVerifying(got.session, sameSessionBatchRecord)
	}
	// Application service adapters (including fixtures) retain ownership of
	// their store effects. Do not bypass Remove by opening local state.
	got, err := freshSessionBatchTarget(svc, want)
	if err != nil {
		return err
	}
	return svc.Remove(sessionApproval{Session: got.session, Observation: &got.Runtime, Confirmed: true})
}
