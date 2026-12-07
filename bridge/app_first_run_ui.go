package main

import (
	"fmt"
	"strconv"
	"strings"

	"charm.land/bubbles/v2/textinput"
	"github.com/charmbracelet/x/ansi"
)

const (
	firstRunKeepEditingID = "first-run-keep-editing"
	firstRunDiscardID     = "first-run-discard"
)

func (m harborModel) firstRunConfirmModal() uiConfirmModal {
	body := "Discard your setup inputs and go back?"
	if m.firstRun.exitConfirm == winCloseID {
		body = "Discard your setup inputs and close Harbor?"
	}
	return uiConfirmModal{Title: "Unsaved changes", Body: body, Danger: true,
		CancelLabel: "Keep editing", CancelID: firstRunKeepEditingID, ConfirmLabel: "Discard", ConfirmID: firstRunDiscardID}
}

func firstRunAction(key, label, disabled string, primary bool) uiAction {
	return uiAction{ID: "first-run-action:" + key, Key: key, Label: label, Disabled: disabled, Primary: primary}
}

func firstRunBackupAction(result *restoreResult) string {
	if result != nil && result.BackupRepository != "" {
		return "Start first backup"
	}
	return "Take over & back up"
}

func (m harborModel) firstRunFooter() uiPage {
	w := m.firstRun
	footer := newUIPage(m.width, m.height)
	add := func(key, label string) { footer.shortcut(firstRunAction(key, label, "", false), false) }
	primary := func(key, label, disabled string) { footer.shortcut(firstRunAction(key, label, disabled, true), true) }
	switch m.screen {
	case firstRunOpeningScreen:
		if w.message != "" {
			primary("r", "Check again", "")
		}
		add("esc", "Close")
	case firstRunWelcomeScreen:
		if !w.loading {
			primary("enter", "Continue", "")
			footer.Hint = "↑↓/1-2 choose"
		}
		add("esc", "Close")
	case firstRunRepoScreen:
		if !w.loading {
			if w.job.AwaitingCredentials {
				primary("enter", "Resume restore", "")
			} else {
				primary("ctrl+s", "Connect & list", "")
				footer.Hint = "↑↓/Tab fields"
			}
		}
		add("esc", "Back")
	case firstRunSnapshotScreen:
		restoreKey := "enter"
		switch {
		case w.browsingSnapshot():
			primary("enter", "Select snapshot", "")
			restoreKey = "ctrl+s"
		case w.snapshotFocus == firstRunConfirmFocus && !w.confirmOverwrite && w.plan != nil:
			primary("enter", "Confirm overwrite", "")
			restoreKey = ""
		}
		if restoreKey != "" {
			restore := firstRunAction(restoreKey, "Restore workspace", w.restoreDisabled(), restoreKey == "enter")
			restore.ShowDisabledReason = true
			footer.shortcut(restore, restore.Primary)
		}
		retry := "Refresh"
		if w.plan == nil && w.message != "" {
			retry = "Retry preview"
		}
		add("r", retry)
		add("esc", "Back")
		switch {
		case w.snapshotFocus == firstRunConfirmFocus:
			footer.Hint = "Space toggle · Tab snapshots"
		case w.snapshotFocus == firstRunModeFocus:
			footer.Hint = "←→/Space change · Tab snapshots"
		case w.conflicts():
			footer.Hint = "↑↓ browse · Tab projects"
		default:
			footer.Hint = "↑↓ browse"
		}
	case firstRunProgressScreen:
		if w.job.AwaitingCredentials {
			primary("r", "Resume restore", "")
			add("esc", "Close")
		} else if w.job.Phase == freshRestoreFailed {
			primary("r", "Retry", "")
			add("esc", "Back to Snapshot")
			add("q", "Close")
		} else if !w.submitting {
			add("esc", "Close (keeps running)")
		}
	case firstRunReceiptScreen:
		if !w.loading {
			primary("enter", "Open workspace", "")
			if job := w.backupTask; job != nil {
				add("b", backupTaskAction(*job))
			} else if !w.authorized {
				reason := ""
				if !w.canTakeOver {
					reason = "Save password or configure in Settings"
				}
				addAction := firstRunAction("b", firstRunBackupAction(w.job.Result), reason, false)
				footer.shortcut(addAction, false)
			}
		}
	case firstRunTakeoverScreen:
		if !w.writing {
			if w.writer != nil && !w.loading {
				primary("y", firstRunBackupAction(w.job.Result), "")
			}
			if w.writer == nil && !w.loading {
				label := "Refresh review"
				if w.backupTask != nil {
					label = "Refresh task"
				}
				primary("r", label, "")
			}
			add("esc", "Back")
		}
		if !w.loading || w.writing && w.job.Result.BackupRepository != "" {
			add("enter", "Open workspace")
		}
	}
	return footer
}

