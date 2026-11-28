package main

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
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
	split := m.width >= 90 && available >= 10

	if !split && hasSel {
		_, label, _ := remoteStatusGlyph(selected.Status, selected.Enabled)
		if m.remote.statusBusy && selected.Status == "" {
			label = "Checking…"
		}
		narrowSummary = fmt.Sprintf("%s · %s · Select in Herdr sidebar", cleanUI(selected.Label), label)
		available = max(1, available-1)
	}

	leftW := max(1, m.width-2)
	if split {
		leftW = max(36, min(46, m.width*42/100))
	}
	left := newUIPage(leftW+2, available)
	meta := fmt.Sprintf("%d", len(rows))
	if m.remote.statusBusy {
		meta += " · checking"
	}
	left.groupBand("Remote machines", meta)

	switch {
	case m.remote.loading && len(m.remote.machines) == 0:
		left.emptyState("Loading saved remote machines…")
	case len(rows) == 0 && m.remote.filter != "":
		left.emptyState("No remote machines match your filter.")
	case len(rows) == 0:
		left.emptyState("No remote machines saved yet. Press a to add an SSH workspace.")
	default:
		listCap := max(1, available-1)
		cursor := min(max(0, m.remote.cursor), len(rows)-1)
		start := 0
		if cursor >= listCap {
			start = cursor - listCap + 1
		}
		rail := 0
		if len(rows) > listCap {
			rail = 1
		}
		lineW := max(1, leftW-rail)
		for i := start; i < min(len(rows), start+listCap); i++ {
			rm := rows[i]
			id := "remote-row:" + rm.ID
			rs := m.rowStyle(id, i == cursor && !m.remote.searching, false)
			glyph, _, role := remoteStatusGlyph(rm.Status, rm.Enabled)
			target := cleanUI(rm.Target)
			targetW := min(ansi.StringWidth(target), max(8, lineW/2))
			target = ansi.Truncate(target, targetW, "…")
			prefix := rs.marker() + glyph + " "
			nameW := max(4, lineW-ansi.StringWidth(prefix)-ansi.StringWidth(target)-2)
			name := ansi.Truncate(cleanUI(rm.Label), nameW, "…")
			pad := strings.Repeat(" ", max(1, lineW-ansi.StringWidth(prefix)-ansi.StringWidth(name)-ansi.StringWidth(target)))
			rowLine := paint(rs.style("text"), rs.marker()) +
				paint(rs.style(role), glyph+" ") +
				paint(rs.style("text"), name) +
				paint(rs.style("muted"), pad+target)
			y := len(left.Lines)
			left.line(rowLine)
			left.hit(id, 1, y, lineW, 1)
		}
		if len(rows) > listCap {
			left.scrollRail(1, listCap, len(rows), start)
		}
	}

	if split {
		rightW := max(1, m.width-leftW-5)
		right := newUIPage(rightW+2, available)
		m.renderRemoteDetailPane(&right, selected, hasSel)
		div := paint(fg("border"), " │ ")
		if asciiUI() {
			div = paint(fg("border"), " | ")
		}
		for i := 0; i < available; i++ {
			l := ""
			if i < len(left.Lines) {
				l = left.Lines[i]
			}
			l = ansi.Truncate(l, leftW, "…")
			l += strings.Repeat(" ", max(0, leftW-ansi.StringWidth(l)))
			r := ""
			if i < len(right.Lines) {
				r = right.Lines[i]
			}
			p.line(l + div + r)
		}
		for _, h := range left.Hits {
			p.hit(h.ID, h.X, h.Y+headerLines, h.W, h.H)
		}
	} else {
		for i := 0; i < available; i++ {
			if i < len(left.Lines) {
				p.line(left.Lines[i])
			} else {
				p.line("")
			}
		}
		for _, h := range left.Hits {
			p.hit(h.ID, h.X, h.Y+headerLines, h.W, h.H)
		}
		if narrowSummary != "" {
			p.line(paint(fg("muted"), narrowSummary))
		}
	}

	if statusLine != "" {
		p.line(paint(fg(statusRole), cleanUI(statusLine)))
	}
	return p.dockFooter(footerBar, m.height, 0)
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
		for _, line := range strings.Split(ansi.Wrap("Connect a Linux or macOS server over OpenSSH. Harbor can reuse an existing installation or deploy both Harbor and Codex automatically.", max(12, right.Width-2), ""), "\n") {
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
	return p.withFooter(footer, m.height, m.scroll)
}

