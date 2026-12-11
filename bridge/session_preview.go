package main

import (
	"context"
	"errors"
	"time"

	tea "charm.land/bubbletea/v2"
)

var (
	errPreviewRead        = errors.New("Preview unavailable · connection interrupted")
	errPreviewTarget      = errors.New("Terminal changed · waiting for discovery")
	errPreviewLarge       = errors.New("Preview exceeds the 64 KiB limit")
	errPreviewUnsupported = errors.New("Server does not support visible ANSI previews")
)

type previewTarget struct {
	id, socket, instance, workspace, tab, pane, terminal, client, run string
	group                                                             int
	external, associated, verified                                    bool
	workbench                                                         bool
	profile                                                           profileBinding
	reference                                                         herdrIdentity
}

func targetForPreview(view sessionView) (previewTarget, string) {
	runtime := view.Runtime
	switch {
	case view.Archived:
		return previewTarget{}, "Session is archived · Unarchive to start or resume."
	case view.DiscoveryWarning != "" || runtime.Presence == "stale":
		return previewTarget{}, "Herdr connection unavailable"
	case runtime.Presence == "historical_exit" || runtime.Presence == "confirmed_exit":
		return previewTarget{}, "Terminal stopped"
	case runtime.Presence == "not_started":
		return previewTarget{}, "Session has not started"
	case runtime.Presence != "observed":
		return previewTarget{}, "Terminal not currently observed"
	case view.ID == "" || view.HerdrPane == "" || view.HerdrTab == "" || runtime.Terminal == "" || runtime.Workspace == "" || view.CLI == "" || view.HerdrSocket == "" || runtime.Instance == "" || view.HerdrSocketIdentity != runtime.Instance:
		return previewTarget{}, "Terminal identity unavailable"
	case !view.External && (!runtime.Associated && !runtime.RunVerified || view.RunToken == "" || view.ProcessGroup <= 1 || recoveryConflict(view.session) && !runtime.RunVerified):
		return previewTarget{}, "Terminal ownership needs review"
	}
	normalized := canonicalAGYRuntimeObservation(view, runtime)
	target := previewTarget{id: view.ID, socket: view.HerdrSocket, instance: normalized.Instance, workspace: normalized.Workspace, tab: view.HerdrTab, pane: view.HerdrPane, terminal: normalized.Terminal, client: view.CLI, run: view.RunToken, group: view.ProcessGroup, external: view.External, associated: normalized.Associated, verified: normalized.RunVerified}
	if view.Profile != nil {
		target.profile = *view.Profile
	}
	if normalized.Reference != nil {
		target.reference = *normalized.Reference
	}
	return target, ""
}

// Keep the native verified-terminal preview for External sessions without
// inferring a conversation. For managed Sessions, preserve Facet's additional
// official-identity check before and after a read.
func (m harborModel) presentationPreviewTarget(view sessionView) (previewTarget, string) {
	if m.onSessionsHome() && !view.External && !facetTrusted(view) {
		return previewTarget{}, "Session identity unverified · no preview"
	}
	target, why := targetForPreview(view)
	if target.id != "" && m.onSessionsHome() && !view.External {
		target.workbench = true
	}
	return target, why
}

func (m harborModel) presentationStoppedTarget(view sessionView) (stoppedPreviewTarget, bool) {
	if m.onSessionsHome() && !facetTrusted(view) {
		return stoppedPreviewTarget{}, false
	}
	target, ok := stoppedTargetForPreview(view)
	if ok && m.onSessionsHome() {
		target.workbench = true
	}
	return target, ok
}

type previewSnapshot struct {
	lines      []string
	truncated  bool
	capturedAt time.Time
}

func (h harborService) ReadPreview(ctx context.Context, target previewTarget) (previewSnapshot, error) {
	return readSessionPreview(ctx, target, h.GetContext)
}