func (m harborModel) firstRunPage() uiPage {
	p := newUIPage(m.width, m.height)
	step := 0
	switch m.screen {
	case firstRunOpeningScreen, firstRunWelcomeScreen:
		p.title("Welcome")
	default:
		p.title("Restore from backup")
		step = 3
		switch m.screen {
		case firstRunRepoScreen:
			step = 1
		case firstRunSnapshotScreen:
			step = 2
		case firstRunReceiptScreen, firstRunTakeoverScreen:
			step = 4
		}
		p.line(renderWizardSteps([]string{"1 Repository", "2 Snapshot", "3 Restore"}, step))
	}
	p.PinnedTop = len(p.Lines)
	footer := m.firstRunFooter()
	body := max(1, m.height-p.PinnedTop-len(footer.shortcutBar().Lines))

	spec := uiColumnsSpec{LeftPercent: 52, MinLeft: 42, MaxLeft: 56, MinRight: 28}
	switch m.screen {
	case firstRunRepoScreen:
		spec = uiColumnsSpec{LeftPercent: 60, MinLeft: 48, MaxLeft: 70, MinRight: 26}
	case firstRunSnapshotScreen:
		spec = uiColumnsSpec{LeftPercent: 48, MinLeft: 42, MaxLeft: 48, MinRight: 36}
	}
	layout := resolveUIColumnLayout(m.width, body, spec)
	split := m.screen != firstRunOpeningScreen && m.screen != firstRunProgressScreen
	if m.screen == firstRunReceiptScreen {
		receipt := m.firstRun.job.Result
		split = len(receipt.Projects)+len(receipt.ManualSteps)+len(receipt.Warnings) > 0
	}
	if layout.Split && split {
		left, right := layout.newPanes()
		focus := m.firstRunBody(&left, &right, true, body)
		manualLeft := m.screen != firstRunRepoScreen && m.screen != firstRunSnapshotScreen
		res := p.columns(left, right, uiColumnsOptions{
			Height: body, LeftFocus: focus, RightScroll: m.scroll,
			UseLeftScroll: manualLeft, LeftScroll: m.scroll,
		})
		p.wheel = uiWheelLayout{body: uiRect{X: 1, Y: p.PinnedTop, W: m.width - 2, H: body},
			leftEnd: 1 + layout.LeftWidth, rightX: 1 + layout.LeftWidth + uiColumnDividerWidth}
		out := p.withViewportFooter(footer, m.height, 0)
		out.MaxScroll = res.RightMaxScroll
		if manualLeft {
			out.MaxScroll = max(out.MaxScroll, res.LeftMaxScroll)
		}
		return out
	}

	p.Height = max(m.height, uiColumnScratchHeight)
	p.wheel.body = uiRect{X: 1, Y: p.PinnedTop, W: m.width - 2, H: body}
	m.firstRunBody(&p, &p, false, body)
	return p.withViewportFooter(footer, m.height, m.scroll)
}

