package main

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

func (m harborModel) cliPage() (uiPage, bool) {
	if !strings.HasPrefix(m.screen, "cli-") {
		return uiPage{}, false
	}
	switch m.screen {
	case "cli-detail":
		return m.cliDetailPage(), true
	case "cli-confirm-update":
		return m.cliConfirmUpdatePage(), true
	case "cli-set-path":
		return m.cliSetPathPage(), true
	case "cli-updating":
		return m.cliUpdatingPage(), true
	default:
		return m.cliListPage(), true
	}
}

func cliCompatGlyphAndRole(st cliStatus) (string, string, string) {
	switch st.Compatibility {
	case cliCompatCompatible:
		return "●", "ok", "Compatible"
	case cliCompatLimited:
		return "!", "warn", "Limited"
	case cliCompatUnsupported:
		return "!", "bad", "Unsupported"
	default:
		return "○", "muted", "Not installed"
	}
}

func cliSourceDisplay(st cliStatus) string {
	if st.SourceDetail != "" {
		return st.SourceDetail
	}
	if st.Source == "" || st.Source == cliSourceNone {
		return "Not installed"
	}
	return string(st.Source)
}

func cliCapabilitiesSummary(c *cliCapabilities) string {
	if c == nil {
		return ""
	}
	parts := []string{}
	if c.AppServer {
		parts = append(parts, "app-server")
	} else {
		parts = append(parts, "no app-server")
	}
	if c.RemoteSocket {
		parts = append(parts, "--remote")
	} else {
		parts = append(parts, "no --remote")
	}
	if c.NoDaemon {
		parts = append(parts, "--no-daemon")
	} else {
		parts = append(parts, "no --no-daemon")
	}
	return strings.Join(parts, " · ")
}

func formatCLIJobElapsed(job cliUpdateJob) string {
	if job.StartedAt.IsZero() {
		return "00:00"
	}
	end := time.Now()
	if job.FinishedAt != nil && !job.FinishedAt.IsZero() {
		end = *job.FinishedAt
	}
	d := end.Sub(job.StartedAt)
	if d < 0 {
		d = 0
	}
	secs := int(d.Seconds())
	return fmt.Sprintf("%02d:%02d", secs/60, secs%60)
}

func formatCLIJobProgressBadge(job cliUpdateJob) string {
	if job.Percent > 0 {
		return fmt.Sprintf("Updating %d%%", job.Percent)
	}
	return "Updating " + formatCLIJobElapsed(job)
}

func cliColumnsSpec() uiColumnsSpec {
	return uiColumnsSpec{
		MinWidth:    90,
		MinHeight:   8,
		LeftPercent: 42,
		MinLeft:     32,
		MaxLeft:     44,
		MinRight:    24,
	}
}

func (m harborModel) cliStatusLine() string {
	if m.cli.loading && len(m.cli.statuses) > 0 {
		return paint(fg("value"), "Probing installed CLI clients…")
	}
	if m.cli.checking {
		return paint(fg("value"), "Checking upstream release channels…")
	}
	if m.cli.notice != "" {
		role := "value"
		if m.cli.noticeIsErr {
			role = "bad"
		}
		return paint(fg(role), cleanUI(m.cli.notice))
	}
	return ""
}

func (m harborModel) cliListLayout() (uiColumnLayout, int, uiPage) {
	statusLines := 0
	if m.cliStatusLine() != "" {
		statusLines = 1
	}
	splitFooter := m.cliListFooterFor(true)
	splitBar := splitFooter.shortcutBar()
	splitBodyH := max(1, m.height-1-statusLines-len(splitBar.Lines))
	layout := resolveUIColumnLayout(m.width, splitBodyH, cliColumnsSpec())
	if layout.Split {
		return layout, splitBodyH, splitFooter
	}
	narrowFooter := m.cliListFooterFor(false)
	narrowBar := narrowFooter.shortcutBar()
	narrowBottom := statusLines
	if _, ok := m.selectedCLIEntry(); ok {
		narrowBottom++
	}
	narrowBodyH := max(1, m.height-1-narrowBottom-len(narrowBar.Lines))
	return resolveUIColumnLayout(m.width, narrowBodyH, cliColumnsSpec()), narrowBodyH, narrowFooter
}

func (m harborModel) cliIsSplit() bool {
	layout, _, _ := m.cliListLayout()
	return layout.Split
}

func (m harborModel) cliListHint(split bool) string {
	if !split {
		return "↑↓/jk select · ? help"
	}
	if m.cli.rightActive {
		return "↑↓/jk PgUp/PgDn scroll · ⇥ list · ? help"
	}
	return "↑↓/jk select · ⇥ pane · ? help"
}

func (m harborModel) cliListFooter() uiPage {
	return m.cliListFooterFor(m.cliIsSplit())
}

