package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

func (m harborModel) accountActions() []uiAction {
	remove := uiAction{ID: "account:remove", Label: "Remove saved login", Key: "x"}
	switch m.screen {
	case "accounts-busy":
		if m.canCancelAccountOperation() || m.agySwitchWaiting {
			return []uiAction{{ID: "account:cancel-wait", Label: "Cancel", Key: "esc"}}
		}
		return nil
	case "accounts-resetting":
		return nil
	case "accounts-signout-confirm":
		return []uiAction{{ID: "account:cancel-review", Label: "Cancel", Key: "esc"}, {ID: "account:confirm-signout", Label: "Log out locally", Key: "y"}}
	case "accounts-remove-confirm":
		return []uiAction{{ID: "account:cancel-review", Label: "Cancel", Key: "esc"}, {ID: "account:confirm-remove", Label: "Remove saved login", Key: "y"}}
	case "accounts-reset-confirm":
		return []uiAction{{ID: "account:cancel-reset", Label: "Cancel", Key: "esc"}, {ID: "account:confirm-reset", Label: "Confirm use", Key: "y"}}
	case "accounts-detail":
		back := uiAction{ID: "account:back", Label: "Back to accounts", Key: "esc"}
		var actions []uiAction
		if account, ok := m.selectedAccount(); ok {
			switch {
			case account.Usage.unauthorized():
				actions, _ = m.accountLoginHelp(account)
			case account.Usage.lookupFailed():
				actions = append(actions, uiAction{ID: "account:r", Label: "Refresh all quotas", Key: "r"})
			case m.canResetAccount():
				actions = append(actions, uiAction{ID: "account:use-reset", Label: "Use reset card", Key: "u"})
			}
			if m.canReviewAccountRemoval() {
				actions = append(actions, remove)
			}
		}
		return append(actions, back)
	case "accounts-agy-detail":
		return []uiAction{
			{ID: "account:agy-switch", Label: "Switch account", Key: "s", Primary: true},
			{ID: "account:agy-import", Label: "Import JSON", Key: "I"},
			{ID: "account:r", Label: "Refresh", Key: "r"},
			{ID: "account:back", Label: "Back to accounts", Key: "esc"},
		}
	case "accounts-agy-switch":
		back := uiAction{ID: "account:back", Label: "Back to accounts", Key: "esc"}
		if m.canLaunchAGYSwitch() {
			return []uiAction{{ID: "account:agy-launch", Label: "Open official agy", Key: "enter", Primary: true}, back}
		}
		return []uiAction{back}
	case "accounts-result":
		return []uiAction{{ID: "account:back", Label: "Back to accounts", Key: "esc"}}
	}
	if m.agyAccountFocused() {
		return []uiAction{
			{ID: "account:agy-detail", Label: "Details", Key: "enter"},
			{ID: "account:agy-switch", Label: "Switch account", Key: "s", Primary: true},
			{ID: "account:agy-import", Label: "Import JSON", Key: "I"},
			{ID: "account:r", Label: "Refresh", Key: "r"},
			{ID: "account:?", Label: "Help", Key: "?"},
			{ID: "account:p", Label: "Choose Profile", Key: "p"},
			{ID: "account:back", Label: "Back", Key: "esc"},
			{ID: "account:,", Label: "Settings", Key: ","},
		}
	}
	var actions []uiAction
	account, hasAccount := m.selectedAccount()
	if m.uiFocus != accountRowPrefix {
		label := "Details"
		if hasAccount && account.Usage.unauthorized() {
			label = "Login help"
		} else if hasAccount && account.Usage.lookupFailed() {
			label = "Quota help"
		}
		actions = append(actions, uiAction{ID: "account:i", Label: label, Key: "enter"})
	} else if m.canSignOutAccount() {
		actions = append(actions, uiAction{ID: "account:o", Label: "Log out locally", Key: "enter"})
	}
	if hasAccount && m.canUseAccount(account.Key) {
		actions = append(actions, uiAction{ID: "account:s", Label: "Use selected login", Key: "s", Primary: true})
	}
	refreshLabel := "Refresh"
	if m.accountProfile != nil {
		refreshLabel = "Refresh all"
	}
	actions = append(actions, uiAction{ID: "account:r", Label: refreshLabel, Key: "r"})
	if m.canReviewAccountRemoval() {
		if m.width < 44 {
			remove.Label = "Remove saved"
		}
		actions = append(actions, remove)
	}
	actions = append(actions, []uiAction{
		{ID: "account:" + accountLoginKey, Label: "Add login", Key: accountLoginKey},
		{ID: "account:?", Label: "Help", Key: "?"},
		{ID: "account:p", Label: "Choose Profile", Key: "p"},
		{ID: "account:back", Label: "Back", Key: "esc"},
	}...)
	if m.uiFocus != accountRowPrefix && m.canSignOutAccount() {
		actions = append(actions, uiAction{ID: "account:signout-shortcut", Label: "Log out locally", Key: "o"})
	}
	return append(actions, uiAction{ID: "account:,", Label: "Settings", Key: ","})
}

func (m harborModel) accountLoginHelp(a savedCodexAccount) ([]uiAction, string) {
	signIn := uiAction{ID: "account:" + accountLoginKey, Label: "Sign in again", Key: accountLoginKey}
	switch {
	case a.Usage.Refresh.ErrorCode == "token_revoked":
		return []uiAction{signIn}, "Access token revoked. Sign in again with this account and workspace."
	case !m.currentAccount(a.Key):
		use := uiAction{ID: "account:s", Label: "Use this login", Key: "s", Primary: true}
		return []uiAction{use}, "Use this login to make it current for the Profile so Codex can try renewal."
	case m.accountSnapshot.State == "expired" || a.Usage.Refresh.ErrorCode == "token_expired":
		retry := uiAction{ID: "account:r", Label: "Retry renewal", Key: "r", Primary: true}
		if warning := m.accountSnapshot.RenewalWarning; warning != "" {
			return []uiAction{retry, signIn}, warning
		}
		return []uiAction{retry}, "This login needs renewal. Retry so Codex can renew it while checking quotas."
	default:
		return []uiAction{signIn}, "The quota service rejected this login. Sign in again with this account and workspace if the error persists."
	}
}

func (m harborModel) accountContent() uiPage {
	p := newUIPage(m.width, 10000)
	wrap := func(text string) {
		for _, paragraph := range strings.Split(text, "\n") {
			for _, line := range strings.Split(ansi.Wrap(cleanUI(paragraph), uiNarrowSafeWidth(m.width), ""), "\n") {
				p.line(documentLine(line))
			}
		}
	}
	p.line(paint(fg("brand"), "👤 Harbor · Accounts"))
	p.PinnedTop = 1
	if m.screen == "accounts" {
		p.tabs("accounts", m.uiHover, m.uiFocus)
		m.accountOverview(&p)
	} else if m.screen == "accounts-signout-confirm" || m.screen == "accounts-remove-confirm" {
		title := "Remove saved login"
		if m.screen == "accounts-signout-confirm" {
			title = "Log out locally"
		}
		p.line(paint(fg("section"), title))
		review := m.accountReview
		wrap("Profile: " + orUnknown(review.profileName))
		wrap("Email: " + accountName(review.account))
		workspace := review.account.Workspace
		if workspace == "" && !strings.HasPrefix(review.account.Key, "apikey::") {
			_, workspace, _ = strings.Cut(review.account.Key, "::")
		}
		if workspace != "" {
			wrap("Workspace: " + workspace)
		}
		wrap("Plan: " + accountPlan(review.account))
		if m.screen == "accounts-signout-confirm" {
			wrap("Saved logins stay available.")
		}
	} else if m.screen == "accounts-detail" || m.screen == "accounts-reset-confirm" || m.screen == "accounts-resetting" {
		m.accountDetail(&p, wrap)
	} else if m.screen == "accounts-agy-detail" {
		m.agyAccountDetail(&p, wrap)
	} else if m.screen == "accounts-agy-switch" {
		m.agyAccountSwitchGuide(&p, wrap)
	} else if m.screen == "accounts-busy" {
		if m.accountWaiting != nil && m.accountWaiting.gate.Load() == accountCommitted {
			wrap("Finishing the account change…")
		} else if m.accountWaitReason != "" && m.accountWaiting != nil {
			p.line(paint(fg("section"), "Waiting to change login"))
			wrap(m.accountWaitReason)
		} else if m.agySwitchWaiting {
			p.line(paint(fg("section"), "Waiting to switch Antigravity account"))
			wrap(m.accountWaitReason)
		} else if m.agySwitchPending {
			wrap("Checking managed Antigravity panes…")
		} else if m.accountResultAGY {
			wrap("Importing Antigravity login…")
		} else {
			wrap("Updating Codex login…")
		}
	} else {
		p.line(paint(fg("section"), "Account action result"))
		if m.accountResult == "" {
			wrap("Unknown · no account verification result was returned.")
		} else {
			wrap(m.accountResult)
		}
	}
	return p
}