func (m harborModel) firstRunBody(left, right *uiPage, split bool, body int) int {
	w := m.firstRun
	switch m.screen {
	case firstRunOpeningScreen:
		if w.message != "" {
			uiWrapRoleLines(left, w.message, "bad")
		} else {
			uiWrapRoleLines(left, w.spinner.label("Checking workspace…"), "muted")
		}
	case firstRunWelcomeScreen:
		m.firstRunWelcomeContent(left, right, split)
	case firstRunRepoScreen:
		return m.firstRunRepoContent(left, right, split)
	case firstRunSnapshotScreen:
		top := len(left.Lines)
		focus := m.firstRunSnapshotControls(left, split, body)
		if !split {
			if len(left.Lines)-top < body {
				left.PinnedTop = len(left.Lines)
			}
			right.line("")
		}
		m.firstRunRestoreSummary(right)
		return focus
	case firstRunProgressScreen:
		m.firstRunProgressContent(left, right)
	case firstRunReceiptScreen:
		m.firstRunReceiptContent(left, right, split)
	case firstRunTakeoverScreen:
		m.firstRunTakeoverContent(left, right)
	}
	return 0
}

func (m harborModel) firstRunWelcomeContent(left, right *uiPage, split bool) {
	w := m.firstRun
	environment := "Fresh local workspace"
	if w.status.Remote {
		environment = "Fresh remote workspace · " + w.status.WorkspaceID
	}
	uiWrapRoleLines(left, environment, "muted")
	left.line("")
	uiNarrowGroupBand(left, "Set up this workspace", "")
	subtitles := []string{
		"Open an empty workspace and create new sessions.",
		"Bring back sessions, profiles, and projects from a backup repository.",
	}
	for i, label := range []string{"Start fresh", "Restore from backup"} {
		if i > 0 {
			left.line("")
		}
		id := "first-run-welcome:" + strconv.Itoa(i)
		row := m.rowStyle(id, w.welcome == i, false)
		left.choiceRow(uiChoiceRow{ID: id, Key: strconv.Itoa(i + 1), Label: label, Wrap: true,
			Row: row})
		y := len(left.Lines)
		const indent = "    "
		lineW := uiNarrowSafeWidth(left.Width)
		width := max(1, lineW-len(indent))
		for _, line := range strings.Split(ansi.Wrap(subtitles[i], width, ""), "\n") {
			left.line(row.line(indent+line, "muted", lineW))
		}
		left.hit(id, 1, y, lineW, len(left.Lines)-y)
	}
	if split {
		right.line(paint(fg("section").Bold(true), "What happens next"))
		points := []string{
			"Open an empty Sessions list.",
			"Keep the AI CLIs installed on this machine.",
			"Set up backups later in Settings.",
		}
		if w.welcome == 1 {
			points = []string{
				"Connect to the repository in read-only mode.",
				"Review the snapshot and project paths before writing.",
				"Keep this workspace ID and its installed AI CLIs.",
			}
		}
		for _, point := range points {
			uiWrapRoleLines(right, "• "+point, "muted")
		}
		if w.welcome == 1 {
			right.line("")
			firstRunTools(right, w.status, "Backup tools")
		}
	} else if w.welcome == 1 && !w.status.Restic.Available {
		uiWrapRoleLines(left, "! restic is needed to restore a backup.", "warn")
	}
	if w.loading {
		uiWrapRoleLines(left, w.spinner.label("Opening workspace…"), "muted")
	}
	uiWrapRoleLines(left, w.message, "bad")
}

func firstRunTools(p *uiPage, status firstRunStatus, title string) {
	uiNarrowGroupBand(p, title, "")
	for _, tool := range []struct {
		name            string
		ready, required bool
	}{{"restic", status.Restic.Available, true}, {"rclone", status.Rclone.Available, false}} {
		value, role := "optional", "muted"
		if tool.ready {
			value, role = "✓ ready", "ok"
		} else if tool.required {
			value, role = "! missing", "warn"
		}
		uiReadOnlyKVRole(p, tool.name, value, 12, role)
	}
}

