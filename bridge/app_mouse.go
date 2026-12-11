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

func (m *harborModel) updateMouseFrame(msg tea.Msg, moved, documentMoved bool) {
	m.recordMousePosition(msg)
	pos := m.mousePosition
	if moved {
		// Resolve fixed controls at their existing coordinates before painting.
		old, _ := m.hitCache.lookupPage(m.screen, m.width, m.height)
		m.rowHover = old.target(pos.X, pos.Y)
		if documentMoved {
			m.rowHover = old.targetAfterScroll(pos.X, pos.Y, m.scroll)
		}
		m.uiHover = mouseUIHover(m.rowHover)
		paintedHover := m.rowHover
		page := m.renderedPageUncached()
		m.rowHover = page.target(pos.X, pos.Y)
		m.uiHover = mouseUIHover(m.rowHover)
		frame := uiFrame{}
		if paintedHover == m.rowHover ||
			old.pointerHover.contains(pos.X, pos.Y) && page.pointerHover.contains(pos.X, pos.Y) {
			frame = uiFrame{view: page.view(), rowHover: m.rowHover, uiHover: m.uiHover, ready: true}
		}
		m.hitCache.publish(m.screen, m.width, m.height, page.uiPageState, frame)
		return
	}
	target := m.mousePageState().target(pos.X, pos.Y)
	hover := mouseUIHover(target)
	if m.rowHover == target && m.uiHover == hover {
		m.hitCache.reuseView()
	}
	m.rowHover, m.uiHover = target, hover
}

func mouseUIHover(target string) string {
	if strings.HasPrefix(target, "home:") {
		return target
	}

	if target == winBackID || target == winCloseID {
		return ""
	}
	return strings.TrimPrefix(target, "nav:")
}

func (m harborModel) wheelChanged(previous harborModel) bool {
	if m.scroll != previous.scroll {
		return true
	}
	switch m.screen {
	case "sessions":
		return m.mouseListStart != previous.mouseListStart || m.mouseListScreen != previous.mouseListScreen || m.preview.offset != previous.preview.offset
	case "extensions":
		return m.ext.listScroll != previous.ext.listScroll || m.ext.detailScroll != previous.ext.detailScroll
	case "extensions-discover":
		return m.ext.discoverScroll != previous.ext.discoverScroll
	case "extensions-plugin-discover":
		return m.ext.pluginCatalogScroll != previous.ext.pluginCatalogScroll
	case "extensions-project":
		return m.ext.projectCursor != previous.ext.projectCursor || m.ext.projectVP.scroll != previous.ext.projectVP.scroll
	case "extensions-marketplaces":
		return m.ext.marketplacesVP.scroll != previous.ext.marketplacesVP.scroll
	case "extensions-hook-template":
		return m.ext.hookTemplateVP.scroll != previous.ext.hookTemplateVP.scroll
	case "extensions-mcp-copy":
		return m.ext.mcpCopyTargetVP.scroll != previous.ext.mcpCopyTargetVP.scroll
	case "extensions-plugin-sync":
		return m.ext.pluginSyncSourceVP.scroll != previous.ext.pluginSyncSourceVP.scroll
	case "cli-clients":
		return m.cli.cursor != previous.cli.cursor || m.cli.previewScroll != previous.cli.previewScroll
	case "cli-updating":
		return m.cli.updatingScroll != previous.cli.updatingScroll
	case "cli-detail":
		return m.cli.detailScroll != previous.cli.detailScroll
	case "cli-confirm-update":
		return m.cli.confirmScroll != previous.cli.confirmScroll
	case "remote-list":
		return m.remote.cursor != previous.remote.cursor
	case "remote-add-target":
		return m.remote.wizard.hostCursor != previous.remote.wizard.hostCursor
	case "remote-add-check":
		return m.remote.wizard.checkCursor != previous.remote.wizard.checkCursor
	case "profile-list":
		return m.profileCursor != previous.profileCursor || m.uiFocus != previous.uiFocus
	case "profile-default":
		return m.profileDefaultCursor != previous.profileDefaultCursor || m.uiFocus != previous.uiFocus
	case "cli-set-path", "sessions-more", "confirm", "confirm-evidence", "help", "detail", "remote-detail", "remote-add-progress", "error", "delete-history", "rename", "filter", "busy":
		return false
	}
	return !strings.HasPrefix(m.screen, "extensions-") && !strings.HasPrefix(m.screen, "accounts") && !strings.HasPrefix(m.screen, "magpie")
}

func (m harborModel) viewportHovered(hit uiRect) bool {
	if pos := m.mousePosition; pos != nil {
		return hit.contains(pos.X, pos.Y)
	}
	return m.rowHover == hit.ID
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
