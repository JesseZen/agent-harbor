---
name: agent-harbor
description: "Launch and coordinate Agent Harbor (`ah`) managed AI sessions inside Herdr across Codex (Native or Magpie with Profile isolation, Responses Lite, and launch options), Antigravity CLI (`agy`, Native-only on shared OS Keychain), and other Herdr-discovered native CLIs (`claude`, `pi`, `opencode`, etc.). Use when asked to summon, review with, inspect, resume, stop, or coordinate Harbor-managed agent sessions."
---

# Agent Harbor (`ah`)

Agent Harbor manages AI CLI sessions inside a Herdr workspace with explicit client/connection boundaries, Profile isolation (for Codex), optional Magpie routing (Codex only), Harbor status lines, and exact conversation recovery.

When creating a Harbor-managed session, **use `ah new --pane ...`** instead of bare `herdr agent start`. Bare `herdr agent start` skips Harbor Profiles, connection/isolation checks, launch options, and Harbor session tracking.

## Supported clients and boundaries

- **Codex (`--client codex`, default)**: supports `--connection local` (Native, per-Profile `$CODEX_HOME`) and `--connection magpie` (Magpie gateway with caller-only official models, provider models, routing groups, and optional Responses Lite).
- **Antigravity CLI (`--client agy`)**: **Native-only (`--connection local`)** on the default shared OS Keychain environment (`Antigravity environment`). Magpie routing is disabled for `agy`, and Magpie Antigravity provider routes are blocked. Use canonical kind `agy` (never `antigravity_cli`).
- **Other Herdr-discovered clients** (e.g. `claude`, `pi`, `opencode` — check `ah cli status --json` and Herdr `integration.list`): **Native-only (`--connection local`)** on a shared `existing-environment` Profile, without Codex/AGY-specific launch flags.

## 1. Discover available clients, profiles, gateways, models, and sessions

Inspect live Harbor state with JSON output before choosing a client, profile, or model (never assume a hardcoded model or provider):

```bash
ah cli status --json
ah profiles list
ah magpie status --json
ah models --json                         # Codex Magpie catalog (uses default/single verified instance)
ah models --instance <INSTANCE_ID> --json
ah models --client agy --dir "$PWD" --json
ah sessions --json
```

If there are multiple Magpie instances with no default selected, pass `--instance <INSTANCE_ID>` explicitly. For `agy`, pass `--refresh` to bypass the local 24h model cache when needed.

## 2. Launch a managed session inside Herdr

### Codex on Magpie (example)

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

### Codex Native (example)

Native Codex uses the selected Profile's own Codex login and model config (do not pass `--model` with `--connection local`):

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

### Antigravity CLI (`agy`, Native-only example)

Choose `<AGY_MODEL_ID>` from `ah models --client agy --dir "$PWD" --json` (or omit `--model` to inherit the client default). Only pass `--effort` with base model IDs that do not already embed an effort suffix (e.g. omit `--effort` when using `gemini-4-neon-high`). On first use before Herdr's AGY hooks are installed, pass `--recovery-setup prepare` (modifies shared `~/.gemini/config` and requires `python3`) or `--recovery-setup skip`. Avoid `--dangerously-skip-permissions` unless the user explicitly asks for it, because it persists on the session and reapplies on resume:

```bash
ah new --pane --dir "$PWD" \
  --client agy \
  --name "agy-review" \
  --model "<AGY_MODEL_ID>" \
  --permission-mode plan \
  --sandbox on \
  --placement split --direction right \
  --no-focus --wait --json
```

### Other native clients (example)

Neutral Herdr-discovered clients require a shared `existing-environment` Profile (pass `--profile <EXISTING_PROFILE_ID>` from `ah profiles list` if your selected Profile is isolated):

```bash
ah new --pane --dir "$PWD" \
  --client claude \
  --profile "<EXISTING_PROFILE_ID>" \
  --name "claude-task" \
  --placement tab \
  --no-focus --wait --json
```

### Useful flags for `ah new`

