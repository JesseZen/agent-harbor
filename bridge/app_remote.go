package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
)

type appRemoteMachinesLoaded struct {
	generation uint64
	machines   []remoteMachine
	err        error
}

type appRemoteStatusLoaded struct {
	generation uint64
	statuses   []remoteMachine
	err        error
}

type appRemoteActionDone struct {
	generation uint64
	action     string
	targetID   string
	message    string
	err        error
}

type appRemoteProbeDone struct {
	generation uint64
	result     remoteProbeResult
	err        error
}

type remoteSetupEvent struct {
	step   remoteStep
	done   bool
	result remoteSetupResult
	err    error
}

type remoteSetupStream struct {
	steps chan remoteSetupEvent
	done  chan remoteSetupEvent // capacity 1: terminal result never blocks or drops
}

type appRemoteSetupEvent struct {
	generation uint64
	event      remoteSetupEvent
}

type remoteWizardField string

const (
	remoteFieldName    remoteWizardField = "name"
	remoteFieldState   remoteWizardField = "state"
	remoteFieldBinary  remoteWizardField = "binary"
	remoteFieldVersion remoteWizardField = "version"
)

type remoteWizardState struct {
	sshHosts       []sshConfigHost
	targetInput    string
	hostCursor     int
	targetParsed   parsedSSHTarget
	machineName    string
	nameCustomized bool

	probing     bool
	probeCancel context.CancelFunc
	probe       *remoteProbeResult
	probeErr    string

	harborMode    remoteInstallMode
	harborCustom  bool
	cliSource     remoteInstallMode
	cliSelect     uiMultiSelect
	selectedCLIs  map[string]bool
	moreCLIsOpen  bool
	customBinary  string
	stateDir      string
	releaseTag    string
	advancedOpen  bool
	checkCursor   int
	editingField  remoteWizardField
	editInput     textinput.Model
	nativeConfirm bool

	setupCancel         context.CancelFunc
	setupStream         *remoteSetupStream
	running             bool
	cancelling          bool
	steps               []remoteStep
	setupOutcome        remoteSetupOutcome
	setupDone           bool
	setupSkippedCLIs    bool
	setupErr            string
	setupErrLog         string
	setupErrStepID      string
	setupErrClientID    string
	setupErrIsNetwork   bool
	setupLog            bool
	checkpoints         remoteSetupCheckpoints
	completedHarborPath string
}

type remoteUIState struct {
	// Monotonic independent generations (never reset across wizard reopens).
	listGen          uint64
	actionGen        uint64
	probeGen         uint64
	setupGen         uint64
	remoteServerHost bool
	loading          bool
	statusBusy       bool
	machines         []remoteMachine
	cursor           int
	filter           string
	searching        bool
	err              string
	notice           string
	busyAction       string
	removeTarget     *remoteMachine
	detailScroll     int
	wizard           remoteWizardState
}

func (m harborModel) remoteService() remoteMachineService {
	if svc, ok := m.service.(remoteMachineService); ok {
		return svc
	}
	return nil
}

func (m *harborModel) cancelRemoteTasks() {
	if m.remote.wizard.probeCancel != nil {
		m.remote.wizard.probeCancel()
		m.remote.wizard.probeCancel = nil
	}
	if m.remote.wizard.setupCancel != nil {
		m.remote.wizard.setupCancel()
		m.remote.wizard.setupCancel = nil
	}
	// Invalidate any in-flight probe/setup events immediately on cancel.
	m.remote.probeGen++
	m.remote.setupGen++
}

func (m harborModel) remoteEditingText() bool {
	switch m.screen {
	case "remote-list":
		return m.remote.searching
	case "remote-add-target":
		return true
	case "remote-add-check":
		return m.remote.wizard.editingField != ""
	default:
		return false
	}
}

func isRemoteMsg(msg tea.Msg) bool {
	switch msg.(type) {
	case appRemoteMachinesLoaded, appRemoteStatusLoaded, appRemoteActionDone, appRemoteProbeDone, appRemoteSetupEvent:
		return true
	default:
		return false
	}
}

func (m *harborModel) openRemoteMachines() tea.Cmd {
	m.screen = "remote-list"
	m.scroll = 0
	m.uiFocus = ""
	m.searchFocus = ""
	m.remote.searching = false
	m.remote.err = ""
	m.remote.removeTarget = nil
	if svc := m.remoteService(); svc != nil {
		m.remote.remoteServerHost = svc.IsRemoteServerWorkspace()
	} else {
		m.remote.remoteServerHost = false
	}
	m.input.Blur()
	return m.loadRemoteMachinesCmd()
}

func (m *harborModel) loadRemoteMachinesCmd() tea.Cmd {
	svc := m.remoteService()
	if svc == nil {
		m.remote.loading = false
		m.remote.machines = nil
		return nil
	}
	m.remote.listGen++
	gen := m.remote.listGen
	m.remote.loading = true
	m.remote.err = ""
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		rows, err := svc.ListRemoteMachines(ctx)
		return appRemoteMachinesLoaded{generation: gen, machines: rows, err: err}
	}
}

func (m harborModel) remoteParentContext() context.Context {
	if m.refreshContext != nil {
		return m.refreshContext
	}
	return context.Background()
}

func (m *harborModel) checkRemoteStatusCmd(gen uint64) tea.Cmd {
	svc := m.remoteService()
	if svc == nil || len(m.remote.machines) == 0 {
		m.remote.statusBusy = false
		return nil
	}
	m.remote.statusBusy = true
	machines := append([]remoteMachine(nil), m.remote.machines...)
	parent := m.remoteParentContext()
	return func() tea.Msg {
		// Check enabled hosts with bounded concurrency so one slow host never
		// blocks or erases status for fast reachable hosts.
		const maxWorkers = 4
		sem := make(chan struct{}, maxWorkers)
		results := make([]remoteMachine, len(machines))
		var wg sync.WaitGroup
		for i, rm := range machines {
			results[i] = rm
			if !rm.Enabled {
				results[i].Status = "disabled"
				continue
			}
			wg.Add(1)
			go func(idx int, target remoteMachine) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				hCtx, cancel := context.WithTimeout(parent, 12*time.Second)
				defer cancel()
				rows, err := svc.CheckRemoteMachinesStatus(hCtx, target.ID)
				if err != nil {
					results[idx].Status = "unreachable"
					results[idx].Error = err.Error()
					results[idx].Hint = ""
					return
				}
				for _, r := range rows {
					if r.ID == target.ID || (r.ID == "" && len(rows) == 1) {
						results[idx].Status = r.Status
						results[idx].Error = r.Error
						results[idx].Hint = r.Hint
						return
					}
				}
			}(i, rm)
		}
		wg.Wait()
		return appRemoteStatusLoaded{generation: gen, statuses: results}
	}
}

func (m harborModel) filteredRemoteMachines() []remoteMachine {
	if strings.TrimSpace(m.remote.filter) == "" {
		return m.remote.machines
	}
	texts := make([]string, len(m.remote.machines))
	for i, rm := range m.remote.machines {
		texts[i] = rm.Label + " " + rm.Target + " " + rm.ID + " " + rm.Status + " " + rm.RemoteExecutable
	}
	hits := searchMatches(m.remote.filter, texts)
	out := make([]remoteMachine, 0, len(hits))
	for _, h := range hits {
		out = append(out, m.remote.machines[h.Index])
	}
	return out
}

