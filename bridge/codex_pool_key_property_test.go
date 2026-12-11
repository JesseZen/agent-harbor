package main

import (
	"fmt"
	"math/rand"
	"slices"
	"testing"
)

// Exercise observable partitioning rather than asserting any digest construction.
// All components are synthetic; separator-like text in a path or option is legal.
func TestP3PoolDigestProperties(t *testing.T) {
	const seed int64 = 0x504f4f4c
	rng := rand.New(rand.NewSource(seed))
	for i := 0; i < 256; i++ {
		suffix := fmt.Sprintf("%016x", rng.Uint64())
		p := func(name string) string { return "/p3-fixture/" + name + "/" + suffix }
		key := codexPoolKey{
			Profile: profileBinding{WorkspaceID: "w" + suffix, ProfileID: "p" + suffix, Client: "codex", EnvironmentID: "e" + suffix},
			Binary:  p("bin"), BinaryID: "identity-" + suffix,
			WorkingDirectory: p("work"), CodexHome: p("home"), SQLiteHome: p("sqlite"),
			Route: "direct-" + suffix, ConfigDigest: "config-" + suffix, EnvDigest: "env-" + suffix,
			Settings: []string{"-c", "model=\"a|b:c\"", "-c", "model=\"b:c|a\""},
		}
		a, err := codexPoolDigest(key)
		if err != nil || a == "" {
			t.Fatalf("seed=%d case=%d: baseline key rejected: %v", seed, i, err)
		}
		// Passing the same data via another allocation must not split the bucket.
		equal := key
		equal.Settings = slices.Clone(key.Settings)
		dup, err := codexPoolDigest(equal)
		if err != nil || dup != a {
			t.Fatalf("seed=%d case=%d: equal settings split buckets: %v", seed, i, err)
		}
		b := equal
		const fields = 15
		field := i % fields
		switch field {
		case 0:
			b.Profile.WorkspaceID += "2"
		case 1:
			b.Profile.ProfileID += "2"
		case 2:
			b.Profile.EnvironmentID += "2"
		case 3:
			b.Profile.Client = "other"
		case 4:
			b.Binary += "-v2"
		case 5:
			b.BinaryID += "2"
		case 6:
			b.WorkingDirectory += "-other"
		case 7:
			b.CodexHome += "-other"
		case 8:
			b.SQLiteHome += "-other"
		case 9:
			b.Route += "-other"
		case 10:
			b.ConfigDigest += "2"
		case 11:
			b.EnvDigest += "2"
		case 12:
			b.Settings[1], b.Settings[3] = b.Settings[3], b.Settings[1] // repeated -c: last wins
		case 13:
			b.Settings = append(b.Settings, "-c", "approval_policy=\"never\"")
		case 14:
			b.Settings = []string{b.Settings[0] + " " + b.Settings[1], b.Settings[2], b.Settings[3]} // same joined text, different argv
		}
		other, err := codexPoolDigest(b)
		// A noncanonical/unusable identity may be rejected, but must not reuse a.
		if err == nil && (other == "" || other == a) {
			t.Fatalf("seed=%d case=%d field=%d: distinct effective identity reused bucket", seed, i, field)
		}
	}
	t.Logf("seed=%d; 256 equal-copy/distinct-field cases; all %d key perturbations visited", seed, 15)
}

// launch supplies its own PWD and pane/run markers. Duplicate ignored noise is
// harmless; duplicate retained variables must not silently choose a route.
func TestP3NeutralDaemonEnvironmentProperty(t *testing.T) {
	const seed int64 = 0x454e56
	rng := rand.New(rand.NewSource(seed))
	for i := 0; i < 128; i++ {
		base := []string{"HOME=/fixture/home", "CODEX_HOME=/fixture/codex", "HTTP_PROXY=http://synthetic.invalid:9"}
		noise := []string{"AH_SESSION_RUN_TOKEN=x", "HERDR_PANE_ID=x", "PWD=/old", "PWD=/new", "AH_CODEX_WAIT_THREAD=1", "OLDPWD=/old", retiredCodexSelectionOptInEnv + "=1", retiredCodexSelectionSocketEnv + "=/retired/private.sock"}
		src := append(slices.Clone(base), noise...)
		rng.Shuffle(len(src), func(i, j int) { src[i], src[j] = src[j], src[i] })
		got, err := neutralCodexPoolEnvironment(src)
		want := slices.Clone(base)
		slices.Sort(want)
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("seed=%d case=%d: per-pane/TUI noise changed admission %v: %v", seed, i, got, err)
		}
		src = append(src, "HTTP_PROXY=http://different.invalid:9")
		if _, err := neutralCodexPoolEnvironment(src); err == nil {
			t.Fatalf("seed=%d case=%d: ambiguous retained routing environment accepted", seed, i)
		}
	}
	t.Logf("seed=%d; 128 shuffled per-pane environments; retained duplicates rejected", seed)
}

// Go's native shrinker can reduce a lossy-field encoding to a two-argument
// counterexample. Unix argv can contain arbitrary non-NUL bytes; an unsupported
// string may be rejected, but it must not silently alias a different byte string.
func FuzzP3DistinctArgBytes(f *testing.F) {
	f.Add([]byte("value|a:b"), []byte("value:a|b"))
	f.Add([]byte{0xff}, []byte{0xfe})
	f.Add([]byte("a b"), []byte("a  b"))
	f.Fuzz(func(t *testing.T, a, b []byte) {
		if len(a) > 256 || len(b) > 256 || string(a) == string(b) || slices.Contains(a, byte(0)) || slices.Contains(b, byte(0)) {
			t.Skip()
		}
		key := codexPoolKey{Profile: profileBinding{WorkspaceID: "w", ProfileID: "p", Client: "codex", EnvironmentID: "e"}, Binary: "/bin/fixture", BinaryID: "id", WorkingDirectory: "/work", CodexHome: "/home", SQLiteHome: "/sqlite", Route: "direct", ConfigDigest: "c", EnvDigest: "e", Settings: []string{"-c", "value=" + string(a)}}
		key2 := key
		key2.Settings = []string{"-c", "value=" + string(b)}
		x, e1 := codexPoolDigest(key)
		y, e2 := codexPoolDigest(key2)
		if e1 == nil && e2 == nil && x == y {
			t.Fatalf("distinct argv bytes aliased: %x vs %x", a, b)
		}
	})
}