Common flags:
- `--dir PATH`: working directory for the session (required).
- `--client KIND`: canonical client kind discovered by Herdr (`codex`, `agy`, `claude`, `pi`, `opencode`, ...; default `codex`).
- `--connection local|magpie`: native client config (default) or Magpie gateway (`codex` only).
- `--name NAME`: session and pane name (also sets the tab name when `--placement tab`).
- `--role ROLE`: optional short subagent role label shown as `@role` in the Sessions tree (1–16 non-whitespace chars, e.g. `audit`, `api`, `research`).
- `--standalone` / `--parent SESSION_ID`: `ah new` run inside a managed Harbor session automatically links the new session under the calling session (`parent_session_id` / `root_session_id` in `ah sessions --json`); pass `--standalone` to create an unrelated top-level session or `--parent` to override.
- `--profile ID`: explicit Profile ID (defaults to the currently selected Codex Profile or shared Antigravity environment).
- `--recovery-setup prepare|skip`: required non-interactively if the target existing Codex Profile (or an isolated Profile with `hooks=false`) or shared AGY environment does not have Herdr hooks prepared yet (`agy` hook setup modifies shared `~/.gemini/config` and requires `python3`).
- `--pane`: open inside the running managed Herdr workspace instead of taking over the current terminal.
- `--placement tab|split`: `tab` (new tab) or `split` (split current/target pane).
- `--direction right|down`: split direction (with `--placement split`).
- `--target-pane PANE_ID`: pane to split (defaults to `$HERDR_PANE_ID` when inside managed Herdr).
- `--no-focus`: keep the user's current focus unchanged.
- `--wait` / `--wait-timeout 30s`: wait until Herdr observes the agent ready (`idle`/`done` with launch complete) or `blocked`.
- `--yes`: acknowledge Magpie auxiliary-routing disclosure non-interactively (`--connection magpie`).
- `--json`: emit a single JSON object containing `session_id`, `pane_id`, `tab_id`, `herdr_bin`, `ready`, `interactive_ready`, plus `agent_status` (when `--wait` is used), `warning` (when blocked), and saved launch overrides.

Codex-specific flags (`--client codex`):
- `--instance ID`: Magpie instance ID (with `--connection magpie`; optional when default or single verified instance).
- `--model ID`: Magpie model or routing group ID (`--connection magpie` only).
- `--responses-format FORMAT`: `automatic` (default, uses Responses Lite when advertised), `responses`, or `responses-lite` (`--connection magpie` only).
- `--reasoning LEVEL` (alias `--effort`): `none`, `minimal`, `low`, `medium`, `high`, `xhigh`, `max`, or `ultra`.
- `--sandbox MODE`: `read-only`, `workspace-write`, or `danger-full-access`.
- `--approval POLICY`: `on-request` or `never`.
- `--service-tier TIER`: `fast`, `flex`, or `ultrafast`.
- `--context-window TOKENS`: positive integer token count (e.g. `300000`, `500000`).
- `--auto-compact TOKENS`: positive integer token count (e.g. `272000`, `450000`).
- `--post-turn-compact PERCENT`: integer `0`–`100`.
- `--add-dir PATH`: repeatable absolute writable directory (requires `workspace-write` sandbox).
- `--status-line inherit|harbor`: use Codex native status line or Harbor's Codex status line.

Antigravity CLI flags (`--client agy`, Native-only):
- `--model ID`: AGY model ID (from `ah models --client agy --json`; if the ID embeds an effort suffix like `-high`, omit `--effort` or match it).
- `--effort LEVEL` (alias `--reasoning`): `low`, `medium`, `high`, `xhigh`, or `max`.
- `--permission-mode MODE`: `accept-edits`, `auto`, or `plan` (do not use `--mode`, which is a legacy alias for `--connection`).
- `--sandbox inherit|on`: `inherit` (default) or `on` (passes `--sandbox`; explicit `off` is not supported by `agy`).
- `--dangerously-skip-permissions` (alias `--skip-permissions`): bypass AGY permission prompts (**persisted on the session and reapplied on resume**; only use when explicitly requested).
- `--auto-compact LIMIT`: positive token count (`700000`), K/M shorthand (`800K`, `0.5M`), or percentage (`1%`–`100%`, e.g. `80%`).
- `--add-dir PATH`: repeatable clean absolute additional directory (`--add-dir`).
- `--status-line inherit|harbor`: inherit AGY status line or enable Harbor's AGY status line.

## 3. Layouts, background tabs, multi-agent fan-out, and hiding panes

Choose the layout that fits the task while keeping user focus undisturbed (`--no-focus`):

