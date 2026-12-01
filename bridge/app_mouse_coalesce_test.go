package main

import (
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

func TestMouseCoalescerThrottlesMotionAndFlushesFinalPosition(t *testing.T) {
	var mu sync.Mutex
	var sent []tea.Msg
	c := newMouseCoalescer(func(msg tea.Msg) {
		mu.Lock()
		sent = append(sent, msg)
		mu.Unlock()
	})
	defer c.Close()
	c.motionInterval = 20 * time.Millisecond

	// First motion passes immediately.
	m0 := tea.MouseMsg{X: 10, Y: 5, Action: tea.MouseActionMotion}
	if got := c.Filter(nil, m0); got != m0 {
		t.Fatalf("first motion should pass immediately, got %#v", got)
	}

	// Burst of 10 rapid motion events within 20ms must all be dropped by filter.
	for i := 1; i <= 10; i++ {
		if got := c.Filter(nil, tea.MouseMsg{X: 10, Y: 5 + i, Action: tea.MouseActionMotion}); got != nil {
			t.Fatalf("burst motion #%d should be coalesced (nil), got %#v", i, got)
		}
	}

	// Wait for trailing flush -> must deliver ONLY the final resting coordinate (Y=15).
	deadline := time.Now().Add(200 * time.Millisecond)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(sent)
		mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(sent) != 1 {
		t.Fatalf("expected 1 trailing motion flush, got %d: %#v", len(sent), sent)
	}
	tm, ok := sent[0].(throttledMouseMsg)
	if !ok || tm.mouse.Y != 15 {
		t.Fatalf("expected trailing throttledMouseMsg at Y=15, got %#v", sent[0])
	}
}

func TestMouseCoalescerAccumulatesWheelBurstAndPassesClicksImmediately(t *testing.T) {
	var mu sync.Mutex
	var sent []tea.Msg
	c := newMouseCoalescer(func(msg tea.Msg) {
		mu.Lock()
		sent = append(sent, msg)
		mu.Unlock()
	})
	defer c.Close()
	c.wheelInterval = 20 * time.Millisecond

	// First wheel passes immediately.
	w0 := tea.MouseMsg{X: 5, Y: 10, Button: tea.MouseButtonWheelDown}
	if got := c.Filter(nil, w0); got != w0 {
		t.Fatalf("first wheel should pass immediately, got %#v", got)
	}

	// 4 rapid wheel downs within 20ms are coalesced into a single trailing burst with steps=4.
	for i := 0; i < 4; i++ {
		if got := c.Filter(nil, w0); got != nil {
			t.Fatalf("burst wheel #%d should be coalesced, got %#v", i, got)
		}
	}

	// Click must ALWAYS pass immediately without throttling.
	click := tea.MouseMsg{X: 5, Y: 10, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft}
	if got := c.Filter(nil, click); got != click {
		t.Fatalf("click should pass immediately, got %#v", got)
	}

	deadline := time.Now().Add(200 * time.Millisecond)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(sent)
		mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(sent) != 1 {
		t.Fatalf("expected 1 trailing wheel flush, got %d: %#v", len(sent), sent)
	}
	wb, ok := sent[0].(wheelBurstMsg)
	if !ok || wb.steps != 4 {
		t.Fatalf("expected wheelBurstMsg with steps=4, got %#v", sent[0])
	}
}
