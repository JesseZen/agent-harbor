package main

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// Render the 2-item sub-view bar directly under the main tabs on Connections.
func (p *uiPage) connectionsSubBar(active, hover string) {
	magpieLabel, remoteLabel := "Magpie gateways", "Remote machines"
	if p.Width < 68 {
		magpieLabel, remoteLabel = "Gateways", "Remote"
	}
	items := []struct {
		id, label string
	}{
		{"magpie", magpieLabel},
		{"remote", remoteLabel},
	}
	y := len(p.Lines)
	x := 1
	line := ""
	for i, item := range items {
		if i > 0 {
			sep := "  "
			line += sep
			x += len(sep)
		}
		text := " " + item.label + " "
		if active == item.id && colorOff() {
			text = "[" + item.label + "]"
		}
		st := fg("muted")
		if active == item.id {
			st = fg("brand").Bold(true).Underline(true)
		} else if hover == "conn-sub:"+item.id {
			st = fg("text").Underline(true)
		}
		w := ansi.StringWidth(text)
		line += paint(st, text)
		p.hit("conn-sub:"+item.id, x, y, w, 1)
		x += w
	}
	p.line(line)
}

func remoteStatusGlyph(status string, enabled bool) (glyph, label, role string) {
	norm := strings.ToLower(strings.TrimSpace(status))
	if !enabled || norm == "disabled" {
		if asciiUI() {
			return "o", "Disabled", "muted"
		}
		return "○", "Disabled", "muted"
	}
	switch norm {
	case "reachable", "online":
		if asciiUI() {
			return "*", "Online", "ok"
		}
		return "●", "Online", "ok"
	case "auth required", "auth_required", "auth_failed":
		return "!", "Auth required", "warn"
	case "unreachable", "error":
		return "!", "Unreachable", "bad"
	default:
		if asciiUI() {
			return "o", "Saved", "muted"
		}
		return "○", "Saved", "muted"
	}
}

func (m harborModel) remotePage() (uiPage, bool) {
	if !strings.HasPrefix(m.screen, "remote-") {
		return uiPage{}, false
	}
	switch m.screen {
	case "remote-list":
		return m.remoteListPage(), true
	case "remote-detail":
		return m.remoteDetailPage(), true
	case "remote-remove":
		return m.remoteRemovePage(), true
	case "remote-add-target":
		return m.remoteWizardTargetPage(), true
	case "remote-add-check":
		return m.remoteWizardCheckPage(), true
	case "remote-add-progress":
		return m.remoteWizardProgressPage(), true
	}
	return uiPage{}, false
}

func (m harborModel) remoteListActions() []uiAction {
	addDisabled := ""
	if m.remote.remoteServerHost {
		addDisabled = "Manage remote machines from your local Harbor workspace"
	}
	actions := []uiAction{{ID: "remote-act:a", Label: "Add", Key: "a", Primary: true, Disabled: addDisabled}}
	if _, ok := m.selectedRemoteMachine(); ok {
		actions = append(actions,
			uiAction{ID: "remote-act:enter", Label: "Check", Key: "enter"},
			uiAction{ID: "remote-act:i", Label: "Details", Key: "i"},
			uiAction{ID: "remote-act:d", Label: "Remove", Key: "d"},
		)
	}
	actions = append(actions,
		uiAction{ID: "remote-act:r", Label: "Refresh", Key: "r"},
		uiAction{ID: "remote-act:m", Label: "Gateways", Key: "m"},
	)
	return actions
}

func remoteListColumnsSpec() uiColumnsSpec {
	return uiColumnsSpec{
		MinWidth:    90,
		MinHeight:   10,
		LeftPercent: 42,
		MinLeft:     36,
		MaxLeft:     46,
		MinRight:    24,
	}
}

func (m harborModel) populateRemoteListPane(pane *uiPage, rows []remoteMachine, lineW int, narrowBand bool) int {
	meta := fmt.Sprintf("%d", len(rows))
	if m.remote.statusBusy {
		meta += " · checking"
	}
	if narrowBand {
		uiNarrowGroupBand(pane, "Remote machines", meta)
	} else {
		pane.groupBand("Remote machines", meta)
	}
	pane.PinnedTop = 1

	switch {
	case m.remote.loading && len(m.remote.machines) == 0:
		pane.emptyState("Loading saved remote machines…")
		return 0
	case len(rows) == 0 && m.remote.filter != "":
		pane.emptyState("No remote machines match your filter.")
		return 0
	case len(rows) == 0:
		pane.emptyState("No remote machines saved yet. Press a to add an SSH workspace.")
		return 0
	}

	ellipsis := uiColumnEllipsis()
	cursor := min(max(0, m.remote.cursor), len(rows)-1)
	focusLine := 1
	for i, rm := range rows {
		id := "remote-row:" + rm.ID
		rs := m.rowStyle(id, i == cursor && !m.remote.searching, false)
		glyph, _, role := remoteStatusGlyph(rm.Status, rm.Enabled)
		target := cleanUI(rm.Target)
		targetW := min(ansi.StringWidth(target), max(8, lineW/2))
		target = ansi.Truncate(target, targetW, ellipsis)
		prefix := rs.marker() + glyph + " "
		nameW := max(4, lineW-ansi.StringWidth(prefix)-ansi.StringWidth(target)-2)
		name := ansi.Truncate(cleanUI(rm.Label), nameW, ellipsis)
		pad := strings.Repeat(" ", max(1, lineW-ansi.StringWidth(prefix)-ansi.StringWidth(name)-ansi.StringWidth(target)))
		rowLine := paint(rs.style("text"), rs.marker()) +
			paint(rs.style(role), glyph+" ") +
			paint(rs.style("text"), name) +
			paint(rs.style("muted"), pad+target)
		y := len(pane.Lines)
		if i == cursor {
			focusLine = y
		}
		pane.line(rowLine)
		pane.hit(id, 1, y, lineW, 1)
	}
	return focusLine
}

