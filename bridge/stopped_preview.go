package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	stoppedPreviewDirName      = "stopped-previews"
	stoppedPreviewVersion      = 1
	stoppedPreviewMaxBytes     = 65536
	stoppedPreviewMaxFileBytes = 256 * 1024
	stoppedPreviewBatchWorkers = 4
)

var (
	stoppedPreviewReadTimeout  = 2 * time.Second
	stoppedPreviewBatchTimeout = 3 * time.Second
	previewClock               = time.Now
)

type stoppedPreviewRecord struct {
	Version        int       `json:"version"`
	SessionID      string    `json:"session_id"`
	RunToken       string    `json:"run_token"`
	CapturedAt     time.Time `json:"captured_at"`
	SocketIdentity string    `json:"socket_identity"`
	Workspace      string    `json:"workspace_id,omitempty"`
	Tab            string    `json:"tab_id"`
	Pane           string    `json:"pane_id"`
	Terminal       string    `json:"terminal_id"`
	Client         string    `json:"cli"`
	ProfileID      string    `json:"profile_id,omitempty"`
	Text           string    `json:"text"`
	Truncated      bool      `json:"truncated,omitempty"`
}

type stoppedPreviewTarget struct {
	workbench      bool
	id             string
	run            string
	client         string
	mode           string
	socketIdentity string
	tab            string
	pane           string
	profileID      string
	profile        profileBinding
	conversation   herdrIdentity
	codexID        string // change witness only, never proof of a conversation or resume target
	endedTerminal  string
	endedRun       string
	processGroup   int
	presence       string
}

type stoppedPreviewReader interface {
	ReadStoppedPreview(context.Context, stoppedPreviewTarget) (previewSnapshot, bool, error)
}

func stoppedTargetForPreview(view sessionView) (stoppedPreviewTarget, bool) {
	if view.External {
		return stoppedPreviewTarget{}, false
	}
	if view.DiscoveryWarning != "" || view.Runtime.Presence == "stale" {
		return stoppedPreviewTarget{}, false
	}
	if view.Running || view.Runtime.Presence == "observed" {
		return stoppedPreviewTarget{}, false
	}
	switch view.Runtime.Presence {
	case "historical_exit", "confirmed_exit", "not_observed":
	default:
		return stoppedPreviewTarget{}, false
	}
	if !validID(view.ID) || view.RunToken == "" || view.CLI == "" || view.HerdrSocketIdentity == "" || view.HerdrTab == "" || view.HerdrPane == "" {
		return stoppedPreviewTarget{}, false
	}
	target := stoppedPreviewTarget{
		id:             view.ID,
		run:            view.RunToken,
		client:         view.CLI,
		mode:           view.Mode,
		socketIdentity: view.HerdrSocketIdentity,
		tab:            view.HerdrTab,
		pane:           view.HerdrPane,
		processGroup:   view.ProcessGroup,
		presence:       view.Runtime.Presence,
	}
	if view.Profile != nil {
		target.profileID = view.Profile.ProfileID
		target.profile = *view.Profile
	}
	if view.CLI == "codex" {
		target.codexID = view.CodexSessionID
	}
	if view.Conversation != nil {
		target.conversation = view.Conversation.Reference
	}
	if view.Ended != nil {
		target.endedTerminal = view.Ended.Terminal
		target.endedRun = view.Ended.RunToken
	}
	return target, true
}

func formatStoppedPreviewTime(capturedAt, now time.Time) string {
	local := capturedAt.Local()
	ref := now.Local()
	cy, cm, cd := local.Date()
	ny, nm, nd := ref.Date()
	if cy == ny && cm == nm && cd == nd {
		return local.Format("15:04")
	}
	if cy == ny {
		return local.Format("Jan 2 15:04")
	}
	return local.Format("2006-01-02 15:04")
}

func stoppedPreviewDir(root string, create bool) (string, error) {
	if err := ensureHome(root); err != nil {
		return "", err
	}
	dir := filepath.Join(root, stoppedPreviewDirName)
	if create {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return "", err
		}
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm() != 0700 {
		return "", errors.New("stopped preview directory must be a private directory")
	}
	return dir, nil
}

