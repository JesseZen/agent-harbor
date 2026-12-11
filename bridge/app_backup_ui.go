package main

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"charm.land/bubbles/v2/textinput"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

func (m settingsModel) backupLayout() uiPage {
	return m.backupContent().finish(m.scroll)
}

func (m settingsModel) backupContent() uiPage {
	switch m.backup.mode {
	case backupModeInit:
		return m.backupInitContent()
	case backupModeWriter:
		return m.backupWriterContent()
	case backupModeRollback:
		return m.backupRollbackContent()
	case backupModeRollbackTask:
		return m.backupRollbackTaskContent()
	case backupModeReplace:
		return m.backupReplaceContent()
	default:
		return m.backupMainContent()
	}
}

func (m settingsModel) backupActiveHitID() string {
	switch m.backup.mode {
	case backupModeInit:
		return "backup:init:" + strconv.Itoa(m.backup.initForm.focus)
	case backupModeWriter:
		return ""
	case backupModeRollbackTask:
		return "backup:rollback-password"
	case backupModeRollback:
		switch m.backup.rollback.cursor {
		case 0:
			return "backup:rb:opt:0"
		case 1:
			return "backup:rb:opt:1"
		default:
			return "backup:rb:stop"
		}
	case backupModeReplace:
		if m.backup.rollback.cursor >= 0 && m.backup.rollback.cursor <= 2 {
			return "backup:replace:project:" + strconv.Itoa(m.backup.rollback.cursor)
		}
		return "backup:replace:confirm"
	default:
		if m.backup.cursor < backupConfigRowCount {
			return "backup:cfg:" + strconv.Itoa(m.backup.cursor)
		}
		return "backup:snap:" + strconv.Itoa(m.backup.cursor-backupConfigRowCount)
	}
}

func (m *settingsModel) revealBackupSelection() {
	if !m.backupOpen {
		return
	}
	id := m.backupActiveHitID()
	page := m.backupContent()
	available := max(1, page.Height-len(page.shortcutBar().Lines))
	bodyAvail := max(1, available-page.PinnedTop)
	for _, hit := range page.Hits {
		if hit.ID == id {
			top := max(0, hit.Y-page.PinnedTop)
			if top < m.scroll {
				m.scroll = top
				if (id == "backup:cfg:0" || id == "backup:snap:0") && top > 0 {
					m.scroll = top - 1
				}
			} else if top+hit.H > m.scroll+bodyAvail {
				m.scroll = top + hit.H - bodyAvail
			}
			m.scroll = max(0, m.scroll)
			return
		}
	}
}

func (m settingsModel) backupStatusBandMeta() string {
	if m.backup.busy {
		if m.backup.busyLabel != "" {
			return m.backup.busyLabel
		}
		return "Working…"
	}
	if m.backup.loadingOverview && !m.backup.loaded {
		return "Loading…"
	}
	if m.backup.hasUnsaved() {
		return "Unsaved changes"
	}
	if m.backup.loaded {
		return formatBackupOverviewSummary(m.backup.overview)
	}
	if m.backupSummary != "" {
		return m.backupSummary
	}
	return "Not configured"
}

func (m settingsModel) backupStatusDiagnostic() (string, string) {
	if m.backup.busy {
		label := m.backup.busyLabel
		if label == "" {
			label = "Working…"
		}
		return "brand", "⏳ " + label
	}
	if m.backup.unsavedWarn && m.backup.hasUnsaved() {
		msg := m.backup.notice
		if msg == "" {
			msg = "Unsaved backup changes — press ^S to save, or Esc again to discard."
		}
		return "bad", "⚠ " + msg
	}
	if m.backup.notice != "" {
		if m.backup.noticeErr {
			return "bad", "⚠ " + m.backup.notice
		}
		return "value", m.backup.notice
	}
	if !m.backup.loaded {
		return "", ""
	}
	for _, tool := range m.backup.overview.Tools {
		if tool.Required && !tool.Available {
			msg := fmt.Sprintf("Missing required tool: %s", tool.Name)
			if tool.Error != "" {
				msg += " (" + tool.Error + ")"
			}
			return "warn", "⚠ " + msg
		}
	}
	if m.backup.overview.Configured && m.backup.overview.Config != nil {
		if !m.backup.overview.RepositoryReady && m.backup.overview.RepositoryNotice != "" {
			return "warn", "⚠ " + m.backup.overview.RepositoryNotice
		}
		if m.backup.writerPending() && m.backup.overview.ActiveBackup == nil {
			return "warn", "⚠ Backup writes paused. Review the repository to take over."
		}
		if m.backup.overview.Status.LastState == "error" && m.backup.overview.Status.LastError != "" {
			return "bad", "⚠ Last backup failed: " + m.backup.overview.Status.LastError
		}
	}
	return "", ""
}

func (m settingsModel) backupLineWidth(pageWidth int) int {
	lineW := max(1, pageWidth-2)
	if pageWidth < 90 && pageWidth > 16 {
		lineW = pageWidth - 3
	}
	return lineW
}