func (m harborModel) accountDetail(p *uiPage, wrap func(string)) {
	p.line(paint(fg("section"), "Account details"))
	a, ok := m.selectedAccount()
	if !ok {
		if m.accountSnapshot != nil {
			wrap(accountResultText(*m.accountSnapshot))
			wrap("Codex home: " + m.accountSnapshot.Home)
		}
		wrap("Switch between replies. Wait for the result before sending another prompt.")
		return
	}

	const valueColumn = 14
	renderBody := func(dst *uiPage, valueWidth int) {
		field := func(label, value string) {
			for _, line := range strings.Split(ansi.Wrap(value, valueWidth, ""), "\n") {
				dst.line(kvw(label, line, valueColumn))
				label = ""
			}
		}
		field("Profile", cleanUI(m.accountSnapshot.ProfileName))
		field("Email", accountName(a))
		if a.Alias != "" && a.Alias != a.Email {
			field("Alias", cleanUI(a.Alias))
		}
		if a.Workspace != "" {
			field("Workspace", cleanUI(a.Workspace))
		}
		plan := accountPlan(a)
		if a.PlanExpires != nil && *a.PlanExpires > 0 {
			plan += " · ends " + time.Unix(*a.PlanExpires, 0).Local().Format(weeklyResetFormat)
		}
		field("Plan", plan)
		if m.accountSnapshot.State == "expired" && m.accountSnapshot.Selected == a.Key {
			dst.line(kvw("Login", paint(fg("warn"), "Expired"), valueColumn))
		}

		if m.screen == "accounts-resetting" {
			dst.line("")
			dst.line(paint(fg("warn"), "Using reset card…"))
			return
		}
		if m.screen == "accounts-reset-confirm" {
			dst.line("")
			wrapInto(dst, "Use one reset card for this account?")
			return
		}

		if m.height > 16 {
			dst.line("")
		}
		renderQuotaField := func(label string, minutes, fallbackWidth int) {
			if valueWidth >= 36 {
				if window := m.accountQuotaWindow(a.Usage, minutes); window != nil {
					remaining := int(math.Round(100 - min(100, max(0, *window.UsedPercent))))
					meta := ""
					if window.ResetsAt > 0 {
						resetFormat := shortResetFormat
						if minutes == 10080 {
							resetFormat = weeklyResetFormat
						}
						meta = time.Unix(window.ResetsAt, 0).Local().Format(resetFormat)
					}
					bar := renderProgressBar(uiProgressBar{
						Fraction: float64(remaining) / 100.0,
						Meta:     meta,
						Role:     m.accountQuotaRole(remaining),
						Width:    min(valueWidth, 48),
					}, valueWidth)
					dst.line(paint(fg("text"), label+strings.Repeat(" ", max(2, valueColumn-ansi.StringWidth(label)))) + bar)
					return
				}
			}
			field(label, m.accountQuotaCellStyled(a.Usage, minutes, min(valueWidth, fallbackWidth), fg))
		}
		if status, role := accountUsageStatus(a.Usage, m.accountUsagePending); status != "" {
			field("Usage", paint(fg(role), status))
		} else {
			renderQuotaField("5h left", 300, shortQuotaWidth)
			renderQuotaField("7d left", 10080, weeklyQuotaWidth)
		}
		if a.Usage != nil {
			switch {
			case !a.Usage.CheckedAt.IsZero():
				field("Last checked", a.Usage.CheckedAt.Local().Format(weeklyResetFormat))
			case a.Usage.UpdatedAt > 0:
				field("Last saved", time.Unix(a.Usage.UpdatedAt, 0).Local().Format(weeklyResetFormat))
			}
		}
		switch {
		case m.accountUsageError != nil:
			if errors.Is(m.accountUsageError, context.DeadlineExceeded) {
				wrapInto(dst, "Quota refresh timed out.")
			} else {
				wrapInto(dst, m.accountUsageError.Error())
			}
		case a.Usage != nil && (!m.accountUsagePending || a.Usage.unauthorized() || a.Usage.lookupFailed()):
			switch a.Usage.Refresh.Status {
			case "missing_auth":
				wrapInto(dst, "Usage lookup needs a valid saved ChatGPT login.")
			case "http_error":
				if !a.Usage.unauthorized() {
					wrapInto(dst, fmt.Sprintf("Usage lookup failed (HTTP %d).", a.Usage.Refresh.HTTPStatus))
				}
			case "error":
				switch a.Usage.Refresh.ErrorCode {
				case "RequestFailed":
					wrapInto(dst, "The quota request finished without an HTTP status. Refresh to try again.")
				case "TimedOut":
					wrapInto(dst, "The quota service took too long to respond. Refresh to try again.")
				default:
					wrapInto(dst, "Could not check this account’s quota. Refresh to try again.")
				}
			}
		}
		if a.Usage.unauthorized() {
			_, hint := m.accountLoginHelp(a)
			wrapInto(dst, hint)
		} else if m.currentAccount(a.Key) && m.accountSnapshot.RenewalWarning != "" && !m.accountUsagePending {
			wrapInto(dst, m.accountSnapshot.RenewalWarning)
		}
		if m.height > 16 {
			dst.line("")
		}
		status := "Unavailable"
		switch {
		case m.accountUsagePending && !a.Usage.current():
			status = "Checking…"
		case !a.Usage.current() || a.Usage.ResetCount == nil || a.Usage.ResetError != "":
		case *a.Usage.ResetCount <= 0:
			status = "None available"
		default:
			status = fmt.Sprintf("%d available", *a.Usage.ResetCount)
		}
		field("Reset cards", status)
		if a.Usage.current() && a.Usage.ResetCount != nil && *a.Usage.ResetCount > 0 {
			label := "Expires"
			for _, card := range a.Usage.ResetCredits {
				if expiry := card.expiration(); card.Status == "available" && !expiry.IsZero() {
					field(label, expiry.Local().Format(weeklyResetFormat))
					label = ""
				}
			}
			if !a.Usage.hasResetCard() {
				field("", "Card details unavailable")
			}
		}
		if a.Usage != nil && a.Usage.ResetError != "" {
			wrapInto(dst, a.Usage.ResetError)
		}
		if a.Usage != nil && a.Usage.WorkspaceError != "" {
			wrapInto(dst, "Workspace name: "+a.Usage.WorkspaceError)
		}
		if m.accountResetNotice != "" {
			wrapInto(dst, m.accountResetNotice)
		}
		if warning := m.accountSnapshot.UsageCacheWarning; warning != "" {
			wrapInto(dst, warning)
		}
	}

	scratch := newUIPage(p.Width, p.Height)
	renderBody(&scratch, max(1, p.Width-2-valueColumn))
	// Reserve a 1-cell breathing gap before scrollRail whenever narrow detail content overflows.
	if m.height > 0 && p.Width < 90 && p.Width > 16 && len(p.Lines)+len(scratch.Lines) > max(1, m.height-2) {
		scratch = newUIPage(p.Width, p.Height)
		renderBody(&scratch, max(1, p.Width-3-valueColumn))
	}
	p.Lines = append(p.Lines, scratch.Lines...)
}

func wrapInto(dst *uiPage, text string) {
	w := uiNarrowSafeWidth(dst.Width)
	for _, paragraph := range strings.Split(text, "\n") {
		for _, line := range strings.Split(ansi.Wrap(cleanUI(paragraph), w, ""), "\n") {
			dst.line(documentLine(line))
		}
	}
}

func (m harborModel) codexAccountBandMeta(pageWidth int) string {
	if m.accountProfile == nil {
		return "Select a Profile"
	}
	if m.accountUsagePending {
		if m.accountSnapshot == nil {
			return m.accountSpinner.label("Checking logins…")
		}
		return m.accountSpinner.label("Refreshing all quotas…")
	}
	if m.accountUsageError != nil {
		if errors.Is(m.accountUsageError, context.DeadlineExceeded) {
			return "Quota refresh timed out"
		}
		return "Quota refresh failed"
	}
	if m.accountSnapshot == nil {
		return "Checking…"
	}
	switch m.accountSnapshot.State {
	case "selected", "signed-out":
		profName := cleanUI(m.profileShortLabel(m.accountProfile))
		if m.accountSnapshot.ProfileName != "" {
			profName = cleanUI(m.accountSnapshot.ProfileName)
		}
		switch {
		case pageWidth >= 60 && profName != "":
			maxName := max(8, pageWidth-34)
			return "Profile: " + ansi.Truncate(profName, maxName, "…") + " · saved logins"
		case pageWidth >= 46 && profName != "":
			return ansi.Truncate(profName, 14, "…") + " · saved"
		default:
			return "Saved logins"
		}
	case "expired":
		return "Login expired"
	case "unavailable":
		return "Unavailable"
	default:
		return "Login unconfirmed"
	}
}