func stoppedPreviewPath(root, id string, create bool) (string, error) {
	if !validID(id) {
		return "", errors.New("invalid bridge session ID")
	}
	dir, err := stoppedPreviewDir(root, create)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, id+".json"), nil
}

func saveStoppedPreview(root string, target previewTarget, frame previewSnapshot, capturedAt time.Time) error {
	if target.external || !validID(target.id) || target.run == "" || target.client == "" || target.instance == "" || target.tab == "" || target.pane == "" || target.terminal == "" {
		return errors.New("incomplete stopped preview attribution")
	}
	if len(frame.lines) == 0 {
		return errors.New("blank stopped preview")
	}
	text := strings.Join(frame.lines, "\n")
	if len(text) > stoppedPreviewMaxBytes {
		return errPreviewLarge
	}
	if capturedAt.IsZero() {
		capturedAt = previewClock()
	}
	record := stoppedPreviewRecord{
		Version:        stoppedPreviewVersion,
		SessionID:      target.id,
		RunToken:       target.run,
		CapturedAt:     capturedAt.UTC().Truncate(time.Second),
		SocketIdentity: target.instance,
		Workspace:      target.workspace,
		Tab:            target.tab,
		Pane:           target.pane,
		Terminal:       target.terminal,
		Client:         target.client,
		ProfileID:      target.profile.ProfileID,
		Text:           text,
		Truncated:      frame.truncated,
	}
	encoded, err := json.Marshal(record)
	if err != nil {
		return err
	}
	if len(encoded)+1 > stoppedPreviewMaxFileBytes {
		return errPreviewLarge
	}
	path, err := stoppedPreviewPath(root, target.id, true)
	if err != nil {
		return err
	}
	return writeOwnedFile(path, append(encoded, '\n'), 0600)
}

func loadStoppedPreview(root string, target stoppedPreviewTarget) (previewSnapshot, bool, error) {
	if !validID(target.id) || target.run == "" {
		return previewSnapshot{}, false, nil
	}
	if target.processGroup > 0 && processGroupActive(target.processGroup) {
		return previewSnapshot{}, false, nil
	}
	path, err := stoppedPreviewPath(root, target.id, false)
	if err != nil {
		if os.IsNotExist(err) {
			return previewSnapshot{}, false, nil
		}
		return previewSnapshot{}, false, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return previewSnapshot{}, false, nil
		}
		return previewSnapshot{}, false, err
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm() != 0600 || info.Size() <= 0 || info.Size() > stoppedPreviewMaxFileBytes {
		return previewSnapshot{}, false, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return previewSnapshot{}, false, nil
		}
		return previewSnapshot{}, false, err
	}
	var rec stoppedPreviewRecord
	if err := json.Unmarshal(data, &rec); err != nil {
		return previewSnapshot{}, false, nil
	}
	if rec.Version != stoppedPreviewVersion ||
		rec.CapturedAt.IsZero() ||
		rec.SessionID != target.id ||
		rec.RunToken != target.run ||
		rec.Client != target.client ||
		rec.SocketIdentity != target.socketIdentity ||
		rec.Tab != target.tab ||
		rec.Pane != target.pane ||
		rec.Terminal == "" ||
		rec.ProfileID != target.profileID ||
		len(rec.Text) > stoppedPreviewMaxBytes {
		return previewSnapshot{}, false, nil
	}
	if target.endedRun != "" && rec.RunToken != target.endedRun {
		return previewSnapshot{}, false, nil
	}
	if target.endedTerminal != "" && rec.Terminal != target.endedTerminal {
		return previewSnapshot{}, false, nil
	}
	frame := parsePreview(rec.Text, rec.Truncated)
	if len(frame.lines) == 0 {
		return previewSnapshot{}, false, nil
	}
	frame.capturedAt = rec.CapturedAt
	return frame, true, nil
}

