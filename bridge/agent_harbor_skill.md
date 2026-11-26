---
name: agent-harbor
description: "Launch and coordinate Agent Harbor (`ah`) managed AI sessions inside Herdr, including Codex sessions bound to a Harbor Profile, Magpie model or routing group, reasoning effort, sandbox mode, and Responses Lite. Use when asked to summon or review with an Agent Harbor Codex session, inspect Harbor profiles/models/sessions, or hand work to another Harbor-managed agent."
---

# Agent Harbor (`ah`)

Agent Harbor manages AI CLI sessions inside a Herdr workspace with explicit Profile isolation, Native or Magpie connections, Responses Lite support, and exact conversation recovery.

When creating a Harbor-managed session (for example, calling Codex on a Magpie model such as `aihub/gpt-6.2-sol` with `high` reasoning to review code), **use `ah new --pane ...`** instead of bare `herdr agent start --kind codex`. Bare `herdr agent start` skips Harbor Profiles, Magpie routing, Responses Lite, and Harbor session tracking.

## 1. Discover available profiles, gateways, and models

Inspect Harbor state with JSON output before launching:

```bash
ah profiles list
ah magpie status --json
ah models --instance <INSTANCE_ID> --json
ah sessions --json
```

If there is a single verified Magpie instance (such as `managed`), `--instance` can be omitted; otherwise pass `--instance <ID>` explicitly.

## 2. Launch a managed session inside Herdr

Create and open a Harbor-managed Codex session in a Herdr pane without stealing user focus, and wait until the client is ready for input:

```bash
ah new --pane --dir "$PWD" \
  --name "codex-review" \
  --connection magpie \
  --model aihub/gpt-6.2-sol \
  --reasoning high \
  --sandbox read-only \
  --approval never \
  --placement split --direction right \
  --no-focus --wait --yes --json
```

Useful flags for `ah new`:

- `--dir PATH`: working directory for the session (required).
- `--connection local|magpie`: native client config or Magpie gateway.
- `--instance ID`: Magpie instance ID (optional when default or single verified instance).
- `--model ID`: Magpie model or routing group ID.
- `--profile ID`: explicit Profile ID (defaults to the currently selected Profile).
- `--reasoning LEVEL`: Codex reasoning effort (e.g. `low`, `medium`, `high`, `xhigh`, `max`).
- `--sandbox MODE`: `read-only`, `workspace-write`, or `danger-full-access`.
- `--approval POLICY`: `on-request` or `never`.
- `--service-tier TIER`: `fast`, `flex`, or `ultrafast`.
- `--responses-format FORMAT`: `automatic` (default, uses Responses Lite when advertised), `responses`, or `responses-lite`.
- `--recovery-setup prepare|skip`: required non-interactively only if the target Profile is an existing environment or has `hooks=false` without hooks prepared yet.
- `--pane`: open inside the running managed Herdr workspace instead of taking over the current terminal.
- `--placement tab|split`: `tab` (new tab) or `split` (split current/target pane).
- `--direction right|down`: split direction (with `--placement split`).
- `--target-pane PANE_ID`: pane to split (defaults to `$HERDR_PANE_ID` when inside managed Herdr).
- `--no-focus`: keep the user's current focus unchanged.
- `--wait` / `--wait-timeout 30s`: wait until Herdr observes the agent ready (`idle`/`done`) or `blocked`.
- `--yes`: acknowledge Magpie auxiliary-routing disclosure non-interactively.
- `--json`: emit a single JSON object containing `session_id`, `pane_id`, `tab_id`, `herdr_bin`, `ready`, and `agent_status`.

## 3. Send prompts and read results via Herdr

Parse `pane_id` and `herdr_bin` from the JSON returned by `ah new`. Use `herdr` on `PATH` when `HERDR_ENV=1`, or `"$herdr_bin"` from the JSON output to guarantee targeting Harbor's managed Herdr workspace:

```bash
# If agent_status is "blocked", inspect first and ask the user before approving anything:
"$herdr_bin" agent read "$pane_id" --source recent-unwrapped --lines 80

# Submit the task and wait for completion:
"$herdr_bin" agent prompt "$pane_id" "Review the uncommitted diff in this repo and report actionable findings." --wait --timeout 300000

# Read the response:
"$herdr_bin" agent read "$pane_id" --source recent-unwrapped --lines 200
```

If the agent is in an alternate-screen TUI and a long reply scrolled beyond `recent-unwrapped`, ask it in a follow-up prompt to write its full review to a temporary Markdown file and reply with the path, then read that file directly.

## 4. Boundaries and hygiene

- Reuse an existing live Harbor session (`ah sessions --json`) only when the user asks to reuse it; otherwise start a fresh session for an independent review.
- Never approve Codex hook trust or permission dialogs on the user's behalf when `agent_status` is `blocked`; read the pane and report the prompt to the user.
- Do not close panes or stop sessions (`ah stop-session <SESSION_ID>`) unless you created them for a temporary task and the user asked to clean them up, or the user explicitly requests it.
- Keep secrets, credentials, and private data out of prompts and temporary files.