func (m harborModel) remoteListPage() uiPage {
	p := newUIPage(m.width, m.height)
	p.line(paint(fg("brand"), "🐦 Harbor · Connections"))
	p.tabs("magpie", m.uiHover, m.uiFocus)
	p.connectionsSubBar("remote", m.uiHover)
	p.search(m.remote.filter, "Filter remote machines", m.remote.searching, m.input)

	footer := newUIPage(m.width, m.height)
	if m.remote.searching {
		footer.Hint = "Type search · ↵ list · ⎋ clear/back"
	} else {
		footer.shortcuts(m.remoteListActions(), m.uiFocus)
		footer.Hint = "↑↓/jk select · " + tabHint + " · / search · ? help"
	}
	footerBar := footer.shortcutBar()

	statusLine := ""
	statusRole := "value"
	if m.remote.busyAction != "" {
		statusLine = m.remote.busyAction
		statusRole = "brand"
	} else if m.remote.err != "" {
		statusLine = m.remote.err
		statusRole = "bad"
	} else if m.remote.notice != "" {
		statusLine = m.remote.notice
		statusRole = "value"
	}

	rows := m.filteredRemoteMachines()
	selected, hasSel := m.selectedRemoteMachine()
	narrowSummary := ""
	headerLines := len(p.Lines)
	extraLines := 0
	if statusLine != "" {
		extraLines++
	}
	available := max(1, m.height-len(footerBar.Lines)-headerLines-extraLines)
	layout := resolveUIColumnLayout(p.Width, available, remoteListColumnsSpec())

	if !layout.Split && hasSel {
		_, label, _ := remoteStatusGlyph(selected.Status, selected.Enabled)
		if m.remote.statusBusy && selected.Status == "" {
			label = "Checking…"
		}
		narrowSummary = fmt.Sprintf("%s · %s · Select in Herdr sidebar", cleanUI(selected.Label), label)
		available = max(1, available-1)
		layout = resolveUIColumnLayout(p.Width, available, remoteListColumnsSpec())
	}

	if layout.Split {
		left, right := layout.newPanes()
		leftOverflows := len(rows) > max(1, available-1)
		rowW := layout.LeftWidth
		if leftOverflows {
			rowW = max(1, layout.LeftWidth-2)
		}
		focusLine := m.populateRemoteListPane(&left, rows, rowW, false)
		if leftOverflows {
			left = windowSplitLeftWithRail(left, layout.LeftWidth, available, focusLine)
			focusLine = 0
		}
		m.renderRemoteDetailPane(&right, selected, hasSel)
		p.columns(left, right, uiColumnsOptions{
			Height:    available,
			LeftFocus: focusLine,
		})
	} else {
		narrow := layout.newSinglePane()
		overflows := len(rows) > max(1, available-1)
		rowW := max(1, p.Width-2)
		if overflows {
			rowW = uiNarrowSafeWidth(p.Width)
		}
		focusLine := m.populateRemoteListPane(&narrow, rows, rowW, overflows)
		p.singleColumn(narrow, uiSingleColumnOptions{
			Height: available,
			Focus:  focusLine,
		})
		if narrowSummary != "" {
			p.line(paint(fg("muted"), narrowSummary))
		}
	}

	if statusLine != "" {
		p.line(paint(fg(statusRole), cleanUI(statusLine)))
	}
	return p.dockFooter(footerBar, m.height, 0)
}

func windowSplitLeftWithRail(left uiPage, leftWidth, height, focus int) uiPage {
	pinned := min(max(0, left.PinnedTop), min(len(left.Lines), max(0, height-1)))
	bodyLines := left.Lines[pinned:]
	bodyAvail := max(1, height-pinned)
	start := max(0, min(max(0, focus-pinned)-bodyAvail+1, max(0, len(bodyLines)-bodyAvail)))

	win := newUIPage(leftWidth+1, height)
	win.PinnedTop = pinned
	win.Lines = append(win.Lines, left.Lines[:pinned]...)
	win.Lines = append(win.Lines, bodyLines[start:min(len(bodyLines), start+bodyAvail)]...)
	for len(win.Lines) < height {
		win.line("")
	}
	for _, r := range left.Hits {
		if r.Y < pinned {
			if r.Y >= 0 && r.Y+r.H <= pinned {
				win.Hits = append(win.Hits, r)
			}
			continue
		}
		r.Y -= start
		if r.Y >= pinned && r.Y+r.H <= height {
			win.Hits = append(win.Hits, r)
		}
	}
	win.scrollRail(pinned, bodyAvail, len(bodyLines), start)
	win.Width = left.Width
	return win
}

func renderDetailKV(p *uiPage, label, value string, col int) {
	key := cleanUI(label)
	pad := strings.Repeat(" ", max(2, col-ansi.StringWidth(key)))
	avail := max(4, p.Width-2-ansi.StringWidth(key)-len(pad))
	val := ansi.Truncate(cleanUI(value), avail, "…")
	p.line(paint(fg("muted"), key+pad) + paint(fg("value"), val))
}

func (m harborModel) renderRemoteDetailPane(right *uiPage, rm remoteMachine, ok bool) {
	if !ok {
		right.line(paint(fg("section"), "Remote SSH workspaces"))
		right.line("")
		if m.remote.remoteServerHost {
			for _, line := range strings.Split(ansi.Wrap("This popup belongs to a remote server workspace. Add or manage sidebar machines from your local Harbor workspace.", max(12, right.Width-2), ""), "\n") {
				right.line(paint(fg("warn"), line))
			}
			return
		}
		for _, line := range strings.Split(ansi.Wrap("Connect a Linux or macOS server over OpenSSH. Harbor can reuse an existing installation or deploy Harbor and optional AI CLIs automatically.", max(12, right.Width-2), ""), "\n") {
			right.line(paint(fg("muted"), line))
		}
		right.line("")
		right.line(paint(fg("value"), "Press a to start the 3-step setup wizard."))
		return
	}
	glyph, label, role := remoteStatusGlyph(rm.Status, rm.Enabled)
	if m.remote.statusBusy && rm.Status == "" {
		label = "Checking…"
	}
	right.line(paint(fg("text").Bold(true), cleanUI(rm.Label)) + "  " + paint(fg(role), glyph+" "+label))
	renderDetailKV(right, "SSH target", rm.Target, 14)
	renderDetailKV(right, "Session", orUnknown(rm.Session), 14)
	renderDetailKV(right, "Profile ID", orUnknown(rm.ID), 14)
	if rm.RemoteExecutable != "" {
		renderDetailKV(right, "Executable", rm.RemoteExecutable, 14)
	}
	if rm.Error != "" {
		right.line("")
		for _, w := range strings.Split(ansi.Wrap("Error: "+cleanUI(rm.Error), max(12, right.Width-2), ""), "\n") {
			right.line(paint(fg("bad"), w))
		}
		if isSSHHostKeyError(rm.Error) {
			hint := cleanUI(rm.Hint)
			if hint == "" {
				hint = cleanUI(sshHostKeyRecoveryHint(rm.Target, rm.Error, sshHostKeyConfig{}))
			}
			right.line("")
			for _, w := range strings.Split(ansi.Wrap(hint, max(12, right.Width-2), ""), "\n") {
				right.line(paint(fg("warn"), w))
			}
		}
	}
	right.line("")
	for _, w := range strings.Split(ansi.Wrap(fmt.Sprintf("Select %q in Herdr's machine sidebar to open its Harbor popup, files and sessions.", rm.Label), max(12, right.Width-2), ""), "\n") {
		right.line(paint(fg("muted"), w))
	}
	for _, w := range strings.Split(ansi.Wrap("Disconnecting or removing leaves remote tasks running.", max(12, right.Width-2), ""), "\n") {
		right.line(paint(fg("muted"), w))
	}
}