func (m settingsModel) backupMainContent() uiPage {
	p := newUIPage(m.width, m.height)
	p.line(paint(fg("brand"), "⚓ Settings › Snapshots & backup"))
	p.PinnedTop = 1

	origH := p.Height
	p.Height = max(origH, 10000)

	switch {
	case p.Width >= 70:
		p.FieldColumn = 28
	case p.Width >= 52:
		p.FieldColumn = 27
	default:
		p.FieldColumn = 22
	}
	lineW := m.backupLineWidth(p.Width)

	p.groupBand("Configuration", m.backupStatusBandMeta())

	repoVal := "Not configured"
	if m.backup.hasConfig && strings.TrimSpace(m.backup.draftCfg.Repository) != "" {
		repoVal = m.backup.draftCfg.Repository
	}
	p.controlRow(uiControlRow{
		ID:         "backup:cfg:0",
		Label:      "Repository",
		Value:      repoVal,
		Cursor:     m.backup.cursor == backupRowRepo,
		Hovered:    m.hover == "backup:cfg:0",
		ActivePane: true,
		Drill:      true,
	})

	schedSegs := []string{"Manual", "5m", "15m", "30m", "60m"}
	schedIdx := slices.Index(backupSchedulePresets, m.backup.draftCfg.ScheduleMinutes)
	if schedIdx < 0 {
		schedSegs = nil
		schedIdx = 0
	}
	p.controlRow(uiControlRow{
		ID:         "backup:cfg:1",
		Label:      "Schedule",
		Value:      formatBackupScheduleValue(m.backup.draftCfg.ScheduleMinutes),
		Segments:   schedSegs,
		SegmentIdx: schedIdx,
		Cursor:     m.backup.cursor == backupRowSchedule,
		Hovered:    strings.HasPrefix(m.hover, "backup:cfg:1"),
		ReadOnly:   !m.backup.hasConfig,
		Modified:   m.backup.configRowModified(backupRowSchedule),
		ActivePane: true,
		Stepper:    true,
	})

	onOffVal := func(v bool) (string, int) {
		if v {
			return "On", 0
		}
		return "Off", 1
	}

	autoStopVal, autoStopIdx := onOffVal(m.backup.draftCfg.AutoOnStop)
	p.controlRow(uiControlRow{
		ID:         "backup:cfg:2",
		Label:      "On workspace/session stop",
		Value:      autoStopVal,
		Segments:   []string{"On", "Off"},
		SegmentIdx: autoStopIdx,
		Cursor:     m.backup.cursor == backupRowAutoStop,
		Hovered:    strings.HasPrefix(m.hover, "backup:cfg:2"),
		ReadOnly:   !m.backup.hasConfig,
		Modified:   m.backup.configRowModified(backupRowAutoStop),
		ActivePane: true,
		Stepper:    true,
	})

	preUpVal, preUpIdx := onOffVal(m.backup.draftCfg.AutoPreUpdate)
	p.controlRow(uiControlRow{
		ID:         "backup:cfg:3",
		Label:      "Before ah update",
		Value:      preUpVal,
		Segments:   []string{"On", "Off"},
		SegmentIdx: preUpIdx,
		Cursor:     m.backup.cursor == backupRowPreUpdate,
		Hovered:    strings.HasPrefix(m.hover, "backup:cfg:3"),
		ReadOnly:   !m.backup.hasConfig,
		Modified:   m.backup.configRowModified(backupRowPreUpdate),
		ActivePane: true,
		Stepper:    true,
	})

	projVal, projIdx := onOffVal(m.backup.draftCfg.IncludeProjects)
	p.controlRow(uiControlRow{
		ID:         "backup:cfg:4",
		Label:      "Include projects",
		Value:      projVal,
		Segments:   []string{"On", "Off"},
		SegmentIdx: projIdx,
		Cursor:     m.backup.cursor == backupRowProjects,
		Hovered:    strings.HasPrefix(m.hover, "backup:cfg:4"),
		ReadOnly:   !m.backup.hasConfig,
		Modified:   m.backup.configRowModified(backupRowProjects),
		ActivePane: true,
		Stepper:    true,
	})

	credsVal, credsIdx := "Off", 0
	if m.backup.draftCfg.IncludeCredentials {
		credsVal, credsIdx = "On", 1
	}
	p.controlRow(uiControlRow{
		ID:         "backup:cfg:5",
		Label:      "Include credentials",
		Value:      credsVal,
		Segments:   []string{"Off", "On"},
		SegmentIdx: credsIdx,
		Cursor:     m.backup.cursor == backupRowCredentials,
		Hovered:    strings.HasPrefix(m.hover, "backup:cfg:5"),
		ReadOnly:   !m.backup.hasConfig,
		Modified:   m.backup.configRowModified(backupRowCredentials),
		ActivePane: true,
		Stepper:    true,
	})

	if m.backup.draftCfg.IncludeCredentials {
		uiWrapRoleLines(&p, "⚠ Encrypted in restic repo: stores Profile logins & Magpie data.", "warn")
	}

	if role, diag := m.backupStatusDiagnostic(); diag != "" {
		st := fg(role)
		if role == "bad" {
			st = st.Bold(true)
		}
		p.line(paint(st, ansi.Truncate(cleanUI(diag), lineW, "…")))
	}

	countMeta := "Not configured"
	switch {
	case m.backup.loadingSnapshots:
		countMeta = "Loading…"
	case m.backup.hasConfig || len(m.backup.snapshots) > 0:
		if len(m.backup.snapshots) == 1 {
			countMeta = "1 snapshot"
		} else {
			countMeta = fmt.Sprintf("%d snapshots", len(m.backup.snapshots))
		}
	}
	p.groupBand("Recent snapshots", countMeta)

	switch {
	case m.backup.loadingSnapshots && len(m.backup.snapshots) == 0:
		p.emptyState("Loading snapshots…")
	case !m.backup.hasConfig && len(m.backup.snapshots) == 0:
		p.emptyState("Configure a repository above to create and browse snapshots.")
	case m.backup.snapshotsErr != "":
		p.emptyState("Snapshots unavailable: " + m.backup.snapshotsErr)
	case len(m.backup.snapshots) == 0:
		p.emptyState("No completed snapshots yet. Press b to back up now.")
	default:
		for i, snap := range m.backup.snapshots {
			m.renderBackupSnapshotRow(&p, i, snap, lineW)
		}
	}

	p.Height = origH
	m.attachBackupMainFooter(&p)
	return p
}

