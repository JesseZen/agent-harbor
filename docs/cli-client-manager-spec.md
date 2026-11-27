# CLI Client Manager Specification

**Status:** Active (2026-11-27)

## 1. Purpose & Non-Goals

Agent Harbor launches and coordinates multiple AI coding CLIs (`codex`, `claude`, `pi`, `gemini`, `opencode`) locally and over SSH. Because Harbor suppresses client startup update nags (such as Codex's `check_for_update_on_startup=false`) and depends on specific executable formats and capabilities, users need one reliable place to see what is installed, whether it is compatible, whether a newer version is available, and how to install or update it.

### Goals
1. **Zero-maintenance generic discovery & auto-inference**: Auto-discover clients from Codex + a small declarative spec table (`claude`, `pi`, `gemini`, `opencode`) + Herdr's `integration.list` (`agy`, etc.) + user-registered entries in `cli-clients.json`, and auto-infer install source (`custom`, `harbor-managed`, `homebrew`, `npm`, `standalone`, `system`), update command (`brew upgrade`, `npm install -g <pkg>@latest`, or native self-update), and npm latest-version checks directly from the executable's filesystem layout without adding per-CLI Go adapter code.
2. **Non-intrusive update awareness**: Asynchronously check upstream `latest` channels with local TTL caching, surface clear update availability, and never silently auto-update.
3. **Background Herdr tab updates with live progress & logs**:
   - Confirming an update launches it inside a non-focused **background Herdr tab** (with an in-process cancellable fallback outside Herdr) and opens a **Live Progress** screen (`cli-updating`) streaming download/command progress and logs.
   - Pressing `Esc` returns immediately to `CLI clients` while the update keeps running in the background; `f` focuses the background tab; `x` cleanly terminates the child process group (`SIGTERM`→`SIGKILL`).
   - Background tabs close automatically ~1.5s after success and stay open on failure for inspection.
   - Only **Codex** retains a Harbor-managed verified tarball download/extract/import path (needed for native/npm payload validation, `app-server`/`--remote`/`--no-daemon` capability probes, and offline SSH `remote-ssh-tui` deployment).
4. **Power-user escape hatch**: Respect symlinks on `PATH` and allow an explicit per-CLI **Custom executable path** override in private Harbor state (which also supports registering any arbitrary CLI name such as `t3code`).
5. **Zero disruption to running sessions**: Updating a CLI never kills or restarts active Herdr panes; future launches pick up the new binary.

### Non-Goals
- Multi-version archive storage, version-picker lists, or in-app downgrade workflows (upstream CLIs perform one-way state/SQLite/transcript migrations and frequently change historical asset layouts).
- Mutating user Profile data, SQLite databases, transcripts, or authentication state during CLI updates.
- Requiring Node.js, Python, or third-party tool managers (`mise`, `aqua`) on the host or remote server.

---

## 2. Architecture

### 2.1 Zero-Maintenance Generic Engine + Thin Codex Adapter (`bridge/cli_manager.go`)

Harbor uses **one generic auto-inference engine (`genericCLIAdapter`)** plus **one thin Codex special adapter (`codexCLIAdapter`)**:

- **Dynamic client discovery (`discoverCLIAdapters`)** merges:
  1. `codexCLIAdapter` (always first — needs native Mach-O/ELF & `@openai/codex` payload extraction, `app-server`/`--remote`/`--no-daemon` capability probes, and Harbor-managed cross-platform tarball install for offline SSH deployment).
  2. Small declarative `builtinCLIClientSpecs` table (`claude`, `pi`, `gemini`, `opencode`) — data-only metadata (display name, optional self-update subcommand, optional latest URL or migration warning).
  3. Herdr's `integration.list` — automatically surfaces additional Herdr-supported CLIs (such as `agy`) with zero code changes in Harbor.
  4. User-registered clients in `<bridgeHome>/cli-clients.json` (e.g. via `agent-harbor cli set-path t3code /path/to/t3code`).
- **Filesystem auto-inference (`inferInstallMeta`)** derives source, update command, and latest-version lookup automatically from the resolved executable path:
  - `/Cellar/<formula>/` → `homebrew` (`brew upgrade <formula>`)
  - `/Caskroom/<cask>/` → `homebrew` (`brew upgrade --cask <cask>`)
  - `/node_modules/` → reads nearest `package.json` `name` → `npm` (`npm install -g <pkg>@latest` + npm registry `latest` check)
  - Standalone/system → declarative `SelfUpdateCmd` when known (`claude update`, `pi update`, `opencode upgrade`).

| ID | Display Name | Adapter | Managed Tarball | Update Method | Notes |
| --- | --- | --- | --- | --- | --- |
| `codex` | Codex | `codexCLIAdapter` | Yes (`codex-package-<target>.tar.gz` + `SHA256SUMS`) | Source-matched (`brew`/`npm`) or Harbor-managed toggle | Probes `app-server`, `--remote`, `--no-daemon`; cross-platform SSH download/import |
| `claude` | Claude Code | `genericCLIAdapter` | No | `claude update` / inferred `brew` / `npm` | Recommends `DISABLE_AUTOUPDATER=1` / `DISABLE_UPDATES=1` |
| `pi` | Pi | `genericCLIAdapter` | No | `pi update` / inferred `npm` | Warns on deprecated `@mariozechner/pi-coding-agent` |
| `gemini` | Gemini CLI | `genericCLIAdapter` | No | Inferred `brew` / `npm` (`@google/gemini-cli`) | Auto-inferred from Cellar/node_modules |
| `opencode` | OpenCode | `genericCLIAdapter` | No | `opencode upgrade` / inferred `brew` / `npm` | Distinguishes V1 (`1.x`) vs V2 (`2.x`); warns before V1→V2 migration |
| `<herdr / custom>` | Dynamic (e.g. `agy`, `t3code`) | `genericCLIAdapter` | No | Auto-inferred `brew` / `npm` | Zero Go code required |

### 2.2 Resolution Precedence

For any CLI client (and specifically unified for Codex across `onboarding.go`, `launch.go`, `profile_accounts.go`, `codex_config_rpc.go`, `extensions_codex.go`, `app_service.go`, and `remote_server.go`):

1. **Custom path override** (`<bridgeHome>/cli-clients.json`, mode `0600`):
   - If configured, Harbor validates and uses that exact path.
   - Fails closed if the configured custom path is missing or invalid (never silently substitutes a different executable).
2. **Harbor-managed binary** (`<bridgeHome>/cli-bin/<id>/current/<bin>`):
   - Used when `<id>` is marked `managed: true` in `cli-clients.json`, or as fallback when no valid executable exists on `PATH`.
   - Canonical executable name (`codex`, `claude`, etc.) is preserved inside the versioned directory so Herdr process recognition remains intact.
3. **System `PATH`** (from the target environment's `PATH`):
   - Resolves symlinks and detects install source (`homebrew`, `npm`, `standalone`, `system`).
   - For Codex, reuses the strict native binary / official `@openai/codex` npm payload resolver (`resolveNativeCodex`) without executing untrusted wrappers.

During `launch.go`, the resolved executable path is captured once and reused for TUI launch, owned App Server startup, options probing, and `CLIVersion` recording.

### 2.3 Capability & Compatibility Judgment

Each probed client reports a structured compatibility verdict:

- `compatible` — installed, validated executable, and meets Harbor's required capabilities.
- `limited` — installed and runnable, but missing optional or recommended capabilities (for example, an older Codex binary lacking `app-server --listen` or `--remote`, or Pi installed from the deprecated npm scope, or OpenCode V1).
- `unsupported` — executable found (or custom path set), but rejected (for example, an unknown shell/JS wrapper named `codex` or non-executable file).
- `missing` — no installation found.

For **Codex**, capability probing checks:
- Valid native executable (ELF / Mach-O magic, regular executable file) or official `@openai/codex` npm native binary.
- Semver parsed from `codex --version` (`codex-cli X.Y.Z`).
- Help flag probes (cached per `(resolved_path, size, mtime_ns)` in memory):
  - `codex --help` includes `--remote` and `--no-daemon`
  - `codex app-server --help` succeeds and includes `--listen`
- If `app-server` or `--remote` is missing, status is `limited` with an explicit warning explaining that live account switching / remote App Server features are unavailable.

### 2.4 Update Checking & Caching

- Upstream checks run asynchronously with bounded timeouts (default 6s per request) and never block UI rendering or session launches.
- Results are cached in `<bridgeHome>/cli-update-cache.json` (mode `0600`) with a 6-hour TTL per client.
- Semver comparison determines `update_available` (`latest > current`, ignoring pre-release channels unless the user is already on a pre-release).
- Explicit `Check updates` (`c` in TUI or `cli check` / `cli status --check`) bypasses the TTL cache.
- Endpoint base URLs support environment overrides for isolated tests (`AGENT_HARBOR_CODEX_RELEASE_BASE`, `AGENT_HARBOR_CLAUDE_CDN_BASE`, `AGENT_HARBOR_NPM_REGISTRY_BASE`, `AGENT_HARBOR_PI_RELEASE_BASE`).

### 2.5 Storage Layout

- **Workspace private state (`<bridgeHome>`, mode `0700`)**:
  - `cli-clients.json` (`0600`): per-client custom path override and managed installation metadata (`managed`, `custom_path`, `installed_version`, `sha256`, `updated_at`).
  - `cli-update-cache.json` (`0600`): cached latest-version lookups with timestamps.
  - `cli-bin/<id>/current/<bin>` & optional `cli-bin/<id>/previous/<bin>`: single Harbor-managed copy plus single previous backup created during atomic replacement.
- **Reusable download cache (`${XDG_CACHE_HOME:-~/.cache}/agent-harbor/cli-packages/<id>/<version>/<os>-<arch>/`)**:
  - Holds verified downloaded archives/binaries (including cross-platform artifacts downloaded on a laptop for SSH upload).

### 2.6 Safe Install, Background Execution & Update Mechanics

- **Harbor-managed install/update (`codex`)**:
  1. Resolve latest version and platform asset for `(targetOS, targetArch)`.
  2. Download checksum manifest (`codex-package_SHA256SUMS`) and tarball into the download cache while emitting live byte/speed progress (`cliDownloadProgress`).
  3. Verify SHA-256 against the manifest before copying into a private verified snapshot.
  4. Extract `codex-package-*.tar.gz` using Go root-confined extraction (`os.OpenRoot`), rejecting path traversal (`..`), absolute paths, device nodes, and symlinks escaping the extraction root.
  5. Verify the staged binary is a valid native executable for the host (when installing locally) and passes `--version`.
  6. Atomically swap `releases/<token>/` → `current` (moving existing `current` → `previous` and rolling back on failure), hold `.inuse.lock` across active sessions so running binaries are never pruned, and record metadata in `cli-clients.json`.
- **Source-matched system update (`homebrew`, `npm`, `standalone`)**:
  - Harbor displays the exact command (e.g. `brew upgrade --cask codex`, `npm install -g @openai/codex@latest`, `claude update`, `pi update`, `opencode upgrade`) in a confirmation view and runs it only when the user explicitly confirms (`Enter` in TUI or `--yes` in CLI), re-verifying the reviewed plan immediately before execution.
- **Background Herdr tab job runner (`bridge/cli_jobs.go`)**:
  - Inside a managed Herdr workspace, confirming an update opens a non-focused background Herdr tab (`herdr tab create --no-focus`) running `agent-harbor cli _run-job <client> <jobID> --state <root>` and writes live progress + streaming log tail (`\r` / `\n`) to `<bridgeHome>/cli-jobs/<client>.json`.
  - Pressing `Esc` on the live progress screen returns to `CLI clients` (and even closing Harbor popup is safe) while the background tab continues; `f` focuses the tab (`herdr tab focus`); `x` terminates both runner and child process groups (`SIGTERM`→`SIGKILL`) and closes the tab.
  - On success, the background tab closes automatically after ~1.5s; on failure, the tab remains open so the user can inspect full output.
  - Running panes are never signalled or restarted.

---

## 3. CLI Subcommands (Shared by Humans, Scripts & `remote-ssh-tui`)

```text
agent-harbor cli status [CLIENT] [--state /abs/state] [--check] [--json]
agent-harbor cli probe [CLIENT] [--state /abs/state] [--json]
agent-harbor cli check [CLIENT] [--state /abs/state] [--json]
agent-harbor cli install CLIENT [--state /abs/state] [--os OS] [--arch ARCH] [--download-only] [--from-archive PATH --sha256 HEX] [--json]
agent-harbor cli update CLIENT [--state /abs/state] [--managed] [--yes] [--json]
agent-harbor cli set-path CLIENT PATH [--state /abs/state] [--json]
agent-harbor cli clear-path CLIENT [--state /abs/state] [--json]
```

### Stable JSON Schema (`cliStatus`)

```json
{
  "id": "codex",
  "name": "Codex",
  "installed": true,
  "source": "npm",
  "path": "/usr/local/bin/codex",
  "resolved_path": "/usr/local/lib/node_modules/@openai/codex-darwin-arm64/vendor/aarch64-apple-darwin/bin/codex",
  "custom_path": "",
  "version": "0.172.0",
  "raw_version": "codex-cli 0.172.0",
  "sha256": "...",
  "compatibility": "compatible",
  "capabilities": {
    "app_server": true,
    "remote_socket": true,
    "no_daemon": true
  },
  "latest_version": "0.174.0",
  "update_available": true,
  "checked_at": "2026-11-27T04:40:00Z",
  "update_command": "npm install -g @openai/codex@latest",
  "can_manage_install": true,
  "warning": "",
  "error": ""
}
```

### Integration Contract with `remote-ssh-tui`

1. **Before Harbor exists on the remote host**: SSH preflight runs a lightweight shell check for OS/arch and ambient `PATH` hints.
2. **Once Harbor is present (reused or freshly installed)**: `remote-ssh-tui` invokes `<remote-harbor> cli probe codex --json` to get the authoritative compatibility verdict (covering custom paths, Harbor-managed copies, official npm payloads, and capability flags).
3. **If remote Codex is missing or incompatible**: `remote-ssh-tui` offers either:
   - Remote install: `<remote-harbor> cli install codex --json`
   - Local-download + SSH-upload (for offline servers): local `cliDownloadPackage(ctx, "codex", remoteOS, remoteArch)` → stream verified tarball over SSH into remote Harbor's managed `cli-bin/codex/current/`.

---

## 4. TUI Design (`Settings → Environment & Profiles → CLI clients`)

Follows [docs/agents/tui.md](agents/tui.md) strictly: dark gray surface, Harbor semantic palette, `uiPage` + `dockFooter` + `shortcutBar`, single vertical divider `│` (no nested boxes), keyboard-first with mouse acceleration, `NO_COLOR` & `AGENT_HARBOR_ASCII=1` safe.

### 4.1 Entry Point in Settings
- Top-level navigation stays **5 tabs** (`🚢 Sessions · 🧩 Extensions · 🐦 Connections · 👤 Accounts · ⚙ Settings`).
- Under `Settings → Environment & Profiles`:
  1. `Profiles & environments` (first item, unchanged)
  2. `CLI clients` (new second item, value shows concise summary such as `Codex 0.172.0 · 2 installed` or `Codex 0.172.0 · 1 update`)
- Pressing `Enter` (or double-clicking) opens `⚓ Harbor › CLI clients`. Pressing `Esc` returns to `Settings` with cursor preserved on `CLI clients`.

### 4.2 Wide Layout (`width >= 90` and body `>= 10` rows)

```text
 ⚓ Harbor › CLI clients
 CLI clients (5)                         │ Codex · ● Compatible
 > ● Codex        0.172.0  ↑ 0.174.0     │ Status        Compatible · Update available
   ● Claude Code  2.1.331                │ Version       0.172.0 (latest 0.174.0)
   ○ Pi           Not installed          │ Source        npm (@openai/codex)
   ○ Gemini CLI   Not installed          │ Executable    /usr/local/bin/codex
   ○ OpenCode     Not installed          │ Capabilities  app-server · --remote · --no-daemon
                                         │ Update cmd    npm install -g @openai/codex@latest
                                         │
                                         │ Running sessions keep their current binary.
 ↵ Details  u Update  c Check updates  p Set path  r Refresh  ⎋ Back  ? Help
```

### 4.3 Floor Layout (`60×24` / `< 90` columns)

```text
 ⚓ Harbor › CLI clients
 > ● Codex       0.172.0  ↑ 0.174.0
   ● Claude Code 2.1.331
   ○ Pi          Not installed
   ○ Gemini CLI  Not installed
   ○ OpenCode    Not installed

 Codex · npm · Update 0.174.0 available
 ↵ Details  u Update  c Check  p Path  ⎋ Back  ...
```

### 4.4 Sub-views & Keymap
- `↑↓` / `j k`: Move selection (mouse click focuses; clicking focused row triggers `Enter`).
- `Enter` / `i`: Open full **Details** document (resolved path, symlink target, SHA-256, raw version, capability flags, custom path, check timestamp, warnings/errors).
- `u`: Open explicit **Update / Install confirmation** view (or jump straight to **Live Progress** if that client is already updating).
  - Shows current → target version, method/command, background-tab behavior, and non-disruption note.
  - For Codex, `m` toggles between updating the system source and installing a Harbor-managed verified tarball.
  - `Enter` starts the background update job and opens the **Live Progress** screen (`cli-updating`) showing real-time download progress/steps or streaming command output; `Esc` on the progress screen returns to `CLI clients` while the update keeps running in the background tab (`f` focuses the tab, `x` cancels cleanly).
- `f`: Focus the active (or failed, kept-open) background Herdr update tab for the selected client.
- `p`: Open **Set custom executable path** editor (`textEntry` box). Submitting an empty string clears the override back to automatic discovery.
- `x`: Cancel a running background update for the selected client, or clear a custom path override when idle.
- `c`: Force remote update check across all clients (async, generation-guarded).
- `r`: Re-probe local binaries immediately.
- `?`: Open contextual keyboard help table.
- `Esc`: Close sub-view or return to `Settings`.
