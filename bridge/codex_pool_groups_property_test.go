package main

import (
	"fmt"
	"math/rand"
	"reflect"
	"slices"
	"testing"
)

// Duplicate server addresses/PIDs are deliberate: neither an address nor a
// live process identifies the immutable generation on its own. The oracle
// builds expected groups from independent class labels, not production keys.
func TestP3StableGroupPartitionProperty(t *testing.T) {
	const seed int64 = 0x47524f5550
	rng := rand.New(rand.NewSource(seed))
	binding := profileBinding{Client: "codex", WorkspaceID: "workspace", ProfileID: "profile", EnvironmentID: "env"}
	base := session{CLI: "codex", CodexHome: "/fixture/home", Profile: &binding, CodexPoolGeneration: "generation-a", CodexServerPID: 2903, CodexServerSocket: "/fixture/server", CodexServerSocketID: "1:10", CodexPoolDirectory: "/fixture/pool"}
	// Each positive class differs in exactly one piece of owner evidence.
	templates := []session{base, base, base, base, base}
	templates[1].CodexPoolGeneration = "generation-b"
	templates[2].CodexServerSocketID = "1:11"
	templates[3].CodexServerPID++
	templates[4].CodexServerSocket = "/fixture/other"
	for n := 0; n < 256; n++ {
		count := rng.Intn(31)
		var input []session
		var want [][]string
		classes := map[int]int{}
		for i := 0; i < count; i++ {
			class := rng.Intn(len(templates) + 1)
			row := base
			if class < len(templates) {
				row = templates[class]
			} else {
				// Private records sharing a socket-like path are independent.
				row.CodexPoolGeneration = ""
				row.CodexPoolDirectory = ""
				class = -i - 1
			}
			row.ID = fmt.Sprintf("session-%d", i)
			row.RunToken = fmt.Sprintf("run-%d", i)
			if class >= 0 {
				row.CodexPoolProbe = fmt.Sprintf("/fixture/member/%d", i)
			}
			input = append(input, row)
			index, seen := classes[class]
			if !seen {
				index = len(want)
				classes[class] = index
				want = append(want, nil)
			}
			want[index] = append(want[index], row.ID)
		}
		initial := slices.Clone(input)
		groups := groupCodexRefreshSessions(input)
		var got [][]string
		for _, group := range groups {
			ids := make([]string, len(group))
			for i, member := range group {
				ids[i] = member.ID
			}
			got = append(got, ids)
		}
		if !reflect.DeepEqual(got, want) || !reflect.DeepEqual(input, initial) {
			t.Fatalf("seed=%d case=%d wrong generation grouping or mutated input: got %v want %v", seed, n, got, want)
		}
	}
	t.Logf("seed=%d; 256 stable partitions, 0..30 panes, 5 overlapping pooled identities + private singletons", seed)
}