func (m harborModel) firstRunRepoContent(left, right *uiPage, split bool) int {
	w := m.firstRun
	focus := 0
	for i, field := range []struct {
		label, placeholder string
		input              textinput.Model
	}{
		{"Repository URI", "s3:https://..., oci://..., or /path/to/repo", w.form.repoInput},
		{"Password", "Repository password (or use password file below)", w.form.passwordInput},
		{"Password file (optional)", "/path/to/0600-password-file", w.form.passwordFileInput},
		{"Rclone config (optional)", "/path/to/rclone.conf", w.form.rcloneConfigInput},
	} {
		if w.job.AwaitingCredentials && i != initFieldPassword {
			continue
		}
		y := len(left.Lines)
		selected := w.form.focus == i && !w.loading
		role := "text"
		if selected {
			role = "brand"
		}
		left.line(paint(fg(role), field.label))
		if asciiUI() && i == initFieldPassword {
			field.input.EchoCharacter = '*'
		}
		width := uiNarrowSafeWidth(left.Width)
		for _, line := range strings.Split(boxedInput(field.input, width+2, field.placeholder, "", selected), "\n") {
			left.line(line)
		}
		if w.form.focus == i {
			focus = len(left.Lines) - 1
		}
		if !w.loading {
			left.hit("first-run-field:"+strconv.Itoa(i), 1, y, width, len(left.Lines)-y)
		}
		left.line("")
	}
	if w.job.AwaitingCredentials {
		if req := w.job.Request; req != nil {
			firstRunKV(right, "Repository", req.Repository, 12, "value")
		}
		uiWrapRoleLines(left, w.message, "warn")
		return focus
	}
	saveIndex, saveLabel := 0, "Off"
	if w.savePassword {
		saveIndex, saveLabel = 1, "On"
	}
	id := "first-run-field:" + strconv.Itoa(initFieldCount-1)
	left.FieldColumn = 28
	left.controlRow(uiControlRow{ID: id, Label: "Save password (repo.key)", Value: saveLabel,
		Segments: []string{"Off", "On"}, SegmentIdx: saveIndex, Stepper: true, ActivePane: true,
		Cursor: w.form.focus == initFieldCount-1, Hovered: m.rowHover == id || strings.HasPrefix(m.rowHover, id+":"), ReadOnly: w.loading})
	if w.form.focus == initFieldCount-1 {
		focus = len(left.Lines) - 1
	}
	if w.loading {
		uiWrapRoleLines(left, w.spinner.label("Connecting to repository and listing snapshots…"), "brand")
	}
	if w.message != "" {
		uiWrapRoleLines(left, w.message, "bad")
		focus = len(left.Lines) - 1
	}
	if split {
		firstRunTools(right, w.status, "Tools")
		right.line("")
		uiWrapRoleLines(right, "Step 1 only reads your repository. Nothing is written until you confirm in Step 2.", "muted")
	}
	if w.savePassword {
		uiWrapRoleLines(right, "Saves the repository password to private 0600 backup/repo.key after restore.", "muted")
	}
	return focus
}

func (m harborModel) firstRunSnapshotControls(p *uiPage, split bool, body int) int {
	w := m.firstRun
	focus := len(p.Lines)
	uiNarrowGroupBand(p, "Snapshots", fmt.Sprintf("%d complete", len(w.snapshots)))
	rows := body - 1
	if w.conflicts() {
		rows -= 3
	}
	if w.showOverwriteConfirmation() {
		rows--
	}
	if split {
		p.PinnedTop = 1
	} else {
		rows = min(4, rows-1)
	}
	rows = max(1, rows)
	start := max(0, min(w.cursor-rows+1, len(w.snapshots)-rows))
	end := min(len(w.snapshots), start+rows)
	lineW := uiNarrowSafeWidth(p.Width)
	for i := start; i < end; i++ {
		snap := w.snapshots[i]
		id := "first-run-snapshot:" + strconv.Itoa(i)
		selected := w.selected == i
		row := m.rowStyle(id, w.cursor == i && w.snapshotFocus == firstRunSnapshotFocus, selected)
		mark := "  "
		if selected {
			mark = chromeText(" ✓")
		}
		if row.cursor {
			focus = len(p.Lines)
		}
		when, shortID := snap.Time.Local().Format("2006-01-02 15:04"), shortBackupID(snap.ShortID, snap.ID)
		host := ansi.Truncate(orUnknown(cleanUI(snap.Hostname)), max(1, lineW-len(when)-ansi.StringWidth(shortID)-8), uiColumnEllipsis())
		label := ansi.Truncate(row.marker()+when+"  "+host+"  "+shortID, lineW-2, uiColumnEllipsis())
		p.hit(id, 1, len(p.Lines), lineW, 1)
		p.line(row.line(label+mark, "text", lineW))
	}
	if !w.conflicts() {
		return focus
	}
	p.line("")
	uiNarrowGroupBand(p, "Project files", "conflict")
	modes := []string{"Keep existing", "Sibling folders", "Overwrite"}
	if w.snapshotFocus == firstRunModeFocus {
		focus = len(p.Lines)
	}
	p.controlRow(uiControlRow{
		ID: firstRunModeID, Label: "Mode", Value: modes[w.strategy], Segments: modes, SegmentIdx: w.strategy,
		Cursor: w.snapshotFocus == firstRunModeFocus, ActivePane: true, Stepper: true,
		Hovered: m.rowHover == firstRunModeID || strings.HasPrefix(m.rowHover, firstRunModeID+":"),
	})
	if w.showOverwriteConfirmation() {
		row := m.rowStyle(firstRunConfirmID, w.snapshotFocus == firstRunConfirmFocus, false)
		role := "warn"
		if row.cursor {
			focus = len(p.Lines)
			role = "text"
		}
		mark := "[ ]"
		if w.confirmOverwrite {
			mark = "[x]"
		}
		p.hit(firstRunConfirmID, 1, len(p.Lines), lineW, 1)
		p.line(row.line(row.marker()+mark+" Confirm overwriting existing files", role, lineW))
	}
	return focus
}