func (m harborModel) accountOverview(p *uiPage) {
	appendAccountClient(p, "Codex", m.codexAccountBandMeta(p.Width))
	codexPrintedHeader := false
	if snapshot := m.accountSnapshot; m.accountProfile != nil && snapshot != nil {
		codexPrintedHeader = len(snapshot.Accounts) > 0
		m.appendCodexAccountTable(p)
		if len(snapshot.Accounts) == 0 && snapshot.State == "signed-out" {
			p.emptyState("  No saved logins")
		}
	}
	appendClaude := func() {
		if p.Width >= 60 {
			p.line("")
		}
		m.appendClaudeAccountSection(p)
	}
	if p.Width >= 60 || m.agyAccount == nil || !m.agyAccount.Observed || m.activeProfile != nil && m.activeProfile.Client == claudeClient {
		appendClaude()
		if p.Width >= 60 {
			p.line("")
		}
		m.appendAGYAccountSection(p, !codexPrintedHeader)
	} else {
		m.appendAGYAccountSection(p, !codexPrintedHeader)
		appendClaude()
	}
}

func (m harborModel) appendClaudeAccountSection(p *uiPage) {
	binding := existingClaudeBinding(m.profiles, m.activeProfile)
	meta := "Native terminal"
	if binding.ProfileID == "" {
		appendAccountClient(p, claudeLabel, meta)
		p.emptyState("Manage Claude login in its terminal.")
		return
	}

	state, row := "checking…", "Checking login…"
	role := "text"
	if status := m.claudeAccount; status != nil && status.Binding == binding {
		switch {
		case !status.Checked:
			state, row = "unverified", firstNonEmpty(status.Notice, "Claude Code login status unavailable")
		case status.LoggedIn:
			state, row, role = "signed in", chromeText("✓ ")+"Signed in", "clientClaude"
			if status.AuthMethod != "" {
				row += " · " + status.AuthMethod
			}
		default:
			state, row = "signed out", "Not signed in"
		}
	}
	profName := cleanUI(m.profileShortLabel(&binding))
	bandW := uiNarrowSafeWidth(p.Width)
	switch {
	case p.Width >= 60 && profName != "":
		prefix, suffix := "Profile: ", " · "+state
		nameWidth := bandW - ansi.StringWidth(claudeLabel+prefix+suffix) - 7
		meta = prefix + ansi.Truncate(profName, max(1, nameWidth), "…") + suffix
	case p.Width >= 44 && profName != "":
		suffix := " · " + state
		nameWidth := 14
		if colorOff() {
			nameWidth = max(1, min(nameWidth, bandW-ansi.StringWidth("── "+claudeLabel+" ("+suffix+") ")))
		}
		meta = ansi.Truncate(profName, nameWidth, "…") + suffix
	case profName != "":
		suffix := " · " + state
		nameWidth := max(1, bandW-ansi.StringWidth("── "+claudeLabel+" ("+suffix+") "))
		meta = ansi.Truncate(profName, nameWidth, "…") + suffix
	}
	appendAccountClient(p, claudeLabel, meta)
	p.line(paint(fg(role), ansi.Truncate(cleanUI(row), uiNarrowSafeWidth(p.Width), "…")))
	for _, line := range strings.Split(ansi.Wrap("Run /login or claude auth login inside a Claude session in this Profile.", uiNarrowSafeWidth(p.Width), ""), "\n") {
		p.line(paint(fg("muted"), line))
	}
}

func (m harborModel) appendAGYAccountSection(p *uiPage, showHeader bool) {
	now := time.Now()
	snap := m.agyAccount
	observed := snap != nil && snap.Observed
	stale := observed && isAGYAccountStale(snap.UpdatedAt, now)

	meta := "OS Keychain · single login"
	if p.Width < 52 {
		meta = "Keychain · single"
	}
	if stale {
		meta = "OS Keychain · stale"
		if p.Width < 50 {
			meta = "Stale"
		}
	}
	appendAccountClient(p, "Antigravity", meta)

	contentWidth := uiNarrowSafeWidth(p.Width)
	hitStart := len(p.Lines)

	if !observed {
		row := m.rowStyle(agyAccountRowID, m.uiFocus == agyAccountRowID, false)
		// Per docs/agents/tui.md: one clear muted empty-state message.
		msg := "No login or quota observed yet; open an AGY session or run /usage to refresh."
		if contentWidth < 74 {
			msg = "No login/quota observed; open AGY or run /usage to refresh."
		}
		wrapped := strings.Split(ansi.Wrap(msg, max(1, contentWidth-2), ""), "\n")
		for i, line := range wrapped {
			prefix := paint(row.style("muted"), "  ")
			if i == 0 && row.cursor {
				prefix = paint(row.style("brand"), row.marker())
			}
			body := paint(row.style("muted"), line)
			pad := paint(row.style("muted"), strings.Repeat(" ", max(0, contentWidth-ansi.StringWidth(prefix)-ansi.StringWidth(body))))
			p.line(prefix + body + pad)
		}
		p.hit(agyAccountRowID, 1, hitStart, contentWidth, len(p.Lines)-hitStart)
		return
	}

	emailWidth, planWidth, shortWidth, weeklyWidth := accountTableColumns(p.Width)
	if showHeader {
		appendAccountTableHeader(p, "Email", emailWidth, planWidth, shortWidth, weeklyWidth)
	}

	row := m.rowStyle(agyAccountRowID, m.uiFocus == agyAccountRowID, true)
	email := cleanUI(snap.Email)
	if email == "" {
		email = "Observed (email unreported)"
	}
	plan := agyShortPlan(snap.PlanTier)
	mark := "✓"
	if asciiUI() {
		mark = "+"
	}

	if p.Width >= 55 {
		nameWidth := emailWidth
		icons := ""
		if emailWidth >= 5 {
			nameWidth -= 3
			icons = paint(row.style("value"), " ") + paint(row.style("clientAGY"), mark) + paint(row.style("value"), " ")
		}
		gap := paint(row.style("value"), "  ")
		line := paint(row.style("clientAGY"), row.marker()+accountTableCell(email, nameWidth)) + icons + gap +
			paint(row.style("value"), accountTableCell(plan, planWidth))
		p.line(line + row.line("", "value", max(0, contentWidth-ansi.StringWidth(line))))
	} else {
		// On narrow popups, the account row has no quota columns to its right,
		// so give email the available width instead of truncating it to 9 chars.
		planCell := accountTableCell(plan, planWidth)
		iconPart := paint(row.style("value"), " ") + paint(row.style("clientAGY"), mark) + paint(row.style("value"), " ")
		emailAvail := max(8, contentWidth-2-3-2-planWidth)
		emailCell := ansi.Truncate(email, emailAvail, "…")
		line := paint(row.style("clientAGY"), row.marker()+emailCell) + iconPart + paint(row.style("value"), "  "+planCell)
		p.line(line + row.line("", "value", max(0, contentWidth-ansi.StringWidth(line))))
	}

	// Sub-rows share the exact 5h left / 7d left column start offsets as Codex.
	// Codex row start to 5h left: 2 (marker) + emailWidth + 2 + planWidth + 2.
	// Sub-row uses 4-space indent + labelWidth + 2 gap -> labelWidth = emailWidth + planWidth.
	labelWidth := max(6, emailWidth+planWidth)
	groups, extras := partitionAGYQuota(snap.Quota)
	if len(groups) == 0 && len(extras) == 0 {
		for _, line := range strings.Split(ansi.Wrap("No quota buckets reported; run /usage in AGY.", max(1, contentWidth-4), ""), "\n") {
			p.line("    " + paint(fg("muted"), line))
		}
	} else {
		for _, g := range groups {
			label := g.Name
			if ansi.StringWidth(label) > labelWidth {
				label = g.Compact
			}
			shortCell := agyAccountQuotaCell(g.Short, snap.UpdatedAt, false, shortWidth)
			weeklyCell := agyAccountQuotaCell(g.Weekly, snap.UpdatedAt, true, weeklyWidth)
			p.line("    " + paint(fg("key"), accountTableCell(label, labelWidth)) + "  " + shortCell + "  " + weeklyCell)
		}
		for _, key := range extras {
			b := snap.Quota[key]
			label := agyQuotaBucketLabel(key, b)
			valueAvail := max(6, shortWidth+2+weeklyWidth)
			valStyled := agyAccountExtraQuotaCell(b, snap.UpdatedAt, now, valueAvail)
			p.line("    " + paint(fg("key"), accountTableCell(label, labelWidth)) + "  " + valStyled)
		}
	}
	p.hit(agyAccountRowID, 1, hitStart, contentWidth, len(p.Lines)-hitStart)
}

