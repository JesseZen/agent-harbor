package main

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
)

var mcpPresetChoices = []struct {
	id          mcpPreset
	label       string
	description string
}{
	{mcpPresetChrome, "Browser / Chrome DevTools", "Open and inspect pages in Chrome. Uses Google's Chrome DevTools MCP and requires Chrome and npx."},
	{mcpPresetComputer, "Computer Use / OpenAI", "Operate Mac apps using the Computer Use helper installed by the ChatGPT desktop app."},
	{mcpPresetCustom, "Custom MCP", "Enter a local command or a remote URL."},
}

func (m harborModel) openExtensionsMCPManualForm() (tea.Model, tea.Cmd, bool) {
	m.ext.mcpAddName = ""
	m.ext.mcpAddTarget = ""
	m.ext.mcpAddCursor = 0
	m.ext.notice = ""
	m.input.SetValue("")
	m.screen = "extensions-mcp-add"
	return m, m.input.Focus(), true
}

func (m harborModel) extensionsMCPPresetPage() uiPage {
	p := newUIPage(m.width, m.height)
	p.title("Add MCP Server")
	extNarrowWrap(&p, "muted", "Profile: "+m.extScopeEnvLabel(m.ext.mcpPresetScope, false))
	p.PinnedTop = len(p.Lines)

	footer := newUIPage(m.width, m.height)
	footer.shortcuts(m.extensionsActions(), "")
	bodyHeight := max(1, m.height-p.PinnedTop-len(footer.shortcutBar().Lines))
	layout := resolveUIColumnLayout(m.width, bodyHeight, uiColumnsSpec{})
	items := make([]uiListItem, len(mcpPresetChoices))
	for i, choice := range mcpPresetChoices {
		id := fmt.Sprintf("ext-mcppreset:%d", i)
		items[i] = uiListItem{ID: id, Label: choice.label, Row: m.extRowStyle(id, i == m.ext.mcpPresetCursor, false)}
	}
	list := m.extPickerListSpec(items, m.ext.mcpPresetCursor, extPickerViewport{}, min(bodyHeight, len(items)), "")
	chosen := mcpPresetChoices[m.ext.mcpPresetCursor]
	if layout.Split {
		left, right := layout.newPanes()
		left.list(list)
		extPreviewWrapped(&right, uiListLineWidth(right.Width), "value", chosen.description)
		p.columns(left, right, uiColumnsOptions{Height: bodyHeight, LeftFocus: m.ext.mcpPresetCursor})
	} else {
		p.list(list)
		p.line("")
		extNarrowWrap(&p, "muted", chosen.description)
	}
	return p.withViewportFooter(footer, m.height, m.scroll)
}

func (m harborModel) extensionsMCPPresetActions() []uiAction {
	if m.ext.busyText != "" {
		return nil
	}
	actions := []uiAction{{ID: "ext:mcp-preset-install", Key: "enter", Label: "Add to Profile", Primary: true}}
	if mcpPresetChoices[m.ext.mcpPresetCursor].id == mcpPresetChrome {
		actions = append(actions, uiAction{ID: "ext:mcp-preset-mode", Key: "space", Label: "Browser mode"})
	}
	return append(actions, uiAction{ID: "ext:back", Key: "esc", Label: "Back"})
}

func (m harborModel) extensionsMCPPresetConfirmPage() uiPage {
	p := newUIPage(m.width, m.height)
	choice := mcpPresetChoices[m.ext.mcpPresetCursor]
	p.title(choice.label)
	extNarrowWrap(&p, "muted", "Profile: "+m.extScopeEnvLabel(m.ext.mcpPresetScope, false))
	p.PinnedTop = len(p.Lines)
	p.line("")
	switch choice.id {
	case mcpPresetChrome:
		mode := "Isolated Chrome"
		description := "Starts a separate Chrome session for browser tasks."
		if m.ext.mcpAttachChrome {
			mode = "Existing Chrome"
			description = "In Chrome 144 or later, enable remote debugging at chrome://inspect/#remote-debugging. The tool can access open tabs and signed-in sites after you approve the connection in Chrome."
		}
		p.controlRow(uiControlRow{ID: "ext:mcp-preset-mode", Label: "Browser mode", Value: mode, Stepper: true, Cursor: true, ActivePane: true, Hovered: m.extHovered("ext:mcp-preset-mode")})
		extNarrowWrap(&p, "value", description)
		extNarrowWrap(&p, "muted", "Requires Chrome and npx on this host.")
	case mcpPresetComputer:
		extNarrowWrap(&p, "value", "Requires ChatGPT for macOS with Computer Use enabled. Grant macOS Screen Recording and Accessibility when prompted, then approve the app in Codex.")
	}
	if notice, role := m.extStatusStrip(); notice != "" {
		p.line("")
		extNarrowWrap(&p, role, notice)
	}
	footer := newUIPage(m.width, m.height)
	footer.shortcuts(m.extensionsActions(), "")
	return p.withViewportFooter(footer, m.height, m.scroll)
}

