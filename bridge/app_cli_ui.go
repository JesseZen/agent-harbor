package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

func osEnviron() []string { return os.Environ() }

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

func formatCLIProgressBar(percent, barWidth int) string {
	if barWidth < 6 {
		barWidth = 6
	}
	if percent < 0 {
		percent = 0
	}
	if percent > 100 {
		percent = 100
	}
	filled := barWidth * percent / 100
	if filled > barWidth {
		filled = barWidth
	}
	fillChar := "▆"
	emptyChar := "─"
	if asciiUI() {
		fillChar = "#"
		emptyChar = "-"
	}
	return paint(fg("title"), strings.Repeat(fillChar, filled)) +
		paint(fg("border"), strings.Repeat(emptyChar, barWidth-filled))
}

func formatCLIIndeterminateBar(startedAt time.Time, barWidth int) string {
	if barWidth < 8 {
		barWidth = 8
	}
	segLen := max(3, barWidth/4)
	span := max(1, barWidth-segLen)
	ticks := 0
	if !startedAt.IsZero() {
		ticks = int(time.Since(startedAt) / (250 * time.Millisecond))
		if ticks < 0 {
			ticks = 0
		}
	}
	// Bounce back and forth smoothly across the bar.
	cycle := span * 2
	pos := ticks % cycle
	if pos > span {
		pos = cycle - pos
	}
	fillChar, emptyChar := "▆", "─"
	if asciiUI() {
		fillChar, emptyChar = "#", "-"
	}
	left := strings.Repeat(emptyChar, pos)
	mid := strings.Repeat(fillChar, segLen)
	right := strings.Repeat(emptyChar, max(0, barWidth-pos-segLen))
	return paint(fg("border"), left) + paint(fg("title"), mid) + paint(fg("border"), right)
}

func formatCLIJobProgressBadge(job cliUpdateJob) string {
	if job.Percent > 0 {
		return fmt.Sprintf("Updating %d%%", job.Percent)
	}
	return "Updating " + formatCLIJobElapsed(job)
}

func (m harborModel) cliListFooter() uiPage {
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
		f.Hint = "↑↓/jk select · ? help"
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
			f.Hint = "↑↓/jk select · ? help"
			return f
		}

		uLabel := "Update"
		if !st.Installed {
			uLabel = "Install"
		}
		_, planErr := buildCLIUpdatePlan(st, st.Source == cliSourceManaged || !st.Installed)
		disabled := ""
		if planErr != nil {
			disabled = "unavailable"
		}
		primaryUpdate := (st.UpdateAvailable || !st.Installed) && planErr == nil
		if m.width >= 90 && primaryUpdate {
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
	f.Hint = "↑↓/jk select · ? help"
	return f
}