func (m harborModel) selectedRemoteMachine() (remoteMachine, bool) {
	rows := m.filteredRemoteMachines()
	if len(rows) == 0 {
		return remoteMachine{}, false
	}
	idx := min(max(0, m.remote.cursor), len(rows)-1)
	return rows[idx], true
}

func (m *harborModel) selectRemoteMachineByLabel(label string) {
	rows := m.filteredRemoteMachines()
	for i, rm := range rows {
		if rm.Label == label {
			m.remote.cursor = i
			return
		}
	}
}

type remoteHostCandidate struct {
	IsCustom bool
	Target   string
	Summary  string
	Host     *sshConfigHost
}

func (m harborModel) wizardHostCandidates() []remoteHostCandidate {
	query := strings.TrimSpace(m.remote.wizard.targetInput)
	hosts := m.remote.wizard.sshHosts
	var out []remoteHostCandidate
	exactMatch := false
	if query != "" {
		for _, h := range hosts {
			if h.Alias == query {
				exactMatch = true
				break
			}
		}
		if !exactMatch {
			summary := "Enter target or paste ssh command"
			if parsed, err := parseSSHTargetInput(query, ""); err == nil {
				summary = "Connect to " + parsed.Target
			}
			out = append(out, remoteHostCandidate{
				IsCustom: true,
				Target:   query,
				Summary:  summary,
			})
		}
	}
	if len(hosts) == 0 {
		return out
	}
	if query == "" {
		for i := range hosts {
			h := hosts[i]
			out = append(out, remoteHostCandidate{
				Target:  h.Alias,
				Summary: sshHostBrief(h),
				Host:    &hosts[i],
			})
		}
		return out
	}
	texts := make([]string, len(hosts))
	for i, h := range hosts {
		texts[i] = h.Alias + " " + h.HostName + " " + h.User + " " + h.Port
	}
	for _, hit := range searchMatches(query, texts) {
		h := hosts[hit.Index]
		out = append(out, remoteHostCandidate{
			Target:  h.Alias,
			Summary: sshHostBrief(h),
			Host:    &hosts[hit.Index],
		})
	}
	return out
}

func sshHostBrief(h sshConfigHost) string {
	parts := []string{}
	addr := h.HostName
	if h.User != "" && addr != "" {
		addr = h.User + "@" + addr
	} else if h.User != "" {
		addr = h.User
	}
	if addr != "" {
		parts = append(parts, addr)
	}
	if h.Port != "" && h.Port != "22" {
		parts = append(parts, "port "+h.Port)
	}
	if len(parts) == 0 {
		return "~/.ssh/config"
	}
	return strings.Join(parts, " · ")
}

func (m *harborModel) openRemoteAddWizard() {
	m.cancelRemoteTasks()
	var hosts []sshConfigHost
	if svc := m.remoteService(); svc != nil {
		hosts = svc.LoadSSHConfigHosts()
	}
	edit := textinput.New()
	edit.CharLimit = 512
	m.remote.wizard = remoteWizardState{
		sshHosts:      hosts,
		editInput:     edit,
		nativeConfirm: true,
	}
	m.input.SetValue("")
	m.input.CursorEnd()
	m.input.Focus()
	m.remote.notice = ""
	m.remote.err = ""
	m.scroll = 0
	m.screen = "remote-add-target"
}

func (m *harborModel) beginWizardProbe() tea.Cmd {
	m.cancelRemoteTasks()
	svc := m.remoteService()
	if svc == nil {
		m.remote.wizard.probing = false
		m.remote.wizard.probeErr = "Remote machine service is unavailable."
		return nil
	}
	m.remote.probeGen++
	gen := m.remote.probeGen
	ctx, cancel := context.WithCancel(m.remoteParentContext())
	m.remote.wizard.probeCancel = cancel
	m.remote.wizard.probing = true
	m.remote.wizard.probeErr = ""
	m.remote.wizard.probe = nil
	m.remote.wizard.editingField = ""
	m.remote.wizard.checkCursor = 0
	m.scroll = 0
	m.input.Blur()
	m.screen = "remote-add-check"

	target := m.remote.wizard.targetParsed.Target
	stateDir := strings.TrimSpace(m.remote.wizard.stateDir)
	return func() tea.Msg {
		res, err := svc.ProbeRemoteHost(ctx, target, "", stateDir)
		return appRemoteProbeDone{generation: gen, result: res, err: err}
	}
}

type wizardCheckOption struct {
	ID        string
	Group     string // "harbor", "clis", "advanced"
	Kind      string // "harbor-mode", "harbor-binary", "cli-source", "cli-item", "cli-more", "advanced"
	Label     string
	Value     string
	Selected  bool
	Checked   bool
	Installed bool
	ReadOnly  bool
	Stepper   bool
	Drill     bool
	ClientID  string
	Field     remoteWizardField
}

func (w remoteWizardState) harborModeChoices() []struct {
	Mode   remoteInstallMode
	Custom bool
	Label  string
} {
	var out []struct {
		Mode   remoteInstallMode
		Custom bool
		Label  string
	}
	if w.probe != nil && w.probe.HarborPath != "" {
		ver := strings.TrimSpace(w.probe.HarborVersion)
		if ver == "" {
			ver = "installed"
		}
		out = append(out, struct {
			Mode   remoteInstallMode
			Custom bool
			Label  string
		}{Mode: remoteInstallNone, Custom: false, Label: "Reuse " + ver})
	}
	out = append(out,
		struct {
			Mode   remoteInstallMode
			Custom bool
			Label  string
		}{Mode: remoteInstallRemote, Custom: false, Label: "Server download"},
		struct {
			Mode   remoteInstallMode
			Custom bool
			Label  string
		}{Mode: remoteInstallLocalUpload, Custom: false, Label: "Local upload"},
		struct {
			Mode   remoteInstallMode
			Custom bool
			Label  string
		}{Mode: remoteInstallNone, Custom: true, Label: "Custom path"},
	)
	return out
}

func (w remoteWizardState) currentHarborChoiceLabel() string {
	for _, ch := range w.harborModeChoices() {
		if ch.Mode == w.harborMode && ch.Custom == w.harborCustom {
			return ch.Label
		}
	}
	if w.harborCustom {
		return "Custom path"
	}
	return "Server download"
}

func (w *remoteWizardState) cycleHarborMode(delta int) {
	choices := w.harborModeChoices()
	if len(choices) == 0 {
		return
	}
	idx := 0
	for i, ch := range choices {
		if ch.Mode == w.harborMode && ch.Custom == w.harborCustom {
			idx = i
			break
		}
	}
	next := choices[(idx+len(choices)+delta)%len(choices)]
	w.harborMode = next.Mode
	w.harborCustom = next.Custom
	if !next.Custom {
		w.customBinary = ""
	}
}

func (w remoteWizardState) effectiveCLISource() remoteInstallMode {
	switch w.cliSource {
	case remoteInstallCNMirror, remoteInstallLocalUpload, remoteInstallRemote:
		return w.cliSource
	default:
		return remoteInstallRemote
	}
}

