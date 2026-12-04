package main

import "sync"

// uiHitCache caches the most recently rendered hit rectangles, rendered view,
// and Sessions preview and content notice for the active screen and viewport so
// high-frequency MouseActionMotion events avoid redundant full-page layout and
// ANSI terminal preview truncation.
type uiHitCache struct {
	mu              sync.Mutex
	valid           bool
	screen          string
	width           int
	height          int
	hits            []uiRect
	view            string
	viewRowHover    string
	viewUIHover     string
	viewMotionArmed bool

	previewArmed  bool
	previewKey    sessionsPreviewKey
	previewRight  []string
	previewRightW int
	previewBodyH  int

	contentNoticeKey sessionsContentNoticeKey
	contentNotice    string
}

type sessionsPreviewKey struct {
	id, query string
	snapshot  *sessionContentSnapshot
	kind      sessionSearchMatchKind
}

type sessionsContentNoticeKey struct {
	id, query         string
	snapshot          *sessionContentSnapshot
	width             int
	colorOff, asciiUI bool
}

func newUIHitCache() *uiHitCache {
	return &uiHitCache{}
}

func (c *uiHitCache) store(screen string, width, height int, hits []uiRect) {
	if c == nil {
		return
	}
	copied := make([]uiRect, len(hits))
	copy(copied, hits)
	c.mu.Lock()
	c.valid = true
	c.screen = screen
	c.width = width
	c.height = height
	c.hits = copied
	c.mu.Unlock()
}

func (c *uiHitCache) storeView(screen string, width, height int, rowHover, uiHover, view string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.screen = screen
	c.width = width
	c.height = height
	c.view = view
	c.viewRowHover = rowHover
	c.viewUIHover = uiHover
	c.viewMotionArmed = false
	c.mu.Unlock()
}

func (c *uiHitCache) armNoopMotionView() {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.valid && c.view != "" {
		c.viewMotionArmed = true
	}
	c.mu.Unlock()
}

func (c *uiHitCache) armMotionPreview() {
	if c == nil {
		return
	}
	c.mu.Lock()
	if len(c.previewRight) > 0 {
		c.previewArmed = true
	}
	c.mu.Unlock()
}

func (c *uiHitCache) consumeMotionView(screen string, width, height int, rowHover, uiHover string) (string, bool) {
	if c == nil {
		return "", false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.viewMotionArmed {
		return "", false
	}
	c.viewMotionArmed = false
	if !c.valid || c.view == "" || c.screen != screen || c.width != width || c.height != height || c.viewRowHover != rowHover || c.viewUIHover != uiHover {
		return "", false
	}
	return c.view, true
}

func (c *uiHitCache) storeSessionsPreview(key sessionsPreviewKey, rightW, bodyH int, lines []string) {
	if c == nil {
		return
	}
	copied := make([]string, len(lines))
	copy(copied, lines)
	c.mu.Lock()
	c.previewKey = key
	c.previewRightW = rightW
	c.previewBodyH = bodyH
	c.previewRight = copied
	c.previewArmed = false
	c.mu.Unlock()
}

func (c *uiHitCache) consumeSessionsPreview(key sessionsPreviewKey, rightW, bodyH int) ([]string, bool) {
	if c == nil {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.previewArmed {
		return nil, false
	}
	c.previewArmed = false
	if c.previewKey != key || c.previewRightW != rightW || c.previewBodyH != bodyH {
		return nil, false
	}
	return c.previewRight, true
}

func (c *uiHitCache) lookupSessionsContentNotice(key sessionsContentNoticeKey) (string, bool) {
	if c == nil {
		return "", false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.contentNotice, c.contentNoticeKey == key
}

func (c *uiHitCache) storeSessionsContentNotice(key sessionsContentNoticeKey, line string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.contentNoticeKey, c.contentNotice = key, line
	c.mu.Unlock()
}

func (c *uiHitCache) invalidateHitsKeepPreview() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.valid = false
	c.hits = nil
	c.view = ""
	c.viewMotionArmed = false
	if len(c.previewRight) > 0 {
		c.previewArmed = true
	}
	c.mu.Unlock()
}

func (c *uiHitCache) invalidate() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.valid = false
	c.hits = nil
	c.view = ""
	c.viewMotionArmed = false
	c.previewArmed = false
	c.previewKey = sessionsPreviewKey{}
	c.previewRight = nil
	c.contentNoticeKey = sessionsContentNoticeKey{}
	c.contentNotice = ""
	c.mu.Unlock()
}

func (c *uiHitCache) lookup(screen string, width, height int) ([]uiRect, bool) {
	if c == nil {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.valid || c.screen != screen || c.width != width || c.height != height {
		return nil, false
	}
	return c.hits, true
}

func (m harborModel) invalidateHitCache() {
	if m.hitCache != nil {
		m.hitCache.invalidate()
	}
}

func (m harborModel) cachedMouseRegions() []uiRect {
	if m.settings != nil && !m.servicePending {
		return nil
	}
	if hits, ok := m.hitCache.lookup(m.screen, m.width, m.height); ok {
		return hits
	}
	return m.renderedPage().Hits
}

func (m harborModel) cachedHitTarget(x, y int) string {
	for _, hit := range m.cachedMouseRegions() {
		if hit.contains(x, y) {
			return hit.ID
		}
	}
	return ""
}
