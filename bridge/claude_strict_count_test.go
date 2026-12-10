package main

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestClaudeStrictCountNoCrossOperationReceipt(t *testing.T) {
	message, count := strings.Repeat("a", 64), strings.Repeat("b", 64)
	for _, v := range []struct {
		m, c            string
		count, beta, ok bool
		path, token     string
	}{
		{message, "", false, false, true, claudeStrictMessages, message},
		{message, count, false, true, true, claudeStrictMessages, message},
		{message, count, true, false, true, claudeStrictCount, count},
		{message, count, true, true, true, claudeStrictCount + "?beta=true", count},
		{message, message, true, false, false, "", ""},
		{message, "", true, false, false, "", ""},
		{message, "invalid", true, false, false, "", ""},
		{"", count, true, false, false, "", ""},
	} {
		p, s, ok := strictClaudeOperation(v.m, v.c, v.count, v.beta)
		if p != v.path || s != v.token || ok != v.ok {
			t.Fatal("operation used the wrong path or capability")
		}
	}
}

func TestClaudeStrictCountNeverEstimate(t *testing.T) {
	for _, v := range []struct {
		body string
		n    int64
		ok   bool
	}{
		{`{"input_tokens":8241}`, 8241, true}, {`{"input_tokens":0}`, 0, true},
		{`{}`, 0, false}, {`{"input_tokens":-1}`, 0, false}, {`{"input_tokens":"8241"}`, 0, false},
		{`{"input_tokens":1.5}`, 0, false}, {`{"input_tokens":2,"input_tokens":99}`, 0, false},
		{`{"input_tokens":1,"handoff":"foreign"}`, 0, false}, {`{"INPUT_TOKENS":99}`, 0, false},
		{`{"input_tokens":2} {}`, 0, false}, {`{"input_tokens":null}`, 0, false},
		{`{"input_tokens":99999999999999999999}`, 0, false},
	} {
		if n, ok := strictCountResult([]byte(v.body)); n.Input != v.n || ok != v.ok {
			t.Fatalf("incorrect result for %q", v.body)
		}
	}
}

func TestClaudeStrictCountPreservesOptionalOriginal(t *testing.T) {
	n, ok := strictCountResult([]byte(`{"context_management":{"original_input_tokens":50},"input_tokens":37}`))
	if !ok || n.Input != 37 || string(n.Context) != `{"original_input_tokens":50}` {
		t.Fatal("lost authoritative beta field")
	}
	n, ok = strictCountResult([]byte(`{"context_management":null,"input_tokens":0}`))
	if !ok || string(n.Context) != "null" {
		t.Fatal("lost explicit null metadata")
	}
	for _, s := range []string{`{"context_management":{"original_input_tokens":45}}`, `{"input_tokens":2,"context_management":{"original_input_tokens":2,"original_input_tokens":3}}`, `{"input_tokens":1,"context_management":{"original_input_tokens":"2"}}`, `{"input_tokens":2,"original_input_tokens":50}`} {
		if _, ok := strictCountResult([]byte(s)); ok {
			t.Fatal("ambiguous count result")
		}
	}
}

func TestClaudeStrictCountBoundedBurst(t *testing.T) {
	h := &claudeModelHook{slots: make(chan struct{}, 4), countQueue: make(chan struct{}, 64), countParallel: make(chan struct{}, 3)}
	live := make([]func(), 0, 4)
	for i := 0; i < 4; i++ {
		release, code := h.reservePayload(t.Context(), false, nil)
		if code != 0 {
			t.Fatal(code)
		}
		live = append(live, release)
	}
	if _, code := h.reservePayload(t.Context(), false, nil); code != http.StatusTooManyRequests {
		t.Fatal("message cap removed")
	}
	var group sync.WaitGroup
	got := make(chan int, 45)
	for i := 0; i < 45; i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			release, code := h.reservePayload(t.Context(), true, nil)
			if release != nil {
				release()
			}
			got <- code
		}()
	}
	deadline := time.Now().Add(time.Second)
	for len(h.countQueue) != 45 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if len(h.countQueue) != 45 {
		t.Fatal("did not queue the complete native-sized burst")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, code := h.reservePayload(ctx, true, nil); code != http.StatusRequestTimeout {
		t.Fatal("cancelled count not released")
	}
	for _, release := range live {
		release()
	}
	group.Wait()
	close(got)
	for code := range got {
		if code != 0 {
			t.Fatalf("bounded native burst lost a count: %d", code)
		}
	}
	if len(h.countQueue) != 0 || len(h.slots) != 0 {
		t.Fatal("payload capacity leak")
	}
}

func TestClaudeStrictCountGenerationWakesBeforeAvailableSlot(t *testing.T) {
	h := &claudeModelHook{slots: make(chan struct{}, 4), countQueue: make(chan struct{}, 64), countParallel: make(chan struct{}, 3)}
	h.pid.Store(12345)
	_, changed, ok := h.payloadTicket()
	if !ok {
		t.Fatal("no generation")
	}
	held := make([]func(), 0, 3)
	for i := 0; i < 3; i++ {
		release, code := h.reservePayload(t.Context(), true, changed)
		if code != 0 {
			t.Fatal(code)
		}
		held = append(held, release)
	}
	foreground, code := h.reservePayload(t.Context(), false, changed)
	if code != 0 {
		t.Fatal("counts starved foreground")
	}
	done := make(chan int, 1)
	go func() {
		release, c := h.reservePayload(t.Context(), true, changed)
		if release != nil {
			release()
		}
		done <- c
	}()
	deadline := time.Now().Add(time.Second)
	for len(h.countQueue) != 4 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	h.mu.Lock()
	h.breakFlightsLocked()
	h.mu.Unlock()
	select {
	case status := <-done:
		if status != http.StatusConflict {
			t.Fatal(status)
		}
	case <-time.After(time.Second):
		t.Fatal("queued old generation not woken")
	}
	foreground()
	for _, release := range held {
		release()
	}
	if len(h.slots) != 0 || len(h.countQueue) != 0 || len(h.countParallel) != 0 {
		t.Fatal("capacity leak")
	}
}