func remoteCLISourceLabel(mode remoteInstallMode) string {
	switch mode {
	case remoteInstallCNMirror:
		return "China mirror (npmmirror)"
	case remoteInstallLocalUpload:
		return "Local upload (Codex)"
	default:
		return "Official"
	}
}

func (w *remoteWizardState) cycleCLISource(delta int) {
	order := []remoteInstallMode{remoteInstallRemote, remoteInstallCNMirror, remoteInstallLocalUpload}
	cur := w.effectiveCLISource()
	idx := 0
	for i, m := range order {
		if m == cur {
			idx = i
			break
		}
	}
	w.cliSource = order[(idx+len(order)+delta)%len(order)]
}

func remoteWizardCLIOptions(p *remoteProbeResult) []uiMultiSelectOption {
	catalog := remoteWizardCLICatalog()
	opts := make([]uiMultiSelectOption, 0, len(catalog))
	for _, spec := range catalog {
		installed := p != nil && p.cliIsInstalled(spec.ID)
		canInstall := spec.CanOfficial || spec.CanCNMirror || spec.CanLocalUpload
		hint := ""
		switch {
		case installed:
			if st := p.cliStatusFor(spec.ID); st != nil && st.Version != "" {
				hint = "installed · " + st.Version
			} else {
				hint = "installed"
			}
		case !canInstall:
			hint = "install manually on server"
		default:
			switch {
			case spec.CanLocalUpload && spec.CanCNMirror:
				hint = "official / npmmirror / local"
			case spec.CanCNMirror:
				hint = "official / npmmirror"
			default:
				hint = "official"
			}
		}
		opts = append(opts, uiMultiSelectOption{
			ID:        "remote-opt:cli:toggle:" + spec.ID,
			Label:     spec.Name,
			Hint:      hint,
			Value:     spec.ID,
			Installed: installed,
			ReadOnly:  !canInstall,
		})
	}
	return opts
}

func (w remoteWizardState) resolvedCLISelect() uiMultiSelect {
	ms := w.cliSelect.WithOptions(remoteWizardCLIOptions(w.probe))
	if len(w.selectedCLIs) > 0 {
		vals := make([]string, 0, len(w.selectedCLIs))
		for id, on := range w.selectedCLIs {
			if on {
				vals = append(vals, id)
			}
		}
		vals = filterInstallableRemoteCLIs(vals, w.probe)
		if len(vals) > 0 {
			ms = ms.WithChecked(vals)
		}
	}
	return ms
}

func (w *remoteWizardState) syncSelectedCLIsFromSelect() {
	vals := w.cliSelect.SelectedValues()
	next := make(map[string]bool, len(vals))
	for _, id := range vals {
		next[id] = true
	}
	w.selectedCLIs = next
}

func (w remoteWizardState) selectedCLIList() []string {
	vals := w.resolvedCLISelect().SelectedValues()
	if len(vals) == 0 {
		return nil
	}
	return vals
}

func (w remoteWizardState) selectedCLINames() []string {
	opts := w.resolvedCLISelect().SelectedOptions()
	if len(opts) == 0 {
		return nil
	}
	out := make([]string, 0, len(opts))
	for _, opt := range opts {
		out = append(out, opt.Label)
	}
	return out
}

func (m harborModel) wizardCheckOptions() []wizardCheckOption {
	w := m.remote.wizard
	p := w.probe
	if p == nil {
		return nil
	}
	opts := []wizardCheckOption{
		{
			ID:      "harbor:mode",
			Group:   "harbor",
			Kind:    "harbor-mode",
			Label:   "Method",
			Value:   w.currentHarborChoiceLabel(),
			Stepper: true,
		},
	}
	if w.harborCustom {
		opts = append(opts, wizardCheckOption{
			ID:    "harbor:binary",
			Group: "harbor",
			Kind:  "harbor-binary",
			Label: "Binary path",
			Value: orPlaceholder(w.customBinary, "Set absolute path"),
			Field: remoteFieldBinary,
			Drill: true,
		})
	}

	opts = append(opts, wizardCheckOption{
		ID:      "cli:source",
		Group:   "clis",
		Kind:    "cli-source",
		Label:   "Source",
		Value:   remoteCLISourceLabel(w.effectiveCLISource()),
		Stepper: true,
	})

	cliSelect := w.resolvedCLISelect()
	catalog := remoteWizardCLICatalog()
	secondaryCount := 0
	secondarySelected := 0
	for _, spec := range catalog {
		if !spec.Primary {
			secondaryCount++
			if cliSelect.IsChecked(spec.ID) {
				secondarySelected++
			}
			continue
		}
		opts = append(opts, remoteWizardCLIOption(spec, cliSelect))
	}
	if secondaryCount > 0 {
		moreLabel := fmt.Sprintf("More CLIs (%d)", secondaryCount)
		moreVal := "Gemini CLI, OpenCode, Pi"
		if w.moreCLIsOpen {
			moreLabel = "Hide more CLIs"
			moreVal = ""
		} else if secondarySelected > 0 {
			moreVal = fmt.Sprintf("%d selected · %s", secondarySelected, moreVal)
		}
		opts = append(opts, wizardCheckOption{
			ID:    "cli:more",
			Group: "clis",
			Kind:  "cli-more",
			Label: moreLabel,
			Value: moreVal,
			Drill: !w.moreCLIsOpen,
		})
		if w.moreCLIsOpen {
			for _, spec := range catalog {
				if spec.Primary {
					continue
				}
				opts = append(opts, remoteWizardCLIOption(spec, cliSelect))
			}
		}
	}

	if w.advancedOpen {
		opts = append(opts,
			wizardCheckOption{
				ID:    "adv:name",
				Group: "advanced",
				Kind:  "advanced",
				Label: "Machine name",
				Value: orPlaceholder(w.machineName, w.targetParsed.DefaultName),
				Field: remoteFieldName,
				Drill: true,
			},
			wizardCheckOption{
				ID:    "adv:state",
				Group: "advanced",
				Kind:  "advanced",
				Label: "State directory",
				Value: orPlaceholder(w.stateDir, orPlaceholder(p.DefaultStateDir, "Default server state")),
				Field: remoteFieldState,
				Drill: true,
			},
			wizardCheckOption{
				ID:    "adv:version",
				Group: "advanced",
				Kind:  "advanced",
				Label: "Release tag",
				Value: orPlaceholder(w.releaseTag, "Latest channel"),
				Field: remoteFieldVersion,
				Drill: true,
			},
		)
	}
	return opts
}

func remoteWizardCLIOption(spec remoteCLIInstallSpec, cliSelect uiMultiSelect) wizardCheckOption {
	opt, ok := cliSelect.OptionByValue(spec.ID)
	if !ok {
		opt = uiMultiSelectOption{
			ID:    "remote-opt:cli:toggle:" + spec.ID,
			Label: spec.Name,
			Value: spec.ID,
		}
	}
	return wizardCheckOption{
		ID:        "cli:toggle:" + spec.ID,
		Group:     "clis",
		Kind:      "cli-item",
		Label:     opt.Label,
		Value:     opt.Hint,
		Checked:   cliSelect.IsChecked(spec.ID),
		Installed: opt.Installed,
		ReadOnly:  opt.Installed || opt.ReadOnly,
		ClientID:  spec.ID,
	}
}