func (m harborModel) firstRunRestoreSummary(p *uiPage) {
	w := m.firstRun
	uiNarrowGroupBand(p, "Restore summary", "")
	if w.loading {
		uiWrapRoleLines(p, w.spinner.label("Inspecting snapshot…"), "brand")
	} else if w.message != "" {
		uiWrapRoleLines(p, w.message, "bad")
	} else if w.siblingOccupied() {
		uiWrapRoleLines(p, "Sibling target is occupied. Refresh or choose another option.", "warn")
	}
	preview := w.plan
	if preview == nil {
		preview = w.base
	}
	if preview != nil {
		snap := w.snapshots[w.selected]
		workspace := shortBackupID("", preview.SourceWorkspaceID)
		host := preview.SourceHostname
		if host == "" {
			host = snap.Hostname
		}
		firstRunKV(p, "Snapshot", preview.ShortID+" · "+snap.Time.Local().Format("2006-01-02 15:04"), 14, "value")
		firstRunKV(p, "From", fmt.Sprintf("%s (ws:%s)", orUnknown(host), workspace), 14, "value")
		firstRunKV(p, "Contents", fmt.Sprintf("%d sessions · %d profiles · %d projects", preview.RestoredSessions, preview.ReboundProfiles, len(preview.Projects)), 14, "value")
		if snap.Repository != "" {
			firstRunKV(p, "Repository", snap.Repository, 14, "value")
		}
		credentials, role := "Not included (sign in after restore)", "muted"
		if preview.HasSavedCredentials {
			credentials, role = "Enabled in snapshot (encrypted)", "warn"
		}
		firstRunKV(p, "Credentials", credentials, 14, role)
		p.line("")
		status := "original paths"
		if w.conflicts() {
			status = "review targets"
		} else if len(preview.Projects) == 0 {
			status = ""
		}
		uiNarrowGroupBand(p, "Projects", status)
		switch {
		case w.conflicts():
			uiWrapRoleLines(p, "! Existing files found in target project directory", "warn")
		case len(preview.Projects) > 0:
			uiWrapRoleLines(p, fmt.Sprintf("✓ Restores %d %s to their original paths", len(preview.Projects), firstRunPlural(len(preview.Projects), "project")), "ok")
		default:
			uiWrapRoleLines(p, "No project directories in this snapshot (Harbor state & profiles only).", "muted")
		}
	}
	if w.plan != nil {
		firstRunProjectLines(p, w.plan.Projects, w.conflicts(), false)
		for _, warning := range w.plan.Warnings {
			uiWrapRoleLines(p, "• "+warning, "warn")
		}
	}
}

func firstRunPlural(n int, word string) string {
	if n == 1 {
		return word
	}
	return word + "s"
}