func (m settingsModel) renderBackupSnapshotRow(p *uiPage, idx int, snap backupSnapshot, lineW int) {
	y := len(p.Lines)
	id := "backup:snap:" + strconv.Itoa(idx)
	row := uiRowStyle{
		cursor:  m.backup.cursor == backupConfigRowCount+idx,
		hovered: m.hover == id,
	}

	shortID := shortBackupID(snap.ShortID, snap.ID)
	if shortID == "" {
		shortID = "unknown"
	}
	timeFmt := "01-02 15:04"
	if lineW >= 54 {
		timeFmt = "2006-01-02 15:04"
	}
	ts := ""
	if !snap.Time.IsZero() {
		ts = snap.Time.Local().Format(timeFmt)
	}
	trigger := strings.TrimSpace(snap.Trigger)
	if trigger == "" {
		trigger = backupTriggerManual
	}

	tagParts := []string{}
	if host := strings.TrimSpace(snap.Hostname); host != "" {
		tagParts = append(tagParts, host)
	}
	if ws := strings.TrimSpace(snap.WorkspaceID); ws != "" {
		shortWS := ws
		if len(shortWS) > 8 {
			shortWS = shortWS[:8]
		}
		tagParts = append(tagParts, "ws:"+shortWS)
	}
	tagText := strings.Join(tagParts, " · ")

	used := 0
	var b strings.Builder
	writeSeg := func(text string, st lipgloss.Style) {
		if used >= lineW || text == "" {
			return
		}
		fitted := ansi.Truncate(text, lineW-used, "…")
		w := ansi.StringWidth(fitted)
		if w == 0 {
			return
		}
		b.WriteString(paint(st, fitted))
		used += w
	}

	idStyle := row.style("text")
	if row.cursor {
		idStyle = idStyle.Bold(true)
	}
	writeSeg(row.marker()+cleanUI(shortID), idStyle)
	if ts != "" && lineW-used >= 6 {
		writeSeg("  "+ts, row.style("value"))
	}
	if lineW-used >= 5 {
		writeSeg("  "+cleanUI(trigger), row.style("section"))
	}
	if tagText != "" && lineW-used >= 6 {
		writeSeg("  "+cleanUI(tagText), row.style("muted"))
	}
	if used < lineW {
		b.WriteString(paint(row.style("muted"), strings.Repeat(" ", lineW-used)))
	}
	p.line(b.String())
	p.hit(id, 1, y, lineW, 1)
}

func (m settingsModel) attachBackupMainFooter(p *uiPage) {
	if m.backup.busy {
		return
	}
	actions := make([]uiAction, 0, 6)
	if m.backup.hasUnsaved() {
		actions = append(actions, uiAction{ID: "backup:save", Key: "Ctrl+S", Label: "Save", Primary: true})
	}
	if job := m.backup.overview.LatestRollback; job != nil {
		actions = append(actions, uiAction{ID: "backup:rollback-status", Key: "u", Label: "Rollback status", Primary: job.pending() && !m.backup.hasUnsaved()})
	}
	backupLabel := "Backup now"
	if job := m.backup.overview.ActiveBackup; job != nil {
		backupLabel = backupTaskAction(*job)
	} else if m.backup.writerPending() {
		backupLabel = "Take over & back up"
		if _, scoped, _ := parseWorkspaceS3(m.backup.savedCfg.Repository); scoped {
			backupLabel = "Start first backup"
		}
	}
	actions = append(actions, uiAction{ID: "backup:now", Key: "b", Label: backupLabel, Primary: !m.backup.hasUnsaved() && m.backup.cursor < backupConfigRowCount})
	if m.backup.cursor >= backupConfigRowCount && len(m.backup.snapshots) > 0 {
		actions = append(actions, uiAction{ID: "backup:enter", Key: "Enter", Label: "Inspect / Restore", Primary: !m.backup.hasUnsaved()})
		idx := m.backup.cursor - backupConfigRowCount
		if idx >= 0 && idx < len(m.backup.snapshots) && m.backupCanReplace(m.backup.snapshots[idx]) {
			actions = append(actions, uiAction{ID: "backup:replace", Key: "w", Label: "Replace workspace"})
		}
	}
	actions = append(actions,
		uiAction{ID: "backup:config", Key: "c", Label: "Configure repo"},
		uiAction{ID: "backup:refresh", Key: "r", Label: "Refresh"},
		uiAction{ID: "backup:back", Key: "Esc", Label: "Back"},
	)
	p.shortcuts(actions, "")
	if m.backup.hasConfig && m.backup.cursor >= backupRowSchedule && m.backup.cursor < backupConfigRowCount {
		p.Hint = "←→/hl change · ↑↓/jk select"
	} else {
		p.Hint = "↑↓/jk select"
	}
}