func agyAccountQuotaCell(b *agyQuotaBucket, snapUpdatedAt time.Time, weekly bool, width int) string {
	if b == nil {
		return paint(fg("muted"), accountTableCell("—", width))
	}
	var styled string
	switch {
	case b.Disabled:
		styled = paint(fg("muted"), "disabled")
	case b.RemainingFraction != nil:
		remaining := agyQuotaFractionPercent(*b.RemainingFraction)
		role := agyQuotaFractionRole(*b.RemainingFraction)
		styled = paint(fg(role), fmt.Sprintf("%-4s", fmt.Sprint(remaining)+"%"))
		resetFormat, quotaWidth := shortResetFormat, shortQuotaWidth
		if weekly {
			resetFormat, quotaWidth = weeklyResetFormat, weeklyQuotaWidth
		}
		if resetTime, ok := agyEffectiveResetTime(*b, snapUpdatedAt); ok && width >= quotaWidth {
			styled += paint(fg("value"), " "+resetTime.Local().Format(resetFormat))
		}
		if cells := width - quotaWidth; cells >= 5 {
			styled = accountQuotaMeter(remaining, cells-1, role, fg) + paint(fg("value"), " ") + styled
		}
	case b.RemainingAmount != nil:
		styled = paint(fg("value"), formatAGYQuotaAmount(*b.RemainingAmount, b.Unit))
	default:
		styled = paint(fg("muted"), "N/A")
	}
	if ansi.StringWidth(styled) > width {
		styled = ansi.Truncate(styled, width, "…")
	}
	if pad := width - ansi.StringWidth(styled); pad > 0 {
		styled += strings.Repeat(" ", pad)
	}
	return styled
}

func agyAccountExtraQuotaCell(b agyQuotaBucket, snapUpdatedAt, now time.Time, width int) string {
	var styled string
	switch {
	case b.Disabled:
		styled = paint(fg("muted"), "disabled")
	case b.RemainingFraction != nil:
		remaining := agyQuotaFractionPercent(*b.RemainingFraction)
		role := agyQuotaFractionRole(*b.RemainingFraction)
		styled = paint(fg(role), fmt.Sprintf("%-4s", fmt.Sprint(remaining)+"%"))
		if width >= 34 {
			styled = accountQuotaMeter(remaining, 9, role, fg) + paint(fg("value"), " ") + styled
		}
		if reset := formatAGYQuotaResetAt(b, snapUpdatedAt, now); reset != "" {
			rem := width - ansi.StringWidth(styled) - 2
			if rem >= ansi.StringWidth(reset) {
				styled += "  " + paint(fg("value"), reset)
			}
		}
	case b.RemainingAmount != nil:
		styled = paint(fg("value"), formatAGYQuotaAmount(*b.RemainingAmount, b.Unit))
		if reset := formatAGYQuotaResetAt(b, snapUpdatedAt, now); reset != "" {
			rem := width - ansi.StringWidth(styled) - 2
			if rem >= ansi.StringWidth(reset) {
				styled += "  " + paint(fg("value"), reset)
			}
		}
	default:
		styled = paint(fg("muted"), "N/A")
	}
	if ansi.StringWidth(styled) > width {
		styled = ansi.Truncate(styled, width, "…")
	}
	return styled
}

func agyAccountQuotaValue(b agyQuotaBucket, showMeter bool) string {
	switch {
	case b.Disabled:
		return paint(fg("muted"), "disabled")
	case b.RemainingFraction != nil:
		pct := agyQuotaFractionPercent(*b.RemainingFraction)
		role := agyQuotaFractionRole(*b.RemainingFraction)
		text := paint(fg(role), fmt.Sprintf("%d%%", pct))
		if showMeter {
			return accountQuotaMeter(pct, 8, role, fg) + " " + text
		}
		return text
	case b.RemainingAmount != nil:
		return paint(fg("value"), formatAGYQuotaAmount(*b.RemainingAmount, b.Unit))
	default:
		return paint(fg("muted"), "N/A")
	}
}

func (m harborModel) agyAccountDetail(p *uiPage, wrap func(string)) {
	p.line(paint(fg("section"), "Antigravity account details"))
	valueColumn := 15
	if p.Width < 50 {
		valueColumn = 14
	}
	valueWidth := max(1, p.Width-3-valueColumn)
	field := func(label, value string) {
		for _, line := range strings.Split(ansi.Wrap(cleanUI(value), valueWidth, ""), "\n") {
			p.line(kvw(label, line, valueColumn))
			label = ""
		}
	}
	fieldStyledAt := func(col int, label, styledValue string) {
		p.line(paint(fg("text"), label+strings.Repeat(" ", max(2, col-ansi.StringWidth(label)))) + styledValue)
	}

	field("Profile", "Antigravity environment · shared existing environment")
	snap := m.agyAccount
	if snap == nil || !snap.Observed {
		field("Status", "No login or quota observed yet")
		if m.height > 16 {
			p.line("")
		}
		wrap("Open a Harbor Antigravity session or run /usage inside agy to record a passive statusLine snapshot, then press r to refresh.")
	} else {
		now := time.Now()
		email := cleanUI(snap.Email)
		if email == "" {
			email = "Unreported in snapshot"
		}
		field("Email", email)
		if snap.PlanTier != "" {
			field("Plan", snap.PlanTier)
		} else {
			field("Plan", "—")
		}
		rel := formatAGYUpdatedTime(snap.UpdatedAt, now)
		ts := snap.UpdatedAt.Local().Format("2006-01-02 15:04:05")
		if isAGYAccountStale(snap.UpdatedAt, now) {
			fieldStyledAt(valueColumn, "Updated", paint(fg("warn"), ansi.Truncate(fmt.Sprintf("%s (%s · stale)", ts, rel), valueWidth, "…")))
		} else {
			field("Updated", fmt.Sprintf("%s (%s)", ts, rel))
		}
		field("Source", "M2 statusLine snapshot (passive · zero Google API requests)")
		if snap.SessionName != "" {
			field("Session", snap.SessionName)
		}
		if snap.ClientVersion != "" {
			field("Client", "agy "+snap.ClientVersion)
		}
		if m.height > 16 {
			p.line("")
		}
		p.line(paint(fg("section"), "Quota"))
		keys := sortedAGYQuotaKeys(snap.Quota)
		if len(keys) == 0 {
			p.emptyState("No quota buckets in snapshot; run /usage in agy.")
		} else {
			compactLabels := p.Width < 56
			detailLabel := func(key string, b agyQuotaBucket) string {
				if compactLabels && b.Label == "" {
					if groupID, window, ok := agyCanonicalQuotaKey(key); ok {
						_, compact := agyQuotaGroupMeta(groupID)
						return compact + " " + window
					}
				}
				return agyQuotaBucketLabel(key, b)
			}
			quotaCol := valueColumn
			if compactLabels {
				quotaCol = 15
			} else {
				for _, key := range keys {
					w := ansi.StringWidth(detailLabel(key, snap.Quota[key])) + 2
					if w > quotaCol {
						quotaCol = w
					}
				}
				quotaCol = min(24, quotaCol)
			}
			quotaValWidth := max(1, p.Width-3-quotaCol)
			for _, key := range keys {
				b := snap.Quota[key]
				label := detailLabel(key, b)
				reset := formatAGYQuotaResetAt(b, snap.UpdatedAt, now)
				var val string
				if quotaValWidth >= 38 && !b.Disabled && b.RemainingFraction != nil {
					pct := agyQuotaFractionPercent(*b.RemainingFraction)
					meta := reset
					if meta == "" && agyQuotaIsFullAvailable(b, snap.UpdatedAt, now) {
						meta = "Quota available"
					}
					val = renderProgressBar(uiProgressBar{
						Fraction: float64(pct) / 100.0,
						Meta:     meta,
						Role:     agyQuotaFractionRole(*b.RemainingFraction),
						Width:    min(quotaValWidth, 48),
					}, quotaValWidth)
				} else {
					val = agyAccountQuotaValue(b, quotaValWidth >= 38)
					if reset != "" {
						val += paint(fg("muted"), " · "+reset)
					} else if agyQuotaIsFullAvailable(b, snap.UpdatedAt, now) {
						val += paint(fg("muted"), " · Quota available")
					}
				}
				fieldStyledAt(quotaCol, ansi.Truncate(label, quotaCol-2, "…"), ansi.Truncate(val, quotaValWidth, "…"))
			}
		}
	}
	if m.height > 16 {
		p.line("")
	}
	field("Scope", agySharedKeychainScope)
	field("Multi-account", agyTier2DeferredMessage)
}

