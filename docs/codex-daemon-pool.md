# Experimental Codex daemon pooling

The normal launch still opens one official App Server per eligible Codex window.
On **Linux**, set `AGENT_HARBOR_EXPERIMENTAL_CODEX_DAEMON_POOL=1` in the environment
that starts the Harbor workspace to opt into sharing for *compatible* runs.
Unset it and reopen a window for the normal private topology. Existing windows
are never migrated, and Harbor does not silently resume or replace a disconnected TUI.

Sharing is deliberately narrow:

- Same bound, isolated Native Codex Profile, same physical project directory,
  Codex/SQLite directories, native executable content and identity, effective
  configuration and requirements, ordered flags, route, and daemon environment.
  Different projects do not share in this release, even if their visible flags agree.
  This comparison is conservative: on a fresh 0.174.0 Profile we observed the
  first TUI persist its screen-reader-detection setting. The next window got a
  different bucket because the effective configuration really had changed;
  subsequent equivalent launches shared. Harbor does not alter the setting.
- Effective `features.hooks=false` must be explicit; a configured notify, hook,
  plugin or MCP integration keeps its run private. Per-window Harbor status lines,
  Magpie and reviewed `resume --wait` always take the private path and explain why.
  Do not disable hooks that you rely on to make a session eligible. Pool members
  do not export one window's `HERDR_*` or `AH_SESSION_*` variables to a shared daemon.
- An explicitly requested pool that cannot establish ownership or configuration
  fails rather than pretending that pooling worked. macOS does not yet have the
  qualified native lifecycle and executable checks; explicit opt-in fails there.
  Leave the flag unset for its normal private behavior.

A runner holds a generation lease and a separate native client connection. Its
private socket accepts a WebSocket upgrade only from that run's kernel-identified
Codex TUI; the backend must be the live, pinned executable for that generation.
Harbor does not parse or record the turn stream. For grouped switches, Harbor
checks the complete live membership, rechecks per-pane native idle/foreground
ownership, reloads at most once per eligible bucket, then checks again. A single
successful RPC is not success for an unverified pane. An expired or ambiguous
credential cannot be fanned out to other daemons on the strength of an RPC alone.

Losing a TUI detaches that run without terminating peers. Losing a shared
daemon disconnects that **entire bucket**. Other buckets are independent.
Inspect the session and explicitly resume its saved Conversation; if the
identity is unclear, do not substitute a different thread. A shared daemon's
ability to read an idle UUID is not evidence that a particular pane mounted it.
Reviewed wait therefore stays private; this does **not** implement pooled B1.

## Evidence and scope

The [finite model](../bridge/tests/formal/README.md) and
`go test -run 'TestP3|FuzzP3'` (from the Go module) cover different things:
the former checks bounded abstract states; the latter exercises production code
against real OS primitives and synthetic peers. Neither alone proves the native
end-to-end user interaction or justifies a whole-product speed claim. Key probing
and hashing add launch work. For a switch across N windows and B eligible buckets,
the upper bound is B auth reloads; fresh ownership checks still require work per
window. Performance gains depend on how many windows qualify for the same bucket.