func (m settingsModel) backupInitContent() uiPage {
	p := newUIPage(m.width, m.height)
	p.line(paint(fg("brand"), "⚓ Settings › Snapshots & backup › Repository"))
	p.PinnedTop = 1

	origH := p.Height
	p.Height = max(origH, 10000)

	boxW := p.Width
	if origH < 25 && p.Width > 14 {
		boxW = p.Width - 1
	}
	lineW := m.backupLineWidth(p.Width)

	type textFieldSpec struct {
		idx         int
		label       string
		placeholder string
		input       textinput.Model
		masked      bool
	}
	pwIn := m.backup.initForm.passwordInput
	pwIn.EchoMode = textinput.EchoPassword
	if asciiUI() {
		pwIn.EchoCharacter = '*'
	} else {
		pwIn.EchoCharacter = '•'
	}
	fields := []textFieldSpec{
		{
			idx:         initFieldRepo,
			label:       "Repository URI",
			placeholder: "/Volumes/SSD/harbor or rclone:remote:harbor",
			input:       m.backup.initForm.repoInput,
		},
		{
			idx:         initFieldPassword,
			label:       "Password (managed repo.key)",
			placeholder: "Enter encryption password (or use file below)",
			input:       pwIn,
			masked:      true,
		},
		{
			idx:         initFieldPasswordFile,
			label:       "Password file path (optional)",
			placeholder: "/path/to/0600-password-file",
			input:       m.backup.initForm.passwordFileInput,
		},
		{
			idx:         initFieldRcloneConfig,
			label:       "Rclone config (optional)",
			placeholder: "/path/to/rclone.conf",
			input:       m.backup.initForm.rcloneConfigInput,
		},
	}

	for _, f := range fields {
		startY := len(p.Lines)
		focused := m.backup.initForm.focus == f.idx
		id := "backup:init:" + strconv.Itoa(f.idx)
		hovered := m.hover == id
		mark := "  "
		role := "text"
		if focused {
			mark = "> "
			role = "brand"
		}
		st := fg(role)
		if focused {
			st = st.Bold(true)
		}
		if hovered {
			st = st.Background(lipgloss.Color(harborPalette["selBg"]))
		}
		p.line(paint(st, ansi.Truncate(mark+cleanUI(f.label), lineW, "…")))
		for _, boxLine := range strings.Split(boxedInput(f.input, boxW, f.placeholder, "", focused), "\n") {
			p.line(boxLine)
		}
		p.hit(id, 1, startY, max(1, boxW-2), 4)
	}

	p.FieldColumn = 22
	credsVal, credsIdx := "Off", 0
	if m.backup.initForm.includeCredentials {
		credsVal, credsIdx = "On", 1
	}
	p.controlRow(uiControlRow{
		ID:         "backup:init:4",
		Label:      "Include credentials",
		Value:      credsVal,
		Segments:   []string{"Off", "On"},
		SegmentIdx: credsIdx,
		Cursor:     m.backup.initForm.focus == initFieldIncludeCreds,
		Hovered:    strings.HasPrefix(m.hover, "backup:init:4"),
		ActivePane: true,
		Stepper:    true,
	})
	if m.backup.initForm.includeCredentials {
		uiWrapRoleLines(&p, "⚠ Encrypted in restic repo: stores Profile logins & Magpie data.", "warn")
	}

	if m.backup.busy {
		p.line(paint(fg("brand"), ansi.Truncate("⏳ "+cleanUI(m.backup.busyLabel), lineW, "…")))
	} else if m.backup.initForm.errMsg != "" {
		p.line(paint(fg("bad").Bold(true), ansi.Truncate("⚠ "+cleanUI(m.backup.initForm.errMsg), lineW, "…")))
	}

	p.Height = origH
	if !m.backup.busy {
		p.shortcuts([]uiAction{
			{ID: "backup:init:submit", Key: "Ctrl+S", Label: "Initialize repo", Primary: true},
			{ID: "backup:back", Key: "Esc", Label: "Cancel"},
		}, "")
		p.Hint = "↵ initialize · ↑↓/⇥ fields"
	}
	return p
}