func (m harborModel) agyAccountSwitchGuide(p *uiPage, wrap func(string)) {
	p.line(paint(fg("section"), "Switch Antigravity account"))
	const valueColumn = 15
	valueWidth := max(1, p.Width-3-valueColumn)
	field := func(label, value string) {
		for _, line := range strings.Split(ansi.Wrap(cleanUI(value), valueWidth, ""), "\n") {
			p.line(kvw(label, line, valueColumn))
			label = ""
		}
	}

	ready := m.agySwitchReady
	panesSummary := "None running"
	if ready != nil && len(ready.IdlePanes) > 0 {
		panesSummary = fmt.Sprintf("All idle (%d running)", len(ready.IdlePanes))
	}
	field("Managed panes", panesSummary)

	loginSummary := "Not observed yet"
	if ready != nil && ready.Snapshot.Observed {
		loginSummary = orUnknown(ready.Snapshot.Email)
		if ready.Snapshot.PlanTier != "" {
			loginSummary += " · " + ready.Snapshot.PlanTier
		}
	} else if m.agyAccount != nil && m.agyAccount.Observed {
		loginSummary = orUnknown(m.agyAccount.Email)
		if m.agyAccount.PlanTier != "" {
			loginSummary += " · " + m.agyAccount.PlanTier
		}
	}
	field("Current login", loginSummary)
	field("Scope", "Shared OS Keychain · Harbor coordinates serial manual switching for managed panes only and cannot intercept external /logout.")
	if m.height > 16 {
		p.line("")
	}
	p.line(paint(fg("section"), "Official manual switch steps"))
	wrap("1. Open official agy (press Enter below or use an idle AGY pane).")
	wrap("2. Run /logout inside agy to sign out of the shared OS Keychain.")
	wrap("3. Complete official Google / Gemini Enterprise browser OAuth sign-in.")
	wrap("4. Run /usage or send a prompt in a Harbor AGY session, then press r in Accounts.")
	if ready != nil && ready.LaunchBlockReason != "" {
		p.line("")
		wrap("Direct launch unavailable: " + ready.LaunchBlockReason)
	}
}

func appendAccountClient(p *uiPage, name, status string) {
	if p.Width < 90 && p.Width > 16 {
		scratch := newUIPage(p.Width-1, 1)
		scratch.groupBand(name, status)
		if len(scratch.Lines) > 0 {
			p.line(scratch.Lines[0])
		}
		return
	}
	p.groupBand(name, status)
}

const (
	shortResetFormat  = "3:04 PM"
	weeklyResetFormat = "Jan 02 Mon 3:04 PM"
	shortQuotaWidth   = 4 + 1 + len("12:42 PM")
	weeklyQuotaWidth  = 4 + 1 + len("Nov 18 Wed 12:42 PM")
)

const accountRowPrefix = "account-row:"

func accountTableColumns(pageWidth int) (emailWidth, planWidth, shortWidth, weeklyWidth int) {
	// Four columns share one row. Extra space first buys reset timestamps,
	// then a meter in each quota column. On 70..89 col pages, reserve 1 extra
	// cell so full weekly reset timestamps never abut a right-edge scroll rail.
	rowOverhead := 10 // page padding, selection marker, three column gaps
	if pageWidth >= 70 && pageWidth < 90 {
		rowOverhead = 11
	}
	planWidth, shortWidth, weeklyWidth = 5, 7, 7
	if pageWidth >= 55 {
		planWidth = 8
		shortWidth = shortQuotaWidth
	}
	if pageWidth >= 70 {
		weeklyWidth = weeklyQuotaWidth
	}
	if pageWidth >= 88 {
		meterWidth := min(10, 5+(pageWidth-88)/3)
		shortWidth += meterWidth
		weeklyWidth += meterWidth
	}
	emailWidth = max(1, pageWidth-rowOverhead-planWidth-shortWidth-weeklyWidth)
	return emailWidth, planWidth, shortWidth, weeklyWidth
}

func appendAccountTableHeader(p *uiPage, identityLabel string, emailWidth, planWidth, shortWidth, weeklyWidth int) {
	p.line("  " + accountTableCell(paint(fg("key"), identityLabel), emailWidth) + "  " +
		accountTableCell(paint(fg("key"), "Plan"), planWidth) + "  " +
		accountTableCell(paint(fg("key"), "5h left"), shortWidth) + "  " + paint(fg("key"), "7d left"))
}

func (m harborModel) appendCodexAccountTable(p *uiPage) {
	snapshot := m.accountSnapshot
	emailWidth, planWidth, shortWidth, weeklyWidth := accountTableColumns(p.Width)
	if len(snapshot.Accounts) > 0 {
		appendAccountTableHeader(p, "Account", emailWidth, planWidth, shortWidth, weeklyWidth)
	}
	row := m.rowStyle(accountRowPrefix, m.uiFocus == accountRowPrefix, snapshot.State == "signed-out")
	const noLoginLabel = "Not signed in"
	label := row.marker() + accountTableCell(noLoginLabel, max(len(noLoginLabel)+1, emailWidth-2))
	line := paint(row.style("text"), label)
	if row.selected {
		line = paint(row.style("clientCodex"), label+chromeText("✓"))
	}
	lineW := uiNarrowSafeWidth(p.Width)
	p.hit(accountRowPrefix, 1, len(p.Lines), lineW, 1)
	p.line(line + row.line("", "value", max(0, lineW-ansi.StringWidth(line))))
	for _, account := range snapshot.Accounts {
		id := accountRowPrefix + account.Key
		row := m.rowStyle(id, account.Key != "" && id == m.uiFocus, m.currentAccount(account.Key))
		usage := account.Usage
		nameRole := "text"
		if row.selected {
			nameRole = "clientCodex"
		}
		nameWidth := emailWidth
		icons := ""
		if emailWidth >= 5 {
			nameWidth -= 3
			selected, reset := " ", " "
			if row.selected {
				selected = chromeText("✓")
			}
			if usage.current() && usage.ResetCount != nil && *usage.ResetCount > 0 {
				reset = "↻"
			}
			if asciiUI() {
				reset = strings.ReplaceAll(reset, "↻", "+")
			}
			icons = paint(row.style("value"), " ") + paint(row.style("clientCodex"), selected) + paint(row.style("warn"), reset)
		}
		gap := paint(row.style("value"), "  ")
		cell := func(minutes, width int) string {
			value := ansi.Truncate(m.accountQuotaCellStyled(usage, minutes, width, row.style), width, "…")
			return value + paint(row.style("value"), strings.Repeat(" ", width-ansi.StringWidth(value)))
		}
		quota := cell(300, shortWidth) + gap + cell(10080, weeklyWidth)
		if status, role := accountUsageStatus(usage, m.accountUsagePending); status != "" {
			quota = paint(row.style(role), accountTableCell(status, shortWidth+2+weeklyWidth))
		}
		y := len(p.Lines)
		identity, workspace := codexRosterIdentity(account), strings.TrimSpace(cleanUI(account.Workspace))
		identityGap := gap
		if ansi.StringWidth(identity) == nameWidth+1 {
			// Reclaim one of the two gap cells before splitting a row solely
			// for one character. The Plan and quota origins do not move.
			nameWidth++
			identityGap = paint(row.style("value"), " ")
		}
		name, marker := codexRosterLabel(identity, workspace, nameWidth), row.marker()
		// Use the full row when the compact address itself, or even the
		// first workspace character, would be lost to the quota columns.
		wideWidth := lineW - ansi.StringWidth(marker+icons)
		needsRoom := ansi.StringWidth(identity) > nameWidth ||
			workspace != "" && name == identity
		if wideWidth > nameWidth && (needsRoom ||
			p.Width < 50 && row.cursor && name != codexRosterLabel(identity, workspace, wideWidth)) {
			// Even a domain wider than the whole viewport stays readable.
			parts := strings.Split(ansi.Hardwrap(identity, wideWidth, true), "\n")
			appendIdentityLine := func(text, adornment string) {
				line := paint(row.style(nameRole), marker+text) + adornment
				p.line(line + row.line("", "value", max(0, lineW-ansi.StringWidth(line))))
				marker = "  "
			}
			for _, part := range parts[:len(parts)-1] {
				appendIdentityLine(part, "")
			}
			last := parts[len(parts)-1]
			name = codexRosterLabel(last, workspace, wideWidth)
			if workspace != "" && name == last {
				appendIdentityLine(last, "")
				name = ansi.Truncate(workspace, wideWidth, "…")
			}
			appendIdentityLine(name, icons)
			name, marker = "", "  "
			icons = paint(row.style("value"), strings.Repeat(" ", ansi.StringWidth(icons)))
		}
		p.line(paint(row.style(nameRole), marker+accountTableCell(name, nameWidth)) + icons + identityGap +
			paint(row.style("value"), accountTableCell(accountPlan(account), planWidth)) + gap +
			quota)
		if account.Key != "" {
			p.hit(id, 1, y, lineW, len(p.Lines)-y)
		}
	}
}

// codexRosterIdentity is display-only: selection and details still use the full account key.
func codexRosterIdentity(a savedCodexAccount) string {
	name := accountName(a)
	at := strings.LastIndexByte(name, '@')
	if at <= 0 || at == len(name)-1 {
		return name // e.g. an API-key alias rather than an email
	}
	local := name[:at]
	rest := local
	for n := 0; n < 4 && rest != ""; n++ {
		cluster, _ := ansi.FirstGraphemeCluster(rest, ansi.GraphemeWidth)
		rest = rest[len(cluster):]
	}
	return local[:len(local)-len(rest)] + name[at:]
}

