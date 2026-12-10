# Sessions performance regression gate (2026-12-10)

Base: `33f9fe966b86637d8701d0814ae08564ad0b02ef`. These are portable acceptance tests, not performance measurements. Apply only the verification commit to each candidate before running; log which product tree was tested. They use synthetic session records, no Codex account or model traffic.

## Repeat on the CNB test host

```sh
python3 -I -B bridge/tests/formal/sessions_perf_contract.py > /tmp/sessions-model.json
sha256sum /tmp/sessions-model.json
(cd bridge && go test -race -count=2 -run '^TestPerfContract' .)
(cd bridge && go test -run 'TestRefreshRetainsStableSelectionAndReview|TestRefreshRejectsLateReply|TestVanishedSelection|TestSessionHierarchyRefreshPreservesSelectedDescendant|TestPreviewGenerationAndNarrowLayout|TestSessionsScrollRailBreathingGapAndWheelClamp|TestSessionsContentSearchMixedMouseFrames|TestHarborStopAndRemovePreservesOriginalNeighborAcrossMidStopRefresh' .)
```

The standard-library Python finite checker exhausts 24,608 layout configurations (one to three flat/tree/toggle rows; headers at all adjacent boundaries; narrow/wide, heights 1–4, all enumerated cursor/pin positions). A physical cell strip is the reference, not the prefix-end/binary-search index. The controller explores all reachable action prefixes through four observations (435 states, 2,379 edges, two IDs); a third projection checks 128 clock/visibility inputs. Each of 15 separately weakened rules yields a concrete counterexample. The output, including trailing newline, is SHA-256 `95915cf0dfbf7157a49eb361416b8bc8334c059d8c9b2787b0ab82553dee4f93` on Mac arm64/Python 3.15.0. This is not an unbounded proof, a proof of the Go implementation or proof of concurrent scheduling and cache data-race freedom.

The production properties check actual `Update`, `View`, Sessions hit maps, preview targets and fresh owned session records. A slow test-only cell strip uses the authoritative grouping/search projection as input; it does not independently verify the tree-building algorithm. At a generic point on each viewport line it compares the ID hit to the displayed logical cell; exact fold-control boundaries remain covered by existing tests. Cold-frame equivalence includes text bytes and row hits, not a digest or pointer comparison. Interactive fixtures do not execute asynchronous model requests or renderer animation timers.

## Scoped history and coverage

Representative fixes found via `git log -- <Sessions UI, preview, refresh and mouse tests>`, not every bug in the repository:

| Commit | Regression family | Gate and limits |
|---|---|---|
| `04d4b1a`, `9bf4af0`, `ccde3ae` | Late list results; stale live-state; lost selected or reviewed identity | `TestPerfContractPublication` varies order, late generations, disappearance, failure and explicit recovery. `TestRefreshSingleFlightAndExitCancellation` and `TestRefreshRetainsStableSelectionAndReview` separately cover cancellation and review UI. No proof of external process identity. |
| `7a2e4a2`, `9904670` | Stale preview generation; tree/selection-dependent row height; wrong collapse/expand position | `TestPerfContractVisibleCells`, `TestPerfContractPublication`, and `TestSessionHierarchyRefreshPreservesSelectedDescendant`. Real terminal I/O, arbitrary forest depth, duplicate IDs and cycle normalization are outside this oracle; keep tree and preview integration suites. |
| `52de618`, `2ba5bbd` | Wheel versus selection, scroll/hit extents, original stop/remove neighbor | Visible-cell/selection properties plus `TestSessionsScrollRailBreathingGapAndWheelClamp` and `TestHarborStopAndRemovePreservesOriginalNeighborAcrossMidStopRefresh`. Choosing the reviewed neighbor after explicit stop/remove is not the rule for a background disappearance; do not conflate them. Popup-edge coordinates and destructive workflows keep their targeted tests. |
| `4d2ec4e`, `282da0e` | Search/mouse burst interaction, failed frame/cache invalidation | Cold/warm frame checks, wheel vs keyboard and late ABA receipts; retain `TestSessionsContentSearchMixedMouseFrames` / `TestMouseSessionsPreviewCacheTracksRenderedFrame`. This does not establish burst coalescing liveness or a latency SLA. |

Do not claim whole-history conversion, zero-allocation or a particular speedup from these checks. Use same-host controlled timing and memory measurements on baseline and candidate. Re-run the existing P3 model/test gate separately; the Sessions projections do not replace authentication or kernel ownership verification.
