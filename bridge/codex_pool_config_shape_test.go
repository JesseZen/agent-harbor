package main

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"testing"
)

// Pooling may erase pane-specific callback context, so only a JSON boolean
// false in the effective features map proves that hooks were explicitly off.
// Exercise the production entry point with generated, valid wire JSON rather
// than a Go map[string]bool, which cannot represent the missing evidence.
func TestP3PoolNeedsExplicitBooleanHooksProperty(t *testing.T) {
	const seed int64 = 0x484f4f4b53
	r := rand.New(rand.NewSource(seed))
	shapes := []string{"false", "true", "null", `"false"`, "0", "1", "[]", "{}", ""}
	for n := range 180 {
		shape := shapes[n%len(shapes)]
		features := fmt.Sprintf(`{"feature%d":%t}`, r.Intn(10000), r.Intn(2) == 0)
		if shape != "" {
			features = features[:len(features)-1] + `,"hooks":` + shape + `}`
		}
		cfg := codexConfigRead{Config: map[string]json.RawMessage{"features": json.RawMessage(features)}}
		callback := r.Intn(4) == 0
		if callback {
			cfg.Config["notify"] = json.RawMessage(`["/fixture/callback"]`)
		}
		_, share, err := poolConfigFingerprint(cfg, json.RawMessage(`{"requirements":null}`))
		want := shape == "false" && !callback
		if err != nil && want || share != want {
			t.Fatalf("seed=%d case=%d hooks=%q callback=%t: shared=%t err=%v; want shared=%t", seed, n, shape, callback, share, err, want)
		}
	}
	t.Logf("seed=%d; 180 protocol configurations, 9 hook shapes with/without a notification callback", seed)
}

// Check both conflicting orders and equal repetitions: a false that happens
// to be last must not erase evidence of ambiguity in the native response.
func TestP3PoolRejectsDuplicateHooksProperty(t *testing.T) {
	for _, second := range []string{"hooks", `h\u006foks`, "HOOKS"} {
		for _, a := range []string{"true", "false", "null"} {
			for _, b := range []string{"true", "false", "null"} {
				features := fmt.Sprintf(`{"hooks":%s,"%s":%s}`, a, second, b)
				cfg := codexConfigRead{Config: map[string]json.RawMessage{"features": json.RawMessage(features)}}
				_, share, _ := poolConfigFingerprint(cfg, json.RawMessage(`{"requirements":null}`))
				if share {
					t.Fatalf("shared a config with ambiguous hook evidence: %s", features)
				}
			}
		}
	}
}
