package main

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
)

const claudeOptionsScreen = "claude-launch-options"
const claudeOptionsSaved = "Claude launch options saved for the next launch."

type claudeLaunchEditor struct {
	returnScreen   string
	session        *sessionView
	initial, value claudeOptions
	field          int
}

func (m *harborModel) openClaudeOptions(s *sessionView, origin string) {
	o := claudeOptionsValue(m.draft.ClaudeOptions)
	if s != nil {
		if !canEditClaudeOptions(*s) {
			return
		}
		o = claudeOptionsValue(s.ClaudeOptions)
	}
	m.claudeLaunch = claudeLaunchEditor{returnScreen: origin, session: s, initial: o, value: o}
	m.screen, m.uiFocus, m.notice, m.scroll = claudeOptionsScreen, "", "", 0
	m.input.Blur()
}

func (m *harborModel) closeClaudeOptions() {
	m.screen, m.uiFocus, m.notice, m.scroll = m.claudeLaunch.returnScreen, "", "", 0
	m.claudeLaunch = claudeLaunchEditor{}
}

func claudeOptionData(o claudeOptions, field int) (label, value string, choices []string) {
	if field == 0 {
		return "Effort", o.Effort, claudeEfforts
	}
	return "Permission mode", o.PermissionMode, claudeModes
}

func claudeOptionLabel(s string) string {
	if s == "" {
		return "Inherited"
	}
	return s
}

func (ed *claudeLaunchEditor) setChoice(index int) {
	_, _, choices := claudeOptionData(ed.value, ed.field)
	if index < 0 || index >= len(choices) {
		return
	}
	if ed.field == 0 {
		ed.value.Effort = choices[index]
	} else {
		ed.value.PermissionMode = choices[index]
	}
}

func (ed *claudeLaunchEditor) step(delta int) {
	_, current, choices := claudeOptionData(ed.value, ed.field)
	index := slices.Index(choices, current)
	ed.setChoice((index + len(choices) + delta) % len(choices))
}

func (m harborModel) claudeOptionsPage() (uiPage, bool) {
	if m.screen != claudeOptionsScreen {
		return uiPage{}, false
	}
	ed := m.claudeLaunch
	page := newUIPage(m.width, m.height)
	page.title("Claude Code · Launch options")
	page.PinnedTop = 1
	scope := "New session"
	if ed.session != nil {
		scope = cleanUI(ed.session.Name)
	}
	page.groupBand("This session", scope)
	focused := len(page.Lines)
	for i := 0; i < 2; i++ {
		label, v, choices := claudeOptionData(ed.value, i)
		_, initial, _ := claudeOptionData(ed.initial, i)
		segments := make([]string, len(choices))
		for j, choice := range choices {
			segments[j] = claudeOptionLabel(choice)
		}
		if i == ed.field {
			focused = len(page.Lines)
		}
		page.controlRow(uiControlRow{ID: fmt.Sprintf("cl-opt:%d", i), Label: label, Value: claudeOptionLabel(v), Segments: segments, SegmentIdx: slices.Index(choices, v), Cursor: i == ed.field, ActivePane: true, Modified: v != initial, Stepper: true})
	}
	page.line("")
	desc := "Choose how much reasoning to request. The selected model decides which effort levels it supports."
	if ed.field == 1 {
		desc = "Manual keeps permission prompts. Plan starts in read-only planning mode."
	}
	uiWrapRoleLines(&page, desc, "text")
	uiWrapRoleLines(&page, "Inherited leaves this setting to Claude. Changes apply at launch, not to other sessions.", "muted")
	if m.notice != "" {
		uiWrapRoleLines(&page, m.notice, "warn")
	}
	page.shortcuts([]uiAction{{ID: "cl-save", Label: "Apply", Key: "ctrl+s", Primary: true}, {ID: "cl-reset", Label: "Reset", Key: "ctrl+r"}, {ID: "cl-cancel", Label: "Cancel", Key: "esc"}}, "↑↓ field · ←→ change")
	capacity := max(1, page.Height-len(page.shortcutBar().Lines))
	return page.finish(max(0, focused-capacity+1)), true
}

