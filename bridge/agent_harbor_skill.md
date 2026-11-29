---
name: agent-harbor
description: "Launch and coordinate Agent Harbor (`ah`) managed AI sessions inside Herdr across Codex (Native or Magpie with Profile isolation, Responses Lite, and launch options), Antigravity CLI (`agy`, Native-only on shared OS Keychain), Claude Code (Native with isolated or existing Profiles), and other Herdr-discovered native CLIs (`pi`, `opencode`, etc.). Use when asked to summon, review with, inspect, resume, stop, or coordinate Harbor-managed agent sessions."
---

# Agent Harbor (`ah`)

Agent Harbor manages AI CLI sessions inside a Herdr workspace with explicit client/connection boundaries, Profile isolation (for Codex and Claude Code), optional Magpie routing (Codex only), Harbor status lines, and exact conversation recovery.

When creating a Harbor-managed session, **use `ah new --pane ...`** instead of bare `herdr agent start`. Bare `herdr agent start` skips Harbor Profiles, connection/isolation checks, launch options, and Harbor session tracking.

## Supported clients and boundaries

- **Codex (`--client codex`, default)**: supports `--connection local` (Native, per-Profile `$CODEX_HOME`) and `--connection magpie` (Magpie gateway with caller-only official models, provider models, routing groups, and optional Responses Lite).
- **Antigravity CLI (`--client agy`)**: **Native-only (`--connection local`)** on the default shared OS Keychain environment (`Antigravity environment`). Magpie routing is disabled for `agy`, and Magpie Antigravity provider routes are blocked. Use canonical kind `agy` (never `antigravity_cli`).
- **Claude Code (`--client claude`)**: Native-only with an isolated Profile or a registered existing Claude environment. Claude manages login, model, and folder trust inside its terminal.
- **Other Herdr-discovered clients** (e.g. `pi`, `opencode` — check `ah cli status --json` and Herdr `integration.list`): **Native-only (`--connection local`)** on a shared `existing-environment` Profile, without Codex/AGY-specific launch flags.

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

### Claude Code Native (example)

Create an isolated Profile with `ah profiles new NAME` and get its ID from
`ah profiles list`. An isolated Claude Profile has its own empty configuration
and history on creation. Run `/login` or `claude auth login` in a Claude
session bound to that Profile. Harbor prepares eligible isolated recovery
hooks automatically when Python 3 is available.

```bash
ah new --pane --dir "$PWD" \
  --client claude --profile "<PROFILE_ID>" \
  --name "claude-task" \
  --placement tab --wait --json
```

To use shared Claude settings, register an existing config directory with
`ah profiles existing --client claude --home /absolute/config NAME` and pass
its ID with `--profile`. Prepare updates those shared settings and requires
Python 3. Use Skip when asked to open without automatic recovery.
For a stopped legacy Claude record, inspect
`ah show SESSION_ID`, verify the original configuration directory, then use
`ah profiles review SESSION_ID PROFILE_ID --confirm`.

### Useful flags for `ah new`

Common flags:
- `--dir PATH`: working directory for the session (required).
- `--client KIND`: canonical client kind discovered by Herdr (`codex`, `agy`, `claude`, `pi`, `opencode`, ...; default `codex`).
- `--connection local|magpie`: native client config (default) or Magpie gateway (`codex` only).
- `--name NAME`: session and pane name (also sets the tab name when `--placement tab`).
- `--role ROLE`: optional short subagent role label shown as `@role` in the Sessions tree (1–16 non-whitespace chars, e.g. `audit`, `api`, `research`).
- `--standalone` / `--parent SESSION_ID`: `ah new` run inside a managed Harbor session automatically links the new session under the calling session (`parent_session_id` / `root_session_id` in `ah sessions --json`); pass `--standalone` to create an unrelated top-level session or `--parent` to override.
- `--profile ID`: select a Profile explicitly. With `--client claude`, accepts an isolated or existing Claude Profile. Without the flag, Harbor uses the selected compatible Profile or the client's native environment.
- `--recovery-setup prepare|skip`: required non-interactively if the target existing Codex Profile (or an isolated Profile with `hooks=false`) or shared AGY or Claude environment does not have Herdr hooks prepared yet (`agy` hook setup modifies shared `~/.gemini/config` and requires `python3`).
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

If the agent is in an alternate-screen TUI and a long reply scrolled beyond `recent-unwrapped`, ask it in a follow-up prompt to write its full reply to a temporary Markdown file and return the path, then read that file directly.

## 5. Stop and resume a Harbor-managed session

To stop a running session you created (preserving its conversation history and Harbor record):

```bash
ah stop-session --yes --json <SESSION_ID>
```

To resume a stopped, unambiguous Harbor session (Codex, AGY, or other supported native client) in a managed Herdr pane, reusing its exact saved Conversation ID, Profile, connection, model, and saved options (put all flags **before** `<SESSION_ID>`):

```bash
ah show <SESSION_ID>
ah resume --pane --placement split --direction right --no-focus --wait --yes --json <SESSION_ID>
```

Flags for `ah resume --pane`:

- Supports the same layout and readiness flags as `ah new --pane`: `--placement tab|split`, `--direction right|down`, `--target-pane PANE_ID`, `--no-focus`, `--wait`, `--wait-timeout 30s`, `--yes`, `--json`.
- `--yes` confirms unambiguous recovery and explicitly accepts query uncertainty for the current Native login or Magpie route. Harbor checks the Claude transcript and reported active writers. Review changed Claude connection settings interactively.
- Emits the same JSON object (`session_id`, `conversation_id`, `pane_id`, `tab_id`, `herdr_bin`, `ready`, `agent_status`, `interactive_ready`, and saved overrides).
- Refuses non-interactive recovery when a session has a conversation conflict, missing reference, changed Magpie instance, broken AGY environment/hooks, active foreground work in its previous pane, or is archived; report those blockers to the user for interactive review instead of guessing.

## 6. Boundaries and hygiene

- Never hardcode a specific model or provider unless the user asked for it; discover available models first.
- Reuse an existing live Harbor session (`ah sessions --json`) only when the user asks to reuse or message it; otherwise start a fresh session for an independent review.
- Never approve Codex or Antigravity CLI hook trust, login, or permission dialogs on the user's behalf when `agent_status` is `blocked`; read the pane and report the prompt to the user.
- Do not stop sessions (`ah stop-session --yes <SESSION_ID>`), close panes, or resume someone else's stopped session unless you created it for the current task and need to manage its lifecycle, or the user explicitly requests it.
- Keep secrets, credentials, and private data out of prompts and temporary files.