func orPlaceholder(v, fallback string) string {
	if strings.TrimSpace(v) != "" {
		return v
	}
	return fallback
}

func (m *harborModel) applyProbeDefaults(res remoteProbeResult) {
	w := &m.remote.wizard
	w.probe = &res
	w.probing = false
	w.probeErr = ""
	w.harborCustom = false
	w.customBinary = ""
	if res.HarborPath != "" {
		w.harborMode = remoteInstallNone
	} else if !res.HasCurl {
		w.harborMode = remoteInstallLocalUpload
	} else {
		w.harborMode = remoteInstallRemote
	}
	// All AI CLIs start unchecked by default; user explicitly ticks any they want.
	w.cliSelect = newUIMultiSelect().WithOptions(remoteWizardCLIOptions(w.probe))
	w.selectedCLIs = map[string]bool{}
	if w.cliSource == "" {
		w.cliSource = remoteInstallRemote
	}
	w.resetSetupCheckpoints()
	w.checkCursor = 0
}

func (w *remoteWizardState) resetSetupCheckpoints() {
	w.checkpoints = remoteSetupCheckpoints{}
	w.completedHarborPath = ""
	w.setupOutcome = ""
	w.setupSkippedCLIs = false
	w.setupErr = ""
	w.setupErrLog = ""
	w.setupErrStepID = ""
	w.setupErrClientID = ""
	w.setupErrIsNetwork = false
	w.setupLog = false
}

func (m *harborModel) startRemoteFieldEdit(field remoteWizardField) {
	w := &m.remote.wizard
	w.editingField = field
	switch field {
	case remoteFieldName:
		w.editInput.SetValue(w.machineName)
	case remoteFieldState:
		w.editInput.SetValue(w.stateDir)
	case remoteFieldBinary:
		w.editInput.SetValue(w.customBinary)
	case remoteFieldVersion:
		w.editInput.SetValue(w.releaseTag)
	}
	w.editInput.CursorEnd()
	w.editInput.Focus()
}

func (m *harborModel) commitRemoteFieldEdit() bool {
	w := &m.remote.wizard
	val := strings.TrimSpace(w.editInput.Value())
	switch w.editingField {
	case remoteFieldName:
		if val == "" {
			w.machineName = w.targetParsed.DefaultName
			w.nameCustomized = false
		} else {
			if strings.HasPrefix(val, "-") || strings.ContainsAny(val, "\x00\r\n") {
				m.remote.notice = "Invalid machine name."
				return false
			}
			w.machineName = val
			w.nameCustomized = true
		}
	case remoteFieldState:
		if val != "" && !validRemotePath(val) {
			m.remote.notice = "State directory must be an absolute path."
			return false
		}
		w.stateDir = val
	case remoteFieldBinary:
		if val != "" && !validRemotePath(val) {
			m.remote.notice = "Harbor binary path must be an absolute path."
			return false
		}
		w.customBinary = val
		if val != "" {
			w.harborMode = remoteInstallNone
			w.harborCustom = true
		}
	case remoteFieldVersion:
		if val != "" {
			if err := validateReleaseTag(val); err != nil {
				m.remote.notice = err.Error()
				return false
			}
		}
		w.releaseTag = val
	}
	m.remote.notice = ""
	w.editingField = ""
	w.editInput.Blur()
	return true
}

func (m *harborModel) beginWizardSetup() tea.Cmd {
	svc := m.remoteService()
	if svc == nil {
		m.remote.notice = "Remote machine service is unavailable."
		return nil
	}
	w := &m.remote.wizard
	name := strings.TrimSpace(w.machineName)
	if name == "" {
		name = w.targetParsed.DefaultName
	}
	if name == "" || strings.HasPrefix(name, "-") || strings.ContainsAny(name, "\x00\r\n") {
		m.remote.notice = "Machine name is invalid."
		return nil
	}
	binary := strings.TrimSpace(w.customBinary)
	if w.harborMode == remoteInstallNone {
		if binary == "" && w.probe != nil && !w.harborCustom {
			binary = w.probe.HarborPath
		}
		if !validRemotePath(binary) {
			m.remote.notice = "Enter an absolute remote Harbor binary path or choose a download mode."
			return nil
		}
	}
	if w.stateDir != "" && !validRemotePath(w.stateDir) {
		m.remote.notice = "State directory must be an absolute path."
		return nil
	}
	if w.releaseTag != "" {
		if err := validateReleaseTag(w.releaseTag); err != nil {
			m.remote.notice = err.Error()
			return nil
		}
	}

	req := withRemoteSetupCheckpoints(remoteSetupRequest{
		Name:       name,
		Target:     w.targetParsed.Target,
		HarborMode: w.harborMode,
		CLIs:       filterInstallableRemoteCLIs(w.selectedCLIList(), w.probe),
		CLISource:  w.effectiveCLISource(),
		Binary:     binary,
		StateDir:   strings.TrimSpace(w.stateDir),
		Version:    strings.TrimSpace(w.releaseTag),
		Native:     true,
		Probe:      w.probe,
	}, w.checkpoints)
	w.checkpoints = req.Checkpoints
	w.completedHarborPath = req.Checkpoints.HarborPath

	m.cancelRemoteTasks()
	m.remote.setupGen++
	gen := m.remote.setupGen
	ctx, cancel := context.WithCancel(m.remoteParentContext())
	w.setupCancel = cancel
	w.cancelling = false

	w.steps = buildRemoteSetupSteps(req)
	w.running = true
	w.setupOutcome = ""
	w.setupDone = false
	w.setupSkippedCLIs = false
	w.setupErr = ""
	w.setupErrLog = ""
	w.setupErrStepID = ""
	w.setupErrClientID = ""
	w.setupErrIsNetwork = false
	w.setupLog = false
	// Keep progress updates bounded with evict-oldest backpressure so emit never
	// blocks on cancellation or burst updates, while a dedicated capacity-1 done
	// channel guarantees the terminal result is never dropped or leaked.
	stream := &remoteSetupStream{
		steps: make(chan remoteSetupEvent, max(16, 2*len(w.steps))),
		done:  make(chan remoteSetupEvent, 1),
	}
	w.setupStream = stream
	m.remote.notice = ""
	m.scroll = 0
	m.screen = "remote-add-progress"

	go func() {
		defer cancel()
		result, err := svc.RunRemoteSetup(ctx, req, func(step remoteStep) {
			ev := remoteSetupEvent{step: step}
			select {
			case stream.steps <- ev:
			case <-ctx.Done():
			default:
				select {
				case <-stream.steps:
				default:
				}
				select {
				case stream.steps <- ev:
				case <-ctx.Done():
				default:
				}
			}
		})
		stream.done <- remoteSetupEvent{done: true, result: result, err: err}
	}()

	return waitRemoteSetupEventCmd(gen, stream)
}

