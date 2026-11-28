//go:build linux || darwin

package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestInBandResizeParserMode2048AndCSI18AndDSR6n(t *testing.T) {
	p := inBandResizeParser{acceptMode2048: true, acceptCSI18: true, acceptDSR6n: true}

	// Mode 2048 split across chunks mixed with normal UTF-8 and arrow keys.
	var fwd []byte
	var evs []inBandResizeEvent
	chunks := [][]byte{
		[]byte("hello"),
		[]byte("\x1b[48;42"),
		[]byte(";74;840;592t"),
		[]byte("\x1b[A"),          // arrow up must pass through
		[]byte("\x1b[8;55;48t"),   // CSI 18t reply
		[]byte("\x1b[60;44R"),     // DSR 6n reply
		[]byte("中文"),
	}
	for _, c := range chunks {
		f, e := p.feed(c)
		fwd = append(fwd, f...)
		evs = append(evs, e...)
	}
	if pending := p.flush(); len(pending) > 0 {
		fwd = append(fwd, pending...)
	}
	wantFwd := []byte("hello\x1b[A中文")
	if !bytes.Equal(fwd, wantFwd) {
		t.Fatalf("forwarded = %q, want %q", fwd, wantFwd)
	}
	if len(evs) != 3 {
		t.Fatalf("expected 3 resize events, got %d: %+v", len(evs), evs)
	}
	if evs[0].Kind != inBandResizeMode2048 || evs[0].Rows != 42 || evs[0].Cols != 74 || evs[0].PxH != 840 || evs[0].PxW != 592 {
		t.Fatalf("unexpected Mode 2048 event: %+v", evs[0])
	}
	if evs[1].Kind != inBandResizeCSI18 || evs[1].Rows != 55 || evs[1].Cols != 48 {
		t.Fatalf("unexpected CSI 18t event: %+v", evs[1])
	}
	if evs[2].Kind != inBandResizeDSR6n || evs[2].Rows != 60 || evs[2].Cols != 44 {
		t.Fatalf("unexpected DSR 6n event: %+v", evs[2])
	}
}

func TestInBandResizeParserDoesNotSwallowUnrequestedProbes(t *testing.T) {
	p := inBandResizeParser{acceptMode2048: true, acceptCSI18: false, acceptDSR6n: false}
	input := []byte("\x1b[8;55;48t\x1b[60;44R\x1b[<0;12;34M")
	fwd, evs := p.feed(input)
	if pending := p.flush(); len(pending) > 0 {
		fwd = append(fwd, pending...)
	}
	if len(evs) != 0 {
		t.Fatalf("should not swallow unrequested 18t/6n replies: %+v", evs)
	}
	if !bytes.Equal(fwd, input) {
		t.Fatalf("forwarded = %q, want %q", fwd, input)
	}
}

func TestShouldEnableInBandResizeEnvPolicy(t *testing.T) {
	t.Setenv("AGENT_HARBOR_INBAND_RESIZE", "")
	t.Setenv("SSH_CONNECTION", "")
	t.Setenv("SSH_TTY", "")
	t.Setenv("SSH_CLIENT", "")
	if shouldEnableInBandResize() {
		t.Fatal("expected disabled outside SSH by default")
	}
	t.Setenv("SSH_TTY", "/dev/pts/0")
	if !shouldEnableInBandResize() {
		t.Fatal("expected enabled when SSH_TTY is set")
	}
	t.Setenv("AGENT_HARBOR_INBAND_RESIZE", "0")
	if shouldEnableInBandResize() {
		t.Fatal("expected explicit opt-out to disable")
	}
	t.Setenv("SSH_TTY", "")
	t.Setenv("AGENT_HARBOR_INBAND_RESIZE", "1")
	if !shouldEnableInBandResize() {
		t.Fatal("expected explicit opt-in to enable")
	}
}

func TestMobileWidthThresholdConfigAndValidation(t *testing.T) {
	p := defaultShortcuts()
	if strings.Contains(configWithShortcuts("/tmp/harbor", p), "mobile_width_threshold") {
		t.Fatal("default config should remain byte-compatible without mobile_width_threshold")
	}
	p.MobileWidthThreshold = 80
	if err := validateShortcuts(p); err != nil {
		t.Fatalf("expected 80 cols valid: %v", err)
	}
	cfg := configWithShortcuts("/tmp/harbor", p)
	if !strings.Contains(cfg, "[ui]\nmobile_width_threshold = 80\n") {
		t.Fatalf("expected mobile_width_threshold = 80 in config:\n%s", cfg)
	}
	p.MobileWidthThreshold = 20
	if err := validateShortcuts(p); err == nil {
		t.Fatal("expected 20 cols to fail validation")
	}
}