func readSessionPreview(ctx context.Context, target previewTarget, observe func(context.Context, string) (sessionView, error)) (previewSnapshot, error) {
	return readSessionPreviewWith(ctx, target, observe, parsePreview)
}

func readPanePreviewWith(ctx context.Context, target previewTarget, parse func(string, bool) previewSnapshot) (previewSnapshot, error) {
	var response struct {
		Read struct {
			Workspace      string `json:"workspace_id"`
			Tab            string `json:"tab_id"`
			Pane           string `json:"pane_id"`
			Source, Format string
			Text           *string
			Truncated      *bool
		} `json:"read"`
	}
	err := agentRPCContext(ctx, target.socket, "pane.read", map[string]any{"pane_id": target.pane, "source": "visible", "format": "ansi", "strip_ansi": false}, &response)
	if err != nil {
		switch err {
		case errPreviewLarge, errPreviewUnsupported, errPreviewTarget:
			return previewSnapshot{}, err
		}
		return previewSnapshot{}, errPreviewRead
	}
	read := response.Read
	if read.Workspace != target.workspace || read.Tab != target.tab || read.Pane != target.pane {
		return previewSnapshot{}, errPreviewTarget
	}
	if read.Source != "visible" || read.Format != "ansi" || read.Text == nil || read.Truncated == nil {
		return previewSnapshot{}, errPreviewUnsupported
	}
	return parse(*read.Text, *read.Truncated), nil
}

func readSessionPreviewWith(ctx context.Context, target previewTarget, observe func(context.Context, string) (sessionView, error), parse func(string, bool) previewSnapshot) (previewSnapshot, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	verify := func() error {
		view, err := observe(ctx, target.id)
		if err != nil || view.DiscoveryWarning != "" {
			return errPreviewRead
		}
		if target.workbench && (view.External || !facetTrusted(view)) {
			return errPreviewTarget
		}
		current, reason := targetForPreview(view)
		current.workbench = target.workbench
		if reason != "" || current != target || socketIdentity(target.socket) != target.instance {
			return errPreviewTarget
		}
		return nil
	}
	if err := verify(); err != nil {
		return previewSnapshot{}, err
	}
	frame, err := readPanePreviewWith(ctx, target, parse)
	if err != nil {
		return previewSnapshot{}, err
	}
	if err := verify(); err != nil {
		return previewSnapshot{}, err
	}
	return frame, nil
}

type previewReader interface {
	ReadPreview(context.Context, previewTarget) (previewSnapshot, error)
}
type previewDue uint64
type previewDone struct {
	generation uint64
	frame      previewSnapshot
	err        error
}
type stoppedPreviewDone struct {
	generation uint64
	frame      previewSnapshot
	ok         bool
}
type previewState struct {
	target           previewTarget
	stoppedTarget    stoppedPreviewTarget
	generation, busy uint64
	ctx              context.Context
	cancel           context.CancelFunc
	due              bool
	stoppedLoaded    bool
	frame            previewSnapshot
	message          string
	offset           int
}

func waitView(ctx context.Context, delay time.Duration, msg tea.Msg) tea.Cmd {
	return func() tea.Msg {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-timer.C:
			return msg
		case <-ctx.Done():
			return nil
		}
	}
}