func (m harborModel) cliListFooterFor(split bool) uiPage {
	f := newUIPage(m.width, m.height)
	entry, hasEntry := m.selectedCLIEntry()
	if hasEntry && entry.isToggle {
		toggleLabel := "Show not installed"
		if entry.expanded {
			toggleLabel = "Hide not installed"
		}
		if m.width < 72 {
			if entry.expanded {
				toggleLabel = "Hide"
			} else {
				toggleLabel = "Show"
			}
		}
		checkLabel := "Check updates"
		if m.width < 72 {
			checkLabel = "Check"
		}
		f.shortcuts([]uiAction{
			{ID: "cli:toggle-missing", Key: "Enter", Label: toggleLabel, Primary: true},
			{ID: "cli:check", Key: "c", Label: checkLabel},
			{ID: "cli:refresh", Key: "r", Label: "Refresh"},
			{ID: "cli:esc", Key: "Esc", Label: "Back"},
		}, "")
		f.Hint = m.cliListHint(split)
		return f
	}
	st, hasSel := m.selectedCLIStatus()
	job, hasJob := cliUpdateJob{}, false
	if hasSel {
		job, hasJob = m.cliJobFor(st.ID)
	}
	running := hasJob && job.Status == cliJobStatusRunning

	actions := []uiAction{}
	if hasSel {
		if running {
			watchLabel := "Watch progress"
			if m.width < 72 {
				watchLabel = "Watch"
			}
			actions = append(actions, uiAction{ID: "cli:watch", Key: "Enter", Label: watchLabel, Primary: true})
			if job.TabID != "" {
				actions = append(actions, uiAction{ID: "cli:focus-tab", Key: "f", Label: "Focus tab"})
			}
			actions = append(actions, uiAction{ID: "cli:cancel-job", Key: "x", Label: "Cancel"})
			actions = append(actions, uiAction{ID: "cli:esc", Key: "Esc", Label: "Back"})
			f.shortcuts(actions, "")
			f.Hint = m.cliListHint(split)
			return f
		}

		uLabel := "Update"
		if !st.Installed {
			uLabel = "Install"
		}
		_, planErr := m.cliBuildUpdatePlan(st, st.Source == cliSourceManaged || !st.Installed, m.cli.installSource)
		disabled := ""
		if planErr != nil {
			disabled = "unavailable"
		}
		primaryUpdate := (st.UpdateAvailable || !st.Installed) && planErr == nil
		if split && primaryUpdate {
			actions = append(actions,
				uiAction{ID: "cli:update", Key: "Enter", Label: uLabel, Primary: true},
				uiAction{ID: "cli:detail", Key: "i", Label: "Details"},
			)
		} else {
			actions = append(actions,
				uiAction{ID: "cli:detail", Key: "Enter", Label: "Details"},
				uiAction{ID: "cli:update", Key: "u", Label: uLabel, Disabled: disabled, Primary: st.UpdateAvailable || !st.Installed},
			)
		}
		if hasJob && job.Status == cliJobStatusFailed && job.TabID != "" {
			actions = append(actions, uiAction{ID: "cli:focus-tab", Key: "f", Label: "Focus tab"})
		}
	}
	checkLabel := "Check updates"
	if m.width < 72 {
		checkLabel = "Check"
	}
	actions = append(actions,
		uiAction{ID: "cli:check", Key: "c", Label: checkLabel},
		uiAction{ID: "cli:path", Key: "p", Label: "Set path"},
	)
	if hasSel && st.CustomPath != "" {
		actions = append(actions, uiAction{ID: "cli:clear-path", Key: "x", Label: "Clear path"})
	}
	actions = append(actions,
		uiAction{ID: "cli:refresh", Key: "r", Label: "Refresh"},
		uiAction{ID: "cli:esc", Key: "Esc", Label: "Back"},
	)
	f.shortcuts(actions, "")
	f.Hint = m.cliListHint(split)
	return f
}

