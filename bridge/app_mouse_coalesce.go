package main

import (
	"os"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/term"
)

const mouseFrameInterval = 16 * time.Millisecond

// Wheel routing uses mouse. Hover uses the latest pointer, which may have moved
// into a different pane since this wheel batch started.
type wheelBurstMsg struct {
	mouse   tea.MouseWheelMsg
	steps   int
	pointer *tea.Mouse
}

type mouseBeforeMsg struct {
	wheel wheelBurstMsg
	next  tea.Msg
}

// Facet Finder preserves the most recent held position before a release;
// other screens keep their existing hover coalescing behavior.
type facetFinderBeforeRelease struct {
	motion  tea.MouseMotionMsg
	release tea.MouseReleaseMsg
}
type mouseFrameWake uint64

type mousePage struct {
	screen        string
	width, height int
	settings      bool
	archived      bool
	busy          bool
}

func mousePageOf(model tea.Model) mousePage {
	switch m := model.(type) {
	case harborModel:
		return mousePage{m.screen, m.width, m.height, m.settings != nil, m.archivedView, m.servicePending || m.suspended}
	case settingsModel:
		return mousePage{width: m.width, height: m.height, settings: true}
	}
	return mousePage{}
}

type mouseCoalescer struct {
	mu     sync.Mutex
	now    func() time.Time
	wakes  chan mouseFrameWake
	closed bool

	page      mousePage
	lastFrame time.Time
	timer     *time.Timer
	epoch     mouseFrameWake
	queued    mouseFrameWake

	pointer *tea.Mouse
	wheel   wheelBurstMsg
	region  mouseWheelRegion
}

func newMouseCoalescer() *mouseCoalescer {
	return &mouseCoalescer{now: time.Now, wakes: make(chan mouseFrameWake, 1)}
}

func (c *mouseCoalescer) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	c.resetFrame()
}

func (c *mouseCoalescer) resetFrame() {
	c.epoch++
	if c.timer != nil {
		c.timer.Stop()
		c.timer = nil
	}
	c.pointer = nil
	c.wheel = wheelBurstMsg{}
}

func (c *mouseCoalescer) Filter(model tea.Model, msg tea.Msg) tea.Msg {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return msg
	}
	if page := mousePageOf(model); page != c.page {
		c.page = page
		c.resetFrame()
		c.lastFrame = time.Time{}
	}

	switch v := msg.(type) {
	case mouseFrameWake:
		if v != c.queued {
			return nil
		}
		c.queued = 0
		if v != c.epoch {
			c.armFrame()
			return nil
		}
		return c.takeFrame()
	case tea.KeyMsg:
		return c.before(msg)
	case tea.BlurMsg:
		if c.page.screen == "facet-desk" || c.page.screen == "sessions" {
			c.resetFrame()
			c.lastFrame = time.Time{}
		}
		return msg
	case tea.WindowSizeMsg, tea.ResumeMsg, tea.SuspendMsg, tea.QuitMsg, tea.InterruptMsg:
		c.resetFrame()
		c.lastFrame = time.Time{}
		return msg
	case tea.MouseMsg:
		event := toUIMouseEvent(v)
		if event.Kind == uiMouseMotion {
			mouse := event.Mouse
			c.pointer = &mouse
		} else if event.Kind == uiMouseWheel {
			wheel, ok := v.(tea.MouseWheelMsg)
			if !ok {
				return c.before(msg)
			}
			step := wheelDirection(event.Mouse)
			if step == 0 {
				return c.before(msg)
			}
			region, batch := mouseWheelTarget(model, v)
			if !batch {
				return c.before(msg)
			}
			pointer := event.Mouse
			c.pointer = &pointer
			if c.wheel.steps != 0 && (region != c.region || (c.wheel.steps > 0) != (step > 0)) {
				old := c.takeFrame()
				c.pointer, c.wheel, c.region = &pointer, wheelBurstMsg{mouse: wheel, steps: step}, region
				c.armFrame()
				return old
			}
			c.wheel.mouse = wheel
			c.wheel.steps += step
			c.region = region
		} else {
			return c.before(msg)
		}
		if c.lastFrame.IsZero() || c.now().Sub(c.lastFrame) >= mouseFrameInterval {
			return c.takeFrame()
		}
		c.armFrame()
		return nil
	default:
		return msg
	}
}