func firstRunKV(p *uiPage, label, value string, col int, role string) {
	if ansi.StringWidth(cleanUI(value))+col <= uiNarrowSafeWidth(p.Width) {
		uiReadOnlyKVRole(p, label, value, col, role)
	} else {
		uiReadOnlyKV(p, label, "", col)
		uiWrapRoleLines(p, value, role)
	}
}

func firstRunProjectLines(p *uiPage, projects []restoreProjectPlan, conflict, receipt bool) {
	visible := projects
	if receipt {
		visible = projects[:min(4, len(projects))]
	}
	for _, project := range visible {
		files := fmt.Sprintf("%d %s", project.FileCount, firstRunPlural(project.FileCount, "file"))
		result, role := files, "value"
		switch {
		case receipt && project.WillWrite:
			result = "restored · " + files
		case receipt:
			result, role = "kept existing", "muted"
		case conflict && !project.WillWrite:
			result, role = "kept untouched", "muted"
		case conflict && project.ExistingNonEmpty:
			result, role = "overwrites existing files · "+files, "warn"
		case conflict:
			result = "will restore · " + files
		}
		uiWrapRoleLines(p, fmt.Sprintf("• %s (%s)", project.TargetPath, result), role)
	}
	if extra := len(projects) - len(visible); extra > 0 {
		uiWrapRoleLines(p, fmt.Sprintf("+%d more", extra), "muted")
	}
}

func (m harborModel) firstRunProgressContent(left, right *uiPage) {
	w := m.firstRun
	if w.job.AwaitingCredentials {
		uiWrapRoleLines(left, "Repository credentials are needed to resume this restore.", "warn")
		return
	}
	if w.job.Phase == "" {
		label := "Checking restore status…"
		if w.status.ReceiptUnseen {
			label = "Reading restore receipt…"
		}
		uiWrapRoleLines(left, w.spinner.label(label), "muted")
		uiWrapRoleLines(left, w.message, "warn")
		return
	}
	if w.job.Phase == freshRestoreFailed {
		left.line(paint(fg("bad").Bold(true), "! Restore failed"))
		uiWrapRoleLines(left, w.message, "bad")
		if w.cleanFailure {
			uiWrapRoleLines(right, "Workspace is clean and ready to retry.", "muted")
		}
		return
	}
	phases := []string{freshRestoreChecking, freshRestoreExtracting, freshRestoreRestoringProjects, freshRestoreSwitching, freshRestoreCommitted}
	fractions := []float64{0.15, 0.45, 0.70, 0.90, 1}
	active := 0
	for i, phase := range phases {
		if w.job.Phase == phase {
			active = i
		}
	}
	label := "Restoring workspace…"
	if w.submitting {
		label = "Submitting restore…"
	}
	left.line(paint(fg("brand").Bold(true), w.spinner.label(label)))
	left.progressBar(uiProgressBar{Fraction: fractions[active], Role: "brand"})
	left.line("")
	keepProjects := w.job.Request != nil && w.job.Request.HarborOnly || w.job.Request == nil && w.conflicts() && w.strategy == firstRunKeep
	noProjects := w.job.Request != nil && len(w.job.Request.ExpectedProjectTargets) == 0 || w.plan != nil && len(w.plan.Projects) == 0
	labels := []string{"Verify snapshot & workspace target", "Extract snapshot payload", "Restore project files", "Rebind profiles, sessions & workspace identity"}
	if keepProjects {
		labels[2] = "Keep existing project files"
	} else if noProjects {
		labels[2] = "No project files in this snapshot"
	}
	for i, label := range labels {
		state := remoteStepPending
		switch {
		case i == 2 && (keepProjects || noProjects):
			state = remoteStepSkipped
		case i < active:
			state = remoteStepDone
		case i == active:
			state = remoteStepRunning
		}
		lineW := uiNarrowSafeWidth(left.Width)
		lines := strings.Split(ansi.Wrap(label, max(1, lineW-4), ""), "\n")
		left.line(renderRemoteStepLine(remoteStep{State: state, Label: lines[0]}, lineW))
		for _, line := range lines[1:] {
			left.line(paint(fg("text"), "    "+line))
		}
	}
	uiWrapRoleLines(left, w.message, "warn")
	right.line("")
	uiWrapRoleLines(right, "Runs safely in the background on this machine. Closing this popup will not cancel the restore.", "muted")
}