func (m settingsModel) backupRollbackTaskContent() uiPage {
	p := newUIPage(m.width, m.height)
	p.line(paint(fg("brand"), "⚓ Settings › Rollback status"))
	p.PinnedTop = 1
	task := m.backup.rollbackTask
	job := task.job
	if job.pending() {
		phase := rollbackTaskPhase(job)
		role := "brand"
		if task.resuming {
			phase = "Resuming rollback…"
		} else if job.AwaitingCredentials {
			role = "warn"
		}
		uiWrapRoleLines(&p, phase, role)
		if job.Request != nil {
			uiWrapRoleLines(&p, "Snapshot "+shortBackupID("", job.Request.SnapshotID), "muted")
		}
		if rollbackPasswordRequired(job) && !task.resuming {
			p.FieldColumn = 23
			p.inlineInputRow("backup:rollback-password", "Repository password", task.password, "Password", m.hover == "backup:rollback-password")
		}
	} else {
		message, failed := rollbackTaskOutcome(job)
		role := "ok"
		if failed {
			role = "bad"
		}
		uiWrapRoleLines(&p, message, role)
		if job.Result != nil {
			for _, warning := range job.Result.Warnings {
				uiWrapRoleLines(&p, warning, "warn")
			}
		}
	}
	if task.err != "" {
		uiWrapRoleLines(&p, task.err, "warn")
	}
	actions := []uiAction{{ID: "backup:back", Key: "Esc", Label: "Back"}}
	if job.AwaitingCredentials && !task.resuming {
		actions = append([]uiAction{{ID: "backup:rollback-resume", Key: "Enter", Label: "Resume rollback", Primary: true}}, actions...)
	}
	p.shortcuts(actions, "")
	return p
}

func (m settingsModel) backupWriterContent() uiPage {
	writer := m.backup.writer
	p := newUIPage(m.width, m.height)
	_, scoped, _ := parseWorkspaceS3(writer.repository)
	title, confirm := "Take over backup writes", "Take over & back up"
	if scoped {
		title, confirm = "First backup for this workspace", "Start first backup"
	}
	p.line(paint(fg("brand"), title))
	p.PinnedTop = 1
	height := p.Height
	p.Height = max(height, 10000)

	const column = 16
	actions := []uiAction{{ID: "backup:back", Key: "Esc", Label: "Back"}}
	switch {
	case m.backup.busy:
		uiWrapRoleLines(&p, m.backup.busyLabel, "brand")
	case writer.review != nil:
		latest := writer.review.Latest
		label := "None"
		if latest.ID != "" {
			label = latest.ID + " · " + latest.Time.Local().Format("2006-01-02 15:04")
		}
		if ansi.StringWidth(label)+column <= uiNarrowSafeWidth(p.Width) {
			uiReadOnlyKV(&p, "Latest backup", label, column)
		} else {
			uiReadOnlyKV(&p, "Latest backup", "", column)
			uiWrapRoleLines(&p, label, "value")
		}
		if !scoped {
			uiWrapRoleLines(&p, "Stop backups on the old workspace before continuing.", "warn")
		}
		if writer.returnMode == backupModeInit {
			confirm = "Take over writes"
			if scoped {
				confirm = "Enable backup writes"
			}
			uiWrapRoleLines(&p, "To recover old sessions, run ah restore first.", "muted")
		}
		if writer.message != "" {
			uiWrapRoleLines(&p, writer.message, "warn")
		}
		actions = append([]uiAction{{ID: "backup:writer:confirm", Key: "y", Label: confirm, Primary: true}}, actions...)
	case writer.message != "":
		uiWrapRoleLines(&p, writer.message, "bad")
	default:
		uiWrapRoleLines(&p, "Reading latest backup…", "muted")
	}
	if ansi.StringWidth(writer.repository)+column <= uiNarrowSafeWidth(p.Width) {
		uiReadOnlyKV(&p, "Repository", writer.repository, column)
	} else {
		uiReadOnlyKV(&p, "Repository", "", column)
		uiWrapRoleLines(&p, writer.repository, "value")
	}
	p.Height = height
	if !m.backup.busy {
		p.shortcuts(actions, "")
	}
	return p
}