func (m harborModel) cliListPage() uiPage {
	p := newUIPage(m.width, m.height)
	p.title("CLI clients")

	layout, bodyH, footer := m.cliListLayout()
	split := layout.Split
	rightActive := m.cli.rightActive && split
	leftActive := !rightActive
	statusLine := m.cliStatusLine()

	bottomLines := []string{}
	if !split {
		if entry, ok := m.selectedCLIEntry(); ok {
			if entry.isToggle {
				hint := fmt.Sprintf("Not installed (%d) · Press Enter to expand", entry.hiddenCount)
				if entry.expanded {
					hint = fmt.Sprintf("Not installed (%d) · Press Enter to collapse", entry.hiddenCount)
				}
				bottomLines = append(bottomLines, paint(fg("muted"), ansi.Truncate(hint, max(1, p.Width-2), "…")))
			} else {
				st := entry.status
				parts := []string{st.Name}
				if job, hasJob := m.cliJobFor(st.ID); hasJob && job.Status == cliJobStatusRunning {
					parts = append(parts, formatCLIJobProgressBadge(job))
					if len(job.LogTail) > 0 {
						parts = append(parts, job.LogTail[len(job.LogTail)-1])
					}
				} else {
					parts = append(parts, cliSourceDisplay(st))
					if st.UpdateAvailable && st.LatestVersion != "" {
						parts = append(parts, "Update "+st.LatestVersion+" available")
					} else if st.Warning != "" {
						parts = append(parts, st.Warning)
					} else if st.Error != "" {
						parts = append(parts, st.Error)
					}
				}
				bottomLines = append(bottomLines, paint(fg("muted"), ansi.Truncate(cleanUI(strings.Join(parts, " · ")), max(1, p.Width-2), "…")))
			}
		}
	}
	if statusLine != "" {
		bottomLines = append(bottomLines, ansi.Truncate(statusLine, max(1, p.Width-2), "…"))
	}

	if len(m.cli.statuses) == 0 {
		if m.cli.loading {
			p.emptyState("Probing installed CLI clients…")
		} else {
			p.emptyState("No CLI clients configured.")
		}
		for _, bl := range bottomLines {
			p.line(bl)
		}
		p.Actions = footer.Actions
		p.Hint = footer.Hint
		return p.finish(0)
	}

	entries := m.cliVisibleEntries()
	installedCount := 0
	for _, st := range m.cli.statuses {
		if st.Installed {
			installedCount++
		}
	}
	rightMaxScroll := 0
	if split {
		left, right := layout.newPanes()
		listCap := max(1, bodyH-1)
		start := max(0, min(m.cli.cursor-listCap+1, max(0, len(entries)-listCap)))
		end := min(len(entries), start+listCap)
		bandTitle := "Installed"
		bandMeta := strconv.Itoa(installedCount)
		if installedCount == 0 {
			bandTitle = "Not installed"
			bandMeta = strconv.Itoa(len(entries))
		} else if len(entries) > listCap {
			bandMeta = fmt.Sprintf("%d–%d/%d", start+1, end, len(entries))
		}
		left.groupBand(bandTitle, bandMeta)
		left.PinnedTop = 1
		for i, entry := range entries[start:end] {
			i += start
			id := entry.hitID()
			y := len(left.Lines)
			if entry.isToggle {
				left.line(m.renderCLIToggleRow(entry, layout.LeftWidth, i == m.cli.cursor, leftActive, m.viewportHovered(uiRect{ID: id, X: 1, Y: len(p.Lines) + y, W: layout.LeftWidth, H: 1})))
			} else {
				left.line(m.renderCLIRow(entry.status, layout.LeftWidth, i == m.cli.cursor, leftActive, m.viewportHovered(uiRect{ID: id, X: 1, Y: len(p.Lines) + y, W: layout.LeftWidth, H: 1})))
			}
			left.hit(id, 1, y, layout.LeftWidth, 1)
		}

		if entry, ok := m.selectedCLIEntry(); ok {
			textW := layout.RightTextWidth()
			if entry.isToggle {
				renderCLITogglePreview(&right, entry, textW, rightActive)
			} else {
				job, hasJob := m.cliJobFor(entry.status.ID)
				m.renderCLIDetailPreview(&right, entry.status, job, hasJob, textW, rightActive)
			}
		}

		res := p.columns(left, right, uiColumnsOptions{
			Height:      bodyH,
			RightScroll: m.cli.previewScroll,
			RightPaneID: "cli-pane:right",
		})
		rightMaxScroll = res.RightMaxScroll
		p.pointerHover = uiRect{X: 1, Y: len(p.Lines) - bodyH + 1, W: layout.LeftWidth, H: bodyH - 1}
	} else {
		narrow := layout.newSinglePane()
		rowW := uiSingleColumnTextWidth(p.Width, len(entries) > bodyH)
		start := clampScroll(m.cli.cursor-bodyH+1, 0, max(0, len(entries)-bodyH))
		p.pointerHover = uiRect{X: 1, Y: len(p.Lines), W: rowW, H: min(bodyH, len(entries))}
		for i, entry := range entries {
			id := entry.hitID()
			y := len(narrow.Lines)
			if entry.isToggle {
				narrow.line(m.renderCLIToggleRow(entry, rowW, i == m.cli.cursor, true, m.viewportHovered(uiRect{ID: id, X: 1, Y: len(p.Lines) + y - start, W: rowW, H: 1})))
			} else {
				narrow.line(m.renderCLIRow(entry.status, rowW, i == m.cli.cursor, true, m.viewportHovered(uiRect{ID: id, X: 1, Y: len(p.Lines) + y - start, W: rowW, H: 1})))
			}
			narrow.hit(id, 1, y, rowW, 1)
		}
		p.singleColumn(narrow, uiSingleColumnOptions{
			Height: bodyH,
			Focus:  m.cli.cursor,
		})
	}

	for _, bl := range bottomLines {
		p.line(bl)
	}
	p.Actions = footer.Actions
	p.Hint = footer.Hint
	out := p.finish(0)
	if split {
		out.MaxScroll = rightMaxScroll
		out.wheel.rightX = 1 + layout.LeftWidth + uiColumnDividerWidth
	}
	return out
}

func (m harborModel) renderCLIToggleRow(entry cliListEntry, width int, cursor, activePane, hovered bool) string {
	glyph := "▸"
	if entry.expanded {
		glyph = "▾"
	}
	if asciiUI() {
		glyph = ">"
		if entry.expanded {
			glyph = "v"
		}
	}
	focused := cursor && activePane
	marker := "  "
	if focused {
		marker = "> "
	}
	role := "value"
	if focused {
		role = "brand"
	} else if cursor {
		role = "section"
	}
	s := fg(role)
	if hovered {
		s = s.Background(lipgloss.Color(harborPalette["selBg"]))
	}
	label := fmt.Sprintf("Not installed (%d)", entry.hiddenCount)
	prefix := marker + glyph + " "
	text := ansi.Truncate(label, max(1, width-ansi.StringWidth(prefix)), "…")
	trail := strings.Repeat(" ", max(0, width-ansi.StringWidth(prefix)-ansi.StringWidth(text)))
	return paint(s, prefix+text+trail)
}