func deleteStoppedPreviewIn(root, id string) error {
	if !validID(id) {
		return nil
	}
	path, err := stoppedPreviewPath(root, id, false)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func deleteStoppedPreview(id string) error {
	if !validID(id) {
		return nil
	}
	root, err := bridgeHome()
	if err != nil {
		return err
	}
	return deleteStoppedPreviewIn(root, id)
}

type stagedStoppedPreview struct {
	original string
	staged   string
}

type stagedStoppedPreviewCleanup struct {
	items []stagedStoppedPreview
}

// stageRemovedStoppedPreviews moves snapshots of removed sessions aside within
// the same private directory before Session state is committed, so a failed
// state write rolls back cleanly without losing snapshots and a cleanup error
// fails before deleting the session record.
func stageRemovedStoppedPreviews(root string, before, after []session) (*stagedStoppedPreviewCleanup, error) {
	kept := make(map[string]bool, len(after))
	for _, s := range after {
		kept[s.ID] = true
	}
	var removed []string
	for _, s := range before {
		if !kept[s.ID] && validID(s.ID) {
			removed = append(removed, s.ID)
		}
	}
	if len(removed) == 0 {
		return nil, nil
	}
	dir, err := stoppedPreviewDir(root, false)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return nil, err
	}
	token := hex.EncodeToString(suffix[:])
	cleanup := &stagedStoppedPreviewCleanup{}
	for _, id := range removed {
		orig := filepath.Join(dir, id+".json")
		info, err := os.Lstat(orig)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			cleanup.rollback()
			return nil, err
		}
		if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			cleanup.rollback()
			return nil, errors.New("stopped preview file is not a regular file")
		}
		staged := filepath.Join(dir, ".removing-"+id+"-"+token+".json")
		if err := os.Rename(orig, staged); err != nil {
			cleanup.rollback()
			return nil, err
		}
		cleanup.items = append(cleanup.items, stagedStoppedPreview{original: orig, staged: staged})
	}
	if len(cleanup.items) == 0 {
		return nil, nil
	}
	return cleanup, nil
}

func (c *stagedStoppedPreviewCleanup) rollback() {
	if c == nil {
		return
	}
	for i := len(c.items) - 1; i >= 0; i-- {
		_ = os.Rename(c.items[i].staged, c.items[i].original)
	}
	c.items = nil
}

func (c *stagedStoppedPreviewCleanup) commit() error {
	if c == nil {
		return nil
	}
	var firstErr error
	for _, item := range c.items {
		if err := os.Remove(item.staged); err != nil && !os.IsNotExist(err) && firstErr == nil {
			firstErr = err
		}
	}
	c.items = nil
	return firstErr
}

// reconcileStagedStoppedPreviews resolves `.removing-*` files left behind by a
// crash or post-rename sync error and removes orphaned `<session_id>.json`
// snapshots whose sessions are no longer in the store. Must be called while
// holding sessions.lock.
func reconcileStagedStoppedPreviews(root string, sessions []session) {
	dir, err := stoppedPreviewDir(root, false)
	if err != nil {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) == 0 {
		return
	}
	present := make(map[string]bool, len(sessions))
	for _, s := range sessions {
		present[s.ID] = true
	}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".json") {
			continue
		}
		fullPath := filepath.Join(dir, name)
		info, err := os.Lstat(fullPath)
		if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if strings.HasPrefix(name, ".removing-") {
			trimmed := strings.TrimSuffix(strings.TrimPrefix(name, ".removing-"), ".json")
			id, _, ok := strings.Cut(trimmed, "-")
			if !ok || !validID(id) {
				continue
			}
			if present[id] {
				origPath := filepath.Join(dir, id+".json")
				if _, err := os.Lstat(origPath); os.IsNotExist(err) {
					_ = os.Rename(fullPath, origPath)
				} else if err == nil {
					_ = os.Remove(fullPath)
				}
			} else {
				_ = os.Remove(fullPath)
			}
			continue
		}
		id := strings.TrimSuffix(name, ".json")
		if validID(id) && !present[id] {
			_ = os.Remove(fullPath)
		}
	}
}

func (harborService) ReadStoppedPreview(ctx context.Context, target stoppedPreviewTarget) (previewSnapshot, bool, error) {
	if target.workbench {
		return readCurrentStoppedPreview(ctx, target, loadStoppedPreview)
	}
	return readCurrentStoppedPreview(ctx, target, loadStoppedPreviewWithStaged)
}