// Preserve the compact email before allotting terminal cells to the workspace.
func codexRosterLabel(identity, workspace string, width int) string {
	const sep = " · "
	if workspace != "" {
		remaining := width - ansi.StringWidth(identity+sep)
		if remaining > 0 {
			part := ansi.Truncate(workspace, remaining, "…")
			if part != "" && part != "…" {
				return identity + sep + part
			}
		}
	}
	return ansi.Truncate(identity, width, "…")
}

func accountName(a savedCodexAccount) string {
	if email := cleanUI(a.Email); email != "" {
		return email
	}
	return orUnknown(cleanUI(a.Alias))
}

func accountPlan(a savedCodexAccount) string {
	if plan := cleanUI(a.Plan); plan != "" {
		return plan
	}
	return "—"
}

func accountTableCell(value string, width int) string {
	value = ansi.Truncate(value, width, strings.Repeat(".", min(3, width)))
	return value + strings.Repeat(" ", max(0, width-ansi.StringWidth(value)))
}

func accountUsageStatus(usage *savedAccountUsage, pending bool) (string, string) {
	switch {
	case usage.unauthorized():
		return "HTTP 401", "warn"
	case usage.timedOut():
		return "Timed out", "warn"
	case usage.lookupFailed():
		if usage.Refresh.ErrorCode == "RequestFailed" {
			return "Request failed", "warn"
		}
		return "Check failed", "warn"
	case pending && (usage == nil || usage.Primary == nil && usage.Secondary == nil):
		return "Checking…", "muted"
	default:
		return "", ""
	}
}

func (m harborModel) accountQuotaCellStyled(usage *savedAccountUsage, minutes, width int, style func(string) lipgloss.Style) string {
	if window := m.accountQuotaWindow(usage, minutes); window != nil {
		remaining := int(math.Round(100 - min(100, max(0, *window.UsedPercent))))
		role := m.accountQuotaRole(remaining)
		value := paint(style(role), fmt.Sprintf("%-4s", fmt.Sprint(remaining)+"%"))
		resetFormat, quotaWidth := shortResetFormat, shortQuotaWidth
		if minutes == 10080 {
			resetFormat, quotaWidth = weeklyResetFormat, weeklyQuotaWidth
		}
		if window.ResetsAt > 0 && width >= quotaWidth {
			reset := time.Unix(window.ResetsAt, 0).Local().Format(resetFormat)
			value += paint(style("value"), " "+reset)
		}
		if cells := width - quotaWidth; cells >= 5 {
			value = accountQuotaMeter(remaining, cells-1, role, style) + paint(style("value"), " ") + value
		}
		return value
	}
	if m.accountUsagePending {
		return paint(style("value"), "...")
	}
	return paint(style("value"), "N/A")
}

func (m harborModel) accountQuotaRole(remaining int) string {
	if m.accountUsagePending || m.accountUsageError != nil {
		return "muted"
	}
	return quotaRemainingRole(remaining)
}

func quotaRemainingRole(remaining int) string {
	switch {
	case remaining <= 20:
		return "bad"
	case remaining <= 40:
		return "warn"
	default:
		return "ok"
	}
}

func (m harborModel) accountQuotaWindow(usage *savedAccountUsage, minutes int) *savedUsageWindow {
	// Registry and local snapshots provide display-only quota during refresh.
	if usage.current() || (m.accountUsagePending && usage != nil && (usage.Source == "cache" || usage.Source == "local")) {
		for _, window := range []*savedUsageWindow{usage.Primary, usage.Secondary} {
			if window != nil && window.UsedPercent != nil && window.Minutes == minutes {
				return window
			}
		}
	}
	return nil
}

func accountQuotaMeter(remaining, cells int, role string, style func(string) lipgloss.Style) string {
	if cells <= 0 {
		return ""
	}
	filled := (remaining*cells + 50) / 100
	if remaining > 0 && remaining < 100 {
		filled = min(cells-1, max(1, filled))
	}
	filled = max(0, min(cells, filled))
	fill, track := "▆", "─"
	if asciiUI() {
		fill, track = "#", "-"
	}
	return paint(style(role), strings.Repeat(fill, filled)) + paint(style("border"), strings.Repeat(track, cells-filled))
}

func (m harborModel) accountsPage() (uiPage, bool) {
	if m.screen != "accounts" && !strings.HasPrefix(m.screen, "accounts-") {
		return uiPage{}, false
	}
	content := m.accountContent()
	footer := newUIPage(m.width, 10000)
	actions := m.accountActions()
	footer.shortcuts(actions, m.uiFocus)
	if m.screen != "accounts-busy" && m.screen != "accounts-reset-confirm" && m.screen != "accounts-resetting" && m.screen != "accounts-signout-confirm" && m.screen != "accounts-remove-confirm" {
		footer.Hint = scrollHint
	}
	if m.screen == "accounts" {
		footer.Hint = "↑↓/jk choose · " + tabHint + " · PgUp/PgDn scroll"
	}
	return content.withViewportFooter(footer, m.height, m.scroll), true
}

func (m harborModel) accountActivate(id string) (tea.Model, tea.Cmd) {
	if strings.HasPrefix(id, "nav:") {
		return m.activateSessions(id)
	}
	if m.screen == "accounts" && (id == "account:i" || id == "account:agy-detail" || id == agyAccountRowID || strings.HasPrefix(id, accountRowPrefix)) {
		if id == "account:agy-detail" || id == agyAccountRowID {
			m.accountListScroll = m.scroll
			m.uiFocus = agyAccountRowID
			m.screen = "accounts-agy-detail"
			m.scroll = 0
			return m, nil
		}
		if id == accountRowPrefix {
			return m.updateAccounts("o")
		}
		if strings.HasPrefix(id, accountRowPrefix) {
			m.accountRow = strings.TrimPrefix(id, accountRowPrefix)
		}
		m.accountListScroll = m.scroll
		m.screen = "accounts-detail"
		m.scroll = 0
		m.accountResetNotice = ""
		return m, nil
	}
	switch id {
	case "account:agy-import":
		if m.screen == "accounts" {
			m.accountListScroll = m.scroll
		}
		m.accountResultAGY = true
		m.screen, m.scroll = "accounts-busy", 0
		return m, launchAGYImport()
	case "account:agy-switch":
		m.accountListScroll = m.scroll
		return m.startAGYSwitch(false)
	case "account:agy-launch":
		if !m.canLaunchAGYSwitch() {
			return m, nil
		}
		return m.startAGYSwitch(true)
	case "account:cancel-wait":
		if m.agySwitchWaiting {
			m.agySwitchGeneration++
			m.agySwitchPending, m.agySwitchWaiting, m.agySwitchLaunch = false, false, false
			m.accountWaitReason = ""
			m.screen, m.scroll = "accounts", m.accountListScroll
			m.uiFocus = agyAccountRowID
			return m, m.beginAGYAccountInspect()
		}
		if m.accountWaiting == nil {
			return m, nil
		}
		if !m.cancelAccountOperation() {
			return m, nil
		}
		m.screen, m.scroll = "accounts", m.accountListScroll
		m.reconcileAccountRow()
		return m, nil
	case "account:o", "account:signout-shortcut":
		return m.updateAccounts("o")
	case "account:confirm-signout":
		if m.screen == "accounts-signout-confirm" {
			return m.submitAccountReview("signed-out")
		}
	case "account:remove":
		return m.reviewAccountRemoval()
	case "account:confirm-remove":
		if m.screen == "accounts-remove-confirm" {
			return m.submitAccountReview("remove")
		}
	case "account:cancel-review":
		m.screen, m.scroll = m.accountReview.returnTo, 0
		m.accountReview = accountActionReview{}
		if m.screen == "accounts" {
			m.scroll = m.accountListScroll
			m.reconcileAccountRow()
		}
		return m, nil
	case "account:use-reset":
		return m.reviewAccountReset()
	case "account:confirm-reset":
		return m.submitAccountReset()
	case "account:cancel-reset":
		m.accountResetReview = ""
		m.screen, m.scroll = "accounts-detail", 0
		return m, nil
	case "account:?":
		return m.Update(uiKey("?"))
	case "account:back":
		if m.screen == "accounts-agy-detail" || m.screen == "accounts-agy-switch" {
			refresh := m.screen == "accounts-agy-switch"
			m.screen = "accounts"
			m.scroll = m.accountListScroll
			m.uiFocus = agyAccountRowID
			if refresh {
				return m, m.beginAGYAccountInspect()
			}
			return m, nil
		}
		if m.screen == "accounts-detail" || m.screen == "accounts-result" {
			wasAGY := m.screen == "accounts-result" && m.accountResultAGY
			m.screen = "accounts"
			m.scroll = m.accountListScroll
			if wasAGY {
				m.uiFocus = agyAccountRowID
			} else {
				m.uiFocus = accountRowPrefix + m.accountRow
				m.reconcileAccountRow()
			}
			return m, nil
		}
		m.scroll = 0
		return m.updateAccounts("esc")
	}
	for _, a := range m.accountActions() {
		if a.ID == id {
			if m.screen == "accounts-detail" {
				m.screen, m.scroll = "accounts", m.accountListScroll
				m.uiFocus = accountRowPrefix + m.accountRow
				m.reconcileAccountRow()
			}
			return m.updateAccounts(a.Key)
		}
	}
	return m, nil
}