func renderCLITogglePreview(right *uiPage, entry cliListEntry, width int, active bool) {
	title := fmt.Sprintf("Not installed (%d)", entry.hiddenCount)
	right.columnHeader(title, active)
	right.PinnedTop = 1
	right.line("")
	actionHint := "Press Enter to expand and view clients that are not installed on this machine."
	if entry.expanded {
		actionHint = "Press Enter to collapse this section."
	}
	for _, ln := range strings.Split(ansi.Wrap(actionHint, max(12, width), ""), "\n") {
		right.line(paint(fg("value"), ln))
	}
	right.line("")
	for _, ln := range strings.Split(ansi.Wrap("Select any client after expanding to install it (u) or point Harbor to a custom executable path (p).", max(12, width), ""), "\n") {
		right.line(paint(fg("muted"), ln))
	}
}

func (m harborModel) renderCLIRow(st cliStatus, width int, cursor, activePane, hovered bool) string {
	job, hasJob := m.cliJobFor(st.ID)
	running := hasJob && job.Status == cliJobStatusRunning

	glyph, glyphRole, _ := cliCompatGlyphAndRole(st)
	if running {
		glyph = "↻"
		if asciiUI() {
			glyph = "~"
		}
		glyphRole = "title"
	}
	focused := cursor && activePane
	marker := "  "
	if focused {
		marker = "> "
	}
	nameRole := "text"
	if !st.Installed && !running {
		nameRole = "muted"
	}
	if focused {
		nameRole = "brand"
	} else if cursor {
		nameRole = "section"
	}
	styleFor := func(role string) lipgloss.Style {
		s := fg(role)
		if hovered {
			s = s.Background(lipgloss.Color(harborPalette["selBg"]))
		}
		return s
	}

	versionText := "Not installed"
	verRole := "muted"
	updateBadge := ""
	if running {
		versionText = formatCLIJobProgressBadge(job)
		verRole = "title"
	} else {
		if st.Installed {
			if st.Version != "" {
				versionText = st.Version
			} else {
				versionText = "installed"
			}
			verRole = "value"
		} else if st.Error != "" {
			versionText = "Invalid"
			verRole = "bad"
		}
		if st.UpdateAvailable && st.LatestVersion != "" {
			arrow := "↑ "
			if asciiUI() {
				arrow = "^ "
			}
			updateBadge = " " + arrow + st.LatestVersion
		}
	}

	nameCol := min(18, max(15, width*42/100))
	if width < 30 {
		nameCol = min(14, max(10, width/2))
	}
	prefix := marker + glyph + " "
	nameStr := ansi.Truncate(cleanUI(st.Name), max(1, nameCol-ansi.StringWidth(prefix)), "…")
	padAfterName := strings.Repeat(" ", max(1, nameCol-ansi.StringWidth(prefix)-ansi.StringWidth(nameStr)))

	rem := max(1, width-ansi.StringWidth(prefix)-ansi.StringWidth(nameStr)-ansi.StringWidth(padAfterName))
	if updateBadge != "" && ansi.StringWidth(versionText)+ansi.StringWidth(updateBadge) > rem {
		// Compact badge on narrow panes.
		if asciiUI() {
			updateBadge = " ^"
		} else {
			updateBadge = " ↑"
		}
	}
	verAvail := max(1, rem-ansi.StringWidth(updateBadge))
	verStr := ansi.Truncate(cleanUI(versionText), verAvail, "…")
	trail := strings.Repeat(" ", max(0, width-ansi.StringWidth(prefix)-ansi.StringWidth(nameStr)-ansi.StringWidth(padAfterName)-ansi.StringWidth(verStr)-ansi.StringWidth(updateBadge)))

	out := paint(styleFor(nameRole), marker) +
		paint(styleFor(glyphRole), glyph+" ") +
		paint(styleFor(nameRole), nameStr+padAfterName) +
		paint(styleFor(verRole), verStr)
	if updateBadge != "" {
		out += paint(styleFor("warn"), updateBadge)
	}
	if trail != "" {
		out += paint(styleFor("muted"), trail)
	}
	return out
}

