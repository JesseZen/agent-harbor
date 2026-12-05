# Codex, Magpie & `ah new` Launch Flags

Codex (`--client codex`, default) supports two connections inside Harbor-managed Herdr panes:

- **`--connection local` (Native)**: uses the selected Codex Profile's own `$CODEX_HOME`, login, and default model config. Do **not** pass `--model` with `--connection local`.
- **`--connection magpie` (Magpie gateway)**: routes through a verified Magpie instance for caller-only official models, provider models, routing groups, and optional Responses Lite.

## Discover gateways and models

```bash
ah profiles list
ah magpie status --json
ah models --json                         # Uses default or single verified Magpie instance
ah models --instance <INSTANCE_ID> --json
```

If there are multiple Magpie instances with no default selected, pass `--instance <INSTANCE_ID>` explicitly.

## Launch examples

### Codex on Magpie

Choose `<MODEL_ID>` from `ah models --json` (an official caller-only model such as `gpt-6.2-sol`, a provider model, or a routing group) and match any user-requested reasoning/sandbox settings:

```bash
ah new --pane --dir "$PWD" \
  --client codex \
  --name "codex-review" \
  --connection magpie \
  --model "<MODEL_ID>" \
  --reasoning high \
  --sandbox read-only \
  --approval never \
  --placement split --direction right \
  --no-focus --wait --yes --json
```

### Codex Native

Native Codex uses the selected Profile's own login and model config (omit `--model`):

```bash
ah new --pane --dir "$PWD" \
  --client codex \
  --name "codex-native" \
  --connection local \
  --reasoning high \
  --sandbox read-only \
  --approval never \
  --placement tab \
  --no-focus --wait --json
```

### Claude Code on Magpie

List deterministic API provider models for the intended gateway and select a
`<PROVIDER/MODEL>` from that result. The gateway must report
`antigravity_isolation: true` and `no_account_discovery: true` in `/api/hello`.
The Claude catalog excludes routing groups, Antigravity routes and IDs without a
provider prefix.

```bash
ah models --client claude --instance "<INSTANCE_ID>" --json
ah new --pane --dir "$PWD" \
  --client claude --profile "<PROFILE_ID>" \
  --connection magpie --instance "<INSTANCE_ID>" \
  --model "<PROVIDER/MODEL>" --yes --wait --json
```

Harbor passes a private per-session `--settings` file for the selected gateway
and model. Claude subscription sign-in uses Native (`--connection local`),
with `/login` inside the Claude session. Shared Claude Profiles without the
Herdr hook need `--recovery-setup prepare|skip`.

## Common flags for `ah new`

- `--dir PATH`: working directory for the session (required).
- `--client KIND`: canonical client kind discovered by Herdr (`codex`, `agy`, `claude`, `pi`, `opencode`, …; default `codex`).
- `--connection local|magpie`: native client config (default) or Magpie gateway (`codex` and `claude`).
- `--name NAME`: session and pane name (also sets the tab name when `--placement tab`).
- `--role ROLE`: optional short subagent role label shown as `@role` in the Sessions tree (1–16 non-whitespace chars, e.g. `audit`, `api`, `research`).
- `--standalone` / `--parent SESSION_ID`: `ah new` run inside a managed Harbor session automatically links the new session under the calling session (`parent_session_id` / `root_session_id` in `ah sessions --json`); pass `--standalone` to create an unrelated top-level session or `--parent` to override.
- `--profile ID`: explicit Profile ID (defaults depend on the client and current Profile).
- `--recovery-setup prepare|skip`: required non-interactively if the target existing Codex Profile (or an isolated Profile with `hooks=false`) or a shared AGY or Claude environment needs Herdr hook preparation. AGY and Claude hook setup uses Python 3. Claude prepares eligible isolated Profiles automatically.
- `--pane`: open inside the running managed Herdr workspace instead of taking over the current terminal.
- `--placement tab|split`: `tab` (new tab) or `split` (split current/target pane).
- `--direction right|down`: split direction (with `--placement split`).
- `--target-pane PANE_ID`: pane to split (defaults to `$HERDR_PANE_ID` when inside managed Herdr).
- `--no-focus`: keep the user's current focus unchanged.
- `--wait` / `--wait-timeout 30s`: wait until Herdr observes the agent ready (`idle`/`done` with launch complete) or `blocked`.
- `--yes`: acknowledge Magpie auxiliary-routing disclosure non-interactively (`--connection magpie`).
- `--json`: emit a single JSON object containing `session_id`, `pane_id`, `tab_id`, `herdr_bin`, `ready`, `interactive_ready`, plus `agent_status` (when `--wait` is used), `warning` (when blocked), and saved launch overrides.

## Codex-specific flags (`--client codex`)

- `--instance ID`: Magpie instance ID (with `--connection magpie`; optional when default or single verified instance).
- `--model ID`: Magpie model or routing group ID (`--connection magpie` only).
- `--responses-format FORMAT`: `automatic` (default, uses Responses Lite when advertised), `responses`, or `responses-lite` (`--connection magpie` only).
- `--reasoning LEVEL` (alias `--effort`): `none`, `minimal`, `low`, `medium`, `high`, `xhigh`, `max`, or `ultra`.
- `--sandbox MODE`: `read-only`, `workspace-write`, or `danger-full-access`. Note: in a linked `git worktree`, `workspace-write` keeps `.git/worktrees/<name>` read-only (blocking `git commit`) and blocks loopback TCP `bind()` (`httptest.NewServer`); use `danger-full-access` when authorized for unattended worktree writers, or have the orchestrator commit verified edits from outside.
- `--approval POLICY`: `on-request` or `never`.
- `--service-tier TIER`: `fast`, `flex`, or `ultrafast`.
- `--context-window TOKENS`: positive integer token count (e.g. `300000`, `500000`).
- `--auto-compact TOKENS`: positive integer token count (e.g. `272000`, `450000`).
- `--post-turn-compact PERCENT`: integer `0`–`100`.
- `--add-dir PATH`: repeatable absolute writable directory (requires `workspace-write` sandbox).
- `--status-line inherit|harbor` selects the Profile's Codex footer or Harbor's footer.
  `inherit` can be saved independently of Harbor footer support. `harbor` requires
  Codex CLI 0.174.0+ and `tui_extensions_statusline` on the owning workspace.
  Harbor reports selection or startup failures in the CLI or pane launcher.
  The footer shows `Out … TPM` while the trailing minute has positive observed
  `output_tokens` deltas. Input and cache counts are excluded.