func (m harborModel) remoteRemovePage() uiPage {
	p := newUIPage(m.width, 10000)
	p.title("Connections › Remove remote machine")
	p.PinnedTop = 1
	if rm := m.remote.removeTarget; rm != nil {
		p.line(paint(fg("section"), "Confirm local profile removal"))
		p.line("")
		p.FieldColumn = 16
		p.field("", "", "Machine", cleanUI(rm.Label), false, false)
		p.field("", "", "SSH target", cleanUI(rm.Target), false, false)
		p.field("", "", "Profile ID", cleanUI(rm.ID), false, false)
		p.line("")
		for _, w := range strings.Split(ansi.Wrap("Removing disconnects this saved machine from Herdr on your laptop. Remote server processes, sessions and files keep running untouched.", max(12, m.width-4), ""), "\n") {
			p.line(paint(fg("muted"), w))
		}
	}
	footer := newUIPage(m.width, m.height)
	footer.shortcuts([]uiAction{
		{ID: "remote-act:enter", Label: "Remove machine", Key: "enter", Primary: true},
		{ID: "remote-act:esc", Label: "Cancel", Key: "esc"},
	}, m.uiFocus)
	return p.withFooter(footer, m.height, 0)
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
	split := m.width >= 90 && available >= 8

	cands := m.wizardHostCandidates()
	cursor := 0
	if len(cands) > 0 {
		cursor = min(max(0, m.remote.wizard.hostCursor), len(cands)-1)
	}

	leftW := max(1, m.width-2)
	if split {
		leftW = max(38, min(48, m.width*46/100))
	}
	left := newUIPage(leftW+2, available)
	left.groupBand("SSH hosts", fmt.Sprintf("%d", len(cands)))

	if len(cands) == 0 {
		left.emptyState("No ~/.ssh/config hosts found. Type user@host or paste an ssh command above.")
	} else {
		listCap := max(1, available-1)
		start := 0
		if cursor >= listCap {
			start = cursor - listCap + 1
		}
		rail := 0
		if len(cands) > listCap {
			rail = 1
		}
		lineW := max(1, leftW-rail)
		for i := start; i < min(len(cands), start+listCap); i++ {
			c := cands[i]
			id := fmt.Sprintf("remote-host:%d", i)
			rs := m.rowStyle(id, i == cursor, false)
			label := cleanUI(c.Target)
			if c.IsCustom {
				label = "Use " + label
			}
			prefix := rs.marker()
			nameMax := max(6, lineW*45/100)
			name := ansi.Truncate(label, nameMax, "…")
			briefMax := max(6, lineW-ansi.StringWidth(prefix)-ansi.StringWidth(name)-2)
			brief := ansi.Truncate(cleanUI(c.Summary), briefMax, "…")
			pad := strings.Repeat(" ", max(1, lineW-ansi.StringWidth(prefix)-ansi.StringWidth(name)-ansi.StringWidth(brief)))
			y := len(left.Lines)
			left.line(paint(rs.style("text"), prefix+name) + paint(rs.style("muted"), pad+brief))
			left.hit(id, 1, y, lineW, 1)
		}
		if len(cands) > listCap {
			left.scrollRail(1, listCap, len(cands), start)
		}
	}

	if split {
		rightW := max(1, m.width-leftW-5)
		right := newUIPage(rightW+2, available)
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
			}
		}
		right.line("")
		for _, line := range strings.Split(ansi.Wrap("OpenSSH keys / ~/.ssh/config only (no passwords).", max(12, rightW), ""), "\n") {
			right.line(paint(fg("muted"), line))
		}

		div := paint(fg("border"), " │ ")
		if asciiUI() {
			div = paint(fg("border"), " | ")
		}
		for i := 0; i < available; i++ {
			l := ""
			if i < len(left.Lines) {
				l = left.Lines[i]
			}
			l = ansi.Truncate(l, leftW, "…")
			l += strings.Repeat(" ", max(0, leftW-ansi.StringWidth(l)))
			r := ""
			if i < len(right.Lines) {
				r = right.Lines[i]
			}
			p.line(l + div + r)
		}
		for _, h := range left.Hits {
			p.hit(h.ID, h.X, h.Y+headerLines, h.W, h.H)
		}
	} else {
		for i := 0; i < available; i++ {
			if i < len(left.Lines) {
				p.line(left.Lines[i])
			} else {
				p.line("")
			}
		}
		for _, h := range left.Hits {
			p.hit(h.ID, h.X, h.Y+headerLines, h.W, h.H)
		}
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
		p.line(paint(fg("brand"), fmt.Sprintf("Checking SSH access, platform, Harbor and Codex on %s…", cleanUI(w.targetParsed.Target))))
		p.line(paint(fg("muted"), "Non-interactive OpenSSH check (BatchMode=yes)."))
		footer.shortcuts([]uiAction{{ID: "remote-act:esc", Label: "Cancel", Key: "esc"}}, m.uiFocus)
		return p.withFooter(footer, m.height, 0)
	}
	if w.probeErr != "" || w.probe == nil {
		p.line("")
		p.line(paint(fg("bad"), "Could not check "+cleanUI(w.targetParsed.Target)))
		p.line("")
		for _, line := range strings.Split(ansi.Wrap(cleanUI(w.probeErr), max(12, m.width-4), ""), "\n") {
			p.line(paint(fg("text"), line))
		}
		p.line("")
		p.line(paint(fg("muted"), fmt.Sprintf("Tip: run `ssh %s` once in a terminal to verify host key trust and SSH key auth.", w.targetParsed.Target)))
		footer.shortcuts([]uiAction{
			{ID: "remote-act:r", Label: "Retry check", Key: "r", Primary: true},
			{ID: "remote-act:esc", Label: "Back", Key: "esc"},
		}, m.uiFocus)
		return p.withFooter(footer, m.height, 0)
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
		footer.Hint = "↑↓/jk select · ↵ toggle/continue"
	}
	footerBar := footer.shortcutBar()

	headerLines := len(p.Lines)
	extra := 0
	if m.remote.notice != "" {
		extra++
	}
	available := max(1, m.height-len(footerBar.Lines)-headerLines-extra)
	split := m.width >= 90 && available >= 10

	// On narrow/short popups (e.g. 60x24 -> 45x15), give the active inline editor
	// its own dedicated body so it is never clipped off-screen below Advanced rows.
	if !split && w.editingField != "" {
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

	leftW := max(1, m.width-2)
	if split {
		leftW = max(44, min(54, m.width*52/100))
	}
	left := newUIPage(leftW+2, max(available, 30))

	// Compact Server Check block (all remote-origin strings sanitized via cleanUI).
	probe := w.probe
	okMark, warnMark := "✓", "!"
	if asciiUI() {
		okMark, warnMark = "+", "!"
	}
	left.groupBand("Server check", cleanUI(probe.OS)+"/"+cleanUI(probe.Arch))
	left.line("  " + paint(fg("ok"), okMark) + " " + paint(fg("text"), "SSH reachable") + "  " + paint(fg("muted"), cleanUI(probe.Target)))
	if probe.HarborPath != "" {
		left.line("  " + paint(fg("ok"), okMark) + " " + paint(fg("text"), "Harbor") + "  " + paint(fg("value"), cleanUI(orUnknown(probe.HarborVersion))))
	} else {
		left.line("  " + paint(fg("warn"), warnMark) + " " + paint(fg("text"), "Harbor") + "  " + paint(fg("warn"), "Not installed"))
	}
	if probe.CodexStatus != nil {
		compat := normalizeCodexCompatibility(probe.CodexStatus.Compatibility)
		role := "ok"
		mark := okMark
		if compat == "limited" {
			role, mark = "warn", warnMark
		} else if compat != "compatible" {
			role, mark = "bad", warnMark
		}
		summary := compat
		if ver := cleanUI(probe.CodexStatus.Version); ver != "" {
			summary = ver + " (" + compat + ")"
		}
		left.line("  " + paint(fg(role), mark) + " " + paint(fg("text"), "Codex CLI") + "  " + paint(fg(role), cleanUI(summary)))
	} else if probe.CodexPath != "" {
		left.line("  " + paint(fg("ok"), okMark) + " " + paint(fg("text"), "Codex CLI") + "  " + paint(fg("muted"), cleanUI(orUnknown(probe.CodexVersion))+" (verified after Harbor install)"))
	} else {
		left.line("  " + paint(fg("warn"), warnMark) + " " + paint(fg("text"), "Codex CLI") + "  " + paint(fg("warn"), "Not on PATH (checked after Harbor install)"))
	}

	left.groupBand("Setup options", "")
	opts := m.wizardCheckOptions()
	cursor := min(max(0, w.checkCursor), max(0, len(opts)-1))
	focusedLine := 0
	for i, opt := range opts {
		id := "remote-opt:" + opt.ID
		rs := m.rowStyle(id, i == cursor && w.editingField == "", opt.Selected)
		y := len(left.Lines)
		if i == cursor {
			focusedLine = y
		}
		switch opt.Kind {
		case "harbor":
			radio := "○ "
			if opt.Selected {
				radio = "● "
			}
			if asciiUI() {
				radio = "( ) "
				if opt.Selected {
					radio = "(o) "
				}
			}
			prefix := rs.marker() + radio
			labelText := ansi.Truncate(cleanUI(opt.Label), max(8, leftW-ansi.StringWidth(prefix)), "…")
			line := paint(rs.style("text"), prefix+labelText)
			// Only show compact inline value for Reuse (version) or Custom path when set.
			if (opt.ID == "harbor:reuse" || (opt.Field == remoteFieldBinary && strings.TrimSpace(w.customBinary) != "")) &&
				split && leftW-ansi.StringWidth(prefix+labelText) > 10 {
				valW := max(4, leftW-ansi.StringWidth(prefix+labelText)-2)
				line += "  " + paint(rs.style("muted"), ansi.Truncate(cleanUI(opt.Value), valW, "…"))
			}
			left.line(line)
		case "codex", "advanced":
			prefix := rs.marker()
			labelW := 16
			if leftW < 40 {
				labelW = 14
			}
			label := ansi.Truncate(cleanUI(opt.Label), labelW, "…")
			pad := strings.Repeat(" ", max(2, labelW-ansi.StringWidth(label)))
			valW := max(6, leftW-ansi.StringWidth(prefix)-labelW-2)
			left.line(paint(rs.style("text"), prefix+label+pad) + paint(rs.style("value"), ansi.Truncate(cleanUI(opt.Value), valW, "…")))
		}
		left.hit(id, 1, y, leftW, 1)
	}

	if w.editingField != "" {
		left.line("")
		left.line(paint(fg("section"), "Edit "+string(w.editingField)))
		for _, boxLine := range strings.Split(textEntry(w.editInput, leftW+2, "Enter "+string(w.editingField)), "\n") {
			left.line(boxLine)
		}
	}

	if split {
		rightW := max(1, m.width-leftW-5)
		right := newUIPage(rightW+2, available)
		right.line(paint(fg("section"), "Setup summary"))
		renderDetailKV(&right, "Machine name", orPlaceholder(w.machineName, w.targetParsed.DefaultName), 14)
		renderDetailKV(&right, "SSH target", w.targetParsed.Target, 14)
		renderDetailKV(&right, "Harbor", harborModeSummary(w), 14)
		renderDetailKV(&right, "Codex", codexModeLabel(w.codexMode, probe.CodexStatus), 14)
		renderDetailKV(&right, "Client mode", "Server native (--native)", 14)
		if w.stateDir != "" {
			renderDetailKV(&right, "State dir", w.stateDir, 14)
		}
		right.line("")
		for _, line := range strings.Split(ansi.Wrap("Uses the server's own client login and config. Local credentials and history are never copied.", max(12, rightW), ""), "\n") {
			right.line(paint(fg("muted"), line))
		}
		if probe.CodexStatus != nil && probe.CodexStatus.Warning != "" {
			right.line("")
			for _, line := range strings.Split(ansi.Wrap("Note: "+cleanUI(probe.CodexStatus.Warning), max(12, rightW), ""), "\n") {
				right.line(paint(fg("warn"), line))
			}
		}

		// Keep focused row or active editor visible when split left overflows.
		leftStart := 0
		targetLine := focusedLine
		if w.editingField != "" && len(left.Lines) > 0 {
			targetLine = len(left.Lines) - 1
		}
		if targetLine >= available {
			leftStart = targetLine - available + 1
		}
		div := paint(fg("border"), " │ ")
		if asciiUI() {
			div = paint(fg("border"), " | ")
		}
		for i := 0; i < available; i++ {
			l := ""
			if leftStart+i < len(left.Lines) {
				l = left.Lines[leftStart+i]
			}
			l = ansi.Truncate(l, leftW, "…")
			l += strings.Repeat(" ", max(0, leftW-ansi.StringWidth(l)))
			r := ""
			if i < len(right.Lines) {
				r = right.Lines[i]
			}
			p.line(l + div + r)
		}
		for _, h := range left.Hits {
			y := h.Y - leftStart
			if y >= 0 && y < available {
				p.hit(h.ID, h.X, y+headerLines, h.W, h.H)
			}
		}
	} else {
		// Narrow mode: scroll left.Lines to keep focused option visible with a scroll rail.
		start := 0
		if focusedLine >= available {
			start = focusedLine - available + 1
		}
		start = max(0, min(start, max(0, len(left.Lines)-available)))
		end := min(len(left.Lines), start+available)
		for i := start; i < end; i++ {
			p.line(left.Lines[i])
		}
		if len(left.Lines) > available {
			p.scrollRail(headerLines, available, len(left.Lines), start)
		}
		for _, h := range left.Hits {
			y := h.Y - start
			if y >= 0 && y < available {
				p.hit(h.ID, h.X, y+headerLines, h.W, h.H)
			}
		}
	}

	if m.remote.notice != "" {
		p.line(paint(fg("bad"), cleanUI(m.remote.notice)))
	}
	return p.dockFooter(footerBar, m.height, 0)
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
		if w.probe != nil && w.probe.HarborPath != "" {
			return "Reuse " + cleanUI(w.probe.HarborPath)
		}
		return "Custom path"
	}
}