func (m harborModel) renderCLIDetailPreview(right *uiPage, st cliStatus, job cliUpdateJob, hasJob bool, width int, active bool) {
	wrapW := max(12, width)
	addWrappedKV := func(label, value, valRole string) {
		if value == "" {
			return
		}
		col := 14
		labelW := ansi.StringWidth(label)
		pad := strings.Repeat(" ", max(2, col-labelW))
		prefixW := labelW + len(pad)
		valW := max(8, wrapW-prefixW)
		wrapped := strings.Split(ansi.Wrap(cleanUI(value), valW, ""), "\n")
		for idx, part := range wrapped {
			if idx == 0 {
				right.line(paint(fg("text"), label+pad) + paint(fg(valRole), part))
			} else {
				right.line(strings.Repeat(" ", prefixW) + paint(fg(valRole), part))
			}
		}
	}

	if hasJob && job.Status == cliJobStatusRunning {
		spinGlyph := "↻"
		if asciiUI() {
			spinGlyph = "~"
		}
		suffix := paint(fg("muted"), " · ") + paint(fg("title"), spinGlyph+" Updating")
		right.line(columnHeaderLine(st.Name, suffix, active))
		right.PinnedTop = 1
		addWrappedKV("Action", job.DisplayCommand, "value")
		addWrappedKV("Stage", firstNonEmpty(job.Stage, "running"), "title")
		addWrappedKV("Elapsed", formatCLIJobElapsed(job), "value")
		if job.TabID != "" {
			addWrappedKV("Tab", "Background Herdr tab (f to focus)", "muted")
		}
		prog := summarizeCLIJobProgress(job)
		right.line("")
		right.line(renderProgressBar(uiProgressBar{
			Fraction: prog.Fraction,
			Meta:     prog.Meta,
			Role:     prog.Role,
			Width:    wrapW,
		}, wrapW))
		if len(job.LogTail) > 0 {
			right.line("")
			right.line(paint(fg("section"), "Recent output"))
			for _, ln := range job.LogTail {
				for _, part := range strings.Split(ansi.Wrap("  "+cleanUI(ln), wrapW, ""), "\n") {
					right.line(paint(fg("muted"), part))
				}
			}
		}
		right.line("")
		for _, part := range strings.Split(ansi.Wrap("Press Enter to watch full progress · Esc is always safe.", wrapW, ""), "\n") {
			right.line(paint(fg("muted"), part))
		}
		return
	}

	glyph, glyphRole, compatLabel := cliCompatGlyphAndRole(st)
	suffix := ""
	if st.Installed && st.Version != "" {
		suffix += paint(fg("value"), " "+cleanUI(st.Version))
	}
	suffix += paint(fg("muted"), "  ") + paint(fg(glyphRole), glyph+" "+compatLabel)
	right.line(columnHeaderLine(st.Name, suffix, active))
	right.PinnedTop = 1

	_, planErr := m.cliBuildUpdatePlan(st, st.Source == cliSourceManaged || !st.Installed, m.cli.installSource)
	if st.UpdateAvailable && st.LatestVersion != "" {
		arrow := "↑ "
		if asciiUI() {
			arrow = "^ "
		}
		hint := arrow + "Update " + cleanUI(st.LatestVersion) + " available"
		if planErr == nil {
			hint += " · Enter or u to update"
		}
		for _, part := range strings.Split(ansi.Wrap(hint, wrapW, ""), "\n") {
			right.line(paint(fg("warn"), part))
		}
	} else if !st.Installed {
		if planErr == nil {
			hint := "Ready to install"
			if st.LatestVersion != "" {
				hint += " (" + cleanUI(st.LatestVersion) + ")"
			}
			hint += " · Enter or u to install"
			for _, part := range strings.Split(ansi.Wrap(hint, wrapW, ""), "\n") {
				right.line(paint(fg("brand"), part))
			}
		} else {
			for _, part := range strings.Split(ansi.Wrap("Install externally or press p to set executable path.", wrapW, ""), "\n") {
				right.line(paint(fg("muted"), part))
			}
		}
	}
	right.line("")

	addWrappedKV("Source", cliSourceDisplay(st), "value")
	if st.CustomPath != "" {
		addWrappedKV("Custom path", st.CustomPath, "section")
	}
	if st.Path != "" {
		addWrappedKV("Executable", st.Path, "value")
	}
	if st.ResolvedPath != "" && st.ResolvedPath != st.Path {
		addWrappedKV("Resolved", st.ResolvedPath, "muted")
	}
	if st.SHA256 != "" {
		addWrappedKV("SHA-256", st.SHA256, "muted")
	}
	if st.Capabilities != nil {
		addWrappedKV("Capabilities", cliCapabilitiesSummary(st.Capabilities), "value")
	}
	if st.UpdateCommand != "" {
		addWrappedKV("Update cmd", st.UpdateCommand, "muted")
	}
	if st.CheckError != "" {
		addWrappedKV("Check error", st.CheckError, "warn")
	}
	if hasJob && job.Status == cliJobStatusFailed && job.Error != "" {
		right.line("")
		msg := "Last update failed: " + cleanUI(job.Error)
		if job.TabID != "" {
			msg += " (press f to inspect tab)"
		}
		for _, el := range strings.Split(ansi.Wrap("⚠ "+msg, wrapW, ""), "\n") {
			right.line(paint(fg("bad"), el))
		}
		if len(job.LogTail) > 0 {
			start := max(0, len(job.LogTail)-6)
			for _, ln := range job.LogTail[start:] {
				for _, part := range strings.Split(ansi.Wrap("  "+cleanUI(ln), wrapW, ""), "\n") {
					right.line(paint(fg("muted"), part))
				}
			}
		}
	}
	if st.Warning != "" {
		right.line("")
		for _, wl := range strings.Split(ansi.Wrap("⚠ "+cleanUI(st.Warning), wrapW, ""), "\n") {
			right.line(paint(fg("warn"), wl))
		}
	}
	if st.Error != "" {
		right.line("")
		for _, el := range strings.Split(ansi.Wrap("⚠ "+cleanUI(st.Error), wrapW, ""), "\n") {
			right.line(paint(fg("bad"), el))
		}
	}
	right.line("")
	for _, part := range strings.Split(ansi.Wrap("Running sessions keep their current binary.", wrapW, ""), "\n") {
		right.line(paint(fg("muted"), part))
	}
}

