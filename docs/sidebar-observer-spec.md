# Sidebar Observer (`_sidebar-observer`)

## Goal

Surface orthogonal, read-only status signals in both the Herdr `agents` sidebar
and Agent Harbor's `ah` Sessions list without patching Herdr source code or
altering Herdr's semantic `agent_status` (`working`, `blocked`, `done`, `idle`),
notifications, or `agent wait` behavior:

1. **AGY background activity while `idle` / `done`** (`$bg`): detect active
   subagents, background tasks/processes, or scheduled timers while the main
   AGY prompt is idle.
2. **Codex context and quota warnings** (`$ctx_warn`, `$ctx_crit`,
   `$quota_warn`, `$quota_crit`): surface high context usage and low remaining
   quota directly from Harbor's existing local `codexStatusSnapshot`.

Non-goals:
- No Herdr source patches.
- No `[ui.sidebar.spaces]` workspace-level aggregation.
- No writes to `sessions.json`, recovery targets, or Profile state.

## Architecture

### Single-source data bus

```
Herdr [[startup]] -> agent-harbor _sidebar-observer (singleton per socket)
  ├─ agent.list -> live panes + statuses
  ├─ AGY (idle/done): pane.read(source="detection") -> parseAGYBackgroundActivity -> $bg
  ├─ Codex (live): read local codexStatusSnapshot -> evalCodexSidebarWarnings -> $ctx_*/$quota_*
  └─ pane.report_metadata (source="agent-harbor:sidebar", ttl_ms=15000)
        ├─ Herdr [ui.sidebar.agents] row 2 (auto-collapses when all tokens empty)
        └─ ah Sessions list (reads agent.list.tokens directly; zero extra pane.read)
```

### Herdr sidebar layout (on-demand 2nd row)

`[ui.sidebar.agents]` keeps row 1 unchanged (`state_icon`, `pane`, `agent`) and
adds a second row containing only optional observer tokens:

```toml
[ui.sidebar.agents]
row_gap = 0
rows = [
  ["state_icon", { token = "pane", fg = "#cdd6f4", bold = true, dim = false }, { token = "agent", fg = "#89b4fa", bold = false, rules = [{ equals = "claude", fg = "#fab387" }, { equals = "pi", fg = "#94e2d5" }] }],
  [{ token = "$bg", fg = "#f9e2af" }, { token = "$ctx_warn", fg = "#f9e2af" }, { token = "$ctx_crit", fg = "#f38ba8" }, { token = "$quota_warn", fg = "#f9e2af" }, { token = "$quota_crit", fg = "#f38ba8" }],
]
```

In Herdr 0.9.5, a row whose tokens all resolve to empty is automatically skipped
(`(!resolved.is_empty()).then_some(resolved)`), so normal panes keep the exact
compact 1-row height and only panes with active background work or warnings
expand an indented second row.

### Polling, TTL, and lifecycle

- **Singleton**: non-blocking `flock` on
  `<bridgeHome>/runtime/sidebar-observer-<sha256(socket + "\x00" + identity)[:12]>.lock`
  so a quickly restarted Herdr server gets a fresh lock immediately while the
  previous server's observer exits on identity mismatch.
- **Adaptive cadence**: 2.5s when at least one live `agy` or `codex` pane is
  present; backs off to 8s otherwise.
- **Metadata publish**: separate `source = "agent-harbor:sidebar"` so it never
  collides with `"agent-harbor"` connection metadata. `ttl_ms = 15000`; `seq`
  is monotonic wall-clock nanoseconds (`max(UnixNano, prev+1)`) so restarted
  observers are never discarded as stale by Herdr. Unchanged non-empty tokens
  refresh every 7.5s, while transitions and clears (`null`) are pushed
  immediately.
- **Exit**: stops cleanly on `SIGINT`/`SIGTERM` or when the Herdr socket
  disappears or changes identity.
- **Live upgrades**: `herdr-plugin.toml` declares `[[startup]]` for normal
  Herdr startup; `prepareHerdr` also starts `_sidebar-observer` detached when
  reopening/migrating an already-running workspace (only if the Harbor plugin
  is enabled and no observer holds the current server identity's lock).

### Signal rules

- **AGY `$bg`** (only when `agent_status` is `idle` or `done`):
  - Parses the bottom prompt/task/footer region of `pane.read(source="detection")`,
    ignoring transcript history above the active prompt box.
  - Detects active subagent rows (`● Agent(...)`), schedule/timer rows
    (`● Schedule(...)`), active background process/tool rows below the prompt
    box, and nonzero footer counters (`N subagent(s)`, `N agent(s)`,
    `N task(s)`, `N background task(s)`, `N process(es)`).
  - Formats compact text fitting narrow sidebars (e.g. `⧗ 1 subagent`,
    `⧗ 2 subagents`, `⧗ 1 bg task`, `⧗ 1 agent · 2 tasks`).
- **Codex warnings** (from matched session's `codexStatusSnapshot`):
  - Context (matches existing `previewCodexStatus` thresholds):
    - `>= 90%` → `ctx_crit` (`ctx 92%`)
    - `>= 75%` → `ctx_warn` (`ctx 82%`)
  - Quota (for `official` and `magpie_quota` snapshots with `Rem5h` / `Rem7d`):
    - `<= 5%` remaining → `quota_crit` (e.g. `5h 0%`)
    - `<= 20%` remaining → `quota_warn` (e.g. `5h 14%`)
- **`ah` Sessions UI**:
  - Reads `agent.list.tokens["bg"]` into `runtimeObservation.BackgroundActivity`
    (for `idle`/`done` panes).
  - Keeps primary status word (`Idle`/`Done`) unchanged; appends compact
    background or Codex warning chips on the primary line (dropping gracefully
    when narrow) and adds a `Background: ...` line in the preview header.