func (m harborModel) remoteDetailPage() uiPage {
	p := newUIPage(m.width, 10000)
	p.title("Connections › Remote machine details")
	p.PinnedTop = 1
	rm, ok := m.selectedRemoteMachine()
	if !ok {
		p.emptyState("No remote machine selected.")
	} else {
		m.renderRemoteDetailPane(&p, rm, true)
	}
	footer := newUIPage(m.width, m.height)
	footer.shortcuts([]uiAction{{ID: "remote-act:esc", Label: "Back", Key: "esc"}}, m.uiFocus)
	footer.Hint = scrollHint
	return p.withViewportFooter(footer, m.height, m.scroll)
}

func (m harborModel) remoteRemovePage() uiPage {
	p := newUIPage(m.width, m.height)
	p.title("Connections › Remove remote machine")
	p.PinnedTop = 1
	if rm := m.remote.removeTarget; rm != nil {
		uiNarrowGroupBand(&p, "Confirm local profile removal", "")
		uiReadOnlyKV(&p, "Machine", rm.Label, 16)
		uiReadOnlyKV(&p, "SSH target", rm.Target, 16)
		uiReadOnlyKV(&p, "Profile ID", rm.ID, 16)
		p.line("")
		uiWrapRoleLines(&p, "Removing disconnects this saved machine from Herdr on your laptop. Remote server processes, sessions and files keep running untouched.", "muted")
	}
	footer := newUIPage(m.width, m.height)
	footer.shortcuts([]uiAction{
		{ID: "remote-act:enter", Label: "Remove machine", Key: "enter", Primary: true},
		{ID: "remote-act:esc", Label: "Cancel", Key: "esc"},
	}, m.uiFocus)
	return p.withViewportFooter(footer, m.height, 0)
}

func (m harborModel) wizardStepHeader(step int) string {
	steps := []string{"1 Target", "2 Check & setup", "3 Connect"}
	parts := make([]string, len(steps))
	for i, s := range steps {
		if i+1 == step {
			parts[i] = paint(fg("brand").Bold(true), s)
		} else if i+1 < step {
			parts[i] = paint(fg("ok"), s)
		} else {
			parts[i] = paint(fg("muted"), s)
		}
	}
	sep := paint(fg("muted"), " › ")
	if asciiUI() {
		sep = paint(fg("muted"), " > ")
	}
	return strings.Join(parts, sep)
}

func remoteTargetColumnsSpec() uiColumnsSpec {
	return uiColumnsSpec{
		MinWidth:    90,
		MinHeight:   8,
		LeftPercent: 46,
		MinLeft:     38,
		MaxLeft:     48,
		MinRight:    24,
	}
}

func (m harborModel) populateWizardTargetHostsPane(pane *uiPage, cands []remoteHostCandidate, cursor, lineW int, narrowBand bool) int {
	if narrowBand {
		uiNarrowGroupBand(pane, "SSH hosts", fmt.Sprintf("%d", len(cands)))
	} else {
		pane.groupBand("SSH hosts", fmt.Sprintf("%d", len(cands)))
	}
	pane.PinnedTop = 1
	if len(cands) == 0 {
		pane.emptyState("No ~/.ssh/config hosts found. Type user@host or paste an ssh command above.")
		return 0
	}
	ellipsis := uiColumnEllipsis()
	focusLine := 1
	for i, c := range cands {
		id := fmt.Sprintf("remote-host:%d", i)
		rs := m.rowStyle(id, i == cursor, false)
		label := cleanUI(c.Target)
		if c.IsCustom {
			label = "Use " + label
		}
		prefix := rs.marker()
		nameMax := max(6, lineW*45/100)
		name := ansi.Truncate(label, nameMax, ellipsis)
		briefMax := max(6, lineW-ansi.StringWidth(prefix)-ansi.StringWidth(name)-2)
		brief := ansi.Truncate(cleanUI(c.Summary), briefMax, ellipsis)
		pad := strings.Repeat(" ", max(1, lineW-ansi.StringWidth(prefix)-ansi.StringWidth(name)-ansi.StringWidth(brief)))
		y := len(pane.Lines)
		if i == cursor {
			focusLine = y
		}
		pane.line(paint(rs.style("text"), prefix+name) + paint(rs.style("muted"), pad+brief))
		pane.hit(id, 1, y, lineW, 1)
	}
	return focusLine
}