func (m harborModel) firstRunReceiptContent(left, right *uiPage, split bool) {
	w := m.firstRun
	result := w.job.Result
	left.line(paint(fg("ok").Bold(true), "✓ Workspace restored"))
	uiWrapRoleLines(left, shortBackupID(result.ShortID, result.SnapshotID)+" · from "+orUnknown(result.SourceHostname), "muted")
	left.line("")
	uiNarrowGroupBand(left, "What was restored", "")
	firstRunKV(left, "Sessions", fmt.Sprintf("%d restored (stopped, ready to resume)", result.RestoredSessions), 15, "value")
	firstRunKV(left, "Profiles", fmt.Sprintf("%d rebound to this machine", result.ReboundProfiles), 15, "value")
	written := 0
	for _, p := range result.Projects {
		if p.WillWrite {
			written++
		}
	}
	kept := len(result.Projects) - written
	var counts []string
	if written > 0 {
		counts = append(counts, fmt.Sprintf("%d restored to disk", written))
	}
	if kept > 0 {
		counts = append(counts, fmt.Sprintf("%d kept untouched", kept))
	}
	if len(counts) == 0 {
		counts = append(counts, "None")
	}
	firstRunKV(left, "Projects", strings.Join(counts, " · "), 15, "value")
	writes, role := "Paused (single-writer protection)", "warn"
	if result.BackupRepository != "" {
		writes = "First backup pending"
	}
	if w.authorized {
		writes, role = "Authorized", "ok"
	}
	if job := w.backupTask; job != nil {
		writes, role = backupTaskStatus(*job), "warn"
	}
	firstRunKV(left, "Backup writes", writes, 15, role)
	if !w.authorized && !w.canTakeOver && w.backupTask == nil {
		uiWrapRoleLines(left, "Save password or configure in Settings", "muted")
	}
	uiWrapRoleLines(left, w.message, "bad")
	if len(result.Projects) > 0 {
		if split {
			uiNarrowGroupBand(right, "Project outcomes", "")
		}
		firstRunProjectLines(right, result.Projects, false, true)
	}
	if len(result.ManualSteps)+len(result.Warnings) != 0 {
		right.line("")
		uiNarrowGroupBand(right, "Next steps", "")
		for _, step := range result.ManualSteps {
			uiWrapRoleLines(right, "• "+step, "muted")
		}
		for _, warning := range result.Warnings {
			uiWrapRoleLines(right, "• "+warning, "warn")
		}
	}
}

func (m harborModel) firstRunTakeoverContent(left, right *uiPage) {
	w := m.firstRun
	title := "Take over backup writes"
	note, noteRole := "Stop backups on the old workspace before continuing. Schedule stays Manual until changed in Settings.", "warn"
	if w.job.Result.BackupRepository != "" {
		title = "First backup for this workspace"
		note, noteRole = "Schedule stays Manual until changed in Settings.", "muted"
	}
	left.line(paint(fg("ok").Bold(true), "✓ Workspace restored"))
	uiNarrowGroupBand(left, title, "")
	if w.writing {
		uiWrapRoleLines(left, w.spinner.label("Running backup snapshot…"), "brand")
	} else if w.loading {
		uiWrapRoleLines(left, w.spinner.label("Reading latest backup…"), "brand")
	}
	if w.writer != nil {
		uiWrapRoleLines(left, note, noteRole)
	}
	role := "bad"
	if w.writer != nil {
		role = "warn"
	}
	uiWrapRoleLines(left, w.message, role)
	firstRunKV(right, "Repository", firstRunBackupRepository(w.job.Result), 16, "value")
	if w.writer != nil {
		latest := w.writer.Latest
		label := "None"
		if latest.ID != "" {
			label = latest.ID + " · " + latest.Time.Local().Format("2006-01-02 15:04")
		}
		firstRunKV(right, "Latest backup", label, 16, "value")
	}
}