func (m harborModel) cliDetailPage() uiPage {
	st, ok := m.selectedCLIStatus()
	if !ok {
		return secondaryDocument(m.width, m.height, "CLI details", "No CLI client selected.", []uiAction{{ID: "cli:esc", Key: "Esc", Label: "Back"}}, "", 0)
	}
	job, hasJob := m.cliJobFor(st.ID)
	_, _, compatLabel := cliCompatGlyphAndRole(st)
	lines := []string{
		cleanUI(st.Name) + " (" + cleanUI(st.ID) + ")",
		"Status: " + compatLabel,
		"Source: " + cleanUI(cliSourceDisplay(st)),
	}
	if hasJob && job.Status == cliJobStatusRunning {
		lines = append(lines, "Update: In progress")
	}
	if st.Capabilities != nil {
		lines = append(lines, "", "Capabilities: "+cliCapabilitiesSummary(st.Capabilities))
	}
	if st.Version != "" {
		lines = append(lines, "Version: "+cleanUI(st.Version))
	}
	if st.RawVersion != "" && st.RawVersion != st.Version {
		lines = append(lines, "Raw version: "+cleanUI(st.RawVersion))
	}
	if st.LatestVersion != "" {
		latestLine := cleanUI(st.LatestVersion)
		if st.UpdateAvailable {
			latestLine += " (update available)"
		} else if st.Installed {
			latestLine += " (up to date)"
		}
		lines = append(lines, "Latest: "+latestLine)
	}
	if st.CheckedAt != nil {
		lines = append(lines, "Checked at: "+st.CheckedAt.Local().Format("2006-01-02 15:04"))
	}
	if st.CheckError != "" {
		lines = append(lines, "Update check error: "+cleanUI(st.CheckError))
	}
	if st.UpdateCommand != "" {
		lines = append(lines, "System update command: "+cleanUI(st.UpdateCommand))
	}
	if st.CanManageInstall {
		lines = append(lines, "Harbor-managed install: supported (verified checksum + atomic swap)")
	}
	if st.LaunchEnvNotes != "" {
		lines = append(lines, "", cleanUI(st.LaunchEnvNotes))
	}
	if hasJob && job.Status == cliJobStatusFailed {
		lines = append(lines, "", "⚠ Last update failed: "+cleanUI(job.Error))
		if len(job.LogTail) > 0 {
			start := max(0, len(job.LogTail)-6)
			for _, ln := range job.LogTail[start:] {
				lines = append(lines, "  "+cleanUI(ln))
			}
		}
	}
	if st.Warning != "" {
		lines = append(lines, "", "⚠ "+cleanUI(st.Warning))
	}
	if st.Error != "" {
		lines = append(lines, "", "⚠ "+cleanUI(st.Error))
	}
	if st.CustomPath != "" {
		lines = append(lines, "Custom path override: "+cleanUI(st.CustomPath))
	}
	if st.Path != "" {
		lines = append(lines, "Executable: "+cleanUI(st.Path))
	}
	if st.ResolvedPath != "" && st.ResolvedPath != st.Path {
		lines = append(lines, "Resolved target: "+cleanUI(st.ResolvedPath))
	}
	if st.SHA256 != "" {
		lines = append(lines, "SHA-256: "+cleanUI(st.SHA256))
	}
	lines = append(lines, "", "Updating or changing a CLI path affects future sessions only; running panes keep their current process. To pin or roll back manually, point a PATH symlink or Set custom path (p).")

	actions := []uiAction{{ID: "cli:esc", Key: "Esc", Label: "Back"}}
	if hasJob && job.Status == cliJobStatusRunning {
		actions = append([]uiAction{{ID: "cli:watch", Key: "Enter", Label: "Watch progress", Primary: true}}, actions...)
	} else if _, err := m.cliBuildUpdatePlan(st, st.Source == cliSourceManaged || !st.Installed, m.cli.installSource); err == nil {
		label := "Update"
		if !st.Installed {
			label = "Install"
		}
		actions = append([]uiAction{{ID: "cli:update", Key: "u", Label: label}}, actions...)
	}
	if hasJob && job.TabID != "" {
		actions = append([]uiAction{{ID: "cli:focus-tab", Key: "f", Label: "Focus tab"}}, actions...)
	}
	return secondaryDocument(m.width, m.height, st.Name+" details", strings.Join(lines, "\n"), actions, "", m.cli.detailScroll)
}

