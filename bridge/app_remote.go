package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
)

type remoteMachineService interface {
	ListRemoteMachines(ctx context.Context) ([]remoteMachine, error)
	CheckRemoteMachinesStatus(ctx context.Context, labelOrID string) ([]remoteMachine, error)
	ReconnectRemoteMachine(ctx context.Context, labelOrID string) (string, error)
	RemoveRemoteMachine(ctx context.Context, profileID string) error
	LoadSSHConfigHosts() []sshConfigHost
	ProbeRemoteHost(ctx context.Context, rawTarget, port, stateDir string) (remoteProbeResult, error)
	RunRemoteSetup(ctx context.Context, req remoteSetupRequest, emit func(remoteStep)) (remoteWorkspace, error)
	IsRemoteServerWorkspace() bool
}

func (harborService) ListRemoteMachines(ctx context.Context) ([]remoteMachine, error) {
	return listRemoteMachines(ctx)
}
func (harborService) CheckRemoteMachinesStatus(ctx context.Context, labelOrID string) ([]remoteMachine, error) {
	return checkRemoteMachinesStatus(ctx, labelOrID)
}
func (harborService) ReconnectRemoteMachine(ctx context.Context, labelOrID string) (string, error) {
	return reconnectRemoteMachine(ctx, labelOrID)
}
func (harborService) RemoveRemoteMachine(ctx context.Context, profileID string) error {
	return removeRemoteMachine(ctx, profileID)
}
func (harborService) LoadSSHConfigHosts() []sshConfigHost {
	return loadSSHConfigHosts("")
}
func (harborService) ProbeRemoteHost(ctx context.Context, rawTarget, port, stateDir string) (remoteProbeResult, error) {
	return probeRemoteHost(ctx, rawTarget, port, stateDir)
}
func (harborService) RunRemoteSetup(ctx context.Context, req remoteSetupRequest, emit func(remoteStep)) (remoteWorkspace, error) {
	return runRemoteSetup(ctx, req, emit)
}
func (harborService) IsRemoteServerWorkspace() bool {
	return isRemoteServerWorkspace()
}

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
	step remoteStep
	done bool
	ws   remoteWorkspace
	err  error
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

	harborMode     remoteInstallMode
	harborCustom   bool
	cliSource      remoteInstallMode
	selectedCLIs   map[string]bool
	moreCLIsOpen   bool
	customBinary   string
	stateDir       string
	releaseTag     string
	advancedOpen   bool
	checkCursor    int
	editingField   remoteWizardField
	editInput      textinput.Model
	nativeConfirm  bool

	setupCancel           context.CancelFunc
	setupEvents           chan remoteSetupEvent
	running               bool
	cancelling            bool
	steps                 []remoteStep
	setupDone             bool
	setupSkippedCLIs      bool
	setupErr              string
	setupErrLog           string
	setupErrStepID        string
	setupErrClientID      string
	setupErrIsNetwork     bool
	setupLog              bool
	savedWS               *remoteWorkspace
	checkpointKey         string
	completedHarborPath   string
	completedWorkspace    *remoteWorkspace
	completedMachineSaved bool
	completedCLIs         map[string]bool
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

func (w remoteWizardState) selectedCLIList() []string {
	if len(w.selectedCLIs) == 0 {
		return nil
	}
	var out []string
	for _, spec := range remoteWizardCLICatalog() {
		if w.selectedCLIs[spec.ID] {
			out = append(out, spec.ID)
		}
	}
	return out
}

