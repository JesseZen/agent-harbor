# Antigravity CLI (`agy`), Claude Code & Other Native CLIs

## Antigravity CLI (`--client agy`) boundaries

- **Native-only (`--connection local`)** on the default shared OS Keychain environment (`Antigravity environment`).
- Magpie routing is disabled for `agy`, and Magpie Antigravity provider routes are blocked.
- Always use canonical client kind `agy` (never `antigravity_cli`).

## Model discovery

```bash
ah models --client agy --dir "$PWD" --json
ah models --client agy --dir "$PWD" --refresh --json   # Bypass 24h local cache
```

Choose `<AGY_MODEL_ID>` from the JSON output, or omit `--model` to inherit the client default. Only pass `--effort` with base model IDs that do not already embed an effort suffix (e.g. omit `--effort` when using `gemini-4-neon-high`, or match the embedded suffix).

## First-time recovery setup, worktree trust & launch example

On first use before Herdr's AGY hooks are installed, pass `--recovery-setup prepare` (modifies shared `~/.gemini/config` and requires `python3`) or `--recovery-setup skip`. Avoid `--dangerously-skip-permissions` unless the user explicitly authorizes unattended execution, because it persists on the session and reapplies on resume (recycle finished unattended worker sessions immediately with `ah stop-session --yes --json <SESSION_ID>`):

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

**New `git worktree` folder-trust handshake**: Even when `--dangerously-skip-permissions` is authorized, `agy` prompts once (`Do you trust the contents of this project?`) on any newly created worktree path and `ah new --wait` returns `agent_status: "blocked"`. Unlock an explicitly authorized worktree path before sending the first prompt:

```bash
"$HERDR" agent read "$pane_id" --source visible --lines 30   # Verify path matches authorized worktree
"$HERDR" agent send-keys "$pane_id" enter
"$HERDR" agent wait "$pane_id" --timeout 30000
```

## Antigravity CLI flags (`--client agy`, Native-only)

- `--model ID`: AGY model ID (from `ah models --client agy --json`; if the ID embeds an effort suffix like `-high`, omit `--effort` or match it).
- `--effort LEVEL` (alias `--reasoning`): `low`, `medium`, `high`, `xhigh`, or `max`.
- `--permission-mode MODE`: `accept-edits`, `auto`, or `plan` (do not use `--mode`, which is a legacy alias for `--connection`).
- `--sandbox inherit|on`: `inherit` (default) or `on` (passes `--sandbox`; explicit `off` is not supported by `agy`).
- `--dangerously-skip-permissions` (alias `--skip-permissions`): bypass AGY permission prompts (**persisted on the session and reapplied on resume**; only use when explicitly requested).
- `--auto-compact LIMIT`: positive token count (`700000`), K/M shorthand (`800K`, `0.5M`), or percentage (`1%`–`100%`, e.g. `80%`).
- `--add-dir PATH`: repeatable clean absolute additional directory (`--add-dir`).
- `--status-line inherit|harbor`: inherit AGY status line or enable Harbor's AGY status line.

## Claude Code Native (`--client claude`)

Create an isolated Profile with `ah profiles new NAME` and get its ID from
`ah profiles list`. It starts with its own empty Claude configuration and
history. Run `/login` or `claude auth login` in a Native session bound to that Profile for subscription login.
Harbor prepares eligible isolated SessionStart hooks automatically with Python 3.

```bash
ah new --pane --dir "$PWD" \
  --client claude --connection local --profile "<PROFILE_ID>" \
  --name "claude-task" \
  --placement tab \
  --no-focus --wait --json
```

To use shared settings, register the original config directory with
`ah profiles existing --client claude --home /absolute/config NAME` and pass
its ID with `--profile`. When recovery setup asks for a choice,
`--recovery-setup prepare` installs the hook in those settings with Python 3.
`--recovery-setup skip` opens the session without automatic identity capture.

Inspect stopped records with `ah show SESSION_ID` before resuming. Harbor uses
the saved UUID and checks the transcript and known active writers. Review changed
connection settings interactively. To claim a legacy record, verify its original
config directory before using `ah profiles review SESSION_ID PROFILE_ID --confirm`.

## Claude Code Magpie (`--client claude`)

Use `ah models --client claude --json` to discover API provider models, then
launch with `--connection magpie --model <PROVIDER/MODEL> --yes`. The selected
Magpie instance must advertise `antigravity_isolation: true` and
`no_account_discovery: true`. Harbor uses a private per-session `--settings`
file for launch and recovery. [Claude Magpie launch example](codex-and-magpie.md#claude-code-on-magpie)

## Other Herdr-discovered native CLIs (`pi`, `opencode`, …)

Check `ah cli status --json` and Herdr `integration.list` for discovered clients.
Use `--connection local` and a shared `existing-environment` Profile. Pass
`--profile <EXISTING_PROFILE_ID>` from `ah profiles list` if the selected Profile
is isolated.