func (m harborModel) accountNavigableRows() []string {
	var rows []string
	if m.accountProfile != nil && m.accountSnapshot != nil {
		rows = append(rows, accountRowPrefix)
		for _, a := range m.accountSnapshot.Accounts {
			if a.Key != "" {
				rows = append(rows, accountRowPrefix+a.Key)
			}
		}
	}
	rows = append(rows, agyAccountRowID)
	return rows
}

func (m *harborModel) reconcileAccountRow() {
	if m.uiFocus == agyAccountRowID {
		return
	}
	if m.accountProfile == nil || m.accountSnapshot == nil {
		m.accountRow = ""
		m.uiFocus = agyAccountRowID
		return
	}
	if m.accountSnapshot.State == "unavailable" && len(m.accountSnapshot.Accounts) == 0 && m.uiFocus != accountRowPrefix {
		m.accountRow = ""
		m.uiFocus = agyAccountRowID
		return
	}
	if _, ok := m.selectedAccount(); !ok {
		m.accountRow = ""
		if m.uiFocus != accountRowPrefix && m.accountSnapshot.State != "signed-out" {
			for _, a := range m.accountSnapshot.Accounts {
				if a.Key != "" && (m.accountRow == "" || m.currentAccount(a.Key)) {
					m.accountRow = a.Key
				}
			}
		}
	}
	m.uiFocus = accountRowPrefix + m.accountRow
}

func (m *harborModel) moveAccountRow(delta int) bool {
	rows := m.accountNavigableRows()
	if len(rows) == 0 {
		return false
	}
	current := m.uiFocus
	index := -1
	for i, id := range rows {
		if id == current {
			index = i
			break
		}
	}
	if index < 0 {
		fallback := accountRowPrefix + m.accountRow
		for i, id := range rows {
			if id == fallback {
				index = i
				break
			}
		}
	}
	if index < 0 {
		index = 0
	}
	index = max(0, min(len(rows)-1, index+delta))
	m.uiFocus = rows[index]
	if strings.HasPrefix(m.uiFocus, accountRowPrefix) {
		m.accountRow = strings.TrimPrefix(m.uiFocus, accountRowPrefix)
	}
	content := m.accountContent()
	page, _ := m.accountsPage()
	visible := len(content.Lines) - page.MaxScroll
	for _, hit := range content.Hits {
		if hit.ID == m.uiFocus {
			bottom := hit.Y + max(1, hit.H) - 1
			target := min(max(0, hit.Y-content.PinnedTop), max(m.scroll, bottom-visible+1))
			m.scroll = clampScroll(target, 0, page.MaxScroll)
			break
		}
	}
	return true
}

func (m *harborModel) applyAccountRead(read appAccountRead) tea.Cmd {
	if read.generation != m.accountGeneration || m.accountProfile == nil || read.request.Profile != *m.accountProfile || m.accountSnapshot == nil {
		return nil
	}
	snapshot := *m.accountSnapshot
	switch read.request.Action {
	case "usage", "refresh-usage":
		m.accountUsagePending = false
		m.accountUsageError = nil
		if read.err != nil {
			m.accountUsageError = read.err
			if read.request.Action == "refresh-usage" && read.result.State != "" && read.result.Accounts != nil {
				m.setAccountRoster(read.result)
				m.reconcileAccountRow()
			}
			return nil
		}
		if read.request.Action == "refresh-usage" {
			m.cacheAccountSnapshot(read.result)
			m.reconcileAccountRow()
			return nil
		}
		snapshot.UsageCacheWarning = read.result.UsageCacheWarning
		refreshed := make(map[string]savedCodexAccount, len(read.result.Accounts))
		for _, a := range read.result.Accounts {
			refreshed[a.Key] = a
		}
		snapshot.Accounts = append([]savedCodexAccount(nil), snapshot.Accounts...)
		for i := range snapshot.Accounts {
			a := &snapshot.Accounts[i]
			a.Usage = nil
			if batch, ok := refreshed[a.Key]; ok && a.Key != "" {
				a.Usage = batch.Usage
				if batch.Plan != "" {
					a.Plan = batch.Plan
				}
				if batch.Workspace != "" {
					a.Workspace = batch.Workspace
				}
			}
		}
	case "reset":
		if m.screen != "accounts-resetting" || m.accountResetReview != read.request.Selected {
			return nil
		}
		m.screen, m.scroll = "accounts-detail", 0
		m.accountResetReview = ""
		switch read.result.ResetOutcome {
		case "already_redeemed":
			m.accountResetNotice = "Reset card already redeemed."
		case "nothing_to_reset":
			m.accountResetNotice = "No quota needs resetting."
		case "no_credit":
			m.accountResetNotice = "No available reset card."
		default:
			m.accountResetNotice = "Reset completed."
		}
		if read.err != nil {
			m.accountResetNotice = read.err.Error() + "."
		}
		return m.loadAccountUsage(false)
	}
	m.cacheAccountSnapshot(snapshot)
	return nil
}

