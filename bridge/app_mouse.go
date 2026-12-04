package main

import (
	"strings"

	tea "charm.land/bubbletea/v2"
)

func (m *harborModel) updateRowHover(previousScreen string, msg tea.Msg) {
	m.rowHover = ""
	if m.screen != previousScreen || m.settings != nil {
		m.mousePosition = nil
		return
	}
	m.recordMousePosition(msg)
	if m.mousePosition != nil {
		m.rowHover = m.cachedHitTarget(m.mousePosition.X, m.mousePosition.Y)
	}
}

func (m *harborModel) recordMousePosition(msg tea.Msg) {
	if burst, ok := msg.(wheelBurstMsg); ok && burst.pointer != nil {
		m.mousePosition = burst.pointer
	} else if mouse, _, wheel := wheelDelta(msg); wheel {
		position := mouse.Mouse()
		m.mousePosition = &position
	} else if mouse, ok := msg.(tea.MouseMotionMsg); ok {
		position := mouse.Mouse()
		m.mousePosition = &position
	}
}

func (m *harborModel) finishSessionsWheel(previous harborModel, msg tea.Msg) {
	m.recordMousePosition(msg)
	pos := m.mousePosition
	target := uiPage{}
	target.Hits, _ = m.hitCache.lookup(m.screen, m.width, m.height)
	m.rowHover = target.target(pos.X, pos.Y)
	m.uiHover = strings.TrimPrefix(m.rowHover, "nav:")
	listMoved := m.mouseListStart != previous.mouseListStart || m.mouseListScreen != previous.mouseListScreen
	previewMoved := m.preview.offset != previous.preview.offset
	if !listMoved && !previewMoved {
		if m.rowHover == previous.rowHover && m.uiHover == previous.uiHover {
			m.hitCache.armNoopMotionView()
		} else {
			m.hitCache.armMotionPreview()
		}
		return
	}
	if previewMoved {
		m.invalidateHitCache()
	} else {
		m.hitCache.invalidateHitsKeepPreview()
	}
	// Paint the list using its new row rectangles and publish that same page
	// before handling another event, including a click bundled after the wheel.
	page := m.renderedPage()
	m.rowHover = page.target(pos.X, pos.Y)
	m.uiHover = strings.TrimPrefix(m.rowHover, "nav:")
	m.hitCache.storeView(m.screen, m.width, m.height, m.rowHover, m.uiHover, page.view())
	m.hitCache.armNoopMotionView()
}

// Geometry comes exclusively from the final rendered page.
func (m harborModel) mouseRegions() []uiRect {
	if m.settings != nil && !m.servicePending {
		return nil
	}
	return m.renderedPage().Hits
}
func (m *harborModel) pinList(start int) {
	m.mouseListStart = start
	m.mouseListScreen = m.screen
}

func (m harborModel) listStart(cursor, count int) int {
	if m.mouseListScreen == m.screen && cursor >= m.mouseListStart && cursor < m.mouseListStart+count {
		return m.mouseListStart
	}
	return max(0, cursor-count+1)
}