func (m harborModel) cliConfirmUpdatePage() uiPage {
	if m.cli.plan == nil {
		return m.cliListPage()
	}
	plan := *m.cli.plan
	title := "Update " + plan.ClientName
	if plan.CurrentVersion == "" {
		title = "Install " + plan.ClientName
	}
	lines := []string{
		"Client: " + plan.ClientName,
	}
	if plan.CurrentVersion != "" {
		lines = append(lines, "Current version: "+plan.CurrentVersion)
	} else {
		lines = append(lines, "Current version: Not installed")
	}
	lines = append(lines,
		"Target version: "+cleanUI(plan.TargetVersion),
		"Install source: "+cleanUI(cliInstallSourceLabel(plan.InstallSource)),
		"Method: "+cleanUI(plan.Method),
		"Action: "+cleanUI(plan.DisplayCommand),
	)
	// Place material warnings ahead of general background-tab guidance so short popups never hide them.
	if plan.Warning != "" {
		lines = append(lines, "", "⚠ "+cleanUI(plan.Warning))
	}
	lines = append(lines,
		"",
		"Runs in a background tab with live progress. Press Esc anytime to return while it continues; the tab closes automatically on success and stays open on failure.",
	)
	if plan.Note != "" {
		lines = append(lines, "", cleanUI(plan.Note))
	}
	actions := []uiAction{
		{ID: "cli:confirm-update", Key: "Enter", Label: "Start update", Primary: true},
	}
	if plan.CanToggleSource {
		srcLabel := "China mirror (npmmirror)"
		if plan.InstallSource == cliInstallSourceCNMirror {
			srcLabel = "Official source"
		}
		actions = append(actions, uiAction{ID: "cli:toggle-source", Key: "s", Label: srcLabel})
	}
	if plan.CanSwitchToManaged {
		actions = append(actions, uiAction{ID: "cli:toggle-method", Key: "m", Label: "Use Harbor-managed"})
	} else if plan.CanSwitchToSystem {
		actions = append(actions, uiAction{ID: "cli:toggle-method", Key: "m", Label: "Use system update"})
	}
	actions = append(actions, uiAction{ID: "cli:esc", Key: "Esc", Label: "Cancel"})
	return secondaryDocument(m.width, m.height, title, strings.Join(lines, "\n"), actions, "", m.cli.confirmScroll)
}

func (m harborModel) cliSetPathPage() uiPage {
	name := m.cli.pathClientID
	for _, st := range m.cli.statuses {
		if st.ID == m.cli.pathClientID && st.Name != "" {
			name = st.Name
			break
		}
	}
	p := newUIPage(m.width, m.height)
	p.title("Set " + name + " path")
	p.line(paint(fg("muted"), "Enter an absolute executable path, or leave empty to clear and use PATH / managed."))
	for _, line := range strings.Split(textEntry(m.cli.pathInput, p.Width, "/path/to/"+m.cli.pathClientID), "\n") {
		p.line(line)
	}
	if m.cli.pathErr != "" {
		p.line(paint(fg("bad"), "⚠ "+cleanUI(m.cli.pathErr)))
	}
	p.shortcuts([]uiAction{
		{ID: "cli:save-path", Key: "Enter", Label: "Validate & save", Primary: true},
		{ID: "cli:esc", Key: "Esc", Label: "Cancel"},
	}, "")
	return p.finish(0)
}

