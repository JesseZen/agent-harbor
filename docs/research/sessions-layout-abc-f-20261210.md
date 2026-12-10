# F: reuse structural indices, paint the viewport, keep idle observation live

Base E (B+C): a2d309e8ce3d326a0328ca2aa0eaab7e587a49ac.
Final runtime: 43dfdb91053e4a3d232c745080ca1faaf1d70438.
The preceding 59b15c1 omitted fold-map copy-on-write on four old-model forks
and allowed one empty source ID; do not attribute its measurements to this fix.

What survives a navigation event: source ordinal + metadata index per listed
row, group headers without rows, band starts, base narrow-line offsets, first
position by identity, sparse tree/search/toggle fields and duplicate-name
suffix strings. No second array of full session view records, rectangular hit
targets, complete list entries, styles or preview body is retained. Rendering
and hit testing use B's live viewport; timers, captures and file observations
run through C's original paths. The clock and current binding are not skipped.

Narrow prefix L(j) is computed with all active tree rows at height 1. For a
selected active item at slot k the actual prefix is L(j)+[j>k], including the
EOF sentinel. Other ordinary rows are 2 high; headers and toggles are 1.
Split mode always uses one line per slot. Base groups have no retained
selection: keeping a baseline-visible row cannot expose a hidden ancestor or
cluster. A nonvisible keep ID builds a separate exact-ID shape.

Each accepted roster owns its own slice and generation. Error marking, pin,
archive, unarchive and delete detach before writing; folding also uses
copy-on-write. Filter, filtered-content identity, archive/flat mode, fold maps,
profile labels and row ownership guard reuse. Ambiguous, empty or reserved
record IDs and custom groupers use the uncached B path. Duplicate/long names,
many fold keys, forced hidden selections and frequent roster churn can make
cold rebuilding more expensive than a warm scroll; test these separately.
The initial canonical grouping remains O(roster), not viewport-only on misses.

CNB uses actual PTY viewport, correct-preview and external-change
evidence alongside existing B/C and independent contracts. Additional Go
properties: TestStructureGeometryAndKeepProperty (seed 2026121038),
TestStructureSnapshotForksAndInvalidation and TestStructureOldModelFoldsRemainImmutable.
The first checks every cursor/slot at both widths against the old materializer;
the others exercise equal-length sibling observations, real error and late
events, selection/focus, duplicate/empty identity and immutable fold forks.
No test/build/profile/formal invocation or performance measurement ran on Mac.