func waitRemoteSetupEventCmd(gen uint64, stream *remoteSetupStream) tea.Cmd {
	if stream == nil {
		return nil
	}
	return func() tea.Msg {
		select {
		case ev := <-stream.steps:
			return appRemoteSetupEvent{generation: gen, event: ev}
		default:
		}
		select {
		case ev := <-stream.steps:
			return appRemoteSetupEvent{generation: gen, event: ev}
		case ev := <-stream.done:
			return appRemoteSetupEvent{generation: gen, event: ev}
		}
	}
}

func (m *harborModel) applyRemoteStepUpdate(step remoteStep) {
	w := &m.remote.wizard
	for i := range w.steps {
		if w.steps[i].ID == step.ID {
			w.steps[i] = step
			return
		}
	}
	w.steps = append(w.steps, step)
}

func (m harborModel) remotePageInput(msg tea.Msg) (tea.Model, tea.Cmd, bool) {
	// Always process async remote messages even if user switched tabs briefly (guarded by generation).
	switch v := msg.(type) {
	case appRemoteMachinesLoaded:
		if v.generation != m.remote.listGen {
			return m, nil, true
		}
		m.remote.loading = false
		if v.err != nil {
			m.remote.err = v.err.Error()
			return m, nil, true
		}
		m.remote.machines = v.machines
		m.remote.err = ""
		if m.remote.cursor >= len(m.remote.machines) {
			m.remote.cursor = max(0, len(m.remote.machines)-1)
		}
		if len(m.remote.machines) > 0 && m.screen == "remote-list" {
			cmd := m.checkRemoteStatusCmd(v.generation)
			return m, cmd, true
		}
		return m, nil, true

	case appRemoteStatusLoaded:
		if v.generation != m.remote.listGen {
			return m, nil, true
		}
		m.remote.statusBusy = false
		if v.err == nil {
			byID := map[string]remoteMachine{}
			for _, st := range v.statuses {
				byID[st.ID] = st
			}
			for i := range m.remote.machines {
				if st, ok := byID[m.remote.machines[i].ID]; ok {
					m.remote.machines[i].Status = st.Status
					m.remote.machines[i].Error = st.Error
					m.remote.machines[i].Hint = st.Hint
				}
			}
		} else {
			m.remote.notice = v.err.Error()
		}
		return m, nil, true

	case appRemoteActionDone:
		if v.generation != m.remote.actionGen {
			return m, nil, true
		}
		m.remote.busyAction = ""
		if v.err != nil {
			m.remote.notice = v.err.Error()
			if m.screen == "remote-remove" {
				m.screen = "remote-list"
				m.remote.removeTarget = nil
			}
			return m, nil, true
		}
		m.remote.notice = v.message
		if v.action == "remove" {
			m.remote.removeTarget = nil
			if m.screen == "remote-remove" {
				m.screen = "remote-list"
			}
		}
		cmd := m.loadRemoteMachinesCmd()
		return m, cmd, true

	case appRemoteProbeDone:
		if v.generation != m.remote.probeGen {
			return m, nil, true
		}
		m.remote.wizard.probing = false
		m.remote.wizard.probeCancel = nil
		if v.err != nil {
			m.remote.wizard.probeErr = v.err.Error()
			return m, nil, true
		}
		m.applyProbeDefaults(v.result)
		return m, nil, true

	case appRemoteSetupEvent:
		if v.generation != m.remote.setupGen {
			return m, nil, true
		}
		if v.event.done {
			w := &m.remote.wizard
			w.running = false
			w.cancelling = false
			w.setupCancel = nil
			w.setupStream = nil
			result := v.event.result
			w.steps = result.Steps
			w.checkpoints = result.Checkpoints
			w.completedHarborPath = result.Checkpoints.HarborPath
			outcome := result.Outcome
			if outcome == "" {
				switch {
				case v.event.err == nil:
					outcome = remoteSetupSucceeded
				case errors.Is(v.event.err, context.Canceled):
					outcome = remoteSetupCancelled
				default:
					outcome = remoteSetupFailed
				}
			}
			w.setupOutcome = outcome
			w.setupDone = outcome == remoteSetupSucceeded
			w.setupErr = ""
			w.setupErrLog = ""
			w.setupErrStepID = ""
			w.setupErrClientID = ""
			w.setupErrIsNetwork = false
			if outcome == remoteSetupFailed && v.event.err != nil {
				w.setupErr = v.event.err.Error()
				var failure *remoteSetupError
				if errors.As(v.event.err, &failure) {
					w.setupErrStepID = failure.StepID
					w.setupErrClientID = failure.ClientID
					w.setupErrLog = failure.FullLog
					w.setupErrIsNetwork = failure.IsNetwork
				} else {
					w.setupErrLog = w.setupErr
					w.setupErrIsNetwork = classifyRemoteNetworkError(w.setupErr)
				}
			}
			m.scroll = clampScroll(m.scroll, 0, m.remoteScrollLimit())
			return m, nil, true
		}
		m.applyRemoteStepUpdate(v.event.step)
		return m, waitRemoteSetupEventCmd(v.generation, m.remote.wizard.setupStream), true
	}

	if !strings.HasPrefix(m.screen, "remote-") {
		return m, nil, false
	}

	switch v := msg.(type) {
	case tea.MouseMsg:
		return m.remoteMouseInput(toUIMouseEvent(v))
	case tea.KeyPressMsg:
		return m.remoteKeyInput(v)
	}
	return m, nil, false
}

func (m harborModel) remoteScrollLimit() int {
	p, ok := m.remotePage()
	if !ok {
		return 0
	}
	return p.MaxScroll
}

func (m harborModel) remoteMouseInput(v uiMouseEvent) (tea.Model, tea.Cmd, bool) {
	if v.Kind == uiMouseWheel && v.Button == tea.MouseWheelDown {
		switch m.screen {
		case "remote-list":
			rows := m.filteredRemoteMachines()
			m.remote.cursor = min(max(0, len(rows)-1), m.remote.cursor+1)
		case "remote-detail", "remote-add-progress":
			m.scroll = clampScroll(m.scroll, 1, m.remoteScrollLimit())
		case "remote-add-target":
			cands := m.wizardHostCandidates()
			if len(cands) > 0 {
				m.remote.wizard.hostCursor = min(len(cands)-1, m.remote.wizard.hostCursor+1)
			}
		case "remote-add-check":
			if !m.remote.wizard.probing && (m.remote.wizard.probeErr != "" || m.remote.wizard.probe == nil) {
				m.scroll = clampScroll(m.scroll, 1, m.remoteScrollLimit())
				return m, nil, true
			}
			opts := m.wizardCheckOptions()
			if len(opts) > 0 && m.remote.wizard.editingField == "" {
				m.remote.wizard.checkCursor = min(len(opts)-1, m.remote.wizard.checkCursor+1)
			}
		}
		return m, nil, true
	}
	if v.Kind == uiMouseWheel && v.Button == tea.MouseWheelUp {
		switch m.screen {
		case "remote-list":
			m.remote.cursor = max(0, m.remote.cursor-1)
		case "remote-detail", "remote-add-progress":
			m.scroll = clampScroll(m.scroll, -1, m.remoteScrollLimit())
		case "remote-add-target":
			m.remote.wizard.hostCursor = max(0, m.remote.wizard.hostCursor-1)
		case "remote-add-check":
			if !m.remote.wizard.probing && (m.remote.wizard.probeErr != "" || m.remote.wizard.probe == nil) {
				m.scroll = clampScroll(m.scroll, -1, m.remoteScrollLimit())
				return m, nil, true
			}
			if m.remote.wizard.editingField == "" {
				m.remote.wizard.checkCursor = max(0, m.remote.wizard.checkCursor-1)
			}
		}
		return m, nil, true
	}
	p, _ := m.remotePage()
	id := p.target(v.X, v.Y)
	if v.Kind == uiMouseMotion {
		m.uiHover = strings.TrimPrefix(id, "nav:")
		return m, nil, true
	}
	if v.Kind == uiMouseClick && v.Button == tea.MouseLeft && id != "" {
		return m.remoteActivate(id)
	}
	return m, nil, true
}

