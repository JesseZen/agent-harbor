# Native model selection: exact-route acceptance

The tests are included on this candidate. From the `bridge` module run `go test -race -tags routeguard_acceptance -run '^TestRouteGuardIndependent' ./` on Linux; no overlay or historical cherry-pick is needed. Commands further below document earlier independently audited revisions.

This is a **specification and mutation check**, not a proof about either CLI,
Magpie, TCP, or this repository's implementation.

* Scope: one registered gateway and two concrete providers exposing the same
  display/model name. The canonical route identifies the provider **and** model;
  no suffix lookup, groups, inferred aliases, fallback, or third-party defaults.
  Both windows start on A; only one window is switched. Roles may be relabelled.
* A positive acknowledgement is a synchronization point: the current owner
  explicitly selected this route and the committed session record and active
  data-plane route agree. In-between/ambiguous/new-owner cases fail closed until
  resolved, not “Claude probably changed.” A rejected operation must not be
  presented as a successful switch. A receipt may be lost after durable commit.
  That is an **unknown** outcome requiring fresh reconciliation, not permission
  to continue on the old provider.
* Every fresh content-bearing request (not just the foreground turn) uses the
  owning window's committed route or is rejected before upstream disclosure.
  A retry admitted earlier may finish on its old route with the **same sealed
  bytes**; it may not reread a growing transcript. Switching to a new provider
  can legitimately send historical context there. Do not claim a marker stays
  forever on one provider across later intentional selections.
* A healthy supported foreground request must actually arrive at its chosen
  endpoint. “Both old and new got nothing” is not a pass. Stop/reopen must restore
  the exact choice for this same session without rewriting the sibling/global
  default.
* A retained/failing gateway can internally route, fall back, or emit its own
  content-bearing requests. Rewriting an inbound JSON model, using one port,
  or observing an HTTP 200 does not establish the physical upstream destination.

## Executable finite specification

Run `python3 tests/formal/claude_route_cutover.py` from the bridge module. The
control projection bounds two callback slots, two owners (one peer), two run
identities and three increments of the route generation. The data projection
bounds two windows, two same-name routes, one captured transfer, one opaque new
marker per window, two route changes (A/B/A) and open/switching/uncertain phases.
The independent registry projection enumerates the two concrete bindings,
ambiguous and non-concrete rows, and trust of the serving instance. The catalog
assumes binding facts are **supplied by something trustworthy**: it does not
conjure a pinning capability in Magpie.

Each projection runs to a fixed point under those bounds. The mutated
implementations have witnesses (the program prints the traces); examples
include stale ABA compare-by-name, ack-before-save, capture on one run then
publish on another, global sibling route, stale auxiliary stream, background
count request, failover, forgetful restore and an old retry reading a new nonce.
The projections are factored, not a single exhaustive product and not unbounded
liveness/network/crash reasoning.

## Real-client falsification

1. Use no account/keys/paid models. Run the production binary and real gateway
   against two loopback-only recording upstreams with the same fake model name,
   accounts/telemetry disabled. Capture all methods/streams and compressed or
   enveloped bodies if supported; record only booleans/counts in receipts.
2. Introduce an unpredictable marker **only after** a verified user-facing
   switch acknowledgement. Observe the raw request body at **both** physical
   endpoints. Require the marked foreground request at the selected endpoint
   and zero requests of **any** type containing it at the old endpoint. An
   ambiguous auxiliary request counts just as much as the foreground turn.
   Do not rely on a model field, session DB, hook receipt, request count without
   content, quiet time alone or successful response as a substitute.
3. Run the reverse direction with a different marker, after quiescing before
   the return switch (or account for later re-authorized conversation history).
   Send independent markers to a sibling; inspect its own route and avoid
   treating replayed history as fresh.
4. Exercise pre-admitted immutable retry vs partially read/growing body,
   failed/cancelled choice, stale-owner/ABA and an unavailable chosen provider.
   Keep all trace files synthetic and label any test injected at an internal seam.
5. Fully stop and start a new Harbor process/run; observe where a fresh marker
   and expected resumed context land for each window. Compare shared defaults.
   Report the exact versions, gateway capabilities, configs and observation
   window; never infer isolated *Codex* behavior from a Claude run (or vice versa).

## Pinned Harbor 78506ec: independent implementation-linked tests

Overlay the two `bridge/claude_route_guard*_acceptance_test.go` files from review
commit `c53605d` onto that exact candidate in an isolated copy, then from its bridge module
run `go test -race -tags routeguard_acceptance -run '^TestRouteGuardIndependent' -count=1 .`.
The tag keeps this independent overlay out of builds of the older A baseline.
On Linux CNB:

* All 160 valid body route/hint/order/escaped-key/stream combinations preserved
  nested model-like fields and exact large numbers. All 13 ambiguous/malformed
  fixtures were refused.
* The real socket ownership/SQLite/HTTP ingress test passed three deterministic
  interleavings. The fake next-hop saw the old fully admitted body on A and the
  fresh marked body on B. An incomplete body straddling the injected commit
  returned 409; count_tokens and the quarantined case made no next-hop request.
  This uses a real loopback handler **with an internal DB/mutex cutover seam**,
  not a real Claude, upstream provider, TLS deployment or real Magpie test.
* The old receipt-order logic committed A→B→A, then refused both an authentic
  same-source A→B and a delayed replay with the same fields that 78506ec used.
  Passing this limitation-characterization test does **not** mean the third
  native switch works. Subsequent candidates that consume an independently
  validated per-operation UUID must be tested separately.

## Repeated choices and the receipt-delivery boundary (47e8193)

Use the updated two Go overlay files from this revision, with the same command
on Harbor 47e8193. In addition to the transport tests above, the independent
implementation-linked checks exercised five alternating same-name choices with
distinct action UUIDs, and rejected reused/mismatched IDs, source changes,
stale metadata, failed/missing Pre release and overlap. The cold-restore check
rejects a changed nonsecret destination digest under the same canonical name.
This is a check of the actual publication/restore helpers, not itself a real
CLI resume test.

The Go receipt test enumerates all 2,520 interleavings of four Pre/Post pairs
with Pre before its own Post. Across the 105 schedules where Pre deliveries
are causal (a new operation follows the earlier successfully released Pre), no
older operation commits after a newer one. Without that assumption eight traces
commit backward: delivering an entire previously unseen, valid older cycle
late can look like fresh user choices. The opaque UUID is not a clock.

[Anthropic's hook reference](https://code.claude.com/docs/en/hooks#common-input-fields)
describes prompt_id as a user-input UUID, not a sequence number. A
[PreModelSwitch](https://code.claude.com/docs/en/hooks#premodelswitch-decision-control)
can block; Post runs after the native state change and cannot veto it.
[HTTP handler onFailure](https://code.claude.com/docs/en/hooks#block-the-action-when-a-hook-fails)
supports blocking on connection/HTTP/timeout errors starting in 2.1.295.
Local flushing is not a receipt at the peer. Apply the bounded results to
the authenticated synchronous-Pre workflow, not arbitrary settings, omitted
hooks, or arbitrary delivery of unseen native events. The physical origin
digest binds the reviewed URL/provider/model, not a DNS address or downstream
agent behind the selected provider.