- **Background tab (silent / out of sight)**: use `--placement tab --no-focus`. Ideal when the user wants background work without shrinking the current terminal, or when launching multiple agents in parallel.
- **Single side split**: use `--placement split --direction right --no-focus` (or `--direction down`).
- **Stacked column on the right**: open the first pane with `--placement split --direction right --no-focus` to get `pane_1`, then stack additional panes underneath it with `--placement split --direction down --target-pane "$pane_1" --no-focus` (and chain `--target-pane "$pane_2"` as needed).
- **Multiple agents in parallel**: invoke `ah new --pane --dir "$PWD" --client <CLIENT> [--connection magpie --model <MODEL_ID> --yes] --placement tab --no-focus --wait --json` once per agent to collect distinct `pane_id` values, submit prompts concurrently with `"$HERDR" agent prompt "$pane_id" ... --wait`, verify `agent_status`, and collect results with `agent read`. Prefer `--placement tab` over repeated splits for 3+ agents.
- **Temporarily hide or reorganize split panes**: Herdr does not fold splits into a strip, but you can hide neighbor splits while keeping them running with `"$herdr_bin" pane zoom` on the primary pane (run again to unzoom), or move a split pane to another tab with `"$herdr_bin" pane move`.

## 4. Send prompts, read results, and talk to existing agents via Herdr

Parse `pane_id`, `ready`, `agent_status`, and `herdr_bin` from the JSON returned by `ah new` or `ah resume`. If `herdr_bin` is omitted or empty, fall back to `herdr` on `PATH` (when `HERDR_ENV=1`).

Always check `ready == true` before prompting. If `ready == false` or `agent_status == "blocked"`, inspect the pane first and ask the user before approving anything:

```bash
HERDR="${herdr_bin:-herdr}"

# Inspect if ready=false or agent_status="blocked":
"$HERDR" agent read "$pane_id" --source recent-unwrapped --lines 80

# Submit the task and wait until the agent reaches idle, done, or blocked:
# Check the returned JSON `agent_status` before assuming completion; if "blocked",
# inspect the pane and report the approval prompt to the user instead of reading it as a final answer.
"$HERDR" agent prompt "$pane_id" "Review the uncommitted diff in this repo and report actionable findings." --wait --timeout 300000

# Read the response once `agent_status` is "idle" or "done":
"$HERDR" agent read "$pane_id" --source recent-unwrapped --lines 200
```

To coordinate with an **already running** Harbor session (only when the user asks to reuse or talk to it), discover its `herdr_pane` and live state via `ah sessions --json` (or `"$HERDR" agent list`), confirm it is `idle`/`done` (not `working` or `blocked`), and use `"$HERDR" agent prompt <PANE_ID> ... --wait` + `agent read`. Because Herdr exposes pane-to-pane prompting without a built-in shared message bus, multi-turn exchanges between two agents work best as a request/reply loop driven by one coordinator (or by telling the peer your own `$HERDR_PANE_ID` / a shared temporary Markdown file for long replies).

### Sending logical keys and interrupting a peer agent via Herdr

When you need terminal-level control over another running agent pane (for example, interrupting an off-track generation or inspecting the live screen), use Herdr's native key and screen commands directly rather than wrapping them:

```bash
# Interrupt a working agent cleanly (use `esc` or `ctrl+c`), then inspect its viewport:
"$HERDR" agent send-keys "$pane_id" esc
"$HERDR" agent read "$pane_id" --source visible --lines 40

# Send explicit keys (`enter`, `esc`, `ctrl+c`, etc.) or raw text to a pane when genuinely needed:
"$HERDR" agent send-keys "$pane_id" enter
"$HERDR" pane send-text "$pane_id" "literal text"
```

Keep these boundaries when using `send-keys`:
- **Do not drive interactive client menus (such as `/model` or `/permissions`) via simulated keystrokes** to change model, reasoning, or sandbox settings — use `ah edit` (Section 5) instead, which validates options, keeps Harbor metadata in sync, and handles startup-level flags reliably.
- **Never send `enter` or keys to approve trust, login, or permission prompts** when `agent_status` is `blocked`; read the pane and ask the user.

If the agent is in an alternate-screen TUI and a long reply scrolled beyond `recent-unwrapped`, ask it in a follow-up prompt to write its full reply to a temporary Markdown file and return the path, then read that file directly.