func (m harborModel) remoteActivate(id string) (tea.Model, tea.Cmd, bool) {
	if strings.HasPrefix(id, "nav:") {
		next, cmd := m.activateSessions(id)
		return next, cmd, true
	}
	switch id {
	case "conn-sub:magpie":
		m.screen = "magpie"
		m.scroll = 0
		m.remote.searching = false
		m.input.Blur()
		return m, m.loadInstances(), true
	case "conn-sub:remote":
		cmd := m.openRemoteMachines()
		return m, cmd, true
	case "search":
		if m.screen == "remote-list" {
			m.remote.searching = true
			m.input.SetValue(m.remote.filter)
			m.input.CursorEnd()
			m.input.Focus()
		}
		return m, nil, true
	}
	if strings.HasPrefix(id, "remote-row:") {
		targetID := strings.TrimPrefix(id, "remote-row:")
		for i, rm := range m.filteredRemoteMachines() {
			if rm.ID == targetID {
				if m.remote.cursor == i && !m.remote.searching {
					return m.remoteKeyInput(uiKey("enter"))
				}
				m.remote.cursor = i
				m.remote.searching = false
				m.input.Blur()
				break
			}
		}
		return m, nil, true
	}
	if strings.HasPrefix(id, "remote-host:") && m.screen == "remote-add-target" {
		cands := m.wizardHostCandidates()
		for i := range cands {
			if fmt.Sprintf("remote-host:%d", i) == id {
				if m.remote.wizard.hostCursor == i {
					return m.remoteKeyInput(uiKey("enter"))
				}
				m.remote.wizard.hostCursor = i
				return m, nil, true
			}
		}
	}
	if strings.HasPrefix(id, "remote-opt:") && m.screen == "remote-add-check" {
		if m.remote.wizard.editingField != "" {
			m.remote.wizard.editingField = ""
			m.remote.wizard.editInput.Blur()
		}
		raw := strings.TrimPrefix(id, "remote-opt:")
		delta := 1
		isArrow := false
		if strings.HasSuffix(raw, ":prev") {
			raw = strings.TrimSuffix(raw, ":prev")
			delta = -1
			isArrow = true
		} else if strings.HasSuffix(raw, ":next") {
			raw = strings.TrimSuffix(raw, ":next")
			delta = 1
			isArrow = true
		}
		opts := m.wizardCheckOptions()
		for i, opt := range opts {
			if opt.ID == raw {
				alreadyFocused := m.remote.wizard.checkCursor == i
				m.remote.wizard.checkCursor = i
				if !alreadyFocused && !isArrow {
					return m, nil, true
				}
				return m.applyWizardCheckOption(opt, delta)
			}
		}
	}
	if strings.HasPrefix(id, "remote-act:") {
		key := strings.TrimPrefix(id, "remote-act:")
		return m.remoteKeyInput(uiKey(key))
	}
	return m, nil, true
}

func (m harborModel) remoteKeyInput(v tea.KeyPressMsg) (tea.Model, tea.Cmd, bool) {
	key := v.String()
	switch m.screen {
	case "remote-list":
		return m.updateRemoteListKey(v, key)
	case "remote-detail":
		if key == "esc" || key == "i" {
			m.screen = "remote-list"
			m.scroll = 0
			return m, nil, true
		}
		if key == "down" || key == "j" {
			m.scroll = clampScroll(m.scroll, 1, m.remoteScrollLimit())
			return m, nil, true
		}
		if key == "up" || key == "k" {
			m.scroll = clampScroll(m.scroll, -1, m.remoteScrollLimit())
			return m, nil, true
		}
		if key == "pgdown" {
			m.scroll = clampScroll(m.scroll, max(1, m.height/2), m.remoteScrollLimit())
			return m, nil, true
		}
		if key == "pgup" {
			m.scroll = clampScroll(m.scroll, -max(1, m.height/2), m.remoteScrollLimit())
			return m, nil, true
		}
		return m, nil, true

	case "remote-remove":
		if key == "esc" {
			m.remote.removeTarget = nil
			m.screen = "remote-list"
			return m, nil, true
		}
		if key == "enter" && m.remote.removeTarget != nil && m.remote.busyAction == "" {
			target := *m.remote.removeTarget
			svc := m.remoteService()
			if svc == nil {
				return m, nil, true
			}
			m.remote.actionGen++
			gen := m.remote.actionGen
			m.remote.busyAction = "Removing " + target.Label + "…"
			return m, func() tea.Msg {
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer cancel()
				err := svc.RemoveRemoteMachine(ctx, target.ID)
				return appRemoteActionDone{
					generation: gen,
					action:     "remove",
					targetID:   target.ID,
					message:    fmt.Sprintf("Removed %q locally. Remote tasks remain running.", target.Label),
					err:        err,
				}
			}, true
		}
		return m, nil, true

	case "remote-add-target":
		return m.updateWizardTargetKey(v, key)
	case "remote-add-check":
		return m.updateWizardCheckKey(v, key)
	case "remote-add-progress":
		return m.updateWizardProgressKey(key)
	}
	return m, nil, false
}