func (m harborModel) remoteWizardTargetPage() uiPage {
	p := newUIPage(m.width, m.height)
	p.title("Add remote machine")
	p.line(m.wizardStepHeader(1))
	p.search(m.remote.wizard.targetInput, "SSH target, user@host[:port], or paste ssh command", true, m.input)

	footer := newUIPage(m.width, m.height)
	footer.shortcuts([]uiAction{
		{ID: "remote-act:enter", Label: "Check server", Key: "enter", Primary: true},
		{ID: "remote-act:esc", Label: "Cancel", Key: "esc"},
	}, m.uiFocus)
	footer.Hint = "Type target · ↑↓ pick ~/.ssh/config host"
	footerBar := footer.shortcutBar()

	headerLines := len(p.Lines)
	extra := 0
	if m.remote.notice != "" {
		extra++
	}
	available := max(1, m.height-len(footerBar.Lines)-headerLines-extra)
	layout := resolveUIColumnLayout(p.Width, available, remoteTargetColumnsSpec())

	cands := m.wizardHostCandidates()
	cursor := 0
	if len(cands) > 0 {
		cursor = min(max(0, m.remote.wizard.hostCursor), len(cands)-1)
	}

	if layout.Split {
		left, right := layout.newPanes()
		leftOverflows := len(cands) > max(1, available-1)
		rowW := layout.LeftWidth
		if leftOverflows {
			rowW = max(1, layout.LeftWidth-2)
		}
		focusLine := m.populateWizardTargetHostsPane(&left, cands, cursor, rowW, false)
		if leftOverflows {
			left = windowSplitLeftWithRail(left, layout.LeftWidth, available, focusLine)
			focusLine = 0
		}
		rightTextW := max(12, layout.RightTextWidth())
		right.line(paint(fg("section"), "Connection preview"))
		var previewTarget string
		var matched *sshConfigHost
		if len(cands) > 0 {
			previewTarget = cands[cursor].Target
			matched = cands[cursor].Host
		} else {
			previewTarget = strings.TrimSpace(m.remote.wizard.targetInput)
		}
		if previewTarget == "" {
			right.line("")
			right.line(paint(fg("muted"), "Pick a host from ~/.ssh/config or type a target:"))
			right.line(paint(fg("value"), "  workbox"))
			right.line(paint(fg("value"), "  dev@10.0.0.8:2222"))
			right.line(paint(fg("value"), "  ssh -p 2222 dev@build.internal"))
		} else if parsed, err := parseSSHTargetInput(previewTarget, ""); err != nil {
			right.line("")
			right.line(paint(fg("bad"), err.Error()))
		} else {
			renderDetailKV(&right, "SSH target", parsed.Target, 14)
			renderDetailKV(&right, "Machine name", parsed.DefaultName, 14)
			if matched != nil {
				if matched.HostName != "" {
					renderDetailKV(&right, "HostName", matched.HostName, 14)
				}
				if matched.User != "" {
					renderDetailKV(&right, "User", matched.User, 14)
				}
				if matched.Port != "" {
					renderDetailKV(&right, "Port", matched.Port, 14)
				}
				if matched.IdentityFile != "" {
					renderDetailKV(&right, "Identity", matched.IdentityFile, 14)
				}
				if matched.ProxyJump != "" {
					renderDetailKV(&right, "ProxyJump", matched.ProxyJump, 14)
				}
				if sshKnownHostsDisabled(matched.UserKnownHostsFile) || sshKnownHostsFirstDisabled(matched.UserKnownHostsFile) {
					right.line("")
					warnMsg := fmt.Sprintf("Warning: UserKnownHostsFile %s skips user known_hosts; strict host-key verification requires a trusted host key.", cleanUI(matched.UserKnownHostsFile))
					for _, line := range strings.Split(ansi.Wrap(warnMsg, rightTextW, ""), "\n") {
						right.line(paint(fg("warn"), line))
					}
				} else if sshStrictHostKeyDisabled(matched.StrictHostKeyChecking) {
					right.line("")
					warnMsg := "Warning: StrictHostKeyChecking=no is overridden; host key must be saved in known_hosts."
					for _, line := range strings.Split(ansi.Wrap(warnMsg, rightTextW, ""), "\n") {
						right.line(paint(fg("warn"), line))
					}
				}
			}
		}
		right.line("")
		for _, line := range strings.Split(ansi.Wrap("OpenSSH keys / ~/.ssh/config only (no passwords).", rightTextW, ""), "\n") {
			right.line(paint(fg("muted"), line))
		}
		p.columns(left, right, uiColumnsOptions{
			Height:    available,
			LeftFocus: focusLine,
		})
	} else {
		narrow := layout.newSinglePane()
		overflows := len(cands) > max(1, available-1)
		rowW := max(1, p.Width-2)
		if overflows {
			rowW = uiNarrowSafeWidth(p.Width)
		}
		focusLine := m.populateWizardTargetHostsPane(&narrow, cands, cursor, rowW, overflows)
		p.singleColumn(narrow, uiSingleColumnOptions{
			Height: available,
			Focus:  focusLine,
		})
	}

	if m.remote.notice != "" {
		p.line(paint(fg("bad"), cleanUI(m.remote.notice)))
	}
	return p.dockFooter(footerBar, m.height, 0)
}