func (w remoteWizardState) selectedCLINames() []string {
	var out []string
	for _, spec := range remoteWizardCLICatalog() {
		if w.selectedCLIs[spec.ID] {
			out = append(out, spec.Name)
		}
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

	catalog := remoteWizardCLICatalog()
	secondaryCount := 0
	for _, spec := range catalog {
		if !spec.Primary {
			secondaryCount++
			continue
		}
		opts = append(opts, remoteWizardCLIOption(spec, w, p))
	}
	if secondaryCount > 0 {
		moreLabel := fmt.Sprintf("More CLIs (%d)", secondaryCount)
		moreVal := "Gemini CLI, OpenCode, Pi"
		if w.moreCLIsOpen {
			moreLabel = "Hide more CLIs"
			moreVal = ""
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
				opts = append(opts, remoteWizardCLIOption(spec, w, p))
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

func remoteWizardCLIOption(spec remoteCLIInstallSpec, w remoteWizardState, p *remoteProbeResult) wizardCheckOption {
	installed := p.cliIsInstalled(spec.ID)
	canInstall := spec.CanOfficial || spec.CanCNMirror || spec.CanLocalUpload
	val := ""
	switch {
	case installed:
		if st := p.cliStatusFor(spec.ID); st != nil && st.Version != "" {
			val = "installed · " + st.Version
		} else {
			val = "installed"
		}
	case !canInstall:
		val = "install manually on server"
	default:
		switch {
		case spec.CanLocalUpload && spec.CanCNMirror:
			val = "official / npmmirror / local"
		case spec.CanCNMirror:
			val = "official / npmmirror"
		default:
			val = "official"
		}
	}
	return wizardCheckOption{
		ID:        "cli:toggle:" + spec.ID,
		Group:     "clis",
		Kind:      "cli-item",
		Label:     spec.Name,
		Value:     val,
		Checked:   w.selectedCLIs[spec.ID],
		Installed: installed,
		ReadOnly:  installed || !canInstall,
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
	w.selectedCLIs = map[string]bool{}
	if w.cliSource == "" {
		w.cliSource = remoteInstallRemote
	}
	w.resetSetupCheckpoints()
	w.checkCursor = 0
}

func (w remoteWizardState) setupCheckpointKey(name, binary string) string {
	return strings.Join([]string{
		w.targetParsed.Target,
		strings.TrimSpace(name),
		strings.TrimSpace(w.stateDir),
		string(w.harborMode),
		strings.TrimSpace(binary),
		strings.TrimSpace(w.releaseTag),
	}, "\x00")
}

func (w *remoteWizardState) resetSetupCheckpoints() {
	w.checkpointKey = ""
	w.completedHarborPath = ""
	w.completedWorkspace = nil
	w.completedMachineSaved = false
	w.completedCLIs = map[string]bool{}
	w.setupSkippedCLIs = false
	w.setupErr = ""
	w.setupErrLog = ""
	w.setupErrStepID = ""
	w.setupErrClientID = ""
	w.setupErrIsNetwork = false
	w.setupLog = false
	w.savedWS = nil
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

func (m *harborModel) beginWizardSetup(resume bool) tea.Cmd {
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

	currentKey := w.setupCheckpointKey(name, binary)
	canReuse := w.checkpointKey != "" && w.checkpointKey == currentKey
	if !resume && !canReuse {
		w.resetSetupCheckpoints()
	} else if !canReuse {
		// Upstream inputs (such as harborMode when switching server download <-> local upload)
		// changed on retry; drop Harbor/workspace/save checkpoints that no longer match.
		w.resetSetupCheckpoints()
	}
	w.checkpointKey = currentKey
	effectiveResume := resume || canReuse

	m.cancelRemoteTasks()
	m.remote.setupGen++
	gen := m.remote.setupGen
	ctx, cancel := context.WithCancel(m.remoteParentContext())
	w.setupCancel = cancel
	w.cancelling = false

	var completedCopy map[string]bool
	if effectiveResume && len(w.completedCLIs) > 0 {
		completedCopy = map[string]bool{}
		for k, v := range w.completedCLIs {
			if v {
				completedCopy[k] = true
			}
		}
	}
	var resumeWS *remoteWorkspace
	if effectiveResume && w.completedWorkspace != nil {
		cp := *w.completedWorkspace
		resumeWS = &cp
	}
	resumeHarbor := ""
	if effectiveResume {
		resumeHarbor = w.completedHarborPath
	}

	req := remoteSetupRequest{
		Name:                name,
		Target:              w.targetParsed.Target,
		HarborMode:          w.harborMode,
		CLIs:                w.selectedCLIList(),
		CLISource:           w.effectiveCLISource(),
		Binary:              binary,
		StateDir:            strings.TrimSpace(w.stateDir),
		Version:             strings.TrimSpace(w.releaseTag),
		Native:              true,
		Probe:               w.probe,
		ResumeHarborPath:    resumeHarbor,
		ResumeWorkspace:     resumeWS,
		ResumeMachineSaved:  effectiveResume && w.completedMachineSaved,
		ResumeCompletedCLIs: completedCopy,
	}
	w.steps = buildRemoteSetupSteps(req)
	w.running = true
	w.setupDone = false
	w.setupSkippedCLIs = false
	w.setupErr = ""
	w.setupErrLog = ""
	w.setupErrStepID = ""
	w.setupErrClientID = ""
	w.setupErrIsNetwork = false
	w.setupLog = false
	if !effectiveResume {
		w.savedWS = nil
	}
	ch := make(chan remoteSetupEvent, 32)
	w.setupEvents = ch
	m.remote.notice = ""
	m.scroll = 0
	m.screen = "remote-add-progress"

	go func() {
		defer close(ch)
		ws, err := svc.RunRemoteSetup(ctx, req, func(step remoteStep) {
			ev := remoteSetupEvent{step: step}
			select {
			case ch <- ev:
			default:
				select {
				case ch <- ev:
				case <-ctx.Done():
				}
			}
		})
		select {
		case ch <- remoteSetupEvent{done: true, ws: ws, err: err}:
		default:
		}
	}()

	return waitRemoteSetupEventCmd(gen, ch)
}

func waitRemoteSetupEventCmd(gen uint64, ch <-chan remoteSetupEvent) tea.Cmd {
	if ch == nil {
		return nil
	}
	return func() tea.Msg {
		ev, ok := <-ch
		if !ok {
			return nil
		}
		return appRemoteSetupEvent{generation: gen, event: ev}
	}
}

func (m *harborModel) applyRemoteStepUpdate(step remoteStep) {
	w := &m.remote.wizard
	if step.State == remoteStepDone {
		if step.HarborPath != "" {
			w.completedHarborPath = step.HarborPath
		}
		if step.Workspace != nil && step.Workspace.ID != "" {
			cp := *step.Workspace
			w.completedWorkspace = &cp
			w.savedWS = &cp
		}
		if step.MachineSaved {
			w.completedMachineSaved = true
		}
		if step.ClientID != "" {
			if w.completedCLIs == nil {
				w.completedCLIs = map[string]bool{}
			}
			w.completedCLIs[step.ClientID] = true
		}
	} else if step.State == remoteStepFailed {
		w.setupErrStepID = step.ID
		w.setupErrClientID = step.ClientID
		w.setupErrIsNetwork = step.IsNetwork
		if step.FullLog != "" {
			w.setupErrLog = step.FullLog
		}
	}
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
			wasCancelling := m.remote.wizard.cancelling
			m.remote.wizard.running = false
			m.remote.wizard.cancelling = false
			m.remote.wizard.setupCancel = nil
			m.remote.wizard.setupEvents = nil
			if v.event.ws.ID != "" {
				ws := v.event.ws
				m.remote.wizard.savedWS = &ws
				m.remote.wizard.completedWorkspace = &ws
			}
			if v.event.err != nil {
				var rErr *remoteSetupError
				if errors.As(v.event.err, &rErr) {
					if rErr.StepID != "" {
						m.remote.wizard.setupErrStepID = rErr.StepID
					}
					if rErr.ClientID != "" {
						m.remote.wizard.setupErrClientID = rErr.ClientID
					}
					if rErr.FullLog != "" {
						m.remote.wizard.setupErrLog = rErr.FullLog
					}
					if !wasCancelling {
						m.remote.wizard.setupErrIsNetwork = rErr.IsNetwork
					}
				} else if !wasCancelling {
					if m.remote.wizard.setupErrLog == "" {
						m.remote.wizard.setupErrLog = v.event.err.Error()
					}
					if !m.remote.wizard.setupErrIsNetwork {
						m.remote.wizard.setupErrIsNetwork = classifyRemoteNetworkError(v.event.err.Error())
					}
				}
				if wasCancelling {
					m.remote.wizard.setupErr = "Cancelled by user."
					m.remote.wizard.setupErrIsNetwork = false
				} else {
					m.remote.wizard.setupErr = v.event.err.Error()
				}
				// Reconcile any step left in remoteStepRunning if cancel raced with emit.
				for i := range m.remote.wizard.steps {
					if m.remote.wizard.steps[i].State == remoteStepRunning {
						m.remote.wizard.steps[i].State = remoteStepFailed
						if wasCancelling {
							m.remote.wizard.steps[i].Detail = "cancelled by user"
						} else if m.remote.wizard.steps[i].Detail == "" {
							m.remote.wizard.steps[i].Detail = m.remote.wizard.setupErr
						}
						if m.remote.wizard.setupErrStepID == "" {
							m.remote.wizard.setupErrStepID = m.remote.wizard.steps[i].ID
							m.remote.wizard.setupErrClientID = m.remote.wizard.steps[i].ClientID
						}
					}
				}
				return m, nil, true
			}
			m.remote.wizard.setupDone = true
			m.remote.wizard.completedMachineSaved = true
			return m, nil, true
		}
		m.applyRemoteStepUpdate(v.event.step)
		return m, waitRemoteSetupEventCmd(v.generation, m.remote.wizard.setupEvents), true
	}

	if !strings.HasPrefix(m.screen, "remote-") {
		return m, nil, false
	}

	switch v := msg.(type) {
	case tea.MouseMsg:
		return m.remoteMouseInput(v)
	case tea.KeyMsg:
		return m.remoteKeyInput(v)
	}
	return m, nil, false
}

func (m harborModel) remoteMouseInput(v tea.MouseMsg) (tea.Model, tea.Cmd, bool) {
	if v.Button == tea.MouseButtonWheelDown {
		switch m.screen {
		case "remote-list":
			rows := m.filteredRemoteMachines()
			m.remote.cursor = min(max(0, len(rows)-1), m.remote.cursor+1)
		case "remote-detail", "remote-add-progress":
			m.scroll++
		case "remote-add-target":
			cands := m.wizardHostCandidates()
			if len(cands) > 0 {
				m.remote.wizard.hostCursor = min(len(cands)-1, m.remote.wizard.hostCursor+1)
			}
		case "remote-add-check":
			opts := m.wizardCheckOptions()
			if len(opts) > 0 && m.remote.wizard.editingField == "" {
				m.remote.wizard.checkCursor = min(len(opts)-1, m.remote.wizard.checkCursor+1)
			}
		}
		return m, nil, true
	}
	if v.Button == tea.MouseButtonWheelUp {
		switch m.screen {
		case "remote-list":
			m.remote.cursor = max(0, m.remote.cursor-1)
		case "remote-detail", "remote-add-progress":
			m.scroll = max(0, m.scroll-1)
		case "remote-add-target":
			m.remote.wizard.hostCursor = max(0, m.remote.wizard.hostCursor-1)
		case "remote-add-check":
			if m.remote.wizard.editingField == "" {
				m.remote.wizard.checkCursor = max(0, m.remote.wizard.checkCursor-1)
			}
		}
		return m, nil, true
	}
	p, _ := m.remotePage()
	id := p.target(v.X, v.Y)
	if v.Action == tea.MouseActionMotion {
		m.uiHover = strings.TrimPrefix(id, "nav:")
		return m, nil, true
	}
	if v.Action == tea.MouseActionPress && v.Button == tea.MouseButtonLeft && id != "" {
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

func (m harborModel) remoteKeyInput(v tea.KeyMsg) (tea.Model, tea.Cmd, bool) {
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
			m.scroll++
			return m, nil, true
		}
		if key == "up" || key == "k" {
			m.scroll = max(0, m.scroll-1)
			return m, nil, true
		}
		if key == "pgdown" {
			m.scroll += max(1, m.height/2)
			return m, nil, true
		}
		if key == "pgup" {
			m.scroll = max(0, m.scroll-max(1, m.height/2))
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

func (m harborModel) updateRemoteListKey(v tea.KeyMsg, key string) (tea.Model, tea.Cmd, bool) {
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

func (m harborModel) updateWizardTargetKey(v tea.KeyMsg, key string) (tea.Model, tea.Cmd, bool) {
	cands := m.wizardHostCandidates()
	switch key {
	case "esc":
		m.input.Blur()
		m.screen = "remote-list"
		m.remote.notice = ""
		if m.remote.wizard.completedMachineSaved {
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

func (m harborModel) updateWizardCheckKey(v tea.KeyMsg, key string) (tea.Model, tea.Cmd, bool) {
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
			m.scroll++
		case "k", "up":
			m.scroll = max(0, m.scroll-1)
		case "pgdown":
			m.scroll += max(1, m.height-6)
		case "pgup":
			m.scroll = max(0, m.scroll-max(1, m.height-6))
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
		cmd := m.beginWizardSetup(false)
		return m, cmd, true
	case " ":
		if len(opts) > 0 {
			idx := min(max(0, w.checkCursor), len(opts)-1)
			return m.applyWizardCheckOption(opts[idx], 1)
		}
		return m, nil, true
	case "enter":
		if len(opts) == 0 {
			cmd := m.beginWizardSetup(false)
			return m, cmd, true
		}
		idx := min(max(0, w.checkCursor), len(opts)-1)
		opt := opts[idx]
		switch opt.Kind {
		case "advanced", "harbor-binary", "cli-item", "cli-more", "harbor-mode", "cli-source":
			return m.applyWizardCheckOption(opt, 1)
		}
		cmd := m.beginWizardSetup(false)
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
		if w.selectedCLIs == nil {
			w.selectedCLIs = map[string]bool{}
		}
		if w.selectedCLIs[opt.ClientID] {
			delete(w.selectedCLIs, opt.ClientID)
		} else {
			w.selectedCLIs[opt.ClientID] = true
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

func (w remoteWizardState) failedOnCLIStep() bool {
	return strings.HasPrefix(w.setupErrStepID, "install-cli:")
}

func (w remoteWizardState) canRetryWithCNMirror() bool {
	if !w.failedOnCLIStep() || w.effectiveCLISource() == remoteInstallCNMirror {
		return false
	}
	spec, ok := findRemoteCLISpec(w.setupErrClientID)
	return !ok || spec.CanCNMirror
}

func (w remoteWizardState) canRetryWithLocalUpload() bool {
	if w.failedOnCLIStep() {
		spec, ok := findRemoteCLISpec(w.setupErrClientID)
		return ok && spec.CanLocalUpload && w.effectiveCLISource() != remoteInstallLocalUpload
	}
	if w.setupErrStepID != "" && w.setupErrStepID != "install-harbor" {
		return false
	}
	if w.completedHarborPath != "" {
		return false
	}
	return w.harborMode == remoteInstallRemote || w.harborMode == remoteInstallLocalUpload
}

func (w remoteWizardState) canSkipFailedCLIs() bool {
	return w.failedOnCLIStep() && (w.completedMachineSaved || w.savedWS != nil)
}

func (m harborModel) updateWizardProgressKey(key string) (tea.Model, tea.Cmd, bool) {
	w := &m.remote.wizard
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
	case "down", "j":
		m.scroll++
		return m, nil, true
	case "up", "k":
		m.scroll = max(0, m.scroll-1)
		return m, nil, true
	case "d":
		if w.canSkipFailedCLIs() {
			w.setupErr = ""
			w.setupErrLog = ""
			w.setupDone = true
			w.setupSkippedCLIs = true
			for i := range w.steps {
				if strings.HasPrefix(w.steps[i].ID, "install-cli:") && w.steps[i].State != remoteStepDone {
					w.steps[i].State = remoteStepSkipped
					w.steps[i].Detail = "skipped"
				}
			}
		}
		return m, nil, true
	case "pgdown":
		m.scroll += max(1, m.height/2)
		return m, nil, true
	case "pgup":
		m.scroll = max(0, m.scroll-max(1, m.height/2))
		return m, nil, true
	case "esc":
		m.screen = "remote-add-check"
		m.scroll = 0
		return m, nil, true
	case "l", "i":
		w.setupLog = !w.setupLog
		return m, nil, true
	case "r":
		cmd := m.beginWizardSetup(true)
		return m, cmd, true
	case "m":
		if w.canRetryWithCNMirror() {
			w.cliSource = remoteInstallCNMirror
			cmd := m.beginWizardSetup(true)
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
			cmd := m.beginWizardSetup(true)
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
		cmd := m.beginWizardSetup(true)
		return m, cmd, true
	}
	return m, nil, true
}
