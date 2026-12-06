# Edit, Restart, Resume, Accounts, Stop & Safety Boundaries

## Inspect sessions (`ah sessions`, `ah show`, `ah context`)

Use filtered `ah sessions` and structured `ah show` instead of dumping unfiltered historical state:

```bash
ah sessions --running --json                 # compact live summary (archived hidden by default)
ah sessions --dir "$PWD" --json              # filter by working directory (prefer over unfiltered --all)
ah sessions --query "<TEXT>" --json          # search session metadata and conversation content
ah sessions --parent <SESSION_ID> --json     # list direct child sessions (combine with --client KIND, --limit N)
ah sessions --health needs_review --json     # inspect identity/recovery issues
ah sessions --all --full --json              # full sessionView including archived records (slower on large histories)
ah show <SESSION_ID>                         # structured live / saved / conflict summary
ah show --json <SESSION_ID>                  # complete sessionView JSON
ah context --json                            # current session context usage & compaction headroom
ah context --json <SESSION_ID>               # inspect a specific managed session
```

Key `ah context --json` fields:
- `available` (`unavailable_reason` when telemetry is not yet recorded — updates after the first model turn).
- `context_window_tokens`, `used_tokens` (estimated from `used_percentage`), `used_percentage`, `remaining_window_percentage`.
- `auto_compact_setting`, `effective_limit_tokens`, `effective_limit_source` (`"auto_compact"` or `"context_window"`), `used_of_limit_percentage`, `remaining_to_limit_tokens`, `remaining_to_limit_percentage`.
- `cache_hit_rate_percent`, `turn_cache_hit_percent`, and `quota_exhausted` (for fresh Codex official/quota telemetry) when available.

## Stop a running session

To stop a running session you created (preserving its conversation history and Harbor record):

```bash
ah stop-session --yes --json <SESSION_ID>
```

Run remote commands as `ah --machine "$M" COMMAND`. If the user has explicitly approved manual verification or record removal, pass `--yes` before the session ID to `verify` or `remove`.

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

Claude Magpie supports changing the saved API model on the session's recorded gateway. Discover available models with `ah models --client claude --instance <INSTANCE_ID> --json`, then run:

```bash
ah edit --model "<PROVIDER/MODEL>" --json <SESSION_ID>
```

In the popup, press `O` from Sessions or `o` from Details. Native Claude uses the model configured in Claude.

## Reconfigure a running session mid-task (`ah edit --restart`)

To change model, reasoning, sandbox, or other launch options on a currently running **idle/done** session while preserving its exact Conversation ID, pass `--restart --yes` (supports the same layout and readiness flags as `ah resume --pane`: `--placement`, `--direction`, `--target-pane`, `--no-focus`, `--wait`, `--wait-timeout`, `--json`):

```bash
ah edit --restart --yes --no-focus --wait --json \
  --sandbox workspace-write \
  --reasoning high \
  <SESSION_ID>
```

For a running Claude Magpie session with a captured UUID, use `ah edit --model <PROVIDER/MODEL> --restart --yes <SESSION_ID>` when idle or done. Harbor resumes that UUID with fresh per-session `--settings`. The TUI also allows a Working session to restart after explicit interruption confirmation.

Safety boundaries for `ah edit`:
- `ah edit` never changes a session's Profile, connection mode (`local` vs `magpie`), or Magpie instance (same-instance model switches only — `--model` cannot convert a Native Codex session into a Magpie session).
- `--restart` refuses `working` or `blocked` sessions (wait until `idle`/`done`, or interrupt with `"$HERDR" agent send-keys <PANE_ID> esc` first) and refuses sessions without an unambiguous captured Conversation ID.
- All option and model validations run before stopping a running session so invalid flags never disrupt a live pane.

## Quota exhaustion, Codex account switching (`ah accounts`) & model hot-swap

1. **Detect silent `done` on Codex 5h limit**: When Codex hits its usage limit (`■ You’ve hit your usage limit...`), `herdr agent wait` still returns `agent_status: "done"` (exit 0). Always inspect the visible pane for limit banners (essential for `Inherit` status-line sessions, which have no billing snapshot) and check `quota_exhausted` in `ah sessions --running --json` / `ah show <SESSION_ID>`.
2. **Inspect available Codex accounts read-only**:
   ```bash
   ah accounts list --session <SESSION_ID> --usage --json
   ```
   Only treat entries with `usage_available == true` as fresh live quota (failed API refreshes return `usage_available: false`).
