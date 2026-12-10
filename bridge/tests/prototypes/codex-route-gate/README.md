
# Codex → Harbor-gated route adapter feasibility

This isolated development experiment is not an enabled Harbor feature or a
replacement for either client's product lifecycle. It uses the real pinned
Codex 0.175.0 TUI and native private App Servers; no patched Codex binary,
real accounts, or external model inference are needed. The two qualified
Astra models are two distinct synthetic loopback receivers, one Magpie.

## Where the authority lives

- `probe.py` records the official native UDS RPC stream without storing body
  contents. The standalone `/model` operation emits
  `thread/settings/update` with a top-level model and thread ID before any
  new prompt. A same-connection success is a real control receipt. A nested
  collaboration mode or a model slug in inference data is not such a receipt.
- One actual TUI connection can create a primary and a helper thread. Neither
  first `thread/start`, general `thread/read` visibility, exact user text
  anywhere in an auxiliary request, nor a rendered model label proves the
  mounted primary. The fixture explicitly supplies the verified primary
  ID by correlating a separately witnessed interactive first turn with
  its own known challenge. **The fixture does not implement production
  Herdr/main-pane mount authority.**
- Application-owned route state is per window, explicitly commits after an
  attributed request/reply and before releasing the reply/next egress, and
  carries a reviewed destination binding across cold reopen. The adapter
  refuses the stock remote TUI shared `config/batchWrite` default mutation
  (not a fake success) and has a separate private audited route record.
  The TUI's initial harmless screen-reader detection stamp is excluded from
  before/after comparison by letting both panes warm first.
- The live data leg validates the actual owned native App Server's loopback
  TCP inode and process birth evidence and requires a private per-run
  synthetic credential. Each data request then executes the exact
  `routeguard.Authorize` and `routeguard.PinModel` Go implementations
  also called by the modified Claude Messages/count relay. The shared
  primitive admits a frozen window/run/native/epoch committed selector
  against current owned evidence and a catalogue operation receipt, then
  pins the only top-level model without trusting the body hint. The adapter
  still owns the Codex-specific native control and lifecycle.
- The Magpie overlay is additive on the pinned `bd44abb` strict boundary.
  Its versioned native Responses endpoint verifies a separate operation
  receipt against the current exact provider/model origin/key and routes to
  that one destination without the ordinary gateway fallback. It is **not**
  applied by the normal distribution recipe or advertised by stock bd44abb.
- HTTP Responses SSE only, declared up front. Upgrades get 426, not a
  transparent transfer; provider-owned continuation IDs are rejected.
  Native Codex can use warm WebSockets/incremental IDs with other
  configurations. This experiment does not prove warm WS handover or attempt
  unsupported fallback. No Mac runtime, long active-switch latency, or arbitrary
  tools/provider compatibility is claimed. An old request already accepted
  by its supplier cannot be recalled. The prototype holds the lock through
  initial upstream response headers; this is a narrow correctness fence,
  not an approved latency or cancellation design.

## Tests and reproduction pins

Start from Harbor `f067d15b4aad8a6f34eda63d19359317509fea3c` and source-locked
Magpie `58cf2ad413d0175810629dd20127361e5277582c` plus the seven overlays in
that Harbor revision's distribution recipe (`bd44abb` strict count
baseline), then the extra local `magpie-responses-experimental.patch`.
The isolated coordinator and data wrapper are `policy.py` and
`adapter-lab.py`. `cmd/codex-route-fixture` is a lab-only Go executable,
not a user command. Codex binary SHA256:
`fa832e9d70ff4dd36ae29ac1fa3bfa58f37d4a54e5c0ebfa7b05829bdadf28b0`.
Only run under the short-HOME, unused-UID, loopback-seccomp fixture on CNB.
There is no configured user account on that path.