func (m settingsModel) backupRollbackContent() uiPage {
	rb := m.backup.rollback
	shortID := shortBackupID(rb.snapshot.ShortID, rb.snapshot.ID)
	if shortID == "" {
		shortID = "snapshot"
	}

	p := newUIPage(m.width, m.height)
	p.line(paint(fg("brand"), "⚓ Settings › Snapshots & backup › "+cleanUI(shortID)))
	p.PinnedTop = 1

	origH := p.Height
	p.Height = max(origH, 10000)
	lineW := m.backupLineWidth(p.Width)

	metaParts := []string{shortID}
	if !rb.snapshot.Time.IsZero() {
		metaParts = append(metaParts, rb.snapshot.Time.Local().Format("2006-01-02 15:04"))
	}
	trigger := strings.TrimSpace(rb.snapshot.Trigger)
	if trigger == "" {
		trigger = backupTriggerManual
	}
	metaParts = append(metaParts, trigger)
	if host := strings.TrimSpace(rb.snapshot.Hostname); host != "" {
		metaParts = append(metaParts, host)
	}
	p.line(paint(fg("text"), ansi.Truncate("  "+cleanUI(strings.Join(metaParts, " · ")), lineW, "…")))

	if origH >= 16 {
		p.groupBand("Rollback target", "")
	}

	p.choiceRow(uiChoiceRow{
		ID:    "backup:rb:opt:0",
		Key:   "1",
		Label: "Restore Harbor state & Profiles only",
		Wrap:  true,
		Row: uiRowStyle{
			cursor:   rb.cursor == 0,
			selected: !rb.overwriteProjects,
			hovered:  m.hover == "backup:rb:opt:0",
		},
	})
	p.choiceRow(uiChoiceRow{
		ID:    "backup:rb:opt:1",
		Key:   "2",
		Label: "Overwrite project files and restore Harbor state & Profiles",
		Wrap:  true,
		Row: uiRowStyle{
			cursor:   rb.cursor == 1,
			selected: rb.overwriteProjects,
			hovered:  m.hover == "backup:rb:opt:1",
		},
	})

	toggleY := len(p.Lines)
	toggleRow := uiRowStyle{
		cursor:   rb.cursor == 2,
		selected: rb.stopRunning,
		hovered:  m.hover == "backup:rb:stop",
	}
	box := "[ ]"
	if rb.stopRunning {
		box = "[x]"
	}
	toggleText := toggleRow.marker() + box + " Stop running sessions"
	toggleStyle := toggleRow.style("text")
	if toggleRow.cursor {
		toggleStyle = toggleStyle.Bold(true)
	}
	fitted := ansi.Truncate(toggleText, lineW, "…")
	padded := fitted + strings.Repeat(" ", max(0, lineW-ansi.StringWidth(fitted)))
	p.line(paint(toggleStyle, padded))
	p.hit("backup:rb:stop", 1, toggleY, lineW, 1)

	switch {
	case rb.previewLoading:
		p.emptyState("Inspecting snapshot manifest (--dry-run)…")
	case rb.previewErr != "":
		p.line(paint(fg("bad"), ansi.Truncate("  ⚠ Preview failed: "+cleanUI(rb.previewErr), lineW, "…")))
	case rb.previewReady():
		prev := rb.preview
		modeLabel := "Same-host rollback"
		if prev.Mode == "cross_host_restore" {
			modeLabel = "Cross-host restore"
		}
		profilesCount := prev.ReboundProfiles
		sessionsCount := prev.RestoredSessions
		if prev.Manifest != nil {
			if profilesCount == 0 {
				profilesCount = len(prev.Manifest.Profiles)
			}
			if sessionsCount == 0 {
				sessionsCount = prev.Manifest.SessionsCount
			}
		}
		summary := fmt.Sprintf("  %s · %d profiles · %d sessions · %d projects", modeLabel, profilesCount, sessionsCount, len(prev.Projects))
		uiWrapRoleLines(&p, summary, "value")
		if prev.Manifest != nil && prev.Manifest.IncludeCredentials {
			uiWrapRoleLines(&p, "⚠ Includes encrypted Profile credentials & Magpie data.", "warn")
		}
		if len(prev.Projects) > 0 {
			maxShow := 2
			if origH >= 24 {
				maxShow = 4
			}
			for i, proj := range prev.Projects {
				if i >= maxShow {
					p.line(paint(fg("muted"), fmt.Sprintf("  +%d more project(s)", len(prev.Projects)-maxShow)))
					break
				}
				state := "kept untouched"
				role := "muted"
				if proj.WillWrite {
					if proj.ExistingNonEmpty {
						state = "will overwrite existing files"
						role = "warn"
					} else {
						state = "will restore"
						role = "value"
					}
				}
				projLine := fmt.Sprintf("  • %s (%d files · %s)", cleanUI(proj.TargetPath), proj.FileCount, state)
				p.line(paint(fg(role), ansi.Truncate(projLine, lineW, "…")))
			}
		}
		for i, w := range prev.Warnings {
			if i >= 2 {
				break
			}
			p.line(paint(fg("warn"), ansi.Truncate("  ⚠ "+cleanUI(w), lineW, "…")))
		}
	}

	if m.backup.busy {
		p.line(paint(fg("brand"), ansi.Truncate("⏳ "+cleanUI(m.backup.busyLabel), lineW, "…")))
	} else if rb.errMsg != "" {
		p.line(paint(fg("bad").Bold(true), ansi.Truncate("⚠ "+cleanUI(rb.errMsg), lineW, "…")))
	}

	p.Height = origH
	if !m.backup.busy {
		disabled := ""
		if rb.previewErr != "" {
			disabled = "preview failed"
		} else if !rb.previewReady() {
			disabled = "loading preview"
		}
		actions := []uiAction{
			{ID: "backup:rb:execute", Key: "Enter", Label: "Execute rollback", Primary: true, Disabled: disabled},
			{ID: "backup:rb:stop", Key: "x", Label: "Stop running"},
		}
		if rb.previewErr != "" {
			actions = append(actions, uiAction{ID: "backup:rb:refresh", Key: "r", Label: "Re-preview"})
		}
		actions = append(actions, uiAction{ID: "backup:back", Key: "Esc", Label: "Back"})
		p.shortcuts(actions, "")
		p.Hint = "1/2 target · ↑↓/jk select"
	}
	return p
}

