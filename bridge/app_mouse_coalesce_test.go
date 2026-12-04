package main

import (
	"reflect"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

func testMouseWake(t *testing.T, c *mouseCoalescer) mouseFrameWake {
	t.Helper()
	select {
	case wake := <-c.wakes:
		return wake
	case <-time.After(time.Second):
		t.Fatal("missing frame wake")
		return 0
	}
}

func TestMouseCoalescerSingleWakeTakesLatestPointerAndAllSteps(t *testing.T) {
	c := newMouseCoalescer()
	defer c.Close()
	now := time.Unix(1, 0)
	c.now = func() time.Time { return now }
	m := settingsModel{}
	motion := tea.MouseMsg{X: 10, Y: 5, Action: tea.MouseActionMotion}
	if got := c.Filter(m, motion); got != motion {
		t.Fatalf("first motion = %#v", got)
	}
	wheel := tea.MouseMsg{X: 5, Y: 10, Button: tea.MouseButtonWheelDown}
	if got := c.Filter(m, wheel); got != nil {
		t.Fatalf("second event escaped frame: %#v", got)
	}
	wake := testMouseWake(t, c) // Simulate a relay blocked in Send while events arrive.
	for i := range 40 {
		motion.Y = i
		if got := c.Filter(m, wheel); got != nil {
			t.Fatalf("trailing wheel escaped frame: %#v", got)
		}
		if got := c.Filter(m, motion); got != nil {
			t.Fatalf("trailing motion escaped frame: %#v", got)
		}
	}
	c.mu.Lock()
	timer, queued := c.timer, c.queued
	c.mu.Unlock()
	if timer != nil || queued != wake || len(c.wakes) != 0 {
		t.Fatalf("extra wake scheduled while one was in flight: timer=%v queued=%v mailbox=%d", timer, queued, len(c.wakes))
	}
	got := c.Filter(m, wake)
	if burst, ok := got.(wheelBurstMsg); !ok || burst.steps != 41 || burst.mouse != wheel || burst.pointer == nil || *burst.pointer != motion {
		t.Fatalf("frame lost steps, wheel target or latest pointer: %#v", got)
	}
	if got := c.Filter(m, motion); got != nil {
		t.Fatalf("motion escaped second frame: %#v", got)
	}
	motion.Y++
	c.Filter(m, motion)
	if got := c.Filter(m, testMouseWake(t, c)); got != motion {
		t.Fatalf("trailing motion = %#v; want %#v", got, motion)
	}
}

func TestMouseCoalescerSplitsRegionsAndDirection(t *testing.T) {
	c := newMouseCoalescer()
	defer c.Close()
	c.now = func() time.Time { return time.Unix(1, 0) }
	m := tallSessionsFixture(120, 30, 35)
	t.Cleanup(m.cancelRefresh)
	g := m.sessionGeometry()
	left := tea.MouseMsg{X: 5, Y: g.top + 2, Button: tea.MouseButtonWheelDown}
	right := left
	right.X = g.left + 4
	expect := func(msg tea.Msg, target tea.MouseMsg, steps int) {
		t.Helper()
		mouse, got, wheel := wheelDelta(msg)
		if !wheel || got != steps || mouse != target {
			t.Fatalf("batch = %#v; want %d steps at %#v", msg, steps, target)
		}
	}
	expect(c.Filter(m, left), left, 1)
	for range 12 {
		if got := c.Filter(m, left); got != nil {
			t.Fatalf("left wheel escaped pending batch: %#v", got)
		}
	}
	expect(c.Filter(m, right), left, 12)
	up := right
	up.Button = tea.MouseButtonWheelUp
	expect(c.Filter(m, up), right, 1)
	outside := up
	outside.Y = g.top - 1
	expect(c.Filter(m, outside), up, -1)
	expect(c.Filter(m, testMouseWake(t, c)), outside, -1)
}

func TestMouseCoalescerOrderingBoundaries(t *testing.T) {
	for _, spec := range []struct {
		name string
		msg  tea.Msg
	}{
		{"key", uiKey("x")},
		{"click", tea.MouseMsg{X: 5, Y: 7, Button: tea.MouseButtonLeft}},
		{"resize", tea.WindowSizeMsg{Width: 80, Height: 20}},
		{"async page transition", nil},
	} {
		t.Run(spec.name, func(t *testing.T) {
			c := newMouseCoalescer()
			defer c.Close()
			c.now = func() time.Time { return time.Unix(1, 0) }
			m := tallSessionsFixture(120, 30, 50)
			t.Cleanup(m.cancelRefresh)
			g := m.sessionGeometry()
			wheel := tea.MouseMsg{X: 5, Y: g.top + 2, Button: tea.MouseButtonWheelDown}
			motion := tea.MouseMsg{X: 9, Y: g.top + 5, Action: tea.MouseActionMotion}
			next, _ := m.Update(c.Filter(m, wheel))
			m = next.(harborModel)
			c.Filter(m, wheel)
			c.Filter(m, motion)
			wake := testMouseWake(t, c)

			if spec.msg == nil {
				m.screen = "accounts"
			} else {
				got := c.Filter(m, spec.msg)
				if _, resize := spec.msg.(tea.WindowSizeMsg); resize {
					if got != spec.msg {
						t.Fatalf("renderer must see original resize: %#v", got)
					}
				} else if before, ok := got.(mouseBeforeMsg); !ok {
					t.Fatalf("pending wheel did not settle before %s: %#v", spec.name, got)
				} else if before.wheel.steps != 1 || before.wheel.mouse != wheel || !reflect.DeepEqual(before.next, spec.msg) {
					t.Fatalf("incorrect boundary: %#v", before)
				}
			}
			if got := c.Filter(m, wake); got != nil {
				t.Fatalf("stale wake applied after boundary: %#v", got)
			}
			if got := c.Filter(m, motion); got != motion {
				t.Fatalf("first new motion blocked by old frame: %#v", got)
			}
		})
	}
}

func TestMouseCoalescerBoundaryClickUsesScrolledHitMap(t *testing.T) {
	c := newMouseCoalescer()
	defer c.Close()
	c.now = func() time.Time { return time.Unix(1, 0) }
	m := sessionSearchFrame(sessionsSearchFixture(t), uiKey("needle"))
	g := m.sessionGeometry()
	wheel := tea.MouseMsg{X: 5, Y: g.top + 2, Button: tea.MouseButtonWheelDown}
	m = sessionSearchFrame(m, c.Filter(m, wheel))
	firstHit := m.cachedHitTarget(wheel.X, wheel.Y)
	c.Filter(m, wheel)
	click := tea.MouseMsg{X: wheel.X, Y: wheel.Y, Button: tea.MouseButtonLeft}
	m = sessionSearchFrame(m, c.Filter(m, click))
	hit := m.cachedHitTarget(wheel.X, wheel.Y)
	if hit == firstHit || hit != "session:"+m.searchSelectedID() {
		t.Fatalf("click used the old scroll position: before=%q hit=%q selected=%q", firstHit, hit, m.searchSelectedID())
	}
}

func TestSettingsCoalescedWheelPreservesSignedSteps(t *testing.T) {
	m := newSettingsModel()
	m.width, m.height, m.help = 50, 10, true
	if m.layout().MaxScroll < 4 {
		t.Fatal("settings fixture must overflow")
	}
	mouse := tea.MouseMsg{X: 5, Y: 5, Button: tea.MouseButtonWheelUp}
	next, _ := m.Update(wheelBurstMsg{mouse: mouse, steps: 4})
	if got := next.(settingsModel).scroll; got != 4 {
		t.Fatalf("Settings scroll = %d, want 4", got)
	}
	mouse.Button = tea.MouseButtonWheelDown
	next, _ = next.Update(wheelBurstMsg{mouse: mouse, steps: -3})
	if got := next.(settingsModel).scroll; got != 1 {
		t.Fatalf("Settings scroll after reversing = %d, want 1", got)
	}
}
