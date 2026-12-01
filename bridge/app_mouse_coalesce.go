package main

import (
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

const (
	defaultMouseMotionInterval = 25 * time.Millisecond // ~40 FPS cap for mouse hover bursts
	defaultMouseWheelInterval  = 20 * time.Millisecond // ~50 FPS cap for trackpad wheel bursts
	maxCoalescedWheelSteps     = 8
)

// throttledMouseMsg wraps a trailing flushed MouseActionMotion event so the
// filter passes it straight through without re-throttling.
type throttledMouseMsg struct {
	mouse tea.MouseMsg
}

// wheelBurstMsg carries a coalesced mouse wheel event with accumulated signed
// steps (positive = down, negative = up) so fast trackpad flicks preserve full
// scroll distance while rendering at most once per wheel frame window.
type wheelBurstMsg struct {
	mouse tea.MouseMsg
	steps int
}

type mouseCoalescer struct {
	mu             sync.Mutex
	motionInterval time.Duration
	wheelInterval  time.Duration
	now            func() time.Time
	send           func(tea.Msg)
	closed         bool

	lastMotionEmit time.Time
	pendingMotion  *tea.MouseMsg
	motionTimer    *time.Timer

	lastWheelEmit time.Time
	pendingWheel  *tea.MouseMsg
	pendingSteps  int
	wheelTimer    *time.Timer
}

func newMouseCoalescer(send func(tea.Msg)) *mouseCoalescer {
	return &mouseCoalescer{
		motionInterval: defaultMouseMotionInterval,
		wheelInterval:  defaultMouseWheelInterval,
		now:            time.Now,
		send:           send,
	}
}

func (c *mouseCoalescer) Close() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.closed = true
	if c.motionTimer != nil {
		c.motionTimer.Stop()
		c.motionTimer = nil
	}
	if c.wheelTimer != nil {
		c.wheelTimer.Stop()
		c.wheelTimer = nil
	}
	c.pendingMotion = nil
	c.pendingWheel = nil
	c.pendingSteps = 0
	c.mu.Unlock()
}

func (c *mouseCoalescer) Filter(_ tea.Model, msg tea.Msg) tea.Msg {
	if c == nil {
		return msg
	}
	switch v := msg.(type) {
	case throttledMouseMsg:
		return v
	case wheelBurstMsg:
		return v
	case tea.MouseMsg:
		if v.Action == tea.MouseActionMotion {
			return c.filterMotion(v)
		}
		if v.Button == tea.MouseButtonWheelUp || v.Button == tea.MouseButtonWheelDown {
			return c.filterWheel(v)
		}
		// Click / release: cancel any stale pending hover flush and deliver immediately.
		c.cancelPendingMotion()
		return msg
	case tea.KeyMsg:
		c.cancelPendingMotion()
		return msg
	default:
		return msg
	}
}

func (c *mouseCoalescer) cancelPendingMotion() {
	c.mu.Lock()
	c.pendingMotion = nil
	if c.motionTimer != nil {
		c.motionTimer.Stop()
		c.motionTimer = nil
	}
	c.mu.Unlock()
}

func (c *mouseCoalescer) filterMotion(m tea.MouseMsg) tea.Msg {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return m
	}
	now := c.now()
	elapsed := now.Sub(c.lastMotionEmit)
	if c.lastMotionEmit.IsZero() || elapsed >= c.motionInterval {
		c.lastMotionEmit = now
		c.pendingMotion = nil
		if c.motionTimer != nil {
			c.motionTimer.Stop()
			c.motionTimer = nil
		}
		c.mu.Unlock()
		return m
	}
	copyMsg := m
	c.pendingMotion = &copyMsg
	if c.motionTimer == nil {
		wait := c.motionInterval - elapsed
		if wait < time.Millisecond {
			wait = time.Millisecond
		}
		c.motionTimer = time.AfterFunc(wait, c.flushMotion)
	}
	c.mu.Unlock()
	return nil
}

func (c *mouseCoalescer) flushMotion() {
	c.mu.Lock()
	c.motionTimer = nil
	if c.closed || c.pendingMotion == nil {
		c.pendingMotion = nil
		c.mu.Unlock()
		return
	}
	m := *c.pendingMotion
	c.pendingMotion = nil
	c.lastMotionEmit = c.now()
	send := c.send
	c.mu.Unlock()
	if send != nil {
		send(throttledMouseMsg{mouse: m})
	}
}

func (c *mouseCoalescer) filterWheel(m tea.MouseMsg) tea.Msg {
	step := 1
	if m.Button == tea.MouseButtonWheelUp {
		step = -1
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return m
	}
	now := c.now()
	elapsed := now.Sub(c.lastWheelEmit)
	if c.lastWheelEmit.IsZero() || elapsed >= c.wheelInterval {
		total := clampWheelSteps(c.pendingSteps + step)
		c.pendingSteps = 0
		c.pendingWheel = nil
		c.lastWheelEmit = now
		if c.wheelTimer != nil {
			c.wheelTimer.Stop()
			c.wheelTimer = nil
		}
		c.mu.Unlock()
		if total == 1 || total == -1 {
			return m
		}
		return wheelBurstMsg{mouse: m, steps: total}
	}
	copyMsg := m
	c.pendingWheel = &copyMsg
	c.pendingSteps = clampWheelSteps(c.pendingSteps + step)
	if c.wheelTimer == nil {
		wait := c.wheelInterval - elapsed
		if wait < time.Millisecond {
			wait = time.Millisecond
		}
		c.wheelTimer = time.AfterFunc(wait, c.flushWheel)
	}
	c.mu.Unlock()
	return nil
}

func (c *mouseCoalescer) flushWheel() {
	c.mu.Lock()
	c.wheelTimer = nil
	if c.closed || c.pendingWheel == nil || c.pendingSteps == 0 {
		c.pendingWheel = nil
		c.pendingSteps = 0
		c.mu.Unlock()
		return
	}
	m := *c.pendingWheel
	steps := c.pendingSteps
	c.pendingWheel = nil
	c.pendingSteps = 0
	c.lastWheelEmit = c.now()
	send := c.send
	c.mu.Unlock()
	if send != nil {
		send(wheelBurstMsg{mouse: m, steps: steps})
	}
}

func clampWheelSteps(steps int) int {
	if steps > maxCoalescedWheelSteps {
		return maxCoalescedWheelSteps
	}
	if steps < -maxCoalescedWheelSteps {
		return -maxCoalescedWheelSteps
	}
	return steps
}

func newCoalescedTeaProgram(model tea.Model, opts ...tea.ProgramOption) (*tea.Program, func()) {
	var p *tea.Program
	c := newMouseCoalescer(func(msg tea.Msg) {
		if p != nil {
			p.Send(msg)
		}
	})
	allOpts := append([]tea.ProgramOption{tea.WithFilter(c.Filter)}, opts...)
	p = tea.NewProgram(model, allOpts...)
	return p, c.Close
}