func (m harborModel) updateRemoteListKey(v tea.KeyPressMsg, key string) (tea.Model, tea.Cmd, bool) {
	if m.remote.searching {
		switch key {
		case "esc":
			if m.remote.filter != "" {
				m.remote.filter = ""
				m.input.SetValue("")
				m.remote.cursor = 0
				return m, nil, true
			}
			m.remote.searching = false
			m.input.Blur()
			return m, nil, true
		case "enter":
			m.remote.searching = false
			m.input.Blur()
			return m, nil, true
		default:
			var cmd tea.Cmd
			m.input, cmd = m.input.Update(v)
			m.remote.filter = m.input.Value()
			m.remote.cursor = 0
			return m, cmd, true
		}
	}

	rows := m.filteredRemoteMachines()
	switch key {
	case "esc":
		if m.remote.filter != "" {
			m.remote.filter = ""
			m.remote.cursor = 0
			return m, nil, true
		}
		m.screen = "sessions"
		return m, nil, true
	case "m":
		m.screen = "magpie"
		m.scroll = 0
		return m, m.loadInstances(), true
	case "/":
		m.remote.searching = true
		m.input.SetValue(m.remote.filter)
		m.input.CursorEnd()
		m.input.Focus()
		return m, nil, true
	case "j", "down":
		if len(rows) > 0 {
			m.remote.cursor = min(len(rows)-1, m.remote.cursor+1)
		}
		return m, nil, true
	case "k", "up":
		m.remote.cursor = max(0, m.remote.cursor-1)
		return m, nil, true
	case "a":
		if m.remote.remoteServerHost {
			m.remote.notice = "Manage remote machines from your local Harbor workspace, not inside a remote server popup."
			return m, nil, true
		}
		m.openRemoteAddWizard()
		return m, nil, true
	case "r":
		m.remote.notice = ""
		cmd := m.loadRemoteMachinesCmd()
		return m, cmd, true
	case "i":
		if _, ok := m.selectedRemoteMachine(); ok {
			m.screen = "remote-detail"
			m.scroll = 0
		}
		return m, nil, true
	case "d":
		if rm, ok := m.selectedRemoteMachine(); ok {
			copyRM := rm
			m.remote.removeTarget = &copyRM
			m.screen = "remote-remove"
		}
		return m, nil, true
	case "enter", "c":
		rm, ok := m.selectedRemoteMachine()
		if !ok || m.remote.busyAction != "" {
			return m, nil, true
		}
		svc := m.remoteService()
		if svc == nil {
			return m, nil, true
		}
		m.remote.actionGen++
		gen := m.remote.actionGen
		m.remote.busyAction = "Checking " + rm.Label + "…"
		return m, func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			msg, err := svc.ReconnectRemoteMachine(ctx, rm.ID)
			return appRemoteActionDone{
				generation: gen,
				action:     "reconnect",
				targetID:   rm.ID,
				message:    msg,
				err:        err,
			}
		}, true
	case "q":
		next, cmd := m.update(v)
		return next, cmd, true
	}
	return m, nil, true
}

func (m harborModel) updateWizardTargetKey(v tea.KeyPressMsg, key string) (tea.Model, tea.Cmd, bool) {
	cands := m.wizardHostCandidates()
	switch key {
	case "esc":
		m.input.Blur()
		m.screen = "remote-list"
		m.remote.notice = ""
		if m.remote.wizard.checkpoints.MachineSaved {
			return m, m.loadRemoteMachinesCmd(), true
		}
		return m, nil, true
	case "down":
		if len(cands) > 0 {
			m.remote.wizard.hostCursor = min(len(cands)-1, m.remote.wizard.hostCursor+1)
		}
		return m, nil, true
	case "up":
		m.remote.wizard.hostCursor = max(0, m.remote.wizard.hostCursor-1)
		return m, nil, true
	case "enter":
		chosen := strings.TrimSpace(m.remote.wizard.targetInput)
		if len(cands) > 0 {
			idx := min(max(0, m.remote.wizard.hostCursor), len(cands)-1)
			chosen = cands[idx].Target
		}
		parsed, err := parseSSHTargetInput(chosen, "")
		if err != nil {
			m.remote.notice = err.Error()
			return m, nil, true
		}
		m.remote.notice = ""
		m.remote.wizard.targetInput = chosen
		m.remote.wizard.targetParsed = parsed
		if !m.remote.wizard.nameCustomized || strings.TrimSpace(m.remote.wizard.machineName) == "" {
			m.remote.wizard.machineName = parsed.DefaultName
		}
		cmd := m.beginWizardProbe()
		return m, cmd, true
	default:
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(v)
		m.remote.wizard.targetInput = m.input.Value()
		m.remote.wizard.hostCursor = 0
		m.remote.notice = ""
		return m, cmd, true
	}
}

func (m harborModel) updateWizardCheckKey(v tea.KeyPressMsg, key string) (tea.Model, tea.Cmd, bool) {
	w := &m.remote.wizard
	if w.editingField != "" {
		switch key {
		case "esc":
			w.editingField = ""
			w.editInput.Blur()
			return m, nil, true
		case "enter":
			prevState := w.stateDir
			field := w.editingField
			if !m.commitRemoteFieldEdit() {
				return m, nil, true
			}
			if field == remoteFieldState && w.stateDir != prevState && w.probe != nil && w.probe.HarborPath != "" {
				cmd := m.beginWizardProbe()
				return m, cmd, true
			}
			return m, nil, true
		default:
			var cmd tea.Cmd
			w.editInput, cmd = w.editInput.Update(v)
			return m, cmd, true
		}
	}

	if key == "esc" {
		m.cancelRemoteTasks()
		w.probing = false
		m.screen = "remote-add-target"
		m.input.SetValue(w.targetInput)
		m.input.CursorEnd()
		m.input.Focus()
		m.remote.notice = ""
		return m, nil, true
	}
	if w.probing {
		return m, nil, true
	}
	if key == "r" {
		cmd := m.beginWizardProbe()
		return m, cmd, true
	}
	if w.probeErr != "" || w.probe == nil {
		switch key {
		case "j", "down":
			m.scroll = clampScroll(m.scroll, 1, m.remoteScrollLimit())
		case "k", "up":
			m.scroll = clampScroll(m.scroll, -1, m.remoteScrollLimit())
		case "pgdown":
			m.scroll = clampScroll(m.scroll, max(1, m.height-6), m.remoteScrollLimit())
		case "pgup":
			m.scroll = clampScroll(m.scroll, -max(1, m.height-6), m.remoteScrollLimit())
		}
		return m, nil, true
	}

	opts := m.wizardCheckOptions()
	switch key {
	case "j", "down":
		if len(opts) > 0 {
			w.checkCursor = min(len(opts)-1, w.checkCursor+1)
		}
		return m, nil, true
	case "k", "up":
		w.checkCursor = max(0, w.checkCursor-1)
		return m, nil, true
	case "left", "h":
		if len(opts) > 0 {
			idx := min(max(0, w.checkCursor), len(opts)-1)
			if opts[idx].Stepper {
				return m.applyWizardCheckOption(opts[idx], -1)
			}
		}
		return m, nil, true
	case "right", "l":
		if len(opts) > 0 {
			idx := min(max(0, w.checkCursor), len(opts)-1)
			if opts[idx].Stepper {
				return m.applyWizardCheckOption(opts[idx], 1)
			}
		}
		return m, nil, true
	case "a":
		w.advancedOpen = !w.advancedOpen
		opts = m.wizardCheckOptions()
		if w.checkCursor >= len(opts) {
			w.checkCursor = max(0, len(opts)-1)
		}
		return m, nil, true
	case "n":
		m.startRemoteFieldEdit(remoteFieldName)
		return m, nil, true
	case "ctrl+s":
		cmd := m.beginWizardSetup()
		return m, cmd, true
	case "space":
		if len(opts) > 0 {
			idx := min(max(0, w.checkCursor), len(opts)-1)
			return m.applyWizardCheckOption(opts[idx], 1)
		}
		return m, nil, true
	case "enter":
		if len(opts) == 0 {
			cmd := m.beginWizardSetup()
			return m, cmd, true
		}
		idx := min(max(0, w.checkCursor), len(opts)-1)
		opt := opts[idx]
		switch opt.Kind {
		case "advanced", "harbor-binary", "cli-item", "cli-more", "harbor-mode", "cli-source":
			return m.applyWizardCheckOption(opt, 1)
		}
		cmd := m.beginWizardSetup()
		return m, cmd, true
	}
	return m, nil, true
}

