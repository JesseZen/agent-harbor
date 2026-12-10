# B: compact session list / viewport projection

Starting revision: 33f9fe9; prototype branch: dot/perf-layout-b-20261210.
This is a different algorithm than a persistent full-frame cache. No index is
shared across events. Semantic rows remain canonical for one synchronous frame.
There is one header slot per group and one slot per selectable row. Split mode
maps slot to line directly; narrow mode stores cumulative line offsets, with a
short nonselected tree row and a possibly two-line selected row. Only the
overlapping slots materialize full render entries, including headers/toggles.
No-parent, unfiltered managed forests use their equivalent stable status and
pin-first partitions without building a forest of heavy session values.

Invariants: line intervals partition [0,total); the inverse map must recover
the unique containing slot; header slots never contribute a cursor index;
viewport clipping/first-row header visibility and half-row alignment exactly
match the previous implementation. When keepID changes it can promote a member
of a collapsed group or open ancestors, so rebuild semantic groups unless the
selection is demonstrably independent of them. Wheel scroll does not alter
selection. Preview generation and receipt checks are unchanged.

Differential tests: TestCompactSessionIndexAndCursorProperties exercises 160
generated mixed states (including far scroll, tree/collapse, archived, search,
Unicode/ANSI labels and size regimes) against a test-only pre-change
materializer and movement algorithm. TestParentlessSessionGroupsDifferentialProperty
compares 200 generated partitions with the general forest builder. The generic
CNB candidate gate additionally covers the actual TUI, hits, async previews and
formal property checks. No local timing, acceptance, 100x claim, or unbounded
proof is implied by this worktree.