func (m harborModel) remoteWizardCheckPage() uiPage {
	w := m.remote.wizard
	p := newUIPage(m.width, m.height)
	p.title("Add remote machine")
	p.line(m.wizardStepHeader(2))

	footer := newUIPage(m.width, m.height)
	if w.probing {
		p.line("")
		p.line(paint(fg("brand"), fmt.Sprintf("Checking SSH access, platform, Harbor and AI CLIs on %s…", cleanUI(w.targetParsed.Target))))
		p.line(paint(fg("muted"), "Non-interactive OpenSSH check (BatchMode=yes, StrictHostKeyChecking=yes)."))
		footer.shortcuts([]uiAction{{ID: "remote-act:esc", Label: "Cancel", Key: "esc"}}, m.uiFocus)
		return p.withFooter(footer, m.height, 0)
	}
	if w.probeErr != "" || w.probe == nil {
		p = newUIPage(m.width, 10000)
		p.title("Add remote machine")
		p.line(m.wizardStepHeader(2))
		p.PinnedTop = 2
		p.line("")
		p.line(paint(fg("bad"), "Could not check "+cleanUI(w.targetParsed.Target)))
		p.line("")
		errHead, errGuidance, hasGuidance := strings.Cut(w.probeErr, "\n")
		for _, line := range strings.Split(ansi.Wrap(cleanUI(errHead), max(12, m.width-4), ""), "\n") {
			p.line(paint(fg("text"), line))
		}
		p.line("")
		switch {
		case hasGuidance && strings.TrimSpace(errGuidance) != "":
			role := "muted"
			if isSSHHostKeyError(w.probeErr) {
				role = "warn"
			}
			for _, line := range strings.Split(ansi.Wrap(cleanUI(errGuidance), max(12, m.width-4), ""), "\n") {
				p.line(paint(fg(role), line))
			}
		case isSSHHostKeyError(w.probeErr):
			hint := cleanUI(sshHostKeyRecoveryHint(w.targetParsed.Target, w.probeErr, sshHostKeyConfig{}))
			for _, line := range strings.Split(ansi.Wrap(hint, max(12, m.width-4), ""), "\n") {
				p.line(paint(fg("warn"), line))
			}
		default:
			tip := fmt.Sprintf("Tip: run `ssh %s` once in a terminal to verify host key trust and SSH key auth.", sshShellArg(w.targetParsed.Target))
			for _, line := range strings.Split(ansi.Wrap(tip, max(12, m.width-4), ""), "\n") {
				p.line(paint(fg("muted"), line))
			}
		}
		footer.shortcuts([]uiAction{
			{ID: "remote-act:r", Label: "Retry check", Key: "r", Primary: true},
			{ID: "remote-act:esc", Label: "Back", Key: "esc"},
		}, m.uiFocus)
		footer.Hint = scrollHint
		return p.withFooter(footer, m.height, m.scroll)
	}

	if w.editingField != "" {
		footer.shortcuts([]uiAction{
			{ID: "remote-act:enter", Label: "Apply", Key: "enter", Primary: true},
			{ID: "remote-act:esc", Label: "Cancel edit", Key: "esc"},
		}, m.uiFocus)
	} else {
		advLabel := "Advanced"
		if w.advancedOpen {
			advLabel = "Hide advanced"
		}
		footer.shortcuts([]uiAction{
			{ID: "remote-act:ctrl+s", Label: "Connect", Key: "ctrl+s", Primary: true},
			{ID: "remote-act:n", Label: "Rename", Key: "n"},
			{ID: "remote-act:a", Label: advLabel, Key: "a"},
			{ID: "remote-act:r", Label: "Re-check", Key: "r"},
			{ID: "remote-act:esc", Label: "Back", Key: "esc"},
		}, m.uiFocus)
		footer.Hint = "↑↓ select · ←→ cycle · Space toggle"
	}
	footerBar := footer.shortcutBar()

	headerLines := len(p.Lines)
	extra := 0
	if m.remote.notice != "" {
		extra++
	}
	available := max(1, m.height-len(footerBar.Lines)-headerLines-extra)
	layout := resolveUIColumnLayout(p.Width, available, uiColumnsSpec{
		MinWidth:    90,
		MinHeight:   10,
		LeftPercent: 54,
		MinLeft:     44,
		MaxLeft:     56,
		MinRight:    20,
	})

	// On narrow/short popups (e.g. 60x24 -> 45x15), give the active inline editor
	// its own dedicated body so it is never clipped off-screen below Advanced rows.
	if !layout.Split && w.editingField != "" {
		p.line("")
		p.line(paint(fg("section"), "Edit "+cleanUI(string(w.editingField))))
		for _, boxLine := range strings.Split(textEntry(w.editInput, m.width, "Enter "+string(w.editingField)), "\n") {
			p.line(boxLine)
		}
		p.line(paint(fg("muted"), "Enter applies to this draft · Esc cancels."))
		if m.remote.notice != "" {
			p.line(paint(fg("bad"), cleanUI(m.remote.notice)))
		}
		return p.dockFooter(footerBar, m.height, 0)
	}

	probe := w.probe
	populateCheckLeft := func(left *uiPage, leftW int, narrowBand bool) int {
		band := func(title, meta string) {
			if narrowBand {
				uiNarrowGroupBand(left, title, meta)
			} else {
				left.groupBand(title, meta)
			}
		}
		left.FieldColumn = min(18, max(11, leftW*34/100))

		// Compact Server Check block (all remote-origin strings sanitized via cleanUI).
		okMark, warnMark, dotMark := "✓", "!", "·"
		if asciiUI() {
			okMark, warnMark, dotMark = "+", "!", "."
		}
		band("Server check", cleanUI(probe.OS)+"/"+cleanUI(probe.Arch))
		left.line("  " + paint(fg("ok"), okMark) + " " + paint(fg("text"), "SSH reachable") + "  " + paint(fg("muted"), cleanUI(probe.Target)))
		if probe.HarborPath != "" {
			left.line("  " + paint(fg("ok"), okMark) + " " + paint(fg("text"), "Harbor") + "  " + paint(fg("value"), cleanUI(orUnknown(probe.HarborVersion))))
		} else {
			left.line("  " + paint(fg("warn"), warnMark) + " " + paint(fg("text"), "Harbor") + "  " + paint(fg("warn"), "Not installed"))
		}
		left.line("  " + paint(fg("muted"), dotMark) + " " + paint(fg("text"), "Runtime") + "  " + paint(fg("muted"), cleanUI(remoteProbeRuntimeSummary(probe))))

		cliSelect := w.resolvedCLISelect()
		opts := m.wizardCheckOptions()
		cursor := min(max(0, w.checkCursor), max(0, len(opts)-1))
		focusedLine := 0
		lastGroup := ""
		for i, opt := range opts {
			if opt.Group != lastGroup {
				lastGroup = opt.Group
				switch opt.Group {
				case "harbor":
					band("Harbor", "")
				case "clis":
					band("AI CLIs", cliSelect.CountSummary("optional"))
				case "advanced":
					band("Advanced", "")
				}
			}
			id := "remote-opt:" + opt.ID
			isCur := i == cursor && w.editingField == ""
			y := len(left.Lines)
			if i == cursor {
				focusedLine = y
			}
			switch opt.Kind {
			case "harbor-mode", "harbor-binary", "cli-source", "advanced":
				left.controlRow(uiControlRow{
					ID:         id,
					Label:      opt.Label,
					Value:      opt.Value,
					Cursor:     isCur,
					Hovered:    m.rowHover == id || strings.HasPrefix(m.rowHover, id+":"),
					ActivePane: true,
					Stepper:    opt.Stepper,
					Drill:      opt.Drill,
				})
			case "cli-item":
				left.multiSelectRow(uiMultiSelectRow{
					ID:        id,
					Label:     opt.Label,
					Hint:      opt.Value,
					Checked:   opt.Checked,
					Installed: opt.Installed,
					ReadOnly:  opt.ReadOnly,
					Cursor:    isCur,
					Hovered:   m.rowHover == id,
					RowWidth:  leftW,
				})
			case "cli-more":
				rs := m.rowStyle(id, isCur, false)
				arrow := "▸ "
				if w.moreCLIsOpen {
					arrow = "▾ "
				}
				ellipsis := "…"
				if asciiUI() {
					ellipsis = "."
					arrow = "> "
					if w.moreCLIsOpen {
						arrow = "v "
					}
				}
				marker := rs.marker()
				prefixW := ansi.StringWidth(marker) + ansi.StringWidth(arrow)
				label := cleanUI(opt.Label)
				if asciiUI() {
					label = chromeText(label)
				}
				line := paint(rs.style("text"), marker) + paint(rs.style("section"), arrow+label)
				if opt.Value != "" {
					valText := cleanUI(opt.Value)
					if asciiUI() {
						valText = chromeText(valText)
					}
					rem := leftW - prefixW - ansi.StringWidth(label) - 2
					if rem > 6 {
						line += "  " + paint(rs.style("muted"), ansi.Truncate(valText, rem, ellipsis))
					}
				}
				left.line(line)
				left.hit(id, 1, y, leftW, 1)
			}
		}

		if w.editingField != "" {
			left.line("")
			left.line(paint(fg("section"), "Edit "+string(w.editingField)))
			for _, boxLine := range strings.Split(textEntry(w.editInput, leftW+2, "Enter "+string(w.editingField)), "\n") {
				left.line(boxLine)
			}
			if len(left.Lines) > 0 {
				return len(left.Lines) - 1
			}
		}
		return focusedLine
	}

	if layout.Split {
		left, right := layout.newPanes()
		targetLine := populateCheckLeft(&left, layout.LeftWidth, false)
		rightTextW := max(12, layout.RightTextWidth())
		right.line(paint(fg("section"), "Setup summary"))
		renderDetailKV(&right, "Machine name", orPlaceholder(w.machineName, w.targetParsed.DefaultName), 14)
		renderDetailKV(&right, "SSH target", w.targetParsed.Target, 14)
		renderDetailKV(&right, "Harbor", harborModeSummary(w), 14)
		selNames := w.selectedCLINames()
		if len(selNames) == 0 {
			renderDetailKV(&right, "AI CLIs", "None (install later in CLI clients)", 14)
		} else {
			renderDetailKV(&right, "AI CLIs", strings.Join(selNames, ", "), 14)
			renderDetailKV(&right, "CLI source", remoteCLISourceLabel(w.effectiveCLISource()), 14)
		}
		renderDetailKV(&right, "Client mode", "Server native (--native)", 14)
		if w.stateDir != "" {
			renderDetailKV(&right, "State dir", w.stateDir, 14)
		}
		right.line("")
		for _, line := range strings.Split(ansi.Wrap("Harbor connects and saves the machine first; selected AI CLIs install afterward so download issues never block connecting.", rightTextW, ""), "\n") {
			right.line(paint(fg("muted"), line))
		}
		if len(selNames) > 0 && w.effectiveCLISource() == remoteInstallCNMirror && !probe.HasNPM {
			right.line("")
			for _, line := range strings.Split(ansi.Wrap("Warning: npm was not found on the server. China mirror requires npm; switch to Local upload (Codex) or install Node.js first.", rightTextW, ""), "\n") {
				right.line(paint(fg("warn"), line))
			}
		} else if len(selNames) > 0 && w.effectiveCLISource() == remoteInstallLocalUpload {
			hasNonCodex := false
			for _, id := range w.selectedCLIList() {
				if id != "codex" {
					hasNonCodex = true
					break
				}
			}
			if hasNonCodex {
				right.line("")
				for _, line := range strings.Split(ansi.Wrap("Note: Local upload transfers Codex over SSH; other selected CLIs will install from Official source.", rightTextW, ""), "\n") {
					right.line(paint(fg("warn"), line))
				}
			}
		}
		if probe.CodexStatus != nil && probe.CodexStatus.Warning != "" {
			right.line("")
			for _, line := range strings.Split(ansi.Wrap("Note: "+cleanUI(probe.CodexStatus.Warning), rightTextW, ""), "\n") {
				right.line(paint(fg("warn"), line))
			}
		}
		p.columns(left, right, uiColumnsOptions{
			Height:    available,
			LeftFocus: targetLine,
		})
	} else {
		narrow := layout.newSinglePane()
		narrowW := uiNarrowSafeWidth(p.Width)
		targetLine := populateCheckLeft(&narrow, narrowW, true)
		p.singleColumn(narrow, uiSingleColumnOptions{
			Height: available,
			Focus:  targetLine,
		})
	}

	if m.remote.notice != "" {
		p.line(paint(fg("bad"), cleanUI(m.remote.notice)))
	}
	return p.dockFooter(footerBar, m.height, 0)
}

