package main

import (
	"context"
	"fmt"
	"image/color"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

type sessionMotion struct {
	ctx                    context.Context
	cancel                 context.CancelFunc
	generation             uint64
	start, now, selectedAt time.Time
	selected               string
}
type motionTick uint64

func (m *harborModel) syncMotion(visible bool) tea.Cmd {
	active := false
	if visible && !colorOff() && !asciiUI() && os.Getenv("AGENT_HARBOR_REDUCED_MOTION") != "1" && m.mayHaveWorkingSession() {
		geometry := m.sessionGeometry()
		var p sessionListIndex
		if shape := m.currentStructure(); shape != nil {
			p = shape.plan(m.sessions, m.cursor, geometry.row)
		} else {
			p = newSessionListIndex(m.sessionDisplayGroups(), m.cursor, geometry.row)
		}
		start := p.scroll(*m, geometry)
		for i := p.slotAtLine(start); i < p.slots && p.line(i) < start+geometry.body; i++ {
			entry := p.entry(i)
			if !entry.isHeader && !entry.isToggle && entry.top >= start && entry.top+geometry.row <= start+geometry.body && sessionWord(entry.view) == "Working" {
				active = true
				break
			}
		}
	}
	clock := &m.motion
	if !active {
		if clock.cancel != nil {
			clock.cancel()
			*clock = sessionMotion{generation: clock.generation + 1}
		}
		return nil
	}
	if selected, ok := m.selected(); ok && selected.ID != clock.selected {
		clock.selected = selected.ID
		clock.selectedAt = time.Now()
	}
	if clock.cancel != nil {
		return nil
	}
	clock.ctx, clock.cancel = context.WithCancel(m.refreshContext)
	clock.start = time.Now()
	clock.now = clock.start
	clock.generation++
	return waitView(clock.ctx, 90*time.Millisecond, motionTick(clock.generation))
}

// A working row must come from an input row in the built-in grouping.
// A custom grouper may synthesize rows, so it always takes the precise
// viewport check. A positive here is only a hint, never proof of visibility.
func (m harborModel) mayHaveWorkingSession() bool {
	if s := m.currentStructure(); s != nil {
		return s.working
	}
	if m.sessionFrameGroups != nil {
		for _, group := range *m.sessionFrameGroups {
			for i := range group.Rows {
				if group.Rows[i].Kind == sessionRowItem && sessionWord(group.Rows[i].View) == "Working" {
					return true
				}
			}
		}
		return false
	}
	if m.grouper != nil {
		return true
	}
	for i := range m.sessions {
		if sessionWord(m.sessions[i]) == "Working" {
			return true
		}
	}
	return false
}

func (m harborModel) motionFrame(msg motionTick) (tea.Model, tea.Cmd) {
	clock := &m.motion
	if clock.ctx == nil || clock.ctx.Err() != nil || clock.generation != uint64(msg) {
		return m, nil
	}
	clock.now = time.Now()
	return m, waitView(clock.ctx, 90*time.Millisecond, msg)
}

func sessionWord(s sessionView) string {
	if s.Runtime.Presence == "observed" {
		return runtimeLabel(s.Runtime)
	}
	if s.DiscoveryWarning != "" {
		return "Offline"
	}
	if s.Runtime.Presence == "not_observed" {
		return "Not observed"
	}
	if s.Runtime.Presence != "" {
		return unobservedStatus(s.Runtime)
	}
	return orUnknown(s.Status)
}

func workingOrange(intensity float64) color.Color {
	return lipgloss.Color(fmt.Sprintf("#%02x%02x%02x", 224+int(31*intensity), 147+int(71*intensity), 80+int(92*intensity)))
}

func (m harborModel) sessionIndicator(s sessionView, row uiRowStyle, showWord bool) (string, string) {
	word := sessionWord(s)
	symbol, ascii, role := "?", "?", "idle"
	switch word {
	case "Working":
		symbol, ascii, role = "●", "~", "warn"
	case "Blocked":
		symbol, ascii, role = "●", "!", "bad"
	case "Done":
		symbol, ascii, role = "●", "+", "ok"
	case "Idle":
		symbol, ascii = "●", "."
	case "Starting":
		symbol, ascii, role = "◌", "*", "title"
	case "Stopped":
		symbol, ascii = "■", "-"
	case "Not started":
		symbol, ascii = "□", "_"
	case "Not observed":
		symbol, ascii = "◇", "/"
	case "Offline":
		symbol, ascii, role = "×", "x", "bad"
	}
	if colorOff() {
		switch word {
		case "Working":
			symbol = "◐"
		case "Blocked":
			symbol = "◆"
		case "Idle":
			symbol = "○"
		}
	}
	if asciiUI() {
		symbol = ascii
	}
	style := row.style(role)
	iconStyle := style
	if word == "Working" {
		style = style.Foreground(workingOrange(0))
		intensity := 0.4
		if m.motion.cancel != nil {
			intensity = (1 - math.Cos(2*math.Pi*m.motion.now.Sub(m.motion.start).Seconds()/1.8)) / 2
		}
		iconStyle = style.Foreground(workingOrange(intensity))
	}
	icon := paint(iconStyle, symbol)
	if !showWord {
		return icon, ""
	}
	if word != "Working" || m.motion.cancel == nil {
		return icon, paint(style, word)
	}
	origin := m.motion.start
	if s.ID == m.motion.selected {
		origin = m.motion.selectedAt
	}
	phase := math.Mod(m.motion.now.Sub(origin).Seconds(), 4) - 0.6
	if phase < 0 || phase > 1 {
		return icon, paint(style, word)
	}
	var letters strings.Builder
	for index, letter := range word {
		intensity := 0.0
		dist := math.Abs(float64(index) - (phase*10 - 2))
		if dist < 2 {
			intensity = (1 + math.Cos(math.Pi*dist/2)) / 2
		}
		letters.WriteString(paint(style.Foreground(workingOrange(intensity)), string(letter)))
	}
	return icon, letters.String()
}

func (m harborModel) groupSuffixes(bands []sessionDisplayGroup) map[string]string {
	groups := make(map[string][]*sessionView)
	for i := range bands {
		for j := range bands[i].Rows {
			r := &bands[i].Rows[j]
			if r.Kind == sessionRowItem {
				name := cleanUI(r.View.Name)
				groups[name] = append(groups[name], &r.View)
			}
		}
	}

	result := make(map[string]string)
	for _, group := range groups {
		if len(group) < 2 {
			continue
		}
		counts := map[string]int{}
		for _, view := range group {
			counts[sessionProjectShort(view.WorkingDirectory)]++
			counts["profile:"+m.profileShortLabel(view.Profile)]++
		}
		for _, view := range group {
			project := sessionProjectShort(view.WorkingDirectory)
			profile := m.profileShortLabel(view.Profile)
			choice := ""
			if counts[project] == 1 {
				choice = project
			}
			if !view.External && counts["profile:"+profile] == 1 && (choice == "" || ansi.StringWidth(profile) < ansi.StringWidth(choice)) {
				choice = profile
			}
			if choice == "" {
				for length := 1; length <= len(view.ID); length++ {
					token := view.ID[len(view.ID)-length:]
					matches := 0
					for _, other := range group {
						if strings.HasSuffix(other.ID, token) {
							matches++
						}
					}
					if matches == 1 {
						choice = token
						break
					}
				}
			}
			result[view.ID] = " · " + cleanUI(choice)
		}
	}
	return result
}

func (m harborModel) previewHeader(view sessionView, width int) []string {
	return m.previewHeaderContext(view, width, false)
}

func (m harborModel) previewHeaderContext(view sessionView, width int, expanded bool) []string {
	icon, word := m.sessionIndicator(view, uiRowStyle{}, true)
	status := icon + " " + word
	name := ansi.Truncate(cleanUI(view.Name), max(1, width-ansi.StringWidth(status)-1), "…")
	lines := []string{paint(fg("text").Bold(true), name) + strings.Repeat(" ", max(1, width-ansi.StringWidth(status)-ansi.StringWidth(name))) + status}
	lines = append(lines, m.previewProjectLine(view, width, expanded))
	lines = append(lines, m.previewMetadata(view, width, expanded)...)
	if !view.External && view.CLI == agyClient && view.AGYStatus != nil {
		lines = append(lines, m.previewAGYStatus(view.AGYStatus, width, expanded)...)
	} else if !view.External && view.CLI == "codex" && view.CodexStatus != nil {
		lines = append(lines, m.previewCodexStatus(view.CodexStatus, width, expanded)...)
	}
	if view.Runtime.Presence == "observed" && (view.Runtime.Activity == "idle" || view.Runtime.Activity == "done") && view.Runtime.BackgroundActivity != "" {
		bg := strings.TrimSpace(strings.TrimPrefix(cleanUI(view.Runtime.BackgroundActivity), "⧗"))
		if bg != "" {
			lines = append(lines, paint(fg("warn"), ansi.Truncate("Background: "+bg, width, "…")))
		}
	}
	if badge, role := sessionStatusBadge(view); badge != "" && badge != "Offline" {
		diagnosis := sessionAttention(view)
		if diagnosis == "" {
			diagnosis = badge
		}
		lines = append(lines, paint(fg(role), ansi.Truncate(cleanUI(diagnosis), width, "…")))
		if m.searchFocus != "sessions" && sessionHasRecoverableConflictChoice(view) {
			lines = append(lines, paint(fg("value"), ansi.Truncate("Press Enter to choose which conversation to resume.", width, "…")))
		}
	} else if view.Runtime.LaunchPending && !view.Runtime.InteractiveReady {
		lines = append(lines, paint(fg("muted"), ansi.Truncate("Waiting for interactive readiness", width, "…")))
	}
	return lines
}

func sessionHasRecoverableConflictChoice(view sessionView) bool {
	if view.External || view.Archived || view.Running || view.DiscoveryWarning != "" || !view.Started || view.Profile == nil {
		return false
	}
	if view.Runtime.Presence != "historical_exit" && view.Runtime.Presence != "confirmed_exit" {
		return false
	}
	if !recoveryConflict(view.session) {
		return false
	}
	candidates, err := recoveryCandidates(view.session)
	return err == nil && len(candidates) >= 2
}

func previewConnection(view sessionView) string {
	if view.External {
		return "External · connection unknown"
	}
	if view.Mode == "magpie" {
		return "Magpie"
	}
	return "Native"
}

func (m harborModel) previewBranch(view sessionView) string {
	if m.projectBranch.session == view.ID && m.projectBranch.directory == view.WorkingDirectory {
		return m.projectBranch.branch
	}
	return ""
}

func (m harborModel) previewProjectLine(view sessionView, width int, expanded bool) string {
	project := sessionProjectShort(view.WorkingDirectory)
	if expanded {
		project = previewPathDisplay(view.WorkingDirectory)
	}
	branch := m.previewBranch(view)
	if branch == "" {
		return paint(fg("title"), middleTruncate(project, width))
	}
	branchWidth := min(ansi.StringWidth(branch), max(8, width/3))
	branch = ansi.Truncate(branch, branchWidth, "…")
	project = middleTruncate(project, max(1, width-branchWidth-1))
	left := paint(fg("title"), project)
	if branch != "" {
		left += " " + paint(fg("section"), branch)
	}
	return ansi.Truncate(left, width, "")
}

func (m harborModel) previewMetadata(view sessionView, width int, expanded bool) []string {
	separator := paint(fg("muted"), " · ")
	parts := make([]string, 0, 4)
	if cli := cleanUI(view.CLI); cli != "" {
		parts = append(parts, paint(fg("key"), cli))
	}
	parts = append(parts, paint(fg("value"), previewConnection(view)))
	var routePrefix, model, observedCodexModel string
	if !view.External && view.CLI == "codex" && view.CodexStatus != nil && view.CodexStatus.Model != nil {
		observedCodexModel = formatCodexStatusModelDisplay(view.CodexStatus.Model)
	}
	if !view.External && view.Mode == "magpie" {
		route := strings.Trim(cleanUI(view.MagpieModel), "/")
		lastSlash := strings.LastIndexByte(route, '/') + 1
		model = route[lastSlash:]
		if expanded {
			routePrefix = route[:lastSlash]
			if instance := strings.Trim(cleanUI(view.InstanceID), "/"); instance != "" {
				routePrefix = instance + "/" + routePrefix
				if model == "" {
					routePrefix = instance
				}
			}
		} else if observedCodexModel != "" {
			model = observedCodexModel
		}
	} else if observedCodexModel != "" {
		model = observedCodexModel
	} else if !view.External && view.CLI == agyClient && view.AGYStatus != nil && view.AGYStatus.Model != nil {
		model = formatAGYModelDisplay(view.AGYStatus.Model)
	}
	if !expanded {
		line := strings.Join(parts, separator)
		if available := width - ansi.StringWidth(line) - ansi.StringWidth(separator); model != "" && available > 0 {
			line += separator + paint(fg("key"), previewModelSuffix(model, available))
		}
		return []string{ansi.Truncate(line, width, "…")}
	}
	if routePrefix != "" || model != "" {
		parts = append(parts, paint(fg("value"), routePrefix)+paint(fg("key"), model))
	}
	if view.Mode == "magpie" && observedCodexModel != "" && !strings.EqualFold(observedCodexModel, model) {
		parts = append(parts, paint(fg("key"), observedCodexModel))
	}
	if !view.External && (len(m.profiles) > 1 || view.Profile == nil) {
		if label := cleanUI(m.profileShortLabel(view.Profile)); label != "" {
			parts = append(parts, paint(fg("value"), label))
		}
	}
	return wrapPreviewMetadata(parts, separator, width)
}

func (m harborModel) previewAGYStatus(snap *agyStatusSnapshot, width int, expanded bool) []string {
	separator := paint(fg("muted"), " · ")
	metrics := make([]string, 0, 4)
	ctxRole := "value"
	if snap.Context != nil && snap.Context.UsedPercentage != nil {
		if *snap.Context.UsedPercentage >= 90 {
			ctxRole = "bad"
		} else if *snap.Context.UsedPercentage >= 75 {
			ctxRole = "warn"
		}
	}
	metrics = append(metrics, paint(fg(ctxRole), formatAGYContextSummary(snap.Context, expanded)))
	metrics = append(metrics, paint(fg("value"), formatAGYCachePreview(snap.Cache, expanded)))
	if !snap.UpdatedAt.IsZero() {
		metrics = append(metrics, paint(fg("muted"), formatAGYUpdatedTime(snap.UpdatedAt, time.Now())))
	}
	if expanded && snap.Email != "" {
		acct := cleanUI(snap.Email)
		if snap.PlanTier != "" {
			acct += " · " + cleanUI(snap.PlanTier)
		}
		metrics = append(metrics, paint(fg("muted"), acct))
	}
	quotas := make([]string, 0, len(snap.Quota))
	formatStyledBucketVal := func(b agyQuotaBucket) string {
		switch {
		case b.Disabled:
			return paint(fg("muted"), "disabled")
		case b.RemainingFraction != nil:
			pctText := fmt.Sprintf("%d%%", agyQuotaFractionPercent(*b.RemainingFraction))
			return paint(fg(agyQuotaFractionRole(*b.RemainingFraction)), pctText)
		case b.RemainingAmount != nil:
			return paint(fg("value"), formatAGYQuotaAmount(*b.RemainingAmount, b.Unit))
		default:
			return ""
		}
	}
	groups, extras := partitionAGYQuota(snap.Quota)
	selectedGroups := groups
	if !expanded && len(groups) > 1 {
		if activeGroup := agyModelQuotaGroup(snap.Model); activeGroup != "" {
			for _, g := range groups {
				if g.ID == activeGroup {
					selectedGroups = []agyQuotaGroup{g}
					break
				}
			}
		}
	}
	for _, g := range selectedGroups {
		var windowParts []string
		if g.Short != nil {
			if v := formatStyledBucketVal(*g.Short); v != "" {
				windowParts = append(windowParts, paint(fg("muted"), "5h ")+v)
			}
		}
		if g.Weekly != nil {
			if v := formatStyledBucketVal(*g.Weekly); v != "" {
				windowParts = append(windowParts, paint(fg("muted"), "7d ")+v)
			}
		}
		if len(windowParts) > 0 {
			quotas = append(quotas, paint(fg("muted"), g.Compact+" ")+strings.Join(windowParts, paint(fg("muted"), " ")))
		}
	}
	for _, key := range extras {
		b := snap.Quota[key]
		label := agyQuotaBucketLabel(key, b)
		if v := formatStyledBucketVal(b); v != "" {
			quotas = append(quotas, paint(fg("muted"), label+" ")+v)
		}
	}
	if !expanded {
		out := []string{ansi.Truncate(strings.Join(metrics, separator), width, "…")}
		if len(quotas) > 0 {
			out = append(out, ansi.Truncate(strings.Join(quotas, separator), width, "…"))
		}
		return out
	}
	out := wrapPreviewMetadata(metrics, separator, width)
	if len(quotas) > 0 {
		out = append(out, wrapPreviewMetadata(quotas, separator, width)...)
	}
	return out
}

func (m harborModel) previewCodexStatus(snap *codexStatusSnapshot, width int, expanded bool) []string {
	separator := paint(fg("muted"), " · ")
	metrics := make([]string, 0, 3)
	ctxRole := "value"
	if snap.Context != nil && snap.Context.UsedPercentage != nil {
		if *snap.Context.UsedPercentage >= 90 {
			ctxRole = "bad"
		} else if *snap.Context.UsedPercentage >= 75 {
			ctxRole = "warn"
		}
	}
	metrics = append(metrics, paint(fg(ctxRole), formatCodexStatusContextSummary(snap.Context, expanded)))
	metrics = append(metrics, paint(fg("value"), formatCodexStatusCachePreview(snap.Cache, expanded)))
	if !snap.UpdatedAt.IsZero() {
		metrics = append(metrics, paint(fg("muted"), formatAGYUpdatedTime(snap.UpdatedAt, time.Now())))
	}

	var billingLine string
	switch snap.Billing.Kind {
	case "official":
		if snap.Billing.Rem5h != nil || snap.Billing.Rem7d != nil {
			parts := []string{paint(fg("muted"), "Codex")}
			if snap.Billing.Rem5h != nil {
				pct := fmt.Sprintf("%d%%", roundQuotaPercent(*snap.Billing.Rem5h))
				parts = append(parts, paint(fg("muted"), "5h ")+paint(fg(codexQuotaRemainingRole(*snap.Billing.Rem5h)), pct))
			} else {
				parts = append(parts, paint(fg("muted"), "5h --"))
			}
			if snap.Billing.Rem7d != nil {
				pct := fmt.Sprintf("%d%%", roundQuotaPercent(*snap.Billing.Rem7d))
				parts = append(parts, paint(fg("muted"), "7d ")+paint(fg(codexQuotaRemainingRole(*snap.Billing.Rem7d)), pct))
			} else {
				parts = append(parts, paint(fg("muted"), "7d --"))
			}
			billingLine = strings.Join(parts, " ")
		}
	case "magpie_balance":
		if snap.Billing.ProviderLabel != "" && snap.Billing.BalanceText != "" {
			billingLine = paint(fg("title"), cleanUI(snap.Billing.ProviderLabel)) + " " + paint(fg("value"), cleanUI(snap.Billing.BalanceText)+" balance")
		}
	case "magpie_quota":
		if snap.Billing.ProviderLabel != "" && (snap.Billing.Rem5h != nil || snap.Billing.Rem7d != nil) {
			parts := []string{paint(fg("title"), cleanUI(snap.Billing.ProviderLabel))}
			if snap.Billing.Rem5h != nil {
				pct := fmt.Sprintf("%d%%", roundQuotaPercent(*snap.Billing.Rem5h))
				parts = append(parts, paint(fg("muted"), "5h ")+paint(fg(codexQuotaRemainingRole(*snap.Billing.Rem5h)), pct))
			}
			if snap.Billing.Rem7d != nil {
				pct := fmt.Sprintf("%d%%", roundQuotaPercent(*snap.Billing.Rem7d))
				parts = append(parts, paint(fg("muted"), "7d ")+paint(fg(codexQuotaRemainingRole(*snap.Billing.Rem7d)), pct))
			}
			billingLine = strings.Join(parts, " ")
		}
	case "magpie_unknown":
		if snap.Billing.ProviderLabel != "" {
			billingLine = paint(fg("title"), cleanUI(snap.Billing.ProviderLabel)) + paint(fg("muted"), " balance --")
		}
	case "waiting":
		billingLine = paint(fg("muted"), "Waiting for route")
	}

	if !expanded {
		out := []string{ansi.Truncate(strings.Join(metrics, separator), width, "…")}
		if billingLine != "" {
			out = append(out, ansi.Truncate(billingLine, width, "…"))
		}
		return out
	}
	out := wrapPreviewMetadata(metrics, separator, width)
	if billingLine != "" {
		out = append(out, wrapPreviewMetadata([]string{billingLine}, separator, width)...)
	}
	return out
}

func previewModelSuffix(model string, width int) string {
	overflow := ansi.StringWidth(model) - width
	if overflow <= 0 {
		return model
	}
	for remaining := overflow + 1; remaining > 0 && model != ""; {
		cluster, cells := ansi.FirstGraphemeCluster(model, ansi.GraphemeWidth)
		model = model[len(cluster):]
		remaining -= cells
	}
	return "…" + model
}

func wrapPreviewMetadata(parts []string, separator string, width int) []string {
	var lines []string
	line := ""
	for _, part := range parts {
		if line != "" {
			if ansi.StringWidth(line)+ansi.StringWidth(separator)+ansi.StringWidth(part) <= width {
				line += separator + part
				continue
			}
			lines = append(lines, line)
		}
		line = part
		if ansi.StringWidth(part) > width {
			offset := 0
			for _, chunk := range strings.Split(ansi.Hardwrap(ansi.Strip(part), width, true), "\n") {
				if offset != 0 {
					lines = append(lines, line)
				}
				end := offset + ansi.StringWidth(chunk)
				line = ansi.Cut(part, offset, end)
				offset = end
			}
		}
	}
	return append(lines, line)
}

func (m harborModel) sessionContentLine(row sessionRow, width int) string {
	if row.Search.Kind != sessionSearchContent || m.contentSnapshot == nil {
		return ""
	}
	const prefix = "⌕ "
	query := m.searchQuery()
	preferred := sessionMetadataMissingTerms(strings.Fields(normalizeSessionSearchText(query)), sessionSearchText(row.View))
	text, positions := sessionContentSnippet(m.contentSnapshot.Entries[row.View.ID], query, width-ansi.StringWidth(prefix), preferred...)
	if text == "" {
		return ""
	}
	text = highlightPositions(paint(fg("value"), text), positions)
	return paint(fg("muted"), chromeText(prefix)) + text
}

func (m harborModel) sessionContentNotice(row sessionRow, width int) string {
	if row.Search.Kind != sessionSearchContent || m.contentSnapshot == nil {
		return ""
	}
	key := sessionsContentNoticeKey{
		id: row.View.ID, query: m.searchQuery(), snapshot: m.contentSnapshot,
		width: width, colorOff: colorOff(), asciiUI: asciiUI(),
	}
	if line, ok := m.hitCache.lookupSessionsContentNotice(key); ok {
		return line
	}
	line := m.sessionContentLine(row, width)
	m.hitCache.storeSessionsContentNotice(key, line)
	return line
}

func (m harborModel) previewPaneHeader(row sessionRow, geometry sessionGeometry) []string {
	snippet := m.sessionContentLine(row, geometry.right)
	var lines []string
	if m.previewExpanded {
		expanded := m.previewHeaderContext(row.View, geometry.right, true)
		if previewContextHasRoom(geometry.body, len(expanded)+snippetLineCount(snippet)) {
			lines = expanded
		}
	}
	if lines == nil {
		lines = m.previewHeader(row.View, geometry.right)
	}
	lines = lines[:min(len(lines), max(0, geometry.body-2-snippetLineCount(snippet)))]
	if snippet != "" {
		lines = append(lines, snippet)
	}
	return lines
}

func snippetLineCount(snippet string) int {
	if snippet != "" {
		return 1
	}
	return 0
}

func previewPathDisplay(value string) string {
	value = cleanUI(value)
	if value == "" {
		return ""
	}
	home, err := os.UserHomeDir()
	if err == nil {
		if relative, relErr := filepath.Rel(home, value); relErr == nil && (relative == "." || relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))) {
			if relative == "." {
				return "~"
			}
			return filepath.Join("~", relative)
		}
	}
	return value
}

