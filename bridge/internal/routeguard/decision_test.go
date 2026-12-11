package routeguard

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

func TestVerifiedScopeRejectsAnyDrift(t *testing.T) {
	s := Selection{Window: "window", Run: "run", Native: "mounted-native", Generation: 1, Route: "a/Astra", Binding: strings.Repeat("a", 64)}
	token := strings.Repeat("b", 64)
	g, err := Authorize(s, s, token)
	if err != nil || g.Route != s.Route || g.Receipt != token {
		t.Fatal(g, err)
	}
	for _, f := range []func(*Selection){
		func(x *Selection) { x.Window = "neighbor" }, func(x *Selection) { x.Run = "stale-run" }, func(x *Selection) { x.Native = "other-thread" },
		func(x *Selection) { x.Generation++ }, func(x *Selection) { x.Route = "b/Astra" }, func(x *Selection) { x.Binding = "wrong" },
	} {
		x := s
		f(&x)
		if _, err := Authorize(s, x, token); err == nil {
			t.Fatal("stale observation admitted")
		}
	}
	if _, err = Authorize(s, s, strings.Repeat("A", 64)); err == nil {
		t.Fatal("invalid operation receipt")
	}
}

func TestPinnedPreservesUnrelatedWireBytes(t *testing.T) {
	for i := 0; i < 1200; i++ {
		before := fmt.Sprintf("%s{\"model\":\"a/Astra\",\"input\":[{\"model\":\"nested\"},900719925474099312%d],\"x\":0.000000000000000123}", strings.Repeat(" ", i%6), i)
		after, requested, err := PinModel([]byte(before), "b/Astra", "previous_response_id")
		if err != nil || requested != "a/Astra" || string(after) != strings.Replace(before, "\"a/Astra\"", "\"b/Astra\"", 1) {
			t.Fatal(i, err)
		}
		if _, _, err = PinModel(append(bytes.TrimSpace([]byte(before)), []byte("{}")...), "b/Astra"); err == nil {
			t.Fatal("trailing object admitted")
		}
	}
	for _, bad := range []string{
		"{\"model\":\"a/Astra\",\"Model\":\"b/Astra\"}",
		"{\"model\":\"a/Astra\",\"mo\\u0064el\":\"b/Astra\"}",
		"{\"model\":\"a/Astra\",\"previous_response_id\":\"old\"}",
		"{\"model\":\"a/Astra\",\"fallbacks\":[\"a/Astra\"]}",
	} {
		if _, _, err := PinModel([]byte(bad), "b/Astra", "previous_response_id"); err == nil {
			t.Fatalf("ambiguous wire object admitted %s", bad)
		}
	}
}
