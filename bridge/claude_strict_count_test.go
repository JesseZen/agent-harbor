package main

import (
	"strings"
	"testing"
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
	n, ok := strictCountResult([]byte(`{"original_input_tokens":50,"input_tokens":37}`))
	if !ok || n.Input != 37 || n.Original == nil || *n.Original != 50 {
		t.Fatal("lost authoritative beta count field")
	}
	for _, s := range []string{`{"original_input_tokens":45}`, `{"input_tokens":2,"original_input_tokens":2,"original_input_tokens":3}`, `{"input_tokens":1,"original_input_tokens":"2"}`} {
		if _, ok := strictCountResult([]byte(s)); ok {
			t.Fatal("ambiguous count result")
		}
	}
}