func (c *mouseCoalescer) before(next tea.Msg) tea.Msg {
	wheel := c.wheel
	wheel.pointer = c.pointer
	if release, ok := next.(tea.MouseReleaseMsg); ok && release.Button == tea.MouseLeft && (c.page.screen == "facet-desk" || c.page.screen == "sessions") && c.pointer != nil && c.pointer.Button == tea.MouseLeft {
		next = facetFinderBeforeRelease{tea.MouseMotionMsg(*c.pointer), release}
	}
	c.resetFrame()
	c.lastFrame = time.Time{}
	if wheel.steps != 0 {
		return mouseBeforeMsg{wheel: wheel, next: next}
	}
	return next
}

func (c *mouseCoalescer) takeFrame() tea.Msg {
	wheel, pointer := c.wheel, c.pointer
	c.resetFrame()
	c.lastFrame = c.now()
	if wheel.steps != 0 {
		wheel.pointer = pointer
		return wheel
	}
	if pointer != nil {
		return tea.MouseMotionMsg(*pointer)
	}
	return nil
}

func (c *mouseCoalescer) armFrame() {
	if c.pointer == nil || c.timer != nil || c.queued != 0 {
		return
	}
	c.epoch++
	epoch := c.epoch
	delay := max(0, mouseFrameInterval-c.now().Sub(c.lastFrame))
	c.timer = time.AfterFunc(delay, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.closed || epoch != c.epoch {
			return
		}
		c.timer = nil
		// queued covers both the mailbox and the relay waiting for Tea.
		select {
		case c.wakes <- epoch:
			c.queued = epoch
		default:
		}
	})
}

type mouseWheelRegion uint8

const (
	wheelOutside mouseWheelRegion = iota
	wheelList
	wheelDetail
)

func mouseWheelTarget(model tea.Model, mouse tea.MouseMsg) (mouseWheelRegion, bool) {
	position := mouse.Mouse()
	switch m := model.(type) {
	case settingsModel:
		return wheelList, true
	case harborModel:
		switch {
		case m.servicePending || m.suspended:
		case m.settings != nil:
			return wheelList, true
		case m.screen == "sessions", m.screen == "extensions", m.screen == "cli-clients":
			page, ok := m.hitCache.lookupPage(m.screen, m.width, m.height)
			if !ok {
				// No split geometry has been published yet. Apply this packet on its own.
				return wheelOutside, false
			}
			return page.wheel.region(position.X, position.Y), true
		case strings.HasPrefix(m.screen, "extensions-"), strings.HasPrefix(m.screen, "cli-"), m.screen == "sessions-more":
			return wheelList, true
		}
	}
	// These pages consume individual wheel events through their mouse handlers.
	return wheelOutside, false
}

func wheelDirection(mouse tea.Mouse) int {
	switch mouse.Button {
	case tea.MouseWheelDown:
		return 1
	case tea.MouseWheelUp:
		return -1
	}
	return 0
}

func wheelDelta(msg tea.Msg) (tea.MouseMsg, int, bool) {
	switch v := msg.(type) {
	case wheelBurstMsg:
		return v.mouse, v.steps, v.steps != 0
	case tea.MouseWheelMsg:
		step := wheelDirection(v.Mouse())
		return v, step, step != 0
	}
	return nil, 0, false
}

func newCoalescedTeaProgram(model tea.Model) (*tea.Program, func()) {
	c := newMouseCoalescer()
	input := os.Stdin
	var tty *os.File
	if !term.IsTerminal(input.Fd()) {
		// Match Bubble Tea's default when the popup has redirected stdin.
		tty, _ = os.Open("/dev/tty")
		if tty != nil {
			input = tty
		}
	}
	var framed *terminalMouseInput
	filter := func(model tea.Model, msg tea.Msg) tea.Msg {
		if framed != nil {
			switch msg.(type) {
			case tea.SuspendMsg:
				framed.pause(true)
			case tea.ResumeMsg:
				framed.pause(false)
			}
		}
		return c.Filter(model, msg)
	}
	allOpts := []tea.ProgramOption{tea.WithFilter(filter)}
	if term.IsTerminal(input.Fd()) {
		framed = newTerminalMouseInput(input)
		allOpts = append(allOpts, tea.WithInput(framed))
	}
	p := tea.NewProgram(model, allOpts...)
	done := make(chan struct{})
	go func() {
		for {
			select {
			case wake := <-c.wakes:
				p.Send(wake)
			case <-done:
				return
			}
		}
	}()
	return p, func() {
		c.Close()
		close(done)
		if framed != nil {
			// Finish an in-flight read before the next popup reuses the TTY.
			framed.stop()
		}
		if tty != nil {
			_ = tty.Close()
		}
	}
}