func remoteProbeRuntimeSummary(p *remoteProbeResult) string {
	if p == nil {
		return "unknown"
	}
	npmPart := "npm missing"
	if p.HasNPM {
		npmPart = "npm ready"
	}
	var found []string
	for _, spec := range remoteWizardCLICatalog() {
		if p.cliIsInstalled(spec.ID) {
			if st := p.cliStatusFor(spec.ID); st != nil && st.Version != "" {
				found = append(found, spec.ID+" "+st.Version)
			} else {
				found = append(found, spec.ID)
			}
		}
	}
	cliPart := "CLIs: none"
	if len(found) > 0 {
		cliPart = "CLIs: " + strings.Join(found, ", ")
	}
	return npmPart + " · " + cliPart
}

func harborModeSummary(w remoteWizardState) string {
	switch w.harborMode {
	case remoteInstallRemote:
		return "Download on server (install.sh)"
	case remoteInstallLocalUpload:
		return "Download locally & upload via SSH"
	default:
		if strings.TrimSpace(w.customBinary) != "" {
			return cleanUI(w.customBinary)
		}
		if w.probe != nil && w.probe.HarborPath != "" && !w.harborCustom {
			return "Reuse " + cleanUI(w.probe.HarborPath)
		}
		return "Custom path"
	}
}