func (m harborModel) extensionsMCPPresetKeyInput(key string) (tea.Model, tea.Cmd, bool) {
	switch key {
	case "esc", "q":
		return m.extensionsActivate("ext:back")
	case "enter":
		if m.screen == "extensions-mcp-presets" {
			return m.extensionsActivate("ext:mcp-preset-open")
		}
		return m.extensionsActivate("ext:mcp-preset-install")
	case "space", "left", "right":
		if m.screen == "extensions-mcp-preset-confirm" {
			return m.extensionsActivate("ext:mcp-preset-mode")
		}
	case "up", "k", "down", "j", "pgup", "pgdown":
		delta := 1
		if key == "up" || key == "k" || key == "pgup" {
			delta = -1
		}
		if m.screen == "extensions-mcp-preset-confirm" {
			if key == "pgup" || key == "pgdown" {
				delta *= 8
			}
			m.scroll = clampScroll(m.scroll, delta, m.extensionsMCPPresetConfirmPage().MaxScroll)
		} else {
			m.ext.mcpPresetCursor = max(0, min(len(mcpPresetChoices)-1, m.ext.mcpPresetCursor+delta))
		}
	}
	return m, nil, true
}

func (m harborModel) extensionsMCPPresetMouseClick(target string) (tea.Model, tea.Cmd, bool) {
	if index, ok := strings.CutPrefix(target, "ext-mcppreset:"); ok && m.screen == "extensions-mcp-presets" {
		i, err := strconv.Atoi(index)
		if err == nil && i >= 0 && i < len(mcpPresetChoices) {
			if m.ext.mcpPresetCursor == i {
				return m.extensionsActivate("ext:mcp-preset-open")
			}
			m.ext.mcpPresetCursor = i
		}
		return m, nil, true
	}
	return m, nil, false
}

func (m harborModel) extensionsMCPPresetActivate(id string, svc extensionsV2Service, scope extensionScope, scopeKey string, gen uint64) (tea.Model, tea.Cmd, bool) {
	switch id {
	case "ext:mcp-verify":
		entry, ok := m.selectedExtEntry()
		if !ok || entry.mcp == nil || !entry.mcp.Enabled || mcpPresetForItem(*entry.mcp) == mcpPresetCustom {
			return m, nil, true
		}
		m.ext.mcpVerifyTarget = entry.mcp
		m.screen = "extensions-mcp-verify"
		m.scroll = 0
		return m, nil, true
	case "ext:mcp-verified":
		if m.screen != "extensions-mcp-verify" || m.ext.mcpVerifyTarget == nil {
			return m, nil, true
		}
		if m.ext.mcpVerified == nil {
			m.ext.mcpVerified = map[string]bool{}
		}
		m.ext.mcpVerified[m.ext.mcpVerifyTarget.ID] = true
		m.ext.notice = "Function check marked verified for this popup."
		m.ext.noticeWarn = false
		m.ext.mcpVerifyTarget = nil
		m.screen = "extensions"
		m.scroll = 0
		return m, nil, true
	case "ext:mcp-preset-open":
		if m.screen != "extensions-mcp-presets" {
			return m, nil, true
		}
		if mcpPresetChoices[m.ext.mcpPresetCursor].id == mcpPresetCustom {
			return m.openExtensionsMCPManualForm()
		}
		m.ext.notice = ""
		m.screen = "extensions-mcp-preset-confirm"
		m.scroll = 0
		return m, nil, true
	case "ext:mcp-preset-mode", "ext:mcp-preset-mode:prev", "ext:mcp-preset-mode:next":
		if m.screen == "extensions-mcp-preset-confirm" && m.ext.busyText == "" && mcpPresetChoices[m.ext.mcpPresetCursor].id == mcpPresetChrome {
			m.ext.mcpAttachChrome = !m.ext.mcpAttachChrome
			m.scroll = 0
		}
		return m, nil, true
	case "ext:mcp-preset-install":
		if m.screen != "extensions-mcp-preset-confirm" || svc == nil || m.ext.busyText != "" {
			return m, nil, true
		}
		if !scope.Equal(m.ext.mcpPresetScope) {
			m.ext.notice = "Profile changed. Reopen Add to choose the target Profile."
			m.ext.noticeWarn = true
			return m, nil, true
		}
		preset := mcpPresetChoices[m.ext.mcpPresetCursor].id
		req := mcpAddRequest{Name: string(preset), Preset: preset, AttachChrome: m.ext.mcpAttachChrome}
		m.ext.notice = ""
		m.ext.busyText = "Adding " + req.Name + "..."
		return m, func() tea.Msg {
			err := svc.AddMCPV2(context.Background(), scope, req)
			return appExtMCPActionDone{generation: gen, scopeKey: scopeKey, action: "preset", target: req.Name, err: err}
		}, true
	}
	return m, nil, false
}

func (m harborModel) extensionsMCPVerifyPage() uiPage {
	body := "In a Codex conversation using this Profile, ask Chrome DevTools to open example.com and report the title. When Codex returns Example Domain, you can mark this check verified."
	if m.ext.mcpVerifyTarget != nil && mcpPresetForItem(*m.ext.mcpVerifyTarget) == mcpPresetComputer {
		body = "In a Codex conversation using this Profile, ask Computer Use to open Calculator, enter 1 + 2, and read the result. Approve Calculator when prompted. When Codex reads 3, you can mark this check verified."
	}
	body = m.extScopeEnvLabel(m.ext.scope, false) + "\n\n" + body +
		"\n\nUse /mcp to check tool availability. If the tool is missing, restart the same Harbor session to reload its Profile configuration."
	return secondaryDocument(m.width, m.height, "Verify MCP in Codex", body, m.extensionsActions(), "", m.scroll)
}