func (m harborModel) remoteWizardProgressPage() uiPage {
	w := m.remote.wizard
	p := newUIPage(m.width, m.height)
	p.title("Add remote machine")
	p.PinnedTop = 1
	p.line(m.wizardStepHeader(3))
	p.line("")

	name := orPlaceholder(w.machineName, w.targetParsed.DefaultName)
	p.line(paint(fg("section"), fmt.Sprintf("Connecting %s (%s)", cleanUI(name), cleanUI(w.targetParsed.Target))))
	p.line("")

	for _, st := range w.steps {
		badge, role := "[ ]", "muted"
		switch st.State {
		case remoteStepRunning:
			badge, role = "[●]", "brand"
			if asciiUI() {
				badge = "[*]"
			}
		case remoteStepDone:
			badge, role = "[✓]", "ok"
			if asciiUI() {
				badge = "[x]"
			}
		case remoteStepFailed:
			badge, role = "[!]", "bad"
		}
		line := "  " + paint(fg(role).Bold(st.State == remoteStepRunning), badge) + " " + paint(fg("text"), cleanUI(st.Label))
		if st.Detail != "" {
			line += "  " + paint(fg("muted"), cleanUI(st.Detail))
		}
		p.line(line)
	}

	footer := newUIPage(m.width, m.height)
	switch {
	case w.running:
		p.line("")
		p.line(paint(fg("muted"), "Working over SSH… Press Esc to cancel."))
		footer.shortcuts([]uiAction{{ID: "remote-act:esc", Label: "Cancel", Key: "esc"}}, m.uiFocus)
	case w.setupDone:
		p.line("")
		p.line(paint(fg("ok").Bold(true), fmt.Sprintf("Saved %q.", cleanUI(name))))
		for _, line := range strings.Split(ansi.Wrap(fmt.Sprintf("Select %q in Herdr's machine sidebar to open its remote Harbor workspace.", name), max(12, m.width-4), ""), "\n") {
			p.line(paint(fg("muted"), line))
		}
		footer.shortcuts([]uiAction{{ID: "remote-act:enter", Label: "Done", Key: "enter", Primary: true}}, m.uiFocus)
	case w.setupErr != "":
		p.line("")
		for _, line := range strings.Split(ansi.Wrap("Failed: "+cleanUI(w.setupErr), max(12, m.width-4), ""), "\n") {
			p.line(paint(fg("bad"), line))
		}
		actions := []uiAction{
			{ID: "remote-act:r", Label: "Retry", Key: "r", Primary: true},
		}
		if w.harborMode == remoteInstallRemote || w.harborMode == remoteInstallLocalUpload || w.codexMode == remoteInstallRemote || w.codexMode == remoteInstallLocalUpload || w.codexMode == remoteInstallAuto {
			switchLabel := "Switch to local upload"
			if w.harborMode == remoteInstallLocalUpload || w.codexMode == remoteInstallLocalUpload {
				switchLabel = "Switch to server download"
			}
			actions = append(actions, uiAction{ID: "remote-act:s", Label: switchLabel, Key: "s"})
		}
		actions = append(actions, uiAction{ID: "remote-act:esc", Label: "Back to setup", Key: "esc"})
		footer.shortcuts(actions, m.uiFocus)
		footer.Hint = scrollHint
	}
	// Ensure lipgloss import stays cleanly used for future style extensions if needed.
	_ = lipgloss.NewStyle
	return p.withFooter(footer, m.height, m.scroll)
}