// Selection can lag the registry. A matching older file is not authority
// to publish a screen after a reopen, delete, rebind or cancellation during
// I/O. Check the same current owner on both sides (also around staged repair).
func readCurrentStoppedPreview(ctx context.Context, target stoppedPreviewTarget, load func(string, stoppedPreviewTarget) (previewSnapshot, bool, error)) (previewSnapshot, bool, error) {
	if err := ctx.Err(); err != nil {
		return previewSnapshot{}, false, err
	}
	root, err := bridgeHome()
	if err != nil {
		return previewSnapshot{}, false, err
	}
	current := func() bool {
		var view sessionView
		if target.workbench {
			strict, err := (harborService{}).GetContext(ctx, target.id)
			if err != nil || strict.Runtime.Presence != target.presence || !facetTrusted(strict) {
				return false
			}
			view = strict
		} else {
			s, err := getSession(target.id)
			if err != nil {
				return false
			}
			view = sessionView{session: s, Runtime: runtimeObservation{Presence: target.presence}}
		}
		if processGroupActive(view.ProcessGroup) || sessionLaunchPending(view.session) {
			return false
		}
		actual, ok := stoppedTargetForPreview(view)
		actual.workbench = target.workbench
		return ok && actual == target
	}
	if !current() {
		return previewSnapshot{}, false, ctx.Err()
	}
	frame, found, err := load(root, target)
	if ctx.Err() != nil {
		return previewSnapshot{}, false, ctx.Err()
	}
	if err != nil || !found {
		return previewSnapshot{}, false, err
	}
	if !current() || ctx.Err() != nil {
		return previewSnapshot{}, false, ctx.Err()
	}
	return frame, true, nil
}

func loadStoppedPreviewWithStaged(root string, target stoppedPreviewTarget) (previewSnapshot, bool, error) {
	snapshot, found, err := loadStoppedPreview(root, target)
	if found || err != nil {
		return snapshot, found, err
	}
	dir, err := stoppedPreviewDir(root, false)
	if err != nil {
		return snapshot, false, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return snapshot, false, nil
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".removing-"+target.id+"-") {
			if err := withSessions(func([]session) ([]session, error) { return nil, nil }); err != nil {
				return snapshot, false, err
			}
			return loadStoppedPreview(root, target)
		}
	}
	return snapshot, false, nil
}

func observeSessionsOnSocket(ctx context.Context, socket string) ([]sessionView, error) {
	var all []session
	err := withSessions(func(records []session) ([]session, error) {
		all = append([]session(nil), records...)
		return nil, nil
	})
	if err != nil {
		return nil, err
	}
	views := make([]sessionView, 0, len(all))
	for _, s := range all {
		views = append(views, sessionView{session: s})
	}
	return mergeHerdrAgentsOnSocket(ctx, socket, views)
}

func observeSessionOnSocket(ctx context.Context, socket, id string) (sessionView, error) {
	views, err := observeSessionsOnSocket(ctx, socket)
	if err != nil {
		return sessionView{}, err
	}
	for _, v := range views {
		if v.ID == id {
			return v, nil
		}
	}
	return sessionView{}, errors.New("session no longer available")
}

func captureStoppedPreviewForSession(ctx context.Context, s session) {
	root, err := bridgeHome()
	if err != nil || ensureHome(root) != nil {
		return
	}
	if !validID(s.ID) || s.Archived || s.RunToken == "" || s.ProcessGroup <= 1 || s.HerdrSocket == "" || s.HerdrSocketIdentity == "" || s.HerdrPane == "" || s.HerdrTab == "" || s.CLI == "" {
		return
	}
	if !managedSocket(root, s.HerdrSocket) || socketIdentity(s.HerdrSocket) != s.HerdrSocketIdentity {
		return
	}
	captureCtx, cancel := context.WithTimeout(ctx, stoppedPreviewReadTimeout)
	defer cancel()
	observe := func(obsCtx context.Context, id string) (sessionView, error) {
		return observeSessionOnSocket(obsCtx, s.HerdrSocket, id)
	}
	view, err := observe(captureCtx, s.ID)
	if err != nil || view.External || view.Archived || view.RunToken != s.RunToken || view.ProcessGroup != s.ProcessGroup {
		return
	}
	target, reason := targetForPreview(view)
	if reason != "" || target.external {
		return
	}
	frame, err := readSessionPreviewWith(captureCtx, target, observe, parsePreviewForStorage)
	if err != nil || len(frame.lines) == 0 {
		return
	}
	_ = saveStoppedPreview(root, target, frame, previewClock())
}