func (m harborModel) cliListPage() uiPage {
	p := newUIPage(m.width, m.height)
	p.title("CLI clients")

	footer := m.cliListFooter()
	bar := footer.shortcutBar()

	var statusLine string
	if m.cli.loading && len(m.cli.statuses) > 0 {
		statusLine = paint(fg("value"), "Probing installed CLI clients…")
	} else if m.cli.checking {
		statusLine = paint(fg("value"), "Checking upstream release channels…")
	} else if m.cli.notice != "" {
		role := "value"
		if m.cli.noticeIsErr {
			role = "bad"
		}
		statusLine = paint(fg(role), cleanUI(m.cli.notice))
	}

	split := p.Width >= 90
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

	top := len(p.Lines)
	bodyH := max(1, m.height-top-len(bottomLines)-len(bar.Lines))
	if bodyH < 8 {
		split = false
	}

	innerW := max(1, p.Width-2)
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
	if split {
		leftW := min(44, max(32, innerW*42/100))
		dividerW := 3
		rightW := max(24, innerW-leftW-dividerW)

		// Build left pane lines (header + selection-relative scrollable viewport).
		type leftRow struct {
			text  string
			hitID string
		}
		listCap := max(1, bodyH-1)
		start := 0
		if m.cli.cursor >= listCap {
			start = m.cli.cursor - listCap + 1
		}
		end := min(len(entries), start+listCap)
		bandTitle := "Installed"
		bandMeta := strconv.Itoa(installedCount)
		if installedCount == 0 {
			bandTitle = "Not installed"
			bandMeta = strconv.Itoa(len(entries))
		} else if len(entries) > listCap {
			bandMeta = fmt.Sprintf("%d–%d/%d", start+1, end, len(entries))
		}
		bandPage := newUIPage(leftW+2, 2)
		bandPage.groupBand(bandTitle, bandMeta)
		leftRows := []leftRow{{text: bandPage.Lines[0]}}
		for i := start; i < end; i++ {
			entry := entries[i]
			id := entry.hitID()
			var rowText string
			if entry.isToggle {
				rowText = m.renderCLIToggleRow(entry, leftW, i == m.cli.cursor, m.rowHover == id)
			} else {
				rowText = m.renderCLIRow(entry.status, leftW, i == m.cli.cursor, m.rowHover == id)
			}
			leftRows = append(leftRows, leftRow{
				text:  rowText,
				hitID: id,
			})
		}

		// Build right detail pane lines for focused client or toggle row.
		rightRows := []string{}
		if entry, ok := m.selectedCLIEntry(); ok {
			if entry.isToggle {
				rightRows = renderCLITogglePreview(entry, rightW)
			} else {
				job, hasJob := m.cliJobFor(entry.status.ID)
				rightRows = renderCLIDetailPreview(entry.status, job, hasJob, rightW)
			}
		}

		divider := paint(fg("border"), " │ ")
		for i := 0; i < bodyH; i++ {
			y := len(p.Lines)
			var leftText string
			if i < len(leftRows) {
				leftText = leftRows[i].text
				if leftRows[i].hitID != "" {
					p.hit(leftRows[i].hitID, 1, y, leftW, 1)
				}
			}
			leftPad := strings.Repeat(" ", max(0, leftW-ansi.StringWidth(leftText)))
			var rightText string
			if i < len(rightRows) {
				rightText = ansi.Truncate(rightRows[i], rightW, "…")
			}
			p.line(leftText + leftPad + divider + rightText)
		}
	} else {
		start := 0
		if m.cli.cursor >= bodyH {
			start = m.cli.cursor - bodyH + 1
		}
		for i := start; i < min(len(entries), start+bodyH); i++ {
			entry := entries[i]
			id := entry.hitID()
			y := len(p.Lines)
			if entry.isToggle {
				p.line(m.renderCLIToggleRow(entry, innerW, i == m.cli.cursor, m.rowHover == id))
			} else {
				p.line(m.renderCLIRow(entry.status, innerW, i == m.cli.cursor, m.rowHover == id))
			}
			p.hit(id, 1, y, innerW, 1)
		}
		for len(p.Lines)-top < bodyH {
			p.line("")
		}
		p.scrollRail(top, bodyH, len(entries), start)
	}

	for _, bl := range bottomLines {
		p.line(bl)
	}
	p.Actions = footer.Actions
	p.Hint = footer.Hint
	return p.finish(0)
}

