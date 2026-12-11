package main

import (
	"context"
	"time"

	tea "charm.land/bubbletea/v2"
)

const uiShortcutPulseDuration = 125 * time.Millisecond

// A footer hit pairs the actual rendered hit rectangle with its real key. The
// display label is not a key binding, and clipped/inactive hints aren't hits.
type uiFooterHit struct {
	uiRect
	key string
}

func (p uiPageState) footerActivation(msg tea.Msg) string {
	switch v := msg.(type) {
	case tea.KeyPressMsg:
		key := v.String()
		if key == " " {
			key = "space"
		}
		for _, box := range p.footer {
			if box.key == key {
				return box.ID
			}
		}
	case tea.MouseClickMsg:
		if v.Button == tea.MouseLeft {
			for _, box := range p.footer {
				if box.contains(v.X, v.Y) {
					return box.ID
				}
			}
		}
	}
	return ""
}

type uiFooterSurface struct {
	kind            string
	width, height   int
	pane            int
	archived, batch bool
}

type uiFooterPulse struct {
	id         string
	generation uint64
	surface    uiFooterSurface
	cancel     context.CancelFunc
}

type uiFooterPulseEnded uint64

func (m harborModel) footerSurface() uiFooterSurface {
	if !m.onSessionsHome() || m.servicePending || m.suspended || m.searchFocus != "" || m.home.tagBar != nil || m.home.settings != nil || m.facets.dialog.mode != "" || m.homeOrgModal() || m.home.peek != "" || m.facetFinderActive() {
		if m.onSessionsHome() && !m.servicePending && !m.suspended && m.home.settings == nil && m.home.peek == "" &&
			m.facets.dialog.mode == "journal" && m.facets.editor == "" && m.facets.review == nil && !m.facets.busy && !m.facets.receiptOpen {
			return uiFooterSurface{kind: "journal", width: m.width, height: m.height}
		}
		return uiFooterSurface{}
	}
	return uiFooterSurface{"sessions", m.width, m.height, m.facets.pane, m.archivedView, m.facets.batch.enabled}
}

func (m harborModel) pressedFooterAction() string {
	if m.footerPulse.surface == m.footerSurface() {
		return m.footerPulse.id
	}
	return ""
}

func (m *harborModel) clearFooterPulse() {
	if m.footerPulse.cancel != nil {
		m.footerPulse.cancel()
	}
	m.footerPulse = uiFooterPulse{generation: m.footerPulse.generation + 1}
}

func (m *harborModel) syncFooterPulse(source uiFooterSurface, action string) tea.Cmd {
	next := m.footerSurface()
	if next != source || next.kind == "" {
		if m.footerPulse.id != "" {
			m.clearFooterPulse()
		}
		return nil
	}
	if action == "" {
		return nil
	}
	m.clearFooterPulse()
	ctx, cancel := context.WithCancel(m.refreshContext)
	m.footerPulse.id, m.footerPulse.surface, m.footerPulse.cancel = action, next, cancel
	// Only this visual expiry is asynchronous; input was already dispatched.
	return waitView(ctx, uiShortcutPulseDuration, uiFooterPulseEnded(m.footerPulse.generation))
}