func middleTruncate(value string, width int) string {
	if width <= 0 {
		return ""
	}
	if ansi.StringWidth(value) <= width {
		return value
	}
	if width <= 1 {
		return "…"
	}
	remaining := width - 1
	left := (remaining + 1) / 2
	right := remaining - left
	return ansi.Cut(value, 0, left) + "…" + ansi.Cut(value, ansi.StringWidth(value)-right, ansi.StringWidth(value))
}

func (m harborModel) previewContextFits(row sessionRow, geometry sessionGeometry) bool {
	return previewContextHasRoom(geometry.body, len(m.previewHeaderContext(row.View, geometry.right, true))+snippetLineCount(m.sessionContentLine(row, geometry.right)))
}

func previewContextHasRoom(body, lines int) bool {
	return body-lines-1 >= 8
}

func (m harborModel) previewPane(row sessionRow, g sessionGeometry) ([]string, int) {
	lines := m.previewPaneHeader(row, g)
	height := g.body - len(lines) - 1
	view := row.View
	target, reason := m.presentationPreviewTarget(view)
	screen := m.preview.frame
	showingStopped := false
	if reason == "" {
		reason = "Loading terminal…"
		if _, ok := m.service.(previewReader); !ok {
			reason = "Terminal preview unavailable"
		}
		if m.preview.target == target {
			reason = m.preview.message
			if reason == "" && len(screen.lines) == 0 {
				reason = "Loading terminal…"
			}
		}
	} else if stoppedTarget, ok := m.presentationStoppedTarget(view); ok && m.preview.stoppedTarget == stoppedTarget && len(screen.lines) > 0 && !screen.capturedAt.IsZero() {
		reason = ""
		showingStopped = true
	}
	limit := max(0, len(screen.lines)-height)
	start := limit - clampScroll(m.preview.offset, 0, limit)
	label := ""
	if reason == "" {
		if showingStopped {
			label = "Last screen · " + formatStoppedPreviewTime(screen.capturedAt, previewClock())
		}
		if start > 0 {
			if label != "" {
				label += " · "
			}
			label += fmt.Sprintf("↑ %d above", start)
		}
		if screen.truncated {
			if label != "" {
				label += " · "
			}
			label += "truncated"
		}
	}
	if label != "" {
		label = "  " + label
		if ansi.StringWidth(label) > g.right {
			label = ansi.Truncate(label, g.right, "…")
		}
	}
	divider := paint(fg("border"), strings.Repeat("─", max(0, g.right-ansi.StringWidth(label)))) + paint(fg("value"), label)
	key := sessionsPreviewKey{
		header: strings.Join(lines, "\n"), divider: divider, reason: reason,
		width: g.right, height: height, offset: m.preview.offset, colorOff: colorOff(), asciiUI: asciiUI(),
	}
	var source []string
	if reason == "" {
		source = screen.lines[start:min(len(screen.lines), start+height)]
	}
	if cached, ok := m.hitCache.lookupSessionsPreview(key, source); ok {
		return cached, limit
	}
	lines = append(lines, divider)
	for index := range lines {
		lines[index] = chromeText(lines[index])
	}
	if reason != "" {
		lines = append(lines, paint(fg("muted"), chromeText(reason)))
	} else {
		for _, line := range source {
			lines = append(lines, ansi.Truncate(line, min(g.right, 1024), ""))
		}
	}
	m.hitCache.storeSessionsPreview(key, source, lines)
	return lines, limit
}

func (m harborModel) previewScrollLimit(row sessionRow, geometry sessionGeometry) int {
	capacity := geometry.body - len(m.previewPaneHeader(row, geometry)) - 1
	return max(0, len(m.preview.frame.lines)-capacity)
}
