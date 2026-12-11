package main

import (
	"slices"
	"sync"
)

type uiPageState struct {
	Hits                 []uiRect
	footer               []uiFooterHit
	ListStart, MaxScroll int
	wheel                uiWheelLayout
	document             uiDocumentHits
	pointerHover         uiRect // viewport rows painted from the pointer in page coordinates
}

type uiDocumentHits struct {
	hits     []uiRect
	top, end int
}

func (p uiPageState) targetAfterScroll(x, y, scroll int) string {
	d := p.document
	if y >= d.top && y < d.end {
		for _, hit := range d.hits {
			if hit.Y >= d.top && hit.Y-scroll >= d.top && hit.Y-scroll+hit.H <= d.end && hit.contains(x, y+scroll) {
				return hit.ID
			}
		}
		if target := p.target(x, y); target == winBackID || target == winCloseID {
			return target
		}
		return ""
	}
	return p.target(x, y)
}

type uiWheelLayout struct {
	// Sessions limits wheel input to the body and excludes the divider.
	body                uiRect
	leftEnd, rightX     int
	listStep, detailMax int
}

func (w uiWheelLayout) region(x, y int) mouseWheelRegion {
	if w.body.W != 0 && (!w.body.contains(x, y) || w.rightX != 0 && x >= w.leftEnd && x < w.rightX) {
		return wheelOutside
	}
	if w.rightX != 0 && x >= w.rightX {
		return wheelDetail
	}
	return wheelList
}

type uiFrame struct {
	view, rowHover, uiHover string
	ready                   bool
}

type uiHitCache struct {
	mu            sync.Mutex
	valid         bool
	screen        string
	width, height int
	page          uiPageState
	frame         uiFrame
	builds        uint64

	previewKey                  sessionsPreviewKey
	previewSource, previewRight []string

	contentNoticeKey sessionsContentNoticeKey
	contentNotice    string
}

type sessionsPreviewKey struct {
	header, divider, reason string
	width, height, offset   int
	colorOff, asciiUI       bool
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

func (c *uiHitCache) publish(screen string, width, height int, page uiPageState, frame uiFrame) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.valid = true
	c.screen, c.width, c.height = screen, width, height
	c.page, c.frame = page, frame
	c.builds++
}

func (c *uiHitCache) reuseView() {
	c.mu.Lock()
	c.frame.ready = c.valid && c.frame.view != ""
	c.mu.Unlock()
}

func (c *uiHitCache) discardReadyView() {
	c.mu.Lock()
	c.frame.ready = false
	c.mu.Unlock()
}

func (c *uiHitCache) takeView(screen string, width, height int, rowHover, uiHover string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.frame.ready {
		return "", false
	}
	c.frame.ready = false
	if !c.matches(screen, width, height) || c.frame.rowHover != rowHover || c.frame.uiHover != uiHover {
		return "", false
	}
	return c.frame.view, true
}

func (c *uiHitCache) storeSessionsPreview(key sessionsPreviewKey, source, lines []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.previewKey, c.previewSource, c.previewRight = key, slices.Clone(source), lines
}

func (c *uiHitCache) lookupSessionsPreview(key sessionsPreviewKey, source []string) ([]string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.previewRight, c.previewKey == key && slices.Equal(c.previewSource, source)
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

func (c *uiHitCache) invalidate() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.valid = false
	c.page = uiPageState{}
	c.frame = uiFrame{}
	c.contentNoticeKey, c.contentNotice = sessionsContentNoticeKey{}, ""
}

func (c *uiHitCache) matches(screen string, width, height int) bool {
	return c.valid && c.screen == screen && c.width == width && c.height == height
}

func (c *uiHitCache) lookupPage(screen string, width, height int) (uiPageState, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.matches(screen, width, height) {
		return uiPageState{}, false
	}
	return c.page, true
}

func (c *uiHitCache) lookup(screen string, width, height int) ([]uiRect, bool) {
	page, ok := c.lookupPage(screen, width, height)
	return page.Hits, ok
}

func (m harborModel) invalidateHitCache() {
	m.hitCache.invalidate()
}

func (m harborModel) mousePageState() uiPageState {
	if page, ok := m.hitCache.lookupPage(m.screen, m.width, m.height); ok {
		return page
	}
	return m.renderedPage().uiPageState
}

func (m harborModel) cachedMouseRegions() []uiRect {
	if m.settings != nil && !m.servicePending {
		return nil
	}
	return m.mousePageState().Hits
}

func (m harborModel) cachedHitTarget(x, y int) string {
	for _, hit := range m.cachedMouseRegions() {
		if hit.contains(x, y) {
			return hit.ID
		}
	}
	return ""
}