func stopCaptureSocket(root string) string {
	if socket := os.Getenv("HERDR_SOCKET_PATH"); socket != "" && managedSocket(root, socket) {
		return socket
	}
	socket, err := managedDiscoverySocket(root)
	if err != nil {
		return ""
	}
	return socket
}

func captureStoppedPreviewsBeforeHerdrStop(ctx context.Context, root string) {
	if ensureHome(root) != nil {
		return
	}
	socket := stopCaptureSocket(root)
	if socket == "" {
		return
	}
	captureStoppedPreviewsOnSocket(ctx, root, socket)
}

func captureStoppedPreviewsOnSocket(ctx context.Context, root, socket string) {
	if !managedSocket(root, socket) {
		return
	}
	batchCtx, batchCancel := context.WithTimeout(ctx, stoppedPreviewBatchTimeout)
	defer batchCancel()

	views, err := observeSessionsOnSocket(batchCtx, socket)
	if err != nil {
		return
	}
	targets := make([]previewTarget, 0, len(views))
	for _, v := range views {
		if v.External || v.Archived || v.DiscoveryWarning != "" {
			continue
		}
		target, reason := targetForPreview(v)
		if reason != "" || target.external || !validID(target.id) {
			continue
		}
		if target.socket != socket || !managedSocket(root, target.socket) || socketIdentity(target.socket) != target.instance {
			continue
		}
		targets = append(targets, target)
	}
	if len(targets) == 0 {
		return
	}

	deadline, ok := batchCtx.Deadline()
	if !ok {
		deadline = time.Now().Add(stoppedPreviewBatchTimeout)
	}
	remaining := time.Until(deadline)
	if remaining <= 0 {
		return
	}
	reserve := min(remaining/4, 750*time.Millisecond)
	readDeadline := deadline.Add(-reserve)
	if !readDeadline.After(time.Now()) {
		readDeadline = deadline
	}
	readCtx, readCancel := context.WithDeadline(batchCtx, readDeadline)
	defer readCancel()

	type capturedItem struct {
		target     previewTarget
		frame      previewSnapshot
		capturedAt time.Time
	}
	jobs := make(chan previewTarget, len(targets))
	for _, target := range targets {
		jobs <- target
	}
	close(jobs)

	var (
		mu       sync.Mutex
		captured []capturedItem
		wg       sync.WaitGroup
	)
	workers := min(len(targets), stoppedPreviewBatchWorkers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for target := range jobs {
				if readCtx.Err() != nil {
					return
				}
				perCtx, perCancel := context.WithTimeout(readCtx, stoppedPreviewReadTimeout)
				frame, err := readPanePreviewWith(perCtx, target, parsePreviewForStorage)
				perCancel()
				if err != nil || len(frame.lines) == 0 {
					continue
				}
				mu.Lock()
				captured = append(captured, capturedItem{target: target, frame: frame, capturedAt: previewClock()})
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if len(captured) == 0 || batchCtx.Err() != nil {
		return
	}

	afterViews, err := observeSessionsOnSocket(batchCtx, socket)
	if err != nil {
		return
	}
	afterByID := make(map[string]sessionView, len(afterViews))
	for _, v := range afterViews {
		if !v.External {
			afterByID[v.ID] = v
		}
	}
	for _, item := range captured {
		if batchCtx.Err() != nil {
			return
		}
		after, ok := afterByID[item.target.id]
		if !ok || after.Archived || after.DiscoveryWarning != "" {
			continue
		}
		current, reason := targetForPreview(after)
		if reason != "" || current != item.target || socketIdentity(item.target.socket) != item.target.instance {
			continue
		}
		_ = saveStoppedPreview(root, item.target, item.frame, item.capturedAt)
	}
}