func remoteStepGlyph(state remoteStepState) (glyph, role string, bold bool) {
	switch state {
	case remoteStepDone:
		if asciiUI() {
			return "+", "ok", false
		}
		return "✓", "ok", false
	case remoteStepRunning:
		if asciiUI() {
			return "*", "brand", true
		}
		return "●", "brand", true
	case remoteStepCancelled:
		if asciiUI() {
			return "x", "warn", false
		}
		return "×", "warn", false
	case remoteStepSkipped:
		return "-", "muted", false
	case remoteStepFailed:
		return "!", "bad", false
	default:
		if asciiUI() {
			return "o", "muted", false
		}
		return "○", "muted", false
	}
}

func renderRemoteStepLine(st remoteStep, lineW int) string {
	glyph, role, bold := remoteStepGlyph(st.State)
	glyphStyle := fg(role)
	if bold {
		glyphStyle = glyphStyle.Bold(true)
	}
	labelStyle := fg("text")
	switch st.State {
	case remoteStepRunning:
		labelStyle = fg("text").Bold(true)
	case remoteStepPending, remoteStepSkipped:
		labelStyle = fg("muted")
	}

	ellipsis := "…"
	if asciiUI() {
		ellipsis = "."
	}
	const prefixW = 4 // "  " + 1-cell glyph + " "
	avail := max(1, lineW-prefixW)
	label := cleanUI(st.Label)
	detail := cleanUI(strings.TrimSpace(st.Detail))
	prefix := "  " + paint(glyphStyle, glyph) + " "

	if detail == "" {
		return prefix + paint(labelStyle, ansi.Truncate(label, avail, ellipsis))
	}

	const gap = 2
	labelW := ansi.StringWidth(label)
	detailW := ansi.StringWidth(detail)
	if labelW+gap+detailW <= avail {
		return prefix + paint(labelStyle, label) + "  " + paint(fg("muted"), detail)
	}

	labelCap := min(labelW, max(16, avail*62/100))
	fittedLabel := ansi.Truncate(label, labelCap, ellipsis)
	rem := avail - ansi.StringWidth(fittedLabel) - gap
	if rem >= 6 {
		fittedDetail := ansi.Truncate(detail, rem, ellipsis)
		return prefix + paint(labelStyle, fittedLabel) + "  " + paint(fg("muted"), fittedDetail)
	}
	return prefix + paint(labelStyle, ansi.Truncate(label, avail, ellipsis))
}

