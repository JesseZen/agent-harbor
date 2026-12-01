# Edit, Restart, Resume, Stop & Safety Boundaries

## Inspect context usage & compaction headroom (`ah context`)

To check your own Harbor session's current context usage and distance to auto-compaction (Codex and Antigravity CLI), or inspect a child/peer session by ID:

```bash
ah context --json                 # resolves current Harbor session automatically
ah context --json <SESSION_ID>    # inspect a specific managed session
```

Key JSON fields:
- `available` (`unavailable_reason` when telemetry is not yet recorded — updates after the first model turn).
- `context_window_tokens`, `used_tokens` (estimated from `used_percentage`), `used_percentage`, `remaining_window_percentage`.
- `auto_compact_setting`, `effective_limit_tokens`, `effective_limit_source` (`"auto_compact"` or `"context_window"`), `used_of_limit_percentage`, `remaining_to_limit_tokens`, `remaining_to_limit_percentage`.
- `cache_hit_rate_percent` and `turn_cache_hit_percent` when available.

## Stop a running session

To stop a running session you created (preserving its conversation history and Harbor record):

```bash
ah stop-session --yes --json <SESSION_ID>
```

## Edit saved options or model on a stopped session (`ah edit`)

For Codex (Native or Magpie) and Antigravity CLI (`agy`) sessions, you can update saved launch overrides (and switch models within the same Magpie instance for Codex, or any available model for `agy`) with `ah edit` (put all flags **before** `<SESSION_ID>`). Pass `inherit` to clear a string/numeric override, `--clear-add-dirs` / `--clear-skip-permissions` / `--clear-model` to clear specific overrides, or `--reset` to reset all saved options before applying new flags:

```bash
# Codex (stopped): update sandbox/approval/reasoning (and Magpie model within the same instance)
ah edit --model "<MODEL_ID>" --sandbox workspace-write --approval never --reasoning xhigh --json <SESSION_ID>

# Codex (stopped): clear sandbox/reasoning back to inherited defaults
ah edit --sandbox inherit --reasoning inherit --json <SESSION_ID>

# Antigravity CLI (stopped): change model, permission mode, or sandbox
ah edit --model "<AGY_MODEL_ID>" --permission-mode accept-edits --sandbox on --json <SESSION_ID>
```

Claude Magpie supports changing the saved API model on the session's recorded
gateway. Discover available models with
`ah models --client claude --instance <INSTANCE_ID> --json`, then run:

```bash
ah edit --model "<PROVIDER/MODEL>" --json <SESSION_ID>
```

In the popup, press `O` from Sessions or `o` from Details. Native Claude uses
the model configured in Claude.

## Reconfigure a running session mid-task (`ah edit --restart`)

To change model, reasoning, sandbox, or other launch options on a currently running **idle/done** session while preserving its exact Conversation ID, pass `--restart --yes` (supports the same layout and readiness flags as `ah resume --pane`: `--placement`, `--direction`, `--target-pane`, `--no-focus`, `--wait`, `--wait-timeout`, `--json`):

```bash
ah edit --restart --yes --no-focus --wait --json \
  --sandbox workspace-write \
  --reasoning high \
  <SESSION_ID>
```

For a running Claude Magpie session with a captured UUID, use
`ah edit --model <PROVIDER/MODEL> --restart --yes <SESSION_ID>` when idle or
done. Harbor resumes that UUID with fresh per-session `--settings`. The TUI
also allows a Working session to restart after explicit interruption confirmation.

Safety boundaries for `ah edit`:
- `ah edit` never changes a session's Profile, connection mode (`local` vs `magpie`), or Magpie instance (same-instance model switches for Codex and Claude Magpie).
- `--restart` refuses `working` or `blocked` sessions (wait until `idle`/`done`, or interrupt with `"$HERDR" agent send-keys <PANE_ID> esc` first) and refuses sessions without an unambiguous captured Conversation ID.
- All option and model validations run before stopping a running session so invalid flags never disrupt a live pane.

## Resume a stopped session (`ah resume --pane`)

To resume a stopped, unambiguous Harbor session (Codex, Claude Code, AGY, or another supported client) in a managed Herdr pane, reusing its exact saved Conversation ID, Profile, connection, model, and saved options (put all flags **before** `<SESSION_ID>`):

```bash
ah show <SESSION_ID>
ah resume --pane --placement split --direction right --no-focus --wait --yes --json <SESSION_ID>
```

Flags and boundaries for `ah resume --pane`:
- Supports the same layout and readiness flags as `ah new --pane`: `--placement tab|split`, `--direction right|down`, `--target-pane PANE_ID`, `--no-focus`, `--wait`, `--wait-timeout 30s`, `--yes`, `--json`.
- `--yes` confirms unambiguous recovery and explicitly accepts query uncertainty (the local Herdr query verifies reference syntax only; external writers, current login, and conversation existence are not verified).
- Emits the same JSON object (`session_id`, `conversation_id`, `pane_id`, `tab_id`, `herdr_bin`, `ready`, `agent_status`, `interactive_ready`, and saved overrides).
- Refuses non-interactive recovery when a session has a conversation conflict, missing reference, changed Magpie instance, broken AGY or Claude environment/hooks, an offline or unisolated Claude Magpie gateway, a missing Claude Magpie model, active foreground work in its previous pane, or is archived; report those blockers to the user for interactive review instead of guessing.

For Claude, recovery checks the recorded Profile, local transcript, and
Herdr's `claude --resume <UUID>` command. For a Magpie session, Harbor also
checks the recorded instance and supplies fresh per-session settings and the
saved API model via `--model`. After repairing a gateway blocker,
press `r` to recheck in the popup.

## Hygiene and safety boundaries

- Never hardcode a specific model or provider unless the user asked for it; discover available models first.
- Reuse an existing live Harbor session (`ah sessions --json`) only when the user asks to reuse or message it; otherwise start a fresh session for an independent review.
- Never approve Codex or Antigravity CLI hook trust, login, or permission dialogs on the user's behalf when `agent_status` is `blocked`; read the pane and report the prompt to the user.
- Do not stop sessions (`ah stop-session --yes <SESSION_ID>`), close panes, or resume someone else's stopped session unless you created it for the current task and need to manage its lifecycle, or the user explicitly requests it.
- Keep secrets, credentials, and private data out of prompts and temporary files.