3. **Ask before mutating**: Present the available options to the user — switching the Profile's Codex account or hot-switching an existing Magpie session's model. **Never** run `ah accounts switch --yes` or `ah edit --restart --yes --model ...` unless the user explicitly authorized it (either upfront or in reply).
4. **Authorized online Codex account switch**:
   ```bash
   ah accounts switch --session <SESSION_ID> <ACCOUNT_KEY> --yes --json
   ```
   - Switching is Profile-scoped and requires all running Native and joined-Magpie Codex sessions in that Profile to be `idle`/`done` (otherwise CLI exits non-zero and lists `busy_sessions`).
   - Check the returned `sessions` array per pane: **only send `"Continue"` to the worker pane when that session's outcome has `state == "switched"`**. If a pane reports `"not confirmed"`, the window may still be running (so `ah resume --pane` will refuse it): verify the window is idle, obtain user authorization to stop it (`ah stop-session --yes`), and then reopen with `ah resume --pane` to verify the active login. If it reports `"closed"`, reopen the same conversation (`ah resume --pane ...`) and verify the active login.
5. **Authorized Magpie model hot-swap**: For an **existing Magpie-connected** Codex session, `ah edit --restart --yes --model "<PROVIDER/MODEL>" <SESSION_ID>` preserves the exact Conversation UUID and routes subsequent turns through the third-party provider. Note that Codex's native TUI may keep showing the previous ChatGPT account's `<5%` 5h warning banner even after requests move to the third-party API — rely on `ah show` / `codex_status.billing.kind` rather than that stale banner.

For explicit saved-login removal, use the complete `account_key` from the
scoped list and `ah accounts remove --session <SESSION_ID> <ACCOUNT_KEY> --yes --json`.
Confirm the target key, Profile, and `removed` result. A failure requires
readback using `ah accounts list` before deciding what to do next. The current
login can be changed with a switch or **Log out locally** in the Accounts popup.
Local logout preserves saved logins and verifies the Profile's stored state.
An open window may still hold its previous login.

## Resume a stopped session (`ah resume --pane`) & conflict resolution (`ah reassociate`)

To resume a stopped, unambiguous Harbor session in a managed Herdr pane, reusing its exact saved Conversation ID, Profile, connection, model, and saved options (put all flags **before** `<SESSION_ID>`):

```bash
ah show <SESSION_ID>
ah resume --pane --placement split --direction right --no-focus --wait --yes --json <SESSION_ID>
```

Flags and boundaries for `ah resume --pane`:
- Supports the same layout and readiness flags as `ah new --pane`: `--placement tab|split`, `--direction right|down`, `--target-pane PANE_ID`, `--no-focus`, `--wait`, `--wait-timeout 30s`, `--yes`, `--json`.
- `--yes` confirms unambiguous recovery and explicitly accepts query uncertainty (the local Herdr query verifies reference syntax only; external writers, current login, and conversation existence are not verified).
- Emits the same JSON object (`session_id`, `conversation_id`, `pane_id`, `tab_id`, `herdr_bin`, `ready`, `agent_status`, `interactive_ready`, and saved overrides).
- Refuses non-interactive recovery when a session has a conversation conflict, missing reference, changed Magpie instance, broken AGY or Claude environment/hooks, an offline or unisolated Claude Magpie gateway, a missing Claude Magpie model, active foreground work in its previous pane, or is archived; report those blockers to the user for interactive review instead of guessing.

For Claude, recovery checks the recorded Profile, local transcript, and Herdr's `claude --resume <UUID>` command. For a Magpie session, Harbor also checks the recorded instance and supplies fresh per-session settings and the saved API model via `--model`. After repairing a gateway blocker, press `r` to recheck in the popup.

For stopped sessions with a recorded conversation conflict, humans can pick a target interactively via Harbor Sessions (`Enter`) or via CLI:
```bash
ah reassociate --keep-saved --reason "verified original conversation" <SESSION_ID>
ah reassociate --accept-observed --reason "switched to observed conversation" <SESSION_ID>
```
**Agents must never run `ah reassociate --yes` without explicit user confirmation**; inspect with `ah show <SESSION_ID>` and ask the user which candidate to keep.

## Hygiene and safety boundaries

- Never hardcode a specific model or provider unless the user asked for it; discover available models first.
- Reuse an existing live Harbor session (`ah sessions --running --json`) only when the user asks to reuse or message it; otherwise start a fresh session for an independent review.
- Never approve Codex or Antigravity CLI hook trust, login, or permission dialogs on the user's behalf when `agent_status` is `blocked`; read the visible pane and report the prompt to the user.
- Do not stop sessions (`ah stop-session --yes <SESSION_ID>`), close panes, or resume someone else's stopped session unless you created it for the current task and need to manage its lifecycle, or the user explicitly requests it.
- Keep secrets, credentials, and private data out of prompts and temporary files.