func (m harborModel) renderCLIToggleRow(entry cliListEntry, width int, cursor, hovered bool) string {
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
	marker := "  "
	if cursor {
		marker = "> "
	}
	role := "value"
	if cursor {
		role = "brand"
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

func renderCLITogglePreview(entry cliListEntry, width int) []string {
	title := fmt.Sprintf("Not installed (%d)", entry.hiddenCount)
	lines := []string{
		paint(fg("text").Bold(true), title),
		"",
	}
	actionHint := "Press Enter to expand and view clients that are not installed on this machine."
	if entry.expanded {
		actionHint = "Press Enter to collapse this section."
	}
	for _, ln := range strings.Split(ansi.Wrap(actionHint, max(12, width), ""), "\n") {
		lines = append(lines, paint(fg("value"), ln))
	}
	lines = append(lines, "")
	for _, ln := range strings.Split(ansi.Wrap("Select any client after expanding to install it (u) or point Harbor to a custom executable path (p).", max(12, width), ""), "\n") {
		lines = append(lines, paint(fg("muted"), ln))
	}
	return lines
}

func (m harborModel) renderCLIRow(st cliStatus, width int, cursor, hovered bool) string {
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
	marker := "  "
	if cursor {
		marker = "> "
	}
	nameRole := "text"
	if !st.Installed && !running {
		nameRole = "muted"
	}
	if cursor {
		nameRole = "brand"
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

func renderCLIDetailPreview(st cliStatus, job cliUpdateJob, hasJob bool, width int) []string {
	addKV := func(lines *[]string, label, value, valRole string) {
		if value == "" {
			return
		}
		col := 14
		pad := strings.Repeat(" ", max(2, col-ansi.StringWidth(label)))
		avail := max(1, width-ansi.StringWidth(label)-len(pad))
		*lines = append(*lines, paint(fg("text"), label+pad)+paint(fg(valRole), ansi.Truncate(cleanUI(value), avail, "…")))
	}

	if hasJob && job.Status == cliJobStatusRunning {
		spinGlyph := "↻"
		if asciiUI() {
			spinGlyph = "~"
		}
		header := paint(fg("text").Bold(true), cleanUI(st.Name)) +
			paint(fg("muted"), " · ") +
			paint(fg("title"), spinGlyph+" Updating")
		lines := []string{header}
		addKV(&lines, "Action", job.DisplayCommand, "value")
		addKV(&lines, "Stage", firstNonEmpty(job.Stage, "running"), "title")
		addKV(&lines, "Elapsed", formatCLIJobElapsed(job), "value")
		if job.TabID != "" {
			addKV(&lines, "Tab", "Background Herdr tab (f to focus)", "muted")
		}
		if job.TotalBytes > 0 {
			barW := min(26, max(10, width-16))
			bar := formatCLIProgressBar(job.Percent, barW)
			stats := fmt.Sprintf(" %d%%  %.1f / %.1f MB", job.Percent, float64(job.Downloaded)/(1024*1024), float64(job.TotalBytes)/(1024*1024))
			if job.SpeedBPS > 0 {
				stats += fmt.Sprintf(" · %.1f MB/s", float64(job.SpeedBPS)/(1024*1024))
			}
			lines = append(lines, "", bar+paint(fg("value"), stats))
		} else if job.Percent > 0 {
			barW := min(26, max(10, width-12))
			bar := formatCLIProgressBar(job.Percent, barW)
			lines = append(lines, "", bar+paint(fg("value"), fmt.Sprintf(" %d%%", job.Percent)))
		} else {
			barW := min(26, max(10, width-16))
			bar := formatCLIIndeterminateBar(job.StartedAt, barW)
			lines = append(lines, "", bar+paint(fg("muted"), "  in progress"))
		}
		if len(job.LogTail) > 0 {
			lines = append(lines, "", paint(fg("section"), "Recent output"))
			start := max(0, len(job.LogTail)-5)
			for _, ln := range job.LogTail[start:] {
				lines = append(lines, paint(fg("muted"), ansi.Truncate("  "+cleanUI(ln), width, "…")))
			}
		}
		lines = append(lines, "", paint(fg("muted"), ansi.Truncate("Press Enter to watch full progress · Esc is always safe.", width, "…")))
		return lines
	}

	glyph, glyphRole, compatLabel := cliCompatGlyphAndRole(st)
	header := paint(fg("text").Bold(true), cleanUI(st.Name))
	if st.Installed && st.Version != "" {
		header += paint(fg("value"), " "+cleanUI(st.Version))
	}
	header += paint(fg("muted"), "  ") + paint(fg(glyphRole), glyph+" "+compatLabel)
	lines := []string{header}

	_, planErr := buildCLIUpdatePlan(st, st.Source == cliSourceManaged || !st.Installed)
	if st.UpdateAvailable && st.LatestVersion != "" {
		arrow := "↑ "
		if asciiUI() {
			arrow = "^ "
		}
		hint := arrow + "Update " + cleanUI(st.LatestVersion) + " available"
		if planErr == nil {
			hint += " · Enter or u to update"
		}
		lines = append(lines, paint(fg("warn"), ansi.Truncate(hint, max(1, width), "…")))
	} else if !st.Installed {
		if planErr == nil {
			hint := "Ready to install"
			if st.LatestVersion != "" {
				hint += " (" + cleanUI(st.LatestVersion) + ")"
			}
			hint += " · Enter or u to install"
			lines = append(lines, paint(fg("brand"), ansi.Truncate(hint, max(1, width), "…")))
		} else {
			lines = append(lines, paint(fg("muted"), ansi.Truncate("Install externally or press p to set executable path.", max(1, width), "…")))
		}
	}
	lines = append(lines, "")

	addKV(&lines, "Source", cliSourceDisplay(st), "value")
	if st.CustomPath != "" {
		addKV(&lines, "Custom path", st.CustomPath, "section")
	}
	if st.Path != "" {
		addKV(&lines, "Executable", st.Path, "value")
	}
	if st.Capabilities != nil {
		addKV(&lines, "Capabilities", cliCapabilitiesSummary(st.Capabilities), "value")
	}
	if st.UpdateCommand != "" {
		addKV(&lines, "Update cmd", st.UpdateCommand, "muted")
	}
	if st.CheckError != "" {
		addKV(&lines, "Check error", st.CheckError, "warn")
	}
	if hasJob && job.Status == cliJobStatusFailed && job.Error != "" {
		lines = append(lines, "")
		msg := "Last update failed: " + cleanUI(job.Error)
		if job.TabID != "" {
			msg += " (press f to inspect tab)"
		}
		for _, el := range strings.Split(ansi.Wrap("⚠ "+msg, max(12, width), ""), "\n") {
			lines = append(lines, paint(fg("bad"), el))
		}
	}
	if st.Warning != "" {
		lines = append(lines, "")
		for _, wl := range strings.Split(ansi.Wrap("⚠ "+cleanUI(st.Warning), max(12, width), ""), "\n") {
			lines = append(lines, paint(fg("warn"), wl))
		}
	}
	if st.Error != "" {
		lines = append(lines, "")
		for _, el := range strings.Split(ansi.Wrap("⚠ "+cleanUI(st.Error), max(12, width), ""), "\n") {
			lines = append(lines, paint(fg("bad"), el))
		}
	}
	lines = append(lines, "", paint(fg("muted"), ansi.Truncate("Running sessions keep their current binary.", width, "…")))
	return lines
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
	if st.Capabilities != nil {
		lines = append(lines, "", "Capabilities: "+cliCapabilitiesSummary(st.Capabilities))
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
	lines = append(lines, "", "Updating or changing a CLI path affects future sessions only; running panes keep their current process. To pin or roll back manually, point a PATH symlink or Set custom path (p).")

	actions := []uiAction{{ID: "cli:esc", Key: "Esc", Label: "Back"}}
	if hasJob && job.Status == cliJobStatusRunning {
		actions = append([]uiAction{{ID: "cli:watch", Key: "Enter", Label: "Watch progress", Primary: true}}, actions...)
	} else if _, err := buildCLIUpdatePlan(st, st.Source == cliSourceManaged || !st.Installed); err == nil {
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
	innerW := max(1, p.Width-2)

	job, hasJob := m.cliJobFor(m.cli.watchingClientID)
	name := firstNonEmpty(job.ClientName, m.cli.jobStartingName, "CLI client")
	verb := "Updating "
	if hasJob && job.FromVersion == "" {
		verb = "Installing "
	}
	p.title(verb + name)

	// Build footer actions first so we know exact height budget for live log tail.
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
	bar := footer.shortcutBar()

	if !hasJob {
		p.line(paint(fg("value"), "Starting background update for "+cleanUI(name)+"…"))
		p.line(paint(fg("muted"), "Running sessions are unaffected."))
		p.Actions = footer.Actions
		return p.finish(0)
	}

	// Summary header lines.
	if job.FromVersion != "" && job.TargetVersion != "" && job.TargetVersion != "latest" {
		p.line(paint(fg("text"), cleanUI(job.FromVersion+" → "+job.TargetVersion)) +
			paint(fg("muted"), "   Elapsed: "+formatCLIJobElapsed(job)))
	} else {
		p.line(paint(fg("text"), ansi.Truncate(cleanUI(job.DisplayCommand), max(1, innerW-18), "…")) +
			paint(fg("muted"), "   Elapsed: "+formatCLIJobElapsed(job)))
	}
	if job.TabID != "" {
		p.line(paint(fg("muted"), "Runner: background Herdr tab ("+cleanUI(job.TabID)+") · auto-closes on success"))
	} else {
		p.line(paint(fg("muted"), "Runner: Harbor background worker · running sessions are unaffected"))
	}

	// Managed Codex download: 4-step checklist + progress bar.
	if job.Method == "managed" {
		p.line("")
		stages := []struct {
			key   string
			label string
		}{
			{cliStageDownloading, "Download release archive"},
			{cliStageVerifying, "Verify SHA-256 checksum"},
			{cliStageExtracting, "Extract & probe executable"},
			{cliStageActivating, "Activate Harbor-managed binary"},
		}
		activeIdx := cliManagedStageIndex(job.Stage, job.Status)
		okG, actG, pendG := "✓", "●", "○"
		if asciiUI() {
			okG, actG, pendG = "+", "*", "o"
		}
		for i, s := range stages {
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
			line := paint(fg(role), g+" "+s.label)
			if i == 0 && job.TotalBytes > 0 {
				line += paint(fg("muted"), fmt.Sprintf("  (%.1f / %.1f MB)", float64(job.Downloaded)/(1024*1024), float64(job.TotalBytes)/(1024*1024)))
			}
			p.line(ansi.Truncate(line, innerW, "…"))
		}
		if job.TotalBytes > 0 {
			p.line("")
			barW := min(36, max(12, innerW-28))
			stats := fmt.Sprintf(" %3d%%  %.1f / %.1f MB", job.Percent, float64(job.Downloaded)/(1024*1024), float64(job.TotalBytes)/(1024*1024))
			if job.SpeedBPS > 0 && job.Status == cliJobStatusRunning {
				stats += fmt.Sprintf(" · %.1f MB/s", float64(job.SpeedBPS)/(1024*1024))
			}
			p.line(ansi.Truncate(formatCLIProgressBar(job.Percent, barW)+paint(fg("value"), stats), innerW, "…"))
		}
	} else {
		p.line("")
		stateText := "● Running command…"
		stateRole := "title"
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
		p.line(ansi.Truncate(paint(fg(stateRole), cleanUI(stateText)), innerW, "…"))

		barW := min(36, max(12, innerW-20))
		if job.Status == cliJobStatusRunning {
			p.line("")
			if job.Percent > 0 {
				p.line(ansi.Truncate(formatCLIProgressBar(job.Percent, barW)+paint(fg("value"), fmt.Sprintf(" %3d%%", job.Percent)), innerW, "…"))
			} else {
				p.line(ansi.Truncate(formatCLIIndeterminateBar(job.StartedAt, barW)+paint(fg("muted"), "  running"), innerW, "…"))
			}
		} else if job.Status == cliJobStatusSucceeded {
			p.line("")
			p.line(ansi.Truncate(formatCLIProgressBar(100, barW)+paint(fg("ok"), " 100%"), innerW, "…"))
		}
	}

	// Final result callout for managed jobs too.
	if job.Method == "managed" && job.Status != cliJobStatusRunning {
		p.line("")
		switch job.Status {
		case cliJobStatusSucceeded:
			p.line(ansi.Truncate(paint(fg("ok"), "✓ "+cleanUI(firstNonEmpty(job.Message, "Update completed"))), innerW, "…"))
		case cliJobStatusFailed:
			p.line(ansi.Truncate(paint(fg("bad"), "✗ "+cleanUI(job.Error)), innerW, "…"))
			if job.TabID != "" {
				p.line(ansi.Truncate(paint(fg("muted"), "Background tab kept open — press f to inspect full output."), innerW, "…"))
			}
		case cliJobStatusCancelled:
			p.line(paint(fg("muted"), "○ Update cancelled."))
		}
	} else if job.Status == cliJobStatusFailed && job.TabID != "" {
		p.line(ansi.Truncate(paint(fg("muted"), "Background tab kept open — press f to inspect full output."), innerW, "…"))
	}

	// Live output / log tail filling remaining viewport height cleanly.
	remH := m.height - len(p.Lines) - len(bar.Lines) - 2
	if remH >= 2 && len(job.LogTail) > 0 {
		p.line("")
		label := "Output"
		if job.Method == "managed" {
			label = "Log"
		}
		ruleW := max(2, innerW-ansi.StringWidth(label)-4)
		p.line(paint(fg("border"), "── ") + paint(fg("section"), label) + paint(fg("border"), " "+strings.Repeat("─", ruleW)))
		maxLog := max(1, remH-1)
		start := max(0, len(job.LogTail)-maxLog)
		for _, ln := range job.LogTail[start:] {
			p.line(paint(fg("muted"), ansi.Truncate("  "+cleanUI(ln), innerW, "…")))
		}
	}

	// Avoid duplicating the terminal failed/succeeded callout that is already rendered above Output.
	if m.cli.notice != "" && (job.Status == cliJobStatusRunning || (!m.cli.noticeIsErr && job.Status != cliJobStatusSucceeded)) {
		role := "value"
		if m.cli.noticeIsErr {
			role = "bad"
		}
		p.line(ansi.Truncate(paint(fg(role), cleanUI(m.cli.notice)), innerW, "…"))
	}

	p.Actions = footer.Actions
	return p.finish(0)
}

func cliManagedStageIndex(stage, status string) int {
	if status == cliJobStatusSucceeded || stage == cliStageDone {
		return 4
	}
	switch stage {
	case cliStageActivating:
		return 3
	case cliStageExtracting:
		return 2
	case cliStageVerifying:
		return 1
	default:
		return 0
	}
}