func (m settingsModel) backupReplaceContent() uiPage {
	rb := m.backup.rollback
	shortID := shortBackupID(rb.snapshot.ShortID, rb.snapshot.ID)
	p := newUIPage(m.width, m.height)
	p.line(paint(fg("brand"), "⚓ Settings › Snapshots & backup › Replace workspace"))
	p.PinnedTop = 1
	origH := p.Height
	p.Height = max(origH, 10000)
	lineW := m.backupLineWidth(p.Width)

	meta := []string{shortID}
	if !rb.snapshot.Time.IsZero() {
		meta = append(meta, rb.snapshot.Time.Local().Format("2006-01-02 15:04"))
	}
	if rb.snapshot.Trigger != "" {
		meta = append(meta, rb.snapshot.Trigger)
	}
	p.line(paint(fg("text"), ansi.Truncate("  "+cleanUI(strings.Join(meta, " · ")), lineW, "…")))
	p.groupBand("Workspace replacement", "Explicit confirmation")
	uiWrapRoleLines(&p, "Snapshot workspace: "+rb.snapshot.WorkspaceID, "value")
	uiWrapRoleLines(&p, "Current workspace: "+rb.targetWorkspaceID, "value")
	uiWrapRoleLines(&p, "Will replace Harbor state, Profiles, session records and selected managed configuration.", "warn")
	uiWrapRoleLines(&p, "Verified managed sessions below will stop before state is switched.", "text")
	uiWrapRoleLines(&p, "Current workspace ID, remote context, Herdr startup entry and state directory remain.", "muted")
	uiWrapRoleLines(&p, "Backup writes stay paused until the existing takeover confirmation.", "warn")

	if rb.previewLoading {
		p.emptyState("Inspecting snapshot and current workspace…")
	} else if rb.previewErr != "" {
		p.line(paint(fg("bad"), ansi.Truncate("  ⚠ Preview failed: "+cleanUI(rb.previewErr), lineW, "…")))
	} else if rb.previewReady() {
		if rb.preview.Manifest != nil && rb.preview.Manifest.IncludeCredentials {
			uiWrapRoleLines(&p, "⚠ Snapshot includes encrypted client credentials and managed gateway data.", "warn")
		}
		if len(rb.preview.StopSessions) == 0 {
			p.line(paint(fg("muted"), "  Sessions to stop: none"))
		} else {
			p.line(paint(fg("section"), fmt.Sprintf("  Sessions to stop: %d verified managed session(s)", len(rb.preview.StopSessions))))
			for _, session := range rb.preview.StopSessions {
				label := strings.TrimSpace(session.Name)
				if label == "" {
					label = shortBackupID("", session.ID)
				}
				if session.Client != "" {
					label += " · " + session.Client
				}
				if session.State != "" {
					label += " · " + session.State
				}
				p.line(paint(fg("value"), ansi.Truncate("  • "+cleanUI(label), lineW, "…")))
			}
		}
		if rb.preview.StopManagedMagpie {
			p.line(paint(fg("warn"), "  Managed Magpie gateway: will stop"))
		}
	}

	p.groupBand("Project files", "Shared configuration stays untouched")
	labels := []string{"Keep current project files", "Restore into new sibling directories", "Overwrite existing project files"}
	for i, label := range labels {
		id := "backup:replace:project:" + strconv.Itoa(i)
		p.choiceRow(uiChoiceRow{ID: id, Key: strconv.Itoa(i + 1), Label: label, Wrap: true,
			Row: uiRowStyle{cursor: rb.projectMode == i, selected: rb.projectMode == i, hovered: m.hover == id}})
	}
	if rb.projectMode == 2 {
		box := "[ ]"
		if rb.overwriteConfirmed {
			box = "[x]"
		}
		line := ansi.Truncate("> "+box+" Confirm overwrite of existing project files", lineW, "…")
		p.line(paint(fg("warn"), line))
		p.hit("backup:replace:confirm", 1, len(p.Lines)-1, lineW, 1)
	}
	if rb.previewReady() && len(rb.preview.Projects) > 0 {
		for i, project := range rb.preview.Projects {
			if i == 3 {
				p.line(paint(fg("muted"), fmt.Sprintf("  +%d project(s)", len(rb.preview.Projects)-i)))
				break
			}
			state, role := "kept untouched", "muted"
			if project.WillWrite {
				state, role = "restored", "value"
				if project.ExistingNonEmpty {
					state, role = "overwrites existing files", "warn"
				}
			}
			line := fmt.Sprintf("  • %s (%d files · %s)", project.TargetPath, project.FileCount, state)
			p.line(paint(fg(role), ansi.Truncate(cleanUI(line), lineW, "…")))
		}
		for i, warning := range rb.preview.Warnings {
			if i == 2 {
				break
			}
			p.line(paint(fg("warn"), ansi.Truncate("  ⚠ "+cleanUI(warning), lineW, "…")))
		}
	}
	if m.backup.busy {
		p.line(paint(fg("brand"), ansi.Truncate("⏳ "+cleanUI(m.backup.busyLabel), lineW, "…")))
	} else if rb.errMsg != "" {
		p.line(paint(fg("bad").Bold(true), ansi.Truncate("⚠ "+cleanUI(rb.errMsg), lineW, "…")))
	}

	p.Height = origH
	if !m.backup.busy {
		disabled := ""
		if rb.previewErr != "" {
			disabled = "preview failed"
		} else if !rb.previewReady() {
			disabled = "loading preview"
		} else if rb.projectMode == 2 && !rb.overwriteConfirmed {
			disabled = "confirm project overwrite with o"
		}
		actions := []uiAction{{ID: "backup:replace:execute", Key: "Enter", Label: "Replace workspace", Primary: true, Disabled: disabled}}
		if rb.projectMode == 2 {
			label := "Confirm overwrite"
			if rb.overwriteConfirmed {
				label = "Overwrite confirmed"
			}
			actions = append(actions, uiAction{ID: "backup:replace:confirm", Key: "o", Label: label})
		}
		if rb.previewErr != "" {
			actions = append(actions, uiAction{ID: "backup:replace:refresh", Key: "r", Label: "Re-preview"})
		}
		actions = append(actions, uiAction{ID: "backup:back", Key: "Esc", Label: "Back"})
		p.shortcuts(actions, "")
		p.Hint = "1/2/3 projects · PgUp/PgDn scroll · o confirms overwrite"
	}
	return p
}