func (m harborModel) cliUpdatingPage() uiPage {
	p := newUIPage(m.width, m.height)
	lineW := uiNarrowSafeWidth(p.Width)

	job, hasJob := m.cliJobFor(m.cli.watchingClientID)
	name := firstNonEmpty(job.ClientName, m.cli.jobStartingName, "CLI client")
	verb := "Updating "
	if hasJob && job.FromVersion == "" {
		verb = "Installing "
	}
	p.title(verb + name)
	p.PinnedTop = 1

	actions := []uiAction{}
	if hasJob && job.Status == cliJobStatusRunning {
		backLabel := "Back (keep running)"
		if m.width < 68 {
			backLabel = "Back (bg)"
		}
		actions = append(actions, uiAction{ID: "cli:esc", Key: "Esc", Label: backLabel, Primary: true})
		if job.TabID != "" {
			actions = append(actions, uiAction{ID: "cli:focus-tab", Key: "f", Label: "Focus tab"})
		}
		actions = append(actions, uiAction{ID: "cli:cancel-job", Key: "x", Label: "Cancel update"})
	} else {
		actions = append(actions, uiAction{ID: "cli:esc", Key: "Esc", Label: "Back", Primary: true})
		if hasJob && job.Status == cliJobStatusFailed && job.TabID != "" {
			actions = append(actions, uiAction{ID: "cli:focus-tab", Key: "f", Label: "Focus tab"})
		}
	}
	footer := newUIPage(m.width, m.height)
	footer.shortcuts(actions, "")

	if !hasJob {
		p.line(paint(fg("text"), "Starting…"))
		return p.withViewportFooter(footer, m.height, m.cli.updatingScroll)
	}

	// Summary header lines.
	if job.FromVersion != "" && job.TargetVersion != "" && job.TargetVersion != "latest" {
		summary := paint(fg("text"), cleanUI(job.FromVersion+" → "+job.TargetVersion)) +
			paint(fg("muted"), "   Elapsed: "+formatCLIJobElapsed(job))
		p.line(ansi.Truncate(summary, lineW, "…"))
	} else {
		summary := paint(fg("text"), ansi.Truncate(cleanUI(job.DisplayCommand), max(1, lineW-18), "…")) +
			paint(fg("muted"), "   Elapsed: "+formatCLIJobElapsed(job))
		p.line(ansi.Truncate(summary, lineW, "…"))
	}
	if job.TabID != "" {
		p.line(ansi.Truncate(paint(fg("muted"), "Runner: background Herdr tab ("+cleanUI(job.TabID)+") · auto-closes on success"), lineW, "…"))
	} else {
		p.line(ansi.Truncate(paint(fg("muted"), "Runner: Harbor background worker · running sessions are unaffected"), lineW, "…"))
	}

	prog := summarizeCLIJobProgress(job)

	hasProgress := job.Percent > 0 || job.TotalBytes > 0 || job.Status == cliJobStatusSucceeded
	if job.Method == "managed" && hasProgress {
		p.line("")
		activeIdx := prog.StageIndex
		okG, actG, pendG := "✓", "●", "○"
		if asciiUI() {
			okG, actG, pendG = "+", "*", "o"
		}
		for i, s := range cliManagedStages {
			g, role := pendG, "muted"
			if job.Status == cliJobStatusSucceeded || i < activeIdx {
				g, role = okG, "ok"
			} else if i == activeIdx {
				if job.Status == cliJobStatusFailed {
					g, role = "✗", "bad"
					if asciiUI() {
						g = "x"
					}
				} else {
					g, role = actG, "title"
				}
			}
			line := paint(fg(role), g+" "+s.Label)
			if i == 0 && job.TotalBytes > 0 {
				line += paint(fg("muted"), fmt.Sprintf("  (%.1f / %.1f MB)", float64(job.Downloaded)/(1024*1024), float64(job.TotalBytes)/(1024*1024)))
			}
			p.line(ansi.Truncate(line, lineW, "…"))
		}
	} else if job.Method != "managed" || job.Status == cliJobStatusRunning {
		p.line("")
		stateText := "Running command…"
		stateRole := "title"
		if job.Stage == cliStageStarting {
			stateText = "Starting…"
		} else if job.Method == "managed" {
			stateText = cliManagedStages[min(prog.StageIndex, len(cliManagedStages)-1)].Label
		}
		switch job.Status {
		case cliJobStatusSucceeded:
			stateText = "✓ " + firstNonEmpty(job.Message, "Update completed")
			stateRole = "ok"
		case cliJobStatusFailed:
			stateText = "✗ Update failed: " + job.Error
			stateRole = "bad"
		case cliJobStatusCancelled:
			stateText = "○ Update cancelled"
			stateRole = "muted"
		}
		p.line(ansi.Truncate(paint(fg(stateRole), cleanUI(stateText)), lineW, "…"))
	}
	if hasProgress && (job.Method == "managed" || job.Status == cliJobStatusRunning || job.Status == cliJobStatusSucceeded) {
		p.line("")
		p.progressBar(uiProgressBar{
			Fraction: prog.Fraction,
			Meta:     prog.Meta,
			Role:     prog.Role,
		})
	}

	// Final result callout for managed jobs too.
	if job.Method == "managed" && job.Status != cliJobStatusRunning {
		p.line("")
		switch job.Status {
		case cliJobStatusSucceeded:
			p.line(ansi.Truncate(paint(fg("ok"), "✓ "+cleanUI(firstNonEmpty(job.Message, "Update completed"))), lineW, "…"))
		case cliJobStatusFailed:
			p.line(ansi.Truncate(paint(fg("bad"), "✗ "+cleanUI(job.Error)), lineW, "…"))
			if job.TabID != "" {
				p.line(ansi.Truncate(paint(fg("muted"), "Background tab kept open — press f to inspect full output."), lineW, "…"))
			}
		case cliJobStatusCancelled:
			p.line(ansi.Truncate(paint(fg("muted"), "○ Update cancelled."), lineW, "…"))
		}
	} else if job.Status == cliJobStatusFailed && job.TabID != "" {
		p.line(ansi.Truncate(paint(fg("muted"), "Background tab kept open — press f to inspect full output."), lineW, "…"))
	}

	// Render full live output / log tail; Bubbles viewport handles scrolling & scrollRail.
	logTail := job.LogTail
	if len(logTail) > 0 && logTail[0] == "Starting: "+job.DisplayCommand {
		logTail = logTail[1:]
	}
	if job.Status == cliJobStatusFailed && job.Error != "" {
		summary := cleanUI(job.Error)
		reasonVisible := ansi.StringWidth("✗ Update failed: "+summary) <= lineW
		logTail = slices.DeleteFunc(slices.Clone(logTail), func(line string) bool {
			line = strings.TrimSpace(cleanUI(line))
			return line == summary || line == "Error: "+summary || reasonVisible && strings.HasSuffix(summary, " ("+line+")")
		})
	}
	if len(logTail) > 0 {
		p.line("")
		label := "Output"
		if job.Method == "managed" {
			label = "Log"
		}
		ruleW := max(2, lineW-ansi.StringWidth(label)-4)
		p.line(ansi.Truncate(paint(fg("border"), "── ")+paint(fg("section"), label)+paint(fg("border"), " "+strings.Repeat("─", ruleW)), lineW, "…"))
		for _, ln := range logTail {
			p.line(paint(fg("muted"), ansi.Truncate("  "+cleanUI(ln), lineW, "…")))
		}
	}

	// Avoid duplicating the terminal failed/succeeded callout that is already rendered above Output.
	if m.cli.notice != "" && (job.Status == cliJobStatusRunning || (!m.cli.noticeIsErr && job.Status != cliJobStatusSucceeded)) {
		role := "value"
		if m.cli.noticeIsErr {
			role = "bad"
		}
		p.line(ansi.Truncate(paint(fg(role), cleanUI(m.cli.notice)), lineW, "…"))
	}

	bar := footer.shortcutBar()
	if len(p.Lines)-p.PinnedTop > max(1, m.height-p.PinnedTop-len(bar.Lines)) {
		footer.Hint = scrollHint
	}
	return p.withViewportFooter(footer, m.height, m.cli.updatingScroll)
}