## 5. Stop, edit/reconfigure, and resume a Harbor-managed session

To stop a running session you created (preserving its conversation history and Harbor record):

```bash
ah stop-session --yes --json <SESSION_ID>
```

### Edit saved options or model on a stopped session (`ah edit`)

For Codex (Native or Magpie) and Antigravity CLI (`agy`) sessions, you can update saved launch overrides (and switch models within the same Magpie instance for Codex, or any available model for `agy`) with `ah edit` (put all flags **before** `<SESSION_ID>`). Pass `inherit` to clear a string/numeric override, `--clear-add-dirs` / `--clear-skip-permissions` / `--clear-model` to clear specific overrides, or `--reset` to reset all saved options before applying new flags:

```bash
# Codex (stopped): update sandbox/approval/reasoning (and Magpie model within the same instance)
ah edit --model "<MODEL_ID>" --sandbox workspace-write --approval never --reasoning xhigh --json <SESSION_ID>

# Codex (stopped): clear sandbox/reasoning back to inherited defaults
ah edit --sandbox inherit --reasoning inherit --json <SESSION_ID>

# Antigravity CLI (stopped): change model, permission mode, or sandbox
ah edit --model "<AGY_MODEL_ID>" --permission-mode accept-edits --sandbox on --json <SESSION_ID>
```

### Reconfigure a running session mid-task (`ah edit --restart`)

To change model, reasoning, sandbox, or other launch options on a currently running **idle/done** session while preserving its exact Conversation ID, pass `--restart --yes` (supports the same layout and readiness flags as `ah resume --pane`: `--placement`, `--direction`, `--target-pane`, `--no-focus`, `--wait`, `--wait-timeout`, `--json`):

```bash
ah edit --restart --yes --no-focus --wait --json \
  --sandbox workspace-write \
  --reasoning high \
  <SESSION_ID>
```

Safety boundaries for `ah edit`:
- `ah edit` never changes a session's Profile, connection mode (`local` vs `magpie`), or Magpie instance (same-instance model switches only for Codex Magpie; Native Codex cannot pass `--model`).
- `--restart` refuses `working` or `blocked` sessions (wait until `idle`/`done`, or interrupt with `"$HERDR" agent send-keys <PANE_ID> esc` first) and refuses sessions without an unambiguous captured Conversation ID.
- All option and model validations run before stopping a running session so invalid flags never disrupt a live pane.

To resume a stopped, unambiguous Harbor session (Codex, AGY, or other supported native client) in a managed Herdr pane, reusing its exact saved Conversation ID, Profile, connection, model, and saved options (put all flags **before** `<SESSION_ID>`):

```bash
ah show <SESSION_ID>
ah resume --pane --placement split --direction right --no-focus --wait --yes --json <SESSION_ID>
```

Flags for `ah resume --pane`:

- Supports the same layout and readiness flags as `ah new --pane`: `--placement tab|split`, `--direction right|down`, `--target-pane PANE_ID`, `--no-focus`, `--wait`, `--wait-timeout 30s`, `--yes`, `--json`.
- `--yes` confirms unambiguous recovery and explicitly accepts query uncertainty (the local Herdr query verifies reference syntax only; external writers, current login, and conversation existence are not verified).
- Emits the same JSON object (`session_id`, `conversation_id`, `pane_id`, `tab_id`, `herdr_bin`, `ready`, `agent_status`, `interactive_ready`, and saved overrides).
- Refuses non-interactive recovery when a session has a conversation conflict, missing reference, changed Magpie instance, broken AGY environment/hooks, active foreground work in its previous pane, or is archived; report those blockers to the user for interactive review instead of guessing.

## 6. Boundaries and hygiene

- Never hardcode a specific model or provider unless the user asked for it; discover available models first.
- Reuse an existing live Harbor session (`ah sessions --json`) only when the user asks to reuse or message it; otherwise start a fresh session for an independent review.
- Never approve Codex or Antigravity CLI hook trust, login, or permission dialogs on the user's behalf when `agent_status` is `blocked`; read the pane and report the prompt to the user.
- Do not stop sessions (`ah stop-session --yes <SESSION_ID>`), close panes, or resume someone else's stopped session unless you created it for the current task and need to manage its lifecycle, or the user explicitly requests it.
- Keep secrets, credentials, and private data out of prompts and temporary files.