func (m harborModel) remoteWizardProgressPage() uiPage {
	w := m.remote.wizard
	p := newUIPage(m.width, m.height)
	p.title("Add remote machine")
	p.line(m.wizardStepHeader(3))
	p.PinnedTop = 2

	name := orPlaceholder(w.machineName, w.targetParsed.DefaultName)
	targetDesc := cleanUI(name)
	if t := cleanUI(strings.TrimSpace(w.targetParsed.Target)); t != "" && t != targetDesc {
		targetDesc += " (" + t + ")"
	}
	heading := targetDesc
	if w.running {
		heading = "Connecting " + targetDesc
	}
	p.line(paint(fg("section"), heading))

	prog := summarizeRemoteSetupProgress(w.steps)
	barFrac := prog.Fraction
	barRole := "brand"
	switch {
	case w.setupDone || w.setupOutcome == remoteSetupSucceeded:
		barRole = "ok"
		if prog.Total == 0 {
			barFrac = 1
		}
	case w.cancelling || w.setupOutcome == remoteSetupCancelled:
		barRole = "warn"
	case w.setupFailed():
		barRole = "bad"
	}
	barMeta := ""
	if prog.Total > 0 {
		barMeta = fmt.Sprintf("%d/%d", prog.Completed, prog.Total)
	}
	p.progressBar(uiProgressBar{
		Fraction: barFrac,
		Meta:     barMeta,
		Role:     barRole,
	})
	p.line("")

	lineW := max(1, m.width-2)
	if m.width < 90 && m.width > 16 {
		lineW = m.width - 3
	}
	if !w.setupFailed() {
		for _, st := range w.steps {
			p.line(renderRemoteStepLine(st, lineW))
		}
	}

	wrapW := max(12, m.width-4)
	footer := newUIPage(m.width, m.height)
	switch {
	case w.running && w.cancelling:
		p.line("")
		p.line(paint(fg("warn").Bold(true), "Cancelling setup…"))
		footer.shortcuts([]uiAction{{ID: "remote-act:esc", Label: "Cancel", Key: "esc", Disabled: "cancelling"}}, m.uiFocus)

	case w.running:
		p.line("")
		statusText := "Working over SSH…"
		if prog.ActiveStep != nil && strings.TrimSpace(prog.ActiveStep.Label) != "" {
			statusText = cleanUI(prog.ActiveStep.Label) + " · Working over SSH…"
		}
		p.line(paint(fg("muted"), statusText))
		footer.shortcuts([]uiAction{{ID: "remote-act:esc", Label: "Cancel", Key: "esc"}}, m.uiFocus)

	case w.setupDone:
		p.line("")
		if w.setupSkippedCLIs {
			for _, line := range strings.Split(ansi.Wrap(fmt.Sprintf("Saved %q (skipped remaining CLI installs).", cleanUI(name)), wrapW, ""), "\n") {
				p.line(paint(fg("ok").Bold(true), line))
			}
			for _, line := range strings.Split(ansi.Wrap(fmt.Sprintf("Select %q in Herdr's machine sidebar. You can install or configure AI CLIs anytime in CLI clients.", name), wrapW, ""), "\n") {
				p.line(paint(fg("muted"), line))
			}
		} else {
			p.line(paint(fg("ok").Bold(true), fmt.Sprintf("Saved %q.", cleanUI(name))))
			for _, line := range strings.Split(ansi.Wrap(fmt.Sprintf("Select %q in Herdr's machine sidebar to open its remote Harbor workspace.", name), wrapW, ""), "\n") {
				p.line(paint(fg("muted"), line))
			}
		}
		footer.shortcuts([]uiAction{{ID: "remote-act:enter", Label: "Done", Key: "enter", Primary: true}}, m.uiFocus)

	case w.setupOutcome == remoteSetupCancelled:
		p.line("")
		actions := []uiAction{{ID: "remote-act:r", Label: "Retry", Key: "r", Primary: true}}
		if w.checkpoints.MachineSaved {
			for _, line := range strings.Split(ansi.Wrap(fmt.Sprintf("Setup cancelled during CLI install. Saved %q in Herdr.", cleanUI(name)), wrapW, ""), "\n") {
				p.line(paint(fg("warn").Bold(true), line))
			}
			for _, line := range strings.Split(ansi.Wrap("Retry to finish remaining AI CLIs, or press d to skip them and finish.", wrapW, ""), "\n") {
				p.line(paint(fg("muted"), line))
			}
			actions = append(actions, uiAction{ID: "remote-act:d", Label: "Skip CLI & done", Key: "d"})
		} else {
			for _, line := range strings.Split(ansi.Wrap("Setup cancelled. No machine was saved.", wrapW, ""), "\n") {
				p.line(paint(fg("warn").Bold(true), line))
			}
			if w.checkpoints.HarborPath != "" || w.checkpoints.Workspace != nil {
				for _, line := range strings.Split(ansi.Wrap("Completed setup steps will be reused if you retry.", wrapW, ""), "\n") {
					p.line(paint(fg("muted"), line))
				}
			}
		}
		actions = append(actions, uiAction{ID: "remote-act:esc", Label: "Back to setup", Key: "esc"})
		footer.shortcuts(actions, m.uiFocus)
		footer.Hint = scrollHint

	case w.setupFailed():
		reason, _, _ := strings.Cut(w.setupErr, "\n")
		reason, _, _ = strings.Cut(reason, ": exit status")
		if w.setupErrIsNetwork {
			reason = "Network issue during remote setup"
			if cli, ok := findRemoteCLISpec(w.setupErrClientID); ok {
				reason = "Network issue installing " + cli.Name
			}
		}
		uiWrapRoleLines(&p, "Failed: "+firstNonEmpty(reason, "Remote setup"), "bad")
		if w.setupErrIsNetwork {
			tip := ""
			if w.failedOnCLIStep() {
				srcName := "official source"
				switch w.effectiveCLISource() {
				case remoteInstallCNMirror:
					srcName = "China mirror (npmmirror)"
				case remoteInstallLocalUpload:
					srcName = "local upload"
				}
				switch {
				case w.canRetryWithCNMirror() && w.probe != nil && w.probe.HasNPM:
					tip = fmt.Sprintf("Network issue reaching %s. Server has npm — press m to retry via China mirror (npmmirror), or d to skip CLI.", srcName)
				case w.canRetryWithLocalUpload():
					tip = fmt.Sprintf("Network issue reaching %s. Press s to download locally and upload over SSH, or d to skip CLI.", srcName)
				case w.canRetryWithCNMirror():
					tip = fmt.Sprintf("Network issue reaching %s. Try China mirror (m, requires npm) or press d to skip CLI.", srcName)
				default:
					tip = fmt.Sprintf("Network issue via %s. Press d to skip CLI and finish connecting.", srcName)
				}
			} else if w.setupErrStepID == "install-harbor" && w.completedHarborPath == "" && w.harborMode == remoteInstallRemote {
				tip = "Network issue reaching GitHub from server. Press s to download Harbor locally and upload over SSH."
			}
			if tip != "" {
				uiWrapRoleLines(&p, "Tip: "+tip, "text")
			}
		}
		if w.setupLog && strings.TrimSpace(w.setupErrLog) != "" {
			logWrapW := max(12, m.width-6)
			var logLines []string
			for _, rawLine := range strings.Split(strings.ReplaceAll(w.setupErrLog, "\r\n", "\n"), "\n") {
				cleanedLine := strings.TrimSpace(cleanUI(rawLine))
				if cleanedLine == "" {
					continue
				}
				for _, wrapped := range strings.Split(ansi.Wrap(cleanedLine, logWrapW, ""), "\n") {
					logLines = append(logLines, "  "+wrapped)
				}
			}
			if len(logLines) > 0 {
				p.line("")
				p.groupBand("Diagnostic log", fmt.Sprintf("%d lines", len(logLines)))
				for _, logLine := range logLines {
					p.line(paint(fg("muted"), logLine))
				}
			}
		}

		if !w.setupLog {
			p.line("")
			for _, step := range w.steps {
				if step.State == remoteStepFailed {
					step.Detail = ""
				}
				p.line(renderRemoteStepLine(step, lineW))
			}
		}

		actions := []uiAction{}
		hasPrimary := false
		if w.failedOnCLIStep() {
			if w.canRetryWithCNMirror() {
				prim := w.setupErrIsNetwork && (w.probe == nil || w.probe.HasNPM)
				if prim {
					hasPrimary = true
				}
				actions = append(actions, uiAction{ID: "remote-act:m", Label: "China mirror", Key: "m", Primary: prim})
			}
			if w.canRetryWithLocalUpload() {
				prim := !hasPrimary && w.setupErrIsNetwork
				if prim {
					hasPrimary = true
				}
				actions = append(actions, uiAction{ID: "remote-act:s", Label: "Local upload", Key: "s", Primary: prim})
			}
			if w.canSkipFailedCLIs() {
				label := "Skip CLI & done"
				if m.width < 50 {
					label = "Skip CLI"
				}
				actions = append(actions, uiAction{ID: "remote-act:d", Label: label, Key: "d"})
			}
			actions = append(actions, uiAction{ID: "remote-act:r", Label: "Retry", Key: "r", Primary: !hasPrimary})
		} else {
			if w.canRetryWithLocalUpload() {
				switchLabel := "Switch to local upload"
				if w.harborMode == remoteInstallLocalUpload {
					switchLabel = "Switch to server download"
				}
				prim := w.setupErrIsNetwork && w.harborMode == remoteInstallRemote
				if prim {
					hasPrimary = true
				}
				actions = append(actions, uiAction{ID: "remote-act:s", Label: switchLabel, Key: "s", Primary: prim})
			}
			actions = append([]uiAction{{ID: "remote-act:r", Label: "Retry", Key: "r", Primary: !hasPrimary}}, actions...)
		}
		if strings.TrimSpace(w.setupErrLog) != "" {
			logLabel := "Full log"
			if w.setupLog {
				logLabel = "Hide log"
			} else if m.width < 50 {
				logLabel = "Log"
			}
			actions = append(actions, uiAction{ID: "remote-act:i", Label: logLabel, Key: "i"})
		}
		actions = append(actions, uiAction{ID: "remote-act:esc", Label: "Back to setup", Key: "esc"})
		footer.shortcuts(actions, m.uiFocus)
		footer.Hint = scrollHint
	}
	return p.withViewportFooter(footer, m.height, m.scroll)
}