func (m *harborModel) syncPreview(msg tea.Msg, visible bool) tea.Cmd {
	state := &m.preview
	var target previewTarget
	var stoppedTarget stoppedPreviewTarget
	reader, available := m.service.(previewReader)
	stoppedReader, stoppedAvailable := m.service.(stoppedPreviewReader)
	var geometry sessionGeometry
	if visible && (available || stoppedAvailable) && m.discoveryNotice == "" {
		geometry = m.sessionGeometry()
	}
	if m.onSessionsHome() {
		switch {
		case !visible || m.discoveryNotice != "" || !m.home.prefsReady || m.homeOrgModal() || m.home.settings != nil || m.home.tagBar != nil || m.searchFocus == "sessions":
			geometry.split = false
		case m.home.peek != "" && m.homeActiveComponent() == "preview":
			geometry = sessionGeometry{right: max(1, m.width-2), body: max(4, m.height-6), split: true}
		case m.home.peek == "" && geometry.right >= homeRightMin && m.homeRightContent() == "preview":
			geometry.body = max(4, geometry.body-2)
		case m.home.peek == "" && geometry.rail >= homeRightMin && m.homeLeftContent() == "preview":
			geometry.right, geometry.body, geometry.split = geometry.rail, max(4, geometry.body-2), true
		default:
			geometry.split = false
		}
	}
	if m.workbenchPreviewVisible() && m.discoveryNotice == "" {
		if selected, ok := m.workbenchPreviewSession(); ok {
			if available {
				target, _ = targetForPreview(selected)
			}
			if target.id == "" && stoppedAvailable {
				stoppedTarget, _ = stoppedTargetForPreview(selected)
			}
			if target.id != "" {
				target.workbench = true
			}
			if stoppedTarget.id != "" {
				stoppedTarget.workbench = true
			}
		}
	} else if geometry.split {
		if selected, ok := m.selected(); ok {
			if available {
				target, _ = m.presentationPreviewTarget(selected)
			}
			if target.id == "" && stoppedAvailable {
				stoppedTarget, _ = m.presentationStoppedTarget(selected)
			}
		}
	}
	var timer tea.Cmd
	var stoppedCmd tea.Cmd
	if target != state.target || stoppedTarget != state.stoppedTarget {
		if state.cancel != nil {
			state.cancel()
		}
		*state = previewState{target: target, stoppedTarget: stoppedTarget, generation: state.generation + 1, busy: state.busy}
		if target.id != "" {
			state.ctx, state.cancel = context.WithCancel(m.refreshContext)
			timer = waitView(state.ctx, 150*time.Millisecond, previewDue(state.generation))
		} else if stoppedTarget.id != "" {
			state.ctx, state.cancel = context.WithCancel(m.refreshContext)
			ctx, gen, st := state.ctx, state.generation, stoppedTarget
			stoppedCmd = func() tea.Msg {
				frame, ok, err := stoppedReader.ReadStoppedPreview(ctx, st)
				if err != nil {
					ok = false
				}
				return stoppedPreviewDone{generation: gen, frame: frame, ok: ok}
			}
		}
	}
	switch event := msg.(type) {
	case previewDue:
		if uint64(event) == state.generation {
			state.due = true
		}
	case previewDone:
		if state.busy == event.generation {
			state.busy = 0
		}
		if event.generation == state.generation && target.id != "" {
			state.frame = previewSnapshot{}
			state.message = ""
			if event.err != nil {
				state.message = event.err.Error()
			} else if len(event.frame.lines) == 0 {
				state.message = "Terminal screen is blank"
			} else {
				state.frame = event.frame
			}
			timer = waitView(state.ctx, 2*time.Second, previewDue(state.generation))
		}
	case stoppedPreviewDone:
		if event.generation == state.generation && stoppedTarget.id != "" {
			state.stoppedLoaded = true
			state.message = ""
			if event.ok && len(event.frame.lines) > 0 && !event.frame.capturedAt.IsZero() {
				state.frame = event.frame
			} else {
				state.frame = previewSnapshot{}
			}
		}
	}
	if state.offset != 0 && m.screen != "facet-desk" {
		if row, ok := m.selectedRow(); ok && row.Kind == sessionRowItem {
			state.offset = min(state.offset, m.previewScrollLimit(row, geometry))
		}
	}
	if target.id != "" && state.due && state.busy == 0 {
		state.due = false
		state.busy = state.generation
		ctx, gen := state.ctx, state.generation
		return func() tea.Msg { frame, err := reader.ReadPreview(ctx, target); return previewDone{gen, frame, err} }
	}
	if stoppedCmd != nil {
		return stoppedCmd
	}
	return timer
}