func (m harborModel) claudeOptionsInput(msg tea.Msg) (tea.Model, tea.Cmd, bool) {
	if m.screen != claudeOptionsScreen {
		return m, nil, false
	}
	key := ""
	switch e := msg.(type) {
	case tea.KeyPressMsg:
		key = e.String()
	case tea.MouseClickMsg:
		if e.Button != tea.MouseLeft {
			return m, nil, true
		}
		target := m.cachedHitTarget(e.X, e.Y)
		if strings.HasPrefix(target, "cl-opt:") {
			p := strings.Split(target, ":")
			f, err := strconv.Atoi(p[1])
			if err != nil || f < 0 || f > 1 {
				return m, nil, true
			}
			m.claudeLaunch.field = f
			if len(p) == 3 {
				switch p[2] {
				case "prev":
					m.claudeLaunch.step(-1)
				case "next":
					m.claudeLaunch.step(1)
				}
			} else if len(p) == 4 && p[2] == "seg" {
				if idx, err := strconv.Atoi(p[3]); err == nil {
					m.claudeLaunch.setChoice(idx)
				}
			}
			return m, nil, true
		}
		key = map[string]string{"cl-save": "ctrl+s", "cl-reset": "ctrl+r", "cl-cancel": "esc"}[target]
	default:
		return m, nil, false
	}
	switch key {
	case "up", "down", "j", "k", "tab", "shift+tab":
		m.claudeLaunch.field = 1 - m.claudeLaunch.field
	case "h", "left":
		m.claudeLaunch.step(-1)
	case "l", "right", "enter":
		m.claudeLaunch.step(1)
	case "ctrl+r":
		m.claudeLaunch.value = claudeOptions{}
	case "esc":
		m.closeClaudeOptions()
	case "ctrl+s":
		ed := m.claudeLaunch
		if ed.session == nil {
			m.draft.ClaudeOptions = ed.value.saved()
			m.closeClaudeOptions()
			return m, nil, true
		}
		if ed.initial == ed.value {
			m.closeClaudeOptions()
			return m, nil, true
		}
		svc, ok := m.service.(claudeLaunchOptionsService)
		if !ok {
			m.notice = "Claude launch options are unavailable."
			return m, nil, true
		}
		return m.serviceTask(func() error { return svc.SaveSessionClaudeOptions(*ed.session, ed.value) }, func(n *harborModel, err error) tea.Cmd {
			if err != nil {
				n.screen, n.notice = claudeOptionsScreen, err.Error()
				return nil
			}
			n.closeClaudeOptions()
			n.notice = claudeOptionsSaved
			return n.load()
		})
	case "ctrl+c", "ctrl+g":
		n, c := m.update(uiKey(key))
		return n, c, true
	}
	return m, nil, true
}

type claudeLaunchOptionsService interface {
	SaveSessionClaudeOptions(sessionView, claudeOptions) error
}

func canEditClaudeOptions(v sessionView) bool {
	return !v.External && !v.Archived && !v.Running && v.CLI == claudeClient && v.Profile != nil && v.Profile.Client == claudeClient &&
		(v.Runtime.Presence == "not_started" || v.Runtime.Presence == "confirmed_exit" || v.Runtime.Presence == "historical_exit")
}
func (workspaceAppService) SaveSessionClaudeOptions(s sessionView, o claudeOptions) error {
	if !canEditClaudeOptions(s) {
		return errors.New("only confirmed stopped, Profile-bound Claude sessions can change launch options")
	}
	return submitSessionOptions(s, sessionOptionsEdit{ClaudeOptions: &o})
}
func (h harborService) SaveSessionClaudeOptions(s sessionView, o claudeOptions) error {
	if !canEditClaudeOptions(s) {
		return errors.New("only confirmed stopped, Profile-bound Claude sessions can change launch options")
	}
	return h.saveSessionOptionsDirect(s.session, sessionOptionsEdit{ClaudeOptions: &o})
}