func (m settingsModel) backupDetailsText() string {
	var lines []string
	if m.backup.overview.Configured && m.backup.overview.Config != nil {
		cfg := m.backup.overview.Config
		lines = append(lines,
			"Repository: "+cleanUI(cfg.Repository),
			"Schedule: "+formatBackupScheduleValue(cfg.ScheduleMinutes),
			fmt.Sprintf("Write authorized: %v", cfg.WriteAuthorized),
			fmt.Sprintf("Include projects: %v", cfg.IncludeProjects),
			fmt.Sprintf("Include credentials: %v", cfg.IncludeCredentials),
		)
		if cfg.PasswordFile != "" {
			lines = append(lines, "Password file: "+cleanUI(cfg.PasswordFile))
		} else if m.backup.overview.HasManagedRepoKey {
			lines = append(lines, "Password source: managed backup/repo.key")
		}
		if cfg.RcloneConfig != "" {
			lines = append(lines, "Rclone config: "+cleanUI(cfg.RcloneConfig))
		}
	} else {
		lines = append(lines, "Status: Backup repository is not configured.")
	}
	if m.backup.overview.RepositoryNotice != "" {
		lines = append(lines, "⚠ "+cleanUI(m.backup.overview.RepositoryNotice))
	}
	if m.backup.overview.Status.LastError != "" {
		lines = append(lines, "⚠ Last error: "+cleanUI(m.backup.overview.Status.LastError))
	}
	for _, w := range m.backup.overview.Status.LastWarnings {
		lines = append(lines, "⚠ "+cleanUI(w))
	}
	if m.backup.notice != "" {
		lines = append(lines, "Notice: "+cleanUI(m.backup.notice))
	}
	if job := m.backup.overview.LatestReplacement; job != nil {
		lines = append(lines, "", "Latest workspace replacement:", "Job: "+cleanUI(job.Request.JobID), "Status: "+cleanUI(job.Status))
		if job.Error != "" {
			lines = append(lines, "Error: "+cleanUI(job.Error))
		}
		if job.Result != nil {
			if job.Result.OldStateArchive != "" {
				lines = append(lines, "Previous state archive: "+cleanUI(job.Result.OldStateArchive))
			}
			for _, step := range job.Result.ManualSteps {
				lines = append(lines, "Review before resume: "+cleanUI(step))
			}
			for _, warning := range job.Result.Warnings {
				lines = append(lines, "⚠ "+cleanUI(warning))
			}
		}
	}
	if (m.backup.mode == backupModeRollback || m.backup.mode == backupModeReplace) && m.backup.rollback.preview != nil {
		prev := m.backup.rollback.preview
		lines = append(lines, "", "Rollback preview:")
		lines = append(lines, "Snapshot: "+cleanUI(prev.SnapshotID))
		for _, proj := range prev.Projects {
			lines = append(lines, fmt.Sprintf("Project: %s -> %s (%d files)", cleanUI(proj.SourcePath), cleanUI(proj.TargetPath), proj.FileCount))
		}
		for _, w := range prev.Warnings {
			lines = append(lines, "⚠ "+cleanUI(w))
		}
		for _, step := range prev.ManualSteps {
			lines = append(lines, "Manual step: "+cleanUI(step))
		}
	}
	return strings.Join(lines, "\n")
}