func (m harborModel) accountsPageInput(msg tea.Msg) (tea.Model, tea.Cmd, bool) {
	if done, ok := msg.(appAGYImportDone); ok {
		m.accountResult = done.result
		m.screen, m.scroll, m.uiFocus = "accounts-result", 0, "account:back"
		return m, nil, true
	}
	if claude, ok := msg.(appClaudeAccountStatus); ok {
		if claude.generation == m.claudeAccountGeneration &&
			claude.status.Binding == m.claudeAccountRequest && claude.status.Binding == existingClaudeBinding(m.profiles, m.activeProfile) {
			m.claudeAccount = &claude.status
		}
		return m, nil, true
	}
	if agyStatus, ok := msg.(appAGYAccountStatus); ok {
		if agyStatus.generation != m.agyAccountGeneration {
			return m, nil, true
		}
		if agyStatus.err == nil {
			copySnap := agyStatus.snapshot
			m.agyAccount = &copySnap
		}
		if m.screen == "accounts" && m.accountProfile == nil {
			m.reconcileAccountRow()
		}
		return m, nil, true
	}
	if agyRetry, ok := msg.(appAGYSwitchRetry); ok {
		if m.screen != "accounts-busy" || !m.agySwitchWaiting || agyRetry.generation != m.agySwitchGeneration {
			return m, nil, true
		}
		service, ok := m.service.(agyAccountService)
		if !ok {
			m.agySwitchPending, m.agySwitchWaiting, m.agySwitchLaunch = false, false, false
			m.screen, m.scroll, m.uiFocus = "accounts-result", 0, "account:back"
			m.accountResult = "Antigravity account coordination is unavailable in this environment."
			return m, nil, true
		}
		m.agySwitchWaiting, m.accountWaitReason = false, ""
		return m, checkAGYSwitchCmd(service, agyRetry.generation, agyRetry.launch), true
	}
	if agyChecked, ok := msg.(appAGYSwitchChecked); ok {
		if m.screen != "accounts-busy" || !m.agySwitchPending || agyChecked.generation != m.agySwitchGeneration {
			return m, nil, true
		}
		var pending *accountTurnPending
		if errors.As(agyChecked.err, &pending) && pending.detail == "" {
			m.agySwitchWaiting = true
			m.accountWaitReason = pending.Error()
			return m, retryAGYSwitchCmd(agyChecked.generation, agyChecked.launch), true
		}
		if agyChecked.err != nil {
			m.agySwitchPending, m.agySwitchWaiting, m.agySwitchLaunch = false, false, false
			m.accountWaitReason = ""
			m.screen, m.scroll, m.uiFocus = "accounts-result", 0, "account:back"
			m.accountResult = agyChecked.err.Error()
			return m, nil, true
		}
		readiness := agyChecked.readiness
		m.agySwitchReady = &readiness
		if readiness.Snapshot.Observed {
			copySnap := readiness.Snapshot
			m.agyAccount = &copySnap
		}
		if agyChecked.launch {
			if readiness.AGYProgram == "" || readiness.LaunchBlockReason != "" {
				m.agySwitchPending, m.agySwitchWaiting, m.agySwitchLaunch = false, false, false
				m.screen, m.scroll, m.uiFocus = "accounts-result", 0, "account:back"
				reason := readiness.LaunchBlockReason
				if reason == "" {
					reason = "Official Antigravity CLI (agy) is unavailable."
				}
				m.accountResult = reason
				return m, nil, true
			}
			m.agySwitchWaiting = false
			return m, launchAGYSwitchCmd(agyChecked.generation, readiness), true
		}
		m.agySwitchPending, m.agySwitchWaiting, m.agySwitchLaunch = false, false, false
		m.accountWaitReason = ""
		m.screen, m.scroll = "accounts-agy-switch", 0
		m.uiFocus = "account:back"
		if m.canLaunchAGYSwitch() {
			m.uiFocus = "account:agy-launch"
		}
		return m, nil, true
	}
	if agyExecDone, ok := msg.(appAGYSwitchExecDone); ok {
		if m.screen != "accounts-busy" || agyExecDone.generation != m.agySwitchGeneration {
			return m, nil, true
		}
		m.agySwitchPending, m.agySwitchWaiting, m.agySwitchLaunch = false, false, false
		m.accountWaitReason = ""
		m.screen, m.scroll, m.uiFocus = "accounts-result", 0, "account:back"
		if agyExecDone.err != nil {
			m.accountResult = fmt.Sprintf("Official Antigravity CLI exited with an error: %v\nHarbor does not read OS Keychain credentials or call Google APIs directly.\nRun /usage or send a prompt in a Harbor AGY session, then press r in Accounts to refresh the passive snapshot.", agyExecDone.err)
		} else {
			m.accountResult = "Official Antigravity CLI session closed.\nHarbor does not read OS Keychain credentials or call Google APIs directly.\nRun /usage or send a prompt in a Harbor AGY session, then press r in Accounts to refresh the passive snapshot."
		}
		return m, m.beginAGYAccountInspect(), true
	}
	if retry, ok := msg.(appAccountRetry); ok {
		if m.screen != "accounts-busy" || m.accountWaiting != retry.operation || m.accountRetryInFlight {
			return m, nil, true
		}
		m.accountRetryInFlight = true
		return m, runAccountOperation(retry.operation), true
	}
	if status, ok := msg.(appAccountStatus); ok {
		if status.agyLoaded && status.agy != nil && status.agyGeneration == m.agyAccountGeneration {
			copySnap := *status.agy
			m.agyAccount = &copySnap
		}
		if status.generation != m.accountGeneration || m.accountProfile == nil || status.profile != *m.accountProfile {
			return m, nil, true
		}
		if status.err != nil {
			m.accountUsagePending = false
			m.accountUsageError = status.err
			if m.accountSnapshot == nil {
				status.result.Detail = status.err.Error()
				m.accountSnapshot = &status.result
			}
			if m.screen == "accounts" {
				m.reconcileAccountRow()
			}
			return m, nil, true
		}
		m.setAccountRoster(status.result)
		if m.screen == "accounts" {
			m.reconcileAccountRow()
		}
		cmd := m.loadAccountUsage(status.renewLogin)
		return m, cmd, true
	}
	if read, ok := msg.(appAccountRead); ok {
		cmd := m.applyAccountRead(read)
		return m, cmd, true
	}
	if done, ok := msg.(appAccountDone); ok {
		if m.screen != "accounts-busy" || done.profile != nil && (m.accountProfile == nil || *done.profile != *m.accountProfile) ||
			done.operation != nil && done.operation.generation != m.accountGeneration {
			if done.snapshot != nil {
				done.snapshot.login.close()
			}
			if done.operation != nil {
				done.operation.login.close()
				if done.operation == m.accountQuitAfter {
					m.accountQuitAfter = nil
					next, cmd := m.closePopup()
					return next, cmd, true
				}
			}
			return m, nil, true
		}
		if done.operation != nil {
			m.accountRetryInFlight = false
			if done.err == nil && done.snapshot != nil && done.snapshot.login != nil {
				m.accountRetryInFlight = true
				done.operation.login = done.snapshot.login
				done.snapshot.login = nil
				return m, runAccountOperation(done.operation), true
			}
			var pending *accountTurnPending
			if done.operation.action != "remove" && errors.As(done.err, &pending) && pending.detail == "" {
				m.accountWaiting, m.accountWaitReason = done.operation, pending.Error()
				return m, retryAccountOperation(done.operation), true
			}
			done.operation.login.close()
			if done.operation.cancel != nil {
				done.operation.cancel()
			}
			m.accountWaiting, m.accountWaitReason = nil, ""
		}
		var cmd tea.Cmd
		if done.snapshot != nil && m.accountProfile != nil && done.snapshot.State != "" &&
			(done.snapshot.Removal == nil || done.snapshot.Removal.InRegistry != nil) {
			m.setAccountRoster(*done.snapshot)
			if done.operation == nil || done.operation.action != "remove" {
				cmd = m.loadAccountUsage(false)
			}
		} else if m.accountUsagePending {
			cmd = m.beginAccountInspect()
		}
		m.screen = "accounts-result"
		m.scroll = 0
		m.uiFocus = "account:back"
		m.accountResult = done.result
		if done.err != nil {
			m.accountResult = done.err.Error()
			if done.result != "" {
				m.accountResult += "\n" + done.result
			}
		}
		return m, cmd, true
	}
	if m.screen != "accounts" && !strings.HasPrefix(m.screen, "accounts-") {
		return m, nil, false
	}
	switch v := msg.(type) {
	case tea.MouseMsg:
		event := toUIMouseEvent(v)
		if m.screen == "accounts-busy" || m.screen == "accounts-resetting" {
			if m.screen == "accounts-busy" && (m.accountWaiting != nil || m.agySwitchWaiting) &&
				event.Kind == uiMouseClick && event.Button == tea.MouseLeft &&
				m.cachedHitTarget(event.X, event.Y) == "account:cancel-wait" {
				next, cmd := m.accountActivate("account:cancel-wait")
				return next, cmd, true
			}
			return m, nil, true
		}
		if _, delta, wheel := wheelDelta(v); wheel {
			m.scroll = clampScroll(m.scroll, delta, m.mousePageState().MaxScroll)
			return m, nil, true
		}
		if event.Kind == uiMouseClick && event.Button == tea.MouseLeft {
			id := m.cachedHitTarget(event.X, event.Y)
			if (strings.HasPrefix(id, accountRowPrefix) || id == agyAccountRowID) && m.uiFocus != id {
				if strings.HasPrefix(id, accountRowPrefix) {
					m.accountRow = strings.TrimPrefix(id, accountRowPrefix)
				}
				m.uiFocus = id
				return m, nil, true
			}
			n, c := m.accountActivate(id)
			return n, c, true
		}
		return m, nil, true
	case tea.KeyPressMsg:
		page, _ := m.accountsPage()
		if m.screen == "accounts-busy" && v.String() == "ctrl+c" {
			next, cmd := m.closePopup()
			return next, cmd, true
		}
		if m.screen == "accounts-busy" && (m.accountWaiting != nil || m.agySwitchWaiting) && v.String() == "esc" {
			next, cmd := m.accountActivate("account:cancel-wait")
			return next, cmd, true
		}
		if m.screen == "accounts-busy" || m.screen == "accounts-resetting" {
			return m, nil, true
		}
		key := v.String()
		switch key {
		case "down", "j":
			if m.screen != "accounts" || !m.moveAccountRow(1) {
				m.scroll = clampScroll(m.scroll, 1, page.MaxScroll)
			}
		case "up", "k":
			if m.screen != "accounts" || !m.moveAccountRow(-1) {
				m.scroll = clampScroll(m.scroll, -1, page.MaxScroll)
			}
		case "pgdown":
			m.scroll = clampScroll(m.scroll, max(1, m.height/2), page.MaxScroll)
		case "pgup":
			m.scroll = clampScroll(m.scroll, -max(1, m.height/2), page.MaxScroll)
		case "enter":
			target := m.uiFocus
			if m.screen == "accounts" && !strings.HasPrefix(target, "nav:") {
				switch m.uiFocus {
				case agyAccountRowID:
					target = "account:agy-detail"
				case accountRowPrefix:
					target = accountRowPrefix
				default:
					target = "account:i"
				}
			}
			if m.screen == "accounts-agy-switch" {
				if m.canLaunchAGYSwitch() {
					target = "account:agy-launch"
				} else {
					return m, nil, true
				}
			}
			if m.screen == "accounts-reset-confirm" {
				target = "account:cancel-reset"
			}
			if m.screen == "accounts-signout-confirm" || m.screen == "accounts-remove-confirm" {
				target = "account:cancel-review"
			}
			n, c := m.accountActivate(target)
			return n, c, true
		case "esc", "q":
			target := "account:back"
			if m.screen == "accounts-reset-confirm" {
				target = "account:cancel-reset"
			}
			if m.screen == "accounts-signout-confirm" || m.screen == "accounts-remove-confirm" {
				target = "account:cancel-review"
			}
			n, c := m.accountActivate(target)
			return n, c, true
		case "i":
			target := "account:i"
			if m.agyAccountFocused() {
				target = "account:agy-detail"
			}
			n, c := m.accountActivate(target)
			return n, c, true
		case "s", "o":
			if key == "s" && m.screen == "accounts-detail" {
				n, c := m.accountActivate("account:" + key)
				return n, c, true
			}
			n, c := m.updateAccounts(key)
			return n, c, true
		default:
			for _, a := range m.accountActions() {
				if key == a.Key {
					n, c := m.accountActivate(a.ID)
					return n, c, true
				}
			}
		}
		return m, nil, true
	}
	return m, nil, false
}