func (m harborModel) applyWizardCheckOption(opt wizardCheckOption, delta int) (tea.Model, tea.Cmd, bool) {
	w := &m.remote.wizard
	switch opt.Kind {
	case "harbor-mode":
		w.cycleHarborMode(delta)
		m.remote.notice = ""
	case "harbor-binary":
		w.harborMode = remoteInstallNone
		w.harborCustom = true
		m.startRemoteFieldEdit(remoteFieldBinary)
	case "cli-source":
		w.cycleCLISource(delta)
		m.remote.notice = ""
	case "cli-item":
		if opt.Installed {
			m.remote.notice = fmt.Sprintf("%s is already installed on this server.", opt.Label)
			return m, nil, true
		}
		if opt.ReadOnly {
			m.remote.notice = fmt.Sprintf("%s must be installed manually on the server.", opt.Label)
			return m, nil, true
		}
		ms := w.resolvedCLISelect()
		next, toggled := ms.ToggleValue(opt.ClientID)
		if toggled {
			w.cliSelect = next
			w.syncSelectedCLIsFromSelect()
		}
		m.remote.notice = ""
	case "cli-more":
		w.moreCLIsOpen = !w.moreCLIsOpen
		opts := m.wizardCheckOptions()
		if w.checkCursor >= len(opts) {
			w.checkCursor = max(0, len(opts)-1)
		}
		m.remote.notice = ""
	case "advanced":
		m.startRemoteFieldEdit(opt.Field)
	}
	return m, nil, true
}

func (w remoteWizardState) setupFailed() bool {
	return w.setupOutcome == remoteSetupFailed || (w.setupOutcome == "" && w.setupErr != "")
}

func (w remoteWizardState) failedOnCLIStep() bool {
	return w.setupFailed() && strings.HasPrefix(w.setupErrStepID, "install-cli:")
}

func (w remoteWizardState) canRetryWithCNMirror() bool {
	if !w.failedOnCLIStep() || w.effectiveCLISource() == remoteInstallCNMirror {
		return false
	}
	spec, ok := findRemoteCLISpec(w.setupErrClientID)
	return !ok || spec.CanCNMirror
}

func (w remoteWizardState) canRetryWithLocalUpload() bool {
	if !w.setupFailed() {
		return false
	}
	if w.failedOnCLIStep() {
		spec, ok := findRemoteCLISpec(w.setupErrClientID)
		return ok && spec.CanLocalUpload && w.effectiveCLISource() != remoteInstallLocalUpload
	}
	if w.setupErrStepID != "install-harbor" {
		return false
	}
	if w.completedHarborPath != "" {
		return false
	}
	return w.harborMode == remoteInstallRemote || w.harborMode == remoteInstallLocalUpload
}

func (w remoteWizardState) canSkipFailedCLIs() bool {
	if !w.checkpoints.MachineSaved {
		return false
	}
	if w.setupOutcome == remoteSetupCancelled {
		return true
	}
	return w.failedOnCLIStep()
}

func (m harborModel) updateWizardProgressKey(key string) (tea.Model, tea.Cmd, bool) {
	w := &m.remote.wizard
	switch key {
	case "down", "j":
		m.scroll = clampScroll(m.scroll, 1, m.remoteScrollLimit())
		return m, nil, true
	case "up", "k":
		m.scroll = clampScroll(m.scroll, -1, m.remoteScrollLimit())
		return m, nil, true
	case "pgdown":
		m.scroll = clampScroll(m.scroll, max(1, m.height/2), m.remoteScrollLimit())
		return m, nil, true
	case "pgup":
		m.scroll = clampScroll(m.scroll, -max(1, m.height/2), m.remoteScrollLimit())
		return m, nil, true
	}
	if w.running {
		if key == "esc" && !w.cancelling {
			// Cancel in-flight context without bumping setupGen yet so the goroutine's
			// final done event reconciles truthfully whether save completed or aborted.
			w.cancelling = true
			if w.setupCancel != nil {
				w.setupCancel()
				w.setupCancel = nil
			}
		}
		return m, nil, true
	}
	if w.setupDone {
		if key == "enter" || key == "esc" {
			savedName := strings.TrimSpace(w.machineName)
			if savedName == "" {
				savedName = w.targetParsed.DefaultName
			}
			cmd := m.openRemoteMachines()
			if w.setupSkippedCLIs {
				m.remote.notice = fmt.Sprintf("Saved %q. Install AI CLIs anytime in CLI clients.", savedName)
			} else {
				m.remote.notice = fmt.Sprintf("Saved %q. Select it in Herdr's machine sidebar.", savedName)
			}
			m.selectRemoteMachineByLabel(savedName)
			return m, cmd, true
		}
		return m, nil, true
	}
	switch key {
	case "d":
		if w.canSkipFailedCLIs() {
			w.setupOutcome = remoteSetupSucceeded
			w.setupErr = ""
			w.setupErrLog = ""
			w.setupDone = true
			w.setupLog = false
			skippedAny := false
			for i := range w.steps {
				if strings.HasPrefix(w.steps[i].ID, "install-cli:") && w.steps[i].State != remoteStepDone {
					w.steps[i].State = remoteStepSkipped
					w.steps[i].Detail = "skipped"
					skippedAny = true
				}
			}
			w.setupSkippedCLIs = skippedAny
			m.scroll = 0
		}
		return m, nil, true
	case "esc":
		m.screen = "remote-add-check"
		m.scroll = 0
		return m, nil, true
	case "l", "i":
		if strings.TrimSpace(w.setupErrLog) != "" {
			w.setupLog = !w.setupLog
			m.scroll = clampScroll(m.scroll, 0, m.remoteScrollLimit())
		}
		return m, nil, true
	case "r":
		cmd := m.beginWizardSetup()
		return m, cmd, true
	case "m":
		if w.canRetryWithCNMirror() {
			w.cliSource = remoteInstallCNMirror
			cmd := m.beginWizardSetup()
			return m, cmd, true
		}
		return m, nil, true
	case "s":
		if w.failedOnCLIStep() {
			// Flip ONLY CLI transfer mode without re-running already-installed Harbor.
			if w.effectiveCLISource() == remoteInstallLocalUpload {
				w.cliSource = remoteInstallRemote
			} else if w.canRetryWithLocalUpload() {
				w.cliSource = remoteInstallLocalUpload
			} else {
				return m, nil, true
			}
			cmd := m.beginWizardSetup()
			return m, cmd, true
		}
		// Harbor transfer mode switch (remote <-> local-upload) only when Harbor install itself failed.
		if !w.canRetryWithLocalUpload() {
			return m, nil, true
		}
		if w.harborMode == remoteInstallRemote {
			w.harborMode = remoteInstallLocalUpload
		} else if w.harborMode == remoteInstallLocalUpload {
			w.harborMode = remoteInstallRemote
		} else {
			return m, nil, true
		}
		cmd := m.beginWizardSetup()
		return m, cmd, true
	}
	return m, nil, true
}
